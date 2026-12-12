// Tests for RUN-SERVICE
package service

import (
	"bytes"
	"context"
	"encoding/json"
	"encoding/xml"
	"errors"
	"flag"
	"fmt"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/spf13/cobra"

	"github.com/hugo-ai/hugo/cmd/hugo/core"
	"github.com/hugo-ai/hugo/internal/bot/app/ipc"
	"github.com/hugo-ai/hugo/internal/buildinfo"
	"github.com/hugo-ai/hugo/internal/telemetry"
)

var updateGolden = flag.Bool("update", false, "update golden unit files in testdata/")

type recordedCall struct {
	name string
	args []string
}

type fakeRunner struct {
	mu      sync.Mutex
	calls   []recordedCall
	active  bool
	handler func(name string, args []string) (string, string, error)
}

func (f *fakeRunner) Run(_ context.Context, name string, args ...string) (string, string, error) {
	f.mu.Lock()
	cp := make([]string, len(args))
	copy(cp, args)
	f.calls = append(f.calls, recordedCall{name: name, args: cp})
	h := f.handler
	f.mu.Unlock()

	if h != nil {
		return h(name, cp)
	}

	joined := name + " " + strings.Join(cp, " ")
	switch {
	case joined == "systemctl --user daemon-reload":
		return "", "", nil
	case joined == "systemctl --user enable --now "+SystemdUnitName:
		f.mu.Lock()
		f.active = true
		f.mu.Unlock()
		return "", "", nil
	case joined == "systemctl --user disable --now "+SystemdUnitName:
		f.mu.Lock()
		f.active = false
		f.mu.Unlock()
		return "", "", nil
	case joined == "systemctl --user is-active hugod":
		f.mu.Lock()
		act := f.active
		f.mu.Unlock()
		if act {
			return "active\n", "", nil
		}
		return "inactive\n", "", errors.New("exit status 3")

	case name == "launchctl" && len(cp) >= 1 && cp[0] == "bootout":
		f.mu.Lock()
		f.active = false
		f.mu.Unlock()
		return "", "", nil
	case name == "launchctl" && len(cp) >= 1 && (cp[0] == "bootstrap" || cp[0] == "kickstart"):
		f.mu.Lock()
		f.active = true
		f.mu.Unlock()
		return "", "", nil
	case name == "launchctl" && len(cp) >= 1 && cp[0] == "print":
		f.mu.Lock()
		act := f.active
		f.mu.Unlock()
		if act {
			return "gui/501/ai.hugo.hugod = {\n\tstate = running\n}\n", "", nil
		}
		return "", "Could not find service", errors.New("exit status 113")

	case name == "schtasks.exe" && len(cp) >= 1 && (cp[0] == "/Create" || cp[0] == "/Run"):
		f.mu.Lock()
		f.active = true
		f.mu.Unlock()
		return "SUCCESS\n", "", nil
	case name == "schtasks.exe" && len(cp) >= 1 && (cp[0] == "/End" || cp[0] == "/Delete"):
		f.mu.Lock()
		f.active = false
		f.mu.Unlock()
		return "SUCCESS\n", "", nil
	case name == "schtasks.exe" && len(cp) >= 1 && cp[0] == "/Query":
		f.mu.Lock()
		act := f.active
		f.mu.Unlock()
		if act {
			return "TaskName: \\HUGO\\hugod\nStatus: Running\n", "", nil
		}
		return "", "ERROR: The system cannot find the file specified.", errors.New("exit status 1")
	}
	return "", "", fmt.Errorf("unexpected command: %s", joined)
}

func (f *fakeRunner) callStrings() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	out := make([]string, 0, len(f.calls))
	for _, c := range f.calls {
		out = append(out, c.name+" "+strings.Join(c.args, " "))
	}
	return out
}

func runServiceCLI(t *testing.T, deps *core.Deps, runner CommandRunner, args ...string) (string, string, int) {
	t.Helper()
	var stdout, stderr bytes.Buffer
	if deps == nil {
		deps = &core.Deps{}
	}
	deps.Stdout = &stdout
	deps.Stderr = &stderr
	if deps.Options == nil {
		deps.Options = &core.Options{}
	}

	root := &cobra.Command{
		Use:                "hugo",
		SilenceErrors:      true,
		SilenceUsage:       true,
		DisableSuggestions: true,
	}
	root.SetOut(&stdout)
	root.SetErr(&stderr)
	root.SetFlagErrorFunc(func(_ *cobra.Command, _ error) error {
		return &core.UsageError{Msg: "invalid flag"}
	})
	root.PersistentFlags().StringVar(&deps.Options.Socket, "socket", "", "")
	root.PersistentFlags().StringVar(&deps.Options.Cloud, "cloud", "", "")
	root.PersistentFlags().BoolVar(&deps.Options.JSON, "json", false, "")
	root.PersistentFlags().StringVar(&deps.Options.DataDir, "data-dir", "", "")
	root.AddCommand(NewCommandWithRunner(deps, runner))
	root.SetArgs(args)

	err := root.ExecuteContext(context.Background())
	if err == nil {
		return stdout.String(), stderr.String(), 0
	}
	var usageErr *core.UsageError
	if errors.As(err, &usageErr) {
		_, _ = fmt.Fprintf(&stderr, "hugo: %s\n", usageErr.Msg)
		return stdout.String(), stderr.String(), 2
	}
	_, _ = fmt.Fprintf(&stderr, "hugo: %s\n", telemetry.ScrubString(err.Error(), false))
	return stdout.String(), stderr.String(), 1
}

func assertGolden(t *testing.T, name, got string) {
	t.Helper()
	path := filepath.Join("testdata", name)
	if *updateGolden {
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatalf("MkdirAll: %v", err)
		}
		if err := os.WriteFile(path, []byte(got), 0o644); err != nil {
			t.Fatalf("WriteFile(%s): %v", path, err)
		}
		return
	}
	wantBytes, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("ReadFile(%s): %v (run with -update to generate)", path, err)
	}
	if string(wantBytes) != got {
		t.Fatalf("golden mismatch for %s:\n--- want ---\n%s--- got ---\n%s", name, string(wantBytes), got)
	}
}

func findRepoRoot(t *testing.T) string {
	t.Helper()
	wd, err := os.Getwd()
	if err != nil {
		t.Fatalf("Getwd: %v", err)
	}
	dir := wd
	for {
		if _, err := os.Stat(filepath.Join(dir, "go.mod")); err == nil {
			return dir
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			t.Fatalf("go.mod not found above %s", wd)
		}
		dir = parent
	}
}

// AC-1: Given Linux with systemd user sessions, when `hugo service install`
// runs, then `systemctl --user is-active hugod` reports active.
func TestRUNSERVICE_AC1_LinuxSystemdUserInstallActive(t *testing.T) {
	home := t.TempDir()
	xdg := filepath.Join(home, ".config")
	dataDir := filepath.Join(home, ".hugo")
	sockPath := filepath.Join(dataDir, "hugod.sock")
	runner := &fakeRunner{}

	var logBuf bytes.Buffer
	logger := telemetry.NewLogger("hugo", telemetry.WithLogOutput(&logBuf), telemetry.WithDisableOTelLogBridge())

	deps := &core.Deps{
		Env: map[string]string{
			"HOME":            home,
			"XDG_CONFIG_HOME": xdg,
			"HUGO_DATA_DIR":   dataDir,
		},
		Logger: logger,
	}

	out, errOut, code := runServiceCLI(t, deps, runner,
		"--socket", sockPath,
		"service", "install",
		"--os", "linux",
		"--binary", "/usr/local/bin/hugod",
		"--listen", "127.0.0.1:7717",
	)
	if code != 0 {
		t.Fatalf("hugo service install exit = %d, want 0; stderr=%s", code, errOut)
	}
	if !strings.Contains(out, "active") {
		t.Fatalf("stdout = %q, want active", out)
	}

	unitPath := filepath.Join(xdg, "systemd", "user", SystemdUnitName)
	unitBytes, err := os.ReadFile(unitPath)
	if err != nil {
		t.Fatalf("expected systemd unit file at %s: %v", unitPath, err)
	}
	if !strings.Contains(string(unitBytes), "ExecStart=/usr/local/bin/hugod serve") {
		t.Fatalf("unit missing ExecStart: %s", string(unitBytes))
	}

	// Verify exact systemctl --user sequence including `is-active hugod`.
	wantCalls := []string{
		"systemctl --user daemon-reload",
		"systemctl --user enable --now hugod.service",
		"systemctl --user is-active hugod",
	}
	gotCalls := runner.callStrings()
	if len(gotCalls) != len(wantCalls) {
		t.Fatalf("systemctl calls = %v, want %v", gotCalls, wantCalls)
	}
	for i := range wantCalls {
		if gotCalls[i] != wantCalls[i] {
			t.Fatalf("call[%d] = %q, want %q", i, gotCalls[i], wantCalls[i])
		}
	}

	// Direct check: `systemctl --user is-active hugod` reports active.
	activeOut, _, activeErr := runner.Run(context.Background(), "systemctl", "--user", "is-active", "hugod")
	if activeErr != nil || strings.TrimSpace(activeOut) != "active" {
		t.Fatalf("systemctl --user is-active hugod = %q, err=%v, want active", activeOut, activeErr)
	}

	// `hugo service status --json` reports installed and active.
	statusOut, statusErr, statusCode := runServiceCLI(t, deps, runner,
		"--json", "--socket", sockPath, "service", "status", "--os", "linux",
	)
	if statusCode != 0 {
		t.Fatalf("hugo service status exit = %d, want 0; stderr=%s", statusCode, statusErr)
	}
	var status StatusResult
	if err := json.Unmarshal([]byte(statusOut), &status); err != nil {
		t.Fatalf("decode status json: %v", err)
	}
	if !status.Installed || status.ServiceState != "active" || status.UnitPath != unitPath {
		t.Fatalf("unexpected status: %+v", status)
	}

	// `hugo service uninstall` stops/disables and removes the unit file.
	unOut, unErr, unCode := runServiceCLI(t, deps, runner, "service", "uninstall", "--os", "linux")
	if unCode != 0 {
		t.Fatalf("hugo service uninstall exit = %d, want 0; stderr=%s", unCode, unErr)
	}
	if !strings.Contains(unOut, "Uninstalled") {
		t.Fatalf("uninstall stdout = %q, want Uninstalled", unOut)
	}
	if _, err := os.Stat(unitPath); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("unit file still exists after uninstall: err=%v", err)
	}
}

// AC-2: Given a second `hugod serve` while the service runs, when it starts,
// then it exits 1 with `already running (pid …)`.
func TestRUNSERVICE_AC2_SecondHugodServeExits1AlreadyRunning(t *testing.T) {
	t.Run("lock_conflict_and_release", func(t *testing.T) {
		dataDir := t.TempDir()
		lock1, err := AcquireLock(dataDir)
		if err != nil {
			t.Fatalf("first AcquireLock: %v", err)
		}
		defer func() { _ = lock1.Release() }()

		// Second acquisition fails with AlreadyRunningError carrying exact message.
		lock2, err := AcquireLock(dataDir)
		if err == nil {
			_ = lock2.Release()
			t.Fatalf("expected second AcquireLock to fail with AlreadyRunningError")
		}
		var arErr *AlreadyRunningError
		if !errors.As(err, &arErr) {
			t.Fatalf("err = %T (%v), want *AlreadyRunningError", err, err)
		}
		wantMsg := fmt.Sprintf("already running (pid %d)", os.Getpid())
		if err.Error() != wantMsg {
			t.Fatalf("err.Error() = %q, want %q", err.Error(), wantMsg)
		}

		// CheckRunning detects the live lock holder.
		st := CheckRunning(context.Background(), dataDir, "")
		if !st.Running || st.PID != os.Getpid() {
			t.Fatalf("CheckRunning = %+v, want Running=true PID=%d", st, os.Getpid())
		}

		// Install refuses without --force when an unmanaged daemon is running.
		mgr := &Manager{
			Spec: Spec{
				OS:            "linux",
				BinaryPath:    "/usr/local/bin/hugod",
				HomeDir:       t.TempDir(),
				DataDir:       dataDir,
				SocketPath:    filepath.Join(dataDir, "hugod.sock"),
				ListenAddr:    DefaultListenAddr,
				XDGConfigHome: filepath.Join(t.TempDir(), ".config"),
			},
			Runner: &fakeRunner{},
		}
		if _, err := mgr.Install(context.Background(), false, false); !errors.As(err, &arErr) {
			t.Fatalf("Install with running instance err = %v, want *AlreadyRunningError", err)
		}

		// After releasing lock1, a subsequent AcquireLock succeeds cleanly.
		if err := lock1.Release(); err != nil {
			t.Fatalf("lock1.Release: %v", err)
		}
		lock3, err := AcquireLock(dataDir)
		if err != nil {
			t.Fatalf("AcquireLock after Release: %v", err)
		}
		_ = lock3.Release()
	})

	t.Run("second_hugod_serve_process_exits_1", func(t *testing.T) {
		if runtime.GOOS == "windows" {
			t.Skip("unix socket daemon integration test runs on Unix platforms")
		}
		repoRoot := findRepoRoot(t)
		binPath := filepath.Join(t.TempDir(), "hugod")
		buildCmd := exec.Command("go", "build", "-o", binPath, "./cmd/hugod")
		buildCmd.Dir = repoRoot
		if out, err := buildCmd.CombinedOutput(); err != nil {
			t.Fatalf("go build ./cmd/hugod failed: %v\n%s", err, string(out))
		}

		tmpDir, err := os.MkdirTemp("", "hugod-svc-ac2-")
		if err != nil {
			t.Fatalf("MkdirTemp: %v", err)
		}
		defer func() { _ = os.RemoveAll(tmpDir) }()

		dataDir := filepath.Join(tmpDir, "data")
		sock1 := filepath.Join(tmpDir, "hugod1.sock")
		sock2 := filepath.Join(tmpDir, "hugod2.sock")
		port1 := reserveLoopbackAddr(t)
		port2 := reserveLoopbackAddr(t)

		env := append(os.Environ(),
			"HUGO_DISABLE_OS_KEYCHAIN=1",
			"DBUS_SESSION_BUS_ADDRESS=",
			"HUGO_DATA_DIR="+dataDir,
			"OTEL_SDK_DISABLED=true",
		)

		ctx1, cancel1 := context.WithCancel(context.Background())
		defer cancel1()
		cmd1 := exec.CommandContext(ctx1, binPath, "serve",
			"--listen", port1,
			"--socket", sock1,
			"--data-dir", dataDir,
		)
		cmd1.Env = env
		var stderr1 bytes.Buffer
		cmd1.Stderr = &stderr1
		if err := cmd1.Start(); err != nil {
			t.Fatalf("start first hugod serve: %v", err)
		}
		defer func() {
			cancel1()
			_ = cmd1.Wait()
		}()

		// Wait for first hugod serve /healthz to respond 200.
		deadline := time.Now().Add(10 * time.Second)
		hc := &http.Client{Timeout: 500 * time.Millisecond}
		ready := false
		for time.Now().Before(deadline) {
			resp, err := hc.Get("http://" + port1 + "/healthz")
			if err == nil {
				_ = resp.Body.Close()
				if resp.StatusCode == http.StatusOK {
					ready = true
					break
				}
			}
			time.Sleep(50 * time.Millisecond)
		}
		if !ready {
			t.Fatalf("first hugod serve did not become ready; stderr=%s", stderr1.String())
		}

		// Launch second hugod serve against the SAME dataDir.
		cmd2 := exec.Command(binPath, "serve",
			"--listen", port2,
			"--socket", sock2,
			"--data-dir", dataDir,
		)
		cmd2.Env = env
		var out2, err2 bytes.Buffer
		cmd2.Stdout = &out2
		cmd2.Stderr = &err2
		runErr := cmd2.Run()
		if runErr == nil {
			t.Fatalf("second hugod serve exited 0, want exit 1")
		}
		var exitErr *exec.ExitError
		if !errors.As(runErr, &exitErr) || exitErr.ExitCode() != 1 {
			t.Fatalf("second hugod serve exit = %v, want exit code 1; stderr=%s", runErr, err2.String())
		}
		wantSubstr := fmt.Sprintf("already running (pid %d)", cmd1.Process.Pid)
		if !strings.Contains(err2.String(), wantSubstr) {
			t.Fatalf("second hugod serve stderr = %q, want substring %q", err2.String(), wantSubstr)
		}
	})
}

// AC-3: Unit file golden tests per OS (macOS launchd, Linux systemd user unit,
// Windows Task Scheduler XML), socket detection, CLI lifecycle, G-024 hygiene,
// and run.run_service structured telemetry.
func TestRUNSERVICE_AC3_OSUnitGoldensAndCLIContract(t *testing.T) {
	t.Run("macos_launchd_golden", func(t *testing.T) {
		spec := Spec{
			OS:         "darwin",
			BinaryPath: "/usr/local/bin/hugod",
			HomeDir:    "/Users/alice",
			DataDir:    "/Users/alice/.hugo",
			SocketPath: "/Users/alice/.hugo/hugod.sock",
			ListenAddr: "127.0.0.1:7717",
			LogDir:     "/Users/alice/.hugo/logs",
			UserUID:    501,
		}
		unitPath, err := spec.UnitPath()
		if err != nil {
			t.Fatalf("UnitPath: %v", err)
		}
		if unitPath != "/Users/alice/Library/LaunchAgents/ai.hugo.hugod.plist" {
			t.Fatalf("darwin UnitPath = %q", unitPath)
		}
		got, err := RenderUnit(spec)
		if err != nil {
			t.Fatalf("RenderUnit(darwin): %v", err)
		}
		assertValidXML(t, got)
		assertGolden(t, "macos_launchd.plist.golden", got)
	})

	t.Run("linux_systemd_golden", func(t *testing.T) {
		spec := Spec{
			OS:            "linux",
			BinaryPath:    "/usr/local/bin/hugod",
			HomeDir:       "/home/alice",
			XDGConfigHome: "/home/alice/.config",
			DataDir:       "/home/alice/.hugo",
			SocketPath:    "/home/alice/.hugo/hugod.sock",
			ListenAddr:    "127.0.0.1:7717",
		}
		unitPath, err := spec.UnitPath()
		if err != nil {
			t.Fatalf("UnitPath: %v", err)
		}
		if unitPath != "/home/alice/.config/systemd/user/hugod.service" {
			t.Fatalf("linux UnitPath = %q", unitPath)
		}
		got, err := RenderUnit(spec)
		if err != nil {
			t.Fatalf("RenderUnit(linux): %v", err)
		}
		assertGolden(t, "linux_systemd.service.golden", got)

		// Spaces in paths are quoted safely for systemd.
		spaced := spec
		spaced.BinaryPath = "/opt/my hugo/hugod"
		spaced.DataDir = "/home/alice/my hugo"
		spaced.SocketPath = "/home/alice/my hugo/hugod.sock"
		spacedUnit, err := RenderUnit(spaced)
		if err != nil {
			t.Fatalf("RenderUnit(spaced): %v", err)
		}
		if !strings.Contains(spacedUnit, `ExecStart="/opt/my hugo/hugod" serve`) {
			t.Fatalf("spaced ExecStart not quoted: %s", spacedUnit)
		}
	})

	t.Run("windows_task_xml_golden", func(t *testing.T) {
		spec := Spec{
			OS:         "windows",
			BinaryPath: `C:\Program Files\HUGO\hugod.exe`,
			HomeDir:    `C:\Users\alice`,
			DataDir:    `C:\Users\alice\.hugo`,
			SocketPath: `\\.\pipe\hugod`,
			ListenAddr: "127.0.0.1:7717",
		}
		unitPath, err := spec.UnitPath()
		if err != nil {
			t.Fatalf("UnitPath: %v", err)
		}
		if unitPath != `C:\Users\alice\.hugo\service\hugod-task.xml` {
			t.Fatalf("windows UnitPath = %q", unitPath)
		}
		got, err := RenderUnit(spec)
		if err != nil {
			t.Fatalf("RenderUnit(windows): %v", err)
		}
		assertValidXML(t, got)
		assertGolden(t, "windows_task.xml.golden", got)
	})

	t.Run("macos_and_windows_lifecycle_dry_run_socket_and_telemetry", func(t *testing.T) {
		// macOS install -> status -> uninstall
		macHome := t.TempDir()
		macRunner := &fakeRunner{}
		var logBuf bytes.Buffer
		logger := telemetry.NewLogger("hugo", telemetry.WithLogOutput(&logBuf), telemetry.WithDisableOTelLogBridge())
		macDeps := &core.Deps{
			Env:    map[string]string{"HOME": macHome, "HUGO_DATA_DIR": filepath.Join(macHome, ".hugo")},
			Logger: logger,
		}

		// Dry-run writes nothing to disk and runs zero OS commands.
		dryOut, dryErr, dryCode := runServiceCLI(t, macDeps, macRunner, "service", "install", "--os", "darwin", "--binary", "/usr/local/bin/hugod", "--dry-run")
		if dryCode != 0 {
			t.Fatalf("darwin dry-run exit = %d, stderr=%s", dryCode, dryErr)
		}
		if !strings.Contains(dryOut, ServiceLabel) || len(macRunner.callStrings()) != 0 {
			t.Fatalf("dry-run stdout=%q calls=%v", dryOut, macRunner.callStrings())
		}

		// Real macOS install + status + uninstall
		if _, errOut, code := runServiceCLI(t, macDeps, macRunner, "service", "install", "--os", "darwin", "--binary", "/usr/local/bin/hugod"); code != 0 {
			t.Fatalf("darwin install failed (%d): %s", code, errOut)
		}
		if out, errOut, code := runServiceCLI(t, macDeps, macRunner, "service", "status", "--os", "darwin"); code != 0 || !strings.Contains(out, "active") {
			t.Fatalf("darwin status (%d): out=%q err=%q", code, out, errOut)
		}
		if _, errOut, code := runServiceCLI(t, macDeps, macRunner, "service", "uninstall", "--os", "darwin"); code != 0 {
			t.Fatalf("darwin uninstall failed (%d): %s", code, errOut)
		}

		// Windows install + status + uninstall (simulated with POSIX temp DataDir)
		winHome := t.TempDir()
		winRunner := &fakeRunner{}
		winDeps := &core.Deps{
			Env:    map[string]string{"HOME": winHome, "HUGO_DATA_DIR": filepath.Join(winHome, ".hugo")},
			Logger: logger,
		}
		if _, errOut, code := runServiceCLI(t, winDeps, winRunner, "service", "install", "--os", "windows", "--binary", `C:\Program Files\HUGO\hugod.exe`); code != 0 {
			t.Fatalf("windows install failed (%d): %s", code, errOut)
		}
		if out, errOut, code := runServiceCLI(t, winDeps, winRunner, "--json", "service", "status", "--os", "windows"); code != 0 || !strings.Contains(out, `"service_state":"active"`) {
			t.Fatalf("windows status (%d): out=%q err=%q", code, out, errOut)
		}
		if _, errOut, code := runServiceCLI(t, winDeps, winRunner, "service", "uninstall", "--os", "windows"); code != 0 {
			t.Fatalf("windows uninstall failed (%d): %s", code, errOut)
		}

		// Socket /healthz detection when running without PID file
		if runtime.GOOS != "windows" {
			sockDir, err := os.MkdirTemp("", "hugo-svc-sock-")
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

			st := CheckRunning(context.Background(), t.TempDir(), sockPath)
			if !st.Running || !st.SocketReachable || st.ServerVersion != buildinfo.FullVersion() {
				t.Fatalf("socket CheckRunning = %+v, want Running+SocketReachable+%s", st, buildinfo.FullVersion())
			}
		}

		// Non-loopback --listen rejected; unknown flag never echoes sentinel (G-024).
		if _, _, code := runServiceCLI(t, macDeps, macRunner, "service", "install", "--os", "linux", "--listen", "0.0.0.0:7717", "--dry-run"); code != 1 {
			t.Fatalf("non-loopback --listen exit = %d, want 1", code)
		}
		const sentinel = "service_secret_sentinel_9988"
		out, errOut, code := runServiceCLI(t, macDeps, macRunner, "service", "install", "--"+sentinel)
		if code != 2 || strings.Contains(out, sentinel) || strings.Contains(errOut, sentinel) {
			t.Fatalf("G-024 violation: code=%d out=%q err=%q", code, out, errOut)
		}

		// Verify run.run_service telemetry record has all required fields.
		var sawInstallLog bool
		for _, line := range strings.Split(strings.TrimSpace(logBuf.String()), "\n") {
			var rec map[string]any
			if err := json.Unmarshal([]byte(line), &rec); err != nil {
				t.Fatalf("invalid telemetry log JSON %q: %v", line, err)
			}
			if rec["msg"] == "run.run_service" && rec["outcome"] == "service_installed" {
				sawInstallLog = true
				for _, k := range []string{"ts", "level", "msg", "service", "version", "commit", "trace_id", "span_id", "account_id", "bot_id", "run_id", "outcome"} {
					if _, ok := rec[k]; !ok {
						t.Fatalf("telemetry log missing field %q: %v", k, rec)
					}
				}
			}
		}
		if !sawInstallLog {
			t.Fatalf("missing run.run_service service_installed log in %s", logBuf.String())
		}
	})
}

func assertValidXML(t *testing.T, content string) {
	t.Helper()
	dec := xml.NewDecoder(strings.NewReader(content))
	for {
		if _, err := dec.Token(); err != nil {
			if errors.Is(err, context.Canceled) {
				t.Fatalf("xml decode canceled")
			}
			if err.Error() == "EOF" {
				return
			}
			t.Fatalf("invalid XML: %v\n%s", err, content)
		}
	}
}

func reserveLoopbackAddr(t *testing.T) string {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("reserve loopback port: %v", err)
	}
	addr := ln.Addr().String()
	_ = ln.Close()
	return addr
}
