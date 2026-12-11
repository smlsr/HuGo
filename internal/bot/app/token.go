// Package app wires the hugod local bot daemon: SQLite bot store, per-install
// keychain token, authentication middleware, telemetry, ports, and the shared
// generated OpenAPI Chi router with planned 501 fallback.
package app

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/hugo-ai/hugo/pkg/ports"
)

const (
	// InstallTokenSecretRef is the ports.Secrets reference where hugod stores
	// its per-install bearer token.
	InstallTokenSecretRef = "keychain:hugod/install_token"

	// InstallTokenPrefix prefixes generated local install tokens so HUGO's
	// telemetry redactor automatically scrubs them if ever seen in logs.
	InstallTokenPrefix = "hugo_local_"

	keychainServiceName = "ai.hugo.hugod"
	osKeychainTimeout   = 2 * time.Second
)

// KeychainBackend abstracts the native OS credential store (macOS Keychain,
// Linux Secret Service, Windows Credential Manager) so KeychainStore can be
// tested deterministically without an interactive desktop session.
type KeychainBackend interface {
	Get(ctx context.Context, service, key string) (string, error)
	Put(ctx context.Context, service, key, value string) error
}

// keychainDeleter is an optional extension implemented by KeychainBackend
// implementations that can remove stale/partial entries when Put falls back to
// the 0600 file store.
type keychainDeleter interface {
	Delete(ctx context.Context, service, key string) error
}

// KeychainOption configures a KeychainStore.
type KeychainOption func(*KeychainStore)

// WithKeychainBackend injects a custom KeychainBackend (such as a test double).
func WithKeychainBackend(b KeychainBackend) KeychainOption {
	return func(s *KeychainStore) {
		s.backend = b
	}
}

// WithSecretFallback delegates non-keychain SecretRefs (env:, gsm:) to fallback.
func WithSecretFallback(fallback ports.Secrets) KeychainOption {
	return func(s *KeychainStore) {
		s.fallback = fallback
	}
}

// WithDisableFileFallback disables the 0600 file fallback inside dataDir when
// the OS keychain backend is unavailable (primarily for testing).
func WithDisableFileFallback() KeychainOption {
	return func(s *KeychainStore) {
		s.disableFile = true
	}
}

// KeychainStore implements ports.Secrets for hugod. For "keychain:<key>" refs
// it first attempts the OS keychain backend and falls back transparently to an
// owner-only (0600) file store under <dataDir>/keychain/ in headless or
// container environments. Secret values are never included in returned errors.
type KeychainStore struct {
	mu          sync.Mutex
	dataDir     string
	backend     KeychainBackend
	fallback    ports.Secrets
	disableFile bool
}

var _ ports.Secrets = (*KeychainStore)(nil)

// NewKeychainStore creates a KeychainStore rooted at dataDir.
func NewKeychainStore(dataDir string, opts ...KeychainOption) *KeychainStore {
	s := &KeychainStore{
		dataDir: strings.TrimSpace(dataDir),
		backend: defaultOSKeychainBackend{},
	}
	for _, opt := range opts {
		if opt != nil {
			opt(s)
		}
	}
	return s
}

// Get retrieves the secret addressed by ref without logging or exposing values
// in returned errors.
func (s *KeychainStore) Get(ctx context.Context, ref string) (string, error) {
	if ctx != nil {
		if err := ctx.Err(); err != nil {
			return "", err
		}
	}
	parsed, err := ports.ParseSecretRef(ref)
	if err != nil {
		return "", err
	}
	if parsed.Scheme != ports.SecretSchemeKeychain {
		if s.fallback != nil {
			return s.fallback.Get(ctx, ref)
		}
		return "", ports.ErrInvalidSecretRef
	}

	s.mu.Lock()
	defer s.mu.Unlock()

	if s.backend != nil {
		val, bErr := s.backend.Get(ctx, keychainServiceName, parsed.Key)
		if bErr == nil && val != "" {
			return val, nil
		}
		// If the OS keychain explicitly reported not found, still check the
		// file fallback in case the daemon migrated from headless mode.
	}

	if !s.disableFile && s.dataDir != "" {
		val, fErr := s.readFileSecret(parsed.Key)
		if fErr == nil && val != "" {
			return val, nil
		}
		if fErr != nil && !errors.Is(fErr, os.ErrNotExist) {
			return "", fmt.Errorf("keychain: read secret %q failed", parsed.Key)
		}
	}

	return "", fmt.Errorf("keychain: secret %q: %w", parsed.Key, ports.ErrNotFound)
}

// Put stores value under ref in the OS keychain when available, falling back to
// an owner-only 0600 file under <dataDir>/keychain/ in headless environments.
func (s *KeychainStore) Put(ctx context.Context, ref string, value string) error {
	if ctx != nil {
		if err := ctx.Err(); err != nil {
			return err
		}
	}
	parsed, err := ports.ParseSecretRef(ref)
	if err != nil {
		return err
	}
	if parsed.Scheme != ports.SecretSchemeKeychain {
		if s.fallback != nil {
			return s.fallback.Put(ctx, ref, value)
		}
		return ports.ErrInvalidSecretRef
	}
	if strings.TrimSpace(value) == "" {
		return fmt.Errorf("keychain: empty secret value for %q: %w", parsed.Key, ports.ErrInvalidInput)
	}

	s.mu.Lock()
	defer s.mu.Unlock()

	if s.backend != nil {
		if bErr := s.backend.Put(ctx, keychainServiceName, parsed.Key, value); bErr == nil {
			// Remove any stale headless file fallback so subsequent reads or
			// fallback migrations never observe an older secret value.
			if !s.disableFile && s.dataDir != "" {
				_ = os.Remove(s.filePath(parsed.Key))
			}
			return nil
		}
	}

	if !s.disableFile && s.dataDir != "" {
		if err := s.writeFileSecret(parsed.Key, value); err != nil {
			return fmt.Errorf("keychain: persist secret %q failed", parsed.Key)
		}
		// Best-effort clear any stale or partial OS keychain entry so subsequent
		// Get calls read the authoritative 0600 fallback file instead.
		if s.backend != nil {
			if del, ok := s.backend.(keychainDeleter); ok {
				_ = del.Delete(ctx, keychainServiceName, parsed.Key)
			}
		}
		return nil
	}

	return fmt.Errorf("keychain: no writable backend available for %q", parsed.Key)
}

func (s *KeychainStore) filePath(key string) string {
	encoded := base64.RawURLEncoding.EncodeToString([]byte(key))
	return filepath.Join(s.dataDir, "keychain", encoded+".secret")
}

func (s *KeychainStore) readFileSecret(key string) (string, error) {
	data, err := os.ReadFile(s.filePath(key))
	if err != nil {
		return "", err
	}
	return strings.TrimSpace(string(data)), nil
}

func (s *KeychainStore) writeFileSecret(key, value string) error {
	dir := filepath.Join(s.dataDir, "keychain")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	target := s.filePath(key)
	tmp, err := os.CreateTemp(dir, ".secret-*.tmp")
	if err != nil {
		return err
	}
	tmpName := tmp.Name()
	cleanup := true
	defer func() {
		if cleanup {
			_ = os.Remove(tmpName)
		}
	}()
	if err := tmp.Chmod(0o600); err != nil {
		_ = tmp.Close()
		return err
	}
	if _, err := tmp.WriteString(value + "\n"); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Sync(); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	if err := os.Rename(tmpName, target); err != nil {
		return err
	}
	cleanup = false
	return nil
}

// EnsureInstallToken loads the per-install bearer token from secrets, creating
// and persisting a new cryptographically random token when absent.
func EnsureInstallToken(ctx context.Context, secrets ports.Secrets) (token string, created bool, err error) {
	if secrets == nil {
		return "", false, errors.New("hugod: secrets store must not be nil")
	}
	existing, err := secrets.Get(ctx, InstallTokenSecretRef)
	if err == nil && strings.TrimSpace(existing) != "" {
		return strings.TrimSpace(existing), false, nil
	}
	if err != nil && !errors.Is(err, ports.ErrNotFound) {
		return "", false, fmt.Errorf("hugod: load install token: %w", err)
	}

	token, err = GenerateInstallToken()
	if err != nil {
		return "", false, err
	}
	if err := secrets.Put(ctx, InstallTokenSecretRef, token); err != nil {
		return "", false, fmt.Errorf("hugod: persist install token: %w", err)
	}
	return token, true, nil
}

// GenerateInstallToken produces a fresh 256-bit random install token prefixed
// with InstallTokenPrefix.
func GenerateInstallToken() (string, error) {
	var raw [32]byte
	if _, err := rand.Read(raw[:]); err != nil {
		return "", fmt.Errorf("hugod: generate install token: %w", err)
	}
	return InstallTokenPrefix + hex.EncodeToString(raw[:]), nil
}

// ConstantTimeTokenEqual compares presented against expected in constant time
// without leaking length differences. An empty expected token never matches.
func ConstantTimeTokenEqual(presented, expected string) bool {
	if expected == "" || presented == "" {
		return false
	}
	gotHash := sha256.Sum256([]byte(presented))
	wantHash := sha256.Sum256([]byte(expected))
	return subtle.ConstantTimeCompare(gotHash[:], wantHash[:]) == 1
}

var errOSKeychainUnavailable = errors.New("os keychain unavailable")

// defaultOSKeychainBackend attempts native OS keychain helpers without passing
// secret values on argv, returning errOSKeychainUnavailable in headless
// environments so KeychainStore falls back to the 0600 file store.
type defaultOSKeychainBackend struct{}

const (
	macOSKeychainB64Prefix   = "b64v1:"
	macOSKeychainB64V2Prefix = "b64v2:"
	// Apple's interactive `security -i` uses a 4096-byte readline buffer; reject
	// commands at or above 3900 bytes before invoking `security -i` so oversized
	// secrets never split across two lines or write a truncated prefix.
	macOSSecurityMaxLineLen = 3900
)

var errOSKeychainValueTooLarge = errors.New("os keychain value exceeds security -i line limit")

// encodeMacOSKeychainValue encodes arbitrary secret bytes (including quotes,
// backslashes, newlines, leading/trailing spaces, or UTF-8) into a checksummed
// printable ASCII payload (`b64v2:<raw_len>:<sha256_hex16>:<base64>`) so macOS
// `security find-generic-password -w` returns it verbatim and any truncation or
// corruption is detected immediately by decodeMacOSKeychainValue.
func encodeMacOSKeychainValue(value string) string {
	raw := []byte(value)
	sum := sha256.Sum256(raw)
	checksum := hex.EncodeToString(sum[:8])
	return fmt.Sprintf("%s%d:%s:%s", macOSKeychainB64V2Prefix, len(raw), checksum, base64.RawStdEncoding.EncodeToString(raw))
}

// decodeMacOSKeychainValue decodes values stored with encodeMacOSKeychainValue
// (b64v2 with length + SHA-256 checksum verification), while staying
// backward-compatible with legacy b64v1 and raw keychain entries.
func decodeMacOSKeychainValue(raw string) (string, error) {
	trimmed := strings.TrimSpace(raw)
	if strings.HasPrefix(trimmed, macOSKeychainB64V2Prefix) {
		rest := strings.TrimPrefix(trimmed, macOSKeychainB64V2Prefix)
		parts := strings.SplitN(rest, ":", 3)
		if len(parts) != 3 || len(parts[1]) != 16 {
			return "", errors.New("keychain: malformed b64v2 payload")
		}
		wantLen, err := strconv.Atoi(parts[0])
		if err != nil || wantLen < 0 {
			return "", errors.New("keychain: invalid b64v2 length")
		}
		decoded, err := base64.RawStdEncoding.DecodeString(parts[2])
		if err != nil {
			return "", err
		}
		if len(decoded) != wantLen {
			return "", errors.New("keychain: truncated b64v2 payload")
		}
		sum := sha256.Sum256(decoded)
		gotHash := hex.EncodeToString(sum[:8])
		if subtle.ConstantTimeCompare([]byte(gotHash), []byte(parts[1])) != 1 {
			return "", errors.New("keychain: checksum mismatch in b64v2 payload")
		}
		return string(decoded), nil
	}
	if strings.HasPrefix(trimmed, macOSKeychainB64Prefix) {
		decoded, err := base64.RawStdEncoding.DecodeString(strings.TrimPrefix(trimmed, macOSKeychainB64Prefix))
		if err != nil {
			return "", err
		}
		return string(decoded), nil
	}
	return trimmed, nil
}

// formatMacOSKeychainAddCommand builds a `security -i` stdin command passing
// the secret via `-X <hex>` (pure lowercase hex, zero escapes/quotes/whitespace)
// because Apple's interactive `security -i` strips backslashes literally rather
// than decoding Go `%q` escapes. Returns errOSKeychainValueTooLarge when the
// command would approach `security -i`'s 4096-byte readline buffer limit.
func formatMacOSKeychainAddCommand(service, key, value string) (string, error) {
	if !isSafeSecurityToken(service) || !isSafeSecurityToken(key) {
		return "", errOSKeychainUnavailable
	}
	encoded := encodeMacOSKeychainValue(value)
	hexPayload := hex.EncodeToString([]byte(encoded))
	cmd := fmt.Sprintf("add-generic-password -U -s %s -a %s -X %s\n", service, key, hexPayload)
	if len(cmd) >= macOSSecurityMaxLineLen {
		return "", errOSKeychainValueTooLarge
	}
	return cmd, nil
}

func isSafeSecurityToken(s string) bool {
	if s == "" {
		return false
	}
	for i := 0; i < len(s); i++ {
		c := s[i]
		if c <= 0x20 || c >= 0x7f || c == '"' || c == '\'' || c == '\\' {
			return false
		}
	}
	return true
}

// memorySecrets is an isolated in-memory ports.Secrets store used for ephemeral
// / in-memory hugod App instances so tests never touch the host OS keychain or
// ~/.hugo.
type memorySecrets struct {
	mu       sync.RWMutex
	items    map[string]string
	fallback ports.Secrets
}

func newMemorySecrets(fallback ports.Secrets) *memorySecrets {
	return &memorySecrets{
		items:    make(map[string]string),
		fallback: fallback,
	}
}

func (m *memorySecrets) Get(ctx context.Context, ref string) (string, error) {
	if ctx != nil {
		if err := ctx.Err(); err != nil {
			return "", err
		}
	}
	parsed, err := ports.ParseSecretRef(ref)
	if err != nil {
		return "", err
	}
	if parsed.Scheme != ports.SecretSchemeKeychain {
		if m.fallback != nil {
			return m.fallback.Get(ctx, ref)
		}
		return "", ports.ErrInvalidSecretRef
	}
	m.mu.RLock()
	val, ok := m.items[parsed.Key]
	m.mu.RUnlock()
	if !ok || val == "" {
		return "", fmt.Errorf("keychain: secret %q: %w", parsed.Key, ports.ErrNotFound)
	}
	return val, nil
}

func (m *memorySecrets) Put(ctx context.Context, ref string, value string) error {
	if ctx != nil {
		if err := ctx.Err(); err != nil {
			return err
		}
	}
	parsed, err := ports.ParseSecretRef(ref)
	if err != nil {
		return err
	}
	if parsed.Scheme != ports.SecretSchemeKeychain {
		if m.fallback != nil {
			return m.fallback.Put(ctx, ref, value)
		}
		return ports.ErrInvalidSecretRef
	}
	if strings.TrimSpace(value) == "" {
		return fmt.Errorf("keychain: empty secret value for %q: %w", parsed.Key, ports.ErrInvalidInput)
	}
	m.mu.Lock()
	m.items[parsed.Key] = value
	m.mu.Unlock()
	return nil
}

var _ ports.Secrets = (*memorySecrets)(nil)

func (defaultOSKeychainBackend) Get(ctx context.Context, service, key string) (string, error) {
	if os.Getenv("HUGO_DISABLE_OS_KEYCHAIN") == "1" {
		return "", errOSKeychainUnavailable
	}
	switch runtime.GOOS {
	case "linux":
		if strings.TrimSpace(os.Getenv("DBUS_SESSION_BUS_ADDRESS")) == "" {
			return "", errOSKeychainUnavailable
		}
		bin, err := exec.LookPath("secret-tool")
		if err != nil {
			return "", errOSKeychainUnavailable
		}
		tctx, cancel := context.WithTimeout(ctx, osKeychainTimeout)
		defer cancel()
		out, err := exec.CommandContext(tctx, bin, "lookup", "service", service, "account", key).Output()
		if err != nil {
			return "", errOSKeychainUnavailable
		}
		val := strings.TrimSpace(string(out))
		if val == "" {
			return "", ports.ErrNotFound
		}
		return val, nil
	case "darwin":
		bin, err := exec.LookPath("security")
		if err != nil {
			return "", errOSKeychainUnavailable
		}
		tctx, cancel := context.WithTimeout(ctx, osKeychainTimeout)
		defer cancel()
		out, err := exec.CommandContext(tctx, bin, "find-generic-password", "-s", service, "-a", key, "-w").Output()
		if err != nil {
			return "", errOSKeychainUnavailable
		}
		val, err := decodeMacOSKeychainValue(string(out))
		if err != nil {
			return "", errOSKeychainUnavailable
		}
		if val == "" {
			return "", ports.ErrNotFound
		}
		return val, nil
	default:
		return "", errOSKeychainUnavailable
	}
}

func (defaultOSKeychainBackend) Put(ctx context.Context, service, key, value string) error {
	if os.Getenv("HUGO_DISABLE_OS_KEYCHAIN") == "1" {
		return errOSKeychainUnavailable
	}
	switch runtime.GOOS {
	case "linux":
		if strings.TrimSpace(os.Getenv("DBUS_SESSION_BUS_ADDRESS")) == "" {
			return errOSKeychainUnavailable
		}
		bin, err := exec.LookPath("secret-tool")
		if err != nil {
			return errOSKeychainUnavailable
		}
		tctx, cancel := context.WithTimeout(ctx, osKeychainTimeout)
		defer cancel()
		cmd := exec.CommandContext(tctx, bin, "store", "--label=HUGO daemon credential", "service", service, "account", key)
		cmd.Stdin = strings.NewReader(value)
		var stderr bytes.Buffer
		cmd.Stderr = &stderr
		if err := cmd.Run(); err != nil {
			return errOSKeychainUnavailable
		}
		return nil
	case "darwin":
		bin, err := exec.LookPath("security")
		if err != nil {
			return errOSKeychainUnavailable
		}
		stdinCmd, err := formatMacOSKeychainAddCommand(service, key, value)
		if err != nil {
			// Ensure no stale macOS keychain item remains if this secret must
			// fall back to the 0600 file store (e.g. >3900-byte security -i line).
			_ = (defaultOSKeychainBackend{}).Delete(ctx, service, key)
			return err
		}
		// Use interactive stdin mode with -X <hex> so secret values are never
		// exposed on argv and never corrupted by security -i backslash handling.
		tctx, cancel := context.WithTimeout(ctx, osKeychainTimeout)
		defer cancel()
		cmd := exec.CommandContext(tctx, bin, "-i")
		cmd.Stdin = strings.NewReader(stdinCmd)
		var stderr bytes.Buffer
		cmd.Stderr = &stderr
		if err := cmd.Run(); err != nil || strings.Contains(stderr.String(), "security:") {
			_ = (defaultOSKeychainBackend{}).Delete(ctx, service, key)
			return errOSKeychainUnavailable
		}
		return nil
	default:
		return errOSKeychainUnavailable
	}
}

func (defaultOSKeychainBackend) Delete(ctx context.Context, service, key string) error {
	if os.Getenv("HUGO_DISABLE_OS_KEYCHAIN") == "1" {
		return errOSKeychainUnavailable
	}
	switch runtime.GOOS {
	case "linux":
		if strings.TrimSpace(os.Getenv("DBUS_SESSION_BUS_ADDRESS")) == "" {
			return errOSKeychainUnavailable
		}
		bin, err := exec.LookPath("secret-tool")
		if err != nil {
			return errOSKeychainUnavailable
		}
		tctx, cancel := context.WithTimeout(ctx, osKeychainTimeout)
		defer cancel()
		if err := exec.CommandContext(tctx, bin, "clear", "service", service, "account", key).Run(); err != nil {
			return errOSKeychainUnavailable
		}
		return nil
	case "darwin":
		bin, err := exec.LookPath("security")
		if err != nil {
			return errOSKeychainUnavailable
		}
		tctx, cancel := context.WithTimeout(ctx, osKeychainTimeout)
		defer cancel()
		if err := exec.CommandContext(tctx, bin, "delete-generic-password", "-s", service, "-a", key).Run(); err != nil {
			return errOSKeychainUnavailable
		}
		return nil
	default:
		return errOSKeychainUnavailable
	}
}
