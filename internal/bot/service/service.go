// Package service manages installing, uninstalling, and inspecting hugod as a
// user-level login service on macOS (launchd), Linux (systemd user unit), and
// Windows (Task Scheduler login service / SCM), plus single-instance PID
// locking so a second `hugod serve` exits cleanly with `already running (pid …)`.
package service

import (
	"bytes"
	"context"
	"encoding/json"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"text/tabwriter"
	"time"

	"github.com/spf13/cobra"

	"github.com/hugo-ai/hugo/api/gen"
	"github.com/hugo-ai/hugo/cmd/hugo/core"
	"github.com/hugo-ai/hugo/internal/bot/app/ipc"
	"github.com/hugo-ai/hugo/internal/buildinfo"
	"github.com/hugo-ai/hugo/internal/telemetry"
)

const (
	// ServiceLabel is the launchd label on macOS.
	ServiceLabel = "ai.hugo.hugod"

	// SystemdUnitName is the systemd user unit name on Linux.
	SystemdUnitName = "hugod.service"

	// WindowsTaskName is the Task Scheduler task path on Windows.
	WindowsTaskName = `HUGO\hugod`

	// DefaultListenAddr matches internal/bot/app.DefaultListenAddr without
	// importing internal/bot/app (keeping SQLite out of the hugo CLI binary).
	DefaultListenAddr = "127.0.0.1:7717"

	pidFileName       = "hugod.pid"
	socketProbeTimout = 1500 * time.Millisecond
)

// AlreadyRunningError indicates another hugod instance already holds the
// single-instance lock for the target data directory (AC-2).
type AlreadyRunningError struct {
	PID int
}

func (e *AlreadyRunningError) Error() string {
	if e != nil && e.PID > 0 {
		return fmt.Sprintf("already running (pid %d)", e.PID)
	}
	return "already running (pid unknown)"
}

// InstanceLock represents an active single-instance lock for a running hugod.
type InstanceLock struct {
	mu   sync.Mutex
	lock *platformLock
}

// AcquireLock acquires the single-instance lock at <dataDir>/hugod.pid.
// Returns *AlreadyRunningError ("already running (pid …)") when another live
// hugod instance already holds the lock.
func AcquireLock(dataDir string) (*InstanceLock, error) {
	pl, err := acquirePlatformLock(dataDir)
	if err != nil {
		return nil, err
	}
	return &InstanceLock{lock: pl}, nil
}

// Release releases the single-instance lock and removes the PID file.
func (l *InstanceLock) Release() error {
	if l == nil {
		return nil
	}
	l.mu.Lock()
	pl := l.lock
	l.lock = nil
	l.mu.Unlock()
	if pl == nil {
		return nil
	}
	return pl.release()
}

// WireApp wires single-instance lock acquisition and shutdown release into
// hugod's startup sequence from cmd/hugod/wire.go. In-memory/ephemeral apps
// with an empty dataDir skip locking.
func WireApp(dataDir string, addCloseHook func(func(context.Context) error), logger *slog.Logger) error {
	if strings.TrimSpace(dataDir) == "" {
		return nil
	}
	lock, err := AcquireLock(dataDir)
	if err != nil {
		if logger != nil {
			logger.Info("run.run_service",
				slog.String("account_id", ""),
				slog.String("bot_id", ""),
				slog.String("run_id", ""),
				slog.String("outcome", "already_running"),
			)
		}
		return err
	}
	if addCloseHook != nil {
		addCloseHook(func(context.Context) error {
			return lock.Release()
		})
	}
	if logger != nil {
		logger.Info("run.run_service",
			slog.String("account_id", ""),
			slog.String("bot_id", ""),
			slog.String("run_id", ""),
			slog.String("outcome", "lock_acquired"),
		)
	}
	return nil
}

// RunningState summarizes whether a hugod instance is currently active.
type RunningState struct {
	Running         bool   `json:"running"`
	PID             int    `json:"pid,omitempty"`
	Source          string `json:"source,omitempty"`
	SocketReachable bool   `json:"socket_reachable"`
	ServerVersion   string `json:"server_version,omitempty"`
}

// CheckRunning detects a running hugod instance via the PID lock file and,
// when socketPath is provided, an unauthenticated /healthz probe over IPC.
func CheckRunning(ctx context.Context, dataDir, socketPath string) RunningState {
	state := RunningState{}
	if strings.TrimSpace(dataDir) != "" {
		running, pid, src := inspectPlatformLock(dataDir)
		state.Running = running
		state.PID = pid
		state.Source = src
	}
	if strings.TrimSpace(socketPath) != "" && !strings.EqualFold(socketPath, "none") {
		if ver, ok := probeSocketHealth(ctx, socketPath); ok {
			state.Running = true
			state.SocketReachable = true
			state.ServerVersion = ver
			if state.Source == "" {
				state.Source = "socket_healthz"
			}
		}
	}
	return state
}

func probeSocketHealth(ctx context.Context, socketPath string) (string, bool) {
	if ctx == nil {
		ctx = context.Background()
	}
	pctx, cancel := context.WithTimeout(ctx, socketProbeTimout)
	defer cancel()

	hc := &http.Client{
		Timeout: socketProbeTimout,
		Transport: &http.Transport{
			DialContext: func(dialCtx context.Context, _, _ string) (net.Conn, error) {
				return ipc.Dial(dialCtx, socketPath)
			},
		},
	}
	req, err := http.NewRequestWithContext(pctx, http.MethodGet, "http://hugod/healthz", nil)
	if err != nil {
		return "", false
	}
	resp, err := hc.Do(req)
	if err != nil {
		return "", false
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		return "", false
	}
	var report gen.FleetReport
	_ = json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(&report)
	ver := strings.TrimSpace(report.Version)
	if ver == "" {
		ver = strings.TrimSpace(resp.Header.Get(buildinfo.HeaderVersion))
	}
	return ver, true
}

// CommandRunner executes external OS service-manager commands (launchctl,
// systemctl, schtasks). Injectable for hermetic unit tests.
type CommandRunner interface {
	Run(ctx context.Context, name string, args ...string) (stdout string, stderr string, err error)
}

type execRunner struct{}

func (execRunner) Run(ctx context.Context, name string, args ...string) (string, string, error) {
	cmd := exec.CommandContext(ctx, name, args...)
	var outBuf, errBuf bytes.Buffer
	cmd.Stdout = &outBuf
	cmd.Stderr = &errBuf
	err := cmd.Run()
	return outBuf.String(), errBuf.String(), err
}

// Spec configures the rendered OS login service definition for hugod.
type Spec struct {
	OS            string
	BinaryPath    string
	DataDir       string
	SocketPath    string
	ListenAddr    string
	LogDir        string
	HomeDir       string
	XDGConfigHome string
	UserUID       int
}

// Normalize fills sensible defaults and validates loopback-only binding.
func (s *Spec) Normalize() error {
	if strings.TrimSpace(s.OS) == "" {
		s.OS = runtime.GOOS
	}
	s.OS = strings.ToLower(strings.TrimSpace(s.OS))
	switch s.OS {
	case "darwin", "linux", "windows":
	default:
		return fmt.Errorf("unsupported operating system %q (supported: darwin, linux, windows)", s.OS)
	}
	if strings.TrimSpace(s.ListenAddr) == "" {
		s.ListenAddr = DefaultListenAddr
	}
	if err := validateLoopbackAddr(s.ListenAddr); err != nil {
		return err
	}
	if strings.TrimSpace(s.HomeDir) == "" {
		home, err := os.UserHomeDir()
		if err != nil || strings.TrimSpace(home) == "" {
			return errors.New("could not determine user home directory")
		}
		s.HomeDir = home
	}
	if strings.TrimSpace(s.DataDir) == "" {
		s.DataDir = joinOSPath(s.OS, s.HomeDir, ".hugo")
	}
	if strings.TrimSpace(s.SocketPath) == "" {
		if s.OS == "windows" {
			s.SocketPath = `\\.\pipe\hugod`
		} else {
			s.SocketPath = joinOSPath(s.OS, s.DataDir, "hugod.sock")
		}
	}
	if strings.TrimSpace(s.LogDir) == "" {
		s.LogDir = joinOSPath(s.OS, s.DataDir, "logs")
	}
	if strings.TrimSpace(s.BinaryPath) == "" {
		s.BinaryPath = resolveHugodBinary(s.OS)
	}
	if s.UserUID < 0 {
		s.UserUID = os.Getuid()
	}
	return nil
}

// UnitPath returns the OS-standard per-user login service definition path.
func (s Spec) UnitPath() (string, error) {
	if err := s.Normalize(); err != nil {
		return "", err
	}
	switch s.OS {
	case "darwin":
		return joinOSPath("darwin", s.HomeDir, "Library", "LaunchAgents", ServiceLabel+".plist"), nil
	case "linux":
		cfgBase := strings.TrimSpace(s.XDGConfigHome)
		if cfgBase == "" {
			cfgBase = joinOSPath("linux", s.HomeDir, ".config")
		}
		return joinOSPath("linux", cfgBase, "systemd", "user", SystemdUnitName), nil
	case "windows":
		return joinOSPath("windows", s.DataDir, "service", "hugod-task.xml"), nil
	default:
		return "", fmt.Errorf("unsupported operating system %q", s.OS)
	}
}

// RenderUnit renders the OS-native service definition file for s.OS.
func RenderUnit(s Spec) (string, error) {
	if err := s.Normalize(); err != nil {
		return "", err
	}
	switch s.OS {
	case "darwin":
		return renderLaunchdPlist(s), nil
	case "linux":
		return renderSystemdUnit(s), nil
	case "windows":
		return renderWindowsTaskXML(s), nil
	default:
		return "", fmt.Errorf("unsupported operating system %q", s.OS)
	}
}

func renderLaunchdPlist(s Spec) string {
	outLog := joinOSPath("darwin", s.LogDir, "hugod.out.log")
	errLog := joinOSPath("darwin", s.LogDir, "hugod.err.log")
	var b strings.Builder
	b.WriteString(`<?xml version="1.0" encoding="UTF-8"?>` + "\n")
	b.WriteString(`<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">` + "\n")
	b.WriteString(`<plist version="1.0">` + "\n")
	b.WriteString(`<dict>` + "\n")
	b.WriteString("\t<key>Label</key>\n")
	b.WriteString("\t<string>" + xmlEscape(ServiceLabel) + "</string>\n")
	b.WriteString("\t<key>ProgramArguments</key>\n")
	b.WriteString("\t<array>\n")
	for _, arg := range []string{
		s.BinaryPath,
		"serve",
		"--listen", s.ListenAddr,
		"--socket", s.SocketPath,
		"--data-dir", s.DataDir,
	} {
		b.WriteString("\t\t<string>" + xmlEscape(arg) + "</string>\n")
	}
	b.WriteString("\t</array>\n")
	b.WriteString("\t<key>EnvironmentVariables</key>\n")
	b.WriteString("\t<dict>\n")
	b.WriteString("\t\t<key>HUGO_DATA_DIR</key>\n")
	b.WriteString("\t\t<string>" + xmlEscape(s.DataDir) + "</string>\n")
	b.WriteString("\t\t<key>HUGOD_LISTEN_ADDR</key>\n")
	b.WriteString("\t\t<string>" + xmlEscape(s.ListenAddr) + "</string>\n")
	b.WriteString("\t\t<key>HUGOD_SOCKET</key>\n")
	b.WriteString("\t\t<string>" + xmlEscape(s.SocketPath) + "</string>\n")
	b.WriteString("\t</dict>\n")
	b.WriteString("\t<key>RunAtLoad</key>\n")
	b.WriteString("\t<true/>\n")
	b.WriteString("\t<key>KeepAlive</key>\n")
	b.WriteString("\t<dict>\n")
	b.WriteString("\t\t<key>SuccessfulExit</key>\n")
	b.WriteString("\t\t<false/>\n")
	b.WriteString("\t</dict>\n")
	b.WriteString("\t<key>ProcessType</key>\n")
	b.WriteString("\t<string>Background</string>\n")
	b.WriteString("\t<key>StandardOutPath</key>\n")
	b.WriteString("\t<string>" + xmlEscape(outLog) + "</string>\n")
	b.WriteString("\t<key>StandardErrorPath</key>\n")
	b.WriteString("\t<string>" + xmlEscape(errLog) + "</string>\n")
	b.WriteString("</dict>\n")
	b.WriteString("</plist>\n")
	return b.String()
}

func renderSystemdUnit(s Spec) string {
	execArgs := []string{
		systemdQuote(s.BinaryPath),
		"serve",
		"--listen", systemdQuote(s.ListenAddr),
		"--socket", systemdQuote(s.SocketPath),
		"--data-dir", systemdQuote(s.DataDir),
	}
	var b strings.Builder
	b.WriteString("[Unit]\n")
	b.WriteString("Description=HUGO Local Bot Daemon (hugod)\n")
	b.WriteString("After=network-online.target\n")
	b.WriteString("Wants=network-online.target\n\n")
	b.WriteString("[Service]\n")
	b.WriteString("Type=simple\n")
	b.WriteString("ExecStart=" + strings.Join(execArgs, " ") + "\n")
	b.WriteString("Environment=" + systemdEnvQuote("HUGO_DATA_DIR", s.DataDir) + "\n")
	b.WriteString("Environment=" + systemdEnvQuote("HUGOD_LISTEN_ADDR", s.ListenAddr) + "\n")
	b.WriteString("Environment=" + systemdEnvQuote("HUGOD_SOCKET", s.SocketPath) + "\n")
	b.WriteString("Restart=on-failure\n")
	b.WriteString("RestartSec=3\n")
	b.WriteString("NoNewPrivileges=true\n")
	b.WriteString("PrivateTmp=true\n")
	b.WriteString("UMask=0077\n\n")
	b.WriteString("[Install]\n")
	b.WriteString("WantedBy=default.target\n")
	return b.String()
}

func renderWindowsTaskXML(s Spec) string {
	args := fmt.Sprintf(`serve --listen %s --socket %s --data-dir %s`,
		windowsQuote(s.ListenAddr),
		windowsQuote(s.SocketPath),
		windowsQuote(s.DataDir),
	)
	var b strings.Builder
	b.WriteString(`<?xml version="1.0" encoding="UTF-8"?>` + "\n")
	b.WriteString(`<Task version="1.2" xmlns="http://schemas.microsoft.com/windows/2004/02/mit/task">` + "\n")
	b.WriteString("  <RegistrationInfo>\n")
	b.WriteString("    <Description>HUGO Local Bot Daemon (hugod)</Description>\n")
	b.WriteString("    <URI>\\" + xmlEscape(WindowsTaskName) + "</URI>\n")
	b.WriteString("  </RegistrationInfo>\n")
	b.WriteString("  <Triggers>\n")
	b.WriteString("    <LogonTrigger>\n")
	b.WriteString("      <Enabled>true</Enabled>\n")
	b.WriteString("    </LogonTrigger>\n")
	b.WriteString("  </Triggers>\n")
	b.WriteString("  <Principals>\n")
	b.WriteString("    <Principal id=\"Author\">\n")
	b.WriteString("      <LogonType>InteractiveToken</LogonType>\n")
	b.WriteString("      <RunLevel>LeastPrivilege</RunLevel>\n")
	b.WriteString("    </Principal>\n")
	b.WriteString("  </Principals>\n")
	b.WriteString("  <Settings>\n")
	b.WriteString("    <MultipleInstancesPolicy>IgnoreNew</MultipleInstancesPolicy>\n")
	b.WriteString("    <DisallowStartIfOnBatteries>false</DisallowStartIfOnBatteries>\n")
	b.WriteString("    <StopIfGoingOnBatteries>false</StopIfGoingOnBatteries>\n")
	b.WriteString("    <AllowHardTerminate>true</AllowHardTerminate>\n")
	b.WriteString("    <StartWhenAvailable>true</StartWhenAvailable>\n")
	b.WriteString("    <ExecutionTimeLimit>PT0S</ExecutionTimeLimit>\n")
	b.WriteString("    <RestartOnFailure>\n")
	b.WriteString("      <Interval>PT1M</Interval>\n")
	b.WriteString("      <Count>999</Count>\n")
	b.WriteString("    </RestartOnFailure>\n")
	b.WriteString("    <Enabled>true</Enabled>\n")
	b.WriteString("    <Hidden>true</Hidden>\n")
	b.WriteString("  </Settings>\n")
	b.WriteString("  <Actions Context=\"Author\">\n")
	b.WriteString("    <Exec>\n")
	b.WriteString("      <Command>" + xmlEscape(s.BinaryPath) + "</Command>\n")
	b.WriteString("      <Arguments>" + xmlEscape(args) + "</Arguments>\n")
	b.WriteString("      <WorkingDirectory>" + xmlEscape(s.DataDir) + "</WorkingDirectory>\n")
	b.WriteString("    </Exec>\n")
	b.WriteString("  </Actions>\n")
	b.WriteString("</Task>\n")
	return b.String()
}

// InstallResult describes the outcome of installing the hugod login service.
type InstallResult struct {
	OS           string       `json:"os"`
	UnitPath     string       `json:"unit_path"`
	ServiceState string       `json:"service_state"`
	DryRun       bool         `json:"dry_run,omitempty"`
	UnitContent  string       `json:"unit_content,omitempty"`
	Instance     RunningState `json:"instance"`
}

// StatusResult describes the installed login service and running daemon state.
type StatusResult struct {
	OS           string       `json:"os"`
	Installed    bool         `json:"installed"`
	UnitPath     string       `json:"unit_path"`
	ServiceState string       `json:"service_state"`
	Instance     RunningState `json:"instance"`
}

// Manager performs install, uninstall, and status operations against the host
// OS service manager (or an injected CommandRunner in tests).
type Manager struct {
	Spec   Spec
	Runner CommandRunner
	Logger *slog.Logger
}

func (m *Manager) runner() CommandRunner {
	if m != nil && m.Runner != nil {
		return m.Runner
	}
	return execRunner{}
}

func (m *Manager) emit(ctx context.Context, outcome string) {
	l := m.Logger
	if l == nil {
		l = telemetry.NewLogger("hugo", telemetry.WithLogOutput(io.Discard), telemetry.WithDisableOTelLogBridge())
	}
	l.InfoContext(ctx, "run.run_service",
		slog.String("account_id", ""),
		slog.String("bot_id", ""),
		slog.String("run_id", ""),
		slog.String("outcome", outcome),
	)
}

func hostUnitPath(spec Spec) (string, error) {
	if spec.OS == "windows" && runtime.GOOS != "windows" && strings.HasPrefix(spec.DataDir, "/") {
		return filepath.Join(spec.DataDir, "service", "hugod-task.xml"), nil
	}
	return spec.UnitPath()
}

func hostLogDir(spec Spec) string {
	if spec.OS == "windows" && runtime.GOOS != "windows" && strings.HasPrefix(spec.DataDir, "/") {
		return filepath.Join(spec.DataDir, "logs")
	}
	return spec.LogDir
}

// Install writes the OS login service unit file and enables + starts hugod.
// When dryRun is true, it returns the rendered unit without mutating disk or
// calling OS service commands. When another hugod instance is already running
// outside the service and force is false, Install returns *AlreadyRunningError.
func (m *Manager) Install(ctx context.Context, dryRun, force bool) (InstallResult, error) {
	spec := m.Spec
	if err := spec.Normalize(); err != nil {
		return InstallResult{}, err
	}
	unitPath, err := hostUnitPath(spec)
	if err != nil {
		return InstallResult{}, err
	}
	content, err := RenderUnit(spec)
	if err != nil {
		return InstallResult{}, err
	}

	running := CheckRunning(ctx, spec.DataDir, spec.SocketPath)
	if dryRun {
		m.emit(ctx, "service_install_dry_run")
		return InstallResult{
			OS:           spec.OS,
			UnitPath:     unitPath,
			ServiceState: "dry-run",
			DryRun:       true,
			UnitContent:  content,
			Instance:     running,
		}, nil
	}

	_, unitExistsErr := os.Stat(unitPath)
	unitExists := unitExistsErr == nil
	if running.Running && !unitExists && !force {
		m.emit(ctx, "service_install_already_running")
		return InstallResult{}, &AlreadyRunningError{PID: running.PID}
	}

	if err := os.MkdirAll(filepath.Dir(unitPath), 0o755); err != nil {
		return InstallResult{}, fmt.Errorf("create service unit directory: %w", err)
	}
	if err := os.MkdirAll(hostLogDir(spec), 0o700); err != nil {
		return InstallResult{}, fmt.Errorf("create log directory: %w", err)
	}
	if err := writeFileAtomic(unitPath, []byte(content), 0o644); err != nil {
		return InstallResult{}, fmt.Errorf("write service unit: %w", err)
	}

	r := m.runner()
	var state string
	switch spec.OS {
	case "linux":
		if _, errOut, err := r.Run(ctx, "systemctl", "--user", "daemon-reload"); err != nil {
			m.emit(ctx, "service_install_failed")
			return InstallResult{}, formatRunnerErr("systemctl --user daemon-reload", errOut, err)
		}
		if _, errOut, err := r.Run(ctx, "systemctl", "--user", "enable", "--now", SystemdUnitName); err != nil {
			m.emit(ctx, "service_install_failed")
			return InstallResult{}, formatRunnerErr("systemctl --user enable --now", errOut, err)
		}
		out, errOut, err := r.Run(ctx, "systemctl", "--user", "is-active", "hugod")
		state = strings.TrimSpace(out)
		if err != nil || state != "active" {
			m.emit(ctx, "service_install_not_active")
			if state == "" {
				state = "inactive"
			}
			return InstallResult{}, formatRunnerErr("systemctl --user is-active hugod ("+state+")", errOut, err)
		}

	case "darwin":
		domain := fmt.Sprintf("gui/%d", spec.UserUID)
		_, _, _ = r.Run(ctx, "launchctl", "bootout", domain, unitPath)
		if _, errOut, err := r.Run(ctx, "launchctl", "bootstrap", domain, unitPath); err != nil {
			m.emit(ctx, "service_install_failed")
			return InstallResult{}, formatRunnerErr("launchctl bootstrap", errOut, err)
		}
		if _, errOut, err := r.Run(ctx, "launchctl", "kickstart", "-k", domain+"/"+ServiceLabel); err != nil {
			m.emit(ctx, "service_install_failed")
			return InstallResult{}, formatRunnerErr("launchctl kickstart", errOut, err)
		}
		state = "active"

	case "windows":
		if _, errOut, err := r.Run(ctx, "schtasks.exe", "/Create", "/TN", WindowsTaskName, "/XML", unitPath, "/F"); err != nil {
			m.emit(ctx, "service_install_failed")
			return InstallResult{}, formatRunnerErr("schtasks /Create", errOut, err)
		}
		if _, errOut, err := r.Run(ctx, "schtasks.exe", "/Run", "/TN", WindowsTaskName); err != nil {
			m.emit(ctx, "service_install_failed")
			return InstallResult{}, formatRunnerErr("schtasks /Run", errOut, err)
		}
		state = "active"
	}

	m.emit(ctx, "service_installed")
	return InstallResult{
		OS:           spec.OS,
		UnitPath:     unitPath,
		ServiceState: state,
		Instance:     CheckRunning(ctx, spec.DataDir, spec.SocketPath),
	}, nil
}

// Uninstall stops, disables, and removes the OS login service unit.
func (m *Manager) Uninstall(ctx context.Context) (StatusResult, error) {
	spec := m.Spec
	if err := spec.Normalize(); err != nil {
		return StatusResult{}, err
	}
	unitPath, err := hostUnitPath(spec)
	if err != nil {
		return StatusResult{}, err
	}

	r := m.runner()
	switch spec.OS {
	case "linux":
		_, _, _ = r.Run(ctx, "systemctl", "--user", "disable", "--now", SystemdUnitName)
		if err := os.Remove(unitPath); err != nil && !errors.Is(err, os.ErrNotExist) {
			return StatusResult{}, fmt.Errorf("remove unit file: %w", err)
		}
		_, _, _ = r.Run(ctx, "systemctl", "--user", "daemon-reload")

	case "darwin":
		domain := fmt.Sprintf("gui/%d", spec.UserUID)
		_, _, _ = r.Run(ctx, "launchctl", "bootout", domain, unitPath)
		if err := os.Remove(unitPath); err != nil && !errors.Is(err, os.ErrNotExist) {
			return StatusResult{}, fmt.Errorf("remove launchd plist: %w", err)
		}

	case "windows":
		_, _, _ = r.Run(ctx, "schtasks.exe", "/End", "/TN", WindowsTaskName)
		_, _, _ = r.Run(ctx, "schtasks.exe", "/Delete", "/TN", WindowsTaskName, "/F")
		if err := os.Remove(unitPath); err != nil && !errors.Is(err, os.ErrNotExist) {
			return StatusResult{}, fmt.Errorf("remove Windows task XML: %w", err)
		}
	}

	m.emit(ctx, "service_uninstalled")
	return StatusResult{
		OS:           spec.OS,
		Installed:    false,
		UnitPath:     unitPath,
		ServiceState: "not-installed",
		Instance:     CheckRunning(ctx, spec.DataDir, spec.SocketPath),
	}, nil
}

// Status inspects both the OS login service registration and any running hugod
// instance (PID lock and IPC socket /healthz).
func (m *Manager) Status(ctx context.Context) (StatusResult, error) {
	spec := m.Spec
	if err := spec.Normalize(); err != nil {
		return StatusResult{}, err
	}
	unitPath, err := hostUnitPath(spec)
	if err != nil {
		return StatusResult{}, err
	}
	_, statErr := os.Stat(unitPath)
	installed := statErr == nil

	state := "not-installed"
	if installed {
		state = "inactive"
	}

	r := m.runner()
	switch spec.OS {
	case "linux":
		out, _, err := r.Run(ctx, "systemctl", "--user", "is-active", "hugod")
		trimmed := strings.TrimSpace(out)
		if err == nil && trimmed != "" {
			state = trimmed
		} else if trimmed != "" && installed {
			state = trimmed
		}

	case "darwin":
		domain := fmt.Sprintf("gui/%d/%s", spec.UserUID, ServiceLabel)
		out, _, err := r.Run(ctx, "launchctl", "print", domain)
		if err == nil {
			if strings.Contains(out, "state = running") {
				state = "active"
			} else {
				state = "loaded"
			}
		}

	case "windows":
		out, _, err := r.Run(ctx, "schtasks.exe", "/Query", "/TN", WindowsTaskName, "/FO", "LIST")
		if err == nil {
			if strings.Contains(strings.ToLower(out), "running") {
				state = "active"
			} else {
				state = "ready"
			}
		}
	}

	m.emit(ctx, "service_status_ok")
	return StatusResult{
		OS:           spec.OS,
		Installed:    installed,
		UnitPath:     unitPath,
		ServiceState: state,
		Instance:     CheckRunning(ctx, spec.DataDir, spec.SocketPath),
	}, nil
}

// NewCommand constructs `hugo service` (`install`, `uninstall`, `status`) for
// registration via cmd/hugo/wire.go.
func NewCommand(deps *core.Deps) *cobra.Command {
	return NewCommandWithRunner(deps, nil)
}

// NewCommandWithRunner constructs `hugo service` with an injectable OS command
// runner for hermetic tests.
func NewCommandWithRunner(deps *core.Deps, runner CommandRunner) *cobra.Command {
	svcCmd := &cobra.Command{
		Use:                "service",
		Short:              "Install, uninstall, or inspect hugod as a user login service",
		SilenceErrors:      true,
		SilenceUsage:       true,
		DisableSuggestions: true,
		Args: func(_ *cobra.Command, args []string) error {
			if len(args) > 0 {
				return &core.UsageError{Msg: "hugo service: unknown subcommand (valid: install, uninstall, status)"}
			}
			return nil
		},
		RunE: func(cmd *cobra.Command, _ []string) error {
			return cmd.Help()
		},
	}
	svcCmd.SetFlagErrorFunc(func(_ *cobra.Command, _ error) error {
		return &core.UsageError{Msg: "hugo service: invalid flag"}
	})
	svcCmd.AddCommand(
		newInstallCommand(deps, runner),
		newUninstallCommand(deps, runner),
		newStatusCommand(deps, runner),
	)
	return svcCmd
}

func managerFromDeps(deps *core.Deps, runner CommandRunner, binaryPath, listenAddr, targetOS string) *Manager {
	opts := &core.Options{}
	if deps != nil && deps.Options != nil {
		opts = deps.Options
	}
	dataDir := strings.TrimSpace(opts.DataDir)
	if dataDir == "" && deps != nil {
		dataDir = deps.EnvGet("HUGO_DATA_DIR")
	}
	sockPath := strings.TrimSpace(opts.Socket)
	if sockPath == "" && deps != nil {
		sockPath = deps.EnvGet("HUGOD_SOCKET")
	}
	if strings.TrimSpace(listenAddr) == "" && deps != nil {
		listenAddr = deps.EnvGet("HUGOD_LISTEN_ADDR")
	}
	home := ""
	xdg := ""
	if deps != nil {
		home = deps.EnvGet("HOME")
		xdg = deps.EnvGet("XDG_CONFIG_HOME")
	}
	return &Manager{
		Spec: Spec{
			OS:            targetOS,
			BinaryPath:    strings.TrimSpace(binaryPath),
			DataDir:       dataDir,
			SocketPath:    sockPath,
			ListenAddr:    strings.TrimSpace(listenAddr),
			HomeDir:       home,
			XDGConfigHome: xdg,
			UserUID:       os.Getuid(),
		},
		Runner: runner,
		Logger: depsLogger(deps),
	}
}

func newInstallCommand(deps *core.Deps, runner CommandRunner) *cobra.Command {
	var (
		binaryPath string
		listenAddr string
		targetOS   string
		dryRun     bool
		force      bool
	)
	cmd := &cobra.Command{
		Use:                "install",
		Short:              "Install and start hugod as a login service",
		SilenceErrors:      true,
		SilenceUsage:       true,
		DisableSuggestions: true,
		Args: func(_ *cobra.Command, args []string) error {
			if len(args) > 0 {
				return &core.UsageError{Msg: "hugo service install: unexpected argument"}
			}
			return nil
		},
		RunE: func(cmd *cobra.Command, _ []string) error {
			mgr := managerFromDeps(deps, runner, binaryPath, listenAddr, targetOS)
			res, err := mgr.Install(cmd.Context(), dryRun, force)
			if err != nil {
				return err
			}
			out := depsStdout(deps)
			if depsJSON(deps) {
				return core.WriteJSON(out, res)
			}
			if dryRun {
				_, err = fmt.Fprintf(out, "# %s\n%s", res.UnitPath, res.UnitContent)
				return err
			}
			_, err = fmt.Fprintf(out, "Installed hugod service (%s) at %s: %s\n", res.OS, res.UnitPath, res.ServiceState)
			return err
		},
	}
	cmd.SetFlagErrorFunc(func(_ *cobra.Command, _ error) error {
		return &core.UsageError{Msg: "hugo service install: invalid flag"}
	})
	cmd.Flags().StringVar(&binaryPath, "binary", "", "Path to hugod binary (default: auto-detected)")
	cmd.Flags().StringVar(&listenAddr, "listen", "", "Loopback TCP address for hugod (default: 127.0.0.1:7717)")
	cmd.Flags().StringVar(&targetOS, "os", "", "Target OS override: darwin, linux, or windows")
	cmd.Flags().BoolVar(&dryRun, "dry-run", false, "Print the rendered unit file without installing")
	cmd.Flags().BoolVar(&force, "force", false, "Install even if an unmanaged hugod instance is already running")
	return cmd
}

func newUninstallCommand(deps *core.Deps, runner CommandRunner) *cobra.Command {
	var targetOS string
	cmd := &cobra.Command{
		Use:                "uninstall",
		Short:              "Stop, disable, and remove the hugod login service",
		SilenceErrors:      true,
		SilenceUsage:       true,
		DisableSuggestions: true,
		Args: func(_ *cobra.Command, args []string) error {
			if len(args) > 0 {
				return &core.UsageError{Msg: "hugo service uninstall: unexpected argument"}
			}
			return nil
		},
		RunE: func(cmd *cobra.Command, _ []string) error {
			mgr := managerFromDeps(deps, runner, "", "", targetOS)
			res, err := mgr.Uninstall(cmd.Context())
			if err != nil {
				return err
			}
			out := depsStdout(deps)
			if depsJSON(deps) {
				return core.WriteJSON(out, res)
			}
			_, err = fmt.Fprintf(out, "Uninstalled hugod service (%s): removed %s\n", res.OS, res.UnitPath)
			return err
		},
	}
	cmd.SetFlagErrorFunc(func(_ *cobra.Command, _ error) error {
		return &core.UsageError{Msg: "hugo service uninstall: invalid flag"}
	})
	cmd.Flags().StringVar(&targetOS, "os", "", "Target OS override: darwin, linux, or windows")
	return cmd
}

func newStatusCommand(deps *core.Deps, runner CommandRunner) *cobra.Command {
	var targetOS string
	cmd := &cobra.Command{
		Use:                "status",
		Short:              "Show hugod login service and running instance status",
		SilenceErrors:      true,
		SilenceUsage:       true,
		DisableSuggestions: true,
		Args: func(_ *cobra.Command, args []string) error {
			if len(args) > 0 {
				return &core.UsageError{Msg: "hugo service status: unexpected argument"}
			}
			return nil
		},
		RunE: func(cmd *cobra.Command, _ []string) error {
			mgr := managerFromDeps(deps, runner, "", "", targetOS)
			res, err := mgr.Status(cmd.Context())
			if err != nil {
				return err
			}
			out := depsStdout(deps)
			if depsJSON(deps) {
				return core.WriteJSON(out, res)
			}
			tw := tabwriter.NewWriter(out, 0, 0, 2, ' ', 0)
			_, _ = fmt.Fprintf(tw, "OS:\t%s\n", res.OS)
			_, _ = fmt.Fprintf(tw, "Installed:\t%t\n", res.Installed)
			_, _ = fmt.Fprintf(tw, "Unit:\t%s\n", res.UnitPath)
			_, _ = fmt.Fprintf(tw, "Service:\t%s\n", res.ServiceState)
			if res.Instance.Running {
				if res.Instance.PID > 0 {
					_, _ = fmt.Fprintf(tw, "Instance:\trunning (pid %d)\n", res.Instance.PID)
				} else {
					_, _ = fmt.Fprintf(tw, "Instance:\trunning\n")
				}
			} else {
				_, _ = fmt.Fprintf(tw, "Instance:\tstopped\n")
			}
			return tw.Flush()
		},
	}
	cmd.SetFlagErrorFunc(func(_ *cobra.Command, _ error) error {
		return &core.UsageError{Msg: "hugo service status: invalid flag"}
	})
	cmd.Flags().StringVar(&targetOS, "os", "", "Target OS override: darwin, linux, or windows")
	return cmd
}

func depsStdout(deps *core.Deps) io.Writer {
	if deps != nil && deps.Stdout != nil {
		return deps.Stdout
	}
	return os.Stdout
}

func depsJSON(deps *core.Deps) bool {
	return deps != nil && deps.Options != nil && deps.Options.JSON
}

func depsLogger(deps *core.Deps) *slog.Logger {
	if deps != nil && deps.Logger != nil {
		return deps.Logger
	}
	return nil
}

func validateLoopbackAddr(addr string) error {
	host, _, err := net.SplitHostPort(strings.TrimSpace(addr))
	if err != nil {
		return fmt.Errorf("invalid listen address: %w", err)
	}
	if strings.EqualFold(host, "localhost") {
		return nil
	}
	ip := net.ParseIP(host)
	if ip == nil || !ip.IsLoopback() {
		return fmt.Errorf("listen address must bind loopback (127.0.0.1, ::1, or localhost)")
	}
	return nil
}

func resolveHugodBinary(targetOS string) string {
	binName := "hugod"
	if targetOS == "windows" {
		binName = "hugod.exe"
	}
	if exe, err := os.Executable(); err == nil && exe != "" {
		sibling := filepath.Join(filepath.Dir(exe), binName)
		if info, sErr := os.Stat(sibling); sErr == nil && !info.IsDir() {
			return sibling
		}
	}
	if p, err := exec.LookPath(binName); err == nil && p != "" {
		return p
	}
	if targetOS == "windows" {
		return `C:\Program Files\HUGO\hugod.exe`
	}
	return "/usr/local/bin/hugod"
}

func joinOSPath(targetOS string, parts ...string) string {
	if targetOS == "windows" {
		cleaned := make([]string, 0, len(parts))
		for _, p := range parts {
			p = strings.TrimSpace(p)
			if p == "" {
				continue
			}
			p = strings.ReplaceAll(p, "/", `\`)
			p = strings.TrimRight(p, `\`)
			cleaned = append(cleaned, p)
		}
		return strings.Join(cleaned, `\`)
	}
	return filepath.Join(parts...)
}

func xmlEscape(s string) string {
	var buf bytes.Buffer
	_ = xml.EscapeText(&buf, []byte(s))
	return buf.String()
}

func systemdQuote(s string) string {
	if !strings.ContainsAny(s, " \t\"'\\") {
		return s
	}
	return strconv.Quote(s)
}

func systemdEnvQuote(key, val string) string {
	pair := key + "=" + val
	if !strings.ContainsAny(pair, " \t\"'\\") {
		return pair
	}
	return strconv.Quote(pair)
}

func windowsQuote(s string) string {
	if !strings.ContainsAny(s, " \t\"") {
		return s
	}
	return `"` + strings.ReplaceAll(s, `"`, `\"`) + `"`
}

func formatRunnerErr(action, errOut string, err error) error {
	detail := telemetry.ScrubString(strings.TrimSpace(errOut), false)
	if detail != "" {
		return fmt.Errorf("%s failed: %s", action, detail)
	}
	if err != nil {
		return fmt.Errorf("%s failed: %w", action, err)
	}
	return fmt.Errorf("%s failed", action)
}

func writeFileAtomic(path string, data []byte, perm os.FileMode) error {
	dir := filepath.Dir(path)
	tmp, err := os.CreateTemp(dir, ".hugo-service-*")
	if err != nil {
		return err
	}
	tmpName := tmp.Name()
	if err := tmp.Chmod(perm); err != nil {
		_ = tmp.Close()
		_ = os.Remove(tmpName)
		return err
	}
	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		_ = os.Remove(tmpName)
		return err
	}
	if err := tmp.Close(); err != nil {
		_ = os.Remove(tmpName)
		return err
	}
	return os.Rename(tmpName, path)
}
