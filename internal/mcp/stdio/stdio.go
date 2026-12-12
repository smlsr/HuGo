// Package stdio implements the HUGO Model Context Protocol (MCP) stdio client
// transport for both local host placement (CommandTransport with resolved secret
// env, Linux bubblewrap isolation, and restart policy) and companion computer
// placement (BoxTransport over ports.Box.Exec in inbox.go) (ticket MCP-STDIO).
package stdio

import (
	"bufio"
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"math"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/codes"
	"go.opentelemetry.io/otel/trace"

	"github.com/hugo-ai/hugo/internal/buildinfo"
	"github.com/hugo-ai/hugo/internal/mcp/registry"
	"github.com/hugo-ai/hugo/internal/telemetry"
	"github.com/hugo-ai/hugo/pkg/ports"
)

const (
	// DefaultProtocolVersion is the MCP JSON-RPC protocol version advertised
	// during the stdio initialize handshake.
	DefaultProtocolVersion = "2025-03-26"

	// DefaultClientName is reported in clientInfo.name during initialize.
	DefaultClientName = "hugo"

	// LogEvent is the canonical structured log event name for MCP-STDIO.
	LogEvent = "mcp.mcp_stdio"

	// MaxLineBytes bounds a single incoming JSON-RPC stdio line (16 MiB).
	MaxLineBytes = 16 << 20

	// MaxStderrLineBytes bounds the retained last stderr diagnostic line.
	MaxStderrLineBytes = 4096

	// DefaultInitTimeout bounds the MCP initialize handshake on connect/restart.
	DefaultInitTimeout = 15 * time.Second

	// DefaultCallTimeout bounds individual MCP RPC operations when no context
	// deadline is already tighter.
	DefaultCallTimeout = registry.DefaultCallTimeout

	// DefaultShutdownTimeout bounds graceful stdin close + SIGTERM before SIGKILL.
	DefaultShutdownTimeout = 2 * time.Second

	// DefaultRestartMaxAttempts caps automatic post-connect restarts within DefaultRestartWindow.
	DefaultRestartMaxAttempts = 3

	// DefaultRestartWindow is the sliding window for restart budget enforcement.
	DefaultRestartWindow = 60 * time.Second

	// DefaultRestartMinUptime is the minimum uptime required for a process exit
	// not to be classified as a fast crash.
	DefaultRestartMinUptime = 2 * time.Second

	// DefaultRestartInitialBackoff is the initial delay before a post-connect restart.
	DefaultRestartInitialBackoff = 250 * time.Millisecond

	// DefaultRestartMaxBackoff caps exponential restart backoff.
	DefaultRestartMaxBackoff = 30 * time.Second

	// DefaultRestartBackoffFactor multiplies backoff between consecutive restarts.
	DefaultRestartBackoffFactor = 2.0

	maxPaginationPages = 100
	bwrapProbeTimeout  = 3 * time.Second
)

var (
	// ErrUnreachable indicates the MCP stdio server process could not be started,
	// exited prematurely, or closed its stdio stream before answering.
	ErrUnreachable = errors.New("mcp: server unreachable")

	// ErrSandboxUnavailable indicates SandboxRequire was configured on a host
	// where bubblewrap isolation is unavailable or non-functional.
	ErrSandboxUnavailable = errors.New("mcp stdio: bubblewrap sandbox unavailable")
)

// UnreachableError wraps ErrUnreachable with scrubbed diagnostic context
// including the child process's last stderr line and optional exit status.
type UnreachableError struct {
	Server     string
	Placement  registry.Placement
	Reason     string
	LastStderr string
	ExitCode   *int
	Attempts   int
	Cause      error
}

// Error formats a secret-safe diagnostic message including LastStderr when present.
func (e *UnreachableError) Error() string {
	if e == nil {
		return ErrUnreachable.Error()
	}
	var b strings.Builder
	b.WriteString(ErrUnreachable.Error())
	if e.Server != "" {
		b.WriteString(" (server=")
		b.WriteString(e.Server)
		if e.Placement != "" {
			b.WriteString(", placement=")
			b.WriteString(string(e.Placement))
		}
		b.WriteByte(')')
	}
	if e.Reason != "" {
		b.WriteString(": ")
		b.WriteString(e.Reason)
	}
	if e.ExitCode != nil {
		b.WriteString(" (exit_code=")
		b.WriteString(strconv.Itoa(*e.ExitCode))
		b.WriteByte(')')
	}
	if e.LastStderr != "" {
		b.WriteString(": stderr: ")
		b.WriteString(e.LastStderr)
	}
	return b.String()
}

// Unwrap returns ErrUnreachable so errors.Is(err, ErrUnreachable) matches.
func (e *UnreachableError) Unwrap() error {
	return ErrUnreachable
}

// Is allows matching both ErrUnreachable and the underlying Cause via errors.Is.
func (e *UnreachableError) Is(target error) bool {
	if target == ErrUnreachable {
		return true
	}
	return e != nil && e.Cause != nil && errors.Is(e.Cause, target)
}

// SandboxMode controls bubblewrap process isolation for host stdio servers.
type SandboxMode string

const (
	// SandboxAuto wraps host stdio commands with bubblewrap on Linux when bwrap
	// is installed and functional, falling back to direct launch otherwise.
	SandboxAuto SandboxMode = "auto"
	// SandboxRequire fails closed with ErrSandboxUnavailable if bubblewrap is
	// unavailable or the host OS is not Linux.
	SandboxRequire SandboxMode = "require"
	// SandboxDisabled launches host stdio commands directly without bubblewrap.
	SandboxDisabled SandboxMode = "disabled"
)

// SandboxConfig configures Linux bubblewrap isolation for host stdio commands
// (private /tmp, no access to ~/.hugo/hugo.db, and masked engine sign-in paths).
type SandboxConfig struct {
	Mode        SandboxMode
	BwrapPath   string
	HomeDir     string
	WorkDir     string
	MaskedPaths []string
	UnshareNet  bool

	// Injectable hooks for deterministic unit testing.
	GOOS     string
	LookPath func(file string) (string, error)
	Stat     func(name string) (os.FileInfo, error)
	Probe    func(ctx context.Context, bwrapPath string) error
}

// defaultSensitiveHomePaths are masked inside bubblewrap on Linux hosts so
// stdio MCP servers cannot read ~/.hugo/hugo.db or other engines' sign-in files.
var defaultSensitiveHomePaths = []string{
	".hugo",
	".hugo/hugo.db",
	".claude",
	".codex",
	".config/gcloud",
	".aws",
	".ssh",
	".gnupg",
	".netrc",
	".kube",
}

var bwrapProbeCache sync.Map // map[string]error

// BuildBubblewrapArgs builds the bubblewrap argv wrapping command+args with a
// private /tmp, read-only root, --die-with-parent, and masked ~/.hugo/hugo.db
// and engine sign-in files when those paths exist on the host.
func BuildBubblewrapArgs(cfg SandboxConfig, command string, args []string) []string {
	statFn := cfg.Stat
	if statFn == nil {
		statFn = os.Stat
	}
	homeDir := strings.TrimSpace(cfg.HomeDir)
	if homeDir == "" {
		if h, err := os.UserHomeDir(); err == nil {
			homeDir = h
		}
	}

	bwrapArgs := []string{
		"--die-with-parent",
		"--new-session",
		"--unshare-pid",
		"--ro-bind", "/", "/",
		"--dev", "/dev",
		"--proc", "/proc",
		"--tmpfs", "/tmp",
	}
	if cfg.UnshareNet {
		bwrapArgs = append(bwrapArgs, "--unshare-net")
	}

	workDir := strings.TrimSpace(cfg.WorkDir)
	if workDir != "" {
		cleanWork := filepath.Clean(workDir)
		hugoDir := ""
		if homeDir != "" {
			hugoDir = filepath.Clean(filepath.Join(homeDir, ".hugo"))
		}
		if hugoDir == "" || (cleanWork != hugoDir && !strings.HasPrefix(cleanWork, hugoDir+string(filepath.Separator))) {
			if info, err := statFn(cleanWork); err == nil && info.IsDir() {
				bwrapArgs = append(bwrapArgs, "--bind", cleanWork, cleanWork, "--chdir", cleanWork)
			}
		}
	}

	candidates := make([]string, 0, len(defaultSensitiveHomePaths)+len(cfg.MaskedPaths))
	if homeDir != "" {
		for _, rel := range defaultSensitiveHomePaths {
			candidates = append(candidates, filepath.Clean(filepath.Join(homeDir, rel)))
		}
	}
	for _, extra := range cfg.MaskedPaths {
		if trimmed := strings.TrimSpace(extra); trimmed != "" {
			candidates = append(candidates, filepath.Clean(trimmed))
		}
	}

	maskedDirs := make([]string, 0, len(candidates))
	seen := make(map[string]struct{}, len(candidates))
	for _, p := range candidates {
		if _, dup := seen[p]; dup {
			continue
		}
		seen[p] = struct{}{}
		if isUnderAnyDir(p, maskedDirs) {
			continue
		}
		info, err := statFn(p)
		if err != nil {
			continue
		}
		if info.IsDir() {
			bwrapArgs = append(bwrapArgs, "--tmpfs", p)
			maskedDirs = append(maskedDirs, p)
		} else {
			bwrapArgs = append(bwrapArgs, "--ro-bind", "/dev/null", p)
		}
	}

	bwrapArgs = append(bwrapArgs, "--", command)
	bwrapArgs = append(bwrapArgs, args...)
	return bwrapArgs
}

func isUnderAnyDir(path string, dirs []string) bool {
	sep := string(filepath.Separator)
	for _, d := range dirs {
		if path == d || strings.HasPrefix(path, d+sep) {
			return true
		}
	}
	return false
}

// ResolveBubblewrap determines whether to wrap command+args in bubblewrap for
// the target host OS and SandboxConfig. Returns (execPath, execArgs, sandboxed, err).
func ResolveBubblewrap(ctx context.Context, cfg SandboxConfig, command string, args []string) (string, []string, bool, error) {
	mode := cfg.Mode
	if mode == "" {
		mode = SandboxAuto
	}
	if mode == SandboxDisabled {
		return command, slices.Clone(args), false, nil
	}

	goos := cfg.GOOS
	if goos == "" {
		goos = runtime.GOOS
	}
	if goos != "linux" {
		if mode == SandboxRequire {
			return "", nil, false, fmt.Errorf("%w: bubblewrap requires linux (host os=%s)", ErrSandboxUnavailable, goos)
		}
		return command, slices.Clone(args), false, nil
	}

	bwrapPath := strings.TrimSpace(cfg.BwrapPath)
	if bwrapPath == "" {
		lookPath := cfg.LookPath
		if lookPath == nil {
			lookPath = exec.LookPath
		}
		found, err := lookPath("bwrap")
		if err != nil || strings.TrimSpace(found) == "" {
			if mode == SandboxRequire {
				return "", nil, false, fmt.Errorf("%w: bwrap binary not found on PATH", ErrSandboxUnavailable)
			}
			return command, slices.Clone(args), false, nil
		}
		bwrapPath = found
	}

	probeFn := cfg.Probe
	if probeFn == nil {
		probeFn = defaultProbeBubblewrap
	}
	if err := probeFn(ctx, bwrapPath); err != nil {
		if mode == SandboxRequire {
			return "", nil, false, fmt.Errorf("%w: bwrap probe failed: %v", ErrSandboxUnavailable, err)
		}
		return command, slices.Clone(args), false, nil
	}

	return bwrapPath, BuildBubblewrapArgs(cfg, command, args), true, nil
}

func defaultProbeBubblewrap(ctx context.Context, bwrapPath string) error {
	if cached, ok := bwrapProbeCache.Load(bwrapPath); ok {
		if err, _ := cached.(error); err != nil {
			return err
		}
		return nil
	}
	probeCtx, cancel := context.WithTimeout(ctx, bwrapProbeTimeout)
	defer cancel()
	cmd := exec.CommandContext(probeCtx, bwrapPath, "--die-with-parent", "--ro-bind", "/", "/", "--tmpfs", "/tmp", "--", "true")
	err := cmd.Run()
	bwrapProbeCache.Store(bwrapPath, err)
	return err
}

// RestartMode configures how a live stdio session reacts when its child process
// exits unexpectedly after a successful initial Connect.
type RestartMode string

const (
	// RestartOnFailure restarts a previously healthy process on unexpected exit
	// using bounded exponential backoff and crash-loop protection.
	RestartOnFailure RestartMode = "on-failure"
	// RestartNever disables automatic restarts after exit.
	RestartNever RestartMode = "never"
	// RestartAlways restarts on any unexpected exit within the restart budget.
	RestartAlways RestartMode = "always"
)

// RestartPolicy bounds post-connect process restarts and prevents retry storms.
// Initial Connect failures never trigger automatic restarts regardless of Mode.
type RestartPolicy struct {
	Mode           RestartMode
	MaxRestarts    int
	Window         time.Duration
	MinUptime      time.Duration
	InitialBackoff time.Duration
	MaxBackoff     time.Duration
	BackoffFactor  float64
}

// DefaultRestartPolicy returns the standard bounded restart policy.
func DefaultRestartPolicy() RestartPolicy {
	return RestartPolicy{
		Mode:           RestartOnFailure,
		MaxRestarts:    DefaultRestartMaxAttempts,
		Window:         DefaultRestartWindow,
		MinUptime:      DefaultRestartMinUptime,
		InitialBackoff: DefaultRestartInitialBackoff,
		MaxBackoff:     DefaultRestartMaxBackoff,
		BackoffFactor:  DefaultRestartBackoffFactor,
	}
}

func (p RestartPolicy) normalized() RestartPolicy {
	out := p
	if out.Mode == "" {
		out.Mode = RestartOnFailure
	}
	if out.Mode == RestartNever {
		out.MaxRestarts = 0
		return out
	}
	if out.MaxRestarts <= 0 {
		out.MaxRestarts = DefaultRestartMaxAttempts
	}
	if out.Window <= 0 {
		out.Window = DefaultRestartWindow
	}
	if out.MinUptime <= 0 {
		out.MinUptime = DefaultRestartMinUptime
	}
	if out.InitialBackoff <= 0 {
		out.InitialBackoff = DefaultRestartInitialBackoff
	}
	if out.MaxBackoff <= 0 {
		out.MaxBackoff = DefaultRestartMaxBackoff
	}
	if out.MaxBackoff < out.InitialBackoff {
		out.MaxBackoff = out.InitialBackoff
	}
	if out.BackoffFactor < 1.0 {
		out.BackoffFactor = DefaultRestartBackoffFactor
	}
	return out
}

func (p RestartPolicy) backoffFor(attempt int) time.Duration {
	if attempt <= 0 {
		return p.InitialBackoff
	}
	mult := math.Pow(p.BackoffFactor, float64(attempt))
	d := time.Duration(float64(p.InitialBackoff) * mult)
	if d <= 0 || d > p.MaxBackoff {
		return p.MaxBackoff
	}
	return d
}

// ServerInfo records the peer identity returned by MCP initialize.
type ServerInfo struct {
	Name    string `json:"name"`
	Version string `json:"version,omitempty"`
}

// CommandTransport launches a local stdio MCP server process on the host with
// resolved secret environment variables, Linux bubblewrap isolation, and a
// bounded post-connect restart policy.
type CommandTransport struct {
	ServerName string
	AccountID  string
	BotID      string
	RunID      string

	Command string
	Args    []string
	Dir     string

	// Env carries already-resolved environment variables (for example from
	// registry.ServerConfig.ResolveSecrets). Values are never logged.
	Env map[string]string

	// SecretEnv optionally maps env var names to ports.SecretRef URIs resolved
	// via Secrets at Connect time. Values are never logged.
	SecretEnv map[string]string
	Secrets   ports.Secrets

	// BaseEnv optionally overrides the inherited safe host environment.
	// When nil, only a curated non-secret allowlist is inherited from os.Environ.
	BaseEnv []string
	// PassThroughEnv lists additional host env var names to inherit when BaseEnv is nil.
	PassThroughEnv []string

	Sandbox         SandboxConfig
	Restart         RestartPolicy
	InitTimeout     time.Duration
	CallTimeout     time.Duration
	ShutdownTimeout time.Duration

	ClientName    string
	ClientVersion string

	Logger *slog.Logger
	Clock  ports.Clock
	Tracer trace.Tracer

	// OnLaunch is an optional hook invoked immediately before each process launch
	// attempt (1-based). Useful in tests to assert zero retry storms.
	OnLaunch func(attempt int)
}

// LogValue implements slog.LogValuer so CommandTransport never logs Env,
// SecretEnv, or raw command arguments.
func (t CommandTransport) LogValue() slog.Value {
	return slog.GroupValue(
		slog.String("server", t.ServerName),
		slog.String("placement", string(registry.RunsOnHost)),
		slog.String("command", filepath.Base(strings.TrimSpace(t.Command))),
		slog.Int("arg_count", len(t.Args)),
		slog.Int("env_count", len(t.Env)+len(t.SecretEnv)),
		slog.String("sandbox_mode", string(effectiveSandboxMode(t.Sandbox.Mode))),
		slog.String("restart_mode", string(t.Restart.normalized().Mode)),
	)
}

func effectiveSandboxMode(m SandboxMode) SandboxMode {
	if m == "" {
		return SandboxAuto
	}
	return m
}

// safeHostEnvAllowlist keeps host subprocesses functional without leaking
// ambient hugod secrets (HUGO_BOX_TOKEN, DATABASE_URL, KMS keys, provider keys).
var safeHostEnvAllowlist = map[string]struct{}{
	"PATH":            {},
	"HOME":            {},
	"USER":            {},
	"LOGNAME":         {},
	"SHELL":           {},
	"LANG":            {},
	"LC_ALL":          {},
	"LC_CTYPE":        {},
	"TERM":            {},
	"TMPDIR":          {},
	"TEMP":            {},
	"TMP":             {},
	"TZ":              {},
	"XDG_RUNTIME_DIR": {},
	"XDG_CONFIG_HOME": {},
	"XDG_CACHE_HOME":  {},
	"XDG_DATA_HOME":   {},
	"NODE_PATH":       {},
	"PYTHONPATH":      {},
	"SYSTEMROOT":      {},
	"COMSPEC":         {},
	"GOCOVERDIR":      {},
}

func buildChildEnv(baseEnv []string, passThrough []string, resolved map[string]string) []string {
	merged := make(map[string]string)
	if baseEnv != nil {
		for _, kv := range baseEnv {
			if k, v, ok := strings.Cut(kv, "="); ok && k != "" {
				merged[k] = v
			}
		}
	} else {
		extra := make(map[string]struct{}, len(passThrough))
		for _, k := range passThrough {
			if trimmed := strings.TrimSpace(k); trimmed != "" {
				extra[trimmed] = struct{}{}
			}
		}
		for _, kv := range os.Environ() {
			k, v, ok := strings.Cut(kv, "=")
			if !ok || k == "" {
				continue
			}
			if _, allowed := safeHostEnvAllowlist[k]; allowed {
				merged[k] = v
				continue
			}
			if _, allowed := extra[k]; allowed {
				merged[k] = v
			}
		}
	}

	for k, v := range resolved {
		if strings.TrimSpace(k) == "" || strings.ContainsAny(k, "=\x00\r\n") {
			continue
		}
		merged[k] = v
	}

	keys := make([]string, 0, len(merged))
	for k := range merged {
		keys = append(keys, k)
	}
	sort.Strings(keys)

	out := make([]string, 0, len(keys))
	for _, k := range keys {
		out = append(out, k+"="+merged[k])
	}
	return out
}

func resolveTransportEnv(ctx context.Context, preResolved map[string]string, secretRefs map[string]string, store ports.Secrets) (map[string]string, error) {
	resolved := make(map[string]string, len(preResolved)+len(secretRefs))
	for k, v := range preResolved {
		if strings.TrimSpace(k) == "" || strings.ContainsAny(k, "= \t\r\n\x00") {
			return nil, fmt.Errorf("%w: invalid env key %q", ports.ErrInvalidInput, k)
		}
		resolved[k] = v
	}
	if len(secretRefs) == 0 {
		return resolved, nil
	}
	if store == nil {
		return nil, fmt.Errorf("%w: secrets store is required to resolve %d secret env ref(s)", ports.ErrInvalidInput, len(secretRefs))
	}
	keys := make([]string, 0, len(secretRefs))
	for k := range secretRefs {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		if strings.TrimSpace(k) == "" || strings.ContainsAny(k, "= \t\r\n\x00") {
			return nil, fmt.Errorf("%w: invalid env key %q", ports.ErrInvalidInput, k)
		}
		ref := secretRefs[k]
		if _, err := ports.ParseSecretRef(ref); err != nil {
			return nil, fmt.Errorf("%w: env %q requires valid secret ref", ports.ErrInvalidInput, k)
		}
		val, err := store.Get(ctx, ref)
		if err != nil {
			return nil, fmt.Errorf("mcp stdio: resolve secret env %q: %w", k, sanitizeSecretLookupErr(err))
		}
		resolved[k] = val
	}
	return resolved, nil
}

func sanitizeSecretLookupErr(err error) error {
	switch {
	case err == nil:
		return nil
	case errors.Is(err, ports.ErrNotFound):
		return ports.ErrNotFound
	case errors.Is(err, ports.ErrInvalidSecretRef):
		return ports.ErrInvalidSecretRef
	case errors.Is(err, context.Canceled):
		return context.Canceled
	case errors.Is(err, context.DeadlineExceeded):
		return context.DeadlineExceeded
	default:
		return errors.New("secret lookup failed")
	}
}

// Connect starts the stdio MCP server process once, performs the MCP initialize
// handshake, and returns a live *Session implementing ports.MCPSession.
//
// If the command fails to start or exits immediately before initialize
// completes, Connect returns *UnreachableError (wrapping ErrUnreachable) with
// the scrubbed last stderr line and performs zero automatic retries.
func (t CommandTransport) Connect(ctx context.Context) (*Session, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	cmdName := strings.TrimSpace(t.Command)
	if cmdName == "" {
		return nil, fmt.Errorf("%w: stdio command is required", ports.ErrInvalidInput)
	}

	resolvedEnv, err := resolveTransportEnv(ctx, t.Env, t.SecretEnv, t.Secrets)
	if err != nil {
		return nil, err
	}

	scrubber := newSecretScrubber(resolvedEnv)
	logger := t.Logger
	if logger == nil {
		logger = telemetry.NewLogger("hugod", telemetry.WithLogOutput(io.Discard), telemetry.WithDisableOTelLogBridge())
	}
	clk := t.Clock
	if clk == nil {
		clk = ports.RealClock{}
	}
	tracer := t.Tracer
	if tracer == nil {
		tracer = otel.Tracer("github.com/hugo-ai/hugo/internal/mcp/stdio")
	}

	initTimeout := t.InitTimeout
	if initTimeout <= 0 {
		initTimeout = DefaultInitTimeout
	}
	callTimeout := t.CallTimeout
	if callTimeout <= 0 {
		callTimeout = DefaultCallTimeout
	}
	shutdownTimeout := t.ShutdownTimeout
	if shutdownTimeout <= 0 {
		shutdownTimeout = DefaultShutdownTimeout
	}
	clientName := strings.TrimSpace(t.ClientName)
	if clientName == "" {
		clientName = DefaultClientName
	}
	clientVersion := strings.TrimSpace(t.ClientVersion)
	if clientVersion == "" {
		clientVersion = buildinfo.FullVersion()
	}

	sandboxCfg := t.Sandbox
	if sandboxCfg.WorkDir == "" && strings.TrimSpace(t.Dir) != "" {
		sandboxCfg.WorkDir = strings.TrimSpace(t.Dir)
	}

	ctx, span := tracer.Start(ctx, "mcp.stdio.connect",
		trace.WithAttributes(
			attribute.String("mcp.transport", string(registry.TransportStdio)),
			attribute.String("mcp.placement", string(registry.RunsOnHost)),
		),
	)
	defer span.End()

	execPath, execArgs, sandboxed, err := ResolveBubblewrap(ctx, sandboxCfg, cmdName, t.Args)
	if err != nil {
		span.RecordError(err)
		span.SetStatus(codes.Error, "sandbox_unavailable")
		emitStdioLog(ctx, logger, t.AccountID, t.BotID, t.RunID, "sandbox_unavailable", t.ServerName, registry.RunsOnHost, false, 0, nil)
		return nil, err
	}

	childEnv := buildChildEnv(t.BaseEnv, t.PassThroughEnv, resolvedEnv)
	sess := &Session{
		serverName:      t.ServerName,
		accountID:       t.AccountID,
		botID:           t.BotID,
		runID:           t.RunID,
		placement:       registry.RunsOnHost,
		execPath:        execPath,
		execArgs:        execArgs,
		dir:             strings.TrimSpace(t.Dir),
		childEnv:        childEnv,
		sandboxed:       sandboxed,
		restartPolicy:   t.Restart.normalized(),
		initTimeout:     initTimeout,
		callTimeout:     callTimeout,
		shutdownTimeout: shutdownTimeout,
		clientName:      clientName,
		clientVersion:   clientVersion,
		scrubber:        scrubber,
		logger:          logger,
		clock:           clk,
		tracer:          tracer,
		onLaunch:        t.OnLaunch,
		closeCh:         make(chan struct{}),
	}

	proc, protoVer, srvInfo, err := sess.launchAndHandshake(ctx, 1)
	if err != nil {
		span.RecordError(err)
		span.SetStatus(codes.Error, "unreachable")
		var exitCode *int
		var uErr *UnreachableError
		if errors.As(err, &uErr) {
			exitCode = uErr.ExitCode
		}
		emitStdioLog(ctx, logger, t.AccountID, t.BotID, t.RunID, "unreachable", t.ServerName, registry.RunsOnHost, sandboxed, 1, exitCode)
		return nil, err
	}

	sess.mu.Lock()
	sess.proc = proc
	sess.protocolVersion = protoVer
	sess.serverInfo = srvInfo
	sess.mu.Unlock()

	sess.bgWG.Add(1)
	go sess.watchProcess(proc)

	emitStdioLog(ctx, logger, t.AccountID, t.BotID, t.RunID, "connected", t.ServerName, registry.RunsOnHost, sandboxed, 1, nil)
	return sess, nil
}

// Session is a live stdio ports.MCPSession connected to a host child process.
// All methods are safe for concurrent use.
type Session struct {
	serverName      string
	accountID       string
	botID           string
	runID           string
	placement       registry.Placement
	execPath        string
	execArgs        []string
	dir             string
	childEnv        []string
	sandboxed       bool
	restartPolicy   RestartPolicy
	initTimeout     time.Duration
	callTimeout     time.Duration
	shutdownTimeout time.Duration
	clientName      string
	clientVersion   string
	scrubber        *secretScrubber
	logger          *slog.Logger
	clock           ports.Clock
	tracer          trace.Tracer
	onLaunch        func(attempt int)

	nextID         atomic.Int64
	launchAttempts atomic.Int64
	closeCh        chan struct{}
	closeOnce      sync.Once

	mu                   sync.Mutex
	closed               bool
	proc                 *procHandle
	protocolVersion      string
	serverInfo           ServerInfo
	lastErr              error
	lastStderr           string
	restartCount         int
	consecutiveFastCrash int
	restartTimestamps    []time.Time
	restarting           bool
	restartWaitCh        chan struct{}
	bgWG                 sync.WaitGroup
}

var _ ports.MCPSession = (*Session)(nil)

// LogValue implements slog.LogValuer without exposing secrets.
func (s *Session) LogValue() slog.Value {
	if s == nil {
		return slog.StringValue("<nil>")
	}
	s.mu.Lock()
	restarts := s.restartCount
	proto := s.protocolVersion
	closed := s.closed
	s.mu.Unlock()
	return slog.GroupValue(
		slog.String("server", s.serverName),
		slog.String("placement", string(s.placement)),
		slog.Bool("sandboxed", s.sandboxed),
		slog.String("protocol_version", proto),
		slog.Int("restart_count", restarts),
		slog.Int64("launch_attempts", s.launchAttempts.Load()),
		slog.Bool("closed", closed),
	)
}

// ProtocolVersion returns the negotiated MCP protocol version.
func (s *Session) ProtocolVersion() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.protocolVersion
}

// ServerInfo returns the peer serverInfo reported during initialize.
func (s *Session) ServerInfo() ServerInfo {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.serverInfo
}

// Sandboxed reports whether the child process was wrapped with bubblewrap.
func (s *Session) Sandboxed() bool {
	return s.sandboxed
}

// RestartCount returns the number of completed post-connect restarts.
func (s *Session) RestartCount() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.restartCount
}

// LaunchAttempts returns the total number of process launches performed.
func (s *Session) LaunchAttempts() int64 {
	return s.launchAttempts.Load()
}

// LastStderr returns the most recent scrubbed non-empty stderr line.
func (s *Session) LastStderr() string {
	s.mu.Lock()
	proc := s.proc
	last := s.lastStderr
	s.mu.Unlock()
	if proc != nil {
		if line := proc.stderr.LastLine(); line != "" {
			return line
		}
	}
	return last
}

// Ping sends an MCP JSON-RPC "ping" request to verify server liveness.
func (s *Session) Ping(ctx context.Context) error {
	_, err := s.rpc(ctx, "ping", map[string]any{})
	return err
}

// Tools returns all tools advertised by the MCP server (following pagination).
func (s *Session) Tools(ctx context.Context) ([]ports.MCPTool, error) {
	var all []ports.MCPTool
	cursor := ""
	seenCursors := make(map[string]struct{})
	for page := 0; page < maxPaginationPages; page++ {
		params := map[string]any{}
		if cursor != "" {
			params["cursor"] = cursor
		}
		raw, err := s.rpc(ctx, "tools/list", params)
		if err != nil {
			return nil, err
		}
		var resp struct {
			Tools      []ports.MCPTool `json:"tools"`
			NextCursor string          `json:"nextCursor"`
		}
		if err := json.Unmarshal(raw, &resp); err != nil {
			return nil, fmt.Errorf("mcp stdio: decode tools/list response: %w", err)
		}
		all = append(all, resp.Tools...)
		next := strings.TrimSpace(resp.NextCursor)
		if next == "" {
			break
		}
		if _, dup := seenCursors[next]; dup {
			break
		}
		seenCursors[next] = struct{}{}
		cursor = next
	}
	return all, nil
}

// Call invokes a tool on the MCP server. Unknown tool errors wrap ports.ErrUnknownTool.
func (s *Session) Call(ctx context.Context, name string, args map[string]any) (*ports.MCPToolResult, error) {
	if strings.TrimSpace(name) == "" {
		return nil, fmt.Errorf("%w: tool name is required", ports.ErrInvalidInput)
	}
	if args == nil {
		args = map[string]any{}
	}
	raw, err := s.rpc(ctx, "tools/call", map[string]any{
		"name":      name,
		"arguments": args,
	})
	if err != nil {
		return nil, mapToolCallError(err, name)
	}
	var res ports.MCPToolResult
	if err := json.Unmarshal(raw, &res); err != nil {
		return nil, fmt.Errorf("mcp stdio: decode tools/call response: %w", err)
	}
	return &res, nil
}

// Resources returns all resources exposed by the MCP server.
func (s *Session) Resources(ctx context.Context) ([]ports.MCPResource, error) {
	var all []ports.MCPResource
	cursor := ""
	seenCursors := make(map[string]struct{})
	for page := 0; page < maxPaginationPages; page++ {
		params := map[string]any{}
		if cursor != "" {
			params["cursor"] = cursor
		}
		raw, err := s.rpc(ctx, "resources/list", params)
		if err != nil {
			return nil, err
		}
		var resp struct {
			Resources  []ports.MCPResource `json:"resources"`
			NextCursor string              `json:"nextCursor"`
		}
		if err := json.Unmarshal(raw, &resp); err != nil {
			return nil, fmt.Errorf("mcp stdio: decode resources/list response: %w", err)
		}
		all = append(all, resp.Resources...)
		next := strings.TrimSpace(resp.NextCursor)
		if next == "" {
			break
		}
		if _, dup := seenCursors[next]; dup {
			break
		}
		seenCursors[next] = struct{}{}
		cursor = next
	}
	return all, nil
}

// ReadResource reads the resource identified by uri. Unknown URIs wrap ports.ErrUnknownResource.
func (s *Session) ReadResource(ctx context.Context, uri string) ([]ports.MCPResourceContents, error) {
	if strings.TrimSpace(uri) == "" {
		return nil, fmt.Errorf("%w: resource uri is required", ports.ErrInvalidInput)
	}
	raw, err := s.rpc(ctx, "resources/read", map[string]any{"uri": uri})
	if err != nil {
		return nil, mapReadResourceError(err, uri)
	}
	var resp struct {
		Contents []ports.MCPResourceContents `json:"contents"`
	}
	if err := json.Unmarshal(raw, &resp); err != nil {
		return nil, fmt.Errorf("mcp stdio: decode resources/read response: %w", err)
	}
	return resp.Contents, nil
}

// Prompts returns all prompt templates advertised by the MCP server.
func (s *Session) Prompts(ctx context.Context) ([]ports.MCPPrompt, error) {
	var all []ports.MCPPrompt
	cursor := ""
	seenCursors := make(map[string]struct{})
	for page := 0; page < maxPaginationPages; page++ {
		params := map[string]any{}
		if cursor != "" {
			params["cursor"] = cursor
		}
		raw, err := s.rpc(ctx, "prompts/list", params)
		if err != nil {
			return nil, err
		}
		var resp struct {
			Prompts    []ports.MCPPrompt `json:"prompts"`
			NextCursor string            `json:"nextCursor"`
		}
		if err := json.Unmarshal(raw, &resp); err != nil {
			return nil, fmt.Errorf("mcp stdio: decode prompts/list response: %w", err)
		}
		all = append(all, resp.Prompts...)
		next := strings.TrimSpace(resp.NextCursor)
		if next == "" {
			break
		}
		if _, dup := seenCursors[next]; dup {
			break
		}
		seenCursors[next] = struct{}{}
		cursor = next
	}
	return all, nil
}

// Close gracefully shuts down the child process (stdin EOF -> SIGTERM -> SIGKILL)
// and stops any pending restart loop. Close is idempotent.
func (s *Session) Close() error {
	if s == nil {
		return nil
	}
	var proc *procHandle
	s.closeOnce.Do(func() {
		s.mu.Lock()
		s.closed = true
		proc = s.proc
		s.proc = nil
		if s.restartWaitCh != nil {
			close(s.restartWaitCh)
			s.restartWaitCh = nil
		}
		s.mu.Unlock()

		close(s.closeCh)
		if proc != nil {
			proc.stop(s.shutdownTimeout)
		}
		s.bgWG.Wait()
		emitStdioLog(context.Background(), s.logger, s.accountID, s.botID, s.runID, "closed", s.serverName, s.placement, s.sandboxed, int(s.launchAttempts.Load()), nil)
	})
	return nil
}

func (s *Session) activeProc(ctx context.Context) (*procHandle, error) {
	for {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		s.mu.Lock()
		if s.closed {
			s.mu.Unlock()
			return nil, ports.ErrMCPSessionClosed
		}
		if s.proc != nil {
			p := s.proc
			s.mu.Unlock()
			return p, nil
		}
		if s.restarting && s.restartWaitCh != nil {
			waitCh := s.restartWaitCh
			s.mu.Unlock()
			select {
			case <-ctx.Done():
				return nil, ctx.Err()
			case <-s.closeCh:
				return nil, ports.ErrMCPSessionClosed
			case <-waitCh:
				continue
			}
		}
		lastErr := s.lastErr
		lastStderr := s.lastStderr
		attempts := int(s.launchAttempts.Load())
		s.mu.Unlock()
		if lastErr != nil {
			return nil, lastErr
		}
		return nil, &UnreachableError{
			Server:     s.serverName,
			Placement:  s.placement,
			Reason:     "session not connected",
			LastStderr: lastStderr,
			Attempts:   attempts,
		}
	}
}

func (s *Session) rpc(ctx context.Context, method string, params any) (json.RawMessage, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}

	callCtx := ctx
	var cancel context.CancelFunc
	if _, hasDeadline := ctx.Deadline(); !hasDeadline && s.callTimeout > 0 {
		callCtx, cancel = context.WithTimeout(ctx, s.callTimeout)
		defer cancel()
	}

	proc, err := s.activeProc(callCtx)
	if err != nil {
		return nil, err
	}

	id := s.nextID.Add(1)
	return proc.roundTrip(callCtx, id, method, params, int(s.launchAttempts.Load()))
}

func (s *Session) launchAndHandshake(ctx context.Context, attempt int) (*procHandle, string, ServerInfo, error) {
	s.launchAttempts.Store(int64(attempt))
	if s.onLaunch != nil {
		s.onLaunch(attempt)
	}

	proc, err := startProcess(s.execPath, s.execArgs, s.dir, s.childEnv, s.serverName, s.placement, s.scrubber, s.clock)
	if err != nil {
		return nil, "", ServerInfo{}, &UnreachableError{
			Server:    s.serverName,
			Placement: s.placement,
			Reason:    s.scrubber.Scrub(err.Error()),
			Attempts:  attempt,
			Cause:     err,
		}
	}

	initCtx := ctx
	var cancel context.CancelFunc
	if s.initTimeout > 0 {
		initCtx, cancel = context.WithTimeout(ctx, s.initTimeout)
		defer cancel()
	}

	initID := s.nextID.Add(1)
	raw, err := proc.roundTrip(initCtx, initID, "initialize", map[string]any{
		"protocolVersion": DefaultProtocolVersion,
		"capabilities":    map[string]any{},
		"clientInfo": map[string]any{
			"name":    s.clientName,
			"version": s.clientVersion,
		},
	}, attempt)
	if err != nil {
		proc.stop(s.shutdownTimeout)
		var uErr *UnreachableError
		if errors.As(err, &uErr) {
			uErr.Attempts = attempt
			if uErr.LastStderr == "" {
				uErr.LastStderr = proc.stderr.LastLine()
			}
			return nil, "", ServerInfo{}, uErr
		}
		if ctx.Err() != nil {
			return nil, "", ServerInfo{}, ctx.Err()
		}
		return nil, "", ServerInfo{}, &UnreachableError{
			Server:     s.serverName,
			Placement:  s.placement,
			Reason:     s.scrubber.Scrub(fmt.Sprintf("initialize handshake failed: %v", err)),
			LastStderr: proc.stderr.LastLine(),
			ExitCode:   proc.getExitCode(),
			Attempts:   attempt,
			Cause:      err,
		}
	}

	var initResp struct {
		ProtocolVersion string     `json:"protocolVersion"`
		ServerInfo      ServerInfo `json:"serverInfo"`
	}
	if err := json.Unmarshal(raw, &initResp); err != nil {
		proc.stop(s.shutdownTimeout)
		return nil, "", ServerInfo{}, &UnreachableError{
			Server:     s.serverName,
			Placement:  s.placement,
			Reason:     "invalid initialize response",
			LastStderr: proc.stderr.LastLine(),
			ExitCode:   proc.getExitCode(),
			Attempts:   attempt,
			Cause:      err,
		}
	}
	protoVer := strings.TrimSpace(initResp.ProtocolVersion)
	if protoVer == "" {
		protoVer = DefaultProtocolVersion
	}

	if err := proc.sendNotification("notifications/initialized", nil); err != nil {
		proc.stop(s.shutdownTimeout)
		return nil, "", ServerInfo{}, &UnreachableError{
			Server:     s.serverName,
			Placement:  s.placement,
			Reason:     "failed to send notifications/initialized",
			LastStderr: proc.stderr.LastLine(),
			ExitCode:   proc.getExitCode(),
			Attempts:   attempt,
			Cause:      err,
		}
	}

	return proc, protoVer, initResp.ServerInfo, nil
}

func (s *Session) watchProcess(proc *procHandle) {
	defer s.bgWG.Done()

	select {
	case <-s.closeCh:
		return
	case <-proc.done:
	}

	if proc.closedByClient.Load() {
		return
	}

	now := s.clock.Now()
	uptime := now.Sub(proc.startedAt)
	exitErr := proc.unreachableError("process exited unexpectedly", int(s.launchAttempts.Load()))

	s.mu.Lock()
	if s.closed || s.proc != proc {
		s.mu.Unlock()
		return
	}
	s.proc = nil
	s.lastErr = exitErr
	if line := proc.stderr.LastLine(); line != "" {
		s.lastStderr = line
	}

	policy := s.restartPolicy
	if policy.Mode == RestartNever {
		s.mu.Unlock()
		emitStdioLog(context.Background(), s.logger, s.accountID, s.botID, s.runID, "exited_no_restart", s.serverName, s.placement, s.sandboxed, int(s.launchAttempts.Load()), proc.getExitCode())
		return
	}

	if uptime < policy.MinUptime {
		s.consecutiveFastCrash++
	} else {
		s.consecutiveFastCrash = 0
	}

	// Prevent retry storms: if a restarted process crashes again within MinUptime,
	// trip the circuit breaker immediately.
	if s.consecutiveFastCrash > 1 {
		s.mu.Unlock()
		emitStdioLog(context.Background(), s.logger, s.accountID, s.botID, s.runID, "restart_suppressed_crash_loop", s.serverName, s.placement, s.sandboxed, int(s.launchAttempts.Load()), proc.getExitCode())
		return
	}

	cutoff := now.Add(-policy.Window)
	kept := s.restartTimestamps[:0]
	for _, ts := range s.restartTimestamps {
		if !ts.Before(cutoff) {
			kept = append(kept, ts)
		}
	}
	s.restartTimestamps = kept

	if len(s.restartTimestamps) >= policy.MaxRestarts {
		s.mu.Unlock()
		emitStdioLog(context.Background(), s.logger, s.accountID, s.botID, s.runID, "restart_budget_exhausted", s.serverName, s.placement, s.sandboxed, int(s.launchAttempts.Load()), proc.getExitCode())
		return
	}

	if s.restarting {
		s.mu.Unlock()
		return
	}
	s.restarting = true
	waitCh := make(chan struct{})
	s.restartWaitCh = waitCh
	backoffAttempt := len(s.restartTimestamps)
	nextAttempt := int(s.launchAttempts.Load()) + 1
	s.mu.Unlock()

	backoff := policy.backoffFor(backoffAttempt)
	emitStdioLog(context.Background(), s.logger, s.accountID, s.botID, s.runID, "restarting", s.serverName, s.placement, s.sandboxed, nextAttempt, proc.getExitCode())

	select {
	case <-s.closeCh:
		s.finishRestart(waitCh, nil, "", ServerInfo{}, ports.ErrMCPSessionClosed)
		return
	case <-s.clock.After(backoff):
	}

	restartCtx, cancel := context.WithCancel(context.Background())
	stopCancel := make(chan struct{})
	go func() {
		select {
		case <-s.closeCh:
			cancel()
		case <-stopCancel:
		}
	}()

	newProc, protoVer, srvInfo, err := s.launchAndHandshake(restartCtx, nextAttempt)
	close(stopCancel)
	cancel()

	if err != nil {
		// Immediate failure during restart handshake trips the breaker — no retry storm.
		s.finishRestart(waitCh, nil, "", ServerInfo{}, err)
		var exitCode *int
		var uErr *UnreachableError
		if errors.As(err, &uErr) {
			exitCode = uErr.ExitCode
		}
		emitStdioLog(context.Background(), s.logger, s.accountID, s.botID, s.runID, "restart_failed", s.serverName, s.placement, s.sandboxed, nextAttempt, exitCode)
		return
	}

	if !s.finishRestart(waitCh, newProc, protoVer, srvInfo, nil) {
		newProc.stop(s.shutdownTimeout)
		return
	}

	emitStdioLog(context.Background(), s.logger, s.accountID, s.botID, s.runID, "restarted", s.serverName, s.placement, s.sandboxed, nextAttempt, nil)
	s.bgWG.Add(1)
	go s.watchProcess(newProc)
}

func (s *Session) finishRestart(waitCh chan struct{}, newProc *procHandle, protoVer string, srvInfo ServerInfo, err error) bool {
	s.mu.Lock()
	defer s.mu.Unlock()

	s.restarting = false
	if s.restartWaitCh == waitCh {
		close(waitCh)
		s.restartWaitCh = nil
	}
	if s.closed {
		return false
	}
	if err != nil {
		s.lastErr = err
		var uErr *UnreachableError
		if errors.As(err, &uErr) && uErr.LastStderr != "" {
			s.lastStderr = uErr.LastStderr
		}
		return false
	}

	s.proc = newProc
	s.protocolVersion = protoVer
	s.serverInfo = srvInfo
	s.lastErr = nil
	s.restartCount++
	s.restartTimestamps = append(s.restartTimestamps, s.clock.Now())
	return true
}

// --- Process handle & JSON-RPC 2.0 stdio framing ---

type jsonRPCRequest struct {
	JSONRPC string `json:"jsonrpc"`
	ID      int64  `json:"id,omitempty"`
	Method  string `json:"method"`
	Params  any    `json:"params,omitempty"`
}

type jsonRPCNotification struct {
	JSONRPC string `json:"jsonrpc"`
	Method  string `json:"method"`
	Params  any    `json:"params,omitempty"`
}

type jsonRPCError struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
}

type jsonRPCMessage struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id,omitempty"`
	Method  string          `json:"method,omitempty"`
	Params  json.RawMessage `json:"params,omitempty"`
	Result  json.RawMessage `json:"result,omitempty"`
	Error   *jsonRPCError   `json:"error,omitempty"`
}

type rpcError struct {
	Code    int
	Message string
}

func (e *rpcError) Error() string {
	return fmt.Sprintf("mcp rpc error %d: %s", e.Code, e.Message)
}

type rpcResult struct {
	raw json.RawMessage
	err error
}

type procHandle struct {
	cmd        *exec.Cmd
	stdin      io.WriteCloser
	stdout     io.ReadCloser
	stderr     *stderrTracker
	serverName string
	placement  registry.Placement
	scrubber   *secretScrubber
	startedAt  time.Time

	writeMu   sync.Mutex
	stdinDone bool

	pendingMu sync.Mutex
	pending   map[int64]chan rpcResult

	closedByClient atomic.Bool
	done           chan struct{}
	waitErr        error
	exitCode       *int
	readErr        error
}

func startProcess(
	execPath string,
	execArgs []string,
	dir string,
	env []string,
	serverName string,
	placement registry.Placement,
	scrubber *secretScrubber,
	clk ports.Clock,
) (*procHandle, error) {
	cmd := exec.Command(execPath, execArgs...)
	if dir != "" {
		cmd.Dir = dir
	}
	cmd.Env = env
	configureProcessGroup(cmd)

	stderr := newStderrTracker(scrubber)
	cmd.Stderr = stderr

	stdin, err := cmd.StdinPipe()
	if err != nil {
		return nil, fmt.Errorf("create stdin pipe: %w", err)
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		_ = stdin.Close()
		return nil, fmt.Errorf("create stdout pipe: %w", err)
	}

	if err := cmd.Start(); err != nil {
		_ = stdin.Close()
		_ = stdout.Close()
		return nil, fmt.Errorf("start command: %w", err)
	}

	p := &procHandle{
		cmd:        cmd,
		stdin:      stdin,
		stdout:     stdout,
		stderr:     stderr,
		serverName: serverName,
		placement:  placement,
		scrubber:   scrubber,
		startedAt:  clk.Now(),
		pending:    make(map[int64]chan rpcResult),
		done:       make(chan struct{}),
	}
	go p.readLoop()
	return p, nil
}

func (p *procHandle) readLoop() {
	reader := bufio.NewReaderSize(p.stdout, 64*1024)
	for {
		line, tooLong, err := readBoundedLine(reader, MaxLineBytes)
		if tooLong {
			p.readErr = fmt.Errorf("mcp stdio: response frame exceeds %d bytes", MaxLineBytes)
			break
		}
		trimmed := bytes.TrimSpace(line)
		if len(trimmed) > 0 {
			p.handleIncomingLine(trimmed)
		}
		if err != nil {
			if !errors.Is(err, io.EOF) {
				p.readErr = err
			}
			break
		}
	}

	p.closeStdin()
	p.waitErr = p.cmd.Wait()
	if p.waitErr == nil {
		zero := 0
		p.exitCode = &zero
	} else {
		var exitErr *exec.ExitError
		if errors.As(p.waitErr, &exitErr) {
			code := exitErr.ExitCode()
			p.exitCode = &code
		}
	}

	// Signal completion before failing pending callers so getExitCode() and
	// stderr.LastLine() are guaranteed fully drained and visible.
	close(p.done)

	failErr := p.unreachableError("process exited", 0)
	p.pendingMu.Lock()
	for id, ch := range p.pending {
		delete(p.pending, id)
		ch <- rpcResult{err: failErr}
	}
	p.pendingMu.Unlock()
}

func (p *procHandle) handleIncomingLine(raw []byte) {
	if raw[0] == '[' {
		var batch []jsonRPCMessage
		if err := json.Unmarshal(raw, &batch); err != nil {
			return
		}
		for _, msg := range batch {
			p.handleIncomingMessage(msg)
		}
		return
	}
	var msg jsonRPCMessage
	if err := json.Unmarshal(raw, &msg); err != nil {
		return
	}
	p.handleIncomingMessage(msg)
}

func (p *procHandle) handleIncomingMessage(msg jsonRPCMessage) {
	// Server-initiated request (has method and non-empty id).
	if msg.Method != "" && !isEmptyJSONID(msg.ID) {
		p.handleServerRequest(msg)
		return
	}
	// Server-initiated notification (has method, no id).
	if msg.Method != "" {
		return
	}
	id, ok := parseNumericID(msg.ID)
	if !ok {
		return
	}
	p.pendingMu.Lock()
	ch, exists := p.pending[id]
	if exists {
		delete(p.pending, id)
	}
	p.pendingMu.Unlock()
	if !exists {
		return
	}
	if msg.Error != nil {
		ch <- rpcResult{err: &rpcError{
			Code:    msg.Error.Code,
			Message: p.scrubber.Scrub(msg.Error.Message),
		}}
		return
	}
	res := msg.Result
	if len(bytes.TrimSpace(res)) == 0 {
		res = json.RawMessage("{}")
	}
	ch <- rpcResult{raw: res}
}

func (p *procHandle) handleServerRequest(msg jsonRPCMessage) {
	var payload any
	if msg.Method == "ping" {
		payload = map[string]any{
			"jsonrpc": "2.0",
			"id":      msg.ID,
			"result":  map[string]any{},
		}
	} else {
		payload = map[string]any{
			"jsonrpc": "2.0",
			"id":      msg.ID,
			"error": map[string]any{
				"code":    -32601,
				"message": "method not supported by client",
			},
		}
	}
	_ = p.writeFrame(payload)
}

func (p *procHandle) roundTrip(ctx context.Context, id int64, method string, params any, attempts int) (json.RawMessage, error) {
	ch := make(chan rpcResult, 1)

	p.pendingMu.Lock()
	select {
	case <-p.done:
		p.pendingMu.Unlock()
		return nil, p.unreachableError("process exited", attempts)
	default:
		p.pending[id] = ch
	}
	p.pendingMu.Unlock()

	req := jsonRPCRequest{
		JSONRPC: "2.0",
		ID:      id,
		Method:  method,
		Params:  params,
	}
	if err := p.writeFrame(req); err != nil {
		p.pendingMu.Lock()
		delete(p.pending, id)
		p.pendingMu.Unlock()
		// Wait briefly for readLoop to finish draining stderr/exit code if process exited.
		select {
		case <-p.done:
			return nil, p.unreachableError("process exited", attempts)
		case <-time.After(250 * time.Millisecond):
			return nil, &UnreachableError{
				Server:     p.serverName,
				Placement:  p.placement,
				Reason:     p.scrubber.Scrub(fmt.Sprintf("write stdin: %v", err)),
				LastStderr: p.stderr.LastLine(),
				Attempts:   attempts,
				Cause:      err,
			}
		}
	}

	select {
	case res := <-ch:
		if res.err != nil {
			var uErr *UnreachableError
			if errors.As(res.err, &uErr) && uErr.Attempts == 0 && attempts > 0 {
				cp := *uErr
				cp.Attempts = attempts
				return nil, &cp
			}
			return nil, res.err
		}
		return res.raw, nil
	case <-ctx.Done():
		p.pendingMu.Lock()
		delete(p.pending, id)
		p.pendingMu.Unlock()
		_ = p.sendNotification("notifications/cancelled", map[string]any{
			"requestId": id,
			"reason":    "client context canceled",
		})
		return nil, ctx.Err()
	}
}

func (p *procHandle) sendNotification(method string, params any) error {
	return p.writeFrame(jsonRPCNotification{
		JSONRPC: "2.0",
		Method:  method,
		Params:  params,
	})
}

func (p *procHandle) writeFrame(v any) error {
	raw, err := json.Marshal(v)
	if err != nil {
		return err
	}
	raw = append(raw, '\n')
	p.writeMu.Lock()
	defer p.writeMu.Unlock()
	if p.stdinDone {
		return io.ErrClosedPipe
	}
	_, err = p.stdin.Write(raw)
	return err
}

func (p *procHandle) closeStdin() {
	p.writeMu.Lock()
	defer p.writeMu.Unlock()
	if p.stdinDone {
		return
	}
	p.stdinDone = true
	_ = p.stdin.Close()
}

func (p *procHandle) stop(timeout time.Duration) {
	if p == nil {
		return
	}
	p.closedByClient.Store(true)
	p.closeStdin()

	if timeout <= 0 {
		timeout = DefaultShutdownTimeout
	}
	half := timeout / 2
	if half < 50*time.Millisecond {
		half = 50 * time.Millisecond
	}

	select {
	case <-p.done:
		return
	case <-time.After(half):
	}

	terminateProcessGroup(p.cmd)
	select {
	case <-p.done:
		return
	case <-time.After(half):
	}

	killProcessGroup(p.cmd)
	<-p.done
}

func (p *procHandle) getExitCode() *int {
	select {
	case <-p.done:
		if p.exitCode == nil {
			return nil
		}
		v := *p.exitCode
		return &v
	default:
		return nil
	}
}

func (p *procHandle) unreachableError(reason string, attempts int) *UnreachableError {
	code := p.getExitCode()
	cause := p.waitErr
	if cause == nil {
		cause = p.readErr
	}
	return &UnreachableError{
		Server:     p.serverName,
		Placement:  p.placement,
		Reason:     p.scrubber.Scrub(reason),
		LastStderr: p.stderr.LastLine(),
		ExitCode:   code,
		Attempts:   attempts,
		Cause:      cause,
	}
}

// --- Shared framing, error mapping, stderr tracking, and secret scrubbing ---

func readBoundedLine(r *bufio.Reader, maxBytes int) (line []byte, tooLong bool, err error) {
	for {
		frag, isPrefix, readErr := r.ReadLine()
		if len(frag) > 0 && !tooLong {
			if len(line)+len(frag) > maxBytes {
				tooLong = true
				line = nil
			} else {
				line = append(line, frag...)
			}
		}
		if readErr != nil {
			return line, tooLong, readErr
		}
		if !isPrefix {
			return line, tooLong, nil
		}
	}
}

func isEmptyJSONID(raw json.RawMessage) bool {
	trimmed := bytes.TrimSpace(raw)
	return len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null"))
}

func parseNumericID(raw json.RawMessage) (int64, bool) {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 {
		return 0, false
	}
	var id int64
	if err := json.Unmarshal(trimmed, &id); err == nil {
		return id, true
	}
	return 0, false
}

func mapToolCallError(err error, name string) error {
	var re *rpcError
	if errors.As(err, &re) {
		low := strings.ToLower(re.Message)
		if (re.Code == -32602 || re.Code == -32601) &&
			(strings.Contains(low, "unknown") && strings.Contains(low, "tool") ||
				strings.Contains(low, strings.ToLower(ports.ErrUnknownTool.Error()))) {
			return fmt.Errorf("%w: %s", ports.ErrUnknownTool, name)
		}
	}
	return err
}

func mapReadResourceError(err error, uri string) error {
	var re *rpcError
	if errors.As(err, &re) {
		low := strings.ToLower(re.Message)
		if re.Code == -32002 ||
			((re.Code == -32602 || re.Code == -32601) &&
				(strings.Contains(low, "unknown") || strings.Contains(low, "not found"))) {
			return fmt.Errorf("%w: %s", ports.ErrUnknownResource, uri)
		}
	}
	return err
}

// stderrTracker captures the most recent non-empty stderr line with bounded
// memory and secret scrubbing.
type stderrTracker struct {
	mu       sync.Mutex
	scrubber *secretScrubber
	partial  []byte
	lastLine string
}

func newStderrTracker(scrubber *secretScrubber) *stderrTracker {
	return &stderrTracker{scrubber: scrubber}
}

func (st *stderrTracker) Write(p []byte) (int, error) {
	st.mu.Lock()
	defer st.mu.Unlock()
	for _, b := range p {
		if b == '\n' {
			st.commitLocked()
			continue
		}
		if b == '\r' {
			continue
		}
		if len(st.partial) < MaxStderrLineBytes {
			st.partial = append(st.partial, b)
		}
	}
	return len(p), nil
}

func (st *stderrTracker) commitLocked() {
	line := strings.TrimSpace(string(st.partial))
	st.partial = st.partial[:0]
	if line == "" {
		return
	}
	if st.scrubber != nil {
		line = st.scrubber.Scrub(line)
	} else {
		line = telemetry.ScrubString(line, false)
	}
	st.lastLine = line
}

func (st *stderrTracker) LastLine() string {
	if st == nil {
		return ""
	}
	st.mu.Lock()
	defer st.mu.Unlock()
	if cur := strings.TrimSpace(string(st.partial)); cur != "" {
		if st.scrubber != nil {
			return st.scrubber.Scrub(cur)
		}
		return telemetry.ScrubString(cur, false)
	}
	return st.lastLine
}

// secretScrubber redacts both standard HUGO secret patterns and every resolved
// env secret value (raw, URL-encoded, and base64-encoded variants).
type secretScrubber struct {
	literals []string
}

func newSecretScrubber(resolvedEnv map[string]string) *secretScrubber {
	seen := make(map[string]struct{}, len(resolvedEnv)*3)
	add := func(s string) {
		if len(s) < 4 {
			return
		}
		seen[s] = struct{}{}
	}
	for _, val := range resolvedEnv {
		trimmed := strings.TrimSpace(val)
		if trimmed == "" {
			continue
		}
		add(val)
		add(trimmed)
		if len(trimmed) >= 6 {
			add(url.QueryEscape(trimmed))
			add(base64.StdEncoding.EncodeToString([]byte(trimmed)))
			add(base64.RawStdEncoding.EncodeToString([]byte(trimmed)))
		}
	}
	literals := make([]string, 0, len(seen))
	for s := range seen {
		literals = append(literals, s)
	}
	// Longest-first replacement prevents shorter substrings from leaving fragments.
	sort.Slice(literals, func(i, j int) bool {
		if len(literals[i]) != len(literals[j]) {
			return len(literals[i]) > len(literals[j])
		}
		return literals[i] < literals[j]
	})
	return &secretScrubber{literals: literals}
}

func (s *secretScrubber) Scrub(in string) string {
	if in == "" {
		return ""
	}
	out := in
	if s != nil {
		for _, lit := range s.literals {
			if strings.Contains(out, lit) {
				out = strings.ReplaceAll(out, lit, telemetry.RedactedPlaceholder)
			}
		}
	}
	return telemetry.ScrubString(out, false)
}

func emitStdioLog(
	ctx context.Context,
	logger *slog.Logger,
	accountID, botID, runID, outcome, serverName string,
	placement registry.Placement,
	sandboxed bool,
	attempts int,
	exitCode *int,
) {
	if logger == nil {
		return
	}
	if ctx == nil {
		ctx = context.Background()
	}
	attrs := []any{
		slog.String("account_id", accountID),
		slog.String("bot_id", botID),
		slog.String("run_id", runID),
		slog.String("outcome", outcome),
		slog.String("server", serverName),
		slog.String("placement", string(placement)),
		slog.Bool("sandboxed", sandboxed),
		slog.Int("attempts", attempts),
	}
	if exitCode != nil {
		attrs = append(attrs, slog.Int("exit_code", *exitCode))
	}
	logger.InfoContext(ctx, LogEvent, attrs...)
}

// --- registry.Dialer integration for both host and computer placements ---

// BoxResolver resolves the ports.Box companion computer handle for a server
// configured with runs_on: computer.
type BoxResolver func(ctx context.Context, cfg registry.ServerConfig) (ports.Box, error)

// DialerOption customizes the registry.Dialer constructed by NewDialer.
type DialerOption func(*dialerConfig)

type dialerConfig struct {
	sandbox         SandboxConfig
	restart         RestartPolicy
	boxResolver     BoxResolver
	initTimeout     time.Duration
	shutdownTimeout time.Duration
	baseEnv         []string
	passThroughEnv  []string
	logger          *slog.Logger
	clock           ports.Clock
	tracer          trace.Tracer
}

// WithSandbox configures Linux bubblewrap sandboxing for host stdio servers.
func WithSandbox(cfg SandboxConfig) DialerOption {
	return func(d *dialerConfig) { d.sandbox = cfg }
}

// WithRestartPolicy configures the post-connect restart policy for stdio servers.
func WithRestartPolicy(policy RestartPolicy) DialerOption {
	return func(d *dialerConfig) { d.restart = policy }
}

// WithBoxResolver configures how runs_on: computer servers obtain their ports.Box.
func WithBoxResolver(fn BoxResolver) DialerOption {
	return func(d *dialerConfig) { d.boxResolver = fn }
}

// WithBox binds a static ports.Box for runs_on: computer servers.
func WithBox(box ports.Box) DialerOption {
	return WithBoxResolver(func(_ context.Context, _ registry.ServerConfig) (ports.Box, error) {
		if box == nil {
			return nil, fmt.Errorf("%w: box handle is nil", ports.ErrInvalidInput)
		}
		return box, nil
	})
}

// WithInitTimeout overrides the MCP initialize handshake timeout.
func WithInitTimeout(timeout time.Duration) DialerOption {
	return func(d *dialerConfig) { d.initTimeout = timeout }
}

// WithShutdownTimeout overrides the graceful shutdown timeout on Close.
func WithShutdownTimeout(timeout time.Duration) DialerOption {
	return func(d *dialerConfig) { d.shutdownTimeout = timeout }
}

// WithLogger injects the structured slog.Logger for mcp.mcp_stdio events.
func WithLogger(logger *slog.Logger) DialerOption {
	return func(d *dialerConfig) { d.logger = logger }
}

// WithClock injects a controllable ports.Clock for deterministic restart tests.
func WithClock(clk ports.Clock) DialerOption {
	return func(d *dialerConfig) { d.clock = clk }
}

// WithTracer injects an OpenTelemetry trace.Tracer.
func WithTracer(tr trace.Tracer) DialerOption {
	return func(d *dialerConfig) { d.tracer = tr }
}

// WithPassThroughEnv specifies extra host env var names allowed into host
// stdio child processes when BaseEnv is not overridden.
func WithPassThroughEnv(names ...string) DialerOption {
	return func(d *dialerConfig) {
		d.passThroughEnv = append(d.passThroughEnv, names...)
	}
}

// NewDialer constructs a registry.Dialer for registry.TransportStdio supporting
// both runs_on: host (CommandTransport) and runs_on: computer (BoxTransport).
func NewDialer(opts ...DialerOption) registry.Dialer {
	dc := dialerConfig{
		restart: DefaultRestartPolicy(),
	}
	for _, opt := range opts {
		if opt != nil {
			opt(&dc)
		}
	}

	return func(ctx context.Context, cfg registry.ServerConfig, env, _ map[string]string) (ports.MCPSession, error) {
		if cfg.Transport != registry.TransportStdio {
			return nil, fmt.Errorf("%w: stdio dialer does not support transport %q", registry.ErrTransportUnsupported, cfg.Transport)
		}
		botID, _ := cfg.ScopeBotID()
		switch cfg.RunsOn {
		case registry.RunsOnHost:
			tr := CommandTransport{
				ServerName:      cfg.Name,
				AccountID:       cfg.AccountID,
				BotID:           botID,
				Command:         cfg.Command,
				Args:            slices.Clone(cfg.Args),
				Env:             env,
				BaseEnv:         dc.baseEnv,
				PassThroughEnv:  slices.Clone(dc.passThroughEnv),
				Sandbox:         dc.sandbox,
				Restart:         dc.restart,
				InitTimeout:     dc.initTimeout,
				CallTimeout:     cfg.Timeout,
				ShutdownTimeout: dc.shutdownTimeout,
				Logger:          dc.logger,
				Clock:           dc.clock,
				Tracer:          dc.tracer,
			}
			return tr.Connect(ctx)

		case registry.RunsOnComputer:
			if dc.boxResolver == nil {
				return nil, fmt.Errorf("%w: runs_on=computer requires a BoxResolver", ports.ErrInvalidInput)
			}
			box, err := dc.boxResolver(ctx, cfg)
			if err != nil {
				return nil, fmt.Errorf("mcp stdio: resolve computer box for %q: %w", cfg.Name, err)
			}
			if box == nil {
				return nil, fmt.Errorf("%w: computer box resolver returned nil for %q", ports.ErrInvalidInput, cfg.Name)
			}
			tr := BoxTransport{
				ServerName:  cfg.Name,
				AccountID:   cfg.AccountID,
				BotID:       botID,
				Box:         box,
				Command:     cfg.Command,
				Args:        slices.Clone(cfg.Args),
				Env:         env,
				InitTimeout: dc.initTimeout,
				CallTimeout: cfg.Timeout,
				Logger:      dc.logger,
				Clock:       dc.clock,
				Tracer:      dc.tracer,
			}
			return tr.Connect(ctx)

		default:
			return nil, fmt.Errorf("%w: stdio transport requires runs_on host or computer, got %q", ports.ErrInvalidInput, cfg.RunsOn)
		}
	}
}
