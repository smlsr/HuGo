package e2b_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/hugo-ai/hugo/api/gen"
	"github.com/hugo-ai/hugo/cmd/hugo-fakes/providers"
	"github.com/hugo-ai/hugo/internal/boxproto"
	"github.com/hugo-ai/hugo/internal/computer/e2b"
	"github.com/hugo-ai/hugo/internal/computer/lifecycle"
	"github.com/hugo-ai/hugo/internal/store/computers"
	"github.com/hugo-ai/hugo/internal/telemetry"
	"github.com/hugo-ai/hugo/pkg/ports"
	"github.com/hugo-ai/hugo/pkg/ports/computer/conformance"
	computerfake "github.com/hugo-ai/hugo/pkg/ports/computer/fake"
	"github.com/hugo-ai/hugo/pkg/ports/core/fakes"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/sdk/trace/tracetest"
)

// boxdMemoryRuntime wraps providers.MemoryRuntime and runs a real in-process
// boxproto.Server per container on 127.0.0.1:0 backed by a persistent fake.Box.
// That lets the E2B conformance suite exercise the real hugo-fakes E2B HTTP
// double AND the real hugo-boxd WebSocket + Ed25519 + yamux + JSON-RPC transport
// with zero Docker daemon dependency.
type boxdMemoryRuntime struct {
	*providers.MemoryRuntime
	mu    sync.Mutex
	boxes map[string]*boxInstance
}

type boxInstance struct {
	box    *computerfake.Box
	server *boxproto.Server
	http   *httptest.Server
	port   int
	token  string
	paused atomic.Bool
}

func newBoxdMemoryRuntime(t *testing.T) *boxdMemoryRuntime {
	t.Helper()
	rt := &boxdMemoryRuntime{
		MemoryRuntime: providers.NewMemoryRuntime(),
		boxes:         make(map[string]*boxInstance),
	}
	t.Cleanup(func() {
		rt.mu.Lock()
		defer rt.mu.Unlock()
		for id, inst := range rt.boxes {
			_ = inst.server.Close()
			inst.http.Close()
			delete(rt.boxes, id)
		}
	})
	return rt
}

func (r *boxdMemoryRuntime) CreateAndStart(ctx context.Context, spec providers.ContainerSpec) (providers.ContainerInfo, error) {
	info, err := r.MemoryRuntime.CreateAndStart(ctx, spec)
	if err != nil {
		return providers.ContainerInfo{}, err
	}

	token := strings.TrimSpace(spec.Env[providers.EnvBoxToken])
	if token == "" {
		token = "default-test-box-token"
	}

	box := computerfake.NewBox()
	srv, err := boxproto.NewServer(boxproto.ServerConfig{
		Token: token,
	})
	if err != nil {
		_ = r.MemoryRuntime.Remove(context.Background(), info.ID)
		return providers.ContainerInfo{}, err
	}

	inst := &boxInstance{
		box:    box,
		server: srv,
		token:  token,
	}
	registerFakeBoxHandlers(srv, box, &inst.paused)

	ts := httptest.NewServer(srv.Handler())
	_, portStr, err := net.SplitHostPort(ts.Listener.Addr().String())
	if err != nil {
		_ = srv.Close()
		ts.Close()
		_ = r.MemoryRuntime.Remove(context.Background(), info.ID)
		return providers.ContainerInfo{}, err
	}
	var port int
	_, _ = fmt.Sscanf(portStr, "%d", &port)
	inst.http = ts
	inst.port = port

	r.mu.Lock()
	r.boxes[info.ID] = inst
	r.mu.Unlock()

	info.HostPort = port
	return info, nil
}

func (r *boxdMemoryRuntime) Inspect(ctx context.Context, id string) (providers.ContainerInfo, error) {
	info, err := r.MemoryRuntime.Inspect(ctx, id)
	if err != nil {
		return providers.ContainerInfo{}, err
	}
	r.mu.Lock()
	if inst, ok := r.boxes[id]; ok {
		info.HostPort = inst.port
	}
	r.mu.Unlock()
	return info, nil
}

func (r *boxdMemoryRuntime) Pause(ctx context.Context, id string) error {
	if err := r.MemoryRuntime.Pause(ctx, id); err != nil {
		return err
	}
	r.mu.Lock()
	if inst, ok := r.boxes[id]; ok {
		inst.paused.Store(true)
	}
	r.mu.Unlock()
	return nil
}

func (r *boxdMemoryRuntime) Unpause(ctx context.Context, id string) error {
	if err := r.MemoryRuntime.Unpause(ctx, id); err != nil {
		return err
	}
	r.mu.Lock()
	if inst, ok := r.boxes[id]; ok {
		inst.paused.Store(false)
	}
	r.mu.Unlock()
	return nil
}

func (r *boxdMemoryRuntime) Remove(ctx context.Context, id string) error {
	r.mu.Lock()
	inst, ok := r.boxes[id]
	if ok {
		delete(r.boxes, id)
	}
	r.mu.Unlock()
	if ok {
		_ = inst.server.Close()
		inst.http.Close()
	}
	return r.MemoryRuntime.Remove(ctx, id)
}

func registerFakeBoxHandlers(srv *boxproto.Server, box *computerfake.Box, paused *atomic.Bool) {
	ensureRunning := func() error {
		if paused.Load() {
			return ports.ErrComputerNotRunning
		}
		return nil
	}

	srv.RegisterStream(ports.BoxMethodExec, func(ctx context.Context, params json.RawMessage, send boxproto.StreamSender) (any, error) {
		if err := ensureRunning(); err != nil {
			return nil, err
		}
		var req ports.ExecRequest
		if err := json.Unmarshal(params, &req); err != nil {
			return nil, err
		}
		ch := make(chan ports.ExecChunk, 32)
		var sendErr error
		done := make(chan struct{})
		go func() {
			defer close(done)
			for chunk := range ch {
				if sendErr == nil {
					sendErr = send.SendNotification("exec.chunk", chunk)
				}
			}
		}()
		res, err := box.Exec(ctx, req, ch)
		<-done
		if err != nil {
			return nil, err
		}
		if sendErr != nil {
			return nil, sendErr
		}
		return res, nil
	})

	srv.RegisterUnary(ports.BoxMethodFilesRead, func(ctx context.Context, params json.RawMessage) (any, error) {
		if err := ensureRunning(); err != nil {
			return nil, err
		}
		var req ports.FileReadRequest
		if err := json.Unmarshal(params, &req); err != nil {
			return nil, err
		}
		return box.Files().Read(ctx, req)
	})

	srv.RegisterUnary(ports.BoxMethodFilesWrite, func(ctx context.Context, params json.RawMessage) (any, error) {
		if err := ensureRunning(); err != nil {
			return nil, err
		}
		var req ports.FileWriteRequest
		if err := json.Unmarshal(params, &req); err != nil {
			return nil, err
		}
		return box.Files().Write(ctx, req)
	})

	srv.RegisterUnary(ports.BoxMethodFilesList, func(ctx context.Context, params json.RawMessage) (any, error) {
		if err := ensureRunning(); err != nil {
			return nil, err
		}
		var req ports.FileListRequest
		if err := json.Unmarshal(params, &req); err != nil {
			return nil, err
		}
		return box.Files().List(ctx, req)
	})

	srv.RegisterUnary(ports.BoxMethodFilesStat, func(ctx context.Context, params json.RawMessage) (any, error) {
		if err := ensureRunning(); err != nil {
			return nil, err
		}
		var req ports.FileStatRequest
		if err := json.Unmarshal(params, &req); err != nil {
			return nil, err
		}
		return box.Files().Stat(ctx, req)
	})

	srv.RegisterUnary(ports.BoxMethodFilesDelete, func(ctx context.Context, params json.RawMessage) (any, error) {
		if err := ensureRunning(); err != nil {
			return nil, err
		}
		var req ports.FileDeleteRequest
		if err := json.Unmarshal(params, &req); err != nil {
			return nil, err
		}
		return box.Files().Delete(ctx, req)
	})
}

func mountFakeProvidersServer(t *testing.T, rt providers.ContainerRuntime, mw func(http.Handler) http.Handler) *httptest.Server {
	t.Helper()
	mux := http.NewServeMux()
	h := providers.NewHandler(rt)
	if mw != nil {
		h = mw(h)
	}
	wrapped := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		r2 := r.Clone(r.Context())
		trimmed := strings.TrimPrefix(r.URL.Path, "/fake/providers")
		if trimmed == "" {
			trimmed = "/"
		}
		r2.URL.Path = trimmed
		h.ServeHTTP(w, r2)
	})
	mux.Handle("/fake/providers", wrapped)
	mux.Handle("/fake/providers/", wrapped)
	ts := httptest.NewServer(mux)
	t.Cleanup(ts.Close)
	return ts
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

// TestAC1_ConformanceSuiteAgainstE2BDouble verifies AC-1:
// Given the conformance suite, when it runs against the E2B sandboxes provider
// and its hugo-fakes double, then create, exec, stop (pause), start (resume),
// persistence and destroy all pass.
func TestAC1_ConformanceSuiteAgainstE2BDouble(t *testing.T) {
	t.Run("provider_conformance_suite_with_real_boxproto_transport", func(t *testing.T) {
		rt := newBoxdMemoryRuntime(t)
		ts := mountFakeProvidersServer(t, rt, nil)

		prov, err := e2b.New(e2b.Config{
			APIKey:     "e2b_test_key_conformance",
			BaseURL:    ts.URL + "/fake/providers/e2b",
			TemplateID: "hugo-computer",
			HTTPClient: ts.Client(),
		})
		if err != nil {
			t.Fatalf("e2b.New: %v", err)
		}

		desc := prov.Describe()
		if desc.ID != e2b.ProviderID || !desc.Capabilities.Pause || !desc.Capabilities.PersistentDisk ||
			!desc.Capabilities.BillsWhileRunning || !desc.Capabilities.Desktop {
			t.Fatalf("unexpected Describe(): %+v", desc)
		}

		const boxToken = "e2b-conformance-box-token"
		pinStore := boxproto.NewMemoryPinStore()
		var openClients []*boxproto.Client
		t.Cleanup(func() {
			for _, c := range openClients {
				_ = c.Close()
			}
		})

		spec := ports.Spec{
			ComputerID: "comp-e2b-conformance-01",
			BotID:      "bot-atlas",
			Size:       ports.ComputerSizeStandard,
			Region:     "us-east",
			Image:      "registry.hugo.example/computer:test",
			BoxToken:   boxToken,
			Timezone:   "UTC",
			Locale:     "en_US.UTF-8",
			Labels: map[string]string{
				"hugo.managed": "true",
				"account_id":   "acct-acme",
				"bot":          "atlas",
			},
		}

		conformance.Run(t, conformance.Suite{
			Provider: prov,
			Spec:     &spec,
			Dial: func(ctx context.Context, ref ports.Ref, ep ports.Endpoint) (ports.Box, error) {
				client, err := boxproto.Dial(ctx, boxproto.ClientConfig{
					ComputerID: spec.ComputerID,
					Endpoint:   ep,
					Token:      boxToken,
					PinStore:   pinStore,
				})
				if err != nil {
					return nil, err
				}
				openClients = append(openClients, client)
				return client, nil
			},
		})
	})

	t.Run("list_metadata_filtering_and_refresh_timeout", func(t *testing.T) {
		mem := providers.NewMemoryRuntime()
		ts := mountFakeProvidersServer(t, mem, nil)

		prov, err := e2b.New(e2b.Config{
			APIKey:     "e2b_test_key_list",
			BaseURL:    ts.URL + "/fake/providers/e2b",
			HTTPClient: ts.Client(),
		})
		if err != nil {
			t.Fatalf("e2b.New: %v", err)
		}

		ctx := context.Background()
		ref1, err := prov.Create(ctx, ports.Spec{
			ComputerID: "comp-list-1",
			Size:       ports.ComputerSizeSmall,
			Labels: map[string]string{
				"hugo.managed": "true",
				"account_id":   "acct-acme",
			},
		})
		if err != nil {
			t.Fatalf("Create 1: %v", err)
		}
		ref2, err := prov.Create(ctx, ports.Spec{
			ComputerID: "comp-list-2",
			Size:       ports.ComputerSizeLarge,
			Labels: map[string]string{
				"hugo.managed": "true",
				"account_id":   "acct-globex",
			},
		})
		if err != nil {
			t.Fatalf("Create 2: %v", err)
		}
		t.Cleanup(func() {
			_ = prov.Destroy(context.Background(), *ref1)
			_ = prov.Destroy(context.Background(), *ref2)
		})

		acmeList, err := prov.List(ctx, map[string]string{
			"hugo.managed": "true",
			"account_id":   "acct-acme",
		})
		if err != nil {
			t.Fatalf("List(acme): %v", err)
		}
		if len(acmeList) != 1 || acmeList[0].Ref.ProviderRef != ref1.ProviderRef || acmeList[0].State != ports.StateRunning {
			t.Fatalf("List(acme) = %+v, want single sandbox %s", acmeList, ref1.ProviderRef)
		}

		allManaged, err := prov.List(ctx, map[string]string{"hugo.managed": "true"})
		if err != nil {
			t.Fatalf("List(all): %v", err)
		}
		if len(allManaged) != 2 {
			t.Fatalf("List(all) len = %d, want 2", len(allManaged))
		}

		if err := prov.RefreshTimeout(ctx, *ref1, 1800*time.Second); err != nil {
			t.Fatalf("RefreshTimeout(ref1): %v", err)
		}
		if err := prov.RefreshTimeout(ctx, ports.Ref{Provider: e2b.ProviderID, ProviderRef: "sbx_missing"}, time.Minute); !errors.Is(err, ports.ErrComputerNotFound) {
			t.Fatalf("RefreshTimeout(missing) = %v, want ErrComputerNotFound", err)
		}

		// Pausing ref1 causes Endpoint to return ErrComputerNotRunning and State to report StatePaused.
		if err := prov.Stop(ctx, *ref1); err != nil {
			t.Fatalf("Stop(ref1): %v", err)
		}
		if st, err := prov.State(ctx, *ref1); err != nil || st != ports.StatePaused {
			t.Fatalf("State(paused) = (%q, %v), want (paused, nil)", st, err)
		}
		if _, err := prov.Endpoint(ctx, *ref1); !errors.Is(err, ports.ErrComputerNotRunning) {
			t.Fatalf("Endpoint(paused) = %v, want ErrComputerNotRunning", err)
		}
	})

	t.Run("recorded_http_custom_template_headers_and_public_port_host_url", func(t *testing.T) {
		var (
			gotAPIKey string
			gotIdemp  string
			gotBody   map[string]any
		)
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			gotAPIKey = r.Header.Get("X-API-Key")
			switch {
			case r.Method == http.MethodPost && r.URL.Path == "/sandboxes":
				gotIdemp = r.Header.Get("Idempotency-Key")
				_ = json.NewDecoder(r.Body).Decode(&gotBody)
				w.Header().Set("Content-Type", "application/json")
				w.WriteHeader(http.StatusCreated)
				_, _ = w.Write([]byte(`{"sandboxID":"sbx_prod_001","templateID":"hugo-computer-large","state":"running","domain":"e2b.app"}`))
			case r.Method == http.MethodGet && r.URL.Path == "/sandboxes/sbx_prod_001":
				w.Header().Set("Content-Type", "application/json")
				_, _ = w.Write([]byte(`{"sandboxID":"sbx_prod_001","templateID":"hugo-computer-large","state":"running","domain":"e2b.app"}`))
			case r.Method == http.MethodGet && r.URL.Path == "/sandboxes/sbx_custom_fmt":
				w.Header().Set("Content-Type", "application/json")
				_, _ = w.Write([]byte(`{"sandboxID":"sbx_custom_fmt","state":"running","domain":"e2b.localtest.me","portHostFormat":"{port}-{sandboxID}.e2b.localtest.me"}`))
			default:
				http.NotFound(w, r)
			}
		}))
		t.Cleanup(srv.Close)

		secrets := fakes.NewMemorySecrets()
		_ = secrets.Put(context.Background(), "env:E2B_API_KEY", "e2b_live_from_secrets_ref")

		prov, err := e2b.New(e2b.Config{
			APIKeyRef: "env:E2B_API_KEY",
			Secrets:   secrets,
			BaseURL:   srv.URL,
			SizeTemplates: map[ports.ComputerSize]string{
				ports.ComputerSizeLarge: "hugo-computer-large",
			},
			Timeout:    2400 * time.Second,
			HTTPClient: srv.Client(),
		})
		if err != nil {
			t.Fatalf("e2b.New: %v", err)
		}

		ctx := e2b.WithIdempotencyKey(context.Background(), "req-idemp-42")
		ref, err := prov.Create(ctx, ports.Spec{
			ComputerID: "comp-prod-1",
			BotID:      "bot-atlas",
			Size:       ports.ComputerSizeLarge,
			Region:     "us-east",
			BoxToken:   "secret-box-tok-prod",
			Timezone:   "America/New_York",
			Locale:     "en_US.UTF-8",
			Labels:     map[string]string{"account_id": "acct-acme"},
		})
		if err != nil {
			t.Fatalf("Create: %v", err)
		}
		if ref.Provider != e2b.ProviderID || ref.ProviderRef != "sbx_prod_001" || ref.Region != "us-east" {
			t.Fatalf("unexpected ref: %+v", ref)
		}
		if gotAPIKey != "e2b_live_from_secrets_ref" {
			t.Fatalf("X-API-Key = %q, want resolved secret", gotAPIKey)
		}
		if gotIdemp != "req-idemp-42" {
			t.Fatalf("Idempotency-Key = %q, want req-idemp-42", gotIdemp)
		}
		if gotBody["templateID"] != "hugo-computer-large" {
			t.Fatalf("templateID = %v, want hugo-computer-large", gotBody["templateID"])
		}
		if int(gotBody["timeout"].(float64)) != 2400 {
			t.Fatalf("timeout = %v, want 2400", gotBody["timeout"])
		}
		envVars := gotBody["envVars"].(map[string]any)
		if envVars["HUGO_BOX_TOKEN"] != "secret-box-tok-prod" || envVars["TZ"] != "America/New_York" || envVars["LANG"] != "en_US.UTF-8" {
			t.Fatalf("unexpected envVars: %+v", envVars)
		}

		ep, err := prov.Endpoint(context.Background(), *ref)
		if err != nil {
			t.Fatalf("Endpoint(prod): %v", err)
		}
		if ep.URL != "wss://7718-sbx_prod_001.e2b.app/box" {
			t.Fatalf("Endpoint(prod).URL = %q, want wss://7718-sbx_prod_001.e2b.app/box", ep.URL)
		}

		epFmt, err := prov.Endpoint(context.Background(), ports.Ref{Provider: e2b.ProviderID, ProviderRef: "sbx_custom_fmt"})
		if err != nil {
			t.Fatalf("Endpoint(custom_fmt): %v", err)
		}
		if epFmt.URL != "wss://7718-sbx_custom_fmt.e2b.localtest.me/box" {
			t.Fatalf("Endpoint(custom_fmt).URL = %q, want wss://7718-sbx_custom_fmt.e2b.localtest.me/box", epFmt.URL)
		}
	})
}

// TestAC2_RateLimit429MapsToErrRateLimitedAndDefersIdleSleep verifies AC-2:
// Given a 429 from the API, when Create returns, then the error is
// e2b.ErrRateLimited (ports.ErrProviderRateLimited) with zero SDK-level retries,
// and idle sleep is deferred rather than failed when pause is rate-limited.
func TestAC2_RateLimit429MapsToErrRateLimitedAndDefersIdleSleep(t *testing.T) {
	t.Run("create_429_returns_err_rate_limited_without_retries_or_leaks", func(t *testing.T) {
		mem := providers.NewMemoryRuntime()
		var attempts atomic.Int64
		ts := mountFakeProvidersServer(t, mem, func(next http.Handler) http.Handler {
			return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				attempts.Add(1)
				next.ServeHTTP(w, r)
			})
		})

		prov, err := e2b.New(e2b.Config{
			APIKey:     "e2b_test_rate_limit",
			BaseURL:    ts.URL + "/fake/providers/e2b?ratelimit=1",
			HTTPClient: ts.Client(),
		})
		if err != nil {
			t.Fatalf("e2b.New: %v", err)
		}

		ref, err := prov.Create(context.Background(), ports.Spec{
			ComputerID: "comp-rl-1",
			Size:       ports.ComputerSizeStandard,
			BoxToken:   "secret-should-not-leak-rl",
		})
		if err == nil || ref != nil {
			t.Fatalf("expected 429 error and nil ref, got ref=%+v err=%v", ref, err)
		}
		if !errors.Is(err, e2b.ErrRateLimited) {
			t.Fatalf("Create 429 error = %v, want errors.Is(_, e2b.ErrRateLimited)", err)
		}
		if !errors.Is(err, ports.ErrProviderRateLimited) {
			t.Fatalf("Create 429 error = %v, want errors.Is(_, ports.ErrProviderRateLimited)", err)
		}
		var rle *e2b.RateLimitError
		if !errors.As(err, &rle) {
			t.Fatalf("expected *e2b.RateLimitError, got %T", err)
		}
		if rle.RetryAfter != time.Second {
			t.Fatalf("RetryAfter = %s, want 1s", rle.RetryAfter)
		}
		if got := attempts.Load(); got != 1 {
			t.Fatalf("HTTP attempts = %d, want exactly 1 (zero SDK-level retries)", got)
		}
		if mem.Count() != 0 {
			t.Fatalf("rate-limited Create leaked %d container(s)", mem.Count())
		}
	})

	t.Run("retry_after_http_date_body_fallback_and_overflow_clamp", func(t *testing.T) {
		now := time.Date(2026, 12, 12, 15, 0, 0, 0, time.UTC)
		clock := computerfake.NewClock(now)

		cases := []struct {
			name      string
			header    string
			body      string
			wantDelay time.Duration
		}{
			{
				name:      "http_date",
				header:    now.Add(45 * time.Second).Format(http.TimeFormat),
				body:      `{"code":429,"message":"slow down"}`,
				wantDelay: 45 * time.Second,
			},
			{
				name:      "json_body_fallback",
				header:    "",
				body:      `{"code":429,"message":"rate limit","retryAfter":12}`,
				wantDelay: 12 * time.Second,
			},
			{
				name:      "overflow_clamped",
				header:    "99999999999",
				body:      `{"code":429,"message":"huge retry"}`,
				wantDelay: 24 * time.Hour,
			},
		}

		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
					if tc.header != "" {
						w.Header().Set("Retry-After", tc.header)
					}
					w.Header().Set("Content-Type", "application/json")
					w.WriteHeader(http.StatusTooManyRequests)
					_, _ = w.Write([]byte(tc.body))
				}))
				t.Cleanup(srv.Close)

				prov, err := e2b.New(e2b.Config{
					BaseURL:    srv.URL,
					Clock:      clock,
					HTTPClient: srv.Client(),
				})
				if err != nil {
					t.Fatalf("e2b.New: %v", err)
				}

				_, err = prov.Create(context.Background(), ports.Spec{ComputerID: "comp-ra-" + tc.name})
				var rle *e2b.RateLimitError
				if !errors.Is(err, e2b.ErrRateLimited) || !errors.As(err, &rle) {
					t.Fatalf("err = %v, want *e2b.RateLimitError", err)
				}
				if rle.RetryAfter != tc.wantDelay {
					t.Fatalf("RetryAfter = %s, want %s", rle.RetryAfter, tc.wantDelay)
				}
			})
		}
	})

	t.Run("idle_sleep_is_deferred_not_failed_when_pause_returns_429", func(t *testing.T) {
		mem := providers.NewMemoryRuntime()
		var rateLimitPause atomic.Bool
		var pauseAttempts atomic.Int64

		ts := mountFakeProvidersServer(t, mem, func(next http.Handler) http.Handler {
			return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Method == http.MethodPost && strings.HasSuffix(r.URL.Path, "/pause") {
					pauseAttempts.Add(1)
					if rateLimitPause.Load() {
						w.Header().Set("Retry-After", "5")
						w.Header().Set("Content-Type", "application/json")
						w.WriteHeader(http.StatusTooManyRequests)
						_, _ = w.Write([]byte(`{"code":429,"message":"rate limit exceeded on pause","error":"rate_limit_exceeded","retryAfter":5}`))
						return
					}
				}
				next.ServeHTTP(w, r)
			})
		})

		clock := computerfake.NewClock(time.Date(2026, 12, 12, 10, 0, 0, 0, time.UTC))
		prov, err := e2b.New(e2b.Config{
			APIKey:     "e2b_idle_defer_key",
			BaseURL:    ts.URL + "/fake/providers/e2b",
			Clock:      clock,
			HTTPClient: ts.Client(),
		})
		if err != nil {
			t.Fatalf("e2b.New: %v", err)
		}

		ctx := ports.WithAccount(context.Background(), "acct-acme")
		ref, err := prov.Create(ctx, ports.Spec{
			ComputerID: "comp-e2b-idle-1",
			Size:       ports.ComputerSizeStandard,
			Labels: map[string]string{
				lifecycle.LabelManaged:    "true",
				lifecycle.LabelAccountID:  "acct-acme",
				lifecycle.LabelComputerID: "comp-e2b-idle-1",
			},
		})
		if err != nil {
			t.Fatalf("Create: %v", err)
		}
		t.Cleanup(func() { _ = prov.Destroy(context.Background(), *ref) })

		repo := fakes.NewMemoryRepo(func(c computers.Computer) string { return c.ID })
		now := clock.Now().UTC()
		refStr := ref.ProviderRef
		if err := repo.Put(ctx, computers.Computer{
			ID:           "comp-e2b-idle-1",
			AccountID:    "acct-acme",
			Name:         "Atlas E2B",
			Provider:     e2b.ProviderID,
			ProviderRef:  &refStr,
			Size:         string(ports.ComputerSizeStandard),
			State:        string(ports.StateRunning),
			Role:         "dedicated",
			AlwaysOn:     false,
			LastActiveAt: &now,
			CreatedAt:    now,
		}); err != nil {
			t.Fatalf("repo.Put: %v", err)
		}

		bus := fakes.NewMemoryBus(clock)
		sub, err := bus.Subscribe(context.Background(), lifecycle.EventTopicComputerState)
		if err != nil {
			t.Fatalf("bus.Subscribe: %v", err)
		}
		defer func() { _ = sub.Unsubscribe() }()

		mgr, err := lifecycle.NewManager(lifecycle.Config{
			Providers: []ports.Provider{prov},
			Repo:      repo,
			Bus:       bus,
			Clock:     clock,
		})
		if err != nil {
			t.Fatalf("lifecycle.NewManager: %v", err)
		}
		defer func() { _ = mgr.Close() }()

		// Wake arms the 15-minute idle timer (computer is already running).
		if _, err := mgr.Wake(ctx, "comp-e2b-idle-1"); err != nil {
			t.Fatalf("mgr.Wake: %v", err)
		}

		// Inject 429 on /pause and advance past IdleTimeout -> sleep MUST be deferred, NOT failed.
		rateLimitPause.Store(true)
		clock.Advance(lifecycle.DefaultIdleTimeout)

		deadline := time.Now().Add(2 * time.Second)
		for pauseAttempts.Load() < 1 && time.Now().Before(deadline) {
			time.Sleep(5 * time.Millisecond)
		}
		if got := pauseAttempts.Load(); got != 1 {
			t.Fatalf("pause attempts during 429 = %d, want exactly 1 (no SDK-level retry)", got)
		}

		// Wait briefly for the deferred timer to re-arm.
		rearmDeadline := time.Now().Add(2 * time.Second)
		for clock.PendingTimers() == 0 && time.Now().Before(rearmDeadline) {
			time.Sleep(5 * time.Millisecond)
		}
		if clock.PendingTimers() == 0 {
			t.Fatalf("expected idle timer to be re-armed (deferred) after 429, got 0 pending timers")
		}

		// Computer must remain running (never transitioned to StateError) and emit no error state event.
		select {
		case msg := <-sub.Messages():
			t.Fatalf("unexpected computer.state event on deferred 429 idle sleep: %s", string(msg.Payload))
		case <-time.After(30 * time.Millisecond):
		}
		if st, err := prov.State(ctx, *ref); err != nil || st != ports.StateRunning {
			t.Fatalf("provider.State after 429 pause = (%q, %v), want (running, nil)", st, err)
		}
		stored, err := repo.Get(ctx, "comp-e2b-idle-1")
		if err != nil {
			t.Fatalf("repo.Get: %v", err)
		}
		if stored.State != string(ports.StateRunning) {
			t.Fatalf("persisted computer state after 429 pause = %q, want running", stored.State)
		}

		// Clear the 429 and advance the deferred idle interval -> computer cleanly pauses now.
		rateLimitPause.Store(false)
		clock.Advance(lifecycle.DefaultIdleTimeout)

		select {
		case msg := <-sub.Messages():
			var env gen.EventEnvelope
			if err := json.Unmarshal(msg.Payload, &env); err != nil {
				t.Fatalf("unmarshal EventEnvelope: %v", err)
			}
			decoded, err := env.DecodeData()
			if err != nil {
				t.Fatalf("DecodeData: %v", err)
			}
			ev, ok := decoded.(*gen.ComputerStateEvent)
			if !ok {
				t.Fatalf("expected *gen.ComputerStateEvent, got %T", decoded)
			}
			if ev.State != string(ports.StatePaused) || ev.Reason != "idle_timeout" {
				t.Fatalf("unexpected deferred sleep event: %+v", ev)
			}
		case <-time.After(2 * time.Second):
			t.Fatalf("timed out waiting for deferred idle sleep computer.state event")
		}

		if st, err := prov.State(ctx, *ref); err != nil || st != ports.StatePaused {
			t.Fatalf("provider.State after deferred sleep = (%q, %v), want (paused, nil)", st, err)
		}
	})
}

// TestAC3_NFRsErrorsSecretHygieneAndStructuredLogs verifies AC-3 and NFR-1:
// clean input/error handling, zero secret leakage in errors/logs, no redirect
// replay, structured box.prov_e2b logs, OTel provider spans, and race safety.
func TestAC3_NFRsErrorsSecretHygieneAndStructuredLogs(t *testing.T) {
	t.Run("config_and_ref_validation", func(t *testing.T) {
		if _, err := e2b.New(e2b.Config{BaseURL: "ftp://bad-scheme.example"}); !errors.Is(err, ports.ErrInvalidInput) {
			t.Fatalf("invalid BaseURL scheme err = %v, want ErrInvalidInput", err)
		}
		if _, err := e2b.New(e2b.Config{BaseURL: "https://"}); !errors.Is(err, ports.ErrInvalidInput) {
			t.Fatalf("empty host BaseURL err = %v, want ErrInvalidInput", err)
		}
		if _, err := e2b.New(e2b.Config{APIKeyRef: "env:E2B_API_KEY"}); !errors.Is(err, ports.ErrInvalidInput) {
			t.Fatalf("APIKeyRef without Secrets err = %v, want ErrInvalidInput", err)
		}
		if _, err := e2b.New(e2b.Config{BoxPort: 70000}); !errors.Is(err, ports.ErrInvalidInput) {
			t.Fatalf("invalid BoxPort err = %v, want ErrInvalidInput", err)
		}
		if _, err := e2b.New(e2b.Config{Timeout: -time.Second}); !errors.Is(err, ports.ErrInvalidInput) {
			t.Fatalf("negative Timeout err = %v, want ErrInvalidInput", err)
		}

		prov, err := e2b.New(e2b.Config{BaseURL: "http://127.0.0.1:1"})
		if err != nil {
			t.Fatalf("e2b.New: %v", err)
		}
		ctx := context.Background()
		if _, err := prov.Create(ctx, ports.Spec{Size: "xxl"}); !errors.Is(err, ports.ErrInvalidInput) {
			t.Fatalf("invalid Size err = %v, want ErrInvalidInput", err)
		}
		for _, badRef := range []ports.Ref{
			{Provider: "fly", ProviderRef: "sbx_1"},
			{Provider: e2b.ProviderID, ProviderRef: ""},
			{Provider: e2b.ProviderID, ProviderRef: "../other"},
			{Provider: e2b.ProviderID, ProviderRef: "sbx/1"},
			{Provider: e2b.ProviderID, ProviderRef: "sbx?foo=bar"},
		} {
			if _, err := prov.State(ctx, badRef); !errors.Is(err, ports.ErrInvalidInput) {
				t.Fatalf("State(%+v) err = %v, want ErrInvalidInput", badRef, err)
			}
		}
	})

	t.Run("secret_redaction_auth_errors_no_redirects_and_otel_logs_spans", func(t *testing.T) {
		const (
			secretAPIKey   = "e2b_secret_api_key_99887766"
			secretBoxToken = "box_tok_secret_value_55443322"
		)

		var redirectTargetHits atomic.Int64
		redirectTarget := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			redirectTargetHits.Add(1)
			w.WriteHeader(http.StatusOK)
		}))
		t.Cleanup(redirectTarget.Close)

		mode := "auth401"
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			switch mode {
			case "auth401":
				w.Header().Set("Content-Type", "application/json")
				w.WriteHeader(http.StatusUnauthorized)
				_, _ = fmt.Fprintf(w, `{"code":401,"message":"invalid key %s for box %s"}`, secretAPIKey, secretBoxToken)
			case "redirect":
				http.Redirect(w, r, redirectTarget.URL+"/steal", http.StatusTemporaryRedirect)
			case "err503":
				w.Header().Set("Content-Type", "application/json")
				w.WriteHeader(http.StatusServiceUnavailable)
				_, _ = fmt.Fprintf(w, `{"code":503,"message":"backend down with %s"}`, secretAPIKey)
			case "notfound":
				w.Header().Set("Content-Type", "application/json")
				w.WriteHeader(http.StatusNotFound)
				_, _ = w.Write([]byte(`{"code":404,"message":"sandbox not found"}`))
			case "ok":
				w.Header().Set("Content-Type", "application/json")
				w.WriteHeader(http.StatusCreated)
				_, _ = w.Write([]byte(`{"sandboxID":"sbx_span_1","state":"running","domain":"127.0.0.1:7718","hostPort":7718}`))
			}
		}))
		t.Cleanup(srv.Close)

		spanExp := tracetest.NewInMemoryExporter()
		tp := sdktrace.NewTracerProvider(sdktrace.WithSyncer(spanExp))
		t.Cleanup(func() { _ = tp.Shutdown(context.Background()) })

		var logBuf syncBuffer
		logger := telemetry.NewLogger(
			"hugo-boxd",
			telemetry.WithLogOutput(&logBuf),
			telemetry.WithDisableOTelLogBridge(),
		)

		prov, err := e2b.New(e2b.Config{
			APIKey:         secretAPIKey,
			BaseURL:        srv.URL,
			HTTPClient:     srv.Client(),
			TracerProvider: tp,
			Logger:         logger,
		})
		if err != nil {
			t.Fatalf("e2b.New: %v", err)
		}

		ctx := ports.WithAccount(context.Background(), "acct-acme")

		// 1. 401 maps to ErrAuthFailed without leaking secrets.
		_, err = prov.Create(ctx, ports.Spec{
			ComputerID: "comp-sec-1",
			BotID:      "bot-atlas",
			BoxToken:   secretBoxToken,
			Labels:     map[string]string{"account_id": "acct-acme"},
		})
		if !errors.Is(err, e2b.ErrAuthFailed) {
			t.Fatalf("401 err = %v, want ErrAuthFailed", err)
		}
		if strings.Contains(err.Error(), secretAPIKey) || strings.Contains(err.Error(), secretBoxToken) {
			t.Fatalf("401 error leaked secret: %q", err.Error())
		}

		// 2. 307 redirect is NOT followed (zero hits to redirect target).
		mode = "redirect"
		_, err = prov.Create(ctx, ports.Spec{ComputerID: "comp-redir-1"})
		if !errors.Is(err, ports.ErrProviderUnavailable) {
			t.Fatalf("redirect err = %v, want ErrProviderUnavailable", err)
		}
		if redirectTargetHits.Load() != 0 {
			t.Fatalf("provider followed HTTP redirect (%d hits), risking credential leak/replay", redirectTargetHits.Load())
		}

		// 3. 503 maps to ErrProviderUnavailable without leaking secrets.
		mode = "err503"
		_, err = prov.Create(ctx, ports.Spec{ComputerID: "comp-503-1"})
		if !errors.Is(err, ports.ErrProviderUnavailable) {
			t.Fatalf("503 err = %v, want ErrProviderUnavailable", err)
		}
		if strings.Contains(err.Error(), secretAPIKey) {
			t.Fatalf("503 error leaked API key: %q", err.Error())
		}

		// 4. 404 on State returns StateGone, nil; 404 on Destroy is idempotent nil.
		mode = "notfound"
		if st, err := prov.State(ctx, ports.Ref{Provider: e2b.ProviderID, ProviderRef: "sbx_gone"}); err != nil || st != ports.StateGone {
			t.Fatalf("State(404) = (%q, %v), want (gone, nil)", st, err)
		}
		if err := prov.Destroy(ctx, ports.Ref{Provider: e2b.ProviderID, ProviderRef: "sbx_gone"}); err != nil {
			t.Fatalf("Destroy(404) = %v, want nil", err)
		}

		// 5. Successful Create emits structured box.prov_e2b log + e2b.create OTel span.
		mode = "ok"
		if _, err := prov.Create(ctx, ports.Spec{
			ComputerID: "comp-ok-1",
			BotID:      "bot-atlas",
			BoxToken:   secretBoxToken,
			Labels:     map[string]string{"account_id": "acct-acme"},
		}); err != nil {
			t.Fatalf("Create(ok): %v", err)
		}

		rawLogs := logBuf.String()
		if strings.Contains(rawLogs, secretAPIKey) || strings.Contains(rawLogs, secretBoxToken) {
			t.Fatalf("structured logs leaked secret material:\n%s", rawLogs)
		}
		var sawCreated bool
		for _, line := range strings.Split(strings.TrimSpace(rawLogs), "\n") {
			if strings.TrimSpace(line) == "" {
				continue
			}
			var rec map[string]any
			if err := json.Unmarshal([]byte(line), &rec); err != nil {
				t.Fatalf("invalid JSON log line %q: %v", line, err)
			}
			if rec["msg"] == "box.prov_e2b" {
				for _, f := range []string{"ts", "level", "service", "version", "commit", "trace_id", "span_id", "account_id", "bot_id", "run_id", "outcome"} {
					if _, ok := rec[f]; !ok {
						t.Fatalf("box.prov_e2b log missing required field %q: %s", f, line)
					}
				}
				if rec["outcome"] == "created" {
					sawCreated = true
				}
			}
		}
		if !sawCreated {
			t.Fatalf("expected box.prov_e2b log with outcome=created, got:\n%s", rawLogs)
		}

		spans := spanExp.GetSpans()
		var sawCreateSpan bool
		for _, s := range spans {
			if s.Name == "e2b.create" {
				sawCreateSpan = true
				break
			}
		}
		if !sawCreateSpan {
			t.Fatalf("expected OTel span e2b.create, got %d spans", len(spans))
		}
	})

	t.Run("concurrent_operations_are_race_free", func(t *testing.T) {
		mem := providers.NewMemoryRuntime()
		ts := mountFakeProvidersServer(t, mem, nil)
		prov, err := e2b.New(e2b.Config{
			APIKey:     "e2b_race_key",
			BaseURL:    ts.URL + "/fake/providers/e2b",
			HTTPClient: ts.Client(),
		})
		if err != nil {
			t.Fatalf("e2b.New: %v", err)
		}

		const workers = 6
		var wg sync.WaitGroup
		errCh := make(chan error, workers)
		for i := range workers {
			wg.Add(1)
			go func(idx int) {
				defer wg.Done()
				ctx := context.Background()
				ref, err := prov.Create(ctx, ports.Spec{
					ComputerID: fmt.Sprintf("comp-race-%d", idx),
					Size:       ports.ComputerSizeSmall,
					Labels:     map[string]string{"worker": fmt.Sprintf("%d", idx)},
				})
				if err != nil {
					errCh <- err
					return
				}
				if _, err := prov.State(ctx, *ref); err != nil {
					errCh <- err
					return
				}
				if err := prov.Stop(ctx, *ref); err != nil {
					errCh <- err
					return
				}
				if err := prov.Start(ctx, *ref); err != nil {
					errCh <- err
					return
				}
				if err := prov.Destroy(ctx, *ref); err != nil {
					errCh <- err
					return
				}
			}(i)
		}
		wg.Wait()
		close(errCh)
		for err := range errCh {
			if err != nil {
				t.Fatalf("concurrent worker error: %v", err)
			}
		}
		if mem.Count() != 0 {
			t.Fatalf("expected 0 remaining containers after concurrent lifecycle, got %d", mem.Count())
		}
	})
}
