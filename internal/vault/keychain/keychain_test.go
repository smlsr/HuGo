package keychain

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/hugo-ai/hugo/pkg/ports"
	"github.com/hugo-ai/hugo/pkg/ports/core/conformance"
	"github.com/hugo-ai/hugo/pkg/ports/core/fakes"
)

type recordedCall struct {
	name  string
	args  []string
	stdin string
}

type fakeRunner struct {
	mu    sync.Mutex
	calls []recordedCall
	fn    func(stdin []byte, name string, args ...string) ([]byte, int, error)
}

func (f *fakeRunner) Run(_ context.Context, stdin []byte, name string, args ...string) ([]byte, int, error) {
	f.mu.Lock()
	f.calls = append(f.calls, recordedCall{
		name:  name,
		args:  append([]string(nil), args...),
		stdin: string(stdin),
	})
	fn := f.fn
	f.mu.Unlock()
	if fn != nil {
		return fn(stdin, name, args...)
	}
	return nil, 0, nil
}

func (f *fakeRunner) lastCall() recordedCall {
	f.mu.Lock()
	defer f.mu.Unlock()
	if len(f.calls) == 0 {
		return recordedCall{}
	}
	return f.calls[len(f.calls)-1]
}

func TestKeychainEncryptedFileFallbackRoundTripAndCiphertextOnDisk(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	dir := filepath.Join(t.TempDir(), "kc")
	secretVal := "SuperSecret!Keychain#Token/2026+=="

	store, err := New(
		WithService("ai.hugo.test"),
		WithFallbackDir(dir),
		WithForceEncryptedFile(true),
	)
	if err != nil {
		t.Fatalf("New encrypted-file store: %v", err)
	}
	if got := store.BackendName(); got != "encrypted-file" {
		t.Fatalf("BackendName = %q, want encrypted-file", got)
	}

	if _, err := store.Get(ctx, "keychain:hugod/install_token"); !errors.Is(err, ports.ErrNotFound) {
		t.Fatalf("missing key Get err = %v, want ErrNotFound", err)
	}

	if err := store.Put(ctx, "keychain:hugod/install_token", secretVal); err != nil {
		t.Fatalf("Put: %v", err)
	}

	// Verify directory permissions (0700), file permissions (0600), and ZERO plaintext on disk.
	dirInfo, err := os.Stat(dir)
	if err != nil {
		t.Fatalf("stat dir: %v", err)
	}
	if perm := dirInfo.Mode().Perm(); perm != 0o700 {
		t.Fatalf("fallback dir perm = %o, want 0700", perm)
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatalf("ReadDir: %v", err)
	}
	encFileCount := 0
	for _, e := range entries {
		full := filepath.Join(dir, e.Name())
		info, statErr := os.Stat(full)
		if statErr != nil {
			t.Fatalf("stat %s: %v", e.Name(), statErr)
		}
		if perm := info.Mode().Perm(); perm != 0o600 {
			t.Fatalf("file %s perm = %o, want 0600", e.Name(), perm)
		}
		raw, readErr := os.ReadFile(full)
		if readErr != nil {
			t.Fatalf("read %s: %v", e.Name(), readErr)
		}
		if bytes.Contains(raw, []byte(secretVal)) {
			t.Fatalf("plaintext secret found on disk in %s", e.Name())
		}
		if strings.HasSuffix(e.Name(), ".enc") {
			encFileCount++
		}
	}
	if encFileCount != 1 {
		t.Fatalf("expected 1 .enc file, found %d", encFileCount)
	}

	// Re-open fresh Store on the same directory to verify persisted master key reloads cleanly.
	store2, err := New(
		WithService("ai.hugo.test"),
		WithFallbackDir(dir),
		WithForceEncryptedFile(true),
	)
	if err != nil {
		t.Fatalf("reopen store: %v", err)
	}
	got, err := store2.Get(ctx, "keychain:hugod/install_token")
	if err != nil {
		t.Fatalf("Get after reopen: %v", err)
	}
	if got != secretVal {
		t.Fatalf("Get mismatch: got %q, want %q", got, secretVal)
	}

	// Verify AAD binding prevents swapping one secret's encrypted file onto another key.
	if err := store2.Put(ctx, "keychain:hugod/other_key", "other-value"); err != nil {
		t.Fatalf("Put other_key: %v", err)
	}
	fb := store2.backend.(*EncryptedFileBackend)
	origBlob, err := os.ReadFile(fb.secretPath("hugod/install_token"))
	if err != nil {
		t.Fatalf("read orig blob: %v", err)
	}
	if err := os.WriteFile(fb.secretPath("hugod/other_key"), origBlob, 0o600); err != nil {
		t.Fatalf("swap blob: %v", err)
	}
	if _, err := store2.Get(ctx, "keychain:hugod/other_key"); err == nil {
		t.Fatalf("expected AAD authentication failure after swapping encrypted files across keys")
	}

	if err := store2.Delete(ctx, "keychain:hugod/install_token"); err != nil {
		t.Fatalf("Delete: %v", err)
	}
	if _, err := store2.Get(ctx, "keychain:hugod/install_token"); !errors.Is(err, ports.ErrNotFound) {
		t.Fatalf("Get after Delete err = %v, want ErrNotFound", err)
	}
}

func TestKeychainHeadlessLinuxSelectsEncryptedFileFallback(t *testing.T) {
	t.Parallel()
	dir := filepath.Join(t.TempDir(), "headless")
	store, err := New(
		WithFallbackDir(dir),
		WithPlatform(
			"linux",
			func(string) (string, error) { return "/usr/bin/secret-tool", nil },
			func(string) (string, bool) { return "", false },                 // no DBUS_SESSION_BUS_ADDRESS
			func(string) (os.FileInfo, error) { return nil, os.ErrNotExist }, // no /run/user/<uid>/bus
		),
	)
	if err != nil {
		t.Fatalf("New headless linux: %v", err)
	}
	if got := store.BackendName(); got != "encrypted-file" {
		t.Fatalf("headless linux BackendName = %q, want encrypted-file", got)
	}
}

func TestKeychainDisableEnvForcesEncryptedFile(t *testing.T) {
	t.Parallel()
	dir := filepath.Join(t.TempDir(), "disabled")
	store, err := New(
		WithFallbackDir(dir),
		WithPlatform(
			"darwin",
			func(string) (string, error) { return "/usr/bin/security", nil },
			func(k string) (string, bool) {
				if k == EnvDisableOSKeychain {
					return "1", true
				}
				return "", false
			},
			os.Stat,
		),
	)
	if err != nil {
		t.Fatalf("New disabled OS keychain: %v", err)
	}
	if got := store.BackendName(); got != "encrypted-file" {
		t.Fatalf("disabled OS keychain BackendName = %q, want encrypted-file", got)
	}
}

func TestKeychainMacOSBackendNoSecretOnArgv(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	mem := map[string]string{}
	runner := &fakeRunner{}
	runner.fn = func(stdin []byte, name string, args ...string) ([]byte, int, error) {
		if name != "security" {
			t.Fatalf("unexpected binary %q", name)
		}
		if len(args) == 1 && args[0] == "-i" {
			// Parse `add-generic-password -U -s "..." -a "..." -X <hex>` from stdin.
			fields := strings.Fields(string(stdin))
			var acct, hexVal string
			for i := 0; i+1 < len(fields); i++ {
				switch fields[i] {
				case "-a":
					acct = strings.Trim(fields[i+1], `"`)
				case "-X":
					hexVal = fields[i+1]
				}
			}
			raw, err := hex.DecodeString(hexVal)
			if err != nil {
				return nil, 1, err
			}
			mem[acct] = string(raw)
			return nil, 0, nil
		}
		if len(args) >= 5 && args[0] == "find-generic-password" {
			acct := args[4]
			v, ok := mem[acct]
			if !ok {
				return nil, 44, errors.New("not found")
			}
			return []byte(v + "\n"), 0, nil
		}
		if len(args) >= 5 && args[0] == "delete-generic-password" {
			acct := args[4]
			if _, ok := mem[acct]; !ok {
				return nil, 44, errors.New("not found")
			}
			delete(mem, acct)
			return nil, 0, nil
		}
		return nil, 1, errors.New("unknown security command")
	}

	store, err := New(
		WithService("ai.hugo.vault"),
		WithCommandRunner(runner),
		WithPlatform(
			"darwin",
			func(bin string) (string, error) {
				if bin == "security" {
					return "/usr/bin/security", nil
				}
				return "", errors.New("not found")
			},
			func(string) (string, bool) { return "", false },
			os.Stat,
		),
	)
	if err != nil {
		t.Fatalf("New darwin store: %v", err)
	}
	if store.BackendName() != "macos-keychain" {
		t.Fatalf("BackendName = %q, want macos-keychain", store.BackendName())
	}

	secret := "macOS!Secret\nWithNewline&Chars"
	if err := store.Put(ctx, "keychain:bot/atlas/token", secret); err != nil {
		t.Fatalf("Put: %v", err)
	}
	putCall := runner.lastCall()
	for _, arg := range putCall.args {
		if strings.Contains(arg, secret) {
			t.Fatalf("secret leaked into macOS security argv!")
		}
	}

	got, err := store.Get(ctx, "keychain:bot/atlas/token")
	if err != nil {
		t.Fatalf("Get: %v", err)
	}
	if got != secret {
		t.Fatalf("Get = %q, want %q", got, secret)
	}

	if err := store.Delete(ctx, "keychain:bot/atlas/token"); err != nil {
		t.Fatalf("Delete: %v", err)
	}
	if _, err := store.Get(ctx, "keychain:bot/atlas/token"); !errors.Is(err, ports.ErrNotFound) {
		t.Fatalf("Get after delete err = %v, want ErrNotFound", err)
	}
}

func TestKeychainLinuxSecretToolBackendNoSecretOnArgv(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	mem := map[string]string{}
	runner := &fakeRunner{}
	runner.fn = func(stdin []byte, name string, args ...string) ([]byte, int, error) {
		if name != "secret-tool" {
			t.Fatalf("unexpected binary %q", name)
		}
		switch args[0] {
		case "store":
			acct := args[len(args)-1]
			mem[acct] = string(stdin)
			return nil, 0, nil
		case "lookup":
			acct := args[len(args)-1]
			v, ok := mem[acct]
			if !ok {
				return nil, 1, errors.New("not found")
			}
			return []byte(v), 0, nil
		case "clear":
			acct := args[len(args)-1]
			if _, ok := mem[acct]; !ok {
				return nil, 1, errors.New("not found")
			}
			delete(mem, acct)
			return nil, 0, nil
		default:
			return nil, 2, errors.New("unknown op")
		}
	}

	store, err := New(
		WithCommandRunner(runner),
		WithPlatform(
			"linux",
			func(bin string) (string, error) {
				if bin == "secret-tool" {
					return "/usr/bin/secret-tool", nil
				}
				return "", errors.New("not found")
			},
			func(k string) (string, bool) {
				if k == "DBUS_SESSION_BUS_ADDRESS" {
					return "unix:path=/run/user/1000/bus", true
				}
				return "", false
			},
			os.Stat,
		),
	)
	if err != nil {
		t.Fatalf("New linux store: %v", err)
	}
	if store.BackendName() != "linux-secret-tool" {
		t.Fatalf("BackendName = %q, want linux-secret-tool", store.BackendName())
	}

	secret := "linux-secret-value-!@#$"
	if err := store.Put(ctx, "keychain:companion/dek", secret); err != nil {
		t.Fatalf("Put: %v", err)
	}
	for _, arg := range runner.lastCall().args {
		if strings.Contains(arg, secret) {
			t.Fatalf("secret leaked into secret-tool argv!")
		}
	}

	got, err := store.Get(ctx, "keychain:companion/dek")
	if err != nil {
		t.Fatalf("Get: %v", err)
	}
	if got != secret {
		t.Fatalf("Get = %q, want %q", got, secret)
	}
	if err := store.Delete(ctx, "keychain:companion/dek"); err != nil {
		t.Fatalf("Delete: %v", err)
	}
	if _, err := store.Get(ctx, "keychain:companion/dek"); !errors.Is(err, ports.ErrNotFound) {
		t.Fatalf("Get after delete err = %v, want ErrNotFound", err)
	}
}

func TestKeychainWindowsCredManBackendNoSecretOnArgv(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	mem := map[string]string{}
	runner := &fakeRunner{}
	runner.fn = func(stdin []byte, name string, args ...string) ([]byte, int, error) {
		script := string(stdin)
		extractSingleQuoted := func(marker string) string {
			idx := strings.Index(script, marker)
			if idx < 0 {
				return ""
			}
			rest := script[idx+len(marker):]
			end := strings.IndexByte(rest, '\'')
			if end < 0 {
				return ""
			}
			return rest[:end]
		}
		targetB64 := extractSingleQuoted("FromBase64String('")
		switch {
		case strings.Contains(script, "[HugoCredMan]::CredWrite"):
			// Second FromBase64String holds the secret payload.
			first := strings.Index(script, "FromBase64String('")
			second := strings.Index(script[first+18:], "FromBase64String('")
			rest := script[first+18+second+18:]
			secretB64 := rest[:strings.IndexByte(rest, '\'')]
			mem[targetB64] = secretB64
			return nil, 0, nil
		case strings.Contains(script, "[HugoCredMan]::CredRead"):
			v, ok := mem[targetB64]
			if !ok {
				return nil, 44, errors.New("not found")
			}
			return []byte(v), 0, nil
		case strings.Contains(script, "[HugoCredMan]::CredDelete"):
			if _, ok := mem[targetB64]; !ok {
				return nil, 44, errors.New("not found")
			}
			delete(mem, targetB64)
			return nil, 0, nil
		default:
			return nil, 1, errors.New("unexpected script")
		}
	}

	store, err := New(
		WithCommandRunner(runner),
		WithPlatform(
			"windows",
			func(bin string) (string, error) {
				if bin == "powershell.exe" {
					return `C:\Windows\System32\WindowsPowerShell\v1.0\powershell.exe`, nil
				}
				return "", errors.New("not found")
			},
			func(string) (string, bool) { return "", false },
			os.Stat,
		),
	)
	if err != nil {
		t.Fatalf("New windows store: %v", err)
	}
	if store.BackendName() != "windows-credman" {
		t.Fatalf("BackendName = %q, want windows-credman", store.BackendName())
	}

	secret := "win-cred-secret-!@#$"
	if err := store.Put(ctx, "keychain:hugod/token", secret); err != nil {
		t.Fatalf("Put: %v", err)
	}
	b64Secret := base64.StdEncoding.EncodeToString([]byte(secret))
	for _, arg := range runner.lastCall().args {
		if strings.Contains(arg, secret) || strings.Contains(arg, b64Secret) {
			t.Fatalf("secret leaked into powershell argv!")
		}
	}
	got, err := store.Get(ctx, "keychain:hugod/token")
	if err != nil {
		t.Fatalf("Get: %v", err)
	}
	if got != secret {
		t.Fatalf("Get = %q, want %q", got, secret)
	}
	if err := store.Delete(ctx, "keychain:hugod/token"); err != nil {
		t.Fatalf("Delete: %v", err)
	}
	if _, err := store.Get(ctx, "keychain:hugod/token"); !errors.Is(err, ports.ErrNotFound) {
		t.Fatalf("Get after delete err = %v, want ErrNotFound", err)
	}
}

func TestKeychainPortsSecretsConformance(t *testing.T) {
	t.Parallel()
	conformance.RunSecretsSuite(t, func(t *testing.T) ports.Secrets {
		t.Helper()
		store, err := New(
			WithFallbackDir(filepath.Join(t.TempDir(), "conformance")),
			WithForceEncryptedFile(true),
			WithFallbackSecrets(fakes.NewMemorySecrets()),
		)
		if err != nil {
			t.Fatalf("New conformance store: %v", err)
		}
		return store
	})

	// Without a fallback store, non-keychain schemes must fail closed with ErrInvalidSecretRef.
	strictOnly, err := New(
		WithFallbackDir(filepath.Join(t.TempDir(), "strict")),
		WithForceEncryptedFile(true),
	)
	if err != nil {
		t.Fatalf("New strict store: %v", err)
	}
	if _, err := strictOnly.Get(context.Background(), "env:KMS_KEY_DATA"); !errors.Is(err, ports.ErrInvalidSecretRef) {
		t.Fatalf("non-keychain Get err = %v, want ErrInvalidSecretRef", err)
	}
}
