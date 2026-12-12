package files_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/hugo-ai/hugo/internal/box/files"
	"github.com/hugo-ai/hugo/internal/boxproto"
	"github.com/hugo-ai/hugo/internal/telemetry"
	"github.com/hugo-ai/hugo/pkg/ports"
)

type rpcHarness struct {
	homeDir string
	svc     *files.Service
	srv     *boxproto.Server
	httpSrv *httptest.Server
	client  *boxproto.Client
	logBuf  *bytes.Buffer
}

func newRPCHarness(t *testing.T, cfg files.Config) *rpcHarness {
	t.Helper()

	homeDir := cfg.HomeDir
	if homeDir == "" {
		homeDir = t.TempDir()
		cfg.HomeDir = homeDir
	}
	if cfg.WatchInterval <= 0 {
		cfg.WatchInterval = 15 * time.Millisecond
	}

	var logBuf bytes.Buffer
	if cfg.Logger == nil {
		cfg.Logger = telemetry.NewLogger(
			"hugo-boxd",
			telemetry.WithLogOutput(&logBuf),
			telemetry.WithDisableOTelLogBridge(),
		)
	}

	const token = "box_tok_files_test_991122"
	srv, err := boxproto.NewServer(boxproto.ServerConfig{
		Token:   token,
		HomeDir: homeDir,
		Logger:  cfg.Logger,
	})
	if err != nil {
		t.Fatalf("boxproto.NewServer: %v", err)
	}

	svc, err := files.Register(srv, cfg)
	if err != nil {
		_ = srv.Close()
		t.Fatalf("files.Register: %v", err)
	}

	httpSrv := httptest.NewServer(srv.Handler())

	client, err := boxproto.Dial(context.Background(), boxproto.ClientConfig{
		ComputerID: "comp-files-test",
		Endpoint:   ports.Endpoint{URL: httpSrv.URL},
		Token:      token,
	})
	if err != nil {
		httpSrv.Close()
		_ = srv.Close()
		t.Fatalf("boxproto.Dial: %v", err)
	}

	t.Cleanup(func() {
		_ = client.Close()
		httpSrv.Close()
		_ = srv.Close()
	})

	return &rpcHarness{
		homeDir: homeDir,
		svc:     svc,
		srv:     srv,
		httpSrv: httpSrv,
		client:  client,
		logBuf:  &logBuf,
	}
}

// TestAC1_WriteThenReadMatchesBytes verifies AC-1:
// Given a write then a read of `workspace/a.txt`, when compared, then the bytes match.
func TestAC1_WriteThenReadMatchesBytes(t *testing.T) {
	h := newRPCHarness(t, files.Config{})
	ctx := context.Background()
	bf := h.client.Files()

	payload := []byte("hello hugo companion\x00\xff\nline two\n")

	wr, err := bf.Write(ctx, ports.FileWriteRequest{
		Path:          "workspace/a.txt",
		Data:          payload,
		Mode:          0o640,
		CreateParents: true,
	})
	if err != nil {
		t.Fatalf("Files().Write(workspace/a.txt): %v", err)
	}
	if wr.Path != "/home/hugo/workspace/a.txt" {
		t.Fatalf("Write.Path = %q, want %q", wr.Path, "/home/hugo/workspace/a.txt")
	}
	if wr.BytesWritten != int64(len(payload)) {
		t.Fatalf("Write.BytesWritten = %d, want %d", wr.BytesWritten, len(payload))
	}
	if wr.ModTime.IsZero() {
		t.Fatal("Write.ModTime is zero")
	}

	rd, err := bf.Read(ctx, ports.FileReadRequest{Path: "workspace/a.txt"})
	if err != nil {
		t.Fatalf("Files().Read(workspace/a.txt): %v", err)
	}
	if rd.Path != "/home/hugo/workspace/a.txt" {
		t.Fatalf("Read.Path = %q, want %q", rd.Path, "/home/hugo/workspace/a.txt")
	}
	if !bytes.Equal(rd.Data, payload) {
		t.Fatalf("Read.Data = %x, want %x", rd.Data, payload)
	}
	if rd.Size != int64(len(payload)) {
		t.Fatalf("Read.Size = %d, want %d", rd.Size, len(payload))
	}
	if !rd.EOF {
		t.Fatal("Read.EOF = false, want true")
	}

	// Range read with offset & limit using canonical /home/hugo absolute path.
	partial, err := bf.Read(ctx, ports.FileReadRequest{
		Path:   "/home/hugo/workspace/a.txt",
		Offset: 6,
		Limit:  4,
	})
	if err != nil {
		t.Fatalf("Files().Read(range): %v", err)
	}
	if string(partial.Data) != "hugo" {
		t.Fatalf("partial.Data = %q, want %q", string(partial.Data), "hugo")
	}
	if partial.EOF {
		t.Fatal("partial.EOF = true, want false")
	}

	// Stat returns accurate metadata.
	st, err := bf.Stat(ctx, ports.FileStatRequest{Path: "workspace/a.txt"})
	if err != nil {
		t.Fatalf("Files().Stat: %v", err)
	}
	if st.Entry.Name != "a.txt" || st.Entry.Path != "/home/hugo/workspace/a.txt" || st.Entry.IsDir {
		t.Fatalf("Stat.Entry = %+v, unexpected metadata", st.Entry)
	}
	if st.Entry.Size != int64(len(payload)) {
		t.Fatalf("Stat.Entry.Size = %d, want %d", st.Entry.Size, len(payload))
	}
	if runtime.GOOS != "windows" && st.Entry.Mode != 0o640 {
		t.Fatalf("Stat.Entry.Mode = %o, want 0640", st.Entry.Mode)
	}

	// Write nested file and verify flat vs recursive List sorting.
	if _, err := bf.Write(ctx, ports.FileWriteRequest{
		Path:          "workspace/nested/b.txt",
		Data:          []byte("nested"),
		CreateParents: true,
	}); err != nil {
		t.Fatalf("Write nested: %v", err)
	}

	flat, err := bf.List(ctx, ports.FileListRequest{Path: "workspace"})
	if err != nil {
		t.Fatalf("List(workspace): %v", err)
	}
	if flat.Path != "/home/hugo/workspace" {
		t.Fatalf("List.Path = %q, want /home/hugo/workspace", flat.Path)
	}
	if len(flat.Entries) != 2 || flat.Entries[0].Name != "a.txt" || flat.Entries[1].Name != "nested" || !flat.Entries[1].IsDir {
		t.Fatalf("flat List entries = %+v, want [a.txt, nested/]", flat.Entries)
	}

	rec, err := bf.List(ctx, ports.FileListRequest{Path: "workspace", Recursive: true})
	if err != nil {
		t.Fatalf("List(workspace, recursive): %v", err)
	}
	if len(rec.Entries) != 3 ||
		rec.Entries[0].Path != "/home/hugo/workspace/a.txt" ||
		rec.Entries[1].Path != "/home/hugo/workspace/nested" ||
		rec.Entries[2].Path != "/home/hugo/workspace/nested/b.txt" {
		t.Fatalf("recursive List entries = %+v", rec.Entries)
	}

	// Delete non-empty dir without recursive returns ErrBoxDirNotEmpty; with recursive succeeds.
	if _, err := bf.Delete(ctx, ports.FileDeleteRequest{Path: "workspace/nested"}); !errors.Is(err, ports.ErrBoxDirNotEmpty) {
		t.Fatalf("Delete non-empty dir err = %v, want %v", err, ports.ErrBoxDirNotEmpty)
	}
	delRes, err := bf.Delete(ctx, ports.FileDeleteRequest{Path: "workspace/nested", Recursive: true})
	if err != nil || !delRes.Deleted {
		t.Fatalf("Delete recursive = (%+v, %v), want Deleted=true", delRes, err)
	}
	// Second delete is idempotent (Deleted=false, no error).
	delAgain, err := bf.Delete(ctx, ports.FileDeleteRequest{Path: "workspace/nested"})
	if err != nil || delAgain.Deleted {
		t.Fatalf("Delete idempotent = (%+v, %v), want Deleted=false", delAgain, err)
	}

	// Ensure file payload is never leaked to structured logs.
	if strings.Contains(h.logBuf.String(), "hello hugo companion") {
		t.Fatalf("logs leaked file content: %s", h.logBuf.String())
	}
}

// TestAC2_SymlinkPointingOutsideHomeReturnsPathEscape verifies AC-2:
// Given a symlink pointing outside home, when read through it, then the RPC returns a path-escape error.
func TestAC2_SymlinkPointingOutsideHomeReturnsPathEscape(t *testing.T) {
	outsideDir := t.TempDir()
	outsideFile := filepath.Join(outsideDir, "secret.txt")
	outsideContent := []byte("top-secret-outside-home")
	if err := os.WriteFile(outsideFile, outsideContent, 0o600); err != nil {
		t.Fatalf("write outside file: %v", err)
	}

	h := newRPCHarness(t, files.Config{})
	ctx := context.Background()
	bf := h.client.Files()

	wsDir := filepath.Join(h.homeDir, "workspace")
	if err := os.MkdirAll(wsDir, 0o755); err != nil {
		t.Fatalf("mkdir workspace: %v", err)
	}

	// 1. Absolute symlink pointing outside home.
	absLink := filepath.Join(wsDir, "abs_escape.txt")
	if err := os.Symlink(outsideFile, absLink); err != nil {
		t.Fatalf("symlink abs: %v", err)
	}

	// 2. Relative symlink traversing outside home.
	relTarget, err := filepath.Rel(wsDir, outsideFile)
	if err != nil {
		t.Fatalf("filepath.Rel: %v", err)
	}
	relLink := filepath.Join(wsDir, "rel_escape.txt")
	if err := os.Symlink(relTarget, relLink); err != nil {
		t.Fatalf("symlink rel: %v", err)
	}

	// 3. Chained symlink inside home -> escaping symlink.
	chainLink := filepath.Join(wsDir, "chain_escape.txt")
	if err := os.Symlink("abs_escape.txt", chainLink); err != nil {
		t.Fatalf("symlink chain: %v", err)
	}

	// 4. Directory symlink pointing outside home.
	dirLink := filepath.Join(wsDir, "dir_escape")
	if err := os.Symlink(outsideDir, dirLink); err != nil {
		t.Fatalf("symlink dir: %v", err)
	}

	// 5. Dangling symlink pointing outside home.
	danglingLink := filepath.Join(wsDir, "dangling_escape.txt")
	if err := os.Symlink(filepath.Join(outsideDir, "new_outside.txt"), danglingLink); err != nil {
		t.Fatalf("symlink dangling: %v", err)
	}

	escapePaths := []string{
		"workspace/abs_escape.txt",
		"workspace/rel_escape.txt",
		"workspace/chain_escape.txt",
		"workspace/dir_escape/secret.txt",
		"workspace/dangling_escape.txt",
		"../../etc/passwd",
		"/etc/passwd",
		"workspace/../../etc/passwd",
		"workspace/bad\x00name.txt",
		`workspace\escape.txt`,
	}

	for _, p := range escapePaths {
		if _, err := bf.Read(ctx, ports.FileReadRequest{Path: p}); !errors.Is(err, ports.ErrPathEscape) {
			t.Fatalf("Read(%q) err = %v, want %v", p, err, ports.ErrPathEscape)
		}
		if _, err := bf.Write(ctx, ports.FileWriteRequest{Path: p, Data: []byte("pwn"), CreateParents: true}); !errors.Is(err, ports.ErrPathEscape) {
			t.Fatalf("Write(%q) err = %v, want %v", p, err, ports.ErrPathEscape)
		}
		if _, err := bf.Stat(ctx, ports.FileStatRequest{Path: p}); !errors.Is(err, ports.ErrPathEscape) {
			t.Fatalf("Stat(%q) err = %v, want %v", p, err, ports.ErrPathEscape)
		}
	}

	// List and Watch targeting escaping directory symlink also fail with ErrPathEscape.
	if _, err := bf.List(ctx, ports.FileListRequest{Path: "workspace/dir_escape"}); !errors.Is(err, ports.ErrPathEscape) {
		t.Fatalf("List(workspace/dir_escape) err = %v, want %v", err, ports.ErrPathEscape)
	}
	watchOut := make(chan ports.FileWatchEvent, 4)
	if err := bf.Watch(ctx, ports.FileWatchRequest{Path: "workspace/dir_escape"}, watchOut); !errors.Is(err, ports.ErrPathEscape) {
		t.Fatalf("Watch(workspace/dir_escape) err = %v, want %v", err, ports.ErrPathEscape)
	}

	// Deleting an escaping symlink unlinks only the symlink inside home, never the outside file.
	delRes, err := bf.Delete(ctx, ports.FileDeleteRequest{Path: "workspace/abs_escape.txt"})
	if err != nil || !delRes.Deleted {
		t.Fatalf("Delete(workspace/abs_escape.txt) = (%+v, %v), want Deleted=true", delRes, err)
	}
	stillThere, err := os.ReadFile(outsideFile)
	if err != nil || !bytes.Equal(stillThere, outsideContent) {
		t.Fatalf("outside file was modified or removed: data=%q err=%v", stillThere, err)
	}

	// Relative symlink pointing strictly INSIDE home is allowed and readable.
	if _, err := bf.Write(ctx, ports.FileWriteRequest{
		Path:          "workspace/inside.txt",
		Data:          []byte("safe-in-home"),
		CreateParents: true,
	}); err != nil {
		t.Fatalf("Write inside.txt: %v", err)
	}
	if err := os.Symlink("inside.txt", filepath.Join(wsDir, "safe_link.txt")); err != nil {
		t.Fatalf("symlink inside: %v", err)
	}
	rd, err := bf.Read(ctx, ports.FileReadRequest{Path: "workspace/safe_link.txt"})
	if err != nil || string(rd.Data) != "safe-in-home" {
		t.Fatalf("Read(workspace/safe_link.txt) = (%+v, %v), want safe-in-home", rd, err)
	}

	// Root cannot be Read, Written, or Deleted directly.
	if _, err := bf.Read(ctx, ports.FileReadRequest{Path: "/home/hugo"}); !errors.Is(err, ports.ErrPathEscape) {
		t.Fatalf("Read(/home/hugo) err = %v, want %v", err, ports.ErrPathEscape)
	}
	if _, err := bf.Write(ctx, ports.FileWriteRequest{Path: ".", Data: []byte("x")}); !errors.Is(err, ports.ErrPathEscape) {
		t.Fatalf("Write(.) err = %v, want %v", err, ports.ErrPathEscape)
	}
	if _, err := bf.Delete(ctx, ports.FileDeleteRequest{Path: "/home/hugo"}); !errors.Is(err, ports.ErrPathEscape) {
		t.Fatalf("Delete(/home/hugo) err = %v, want %v", err, ports.ErrPathEscape)
	}
}

// TestAC3_SizeCapWatchAndEdgeCases verifies AC-3:
// 100 MB per-file cap, Watch streaming notifications over yamux JSON-RPC, error mapping, and clean test execution.
func TestAC3_SizeCapWatchAndEdgeCases(t *testing.T) {
	// Verify default cap matches ports.BoxMaxFileBytes (100 MB).
	if ports.BoxMaxFileBytes != 100*1024*1024 {
		t.Fatalf("ports.BoxMaxFileBytes = %d, want 104857600", ports.BoxMaxFileBytes)
	}

	const testCap int64 = 1024
	h := newRPCHarness(t, files.Config{
		MaxFileBytes:  testCap,
		WatchInterval: 15 * time.Millisecond,
	})
	ctx := context.Background()
	bf := h.client.Files()

	// Write exactly at cap succeeds; cap+1 returns ErrBoxFileTooLarge.
	atCap := bytes.Repeat([]byte("a"), int(testCap))
	if _, err := bf.Write(ctx, ports.FileWriteRequest{
		Path:          "workspace/at_cap.bin",
		Data:          atCap,
		CreateParents: true,
	}); err != nil {
		t.Fatalf("Write(at cap): %v", err)
	}
	overCap := bytes.Repeat([]byte("b"), int(testCap)+1)
	if _, err := bf.Write(ctx, ports.FileWriteRequest{
		Path:          "workspace/over_cap.bin",
		Data:          overCap,
		CreateParents: true,
	}); !errors.Is(err, ports.ErrBoxFileTooLarge) {
		t.Fatalf("Write(over cap) err = %v, want %v", err, ports.ErrBoxFileTooLarge)
	}

	// File written externally exceeding cap fails full Read with ErrBoxFileTooLarge,
	// while a bounded range read within cap succeeds.
	bigPath := filepath.Join(h.homeDir, "workspace", "big.bin")
	if err := os.WriteFile(bigPath, overCap, 0o644); err != nil {
		t.Fatalf("os.WriteFile big.bin: %v", err)
	}
	if _, err := bf.Read(ctx, ports.FileReadRequest{Path: "workspace/big.bin"}); !errors.Is(err, ports.ErrBoxFileTooLarge) {
		t.Fatalf("Read(big.bin) err = %v, want %v", err, ports.ErrBoxFileTooLarge)
	}
	bounded, err := bf.Read(ctx, ports.FileReadRequest{Path: "workspace/big.bin", Offset: 0, Limit: 64})
	if err != nil || len(bounded.Data) != 64 || bounded.EOF {
		t.Fatalf("Read(big.bin bounded) = (len=%d eof=%v err=%v), want len=64 eof=false", len(bounded.Data), bounded.EOF, err)
	}

	// Error mapping checks: NotFound, IsDir, NotDir, InvalidInput.
	if _, err := bf.Read(ctx, ports.FileReadRequest{Path: "workspace/missing.txt"}); !errors.Is(err, ports.ErrBoxFileNotFound) {
		t.Fatalf("Read(missing) err = %v, want %v", err, ports.ErrBoxFileNotFound)
	}
	if _, err := bf.Read(ctx, ports.FileReadRequest{Path: "workspace"}); !errors.Is(err, ports.ErrBoxIsDir) {
		t.Fatalf("Read(dir) err = %v, want %v", err, ports.ErrBoxIsDir)
	}
	if _, err := bf.Write(ctx, ports.FileWriteRequest{Path: "workspace", Data: []byte("x")}); !errors.Is(err, ports.ErrBoxIsDir) {
		t.Fatalf("Write(dir) err = %v, want %v", err, ports.ErrBoxIsDir)
	}
	if _, err := bf.Write(ctx, ports.FileWriteRequest{Path: "workspace/at_cap.bin/child.txt", Data: []byte("x"), CreateParents: true}); !errors.Is(err, ports.ErrBoxNotDir) {
		t.Fatalf("Write(through file) err = %v, want %v", err, ports.ErrBoxNotDir)
	}
	if _, err := bf.Write(ctx, ports.FileWriteRequest{Path: "workspace/no_parent/c.txt", Data: []byte("x"), CreateParents: false}); !errors.Is(err, ports.ErrBoxFileNotFound) {
		t.Fatalf("Write(missing parent, CreateParents=false) err = %v, want %v", err, ports.ErrBoxFileNotFound)
	}
	if _, err := bf.Read(ctx, ports.FileReadRequest{Path: "workspace/at_cap.bin", Offset: -1}); !errors.Is(err, ports.ErrInvalidInput) {
		t.Fatalf("Read(negative offset) err = %v, want %v", err, ports.ErrInvalidInput)
	}
	if err := h.client.Call(ctx, ports.BoxMethodFilesRead, json.RawMessage(`"not-an-object"`), nil); !errors.Is(err, ports.ErrInvalidInput) {
		t.Fatalf("Call(files.read bad params) err = %v, want %v", err, ports.ErrInvalidInput)
	}

	// Watch streaming RPC over yamux: detects create, write, external write, and remove.
	watchCtx, cancelWatch := context.WithCancel(ctx)
	evCh := make(chan ports.FileWatchEvent, 32)
	watchDone := make(chan error, 1)
	go func() {
		watchDone <- bf.Watch(watchCtx, ports.FileWatchRequest{
			Path:      "workspace",
			Recursive: true,
		}, evCh)
	}()

	// Give Watch a brief moment to establish initial snapshot before mutating.
	time.Sleep(30 * time.Millisecond)

	if _, err := bf.Write(ctx, ports.FileWriteRequest{
		Path:          "workspace/watched/file.txt",
		Data:          []byte("v1"),
		CreateParents: true,
	}); err != nil {
		cancelWatch()
		t.Fatalf("Write watched v1: %v", err)
	}

	waitForEvent := func(wantOp, wantPath string) {
		t.Helper()
		deadline := time.After(3 * time.Second)
		for {
			select {
			case ev, ok := <-evCh:
				if !ok {
					t.Fatalf("watch channel closed before %s %s", wantOp, wantPath)
				}
				if ev.Op == wantOp && ev.Path == wantPath {
					return
				}
			case <-deadline:
				t.Fatalf("timed out waiting for watch event op=%q path=%q", wantOp, wantPath)
			}
		}
	}

	waitForEvent("create", "/home/hugo/workspace/watched/file.txt")

	// Overwrite same byte length immediately — revision counter guarantees a write event.
	if _, err := bf.Write(ctx, ports.FileWriteRequest{
		Path: "workspace/watched/file.txt",
		Data: []byte("v2"),
	}); err != nil {
		cancelWatch()
		t.Fatalf("Write watched v2: %v", err)
	}
	waitForEvent("write", "/home/hugo/workspace/watched/file.txt")

	// External disk creation (e.g. from shell) detected via confined polling.
	extFile := filepath.Join(h.homeDir, "workspace", "watched", "external.txt")
	if err := os.WriteFile(extFile, []byte("from-shell"), 0o644); err != nil {
		cancelWatch()
		t.Fatalf("os.WriteFile external: %v", err)
	}
	waitForEvent("create", "/home/hugo/workspace/watched/external.txt")

	// Remove detected via watch.
	if _, err := bf.Delete(ctx, ports.FileDeleteRequest{Path: "workspace/watched/file.txt"}); err != nil {
		cancelWatch()
		t.Fatalf("Delete watched: %v", err)
	}
	waitForEvent("remove", "/home/hugo/workspace/watched/file.txt")

	cancelWatch()
	select {
	case <-watchDone:
	case <-time.After(3 * time.Second):
		t.Fatal("Watch did not exit after context cancellation")
	}
	// Channel must be closed when Watch returns.
	for range evCh {
	}
}
