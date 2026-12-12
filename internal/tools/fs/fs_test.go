// Tests for RUN-TOOLS-FS (Built-in tools: shell and files on the bot's computer).
package fs_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"strings"
	"testing"
	"time"

	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/sdk/trace/tracetest"

	"github.com/hugo-ai/hugo/internal/agent/loop"
	"github.com/hugo-ai/hugo/internal/bot/app"
	"github.com/hugo-ai/hugo/internal/bot/eventlog"
	"github.com/hugo-ai/hugo/internal/engine/registry"
	"github.com/hugo-ai/hugo/internal/telemetry"
	"github.com/hugo-ai/hugo/internal/tools/fs"
	"github.com/hugo-ai/hugo/pkg/ports"
	computerfake "github.com/hugo-ai/hugo/pkg/ports/computer/fake"
	corefakes "github.com/hugo-ai/hugo/pkg/ports/core/fakes"
)

func newTestToolContext(callID, toolName string, rawArgs string) loop.ToolContext {
	return loop.ToolContext{
		AccountID:      "acct_acme",
		BotID:          "bot_atlas",
		ConversationID: "conv_1",
		RunID:          "run_1",
		Origin:         "user",
		Call: ports.ToolCall{
			ID:        callID,
			Name:      toolName,
			Arguments: json.RawMessage(rawArgs),
		},
		Decision: ports.PolicyDecision{
			Outcome: ports.PolicyOutcomeAllow,
		},
	}
}

func TestAC1_ShellEchoHiExitZeroStdoutAndActivityPerChunk(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	clk := computerfake.NewClock(time.Date(2026, 12, 12, 12, 0, 0, 0, time.UTC))
	box := computerfake.NewBox(computerfake.WithBoxClock(clk))
	sink := fs.NewMemoryActivitySink()

	ts, err := fs.New(fs.Config{
		Box:      box,
		Activity: sink,
		Clock:    clk,
	})
	if err != nil {
		t.Fatalf("fs.New() error = %v", err)
	}

	reg := loop.NewToolRegistry()
	if err := ts.Register(reg); err != nil {
		t.Fatalf("Register() error = %v", err)
	}

	t.Run("echo hi returns exit 0, stdout hi, and one activity event per chunk", func(t *testing.T) {
		tc := newTestToolContext("call_echo_1", fs.ToolShell, `{"command":"echo hi"}`)
		toolRes, err := reg.Dispatch(ctx, tc)
		if err != nil {
			t.Fatalf("Dispatch(shell) error = %v", err)
		}
		if toolRes.IsError {
			t.Fatalf("Dispatch(shell) IsError = true, content = %q", toolRes.Content)
		}
		if !toolRes.Untrusted || toolRes.Source != "shell" {
			t.Fatalf("Dispatch(shell) Untrusted=%v Source=%q, want true/shell", toolRes.Untrusted, toolRes.Source)
		}

		var res fs.ShellResult
		if err := json.Unmarshal([]byte(toolRes.Content), &res); err != nil {
			t.Fatalf("unmarshal ShellResult: %v (content=%q)", err, toolRes.Content)
		}
		if res.ExitCode != 0 {
			t.Fatalf("ExitCode = %d, want 0", res.ExitCode)
		}
		if strings.TrimSpace(res.Stdout) != "hi" || res.Stdout != "hi\n" {
			t.Fatalf("Stdout = %q, want %q", res.Stdout, "hi\\n")
		}
		if res.TimedOut {
			t.Fatalf("TimedOut = true, want false")
		}
		if res.Cwd != fs.DefaultWorkspaceDir {
			t.Fatalf("Cwd = %q, want %q", res.Cwd, fs.DefaultWorkspaceDir)
		}

		events := sink.Events()
		if len(events) != 1 {
			t.Fatalf("len(activity events) = %d, want 1 (%+v)", len(events), events)
		}
		ev := events[0]
		if ev.Tool != fs.ToolShell || ev.Kind != fs.ActivityKindShellOutput {
			t.Fatalf("event tool/kind = %q/%q, want %q/%q", ev.Tool, ev.Kind, fs.ToolShell, fs.ActivityKindShellOutput)
		}
		if ev.Stream != ports.ExecStreamStdout || ev.ChunkIndex != 0 || ev.Data != "hi\n" {
			t.Fatalf("event stream/idx/data = %q/%d/%q, want stdout/0/%q", ev.Stream, ev.ChunkIndex, ev.Data, "hi\\n")
		}
		if ev.AccountID != "acct_acme" || ev.BotID != "bot_atlas" || ev.RunID != "run_1" || ev.CallID != "call_echo_1" {
			t.Fatalf("event IDs mismatch: %+v", ev)
		}
	})

	t.Run("multi-chunk stdout and stderr emit one activity event per chunk in order", func(t *testing.T) {
		streamSink := fs.NewMemoryActivitySink()
		streamBox := computerfake.NewBox(computerfake.WithBoxClock(clk))
		streamBox.ScriptExec(computerfake.MatchArgv("stream-demo"), computerfake.ScriptedExec{
			ExitCode: 0,
			Chunks: []ports.ExecChunk{
				{Stream: ports.ExecStreamStdout, Data: []byte("chunk-1\n")},
				{Stream: ports.ExecStreamStderr, Data: []byte("warn-2\n")},
				{Stream: ports.ExecStreamStdout, Data: []byte("chunk-3\n")},
			},
		})
		streamTS, err := fs.New(fs.Config{
			Box:      streamBox,
			Activity: streamSink,
			Clock:    clk,
		})
		if err != nil {
			t.Fatalf("fs.New() error = %v", err)
		}

		res, err := streamTS.Shell(ctx, newTestToolContext("call_stream", fs.ToolShell, `{}`), fs.ShellArgs{
			Argv: []string{"stream-demo"},
		})
		if err != nil {
			t.Fatalf("Shell() error = %v", err)
		}
		if res.ExitCode != 0 {
			t.Fatalf("ExitCode = %d, want 0", res.ExitCode)
		}
		if res.Stdout != "chunk-1\nchunk-3\n" {
			t.Fatalf("Stdout = %q, want %q", res.Stdout, "chunk-1\nchunk-3\n")
		}
		if res.Stderr != "warn-2\n" {
			t.Fatalf("Stderr = %q, want %q", res.Stderr, "warn-2\n")
		}

		events := streamSink.Events()
		if len(events) != 3 {
			t.Fatalf("len(events) = %d, want 3", len(events))
		}
		want := []struct {
			stream string
			data   string
		}{
			{ports.ExecStreamStdout, "chunk-1\n"},
			{ports.ExecStreamStderr, "warn-2\n"},
			{ports.ExecStreamStdout, "chunk-3\n"},
		}
		for i, w := range want {
			if events[i].ChunkIndex != i || events[i].Stream != w.stream || events[i].Data != w.data {
				t.Fatalf("event[%d] = (%d, %q, %q), want (%d, %q, %q)",
					i, events[i].ChunkIndex, events[i].Stream, events[i].Data, i, w.stream, w.data)
			}
		}
	})
}

func TestAC2_WriteFilePathEscapeReturnsErrorAndWritesNothing(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	box := computerfake.NewBox()
	ts, err := fs.New(fs.Config{Box: box})
	if err != nil {
		t.Fatalf("fs.New() error = %v", err)
	}
	reg := loop.NewToolRegistry()
	if err := ts.Register(reg); err != nil {
		t.Fatalf("Register() error = %v", err)
	}

	// Pre-populate a file outside the workspace (inside /home/hugo/other) and a symlink escaping workspace.
	if _, err := box.Files().Write(ctx, ports.FileWriteRequest{
		Path:          ports.BoxHomeDir + "/other/secret.txt",
		Data:          []byte("top-secret-outside-workspace"),
		CreateParents: true,
	}); err != nil {
		t.Fatalf("seed outside file: %v", err)
	}
	if err := box.AddSymlink(fs.DefaultWorkspaceDir+"/link_outside_home", "/etc/passwd"); err != nil {
		t.Fatalf("AddSymlink(outside home): %v", err)
	}
	if err := box.AddSymlink(fs.DefaultWorkspaceDir+"/link_outside_ws", ports.BoxHomeDir+"/other"); err != nil {
		t.Fatalf("AddSymlink(outside ws): %v", err)
	}
	if err := box.AddSymlink(fs.DefaultWorkspaceDir+"/dangling_outside_ws", ports.BoxHomeDir+"/other/new_pwn.txt"); err != nil {
		t.Fatalf("AddSymlink(dangling outside ws): %v", err)
	}

	escapePaths := []string{
		"../../etc/passwd",
		"../outside.txt",
		"sub/../../outside.txt",
		"/etc/passwd",
		ports.BoxHomeDir + "/other/pwn.txt",
		ports.BoxHomeDir + "/workspace-evil/pwn.txt",
		".",
		fs.DefaultWorkspaceDir,
		"bad\x00name.txt",
		`bad\name.txt`,
		"link_outside_home",
		"link_outside_ws/pwn.txt",
		"dangling_outside_ws",
	}

	for _, badPath := range escapePaths {
		t.Run("write_file rejects "+badPath, func(t *testing.T) {
			rawArgs, err := json.Marshal(fs.WriteFileArgs{
				Path:    badPath,
				Content: "malicious",
			})
			if err != nil {
				t.Fatalf("marshal args: %v", err)
			}
			tc := newTestToolContext("call_esc", fs.ToolWriteFile, string(rawArgs))
			res, dispatchErr := reg.Dispatch(ctx, tc)
			if !errors.Is(dispatchErr, ports.ErrPathEscape) {
				t.Fatalf("Dispatch(write_file %q) err = %v, want errors.Is(ports.ErrPathEscape)", badPath, dispatchErr)
			}
			if !res.IsError {
				t.Fatalf("Dispatch(write_file %q) IsError = false, want true", badPath)
			}
		})
	}

	// Verify nothing was written to /home/hugo/other or workspace.
	outsideList, err := box.Files().List(ctx, ports.FileListRequest{Path: ports.BoxHomeDir + "/other", Recursive: true})
	if err != nil {
		t.Fatalf("List(/home/hugo/other) error = %v", err)
	}
	if len(outsideList.Entries) != 1 || outsideList.Entries[0].Path != ports.BoxHomeDir+"/other/secret.txt" {
		t.Fatalf("unexpected files in /home/hugo/other: %+v", outsideList.Entries)
	}

	// Verify read_file, list_dir, and shell cwd also refuse path escape.
	if _, err := ts.ReadFile(ctx, newTestToolContext("c_r1", fs.ToolReadFile, `{}`), fs.ReadFileArgs{Path: "../../etc/passwd"}); !errors.Is(err, ports.ErrPathEscape) {
		t.Fatalf("ReadFile(../../etc/passwd) err = %v, want ErrPathEscape", err)
	}
	if _, err := ts.ReadFile(ctx, newTestToolContext("c_r2", fs.ToolReadFile, `{}`), fs.ReadFileArgs{Path: "link_outside_ws/secret.txt"}); !errors.Is(err, ports.ErrPathEscape) {
		t.Fatalf("ReadFile(link_outside_ws/secret.txt) err = %v, want ErrPathEscape", err)
	}
	if _, err := ts.ListDir(ctx, newTestToolContext("c_l1", fs.ToolListDir, `{}`), fs.ListDirArgs{Path: "../../etc"}); !errors.Is(err, ports.ErrPathEscape) {
		t.Fatalf("ListDir(../../etc) err = %v, want ErrPathEscape", err)
	}
	if _, err := ts.ListDir(ctx, newTestToolContext("c_l2", fs.ToolListDir, `{}`), fs.ListDirArgs{Path: "link_outside_ws"}); !errors.Is(err, ports.ErrPathEscape) {
		t.Fatalf("ListDir(link_outside_ws) err = %v, want ErrPathEscape", err)
	}
	if _, err := ts.Shell(ctx, newTestToolContext("c_s1", fs.ToolShell, `{}`), fs.ShellArgs{Command: "pwd", Cwd: "../../etc"}); !errors.Is(err, ports.ErrPathEscape) {
		t.Fatalf("Shell(cwd=../../etc) err = %v, want ErrPathEscape", err)
	}
	if _, err := ts.Shell(ctx, newTestToolContext("c_s2", fs.ToolShell, `{}`), fs.ShellArgs{Command: "pwd", Cwd: "link_outside_ws"}); !errors.Is(err, ports.ErrPathEscape) {
		t.Fatalf("Shell(cwd=link_outside_ws) err = %v, want ErrPathEscape", err)
	}
}

func TestAC3_TimeoutFilesWorkspaceConfinementAndObservability(t *testing.T) {
	t.Parallel()

	ctx := context.Background()

	t.Run("shell timeout via fake computer and deterministic clock", func(t *testing.T) {
		clk := computerfake.NewClock(time.Date(2026, 12, 12, 12, 0, 0, 0, time.UTC))
		box := computerfake.NewBox(computerfake.WithBoxClock(clk))
		box.ScriptExec(computerfake.MatchCommand("slow"), computerfake.ScriptedExec{
			Delay:    10 * time.Second,
			ExitCode: 0,
			Chunks:   []ports.ExecChunk{{Stream: ports.ExecStreamStdout, Data: []byte("late\n")}},
		})

		ts, err := fs.New(fs.Config{
			Box:            box,
			DefaultTimeout: 2 * time.Second,
		})
		if err != nil {
			t.Fatalf("fs.New() error = %v", err)
		}

		done := make(chan struct{})
		var (
			res fs.ShellResult
			run error
		)
		go func() {
			defer close(done)
			res, run = ts.Shell(ctx, newTestToolContext("call_to", fs.ToolShell, `{}`), fs.ShellArgs{
				Command:   "slow",
				TimeoutMs: 1500,
			})
		}()

		// Wait briefly for fake.Box to arm its deterministic timer, then advance the fake clock.
		deadline := time.Now().Add(2 * time.Second)
		for clk.PendingTimers() == 0 && time.Now().Before(deadline) {
			time.Sleep(time.Millisecond)
		}
		if clk.PendingTimers() == 0 {
			t.Fatal("expected fake.Box to schedule timeout timer")
		}
		clk.Advance(1500 * time.Millisecond)

		<-done
		if !errors.Is(run, fs.ErrTimeout) {
			t.Fatalf("Shell(slow) err = %v, want fs.ErrTimeout", run)
		}
		if !res.TimedOut || res.ExitCode != -1 {
			t.Fatalf("Shell(slow) result = %+v, want TimedOut=true ExitCode=-1", res)
		}
	})

	t.Run("shell wall-clock timeout and caller cancellation are distinct", func(t *testing.T) {
		box := &blockingExecBox{Box: computerfake.NewBox()}
		ts, err := fs.New(fs.Config{
			Box:            box,
			DefaultTimeout: 50 * time.Millisecond,
		})
		if err != nil {
			t.Fatalf("fs.New() error = %v", err)
		}

		res, err := ts.Shell(ctx, newTestToolContext("call_wall", fs.ToolShell, `{}`), fs.ShellArgs{
			Command:   "hang",
			TimeoutMs: 30,
		})
		if !errors.Is(err, fs.ErrTimeout) || !res.TimedOut || res.ExitCode != -1 {
			t.Fatalf("wall timeout got (%+v, %v), want TimedOut + fs.ErrTimeout", res, err)
		}

		cancelCtx, cancel := context.WithCancel(ctx)
		cancel()
		_, cancelErr := ts.Shell(cancelCtx, newTestToolContext("call_cancel", fs.ToolShell, `{}`), fs.ShellArgs{
			Command:   "hang",
			TimeoutMs: 5000,
		})
		if !errors.Is(cancelErr, context.Canceled) || errors.Is(cancelErr, fs.ErrTimeout) {
			t.Fatalf("cancelled shell got %v, want context.Canceled (not ErrTimeout)", cancelErr)
		}
	})

	t.Run("shell non-zero exit code, quoting, and metacharacter wrapping", func(t *testing.T) {
		box := computerfake.NewBox()
		box.ScriptExec(computerfake.MatchArgv("sh", "-c", "echo hi | tr a-z A-Z"), computerfake.ScriptedExec{
			ExitCode: 0,
			Chunks:   []ports.ExecChunk{{Stream: ports.ExecStreamStdout, Data: []byte("HI\n")}},
		})
		ts, err := fs.New(fs.Config{Box: box})
		if err != nil {
			t.Fatalf("fs.New() error = %v", err)
		}
		reg := loop.NewToolRegistry()
		if err := ts.Register(reg); err != nil {
			t.Fatalf("Register() error = %v", err)
		}

		// Non-zero exit code sets IsError=true on ToolResult with exit_code=1.
		falseRes, falseErr := reg.Dispatch(ctx, newTestToolContext("c_false", fs.ToolShell, `{"cmd":"false"}`))
		if falseErr != nil {
			t.Fatalf("Dispatch(false) err = %v, want nil", falseErr)
		}
		if !falseRes.IsError {
			t.Fatalf("Dispatch(false) IsError = false, want true")
		}
		var parsedFalse fs.ShellResult
		if err := json.Unmarshal([]byte(falseRes.Content), &parsedFalse); err != nil {
			t.Fatalf("unmarshal false result: %v", err)
		}
		if parsedFalse.ExitCode != 1 {
			t.Fatalf("false ExitCode = %d, want 1", parsedFalse.ExitCode)
		}

		// Quoted arguments tokenize directly without invoking sh.
		quoteRes, err := ts.Shell(ctx, newTestToolContext("c_quote", fs.ToolShell, `{}`), fs.ShellArgs{
			Command: `echo "hello world"`,
		})
		if err != nil || quoteRes.ExitCode != 0 || quoteRes.Stdout != "hello world\n" {
			t.Fatalf("quoted echo got (%+v, %v), want stdout 'hello world\\n'", quoteRes, err)
		}

		// Shell pipeline wraps in `sh -c`.
		pipeRes, err := ts.Shell(ctx, newTestToolContext("c_pipe", fs.ToolShell, `{}`), fs.ShellArgs{
			Command: "echo hi | tr a-z A-Z",
		})
		if err != nil || pipeRes.ExitCode != 0 || pipeRes.Stdout != "HI\n" {
			t.Fatalf("pipeline got (%+v, %v), want stdout 'HI\\n'", pipeRes, err)
		}
	})

	t.Run("read_file, write_file, list_dir happy paths and untrusted markers", func(t *testing.T) {
		box := computerfake.NewBox()
		ts, err := fs.New(fs.Config{Box: box})
		if err != nil {
			t.Fatalf("fs.New() error = %v", err)
		}
		reg := loop.NewToolRegistry()
		if err := ts.Register(reg); err != nil {
			t.Fatalf("Register() error = %v", err)
		}

		// Fresh workspace list_dir returns empty entries instead of not found.
		emptyRes, err := ts.ListDir(ctx, newTestToolContext("c_l0", fs.ToolListDir, `{}`), fs.ListDirArgs{})
		if err != nil {
			t.Fatalf("ListDir(empty) error = %v", err)
		}
		if emptyRes.Path != fs.DefaultWorkspaceDir || len(emptyRes.Entries) != 0 {
			t.Fatalf("ListDir(empty) = %+v, want empty at %q", emptyRes, fs.DefaultWorkspaceDir)
		}

		// Write nested file via handler.
		writeTR, err := reg.Dispatch(ctx, newTestToolContext("c_w1", fs.ToolWriteFile, `{"path":"docs/hello.txt","content":"hello hugo"}`))
		if err != nil || writeTR.IsError {
			t.Fatalf("Dispatch(write_file) = (%+v, %v)", writeTR, err)
		}
		var wRes fs.WriteFileResult
		if err := json.Unmarshal([]byte(writeTR.Content), &wRes); err != nil {
			t.Fatalf("unmarshal WriteFileResult: %v", err)
		}
		wantPath := fs.DefaultWorkspaceDir + "/docs/hello.txt"
		if wRes.Path != wantPath || wRes.BytesWritten != int64(len("hello hugo")) {
			t.Fatalf("WriteFileResult = %+v, want path=%q bytes=%d", wRes, wantPath, len("hello hugo"))
		}

		// Read full file and sliced offset/limit via handler; verify Untrusted=true, Source="file".
		readTR, err := reg.Dispatch(ctx, newTestToolContext("c_r1", fs.ToolReadFile, `{"path":"docs/hello.txt","offset":6,"limit":4}`))
		if err != nil || readTR.IsError {
			t.Fatalf("Dispatch(read_file) = (%+v, %v)", readTR, err)
		}
		if !readTR.Untrusted || readTR.Source != "file" {
			t.Fatalf("read_file Untrusted=%v Source=%q, want true/file", readTR.Untrusted, readTR.Source)
		}
		var rRes fs.ReadFileResult
		if err := json.Unmarshal([]byte(readTR.Content), &rRes); err != nil {
			t.Fatalf("unmarshal ReadFileResult: %v", err)
		}
		if rRes.Path != wantPath || rRes.Content != "hugo" || rRes.Size != 10 || !rRes.EOF {
			t.Fatalf("ReadFileResult = %+v, want content=hugo size=10 eof=true", rRes)
		}

		// Also accept workspace-absolute path for read_file.
		absRes, err := ts.ReadFile(ctx, newTestToolContext("c_r2", fs.ToolReadFile, `{}`), fs.ReadFileArgs{Path: wantPath})
		if err != nil || absRes.Content != "hello hugo" {
			t.Fatalf("ReadFile(abs) = (%+v, %v)", absRes, err)
		}

		// Recursive list_dir includes nested file and marks Untrusted=true, Source="file".
		listTR, err := reg.Dispatch(ctx, newTestToolContext("c_l1", fs.ToolListDir, `{"recursive":true}`))
		if err != nil || listTR.IsError {
			t.Fatalf("Dispatch(list_dir) = (%+v, %v)", listTR, err)
		}
		if !listTR.Untrusted || listTR.Source != "file" {
			t.Fatalf("list_dir Untrusted=%v Source=%q, want true/file", listTR.Untrusted, listTR.Source)
		}
		var lRes fs.ListDirResult
		if err := json.Unmarshal([]byte(listTR.Content), &lRes); err != nil {
			t.Fatalf("unmarshal ListDirResult: %v", err)
		}
		foundFile := false
		for _, e := range lRes.Entries {
			if e.Path == wantPath && !e.IsDir {
				foundFile = true
			}
		}
		if !foundFile {
			t.Fatalf("ListDir recursive entries %+v missing %q", lRes.Entries, wantPath)
		}
	})

	t.Run("BusActivitySink, secret redaction, OTel spans, and structured run.run_tools_fs logs", func(t *testing.T) {
		bus := corefakes.NewMemoryBus(ports.RealClock{})
		sub, err := bus.Subscribe(ctx, "activity.bot_atlas")
		if err != nil {
			t.Fatalf("bus.Subscribe() error = %v", err)
		}
		defer func() { _ = sub.Unsubscribe() }()

		spanExp := tracetest.NewInMemoryExporter()
		tp := sdktrace.NewTracerProvider(sdktrace.WithSyncer(spanExp))
		defer func() { _ = tp.Shutdown(ctx) }()

		var logBuf bytes.Buffer
		logger := telemetry.NewLogger("hugod", telemetry.WithLogOutput(&logBuf), telemetry.WithDisableOTelLogBridge())

		secretToken := "sk-live-supersecretvalue123456"
		cookieVal := "session_id=topsecretcookie999"
		vkVal := "vk_secret_987654321"
		box := computerfake.NewBox()
		box.ScriptExec(computerfake.MatchCommand("leak"), computerfake.ScriptedExec{
			ExitCode: 0,
			Chunks: []ports.ExecChunk{
				{Stream: ports.ExecStreamStdout, Data: []byte("token=" + secretToken + "\nCookie: " + cookieVal + "\nx-bf-vk: " + vkVal + "\n")},
			},
		})

		ts, err := fs.New(fs.Config{
			Box:      box,
			Activity: fs.NewBusActivitySink(bus, ""),
			Telemetry: &telemetry.Providers{
				TracerProvider: tp,
				Logger:         logger,
			},
		})
		if err != nil {
			t.Fatalf("fs.New() error = %v", err)
		}

		tc := newTestToolContext("c_sec", fs.ToolShell, `{}`)
		res, err := ts.Shell(ctx, tc, fs.ShellArgs{Command: "leak"})
		if err != nil {
			t.Fatalf("Shell(leak) error = %v", err)
		}
		for _, leaked := range []string{secretToken, cookieVal, vkVal} {
			if strings.Contains(res.Stdout, leaked) {
				t.Fatalf("ShellResult.Stdout leaked %q: %q", leaked, res.Stdout)
			}
		}
		if !strings.Contains(res.Stdout, telemetry.RedactedPlaceholder) {
			t.Fatalf("ShellResult.Stdout missing redaction placeholder: %q", res.Stdout)
		}

		select {
		case msg := <-sub.Messages():
			if strings.Contains(string(msg.Payload), secretToken) {
				t.Fatalf("BusActivitySink payload leaked secret: %s", string(msg.Payload))
			}
			var ev fs.ActivityEvent
			if err := json.Unmarshal(msg.Payload, &ev); err != nil {
				t.Fatalf("unmarshal bus activity event: %v", err)
			}
			if ev.Tool != fs.ToolShell || ev.Kind != fs.ActivityKindShellOutput || ev.ChunkIndex != 0 {
				t.Fatalf("unexpected bus activity event: %+v", ev)
			}
		case <-time.After(time.Second):
			t.Fatal("timed out waiting for BusActivitySink message")
		}

		// Verify read_file also redacts secrets.
		if _, err := ts.WriteFile(ctx, tc, fs.WriteFileArgs{
			Path:    "cfg.env",
			Content: "API_KEY=" + secretToken + "\n",
		}); err != nil {
			t.Fatalf("WriteFile(cfg.env) error = %v", err)
		}
		readRes, err := ts.ReadFile(ctx, tc, fs.ReadFileArgs{Path: "cfg.env"})
		if err != nil {
			t.Fatalf("ReadFile(cfg.env) error = %v", err)
		}
		if strings.Contains(readRes.Content, secretToken) {
			t.Fatalf("ReadFile.Content leaked secret: %q", readRes.Content)
		}

		// Verify OTel spans and run.run_tools_fs logs never leak secrets or content.
		spans := spanExp.GetSpans()
		if len(spans) < 3 {
			t.Fatalf("expected >= 3 spans (shell, write_file, read_file), got %d", len(spans))
		}
		logs := logBuf.String()
		if !strings.Contains(logs, fs.EventRunToolsFS) {
			t.Fatalf("logs missing %q: %s", fs.EventRunToolsFS, logs)
		}
		if strings.Contains(logs, secretToken) {
			t.Fatalf("logs leaked secret token: %s", logs)
		}
	})

	t.Run("end-to-end integration with loop.Runner and policy gate", func(t *testing.T) {
		st, err := app.OpenSQLiteStore(ctx, ":memory:", nil)
		if err != nil {
			t.Fatalf("app.OpenSQLiteStore() error = %v", err)
		}
		defer func() { _ = st.Close() }()

		evLog, err := eventlog.New(ctx, st.DB(), eventlog.Config{
			DeviceID: "dev_1",
			Logger:   slog.New(slog.NewJSONHandler(io.Discard, nil)),
		})
		if err != nil {
			t.Fatalf("eventlog.New() error = %v", err)
		}
		defer func() { _ = evLog.Close() }()

		box := computerfake.NewBox()
		actSink := fs.NewMemoryActivitySink()
		ts, err := fs.New(fs.Config{
			Box:      box,
			Activity: actSink,
		})
		if err != nil {
			t.Fatalf("fs.New() error = %v", err)
		}

		toolReg := loop.NewToolRegistry()
		if err := ts.Register(toolReg); err != nil {
			t.Fatalf("Register() error = %v", err)
		}

		driver := &scriptedLoopDriver{
			turns: []ports.Message{
				{
					Role: ports.RoleAssistant,
					Blocks: []ports.ContentBlock{
						{
							Kind: ports.BlockKindToolCall,
							ToolCall: &ports.ToolCall{
								ID:        "tc_1",
								Name:      fs.ToolShell,
								Arguments: json.RawMessage(`{"command":"echo hi"}`),
							},
						},
					},
					StopReason: ports.StopReasonToolUse,
				},
				{
					Role:       ports.RoleAssistant,
					Blocks:     []ports.ContentBlock{{Kind: ports.BlockKindText, Text: "Done: hi"}},
					StopReason: ports.StopReasonEndTurn,
				},
			},
		}

		runner, err := loop.NewRunner(loop.RunnerConfig{
			Events:    evLog,
			Tools:     toolReg,
			Policy:    ports.AllowAllPolicy{},
			Approvals: ports.AllowAllApprovals{},
			Audit:     loop.NewMemoryAuditRecorder(),
			DriverResolver: func(_ context.Context, _ registry.ModelRoles, _ registry.RoleName) (ports.Driver, registry.ResolvedRole, error) {
				return driver, registry.ResolvedRole{Ref: registry.ModelRef{Engine: "fake", Model: "fake-1"}}, nil
			},
		})
		if err != nil {
			t.Fatalf("loop.NewRunner() error = %v", err)
		}

		runCtx := ports.WithAccount(ctx, "acct_acme")
		runRes, err := runner.Execute(runCtx, &loop.Run{
			ID:             "run_e2e_fs",
			AccountID:      "acct_acme",
			BotID:          "bot_atlas",
			ConversationID: "conv_fs",
			Origin:         "user",
			PolicyMode:     ports.PolicyModeFull,
			Models:         registry.ModelRoles{Main: registry.ModelRef{Engine: "fake", Model: "fake-1"}},
			History: []ports.Message{
				{Role: ports.RoleUser, Blocks: []ports.ContentBlock{{Kind: ports.BlockKindText, Text: "run echo hi"}}},
			},
		})
		if err != nil {
			t.Fatalf("Runner.Execute() error = %v", err)
		}
		if runRes.Status != loop.StatusDone {
			t.Fatalf("RunResult.Status = %q, want done", runRes.Status)
		}
		if len(actSink.Events()) != 1 || actSink.Events()[0].Data != "hi\n" {
			t.Fatalf("activity events = %+v, want 1 chunk 'hi\\n'", actSink.Events())
		}
		if len(driver.seenRequests) != 2 {
			t.Fatalf("driver saw %d requests, want 2", len(driver.seenRequests))
		}
	})

	t.Run("validation, truncation, and atomic Register rollback", func(t *testing.T) {
		if _, err := fs.New(fs.Config{}); !errors.Is(err, fs.ErrNilBox) {
			t.Fatalf("New(nil box) err = %v, want ErrNilBox", err)
		}
		box := computerfake.NewBox()
		if _, err := fs.New(fs.Config{Box: box, WorkspaceDir: "/etc"}); !errors.Is(err, ports.ErrPathEscape) {
			t.Fatalf("New(/etc workspace) err = %v, want ErrPathEscape", err)
		}

		// MaxOutputBytes truncation preserves UTF-8 boundaries.
		box.ScriptExec(computerfake.MatchCommand("big"), computerfake.ScriptedExec{
			ExitCode: 0,
			Chunks:   []ports.ExecChunk{{Stream: ports.ExecStreamStdout, Data: []byte("hello world 🚀 extra")}},
		})
		truncTS, err := fs.New(fs.Config{Box: box, MaxOutputBytes: 14})
		if err != nil {
			t.Fatalf("fs.New(trunc) error = %v", err)
		}
		truncRes, err := truncTS.Shell(ctx, newTestToolContext("c_big", fs.ToolShell, `{}`), fs.ShellArgs{Command: "big"})
		if err != nil {
			t.Fatalf("Shell(big) error = %v", err)
		}
		if !truncRes.Truncated || len(truncRes.Stdout) > 14 {
			t.Fatalf("Shell(big) = %+v, want Truncated=true and len<=14", truncRes)
		}

		// Atomic rollback when one tool name conflicts in ToolRegistry.
		reg := loop.NewToolRegistry()
		if err := reg.Register(fs.ToolListDir, func(context.Context, loop.ToolContext) (loop.ToolResult, error) {
			return loop.ToolResult{}, nil
		}, nil); err != nil {
			t.Fatalf("pre-register list_dir: %v", err)
		}
		if err := truncTS.Register(reg); !errors.Is(err, ports.ErrConflict) {
			t.Fatalf("Register(conflict) err = %v, want ErrConflict", err)
		}
		if _, exists := reg.Lookup(fs.ToolShell); exists {
			t.Fatal("expected atomic rollback to unregister shell after Register conflict")
		}
	})
}

type blockingExecBox struct {
	*computerfake.Box
}

func (b *blockingExecBox) Exec(ctx context.Context, _ ports.ExecRequest, out chan<- ports.ExecChunk) (*ports.ExecResult, error) {
	if out != nil {
		defer close(out)
	}
	<-ctx.Done()
	return nil, ctx.Err()
}

type scriptedLoopDriver struct {
	turns        []ports.Message
	idx          int
	seenRequests []ports.TurnRequest
}

func (d *scriptedLoopDriver) Kind() ports.Kind { return ports.KindAPI }

func (d *scriptedLoopDriver) Describe() ports.EngineDescriptor {
	return ports.EngineDescriptor{ID: "fake", DisplayName: "Fake", Kind: ports.KindAPI}
}

func (d *scriptedLoopDriver) Models(_ context.Context) ([]ports.ModelInfo, error) {
	return []ports.ModelInfo{{ID: "fake-1", DisplayName: "Fake 1", ToolCalls: true}}, nil
}

func (d *scriptedLoopDriver) Stream(_ context.Context, req ports.TurnRequest, out chan<- ports.Delta) (*ports.Message, error) {
	if out != nil {
		defer close(out)
	}
	d.seenRequests = append(d.seenRequests, req)
	msg := d.turns[d.idx]
	d.idx++
	return &msg, nil
}
