package cli

import (
	"context"
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"github.com/hugo-ai/hugo/internal/plugins/install"
	"github.com/hugo-ai/hugo/pkg/ports"
)

const (
	// PublisherPrivateKeySecretRef stores the user's Ed25519 publisher signing
	// private key (PKCS#8 PEM) in ports.Secrets.
	PublisherPrivateKeySecretRef = "keychain:hugo/publisher_private_key"

	// PublisherKeyIDSecretRef stores the active publisher key's non-secret
	// fingerprint identifier.
	PublisherKeyIDSecretRef = "keychain:hugo/publisher_key_id"

	// PublisherNamespaceSecretRef stores the optional publisher namespace/id.
	PublisherNamespaceSecretRef = "keychain:hugo/publisher_namespace"

	// LocalPackPrivateKeySecretRef stores a local-only Ed25519 dev signing key
	// used by `hugo plugin pack` when no publisher key has been configured yet.
	// `hugo plugin publish` explicitly refuses to publish with this key so
	// unconfigured publishers always fail closed with exit code 2 (AC-2).
	LocalPackPrivateKeySecretRef = "keychain:hugo/plugin_local_private_key"

	// AddPublisherKeyCommand is the CLI command surfaced whenever `publish`
	// runs without a configured publisher signing key (AC-2).
	AddPublisherKeyCommand = "hugo plugin key add"

	maxKeyFileBytes int64 = 16 * 1024
	revokedSentinel       = "__HUGO_REVOKED__"
)

// ErrNoPublisherKey indicates no publisher Ed25519 signing key is configured.
var ErrNoPublisherKey = fmt.Errorf("%w: no publisher signing key configured", ports.ErrNotFound)

// SigningKey holds a resolved Ed25519 signing key and non-secret metadata.
type SigningKey struct {
	PrivateKey  ed25519.PrivateKey
	PublicKey   ed25519.PublicKey
	KeyID       string
	Publisher   string
	IsPublisher bool
}

// KeyFingerprint returns a deterministic, non-secret identifier derived from an
// Ed25519 public key (`ed25519:<16-hex>`).
func KeyFingerprint(pub ed25519.PublicKey) string {
	sum := sha256.Sum256(pub)
	return "ed25519:" + hex.EncodeToString(sum[:8])
}

// LoadPrivateKeyFile reads and parses an Ed25519 private key file (PKCS#8 PEM,
// base64, hex, or raw 32/64-byte encoding), rejecting symlinks and oversized files.
func LoadPrivateKeyFile(path string) (ed25519.PrivateKey, error) {
	raw, err := readBoundedRegularFile(path, maxKeyFileBytes)
	if err != nil {
		return nil, fmt.Errorf("read private key: %w", err)
	}
	priv, err := install.ParsePrivateKey(raw)
	if err != nil {
		return nil, fmt.Errorf("parse private key: %w", err)
	}
	return priv, nil
}

// LoadPublicKeyFile reads and parses an Ed25519 public key file (PKIX PEM,
// base64, hex, or raw 32-byte encoding), rejecting symlinks and oversized files.
func LoadPublicKeyFile(path string) (ed25519.PublicKey, error) {
	raw, err := readBoundedRegularFile(path, maxKeyFileBytes)
	if err != nil {
		return nil, fmt.Errorf("read public key: %w", err)
	}
	pub, err := install.ParsePublicKey(raw)
	if err != nil {
		return nil, fmt.Errorf("parse public key: %w", err)
	}
	return pub, nil
}

// ResolvePublisherKey locates an explicitly configured publisher Ed25519
// signing key from --key, HUGO_PUBLISHER_KEY_FILE, or ports.Secrets
// (PublisherPrivateKeySecretRef). It never falls back to LocalPackPrivateKeySecretRef.
func ResolvePublisherKey(ctx context.Context, secrets ports.Secrets, keyPath string, envGet func(string) string) (*SigningKey, error) {
	path := strings.TrimSpace(keyPath)
	if path == "" && envGet != nil {
		path = strings.TrimSpace(envGet("HUGO_PUBLISHER_KEY_FILE"))
	}
	if path != "" {
		priv, err := LoadPrivateKeyFile(path)
		if err != nil {
			return nil, err
		}
		pub := priv.Public().(ed25519.PublicKey)
		publisher := readOptionalSecret(ctx, secrets, PublisherNamespaceSecretRef)
		return &SigningKey{
			PrivateKey:  priv,
			PublicKey:   pub,
			KeyID:       KeyFingerprint(pub),
			Publisher:   publisher,
			IsPublisher: true,
		}, nil
	}

	if secrets == nil {
		return nil, ErrNoPublisherKey
	}
	raw, err := secrets.Get(ctx, PublisherPrivateKeySecretRef)
	if err != nil {
		if errors.Is(err, ports.ErrNotFound) {
			return nil, ErrNoPublisherKey
		}
		return nil, fmt.Errorf("load publisher signing key: %w", err)
	}
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" || trimmed == revokedSentinel {
		return nil, ErrNoPublisherKey
	}
	priv, err := install.ParsePrivateKey([]byte(trimmed))
	if err != nil {
		return nil, fmt.Errorf("parse stored publisher signing key: %w", err)
	}
	pub := priv.Public().(ed25519.PublicKey)
	keyID := readOptionalSecret(ctx, secrets, PublisherKeyIDSecretRef)
	if keyID == "" {
		keyID = KeyFingerprint(pub)
	}
	publisher := readOptionalSecret(ctx, secrets, PublisherNamespaceSecretRef)
	return &SigningKey{
		PrivateKey:  priv,
		PublicKey:   pub,
		KeyID:       keyID,
		Publisher:   publisher,
		IsPublisher: true,
	}, nil
}

// ResolveOrCreatePackKey returns the configured publisher signing key when
// present; otherwise it loads or generates a local Ed25519 pack signing key
// stored in ports.Secrets so `hugo plugin pack` produces a verifiable `.sig`
// without counting as a registered publisher key.
func ResolveOrCreatePackKey(ctx context.Context, secrets ports.Secrets, keyPath string, envGet func(string) string) (*SigningKey, error) {
	if sk, err := ResolvePublisherKey(ctx, secrets, keyPath, envGet); err == nil {
		return sk, nil
	} else if !errors.Is(err, ErrNoPublisherKey) {
		return nil, err
	}

	if secrets != nil {
		if raw, err := secrets.Get(ctx, LocalPackPrivateKeySecretRef); err == nil {
			trimmed := strings.TrimSpace(raw)
			if trimmed != "" && trimmed != revokedSentinel {
				priv, parseErr := install.ParsePrivateKey([]byte(trimmed))
				if parseErr != nil {
					return nil, fmt.Errorf("parse local pack signing key: %w", parseErr)
				}
				pub := priv.Public().(ed25519.PublicKey)
				return &SigningKey{
					PrivateKey:  priv,
					PublicKey:   pub,
					KeyID:       KeyFingerprint(pub),
					IsPublisher: false,
				}, nil
			}
		} else if !errors.Is(err, ports.ErrNotFound) {
			return nil, fmt.Errorf("load local pack signing key: %w", err)
		}
	}

	pub, priv, err := install.GenerateKeyPair()
	if err != nil {
		return nil, err
	}
	if secrets != nil {
		pemBytes, err := install.EncodePrivateKeyPEM(priv)
		if err != nil {
			return nil, err
		}
		if err := secrets.Put(ctx, LocalPackPrivateKeySecretRef, string(pemBytes)); err != nil {
			return nil, fmt.Errorf("store local pack signing key: %w", err)
		}
	}
	return &SigningKey{
		PrivateKey:  priv,
		PublicKey:   pub,
		KeyID:       KeyFingerprint(pub),
		IsPublisher: false,
	}, nil
}

// CandidatePublicKeys returns all known Ed25519 public keys from ports.Secrets
// (publisher key first, then local pack key) for signature verification.
func CandidatePublicKeys(ctx context.Context, secrets ports.Secrets) []ed25519.PublicKey {
	if secrets == nil {
		return nil
	}
	var out []ed25519.PublicKey
	for _, ref := range []string{PublisherPrivateKeySecretRef, LocalPackPrivateKeySecretRef} {
		raw, err := secrets.Get(ctx, ref)
		if err != nil {
			continue
		}
		trimmed := strings.TrimSpace(raw)
		if trimmed == "" || trimmed == revokedSentinel {
			continue
		}
		priv, err := install.ParsePrivateKey([]byte(trimmed))
		if err != nil {
			continue
		}
		out = append(out, priv.Public().(ed25519.PublicKey))
	}
	return out
}

// StorePublisherKey saves priv (as PKCS#8 PEM) plus non-secret key metadata
// into secrets.
func StorePublisherKey(ctx context.Context, secrets ports.Secrets, priv ed25519.PrivateKey, publisher string) (string, string, error) {
	if secrets == nil {
		return "", "", fmt.Errorf("%w: secret store is required", ports.ErrInvalidInput)
	}
	if len(priv) != ed25519.PrivateKeySize {
		return "", "", fmt.Errorf("%w: invalid ed25519 private key", ports.ErrInvalidInput)
	}
	privPEM, err := install.EncodePrivateKeyPEM(priv)
	if err != nil {
		return "", "", err
	}
	pub := priv.Public().(ed25519.PublicKey)
	pubPEM, err := install.EncodePublicKeyPEM(pub)
	if err != nil {
		return "", "", err
	}
	keyID := KeyFingerprint(pub)
	if err := secrets.Put(ctx, PublisherPrivateKeySecretRef, string(privPEM)); err != nil {
		return "", "", fmt.Errorf("store publisher private key: %w", err)
	}
	if err := secrets.Put(ctx, PublisherKeyIDSecretRef, keyID); err != nil {
		return "", "", fmt.Errorf("store publisher key id: %w", err)
	}
	if ns := strings.TrimSpace(publisher); ns != "" {
		if err := secrets.Put(ctx, PublisherNamespaceSecretRef, ns); err != nil {
			return "", "", fmt.Errorf("store publisher namespace: %w", err)
		}
	}
	return keyID, string(pubPEM), nil
}

func readOptionalSecret(ctx context.Context, secrets ports.Secrets, ref string) string {
	if secrets == nil {
		return ""
	}
	v, err := secrets.Get(ctx, ref)
	if err != nil {
		return ""
	}
	v = strings.TrimSpace(v)
	if v == "" || v == revokedSentinel {
		return ""
	}
	return v
}

func readBoundedRegularFile(path string, maxBytes int64) ([]byte, error) {
	clean := filepath.Clean(strings.TrimSpace(path))
	if clean == "" || clean == "." {
		return nil, fmt.Errorf("%w: file path is required", ports.ErrInvalidInput)
	}
	info, err := os.Lstat(clean)
	if err != nil {
		return nil, err
	}
	if info.Mode()&os.ModeSymlink != 0 {
		return nil, fmt.Errorf("%w: symlink is not allowed", ports.ErrInvalidInput)
	}
	if !info.Mode().IsRegular() {
		return nil, fmt.Errorf("%w: expected a regular file", ports.ErrInvalidInput)
	}
	if info.Size() > maxBytes {
		return nil, fmt.Errorf("%w: file exceeds %d bytes", ports.ErrInvalidInput, maxBytes)
	}
	f, err := os.Open(clean)
	if err != nil {
		return nil, err
	}
	defer func() { _ = f.Close() }()
	data, err := io.ReadAll(io.LimitReader(f, maxBytes+1))
	if err != nil {
		return nil, err
	}
	if int64(len(data)) > maxBytes {
		return nil, fmt.Errorf("%w: file exceeds %d bytes", ports.ErrInvalidInput, maxBytes)
	}
	return data, nil
}

// LocalKeychainStore mirrors cmd/hugo/core's owner-only 0600 file store under
// `<dataDir>/keychain/` so `hugo plugin` persists keys cleanly when no custom
// ports.Secrets implementation is injected.
type LocalKeychainStore struct {
	Dir string
}

func (s *LocalKeychainStore) pathFor(ref string) (string, error) {
	parsed, err := ports.ParseSecretRef(ref)
	if err != nil {
		return "", err
	}
	if parsed.Scheme != ports.SecretSchemeKeychain {
		return "", fmt.Errorf("%w: unsupported secret scheme", ports.ErrInvalidInput)
	}
	name := base64.RawURLEncoding.EncodeToString([]byte(parsed.Key)) + ".secret"
	return filepath.Join(s.Dir, name), nil
}

// Get reads a stored secret reference from `<Dir>/<base64url(key)>.secret`.
func (s *LocalKeychainStore) Get(_ context.Context, ref string) (string, error) {
	p, err := s.pathFor(ref)
	if err != nil {
		return "", err
	}
	data, err := os.ReadFile(p)
	if errors.Is(err, os.ErrNotExist) {
		return "", ports.ErrNotFound
	}
	if err != nil {
		return "", err
	}
	v := strings.TrimSpace(string(data))
	if v == "" || v == revokedSentinel {
		return "", ports.ErrNotFound
	}
	return v, nil
}

// Put writes value to `<Dir>/<base64url(key)>.secret` atomically with 0600 permissions.
func (s *LocalKeychainStore) Put(_ context.Context, ref, value string) error {
	p, err := s.pathFor(ref)
	if err != nil {
		return err
	}
	if strings.TrimSpace(value) == "" {
		return fmt.Errorf("%w: empty secret value", ports.ErrInvalidInput)
	}
	if err := os.MkdirAll(s.Dir, 0o700); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(s.Dir, ".secret-*")
	if err != nil {
		return err
	}
	tmpName := tmp.Name()
	if err := tmp.Chmod(0o600); err != nil {
		_ = tmp.Close()
		_ = os.Remove(tmpName)
		return err
	}
	if _, err := io.WriteString(tmp, value+"\n"); err != nil {
		_ = tmp.Close()
		_ = os.Remove(tmpName)
		return err
	}
	if err := tmp.Close(); err != nil {
		_ = os.Remove(tmpName)
		return err
	}
	return os.Rename(tmpName, p)
}
