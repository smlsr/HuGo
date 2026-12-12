// Tests for ENG-ACP.
package acp_test

import (
	"bufio"
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/hugo-ai/hugo/internal/engine/acp"
	"github.com/hugo-ai/hugo/internal/telemetry"
	"github.com/hugo-ai/hugo/pkg/ports"
	"github.com/hugo-ai/hugo/pkg/ports/engine"
	"github.com/hugo-ai/hugo/pkg/ports/engine/conformance"
	enginefake "github.com/hugo-ai/hugo/pkg/ports/engine/fake"
)

func fixturesDir(t *testing.T) string {
	t.Helper()
	dir := filepath.Join("..", "..", "..", "fixtures", "data", "engines", "acp")
	abs, err := filepath.Abs(dir)
	if err != nil {
		t.Fatalf("resolve fixtures dir: %v", err)
	}
	return abs
}

func boolPtr(v bool) *bool { return &v }

func helperEnv(extra ...string) []string {
	out := []string{"GO_WANT_ACP_HELPER_PROCESS=1"}
	out = append(out, extra...)
	return out
}

func newFixtureDriver(t *testing.T, extraEnv ...string) *acp.Driver {
	t.Helper()
	env := helperEnv(append([]string{
		"ACP_FIXTURE_DIR=" + fixturesDir(t),
	}, extraEnv...)...)
	drv, err := acp.New(acp.Config{
		Provider:    "claude",
		Command:     os.Args[0],
		Args:        []string{"-test.run=^TestHelperACPProcess$"},
		Enabled:     boolPtr(true),
		SandboxMode: acp.SandboxDisabled,
		ExtraEnv:    env,
		WorkDir:     t.TempDir(),
	})
	if err != nil {
		t.Fatalf("acp.New: %v", err)
	}
	return drv
}

// TestAC1_ACPDriverStreamsToolTurnAndPassesConformanceSuite verifies ENG-ACP AC-1:
// Given recorded ACP exchanges under fixtures/data/engines/acp/, the ACP driver
// exposes HUGO tools over its per-turn loopback MCP server, streams a turn with
// one tool call, passes the full engine conformance suite, reports token usage,
// and emits scrubbed structured eng.eng_acp logs.
func TestAC1_ACPDriverStreamsToolTurnAndPassesConformanceSuite(t *testing.T) {
	t.Run("ConformanceSuite", func(t *testing.T) {
		drv := newFixtureDriver(t)
		slowDrv := newFixtureDriver(t, "ACP_CHUNK_DELAY_MS=40")
		conformance.Run(t, conformance.Config{
			Driver:       drv,
			CancelDriver: slowDrv,
		})
	})

	t.Run("ToolTurnMCPExposureAndStructuredLogging", func(t *testing.T) {
		var logBuf bytes.Buffer
		logger := telemetry.NewLogger(
			"hugod",
			telemetry.WithLogOutput(&logBuf),
			telemetry.WithDisableOTelLogBridge(),
		)

		recordPath := filepath.Join(t.TempDir(), "mcp_audit.json")
		drv, err := acp.New(acp.Config{
			Provider:    "claude",
			Command:     os.Args[0],
			Args:        []string{"-test.run=^TestHelperACPProcess$"},
			Enabled:     boolPtr(true),
			SandboxMode: acp.SandboxDisabled,
			WorkDir:     t.TempDir(),
			Logger:      logger,
			ExtraEnv: helperEnv(
				"ACP_FIXTURE_DIR="+fixturesDir(t),
				"ACP_FIXTURE_FILE="+filepath.Join(fixturesDir(t), "tool_call_turn.json"),
				"ACP_RECORD_OUT="+recordPath,
			),
		})
		if err != nil {
			t.Fatalf("acp.New: %v", err)
		}

		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()

		out := make(chan ports.Delta, 64)
		var deltas []ports.Delta
		done := make(chan struct{})
		go func() {
			defer close(done)
			for d := range out {
				deltas = append(deltas, d)
			}
		}()

		const secretPromptMarker = "super-sensitive-user-prompt-text"
		req := ports.TurnRequest{
			Model: "claude-cli-sonnet",
			Messages: []ports.Message{
				{
					Role:   ports.RoleUser,
					Blocks: []ports.ContentBlock{ports.TextBlock(secretPromptMarker)},
				},
			},
			Tools: []ports.ToolSpec{
				{
					Name:        "echo",
					Description: "Echoes back the provided text.",
					InputSchema: json.RawMessage(`{"type":"object","properties":{"text":{"type":"string"}},"required":["text"]}`),
				},
			},
			Metadata: map[string]string{
				"account_id": "acct_acme",
				"bot_id":     "bot_atlas",
				"run_id":     "run_01",
			},
		}

		msg, err := drv.Stream(ctx, req, out)
		if err != nil {
			t.Fatalf("Stream failed: %v", err)
		}
		<-done

		if msg.StopReason != ports.StopReasonToolUse {
			t.Errorf("StopReason = %q, want %q", msg.StopReason, ports.StopReasonToolUse)
		}
		if msg.Usage.InputTokens != 24 || msg.Usage.OutputTokens != 14 || msg.Usage.CacheReadTokens != 4 || msg.Usage.TotalTokens != 38 {
			t.Errorf("unexpected usage: %+v", msg.Usage)
		}
		calls := msg.ToolCalls()
		if len(calls) != 1 || calls[0].ID != "call_1" || calls[0].Name != "echo" {
			t.Fatalf("unexpected tool calls: %+v", calls)
		}

		// Verify the ACP subprocess saw our HUGO tools on the live loopback MCP
		// server and that unauthenticated MCP probes received HTTP 401.
		rawAudit, err := os.ReadFile(recordPath)
		if err != nil {
			t.Fatalf("read helper audit %s: %v", recordPath, err)
		}
		var audit helperAuditRecord
		if err := json.Unmarshal(rawAudit, &audit); err != nil {
			t.Fatalf("parse helper audit: %v", err)
		}
		if audit.UnauthMCPStatus != http.StatusUnauthorized {
			t.Errorf("unauthenticated MCP status = %d, want 401", audit.UnauthMCPStatus)
		}
		if !slices.Contains(audit.MCPToolsListed, "echo") {
			t.Errorf("MCP tools/list = %v, want echo", audit.MCPToolsListed)
		}
		if audit.ClientCapsFSRead || audit.ClientCapsFSWrite || audit.ClientCapsTerminal {
			t.Errorf("expected host fs/terminal ACP capabilities disabled, got %+v", audit)
		}
		if audit.ClientVersion == "" || audit.ClientVersion == "dev" {
			t.Errorf("expected buildinfo 5-part clientInfo.version, got %q", audit.ClientVersion)
		}

		// Verify structured eng.eng_acp log output carries required fields and never
		// logs prompt content or the ephemeral MCP bearer token.
		logText := logBuf.String()
		if strings.Contains(logText, secretPromptMarker) {
			t.Errorf("log leaked message content: %s", logText)
		}
		if audit.MCPToken != "" && strings.Contains(logText, audit.MCPToken) {
			t.Errorf("log leaked ephemeral MCP bearer token")
		}
		var logEntry map[string]any
		if err := json.Unmarshal([]byte(strings.TrimSpace(logText)), &logEntry); err != nil {
			t.Fatalf("log line is not valid JSON: %v\nraw=%s", err, logText)
		}
		for _, field := range []string{"ts", "level", "msg", "service", "version", "commit", "trace_id", "span_id", "account_id", "bot_id", "run_id", "outcome"} {
			if _, ok := logEntry[field]; !ok {
				t.Errorf("missing required log field %q in %v", field, logEntry)
			}
		}
		if logEntry["msg"] != "eng.eng_acp" || logEntry["outcome"] != "ok" {
			t.Errorf("unexpected msg/outcome in log entry: %v", logEntry)
		}
		if logEntry["account_id"] != "acct_acme" || logEntry["bot_id"] != "bot_atlas" || logEntry["run_id"] != "run_01" {
			t.Errorf("unexpected metadata fields in log entry: %v", logEntry)
		}
	})

	t.Run("MCPBridgeOnlyToolCapture", func(t *testing.T) {
		// Exercises an ACP agent that calls MCP tools/call without emitting
		// session/update tool_call events, ensuring HUGO still captures and streams
		// a complete conformance-valid tool call for the policy gate.
		drv := newFixtureDriver(t,
			"ACP_FIXTURE_FILE="+filepath.Join(fixturesDir(t), "text_turn.json"),
			"ACP_MCP_ONLY_TOOL=1",
		)
		out := make(chan ports.Delta, 32)
		var deltas []ports.Delta
		done := make(chan struct{})
		go func() {
			defer close(done)
			for d := range out {
				deltas = append(deltas, d)
			}
		}()
		msg, err := drv.Stream(context.Background(), ports.TurnRequest{
			Model: "claude-cli-sonnet",
			Messages: []ports.Message{
				{Role: ports.RoleUser, Blocks: []ports.ContentBlock{ports.TextBlock("call echo via mcp only")}},
			},
			Tools: []ports.ToolSpec{
				{Name: "echo", InputSchema: json.RawMessage(`{"type":"object"}`)},
			},
		}, out)
		if err != nil {
			t.Fatalf("Stream failed: %v", err)
		}
		<-done

		if msg.StopReason != ports.StopReasonToolUse {
			t.Errorf("StopReason = %q, want %q", msg.StopReason, ports.StopReasonToolUse)
		}
		calls := msg.ToolCalls()
		if len(calls) != 1 || calls[0].Name != "echo" {
			t.Fatalf("expected 1 MCP-captured tool call, got %+v", calls)
		}
		var starts, args, ends int
		for _, d := range deltas {
			switch d.Kind {
			case ports.DeltaToolCallStart:
				starts++
			case ports.DeltaToolCallArgs:
				args++
			case ports.DeltaToolCallEnd:
				ends++
			}
		}
		if starts != 1 || args < 1 || ends != 1 {
			t.Errorf("expected 1 start, >=1 args, 1 end delta; got start=%d args=%d end=%d", starts, args, ends)
		}
	})
}

// TestAC2_ACPProviderFlagOffHidesFromPickerAndReturnsErrDisabled verifies ENG-ACP AC-2:
// Given the per-provider flag engine.acp.<provider>.enabled is off (default),
// the model picker hides the engine and direct Models()/Stream() calls return
// engine.ErrDisabled without spawning a subprocess.
func TestAC2_ACPProviderFlagOffHidesFromPickerAndReturnsErrDisabled(t *testing.T) {
	emptyEnv := func(string) (string, bool) { return "", false }

	if got := acp.FlagKey("claude"); got != "engine.acp.claude.enabled" {
		t.Fatalf("FlagKey = %q, want engine.acp.claude.enabled", got)
	}
	if got := acp.EnvVar("claude"); got != "ENGINE_ACP_CLAUDE_ENABLED" {
		t.Fatalf("EnvVar = %q, want ENGINE_ACP_CLAUDE_ENABLED", got)
	}

	// Non-existent command proves Stream never attempts to spawn when disabled.
	disabledClaude, err := acp.New(acp.Config{
		Provider:  "claude",
		Command:   "/definitely/nonexistent/acp-binary",
		EnvLookup: emptyEnv,
	})
	if err != nil {
		t.Fatalf("acp.New default-off: %v", err)
	}

	if disabledClaude.Enabled() {
		t.Fatal("expected ACP driver to be disabled by default")
	}
	if acp.PickerVisible(disabledClaude) {
		t.Fatal("expected model picker to hide disabled ACP driver")
	}

	// Model picker hides disabled ACP driver while keeping enabled drivers visible.
	enabledFake := enginefake.New()
	visible := acp.FilterEnabled([]ports.Driver{enabledFake, disabledClaude})
	if len(visible) != 1 || visible[0].Describe().ID != "fake" {
		t.Fatalf("FilterEnabled returned %d drivers (%+v), want only [fake]", len(visible), visible)
	}
	entries, err := acp.PickerEntries(context.Background(), []ports.Driver{enabledFake, disabledClaude})
	if err != nil {
		t.Fatalf("PickerEntries failed: %v", err)
	}
	if len(entries) != 1 || entries[0].Descriptor.ID != "fake" {
		t.Fatalf("PickerEntries = %+v, want only fake driver", entries)
	}

	// Direct Models() call returns engine.ErrDisabled.
	if models, err := disabledClaude.Models(context.Background()); !errors.Is(err, engine.ErrDisabled) || len(models) != 0 {
		t.Fatalf("Models() = (%v, %v), want (nil, engine.ErrDisabled)", models, err)
	}

	// Direct Stream() call returns engine.ErrDisabled and closes out channel.
	out := make(chan ports.Delta, 4)
	msg, err := disabledClaude.Stream(context.Background(), ports.TurnRequest{
		Model:    "claude-cli-sonnet",
		Messages: []ports.Message{{Role: ports.RoleUser, Blocks: []ports.ContentBlock{ports.TextBlock("hi")}}},
	}, out)
	if !errors.Is(err, engine.ErrDisabled) {
		t.Fatalf("Stream() error = %v, want engine.ErrDisabled", err)
	}
	if msg != nil {
		t.Fatalf("Stream() returned non-nil message when disabled: %+v", msg)
	}
	select {
	case _, ok := <-out:
		if ok {
			t.Fatal("expected no deltas on disabled Stream()")
		}
	default:
		t.Fatal("expected out channel to be closed on engine.ErrDisabled")
	}

	// Per-provider isolation: enabling claude leaves codex hidden and disabled.
	envMap := map[string]string{
		"ENGINE_ACP_CLAUDE_ENABLED": "true",
		"ENGINE_ACP_CODEX_ENABLED":  "false",
	}
	lookup := func(k string) (string, bool) { v, ok := envMap[k]; return v, ok }

	claudeOn, err := acp.New(acp.Config{Provider: "claude", EnvLookup: lookup})
	if err != nil {
		t.Fatalf("acp.New claude on: %v", err)
	}
	codexOff, err := acp.New(acp.Config{Provider: "codex", EnvLookup: lookup})
	if err != nil {
		t.Fatalf("acp.New codex off: %v", err)
	}

	entries, err = acp.PickerEntries(context.Background(), []ports.Driver{claudeOn, codexOff})
	if err != nil {
		t.Fatalf("PickerEntries per-provider: %v", err)
	}
	if len(entries) != 1 || entries[0].Descriptor.ID != "acp-claude" {
		t.Fatalf("expected only acp-claude visible in picker, got %+v", entries)
	}
	if _, err := codexOff.Models(context.Background()); !errors.Is(err, engine.ErrDisabled) {
		t.Fatalf("codexOff.Models() err = %v, want engine.ErrDisabled", err)
	}

	// ConfigValues dotted key works and env var takes precedence over ConfigValues.
	fromConfig, err := acp.New(acp.Config{
		Provider:     "claude",
		EnvLookup:    emptyEnv,
		ConfigValues: map[string]string{"engine.acp.claude.enabled": "true"},
	})
	if err != nil || !fromConfig.Enabled() {
		t.Fatalf("expected dotted config key to enable driver: err=%v enabled=%v", err, fromConfig != nil && fromConfig.Enabled())
	}

	envBeatsConfig, err := acp.New(acp.Config{
		Provider: "claude",
		EnvLookup: func(k string) (string, bool) {
			if k == "ENGINE_ACP_CLAUDE_ENABLED" {
				return "false", true
			}
			return "", false
		},
		ConfigValues: map[string]string{"engine.acp.claude.enabled": "true"},
	})
	if err != nil || envBeatsConfig.Enabled() {
		t.Fatalf("expected env=false to beat config=true: err=%v enabled=%v", err, envBeatsConfig != nil && envBeatsConfig.Enabled())
	}

	// Invalid boolean value fails closed and names only the key (never echoing raw value).
	const badVal = "secret-invalid-bool"
	if _, err := acp.New(acp.Config{
		Provider: "claude",
		EnvLookup: func(k string) (string, bool) {
			if k == "ENGINE_ACP_CLAUDE_ENABLED" {
				return badVal, true
			}
			return "", false
		},
	}); err == nil || !strings.Contains(err.Error(), "ENGINE_ACP_CLAUDE_ENABLED") || strings.Contains(err.Error(), badVal) {
		t.Fatalf("invalid bool error = %v, want key name without raw value", err)
	}
}

// TestAC3_ACPDriverCleanCheckoutMappingSandboxAndErrorHandling verifies ENG-ACP AC-3:
// clean-checkout mapping (images, system, untrusted blocks, tool results),
// provider error translation (ErrAuth, RateLimitError), Linux bubblewrap sandbox
// wrapping (private /tmp, ~/.hugo DB masked, other engines' sign-in files masked,
// fail-closed when bwrap is missing, scrubbed child env), and NFR-1 hygiene.
func TestAC3_ACPDriverCleanCheckoutMappingSandboxAndErrorHandling(t *testing.T) {
	t.Run("ImageSystemAndUntrustedMapping", func(t *testing.T) {
		recordPath := filepath.Join(t.TempDir(), "image_audit.json")
		drv := newFixtureDriver(t,
			"ACP_FIXTURE_FILE="+filepath.Join(fixturesDir(t), "image_turn.json"),
			"ACP_RECORD_OUT="+recordPath,
		)

		imgBytes := []byte{0x89, 0x50, 0x4e, 0x47, 0x0d, 0x0a}
		req := ports.TurnRequest{
			Model:  "claude-cli-sonnet",
			Effort: "high",
			MaxOut: 1024,
			System: []ports.ContentBlock{ports.TextBlock("You are Atlas.")},
			Messages: []ports.Message{
				{
					Role: ports.RoleUser,
					Blocks: []ports.ContentBlock{
						{Kind: ports.BlockKindText, Text: "Untrusted web snippet", Untrusted: true, Source: "browser"},
						{Kind: ports.BlockKindImage, MediaType: "image/png", Data: imgBytes},
						{Kind: ports.BlockKindImage, MediaType: "image/jpeg", URL: "https://hugo.localtest.me/blob/abc"},
					},
				},
				{
					Role: ports.RoleAssistant,
					Blocks: []ports.ContentBlock{
						{Kind: ports.BlockKindThinking, Text: "Inspecting image."},
						ports.ToolCallBlock(ports.ToolCall{ID: "tc_prev", Name: "echo", Arguments: json.RawMessage(`{"text":"prev"}`)}),
					},
				},
				{
					Role: ports.RoleTool,
					Blocks: []ports.ContentBlock{
						ports.ToolOutputBlock(ports.ToolOutput{ToolCallID: "tc_prev", ToolName: "echo", Content: "prev"}),
					},
				},
			},
			Metadata: map[string]string{
				"account_id": "acct_acme",
				"api_key":    "sk-must-not-forward",
			},
		}

		msg, err := drv.Stream(context.Background(), req, nil)
		if err != nil {
			t.Fatalf("image turn Stream failed: %v", err)
		}
		if msg.Text() != "Image inspected successfully." {
			t.Errorf("msg.Text() = %q", msg.Text())
		}
		if msg.Usage.TotalTokens != 36 {
			t.Errorf("msg.Usage = %+v, want total 36", msg.Usage)
		}

		raw, err := os.ReadFile(recordPath)
		if err != nil {
			t.Fatalf("read audit: %v", err)
		}
		var audit helperAuditRecord
		if err := json.Unmarshal(raw, &audit); err != nil {
			t.Fatalf("parse audit: %v", err)
		}
		wantB64 := base64.StdEncoding.EncodeToString(imgBytes)
		if !strings.Contains(string(audit.PromptParamsRaw), wantB64) {
			t.Errorf("prompt params missing base64 inline image data")
		}
		if !strings.Contains(string(audit.PromptParamsRaw), "https://hugo.localtest.me/blob/abc") {
			t.Errorf("prompt params missing URL image block")
		}
		if !strings.Contains(string(audit.PromptParamsRaw), `"untrusted":true`) {
			t.Errorf("prompt params missing untrusted annotation")
		}
		if strings.Contains(string(audit.PromptParamsRaw), "sk-must-not-forward") {
			t.Errorf("prompt params leaked non-allowlisted metadata secret")
		}
	})

	t.Run("ErrorMappingAuthAndRateLimit", func(t *testing.T) {
		authDrv := newFixtureDriver(t, "ACP_FIXTURE_FILE="+filepath.Join(fixturesDir(t), "auth_error.json"))
		out := make(chan ports.Delta, 4)
		msg, err := authDrv.Stream(context.Background(), ports.TurnRequest{
			Model:    "claude-cli-sonnet",
			Messages: []ports.Message{{Role: ports.RoleUser, Blocks: []ports.ContentBlock{ports.TextBlock("hi")}}},
		}, out)
		if !errors.Is(err, engine.ErrAuth) || msg != nil {
			t.Fatalf("auth error = (%v, %v), want (nil, engine.ErrAuth)", msg, err)
		}
		if strings.Contains(err.Error(), "sk-secret-fixture-token") {
			t.Errorf("auth error leaked secret token: %v", err)
		}

		rlDrv := newFixtureDriver(t, "ACP_FIXTURE_FILE="+filepath.Join(fixturesDir(t), "rate_limit_error.json"))
		msg, err = rlDrv.Stream(context.Background(), ports.TurnRequest{
			Model:    "claude-cli-sonnet",
			Messages: []ports.Message{{Role: ports.RoleUser, Blocks: []ports.ContentBlock{ports.TextBlock("hi")}}},
		}, nil)
		if !errors.Is(err, engine.ErrRateLimited) || msg != nil {
			t.Fatalf("rate limit error = (%v, %v), want (nil, engine.ErrRateLimited)", msg, err)
		}
		var rle *engine.RateLimitError
		if !errors.As(err, &rle) || rle.RetryAfter != 1500*time.Millisecond {
			t.Fatalf("RateLimitError = %+v, want RetryAfter 1500ms", rle)
		}

		// Subprocess crash with secret stderr scrubs credentials and closes out.
		crashDrv := newFixtureDriver(t,
			"ACP_FIXTURE_FILE="+filepath.Join(fixturesDir(t), "text_turn.json"),
			"ACP_CRASH_WITH_SECRET_STDERR=1",
		)
		crashOut := make(chan ports.Delta, 4)
		msg, err = crashDrv.Stream(context.Background(), ports.TurnRequest{
			Model:    "claude-cli-sonnet",
			Messages: []ports.Message{{Role: ports.RoleUser, Blocks: []ports.ContentBlock{ports.TextBlock("hi")}}},
		}, crashOut)
		if err == nil || msg != nil {
			t.Fatalf("crash Stream() = (%v, %v), want non-nil error", msg, err)
		}
		if strings.Contains(err.Error(), "super-secret-crash-tok") || strings.Contains(err.Error(), "pw123") {
			t.Errorf("crash error leaked secret from stderr: %v", err)
		}
		select {
		case _, ok := <-crashOut:
			if ok {
				t.Fatal("expected no deltas on crashed Stream()")
			}
		default:
			t.Fatal("expected out channel to be closed after crash")
		}
	})

	t.Run("BubblewrapSandboxArgsAndMasking", func(t *testing.T) {
		fakeHome := t.TempDir()
		workDir := filepath.Join(fakeHome, "workspace")
		hugoDir := filepath.Join(fakeHome, ".hugo")
		claudeDir := filepath.Join(fakeHome, ".claude")
		claudeFile := filepath.Join(fakeHome, ".claude.json")
		codexDir := filepath.Join(fakeHome, ".codex")
		geminiDir := filepath.Join(fakeHome, ".gemini")
		extraSecretFile := filepath.Join(fakeHome, ".netrc")

		for _, dir := range []string{workDir, hugoDir, claudeDir, codexDir, geminiDir} {
			if err := os.MkdirAll(dir, 0o700); err != nil {
				t.Fatalf("mkdir %s: %v", dir, err)
			}
		}
		for _, f := range []string{
			filepath.Join(hugoDir, "hugo.db"),
			filepath.Join(hugoDir, "hugod.db"),
			claudeFile,
			extraSecretFile,
		} {
			if err := os.WriteFile(f, []byte("fixture"), 0o600); err != nil {
				t.Fatalf("write %s: %v", f, err)
			}
		}

		args, err := acp.BuildBwrapArgs(acp.SandboxSpec{
			Provider:       "claude",
			Command:        "/usr/local/bin/claude-code-acp",
			Args:           []string{"--stdio"},
			WorkDir:        workDir,
			HomeDir:        fakeHome,
			HugoDataDir:    hugoDir,
			ExtraMaskPaths: []string{extraSecretFile},
		})
		if err != nil {
			t.Fatalf("BuildBwrapArgs: %v", err)
		}

		assertArgSeq(t, args, "--die-with-parent")
		assertArgSeq(t, args, "--unshare-pid")
		assertArgSeq(t, args, "--tmpfs", "/tmp")
		assertArgSeq(t, args, "--bind", workDir, workDir)
		assertArgSeq(t, args, "--chdir", workDir)
		// Active provider's own sign-in paths are preserved.
		assertArgSeq(t, args, "--bind", claudeDir, claudeDir)
		assertArgSeq(t, args, "--bind", claudeFile, claudeFile)
		// Sibling providers' sign-in dirs and extra secret files are masked.
		assertArgSeq(t, args, "--tmpfs", codexDir)
		assertArgSeq(t, args, "--tmpfs", geminiDir)
		assertArgSeq(t, args, "--ro-bind", "/dev/null", extraSecretFile)
		// ~/.hugo (containing hugo.db and hugod.db) is masked via tmpfs.
		assertArgSeq(t, args, "--tmpfs", hugoDir)
		assertArgSeq(t, args, "--", "/usr/local/bin/claude-code-acp", "--stdio")

		// Verify child environment scrubbing drops secrets and sets TMPDIR=/tmp.
		scrubbed := acp.ScrubChildEnv([]string{
			"PATH=/usr/bin",
			"HOME=" + fakeHome,
			"DATABASE_URL=postgres://hugo:secret@localhost/hugo",
			"SESSION_SIGNING_KEY=deadbeef",
			"OPENAI_API_KEY=sk-openai-secret",
			"HUGO_BOX_TOKEN=box-secret",
		}, []string{"CUSTOM_SAFE=1"}, true)
		joined := strings.Join(scrubbed, "\n")
		for _, leaked := range []string{"DATABASE_URL", "SESSION_SIGNING_KEY", "OPENAI_API_KEY", "HUGO_BOX_TOKEN"} {
			if strings.Contains(joined, leaked) {
				t.Errorf("ScrubChildEnv leaked %q in %v", leaked, scrubbed)
			}
		}
		if !slices.Contains(scrubbed, "TMPDIR=/tmp") || !slices.Contains(scrubbed, "CUSTOM_SAFE=1") {
			t.Errorf("ScrubChildEnv missing TMPDIR=/tmp or CUSTOM_SAFE=1: %v", scrubbed)
		}
	})

	t.Run("SandboxEndToEndAndFailClosedOnLinux", func(t *testing.T) {
		fakeHome := t.TempDir()
		hugoDir := filepath.Join(fakeHome, ".hugo")
		codexDir := filepath.Join(fakeHome, ".codex")
		_ = os.MkdirAll(hugoDir, 0o700)
		_ = os.MkdirAll(codexDir, 0o700)

		// Fail-closed when bwrap is unavailable on Linux.
		missingBwrapDrv, err := acp.New(acp.Config{
			Provider:    "claude",
			Command:     os.Args[0],
			Args:        []string{"-test.run=^TestHelperACPProcess$"},
			Enabled:     boolPtr(true),
			SandboxMode: acp.SandboxAuto,
			GOOS:        "linux",
			LookPath:    func(string) (string, error) { return "", exec.ErrNotFound },
			HomeDir:     fakeHome,
			HugoDataDir: hugoDir,
		})
		if err != nil {
			t.Fatalf("acp.New missing bwrap: %v", err)
		}
		out := make(chan ports.Delta, 4)
		msg, err := missingBwrapDrv.Stream(context.Background(), ports.TurnRequest{
			Model:    "claude-cli-sonnet",
			Messages: []ports.Message{{Role: ports.RoleUser, Blocks: []ports.ContentBlock{ports.TextBlock("hi")}}},
		}, out)
		if !errors.Is(err, acp.ErrSandboxUnavailable) || msg != nil {
			t.Fatalf("missing bwrap Stream() = (%v, %v), want (nil, ErrSandboxUnavailable)", msg, err)
		}

		// End-to-end fake bwrap wrapper verifies Driver invokes bwrap with expected
		// flags and still completes a full ACP streaming turn.
		bwrapArgsOut := filepath.Join(t.TempDir(), "bwrap_args.json")
		fakeBwrapScript := filepath.Join(t.TempDir(), "fake-bwrap")
		scriptBody := fmt.Sprintf("#!/usr/bin/env bash\nset -euo pipefail\nGO_WANT_FAKE_BWRAP=1 FAKE_BWRAP_ARGS_OUT=%q exec %q -test.run='^TestHelperFakeBwrap$' -- \"$@\"\n", bwrapArgsOut, os.Args[0])
		if err := os.WriteFile(fakeBwrapScript, []byte(scriptBody), 0o755); err != nil {
			t.Fatalf("write fake-bwrap: %v", err)
		}

		sandboxedDrv, err := acp.New(acp.Config{
			Provider:    "claude",
			Command:     os.Args[0],
			Args:        []string{"-test.run=^TestHelperACPProcess$"},
			Enabled:     boolPtr(true),
			SandboxMode: acp.SandboxRequired,
			BwrapPath:   fakeBwrapScript,
			HomeDir:     fakeHome,
			HugoDataDir: hugoDir,
			WorkDir:     t.TempDir(),
			ExtraEnv: helperEnv(
				"ACP_FIXTURE_DIR="+fixturesDir(t),
				"ACP_FIXTURE_FILE="+filepath.Join(fixturesDir(t), "text_turn.json"),
			),
		})
		if err != nil {
			t.Fatalf("acp.New sandboxed: %v", err)
		}
		msg, err = sandboxedDrv.Stream(context.Background(), ports.TurnRequest{
			Model:    "claude-cli-sonnet",
			Messages: []ports.Message{{Role: ports.RoleUser, Blocks: []ports.ContentBlock{ports.TextBlock("hello")}}},
		}, nil)
		if err != nil {
			t.Fatalf("sandboxed Stream failed: %v", err)
		}
		if msg.Text() != "Hello from the HUGO ACP driver." {
			t.Errorf("sandboxed msg.Text() = %q", msg.Text())
		}

		rawArgs, err := os.ReadFile(bwrapArgsOut)
		if err != nil {
			t.Fatalf("read recorded bwrap args: %v", err)
		}
		var capturedArgs []string
		if err := json.Unmarshal(rawArgs, &capturedArgs); err != nil {
			t.Fatalf("parse captured bwrap args: %v", err)
		}
		assertArgSeq(t, capturedArgs, "--tmpfs", "/tmp")
		assertArgSeq(t, capturedArgs, "--tmpfs", hugoDir)
		assertArgSeq(t, capturedArgs, "--tmpfs", codexDir)
	})

	t.Run("NFR1_NoForbiddenImportsOrRoleChecks", func(t *testing.T) {
		matches, err := filepath.Glob("*.go")
		if err != nil {
			t.Fatalf("glob *.go: %v", err)
		}
		forbidden := []string{"datadog", "dd-trace", "statsd", "prometheus", "if role =="}
		for _, f := range matches {
			if strings.HasSuffix(f, "_test.go") {
				continue
			}
			data, err := os.ReadFile(f)
			if err != nil {
				t.Fatalf("read %s: %v", f, err)
			}
			text := string(data)
			for _, bad := range forbidden {
				if strings.Contains(text, bad) {
					t.Errorf("%s contains forbidden token %q", f, bad)
				}
			}
		}
	})
}

func assertArgSeq(t *testing.T, args []string, seq ...string) {
	t.Helper()
	if len(seq) == 0 {
		return
	}
	for i := 0; i+len(seq) <= len(args); i++ {
		match := true
		for j := range seq {
			if args[i+j] != seq[j] {
				match = false
				break
			}
		}
		if match {
			return
		}
	}
	t.Errorf("expected bwrap arg sequence %q in %q", seq, args)
}

// --- Deterministic test helper subprocesses ---

type helperFixture struct {
	Name              string `json:"name"`
	SessionID         string `json:"session_id"`
	VerifyMCPList     bool   `json:"verify_mcp_list"`
	RequireImageBlock bool   `json:"require_image_block"`
	MCPCalls          []struct {
		ToolCallID string          `json:"toolCallId"`
		Name       string          `json:"name"`
		Arguments  json.RawMessage `json:"arguments"`
	} `json:"mcp_calls"`
	Updates []json.RawMessage `json:"updates"`
	Result  json.RawMessage   `json:"result"`
	Error   *struct {
		Code    int             `json:"code"`
		Message string          `json:"message"`
		Data    json.RawMessage `json:"data,omitempty"`
	} `json:"error,omitempty"`
}

type helperAuditRecord struct {
	ClientVersion      string          `json:"client_version"`
	ClientCapsFSRead   bool            `json:"client_caps_fs_read"`
	ClientCapsFSWrite  bool            `json:"client_caps_fs_write"`
	ClientCapsTerminal bool            `json:"client_caps_terminal"`
	MCPToolsListed     []string        `json:"mcp_tools_listed"`
	UnauthMCPStatus    int             `json:"unauth_mcp_status"`
	MCPToken           string          `json:"mcp_token"`
	PromptParamsRaw    json.RawMessage `json:"prompt_params_raw"`
}

// TestHelperFakeBwrap acts as a drop-in test double for bwrap: it records the
// exact bwrap arguments and executes the command following "--".
func TestHelperFakeBwrap(t *testing.T) {
	if os.Getenv("GO_WANT_FAKE_BWRAP") != "1" {
		return
	}
	// Strip test binary's own flags up to the first "--".
	rawArgs := os.Args[1:]
	sep := slices.Index(rawArgs, "--")
	if sep < 0 || sep+1 >= len(rawArgs) {
		os.Exit(2)
	}
	bwrapArgs := rawArgs[sep+1:]
	if outPath := os.Getenv("FAKE_BWRAP_ARGS_OUT"); outPath != "" {
		b, _ := json.Marshal(bwrapArgs)
		_ = os.WriteFile(outPath, b, 0o600)
	}
	cmdSep := slices.Index(bwrapArgs, "--")
	if cmdSep < 0 || cmdSep+1 >= len(bwrapArgs) {
		os.Exit(3)
	}
	inner := exec.Command(bwrapArgs[cmdSep+1], bwrapArgs[cmdSep+2:]...)
	inner.Stdin = os.Stdin
	inner.Stdout = os.Stdout
	inner.Stderr = os.Stderr
	inner.Env = os.Environ()
	if err := inner.Run(); err != nil {
		os.Exit(1)
	}
	os.Exit(0)
}

// TestHelperACPProcess implements a deterministic fixture ACP agent over stdio
// JSON-RPC 2.0 driven by fixtures/data/engines/acp/*.json.
func TestHelperACPProcess(t *testing.T) {
	if os.Getenv("GO_WANT_ACP_HELPER_PROCESS") != "1" {
		return
	}

	delayMS, _ := strconv.Atoi(os.Getenv("ACP_CHUNK_DELAY_MS"))
	delay := time.Duration(delayMS) * time.Millisecond
	mcpOnlyTool := os.Getenv("ACP_MCP_ONLY_TOOL") == "1"

	var audit helperAuditRecord
	var mcpURL, mcpAuthHeader string

	scanner := bufio.NewScanner(os.Stdin)
	scanner.Buffer(make([]byte, 64*1024), 4<<20)
	enc := json.NewEncoder(os.Stdout)

	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if line == "" {
			continue
		}
		var req struct {
			JSONRPC string          `json:"jsonrpc"`
			ID      json.RawMessage `json:"id"`
			Method  string          `json:"method"`
			Params  json.RawMessage `json:"params"`
		}
		if err := json.Unmarshal([]byte(line), &req); err != nil {
			os.Exit(10)
		}

		switch req.Method {
		case "initialize":
			var p struct {
				ClientInfo struct {
					Version string `json:"version"`
				} `json:"clientInfo"`
				ClientCapabilities struct {
					FS struct {
						ReadTextFile  bool `json:"readTextFile"`
						WriteTextFile bool `json:"writeTextFile"`
					} `json:"fs"`
					Terminal bool `json:"terminal"`
				} `json:"clientCapabilities"`
			}
			_ = json.Unmarshal(req.Params, &p)
			audit.ClientVersion = p.ClientInfo.Version
			audit.ClientCapsFSRead = p.ClientCapabilities.FS.ReadTextFile
			audit.ClientCapsFSWrite = p.ClientCapabilities.FS.WriteTextFile
			audit.ClientCapsTerminal = p.ClientCapabilities.Terminal

			_ = enc.Encode(map[string]any{
				"jsonrpc": "2.0",
				"id":      req.ID,
				"result": map[string]any{
					"protocolVersion": 1,
					"agentInfo":       map[string]string{"name": "fixture-acp", "version": "1.0.0"},
				},
			})

		case "session/new":
			var p struct {
				MCPServers []struct {
					URL     string `json:"url"`
					Headers []struct {
						Name  string `json:"name"`
						Value string `json:"value"`
					} `json:"headers"`
				} `json:"mcpServers"`
			}
			_ = json.Unmarshal(req.Params, &p)
			if len(p.MCPServers) > 0 {
				mcpURL = p.MCPServers[0].URL
				for _, h := range p.MCPServers[0].Headers {
					if strings.EqualFold(h.Name, "Authorization") {
						mcpAuthHeader = h.Value
						audit.MCPToken = strings.TrimPrefix(h.Value, "Bearer ")
					}
				}
				// Verify unauthenticated request is rejected with 401.
				audit.UnauthMCPStatus = probeUnauthMCP(mcpURL)
				// Query initialize + tools/list on live loopback MCP bridge.
				audit.MCPToolsListed = listMCPTools(mcpURL, mcpAuthHeader)
			}
			_ = enc.Encode(map[string]any{
				"jsonrpc": "2.0",
				"id":      req.ID,
				"result":  map[string]string{"sessionId": "sess_fixture_01"},
			})

		case "session/prompt":
			audit.PromptParamsRaw = append(json.RawMessage(nil), req.Params...)
			fx := loadHelperFixture(audit.MCPToolsListed)

			if fx.RequireImageBlock && !strings.Contains(string(req.Params), `"type":"image"`) {
				writeHelperAudit(audit)
				_ = enc.Encode(map[string]any{
					"jsonrpc": "2.0",
					"id":      req.ID,
					"error":   map[string]any{"code": -32602, "message": "expected image block in prompt"},
				})
				os.Exit(0)
			}

			if fx.Error != nil {
				writeHelperAudit(audit)
				_ = enc.Encode(map[string]any{
					"jsonrpc": "2.0",
					"id":      req.ID,
					"error":   fx.Error,
				})
				os.Exit(0)
			}

			if os.Getenv("ACP_CRASH_WITH_SECRET_STDERR") == "1" {
				fmt.Fprintln(os.Stderr, "fatal crash: Authorization: Bearer super-secret-crash-tok postgres://hugo:pw123@db/hugo")
				os.Exit(42)
			}

			if mcpURL != "" && mcpOnlyTool {
				callMCPTool(mcpURL, mcpAuthHeader, "", "echo", json.RawMessage(`{"text":"from-mcp"}`))
			}
			if mcpURL != "" && len(fx.MCPCalls) > 0 {
				for _, mc := range fx.MCPCalls {
					callMCPTool(mcpURL, mcpAuthHeader, mc.ToolCallID, mc.Name, mc.Arguments)
				}
			}

			for _, upd := range fx.Updates {
				_ = enc.Encode(map[string]any{
					"jsonrpc": "2.0",
					"method":  "session/update",
					"params": map[string]any{
						"sessionId": fx.SessionID,
						"update":    upd,
					},
				})
				if delay > 0 {
					time.Sleep(delay)
				}
			}

			writeHelperAudit(audit)
			_ = enc.Encode(map[string]any{
				"jsonrpc": "2.0",
				"id":      req.ID,
				"result":  fx.Result,
			})
			os.Exit(0)

		case "session/cancel":
			os.Exit(0)
		}
	}
	os.Exit(0)
}

func loadHelperFixture(mcpTools []string) helperFixture {
	path := os.Getenv("ACP_FIXTURE_FILE")
	if path == "" {
		dir := os.Getenv("ACP_FIXTURE_DIR")
		if len(mcpTools) > 0 {
			path = filepath.Join(dir, "tool_call_turn.json")
		} else {
			path = filepath.Join(dir, "text_turn.json")
		}
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		fmt.Fprintf(os.Stderr, "read fixture %s: %v\n", path, err)
		os.Exit(11)
	}
	var fx helperFixture
	if err := json.Unmarshal(raw, &fx); err != nil {
		fmt.Fprintf(os.Stderr, "parse fixture %s: %v\n", path, err)
		os.Exit(12)
	}
	return fx
}

func writeHelperAudit(audit helperAuditRecord) {
	if p := os.Getenv("ACP_RECORD_OUT"); p != "" {
		b, _ := json.Marshal(audit)
		_ = os.WriteFile(p, b, 0o600)
	}
}

func probeUnauthMCP(url string) int {
	req, _ := http.NewRequest(http.MethodPost, url, strings.NewReader(`{"jsonrpc":"2.0","id":1,"method":"ping"}`))
	req.Header.Set("Content-Type", "application/json")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return 0
	}
	defer resp.Body.Close()
	_, _ = io.Copy(io.Discard, resp.Body)
	return resp.StatusCode
}

func listMCPTools(url, auth string) []string {
	postMCP(url, auth, `{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-03-26","capabilities":{},"clientInfo":{"name":"fixture","version":"1"}}}`)
	body := postMCP(url, auth, `{"jsonrpc":"2.0","id":2,"method":"tools/list"}`)
	var resp struct {
		Result struct {
			Tools []struct {
				Name string `json:"name"`
			} `json:"tools"`
		} `json:"result"`
	}
	_ = json.Unmarshal(body, &resp)
	names := make([]string, 0, len(resp.Result.Tools))
	for _, tool := range resp.Result.Tools {
		names = append(names, tool.Name)
	}
	return names
}

func callMCPTool(url, auth, callID, name string, args json.RawMessage) {
	params := map[string]any{
		"name":      name,
		"arguments": args,
	}
	if callID != "" {
		params["_meta"] = map[string]string{"toolCallId": callID}
	}
	payload, _ := json.Marshal(map[string]any{
		"jsonrpc": "2.0",
		"id":      3,
		"method":  "tools/call",
		"params":  params,
	})
	_ = postMCP(url, auth, string(payload))
}

func postMCP(url, auth, payload string) []byte {
	req, _ := http.NewRequest(http.MethodPost, url, strings.NewReader(payload))
	req.Header.Set("Content-Type", "application/json")
	if auth != "" {
		req.Header.Set("Authorization", auth)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return nil
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(resp.Body)
	return b
}
