package main

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/hugo-ai/hugo/api/gen"
	"github.com/hugo-ai/hugo/internal/bot/app"
	"github.com/hugo-ai/hugo/internal/buildinfo"
	"github.com/hugo-ai/hugo/internal/httpx"
)

var fivePartVersionRe = regexp.MustCompile(`^[0-9]+\.[0-9]+\.[0-9]+\.[0-9]+\.([0-9a-f]{9}|dev)$`)

func findRepoRoot(t *testing.T) string {
	t.Helper()
	wd, err := os.Getwd()
	if err != nil {
		t.Fatalf("os.Getwd: %v", err)
	}
	dir := wd
	for {
		if _, err := os.Stat(filepath.Join(dir, "go.mod")); err == nil {
			return dir
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			t.Fatalf("could not locate go.mod above %s", wd)
		}
		dir = parent
	}
}

func startTestHugodServer(t *testing.T) (socketPath, listenAddr, dataDir, installToken string, stop func()) {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("unix socket daemon integration test runs on Unix platforms")
	}

	tmpDir, err := os.MkdirTemp("", "hugod-it-")
	if err != nil {
		t.Fatalf("MkdirTemp: %v", err)
	}
	dataDir = filepath.Join(tmpDir, "data")
	socketPath = filepath.Join(tmpDir, "hugod.sock")

	// Reserve an ephemeral loopback port cleanly, then hand it to hugod serve.
	probeLn, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		_ = os.RemoveAll(tmpDir)
		t.Fatalf("reserve loopback port: %v", err)
	}
	listenAddr = probeLn.Addr().String()
	_ = probeLn.Close()

	ctx, cancel := context.WithCancel(context.Background())
	var outBuf, errBuf syncBuffer
	done := make(chan int, 1)

	// Force headless file fallback without ever touching host OS keychain (macOS/Linux).
	t.Setenv("HUGO_DISABLE_OS_KEYCHAIN", "1")
	t.Setenv("DBUS_SESSION_BUS_ADDRESS", "")
	t.Setenv("HUGO_DATA_DIR", dataDir)

	go func() {
		done <- run(ctx, []string{
			"serve",
			"--listen", listenAddr,
			"--socket", socketPath,
			"--data-dir", dataDir,
		}, &outBuf, &errBuf)
	}()

	// Wait for both socket and loopback /healthz to respond 200.
	deadline := time.Now().Add(10 * time.Second)
	sockClient := newIPCClient(socketPath, time.Second)
	loopClient := &http.Client{Timeout: time.Second}
	ready := false
	for time.Now().Before(deadline) {
		select {
		case code := <-done:
			cancel()
			_ = os.RemoveAll(tmpDir)
			t.Fatalf("hugod serve exited prematurely with code %d; stdout=%s stderr=%s", code, outBuf.String(), errBuf.String())
		default:
		}
		r1, err1 := sockClient.Get("http://hugod.local/healthz")
		if err1 == nil {
			_ = r1.Body.Close()
		}
		r2, err2 := loopClient.Get("http://" + listenAddr + "/healthz")
		if err2 == nil {
			_ = r2.Body.Close()
		}
		if err1 == nil && r1.StatusCode == http.StatusOK && err2 == nil && r2.StatusCode == http.StatusOK {
			ready = true
			break
		}
		time.Sleep(50 * time.Millisecond)
	}
	if !ready {
		cancel()
		<-done
		_ = os.RemoveAll(tmpDir)
		t.Fatalf("hugod serve did not become ready in time; stderr=%s", errBuf.String())
	}

	ks := app.NewKeychainStore(dataDir)
	tok, err := ks.Get(context.Background(), app.InstallTokenSecretRef)
	if err != nil {
		cancel()
		<-done
		_ = os.RemoveAll(tmpDir)
		t.Fatalf("read install token from keychain: %v", err)
	}

	stop = func() {
		cancel()
		select {
		case code := <-done:
			if code != 0 {
				t.Errorf("hugod serve shutdown exit code = %d, want 0; stderr=%s", code, errBuf.String())
			}
		case <-time.After(5 * time.Second):
			t.Errorf("hugod serve did not shut down within 5s")
		}
		_ = os.RemoveAll(tmpDir)
	}
	return socketPath, listenAddr, dataDir, tok, stop
}

func TestAC1_GetBotsOverUnixSocketWithInstallTokenReturns200(t *testing.T) {
	socketPath, _, _, token, stop := startTestHugodServer(t)
	defer stop()

	client := newIPCClient(socketPath, 3*time.Second)
	req, err := http.NewRequest(http.MethodGet, "http://hugod.local/api/v1/bots", nil)
	if err != nil {
		t.Fatalf("NewRequest: %v", err)
	}
	req.Header.Set("Authorization", "Bearer "+token)

	resp, err := client.Do(req)
	if err != nil {
		t.Fatalf("GET /api/v1/bots over Unix socket: %v", err)
	}
	defer func() { _ = resp.Body.Close() }()
	body, _ := io.ReadAll(resp.Body)

	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status = %d, want 200; body=%s", resp.StatusCode, string(body))
	}
	if ct := resp.Header.Get("Content-Type"); !strings.HasPrefix(ct, "application/json") {
		t.Fatalf("Content-Type = %q, want application/json", ct)
	}
	if resp.Header.Get(buildinfo.HeaderVersion) == "" || resp.Header.Get(buildinfo.HeaderCommit) == "" {
		t.Fatalf("missing version headers: version=%q commit=%q",
			resp.Header.Get(buildinfo.HeaderVersion), resp.Header.Get(buildinfo.HeaderCommit))
	}
	var list struct {
		Items []map[string]any `json:"items"`
	}
	if err := json.Unmarshal(body, &list); err != nil {
		t.Fatalf("decode bots JSON: %v (body=%s)", err, string(body))
	}
	if list.Items == nil || len(list.Items) != 0 {
		t.Fatalf("initial bots list = %#v, want empty items slice", list.Items)
	}

	// Verify POST /api/v1/bots + GET /api/v1/bots work live on a real hugod boot.
	createReq, err := http.NewRequest(http.MethodPost, "http://hugod.local/api/v1/bots", bytes.NewBufferString(`{"id":"atlas","name":"Atlas"}`))
	if err != nil {
		t.Fatalf("NewRequest POST /api/v1/bots: %v", err)
	}
	createReq.Header.Set("Authorization", "Bearer "+token)
	createReq.Header.Set("Content-Type", "application/json")
	createResp, err := client.Do(createReq)
	if err != nil {
		t.Fatalf("POST /api/v1/bots over Unix socket: %v", err)
	}
	createBody, _ := io.ReadAll(createResp.Body)
	_ = createResp.Body.Close()
	if createResp.StatusCode != http.StatusOK {
		t.Fatalf("POST /api/v1/bots status = %d, want 200; body=%s", createResp.StatusCode, string(createBody))
	}

	// Still-planned operations continue returning 501 problem+json with x-ticket.
	plannedReq, err := http.NewRequest(http.MethodGet, "http://hugod.local/api/v1/registry/plugins?limit=10", nil)
	if err != nil {
		t.Fatalf("NewRequest GET /api/v1/registry/plugins?limit=10: %v", err)
	}
	plannedReq.Header.Set("Authorization", "Bearer "+token)
	plannedResp, err := client.Do(plannedReq)
	if err != nil {
		t.Fatalf("GET /api/v1/registry/plugins?limit=10 over Unix socket: %v", err)
	}
	plannedBody, _ := io.ReadAll(plannedResp.Body)
	_ = plannedResp.Body.Close()
	if plannedResp.StatusCode != http.StatusNotImplemented {
		t.Fatalf("planned status = %d, want 501; body=%s", plannedResp.StatusCode, string(plannedBody))
	}
	if ct := plannedResp.Header.Get("Content-Type"); !strings.HasPrefix(ct, "application/problem+json") {
		t.Fatalf("planned Content-Type = %q, want application/problem+json", ct)
	}
	var problem map[string]any
	if err := json.Unmarshal(plannedBody, &problem); err != nil {
		t.Fatalf("decode problem+json: %v", err)
	}
	if problem["code"] != gen.CodeNotImplemented {
		t.Fatalf("problem.code = %v, want %q", problem["code"], gen.CodeNotImplemented)
	}
	if problem["x-ticket"] != "PLG-REGISTRY-API" {
		t.Fatalf("problem.x-ticket = %v, want PLG-REGISTRY-API (body=%s)", problem["x-ticket"], string(plannedBody))
	}
	if xt := plannedResp.Header.Get("X-Ticket"); xt != "PLG-REGISTRY-API" {
		t.Fatalf("X-Ticket header = %q, want PLG-REGISTRY-API", xt)
	}
}

func TestAC2_GetBotsOnLoopbackWithoutOrWrongTokenReturns401(t *testing.T) {
	_, listenAddr, _, _, stop := startTestHugodServer(t)
	defer stop()

	client := &http.Client{Timeout: 3 * time.Second}
	url := "http://" + listenAddr + "/api/v1/bots"

	check401 := func(name string, headerKey, headerVal string) map[string]any {
		req, err := http.NewRequest(http.MethodGet, url, nil)
		if err != nil {
			t.Fatalf("%s: NewRequest: %v", name, err)
		}
		if headerKey != "" {
			req.Header.Set(headerKey, headerVal)
		}
		resp, err := client.Do(req)
		if err != nil {
			t.Fatalf("%s: GET %s: %v", name, url, err)
		}
		defer func() { _ = resp.Body.Close() }()
		body, _ := io.ReadAll(resp.Body)

		if resp.StatusCode != http.StatusUnauthorized {
			t.Fatalf("%s: status = %d, want 401; body=%s", name, resp.StatusCode, string(body))
		}
		if ct := resp.Header.Get("Content-Type"); !strings.HasPrefix(ct, "application/problem+json") {
			t.Fatalf("%s: Content-Type = %q, want application/problem+json", name, ct)
		}
		var problem map[string]any
		if err := json.Unmarshal(body, &problem); err != nil {
			t.Fatalf("%s: decode problem+json: %v", name, err)
		}
		if problem["code"] != httpx.CodeInvalidCredentials {
			t.Fatalf("%s: problem.code = %v, want %q", name, problem["code"], httpx.CodeInvalidCredentials)
		}
		return problem
	}

	noTok := check401("no_token", "", "")
	wrongTok := check401("wrong_token", "Authorization", "Bearer hugo_local_definitely_wrong_token")

	for _, field := range []string{"type", "title", "status", "code", "detail"} {
		if noTok[field] != wrongTok[field] {
			t.Fatalf("non-uniform 401 body field %q: no_token=%v wrong_token=%v", field, noTok[field], wrongTok[field])
		}
	}
}

func TestAC3_HealthzPayloadAndHealthRowHugodParityContract(t *testing.T) {
	socketPath, listenAddr, _, _, stop := startTestHugodServer(t)
	defer stop()

	// Verify /healthz over both loopback and Unix socket returns full HealthInfo
	// matching VERSIONING.md V3 and V4/V8.4 parity (health-row-hugod UP + MATCH).
	endpoints := []struct {
		name   string
		client *http.Client
		url    string
	}{
		{name: "loopback", client: &http.Client{Timeout: 3 * time.Second}, url: "http://" + listenAddr + "/healthz"},
		{name: "socket", client: newIPCClient(socketPath, 3*time.Second), url: "http://hugod.local/healthz"},
	}

	refVersion := buildinfo.FullVersion()
	refShort := buildinfo.ShortHash()

	for _, ep := range endpoints {
		resp, err := ep.client.Get(ep.url)
		if err != nil {
			t.Fatalf("%s GET /healthz: %v", ep.name, err)
		}
		body, _ := io.ReadAll(resp.Body)
		_ = resp.Body.Close()

		if resp.StatusCode != http.StatusOK {
			t.Fatalf("%s status = %d, want 200; body=%s", ep.name, resp.StatusCode, string(body))
		}
		if resp.Header.Get(buildinfo.HeaderVersion) != refVersion {
			t.Fatalf("%s X-Hugo-Version = %q, want %q", ep.name, resp.Header.Get(buildinfo.HeaderVersion), refVersion)
		}
		if resp.Header.Get(buildinfo.HeaderCommit) != refShort {
			t.Fatalf("%s X-Hugo-Commit = %q, want %q", ep.name, resp.Header.Get(buildinfo.HeaderCommit), refShort)
		}
		if resp.Header.Get("Cache-Control") != "no-store" {
			t.Fatalf("%s Cache-Control = %q, want no-store", ep.name, resp.Header.Get("Cache-Control"))
		}

		var info map[string]any
		if err := json.Unmarshal(body, &info); err != nil {
			t.Fatalf("%s decode /healthz: %v", ep.name, err)
		}
		if info["service"] != "hugod" || info["status"] != "ok" {
			t.Fatalf("%s unexpected /healthz identity: %+v", ep.name, info)
		}
		verStr, _ := info["version"].(string)
		shortStr, _ := info["shortHash"].(string)
		if !fivePartVersionRe.MatchString(verStr) {
			t.Fatalf("%s version %q is not a valid 5-part string", ep.name, verStr)
		}
		// V8.4 parity formula for health-row-hugod:
		matched := verStr != "" && verStr != "unreachable" &&
			(verStr == refVersion || (shortStr != "" && shortStr != "—" && shortStr != "dev" && shortStr == refShort))
		if !matched {
			t.Fatalf("%s health-row-hugod parity = DRIFT (got %q/%q vs ref %q/%q)", ep.name, verStr, shortStr, refVersion, refShort)
		}
	}

	// Verify /health page renders `health-row-${row.service}` and specs register hugod.
	root := findRepoRoot(t)
	healthPage, err := os.ReadFile(filepath.Join(root, "apps", "web", "src", "pages", "HealthPage.tsx"))
	if err != nil {
		t.Fatalf("read HealthPage.tsx: %v", err)
	}
	if !strings.Contains(string(healthPage), "health-row-${row.service}") {
		t.Fatal("HealthPage.tsx missing health-row-${row.service} test id")
	}
	infraDoc, err := os.ReadFile(filepath.Join(root, "docs", "spec", "INFRA.md"))
	if err != nil {
		t.Fatalf("read docs/spec/INFRA.md: %v", err)
	}
	if !strings.Contains(string(infraDoc), "scripts/ready.d/20-hugod.sh") {
		t.Fatal("docs/spec/INFRA.md missing scripts/ready.d/20-hugod.sh registration")
	}
	verDoc, err := os.ReadFile(filepath.Join(root, "docs", "spec", "VERSIONING.md"))
	if err != nil {
		t.Fatalf("read docs/spec/VERSIONING.md: %v", err)
	}
	if !strings.Contains(string(verDoc), "health-row-hugod") {
		t.Fatal("docs/spec/VERSIONING.md missing health-row-hugod registration")
	}
}

func TestAC4_StampedHugodAndHugoSocketVersionAndReadyScript(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX shell and Unix socket integration test runs on Unix platforms")
	}

	root := findRepoRoot(t)

	// Resolve stamped version and ldflags using the single source of truth scripts/buildinfo.sh.
	verOut, err := exec.Command("bash", filepath.Join(root, "scripts", "buildinfo.sh"), "--version").Output()
	if err != nil {
		t.Fatalf("scripts/buildinfo.sh --version failed: %v", err)
	}
	expectedVersion := strings.TrimSpace(string(verOut))
	if !fivePartVersionRe.MatchString(expectedVersion) {
		t.Fatalf("expected 5-part version, got %q", expectedVersion)
	}

	ldOut, err := exec.Command("bash", filepath.Join(root, "scripts", "buildinfo.sh"), "--ldflags").Output()
	if err != nil {
		t.Fatalf("scripts/buildinfo.sh --ldflags failed: %v", err)
	}
	ldflags := "-s -w " + strings.TrimSpace(string(ldOut))

	tmpDir, err := os.MkdirTemp("", "hugod-ac4-")
	if err != nil {
		t.Fatalf("MkdirTemp: %v", err)
	}
	defer func() { _ = os.RemoveAll(tmpDir) }()

	hugodBin := filepath.Join(tmpDir, "hugod")
	hugoBin := filepath.Join(tmpDir, "hugo")

	for _, target := range []struct{ bin, pkg string }{
		{bin: hugodBin, pkg: "./cmd/hugod"},
		{bin: hugoBin, pkg: "./cmd/hugo"},
	} {
		cmd := exec.Command("go", "build", "-trimpath", "-ldflags", ldflags, "-o", target.bin, target.pkg)
		cmd.Dir = root
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("go build %s failed: %v\n%s", target.pkg, err, string(out))
		}
	}

	dataDir := filepath.Join(tmpDir, "data")
	sockPath := filepath.Join(tmpDir, "hugod.sock")
	probeLn, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("reserve loopback port: %v", err)
	}
	listenAddr := probeLn.Addr().String()
	_ = probeLn.Close()

	// Verify non-loopback --listen is refused with exit 2.
	badListen := exec.Command(hugodBin, "serve", "--listen", "0.0.0.0:7717", "--socket", sockPath, "--data-dir", dataDir)
	if out, err := badListen.CombinedOutput(); err == nil {
		t.Fatalf("expected non-loopback --listen to fail, succeeded with: %s", string(out))
	}

	// Start stamped hugod serve subprocess.
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	srvCmd := exec.CommandContext(ctx, hugodBin, "serve", "--listen", listenAddr, "--socket", sockPath, "--data-dir", dataDir)
	srvCmd.Env = append(os.Environ(), "HUGO_DISABLE_OS_KEYCHAIN=1", "DBUS_SESSION_BUS_ADDRESS=", "HUGO_DATA_DIR="+dataDir)
	var srvStderr bytes.Buffer
	srvCmd.Stderr = &srvStderr
	if err := srvCmd.Start(); err != nil {
		t.Fatalf("start hugod serve: %v", err)
	}
	defer func() {
		cancel()
		_ = srvCmd.Wait()
	}()

	// Poll healthcheck until ready.
	deadline := time.Now().Add(10 * time.Second)
	healthy := false
	for time.Now().Before(deadline) {
		hc := exec.Command(hugodBin, "--healthcheck", "--socket", sockPath, "--listen", listenAddr)
		if err := hc.Run(); err == nil {
			healthy = true
			break
		}
		time.Sleep(50 * time.Millisecond)
	}
	if !healthy {
		t.Fatalf("hugod --healthcheck did not succeed within 10s; stderr=%s", srvStderr.String())
	}

	// Run `hugo --socket <sock> version` and verify it prints the stamped 5-part version and MATCH.
	cliOut, err := exec.Command(hugoBin, "--socket", sockPath, "version").CombinedOutput()
	if err != nil {
		t.Fatalf("hugo --socket %s version failed: %v\n%s", sockPath, err, string(cliOut))
	}
	gotCLI := strings.TrimSpace(string(cliOut))
	if !strings.Contains(gotCLI, expectedVersion) || !strings.Contains(gotCLI, "MATCH") {
		t.Fatalf("hugo --socket version output = %q, want %q and MATCH", gotCLI, expectedVersion)
	}

	// Verify scripts/ready.d/20-hugod.sh succeeds in hermetic local mode and skips cleanly in ENV=dev.
	readyScript := filepath.Join(root, "scripts", "ready.d", "20-hugod.sh")
	readyCmd := exec.Command("bash", readyScript)
	readyCmd.Env = append(os.Environ(),
		"ENV=local",
		"EXPECTED_VERSION="+expectedVersion,
		"HUGOD_PROBE_BIN="+hugodBin,
		"HUGO_CLI_BIN="+hugoBin,
		"HUGOD_SOCKET="+sockPath,
		"HUGOD_LISTEN_ADDR="+listenAddr,
		"HUGO_DATA_DIR="+dataDir,
		"HUGO_DISABLE_OS_KEYCHAIN=1",
		"DBUS_SESSION_BUS_ADDRESS=",
	)
	readyOut, err := readyCmd.CombinedOutput()
	if err != nil {
		t.Fatalf("scripts/ready.d/20-hugod.sh (local) failed: %v\n%s", err, string(readyOut))
	}
	var check map[string]any
	if err := json.Unmarshal(bytes.TrimSpace(readyOut), &check); err != nil {
		t.Fatalf("parse 20-hugod.sh JSON: %v (raw=%q)", err, string(readyOut))
	}
	if check["id"] != "hugod" || check["ok"] != true {
		t.Fatalf("unexpected 20-hugod.sh result: %+v", check)
	}

	// Verify scripts/ready.d/20-hugod.sh FAILS when CLI reports version DRIFT
	// even if stdout still contains EXPECTED_VERSION (the client version).
	driftBin := filepath.Join(tmpDir, "fake-hugo-drift.sh")
	driftScript := "#!/usr/bin/env bash\nprintf '%s (server: 0.1.0.99.deadbeef1, DRIFT)\\n' \"" + expectedVersion + "\"\n"
	if err := os.WriteFile(driftBin, []byte(driftScript), 0o755); err != nil {
		t.Fatalf("write fake drift CLI: %v", err)
	}
	driftCmd := exec.Command("bash", readyScript)
	driftCmd.Env = append(os.Environ(),
		"ENV=local",
		"EXPECTED_VERSION="+expectedVersion,
		"HUGOD_PROBE_BIN="+hugodBin,
		"HUGO_CLI_BIN="+driftBin,
		"HUGOD_SOCKET="+sockPath,
		"HUGOD_LISTEN_ADDR="+listenAddr,
		"HUGO_DATA_DIR="+dataDir,
		"HUGO_DISABLE_OS_KEYCHAIN=1",
		"DBUS_SESSION_BUS_ADDRESS=",
	)
	driftOut, driftErr := driftCmd.CombinedOutput()
	if driftErr == nil {
		t.Fatalf("expected 20-hugod.sh to fail on CLI DRIFT, got success: %s", string(driftOut))
	}
	var driftCheck map[string]any
	if err := json.Unmarshal(bytes.TrimSpace(driftOut), &driftCheck); err != nil {
		t.Fatalf("parse drift 20-hugod.sh JSON: %v (raw=%q)", err, string(driftOut))
	}
	if driftCheck["ok"] != false || driftCheck["status"] != "cli-version-failed" {
		t.Fatalf("unexpected drift 20-hugod.sh result: %+v", driftCheck)
	}

	skipCmd := exec.Command("bash", readyScript)
	skipCmd.Env = append(os.Environ(), "ENV=dev", "EXPECTED_VERSION="+expectedVersion)
	skipOut, err := skipCmd.CombinedOutput()
	if err != nil {
		t.Fatalf("scripts/ready.d/20-hugod.sh (ENV=dev) failed: %v\n%s", err, string(skipOut))
	}
	var skipCheck map[string]any
	if err := json.Unmarshal(bytes.TrimSpace(skipOut), &skipCheck); err != nil {
		t.Fatalf("parse skipped 20-hugod.sh JSON: %v", err)
	}
	if skipCheck["id"] != "hugod" || skipCheck["ok"] != true || skipCheck["status"] != "skipped" {
		t.Fatalf("unexpected skipped 20-hugod.sh result: %+v", skipCheck)
	}

	// Verify deploy/docker/hugod.Dockerfile and deploy/compose/services.d/hugod.yaml contracts.
	dockerfile, err := os.ReadFile(filepath.Join(root, "deploy", "docker", "hugod.Dockerfile"))
	if err != nil {
		t.Fatalf("read hugod.Dockerfile: %v", err)
	}
	for _, needle := range []string{
		`test "$(./scripts/buildinfo.sh --version)" = "$VERSION"`,
		`org.opencontainers.image.version="${VERSION}"`,
		`org.opencontainers.image.revision="${COMMIT_HASH}"`,
		`org.opencontainers.image.created="${BUILD_DATE}"`,
		`./cmd/hugod`,
		`./cmd/hugo`,
		`gcr.io/distroless/static-debian12:nonroot`,
	} {
		if !strings.Contains(string(dockerfile), needle) {
			t.Errorf("deploy/docker/hugod.Dockerfile missing %q", needle)
		}
	}

	composeFrag, err := os.ReadFile(filepath.Join(root, "deploy", "compose", "services.d", "hugod.yaml"))
	if err != nil {
		t.Fatalf("read hugod.yaml: %v", err)
	}
	for _, needle := range []string{
		"hugod:",
		"deploy/docker/hugod.Dockerfile",
		"hugod_data:/data",
		"/run/hugo/hugod.sock",
		"127.0.0.1:7717",
		"--healthcheck",
	} {
		if !strings.Contains(string(composeFrag), needle) {
			t.Errorf("deploy/compose/services.d/hugod.yaml missing %q", needle)
		}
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

func TestAC5_VersionFlagsLegacyListenAndWindowsCrossCompile(t *testing.T) {
	// --version and version print FullVersion() cleanly.
	for _, arg := range []string{"--version", "version"} {
		var out, errBuf bytes.Buffer
		code := run(context.Background(), []string{arg}, &out, &errBuf)
		if code != 0 {
			t.Fatalf("hugod %s exit = %d, want 0; stderr=%s", arg, code, errBuf.String())
		}
		if got := strings.TrimSpace(out.String()); got != buildinfo.FullVersion() {
			t.Fatalf("hugod %s stdout = %q, want %q", arg, got, buildinfo.FullVersion())
		}
	}

	// Legacy bootstrap `--listen` flag keeps tests/infra/build_test.sh compatibility.
	ctx, cancel := context.WithCancel(context.Background())
	var out, errBuf syncBuffer
	done := make(chan int, 1)
	go func() {
		done <- run(ctx, []string{"--listen", "127.0.0.1:0"}, &out, &errBuf)
	}()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		if strings.Contains(errBuf.String(), "hugod: listening on http://127.0.0.1:") {
			break
		}
		time.Sleep(25 * time.Millisecond)
	}
	cancel()
	if code := <-done; code != 0 {
		t.Fatalf("hugod --listen exit = %d, want 0; stderr=%s", code, errBuf.String())
	}
	if !strings.Contains(errBuf.String(), "hugod: listening on http://127.0.0.1:") {
		t.Fatalf("expected legacy listen line in stderr, got: %s", errBuf.String())
	}

	// Named-pipe Windows code path compiles cleanly with CGO_ENABLED=0.
	root := findRepoRoot(t)
	outBin := filepath.Join(t.TempDir(), "hugod.exe")
	cmd := exec.Command("go", "build", "-o", outBin, "./cmd/hugod")
	cmd.Dir = root
	cmd.Env = append(os.Environ(), "GOOS=windows", "GOARCH=amd64", "CGO_ENABLED=0")
	if buildOut, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("GOOS=windows go build ./cmd/hugod failed: %v\n%s", err, string(buildOut))
	}
}

func TestG024_HugodDoesNotEchoArgsOrFlagsOnError(t *testing.T) {
	const sentinel = "hugo_secret_sentinel_9f8e7d6c"

	cases := []struct {
		name string
		args []string
	}{
		{name: "root_unknown_positional", args: []string{sentinel}},
		{name: "root_unknown_flag", args: []string{"--" + sentinel}},
		{name: "root_bad_bool_flag_value", args: []string{"--version=" + sentinel}},
		{name: "healthcheck_extra_arg", args: []string{"--healthcheck", sentinel}},
		{name: "version_extra_arg", args: []string{"version", sentinel}},
		{name: "serve_unknown_positional", args: []string{"serve", sentinel}},
		{name: "serve_unknown_flag", args: []string{"serve", "--" + sentinel}},
		{name: "probe_unknown_positional", args: []string{"probe", sentinel}},
		{name: "probe_unknown_flag", args: []string{"probe", "--" + sentinel}},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var out, errBuf bytes.Buffer
			code := run(context.Background(), tc.args, &out, &errBuf)
			if code != 2 {
				t.Fatalf("exit code = %d, want 2; stdout=%q stderr=%q", code, out.String(), errBuf.String())
			}
			if strings.Contains(out.String(), sentinel) {
				t.Fatalf("stdout echoed sentinel secret: %q", out.String())
			}
			if strings.Contains(errBuf.String(), sentinel) {
				t.Fatalf("stderr echoed sentinel secret: %q", errBuf.String())
			}
		})
	}
}
