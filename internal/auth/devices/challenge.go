// Package devices implements the HUGO device-link flow (`startDeviceLink`,
// `approveDeviceLink`, `pollDeviceLink`), Ed25519 device credential minting and
// verification, tunnel handshake challenge verification, and tenant-scoped
// device inventory/revocation handlers wired into hugo-cloud.
package devices

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"sync"

	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/attribute"
	"gorm.io/gorm"

	storedevices "github.com/hugo-ai/hugo/internal/store/devices"
	"github.com/hugo-ai/hugo/internal/telemetry"
	"github.com/hugo-ai/hugo/pkg/ports"
)

const (
	// NonceSize is the required byte length of a tunnel handshake challenge nonce.
	NonceSize = 32

	// CodeDeviceRevoked is the stable close/error reason code returned when a
	// revoked device attempts to authenticate a tunnel handshake.
	CodeDeviceRevoked = "device_revoked"

	// CodeInvalidSignature is the stable close/error reason code returned when a
	// tunnel handshake challenge fails Ed25519 verification or names an unknown
	// device.
	CodeInvalidSignature = "invalid_signature"
)

var (
	// ErrDeviceRevoked is returned by Verifier.Verify when a device with a valid
	// Ed25519 challenge signature has a non-nil revoked_at timestamp.
	ErrDeviceRevoked = errors.New("devices: device_revoked")

	// ErrInvalidChallenge is returned by Verifier.Verify when the nonce, device
	// identifier, server name, public key, or Ed25519 signature is invalid or the
	// device does not exist.
	ErrInvalidChallenge = fmt.Errorf("%w: invalid device challenge", ports.ErrBadSignature)
)

// ChallengeReasonCode maps a tunnel challenge verification error to its stable
// machine-readable wire close reason code.
func ChallengeReasonCode(err error) string {
	switch {
	case err == nil:
		return ""
	case errors.Is(err, ErrDeviceRevoked):
		return CodeDeviceRevoked
	case errors.Is(err, ErrInvalidChallenge), errors.Is(err, ports.ErrBadSignature), errors.Is(err, ports.ErrNotFound):
		return CodeInvalidSignature
	default:
		return "challenge_error"
	}
}

// DeviceLookup resolves a device record by ID across tenants. It is used during
// the tunnel handshake (before an account context is established) and for
// cross-tenant 404 detection in tenant-scoped HTTP handlers.
type DeviceLookup interface {
	GetDeviceByID(ctx context.Context, deviceID string) (storedevices.Device, error)
}

// GORMDeviceLookup implements DeviceLookup directly over the devices SQL table.
type GORMDeviceLookup struct {
	db *gorm.DB
}

// NewGORMDeviceLookup constructs a DeviceLookup backed by db.
func NewGORMDeviceLookup(db *gorm.DB) *GORMDeviceLookup {
	if db == nil {
		return nil
	}
	return &GORMDeviceLookup{db: db}
}

// GetDeviceByID fetches one device row by primary key regardless of tenant.
func (l *GORMDeviceLookup) GetDeviceByID(ctx context.Context, deviceID string) (storedevices.Device, error) {
	if l == nil || l.db == nil {
		return storedevices.Device{}, ports.ErrNotFound
	}
	if strings.TrimSpace(deviceID) == "" {
		return storedevices.Device{}, ports.ErrNotFound
	}
	if ctx == nil {
		ctx = context.Background()
	}
	var out storedevices.Device
	err := l.db.WithContext(ctx).Where("id = ?", deviceID).Take(&out).Error
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return storedevices.Device{}, ports.ErrNotFound
		}
		return storedevices.Device{}, err
	}
	return out, nil
}

// MemoryDeviceLookup is a thread-safe in-memory DeviceLookup for tests and
// fake-backed compositions.
type MemoryDeviceLookup struct {
	mu      sync.RWMutex
	devices map[string]storedevices.Device
}

// NewMemoryDeviceLookup returns a MemoryDeviceLookup seeded with devices.
func NewMemoryDeviceLookup(items ...storedevices.Device) *MemoryDeviceLookup {
	m := &MemoryDeviceLookup{
		devices: make(map[string]storedevices.Device, len(items)),
	}
	for _, d := range items {
		m.Put(d)
	}
	return m
}

// Put inserts or replaces a device snapshot in the lookup table.
func (m *MemoryDeviceLookup) Put(d storedevices.Device) {
	if m == nil || strings.TrimSpace(d.ID) == "" {
		return
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.devices == nil {
		m.devices = make(map[string]storedevices.Device)
	}
	m.devices[d.ID] = cloneDevice(d)
}

// Delete removes a device snapshot from the lookup table.
func (m *MemoryDeviceLookup) Delete(deviceID string) {
	if m == nil {
		return
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	delete(m.devices, deviceID)
}

// GetDeviceByID returns the device with deviceID or ports.ErrNotFound.
func (m *MemoryDeviceLookup) GetDeviceByID(_ context.Context, deviceID string) (storedevices.Device, error) {
	if m == nil || strings.TrimSpace(deviceID) == "" {
		return storedevices.Device{}, ports.ErrNotFound
	}
	m.mu.RLock()
	defer m.mu.RUnlock()
	d, ok := m.devices[deviceID]
	if !ok {
		return storedevices.Device{}, ports.ErrNotFound
	}
	return cloneDevice(d), nil
}

// GenerateNonce returns a freshly generated 32-byte cryptographic challenge
// nonce for a tunnel handshake.
func GenerateNonce() ([]byte, error) {
	nonce := make([]byte, NonceSize)
	if _, err := rand.Read(nonce); err != nil {
		return nil, fmt.Errorf("devices: generate nonce: %w", err)
	}
	return nonce, nil
}

// ChallengePayload constructs the canonical signed message
// `nonce || device_id || server_name` defined in docs/spec/DESIGN.md §6.
func ChallengePayload(nonce []byte, deviceID, serverName string) []byte {
	payload := make([]byte, 0, len(nonce)+len(deviceID)+len(serverName))
	payload = append(payload, nonce...)
	payload = append(payload, deviceID...)
	payload = append(payload, serverName...)
	return payload
}

// SignChallenge signs `nonce || device_id || server_name` using priv.
func SignChallenge(priv ed25519.PrivateKey, nonce []byte, deviceID, serverName string) ([]byte, error) {
	if len(priv) != ed25519.PrivateKeySize {
		return nil, fmt.Errorf("%w: invalid Ed25519 private key length %d", ports.ErrInvalidInput, len(priv))
	}
	if err := validateChallengeInputs(nonce, deviceID, serverName); err != nil {
		return nil, err
	}
	sig := ed25519.Sign(priv, ChallengePayload(nonce, deviceID, serverName))
	return sig, nil
}

// VerifySignature checks an Ed25519 signature over `nonce || device_id || server_name`
// directly against pub without consulting storage.
func VerifySignature(pub ed25519.PublicKey, nonce []byte, deviceID, serverName string, sig []byte) error {
	if len(pub) != ed25519.PublicKeySize || isAllZero(pub) {
		return ErrInvalidChallenge
	}
	if err := validateChallengeInputs(nonce, deviceID, serverName); err != nil {
		return ErrInvalidChallenge
	}
	if len(sig) != ed25519.SignatureSize {
		return ErrInvalidChallenge
	}
	if !ed25519.Verify(pub, ChallengePayload(nonce, deviceID, serverName), sig) {
		return ErrInvalidChallenge
	}
	return nil
}

func validateChallengeInputs(nonce []byte, deviceID, serverName string) error {
	if len(nonce) != NonceSize {
		return fmt.Errorf("%w: challenge nonce must be %d bytes", ports.ErrInvalidInput, NonceSize)
	}
	if strings.TrimSpace(deviceID) == "" || strings.TrimSpace(deviceID) != deviceID {
		return fmt.Errorf("%w: device_id must be a non-empty identifier", ports.ErrInvalidInput)
	}
	if strings.TrimSpace(serverName) == "" || strings.TrimSpace(serverName) != serverName {
		return fmt.Errorf("%w: server_name must be non-empty", ports.ErrInvalidInput)
	}
	return nil
}

// VerifiedDevice describes the authenticated device returned by Verifier.Verify.
type VerifiedDevice struct {
	DeviceID  string
	AccountID string
	Name      string
	Kind      string
	PublicKey []byte
}

// Verifier validates Ed25519 tunnel handshake challenges against stored device
// records and rejects revoked devices with ErrDeviceRevoked (`device_revoked`).
type Verifier struct {
	lookup        DeviceLookup
	logger        *slog.Logger
	authDecisions telemetry.Int64Counter
}

// NewVerifier creates a tunnel challenge Verifier backed by lookup.
func NewVerifier(lookup DeviceLookup, logger *slog.Logger) *Verifier {
	if logger == nil {
		logger = slog.New(slog.DiscardHandler)
	}
	var authDecisions telemetry.Int64Counter
	if mp := otel.GetMeterProvider(); mp != nil {
		if c, err := telemetry.NewAuthDecisions(mp.Meter(telemetry.InstrumentationName)); err == nil {
			authDecisions = c
		}
	}
	return &Verifier{
		lookup:        lookup,
		logger:        logger,
		authDecisions: authDecisions,
	}
}

// WithAuthDecisions attaches a pre-bound `hugo.auth.decisions` counter from the
// application's telemetry MeterProvider so device-token decisions export even
// when global OTel providers are disabled.
func (v *Verifier) WithAuthDecisions(c telemetry.Int64Counter) *Verifier {
	if v != nil && c.Name() != "" {
		v.authDecisions = c
	}
	return v
}

// Verify checks a tunnel handshake response `(nonce, deviceID, serverName, sig)`
// against the device's registered Ed25519 public key and revocation state.
//
// Signature verification runs before the revocation check so unauthenticated
// callers cannot probe whether an arbitrary device ID has been revoked.
func (v *Verifier) Verify(ctx context.Context, nonce []byte, deviceID, serverName string, sig []byte) (VerifiedDevice, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if v == nil || v.lookup == nil {
		return VerifiedDevice{}, errors.New("devices: verifier lookup is nil")
	}
	if err := validateChallengeInputs(nonce, deviceID, serverName); err != nil || len(sig) != ed25519.SignatureSize {
		v.logChallenge(ctx, "", "challenge_failed")
		return VerifiedDevice{}, ErrInvalidChallenge
	}

	dev, err := v.lookup.GetDeviceByID(ctx, deviceID)
	if err != nil {
		if errors.Is(err, ports.ErrNotFound) {
			v.logChallenge(ctx, "", "challenge_failed")
			return VerifiedDevice{}, ErrInvalidChallenge
		}
		v.logChallenge(ctx, "", "challenge_error")
		return VerifiedDevice{}, fmt.Errorf("devices: lookup device for challenge: %w", err)
	}

	if err := VerifySignature(ed25519.PublicKey(dev.PublicKey), nonce, deviceID, serverName, sig); err != nil {
		v.logChallenge(ctx, dev.AccountID, "challenge_failed")
		return VerifiedDevice{}, ErrInvalidChallenge
	}

	if dev.RevokedAt != nil {
		v.logChallenge(ctx, dev.AccountID, "challenge_revoked")
		return VerifiedDevice{}, ErrDeviceRevoked
	}

	v.logChallenge(ctx, dev.AccountID, "challenge_verified")
	return VerifiedDevice{
		DeviceID:  dev.ID,
		AccountID: dev.AccountID,
		Name:      dev.Name,
		Kind:      dev.Kind,
		PublicKey: cloneBytes(dev.PublicKey),
	}, nil
}

// VerifyChallenge is a package-level convenience wrapper over NewVerifier(lookup, nil).Verify.
func VerifyChallenge(ctx context.Context, lookup DeviceLookup, nonce []byte, deviceID, serverName string, sig []byte) (VerifiedDevice, error) {
	return NewVerifier(lookup, nil).Verify(ctx, nonce, deviceID, serverName, sig)
}

func (v *Verifier) logChallenge(ctx context.Context, accountID, outcome string) {
	if v == nil {
		return
	}
	switch outcome {
	case "challenge_verified":
		v.authDecisions.Add(ctx, 1,
			attribute.String("flow", "device_token"),
			attribute.String("outcome", "allow"),
		)
	case "challenge_failed", "challenge_revoked":
		v.authDecisions.Add(ctx, 1,
			attribute.String("flow", "device_token"),
			attribute.String("outcome", "deny"),
		)
	case "challenge_error":
		v.authDecisions.Add(ctx, 1,
			attribute.String("flow", "device_token"),
			attribute.String("outcome", "error"),
		)
	}
	if v.logger == nil {
		return
	}
	v.logger.InfoContext(ctx, "auth.auth_device_cred",
		slog.String("account_id", accountID),
		slog.String("bot_id", ""),
		slog.String("run_id", ""),
		slog.String("outcome", outcome),
	)
}
