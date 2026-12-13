package placement

import (
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/ecdh"
	"crypto/ed25519"
	"crypto/hkdf"
	"crypto/rand"
	"crypto/sha256"
	"crypto/sha512"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"math/big"
	"slices"
	"strings"
	"sync"

	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/codes"
	"go.opentelemetry.io/otel/trace"

	botsstore "github.com/hugo-ai/hugo/internal/store/bots"
	computersstore "github.com/hugo-ai/hugo/internal/store/computers"
	devicesstore "github.com/hugo-ai/hugo/internal/store/devices"
	"github.com/hugo-ai/hugo/internal/telemetry"
	"github.com/hugo-ai/hugo/pkg/ports"
)

const (
	// CodeNoKeyOnCompanion is the canonical error code reported when a bot
	// configured with own-key provider inference (e.g. Anthropic) fails over to
	// a companion device that lacks an escrowed key for that provider.
	// HUGO NEVER silently switches models on failover (HA-PLACEMENT AC-2).
	CodeNoKeyOnCompanion = "no_key_on_companion"

	// ProviderKeyPrefix namespaces provider API key rows in key_escrow.name.
	ProviderKeyPrefix = "provider:"

	escrowEnvelopeVersion byte = 1
	escrowX25519KeySize        = 32
	escrowAESKeySize           = 32
	escrowGCMNonceSize         = 12
	escrowGCMTagSize           = 16
	maxEscrowPlaintextLen      = 16 * 1024
)

// KeyMode identifies the recipient key type encoded inside an escrowed provider
// key envelope.
type KeyMode byte

const (
	// KeyModeEd25519 encrypts to a companion device's 32-byte Ed25519 public
	// key (as stored in devices.public_key) via RFC 7748 birational conversion
	// to Curve25519/X25519.
	KeyModeEd25519 KeyMode = 1

	// KeyModeX25519 encrypts directly to a 32-byte X25519 public key.
	KeyModeX25519 KeyMode = 2
)

var (
	// ErrEscrowOptInRequired indicates key escrow was invoked without explicit
	// user opt-in (DESIGN.md §9: provider key escrow is strictly opt-in).
	ErrEscrowOptInRequired = fmt.Errorf("%w: provider key escrow requires explicit opt-in", ports.ErrInvalidInput)

	// ErrInvalidEscrowKey indicates a malformed or weak device public/private key.
	ErrInvalidEscrowKey = fmt.Errorf("%w: invalid companion escrow key", ports.ErrInvalidInput)

	// ErrEscrowDecryptFailed indicates ciphertext failed authentication, used
	// the wrong device private key, or failed (account, device, provider) AAD
	// binding verification.
	ErrEscrowDecryptFailed = errors.New("placement: escrow decryption failed")

	// ErrNoKeyOnCompanion indicates a bot requires own-key provider credentials
	// that are not escrowed to the failover companion device.
	ErrNoKeyOnCompanion = errors.New(CodeNoKeyOnCompanion)

	// ErrDeviceRevoked indicates the target companion device has been revoked.
	ErrDeviceRevoked = fmt.Errorf("%w: companion device revoked", ports.ErrConflict)
)

// NoKeyOnCompanionError reports that failover cannot run the bot's configured
// own-key provider model(s) on the companion because no escrowed key exists.
// It wraps ErrNoKeyOnCompanion and exposes Code == "no_key_on_companion".
type NoKeyOnCompanionError struct {
	Code              string
	BotID             string
	CompanionDeviceID string
	MissingProviders  []string
	ConfiguredModels  []ProviderModelRequirement
}

func (e *NoKeyOnCompanionError) Error() string {
	code := e.Code
	if code == "" {
		code = CodeNoKeyOnCompanion
	}
	return fmt.Sprintf("%s: bot %s requires escrowed key(s) for provider(s) [%s] on companion device %s (model not switched)",
		code, e.BotID, strings.Join(e.MissingProviders, ", "), e.CompanionDeviceID)
}

func (e *NoKeyOnCompanionError) Unwrap() error {
	return ErrNoKeyOnCompanion
}

// CanonicalProviderEscrowName normalizes a provider name (for example
// "Anthropic" or "provider:anthropic") into its canonical key_escrow.name
// ("provider:anthropic").
func CanonicalProviderEscrowName(provider string) (string, error) {
	p := normalizeProviderID(provider)
	if p == "" {
		return "", fmt.Errorf("%w: provider name is required", ports.ErrInvalidInput)
	}
	return ProviderKeyPrefix + p, nil
}

func normalizeProviderID(raw string) string {
	s := strings.ToLower(strings.TrimSpace(raw))
	s = strings.TrimPrefix(s, ProviderKeyPrefix)
	s = strings.TrimSpace(s)
	if s == "" {
		return ""
	}
	for i := 0; i < len(s); i++ {
		c := s[i]
		ok := (c >= 'a' && c <= 'z') || (c >= '0' && c <= '9') || c == '-' || c == '_' || c == '.'
		if !ok {
			return ""
		}
	}
	return s
}

// --- Ed25519 <-> X25519 birational conversion (RFC 7748 §4.1) ---

var (
	// ed25519Prime is p = 2^255 - 19.
	ed25519Prime = func() *big.Int {
		p := new(big.Int).Lsh(big.NewInt(1), 255)
		return p.Sub(p, big.NewInt(19))
	}()

	// ed25519D is d = -121665/121666 mod p (RFC 8032 §5.1).
	ed25519D = func() *big.Int {
		num := big.NewInt(-121665)
		num.Mod(num, ed25519Prime)
		den := big.NewInt(121666)
		denInv := new(big.Int).ModInverse(den, ed25519Prime)
		return new(big.Int).Mod(new(big.Int).Mul(num, denInv), ed25519Prime)
	}()

	bigOne = big.NewInt(1)
)

// Ed25519PublicKeyToX25519 converts a 32-byte Ed25519 public key (as persisted
// in devices.public_key) into its birationally equivalent 32-byte Curve25519 /
// X25519 public key via u = (1 + y) / (1 - y) mod (2^255 - 19).
func Ed25519PublicKeyToX25519(edPub ed25519.PublicKey) ([]byte, error) {
	if len(edPub) != ed25519.PublicKeySize || isAllZeroBytes(edPub) {
		return nil, fmt.Errorf("%w: ed25519 public key must be 32 non-zero bytes", ErrInvalidEscrowKey)
	}

	// Decode little-endian 255-bit y coordinate (clearing sign bit 255).
	var le [32]byte
	copy(le[:], edPub)
	le[31] &= 0x7f
	y := littleEndianToBigInt(le[:])
	if y.Cmp(ed25519Prime) >= 0 {
		return nil, fmt.Errorf("%w: ed25519 y coordinate out of field range", ErrInvalidEscrowKey)
	}
	// Reject identity point (y == 1) and order-2 point (y == p - 1 -> u == 0).
	if y.Cmp(bigOne) == 0 {
		return nil, fmt.Errorf("%w: identity ed25519 public key is invalid", ErrInvalidEscrowKey)
	}
	pMinusOne := new(big.Int).Sub(ed25519Prime, bigOne)
	if y.Cmp(pMinusOne) == 0 {
		return nil, fmt.Errorf("%w: low-order ed25519 public key is invalid", ErrInvalidEscrowKey)
	}

	// Verify point lies on Edwards curve -x^2 + y^2 = 1 + d*x^2*y^2 (mod p):
	// x^2 = (y^2 - 1) / (d*y^2 + 1) mod p must be a quadratic residue mod p.
	y2 := new(big.Int).Mul(y, y)
	y2.Mod(y2, ed25519Prime)
	xNum := new(big.Int).Sub(y2, bigOne)
	xNum.Mod(xNum, ed25519Prime)
	xDen := new(big.Int).Mul(ed25519D, y2)
	xDen.Add(xDen, bigOne)
	xDen.Mod(xDen, ed25519Prime)
	xDenInv := new(big.Int).ModInverse(xDen, ed25519Prime)
	if xDenInv == nil {
		return nil, fmt.Errorf("%w: invalid ed25519 point", ErrInvalidEscrowKey)
	}
	x2 := new(big.Int).Mul(xNum, xDenInv)
	x2.Mod(x2, ed25519Prime)
	if x2.Sign() != 0 && new(big.Int).ModSqrt(x2, ed25519Prime) == nil {
		return nil, fmt.Errorf("%w: ed25519 public key is not on curve", ErrInvalidEscrowKey)
	}

	// Compute Montgomery u = (1 + y) * (1 - y)^(-1) mod p.
	onePlusY := new(big.Int).Add(bigOne, y)
	onePlusY.Mod(onePlusY, ed25519Prime)
	oneMinusY := new(big.Int).Sub(bigOne, y)
	oneMinusY.Mod(oneMinusY, ed25519Prime)
	inv := new(big.Int).ModInverse(oneMinusY, ed25519Prime)
	if inv == nil {
		return nil, fmt.Errorf("%w: singular ed25519 point", ErrInvalidEscrowKey)
	}
	u := new(big.Int).Mul(onePlusY, inv)
	u.Mod(u, ed25519Prime)

	out := bigIntToLittleEndian32(u)
	if isAllZeroBytes(out) {
		return nil, fmt.Errorf("%w: low-order montgomery point", ErrInvalidEscrowKey)
	}
	if _, err := ecdh.X25519().NewPublicKey(out); err != nil {
		return nil, fmt.Errorf("%w: %v", ErrInvalidEscrowKey, err)
	}
	return out, nil
}

// Ed25519PrivateKeyToX25519 derives the matching 32-byte X25519 private scalar
// from a 64-byte Ed25519 private key (RFC 8032 / RFC 7748 clamping).
func Ed25519PrivateKeyToX25519(edPriv ed25519.PrivateKey) ([]byte, error) {
	if len(edPriv) != ed25519.PrivateKeySize {
		return nil, fmt.Errorf("%w: ed25519 private key must be 64 bytes", ErrInvalidEscrowKey)
	}
	h := sha512.Sum512(edPriv.Seed())
	defer zeroBytes(h[:])

	scalar := make([]byte, escrowX25519KeySize)
	copy(scalar, h[:escrowX25519KeySize])
	scalar[0] &= 248
	scalar[31] &= 127
	scalar[31] |= 64
	if _, err := ecdh.X25519().NewPrivateKey(scalar); err != nil {
		zeroBytes(scalar)
		return nil, fmt.Errorf("%w: %v", ErrInvalidEscrowKey, err)
	}
	return scalar, nil
}

// SealProviderKey encrypts a provider API key plaintext to a companion device's
// public key (KeyModeEd25519 for devices.public_key or KeyModeX25519 for raw
// X25519 keys), binding (accountID, deviceID, canonicalProviderName) in both
// HKDF-SHA256 info and AES-256-GCM AAD so ciphertext cannot be transplanted
// across accounts, devices, or providers.
func SealProviderKey(plaintext string, recipientPub []byte, mode KeyMode, accountID, deviceID, providerName string) ([]byte, error) {
	if plaintext == "" || len(plaintext) > maxEscrowPlaintextLen {
		return nil, fmt.Errorf("%w: provider key plaintext must be between 1 and %d bytes", ports.ErrInvalidInput, maxEscrowPlaintextLen)
	}
	acct := strings.TrimSpace(accountID)
	devID := strings.TrimSpace(deviceID)
	if acct == "" || devID == "" {
		return nil, fmt.Errorf("%w: account_id and device_id are required", ports.ErrInvalidInput)
	}
	canonName, err := CanonicalProviderEscrowName(providerName)
	if err != nil {
		return nil, err
	}

	var x25519PubBytes []byte
	switch mode {
	case KeyModeEd25519:
		x25519PubBytes, err = Ed25519PublicKeyToX25519(ed25519.PublicKey(recipientPub))
		if err != nil {
			return nil, err
		}
	case KeyModeX25519:
		if len(recipientPub) != escrowX25519KeySize || isAllZeroBytes(recipientPub) {
			return nil, fmt.Errorf("%w: x25519 public key must be 32 non-zero bytes", ErrInvalidEscrowKey)
		}
		x25519PubBytes = append([]byte(nil), recipientPub...)
	default:
		return nil, fmt.Errorf("%w: unsupported key mode %d", ErrInvalidEscrowKey, mode)
	}

	peerPub, err := ecdh.X25519().NewPublicKey(x25519PubBytes)
	if err != nil {
		return nil, fmt.Errorf("%w: invalid x25519 recipient public key", ErrInvalidEscrowKey)
	}
	ephPriv, err := ecdh.X25519().GenerateKey(rand.Reader)
	if err != nil {
		return nil, fmt.Errorf("placement: generate ephemeral x25519 key: %w", err)
	}
	ephPubBytes := ephPriv.PublicKey().Bytes()

	shared, err := ephPriv.ECDH(peerPub)
	if err != nil {
		return nil, fmt.Errorf("%w: ecdh exchange failed", ErrInvalidEscrowKey)
	}
	defer zeroBytes(shared)

	aad := buildProviderEscrowAAD(acct, devID, canonName)
	salt := make([]byte, 0, len(ephPubBytes)+len(x25519PubBytes))
	salt = append(salt, ephPubBytes...)
	salt = append(salt, x25519PubBytes...)

	aesKey, err := hkdf.Key(sha256.New, shared, salt, string(aad), escrowAESKeySize)
	if err != nil {
		return nil, fmt.Errorf("placement: derive escrow encryption key: %w", err)
	}
	defer zeroBytes(aesKey)

	block, err := aes.NewCipher(aesKey)
	if err != nil {
		return nil, fmt.Errorf("placement: init aes cipher: %w", err)
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return nil, fmt.Errorf("placement: init gcm: %w", err)
	}
	nonce := make([]byte, gcm.NonceSize())
	if _, err := io.ReadFull(rand.Reader, nonce); err != nil {
		return nil, fmt.Errorf("placement: generate gcm nonce: %w", err)
	}

	plainBytes := []byte(plaintext)
	defer zeroBytes(plainBytes)

	// Binary envelope: [1B version][1B keyMode][32B ephPub][12B nonce][ct+16B tag]
	out := make([]byte, 0, 2+escrowX25519KeySize+len(nonce)+len(plainBytes)+gcm.Overhead())
	out = append(out, escrowEnvelopeVersion, byte(mode))
	out = append(out, ephPubBytes...)
	out = append(out, nonce...)
	out = gcm.Seal(out, nonce, plainBytes, aad)
	return out, nil
}

// SealProviderKeyForEd25519 encrypts plaintext to a companion's Ed25519 public key.
func SealProviderKeyForEd25519(plaintext string, edPub ed25519.PublicKey, accountID, deviceID, providerName string) ([]byte, error) {
	return SealProviderKey(plaintext, edPub, KeyModeEd25519, accountID, deviceID, providerName)
}

// SealProviderKeyForX25519 encrypts plaintext to a companion's X25519 public key.
func SealProviderKeyForX25519(plaintext string, x25519Pub []byte, accountID, deviceID, providerName string) ([]byte, error) {
	return SealProviderKey(plaintext, x25519Pub, KeyModeX25519, accountID, deviceID, providerName)
}

// OpenProviderKey decrypts an escrowed provider key ciphertext on the companion
// device using its private key (64-byte ed25519.PrivateKey for KeyModeEd25519,
// or 32-byte X25519 private key for either mode), verifying (accountID,
// deviceID, providerName) AAD binding.
func OpenProviderKey(ciphertext, recipientPriv []byte, accountID, deviceID, providerName string) (string, error) {
	acct := strings.TrimSpace(accountID)
	devID := strings.TrimSpace(deviceID)
	if acct == "" || devID == "" {
		return "", fmt.Errorf("%w: account_id and device_id are required", ports.ErrInvalidInput)
	}
	canonName, err := CanonicalProviderEscrowName(providerName)
	if err != nil {
		return "", err
	}
	minLen := 2 + escrowX25519KeySize + escrowGCMNonceSize + escrowGCMTagSize + 1
	if len(ciphertext) < minLen || ciphertext[0] != escrowEnvelopeVersion {
		return "", ErrEscrowDecryptFailed
	}

	mode := KeyMode(ciphertext[1])
	var x25519PrivBytes []byte
	switch mode {
	case KeyModeEd25519:
		switch len(recipientPriv) {
		case ed25519.PrivateKeySize:
			x25519PrivBytes, err = Ed25519PrivateKeyToX25519(ed25519.PrivateKey(recipientPriv))
			if err != nil {
				return "", ErrEscrowDecryptFailed
			}
		case escrowX25519KeySize:
			x25519PrivBytes = append([]byte(nil), recipientPriv...)
		default:
			return "", ErrEscrowDecryptFailed
		}
	case KeyModeX25519:
		if len(recipientPriv) != escrowX25519KeySize {
			return "", ErrEscrowDecryptFailed
		}
		x25519PrivBytes = append([]byte(nil), recipientPriv...)
	default:
		return "", ErrEscrowDecryptFailed
	}
	defer zeroBytes(x25519PrivBytes)

	priv, err := ecdh.X25519().NewPrivateKey(x25519PrivBytes)
	if err != nil {
		return "", ErrEscrowDecryptFailed
	}
	ephPubBytes := ciphertext[2 : 2+escrowX25519KeySize]
	ephPub, err := ecdh.X25519().NewPublicKey(ephPubBytes)
	if err != nil {
		return "", ErrEscrowDecryptFailed
	}
	shared, err := priv.ECDH(ephPub)
	if err != nil {
		return "", ErrEscrowDecryptFailed
	}
	defer zeroBytes(shared)

	pubBytes := priv.PublicKey().Bytes()
	aad := buildProviderEscrowAAD(acct, devID, canonName)
	salt := make([]byte, 0, len(ephPubBytes)+len(pubBytes))
	salt = append(salt, ephPubBytes...)
	salt = append(salt, pubBytes...)

	aesKey, err := hkdf.Key(sha256.New, shared, salt, string(aad), escrowAESKeySize)
	if err != nil {
		return "", ErrEscrowDecryptFailed
	}
	defer zeroBytes(aesKey)

	block, err := aes.NewCipher(aesKey)
	if err != nil {
		return "", ErrEscrowDecryptFailed
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return "", ErrEscrowDecryptFailed
	}
	nonceStart := 2 + escrowX25519KeySize
	nonceEnd := nonceStart + gcm.NonceSize()
	nonce := ciphertext[nonceStart:nonceEnd]
	sealed := ciphertext[nonceEnd:]

	plainBytes, err := gcm.Open(nil, nonce, sealed, aad)
	if err != nil {
		return "", ErrEscrowDecryptFailed
	}
	defer zeroBytes(plainBytes)

	return string(plainBytes), nil
}

// --- Opt-in Key Escrow Service & Failover Readiness Check ---

// EscrowConfig configures an EscrowService.
type EscrowConfig struct {
	// Escrows is the required tenant-scoped key_escrow repository.
	Escrows ports.KeyEscrowRepo[computersstore.KeyEscrow]

	// Devices is the required tenant-scoped devices repository used to verify
	// companion device eligibility and retrieve the device public key.
	Devices ports.DeviceRepo[devicesstore.Device]

	// Tx optionally wraps escrow writes atomically.
	Tx ports.Tx

	// Audit optionally records fail-closed audit rows (never logging secrets).
	Audit AuditRecorder

	// Clock controls timestamps (defaults to ports.RealClock{}).
	Clock ports.Clock

	// Telemetry supplies OTel tracer and logger.
	Telemetry *telemetry.Providers

	// Tracer optionally overrides Telemetry.TracerProvider.
	Tracer trace.Tracer

	// Logger optionally overrides Telemetry.Logger.
	Logger *slog.Logger
}

// StoreEscrowRequest requests opt-in storage of an encrypted provider API key
// for a companion device.
//
// Callers may either pass Ciphertext already encrypted on the host device to
// the companion's public key, OR pass Plaintext (which StoreEscrow immediately
// encrypts to the companion's public key and zeroes without ever persisting or
// logging plaintext).
type StoreEscrowRequest struct {
	// OptIn MUST be true; provider key escrow is strictly opt-in (DESIGN.md §9).
	OptIn bool

	// DeviceID is the target companion device ULID.
	DeviceID string

	// Provider is the own-key provider ID (for example "anthropic", "openai").
	Provider string

	// Plaintext is optional plaintext key material encrypted immediately to the
	// companion's public key. Ignored when Ciphertext is provided. Never logged.
	Plaintext string

	// Ciphertext is optional client-sealed ciphertext encrypted to the
	// companion's device public key.
	Ciphertext []byte

	// KeyMode selects Ed25519 (default for devices.public_key) or X25519 when
	// sealing Plaintext.
	KeyMode KeyMode

	// RecipientPublicKey optionally overrides devices.public_key when sealing
	// Plaintext (for example when using an explicit X25519 companion key).
	RecipientPublicKey []byte

	// Actor identifies who opted in to escrow for audit logging.
	Actor string
}

// String redacts StoreEscrowRequest so secrets can never leak via formatting.
func (StoreEscrowRequest) String() string { return "placement.StoreEscrowRequest{[REDACTED]}" }

// EscrowMeta is a secret-free summary of a stored key_escrow row.
type EscrowMeta struct {
	ID              string
	AccountID       string
	DeviceID        string
	Name            string
	Provider        string
	CiphertextBytes int
}

// ProviderModelRequirement describes one configured model role on a bot and
// whether it requires an own-key API credential on a failover companion.
type ProviderModelRequirement struct {
	Role           string `json:"role"`
	Engine         string `json:"engine"`
	Model          string `json:"model"`
	RequiresOwnKey bool   `json:"requires_own_key"`
}

// FailoverKeyReadiness summarizes whether a companion device has all required
// provider keys to execute a bot's configured models without switching models.
type FailoverKeyReadiness struct {
	Ready             bool                       `json:"ready"`
	ErrorCode         string                     `json:"error_code,omitempty"`
	BotID             string                     `json:"bot_id"`
	CompanionDeviceID string                     `json:"companion_device_id"`
	Requirements      []ProviderModelRequirement `json:"requirements,omitempty"`
	ManagedProviders  []string                   `json:"managed_providers,omitempty"`
	EscrowedProviders []string                   `json:"escrowed_providers,omitempty"`
	MissingProviders  []string                   `json:"missing_providers,omitempty"`
	EscrowedRecords   []computersstore.KeyEscrow `json:"-"`
}

// EscrowService manages opt-in companion provider key escrow and validates
// companion provider-key availability during failover (AC-2).
type EscrowService struct {
	escrows ports.KeyEscrowRepo[computersstore.KeyEscrow]
	devices ports.DeviceRepo[devicesstore.Device]
	tx      ports.Tx
	audit   AuditRecorder
	clock   ports.Clock
	tracer  trace.Tracer
	logger  *slog.Logger

	locksMu sync.Mutex
	locks   map[string]*sync.Mutex
}

// NewEscrowService constructs a validated EscrowService from cfg.
func NewEscrowService(cfg EscrowConfig) (*EscrowService, error) {
	if cfg.Escrows == nil {
		return nil, fmt.Errorf("placement: key_escrow repo is required: %w", ports.ErrInvalidInput)
	}
	if cfg.Devices == nil {
		return nil, fmt.Errorf("placement: devices repo is required: %w", ports.ErrInvalidInput)
	}
	clk := cfg.Clock
	if clk == nil {
		clk = ports.RealClock{}
	}
	return &EscrowService{
		escrows: cfg.Escrows,
		devices: cfg.Devices,
		tx:      cfg.Tx,
		audit:   cfg.Audit,
		clock:   clk,
		tracer:  resolveTracer(cfg.Tracer, cfg.Telemetry),
		logger:  resolveLogger(cfg.Logger, cfg.Telemetry),
		locks:   make(map[string]*sync.Mutex),
	}, nil
}

// StoreEscrow persists an opt-in escrowed provider key encrypted to the target
// companion device's public key. Plaintext is never persisted or logged.
func (s *EscrowService) StoreEscrow(ctx context.Context, req StoreEscrowRequest) (EscrowMeta, error) {
	if s == nil {
		return EscrowMeta{}, fmt.Errorf("placement: escrow service is nil: %w", ports.ErrInvalidInput)
	}
	acct, err := ports.RequireAccount(ctx)
	if err != nil {
		return EscrowMeta{}, err
	}
	if !req.OptIn {
		s.logOutcome(ctx, acct, "", "", "escrow_opt_in_required")
		return EscrowMeta{}, ErrEscrowOptInRequired
	}
	devID := strings.TrimSpace(req.DeviceID)
	if devID == "" {
		return EscrowMeta{}, fmt.Errorf("%w: device_id is required", ports.ErrInvalidInput)
	}
	canonName, err := CanonicalProviderEscrowName(req.Provider)
	if err != nil {
		return EscrowMeta{}, err
	}
	provider := normalizeProviderID(req.Provider)

	ctx, span := s.tracer.Start(ctx, "placement.escrow.store",
		trace.WithAttributes(attribute.String("provider", provider)),
	)
	defer span.End()

	dev, err := s.devices.Get(ctx, devID)
	if err != nil {
		span.RecordError(err)
		span.SetStatus(codes.Error, "device_lookup_failed")
		s.logOutcome(ctx, acct, "", "", "escrow_device_lookup_failed")
		return EscrowMeta{}, err
	}
	if !strings.EqualFold(strings.TrimSpace(dev.Kind), devicesstore.DeviceKindCompanion) {
		span.SetStatus(codes.Error, "not_companion")
		s.logOutcome(ctx, acct, "", "", "escrow_not_companion")
		return EscrowMeta{}, fmt.Errorf("%w: device %s has kind=%q, want companion", ErrInvalidCompanion, dev.ID, dev.Kind)
	}
	if dev.RevokedAt != nil {
		span.SetStatus(codes.Error, "device_revoked")
		s.logOutcome(ctx, acct, "", "", "escrow_device_revoked")
		return EscrowMeta{}, ErrDeviceRevoked
	}

	var ciphertext []byte
	if len(req.Ciphertext) > 0 {
		// Validate envelope framing before storing pre-sealed ciphertext.
		minLen := 2 + escrowX25519KeySize + escrowGCMNonceSize + escrowGCMTagSize + 1
		if len(req.Ciphertext) < minLen || req.Ciphertext[0] != escrowEnvelopeVersion {
			return EscrowMeta{}, fmt.Errorf("%w: invalid escrow ciphertext envelope", ports.ErrInvalidInput)
		}
		ciphertext = append([]byte(nil), req.Ciphertext...)
	} else {
		if req.Plaintext == "" {
			return EscrowMeta{}, fmt.Errorf("%w: either plaintext or ciphertext is required", ports.ErrInvalidInput)
		}
		mode := req.KeyMode
		if mode == 0 {
			mode = KeyModeEd25519
		}
		pubKey := req.RecipientPublicKey
		if len(pubKey) == 0 {
			pubKey = dev.PublicKey
		}
		sealed, sealErr := SealProviderKey(req.Plaintext, pubKey, mode, acct, dev.ID, provider)
		if sealErr != nil {
			span.RecordError(sealErr)
			span.SetStatus(codes.Error, "seal_failed")
			s.logOutcome(ctx, acct, "", "", "escrow_seal_failed")
			return EscrowMeta{}, sealErr
		}
		ciphertext = sealed
	}

	mu := s.lockForKey(acct, dev.ID, provider)
	mu.Lock()
	defer mu.Unlock()

	auditEntry := AuditEntry{
		Actor:   req.Actor,
		Action:  "key_escrow.store",
		Kind:    "credential_change",
		Target:  canonName,
		Outcome: "allow",
	}

	if s.audit != nil && !s.canAuditInTx() {
		if _, preErr := s.listByDevice(ctx, dev.ID); preErr != nil {
			span.RecordError(preErr)
			span.SetStatus(codes.Error, "list_failed")
			s.logOutcome(ctx, acct, "", "", "escrow_list_failed")
			return EscrowMeta{}, fmt.Errorf("placement: list device escrow rows: %w", preErr)
		}
		if auditErr := s.audit.Record(ctx, auditEntry); auditErr != nil {
			span.RecordError(auditErr)
			span.SetStatus(codes.Error, "audit_failed")
			s.logOutcome(ctx, acct, "", "", "escrow_audit_failed")
			return EscrowMeta{}, fmt.Errorf("%w: %v", ErrAuditUnavailable, auditErr)
		}
	}

	// Atomically look up, replace, and deduplicate ALL matching
	// (account_id, device_id, name) rows inside one transaction. Propagate
	// lookup errors instead of inserting blind duplicates.
	var row computersstore.KeyEscrow
	err = s.runInTx(ctx, func(txCtx context.Context) error {
		rows, listErr := s.listByDevice(txCtx, dev.ID)
		if listErr != nil {
			return fmt.Errorf("placement: list device escrow rows: %w", listErr)
		}
		matching := matchingEscrowRowsNewestFirst(rows, provider)
		keepID := ""
		if len(matching) > 0 {
			keepID = matching[0].ID
		} else {
			keepID = devicesstore.NewULID(s.clock.Now().UTC())
		}

		row = computersstore.KeyEscrow{
			ID:         keepID,
			AccountID:  acct,
			DeviceID:   dev.ID,
			Name:       canonName,
			Ciphertext: ciphertext,
		}
		if putErr := s.escrows.Put(txCtx, row); putErr != nil {
			return putErr
		}
		if len(matching) > 1 {
			for _, dup := range matching[1:] {
				if dup.ID == keepID {
					continue
				}
				if delErr := s.escrows.Delete(txCtx, dup.ID); delErr != nil && !errors.Is(delErr, ports.ErrNotFound) {
					return fmt.Errorf("placement: remove duplicate escrow row %s: %w", dup.ID, delErr)
				}
			}
		}
		if s.audit != nil && s.canAuditInTx() {
			if auditErr := s.audit.Record(txCtx, auditEntry); auditErr != nil {
				return fmt.Errorf("%w: %v", ErrAuditUnavailable, auditErr)
			}
		}
		return nil
	})
	if err != nil {
		outcome := "escrow_persist_failed"
		if errors.Is(err, ErrAuditUnavailable) {
			outcome = "escrow_audit_failed"
		}
		span.RecordError(err)
		span.SetStatus(codes.Error, outcome)
		s.logOutcome(ctx, acct, "", "", outcome)
		return EscrowMeta{}, err
	}

	span.SetStatus(codes.Ok, "escrow_stored")
	s.logOutcome(ctx, acct, "", "", "escrow_stored")
	return EscrowMeta{
		ID:              row.ID,
		AccountID:       acct,
		DeviceID:        row.DeviceID,
		Name:            row.Name,
		Provider:        provider,
		CiphertextBytes: len(row.Ciphertext),
	}, nil
}

// GetProviderEscrow retrieves the newest escrowed ciphertext row for
// (deviceID, provider) in the context account, verifying the device belongs to
// the account and is not revoked. Returns ports.ErrNotFound if not escrowed or
// owned by another tenant.
func (s *EscrowService) GetProviderEscrow(ctx context.Context, deviceID, provider string) (computersstore.KeyEscrow, error) {
	if s == nil {
		return computersstore.KeyEscrow{}, fmt.Errorf("placement: escrow service is nil: %w", ports.ErrInvalidInput)
	}
	if _, err := ports.RequireAccount(ctx); err != nil {
		return computersstore.KeyEscrow{}, err
	}
	devID := strings.TrimSpace(deviceID)
	if devID == "" {
		return computersstore.KeyEscrow{}, fmt.Errorf("%w: device_id is required", ports.ErrInvalidInput)
	}
	p := normalizeProviderID(provider)
	if p == "" {
		return computersstore.KeyEscrow{}, fmt.Errorf("%w: provider is required", ports.ErrInvalidInput)
	}
	dev, err := s.devices.Get(ctx, devID)
	if err != nil {
		return computersstore.KeyEscrow{}, err
	}
	if dev.RevokedAt != nil {
		return computersstore.KeyEscrow{}, ErrDeviceRevoked
	}
	rows, err := s.listByDevice(ctx, dev.ID)
	if err != nil {
		return computersstore.KeyEscrow{}, err
	}
	matching := matchingEscrowRowsNewestFirst(rows, p)
	if len(matching) > 0 {
		return matching[0], nil
	}
	return computersstore.KeyEscrow{}, ports.ErrNotFound
}

// ListEscrowForDevice lists all escrowed key rows belonging to deviceID in the
// context account (returning ports.ErrNotFound across tenants).
func (s *EscrowService) ListEscrowForDevice(ctx context.Context, deviceID string) ([]computersstore.KeyEscrow, error) {
	if s == nil {
		return nil, fmt.Errorf("placement: escrow service is nil: %w", ports.ErrInvalidInput)
	}
	if _, err := ports.RequireAccount(ctx); err != nil {
		return nil, err
	}
	devID := strings.TrimSpace(deviceID)
	if devID == "" {
		return nil, fmt.Errorf("%w: device_id is required", ports.ErrInvalidInput)
	}
	dev, err := s.devices.Get(ctx, devID)
	if err != nil {
		return nil, err
	}
	if dev.RevokedAt != nil {
		return nil, ErrDeviceRevoked
	}
	return s.listByDevice(ctx, dev.ID)
}

// RevokeEscrow atomically deletes ALL escrowed key rows for (deviceID, provider)
// in the context account.
func (s *EscrowService) RevokeEscrow(ctx context.Context, deviceID, provider, actor string) error {
	if s == nil {
		return fmt.Errorf("placement: escrow service is nil: %w", ports.ErrInvalidInput)
	}
	acct, err := ports.RequireAccount(ctx)
	if err != nil {
		return err
	}
	devID := strings.TrimSpace(deviceID)
	p := normalizeProviderID(provider)
	if devID == "" || p == "" {
		return fmt.Errorf("%w: device_id and provider are required", ports.ErrInvalidInput)
	}
	if _, err := s.devices.Get(ctx, devID); err != nil {
		return err
	}

	mu := s.lockForKey(acct, devID, p)
	mu.Lock()
	defer mu.Unlock()

	preRows, err := s.listByDevice(ctx, devID)
	if err != nil {
		return err
	}
	if len(matchingEscrowRowsNewestFirst(preRows, p)) == 0 {
		return ports.ErrNotFound
	}
	if s.audit != nil {
		if auditErr := s.audit.Record(ctx, AuditEntry{
			Actor:   actor,
			Action:  "key_escrow.revoke",
			Kind:    "credential_change",
			Target:  ProviderKeyPrefix + p,
			Outcome: "allow",
		}); auditErr != nil {
			return fmt.Errorf("%w: %v", ErrAuditUnavailable, auditErr)
		}
	}

	if err := s.runInTx(ctx, func(txCtx context.Context) error {
		rows, listErr := s.listByDevice(txCtx, devID)
		if listErr != nil {
			return listErr
		}
		matching := matchingEscrowRowsNewestFirst(rows, p)
		if len(matching) == 0 {
			return ports.ErrNotFound
		}
		for _, row := range matching {
			if delErr := s.escrows.Delete(txCtx, row.ID); delErr != nil && !errors.Is(delErr, ports.ErrNotFound) {
				return delErr
			}
		}
		return nil
	}); err != nil {
		return err
	}
	s.logOutcome(ctx, acct, "", "", "escrow_revoked")
	return nil
}

// CheckFailoverKeys evaluates whether companionDeviceID has escrowed provider
// keys for every own-key provider configured on bot.
//
// Invariant (HA-PLACEMENT AC-2):
//   - Bots using HUGO managed inference ("hugo" or "cloud:*") do not require
//     own-key escrow because companions authenticate with their device token.
//   - Bots configured on an own-key provider (for example "anthropic") WITHOUT
//     an escrowed key on companionDeviceID MUST fail with *NoKeyOnCompanionError
//     (wrapping ErrNoKeyOnCompanion, Code == "no_key_on_companion") and NEVER
//     silently switch to another model or engine.
func (s *EscrowService) CheckFailoverKeys(ctx context.Context, bot botsstore.Bot, companionDeviceID string) (FailoverKeyReadiness, error) {
	if s == nil {
		return FailoverKeyReadiness{}, fmt.Errorf("placement: escrow service is nil: %w", ports.ErrInvalidInput)
	}
	acct, err := ports.RequireAccount(ctx)
	if err != nil {
		return FailoverKeyReadiness{}, err
	}
	devID := strings.TrimSpace(companionDeviceID)
	if devID == "" {
		return FailoverKeyReadiness{}, fmt.Errorf("%w: companion device_id is required", ports.ErrInvalidInput)
	}

	ctx, span := s.tracer.Start(ctx, "placement.escrow.check_failover_keys")
	defer span.End()

	dev, err := s.devices.Get(ctx, devID)
	if err != nil {
		span.RecordError(err)
		span.SetStatus(codes.Error, "device_lookup_failed")
		return FailoverKeyReadiness{}, err
	}
	if !strings.EqualFold(strings.TrimSpace(dev.Kind), devicesstore.DeviceKindCompanion) {
		return FailoverKeyReadiness{}, fmt.Errorf("%w: device %s is not a companion", ErrInvalidCompanion, dev.ID)
	}
	if dev.RevokedAt != nil {
		return FailoverKeyReadiness{}, ErrDeviceRevoked
	}

	reqs := ExtractBotModelRequirements(bot.Models)
	rows, err := s.listByDevice(ctx, dev.ID)
	if err != nil {
		return FailoverKeyReadiness{}, err
	}

	readiness := FailoverKeyReadiness{
		Ready:             true,
		BotID:             bot.ID,
		CompanionDeviceID: dev.ID,
		Requirements:      reqs,
	}

	seenManaged := make(map[string]struct{})
	seenEscrowed := make(map[string]struct{})
	seenMissing := make(map[string]struct{})

	for _, req := range reqs {
		if !req.RequiresOwnKey {
			if _, ok := seenManaged[req.Engine]; !ok {
				seenManaged[req.Engine] = struct{}{}
				readiness.ManagedProviders = append(readiness.ManagedProviders, req.Engine)
			}
			continue
		}

		var matched *computersstore.KeyEscrow
		for _, candidate := range matchingEscrowRowsNewestFirst(rows, req.Engine) {
			if len(candidate.Ciphertext) > 0 {
				cp := candidate
				matched = &cp
				break
			}
		}
		if matched != nil {
			if _, ok := seenEscrowed[req.Engine]; !ok {
				seenEscrowed[req.Engine] = struct{}{}
				readiness.EscrowedProviders = append(readiness.EscrowedProviders, req.Engine)
				readiness.EscrowedRecords = append(readiness.EscrowedRecords, *matched)
			}
		} else {
			if _, ok := seenMissing[req.Engine]; !ok {
				seenMissing[req.Engine] = struct{}{}
				readiness.MissingProviders = append(readiness.MissingProviders, req.Engine)
			}
		}
	}

	slices.Sort(readiness.ManagedProviders)
	slices.Sort(readiness.EscrowedProviders)
	slices.Sort(readiness.MissingProviders)

	if len(readiness.MissingProviders) > 0 {
		readiness.Ready = false
		readiness.ErrorCode = CodeNoKeyOnCompanion
		noKeyErr := &NoKeyOnCompanionError{
			Code:              CodeNoKeyOnCompanion,
			BotID:             bot.ID,
			CompanionDeviceID: dev.ID,
			MissingProviders:  slices.Clone(readiness.MissingProviders),
			ConfiguredModels:  slices.Clone(reqs),
		}
		span.RecordError(noKeyErr)
		span.SetStatus(codes.Error, CodeNoKeyOnCompanion)
		s.logOutcome(ctx, acct, bot.ID, "", CodeNoKeyOnCompanion)
		return readiness, noKeyErr
	}

	span.SetStatus(codes.Ok, "failover_keys_ready")
	s.logOutcome(ctx, acct, bot.ID, "", "failover_keys_ready")
	return readiness, nil
}

// ExtractBotModelRequirements parses bots.models JSON (supporting object
// ModelRef roles like {"main":{"engine":"anthropic","model":"..."}} and scalar
// shorthand like {"main":"anthropic/claude-sonnet-4-5"} or
// {"main":"local:anthropic/claude-sonnet-4-5"} / {"main":"cloud:anthropic/..."}).
func ExtractBotModelRequirements(modelsJSON botsstore.JSON) []ProviderModelRequirement {
	trimmed := strings.TrimSpace(string(modelsJSON))
	if trimmed == "" || trimmed == "null" || trimmed == "{}" {
		return nil
	}
	var raw map[string]json.RawMessage
	if err := json.Unmarshal([]byte(trimmed), &raw); err != nil {
		return nil
	}
	roles := make([]string, 0, len(raw))
	for role := range raw {
		roles = append(roles, role)
	}
	slices.Sort(roles)

	out := make([]ProviderModelRequirement, 0, len(roles))
	for _, role := range roles {
		val := strings.TrimSpace(string(raw[role]))
		if val == "" || val == "null" {
			continue
		}
		req, ok := parseRoleModelRequirement(role, raw[role])
		if !ok {
			continue
		}
		out = append(out, req)
	}
	return out
}

func parseRoleModelRequirement(role string, raw json.RawMessage) (ProviderModelRequirement, bool) {
	// Object form: {"engine":"anthropic","model":"claude-sonnet-4-5","auth":"own_key"}
	var obj struct {
		Engine   string `json:"engine"`
		Provider string `json:"provider"`
		Model    string `json:"model"`
		Ref      string `json:"ref"`
		Scope    string `json:"scope"`
	}
	if err := json.Unmarshal(raw, &obj); err == nil {
		eng := strings.ToLower(strings.TrimSpace(obj.Engine))
		if eng == "" {
			eng = strings.ToLower(strings.TrimSpace(obj.Provider))
		}
		model := strings.TrimSpace(obj.Model)
		if model == "" {
			model = strings.TrimSpace(obj.Ref)
		}
		if eng == "" && model != "" {
			return parseModelRefString(role, model)
		}
		if eng == "" {
			return ProviderModelRequirement{}, false
		}
		requiresOwnKey := engineRequiresOwnKey(eng, model, obj.Scope)
		return ProviderModelRequirement{
			Role:           role,
			Engine:         eng,
			Model:          model,
			RequiresOwnKey: requiresOwnKey,
		}, true
	}

	// Scalar string form: "anthropic/claude-sonnet-4-5", "local:anthropic/...", "cloud:anthropic/...", "hugo/smart"
	var scalar string
	if err := json.Unmarshal(raw, &scalar); err == nil {
		return parseModelRefString(role, scalar)
	}
	return ProviderModelRequirement{}, false
}

func parseModelRefString(role, ref string) (ProviderModelRequirement, bool) {
	s := strings.TrimSpace(ref)
	if s == "" {
		return ProviderModelRequirement{}, false
	}
	lower := strings.ToLower(s)
	if strings.HasPrefix(lower, "cloud:") {
		rest := s[len("cloud:"):]
		eng := "hugo"
		if prov, _, ok := strings.Cut(rest, "/"); ok && strings.TrimSpace(prov) != "" {
			eng = strings.ToLower(strings.TrimSpace(prov))
		}
		return ProviderModelRequirement{
			Role:           role,
			Engine:         eng,
			Model:          s,
			RequiresOwnKey: false,
		}, true
	}
	if strings.HasPrefix(lower, "local:") {
		rest := s[len("local:"):]
		prov, model, ok := strings.Cut(rest, "/")
		if !ok {
			prov = rest
			model = rest
		}
		eng := strings.ToLower(strings.TrimSpace(prov))
		if eng == "" {
			return ProviderModelRequirement{}, false
		}
		return ProviderModelRequirement{
			Role:           role,
			Engine:         eng,
			Model:          strings.TrimSpace(model),
			RequiresOwnKey: engineRequiresOwnKey(eng, model, "local"),
		}, true
	}
	if prov, model, ok := strings.Cut(s, "/"); ok {
		eng := strings.ToLower(strings.TrimSpace(prov))
		if eng == "" {
			return ProviderModelRequirement{}, false
		}
		return ProviderModelRequirement{
			Role:           role,
			Engine:         eng,
			Model:          strings.TrimSpace(model),
			RequiresOwnKey: engineRequiresOwnKey(eng, model, ""),
		}, true
	}
	return ProviderModelRequirement{
		Role:           role,
		Engine:         lower,
		Model:          s,
		RequiresOwnKey: engineRequiresOwnKey(lower, s, ""),
	}, true
}

func engineRequiresOwnKey(engine, model, scope string) bool {
	eng := strings.ToLower(strings.TrimSpace(engine))
	sc := strings.ToLower(strings.TrimSpace(scope))
	if sc == "cloud" || sc == "hugo_cloud" || sc == "managed" {
		return false
	}
	if strings.HasPrefix(strings.ToLower(strings.TrimSpace(model)), "cloud:") {
		return false
	}
	switch eng {
	case "", "hugo", "hugo_cloud", "cloud", "fake", "ollama", "vllm", "mlx", "lmstudio":
		return false
	default:
		return true
	}
}

func (s *EscrowService) listByDevice(ctx context.Context, deviceID string) ([]computersstore.KeyEscrow, error) {
	var all []computersstore.KeyEscrow
	cursor := ""
	for {
		page, err := s.escrows.List(ctx, ports.ListOpts{
			Cursor: cursor,
			Limit:  ports.MaxPageLimit,
			Filter: map[string]string{"device_id": deviceID},
		})
		if err != nil {
			return nil, err
		}
		all = append(all, page.Items...)
		if page.NextCursor == "" || len(page.Items) == 0 {
			break
		}
		cursor = page.NextCursor
	}
	return all, nil
}

func (s *EscrowService) runInTx(ctx context.Context, fn func(txCtx context.Context) error) error {
	if s.tx != nil {
		return s.tx.InTx(ctx, fn)
	}
	return fn(ctx)
}

func (s *EscrowService) logOutcome(ctx context.Context, acct, botID, runID, outcome string) {
	if s == nil || s.logger == nil {
		return
	}
	s.logger.InfoContext(ctx, LogEvent,
		slog.String("account_id", acct),
		slog.String("bot_id", botID),
		slog.String("run_id", runID),
		slog.String("outcome", outcome),
	)
}

func (s *EscrowService) canAuditInTx() bool {
	if s.tx == nil {
		return false
	}
	if cs, ok := s.tx.(*computersstore.Store); ok && cs.Dialect() == computersstore.DialectSQLite {
		if _, isChain := s.audit.(*AuditChainRecorder); isChain {
			return false
		}
	}
	return true
}

func (s *EscrowService) lockForKey(acct, deviceID, provider string) *sync.Mutex {
	key := acct + "\x00" + deviceID + "\x00" + provider
	s.locksMu.Lock()
	defer s.locksMu.Unlock()
	mu, ok := s.locks[key]
	if !ok {
		mu = &sync.Mutex{}
		s.locks[key] = mu
	}
	return mu
}

// matchingEscrowRowsNewestFirst filters rows for normalizedProvider and orders
// them newest-first (descending lexicographic ULID ID) so reads and rotations
// always prefer the latest rotated key even if duplicate rows exist.
func matchingEscrowRowsNewestFirst(rows []computersstore.KeyEscrow, normalizedProvider string) []computersstore.KeyEscrow {
	var matching []computersstore.KeyEscrow
	for _, row := range rows {
		if matchesProviderEscrowName(row.Name, normalizedProvider) {
			matching = append(matching, row)
		}
	}
	slices.SortFunc(matching, func(a, b computersstore.KeyEscrow) int {
		return strings.Compare(b.ID, a.ID)
	})
	return matching
}

func matchesProviderEscrowName(storedName, normalizedProvider string) bool {
	s := strings.ToLower(strings.TrimSpace(storedName))
	return s == normalizedProvider || s == ProviderKeyPrefix+normalizedProvider
}

func buildProviderEscrowAAD(accountID, deviceID, canonName string) []byte {
	return []byte("hugo-provider-escrow:v1\x00" + accountID + "\x00" + deviceID + "\x00" + canonName)
}

func littleEndianToBigInt(b []byte) *big.Int {
	be := make([]byte, len(b))
	for i := range b {
		be[len(b)-1-i] = b[i]
	}
	return new(big.Int).SetBytes(be)
}

func bigIntToLittleEndian32(v *big.Int) []byte {
	be := v.Bytes()
	var out [32]byte
	for i := 0; i < len(be) && i < 32; i++ {
		out[i] = be[len(be)-1-i]
	}
	return out[:]
}

func isAllZeroBytes(b []byte) bool {
	var acc byte
	for _, v := range b {
		acc |= v
	}
	return acc == 0
}

func zeroBytes(b []byte) {
	for i := range b {
		b[i] = 0
	}
}
