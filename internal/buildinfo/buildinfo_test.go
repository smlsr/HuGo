package buildinfo

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"runtime/debug"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"
)

const (
	helperEnvKey     = "HUGO_BUILDINFO_SERVE_HEALTHZ"
	helperServiceKey = "HUGO_BUILDINFO_SERVICE"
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

func TestMain(m *testing.M) {
	if os.Getenv(helperEnvKey) == "1" {
		if err := runHealthzHelper(); err != nil {
			fmt.Fprintf(os.Stderr, "healthz helper error: %v\n", err)
			os.Exit(1)
		}
		return
	}
	os.Exit(m.Run())
}

func runHealthzHelper() error {
	service := os.Getenv(helperServiceKey)
	if service == "" {
		service = "hugo-cloud-api"
	}
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return err
	}
	defer ln.Close()

	mux := http.NewServeMux()
	mux.Handle("/healthz", Handler(service))
	srv := &http.Server{Handler: mux}

	serveErr := make(chan error, 1)
	go func() {
		err := srv.Serve(ln)
		if err != nil && err != http.ErrServerClosed {
			serveErr <- err
		}
		close(serveErr)
	}()

	fmt.Fprintf(os.Stdout, "http://%s\n", ln.Addr().String())
	_, _ = io.Copy(io.Discard, os.Stdin)

	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	_ = srv.Shutdown(ctx)
	return <-serveErr
}

func saveBuildInfo(t *testing.T) {
	t.Helper()
	origVersion := Version
	origBaseVersion := BaseVersion
	origBuildNumber := BuildNumber
	origCommitHash := CommitHash
	origBuildDate := BuildDate
	origReadBuildInfo := readBuildInfo
	origNowFunc := nowFunc

	t.Cleanup(func() {
		Version = origVersion
		BaseVersion = origBaseVersion
		BuildNumber = origBuildNumber
		CommitHash = origCommitHash
		BuildDate = origBuildDate
		readBuildInfo = origReadBuildInfo
		nowFunc = origNowFunc
	})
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

func envWithout(env []string, drop ...string) []string {
	blocked := make(map[string]struct{}, len(drop))
	for _, k := range drop {
		blocked[k] = struct{}{}
	}
	out := make([]string, 0, len(env))
	for _, kv := range env {
		key, _, _ := strings.Cut(kv, "=")
		if _, skip := blocked[key]; skip {
			continue
		}
		out = append(out, kv)
	}
	return out
}

func cleanSubprocessEnv() []string {
	return envWithout(
		os.Environ(),
		"GIT_DIR",
		"GIT_WORK_TREE",
		"GIT_INDEX_FILE",
		"GIT_OBJECT_DIRECTORY",
		"GIT_ALTERNATE_OBJECT_DIRECTORIES",
		"GIT_COMMON_DIR",
		"MAKEFLAGS",
		"MFLAGS",
		"MAKEOVERRIDES",
		"BUILDINFO_ROOT",
		"BUILD_NUMBER",
		"GITHUB_RUN_NUMBER",
		"RELEASE_SHA",
		"COMMIT_HASH",
		"GITHUB_SHA",
		"BUILD_DATE",
	)
}

type lockedBuffer struct {
	mu  sync.Mutex
	buf strings.Builder
}

func (b *lockedBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.Write(p)
}

func (b *lockedBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.String()
}

func TestAC1_StampedBinaryHealthzMatchesMakeVersion(t *testing.T) {
	root := repoRoot(t)
	env := cleanSubprocessEnv()

	makeCmd := exec.Command("make", "--no-print-directory", "version")
	makeCmd.Dir = root
	makeCmd.Env = env
	makeOut, err := makeCmd.CombinedOutput()
	if err != nil {
		t.Fatalf("make version failed: %v\n%s", err, makeOut)
	}
	wantVersion := strings.TrimSpace(string(makeOut))
	if wantVersion == "" {
		t.Fatalf("make version returned empty output")
	}
	if wantVersion == "0.0.0.0.dev" {
		t.Fatalf("expected stamped repo version from make version, got %q", wantVersion)
	}
	parts := strings.Split(wantVersion, ".")
	if len(parts) != versionParts {
		t.Fatalf("make version %q is not 5-part", wantVersion)
	}
	wantBaseVersion := strings.Join(parts[:3], ".")
	wantBuildNumber := parts[3]
	wantShortHash := parts[4]

	ldCmd := exec.Command(filepath.Join(root, "scripts", "buildinfo.sh"), "--ldflags")
	ldCmd.Dir = root
	ldCmd.Env = env
	ldOut, err := ldCmd.CombinedOutput()
	if err != nil {
		t.Fatalf("scripts/buildinfo.sh --ldflags failed: %v\n%s", err, ldOut)
	}
	ldflags := strings.TrimSpace(string(ldOut))
	if ldflags == "" {
		t.Fatalf("scripts/buildinfo.sh --ldflags returned empty output")
	}

	goBin := os.Getenv("GO")
	if goBin == "" {
		goBin = "go"
	}
	binPath := filepath.Join(t.TempDir(), "healthz-stamped.test")
	buildCmd := exec.Command(goBin, "test", "-c", "-trimpath", "-ldflags", ldflags, "-o", binPath, "./internal/buildinfo")
	buildCmd.Dir = root
	buildCmd.Env = env
	if out, err := buildCmd.CombinedOutput(); err != nil {
		t.Fatalf("build stamped test binary failed: %v\n%s", err, out)
	}

	const serviceName = "hugo-cloud-api"
	srvCmd := exec.Command(binPath)
	srvCmd.Dir = root
	srvCmd.Env = append(append([]string(nil), env...), helperEnvKey+"=1", helperServiceKey+"="+serviceName)

	stdin, err := srvCmd.StdinPipe()
	if err != nil {
		t.Fatalf("stdin pipe: %v", err)
	}
	stdout, err := srvCmd.StdoutPipe()
	if err != nil {
		t.Fatalf("stdout pipe: %v", err)
	}
	var stderrBuf lockedBuffer
	srvCmd.Stderr = &stderrBuf

	if err := srvCmd.Start(); err != nil {
		t.Fatalf("start stamped binary: %v", err)
	}
	t.Cleanup(func() {
		_ = stdin.Close()
		done := make(chan error, 1)
		go func() { done <- srvCmd.Wait() }()
		select {
		case <-done:
		case <-time.After(3 * time.Second):
			_ = srvCmd.Process.Kill()
			<-done
		}
	})

	lineCh := make(chan string, 1)
	errCh := make(chan error, 1)
	go func() {
		scanner := bufio.NewScanner(stdout)
		if scanner.Scan() {
			lineCh <- strings.TrimSpace(scanner.Text())
			return
		}
		if err := scanner.Err(); err != nil {
			errCh <- err
			return
		}
		errCh <- io.EOF
	}()

	var baseURL string
	select {
	case baseURL = <-lineCh:
	case err := <-errCh:
		t.Fatalf("stamped binary failed to report listen URL: %v (stderr: %s)", err, stderrBuf.String())
	case <-time.After(5 * time.Second):
		t.Fatalf("timed out waiting for stamped binary listen URL (stderr: %s)", stderrBuf.String())
	}

	client := &http.Client{Timeout: 5 * time.Second}

	// Verify GET /healthz.
	resp, err := client.Get(baseURL + "/healthz")
	if err != nil {
		t.Fatalf("GET /healthz failed: %v", err)
	}
	bodyBytes, readErr := io.ReadAll(resp.Body)
	_ = resp.Body.Close()
	if readErr != nil {
		t.Fatalf("read GET /healthz body: %v", readErr)
	}

	if resp.StatusCode != http.StatusOK {
		t.Fatalf("GET /healthz status = %d, want %d; body=%s", resp.StatusCode, http.StatusOK, bodyBytes)
	}
	if got := resp.Header.Get("Content-Type"); got != contentTypeJSON {
		t.Errorf("GET /healthz Content-Type = %q, want %q", got, contentTypeJSON)
	}
	if got := resp.Header.Get("Cache-Control"); got != cacheControlNoStore {
		t.Errorf("GET /healthz Cache-Control = %q, want %q", got, cacheControlNoStore)
	}
	if got := resp.Header.Get(HeaderVersion); got != wantVersion {
		t.Errorf("GET /healthz %s = %q, want %q", HeaderVersion, got, wantVersion)
	}
	if got := resp.Header.Get(HeaderCommit); got != wantShortHash {
		t.Errorf("GET /healthz %s = %q, want %q", HeaderCommit, got, wantShortHash)
	}

	var payload map[string]any
	if err := json.Unmarshal(bodyBytes, &payload); err != nil {
		t.Fatalf("decode GET /healthz JSON: %v; body=%s", err, bodyBytes)
	}
	for _, key := range expectedHealthKeys {
		val, ok := payload[key]
		if !ok {
			t.Errorf("GET /healthz body missing HealthMap key %q", key)
			continue
		}
		strVal, isStr := val.(string)
		if !isStr || strVal == "" {
			t.Errorf("GET /healthz key %q = %#v, want non-empty string", key, val)
		}
	}
	if got := payload["status"]; got != "ok" {
		t.Errorf("GET /healthz status field = %v, want %q", got, "ok")
	}
	if got := payload["service"]; got != serviceName {
		t.Errorf("GET /healthz service field = %v, want %q", got, serviceName)
	}
	if got := payload["version"]; got != wantVersion {
		t.Errorf("GET /healthz version field = %v, want %q", got, wantVersion)
	}
	if got := payload["baseVersion"]; got != wantBaseVersion {
		t.Errorf("GET /healthz baseVersion field = %v, want %q", got, wantBaseVersion)
	}
	if got := payload["build"]; got != wantBuildNumber {
		t.Errorf("GET /healthz build field = %v, want %q", got, wantBuildNumber)
	}
	if got := payload["shortHash"]; got != wantShortHash {
		t.Errorf("GET /healthz shortHash field = %v, want %q", got, wantShortHash)
	}
	if payload["hash"] != payload["commit"] {
		t.Errorf("GET /healthz hash (%v) != commit (%v)", payload["hash"], payload["commit"])
	}
	if commitStr, ok := payload["commit"].(string); ok && wantShortHash != devHash {
		if !strings.HasPrefix(commitStr, wantShortHash) || len(commitStr) != 40 {
			t.Errorf("GET /healthz commit = %q, want 40-char SHA starting with %q", commitStr, wantShortHash)
		}
	}
	if got := payload["runtime"]; got != runtime.Version() {
		t.Errorf("GET /healthz runtime = %v, want %q", got, runtime.Version())
	}
	if got := payload["os"]; got != runtime.GOOS+"/"+runtime.GOARCH {
		t.Errorf("GET /healthz os = %v, want %q", got, runtime.GOOS+"/"+runtime.GOARCH)
	}
	if buildDate, ok := payload["buildDate"].(string); ok {
		if _, err := time.Parse(timeLayout, buildDate); err != nil {
			t.Errorf("GET /healthz buildDate %q invalid RFC 3339 UTC: %v", buildDate, err)
		}
	}
	if started, ok := payload["startedAt"].(string); ok {
		if _, err := time.Parse(timeLayout, started); err != nil {
			t.Errorf("GET /healthz startedAt %q invalid RFC 3339 UTC: %v", started, err)
		}
	}
	if uptimeStr, ok := payload["uptimeSec"].(string); ok {
		n, err := strconv.ParseInt(uptimeStr, 10, 64)
		if err != nil || n < 0 {
			t.Errorf("GET /healthz uptimeSec = %q, want non-negative integer", uptimeStr)
		}
	}

	// Verify HEAD /healthz on the stamped binary returns identical headers and no body.
	headResp, err := client.Head(baseURL + "/healthz")
	if err != nil {
		t.Fatalf("HEAD /healthz failed: %v", err)
	}
	headBody, headReadErr := io.ReadAll(headResp.Body)
	_ = headResp.Body.Close()
	if headReadErr != nil {
		t.Fatalf("read HEAD /healthz body: %v", headReadErr)
	}
	if headResp.StatusCode != http.StatusOK {
		t.Fatalf("HEAD /healthz status = %d, want %d", headResp.StatusCode, http.StatusOK)
	}
	if len(headBody) != 0 {
		t.Errorf("HEAD /healthz returned non-empty body (%d bytes): %q", len(headBody), headBody)
	}
	for _, hdr := range []string{"Content-Type", "Cache-Control", HeaderVersion, HeaderCommit} {
		if got, want := headResp.Header.Get(hdr), resp.Header.Get(hdr); got != want {
			t.Errorf("HEAD /healthz header %s = %q, want %q (matching GET)", hdr, got, want)
		}
	}

	// Verify POST /healthz on the stamped binary returns 405 problem+json with stamped headers.
	postResp, err := client.Post(baseURL+"/healthz", "application/json", nil)
	if err != nil {
		t.Fatalf("POST /healthz failed: %v", err)
	}
	postBody, postReadErr := io.ReadAll(postResp.Body)
	_ = postResp.Body.Close()
	if postReadErr != nil {
		t.Fatalf("read POST /healthz body: %v", postReadErr)
	}
	if postResp.StatusCode != http.StatusMethodNotAllowed {
		t.Fatalf("POST /healthz status = %d, want %d; body=%s", postResp.StatusCode, http.StatusMethodNotAllowed, postBody)
	}
	if got := postResp.Header.Get("Content-Type"); got != contentTypeProblemJSON {
		t.Errorf("POST /healthz Content-Type = %q, want %q", got, contentTypeProblemJSON)
	}
	if got := postResp.Header.Get("Allow"); got != allowGetHead {
		t.Errorf("POST /healthz Allow = %q, want %q", got, allowGetHead)
	}
	if got := postResp.Header.Get("Cache-Control"); got != cacheControlNoStore {
		t.Errorf("POST /healthz Cache-Control = %q, want %q", got, cacheControlNoStore)
	}
	if got := postResp.Header.Get(HeaderVersion); got != wantVersion {
		t.Errorf("POST /healthz %s = %q, want %q", HeaderVersion, got, wantVersion)
	}
	if got := postResp.Header.Get(HeaderCommit); got != wantShortHash {
		t.Errorf("POST /healthz %s = %q, want %q", HeaderCommit, got, wantShortHash)
	}
	var problem map[string]any
	if err := json.Unmarshal(postBody, &problem); err != nil {
		t.Fatalf("decode POST /healthz JSON: %v; body=%s", err, postBody)
	}
	if got := problem["code"]; got != codeMethodNotAllowed {
		t.Errorf("POST /healthz problem.code = %v, want %q", got, codeMethodNotAllowed)
	}
}

func TestAC2_PostHealthzReturns405WithProblemJSONAndVersionHeaders(t *testing.T) {
	saveBuildInfo(t)
	Version = "1.1.0.184.9d6463c87"
	BaseVersion = "1.1.0"
	BuildNumber = "184"
	CommitHash = "9d6463c87ba2689428e5228e939e458c44136826"
	BuildDate = "2026-10-27T14:00:00Z"

	h := Handler("hugo-cloud-api")

	for _, method := range []string{
		http.MethodPost,
		http.MethodPut,
		http.MethodDelete,
		http.MethodPatch,
		http.MethodOptions,
	} {
		t.Run(method, func(t *testing.T) {
			req := httptest.NewRequest(method, "/healthz", nil)
			rec := httptest.NewRecorder()
			h.ServeHTTP(rec, req)

			res := rec.Result()
			defer res.Body.Close()

			if res.StatusCode != http.StatusMethodNotAllowed {
				t.Fatalf("%s /healthz status = %d, want %d", method, res.StatusCode, http.StatusMethodNotAllowed)
			}
			if got := res.Header.Get("Content-Type"); got != contentTypeProblemJSON {
				t.Errorf("%s /healthz Content-Type = %q, want %q", method, got, contentTypeProblemJSON)
			}
			if got := res.Header.Get("Allow"); got != allowGetHead {
				t.Errorf("%s /healthz Allow = %q, want %q", method, got, allowGetHead)
			}
			if got := res.Header.Get("Cache-Control"); got != cacheControlNoStore {
				t.Errorf("%s /healthz Cache-Control = %q, want %q", method, got, cacheControlNoStore)
			}
			if got := res.Header.Get(HeaderVersion); got != "1.1.0.184.9d6463c87" {
				t.Errorf("%s /healthz %s = %q, want %q", method, HeaderVersion, got, "1.1.0.184.9d6463c87")
			}
			if got := res.Header.Get(HeaderCommit); got != "9d6463c87" {
				t.Errorf("%s /healthz %s = %q, want %q", method, HeaderCommit, got, "9d6463c87")
			}

			var problem map[string]any
			if err := json.NewDecoder(res.Body).Decode(&problem); err != nil {
				t.Fatalf("decode %s /healthz problem+json: %v", method, err)
			}
			if got := problem["type"]; got != "about:blank" {
				t.Errorf("problem.type = %v, want %q", got, "about:blank")
			}
			if got := problem["title"]; got != "Method Not Allowed" {
				t.Errorf("problem.title = %v, want %q", got, "Method Not Allowed")
			}
			if got := problem["status"]; got != float64(http.StatusMethodNotAllowed) {
				t.Errorf("problem.status = %v, want %d", got, http.StatusMethodNotAllowed)
			}
			if got := problem["code"]; got != codeMethodNotAllowed {
				t.Errorf("problem.code = %v, want %q", got, codeMethodNotAllowed)
			}
			if detail, ok := problem["detail"].(string); !ok || detail == "" {
				t.Errorf("problem.detail = %#v, want non-empty string", problem["detail"])
			}
		})
	}
}

func TestAC3_CompositionUnstampedAndHandlerContracts(t *testing.T) {
	t.Run("unstamped_defaults_give_0_0_0_0_dev", func(t *testing.T) {
		saveBuildInfo(t)
		readBuildInfo = func() (*debug.BuildInfo, bool) { return nil, false }

		if Version != "dev" || BaseVersion != "0.0.0" || BuildNumber != "0" || CommitHash != "unknown" || BuildDate != "unknown" {
			t.Fatalf("unexpected default vars: Version=%q BaseVersion=%q BuildNumber=%q CommitHash=%q BuildDate=%q",
				Version, BaseVersion, BuildNumber, CommitHash, BuildDate)
		}
		if got := FullVersion(); got != "0.0.0.0.dev" {
			t.Errorf("FullVersion() = %q, want %q", got, "0.0.0.0.dev")
		}
		if got := ShortHash(); got != "dev" {
			t.Errorf("ShortHash() = %q, want %q", got, "dev")
		}
		if got := Commit(); got != "unknown" {
			t.Errorf("Commit() = %q, want %q", got, "unknown")
		}
		if got := Built(); got != "unknown" {
			t.Errorf("Built() = %q, want %q", got, "unknown")
		}
	})

	t.Run("five_part_passthrough", func(t *testing.T) {
		saveBuildInfo(t)
		readBuildInfo = func() (*debug.BuildInfo, bool) { return nil, false }
		Version = "1.1.0.184.9d6463c87"
		BaseVersion = "0.0.0"
		BuildNumber = "0"
		CommitHash = "unknown"

		if got := FullVersion(); got != "1.1.0.184.9d6463c87" {
			t.Errorf("FullVersion() = %q, want %q", got, "1.1.0.184.9d6463c87")
		}
	})

	t.Run("three_part_composition", func(t *testing.T) {
		saveBuildInfo(t)
		readBuildInfo = func() (*debug.BuildInfo, bool) { return nil, false }
		Version = "0.1.0"
		BaseVersion = "0.1.0"
		BuildNumber = "42"
		CommitHash = "9d6463c87ba2689428e5228e939e458c44136826"

		if got := FullVersion(); got != "0.1.0.42.9d6463c87" {
			t.Errorf("FullVersion() = %q, want %q", got, "0.1.0.42.9d6463c87")
		}
		if got := ShortHash(); got != "9d6463c87" {
			t.Errorf("ShortHash() = %q, want %q", got, "9d6463c87")
		}
	})

	t.Run("dev_composition_with_uppercase_commit", func(t *testing.T) {
		saveBuildInfo(t)
		readBuildInfo = func() (*debug.BuildInfo, bool) { return nil, false }
		Version = "dev"
		BaseVersion = "0.2.0"
		BuildNumber = "15"
		CommitHash = "ABCDEF1234567890"

		if got := Commit(); got != "abcdef1234567890" {
			t.Errorf("Commit() = %q, want %q", got, "abcdef1234567890")
		}
		if got := ShortHash(); got != "abcdef123" {
			t.Errorf("ShortHash() = %q, want %q", got, "abcdef123")
		}
		if got := FullVersion(); got != "0.2.0.15.abcdef123" {
			t.Errorf("FullVersion() = %q, want %q", got, "0.2.0.15.abcdef123")
		}
	})

	t.Run("empty_vars_fall_back_to_0_0_0_0_dev", func(t *testing.T) {
		saveBuildInfo(t)
		readBuildInfo = func() (*debug.BuildInfo, bool) { return nil, false }
		Version = ""
		BaseVersion = ""
		BuildNumber = ""
		CommitHash = ""
		BuildDate = ""

		if got := FullVersion(); got != "0.0.0.0.dev" {
			t.Errorf("FullVersion() = %q, want %q", got, "0.0.0.0.dev")
		}
		if got := ShortHash(); got != "dev" {
			t.Errorf("ShortHash() = %q, want %q", got, "dev")
		}
		if got := Commit(); got != "unknown" {
			t.Errorf("Commit() = %q, want %q", got, "unknown")
		}
		if got := Built(); got != "unknown" {
			t.Errorf("Built() = %q, want %q", got, "unknown")
		}
	})

	t.Run("short_commit_and_malformed_five_part", func(t *testing.T) {
		saveBuildInfo(t)
		readBuildInfo = func() (*debug.BuildInfo, bool) { return nil, false }
		Version = "1.2.3.4."
		BaseVersion = "1.2.3"
		BuildNumber = "4"
		CommitHash = "abc123"

		if got := ShortHash(); got != "abc123" {
			t.Errorf("ShortHash() = %q, want %q", got, "abc123")
		}
		if got := FullVersion(); got != "1.2.3.4.abc123" {
			t.Errorf("FullVersion() = %q, want %q", got, "1.2.3.4.abc123")
		}
	})

	t.Run("vcs_fallback_when_commit_and_date_unknown", func(t *testing.T) {
		saveBuildInfo(t)
		Version = "dev"
		BaseVersion = "0.1.0"
		BuildNumber = "9"
		CommitHash = "unknown"
		BuildDate = "unknown"
		readBuildInfo = func() (*debug.BuildInfo, bool) {
			return &debug.BuildInfo{
				Settings: []debug.BuildSetting{
					{Key: "vcs.revision", Value: "11223344556677889900aabbccddeeff00112233"},
					{Key: "vcs.time", Value: "2026-10-27T14:00:00Z"},
				},
			}, true
		}

		if got := Commit(); got != "11223344556677889900aabbccddeeff00112233" {
			t.Errorf("Commit() = %q, want vcs.revision", got)
		}
		if got := ShortHash(); got != "112233445" {
			t.Errorf("ShortHash() = %q, want %q", got, "112233445")
		}
		if got := Built(); got != "2026-10-27T14:00:00Z" {
			t.Errorf("Built() = %q, want vcs.time", got)
		}
		if got := FullVersion(); got != "0.1.0.9.112233445" {
			t.Errorf("FullVersion() = %q, want %q", got, "0.1.0.9.112233445")
		}
	})

	t.Run("explicit_stamp_overrides_vcs", func(t *testing.T) {
		saveBuildInfo(t)
		CommitHash = "deadbeef0123456789abcdef0123456789abcdef"
		BuildDate = "2026-12-01T00:00:00Z"
		readBuildInfo = func() (*debug.BuildInfo, bool) {
			return &debug.BuildInfo{
				Settings: []debug.BuildSetting{
					{Key: "vcs.revision", Value: "0000000000000000000000000000000000000000"},
					{Key: "vcs.time", Value: "2020-01-01T00:00:00Z"},
				},
			}, true
		}

		if got := Commit(); got != "deadbeef0123456789abcdef0123456789abcdef" {
			t.Errorf("Commit() = %q, want stamped commit", got)
		}
		if got := Built(); got != "2026-12-01T00:00:00Z" {
			t.Errorf("Built() = %q, want stamped buildDate", got)
		}
	})

	t.Run("health_map_uptime_and_hostname", func(t *testing.T) {
		saveBuildInfo(t)
		Version = "1.1.0.184.9d6463c87"
		BaseVersion = "1.1.0"
		BuildNumber = "184"
		CommitHash = "9d6463c87ba2689428e5228e939e458c44136826"
		BuildDate = "2026-10-27T14:00:00Z"
		nowFunc = func() time.Time { return startedMono.Add(3600 * time.Second) }

		if got := StartedAt(); got.Location() != time.UTC || got.Nanosecond() != 0 {
			t.Errorf("StartedAt() = %v, want UTC truncated to seconds", got)
		}
		if got := UptimeSeconds(); got != 3600 {
			t.Errorf("UptimeSeconds() = %d, want 3600", got)
		}

		hm := HealthMap("hugo-cloud-worker")
		if len(hm) != len(expectedHealthKeys) {
			t.Errorf("HealthMap key count = %d, want %d", len(hm), len(expectedHealthKeys))
		}
		for _, k := range expectedHealthKeys {
			if _, ok := hm[k]; !ok {
				t.Errorf("HealthMap missing key %q", k)
			}
		}
		if hm["service"] != "hugo-cloud-worker" {
			t.Errorf("HealthMap[service] = %v, want hugo-cloud-worker", hm["service"])
		}
		if hm["uptimeSec"] != "3600" {
			t.Errorf("HealthMap[uptimeSec] = %v, want 3600", hm["uptimeSec"])
		}
		if h1, h2 := Hostname(), Hostname(); h1 == "" || h1 != h2 {
			t.Errorf("Hostname() unstable or empty: %q vs %q", h1, h2)
		}

		// Negative elapsed time clamps to 0.
		nowFunc = func() time.Time { return startedMono.Add(-5 * time.Second) }
		if got := UptimeSeconds(); got != 0 {
			t.Errorf("UptimeSeconds() under backward clock = %d, want 0", got)
		}
	})

	t.Run("handler_get_and_head_headers_and_body", func(t *testing.T) {
		saveBuildInfo(t)
		Version = "0.1.0.12.a1b2c3d4e"
		BaseVersion = "0.1.0"
		BuildNumber = "12"
		CommitHash = "a1b2c3d4e5f6a1b2c3d4e5f6a1b2c3d4e5f6a1b2"
		BuildDate = "2026-10-27T14:00:00Z"

		h := Handler("hugo-cloud-api")

		getRec := httptest.NewRecorder()
		h.ServeHTTP(getRec, httptest.NewRequest(http.MethodGet, "/healthz", nil))

		headRec := httptest.NewRecorder()
		h.ServeHTTP(headRec, httptest.NewRequest(http.MethodHead, "/healthz", nil))

		if getRec.Code != http.StatusOK {
			t.Fatalf("GET status = %d, want 200", getRec.Code)
		}
		if headRec.Code != http.StatusOK {
			t.Fatalf("HEAD status = %d, want 200", headRec.Code)
		}
		if headRec.Body.Len() != 0 {
			t.Errorf("HEAD wrote body (%d bytes): %q", headRec.Body.Len(), headRec.Body.String())
		}

		// Exact header parity between GET and HEAD.
		if len(getRec.Header()) != len(headRec.Header()) {
			t.Errorf("GET headers (%v) and HEAD headers (%v) differ in length", getRec.Header(), headRec.Header())
		}
		for k, wantVals := range getRec.Header() {
			gotVals := headRec.Header().Values(k)
			if strings.Join(gotVals, ",") != strings.Join(wantVals, ",") {
				t.Errorf("HEAD header %s = %v, want %v (matching GET)", k, gotVals, wantVals)
			}
		}

		if got := getRec.Header().Get("Content-Type"); got != contentTypeJSON {
			t.Errorf("Content-Type = %q, want %q", got, contentTypeJSON)
		}
		if got := getRec.Header().Get("Cache-Control"); got != cacheControlNoStore {
			t.Errorf("Cache-Control = %q, want %q", got, cacheControlNoStore)
		}
		if got := getRec.Header().Get(HeaderVersion); got != "0.1.0.12.a1b2c3d4e" {
			t.Errorf("%s = %q, want %q", HeaderVersion, got, "0.1.0.12.a1b2c3d4e")
		}
		if got := getRec.Header().Get(HeaderCommit); got != "a1b2c3d4e" {
			t.Errorf("%s = %q, want %q", HeaderCommit, got, "a1b2c3d4e")
		}

		var body map[string]any
		if err := json.Unmarshal(getRec.Body.Bytes(), &body); err != nil {
			t.Fatalf("decode GET body: %v", err)
		}
		for _, k := range expectedHealthKeys {
			if _, ok := body[k]; !ok {
				t.Errorf("GET body missing key %q", k)
			}
		}
	})

	t.Run("write_health_header_direct_and_nil_safe", func(t *testing.T) {
		saveBuildInfo(t)
		Version = "0.1.0.7.cafebabe1"
		CommitHash = "cafebabe1234567890abcdef1234567890abcdef"

		WriteHealthHeader(nil)

		rec := httptest.NewRecorder()
		WriteHealthHeader(rec)
		if got := rec.Header().Get(HeaderVersion); got != "0.1.0.7.cafebabe1" {
			t.Errorf("%s = %q, want %q", HeaderVersion, got, "0.1.0.7.cafebabe1")
		}
		if got := rec.Header().Get(HeaderCommit); got != "cafebabe1" {
			t.Errorf("%s = %q, want %q", HeaderCommit, got, "cafebabe1")
		}
	})

	t.Run("concurrent_handler_access", func(t *testing.T) {
		saveBuildInfo(t)
		Version = "0.1.0.99.feedface1"
		BaseVersion = "0.1.0"
		BuildNumber = "99"
		CommitHash = "feedface1234567890abcdef1234567890abcdef"
		BuildDate = "2026-10-27T14:00:00Z"

		h := Handler("hugo-cloud-hub")
		methods := []string{http.MethodGet, http.MethodHead, http.MethodPost}

		var wg sync.WaitGroup
		for i := range 24 {
			method := methods[i%len(methods)]
			wg.Add(1)
			go func() {
				defer wg.Done()
				rec := httptest.NewRecorder()
				h.ServeHTTP(rec, httptest.NewRequest(method, "/healthz", nil))
				wantStatus := http.StatusOK
				if method == http.MethodPost {
					wantStatus = http.StatusMethodNotAllowed
				}
				if rec.Code != wantStatus {
					t.Errorf("concurrent %s status = %d, want %d", method, rec.Code, wantStatus)
				}
				if got := rec.Header().Get(HeaderVersion); got != "0.1.0.99.feedface1" {
					t.Errorf("concurrent %s %s = %q", method, HeaderVersion, got)
				}
				if got := rec.Header().Get(HeaderCommit); got != "feedface1" {
					t.Errorf("concurrent %s %s = %q", method, HeaderCommit, got)
				}
			}()
		}
		wg.Wait()
	})
}
