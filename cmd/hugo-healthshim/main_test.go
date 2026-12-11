package main

import (
	"bufio"
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/hugo-ai/hugo/internal/buildinfo"
)

var expectedHealthKeys = []string{
	"status",
	"service",
	"version",
	"baseVersion",
	"build",
	"hash",
	"shortHash",
	"commit",
	"buildDate",
	"runtime",
	"os",
	"hostname",
	"startedAt",
	"uptimeSec",
}

func saveBuildInfo(t *testing.T) {
	t.Helper()
	origVersion := buildinfo.Version
	origBaseVersion := buildinfo.BaseVersion
	origBuildNumber := buildinfo.BuildNumber
	origCommitHash := buildinfo.CommitHash
	origBuildDate := buildinfo.BuildDate

	t.Cleanup(func() {
		buildinfo.Version = origVersion
		buildinfo.BaseVersion = origBaseVersion
		buildinfo.BuildNumber = origBuildNumber
		buildinfo.CommitHash = origCommitHash
		buildinfo.BuildDate = origBuildDate
	})
}

func stampTestVersion(t *testing.T) {
	t.Helper()
	saveBuildInfo(t)
	buildinfo.Version = "0.1.0.42.9d6463c87"
	buildinfo.BaseVersion = "0.1.0"
	buildinfo.BuildNumber = "42"
	buildinfo.CommitHash = "9d6463c87ba2689428e5228e939e458c44136826"
	buildinfo.BuildDate = "2026-12-10T14:00:00Z"
}

func repoRoot(t *testing.T) string {
	t.Helper()
	wd, err := os.Getwd()
	if err != nil {
		t.Fatalf("getwd: %v", err)
	}
	root := filepath.Clean(filepath.Join(wd, "..", ".."))
	for _, rel := range []string{"VERSION", "Makefile", filepath.Join("scripts", "buildinfo.sh")} {
		if _, err := os.Stat(filepath.Join(root, rel)); err != nil {
			t.Fatalf("expected %s at repo root %s: %v", rel, root, err)
		}
	}
	return root
}

func cleanSubprocessEnv() []string {
	drop := map[string]struct{}{
		"GIT_DIR":                          {},
		"GIT_WORK_TREE":                    {},
		"GIT_INDEX_FILE":                   {},
		"GIT_OBJECT_DIRECTORY":             {},
		"GIT_ALTERNATE_OBJECT_DIRECTORIES": {},
		"GIT_COMMON_DIR":                   {},
		"MAKEFLAGS":                        {},
		"MFLAGS":                           {},
		"MAKEOVERRIDES":                    {},
		"BUILDINFO_ROOT":                   {},
		"BUILD_NUMBER":                     {},
		"GITHUB_RUN_NUMBER":                {},
		"RELEASE_SHA":                      {},
		"COMMIT_HASH":                      {},
		"GITHUB_SHA":                       {},
		"BUILD_DATE":                       {},
	}
	var out []string
	for _, kv := range os.Environ() {
		k, _, _ := strings.Cut(kv, "=")
		if _, skip := drop[k]; skip {
			continue
		}
		out = append(out, kv)
	}
	return out
}

func assertHealthKeys(t *testing.T, payload map[string]any, wantStatus, wantService, wantVersion string) {
	t.Helper()
	for _, k := range expectedHealthKeys {
		v, ok := payload[k]
		if !ok {
			t.Errorf("health payload missing key %q", k)
			continue
		}
		s, isStr := v.(string)
		if !isStr || s == "" {
			t.Errorf("health payload key %q = %#v, want non-empty string", k, v)
		}
	}
	if got := payload["status"]; got != wantStatus {
		t.Errorf("status = %v, want %q", got, wantStatus)
	}
	if got := payload["service"]; got != wantService {
		t.Errorf("service = %v, want %q", got, wantService)
	}
	if got := payload["version"]; got != wantVersion {
		t.Errorf("version = %v, want %q", got, wantVersion)
	}
}

// AC-1: Given the upstream answers 200, when GET /healthz is called on the shim,
// then the status is 200 with `status: ok` and the shim's 5-part version.
func TestAC1_UpstreamHealthyReturns200WithStatusOKAndFivePartVersion(t *testing.T) {
	stampTestVersion(t)

	for _, upstreamStatus := range []int{http.StatusOK, http.StatusNoContent} {
		t.Run(fmt.Sprintf("upstream_%d", upstreamStatus), func(t *testing.T) {
			upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path != "/live" {
					http.NotFound(w, r)
					return
				}
				w.WriteHeader(upstreamStatus)
				if upstreamStatus == http.StatusOK {
					_, _ = w.Write([]byte("healthy"))
				}
			}))
			defer upstream.Close()

			h, err := NewHandler(Config{
				ServiceName:       "hugo-bifrost",
				UpstreamURL:       upstream.URL,
				UpstreamHealthURL: upstream.URL + "/live",
			})
			if err != nil {
				t.Fatalf("NewHandler: %v", err)
			}

			// GET /healthz
			getRec := httptest.NewRecorder()
			h.ServeHTTP(getRec, httptest.NewRequest(http.MethodGet, "/healthz", nil))

			if getRec.Code != http.StatusOK {
				t.Fatalf("GET /healthz status = %d, want %d; body=%s", getRec.Code, http.StatusOK, getRec.Body.String())
			}
			if got := getRec.Header().Get("Content-Type"); got != contentTypeJSON {
				t.Errorf("Content-Type = %q, want %q", got, contentTypeJSON)
			}
			if got := getRec.Header().Get("Cache-Control"); got != cacheControlNoStore {
				t.Errorf("Cache-Control = %q, want %q", got, cacheControlNoStore)
			}
			if got := getRec.Header().Get(buildinfo.HeaderVersion); got != "0.1.0.42.9d6463c87" {
				t.Errorf("%s = %q, want %q", buildinfo.HeaderVersion, got, "0.1.0.42.9d6463c87")
			}
			if got := getRec.Header().Get(buildinfo.HeaderCommit); got != "9d6463c87" {
				t.Errorf("%s = %q, want %q", buildinfo.HeaderCommit, got, "9d6463c87")
			}

			var payload map[string]any
			if err := json.Unmarshal(getRec.Body.Bytes(), &payload); err != nil {
				t.Fatalf("decode GET /healthz JSON: %v", err)
			}
			assertHealthKeys(t, payload, "ok", "hugo-bifrost", "0.1.0.42.9d6463c87")
			if parts := strings.Split(payload["version"].(string), "."); len(parts) != 5 {
				t.Errorf("version %q does not have 5 parts", payload["version"])
			}

			// HEAD /healthz returns identical headers and no body.
			headRec := httptest.NewRecorder()
			h.ServeHTTP(headRec, httptest.NewRequest(http.MethodHead, "/healthz", nil))

			if headRec.Code != http.StatusOK {
				t.Fatalf("HEAD /healthz status = %d, want %d", headRec.Code, http.StatusOK)
			}
			if headRec.Body.Len() != 0 {
				t.Errorf("HEAD /healthz returned non-empty body (%d bytes)", headRec.Body.Len())
			}
			for _, hdr := range []string{"Content-Type", "Cache-Control", buildinfo.HeaderVersion, buildinfo.HeaderCommit} {
				if got, want := headRec.Header().Get(hdr), getRec.Header().Get(hdr); got != want {
					t.Errorf("HEAD header %s = %q, want %q", hdr, got, want)
				}
			}
		})
	}
}

// AC-2: Given the upstream times out after 2 s, when GET /healthz is called,
// then the status is 503 with `status: down` and the version headers still set.
func TestAC2_UpstreamTimeoutAndErrorsReturn503WithStatusDownAndVersionHeaders(t *testing.T) {
	stampTestVersion(t)

	t.Run("slow_upstream_times_out_after_2s", func(t *testing.T) {
		release := make(chan struct{})
		upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			select {
			case <-release:
			case <-r.Context().Done():
			case <-time.After(5 * time.Second):
			}
			w.WriteHeader(http.StatusOK)
		}))
		defer func() {
			close(release)
			upstream.Close()
		}()

		h, err := NewHandler(Config{
			ServiceName:       "hugo-healthshim",
			UpstreamURL:       upstream.URL,
			UpstreamHealthURL: upstream.URL + "/slow",
			// ProbeTimeout intentionally omitted to exercise default 2s timeout.
		})
		if err != nil {
			t.Fatalf("NewHandler: %v", err)
		}

		start := time.Now()
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/healthz", nil))
		elapsed := time.Since(start)

		if elapsed < 1800*time.Millisecond || elapsed > 3500*time.Millisecond {
			t.Errorf("timeout probe elapsed = %v, expected ~2s", elapsed)
		}
		if rec.Code != http.StatusServiceUnavailable {
			t.Fatalf("GET /healthz on timeout status = %d, want %d; body=%s", rec.Code, http.StatusServiceUnavailable, rec.Body.String())
		}
		if got := rec.Header().Get("Content-Type"); got != contentTypeJSON {
			t.Errorf("Content-Type = %q, want %q", got, contentTypeJSON)
		}
		if got := rec.Header().Get("Cache-Control"); got != cacheControlNoStore {
			t.Errorf("Cache-Control = %q, want %q", got, cacheControlNoStore)
		}
		if got := rec.Header().Get(buildinfo.HeaderVersion); got != "0.1.0.42.9d6463c87" {
			t.Errorf("%s = %q, want %q", buildinfo.HeaderVersion, got, "0.1.0.42.9d6463c87")
		}
		if got := rec.Header().Get(buildinfo.HeaderCommit); got != "9d6463c87" {
			t.Errorf("%s = %q, want %q", buildinfo.HeaderCommit, got, "9d6463c87")
		}

		var payload map[string]any
		if err := json.Unmarshal(rec.Body.Bytes(), &payload); err != nil {
			t.Fatalf("decode 503 JSON: %v", err)
		}
		assertHealthKeys(t, payload, "down", "hugo-healthshim", "0.1.0.42.9d6463c87")
	})

	for _, status := range []int{http.StatusInternalServerError, http.StatusServiceUnavailable, http.StatusNotFound, http.StatusFound} {
		t.Run(fmt.Sprintf("upstream_non_2xx_%d", status), func(t *testing.T) {
			upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if status == http.StatusFound {
					w.Header().Set("Location", "/ok")
				}
				w.WriteHeader(status)
			}))
			defer upstream.Close()

			h, err := NewHandler(Config{
				ServiceName:       "hugo-healthshim",
				UpstreamURL:       upstream.URL,
				UpstreamHealthURL: upstream.URL + "/healthz",
			})
			if err != nil {
				t.Fatalf("NewHandler: %v", err)
			}

			rec := httptest.NewRecorder()
			h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/healthz", nil))
			if rec.Code != http.StatusServiceUnavailable {
				t.Fatalf("GET /healthz on upstream %d status = %d, want 503", status, rec.Code)
			}
			if got := rec.Header().Get(buildinfo.HeaderVersion); got != "0.1.0.42.9d6463c87" {
				t.Errorf("%s = %q, want %q", buildinfo.HeaderVersion, got, "0.1.0.42.9d6463c87")
			}
			if got := rec.Header().Get(buildinfo.HeaderCommit); got != "9d6463c87" {
				t.Errorf("%s = %q, want %q", buildinfo.HeaderCommit, got, "9d6463c87")
			}
			if got := rec.Header().Get("Cache-Control"); got != cacheControlNoStore {
				t.Errorf("Cache-Control = %q, want %q", got, cacheControlNoStore)
			}

			var payload map[string]any
			if err := json.Unmarshal(rec.Body.Bytes(), &payload); err != nil {
				t.Fatalf("decode 503 JSON: %v", err)
			}
			assertHealthKeys(t, payload, "down", "hugo-healthshim", "0.1.0.42.9d6463c87")

			// HEAD /healthz when down returns 503 with empty body and version headers.
			headRec := httptest.NewRecorder()
			h.ServeHTTP(headRec, httptest.NewRequest(http.MethodHead, "/healthz", nil))
			if headRec.Code != http.StatusServiceUnavailable {
				t.Fatalf("HEAD /healthz when down = %d, want 503", headRec.Code)
			}
			if headRec.Body.Len() != 0 {
				t.Errorf("HEAD /healthz when down wrote body (%d bytes)", headRec.Body.Len())
			}
			if got := headRec.Header().Get(buildinfo.HeaderVersion); got != "0.1.0.42.9d6463c87" {
				t.Errorf("HEAD %s = %q, want %q", buildinfo.HeaderVersion, got, "0.1.0.42.9d6463c87")
			}
		})
	}

	t.Run("upstream_unreachable_returns_503", func(t *testing.T) {
		ln, err := net.Listen("tcp", "127.0.0.1:0")
		if err != nil {
			t.Fatalf("listen: %v", err)
		}
		closedAddr := ln.Addr().String()
		_ = ln.Close()

		h, err := NewHandler(Config{
			ServiceName:       "hugo-healthshim",
			UpstreamURL:       "http://" + closedAddr,
			UpstreamHealthURL: "http://" + closedAddr + "/healthz",
		})
		if err != nil {
			t.Fatalf("NewHandler: %v", err)
		}

		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/healthz", nil))
		if rec.Code != http.StatusServiceUnavailable {
			t.Fatalf("GET /healthz on unreachable upstream = %d, want 503", rec.Code)
		}
		if got := rec.Header().Get(buildinfo.HeaderVersion); got != "0.1.0.42.9d6463c87" {
			t.Errorf("%s = %q, want %q", buildinfo.HeaderVersion, got, "0.1.0.42.9d6463c87")
		}
		var payload map[string]any
		if err := json.Unmarshal(rec.Body.Bytes(), &payload); err != nil {
			t.Fatalf("decode 503 JSON: %v", err)
		}
		assertHealthKeys(t, payload, "down", "hugo-healthshim", "0.1.0.42.9d6463c87")
	})

	t.Run("non_get_head_methods_return_405_problem_json", func(t *testing.T) {
		upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			w.WriteHeader(http.StatusOK)
		}))
		defer upstream.Close()

		h, err := NewHandler(Config{
			ServiceName:       "hugo-healthshim",
			UpstreamURL:       upstream.URL,
			UpstreamHealthURL: upstream.URL + "/healthz",
		})
		if err != nil {
			t.Fatalf("NewHandler: %v", err)
		}

		for _, method := range []string{http.MethodPost, http.MethodPut, http.MethodDelete, http.MethodPatch, http.MethodOptions} {
			rec := httptest.NewRecorder()
			h.ServeHTTP(rec, httptest.NewRequest(method, "/healthz", nil))
			if rec.Code != http.StatusMethodNotAllowed {
				t.Fatalf("%s /healthz status = %d, want 405", method, rec.Code)
			}
			if got := rec.Header().Get("Content-Type"); got != contentTypeProblemJSON {
				t.Errorf("%s Content-Type = %q, want %q", method, got, contentTypeProblemJSON)
			}
			if got := rec.Header().Get("Allow"); got != allowGetHead {
				t.Errorf("%s Allow = %q, want %q", method, got, allowGetHead)
			}
			if got := rec.Header().Get("Cache-Control"); got != cacheControlNoStore {
				t.Errorf("%s Cache-Control = %q, want %q", method, got, cacheControlNoStore)
			}
			if got := rec.Header().Get(buildinfo.HeaderVersion); got != "0.1.0.42.9d6463c87" {
				t.Errorf("%s %s = %q, want %q", method, buildinfo.HeaderVersion, got, "0.1.0.42.9d6463c87")
			}
			if got := rec.Header().Get(buildinfo.HeaderCommit); got != "9d6463c87" {
				t.Errorf("%s %s = %q, want %q", method, buildinfo.HeaderCommit, got, "9d6463c87")
			}
			var problem map[string]any
			if err := json.Unmarshal(rec.Body.Bytes(), &problem); err != nil {
				t.Fatalf("decode %s problem+json: %v", method, err)
			}
			if got := problem["code"]; got != codeMethodNotAllowed {
				t.Errorf("%s problem.code = %v, want %q", method, got, codeMethodNotAllowed)
			}
		}
	})
}

// AC-3: Given a deploy of this build, when https://hugo.localtest.me/health loads,
// then health-row-hugo-healthshim shows status UP and parity MATCH.
func TestAC3_HealthRowFleetContractAndSpecRegistration(t *testing.T) {
	stampTestVersion(t)

	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))
	defer upstream.Close()

	h, err := NewHandler(Config{
		ServiceName:       "hugo-healthshim",
		UpstreamURL:       upstream.URL,
		UpstreamHealthURL: upstream.URL + "/healthz",
	})
	if err != nil {
		t.Fatalf("NewHandler: %v", err)
	}

	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/healthz", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /healthz status = %d, want 200", rec.Code)
	}

	var row struct {
		Status    string `json:"status"`
		Service   string `json:"service"`
		Version   string `json:"version"`
		ShortHash string `json:"shortHash"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &row); err != nil {
		t.Fatalf("decode fleet row: %v", err)
	}

	// Evaluate VERSIONING.md V4/V8.4 fleet row parity rules for health-row-hugo-healthshim.
	refVer := buildinfo.FullVersion()
	refShort := buildinfo.ShortHash()
	isUp := row.Status == "ok"
	versionMatch := row.Version != "" && row.Version != "unreachable" &&
		(row.Version == refVer || (row.ShortHash != "" && row.ShortHash != "—" && row.ShortHash != "dev" && row.ShortHash == refShort))

	if row.Service != "hugo-healthshim" {
		t.Errorf("fleet row service = %q, want %q (renders health-row-hugo-healthshim)", row.Service, "hugo-healthshim")
	}
	if !isUp {
		t.Errorf("fleet row status = %q, want UP (status=ok)", row.Status)
	}
	if !versionMatch {
		t.Errorf("fleet row parity = DRIFT (row.version=%q refVer=%q), want MATCH", row.Version, refVer)
	}

	// Verify fleet-registry row and INFRA.md registration are present in living spec.
	root := repoRoot(t)
	versioningDoc, err := os.ReadFile(filepath.Join(root, "docs", "spec", "VERSIONING.md"))
	if err != nil {
		t.Fatalf("read VERSIONING.md: %v", err)
	}
	if !strings.Contains(string(versioningDoc), "`hugo-healthshim`") {
		t.Errorf("docs/spec/VERSIONING.md missing fleet-registry row for hugo-healthshim")
	}

	infraDoc, err := os.ReadFile(filepath.Join(root, "docs", "spec", "INFRA.md"))
	if err != nil {
		t.Fatalf("read INFRA.md: %v", err)
	}
	for _, needle := range []string{"`hugo-healthshim`", "/_shim/bifrost/healthz", "/_shim/healthshim/healthz", "15-healthshim.sh"} {
		if !strings.Contains(string(infraDoc), needle) {
			t.Errorf("docs/spec/INFRA.md missing %q", needle)
		}
	}
}

// AC-4: Verify: `curl -si https://hugo.localtest.me/_shim/bifrost/healthz` on the local stack
// returns 200 and an `X-Hugo-Version` header equal to `make version` — plus stamped binary
// `--version`, `--healthcheck`, Dockerfile, Compose service, Caddy route, and ready.d check.
func TestAC4_StampedBinaryVersionFlagHealthcheckAndInfraFiles(t *testing.T) {
	root := repoRoot(t)
	env := cleanSubprocessEnv()

	makeCmd := exec.Command("make", "--no-print-directory", "version")
	makeCmd.Dir = root
	makeCmd.Env = env
	makeOut, err := makeCmd.CombinedOutput()
	if err != nil {
		t.Fatalf("make version: %v\n%s", err, makeOut)
	}
	wantVersion := strings.TrimSpace(string(makeOut))
	if wantVersion == "" || wantVersion == "0.0.0.0.dev" {
		t.Fatalf("unexpected make version output: %q", wantVersion)
	}

	ldCmd := exec.Command(filepath.Join(root, "scripts", "buildinfo.sh"), "--ldflags")
	ldCmd.Dir = root
	ldCmd.Env = env
	ldOut, err := ldCmd.CombinedOutput()
	if err != nil {
		t.Fatalf("buildinfo.sh --ldflags: %v\n%s", err, ldOut)
	}
	ldflags := strings.TrimSpace(string(ldOut))

	goBin := os.Getenv("GO")
	if goBin == "" {
		goBin = "go"
	}
	binPath := filepath.Join(t.TempDir(), "hugo-healthshim")
	buildCmd := exec.Command(goBin, "build", "-trimpath", "-ldflags", "-s -w "+ldflags, "-o", binPath, "./cmd/hugo-healthshim")
	buildCmd.Dir = root
	buildCmd.Env = env
	if out, err := buildCmd.CombinedOutput(); err != nil {
		t.Fatalf("build stamped hugo-healthshim: %v\n%s", err, out)
	}

	// Verify --version and version subcommand match `make version` (INF-MAKE-BUILD AC-1 invariant).
	for _, flag := range []string{"--version", "version"} {
		vCmd := exec.Command(binPath, flag)
		vOut, err := vCmd.CombinedOutput()
		if err != nil {
			t.Fatalf("hugo-healthshim %s failed: %v\n%s", flag, err, vOut)
		}
		if got := strings.TrimSpace(string(vOut)); got != wantVersion {
			t.Errorf("hugo-healthshim %s = %q, want %q", flag, got, wantVersion)
		}
	}

	// Run stamped binary against a toggleable upstream and test /healthz + --healthcheck.
	var mu sync.Mutex
	healthy := true
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		ok := healthy
		mu.Unlock()
		if r.URL.Path == "/readyz" {
			if ok {
				w.WriteHeader(http.StatusOK)
			} else {
				w.WriteHeader(http.StatusServiceUnavailable)
			}
			return
		}
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte("proxied:" + r.URL.Path))
	}))
	defer upstream.Close()

	// Reserve a free port for the shim binary.
	probeLn, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("allocate free port: %v", err)
	}
	listenAddr := probeLn.Addr().String()
	_ = probeLn.Close()

	srvCmd := exec.Command(binPath)
	srvCmd.Env = append(append([]string(nil), env...),
		"LISTEN_ADDR="+listenAddr,
		"SERVICE_NAME=hugo-healthshim",
		"UPSTREAM_URL="+upstream.URL,
		"UPSTREAM_HEALTH_URL="+upstream.URL+"/readyz",
	)
	var stderrBuf bytes.Buffer
	srvCmd.Stderr = &stderrBuf
	if err := srvCmd.Start(); err != nil {
		t.Fatalf("start stamped hugo-healthshim: %v", err)
	}
	t.Cleanup(func() {
		_ = srvCmd.Process.Signal(os.Interrupt)
		done := make(chan error, 1)
		go func() { done <- srvCmd.Wait() }()
		select {
		case <-done:
		case <-time.After(3 * time.Second):
			_ = srvCmd.Process.Kill()
			<-done
		}
	})

	client := &http.Client{Timeout: 2 * time.Second}
	var resp *http.Response
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		resp, err = client.Get("http://" + listenAddr + "/healthz")
		if err == nil {
			break
		}
		time.Sleep(50 * time.Millisecond)
	}
	if err != nil {
		t.Fatalf("stamped hugo-healthshim did not become reachable: %v (stderr: %s)", err, stderrBuf.String())
	}
	body, _ := io.ReadAll(resp.Body)
	_ = resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		t.Fatalf("GET /healthz status = %d, want 200; body=%s", resp.StatusCode, body)
	}
	if got := resp.Header.Get(buildinfo.HeaderVersion); got != wantVersion {
		t.Errorf("X-Hugo-Version = %q, want %q", got, wantVersion)
	}

	// --healthcheck exits 0 when healthy.
	hcOK := exec.Command(binPath, "--healthcheck")
	hcOK.Env = append(append([]string(nil), env...), "LISTEN_ADDR="+listenAddr)
	if out, err := hcOK.CombinedOutput(); err != nil {
		t.Fatalf("--healthcheck when healthy failed: %v\n%s", err, out)
	}

	// Flip upstream down -> --healthcheck exits non-zero.
	mu.Lock()
	healthy = false
	mu.Unlock()
	hcDown := exec.Command(binPath, "--healthcheck")
	hcDown.Env = append(append([]string(nil), env...), "LISTEN_ADDR="+listenAddr)
	if err := hcDown.Run(); err == nil {
		t.Errorf("--healthcheck exited 0 when upstream was unhealthy, want non-zero")
	}

	// Verify Dockerfile, Compose service, Caddy route, and ready.d check exist with required invariants.
	dockerfileBytes, err := os.ReadFile(filepath.Join(root, "deploy", "docker", "healthshim.Dockerfile"))
	if err != nil {
		t.Fatalf("read healthshim.Dockerfile: %v", err)
	}
	dockerfile := string(dockerfileBytes)
	for _, needle := range []string{
		`test "$(./scripts/buildinfo.sh --version)" = "$VERSION"`,
		"org.opencontainers.image.version",
		"org.opencontainers.image.revision",
		"org.opencontainers.image.created",
		"ARG VERSION",
		"ARG BUILD_NUMBER",
		"ARG COMMIT_HASH",
		"ARG BUILD_DATE",
	} {
		if !strings.Contains(dockerfile, needle) {
			t.Errorf("deploy/docker/healthshim.Dockerfile missing %q", needle)
		}
	}

	for _, rel := range []string{
		filepath.Join("deploy", "compose", "services.d", "healthshim.yaml"),
		filepath.Join("deploy", "compose", "routes.d", "healthshim.caddy"),
		filepath.Join("scripts", "ready.d", "15-healthshim.sh"),
		filepath.Join("make", "stack", "healthshim.mk"),
	} {
		if _, err := os.Stat(filepath.Join(root, rel)); err != nil {
			t.Errorf("expected infra deliverable %s to exist: %v", rel, err)
		}
	}
}

// AC-5: Reverse-proxy passthrough (headers, body, query, status, SSE streaming) and concurrency.
func TestAC5_ReverseProxyPassthroughStreamingAndConcurrency(t *testing.T) {
	stampTestVersion(t)

	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/readyz":
			w.WriteHeader(http.StatusOK)
		case "/v1/chat/completions":
			body, _ := io.ReadAll(r.Body)
			w.Header().Set("Content-Type", "application/json")
			w.Header().Set("X-Upstream-Echo", r.Header.Get("X-Custom-Header"))
			w.Header().Set("X-Upstream-VK", r.Header.Get("x-bf-vk"))
			w.WriteHeader(http.StatusCreated)
			_, _ = fmt.Fprintf(w, `{"method":%q,"query":%q,"body":%q}`, r.Method, r.URL.RawQuery, string(body))
		case "/v1/stream":
			flusher, ok := w.(http.Flusher)
			if !ok {
				http.Error(w, "no flusher", http.StatusInternalServerError)
				return
			}
			w.Header().Set("Content-Type", "text/event-stream")
			w.Header().Set("Cache-Control", "no-cache")
			w.WriteHeader(http.StatusOK)
			_, _ = fmt.Fprint(w, "data: chunk-1\n\n")
			flusher.Flush()
			time.Sleep(50 * time.Millisecond)
			_, _ = fmt.Fprint(w, "data: chunk-2\n\n")
			flusher.Flush()
		default:
			http.NotFound(w, r)
		}
	}))
	defer upstream.Close()

	h, err := NewHandler(Config{
		ServiceName:       "hugo-bifrost",
		UpstreamURL:       upstream.URL,
		UpstreamHealthURL: upstream.URL + "/readyz",
	})
	if err != nil {
		t.Fatalf("NewHandler: %v", err)
	}

	shimSrv := httptest.NewServer(h)
	defer shimSrv.Close()

	t.Run("passthrough_headers_body_query_and_status", func(t *testing.T) {
		req, err := http.NewRequest(http.MethodPost, shimSrv.URL+"/v1/chat/completions?stream=false&model=gpt", strings.NewReader(`{"hello":"world"}`))
		if err != nil {
			t.Fatalf("new request: %v", err)
		}
		req.Header.Set("X-Custom-Header", "trace-abc")
		req.Header.Set("x-bf-vk", "local-dev-vk")

		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatalf("proxy POST: %v", err)
		}
		defer resp.Body.Close()

		if resp.StatusCode != http.StatusCreated {
			t.Fatalf("proxy status = %d, want 201", resp.StatusCode)
		}
		if got := resp.Header.Get("X-Upstream-Echo"); got != "trace-abc" {
			t.Errorf("X-Upstream-Echo = %q, want %q", got, "trace-abc")
		}
		if got := resp.Header.Get("X-Upstream-VK"); got != "local-dev-vk" {
			t.Errorf("X-Upstream-VK = %q, want %q", got, "local-dev-vk")
		}
		if got := resp.Header.Get(buildinfo.HeaderVersion); got != "0.1.0.42.9d6463c87" {
			t.Errorf("proxy %s = %q, want %q", buildinfo.HeaderVersion, got, "0.1.0.42.9d6463c87")
		}
		if got := resp.Header.Get(buildinfo.HeaderCommit); got != "9d6463c87" {
			t.Errorf("proxy %s = %q, want %q", buildinfo.HeaderCommit, got, "9d6463c87")
		}

		var echoed map[string]string
		if err := json.NewDecoder(resp.Body).Decode(&echoed); err != nil {
			t.Fatalf("decode echoed JSON: %v", err)
		}
		if echoed["method"] != http.MethodPost || echoed["query"] != "stream=false&model=gpt" || echoed["body"] != `{"hello":"world"}` {
			t.Errorf("unexpected echoed payload: %#v", echoed)
		}
	})

	t.Run("sse_streaming_flushes_incrementally", func(t *testing.T) {
		resp, err := http.Get(shimSrv.URL + "/v1/stream")
		if err != nil {
			t.Fatalf("GET /v1/stream: %v", err)
		}
		defer resp.Body.Close()

		if resp.StatusCode != http.StatusOK {
			t.Fatalf("SSE status = %d, want 200", resp.StatusCode)
		}
		if got := resp.Header.Get("Content-Type"); got != "text/event-stream" {
			t.Errorf("SSE Content-Type = %q, want text/event-stream", got)
		}

		scanner := bufio.NewScanner(resp.Body)
		var chunks []string
		for scanner.Scan() {
			line := scanner.Text()
			if strings.HasPrefix(line, "data: ") {
				chunks = append(chunks, line)
			}
		}
		if err := scanner.Err(); err != nil {
			t.Fatalf("scan SSE: %v", err)
		}
		if len(chunks) != 2 || chunks[0] != "data: chunk-1" || chunks[1] != "data: chunk-2" {
			t.Errorf("SSE chunks = %v, want [data: chunk-1, data: chunk-2]", chunks)
		}
	})

	t.Run("concurrent_healthz_and_proxy_requests", func(t *testing.T) {
		var wg sync.WaitGroup
		for i := range 20 {
			wg.Add(1)
			go func(idx int) {
				defer wg.Done()
				var u string
				var wantStatus int
				if idx%2 == 0 {
					u = shimSrv.URL + "/healthz"
					wantStatus = http.StatusOK
				} else {
					u = shimSrv.URL + "/v1/chat/completions"
					wantStatus = http.StatusCreated
				}
				resp, err := http.Get(u)
				if err != nil {
					t.Errorf("concurrent GET %s: %v", u, err)
					return
				}
				_, _ = io.Copy(io.Discard, resp.Body)
				_ = resp.Body.Close()
				if resp.StatusCode != wantStatus {
					t.Errorf("concurrent GET %s status = %d, want %d", u, resp.StatusCode, wantStatus)
				}
				if got := resp.Header.Get(buildinfo.HeaderVersion); got != "0.1.0.42.9d6463c87" {
					t.Errorf("concurrent %s = %q", buildinfo.HeaderVersion, got)
				}
			}(i)
		}
		wg.Wait()
	})
}
