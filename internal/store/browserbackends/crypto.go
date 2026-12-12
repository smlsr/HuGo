package browserbackends

import (
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"strings"

	"github.com/hugo-ai/hugo/pkg/ports"
)

const (
	// DefaultKMSKeySecretRef is the default ports.Secrets reference for the
	// KMS token-encryption KEK (docs/spec/SCHEMA.md#0010_browser_backends: KMS_KEY_TOKENS).
	DefaultKMSKeySecretRef = "env:KMS_KEY_TOKENS"

	envelopeVersion1 byte = 0x01
	dekSizeBytes          = 32
	gcmNonceSize          = 12
	gcmTagSize            = 16
)

// EnvelopeCipher seals and opens per-tenant browser secret material
// (browser_backends.secret_enc and sign_in_requests.live_view_url_enc) using
// envelope encryption bound to (accountID, purpose) as authenticated associated
// data (AAD). Plaintext secrets and key material are never included in errors.
type EnvelopeCipher interface {
	Seal(ctx context.Context, accountID, purpose string, plaintext []byte) ([]byte, error)
	Open(ctx context.Context, accountID, purpose string, ciphertext []byte) ([]byte, error)
}

// KeyWrapper wraps and unwraps 32-byte per-record data encryption keys (DEKs).
// Local environments use AES-256-GCM over KMS_KEY_TOKENS; cloud environments
// can inject a Cloud KMS wrapper without changing the persisted envelope format.
type KeyWrapper interface {
	WrapDEK(ctx context.Context, accountID string, dek []byte) ([]byte, error)
	UnwrapDEK(ctx context.Context, accountID string, wrappedDEK []byte) ([]byte, error)
}

// EnvelopeAADCipher implements EnvelopeCipher with random per-record 256-bit
// AES-GCM DEKs wrapped by a KeyWrapper.
type EnvelopeAADCipher struct {
	wrapper KeyWrapper
}

var _ EnvelopeCipher = (*EnvelopeAADCipher)(nil)

// NewEnvelopeCipher returns an EnvelopeCipher backed by wrapper.
func NewEnvelopeCipher(wrapper KeyWrapper) (*EnvelopeAADCipher, error) {
	if wrapper == nil {
		return nil, fmt.Errorf("browserbackends: key wrapper must not be nil: %w", ports.ErrInvalidInput)
	}
	return &EnvelopeAADCipher{wrapper: wrapper}, nil
}

// NewSecretKMSWrapper returns a local AES-256-GCM KeyWrapper whose 32-byte KEK
// is resolved from secrets using secretRef (defaulting to DefaultKMSKeySecretRef).
func NewSecretKMSWrapper(secrets ports.Secrets, secretRef string) (KeyWrapper, error) {
	if secrets == nil {
		return nil, fmt.Errorf("browserbackends: secrets store must not be nil: %w", ports.ErrInvalidInput)
	}
	ref := strings.TrimSpace(secretRef)
	if ref == "" {
		ref = DefaultKMSKeySecretRef
	}
	if _, err := ports.ParseSecretRef(ref); err != nil {
		return nil, err
	}
	return &secretKMSWrapper{secrets: secrets, secretRef: ref}, nil
}

// NewStaticKMSWrapper constructs a KeyWrapper from a 32-byte KEK (or 64-char
// hex / base64-encoded 32-byte KEK), useful for tests and local bootstrap.
func NewStaticKMSWrapper(kek []byte) (KeyWrapper, error) {
	key, err := normalizeKEKBytes(kek)
	if err != nil {
		return nil, err
	}
	return &staticKMSWrapper{kek: key}, nil
}

// Seal generates a fresh 32-byte DEK, wraps it via the KeyWrapper, encrypts
// plaintext with AES-256-GCM bound to (accountID, purpose) via AAD, and returns
// a versioned binary envelope. Plaintext is never echoed in errors.
func (c *EnvelopeAADCipher) Seal(ctx context.Context, accountID, purpose string, plaintext []byte) ([]byte, error) {
	if strings.TrimSpace(accountID) == "" || strings.TrimSpace(purpose) == "" || len(plaintext) == 0 {
		return nil, fmt.Errorf("browserbackends: account_id, purpose, and plaintext are required: %w", ports.ErrInvalidInput)
	}
	dek := make([]byte, dekSizeBytes)
	if _, err := io.ReadFull(rand.Reader, dek); err != nil {
		return nil, errors.New("browserbackends: generate data encryption key failed")
	}
	defer zeroBytes(dek)

	wrappedDEK, err := c.wrapper.WrapDEK(ctx, accountID, dek)
	if err != nil {
		return nil, errors.New("browserbackends: wrap data encryption key failed")
	}
	if len(wrappedDEK) == 0 || len(wrappedDEK) > 0xFFFF {
		return nil, errors.New("browserbackends: wrapped data encryption key has invalid length")
	}

	block, err := aes.NewCipher(dek)
	if err != nil {
		return nil, errors.New("browserbackends: initialize cipher failed")
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return nil, errors.New("browserbackends: initialize aead failed")
	}

	nonce := make([]byte, gcm.NonceSize())
	if _, err := io.ReadFull(rand.Reader, nonce); err != nil {
		return nil, errors.New("browserbackends: generate nonce failed")
	}
	sealed := gcm.Seal(nil, nonce, plaintext, payloadAAD(accountID, purpose))

	// Binary envelope: version(1) || len(wrappedDEK)(2 BE) || wrappedDEK || nonce(12) || sealed
	out := make([]byte, 1+2+len(wrappedDEK)+len(nonce)+len(sealed))
	out[0] = envelopeVersion1
	binary.BigEndian.PutUint16(out[1:3], uint16(len(wrappedDEK)))
	offset := 3
	copy(out[offset:], wrappedDEK)
	offset += len(wrappedDEK)
	copy(out[offset:], nonce)
	offset += len(nonce)
	copy(out[offset:], sealed)
	return out, nil
}

// Open unwraps the DEK and authenticates/decrypts ciphertext for (accountID, purpose).
func (c *EnvelopeAADCipher) Open(ctx context.Context, accountID, purpose string, ciphertext []byte) ([]byte, error) {
	if strings.TrimSpace(accountID) == "" || strings.TrimSpace(purpose) == "" || len(ciphertext) < 1+2+gcmNonceSize+gcmTagSize {
		return nil, errors.New("browserbackends: invalid encrypted secret envelope")
	}
	if ciphertext[0] != envelopeVersion1 {
		return nil, errors.New("browserbackends: unsupported encrypted secret envelope version")
	}
	wrappedLen := int(binary.BigEndian.Uint16(ciphertext[1:3]))
	headerEnd := 3 + wrappedLen
	if wrappedLen == 0 || len(ciphertext) < headerEnd+gcmNonceSize+gcmTagSize {
		return nil, errors.New("browserbackends: truncated encrypted secret envelope")
	}
	wrappedDEK := ciphertext[3:headerEnd]
	nonce := ciphertext[headerEnd : headerEnd+gcmNonceSize]
	sealed := ciphertext[headerEnd+gcmNonceSize:]

	dek, err := c.wrapper.UnwrapDEK(ctx, accountID, wrappedDEK)
	if err != nil {
		return nil, errors.New("browserbackends: unwrap data encryption key failed")
	}
	defer zeroBytes(dek)

	block, err := aes.NewCipher(dek)
	if err != nil {
		return nil, errors.New("browserbackends: initialize cipher failed")
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return nil, errors.New("browserbackends: initialize aead failed")
	}
	plaintext, err := gcm.Open(nil, nonce, sealed, payloadAAD(accountID, purpose))
	if err != nil {
		return nil, errors.New("browserbackends: decrypt secret failed")
	}
	return plaintext, nil
}

type secretKMSWrapper struct {
	secrets   ports.Secrets
	secretRef string
}

func (w *secretKMSWrapper) WrapDEK(ctx context.Context, accountID string, dek []byte) ([]byte, error) {
	kek, err := w.loadKEK(ctx)
	if err != nil {
		return nil, err
	}
	defer zeroBytes(kek)
	return wrapDEKWithAESGCM(kek, accountID, dek)
}

func (w *secretKMSWrapper) UnwrapDEK(ctx context.Context, accountID string, wrappedDEK []byte) ([]byte, error) {
	kek, err := w.loadKEK(ctx)
	if err != nil {
		return nil, err
	}
	defer zeroBytes(kek)
	return unwrapDEKWithAESGCM(kek, accountID, wrappedDEK)
}

func (w *secretKMSWrapper) loadKEK(ctx context.Context) ([]byte, error) {
	raw, err := w.secrets.Get(ctx, w.secretRef)
	if err != nil {
		return nil, errors.New("browserbackends: load kms key failed")
	}
	return normalizeKEKBytes([]byte(raw))
}

type staticKMSWrapper struct {
	kek []byte
}

func (w *staticKMSWrapper) WrapDEK(_ context.Context, accountID string, dek []byte) ([]byte, error) {
	return wrapDEKWithAESGCM(w.kek, accountID, dek)
}

func (w *staticKMSWrapper) UnwrapDEK(_ context.Context, accountID string, wrappedDEK []byte) ([]byte, error) {
	return unwrapDEKWithAESGCM(w.kek, accountID, wrappedDEK)
}

func normalizeKEKBytes(raw []byte) ([]byte, error) {
	trimmed := strings.TrimSpace(string(raw))
	if trimmed == "" || strings.HasPrefix(trimmed, "__GENERATE_") {
		return nil, fmt.Errorf("browserbackends: invalid kms key material: %w", ports.ErrInvalidInput)
	}
	if len(raw) == dekSizeBytes {
		cp := make([]byte, dekSizeBytes)
		copy(cp, raw)
		return cp, nil
	}
	if len(trimmed) == dekSizeBytes*2 {
		if decoded, err := hex.DecodeString(trimmed); err == nil && len(decoded) == dekSizeBytes {
			return decoded, nil
		}
	}
	for _, enc := range []*base64.Encoding{
		base64.StdEncoding,
		base64.RawStdEncoding,
		base64.URLEncoding,
		base64.RawURLEncoding,
	} {
		if decoded, err := enc.DecodeString(trimmed); err == nil && len(decoded) == dekSizeBytes {
			return decoded, nil
		}
	}
	return nil, fmt.Errorf("browserbackends: kms key must decode to 32 bytes: %w", ports.ErrInvalidInput)
}

func wrapDEKWithAESGCM(kek []byte, accountID string, dek []byte) ([]byte, error) {
	if len(kek) != dekSizeBytes || len(dek) != dekSizeBytes {
		return nil, errors.New("browserbackends: invalid key length")
	}
	block, err := aes.NewCipher(kek)
	if err != nil {
		return nil, errors.New("browserbackends: initialize kek cipher failed")
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return nil, errors.New("browserbackends: initialize kek aead failed")
	}
	nonce := make([]byte, gcm.NonceSize())
	if _, err := io.ReadFull(rand.Reader, nonce); err != nil {
		return nil, errors.New("browserbackends: generate wrap nonce failed")
	}
	sealed := gcm.Seal(nil, nonce, dek, dekWrapAAD(accountID))
	out := make([]byte, len(nonce)+len(sealed))
	copy(out, nonce)
	copy(out[len(nonce):], sealed)
	return out, nil
}

func unwrapDEKWithAESGCM(kek []byte, accountID string, wrapped []byte) ([]byte, error) {
	if len(kek) != dekSizeBytes || len(wrapped) < gcmNonceSize+gcmTagSize {
		return nil, errors.New("browserbackends: invalid wrapped dek")
	}
	block, err := aes.NewCipher(kek)
	if err != nil {
		return nil, errors.New("browserbackends: initialize kek cipher failed")
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return nil, errors.New("browserbackends: initialize kek aead failed")
	}
	nonce := wrapped[:gcmNonceSize]
	sealed := wrapped[gcmNonceSize:]
	dek, err := gcm.Open(nil, nonce, sealed, dekWrapAAD(accountID))
	if err != nil || len(dek) != dekSizeBytes {
		return nil, errors.New("browserbackends: unwrap dek failed")
	}
	return dek, nil
}

func dekWrapAAD(accountID string) []byte {
	sum := sha256.Sum256([]byte("hugo:browserbackends:dek-wrap:v1|" + accountID))
	return sum[:]
}

func payloadAAD(accountID, purpose string) []byte {
	sum := sha256.Sum256([]byte("hugo:browserbackends:payload:v1|" + accountID + "|" + purpose))
	return sum[:]
}

func zeroBytes(b []byte) {
	for i := range b {
		b[i] = 0
	}
}
