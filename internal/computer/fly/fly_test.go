package fly_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/hugo-ai/hugo/cmd/hugo-fakes/providers"
	"github.com/hugo-ai/hugo/internal/boxproto"
	"github.com/hugo-ai/hugo/internal/computer/fly"
	"github.com/hugo-ai/hugo/internal/computer/lifecycle"
	"github.com/hugo-ai/hugo/internal/store/computers"
	"github.com/hugo-ai/hugo/internal/telemetry"
	"github.com/hugo-ai/hugo/pkg/ports"
	"github.com/hugo-ai/hugo/pkg/ports/computer/conformance"
	"github.com/hugo-ai/hugo/pkg/ports/computer/fake"
)

const testFlyToken = "fly-test-secret-token-xyz987"

// flyFakeMachineResponse mirrors the JSON payload returned by cmd/hugo-fakes/providers/fly.go.
type flyFakeMachineResponse struct {
	ID     string `json:"id"`
	Name   string `json:"name"`
	State  string `json:"state"`
	Region string `json:"region"`
	Config struct {
		Image string            `json:"image"`
		Env   map[string]string `json:"env"`
		Guest struct {
			CPUKind  string `json:"cpu_kind"`
			CPUs     int    `json:"cpus"`
			MemoryMB int    `json:"memory_mb"`
		} `json:"guest"`
		Mounts []struct {
			Volume string `json:"volume"`
			Path   string `json:"path"`
		} `json:"mounts"`
		Metadata map[string]string `json:"metadata"`
		Services []struct {
			Protocol     string `json:"protocol"`
			InternalPort int    `json:"internal_port"`
			Ports        []struct {
				Port     int      `json:"port"`
				Handlers []string `json:"handlers"`
			} `json:"ports"`
		} `json:"services"`
		Restart struct {
			Policy string `json:"policy"`
		} `json:"restart"`
	} `json:"config"`
}

type flyFakeVolumeResponse struct {
	ID     string `json:"id"`
	Name   string `json:"name"`
	State  string `json:"state"`
	Region string `json:"region"`
	SizeGB int    `json:"size_gb"`
}

// flyFakeHarness wires providers.NewFlyHandler(providers.NewMemoryRuntime())
// behind an httptest.Server and binds one persistent fake.Box per Fly volume so
// conformance.Run exercises Fly API create/start/stop/destroy + /home/hugo
// persistence + endpoint routing header validation end-to-end.
type flyFakeHarness struct {
	t      *testing.T
	server *httptest.Server
	base   string

	mu      sync.Mutex
	volumes map[string]*fake.Box
}

func newFlyFakeHarness(t *testing.T, wrap func(http.Handler) http.Handler) *flyFakeHarness {
	t.Helper()
	rt := providers.NewMemoryRuntime()
	var h http.Handler = providers.NewFlyHandler(rt)
	if wrap != nil {
		h = wrap(h)
	}
	srv := httptest.NewServer(h)
	t.Cleanup(srv.Close)
	return &flyFakeHarness{
		t:       t,
		server:  srv,
		base:    srv.URL + "/v1",
		volumes: make(map[string]*fake.Box),
	}
}

func (h *flyFakeHarness) getMachine(app, machineID string) (*flyFakeMachineResponse, int) {
	h.t.Helper()
	req, err := http.NewRequest(http.MethodGet, h.base+"/apps/"+app+"/machines/"+machineID, nil)
	if err != nil {
		h.t.Fatalf("new request: %v", err)
	}
	req.Header.Set("X-Test-Inspect", "1")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		h.t.Fatalf("do request: %v", err)
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		return nil, resp.StatusCode
	}
	var m flyFakeMachineResponse
	if err := json.NewDecoder(resp.Body).Decode(&m); err != nil {
		h.t.Fatalf("decode machine: %v", err)
	}
	return &m, resp.StatusCode
}

func (h *flyFakeHarness) listMachines(app string) []flyFakeMachineResponse {
	h.t.Helper()
	req, err := http.NewRequest(http.MethodGet, h.base+"/apps/"+app+"/machines", nil)
	if err != nil {
		h.t.Fatalf("new request: %v", err)
	}
	req.Header.Set("X-Test-Inspect", "1")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		h.t.Fatalf("do request: %v", err)
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		body, _ := io.ReadAll(resp.Body)
		h.t.Fatalf("list machines status=%d body=%s", resp.StatusCode, string(body))
	}
	var list []flyFakeMachineResponse
	if err := json.NewDecoder(resp.Body).Decode(&list); err != nil {
		h.t.Fatalf("decode machines: %v", err)
	}
	return list
}

func (h *flyFakeHarness) listVolumes(app string) []flyFakeVolumeResponse {
	h.t.Helper()
	req, err := http.NewRequest(http.MethodGet, h.base+"/apps/"+app+"/volumes", nil)
	if err != nil {
		h.t.Fatalf("new request: %v", err)
	}
	req.Header.Set("X-Test-Inspect", "1")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		h.t.Fatalf("do request: %v", err)
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		body, _ := io.ReadAll(resp.Body)
		h.t.Fatalf("list volumes status=%d body=%s", resp.StatusCode, string(body))
	}
	var list []flyFakeVolumeResponse
	if err := json.NewDecoder(resp.Body).Decode(&list); err != nil {
		h.t.Fatalf("decode volumes: %v", err)
	}
	return list
}

func (h *flyFakeHarness) dial(_ context.Context, ref ports.Ref, ep ports.Endpoint) (ports.Box, error) {
	parts := strings.SplitN(ref.ProviderRef, "/", 2)
	if len(parts) != 2 {
		return nil, errors.New("unexpected provider_ref format: " + ref.ProviderRef)
	}
	app, machineID := parts[0], parts[1]

	wantURL := "wss://" + app + ".fly.dev/box"
	if ep.URL != wantURL {
		h.t.Errorf("Endpoint.URL = %q, want %q", ep.URL, wantURL)
	}
	if got := ep.Headers[fly.HeaderForceInstanceID]; got != machineID {
		h.t.Errorf("Endpoint.Headers[%q] = %q, want %q", fly.HeaderForceInstanceID, got, machineID)
	}

	m, status := h.getMachine(app, machineID)
	if status != http.StatusOK || m == nil {
		return nil, ports.ErrComputerNotFound
	}
	if m.State != "started" {
		return nil, ports.ErrComputerNotRunning
	}
	if len(m.Config.Mounts) != 1 {
		h.t.Errorf("machine mounts count = %d, want 1", len(m.Config.Mounts))
		return nil, errors.New("missing machine volume mount")
	}
	mount := m.Config.Mounts[0]
	if mount.Path != ports.BoxHomeDir {
		h.t.Errorf("machine mount path = %q, want %q", mount.Path, ports.BoxHomeDir)
	}

	h.mu.Lock()
	defer h.mu.Unlock()
	box, ok := h.volumes[mount.Volume]
	if !ok {
		box = fake.NewBox()
		h.volumes[mount.Volume] = box
	}
	return box, nil
}

// TestAC1_ConformanceSuite verifies AC-1: the full pkg/ports/computer/conformance
// suite (describe, create, state_running, endpoint_and_health, exec, write_and_read,
// path_escape, stop, start, file_persists, destroy, state_gone) passes against the
// Fly Machines provider and its double (cmd/hugo-fakes/providers.NewFlyHandler),
// along with Fly resource topology (one app per account, one volume per computer at
// /home/hugo, service 443->7718, wss://<app>.fly.dev/box + fly-force-instance-id),
// suspend mode, and real boxproto WebSocket header forwarding.
func TestAC1_ConformanceSuite(t *testing.T) {
	t.Run("conformance_default_stop", func(t *testing.T) {
		h := newFlyFakeHarness(t, nil)
		prov, err := fly.New(fly.Config{
			BaseURL:       h.base,
			APIToken:      testFlyToken,
			OrgSlug:       "hugo-test",
			DefaultRegion: "iad",
		})
		if err != nil {
			t.Fatalf("fly.New: %v", err)
		}

		conformance.Run(t, conformance.Suite{
			Provider: prov,
			Dial:     h.dial,
			Spec: &ports.Spec{
				ComputerID: "comp-fly-ac1-01",
				BotID:      "bot-atlas",
				Size:       ports.ComputerSizeStandard,
				Region:     "iad",
				Image:      "registry.hugo.example/computer:test",
				BoxToken:   "box-secret-token-ac1",
				Timezone:   "UTC",
				Locale:     "en_US.UTF-8",
				Labels: map[string]string{
					"account": "acme",
					"bot":     "atlas",
				},
			},
		})

		// Verify destroy left zero machines and zero volumes behind in the app.
		app := fly.AppNameForAccount("hugo-acct", "acme")
		if got := h.listMachines(app); len(got) != 0 {
			t.Fatalf("machines remaining after Destroy = %d, want 0", len(got))
		}
		if got := h.listVolumes(app); len(got) != 0 {
			t.Fatalf("volumes remaining after Destroy = %d, want 0", len(got))
		}
	})

	t.Run("conformance_use_suspend", func(t *testing.T) {
		h := newFlyFakeHarness(t, nil)
		prov, err := fly.New(fly.Config{
			BaseURL:       h.base,
			APIToken:      testFlyToken,
			OrgSlug:       "hugo-test",
			DefaultRegion: "iad",
			UseSuspend:    true,
		})
		if err != nil {
			t.Fatalf("fly.New: %v", err)
		}
		if !prov.Describe().Capabilities.Pause {
			t.Fatal("Capabilities.Pause = false when UseSuspend=true, want true")
		}

		conformance.Run(t, conformance.Suite{
			Provider: prov,
			Dial:     h.dial,
			Spec: &ports.Spec{
				ComputerID: "comp-fly-suspend-01",
				BotID:      "bot-atlas",
				Size:       ports.ComputerSizeSmall,
				Region:     "iad",
				Image:      "registry.hugo.example/computer:test",
				BoxToken:   "box-secret-token-suspend",
				Labels: map[string]string{
					"account_id": "acme",
				},
			},
		})
	})

	t.Run("topology_sizing_multi_account_and_list", func(t *testing.T) {
		var authHeaders []string
		var capturedBoxTokens = make(map[string]string)
		var authMu sync.Mutex

		h := newFlyFakeHarness(t, func(next http.Handler) http.Handler {
			return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Header.Get("X-Test-Inspect") == "" {
					authMu.Lock()
					authHeaders = append(authHeaders, r.Header.Get("Authorization"))
					authMu.Unlock()
				}
				if r.Method == http.MethodPost && strings.HasSuffix(r.URL.Path, "/machines") {
					raw, _ := io.ReadAll(r.Body)
					r.Body = io.NopCloser(bytes.NewReader(raw))
					var req struct {
						Config struct {
							Env map[string]string `json:"env"`
						} `json:"config"`
					}
					if err := json.Unmarshal(raw, &req); err == nil {
						authMu.Lock()
						capturedBoxTokens[req.Config.Env["HUGO_COMPUTER_ID"]] = req.Config.Env["HUGO_BOX_TOKEN"]
						authMu.Unlock()
					}
				}
				next.ServeHTTP(w, r)
			})
		})
		prov, err := fly.New(fly.Config{
			BaseURL:       h.base,
			APIToken:      testFlyToken,
			OrgSlug:       "hugo-test",
			DefaultRegion: "iad",
		})
		if err != nil {
			t.Fatalf("fly.New: %v", err)
		}

		ctx := context.Background()
		cases := []struct {
			account   string
			compID    string
			size      ports.ComputerSize
			wantCPUs  int
			wantMemMB int
		}{
			{"acme", "comp-small", ports.ComputerSizeSmall, 2, 4096},
			{"acme", "comp-standard", ports.ComputerSizeStandard, 4, 8192},
			{"beta", "comp-large", ports.ComputerSizeLarge, 8, 16384},
		}

		refs := make([]ports.Ref, 0, len(cases))
		for _, tc := range cases {
			acctCtx := ports.WithAccount(ctx, tc.account)
			ref, err := prov.Create(acctCtx, ports.Spec{
				ComputerID: tc.compID,
				BotID:      "bot-atlas",
				Size:       tc.size,
				Region:     "iad",
				Image:      "ghcr.io/hugo/computer:latest",
				BoxToken:   "tok-" + tc.compID,
				Timezone:   "America/New_York",
				Locale:     "en_US.UTF-8",
			})
			if err != nil {
				t.Fatalf("Create(%s): %v", tc.compID, err)
			}
			refs = append(refs, *ref)

			wantApp := fly.AppNameForAccount("hugo-acct", tc.account)
			parts := strings.SplitN(ref.ProviderRef, "/", 2)
			if len(parts) != 2 || parts[0] != wantApp {
				t.Fatalf("ProviderRef = %q, want prefix %q/", ref.ProviderRef, wantApp)
			}

			m, status := h.getMachine(parts[0], parts[1])
			if status != http.StatusOK {
				t.Fatalf("getMachine(%s): status=%d", tc.compID, status)
			}
			if m.Config.Guest.CPUs != tc.wantCPUs || m.Config.Guest.MemoryMB != tc.wantMemMB {
				t.Fatalf("guest(%s) = %+v, want cpus=%d mem=%d", tc.compID, m.Config.Guest, tc.wantCPUs, tc.wantMemMB)
			}
			if len(m.Config.Mounts) != 1 || m.Config.Mounts[0].Path != ports.BoxHomeDir {
				t.Fatalf("mounts(%s) = %+v, want 1 mount at %q", tc.compID, m.Config.Mounts, ports.BoxHomeDir)
			}
			if len(m.Config.Services) != 1 {
				t.Fatalf("services(%s) count = %d, want 1", tc.compID, len(m.Config.Services))
			}
			svc := m.Config.Services[0]
			if svc.Protocol != "tcp" || svc.InternalPort != fly.BoxInternalPort {
				t.Fatalf("service(%s) = %+v, want tcp/%d", tc.compID, svc, fly.BoxInternalPort)
			}
			if len(svc.Ports) != 1 || svc.Ports[0].Port != 443 {
				t.Fatalf("service ports(%s) = %+v, want port 443", tc.compID, svc.Ports)
			}
			if m.Config.Restart.Policy != "on-failure" {
				t.Fatalf("restart policy(%s) = %q, want on-failure", tc.compID, m.Config.Restart.Policy)
			}
			authMu.Lock()
			sentBoxTok := capturedBoxTokens[tc.compID]
			authMu.Unlock()
			if sentBoxTok != "tok-"+tc.compID || m.Config.Env["HUGO_COMPUTER_ID"] != tc.compID {
				t.Fatalf("env(%s) sentBoxTok=%q env=%+v", tc.compID, sentBoxTok, m.Config.Env)
			}
			if m.Config.Env["TZ"] != "America/New_York" || m.Config.Env["LANG"] != "en_US.UTF-8" {
				t.Fatalf("tz/locale env(%s) = %+v", tc.compID, m.Config.Env)
			}
			if m.Config.Metadata["hugo.managed"] != "true" || m.Config.Metadata["account_id"] != tc.account || m.Config.Metadata["computer_id"] != tc.compID {
				t.Fatalf("metadata(%s) = %+v", tc.compID, m.Config.Metadata)
			}
		}

		// Verify one app per account: acme has 2 machines & 2 volumes; beta has 1 machine & 1 volume.
		acmeApp := fly.AppNameForAccount("hugo-acct", "acme")
		betaApp := fly.AppNameForAccount("hugo-acct", "beta")
		if acmeApp == betaApp {
			t.Fatalf("expected distinct apps for acme and beta, got %q", acmeApp)
		}
		if got := len(h.listMachines(acmeApp)); got != 2 {
			t.Fatalf("acme machines = %d, want 2", got)
		}
		if got := len(h.listVolumes(acmeApp)); got != 2 {
			t.Fatalf("acme volumes = %d, want 2", got)
		}
		if got := len(h.listMachines(betaApp)); got != 1 {
			t.Fatalf("beta machines = %d, want 1", got)
		}

		// Verify ProviderLister.List returns all 3 machines across both apps.
		listed, err := prov.List(ctx, nil)
		if err != nil {
			t.Fatalf("List: %v", err)
		}
		if len(listed) != 3 {
			t.Fatalf("List count = %d, want 3", len(listed))
		}

		// Verify Bearer token was sent on every Fly API call.
		authMu.Lock()
		for i, hdr := range authHeaders {
			if hdr != "Bearer "+testFlyToken {
				t.Fatalf("request %d Authorization = %q, want Bearer token", i, hdr)
			}
		}
		authMu.Unlock()

		for _, ref := range refs {
			if err := prov.Destroy(ctx, ref); err != nil {
				t.Fatalf("Destroy(%s): %v", ref.ProviderRef, err)
			}
		}
	})

	t.Run("boxproto_websocket_transport_with_force_instance_header", func(t *testing.T) {
		h := newFlyFakeHarness(t, nil)
		prov, err := fly.New(fly.Config{
			BaseURL:       h.base,
			APIToken:      testFlyToken,
			OrgSlug:       "hugo-test",
			DefaultRegion: "iad",
		})
		if err != nil {
			t.Fatalf("fly.New: %v", err)
		}

		const boxToken = "boxproto-fly-secret-token"
		ctx := ports.WithAccount(context.Background(), "acme")
		ref, err := prov.Create(ctx, ports.Spec{
			ComputerID: "comp-boxproto-ws",
			BotID:      "bot-atlas",
			Size:       ports.ComputerSizeSmall,
			Region:     "iad",
			Image:      "ghcr.io/hugo/computer:latest",
			BoxToken:   boxToken,
		})
		if err != nil {
			t.Fatalf("Create: %v", err)
		}
		defer func() { _ = prov.Destroy(ctx, *ref) }()

		ep, err := prov.Endpoint(ctx, *ref)
		if err != nil {
			t.Fatalf("Endpoint: %v", err)
		}
		wantMachineID := strings.SplitN(ref.ProviderRef, "/", 2)[1]
		if ep.Headers[fly.HeaderForceInstanceID] != wantMachineID {
			t.Fatalf("fly-force-instance-id = %q, want %q", ep.Headers[fly.HeaderForceInstanceID], wantMachineID)
		}

		// Start a real hugo-boxd transport server behind a Fly-like edge proxy that
		// enforces fly-force-instance-id routing before upgrading /box WebSockets.
		boxSrv, err := boxproto.NewServer(boxproto.ServerConfig{
			Token:   boxToken,
			HomeDir: t.TempDir(),
		})
		if err != nil {
			t.Fatalf("boxproto.NewServer: %v", err)
		}
		var sawInstanceHeader atomic.Value
		edge := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			got := r.Header.Get(fly.HeaderForceInstanceID)
			sawInstanceHeader.Store(got)
			if got != wantMachineID {
				http.Error(w, "wrong instance", http.StatusBadGateway)
				return
			}
			boxSrv.Handler().ServeHTTP(w, r)
		}))
		defer edge.Close()

		// Dial the local edge using the exact headers returned by Provider.Endpoint.
		wsURL := "ws" + strings.TrimPrefix(edge.URL, "http") + "/box"
		client, err := boxproto.Dial(ctx, boxproto.ClientConfig{
			ComputerID: "comp-boxproto-ws",
			Endpoint: ports.Endpoint{
				URL:     wsURL,
				Headers: ep.Headers,
			},
			Token:             boxToken,
			ExpectedPublicKey: boxSrv.PublicKey(),
		})
		if err != nil {
			t.Fatalf("boxproto.Dial: %v", err)
		}
		defer func() { _ = client.Close() }()

		health, err := client.Health(ctx)
		if err != nil {
			t.Fatalf("client.Health: %v", err)
		}
		if health.Version == "" {
			t.Fatal("Health.Version is empty")
		}
		if got, _ := sawInstanceHeader.Load().(string); got != wantMachineID {
			t.Fatalf("edge received fly-force-instance-id = %q, want %q", got, wantMachineID)
		}
	})
}

// TestAC2_IdempotentCreateOn5xxAndRetry verifies AC-2: when a Create POST returns
// 5xx after the Fly machine already exists, retrying Create returns the same
// machine without creating a second machine or leaking a second volume. Also tests
// 409 conflict resolution, 429/5xx/404 error mapping, and secret scrubbing.
func TestAC2_IdempotentCreateOn5xxAndRetry(t *testing.T) {
	t.Run("fly_fake_5xx_after_machine_exists", func(t *testing.T) {
		var createPosts atomic.Int32
		var injected5xx atomic.Bool

		h := newFlyFakeHarness(t, func(next http.Handler) http.Handler {
			return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Method == http.MethodPost && strings.HasSuffix(r.URL.Path, "/machines") {
					n := createPosts.Add(1)
					if n == 1 {
						// Forward to the Fly double so the machine IS created on Fly,
						// then replace the response with 502 Bad Gateway to simulate a
						// crash/timeout after remote creation.
						rec := httptest.NewRecorder()
						next.ServeHTTP(rec, r)
						if rec.Code != http.StatusOK && rec.Code != http.StatusCreated {
							t.Errorf("underlying Fly double returned %d on first create", rec.Code)
						}
						injected5xx.Store(true)
						w.WriteHeader(http.StatusBadGateway)
						_, _ = w.Write([]byte(`{"error":"upstream timeout after machine persisted"}`))
						return
					}
				}
				next.ServeHTTP(w, r)
			})
		})

		newProv := func() *fly.Provider {
			p, err := fly.New(fly.Config{
				BaseURL:       h.base,
				APIToken:      testFlyToken,
				OrgSlug:       "hugo-test",
				DefaultRegion: "iad",
			})
			if err != nil {
				t.Fatalf("fly.New: %v", err)
			}
			return p
		}

		ctx := ports.WithAccount(context.Background(), "acme")
		spec := ports.Spec{
			ComputerID: "comp-idempotent-5xx",
			BotID:      "bot-atlas",
			Size:       ports.ComputerSizeStandard,
			Region:     "iad",
			Image:      "ghcr.io/hugo/computer:latest",
			BoxToken:   "box-token-5xx",
		}

		// First attempt sees 502 -> ErrProviderUnavailable.
		p1 := newProv()
		ref1, err := p1.Create(ctx, spec)
		if !errors.Is(err, ports.ErrProviderUnavailable) {
			t.Fatalf("first Create() error = %v, want %v", err, ports.ErrProviderUnavailable)
		}
		if ref1 != nil {
			t.Fatalf("first Create() ref = %+v, want nil on 5xx", ref1)
		}
		if !injected5xx.Load() {
			t.Fatal("expected 5xx to be injected on first POST /machines")
		}

		// Retry from a brand-new Provider instance (empty in-memory cache) —
		// must find the existing machine by name and NOT issue a second POST /machines.
		p2 := newProv()
		ref2, err := p2.Create(ctx, spec)
		if err != nil {
			t.Fatalf("retry Create() error = %v", err)
		}
		if ref2 == nil || ref2.Provider != fly.ProviderID {
			t.Fatalf("retry Create() ref = %+v, want valid fly Ref", ref2)
		}

		// Calling Create a third time is also idempotent and returns the identical Ref.
		ref3, err := p2.Create(ctx, spec)
		if err != nil {
			t.Fatalf("third Create() error = %v", err)
		}
		if ref3.ProviderRef != ref2.ProviderRef {
			t.Fatalf("third Create() ProviderRef = %q, want %q", ref3.ProviderRef, ref2.ProviderRef)
		}

		if got := createPosts.Load(); got != 1 {
			t.Fatalf("POST /machines call count = %d, want 1 (no duplicate machine POST)", got)
		}

		app := fly.AppNameForAccount("hugo-acct", "acme")
		machines := h.listMachines(app)
		if len(machines) != 1 {
			t.Fatalf("machines in app = %d, want 1", len(machines))
		}
		volumes := h.listVolumes(app)
		if len(volumes) != 1 {
			t.Fatalf("volumes in app = %d, want 1", len(volumes))
		}

		// Cleanup via p2 verifies Destroy deletes both machine and volume even when
		// p2 discovered the machine through idempotent lookup.
		if err := p2.Destroy(ctx, *ref2); err != nil {
			t.Fatalf("Destroy: %v", err)
		}
		if got := len(h.listMachines(app)); got != 0 {
			t.Fatalf("machines after Destroy = %d, want 0", got)
		}
		if got := len(h.listVolumes(app)); got != 0 {
			t.Fatalf("volumes after Destroy = %d, want 0", got)
		}
	})

	t.Run("non_deduplicating_server_5xx_and_409_race", func(t *testing.T) {
		var mu sync.Mutex
		apps := map[string]bool{}
		volumes := map[string][]map[string]any{}
		machines := map[string][]map[string]any{}
		var machinePosts atomic.Int32
		var volumePosts atomic.Int32
		failFirstCreate := true
		simulate409Race := false

		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			mu.Lock()
			defer mu.Unlock()
			w.Header().Set("Content-Type", "application/json")
			p := strings.TrimPrefix(r.URL.Path, "/v1")

			switch {
			case r.Method == http.MethodGet && strings.HasPrefix(p, "/apps/") && strings.Count(p, "/") == 2:
				app := strings.TrimPrefix(p, "/apps/")
				if !apps[app] {
					w.WriteHeader(http.StatusNotFound)
					return
				}
				_ = json.NewEncoder(w).Encode(map[string]any{"name": app})

			case r.Method == http.MethodPost && p == "/apps":
				var body struct {
					AppName string `json:"app_name"`
				}
				_ = json.NewDecoder(r.Body).Decode(&body)
				apps[body.AppName] = true
				w.WriteHeader(http.StatusCreated)
				_ = json.NewEncoder(w).Encode(map[string]any{"name": body.AppName})

			case r.Method == http.MethodGet && strings.HasSuffix(p, "/volumes"):
				app := strings.Split(strings.TrimPrefix(p, "/apps/"), "/")[0]
				list := volumes[app]
				if list == nil {
					list = []map[string]any{}
				}
				_ = json.NewEncoder(w).Encode(list)

			case r.Method == http.MethodPost && strings.HasSuffix(p, "/volumes"):
				volumePosts.Add(1)
				app := strings.Split(strings.TrimPrefix(p, "/apps/"), "/")[0]
				var body struct {
					Name   string `json:"name"`
					Region string `json:"region"`
					SizeGB int    `json:"size_gb"`
				}
				_ = json.NewDecoder(r.Body).Decode(&body)
				v := map[string]any{
					"id":      "vol-raw-1",
					"name":    body.Name,
					"state":   "created",
					"region":  body.Region,
					"size_gb": body.SizeGB,
				}
				volumes[app] = append(volumes[app], v)
				w.WriteHeader(http.StatusCreated)
				_ = json.NewEncoder(w).Encode(v)

			case r.Method == http.MethodGet && strings.HasSuffix(p, "/machines"):
				app := strings.Split(strings.TrimPrefix(p, "/apps/"), "/")[0]
				wantName := r.URL.Query().Get("name")
				out := make([]map[string]any, 0)
				for _, m := range machines[app] {
					if wantName != "" && m["name"] != wantName {
						continue
					}
					out = append(out, m)
				}
				_ = json.NewEncoder(w).Encode(out)

			case r.Method == http.MethodPost && strings.HasSuffix(p, "/machines"):
				machinePosts.Add(1)
				app := strings.Split(strings.TrimPrefix(p, "/apps/"), "/")[0]
				var body struct {
					Name   string         `json:"name"`
					Region string         `json:"region"`
					Config map[string]any `json:"config"`
				}
				_ = json.NewDecoder(r.Body).Decode(&body)
				m := map[string]any{
					"id":     "mach-raw-1",
					"name":   body.Name,
					"state":  "started",
					"region": body.Region,
					"config": body.Config,
				}
				if simulate409Race {
					// Simulate another worker winning the race between GET and POST.
					machines[app] = append(machines[app], m)
					w.WriteHeader(http.StatusConflict)
					_, _ = w.Write([]byte(`{"error":"machine name already exists"}`))
					return
				}
				// Persist the machine BEFORE returning 503.
				machines[app] = append(machines[app], m)
				if failFirstCreate {
					failFirstCreate = false
					w.WriteHeader(http.StatusServiceUnavailable)
					_, _ = w.Write([]byte(`{"error":"fly edge 503"}`))
					return
				}
				w.WriteHeader(http.StatusOK)
				_ = json.NewEncoder(w).Encode(m)

			default:
				w.WriteHeader(http.StatusNotFound)
			}
		}))
		defer srv.Close()

		prov, err := fly.New(fly.Config{
			BaseURL:       srv.URL + "/v1",
			APIToken:      testFlyToken,
			DefaultRegion: "iad",
		})
		if err != nil {
			t.Fatalf("fly.New: %v", err)
		}

		ctx := ports.WithAccount(context.Background(), "acme")
		spec := ports.Spec{
			ComputerID: "comp-raw-503",
			Size:       ports.ComputerSizeSmall,
			Region:     "iad",
			Image:      "ghcr.io/hugo/computer:latest",
			BoxToken:   "secret-box-tok",
		}

		if _, err := prov.Create(ctx, spec); !errors.Is(err, ports.ErrProviderUnavailable) {
			t.Fatalf("Create attempt 1 error = %v, want ErrProviderUnavailable", err)
		}
		ref, err := prov.Create(ctx, spec)
		if err != nil {
			t.Fatalf("Create attempt 2 error = %v", err)
		}
		if !strings.HasSuffix(ref.ProviderRef, "/mach-raw-1") {
			t.Fatalf("Create attempt 2 ProviderRef = %q, want suffix /mach-raw-1", ref.ProviderRef)
		}
		if got := machinePosts.Load(); got != 1 {
			t.Fatalf("POST /machines count = %d, want 1", got)
		}
		if got := volumePosts.Load(); got != 1 {
			t.Fatalf("POST /volumes count = %d, want 1", got)
		}

		// Now verify 409 Conflict race resolution for a new computer.
		mu.Lock()
		simulate409Race = true
		mu.Unlock()
		raceRef, err := prov.Create(ctx, ports.Spec{
			ComputerID: "comp-race-409",
			Size:       ports.ComputerSizeSmall,
			Region:     "iad",
			Image:      "ghcr.io/hugo/computer:latest",
		})
		if err != nil {
			t.Fatalf("Create 409 race error = %v", err)
		}
		if !strings.HasSuffix(raceRef.ProviderRef, "/mach-raw-1") {
			t.Fatalf("Create 409 race ProviderRef = %q", raceRef.ProviderRef)
		}
	})

	t.Run("error_mapping_and_secret_scrubbing", func(t *testing.T) {
		const secretBoxTok = "super-secret-box-token-do-not-log"
		var statusToReturn atomic.Int32
		statusToReturn.Store(http.StatusTooManyRequests)

		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			code := int(statusToReturn.Load())
			w.WriteHeader(code)
			// Echo both secrets in the upstream error body to prove Fly provider scrubs them.
			_, _ = w.Write([]byte("upstream failed with " + testFlyToken + " and " + secretBoxTok))
		}))
		defer srv.Close()

		var logBuf bytes.Buffer
		logger := telemetry.NewLogger("hugo-test",
			telemetry.WithLogOutput(&logBuf),
			telemetry.WithLogMinLevel(slog.LevelDebug),
			telemetry.WithDisableOTelLogBridge(),
		)

		prov, err := fly.New(fly.Config{
			BaseURL:       srv.URL,
			APIToken:      testFlyToken,
			DefaultRegion: "iad",
			Logger:        logger,
		})
		if err != nil {
			t.Fatalf("fly.New: %v", err)
		}

		ctx := ports.WithAccount(context.Background(), "acme")
		spec := ports.Spec{
			ComputerID: "comp-err",
			BotID:      "bot-atlas",
			Size:       ports.ComputerSizeSmall,
			Region:     "iad",
			Image:      "ghcr.io/hugo/computer:latest",
			BoxToken:   secretBoxTok,
		}

		// 429 -> ErrProviderRateLimited
		_, err = prov.Create(ctx, spec)
		if !errors.Is(err, ports.ErrProviderRateLimited) {
			t.Fatalf("429 error = %v, want %v", err, ports.ErrProviderRateLimited)
		}
		if strings.Contains(err.Error(), testFlyToken) {
			t.Fatalf("error leaked FLY_API_TOKEN: %q", err.Error())
		}

		// 503 -> ErrProviderUnavailable
		statusToReturn.Store(http.StatusServiceUnavailable)
		_, err = prov.Create(ctx, spec)
		if !errors.Is(err, ports.ErrProviderUnavailable) {
			t.Fatalf("503 error = %v, want %v", err, ports.ErrProviderUnavailable)
		}

		// 401 -> auth error, still scrubbed
		statusToReturn.Store(http.StatusUnauthorized)
		_, err = prov.Create(ctx, spec)
		if err == nil || !strings.Contains(err.Error(), "authentication") {
			t.Fatalf("401 error = %v, want authentication error", err)
		}
		if strings.Contains(err.Error(), testFlyToken) {
			t.Fatalf("401 error leaked FLY_API_TOKEN: %q", err.Error())
		}

		// 404 -> ErrComputerNotFound on Start, Stop, Endpoint; StateGone on State.
		statusToReturn.Store(http.StatusNotFound)
		missingRef := ports.Ref{Provider: fly.ProviderID, ProviderRef: "hugo-acct-acme/mach-missing"}
		if err := prov.Start(ctx, missingRef); !errors.Is(err, ports.ErrComputerNotFound) {
			t.Fatalf("Start(404) = %v, want %v", err, ports.ErrComputerNotFound)
		}
		if err := prov.Stop(ctx, missingRef); !errors.Is(err, ports.ErrComputerNotFound) {
			t.Fatalf("Stop(404) = %v, want %v", err, ports.ErrComputerNotFound)
		}
		if _, err := prov.Endpoint(ctx, missingRef); !errors.Is(err, ports.ErrComputerNotFound) {
			t.Fatalf("Endpoint(404) = %v, want %v", err, ports.ErrComputerNotFound)
		}
		if st, err := prov.State(ctx, missingRef); err != nil || st != ports.StateGone {
			t.Fatalf("State(404) = (%q, %v), want (%q, nil)", st, err, ports.StateGone)
		}

		// Logs must never contain either secret.
		logs := logBuf.String()
		if strings.Contains(logs, testFlyToken) || strings.Contains(logs, secretBoxTok) {
			t.Fatalf("structured logs leaked a secret: %s", logs)
		}

		// Endpoint on a stopped machine returns ErrComputerNotRunning.
		h := newFlyFakeHarness(t, nil)
		pLive, err := fly.New(fly.Config{BaseURL: h.base, APIToken: testFlyToken, DefaultRegion: "iad"})
		if err != nil {
			t.Fatalf("fly.New: %v", err)
		}
		ref, err := pLive.Create(ctx, spec)
		if err != nil {
			t.Fatalf("Create: %v", err)
		}
		if err := pLive.Stop(ctx, *ref); err != nil {
			t.Fatalf("Stop: %v", err)
		}
		if _, err := pLive.Endpoint(ctx, *ref); !errors.Is(err, ports.ErrComputerNotRunning) {
			t.Fatalf("Endpoint(stopped) = %v, want %v", err, ports.ErrComputerNotRunning)
		}
		_ = pLive.Destroy(ctx, *ref)
	})
}

// TestAC3_DescribeValidationSecretsLoggingAndLifecycle verifies AC-3: provider
// descriptor metadata, input validation, ports.Secrets token resolution,
// structured box.prov_fly telemetry logs, volume cleanup retry on Destroy, and
// integration with internal/computer/lifecycle Manager & Sweeper.
func TestAC3_DescribeValidationSecretsLoggingAndLifecycle(t *testing.T) {
	t.Run("describe_and_validation", func(t *testing.T) {
		if _, err := fly.New(fly.Config{}); !errors.Is(err, ports.ErrInvalidInput) {
			t.Fatalf("New(empty) = %v, want ErrInvalidInput", err)
		}
		if _, err := fly.New(fly.Config{APIToken: testFlyToken, BaseURL: "ftp://bad-scheme"}); !errors.Is(err, ports.ErrInvalidInput) {
			t.Fatalf("New(bad scheme) = %v, want ErrInvalidInput", err)
		}
		if _, err := fly.New(fly.Config{APITokenRef: "fly_api_token"}); !errors.Is(err, ports.ErrInvalidInput) {
			t.Fatalf("New(ref without secrets) = %v, want ErrInvalidInput", err)
		}

		prov, err := fly.New(fly.Config{APIToken: testFlyToken})
		if err != nil {
			t.Fatalf("fly.New: %v", err)
		}
		if prov.ID() != fly.ProviderID {
			t.Fatalf("ID() = %q, want %q", prov.ID(), fly.ProviderID)
		}
		desc := prov.Describe()
		if desc.ID != fly.ProviderID || desc.Label == "" {
			t.Fatalf("Describe() = %+v", desc)
		}
		if len(desc.Sizes) != 3 {
			t.Fatalf("Sizes = %d, want 3", len(desc.Sizes))
		}
		if len(desc.Credentials) != 2 || desc.Credentials[0].Key != "FLY_API_TOKEN" || !desc.Credentials[0].Secret || !desc.Credentials[0].Required {
			t.Fatalf("Credentials = %+v", desc.Credentials)
		}
		if len(desc.Regions) == 0 || !desc.Capabilities.PersistentDisk {
			t.Fatalf("Regions/Capabilities = %+v / %+v", desc.Regions, desc.Capabilities)
		}

		ctx := context.Background()
		if _, err := prov.Create(ctx, ports.Spec{Size: ports.ComputerSizeSmall}); !errors.Is(err, ports.ErrInvalidInput) {
			t.Fatalf("Create(empty computer_id) = %v, want ErrInvalidInput", err)
		}
		if _, err := prov.Create(ctx, ports.Spec{ComputerID: "c1", Size: ports.ComputerSize("huge")}); !errors.Is(err, ports.ErrInvalidInput) {
			t.Fatalf("Create(bad size) = %v, want ErrInvalidInput", err)
		}
		badRef := ports.Ref{Provider: "docker", ProviderRef: "container-1"}
		if err := prov.Start(ctx, badRef); !errors.Is(err, ports.ErrInvalidInput) {
			t.Fatalf("Start(wrong provider) = %v, want ErrInvalidInput", err)
		}
		malformedRef := ports.Ref{Provider: fly.ProviderID, ProviderRef: "missing-slash"}
		if _, err := prov.State(ctx, malformedRef); !errors.Is(err, ports.ErrInvalidInput) {
			t.Fatalf("State(malformed ref) = %v, want ErrInvalidInput", err)
		}
	})

	t.Run("secrets_store_and_structured_logging", func(t *testing.T) {
		h := newFlyFakeHarness(t, nil)
		sec := &memSecrets{values: map[string]string{
			"acme:fly_api_token": testFlyToken,
		}}

		var logBuf bytes.Buffer
		logger := telemetry.NewLogger("hugo-control",
			telemetry.WithLogOutput(&logBuf),
			telemetry.WithLogMinLevel(slog.LevelInfo),
			telemetry.WithDisableOTelLogBridge(),
		)

		prov, err := fly.New(fly.Config{
			BaseURL:       h.base,
			APITokenRef:   "fly_api_token",
			Secrets:       sec,
			DefaultRegion: "iad",
			Logger:        logger,
		})
		if err != nil {
			t.Fatalf("fly.New: %v", err)
		}

		ctx := ports.WithAccount(context.Background(), "acme")
		ref, err := prov.Create(ctx, ports.Spec{
			ComputerID: "comp-secrets-log",
			BotID:      "bot-atlas",
			Size:       ports.ComputerSizeSmall,
			Region:     "iad",
			Image:      "ghcr.io/hugo/computer:latest",
			BoxToken:   "secret-box-value",
		})
		if err != nil {
			t.Fatalf("Create with secrets store: %v", err)
		}
		if err := prov.Destroy(ctx, *ref); err != nil {
			t.Fatalf("Destroy: %v", err)
		}

		// Verify structured log line for box.prov_fly has required HUGO fields.
		lines := strings.Split(strings.TrimSpace(logBuf.String()), "\n")
		if len(lines) == 0 {
			t.Fatal("expected structured log lines, got none")
		}
		foundCreate := false
		for _, line := range lines {
			var entry map[string]any
			if err := json.Unmarshal([]byte(line), &entry); err != nil {
				t.Fatalf("unmarshal log line %q: %v", line, err)
			}
			for _, reqKey := range []string{"ts", "level", "msg", "service", "version", "commit", "account_id", "bot_id", "run_id", "outcome"} {
				if _, ok := entry[reqKey]; !ok {
					t.Errorf("log line missing key %q: %s", reqKey, line)
				}
			}
			if entry["msg"] == "box.prov_fly" && entry["outcome"] == "create" {
				foundCreate = true
				if entry["account_id"] != "acme" || entry["bot_id"] != "bot-atlas" {
					t.Errorf("unexpected attribution in log: %v", entry)
				}
			}
		}
		if !foundCreate {
			t.Fatalf("expected box.prov_fly outcome=create log line, got:\n%s", logBuf.String())
		}

		// Unconfigured tenant secret fails cleanly.
		otherCtx := ports.WithAccount(context.Background(), "missing-tenant")
		if _, err := prov.Create(otherCtx, ports.Spec{
			ComputerID: "comp-no-secret",
			Size:       ports.ComputerSizeSmall,
		}); err == nil {
			t.Fatal("expected error when tenant secret is missing")
		}
	})

	t.Run("destroy_retries_volume_cleanup_after_503", func(t *testing.T) {
		var failFirstVolDelete atomic.Bool
		failFirstVolDelete.Store(true)

		h := newFlyFakeHarness(t, func(next http.Handler) http.Handler {
			return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Method == http.MethodDelete && strings.Contains(r.URL.Path, "/volumes/") && failFirstVolDelete.CompareAndSwap(true, false) {
					w.WriteHeader(http.StatusServiceUnavailable)
					_, _ = w.Write([]byte(`{"error":"volume delete transient 503"}`))
					return
				}
				next.ServeHTTP(w, r)
			})
		})

		prov, err := fly.New(fly.Config{BaseURL: h.base, APIToken: testFlyToken, DefaultRegion: "iad"})
		if err != nil {
			t.Fatalf("fly.New: %v", err)
		}

		ctx := ports.WithAccount(context.Background(), "acme")
		ref, err := prov.Create(ctx, ports.Spec{
			ComputerID: "comp-vol-retry",
			Size:       ports.ComputerSizeSmall,
			Region:     "iad",
			Image:      "ghcr.io/hugo/computer:latest",
		})
		if err != nil {
			t.Fatalf("Create: %v", err)
		}

		// First Destroy deletes the machine, then gets 503 on volume delete.
		if err := prov.Destroy(ctx, *ref); !errors.Is(err, ports.ErrProviderUnavailable) {
			t.Fatalf("first Destroy = %v, want ErrProviderUnavailable", err)
		}
		// Second Destroy sees machine 404, still remembers the volume ID, and deletes it.
		if err := prov.Destroy(ctx, *ref); err != nil {
			t.Fatalf("retry Destroy = %v", err)
		}
		app := fly.AppNameForAccount("hugo-acct", "acme")
		if got := len(h.listVolumes(app)); got != 0 {
			t.Fatalf("volumes remaining after retry Destroy = %d, want 0", got)
		}
	})

	t.Run("lifecycle_manager_and_sweeper_integration", func(t *testing.T) {
		h := newFlyFakeHarness(t, nil)
		prov, err := fly.New(fly.Config{
			BaseURL:       h.base,
			APIToken:      testFlyToken,
			OrgSlug:       "hugo-test",
			DefaultRegion: "iad",
		})
		if err != nil {
			t.Fatalf("fly.New: %v", err)
		}

		ctx := ports.WithAccount(context.Background(), "acme")
		trackedRef, err := prov.Create(ctx, ports.Spec{
			ComputerID: "comp-tracked",
			BotID:      "bot-atlas",
			Size:       ports.ComputerSizeSmall,
			Region:     "iad",
			Image:      "ghcr.io/hugo/computer:latest",
		})
		if err != nil {
			t.Fatalf("Create tracked: %v", err)
		}
		orphanRef, err := prov.Create(ctx, ports.Spec{
			ComputerID: "comp-orphan",
			BotID:      "bot-atlas",
			Size:       ports.ComputerSizeSmall,
			Region:     "iad",
			Image:      "ghcr.io/hugo/computer:latest",
		})
		if err != nil {
			t.Fatalf("Create orphan: %v", err)
		}

		// Stop tracked computer so lifecycle.Manager.Wake starts it on Fly.
		if err := prov.Stop(ctx, *trackedRef); err != nil {
			t.Fatalf("Stop tracked: %v", err)
		}

		repo := newMemComputerRepo()
		now := time.Date(2026, 12, 12, 12, 0, 0, 0, time.UTC)
		clk := fake.NewClock(now)
		provRefStr := trackedRef.ProviderRef
		regionStr := "iad"
		err = repo.Put(ctx, computers.Computer{
			ID:          "comp-tracked",
			AccountID:   "acme",
			Name:        "atlas",
			Provider:    fly.ProviderID,
			ProviderRef: &provRefStr,
			Size:        string(ports.ComputerSizeSmall),
			Region:      &regionStr,
			State:       string(ports.StateStopped),
			Role:        "primary",
		})
		if err != nil {
			t.Fatalf("repo.Put: %v", err)
		}

		mgr, err := lifecycle.NewManager(lifecycle.Config{
			Providers: []ports.Provider{prov},
			Repo:      repo,
			Clock:     clk,
		})
		if err != nil {
			t.Fatalf("lifecycle.NewManager: %v", err)
		}
		defer func() { _ = mgr.Close() }()

		ep, err := mgr.Wake(ctx, "comp-tracked")
		if err != nil {
			t.Fatalf("mgr.Wake: %v", err)
		}
		if !strings.HasSuffix(ep.URL, ".fly.dev/box") || ep.Headers[fly.HeaderForceInstanceID] == "" {
			t.Fatalf("mgr.Wake endpoint = %+v", ep)
		}

		// Advance clock past orphan grace period so lifecycle.Sweeper destroys comp-orphan
		// while preserving comp-tracked.
		sweeper, err := lifecycle.NewSweeper(lifecycle.SweepConfig{
			Providers:         []ports.Provider{prov},
			Lookup:            lifecycle.NewRepoComputerLookup(repo),
			Clock:             clk,
			OrphanGracePeriod: 24 * time.Hour,
		})
		if err != nil {
			t.Fatalf("lifecycle.NewSweeper: %v", err)
		}

		// First sweep observes orphan; after grace period second sweep destroys it.
		_ = sweeper.SweepOnce(context.Background())
		clk.Advance(25 * time.Hour)
		res := sweeper.SweepOnce(context.Background())
		if res.Destroyed != 1 {
			t.Fatalf("SweepOnce #2 Destroyed = %d, want 1 (report=%+v)", res.Destroyed, res)
		}

		if st, err := prov.State(ctx, *orphanRef); err != nil || st != ports.StateGone {
			t.Fatalf("orphan State = (%q, %v), want (%q, nil)", st, err, ports.StateGone)
		}
		// Tracked computer was preserved by the sweeper (not StateGone) and put to
		// sleep automatically by lifecycle.Manager after the 15m idle timeout.
		if st, err := prov.State(ctx, *trackedRef); err != nil || st != ports.StateStopped {
			t.Fatalf("tracked State = (%q, %v), want (%q, nil)", st, err, ports.StateStopped)
		}
	})
}

type memSecrets struct {
	mu     sync.RWMutex
	values map[string]string
}

func (m *memSecrets) Get(ctx context.Context, name string) (string, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	acct, _ := ports.AccountFromContext(ctx)
	key := acct + ":" + name
	v, ok := m.values[key]
	if !ok {
		return "", ports.ErrNotFound
	}
	return v, nil
}

func (m *memSecrets) Put(ctx context.Context, name string, value string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	acct, _ := ports.AccountFromContext(ctx)
	m.values[acct+":"+name] = value
	return nil
}

type memComputerRepo struct {
	mu    sync.RWMutex
	items map[string]computers.Computer
}

func newMemComputerRepo() *memComputerRepo {
	return &memComputerRepo{items: make(map[string]computers.Computer)}
}

func (r *memComputerRepo) key(ctx context.Context, id string) string {
	acct, _ := ports.AccountFromContext(ctx)
	return acct + ":" + id
}

func (r *memComputerRepo) Put(ctx context.Context, c computers.Computer) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.items[r.key(ctx, c.ID)] = c
	return nil
}

func (r *memComputerRepo) Get(ctx context.Context, id string) (computers.Computer, error) {
	r.mu.RLock()
	defer r.mu.RUnlock()
	c, ok := r.items[r.key(ctx, id)]
	if !ok {
		return computers.Computer{}, ports.ErrNotFound
	}
	return c, nil
}

func (r *memComputerRepo) List(ctx context.Context, _ ports.ListOpts) (ports.Page[computers.Computer], error) {
	r.mu.RLock()
	defer r.mu.RUnlock()
	acct, _ := ports.AccountFromContext(ctx)
	out := make([]computers.Computer, 0)
	for _, c := range r.items {
		if c.AccountID == acct {
			out = append(out, c)
		}
	}
	return ports.Page[computers.Computer]{Items: out}, nil
}

func (r *memComputerRepo) Delete(ctx context.Context, id string) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	delete(r.items, r.key(ctx, id))
	return nil
}
