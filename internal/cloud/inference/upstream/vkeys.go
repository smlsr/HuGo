package upstream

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
	"log/slog"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/hugo-ai/hugo/internal/buildinfo"
	"github.com/hugo-ai/hugo/internal/store/billing"
	"github.com/hugo-ai/hugo/pkg/ports"
)

const (
	// DefaultKMSKeySecretRef is the default ports.Secrets reference for the
	// local/cloud envelope encryption KEK (docs/spec/CONFIG-KEYS.md: KMS_KEY_DATA).
	DefaultKMSKeySecretRef = "env:KMS_KEY_DATA"

	// DefaultAccountBudgetMicros is the default Bifrost backstop cap ($100 USD)
	// applied when lazily minting a virtual key for an account without an
	// explicit cap.
	DefaultAccountBudgetMicros int64 = 100_000_000

	// DefaultVirtualKeyVerifyTTL bounds how long a persisted account virtual key
	// remains trusted in memory before VirtualKeyManager re-verifies it against
	// Bifrost's live governance list (GET /api/governance/virtual-keys).
	DefaultVirtualKeyVerifyTTL = 30 * time.Second

	envelopeVersion1 byte = 0x01
	dekSizeBytes          = 32
	gcmNonceSize          = 12
	releaseTimeout        = 5 * time.Second
)

// EnvelopeCipher seals and opens per-account virtual key secrets using envelope
// encryption bound to accountID as authenticated associated data (AAD).
type EnvelopeCipher interface {
	Seal(ctx context.Context, accountID string, plaintext []byte) ([]byte, error)
	Open(ctx context.Context, accountID string, ciphertext []byte) ([]byte, error)
}

// KeyWrapper wraps and unwraps 32-byte per-record data encryption keys (DEKs).
// Local environments use AES-256-GCM over KMS_KEY_DATA; cloud environments can
// inject a Cloud KMS wrapper without changing the virtual_keys ciphertext format.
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
		return nil, fmt.Errorf("%w: key wrapper must not be nil", ports.ErrInvalidInput)
	}
	return &EnvelopeAADCipher{wrapper: wrapper}, nil
}

// NewSecretKMSWrapper returns a local AES-256-GCM KeyWrapper whose 32-byte KEK
// is resolved from secrets using secretRef (defaulting to DefaultKMSKeySecretRef).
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
// tests and local bootstrap).
func NewStaticKMSWrapper(kek []byte) (KeyWrapper, error) {
	key, err := normalizeKEKBytes(kek)
	if err != nil {
		return nil, err
	}
	return &staticKMSWrapper{kek: key}, nil
}

// Seal generates a fresh 32-byte DEK, wraps it via the KeyWrapper, encrypts
// plaintext with AES-256-GCM bound to accountID via AAD, and returns a
// versioned binary envelope. Plaintext is never echoed in errors.
func (c *EnvelopeAADCipher) Seal(ctx context.Context, accountID string, plaintext []byte) ([]byte, error) {
	if accountID == "" || len(plaintext) == 0 {
		return nil, fmt.Errorf("%w: account_id and plaintext are required", ports.ErrInvalidInput)
	}
	dek := make([]byte, dekSizeBytes)
	if _, err := io.ReadFull(rand.Reader, dek); err != nil {
		return nil, errors.New("vkeys: generate data encryption key failed")
	}
	defer zeroBytes(dek)

	wrappedDEK, err := c.wrapper.WrapDEK(ctx, accountID, dek)
	if err != nil {
		return nil, errors.New("vkeys: wrap data encryption key failed")
	}
	if len(wrappedDEK) == 0 || len(wrappedDEK) > 0xFFFF {
		return nil, errors.New("vkeys: wrapped data encryption key has invalid length")
	}

	block, err := aes.NewCipher(dek)
	if err != nil {
		return nil, errors.New("vkeys: initialize cipher failed")
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return nil, errors.New("vkeys: initialize aead failed")
	}

	nonce := make([]byte, gcm.NonceSize())
	if _, err := io.ReadFull(rand.Reader, nonce); err != nil {
		return nil, errors.New("vkeys: generate nonce failed")
	}
	sealed := gcm.Seal(nil, nonce, plaintext, secretAAD(accountID))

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

// Open unwraps the DEK and authenticates/decrypts ciphertext for accountID.
func (c *EnvelopeAADCipher) Open(ctx context.Context, accountID string, ciphertext []byte) ([]byte, error) {
	if accountID == "" || len(ciphertext) < 1+2+gcmNonceSize+16 {
		return nil, errors.New("vkeys: invalid encrypted virtual key envelope")
	}
	if ciphertext[0] != envelopeVersion1 {
		return nil, errors.New("vkeys: unsupported encrypted virtual key envelope version")
	}
	wrappedLen := int(binary.BigEndian.Uint16(ciphertext[1:3]))
	headerEnd := 3 + wrappedLen
	if wrappedLen == 0 || len(ciphertext) < headerEnd+gcmNonceSize+16 {
		return nil, errors.New("vkeys: truncated encrypted virtual key envelope")
	}
	wrappedDEK := ciphertext[3:headerEnd]
	nonce := ciphertext[headerEnd : headerEnd+gcmNonceSize]
	sealed := ciphertext[headerEnd+gcmNonceSize:]

	dek, err := c.wrapper.UnwrapDEK(ctx, accountID, wrappedDEK)
	if err != nil {
		return nil, errors.New("vkeys: unwrap data encryption key failed")
	}
	defer zeroBytes(dek)

	block, err := aes.NewCipher(dek)
	if err != nil {
		return nil, errors.New("vkeys: initialize cipher failed")
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return nil, errors.New("vkeys: initialize aead failed")
	}
	plaintext, err := gcm.Open(nil, nonce, sealed, secretAAD(accountID))
	if err != nil {
		return nil, errors.New("vkeys: decrypt virtual key failed")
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
	trimmed := strings.TrimSpace(raw)
	if err != nil || trimmed == "" || strings.HasPrefix(trimmed, "__GENERATE") {
		return nil, errors.New("vkeys: kms key unavailable")
	}
	return parseKEKString(trimmed)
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

func wrapDEKWithAESGCM(kek []byte, accountID string, dek []byte) ([]byte, error) {
	block, err := aes.NewCipher(kek)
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
	return gcm.Seal(nonce, nonce, dek, dekAAD(accountID)), nil
}

func unwrapDEKWithAESGCM(kek []byte, accountID string, wrapped []byte) ([]byte, error) {
	block, err := aes.NewCipher(kek)
	if err != nil {
		return nil, err
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return nil, err
	}
	ns := gcm.NonceSize()
	if len(wrapped) < ns+gcm.Overhead() {
		return nil, errors.New("vkeys: wrapped dek too short")
	}
	return gcm.Open(nil, wrapped[:ns], wrapped[ns:], dekAAD(accountID))
}

func parseKEKString(raw string) ([]byte, error) {
	if decoded, err := hex.DecodeString(raw); err == nil && len(decoded) == dekSizeBytes {
		return decoded, nil
	}
	for _, enc := range []*base64.Encoding{base64.StdEncoding, base64.RawStdEncoding, base64.URLEncoding, base64.RawURLEncoding} {
		if decoded, err := enc.DecodeString(raw); err == nil && len(decoded) == dekSizeBytes {
			return decoded, nil
		}
	}
	if len(raw) == dekSizeBytes {
		return []byte(raw), nil
	}
	sum := sha256.Sum256([]byte(raw))
	return sum[:], nil
}

func normalizeKEKBytes(in []byte) ([]byte, error) {
	if len(in) != dekSizeBytes {
		return nil, fmt.Errorf("%w: kek must be %d bytes", ports.ErrInvalidInput, dekSizeBytes)
	}
	cp := make([]byte, dekSizeBytes)
	copy(cp, in)
	return cp, nil
}

func dekAAD(accountID string) []byte    { return []byte("hugo:vk:dek:v1:" + accountID) }
func secretAAD(accountID string) []byte { return []byte("hugo:vk:secret:v1:" + accountID) }

func zeroBytes(b []byte) {
	for i := range b {
		b[i] = 0
	}
}

// VirtualKeyRevoker is an optional capability implemented by BifrostClient to
// deactivate superseded keys after rotation.
type VirtualKeyRevoker interface {
	RevokeVirtualKey(ctx context.Context, accountID, keyID string) error
}

// LiveVirtualKey summarizes a virtual key currently held in the upstream
// inference gateway's governance store.
type LiveVirtualKey struct {
	ID           string
	Name         string
	Secret       string
	IsActive     bool
	BudgetMicros int64
	CreatedAt    time.Time
}

// VirtualKeyLister is an optional capability implemented by BifrostClient to
// list live virtual keys via GET /api/governance/virtual-keys (which always
// returns HTTP 200 without emitting 401/404 governance warnings) so persisted
// virtual_keys rows can be reconciled before forwarding inference requests.
type VirtualKeyLister interface {
	ListVirtualKeys(ctx context.Context) ([]LiveVirtualKey, error)
}

// VirtualKeyManagerConfig configures a VirtualKeyManager.
type VirtualKeyManagerConfig struct {
	Upstream            ports.InferenceUpstream
	Repo                ports.VirtualKeyRepo[billing.VirtualKey]
	Cipher              EnvelopeCipher
	DefaultBudgetMicros int64
	DefaultResetPeriod  string
	VerifyTTL           time.Duration
	Clock               ports.Clock
	Logger              *slog.Logger
	ServiceName         string
}

type verifiedKeyEntry struct {
	keyID      string
	secret     string
	verifiedAt time.Time
}

// ProvisionedKey summarizes a provisioned or rotated account virtual key.
// Secret is sensitive credential material and must never be logged or serialized.
type ProvisionedKey struct {
	AccountID    string    `json:"account_id"`
	BifrostKeyID string    `json:"bifrost_key_id"`
	BudgetMicros int64     `json:"budget_micros"`
	CreatedAt    time.Time `json:"created_at"`
	Secret       string    `json:"-"`
}

// VirtualKeyManager manages the lifecycle of per-account Bifrost virtual keys:
// minting on account creation, lazy minting on first inference call, live
// upstream reconciliation across Bifrost restarts, envelope encryption at rest
// in virtual_keys, rotation, budget synchronization, and reservation-safe
// forwarding.
type VirtualKeyManager struct {
	upstream            ports.InferenceUpstream
	repo                ports.VirtualKeyRepo[billing.VirtualKey]
	cipher              EnvelopeCipher
	defaultBudgetMicros int64
	defaultResetPeriod  string
	verifyTTL           time.Duration
	clock               ports.Clock
	logger              *slog.Logger
	serviceName         string
	acctLocks           sync.Map // map[string]*sync.Mutex
	verifiedMu          sync.RWMutex
	verified            map[string]verifiedKeyEntry
}

// NewVirtualKeyManager constructs a validated VirtualKeyManager.
func NewVirtualKeyManager(cfg VirtualKeyManagerConfig) (*VirtualKeyManager, error) {
	if cfg.Upstream == nil {
		return nil, fmt.Errorf("%w: upstream must not be nil", ports.ErrInvalidInput)
	}
	if cfg.Repo == nil {
		return nil, fmt.Errorf("%w: virtual key repo must not be nil", ports.ErrInvalidInput)
	}
	if cfg.Cipher == nil {
		return nil, fmt.Errorf("%w: envelope cipher must not be nil", ports.ErrInvalidInput)
	}
	budget := cfg.DefaultBudgetMicros
	if budget <= 0 {
		budget = DefaultAccountBudgetMicros
	}
	reset := strings.TrimSpace(cfg.DefaultResetPeriod)
	if reset == "" {
		reset = DefaultBudgetResetPeriod
	}
	verifyTTL := cfg.VerifyTTL
	if verifyTTL <= 0 {
		verifyTTL = DefaultVirtualKeyVerifyTTL
	}
	clk := cfg.Clock
	if clk == nil {
		clk = ports.RealClock{}
	}
	log := cfg.Logger
	if log == nil {
		log = slog.New(slog.DiscardHandler)
	}
	svc := strings.TrimSpace(cfg.ServiceName)
	if svc == "" {
		svc = "hugo-cloud-api"
	}
	return &VirtualKeyManager{
		upstream:            cfg.Upstream,
		repo:                cfg.Repo,
		cipher:              cfg.Cipher,
		defaultBudgetMicros: budget,
		defaultResetPeriod:  reset,
		verifyTTL:           verifyTTL,
		clock:               clk,
		logger:              log,
		serviceName:         svc,
		verified:            make(map[string]verifiedKeyEntry),
	}, nil
}

// InvalidateKey drops the in-memory verification cache entry for accountID so
// the next EnsureKey/Provision/SyncBudget call re-verifies the persisted row
// against Bifrost's live governance list.
func (m *VirtualKeyManager) InvalidateKey(accountID string) {
	acctID := strings.TrimSpace(accountID)
	if acctID == "" {
		return
	}
	m.verifiedMu.Lock()
	delete(m.verified, acctID)
	m.verifiedMu.Unlock()
}

// RefreshKey invalidates any cached verification for accountID and forces a
// live reconciliation against Bifrost's governance store before returning the
// active virtual key secret.
func (m *VirtualKeyManager) RefreshKey(ctx context.Context, accountID string) (string, error) {
	acctID, err := resolveAccountID(ctx, accountID)
	if err != nil {
		return "", err
	}
	m.InvalidateKey(acctID)
	return m.ensureKey(ctx, acctID, true)
}

// Provision mints and envelope-encrypts a virtual key for accountID (intended
// to be called on account creation). It is idempotent: if an encrypted key row
// already exists for accountID and is active in Bifrost, it decrypts and
// returns that key without creating a duplicate. If the persisted key is
// missing or inactive in Bifrost (for example after an ephemeral SQLite
// Bifrost pod rollout), it reconciles and updates virtual_keys before returning.
func (m *VirtualKeyManager) Provision(ctx context.Context, accountID string, budgetMicros int64) (ProvisionedKey, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	acctID, err := resolveAccountID(ctx, accountID)
	if err != nil {
		return ProvisionedKey{}, err
	}
	if budgetMicros < 0 {
		return ProvisionedKey{}, fmt.Errorf("%w: budget_micros must be >= 0", ports.ErrInvalidInput)
	}
	if budgetMicros == 0 {
		budgetMicros = m.defaultBudgetMicros
	}

	unlock := m.lockAccount(acctID)
	defer unlock()

	acctCtx := ports.WithAccount(ctx, acctID)
	existing, err := m.repo.Get(acctCtx, acctID)
	if err == nil {
		secret, decErr := m.cipher.Open(acctCtx, acctID, existing.Ciphertext)
		if decErr != nil {
			return ProvisionedKey{}, decErr
		}
		secStr := string(secret)
		zeroBytes(secret)
		if !m.canVerifyUpstream() || m.isVerified(acctID, existing.BifrostKeyID, secStr) {
			return ProvisionedKey{
				AccountID:    acctID,
				BifrostKeyID: existing.BifrostKeyID,
				CreatedAt:    existing.CreatedAt,
				Secret:       secStr,
			}, nil
		}
		provisioned, _, recErr := m.reconcileExistingLocked(acctCtx, acctID, existing, secStr, budgetMicros)
		if recErr != nil {
			return ProvisionedKey{}, recErr
		}
		return provisioned, nil
	}
	if !errors.Is(err, ports.ErrNotFound) {
		return ProvisionedKey{}, err
	}

	return m.mintAndStoreLocked(acctCtx, acctID, defaultVirtualKeyName(acctID), budgetMicros, "vk-provision-"+acctID)
}

// EnsureKey returns the decrypted virtual key secret for accountID, lazily
// minting and storing an envelope-encrypted virtual key when none exists yet
// (AC-1) and reconciling persisted rows against Bifrost's live governance store
// on cold start or verification TTL expiry so inference calls never forward a
// stale x-bf-vk after a Bifrost pod rollout.
func (m *VirtualKeyManager) EnsureKey(ctx context.Context, accountID string) (string, error) {
	return m.ensureKey(ctx, accountID, false)
}

func (m *VirtualKeyManager) ensureKey(ctx context.Context, accountID string, forceVerify bool) (string, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	acctID, err := resolveAccountID(ctx, accountID)
	if err != nil {
		return "", err
	}
	acctCtx := ports.WithAccount(ctx, acctID)

	// Fast path without taking the per-account lock when the persisted row
	// matches a recently verified live Bifrost key (or when upstream does not
	// expose VirtualKeyLister).
	if !forceVerify {
		if row, err := m.repo.Get(acctCtx, acctID); err == nil {
			secret, decErr := m.cipher.Open(acctCtx, acctID, row.Ciphertext)
			if decErr != nil {
				return "", decErr
			}
			secStr := string(secret)
			zeroBytes(secret)
			if !m.canVerifyUpstream() || m.isVerified(acctID, row.BifrostKeyID, secStr) {
				return secStr, nil
			}
		} else if !errors.Is(err, ports.ErrNotFound) {
			return "", err
		}
	}

	// Slow path: serialize lazy minting and upstream reconciliation per account
	// so concurrent requests create or re-mint at most one virtual key.
	unlock := m.lockAccount(acctID)
	defer unlock()

	row, err := m.repo.Get(acctCtx, acctID)
	switch {
	case err == nil:
		secret, decErr := m.cipher.Open(acctCtx, acctID, row.Ciphertext)
		if decErr != nil {
			return "", decErr
		}
		secStr := string(secret)
		zeroBytes(secret)
		if !forceVerify && (!m.canVerifyUpstream() || m.isVerified(acctID, row.BifrostKeyID, secStr)) {
			return secStr, nil
		}
		provisioned, _, recErr := m.reconcileExistingLocked(acctCtx, acctID, row, secStr, m.defaultBudgetMicros)
		if recErr != nil {
			return "", recErr
		}
		return provisioned.Secret, nil

	case errors.Is(err, ports.ErrNotFound):
		provisioned, mintErr := m.mintAndStoreLocked(acctCtx, acctID, defaultVirtualKeyName(acctID), m.defaultBudgetMicros, "vk-lazy-"+acctID)
		if mintErr != nil {
			return "", mintErr
		}
		m.logEvent(acctCtx, slog.LevelInfo, acctID, "", "vk_lazy_minted")
		return provisioned.Secret, nil

	default:
		return "", err
	}
}

// Rotate mints a fresh virtual key in Bifrost, envelope-encrypts and atomically
// replaces the account's virtual_keys row, and deactivates the superseded
// Bifrost virtual key if the upstream supports revocation.
func (m *VirtualKeyManager) Rotate(ctx context.Context, accountID string, budgetMicros int64) (ProvisionedKey, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	acctID, err := resolveAccountID(ctx, accountID)
	if err != nil {
		return ProvisionedKey{}, err
	}
	if budgetMicros < 0 {
		return ProvisionedKey{}, fmt.Errorf("%w: budget_micros must be >= 0", ports.ErrInvalidInput)
	}
	if budgetMicros == 0 {
		budgetMicros = m.defaultBudgetMicros
	}

	unlock := m.lockAccount(acctID)
	defer unlock()

	m.InvalidateKey(acctID)

	acctCtx := ports.WithAccount(ctx, acctID)
	var oldKeyID string
	if existing, err := m.repo.Get(acctCtx, acctID); err == nil {
		oldKeyID = existing.BifrostKeyID
	} else if !errors.Is(err, ports.ErrNotFound) {
		return ProvisionedKey{}, err
	}

	rotToken := billing.NewULID(m.clock.Now().UTC())
	rotName := fmt.Sprintf("hugo-acct-%s-rot-%s", acctID, strings.ToLower(rotToken))
	provisioned, err := m.mintAndStoreLocked(acctCtx, acctID, rotName, budgetMicros, "vk-rotate-"+rotToken)
	if err != nil {
		return ProvisionedKey{}, err
	}

	if oldKeyID != "" && oldKeyID != provisioned.BifrostKeyID {
		if revoker, ok := m.upstream.(VirtualKeyRevoker); ok {
			revokeCtx, cancel := context.WithTimeout(context.WithoutCancel(acctCtx), releaseTimeout)
			_ = revoker.RevokeVirtualKey(revokeCtx, acctID, oldKeyID)
			cancel()
		}
	}

	m.logEvent(acctCtx, slog.LevelInfo, acctID, "", "vk_rotated")
	return provisioned, nil
}

// SyncBudget updates the hard spending cap on the account's Bifrost virtual key,
// provisioning or reconciling one first if absent or stale in Bifrost.
func (m *VirtualKeyManager) SyncBudget(ctx context.Context, accountID string, budgetMicros int64, resetPeriod string) error {
	if ctx == nil {
		ctx = context.Background()
	}
	acctID, err := resolveAccountID(ctx, accountID)
	if err != nil {
		return err
	}
	if budgetMicros <= 0 {
		return fmt.Errorf("%w: budget_micros must be > 0", ports.ErrInvalidInput)
	}
	acctCtx := ports.WithAccount(ctx, acctID)
	reset := strings.TrimSpace(resetPeriod)
	if reset == "" {
		reset = m.defaultResetPeriod
	}

	row, err := m.repo.Get(acctCtx, acctID)
	if errors.Is(err, ports.ErrNotFound) {
		provisioned, provErr := m.Provision(acctCtx, acctID, budgetMicros)
		if provErr != nil {
			return provErr
		}
		if reset != m.defaultResetPeriod {
			return m.upstream.SetBudget(acctCtx, ports.VirtualKeyBudgetRequest{
				KeyID:        provisioned.BifrostKeyID,
				AccountID:    acctID,
				BudgetMicros: budgetMicros,
				ResetPeriod:  reset,
			})
		}
		return nil
	}
	if err != nil {
		return err
	}

	keyID := row.BifrostKeyID
	if m.canVerifyUpstream() && !m.isKeyIDVerified(acctID, keyID) {
		unlock := m.lockAccount(acctID)
		reconciledKeyID, mintedFresh, recErr := m.reconcileForBudgetLocked(acctCtx, acctID, budgetMicros)
		unlock()
		if recErr != nil {
			return recErr
		}
		if mintedFresh && reset == m.defaultResetPeriod {
			return nil
		}
		keyID = reconciledKeyID
	}

	setErr := m.upstream.SetBudget(acctCtx, ports.VirtualKeyBudgetRequest{
		KeyID:        keyID,
		AccountID:    acctID,
		BudgetMicros: budgetMicros,
		ResetPeriod:  reset,
	})
	if !errors.Is(setErr, ports.ErrNotFound) || !m.canVerifyUpstream() {
		return setErr
	}

	// Bifrost restarted mid-TTL and dropped the key: invalidate, reconcile, and retry budget update.
	m.InvalidateKey(acctID)
	unlock := m.lockAccount(acctID)
	reconciledKeyID, mintedFresh, recErr := m.reconcileForBudgetLocked(acctCtx, acctID, budgetMicros)
	unlock()
	if recErr != nil {
		return recErr
	}
	if mintedFresh && reset == m.defaultResetPeriod {
		return nil
	}
	return m.upstream.SetBudget(acctCtx, ports.VirtualKeyBudgetRequest{
		KeyID:        reconciledKeyID,
		AccountID:    acctID,
		BudgetMicros: budgetMicros,
		ResetPeriod:  reset,
	})
}

// DoForAccount resolves (or lazily mints/reconciles) the account's virtual
// key and forwards req to the upstream gateway. If Bifrost unexpectedly
// returns HTTP 401 (for example after a mid-TTL Bifrost pod restart), it
// invalidates the cached verification, reconciles against Bifrost governance,
// and retries once when a fresh key was provisioned.
func (m *VirtualKeyManager) DoForAccount(ctx context.Context, req ports.InferenceRequest) (ports.InferenceResponse, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	acctID, err := resolveAccountID(ctx, req.AccountID)
	if err != nil {
		return ports.InferenceResponse{}, err
	}
	acctCtx := ports.WithAccount(ctx, acctID)

	vkSecret, err := m.EnsureKey(acctCtx, acctID)
	if err != nil {
		return ports.InferenceResponse{}, err
	}

	fwd := req
	fwd.AccountID = acctID
	fwd.VirtualKey = vkSecret
	resp, err := m.upstream.Do(acctCtx, fwd)
	if err != nil || resp.StatusCode != http.StatusUnauthorized || !m.canVerifyUpstream() {
		return resp, err
	}

	m.InvalidateKey(acctID)
	freshSecret, recErr := m.ensureKey(acctCtx, acctID, true)
	if recErr != nil || freshSecret == "" || freshSecret == vkSecret {
		return resp, nil
	}
	if resp.Body != nil {
		_ = resp.Body.Close()
	}
	fwd.VirtualKey = freshSecret
	return m.upstream.Do(acctCtx, fwd)
}

// DoWithReservation reserves reserveMicros on ledger, ensures an account
// virtual key exists, and forwards req to the upstream gateway. If key
// provisioning or upstream forwarding fails (for example when Bifrost is down,
// returning ports.ErrUpstreamUnavailable -> 502 upstream_unavailable), the
// reservation is immediately released before returning the error (AC-2).
func (m *VirtualKeyManager) DoWithReservation(
	ctx context.Context,
	ledger ports.BalanceLedger,
	reserveMicros int64,
	req ports.InferenceRequest,
) (ports.InferenceResponse, error) {
	if ledger == nil {
		return ports.InferenceResponse{}, fmt.Errorf("%w: balance ledger must not be nil", ports.ErrInvalidInput)
	}
	if reserveMicros <= 0 {
		return ports.InferenceResponse{}, fmt.Errorf("%w: reserve_micros must be > 0", ports.ErrInvalidInput)
	}
	acctID, err := resolveAccountID(ctx, req.AccountID)
	if err != nil {
		return ports.InferenceResponse{}, err
	}
	acctCtx := ports.WithAccount(ctx, acctID)

	if err := ledger.Reserve(acctCtx, reserveMicros); err != nil {
		return ports.InferenceResponse{}, err
	}

	resp, err := m.DoForAccount(acctCtx, req)
	if err != nil {
		releaseCtx, cancel := context.WithTimeout(context.WithoutCancel(acctCtx), releaseTimeout)
		_ = ledger.Release(releaseCtx, reserveMicros)
		cancel()
		m.logEvent(acctCtx, slog.LevelWarn, acctID, req.Headers.Get("X-Hugo-Run"), "reservation_released_on_upstream_error")
		return ports.InferenceResponse{}, err
	}
	return resp, nil
}

func (m *VirtualKeyManager) mintAndStoreLocked(
	acctCtx context.Context,
	acctID string,
	keyName string,
	budgetMicros int64,
	idempotencyKey string,
) (ProvisionedKey, error) {
	vk, err := m.upstream.CreateVirtualKey(acctCtx, ports.VirtualKeyCreateRequest{
		AccountID:         acctID,
		Name:              keyName,
		BudgetMicros:      budgetMicros,
		BudgetResetPeriod: m.defaultResetPeriod,
		IdempotencyKey:    idempotencyKey,
	})
	if err != nil {
		return ProvisionedKey{}, err
	}
	if strings.TrimSpace(vk.ID) == "" || strings.TrimSpace(vk.Secret) == "" {
		return ProvisionedKey{}, fmt.Errorf("vkeys: upstream returned empty virtual key: %w", ports.ErrUpstreamUnavailable)
	}

	ciphertext, err := m.cipher.Seal(acctCtx, acctID, []byte(vk.Secret))
	if err != nil {
		m.cleanupOrphanedKey(acctCtx, acctID, keyName, vk.ID)
		return ProvisionedKey{}, err
	}

	createdAt := vk.CreatedAt.UTC()
	if createdAt.IsZero() {
		createdAt = m.clock.Now().UTC()
	}
	row := billing.VirtualKey{
		AccountID:    acctID,
		Ciphertext:   ciphertext,
		BifrostKeyID: vk.ID,
		CreatedAt:    createdAt,
	}
	if err := m.repo.Put(acctCtx, row); err != nil {
		m.cleanupOrphanedKey(acctCtx, acctID, keyName, vk.ID)
		return ProvisionedKey{}, err
	}
	m.markVerified(acctID, vk.ID, vk.Secret)
	return ProvisionedKey{
		AccountID:    acctID,
		BifrostKeyID: vk.ID,
		BudgetMicros: vk.BudgetMicros,
		CreatedAt:    createdAt,
		Secret:       vk.Secret,
	}, nil
}

func (m *VirtualKeyManager) canVerifyUpstream() bool {
	_, ok := m.upstream.(VirtualKeyLister)
	return ok
}

func (m *VirtualKeyManager) isVerified(accountID, keyID, secret string) bool {
	if keyID == "" || secret == "" {
		return false
	}
	m.verifiedMu.RLock()
	entry, ok := m.verified[accountID]
	m.verifiedMu.RUnlock()
	if !ok || entry.keyID != keyID || entry.secret != secret {
		return false
	}
	return m.clock.Now().UTC().Sub(entry.verifiedAt) < m.verifyTTL
}

func (m *VirtualKeyManager) isKeyIDVerified(accountID, keyID string) bool {
	if keyID == "" {
		return false
	}
	m.verifiedMu.RLock()
	entry, ok := m.verified[accountID]
	m.verifiedMu.RUnlock()
	if !ok || entry.keyID != keyID {
		return false
	}
	return m.clock.Now().UTC().Sub(entry.verifiedAt) < m.verifyTTL
}

func (m *VirtualKeyManager) markVerified(accountID, keyID, secret string) {
	if accountID == "" || keyID == "" || secret == "" {
		return
	}
	m.verifiedMu.Lock()
	m.verified[accountID] = verifiedKeyEntry{
		keyID:      keyID,
		secret:     secret,
		verifiedAt: m.clock.Now().UTC(),
	}
	m.verifiedMu.Unlock()
}

func (m *VirtualKeyManager) reconcileForBudgetLocked(acctCtx context.Context, acctID string, budgetMicros int64) (string, bool, error) {
	row, err := m.repo.Get(acctCtx, acctID)
	if errors.Is(err, ports.ErrNotFound) {
		provisioned, mintErr := m.mintAndStoreLocked(acctCtx, acctID, defaultVirtualKeyName(acctID), budgetMicros, "vk-budget-"+acctID)
		if mintErr != nil {
			return "", false, mintErr
		}
		m.logEvent(acctCtx, slog.LevelInfo, acctID, "", "vk_lazy_minted")
		return provisioned.BifrostKeyID, true, nil
	}
	if err != nil {
		return "", false, err
	}
	secret, decErr := m.cipher.Open(acctCtx, acctID, row.Ciphertext)
	if decErr != nil {
		return "", false, decErr
	}
	secStr := string(secret)
	zeroBytes(secret)
	provisioned, mintedFresh, recErr := m.reconcileExistingLocked(acctCtx, acctID, row, secStr, budgetMicros)
	if recErr != nil {
		return "", false, recErr
	}
	return provisioned.BifrostKeyID, mintedFresh, nil
}

// reconcileExistingLocked verifies a persisted virtual_keys row against
// Bifrost's live governance list (GET /api/governance/virtual-keys) while the
// per-account lock is held. If the persisted key is missing or inactive in
// Bifrost, it adopts an active key already minted for the account (for example
// by a sibling replica) or mints a fresh live key and updates virtual_keys.
func (m *VirtualKeyManager) reconcileExistingLocked(
	acctCtx context.Context,
	acctID string,
	row billing.VirtualKey,
	currentSecret string,
	budgetMicros int64,
) (ProvisionedKey, bool, error) {
	lister, ok := m.upstream.(VirtualKeyLister)
	if !ok {
		return ProvisionedKey{
			AccountID:    acctID,
			BifrostKeyID: row.BifrostKeyID,
			CreatedAt:    row.CreatedAt,
			Secret:       currentSecret,
		}, false, nil
	}

	liveKeys, err := lister.ListVirtualKeys(acctCtx)
	if err != nil {
		return ProvisionedKey{}, false, err
	}

	exactName := defaultVirtualKeyName(acctID)
	rotPrefix := exactName + "-rot-"
	syncPrefix := exactName + "-sync-"

	var (
		defaultNameOccupied bool
		bestActive          *LiveVirtualKey
	)
	for i := range liveKeys {
		k := liveKeys[i]
		if k.Name == exactName {
			defaultNameOccupied = true
		}
		if k.IsActive && k.ID != "" && k.ID == row.BifrostKeyID && k.Secret == currentSecret {
			m.markVerified(acctID, row.BifrostKeyID, currentSecret)
			return ProvisionedKey{
				AccountID:    acctID,
				BifrostKeyID: row.BifrostKeyID,
				BudgetMicros: k.BudgetMicros,
				CreatedAt:    row.CreatedAt,
				Secret:       currentSecret,
			}, false, nil
		}
		if !k.IsActive || k.ID == "" || k.Secret == "" {
			continue
		}
		if k.Name == exactName || strings.HasPrefix(k.Name, rotPrefix) || strings.HasPrefix(k.Name, syncPrefix) {
			if bestActive == nil || k.CreatedAt.After(bestActive.CreatedAt) || (k.CreatedAt.Equal(bestActive.CreatedAt) && k.ID > bestActive.ID) {
				cp := k
				bestActive = &cp
			}
		}
	}

	if bestActive != nil {
		adopted := bestActive
		ciphertext, sealErr := m.cipher.Seal(acctCtx, acctID, []byte(adopted.Secret))
		if sealErr != nil {
			return ProvisionedKey{}, false, sealErr
		}
		createdAt := adopted.CreatedAt.UTC()
		if createdAt.IsZero() {
			createdAt = m.clock.Now().UTC()
		}
		if putErr := m.repo.Put(acctCtx, billing.VirtualKey{
			AccountID:    acctID,
			Ciphertext:   ciphertext,
			BifrostKeyID: adopted.ID,
			CreatedAt:    createdAt,
		}); putErr != nil {
			return ProvisionedKey{}, false, putErr
		}
		m.markVerified(acctID, adopted.ID, adopted.Secret)
		m.logEvent(acctCtx, slog.LevelInfo, acctID, "", "vk_reconciled_existing")
		return ProvisionedKey{
			AccountID:    acctID,
			BifrostKeyID: adopted.ID,
			BudgetMicros: adopted.BudgetMicros,
			CreatedAt:    createdAt,
			Secret:       adopted.Secret,
		}, false, nil
	}

	keyName := exactName
	syncToken := strings.ToLower(billing.NewULID(m.clock.Now().UTC()))
	if defaultNameOccupied {
		keyName = fmt.Sprintf("hugo-acct-%s-sync-%s", acctID, syncToken)
	}
	if budgetMicros <= 0 {
		budgetMicros = m.defaultBudgetMicros
	}
	provisioned, mintErr := m.mintAndStoreLocked(acctCtx, acctID, keyName, budgetMicros, "vk-reconcile-"+syncToken)
	if mintErr != nil {
		return ProvisionedKey{}, false, mintErr
	}
	m.logEvent(acctCtx, slog.LevelInfo, acctID, "", "vk_reconciled_reminted")
	return provisioned, true, nil
}

func (m *VirtualKeyManager) cleanupOrphanedKey(ctx context.Context, acctID, keyName, keyID string) {
	// Only revoke non-deterministic rotated keys on store failure; deterministic
	// default account keys remain reusable via 409 idempotent retry.
	if keyName == defaultVirtualKeyName(acctID) || keyID == "" {
		return
	}
	if revoker, ok := m.upstream.(VirtualKeyRevoker); ok {
		revokeCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), releaseTimeout)
		_ = revoker.RevokeVirtualKey(revokeCtx, acctID, keyID)
		cancel()
	}
}

func (m *VirtualKeyManager) lockAccount(accountID string) func() {
	v, _ := m.acctLocks.LoadOrStore(accountID, &sync.Mutex{})
	mu := v.(*sync.Mutex)
	mu.Lock()
	return mu.Unlock
}

func (m *VirtualKeyManager) logEvent(ctx context.Context, level slog.Level, accountID, runID, outcome string) {
	if m.logger == nil {
		return
	}
	attrs := []slog.Attr{
		slog.String("service", m.serviceName),
		slog.String("version", buildinfo.FullVersion()),
		slog.String("commit", buildinfo.ShortHash()),
		slog.String("account_id", accountID),
		slog.String("outcome", outcome),
	}
	if runID != "" {
		attrs = append(attrs, slog.String("run_id", runID))
	}
	m.logger.LogAttrs(ctx, level, "infer.infer_bifrost", attrs...)
}

func resolveAccountID(ctx context.Context, explicit string) (string, error) {
	explicit = strings.TrimSpace(explicit)
	var ctxAcct string
	if ctx != nil {
		if id, ok := ports.AccountFromContext(ctx); ok {
			ctxAcct = strings.TrimSpace(id)
		}
	}
	if ctxAcct != "" && explicit != "" && ctxAcct != explicit {
		return "", ports.ErrConflict
	}
	if explicit != "" {
		return explicit, nil
	}
	if ctxAcct != "" {
		return ctxAcct, nil
	}
	return "", ports.ErrMissingAccount
}
