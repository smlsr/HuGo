package forward_test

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
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/coder/websocket"
	"github.com/go-chi/chi/v5"
	"github.com/hashicorp/yamux"
	"go.opentelemetry.io/otel/propagation"
	sdkmetric "go.opentelemetry.io/otel/sdk/metric"
	"go.opentelemetry.io/otel/sdk/metric/metricdata"
	"go.opentelemetry.io/otel/sdk/trace/tracetest"
	"go.opentelemetry.io/otel/trace"

	authdevices "github.com/hugo-ai/hugo/internal/auth/devices"
	"github.com/hugo-ai/hugo/internal/authz/enforcer"
	botapi "github.com/hugo-ai/hugo/internal/bot/api"
	botapp "github.com/hugo-ai/hugo/internal/bot/app"
	"github.com/hugo-ai/hugo/internal/buildinfo"
	"github.com/hugo-ai/hugo/internal/cloud/app"
	"github.com/hugo-ai/hugo/internal/httpx"
	"github.com/hugo-ai/hugo/internal/store/bots"
	"github.com/hugo-ai/hugo/internal/store/computers"
	corestore "github.com/hugo-ai/hugo/internal/store/core"
	storedevices "github.com/hugo-ai/hugo/internal/store/devices"
	"github.com/hugo-ai/hugo/internal/telemetry"
	"github.com/hugo-ai/hugo/internal/tunnel/forward"
	tunnelhub "github.com/hugo-ai/hugo/internal/tunnel/hub"
	"github.com/hugo-ai/hugo/internal/tunnel/routing"
	"github.com/hugo-ai/hugo/pkg/ports"
	"github.com/hugo-ai/hugo/pkg/ports/core/conformance"
	"github.com/hugo-ai/hugo/pkg/ports/core/fakes"
	"github.com/hugo-ai/hugo/pkg/ports/prodcap"
)

// --- Tunnel & Store Test Harness ---

type memDeviceLookup struct {
	mu      sync.RWMutex
	devices map[string]storedevices.Device
}

func newMemDeviceLookup() *memDeviceLookup {
	return &memDeviceLookup{devices: make(map[string]storedevices.Device)}
}

func (m *memDeviceLookup) put(d storedevices.Device) {
	m.mu.Lock()
	m.devices[d.ID] = d
	m.mu.Unlock()
}

func (m *memDeviceLookup) GetDeviceByID(_ context.Context, deviceID string) (storedevices.Device, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	d, ok := m.devices[deviceID]
	if !ok {
		return storedevices.Device{}, ports.ErrNotFound
	}
	return d, nil
}

type fakeBotEndpoint struct {
	deviceID  string
	accountID string
	ws        *websocket.Conn
	ymx       *yamux.Session
	srv       *http.Server
	cancel    context.CancelFunc
}

func (b *fakeBotEndpoint) close() {
	if b.srv != nil {
		_ = b.srv.Close()
	}
	if b.ymx != nil {
		_ = b.ymx.Close()
	}
	if b.ws != nil {
		_ = b.ws.Close(websocket.StatusNormalClosure, "test_done")
	}
	if b.cancel != nil {
		b.cancel()
	}
}

type yamuxListener struct {
	ymx *yamux.Session
}

func (l *yamuxListener) Accept() (net.Conn, error) { return l.ymx.Accept() }
func (l *yamuxListener) Close() error              { return l.ymx.Close() }
func (l *yamuxListener) Addr() net.Addr            { return l.ymx.Addr() }

func startTestHub(t *testing.T, replicaID string, lookup *memDeviceLookup) (*tunnelhub.Hub, *httptest.Server) {
	t.Helper()
	verifier := authdevices.NewVerifier(lookup, nil)
	h := tunnelhub.New(tunnelhub.Config{
		Verifier:   verifier,
		ServerName: "hugo.localtest.me",
		ReplicaID:  replicaID,
	})
	mux := http.NewServeMux()
	mux.Handle("/api/v1/tunnel", h)
	ts := httptest.NewServer(mux)
	t.Cleanup(func() {
		ts.Close()
		_ = h.Close()
	})
	return h, ts
}

func connectBotToHub(
	t *testing.T,
	serverURL string,
	lookup *memDeviceLookup,
	accountID string,
	deviceID string,
	botIDs []string,
	botHandler http.Handler,
) *fakeBotEndpoint {
	t.Helper()

	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatalf("ed25519.GenerateKey: %v", err)
	}
	ver := "0.1.0.0.dev"
	lookup.put(storedevices.Device{
		ID:        deviceID,
		AccountID: accountID,
		Name:      "bot-host-" + deviceID,
		Kind:      storedevices.DeviceKindDesktop,
		PublicKey: pub,
		Version:   &ver,
		CreatedAt: time.Now().UTC(),
	})

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	wsURL := "ws" + strings.TrimPrefix(serverURL, "http") + "/api/v1/tunnel"
	ws, _, err := websocket.Dial(ctx, wsURL, &websocket.DialOptions{
		Subprotocols: []string{tunnelhub.Subprotocol},
	})
	if err != nil {
		t.Fatalf("websocket.Dial: %v", err)
	}

	_, rawChallenge, err := ws.Read(ctx)
	if err != nil {
		t.Fatalf("read challenge: %v", err)
	}
	var ch tunnelhub.ChallengeFrame
	if err := json.Unmarshal(rawChallenge, &ch); err != nil {
		t.Fatalf("unmarshal challenge: %v", err)
	}
	nonce, err := base64.StdEncoding.DecodeString(ch.Nonce)
	if err != nil {
		t.Fatalf("decode nonce: %v", err)
	}
	sig, err := authdevices.SignChallenge(priv, nonce, deviceID, ch.ServerName)
	if err != nil {
		t.Fatalf("SignChallenge: %v", err)
	}

	authBytes, err := json.Marshal(tunnelhub.AuthFrame{
		Type:      "auth",
		DeviceID:  deviceID,
		Signature: base64.StdEncoding.EncodeToString(sig),
		Version:   ver,
		Platform:  string(prodcap.PlatformHugod),
		BotIDs:    botIDs,
	})
	if err != nil {
		t.Fatalf("marshal auth: %v", err)
	}
	if err := ws.Write(ctx, websocket.MessageText, authBytes); err != nil {
		t.Fatalf("write auth: %v", err)
	}

	_, rawReady, err := ws.Read(ctx)
	if err != nil {
		t.Fatalf("read ready: %v", err)
	}
	var ready tunnelhub.ReadyFrame
	if err := json.Unmarshal(rawReady, &ready); err != nil {
		t.Fatalf("unmarshal ready: %v", err)
	}
	if ready.Type != "ready" {
		t.Fatalf("expected ready frame, got %+v", ready)
	}

	ws.SetReadLimit(-1)
	connCtx, connCancel := context.WithCancel(context.Background())
	netConn := websocket.NetConn(connCtx, ws, websocket.MessageBinary)
	ymxCfg := yamux.DefaultConfig()
	ymxCfg.LogOutput = io.Discard
	ymx, err := yamux.Server(netConn, ymxCfg)
	if err != nil {
		connCancel()
		t.Fatalf("yamux.Server: %v", err)
	}

	srv := &http.Server{Handler: botHandler}
	go func() {
		_ = srv.Serve(&yamuxListener{ymx: ymx})
	}()

	ep := &fakeBotEndpoint{
		deviceID:  deviceID,
		accountID: accountID,
		ws:        ws,
		ymx:       ymx,
		srv:       srv,
		cancel:    connCancel,
	}
	t.Cleanup(ep.close)
	return ep
}

func waitForSession(t *testing.T, reg *tunnelhub.Registry, accountID, deviceID string) {
	t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		if sess, err := reg.GetForAccount(accountID, deviceID); err == nil && sess != nil && !sess.IsClosed() {
			return
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatalf("session for account=%s device=%s did not register in time", accountID, deviceID)
}

// --- Tenant-Scoped Fake pkg/ports.Repo[T] ---

type fakeTenantRepo[T any] struct {
	mu     sync.RWMutex
	rows   map[string]T
	keyFn  func(T) string
	acctFn func(T) string
}

func newFakeTenantRepo[T any](keyFn, acctFn func(T) string) *fakeTenantRepo[T] {
	return &fakeTenantRepo[T]{
		rows:   make(map[string]T),
		keyFn:  keyFn,
		acctFn: acctFn,
	}
}

func (r *fakeTenantRepo[T]) seed(item T) {
	r.mu.Lock()
	r.rows[r.keyFn(item)] = item
	r.mu.Unlock()
}

func (r *fakeTenantRepo[T]) Get(ctx context.Context, id string) (T, error) {
	var zero T
	acc, err := ports.RequireAccount(ctx)
	if err != nil {
		return zero, err
	}
	r.mu.RLock()
	defer r.mu.RUnlock()
	item, ok := r.rows[id]
	if !ok || r.acctFn(item) != acc {
		return zero, ports.ErrNotFound
	}
	return item, nil
}

func (r *fakeTenantRepo[T]) List(ctx context.Context, _ ports.ListOpts) (ports.Page[T], error) {
	acc, err := ports.RequireAccount(ctx)
	if err != nil {
		return ports.Page[T]{}, err
	}
	r.mu.RLock()
	defer r.mu.RUnlock()
	var out []T
	for _, item := range r.rows {
		if r.acctFn(item) == acc {
			out = append(out, item)
		}
	}
	return ports.Page[T]{Items: out}, nil
}

func (r *fakeTenantRepo[T]) Put(ctx context.Context, item T) error {
	if _, err := ports.RequireAccount(ctx); err != nil {
		return err
	}
	r.seed(item)
	return nil
}

func (r *fakeTenantRepo[T]) Delete(ctx context.Context, id string) error {
	acc, err := ports.RequireAccount(ctx)
	if err != nil {
		return err
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	item, ok := r.rows[id]
	if !ok || r.acctFn(item) != acc {
		return ports.ErrNotFound
	}
	delete(r.rows, id)
	return nil
}

type forwardFunc func(w http.ResponseWriter, r *http.Request, deviceID string) error

func (fn forwardFunc) Forward(w http.ResponseWriter, r *http.Request, deviceID string) error {
	return fn(w, r, deviceID)
}

type unwrapOnlyResponseWriter struct {
	http.ResponseWriter
}

func (u *unwrapOnlyResponseWriter) Unwrap() http.ResponseWriter {
	return u.ResponseWriter
}

type hijackTrackingResponseWriter struct {
	header         http.Header
	writeHeaderCnt int
	writeCnt       int
	hijacked       bool
	conn           net.Conn
}

func newHijackTrackingResponseWriter() (*hijackTrackingResponseWriter, net.Conn) {
	c1, c2 := net.Pipe()
	return &hijackTrackingResponseWriter{
		header: make(http.Header),
		conn:   c1,
	}, c2
}

func (h *hijackTrackingResponseWriter) Header() http.Header { return h.header }
func (h *hijackTrackingResponseWriter) WriteHeader(int)     { h.writeHeaderCnt++ }
func (h *hijackTrackingResponseWriter) Write(p []byte) (int, error) {
	h.writeCnt++
	return len(p), nil
}
func (h *hijackTrackingResponseWriter) Hijack() (net.Conn, *bufio.ReadWriter, error) {
	h.hijacked = true
	return h.conn, bufio.NewReadWriter(bufio.NewReader(h.conn), bufio.NewWriter(h.conn)), nil
}

// --- AC-1: Streaming response first chunk arrives < 100ms ---

func TestAC1_StreamingFirstChunkUnder100ms(t *testing.T) {
	t.Run("local_yamux_sse_unbuffered", func(t *testing.T) {
		lookup := newMemDeviceLookup()
		hub, hubServer := startTestHub(t, "replica-a", lookup)

		chunk1Written := make(chan time.Time, 1)
		releaseChunk2 := make(chan struct{})

		botHandler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "text/event-stream")
			w.Header().Set("Cache-Control", "no-cache")
			w.WriteHeader(http.StatusOK)
			fl, ok := w.(http.Flusher)
			if !ok {
				t.Errorf("bot response writer is not http.Flusher")
				return
			}
			chunk1Written <- time.Now()
			_, _ = io.WriteString(w, "event: token\ndata: hello\n\n")
			fl.Flush()

			// Block chunk 2 until the client proves it already received chunk 1
			// without waiting for response EOF or buffer fill.
			select {
			case <-releaseChunk2:
			case <-r.Context().Done():
				return
			}
			_, _ = io.WriteString(w, "event: done\ndata: world\n\n")
			fl.Flush()
		})

		connectBotToHub(t, hubServer.URL, lookup, "acc_acme", "dev_stream_1", []string{"bot_atlas"}, botHandler)
		waitForSession(t, hub.Sessions(), "acc_acme", "dev_stream_1")

		fwd, err := forward.New(forward.Config{
			Sessions: hub.Sessions(),
		})
		if err != nil {
			t.Fatalf("forward.New: %v", err)
		}

		// Expose through a real HTTP server so full FlushInterval: -1 streaming
		// behavior is exercised over TCP.
		edgeSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			ctx := ports.WithAccount(r.Context(), "acc_acme")
			ctx = forward.WithIdentity(ctx, forward.Identity{
				Actor:     "user:01JOWNER",
				Scopes:    []string{"run:read"},
				AccountID: "acc_acme",
			})
			fwd.ForwardHTTP(w, r.WithContext(ctx), "dev_stream_1", forward.RouteOptions{
				OpClass: forward.OpClassStream,
			})
		}))
		defer edgeSrv.Close()

		req, err := http.NewRequestWithContext(context.Background(), http.MethodGet, edgeSrv.URL+"/api/v1/bots/bot_atlas/events", nil)
		if err != nil {
			t.Fatalf("NewRequest: %v", err)
		}
		req.Header.Set("Accept", "text/event-stream")

		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatalf("GET events: %v", err)
		}
		defer resp.Body.Close()

		if resp.StatusCode != http.StatusOK {
			t.Fatalf("status = %d, want 200", resp.StatusCode)
		}
		if ct := resp.Header.Get("Content-Type"); !strings.HasPrefix(ct, "text/event-stream") {
			t.Fatalf("Content-Type = %q, want text/event-stream", ct)
		}

		reader := bufio.NewReader(resp.Body)
		line1, err := reader.ReadString('\n')
		if err != nil {
			t.Fatalf("read chunk1 line1: %v", err)
		}
		line2, err := reader.ReadString('\n')
		if err != nil {
			t.Fatalf("read chunk1 line2: %v", err)
		}
		receivedAt := time.Now()
		wroteAt := <-chunk1Written
		latency := receivedAt.Sub(wroteAt)

		if strings.TrimSpace(line1) != "event: token" || strings.TrimSpace(line2) != "data: hello" {
			t.Fatalf("unexpected chunk1: %q / %q", line1, line2)
		}
		if latency >= 100*time.Millisecond {
			t.Fatalf("AC-1 violated: first chunk took %v (>= 100ms)", latency)
		}

		// Now release chunk 2 and verify stream completes cleanly.
		close(releaseChunk2)
		rest, err := io.ReadAll(reader)
		if err != nil {
			t.Fatalf("read remainder: %v", err)
		}
		if !strings.Contains(string(rest), "data: world") {
			t.Fatalf("chunk 2 missing from stream remainder: %q", string(rest))
		}
	})

	t.Run("multi_replica_hop_sse_under_100ms", func(t *testing.T) {
		clk := fakes.NewFakeClock(time.Date(2026, 12, 12, 18, 0, 0, 0, time.UTC))
		sharedStore := routing.NewMemoryStore(clk)
		hopSecret := []byte("super-secret-hop-key-for-test-only")

		lookup := newMemDeviceLookup()
		hubA, hubAServer := startTestHub(t, "replica-a", lookup)

		chunk1Written := make(chan time.Time, 1)
		releaseChunk2 := make(chan struct{})
		botHandler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "text/event-stream")
			w.WriteHeader(http.StatusOK)
			fl := w.(http.Flusher)
			chunk1Written <- time.Now()
			_, _ = io.WriteString(w, "data: hopped-first\n\n")
			fl.Flush()
			select {
			case <-releaseChunk2:
			case <-r.Context().Done():
				return
			}
			_, _ = io.WriteString(w, "data: hopped-second\n\n")
			fl.Flush()
		})

		fwdA, err := forward.New(forward.Config{Sessions: hubA.Sessions()})
		if err != nil {
			t.Fatalf("forward.New(A): %v", err)
		}

		var hopperA *routing.Hopper
		hopMuxA := http.NewServeMux()
		hopMuxA.HandleFunc(routing.InternalHopPath, func(w http.ResponseWriter, r *http.Request) {
			hopperA.ServeHTTP(w, r)
		})
		hopServerA := httptest.NewServer(hopMuxA)
		defer hopServerA.Close()

		regA, err := routing.NewRegistry(routing.RegistryConfig{
			Store:       sharedStore,
			ReplicaID:   "replica-a",
			ReplicaAddr: hopServerA.URL,
			Clock:       clk,
		})
		if err != nil {
			t.Fatalf("NewRegistry(A): %v", err)
		}
		regA.AttachHub(hubA)

		hopperA, err = routing.NewHopper(routing.HopConfig{
			Registry:       regA,
			SharedSecret:   hopSecret,
			LocalForwarder: fwdA.LocalForwarder(),
			Clock:          clk,
		})
		if err != nil {
			t.Fatalf("NewHopper(A): %v", err)
		}

		regB, err := routing.NewRegistry(routing.RegistryConfig{
			Store:       sharedStore,
			ReplicaID:   "replica-b",
			ReplicaAddr: "http://127.0.0.1:19999",
			Clock:       clk,
		})
		if err != nil {
			t.Fatalf("NewRegistry(B): %v", err)
		}
		hopperB, err := routing.NewHopper(routing.HopConfig{
			Registry:     regB,
			SharedSecret: hopSecret,
			Clock:        clk,
		})
		if err != nil {
			t.Fatalf("NewHopper(B): %v", err)
		}

		fwdB, err := forward.New(forward.Config{
			RemoteForwarder: hopperB,
		})
		if err != nil {
			t.Fatalf("forward.New(B): %v", err)
		}

		connectBotToHub(t, hubAServer.URL, lookup, "acc_acme", "dev_hop_1", []string{"bot_atlas"}, botHandler)
		waitForSession(t, hubA.Sessions(), "acc_acme", "dev_hop_1")
		// Wait until Hub A's AttachHub hook publishes the Redis route for Replica B.
		deadline := time.Now().Add(3 * time.Second)
		for time.Now().Before(deadline) {
			if _, err := regB.LookupForAccount(context.Background(), "acc_acme", "dev_hop_1"); err == nil {
				break
			}
			time.Sleep(5 * time.Millisecond)
		}

		edgeB := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			ctx := ports.WithAccount(r.Context(), "acc_acme")
			ctx = forward.WithIdentity(ctx, forward.Identity{
				Actor:     "user:01JOWNER",
				Scopes:    []string{"run:read"},
				AccountID: "acc_acme",
			})
			fwdB.ForwardHTTP(w, r.WithContext(ctx), "dev_hop_1", forward.RouteOptions{
				OpClass: forward.OpClassStream,
			})
		}))
		defer edgeB.Close()

		resp, err := http.Get(edgeB.URL + "/api/v1/bots/bot_atlas/events")
		if err != nil {
			t.Fatalf("GET via replica B: %v", err)
		}
		defer resp.Body.Close()

		if resp.StatusCode != http.StatusOK {
			t.Fatalf("hopped status = %d, want 200", resp.StatusCode)
		}
		reader := bufio.NewReader(resp.Body)
		line, err := reader.ReadString('\n')
		if err != nil {
			t.Fatalf("read hopped chunk1: %v", err)
		}
		latency := time.Since(<-chunk1Written)
		if strings.TrimSpace(line) != "data: hopped-first" {
			t.Fatalf("hopped chunk1 = %q, want data: hopped-first", line)
		}
		if latency >= 100*time.Millisecond {
			t.Fatalf("AC-1 violated on multi-replica hop: first chunk took %v (>= 100ms)", latency)
		}
		close(releaseChunk2)
		rest, _ := io.ReadAll(reader)
		if !strings.Contains(string(rest), "data: hopped-second") {
			t.Fatalf("hopped chunk2 missing: %q", string(rest))
		}
	})
}

// --- AC-2: Spoofed client X-Hugo-* headers stripped and replaced with cloud values ---

func TestAC2_ClientSpoofedHeadersStrippedAndReplaced(t *testing.T) {
	lookup := newMemDeviceLookup()
	hub, hubServer := startTestHub(t, "replica-ac2", lookup)

	type capturedReq struct {
		Headers http.Header
	}
	var (
		mu       sync.Mutex
		captured capturedReq
	)

	botMux := http.NewServeMux()
	botMux.HandleFunc("/api/v1/echo-headers", func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		captured = capturedReq{Headers: r.Header.Clone()}
		mu.Unlock()
		w.WriteHeader(http.StatusOK)
		_, _ = io.WriteString(w, `{"ok":true}`)
	})
	// Mount hugod's real IdentityMiddleware on TransportTunnel to verify end-to-end
	// cloud->bot identity contract.
	botTunnelHandler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		ctx := botapp.WithTransport(r.Context(), botapp.TransportTunnel)
		botapi.IdentityMiddleware("acc_acme", nil)(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			id, ok := botapi.IdentityFromContext(r.Context())
			if !ok {
				http.Error(w, "no identity", http.StatusInternalServerError)
				return
			}
			_ = json.NewEncoder(w).Encode(map[string]any{
				"actor":      id.Actor,
				"account_id": id.AccountID,
				"scopes":     id.Scopes,
				"is_owner":   id.IsOwner,
			})
		})).ServeHTTP(w, r.WithContext(ctx))
	})
	botMux.Handle("/api/v1/tunnel-identity", botTunnelHandler)

	connectBotToHub(t, hubServer.URL, lookup, "acc_acme", "dev_ac2", []string{"bot_atlas"}, botMux)
	waitForSession(t, hub.Sessions(), "acc_acme", "dev_ac2")

	// Back Casbin enforcer with an in-memory SQLite core store so X-Hugo-Scopes
	// are resolved strictly through Casbin policies (no role checks in code).
	cs, err := corestore.Open(context.Background(), corestore.Config{
		Dialect: corestore.DialectSQLite,
		DSN:     ":memory:",
	})
	if err != nil {
		t.Fatalf("corestore.Open: %v", err)
	}
	t.Cleanup(func() { _ = cs.Close() })
	if err := cs.Migrate(context.Background()); err != nil {
		t.Fatalf("corestore.Migrate: %v", err)
	}

	enf, err := enforcer.NewFromCoreStore(cs, "")
	if err != nil {
		t.Fatalf("enforcer.NewFromCoreStore: %v", err)
	}
	dom := enforcer.DomainForAccount("acc_acme")
	if _, err := enf.AddPolicy(context.Background(), "role:member", dom, "bot", "read", "allow"); err != nil {
		t.Fatalf("AddPolicy(bot:read): %v", err)
	}
	if _, err := enf.AddPolicy(context.Background(), "role:member", dom, "run", "read", "allow"); err != nil {
		t.Fatalf("AddPolicy(run:read): %v", err)
	}
	if _, err := enf.AddGroupingPolicy(context.Background(), "user:01JMEMBERAC2", "role:member", dom); err != nil {
		t.Fatalf("AddGroupingPolicy: %v", err)
	}

	spanExp := tracetest.NewInMemoryExporter()
	tel, err := telemetry.Setup(
		context.Background(),
		"hugo-cloud",
		telemetry.WithEnvironment("local"),
		telemetry.WithSpanExporter(spanExp),
		telemetry.WithDisableRetry(),
		telemetry.WithSetGlobal(false),
	)
	if err != nil {
		t.Fatalf("telemetry.Setup: %v", err)
	}
	defer func() { _ = tel.Shutdown(context.Background()) }()

	fwd, err := forward.New(forward.Config{
		Sessions:       hub.Sessions(),
		Enforcer:       enf,
		TracerProvider: tel.TracerProvider,
	})
	if err != nil {
		t.Fatalf("forward.New: %v", err)
	}

	t.Run("spoofed_headers_and_credentials_stripped_cloud_values_stamped", func(t *testing.T) {
		ctx := ports.WithAccount(context.Background(), "acc_acme")
		ctx = enforcer.WithPrincipal(ctx, enforcer.Principal{
			Subject:   "user:01JMEMBERAC2",
			UserID:    "01JMEMBERAC2",
			AccountID: "acc_acme",
		})
		parentCtx, parentSpan := tel.TracerProvider.Tracer("test").Start(ctx, "cloud.route")
		ts, err := trace.ParseTraceState("hugo=cloud-edge")
		if err != nil {
			t.Fatalf("ParseTraceState: %v", err)
		}
		sc := parentSpan.SpanContext().WithTraceState(ts)
		parentCtx = trace.ContextWithSpanContext(parentCtx, sc)
		defer parentSpan.End()

		req := httptest.NewRequest(http.MethodPost, "/api/v1/echo-headers", strings.NewReader(`{"hello":"bot"}`)).WithContext(parentCtx)
		// Client attempts every spoofing vector.
		req.Header.Add("X-Hugo-Actor", "attacker@evil.test")
		req.Header.Add("X-Hugo-Actor", "role:owner")
		req.Header.Set("X-Hugo-Scopes", "*:* billing:admin")
		req.Header.Set("X-Hugo-Account", "acc_victim")
		req.Header.Set("X-Hugo-Role", "owner")
		req.Header.Set("X-Hugo-User", "root")
		req.Header.Set("X-Hugo-Token", "leaked-local-install-token")
		req.Header.Set("X-Hugo-Hop-Count", "99")
		req.Header.Set("Authorization", "Bearer top-secret-session-jwt")
		req.Header.Set("Cookie", "hugo_session=top-secret-cookie")
		req.Header.Set("Idempotency-Key", "idem-12345")

		rec := httptest.NewRecorder()
		if err := fwd.Forward(rec, req, "dev_ac2"); err != nil {
			t.Fatalf("Forward: %v", err)
		}
		if rec.Code != http.StatusOK {
			t.Fatalf("status = %d, want 200", rec.Code)
		}

		mu.Lock()
		got := captured.Headers.Clone()
		mu.Unlock()

		if actor := got.Get(forward.HeaderActor); actor != "user:01JMEMBERAC2" {
			t.Fatalf("X-Hugo-Actor = %q, want %q", actor, "user:01JMEMBERAC2")
		}
		if vals := got.Values(forward.HeaderActor); len(vals) != 1 {
			t.Fatalf("expected single X-Hugo-Actor header, got %v", vals)
		}
		if acct := got.Get(forward.HeaderAccount); acct != "acc_acme" {
			t.Fatalf("X-Hugo-Account = %q, want acc_acme", acct)
		}
		scopes := got.Get(forward.HeaderScopes)
		if scopes != "bot:read run:read" {
			t.Fatalf("X-Hugo-Scopes = %q, want %q", scopes, "bot:read run:read")
		}

		for _, forbidden := range []string{
			"X-Hugo-Role",
			"X-Hugo-User",
			"X-Hugo-Token",
			"X-Hugo-Hop-Count",
			"Authorization",
			"Cookie",
		} {
			if v := got.Get(forbidden); v != "" {
				t.Fatalf("forbidden/spoofed header %s leaked to bot: %q", forbidden, v)
			}
		}

		if idem := got.Get("Idempotency-Key"); idem != "idem-12345" {
			t.Fatalf("Idempotency-Key = %q, want idem-12345", idem)
		}

		tp := got.Get("Traceparent")
		if !strings.Contains(tp, sc.TraceID().String()) {
			t.Fatalf("traceparent = %q, want trace ID %s", tp, sc.TraceID().String())
		}
		if gotTS := got.Get("Tracestate"); !strings.Contains(gotTS, "hugo=cloud-edge") {
			t.Fatalf("tracestate = %q, want hugo=cloud-edge", gotTS)
		}
	})

	t.Run("hugod_tunnel_identity_middleware_accepts_cloud_identity", func(t *testing.T) {
		ctx := ports.WithAccount(context.Background(), "acc_acme")
		ctx = forward.WithIdentity(ctx, forward.Identity{
			Actor:     "user:01JVERIFIED",
			Scopes:    []string{"bot:read", "conversation:write"},
			AccountID: "acc_acme",
		})
		req := httptest.NewRequest(http.MethodGet, "/api/v1/tunnel-identity", nil).WithContext(ctx)
		req.Header.Set("X-Hugo-Actor", "spoofed-attacker")
		req.Header.Set("X-Hugo-Scopes", "admin:all")

		rec := httptest.NewRecorder()
		if err := fwd.Forward(rec, req, "dev_ac2"); err != nil {
			t.Fatalf("Forward: %v", err)
		}
		if rec.Code != http.StatusOK {
			t.Fatalf("status = %d body=%s, want 200", rec.Code, rec.Body.String())
		}
		var body struct {
			Actor     string   `json:"actor"`
			AccountID string   `json:"account_id"`
			Scopes    []string `json:"scopes"`
			IsOwner   bool     `json:"is_owner"`
		}
		if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
			t.Fatalf("unmarshal bot identity: %v", err)
		}
		if body.Actor != "user:01JVERIFIED" || body.AccountID != "acc_acme" || body.IsOwner {
			t.Fatalf("unexpected bot identity: %+v", body)
		}
		if len(body.Scopes) != 2 || body.Scopes[0] != "bot:read" || body.Scopes[1] != "conversation:write" {
			t.Fatalf("unexpected bot scopes: %+v", body.Scopes)
		}
	})

	t.Run("unauthenticated_spoof_stripped_and_require_actor_fails_closed", func(t *testing.T) {
		req := httptest.NewRequest(http.MethodGet, "/api/v1/echo-headers", nil)
		req.Header.Set("X-Hugo-Actor", "attacker")
		rec := httptest.NewRecorder()
		if err := fwd.Forward(rec, req, "dev_ac2"); err != nil {
			t.Fatalf("Forward without principal: %v", err)
		}
		mu.Lock()
		gotActor := captured.Headers.Get(forward.HeaderActor)
		mu.Unlock()
		if gotActor != "" {
			t.Fatalf("unauthenticated client spoofed X-Hugo-Actor=%q", gotActor)
		}

		strictFwd, err := forward.New(forward.Config{
			Sessions:     hub.Sessions(),
			RequireActor: true,
		})
		if err != nil {
			t.Fatalf("forward.New(strict): %v", err)
		}
		recStrict := httptest.NewRecorder()
		strictFwd.ForwardHTTP(recStrict, req, "dev_ac2")
		if recStrict.Code != http.StatusUnauthorized {
			t.Fatalf("strict ForwardHTTP without actor status = %d, want 401", recStrict.Code)
		}
	})

	t.Run("multi_replica_hop_strips_client_spoof_and_preserves_cloud_identity_and_trace", func(t *testing.T) {
		clk := fakes.NewFakeClock(time.Date(2026, 12, 12, 18, 0, 0, 0, time.UTC))
		sharedStore := routing.NewMemoryStore(clk)
		hopSecret := []byte("hop-identity-secret-for-test-only")

		var hopperA *routing.Hopper
		hopMuxA := http.NewServeMux()
		hopMuxA.HandleFunc(routing.InternalHopPath, func(w http.ResponseWriter, r *http.Request) {
			hopperA.ServeHTTP(w, r)
		})
		hopServerA := httptest.NewServer(hopMuxA)
		defer hopServerA.Close()

		regA, err := routing.NewRegistry(routing.RegistryConfig{
			Store:       sharedStore,
			ReplicaID:   "replica-ac2-a",
			ReplicaAddr: hopServerA.URL,
			Clock:       clk,
		})
		if err != nil {
			t.Fatalf("NewRegistry(A): %v", err)
		}
		regA.AttachHub(hub)

		hopperA, err = routing.NewHopper(routing.HopConfig{
			Registry:       regA,
			SharedSecret:   hopSecret,
			LocalForwarder: fwd.LocalForwarder(),
			Clock:          clk,
		})
		if err != nil {
			t.Fatalf("NewHopper(A): %v", err)
		}

		regB, err := routing.NewRegistry(routing.RegistryConfig{
			Store:       sharedStore,
			ReplicaID:   "replica-ac2-b",
			ReplicaAddr: "http://127.0.0.1:19998",
			Clock:       clk,
		})
		if err != nil {
			t.Fatalf("NewRegistry(B): %v", err)
		}
		hopperB, err := routing.NewHopper(routing.HopConfig{
			Registry:     regB,
			SharedSecret: hopSecret,
			Clock:        clk,
		})
		if err != nil {
			t.Fatalf("NewHopper(B): %v", err)
		}

		fwdB, err := forward.New(forward.Config{
			RemoteForwarder: hopperB,
			Enforcer:        enf,
			TracerProvider:  tel.TracerProvider,
		})
		if err != nil {
			t.Fatalf("forward.New(B): %v", err)
		}

		ctx := ports.WithAccount(context.Background(), "acc_acme")
		ctx = enforcer.WithPrincipal(ctx, enforcer.Principal{
			Subject:   "user:01JMEMBERAC2",
			UserID:    "01JMEMBERAC2",
			AccountID: "acc_acme",
		})
		parentCtx, parentSpan := tel.TracerProvider.Tracer("test").Start(ctx, "edge.hop")
		defer parentSpan.End()

		req := httptest.NewRequest(http.MethodPost, "/api/v1/echo-headers", strings.NewReader(`{}`)).WithContext(parentCtx)
		req.Header.Set("X-Hugo-Actor", "spoofed-across-hop")
		req.Header.Set("X-Hugo-Scopes", "*:*")
		req.Header.Set("X-Hugo-Role", "owner")
		req.Header.Set("Authorization", "Bearer leaked-secret")
		// Finding 3 regression: client attempts to use Connection (canonical and
		// non-canonical keys) and non-canonical x-hugo-* keys to strip hopped
		// cloud identity/trace headers or smuggle spoofed headers.
		req.Header.Set("Connection", "X-Hugo-Actor, X-Hugo-Scopes, X-Hugo-Account, Traceparent, Tracestate, X-Custom-Drop")
		req.Header.Set("X-Custom-Drop", "must-be-stripped")
		req.Header["connection"] = []string{"X-Hugo-Actor"}
		req.Header["x-hugo-actor"] = []string{"non-canonical-attacker"}
		req.Header["x-hugo-evil"] = []string{"non-canonical-smuggle"}

		rec := httptest.NewRecorder()
		if err := fwdB.Forward(rec, req, "dev_ac2"); err != nil {
			t.Fatalf("hopped Forward: %v", err)
		}
		if rec.Code != http.StatusOK {
			t.Fatalf("hopped Forward status = %d, want 200", rec.Code)
		}

		mu.Lock()
		got := captured.Headers.Clone()
		mu.Unlock()

		if got.Get(forward.HeaderActor) != "user:01JMEMBERAC2" {
			t.Fatalf("hopped X-Hugo-Actor = %q, want user:01JMEMBERAC2", got.Get(forward.HeaderActor))
		}
		if got.Get(forward.HeaderScopes) != "bot:read run:read" {
			t.Fatalf("hopped X-Hugo-Scopes = %q, want %q", got.Get(forward.HeaderScopes), "bot:read run:read")
		}
		if got.Get(forward.HeaderAccount) != "acc_acme" {
			t.Fatalf("hopped X-Hugo-Account = %q, want acc_acme", got.Get(forward.HeaderAccount))
		}
		for _, forbidden := range []string{"X-Hugo-Role", "X-Hugo-Evil", "X-Custom-Drop", "Authorization"} {
			if v := got.Get(forbidden); v != "" {
				t.Fatalf("spoofed/hop-by-hop header %s leaked across hop: %q", forbidden, v)
			}
		}
		if connHdr := strings.ToLower(got.Get("Connection")); connHdr != "" && connHdr != "close" {
			t.Fatalf("unexpected Connection header reached bot: %q (want empty or transport close)", connHdr)
		}
		if !strings.Contains(got.Get("Traceparent"), parentSpan.SpanContext().TraceID().String()) {
			t.Fatalf("hopped traceparent = %q, want traceID %s", got.Get("Traceparent"), parentSpan.SpanContext().TraceID().String())
		}

		// Also verify valid WebSocket upgrade preserves Upgrade: websocket while
		// still removing attacker-nominated X-Hugo-Actor from Connection.
		var inspectedHopHeaders http.Header
		spyHop := forwardFunc(func(w http.ResponseWriter, r *http.Request, _ string) error {
			inspectedHopHeaders = r.Header.Clone()
			w.WriteHeader(http.StatusOK)
			return nil
		})
		fwdWS, err := forward.New(forward.Config{
			RemoteForwarder: spyHop,
			Enforcer:        enf,
			TracerProvider:  tel.TracerProvider,
		})
		if err != nil {
			t.Fatalf("forward.New(ws): %v", err)
		}
		wsReq := httptest.NewRequest(http.MethodGet, "/api/v1/stream", nil).WithContext(parentCtx)
		wsReq.Header.Set("Connection", "X-Hugo-Actor, Upgrade, X-Drop-Me")
		wsReq.Header.Set("Upgrade", "websocket")
		wsReq.Header.Set("X-Drop-Me", "gone")
		wsRec := httptest.NewRecorder()
		if err := fwdWS.Forward(wsRec, wsReq, "dev_ac2"); err != nil {
			t.Fatalf("ws Forward: %v", err)
		}
		if inspectedHopHeaders.Get("Connection") != "Upgrade" || inspectedHopHeaders.Get("Upgrade") != "websocket" {
			t.Fatalf("websocket upgrade headers = (Connection=%q, Upgrade=%q), want (Upgrade, websocket)",
				inspectedHopHeaders.Get("Connection"), inspectedHopHeaders.Get("Upgrade"))
		}
		if inspectedHopHeaders.Get(forward.HeaderActor) != "user:01JMEMBERAC2" {
			t.Fatalf("ws X-Hugo-Actor = %q, want user:01JMEMBERAC2", inspectedHopHeaders.Get(forward.HeaderActor))
		}
		if inspectedHopHeaders.Get("X-Drop-Me") != "" {
			t.Fatalf("nominated header X-Drop-Me survived: %q", inspectedHopHeaders.Get("X-Drop-Me"))
		}
	})
}

// --- AC-3: OTel histogram hugo.tunnel.forward.latency with service.version + safe logs ---

func TestAC3_ObservabilityForwardLatencyAndSafeLogs(t *testing.T) {
	lookup := newMemDeviceLookup()
	hub, hubServer := startTestHub(t, "replica-ac3", lookup)

	var (
		mu             sync.Mutex
		botTraceparent string
	)
	botHandler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		botTraceparent = r.Header.Get("Traceparent")
		mu.Unlock()
		w.WriteHeader(http.StatusOK)
		_, _ = io.WriteString(w, "SENSITIVE_MESSAGE_BODY_NEVER_LOG")
	})
	connectBotToHub(t, hubServer.URL, lookup, "acc_acme", "dev_ac3", []string{"bot_atlas"}, botHandler)
	waitForSession(t, hub.Sessions(), "acc_acme", "dev_ac3")

	metricReader := sdkmetric.NewManualReader()
	spanExporter := tracetest.NewInMemoryExporter()
	var logBuf bytes.Buffer

	tel, err := telemetry.Setup(
		context.Background(),
		"hugo-cloud",
		telemetry.WithEnvironment("local"),
		telemetry.WithMetricReader(metricReader),
		telemetry.WithSpanExporter(spanExporter),
		telemetry.WithLogWriter(&logBuf),
		telemetry.WithDisableRetry(),
		telemetry.WithSetGlobal(false),
	)
	if err != nil {
		t.Fatalf("telemetry.Setup: %v", err)
	}
	defer func() { _ = tel.Shutdown(context.Background()) }()

	fwd, err := forward.New(forward.Config{
		Sessions:         hub.Sessions(),
		LatencyHistogram: tel.Instruments.TunnelForwardLatency,
		TracerProvider:   tel.TracerProvider,
		Logger:           tel.Logger,
		Propagator:       propagation.NewCompositeTextMapPropagator(propagation.TraceContext{}, propagation.Baggage{}),
	})
	if err != nil {
		t.Fatalf("forward.New: %v", err)
	}

	ctx := ports.WithAccount(context.Background(), "acc_acme")
	ctx = forward.WithIdentity(ctx, forward.Identity{
		Actor:     "user:01JOWNER",
		Scopes:    []string{"bot:read"},
		AccountID: "acc_acme",
	})
	ctx = forward.WithForwardMeta(ctx, forward.ForwardMeta{
		BotID:   "bot_atlas",
		RunID:   "run_01JTEST",
		OpClass: forward.OpClassMessage,
	})

	req := httptest.NewRequest(http.MethodPost, "/api/v1/bots/bot_atlas/messages", strings.NewReader("SECRET_USER_PROMPT_PAYLOAD")).WithContext(ctx)
	req.Header.Set("Authorization", "Bearer SECRET_BEARER_TOKEN_12345")
	req.Header.Set("Cookie", "session=SECRET_COOKIE_67890")
	rec := httptest.NewRecorder()

	if err := fwd.Forward(rec, req, "dev_ac3"); err != nil {
		t.Fatalf("Forward: %v", err)
	}

	// 1. Collect metrics and verify hugo.tunnel.forward.latency + Resource attributes.
	var rm metricdata.ResourceMetrics
	if err := metricReader.Collect(context.Background(), &rm); err != nil {
		t.Fatalf("metricReader.Collect: %v", err)
	}

	resAttrs := make(map[string]string)
	for _, kv := range rm.Resource.Attributes() {
		resAttrs[string(kv.Key)] = kv.Value.Emit()
	}
	if got := resAttrs["service.version"]; got != buildinfo.FullVersion() {
		t.Fatalf("resource service.version = %q, want %q", got, buildinfo.FullVersion())
	}
	if got := resAttrs["service.name"]; got != "hugo-cloud" {
		t.Fatalf("resource service.name = %q, want hugo-cloud", got)
	}
	if got := resAttrs["deployment.environment"]; got != "local" {
		t.Fatalf("resource deployment.environment = %q, want local", got)
	}

	forbiddenMetricAttrs := map[string]bool{
		"account_id":      true,
		"bot_id":          true,
		"run_id":          true,
		"device_id":       true,
		"user_id":         true,
		"conversation_id": true,
		"session_id":      true,
	}

	foundLatency := false
	for _, sm := range rm.ScopeMetrics {
		for _, m := range sm.Metrics {
			if m.Name != telemetry.MetricTunnelForwardLatency {
				continue
			}
			foundLatency = true
			if m.Unit != "ms" {
				t.Fatalf("metric unit = %q, want ms", m.Unit)
			}
			hist, ok := m.Data.(metricdata.Histogram[float64])
			if !ok {
				t.Fatalf("metric data type = %T, want Histogram[float64]", m.Data)
			}
			if len(hist.DataPoints) == 0 {
				t.Fatalf("expected at least 1 datapoint for %s", telemetry.MetricTunnelForwardLatency)
			}
			for _, dp := range hist.DataPoints {
				if dp.Count == 0 {
					t.Fatalf("expected non-zero histogram count")
				}
				hasOpClass := false
				iter := dp.Attributes.Iter()
				for iter.Next() {
					kv := iter.Attribute()
					k := string(kv.Key)
					if forbiddenMetricAttrs[k] {
						t.Fatalf("forbidden high-cardinality attribute %q found on %s", k, telemetry.MetricTunnelForwardLatency)
					}
					if k == "op_class" {
						hasOpClass = true
						if kv.Value.Emit() != forward.OpClassMessage {
							t.Fatalf("op_class = %q, want %q", kv.Value.Emit(), forward.OpClassMessage)
						}
					} else {
						t.Fatalf("unexpected non-catalog attribute %q on %s", k, telemetry.MetricTunnelForwardLatency)
					}
				}
				if !hasOpClass {
					t.Fatalf("missing required op_class attribute on %s", telemetry.MetricTunnelForwardLatency)
				}
			}
		}
	}
	if !foundLatency {
		t.Fatalf("metric %s not recorded", telemetry.MetricTunnelForwardLatency)
	}

	// 2. Verify trace span and W3C traceparent handed to bot.
	spans := spanExporter.GetSpans()
	var forwardSpanID, forwardTraceID string
	for _, sp := range spans {
		if sp.Name == "tunnel.forward" {
			forwardTraceID = sp.SpanContext.TraceID().String()
			forwardSpanID = sp.SpanContext.SpanID().String()
		}
	}
	mu.Lock()
	tp := botTraceparent
	mu.Unlock()
	if forwardTraceID == "" || !strings.Contains(tp, forwardTraceID) {
		t.Fatalf("expected tunnel.forward span traceID %q in bot traceparent %q", forwardTraceID, tp)
	}

	// 3. Verify structured log tun.tun_forward has required fields and zero secrets/bodies.
	rawLogs := logBuf.String()
	for _, secret := range []string{
		"SECRET_BEARER_TOKEN_12345",
		"SECRET_COOKIE_67890",
		"SECRET_USER_PROMPT_PAYLOAD",
		"SENSITIVE_MESSAGE_BODY_NEVER_LOG",
	} {
		if strings.Contains(rawLogs, secret) {
			t.Fatalf("secret or message content %q leaked into logs: %s", secret, rawLogs)
		}
	}

	foundLog := false
	for _, line := range strings.Split(strings.TrimSpace(rawLogs), "\n") {
		if strings.TrimSpace(line) == "" {
			continue
		}
		var entry map[string]any
		if err := json.Unmarshal([]byte(line), &entry); err != nil {
			t.Fatalf("invalid JSON log line: %v (%s)", err, line)
		}
		if entry["msg"] != "tun.tun_forward" {
			continue
		}
		foundLog = true
		for _, field := range []string{"ts", "level", "msg", "service", "version", "commit", "account_id", "bot_id", "run_id", "outcome"} {
			if _, ok := entry[field]; !ok {
				t.Fatalf("tun.tun_forward log missing field %q: %v", field, entry)
			}
		}
		if entry["account_id"] != "acc_acme" || entry["bot_id"] != "bot_atlas" || entry["run_id"] != "run_01JTEST" || entry["outcome"] != "forwarded" {
			t.Fatalf("unexpected tun.tun_forward fields: %v", entry)
		}
		if entry["trace_id"] != forwardTraceID || entry["span_id"] != forwardSpanID {
			t.Fatalf("log trace/span = (%v, %v), want (%s, %s)", entry["trace_id"], entry["span_id"], forwardTraceID, forwardSpanID)
		}
	}
	if !foundLog {
		t.Fatalf("expected tun.tun_forward log event, got: %s", rawLogs)
	}

	// Finding 5 regression: mid-stream abort panics http.ErrAbortHandler AFTER
	// recording hugo.tunnel.forward.latency, tunnel.forward span, and tun.tun_forward log.
	t.Run("aborted_local_stream_records_telemetry_and_repanics_err_abort_handler", func(t *testing.T) {
		abortLookup := newMemDeviceLookup()
		abortHub, abortHubSrv := startTestHub(t, "replica-ac3-abort", abortLookup)

		abortBot := http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			hj, ok := w.(http.Hijacker)
			if !ok {
				t.Errorf("bot writer does not support Hijack")
				return
			}
			conn, rw, err := hj.Hijack()
			if err != nil {
				t.Errorf("Hijack: %v", err)
				return
			}
			// Send response headers claiming 10000 bytes, write only 5 bytes, then
			// abruptly close the yamux stream so ReverseProxy panics http.ErrAbortHandler.
			_, _ = rw.WriteString("HTTP/1.1 200 OK\r\nContent-Type: text/event-stream\r\nContent-Length: 10000\r\n\r\nhello")
			_ = rw.Flush()
			_ = conn.Close()
		})
		connectBotToHub(t, abortHubSrv.URL, abortLookup, "acc_acme", "dev_ac3_abort", []string{"bot_atlas"}, abortBot)
		waitForSession(t, abortHub.Sessions(), "acc_acme", "dev_ac3_abort")

		abortReader := sdkmetric.NewManualReader()
		abortSpans := tracetest.NewInMemoryExporter()
		var abortLogBuf bytes.Buffer
		abortTel, err := telemetry.Setup(
			context.Background(),
			"hugo-cloud",
			telemetry.WithEnvironment("local"),
			telemetry.WithMetricReader(abortReader),
			telemetry.WithSpanExporter(abortSpans),
			telemetry.WithLogWriter(&abortLogBuf),
			telemetry.WithDisableRetry(),
			telemetry.WithSetGlobal(false),
		)
		if err != nil {
			t.Fatalf("telemetry.Setup(abort): %v", err)
		}
		defer func() { _ = abortTel.Shutdown(context.Background()) }()

		abortFwd, err := forward.New(forward.Config{
			Sessions:         abortHub.Sessions(),
			LatencyHistogram: abortTel.Instruments.TunnelForwardLatency,
			TracerProvider:   abortTel.TracerProvider,
			Logger:           abortTel.Logger,
		})
		if err != nil {
			t.Fatalf("forward.New(abort): %v", err)
		}

		abortCtx := ports.WithAccount(context.Background(), "acc_acme")
		// Provide http.ServerContextKey so stdlib httputil.ReverseProxy takes its
		// production panic(http.ErrAbortHandler) path rather than test suppression.
		abortCtx = context.WithValue(abortCtx, http.ServerContextKey, &http.Server{})
		abortCtx = forward.WithForwardMeta(abortCtx, forward.ForwardMeta{
			BotID:   "bot_atlas",
			RunID:   "run_abort_1",
			OpClass: forward.OpClassStream,
		})
		abortReq := httptest.NewRequest(http.MethodGet, "/api/v1/bots/bot_atlas/events", nil).WithContext(abortCtx)
		abortRec := httptest.NewRecorder()

		var recovered any
		func() {
			defer func() {
				recovered = recover()
			}()
			_ = abortFwd.Forward(abortRec, abortReq, "dev_ac3_abort")
		}()

		if recovered != http.ErrAbortHandler {
			t.Fatalf("expected re-panicked http.ErrAbortHandler, got %#v", recovered)
		}

		var abortRM metricdata.ResourceMetrics
		if err := abortReader.Collect(context.Background(), &abortRM); err != nil {
			t.Fatalf("abortReader.Collect: %v", err)
		}
		recorded := false
		for _, sm := range abortRM.ScopeMetrics {
			for _, m := range sm.Metrics {
				if m.Name == telemetry.MetricTunnelForwardLatency {
					if hist, ok := m.Data.(metricdata.Histogram[float64]); ok && len(hist.DataPoints) > 0 && hist.DataPoints[0].Count > 0 {
						recorded = true
					}
				}
			}
		}
		if !recorded {
			t.Fatalf("expected %s to be recorded on aborted stream", telemetry.MetricTunnelForwardLatency)
		}

		foundAbortLog := false
		for _, line := range strings.Split(strings.TrimSpace(abortLogBuf.String()), "\n") {
			if strings.TrimSpace(line) == "" {
				continue
			}
			var entry map[string]any
			if err := json.Unmarshal([]byte(line), &entry); err != nil {
				continue
			}
			if entry["msg"] == "tun.tun_forward" && entry["outcome"] == "stream_aborted" {
				foundAbortLog = true
				if entry["run_id"] != "run_abort_1" || entry["status"] != float64(http.StatusOK) {
					t.Fatalf("unexpected aborted stream log fields: %v", entry)
				}
			}
		}
		if !foundAbortLog {
			t.Fatalf("expected tun.tun_forward log with outcome=stream_aborted, got: %s", abortLogBuf.String())
		}

		foundAbortSpan := false
		for _, sp := range abortSpans.GetSpans() {
			if sp.Name == "tunnel.forward" {
				for _, kv := range sp.Attributes {
					if string(kv.Key) == "outcome" && kv.Value.Emit() == "stream_aborted" {
						foundAbortSpan = true
					}
				}
			}
		}
		if !foundAbortSpan {
			t.Fatalf("expected tunnel.forward span with outcome=stream_aborted")
		}
	})
}

// --- AC-4: Target resolution, offline 503 / queue hook, limits, conformance & WireApp ---

func TestAC4_TargetResolutionOfflineMappingQueueHookAndWireApp(t *testing.T) {
	t.Run("target_resolver_placements_leases_and_tenant_isolation", func(t *testing.T) {
		now := time.Date(2026, 12, 12, 18, 0, 0, 0, time.UTC)
		clk := fakes.NewFakeClock(now)

		botRepo := newFakeTenantRepo(func(b bots.Bot) string { return b.ID }, func(b bots.Bot) string { return b.AccountID })
		leaseRepo := newFakeTenantRepo(func(l storedevices.BotLease) string { return l.BotID }, func(l storedevices.BotLease) string { return l.AccountID })
		compRepo := newFakeTenantRepo(func(c computers.Computer) string { return c.ID }, func(c computers.Computer) string { return c.AccountID })
		devRepo := newFakeTenantRepo(func(d storedevices.Device) string { return d.ID }, func(d storedevices.Device) string { return d.AccountID })

		compID := "comp_1"
		compDevID := "dev_comp_1"
		goneCompID := "comp_gone"
		goneDevID := "dev_gone"
		revokedAt := now.Add(-time.Hour)
		deletedAt := now.Add(-time.Minute)

		devRepo.seed(storedevices.Device{ID: "dev_host_1", AccountID: "acc_acme", Kind: storedevices.DeviceKindDesktop})
		devRepo.seed(storedevices.Device{ID: "dev_host_2", AccountID: "acc_acme", Kind: storedevices.DeviceKindServer})
		devRepo.seed(storedevices.Device{ID: compDevID, AccountID: "acc_acme", Kind: storedevices.DeviceKindCompanion})
		devRepo.seed(storedevices.Device{ID: "dev_revoked", AccountID: "acc_acme", Kind: storedevices.DeviceKindDesktop, RevokedAt: &revokedAt})
		devRepo.seed(storedevices.Device{ID: "dev_other_tenant", AccountID: "acc_beta", Kind: storedevices.DeviceKindDesktop})

		compRepo.seed(computers.Computer{ID: compID, AccountID: "acc_acme", State: "running", DeviceID: &compDevID})
		compRepo.seed(computers.Computer{ID: goneCompID, AccountID: "acc_acme", State: "gone", DeviceID: &goneDevID})

		botRepo.seed(bots.Bot{ID: "bot_host", AccountID: "acc_acme", Placement: forward.PlacementHost})
		botRepo.seed(bots.Bot{ID: "bot_local", AccountID: "acc_acme", Placement: forward.PlacementLocal})
		botRepo.seed(bots.Bot{ID: "bot_comp", AccountID: "acc_acme", Placement: forward.PlacementCompanion, ComputerID: &compID})
		botRepo.seed(bots.Bot{ID: "bot_comp_gone", AccountID: "acc_acme", Placement: forward.PlacementCompanion, ComputerID: &goneCompID})
		botRepo.seed(bots.Bot{ID: "bot_ha", AccountID: "acc_acme", Placement: forward.PlacementHostWithFailover, ComputerID: &compID})
		botRepo.seed(bots.Bot{ID: "bot_deleted", AccountID: "acc_acme", Placement: forward.PlacementHost, DeletedAt: &deletedAt})
		botRepo.seed(bots.Bot{ID: "bot_beta", AccountID: "acc_beta", Placement: forward.PlacementHost})

		leaseRepo.seed(storedevices.BotLease{
			BotID:     "bot_host",
			AccountID: "acc_acme",
			DeviceID:  "dev_host_2",
			Fence:     3,
			ExpiresAt: now.Add(30 * time.Second),
		})
		leaseRepo.seed(storedevices.BotLease{
			BotID:     "bot_ha",
			AccountID: "acc_acme",
			DeviceID:  compDevID, // Failover lease held by companion!
			Fence:     5,
			ExpiresAt: now.Add(30 * time.Second),
		})

		onlineSet := map[string]bool{
			"acc_acme:dev_host_1": true,
			"acc_acme:dev_comp_1": true,
		}
		resolver, err := forward.NewTargetResolver(forward.TargetResolverConfig{
			Bots:      botRepo,
			Leases:    leaseRepo,
			Computers: compRepo,
			Devices:   devRepo,
			Online: forward.OnlineCheckerFunc(func(_ context.Context, acc, dev string) bool {
				return onlineSet[acc+":"+dev]
			}),
			Clock: clk,
		})
		if err != nil {
			t.Fatalf("NewTargetResolver: %v", err)
		}

		// Missing tenant context -> ErrMissingAccount.
		if _, err := resolver.Resolve(context.Background(), "bot_host"); !errors.Is(err, ports.ErrMissingAccount) {
			t.Fatalf("missing account err = %v, want ErrMissingAccount", err)
		}

		ctxAcme := ports.WithAccount(context.Background(), "acc_acme")

		// Cross-tenant bot -> ErrNotFound (404).
		if _, err := resolver.Resolve(ctxAcme, "bot_beta"); !errors.Is(err, ports.ErrNotFound) {
			t.Fatalf("cross-tenant bot err = %v, want ErrNotFound", err)
		}

		// Soft-deleted bot -> ErrNotFound (404).
		if _, err := resolver.Resolve(ctxAcme, "bot_deleted"); !errors.Is(err, ports.ErrNotFound) {
			t.Fatalf("deleted bot err = %v, want ErrNotFound", err)
		}

		// Host bot with active lease -> resolves lease holder.
		got, err := resolver.Resolve(ctxAcme, "bot_host")
		if err != nil || got.DeviceID != "dev_host_2" || !got.LeaseActive || got.Fence != 3 || got.Source != forward.TargetSourceLease {
			t.Fatalf("bot_host target = %+v, err = %v", got, err)
		}

		// Multi-device account (dev_host_1 + dev_host_2): an unleased host/local bot
		// MUST NOT be misrouted to an arbitrary online device.
		if gotUnleased, err := resolver.Resolve(ctxAcme, "bot_local"); !errors.Is(err, ports.ErrBotOffline) || gotUnleased.DeviceID != "" {
			t.Fatalf("multi-device unleased bot_local = (%+v, %v), want (empty DeviceID, ErrBotOffline)", gotUnleased, err)
		}

		// Companion bot -> resolves bound computer device.
		got, err = resolver.Resolve(ctxAcme, "bot_comp")
		if err != nil || got.DeviceID != compDevID || got.Source != forward.TargetSourceCompanion {
			t.Fatalf("bot_comp target = %+v, err = %v", got, err)
		}

		// Gone companion computer -> ErrBotOffline.
		if _, err := resolver.Resolve(ctxAcme, "bot_comp_gone"); !errors.Is(err, ports.ErrBotOffline) {
			t.Fatalf("bot_comp_gone err = %v, want ErrBotOffline", err)
		}

		// host_with_failover with companion failover lease -> routes to companion.
		got, err = resolver.Resolve(ctxAcme, "bot_ha")
		if err != nil || got.DeviceID != compDevID || got.Fence != 5 || got.Source != forward.TargetSourceFailoverLease {
			t.Fatalf("bot_ha failover target = %+v, err = %v", got, err)
		}

		// Finding 2 regression: once leases expire in a multi-device account,
		// TargetResolver MUST return ErrBotOffline while preserving the bot's
		// last-held DeviceID (never misrouting to unrelated dev_host_1!).
		clk.Advance(time.Minute)
		got, err = resolver.Resolve(ctxAcme, "bot_host")
		if !errors.Is(err, ports.ErrBotOffline) || got.DeviceID != "dev_host_2" || got.LeaseActive || got.Source != forward.TargetSourceExpiredLease {
			t.Fatalf("bot_host expired lease = (%+v, %v), want (DeviceID=dev_host_2, TargetSourceExpiredLease, ErrBotOffline)", got, err)
		}
		got, err = resolver.Resolve(ctxAcme, "bot_ha")
		if !errors.Is(err, ports.ErrBotOffline) || got.DeviceID != compDevID || got.LeaseActive || got.Source != forward.TargetSourceExpiredLease {
			t.Fatalf("bot_ha expired failover lease = (%+v, %v), want (DeviceID=%s, TargetSourceExpiredLease, ErrBotOffline)", got, err, compDevID)
		}

		// Revoked lease holder is never targeted and never misroutes in a multi-device account.
		leaseRepo.seed(storedevices.BotLease{
			BotID:     "bot_host",
			AccountID: "acc_acme",
			DeviceID:  "dev_revoked",
			Fence:     9,
			ExpiresAt: clk.Now().Add(time.Minute),
		})
		got, err = resolver.Resolve(ctxAcme, "bot_host")
		if !errors.Is(err, ports.ErrBotOffline) || got.DeviceID != "" {
			t.Fatalf("revoked lease holder must fail closed without misrouting; got (%+v, %v)", got, err)
		}

		// Single-host-device account (acc_solo): sole non-revoked host device
		// fallback succeeds when the bot has no conflicting device binding.
		soloRevokedAt := now.Add(-2 * time.Hour)
		devRepo.seed(storedevices.Device{ID: "dev_solo_1", AccountID: "acc_solo", Kind: storedevices.DeviceKindDesktop})
		devRepo.seed(storedevices.Device{ID: "dev_solo_old", AccountID: "acc_solo", Kind: storedevices.DeviceKindDesktop, RevokedAt: &soloRevokedAt})
		devRepo.seed(storedevices.Device{ID: "dev_solo_comp", AccountID: "acc_solo", Kind: storedevices.DeviceKindCompanion})
		soloCompID := "comp_solo"
		botRepo.seed(bots.Bot{ID: "bot_solo", AccountID: "acc_solo", Placement: forward.PlacementLocal})
		botRepo.seed(bots.Bot{ID: "bot_solo_conflict", AccountID: "acc_solo", Placement: forward.PlacementHost, ComputerID: &soloCompID})

		ctxSolo := ports.WithAccount(context.Background(), "acc_solo")
		// When sole host device is offline, preserve DeviceID alongside ErrBotOffline.
		got, err = resolver.Resolve(ctxSolo, "bot_solo")
		if !errors.Is(err, ports.ErrBotOffline) || got.DeviceID != "dev_solo_1" || got.Source != forward.TargetSourceHostDevice {
			t.Fatalf("offline sole-device bot_solo = (%+v, %v), want (DeviceID=dev_solo_1, ErrBotOffline)", got, err)
		}
		// When sole host device is online, resolve cleanly.
		onlineSet["acc_solo:dev_solo_1"] = true
		got, err = resolver.Resolve(ctxSolo, "bot_solo")
		if err != nil || got.DeviceID != "dev_solo_1" || got.Source != forward.TargetSourceHostDevice {
			t.Fatalf("online sole-device bot_solo = (%+v, %v), want DeviceID=dev_solo_1", got, err)
		}
		// Conflicting computer binding on host-only bot prevents sole-device fallback.
		if gotConf, err := resolver.Resolve(ctxSolo, "bot_solo_conflict"); !errors.Is(err, ports.ErrBotOffline) || gotConf.DeviceID != "" {
			t.Fatalf("conflicting binding bot_solo_conflict = (%+v, %v), want (empty, ErrBotOffline)", gotConf, err)
		}

		// Verify ForwardForBot passes the preserved DeviceID from expired lease
		// into OfflineContext.DeviceID for per-device QueueHook command queuing.
		leaseRepo.seed(storedevices.BotLease{
			BotID:     "bot_host",
			AccountID: "acc_acme",
			DeviceID:  "dev_host_2",
			Fence:     10,
			ExpiresAt: clk.Now().Add(-time.Second), // expired
		})
		fwdForQueue, err := forward.New(forward.Config{TargetResolver: resolver})
		if err != nil {
			t.Fatalf("forward.New(queue): %v", err)
		}
		var queuedInfo forward.OfflineContext
		recQ := httptest.NewRecorder()
		fwdForQueue.ForwardForBot(recQ, httptest.NewRequest(http.MethodPost, "/api/v1/bots/bot_host/messages", strings.NewReader(`{"text":"hi"}`)).WithContext(ctxAcme), "bot_host", forward.RouteOptions{
			OpClass:   forward.OpClassMessage,
			Queueable: true,
			QueueHook: func(w http.ResponseWriter, _ *http.Request, info forward.OfflineContext) error {
				queuedInfo = info
				w.WriteHeader(http.StatusAccepted)
				return nil
			},
		})
		if recQ.Code != http.StatusAccepted || queuedInfo.DeviceID != "dev_host_2" || queuedInfo.BotID != "bot_host" {
			t.Fatalf("ForwardForBot queue hook = (status=%d, info=%+v), want (202, DeviceID=dev_host_2)", recQ.Code, queuedInfo)
		}
	})

	t.Run("offline_503_problem_json_and_queue_hook_and_middleware", func(t *testing.T) {
		lookup := newMemDeviceLookup()
		hub, hubServer := startTestHub(t, "replica-ac4", lookup)

		connectBotToHub(t, hubServer.URL, lookup, "acc_beta", "dev_beta_only", []string{"bot_beta"}, http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			w.WriteHeader(http.StatusOK)
			_, _ = io.WriteString(w, "beta-secret")
		}))
		waitForSession(t, hub.Sessions(), "acc_beta", "dev_beta_only")

		botRepo := newFakeTenantRepo(func(b bots.Bot) string { return b.ID }, func(b bots.Bot) string { return b.AccountID })
		botRepo.seed(bots.Bot{ID: "bot_offline", AccountID: "acc_acme", Placement: forward.PlacementHost})
		resolver, err := forward.NewTargetResolver(forward.TargetResolverConfig{Bots: botRepo})
		if err != nil {
			t.Fatalf("NewTargetResolver: %v", err)
		}

		fwd, err := forward.New(forward.Config{
			Sessions:       hub.Sessions(),
			TargetResolver: resolver,
		})
		if err != nil {
			t.Fatalf("forward.New: %v", err)
		}

		r := chi.NewRouter()
		r.Route("/api/v1/bots/{botId}", func(r chi.Router) {
			r.With(fwd.Middleware(forward.RouteOptions{
				OpClass:   forward.OpClassLive,
				Queueable: false,
			})).Get("/live", http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				t.Errorf("next handler should not run when botId is present")
			}))

			r.With(fwd.Middleware(forward.RouteOptions{
				OpClass:   forward.OpClassMessage,
				Queueable: true,
				QueueHook: func(w http.ResponseWriter, _ *http.Request, info forward.OfflineContext) error {
					w.Header().Set("Content-Type", "application/json")
					w.WriteHeader(http.StatusAccepted)
					return json.NewEncoder(w).Encode(map[string]string{
						"queued":     "true",
						"account_id": info.AccountID,
						"bot_id":     info.BotID,
						"op_class":   info.OpClass,
					})
				},
			})).Post("/messages", http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				t.Errorf("next handler should not run when botId is present")
			}))
		})

		ctxAcme := ports.WithAccount(context.Background(), "acc_acme")
		rec503 := httptest.NewRecorder()
		r.ServeHTTP(rec503, httptest.NewRequest(http.MethodGet, "/api/v1/bots/bot_offline/live", nil).WithContext(ctxAcme))
		if rec503.Code != http.StatusServiceUnavailable {
			t.Fatalf("offline non-queueable status = %d, want 503 (body=%s)", rec503.Code, rec503.Body.String())
		}
		if ct := rec503.Header().Get("Content-Type"); !strings.HasPrefix(ct, httpx.ContentTypeProblemJSON) {
			t.Fatalf("Content-Type = %q, want %s", ct, httpx.ContentTypeProblemJSON)
		}
		if ver := rec503.Header().Get(buildinfo.HeaderVersion); ver != buildinfo.FullVersion() {
			t.Fatalf("X-Hugo-Version = %q, want %q", ver, buildinfo.FullVersion())
		}
		var prob httpx.Problem
		if err := json.Unmarshal(rec503.Body.Bytes(), &prob); err != nil {
			t.Fatalf("unmarshal Problem JSON: %v", err)
		}
		if prob.Code != httpx.CodeBotOffline || prob.Status != http.StatusServiceUnavailable {
			t.Fatalf("unexpected Problem JSON: %+v", prob)
		}

		// Queueable offline -> invokes QueueHook (202 Accepted).
		rec202 := httptest.NewRecorder()
		r.ServeHTTP(rec202, httptest.NewRequest(http.MethodPost, "/api/v1/bots/bot_offline/messages", strings.NewReader(`{}`)).WithContext(ctxAcme))
		if rec202.Code != http.StatusAccepted {
			t.Fatalf("offline queueable status = %d, want 202 (body=%s)", rec202.Code, rec202.Body.String())
		}
		var queued map[string]string
		if err := json.Unmarshal(rec202.Body.Bytes(), &queued); err != nil {
			t.Fatalf("unmarshal queued response: %v", err)
		}
		if queued["queued"] != "true" || queued["bot_id"] != "bot_offline" || queued["account_id"] != "acc_acme" {
			t.Fatalf("unexpected queued response: %+v", queued)
		}

		// Cross-tenant device isolation: acc_acme cannot reach acc_beta's live session!
		recCross := httptest.NewRecorder()
		fwd.ForwardHTTP(recCross, httptest.NewRequest(http.MethodGet, "/api/v1/ping", nil).WithContext(ctxAcme), "dev_beta_only")
		if recCross.Code != http.StatusServiceUnavailable {
			t.Fatalf("cross-tenant device forward status = %d, want 503 bot_offline", recCross.Code)
		}

		// Oversized body (> 16 MiB) -> 413 payload_too_large before opening stream.
		connectBotToHub(t, hubServer.URL, lookup, "acc_acme", "dev_size_check", []string{"bot_atlas"}, http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			w.WriteHeader(http.StatusOK)
		}))
		waitForSession(t, hub.Sessions(), "acc_acme", "dev_size_check")

		bigReq := httptest.NewRequest(http.MethodPost, "/api/v1/upload", nil).WithContext(ctxAcme)
		bigReq.ContentLength = tunnelhub.DefaultMaxBodyBytes + 1
		rec413 := httptest.NewRecorder()
		fwd.ForwardHTTP(rec413, bigReq, "dev_size_check")
		if rec413.Code != http.StatusRequestEntityTooLarge {
			t.Fatalf("oversized request status = %d, want 413 (body=%s)", rec413.Code, rec413.Body.String())
		}
	})

	// Finding 1 regression: post-send upstream EOF MUST return 502 (ErrUpstreamClosed)
	// and MUST NOT fall back to RemoteForwarder or invoke QueueHook with a drained body.
	t.Run("post_send_eof_returns_502_without_remote_fallback_or_queue_hook", func(t *testing.T) {
		lookup := newMemDeviceLookup()
		hub, hubServer := startTestHub(t, "replica-eof", lookup)

		var botReadBody atomic.Int64
		dropHandler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			n, _ := io.Copy(io.Discard, r.Body)
			botReadBody.Add(n)
			hj, ok := w.(http.Hijacker)
			if !ok {
				return
			}
			conn, _, err := hj.Hijack()
			if err == nil {
				// Abruptly close the yamux stream before writing any HTTP response headers.
				_ = conn.Close()
			}
		})
		connectBotToHub(t, hubServer.URL, lookup, "acc_acme", "dev_eof_drop", []string{"bot_atlas"}, dropHandler)
		waitForSession(t, hub.Sessions(), "acc_acme", "dev_eof_drop")

		var remoteCalls atomic.Int32
		var queueCalls atomic.Int32
		fwd, err := forward.New(forward.Config{
			Sessions: hub.Sessions(),
			RemoteForwarder: forwardFunc(func(_ http.ResponseWriter, _ *http.Request, _ string) error {
				remoteCalls.Add(1)
				return nil
			}),
		})
		if err != nil {
			t.Fatalf("forward.New: %v", err)
		}

		ctxAcme := ports.WithAccount(context.Background(), "acc_acme")
		payload := `{"message":"important non-idempotent payload"}`
		req := httptest.NewRequest(http.MethodPost, "/api/v1/bots/bot_atlas/messages", strings.NewReader(payload)).WithContext(ctxAcme)
		rec := httptest.NewRecorder()

		fwd.ForwardHTTP(rec, req, "dev_eof_drop", forward.RouteOptions{
			OpClass:   forward.OpClassMessage,
			Queueable: true,
			QueueHook: func(w http.ResponseWriter, _ *http.Request, _ forward.OfflineContext) error {
				queueCalls.Add(1)
				w.WriteHeader(http.StatusAccepted)
				return nil
			},
		})

		if rec.Code != http.StatusBadGateway {
			t.Fatalf("post-send EOF status = %d, want 502 (body=%s)", rec.Code, rec.Body.String())
		}
		var prob httpx.Problem
		if err := json.Unmarshal(rec.Body.Bytes(), &prob); err != nil {
			t.Fatalf("unmarshal 502 Problem JSON: %v", err)
		}
		if prob.Code != httpx.CodeUpstreamUnavailable || prob.Status != http.StatusBadGateway {
			t.Fatalf("unexpected 502 Problem JSON: %+v", prob)
		}
		if remoteCalls.Load() != 0 {
			t.Fatalf("RemoteForwarder was called %d times after post-send EOF (want 0)", remoteCalls.Load())
		}
		if queueCalls.Load() != 0 {
			t.Fatalf("QueueHook was called %d times after post-send EOF (want 0)", queueCalls.Load())
		}
		if botReadBody.Load() != int64(len(payload)) {
			t.Fatalf("expected bot to have consumed request body (%d bytes), got %d", len(payload), botReadBody.Load())
		}

		// Direct Forward call must return ErrUpstreamClosed (NOT ErrBotOffline).
		req2 := httptest.NewRequest(http.MethodPost, "/api/v1/bots/bot_atlas/messages", strings.NewReader(payload)).WithContext(ctxAcme)
		err = fwd.Forward(httptest.NewRecorder(), req2, "dev_eof_drop")
		if !errors.Is(err, forward.ErrUpstreamClosed) || errors.Is(err, ports.ErrBotOffline) {
			t.Fatalf("direct Forward post-send EOF err = %v, want ErrUpstreamClosed (and not ErrBotOffline)", err)
		}
	})

	// Finding 4 regression: if response headers/chunks were already committed to
	// w before Forward returns an error, ForwardHTTP MUST NOT append Problem JSON
	// or invoke QueueHook.
	t.Run("committed_stream_error_does_not_append_problem_json", func(t *testing.T) {
		var queueCalls atomic.Int32
		partialRemote := forwardFunc(func(w http.ResponseWriter, _ *http.Request, _ string) error {
			w.Header().Set("Content-Type", "text/event-stream")
			w.WriteHeader(http.StatusOK)
			_, _ = io.WriteString(w, "data: partial-chunk\n\n")
			return ports.ErrBotOffline
		})
		fwd, err := forward.New(forward.Config{
			RemoteForwarder: partialRemote,
		})
		if err != nil {
			t.Fatalf("forward.New: %v", err)
		}

		rec := httptest.NewRecorder()
		req := httptest.NewRequest(http.MethodGet, "/api/v1/bots/bot_atlas/events", nil)
		fwd.ForwardHTTP(rec, req, "dev_partial", forward.RouteOptions{
			OpClass:   forward.OpClassStream,
			Queueable: true,
			QueueHook: func(w http.ResponseWriter, _ *http.Request, _ forward.OfflineContext) error {
				queueCalls.Add(1)
				w.WriteHeader(http.StatusAccepted)
				return nil
			},
		})

		if rec.Code != http.StatusOK {
			t.Fatalf("committed stream status = %d, want 200", rec.Code)
		}
		if rec.Body.String() != "data: partial-chunk\n\n" {
			t.Fatalf("committed stream corrupted: got %q, want %q", rec.Body.String(), "data: partial-chunk\n\n")
		}
		if queueCalls.Load() != 0 {
			t.Fatalf("QueueHook called %d times on committed stream (want 0)", queueCalls.Load())
		}
	})

	// Round 2 Finding 1 regression: ErrUpstreamClosed wraps ports.ErrUpstreamUnavailable
	// so httpx.FromError and cross-replica routing.Hopper.ServeHTTP map post-send
	// stream drops to HTTP 502 Bad Gateway (upstream_unavailable), NOT 500 internal.
	t.Run("err_upstream_closed_wraps_upstream_unavailable_and_hops_as_502", func(t *testing.T) {
		if !errors.Is(forward.ErrUpstreamClosed, ports.ErrUpstreamUnavailable) {
			t.Fatalf("expected ErrUpstreamClosed to wrap ports.ErrUpstreamUnavailable")
		}

		probRec := httptest.NewRecorder()
		httpx.FromError(probRec, httptest.NewRequest(http.MethodPost, "/api/v1/bots/bot_atlas/messages", nil), forward.ErrUpstreamClosed)
		if probRec.Code != http.StatusBadGateway {
			t.Fatalf("httpx.FromError(ErrUpstreamClosed) status = %d, want 502 (body=%s)", probRec.Code, probRec.Body.String())
		}
		var mapped httpx.Problem
		if err := json.Unmarshal(probRec.Body.Bytes(), &mapped); err != nil {
			t.Fatalf("unmarshal Problem JSON: %v", err)
		}
		if mapped.Code != httpx.CodeUpstreamUnavailable || mapped.Status != http.StatusBadGateway {
			t.Fatalf("unexpected httpx.FromError Problem: %+v", mapped)
		}

		// End-to-end multi-replica hop: Replica B -> Hopper B -> Replica A
		// Hopper.ServeHTTP -> LocalForwarder -> yamux -> bot drops after reading body.
		clk := fakes.NewFakeClock(time.Date(2026, 12, 12, 19, 0, 0, 0, time.UTC))
		sharedStore := routing.NewMemoryStore(clk)
		hopSecret := []byte("hop-502-regression-secret-for-test")

		lookup := newMemDeviceLookup()
		hubA, hubASrv := startTestHub(t, "replica-502-a", lookup)

		dropBot := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			_, _ = io.Copy(io.Discard, r.Body)
			if hj, ok := w.(http.Hijacker); ok {
				if conn, _, err := hj.Hijack(); err == nil {
					_ = conn.Close()
				}
			}
		})

		fwdA, err := forward.New(forward.Config{Sessions: hubA.Sessions()})
		if err != nil {
			t.Fatalf("forward.New(A): %v", err)
		}

		var hopperA *routing.Hopper
		hopMuxA := http.NewServeMux()
		hopMuxA.HandleFunc(routing.InternalHopPath, func(w http.ResponseWriter, r *http.Request) {
			hopperA.ServeHTTP(w, r)
		})
		hopSrvA := httptest.NewServer(hopMuxA)
		defer hopSrvA.Close()

		regA, err := routing.NewRegistry(routing.RegistryConfig{
			Store:       sharedStore,
			ReplicaID:   "replica-502-a",
			ReplicaAddr: hopSrvA.URL,
			Clock:       clk,
		})
		if err != nil {
			t.Fatalf("NewRegistry(A): %v", err)
		}
		regA.AttachHub(hubA)

		hopperA, err = routing.NewHopper(routing.HopConfig{
			Registry:       regA,
			SharedSecret:   hopSecret,
			LocalForwarder: fwdA.LocalForwarder(),
			Clock:          clk,
		})
		if err != nil {
			t.Fatalf("NewHopper(A): %v", err)
		}

		regB, err := routing.NewRegistry(routing.RegistryConfig{
			Store:       sharedStore,
			ReplicaID:   "replica-502-b",
			ReplicaAddr: "http://127.0.0.1:19997",
			Clock:       clk,
		})
		if err != nil {
			t.Fatalf("NewRegistry(B): %v", err)
		}
		hopperB, err := routing.NewHopper(routing.HopConfig{
			Registry:     regB,
			SharedSecret: hopSecret,
			Clock:        clk,
		})
		if err != nil {
			t.Fatalf("NewHopper(B): %v", err)
		}

		fwdB, err := forward.New(forward.Config{RemoteForwarder: hopperB})
		if err != nil {
			t.Fatalf("forward.New(B): %v", err)
		}

		connectBotToHub(t, hubASrv.URL, lookup, "acc_acme", "dev_hop_eof", []string{"bot_atlas"}, dropBot)
		waitForSession(t, hubA.Sessions(), "acc_acme", "dev_hop_eof")
		deadline := time.Now().Add(3 * time.Second)
		for time.Now().Before(deadline) {
			if _, err := regB.LookupForAccount(context.Background(), "acc_acme", "dev_hop_eof"); err == nil {
				break
			}
			time.Sleep(5 * time.Millisecond)
		}

		var queueCalls atomic.Int32
		ctxAcme := ports.WithAccount(context.Background(), "acc_acme")
		ctxAcme = forward.WithIdentity(ctxAcme, forward.Identity{
			Actor:     "user:01JOWNER",
			Scopes:    []string{"bot:write"},
			AccountID: "acc_acme",
		})
		req := httptest.NewRequest(http.MethodPost, "/api/v1/bots/bot_atlas/messages", strings.NewReader(`{"text":"hop-drop"}`)).WithContext(ctxAcme)
		rec := httptest.NewRecorder()
		fwdB.ForwardHTTP(rec, req, "dev_hop_eof", forward.RouteOptions{
			OpClass:   forward.OpClassMessage,
			Queueable: true,
			QueueHook: func(w http.ResponseWriter, _ *http.Request, _ forward.OfflineContext) error {
				queueCalls.Add(1)
				w.WriteHeader(http.StatusAccepted)
				return nil
			},
		})

		if rec.Code != http.StatusBadGateway {
			t.Fatalf("hopped post-send EOF status = %d, want 502 (body=%s)", rec.Code, rec.Body.String())
		}
		var hopProb httpx.Problem
		if err := json.Unmarshal(rec.Body.Bytes(), &hopProb); err != nil {
			t.Fatalf("unmarshal hopped 502 Problem JSON: %v", err)
		}
		if hopProb.Code != httpx.CodeUpstreamUnavailable || hopProb.Status != http.StatusBadGateway {
			t.Fatalf("unexpected hopped 502 Problem JSON: %+v", hopProb)
		}
		if queueCalls.Load() != 0 {
			t.Fatalf("QueueHook called %d times on hopped 502 (want 0)", queueCalls.Load())
		}
	})

	// Round 2 Finding 2 regression: responseTracker implements http.Hijacker
	// (preventing post-hijack Problem JSON writes) and delegates Flush through
	// http.ResponseController across Unwrap-only middlewares while marking
	// the response committed.
	t.Run("response_tracker_hijack_and_unwrap_flush", func(t *testing.T) {
		// 1. Hijack via http.ResponseController (and direct http.Hijacker) behind
		// an Unwrap-only middleware marks response committed so post-hijack errors
		// never call WriteHeader/Write or QueueHook.
		for _, mode := range []string{"response_controller", "direct_interface"} {
			t.Run("hijack_"+mode, func(t *testing.T) {
				hw, peerConn := newHijackTrackingResponseWriter()
				defer peerConn.Close()
				wrapped := &unwrapOnlyResponseWriter{ResponseWriter: hw}

				var queueCalls atomic.Int32
				hijackRemote := forwardFunc(func(w http.ResponseWriter, _ *http.Request, _ string) error {
					var (
						conn net.Conn
						err  error
					)
					if mode == "response_controller" {
						conn, _, err = http.NewResponseController(w).Hijack()
					} else {
						hj, ok := w.(http.Hijacker)
						if !ok {
							t.Errorf("responseTracker does not implement http.Hijacker")
							return errors.New("missing hijacker")
						}
						conn, _, err = hj.Hijack()
					}
					if err != nil {
						return err
					}
					_ = conn.Close()
					return ports.ErrBotOffline
				})

				fwd, err := forward.New(forward.Config{RemoteForwarder: hijackRemote})
				if err != nil {
					t.Fatalf("forward.New: %v", err)
				}
				req := httptest.NewRequest(http.MethodGet, "/api/v1/terminal", nil)
				fwd.ForwardHTTP(wrapped, req, "dev_hijack", forward.RouteOptions{
					Queueable: true,
					QueueHook: func(w http.ResponseWriter, _ *http.Request, _ forward.OfflineContext) error {
						queueCalls.Add(1)
						w.WriteHeader(http.StatusAccepted)
						return nil
					},
				})

				if !hw.hijacked {
					t.Fatalf("expected underlying ResponseWriter to be hijacked")
				}
				if hw.writeHeaderCnt != 0 || hw.writeCnt != 0 {
					t.Fatalf("post-hijack error wrote to hijacked writer: WriteHeader=%d Write=%d", hw.writeHeaderCnt, hw.writeCnt)
				}
				if queueCalls.Load() != 0 {
					t.Fatalf("QueueHook called %d times after hijack (want 0)", queueCalls.Load())
				}
			})
		}

		// 2. Flush across an Unwrap-only middleware delegates via ResponseController
		// and marks committed=true so a subsequent error does not write Problem JSON.
		t.Run("unwrap_only_flush_delegates_and_marks_committed", func(t *testing.T) {
			rec := httptest.NewRecorder()
			wrapped := &unwrapOnlyResponseWriter{ResponseWriter: rec}

			var queueCalls atomic.Int32
			flushRemote := forwardFunc(func(w http.ResponseWriter, _ *http.Request, _ string) error {
				// Both direct http.Flusher and ResponseController.Flush must work across unwrapOnlyResponseWriter.
				if err := http.NewResponseController(w).Flush(); err != nil {
					t.Errorf("ResponseController.Flush through unwrap-only middleware failed: %v", err)
				}
				return ports.ErrBotOffline
			})

			fwd, err := forward.New(forward.Config{RemoteForwarder: flushRemote})
			if err != nil {
				t.Fatalf("forward.New: %v", err)
			}
			req := httptest.NewRequest(http.MethodGet, "/api/v1/bots/bot_atlas/events", nil)
			fwd.ForwardHTTP(wrapped, req, "dev_flush", forward.RouteOptions{
				OpClass:   forward.OpClassStream,
				Queueable: true,
				QueueHook: func(w http.ResponseWriter, _ *http.Request, _ forward.OfflineContext) error {
					queueCalls.Add(1)
					w.WriteHeader(http.StatusAccepted)
					return nil
				},
			})

			if !rec.Flushed {
				t.Fatalf("expected Flush to traverse Unwrap-only middleware to underlying ResponseRecorder")
			}
			if rec.Body.Len() != 0 {
				t.Fatalf("expected no Problem JSON after Flush committed response, got %q", rec.Body.String())
			}
			if queueCalls.Load() != 0 {
				t.Fatalf("QueueHook called %d times after Flush committed response (want 0)", queueCalls.Load())
			}
		})

		// 3. End-to-end local SSE stream wrapped in an Unwrap-only middleware still
		// delivers chunk 1 immediately (unbuffered) before chunk 2 is written.
		t.Run("local_sse_through_unwrap_only_middleware_flushes_immediately", func(t *testing.T) {
			lookup := newMemDeviceLookup()
			hub, hubSrv := startTestHub(t, "replica-unwrap-sse", lookup)

			releaseChunk2 := make(chan struct{})
			botSSE := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Content-Type", "text/event-stream")
				w.WriteHeader(http.StatusOK)
				fl := w.(http.Flusher)
				_, _ = io.WriteString(w, "data: unwrapped-first\n\n")
				fl.Flush()
				select {
				case <-releaseChunk2:
				case <-r.Context().Done():
					return
				}
				_, _ = io.WriteString(w, "data: unwrapped-second\n\n")
				fl.Flush()
			})
			connectBotToHub(t, hubSrv.URL, lookup, "acc_acme", "dev_unwrap_sse", []string{"bot_atlas"}, botSSE)
			waitForSession(t, hub.Sessions(), "acc_acme", "dev_unwrap_sse")

			fwd, err := forward.New(forward.Config{Sessions: hub.Sessions()})
			if err != nil {
				t.Fatalf("forward.New: %v", err)
			}

			edgeSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				ctx := ports.WithAccount(r.Context(), "acc_acme")
				wrappedW := &unwrapOnlyResponseWriter{ResponseWriter: w}
				fwd.ForwardHTTP(wrappedW, r.WithContext(ctx), "dev_unwrap_sse", forward.RouteOptions{
					OpClass: forward.OpClassStream,
				})
			}))
			defer edgeSrv.Close()

			resp, err := http.Get(edgeSrv.URL + "/api/v1/bots/bot_atlas/events")
			if err != nil {
				t.Fatalf("GET events: %v", err)
			}
			defer resp.Body.Close()

			reader := bufio.NewReader(resp.Body)
			line, err := reader.ReadString('\n')
			if err != nil {
				t.Fatalf("read chunk 1 through unwrap-only middleware: %v", err)
			}
			if strings.TrimSpace(line) != "data: unwrapped-first" {
				t.Fatalf("chunk 1 = %q, want data: unwrapped-first", line)
			}
			close(releaseChunk2)
			rest, _ := io.ReadAll(reader)
			if !strings.Contains(string(rest), "data: unwrapped-second") {
				t.Fatalf("chunk 2 missing: %q", string(rest))
			}
		})
	})

	t.Run("ports_forwarder_conformance_suite", func(t *testing.T) {
		lookup := newMemDeviceLookup()
		hub, hubServer := startTestHub(t, "replica-conf", lookup)

		connectBotToHub(t, hubServer.URL, lookup, "acc_acme", "dev_online_conf", []string{"bot_atlas"}, http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusOK)
			_, _ = io.WriteString(w, `{"status":"ok"}`)
		}))
		waitForSession(t, hub.Sessions(), "acc_acme", "dev_online_conf")

		fwd, err := forward.New(forward.Config{
			Sessions: hub.Sessions(),
		})
		if err != nil {
			t.Fatalf("forward.New: %v", err)
		}

		conformance.RunForwarderSuite(t, func(t *testing.T) conformance.ForwarderFixture {
			return conformance.ForwarderFixture{
				Forwarder:       fwd,
				OnlineDeviceID:  "dev_online_conf",
				OfflineDeviceID: "dev_never_connected",
			}
		})
	})

	t.Run("wire_app_hub_and_api_roles", func(t *testing.T) {
		for _, role := range []app.Role{app.RoleHub, app.RoleAPI} {
			t.Run(string(role), func(t *testing.T) {
				cfg := app.Config{
					Role:       role,
					Env:        "local",
					ListenAddr: "127.0.0.1:0",
				}
				a, err := app.New(context.Background(), cfg, app.WithSecrets(fakes.NewMemorySecrets(map[string]string{
					"env:HUGO_TUNNEL_HOP_SECRET": "test-hop-secret",
				})))
				if err != nil {
					t.Fatalf("app.New(%s): %v", role, err)
				}
				t.Cleanup(func() { _ = a.Close(context.Background()) })

				if role == app.RoleHub {
					lookup := newMemDeviceLookup()
					h, _ := startTestHub(t, "replica-wire", lookup)
					a.Repos.Register(tunnelhub.RepoNameHub, h)
					a.Repos.Register(tunnelhub.RepoNameSessions, h.Sessions())
				}

				forward.WireApp(a)

				if a.Forwarder == nil {
					t.Fatalf("role=%s: expected a.Forwarder to be wired", role)
				}
				raw, ok := a.Repos.Lookup(forward.RepoNameForwarder)
				if !ok || raw == nil {
					t.Fatalf("role=%s: expected %s registered on a.Repos", role, forward.RepoNameForwarder)
				}
				if _, ok := raw.(*forward.Forwarder); !ok {
					t.Fatalf("role=%s: %s has unexpected type %T", role, forward.RepoNameForwarder, raw)
				}

				rec := httptest.NewRecorder()
				req := httptest.NewRequest(http.MethodGet, "/api/v1/bots", nil)
				if err := a.Forwarder.Forward(rec, req, "dev_missing"); !errors.Is(err, ports.ErrBotOffline) {
					t.Fatalf("role=%s: Forward offline err = %v, want ErrBotOffline", role, err)
				}
				if rec.Body.Len() != 0 {
					t.Fatalf("role=%s: expected empty body on ErrBotOffline, got %q", role, rec.Body.String())
				}
			})
		}
	})
}
