package hub_test

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/coder/websocket"
	"github.com/getkin/kin-openapi/openapi3"
	"github.com/getkin/kin-openapi/openapi3filter"
	"github.com/getkin/kin-openapi/routers"
	"github.com/hashicorp/yamux"
	"go.opentelemetry.io/otel/attribute"
	sdkmetric "go.opentelemetry.io/otel/sdk/metric"
	"go.opentelemetry.io/otel/sdk/metric/metricdata"
	"go.opentelemetry.io/otel/sdk/resource"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	semconv "go.opentelemetry.io/otel/semconv/v1.37.0"

	"github.com/hugo-ai/hugo/api/gen"
	authdevices "github.com/hugo-ai/hugo/internal/auth/devices"
	"github.com/hugo-ai/hugo/internal/buildinfo"
	"github.com/hugo-ai/hugo/internal/cloud/app"
	"github.com/hugo-ai/hugo/internal/httpx"
	storedevices "github.com/hugo-ai/hugo/internal/store/devices"
	"github.com/hugo-ai/hugo/internal/telemetry"
	tunnelhub "github.com/hugo-ai/hugo/internal/tunnel/hub"
	"github.com/hugo-ai/hugo/pkg/ports"
	"github.com/hugo-ai/hugo/pkg/ports/core/fakes"
	"github.com/hugo-ai/hugo/pkg/ports/prodcap"
	prodcapfake "github.com/hugo-ai/hugo/pkg/ports/prodcap/fake"
)

// --- Test fixtures & helpers ---

type memoryDeviceLookup struct {
	mu      sync.RWMutex
	devices map[string]storedevices.Device
}

func newMemoryDeviceLookup() *memoryDeviceLookup {
	return &memoryDeviceLookup{devices: make(map[string]storedevices.Device)}
}

func (m *memoryDeviceLookup) put(d storedevices.Device) {
	m.mu.Lock()
	m.devices[d.ID] = d
	m.mu.Unlock()
}

func (m *memoryDeviceLookup) revoke(deviceID string, at time.Time) {
	m.mu.Lock()
	if d, ok := m.devices[deviceID]; ok {
		ts := at.UTC()
		d.RevokedAt = &ts
		m.devices[deviceID] = d
	}
	m.mu.Unlock()
}

func (m *memoryDeviceLookup) GetDeviceByID(_ context.Context, deviceID string) (storedevices.Device, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	d, ok := m.devices[deviceID]
	if !ok {
		return storedevices.Device{}, ports.ErrNotFound
	}
	return d, nil
}

type testDevice struct {
	id        string
	accountID string
	botIDs    []string
	version   string
	platform  string
	pub       ed25519.PublicKey
	priv      ed25519.PrivateKey
}

func newTestDevice(t *testing.T, lookup *memoryDeviceLookup, accountID, deviceID string, botIDs []string) testDevice {
	t.Helper()
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatalf("generate ed25519 key: %v", err)
	}
	td := testDevice{
		id:        deviceID,
		accountID: accountID,
		botIDs:    botIDs,
		version:   "0.1.0.0.dev",
		platform:  string(prodcap.PlatformHugod),
		pub:       pub,
		priv:      priv,
	}
	ver := td.version
	lookup.put(storedevices.Device{
		ID:        deviceID,
		AccountID: accountID,
		Name:      "test-laptop-" + deviceID,
		Kind:      "desktop",
		PublicKey: pub,
		Version:   &ver,
		CreatedAt: time.Date(2026, 12, 12, 12, 0, 0, 0, time.UTC),
	})
	return td
}

type connectedClient struct {
	ws      *websocket.Conn
	ymx     *yamux.Session
	ready   tunnelhub.ReadyFrame
	cancel  context.CancelFunc
	closeCh chan error
}

func (c *connectedClient) close() {
	if c.ymx != nil {
		_ = c.ymx.Close()
	}
	if c.ws != nil {
		_ = c.ws.Close(websocket.StatusNormalClosure, "client_bye")
	}
	if c.cancel != nil {
		c.cancel()
	}
}

func dialTunnelDevice(t *testing.T, serverURL string, td testDevice, headers http.Header) *connectedClient {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	wsURL := "ws" + strings.TrimPrefix(serverURL, "http") + "/api/v1/tunnel"
	ws, resp, err := websocket.Dial(ctx, wsURL, &websocket.DialOptions{
		Subprotocols: []string{tunnelhub.Subprotocol},
		HTTPHeader:   headers,
	})
	if err != nil {
		status := 0
		if resp != nil {
			status = resp.StatusCode
		}
		t.Fatalf("websocket.Dial(%s) failed (status=%d): %v", wsURL, status, err)
	}
	if got := resp.Header.Get(buildinfo.HeaderVersion); got != buildinfo.FullVersion() {
		t.Errorf("101 X-Hugo-Version = %q, want %q", got, buildinfo.FullVersion())
	}

	_, rawChallenge, err := ws.Read(ctx)
	if err != nil {
		_ = ws.CloseNow()
		t.Fatalf("read challenge frame: %v", err)
	}
	var ch tunnelhub.ChallengeFrame
	if err := json.Unmarshal(rawChallenge, &ch); err != nil {
		_ = ws.CloseNow()
		t.Fatalf("unmarshal challenge: %v", err)
	}
	if ch.Type != "challenge" || ch.Protocol != tunnelhub.Subprotocol {
		_ = ws.CloseNow()
		t.Fatalf("unexpected challenge frame: %+v", ch)
	}
	nonce, err := base64.StdEncoding.DecodeString(ch.Nonce)
	if err != nil || len(nonce) != authdevices.NonceSize {
		_ = ws.CloseNow()
		t.Fatalf("invalid challenge nonce len=%d err=%v", len(nonce), err)
	}

	sig, err := authdevices.SignChallenge(td.priv, nonce, td.id, ch.ServerName)
	if err != nil {
		_ = ws.CloseNow()
		t.Fatalf("SignChallenge: %v", err)
	}
	authPayload, err := json.Marshal(tunnelhub.AuthFrame{
		Type:      "auth",
		DeviceID:  td.id,
		Signature: base64.StdEncoding.EncodeToString(sig),
		Version:   td.version,
		Platform:  td.platform,
		BotIDs:    td.botIDs,
	})
	if err != nil {
		_ = ws.CloseNow()
		t.Fatalf("marshal auth frame: %v", err)
	}
	if err := ws.Write(ctx, websocket.MessageText, authPayload); err != nil {
		_ = ws.CloseNow()
		t.Fatalf("write auth frame: %v", err)
	}

	_, rawReady, err := ws.Read(ctx)
	if err != nil {
		_ = ws.CloseNow()
		t.Fatalf("read ready frame: %v", err)
	}
	var ready tunnelhub.ReadyFrame
	if err := json.Unmarshal(rawReady, &ready); err != nil {
		_ = ws.CloseNow()
		t.Fatalf("unmarshal ready frame: %v", err)
	}
	if ready.Type != "ready" || ready.DeviceID != td.id || ready.AccountID != td.accountID {
		_ = ws.CloseNow()
		t.Fatalf("unexpected ready frame: %+v", ready)
	}

	ws.SetReadLimit(-1)
	connCtx, connCancel := context.WithCancel(context.Background())
	netConn := websocket.NetConn(connCtx, ws, websocket.MessageBinary)
	ymxCfg := yamux.DefaultConfig()
	ymxCfg.EnableKeepAlive = true
	ymxCfg.KeepAliveInterval = 20 * time.Second
	ymxCfg.LogOutput = io.Discard
	ymx, err := yamux.Server(netConn, ymxCfg)
	if err != nil {
		connCancel()
		_ = ws.CloseNow()
		t.Fatalf("yamux.Server: %v", err)
	}

	return &connectedClient{
		ws:     ws,
		ymx:    ymx,
		ready:  ready,
		cancel: connCancel,
	}
}

func waitForCondition(t *testing.T, timeout time.Duration, desc string, fn func() bool) {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		if fn() {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("timed out waiting for %s", desc)
}

func nextPresenceEvent(t *testing.T, ch <-chan ports.BusMessage, timeout time.Duration) (gen.EventEnvelope, gen.BotPresenceEvent) {
	t.Helper()
	select {
	case msg := <-ch:
		env, ev, err := gen.DecodeEventEnvelope(msg.Payload)
		if err != nil {
			t.Fatalf("DecodeEventEnvelope(bot.presence): %v", err)
		}
		p, ok := ev.(*gen.BotPresenceEvent)
		if !ok {
			t.Fatalf("expected *gen.BotPresenceEvent, got %T", ev)
		}
		return env, *p
	case <-time.After(timeout):
		t.Fatalf("timed out waiting for bot.presence event")
		return gen.EventEnvelope{}, gen.BotPresenceEvent{}
	}
}

// ============================================================================
// AC-1: Valid device handshake, yamux session, and bot.presence publication
// ============================================================================

func TestAC1_ValidDeviceHandshakePublishesOnlinePresence(t *testing.T) {
	lookup := newMemoryDeviceLookup()
	bus := fakes.NewMemoryBus(ports.RealClock{})
	clk := fakes.NewFakeClock(time.Date(2026, 12, 12, 14, 0, 0, 0, time.UTC))

	const (
		accountID = "01J00000000000000000000001"
		deviceID  = "01J00000000000000000000014"
		botID     = "01J0000000000000000000000C"
	)
	dev := newTestDevice(t, lookup, accountID, deviceID, []string{botID})

	presenceSub, err := bus.Subscribe(context.Background(), string(gen.EventTypeBotPresence))
	if err != nil {
		t.Fatalf("subscribe bot.presence: %v", err)
	}
	defer func() { _ = presenceSub.Unsubscribe() }()

	syncReceived := make(chan string, 1)
	h := tunnelhub.New(tunnelhub.Config{
		Verifier:   authdevices.NewVerifier(lookup, nil),
		Bus:        bus,
		Clock:      clk,
		ServerName: "hugo.localtest.me",
		ReplicaID:  "hub-replica-a",
		SyncStreamHandler: func(_ context.Context, sess *tunnelhub.Session, stream net.Conn) {
			defer func() { _ = stream.Close() }()
			data, _ := io.ReadAll(stream)
			syncReceived <- sess.DeviceID() + ":" + string(data)
		},
	})
	defer func() { _ = h.Close() }()

	mux := http.NewServeMux()
	mux.Handle("/api/v1/tunnel", h)
	srv := httptest.NewServer(mux)
	defer srv.Close()

	client := dialTunnelDevice(t, srv.URL, dev, nil)
	defer client.close()

	if client.ready.MaxStreams != tunnelhub.DefaultMaxStreams {
		t.Errorf("ready.MaxStreams = %d, want %d", client.ready.MaxStreams, tunnelhub.DefaultMaxStreams)
	}
	if client.ready.MaxBodyBytes != tunnelhub.DefaultMaxBodyBytes {
		t.Errorf("ready.MaxBodyBytes = %d, want %d", client.ready.MaxBodyBytes, tunnelhub.DefaultMaxBodyBytes)
	}
	if client.ready.KeepAliveSeconds != 20 {
		t.Errorf("ready.KeepAliveSeconds = %d, want 20", client.ready.KeepAliveSeconds)
	}
	if client.ready.Replica != "hub-replica-a" {
		t.Errorf("ready.Replica = %q, want hub-replica-a", client.ready.Replica)
	}

	// Verify bot.presence online event published on bus.
	env, presence := nextPresenceEvent(t, presenceSub.Messages(), 2*time.Second)
	if env.AccountID != accountID || env.DeviceID != deviceID || env.BotID != botID {
		t.Fatalf("unexpected online envelope: %+v", env)
	}
	if !presence.Online || presence.State != "online" || presence.BotID != botID || presence.DeviceID != deviceID {
		t.Fatalf("unexpected online presence payload: %+v", presence)
	}

	// Verify session is registered and tenant-accessible.
	sess, err := h.Sessions().GetForAccount(accountID, deviceID)
	if err != nil {
		t.Fatalf("GetForAccount: %v", err)
	}
	if sess.DeviceID() != deviceID || sess.AccountID() != accountID {
		t.Fatalf("unexpected session metadata: device=%s acct=%s", sess.DeviceID(), sess.AccountID())
	}

	// Verify cloud (yamux.Client) -> bot (yamux.Server) bidirectional stream.
	botAcceptErr := make(chan error, 1)
	go func() {
		stream, err := client.ymx.AcceptStream()
		if err != nil {
			botAcceptErr <- err
			return
		}
		defer func() { _ = stream.Close() }()
		buf := make([]byte, 4)
		if _, err := io.ReadFull(stream, buf); err != nil {
			botAcceptErr <- err
			return
		}
		_, err = stream.Write([]byte("pong:" + string(buf)))
		botAcceptErr <- err
	}()

	cloudStream, err := sess.OpenStream(context.Background())
	if err != nil {
		t.Fatalf("sess.OpenStream: %v", err)
	}
	if _, err := cloudStream.Write([]byte("ping")); err != nil {
		t.Fatalf("cloudStream.Write: %v", err)
	}
	reply, err := io.ReadAll(cloudStream)
	if err != nil {
		t.Fatalf("cloudStream ReadAll: %v", err)
	}
	if err := cloudStream.Close(); err != nil {
		t.Fatalf("cloudStream.Close: %v", err)
	}
	if err := <-botAcceptErr; err != nil {
		t.Fatalf("bot AcceptStream handler: %v", err)
	}
	if string(reply) != "pong:ping" {
		t.Fatalf("cloud->bot stream reply = %q, want %q", string(reply), "pong:ping")
	}
	if got := sess.ActiveStreams(); got != 0 {
		t.Errorf("ActiveStreams after close = %d, want 0", got)
	}

	// Verify bot (yamux.Server) -> cloud (yamux.Client) sync stream dispatch.
	botSync, err := client.ymx.OpenStream()
	if err != nil {
		t.Fatalf("bot OpenStream: %v", err)
	}
	if _, err := botSync.Write([]byte("sync-batch-1")); err != nil {
		t.Fatalf("botSync.Write: %v", err)
	}
	_ = botSync.Close()
	select {
	case got := <-syncReceived:
		if got != deviceID+":sync-batch-1" {
			t.Fatalf("sync stream payload = %q, want %q", got, deviceID+":sync-batch-1")
		}
	case <-time.After(2 * time.Second):
		t.Fatalf("timed out waiting for SyncStreamHandler")
	}

	// Disconnect client and verify session cleanup + bot.presence offline event.
	client.close()
	waitForCondition(t, 3*time.Second, "session removed on disconnect", func() bool {
		return h.Sessions().Count() == 0
	})
	offEnv, offPresence := nextPresenceEvent(t, presenceSub.Messages(), 2*time.Second)
	if offEnv.AccountID != accountID || offEnv.DeviceID != deviceID || offPresence.Online || offPresence.State != "offline" {
		t.Fatalf("unexpected offline event: env=%+v presence=%+v", offEnv, offPresence)
	}
}

// ============================================================================
// AC-2: Invalid signature / revoked device closes 4401 + live revocation
// ============================================================================

func TestAC2_InvalidSignatureAndRevokedDeviceClose4401AndLiveEviction(t *testing.T) {
	lookup := newMemoryDeviceLookup()
	bus := fakes.NewMemoryBus(ports.RealClock{})
	clk := fakes.NewFakeClock(time.Date(2026, 12, 12, 14, 5, 0, 0, time.UTC))

	const (
		accountA = "01J0000000000000000000000A"
		accountB = "01J0000000000000000000000B"
		devGood  = "01J00000000000000000000021"
		devRev   = "01J00000000000000000000022"
		botGood  = "01J00000000000000000000031"
	)
	good := newTestDevice(t, lookup, accountA, devGood, []string{botGood})
	revoked := newTestDevice(t, lookup, accountA, devRev, nil)
	lookup.revoke(devRev, clk.Now())

	h := tunnelhub.New(tunnelhub.Config{
		Verifier:         authdevices.NewVerifier(lookup, nil),
		Bus:              bus,
		Clock:            clk,
		ServerName:       "hugo.localtest.me",
		HandshakeTimeout: 250 * time.Millisecond,
	})
	runCtx, cancelRun := context.WithCancel(context.Background())
	runDone := make(chan error, 1)
	go func() { runDone <- h.Run(runCtx) }()
	defer func() {
		cancelRun()
		<-runDone
		_ = h.Close()
	}()

	// Wait briefly for subscription to register on MemoryBus.
	time.Sleep(25 * time.Millisecond)

	mux := http.NewServeMux()
	mux.Handle("/api/v1/tunnel", h)
	srv := httptest.NewServer(mux)
	defer srv.Close()

	wsURL := "ws" + strings.TrimPrefix(srv.URL, "http") + "/api/v1/tunnel"

	expectClose4401 := func(t *testing.T, name string, subprotocols []string, sendAuth func(ch tunnelhub.ChallengeFrame) []byte, wantReasonContains string) {
		t.Helper()
		t.Run(name, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
			defer cancel()
			ws, _, err := websocket.Dial(ctx, wsURL, &websocket.DialOptions{Subprotocols: subprotocols})
			if err != nil {
				t.Fatalf("dial %s: %v", name, err)
			}
			defer func() { _ = ws.CloseNow() }()

			if sendAuth != nil {
				_, rawCh, err := ws.Read(ctx)
				if err != nil {
					t.Fatalf("read challenge: %v", err)
				}
				var ch tunnelhub.ChallengeFrame
				if err := json.Unmarshal(rawCh, &ch); err != nil {
					t.Fatalf("unmarshal challenge: %v", err)
				}
				if payload := sendAuth(ch); payload != nil {
					if err := ws.Write(ctx, websocket.MessageText, payload); err != nil {
						t.Fatalf("write auth: %v", err)
					}
				}
			}

			_, _, err = ws.Read(ctx)
			if err == nil {
				t.Fatalf("expected WebSocket close error 4401, got nil")
			}
			if got := websocket.CloseStatus(err); got != tunnelhub.CloseCodeUnauthorized {
				t.Fatalf("close code = %d, want 4401 (err=%v)", got, err)
			}
			if wantReasonContains != "" && !strings.Contains(err.Error(), wantReasonContains) {
				t.Errorf("close reason err = %q, want substring %q", err.Error(), wantReasonContains)
			}
		})
	}

	// 1. Invalid signature.
	expectClose4401(t, "invalid_signature", []string{tunnelhub.Subprotocol}, func(ch tunnelhub.ChallengeFrame) []byte {
		badSig := make([]byte, ed25519.SignatureSize)
		b, _ := json.Marshal(tunnelhub.AuthFrame{
			Type:      "auth",
			DeviceID:  good.id,
			Signature: base64.StdEncoding.EncodeToString(badSig),
		})
		return b
	}, authdevices.CodeInvalidSignature)

	// 2. Signature bound to wrong server_name (replay protection).
	expectClose4401(t, "wrong_server_name", []string{tunnelhub.Subprotocol}, func(ch tunnelhub.ChallengeFrame) []byte {
		nonce, _ := base64.StdEncoding.DecodeString(ch.Nonce)
		sig, _ := authdevices.SignChallenge(good.priv, nonce, good.id, "evil.example.com")
		b, _ := json.Marshal(tunnelhub.AuthFrame{
			Type:      "auth",
			DeviceID:  good.id,
			Signature: base64.StdEncoding.EncodeToString(sig),
		})
		return b
	}, authdevices.CodeInvalidSignature)

	// 3. Unknown device ID.
	expectClose4401(t, "unknown_device", []string{tunnelhub.Subprotocol}, func(ch tunnelhub.ChallengeFrame) []byte {
		nonce, _ := base64.StdEncoding.DecodeString(ch.Nonce)
		sig, _ := authdevices.SignChallenge(good.priv, nonce, "01J99999999999999999999999", ch.ServerName)
		b, _ := json.Marshal(tunnelhub.AuthFrame{
			Type:      "auth",
			DeviceID:  "01J99999999999999999999999",
			Signature: base64.StdEncoding.EncodeToString(sig),
		})
		return b
	}, authdevices.CodeInvalidSignature)

	// 4. Missing hugo.tunnel.v1 subprotocol -> 101 then close 4401 (INFRA.md contract).
	expectClose4401(t, "missing_subprotocol", nil, nil, "invalid_subprotocol")

	// 5. Handshake timeout (client never replies after challenge).
	expectClose4401(t, "handshake_timeout", []string{tunnelhub.Subprotocol}, func(_ tunnelhub.ChallengeFrame) []byte {
		return nil
	}, "handshake_timeout")

	// 6. Revoked device connecting with valid Ed25519 signature -> 4401 device_revoked.
	expectClose4401(t, "already_revoked_device", []string{tunnelhub.Subprotocol}, func(ch tunnelhub.ChallengeFrame) []byte {
		nonce, _ := base64.StdEncoding.DecodeString(ch.Nonce)
		sig, _ := authdevices.SignChallenge(revoked.priv, nonce, revoked.id, ch.ServerName)
		b, _ := json.Marshal(tunnelhub.AuthFrame{
			Type:      "auth",
			DeviceID:  revoked.id,
			Signature: base64.StdEncoding.EncodeToString(sig),
		})
		return b
	}, authdevices.CodeDeviceRevoked)

	if got := h.Sessions().Count(); got != 0 {
		t.Fatalf("Sessions().Count() after rejected handshakes = %d, want 0", got)
	}

	// 7. Live revocation via device.revoked event on ports.Bus.
	presenceSub, err := bus.Subscribe(context.Background(), string(gen.EventTypeBotPresence))
	if err != nil {
		t.Fatalf("subscribe bot.presence: %v", err)
	}
	defer func() { _ = presenceSub.Unsubscribe() }()

	// Dial without yamux wrapper so we can directly observe the exact WS close code 4401.
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	liveWS, _, err := websocket.Dial(ctx, wsURL, &websocket.DialOptions{Subprotocols: []string{tunnelhub.Subprotocol}})
	if err != nil {
		t.Fatalf("dial live device: %v", err)
	}
	defer func() { _ = liveWS.CloseNow() }()

	_, rawCh, err := liveWS.Read(ctx)
	if err != nil {
		t.Fatalf("read live challenge: %v", err)
	}
	var ch tunnelhub.ChallengeFrame
	_ = json.Unmarshal(rawCh, &ch)
	nonce, _ := base64.StdEncoding.DecodeString(ch.Nonce)
	sig, _ := authdevices.SignChallenge(good.priv, nonce, good.id, ch.ServerName)
	authBytes, _ := json.Marshal(tunnelhub.AuthFrame{
		Type:      "auth",
		DeviceID:  good.id,
		Signature: base64.StdEncoding.EncodeToString(sig),
		Version:   good.version,
		Platform:  good.platform,
		BotIDs:    good.botIDs,
	})
	if err := liveWS.Write(ctx, websocket.MessageText, authBytes); err != nil {
		t.Fatalf("write live auth: %v", err)
	}
	if _, _, err := liveWS.Read(ctx); err != nil {
		t.Fatalf("read live ready: %v", err)
	}
	// Consume online presence event.
	_, onlineP := nextPresenceEvent(t, presenceSub.Messages(), 2*time.Second)
	if !onlineP.Online {
		t.Fatalf("expected online presence event")
	}

	// Cross-tenant device.revoked (Tenant B trying to revoke Tenant A's device) must be ignored!
	crossTenantPayload, err := gen.EncodeEventEnvelope(gen.EventEnvelope{
		Type:      string(gen.EventTypeDeviceRevoked),
		AccountID: accountB,
		DeviceID:  good.id,
		Seq:       1,
		At:        clk.Now(),
	}, gen.DeviceRevokedEvent{DeviceID: good.id, Reason: "wrong_tenant"})
	if err != nil {
		t.Fatalf("encode cross-tenant revocation: %v", err)
	}
	if err := bus.Publish(context.Background(), string(gen.EventTypeDeviceRevoked), crossTenantPayload); err != nil {
		t.Fatalf("publish cross-tenant revocation: %v", err)
	}
	time.Sleep(80 * time.Millisecond)
	if _, err := h.Sessions().GetForAccount(accountA, good.id); err != nil {
		t.Fatalf("cross-tenant revocation unexpectedly evicted Tenant A session: %v", err)
	}

	// Same-tenant device.revoked immediately closes the live WebSocket with code 4401!
	revPayload, err := gen.EncodeEventEnvelope(gen.EventEnvelope{
		Type:      string(gen.EventTypeDeviceRevoked),
		AccountID: accountA,
		DeviceID:  good.id,
		Seq:       2,
		At:        clk.Now(),
	}, gen.DeviceRevokedEvent{DeviceID: good.id, Reason: "lost_hardware"})
	if err != nil {
		t.Fatalf("encode revocation: %v", err)
	}
	if err := bus.Publish(context.Background(), string(gen.EventTypeDeviceRevoked), revPayload); err != nil {
		t.Fatalf("publish revocation: %v", err)
	}

	// Read from liveWS until the hub's Close(4401) arrives (ignoring any yamux keepalive frames).
	readDeadlineCtx, cancelRead := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancelRead()
	var closeErr error
	for {
		_, _, err := liveWS.Read(readDeadlineCtx)
		if err != nil {
			closeErr = err
			break
		}
	}
	if got := websocket.CloseStatus(closeErr); got != tunnelhub.CloseCodeUnauthorized {
		t.Fatalf("live eviction close code = %d, want 4401 (err=%v)", got, closeErr)
	}
	if !strings.Contains(closeErr.Error(), authdevices.CodeDeviceRevoked) {
		t.Errorf("live eviction close reason = %q, want %q", closeErr.Error(), authdevices.CodeDeviceRevoked)
	}

	waitForCondition(t, 2*time.Second, "revoked session removed", func() bool {
		return h.Sessions().Count() == 0
	})
	_, offlineP := nextPresenceEvent(t, presenceSub.Messages(), 2*time.Second)
	if offlineP.Online || offlineP.State != "offline" {
		t.Fatalf("expected offline presence on revocation, got %+v", offlineP)
	}
}

// ============================================================================
// AC-3: OpenAPI openTunnel contract parity (x-status: implemented, 400 & 426)
// ============================================================================

func TestAC3_OpenAPIOpenTunnelContractValidation(t *testing.T) {
	specPath := filepath.Join("..", "..", "..", "api", "openapi", "hugo.v1.yaml")
	loader := openapi3.NewLoader()
	loader.IsExternalRefsAllowed = true
	doc, err := loader.LoadFromFile(specPath)
	if err != nil {
		t.Fatalf("load OpenAPI spec: %v", err)
	}
	if err := doc.Validate(context.Background(), openapi3.DisableExamplesValidation()); err != nil {
		t.Fatalf("validate OpenAPI spec: %v", err)
	}

	pathItem := doc.Paths.Find("/api/v1/tunnel")
	if pathItem == nil || pathItem.Get == nil {
		t.Fatalf("GET /api/v1/tunnel missing from hugo.v1.yaml")
	}
	op := pathItem.Get
	if op.OperationID != "openTunnel" {
		t.Errorf("operationId = %q, want openTunnel", op.OperationID)
	}
	if got := op.Extensions["x-status"]; got != "implemented" {
		t.Errorf("x-status = %v, want implemented", got)
	}
	if got := op.Extensions["x-ticket"]; got != "TUN-HUB" {
		t.Errorf("x-ticket = %v, want TUN-HUB", got)
	}
	if op.Security == nil || len(*op.Security) != 0 {
		t.Errorf("openTunnel security must be explicit empty list security: []")
	}
	if reason, _ := op.Extensions["x-public-reason"].(string); strings.TrimSpace(reason) == "" {
		t.Errorf("openTunnel missing x-public-reason")
	}

	route := &routers.Route{
		Spec:      doc,
		Path:      "/api/v1/tunnel",
		PathItem:  pathItem,
		Method:    http.MethodGet,
		Operation: op,
	}

	store := prodcapfake.NewVersionPolicyStore(ports.RealClock{})
	if err := store.UpsertPolicy(context.Background(), prodcap.ClientVersionPolicy{
		Platform:            prodcap.PlatformHugod,
		MinSupportedVersion: "0.2.0.0",
		RecommendedVersion:  "0.2.1.0",
		ForceUpdate:         true,
		UpdateURL:           "https://hugo.localtest.me/downloads",
		Message:             "Upgrade required",
		UpdatedBy:           "01J00000000000000000000001",
		UpdatedAt:           time.Now().UTC(),
	}); err != nil {
		t.Fatalf("UpsertPolicy: %v", err)
	}

	h := tunnelhub.New(tunnelhub.Config{
		VersionGate: tunnelhub.VersionPolicyGate{Store: store},
	})

	validateHTTP := func(t *testing.T, req *http.Request, wantStatus int, wantCode string) {
		t.Helper()
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		resp := rec.Result()
		defer func() { _ = resp.Body.Close() }()

		if resp.StatusCode != wantStatus {
			t.Fatalf("status = %d, want %d", resp.StatusCode, wantStatus)
		}
		if got := resp.Header.Get(buildinfo.HeaderVersion); got != buildinfo.FullVersion() {
			t.Errorf("X-Hugo-Version = %q, want %q", got, buildinfo.FullVersion())
		}
		bodyBytes, _ := io.ReadAll(resp.Body)
		if !strings.Contains(string(bodyBytes), `"`+wantCode+`"`) {
			t.Errorf("body = %s, want code %q", string(bodyBytes), wantCode)
		}

		respInput := &openapi3filter.ResponseValidationInput{
			RequestValidationInput: &openapi3filter.RequestValidationInput{
				Request:    req,
				PathParams: map[string]string{},
				Route:      route,
				Options:    &openapi3filter.Options{AuthenticationFunc: openapi3filter.NoopAuthenticationFunc},
			},
			Status: resp.StatusCode,
			Header: resp.Header.Clone(),
			Options: &openapi3filter.Options{
				IncludeResponseStatus: true,
				MultiError:            true,
				AuthenticationFunc:    openapi3filter.NoopAuthenticationFunc,
			},
		}
		respInput.SetBodyBytes(bodyBytes)
		if err := openapi3filter.ValidateResponse(context.Background(), respInput); err != nil {
			t.Fatalf("OpenAPI response validation failed for status %d: %v\nbody=%s", resp.StatusCode, err, string(bodyBytes))
		}
	}

	// Plain HTTP GET /api/v1/tunnel -> 400 Problem JSON conforming to OpenAPI.
	req400 := httptest.NewRequest(http.MethodGet, "https://hugo.localtest.me/api/v1/tunnel", nil)
	validateHTTP(t, req400, http.StatusBadRequest, httpx.CodeInvalidRequest)

	// Outdated client headers -> 426 Problem JSON conforming to OpenAPI.
	req426 := httptest.NewRequest(http.MethodGet, "https://hugo.localtest.me/api/v1/tunnel", nil)
	req426.Header.Set(tunnelhub.HeaderClientVersion, "0.1.0.0.dev")
	req426.Header.Set(tunnelhub.HeaderClientPlatform, string(prodcap.PlatformHugod))
	validateHTTP(t, req426, http.StatusUpgradeRequired, tunnelhub.CodeForceUpdateRequired)
}

// ============================================================================
// AC-4: Reconnect replace, 256 stream cap, 16 MB body cap, tenant isolation, race
// ============================================================================

func TestAC4_DuplicateReconnectStreamCapBodyCapAndTenantIsolation(t *testing.T) {
	lookup := newMemoryDeviceLookup()
	bus := fakes.NewMemoryBus(ports.RealClock{})
	clk := fakes.NewFakeClock(time.Date(2026, 12, 12, 14, 10, 0, 0, time.UTC))

	const (
		accountA = "01J0000000000000000000000A"
		accountB = "01J0000000000000000000000B"
		devA1    = "01J00000000000000000000041"
		devB1    = "01J00000000000000000000042"
		botA1    = "01J00000000000000000000051"
	)
	deviceA := newTestDevice(t, lookup, accountA, devA1, []string{botA1})
	deviceB := newTestDevice(t, lookup, accountB, devB1, nil)

	presenceSub, err := bus.Subscribe(context.Background(), string(gen.EventTypeBotPresence))
	if err != nil {
		t.Fatalf("subscribe bot.presence: %v", err)
	}
	defer func() { _ = presenceSub.Unsubscribe() }()

	h := tunnelhub.New(tunnelhub.Config{
		Verifier:   authdevices.NewVerifier(lookup, nil),
		Bus:        bus,
		Clock:      clk,
		ServerName: "hugo.localtest.me",
	})
	defer func() { _ = h.Close() }()

	mux := http.NewServeMux()
	mux.Handle("/api/v1/tunnel", h)
	srv := httptest.NewServer(mux)
	defer srv.Close()

	// 1. Duplicate reconnect replaces old session without spurious offline presence.
	first := dialTunnelDevice(t, srv.URL, deviceA, nil)
	defer first.close()
	_, p1 := nextPresenceEvent(t, presenceSub.Messages(), 2*time.Second)
	if !p1.Online {
		t.Fatalf("expected online presence on first connect")
	}

	second := dialTunnelDevice(t, srv.URL, deviceA, nil)
	defer second.close()
	_, p2 := nextPresenceEvent(t, presenceSub.Messages(), 2*time.Second)
	if !p2.Online {
		t.Fatalf("expected online presence on reconnect, got %+v", p2)
	}
	if first.ready.SessionID == second.ready.SessionID {
		t.Fatalf("expected distinct session IDs on reconnect")
	}
	waitForCondition(t, 2*time.Second, "superseded session closed", func() bool {
		return first.ymx.IsClosed()
	})
	// Ensure superseded session did NOT emit offline or delete the new session.
	select {
	case msg := <-presenceSub.Messages():
		_, ev, _ := gen.DecodeEventEnvelope(msg.Payload)
		if bp, ok := ev.(*gen.BotPresenceEvent); ok && !bp.Online {
			t.Fatalf("superseded session emitted spurious offline presence: %+v", bp)
		}
	case <-time.After(120 * time.Millisecond):
	}
	if got := h.Sessions().Count(); got != 1 {
		t.Fatalf("Sessions().Count() after duplicate reconnect = %d, want 1", got)
	}
	activeA, err := h.Sessions().GetForAccount(accountA, devA1)
	if err != nil || activeA.ID() != second.ready.SessionID {
		t.Fatalf("GetForAccount after reconnect: sess=%v err=%v", activeA, err)
	}

	// 2. Strict tenant isolation (Account B cannot see Account A's device).
	clientB := dialTunnelDevice(t, srv.URL, deviceB, nil)
	defer clientB.close()

	if _, err := h.Sessions().GetForAccount(accountB, devA1); !errors.Is(err, ports.ErrNotFound) {
		t.Fatalf("cross-tenant GetForAccount(B, devA1) err = %v, want ErrNotFound", err)
	}
	if _, err := h.Sessions().GetForAccount("", devA1); !errors.Is(err, ports.ErrMissingAccount) {
		t.Fatalf("empty-account GetForAccount err = %v, want ErrMissingAccount", err)
	}
	if _, err := h.Sessions().GetFromContext(ports.WithAccount(context.Background(), accountB), devA1); !errors.Is(err, ports.ErrNotFound) {
		t.Fatalf("cross-tenant GetFromContext err = %v, want ErrNotFound", err)
	}
	if got := h.Sessions().ListForAccount(accountA); len(got) != 1 || got[0].DeviceID != devA1 {
		t.Fatalf("ListForAccount(A) = %+v, want [devA1]", got)
	}
	if got := h.Sessions().ListForAccount(accountB); len(got) != 1 || got[0].DeviceID != devB1 {
		t.Fatalf("ListForAccount(B) = %+v, want [devB1]", got)
	}

	// 3. Enforce 256 concurrent streams cap per device.
	var acceptedStreams []net.Conn
	var acceptedMu sync.Mutex
	acceptDone := make(chan struct{})
	go func() {
		defer close(acceptDone)
		for {
			s, err := second.ymx.AcceptStream()
			if err != nil {
				return
			}
			acceptedMu.Lock()
			acceptedStreams = append(acceptedStreams, s)
			acceptedMu.Unlock()
		}
	}()

	opened := make([]net.Conn, 0, tunnelhub.DefaultMaxStreams)
	for i := 0; i < tunnelhub.DefaultMaxStreams; i++ {
		st, err := activeA.OpenStream(context.Background())
		if err != nil {
			t.Fatalf("OpenStream #%d failed: %v", i+1, err)
		}
		opened = append(opened, st)
	}
	if got := activeA.ActiveStreams(); got != tunnelhub.DefaultMaxStreams {
		t.Fatalf("ActiveStreams = %d, want %d", got, tunnelhub.DefaultMaxStreams)
	}
	// 257th concurrent stream must fail with ErrStreamLimitExceeded.
	if _, err := activeA.OpenStream(context.Background()); !errors.Is(err, tunnelhub.ErrStreamLimitExceeded) {
		t.Fatalf("257th OpenStream err = %v, want ErrStreamLimitExceeded", err)
	}

	// Closing one stream immediately frees a slot.
	if err := opened[0].Close(); err != nil {
		t.Fatalf("close stream 0: %v", err)
	}
	extra, err := activeA.OpenStream(context.Background())
	if err != nil {
		t.Fatalf("OpenStream after closing 1 slot failed: %v", err)
	}
	opened[0] = extra
	for _, st := range opened {
		_ = st.Close()
	}
	if got := activeA.ActiveStreams(); got != 0 {
		t.Fatalf("ActiveStreams after closing all = %d, want 0", got)
	}

	// 4. Enforce 16 MB request body cap.
	exact16MB := bytes.Repeat([]byte("a"), int(tunnelhub.DefaultMaxBodyBytes))
	gotExact, err := tunnelhub.ReadLimitedBody(bytes.NewReader(exact16MB), activeA.MaxBodyBytes())
	if err != nil || int64(len(gotExact)) != tunnelhub.DefaultMaxBodyBytes {
		t.Fatalf("exact 16 MiB body failed: len=%d err=%v", len(gotExact), err)
	}
	over16MB := bytes.Repeat([]byte("b"), int(tunnelhub.DefaultMaxBodyBytes)+1)
	if _, err := tunnelhub.ReadLimitedBody(bytes.NewReader(over16MB), activeA.MaxBodyBytes()); !errors.Is(err, tunnelhub.ErrBodyTooLarge) {
		t.Fatalf("16 MiB + 1 body err = %v, want ErrBodyTooLarge", err)
	}
	lr := activeA.LimitBody(bytes.NewReader(over16MB))
	if _, err := io.ReadAll(lr); !errors.Is(err, tunnelhub.ErrBodyTooLarge) {
		t.Fatalf("LimitBody(16 MiB + 1) err = %v, want ErrBodyTooLarge", err)
	}
	_ = lr.Close()

	// 5. Concurrent connect/list/shutdown stress under -race.
	var wg sync.WaitGroup
	for i := 0; i < 6; i++ {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			devID := "01J0000000000000000000009" + string(rune('0'+idx))
			td := newTestDevice(t, lookup, accountA, devID, nil)
			c := dialTunnelDevice(t, srv.URL, td, nil)
			_ = h.Sessions().ListForAccount(accountA)
			_ = h.Sessions().Count()
			c.close()
		}(i)
	}
	wg.Wait()

	second.close()
	clientB.close()
	<-acceptDone
	acceptedMu.Lock()
	for _, s := range acceptedStreams {
		_ = s.Close()
	}
	acceptedMu.Unlock()
	if err := h.Close(); err != nil {
		t.Fatalf("Hub.Close: %v", err)
	}
	if got := h.Sessions().Count(); got != 0 {
		t.Fatalf("Sessions().Count() after Hub.Close = %d, want 0", got)
	}
}

type syncBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (b *syncBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.Write(p)
}

func (b *syncBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.String()
}

// ============================================================================
// AC-5: OTel hugo.tunnel.sessions gauge (zero IDs, service.version) & safe logs
// ============================================================================

func TestAC5_ObservabilityGaugeAndZeroSecretLogging(t *testing.T) {
	lookup := newMemoryDeviceLookup()
	bus := fakes.NewMemoryBus(ports.RealClock{})

	const (
		accountID = "01J0000000000000000000000A"
		deviceID  = "01J00000000000000000000061"
	)
	dev := newTestDevice(t, lookup, accountID, deviceID, nil)

	reader := sdkmetric.NewManualReader()
	res, err := resource.New(context.Background(),
		resource.WithAttributes(
			semconv.ServiceName("hugo-cloud-hub"),
			semconv.ServiceVersion(buildinfo.FullVersion()),
		),
	)
	if err != nil {
		t.Fatalf("resource.New: %v", err)
	}
	mp := sdkmetric.NewMeterProvider(sdkmetric.WithResource(res), sdkmetric.WithReader(reader))
	defer func() { _ = mp.Shutdown(context.Background()) }()

	tp := sdktrace.NewTracerProvider(sdktrace.WithResource(res))
	defer func() { _ = tp.Shutdown(context.Background()) }()

	gauge, err := telemetry.NewTunnelSessions(mp.Meter(telemetry.InstrumentationName))
	if err != nil {
		t.Fatalf("NewTunnelSessions: %v", err)
	}

	var logBuf syncBuffer
	logger := telemetry.NewLogger(
		"hugo-cloud-hub",
		telemetry.WithLogOutput(&logBuf),
		telemetry.WithDisableOTelLogBridge(),
	)

	h := tunnelhub.New(tunnelhub.Config{
		Verifier:       authdevices.NewVerifier(lookup, nil),
		Bus:            bus,
		Logger:         logger,
		TracerProvider: tp,
		SessionsGauge:  gauge,
		ServerName:     "hugo.localtest.me",
		ReplicaID:      "hub-obs-1",
	})
	defer func() { _ = h.Close() }()

	mux := http.NewServeMux()
	mux.Handle("/api/v1/tunnel", h)
	srv := httptest.NewServer(mux)
	defer srv.Close()

	client := dialTunnelDevice(t, srv.URL, dev, nil)

	collectGauge := func() (int64, string) {
		t.Helper()
		var rm metricdata.ResourceMetrics
		if err := reader.Collect(context.Background(), &rm); err != nil {
			t.Fatalf("reader.Collect: %v", err)
		}
		var svcVersion string
		for _, kv := range rm.Resource.Attributes() {
			if kv.Key == semconv.ServiceVersionKey {
				svcVersion = kv.Value.AsString()
			}
		}
		for _, sm := range rm.ScopeMetrics {
			for _, m := range sm.Metrics {
				if m.Name != telemetry.MetricTunnelSessions {
					continue
				}
				g, ok := m.Data.(metricdata.Gauge[int64])
				if !ok || len(g.DataPoints) == 0 {
					t.Fatalf("unexpected metric data type for %s: %T", m.Name, m.Data)
				}
				dp := g.DataPoints[len(g.DataPoints)-1]
				// Enforce zero entity IDs in metric attributes (only replica allowed).
				for _, attr := range dp.Attributes.ToSlice() {
					if attr.Key != attribute.Key("replica") {
						t.Errorf("forbidden metric attribute %q on %s", attr.Key, m.Name)
					}
					if attr.Value.AsString() != "hub-obs-1" {
						t.Errorf("replica attr = %q, want hub-obs-1", attr.Value.AsString())
					}
				}
				return dp.Value, svcVersion
			}
		}
		t.Fatalf("metric %s not found in collected telemetry", telemetry.MetricTunnelSessions)
		return 0, svcVersion
	}

	val, svcVer := collectGauge()
	if val != 1 {
		t.Errorf("hugo.tunnel.sessions while connected = %d, want 1", val)
	}
	if svcVer != buildinfo.FullVersion() {
		t.Errorf("resource service.version = %q, want %q", svcVer, buildinfo.FullVersion())
	}

	client.close()
	waitForCondition(t, 3*time.Second, "session closed", func() bool {
		return h.Sessions().Count() == 0
	})
	valAfter, _ := collectGauge()
	if valAfter != 0 {
		t.Errorf("hugo.tunnel.sessions after disconnect = %d, want 0", valAfter)
	}

	logs := logBuf.String()
	if !strings.Contains(logs, `"msg":"tun.tun_hub"`) || !strings.Contains(logs, `"outcome":"connected"`) {
		t.Errorf("missing expected tun.tun_hub logs:\n%s", logs)
	}
	// Must never log private keys, signatures, or nonces.
	privB64 := base64.StdEncoding.EncodeToString(dev.priv)
	if strings.Contains(logs, privB64) || strings.Contains(logs, "signature") || strings.Contains(logs, "nonce") {
		t.Errorf("structured logs leaked sensitive handshake fields:\n%s", logs)
	}
}

// ============================================================================
// AC-6: CR-009 CAP-UPDATE-GATE version gate (HTTP 426 + WS 4426 + live evict)
// ============================================================================

func TestAC6_CR009VersionGateHandshakeAndLiveEviction(t *testing.T) {
	lookup := newMemoryDeviceLookup()
	bus := fakes.NewMemoryBus(ports.RealClock{})
	store := prodcapfake.NewVersionPolicyStore(ports.RealClock{})

	const (
		accountID = "01J0000000000000000000000A"
		deviceID  = "01J00000000000000000000071"
	)
	dev := newTestDevice(t, lookup, accountID, deviceID, nil)

	if err := store.UpsertPolicy(context.Background(), prodcap.ClientVersionPolicy{
		Platform:            prodcap.PlatformHugod,
		MinSupportedVersion: "0.2.0.0",
		RecommendedVersion:  "0.2.1.0",
		ForceUpdate:         true,
		UpdateURL:           "https://hugo.localtest.me/downloads",
		Message:             "Please update hugod",
		UpdatedBy:           "01J00000000000000000000001",
		UpdatedAt:           time.Now().UTC(),
	}); err != nil {
		t.Fatalf("UpsertPolicy: %v", err)
	}

	h := tunnelhub.New(tunnelhub.Config{
		Verifier:    authdevices.NewVerifier(lookup, nil),
		Bus:         bus,
		ServerName:  "hugo.localtest.me",
		VersionGate: tunnelhub.VersionPolicyGate{Store: store},
	})
	defer func() { _ = h.Close() }()

	mux := http.NewServeMux()
	mux.Handle("/api/v1/tunnel", h)
	srv := httptest.NewServer(mux)
	defer srv.Close()

	wsURL := "ws" + strings.TrimPrefix(srv.URL, "http") + "/api/v1/tunnel"

	// 1. Outdated client sending HTTP header rejected BEFORE WS upgrade with HTTP 426.
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	hdrs := http.Header{}
	hdrs.Set(tunnelhub.HeaderClientVersion, "0.1.0.0.dev")
	hdrs.Set(tunnelhub.HeaderClientPlatform, string(prodcap.PlatformHugod))
	_, resp, err := websocket.Dial(ctx, wsURL, &websocket.DialOptions{
		Subprotocols: []string{tunnelhub.Subprotocol},
		HTTPHeader:   hdrs,
	})
	if err == nil {
		t.Fatalf("expected HTTP 426 rejection for outdated header version")
	}
	if resp == nil || resp.StatusCode != http.StatusUpgradeRequired {
		t.Fatalf("HTTP status = %v, want 426 (err=%v)", resp, err)
	}

	// 2. Outdated client omitting HTTP header but reporting old version in AuthFrame -> WS close 4426.
	wsOld, _, err := websocket.Dial(ctx, wsURL, &websocket.DialOptions{Subprotocols: []string{tunnelhub.Subprotocol}})
	if err != nil {
		t.Fatalf("dial wsOld: %v", err)
	}
	defer func() { _ = wsOld.CloseNow() }()
	_, rawCh, err := wsOld.Read(ctx)
	if err != nil {
		t.Fatalf("read wsOld challenge: %v", err)
	}
	var ch tunnelhub.ChallengeFrame
	_ = json.Unmarshal(rawCh, &ch)
	nonce, _ := base64.StdEncoding.DecodeString(ch.Nonce)
	sig, _ := authdevices.SignChallenge(dev.priv, nonce, dev.id, ch.ServerName)
	authBytes, _ := json.Marshal(tunnelhub.AuthFrame{
		Type:      "auth",
		DeviceID:  dev.id,
		Signature: base64.StdEncoding.EncodeToString(sig),
		Version:   "0.1.5.0.000000000",
		Platform:  string(prodcap.PlatformHugod),
	})
	if err := wsOld.Write(ctx, websocket.MessageText, authBytes); err != nil {
		t.Fatalf("write wsOld auth: %v", err)
	}
	_, _, err = wsOld.Read(ctx)
	if got := websocket.CloseStatus(err); got != tunnelhub.CloseCodeForceUpdate {
		t.Fatalf("outdated handshake close code = %d, want 4426 (err=%v)", got, err)
	}
	if h.Sessions().Count() != 0 {
		t.Fatalf("outdated handshake registered a session")
	}

	// 3. Compliant client connects (0.2.1.0), then policy raises min_supported_version -> live WS 4426 eviction!
	wsLive, _, err := websocket.Dial(ctx, wsURL, &websocket.DialOptions{Subprotocols: []string{tunnelhub.Subprotocol}})
	if err != nil {
		t.Fatalf("dial wsLive: %v", err)
	}
	defer func() { _ = wsLive.CloseNow() }()
	_, rawCh2, err := wsLive.Read(ctx)
	if err != nil {
		t.Fatalf("read wsLive challenge: %v", err)
	}
	var ch2 tunnelhub.ChallengeFrame
	_ = json.Unmarshal(rawCh2, &ch2)
	nonce2, _ := base64.StdEncoding.DecodeString(ch2.Nonce)
	sig2, _ := authdevices.SignChallenge(dev.priv, nonce2, dev.id, ch2.ServerName)
	authBytes2, _ := json.Marshal(tunnelhub.AuthFrame{
		Type:      "auth",
		DeviceID:  dev.id,
		Signature: base64.StdEncoding.EncodeToString(sig2),
		Version:   "0.2.1.0.000000000",
		Platform:  string(prodcap.PlatformHugod),
	})
	if err := wsLive.Write(ctx, websocket.MessageText, authBytes2); err != nil {
		t.Fatalf("write wsLive auth: %v", err)
	}
	if _, _, err := wsLive.Read(ctx); err != nil {
		t.Fatalf("read wsLive ready: %v", err)
	}
	if h.Sessions().Count() != 1 {
		t.Fatalf("expected 1 active compliant session, got %d", h.Sessions().Count())
	}

	// Start reading on wsLive concurrently (matching a live hugod yamux reader)
	// so the WebSocket close handshake completes immediately upon eviction.
	readErrCh := make(chan error, 1)
	go func() {
		readCtx, cancelRead := context.WithTimeout(context.Background(), 3*time.Second)
		defer cancelRead()
		for {
			_, _, err := wsLive.Read(readCtx)
			if err != nil {
				readErrCh <- err
				return
			}
		}
	}()

	evicted, err := h.EvictOutdatedSessions(context.Background(), prodcap.PlatformHugod, "0.3.0.0.000000000")
	if err != nil {
		t.Fatalf("EvictOutdatedSessions: %v", err)
	}
	if evicted != 1 {
		t.Fatalf("EvictOutdatedSessions count = %d, want 1", evicted)
	}

	evictErr := <-readErrCh
	if got := websocket.CloseStatus(evictErr); got != tunnelhub.CloseCodeForceUpdate {
		t.Fatalf("live version eviction close code = %d, want 4426 (err=%v)", got, evictErr)
	}
	if h.Sessions().Count() != 0 {
		t.Fatalf("expected 0 sessions after version eviction, got %d", h.Sessions().Count())
	}
}

// ============================================================================
// AC-7: hugo-cloud WireApp RoleHub integration & fail-closed default
// ============================================================================

func TestAC7_CloudAppWireAppRoleHubAndFailClosed(t *testing.T) {
	// WireApp must be a no-op for non-hub roles (e.g. RoleAPI).
	noExportOpts := app.WithTelemetryOptions(
		telemetry.WithEndpoint("http://127.0.0.1:1"),
		telemetry.WithExportTimeout(50*time.Millisecond),
		telemetry.WithMetricInterval(time.Hour),
		telemetry.WithLogWriter(io.Discard),
		telemetry.WithWarningWriter(io.Discard),
		telemetry.WithSetGlobal(false),
		telemetry.WithDisableRetry(),
	)
	apiApp, err := app.New(context.Background(), app.Config{
		Role:    app.RoleAPI,
		Env:     "test",
		BaseURL: "https://hugo.localtest.me",
	}, noExportOpts, app.WithRegistrations(tunnelhub.WireApp))
	if err != nil {
		t.Fatalf("app.New(RoleAPI): %v", err)
	}
	defer func() { _ = apiApp.Close(context.Background()) }()
	if _, ok := apiApp.Repos.Lookup(tunnelhub.RepoNameHub); ok {
		t.Fatalf("WireApp unexpectedly registered tunnel.hub on RoleAPI")
	}

	// Boot RoleHub with tunnelhub.WireApp + in-memory bus.
	bus := fakes.NewMemoryBus(ports.RealClock{})
	hubApp, err := app.New(context.Background(), app.Config{
		Role:    app.RoleHub,
		Env:     "test",
		BaseURL: "https://hugo.localtest.me",
	}, noExportOpts, app.WithRegistrations(func(a *app.App) {
		a.Bus = bus
	}), app.WithRegistrations(tunnelhub.WireApp))
	if err != nil {
		t.Fatalf("app.New(RoleHub): %v", err)
	}
	defer func() { _ = hubApp.Close(context.Background()) }()

	rawHub, ok := hubApp.Repos.Lookup(tunnelhub.RepoNameHub)
	if !ok {
		t.Fatalf("RoleHub missing %s repo registration", tunnelhub.RepoNameHub)
	}
	h, ok := rawHub.(*tunnelhub.Hub)
	if !ok || h == nil {
		t.Fatalf("unexpected %s type %T", tunnelhub.RepoNameHub, rawHub)
	}
	if _, ok := hubApp.Repos.Lookup(tunnelhub.RepoNameSessions); !ok {
		t.Fatalf("RoleHub missing %s repo registration", tunnelhub.RepoNameSessions)
	}

	srv := httptest.NewServer(hubApp.Router)
	defer srv.Close()

	// Without devices.verifier registered, WebSocket upgrade fails closed with 4401.
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	wsURL := "ws" + strings.TrimPrefix(srv.URL, "http") + "/api/v1/tunnel"
	wsFail, _, err := websocket.Dial(ctx, wsURL, &websocket.DialOptions{Subprotocols: []string{tunnelhub.Subprotocol}})
	if err != nil {
		t.Fatalf("dial fail-closed hub: %v", err)
	}
	_, _, err = wsFail.Read(ctx)
	if got := websocket.CloseStatus(err); got != tunnelhub.CloseCodeUnauthorized {
		t.Fatalf("unconfigured verifier close code = %d, want 4401 (err=%v)", got, err)
	}
	_ = wsFail.CloseNow()

	// Register devices.verifier lazily on hubApp.Repos and authenticate a real device.
	lookup := newMemoryDeviceLookup()
	const (
		accountID = "01J0000000000000000000000A"
		deviceID  = "01J00000000000000000000081"
	)
	dev := newTestDevice(t, lookup, accountID, deviceID, nil)
	hubApp.Repos.Register("devices.verifier", authdevices.NewVerifier(lookup, nil))

	client := dialTunnelDevice(t, srv.URL, dev, nil)
	defer client.close()

	if _, err := h.Sessions().GetForAccount(accountID, deviceID); err != nil {
		t.Fatalf("authenticated device not registered in wired RoleHub: %v", err)
	}
}
