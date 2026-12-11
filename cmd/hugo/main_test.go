package main

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/hugo-ai/hugo/internal/bot/app/ipc"
	"github.com/hugo-ai/hugo/internal/buildinfo"
)

func TestVersionPlainAndJSON(t *testing.T) {
	var out, errBuf bytes.Buffer
	code := run(context.Background(), []string{"version"}, &out, &errBuf, nil)
	if code != 0 {
		t.Fatalf("hugo version exit = %d, want 0; stderr=%s", code, errBuf.String())
	}
	if got := strings.TrimSpace(out.String()); got != buildinfo.FullVersion() {
		t.Fatalf("hugo version = %q, want %q", got, buildinfo.FullVersion())
	}

	out.Reset()
	errBuf.Reset()
	code = run(context.Background(), []string{"--json", "version"}, &out, &errBuf, nil)
	if code != 0 {
		t.Fatalf("hugo --json version exit = %d, want 0", code)
	}
	var payload map[string]any
	if err := json.Unmarshal(out.Bytes(), &payload); err != nil {
		t.Fatalf("parse json version: %v", err)
	}
	if payload["version"] != buildinfo.FullVersion() {
		t.Fatalf("json version = %v, want %q", payload["version"], buildinfo.FullVersion())
	}
}

func TestVersionWithSocket(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("unix socket test runs on Unix platforms")
	}

	sockDir, err := os.MkdirTemp("", "hugo-cli-sock-")
	if err != nil {
		t.Fatalf("MkdirTemp: %v", err)
	}
	defer func() { _ = os.RemoveAll(sockDir) }()
	sockPath := filepath.Join(sockDir, "hugod.sock")

	ln, cleanup, err := ipc.Listen(sockPath)
	if err != nil {
		t.Fatalf("ListenIPC: %v", err)
	}
	defer cleanup()

	mux := http.NewServeMux()
	mux.Handle("/healthz", buildinfo.Handler("hugod"))
	srv := &http.Server{Handler: mux}
	go func() { _ = srv.Serve(ln) }()
	defer func() { _ = srv.Close() }()

	var out, errBuf bytes.Buffer
	code := run(context.Background(), []string{"--socket", sockPath, "version"}, &out, &errBuf, nil)
	if code != 0 {
		t.Fatalf("hugo --socket version exit = %d, want 0; stderr=%s", code, errBuf.String())
	}
	got := strings.TrimSpace(out.String())
	if !strings.Contains(got, buildinfo.FullVersion()) || !strings.Contains(got, "MATCH") {
		t.Fatalf("stdout = %q, want version %q and MATCH", got, buildinfo.FullVersion())
	}

	out.Reset()
	errBuf.Reset()
	code = run(context.Background(), []string{"--socket", sockPath, "--json", "version"}, &out, &errBuf, nil)
	if code != 0 {
		t.Fatalf("hugo --socket --json version exit = %d, want 0; stderr=%s", code, errBuf.String())
	}
	var payload map[string]any
	if err := json.Unmarshal(out.Bytes(), &payload); err != nil {
		t.Fatalf("decode json: %v", err)
	}
	if payload["parity"] != "MATCH" || payload["serverVersion"] != buildinfo.FullVersion() {
		t.Fatalf("unexpected json payload: %+v", payload)
	}

	// Unreachable socket fails cleanly with exit 1.
	out.Reset()
	errBuf.Reset()
	code = run(context.Background(), []string{"--socket", filepath.Join(sockDir, "missing.sock"), "version"}, &out, &errBuf, nil)
	if code != 1 {
		t.Fatalf("missing socket exit = %d, want 1", code)
	}
}
