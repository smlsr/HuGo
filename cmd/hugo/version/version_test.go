package version_test

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"testing"

	"github.com/hugo-ai/hugo/cmd/hugo/core"
	hugoversion "github.com/hugo-ai/hugo/cmd/hugo/version"
	"github.com/hugo-ai/hugo/internal/bot/app/ipc"
	"github.com/hugo-ai/hugo/internal/buildinfo"
)

type scriptBuildInfo struct {
	Version     string `json:"version"`
	BaseVersion string `json:"baseVersion"`
	Build       string `json:"build"`
	Commit      string `json:"commit"`
	ShortHash   string `json:"shortHash"`
	BuildDate   string `json:"buildDate"`
}

func repoRoot(t *testing.T) string {
	t.Helper()
	wd, err := os.Getwd()
	if err != nil {
		t.Fatalf("Getwd: %v", err)
	}
	root := filepath.Clean(filepath.Join(wd, "..", "..", ".."))
	if _, err := os.Stat(filepath.Join(root, "VERSION")); err != nil {
		t.Fatalf("locate repo root VERSION from %s: %v", wd, err)
	}
	return root
}

func TestAC3_CLIStampedVersionAndPlatform(t *testing.T) {
	root := repoRoot(t)

	// Freeze BUILD_DATE so --json and --ldflags agree to the second.
	env := append(os.Environ(), "BUILD_DATE=2026-12-12T18:00:00Z")

	jsonCmd := exec.Command("bash", filepath.Join(root, "scripts", "buildinfo.sh"), "--json")
	jsonCmd.Dir = root
	jsonCmd.Env = env
	rawJSON, err := jsonCmd.Output()
	if err != nil {
		t.Fatalf("scripts/buildinfo.sh --json: %v", err)
	}
	var expected scriptBuildInfo
	if err := json.Unmarshal(rawJSON, &expected); err != nil {
		t.Fatalf("unmarshal buildinfo --json: %v", err)
	}

	ldCmd := exec.Command("bash", filepath.Join(root, "scripts", "buildinfo.sh"), "--ldflags")
	ldCmd.Dir = root
	ldCmd.Env = env
	rawLD, err := ldCmd.Output()
	if err != nil {
		t.Fatalf("scripts/buildinfo.sh --ldflags: %v", err)
	}
	ldflags := strings.TrimSpace(string(rawLD))

	binName := "hugo"
	if runtime.GOOS == "windows" {
		binName += ".exe"
	}
	binPath := filepath.Join(t.TempDir(), binName)
	buildCmd := exec.Command("go", "build", "-ldflags", ldflags, "-o", binPath, "./cmd/hugo")
	buildCmd.Dir = root
	if out, err := buildCmd.CombinedOutput(); err != nil {
		t.Fatalf("go build ./cmd/hugo: %v\n%s", err, string(out))
	}

	// 1. `hugo version` prints exact 5-part stamped version.
	out, err := exec.Command(binPath, "version").Output()
	if err != nil {
		t.Fatalf("hugo version: %v", err)
	}
	if got := strings.TrimSpace(string(out)); got != expected.Version {
		t.Fatalf("hugo version = %q, want %q", got, expected.Version)
	}

	// 2. `hugo --version` prints exact 5-part stamped version.
	out, err = exec.Command(binPath, "--version").Output()
	if err != nil {
		t.Fatalf("hugo --version: %v", err)
	}
	if got := strings.TrimSpace(string(out)); got != expected.Version {
		t.Fatalf("hugo --version = %q, want %q", got, expected.Version)
	}

	// 3. `hugo --version --json` prints version, commit, buildDate, and platform.
	out, err = exec.Command(binPath, "--version", "--json").Output()
	if err != nil {
		t.Fatalf("hugo --version --json: %v", err)
	}
	var gotInfo hugoversion.Info
	if err := json.Unmarshal(out, &gotInfo); err != nil {
		t.Fatalf("decode hugo --version --json: %v", err)
	}
	wantPlatform := runtime.GOOS + "/" + runtime.GOARCH
	if gotInfo.Version != expected.Version ||
		gotInfo.BaseVersion != expected.BaseVersion ||
		gotInfo.Build != expected.Build ||
		gotInfo.Commit != expected.Commit ||
		gotInfo.ShortHash != expected.ShortHash ||
		gotInfo.BuildDate != expected.BuildDate ||
		gotInfo.Platform != wantPlatform {
		t.Fatalf("hugo --version --json = %+v, want version=%q commit=%q platform=%q",
			gotInfo, expected.Version, expected.Commit, wantPlatform)
	}

	// 4. `hugo version --verbose` includes version, commit, and platform.
	out, err = exec.Command(binPath, "version", "--verbose").Output()
	if err != nil {
		t.Fatalf("hugo version --verbose: %v", err)
	}
	verboseLine := strings.TrimSpace(string(out))
	for _, want := range []string{expected.Version, expected.ShortHash, wantPlatform} {
		if !strings.Contains(verboseLine, want) {
			t.Fatalf("hugo version --verbose = %q, missing %q", verboseLine, want)
		}
	}
}

func TestAC3_ZeroHardcodedVersionLiterals(t *testing.T) {
	root := repoRoot(t)
	re := regexp.MustCompile(`['"]v?\d+\.\d+\.\d+\.\d+\.[0-9a-f]{7,}['"]`)

	paths := []string{
		filepath.Join(root, "cmd", "hugo", "version", "version.go"),
		filepath.Join(root, "cmd", "hugo", "main.go"),
	}
	for _, p := range paths {
		data, err := os.ReadFile(p)
		if err != nil {
			t.Fatalf("ReadFile(%s): %v", p, err)
		}
		if re.Match(data) {
			t.Fatalf("%s contains a hardcoded 5-part version literal", p)
		}
	}

	var buf bytes.Buffer
	if err := hugoversion.Write(&buf, false, true); err != nil {
		t.Fatalf("Write verbose: %v", err)
	}
	if !strings.Contains(buf.String(), runtime.GOOS+"/"+runtime.GOARCH) {
		t.Fatalf("Write verbose = %q, missing platform", buf.String())
	}
}

func TestAC3_VerboseRespectsEnvTargetAndNilStdout(t *testing.T) {
	// 1. Write(nil, ...) and NewCommand with nil Stdout default to os.Stdout without panicking.
	origStdout := os.Stdout
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatalf("os.Pipe: %v", err)
	}
	os.Stdout = w
	writeErr := hugoversion.Write(nil, false, true)
	cmd := hugoversion.NewCommand(&core.Deps{
		Stdout:  nil,
		Stderr:  io.Discard,
		Env:     map[string]string{},
		Options: &core.Options{},
	})
	cmd.SetArgs([]string{"--verbose"})
	cmdErr := cmd.Execute()
	_ = w.Close()
	os.Stdout = origStdout
	captured, readErr := io.ReadAll(r)
	_ = r.Close()

	if writeErr != nil {
		t.Fatalf("Write(nil) error: %v", writeErr)
	}
	if cmdErr != nil {
		t.Fatalf("NewCommand(Stdout: nil) --verbose error: %v", cmdErr)
	}
	if readErr != nil {
		t.Fatalf("ReadAll pipe: %v", readErr)
	}
	if !strings.Contains(string(captured), runtime.GOOS+"/"+runtime.GOARCH) {
		t.Fatalf("captured os.Stdout = %q, missing platform", string(captured))
	}

	// 2. `--verbose` with HUGOD_SOCKET env target delegates to socket parity probe instead of bypassing it.
	if runtime.GOOS == "windows" {
		return
	}
	sockDir, err := os.MkdirTemp("", "hugo-ver-env-")
	if err != nil {
		t.Fatalf("MkdirTemp: %v", err)
	}
	defer func() { _ = os.RemoveAll(sockDir) }()
	sockPath := filepath.Join(sockDir, "hugod.sock")

	ln, cleanup, err := ipc.Listen(sockPath)
	if err != nil {
		t.Fatalf("ipc.Listen: %v", err)
	}
	defer cleanup()

	mux := http.NewServeMux()
	mux.Handle("/healthz", buildinfo.Handler("hugod"))
	srv := &http.Server{Handler: mux}
	go func() { _ = srv.Serve(ln) }()
	defer func() { _ = srv.Close() }()

	var out bytes.Buffer
	envCmd := hugoversion.NewCommand(&core.Deps{
		Stdout:  &out,
		Stderr:  io.Discard,
		Env:     map[string]string{"HUGOD_SOCKET": sockPath},
		Options: &core.Options{},
	})
	envCmd.SetArgs([]string{"--verbose"})
	if err := envCmd.Execute(); err != nil {
		t.Fatalf("hugo version --verbose with HUGOD_SOCKET: %v", err)
	}
	got := strings.TrimSpace(out.String())
	if !strings.Contains(got, "MATCH") || !strings.Contains(got, buildinfo.FullVersion()) {
		t.Fatalf("hugo version --verbose with HUGOD_SOCKET = %q, want server parity MATCH and %q", got, buildinfo.FullVersion())
	}
}
