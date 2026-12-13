package routing_test

import (
	"bufio"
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
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/coder/websocket"
	"github.com/hashicorp/yamux"
	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/baggage"
	"go.opentelemetry.io/otel/propagation"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/trace"

	authdevices "github.com/hugo-ai/hugo/internal/auth/devices"
	"github.com/hugo-ai/hugo/internal/cloud/app"
	"github.com/hugo-ai/hugo/internal/httpx"
	storedevices "github.com/hugo-ai/hugo/internal/store/devices"
	"github.com/hugo-ai/hugo/internal/telemetry"
	tunnelhub "github.com/hugo-ai/hugo/internal/tunnel/hub"
	"github.com/hugo-ai/hugo/internal/tunnel/routing"
	"github.com/hugo-ai/hugo/pkg/ports"
	"github.com/hugo-ai/hugo/pkg/ports/core/conformance"
	"github.com/hugo-ai/hugo/pkg/ports/core/fakes"
	"github.com/hugo-ai/hugo/pkg/ports/prodcap"
)

// --- Shared test helpers ---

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

type replicaNode struct {
	id        string
	hub       *tunnelhub.Hub
	registry  *routing.Registry
	hopper    *routing.Hopper
	server    *httptest.Server
	runCancel context.CancelFunc
	runDone   chan struct{}
	logBuf    *syncBuffer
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

func newReplicaNode(
	t *testing.T,
	replicaID string,
	store routing.Store,
	verifier tunnelhub.ChallengeVerifier,
	clk ports.Clock,
	sharedSecret []byte,
	refreshInterval time.Duration,
) *replicaNode {
	t.Helper()

	logBuf := &syncBuffer{}
	logger := telemetry.NewLogger(
		"hugo-cloud-hub",
		telemetry.WithLogOutput(logBuf),
		telemetry.WithDisableOTelLogBridge(),
	)

	h := tunnelhub.New(tunnelhub.Config{
		Verifier:          verifier,
		Clock:             clk,
		Logger:            logger,
		ReplicaID:         replicaID,
		ServerName:        "hub.hugo.test",
		HandshakeTimeout:  5 * time.Second,
		KeepAliveInterval: 5 * time.Second,
		CloseGrace:        200 * time.Millisecond,
	})

	var (
		reg    *routing.Registry
		hopper *routing.Hopper
	)

	mux := http.NewServeMux()
	mux.Handle("/api/v1/tunnel", h)
	mux.HandleFunc(routing.InternalHopPath, func(w http.ResponseWriter, r *http.Request) {
		hopper.ServeHTTP(w, r)
	})
	mux.HandleFunc("/forward/", func(w http.ResponseWriter, r *http.Request) {
		// /forward/<deviceID>/<rest...>
		trimmed := strings.TrimPrefix(r.URL.Path, "/forward/")
		deviceID, rest, _ := strings.Cut(trimmed, "/")
		cloned := r.Clone(r.Context())
		if acct := strings.TrimSpace(r.Header.Get("X-Test-Account")); acct != "" {
			cloned = cloned.WithContext(ports.WithAccount(cloned.Context(), acct))
		}
		cloned.URL.Path = "/" + rest
		cloned.RequestURI = cloned.URL.RequestURI()
		hopper.ForwardHTTP(w, cloned, deviceID)
	})

	srv := httptest.NewServer(mux)

	var err error
	reg, err = routing.NewRegistry(routing.RegistryConfig{
		Store:           store,
		ReplicaID:       replicaID,
		ReplicaAddr:     srv.URL,
		TTL:             routing.DefaultTTL,
		RefreshInterval: refreshInterval,
		Clock:           clk,
		Logger:          logger,
	})
	if err != nil {
		srv.Close()
		t.Fatalf("NewRegistry(%s): %v", replicaID, err)
	}
	reg.AttachHub(h)

	hopper, err = routing.NewHopper(routing.HopConfig{
		Registry:              reg,
		LocalForwarder:        routing.NewHubLocalForwarder(h),
		SharedSecret:          sharedSecret,
		DialTimeout:           500 * time.Millisecond,
		ResponseHeaderTimeout: 2 * time.Second,
		Clock:                 clk,
		Logger:                logger,
	})
	if err != nil {
		srv.Close()
		t.Fatalf("NewHopper(%s): %v", replicaID, err)
	}

	runCtx, runCancel := context.WithCancel(context.Background())
	runDone := make(chan struct{})
	go func() {
		defer close(runDone)
		_ = reg.Run(runCtx)
	}()

	node := &replicaNode{
		id:        replicaID,
		hub:       h,
		registry:  reg,
		hopper:    hopper,
		server:    srv,
		runCancel: runCancel,
		runDone:   runDone,
		logBuf:    logBuf,
	}
	t.Cleanup(func() {
		runCancel()
		<-runDone
		_ = h.Close()
		srv.Close()
	})
	return node
}

type botTunnel struct {
	ws     *websocket.Conn
	ymx    *yamux.Session
	srv    *http.Server
	cancel context.CancelFunc
	ready  tunnelhub.ReadyFrame
}

func (b *botTunnel) close() {
	if b.srv != nil {
		_ = b.srv.Close()
	}
	if b.ymx != nil {
		_ = b.ymx.Close()
	}
	if b.ws != nil {
		_ = b.ws.Close(websocket.StatusNormalClosure, "bye")
	}
	if b.cancel != nil {
		b.cancel()
	}
}

func connectBotToReplica(t *testing.T, node *replicaNode, td testDevice, botHandler http.Handler) *botTunnel {
	t.Helper()

	ctx, cancel := context.WithCancel(context.Background())
	wsURL := "ws" + strings.TrimPrefix(node.server.URL, "http") + "/api/v1/tunnel"
	ws, _, err := websocket.Dial(ctx, wsURL, &websocket.DialOptions{
		Subprotocols: []string{tunnelhub.Subprotocol},
	})
	if err != nil {
		cancel()
		t.Fatalf("websocket.Dial(%s): %v", node.id, err)
	}

	_, chalRaw, err := ws.Read(ctx)
	if err != nil {
		cancel()
		_ = ws.CloseNow()
		t.Fatalf("read challenge: %v", err)
	}
	var chal tunnelhub.ChallengeFrame
	if err := json.Unmarshal(chalRaw, &chal); err != nil {
		cancel()
		_ = ws.CloseNow()
		t.Fatalf("unmarshal challenge: %v", err)
	}
	nonce, err := base64.StdEncoding.DecodeString(chal.Nonce)
	if err != nil {
		cancel()
		_ = ws.CloseNow()
		t.Fatalf("decode nonce: %v", err)
	}
	sig, err := authdevices.SignChallenge(td.priv, nonce, td.id, chal.ServerName)
	if err != nil {
		cancel()
		_ = ws.CloseNow()
		t.Fatalf("SignChallenge: %v", err)
	}

	authRaw, _ := json.Marshal(tunnelhub.AuthFrame{
		Type:      "auth",
		DeviceID:  td.id,
		Signature: base64.StdEncoding.EncodeToString(sig),
		Version:   td.version,
		Platform:  td.platform,
		BotIDs:    td.botIDs,
	})
	if err := ws.Write(ctx, websocket.MessageText, authRaw); err != nil {
		cancel()
		_ = ws.CloseNow()
		t.Fatalf("write auth: %v", err)
	}

	_, readyRaw, err := ws.Read(ctx)
	if err != nil {
		cancel()
		_ = ws.CloseNow()
		t.Fatalf("read ready: %v", err)
	}
	var ready tunnelhub.ReadyFrame
	if err := json.Unmarshal(readyRaw, &ready); err != nil {
		cancel()
		_ = ws.CloseNow()
		t.Fatalf("unmarshal ready: %v", err)
	}
	if ready.Type != "ready" {
		cancel()
		_ = ws.CloseNow()
		t.Fatalf("unexpected ready frame: %+v", ready)
	}

	ws.SetReadLimit(-1)
	netConn := websocket.NetConn(ctx, ws, websocket.MessageBinary)
	ymxCfg := yamux.DefaultConfig()
	ymxCfg.LogOutput = io.Discard
	ymx, err := yamux.Server(netConn, ymxCfg)
	if err != nil {
		cancel()
		_ = ws.CloseNow()
		t.Fatalf("yamux.Server: %v", err)
	}

	httpSrv := &http.Server{Handler: botHandler}
	go func() {
		_ = httpSrv.Serve(ymx)
	}()

	// Wait until the hub's OnSessionRegistered hook has written the route to Redis.
	deadline := time.Now().Add(2 * time.Second)
	for {
		if route, err := node.registry.Lookup(context.Background(), td.id); err == nil && route.SessionID == ready.SessionID {
			break
		}
		if time.Now().After(deadline) {
			cancel()
			_ = ymx.Close()
			t.Fatalf("timed out waiting for device %s route registration on %s", td.id, node.id)
		}
		time.Sleep(5 * time.Millisecond)
	}

	bt := &botTunnel{ws: ws, ymx: ymx, srv: httpSrv, cancel: cancel, ready: ready}
	t.Cleanup(bt.close)
	return bt
}

// --- AC-1: Two hub replicas, session on A, forward arrives at B, hopped to A and streams back ---

func TestAC1_TwoReplicasHopAndStream(t *testing.T) {
	clk := fakes.NewFakeClock(time.Date(2026, 12, 12, 15, 0, 0, 0, time.UTC))
	store := routing.NewMemoryStore(clk)
	lookup := newMemoryDeviceLookup()
	verifier := authdevices.NewVerifier(lookup, nil)
	secret := []byte("tun-routing-test-shared-secret-32b")

	hubA := newReplicaNode(t, "hub-a", store, verifier, clk, secret, 50*time.Millisecond)
	hubB := newReplicaNode(t, "hub-b", store, verifier, clk, secret, 50*time.Millisecond)

	td := newTestDevice(t, lookup, "acc_acme", "dev_acme_01", []string{"bot_atlas"})

	releaseChunk2 := make(chan struct{})
	var (
		gotMu      sync.Mutex
		gotURI     string
		gotHopAuth string
		gotHopDev  string
	)
	botHandler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotMu.Lock()
		gotURI = r.URL.RequestURI()
		gotHopAuth = r.Header.Get(routing.HeaderHopAuth)
		gotHopDev = r.Header.Get(routing.HeaderHopDevice)
		gotMu.Unlock()

		w.Header().Set("Content-Type", "text/event-stream")
		w.Header().Set("Cache-Control", "no-cache")
		w.Header().Set("X-Bot-Replica-Test", "from-atlas")
		w.WriteHeader(http.StatusOK)

		flusher, _ := w.(http.Flusher)
		_, _ = io.WriteString(w, "data: chunk-1\n\n")
		if flusher != nil {
			flusher.Flush()
		}

		// Hold chunk 2 until the client proves chunk 1 streamed through B immediately.
		select {
		case <-releaseChunk2:
		case <-r.Context().Done():
			return
		}
		_, _ = io.WriteString(w, "data: chunk-2\n\n")
		if flusher != nil {
			flusher.Flush()
		}
	})

	connectBotToReplica(t, hubA, td, botHandler)

	// Confirm session lives on A and NOT on B.
	if _, ok := hubA.hub.Sessions().Get(td.id); !ok {
		t.Fatalf("expected session on hubA")
	}
	if _, ok := hubB.hub.Sessions().Get(td.id); ok {
		t.Fatalf("expected no local session on hubB")
	}

	// Send forward request to hub B (which must hop to hub A and stream back).
	reqCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(reqCtx, http.MethodGet, hubB.server.URL+"/forward/"+td.id+"/api/v1/bots/bot_atlas/events?cursor=7", nil)
	if err != nil {
		t.Fatalf("NewRequest: %v", err)
	}
	req.Header.Set("X-Test-Account", "acc_acme")

	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("forward request to hubB failed: %v", err)
	}
	defer func() { _ = resp.Body.Close() }()

	if resp.StatusCode != http.StatusOK {
		body, _ := io.ReadAll(resp.Body)
		t.Fatalf("status = %d, want 200 (body=%s)", resp.StatusCode, string(body))
	}
	if got := resp.Header.Get("X-Bot-Replica-Test"); got != "from-atlas" {
		t.Fatalf("X-Bot-Replica-Test = %q, want from-atlas", got)
	}

	reader := bufio.NewReader(resp.Body)
	chunk1Ch := make(chan string, 1)
	go func() {
		line, rerr := reader.ReadString('\n')
		if rerr != nil {
			chunk1Ch <- "ERR:" + rerr.Error()
			return
		}
		chunk1Ch <- line
	}()

	// Chunk 1 MUST arrive before releaseChunk2 is closed (proving streaming, not buffering).
	select {
	case line := <-chunk1Ch:
		if line != "data: chunk-1\n" {
			t.Fatalf("first streamed line = %q, want %q", line, "data: chunk-1\n")
		}
	case <-time.After(2 * time.Second):
		close(releaseChunk2)
		t.Fatalf("timed out waiting for first streamed SSE chunk across replica hop")
	}

	// Now release chunk 2 and verify the remainder of the stream arrives.
	close(releaseChunk2)
	rest, err := io.ReadAll(reader)
	if err != nil {
		t.Fatalf("read remainder of stream: %v", err)
	}
	if !strings.Contains(string(rest), "data: chunk-2\n") {
		t.Fatalf("stream remainder = %q, want data: chunk-2", string(rest))
	}

	gotMu.Lock()
	defer gotMu.Unlock()
	if gotURI != "/api/v1/bots/bot_atlas/events?cursor=7" {
		t.Errorf("bot received URI %q, want /api/v1/bots/bot_atlas/events?cursor=7", gotURI)
	}
	if gotHopAuth != "" || gotHopDev != "" {
		t.Errorf("internal hop headers leaked to bot: auth=%q device=%q", gotHopAuth, gotHopDev)
	}
	if strings.Contains(hubA.logBuf.String(), string(secret)) || strings.Contains(hubB.logBuf.String(), string(secret)) {
		t.Errorf("shared hop secret leaked into logs")
	}
}

// --- AC-2: Holder died 31 s ago -> TTL expired -> 503 bot_offline rather than a hang ---

func TestAC2_HolderDiedTTLExpiredReturns503BotOffline(t *testing.T) {
	clk := fakes.NewFakeClock(time.Date(2026, 12, 12, 16, 0, 0, 0, time.UTC))
	store := routing.NewMemoryStore(clk)
	lookup := newMemoryDeviceLookup()
	verifier := authdevices.NewVerifier(lookup, nil)
	secret := []byte("tun-routing-test-shared-secret-32b")

	// Use a large ticker interval and drive RefreshHeld explicitly so fake-clock
	// time advances are 100% deterministic without race against wall-clock ticks.
	hubA := newReplicaNode(t, "hub-a", store, verifier, clk, secret, time.Hour)
	hubB := newReplicaNode(t, "hub-b", store, verifier, clk, secret, time.Hour)

	td := newTestDevice(t, lookup, "acc_acme", "dev_acme_02", []string{"bot_atlas"})
	botHandler := http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
		_, _ = io.WriteString(w, "ok")
	})
	connectBotToReplica(t, hubA, td, botHandler)

	// While holder A is alive and refreshes at +20 s, the 30 s TTL stays valid at +40 s.
	clk.Advance(20 * time.Second)
	if err := hubA.registry.RefreshHeld(context.Background()); err != nil {
		t.Fatalf("RefreshHeld: %v", err)
	}
	clk.Advance(20 * time.Second) // 20 s since refresh < 30 s TTL
	if route, err := hubB.registry.Lookup(context.Background(), td.id); err != nil || route.ReplicaID != "hub-a" {
		t.Fatalf("expected route to remain valid after refresh, got route=%+v err=%v", route, err)
	}

	// Simulate holder A hard-crashing (SIGKILL): stop its refresh loop and close
	// its listener WITHOUT calling Unregister so the Redis key is left behind.
	hubA.runCancel()
	<-hubA.runDone
	hubA.server.Close()

	// Advance clock by 31 s (> 30 s TTL) so the Redis lease expires.
	clk.Advance(31 * time.Second)

	reqCtx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(reqCtx, http.MethodGet, hubB.server.URL+"/forward/"+td.id+"/api/v1/bots/bot_atlas/runs", nil)
	if err != nil {
		t.Fatalf("NewRequest: %v", err)
	}
	req.Header.Set("X-Test-Account", "acc_acme")

	start := time.Now()
	resp, err := http.DefaultClient.Do(req)
	elapsed := time.Since(start)
	if err != nil {
		t.Fatalf("forward request failed: %v", err)
	}
	defer func() { _ = resp.Body.Close() }()

	if elapsed > time.Second {
		t.Fatalf("forward took %s, expected immediate 503 bot_offline rather than a hang", elapsed)
	}
	if resp.StatusCode != http.StatusServiceUnavailable {
		t.Fatalf("status = %d, want 503", resp.StatusCode)
	}
	if ct := resp.Header.Get("Content-Type"); !strings.HasPrefix(ct, httpx.ContentTypeProblemJSON) {
		t.Fatalf("Content-Type = %q, want %s", ct, httpx.ContentTypeProblemJSON)
	}
	var prob httpx.Problem
	if err := json.NewDecoder(resp.Body).Decode(&prob); err != nil {
		t.Fatalf("decode problem: %v", err)
	}
	if prob.Code != httpx.CodeBotOffline || prob.Status != http.StatusServiceUnavailable {
		t.Fatalf("problem = %+v, want status=503 code=%q", prob, httpx.CodeBotOffline)
	}

	// Also verify: if holder dies BEFORE the 30 s TTL expires (stale Redis entry
	// pointing at a dead listener), hub B still returns 503 bot_offline fast.
	t.Run("dead_holder_before_ttl_expiry_fails_fast", func(t *testing.T) {
		deadHub := newReplicaNode(t, "hub-dead", store, verifier, clk, secret, time.Hour)
		tdDead := newTestDevice(t, lookup, "acc_acme", "dev_acme_03", []string{"bot_atlas"})
		connectBotToReplica(t, deadHub, tdDead, botHandler)

		deadHub.runCancel()
		<-deadHub.runDone
		deadHub.server.Close()

		// Only 5 s elapsed: Redis still holds the route, but peer is unreachable.
		clk.Advance(5 * time.Second)
		ctx2, cancel2 := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel2()
		r2, _ := http.NewRequestWithContext(ctx2, http.MethodGet, hubB.server.URL+"/forward/"+tdDead.id+"/api/v1/bots/bot_atlas/runs", nil)
		r2.Header.Set("X-Test-Account", "acc_acme")
		resp2, err := http.DefaultClient.Do(r2)
		if err != nil {
			t.Fatalf("forward request failed: %v", err)
		}
		defer func() { _ = resp2.Body.Close() }()
		if resp2.StatusCode != http.StatusServiceUnavailable {
			t.Fatalf("status = %d, want 503", resp2.StatusCode)
		}
		var p2 httpx.Problem
		if err := json.NewDecoder(resp2.Body).Decode(&p2); err != nil {
			t.Fatalf("decode problem: %v", err)
		}
		if p2.Code != httpx.CodeBotOffline {
			t.Fatalf("code = %q, want %q", p2.Code, httpx.CodeBotOffline)
		}
	})
}

// --- AC-3: Auth, tenant isolation, CAS ownership, loop guard, RedisStore, WireApp ---

type fakeEvalBackend struct {
	mu    sync.Mutex
	clock ports.Clock
	items map[string]struct {
		val       string
		expiresAt time.Time
	}
	closed bool
}

func newFakeEvalBackend(clk ports.Clock) *fakeEvalBackend {
	return &fakeEvalBackend{
		clock: clk,
		items: make(map[string]struct {
			val       string
			expiresAt time.Time
		}),
	}
}

func (f *fakeEvalBackend) Ping(context.Context) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.closed {
		return errors.New("closed")
	}
	return nil
}

func (f *fakeEvalBackend) Del(_ context.Context, keys ...string) (int64, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	var n int64
	for _, k := range keys {
		if _, ok := f.items[k]; ok {
			delete(f.items, k)
			n++
		}
	}
	return n, nil
}

func (f *fakeEvalBackend) Eval(_ context.Context, script string, keys []string, args ...string) (any, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.closed {
		return nil, errors.New("closed")
	}
	now := f.clock.Now().UTC()
	key := keys[0]
	if it, ok := f.items[key]; ok && !now.Before(it.expiresAt) {
		delete(f.items, key)
	}
	switch {
	case strings.Contains(script, "'NX'"):
		if _, exists := f.items[key]; exists {
			return int64(0), nil
		}
		ms, _ := strconv.ParseInt(args[1], 10, 64)
		f.items[key] = struct {
			val       string
			expiresAt time.Time
		}{val: args[0], expiresAt: now.Add(time.Duration(ms) * time.Millisecond)}
		return int64(1), nil
	case strings.Contains(script, "redis.call('SET'"):
		ms, _ := strconv.ParseInt(args[1], 10, 64)
		f.items[key] = struct {
			val       string
			expiresAt time.Time
		}{val: args[0], expiresAt: now.Add(time.Duration(ms) * time.Millisecond)}
		return int64(1), nil
	case strings.Contains(script, "PEXPIRE"):
		it, ok := f.items[key]
		if !ok || it.val != args[0] {
			return int64(0), nil
		}
		ms, _ := strconv.ParseInt(args[1], 10, 64)
		it.expiresAt = now.Add(time.Duration(ms) * time.Millisecond)
		f.items[key] = it
		return int64(1), nil
	case strings.Contains(script, "redis.call('DEL'"):
		it, ok := f.items[key]
		if !ok || it.val != args[0] {
			return int64(0), nil
		}
		delete(f.items, key)
		return int64(1), nil
	default:
		it, ok := f.items[key]
		if !ok {
			return nil, nil
		}
		return it.val, nil
	}
}

func (f *fakeEvalBackend) Close() error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.closed = true
	return nil
}

func TestAC3_AuthTenantIsolationCASLoopGuardAndRedisStore(t *testing.T) {
	clk := fakes.NewFakeClock(time.Date(2026, 12, 12, 17, 0, 0, 0, time.UTC))
	store := routing.NewMemoryStore(clk)
	lookup := newMemoryDeviceLookup()
	verifier := authdevices.NewVerifier(lookup, nil)
	secret := []byte("tun-routing-ac3-secret-32-bytes!!")

	hubA := newReplicaNode(t, "hub-a", store, verifier, clk, secret, time.Hour)
	hubB := newReplicaNode(t, "hub-b", store, verifier, clk, secret, time.Hour)

	td := newTestDevice(t, lookup, "acc_acme", "dev_acme_ac3", []string{"bot_atlas"})
	connectBotToReplica(t, hubA, td, http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
		_, _ = io.WriteString(w, "ok-ac3")
	}))

	t.Run("unauthenticated_and_tampered_hop_rejected_401", func(t *testing.T) {
		// No auth header
		req, _ := http.NewRequest(http.MethodGet, hubA.server.URL+routing.InternalHopPath, nil)
		req.Header.Set(routing.HeaderHopDevice, td.id)
		req.Header.Set(routing.HeaderHopTargetURI, "/api/v1/bots")
		req.Header.Set(routing.HeaderHopCount, "1")
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatalf("Do: %v", err)
		}
		_ = resp.Body.Close()
		if resp.StatusCode != http.StatusUnauthorized {
			t.Fatalf("unauthenticated hop status = %d, want 401", resp.StatusCode)
		}

		// Wrong shared secret
		wrongHopper, err := routing.NewHopper(routing.HopConfig{
			Registry:     hubB.registry,
			SharedSecret: []byte("wrong-secret"),
			Clock:        clk,
		})
		if err != nil {
			t.Fatalf("NewHopper: %v", err)
		}
		rec := httptest.NewRecorder()
		fwdReq := httptest.NewRequest(http.MethodGet, "/api/v1/bots", nil)
		fwdReq = fwdReq.WithContext(ports.WithAccount(fwdReq.Context(), "acc_acme"))
		if err := wrongHopper.Forward(rec, fwdReq, td.id); err != nil {
			t.Fatalf("wrongHopper.Forward returned err %v, expected 401 response from peer", err)
		}
		if rec.Code != http.StatusUnauthorized {
			t.Fatalf("wrong-secret hop status = %d, want 401", rec.Code)
		}
	})

	t.Run("client_spoofed_hop_headers_ignored", func(t *testing.T) {
		req, _ := http.NewRequest(http.MethodGet, hubB.server.URL+"/forward/"+td.id+"/api/v1/bots", nil)
		req.Header.Set("X-Test-Account", "acc_acme")
		// External client attempts DoS via spoofed hop count & forged auth
		req.Header.Set(routing.HeaderHopCount, "99")
		req.Header.Set(routing.HeaderHopAuth, "v1.0.deadbeef")
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatalf("Do: %v", err)
		}
		defer func() { _ = resp.Body.Close() }()
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("status = %d, want 200 (client spoofed hop headers must be ignored)", resp.StatusCode)
		}
	})

	t.Run("cross_tenant_route_isolation", func(t *testing.T) {
		if _, err := hubB.registry.LookupForAccount(context.Background(), "acc_globex", td.id); !errors.Is(err, ports.ErrNotFound) {
			t.Fatalf("LookupForAccount(acc_globex) err = %v, want ErrNotFound", err)
		}
		req, _ := http.NewRequest(http.MethodGet, hubB.server.URL+"/forward/"+td.id+"/api/v1/bots", nil)
		req.Header.Set("X-Test-Account", "acc_globex")
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatalf("Do: %v", err)
		}
		defer func() { _ = resp.Body.Close() }()
		if resp.StatusCode != http.StatusServiceUnavailable {
			t.Fatalf("cross-tenant forward status = %d, want 503 bot_offline", resp.StatusCode)
		}
	})

	t.Run("stale_replica_unregister_does_not_clobber_new_holder", func(t *testing.T) {
		infoOld := tunnelhub.SessionInfo{ID: "ts_old", DeviceID: "dev_move", AccountID: "acc_acme"}
		infoNew := tunnelhub.SessionInfo{ID: "ts_new", DeviceID: "dev_move", AccountID: "acc_acme"}

		if err := hubA.registry.Register(context.Background(), infoOld); err != nil {
			t.Fatalf("hubA.Register: %v", err)
		}
		if err := hubB.registry.Register(context.Background(), infoNew); err != nil {
			t.Fatalf("hubB.Register: %v", err)
		}
		// Late disconnect on A must NOT delete B's live route.
		if err := hubA.registry.Unregister(context.Background(), infoOld); err != nil {
			t.Fatalf("hubA.Unregister: %v", err)
		}
		route, err := hubA.registry.Lookup(context.Background(), "dev_move")
		if err != nil || route.ReplicaID != "hub-b" || route.SessionID != "ts_new" {
			t.Fatalf("route after stale unregister = %+v, err=%v; want hub-b/ts_new", route, err)
		}
		// RefreshHeld on A must prune its stale entry without touching B's route.
		if err := hubA.registry.RefreshHeld(context.Background()); err != nil {
			t.Fatalf("hubA.RefreshHeld: %v", err)
		}
	})

	t.Run("redis_store_lua_semantics", func(t *testing.T) {
		backend := newFakeEvalBackend(clk)
		rs, err := routing.NewRedisStore(backend)
		if err != nil {
			t.Fatalf("NewRedisStore: %v", err)
		}
		reg, err := routing.NewRegistry(routing.RegistryConfig{
			Store:       rs,
			ReplicaID:   "hub-redis",
			ReplicaAddr: "http://10.0.0.9:8080",
			Clock:       clk,
		})
		if err != nil {
			t.Fatalf("NewRegistry(RedisStore): %v", err)
		}
		info := tunnelhub.SessionInfo{ID: "ts_r1", DeviceID: "dev_redis", AccountID: "acc_acme"}
		if err := reg.Register(context.Background(), info); err != nil {
			t.Fatalf("Register: %v", err)
		}
		if route, err := reg.Lookup(context.Background(), "dev_redis"); err != nil || route.Address != "http://10.0.0.9:8080" {
			t.Fatalf("Lookup: route=%+v err=%v", route, err)
		}
		clk.Advance(20 * time.Second)
		if err := reg.RefreshHeld(context.Background()); err != nil {
			t.Fatalf("RefreshHeld: %v", err)
		}
		clk.Advance(20 * time.Second)
		if _, err := reg.Lookup(context.Background(), "dev_redis"); err != nil {
			t.Fatalf("Lookup after refresh: %v", err)
		}
		clk.Advance(31 * time.Second)
		if _, err := reg.Lookup(context.Background(), "dev_redis"); !errors.Is(err, ports.ErrNotFound) {
			t.Fatalf("Lookup after 31s expiry = %v, want ErrNotFound", err)
		}
		_ = rs.Close()
	})

	t.Run("wire_app_registers_registry_and_hopper", func(t *testing.T) {
		secStore := fakes.NewMemorySecrets(map[string]string{
			"env:HOSTNAME":                 "hub-wire-1",
			"env:HUGO_TUNNEL_REPLICA_ADDR": "http://10.0.1.5:8080",
			"env:HUGO_TUNNEL_HOP_SECRET":   "wire-test-hop-secret",
		})
		a, err := app.New(
			context.Background(),
			app.Config{
				Role:     app.RoleHub,
				RedisURL: "redis://127.0.0.1:6379/0",
			},
			app.WithSecrets(secStore),
			app.WithTelemetryOptions(
				telemetry.WithEndpoint("http://127.0.0.1:1"),
				telemetry.WithDisableRetry(),
				telemetry.WithExportTimeout(50*time.Millisecond),
				telemetry.WithLogWriter(io.Discard),
				telemetry.WithWarningWriter(io.Discard),
				telemetry.WithSetGlobal(false),
			),
			app.WithRegistrations(tunnelhub.WireApp, routing.WireApp),
		)
		if err != nil {
			t.Fatalf("app.New: %v", err)
		}
		defer func() { _ = a.Close(context.Background()) }()

		if _, ok := a.Repos.Lookup(routing.RepoNameRegistry); !ok {
			t.Fatalf("missing %s registration", routing.RepoNameRegistry)
		}
		if _, ok := a.Repos.Lookup(routing.RepoNameHopper); !ok {
			t.Fatalf("missing %s registration", routing.RepoNameHopper)
		}
	})
}

// --- Round 1 Bugbot Regression Tests (Findings 1-9) ---

// Finding 1: Wired Hopper has LocalForwarder fallback, SetLocalForwarder, and mounted hop route on RoleHub.
func TestBugbot_1_WiredHopperLocalForwarderAndMountedHopRoute(t *testing.T) {
	secStore := fakes.NewMemorySecrets(map[string]string{
		"env:HOSTNAME":                 "hub-wired-1",
		"env:HUGO_TUNNEL_REPLICA_ADDR": "http://127.0.0.1:8080",
		"env:HUGO_TUNNEL_HOP_SECRET":   "wired-hop-secret-32-bytes-long!!",
	})
	a, err := app.New(
		context.Background(),
		app.Config{
			Role:     app.RoleHub,
			RedisURL: "redis://127.0.0.1:6379/0",
		},
		app.WithSecrets(secStore),
		app.WithTelemetryOptions(
			telemetry.WithEndpoint("http://127.0.0.1:1"),
			telemetry.WithDisableRetry(),
			telemetry.WithExportTimeout(50*time.Millisecond),
			telemetry.WithLogWriter(io.Discard),
			telemetry.WithWarningWriter(io.Discard),
			telemetry.WithSetGlobal(false),
		),
		app.WithRegistrations(tunnelhub.WireApp, routing.WireApp),
	)
	if err != nil {
		t.Fatalf("app.New: %v", err)
	}
	defer func() { _ = a.Close(context.Background()) }()

	if a.HubHopHandler == nil {
		t.Fatalf("expected WireApp on RoleHub to attach a.HubHopHandler")
	}

	// Verify /internal/tunnel/hop is mounted on RoleHub's Chi router (unauthenticated -> 401, not 404).
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, routing.InternalHopPath, nil)
	a.Router.ServeHTTP(rec, req)
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("GET %s on RoleHub router status = %d, want 401 (route must be mounted)", routing.InternalHopPath, rec.Code)
	}

	// Verify wired Hopper + SetLocalForwarder dispatch through RoleHub's mounted route.
	rawHopper, ok := a.Repos.Lookup(routing.RepoNameHopper)
	if !ok {
		t.Fatalf("missing hopper repo registration")
	}
	hopper, ok := rawHopper.(*routing.Hopper)
	if !ok || hopper == nil {
		t.Fatalf("unexpected hopper type %T", rawHopper)
	}

	var calledDevice string
	customFwd := forwarderFunc(func(w http.ResponseWriter, r *http.Request, deviceID string) error {
		calledDevice = deviceID
		w.Header().Set("X-Local-Fwd", "custom")
		w.WriteHeader(http.StatusOK)
		_, _ = io.WriteString(w, "via-custom-local:"+r.URL.RequestURI())
		return nil
	})
	hopper.SetLocalForwarder(customFwd)

	// Send an authenticated hop from a peer Hopper directly into RoleHub's Chi router.
	clk := fakes.NewFakeClock(time.Date(2026, 12, 12, 18, 0, 0, 0, time.UTC))
	routerSrv := httptest.NewServer(a.Router)
	defer routerSrv.Close()

	peerStore := routing.NewMemoryStore(clk)
	regTarget, err := routing.NewRegistry(routing.RegistryConfig{
		Store:       peerStore,
		ReplicaID:   "hub:hub-wired-1",
		ReplicaAddr: routerSrv.URL,
		Clock:       clk,
	})
	if err != nil {
		t.Fatalf("NewRegistry(target): %v", err)
	}
	if err := regTarget.Register(context.Background(), tunnelhub.SessionInfo{
		ID:        "ts_wired",
		DeviceID:  "dev_wired",
		AccountID: "acc_acme",
	}); err != nil {
		t.Fatalf("Register(target): %v", err)
	}

	regPeer, err := routing.NewRegistry(routing.RegistryConfig{
		Store:       peerStore,
		ReplicaID:   "api:peer-1",
		ReplicaAddr: "http://127.0.0.1:9999",
		Clock:       clk,
	})
	if err != nil {
		t.Fatalf("NewRegistry(peer): %v", err)
	}
	// Use real clock on peer so the wired app's RealClock accepts the HMAC timestamp.
	peerHopper, err := routing.NewHopper(routing.HopConfig{
		Registry:     regPeer,
		SharedSecret: []byte("wired-hop-secret-32-bytes-long!!"),
	})
	if err != nil {
		t.Fatalf("NewHopper(peer): %v", err)
	}

	fwdRec := httptest.NewRecorder()
	fwdReq := httptest.NewRequest(http.MethodPost, "/api/v1/bots/bot_atlas/ping?k=1", strings.NewReader("hi"))
	fwdReq = fwdReq.WithContext(ports.WithAccount(fwdReq.Context(), "acc_acme"))
	if err := peerHopper.Forward(fwdRec, fwdReq, "dev_wired"); err != nil {
		t.Fatalf("peerHopper.Forward -> wired RoleHub router failed: %v", err)
	}
	if fwdRec.Code != http.StatusOK || calledDevice != "dev_wired" || fwdRec.Body.String() != "via-custom-local:/api/v1/bots/bot_atlas/ping?k=1" {
		t.Fatalf("unexpected wired hop response: status=%d device=%q body=%q", fwdRec.Code, calledDevice, fwdRec.Body.String())
	}

	// Clearing custom LocalForwarder restores the hub fallback (which returns ErrBotOffline when dev_wired has no hub session).
	hopper.SetLocalForwarder(nil)
	fwdRec2 := httptest.NewRecorder()
	fwdReq2 := httptest.NewRequest(http.MethodGet, "/api/v1/bots", nil)
	fwdReq2 = fwdReq2.WithContext(ports.WithAccount(fwdReq2.Context(), "acc_acme"))
	if err := peerHopper.Forward(fwdRec2, fwdReq2, "dev_wired"); !errors.Is(err, ports.ErrBotOffline) {
		t.Fatalf("after clearing custom LocalForwarder, err = %v, want ErrBotOffline (from hub fallback)", err)
	}
}

type forwarderFunc func(w http.ResponseWriter, r *http.Request, deviceID string) error

func (f forwarderFunc) Forward(w http.ResponseWriter, r *http.Request, deviceID string) error {
	return f(w, r, deviceID)
}

// Finding 2: gsm: secret references are expanded via a.Secrets / Config.SecretIDs and fail closed.
func TestBugbot_2_HopSecretGSMExpansionAndFailClosed(t *testing.T) {
	newTestApp := func(t *testing.T, cfg app.Config, secrets ports.Secrets) *app.App {
		t.Helper()
		a, err := app.New(
			context.Background(),
			cfg,
			app.WithSecrets(secrets),
			app.WithTelemetryOptions(
				telemetry.WithEndpoint("http://127.0.0.1:1"),
				telemetry.WithDisableRetry(),
				telemetry.WithExportTimeout(50*time.Millisecond),
				telemetry.WithLogWriter(io.Discard),
				telemetry.WithWarningWriter(io.Discard),
				telemetry.WithSetGlobal(false),
			),
			app.WithRegistrations(routing.WireApp),
		)
		if err != nil {
			t.Fatalf("app.New: %v", err)
		}
		t.Cleanup(func() { _ = a.Close(context.Background()) })
		return a
	}

	t.Run("expands_explicit_gsm_env_ref_and_never_uses_literal_gsm", func(t *testing.T) {
		secStore := fakes.NewMemorySecrets(map[string]string{
			"env:HOSTNAME":                 "hub-gsm-1",
			"env:HUGO_TUNNEL_REPLICA_ADDR": "http://127.0.0.1:8080",
			"env:HUGO_TUNNEL_HOP_SECRET":   "gsm:hugo-hop-secret",
			"gsm:hugo-hop-secret":          "expanded-real-hmac-key-999",
		})
		a := newTestApp(t, app.Config{
			Role:     app.RoleHub,
			Env:      "local",
			RedisURL: "redis://127.0.0.1:6379/0",
		}, secStore)

		rawHopper, ok := a.Repos.Lookup(routing.RepoNameHopper)
		if !ok {
			t.Fatalf("expected Hopper registered after expanding gsm: secret ref")
		}
		hopper := rawHopper.(*routing.Hopper)
		hopper.SetLocalForwarder(forwarderFunc(func(w http.ResponseWriter, _ *http.Request, _ string) error {
			w.WriteHeader(http.StatusOK)
			_, _ = io.WriteString(w, "ok-gsm")
			return nil
		}))

		srv := httptest.NewServer(a.Router)
		defer srv.Close()

		store := routing.NewMemoryStore(ports.RealClock{})
		regTarget, _ := routing.NewRegistry(routing.RegistryConfig{Store: store, ReplicaID: "hub:hub-gsm-1", ReplicaAddr: srv.URL})
		_ = regTarget.Register(context.Background(), tunnelhub.SessionInfo{ID: "ts1", DeviceID: "dev1", AccountID: "acc_acme"})
		regPeer, _ := routing.NewRegistry(routing.RegistryConfig{Store: store, ReplicaID: "api:peer", ReplicaAddr: "http://127.0.0.1:9"})

		// Expanded secret succeeds.
		goodPeer, err := routing.NewHopper(routing.HopConfig{Registry: regPeer, SharedSecret: []byte("expanded-real-hmac-key-999")})
		if err != nil {
			t.Fatalf("NewHopper(good): %v", err)
		}
		rec := httptest.NewRecorder()
		req := httptest.NewRequest(http.MethodGet, "/ok", nil)
		req = req.WithContext(ports.WithAccount(req.Context(), "acc_acme"))
		if err := goodPeer.Forward(rec, req, "dev1"); err != nil || rec.Code != http.StatusOK {
			t.Fatalf("expanded gsm secret hop = status %d err=%v, want 200", rec.Code, err)
		}

		// Direct NewHopper with unexpanded gsm: literal is rejected.
		if _, err := routing.NewHopper(routing.HopConfig{Registry: regPeer, SharedSecret: []byte("gsm:hugo-hop-secret")}); !errors.Is(err, ports.ErrInvalidSecretRef) {
			t.Fatalf("NewHopper(gsm:...) err = %v, want ErrInvalidSecretRef", err)
		}
	})

	t.Run("expands_config_secret_ids_in_non_local_env", func(t *testing.T) {
		secStore := fakes.NewMemorySecrets(map[string]string{
			"env:HOSTNAME":                 "hub-gsm-2",
			"env:HUGO_TUNNEL_REPLICA_ADDR": "http://127.0.0.1:8080",
			"gsm:hugo-dev-hop-secret":      "secret-from-secret-ids-map",
		})
		a := newTestApp(t, app.Config{
			Role:     app.RoleHub,
			Env:      "dev",
			RedisURL: "redis://127.0.0.1:6379/0",
			SecretIDs: map[string]string{
				"HUGO_TUNNEL_HOP_SECRET": "hugo-dev-hop-secret",
			},
		}, secStore)

		if _, ok := a.Repos.Lookup(routing.RepoNameHopper); !ok {
			t.Fatalf("expected Hopper registered via Config.SecretIDs in non-local env")
		}
	})

	t.Run("fails_closed_on_unresolvable_bare_or_nested_gsm_ref", func(t *testing.T) {
		cases := []struct {
			name    string
			secrets map[string]string
		}{
			{
				name: "missing_gsm_entry",
				secrets: map[string]string{
					"env:HOSTNAME":                 "hub-fail-1",
					"env:HUGO_TUNNEL_REPLICA_ADDR": "http://127.0.0.1:8080",
					"env:HUGO_TUNNEL_HOP_SECRET":   "gsm:does-not-exist",
				},
			},
			{
				name: "bare_gsm_prefix",
				secrets: map[string]string{
					"env:HOSTNAME":                 "hub-fail-2",
					"env:HUGO_TUNNEL_REPLICA_ADDR": "http://127.0.0.1:8080",
					"env:HUGO_TUNNEL_HOP_SECRET":   "GSM:   ",
				},
			},
			{
				name: "nested_gsm_ref",
				secrets: map[string]string{
					"env:HOSTNAME":                 "hub-fail-3",
					"env:HUGO_TUNNEL_REPLICA_ADDR": "http://127.0.0.1:8080",
					"env:HUGO_TUNNEL_HOP_SECRET":   "gsm:outer",
					"gsm:outer":                    "gsm:inner",
				},
			},
		}
		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				a := newTestApp(t, app.Config{
					Role:     app.RoleHub,
					Env:      "dev",
					RedisURL: "redis://127.0.0.1:6379/0",
				}, fakes.NewMemorySecrets(tc.secrets))
				if _, ok := a.Repos.Lookup(routing.RepoNameHopper); ok {
					t.Fatalf("Hopper must NOT be registered when gsm secret ref cannot be expanded (%s)", tc.name)
				}
				if a.HubHopHandler != nil {
					t.Fatalf("HubHopHandler must remain nil on invalid gsm secret (%s)", tc.name)
				}
			})
		}
	})
}

// Finding 3: Role-scoped default ReplicaID (no api/hub collision) and IPv6/loopback ReplicaAddr.
func TestBugbot_3_RoleScopedReplicaIDAndReplicaAddr(t *testing.T) {
	wireAndGetRegistry := func(t *testing.T, cfg app.Config, env map[string]string) *routing.Registry {
		t.Helper()
		a, err := app.New(
			context.Background(),
			cfg,
			app.WithSecrets(fakes.NewMemorySecrets(env)),
			app.WithTelemetryOptions(
				telemetry.WithEndpoint("http://127.0.0.1:1"),
				telemetry.WithDisableRetry(),
				telemetry.WithExportTimeout(50*time.Millisecond),
				telemetry.WithLogWriter(io.Discard),
				telemetry.WithWarningWriter(io.Discard),
				telemetry.WithSetGlobal(false),
			),
			app.WithRegistrations(routing.WireApp),
		)
		if err != nil {
			t.Fatalf("app.New(%s): %v", cfg.Role, err)
		}
		t.Cleanup(func() { _ = a.Close(context.Background()) })
		raw, ok := a.Repos.Lookup(routing.RepoNameRegistry)
		if !ok {
			t.Fatalf("missing registry for role %s", cfg.Role)
		}
		return raw.(*routing.Registry)
	}

	t.Run("co_located_api_and_hub_same_hostname_have_distinct_replica_ids", func(t *testing.T) {
		sharedEnv := map[string]string{
			"env:HOSTNAME": "devbox-shared",
		}
		apiReg := wireAndGetRegistry(t, app.Config{
			Role:       app.RoleAPI,
			ListenAddr: ":8080",
			RedisURL:   "redis://127.0.0.1:6379/0",
		}, sharedEnv)
		hubReg := wireAndGetRegistry(t, app.Config{
			Role:       app.RoleHub,
			ListenAddr: ":8081",
			RedisURL:   "redis://127.0.0.1:6379/0",
		}, sharedEnv)

		if apiReg.ReplicaID() != "api:devbox-shared" {
			t.Fatalf("api ReplicaID = %q, want api:devbox-shared", apiReg.ReplicaID())
		}
		if hubReg.ReplicaID() != "hub:devbox-shared" {
			t.Fatalf("hub ReplicaID = %q, want hub:devbox-shared", hubReg.ReplicaID())
		}
		if apiReg.ReplicaID() == hubReg.ReplicaID() {
			t.Fatalf("co-located API and Hub must never collide on ReplicaID")
		}
	})

	t.Run("ipv6_pod_ip_bracketed_and_loopback_fallbacks", func(t *testing.T) {
		cases := []struct {
			name       string
			listenAddr string
			env        map[string]string
			wantAddr   string
		}{
			{
				name:       "ipv6_pod_ip",
				listenAddr: ":9090",
				env:        map[string]string{"env:HOSTNAME": "pod-v6", "env:POD_IP": "fd00::12"},
				wantAddr:   "http://[fd00::12]:9090",
			},
			{
				name:       "ipv4_pod_ip",
				listenAddr: ":8080",
				env:        map[string]string{"env:HOSTNAME": "pod-v4", "env:POD_IP": "10.24.0.7"},
				wantAddr:   "http://10.24.0.7:8080",
			},
			{
				name:       "loopback_ipv4_fallback",
				listenAddr: ":8085",
				env:        map[string]string{"env:HOSTNAME": "local-hub"},
				wantAddr:   "http://127.0.0.1:8085",
			},
			{
				name:       "loopback_ipv6_wildcard_fallback",
				listenAddr: "[::]:8086",
				env:        map[string]string{"env:HOSTNAME": "local-hub-v6"},
				wantAddr:   "http://[::1]:8086",
			},
		}
		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				reg := wireAndGetRegistry(t, app.Config{
					Role:       app.RoleHub,
					ListenAddr: tc.listenAddr,
					RedisURL:   "redis://127.0.0.1:6379/0",
				}, tc.env)
				if reg.ReplicaAddr() != tc.wantAddr {
					t.Fatalf("ReplicaAddr = %q, want %q", reg.ReplicaAddr(), tc.wantAddr)
				}
			})
		}
	})
}

type flakyStore struct {
	mu       sync.Mutex
	inner    *routing.MemoryStore
	failSets bool
}

func (f *flakyStore) Set(ctx context.Context, key, value string, ttl time.Duration) error {
	f.mu.Lock()
	fail := f.failSets
	f.mu.Unlock()
	if fail {
		return errors.New("redis temporarily unavailable")
	}
	return f.inner.Set(ctx, key, value, ttl)
}

func (f *flakyStore) SetIfAbsent(ctx context.Context, key, value string, ttl time.Duration) (bool, error) {
	f.mu.Lock()
	fail := f.failSets
	f.mu.Unlock()
	if fail {
		return false, errors.New("redis temporarily unavailable")
	}
	return f.inner.SetIfAbsent(ctx, key, value, ttl)
}

func (f *flakyStore) Get(ctx context.Context, key string) (string, bool, error) {
	return f.inner.Get(ctx, key)
}

func (f *flakyStore) CompareAndRefresh(ctx context.Context, key, expected string, ttl time.Duration) (bool, error) {
	return f.inner.CompareAndRefresh(ctx, key, expected, ttl)
}

func (f *flakyStore) CompareAndDelete(ctx context.Context, key, expected string) (bool, error) {
	return f.inner.CompareAndDelete(ctx, key, expected)
}

func (f *flakyStore) Ping(ctx context.Context) error { return f.inner.Ping(ctx) }
func (f *flakyStore) Close() error                   { return f.inner.Close() }

// Finding 4: Concurrent Register/Unregister serialization and Redis outage self-healing.
func TestBugbot_4_RegisterUnregisterRaceAndRedisOutageSelfHeal(t *testing.T) {
	t.Run("concurrent_register_unregister_never_resurrects_session", func(t *testing.T) {
		clk := fakes.NewFakeClock(time.Date(2026, 12, 12, 18, 10, 0, 0, time.UTC))
		store := routing.NewMemoryStore(clk)
		reg, err := routing.NewRegistry(routing.RegistryConfig{
			Store:       store,
			ReplicaID:   "hub:race-1",
			ReplicaAddr: "http://127.0.0.1:8080",
			Clock:       clk,
		})
		if err != nil {
			t.Fatalf("NewRegistry: %v", err)
		}

		const count = 64
		var wg sync.WaitGroup
		for i := range count {
			info := tunnelhub.SessionInfo{
				ID:        "ts_race_" + strconv.Itoa(i),
				DeviceID:  "dev_race_" + strconv.Itoa(i),
				AccountID: "acc_acme",
			}
			wg.Add(2)
			go func() {
				defer wg.Done()
				_ = reg.Register(context.Background(), info)
			}()
			go func() {
				defer wg.Done()
				_ = reg.Unregister(context.Background(), info)
			}()
		}
		wg.Wait()

		// Because every session was unregistered, zero stale routes may remain
		// regardless of whether Register or Unregister ran first.
		if got := reg.HeldCount(); got != 0 {
			t.Fatalf("HeldCount after paired Register/Unregister = %d, want 0", got)
		}
		for i := range count {
			dev := "dev_race_" + strconv.Itoa(i)
			if _, err := reg.Lookup(context.Background(), dev); !errors.Is(err, ports.ErrNotFound) {
				t.Fatalf("Lookup(%s) = %v, want ErrNotFound (resurrected session!)", dev, err)
			}
		}
	})

	t.Run("redis_outage_and_restart_self_heals_without_clobbering_peer", func(t *testing.T) {
		clk := fakes.NewFakeClock(time.Date(2026, 12, 12, 18, 20, 0, 0, time.UTC))
		mem := routing.NewMemoryStore(clk)
		flaky := &flakyStore{inner: mem, failSets: true}

		regA, err := routing.NewRegistry(routing.RegistryConfig{
			Store:       flaky,
			ReplicaID:   "hub:a",
			ReplicaAddr: "http://10.0.0.1:8080",
			Clock:       clk,
		})
		if err != nil {
			t.Fatalf("NewRegistry(A): %v", err)
		}
		regB, err := routing.NewRegistry(routing.RegistryConfig{
			Store:       mem,
			ReplicaID:   "hub:b",
			ReplicaAddr: "http://10.0.0.2:8080",
			Clock:       clk,
		})
		if err != nil {
			t.Fatalf("NewRegistry(B): %v", err)
		}

		// Connect during transient Redis outage: Register returns error but tracks session in held.
		infoA := tunnelhub.SessionInfo{ID: "ts_a1", DeviceID: "dev_heal", AccountID: "acc_acme"}
		if err := regA.Register(context.Background(), infoA); err == nil {
			t.Fatalf("expected initial Register during outage to return error")
		}
		if regA.HeldCount() != 1 {
			t.Fatalf("HeldCount = %d, want 1 (live session must be retained for healing)", regA.HeldCount())
		}

		// Redis recovers: RefreshHeld heals the missing key atomically via SetIfAbsent.
		flaky.mu.Lock()
		flaky.failSets = false
		flaky.mu.Unlock()
		if err := regA.RefreshHeld(context.Background()); err != nil {
			t.Fatalf("RefreshHeld(heal after connect outage): %v", err)
		}
		if route, err := regB.Lookup(context.Background(), "dev_heal"); err != nil || route.ReplicaID != "hub:a" {
			t.Fatalf("Lookup after heal = %+v err=%v, want hub:a", route, err)
		}

		// Simulate Redis restart (all keys flushed while session is still live on A).
		mem.Flush()
		if err := regA.RefreshHeld(context.Background()); err != nil {
			t.Fatalf("RefreshHeld(heal after Redis flush): %v", err)
		}
		if route, err := regB.Lookup(context.Background(), "dev_heal"); err != nil || route.ReplicaID != "hub:a" {
			t.Fatalf("Lookup after Redis restart heal = %+v err=%v, want hub:a", route, err)
		}

		// Simulate Redis restart followed by device reconnecting to B BEFORE A refreshes:
		// A's RefreshHeld must NOT clobber B's newer route and must prune its stale held entry.
		mem.Flush()
		if err := regB.Register(context.Background(), tunnelhub.SessionInfo{
			ID:        "ts_b2",
			DeviceID:  "dev_heal",
			AccountID: "acc_acme",
		}); err != nil {
			t.Fatalf("regB.Register: %v", err)
		}
		if err := regA.RefreshHeld(context.Background()); err != nil {
			t.Fatalf("regA.RefreshHeld(after B took over): %v", err)
		}
		route, err := regA.Lookup(context.Background(), "dev_heal")
		if err != nil || route.ReplicaID != "hub:b" || route.SessionID != "ts_b2" {
			t.Fatalf("route = %+v err=%v, want hub:b/ts_b2 (A must not clobber B)", route, err)
		}
		if regA.HeldCount() != 0 {
			t.Fatalf("regA.HeldCount = %d, want 0 after losing ownership to B", regA.HeldCount())
		}
	})

	t.Run("redis_store_set_if_absent_nx_semantics", func(t *testing.T) {
		clk := fakes.NewFakeClock(time.Date(2026, 12, 12, 18, 25, 0, 0, time.UTC))
		rs, err := routing.NewRedisStore(newFakeEvalBackend(clk))
		if err != nil {
			t.Fatalf("NewRedisStore: %v", err)
		}
		defer func() { _ = rs.Close() }()

		ok1, err := rs.SetIfAbsent(context.Background(), "k1", "v1", 30*time.Second)
		if err != nil || !ok1 {
			t.Fatalf("first SetIfAbsent = (%v, %v), want (true, nil)", ok1, err)
		}
		ok2, err := rs.SetIfAbsent(context.Background(), "k1", "v2", 30*time.Second)
		if err != nil || ok2 {
			t.Fatalf("second SetIfAbsent = (%v, %v), want (false, nil)", ok2, err)
		}
	})
}

// Finding 5: WebSocket 101 Switching Protocols upgrade works end-to-end across replica hops.
func TestBugbot_5_WebSocketUpgradeAcrossReplicas(t *testing.T) {
	clk := fakes.NewFakeClock(time.Date(2026, 12, 12, 18, 30, 0, 0, time.UTC))
	store := routing.NewMemoryStore(clk)
	lookup := newMemoryDeviceLookup()
	verifier := authdevices.NewVerifier(lookup, nil)
	secret := []byte("tun-routing-ws-upgrade-secret-32b")

	hubA := newReplicaNode(t, "hub-a", store, verifier, clk, secret, time.Hour)
	hubB := newReplicaNode(t, "hub-b", store, verifier, clk, secret, time.Hour)

	td := newTestDevice(t, lookup, "acc_acme", "dev_ws_01", []string{"bot_atlas"})
	botHandler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		c, err := websocket.Accept(w, r, &websocket.AcceptOptions{InsecureSkipVerify: true})
		if err != nil {
			return
		}
		defer func() { _ = c.CloseNow() }()
		for {
			typ, data, err := c.Read(r.Context())
			if err != nil {
				return
			}
			if err := c.Write(r.Context(), typ, append([]byte("echo:"), data...)); err != nil {
				return
			}
		}
	})
	connectBotToReplica(t, hubA, td, botHandler)

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	wsURL := "ws" + strings.TrimPrefix(hubB.server.URL, "http") + "/forward/" + td.id + "/ws/echo"
	conn, resp, err := websocket.Dial(ctx, wsURL, &websocket.DialOptions{
		HTTPHeader: http.Header{"X-Test-Account": []string{"acc_acme"}},
	})
	if err != nil {
		status := 0
		if resp != nil {
			status = resp.StatusCode
		}
		t.Fatalf("websocket.Dial across replica hop failed (status=%d): %v", status, err)
	}
	defer func() { _ = conn.CloseNow() }()

	for _, msg := range []string{"hello-hop-1", "hello-hop-2"} {
		if err := conn.Write(ctx, websocket.MessageText, []byte(msg)); err != nil {
			t.Fatalf("ws.Write(%q): %v", msg, err)
		}
		typ, got, err := conn.Read(ctx)
		if err != nil {
			t.Fatalf("ws.Read(%q): %v", msg, err)
		}
		if typ != websocket.MessageText || string(got) != "echo:"+msg {
			t.Fatalf("ws echo = (%v, %q), want (Text, %q)", typ, string(got), "echo:"+msg)
		}
	}
	_ = conn.Close(websocket.StatusNormalClosure, "done")
}

type writeHeaderSpy struct {
	mu           sync.Mutex
	header       http.Header
	statusCodes  []int
	buf          bytes.Buffer
	firstChunkCh chan struct{}
	signaled     bool
}

func newWriteHeaderSpy() *writeHeaderSpy {
	return &writeHeaderSpy{
		header:       make(http.Header),
		firstChunkCh: make(chan struct{}),
	}
}

func (s *writeHeaderSpy) Header() http.Header { return s.header }

func (s *writeHeaderSpy) WriteHeader(code int) {
	s.mu.Lock()
	s.statusCodes = append(s.statusCodes, code)
	s.mu.Unlock()
}

func (s *writeHeaderSpy) Write(p []byte) (int, error) {
	s.mu.Lock()
	if len(s.statusCodes) == 0 {
		s.statusCodes = append(s.statusCodes, http.StatusOK)
	}
	n, err := s.buf.Write(p)
	if !s.signaled && s.buf.Len() > 0 {
		s.signaled = true
		close(s.firstChunkCh)
	}
	s.mu.Unlock()
	return n, err
}

func (s *writeHeaderSpy) Flush() {}

// Finding 6: Post-header context cancellation must not return an error that double-writes headers.
func TestBugbot_6_PostHeaderCancelDoesNotDoubleWriteHeader(t *testing.T) {
	clk := fakes.NewFakeClock(time.Date(2026, 12, 12, 18, 40, 0, 0, time.UTC))
	store := routing.NewMemoryStore(clk)
	lookup := newMemoryDeviceLookup()
	verifier := authdevices.NewVerifier(lookup, nil)
	secret := []byte("tun-routing-cancel-secret-32bytes")

	hubA := newReplicaNode(t, "hub-a", store, verifier, clk, secret, time.Hour)
	hubB := newReplicaNode(t, "hub-b", store, verifier, clk, secret, time.Hour)

	td := newTestDevice(t, lookup, "acc_acme", "dev_cancel_01", []string{"bot_atlas"})
	connectBotToReplica(t, hubA, td, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		w.WriteHeader(http.StatusOK)
		_, _ = io.WriteString(w, "data: first\n\n")
		if f, ok := w.(http.Flusher); ok {
			f.Flush()
		}
		<-r.Context().Done()
	}))

	reqCtx, cancel := context.WithCancel(ports.WithAccount(context.Background(), "acc_acme"))
	req := httptest.NewRequest(http.MethodGet, "/api/v1/bots/bot_atlas/events", nil).WithContext(reqCtx)
	spy := newWriteHeaderSpy()

	errCh := make(chan error, 1)
	go func() {
		errCh <- hubB.hopper.Forward(spy, req, td.id)
	}()

	select {
	case <-spy.firstChunkCh:
		cancel()
	case <-time.After(3 * time.Second):
		cancel()
		t.Fatalf("timed out waiting for first streamed chunk")
	}

	if err := <-errCh; err != nil {
		t.Fatalf("Hopper.Forward after committed headers returned err = %v, want nil", err)
	}

	spy.mu.Lock()
	defer spy.mu.Unlock()
	if len(spy.statusCodes) != 1 || spy.statusCodes[0] != http.StatusOK {
		t.Fatalf("WriteHeader calls = %v, want single [200]", spy.statusCodes)
	}
	if strings.Contains(spy.buf.String(), `"status":`) || strings.Contains(spy.buf.String(), "upstream") {
		t.Fatalf("unexpected Problem JSON appended to committed stream: %q", spy.buf.String())
	}
}

// Finding 7: Forwarder contract invalid inputs return ErrInvalidInput + conformance.RunForwarderSuite.
func TestBugbot_7_ForwarderInvalidInputsAndConformanceSuite(t *testing.T) {
	clk := fakes.NewFakeClock(time.Date(2026, 12, 12, 18, 50, 0, 0, time.UTC))
	store := routing.NewMemoryStore(clk)
	lookup := newMemoryDeviceLookup()
	verifier := authdevices.NewVerifier(lookup, nil)
	secret := []byte("tun-routing-conformance-secret32!")

	hubA := newReplicaNode(t, "hub-a", store, verifier, clk, secret, time.Hour)
	hubB := newReplicaNode(t, "hub-b", store, verifier, clk, secret, time.Hour)

	td := newTestDevice(t, lookup, "acc_acme", "dev_conf_01", []string{"bot_atlas"})
	connectBotToReplica(t, hubA, td, http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("X-Conformance", "pass")
		w.WriteHeader(http.StatusOK)
		_, _ = io.WriteString(w, "conformance-ok")
	}))

	// Direct invalid input checks before any network hop.
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/api/v1/bots", nil)
	if err := hubB.hopper.Forward(nil, req, td.id); !errors.Is(err, ports.ErrInvalidInput) {
		t.Fatalf("Forward(nil w) = %v, want ErrInvalidInput", err)
	}
	if err := hubB.hopper.Forward(rec, nil, td.id); !errors.Is(err, ports.ErrInvalidInput) {
		t.Fatalf("Forward(nil r) = %v, want ErrInvalidInput", err)
	}
	if err := hubB.hopper.Forward(rec, req, ""); !errors.Is(err, ports.ErrInvalidInput) {
		t.Fatalf("Forward(empty deviceID) = %v, want ErrInvalidInput", err)
	}
	if err := hubB.hopper.Forward(rec, req, "   "); !errors.Is(err, ports.ErrInvalidInput) {
		t.Fatalf("Forward(blank deviceID) = %v, want ErrInvalidInput", err)
	}

	// Full ports.Forwarder conformance suite across replica hop.
	conformance.RunForwarderSuite(t, func(t *testing.T) conformance.ForwarderFixture {
		return conformance.ForwarderFixture{
			Forwarder:       hubB.hopper,
			OnlineDeviceID:  td.id,
			OfflineDeviceID: "dev_offline_none",
			ExpectedBody:    "conformance-ok",
			ExpectedHeader:  "X-Conformance",
			ExpectedValue:   "pass",
		}
	})
}

// Finding 8: Zero-length GET/HEAD/DELETE behind BodyLimit do not emit Transfer-Encoding: chunked.
func TestBugbot_8_ZeroLengthRequestsDoNotSendChunkedEncoding(t *testing.T) {
	clk := fakes.NewFakeClock(time.Date(2026, 12, 12, 19, 0, 0, 0, time.UTC))
	store := routing.NewMemoryStore(clk)
	secret := []byte("tun-routing-chunked-secret-32byte")

	var (
		mu      sync.Mutex
		gotTE   []string
		gotCL   int64
		gotBody string
		gotMeth string
	)
	hopInspect := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		mu.Lock()
		gotMeth = r.Method
		gotTE = append([]string(nil), r.TransferEncoding...)
		gotCL = r.ContentLength
		gotBody = string(body)
		mu.Unlock()
		w.WriteHeader(http.StatusOK)
	}))
	defer hopInspect.Close()

	regTarget, err := routing.NewRegistry(routing.RegistryConfig{
		Store:       store,
		ReplicaID:   "hub:inspect",
		ReplicaAddr: hopInspect.URL,
		Clock:       clk,
	})
	if err != nil {
		t.Fatalf("NewRegistry(target): %v", err)
	}
	if err := regTarget.Register(context.Background(), tunnelhub.SessionInfo{
		ID:        "ts_te",
		DeviceID:  "dev_te",
		AccountID: "acc_acme",
	}); err != nil {
		t.Fatalf("Register: %v", err)
	}

	regOrigin, err := routing.NewRegistry(routing.RegistryConfig{
		Store:       store,
		ReplicaID:   "api:origin",
		ReplicaAddr: "http://127.0.0.1:9",
		Clock:       clk,
	})
	if err != nil {
		t.Fatalf("NewRegistry(origin): %v", err)
	}
	hopper, err := routing.NewHopper(routing.HopConfig{
		Registry:     regOrigin,
		SharedSecret: secret,
		Clock:        clk,
	})
	if err != nil {
		t.Fatalf("NewHopper: %v", err)
	}

	// Wrap hopper in httpx.BodyLimit (which wraps r.Body in http.MaxBytesReader != http.NoBody).
	handler := httpx.BodyLimit(1024)(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		r = r.WithContext(ports.WithAccount(r.Context(), "acc_acme"))
		hopper.ForwardHTTP(w, r, "dev_te")
	}))
	frontSrv := httptest.NewServer(handler)
	defer frontSrv.Close()

	for _, method := range []string{http.MethodGet, http.MethodHead, http.MethodDelete} {
		req, err := http.NewRequest(method, frontSrv.URL+"/api/v1/bots/bot_atlas", nil)
		if err != nil {
			t.Fatalf("NewRequest(%s): %v", method, err)
		}
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatalf("Do(%s): %v", method, err)
		}
		_ = resp.Body.Close()
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("%s status = %d, want 200", method, resp.StatusCode)
		}
		mu.Lock()
		if gotMeth != method || len(gotTE) != 0 || gotCL != 0 {
			t.Fatalf("%s hop received TransferEncoding=%v ContentLength=%d, want none/0", method, gotTE, gotCL)
		}
		mu.Unlock()
	}

	// Non-empty POST body must still be forwarded intact.
	postResp, err := http.Post(frontSrv.URL+"/api/v1/bots/bot_atlas/runs", "application/json", strings.NewReader(`{"hello":"world"}`))
	if err != nil {
		t.Fatalf("POST: %v", err)
	}
	_ = postResp.Body.Close()
	mu.Lock()
	if gotBody != `{"hello":"world"}` {
		t.Fatalf("POST hop body = %q, want %q", gotBody, `{"hello":"world"}`)
	}
	mu.Unlock()
}

// Finding 9: TraceContext and Baggage propagate across hops even when global OTel propagator is no-op.
func TestBugbot_9_TraceContextPropagatesWithoutGlobalPropagator(t *testing.T) {
	prevProp := otel.GetTextMapPropagator()
	otel.SetTextMapPropagator(propagation.NewCompositeTextMapPropagator())
	t.Cleanup(func() { otel.SetTextMapPropagator(prevProp) })

	clk := fakes.NewFakeClock(time.Date(2026, 12, 12, 19, 10, 0, 0, time.UTC))
	store := routing.NewMemoryStore(clk)
	lookup := newMemoryDeviceLookup()
	verifier := authdevices.NewVerifier(lookup, nil)
	secret := []byte("tun-routing-trace-secret-32bytes!")

	hubA := newReplicaNode(t, "hub-a", store, verifier, clk, secret, time.Hour)
	hubB := newReplicaNode(t, "hub-b", store, verifier, clk, secret, time.Hour)

	td := newTestDevice(t, lookup, "acc_acme", "dev_trace_01", []string{"bot_atlas"})
	var (
		mu             sync.Mutex
		gotTraceparent string
		gotBaggage     string
	)
	connectBotToReplica(t, hubA, td, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		gotTraceparent = r.Header.Get("Traceparent")
		gotBaggage = r.Header.Get("Baggage")
		mu.Unlock()
		w.WriteHeader(http.StatusOK)
	}))

	tp := sdktrace.NewTracerProvider()
	t.Cleanup(func() { _ = tp.Shutdown(context.Background()) })

	ctx, span := tp.Tracer("test").Start(context.Background(), "caller-span")
	wantTraceID := span.SpanContext().TraceID().String()
	m, err := baggage.NewMember("tenant", "acme")
	if err != nil {
		t.Fatalf("baggage.NewMember: %v", err)
	}
	bag, err := baggage.New(m)
	if err != nil {
		t.Fatalf("baggage.New: %v", err)
	}
	ctx = baggage.ContextWithBaggage(ctx, bag)
	ctx = ports.WithAccount(ctx, "acc_acme")
	defer span.End()

	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/api/v1/bots/bot_atlas", nil).WithContext(ctx)
	if err := hubB.hopper.Forward(rec, req, td.id); err != nil {
		t.Fatalf("Forward: %v", err)
	}
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200", rec.Code)
	}

	mu.Lock()
	defer mu.Unlock()
	if !strings.Contains(gotTraceparent, wantTraceID) {
		t.Fatalf("bot Traceparent = %q, want traceID %q", gotTraceparent, wantTraceID)
	}
	if !strings.Contains(gotBaggage, "tenant=acme") {
		t.Fatalf("bot Baggage = %q, want tenant=acme", gotBaggage)
	}
	// Also verify the span context parsed via standard TraceContext matches wantTraceID.
	extracted := (propagation.TraceContext{}).Extract(context.Background(), propagation.HeaderCarrier{"Traceparent": []string{gotTraceparent}})
	if got := trace.SpanContextFromContext(extracted).TraceID().String(); got != wantTraceID {
		t.Fatalf("extracted TraceID = %q, want %q", got, wantTraceID)
	}
}

// --- Round 2 Bugbot Regression Tests (Findings 1-2) ---

// Round 2 Finding 1: hubLocalForwarder propagates typed errors without prematurely writing 503.
func TestBugbotR2_1_HubLocalForwarderErrorPropagation(t *testing.T) {
	t.Run("pre_commit_dial_failure_returns_err_bot_offline_without_writing_and_sets_hop_header", func(t *testing.T) {
		clk := fakes.NewFakeClock(time.Date(2026, 12, 12, 20, 0, 0, 0, time.UTC))
		store := routing.NewMemoryStore(clk)
		lookup := newMemoryDeviceLookup()
		verifier := authdevices.NewVerifier(lookup, nil)
		secret := []byte("tun-routing-r2-dial-secret-32byte")

		hubA := newReplicaNode(t, "hub-a", store, verifier, clk, secret, time.Hour)
		hubB := newReplicaNode(t, "hub-b", store, verifier, clk, secret, time.Hour)

		td := newTestDevice(t, lookup, "acc_acme", "dev_r2_dial", []string{"bot_atlas"})
		btA := connectBotToReplica(t, hubA, td, http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			w.WriteHeader(http.StatusOK)
			_, _ = io.WriteString(w, "from-a")
		}))

		// Shut down yamux first (before closing WS) so OpenStream fails pre-commit
		// inside ReverseProxy.DialContext rather than prematurely writing 503.
		_ = btA.ymx.Close()
		defer btA.close()
		deadline := time.Now().Add(2 * time.Second)
		for {
			rec := httptest.NewRecorder()
			req := httptest.NewRequest(http.MethodGet, "/api/v1/bots", nil)
			req = req.WithContext(ports.WithAccount(req.Context(), "acc_acme"))
			err := routing.NewHubLocalForwarder(hubA.hub).Forward(rec, req, td.id)
			if errors.Is(err, ports.ErrBotOffline) {
				if rec.Flushed || rec.Body.Len() != 0 {
					t.Fatalf("hubLocalForwarder wrote partial response on ErrBotOffline: flushed=%v body=%q", rec.Flushed, rec.Body.String())
				}
				break
			}
			if time.Now().After(deadline) {
				t.Fatalf("expected ErrBotOffline after closing yamux session, got err=%v status=%d", err, rec.Code)
			}
			time.Sleep(5 * time.Millisecond)
		}

		// Reconnect the device to hubB while hubA still checks local first:
		// hubA's Hopper.Forward must fall back cleanly to Redis and hop to hubB (200 OK).
		connectBotToReplica(t, hubB, td, http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			w.WriteHeader(http.StatusOK)
			_, _ = io.WriteString(w, "from-b-after-fallback")
		}))

		recFallback := httptest.NewRecorder()
		reqFallback := httptest.NewRequest(http.MethodGet, "/api/v1/bots", nil)
		reqFallback = reqFallback.WithContext(ports.WithAccount(reqFallback.Context(), "acc_acme"))
		if err := hubA.hopper.Forward(recFallback, reqFallback, td.id); err != nil {
			t.Fatalf("hubA.hopper.Forward fallback to hubB failed: %v", err)
		}
		if recFallback.Code != http.StatusOK || recFallback.Body.String() != "from-b-after-fallback" {
			t.Fatalf("fallback response = %d %q, want 200 from-b-after-fallback", recFallback.Code, recFallback.Body.String())
		}

		// Verify Hopper.ServeHTTP sets X-Hugo-Hop-Result: bot_offline when local forward returns ErrBotOffline.
		staleReg, _ := routing.NewRegistry(routing.RegistryConfig{
			Store:       store,
			ReplicaID:   "hub-stale",
			ReplicaAddr: hubA.server.URL,
			Clock:       clk,
		})
		_ = staleReg.Register(context.Background(), tunnelhub.SessionInfo{
			ID:        "ts_missing",
			DeviceID:  "dev_r2_missing_on_a",
			AccountID: "acc_acme",
		})
		recHop := httptest.NewRecorder()
		reqHop := httptest.NewRequest(http.MethodGet, "/api/v1/bots", nil)
		reqHop = reqHop.WithContext(ports.WithAccount(reqHop.Context(), "acc_acme"))
		err := hubB.hopper.Forward(recHop, reqHop, "dev_r2_missing_on_a")
		if !errors.Is(err, ports.ErrBotOffline) {
			t.Fatalf("hop to hubA missing session err = %v, want ErrBotOffline", err)
		}
		if recHop.Flushed || recHop.Body.Len() != 0 {
			t.Fatalf("caller ResponseWriter must stay untouched when peer sets HeaderHopResult: bot_offline")
		}
	})

	t.Run("stream_limit_exceeded_returns_429_not_bot_offline", func(t *testing.T) {
		clk := fakes.NewFakeClock(time.Date(2026, 12, 12, 20, 5, 0, 0, time.UTC))
		store := routing.NewMemoryStore(clk)
		lookup := newMemoryDeviceLookup()
		verifier := authdevices.NewVerifier(lookup, nil)
		secret := []byte("tun-routing-r2-limit-secret-32by!")

		logger := telemetry.NewLogger("hugo-cloud-hub", telemetry.WithLogOutput(io.Discard), telemetry.WithDisableOTelLogBridge())
		hLimited := tunnelhub.New(tunnelhub.Config{
			Verifier:          verifier,
			Clock:             clk,
			Logger:            logger,
			ReplicaID:         "hub-limited",
			ServerName:        "hub.hugo.test",
			HandshakeTimeout:  5 * time.Second,
			KeepAliveInterval: 5 * time.Second,
			MaxStreams:        1,
			CloseGrace:        200 * time.Millisecond,
		})
		var hopperA *routing.Hopper
		mux := http.NewServeMux()
		mux.Handle("/api/v1/tunnel", hLimited)
		mux.HandleFunc(routing.InternalHopPath, func(w http.ResponseWriter, r *http.Request) {
			hopperA.ServeHTTP(w, r)
		})
		srvA := httptest.NewServer(mux)
		t.Cleanup(func() {
			_ = hLimited.Close()
			srvA.Close()
		})

		regA, err := routing.NewRegistry(routing.RegistryConfig{
			Store:       store,
			ReplicaID:   "hub-limited",
			ReplicaAddr: srvA.URL,
			Clock:       clk,
			Logger:      logger,
		})
		if err != nil {
			t.Fatalf("NewRegistry(A): %v", err)
		}
		regA.AttachHub(hLimited)
		hopperA, err = routing.NewHopper(routing.HopConfig{
			Registry:       regA,
			LocalForwarder: routing.NewHubLocalForwarder(hLimited),
			SharedSecret:   secret,
			Clock:          clk,
			Logger:         logger,
		})
		if err != nil {
			t.Fatalf("NewHopper(A): %v", err)
		}

		hubB := newReplicaNode(t, "hub-b", store, verifier, clk, secret, time.Hour)
		td := newTestDevice(t, lookup, "acc_acme", "dev_r2_cap", []string{"bot_atlas"})
		nodeA := &replicaNode{id: "hub-limited", hub: hLimited, registry: regA, hopper: hopperA, server: srvA}
		connectBotToReplica(t, nodeA, td, http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			w.WriteHeader(http.StatusOK)
		}))

		// Occupy the single allowed yamux stream so the next OpenStream hits ErrStreamLimitExceeded.
		sess, ok := hLimited.Sessions().Get(td.id)
		if !ok {
			t.Fatalf("expected live session on hub-limited")
		}
		heldStream, err := sess.OpenStream(context.Background())
		if err != nil {
			t.Fatalf("occupy first stream: %v", err)
		}
		t.Cleanup(func() { _ = heldStream.Close() })

		// Direct local forwarder check: typed error wrapping ErrStreamLimitExceeded, NOT ErrBotOffline, no body written.
		localRec := httptest.NewRecorder()
		localReq := httptest.NewRequest(http.MethodGet, "/api/v1/bots", nil)
		localReq = localReq.WithContext(ports.WithAccount(localReq.Context(), "acc_acme"))
		localErr := routing.NewHubLocalForwarder(hLimited).Forward(localRec, localReq, td.id)
		if !errors.Is(localErr, tunnelhub.ErrStreamLimitExceeded) {
			t.Fatalf("localErr = %v, want ErrStreamLimitExceeded", localErr)
		}
		if errors.Is(localErr, ports.ErrBotOffline) {
			t.Fatalf("stream limit error must NOT match ErrBotOffline: %v", localErr)
		}
		if localRec.Flushed || localRec.Body.Len() != 0 {
			t.Fatalf("local forwarder wrote to ResponseWriter on ErrStreamLimitExceeded: body=%q", localRec.Body.String())
		}

		// Through cross-replica hop (hubB -> hubA): returns 429 Too Many Requests, NOT 503 bot_offline.
		hopRec := httptest.NewRecorder()
		hopReq := httptest.NewRequest(http.MethodGet, "/api/v1/bots", nil)
		hopReq = hopReq.WithContext(ports.WithAccount(hopReq.Context(), "acc_acme"))
		hubB.hopper.ForwardHTTP(hopRec, hopReq, td.id)
		if hopRec.Code != http.StatusTooManyRequests {
			t.Fatalf("hopped stream-limit status = %d (body=%s), want 429", hopRec.Code, hopRec.Body.String())
		}
		if hopRec.Header().Get(routing.HeaderHopResult) != "" {
			t.Fatalf("unexpected HeaderHopResult = %q on 429", hopRec.Header().Get(routing.HeaderHopResult))
		}
	})

	t.Run("max_bytes_error_returns_413_not_bot_offline", func(t *testing.T) {
		clk := fakes.NewFakeClock(time.Date(2026, 12, 12, 20, 10, 0, 0, time.UTC))
		store := routing.NewMemoryStore(clk)
		lookup := newMemoryDeviceLookup()
		verifier := authdevices.NewVerifier(lookup, nil)
		secret := []byte("tun-routing-r2-maxbytes-secret32!")

		hubA := newReplicaNode(t, "hub-a", store, verifier, clk, secret, time.Hour)
		td := newTestDevice(t, lookup, "acc_acme", "dev_r2_maxb", []string{"bot_atlas"})
		connectBotToReplica(t, hubA, td, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			_, _ = io.Copy(io.Discard, r.Body)
			w.WriteHeader(http.StatusOK)
		}))

		rec := httptest.NewRecorder()
		req := httptest.NewRequest(http.MethodPost, "/api/v1/bots/bot_atlas/runs", strings.NewReader(strings.Repeat("x", 128)))
		req.ContentLength = -1 // chunked so Transport reads through MaxBytesReader
		req.Body = http.MaxBytesReader(rec, req.Body, 16)
		req = req.WithContext(ports.WithAccount(req.Context(), "acc_acme"))

		err := routing.NewHubLocalForwarder(hubA.hub).Forward(rec, req, td.id)
		if !httpx.IsBodyTooLarge(err) {
			t.Fatalf("Forward over-limit body err = %v, want *http.MaxBytesError", err)
		}
		if errors.Is(err, ports.ErrBotOffline) {
			t.Fatalf("MaxBytesError must NOT match ErrBotOffline: %v", err)
		}
		if rec.Flushed || rec.Body.Len() != 0 {
			t.Fatalf("local forwarder wrote to ResponseWriter on MaxBytesError: body=%q", rec.Body.String())
		}

		// Via Hopper.ForwardHTTP -> 413 Payload Too Large.
		recHTTP := httptest.NewRecorder()
		reqHTTP := httptest.NewRequest(http.MethodPost, "/api/v1/bots/bot_atlas/runs", strings.NewReader(strings.Repeat("y", 128)))
		reqHTTP.ContentLength = -1
		reqHTTP.Body = http.MaxBytesReader(recHTTP, reqHTTP.Body, 16)
		reqHTTP = reqHTTP.WithContext(ports.WithAccount(reqHTTP.Context(), "acc_acme"))
		hubA.hopper.ForwardHTTP(recHTTP, reqHTTP, td.id)
		if recHTTP.Code != http.StatusRequestEntityTooLarge {
			t.Fatalf("ForwardHTTP MaxBytesError status = %d (body=%s), want 413", recHTTP.Code, recHTTP.Body.String())
		}
	})

	t.Run("context_canceled_and_deadline_exceeded_propagated_not_bot_offline", func(t *testing.T) {
		clk := fakes.NewFakeClock(time.Date(2026, 12, 12, 20, 15, 0, 0, time.UTC))
		store := routing.NewMemoryStore(clk)
		lookup := newMemoryDeviceLookup()
		verifier := authdevices.NewVerifier(lookup, nil)
		secret := []byte("tun-routing-r2-ctx-secret-32byte!")

		hubA := newReplicaNode(t, "hub-a", store, verifier, clk, secret, time.Hour)
		td := newTestDevice(t, lookup, "acc_acme", "dev_r2_ctx", []string{"bot_atlas"})
		connectBotToReplica(t, hubA, td, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			<-r.Context().Done()
		}))

		// DeadlineExceeded -> returns DeadlineExceeded (504 in ForwardHTTP), never ErrBotOffline.
		dlCtx, cancelDL := context.WithTimeout(ports.WithAccount(context.Background(), "acc_acme"), 40*time.Millisecond)
		defer cancelDL()
		recDL := httptest.NewRecorder()
		reqDL := httptest.NewRequest(http.MethodGet, "/api/v1/bots", nil).WithContext(dlCtx)
		errDL := routing.NewHubLocalForwarder(hubA.hub).Forward(recDL, reqDL, td.id)
		if !errors.Is(errDL, context.DeadlineExceeded) || errors.Is(errDL, ports.ErrBotOffline) {
			t.Fatalf("DeadlineExceeded err = %v, want context.DeadlineExceeded (not ErrBotOffline)", errDL)
		}
		if recDL.Flushed || recDL.Body.Len() != 0 {
			t.Fatalf("local forwarder wrote to ResponseWriter on DeadlineExceeded")
		}

		// Canceled -> returns context.Canceled, never ErrBotOffline.
		cancelCtx, cancel := context.WithCancel(ports.WithAccount(context.Background(), "acc_acme"))
		cancel()
		recC := httptest.NewRecorder()
		reqC := httptest.NewRequest(http.MethodGet, "/api/v1/bots", nil).WithContext(cancelCtx)
		errC := routing.NewHubLocalForwarder(hubA.hub).Forward(recC, reqC, td.id)
		if !errors.Is(errC, context.Canceled) || errors.Is(errC, ports.ErrBotOffline) {
			t.Fatalf("Canceled err = %v, want context.Canceled (not ErrBotOffline)", errC)
		}
		if recC.Flushed || recC.Body.Len() != 0 {
			t.Fatalf("local forwarder wrote to ResponseWriter on context.Canceled")
		}
	})

	t.Run("post_send_upstream_reset_returns_502_not_bot_offline", func(t *testing.T) {
		clk := fakes.NewFakeClock(time.Date(2026, 12, 12, 20, 20, 0, 0, time.UTC))
		store := routing.NewMemoryStore(clk)
		lookup := newMemoryDeviceLookup()
		verifier := authdevices.NewVerifier(lookup, nil)
		secret := []byte("tun-routing-r2-502-secret-32byte!")

		hubA := newReplicaNode(t, "hub-a", store, verifier, clk, secret, time.Hour)
		hubB := newReplicaNode(t, "hub-b", store, verifier, clk, secret, time.Hour)

		td := newTestDevice(t, lookup, "acc_acme", "dev_r2_reset", []string{"bot_atlas"})
		// Bot accepts request over yamux, hijacks, and abruptly drops the stream before writing headers.
		connectBotToReplica(t, hubA, td, http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			if conn, _, err := http.NewResponseController(w).Hijack(); err == nil {
				_ = conn.Close()
			}
		}))

		// Direct local forwarder -> ErrUpstreamUnavailable (not ErrBotOffline), no writes to rec.
		rec := httptest.NewRecorder()
		req := httptest.NewRequest(http.MethodPost, "/api/v1/bots/bot_atlas/runs", strings.NewReader(`{}`))
		req = req.WithContext(ports.WithAccount(req.Context(), "acc_acme"))
		err := routing.NewHubLocalForwarder(hubA.hub).Forward(rec, req, td.id)
		if !errors.Is(err, ports.ErrUpstreamUnavailable) {
			t.Fatalf("post-send upstream reset err = %v, want ErrUpstreamUnavailable", err)
		}
		if errors.Is(err, ports.ErrBotOffline) {
			t.Fatalf("post-send upstream reset must NOT match ErrBotOffline: %v", err)
		}
		if rec.Flushed || rec.Body.Len() != 0 {
			t.Fatalf("local forwarder wrote partial response on post-send reset: body=%q", rec.Body.String())
		}

		// Cross-replica hop (hubB -> hubA) -> 502 Bad Gateway, NOT 503 bot_offline.
		hopRec := httptest.NewRecorder()
		hopReq := httptest.NewRequest(http.MethodPost, "/api/v1/bots/bot_atlas/runs", strings.NewReader(`{}`))
		hopReq = hopReq.WithContext(ports.WithAccount(hopReq.Context(), "acc_acme"))
		hubB.hopper.ForwardHTTP(hopRec, hopReq, td.id)
		if hopRec.Code != http.StatusBadGateway {
			t.Fatalf("hopped post-send reset status = %d (body=%s), want 502", hopRec.Code, hopRec.Body.String())
		}
	})
}

// Round 2 Finding 2: Unsolicited or invalid 101 Switching Protocols responses are rejected with 502 Bad Gateway.
func TestBugbotR2_2_Unsolicited101UpgradeRejectedWith502(t *testing.T) {
	clk := fakes.NewFakeClock(time.Date(2026, 12, 12, 20, 30, 0, 0, time.UTC))
	store := routing.NewMemoryStore(clk)
	secret := []byte("tun-routing-r2-101-secret-32byte!")

	// Fake misbehaving peer that unconditionally replies 101 Switching Protocols
	// even when the caller did not send a valid Upgrade request.
	peerClosed := make(chan struct{}, 8)
	roguePeer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		conn, brw, err := http.NewResponseController(w).Hijack()
		if err != nil {
			w.WriteHeader(http.StatusInternalServerError)
			return
		}
		defer func() {
			_ = conn.Close()
			peerClosed <- struct{}{}
		}()
		_, _ = io.WriteString(brw,
			"HTTP/1.1 101 Switching Protocols\r\n"+
				"Connection: Upgrade\r\n"+
				"Upgrade: websocket\r\n"+
				"Sec-WebSocket-Accept: s3pPLMBiTxaQ9kYGzzhZRbK+xOo=\r\n\r\n")
		_ = brw.Flush()
		// Wait until the Hopper closes resp.Body (EOF on conn read).
		_, _ = io.Copy(io.Discard, conn)
	}))
	defer roguePeer.Close()

	regTarget, err := routing.NewRegistry(routing.RegistryConfig{
		Store:       store,
		ReplicaID:   "hub:rogue",
		ReplicaAddr: roguePeer.URL,
		Clock:       clk,
	})
	if err != nil {
		t.Fatalf("NewRegistry(target): %v", err)
	}
	if err := regTarget.Register(context.Background(), tunnelhub.SessionInfo{
		ID:        "ts_rogue",
		DeviceID:  "dev_rogue_101",
		AccountID: "acc_acme",
	}); err != nil {
		t.Fatalf("Register(target): %v", err)
	}

	regOrigin, err := routing.NewRegistry(routing.RegistryConfig{
		Store:       store,
		ReplicaID:   "api:origin",
		ReplicaAddr: "http://127.0.0.1:9",
		Clock:       clk,
	})
	if err != nil {
		t.Fatalf("NewRegistry(origin): %v", err)
	}
	hopper, err := routing.NewHopper(routing.HopConfig{
		Registry:     regOrigin,
		SharedSecret: secret,
		Clock:        clk,
	})
	if err != nil {
		t.Fatalf("NewHopper: %v", err)
	}

	frontSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		r = r.WithContext(ports.WithAccount(r.Context(), "acc_acme"))
		hopper.ForwardHTTP(w, r, "dev_rogue_101")
	}))
	defer frontSrv.Close()

	cases := []struct {
		name    string
		headers map[string]string
	}{
		{
			name:    "plain_http_request_without_upgrade",
			headers: nil,
		},
		{
			name:    "upgrade_header_without_connection_upgrade",
			headers: map[string]string{"Upgrade": "websocket"},
		},
		{
			name:    "mismatched_upgrade_protocol",
			headers: map[string]string{"Connection": "Upgrade", "Upgrade": "h2c"},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			reqCtx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
			defer cancel()
			req, err := http.NewRequestWithContext(reqCtx, http.MethodGet, frontSrv.URL+"/api/v1/bots", nil)
			if err != nil {
				t.Fatalf("NewRequest: %v", err)
			}
			for k, v := range tc.headers {
				req.Header.Set(k, v)
			}

			resp, err := http.DefaultClient.Do(req)
			if err != nil {
				t.Fatalf("Do: %v", err)
			}
			defer func() { _ = resp.Body.Close() }()

			if resp.StatusCode != http.StatusBadGateway {
				body, _ := io.ReadAll(resp.Body)
				t.Fatalf("status = %d (body=%s), want 502 Bad Gateway", resp.StatusCode, string(body))
			}
			var prob httpx.Problem
			if err := json.NewDecoder(resp.Body).Decode(&prob); err != nil {
				t.Fatalf("decode problem: %v", err)
			}
			if prob.Code != httpx.CodeUpstreamUnavailable || prob.Status != http.StatusBadGateway {
				t.Fatalf("problem = %+v, want 502 %q", prob, httpx.CodeUpstreamUnavailable)
			}

			// Confirm the rogue peer's hijacked 101 connection was closed promptly.
			select {
			case <-peerClosed:
			case <-time.After(2 * time.Second):
				t.Fatalf("timed out waiting for rogue 101 peer connection to be closed")
			}
		})
	}
}

// --- Round 3 Bugbot Regression Tests (Findings 1-3) ---

// Round 3 Finding 1: Rejected local 101 responses (unsolicited, mismatched Upgrade,
// or non-Hijacker ResponseWriter) must close the dialed yamux stream and never leak
// MaxStreams semaphore slots.
func TestBugbotR3_1_RejectedLocal101DoesNotLeakYamuxStreams(t *testing.T) {
	clk := fakes.NewFakeClock(time.Date(2026, 12, 12, 21, 0, 0, 0, time.UTC))
	store := routing.NewMemoryStore(clk)
	lookup := newMemoryDeviceLookup()
	verifier := authdevices.NewVerifier(lookup, nil)
	secret := []byte("tun-routing-r3-101leak-secret-32!")

	logger := telemetry.NewLogger("hugo-cloud-hub", telemetry.WithLogOutput(io.Discard), telemetry.WithDisableOTelLogBridge())
	hCap1 := tunnelhub.New(tunnelhub.Config{
		Verifier:          verifier,
		Clock:             clk,
		Logger:            logger,
		ReplicaID:         "hub-cap1",
		ServerName:        "hub.hugo.test",
		HandshakeTimeout:  5 * time.Second,
		KeepAliveInterval: 5 * time.Second,
		MaxStreams:        1,
		CloseGrace:        200 * time.Millisecond,
	})
	mux := http.NewServeMux()
	mux.Handle("/api/v1/tunnel", hCap1)
	srv := httptest.NewServer(mux)
	t.Cleanup(func() {
		_ = hCap1.Close()
		srv.Close()
	})

	reg, err := routing.NewRegistry(routing.RegistryConfig{
		Store:       store,
		ReplicaID:   "hub-cap1",
		ReplicaAddr: srv.URL,
		Clock:       clk,
		Logger:      logger,
	})
	if err != nil {
		t.Fatalf("NewRegistry: %v", err)
	}
	reg.AttachHub(hCap1)
	hopper, err := routing.NewHopper(routing.HopConfig{
		Registry:       reg,
		LocalForwarder: routing.NewHubLocalForwarder(hCap1),
		SharedSecret:   secret,
		Clock:          clk,
		Logger:         logger,
	})
	if err != nil {
		t.Fatalf("NewHopper: %v", err)
	}

	td := newTestDevice(t, lookup, "acc_acme", "dev_r3_101leak", []string{"bot_atlas"})
	node := &replicaNode{id: "hub-cap1", hub: hCap1, registry: reg, hopper: hopper, server: srv}
	connectBotToReplica(t, node, td, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/healthy" {
			w.WriteHeader(http.StatusOK)
			_, _ = io.WriteString(w, "healthy-after-101-rejects")
			return
		}
		conn, brw, err := http.NewResponseController(w).Hijack()
		if err != nil {
			w.WriteHeader(http.StatusInternalServerError)
			return
		}
		defer func() { _ = conn.Close() }()
		_, _ = io.WriteString(brw,
			"HTTP/1.1 101 Switching Protocols\r\n"+
				"Connection: Upgrade\r\n"+
				"Upgrade: websocket\r\n"+
				"Sec-WebSocket-Accept: s3pPLMBiTxaQ9kYGzzhZRbK+xOo=\r\n\r\n")
		_ = brw.Flush()
		_, _ = io.Copy(io.Discard, conn)
	}))

	sess, ok := hCap1.Sessions().Get(td.id)
	if !ok {
		t.Fatalf("expected live session on hub-cap1")
	}

	localFwd := routing.NewHubLocalForwarder(hCap1)
	rejectCases := []struct {
		name    string
		path    string
		headers map[string]string
	}{
		{
			name:    "unsolicited_101_without_client_upgrade",
			path:    "/unsolicited-101",
			headers: nil,
		},
		{
			name:    "mismatched_upgrade_protocol_on_101",
			path:    "/mismatched-101",
			headers: map[string]string{"Connection": "Upgrade", "Upgrade": "h2c"},
		},
		{
			name:    "non_hijacker_response_writer_err_not_supported",
			path:    "/non-hijacker-101",
			headers: map[string]string{"Connection": "Upgrade", "Upgrade": "websocket"},
		},
	}

	for _, tc := range rejectCases {
		t.Run(tc.name, func(t *testing.T) {
			rec := httptest.NewRecorder()
			req := httptest.NewRequest(http.MethodGet, tc.path, nil)
			for k, v := range tc.headers {
				req.Header.Set(k, v)
			}
			req = req.WithContext(ports.WithAccount(req.Context(), "acc_acme"))

			fwdErr := localFwd.Forward(rec, req, td.id)
			if !errors.Is(fwdErr, ports.ErrUpstreamUnavailable) {
				t.Fatalf("Forward(%s) err = %v, want ErrUpstreamUnavailable", tc.name, fwdErr)
			}
			if errors.Is(fwdErr, ports.ErrBotOffline) {
				t.Fatalf("Forward(%s) must NOT return ErrBotOffline", tc.name)
			}
			if got := sess.ActiveStreams(); got != 0 {
				t.Fatalf("ActiveStreams after rejected 101 (%s) = %d, want 0 (yamux stream leaked!)", tc.name, got)
			}
		})
	}

	// Prove the single MaxStreams slot is completely free after all 3 rejected 101s.
	healthyRec := httptest.NewRecorder()
	healthyReq := httptest.NewRequest(http.MethodGet, "/healthy", nil)
	healthyReq = healthyReq.WithContext(ports.WithAccount(healthyReq.Context(), "acc_acme"))
	if err := localFwd.Forward(healthyRec, healthyReq, td.id); err != nil {
		t.Fatalf("subsequent healthy request on MaxStreams=1 session failed (slot leaked!): %v", err)
	}
	if healthyRec.Code != http.StatusOK || healthyRec.Body.String() != "healthy-after-101-rejects" {
		t.Fatalf("healthy response = %d %q, want 200 healthy-after-101-rejects", healthyRec.Code, healthyRec.Body.String())
	}
	if got := sess.ActiveStreams(); got != 0 {
		t.Fatalf("ActiveStreams after healthy request = %d, want 0", got)
	}
}

// Round 3 Finding 2: Pre-dial client/request validation errors must NOT be
// misclassified as ports.ErrBotOffline (no 503 bot_offline, no HeaderHopResult,
// and no false Redis/peer hop fallback).
func TestBugbotR3_2_PreDialRequestErrorsNotMisclassifiedAsBotOffline(t *testing.T) {
	clk := fakes.NewFakeClock(time.Date(2026, 12, 12, 21, 10, 0, 0, time.UTC))
	store := routing.NewMemoryStore(clk)
	lookup := newMemoryDeviceLookup()
	verifier := authdevices.NewVerifier(lookup, nil)
	secret := []byte("tun-routing-r3-predial-secret-32!")

	hubA := newReplicaNode(t, "hub-a", store, verifier, clk, secret, time.Hour)
	td := newTestDevice(t, lookup, "acc_acme", "dev_r3_predial", []string{"bot_atlas"})
	connectBotToReplica(t, hubA, td, http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))

	// Overwrite Redis route to point at an unreachable peer so if Hopper.Forward
	// wrongly treated a pre-dial error as ErrBotOffline and fell back to Redis,
	// we would see a hop attempt / ErrBotOffline instead of 400 invalid_request.
	fakePeerHits := atomic.Int32{}
	fakePeer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		fakePeerHits.Add(1)
		w.WriteHeader(http.StatusOK)
	}))
	defer fakePeer.Close()
	otherReg, _ := routing.NewRegistry(routing.RegistryConfig{
		Store:       store,
		ReplicaID:   "hub-other",
		ReplicaAddr: fakePeer.URL,
		Clock:       clk,
	})
	_ = otherReg.Register(context.Background(), tunnelhub.SessionInfo{
		ID:        "ts_other",
		DeviceID:  td.id,
		AccountID: "acc_acme",
	})

	cases := []struct {
		name  string
		build func() *http.Request
	}{
		{
			name: "non_printable_ascii_upgrade_header",
			build: func() *http.Request {
				req := httptest.NewRequest(http.MethodGet, "/ws", nil)
				req.Header.Set("Connection", "Upgrade")
				req.Header.Set("Upgrade", "websocket\x7f")
				return req
			},
		},
		{
			name: "invalid_http_method_token",
			build: func() *http.Request {
				req := httptest.NewRequest(http.MethodGet, "/api/v1/bots", nil)
				req.Method = "BAD METHOD"
				return req
			},
		},
		{
			name: "invalid_header_name_token",
			build: func() *http.Request {
				req := httptest.NewRequest(http.MethodGet, "/api/v1/bots", nil)
				req.Header["Bad Header"] = []string{"val"}
				return req
			},
		},
	}

	localFwd := routing.NewHubLocalForwarder(hubA.hub)
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			rec := httptest.NewRecorder()
			req := tc.build()
			req = req.WithContext(ports.WithAccount(req.Context(), "acc_acme"))

			err := localFwd.Forward(rec, req, td.id)
			if err == nil {
				t.Fatalf("expected pre-dial request error for %s, got nil", tc.name)
			}
			if errors.Is(err, ports.ErrBotOffline) {
				t.Fatalf("pre-dial request error (%s) was misclassified as ErrBotOffline: %v", tc.name, err)
			}
			if !errors.Is(err, ports.ErrInvalidInput) {
				t.Fatalf("pre-dial request error (%s) = %v, want wrapping ErrInvalidInput", tc.name, err)
			}
			if rec.Flushed || rec.Body.Len() != 0 {
				t.Fatalf("local forwarder wrote partial response on pre-dial error (%s): body=%q", tc.name, rec.Body.String())
			}

			// ForwardHTTP must return 400 invalid_request without falling back to Redis peer.
			recHTTP := httptest.NewRecorder()
			reqHTTP := tc.build()
			reqHTTP = reqHTTP.WithContext(ports.WithAccount(reqHTTP.Context(), "acc_acme"))
			hubA.hopper.ForwardHTTP(recHTTP, reqHTTP, td.id)
			if recHTTP.Code != http.StatusBadRequest {
				t.Fatalf("ForwardHTTP(%s) status = %d (body=%s), want 400", tc.name, recHTTP.Code, recHTTP.Body.String())
			}
			if recHTTP.Header().Get(routing.HeaderHopResult) != "" {
				t.Fatalf("unexpected HeaderHopResult = %q on pre-dial 400", recHTTP.Header().Get(routing.HeaderHopResult))
			}
			if fakePeerHits.Load() != 0 {
				t.Fatalf("Hopper wrongly fell back to Redis peer on pre-dial request error (%s)", tc.name)
			}
		})
	}
}

type brokenWriteConn struct {
	net.Conn
}

func (c *brokenWriteConn) Write([]byte) (int, error) {
	return 0, io.ErrClosedPipe
}

type failingPostHijackResponseWriter struct {
	header           http.Header
	writeHeaderCalls atomic.Int32
	hijacked         atomic.Bool
}

func newFailingPostHijackResponseWriter() *failingPostHijackResponseWriter {
	return &failingPostHijackResponseWriter{header: make(http.Header)}
}

func (w *failingPostHijackResponseWriter) Header() http.Header { return w.header }

func (w *failingPostHijackResponseWriter) WriteHeader(int) {
	w.writeHeaderCalls.Add(1)
}

func (w *failingPostHijackResponseWriter) Write(p []byte) (int, error) {
	w.writeHeaderCalls.Add(1)
	return len(p), nil
}

func (w *failingPostHijackResponseWriter) Hijack() (net.Conn, *bufio.ReadWriter, error) {
	c1, c2 := net.Pipe()
	_ = c2.Close()
	broken := &brokenWriteConn{Conn: c1}
	w.hijacked.Store(true)
	// Tiny buffer size (1) guarantees res.Write(brw) / brw.Flush() hits broken.Write immediately.
	brw := bufio.NewReadWriter(bufio.NewReader(broken), bufio.NewWriterSize(broken, 1))
	return broken, brw, nil
}

// Round 3 Finding 3: Post-hijack 101 response write/flush errors after Hijack()
// succeeded must return nil so callers never invoke WriteHeader on an already-hijacked
// ResponseWriter or surface a false ErrUpstreamUnavailable.
func TestBugbotR3_3_PostHijackUpgradeWriteFailureDoesNotDoubleWriteOrError(t *testing.T) {
	clk := fakes.NewFakeClock(time.Date(2026, 12, 12, 21, 20, 0, 0, time.UTC))
	store := routing.NewMemoryStore(clk)
	lookup := newMemoryDeviceLookup()
	verifier := authdevices.NewVerifier(lookup, nil)
	secret := []byte("tun-routing-r3-hijack-secret-32b!")

	hubA := newReplicaNode(t, "hub-a", store, verifier, clk, secret, time.Hour)
	td := newTestDevice(t, lookup, "acc_acme", "dev_r3_hijack", []string{"bot_atlas"})
	connectBotToReplica(t, hubA, td, http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		conn, brw, err := http.NewResponseController(w).Hijack()
		if err != nil {
			w.WriteHeader(http.StatusInternalServerError)
			return
		}
		defer func() { _ = conn.Close() }()
		_, _ = io.WriteString(brw,
			"HTTP/1.1 101 Switching Protocols\r\n"+
				"Connection: Upgrade\r\n"+
				"Upgrade: websocket\r\n"+
				"Sec-WebSocket-Accept: s3pPLMBiTxaQ9kYGzzhZRbK+xOo=\r\n\r\n")
		_ = brw.Flush()
		_, _ = io.Copy(io.Discard, conn)
	}))

	sess, ok := hubA.hub.Sessions().Get(td.id)
	if !ok {
		t.Fatalf("expected live session on hubA")
	}

	// 1. Direct hubLocalForwarder.Forward returns nil (not ErrUpstreamUnavailable) after Hijack succeeds.
	rw1 := newFailingPostHijackResponseWriter()
	req1 := httptest.NewRequest(http.MethodGet, "/ws/echo", nil)
	req1.Header.Set("Connection", "Upgrade")
	req1.Header.Set("Upgrade", "websocket")
	req1 = req1.WithContext(ports.WithAccount(req1.Context(), "acc_acme"))

	if err := routing.NewHubLocalForwarder(hubA.hub).Forward(rw1, req1, td.id); err != nil {
		t.Fatalf("Forward after post-hijack client disconnect = %v, want nil", err)
	}
	if !rw1.hijacked.Load() {
		t.Fatalf("expected Hijack() to have been called and succeeded")
	}
	if got := rw1.writeHeaderCalls.Load(); got != 0 {
		t.Fatalf("WriteHeader called %d times on hijacked ResponseWriter, want 0", got)
	}
	if got := sess.ActiveStreams(); got != 0 {
		t.Fatalf("ActiveStreams after post-hijack disconnect = %d, want 0", got)
	}

	// 2. Hopper.ForwardHTTP must NOT call WriteHeader/httpx.FromError on the already-hijacked writer.
	rw2 := newFailingPostHijackResponseWriter()
	req2 := httptest.NewRequest(http.MethodGet, "/ws/echo", nil)
	req2.Header.Set("Connection", "Upgrade")
	req2.Header.Set("Upgrade", "websocket")
	req2 = req2.WithContext(ports.WithAccount(req2.Context(), "acc_acme"))

	hubA.hopper.ForwardHTTP(rw2, req2, td.id)
	if !rw2.hijacked.Load() {
		t.Fatalf("expected Hijack() to have succeeded in ForwardHTTP")
	}
	if got := rw2.writeHeaderCalls.Load(); got != 0 {
		t.Fatalf("ForwardHTTP called WriteHeader %d times after Hijack() succeeded, want 0", got)
	}
	if got := sess.ActiveStreams(); got != 0 {
		t.Fatalf("ActiveStreams after ForwardHTTP post-hijack disconnect = %d, want 0", got)
	}
}
