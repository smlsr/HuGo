package devices

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/url"
	"strings"
	"sync/atomic"
	"time"

	"github.com/hugo-ai/hugo/api/gen"
	"github.com/hugo-ai/hugo/cmd/hugo/dev"
	"github.com/hugo-ai/hugo/internal/httpx"
	storedevices "github.com/hugo-ai/hugo/internal/store/devices"
	"github.com/hugo-ai/hugo/pkg/ports"
)

const (
	// DefaultLinkTTL is the 10-minute lifetime of a pending device_links entry
	// per docs/spec/AUTH-TENANCY.md and AUTH-DEVICE-CRED AC-3.
	DefaultLinkTTL = 10 * time.Minute

	// DefaultPollInterval is the recommended polling interval returned to
	// devices awaiting approval.
	DefaultPollInterval = 5 * time.Second

	// DefaultCredentialTTL is the validity period of a minted EdDSA device
	// credential JWT. Active revocation takes effect immediately via revoked_at
	// and the device.revoked event.
	DefaultCredentialTTL = 365 * 24 * time.Hour

	// DefaultBaseURL is the fallback HUGO_BASE_URL used to construct
	// verification_url when none is configured.
	DefaultBaseURL = dev.DefaultIssuer

	// DefaultDeviceName is assigned when neither startDeviceLink,
	// approveDeviceLink, nor pollDeviceLink specifies a device name.
	DefaultDeviceName = "HUGO Device"

	// DeviceCredentialAudience is the JWT aud claim on minted device credentials.
	DeviceCredentialAudience = "hugo-device"

	// TokenUseDevice is the JWT token_use claim on minted device credentials.
	TokenUseDevice = "device"

	// CodeLinkExpired is the stable RFC 9457 problem code for HTTP 410 Gone on
	// expired device link codes.
	CodeLinkExpired = "link_expired"

	pollProofPrefix = "hugo-device-link-v1:"
	deviceCodePref  = "dlink_"

	// Crockford Base32 32-character alphabet (no I/L/O/U) for 8-character human
	// user codes formatted XXXX-XXXX (40 bits of entropy, uniform 5-bit indexing).
	userCodeChars = "0123456789ABCDEFGHJKMNPQRSTVWXYZ"
	userCodeLen   = 8
	maxNameLen    = 120
	maxVersionLen = 64
	maxReasonLen  = 256
)

// linkStateMagic prefixes a versioned binary payload stored in the shared
// device_links.public_key column so device metadata (name, kind, version)
// survives across API replicas without adding schema migrations.
// Format: linkStateMagic (9 bytes) || ed25519.PublicKey (32 bytes) || JSON linkStateMetadata.
// Legacy/plain rows with exact length 32 continue to decode as raw Ed25519 keys.
var linkStateMagic = []byte("HUGOLINK1")

type linkStateMetadata struct {
	Name            string `json:"n,omitempty"`
	Kind            string `json:"k,omitempty"`
	Version         string `json:"v,omitempty"`
	ApprovedName    string `json:"an,omitempty"`
	ApprovedKind    string `json:"ak,omitempty"`
	ApprovedVersion string `json:"av,omitempty"`
}

func (m linkStateMetadata) empty() bool {
	return m.Name == "" &&
		m.Kind == "" &&
		m.Version == "" &&
		m.ApprovedName == "" &&
		m.ApprovedKind == "" &&
		m.ApprovedVersion == ""
}

func encodeLinkState(pub ed25519.PublicKey, meta linkStateMetadata) ([]byte, error) {
	if len(pub) != ed25519.PublicKeySize || isAllZero(pub) {
		return nil, fmt.Errorf("%w: invalid Ed25519 public key", ports.ErrInvalidInput)
	}
	if meta.empty() {
		return cloneBytes(pub), nil
	}
	metaJSON, err := json.Marshal(meta)
	if err != nil {
		return nil, err
	}
	out := make([]byte, 0, len(linkStateMagic)+ed25519.PublicKeySize+len(metaJSON))
	out = append(out, linkStateMagic...)
	out = append(out, pub...)
	out = append(out, metaJSON...)
	return out, nil
}

func decodeLinkState(raw []byte) (ed25519.PublicKey, linkStateMetadata, bool) {
	if len(raw) == ed25519.PublicKeySize {
		if isAllZero(raw) {
			return nil, linkStateMetadata{}, false
		}
		return ed25519.PublicKey(cloneBytes(raw)), linkStateMetadata{}, true
	}
	minLen := len(linkStateMagic) + ed25519.PublicKeySize
	if len(raw) >= minLen && bytes.Equal(raw[:len(linkStateMagic)], linkStateMagic) {
		pubBytes := raw[len(linkStateMagic):minLen]
		if isAllZero(pubBytes) {
			return nil, linkStateMetadata{}, false
		}
		var meta linkStateMetadata
		if len(raw) > minLen {
			if err := json.Unmarshal(raw[minLen:], &meta); err != nil {
				return nil, linkStateMetadata{}, false
			}
		}
		return ed25519.PublicKey(cloneBytes(pubBytes)), meta, true
	}
	return nil, linkStateMetadata{}, false
}

var (
	// ErrLinkRefused is the single uniform refusal error returned for every
	// unauthenticated or invalid pollDeviceLink attempt (unknown/consumed
	// device_code, missing/malformed signature, or wrong Ed25519 key). The HTTP
	// handler ALWAYS maps ErrLinkRefused to one identical 401 problem+json body
	// (`code: "invalid_credentials"`) per docs/spec/AUTH-TENANCY.md §4.
	ErrLinkRefused = errors.New("devices: link refused")

	// ErrLinkExpired aliases storedevices.ErrLinkExpired so callers can match
	// either sentinel with errors.Is.
	ErrLinkExpired = storedevices.ErrLinkExpired

	// ErrCredentialExpired is returned by VerifyDeviceCredential when the EdDSA
	// device credential JWT's exp timestamp has elapsed.
	ErrCredentialExpired = errors.New("devices: device credential expired")
)

// DeviceLinkApprover is an optional extension of ports.Repo[storedevices.DeviceLink]
// satisfied by *storedevices.DeviceLinkRepo for single-query user-code lookup
// and atomic row-locked approval.
type DeviceLinkApprover interface {
	GetByUserCode(ctx context.Context, userCode string) (storedevices.DeviceLink, error)
	Approve(ctx context.Context, userCode, approvedBy string, now time.Time) (storedevices.DeviceLink, error)
}

// DeviceRevoker is an optional extension of ports.DeviceRepo[storedevices.Device]
// satisfied by *storedevices.DeviceRepo for atomic idempotent revocation.
type DeviceRevoker interface {
	Revoke(ctx context.Context, id string, at time.Time) error
}

// AccountResolver optionally resolves an account ULID to its human slug (e.g.
// "acme") for minted device credential metadata.
type AccountResolver interface {
	ResolveAccountSlug(ctx context.Context, accountID string) (string, bool)
}

// AccountResolverFunc adapts a function to AccountResolver.
type AccountResolverFunc func(ctx context.Context, accountID string) (string, bool)

// ResolveAccountSlug invokes f(ctx, accountID).
func (f AccountResolverFunc) ResolveAccountSlug(ctx context.Context, accountID string) (string, bool) {
	if f == nil {
		return "", false
	}
	return f(ctx, accountID)
}

// DeviceCredentialClaims represents the signed EdDSA JWT payload issued to a
// newly linked device when pollDeviceLink completes.
type DeviceCredentialClaims struct {
	Issuer      string `json:"iss"`
	Subject     string `json:"sub"`
	Audience    string `json:"aud"`
	AccountID   string `json:"acct"`
	AccountSlug string `json:"account,omitempty"`
	DeviceID    string `json:"device_id"`
	PKSHA256    string `json:"pk_sha256"`
	TokenUse    string `json:"token_use"`
	IssuedAt    int64  `json:"iat"`
	ExpiresAt   int64  `json:"exp"`
}

// ServiceConfig configures a device-link and device-lifecycle Service.
type ServiceConfig struct {
	// Devices is the tenant-scoped device repository (required).
	Devices ports.DeviceRepo[storedevices.Device]

	// Links is the global device_links repository (required).
	Links ports.Repo[storedevices.DeviceLink]

	// Tx provides atomic transactions across Links and Devices (optional; when
	// nil, operations execute sequentially).
	Tx ports.Tx

	// Lookup resolves devices across tenants for cross-tenant 404 detection and
	// tunnel challenge verification (optional).
	Lookup DeviceLookup

	// Bus publishes `device.revoked` events on RevokeDevice (optional).
	Bus ports.Bus

	// Clock supplies deterministic timestamps (defaults to ports.RealClock{}).
	Clock ports.Clock

	// SigningKey is the Ed25519 private key used to sign EdDSA device credential
	// JWTs. When nil, SigningKeyRaw is parsed via dev.ParseSigningKey. When
	// neither SigningKey nor SigningKeyRaw is provided, NewService fails closed
	// unless Env is explicitly "local" or "test".
	SigningKey ed25519.PrivateKey

	// SigningKeyRaw is an optional raw SESSION_SIGNING_KEY value parsed when
	// SigningKey is nil.
	SigningKeyRaw string

	// Env is the active HUGO_ENV (e.g. "local", "test", "ci", "dev", "prod").
	// Empty Env NEVER defaults to "local" for signing key fallback.
	Env string

	// BaseURL is the public HUGO base URL used to build verification_url and the
	// JWT `iss` claim (defaults to DefaultBaseURL).
	BaseURL string

	// LinkTTL is the pending link expiry window (defaults to DefaultLinkTTL = 10m).
	LinkTTL time.Duration

	// PollInterval is the advised poll cadence in seconds (defaults to 5s).
	PollInterval time.Duration

	// CredentialTTL is the minted device credential JWT lifetime (defaults to 365d).
	CredentialTTL time.Duration

	// AccountResolver optionally resolves account ULIDs to slugs (e.g. "acme").
	AccountResolver AccountResolver

	// Logger records structured `auth.auth_device_cred` events with zero secrets.
	Logger *slog.Logger
}

type linkMetadata struct {
	name    string
	kind    string
	version *string
}

// Service implements the business logic for device linking, Ed25519 credential
// minting, tenant-scoped device inventory, revocation, and event publication.
type Service struct {
	devices         ports.DeviceRepo[storedevices.Device]
	links           ports.Repo[storedevices.DeviceLink]
	tx              ports.Tx
	lookup          DeviceLookup
	bus             ports.Bus
	clock           ports.Clock
	signingKey      ed25519.PrivateKey
	signingPub      ed25519.PublicKey
	signingKID      string
	baseURL         string
	linkTTL         time.Duration
	pollInterval    time.Duration
	credentialTTL   time.Duration
	accountResolver AccountResolver
	logger          *slog.Logger

	eventSeq atomic.Int64
}

// NewService constructs a validated device-link and credential Service.
func NewService(cfg ServiceConfig) (*Service, error) {
	if cfg.Devices == nil {
		return nil, fmt.Errorf("%w: devices repository is required", ports.ErrInvalidInput)
	}
	if cfg.Links == nil {
		return nil, fmt.Errorf("%w: device_links repository is required", ports.ErrInvalidInput)
	}

	env := strings.ToLower(strings.TrimSpace(cfg.Env))

	priv := cfg.SigningKey
	if len(priv) == 0 {
		if raw := strings.TrimSpace(cfg.SigningKeyRaw); raw != "" && raw != "__GENERATE_HEX32__" {
			parsed, err := dev.ParseSigningKey(raw)
			if err != nil {
				return nil, fmt.Errorf("devices: parse signing key: %w", err)
			}
			priv = parsed
		} else if env == "local" || env == "test" {
			priv = dev.DefaultLocalSigningKey()
		} else {
			return nil, fmt.Errorf("%w: Ed25519 signing key is required unless Env is explicitly \"local\" or \"test\"", ports.ErrInvalidInput)
		}
	}
	if len(priv) != ed25519.PrivateKeySize {
		return nil, fmt.Errorf("%w: invalid Ed25519 signing key length %d", ports.ErrInvalidInput, len(priv))
	}
	privCopy := append(ed25519.PrivateKey(nil), priv...)
	pub := privCopy.Public().(ed25519.PublicKey)

	clk := cfg.Clock
	if clk == nil {
		clk = ports.RealClock{}
	}
	baseURL := strings.TrimRight(strings.TrimSpace(cfg.BaseURL), "/")
	if baseURL == "" {
		baseURL = DefaultBaseURL
	}
	linkTTL := cfg.LinkTTL
	if linkTTL <= 0 {
		linkTTL = DefaultLinkTTL
	}
	pollInterval := cfg.PollInterval
	if pollInterval <= 0 {
		pollInterval = DefaultPollInterval
	}
	credTTL := cfg.CredentialTTL
	if credTTL <= 0 {
		credTTL = DefaultCredentialTTL
	}
	logger := cfg.Logger
	if logger == nil {
		logger = slog.New(slog.DiscardHandler)
	}

	lookup := cfg.Lookup
	if lookup == nil {
		if dl, ok := cfg.Devices.(DeviceLookup); ok {
			lookup = dl
		}
	}

	return &Service{
		devices:         cfg.Devices,
		links:           cfg.Links,
		tx:              cfg.Tx,
		lookup:          lookup,
		bus:             cfg.Bus,
		clock:           clk,
		signingKey:      privCopy,
		signingPub:      append(ed25519.PublicKey(nil), pub...),
		signingKID:      computeKeyID(pub),
		baseURL:         baseURL,
		linkTTL:         linkTTL,
		pollInterval:    pollInterval,
		credentialTTL:   credTTL,
		accountResolver: cfg.AccountResolver,
		logger:          logger,
	}, nil
}

// SigningPublicKey returns a copy of the Ed25519 public key that verifies
// minted device credential JWTs.
func (s *Service) SigningPublicKey() ed25519.PublicKey {
	if s == nil {
		return nil
	}
	return append(ed25519.PublicKey(nil), s.signingPub...)
}

// Verifier returns a tunnel handshake challenge Verifier backed by the
// service's DeviceLookup and structured logger.
func (s *Service) Verifier() *Verifier {
	if s == nil {
		return NewVerifier(nil, nil)
	}
	return NewVerifier(s.lookup, s.logger)
}

// IsLinkActive reports whether deviceCode currently exists in shared link
// storage and has not yet expired.
func (s *Service) IsLinkActive(ctx context.Context, deviceCode string) bool {
	if s == nil || s.links == nil || strings.TrimSpace(deviceCode) == "" {
		return false
	}
	if ctx == nil {
		ctx = context.Background()
	}
	link, err := s.links.Get(ctx, deviceCode)
	if err != nil {
		return false
	}
	now := s.clock.Now().UTC().Truncate(time.Microsecond)
	return link.ExpiresAt.After(now)
}

// PollProofPayload returns the exact message bytes signed by a device's
// Ed25519 private key when calling pollDeviceLink.
func PollProofPayload(deviceCode string) []byte {
	return []byte(pollProofPrefix + deviceCode)
}

func verifyPollSignature(pub []byte, deviceCode string, sig []byte) bool {
	if len(pub) != ed25519.PublicKeySize || isAllZero(pub) || len(sig) != ed25519.SignatureSize {
		return false
	}
	key := ed25519.PublicKey(pub)
	return ed25519.Verify(key, PollProofPayload(deviceCode), sig) ||
		ed25519.Verify(key, []byte(deviceCode), sig)
}

func normalizeDeviceKind(raw string) string {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "host":
		return storedevices.DeviceKindDesktop
	case "cli":
		return storedevices.DeviceKindCompanion
	default:
		return strings.ToLower(strings.TrimSpace(raw))
	}
}

// SignPollProof signs the canonical pollDeviceLink proof payload for deviceCode
// using priv and returns its standard base64 encoding.
func SignPollProof(priv ed25519.PrivateKey, deviceCode string) (string, error) {
	if len(priv) != ed25519.PrivateKeySize {
		return "", fmt.Errorf("%w: invalid Ed25519 private key length %d", ports.ErrInvalidInput, len(priv))
	}
	if strings.TrimSpace(deviceCode) == "" {
		return "", fmt.Errorf("%w: device_code must not be empty", ports.ErrInvalidInput)
	}
	sig := ed25519.Sign(priv, PollProofPayload(deviceCode))
	return base64.StdEncoding.EncodeToString(sig), nil
}

// ParseEd25519PublicKey decodes a 32-byte Ed25519 public key encoded in
// standard base64, raw standard base64, URL-safe base64, raw URL-safe base64,
// or 64-char hex. All-zero keys are rejected.
func ParseEd25519PublicKey(raw string) (ed25519.PublicKey, error) {
	s := strings.TrimSpace(raw)
	if s == "" {
		return nil, &httpx.FieldError{Field: "/public_key", Message: "public_key is required"}
	}
	if b, ok := decodeKeyBytes(s, ed25519.PublicKeySize); ok {
		if isAllZero(b) {
			return nil, &httpx.FieldError{Field: "/public_key", Message: "public_key must be a valid non-zero 32-byte Ed25519 public key"}
		}
		return ed25519.PublicKey(b), nil
	}
	return nil, &httpx.FieldError{Field: "/public_key", Message: "public_key must decode to a 32-byte Ed25519 public key"}
}

// ParseEd25519Signature decodes a 64-byte Ed25519 signature encoded in base64,
// base64url (padded or raw), or hex.
func ParseEd25519Signature(raw string) ([]byte, bool) {
	s := strings.TrimSpace(raw)
	if s == "" {
		return nil, false
	}
	return decodeKeyBytes(s, ed25519.SignatureSize)
}

func decodeKeyBytes(s string, wantLen int) ([]byte, bool) {
	if len(s) == wantLen*2 {
		if b, err := hex.DecodeString(s); err == nil && len(b) == wantLen {
			return b, true
		}
	}
	encodings := []*base64.Encoding{
		base64.StdEncoding,
		base64.RawStdEncoding,
		base64.URLEncoding,
		base64.RawURLEncoding,
	}
	for _, enc := range encodings {
		if b, err := enc.DecodeString(s); err == nil && len(b) == wantLen {
			return b, true
		}
	}
	return nil, false
}

// NormalizeUserCode canonicalizes user input (trim, uppercase, strip hyphens
// and spaces) into the `XXXX-XXXX` format. Returns ("", false) when the input
// cannot form an 8-character code.
func NormalizeUserCode(raw string) (string, bool) {
	trimmed := strings.ToUpper(strings.TrimSpace(raw))
	if trimmed == "" {
		return "", false
	}
	var b strings.Builder
	b.Grow(userCodeLen)
	for i := 0; i < len(trimmed); i++ {
		ch := trimmed[i]
		if ch == '-' || ch == ' ' || ch == '\t' {
			continue
		}
		if (ch >= 'A' && ch <= 'Z') || (ch >= '0' && ch <= '9') {
			b.WriteByte(ch)
			continue
		}
		return "", false
	}
	clean := b.String()
	if len(clean) != userCodeLen {
		return "", false
	}
	return clean[:4] + "-" + clean[4:], true
}

// StartDeviceLink registers a pending 10-minute device_links row bound to the
// caller's Ed25519 public key and persisted link metadata, returning the
// device_code, user_code, and verification_url.
func (s *Service) StartDeviceLink(ctx context.Context, req gen.StartDeviceLinkJSONRequestBody) (gen.DeviceLinkStartResponse, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	pubRaw, err := extractOptionalStringField(req, "public_key")
	if err != nil {
		return gen.DeviceLinkStartResponse{}, err
	}
	pub, err := ParseEd25519PublicKey(derefString(pubRaw))
	if err != nil {
		return gen.DeviceLinkStartResponse{}, err
	}
	namePtr, kindPtr, versionPtr, err := extractOptionalMetaFields(req)
	if err != nil {
		return gen.DeviceLinkStartResponse{}, err
	}
	meta, err := validateOptionalDeviceMeta(namePtr, kindPtr, versionPtr)
	if err != nil {
		return gen.DeviceLinkStartResponse{}, err
	}

	encodedPub, err := encodeLinkState(pub, linkStateMetadata{
		Name:    meta.name,
		Kind:    meta.kind,
		Version: derefString(meta.version),
	})
	if err != nil {
		return gen.DeviceLinkStartResponse{}, err
	}

	now := s.clock.Now().UTC().Truncate(time.Microsecond)
	expiresAt := now.Add(s.linkTTL)

	var link storedevices.DeviceLink
	var putErr error
	for range 5 {
		deviceCode, genErr := generateDeviceCode()
		if genErr != nil {
			return gen.DeviceLinkStartResponse{}, fmt.Errorf("devices: generate device_code: %w", genErr)
		}
		userCode, genErr := generateUserCode()
		if genErr != nil {
			return gen.DeviceLinkStartResponse{}, fmt.Errorf("devices: generate user_code: %w", genErr)
		}
		link = storedevices.DeviceLink{
			DeviceCode: deviceCode,
			UserCode:   userCode,
			PublicKey:  encodedPub,
			ExpiresAt:  expiresAt,
		}
		putErr = s.links.Put(ctx, link)
		if putErr == nil {
			break
		}
		if !errors.Is(putErr, ports.ErrConflict) {
			return gen.DeviceLinkStartResponse{}, putErr
		}
	}
	if putErr != nil {
		return gen.DeviceLinkStartResponse{}, putErr
	}

	s.logEvent(ctx, "", "link_started")
	return gen.DeviceLinkStartResponse{
		DeviceCode:      link.DeviceCode,
		UserCode:        link.UserCode,
		VerificationUrl: s.verificationURL(link.UserCode),
		ExpiresAt:       link.ExpiresAt,
		ExpiresIn:       int(s.linkTTL / time.Second),
		IntervalSeconds: int(s.pollInterval / time.Second),
	}, nil
}

// ApproveDeviceLink atomically binds a pending, unexpired device_links row
// matching user_code to the authenticated caller's active account and user ID,
// persisting any approver-supplied device metadata into shared link storage.
func (s *Service) ApproveDeviceLink(ctx context.Context, approvedBy string, req gen.DeviceLinkApproveRequest) (gen.DeviceLinkApproveResponse, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	acct, err := ports.RequireAccount(ctx)
	if err != nil {
		return gen.DeviceLinkApproveResponse{}, err
	}
	approvedBy = strings.TrimSpace(approvedBy)
	if approvedBy == "" || len(approvedBy) > 26 {
		return gen.DeviceLinkApproveResponse{}, fmt.Errorf("%w: approving user identifier is invalid", ports.ErrInvalidInput)
	}
	rawCode := strings.TrimSpace(derefString(req.UserCode))
	if rawCode == "" {
		return gen.DeviceLinkApproveResponse{}, &httpx.FieldError{Field: "/user_code", Message: "user_code is required"}
	}
	normalizedCode, ok := NormalizeUserCode(rawCode)
	if !ok {
		return gen.DeviceLinkApproveResponse{}, &httpx.FieldError{Field: "/user_code", Message: "user_code must be an 8-character code formatted XXXX-XXXX"}
	}
	meta, err := validateOptionalDeviceMeta(req.Name, req.Kind, req.Version)
	if err != nil {
		return gen.DeviceLinkApproveResponse{}, err
	}

	now := s.clock.Now().UTC().Truncate(time.Microsecond)
	var link storedevices.DeviceLink
	err = s.inTx(ctx, func(txCtx context.Context) error {
		approved, approveErr := s.approveLink(txCtx, normalizedCode, acct, approvedBy, now)
		if approveErr != nil {
			return approveErr
		}
		if meta.name != "" || meta.kind != "" || meta.version != nil {
			pub, stateMeta, valid := decodeLinkState(approved.PublicKey)
			if !valid {
				return fmt.Errorf("%w: stored link public_key is invalid", ports.ErrInvalidInput)
			}
			if meta.name != "" {
				stateMeta.ApprovedName = meta.name
			}
			if meta.kind != "" {
				stateMeta.ApprovedKind = meta.kind
			}
			if meta.version != nil {
				stateMeta.ApprovedVersion = *meta.version
			}
			encoded, encErr := encodeLinkState(pub, stateMeta)
			if encErr != nil {
				return encErr
			}
			approved.PublicKey = encoded
			if putErr := s.links.Put(txCtx, approved); putErr != nil {
				return putErr
			}
		}
		link = approved
		return nil
	})
	if err != nil {
		switch {
		case errors.Is(err, ErrLinkExpired):
			s.logEvent(ctx, acct, "link_expired")
		case errors.Is(err, ports.ErrNotFound):
			s.logEvent(ctx, acct, "link_not_found")
		case errors.Is(err, ports.ErrConflict):
			s.logEvent(ctx, acct, "link_already_approved")
		}
		return gen.DeviceLinkApproveResponse{}, err
	}

	s.logEvent(ctx, acct, "link_approved")
	return gen.DeviceLinkApproveResponse{
		Status:     gen.DeviceLinkApproveResponseStatusApproved,
		UserCode:   link.UserCode,
		AccountId:  acct,
		ApprovedBy: approvedBy,
		ExpiresAt:  link.ExpiresAt,
	}, nil
}

// PollDeviceLink verifies the caller's Ed25519 signature over the device_code
// and either reports pending status or atomically consumes an approved link,
// persists the new devices record (with pure 32-byte Ed25519 public key and
// shared persisted link metadata), and returns a signed EdDSA device
// credential JWT.
//
// Per docs/spec/AUTH-TENANCY.md §4 and AUTH-DEVICE-CRED AC-2, every failure to
// authenticate the device_code/signature pair (missing, unknown, consumed, or
// wrong key) returns ErrLinkRefused and leaves any pending link untouched.
func (s *Service) PollDeviceLink(ctx context.Context, req gen.PollDeviceLinkJSONRequestBody) (gen.DeviceLinkPollResponse, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	deviceCode := strings.TrimSpace(mapStringField(req, "device_code"))
	rawSig := strings.TrimSpace(mapStringField(req, "signature"))
	if rawSig == "" {
		rawSig = strings.TrimSpace(mapStringField(req, "proof"))
	}
	sig, sigOK := ParseEd25519Signature(rawSig)
	if deviceCode == "" || !sigOK {
		s.logEvent(ctx, "", "link_refused")
		return gen.DeviceLinkPollResponse{}, ErrLinkRefused
	}

	link, err := s.links.Get(ctx, deviceCode)
	if err != nil {
		if errors.Is(err, ports.ErrNotFound) {
			s.logEvent(ctx, "", "link_refused")
			return gen.DeviceLinkPollResponse{}, ErrLinkRefused
		}
		return gen.DeviceLinkPollResponse{}, err
	}

	linkPub, _, keyOK := decodeLinkState(link.PublicKey)
	if !keyOK || !verifyPollSignature(linkPub, deviceCode, sig) {
		// Leave the pending link completely untouched (AC-2) and emit uniform refusal.
		s.logEvent(ctx, "", "link_refused")
		return gen.DeviceLinkPollResponse{}, ErrLinkRefused
	}

	now := s.clock.Now().UTC().Truncate(time.Microsecond)
	if !link.ExpiresAt.After(now) {
		s.logEvent(ctx, "", "link_expired")
		return gen.DeviceLinkPollResponse{}, ErrLinkExpired
	}

	if link.AccountID == nil || strings.TrimSpace(*link.AccountID) == "" {
		interval := int(s.pollInterval / time.Second)
		exp := link.ExpiresAt
		return gen.DeviceLinkPollResponse{
			Status:          gen.DeviceLinkPollResponseStatusPending,
			IntervalSeconds: &interval,
			ExpiresAt:       &exp,
		}, nil
	}

	namePtr, kindPtr, versionPtr, err := extractOptionalMetaFields(req)
	if err != nil {
		return gen.DeviceLinkPollResponse{}, err
	}
	reqMeta, err := validateOptionalDeviceMeta(namePtr, kindPtr, versionPtr)
	if err != nil {
		return gen.DeviceLinkPollResponse{}, err
	}

	var created storedevices.Device
	var acctID string
	err = s.inTx(ctx, func(txCtx context.Context) error {
		cur, getErr := s.links.Get(txCtx, deviceCode)
		if getErr != nil {
			if errors.Is(getErr, ports.ErrNotFound) {
				return ErrLinkRefused
			}
			return getErr
		}
		if !cur.ExpiresAt.After(now) {
			return ErrLinkExpired
		}
		if cur.AccountID == nil || strings.TrimSpace(*cur.AccountID) == "" {
			return ErrLinkRefused
		}
		curPub, stateMeta, curKeyOK := decodeLinkState(cur.PublicKey)
		if !curKeyOK || subtle.ConstantTimeCompare(curPub, linkPub) != 1 {
			return ErrLinkRefused
		}
		if delErr := s.links.Delete(txCtx, deviceCode); delErr != nil {
			if errors.Is(delErr, ports.ErrNotFound) {
				return ErrLinkRefused
			}
			return delErr
		}

		name := firstNonEmpty(stateMeta.ApprovedName, reqMeta.name, stateMeta.Name, DefaultDeviceName)
		kind := firstNonEmpty(stateMeta.ApprovedKind, reqMeta.kind, stateMeta.Kind, storedevices.DeviceKindDesktop)
		var version *string
		if ver := firstNonEmpty(stateMeta.ApprovedVersion, derefString(reqMeta.version), stateMeta.Version); ver != "" {
			v := ver
			version = &v
		}

		acctID = strings.TrimSpace(*cur.AccountID)
		devRecord := storedevices.Device{
			ID:              storedevices.NewULID(now),
			AccountID:       acctID,
			Name:            name,
			Kind:            kind,
			PublicKey:       cloneBytes(curPub),
			Version:         cloneStringPtr(version),
			CreatedByUserID: cloneStringPtr(cur.ApprovedBy),
			RunByUserID:     cloneStringPtr(cur.ApprovedBy),
			CreatedAt:       now,
		}
		if putErr := s.devices.Put(ports.WithAccount(txCtx, acctID), devRecord); putErr != nil {
			return putErr
		}
		created = devRecord
		return nil
	})
	if err != nil {
		if errors.Is(err, ErrLinkRefused) {
			s.logEvent(ctx, "", "link_refused")
		} else if errors.Is(err, ErrLinkExpired) {
			s.logEvent(ctx, "", "link_expired")
		}
		return gen.DeviceLinkPollResponse{}, err
	}

	if memLookup, ok := s.lookup.(*MemoryDeviceLookup); ok {
		memLookup.Put(created)
	}

	var accountSlug string
	if s.accountResolver != nil {
		if slug, found := s.accountResolver.ResolveAccountSlug(ctx, acctID); found {
			accountSlug = slug
		}
	}

	credential, credExpiresAt, err := s.mintDeviceCredential(created, accountSlug, now)
	if err != nil {
		return gen.DeviceLinkPollResponse{}, fmt.Errorf("devices: mint credential: %w", err)
	}

	s.logEvent(ctx, acctID, "link_completed")

	genDev := DeviceToGen(created)
	tokenType := "Bearer"
	resp := gen.DeviceLinkPollResponse{
		Status:     gen.DeviceLinkPollResponseStatusLinked,
		DeviceId:   &created.ID,
		AccountId:  &acctID,
		Credential: &credential,
		TokenType:  &tokenType,
		ExpiresAt:  &credExpiresAt,
		Device:     &genDev,
	}
	if accountSlug != "" {
		slugCopy := accountSlug
		resp.AccountSlug = &slugCopy
	}
	return resp, nil
}

// ListDevices returns one cursor-paginated page of devices in the caller's
// active tenant account.
func (s *Service) ListDevices(ctx context.Context, opts ports.ListOpts) (ports.Page[storedevices.Device], error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if _, err := ports.RequireAccount(ctx); err != nil {
		return ports.Page[storedevices.Device]{}, err
	}
	return s.devices.List(ctx, opts)
}

// GetDevice fetches one device owned by the caller's active tenant account.
// When deviceID belongs to a different account, crossTenant is true and err is
// ports.ErrNotFound so HTTP handlers can emit the canonical cross-tenant 404
// audit refusal without leaking existence.
func (s *Service) GetDevice(ctx context.Context, deviceID string) (dev storedevices.Device, crossTenant bool, err error) {
	if ctx == nil {
		ctx = context.Background()
	}
	acct, err := ports.RequireAccount(ctx)
	if err != nil {
		return storedevices.Device{}, false, err
	}
	if storedevices.IsVirtualCloudDeviceID(deviceID) {
		return storedevices.Device{}, false, ports.ErrNotFound
	}
	dev, err = s.devices.Get(ctx, deviceID)
	if err == nil {
		return dev, false, nil
	}
	if errors.Is(err, ports.ErrNotFound) && s.isOtherTenantDevice(ctx, deviceID, acct) {
		return storedevices.Device{}, true, ports.ErrNotFound
	}
	return storedevices.Device{}, false, err
}

// RevokeDevice idempotently stamps revoked_at on a device owned by the caller's
// active tenant account and publishes a `device.revoked` event on the bus.
func (s *Service) RevokeDevice(ctx context.Context, deviceID, revokedBy, reason string) (dev storedevices.Device, crossTenant bool, err error) {
	if ctx == nil {
		ctx = context.Background()
	}
	acct, err := ports.RequireAccount(ctx)
	if err != nil {
		return storedevices.Device{}, false, err
	}
	reason = strings.TrimSpace(reason)
	if len(reason) > maxReasonLen {
		return storedevices.Device{}, false, &httpx.FieldError{
			Field:   "/reason",
			Message: fmt.Sprintf("reason must not exceed %d characters", maxReasonLen),
		}
	}
	deviceID = strings.TrimSpace(deviceID)
	if deviceID == "" || storedevices.IsVirtualCloudDeviceID(deviceID) {
		return storedevices.Device{}, false, ports.ErrNotFound
	}

	existing, err := s.devices.Get(ctx, deviceID)
	if err != nil {
		if errors.Is(err, ports.ErrNotFound) && s.isOtherTenantDevice(ctx, deviceID, acct) {
			return storedevices.Device{}, true, ports.ErrNotFound
		}
		return storedevices.Device{}, false, err
	}

	now := s.clock.Now().UTC().Truncate(time.Microsecond)
	if revoker, ok := s.devices.(DeviceRevoker); ok {
		if err := revoker.Revoke(ctx, existing.ID, now); err != nil {
			return storedevices.Device{}, false, err
		}
		dev, err = s.devices.Get(ctx, existing.ID)
		if err != nil {
			return storedevices.Device{}, false, err
		}
	} else {
		err = s.inTx(ctx, func(txCtx context.Context) error {
			cur, getErr := s.devices.Get(txCtx, existing.ID)
			if getErr != nil {
				return getErr
			}
			if cur.RevokedAt == nil {
				revokedAt := now
				cur.RevokedAt = &revokedAt
				if putErr := s.devices.Put(txCtx, cur); putErr != nil {
					return putErr
				}
			}
			dev = cur
			return nil
		})
		if err != nil {
			return storedevices.Device{}, false, err
		}
	}

	if memLookup, ok := s.lookup.(*MemoryDeviceLookup); ok {
		memLookup.Put(dev)
	}

	if s.bus != nil {
		if pubErr := s.publishDeviceRevoked(ctx, acct, dev.ID, reason, revokedBy, now); pubErr != nil {
			s.logEvent(ctx, acct, "device_revoked_publish_error")
			return storedevices.Device{}, false, fmt.Errorf("devices: publish device.revoked: %w", pubErr)
		}
	}

	s.logEvent(ctx, acct, "device_revoked")
	return dev, false, nil
}

// VerifyDeviceCredential verifies an EdDSA device credential JWT minted by
// PollDeviceLink against pub at time now.
func VerifyDeviceCredential(pub ed25519.PublicKey, token string, now time.Time) (DeviceCredentialClaims, error) {
	if len(pub) != ed25519.PublicKeySize {
		return DeviceCredentialClaims{}, fmt.Errorf("%w: invalid Ed25519 public key", ports.ErrBadSignature)
	}
	parts := strings.Split(strings.TrimSpace(token), ".")
	if len(parts) != 3 {
		return DeviceCredentialClaims{}, fmt.Errorf("%w: malformed device credential", ports.ErrBadSignature)
	}
	headerBytes, err := base64.RawURLEncoding.DecodeString(parts[0])
	if err != nil {
		return DeviceCredentialClaims{}, fmt.Errorf("%w: invalid credential header", ports.ErrBadSignature)
	}
	var hdr dev.Header
	if err := json.Unmarshal(headerBytes, &hdr); err != nil || hdr.Alg != "EdDSA" {
		return DeviceCredentialClaims{}, fmt.Errorf("%w: unsupported credential alg", ports.ErrBadSignature)
	}
	sigBytes, err := base64.RawURLEncoding.DecodeString(parts[2])
	if err != nil || len(sigBytes) != ed25519.SignatureSize {
		return DeviceCredentialClaims{}, fmt.Errorf("%w: invalid credential signature", ports.ErrBadSignature)
	}
	signingInput := parts[0] + "." + parts[1]
	if !ed25519.Verify(pub, []byte(signingInput), sigBytes) {
		return DeviceCredentialClaims{}, fmt.Errorf("%w: credential signature mismatch", ports.ErrBadSignature)
	}
	payloadBytes, err := base64.RawURLEncoding.DecodeString(parts[1])
	if err != nil {
		return DeviceCredentialClaims{}, fmt.Errorf("%w: invalid credential claims", ports.ErrBadSignature)
	}
	var claims DeviceCredentialClaims
	if err := json.Unmarshal(payloadBytes, &claims); err != nil {
		return DeviceCredentialClaims{}, fmt.Errorf("%w: invalid credential claims json", ports.ErrBadSignature)
	}
	if claims.TokenUse != TokenUseDevice || claims.Audience != DeviceCredentialAudience {
		return DeviceCredentialClaims{}, fmt.Errorf("%w: unexpected token_use or aud", ports.ErrBadSignature)
	}
	if claims.DeviceID == "" || claims.AccountID == "" || claims.Subject != "device:"+claims.DeviceID {
		return DeviceCredentialClaims{}, fmt.Errorf("%w: incomplete device claims", ports.ErrBadSignature)
	}
	if now.IsZero() {
		now = time.Now().UTC()
	}
	if claims.ExpiresAt <= now.UTC().Unix() {
		return DeviceCredentialClaims{}, ErrCredentialExpired
	}
	return claims, nil
}

// DeviceToGen projects a stored Device onto the generated OpenAPI gen.Device
// response schema (omitting internal AccountID and raw PublicKey bytes).
func DeviceToGen(d storedevices.Device) gen.Device {
	id := d.ID
	name := d.Name
	kind := d.Kind
	createdAt := d.CreatedAt.UTC()
	out := gen.Device{
		Id:              &id,
		Name:            &name,
		Kind:            &kind,
		Version:         cloneStringPtr(d.Version),
		CreatedByUserId: cloneStringPtr(d.CreatedByUserID),
		RunByUserId:     cloneStringPtr(d.RunByUserID),
		CreatedAt:       &createdAt,
	}
	if d.LastSeenAt != nil {
		t := d.LastSeenAt.UTC()
		out.LastSeenAt = &t
	}
	if d.RevokedAt != nil {
		t := d.RevokedAt.UTC()
		out.RevokedAt = &t
	}
	return out
}

func (s *Service) approveLink(ctx context.Context, userCode, acct, approvedBy string, now time.Time) (storedevices.DeviceLink, error) {
	if approver, ok := s.links.(DeviceLinkApprover); ok {
		return approver.Approve(ctx, userCode, approvedBy, now)
	}

	var approved storedevices.DeviceLink
	err := s.inTx(ctx, func(txCtx context.Context) error {
		found, findErr := s.findLinkByUserCode(txCtx, userCode)
		if findErr != nil {
			return findErr
		}
		if found.AccountID != nil {
			return ports.ErrConflict
		}
		if !found.ExpiresAt.After(now) {
			return ErrLinkExpired
		}
		acctCopy := acct
		byCopy := approvedBy
		found.AccountID = &acctCopy
		found.ApprovedBy = &byCopy
		if putErr := s.links.Put(txCtx, found); putErr != nil {
			return putErr
		}
		approved = found
		return nil
	})
	if err != nil {
		return storedevices.DeviceLink{}, err
	}
	return approved, nil
}

func (s *Service) findLinkByUserCode(ctx context.Context, userCode string) (storedevices.DeviceLink, error) {
	cursor := ""
	for {
		page, err := s.links.List(ctx, ports.ListOpts{Cursor: cursor, Limit: ports.MaxPageLimit})
		if err != nil {
			return storedevices.DeviceLink{}, err
		}
		for _, item := range page.Items {
			if item.UserCode == userCode {
				return item, nil
			}
		}
		if page.NextCursor == "" {
			break
		}
		cursor = page.NextCursor
	}
	return storedevices.DeviceLink{}, ports.ErrNotFound
}

func (s *Service) isOtherTenantDevice(ctx context.Context, deviceID, callerAcct string) bool {
	if s.lookup == nil || strings.TrimSpace(deviceID) == "" {
		return false
	}
	other, err := s.lookup.GetDeviceByID(ctx, deviceID)
	if err != nil {
		return false
	}
	return other.AccountID != "" && other.AccountID != callerAcct
}

func (s *Service) publishDeviceRevoked(ctx context.Context, accountID, deviceID, reason, revokedBy string, at time.Time) error {
	env := gen.EventEnvelope{
		Type:      string(gen.EventTypeDeviceRevoked),
		AccountID: accountID,
		DeviceID:  deviceID,
		Seq:       s.eventSeq.Add(1),
		At:        at.UTC(),
	}
	evt := gen.DeviceRevokedEvent{
		DeviceID:  deviceID,
		Reason:    reason,
		RevokedBy: revokedBy,
	}
	payload, err := gen.EncodeEventEnvelope(env, evt)
	if err != nil {
		return err
	}
	return s.bus.Publish(ctx, string(gen.EventTypeDeviceRevoked), payload)
}

func (s *Service) mintDeviceCredential(devRec storedevices.Device, accountSlug string, now time.Time) (string, time.Time, error) {
	expiresAt := now.UTC().Add(s.credentialTTL).Truncate(time.Second)
	pkSum := sha256.Sum256(devRec.PublicKey)

	hdr := dev.Header{
		Alg: "EdDSA",
		Typ: "JWT",
		Kid: s.signingKID,
	}
	claims := DeviceCredentialClaims{
		Issuer:      s.baseURL,
		Subject:     "device:" + devRec.ID,
		Audience:    DeviceCredentialAudience,
		AccountID:   devRec.AccountID,
		AccountSlug: accountSlug,
		DeviceID:    devRec.ID,
		PKSHA256:    hex.EncodeToString(pkSum[:]),
		TokenUse:    TokenUseDevice,
		IssuedAt:    now.UTC().Unix(),
		ExpiresAt:   expiresAt.Unix(),
	}

	hdrJSON, err := json.Marshal(hdr)
	if err != nil {
		return "", time.Time{}, err
	}
	claimsJSON, err := json.Marshal(claims)
	if err != nil {
		return "", time.Time{}, err
	}
	signingInput := base64.RawURLEncoding.EncodeToString(hdrJSON) + "." + base64.RawURLEncoding.EncodeToString(claimsJSON)
	sig := ed25519.Sign(s.signingKey, []byte(signingInput))
	token := signingInput + "." + base64.RawURLEncoding.EncodeToString(sig)
	return token, expiresAt, nil
}

func (s *Service) inTx(ctx context.Context, fn func(context.Context) error) error {
	if s.tx != nil {
		return s.tx.InTx(ctx, fn)
	}
	return fn(ctx)
}

func (s *Service) verificationURL(userCode string) string {
	return s.baseURL + "/link?code=" + url.QueryEscape(userCode)
}

func (s *Service) logEvent(ctx context.Context, accountID, outcome string) {
	if s == nil || s.logger == nil {
		return
	}
	s.logger.InfoContext(ctx, "auth.auth_device_cred",
		slog.String("account_id", accountID),
		slog.String("bot_id", ""),
		slog.String("run_id", ""),
		slog.String("outcome", outcome),
	)
}

func validateOptionalDeviceMeta(namePtr, kindPtr, versionPtr *string) (linkMetadata, error) {
	var out linkMetadata
	if namePtr != nil {
		name := strings.TrimSpace(*namePtr)
		if len(name) > maxNameLen {
			return linkMetadata{}, &httpx.FieldError{
				Field:   "/name",
				Message: fmt.Sprintf("name must not exceed %d characters", maxNameLen),
			}
		}
		out.name = name
	}
	if kindPtr != nil {
		kind := normalizeDeviceKind(*kindPtr)
		if kind != "" && !storedevices.IsValidDeviceKind(kind) {
			return linkMetadata{}, &httpx.FieldError{
				Field:   "/kind",
				Message: "kind must be one of desktop, server, companion",
			}
		}
		out.kind = kind
	}
	if versionPtr != nil {
		ver := strings.TrimSpace(*versionPtr)
		if len(ver) > maxVersionLen {
			return linkMetadata{}, &httpx.FieldError{
				Field:   "/version",
				Message: fmt.Sprintf("version must not exceed %d characters", maxVersionLen),
			}
		}
		if ver != "" {
			v := ver
			out.version = &v
		}
	}
	return out, nil
}

func generateDeviceCode() (string, error) {
	var raw [32]byte
	if _, err := rand.Read(raw[:]); err != nil {
		return "", err
	}
	return deviceCodePref + base64.RawURLEncoding.EncodeToString(raw[:]), nil
}

func generateUserCode() (string, error) {
	var raw [userCodeLen]byte
	if _, err := rand.Read(raw[:]); err != nil {
		return "", err
	}
	var b strings.Builder
	b.Grow(userCodeLen + 1)
	for i := 0; i < userCodeLen; i++ {
		if i == 4 {
			b.WriteByte('-')
		}
		b.WriteByte(userCodeChars[raw[i]&31])
	}
	return b.String(), nil
}

func computeKeyID(pub ed25519.PublicKey) string {
	sum := sha256.Sum256(pub)
	return hex.EncodeToString(sum[:8])
}

func derefString(p *string) string {
	if p == nil {
		return ""
	}
	return *p
}

func mapStringField(m map[string]any, key string) string {
	if m == nil {
		return ""
	}
	v, ok := m[key]
	if !ok || v == nil {
		return ""
	}
	s, _ := v.(string)
	return s
}

func extractOptionalStringField(m map[string]any, key string) (*string, error) {
	if m == nil {
		return nil, nil
	}
	v, exists := m[key]
	if !exists || v == nil {
		return nil, nil
	}
	s, ok := v.(string)
	if !ok {
		return nil, &httpx.FieldError{Field: "/" + key, Message: key + " must be a string"}
	}
	return &s, nil
}

func extractOptionalMetaFields(m map[string]any) (name, kind, version *string, err error) {
	if name, err = extractOptionalStringField(m, "name"); err != nil {
		return nil, nil, nil, err
	}
	if kind, err = extractOptionalStringField(m, "kind"); err != nil {
		return nil, nil, nil, err
	}
	if version, err = extractOptionalStringField(m, "version"); err != nil {
		return nil, nil, nil, err
	}
	return name, kind, version, nil
}

func firstNonEmpty(vals ...string) string {
	for _, v := range vals {
		if strings.TrimSpace(v) != "" {
			return v
		}
	}
	return ""
}

func isAllZero(b []byte) bool {
	var acc byte
	for _, v := range b {
		acc |= v
	}
	return acc == 0
}

func cloneBytes(src []byte) []byte {
	if src == nil {
		return nil
	}
	cp := make([]byte, len(src))
	copy(cp, src)
	return cp
}

func cloneStringPtr(src *string) *string {
	if src == nil {
		return nil
	}
	v := *src
	return &v
}

func cloneDevice(d storedevices.Device) storedevices.Device {
	out := d
	out.PublicKey = cloneBytes(d.PublicKey)
	out.Version = cloneStringPtr(d.Version)
	out.CreatedByUserID = cloneStringPtr(d.CreatedByUserID)
	out.RunByUserID = cloneStringPtr(d.RunByUserID)
	if d.LastSeenAt != nil {
		t := *d.LastSeenAt
		out.LastSeenAt = &t
	}
	if d.RevokedAt != nil {
		t := *d.RevokedAt
		out.RevokedAt = &t
	}
	return out
}
