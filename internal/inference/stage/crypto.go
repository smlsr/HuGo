// Package stage implements the short-TTL KMS/AEAD-encrypted Redis prompt
// staging cache (pkg/ports/modelselect.StagedPromptStore) for F22 two-step
// zero-reupload cloud execution (D-067).
package stage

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
	// local/cloud data envelope encryption KEK (docs/spec/CONFIG-KEYS.md: KMS_KEY_DATA).
	DefaultKMSKeySecretRef = "env:KMS_KEY_DATA"

	envelopeVersion1 byte = 0x01
	dekSizeBytes          = 32
	gcmNonceSize          = 12
	gcmTagSize            = 16
	bindingTagHexLen      = 64
)

var (
	// ErrCipherAuthFailed is returned when envelope decryption or AAD
	// authentication fails. Its fixed text never exposes plaintext or keys.
	ErrCipherAuthFailed = errors.New("stage: envelope authentication failed")

	// ErrKMSUnavailable is returned when KMS_KEY_DATA cannot be resolved or is
	// uninitialized. Its fixed text never exposes secret values.
	ErrKMSUnavailable = errors.New("stage: kms key unavailable")
)

// StageBinding identifies the exact 4-tuple bound to both the Redis Lua
// compare-and-delete prefix and the AEAD AAD (D-067).
type StageBinding struct {
	AccountID      string
	ConversationID string
	ActorUserID    string
	SelectionID    string
}

// Validate checks that every tuple component is non-empty and safe for Redis
// key composition.
func (b StageBinding) Validate() error {
	if b.AccountID == "" || b.ConversationID == "" || b.ActorUserID == "" || b.SelectionID == "" {
		return fmt.Errorf("%w: account_id, conversation_id, actor_user_id, and selection_id are required", ports.ErrInvalidInput)
	}
	if strings.ContainsAny(b.AccountID, " \t\r\n") || strings.ContainsAny(b.SelectionID, " \t\r\n") {
		return fmt.Errorf("%w: account_id and selection_id must not contain whitespace or control characters", ports.ErrInvalidInput)
	}
	return nil
}

// BindingTag computes the deterministic 64-char lowercase hex SHA-256 tag over
// the length-prefixed 4-tuple for atomic Redis Lua compare-and-delete checks.
func (b StageBinding) BindingTag() string {
	sum := sha256.Sum256(encodeCanonicalAAD("hugo:stage:bind:v1", b))
	return hex.EncodeToString(sum[:])
}

// DEKAAD returns the domain-separated canonical AAD bound when wrapping the
// per-entry 256-bit DEK.
func (b StageBinding) DEKAAD() []byte {
	return encodeCanonicalAAD("hugo:stage:dek:v1", b)
}

// PayloadAAD returns the domain-separated canonical AAD bound when encrypting
// the staged prompt payload.
func (b StageBinding) PayloadAAD() []byte {
	return encodeCanonicalAAD("hugo:stage:payload:v1", b)
}

// encodeCanonicalAAD builds an injective, length-prefixed byte slice over
// domain and the 4-tuple (account_id, conversation_id, actor_user_id, selection_id).
func encodeCanonicalAAD(domain string, b StageBinding) []byte {
	fields := [4]string{b.AccountID, b.ConversationID, b.ActorUserID, b.SelectionID}
	total := len(domain) + 1
	for _, f := range fields {
		total += 4 + len(f)
	}
	buf := make([]byte, 0, total)
	buf = append(buf, domain...)
	buf = append(buf, 0x00)
	var lenBuf [4]byte
	for _, f := range fields {
		binary.BigEndian.PutUint32(lenBuf[:], uint32(len(f)))
		buf = append(buf, lenBuf[:]...)
		buf = append(buf, f...)
	}
	return buf
}

// KeyWrapper wraps and unwraps 32-byte per-record AES-256-GCM DEKs with AAD.
// Local environments wrap via AES-256-GCM over KMS_KEY_DATA; cloud environments
// can inject a Cloud KMS wrapper without changing the Redis envelope format.
type KeyWrapper interface {
	WrapDEK(ctx context.Context, aad []byte, dek []byte) ([]byte, error)
	UnwrapDEK(ctx context.Context, aad []byte, wrappedDEK []byte) ([]byte, error)
}

// EnvelopeCipher seals and opens staged prompt records with per-record DEKs
// bound to StageBinding as AAD.
type EnvelopeCipher interface {
	Seal(ctx context.Context, binding StageBinding, plaintext []byte) ([]byte, error)
	Open(ctx context.Context, binding StageBinding, ciphertext []byte) ([]byte, error)
}

// EnvelopeAADCipher implements EnvelopeCipher using random per-record 256-bit
// AES-GCM DEKs wrapped by a KeyWrapper.
type EnvelopeAADCipher struct {
	wrapper KeyWrapper
}

var _ EnvelopeCipher = (*EnvelopeAADCipher)(nil)

// NewEnvelopeCipher returns an EnvelopeAADCipher backed by wrapper.
func NewEnvelopeCipher(wrapper KeyWrapper) (*EnvelopeAADCipher, error) {
	if wrapper == nil {
		return nil, fmt.Errorf("%w: key wrapper must not be nil", ports.ErrInvalidInput)
	}
	return &EnvelopeAADCipher{wrapper: wrapper}, nil
}

// Seal generates a fresh 32-byte DEK, wraps it with binding.DEKAAD(), encrypts
// plaintext with AES-256-GCM under binding.PayloadAAD(), and returns a
// versioned binary envelope. Plaintext and key material never appear in errors.
func (c *EnvelopeAADCipher) Seal(ctx context.Context, binding StageBinding, plaintext []byte) ([]byte, error) {
	if err := binding.Validate(); err != nil {
		return nil, err
	}
	dek := make([]byte, dekSizeBytes)
	if _, err := io.ReadFull(rand.Reader, dek); err != nil {
		return nil, errors.New("stage: generate data encryption key failed")
	}
	defer zeroBytes(dek)

	wrappedDEK, err := c.wrapper.WrapDEK(ctx, binding.DEKAAD(), dek)
	if err != nil {
		return nil, fmt.Errorf("stage: wrap data encryption key: %w", err)
	}
	if len(wrappedDEK) == 0 || len(wrappedDEK) > 0xFFFF {
		return nil, errors.New("stage: wrapped data encryption key has invalid length")
	}

	block, err := aes.NewCipher(dek)
	if err != nil {
		return nil, errors.New("stage: initialize cipher failed")
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return nil, errors.New("stage: initialize aead failed")
	}

	nonce := make([]byte, gcm.NonceSize())
	if _, err := io.ReadFull(rand.Reader, nonce); err != nil {
		return nil, errors.New("stage: generate nonce failed")
	}
	sealed := gcm.Seal(nil, nonce, plaintext, binding.PayloadAAD())

	// Format: version(1) || len(wrappedDEK)(2 big-endian) || wrappedDEK || nonce(12) || sealed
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

// Open unwraps the DEK and authenticates/decrypts ciphertext under binding.
// Any corruption, key mismatch, or tampered AAD fails closed with ErrCipherAuthFailed.
func (c *EnvelopeAADCipher) Open(ctx context.Context, binding StageBinding, ciphertext []byte) ([]byte, error) {
	if err := binding.Validate(); err != nil {
		return nil, err
	}
	if len(ciphertext) < 1+2+gcmNonceSize+gcmTagSize {
		return nil, ErrCipherAuthFailed
	}
	if ciphertext[0] != envelopeVersion1 {
		return nil, ErrCipherAuthFailed
	}
	wrappedLen := int(binary.BigEndian.Uint16(ciphertext[1:3]))
	headerEnd := 3 + wrappedLen
	if wrappedLen == 0 || len(ciphertext) < headerEnd+gcmNonceSize+gcmTagSize {
		return nil, ErrCipherAuthFailed
	}

	wrappedDEK := ciphertext[3:headerEnd]
	nonce := ciphertext[headerEnd : headerEnd+gcmNonceSize]
	sealed := ciphertext[headerEnd+gcmNonceSize:]

	dek, err := c.wrapper.UnwrapDEK(ctx, binding.DEKAAD(), wrappedDEK)
	if err != nil {
		if errors.Is(err, ErrKMSUnavailable) {
			return nil, err
		}
		return nil, ErrCipherAuthFailed
	}
	defer zeroBytes(dek)
	if len(dek) != dekSizeBytes {
		return nil, ErrCipherAuthFailed
	}

	block, err := aes.NewCipher(dek)
	if err != nil {
		return nil, ErrCipherAuthFailed
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return nil, ErrCipherAuthFailed
	}

	plaintext, err := gcm.Open(nil, nonce, sealed, binding.PayloadAAD())
	if err != nil {
		return nil, ErrCipherAuthFailed
	}
	return plaintext, nil
}

// NewSecretKMSWrapper returns an AES-256-GCM KeyWrapper whose 32-byte KEK is
// resolved from secrets using secretRef (defaulting to env:KMS_KEY_DATA).
// If the resolved value is itself a gsm:<id> reference, it is expanded once
// through secrets.
func NewSecretKMSWrapper(secrets ports.Secrets, secretRef string) (KeyWrapper, error) {
	if secrets == nil {
		return nil, fmt.Errorf("%w: secrets store must not be nil", ports.ErrInvalidInput)
	}
	ref := strings.TrimSpace(secretRef)
	if ref == "" {
		ref = DefaultKMSKeySecretRef
	}
	return &secretKMSWrapper{secrets: secrets, secretRef: ref}, nil
}

// NewStaticKMSWrapper constructs a KeyWrapper from a 32-byte KEK (useful in
// deterministic unit tests and local bootstrap).
func NewStaticKMSWrapper(kek []byte) (KeyWrapper, error) {
	key, err := normalizeKEKBytes(kek)
	if err != nil {
		return nil, err
	}
	return &staticKMSWrapper{kek: key}, nil
}

type secretKMSWrapper struct {
	secrets   ports.Secrets
	secretRef string
}

func (w *secretKMSWrapper) WrapDEK(ctx context.Context, aad []byte, dek []byte) ([]byte, error) {
	kek, err := w.loadKEK(ctx)
	if err != nil {
		return nil, err
	}
	defer zeroBytes(kek)
	return wrapDEKWithAESGCM(kek, aad, dek)
}

func (w *secretKMSWrapper) UnwrapDEK(ctx context.Context, aad []byte, wrappedDEK []byte) ([]byte, error) {
	kek, err := w.loadKEK(ctx)
	if err != nil {
		return nil, err
	}
	defer zeroBytes(kek)
	return unwrapDEKWithAESGCM(kek, aad, wrappedDEK)
}

func (w *secretKMSWrapper) loadKEK(ctx context.Context) ([]byte, error) {
	raw, err := w.secrets.Get(ctx, w.secretRef)
	if err != nil {
		return nil, ErrKMSUnavailable
	}
	trimmed := strings.TrimSpace(raw)
	if len(trimmed) >= 4 && strings.EqualFold(trimmed[:4], string(ports.SecretSchemeGSM)+":") {
		gsmID := strings.TrimSpace(trimmed[4:])
		if gsmID == "" {
			return nil, ErrKMSUnavailable
		}
		expanded, gsmErr := w.secrets.Get(ctx, string(ports.SecretSchemeGSM)+":"+gsmID)
		if gsmErr != nil {
			return nil, ErrKMSUnavailable
		}
		trimmed = strings.TrimSpace(expanded)
	}
	if trimmed == "" || (strings.HasPrefix(trimmed, "__GENERATE") && strings.HasSuffix(trimmed, "__")) {
		return nil, ErrKMSUnavailable
	}
	return parseKEKString(trimmed), nil
}

type staticKMSWrapper struct {
	kek []byte
}

func (w *staticKMSWrapper) WrapDEK(_ context.Context, aad []byte, dek []byte) ([]byte, error) {
	return wrapDEKWithAESGCM(w.kek, aad, dek)
}

func (w *staticKMSWrapper) UnwrapDEK(_ context.Context, aad []byte, wrappedDEK []byte) ([]byte, error) {
	return unwrapDEKWithAESGCM(w.kek, aad, wrappedDEK)
}

func wrapDEKWithAESGCM(kek, aad, dek []byte) ([]byte, error) {
	if len(dek) != dekSizeBytes {
		return nil, errors.New("stage: invalid dek length")
	}
	block, err := aes.NewCipher(kek)
	if err != nil {
		return nil, errors.New("stage: initialize kek cipher failed")
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return nil, errors.New("stage: initialize kek aead failed")
	}
	nonce := make([]byte, gcm.NonceSize())
	if _, err := io.ReadFull(rand.Reader, nonce); err != nil {
		return nil, errors.New("stage: generate kek nonce failed")
	}
	return gcm.Seal(nonce, nonce, dek, aad), nil
}

func unwrapDEKWithAESGCM(kek, aad, wrapped []byte) ([]byte, error) {
	block, err := aes.NewCipher(kek)
	if err != nil {
		return nil, ErrCipherAuthFailed
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return nil, ErrCipherAuthFailed
	}
	ns := gcm.NonceSize()
	if len(wrapped) < ns+gcm.Overhead() {
		return nil, ErrCipherAuthFailed
	}
	dek, err := gcm.Open(nil, wrapped[:ns], wrapped[ns:], aad)
	if err != nil {
		return nil, ErrCipherAuthFailed
	}
	return dek, nil
}

func parseKEKString(raw string) []byte {
	if decoded, err := hex.DecodeString(raw); err == nil && len(decoded) == dekSizeBytes {
		return decoded
	}
	for _, enc := range []*base64.Encoding{
		base64.StdEncoding,
		base64.RawStdEncoding,
		base64.URLEncoding,
		base64.RawURLEncoding,
	} {
		if decoded, err := enc.DecodeString(raw); err == nil && len(decoded) == dekSizeBytes {
			return decoded
		}
	}
	if len(raw) == dekSizeBytes {
		return []byte(raw)
	}
	sum := sha256.Sum256([]byte(raw))
	return sum[:]
}

func normalizeKEKBytes(in []byte) ([]byte, error) {
	if len(in) != dekSizeBytes {
		return nil, fmt.Errorf("%w: kek must be %d bytes", ports.ErrInvalidInput, dekSizeBytes)
	}
	cp := make([]byte, dekSizeBytes)
	copy(cp, in)
	return cp, nil
}

func zeroBytes(b []byte) {
	for i := range b {
		b[i] = 0
	}
}
