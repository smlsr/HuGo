package keychain

import (
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/hkdf"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync"

	"github.com/hugo-ai/hugo/pkg/ports"
)

const (
	fileFormatV1   = byte(1)
	fileKeySize    = 32
	masterKeyFile  = ".master.key"
	fileDirPerm    = 0o700
	fileSecretPerm = 0o600
	minKeyEntropy  = 16
)

// EncryptedFileBackend stores keychain secrets as individual AES-256-GCM
// encrypted files (`0600` in a `0700` directory) for headless Linux companions
// and environments without a native OS keychain daemon. Each file's AAD binds
// `(service, key)` so ciphertext cannot be swapped across secret names.
type EncryptedFileBackend struct {
	mu      sync.Mutex
	dir     string
	service string
	key     []byte
}

var _ Backend = (*EncryptedFileBackend)(nil)

// NewEncryptedFileBackend creates or opens an AES-256-GCM encrypted fallback
// directory. When masterKeyMaterial is nil/empty, it loads or generates a
// per-install random 32-byte key in `<dir>/.master.key` (`0600`) and binds it
// via HKDF-SHA256 to the service name and local machine identity.
func NewEncryptedFileBackend(dir, service string, masterKeyMaterial []byte) (*EncryptedFileBackend, error) {
	dir = strings.TrimSpace(dir)
	if dir == "" {
		return nil, fmt.Errorf("%w: encrypted fallback dir is required", ports.ErrInvalidInput)
	}
	service = strings.TrimSpace(service)
	if service == "" {
		service = DefaultServiceName
	}
	if err := os.MkdirAll(dir, fileDirPerm); err != nil {
		return nil, fmt.Errorf("keychain(file): create dir: %w", err)
	}
	// Tighten permissions if directory already existed with broader mode.
	_ = os.Chmod(dir, fileDirPerm)

	var baseKey []byte
	var err error
	if len(masterKeyMaterial) > 0 {
		baseKey, err = normalizeFileKey(masterKeyMaterial)
		if err != nil {
			return nil, err
		}
	} else {
		baseKey, err = loadOrCreateMasterKey(dir)
		if err != nil {
			return nil, err
		}
	}
	defer zeroBytes(baseKey)

	salt := buildMachineSalt(dir, service)
	derivedKey, err := hkdf.Key(sha256.New, baseKey, salt, "hugo-keychain-file-master:v1\x00"+service, fileKeySize)
	if err != nil {
		return nil, fmt.Errorf("keychain(file): derive master key: %w", err)
	}
	return &EncryptedFileBackend{
		dir:     dir,
		service: service,
		key:     derivedKey,
	}, nil
}

// Name returns "encrypted-file".
func (b *EncryptedFileBackend) Name() string { return "encrypted-file" }

// Dir returns the storage directory path.
func (b *EncryptedFileBackend) Dir() string { return b.dir }

// Get decrypts and returns the secret stored for key, or ports.ErrNotFound.
func (b *EncryptedFileBackend) Get(ctx context.Context, key string) (string, error) {
	if err := ctx.Err(); err != nil {
		return "", err
	}
	b.mu.Lock()
	defer b.mu.Unlock()

	blob, err := os.ReadFile(b.secretPath(key))
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return "", fmt.Errorf("%w: encrypted keychain key %q", ports.ErrNotFound, key)
		}
		return "", fmt.Errorf("keychain(file): read %q: %w", key, err)
	}
	plain, err := decryptFileBlob(b.key, blob, b.aad(key))
	if err != nil {
		return "", fmt.Errorf("keychain(file): decrypt %q failed", key)
	}
	defer zeroBytes(plain)
	return string(plain), nil
}

// Put encrypts value with AES-256-GCM and writes it atomically (`0600`) to disk.
func (b *EncryptedFileBackend) Put(ctx context.Context, key, value string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	b.mu.Lock()
	defer b.mu.Unlock()

	plain := []byte(value)
	defer zeroBytes(plain)

	blob, err := encryptFileBlob(b.key, plain, b.aad(key))
	if err != nil {
		return fmt.Errorf("keychain(file): encrypt %q failed", key)
	}
	if err := writeFileAtomic(b.secretPath(key), blob, fileSecretPerm); err != nil {
		return fmt.Errorf("keychain(file): write %q: %w", key, err)
	}
	return nil
}

// Delete removes the encrypted secret file for key.
func (b *EncryptedFileBackend) Delete(ctx context.Context, key string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	b.mu.Lock()
	defer b.mu.Unlock()

	if err := os.Remove(b.secretPath(key)); err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return fmt.Errorf("%w: encrypted keychain key %q", ports.ErrNotFound, key)
		}
		return fmt.Errorf("keychain(file): delete %q: %w", key, err)
	}
	return nil
}

// Close zeroes the in-memory derived master key.
func (b *EncryptedFileBackend) Close() {
	b.mu.Lock()
	defer b.mu.Unlock()
	zeroBytes(b.key)
	b.key = nil
}

func (b *EncryptedFileBackend) secretPath(key string) string {
	// Hash (service, key) into a fixed hex filename so arbitrary keychain keys
	// (e.g. "hugod/install_token") can never escape b.dir.
	sum := sha256.Sum256([]byte(b.service + "\x00" + key))
	return filepath.Join(b.dir, hex.EncodeToString(sum[:])+".enc")
}

func (b *EncryptedFileBackend) aad(key string) []byte {
	return []byte("hugo-keychain-file:v1\x00" + b.service + "\x00" + key)
}

func loadOrCreateMasterKey(dir string) ([]byte, error) {
	path := filepath.Join(dir, masterKeyFile)
	existing, err := os.ReadFile(path)
	if err == nil {
		k, parseErr := normalizeFileKey(existing)
		zeroBytes(existing)
		if parseErr != nil {
			return nil, fmt.Errorf("keychain(file): invalid master key file: %w", parseErr)
		}
		return k, nil
	}
	if !errors.Is(err, os.ErrNotExist) {
		return nil, fmt.Errorf("keychain(file): read master key: %w", err)
	}

	raw := make([]byte, fileKeySize)
	if _, err := io.ReadFull(rand.Reader, raw); err != nil {
		return nil, fmt.Errorf("keychain(file): generate master key: %w", err)
	}
	encoded := []byte(hex.EncodeToString(raw))
	defer zeroBytes(encoded)

	if err := writeFileAtomic(path, encoded, fileSecretPerm); err != nil {
		zeroBytes(raw)
		return nil, fmt.Errorf("keychain(file): persist master key: %w", err)
	}
	return raw, nil
}

func buildMachineSalt(dir, service string) []byte {
	h := sha256.New()
	_, _ = h.Write([]byte("hugo-keychain-salt:v1\x00"))
	_, _ = h.Write([]byte(service))
	_, _ = h.Write([]byte{0})
	_, _ = h.Write([]byte(filepath.Clean(dir)))
	for _, idPath := range []string{"/etc/machine-id", "/var/lib/dbus/machine-id"} {
		if b, err := os.ReadFile(idPath); err == nil && len(b) > 0 {
			_, _ = h.Write([]byte{0})
			_, _ = h.Write(b)
			break
		}
	}
	return h.Sum(nil)
}

func normalizeFileKey(material []byte) ([]byte, error) {
	if len(material) == 0 {
		return nil, fmt.Errorf("%w: empty keychain master key", ports.ErrInvalidInput)
	}
	if len(material) == fileKeySize && !isASCIIPrintable(material) {
		out := make([]byte, fileKeySize)
		copy(out, material)
		return out, nil
	}
	raw := strings.TrimSpace(string(material))
	if raw == "" {
		return nil, fmt.Errorf("%w: empty keychain master key", ports.ErrInvalidInput)
	}
	if len(raw) == 64 {
		if decoded, err := hex.DecodeString(raw); err == nil && len(decoded) == fileKeySize {
			return decoded, nil
		}
	}
	for _, enc := range []*base64.Encoding{
		base64.StdEncoding,
		base64.RawStdEncoding,
		base64.URLEncoding,
		base64.RawURLEncoding,
	} {
		if decoded, err := enc.DecodeString(raw); err == nil && len(decoded) == fileKeySize {
			return decoded, nil
		}
	}
	if len(material) == fileKeySize {
		out := make([]byte, fileKeySize)
		copy(out, material)
		return out, nil
	}
	if len(raw) < minKeyEntropy {
		return nil, fmt.Errorf("%w: keychain master key too short", ports.ErrInvalidInput)
	}
	sum := sha256.Sum256([]byte(raw))
	out := make([]byte, fileKeySize)
	copy(out, sum[:])
	return out, nil
}

func isASCIIPrintable(b []byte) bool {
	for _, c := range b {
		if c < 0x20 || c > 0x7e {
			return false
		}
	}
	return true
}

func encryptFileBlob(key, plaintext, aad []byte) ([]byte, error) {
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, err
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return nil, err
	}
	nonce := make([]byte, gcm.NonceSize())
	if _, err := io.ReadFull(rand.Reader, nonce); err != nil {
		return nil, err
	}
	out := make([]byte, 0, 1+len(nonce)+len(plaintext)+gcm.Overhead())
	out = append(out, fileFormatV1)
	out = append(out, nonce...)
	return gcm.Seal(out, nonce, plaintext, aad), nil
}

func decryptFileBlob(key, blob, aad []byte) ([]byte, error) {
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, err
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return nil, err
	}
	minLen := 1 + gcm.NonceSize() + gcm.Overhead()
	if len(blob) < minLen || blob[0] != fileFormatV1 {
		return nil, errors.New("malformed encrypted blob")
	}
	nonce := blob[1 : 1+gcm.NonceSize()]
	return gcm.Open(nil, nonce, blob[1+gcm.NonceSize():], aad)
}

func writeFileAtomic(dst string, data []byte, perm os.FileMode) error {
	dir := filepath.Dir(dst)
	tmp, err := os.CreateTemp(dir, ".hugo-kc-*.tmp")
	if err != nil {
		return err
	}
	tmpPath := tmp.Name()
	cleanup := true
	defer func() {
		if cleanup {
			_ = os.Remove(tmpPath)
		}
	}()
	if err := tmp.Chmod(perm); err != nil {
		_ = tmp.Close()
		return err
	}
	if _, err := tmp.Write(data); err != nil {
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
	if err := os.Rename(tmpPath, dst); err != nil {
		return err
	}
	cleanup = false
	return nil
}

func zeroBytes(b []byte) {
	for i := range b {
		b[i] = 0
	}
}
