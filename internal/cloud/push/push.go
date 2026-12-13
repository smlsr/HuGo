// Package push implements MOB-PUSH: concrete APNs, FCM, Web Push, and recording
// sink transports for ports.Push, plus tenant-scoped event fan-out for
// approvals, questions, finished runs, secret-free MFA quick-entry prompts, and
// mandatory force-update alerts with CR-017 rich notification metadata and
// human-attended endpoint filtering.
package push

import (
	"bytes"
	"context"
	"crypto"
	"crypto/ecdh"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha1"
	"crypto/sha256"
	"crypto/x509"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"math/big"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"

	authzenforcer "github.com/hugo-ai/hugo/internal/authz/enforcer"
	corestore "github.com/hugo-ai/hugo/internal/store/core"
	"github.com/hugo-ai/hugo/pkg/ports"
)

const (
	// LogEvent is the canonical structured telemetry log event for MOB-PUSH.
	LogEvent = "pkg.mob_push"

	// RepoKeyProvider is the app.App.Repos registration key consumed by
	// CAP-NOTIFY-UNIVERSAL and other cloud notification senders.
	RepoKeyProvider = "push.provider"

	// RepoKeyService is the app.App.Repos registration key for the MOB-PUSH
	// fan-out worker service.
	RepoKeyService = "push.service"

	// ActionAllowOnce is the actionable push response identifier for one-time approval.
	ActionAllowOnce = "allow_once"
	// ActionDeny is the actionable push response identifier for denying an approval.
	ActionDeny = "deny"

	// Push notification categories shared across APNs, FCM, Web Push, and Flutter.
	CategoryApprovalRequested = "approval.requested"
	CategoryApprovalAnswered  = "approval.answered"
	CategoryQuestionAsked     = "question.asked"
	CategoryRunFinished       = "run.finished"
	CategoryMFAQuickEntry     = "mfa.quick_entry"
	CategoryForceUpdate       = "force_update"

	// Bus topics subscribed by Service.Start.
	TopicApprovalRequested    = "approval.requested"
	TopicApprovalAnswered     = "approval.answered"
	TopicQuestionAsked        = "question.asked"
	TopicRunFinished          = "run.finished"
	TopicSignInRequested      = "signin.requested"
	TopicSigninMFARequested   = "signin.mfa.requested"
	TopicMFAHITLRequested     = "mfa.hitl.requested"
	TopicClientUpdateRequired = "client.update.required"

	maxTitleLen       = 160
	maxBodyLen        = 1000
	maxMetadataKeys   = 24
	maxMetadataValLen = 512
)

// ErrCompanionTargetUnsupported is returned when a direct push targets a
// non-human-attended companion endpoint (CR-017, F33).
var ErrCompanionTargetUnsupported = errors.New("push: companion endpoints do not receive human notifications")

// ErrUnsupportedPlatform is returned when PushMessage.Platform is unknown.
var ErrUnsupportedPlatform = errors.New("push: unsupported push platform")

// ErrForbidden is returned when a direct push targets a user lacking the
// required Casbin entitlement for the notification payload.
var ErrForbidden = errors.New("push: target user is not entitled to receive notification")

// EndpointKind classifies the target device endpoint per CR-017 / F33.
type EndpointKind string

const (
	EndpointKindIOS       EndpointKind = "ios"
	EndpointKindMacOS     EndpointKind = "macos"
	EndpointKindWindows   EndpointKind = "windows"
	EndpointKindAndroid   EndpointKind = "android"
	EndpointKindWeb       EndpointKind = "web"
	EndpointKindCompanion EndpointKind = "companion"
)

// IsHumanAttended reports whether k is an eligible human-attended endpoint.
// Companion runtimes are strictly excluded.
func (k EndpointKind) IsHumanAttended() bool {
	switch EndpointKind(strings.ToLower(strings.TrimSpace(string(k)))) {
	case EndpointKindIOS, EndpointKindMacOS, EndpointKindWindows, EndpointKindAndroid, EndpointKindWeb:
		return true
	default:
		return false
	}
}

// ParseEndpointKind normalizes a raw endpoint kind string.
func ParseEndpointKind(raw string) (EndpointKind, bool) {
	k := EndpointKind(strings.ToLower(strings.TrimSpace(raw)))
	switch k {
	case EndpointKindIOS, EndpointKindMacOS, EndpointKindWindows, EndpointKindAndroid, EndpointKindWeb, EndpointKindCompanion:
		return k, true
	default:
		return "", false
	}
}

// DefaultEndpointKindForPlatform infers a human-attended endpoint kind from a
// push transport platform when explicit device metadata is absent.
func DefaultEndpointKindForPlatform(platform ports.PushPlatform) EndpointKind {
	switch platform {
	case ports.PushPlatformAPNs:
		return EndpointKindIOS
	case ports.PushPlatformFCM:
		return EndpointKindAndroid
	case ports.PushPlatformWeb:
		return EndpointKindWeb
	default:
		return ""
	}
}

// DeviceMeta describes optional device-level attributes associated with a push
// token so fan-out can enforce human-attended filtering, device exclusion, and
// user notification opt-out.
type DeviceMeta struct {
	DeviceID             string
	EndpointKind         EndpointKind
	NotificationsEnabled bool
	Platform             ports.PushPlatform
	AppVersion           string
}

// DeviceMetaLookup resolves optional device metadata for a stored push token.
// Returning (DeviceMeta{}, false, nil) falls back to the token's platform.
type DeviceMetaLookup interface {
	LookupTokenDevice(ctx context.Context, token corestore.PushToken) (DeviceMeta, bool, error)
}

// EntitlementChecker verifies Casbin domain permissions for a subject without
// role checks. Satisfied by *enforcer.Enforcer.
type EntitlementChecker interface {
	EnforceDomain(ctx context.Context, sub, accountID, obj, act string) (bool, error)
}

// RichContent carries CR-017 rich notification fields propagated into APNs,
// FCM, Web Push, and recording sink payloads.
type RichContent struct {
	NotificationID string
	IconURL        string
	ImageURL       string
	ActionURL      string
	Priority       string
	BadgeCount     int
	Metadata       map[string]string
}

// DeliverySummary reports the outcome of one push fan-out invocation.
type DeliverySummary struct {
	Attempted        int
	Delivered        int
	PrunedTokens     int
	SkippedUnentitle int
	SkippedDevice    int
	SkippedCompanion int
	Failed           int
}

// -----------------------------------------------------------------------------
// URL, metadata, and sensitive-value sanitization (CR-017 + CR-009 D-056)
// -----------------------------------------------------------------------------

var (
	// Matches 4-to-10-digit OTP sequences including space- or hyphen-grouped
	// verification codes (e.g. "123456", "123 456", "123-456", "1234-5678").
	otpDigitRunRe    = regexp.MustCompile(`\b\d(?:[\s-]?\d){3,9}\b`)
	bearerSecretRe   = regexp.MustCompile(`(?i)\bbearer\s+[A-Za-z0-9._~+/=-]{8,}\b`)
	sensitiveKeyPart = []string{"token", "secret", "password", "passwd", "otp", "totp", "code", "authorization", "cookie", "key", "jwt", "credential"}
)

// isStructuredMetadataKey returns true for keys that legitimately hold dates,
// timestamps, ULIDs/IDs, URLs, or 5-part versions so OTP digit scrubbing does
// not mangle structured fields while still redacting free-text values.
func isStructuredMetadataKey(k string) bool {
	low := strings.ToLower(strings.TrimSpace(k))
	if low == "date" || low == "timestamp" || low == "version" || low == "deep_link" || low == "link" {
		return true
	}
	return strings.HasSuffix(low, "_id") ||
		strings.HasSuffix(low, "_url") ||
		strings.HasSuffix(low, "_at") ||
		strings.Contains(low, "version")
}

// SanitizeMediaURL allows only https:// URLs without control characters or
// userinfo for rich notification icons and images.
func SanitizeMediaURL(raw string) string {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" || hasControlChars(trimmed) {
		return ""
	}
	u, err := url.Parse(trimmed)
	if err != nil || !strings.EqualFold(u.Scheme, "https") || u.Host == "" || u.User != nil {
		return ""
	}
	return u.String()
}

// SanitizeActionURL allows https:// URLs, hugo:// deep links, or clean
// app-relative paths (/...) without control characters or traversal.
func SanitizeActionURL(raw string) string {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" || hasControlChars(trimmed) {
		return ""
	}
	if strings.HasPrefix(trimmed, "/") && !strings.HasPrefix(trimmed, "//") {
		if strings.Contains(trimmed, "..") {
			return ""
		}
		return trimmed
	}
	u, err := url.Parse(trimmed)
	if err != nil {
		return ""
	}
	switch strings.ToLower(u.Scheme) {
	case "https":
		if u.Host == "" || u.User != nil {
			return ""
		}
		return u.String()
	case "hugo":
		if u.Host == "" && u.Path == "" {
			return ""
		}
		if strings.Contains(u.Path, "..") {
			return ""
		}
		return u.String()
	default:
		return ""
	}
}

// ScrubMetadata strips sensitive keys (tokens, secrets, OTPs, passwords) and
// truncates values so rich notification metadata never leaks credentials.
func ScrubMetadata(in map[string]string) map[string]string {
	if len(in) == 0 {
		return nil
	}
	out := make(map[string]string, min(len(in), maxMetadataKeys))
	for k, v := range in {
		if len(out) >= maxMetadataKeys {
			break
		}
		cleanKey := strings.TrimSpace(k)
		if cleanKey == "" || hasControlChars(cleanKey) || isSensitiveKey(cleanKey) {
			continue
		}
		cleanVal := strings.TrimSpace(v)
		if hasControlChars(cleanVal) {
			cleanVal = stripControlChars(cleanVal)
		}
		cleanVal = bearerSecretRe.ReplaceAllString(cleanVal, "[REDACTED]")
		if !isStructuredMetadataKey(cleanKey) {
			cleanVal = otpDigitRunRe.ReplaceAllString(cleanVal, "[REDACTED]")
		}
		if len(cleanVal) > maxMetadataValLen {
			cleanVal = cleanVal[:maxMetadataValLen]
		}
		out[cleanKey] = cleanVal
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

// ScrubMFAText ensures MFA quick-entry push titles/bodies NEVER carry 4-8 digit
// OTP codes or bearer/token secrets (CR-009 D-056).
func ScrubMFAText(s string) string {
	cleaned := stripControlChars(strings.TrimSpace(s))
	cleaned = bearerSecretRe.ReplaceAllString(cleaned, "[REDACTED]")
	cleaned = otpDigitRunRe.ReplaceAllString(cleaned, "[REDACTED]")
	if len(cleaned) > maxBodyLen {
		cleaned = cleaned[:maxBodyLen]
	}
	return cleaned
}

func isSensitiveKey(k string) bool {
	low := strings.ToLower(k)
	for _, part := range sensitiveKeyPart {
		if strings.Contains(low, part) {
			return true
		}
	}
	return false
}

func hasControlChars(s string) bool {
	for _, r := range s {
		if r < 0x20 || r == 0x7f {
			return true
		}
	}
	return false
}

func stripControlChars(s string) string {
	return strings.Map(func(r rune) rune {
		if r < 0x20 || r == 0x7f {
			return -1
		}
		return r
	}, s)
}

func clampText(s string, maxLen int) string {
	cleaned := stripControlChars(strings.TrimSpace(s))
	if len(cleaned) > maxLen {
		return cleaned[:maxLen]
	}
	return cleaned
}

func normalizePriority(raw, fallback string) string {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "low", "normal", "high", "urgent":
		return strings.ToLower(strings.TrimSpace(raw))
	default:
		return fallback
	}
}

func buildPushData(base map[string]string, rich RichContent, deepLink string) map[string]string {
	out := make(map[string]string, len(base)+8)
	for k, v := range ScrubMetadata(rich.Metadata) {
		out["meta."+k] = v
	}
	for k, v := range base {
		if strings.TrimSpace(k) != "" && strings.TrimSpace(v) != "" {
			out[k] = clampText(v, maxMetadataValLen)
		}
	}
	if rich.NotificationID != "" {
		out["notification_id"] = clampText(rich.NotificationID, 128)
	}
	if u := SanitizeMediaURL(rich.IconURL); u != "" {
		out["icon_url"] = u
	}
	if u := SanitizeMediaURL(rich.ImageURL); u != "" {
		out["image_url"] = u
	}
	if u := SanitizeActionURL(rich.ActionURL); u != "" {
		out["action_url"] = u
	} else if dl := SanitizeActionURL(deepLink); dl != "" {
		out["action_url"] = dl
	}
	if dl := SanitizeActionURL(deepLink); dl != "" {
		out["deep_link"] = dl
	}
	if p := normalizePriority(rich.Priority, ""); p != "" {
		out["priority"] = p
	}
	if rich.BadgeCount >= 0 {
		out["badge_count"] = strconv.Itoa(rich.BadgeCount)
	}
	return out
}

// -----------------------------------------------------------------------------
// Concrete ports.Push transports: APNs, FCM, Web Push, Recording Sink, Router
// -----------------------------------------------------------------------------

// HTTPDoer matches *http.Client for testable transport injection.
type HTTPDoer interface {
	Do(req *http.Request) (*http.Response, error)
}

func defaultHTTPClient() *http.Client {
	return &http.Client{Timeout: 10 * time.Second}
}

// DefaultAPNsTopic matches the iOS Runner PRODUCT_BUNDLE_IDENTIFIER
// (`apps/hugo_app/ios/Runner.xcodeproj/project.pbxproj` and Fastlane Appfile).
const DefaultAPNsTopic = "ai.hugo.hugoApp"

// RFC 4122 DNS-derived namespace UUID for deterministic APNs UUIDv5 apns-id values.
var apnsIDNamespace = [16]byte{
	0x6b, 0xa7, 0xb8, 0x10, 0x9d, 0xad, 0x11, 0xd1,
	0x80, 0xb4, 0x00, 0xc0, 0x4f, 0xd4, 0x30, 0xc8,
}

func deterministicUUIDv5(ns [16]byte, name string) string {
	h := sha1.New()
	_, _ = h.Write(ns[:])
	_, _ = h.Write([]byte(name))
	var sum [20]byte
	h.Sum(sum[:0])
	var u [16]byte
	copy(u[:], sum[:16])
	u[6] = (u[6] & 0x0f) | 0x50 // version 5
	u[8] = (u[8] & 0x3f) | 0x80 // RFC 4122 variant
	return fmt.Sprintf("%08x-%04x-%04x-%04x-%012x",
		u[0:4], u[4:6], u[6:8], u[8:10], u[10:16])
}

func isValidCompactJWT(tok string) bool {
	if tok == "" || strings.ContainsAny(tok, " \t\r\n{}") || strings.Contains(tok, "-----BEGIN") {
		return false
	}
	parts := strings.Split(tok, ".")
	if len(parts) != 3 {
		return false
	}
	for _, p := range parts {
		if len(p) == 0 {
			return false
		}
	}
	return true
}

func parseP256PrivateKey(raw string) (*ecdsa.PrivateKey, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return nil, errors.New("empty private key")
	}
	if strings.Contains(trimmed, "-----BEGIN") {
		block, _ := pem.Decode([]byte(trimmed))
		if block == nil {
			return nil, errors.New("invalid PEM block")
		}
		if key, err := x509.ParsePKCS8PrivateKey(block.Bytes); err == nil {
			ec, ok := key.(*ecdsa.PrivateKey)
			if !ok || ec.Curve != elliptic.P256() {
				return nil, errors.New("PKCS8 key is not P-256 ECDSA")
			}
			return ec, nil
		}
		if ec, err := x509.ParseECPrivateKey(block.Bytes); err == nil {
			if ec.Curve != elliptic.P256() {
				return nil, errors.New("SEC1 key is not P-256 ECDSA")
			}
			return ec, nil
		}
		return nil, errors.New("unsupported EC private key format")
	}
	// Accept base64url (unpadded or padded) or standard base64 32-byte raw P-256 scalar.
	var rawBytes []byte
	var err error
	for _, enc := range []*base64.Encoding{
		base64.RawURLEncoding,
		base64.URLEncoding,
		base64.RawStdEncoding,
		base64.StdEncoding,
	} {
		if b, decErr := enc.DecodeString(trimmed); decErr == nil && len(b) == 32 {
			rawBytes = b
			err = nil
			break
		} else {
			err = decErr
		}
	}
	if len(rawBytes) != 32 {
		if err == nil {
			err = errors.New("expected 32-byte P-256 scalar")
		}
		return nil, err
	}
	ecdhPriv, err := ecdh.P256().NewPrivateKey(rawBytes)
	if err != nil {
		return nil, err
	}
	pubBytes := ecdhPriv.PublicKey().Bytes()
	if len(pubBytes) != 65 || pubBytes[0] != 0x04 {
		return nil, errors.New("invalid derived P-256 public key")
	}
	return &ecdsa.PrivateKey{
		PublicKey: ecdsa.PublicKey{
			Curve: elliptic.P256(),
			X:     new(big.Int).SetBytes(pubBytes[1:33]),
			Y:     new(big.Int).SetBytes(pubBytes[33:65]),
		},
		D: new(big.Int).SetBytes(rawBytes),
	}, nil
}

func uncompressedP256PublicKeyB64(priv *ecdsa.PrivateKey) (string, error) {
	ecdhPriv, err := priv.ECDH()
	if err != nil {
		return "", err
	}
	return base64.RawURLEncoding.EncodeToString(ecdhPriv.PublicKey().Bytes()), nil
}

func signES256JWT(priv *ecdsa.PrivateKey, header, claims map[string]any) (string, error) {
	hBytes, err := json.Marshal(header)
	if err != nil {
		return "", err
	}
	cBytes, err := json.Marshal(claims)
	if err != nil {
		return "", err
	}
	signingInput := base64.RawURLEncoding.EncodeToString(hBytes) + "." +
		base64.RawURLEncoding.EncodeToString(cBytes)
	sum := sha256.Sum256([]byte(signingInput))
	r, s, err := ecdsa.Sign(rand.Reader, priv, sum[:])
	if err != nil {
		return "", err
	}
	var sig [64]byte
	r.FillBytes(sig[:32])
	s.FillBytes(sig[32:])
	return signingInput + "." + base64.RawURLEncoding.EncodeToString(sig[:]), nil
}

// APNsConfig configures APNs HTTP/2 push delivery.
type APNsConfig struct {
	Endpoint      string // e.g. https://api.push.apple.com or https://api.sandbox.push.apple.com
	Topic         string // bundle identifier; defaults to ai.hugo.hugoApp
	PrivateKeyPEM string // P-256 .p8 private key PEM used to mint ES256 provider JWTs (never sent raw)
	KeyID         string // 10-character Apple Key ID for ES256 JWT kid header
	TeamID        string // 10-character Apple Team ID for ES256 JWT iss claim
	AuthToken     string // optional pre-minted compact JWT (raw PEM is rejected)
	Client        HTTPDoer
	Clock         ports.Clock
}

// APNsTransport implements ports.Push for Apple Push Notification service.
type APNsTransport struct {
	endpoint    string
	topic       string
	authToken   string
	privKey     *ecdsa.PrivateKey
	keyID       string
	teamID      string
	configErr   error
	client      HTTPDoer
	clock       ports.Clock
	jwtMu       sync.Mutex
	cachedJWT   string
	cachedJWTAt time.Time
}

// NewAPNsTransport creates an APNsTransport.
func NewAPNsTransport(cfg APNsConfig) *APNsTransport {
	ep := strings.TrimRight(strings.TrimSpace(cfg.Endpoint), "/")
	if ep == "" {
		ep = "https://api.push.apple.com"
	}
	topic := strings.TrimSpace(cfg.Topic)
	if topic == "" {
		topic = DefaultAPNsTopic
	}
	client := cfg.Client
	if client == nil {
		client = defaultHTTPClient()
	}

	t := &APNsTransport{
		endpoint: ep,
		topic:    topic,
		keyID:    strings.TrimSpace(cfg.KeyID),
		teamID:   strings.TrimSpace(cfg.TeamID),
		client:   client,
		clock:    cfg.Clock,
	}

	pemStr := strings.TrimSpace(cfg.PrivateKeyPEM)
	tokStr := strings.TrimSpace(cfg.AuthToken)
	// Never allow raw PEM key material passed via AuthToken to leak in Authorization header.
	if pemStr == "" && strings.Contains(tokStr, "-----BEGIN") {
		pemStr = tokStr
		tokStr = ""
	}
	if pemStr != "" {
		priv, err := parseP256PrivateKey(pemStr)
		if err != nil {
			t.configErr = fmt.Errorf("apns: invalid private key: %w", err)
		} else if t.keyID == "" || t.teamID == "" {
			t.configErr = errors.New("apns: APNS_KEY_ID and APNS_TEAM_ID are required when signing with a PEM key")
		} else {
			t.privKey = priv
		}
	} else if tokStr != "" {
		if !isValidCompactJWT(tokStr) {
			t.configErr = errors.New("apns: AuthToken must be a valid compact JWT, never raw key material")
		} else {
			t.authToken = tokStr
		}
	}

	return t
}

func (t *APNsTransport) bearerToken() (string, error) {
	if t.configErr != nil {
		return "", t.configErr
	}
	if t.privKey != nil {
		now := nowUTC(t.clock)
		t.jwtMu.Lock()
		defer t.jwtMu.Unlock()
		if t.cachedJWT != "" && now.Sub(t.cachedJWTAt) < 45*time.Minute {
			return t.cachedJWT, nil
		}
		tok, err := signES256JWT(
			t.privKey,
			map[string]any{"alg": "ES256", "kid": t.keyID},
			map[string]any{"iss": t.teamID, "iat": now.Unix()},
		)
		if err != nil {
			return "", fmt.Errorf("apns: sign provider JWT: %w", err)
		}
		t.cachedJWT = tok
		t.cachedJWTAt = now
		return tok, nil
	}
	return t.authToken, nil
}

// Send dispatches an APNs push payload with mutable-content support for rich
// icons/images, badge count, category, and priority mapping.
func (t *APNsTransport) Send(ctx context.Context, msg ports.PushMessage) (ports.PushReceipt, error) {
	if strings.TrimSpace(msg.Token) == "" {
		return ports.PushReceipt{}, ports.ErrInvalidInput
	}
	aps := map[string]any{
		"alert": map[string]any{
			"title": msg.Title,
			"body":  msg.Body,
		},
		"sound":           "default",
		"mutable-content": 1,
	}
	if msg.Category != "" {
		aps["category"] = msg.Category
	}
	if rawBadge, ok := msg.Data["badge_count"]; ok {
		if n, err := strconv.Atoi(rawBadge); err == nil && n >= 0 {
			aps["badge"] = n
		}
	}
	payload := map[string]any{
		"aps":  aps,
		"data": cloneStringMap(msg.Data),
	}
	if len(msg.Actions) > 0 {
		payload["actions"] = encodeActions(msg.Actions)
	}
	body, err := json.Marshal(payload)
	if err != nil {
		return ports.PushReceipt{}, fmt.Errorf("apns: encode payload: %w", err)
	}

	reqURL := fmt.Sprintf("%s/3/device/%s", t.endpoint, url.PathEscape(msg.Token))
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, reqURL, bytes.NewReader(body))
	if err != nil {
		return ports.PushReceipt{}, fmt.Errorf("apns: build request: %w", err)
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("apns-topic", t.topic)
	req.Header.Set("apns-push-type", "alert")
	if isHighPriority(msg) {
		req.Header.Set("apns-priority", "10")
	} else {
		req.Header.Set("apns-priority", "5")
	}
	if msg.CollapseKey != "" {
		req.Header.Set("apns-collapse-id", clampText(msg.CollapseKey, 64))
	}
	if msg.IdempotencyKey != "" {
		req.Header.Set("apns-id", deterministicUUIDv5(apnsIDNamespace, msg.IdempotencyKey))
	}
	bearer, err := t.bearerToken()
	if err != nil {
		return ports.PushReceipt{}, err
	}
	if bearer != "" {
		req.Header.Set("Authorization", "bearer "+bearer)
	}

	resp, err := t.client.Do(req)
	if err != nil {
		return ports.PushReceipt{}, fmt.Errorf("apns: transport error: %w", err)
	}
	defer func() { _ = resp.Body.Close() }()
	respBody, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))

	if resp.StatusCode == http.StatusGone || isAPNsUnregistered(resp.StatusCode, respBody) {
		return ports.PushReceipt{}, ports.ErrPushTokenUnregistered
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return ports.PushReceipt{}, fmt.Errorf("apns: provider rejected request with HTTP %d", resp.StatusCode)
	}

	providerID := strings.TrimSpace(resp.Header.Get("apns-id"))
	if providerID == "" {
		providerID = deterministicReceiptID("apns", msg)
	}
	return ports.PushReceipt{
		ProviderMessageID: providerID,
		Platform:          ports.PushPlatformAPNs,
		AcceptedAt:        nowUTC(t.clock),
	}, nil
}

func isAPNsUnregistered(status int, body []byte) bool {
	if status != http.StatusBadRequest {
		return false
	}
	var parsed struct {
		Reason string `json:"reason"`
	}
	if err := json.Unmarshal(body, &parsed); err != nil {
		return false
	}
	switch parsed.Reason {
	case "BadDeviceToken", "Unregistered":
		return true
	default:
		// Never prune valid tokens on DeviceTokenNotForTopic (topic mismatch is server config).
		return false
	}
}

type fcmServiceAccount struct {
	ClientEmail string `json:"client_email"`
	PrivateKey  string `json:"private_key"`
	TokenURI    string `json:"token_uri"`
	ProjectID   string `json:"project_id"`
}

func parseRSAPrivateKey(pemStr string) (*rsa.PrivateKey, error) {
	block, _ := pem.Decode([]byte(strings.TrimSpace(pemStr)))
	if block == nil {
		return nil, errors.New("invalid RSA PEM block")
	}
	if key, err := x509.ParsePKCS8PrivateKey(block.Bytes); err == nil {
		rsaKey, ok := key.(*rsa.PrivateKey)
		if !ok {
			return nil, errors.New("PKCS8 key is not RSA")
		}
		return rsaKey, nil
	}
	return x509.ParsePKCS1PrivateKey(block.Bytes)
}

func signRS256JWT(priv *rsa.PrivateKey, header, claims map[string]any) (string, error) {
	hBytes, err := json.Marshal(header)
	if err != nil {
		return "", err
	}
	cBytes, err := json.Marshal(claims)
	if err != nil {
		return "", err
	}
	signingInput := base64.RawURLEncoding.EncodeToString(hBytes) + "." +
		base64.RawURLEncoding.EncodeToString(cBytes)
	sum := sha256.Sum256([]byte(signingInput))
	sig, err := rsa.SignPKCS1v15(rand.Reader, priv, crypto.SHA256, sum[:])
	if err != nil {
		return "", err
	}
	return signingInput + "." + base64.RawURLEncoding.EncodeToString(sig), nil
}

// FCMConfig configures FCM HTTP v1 push delivery.
type FCMConfig struct {
	Endpoint           string                                // e.g. https://fcm.googleapis.com/v1/projects/<project>/messages:send
	ServiceAccountJSON string                                // GCP service account JSON exchanged for an OAuth2 access token (never sent raw)
	TokenEndpoint      string                                // optional OAuth2 token URL override (defaults to SA token_uri or https://oauth2.googleapis.com/token)
	TokenSource        func(context.Context) (string, error) // optional custom OAuth2 token provider
	AccessToken        string                                // optional pre-minted OAuth2 bearer token (raw JSON/PEM rejected)
	Client             HTTPDoer
	Clock              ports.Clock
}

// FCMTransport implements ports.Push for Firebase Cloud Messaging HTTP v1.
type FCMTransport struct {
	endpoint      string
	accessToken   string
	tokenSource   func(context.Context) (string, error)
	saEmail       string
	saKey         *rsa.PrivateKey
	saTokenURI    string
	configErr     error
	client        HTTPDoer
	clock         ports.Clock
	tokMu         sync.Mutex
	cachedToken   string
	cachedExpires time.Time
}

// NewFCMTransport creates an FCMTransport.
func NewFCMTransport(cfg FCMConfig) *FCMTransport {
	client := cfg.Client
	if client == nil {
		client = defaultHTTPClient()
	}
	t := &FCMTransport{
		endpoint:    strings.TrimSpace(cfg.Endpoint),
		tokenSource: cfg.TokenSource,
		client:      client,
		clock:       cfg.Clock,
	}

	saJSON := strings.TrimSpace(cfg.ServiceAccountJSON)
	rawTok := strings.TrimSpace(cfg.AccessToken)
	// Never transmit raw service-account JSON as a Bearer token.
	if saJSON == "" && strings.HasPrefix(rawTok, "{") {
		saJSON = rawTok
		rawTok = ""
	}
	if saJSON != "" {
		var sa fcmServiceAccount
		if err := json.Unmarshal([]byte(saJSON), &sa); err != nil {
			t.configErr = fmt.Errorf("fcm: invalid service account JSON: %w", err)
		} else if strings.TrimSpace(sa.ClientEmail) == "" || strings.TrimSpace(sa.PrivateKey) == "" {
			t.configErr = errors.New("fcm: service account JSON missing client_email or private_key")
		} else if rsaKey, err := parseRSAPrivateKey(sa.PrivateKey); err != nil {
			t.configErr = fmt.Errorf("fcm: invalid service account private_key: %w", err)
		} else {
			t.saEmail = strings.TrimSpace(sa.ClientEmail)
			t.saKey = rsaKey
			t.saTokenURI = strings.TrimSpace(cfg.TokenEndpoint)
			if t.saTokenURI == "" {
				t.saTokenURI = strings.TrimSpace(sa.TokenURI)
			}
			if t.saTokenURI == "" {
				t.saTokenURI = "https://oauth2.googleapis.com/token"
			}
			if t.endpoint == "" && strings.TrimSpace(sa.ProjectID) != "" {
				t.endpoint = fmt.Sprintf("https://fcm.googleapis.com/v1/projects/%s/messages:send", strings.TrimSpace(sa.ProjectID))
			}
		}
	} else if rawTok != "" {
		if strings.ContainsAny(rawTok, " \t\r\n{}") || strings.Contains(rawTok, "-----BEGIN") {
			t.configErr = errors.New("fcm: AccessToken must be a clean OAuth2 bearer token, never raw credentials JSON or PEM")
		} else {
			t.accessToken = rawTok
		}
	}

	return t
}

func (t *FCMTransport) resolveAccessToken(ctx context.Context) (string, error) {
	if t.configErr != nil {
		return "", t.configErr
	}
	if t.tokenSource != nil {
		return t.tokenSource(ctx)
	}
	if t.saKey != nil {
		now := nowUTC(t.clock)
		t.tokMu.Lock()
		if t.cachedToken != "" && now.Add(60*time.Second).Before(t.cachedExpires) {
			tok := t.cachedToken
			t.tokMu.Unlock()
			return tok, nil
		}
		t.tokMu.Unlock()

		assertion, err := signRS256JWT(
			t.saKey,
			map[string]any{"alg": "RS256", "typ": "JWT"},
			map[string]any{
				"iss":   t.saEmail,
				"sub":   t.saEmail,
				"aud":   t.saTokenURI,
				"scope": "https://www.googleapis.com/auth/firebase.messaging",
				"iat":   now.Unix(),
				"exp":   now.Add(time.Hour).Unix(),
			},
		)
		if err != nil {
			return "", fmt.Errorf("fcm: sign OAuth2 assertion: %w", err)
		}
		form := url.Values{}
		form.Set("grant_type", "urn:ietf:params:oauth:grant-type:jwt-bearer")
		form.Set("assertion", assertion)
		req, err := http.NewRequestWithContext(ctx, http.MethodPost, t.saTokenURI, strings.NewReader(form.Encode()))
		if err != nil {
			return "", fmt.Errorf("fcm: build token request: %w", err)
		}
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		resp, err := t.client.Do(req)
		if err != nil {
			return "", fmt.Errorf("fcm: OAuth2 token exchange error: %w", err)
		}
		defer func() { _ = resp.Body.Close() }()
		body, _ := io.ReadAll(io.LimitReader(resp.Body, 8192))
		if resp.StatusCode < 200 || resp.StatusCode >= 300 {
			return "", fmt.Errorf("fcm: OAuth2 token exchange rejected with HTTP %d", resp.StatusCode)
		}
		var parsed struct {
			AccessToken string `json:"access_token"`
			ExpiresIn   int64  `json:"expires_in"`
		}
		if err := json.Unmarshal(body, &parsed); err != nil || strings.TrimSpace(parsed.AccessToken) == "" {
			return "", errors.New("fcm: OAuth2 token exchange returned empty access_token")
		}
		ttl := time.Duration(parsed.ExpiresIn) * time.Second
		if ttl <= 0 {
			ttl = time.Hour
		}
		t.tokMu.Lock()
		t.cachedToken = strings.TrimSpace(parsed.AccessToken)
		t.cachedExpires = now.Add(ttl)
		tok := t.cachedToken
		t.tokMu.Unlock()
		return tok, nil
	}
	return t.accessToken, nil
}

// Send dispatches an FCM HTTP v1 message carrying rich notification image/icon,
// Android priority, collapse_key, and structured data fields.
func (t *FCMTransport) Send(ctx context.Context, msg ports.PushMessage) (ports.PushReceipt, error) {
	if strings.TrimSpace(msg.Token) == "" {
		return ports.PushReceipt{}, ports.ErrInvalidInput
	}
	if t.endpoint == "" {
		return ports.PushReceipt{}, fmt.Errorf("fcm: endpoint not configured")
	}

	notif := map[string]any{
		"title": msg.Title,
		"body":  msg.Body,
	}
	if img := msg.Data["image_url"]; img != "" {
		notif["image"] = img
	}
	androidPriority := "normal"
	if isHighPriority(msg) {
		androidPriority = "high"
	}
	androidCfg := map[string]any{
		"priority": androidPriority,
	}
	if msg.CollapseKey != "" {
		androidCfg["collapse_key"] = msg.CollapseKey
	}
	androidNotif := map[string]any{}
	if msg.Category != "" {
		androidNotif["click_action"] = msg.Category
	}
	if icon := msg.Data["icon_url"]; icon != "" {
		androidNotif["icon"] = icon
	}
	if len(androidNotif) > 0 {
		androidCfg["notification"] = androidNotif
	}

	data := cloneStringMap(msg.Data)
	if msg.Category != "" {
		data["category"] = msg.Category
	}
	if len(msg.Actions) > 0 {
		if rawActions, err := json.Marshal(encodeActions(msg.Actions)); err == nil {
			data["actions_json"] = string(rawActions)
		}
	}

	payload := map[string]any{
		"message": map[string]any{
			"token":        msg.Token,
			"notification": notif,
			"android":      androidCfg,
			"data":         data,
		},
	}
	body, err := json.Marshal(payload)
	if err != nil {
		return ports.PushReceipt{}, fmt.Errorf("fcm: encode payload: %w", err)
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, t.endpoint, bytes.NewReader(body))
	if err != nil {
		return ports.PushReceipt{}, fmt.Errorf("fcm: build request: %w", err)
	}
	req.Header.Set("Content-Type", "application/json")
	accessToken, err := t.resolveAccessToken(ctx)
	if err != nil {
		return ports.PushReceipt{}, err
	}
	if accessToken != "" {
		req.Header.Set("Authorization", "Bearer "+accessToken)
	}

	resp, err := t.client.Do(req)
	if err != nil {
		return ports.PushReceipt{}, fmt.Errorf("fcm: transport error: %w", err)
	}
	defer func() { _ = resp.Body.Close() }()
	respBody, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))

	if resp.StatusCode == http.StatusNotFound || resp.StatusCode == http.StatusGone || isFCMUnregistered(respBody) {
		return ports.PushReceipt{}, ports.ErrPushTokenUnregistered
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return ports.PushReceipt{}, fmt.Errorf("fcm: provider rejected request with HTTP %d", resp.StatusCode)
	}

	var okResp struct {
		Name string `json:"name"`
	}
	_ = json.Unmarshal(respBody, &okResp)
	providerID := strings.TrimSpace(okResp.Name)
	if providerID == "" {
		providerID = deterministicReceiptID("fcm", msg)
	}
	return ports.PushReceipt{
		ProviderMessageID: providerID,
		Platform:          ports.PushPlatformFCM,
		AcceptedAt:        nowUTC(t.clock),
	}, nil
}

func isFCMUnregistered(body []byte) bool {
	s := strings.ToUpper(string(body))
	return strings.Contains(s, "UNREGISTERED") || strings.Contains(s, "REGISTRATION_TOKEN_NOT_REGISTERED")
}

var (
	cgnatPrefix = netip.MustParsePrefix("100.64.0.0/10")
	zeroPrefix  = netip.MustParsePrefix("0.0.0.0/8")
	resPrefix   = netip.MustParsePrefix("240.0.0.0/4")
	docV4A      = netip.MustParsePrefix("192.0.2.0/24")
	docV4B      = netip.MustParsePrefix("198.51.100.0/24")
	docV4C      = netip.MustParsePrefix("203.0.113.0/24")
	docV6       = netip.MustParsePrefix("2001:db8::/32")
)

// isForbiddenPushIP blocks SSRF targets: loopback, RFC 1918 private networks,
// IPv6 ULA, link-local (including cloud metadata 169.254.169.254), multicast,
// unspecified, CGNAT, and reserved ranges.
func isForbiddenPushIP(addr netip.Addr) bool {
	if !addr.IsValid() {
		return true
	}
	ip := addr.Unmap()
	if ip.IsLoopback() ||
		ip.IsPrivate() ||
		ip.IsLinkLocalUnicast() ||
		ip.IsLinkLocalMulticast() ||
		ip.IsMulticast() ||
		ip.IsInterfaceLocalMulticast() ||
		ip.IsUnspecified() {
		return true
	}
	if ip.Is4() {
		if cgnatPrefix.Contains(ip) || zeroPrefix.Contains(ip) || resPrefix.Contains(ip) ||
			docV4A.Contains(ip) || docV4B.Contains(ip) || docV4C.Contains(ip) {
			return true
		}
	} else if docV6.Contains(ip) {
		return true
	}
	return false
}

// newSSRFHardenedHTTPClient constructs an *http.Client that refuses redirects
// and validates every DNS-resolved destination IP before dialing it directly.
func newSSRFHardenedHTTPClient() *http.Client {
	dialer := &net.Dialer{Timeout: 5 * time.Second, KeepAlive: 30 * time.Second}
	tr := &http.Transport{
		Proxy: nil, // Never route user-supplied push endpoints through an internal proxy.
		DialContext: func(ctx context.Context, network, addr string) (net.Conn, error) {
			host, port, err := net.SplitHostPort(addr)
			if err != nil {
				return nil, fmt.Errorf("webpush: invalid target address: %w", err)
			}
			if ip, err := netip.ParseAddr(host); err == nil {
				if isForbiddenPushIP(ip) {
					return nil, fmt.Errorf("webpush: endpoint IP %s is forbidden (SSRF protection)", ip)
				}
				return dialer.DialContext(ctx, network, net.JoinHostPort(ip.String(), port))
			}
			ips, err := net.DefaultResolver.LookupNetIP(ctx, "ip", host)
			if err != nil || len(ips) == 0 {
				return nil, fmt.Errorf("webpush: resolve endpoint host: %w", err)
			}
			var allowed []netip.Addr
			for _, ip := range ips {
				if isForbiddenPushIP(ip) {
					return nil, fmt.Errorf("webpush: endpoint resolved to forbidden IP (SSRF protection)")
				}
				allowed = append(allowed, ip)
			}
			var lastErr error
			for _, ip := range allowed {
				conn, dialErr := dialer.DialContext(ctx, network, net.JoinHostPort(ip.String(), port))
				if dialErr == nil {
					return conn, nil
				}
				lastErr = dialErr
			}
			return nil, lastErr
		},
	}
	return &http.Client{
		Timeout:   10 * time.Second,
		Transport: tr,
		CheckRedirect: func(*http.Request, []*http.Request) error {
			return http.ErrUseLastResponse
		},
	}
}

// sanitizeWebPushTopic restricts RFC 8030 Topic header values strictly to
// `[A-Za-z0-9_-]{1,32}`.
func sanitizeWebPushTopic(raw string) string {
	var b strings.Builder
	for _, r := range strings.TrimSpace(raw) {
		switch {
		case (r >= 'A' && r <= 'Z') || (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') || r == '-' || r == '_':
			b.WriteRune(r)
		default:
			b.WriteByte('_')
		}
		if b.Len() >= 32 {
			break
		}
	}
	return strings.Trim(b.String(), "_")
}

// WebPushConfig configures standards-based Web Push (RFC 8030 / RFC 8292 VAPID)
// delivery with SSRF endpoint protection.
type WebPushConfig struct {
	VAPIDPrivateKey       string // P-256 private key (base64url raw 32-byte scalar or EC PEM); never transmitted raw
	VAPIDPublicKey        string // optional uncompressed P-256 base64url public key (derived automatically if omitted)
	VAPIDAuthHeader       string // optional pre-formatted "vapid t=..., k=..." header (raw private keys rejected)
	Subscriber            string // mailto: or https: subject (defaults to mailto:push@hugo.ai)
	DefaultTTL            int    // seconds; defaults to 3600
	AllowInsecureLoopback bool   // test-only opt-in allowing http://127.0.0.1 / ::1 endpoints
	Client                HTTPDoer
	Clock                 ports.Clock
}

// WebPushTransport implements ports.Push for browser PWA Web Push endpoints.
type WebPushTransport struct {
	vapidPriv             *ecdsa.PrivateKey
	vapidPubB64           string
	vapidAuth             string
	subscriber            string
	defaultTTL            int
	allowInsecureLoopback bool
	configErr             error
	client                HTTPDoer
	clock                 ports.Clock
}

// NewWebPushTransport creates a WebPushTransport with SSRF-hardened egress and
// RFC 8292 VAPID ES256 signing.
func NewWebPushTransport(cfg WebPushConfig) *WebPushTransport {
	ttl := cfg.DefaultTTL
	if ttl <= 0 {
		ttl = 3600
	}
	client := cfg.Client
	if client == nil {
		if cfg.AllowInsecureLoopback {
			client = &http.Client{
				Timeout: 10 * time.Second,
				CheckRedirect: func(*http.Request, []*http.Request) error {
					return http.ErrUseLastResponse
				},
			}
		} else {
			client = newSSRFHardenedHTTPClient()
		}
	}
	sub := strings.TrimSpace(cfg.Subscriber)
	if sub == "" {
		sub = "mailto:push@hugo.ai"
	}

	t := &WebPushTransport{
		subscriber:            sub,
		defaultTTL:            ttl,
		allowInsecureLoopback: cfg.AllowInsecureLoopback,
		client:                client,
		clock:                 cfg.Clock,
	}

	privRaw := strings.TrimSpace(cfg.VAPIDPrivateKey)
	authHdr := strings.TrimSpace(cfg.VAPIDAuthHeader)
	if privRaw != "" {
		priv, err := parseP256PrivateKey(privRaw)
		if err != nil {
			t.configErr = fmt.Errorf("webpush: invalid VAPID private key: %w", err)
		} else {
			derivedPub, err := uncompressedP256PublicKeyB64(priv)
			if err != nil {
				t.configErr = fmt.Errorf("webpush: derive VAPID public key: %w", err)
			} else {
				pubOverride := strings.TrimSpace(cfg.VAPIDPublicKey)
				if pubOverride != "" && pubOverride != derivedPub {
					t.configErr = errors.New("webpush: WEBPUSH_VAPID_PUBLIC does not match WEBPUSH_VAPID_PRIVATE")
				} else {
					t.vapidPriv = priv
					t.vapidPubB64 = derivedPub
				}
			}
		}
	} else if authHdr != "" {
		lower := strings.ToLower(authHdr)
		if !strings.HasPrefix(lower, "vapid ") || !strings.Contains(authHdr, "t=") || !strings.Contains(authHdr, "k=") {
			t.configErr = errors.New("webpush: VAPIDAuthHeader must be formatted as 'vapid t=<jwt>, k=<pubkey>', never a raw private key")
		} else {
			t.vapidAuth = authHdr
		}
	}

	return t
}

func (t *WebPushTransport) authorizationHeader(endpointURL string) (string, error) {
	if t.configErr != nil {
		return "", t.configErr
	}
	if t.vapidPriv != nil {
		u, err := url.Parse(endpointURL)
		if err != nil || u.Scheme == "" || u.Host == "" {
			return "", ports.ErrInvalidInput
		}
		aud := u.Scheme + "://" + u.Host
		now := nowUTC(t.clock)
		jwtTok, err := signES256JWT(
			t.vapidPriv,
			map[string]any{"typ": "JWT", "alg": "ES256"},
			map[string]any{
				"aud": aud,
				"exp": now.Add(12 * time.Hour).Unix(),
				"sub": t.subscriber,
			},
		)
		if err != nil {
			return "", fmt.Errorf("webpush: sign VAPID JWT: %w", err)
		}
		return fmt.Sprintf("vapid t=%s, k=%s", jwtTok, t.vapidPubB64), nil
	}
	return t.vapidAuth, nil
}

// Send dispatches a Web Push notification to the validated https:// endpoint
// URL carried in msg.Token (either raw URL or JSON subscription with "endpoint").
func (t *WebPushTransport) Send(ctx context.Context, msg ports.PushMessage) (ports.PushReceipt, error) {
	endpoint, err := extractWebPushEndpoint(msg.Token, t.allowInsecureLoopback)
	if err != nil {
		return ports.PushReceipt{}, err
	}
	authHeader, err := t.authorizationHeader(endpoint)
	if err != nil {
		return ports.PushReceipt{}, err
	}
	payload := map[string]any{
		"title":    msg.Title,
		"body":     msg.Body,
		"category": msg.Category,
		"data":     cloneStringMap(msg.Data),
		"actions":  encodeActions(msg.Actions),
	}
	if icon := msg.Data["icon_url"]; icon != "" {
		payload["icon"] = icon
	}
	if image := msg.Data["image_url"]; image != "" {
		payload["image"] = image
	}
	body, err := json.Marshal(payload)
	if err != nil {
		return ports.PushReceipt{}, fmt.Errorf("webpush: encode payload: %w", err)
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(body))
	if err != nil {
		return ports.PushReceipt{}, fmt.Errorf("webpush: build request: %w", err)
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("TTL", strconv.Itoa(t.defaultTTL))
	if isHighPriority(msg) {
		req.Header.Set("Urgency", "high")
	} else {
		req.Header.Set("Urgency", "normal")
	}
	if topic := sanitizeWebPushTopic(msg.CollapseKey); topic != "" {
		req.Header.Set("Topic", topic)
	}
	if authHeader != "" {
		req.Header.Set("Authorization", authHeader)
	}

	resp, err := t.client.Do(req)
	if err != nil {
		return ports.PushReceipt{}, fmt.Errorf("webpush: transport error: %w", err)
	}
	defer func() { _ = resp.Body.Close() }()
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 4096))

	if resp.StatusCode == http.StatusNotFound || resp.StatusCode == http.StatusGone {
		return ports.PushReceipt{}, ports.ErrPushTokenUnregistered
	}
	if resp.StatusCode >= 300 && resp.StatusCode < 400 {
		return ports.PushReceipt{}, fmt.Errorf("webpush: redirects are forbidden (HTTP %d)", resp.StatusCode)
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return ports.PushReceipt{}, fmt.Errorf("webpush: provider rejected request with HTTP %d", resp.StatusCode)
	}

	providerID := strings.TrimSpace(resp.Header.Get("Location"))
	if providerID == "" {
		providerID = deterministicReceiptID("web", msg)
	}
	return ports.PushReceipt{
		ProviderMessageID: providerID,
		Platform:          ports.PushPlatformWeb,
		AcceptedAt:        nowUTC(t.clock),
	}, nil
}

func extractWebPushEndpoint(raw string, allowInsecureLoopback bool) (string, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" || hasControlChars(trimmed) {
		return "", ports.ErrInvalidInput
	}
	if strings.HasPrefix(trimmed, "{") {
		var sub struct {
			Endpoint string `json:"endpoint"`
		}
		if err := json.Unmarshal([]byte(trimmed), &sub); err != nil || strings.TrimSpace(sub.Endpoint) == "" {
			return "", ports.ErrInvalidInput
		}
		trimmed = strings.TrimSpace(sub.Endpoint)
	}
	if hasControlChars(trimmed) {
		return "", ports.ErrInvalidInput
	}
	u, err := url.Parse(trimmed)
	if err != nil || u.Host == "" || u.User != nil {
		return "", ports.ErrInvalidInput
	}
	scheme := strings.ToLower(u.Scheme)
	host := u.Hostname()
	if host == "" {
		return "", ports.ErrInvalidInput
	}
	if scheme == "http" {
		if !allowInsecureLoopback {
			return "", ports.ErrInvalidInput
		}
		if ip, parseErr := netip.ParseAddr(host); parseErr != nil || !ip.Unmap().IsLoopback() {
			if !strings.EqualFold(host, "localhost") {
				return "", ports.ErrInvalidInput
			}
		}
		return u.String(), nil
	}
	if scheme != "https" {
		return "", ports.ErrInvalidInput
	}
	if !allowInsecureLoopback {
		if strings.EqualFold(host, "localhost") || strings.HasSuffix(strings.ToLower(host), ".localhost") {
			return "", ports.ErrInvalidInput
		}
		if ip, parseErr := netip.ParseAddr(host); parseErr == nil && isForbiddenPushIP(ip) {
			return "", ports.ErrInvalidInput
		}
	}
	return u.String(), nil
}

// SinkTransport posts sanitized push payloads to hugo-fakes `/fake/sink/push`
// (or any configured HTTP recording endpoint) for local stacks and hermetic CI.
// Raw device tokens are replaced by a deterministic SHA-256 fingerprint so the
// sink can assert exact per-device delivery counts without exposing raw tokens.
type SinkTransport struct {
	sinkURL string
	client  HTTPDoer
	clock   ports.Clock
}

// NewSinkTransport creates a SinkTransport posting to sinkURL (for example
// `http://hugo-fakes:8080/fake/sink/push`).
func NewSinkTransport(sinkURL string, client HTTPDoer, clock ports.Clock) *SinkTransport {
	if client == nil {
		client = defaultHTTPClient()
	}
	return &SinkTransport{
		sinkURL: strings.TrimSpace(sinkURL),
		client:  client,
		clock:   clock,
	}
}

// SinkRecord is the JSON body posted to /fake/sink/push.
type SinkRecord struct {
	AccountID      string             `json:"account_id"`
	UserID         string             `json:"user_id"`
	DeviceID       string             `json:"device_id,omitempty"`
	Platform       ports.PushPlatform `json:"platform"`
	TokenHash      string             `json:"token_hash"`
	Title          string             `json:"title"`
	Body           string             `json:"body"`
	Category       string             `json:"category,omitempty"`
	CollapseKey    string             `json:"collapse_key,omitempty"`
	IdempotencyKey string             `json:"idempotency_key,omitempty"`
	Data           map[string]string  `json:"data,omitempty"`
	Actions        []map[string]any   `json:"actions,omitempty"`
	SentAt         string             `json:"sent_at"`
}

// Send posts a sanitized SinkRecord to the configured recording sink.
func (t *SinkTransport) Send(ctx context.Context, msg ports.PushMessage) (ports.PushReceipt, error) {
	if t.sinkURL == "" {
		return ports.PushReceipt{}, fmt.Errorf("push sink: URL not configured")
	}
	if strings.TrimSpace(msg.Token) == "" {
		return ports.PushReceipt{}, ports.ErrInvalidInput
	}
	ts := nowUTC(t.clock)
	rec := SinkRecord{
		AccountID:      msg.AccountID,
		UserID:         msg.UserID,
		DeviceID:       msg.DeviceID,
		Platform:       msg.Platform,
		TokenHash:      hashToken(msg.Token),
		Title:          msg.Title,
		Body:           msg.Body,
		Category:       msg.Category,
		CollapseKey:    msg.CollapseKey,
		IdempotencyKey: msg.IdempotencyKey,
		Data:           cloneStringMap(msg.Data),
		Actions:        encodeActions(msg.Actions),
		SentAt:         ts.Format(time.RFC3339Nano),
	}
	body, err := json.Marshal(rec)
	if err != nil {
		return ports.PushReceipt{}, fmt.Errorf("push sink: encode record: %w", err)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, t.sinkURL, bytes.NewReader(body))
	if err != nil {
		return ports.PushReceipt{}, fmt.Errorf("push sink: build request: %w", err)
	}
	req.Header.Set("Content-Type", "application/json")
	if msg.IdempotencyKey != "" {
		req.Header.Set("Idempotency-Key", msg.IdempotencyKey)
	}

	resp, err := t.client.Do(req)
	if err != nil {
		return ports.PushReceipt{}, fmt.Errorf("push sink: transport error: %w", err)
	}
	defer func() { _ = resp.Body.Close() }()
	respBody, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))

	if resp.StatusCode == http.StatusGone {
		return ports.PushReceipt{}, ports.ErrPushTokenUnregistered
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return ports.PushReceipt{}, fmt.Errorf("push sink: HTTP %d", resp.StatusCode)
	}

	var sinkResp struct {
		ID string `json:"id"`
	}
	_ = json.Unmarshal(respBody, &sinkResp)
	providerID := strings.TrimSpace(sinkResp.ID)
	if providerID == "" {
		providerID = deterministicReceiptID("sink", msg)
	}
	return ports.PushReceipt{
		ProviderMessageID: providerID,
		Platform:          msg.Platform,
		AcceptedAt:        ts,
	}, nil
}

// RouterConfig configures multi-platform push transport routing.
type RouterConfig struct {
	APNs     ports.Push
	FCM      ports.Push
	Web      ports.Push
	Fallback ports.Push // typically SinkTransport in local/CI environments
}

// Router routes ports.Push.Send by PushMessage.Platform to the matching live
// transport (APNs, FCM, Web Push) or falls back to a recording sink when live
// credentials are not configured.
type Router struct {
	apns     ports.Push
	fcm      ports.Push
	web      ports.Push
	fallback ports.Push
}

// NewRouter creates a multi-platform Router implementing ports.Push.
func NewRouter(cfg RouterConfig) *Router {
	return &Router{
		apns:     cfg.APNs,
		fcm:      cfg.FCM,
		web:      cfg.Web,
		fallback: cfg.Fallback,
	}
}

// Send dispatches msg to the transport registered for msg.Platform.
func (r *Router) Send(ctx context.Context, msg ports.PushMessage) (ports.PushReceipt, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return ports.PushReceipt{}, err
	}
	switch msg.Platform {
	case ports.PushPlatformAPNs:
		if r.apns != nil {
			return r.apns.Send(ctx, msg)
		}
	case ports.PushPlatformFCM:
		if r.fcm != nil {
			return r.fcm.Send(ctx, msg)
		}
	case ports.PushPlatformWeb:
		if r.web != nil {
			return r.web.Send(ctx, msg)
		}
	default:
		return ports.PushReceipt{}, fmt.Errorf("%w: %q", ErrUnsupportedPlatform, msg.Platform)
	}
	if r.fallback != nil {
		return r.fallback.Send(ctx, msg)
	}
	return ports.PushReceipt{}, fmt.Errorf("push: no transport configured for platform %q", msg.Platform)
}

// -----------------------------------------------------------------------------
// Fan-out event payloads & Service (MOB-PUSH worker)
// -----------------------------------------------------------------------------

// ApprovalRequestedPayload describes an approval.requested fan-out trigger.
type ApprovalRequestedPayload struct {
	AccountID       string
	ApprovalID      string
	BotID           string
	BotName         string
	ConversationID  string
	RunID           string
	Summary         string
	ExcludeDeviceID string
	Rich            RichContent
}

// ApprovalAnsweredPayload describes an approval.answered dismissal push trigger.
type ApprovalAnsweredPayload struct {
	AccountID         string
	ApprovalID        string
	BotID             string
	ConversationID    string
	Answer            string
	AnsweringDeviceID string
	Rich              RichContent
}

// QuestionAskedPayload describes a question.asked fan-out trigger.
type QuestionAskedPayload struct {
	AccountID      string
	QuestionID     string
	BotID          string
	BotName        string
	ConversationID string
	Prompt         string
	Rich           RichContent
}

// RunFinishedPayload describes a run.finished fan-out trigger.
type RunFinishedPayload struct {
	AccountID      string
	RunID          string
	BotID          string
	BotName        string
	ConversationID string
	Status         string
	Summary        string
	Rich           RichContent
}

// MFARequestedPayload describes a signin.requested / signin.mfa.requested /
// mfa.hitl.requested quick-entry push trigger (CR-009 D-056).
type MFARequestedPayload struct {
	AccountID      string
	ChallengeID    string
	BotID          string
	BotName        string
	ConversationID string
	RunID          string
	SiteDomain     string // masked domain, e.g. github.com
	AttentionCount int
	Rich           RichContent
}

// ForceUpdatePayload describes a client.update.required high-priority push
// trigger (CR-009 D-051).
type ForceUpdatePayload struct {
	AccountID           string
	TargetPlatform      string // optional: ios, android, macos, windows, linux, web
	MinSupportedVersion string
	UpdateURL           string
	Message             string
	Rich                RichContent
}

// DirectDevicePushRequest sends a single notification to a specific device
// token while enforcing the CR-017 human-attended endpoint invariant.
type DirectDevicePushRequest struct {
	AccountID   string
	Token       corestore.PushToken
	DeviceMeta  DeviceMeta
	Title       string
	Body        string
	Category    string
	DeepLink    string
	Actions     []ports.PushAction
	Rich        RichContent
	RequiredObj string // optional Casbin object (defaults to self:read)
	RequiredAct string // optional Casbin action
}

// ServiceConfig wires the MOB-PUSH fan-out service dependencies.
type ServiceConfig struct {
	Push         ports.Push
	Tokens       ports.PushTokenRepo[corestore.PushToken]
	Enforcer     EntitlementChecker
	DeviceLookup DeviceMetaLookup
	Bus          ports.Bus
	Clock        ports.Clock
	Logger       *slog.Logger
}

// Service fans out HUGO lifecycle events to entitled human-attended device
// tokens via ports.Push and prunes permanently invalid tokens on
// ports.ErrPushTokenUnregistered.
type Service struct {
	push         ports.Push
	tokens       ports.PushTokenRepo[corestore.PushToken]
	enforcer     EntitlementChecker
	deviceLookup DeviceMetaLookup
	bus          ports.Bus
	clock        ports.Clock
	logger       *slog.Logger

	mu          sync.Mutex
	runCtx      context.Context
	cancel      context.CancelFunc
	subs        []ports.Subscription
	mfaSeen     map[string]time.Time
	mfaAccounts map[string]struct{}
	mfaSubs     map[string]ports.Subscription
}

// NewService constructs a MOB-PUSH Service.
func NewService(cfg ServiceConfig) (*Service, error) {
	if cfg.Push == nil {
		return nil, fmt.Errorf("push service: ports.Push is required")
	}
	if cfg.Tokens == nil {
		return nil, fmt.Errorf("push service: PushTokenRepo is required")
	}
	logger := cfg.Logger
	if logger == nil {
		logger = slog.Default()
	}
	return &Service{
		push:         cfg.Push,
		tokens:       cfg.Tokens,
		enforcer:     cfg.Enforcer,
		deviceLookup: cfg.DeviceLookup,
		bus:          cfg.Bus,
		clock:        cfg.Clock,
		logger:       logger,
	}, nil
}

// HandleApprovalRequested delivers one actionable push (Allow / Deny) per
// registered human-attended device owned by users entitled to `(approval, answer)`.
func (s *Service) HandleApprovalRequested(ctx context.Context, evt ApprovalRequestedPayload) (DeliverySummary, error) {
	acctID, err := resolveAccountID(ctx, evt.AccountID)
	if err != nil {
		return DeliverySummary{}, err
	}
	botLabel := clampText(evt.BotName, 64)
	if botLabel == "" {
		botLabel = "HuGo"
	}
	title := clampText(fmt.Sprintf("%s needs approval", botLabel), maxTitleLen)
	body := clampText(evt.Summary, maxBodyLen)
	if body == "" {
		body = "Open HuGo to review and answer this approval request."
	}
	deepLink := fmt.Sprintf("hugo://approvals/%s", url.PathEscape(evt.ApprovalID))
	if evt.BotID != "" && evt.ConversationID != "" {
		deepLink = fmt.Sprintf("hugo://bots/%s/c/%s#approval-%s",
			url.PathEscape(evt.BotID),
			url.PathEscape(evt.ConversationID),
			url.PathEscape(evt.ApprovalID),
		)
	}
	rich := evt.Rich
	rich.Priority = normalizePriority(rich.Priority, "high")
	if rich.BadgeCount <= 0 {
		rich.BadgeCount = 1
	}
	data := buildPushData(map[string]string{
		"event":           TopicApprovalRequested,
		"approval_id":     evt.ApprovalID,
		"bot_id":          evt.BotID,
		"conversation_id": evt.ConversationID,
		"run_id":          evt.RunID,
	}, rich, deepLink)

	actions := []ports.PushAction{
		{ID: ActionAllowOnce, Label: "Allow", Destructive: false},
		{ID: ActionDeny, Label: "Deny", Destructive: true},
	}

	return s.fanOut(ctx, fanOutSpec{
		accountID:       acctID,
		authObj:         "approval",
		authAct:         "answer",
		excludeDeviceID: evt.ExcludeDeviceID,
		title:           title,
		body:            body,
		category:        CategoryApprovalRequested,
		collapseKey:     "approval:" + evt.ApprovalID,
		idempotencyBase: "approval.requested:" + evt.ApprovalID,
		data:            data,
		actions:         actions,
	})
}

// HandleApprovalAnswered sends a dismissal/state-sync push to entitled devices
// EXCEPT the device that answered the approval.
func (s *Service) HandleApprovalAnswered(ctx context.Context, evt ApprovalAnsweredPayload) (DeliverySummary, error) {
	acctID, err := resolveAccountID(ctx, evt.AccountID)
	if err != nil {
		return DeliverySummary{}, err
	}
	deepLink := fmt.Sprintf("hugo://approvals/%s", url.PathEscape(evt.ApprovalID))
	rich := evt.Rich
	rich.Priority = normalizePriority(rich.Priority, "normal")
	data := buildPushData(map[string]string{
		"event":           TopicApprovalAnswered,
		"approval_id":     evt.ApprovalID,
		"bot_id":          evt.BotID,
		"conversation_id": evt.ConversationID,
		"answer":          clampText(evt.Answer, 32),
		"dismiss":         "true",
	}, rich, deepLink)

	return s.fanOut(ctx, fanOutSpec{
		accountID:       acctID,
		authObj:         "approval",
		authAct:         "answer",
		excludeDeviceID: evt.AnsweringDeviceID,
		title:           "Approval answered",
		body:            clampText(fmt.Sprintf("Decision recorded: %s", evt.Answer), maxBodyLen),
		category:        CategoryApprovalAnswered,
		collapseKey:     "approval:" + evt.ApprovalID,
		idempotencyBase: "approval.answered:" + evt.ApprovalID,
		data:            data,
	})
}

// HandleQuestionAsked notifies entitled `(bot, read)` users when a bot pauses
// for a human question.
func (s *Service) HandleQuestionAsked(ctx context.Context, evt QuestionAskedPayload) (DeliverySummary, error) {
	acctID, err := resolveAccountID(ctx, evt.AccountID)
	if err != nil {
		return DeliverySummary{}, err
	}
	botLabel := clampText(evt.BotName, 64)
	if botLabel == "" {
		botLabel = "HuGo"
	}
	deepLink := fmt.Sprintf("hugo://bots/%s/c/%s#card",
		url.PathEscape(evt.BotID),
		url.PathEscape(evt.ConversationID),
	)
	rich := evt.Rich
	rich.Priority = normalizePriority(rich.Priority, "high")
	if rich.BadgeCount <= 0 {
		rich.BadgeCount = 1
	}
	data := buildPushData(map[string]string{
		"event":           TopicQuestionAsked,
		"question_id":     evt.QuestionID,
		"bot_id":          evt.BotID,
		"conversation_id": evt.ConversationID,
	}, rich, deepLink)

	return s.fanOut(ctx, fanOutSpec{
		accountID:       acctID,
		authObj:         "bot",
		authAct:         "read",
		title:           clampText(fmt.Sprintf("%s has a question", botLabel), maxTitleLen),
		body:            clampText(evt.Prompt, maxBodyLen),
		category:        CategoryQuestionAsked,
		collapseKey:     "question:" + evt.QuestionID,
		idempotencyBase: "question.asked:" + evt.QuestionID,
		data:            data,
	})
}

// HandleRunFinished notifies entitled `(bot, read)` users when a bot run finishes.
func (s *Service) HandleRunFinished(ctx context.Context, evt RunFinishedPayload) (DeliverySummary, error) {
	acctID, err := resolveAccountID(ctx, evt.AccountID)
	if err != nil {
		return DeliverySummary{}, err
	}
	botLabel := clampText(evt.BotName, 64)
	if botLabel == "" {
		botLabel = "HuGo"
	}
	deepLink := fmt.Sprintf("hugo://bots/%s/c/%s",
		url.PathEscape(evt.BotID),
		url.PathEscape(evt.ConversationID),
	)
	rich := evt.Rich
	rich.Priority = normalizePriority(rich.Priority, "normal")
	body := clampText(evt.Summary, maxBodyLen)
	if body == "" {
		body = clampText(fmt.Sprintf("Run finished (%s)", evt.Status), maxBodyLen)
	}
	data := buildPushData(map[string]string{
		"event":           TopicRunFinished,
		"run_id":          evt.RunID,
		"bot_id":          evt.BotID,
		"conversation_id": evt.ConversationID,
		"status":          clampText(evt.Status, 32),
	}, rich, deepLink)

	return s.fanOut(ctx, fanOutSpec{
		accountID:       acctID,
		authObj:         "bot",
		authAct:         "read",
		title:           clampText(fmt.Sprintf("%s finished a run", botLabel), maxTitleLen),
		body:            body,
		category:        CategoryRunFinished,
		collapseKey:     "run:" + evt.RunID,
		idempotencyBase: "run.finished:" + evt.RunID,
		data:            data,
	})
}

// HandleMFARequested dispatches a secret-free 1-tap MFA Quick-Entry push with a
// deep link to the S04 card and badge_count set to attentionCount (CR-009 D-056).
// OTP digits and secret strings are strictly scrubbed from every field.
func (s *Service) HandleMFARequested(ctx context.Context, evt MFARequestedPayload) (DeliverySummary, error) {
	acctID, err := resolveAccountID(ctx, evt.AccountID)
	if err != nil {
		return DeliverySummary{}, err
	}
	domain := ScrubMFAText(evt.SiteDomain)
	if domain == "" {
		domain = "protected site"
	}
	botLabel := ScrubMFAText(evt.BotName)
	if botLabel == "" {
		botLabel = "HuGo"
	}
	title := clampText(fmt.Sprintf("Verification needed for %s", domain), maxTitleLen)
	body := clampText(fmt.Sprintf("%s paused at multi-factor sign-in for %s. Tap to enter your code in HuGo.", botLabel, domain), maxBodyLen)

	var deepLink string
	if evt.BotID != "" && evt.ConversationID != "" {
		deepLink = fmt.Sprintf("hugo://bots/%s/c/%s#mfa-%s",
			url.PathEscape(evt.BotID),
			url.PathEscape(evt.ConversationID),
			url.PathEscape(evt.ChallengeID),
		)
	} else {
		deepLink = fmt.Sprintf("hugo://approvals#mfa-%s", url.PathEscape(evt.ChallengeID))
	}

	attentionCount := evt.AttentionCount
	if attentionCount <= 0 {
		attentionCount = 1
	}
	rich := evt.Rich
	rich.Priority = "urgent"
	rich.BadgeCount = attentionCount
	data := buildPushData(map[string]string{
		"event":           TopicMFAHITLRequested,
		"challenge_id":    clampText(evt.ChallengeID, 128),
		"bot_id":          evt.BotID,
		"conversation_id": evt.ConversationID,
		"run_id":          evt.RunID,
		"site_domain":     domain,
		"attention_count": strconv.Itoa(attentionCount),
	}, rich, deepLink)

	return s.fanOut(ctx, fanOutSpec{
		accountID:       acctID,
		authObj:         "approval",
		authAct:         "answer",
		title:           title,
		body:            body,
		category:        CategoryMFAQuickEntry,
		collapseKey:     "mfa:" + evt.ChallengeID,
		idempotencyBase: "mfa.hitl.requested:" + evt.ChallengeID,
		data:            data,
	})
}

// HandleForceUpdateRequired sends a high-priority `force_update` notification
// when `client.update.required` fires for outdated mobile/desktop/web clients
// (CR-009 D-051).
func (s *Service) HandleForceUpdateRequired(ctx context.Context, evt ForceUpdatePayload) (DeliverySummary, error) {
	acctID, err := resolveAccountID(ctx, evt.AccountID)
	if err != nil {
		return DeliverySummary{}, err
	}
	minVer := clampText(evt.MinSupportedVersion, 64)
	body := clampText(evt.Message, maxBodyLen)
	if body == "" {
		body = fmt.Sprintf("Update HuGo to %s or newer to continue.", minVer)
	}
	rich := evt.Rich
	rich.Priority = "urgent"
	if rich.BadgeCount <= 0 {
		rich.BadgeCount = 1
	}
	updateURL := SanitizeActionURL(evt.UpdateURL)
	if updateURL != "" && rich.ActionURL == "" {
		rich.ActionURL = updateURL
	}
	data := buildPushData(map[string]string{
		"event":                 TopicClientUpdateRequired,
		"force_update":          "true",
		"min_supported_version": minVer,
		"target_platform":       strings.ToLower(strings.TrimSpace(evt.TargetPlatform)),
		"update_url":            updateURL,
	}, rich, "hugo://settings")

	return s.fanOut(ctx, fanOutSpec{
		accountID:       acctID,
		authObj:         "self",
		authAct:         "read",
		targetPlatform:  strings.ToLower(strings.TrimSpace(evt.TargetPlatform)),
		title:           "HuGo update required",
		body:            body,
		category:        CategoryForceUpdate,
		collapseKey:     "force_update:" + minVer,
		idempotencyBase: "force_update:" + acctID + ":" + minVer,
		data:            data,
	})
}

// SendDirectToDevice dispatches one notification directly to a specific device
// token, strictly rejecting `companion` targets with
// ErrCompanionTargetUnsupported and sending zero messages.
func (s *Service) SendDirectToDevice(ctx context.Context, req DirectDevicePushRequest) (ports.PushReceipt, error) {
	acctID, err := resolveAccountID(ctx, req.AccountID)
	if err != nil {
		return ports.PushReceipt{}, err
	}
	kind := req.DeviceMeta.EndpointKind
	if kind == "" {
		kind = DefaultEndpointKindForPlatform(ports.PushPlatform(req.Token.Platform))
	}
	if !kind.IsHumanAttended() || kind == EndpointKindCompanion {
		s.logOutcome(ctx, acctID, "rejected_companion_target", "", "", 0)
		return ports.PushReceipt{}, ErrCompanionTargetUnsupported
	}
	obj := req.RequiredObj
	act := req.RequiredAct
	if obj == "" {
		obj = "self"
		act = "read"
	}
	allowed, err := s.isEntitled(ctx, req.Token.UserID, acctID, obj, act)
	if err != nil {
		return ports.PushReceipt{}, err
	}
	if !allowed {
		return ports.PushReceipt{}, ErrForbidden
	}

	tenantCtx := ports.WithAccount(ctx, acctID)
	msg := ports.PushMessage{
		AccountID:      acctID,
		UserID:         req.Token.UserID,
		DeviceID:       req.DeviceMeta.DeviceID,
		Platform:       ports.PushPlatform(req.Token.Platform),
		Token:          req.Token.Token,
		Title:          clampText(req.Title, maxTitleLen),
		Body:           clampText(req.Body, maxBodyLen),
		Category:       clampText(req.Category, 64),
		IdempotencyKey: req.Rich.NotificationID + ":" + req.Token.ID,
		Data:           buildPushData(nil, req.Rich, req.DeepLink),
		Actions:        req.Actions,
	}
	receipt, err := s.push.Send(tenantCtx, msg)
	if errors.Is(err, ports.ErrPushTokenUnregistered) {
		_ = s.tokens.Delete(tenantCtx, req.Token.ID)
		s.logOutcome(tenantCtx, acctID, "pruned_unregistered_token", req.Category, string(msg.Platform), 1)
		return ports.PushReceipt{}, err
	}
	return receipt, err
}

// Start subscribes to HUGO lifecycle events on ports.Bus and processes push
// fan-out asynchronously until ctx is cancelled or Stop is called.
func (s *Service) Start(ctx context.Context) error {
	if s.bus == nil {
		return nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.cancel != nil {
		return nil
	}
	runCtx, cancel := context.WithCancel(ctx)
	topics := []string{
		TopicApprovalRequested,
		TopicApprovalAnswered,
		TopicQuestionAsked,
		TopicRunFinished,
		TopicSignInRequested,
		TopicSigninMFARequested,
		TopicMFAHITLRequested,
		TopicClientUpdateRequired,
	}
	var subs []ports.Subscription
	for _, topic := range topics {
		sub, err := s.bus.Subscribe(runCtx, topic)
		if err != nil {
			for _, open := range subs {
				_ = open.Unsubscribe()
			}
			cancel()
			return fmt.Errorf("push service: subscribe %s: %w", topic, err)
		}
		subs = append(subs, sub)
		go s.consumeLoop(runCtx, topic, sub)
	}
	s.runCtx = runCtx
	s.cancel = cancel
	s.subs = append(s.subs, subs...)
	if s.mfaSeen == nil {
		s.mfaSeen = make(map[string]time.Time)
	}
	if s.mfaAccounts == nil {
		s.mfaAccounts = make(map[string]struct{})
	}
	if s.mfaSubs == nil {
		s.mfaSubs = make(map[string]ports.Subscription)
	}
	for acct := range s.mfaAccounts {
		if err := s.subscribeMFALocked(acct); err != nil {
			s.logOutcome(runCtx, acct, "mfa_subscribe_failed", "mfa", "", 0)
		}
	}
	return nil
}

// SubscribeAccountMFA records accountID in the desired per-account MFA topic
// set (`mfa.<accountID>` matching `internal/mfa.EventTopic(accountID)`). If
// Start has not yet been called, attachment is deferred until Start runs so
// subscriptions are always bound to the service's runCtx rather than a
// transient caller context.
func (s *Service) SubscribeAccountMFA(_ context.Context, accountID string) error {
	if s.bus == nil {
		return nil
	}
	acct := strings.TrimSpace(accountID)
	if acct == "" {
		return ports.ErrInvalidInput
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.mfaAccounts == nil {
		s.mfaAccounts = make(map[string]struct{})
	}
	s.mfaAccounts[acct] = struct{}{}
	if s.runCtx == nil {
		return nil
	}
	return s.subscribeMFALocked(acct)
}

func (s *Service) subscribeMFALocked(acct string) error {
	topic := "mfa." + acct
	if s.mfaSubs == nil {
		s.mfaSubs = make(map[string]ports.Subscription)
	}
	if _, exists := s.mfaSubs[topic]; exists {
		return nil
	}
	sub, err := s.bus.Subscribe(s.runCtx, topic)
	if err != nil {
		return fmt.Errorf("push service: subscribe %s: %w", topic, err)
	}
	s.mfaSubs[topic] = sub
	go s.consumeLoop(s.runCtx, topic, sub)
	return nil
}

// Stop closes all bus subscriptions started by Start or SubscribeAccountMFA,
// clearing live mfaSubs while preserving desired mfaAccounts for restart.
func (s *Service) Stop() error {
	s.mu.Lock()
	cancel := s.cancel
	toClose := make([]ports.Subscription, 0, len(s.subs)+len(s.mfaSubs))
	toClose = append(toClose, s.subs...)
	for _, sub := range s.mfaSubs {
		toClose = append(toClose, sub)
	}
	s.runCtx = nil
	s.cancel = nil
	s.subs = nil
	s.mfaSubs = nil
	s.mu.Unlock()
	if cancel != nil {
		cancel()
	}
	var firstErr error
	for _, sub := range toClose {
		if err := sub.Unsubscribe(); err != nil && firstErr == nil {
			firstErr = err
		}
	}
	return firstErr
}

func (s *Service) consumeLoop(ctx context.Context, topic string, sub ports.Subscription) {
	ch := sub.Messages()
	for {
		select {
		case <-ctx.Done():
			return
		case msg, ok := <-ch:
			if !ok {
				s.mu.Lock()
				if s.mfaSubs != nil && s.mfaSubs[topic] == sub {
					delete(s.mfaSubs, topic)
				}
				s.mu.Unlock()
				return
			}
			s.dispatchBusMessage(ctx, topic, msg.Payload)
		}
	}
}

func (s *Service) dispatchBusMessage(ctx context.Context, topic string, raw []byte) {
	var env struct {
		Type           string          `json:"type"`
		AccountID      string          `json:"account_id"`
		DeviceID       string          `json:"device_id"`
		BotID          string          `json:"bot_id"`
		ConversationID string          `json:"conversation_id"`
		RunID          string          `json:"run_id"`
		Data           json.RawMessage `json:"data"`
	}
	if err := json.Unmarshal(raw, &env); err != nil || strings.TrimSpace(env.AccountID) == "" {
		return
	}
	eventType := strings.TrimSpace(env.Type)
	if eventType == "" {
		eventType = topic
	}
	dataBytes := env.Data
	if len(dataBytes) == 0 {
		dataBytes = raw
	}

	switch eventType {
	case TopicApprovalRequested:
		var d struct {
			ID         string `json:"id"`
			ApprovalID string `json:"approval_id"`
			Summary    string `json:"summary"`
			BotName    string `json:"bot_name"`
			IconURL    string `json:"icon_url"`
			ImageURL   string `json:"image_url"`
		}
		if json.Unmarshal(dataBytes, &d) == nil {
			id := d.ApprovalID
			if id == "" {
				id = d.ID
			}
			_, _ = s.HandleApprovalRequested(ctx, ApprovalRequestedPayload{
				AccountID:      env.AccountID,
				ApprovalID:     id,
				BotID:          env.BotID,
				BotName:        d.BotName,
				ConversationID: env.ConversationID,
				RunID:          env.RunID,
				Summary:        d.Summary,
				Rich:           RichContent{IconURL: d.IconURL, ImageURL: d.ImageURL},
			})
		}
	case TopicApprovalAnswered:
		var d struct {
			ID                string `json:"id"`
			ApprovalID        string `json:"approval_id"`
			Answer            string `json:"answer"`
			AnsweringDeviceID string `json:"answering_device_id"`
		}
		if json.Unmarshal(dataBytes, &d) == nil {
			id := d.ApprovalID
			if id == "" {
				id = d.ID
			}
			ansDev := d.AnsweringDeviceID
			if ansDev == "" {
				ansDev = env.DeviceID
			}
			_, _ = s.HandleApprovalAnswered(ctx, ApprovalAnsweredPayload{
				AccountID:         env.AccountID,
				ApprovalID:        id,
				BotID:             env.BotID,
				ConversationID:    env.ConversationID,
				Answer:            d.Answer,
				AnsweringDeviceID: ansDev,
			})
		}
	case TopicQuestionAsked:
		var d struct {
			ID         string `json:"id"`
			QuestionID string `json:"question_id"`
			Prompt     string `json:"prompt"`
			Question   string `json:"question"`
			BotName    string `json:"bot_name"`
		}
		if json.Unmarshal(dataBytes, &d) == nil {
			id := d.QuestionID
			if id == "" {
				id = d.ID
			}
			prompt := d.Prompt
			if prompt == "" {
				prompt = d.Question
			}
			_, _ = s.HandleQuestionAsked(ctx, QuestionAskedPayload{
				AccountID:      env.AccountID,
				QuestionID:     id,
				BotID:          env.BotID,
				BotName:        d.BotName,
				ConversationID: env.ConversationID,
				Prompt:         prompt,
			})
		}
	case TopicRunFinished:
		var d struct {
			RunID   string `json:"run_id"`
			Status  string `json:"status"`
			Summary string `json:"summary"`
			BotName string `json:"bot_name"`
		}
		if json.Unmarshal(dataBytes, &d) == nil {
			runID := d.RunID
			if runID == "" {
				runID = env.RunID
			}
			_, _ = s.HandleRunFinished(ctx, RunFinishedPayload{
				AccountID:      env.AccountID,
				RunID:          runID,
				BotID:          env.BotID,
				BotName:        d.BotName,
				ConversationID: env.ConversationID,
				Status:         d.Status,
				Summary:        d.Summary,
			})
		}
	case TopicSignInRequested, TopicSigninMFARequested, TopicMFAHITLRequested:
		// Supports both flat internal/mfa.MFAEvent payloads (`domain`,
		// `sign_in_request_id`, `challenge_id`) and nested `data` envelopes.
		var d struct {
			ID              string `json:"id"`
			ChallengeID     string `json:"challenge_id"`
			SignInRequestID string `json:"sign_in_request_id"`
			RequestID       string `json:"request_id"`
			Domain          string `json:"domain"`
			Site            string `json:"site"`
			SiteDomain      string `json:"site_domain"`
			Origin          string `json:"origin"`
			BotName         string `json:"bot_name"`
			AttentionCount  int    `json:"attention_count"`
		}
		if json.Unmarshal(dataBytes, &d) == nil {
			chID := d.ChallengeID
			if chID == "" {
				chID = d.SignInRequestID
			}
			if chID == "" {
				chID = d.RequestID
			}
			if chID == "" {
				chID = d.ID
			}
			if !s.claimMFAChallenge(env.AccountID, chID) {
				return
			}
			domain := d.Domain
			if domain == "" {
				domain = d.SiteDomain
			}
			if domain == "" {
				domain = d.Site
			}
			if domain == "" {
				domain = hostFromOrigin(d.Origin)
			}
			_, _ = s.HandleMFARequested(ctx, MFARequestedPayload{
				AccountID:      env.AccountID,
				ChallengeID:    chID,
				BotID:          env.BotID,
				BotName:        d.BotName,
				ConversationID: env.ConversationID,
				RunID:          env.RunID,
				SiteDomain:     domain,
				AttentionCount: d.AttentionCount,
			})
		}
	case TopicClientUpdateRequired:
		// Only dispatch account-scoped force-update events; per-426 versiongate
		// notifications carry no account_id and must NOT trigger a global push storm.
		var d struct {
			Platform            string `json:"platform"`
			MinSupportedVersion string `json:"min_supported_version"`
			UpdateURL           string `json:"update_url"`
			Message             string `json:"message"`
		}
		if json.Unmarshal(dataBytes, &d) == nil {
			_, _ = s.HandleForceUpdateRequired(ctx, ForceUpdatePayload{
				AccountID:           env.AccountID,
				TargetPlatform:      d.Platform,
				MinSupportedVersion: d.MinSupportedVersion,
				UpdateURL:           d.UpdateURL,
				Message:             d.Message,
			})
		}
	}
}

func (s *Service) claimMFAChallenge(accountID, challengeID string) bool {
	if strings.TrimSpace(challengeID) == "" {
		return true
	}
	key := accountID + ":" + challengeID
	now := nowUTC(s.clock)
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.mfaSeen == nil {
		s.mfaSeen = make(map[string]time.Time)
	}
	for k, seenAt := range s.mfaSeen {
		if now.Sub(seenAt) > 15*time.Minute {
			delete(s.mfaSeen, k)
		}
	}
	if _, dup := s.mfaSeen[key]; dup {
		return false
	}
	s.mfaSeen[key] = now
	return true
}

type fanOutSpec struct {
	accountID       string
	authObj         string
	authAct         string
	excludeDeviceID string
	targetPlatform  string
	title           string
	body            string
	category        string
	collapseKey     string
	idempotencyBase string
	data            map[string]string
	actions         []ports.PushAction
}

func (s *Service) fanOut(ctx context.Context, spec fanOutSpec) (DeliverySummary, error) {
	tenantCtx := ports.WithAccount(ctx, spec.accountID)
	var (
		summary      DeliverySummary
		cursor       string
		entitlements = make(map[string]bool)
	)

	for {
		page, err := s.tokens.List(tenantCtx, ports.ListOpts{Cursor: cursor, Limit: 200})
		if err != nil {
			return summary, fmt.Errorf("push service: list tokens: %w", err)
		}
		for _, tok := range page.Items {
			// Enforce human-attended endpoint filter + device exclusion + opt-out.
			meta := DeviceMeta{
				EndpointKind:         DefaultEndpointKindForPlatform(ports.PushPlatform(tok.Platform)),
				NotificationsEnabled: true,
				Platform:             ports.PushPlatform(tok.Platform),
			}
			if s.deviceLookup != nil {
				if resolved, ok, lookupErr := s.deviceLookup.LookupTokenDevice(tenantCtx, tok); lookupErr == nil && ok {
					meta = resolved
				}
			}

			if !meta.EndpointKind.IsHumanAttended() || meta.EndpointKind == EndpointKindCompanion {
				summary.SkippedCompanion++
				continue
			}
			if !meta.NotificationsEnabled {
				summary.SkippedDevice++
				continue
			}
			if spec.excludeDeviceID != "" && meta.DeviceID != "" && strings.EqualFold(meta.DeviceID, spec.excludeDeviceID) {
				summary.SkippedDevice++
				continue
			}
			if spec.targetPlatform != "" && !matchesTargetPlatform(spec.targetPlatform, meta.EndpointKind, ports.PushPlatform(tok.Platform)) {
				summary.SkippedDevice++
				continue
			}

			allowed, checked := entitlements[tok.UserID]
			if !checked {
				var authErr error
				allowed, authErr = s.isEntitled(tenantCtx, tok.UserID, spec.accountID, spec.authObj, spec.authAct)
				if authErr != nil {
					summary.Failed++
					continue
				}
				entitlements[tok.UserID] = allowed
			}
			if !allowed {
				summary.SkippedUnentitle++
				continue
			}

			summary.Attempted++
			msg := ports.PushMessage{
				AccountID:      spec.accountID,
				UserID:         tok.UserID,
				DeviceID:       meta.DeviceID,
				Platform:       ports.PushPlatform(tok.Platform),
				Token:          tok.Token,
				Title:          spec.title,
				Body:           spec.body,
				Category:       spec.category,
				CollapseKey:    spec.collapseKey,
				IdempotencyKey: spec.idempotencyBase + ":" + tok.ID,
				Data:           cloneStringMap(spec.data),
				Actions:        spec.actions,
			}

			_, sendErr := s.push.Send(tenantCtx, msg)
			if sendErr == nil {
				summary.Delivered++
				continue
			}
			if errors.Is(sendErr, ports.ErrPushTokenUnregistered) {
				if delErr := s.tokens.Delete(tenantCtx, tok.ID); delErr == nil || errors.Is(delErr, ports.ErrNotFound) {
					summary.PrunedTokens++
				} else {
					summary.Failed++
				}
				continue
			}
			summary.Failed++
		}

		if page.NextCursor == "" || len(page.Items) == 0 {
			break
		}
		cursor = page.NextCursor
	}

	s.logOutcome(tenantCtx, spec.accountID, "fanout_complete", spec.category, spec.targetPlatform, summary.Delivered)
	return summary, nil
}

// isEntitled fails CLOSED whenever no Casbin enforcer is configured or userID
// is empty, ensuring unentitled users never receive push notifications.
func (s *Service) isEntitled(ctx context.Context, userID, accountID, obj, act string) (bool, error) {
	if s.enforcer == nil {
		return false, nil
	}
	sub := strings.TrimSpace(userID)
	if sub == "" {
		return false, nil
	}
	if !strings.HasPrefix(sub, "user:") {
		sub = authzenforcer.SubjectForUser(sub)
	}
	return s.enforcer.EnforceDomain(ctx, sub, accountID, obj, act)
}

func (s *Service) logOutcome(ctx context.Context, accountID, outcome, category, platform string, delivered int) {
	if s.logger == nil {
		return
	}
	s.logger.LogAttrs(ctx, slog.LevelInfo, LogEvent,
		slog.String("account_id", accountID),
		slog.String("outcome", outcome),
		slog.String("category", category),
		slog.String("platform", platform),
		slog.Int("delivered", delivered),
	)
}

func matchesTargetPlatform(target string, kind EndpointKind, transport ports.PushPlatform) bool {
	if target == "" || target == "all" {
		return true
	}
	if strings.EqualFold(target, string(kind)) {
		return true
	}
	if strings.EqualFold(target, string(transport)) {
		return true
	}
	if target == "mobile" {
		return kind == EndpointKindIOS || kind == EndpointKindAndroid
	}
	if target == "desktop" {
		return kind == EndpointKindMacOS || kind == EndpointKindWindows
	}
	return false
}

func resolveAccountID(ctx context.Context, explicit string) (string, error) {
	if s := strings.TrimSpace(explicit); s != "" {
		return s, nil
	}
	return ports.RequireAccount(ctx)
}

func hostFromOrigin(raw string) string {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || u.Host == "" {
		return strings.TrimSpace(raw)
	}
	return u.Hostname()
}

func isHighPriority(msg ports.PushMessage) bool {
	switch strings.ToLower(msg.Data["priority"]) {
	case "high", "urgent":
		return true
	}
	switch msg.Category {
	case CategoryApprovalRequested, CategoryMFAQuickEntry, CategoryForceUpdate:
		return true
	default:
		return false
	}
}

func encodeActions(actions []ports.PushAction) []map[string]any {
	if len(actions) == 0 {
		return nil
	}
	out := make([]map[string]any, len(actions))
	for i, a := range actions {
		out[i] = map[string]any{
			"id":          a.ID,
			"label":       a.Label,
			"destructive": a.Destructive,
		}
	}
	return out
}

func cloneStringMap(in map[string]string) map[string]string {
	if len(in) == 0 {
		return nil
	}
	out := make(map[string]string, len(in))
	for k, v := range in {
		out[k] = v
	}
	return out
}

func hashToken(token string) string {
	sum := sha256.Sum256([]byte(token))
	return hex.EncodeToString(sum[:12])
}

func deterministicReceiptID(prefix string, msg ports.PushMessage) string {
	h := sha256.Sum256([]byte(prefix + "|" + msg.AccountID + "|" + msg.IdempotencyKey + "|" + hashToken(msg.Token)))
	return prefix + "-" + hex.EncodeToString(h[:8])
}

func nowUTC(clk ports.Clock) time.Time {
	if clk != nil {
		return clk.Now().UTC()
	}
	return time.Now().UTC()
}
