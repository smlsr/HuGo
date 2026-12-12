//go:build unix

package exec_test

import (
	"bytes"
	"context"
	"errors"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	boxexec "github.com/hugo-ai/hugo/internal/box/exec"
	"github.com/hugo-ai/hugo/internal/boxproto"
	"github.com/hugo-ai/hugo/pkg/ports"
)

func startBoxExecRPC(t *testing.T, cfg boxexec.Config) (*boxproto.Client, string) {
	t.Helper()
	if cfg.HomeDir == "" {
		cfg.HomeDir = t.TempDir()
	}
	svc, err := boxexec.New(cfg)
	if err != nil {
		t.Fatalf("boxexec.New: %v", err)
	}

	const token = "box_tok_exec_test_991122"
	srv, err := boxproto.NewServer(boxproto.ServerConfig{
		Token:   token,
		HomeDir: cfg.HomeDir,
	})
	if err != nil {
		t.Fatalf("boxproto.NewServer: %v", err)
	}
	svc.Register(srv)

	ts := httptest.NewServer(srv.Handler())
	t.Cleanup(func() {
		ts.Close()
		_ = srv.Close()
	})

	client, err := boxproto.Dial(context.Background(), boxproto.ClientConfig{
		ComputerID: "test-box-exec",
		Endpoint:   ports.Endpoint{URL: ts.URL},
		Token:      token,
	})
	if err != nil {
		t.Fatalf("boxproto.Dial: %v", err)
	}
	t.Cleanup(func() {
		_ = client.Close()
	})
	return client, cfg.HomeDir
}

// TestExec_AC1_StreamChunksAndExitZero verifies AC-1:
// Given `sleep 1; echo done`, when executed, then chunks stream and the exit code is 0.
func TestExec_AC1_StreamChunksAndExitZero(t *testing.T) {
	client, _ := startBoxExecRPC(t, boxexec.Config{})

	out := make(chan ports.ExecChunk, 32)
	var (
		mu       sync.Mutex
		chunks   []ports.ExecChunk
		stdout   bytes.Buffer
		stderr   bytes.Buffer
		firstAt  time.Time
		secondAt time.Time
	)

	consumeDone := make(chan struct{})
	go func() {
		defer close(consumeDone)
		for ch := range out {
			mu.Lock()
			chunks = append(chunks, ch)
			if ch.Stream == ports.ExecStreamStderr {
				stderr.Write(ch.Data)
			} else {
				stdout.Write(ch.Data)
			}
			if firstAt.IsZero() && strings.Contains(stdout.String(), "start") {
				firstAt = time.Now()
			}
			if secondAt.IsZero() && strings.Contains(stdout.String(), "done") {
				secondAt = time.Now()
			}
			mu.Unlock()
		}
	}()

	// Emit a chunk before sleeping 1s and then `echo done` to prove incremental streaming
	// while exercising the exact `sleep 1; echo done` AC-1 scenario.
	res, err := client.Exec(context.Background(), ports.ExecRequest{
		Argv:      []string{"sh", "-c", "printf start; sleep 1; echo done"},
		TimeoutMs: 10_000,
	}, out)
	<-consumeDone
	if err != nil {
		t.Fatalf("client.Exec: %v", err)
	}
	if res == nil {
		t.Fatal("client.Exec returned nil result")
	}
	if res.ExitCode != 0 {
		t.Fatalf("ExitCode = %d, want 0", res.ExitCode)
	}
	if res.TimedOut {
		t.Fatalf("TimedOut = true, want false")
	}
	if res.Truncated {
		t.Fatalf("Truncated = true, want false")
	}

	mu.Lock()
	defer mu.Unlock()
	if len(chunks) < 2 {
		t.Fatalf("received %d chunk(s), want >= 2 streamed chunks (stdout=%q)", len(chunks), stdout.String())
	}
	if got := stdout.String(); got != "startdone\n" {
		t.Fatalf("stdout = %q, want %q", got, "startdone\n")
	}
	if stderr.Len() != 0 {
		t.Fatalf("stderr = %q, want empty", stderr.String())
	}
	if firstAt.IsZero() || secondAt.IsZero() {
		t.Fatalf("expected both chunks to arrive: firstAt=%v secondAt=%v", firstAt, secondAt)
	}
	if gap := secondAt.Sub(firstAt); gap < 500*time.Millisecond {
		t.Fatalf("chunks did not stream incrementally across sleep 1 (gap=%v)", gap)
	}
}

// TestExec_AC2_TimeoutKillsProcessGroup verifies AC-2:
// Given a 1 s timeout on `sleep 60`, when it expires, then the whole process group is gone and `timed_out` is true.
func TestExec_AC2_TimeoutKillsProcessGroup(t *testing.T) {
	client, _ := startBoxExecRPC(t, boxexec.Config{})

	out := make(chan ports.ExecChunk, 32)
	var stdout bytes.Buffer
	consumeDone := make(chan struct{})
	go func() {
		defer close(consumeDone)
		for ch := range out {
			if ch.Stream == ports.ExecStreamStdout {
				stdout.Write(ch.Data)
			}
		}
	}()

	start := time.Now()
	// Spawn a background `sleep 60` child in the same process group, print shell PID
	// and child PID, then wait so both remain alive until the 1 s timeout kills the group.
	res, err := client.Exec(context.Background(), ports.ExecRequest{
		Argv:      []string{"sh", "-c", "sleep 60 & child=$!; printf '%d %d\\n' $$ $child; wait"},
		TimeoutMs: 1000,
	}, out)
	<-consumeDone
	elapsed := time.Since(start)

	if err != nil {
		t.Fatalf("client.Exec: %v", err)
	}
	if res == nil {
		t.Fatal("client.Exec returned nil result")
	}
	if !res.TimedOut {
		t.Fatalf("TimedOut = false, want true (exit_code=%d)", res.ExitCode)
	}
	if elapsed > 8*time.Second {
		t.Fatalf("Exec took %v, expected termination shortly after 1s timeout", elapsed)
	}

	fields := strings.Fields(stdout.String())
	if len(fields) < 2 {
		t.Fatalf("expected shell and child PIDs in stdout, got %q", stdout.String())
	}
	pgid, err := strconv.Atoi(fields[0])
	if err != nil || pgid <= 0 {
		t.Fatalf("invalid shell pgid %q: %v", fields[0], err)
	}
	childPID, err := strconv.Atoi(fields[1])
	if err != nil || childPID <= 0 {
		t.Fatalf("invalid child pid %q: %v", fields[1], err)
	}

	// Verify both the entire process group and the spawned child are gone.
	assertProcessGone(t, -pgid, "process group")
	assertProcessGone(t, childPID, "child sleep 60")
}

func assertProcessGone(t *testing.T, target int, label string) {
	t.Helper()
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		err := syscall.Kill(target, 0)
		if errors.Is(err, syscall.ESRCH) {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("%s (target=%d) is still alive after timeout kill", label, target)
}

// TestExec_AC3_FeaturesAndConstraints verifies AC-3 along with all Exec RPC
// deliverables: stderr streaming, cwd confinement, env merge & secret stripping,
// stdin forwarding, non-zero exit code, cancel process-group kill, and 10 MB output cap.
func TestExec_AC3_FeaturesAndConstraints(t *testing.T) {
	t.Run("stdout_stderr_env_cwd_stdin_and_nonzero_exit", func(t *testing.T) {
		home := t.TempDir()
		workDir := filepath.Join(home, "workspace")
		if err := os.MkdirAll(workDir, 0o755); err != nil {
			t.Fatalf("mkdir workspace: %v", err)
		}

		client, _ := startBoxExecRPC(t, boxexec.Config{
			HomeDir: home,
			BaseEnv: []string{
				"PATH=" + os.Getenv("PATH"),
				"HUGO_BOX_TOKEN=super_secret_box_token_must_not_leak",
				"HUGO_COMPANION_LINK=super_secret_link_must_not_leak",
				"BASE_VAR=from_base",
			},
		})

		out := make(chan ports.ExecChunk, 32)
		var stdout, stderr bytes.Buffer
		done := make(chan struct{})
		go func() {
			defer close(done)
			for ch := range out {
				if ch.Stream == ports.ExecStreamStderr {
					stderr.Write(ch.Data)
				} else {
					stdout.Write(ch.Data)
				}
			}
		}()

		res, err := client.Exec(context.Background(), ports.ExecRequest{
			Argv: []string{
				"sh", "-c",
				`pwd; printf 'stdin=%s\n' "$(cat)"; printf 'env=%s:%s:%s:%s\n' "$BASE_VAR" "$CUSTOM_VAR" "${HUGO_BOX_TOKEN:-unset}" "${HUGO_COMPANION_LINK:-unset}"; printf 'err-line\n' >&2; exit 7`,
			},
			Cwd:   "workspace",
			Env:   map[string]string{"CUSTOM_VAR": "custom_val", "BASE_VAR": "overridden"},
			Stdin: []byte("hello-stdin"),
		}, out)
		<-done
		if err != nil {
			t.Fatalf("client.Exec: %v", err)
		}
		if res.ExitCode != 7 {
			t.Fatalf("ExitCode = %d, want 7", res.ExitCode)
		}
		if res.TimedOut {
			t.Fatalf("TimedOut = true, want false")
		}

		realWorkDir, err := filepath.EvalSymlinks(workDir)
		if err != nil {
			realWorkDir = workDir
		}
		gotOut := stdout.String()
		if !strings.Contains(gotOut, realWorkDir+"\n") {
			t.Fatalf("stdout missing resolved cwd %q: %q", realWorkDir, gotOut)
		}
		if !strings.Contains(gotOut, "stdin=hello-stdin\n") {
			t.Fatalf("stdout missing stdin echo: %q", gotOut)
		}
		if !strings.Contains(gotOut, "env=overridden:custom_val:unset:unset\n") {
			t.Fatalf("stdout env mismatch (token leak or merge bug): %q", gotOut)
		}
		if strings.Contains(gotOut, "super_secret") {
			t.Fatalf("stdout leaked daemon secret: %q", gotOut)
		}
		if gotErr := stderr.String(); gotErr != "err-line\n" {
			t.Fatalf("stderr = %q, want %q", gotErr, "err-line\n")
		}
	})

	t.Run("cwd_path_escape_and_symlink_escape_rejected", func(t *testing.T) {
		home := t.TempDir()
		outside := t.TempDir()
		escapeLink := filepath.Join(home, "escape-link")
		if err := os.Symlink(outside, escapeLink); err != nil {
			t.Fatalf("symlink: %v", err)
		}
		regularFile := filepath.Join(home, "not-a-dir.txt")
		if err := os.WriteFile(regularFile, []byte("x"), 0o644); err != nil {
			t.Fatalf("write file: %v", err)
		}

		client, _ := startBoxExecRPC(t, boxexec.Config{HomeDir: home})

		for _, tc := range []struct {
			name    string
			cwd     string
			wantErr error
		}{
			{name: "dotdot_escape", cwd: "../../etc", wantErr: ports.ErrPathEscape},
			{name: "absolute_escape", cwd: outside, wantErr: ports.ErrPathEscape},
			{name: "symlink_escape", cwd: "escape-link", wantErr: ports.ErrPathEscape},
			{name: "file_not_dir", cwd: "not-a-dir.txt", wantErr: ports.ErrBoxNotDir},
		} {
			t.Run(tc.name, func(t *testing.T) {
				_, err := client.Exec(context.Background(), ports.ExecRequest{
					Argv: []string{"echo", "nope"},
					Cwd:  tc.cwd,
				}, nil)
				if !errors.Is(err, tc.wantErr) {
					t.Fatalf("cwd=%q err=%v, want %v", tc.cwd, err, tc.wantErr)
				}
			})
		}
	})

	t.Run("invalid_request_rejected", func(t *testing.T) {
		client, _ := startBoxExecRPC(t, boxexec.Config{})

		for _, tc := range []struct {
			name string
			req  ports.ExecRequest
		}{
			{name: "empty_argv", req: ports.ExecRequest{}},
			{name: "blank_argv0", req: ports.ExecRequest{Argv: []string{"   "}}},
			{name: "negative_timeout", req: ports.ExecRequest{Argv: []string{"echo", "hi"}, TimeoutMs: -5}},
			{name: "invalid_env_key", req: ports.ExecRequest{Argv: []string{"echo", "hi"}, Env: map[string]string{"BAD=KEY": "1"}}},
		} {
			t.Run(tc.name, func(t *testing.T) {
				_, err := client.Exec(context.Background(), tc.req, nil)
				if !errors.Is(err, ports.ErrInvalidInput) {
					t.Fatalf("req=%+v err=%v, want %v", tc.req, err, ports.ErrInvalidInput)
				}
			})
		}
	})

	t.Run("cancel_kills_process_group", func(t *testing.T) {
		home := t.TempDir()
		svc, err := boxexec.New(boxexec.Config{HomeDir: home})
		if err != nil {
			t.Fatalf("boxexec.New: %v", err)
		}

		ctx, cancel := context.WithCancel(context.Background())
		out := make(chan ports.ExecChunk, 32)
		pidCh := make(chan [2]int, 1)

		go func() {
			var buf bytes.Buffer
			sent := false
			for ch := range out {
				if ch.Stream == ports.ExecStreamStdout {
					buf.Write(ch.Data)
					if !sent && strings.Contains(buf.String(), "\n") {
						fields := strings.Fields(buf.String())
						if len(fields) >= 2 {
							p1, _ := strconv.Atoi(fields[0])
							p2, _ := strconv.Atoi(fields[1])
							pidCh <- [2]int{p1, p2}
							sent = true
						}
					}
				}
			}
		}()

		errCh := make(chan error, 1)
		go func() {
			_, execErr := svc.Exec(ctx, ports.ExecRequest{
				Argv:      []string{"sh", "-c", "sleep 60 & child=$!; printf '%d %d\\n' $$ $child; wait"},
				TimeoutMs: 30_000,
			}, out)
			errCh <- execErr
		}()

		var pids [2]int
		select {
		case pids = <-pidCh:
		case <-time.After(5 * time.Second):
			cancel()
			t.Fatal("timed out waiting for shell/child PIDs")
		}

		cancel()

		select {
		case execErr := <-errCh:
			if !errors.Is(execErr, context.Canceled) {
				t.Fatalf("Exec err = %v, want context.Canceled", execErr)
			}
		case <-time.After(5 * time.Second):
			t.Fatal("Exec did not return promptly after context cancel")
		}

		assertProcessGone(t, -pids[0], "canceled process group")
		assertProcessGone(t, pids[1], "canceled child sleep 60")
	})

	t.Run("output_cap_10mb", func(t *testing.T) {
		home := t.TempDir()
		svc, err := boxexec.New(boxexec.Config{HomeDir: home})
		if err != nil {
			t.Fatalf("boxexec.New: %v", err)
		}

		out := make(chan ports.ExecChunk, 64)
		var totalBytes int
		done := make(chan struct{})
		go func() {
			defer close(done)
			for ch := range out {
				totalBytes += len(ch.Data)
			}
		}()

		// Produce 11 MiB (> 10 MB ports.ExecMaxOutputBytes) rapidly from /dev/zero.
		res, err := svc.Exec(context.Background(), ports.ExecRequest{
			Argv:      []string{"head", "-c", strconv.Itoa(ports.ExecMaxOutputBytes + 1024*1024), "/dev/zero"},
			TimeoutMs: 15_000,
		}, out)
		<-done
		if err != nil {
			t.Fatalf("svc.Exec: %v", err)
		}
		if res.ExitCode != 0 {
			t.Fatalf("ExitCode = %d, want 0", res.ExitCode)
		}
		if !res.Truncated {
			t.Fatalf("Truncated = false, want true when output exceeds 10 MB")
		}
		if totalBytes != ports.ExecMaxOutputBytes {
			t.Fatalf("total streamed bytes = %d, want exact cap %d", totalBytes, ports.ExecMaxOutputBytes)
		}
	})
}
