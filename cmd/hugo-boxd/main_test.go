package main

import (
	"bytes"
	"context"
	"fmt"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/hugo-ai/hugo/internal/boxproto"
	"github.com/hugo-ai/hugo/internal/buildinfo"
	"github.com/hugo-ai/hugo/pkg/ports"
)

func envLookup(m map[string]string) func(string) string {
	return func(k string) string {
		if m == nil {
			return ""
		}
		return m[k]
	}
}

func freeTCPAddr(t *testing.T) string {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen ephemeral tcp port: %v", err)
	}
	addr := ln.Addr().String()
	_ = ln.Close()
	return addr
}

func TestVersionFlagsWithoutToken(t *testing.T) {
	for _, args := range [][]string{{"version"}, {"--version"}} {
		var out, errBuf bytes.Buffer
		code := run(context.Background(), args, runConfig{
			stdout: &out,
			stderr: &errBuf,
			getenv: envLookup(nil),
		})
		if code != 0 {
			t.Fatalf("args=%v exit=%d, want 0; stderr=%s", args, code, errBuf.String())
		}
		if got := strings.TrimSpace(out.String()); got != buildinfo.FullVersion() {
			t.Fatalf("args=%v version=%q, want %q", args, got, buildinfo.FullVersion())
		}
	}
}

func TestMissingTokenFailsClosed(t *testing.T) {
	for _, token := range []string{"", "   \t\n  "} {
		var out, errBuf bytes.Buffer
		code := run(context.Background(), []string{"--listen", "127.0.0.1:0"}, runConfig{
			stdout: &out,
			stderr: &errBuf,
			getenv: envLookup(map[string]string{"HUGO_BOX_TOKEN": token}),
		})
		if code != 1 {
			t.Fatalf("token=%q exit=%d, want 1", token, code)
		}
		if !strings.Contains(errBuf.String(), "hugo-boxd: HUGO_BOX_TOKEN required") {
			t.Fatalf("stderr=%q, want hugo-boxd: HUGO_BOX_TOKEN required", errBuf.String())
		}
	}
}

func TestInvalidFlagDoesNotEchoSecrets(t *testing.T) {
	const secretFlag = "secret_sentinel_flag_998877"
	var out, errBuf bytes.Buffer
	code := run(context.Background(), []string{"--" + secretFlag}, runConfig{
		stdout: &out,
		stderr: &errBuf,
		getenv: envLookup(nil),
	})
	if code != 2 {
		t.Fatalf("exit=%d, want 2", code)
	}
	if strings.Contains(out.String(), secretFlag) || strings.Contains(errBuf.String(), secretFlag) {
		t.Fatalf("invalid flag output leaked argument: stdout=%q stderr=%q", out.String(), errBuf.String())
	}
}

func TestServeHealthzBoxTransportAndIdentityPersistence(t *testing.T) {
	const boxToken = "box_tok_cmd_daemon_123456"
	keyFile := filepath.Join(t.TempDir(), "box-identity.pem")
	homeDir := t.TempDir()

	startAndProbe := func() string {
		addr := freeTCPAddr(t)
		ctx, cancel := context.WithCancel(context.Background())
		done := make(chan int, 1)
		var out, errBuf bytes.Buffer

		go func() {
			done <- run(ctx, []string{"--listen", addr, "--key-file", keyFile, "--home", homeDir}, runConfig{
				stdout: &out,
				stderr: &errBuf,
				getenv: envLookup(map[string]string{"HUGO_BOX_TOKEN": boxToken}),
			})
		}()

		baseURL := "http://" + addr
		deadline := time.Now().Add(5 * time.Second)
		for time.Now().Before(deadline) {
			resp, err := http.Get(baseURL + "/healthz")
			if err == nil {
				_ = resp.Body.Close()
				if resp.StatusCode == http.StatusOK {
					break
				}
			}
			time.Sleep(25 * time.Millisecond)
		}

		// Verify --healthcheck passes with expected version.
		var hcOut, hcErr bytes.Buffer
		hcCode := run(context.Background(), []string{
			"--healthcheck",
			"--listen", addr,
			"--expected-version", buildinfo.FullVersion(),
		}, runConfig{
			stdout: &hcOut,
			stderr: &hcErr,
			getenv: envLookup(nil),
		})
		if hcCode != 0 {
			cancel()
			<-done
			t.Fatalf("--healthcheck exit=%d, want 0; stderr=%s", hcCode, hcErr.String())
		}

		// Verify /box WebSocket + yamux + Health RPC.
		client, err := boxproto.Dial(context.Background(), boxproto.ClientConfig{
			ComputerID: "local",
			Endpoint:   ports.Endpoint{URL: baseURL},
			Token:      boxToken,
		})
		if err != nil {
			cancel()
			<-done
			t.Fatalf("boxproto.Dial: %v (daemon stderr=%s)", err, errBuf.String())
		}
		health, err := client.Health(context.Background())
		_ = client.Close()
		if err != nil {
			cancel()
			<-done
			t.Fatalf("client.Health: %v", err)
		}
		if health.Version != buildinfo.FullVersion() {
			cancel()
			<-done
			t.Fatalf("health.Version = %q, want %q", health.Version, buildinfo.FullVersion())
		}

		cancel()
		select {
		case code := <-done:
			if code != 0 {
				t.Fatalf("daemon exited with %d, want 0; stderr=%s", code, errBuf.String())
			}
		case <-time.After(5 * time.Second):
			t.Fatalf("daemon did not shut down within 5s")
		}

		if strings.Contains(errBuf.String(), boxToken) {
			t.Fatalf("daemon stderr leaked HUGO_BOX_TOKEN: %s", errBuf.String())
		}
		return health.PublicKey
	}

	firstPubKey := startAndProbe()
	if runtime.GOOS != "windows" {
		info, err := os.Stat(keyFile)
		if err != nil {
			t.Fatalf("stat keyFile: %v", err)
		}
		if mode := info.Mode().Perm(); mode != 0o600 {
			t.Fatalf("keyFile mode = %o, want 0600", mode)
		}
	}

	// Second start must reuse the exact persisted Ed25519 identity key.
	secondPubKey := startAndProbe()
	if firstPubKey != secondPubKey {
		t.Fatalf("identity key changed across restarts: %q != %q", firstPubKey, secondPubKey)
	}

	// --print-public-key matches the persisted key without requiring HUGO_BOX_TOKEN.
	var pubOut, pubErr bytes.Buffer
	code := run(context.Background(), []string{"--print-public-key", "--key-file", keyFile}, runConfig{
		stdout: &pubOut,
		stderr: &pubErr,
		getenv: envLookup(nil),
	})
	if code != 0 {
		t.Fatalf("--print-public-key exit=%d, want 0; stderr=%s", code, pubErr.String())
	}
	if got := strings.TrimSpace(pubOut.String()); got != firstPubKey {
		t.Fatalf("--print-public-key = %q, want %q", got, firstPubKey)
	}
	_ = fmt.Sprintf("verified persisted box identity fp=%s", boxproto.KeyFingerprint(firstPubKey))
}
