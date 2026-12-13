package companion

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"
	"unicode"

	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/codes"
	"go.opentelemetry.io/otel/trace"

	"github.com/hugo-ai/hugo/api/gen"
	"github.com/hugo-ai/hugo/internal/auth/devices"
	"github.com/hugo-ai/hugo/internal/bot/app"
	"github.com/hugo-ai/hugo/internal/buildinfo"
	storedevices "github.com/hugo-ai/hugo/internal/store/devices"
	"github.com/hugo-ai/hugo/internal/telemetry"
	tunnelclient "github.com/hugo-ai/hugo/internal/tunnel/client"
	"github.com/hugo-ai/hugo/pkg/ports"
)

const (
	// EnvCompanionLink carries the one-time enrollment link minted at companion
	// creation (docs/spec/CONFIG-KEYS.md, images/computer/start.sh).
	// It is a secret and MUST NEVER be logged or echoed in errors.
	EnvCompanionLink = "HUGO_COMPANION_LINK"

	// EnvCompanionPrivateKey optionally carries the Ed25519 private key paired
	// with a pre-created device link when HUGO_COMPANION_LINK is an opaque code
	// or URL without a private_key query parameter. It is a secret and MUST NEVER
	// be logged or echoed in errors.
	EnvCompanionPrivateKey = "HUGO_COMPANION_PRIVATE_KEY"

	// EnvHugoEnv carries the runtime deployment environment (e.g. local, prod).
	EnvHugoEnv = "HUGO_ENV"

	// EnvComputerID carries the companion computer identifier set at create.
	EnvComputerID = "HUGO_COMPUTER_ID"

	// EnvCompanionName optionally overrides the companion device display name.
	EnvCompanionName = "HUGO_COMPANION_NAME"

	// EnvDeviceKind optionally forces companion mode when set to "companion".
	EnvDeviceKind = "HUGO_DEVICE_KIND"

	// EnvCloudURL is the primary cloud API base URL environment variable.
	EnvCloudURL = "HUGO_CLOUD_URL"

	// EnvAPIURL is an alternate cloud API base URL environment variable.
	EnvAPIURL = "HUGO_API_URL"

	// EnvAPIBaseURL is an alternate cloud API base URL environment variable.
	EnvAPIBaseURL = "HUGO_API_BASE_URL"

	// EnvTunnelURL optionally sets the explicit WebSocket tunnel URL.
	EnvTunnelURL = "HUGO_TUNNEL_URL"

	// DeviceKind is the mandatory devices.kind registered by companion hugod.
	DeviceKind = storedevices.DeviceKindCompanion

	// DefaultPollPath is the OpenAPI path for completing a device link.
	DefaultPollPath = "/api/v1/devices/link/poll"

	// DefaultDeviceName is used when no companion name or computer ID is set.
	DefaultDeviceName = "HUGO Companion"

	// DefaultLinkPollInterval is the default delay between pending link polls.
	DefaultLinkPollInterval = 1 * time.Second

	// DefaultLinkPollTimeout bounds first-boot headless companion linking.
	DefaultLinkPollTimeout = 30 * time.Second

	// DefaultLinkHTTPTimeout bounds a single link HTTP request.
	DefaultLinkHTTPTimeout = 10 * time.Second

	maxCompanionLinkBytes = 16 * 1024
	maxLinkRespBytes      = 256 * 1024
	maxDeviceNameLen      = 120
)

var (
	// ErrNotConfigured indicates neither an existing linked companion identity
	// nor a redeemable companion link configuration is present.
	ErrNotConfigured = errors.New("companion: link not configured")

	// ErrCloudURLNotConfigured indicates HUGO_COMPANION_LINK is an opaque code
	// with no cloud URL configured yet; it wraps ErrNotConfigured so companion
	// startup defers linking cleanly without crashing hugod.
	ErrCloudURLNotConfigured = fmt.Errorf("%w: cloud URL is not configured", ErrNotConfigured)

	// ErrInvalidCompanionLink indicates HUGO_COMPANION_LINK is empty or malformed.
	// Errors wrapping this sentinel MUST NEVER echo the raw link value.
	ErrInvalidCompanionLink = fmt.Errorf("%w: invalid companion link", ports.ErrInvalidInput)

	// ErrMissingPrivateKey indicates a companion link cannot be polled against
	// internal/auth/devices because no bound Ed25519 private key was supplied
	// in the bundle, URL, HUGO_COMPANION_PRIVATE_KEY, or pre-existing Secrets.
	ErrMissingPrivateKey = fmt.Errorf("%w: bound Ed25519 private_key is required", ErrInvalidCompanionLink)

	// ErrLinkRejected indicates hugo-cloud rejected the one-time link code
	// (expired, already consumed, or unauthorized).
	ErrLinkRejected = errors.New("companion: link rejected by cloud")

	// ErrLinkPendingTimeout indicates the cloud link remained pending past timeout.
	ErrLinkPendingTimeout = errors.New("companion: link timed out while pending")

	// ErrKindMismatch indicates a device record or cloud registration has a kind
	// other than "companion".
	ErrKindMismatch = errors.New("companion: registered device kind mismatch")
)

// LinkSpec holds the parsed components of HUGO_COMPANION_LINK.
// DeviceCode and PrivateKey are sensitive and redacted by String/GoString.
type LinkSpec struct {
	DeviceCode string
	CloudURL   string
	TunnelURL  string
	ServerName string
	ComputerID string
	Name       string
	PrivateKey ed25519.PrivateKey
}

// String redacts LinkSpec so accidental formatting never logs credentials.
func (LinkSpec) String() string { return "[REDACTED]" }

// GoString redacts LinkSpec so accidental %#v formatting never logs credentials.
func (LinkSpec) GoString() string { return "companion.LinkSpec{[REDACTED]}" }

// companionDeviceFile extends tunnelclient.DeviceFile with non-secret companion
// metadata persisted at <DataDir>/device.json (0600). Extra JSON fields are
// ignored cleanly by tunnelclient.Wire while allowing companion mode detection
// across daemon restarts.
type companionDeviceFile struct {
	DeviceID   string `json:"device_id"`
	AccountID  string `json:"account_id,omitempty"`
	CloudURL   string `json:"cloud_url"`
	TunnelURL  string `json:"tunnel_url,omitempty"`
	ServerName string `json:"server_name,omitempty"`
	Kind       string `json:"kind"`
	Name       string `json:"name,omitempty"`
	ComputerID string `json:"computer_id,omitempty"`
}

// LinkExchanger submits a device-link poll request to hugo-cloud using the
// generated OpenAPI request and response types.
type LinkExchanger interface {
	Exchange(ctx context.Context, req gen.PollDeviceLinkJSONRequestBody) (gen.DeviceLinkPollResponse, error)
}

// LinkExchangerFunc adapts a function to LinkExchanger.
type LinkExchangerFunc func(ctx context.Context, req gen.PollDeviceLinkJSONRequestBody) (gen.DeviceLinkPollResponse, error)

// Exchange invokes f(ctx, req).
func (f LinkExchangerFunc) Exchange(ctx context.Context, req gen.PollDeviceLinkJSONRequestBody) (gen.DeviceLinkPollResponse, error) {
	if f == nil {
		return gen.DeviceLinkPollResponse{}, fmt.Errorf("%w: link exchanger must not be nil", ports.ErrInvalidInput)
	}
	return f(ctx, req)
}

// HTTPLinkExchanger posts generated PollDeviceLinkJSONRequestBody payloads to
// hugo-cloud's POST /api/v1/devices/link/poll endpoint without ever logging or
// echoing the raw link code or returned credential.
type HTTPLinkExchanger struct {
	endpoint string
	client   *http.Client
}

type linkRateLimitError struct {
	retryAfter time.Duration
	code       string
}

func (e *linkRateLimitError) Error() string {
	if e == nil {
		return "companion: link poll rate limited"
	}
	if e.code != "" {
		return fmt.Sprintf("companion: link poll rate limited: status=429 code=%s", e.code)
	}
	return "companion: link poll rate limited: status=429"
}

// NewHTTPLinkExchanger constructs an HTTPLinkExchanger targeting cloudURL.
// When httpClient is nil, it uses a local-dev-aware HTTP client that trusts
// Caddy's internal CA on *.localtest.me outside production environments while
// enforcing strict system root verification in production and for remote hosts.
func NewHTTPLinkExchanger(cloudURL string, httpClient *http.Client) (*HTTPLinkExchanger, error) {
	return NewHTTPLinkExchangerWithEnv(cloudURL, os.Getenv(EnvHugoEnv), httpClient)
}

// NewHTTPLinkExchangerWithEnv constructs an HTTPLinkExchanger targeting
// cloudURL with an explicit deployment environment name (e.g. "local", "prod").
func NewHTTPLinkExchangerWithEnv(cloudURL, env string, httpClient *http.Client) (*HTTPLinkExchanger, error) {
	endpoint, err := buildLinkPollURL(cloudURL)
	if err != nil {
		return nil, err
	}
	client := httpClient
	if client == nil {
		client = newLocalAwareHTTPClient(endpoint, env, DefaultLinkHTTPTimeout)
	}
	return &HTTPLinkExchanger{
		endpoint: endpoint,
		client:   client,
	}, nil
}

// Exchange performs one POST /api/v1/devices/link/poll call.
func (e *HTTPLinkExchanger) Exchange(ctx context.Context, req gen.PollDeviceLinkJSONRequestBody) (gen.DeviceLinkPollResponse, error) {
	if e == nil || e.endpoint == "" {
		return gen.DeviceLinkPollResponse{}, fmt.Errorf("%w: link exchanger endpoint is empty", ports.ErrInvalidInput)
	}
	if ctx == nil {
		ctx = context.Background()
	}

	rawCode, _ := req["device_code"].(string)
	bodyBytes, err := json.Marshal(req)
	if err != nil {
		return gen.DeviceLinkPollResponse{}, errors.New("companion: encode link poll request failed")
	}

	httpReq, err := http.NewRequestWithContext(ctx, http.MethodPost, e.endpoint, bytes.NewReader(bodyBytes))
	if err != nil {
		return gen.DeviceLinkPollResponse{}, errors.New("companion: build link poll HTTP request failed")
	}
	httpReq.Header.Set("Content-Type", "application/json")
	httpReq.Header.Set("Accept", "application/json")
	// Derive a non-reversible idempotency key from the one-time code so the raw
	// code never appears in request headers or proxy logs.
	if rawCode != "" {
		sum := sha256.Sum256([]byte("hugo-companion-link-v1:" + rawCode))
		httpReq.Header.Set("Idempotency-Key", "comp-link-"+hex.EncodeToString(sum[:16]))
	}

	resp, err := e.client.Do(httpReq)
	if err != nil {
		return gen.DeviceLinkPollResponse{}, fmt.Errorf("companion: link poll transport failed: %w", scrubSensitiveError(err, rawCode, ""))
	}
	defer func() { _ = resp.Body.Close() }()

	respBytes, err := io.ReadAll(io.LimitReader(resp.Body, maxLinkRespBytes+1))
	if err != nil {
		return gen.DeviceLinkPollResponse{}, errors.New("companion: read link poll response failed")
	}
	if len(respBytes) > maxLinkRespBytes {
		return gen.DeviceLinkPollResponse{}, errors.New("companion: link poll response exceeds size limit")
	}

	switch resp.StatusCode {
	case http.StatusOK:
		var out gen.DeviceLinkPollResponse
		if err := json.Unmarshal(respBytes, &out); err != nil {
			return gen.DeviceLinkPollResponse{}, errors.New("companion: decode link poll response failed")
		}
		return out, nil
	case http.StatusTooManyRequests:
		return gen.DeviceLinkPollResponse{}, &linkRateLimitError{
			retryAfter: parseRetryAfter(resp.Header.Get("Retry-After"), time.Now()),
			code:       extractProblemCode(respBytes),
		}
	case http.StatusUnauthorized, http.StatusForbidden, http.StatusNotFound, http.StatusConflict, http.StatusGone:
		code := extractProblemCode(respBytes)
		if code != "" {
			return gen.DeviceLinkPollResponse{}, fmt.Errorf("%w: status=%d code=%s", ErrLinkRejected, resp.StatusCode, code)
		}
		return gen.DeviceLinkPollResponse{}, fmt.Errorf("%w: status=%d", ErrLinkRejected, resp.StatusCode)
	default:
		code := extractProblemCode(respBytes)
		if code != "" {
			return gen.DeviceLinkPollResponse{}, fmt.Errorf("companion: link poll failed: status=%d code=%s", resp.StatusCode, code)
		}
		return gen.DeviceLinkPollResponse{}, fmt.Errorf("companion: link poll failed: status=%d", resp.StatusCode)
	}
}

// LinkConfig configures headless first-boot companion device enrollment.
type LinkConfig struct {
	// DataDir is the daemon data directory where device.json is written (0600).
	DataDir string

	// Secrets stores keychain:hugod/device_private_key and keychain:hugod/device_credential.
	// Required.
	Secrets ports.Secrets

	// Devices optionally records the newly enrolled companion device in hugod's
	// local SQLite devices table.
	Devices ports.DeviceRepo[app.DeviceRecord]

	// Exchanger optionally overrides the HTTP client used to complete device linking.
	Exchanger LinkExchanger

	// HTTPClient optionally overrides the http.Client used when constructing
	// HTTPLinkExchanger from CloudURL.
	HTTPClient *http.Client

	// CloudURL supplies a fallback hugo-cloud API base URL when HUGO_COMPANION_LINK
	// is a plain one-time code rather than a URL or JSON bundle.
	CloudURL string

	// Env carries the deployment environment name (e.g. "local", "prod") used to
	// decide whether *.localtest.me dev TLS roots are trusted. Defaults to HUGO_ENV.
	Env string

	// TunnelURL optionally overrides the WebSocket tunnel URL stored in device.json.
	TunnelURL string

	// ServerName optionally overrides the expected tunnel server_name stored in device.json.
	ServerName string

	// ComputerID optionally overrides HUGO_COMPUTER_ID.
	ComputerID string

	// DeviceName optionally overrides the companion device display name.
	DeviceName string

	// Version optionally overrides buildinfo.FullVersion() in tests.
	Version string

	// PollInterval controls the delay between pending link poll attempts.
	// Defaults to DefaultLinkPollInterval (1s).
	PollInterval time.Duration

	// PollTimeout bounds total wait time while status == pending.
	// Defaults to DefaultLinkPollTimeout (30s).
	PollTimeout time.Duration

	// Clock supplies timestamps (defaults to ports.RealClock{}).
	Clock ports.Clock

	// Telemetry provides OTel tracing and structured logging.
	Telemetry *telemetry.Providers

	// Logger optionally overrides Telemetry.Logger for ha.ha_companion logs.
	Logger *slog.Logger

	// Getenv optionally overrides os.Getenv for reading HUGO_COMPANION_LINK and
	// related environment variables in tests.
	Getenv func(string) string

	// Unsetenv optionally overrides clearing HUGO_COMPANION_LINK after enrollment.
	// When Getenv is nil, defaults to os.Unsetenv; when Getenv is custom and
	// Unsetenv is nil, process env is not mutated.
	Unsetenv func(string) error

	// Sleep optionally overrides timer waits between pending polls in tests.
	Sleep func(ctx context.Context, d time.Duration) error
}

// LinkResult reports the non-secret outcome of first-boot companion linking.
// Device credentials and private keys are stored exclusively in ports.Secrets
// and never returned in LinkResult.
type LinkResult struct {
	AlreadyLinked bool
	DeviceID      string
	AccountID     string
	AccountSlug   string
	Kind          string
	Name          string
	CloudURL      string
	TunnelURL     string
	ServerName    string
	ComputerID    string
	LinkedAt      time.Time
}

// Linker performs idempotent, headless first-boot companion enrollment using
// HUGO_COMPANION_LINK, registering the companion with kind="companion".
type Linker struct {
	cfg      LinkConfig
	clock    ports.Clock
	logger   *slog.Logger
	tracer   trace.Tracer
	getenv   func(string) string
	unsetenv func(string) error
	sleep    func(ctx context.Context, d time.Duration) error
}

// NewLinker validates cfg and constructs a companion Linker.
func NewLinker(cfg LinkConfig) (*Linker, error) {
	if cfg.Secrets == nil {
		return nil, fmt.Errorf("%w: companion linker requires ports.Secrets", ports.ErrInvalidInput)
	}
	clock := cfg.Clock
	if clock == nil {
		clock = ports.RealClock{}
	}
	if cfg.PollInterval <= 0 {
		cfg.PollInterval = DefaultLinkPollInterval
	}
	if cfg.PollTimeout <= 0 {
		cfg.PollTimeout = DefaultLinkPollTimeout
	}
	getenv := cfg.Getenv
	unsetenv := cfg.Unsetenv
	if getenv == nil {
		getenv = os.Getenv
		if unsetenv == nil {
			unsetenv = os.Unsetenv
		}
	}
	sleep := cfg.Sleep
	if sleep == nil {
		sleep = sleepWithContext
	}
	return &Linker{
		cfg:      cfg,
		clock:    clock,
		logger:   normalizeLogger(cfg.Logger, cfg.Telemetry),
		tracer:   normalizeTracer(nil, cfg.Telemetry),
		getenv:   getenv,
		unsetenv: unsetenv,
		sleep:    sleep,
	}, nil
}

// ParseLinkSpec parses HUGO_COMPANION_LINK into a LinkSpec without ever
// exposing the raw input in returned error messages.
//
// Supported formats:
//  1. JSON object or base64url/base64-encoded JSON object carrying `device_code`
//     (or `code` / `link_code`), plus optional `cloud_url`, `tunnel_url`,
//     `server_name`, `computer_id`, `name`, and `private_key`.
//  2. HTTP(S) URL carrying a `code`, `device_code`, `link_code`, or `token`
//     query parameter (and optional `computer_id`, `name`, `tunnel_url`,
//     `server_name`). Userinfo, query, and fragment are stripped from CloudURL.
//  3. Plain opaque one-time link code (no whitespace or control characters).
func ParseLinkSpec(raw string) (LinkSpec, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" || len(trimmed) > maxCompanionLinkBytes {
		return LinkSpec{}, ErrInvalidCompanionLink
	}
	for _, r := range trimmed {
		if unicode.IsControl(r) && r != '\n' && r != '\r' && r != '\t' {
			return LinkSpec{}, ErrInvalidCompanionLink
		}
	}

	// Format 1a: raw JSON object.
	if strings.HasPrefix(trimmed, "{") {
		return parseLinkSpecJSON([]byte(trimmed))
	}

	// Format 2: http(s) URL with code query parameter.
	low := strings.ToLower(trimmed)
	if strings.HasPrefix(low, "https://") || strings.HasPrefix(low, "http://") {
		return parseLinkSpecURL(trimmed)
	}

	// Format 1b: base64url or standard base64 encoded JSON bundle.
	if decoded, ok := tryDecodeBase64JSON(trimmed); ok {
		return parseLinkSpecJSON(decoded)
	}

	// Format 3: plain opaque one-time link code.
	for _, r := range trimmed {
		if unicode.IsSpace(r) || unicode.IsControl(r) {
			return LinkSpec{}, ErrInvalidCompanionLink
		}
	}
	return LinkSpec{DeviceCode: trimmed}, nil
}

type linkBundleJSON struct {
	DeviceCode string `json:"device_code"`
	Code       string `json:"code"`
	LinkCode   string `json:"link_code"`
	CloudURL   string `json:"cloud_url"`
	APIURL     string `json:"api_url"`
	TunnelURL  string `json:"tunnel_url"`
	ServerName string `json:"server_name"`
	ComputerID string `json:"computer_id"`
	Name       string `json:"name"`
	PrivateKey string `json:"private_key"`
}

func parseLinkSpecJSON(data []byte) (LinkSpec, error) {
	var b linkBundleJSON
	if err := json.Unmarshal(data, &b); err != nil {
		return LinkSpec{}, ErrInvalidCompanionLink
	}
	code := firstNonEmpty(b.DeviceCode, b.Code, b.LinkCode)
	if code == "" || containsSpaceOrControl(code) {
		return LinkSpec{}, ErrInvalidCompanionLink
	}
	spec := LinkSpec{
		DeviceCode: code,
		CloudURL:   sanitizeBaseURL(firstNonEmpty(b.CloudURL, b.APIURL)),
		TunnelURL:  sanitizeBaseURL(b.TunnelURL),
		ServerName: strings.TrimSpace(b.ServerName),
		ComputerID: strings.TrimSpace(b.ComputerID),
		Name:       strings.TrimSpace(b.Name),
	}
	if strings.TrimSpace(b.PrivateKey) != "" {
		priv, err := tunnelclient.ParsePrivateKey(b.PrivateKey)
		if err != nil {
			return LinkSpec{}, ErrInvalidCompanionLink
		}
		spec.PrivateKey = priv
	}
	return spec, nil
}

func parseLinkSpecURL(raw string) (LinkSpec, error) {
	u, err := url.Parse(raw)
	if err != nil || strings.TrimSpace(u.Host) == "" {
		return LinkSpec{}, ErrInvalidCompanionLink
	}
	q := u.Query()
	code := firstNonEmpty(q.Get("device_code"), q.Get("code"), q.Get("link_code"), q.Get("token"))
	if code == "" || containsSpaceOrControl(code) {
		return LinkSpec{}, ErrInvalidCompanionLink
	}
	var priv ed25519.PrivateKey
	if rawPriv := strings.TrimSpace(firstNonEmpty(q.Get("private_key"), q.Get("key"))); rawPriv != "" {
		parsedPriv, parseErr := tunnelclient.ParsePrivateKey(rawPriv)
		if parseErr != nil {
			return LinkSpec{}, ErrInvalidCompanionLink
		}
		priv = parsedPriv
	}
	// Strip secrets/credentials (userinfo, query, fragment) before deriving base CloudURL.
	base := &url.URL{
		Scheme: strings.ToLower(u.Scheme),
		Host:   u.Host,
	}
	return LinkSpec{
		DeviceCode: code,
		CloudURL:   base.String(),
		TunnelURL:  sanitizeBaseURL(q.Get("tunnel_url")),
		ServerName: strings.TrimSpace(q.Get("server_name")),
		ComputerID: strings.TrimSpace(q.Get("computer_id")),
		Name:       strings.TrimSpace(q.Get("name")),
		PrivateKey: priv,
	}, nil
}

func tryDecodeBase64JSON(s string) ([]byte, bool) {
	if containsSpaceOrControl(s) || len(s) < 8 {
		return nil, false
	}
	for _, enc := range []*base64.Encoding{
		base64.RawURLEncoding,
		base64.URLEncoding,
		base64.RawStdEncoding,
		base64.StdEncoding,
	} {
		decoded, err := enc.DecodeString(s)
		if err != nil {
			continue
		}
		trimmed := bytes.TrimSpace(decoded)
		if len(trimmed) > 2 && trimmed[0] == '{' && trimmed[len(trimmed)-1] == '}' && json.Valid(trimmed) {
			return trimmed, true
		}
	}
	return nil, false
}

// LinkIfNeeded checks whether the companion device is already enrolled and, if
// not, consumes the one-time HUGO_COMPANION_LINK environment variable to
// register this device with kind="companion", persist its Ed25519 key and
// device credential in ports.Secrets, and write device.json (0600).
//
// On restarts after first boot, LinkIfNeeded returns AlreadyLinked=true without
// re-calling the cloud link endpoint even if HUGO_COMPANION_LINK still exists
// in the container environment.
func (l *Linker) LinkIfNeeded(ctx context.Context) (LinkResult, error) {
	if l == nil || l.cfg.Secrets == nil {
		return LinkResult{}, fmt.Errorf("%w: companion linker is not initialized", ports.ErrInvalidInput)
	}
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return LinkResult{}, err
	}

	ctx, span := l.tracer.Start(ctx, "companion.link",
		trace.WithAttributes(attribute.String("device.kind", DeviceKind)),
	)
	defer span.End()

	// Check idempotent already-linked state first so container restarts never
	// fail trying to reuse a consumed one-time HUGO_COMPANION_LINK.
	existing, ok, existingErr := l.loadExistingLink(ctx)
	if existingErr != nil {
		span.RecordError(existingErr)
		span.SetStatus(codes.Error, "existing_kind_mismatch")
		l.logger.ErrorContext(ctx, LogEvent,
			slog.String("account_id", ""),
			slog.String("bot_id", ""),
			slog.String("run_id", ""),
			slog.String("outcome", "kind_mismatch"),
			slog.String("op", "link"),
			slog.String("device_kind", DeviceKind),
		)
		return LinkResult{}, existingErr
	}
	if ok {
		l.clearEnvLink()
		span.SetStatus(codes.Ok, "already_linked")
		l.logger.InfoContext(ctx, LogEvent,
			slog.String("account_id", existing.AccountID),
			slog.String("bot_id", ""),
			slog.String("run_id", ""),
			slog.String("outcome", "already_linked"),
			slog.String("op", "link"),
			slog.String("device_id", existing.DeviceID),
			slog.String("device_kind", existing.Kind),
		)
		return existing, nil
	}

	rawLink := strings.TrimSpace(l.getenv(EnvCompanionLink))
	if rawLink == "" {
		span.SetStatus(codes.Ok, "not_configured")
		return LinkResult{}, ErrNotConfigured
	}

	spec, err := ParseLinkSpec(rawLink)
	if err != nil {
		span.RecordError(err)
		span.SetStatus(codes.Error, "invalid_link")
		l.logger.ErrorContext(ctx, LogEvent,
			slog.String("account_id", ""),
			slog.String("bot_id", ""),
			slog.String("run_id", ""),
			slog.String("outcome", "invalid_link"),
			slog.String("op", "link"),
			slog.String("device_kind", DeviceKind),
		)
		return LinkResult{}, err
	}

	computerID := firstNonEmpty(l.cfg.ComputerID, spec.ComputerID, l.getenv(EnvComputerID))
	deviceName := resolveCompanionName(l.cfg.DeviceName, spec.Name, l.getenv(EnvCompanionName), computerID)
	version := firstNonEmpty(l.cfg.Version, buildinfo.FullVersion())
	envName := firstNonEmpty(l.cfg.Env, l.getenv(EnvHugoEnv))

	cloudURL := firstNonEmpty(
		spec.CloudURL,
		l.cfg.CloudURL,
		sanitizeBaseURL(l.getenv(EnvCloudURL)),
		sanitizeBaseURL(l.getenv(EnvAPIURL)),
		sanitizeBaseURL(l.getenv(EnvAPIBaseURL)),
		deriveCloudBaseFromTunnelURL(firstNonEmpty(spec.TunnelURL, l.cfg.TunnelURL, l.getenv(EnvTunnelURL))),
	)

	exchanger := l.cfg.Exchanger
	if exchanger == nil {
		if cloudURL == "" {
			// An opaque HUGO_COMPANION_LINK without a cloud URL (for example in
			// container smoke/healthcheck runs where HUGO_CLOUD_URL is unset)
			// defers linking cleanly at INFO level without crashing hugod or
			// leaking the link token.
			l.clearEnvLink()
			span.SetStatus(codes.Ok, "deferred_no_cloud_url")
			l.logger.InfoContext(ctx, LogEvent,
				slog.String("account_id", ""),
				slog.String("bot_id", ""),
				slog.String("run_id", ""),
				slog.String("outcome", "deferred_no_cloud_url"),
				slog.String("op", "link"),
				slog.String("device_kind", DeviceKind),
			)
			return LinkResult{}, ErrCloudURLNotConfigured
		}
		var exErr error
		exchanger, exErr = NewHTTPLinkExchangerWithEnv(cloudURL, envName, l.cfg.HTTPClient)
		if exErr != nil {
			span.RecordError(exErr)
			span.SetStatus(codes.Error, "invalid_cloud_url")
			return LinkResult{}, exErr
		}
	}

	// Resolve the bound Ed25519 private key matching device_links.public_key on
	// hugo-cloud. PollDeviceLink verifies the signature against the public key
	// stored when the link was created, so a freshly generated random keypair
	// can never succeed and must fail closed instead.
	priv, keyErr := l.resolveBoundPrivateKey(ctx, spec.PrivateKey)
	if keyErr != nil {
		span.RecordError(keyErr)
		span.SetStatus(codes.Error, "missing_private_key")
		l.logger.InfoContext(ctx, LogEvent,
			slog.String("account_id", ""),
			slog.String("bot_id", ""),
			slog.String("run_id", ""),
			slog.String("outcome", "missing_private_key"),
			slog.String("op", "link"),
			slog.String("device_kind", DeviceKind),
		)
		return LinkResult{}, keyErr
	}
	pub := priv.Public().(ed25519.PublicKey)

	proof, err := devices.SignPollProof(priv, spec.DeviceCode)
	if err != nil {
		span.RecordError(err)
		span.SetStatus(codes.Error, "sign_proof_failed")
		return LinkResult{}, errors.New("companion: sign link proof failed")
	}

	pollBody := gen.PollDeviceLinkJSONRequestBody{
		"device_code": spec.DeviceCode,
		"public_key":  base64.StdEncoding.EncodeToString(pub),
		"signature":   proof,
		"kind":        DeviceKind,
		"name":        deviceName,
		"version":     version,
	}
	if computerID != "" {
		pollBody["computer_id"] = computerID
	}

	resp, err := l.pollUntilLinked(ctx, exchanger, pollBody, spec.DeviceCode)
	if err != nil {
		outcome := "link_failed"
		if errors.Is(err, ErrLinkRejected) {
			outcome = "link_rejected"
		} else if errors.Is(err, ErrLinkPendingTimeout) {
			outcome = "link_timeout"
		}
		span.RecordError(err)
		span.SetStatus(codes.Error, outcome)
		l.logger.ErrorContext(ctx, LogEvent,
			slog.String("account_id", ""),
			slog.String("bot_id", ""),
			slog.String("run_id", ""),
			slog.String("outcome", outcome),
			slog.String("op", "link"),
			slog.String("device_kind", DeviceKind),
		)
		return LinkResult{}, err
	}

	deviceID := strings.TrimSpace(derefStr(resp.DeviceId))
	accountID := strings.TrimSpace(derefStr(resp.AccountId))
	accountSlug := strings.TrimSpace(derefStr(resp.AccountSlug))
	credential := strings.TrimSpace(derefStr(resp.Credential))

	if deviceID == "" || credential == "" {
		err := fmt.Errorf("%w: cloud link response missing device_id or credential", ErrLinkRejected)
		span.RecordError(err)
		span.SetStatus(codes.Error, "invalid_response")
		return LinkResult{}, err
	}
	if resp.Device != nil {
		if respKind := strings.TrimSpace(derefStr(resp.Device.Kind)); respKind != "" {
			if _, okKind := normalizeCompanionDeviceKind(respKind); !okKind {
				err := fmt.Errorf("%w: expected %q, got %q", ErrKindMismatch, DeviceKind, respKind)
				span.RecordError(err)
				span.SetStatus(codes.Error, "kind_mismatch")
				l.logger.ErrorContext(ctx, LogEvent,
					slog.String("account_id", accountID),
					slog.String("bot_id", ""),
					slog.String("run_id", ""),
					slog.String("outcome", "kind_mismatch"),
					slog.String("op", "link"),
					slog.String("device_id", deviceID),
					slog.String("device_kind", respKind),
				)
				return LinkResult{}, err
			}
		}
		if respName := strings.TrimSpace(derefStr(resp.Device.Name)); respName != "" {
			deviceName = respName
		}
	}

	privPEM, err := encodeEd25519PrivateKeyPEM(priv)
	if err != nil {
		span.RecordError(err)
		span.SetStatus(codes.Error, "encode_key_failed")
		return LinkResult{}, fmt.Errorf("companion: encode device private key: %w", err)
	}

	// Persist secrets first so device.json never points at missing credentials.
	if err := l.cfg.Secrets.Put(ctx, tunnelclient.DevicePrivateKeySecretRef, privPEM); err != nil {
		span.RecordError(err)
		span.SetStatus(codes.Error, "persist_key_failed")
		return LinkResult{}, fmt.Errorf("companion: persist device private key: %w", scrubSensitiveError(err, spec.DeviceCode, credential))
	}
	if err := l.cfg.Secrets.Put(ctx, tunnelclient.DeviceCredentialSecretRef, credential); err != nil {
		span.RecordError(err)
		span.SetStatus(codes.Error, "persist_credential_failed")
		return LinkResult{}, fmt.Errorf("companion: persist device credential: %w", scrubSensitiveError(err, spec.DeviceCode, credential))
	}

	tunnelURL := firstNonEmpty(spec.TunnelURL, l.cfg.TunnelURL, sanitizeBaseURL(l.getenv(EnvTunnelURL)))
	serverName := firstNonEmpty(spec.ServerName, l.cfg.ServerName)
	if cloudURL == "" && tunnelURL != "" {
		cloudURL = deriveCloudBaseFromTunnelURL(tunnelURL)
	}

	meta := companionDeviceFile{
		DeviceID:   deviceID,
		AccountID:  accountID,
		CloudURL:   cloudURL,
		TunnelURL:  tunnelURL,
		ServerName: serverName,
		Kind:       DeviceKind,
		Name:       deviceName,
		ComputerID: computerID,
	}
	if strings.TrimSpace(l.cfg.DataDir) != "" {
		if err := writeCompanionDeviceFile(l.cfg.DataDir, meta); err != nil {
			span.RecordError(err)
			span.SetStatus(codes.Error, "persist_device_file_failed")
			return LinkResult{}, fmt.Errorf("companion: write %s: %w", tunnelclient.DeviceConfigFile, err)
		}
	}

	now := l.clock.Now().UTC()
	if l.cfg.Devices != nil && accountID != "" {
		devRec := app.DeviceRecord{
			ID:        deviceID,
			AccountID: accountID,
			Name:      deviceName,
			Kind:      DeviceKind,
			PublicKey: append([]byte(nil), pub...),
			Version:   version,
			CreatedAt: now,
		}
		if err := l.cfg.Devices.Put(ports.WithAccount(ctx, accountID), devRec); err != nil {
			span.RecordError(err)
			span.SetStatus(codes.Error, "persist_device_row_failed")
			return LinkResult{}, fmt.Errorf("companion: persist local device record: %w", err)
		}
	}

	// Scrub HUGO_COMPANION_LINK from process env so child processes never inherit it.
	l.clearEnvLink()

	span.SetStatus(codes.Ok, "linked")
	l.logger.InfoContext(ctx, LogEvent,
		slog.String("account_id", accountID),
		slog.String("bot_id", ""),
		slog.String("run_id", ""),
		slog.String("outcome", "linked"),
		slog.String("op", "link"),
		slog.String("device_id", deviceID),
		slog.String("device_kind", DeviceKind),
	)

	return LinkResult{
		AlreadyLinked: false,
		DeviceID:      deviceID,
		AccountID:     accountID,
		AccountSlug:   accountSlug,
		Kind:          DeviceKind,
		Name:          deviceName,
		CloudURL:      cloudURL,
		TunnelURL:     tunnelURL,
		ServerName:    serverName,
		ComputerID:    computerID,
		LinkedAt:      now,
	}, nil
}

func (l *Linker) pollUntilLinked(
	ctx context.Context,
	exchanger LinkExchanger,
	req gen.PollDeviceLinkJSONRequestBody,
	rawCode string,
) (gen.DeviceLinkPollResponse, error) {
	deadline := l.clock.Now().Add(l.cfg.PollTimeout)
	for {
		if err := ctx.Err(); err != nil {
			return gen.DeviceLinkPollResponse{}, err
		}
		resp, err := exchanger.Exchange(ctx, req)
		if err != nil {
			var rlErr *linkRateLimitError
			if errors.As(err, &rlErr) {
				if !l.clock.Now().Before(deadline) {
					return gen.DeviceLinkPollResponse{}, ErrLinkPendingTimeout
				}
				wait := l.cfg.PollInterval
				if rlErr.retryAfter > wait {
					wait = rlErr.retryAfter
				}
				remaining := deadline.Sub(l.clock.Now())
				if remaining <= 0 {
					return gen.DeviceLinkPollResponse{}, ErrLinkPendingTimeout
				}
				if wait > remaining {
					wait = remaining
				}
				if sleepErr := l.sleep(ctx, wait); sleepErr != nil {
					return gen.DeviceLinkPollResponse{}, sleepErr
				}
				continue
			}
			return gen.DeviceLinkPollResponse{}, scrubSensitiveError(err, rawCode, "")
		}
		switch resp.Status {
		case gen.DeviceLinkPollResponseStatusLinked:
			return resp, nil
		case gen.DeviceLinkPollResponseStatusPending:
			if !l.clock.Now().Before(deadline) {
				return gen.DeviceLinkPollResponse{}, ErrLinkPendingTimeout
			}
			wait := l.cfg.PollInterval
			if resp.IntervalSeconds != nil && *resp.IntervalSeconds > 0 {
				suggested := time.Duration(*resp.IntervalSeconds) * time.Second
				if suggested > wait {
					wait = suggested
				}
			}
			remaining := deadline.Sub(l.clock.Now())
			if remaining <= 0 {
				return gen.DeviceLinkPollResponse{}, ErrLinkPendingTimeout
			}
			if wait > remaining {
				wait = remaining
			}
			if err := l.sleep(ctx, wait); err != nil {
				return gen.DeviceLinkPollResponse{}, err
			}
		default:
			return gen.DeviceLinkPollResponse{}, fmt.Errorf("%w: unexpected link status %q", ErrLinkRejected, string(resp.Status))
		}
	}
}

func (l *Linker) resolveBoundPrivateKey(ctx context.Context, specKey ed25519.PrivateKey) (ed25519.PrivateKey, error) {
	if len(specKey) == ed25519.PrivateKeySize {
		return specKey, nil
	}
	if rawEnvKey := strings.TrimSpace(l.getenv(EnvCompanionPrivateKey)); rawEnvKey != "" {
		priv, err := tunnelclient.ParsePrivateKey(rawEnvKey)
		if err != nil {
			return nil, ErrInvalidCompanionLink
		}
		return priv, nil
	}
	if rawStoredKey, err := l.cfg.Secrets.Get(ctx, tunnelclient.DevicePrivateKeySecretRef); err == nil && !isEmptyOrRevoked(rawStoredKey) {
		if priv, parseErr := tunnelclient.ParsePrivateKey(rawStoredKey); parseErr == nil {
			return priv, nil
		}
	}
	return nil, ErrMissingPrivateKey
}

func (l *Linker) loadExistingLink(ctx context.Context) (LinkResult, bool, error) {
	rawKey, err := l.cfg.Secrets.Get(ctx, tunnelclient.DevicePrivateKeySecretRef)
	if err != nil || isEmptyOrRevoked(rawKey) {
		return LinkResult{}, false, nil
	}
	priv, err := tunnelclient.ParsePrivateKey(rawKey)
	if err != nil {
		return LinkResult{}, false, nil
	}
	rawCred, err := l.cfg.Secrets.Get(ctx, tunnelclient.DeviceCredentialSecretRef)
	if err != nil || isEmptyOrRevoked(rawCred) {
		return LinkResult{}, false, nil
	}

	pub := priv.Public().(ed25519.PublicKey)
	pkSum := sha256.Sum256(pub)
	expectedPKSHA := hex.EncodeToString(pkSum[:])

	if strings.TrimSpace(l.cfg.DataDir) != "" {
		if meta, ok := readCompanionDeviceFile(l.cfg.DataDir); ok {
			normKind, okKind := normalizeCompanionDeviceKind(meta.Kind)
			if !okKind {
				return LinkResult{}, false, fmt.Errorf("%w: existing device.json has kind %q, expected %q", ErrKindMismatch, strings.TrimSpace(meta.Kind), DeviceKind)
			}
			if strings.TrimSpace(meta.DeviceID) != "" {
				accountID := strings.TrimSpace(meta.AccountID)
				accountSlug := ""
				cloudURL := strings.TrimSpace(meta.CloudURL)
				var claims recoveredCredentialClaims
				if parsed, okClaims := parseDeviceCredentialClaims(rawCred); okClaims {
					if parsed.PKSHA256 != "" && !strings.EqualFold(parsed.PKSHA256, expectedPKSHA) {
						return LinkResult{}, false, nil
					}
					claims = parsed
					if accountID == "" {
						accountID = claims.AccountID
					}
					accountSlug = claims.AccountSlug
				}
				if cloudURL == "" {
					cloudURL = l.resolveRecoveredCloudURL(claims)
				}
				return LinkResult{
					AlreadyLinked: true,
					DeviceID:      strings.TrimSpace(meta.DeviceID),
					AccountID:     accountID,
					AccountSlug:   accountSlug,
					Kind:          normKind,
					Name:          strings.TrimSpace(meta.Name),
					CloudURL:      cloudURL,
					TunnelURL:     strings.TrimSpace(meta.TunnelURL),
					ServerName:    strings.TrimSpace(meta.ServerName),
					ComputerID:    strings.TrimSpace(meta.ComputerID),
				}, true, nil
			}
		}
	}

	// Recover idempotently from stored JWT credential claims when device.json is
	// absent (e.g. DataDir is empty or crash between Secrets.Put and file write),
	// verifying pk_sha256 against the stored private key's public key.
	claims, okClaims := parseDeviceCredentialClaims(rawCred)
	if !okClaims {
		return LinkResult{}, false, nil
	}
	if claims.PKSHA256 == "" || !strings.EqualFold(claims.PKSHA256, expectedPKSHA) {
		return LinkResult{}, false, nil
	}
	deviceID := strings.TrimSpace(claims.DeviceID)
	if deviceID == "" && strings.HasPrefix(claims.Subject, "device:") {
		deviceID = strings.TrimSpace(strings.TrimPrefix(claims.Subject, "device:"))
	}
	accountID := strings.TrimSpace(claims.AccountID)
	if deviceID == "" || accountID == "" {
		return LinkResult{}, false, nil
	}
	if claims.Kind != "" {
		if _, okKind := normalizeCompanionDeviceKind(claims.Kind); !okKind {
			return LinkResult{}, false, fmt.Errorf("%w: stored credential has kind %q, expected %q", ErrKindMismatch, claims.Kind, DeviceKind)
		}
	}

	cloudURL := l.resolveRecoveredCloudURL(claims)
	tunnelURL := firstNonEmpty(sanitizeBaseURL(l.cfg.TunnelURL), sanitizeBaseURL(l.getenv(EnvTunnelURL)))
	computerID := firstNonEmpty(l.cfg.ComputerID, l.getenv(EnvComputerID))
	name := resolveCompanionName(l.cfg.DeviceName, "", l.getenv(EnvCompanionName), computerID)

	if strings.TrimSpace(l.cfg.DataDir) != "" {
		_ = writeCompanionDeviceFile(l.cfg.DataDir, companionDeviceFile{
			DeviceID:   deviceID,
			AccountID:  accountID,
			CloudURL:   cloudURL,
			TunnelURL:  tunnelURL,
			ServerName: strings.TrimSpace(l.cfg.ServerName),
			Kind:       DeviceKind,
			Name:       name,
			ComputerID: computerID,
		})
	}

	return LinkResult{
		AlreadyLinked: true,
		DeviceID:      deviceID,
		AccountID:     accountID,
		AccountSlug:   strings.TrimSpace(claims.AccountSlug),
		Kind:          DeviceKind,
		Name:          name,
		CloudURL:      cloudURL,
		TunnelURL:     tunnelURL,
		ServerName:    strings.TrimSpace(l.cfg.ServerName),
		ComputerID:    computerID,
	}, true, nil
}

func (l *Linker) clearEnvLink() {
	if l.unsetenv != nil {
		_ = l.unsetenv(EnvCompanionLink)
		_ = l.unsetenv(EnvCompanionPrivateKey)
	}
}

func writeCompanionDeviceFile(dataDir string, meta companionDeviceFile) error {
	dir := filepath.Clean(strings.TrimSpace(dataDir))
	if dir == "" {
		return fmt.Errorf("%w: data directory is required", ports.ErrInvalidInput)
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	payload, err := json.MarshalIndent(meta, "", "  ")
	if err != nil {
		return err
	}
	payload = append(payload, '\n')

	target := filepath.Join(dir, tunnelclient.DeviceConfigFile)
	tmp, err := os.CreateTemp(dir, ".device-*.json.tmp")
	if err != nil {
		return err
	}
	tmpName := tmp.Name()
	cleanup := true
	defer func() {
		if cleanup {
			_ = os.Remove(tmpName)
		}
	}()
	if err := tmp.Chmod(0o600); err != nil {
		_ = tmp.Close()
		return err
	}
	if _, err := tmp.Write(payload); err != nil {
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
	if err := os.Rename(tmpName, target); err != nil {
		return err
	}
	cleanup = false
	return nil
}

func readCompanionDeviceFile(dataDir string) (companionDeviceFile, bool) {
	dir := strings.TrimSpace(dataDir)
	if dir == "" {
		return companionDeviceFile{}, false
	}
	data, err := os.ReadFile(filepath.Join(dir, tunnelclient.DeviceConfigFile))
	if err != nil {
		return companionDeviceFile{}, false
	}
	var meta companionDeviceFile
	if err := json.Unmarshal(data, &meta); err != nil {
		return companionDeviceFile{}, false
	}
	return meta, true
}

func encodeEd25519PrivateKeyPEM(priv ed25519.PrivateKey) (string, error) {
	der, err := x509.MarshalPKCS8PrivateKey(priv)
	if err != nil {
		return "", err
	}
	block := pem.EncodeToMemory(&pem.Block{
		Type:  "PRIVATE KEY",
		Bytes: der,
	})
	return string(block), nil
}

func buildLinkPollURL(cloudURL string) (string, error) {
	trimmed := strings.TrimSpace(cloudURL)
	if trimmed == "" {
		return "", fmt.Errorf("%w: cloud URL is required", ports.ErrInvalidInput)
	}
	u, err := url.Parse(trimmed)
	if err != nil || strings.TrimSpace(u.Host) == "" {
		return "", fmt.Errorf("%w: invalid cloud URL", ports.ErrInvalidInput)
	}
	scheme := strings.ToLower(u.Scheme)
	switch scheme {
	case "http", "https":
	case "ws":
		u.Scheme = "http"
	case "wss":
		u.Scheme = "https"
	default:
		return "", fmt.Errorf("%w: unsupported cloud URL scheme %q", ports.ErrInvalidInput, u.Scheme)
	}
	u.User = nil
	u.RawQuery = ""
	u.Fragment = ""

	p := strings.TrimRight(u.Path, "/")
	switch {
	case strings.HasSuffix(p, DefaultPollPath):
		u.Path = p
	case strings.HasSuffix(p, tunnelclient.TunnelPath):
		u.Path = strings.TrimSuffix(p, tunnelclient.TunnelPath) + DefaultPollPath
	case strings.HasSuffix(p, "/api/v1"):
		u.Path = p + "/devices/link/poll"
	default:
		u.Path = p + DefaultPollPath
	}
	u.RawPath = ""
	return u.String(), nil
}

func deriveCloudBaseFromTunnelURL(raw string) string {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return ""
	}
	u, err := url.Parse(trimmed)
	if err != nil || strings.TrimSpace(u.Host) == "" {
		return ""
	}
	switch strings.ToLower(u.Scheme) {
	case "wss":
		u.Scheme = "https"
	case "ws":
		u.Scheme = "http"
	case "https", "http":
	default:
		return ""
	}
	u.User = nil
	u.RawQuery = ""
	u.Fragment = ""
	p := strings.TrimRight(u.Path, "/")
	p = strings.TrimSuffix(p, tunnelclient.TunnelPath)
	p = strings.TrimSuffix(p, "/api/v1")
	u.Path = p
	u.RawPath = ""
	return u.String()
}

func sanitizeBaseURL(raw string) string {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return ""
	}
	u, err := url.Parse(trimmed)
	if err != nil || strings.TrimSpace(u.Host) == "" {
		return ""
	}
	switch strings.ToLower(u.Scheme) {
	case "http", "https", "ws", "wss":
	default:
		return ""
	}
	u.User = nil
	u.RawQuery = ""
	u.Fragment = ""
	return strings.TrimRight(u.String(), "/")
}

func resolveCompanionName(cfgName, specName, envName, computerID string) string {
	name := firstNonEmpty(cfgName, specName, envName)
	if name == "" && strings.TrimSpace(computerID) != "" {
		name = "companion-" + strings.TrimSpace(computerID)
	}
	if name == "" {
		name = DefaultDeviceName
	}
	if len(name) > maxDeviceNameLen {
		name = name[:maxDeviceNameLen]
	}
	return name
}

func extractProblemCode(body []byte) string {
	var p struct {
		Code string `json:"code"`
	}
	if err := json.Unmarshal(body, &p); err != nil {
		return ""
	}
	return strings.TrimSpace(p.Code)
}

func scrubSensitiveError(err error, linkCode, credential string) error {
	if err == nil {
		return nil
	}
	msg := err.Error()
	if linkCode != "" {
		msg = strings.ReplaceAll(msg, linkCode, "[REDACTED]")
	}
	if credential != "" {
		msg = strings.ReplaceAll(msg, credential, "[REDACTED]")
	}
	msg = telemetry.ScrubString(msg, false)
	if errors.Is(err, ErrLinkRejected) {
		return fmt.Errorf("%w: %s", ErrLinkRejected, msg)
	}
	if errors.Is(err, ErrInvalidCompanionLink) {
		return ErrInvalidCompanionLink
	}
	return errors.New(msg)
}

func containsSpaceOrControl(s string) bool {
	for _, r := range s {
		if unicode.IsSpace(r) || unicode.IsControl(r) {
			return true
		}
	}
	return false
}

func isEmptyOrRevoked(s string) bool {
	v := strings.TrimSpace(s)
	return v == "" || v == tunnelclient.RevokedSecretSentinel
}

func derefStr(p *string) string {
	if p == nil {
		return ""
	}
	return *p
}

func firstNonEmpty(vals ...string) string {
	for _, v := range vals {
		if t := strings.TrimSpace(v); t != "" {
			return t
		}
	}
	return ""
}

func sleepWithContext(ctx context.Context, d time.Duration) error {
	if d <= 0 {
		return ctx.Err()
	}
	timer := time.NewTimer(d)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-timer.C:
		return nil
	}
}

type recoveredCredentialClaims struct {
	devices.DeviceCredentialClaims
	Kind      string `json:"kind,omitempty"`
	APIURL    string `json:"api_url,omitempty"`
	TunnelURL string `json:"tunnel_url,omitempty"`
}

// resolveRecoveredCloudURL resolves the companion's cloud API base URL during
// secret-based recovery. Explicit configuration and environment variables
// always take precedence over JWT claims; only when none are configured does
// recovery fall back to JWT api_url/tunnel_url or normalized iss (applying
// tunnelclient.ResolveIssuerTunnelURL's split-origin app.<zone> -> api.<zone>
// rule while preserving single-origin localtest.me and loopback issuers).
func (l *Linker) resolveRecoveredCloudURL(claims recoveredCredentialClaims) string {
	return firstNonEmpty(
		sanitizeBaseURL(l.cfg.CloudURL),
		sanitizeBaseURL(l.getenv(EnvCloudURL)),
		sanitizeBaseURL(l.getenv(EnvAPIURL)),
		sanitizeBaseURL(l.getenv(EnvAPIBaseURL)),
		deriveCloudBaseFromTunnelURL(firstNonEmpty(l.cfg.TunnelURL, l.getenv(EnvTunnelURL))),
		sanitizeBaseURL(claims.APIURL),
		deriveCloudBaseFromTunnelURL(claims.TunnelURL),
		resolveIssuerCloudURL(claims.Issuer),
	)
}

func resolveIssuerCloudURL(raw string) string {
	resolvedTunnel, ok := tunnelclient.ResolveIssuerTunnelURL(raw)
	if !ok {
		return ""
	}
	return deriveCloudBaseFromTunnelURL(resolvedTunnel)
}

func parseDeviceCredentialClaims(rawJWT string) (recoveredCredentialClaims, bool) {
	parts := strings.Split(strings.TrimSpace(rawJWT), ".")
	if len(parts) != 3 {
		return recoveredCredentialClaims{}, false
	}
	payload, err := base64.RawURLEncoding.DecodeString(parts[1])
	if err != nil {
		return recoveredCredentialClaims{}, false
	}
	var claims recoveredCredentialClaims
	if err := json.Unmarshal(payload, &claims); err != nil {
		return recoveredCredentialClaims{}, false
	}
	return claims, true
}

// normalizeCompanionDeviceKind accepts "companion" and normalizes legacy "cli"
// companion records to "companion". Empty and non-companion kinds (such as
// "desktop" or "server") are rejected.
func normalizeCompanionDeviceKind(raw string) (string, bool) {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case DeviceKind, "cli":
		return DeviceKind, true
	default:
		return "", false
	}
}

func parseRetryAfter(raw string, now time.Time) time.Duration {
	v := strings.TrimSpace(raw)
	if v == "" {
		return 0
	}
	if secs, err := strconv.Atoi(v); err == nil {
		if secs <= 0 {
			return 0
		}
		return time.Duration(secs) * time.Second
	}
	if ts, err := http.ParseTime(v); err == nil {
		if d := ts.Sub(now); d > 0 {
			return d
		}
	}
	return 0
}

// newLocalAwareHTTPClient constructs an *http.Client that trusts Caddy's local
// internal CA for *.localtest.me / loopback hosts outside production, while
// strictly verifying system root certificates in production and for all remote
// hosts. For *.localtest.me it resolves via normal DNS first (respecting Docker
// Compose DNS / extra_hosts inside containers) and falls back to 127.0.0.1 only
// when DNS resolution fails on an offline developer host.
func newLocalAwareHTTPClient(rawURL, env string, timeout time.Duration) *http.Client {
	baseTransport, ok := http.DefaultTransport.(*http.Transport)
	var tr *http.Transport
	if ok && baseTransport != nil {
		tr = baseTransport.Clone()
	} else {
		tr = &http.Transport{}
	}

	u, err := url.Parse(strings.TrimSpace(rawURL))
	if err == nil && !isProdEnv(env) && isLocalDevHost(u.Hostname()) {
		scheme := strings.ToLower(strings.TrimSpace(u.Scheme))
		if scheme == "https" || scheme == "wss" {
			tr.TLSClientConfig = &tls.Config{
				MinVersion:         tls.VersionTLS12,
				InsecureSkipVerify: true, //nolint:gosec // Local dev *.localtest.me / loopback only; never enabled in prod or for remote hosts.
			}
		}
		if isLocaltestHost(u.Hostname()) {
			dialer := &net.Dialer{
				Timeout:   10 * time.Second,
				KeepAlive: 30 * time.Second,
			}
			tr.DialContext = func(ctx context.Context, network, addr string) (net.Conn, error) {
				conn, dialErr := dialer.DialContext(ctx, network, addr)
				if dialErr == nil {
					return conn, nil
				}
				var dnsErr *net.DNSError
				if errors.As(dialErr, &dnsErr) {
					if host, port, splitErr := net.SplitHostPort(addr); splitErr == nil && isLocaltestHost(host) {
						return dialer.DialContext(ctx, network, net.JoinHostPort("127.0.0.1", port))
					}
				}
				return nil, dialErr
			}
		}
	}

	return &http.Client{
		Timeout:   timeout,
		Transport: tr,
		CheckRedirect: func(req *http.Request, via []*http.Request) error {
			if len(via) > 0 && !strings.EqualFold(req.URL.Host, via[0].URL.Host) {
				return errors.New("companion: cross-host redirect refused")
			}
			if len(via) >= 5 {
				return errors.New("companion: stopped after 5 redirects")
			}
			return nil
		},
	}
}

func isProdEnv(env string) bool {
	switch strings.ToLower(strings.TrimSpace(env)) {
	case "prod", "production":
		return true
	default:
		return false
	}
}

func isLocalDevHost(host string) bool {
	h := strings.ToLower(strings.TrimSpace(host))
	if h == "" {
		return false
	}
	return h == "localhost" || h == "127.0.0.1" || h == "::1" || isLocaltestHost(h)
}

func isLocaltestHost(host string) bool {
	h := strings.ToLower(strings.TrimSpace(host))
	return h == "localtest.me" || strings.HasSuffix(h, ".localtest.me")
}
