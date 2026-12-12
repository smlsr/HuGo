package computerctl

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"sync/atomic"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/hugo-ai/hugo/internal/store/computers"
	"github.com/hugo-ai/hugo/pkg/ports"
	computerfake "github.com/hugo-ai/hugo/pkg/ports/computer/fake"
	corefakes "github.com/hugo-ai/hugo/pkg/ports/core/fakes"
)

func TestScrubSecretTextAndSanitizeAuditTarget(t *testing.T) {
	t.Run("redacts_quoted_flags_headers_tokens_and_url_userinfo", func(t *testing.T) {
		inputs := []struct {
			name   string
			in     string
			secret []string
		}{
			{
				name:   "double_quoted_auth_header",
				in:     `curl -H "Authorization: Bearer my super secret token" https://api.example.com`,
				secret: []string{"my super secret token"},
			},
			{
				name:   "single_quoted_auth_header",
				in:     `curl -H 'Authorization: Basic dXNlcjpzZWNyZXQ=' https://api.example.com`,
				secret: []string{"dXNlcjpzZWNyZXQ="},
			},
			{
				name:   "double_and_single_quoted_flags",
				in:     `tool --token="double secret val" --password 'single secret val' --api-key=plainKey123`,
				secret: []string{"double secret val", "single secret val", "plainKey123"},
			},
			{
				name:   "provider_tokens_and_url_userinfo",
				in:     `git clone https://alice:s3cr3tPass@git.example.com/r.git && echo hugo_live_987654 ghs_AbCdEfGhIjKlMnOpQrSt ghp_1234567890abcdef sk-proj-secret123456`,
				secret: []string{"s3cr3tPass", "hugo_live_987654", "ghs_AbCdEfGhIjKlMnOpQrSt", "ghp_1234567890abcdef", "sk-proj-secret123456"},
			},
			{
				name:   "whole_quoted_x_api_key_header",
				in:     `curl -H "X-API-Key: top secret key 999" https://api.example.com`,
				secret: []string{"top secret key 999"},
			},
		}
		for _, tc := range inputs {
			t.Run(tc.name, func(t *testing.T) {
				got := scrubSecretText(tc.in)
				for _, sec := range tc.secret {
					if strings.Contains(got, sec) {
						t.Fatalf("scrubSecretText(%q) leaked %q -> %q", tc.in, sec, got)
					}
				}
			})
		}
	})

	t.Run("sanitizeAuditTarget_utf8_boundary_and_secret_scrub", func(t *testing.T) {
		// Build a long multi-byte UTF-8 path containing a secret token.
		prefix := "computer:01J00000000000000000000102/file:hugo_secret_abc123/"
		multiByte := strings.Repeat("日本語ファイル_", 40)
		out := sanitizeAuditTarget(prefix + multiByte)
		if !utf8.ValidString(out) {
			t.Fatalf("sanitizeAuditTarget produced invalid UTF-8: %x", []byte(out))
		}
		if len(out) > maxAuditTargetLen {
			t.Fatalf("len(out) = %d > maxAuditTargetLen (%d)", len(out), maxAuditTargetLen)
		}
		if strings.Contains(out, "hugo_secret_abc123") {
			t.Fatalf("sanitizeAuditTarget leaked secret token: %q", out)
		}

		// Invalid raw UTF-8 bytes are cleaned cleanly.
		rawInvalid := "computer:abc/\xff\xfe" + strings.Repeat("é", 100)
		out2 := sanitizeAuditTarget(rawInvalid)
		if !utf8.ValidString(out2) || len(out2) > maxAuditTargetLen {
			t.Fatalf("sanitizeAuditTarget invalid output: valid=%v len=%d", utf8.ValidString(out2), len(out2))
		}
	})
}

func TestNilAuditFailsClosed(t *testing.T) {
	var nilWriter *AuditChainWriter
	if _, err := nilWriter.AppendAudit(context.Background(), AuditEvent{AccountID: "01J00000000000000000000010"}); !errors.Is(err, ErrAuditUnavailable) {
		t.Fatalf("nil AuditChainWriter err = %v, want ErrAuditUnavailable", err)
	}
	emptyWriter := &AuditChainWriter{}
	if _, err := emptyWriter.AppendAudit(context.Background(), AuditEvent{AccountID: "01J00000000000000000000010"}); !errors.Is(err, ErrAuditUnavailable) {
		t.Fatalf("empty AuditChainWriter err = %v, want ErrAuditUnavailable", err)
	}
	h := NewHandler(Config{})
	if _, err := h.recordAudit(context.Background(), AuditEvent{AccountID: "01J00000000000000000000010"}); !errors.Is(err, ErrAuditUnavailable) {
		t.Fatalf("nil handler audit err = %v, want ErrAuditUnavailable", err)
	}
}

func TestTunnelBoxScreenStreamsMultipleFramesUntilSessionEndOrCancel(t *testing.T) {
	fwd := corefakes.NewFakeForwarder()
	var pollCount atomic.Int32
	fwd.RegisterDevice("01J00000000000000000000202", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/box/screen/frame" {
			http.NotFound(w, r)
			return
		}
		var req tunnelFrameRequest
		_ = json.NewDecoder(r.Body).Decode(&req)
		n := pollCount.Add(1)
		if n <= 3 {
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(ports.ScreenFrame{
				Seq:    uint64(n),
				Width:  1280,
				Height: 720,
				Format: "jpeg",
				Data:   []byte{byte(n), 0x01, 0x02},
			})
			return
		}
		// Session ended on companion.
		http.NotFound(w, r)
	}))

	resolver := NewForwarderBoxResolver(fwd)
	resolver.framePollWait = 5 * time.Millisecond
	devID := "01J00000000000000000000202"
	box, err := resolver.ResolveBox(context.Background(), computers.Computer{
		ID:       "01J00000000000000000000102",
		State:    "running",
		DeviceID: &devID,
	})
	if err != nil {
		t.Fatalf("ResolveBox: %v", err)
	}

	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	out := make(chan ports.ScreenFrame, 8)
	errCh := make(chan error, 1)
	go func() {
		errCh <- box.Screen().Frames(ctx, "sess-1", out)
	}()

	var seqs []uint64
	for f := range out {
		seqs = append(seqs, f.Seq)
	}
	if err := <-errCh; !errors.Is(err, ports.ErrBoxFileNotFound) {
		t.Fatalf("Frames err = %v, want ErrBoxFileNotFound", err)
	}
	if len(seqs) != 3 || seqs[0] != 1 || seqs[1] != 2 || seqs[2] != 3 {
		t.Fatalf("streamed frame seqs = %v, want [1 2 3]", seqs)
	}
}

type errExecBox struct {
	ports.Box
	execErr error
}

func (b *errExecBox) Exec(_ context.Context, _ ports.ExecRequest, out chan<- ports.ExecChunk) (*ports.ExecResult, error) {
	if out != nil {
		close(out)
	}
	return nil, b.execErr
}

func TestBoxExecTerminalSessionBufCapEmitCancelAndErrorScrub(t *testing.T) {
	fakeBox := computerfake.NewBox()

	// 1. Buffer cap at maxTerminalLineBufBytes returns ErrInvalidInput and resets
	// s.buf so subsequent valid commands on the same session are not wedged.
	fakeBox.ScriptExec(
		func(req ports.ExecRequest) bool {
			return len(req.Argv) == 1 && req.Argv[0] == "whoami"
		},
		computerfake.ScriptedExec{
			Chunks:   []ports.ExecChunk{{Stream: ports.ExecStreamStdout, Data: []byte("hugo\n")}},
			ExitCode: 0,
		},
	)
	sess := &boxExecTerminalSession{
		id:     "term-1",
		box:    fakeBox,
		cwd:    ports.BoxHomeDir,
		outCh:  make(chan []byte, 4),
		doneCh: make(chan struct{}),
	}
	oversized := make([]byte, maxTerminalLineBufBytes+1)
	for i := range oversized {
		oversized[i] = 'a'
	}
	if err := sess.Write(context.Background(), oversized); !errors.Is(err, ports.ErrInvalidInput) {
		t.Fatalf("oversized Write err = %v, want ErrInvalidInput", err)
	}
	if err := sess.Write(context.Background(), []byte("whoami\n")); err != nil {
		t.Fatalf("valid Write after overflow failed (session wedged): %v", err)
	}
	recoveredChunk, err := sess.Read(context.Background())
	if err != nil {
		t.Fatalf("Read after overflow recovery: %v", err)
	}
	if strings.TrimSpace(string(recoveredChunk)) != "hugo" {
		t.Fatalf("recovered output = %q, want hugo", string(recoveredChunk))
	}

	// 2. emit never deadlocks when outCh is full and ctx is canceled.
	fullSess := &boxExecTerminalSession{
		id:     "term-full",
		box:    fakeBox,
		cwd:    ports.BoxHomeDir,
		outCh:  make(chan []byte, 1),
		doneCh: make(chan struct{}),
	}
	fullSess.outCh <- []byte("fill-channel")
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Millisecond)
	defer cancel()
	done := make(chan struct{})
	go func() {
		fullSess.emit(ctx, []byte("would-block"))
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("boxExecTerminalSession.emit deadlocked with full outCh and canceled ctx")
	}

	// 3. Exec error strings are scrubbed before emission.
	errSess := &boxExecTerminalSession{
		id:     "term-2",
		box:    &errExecBox{Box: fakeBox, execErr: errors.New(`rpc failed with Authorization: Bearer superSecretJWT and hugo_leak_999`)},
		cwd:    ports.BoxHomeDir,
		outCh:  make(chan []byte, 4),
		doneCh: make(chan struct{}),
	}
	if err := errSess.Write(context.Background(), []byte("whoami\n")); err != nil {
		t.Fatalf("Write: %v", err)
	}
	chunk, err := errSess.Read(context.Background())
	if err != nil {
		t.Fatalf("Read: %v", err)
	}
	if strings.Contains(string(chunk), "superSecretJWT") || strings.Contains(string(chunk), "hugo_leak_999") {
		t.Fatalf("terminal error chunk leaked secret: %q", string(chunk))
	}
}
