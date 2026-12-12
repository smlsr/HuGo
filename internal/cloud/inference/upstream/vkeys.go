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

// VirtualKeyManagerConfig configures a VirtualKeyManager.
type VirtualKeyManagerConfig struct {
	Upstream            ports.InferenceUpstream
	Repo                ports.VirtualKeyRepo[billing.VirtualKey]
	Cipher              EnvelopeCipher
	DefaultBudgetMicros int64
	DefaultResetPeriod  string
	Clock               ports.Clock
	Logger              *slog.Logger
	ServiceName         string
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
// minting on account creation, lazy minting on first inference call, envelope
// encryption at rest in virtual_keys, rotation, budget synchronization, and
// reservation-safe forwarding.
type VirtualKeyManager struct {
	upstream            ports.InferenceUpstream
	repo                ports.VirtualKeyRepo[billing.VirtualKey]
	cipher              EnvelopeCipher
	defaultBudgetMicros int64
	defaultResetPeriod  string
	clock               ports.Clock
	logger              *slog.Logger
	serviceName         string
	acctLocks           sync.Map // map[string]*sync.Mutex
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
		clock:               clk,
		logger:              log,
		serviceName:         svc,
	}, nil
}

// Provision mints and envelope-encrypts a virtual key for accountID (intended
// to be called on account creation). It is idempotent: if an encrypted key row
// already exists for accountID, it decrypts and returns that key without
// creating a duplicate in Bifrost.
func (m *VirtualKeyManager) Provision(ctx context.Context, accountID string, budgetMicros int64) (ProvisionedKey, error) {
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
		return ProvisionedKey{
			AccountID:    acctID,
			BifrostKeyID: existing.BifrostKeyID,
			CreatedAt:    existing.CreatedAt,
			Secret:       string(secret),
		}, nil
	}
	if !errors.Is(err, ports.ErrNotFound) {
		return ProvisionedKey{}, err
	}

	return m.mintAndStoreLocked(acctCtx, acctID, defaultVirtualKeyName(acctID), budgetMicros, "vk-provision-"+acctID)
}

// EnsureKey returns the decrypted virtual key secret for accountID, lazily
// minting and storing an envelope-encrypted virtual key when none exists yet
// (AC-1).
func (m *VirtualKeyManager) EnsureKey(ctx context.Context, accountID string) (string, error) {
	acctID, err := resolveAccountID(ctx, accountID)
	if err != nil {
		return "", err
	}
	acctCtx := ports.WithAccount(ctx, acctID)

	// Fast path without taking the per-account mint lock.
	if row, err := m.repo.Get(acctCtx, acctID); err == nil {
		secret, decErr := m.cipher.Open(acctCtx, acctID, row.Ciphertext)
		if decErr != nil {
			return "", decErr
		}
		return string(secret), nil
	} else if !errors.Is(err, ports.ErrNotFound) {
		return "", err
	}

	// Slow path: serialize lazy minting per account so concurrent first calls
	// create at most one virtual key in Bifrost.
	unlock := m.lockAccount(acctID)
	defer unlock()

	if row, err := m.repo.Get(acctCtx, acctID); err == nil {
		secret, decErr := m.cipher.Open(acctCtx, acctID, row.Ciphertext)
		if decErr != nil {
			return "", decErr
		}
		return string(secret), nil
	} else if !errors.Is(err, ports.ErrNotFound) {
		return "", err
	}

	provisioned, err := m.mintAndStoreLocked(acctCtx, acctID, defaultVirtualKeyName(acctID), m.defaultBudgetMicros, "vk-lazy-"+acctID)
	if err != nil {
		return "", err
	}
	m.logEvent(acctCtx, slog.LevelInfo, acctID, "", "vk_lazy_minted")
	return provisioned.Secret, nil
}

// Rotate mints a fresh virtual key in Bifrost, envelope-encrypts and atomically
// replaces the account's virtual_keys row, and deactivates the superseded
// Bifrost virtual key if the upstream supports revocation.
func (m *VirtualKeyManager) Rotate(ctx context.Context, accountID string, budgetMicros int64) (ProvisionedKey, error) {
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
// provisioning one first if absent.
func (m *VirtualKeyManager) SyncBudget(ctx context.Context, accountID string, budgetMicros int64, resetPeriod string) error {
	acctID, err := resolveAccountID(ctx, accountID)
	if err != nil {
		return err
	}
	if budgetMicros <= 0 {
		return fmt.Errorf("%w: budget_micros must be > 0", ports.ErrInvalidInput)
	}
	acctCtx := ports.WithAccount(ctx, acctID)

	row, err := m.repo.Get(acctCtx, acctID)
	if errors.Is(err, ports.ErrNotFound) {
		_, provErr := m.Provision(acctCtx, acctID, budgetMicros)
		return provErr
	}
	if err != nil {
		return err
	}
	reset := strings.TrimSpace(resetPeriod)
	if reset == "" {
		reset = m.defaultResetPeriod
	}
	return m.upstream.SetBudget(acctCtx, ports.VirtualKeyBudgetRequest{
		KeyID:        row.BifrostKeyID,
		AccountID:    acctID,
		BudgetMicros: budgetMicros,
		ResetPeriod:  reset,
	})
}

// DoForAccount resolves (or lazily mints) the account's virtual key and
// forwards req to the upstream gateway.
func (m *VirtualKeyManager) DoForAccount(ctx context.Context, req ports.InferenceRequest) (ports.InferenceResponse, error) {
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
	return ProvisionedKey{
		AccountID:    acctID,
		BifrostKeyID: vk.ID,
		BudgetMicros: vk.BudgetMicros,
		CreatedAt:    createdAt,
		Secret:       vk.Secret,
	}, nil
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
