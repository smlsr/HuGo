package client_test

import (
	"bufio"
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/coder/websocket"
	"github.com/hashicorp/yamux"
	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/propagation"
	sdkmetric "go.opentelemetry.io/otel/sdk/metric"
	"go.opentelemetry.io/otel/sdk/metric/metricdata"
	"go.opentelemetry.io/otel/sdk/resource"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/sdk/trace/tracetest"
	semconv "go.opentelemetry.io/otel/semconv/v1.34.0"
	"go.opentelemetry.io/otel/trace"

	"github.com/hugo-ai/hugo/internal/auth/devices"
	localapi "github.com/hugo-ai/hugo/internal/bot/api"
	"github.com/hugo-ai/hugo/internal/bot/app"
	"github.com/hugo-ai/hugo/internal/buildinfo"
	storedevices "github.com/hugo-ai/hugo/internal/store/devices"
	"github.com/hugo-ai/hugo/internal/telemetry"
	tunnelclient "github.com/hugo-ai/hugo/internal/tunnel/client"
	"github.com/hugo-ai/hugo/pkg/ports/core/fakes"
)

// recordingClock wraps fakes.FakeClock so reconnect tests can record exact
// requested backoff durations while advancing virtual time immediately.
type recordingClock struct {
	*fakes.FakeClock
	mu     sync.Mutex
	delays []time.Duration
}

func newRecordingClock() *recordingClock {
	return &recordingClock{
		FakeClock: fakes.NewFakeClock(time.Date(2026, 12, 12, 12, 0, 0, 0, time.UTC)),
	}
}

func (c *recordingClock) After(d time.Duration) <-chan time.Time {
	c.mu.Lock()
	c.delays = append(c.delays, d)
	c.mu.Unlock()
	if d <= 2*time.Second {
		ch := make(chan time.Time, 1)
		ch <- c.FakeClock.Advance(d)
		return ch
	}
	return c.FakeClock.After(d)
}

func (c *recordingClock) Delays() []time.Duration {
	c.mu.Lock()
	defer c.mu.Unlock()
	out := make([]time.Duration, len(c.delays))
	copy(out, c.delays)
	return out
}

// hubSession holds one connected yamux.Client session on the test hub side.
type hubSession struct {
	Session    *yamux.Session
	WS         *websocket.Conn
	DeviceID   string
	ServerName string
}

// doHTTP opens a yamux stream from the hub to the bot and sends an HTTP/1.1 request.
func (h *hubSession) doHTTP(t *testing.T, req *http.Request) (*http.Response, []byte) {
	t.Helper()
	stream, err := h.Session.OpenStream()
	if err != nil {
		t.Fatalf("hub OpenStream: %v", err)
	}
	defer func() { _ = stream.Close() }()

	if req.Host == "" {
		req.Host = "hugod.tunnel"
	}
	if err := req.Write(stream); err != nil {
		t.Fatalf("hub write HTTP request: %v", err)
	}
	resp, err := http.ReadResponse(bufio.NewReader(stream), req)
	if err != nil {
		t.Fatalf("hub read HTTP response: %v", err)
	}
	defer func() { _ = resp.Body.Close() }()
	body, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatalf("hub read response body: %v", err)
	}
	return resp, body
}

type hubOptions struct {
	verifier      *devices.Verifier
	serverName    string
	rawBinaryMode bool
	onUpgrade     func(w http.ResponseWriter, r *http.Request) bool
	onHandshake   func(ctx context.Context, ws *websocket.Conn, resp *tunnelclient.HandshakeResponse) (bool, error)
	onSession     func(ctx context.Context, hs *hubSession)
}

func startTestHub(t *testing.T, opts hubOptions) (*httptest.Server, *atomic.Int32) {
	t.Helper()
	if opts.serverName == "" {
		opts.serverName = "hugo.localtest.me"
	}
	var attempts atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		attempts.Add(1)
		if opts.onUpgrade != nil && opts.onUpgrade(w, r) {
			return
		}
		ws, err := websocket.Accept(w, r, &websocket.AcceptOptions{
			Subprotocols: []string{tunnelclient.Subprotocol},
		})
		if err != nil {
			return
		}
		defer func() { _ = ws.CloseNow() }()

		if ws.Subprotocol() != tunnelclient.Subprotocol {
			_ = ws.Close(websocket.StatusProtocolError, "missing_subprotocol")
			return
		}

		ctx := r.Context()
		nonce, err := devices.GenerateNonce()
		if err != nil {
			_ = ws.Close(websocket.StatusInternalError, "rng_error")
			return
		}

		if opts.rawBinaryMode {
			if err := ws.Write(ctx, websocket.MessageBinary, nonce); err != nil {
				return
			}
		} else {
			chPayload, _ := json.Marshal(tunnelclient.HandshakeChallenge{
				Nonce:      base64.RawURLEncoding.EncodeToString(nonce),
				ServerName: opts.serverName,
			})
			if err := ws.Write(ctx, websocket.MessageText, chPayload); err != nil {
				return
			}
		}

		_, respBytes, err := ws.Read(ctx)
		if err != nil {
			return
		}
		var chResp tunnelclient.HandshakeResponse
		if err := json.Unmarshal(respBytes, &chResp); err != nil {
			_ = ws.Close(websocket.StatusPolicyViolation, "invalid_response")
			return
		}

		if opts.onHandshake != nil {
			cont, err := opts.onHandshake(ctx, ws, &chResp)
			if err != nil || !cont {
				return
			}
		}

		if opts.verifier != nil {
			sig, err := base64.StdEncoding.DecodeString(chResp.Signature)
			if err != nil {
				sig, err = base64.RawURLEncoding.DecodeString(chResp.Signature)
			}
			if err != nil {
				resBytes, _ := json.Marshal(tunnelclient.HandshakeResult{OK: false, Code: "invalid_signature"})
				_ = ws.Write(ctx, websocket.MessageText, resBytes)
				_ = ws.Close(websocket.StatusPolicyViolation, "invalid_signature")
				return
			}
			_, err = opts.verifier.Verify(ctx, nonce, chResp.DeviceID, opts.serverName, sig)
			if err != nil {
				code := devices.ChallengeReasonCode(err)
				if code == "" {
					code = "invalid_challenge"
				}
				resBytes, _ := json.Marshal(tunnelclient.HandshakeResult{
					OK:     false,
					Code:   code,
					Reason: err.Error(),
				})
				_ = ws.Write(ctx, websocket.MessageText, resBytes)
				if errors.Is(err, devices.ErrDeviceRevoked) {
					_ = ws.Close(tunnelclient.CloseCodeUnauthorized, devices.CodeDeviceRevoked)
				} else {
					_ = ws.Close(websocket.StatusPolicyViolation, code)
				}
				return
			}
		}

		okBytes, _ := json.Marshal(tunnelclient.HandshakeResult{OK: true})
		if err := ws.Write(ctx, websocket.MessageText, okBytes); err != nil {
			return
		}

		netConn := websocket.NetConn(ctx, ws, websocket.MessageBinary)
		ycfg := yamux.DefaultConfig()
		ycfg.EnableKeepAlive = false
		ycfg.LogOutput = io.Discard
		ymx, err := yamux.Client(netConn, ycfg)
		if err != nil {
			return
		}
		defer func() { _ = ymx.Close() }()

		if opts.onSession != nil {
			opts.onSession(ctx, &hubSession{
				Session:    ymx,
				WS:         ws,
				DeviceID:   chResp.DeviceID,
				ServerName: opts.serverName,
			})
		} else {
			<-ctx.Done()
		}
	}))
	t.Cleanup(srv.Close)
	return srv, &attempts
}

func httpToWSURL(httpURL string) string {
	return "ws" + strings.TrimPrefix(httpURL, "http")
}

func newTestDevice(t *testing.T, id, accountID string, revoked bool) (storedevices.Device, ed25519.PrivateKey) {
	t.Helper()
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatalf("generate ed25519 key: %v", err)
	}
	dev := storedevices.Device{
		ID:        id,
		AccountID: accountID,
		Name:      "test-device",
		Kind:      "desktop",
		PublicKey: pub,
		CreatedAt: time.Now().UTC(),
	}
	if revoked {
		now := time.Now().UTC()
		dev.RevokedAt = &now
	}
	return dev, priv
}

func newTestHugodApp(t *testing.T, extraRegistrar func(*app.App) error) *app.App {
	t.Helper()
	regs := []func(*app.App) error{localapi.Wire}
	if extraRegistrar != nil {
		regs = append(regs, extraRegistrar)
	}
	a, err := app.New(context.Background(), app.Config{
		DataDir:          t.TempDir(),
		ListenAddr:       "127.0.0.1:0",
		DisableTelemetry: true,
		Registrars:       regs,
	})
	if err != nil {
		t.Fatalf("app.New: %v", err)
	}
	t.Cleanup(func() { _ = a.Close(context.Background()) })
	return a
}

// AC-1: Given a hub, when the client connects and the hub opens a stream with
// GET /healthz, then hugod's health body is returned. Also verifies tunnel
// identity forwarding, cross-tenant account refusal, W3C TraceContext
// propagation, body size cap, and clean goroutine shutdown.
func TestAC1_ConnectAndServeHealthzOverYamux(t *testing.T) {
	prevProp := otel.GetTextMapPropagator()
	otel.SetTextMapPropagator(propagation.NewCompositeTextMapPropagator(
		propagation.TraceContext{},
		propagation.Baggage{},
	))
	t.Cleanup(func() { otel.SetTextMapPropagator(prevProp) })

	dev, priv := newTestDevice(t, "dev_ac1", "acc_acme", false)
	verifier := devices.NewVerifier(devices.NewMemoryDeviceLookup(dev), nil)

	var seenTransport app.TransportKind
	var seenIdentity localapi.Identity
	var seenIdentityOK bool
	var seenTraceID string

	inspApp := newTestHugodApp(t, nil)
	inspApp.Router().With(localapi.IdentityMiddleware("acc_acme", nil)).Get("/api/v1/_test/inspect", func(w http.ResponseWriter, req *http.Request) {
		seenTransport = app.TransportFromContext(req.Context())
		seenIdentity, seenIdentityOK = localapi.IdentityFromContext(req.Context())
		sc := trace.SpanContextFromContext(req.Context())
		if sc.IsValid() {
			seenTraceID = sc.TraceID().String()
		}
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte("inspected"))
	})
	inspApp.Router().Post("/api/v1/_test/upload", func(w http.ResponseWriter, req *http.Request) {
		_, readErr := io.ReadAll(req.Body)
		if readErr != nil {
			var maxErr *http.MaxBytesError
			if errors.As(readErr, &maxErr) {
				http.Error(w, "too large", http.StatusRequestEntityTooLarge)
				return
			}
			http.Error(w, readErr.Error(), http.StatusBadRequest)
			return
		}
		w.WriteHeader(http.StatusOK)
	})

	doneCh := make(chan error, 1)
	hub, attempts := startTestHub(t, hubOptions{
		verifier:   verifier,
		serverName: "hugo.localtest.me",
		onSession: func(_ context.Context, hs *hubSession) {
			// 1. AC-1 core: GET /healthz over yamux stream.
			req, _ := http.NewRequest(http.MethodGet, "http://hugod.tunnel/healthz", nil)
			resp, body := hs.doHTTP(t, req)
			if resp.StatusCode != http.StatusOK {
				doneCh <- fmt.Errorf("GET /healthz status=%d body=%s", resp.StatusCode, string(body))
				return
			}
			if resp.Header.Get("X-Hugo-Version") == "" {
				doneCh <- errors.New("missing X-Hugo-Version header")
				return
			}
			if resp.Header.Get("X-Hugo-Commit") == "" {
				doneCh <- errors.New("missing X-Hugo-Commit header")
				return
			}
			var health map[string]any
			if err := json.Unmarshal(body, &health); err != nil {
				doneCh <- fmt.Errorf("unmarshal health body: %w", err)
				return
			}
			if health["status"] != "ok" || health["service"] != "hugod" {
				doneCh <- fmt.Errorf("unexpected health payload: %v", health)
				return
			}

			// 2. Tunnel identity + W3C TraceContext propagation.
			tp := sdktrace.NewTracerProvider()
			defer func() { _ = tp.Shutdown(context.Background()) }()
			spanCtx, span := tp.Tracer("test-hub").Start(context.Background(), "hub.forward")
			expectedTraceID := span.SpanContext().TraceID().String()
			inspectReq, _ := http.NewRequest(http.MethodGet, "http://hugod.tunnel/api/v1/_test/inspect", nil)
			inspectReq.Header.Set("X-Hugo-Actor", "usr_owner")
			inspectReq.Header.Set("X-Hugo-Scopes", "bot:read,bot:write")
			inspectReq.Header.Set("X-Hugo-Account", "acc_acme")
			otel.GetTextMapPropagator().Inject(spanCtx, propagation.HeaderCarrier(inspectReq.Header))
			span.End()

			iResp, _ := hs.doHTTP(t, inspectReq)
			if iResp.StatusCode != http.StatusOK {
				doneCh <- fmt.Errorf("inspect status=%d", iResp.StatusCode)
				return
			}
			if seenTransport != app.TransportTunnel {
				doneCh <- fmt.Errorf("transport=%q want %q", seenTransport, app.TransportTunnel)
				return
			}
			if !seenIdentityOK || seenIdentity.Actor != "usr_owner" || seenIdentity.AccountID != "acc_acme" || len(seenIdentity.Scopes) != 2 {
				doneCh <- fmt.Errorf("identity=(%+v, ok=%v) unexpected", seenIdentity, seenIdentityOK)
				return
			}
			if seenTraceID != expectedTraceID {
				doneCh <- fmt.Errorf("trace_id=%q want %q", seenTraceID, expectedTraceID)
				return
			}

			// 3. Cross-tenant account header mismatch -> 403.
			badTenantReq, _ := http.NewRequest(http.MethodGet, "http://hugod.tunnel/api/v1/_test/inspect", nil)
			badTenantReq.Header.Set("X-Hugo-Actor", "usr_other")
			badTenantReq.Header.Set("X-Hugo-Account", "acc_other")
			btResp, _ := hs.doHTTP(t, badTenantReq)
			if btResp.StatusCode != http.StatusForbidden {
				doneCh <- fmt.Errorf("cross-tenant status=%d want 403", btResp.StatusCode)
				return
			}

			// 4. Request body exceeding MaxBodyBytes -> 413.
			bigReq, _ := http.NewRequest(http.MethodPost, "http://hugod.tunnel/api/v1/_test/upload", bytes.NewReader(make([]byte, 2048)))
			bigResp, _ := hs.doHTTP(t, bigReq)
			if bigResp.StatusCode != http.StatusRequestEntityTooLarge {
				doneCh <- fmt.Errorf("oversize body status=%d want 413", bigResp.StatusCode)
				return
			}

			doneCh <- nil
		},
	})

	baseGoroutines := runtime.NumGoroutine()
	cli, err := tunnelclient.New(tunnelclient.Config{
		URL:                httpToWSURL(hub.URL),
		DeviceID:           dev.ID,
		AccountID:          dev.AccountID,
		PrivateKey:         priv,
		ServerName:         "hugo.localtest.me",
		LocalHandler:       inspApp.Router(),
		MaxBodyBytes:       1024,
		KeepAliveInterval:  5 * time.Second,
		LeaseRenewInterval: 5 * time.Second,
	})
	if err != nil {
		t.Fatalf("client.New: %v", err)
	}

	ctx, cancel := context.WithCancel(context.Background())
	runErrCh := make(chan error, 1)
	go func() {
		runErrCh <- cli.Run(ctx)
	}()

	select {
	case err := <-doneCh:
		if err != nil {
			cancel()
			t.Fatalf("hub session check failed: %v", err)
		}
	case <-time.After(10 * time.Second):
		cancel()
		t.Fatal("timed out waiting for hub session checks")
	}

	cancel()
	select {
	case err := <-runErrCh:
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("Run error = %v, want context.Canceled", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("timed out waiting for client.Run shutdown")
	}

	if attempts.Load() != 1 {
		t.Fatalf("dial attempts = %d, want 1", attempts.Load())
	}

	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if runtime.NumGoroutine() <= baseGoroutines+4 {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	if after := runtime.NumGoroutine(); after > baseGoroutines+6 {
		t.Fatalf("possible goroutine leak: before=%d after=%d", baseGoroutines, after)
	}
}

// AC-2: Given the device is revoked, when the handshake is refused with
// device_revoked, then the client stops reconnecting and surfaces the reason.
func TestAC2_DeviceRevokedStopsReconnectAndSurfacesReason(t *testing.T) {
	t.Run("json_handshake_refusal_via_real_verifier", func(t *testing.T) {
		dev, priv := newTestDevice(t, "dev_revoked_json", "acc_acme", true)
		verifier := devices.NewVerifier(devices.NewMemoryDeviceLookup(dev), nil)
		hub, attempts := startTestHub(t, hubOptions{
			verifier:   verifier,
			serverName: "hugo.localtest.me",
		})

		var surfaced atomic.Pointer[tunnelclient.RevokedError]
		cli, err := tunnelclient.New(tunnelclient.Config{
			URL:          httpToWSURL(hub.URL),
			DeviceID:     dev.ID,
			AccountID:    dev.AccountID,
			PrivateKey:   priv,
			ServerName:   "hugo.localtest.me",
			LocalHandler: http.NewServeMux(),
			BackoffMin:   10 * time.Millisecond,
			OnRevoked: func(_ context.Context, r *tunnelclient.RevokedError) {
				surfaced.Store(r)
			},
		})
		if err != nil {
			t.Fatalf("client.New: %v", err)
		}

		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()

		err = cli.Run(ctx)
		if !errors.Is(err, tunnelclient.ErrDeviceRevoked) {
			t.Fatalf("Run() error = %v, want errors.Is(_, ErrDeviceRevoked)", err)
		}
		var revErr *tunnelclient.RevokedError
		if !errors.As(err, &revErr) {
			t.Fatalf("Run() error type = %T, want *RevokedError", err)
		}
		if revErr.Code != devices.CodeDeviceRevoked {
			t.Fatalf("revErr.Code = %q, want %q", revErr.Code, devices.CodeDeviceRevoked)
		}
		if revErr.DeviceID != dev.ID {
			t.Fatalf("revErr.DeviceID = %q, want %q", revErr.DeviceID, dev.ID)
		}
		if surfaced.Load() == nil || surfaced.Load().Code != devices.CodeDeviceRevoked {
			t.Fatalf("OnRevoked callback not invoked with device_revoked: %v", surfaced.Load())
		}
		if got := attempts.Load(); got != 1 {
			t.Fatalf("dial attempts = %d, want 1 (must stop reconnecting on device_revoked)", got)
		}
	})

	t.Run("ws_close_4401_device_revoked", func(t *testing.T) {
		dev, priv := newTestDevice(t, "dev_revoked_ws", "acc_acme", false)
		hub, attempts := startTestHub(t, hubOptions{
			onHandshake: func(_ context.Context, ws *websocket.Conn, _ *tunnelclient.HandshakeResponse) (bool, error) {
				_ = ws.Close(tunnelclient.CloseCodeUnauthorized, devices.CodeDeviceRevoked)
				return false, nil
			},
		})

		cli, err := tunnelclient.New(tunnelclient.Config{
			URL:          httpToWSURL(hub.URL),
			DeviceID:     dev.ID,
			AccountID:    dev.AccountID,
			PrivateKey:   priv,
			LocalHandler: http.NewServeMux(),
			BackoffMin:   10 * time.Millisecond,
		})
		if err != nil {
			t.Fatalf("client.New: %v", err)
		}

		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()

		err = cli.Run(ctx)
		if !errors.Is(err, tunnelclient.ErrDeviceRevoked) {
			t.Fatalf("Run() error = %v, want ErrDeviceRevoked", err)
		}
		if got := attempts.Load(); got != 1 {
			t.Fatalf("dial attempts = %d, want 1", got)
		}
	})

	t.Run("http_upgrade_401_problem_device_revoked", func(t *testing.T) {
		dev, priv := newTestDevice(t, "dev_revoked_http", "acc_acme", false)
		hub, attempts := startTestHub(t, hubOptions{
			onUpgrade: func(w http.ResponseWriter, _ *http.Request) bool {
				w.Header().Set("Content-Type", "application/problem+json")
				w.WriteHeader(http.StatusUnauthorized)
				_, _ = w.Write([]byte(`{"title":"Unauthorized","status":401,"code":"device_revoked","detail":"device has been revoked"}`))
				return true
			},
		})

		cli, err := tunnelclient.New(tunnelclient.Config{
			URL:          httpToWSURL(hub.URL),
			DeviceID:     dev.ID,
			AccountID:    dev.AccountID,
			PrivateKey:   priv,
			LocalHandler: http.NewServeMux(),
			BackoffMin:   10 * time.Millisecond,
		})
		if err != nil {
			t.Fatalf("client.New: %v", err)
		}

		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()

		err = cli.Run(ctx)
		if !errors.Is(err, tunnelclient.ErrDeviceRevoked) {
			t.Fatalf("Run() error = %v, want ErrDeviceRevoked", err)
		}
		var revErr *tunnelclient.RevokedError
		if !errors.As(err, &revErr) || !strings.Contains(revErr.Reason, "revoked") {
			t.Fatalf("expected surfaced reason in RevokedError, got %+v", revErr)
		}
		if got := attempts.Load(); got != 1 {
			t.Fatalf("dial attempts = %d, want 1", got)
		}
	})

	t.Run("mid_session_ws_close_4401_device_revoked", func(t *testing.T) {
		dev, priv := newTestDevice(t, "dev_revoked_midsession", "acc_acme", false)
		hub, attempts := startTestHub(t, hubOptions{
			onSession: func(_ context.Context, hs *hubSession) {
				_ = hs.WS.Close(tunnelclient.CloseCodeUnauthorized, devices.CodeDeviceRevoked)
			},
		})

		cli, err := tunnelclient.New(tunnelclient.Config{
			URL:          httpToWSURL(hub.URL),
			DeviceID:     dev.ID,
			AccountID:    dev.AccountID,
			PrivateKey:   priv,
			LocalHandler: http.NewServeMux(),
			BackoffMin:   10 * time.Millisecond,
		})
		if err != nil {
			t.Fatalf("client.New: %v", err)
		}

		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()

		err = cli.Run(ctx)
		if !errors.Is(err, tunnelclient.ErrDeviceRevoked) {
			t.Fatalf("Run() error = %v, want ErrDeviceRevoked", err)
		}
		if got := attempts.Load(); got != 1 {
			t.Fatalf("dial attempts = %d, want 1", got)
		}
	})

	t.Run("ws_close_4403_empty_reason", func(t *testing.T) {
		dev, priv := newTestDevice(t, "dev_revoked_4403_empty", "acc_acme", false)
		hub, attempts := startTestHub(t, hubOptions{
			onHandshake: func(_ context.Context, ws *websocket.Conn, _ *tunnelclient.HandshakeResponse) (bool, error) {
				_ = ws.Close(tunnelclient.CloseCodeForbidden, "")
				return false, nil
			},
		})

		cli, err := tunnelclient.New(tunnelclient.Config{
			URL:          httpToWSURL(hub.URL),
			DeviceID:     dev.ID,
			AccountID:    dev.AccountID,
			PrivateKey:   priv,
			LocalHandler: http.NewServeMux(),
			BackoffMin:   10 * time.Millisecond,
		})
		if err != nil {
			t.Fatalf("client.New: %v", err)
		}

		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()

		err = cli.Run(ctx)
		if !errors.Is(err, tunnelclient.ErrDeviceRevoked) {
			t.Fatalf("Run() error = %v, want ErrDeviceRevoked", err)
		}
		var revErr *tunnelclient.RevokedError
		if !errors.As(err, &revErr) || revErr.CloseCode != tunnelclient.CloseCodeForbidden || revErr.Reason != devices.CodeDeviceRevoked {
			t.Fatalf("unexpected RevokedError for 4403 empty reason: %+v", revErr)
		}
		if got := attempts.Load(); got != 1 {
			t.Fatalf("dial attempts = %d, want 1", got)
		}
	})

	t.Run("ws_close_4403_abbreviated_reason", func(t *testing.T) {
		dev, priv := newTestDevice(t, "dev_revoked_4403_abbrev", "acc_acme", false)
		hub, attempts := startTestHub(t, hubOptions{
			onHandshake: func(_ context.Context, ws *websocket.Conn, _ *tunnelclient.HandshakeResponse) (bool, error) {
				_ = ws.Close(tunnelclient.CloseCodeForbidden, "revoked")
				return false, nil
			},
		})

		cli, err := tunnelclient.New(tunnelclient.Config{
			URL:          httpToWSURL(hub.URL),
			DeviceID:     dev.ID,
			AccountID:    dev.AccountID,
			PrivateKey:   priv,
			LocalHandler: http.NewServeMux(),
			BackoffMin:   10 * time.Millisecond,
		})
		if err != nil {
			t.Fatalf("client.New: %v", err)
		}

		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()

		err = cli.Run(ctx)
		if !errors.Is(err, tunnelclient.ErrDeviceRevoked) {
			t.Fatalf("Run() error = %v, want ErrDeviceRevoked", err)
		}
		var revErr *tunnelclient.RevokedError
		if !errors.As(err, &revErr) || revErr.CloseCode != tunnelclient.CloseCodeForbidden || revErr.Reason != "revoked" {
			t.Fatalf("unexpected RevokedError for 4403 abbreviated reason: %+v", revErr)
		}
		if got := attempts.Load(); got != 1 {
			t.Fatalf("dial attempts = %d, want 1", got)
		}
	})

	t.Run("mid_session_ws_close_4403_empty_reason", func(t *testing.T) {
		dev, priv := newTestDevice(t, "dev_revoked_midsession_4403", "acc_acme", false)
		hub, attempts := startTestHub(t, hubOptions{
			onSession: func(_ context.Context, hs *hubSession) {
				_ = hs.WS.Close(tunnelclient.CloseCodeForbidden, "")
			},
		})

		cli, err := tunnelclient.New(tunnelclient.Config{
			URL:          httpToWSURL(hub.URL),
			DeviceID:     dev.ID,
			AccountID:    dev.AccountID,
			PrivateKey:   priv,
			LocalHandler: http.NewServeMux(),
			BackoffMin:   10 * time.Millisecond,
		})
		if err != nil {
			t.Fatalf("client.New: %v", err)
		}

		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()

		err = cli.Run(ctx)
		if !errors.Is(err, tunnelclient.ErrDeviceRevoked) {
			t.Fatalf("Run() error = %v, want ErrDeviceRevoked", err)
		}
		var revErr *tunnelclient.RevokedError
		if !errors.As(err, &revErr) || revErr.CloseCode != tunnelclient.CloseCodeForbidden {
			t.Fatalf("unexpected mid-session RevokedError for 4403: %+v", revErr)
		}
		if got := attempts.Load(); got != 1 {
			t.Fatalf("dial attempts = %d, want 1", got)
		}
	})
}

// AC-3: Given make verify-otel after one pass of the flow, when the collector
// file exporter is read, then hugo.tunnel.reconnects is present with
// service.version equal to make version and strictly zero entity IDs in metric
// attributes.
func TestAC3_TelemetryTunnelReconnectsAndOtelAssert(t *testing.T) {
	expectedVersion := readExpectedVersion(t)

	res, err := resource.New(
		context.Background(),
		resource.WithAttributes(
			semconv.ServiceName("hugod"),
			semconv.ServiceVersion(expectedVersion),
			attribute.String("deployment.environment", "test"),
		),
	)
	if err != nil {
		t.Fatalf("resource.New: %v", err)
	}
	reader := sdkmetric.NewManualReader()
	mp := sdkmetric.NewMeterProvider(
		sdkmetric.WithResource(res),
		sdkmetric.WithReader(reader),
	)
	defer func() { _ = mp.Shutdown(context.Background()) }()

	spanExporter := tracetest.NewInMemoryExporter()
	tp := sdktrace.NewTracerProvider(
		sdktrace.WithResource(res),
		sdktrace.WithSyncer(spanExporter),
	)
	defer func() { _ = tp.Shutdown(context.Background()) }()

	dev, priv := newTestDevice(t, "dev_ac3", "acc_acme", false)
	verifier := devices.NewVerifier(devices.NewMemoryDeviceLookup(dev), nil)
	hugodApp := newTestHugodApp(t, nil)

	secondHealthy := make(chan struct{}, 1)
	var sessionNum atomic.Int32
	hub, attempts := startTestHub(t, hubOptions{
		verifier:   verifier,
		serverName: "hugo.localtest.me",
		onSession: func(_ context.Context, hs *hubSession) {
			n := sessionNum.Add(1)
			if n == 1 {
				_ = hs.Session.Close()
				_ = hs.WS.Close(websocket.StatusGoingAway, "hub_restart")
				return
			}
			req, _ := http.NewRequest(http.MethodGet, "http://hugod.tunnel/healthz", nil)
			resp, _ := hs.doHTTP(t, req)
			if resp.StatusCode == http.StatusOK {
				select {
				case secondHealthy <- struct{}{}:
				default:
				}
			}
		},
	})

	recClk := newRecordingClock()
	cli, err := tunnelclient.New(tunnelclient.Config{
		URL:                httpToWSURL(hub.URL),
		DeviceID:           dev.ID,
		AccountID:          dev.AccountID,
		PrivateKey:         priv,
		ServerName:         "hugo.localtest.me",
		LocalHandler:       hugodApp.Router(),
		Clock:              recClk,
		BackoffMin:         time.Second,
		BackoffMax:         60 * time.Second,
		KeepAliveInterval:  20 * time.Second,
		PingTimeout:        10 * time.Second,
		LeaseRenewInterval: 15 * time.Second,
		Meter:              mp.Meter("github.com/hugo-ai/hugo/internal/tunnel/client"),
		Tracer:             tp.Tracer("github.com/hugo-ai/hugo/internal/tunnel/client"),
	})
	if err != nil {
		t.Fatalf("client.New: %v", err)
	}

	ctx, cancel := context.WithCancel(context.Background())
	runDone := make(chan error, 1)
	go func() {
		runDone <- cli.Run(ctx)
	}()

	select {
	case <-secondHealthy:
	case <-time.After(10 * time.Second):
		cancel()
		t.Fatal("timed out waiting for second session /healthz after reconnect")
	}

	cancel()
	<-runDone

	if attempts.Load() < 2 {
		t.Fatalf("attempts = %d, want >= 2", attempts.Load())
	}

	delays := recClk.Delays()
	var sawBackoff bool
	for _, d := range delays {
		if d >= time.Second && d <= 60*time.Second {
			sawBackoff = true
			break
		}
	}
	if !sawBackoff {
		t.Fatalf("expected reconnect backoff sleep in [1s, 60s], recorded delays=%v", delays)
	}

	var rm metricdata.ResourceMetrics
	if err := reader.Collect(context.Background(), &rm); err != nil {
		t.Fatalf("ManualReader.Collect: %v", err)
	}

	var gotVersion string
	for _, kv := range rm.Resource.Attributes() {
		if kv.Key == semconv.ServiceVersionKey {
			gotVersion = kv.Value.AsString()
		}
	}
	if gotVersion != expectedVersion {
		t.Fatalf("resource service.version = %q, want %q", gotVersion, expectedVersion)
	}

	var foundMetric bool
	var totalCount int64
	var exportedDataPoints []map[string]any
	for _, sm := range rm.ScopeMetrics {
		for _, m := range sm.Metrics {
			if m.Name != telemetry.MetricTunnelReconnects {
				continue
			}
			foundMetric = true
			if m.Unit != "1" {
				t.Fatalf("metric unit = %q, want \"1\"", m.Unit)
			}
			sum, ok := m.Data.(metricdata.Sum[int64])
			if !ok {
				t.Fatalf("metric data type = %T, want Sum[int64]", m.Data)
			}
			for _, dp := range sum.DataPoints {
				totalCount += dp.Value
				var attrs []map[string]any
				for _, kv := range dp.Attributes.ToSlice() {
					if string(kv.Key) != "reason" {
						t.Fatalf("unexpected attribute %q on %s (only \"reason\" is allowed)", kv.Key, telemetry.MetricTunnelReconnects)
					}
					if kv.Value.AsString() == "" {
						t.Fatalf("empty reason attribute on %s", telemetry.MetricTunnelReconnects)
					}
					attrs = append(attrs, map[string]any{
						"key":   string(kv.Key),
						"value": map[string]any{"stringValue": kv.Value.AsString()},
					})
				}
				if len(attrs) != 1 {
					t.Fatalf("expected exactly 1 attribute (reason), got %d", len(attrs))
				}
				exportedDataPoints = append(exportedDataPoints, map[string]any{
					"asInt":      fmt.Sprintf("%d", dp.Value),
					"attributes": attrs,
				})
			}
		}
	}
	if !foundMetric {
		t.Fatalf("metric %q not found in collected ResourceMetrics", telemetry.MetricTunnelReconnects)
	}
	if totalCount < 1 {
		t.Fatalf("hugo.tunnel.reconnects total = %d, want >= 1", totalCount)
	}

	// Validate the exported metric shape against scripts/stack/otel_assert.py
	// (same validator used by `make verify-otel`).
	repoRoot := findRepoRoot(t)
	otelDir := t.TempDir()
	otlpMetrics := map[string]any{
		"resourceMetrics": []any{
			map[string]any{
				"resource": map[string]any{
					"attributes": []any{
						map[string]any{"key": "service.name", "value": map[string]any{"stringValue": "hugod"}},
						map[string]any{"key": "service.version", "value": map[string]any{"stringValue": expectedVersion}},
						map[string]any{"key": "deployment.environment", "value": map[string]any{"stringValue": "test"}},
					},
				},
				"scopeMetrics": []any{
					map[string]any{
						"metrics": []any{
							map[string]any{
								"name": telemetry.MetricTunnelReconnects,
								"unit": "1",
								"sum": map[string]any{
									"isMonotonic": true,
									"dataPoints":  exportedDataPoints,
								},
							},
						},
					},
				},
			},
		},
	}
	// Verify real emitted OTel spans match docs/spec/OBSERVABILITY.md:
	// tunnel.client.dial, tunnel.client.session, and tunnel.client.request.
	if err := tp.ForceFlush(context.Background()); err != nil {
		t.Fatalf("TracerProvider.ForceFlush: %v", err)
	}
	recordedSpans := spanExporter.GetSpans()
	seenSpanNames := make(map[string]int, len(recordedSpans))
	exportedSpans := make([]any, 0, len(recordedSpans))
	for _, sp := range recordedSpans {
		seenSpanNames[sp.Name]++
		exportedSpans = append(exportedSpans, map[string]any{
			"name":    sp.Name,
			"traceId": sp.SpanContext.TraceID().String(),
			"spanId":  sp.SpanContext.SpanID().String(),
		})
	}
	for _, wantSpan := range []string{"tunnel.client.dial", "tunnel.client.session", "tunnel.client.request"} {
		if seenSpanNames[wantSpan] == 0 {
			t.Fatalf("missing required OTel span %q; emitted spans = %v", wantSpan, seenSpanNames)
		}
	}

	otlpTraces := map[string]any{
		"resourceSpans": []any{
			map[string]any{
				"resource": map[string]any{
					"attributes": []any{
						map[string]any{"key": "service.name", "value": map[string]any{"stringValue": "hugod"}},
						map[string]any{"key": "service.version", "value": map[string]any{"stringValue": expectedVersion}},
					},
				},
				"scopeSpans": []any{
					map[string]any{
						"spans": exportedSpans,
					},
				},
			},
		},
	}
	otlpLogs := map[string]any{
		"resourceLogs": []any{
			map[string]any{
				"resource": map[string]any{
					"attributes": []any{
						map[string]any{"key": "service.name", "value": map[string]any{"stringValue": "hugod"}},
						map[string]any{"key": "service.version", "value": map[string]any{"stringValue": expectedVersion}},
					},
				},
				"scopeLogs": []any{
					map[string]any{
						"logRecords": []any{
							map[string]any{"body": map[string]any{"stringValue": "tun.tun_client"}},
						},
					},
				},
			},
		},
	}
	writeJSONL(t, filepath.Join(otelDir, "metrics.jsonl"), otlpMetrics)
	writeJSONL(t, filepath.Join(otelDir, "traces.jsonl"), otlpTraces)
	writeJSONL(t, filepath.Join(otelDir, "logs.jsonl"), otlpLogs)

	cmd := exec.Command(
		"python3",
		filepath.Join(repoRoot, "scripts", "stack", "otel_assert.py"),
		"--dir", otelDir,
		"--spec", filepath.Join(repoRoot, "docs", "spec", "OBSERVABILITY.md"),
		"--expected-version", expectedVersion,
		"--require", telemetry.MetricTunnelReconnects,
	)
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("otel_assert.py failed: %v\n%s", err, string(out))
	}
}

// AC-4: Exercises backoff bounds (1s..60s jittered), yamux 20s keepalive ping,
// 15s lease renewal hook, raw binary nonce handshake fallback, zero secret
// logging hygiene, and cmd/hugod Wire(a *app.App) integration.
func TestAC4_BackoffKeepAliveLeaseRenewalSecretHygieneAndWire(t *testing.T) {
	t.Run("jittered_backoff_1s_to_60s", func(t *testing.T) {
		for attempt := 0; attempt <= 12; attempt++ {
			lo := tunnelclient.BackoffDelay(attempt, time.Second, 60*time.Second, func() float64 { return 0.0 })
			hi := tunnelclient.BackoffDelay(attempt, time.Second, 60*time.Second, func() float64 { return 0.999999 })
			if lo < time.Second {
				t.Fatalf("attempt %d: min backoff %v < 1s", attempt, lo)
			}
			if hi > 60*time.Second {
				t.Fatalf("attempt %d: max backoff %v > 60s", attempt, hi)
			}
			if lo > hi {
				t.Fatalf("attempt %d: lo %v > hi %v", attempt, lo, hi)
			}
		}
		if capHi := tunnelclient.BackoffDelay(10, time.Second, 60*time.Second, func() float64 { return 0.999999 }); capHi != 60*time.Second {
			t.Fatalf("capped hi = %v, want 60s", capHi)
		}
		if capLo := tunnelclient.BackoffDelay(10, time.Second, 60*time.Second, func() float64 { return 0.0 }); capLo != 45*time.Second {
			t.Fatalf("capped lo = %v, want 45s", capLo)
		}
	})

	t.Run("keepalive_ping_and_lease_renewal", func(t *testing.T) {
		dev, priv := newTestDevice(t, "dev_keepalive", "acc_acme", false)
		verifier := devices.NewVerifier(devices.NewMemoryDeviceLookup(dev), nil)

		var renewCount atomic.Int32
		var pingCount atomic.Int32
		hub, _ := startTestHub(t, hubOptions{
			verifier:   verifier,
			serverName: "hugo.localtest.me",
			onSession: func(ctx context.Context, _ *hubSession) {
				<-ctx.Done()
			},
		})

		cli, err := tunnelclient.New(tunnelclient.Config{
			URL:                httpToWSURL(hub.URL),
			DeviceID:           dev.ID,
			AccountID:          dev.AccountID,
			PrivateKey:         priv,
			ServerName:         "hugo.localtest.me",
			LocalHandler:       http.NewServeMux(),
			KeepAliveInterval:  25 * time.Millisecond,
			PingTimeout:        500 * time.Millisecond,
			LeaseRenewInterval: 20 * time.Millisecond,
			OnPing: func(_ time.Duration) {
				pingCount.Add(1)
			},
			OnLeaseRenew: func(_ context.Context, _ tunnelclient.SessionInfo) error {
				renewCount.Add(1)
				return nil
			},
		})
		if err != nil {
			t.Fatalf("client.New: %v", err)
		}

		ctx, cancel := context.WithCancel(context.Background())
		done := make(chan error, 1)
		go func() { done <- cli.Run(ctx) }()

		deadline := time.Now().Add(3 * time.Second)
		for time.Now().Before(deadline) {
			if renewCount.Load() >= 3 && pingCount.Load() >= 2 {
				break
			}
			time.Sleep(15 * time.Millisecond)
		}
		cancel()
		<-done

		if got := renewCount.Load(); got < 3 {
			t.Fatalf("OnLeaseRenew count = %d, want >= 3", got)
		}
		if got := pingCount.Load(); got < 2 {
			t.Fatalf("OnPing count = %d, want >= 2", got)
		}
	})

	t.Run("lease_renewal_revoked_stops_client", func(t *testing.T) {
		dev, priv := newTestDevice(t, "dev_lease_rev", "acc_acme", false)
		hub, attempts := startTestHub(t, hubOptions{
			onSession: func(ctx context.Context, _ *hubSession) {
				<-ctx.Done()
			},
		})

		cli, err := tunnelclient.New(tunnelclient.Config{
			URL:                httpToWSURL(hub.URL),
			DeviceID:           dev.ID,
			AccountID:          dev.AccountID,
			PrivateKey:         priv,
			LocalHandler:       http.NewServeMux(),
			KeepAliveInterval:  5 * time.Second,
			LeaseRenewInterval: 15 * time.Millisecond,
			OnLeaseRenew: func(_ context.Context, _ tunnelclient.SessionInfo) error {
				return &tunnelclient.RevokedError{
					DeviceID: dev.ID,
					Code:     devices.CodeDeviceRevoked,
					Reason:   "lease_revoked",
				}
			},
		})
		if err != nil {
			t.Fatalf("client.New: %v", err)
		}

		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		err = cli.Run(ctx)
		if !errors.Is(err, tunnelclient.ErrDeviceRevoked) {
			t.Fatalf("Run() error = %v, want ErrDeviceRevoked", err)
		}
		if got := attempts.Load(); got != 1 {
			t.Fatalf("attempts = %d, want 1", got)
		}
	})

	t.Run("raw_binary_nonce_and_secret_hygiene", func(t *testing.T) {
		dev, priv := newTestDevice(t, "dev_raw_nonce", "acc_acme", false)
		verifier := devices.NewVerifier(devices.NewMemoryDeviceLookup(dev), nil)
		secretToken := "eyJhbGciOiJFZERTQSJ9.SUPER_SECRET_DEVICE_JWT_VALUE.sig"

		var logBuf bytes.Buffer
		logger := slog.New(slog.NewJSONHandler(&logBuf, &slog.HandlerOptions{Level: slog.LevelDebug}))

		connected := make(chan struct{}, 1)
		hub, _ := startTestHub(t, hubOptions{
			verifier:      verifier,
			serverName:    "hugo.localtest.me",
			rawBinaryMode: true,
			onSession: func(ctx context.Context, _ *hubSession) {
				select {
				case connected <- struct{}{}:
				default:
				}
				<-ctx.Done()
			},
		})

		cli, err := tunnelclient.New(tunnelclient.Config{
			URL:                httpToWSURL(hub.URL),
			DeviceID:           dev.ID,
			AccountID:          dev.AccountID,
			PrivateKey:         priv,
			Credential:         secretToken,
			ServerName:         "hugo.localtest.me",
			LocalHandler:       http.NewServeMux(),
			Logger:             logger,
			KeepAliveInterval:  5 * time.Second,
			LeaseRenewInterval: 5 * time.Second,
		})
		if err != nil {
			t.Fatalf("client.New: %v", err)
		}

		ctx, cancel := context.WithCancel(context.Background())
		done := make(chan error, 1)
		go func() { done <- cli.Run(ctx) }()

		select {
		case <-connected:
		case <-time.After(5 * time.Second):
			cancel()
			t.Fatal("timed out connecting in raw binary nonce mode")
		}
		cancel()
		<-done

		logs := logBuf.String()
		if !strings.Contains(logs, "tun.tun_client") {
			t.Fatalf("expected structured event tun.tun_client in logs, got:\n%s", logs)
		}
		privB64 := base64.RawURLEncoding.EncodeToString(priv.Seed())
		for _, forbidden := range []string{secretToken, privB64, "SUPER_SECRET_DEVICE_JWT_VALUE"} {
			if strings.Contains(logs, forbidden) {
				t.Fatalf("secret value %q leaked into logs:\n%s", forbidden, logs)
			}
		}
	})

	t.Run("wire_unlinked_and_linked_hugod", func(t *testing.T) {
		// 1. Unlinked hugod: Wire is a clean no-op.
		t.Setenv("HUGO_TUNNEL_URL", "")
		t.Setenv("HUGO_CLOUD_URL", "")
		t.Setenv("HUGO_API_URL", "")
		t.Setenv("HUGO_API_BASE_URL", "")
		t.Setenv("HUGO_DEVICE_ID", "")
		unlinked, err := app.New(context.Background(), app.Config{
			DataDir:          t.TempDir(),
			ListenAddr:       "127.0.0.1:0",
			DisableTelemetry: true,
			Registrars:       []func(*app.App) error{localapi.Wire, tunnelclient.Wire},
		})
		if err != nil {
			t.Fatalf("unlinked app.New: %v", err)
		}
		if tunnelclient.FromApp(unlinked) != nil {
			t.Fatal("expected nil tunnel client for unlinked hugod")
		}
		if err := unlinked.Close(context.Background()); err != nil {
			t.Fatalf("unlinked app.Close: %v", err)
		}

		// 2. Linked hugod: Wire reads device.json + keychain private key and serves /healthz over the tunnel.
		dev, priv := newTestDevice(t, "dev_wire", "acc_acme", false)
		verifier := devices.NewVerifier(devices.NewMemoryDeviceLookup(dev), nil)

		wireHealthOK := make(chan error, 1)
		hub, _ := startTestHub(t, hubOptions{
			verifier:   verifier,
			serverName: "hugo.localtest.me",
			onSession: func(_ context.Context, hs *hubSession) {
				req, _ := http.NewRequest(http.MethodGet, "http://hugod.tunnel/healthz", nil)
				resp, body := hs.doHTTP(t, req)
				if resp.StatusCode != http.StatusOK || !strings.Contains(string(body), `"hugod"`) {
					wireHealthOK <- fmt.Errorf("unexpected wired /healthz: status=%d body=%s", resp.StatusCode, string(body))
					return
				}
				wireHealthOK <- nil
			},
		})

		dataDir := t.TempDir()
		cfgBytes, _ := json.Marshal(tunnelclient.DeviceFile{
			DeviceID:   dev.ID,
			AccountID:  dev.AccountID,
			CloudURL:   httpToWSURL(hub.URL),
			ServerName: "hugo.localtest.me",
		})
		if err := os.WriteFile(filepath.Join(dataDir, "device.json"), cfgBytes, 0o600); err != nil {
			t.Fatalf("write device.json: %v", err)
		}

		secrets := fakes.NewMemorySecrets(map[string]string{
			"keychain:hugod/device_private_key": base64.RawURLEncoding.EncodeToString(priv.Seed()),
		})

		linked, err := app.New(context.Background(), app.Config{
			DataDir:          dataDir,
			ListenAddr:       "127.0.0.1:0",
			DisableTelemetry: true,
			Secrets:          secrets,
			Registrars:       []func(*app.App) error{localapi.Wire, tunnelclient.Wire},
		})
		if err != nil {
			t.Fatalf("linked app.New: %v", err)
		}
		if tunnelclient.FromApp(linked) == nil {
			_ = linked.Close(context.Background())
			t.Fatal("expected wired tunnel client for linked hugod")
		}

		select {
		case err := <-wireHealthOK:
			if err != nil {
				_ = linked.Close(context.Background())
				t.Fatalf("wired tunnel healthz check failed: %v", err)
			}
		case <-time.After(10 * time.Second):
			_ = linked.Close(context.Background())
			t.Fatal("timed out waiting for wired hugod tunnel session")
		}

		if err := linked.Close(context.Background()); err != nil {
			t.Fatalf("linked app.Close: %v", err)
		}
	})
}

func readExpectedVersion(t *testing.T) string {
	t.Helper()
	repoRoot := findRepoRoot(t)
	out, err := exec.Command("bash", filepath.Join(repoRoot, "scripts", "buildinfo.sh"), "--version").Output()
	if err != nil {
		t.Fatalf("buildinfo.sh --version: %v", err)
	}
	v := strings.TrimSpace(string(out))
	if v == "" {
		t.Fatal("empty version from buildinfo.sh")
	}
	return v
}

func findRepoRoot(t *testing.T) string {
	t.Helper()
	dir, err := os.Getwd()
	if err != nil {
		t.Fatalf("os.Getwd: %v", err)
	}
	for {
		if _, err := os.Stat(filepath.Join(dir, "go.mod")); err == nil {
			return dir
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			t.Fatal("could not find repo root containing go.mod")
		}
		dir = parent
	}
}

func writeJSONL(t *testing.T, path string, v any) {
	t.Helper()
	raw, err := json.Marshal(v)
	if err != nil {
		t.Fatalf("json.Marshal: %v", err)
	}
	if err := os.WriteFile(path, append(raw, '\n'), 0o600); err != nil {
		t.Fatalf("write %s: %v", path, err)
	}
}

func makeTestDeviceJWT(t *testing.T, claims map[string]any) string {
	t.Helper()
	hdrJSON, err := json.Marshal(map[string]string{"alg": "EdDSA", "typ": "JWT", "kid": "k1"})
	if err != nil {
		t.Fatalf("marshal jwt header: %v", err)
	}
	claimsJSON, err := json.Marshal(claims)
	if err != nil {
		t.Fatalf("marshal jwt claims: %v", err)
	}
	return base64.RawURLEncoding.EncodeToString(hdrJSON) + "." +
		base64.RawURLEncoding.EncodeToString(claimsJSON) + "." +
		base64.RawURLEncoding.EncodeToString([]byte("sig-placeholder"))
}

func startTLSTestHub(t *testing.T, opts hubOptions) (*httptest.Server, *atomic.Int32) {
	t.Helper()
	if opts.serverName == "" {
		opts.serverName = "hugo.localtest.me"
	}
	var attempts atomic.Int32
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		attempts.Add(1)
		ws, err := websocket.Accept(w, r, &websocket.AcceptOptions{
			Subprotocols: []string{tunnelclient.Subprotocol},
		})
		if err != nil {
			return
		}
		defer func() { _ = ws.CloseNow() }()

		ctx := r.Context()
		nonce, err := devices.GenerateNonce()
		if err != nil {
			return
		}
		chPayload, _ := json.Marshal(tunnelclient.HandshakeChallenge{
			Nonce:      base64.RawURLEncoding.EncodeToString(nonce),
			ServerName: opts.serverName,
		})
		if err := ws.Write(ctx, websocket.MessageText, chPayload); err != nil {
			return
		}
		_, respBytes, err := ws.Read(ctx)
		if err != nil {
			return
		}
		var chResp tunnelclient.HandshakeResponse
		if err := json.Unmarshal(respBytes, &chResp); err != nil {
			return
		}
		if opts.verifier != nil {
			sig, err := base64.StdEncoding.DecodeString(chResp.Signature)
			if err != nil {
				return
			}
			if _, err := opts.verifier.Verify(ctx, nonce, chResp.DeviceID, opts.serverName, sig); err != nil {
				return
			}
		}
		okBytes, _ := json.Marshal(tunnelclient.HandshakeResult{OK: true})
		if err := ws.Write(ctx, websocket.MessageText, okBytes); err != nil {
			return
		}
		netConn := websocket.NetConn(ctx, ws, websocket.MessageBinary)
		ycfg := yamux.DefaultConfig()
		ycfg.EnableKeepAlive = false
		ycfg.LogOutput = io.Discard
		ymx, err := yamux.Client(netConn, ycfg)
		if err != nil {
			return
		}
		defer func() { _ = ymx.Close() }()
		if opts.onSession != nil {
			opts.onSession(ctx, &hubSession{
				Session:    ymx,
				WS:         ws,
				DeviceID:   chResp.DeviceID,
				ServerName: opts.serverName,
			})
		} else {
			<-ctx.Done()
		}
	}))
	t.Cleanup(srv.Close)
	return srv, &attempts
}

// Bugbot #1: Wired Client exposes thread-safe multi-subscriber callbacks
// (OnConnected, OnDisconnected, OnRevoked, SetLeaseRenewer, OnLeaseRenew) and
// active-session stream opening (ActiveSession, OpenStream) for downstream
// hugod registrars such as SYNC-ENGINE.
func TestBugbot1_MultiSubscriberHooksAndOpenStream(t *testing.T) {
	dev, priv := newTestDevice(t, "dev_hooks", "acc_acme", false)
	verifier := devices.NewVerifier(devices.NewMemoryDeviceLookup(dev), nil)

	hubStreamData := make(chan string, 1)
	hub, _ := startTestHub(t, hubOptions{
		verifier:   verifier,
		serverName: "hugo.localtest.me",
		onSession: func(ctx context.Context, hs *hubSession) {
			// Accept a bot-initiated sync stream opened via Client.OpenStream.
			st, err := hs.Session.AcceptStream()
			if err != nil {
				return
			}
			defer func() { _ = st.Close() }()
			buf, _ := io.ReadAll(st)
			select {
			case hubStreamData <- string(buf):
			default:
			}
			<-ctx.Done()
		},
	})

	var (
		earlyConnected atomic.Int32
		lateConnected  atomic.Int32
		disconnected   atomic.Int32
		leasePrimary   atomic.Int32
		leaseExtra     atomic.Int32
		connectedCh    = make(chan *tunnelclient.Session, 1)
		lateCh         = make(chan struct{}, 1)
		disconnectedCh = make(chan struct{}, 1)
	)

	// Wire a real hugod app with a downstream registrar that subscribes via FromApp(a).
	dataDir := t.TempDir()
	cfgBytes, _ := json.Marshal(tunnelclient.DeviceFile{
		DeviceID:   dev.ID,
		AccountID:  dev.AccountID,
		CloudURL:   httpToWSURL(hub.URL),
		ServerName: "hugo.localtest.me",
	})
	if err := os.WriteFile(filepath.Join(dataDir, "device.json"), cfgBytes, 0o600); err != nil {
		t.Fatalf("write device.json: %v", err)
	}
	secrets := fakes.NewMemorySecrets(map[string]string{
		"keychain:hugod/device_private_key": base64.RawURLEncoding.EncodeToString(priv.Seed()),
	})

	downstreamRegistrar := func(a *app.App) error {
		cli := tunnelclient.FromApp(a)
		if cli == nil {
			return errors.New("expected non-nil tunnel client from FromApp")
		}
		cli.OnConnected(func(_ context.Context, sess *tunnelclient.Session) {
			earlyConnected.Add(1)
			select {
			case connectedCh <- sess:
			default:
			}
		})
		cli.OnDisconnected(func(_ context.Context, _ tunnelclient.SessionInfo, _ error) {
			disconnected.Add(1)
			select {
			case disconnectedCh <- struct{}{}:
			default:
			}
		})
		cli.SetLeaseRenewer(func(_ context.Context, _ tunnelclient.SessionInfo) error {
			leasePrimary.Add(1)
			return nil
		})
		cli.OnLeaseRenew(func(_ context.Context, _ tunnelclient.SessionInfo) error {
			leaseExtra.Add(1)
			return nil
		})
		return nil
	}

	linked, err := app.New(context.Background(), app.Config{
		DataDir:          dataDir,
		ListenAddr:       "127.0.0.1:0",
		DisableTelemetry: true,
		Secrets:          secrets,
		Registrars:       []func(*app.App) error{localapi.Wire, tunnelclient.Wire, downstreamRegistrar},
	})
	if err != nil {
		t.Fatalf("app.New: %v", err)
	}

	cli := tunnelclient.FromApp(linked)
	select {
	case sess := <-connectedCh:
		if sess == nil || sess.Info().DeviceID != dev.ID {
			_ = linked.Close(context.Background())
			t.Fatalf("unexpected connected session: %+v", sess)
		}
	case <-time.After(10 * time.Second):
		_ = linked.Close(context.Background())
		t.Fatal("timed out waiting for downstream OnConnected callback")
	}

	// Verify ActiveSession() and late OnConnected() registration mid-session.
	if cli.ActiveSession() == nil {
		_ = linked.Close(context.Background())
		t.Fatal("ActiveSession() returned nil while connected")
	}
	cli.OnConnected(func(_ context.Context, sess *tunnelclient.Session) {
		if sess != nil {
			lateConnected.Add(1)
			select {
			case lateCh <- struct{}{}:
			default:
			}
		}
	})
	select {
	case <-lateCh:
	case <-time.After(5 * time.Second):
		_ = linked.Close(context.Background())
		t.Fatal("late OnConnected subscriber was not notified for active session")
	}

	// Open a bot-initiated sync stream via Client.OpenStream(ctx).
	stream, err := cli.OpenStream(context.Background())
	if err != nil {
		_ = linked.Close(context.Background())
		t.Fatalf("Client.OpenStream: %v", err)
	}
	if _, err := stream.Write([]byte("sync-hello")); err != nil {
		_ = linked.Close(context.Background())
		t.Fatalf("stream.Write: %v", err)
	}
	_ = stream.Close()

	select {
	case got := <-hubStreamData:
		if got != "sync-hello" {
			_ = linked.Close(context.Background())
			t.Fatalf("hub received %q, want %q", got, "sync-hello")
		}
	case <-time.After(5 * time.Second):
		_ = linked.Close(context.Background())
		t.Fatal("timed out waiting for hub to receive bot-initiated stream")
	}

	// Both SetLeaseRenewer and OnLeaseRenew run on session connect.
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		if leasePrimary.Load() >= 1 && leaseExtra.Load() >= 1 {
			break
		}
		time.Sleep(15 * time.Millisecond)
	}
	if leasePrimary.Load() < 1 || leaseExtra.Load() < 1 {
		_ = linked.Close(context.Background())
		t.Fatalf("expected both lease renewers invoked: primary=%d extra=%d", leasePrimary.Load(), leaseExtra.Load())
	}

	if err := linked.Close(context.Background()); err != nil {
		t.Fatalf("app.Close: %v", err)
	}

	select {
	case <-disconnectedCh:
	case <-time.After(5 * time.Second):
		t.Fatal("expected OnDisconnected callback upon shutdown")
	}
	if earlyConnected.Load() != 1 || lateConnected.Load() != 1 || disconnected.Load() < 1 {
		t.Fatalf("unexpected callback counts: early=%d late=%d disc=%d", earlyConnected.Load(), lateConnected.Load(), disconnected.Load())
	}
	if _, err := cli.OpenStream(context.Background()); !errors.Is(err, tunnelclient.ErrNotConnected) {
		t.Fatalf("OpenStream after close = %v, want ErrNotConnected", err)
	}
}

// Bugbot #2: Wire connects automatically from `hugo link` keychain JWT claims
// without device.json, and cleanly treats empty / `__HUGO_REVOKED__` tombstones
// on private key or credential as unlinked without crashing startup.
func TestBugbot2_WireHugoLinkJWTAndRevokedTombstones(t *testing.T) {
	t.Run("connects_from_hugo_link_jwt_without_device_json", func(t *testing.T) {
		t.Setenv("HUGO_TUNNEL_URL", "")
		t.Setenv("HUGO_CLOUD_URL", "")
		t.Setenv("HUGO_API_URL", "")
		t.Setenv("HUGO_API_BASE_URL", "")
		t.Setenv("HUGO_DEVICE_ID", "")

		dev, priv := newTestDevice(t, "dev_jwt_only", "acc_acme", false)
		verifier := devices.NewVerifier(devices.NewMemoryDeviceLookup(dev), nil)

		healthOK := make(chan error, 1)
		hub, _ := startTestHub(t, hubOptions{
			verifier:   verifier,
			serverName: "hugo.localtest.me",
			onSession: func(_ context.Context, hs *hubSession) {
				req, _ := http.NewRequest(http.MethodGet, "http://hugod.tunnel/healthz", nil)
				resp, body := hs.doHTTP(t, req)
				if resp.StatusCode != http.StatusOK || !strings.Contains(string(body), `"hugod"`) {
					healthOK <- fmt.Errorf("unexpected /healthz: status=%d body=%s", resp.StatusCode, string(body))
					return
				}
				healthOK <- nil
			},
		})

		jwtCred := makeTestDeviceJWT(t, map[string]any{
			"iss":       hub.URL,
			"sub":       "device:" + dev.ID,
			"aud":       "hugo-device",
			"acct":      dev.AccountID,
			"device_id": dev.ID,
			"token_use": "device",
		})
		secrets := fakes.NewMemorySecrets(map[string]string{
			tunnelclient.DevicePrivateKeySecretRef: base64.RawURLEncoding.EncodeToString(priv.Seed()),
			tunnelclient.DeviceCredentialSecretRef: jwtCred,
		})

		linked, err := app.New(context.Background(), app.Config{
			DataDir:          t.TempDir(), // intentionally NO device.json
			ListenAddr:       "127.0.0.1:0",
			DisableTelemetry: true,
			Secrets:          secrets,
			Registrars:       []func(*app.App) error{localapi.Wire, tunnelclient.Wire},
		})
		if err != nil {
			t.Fatalf("app.New with hugo link secrets: %v", err)
		}
		if tunnelclient.FromApp(linked) == nil {
			_ = linked.Close(context.Background())
			t.Fatal("expected Wire to connect using JWT claims from device_credential")
		}

		select {
		case err := <-healthOK:
			if err != nil {
				_ = linked.Close(context.Background())
				t.Fatalf("JWT-wired tunnel /healthz failed: %v", err)
			}
		case <-time.After(10 * time.Second):
			_ = linked.Close(context.Background())
			t.Fatal("timed out waiting for JWT-wired hugod tunnel session")
		}
		if err := linked.Close(context.Background()); err != nil {
			t.Fatalf("app.Close: %v", err)
		}
	})

	t.Run("revoked_tombstone_on_private_key_is_unlinked_not_crash", func(t *testing.T) {
		dataDir := t.TempDir()
		cfgBytes, _ := json.Marshal(tunnelclient.DeviceFile{
			DeviceID: "dev_tomb_key",
			CloudURL: "wss://hugo.localtest.me/api/v1/tunnel",
		})
		if err := os.WriteFile(filepath.Join(dataDir, "device.json"), cfgBytes, 0o600); err != nil {
			t.Fatalf("write device.json: %v", err)
		}
		secrets := fakes.NewMemorySecrets(map[string]string{
			tunnelclient.DevicePrivateKeySecretRef: tunnelclient.RevokedSecretSentinel,
		})
		a, err := app.New(context.Background(), app.Config{
			DataDir:          dataDir,
			ListenAddr:       "127.0.0.1:0",
			DisableTelemetry: true,
			Secrets:          secrets,
			Registrars:       []func(*app.App) error{localapi.Wire, tunnelclient.Wire},
		})
		if err != nil {
			t.Fatalf("app.New should treat __HUGO_REVOKED__ key as unlinked, got error: %v", err)
		}
		defer func() { _ = a.Close(context.Background()) }()
		if tunnelclient.FromApp(a) != nil {
			t.Fatal("expected nil Client when private key holds __HUGO_REVOKED__ tombstone")
		}
	})

	t.Run("revoked_tombstone_on_credential_is_unlinked_not_connected", func(t *testing.T) {
		_, priv := newTestDevice(t, "dev_tomb_cred", "acc_acme", false)
		dataDir := t.TempDir()
		cfgBytes, _ := json.Marshal(tunnelclient.DeviceFile{
			DeviceID: "dev_tomb_cred",
			CloudURL: "wss://hugo.localtest.me/api/v1/tunnel",
		})
		if err := os.WriteFile(filepath.Join(dataDir, "device.json"), cfgBytes, 0o600); err != nil {
			t.Fatalf("write device.json: %v", err)
		}
		secrets := fakes.NewMemorySecrets(map[string]string{
			tunnelclient.DevicePrivateKeySecretRef: base64.RawURLEncoding.EncodeToString(priv.Seed()),
			tunnelclient.DeviceCredentialSecretRef: tunnelclient.RevokedSecretSentinel,
		})
		a, err := app.New(context.Background(), app.Config{
			DataDir:          dataDir,
			ListenAddr:       "127.0.0.1:0",
			DisableTelemetry: true,
			Secrets:          secrets,
			Registrars:       []func(*app.App) error{localapi.Wire, tunnelclient.Wire},
		})
		if err != nil {
			t.Fatalf("app.New should treat __HUGO_REVOKED__ credential as unlinked, got error: %v", err)
		}
		defer func() { _ = a.Close(context.Background()) }()
		if tunnelclient.FromApp(a) != nil {
			t.Fatal("expected nil Client when credential holds __HUGO_REVOKED__ tombstone")
		}
	})
}

// Bugbot #3: Default HTTP client accepts non-prod internal TLS on
// *.localtest.me / loopback (dialing 127.0.0.1 for *.localtest.me), while
// production strictly enforces system root verification.
func TestBugbot3_DefaultHTTPClientLocalTLSAndProdStrictness(t *testing.T) {
	dev, priv := newTestDevice(t, "dev_tls", "acc_acme", false)
	verifier := devices.NewVerifier(devices.NewMemoryDeviceLookup(dev), nil)
	hugodApp := newTestHugodApp(t, nil)

	tlsHealthOK := make(chan error, 1)
	tlsHub, _ := startTLSTestHub(t, hubOptions{
		verifier:   verifier,
		serverName: "hugo.localtest.me",
		onSession: func(_ context.Context, hs *hubSession) {
			req, _ := http.NewRequest(http.MethodGet, "http://hugod.tunnel/healthz", nil)
			resp, body := hs.doHTTP(t, req)
			if resp.StatusCode != http.StatusOK || !strings.Contains(string(body), `"hugod"`) {
				tlsHealthOK <- fmt.Errorf("unexpected TLS /healthz: status=%d body=%s", resp.StatusCode, string(body))
				return
			}
			tlsHealthOK <- nil
		},
	})

	parsed, err := url.Parse(tlsHub.URL)
	if err != nil {
		t.Fatalf("parse tlsHub.URL: %v", err)
	}
	_, port, err := net.SplitHostPort(parsed.Host)
	if err != nil {
		t.Fatalf("split host port: %v", err)
	}
	localtestWSS := "wss://hugo.localtest.me:" + port + tunnelclient.TunnelPath

	t.Run("non_prod_localtest_me_internal_tls_succeeds", func(t *testing.T) {
		cli, err := tunnelclient.New(tunnelclient.Config{
			URL:          localtestWSS,
			DeviceID:     dev.ID,
			AccountID:    dev.AccountID,
			PrivateKey:   priv,
			LocalHandler: hugodApp.Router(),
			Env:          "local",
			// HTTPClient intentionally nil to exercise defaultHTTPClient.
		})
		if err != nil {
			t.Fatalf("client.New: %v", err)
		}

		ctx, cancel := context.WithCancel(context.Background())
		done := make(chan error, 1)
		go func() { done <- cli.Run(ctx) }()

		select {
		case err := <-tlsHealthOK:
			if err != nil {
				cancel()
				t.Fatalf("localtest.me TLS check failed: %v", err)
			}
		case <-time.After(10 * time.Second):
			cancel()
			t.Fatal("timed out connecting over wss://hugo.localtest.me with internal TLS")
		}
		cancel()
		<-done
	})

	t.Run("prod_rejects_untrusted_self_signed_tls", func(t *testing.T) {
		loopbackWSS := "wss://" + parsed.Host + tunnelclient.TunnelPath
		cli, err := tunnelclient.New(tunnelclient.Config{
			URL:          loopbackWSS,
			DeviceID:     dev.ID,
			AccountID:    dev.AccountID,
			PrivateKey:   priv,
			LocalHandler: hugodApp.Router(),
			Env:          "prod",
			DialTimeout:  2 * time.Second,
			BackoffMin:   50 * time.Millisecond,
			// HTTPClient intentionally nil.
		})
		if err != nil {
			t.Fatalf("client.New: %v", err)
		}

		ctx, cancel := context.WithTimeout(context.Background(), 350*time.Millisecond)
		defer cancel()
		_ = cli.Run(ctx)

		st := cli.Status()
		if st.State == tunnelclient.StateConnected {
			t.Fatal("prod default HTTP client must not connect to untrusted self-signed cert")
		}
		if st.LastError == "" {
			t.Fatal("expected TLS verification failure recorded in Status().LastError")
		}
	})
}

// Bugbot #4: routerReadyHandler must never race on app.App's unsynchronized
// router field when another registrar logs concurrently during app.New.
func TestBugbot4_WireNoRouterRaceWithConcurrentRegistrarLogging(t *testing.T) {
	dev, priv := newTestDevice(t, "dev_norace", "acc_acme", false)
	verifier := devices.NewVerifier(devices.NewMemoryDeviceLookup(dev), nil)

	healthOK := make(chan error, 1)
	hub, _ := startTestHub(t, hubOptions{
		verifier:   verifier,
		serverName: "hugo.localtest.me",
		onSession: func(_ context.Context, hs *hubSession) {
			req, _ := http.NewRequest(http.MethodGet, "http://hugod.tunnel/healthz", nil)
			resp, body := hs.doHTTP(t, req)
			if resp.StatusCode != http.StatusOK || !strings.Contains(string(body), `"hugod"`) {
				healthOK <- fmt.Errorf("unexpected /healthz: status=%d body=%s", resp.StatusCode, string(body))
				return
			}
			healthOK <- nil
		},
	})

	dataDir := t.TempDir()
	cfgBytes, _ := json.Marshal(tunnelclient.DeviceFile{
		DeviceID:   dev.ID,
		AccountID:  dev.AccountID,
		CloudURL:   httpToWSURL(hub.URL),
		ServerName: "hugo.localtest.me",
	})
	if err := os.WriteFile(filepath.Join(dataDir, "device.json"), cfgBytes, 0o600); err != nil {
		t.Fatalf("write device.json: %v", err)
	}
	secrets := fakes.NewMemorySecrets(map[string]string{
		tunnelclient.DevicePrivateKeySecretRef: base64.RawURLEncoding.EncodeToString(priv.Seed()),
	})

	stopNoisy := make(chan struct{})
	var noisyWG sync.WaitGroup
	noisyRegistrar := func(a *app.App) error {
		logger := a.Logger
		for i := 0; i < 4; i++ {
			noisyWG.Add(1)
			go func(id int) {
				defer noisyWG.Done()
				for {
					select {
					case <-stopNoisy:
						return
					default:
						logger.Info("other.registrar.bg", slog.Int("worker", id))
						runtime.Gosched()
					}
				}
			}(i)
		}
		a.AddCloseHook(func(_ context.Context) error {
			close(stopNoisy)
			noisyWG.Wait()
			return nil
		})
		return nil
	}

	linked, err := app.New(context.Background(), app.Config{
		DataDir:          dataDir,
		ListenAddr:       "127.0.0.1:0",
		DisableTelemetry: true,
		Secrets:          secrets,
		Registrars:       []func(*app.App) error{localapi.Wire, tunnelclient.Wire, noisyRegistrar},
	})
	if err != nil {
		t.Fatalf("app.New with concurrent logging registrar: %v", err)
	}

	select {
	case err := <-healthOK:
		if err != nil {
			_ = linked.Close(context.Background())
			t.Fatalf("tunnel /healthz failed: %v", err)
		}
	case <-time.After(10 * time.Second):
		_ = linked.Close(context.Background())
		t.Fatal("timed out waiting for wired hugod tunnel session")
	}

	if err := linked.Close(context.Background()); err != nil {
		t.Fatalf("app.Close: %v", err)
	}
}

// Bugbot #6: Lease renewal preserves surfaced *RevokedError Reason & CloseCode
// instead of overwriting them with hardcoded defaults.
func TestBugbot6_KeepAlivePreservesRevokedErrorDetails(t *testing.T) {
	dev, priv := newTestDevice(t, "dev_lease_preserve", "acc_acme", false)
	hub, attempts := startTestHub(t, hubOptions{
		onSession: func(ctx context.Context, _ *hubSession) {
			<-ctx.Done()
		},
	})

	var callbackErr atomic.Pointer[tunnelclient.RevokedError]
	cli, err := tunnelclient.New(tunnelclient.Config{
		URL:                httpToWSURL(hub.URL),
		DeviceID:           dev.ID,
		AccountID:          dev.AccountID,
		PrivateKey:         priv,
		LocalHandler:       http.NewServeMux(),
		KeepAliveInterval:  5 * time.Second,
		LeaseRenewInterval: 15 * time.Millisecond,
		OnLeaseRenew: func(_ context.Context, _ tunnelclient.SessionInfo) error {
			return fmt.Errorf("renew failed: %w", &tunnelclient.RevokedError{
				DeviceID:  dev.ID,
				Code:      devices.CodeDeviceRevoked,
				Reason:    "admin_revoked_lease",
				CloseCode: tunnelclient.CloseCodeForbidden,
			})
		},
		OnRevoked: func(_ context.Context, r *tunnelclient.RevokedError) {
			callbackErr.Store(r)
		},
	})
	if err != nil {
		t.Fatalf("client.New: %v", err)
	}

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	err = cli.Run(ctx)
	var revErr *tunnelclient.RevokedError
	if !errors.As(err, &revErr) {
		t.Fatalf("Run() error = %v (%T), want *RevokedError", err, err)
	}
	if revErr.Reason != "admin_revoked_lease" {
		t.Fatalf("revErr.Reason = %q, want %q", revErr.Reason, "admin_revoked_lease")
	}
	if revErr.CloseCode != tunnelclient.CloseCodeForbidden {
		t.Fatalf("revErr.CloseCode = %d, want %d", revErr.CloseCode, tunnelclient.CloseCodeForbidden)
	}
	if cb := callbackErr.Load(); cb == nil || cb.Reason != "admin_revoked_lease" || cb.CloseCode != tunnelclient.CloseCodeForbidden {
		t.Fatalf("OnRevoked received %+v, want preserved Reason and CloseCode", cb)
	}
	if got := attempts.Load(); got != 1 {
		t.Fatalf("dial attempts = %d, want 1", got)
	}
}

// Bugbot Round 2 #1: Endpoint resolution honors explicit HUGO_CLOUD_URL and
// HUGO_API_BASE_URL precedence over JWT iss, honors explicit JWT tunnel/API
// claims (tunnel_url, api_url, URL aud), rewrites split-origin web issuers
// https://app.<zone> -> https://api.<zone>, and keeps single-host origins
// (https://hugo.localtest.me, https://hugoai.smldev.net) intact.
func TestBugbotR2_IssuerAndEnvEndpointResolution(t *testing.T) {
	t.Run("resolve_issuer_tunnel_url_mapping", func(t *testing.T) {
		cases := []struct {
			name   string
			issuer string
			want   string
			wantOK bool
		}{
			{
				name:   "split_cloud_dev_zone",
				issuer: "https://app.dev.hugo.example.com",
				want:   "https://api.dev.hugo.example.com/api/v1/tunnel",
				wantOK: true,
			},
			{
				name:   "split_cloud_prod_zone",
				issuer: "https://app.hugo.ai",
				want:   "https://api.hugo.ai/api/v1/tunnel",
				wantOK: true,
			},
			{
				name:   "split_origin_with_port",
				issuer: "https://app.localtest.me:8443",
				want:   "https://api.localtest.me:8443/api/v1/tunnel",
				wantOK: true,
			},
			{
				name:   "split_origin_with_subpath",
				issuer: "https://app.dev.hugo.example.com/hugo",
				want:   "https://api.dev.hugo.example.com/hugo/api/v1/tunnel",
				wantOK: true,
			},
			{
				name:   "single_host_localtest_me_intact",
				issuer: "https://hugo.localtest.me",
				want:   "https://hugo.localtest.me/api/v1/tunnel",
				wantOK: true,
			},
			{
				name:   "single_host_smldev_net_intact",
				issuer: "https://hugoai.smldev.net",
				want:   "https://hugoai.smldev.net/api/v1/tunnel",
				wantOK: true,
			},
			{
				name:   "single_label_app_localhost_intact",
				issuer: "https://app.localhost:8443",
				want:   "https://app.localhost:8443/api/v1/tunnel",
				wantOK: true,
			},
			{
				name:   "issuer_ending_in_api_v1_appends_tunnel",
				issuer: "https://edge.example.com/api/v1/",
				want:   "https://edge.example.com/api/v1/tunnel",
				wantOK: true,
			},
			{
				name:   "issuer_already_at_tunnel_path_kept",
				issuer: "https://edge.example.com/hugo/api/v1/tunnel",
				want:   "https://edge.example.com/hugo/api/v1/tunnel",
				wantOK: true,
			},
			{
				name:   "non_url_rejected",
				issuer: "hugo-device",
				want:   "",
				wantOK: false,
			},
		}
		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				got, ok := tunnelclient.ResolveIssuerTunnelURL(tc.issuer)
				if ok != tc.wantOK || got != tc.want {
					t.Fatalf("ResolveIssuerTunnelURL(%q) = (%q, %v), want (%q, %v)", tc.issuer, got, ok, tc.want, tc.wantOK)
				}
			})
		}
	})

	wireAndAssertConnects := func(t *testing.T, dev storedevices.Device, priv ed25519.PrivateKey, jwtCred string, dataDir string) {
		t.Helper()
		secrets := fakes.NewMemorySecrets(map[string]string{
			tunnelclient.DevicePrivateKeySecretRef: base64.RawURLEncoding.EncodeToString(priv.Seed()),
			tunnelclient.DeviceCredentialSecretRef: jwtCred,
		})
		linked, err := app.New(context.Background(), app.Config{
			DataDir:          dataDir,
			ListenAddr:       "127.0.0.1:0",
			Env:              "local",
			DisableTelemetry: true,
			Secrets:          secrets,
			Registrars:       []func(*app.App) error{localapi.Wire, tunnelclient.Wire},
		})
		if err != nil {
			t.Fatalf("app.New: %v", err)
		}
		t.Cleanup(func() { _ = linked.Close(context.Background()) })
		if tunnelclient.FromApp(linked) == nil {
			t.Fatal("expected non-nil wired tunnel client")
		}
	}

	t.Run("env_HUGO_CLOUD_URL_overrides_jwt_issuer_and_HUGO_API_BASE_URL", func(t *testing.T) {
		dev, priv := newTestDevice(t, "dev_env_cloud", "acc_acme", false)
		verifier := devices.NewVerifier(devices.NewMemoryDeviceLookup(dev), nil)

		connected := make(chan error, 1)
		hub, _ := startTestHub(t, hubOptions{
			verifier:   verifier,
			serverName: "hugo.localtest.me",
			onSession: func(_ context.Context, hs *hubSession) {
				req, _ := http.NewRequest(http.MethodGet, "http://hugod.tunnel/healthz", nil)
				resp, _ := hs.doHTTP(t, req)
				if resp.StatusCode != http.StatusOK {
					connected <- fmt.Errorf("status=%d", resp.StatusCode)
					return
				}
				connected <- nil
			},
		})

		t.Setenv("HUGO_TUNNEL_URL", "")
		t.Setenv("HUGO_CLOUD_URL", hub.URL)
		t.Setenv("HUGO_API_URL", "https://unused-api-url.invalid")
		t.Setenv("HUGO_API_BASE_URL", "https://unused-api.invalid")
		t.Setenv("HUGO_DEVICE_ID", "")

		jwtCred := makeTestDeviceJWT(t, map[string]any{
			"iss":       "https://app.unused.invalid",
			"aud":       "hugo-device",
			"acct":      dev.AccountID,
			"device_id": dev.ID,
		})
		wireAndAssertConnects(t, dev, priv, jwtCred, t.TempDir())

		select {
		case err := <-connected:
			if err != nil {
				t.Fatalf("HUGO_CLOUD_URL session failed: %v", err)
			}
		case <-time.After(10 * time.Second):
			t.Fatal("timed out connecting via HUGO_CLOUD_URL override")
		}
	})

	t.Run("env_HUGO_API_BASE_URL_overrides_jwt_issuer", func(t *testing.T) {
		dev, priv := newTestDevice(t, "dev_env_api", "acc_acme", false)
		verifier := devices.NewVerifier(devices.NewMemoryDeviceLookup(dev), nil)

		connected := make(chan error, 1)
		hub, _ := startTestHub(t, hubOptions{
			verifier:   verifier,
			serverName: "hugo.localtest.me",
			onSession: func(_ context.Context, hs *hubSession) {
				req, _ := http.NewRequest(http.MethodGet, "http://hugod.tunnel/healthz", nil)
				resp, _ := hs.doHTTP(t, req)
				if resp.StatusCode != http.StatusOK {
					connected <- fmt.Errorf("status=%d", resp.StatusCode)
					return
				}
				connected <- nil
			},
		})

		t.Setenv("HUGO_TUNNEL_URL", "")
		t.Setenv("HUGO_CLOUD_URL", "")
		t.Setenv("HUGO_API_URL", "")
		t.Setenv("HUGO_API_BASE_URL", hub.URL)
		t.Setenv("HUGO_DEVICE_ID", "")

		jwtCred := makeTestDeviceJWT(t, map[string]any{
			"iss":       "https://app.unused.invalid",
			"aud":       "hugo-device",
			"acct":      dev.AccountID,
			"device_id": dev.ID,
		})
		wireAndAssertConnects(t, dev, priv, jwtCred, t.TempDir())

		select {
		case err := <-connected:
			if err != nil {
				t.Fatalf("HUGO_API_BASE_URL session failed: %v", err)
			}
		case <-time.After(10 * time.Second):
			t.Fatal("timed out connecting via HUGO_API_BASE_URL override")
		}
	})

	t.Run("jwt_explicit_api_url_and_array_aud_override_issuer", func(t *testing.T) {
		for _, tc := range []struct {
			name   string
			claims func(hubURL, devID, acctID string) map[string]any
		}{
			{
				name: "api_url_claim",
				claims: func(hubURL, devID, acctID string) map[string]any {
					return map[string]any{
						"iss":       "https://app.unused.invalid",
						"aud":       "hugo-device",
						"api_url":   hubURL,
						"acct":      acctID,
						"device_id": devID,
					}
				},
			},
			{
				name: "tunnel_url_claim",
				claims: func(hubURL, devID, acctID string) map[string]any {
					return map[string]any{
						"iss":        "https://app.unused.invalid",
						"aud":        []string{"hugo-device"},
						"tunnel_url": hubURL,
						"acct":       acctID,
						"device_id":  devID,
					}
				},
			},
			{
				name: "url_audience_claim",
				claims: func(hubURL, devID, acctID string) map[string]any {
					return map[string]any{
						"iss":       "https://app.unused.invalid",
						"aud":       []string{"hugo-device", hubURL},
						"acct":      acctID,
						"device_id": devID,
					}
				},
			},
		} {
			t.Run(tc.name, func(t *testing.T) {
				dev, priv := newTestDevice(t, "dev_claim_"+tc.name, "acc_acme", false)
				verifier := devices.NewVerifier(devices.NewMemoryDeviceLookup(dev), nil)

				connected := make(chan error, 1)
				hub, _ := startTestHub(t, hubOptions{
					verifier:   verifier,
					serverName: "hugo.localtest.me",
					onSession: func(_ context.Context, hs *hubSession) {
						req, _ := http.NewRequest(http.MethodGet, "http://hugod.tunnel/healthz", nil)
						resp, _ := hs.doHTTP(t, req)
						if resp.StatusCode != http.StatusOK {
							connected <- fmt.Errorf("status=%d", resp.StatusCode)
							return
						}
						connected <- nil
					},
				})

				t.Setenv("HUGO_TUNNEL_URL", "")
				t.Setenv("HUGO_CLOUD_URL", "")
				t.Setenv("HUGO_API_URL", "")
				t.Setenv("HUGO_API_BASE_URL", "")
				t.Setenv("HUGO_DEVICE_ID", "")

				jwtCred := makeTestDeviceJWT(t, tc.claims(hub.URL, dev.ID, dev.AccountID))
				wireAndAssertConnects(t, dev, priv, jwtCred, t.TempDir())

				select {
				case err := <-connected:
					if err != nil {
						t.Fatalf("%s session failed: %v", tc.name, err)
					}
				case <-time.After(10 * time.Second):
					t.Fatalf("timed out connecting via %s", tc.name)
				}
			})
		}
	})

	t.Run("split_origin_app_zone_issuer_routes_to_api_zone_end_to_end", func(t *testing.T) {
		dev, priv := newTestDevice(t, "dev_app_to_api", "acc_acme", false)
		verifier := devices.NewVerifier(devices.NewMemoryDeviceLookup(dev), nil)

		var seenHost atomic.Value
		connected := make(chan error, 1)
		tlsHub := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			seenHost.Store(r.Host)
			ws, err := websocket.Accept(w, r, &websocket.AcceptOptions{
				Subprotocols: []string{tunnelclient.Subprotocol},
			})
			if err != nil {
				return
			}
			defer func() { _ = ws.CloseNow() }()

			ctx := r.Context()
			nonce, err := devices.GenerateNonce()
			if err != nil {
				return
			}
			chPayload, _ := json.Marshal(tunnelclient.HandshakeChallenge{
				Nonce:      base64.RawURLEncoding.EncodeToString(nonce),
				ServerName: "api.localtest.me",
			})
			if err := ws.Write(ctx, websocket.MessageText, chPayload); err != nil {
				return
			}
			_, respBytes, err := ws.Read(ctx)
			if err != nil {
				return
			}
			var chResp tunnelclient.HandshakeResponse
			if err := json.Unmarshal(respBytes, &chResp); err != nil {
				return
			}
			sig, err := base64.StdEncoding.DecodeString(chResp.Signature)
			if err != nil {
				return
			}
			if _, err := verifier.Verify(ctx, nonce, chResp.DeviceID, "api.localtest.me", sig); err != nil {
				connected <- fmt.Errorf("verifier failed: %w", err)
				return
			}
			okBytes, _ := json.Marshal(tunnelclient.HandshakeResult{OK: true})
			if err := ws.Write(ctx, websocket.MessageText, okBytes); err != nil {
				return
			}
			netConn := websocket.NetConn(ctx, ws, websocket.MessageBinary)
			ycfg := yamux.DefaultConfig()
			ycfg.EnableKeepAlive = false
			ycfg.LogOutput = io.Discard
			ymx, err := yamux.Client(netConn, ycfg)
			if err != nil {
				return
			}
			defer func() { _ = ymx.Close() }()
			hs := &hubSession{Session: ymx, WS: ws, DeviceID: chResp.DeviceID, ServerName: "api.localtest.me"}
			req, _ := http.NewRequest(http.MethodGet, "http://hugod.tunnel/healthz", nil)
			resp, _ := hs.doHTTP(t, req)
			if resp.StatusCode != http.StatusOK {
				connected <- fmt.Errorf("GET /healthz status=%d", resp.StatusCode)
				return
			}
			connected <- nil
		}))
		t.Cleanup(tlsHub.Close)

		parsed, err := url.Parse(tlsHub.URL)
		if err != nil {
			t.Fatalf("parse tlsHub.URL: %v", err)
		}
		_, port, err := net.SplitHostPort(parsed.Host)
		if err != nil {
			t.Fatalf("split host port: %v", err)
		}

		t.Setenv("HUGO_TUNNEL_URL", "")
		t.Setenv("HUGO_CLOUD_URL", "")
		t.Setenv("HUGO_API_URL", "")
		t.Setenv("HUGO_API_BASE_URL", "")
		t.Setenv("HUGO_DEVICE_ID", "")

		// Simulate hugo-cloud minting iss=HUGO_BASE_URL (https://app.<zone>).
		jwtCred := makeTestDeviceJWT(t, map[string]any{
			"iss":       "https://app.localtest.me:" + port,
			"aud":       "hugo-device",
			"acct":      dev.AccountID,
			"device_id": dev.ID,
		})
		wireAndAssertConnects(t, dev, priv, jwtCred, t.TempDir())

		select {
		case err := <-connected:
			if err != nil {
				t.Fatalf("app.<zone> -> api.<zone> session failed: %v", err)
			}
		case <-time.After(10 * time.Second):
			t.Fatal("timed out connecting via rewritten api.localtest.me host")
		}
		wantHost := "api.localtest.me:" + port
		if got, _ := seenHost.Load().(string); got != wantHost {
			t.Fatalf("dialed Host = %q, want %q", got, wantHost)
		}
	})
}

// Bugbot Round 3:
//  1. Include HUGO_API_URL in env endpoint precedence:
//     HUGO_TUNNEL_URL -> HUGO_CLOUD_URL -> HUGO_API_URL -> HUGO_API_BASE_URL.
//  2. Filter env endpoint candidates via isUsableEndpointURL so relative paths
//     (e.g. HUGO_API_BASE_URL=/api/v1) or malformed values never shadow lower-
//     precedence valid env vars or JWT claims.
//  3. Normalize non-tunnel base URLs carrying sub-paths (HUGO_CLOUD_URL,
//     HUGO_API_URL, HUGO_API_BASE_URL, device.json cloud_url, JWT api_url/aud/
//     iss) onto `.../api/v1/tunnel` while preserving explicit tunnel endpoints
//     (HUGO_TUNNEL_URL, device.json tunnel_url, JWT tunnel_url) verbatim.
func TestBugbotR3_EnvPrecedenceUsableFilterAndSubpathTunnelURL(t *testing.T) {
	wireAndWaitForUpgradePath := func(
		t *testing.T,
		name string,
		envVars map[string]string,
		deviceFile *tunnelclient.DeviceFile,
		claimsFn func(hubURL, devID, acctID string) map[string]any,
		wantPath string,
	) {
		t.Helper()
		dev, priv := newTestDevice(t, "dev_r3_"+name, "acc_acme", false)
		verifier := devices.NewVerifier(devices.NewMemoryDeviceLookup(dev), nil)

		var seenPath atomic.Value
		connected := make(chan error, 1)
		hub, _ := startTestHub(t, hubOptions{
			verifier:   verifier,
			serverName: "hugo.localtest.me",
			onUpgrade: func(_ http.ResponseWriter, r *http.Request) bool {
				seenPath.Store(r.URL.Path)
				return false
			},
			onSession: func(_ context.Context, hs *hubSession) {
				req, _ := http.NewRequest(http.MethodGet, "http://hugod.tunnel/healthz", nil)
				resp, _ := hs.doHTTP(t, req)
				if resp.StatusCode != http.StatusOK {
					connected <- fmt.Errorf("status=%d", resp.StatusCode)
					return
				}
				connected <- nil
			},
		})

		for _, key := range []string{
			"HUGO_TUNNEL_URL",
			"HUGO_CLOUD_URL",
			"HUGO_API_URL",
			"HUGO_API_BASE_URL",
			"HUGO_DEVICE_ID",
		} {
			t.Setenv(key, "")
		}
		for key, val := range envVars {
			t.Setenv(key, strings.ReplaceAll(val, "{{HUB}}", hub.URL))
		}

		dataDir := t.TempDir()
		if deviceFile != nil {
			df := *deviceFile
			df.DeviceID = dev.ID
			df.AccountID = dev.AccountID
			df.CloudURL = strings.ReplaceAll(df.CloudURL, "{{HUB}}", hub.URL)
			df.TunnelURL = strings.ReplaceAll(df.TunnelURL, "{{HUB}}", hub.URL)
			raw, err := json.Marshal(df)
			if err != nil {
				t.Fatalf("marshal device.json: %v", err)
			}
			if err := os.WriteFile(filepath.Join(dataDir, tunnelclient.DeviceConfigFile), raw, 0o600); err != nil {
				t.Fatalf("write device.json: %v", err)
			}
		}

		var jwtCred string
		if claimsFn != nil {
			jwtCred = makeTestDeviceJWT(t, claimsFn(hub.URL, dev.ID, dev.AccountID))
		}
		secretMap := map[string]string{
			tunnelclient.DevicePrivateKeySecretRef: base64.RawURLEncoding.EncodeToString(priv.Seed()),
		}
		if jwtCred != "" {
			secretMap[tunnelclient.DeviceCredentialSecretRef] = jwtCred
		}
		secrets := fakes.NewMemorySecrets(secretMap)

		linked, err := app.New(context.Background(), app.Config{
			DataDir:          dataDir,
			ListenAddr:       "127.0.0.1:0",
			Env:              "local",
			DisableTelemetry: true,
			Secrets:          secrets,
			Registrars:       []func(*app.App) error{localapi.Wire, tunnelclient.Wire},
		})
		if err != nil {
			t.Fatalf("app.New: %v", err)
		}
		t.Cleanup(func() { _ = linked.Close(context.Background()) })

		select {
		case err := <-connected:
			if err != nil {
				t.Fatalf("%s session failed: %v", name, err)
			}
		case <-time.After(10 * time.Second):
			t.Fatalf("%s timed out waiting for tunnel connection", name)
		}

		if got, _ := seenPath.Load().(string); got != wantPath {
			t.Fatalf("%s upgrade path = %q, want %q", name, got, wantPath)
		}
	}

	defaultClaims := func(iss string) func(hubURL, devID, acctID string) map[string]any {
		return func(hubURL, devID, acctID string) map[string]any {
			return map[string]any{
				"iss":       strings.ReplaceAll(iss, "{{HUB}}", hubURL),
				"aud":       "hugo-device",
				"acct":      acctID,
				"device_id": devID,
			}
		}
	}

	t.Run("HUGO_API_URL_precedes_HUGO_API_BASE_URL_and_jwt", func(t *testing.T) {
		wireAndWaitForUpgradePath(
			t,
			"hugo_api_url_precedence",
			map[string]string{
				"HUGO_API_URL":      "{{HUB}}",
				"HUGO_API_BASE_URL": "https://unused-base.invalid",
			},
			nil,
			defaultClaims("https://app.unused.invalid"),
			tunnelclient.TunnelPath,
		)
	})

	t.Run("relative_HUGO_API_BASE_URL_falls_through_to_jwt_claims", func(t *testing.T) {
		wireAndWaitForUpgradePath(
			t,
			"relative_api_base_falls_through",
			map[string]string{
				"HUGO_API_BASE_URL": "/api/v1",
			},
			nil,
			defaultClaims("{{HUB}}"),
			tunnelclient.TunnelPath,
		)
	})

	t.Run("malformed_higher_precedence_envs_fall_through_to_valid_HUGO_API_URL", func(t *testing.T) {
		wireAndWaitForUpgradePath(
			t,
			"malformed_higher_envs",
			map[string]string{
				"HUGO_TUNNEL_URL":   "://broken",
				"HUGO_CLOUD_URL":    "/relative/cloud",
				"HUGO_API_URL":      "{{HUB}}/api/v1",
				"HUGO_API_BASE_URL": "https://unused-base.invalid",
			},
			nil,
			defaultClaims("https://app.unused.invalid"),
			"/api/v1/tunnel",
		)
	})

	t.Run("unsupported_scheme_HUGO_API_URL_falls_through_to_HUGO_API_BASE_URL", func(t *testing.T) {
		wireAndWaitForUpgradePath(
			t,
			"bad_scheme_api_url",
			map[string]string{
				"HUGO_API_URL":      "ftp://bad.invalid/api",
				"HUGO_API_BASE_URL": "{{HUB}}/hugo",
			},
			nil,
			defaultClaims("https://app.unused.invalid"),
			"/hugo/api/v1/tunnel",
		)
	})

	t.Run("subpath_base_URLs_append_tunnel_path", func(t *testing.T) {
		subCases := []struct {
			name       string
			envVars    map[string]string
			deviceFile *tunnelclient.DeviceFile
			claimsFn   func(hubURL, devID, acctID string) map[string]any
			wantPath   string
		}{
			{
				name:     "HUGO_CLOUD_URL_prefix_path",
				envVars:  map[string]string{"HUGO_CLOUD_URL": "{{HUB}}/hugo"},
				claimsFn: defaultClaims("https://app.unused.invalid"),
				wantPath: "/hugo/api/v1/tunnel",
			},
			{
				name:     "HUGO_CLOUD_URL_prefix_api_v1_trailing_slash",
				envVars:  map[string]string{"HUGO_CLOUD_URL": "{{HUB}}/edge/api/v1/"},
				claimsFn: defaultClaims("https://app.unused.invalid"),
				wantPath: "/edge/api/v1/tunnel",
			},
			{
				name:     "HUGO_API_URL_already_at_tunnel_path",
				envVars:  map[string]string{"HUGO_API_URL": "{{HUB}}/edge/api/v1/tunnel"},
				claimsFn: defaultClaims("https://app.unused.invalid"),
				wantPath: "/edge/api/v1/tunnel",
			},
			{
				name:     "HUGO_API_BASE_URL_ends_in_api_v1",
				envVars:  map[string]string{"HUGO_API_BASE_URL": "{{HUB}}/api/v1"},
				claimsFn: defaultClaims("https://app.unused.invalid"),
				wantPath: "/api/v1/tunnel",
			},
			{
				name: "jwt_api_url_with_subpath",
				claimsFn: func(hubURL, devID, acctID string) map[string]any {
					return map[string]any{
						"iss":       "https://app.unused.invalid",
						"aud":       "hugo-device",
						"api_url":   hubURL + "/tenant-a",
						"acct":      acctID,
						"device_id": devID,
					}
				},
				wantPath: "/tenant-a/api/v1/tunnel",
			},
			{
				name: "jwt_aud_ending_in_api_v1",
				claimsFn: func(hubURL, devID, acctID string) map[string]any {
					return map[string]any{
						"iss":       "https://app.unused.invalid",
						"aud":       []string{"hugo-device", hubURL + "/api/v1"},
						"acct":      acctID,
						"device_id": devID,
					}
				},
				wantPath: "/api/v1/tunnel",
			},
			{
				name:     "jwt_issuer_with_subpath",
				claimsFn: defaultClaims("{{HUB}}/hugo/"),
				wantPath: "/hugo/api/v1/tunnel",
			},
			{
				name: "device_json_cloud_url_with_subpath",
				deviceFile: &tunnelclient.DeviceFile{
					CloudURL: "{{HUB}}/edge",
				},
				wantPath: "/edge/api/v1/tunnel",
			},
		}

		for _, tc := range subCases {
			t.Run(tc.name, func(t *testing.T) {
				wireAndWaitForUpgradePath(t, tc.name, tc.envVars, tc.deviceFile, tc.claimsFn, tc.wantPath)
			})
		}
	})

	t.Run("explicit_tunnel_endpoints_preserve_custom_path", func(t *testing.T) {
		subCases := []struct {
			name       string
			envVars    map[string]string
			deviceFile *tunnelclient.DeviceFile
			claimsFn   func(hubURL, devID, acctID string) map[string]any
			wantPath   string
		}{
			{
				name:     "HUGO_TUNNEL_URL_custom_path",
				envVars:  map[string]string{"HUGO_TUNNEL_URL": "{{HUB}}/custom-ws"},
				claimsFn: defaultClaims("https://app.unused.invalid"),
				wantPath: "/custom-ws",
			},
			{
				name: "jwt_tunnel_url_custom_path",
				claimsFn: func(hubURL, devID, acctID string) map[string]any {
					return map[string]any{
						"iss":        "https://app.unused.invalid",
						"aud":        "hugo-device",
						"tunnel_url": hubURL + "/explicit-ws",
						"acct":       acctID,
						"device_id":  devID,
					}
				},
				wantPath: "/explicit-ws",
			},
			{
				name: "device_json_tunnel_url_custom_path",
				deviceFile: &tunnelclient.DeviceFile{
					TunnelURL: "{{HUB}}/dev-ws",
				},
				wantPath: "/dev-ws",
			},
		}

		for _, tc := range subCases {
			t.Run(tc.name, func(t *testing.T) {
				wireAndWaitForUpgradePath(t, tc.name, tc.envVars, tc.deviceFile, tc.claimsFn, tc.wantPath)
			})
		}
	})
}

// TestTUNHubWireContractInterop verifies 100% byte-for-byte wire compatibility
// with origin/t/TUN-HUB-tunnel-hub:internal/tunnel/hub/hub.go:
//   - ChallengeFrame: {"type":"challenge","protocol":"hugo.tunnel.v1","nonce":"<StdEncoding b64>","server_name":"..."}
//   - AuthFrame:      {"type":"auth","device_id":"...","signature":"<b64>","version":"...","platform":"hugod","bot_ids":[...]}
//   - ReadyFrame:     {"type":"ready","session_id":"...","device_id":"...","account_id":"...","replica":"...","max_streams":256,"max_body_bytes":16777216,"keepalive_seconds":20}
//   - Refusal frames: WS close 4401 device_revoked, {"type":"error",...}, explicit {"ok":false}, mismatched device_id, and legacy {"ok":true}.
func TestTUNHubWireContractInterop(t *testing.T) {
	// Exact JSON structs mirrored from internal/tunnel/hub/hub.go.
	type tunHubChallengeFrame struct {
		Type       string `json:"type"`
		Protocol   string `json:"protocol"`
		Nonce      string `json:"nonce"`
		ServerName string `json:"server_name"`
	}
	type tunHubAuthFrame struct {
		Type      string   `json:"type"`
		DeviceID  string   `json:"device_id"`
		Signature string   `json:"signature"`
		Version   string   `json:"version,omitempty"`
		Platform  string   `json:"platform,omitempty"`
		BotIDs    []string `json:"bot_ids,omitempty"`
	}
	type tunHubReadyFrame struct {
		Type             string `json:"type"`
		SessionID        string `json:"session_id"`
		DeviceID         string `json:"device_id"`
		AccountID        string `json:"account_id"`
		Replica          string `json:"replica"`
		MaxStreams       int    `json:"max_streams"`
		MaxBodyBytes     int64  `json:"max_body_bytes"`
		KeepAliveSeconds int    `json:"keepalive_seconds"`
	}

	t.Run("exact_tun_hub_challenge_auth_ready_and_bidirectional_yamux", func(t *testing.T) {
		dev, priv := newTestDevice(t, "dev_tun_hub_interop", "acc_acme", false)
		verifier := devices.NewVerifier(devices.NewMemoryDeviceLookup(dev), nil)
		const (
			hubServerName = "hugo.localtest.me"
			wantSessionID = "ts_hub_interop_01"
			wantReplica   = "hub-replica-7"
		)

		var (
			seenUpgradeVersion  atomic.Value
			seenUpgradePlatform atomic.Value
			seenAuthFrame       atomic.Value
			seenAuthMsgType     atomic.Int32
		)
		hubDone := make(chan error, 1)
		syncEchoDone := make(chan error, 1)

		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			seenUpgradeVersion.Store(r.Header.Get(tunnelclient.HeaderClientVersion))
			seenUpgradePlatform.Store(r.Header.Get(tunnelclient.HeaderClientPlatform))

			ws, err := websocket.Accept(w, r, &websocket.AcceptOptions{
				Subprotocols:       []string{tunnelclient.Subprotocol},
				InsecureSkipVerify: true,
			})
			if err != nil {
				hubDone <- fmt.Errorf("websocket.Accept: %w", err)
				return
			}
			defer func() { _ = ws.CloseNow() }()

			ctx := r.Context()
			nonce, err := devices.GenerateNonce()
			if err != nil {
				hubDone <- fmt.Errorf("GenerateNonce: %w", err)
				return
			}

			// Step 1: Exact TUN-HUB ChallengeFrame as Text JSON.
			chBytes, _ := json.Marshal(tunHubChallengeFrame{
				Type:       "challenge",
				Protocol:   tunnelclient.Subprotocol,
				Nonce:      base64.StdEncoding.EncodeToString(nonce),
				ServerName: hubServerName,
			})
			if err := ws.Write(ctx, websocket.MessageText, chBytes); err != nil {
				hubDone <- fmt.Errorf("write challenge: %w", err)
				return
			}

			// Step 2: Read client's AuthFrame and enforce TUN-HUB's exact checks.
			msgType, rawAuth, err := ws.Read(ctx)
			if err != nil {
				hubDone <- fmt.Errorf("read auth: %w", err)
				return
			}
			seenAuthMsgType.Store(int32(msgType))

			var auth tunHubAuthFrame
			if err := json.Unmarshal(rawAuth, &auth); err != nil {
				_ = ws.Close(tunnelclient.CloseCodeUnauthorized, devices.CodeInvalidSignature)
				hubDone <- fmt.Errorf("unmarshal auth: %w", err)
				return
			}
			if strings.TrimSpace(auth.Type) != "auth" {
				_ = ws.Close(tunnelclient.CloseCodeUnauthorized, devices.CodeInvalidSignature)
				hubDone <- fmt.Errorf("auth.Type = %q, want %q", auth.Type, "auth")
				return
			}
			seenAuthFrame.Store(auth)

			sigBytes, err := base64.StdEncoding.DecodeString(strings.TrimSpace(auth.Signature))
			if err != nil {
				_ = ws.Close(tunnelclient.CloseCodeUnauthorized, devices.CodeInvalidSignature)
				hubDone <- fmt.Errorf("decode signature: %w", err)
				return
			}
			verified, err := verifier.Verify(ctx, nonce, strings.TrimSpace(auth.DeviceID), hubServerName, sigBytes)
			if err != nil {
				_ = ws.Close(tunnelclient.CloseCodeUnauthorized, devices.ChallengeReasonCode(err))
				hubDone <- fmt.Errorf("verifier.Verify: %w", err)
				return
			}

			// Step 3: Exact TUN-HUB ReadyFrame (NO `ok` field!) as Text JSON.
			readyBytes, _ := json.Marshal(tunHubReadyFrame{
				Type:             "ready",
				SessionID:        wantSessionID,
				DeviceID:         verified.DeviceID,
				AccountID:        verified.AccountID,
				Replica:          wantReplica,
				MaxStreams:       tunnelclient.DefaultMaxConcurrentStreams,
				MaxBodyBytes:     tunnelclient.DefaultMaxBodyBytes,
				KeepAliveSeconds: int(tunnelclient.DefaultKeepAliveInterval / time.Second),
			})
			if err := ws.Write(ctx, websocket.MessageText, readyBytes); err != nil {
				hubDone <- fmt.Errorf("write ready: %w", err)
				return
			}

			// Step 4: Switch to yamux.Client over websocket.NetConn Binary frames,
			// matching internal/tunnel/hub/hub.go exactly.
			ws.SetReadLimit(-1)
			netConn := websocket.NetConn(ctx, ws, websocket.MessageBinary)
			ycfg := yamux.DefaultConfig()
			ycfg.EnableKeepAlive = true
			ycfg.KeepAliveInterval = 20 * time.Second
			ycfg.LogOutput = io.Discard
			ymx, err := yamux.Client(netConn, ycfg)
			if err != nil {
				hubDone <- fmt.Errorf("yamux.Client: %w", err)
				return
			}
			defer func() { _ = ymx.Close() }()

			// Accept one bot-initiated sync stream concurrently (matching hub.serveSession).
			go func() {
				st, aerr := ymx.AcceptStream()
				if aerr != nil {
					syncEchoDone <- fmt.Errorf("AcceptStream: %w", aerr)
					return
				}
				defer func() { _ = st.Close() }()
				buf := make([]byte, 16)
				n, rerr := st.Read(buf)
				if rerr != nil {
					syncEchoDone <- fmt.Errorf("sync stream read: %w", rerr)
					return
				}
				if _, werr := st.Write([]byte("ack:" + string(buf[:n]))); werr != nil {
					syncEchoDone <- fmt.Errorf("sync stream write: %w", werr)
					return
				}
				syncEchoDone <- nil
			}()

			// Forward an HTTP/1.1 request over a hub-opened yamux stream.
			hs := &hubSession{
				Session:    ymx,
				WS:         ws,
				DeviceID:   verified.DeviceID,
				ServerName: hubServerName,
			}
			req, _ := http.NewRequest(http.MethodGet, "http://hugod.tunnel/api/v1/bots/atlas", nil)
			req.Header.Set(tunnelclient.HeaderActor, "user_owner")
			req.Header.Set(tunnelclient.HeaderScopes, "bots:read")
			req.Header.Set(tunnelclient.HeaderAccount, verified.AccountID)
			resp, body := hs.doHTTP(t, req)
			if resp.StatusCode != http.StatusOK {
				hubDone <- fmt.Errorf("GET /api/v1/bots/atlas status=%d body=%s", resp.StatusCode, string(body))
				return
			}
			if string(body) != wantSessionID+"|"+wantReplica+"|"+verified.AccountID {
				hubDone <- fmt.Errorf("unexpected body %q", string(body))
				return
			}
			hubDone <- nil
			<-ctx.Done()
		}))
		t.Cleanup(srv.Close)

		localHandler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			info, ok := tunnelclient.SessionFromContext(r.Context())
			if !ok {
				http.Error(w, "missing session info", http.StatusInternalServerError)
				return
			}
			w.WriteHeader(http.StatusOK)
			_, _ = fmt.Fprintf(w, "%s|%s|%s", info.SessionID, info.Replica, info.AccountID)
		})

		botStreamAck := make(chan string, 1)
		cli, err := tunnelclient.New(tunnelclient.Config{
			URL:          srv.URL,
			DeviceID:     dev.ID,
			AccountID:    dev.AccountID,
			BotIDs:       []string{"bot_atlas"},
			PrivateKey:   priv,
			LocalHandler: localHandler,
			OnConnected: func(_ context.Context, sess *tunnelclient.Session) {
				st, oerr := sess.OpenStream()
				if oerr != nil {
					botStreamAck <- "open_err:" + oerr.Error()
					return
				}
				defer func() { _ = st.Close() }()
				if _, werr := st.Write([]byte("sync-ping")); werr != nil {
					botStreamAck <- "write_err:" + werr.Error()
					return
				}
				reply, rerr := io.ReadAll(st)
				if rerr != nil {
					botStreamAck <- "read_err:" + rerr.Error()
					return
				}
				botStreamAck <- string(reply)
			},
		})
		if err != nil {
			t.Fatalf("client.New: %v", err)
		}

		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		runDone := make(chan error, 1)
		go func() { runDone <- cli.Run(ctx) }()

		select {
		case err := <-hubDone:
			if err != nil {
				t.Fatalf("TUN-HUB interop handshake/HTTP failed: %v", err)
			}
		case <-time.After(10 * time.Second):
			t.Fatal("timed out waiting for TUN-HUB interop session")
		}

		select {
		case err := <-syncEchoDone:
			if err != nil {
				t.Fatalf("hub sync stream accept failed: %v", err)
			}
		case <-time.After(5 * time.Second):
			t.Fatal("timed out waiting for hub to accept bot-initiated yamux stream")
		}

		select {
		case ack := <-botStreamAck:
			if ack != "ack:sync-ping" {
				t.Fatalf("bot-initiated yamux stream reply = %q, want %q", ack, "ack:sync-ping")
			}
		case <-time.After(5 * time.Second):
			t.Fatal("timed out waiting for bot-initiated yamux stream reply")
		}

		// Verify upgrade headers, AuthFrame text frame type, fields, and client Status.
		if got, _ := seenUpgradePlatform.Load().(string); got != tunnelclient.DefaultClientPlatform {
			t.Fatalf("upgrade %s = %q, want %q", tunnelclient.HeaderClientPlatform, got, tunnelclient.DefaultClientPlatform)
		}
		if got, _ := seenUpgradeVersion.Load().(string); got != buildinfo.FullVersion() {
			t.Fatalf("upgrade %s = %q, want %q", tunnelclient.HeaderClientVersion, got, buildinfo.FullVersion())
		}
		if websocket.MessageType(seenAuthMsgType.Load()) != websocket.MessageText {
			t.Fatalf("auth frame WS MessageType = %v, want MessageText", websocket.MessageType(seenAuthMsgType.Load()))
		}
		auth, ok := seenAuthFrame.Load().(tunHubAuthFrame)
		if !ok {
			t.Fatal("missing captured AuthFrame")
		}
		if auth.Type != "auth" || auth.DeviceID != dev.ID || auth.Platform != tunnelclient.DefaultClientPlatform || auth.Version != buildinfo.FullVersion() {
			t.Fatalf("captured AuthFrame = %+v, want type=auth device=%s platform=%s version=%s",
				auth, dev.ID, tunnelclient.DefaultClientPlatform, buildinfo.FullVersion())
		}
		if len(auth.BotIDs) != 1 || auth.BotIDs[0] != "bot_atlas" {
			t.Fatalf("captured AuthFrame.BotIDs = %v, want [bot_atlas]", auth.BotIDs)
		}
		st := cli.Status()
		if st.State != tunnelclient.StateConnected || st.SessionID != wantSessionID || st.AccountID != dev.AccountID {
			t.Fatalf("Status() = %+v, want State=connected SessionID=%s AccountID=%s", st, wantSessionID, dev.AccountID)
		}

		cancel()
		<-runDone
	})

	t.Run("tun_hub_ws_close_4401_device_revoked_halts_reconnect", func(t *testing.T) {
		dev, priv := newTestDevice(t, "dev_hub_revoked_4401", "acc_acme", true)
		verifier := devices.NewVerifier(devices.NewMemoryDeviceLookup(dev), nil)
		var attempts atomic.Int32

		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			attempts.Add(1)
			ws, err := websocket.Accept(w, r, &websocket.AcceptOptions{
				Subprotocols:       []string{tunnelclient.Subprotocol},
				InsecureSkipVerify: true,
			})
			if err != nil {
				return
			}
			defer func() { _ = ws.CloseNow() }()

			ctx := r.Context()
			nonce, _ := devices.GenerateNonce()
			chBytes, _ := json.Marshal(tunHubChallengeFrame{
				Type:       "challenge",
				Protocol:   tunnelclient.Subprotocol,
				Nonce:      base64.StdEncoding.EncodeToString(nonce),
				ServerName: "hugo.localtest.me",
			})
			_ = ws.Write(ctx, websocket.MessageText, chBytes)

			_, rawAuth, err := ws.Read(ctx)
			if err != nil {
				return
			}
			var auth tunHubAuthFrame
			_ = json.Unmarshal(rawAuth, &auth)
			sig, _ := base64.StdEncoding.DecodeString(auth.Signature)
			_, verr := verifier.Verify(ctx, nonce, auth.DeviceID, "hugo.localtest.me", sig)
			reason := devices.ChallengeReasonCode(verr)
			_ = ws.Close(tunnelclient.CloseCodeUnauthorized, reason)
		}))
		t.Cleanup(srv.Close)

		cli, err := tunnelclient.New(tunnelclient.Config{
			URL:          srv.URL,
			DeviceID:     dev.ID,
			PrivateKey:   priv,
			LocalHandler: http.NewServeMux(),
			BackoffMin:   5 * time.Millisecond,
			BackoffMax:   10 * time.Millisecond,
		})
		if err != nil {
			t.Fatalf("client.New: %v", err)
		}
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()

		err = cli.Run(ctx)
		var revErr *tunnelclient.RevokedError
		if !errors.As(err, &revErr) {
			t.Fatalf("Run() error = %v (%T), want *RevokedError", err, err)
		}
		if revErr.CloseCode != tunnelclient.CloseCodeUnauthorized || revErr.Reason != devices.CodeDeviceRevoked {
			t.Fatalf("RevokedError = %+v, want close=4401 reason=device_revoked", revErr)
		}
		if got := attempts.Load(); got != 1 {
			t.Fatalf("dial attempts = %d, want 1 (no reconnect after 4401 device_revoked)", got)
		}
	})

	t.Run("handshake_result_accept_and_reject_matrix", func(t *testing.T) {
		cases := []struct {
			name          string
			challengeJSON string
			resultJSON    string
			wantRevoked   bool
			wantConnected bool
		}{
			{
				name:          "error_frame_device_revoked_halts",
				resultJSON:    `{"type":"error","code":"device_revoked","reason":"revoked_by_admin"}`,
				wantRevoked:   true,
				wantConnected: false,
			},
			{
				name:          "error_frame_transient_rejected",
				resultJSON:    `{"type":"error","code":"invalid_signature","reason":"bad_sig"}`,
				wantRevoked:   false,
				wantConnected: false,
			},
			{
				name:          "ready_frame_with_explicit_ok_false_rejected",
				resultJSON:    `{"type":"ready","ok":false,"session_id":"ts_1"}`,
				wantRevoked:   false,
				wantConnected: false,
			},
			{
				name:          "ready_frame_mismatched_device_id_rejected",
				resultJSON:    `{"type":"ready","session_id":"ts_1","device_id":"dev_wrong","account_id":"acc_acme"}`,
				wantRevoked:   false,
				wantConnected: false,
			},
			{
				name:          "empty_json_object_rejected",
				resultJSON:    `{}`,
				wantRevoked:   false,
				wantConnected: false,
			},
			{
				name:          "unexpected_challenge_frame_type_rejected",
				challengeJSON: `{"type":"error","protocol":"hugo.tunnel.v1","nonce":"AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA=","server_name":"hugo.localtest.me"}`,
				wantRevoked:   false,
				wantConnected: false,
			},
			{
				name:          "legacy_ok_true_still_accepted",
				resultJSON:    `{"ok":true,"account_id":"acc_acme","session_id":"sess_legacy","replica":"rep-legacy"}`,
				wantRevoked:   false,
				wantConnected: true,
			},
		}

		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				dev, priv := newTestDevice(t, "dev_matrix_"+tc.name, "acc_acme", false)
				var attempts atomic.Int32
				connectedCh := make(chan struct{}, 1)

				srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					attempts.Add(1)
					ws, err := websocket.Accept(w, r, &websocket.AcceptOptions{
						Subprotocols:       []string{tunnelclient.Subprotocol},
						InsecureSkipVerify: true,
					})
					if err != nil {
						return
					}
					defer func() { _ = ws.CloseNow() }()

					ctx := r.Context()
					if tc.challengeJSON != "" {
						_ = ws.Write(ctx, websocket.MessageText, []byte(tc.challengeJSON))
						<-ctx.Done()
						return
					}
					nonce, _ := devices.GenerateNonce()
					chBytes, _ := json.Marshal(tunHubChallengeFrame{
						Type:       "challenge",
						Protocol:   tunnelclient.Subprotocol,
						Nonce:      base64.StdEncoding.EncodeToString(nonce),
						ServerName: "hugo.localtest.me",
					})
					if err := ws.Write(ctx, websocket.MessageText, chBytes); err != nil {
						return
					}
					if _, _, err := ws.Read(ctx); err != nil {
						return
					}
					if err := ws.Write(ctx, websocket.MessageText, []byte(tc.resultJSON)); err != nil {
						return
					}
					if tc.wantConnected {
						netConn := websocket.NetConn(ctx, ws, websocket.MessageBinary)
						ycfg := yamux.DefaultConfig()
						ycfg.EnableKeepAlive = false
						ycfg.LogOutput = io.Discard
						ymx, err := yamux.Client(netConn, ycfg)
						if err == nil {
							defer func() { _ = ymx.Close() }()
							<-ctx.Done()
						}
					} else {
						<-ctx.Done()
					}
				}))
				t.Cleanup(srv.Close)

				cli, err := tunnelclient.New(tunnelclient.Config{
					URL:          srv.URL,
					DeviceID:     dev.ID,
					AccountID:    dev.AccountID,
					PrivateKey:   priv,
					LocalHandler: http.NewServeMux(),
					BackoffMin:   10 * time.Millisecond,
					BackoffMax:   20 * time.Millisecond,
					OnConnected: func(_ context.Context, _ *tunnelclient.Session) {
						select {
						case connectedCh <- struct{}{}:
						default:
						}
					},
				})
				if err != nil {
					t.Fatalf("client.New: %v", err)
				}

				if tc.wantRevoked {
					ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
					defer cancel()
					runErr := cli.Run(ctx)
					var revErr *tunnelclient.RevokedError
					if !errors.As(runErr, &revErr) {
						t.Fatalf("Run() error = %v, want *RevokedError", runErr)
					}
					if got := attempts.Load(); got != 1 {
						t.Fatalf("attempts = %d, want 1", got)
					}
					return
				}

				if tc.wantConnected {
					ctx, cancel := context.WithCancel(context.Background())
					defer cancel()
					runDone := make(chan error, 1)
					go func() { runDone <- cli.Run(ctx) }()
					select {
					case <-connectedCh:
					case <-time.After(5 * time.Second):
						t.Fatal("timed out waiting for legacy {ok:true} connection")
					}
					cancel()
					<-runDone
					return
				}

				ctx, cancel := context.WithTimeout(context.Background(), 150*time.Millisecond)
				defer cancel()
				_ = cli.Run(ctx)
				select {
				case <-connectedCh:
					t.Fatalf("frame %s should have been rejected, not connected", tc.name)
				default:
				}
				if attempts.Load() < 2 {
					t.Fatalf("expected transient handshake rejection to retry; attempts = %d", attempts.Load())
				}
			})
		}
	})
}
