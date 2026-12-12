// Package keychain implements HUGO's cross-platform OS keychain ports.Secrets
// adapter (`keychain:` scheme on macOS Keychain, Linux Secret Service via
// secret-tool, and Windows Credential Manager) with an AES-256-GCM encrypted
// file fallback for headless Linux companions (CAP-VAULT-CORE, D-044).
package keychain

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"

	"github.com/hugo-ai/hugo/pkg/ports"
)

const (
	// DefaultServiceName is the default OS keychain service/namespace identifier.
	DefaultServiceName = "ai.hugo.vault"

	// EnvDisableOSKeychain disables native OS keychain probing when set to "1"
	// or "true", forcing the encrypted file fallback (useful for headless Linux
	// companions and deterministic CI tests).
	EnvDisableOSKeychain = "HUGO_DISABLE_OS_KEYCHAIN"

	// EnvKeychainMasterKey optionally supplies a 32-byte/hex/base64 master key
	// for the encrypted file fallback store.
	EnvKeychainMasterKey = "HUGO_KEYCHAIN_KEY"
)

// Backend performs low-level secret storage for one OS keychain or encrypted
// file fallback implementation. Keys are already validated by ports.ParseSecretRef.
type Backend interface {
	Name() string
	Get(ctx context.Context, key string) (string, error)
	Put(ctx context.Context, key, value string) error
	Delete(ctx context.Context, key string) error
}

// Store implements ports.Secrets for the `keychain:` scheme, optionally
// delegating non-`keychain:` schemes (e.g. `env:`, `gsm:`) to a fallback
// ports.Secrets store.
type Store struct {
	service     string
	fallbackDir string
	fileKey     []byte
	goos        string
	runner      CommandRunner
	lookupEnv   func(string) (string, bool)
	statPath    func(string) (os.FileInfo, error)
	lookPath    func(string) (string, error)
	forceFile   bool

	backend     Backend
	nonKeychain ports.Secrets
}

var _ ports.Secrets = (*Store)(nil)

// Option configures a keychain Store.
type Option func(*Store)

// WithService sets the OS keychain service namespace (default "ai.hugo.vault").
// Names containing whitespace or control characters are ignored.
func WithService(service string) Option {
	return func(s *Store) {
		trimmed := strings.TrimSpace(service)
		if trimmed == "" {
			return
		}
		for i := 0; i < len(trimmed); i++ {
			if trimmed[i] <= 0x20 || trimmed[i] == 0x7f {
				return
			}
		}
		s.service = trimmed
	}
}

// WithFallbackDir sets the directory for the AES-256-GCM encrypted file
// fallback store (used on headless Linux or when OS keychain is unavailable).
func WithFallbackDir(dir string) Option {
	return func(s *Store) {
		s.fallbackDir = strings.TrimSpace(dir)
	}
}

// WithFileKey supplies an explicit master key for the encrypted file fallback.
func WithFileKey(key []byte) Option {
	return func(s *Store) {
		if len(key) > 0 {
			s.fileKey = append([]byte(nil), key...)
		}
	}
}

// WithFallbackSecrets delegates non-`keychain:` secret references (`env:`, `gsm:`)
// to next so Store can act as a unified ports.Secrets implementation.
func WithFallbackSecrets(next ports.Secrets) Option {
	return func(s *Store) {
		s.nonKeychain = next
	}
}

// WithBackend injects a specific Backend implementation (primarily for tests).
func WithBackend(b Backend) Option {
	return func(s *Store) {
		s.backend = b
	}
}

// WithForceEncryptedFile bypasses native OS keychain detection and always uses
// the AES-256-GCM encrypted file store.
func WithForceEncryptedFile(force bool) Option {
	return func(s *Store) {
		s.forceFile = force
	}
}

// WithCommandRunner overrides subprocess execution (for cross-platform tests).
func WithCommandRunner(r CommandRunner) Option {
	return func(s *Store) {
		if r != nil {
			s.runner = r
		}
	}
}

// WithPlatform overrides GOOS, LookPath, LookupEnv, and Stat (for tests).
func WithPlatform(
	goos string,
	lookPath func(string) (string, error),
	lookupEnv func(string) (string, bool),
	statPath func(string) (os.FileInfo, error),
) Option {
	return func(s *Store) {
		if goos != "" {
			s.goos = goos
		}
		if lookPath != nil {
			s.lookPath = lookPath
		}
		if lookupEnv != nil {
			s.lookupEnv = lookupEnv
		}
		if statPath != nil {
			s.statPath = statPath
		}
	}
}

// New constructs a cross-platform keychain Store, probing the native OS
// keychain when available and falling back to an AES-256-GCM encrypted file
// store on headless Linux or when HUGO_DISABLE_OS_KEYCHAIN is set.
func New(opts ...Option) (*Store, error) {
	s := &Store{
		service:   DefaultServiceName,
		goos:      runtime.GOOS,
		runner:    execCommandRunner{},
		lookupEnv: os.LookupEnv,
		statPath:  os.Stat,
		lookPath:  defaultLookPath,
	}
	for _, opt := range opts {
		if opt != nil {
			opt(s)
		}
	}

	if s.backend == nil {
		b, err := s.selectBackend()
		if err != nil {
			return nil, err
		}
		s.backend = b
	}
	return s, nil
}

// BackendName returns the active backend identifier (e.g. "macos-keychain",
// "linux-secret-tool", "windows-credman", "encrypted-file").
func (s *Store) BackendName() string {
	if s == nil || s.backend == nil {
		return ""
	}
	return s.backend.Name()
}

// Get implements ports.Secrets.
func (s *Store) Get(ctx context.Context, ref string) (string, error) {
	parsed, err := ports.ParseSecretRef(ref)
	if err != nil {
		return "", err
	}
	if parsed.Scheme != ports.SecretSchemeKeychain {
		if s.nonKeychain != nil {
			return s.nonKeychain.Get(ctx, ref)
		}
		return "", fmt.Errorf("%w: unsupported secret scheme %q for keychain store", ports.ErrInvalidSecretRef, parsed.Scheme)
	}
	if err := ctx.Err(); err != nil {
		return "", err
	}
	return s.backend.Get(ctx, parsed.Key)
}

// Put implements ports.Secrets.
func (s *Store) Put(ctx context.Context, ref, value string) error {
	parsed, err := ports.ParseSecretRef(ref)
	if err != nil {
		return err
	}
	if parsed.Scheme != ports.SecretSchemeKeychain {
		if s.nonKeychain != nil {
			return s.nonKeychain.Put(ctx, ref, value)
		}
		return fmt.Errorf("%w: unsupported secret scheme %q for keychain store", ports.ErrInvalidSecretRef, parsed.Scheme)
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	return s.backend.Put(ctx, parsed.Key, value)
}

// Delete removes a `keychain:` secret from the active backend.
func (s *Store) Delete(ctx context.Context, ref string) error {
	parsed, err := ports.ParseSecretRef(ref)
	if err != nil {
		return err
	}
	if parsed.Scheme != ports.SecretSchemeKeychain {
		return fmt.Errorf("%w: delete supports only keychain: references", ports.ErrInvalidSecretRef)
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	return s.backend.Delete(ctx, parsed.Key)
}

func (s *Store) selectBackend() (Backend, error) {
	if !s.forceFile && !s.isOSKeychainDisabled() {
		switch s.goos {
		case "darwin":
			if _, err := s.lookPath("security"); err == nil {
				return newMacOSBackend(s.service, s.runner), nil
			}
		case "linux":
			if s.hasLinuxSecretService() {
				return newLinuxSecretToolBackend(s.service, s.runner), nil
			}
		case "windows":
			if ps := s.findPowerShell(); ps != "" {
				return newWindowsCredManBackend(s.service, ps, s.runner), nil
			}
		}
	}

	dir := s.fallbackDir
	if dir == "" {
		var err error
		dir, err = defaultFallbackDir()
		if err != nil {
			return nil, err
		}
	}

	keyMaterial := s.fileKey
	if len(keyMaterial) == 0 && s.lookupEnv != nil {
		if envKey, ok := s.lookupEnv(EnvKeychainMasterKey); ok && strings.TrimSpace(envKey) != "" {
			keyMaterial = []byte(strings.TrimSpace(envKey))
		}
	}
	return NewEncryptedFileBackend(dir, s.service, keyMaterial)
}

func (s *Store) isOSKeychainDisabled() bool {
	if s.lookupEnv == nil {
		return false
	}
	v, ok := s.lookupEnv(EnvDisableOSKeychain)
	if !ok {
		return false
	}
	v = strings.ToLower(strings.TrimSpace(v))
	return v == "1" || v == "true" || v == "yes"
}

func (s *Store) hasLinuxSecretService() bool {
	if _, err := s.lookPath("secret-tool"); err != nil {
		return false
	}
	if s.lookupEnv != nil {
		if addr, ok := s.lookupEnv("DBUS_SESSION_BUS_ADDRESS"); ok && strings.TrimSpace(addr) != "" {
			return true
		}
	}
	busPath := fmt.Sprintf("/run/user/%d/bus", os.Getuid())
	if s.statPath != nil {
		if _, err := s.statPath(busPath); err == nil {
			return true
		}
	}
	return false
}

func (s *Store) findPowerShell() string {
	for _, bin := range []string{"powershell.exe", "pwsh.exe", "pwsh", "powershell"} {
		if p, err := s.lookPath(bin); err == nil && p != "" {
			return p
		}
	}
	return ""
}

func defaultFallbackDir() (string, error) {
	if base := strings.TrimSpace(os.Getenv("HUGO_DATA_DIR")); base != "" {
		return filepath.Join(filepath.Clean(base), "keychain"), nil
	}
	home, err := os.UserHomeDir()
	if err != nil || strings.TrimSpace(home) == "" {
		return "", errors.New("keychain: unable to resolve fallback directory")
	}
	return filepath.Join(home, ".hugo", "keychain"), nil
}
