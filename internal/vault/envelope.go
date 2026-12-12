// Package vault implements HUGO's encrypted login and credential vault
// (CAP-VAULT-CORE, CR-003, D-044): per-record AES-256-GCM DEK envelope
// encryption wrapped by GCP Cloud KMS or a local AEAD key ring with
// zero-downtime key rotation, companion key_escrow DEK sealing, strict origin
// binding, tenant-scoped ports.CredentialVault resolution, and live
// ports.SecretScrubber leak prevention.
package vault

import (
	"bytes"
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/ecdh"
	"crypto/hkdf"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha1"
	"crypto/sha256"
	"encoding/base32"
	"encoding/base64"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/hugo-ai/hugo/pkg/ports"
)

const (
	// DefaultKMSKeySecretRef is the canonical ports.Secrets reference for the
	// data-encryption KEK configuration (KMS_KEY_DATA in config/<env>.env / GSM).
	DefaultKMSKeySecretRef = "env:KMS_KEY_DATA"

	// DefaultLocalKeyVersion is the key version stamped when KMS_KEY_DATA holds
	// a single raw/hex/base64 local key rather than a versioned key ring.
	DefaultLocalKeyVersion = "local-v1"

	// DefaultGCPKMSEndpoint is the Cloud KMS v1 REST API base URL.
	DefaultGCPKMSEndpoint = "https://cloudkms.googleapis.com"

	dekSizeBytes         = 32
	gcmNonceSizeBytes    = 12
	envelopeFormatV1     = byte(1)
	localWrapFormatV1    = byte(1)
	escrowFormatV1       = byte(1)
	escrowPubKeyBytes    = 32
	minMasterKeyEntropy  = 16
	maxKMSResponseBytes  = 1 << 20 // 1 MiB
	defaultKMSTimeout    = 10 * time.Second
	defaultGCETokenSkew  = 60 * time.Second
	defaultGCEMetadataEP = "http://metadata.google.internal/computeMetadata/v1/instance/service-accounts/default/token"
)

var (
	// ErrInvalidCiphertext indicates an envelope blob is malformed or failed AEAD authentication.
	ErrInvalidCiphertext = errors.New("vault: invalid or corrupted ciphertext")

	// ErrUnknownKeyVersion indicates the key version referenced by a wrapped DEK is unavailable.
	ErrUnknownKeyVersion = errors.New("vault: unknown key version")

	// ErrInvalidKeyMaterial indicates KEK/DEK/escrow key material failed validation.
	ErrInvalidKeyMaterial = errors.New("vault: invalid key material")

	// ErrKMSUnavailable indicates the remote KMS wrapper returned an error or unreachable status.
	ErrKMSUnavailable = errors.New("vault: kms unavailable")
)

// KeyWrapper wraps and unwraps 32-byte per-record AES-256 DEKs under a KEK
// (either GCP Cloud KMS in cloud environments or a local AEAD key ring in
// local/dev and host environments).
type KeyWrapper interface {
	PrimaryKeyVersion() string
	WrapDEK(ctx context.Context, dek, aad []byte) (wrapped []byte, keyVersion string, err error)
	UnwrapDEK(ctx context.Context, keyVersion string, wrapped, aad []byte) (dek []byte, err error)
}

// SealedPayload holds the encrypted credential payload and wrapped per-record
// DEK persisted in the `credentials` table. Ciphertext and DEKWrapped never
// carry plaintext secret material.
type SealedPayload struct {
	Ciphertext []byte
	DEKWrapped []byte
	KeyVersion string
}

// EnvelopeCipher performs AES-256-GCM per-record DEK envelope encryption bound
// to `(account_id, credential_id)` AAD so ciphertext cannot be transplanted
// across tenants or credential rows.
type EnvelopeCipher struct {
	wrapper KeyWrapper
}

// NewEnvelopeCipher creates an EnvelopeCipher backed by wrapper.
func NewEnvelopeCipher(wrapper KeyWrapper) (*EnvelopeCipher, error) {
	if wrapper == nil {
		return nil, fmt.Errorf("%w: key wrapper is required", ErrInvalidKeyMaterial)
	}
	return &EnvelopeCipher{wrapper: wrapper}, nil
}

// Wrapper returns the underlying KeyWrapper.
func (e *EnvelopeCipher) Wrapper() KeyWrapper {
	if e == nil {
		return nil
	}
	return e.wrapper
}

// Seal encrypts payload with a fresh random 32-byte AES-256-GCM DEK and wraps
// that DEK with the active primary KEK version. Both the payload AEAD and DEK
// wrap bind `(accountID, credentialID)` in AAD.
func (e *EnvelopeCipher) Seal(ctx context.Context, accountID, credentialID string, payload map[string]string) (SealedPayload, error) {
	if e == nil || e.wrapper == nil {
		return SealedPayload{}, fmt.Errorf("%w: envelope cipher not configured", ErrInvalidKeyMaterial)
	}
	if strings.TrimSpace(accountID) == "" || strings.TrimSpace(credentialID) == "" {
		return SealedPayload{}, fmt.Errorf("%w: account_id and credential_id are required for AAD", ports.ErrInvalidInput)
	}
	if len(payload) == 0 {
		return SealedPayload{}, fmt.Errorf("%w: credential payload must not be empty", ports.ErrInvalidInput)
	}

	plainBytes, err := marshalCanonicalPayload(payload)
	if err != nil {
		return SealedPayload{}, err
	}
	defer zeroBytes(plainBytes)

	dek := make([]byte, dekSizeBytes)
	if _, err := io.ReadFull(rand.Reader, dek); err != nil {
		return SealedPayload{}, fmt.Errorf("vault: generate dek: %w", err)
	}
	defer zeroBytes(dek)

	payloadAAD := buildPayloadAAD(accountID, credentialID)
	ciphertext, err := encryptAES256GCM(dek, plainBytes, payloadAAD, envelopeFormatV1)
	if err != nil {
		return SealedPayload{}, fmt.Errorf("vault: encrypt payload: %w", err)
	}

	dekAAD := buildDEKAAD(accountID, credentialID)
	wrappedDEK, keyVersion, err := e.wrapper.WrapDEK(ctx, dek, dekAAD)
	if err != nil {
		return SealedPayload{}, fmt.Errorf("vault: wrap dek: %w", err)
	}
	if strings.TrimSpace(keyVersion) == "" {
		return SealedPayload{}, fmt.Errorf("%w: key wrapper returned empty key version", ErrInvalidKeyMaterial)
	}

	return SealedPayload{
		Ciphertext: ciphertext,
		DEKWrapped: wrappedDEK,
		KeyVersion: keyVersion,
	}, nil
}

// Open unwraps the record DEK using keyVersion and decrypts the credential
// payload, verifying `(accountID, credentialID)` AAD on both layers.
func (e *EnvelopeCipher) Open(ctx context.Context, accountID, credentialID, keyVersion string, ciphertext, dekWrapped []byte) (map[string]string, error) {
	if e == nil || e.wrapper == nil {
		return nil, fmt.Errorf("%w: envelope cipher not configured", ErrInvalidKeyMaterial)
	}
	if strings.TrimSpace(accountID) == "" || strings.TrimSpace(credentialID) == "" {
		return nil, fmt.Errorf("%w: account_id and credential_id are required for AAD", ports.ErrInvalidInput)
	}
	if len(ciphertext) == 0 || len(dekWrapped) == 0 {
		return nil, ErrInvalidCiphertext
	}

	dekAAD := buildDEKAAD(accountID, credentialID)
	dek, err := e.wrapper.UnwrapDEK(ctx, keyVersion, dekWrapped, dekAAD)
	if err != nil {
		return nil, err
	}
	defer zeroBytes(dek)

	if len(dek) != dekSizeBytes {
		return nil, fmt.Errorf("%w: unwrapped dek length %d", ErrInvalidCiphertext, len(dek))
	}

	payloadAAD := buildPayloadAAD(accountID, credentialID)
	plainBytes, err := decryptAES256GCM(dek, ciphertext, payloadAAD, envelopeFormatV1)
	if err != nil {
		return nil, err
	}
	defer zeroBytes(plainBytes)

	var payload map[string]string
	if err := json.Unmarshal(plainBytes, &payload); err != nil {
		return nil, fmt.Errorf("%w: decode payload", ErrInvalidCiphertext)
	}
	if payload == nil {
		payload = map[string]string{}
	}
	return payload, nil
}

// RewrapDEK performs zero-downtime key rotation by unwrapping the record's DEK
// from oldKeyVersion and re-wrapping it under the wrapper's active primary key
// version without re-encrypting the payload ciphertext.
func (e *EnvelopeCipher) RewrapDEK(ctx context.Context, accountID, credentialID, oldKeyVersion string, dekWrapped []byte) (newWrapped []byte, newKeyVersion string, err error) {
	if e == nil || e.wrapper == nil {
		return nil, "", fmt.Errorf("%w: envelope cipher not configured", ErrInvalidKeyMaterial)
	}
	if strings.TrimSpace(accountID) == "" || strings.TrimSpace(credentialID) == "" {
		return nil, "", fmt.Errorf("%w: account_id and credential_id are required for AAD", ports.ErrInvalidInput)
	}
	if len(dekWrapped) == 0 {
		return nil, "", ErrInvalidCiphertext
	}

	dekAAD := buildDEKAAD(accountID, credentialID)
	dek, err := e.wrapper.UnwrapDEK(ctx, oldKeyVersion, dekWrapped, dekAAD)
	if err != nil {
		return nil, "", err
	}
	defer zeroBytes(dek)

	if len(dek) != dekSizeBytes {
		return nil, "", fmt.Errorf("%w: unwrapped dek length %d", ErrInvalidCiphertext, len(dek))
	}

	newWrapped, newKeyVersion, err = e.wrapper.WrapDEK(ctx, dek, dekAAD)
	if err != nil {
		return nil, "", fmt.Errorf("vault: rewrap dek: %w", err)
	}
	return newWrapped, newKeyVersion, nil
}

// UnwrapRecordDEK unwraps the raw 32-byte DEK so it can be sealed for an
// authorized companion device via SealDEKForEscrow. Callers MUST zero the
// returned slice immediately after use.
func (e *EnvelopeCipher) UnwrapRecordDEK(ctx context.Context, accountID, credentialID, keyVersion string, dekWrapped []byte) ([]byte, error) {
	if e == nil || e.wrapper == nil {
		return nil, fmt.Errorf("%w: envelope cipher not configured", ErrInvalidKeyMaterial)
	}
	if strings.TrimSpace(accountID) == "" || strings.TrimSpace(credentialID) == "" {
		return nil, fmt.Errorf("%w: account_id and credential_id are required for AAD", ports.ErrInvalidInput)
	}
	dek, err := e.wrapper.UnwrapDEK(ctx, keyVersion, dekWrapped, buildDEKAAD(accountID, credentialID))
	if err != nil {
		return nil, err
	}
	if len(dek) != dekSizeBytes {
		zeroBytes(dek)
		return nil, fmt.Errorf("%w: unwrapped dek length %d", ErrInvalidCiphertext, len(dek))
	}
	return dek, nil
}

// OpenWithDEK decrypts a credential payload using an already-unwrapped 32-byte
// DEK (for example, inside a companion after OpenDEKFromEscrow).
func OpenWithDEK(accountID, credentialID string, dek, ciphertext []byte) (map[string]string, error) {
	if strings.TrimSpace(accountID) == "" || strings.TrimSpace(credentialID) == "" {
		return nil, fmt.Errorf("%w: account_id and credential_id are required for AAD", ports.ErrInvalidInput)
	}
	if len(dek) != dekSizeBytes {
		return nil, fmt.Errorf("%w: dek must be %d bytes", ErrInvalidKeyMaterial, dekSizeBytes)
	}
	plainBytes, err := decryptAES256GCM(dek, ciphertext, buildPayloadAAD(accountID, credentialID), envelopeFormatV1)
	if err != nil {
		return nil, err
	}
	defer zeroBytes(plainBytes)

	var payload map[string]string
	if err := json.Unmarshal(plainBytes, &payload); err != nil {
		return nil, fmt.Errorf("%w: decode payload", ErrInvalidCiphertext)
	}
	if payload == nil {
		payload = map[string]string{}
	}
	return payload, nil
}

// --- Local AEAD Key Ring (local/dev/host KEK + zero-downtime key rotation) ---

// LocalKeyRing implements KeyWrapper using in-memory AES-256-GCM KEKs keyed by
// key version. Adding a new primary key rotates future wraps while older keys
// remain available for zero-downtime reads and RewrapDEK migrations.
type LocalKeyRing struct {
	mu      sync.RWMutex
	primary string
	keys    map[string][]byte
}

var _ KeyWrapper = (*LocalKeyRing)(nil)

// NewLocalKeyRing constructs a LocalKeyRing with the named primary version and
// initial key material map. Each value may be a raw 32-byte key, 64-char hex,
// base64-encoded key, or high-entropy string (>= 16 bytes, hashed to 32 bytes).
func NewLocalKeyRing(primaryVersion string, rawKeys map[string][]byte) (*LocalKeyRing, error) {
	primaryVersion = strings.TrimSpace(primaryVersion)
	if primaryVersion == "" {
		return nil, fmt.Errorf("%w: primary key version is required", ErrInvalidKeyMaterial)
	}
	if len(rawKeys) == 0 {
		return nil, fmt.Errorf("%w: at least one key is required", ErrInvalidKeyMaterial)
	}
	parsed := make(map[string][]byte, len(rawKeys))
	for ver, material := range rawKeys {
		v := strings.TrimSpace(ver)
		if v == "" {
			return nil, fmt.Errorf("%w: key version must not be empty", ErrInvalidKeyMaterial)
		}
		k, err := normalizeKEKBytes(material)
		if err != nil {
			for _, existing := range parsed {
				zeroBytes(existing)
			}
			return nil, fmt.Errorf("key %q: %w", v, err)
		}
		parsed[v] = k
	}
	if _, ok := parsed[primaryVersion]; !ok {
		for _, existing := range parsed {
			zeroBytes(existing)
		}
		return nil, fmt.Errorf("%w: primary key version %q missing from key map", ErrInvalidKeyMaterial, primaryVersion)
	}
	return &LocalKeyRing{
		primary: primaryVersion,
		keys:    parsed,
	}, nil
}

// NewLocalKeyRingFromString parses a KMS_KEY_DATA value into a LocalKeyRing.
// Supported formats:
//   - Single key: "<64-hex | base64 | >=16-byte secret>" -> primary "local-v1"
//   - Multi-key ring: "v2=<key2>,v1=<key1>" -> first entry is primary, all entries can unwrap
func NewLocalKeyRingFromString(raw string) (*LocalKeyRing, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return nil, fmt.Errorf("%w: KMS_KEY_DATA is empty", ErrInvalidKeyMaterial)
	}
	if strings.Contains(trimmed, "=") && !isBase64OnlyPadding(trimmed) {
		parts := strings.Split(trimmed, ",")
		keys := make(map[string][]byte, len(parts))
		var primary string
		for _, part := range parts {
			part = strings.TrimSpace(part)
			if part == "" {
				continue
			}
			ver, mat, ok := strings.Cut(part, "=")
			if !ok {
				return nil, fmt.Errorf("%w: malformed key ring entry", ErrInvalidKeyMaterial)
			}
			ver = strings.TrimSpace(ver)
			mat = strings.TrimSpace(mat)
			if ver == "" || mat == "" {
				return nil, fmt.Errorf("%w: key ring entry requires version and key", ErrInvalidKeyMaterial)
			}
			if _, dup := keys[ver]; dup {
				return nil, fmt.Errorf("%w: duplicate key version %q", ErrInvalidKeyMaterial, ver)
			}
			keys[ver] = []byte(mat)
			if primary == "" {
				primary = ver
			}
		}
		if primary == "" {
			return nil, fmt.Errorf("%w: empty key ring", ErrInvalidKeyMaterial)
		}
		return NewLocalKeyRing(primary, keys)
	}
	return NewLocalKeyRing(DefaultLocalKeyVersion, map[string][]byte{
		DefaultLocalKeyVersion: []byte(trimmed),
	})
}

// NewLocalKeyRingFromSecrets loads KMS_KEY_DATA through ports.Secrets. When
// ref is empty it defaults to DefaultKMSKeySecretRef ("env:KMS_KEY_DATA").
func NewLocalKeyRingFromSecrets(ctx context.Context, secrets ports.Secrets, ref string) (*LocalKeyRing, error) {
	if secrets == nil {
		return nil, fmt.Errorf("%w: secrets store is required", ErrInvalidKeyMaterial)
	}
	if strings.TrimSpace(ref) == "" {
		ref = DefaultKMSKeySecretRef
	}
	raw, err := secrets.Get(ctx, ref)
	if err != nil {
		return nil, fmt.Errorf("vault: load %s: %w", ref, err)
	}
	return NewLocalKeyRingFromString(raw)
}

// PrimaryKeyVersion returns the active primary key version used for WrapDEK.
func (r *LocalKeyRing) PrimaryKeyVersion() string {
	r.mu.RLock()
	defer r.mu.RUnlock()
	return r.primary
}

// AddKey registers a new key version in the ring. When makePrimary is true,
// future WrapDEK calls use version while existing wrapped DEKs continue to
// unwrap under prior versions (zero-downtime rotation).
func (r *LocalKeyRing) AddKey(version string, material []byte, makePrimary bool) error {
	version = strings.TrimSpace(version)
	if version == "" {
		return fmt.Errorf("%w: key version is required", ErrInvalidKeyMaterial)
	}
	key, err := normalizeKEKBytes(material)
	if err != nil {
		return err
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.keys == nil {
		r.keys = make(map[string][]byte)
	}
	if old, ok := r.keys[version]; ok {
		zeroBytes(old)
	}
	r.keys[version] = key
	if makePrimary || r.primary == "" {
		r.primary = version
	}
	return nil
}

// RetireKey removes a retired non-primary key version and zeroes its bytes.
func (r *LocalKeyRing) RetireKey(version string) error {
	version = strings.TrimSpace(version)
	r.mu.Lock()
	defer r.mu.Unlock()
	if version == r.primary {
		return fmt.Errorf("%w: cannot retire active primary key %q", ports.ErrConflict, version)
	}
	old, ok := r.keys[version]
	if !ok {
		return ErrUnknownKeyVersion
	}
	zeroBytes(old)
	delete(r.keys, version)
	return nil
}

// WrapDEK encrypts dek with the ring's active primary AES-256-GCM key, binding
// aad plus the selected key version.
func (r *LocalKeyRing) WrapDEK(ctx context.Context, dek, aad []byte) ([]byte, string, error) {
	if err := ctx.Err(); err != nil {
		return nil, "", err
	}
	if len(dek) != dekSizeBytes {
		return nil, "", fmt.Errorf("%w: dek must be %d bytes", ErrInvalidKeyMaterial, dekSizeBytes)
	}
	r.mu.RLock()
	ver := r.primary
	kek := append([]byte(nil), r.keys[ver]...)
	r.mu.RUnlock()
	defer zeroBytes(kek)

	if len(kek) != dekSizeBytes {
		return nil, "", ErrUnknownKeyVersion
	}

	versionedAAD := appendVersionToAAD(aad, ver)
	wrapped, err := encryptAES256GCM(kek, dek, versionedAAD, localWrapFormatV1)
	if err != nil {
		return nil, "", err
	}
	return wrapped, ver, nil
}

// UnwrapDEK decrypts wrapped using the key registered for keyVersion.
func (r *LocalKeyRing) UnwrapDEK(ctx context.Context, keyVersion string, wrapped, aad []byte) ([]byte, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	keyVersion = strings.TrimSpace(keyVersion)
	r.mu.RLock()
	kek := append([]byte(nil), r.keys[keyVersion]...)
	r.mu.RUnlock()
	defer zeroBytes(kek)

	if len(kek) != dekSizeBytes {
		return nil, fmt.Errorf("%w: %q", ErrUnknownKeyVersion, keyVersion)
	}

	versionedAAD := appendVersionToAAD(aad, keyVersion)
	dek, err := decryptAES256GCM(kek, wrapped, versionedAAD, localWrapFormatV1)
	if err != nil {
		return nil, err
	}
	if len(dek) != dekSizeBytes {
		zeroBytes(dek)
		return nil, ErrInvalidCiphertext
	}
	return dek, nil
}

// Close zeroes all in-memory KEK material held by the ring.
func (r *LocalKeyRing) Close() {
	if r == nil {
		return
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	for ver, key := range r.keys {
		zeroBytes(key)
		delete(r.keys, ver)
	}
	r.primary = ""
}

// --- GCP Cloud KMS v1 REST KeyWrapper ---

// GCPKMSConfig configures GCPKMSWrapper without external vendor SDKs.
type GCPKMSConfig struct {
	// KeyName is the Cloud KMS CryptoKey resource name:
	// projects/{project}/locations/{location}/keyRings/{ring}/cryptoKeys/{key}
	KeyName string
	// Endpoint overrides https://cloudkms.googleapis.com (for local fakes / tests).
	Endpoint string
	// HTTPClient optionally supplies the HTTP client used for KMS API calls.
	HTTPClient *http.Client
	// TokenSource returns an OAuth2 bearer token. Defaults to GOOGLE_OAUTH_ACCESS_TOKEN
	// or the GCE metadata server.
	TokenSource func(ctx context.Context) (string, error)
	// MetadataEndpoint overrides the GCE metadata URL (used in tests).
	MetadataEndpoint string
	// Now overrides time.Now (used in tests).
	Now func() time.Time
}

// GCPKMSWrapper implements KeyWrapper against the GCP Cloud KMS v1 REST API
// (:encrypt and :decrypt). Cloud KMS embeds the CryptoKeyVersion in its
// ciphertext, enabling zero-downtime key rotation automatically.
type GCPKMSWrapper struct {
	keyName     string
	endpoint    string
	client      *http.Client
	tokenSource func(ctx context.Context) (string, error)
	metadataEP  string
	now         func() time.Time

	tokenMu     sync.Mutex
	cachedToken string
	tokenExpiry time.Time
}

var _ KeyWrapper = (*GCPKMSWrapper)(nil)

// NewGCPKMSWrapper constructs a GCPKMSWrapper for cfg.KeyName.
func NewGCPKMSWrapper(cfg GCPKMSConfig) (*GCPKMSWrapper, error) {
	keyName := strings.TrimSpace(cfg.KeyName)
	if !IsGCPKMSKeyName(keyName) {
		return nil, fmt.Errorf("%w: invalid GCP KMS key resource name", ErrInvalidKeyMaterial)
	}
	ep := strings.TrimRight(strings.TrimSpace(cfg.Endpoint), "/")
	if ep == "" {
		ep = DefaultGCPKMSEndpoint
	}
	client := cfg.HTTPClient
	if client == nil {
		client = &http.Client{Timeout: defaultKMSTimeout}
	}
	metaEP := strings.TrimSpace(cfg.MetadataEndpoint)
	if metaEP == "" {
		metaEP = defaultGCEMetadataEP
	}
	nowFn := cfg.Now
	if nowFn == nil {
		nowFn = time.Now
	}
	w := &GCPKMSWrapper{
		keyName:     keyName,
		endpoint:    ep,
		client:      client,
		tokenSource: cfg.TokenSource,
		metadataEP:  metaEP,
		now:         nowFn,
	}
	if w.tokenSource == nil {
		w.tokenSource = w.defaultToken
	}
	return w, nil
}

// IsGCPKMSKeyName reports whether raw matches the Cloud KMS CryptoKey (or
// CryptoKeyVersion) resource path syntax.
func IsGCPKMSKeyName(raw string) bool {
	parts := strings.Split(strings.TrimSpace(raw), "/")
	if len(parts) != 8 && len(parts) != 10 {
		return false
	}
	if parts[0] != "projects" || parts[2] != "locations" || parts[4] != "keyRings" || parts[6] != "cryptoKeys" {
		return false
	}
	if len(parts) == 10 && parts[8] != "cryptoKeyVersions" {
		return false
	}
	for i := 1; i < len(parts); i += 2 {
		if parts[i] == "" || strings.ContainsAny(parts[i], " \t\r\n?#%") {
			return false
		}
	}
	return true
}

// PrimaryKeyVersion returns the configured Cloud KMS CryptoKey resource name.
// Each WrapDEK response returns the concrete CryptoKeyVersion name stamped by KMS.
func (w *GCPKMSWrapper) PrimaryKeyVersion() string {
	return w.keyName
}

// WrapDEK calls Cloud KMS `:encrypt` with the plaintext DEK and AAD.
func (w *GCPKMSWrapper) WrapDEK(ctx context.Context, dek, aad []byte) ([]byte, string, error) {
	if len(dek) != dekSizeBytes {
		return nil, "", fmt.Errorf("%w: dek must be %d bytes", ErrInvalidKeyMaterial, dekSizeBytes)
	}
	token, err := w.tokenSource(ctx)
	if err != nil {
		return nil, "", fmt.Errorf("%w: fetch kms access token: %w", ErrKMSUnavailable, err)
	}

	reqBody := struct {
		Plaintext                   string `json:"plaintext"`
		AdditionalAuthenticatedData string `json:"additionalAuthenticatedData,omitempty"`
	}{
		Plaintext:                   base64.StdEncoding.EncodeToString(dek),
		AdditionalAuthenticatedData: base64.StdEncoding.EncodeToString(aad),
	}
	bodyBytes, err := json.Marshal(reqBody)
	if err != nil {
		return nil, "", fmt.Errorf("vault: encode kms encrypt request: %w", err)
	}
	defer zeroBytes(bodyBytes)

	endpointURL := w.endpoint + "/v1/" + escapeKMSResourcePath(w.keyName) + ":encrypt"
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpointURL, bytes.NewReader(bodyBytes))
	if err != nil {
		return nil, "", fmt.Errorf("%w: build kms encrypt request", ErrKMSUnavailable)
	}
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Content-Type", "application/json")

	resp, err := w.client.Do(req)
	if err != nil {
		return nil, "", fmt.Errorf("%w: kms encrypt rpc failed", ErrKMSUnavailable)
	}
	defer resp.Body.Close()

	respBytes, err := io.ReadAll(io.LimitReader(resp.Body, maxKMSResponseBytes))
	if err != nil {
		return nil, "", fmt.Errorf("%w: read kms encrypt response", ErrKMSUnavailable)
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, "", fmt.Errorf("%w: kms encrypt returned status %d", ErrKMSUnavailable, resp.StatusCode)
	}

	var parsed struct {
		Name       string `json:"name"`
		Ciphertext string `json:"ciphertext"`
	}
	if err := json.Unmarshal(respBytes, &parsed); err != nil {
		return nil, "", fmt.Errorf("%w: decode kms encrypt response", ErrKMSUnavailable)
	}
	wrapped, err := base64.StdEncoding.DecodeString(parsed.Ciphertext)
	if err != nil || len(wrapped) == 0 {
		return nil, "", fmt.Errorf("%w: invalid kms ciphertext encoding", ErrKMSUnavailable)
	}
	version := strings.TrimSpace(parsed.Name)
	if version == "" {
		version = w.keyName
	}
	return wrapped, version, nil
}

// UnwrapDEK calls Cloud KMS `:decrypt` on the CryptoKey resource with AAD.
func (w *GCPKMSWrapper) UnwrapDEK(ctx context.Context, keyVersion string, wrapped, aad []byte) ([]byte, error) {
	if len(wrapped) == 0 {
		return nil, ErrInvalidCiphertext
	}
	token, err := w.tokenSource(ctx)
	if err != nil {
		return nil, fmt.Errorf("%w: fetch kms access token: %w", ErrKMSUnavailable, err)
	}

	// Cloud KMS :decrypt operates on the CryptoKey path (strip /cryptoKeyVersions/<n> if present).
	decryptKey := stripCryptoKeyVersion(w.keyName)
	if trimmedVer := strings.TrimSpace(keyVersion); trimmedVer != "" {
		// Ensure keyVersion belongs to the same configured CryptoKey so an untrusted DB row
		// cannot redirect decrypt calls to another project/key or local key version.
		if !IsGCPKMSKeyName(trimmedVer) || stripCryptoKeyVersion(trimmedVer) != decryptKey {
			return nil, fmt.Errorf("%w: key version does not belong to configured cryptoKey", ErrUnknownKeyVersion)
		}
	}

	reqBody := struct {
		Ciphertext                  string `json:"ciphertext"`
		AdditionalAuthenticatedData string `json:"additionalAuthenticatedData,omitempty"`
	}{
		Ciphertext:                  base64.StdEncoding.EncodeToString(wrapped),
		AdditionalAuthenticatedData: base64.StdEncoding.EncodeToString(aad),
	}
	bodyBytes, err := json.Marshal(reqBody)
	if err != nil {
		return nil, fmt.Errorf("vault: encode kms decrypt request: %w", err)
	}

	endpointURL := w.endpoint + "/v1/" + escapeKMSResourcePath(decryptKey) + ":decrypt"
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpointURL, bytes.NewReader(bodyBytes))
	if err != nil {
		return nil, fmt.Errorf("%w: build kms decrypt request", ErrKMSUnavailable)
	}
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Content-Type", "application/json")

	resp, err := w.client.Do(req)
	if err != nil {
		return nil, fmt.Errorf("%w: kms decrypt rpc failed", ErrKMSUnavailable)
	}
	defer resp.Body.Close()

	respBytes, err := io.ReadAll(io.LimitReader(resp.Body, maxKMSResponseBytes))
	if err != nil {
		return nil, fmt.Errorf("%w: read kms decrypt response", ErrKMSUnavailable)
	}
	defer zeroBytes(respBytes)

	if resp.StatusCode == http.StatusBadRequest {
		return nil, ErrInvalidCiphertext
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, fmt.Errorf("%w: kms decrypt returned status %d", ErrKMSUnavailable, resp.StatusCode)
	}

	var parsed struct {
		Plaintext string `json:"plaintext"`
	}
	if err := json.Unmarshal(respBytes, &parsed); err != nil {
		return nil, fmt.Errorf("%w: decode kms decrypt response", ErrKMSUnavailable)
	}
	dek, err := base64.StdEncoding.DecodeString(parsed.Plaintext)
	if err != nil || len(dek) != dekSizeBytes {
		zeroBytes(dek)
		return nil, ErrInvalidCiphertext
	}
	return dek, nil
}

func (w *GCPKMSWrapper) defaultToken(ctx context.Context) (string, error) {
	if tok := strings.TrimSpace(os.Getenv("GOOGLE_OAUTH_ACCESS_TOKEN")); tok != "" {
		return tok, nil
	}
	now := w.now()
	w.tokenMu.Lock()
	if w.cachedToken != "" && now.Add(defaultGCETokenSkew).Before(w.tokenExpiry) {
		tok := w.cachedToken
		w.tokenMu.Unlock()
		return tok, nil
	}
	w.tokenMu.Unlock()

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, w.metadataEP, nil)
	if err != nil {
		return "", err
	}
	req.Header.Set("Metadata-Flavor", "Google")
	resp, err := w.client.Do(req)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return "", fmt.Errorf("metadata server status %d", resp.StatusCode)
	}
	var payload struct {
		AccessToken string `json:"access_token"`
		ExpiresIn   int    `json:"expires_in"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 1<<16)).Decode(&payload); err != nil {
		return "", err
	}
	tok := strings.TrimSpace(payload.AccessToken)
	if tok == "" {
		return "", errors.New("empty access token from metadata server")
	}
	w.tokenMu.Lock()
	w.cachedToken = tok
	w.tokenExpiry = now.Add(time.Duration(payload.ExpiresIn) * time.Second)
	w.tokenMu.Unlock()
	return tok, nil
}

// NewKeyWrapperFromSecrets resolves KMS_KEY_DATA (or kmsKeyRef) via secrets:
// if it is a Cloud KMS resource path (`projects/.../cryptoKeys/...`) it returns
// a GCPKMSWrapper; otherwise it builds a LocalKeyRing.
func NewKeyWrapperFromSecrets(ctx context.Context, secrets ports.Secrets, kmsKeyRef string) (KeyWrapper, error) {
	if secrets == nil {
		return nil, fmt.Errorf("%w: secrets store is required", ErrInvalidKeyMaterial)
	}
	if strings.TrimSpace(kmsKeyRef) == "" {
		kmsKeyRef = DefaultKMSKeySecretRef
	}
	raw, err := secrets.Get(ctx, kmsKeyRef)
	if err != nil {
		return nil, fmt.Errorf("vault: load %s: %w", kmsKeyRef, err)
	}
	trimmed := strings.TrimSpace(raw)
	if IsGCPKMSKeyName(trimmed) {
		return NewGCPKMSWrapper(GCPKMSConfig{KeyName: trimmed})
	}
	return NewLocalKeyRingFromString(trimmed)
}

// --- Companion key_escrow DEK sealing (X25519 + HKDF-SHA256 + AES-256-GCM) ---

// GenerateEscrowKeyPair creates a fresh X25519 key pair for a companion device
// to receive wrapped credential DEKs via `key_escrow` (D-044).
func GenerateEscrowKeyPair() (pubKey, privKey []byte, err error) {
	priv, err := ecdh.X25519().GenerateKey(rand.Reader)
	if err != nil {
		return nil, nil, fmt.Errorf("vault: generate escrow keypair: %w", err)
	}
	return priv.PublicKey().Bytes(), priv.Bytes(), nil
}

// SealDEKForEscrow wraps a 32-byte credential DEK to a companion device's
// X25519 public key, binding `(accountID, deviceID, credentialID)` into both
// HKDF derivation info and AES-256-GCM AAD so an escrowed DEK cannot be opened
// by another device, tenant, or credential row.
func SealDEKForEscrow(dek, recipientPub []byte, accountID, deviceID, credentialID string) ([]byte, error) {
	if len(dek) != dekSizeBytes {
		return nil, fmt.Errorf("%w: dek must be %d bytes", ErrInvalidKeyMaterial, dekSizeBytes)
	}
	if strings.TrimSpace(accountID) == "" || strings.TrimSpace(deviceID) == "" || strings.TrimSpace(credentialID) == "" {
		return nil, fmt.Errorf("%w: account_id, device_id, and credential_id are required", ports.ErrInvalidInput)
	}
	peerPub, err := ecdh.X25519().NewPublicKey(recipientPub)
	if err != nil {
		return nil, fmt.Errorf("%w: invalid recipient x25519 public key", ErrInvalidKeyMaterial)
	}
	ephPriv, err := ecdh.X25519().GenerateKey(rand.Reader)
	if err != nil {
		return nil, fmt.Errorf("vault: generate ephemeral key: %w", err)
	}
	ephPubBytes := ephPriv.PublicKey().Bytes()

	shared, err := ephPriv.ECDH(peerPub)
	if err != nil {
		return nil, fmt.Errorf("%w: ecdh exchange failed", ErrInvalidKeyMaterial)
	}
	defer zeroBytes(shared)

	salt := make([]byte, 0, len(ephPubBytes)+len(recipientPub))
	salt = append(salt, ephPubBytes...)
	salt = append(salt, recipientPub...)
	aad := buildEscrowAAD(accountID, deviceID, credentialID)

	wrapKey, err := hkdf.Key(sha256.New, shared, salt, string(aad), dekSizeBytes)
	if err != nil {
		return nil, fmt.Errorf("vault: derive escrow wrap key: %w", err)
	}
	defer zeroBytes(wrapKey)

	enc, err := encryptAES256GCM(wrapKey, dek, aad, escrowFormatV1)
	if err != nil {
		return nil, fmt.Errorf("vault: encrypt escrow dek: %w", err)
	}
	// Format: [1B version][32B ephemeral X25519 pub][12B nonce][ciphertext+16B tag]
	out := make([]byte, 0, 1+escrowPubKeyBytes+len(enc)-1)
	out = append(out, escrowFormatV1)
	out = append(out, ephPubBytes...)
	out = append(out, enc[1:]...)
	return out, nil
}

// OpenDEKFromEscrow unseals a companion `key_escrow` blob with the device's
// X25519 private key, verifying `(accountID, deviceID, credentialID)` binding.
func OpenDEKFromEscrow(escrowBlob, recipientPriv []byte, accountID, deviceID, credentialID string) ([]byte, error) {
	if strings.TrimSpace(accountID) == "" || strings.TrimSpace(deviceID) == "" || strings.TrimSpace(credentialID) == "" {
		return nil, fmt.Errorf("%w: account_id, device_id, and credential_id are required", ports.ErrInvalidInput)
	}
	minLen := 1 + escrowPubKeyBytes + gcmNonceSizeBytes + 16
	if len(escrowBlob) < minLen || escrowBlob[0] != escrowFormatV1 {
		return nil, ErrInvalidCiphertext
	}
	priv, err := ecdh.X25519().NewPrivateKey(recipientPriv)
	if err != nil {
		return nil, fmt.Errorf("%w: invalid x25519 private key", ErrInvalidKeyMaterial)
	}
	ephPubBytes := escrowBlob[1 : 1+escrowPubKeyBytes]
	ephPub, err := ecdh.X25519().NewPublicKey(ephPubBytes)
	if err != nil {
		return nil, ErrInvalidCiphertext
	}
	shared, err := priv.ECDH(ephPub)
	if err != nil {
		return nil, ErrInvalidCiphertext
	}
	defer zeroBytes(shared)

	pubBytes := priv.PublicKey().Bytes()
	salt := make([]byte, 0, len(ephPubBytes)+len(pubBytes))
	salt = append(salt, ephPubBytes...)
	salt = append(salt, pubBytes...)
	aad := buildEscrowAAD(accountID, deviceID, credentialID)

	wrapKey, err := hkdf.Key(sha256.New, shared, salt, string(aad), dekSizeBytes)
	if err != nil {
		return nil, fmt.Errorf("vault: derive escrow wrap key: %w", err)
	}
	defer zeroBytes(wrapKey)

	enc := make([]byte, 0, 1+len(escrowBlob)-(1+escrowPubKeyBytes))
	enc = append(enc, escrowFormatV1)
	enc = append(enc, escrowBlob[1+escrowPubKeyBytes:]...)

	dek, err := decryptAES256GCM(wrapKey, enc, aad, escrowFormatV1)
	if err != nil {
		return nil, ErrInvalidCiphertext
	}
	if len(dek) != dekSizeBytes {
		zeroBytes(dek)
		return nil, ErrInvalidCiphertext
	}
	return dek, nil
}

// --- RFC 6238 TOTP code generation from totp_seed ---

// GenerateTOTP computes a standard 6-digit RFC 6238 HMAC-SHA1 TOTP code with a
// 30-second time step from a Base32-encoded totp_seed inside the vault daemon
// without ever exposing the raw seed to the model.
func GenerateTOTP(seed string, at time.Time) (string, error) {
	cleaned := strings.ToUpper(strings.ReplaceAll(strings.ReplaceAll(strings.TrimSpace(seed), " ", ""), "-", ""))
	if cleaned == "" {
		return "", fmt.Errorf("%w: totp_seed is empty", ports.ErrInvalidInput)
	}
	key, err := base32.StdEncoding.WithPadding(base32.NoPadding).DecodeString(strings.TrimRight(cleaned, "="))
	if err != nil || len(key) == 0 {
		return "", fmt.Errorf("%w: invalid base32 totp_seed", ports.ErrInvalidInput)
	}
	defer zeroBytes(key)

	if at.IsZero() {
		at = time.Now().UTC()
	}
	step := uint64(at.UTC().Unix() / 30)
	var counter [8]byte
	binary.BigEndian.PutUint64(counter[:], step)

	mac := hmac.New(sha1.New, key)
	_, _ = mac.Write(counter[:])
	sum := mac.Sum(nil)

	offset := sum[len(sum)-1] & 0x0f
	code := (uint32(sum[offset]&0x7f) << 24) |
		(uint32(sum[offset+1]) << 16) |
		(uint32(sum[offset+2]) << 8) |
		uint32(sum[offset+3])
	return fmt.Sprintf("%06d", code%1_000_000), nil
}

// --- Internal cryptographic helpers ---

func encryptAES256GCM(key, plaintext, aad []byte, version byte) ([]byte, error) {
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
	out = append(out, version)
	out = append(out, nonce...)
	out = gcm.Seal(out, nonce, plaintext, aad)
	return out, nil
}

func decryptAES256GCM(key, blob, aad []byte, expectedVersion byte) ([]byte, error) {
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, ErrInvalidCiphertext
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return nil, ErrInvalidCiphertext
	}
	minLen := 1 + gcm.NonceSize() + gcm.Overhead()
	if len(blob) < minLen || blob[0] != expectedVersion {
		return nil, ErrInvalidCiphertext
	}
	nonce := blob[1 : 1+gcm.NonceSize()]
	sealed := blob[1+gcm.NonceSize():]
	plain, err := gcm.Open(nil, nonce, sealed, aad)
	if err != nil {
		return nil, ErrInvalidCiphertext
	}
	return plain, nil
}

func buildPayloadAAD(accountID, credentialID string) []byte {
	return []byte("hugo-vault-payload:v1\x00" + accountID + "\x00" + credentialID)
}

func buildDEKAAD(accountID, credentialID string) []byte {
	return []byte("hugo-vault-dek:v1\x00" + accountID + "\x00" + credentialID)
}

func buildEscrowAAD(accountID, deviceID, credentialID string) []byte {
	return []byte("hugo-key-escrow:v1\x00" + accountID + "\x00" + deviceID + "\x00" + credentialID)
}

func appendVersionToAAD(aad []byte, version string) []byte {
	out := make([]byte, 0, len(aad)+1+len(version))
	out = append(out, aad...)
	out = append(out, 0)
	out = append(out, version...)
	return out
}

func marshalCanonicalPayload(payload map[string]string) ([]byte, error) {
	keys := make([]string, 0, len(payload))
	for k := range payload {
		if strings.TrimSpace(k) == "" {
			return nil, fmt.Errorf("%w: credential payload contains empty key", ports.ErrInvalidInput)
		}
		keys = append(keys, k)
	}
	sort.Strings(keys)

	var buf bytes.Buffer
	buf.WriteByte('{')
	for i, k := range keys {
		if i > 0 {
			buf.WriteByte(',')
		}
		kb, err := json.Marshal(k)
		if err != nil {
			return nil, err
		}
		vb, err := json.Marshal(payload[k])
		if err != nil {
			return nil, err
		}
		buf.Write(kb)
		buf.WriteByte(':')
		buf.Write(vb)
	}
	buf.WriteByte('}')
	return buf.Bytes(), nil
}

func normalizeKEKBytes(material []byte) ([]byte, error) {
	if len(material) == 0 {
		return nil, fmt.Errorf("%w: empty key material", ErrInvalidKeyMaterial)
	}
	// Accept raw 32-byte binary key directly unless it looks like a 64-byte hex string.
	if len(material) == dekSizeBytes && !isPrintableText(material) {
		out := make([]byte, dekSizeBytes)
		copy(out, material)
		return out, nil
	}

	raw := strings.TrimSpace(string(material))
	if raw == "" {
		return nil, fmt.Errorf("%w: empty key material", ErrInvalidKeyMaterial)
	}
	if len(raw) == 64 {
		if decoded, err := hex.DecodeString(raw); err == nil && len(decoded) == dekSizeBytes {
			return decoded, nil
		}
	}
	for _, enc := range []*base64.Encoding{
		base64.StdEncoding,
		base64.RawStdEncoding,
		base64.URLEncoding,
		base64.RawURLEncoding,
	} {
		if decoded, err := enc.DecodeString(raw); err == nil && len(decoded) == dekSizeBytes {
			return decoded, nil
		}
	}
	if len(material) == dekSizeBytes {
		out := make([]byte, dekSizeBytes)
		copy(out, material)
		return out, nil
	}
	if len(raw) < minMasterKeyEntropy {
		return nil, fmt.Errorf("%w: key material too short (need >= %d bytes)", ErrInvalidKeyMaterial, minMasterKeyEntropy)
	}
	sum := sha256.Sum256([]byte(raw))
	out := make([]byte, dekSizeBytes)
	copy(out, sum[:])
	return out, nil
}

func isPrintableText(b []byte) bool {
	for _, c := range b {
		if c < 0x20 || c > 0x7e {
			return false
		}
	}
	return true
}

func isBase64OnlyPadding(s string) bool {
	// A bare base64 string only has '=' at the very end (1 or 2 chars) and no ','.
	if strings.Contains(s, ",") {
		return false
	}
	idx := strings.IndexByte(s, '=')
	if idx < 0 {
		return true
	}
	rest := s[idx:]
	return (rest == "=" || rest == "==") && idx >= 16
}

func stripCryptoKeyVersion(resource string) string {
	parts := strings.Split(strings.TrimSpace(resource), "/")
	if len(parts) == 10 && parts[8] == "cryptoKeyVersions" {
		return strings.Join(parts[:8], "/")
	}
	return strings.TrimSpace(resource)
}

func escapeKMSResourcePath(resource string) string {
	parts := strings.Split(strings.TrimSpace(resource), "/")
	for i, p := range parts {
		parts[i] = url.PathEscape(p)
	}
	return strings.Join(parts, "/")
}

func zeroBytes(b []byte) {
	for i := range b {
		b[i] = 0
	}
}
