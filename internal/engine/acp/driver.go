package acp

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"

	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/codes"
	"go.opentelemetry.io/otel/trace"

	"github.com/hugo-ai/hugo/internal/buildinfo"
	"github.com/hugo-ai/hugo/internal/telemetry"
	"github.com/hugo-ai/hugo/pkg/ports"
	"github.com/hugo-ai/hugo/pkg/ports/engine"
)

const (
	acpProtocolVersion     = 1
	maxRPCFrameBytes       = 16 << 20 // 16 MiB per NDJSON frame
	maxStderrCaptureBytes  = 16 << 10 // 16 KiB bounded stderr capture
	defaultShutdownTimeout = 2 * time.Second
)

var validProviderRe = regexp.MustCompile(`^[a-z0-9][a-z0-9_-]*$`)

// Config configures an ACP Driver instance.
type Config struct {
	// Provider identifies the agent CLI provider (for example "claude" or "codex").
	Provider string
	// ID optionally overrides EngineDescriptor.ID (defaults to preset or "acp-<provider>").
	ID string
	// DisplayName optionally overrides EngineDescriptor.DisplayName.
	DisplayName string
	// Command is the ACP agent executable path or name (defaults to preset command).
	Command string
	// Args are optional CLI arguments passed to Command.
	Args []string
	// Models overrides the models advertised by Driver.Models (defaults to preset models).
	Models []ports.ModelInfo

	// Enabled optionally overrides the per-provider feature flag with highest precedence.
	// When nil, the driver resolves EnvVar(Provider) via EnvLookup, then ConfigValues,
	// defaulting to false (disabled).
	Enabled *bool
	// EnvLookup resolves environment variables (defaults to os.LookupEnv).
	EnvLookup func(key string) (string, bool)
	// ConfigValues supplies dotenv / config.json fallback key-value pairs.
	ConfigValues map[string]string

	// WorkDir is the workspace directory bound read-write inside the Linux sandbox.
	WorkDir string
	// HomeDir overrides os.UserHomeDir() for locating ~/.hugo and sign-in paths.
	HomeDir string
	// HugoDataDir overrides the HUGO data directory (~/.hugo) masked inside the sandbox.
	HugoDataDir string

	// SandboxMode controls Linux bubblewrap isolation (defaults to SandboxAuto).
	SandboxMode SandboxMode
	// BwrapPath optionally pins the bwrap executable path.
	BwrapPath string
	// LookPath optionally overrides exec.LookPath when resolving bwrap.
	LookPath func(file string) (string, error)
	// ProviderSignInPaths optionally overrides the default provider sign-in mask map.
	ProviderSignInPaths map[string][]string
	// ExtraMaskPaths lists additional host files or directories to mask in bwrap.
	ExtraMaskPaths []string
	// ReadOnlySignIn mounts the active provider's own sign-in files read-only when true.
	ReadOnlySignIn bool
	// ExtraEnv lists explicitly allowlisted KEY=VALUE entries passed to the child process.
	ExtraEnv []string
	// GOOS optionally overrides runtime.GOOS for deterministic sandbox-mode tests.
	GOOS string

	// MCPToolHandler optionally handles MCP tools/call requests directly instead
	// of capturing them for HUGO's F1/F2 policy gate.
	MCPToolHandler MCPToolHandler

	// Logger receives structured eng.eng_acp events (defaults to an internal/telemetry JSON logger).
	Logger *slog.Logger
	// ShutdownTimeout bounds graceful process shutdown after cancellation or completion.
	ShutdownTimeout time.Duration
}

// Driver implements ports.Driver by spawning an isolated ACP agent CLI process
// and exposing HUGO tools to it over a per-turn loopback MCP server.
type Driver struct {
	provider        string
	id              string
	displayName     string
	command         string
	args            []string
	models          []ports.ModelInfo
	enabledOverride *bool
	envLookup       func(string) (string, bool)
	configValues    map[string]string

	workDir             string
	homeDir             string
	hugoDataDir         string
	sandboxMode         SandboxMode
	bwrapPath           string
	lookPath            func(string) (string, error)
	providerSignInPaths map[string][]string
	extraMaskPaths      []string
	readOnlySignIn      bool
	extraEnv            []string
	goos                string

	mcpToolHandler  MCPToolHandler
	logger          *slog.Logger
	shutdownTimeout time.Duration
}

// Compile-time assertion that *Driver satisfies ports.Driver.
var _ ports.Driver = (*Driver)(nil)

// New constructs and validates a new ACP Driver.
func New(cfg Config) (*Driver, error) {
	provider := strings.ToLower(strings.TrimSpace(cfg.Provider))
	if !validProviderRe.MatchString(provider) {
		return nil, fmt.Errorf("acp: invalid provider name %q", cfg.Provider)
	}

	preset, hasPreset := DefaultProviderSpec(provider)

	id := strings.TrimSpace(cfg.ID)
	if id == "" {
		if hasPreset {
			id = preset.ID
		} else {
			id = "acp-" + provider
		}
	}

	displayName := strings.TrimSpace(cfg.DisplayName)
	if displayName == "" {
		if hasPreset {
			displayName = preset.DisplayName
		} else {
			displayName = fmt.Sprintf("ACP (%s)", provider)
		}
	}

	command := strings.TrimSpace(cfg.Command)
	args := append([]string(nil), cfg.Args...)
	if command == "" && hasPreset {
		command = preset.Command
		if len(args) == 0 {
			args = append([]string(nil), preset.Args...)
		}
	}

	models := append([]ports.ModelInfo(nil), cfg.Models...)
	if len(models) == 0 && hasPreset {
		models = append([]ports.ModelInfo(nil), preset.Models...)
	}
	if len(models) == 0 {
		models = []ports.ModelInfo{
			{
				ID:            provider + "-cli-default",
				DisplayName:   displayName,
				Vision:        true,
				ToolCalls:     true,
				ContextWindow: 200000,
			},
		}
	}

	for i := range models {
		if strings.TrimSpace(models[i].ID) == "" {
			return nil, fmt.Errorf("acp: models[%d].id must not be empty", i)
		}
		if models[i].ContextWindow <= 0 {
			models[i].ContextWindow = 200000
		}
	}

	envLookup := cfg.EnvLookup
	if envLookup == nil {
		envLookup = os.LookupEnv
	}

	cfgValues := make(map[string]string, len(cfg.ConfigValues))
	for k, v := range cfg.ConfigValues {
		cfgValues[k] = v
	}

	var enabledCopy *bool
	if cfg.Enabled != nil {
		v := *cfg.Enabled
		enabledCopy = &v
	}

	// Validate configured boolean flag spellings up front per CONFIG-KEYS.md,
	// naming only the configuration key and never echoing raw values.
	if _, err := resolveEnabledFlag(provider, enabledCopy, envLookup, cfgValues); err != nil {
		return nil, err
	}

	homeDir := strings.TrimSpace(cfg.HomeDir)
	if homeDir == "" {
		if h, err := os.UserHomeDir(); err == nil {
			homeDir = h
		}
	}
	hugoDataDir := strings.TrimSpace(cfg.HugoDataDir)
	if hugoDataDir == "" {
		if raw, ok := envLookup("HUGO_DATA_DIR"); ok && strings.TrimSpace(raw) != "" {
			hugoDataDir = filepath.Clean(strings.TrimSpace(raw))
		} else if homeDir != "" {
			hugoDataDir = filepath.Join(filepath.Clean(homeDir), ".hugo")
		}
	}

	var signInCopy map[string][]string
	if cfg.ProviderSignInPaths != nil {
		signInCopy = make(map[string][]string, len(cfg.ProviderSignInPaths))
		for k, v := range cfg.ProviderSignInPaths {
			signInCopy[strings.ToLower(strings.TrimSpace(k))] = append([]string(nil), v...)
		}
	}

	logger := cfg.Logger
	if logger == nil {
		logger = telemetry.NewLogger("hugod", telemetry.WithDisableOTelLogBridge())
	}

	shutdownTimeout := cfg.ShutdownTimeout
	if shutdownTimeout <= 0 {
		shutdownTimeout = defaultShutdownTimeout
	}

	goos := strings.TrimSpace(cfg.GOOS)
	if goos == "" {
		goos = currentGOOS()
	}

	return &Driver{
		provider:            provider,
		id:                  id,
		displayName:         displayName,
		command:             command,
		args:                args,
		models:              models,
		enabledOverride:     enabledCopy,
		envLookup:           envLookup,
		configValues:        cfgValues,
		workDir:             strings.TrimSpace(cfg.WorkDir),
		homeDir:             homeDir,
		hugoDataDir:         hugoDataDir,
		sandboxMode:         cfg.SandboxMode,
		bwrapPath:           strings.TrimSpace(cfg.BwrapPath),
		lookPath:            cfg.LookPath,
		providerSignInPaths: signInCopy,
		extraMaskPaths:      append([]string(nil), cfg.ExtraMaskPaths...),
		readOnlySignIn:      cfg.ReadOnlySignIn,
		extraEnv:            append([]string(nil), cfg.ExtraEnv...),
		goos:                goos,
		mcpToolHandler:      cfg.MCPToolHandler,
		logger:              logger,
		shutdownTimeout:     shutdownTimeout,
	}, nil
}

func resolveEnabledFlag(
	provider string,
	override *bool,
	envLookup func(string) (string, bool),
	cfgValues map[string]string,
) (bool, error) {
	if override != nil {
		return *override, nil
	}
	envKey := EnvVar(provider)
	if envLookup != nil {
		if raw, ok := envLookup(envKey); ok {
			trimmed := strings.TrimSpace(raw)
			if trimmed == "" {
				return false, nil
			}
			v, err := strconv.ParseBool(trimmed)
			if err != nil {
				return false, fmt.Errorf("acp: invalid boolean value for %s", envKey)
			}
			return v, nil
		}
	}
	flagKey := FlagKey(provider)
	for _, key := range []string{flagKey, envKey} {
		if raw, ok := cfgValues[key]; ok {
			trimmed := strings.TrimSpace(raw)
			if trimmed == "" {
				return false, nil
			}
			v, err := strconv.ParseBool(trimmed)
			if err != nil {
				return false, fmt.Errorf("acp: invalid boolean value for %s", key)
			}
			return v, nil
		}
	}
	return false, nil
}

// Provider returns the normalized provider name (for example "claude" or "codex").
func (d *Driver) Provider() string {
	return d.provider
}

// Enabled reports whether engine.acp.<provider>.enabled is currently on.
// Any unset or invalid flag value fails closed (returns false).
func (d *Driver) Enabled() bool {
	on, err := resolveEnabledFlag(d.provider, d.enabledOverride, d.envLookup, d.configValues)
	if err != nil {
		return false
	}
	return on
}

// Kind returns ports.KindSubscription.
func (d *Driver) Kind() ports.Kind {
	return ports.KindSubscription
}

// Describe returns static metadata and capabilities for this ACP provider driver.
func (d *Driver) Describe() ports.EngineDescriptor {
	return ports.EngineDescriptor{
		ID:          d.id,
		DisplayName: d.displayName,
		Kind:        ports.KindSubscription,
		AuthFields: []ports.EngineAuthField{
			{
				Name:        FlagKey(d.provider),
				Label:       fmt.Sprintf("Enable %s ACP CLI", d.displayName),
				Secret:      false,
				Required:    true,
				EnvVar:      EnvVar(d.provider),
				Description: "Opt-in flag enabling this subscription-backed ACP agent CLI.",
			},
		},
		Capabilities: ports.EngineCapabilities{
			Streaming:    true,
			ToolCalls:    true,
			Vision:       true,
			Effort:       true,
			SystemPrompt: true,
		},
	}
}

// Models returns the models exposed by this ACP driver, or engine.ErrDisabled
// when the per-provider flag is off.
func (d *Driver) Models(ctx context.Context) ([]ports.ModelInfo, error) {
	if !d.Enabled() {
		d.logOutcome(ctx, nil, "", false, "disabled")
		return nil, engine.ErrDisabled
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	out := make([]ports.ModelInfo, len(d.models))
	copy(out, d.models)
	return out, nil
}

type rpcReadEvent struct {
	msg rpcMessage
	err error
	eof bool
}

// Stream executes one model turn through an isolated ACP agent subprocess,
// exposing req.Tools over a per-turn loopback MCP server and streaming
// incremental deltas on out. Stream always closes out before returning when non-nil.
func (d *Driver) Stream(ctx context.Context, req ports.TurnRequest, out chan<- ports.Delta) (*ports.Message, error) {
	if out != nil {
		defer close(out)
	}

	modelID := strings.TrimSpace(req.Model)
	if modelID == "" && len(d.models) > 0 {
		modelID = d.models[0].ID
	}

	ctx, span := otel.Tracer(telemetry.InstrumentationName).Start(
		ctx,
		"engine.acp.stream",
		trace.WithAttributes(
			attribute.String("engine.provider", d.provider),
			attribute.String("engine.model", modelID),
			attribute.String("engine.kind", string(ports.KindSubscription)),
		),
	)
	defer span.End()

	if !d.Enabled() {
		span.SetStatus(codes.Error, "driver disabled")
		d.logOutcome(ctx, req.Metadata, modelID, false, "disabled")
		return nil, engine.ErrDisabled
	}

	if err := ctx.Err(); err != nil {
		span.SetStatus(codes.Error, "cancelled")
		d.logOutcome(ctx, req.Metadata, modelID, false, "cancelled")
		return nil, err
	}

	if strings.TrimSpace(d.command) == "" {
		err := errors.New("acp: driver command is not configured")
		span.SetStatus(codes.Error, err.Error())
		d.logOutcome(ctx, req.Metadata, modelID, false, "error")
		return nil, err
	}

	turnDone := make(chan struct{})
	var closeTurnOnce sync.Once
	stopTurn := func() {
		closeTurnOnce.Do(func() { close(turnDone) })
	}
	defer stopTurn()

	mcpEventsCh := make(chan mcpToolCallEvent, 32)
	bridge, err := startMCPBridge(req.Tools, mcpEventsCh, turnDone, d.mcpToolHandler)
	if err != nil {
		span.SetStatus(codes.Error, "mcp bridge failed")
		d.logOutcome(ctx, req.Metadata, modelID, false, "error")
		return nil, err
	}
	defer bridge.Close()

	cmd, sandboxed, err := d.buildCommand(ctx)
	if err != nil {
		span.SetStatus(codes.Error, "sandbox setup failed")
		d.logOutcome(ctx, req.Metadata, modelID, false, "sandbox_error")
		return nil, err
	}
	span.SetAttributes(attribute.Bool("engine.sandboxed", sandboxed))

	stdin, err := cmd.StdinPipe()
	if err != nil {
		return nil, fmt.Errorf("acp: stdin pipe: %w", err)
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		_ = stdin.Close()
		return nil, fmt.Errorf("acp: stdout pipe: %w", err)
	}
	stderrBuf := newBoundedBuffer(maxStderrCaptureBytes)
	cmd.Stderr = stderrBuf

	if err := cmd.Start(); err != nil {
		_ = stdin.Close()
		d.logOutcome(ctx, req.Metadata, modelID, sandboxed, "spawn_error")
		return nil, fmt.Errorf("acp: start agent process: %s", telemetry.ScrubString(err.Error(), false))
	}

	rpcCh := make(chan rpcReadEvent, 64)
	readerDone := make(chan struct{})
	go func() {
		defer close(readerDone)
		readRPCStream(stdout, rpcCh, turnDone)
	}()

	var cleanedUp bool
	cleanupProcess := func(sessionID string, sendCancel, forceKill bool) {
		if cleanedUp {
			return
		}
		cleanedUp = true
		stopTurn()
		if sendCancel && sessionID != "" {
			_ = writeRPCFrame(stdin, rpcRequest{
				JSONRPC: "2.0",
				Method:  "session/cancel",
				Params:  sessionCancelParams{SessionID: sessionID},
			})
		}
		_ = stdin.Close()
		if forceKill {
			killProcessGroup(cmd)
			<-readerDone
		} else {
			grace := d.shutdownTimeout
			if grace > 250*time.Millisecond {
				grace = 250 * time.Millisecond
			}
			select {
			case <-readerDone:
			case <-time.After(grace):
				killProcessGroup(cmd)
				<-readerDone
			}
		}
		waitProcess(cmd, d.shutdownTimeout)
	}
	var activeSessionID string
	defer func() {
		cleanupProcess(activeSessionID, false, true)
	}()

	// Step 1: ACP initialize handshake (host fs and terminal disabled so all tool
	// execution flows through HUGO's MCP server and policy gate).
	initReq := rpcRequest{
		JSONRPC: "2.0",
		ID:      1,
		Method:  "initialize",
		Params: initializeParams{
			ProtocolVersion: acpProtocolVersion,
			ClientCapabilities: clientCapabilities{
				FS:       fsCapabilities{ReadTextFile: false, WriteTextFile: false},
				Terminal: false,
			},
			ClientInfo: clientInfo{
				Name:    "hugo",
				Version: buildinfo.FullVersion(),
			},
		},
	}
	if err := writeRPCFrame(stdin, initReq); err != nil {
		return nil, d.processError(ctx, req.Metadata, modelID, sandboxed, stderrBuf, "initialize write", err)
	}
	if _, err := d.awaitResponse(ctx, 1, rpcCh, nil, nil, out); err != nil {
		if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
			cleanupProcess("", false, true)
			d.logOutcome(ctx, req.Metadata, modelID, sandboxed, "cancelled")
			return nil, ctx.Err()
		}
		return nil, d.processError(ctx, req.Metadata, modelID, sandboxed, stderrBuf, "initialize", err)
	}

	// Step 2: ACP session/new registering the per-turn loopback MCP server.
	newSessReq := rpcRequest{
		JSONRPC: "2.0",
		ID:      2,
		Method:  "session/new",
		Params: sessionNewParams{
			CWD:        d.workDir,
			Model:      modelID,
			MCPServers: []acpMCPServer{bridge.ACPServerConfig()},
		},
	}
	if err := writeRPCFrame(stdin, newSessReq); err != nil {
		return nil, d.processError(ctx, req.Metadata, modelID, sandboxed, stderrBuf, "session/new write", err)
	}
	sessRaw, err := d.awaitResponse(ctx, 2, rpcCh, nil, nil, out)
	if err != nil {
		if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
			cleanupProcess("", false, true)
			d.logOutcome(ctx, req.Metadata, modelID, sandboxed, "cancelled")
			return nil, ctx.Err()
		}
		return nil, d.processError(ctx, req.Metadata, modelID, sandboxed, stderrBuf, "session/new", err)
	}
	var sessRes sessionNewResult
	if err := json.Unmarshal(sessRaw, &sessRes); err != nil || strings.TrimSpace(sessRes.SessionID) == "" {
		return nil, d.processError(ctx, req.Metadata, modelID, sandboxed, stderrBuf, "session/new decode", errors.New("missing sessionId"))
	}
	activeSessionID = sessRes.SessionID

	// Step 3: ACP session/prompt streaming updates and MCP tool calls.
	promptParams, err := mapTurnRequest(activeSessionID, modelID, req)
	if err != nil {
		d.logOutcome(ctx, req.Metadata, modelID, sandboxed, "invalid_request")
		return nil, err
	}
	if err := writeRPCFrame(stdin, rpcRequest{
		JSONRPC: "2.0",
		ID:      3,
		Method:  "session/prompt",
		Params:  promptParams,
	}); err != nil {
		return nil, d.processError(ctx, req.Metadata, modelID, sandboxed, stderrBuf, "session/prompt write", err)
	}

	assembler := newTurnAssembler(modelID)
	promptRaw, err := d.awaitResponse(ctx, 3, rpcCh, mcpEventsCh, assembler, out)
	if err != nil {
		if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
			cleanupProcess(activeSessionID, true, true)
			d.logOutcome(ctx, req.Metadata, modelID, sandboxed, "cancelled")
			return nil, ctx.Err()
		}
		return nil, d.processError(ctx, req.Metadata, modelID, sandboxed, stderrBuf, "session/prompt", err)
	}

	// Shut down MCP bridge and drain any already-queued MCP tool call events
	// before finalizing the turn message so no tool call is dropped or raced.
	bridge.Close()
	if err := drainMCPEvents(ctx, mcpEventsCh, assembler, out); err != nil {
		cleanupProcess(activeSessionID, true, true)
		d.logOutcome(ctx, req.Metadata, modelID, sandboxed, "cancelled")
		return nil, err
	}

	var promptRes sessionPromptResult
	if len(strings.TrimSpace(string(promptRaw))) > 0 {
		if err := json.Unmarshal(promptRaw, &promptRes); err != nil {
			return nil, d.processError(ctx, req.Metadata, modelID, sandboxed, stderrBuf, "session/prompt decode", err)
		}
	}

	trailing, finalMsg, err := assembler.finalize(promptRes)
	if err != nil {
		if errors.Is(err, context.Canceled) {
			cleanupProcess(activeSessionID, true, true)
			d.logOutcome(ctx, req.Metadata, modelID, sandboxed, "cancelled")
			return nil, context.Canceled
		}
		return nil, d.processError(ctx, req.Metadata, modelID, sandboxed, stderrBuf, "finalize", err)
	}
	for _, delta := range trailing {
		if err := sendDelta(ctx, out, delta); err != nil {
			cleanupProcess(activeSessionID, true, true)
			d.logOutcome(ctx, req.Metadata, modelID, sandboxed, "cancelled")
			return nil, err
		}
	}

	cleanupProcess(activeSessionID, false, false)

	if err := ctx.Err(); err != nil {
		d.logOutcome(ctx, req.Metadata, modelID, sandboxed, "cancelled")
		return nil, err
	}

	d.logOutcome(ctx, req.Metadata, finalMsg.Model, sandboxed, "ok")
	return finalMsg, nil
}

func (d *Driver) awaitResponse(
	ctx context.Context,
	expectID int64,
	rpcCh <-chan rpcReadEvent,
	mcpEventsCh <-chan mcpToolCallEvent,
	assembler *turnAssembler,
	out chan<- ports.Delta,
) (json.RawMessage, error) {
	for {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		select {
		case <-ctx.Done():
			return nil, ctx.Err()

		case ev := <-mcpEventsCh:
			if assembler == nil {
				continue
			}
			deltas, err := assembler.applyMCPToolCall(ev)
			if err != nil {
				return nil, err
			}
			for _, delta := range deltas {
				if err := sendDelta(ctx, out, delta); err != nil {
					return nil, err
				}
			}

		case rev, ok := <-rpcCh:
			if !ok {
				if err := ctx.Err(); err != nil {
					return nil, err
				}
				return nil, io.ErrUnexpectedEOF
			}
			if rev.err != nil {
				if err := ctx.Err(); err != nil {
					return nil, err
				}
				return nil, rev.err
			}
			if rev.eof {
				if err := ctx.Err(); err != nil {
					return nil, err
				}
				return nil, io.ErrUnexpectedEOF
			}

			msg := rev.msg
			if msg.Method == "session/update" && assembler != nil {
				var p sessionUpdateParams
				if err := json.Unmarshal(msg.Params, &p); err != nil {
					return nil, fmt.Errorf("acp: decode session/update: %w", err)
				}
				deltas, err := assembler.applyUpdate(p.Update)
				if err != nil {
					return nil, err
				}
				for _, delta := range deltas {
					if err := sendDelta(ctx, out, delta); err != nil {
						return nil, err
					}
				}
				continue
			}

			if id, hasID := msg.numericID(); hasID && id == expectID {
				if msg.Error != nil {
					return nil, mapRPCError(msg.Error)
				}
				return msg.Result, nil
			}
		}
	}
}

func drainMCPEvents(
	ctx context.Context,
	mcpEventsCh <-chan mcpToolCallEvent,
	assembler *turnAssembler,
	out chan<- ports.Delta,
) error {
	for {
		select {
		case ev := <-mcpEventsCh:
			deltas, err := assembler.applyMCPToolCall(ev)
			if err != nil {
				return err
			}
			for _, delta := range deltas {
				if err := sendDelta(ctx, out, delta); err != nil {
					return err
				}
			}
		default:
			return nil
		}
	}
}

func sendDelta(ctx context.Context, out chan<- ports.Delta, delta ports.Delta) error {
	if out == nil {
		return ctx.Err()
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	select {
	case <-ctx.Done():
		return ctx.Err()
	case out <- delta:
		return nil
	}
}

func (d *Driver) buildCommand(ctx context.Context) (*exec.Cmd, bool, error) {
	sandboxed := shouldUseSandbox(d.sandboxMode, d.goos)
	var cmd *exec.Cmd
	if sandboxed {
		bwrapBin, err := resolveBwrapBinary(d.bwrapPath, d.lookPath)
		if err != nil {
			return nil, false, err
		}
		bwrapArgs, err := BuildBwrapArgs(SandboxSpec{
			Provider:            d.provider,
			Command:             d.command,
			Args:                d.args,
			WorkDir:             d.workDir,
			HomeDir:             d.homeDir,
			HugoDataDir:         d.hugoDataDir,
			ProviderSignInPaths: d.providerSignInPaths,
			ExtraMaskPaths:      d.extraMaskPaths,
			ReadOnlySignIn:      d.readOnlySignIn,
		})
		if err != nil {
			return nil, false, err
		}
		cmd = exec.CommandContext(ctx, bwrapBin, bwrapArgs...)
	} else {
		cmd = exec.CommandContext(ctx, d.command, d.args...)
		if d.workDir != "" {
			cmd.Dir = d.workDir
		}
	}

	cmd.Env = ScrubChildEnv(os.Environ(), d.extraEnv, sandboxed)
	configureProcessGroup(cmd)
	return cmd, sandboxed, nil
}

func (d *Driver) processError(
	ctx context.Context,
	meta map[string]string,
	modelID string,
	sandboxed bool,
	stderrBuf *boundedBuffer,
	stage string,
	err error,
) error {
	if errors.Is(err, engine.ErrAuth) ||
		errors.Is(err, engine.ErrRateLimited) ||
		errors.Is(err, engine.ErrDisabled) ||
		errors.Is(err, engine.ErrNoToolSupport) ||
		errors.Is(err, engine.ErrNoCredit) ||
		errors.Is(err, ErrSandboxUnavailable) {
		d.logOutcome(ctx, meta, modelID, sandboxed, "error")
		return err
	}
	d.logOutcome(ctx, meta, modelID, sandboxed, "error")
	detail := telemetry.ScrubString(err.Error(), false)
	if stderrText := strings.TrimSpace(stderrBuf.String()); stderrText != "" {
		return fmt.Errorf("acp: %s failed: %s (stderr: %s)", stage, detail, telemetry.ScrubString(stderrText, false))
	}
	return fmt.Errorf("acp: %s failed: %s", stage, detail)
}

func (d *Driver) logOutcome(ctx context.Context, meta map[string]string, modelID string, sandboxed bool, outcome string) {
	if d.logger == nil {
		return
	}
	var accountID, botID, runID string
	if meta != nil {
		accountID = meta["account_id"]
		botID = meta["bot_id"]
		runID = meta["run_id"]
	}
	d.logger.InfoContext(
		ctx,
		"eng.eng_acp",
		slog.String("account_id", accountID),
		slog.String("bot_id", botID),
		slog.String("run_id", runID),
		slog.String("outcome", outcome),
		slog.String("provider", d.provider),
		slog.String("model", modelID),
		slog.Bool("sandboxed", sandboxed),
	)
}

func writeRPCFrame(w io.Writer, req rpcRequest) error {
	raw, err := json.Marshal(req)
	if err != nil {
		return err
	}
	raw = append(raw, '\n')
	_, err = w.Write(raw)
	return err
}

func readRPCStream(r io.Reader, ch chan<- rpcReadEvent, done <-chan struct{}) {
	br := bufio.NewReaderSize(r, 64*1024)
	for {
		line, err := readBoundedLine(br, maxRPCFrameBytes)
		if err != nil {
			ev := rpcReadEvent{err: err}
			if errors.Is(err, io.EOF) {
				ev = rpcReadEvent{eof: true}
			}
			select {
			case ch <- ev:
			case <-done:
			}
			return
		}
		trimmed := bytes.TrimSpace(line)
		if len(trimmed) == 0 {
			continue
		}
		var msg rpcMessage
		if err := json.Unmarshal(trimmed, &msg); err != nil {
			select {
			case ch <- rpcReadEvent{err: fmt.Errorf("acp: invalid JSON-RPC frame: %w", err)}:
			case <-done:
			}
			return
		}
		select {
		case ch <- rpcReadEvent{msg: msg}:
		case <-done:
			return
		}
	}
}

func readBoundedLine(br *bufio.Reader, maxBytes int) ([]byte, error) {
	var buf []byte
	for {
		frag, err := br.ReadSlice('\n')
		if len(buf)+len(frag) > maxBytes {
			return nil, fmt.Errorf("acp: JSON-RPC frame exceeds %d bytes", maxBytes)
		}
		buf = append(buf, frag...)
		if err == nil {
			return buf, nil
		}
		if errors.Is(err, bufio.ErrBufferFull) {
			continue
		}
		if errors.Is(err, io.EOF) && len(buf) > 0 {
			return buf, nil
		}
		return nil, err
	}
}

func waitProcess(cmd *exec.Cmd, timeout time.Duration) {
	done := make(chan struct{})
	go func() {
		defer close(done)
		_ = cmd.Wait()
	}()
	select {
	case <-done:
	case <-time.After(timeout):
		killProcessGroup(cmd)
		<-done
	}
}

type boundedBuffer struct {
	mu  sync.Mutex
	max int
	buf bytes.Buffer
}

func newBoundedBuffer(max int) *boundedBuffer {
	return &boundedBuffer{max: max}
}

func (b *boundedBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if rem := b.max - b.buf.Len(); rem > 0 {
		if len(p) <= rem {
			_, _ = b.buf.Write(p)
		} else {
			_, _ = b.buf.Write(p[:rem])
		}
	}
	return len(p), nil
}

func (b *boundedBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.String()
}
