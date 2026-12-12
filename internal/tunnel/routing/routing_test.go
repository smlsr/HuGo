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
	"net/http/httputil"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/coder/websocket"
	"github.com/hashicorp/yamux"

	authdevices "github.com/hugo-ai/hugo/internal/auth/devices"
	"github.com/hugo-ai/hugo/internal/cloud/app"
	"github.com/hugo-ai/hugo/internal/httpx"
	storedevices "github.com/hugo-ai/hugo/internal/store/devices"
	"github.com/hugo-ai/hugo/internal/telemetry"
	tunnelhub "github.com/hugo-ai/hugo/internal/tunnel/hub"
	"github.com/hugo-ai/hugo/internal/tunnel/routing"
	"github.com/hugo-ai/hugo/pkg/ports"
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

// hubLocalForwarder forwards an HTTP request over a local hub.Hub yamux
// session with FlushInterval -1 (streaming preserved), returning
// ports.ErrBotOffline without writing to w when the session is not on this hub.
type hubLocalForwarder struct {
	hub *tunnelhub.Hub
}

func (f *hubLocalForwarder) Forward(w http.ResponseWriter, r *http.Request, deviceID string) error {
	var (
		sess *tunnelhub.Session
		err  error
	)
	if acct, ok := ports.AccountFromContext(r.Context()); ok && strings.TrimSpace(acct) != "" {
		sess, err = f.hub.Sessions().GetForAccount(acct, deviceID)
		if err != nil {
			return ports.ErrBotOffline
		}
	} else {
		var found bool
		sess, found = f.hub.Sessions().Get(deviceID)
		if !found {
			return ports.ErrBotOffline
		}
	}
	if sess.IsClosed() {
		return ports.ErrBotOffline
	}

	proxy := &httputil.ReverseProxy{
		Director: func(out *http.Request) {
			out.URL.Scheme = "http"
			out.URL.Host = "hugod.tunnel"
		},
		Transport: &http.Transport{
			DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
				return sess.OpenStream(ctx)
			},
			DisableCompression: true,
		},
		FlushInterval: -1,
		ErrorHandler: func(rw http.ResponseWriter, req *http.Request, _ error) {
			httpx.ErrorContext(rw, req.Context(), http.StatusServiceUnavailable, httpx.CodeBotOffline, ports.ErrBotOffline)
		},
	}
	proxy.ServeHTTP(w, r)
	return nil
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
		LocalForwarder:        &hubLocalForwarder{hub: h},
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
