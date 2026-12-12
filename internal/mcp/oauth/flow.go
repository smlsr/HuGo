// Package mcpoauth implements OAuth 2.1 authentication with RFC 9728 Protected
// Resource Metadata discovery, RFC 8414 Authorization Server Metadata discovery,
// RFC 7591 Dynamic Client Registration (with manual client fallback), PKCE
// S256, single-use state validation, desktop loopback and cloud callbacks,
// keychain token persistence via ports.Secrets, cross-process single-flight
// token refresh, and single sign-in card emission on refresh failure (ticket
// MCP-OAUTH).
package mcpoauth

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"regexp"
	"slices"
	"strings"
	"sync"
	"time"

	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/codes"
	"go.opentelemetry.io/otel/trace"

	"github.com/hugo-ai/hugo/internal/buildinfo"
	"github.com/hugo-ai/hugo/internal/mcp/registry"
	"github.com/hugo-ai/hugo/internal/telemetry"
	"github.com/hugo-ai/hugo/pkg/ports"
)

const (
	// LogEvent is the canonical structured log event name for MCP-OAUTH.
	LogEvent = "mcp.mcp_oauth"

	// DefaultClientName is advertised during RFC 7591 dynamic client registration.
	DefaultClientName = "HUGO"

	// DefaultCloudCallbackURL is the cloud OAuth callback URL used for mobile
	// and companion placements (docs/spec/DESIGN.md §12).
	DefaultCloudCallbackURL = "https://api.hugo.example/v1/mcp/oauth/callback"

	// DefaultStateTTL bounds how long a pending OAuth state/PKCE challenge stays valid.
	DefaultStateTTL = 10 * time.Minute

	// DefaultHTTPTimeout bounds individual discovery, registration, and token HTTP calls.
	DefaultHTTPTimeout = 15 * time.Second

	// LoopbackCallbackPath is the local callback path served on 127.0.0.1:<port>.
	LoopbackCallbackPath = "/oauth/callback"

	maxMetadataBytes   = 512 << 10 // 512 KiB
	maxErrorBodyBytes  = 4 << 10   // 4 KiB
	maxPendingStates   = 1024
	maxDiscoveryRedirs = 3
	randomTokenBytes   = 32
)

var (
	// ErrSSRFBlocked reports that an OAuth metadata, registration, token, or
	// revocation URL targeted a disallowed scheme, host, or private/link-local IP.
	ErrSSRFBlocked = errors.New("mcp oauth: endpoint blocked by SSRF guard")

	// ErrRedirectBlocked reports that a POST endpoint attempted an HTTP redirect.
	ErrRedirectBlocked = errors.New("mcp oauth: redirect blocked on sensitive OAuth endpoint")

	// ErrDiscoveryFailed reports failure to discover RFC 9728 or RFC 8414 metadata.
	ErrDiscoveryFailed = errors.New("mcp oauth: metadata discovery failed")

	// ErrDynamicRegistrationFailed reports that RFC 7591 dynamic client registration failed.
	ErrDynamicRegistrationFailed = errors.New("mcp oauth: dynamic client registration failed")

	// ErrManualClientRequired reports that the authorization server does not expose
	// a registration_endpoint and no manual client_id was supplied.
	ErrManualClientRequired = errors.New("mcp oauth: authorization server requires manual client credentials")

	// ErrInvalidState reports an unknown, replayed, or cross-tenant OAuth state parameter.
	ErrInvalidState = errors.New("mcp oauth: invalid or unknown OAuth state")

	// ErrStateExpired reports an expired OAuth state parameter.
	ErrStateExpired = fmt.Errorf("mcp oauth: OAuth state expired: %w", ErrInvalidState)

	// ErrAuthorizationDenied reports that the authorization server returned an error on callback.
	ErrAuthorizationDenied = errors.New("mcp oauth: authorization denied")

	// ErrTokenExchangeFailed reports failure exchanging an authorization code for tokens.
	ErrTokenExchangeFailed = errors.New("mcp oauth: token exchange failed")

	// ErrTokenRevoked reports that the stored OAuth token or refresh token has been revoked.
	ErrTokenRevoked = errors.New("mcp oauth: token revoked")

	// ErrRefreshFailed reports that refreshing an expired OAuth token failed.
	ErrRefreshFailed = errors.New("mcp oauth: token refresh failed")
)

// CallbackMode selects how OAuth authorization redirects return to HUGO.
type CallbackMode string

const (
	// CallbackModeAuto chooses loopback for host/desktop placements and cloud
	// callback for computer, cloud, and gateway placements.
	CallbackModeAuto CallbackMode = ""
	// CallbackModeLoopback uses http://127.0.0.1:<port>/oauth/callback.
	CallbackModeLoopback CallbackMode = "loopback"
	// CallbackModeCloud uses the configured cloud callback URL.
	CallbackModeCloud CallbackMode = "cloud"
)

// OAuthError describes a structured, secret-scrubbed OAuth 2.1 error.
type OAuthError struct {
	Code        string
	Description string
	StatusCode  int
	Cause       error
}

// Error implements error without leaking secrets, tokens, codes, or emails.
func (e *OAuthError) Error() string {
	if e == nil {
		return ""
	}
	var b strings.Builder
	b.WriteString("mcp oauth")
	if e.Code != "" {
		b.WriteString(": ")
		b.WriteString(e.Code)
	}
	if e.StatusCode > 0 {
		fmt.Fprintf(&b, " (HTTP %d)", e.StatusCode)
	}
	if e.Description != "" {
		b.WriteString(": ")
		b.WriteString(e.Description)
	}
	return b.String()
}

// Unwrap exposes Cause for errors.Is / errors.As matching.
func (e *OAuthError) Unwrap() error {
	if e == nil {
		return nil
	}
	return e.Cause
}

// ProtectedResourceMetadata models RFC 9728 OAuth 2.0 Protected Resource Metadata.
type ProtectedResourceMetadata struct {
	Resource               string   `json:"resource"`
	AuthorizationServers   []string `json:"authorization_servers"`
	BearerMethodsSupported []string `json:"bearer_methods_supported,omitempty"`
	ScopesSupported        []string `json:"scopes_supported,omitempty"`
}

// AuthServerMetadata models RFC 8414 Authorization Server Metadata (and compatible
// OpenID Connect Discovery 1.0 metadata).
type AuthServerMetadata struct {
	Issuer                            string   `json:"issuer"`
	AuthorizationEndpoint             string   `json:"authorization_endpoint"`
	TokenEndpoint                     string   `json:"token_endpoint"`
	RegistrationEndpoint              string   `json:"registration_endpoint,omitempty"`
	RevocationEndpoint                string   `json:"revocation_endpoint,omitempty"`
	ResponseTypesSupported            []string `json:"response_types_supported,omitempty"`
	GrantTypesSupported               []string `json:"grant_types_supported,omitempty"`
	CodeChallengeMethodsSupported     []string `json:"code_challenge_methods_supported,omitempty"`
	TokenEndpointAuthMethodsSupported []string `json:"token_endpoint_auth_methods_supported,omitempty"`
	ScopesSupported                   []string `json:"scopes_supported,omitempty"`
}

// DiscoveryResult holds the validated RFC 9728 and RFC 8414 metadata discovered
// for a remote MCP server.
type DiscoveryResult struct {
	ResourceMetadataURL string
	WWWAuthenticate     string
	ChallengeScope      string
	ProtectedResource   ProtectedResourceMetadata
	AuthServer          AuthServerMetadata
}

// ManualClient supplies pre-registered OAuth client credentials when dynamic
// client registration (RFC 7591) is unsupported or fails.
type ManualClient struct {
	ClientID                string
	ClientSecret            string
	ClientSecretRef         string // optional ports.SecretRef ("keychain:", "gsm:", "env:")
	TokenEndpointAuthMethod string
}

// LogValue implements slog.LogValuer without ever emitting ClientSecret.
func (m ManualClient) LogValue() slog.Value {
	return slog.GroupValue(
		slog.String("client_id", m.ClientID),
		slog.Bool("has_secret", m.ClientSecret != "" || m.ClientSecretRef != ""),
		slog.String("auth_method", m.TokenEndpointAuthMethod),
	)
}

// String returns a redacted representation safe for formatting.
func (m ManualClient) String() string {
	return fmt.Sprintf("ManualClient{client_id=%q, has_secret=%t}", m.ClientID, m.ClientSecret != "" || m.ClientSecretRef != "")
}

// ClientRegistration captures the OAuth client obtained via RFC 7591 dynamic
// client registration or manual client fallback.
type ClientRegistration struct {
	ClientID                string   `json:"client_id"`
	ClientSecret            string   `json:"client_secret,omitempty"`
	ClientName              string   `json:"client_name,omitempty"`
	RedirectURIs            []string `json:"redirect_uris,omitempty"`
	GrantTypes              []string `json:"grant_types,omitempty"`
	ResponseTypes           []string `json:"response_types,omitempty"`
	TokenEndpointAuthMethod string   `json:"token_endpoint_auth_method,omitempty"`
	Dynamic                 bool     `json:"-"`
}

// LogValue implements slog.LogValuer without ever emitting ClientSecret.
func (c ClientRegistration) LogValue() slog.Value {
	return slog.GroupValue(
		slog.String("client_id", c.ClientID),
		slog.Bool("has_secret", c.ClientSecret != ""),
		slog.String("auth_method", c.TokenEndpointAuthMethod),
		slog.Bool("dynamic", c.Dynamic),
	)
}

// String returns a redacted representation safe for formatting.
func (c ClientRegistration) String() string {
	return fmt.Sprintf("ClientRegistration{client_id=%q, dynamic=%t, has_secret=%t}", c.ClientID, c.Dynamic, c.ClientSecret != "")
}

// StartRequest configures FlowManager.StartOAuth (backing startMcpOAuth).
type StartRequest struct {
	AccountID            string
	ServerID             string
	ServerName           string
	ServerURL            string
	Placement            registry.Placement
	CallbackMode         CallbackMode
	RedirectURI          string // optional explicit override
	ResourceMetadataURL  string // optional pre-extracted WWW-Authenticate resource_metadata URL
	Scopes               []string
	ClientName           string
	ManualClient         *ManualClient
	PreferManualClient   bool
	SecretRef            string // optional override; defaults to TokenSecretRef(AccountID, ServerID)
	SkipLoopbackListener bool   // if true with CallbackModeLoopback, skips binding a local HTTP listener
}

// StartResult is returned by FlowManager.StartOAuth.
type StartResult struct {
	AccountID        string
	ServerID         string
	AuthorizationURL string
	RedirectURI      string
	State            string
	CallbackMode     CallbackMode
	ClientID         string
	DynamicClient    bool
	Scopes           []string
	ExpiresAt        time.Time
	Discovery        DiscoveryResult

	loopback *loopbackServer
	flowMgr  *FlowManager
}

// WaitCallback waits for the local desktop loopback server to receive the OAuth
// callback, closes the listener, exchanges the authorization code for tokens,
// and stores them via TokenManager.
func (r *StartResult) WaitCallback(ctx context.Context) (*CallbackResult, error) {
	if r == nil || r.loopback == nil || r.flowMgr == nil {
		return nil, fmt.Errorf("%w: start result has no active loopback listener", ports.ErrInvalidInput)
	}
	if ctx == nil {
		ctx = context.Background()
	}
	defer r.Close()

	cbReq, err := r.loopback.wait(ctx)
	if err != nil {
		return nil, err
	}
	cbReq.AccountID = r.AccountID
	return r.flowMgr.HandleCallback(ctx, cbReq)
}

// Close shuts down any active loopback callback listener owned by StartResult.
func (r *StartResult) Close() error {
	if r == nil || r.loopback == nil {
		return nil
	}
	return r.loopback.close()
}

// CallbackRequest carries the query parameters received at the loopback or
// cloud OAuth callback endpoint.
type CallbackRequest struct {
	AccountID        string
	State            string
	Code             string
	Error            string
	ErrorDescription string
}

// LogValue implements slog.LogValuer without leaking authorization codes or state.
func (c CallbackRequest) LogValue() slog.Value {
	return slog.GroupValue(
		slog.String("account_id", c.AccountID),
		slog.Bool("has_code", c.Code != ""),
		slog.Bool("has_state", c.State != ""),
		slog.String("oauth_error", telemetry.ScrubString(c.Error, true)),
	)
}

// CallbackResult describes a completed OAuth callback and token storage outcome.
// It never exposes raw access or refresh tokens.
type CallbackResult struct {
	AccountID string
	ServerID  string
	SecretRef string
	ClientID  string
	TokenType string
	Scope     string
	ExpiresAt time.Time
}

// FlowOption configures a FlowManager.
type FlowOption func(*FlowManager)

// WithFlowHTTPClient overrides the *http.Client used for discovery, dynamic
// registration, and token exchange. The client is shallow-copied and hardened
// with SSRF and redirect policies.
func WithFlowHTTPClient(c *http.Client) FlowOption {
	return func(m *FlowManager) {
		if c != nil {
			m.baseHTTPClient = c
		}
	}
}

// WithFlowClock injects a controllable ports.Clock for deterministic TTLs and timestamps.
func WithFlowClock(c ports.Clock) FlowOption {
	return func(m *FlowManager) {
		if c != nil {
			m.clock = c
		}
	}
}

// WithFlowLogger injects the structured logger for mcp.mcp_oauth events.
func WithFlowLogger(l *slog.Logger) FlowOption {
	return func(m *FlowManager) {
		m.logger = l
	}
}

// WithFlowTracer injects an OpenTelemetry tracer for OAuth flow spans.
func WithFlowTracer(tr trace.Tracer) FlowOption {
	return func(m *FlowManager) {
		if tr != nil {
			m.tracer = tr
		}
	}
}

// WithCloudCallbackURL sets the cloud OAuth callback URL used for mobile and
// companion placements.
func WithCloudCallbackURL(raw string) FlowOption {
	return func(m *FlowManager) {
		if trimmed := strings.TrimSpace(raw); trimmed != "" {
			m.cloudCallbackURL = trimmed
		}
	}
}

// WithStateTTL overrides the pending OAuth state lifetime (default 10 minutes).
func WithStateTTL(d time.Duration) FlowOption {
	return func(m *FlowManager) {
		if d > 0 {
			m.stateTTL = d
		}
	}
}

// WithAllowPrivateEndpoints explicitly permits private/loopback IPs and plain
// HTTP on OAuth endpoints (for local hugo-fakes, httptest, or private corporate
// deployments). Defaults to false (strict SSRF + HTTPS guard).
func WithAllowPrivateEndpoints(allow bool) FlowOption {
	return func(m *FlowManager) {
		m.allowPrivate = allow
	}
}

// WithFlowSecrets supplies ports.Secrets for resolving ManualClient.ClientSecretRef
// when TokenManager is not configured.
func WithFlowSecrets(s ports.Secrets) FlowOption {
	return func(m *FlowManager) {
		m.secrets = s
	}
}

type pendingFlow struct {
	accountID    string
	serverID     string
	serverName   string
	secretRef    string
	placement    registry.Placement
	state        string
	codeVerifier string
	redirectURI  string
	client       ClientRegistration
	discovery    DiscoveryResult
	createdAt    time.Time
	expiresAt    time.Time
	loopback     *loopbackServer
}

// FlowManager orchestrates OAuth 2.1 discovery, dynamic client registration,
// PKCE S256 authorization URL generation, desktop loopback and cloud callbacks,
// and authorization-code exchange. It is safe for concurrent use.
type FlowManager struct {
	tokens           *TokenManager
	secrets          ports.Secrets
	baseHTTPClient   *http.Client
	clock            ports.Clock
	logger           *slog.Logger
	tracer           trace.Tracer
	cloudCallbackURL string
	stateTTL         time.Duration
	httpTimeout      time.Duration
	allowPrivate     bool

	mu      sync.Mutex
	pending map[string]*pendingFlow
}

// NewFlowManager creates a FlowManager wired to tokens (may be nil for
// discovery-only use, though HandleCallback requires either tokens or secrets).
func NewFlowManager(tokens *TokenManager, opts ...FlowOption) *FlowManager {
	m := &FlowManager{
		tokens:           tokens,
		clock:            ports.RealClock{},
		tracer:           otel.Tracer("github.com/hugo-ai/hugo/internal/mcp/oauth"),
		cloudCallbackURL: DefaultCloudCallbackURL,
		stateTTL:         DefaultStateTTL,
		httpTimeout:      DefaultHTTPTimeout,
		pending:          make(map[string]*pendingFlow),
	}
	if tokens != nil {
		m.secrets = tokens.secrets
		m.allowPrivate = tokens.allowPrivate
		m.clock = tokens.clock
		m.logger = tokens.logger
		m.baseHTTPClient = tokens.baseHTTPClient
	}
	for _, opt := range opts {
		if opt != nil {
			opt(m)
		}
	}
	return m
}

// Close shuts down any active loopback callback servers held by pending flows.
func (m *FlowManager) Close() error {
	m.mu.Lock()
	var lbs []*loopbackServer
	for k, pf := range m.pending {
		if pf.loopback != nil {
			lbs = append(lbs, pf.loopback)
		}
		delete(m.pending, k)
	}
	m.mu.Unlock()

	var errs []error
	for _, lb := range lbs {
		if err := lb.close(); err != nil {
			errs = append(errs, err)
		}
	}
	return errors.Join(errs...)
}

// Discover discovers RFC 9728 Protected Resource Metadata (from a 401
// WWW-Authenticate challenge or well-known fallback) and RFC 8414 / OIDC
// Authorization Server Metadata for serverURL.
func (m *FlowManager) Discover(ctx context.Context, serverURL, resourceMetadataURL string) (*DiscoveryResult, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	ctx, span := m.tracer.Start(ctx, "mcp.oauth.discover")
	defer span.End()

	parsedServer, err := validateEndpointURL(serverURL, m.allowPrivate)
	if err != nil {
		span.RecordError(err)
		span.SetStatus(codes.Error, "invalid_server_url")
		return nil, err
	}

	res := &DiscoveryResult{
		ResourceMetadataURL: strings.TrimSpace(resourceMetadataURL),
	}

	if res.ResourceMetadataURL == "" {
		metaURL, wwwSummary, challengeScope, probeErr := m.probeResourceMetadata(ctx, parsedServer)
		if probeErr != nil {
			span.RecordError(probeErr)
			span.SetStatus(codes.Error, "probe_failed")
			return nil, probeErr
		}
		res.ResourceMetadataURL = metaURL
		res.WWWAuthenticate = wwwSummary
		res.ChallengeScope = challengeScope
	}

	prm, usedMetaURL, err := m.fetchProtectedResourceMetadata(ctx, parsedServer, res.ResourceMetadataURL)
	if err != nil {
		span.RecordError(err)
		span.SetStatus(codes.Error, "prm_failed")
		return nil, err
	}
	res.ResourceMetadataURL = usedMetaURL
	res.ProtectedResource = *prm

	if len(prm.AuthorizationServers) == 0 {
		err = &OAuthError{
			Code:        "discovery_failed",
			Description: "protected resource metadata listed no authorization_servers",
			Cause:       ErrDiscoveryFailed,
		}
		span.RecordError(err)
		span.SetStatus(codes.Error, "no_auth_servers")
		return nil, err
	}

	issuerRaw := strings.TrimSpace(prm.AuthorizationServers[0])
	issuerURL, err := validateEndpointURL(issuerRaw, m.allowPrivate)
	if err != nil {
		span.RecordError(err)
		span.SetStatus(codes.Error, "ssrf_auth_server")
		return nil, err
	}

	asm, err := m.fetchAuthServerMetadata(ctx, issuerURL)
	if err != nil {
		span.RecordError(err)
		span.SetStatus(codes.Error, "asm_failed")
		return nil, err
	}
	res.AuthServer = *asm
	return res, nil
}

// StartOAuth discovers OAuth metadata, registers a client dynamically (or falls
// back to ManualClient), generates PKCE S256 and single-use state, prepares the
// desktop loopback or cloud callback URI, and returns the authorization URL.
func (m *FlowManager) StartOAuth(ctx context.Context, req StartRequest) (*StartResult, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	acct := strings.TrimSpace(req.AccountID)
	if acct == "" {
		if ctxAcct, ok := ports.AccountFromContext(ctx); ok {
			acct = ctxAcct
		}
	}
	serverID := strings.TrimSpace(req.ServerID)
	if acct == "" || serverID == "" {
		return nil, fmt.Errorf("%w: account_id and server_id are required", ports.ErrInvalidInput)
	}

	secretRef := strings.TrimSpace(req.SecretRef)
	if secretRef == "" {
		var err error
		secretRef, err = TokenSecretRef(acct, serverID)
		if err != nil {
			return nil, err
		}
	} else if _, err := ports.ParseSecretRef(secretRef); err != nil {
		return nil, err
	}

	ctx, span := m.tracer.Start(ctx, "mcp.oauth.start",
		trace.WithAttributes(attribute.String("mcp.placement", string(req.Placement))),
	)
	defer span.End()

	disc, err := m.Discover(ctx, req.ServerURL, req.ResourceMetadataURL)
	if err != nil {
		m.logEvent(ctx, acct, "", "", serverID, "start_failed", "start_oauth")
		span.RecordError(err)
		span.SetStatus(codes.Error, "discovery_failed")
		return nil, err
	}

	mode := resolveCallbackMode(req.CallbackMode, req.Placement)
	redirectURI := strings.TrimSpace(req.RedirectURI)
	var lb *loopbackServer
	cleanupLoopback := func() {
		if lb != nil {
			_ = lb.close()
			lb = nil
		}
	}

	if redirectURI == "" {
		switch mode {
		case CallbackModeLoopback:
			if req.SkipLoopbackListener {
				redirectURI = "http://127.0.0.1" + LoopbackCallbackPath
			} else {
				lb, err = startLoopbackServer()
				if err != nil {
					m.logEvent(ctx, acct, "", "", serverID, "start_failed", "start_oauth")
					return nil, fmt.Errorf("mcp oauth: start loopback callback server: %w", err)
				}
				redirectURI = lb.redirectURI
			}
		case CallbackModeCloud:
			redirectURI = m.cloudCallbackURL
		}
	}
	if err := validateRedirectURI(redirectURI, mode, m.allowPrivate); err != nil {
		cleanupLoopback()
		return nil, err
	}

	clientName := strings.TrimSpace(req.ClientName)
	if clientName == "" {
		clientName = DefaultClientName
	}

	clientReg, err := m.resolveClient(ctx, disc.AuthServer, clientName, redirectURI, req.ManualClient, req.PreferManualClient)
	if err != nil {
		cleanupLoopback()
		m.logEvent(ctx, acct, "", "", serverID, "registration_failed", "start_oauth")
		span.RecordError(err)
		span.SetStatus(codes.Error, "registration_failed")
		return nil, err
	}

	state, err := randomBase64URL(randomTokenBytes)
	if err != nil {
		cleanupLoopback()
		return nil, fmt.Errorf("mcp oauth: generate state: %w", err)
	}
	verifier, challenge, err := generatePKCES256()
	if err != nil {
		cleanupLoopback()
		return nil, fmt.Errorf("mcp oauth: generate PKCE: %w", err)
	}

	scopes := selectScopes(req.Scopes, disc)
	authURL, err := buildAuthorizationURL(disc.AuthServer.AuthorizationEndpoint, clientReg.ClientID, redirectURI, state, challenge, scopes, disc.ProtectedResource.Resource)
	if err != nil {
		cleanupLoopback()
		return nil, err
	}

	now := m.clock.Now().UTC()
	expiresAt := now.Add(m.stateTTL)
	pf := &pendingFlow{
		accountID:    acct,
		serverID:     serverID,
		serverName:   strings.TrimSpace(req.ServerName),
		secretRef:    secretRef,
		placement:    req.Placement,
		state:        state,
		codeVerifier: verifier,
		redirectURI:  redirectURI,
		client:       *clientReg,
		discovery:    *disc,
		createdAt:    now,
		expiresAt:    expiresAt,
		loopback:     lb,
	}

	if err := m.storePending(pf, now); err != nil {
		cleanupLoopback()
		return nil, err
	}

	m.logEvent(ctx, acct, "", "", serverID, "started", "start_oauth")
	return &StartResult{
		AccountID:        acct,
		ServerID:         serverID,
		AuthorizationURL: authURL,
		RedirectURI:      redirectURI,
		State:            state,
		CallbackMode:     mode,
		ClientID:         clientReg.ClientID,
		DynamicClient:    clientReg.Dynamic,
		Scopes:           scopes,
		ExpiresAt:        expiresAt,
		Discovery:        *disc,
		loopback:         lb,
		flowMgr:          m,
	}, nil
}

// HandleCallback validates the single-use OAuth state, exchanges the
// authorization code with PKCE code_verifier at token_endpoint, stores the
// resulting token record in ports.Secrets, and resets any pending sign-in card.
func (m *FlowManager) HandleCallback(ctx context.Context, req CallbackRequest) (*CallbackResult, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	ctx, span := m.tracer.Start(ctx, "mcp.oauth.callback")
	defer span.End()

	state := strings.TrimSpace(req.State)
	if state == "" {
		return nil, ErrInvalidState
	}

	expectedAcct := strings.TrimSpace(req.AccountID)
	if expectedAcct == "" {
		if ctxAcct, ok := ports.AccountFromContext(ctx); ok {
			expectedAcct = ctxAcct
		}
	}

	pf, err := m.consumePending(state, expectedAcct, m.clock.Now().UTC())
	if err != nil {
		m.logEvent(ctx, expectedAcct, "", "", "", "invalid_state", "callback")
		span.RecordError(err)
		span.SetStatus(codes.Error, "invalid_state")
		return nil, err
	}
	if pf.loopback != nil {
		_ = pf.loopback.close()
	}

	if oauthErr := strings.TrimSpace(req.Error); oauthErr != "" {
		desc := telemetry.ScrubString(strings.TrimSpace(req.ErrorDescription), true)
		err = &OAuthError{
			Code:        telemetry.ScrubString(oauthErr, true),
			Description: desc,
			Cause:       ErrAuthorizationDenied,
		}
		m.logEvent(ctx, pf.accountID, "", "", pf.serverID, "authorization_denied", "callback")
		span.RecordError(err)
		span.SetStatus(codes.Error, "authorization_denied")
		return nil, err
	}

	code := strings.TrimSpace(req.Code)
	if code == "" {
		err = &OAuthError{
			Code:        "invalid_request",
			Description: "authorization code is required",
			Cause:       ErrTokenExchangeFailed,
		}
		m.logEvent(ctx, pf.accountID, "", "", pf.serverID, "missing_code", "callback")
		return nil, err
	}

	tokResp, err := m.exchangeCode(ctx, pf, code)
	if err != nil {
		m.logEvent(ctx, pf.accountID, "", "", pf.serverID, "exchange_failed", "callback")
		span.RecordError(err)
		span.SetStatus(codes.Error, "exchange_failed")
		return nil, err
	}

	now := m.clock.Now().UTC()
	stored := StoredToken{
		AccessToken:             tokResp.AccessToken,
		TokenType:               normalizeTokenType(tokResp.TokenType),
		RefreshToken:            tokResp.RefreshToken,
		Scope:                   strings.TrimSpace(tokResp.Scope),
		IssuedAt:                now,
		ClientID:                pf.client.ClientID,
		ClientSecret:            pf.client.ClientSecret,
		TokenEndpointAuthMethod: pf.client.TokenEndpointAuthMethod,
		TokenEndpoint:           pf.discovery.AuthServer.TokenEndpoint,
		RevocationEndpoint:      pf.discovery.AuthServer.RevocationEndpoint,
		Resource:                pf.discovery.ProtectedResource.Resource,
		Issuer:                  pf.discovery.AuthServer.Issuer,
		Revoked:                 false,
		Generation:              1,
	}
	if tokResp.ExpiresIn > 0 {
		stored.ExpiresAt = now.Add(time.Duration(tokResp.ExpiresIn) * time.Second)
	}

	if m.tokens != nil {
		if err := m.tokens.SaveToken(ctx, TokenRequest{
			AccountID:  pf.accountID,
			ServerID:   pf.serverID,
			ServerName: pf.serverName,
			Placement:  pf.placement,
			SecretRef:  pf.secretRef,
		}, stored); err != nil {
			m.logEvent(ctx, pf.accountID, "", "", pf.serverID, "save_failed", "callback")
			return nil, err
		}
	} else if m.secrets != nil {
		if err := saveStoredToken(ctx, m.secrets, pf.secretRef, stored); err != nil {
			m.logEvent(ctx, pf.accountID, "", "", pf.serverID, "save_failed", "callback")
			return nil, err
		}
	} else {
		return nil, fmt.Errorf("%w: token manager or secrets store is required to persist tokens", ports.ErrInvalidInput)
	}

	m.logEvent(ctx, pf.accountID, "", "", pf.serverID, "authorized", "callback")
	return &CallbackResult{
		AccountID: pf.accountID,
		ServerID:  pf.serverID,
		SecretRef: pf.secretRef,
		ClientID:  stored.ClientID,
		TokenType: stored.TokenType,
		Scope:     stored.Scope,
		ExpiresAt: stored.ExpiresAt,
	}, nil
}

func (m *FlowManager) storePending(pf *pendingFlow, now time.Time) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	for k, existing := range m.pending {
		if now.After(existing.expiresAt) {
			if existing.loopback != nil {
				_ = existing.loopback.close()
			}
			delete(m.pending, k)
		}
	}
	if len(m.pending) >= maxPendingStates {
		return &OAuthError{
			Code:        "too_many_pending_flows",
			Description: "maximum concurrent pending OAuth flows reached",
			Cause:       ports.ErrConflict,
		}
	}
	m.pending[pf.state] = pf
	return nil
}

func (m *FlowManager) consumePending(state, expectedAccountID string, now time.Time) (*pendingFlow, error) {
	m.mu.Lock()
	defer m.mu.Unlock()

	var matchedKey string
	var matched *pendingFlow
	for k, pf := range m.pending {
		if len(k) == len(state) && subtle.ConstantTimeCompare([]byte(k), []byte(state)) == 1 {
			matchedKey = k
			matched = pf
			break
		}
	}
	if matched == nil {
		return nil, ErrInvalidState
	}

	// Verify tenant ownership before consuming state so a foreign tenant cannot
	// invalidate an in-flight sign-in flow belonging to another account.
	if expectedAccountID != "" && subtle.ConstantTimeCompare([]byte(matched.accountID), []byte(expectedAccountID)) != 1 {
		return nil, ErrInvalidState
	}

	delete(m.pending, matchedKey)
	if now.After(matched.expiresAt) {
		if matched.loopback != nil {
			_ = matched.loopback.close()
		}
		return nil, ErrStateExpired
	}
	return matched, nil
}

func (m *FlowManager) probeResourceMetadata(ctx context.Context, serverURL *url.URL) (metaURL, wwwSummary, scope string, err error) {
	client := buildOAuthHTTPClient(m.baseHTTPClient, m.allowPrivate, true)
	probeCtx, cancel := context.WithTimeout(ctx, m.httpTimeout)
	defer cancel()

	initPayload := []byte(`{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-03-26","capabilities":{},"clientInfo":{"name":"hugo","version":"` + buildinfo.FullVersion() + `"}}}`)
	req, err := http.NewRequestWithContext(probeCtx, http.MethodPost, serverURL.String(), bytes.NewReader(initPayload))
	if err != nil {
		return "", "", "", fmt.Errorf("%w: build probe request", ErrDiscoveryFailed)
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json, text/event-stream")

	resp, err := client.Do(req)
	if err != nil {
		return "", "", "", classifyOAuthTransportErr(ErrDiscoveryFailed, "probe MCP endpoint", err, nil)
	}
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, maxErrorBodyBytes))
	_ = resp.Body.Close()

	// Legacy SSE servers may return 405 to POST on the SSE endpoint; retry GET.
	if resp.StatusCode == http.StatusMethodNotAllowed {
		getReq, gErr := http.NewRequestWithContext(probeCtx, http.MethodGet, serverURL.String(), nil)
		if gErr == nil {
			getReq.Header.Set("Accept", "text/event-stream, application/json")
			if getResp, doErr := client.Do(getReq); doErr == nil {
				_, _ = io.Copy(io.Discard, io.LimitReader(getResp.Body, maxErrorBodyBytes))
				_ = getResp.Body.Close()
				resp = getResp
			}
		}
	}

	if resp.StatusCode != http.StatusUnauthorized {
		return "", "", "", nil
	}

	parsed := parseWWWAuthenticate(resp.Header.Values("WWW-Authenticate"))
	if parsed.ResourceMetadata != "" {
		if _, err := validateEndpointURL(parsed.ResourceMetadata, m.allowPrivate); err != nil {
			return "", "", "", err
		}
	}
	return parsed.ResourceMetadata, parsed.SafeSummary, parsed.Scope, nil
}

func (m *FlowManager) fetchProtectedResourceMetadata(ctx context.Context, serverURL *url.URL, explicitURL string) (*ProtectedResourceMetadata, string, error) {
	candidates := make([]string, 0, 3)
	if explicitURL != "" {
		candidates = append(candidates, explicitURL)
	} else {
		candidates = append(candidates, protectedResourceWellKnownCandidates(serverURL)...)
	}

	client := buildOAuthHTTPClient(m.baseHTTPClient, m.allowPrivate, true)
	var lastErr error
	for _, candidate := range candidates {
		if _, err := validateEndpointURL(candidate, m.allowPrivate); err != nil {
			return nil, "", err
		}
		var prm ProtectedResourceMetadata
		status, err := fetchJSONDocument(ctx, client, m.httpTimeout, candidate, &prm)
		if err != nil {
			lastErr = err
			if errors.Is(err, ErrSSRFBlocked) {
				return nil, "", err
			}
			continue
		}
		if status != http.StatusOK {
			lastErr = &OAuthError{
				Code:        "discovery_failed",
				StatusCode:  status,
				Description: fmt.Sprintf("protected resource metadata returned HTTP %d", status),
				Cause:       ErrDiscoveryFailed,
			}
			continue
		}
		if len(prm.AuthorizationServers) == 0 {
			lastErr = &OAuthError{
				Code:        "discovery_failed",
				Description: "protected resource metadata missing authorization_servers",
				Cause:       ErrDiscoveryFailed,
			}
			continue
		}
		if prm.Resource != "" {
			if ru, uErr := url.Parse(strings.TrimSpace(prm.Resource)); uErr != nil || ru.User != nil || strings.ContainsAny(prm.Resource, "\r\n") {
				return nil, "", &OAuthError{
					Code:        "discovery_failed",
					Description: "protected resource metadata contained invalid resource identifier",
					Cause:       ErrDiscoveryFailed,
				}
			}
		}
		return &prm, candidate, nil
	}

	if lastErr != nil {
		return nil, "", lastErr
	}
	return nil, "", ErrDiscoveryFailed
}

func (m *FlowManager) fetchAuthServerMetadata(ctx context.Context, issuerURL *url.URL) (*AuthServerMetadata, error) {
	candidates := authServerWellKnownCandidates(issuerURL)
	client := buildOAuthHTTPClient(m.baseHTTPClient, m.allowPrivate, true)
	expectedIssuer := strings.TrimRight(issuerURL.String(), "/")

	var lastErr error
	for _, candidate := range candidates {
		if _, err := validateEndpointURL(candidate, m.allowPrivate); err != nil {
			return nil, err
		}
		var asm AuthServerMetadata
		status, err := fetchJSONDocument(ctx, client, m.httpTimeout, candidate, &asm)
		if err != nil {
			lastErr = err
			if errors.Is(err, ErrSSRFBlocked) {
				return nil, err
			}
			continue
		}
		if status != http.StatusOK {
			lastErr = &OAuthError{
				Code:        "discovery_failed",
				StatusCode:  status,
				Description: fmt.Sprintf("authorization server metadata returned HTTP %d", status),
				Cause:       ErrDiscoveryFailed,
			}
			continue
		}
		if err := validateAuthServerMetadata(&asm, expectedIssuer, m.allowPrivate); err != nil {
			return nil, err
		}
		return &asm, nil
	}

	if lastErr != nil {
		return nil, lastErr
	}
	return nil, ErrDiscoveryFailed
}

func validateAuthServerMetadata(asm *AuthServerMetadata, expectedIssuer string, allowPrivate bool) error {
	if asm == nil {
		return ErrDiscoveryFailed
	}
	gotIssuer := strings.TrimRight(strings.TrimSpace(asm.Issuer), "/")
	if gotIssuer == "" || gotIssuer != expectedIssuer {
		return &OAuthError{
			Code:        "issuer_mismatch",
			Description: "authorization server metadata issuer does not match discovered server",
			Cause:       ErrDiscoveryFailed,
		}
	}
	if _, err := validateEndpointURL(asm.AuthorizationEndpoint, allowPrivate); err != nil {
		return err
	}
	if _, err := validateEndpointURL(asm.TokenEndpoint, allowPrivate); err != nil {
		return err
	}
	if strings.TrimSpace(asm.RegistrationEndpoint) != "" {
		if _, err := validateEndpointURL(asm.RegistrationEndpoint, allowPrivate); err != nil {
			return err
		}
	}
	if strings.TrimSpace(asm.RevocationEndpoint) != "" {
		if _, err := validateEndpointURL(asm.RevocationEndpoint, allowPrivate); err != nil {
			return err
		}
	}
	if len(asm.CodeChallengeMethodsSupported) > 0 && !slices.Contains(asm.CodeChallengeMethodsSupported, "S256") {
		return &OAuthError{
			Code:        "pkce_unsupported",
			Description: "authorization server does not advertise PKCE S256 support",
			Cause:       ErrDiscoveryFailed,
		}
	}
	return nil
}

func (m *FlowManager) resolveClient(
	ctx context.Context,
	asm AuthServerMetadata,
	clientName string,
	redirectURI string,
	manual *ManualClient,
	preferManual bool,
) (*ClientRegistration, error) {
	hasManual := manual != nil && strings.TrimSpace(manual.ClientID) != ""
	if preferManual && hasManual {
		return m.buildManualClient(ctx, manual)
	}

	if strings.TrimSpace(asm.RegistrationEndpoint) != "" {
		reg, err := m.registerDynamicClient(ctx, asm, clientName, redirectURI)
		if err == nil {
			return reg, nil
		}
		if errors.Is(err, ErrSSRFBlocked) {
			return nil, err
		}
		if hasManual {
			return m.buildManualClient(ctx, manual)
		}
		return nil, err
	}

	if hasManual {
		return m.buildManualClient(ctx, manual)
	}
	return nil, ErrManualClientRequired
}

func (m *FlowManager) buildManualClient(ctx context.Context, manual *ManualClient) (*ClientRegistration, error) {
	clientID := strings.TrimSpace(manual.ClientID)
	if clientID == "" {
		return nil, ErrManualClientRequired
	}
	secret := strings.TrimSpace(manual.ClientSecret)
	if secret == "" && strings.TrimSpace(manual.ClientSecretRef) != "" {
		if m.secrets == nil {
			return nil, fmt.Errorf("%w: secrets store is required to resolve manual client secret ref", ports.ErrInvalidInput)
		}
		val, err := m.secrets.Get(ctx, strings.TrimSpace(manual.ClientSecretRef))
		if err != nil {
			return nil, fmt.Errorf("mcp oauth: resolve manual client secret: %w", sanitizeSecretErr(err))
		}
		secret = val
	}
	authMethod := strings.TrimSpace(manual.TokenEndpointAuthMethod)
	if authMethod == "" {
		if secret != "" {
			authMethod = "client_secret_post"
		} else {
			authMethod = "none"
		}
	}
	return &ClientRegistration{
		ClientID:                clientID,
		ClientSecret:            secret,
		TokenEndpointAuthMethod: authMethod,
		Dynamic:                 false,
	}, nil
}

func (m *FlowManager) registerDynamicClient(ctx context.Context, asm AuthServerMetadata, clientName, redirectURI string) (*ClientRegistration, error) {
	if _, err := validateEndpointURL(asm.RegistrationEndpoint, m.allowPrivate); err != nil {
		return nil, err
	}
	authMethod := chooseTokenAuthMethod(asm.TokenEndpointAuthMethodsSupported)
	payload := map[string]any{
		"client_name":                clientName,
		"redirect_uris":              []string{redirectURI},
		"grant_types":                []string{"authorization_code", "refresh_token"},
		"response_types":             []string{"code"},
		"token_endpoint_auth_method": authMethod,
	}
	rawBody, err := json.Marshal(payload)
	if err != nil {
		return nil, fmt.Errorf("%w: marshal registration request", ErrDynamicRegistrationFailed)
	}

	reqCtx, cancel := context.WithTimeout(ctx, m.httpTimeout)
	defer cancel()

	req, err := http.NewRequestWithContext(reqCtx, http.MethodPost, asm.RegistrationEndpoint, bytes.NewReader(rawBody))
	if err != nil {
		return nil, fmt.Errorf("%w: build registration request", ErrDynamicRegistrationFailed)
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json")

	client := buildOAuthHTTPClient(m.baseHTTPClient, m.allowPrivate, false)
	resp, err := client.Do(req)
	if err != nil {
		return nil, classifyOAuthTransportErr(ErrDynamicRegistrationFailed, "dynamic client registration", err, nil)
	}
	defer func() {
		_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, maxErrorBodyBytes))
		_ = resp.Body.Close()
	}()

	body, err := io.ReadAll(io.LimitReader(resp.Body, maxMetadataBytes+1))
	if err != nil || len(body) > maxMetadataBytes {
		return nil, &OAuthError{
			Code:        "registration_failed",
			StatusCode:  resp.StatusCode,
			Description: "failed to read dynamic client registration response",
			Cause:       ErrDynamicRegistrationFailed,
		}
	}

	if resp.StatusCode != http.StatusCreated && resp.StatusCode != http.StatusOK {
		return nil, parseOAuthErrorBody(resp.StatusCode, body, ErrDynamicRegistrationFailed, nil)
	}

	var reg ClientRegistration
	if err := json.Unmarshal(body, &reg); err != nil {
		return nil, &OAuthError{
			Code:        "invalid_client_metadata",
			StatusCode:  resp.StatusCode,
			Description: "malformed dynamic client registration JSON",
			Cause:       ErrDynamicRegistrationFailed,
		}
	}
	reg.ClientID = strings.TrimSpace(reg.ClientID)
	if reg.ClientID == "" {
		return nil, &OAuthError{
			Code:        "invalid_client_metadata",
			StatusCode:  resp.StatusCode,
			Description: "dynamic client registration response missing client_id",
			Cause:       ErrDynamicRegistrationFailed,
		}
	}
	if strings.TrimSpace(reg.TokenEndpointAuthMethod) == "" {
		reg.TokenEndpointAuthMethod = authMethod
	}
	reg.Dynamic = true
	return &reg, nil
}

type tokenResponse struct {
	AccessToken  string `json:"access_token"`
	TokenType    string `json:"token_type"`
	ExpiresIn    int64  `json:"expires_in"`
	RefreshToken string `json:"refresh_token"`
	Scope        string `json:"scope"`
}

func (m *FlowManager) exchangeCode(ctx context.Context, pf *pendingFlow, code string) (*tokenResponse, error) {
	form := url.Values{}
	form.Set("grant_type", "authorization_code")
	form.Set("code", code)
	form.Set("redirect_uri", pf.redirectURI)
	form.Set("client_id", pf.client.ClientID)
	form.Set("code_verifier", pf.codeVerifier)
	if pf.discovery.ProtectedResource.Resource != "" {
		form.Set("resource", pf.discovery.ProtectedResource.Resource)
	}

	secretsToScrub := []string{code, pf.codeVerifier, pf.client.ClientSecret}
	return postTokenEndpoint(
		ctx,
		m.baseHTTPClient,
		m.allowPrivate,
		m.httpTimeout,
		pf.discovery.AuthServer.TokenEndpoint,
		form,
		pf.client.ClientID,
		pf.client.ClientSecret,
		pf.client.TokenEndpointAuthMethod,
		ErrTokenExchangeFailed,
		secretsToScrub,
	)
}

func postTokenEndpoint(
	ctx context.Context,
	baseClient *http.Client,
	allowPrivate bool,
	timeout time.Duration,
	tokenEndpoint string,
	form url.Values,
	clientID string,
	clientSecret string,
	authMethod string,
	cause error,
	secretsToScrub []string,
) (*tokenResponse, error) {
	if _, err := validateEndpointURL(tokenEndpoint, allowPrivate); err != nil {
		return nil, err
	}

	useBasic := false
	if clientSecret != "" {
		if strings.EqualFold(strings.TrimSpace(authMethod), "client_secret_basic") {
			useBasic = true
		} else {
			form.Set("client_secret", clientSecret)
		}
	}

	reqCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	req, err := http.NewRequestWithContext(reqCtx, http.MethodPost, tokenEndpoint, strings.NewReader(form.Encode()))
	if err != nil {
		return nil, &OAuthError{
			Code:        "token_request_failed",
			Description: "failed to construct token request",
			Cause:       cause,
		}
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("Accept", "application/json")
	if useBasic {
		creds := url.QueryEscape(clientID) + ":" + url.QueryEscape(clientSecret)
		req.Header.Set("Authorization", "Basic "+base64.StdEncoding.EncodeToString([]byte(creds)))
	}

	client := buildOAuthHTTPClient(baseClient, allowPrivate, false)
	resp, err := client.Do(req)
	if err != nil {
		return nil, classifyOAuthTransportErr(cause, "token endpoint request", err, secretsToScrub)
	}
	defer func() {
		_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, maxErrorBodyBytes))
		_ = resp.Body.Close()
	}()

	body, err := io.ReadAll(io.LimitReader(resp.Body, maxMetadataBytes+1))
	if err != nil || len(body) > maxMetadataBytes {
		return nil, &OAuthError{
			Code:        "token_response_invalid",
			StatusCode:  resp.StatusCode,
			Description: "failed to read token response",
			Cause:       cause,
		}
	}

	if resp.StatusCode != http.StatusOK {
		return nil, parseOAuthErrorBody(resp.StatusCode, body, cause, secretsToScrub)
	}

	var tr tokenResponse
	if err := json.Unmarshal(body, &tr); err != nil {
		return nil, &OAuthError{
			Code:        "token_response_invalid",
			StatusCode:  resp.StatusCode,
			Description: "malformed JSON from token endpoint",
			Cause:       cause,
		}
	}
	tr.AccessToken = strings.TrimSpace(tr.AccessToken)
	tr.RefreshToken = strings.TrimSpace(tr.RefreshToken)
	if tr.AccessToken == "" {
		return nil, &OAuthError{
			Code:        "token_response_invalid",
			StatusCode:  resp.StatusCode,
			Description: "token response missing access_token",
			Cause:       cause,
		}
	}
	if tr.TokenType != "" && !strings.EqualFold(strings.TrimSpace(tr.TokenType), "Bearer") {
		return nil, &OAuthError{
			Code:        "unsupported_token_type",
			StatusCode:  resp.StatusCode,
			Description: "token endpoint returned unsupported token_type",
			Cause:       cause,
		}
	}
	return &tr, nil
}

func (m *FlowManager) logEvent(ctx context.Context, accountID, botID, runID, serverID, outcome, op string) {
	emitLog(ctx, m.logger, accountID, botID, runID, serverID, outcome, op)
}

func emitLog(ctx context.Context, logger *slog.Logger, accountID, botID, runID, serverID, outcome, op string) {
	if logger == nil {
		return
	}
	logger.InfoContext(ctx, LogEvent,
		slog.String("account_id", accountID),
		slog.String("bot_id", botID),
		slog.String("run_id", runID),
		slog.String("server_id", serverID),
		slog.String("outcome", outcome),
		slog.String("op", op),
		slog.String("version", buildinfo.FullVersion()),
		slog.String("commit", buildinfo.ShortHash()),
	)
}

// --- Desktop loopback callback server ---

type loopbackServer struct {
	listener    net.Listener
	server      *http.Server
	redirectURI string
	resultCh    chan CallbackRequest

	closeOnce sync.Once
	sendOnce  sync.Once
}

func startLoopbackServer() (*loopbackServer, error) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return nil, err
	}
	addr, ok := ln.Addr().(*net.TCPAddr)
	if !ok {
		_ = ln.Close()
		return nil, errors.New("unexpected listener address type")
	}

	lb := &loopbackServer{
		listener:    ln,
		redirectURI: fmt.Sprintf("http://127.0.0.1:%d%s", addr.Port, LoopbackCallbackPath),
		resultCh:    make(chan CallbackRequest, 1),
	}

	mux := http.NewServeMux()
	mux.HandleFunc(LoopbackCallbackPath, lb.handleCallbackHTTP)
	lb.server = &http.Server{
		Handler:           mux,
		ReadHeaderTimeout: 5 * time.Second,
		ReadTimeout:       10 * time.Second,
		WriteTimeout:      10 * time.Second,
	}

	go func() {
		_ = lb.server.Serve(ln)
	}()

	return lb, nil
}

func (lb *loopbackServer) handleCallbackHTTP(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Content-Security-Policy", "default-src 'none'")
	if r.Method != http.MethodGet {
		w.Header().Set("Allow", "GET")
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}

	q := r.URL.Query()
	req := CallbackRequest{
		State:            strings.TrimSpace(q.Get("state")),
		Code:             strings.TrimSpace(q.Get("code")),
		Error:            strings.TrimSpace(q.Get("error")),
		ErrorDescription: strings.TrimSpace(q.Get("error_description")),
	}
	lb.sendOnce.Do(func() {
		lb.resultCh <- req
	})

	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	if req.Error != "" {
		w.WriteHeader(http.StatusBadRequest)
		_, _ = io.WriteString(w, "<!doctype html><html><body><p>Sign-in could not be completed. Return to HUGO to retry.</p></body></html>")
		return
	}
	w.WriteHeader(http.StatusOK)
	_, _ = io.WriteString(w, "<!doctype html><html><body><p>Sign-in complete. You may close this tab and return to HUGO.</p></body></html>")
}

func (lb *loopbackServer) wait(ctx context.Context) (CallbackRequest, error) {
	select {
	case req := <-lb.resultCh:
		return req, nil
	case <-ctx.Done():
		return CallbackRequest{}, ctx.Err()
	}
}

func (lb *loopbackServer) close() error {
	var err error
	lb.closeOnce.Do(func() {
		shutCtx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		err = lb.server.Shutdown(shutCtx)
		if errors.Is(err, http.ErrServerClosed) {
			err = nil
		}
	})
	return err
}

// --- Discovery, PKCE, WWW-Authenticate, URL & SSRF helpers ---

var (
	wwwParamRe    = regexp.MustCompile(`(?i)\b([a-z0-9_-]+)\s*=\s*(?:"([^"]*)"|([^\s,]+))`)
	placeholderRe = regexp.MustCompile(`\$\{[^}]+\}`)

	blockedPrefixes = []netip.Prefix{
		netip.MustParsePrefix("100.64.0.0/10"),   // RFC 6598 CGNAT
		netip.MustParsePrefix("169.254.0.0/16"),  // IPv4 link-local / cloud metadata
		netip.MustParsePrefix("192.0.0.0/24"),    // IETF protocol assignments
		netip.MustParsePrefix("192.0.2.0/24"),    // TEST-NET-1
		netip.MustParsePrefix("198.18.0.0/15"),   // benchmarking
		netip.MustParsePrefix("198.51.100.0/24"), // TEST-NET-2
		netip.MustParsePrefix("203.0.113.0/24"),  // TEST-NET-3
		netip.MustParsePrefix("240.0.0.0/4"),     // reserved / broadcast
		netip.MustParsePrefix("64:ff9b::/96"),    // NAT64
		netip.MustParsePrefix("64:ff9b:1::/48"),  // local-use NAT64
		netip.MustParsePrefix("100::/64"),        // discard-only
		netip.MustParsePrefix("2001:db8::/32"),   // documentation
	}
)

type wwwAuthInfo struct {
	ResourceMetadata string
	Scope            string
	SafeSummary      string
}

func parseWWWAuthenticate(values []string) wwwAuthInfo {
	var info wwwAuthInfo
	var realm, errCode, scheme string
	for _, raw := range values {
		trimmed := strings.TrimSpace(raw)
		if trimmed == "" {
			continue
		}
		if scheme == "" {
			s, _, _ := strings.Cut(trimmed, " ")
			s = strings.TrimRight(strings.TrimSpace(s), ",")
			if s != "" && !strings.Contains(s, "=") {
				scheme = s
			}
		}
		for _, m := range wwwParamRe.FindAllStringSubmatch(trimmed, -1) {
			if len(m) < 4 {
				continue
			}
			key := strings.ToLower(m[1])
			val := m[2]
			if val == "" {
				val = m[3]
			}
			switch key {
			case "realm":
				if realm == "" {
					realm = telemetry.ScrubString(val, true)
				}
			case "resource_metadata":
				if info.ResourceMetadata == "" {
					info.ResourceMetadata = strings.TrimSpace(val)
				}
			case "scope":
				if info.Scope == "" {
					info.Scope = strings.TrimSpace(val)
				}
			case "error":
				if errCode == "" {
					errCode = telemetry.ScrubString(val, true)
				}
			}
		}
	}

	if scheme != "" || realm != "" || info.ResourceMetadata != "" || errCode != "" {
		if scheme == "" {
			scheme = "Bearer"
		}
		parts := make([]string, 0, 3)
		if realm != "" {
			parts = append(parts, fmt.Sprintf(`realm="%s"`, realm))
		}
		if info.ResourceMetadata != "" {
			parts = append(parts, fmt.Sprintf(`resource_metadata="%s"`, redactURLString(info.ResourceMetadata)))
		}
		if errCode != "" {
			parts = append(parts, fmt.Sprintf(`error="%s"`, errCode))
		}
		if len(parts) > 0 {
			info.SafeSummary = scheme + " " + strings.Join(parts, ", ")
		} else {
			info.SafeSummary = scheme
		}
	}
	return info
}

func protectedResourceWellKnownCandidates(serverURL *url.URL) []string {
	origin := serverURL.Scheme + "://" + serverURL.Host
	cleanPath := strings.TrimRight(serverURL.Path, "/")
	out := make([]string, 0, 3)
	if cleanPath != "" {
		out = append(out, origin+"/.well-known/oauth-protected-resource"+cleanPath)
		out = append(out, origin+cleanPath+"/.well-known/oauth-protected-resource")
	}
	out = append(out, origin+"/.well-known/oauth-protected-resource")
	return out
}

func authServerWellKnownCandidates(issuerURL *url.URL) []string {
	origin := issuerURL.Scheme + "://" + issuerURL.Host
	cleanPath := strings.TrimRight(issuerURL.Path, "/")
	if cleanPath == "" {
		return []string{
			origin + "/.well-known/oauth-authorization-server",
			origin + "/.well-known/openid-configuration",
		}
	}
	return []string{
		origin + "/.well-known/oauth-authorization-server" + cleanPath,
		origin + "/.well-known/openid-configuration" + cleanPath,
		origin + cleanPath + "/.well-known/oauth-authorization-server",
		origin + cleanPath + "/.well-known/openid-configuration",
	}
}

func fetchJSONDocument(ctx context.Context, client *http.Client, timeout time.Duration, targetURL string, dst any) (int, error) {
	reqCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	req, err := http.NewRequestWithContext(reqCtx, http.MethodGet, targetURL, nil)
	if err != nil {
		return 0, &OAuthError{
			Code:        "discovery_failed",
			Description: "failed to construct metadata request",
			Cause:       ErrDiscoveryFailed,
		}
	}
	req.Header.Set("Accept", "application/json")

	resp, err := client.Do(req)
	if err != nil {
		return 0, classifyOAuthTransportErr(ErrDiscoveryFailed, "metadata fetch", err, nil)
	}
	defer func() {
		_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, maxErrorBodyBytes))
		_ = resp.Body.Close()
	}()

	body, err := io.ReadAll(io.LimitReader(resp.Body, maxMetadataBytes+1))
	if err != nil || len(body) > maxMetadataBytes {
		return resp.StatusCode, &OAuthError{
			Code:        "discovery_failed",
			StatusCode:  resp.StatusCode,
			Description: "metadata response exceeded allowed size or failed to read",
			Cause:       ErrDiscoveryFailed,
		}
	}
	if resp.StatusCode != http.StatusOK {
		return resp.StatusCode, nil
	}
	if err := json.Unmarshal(body, dst); err != nil {
		return resp.StatusCode, &OAuthError{
			Code:        "discovery_failed",
			StatusCode:  resp.StatusCode,
			Description: "invalid JSON metadata document",
			Cause:       ErrDiscoveryFailed,
		}
	}
	return resp.StatusCode, nil
}

func validateEndpointURL(raw string, allowPrivate bool) (*url.URL, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" || strings.ContainsAny(trimmed, "\r\n") || placeholderRe.MatchString(trimmed) {
		return nil, &OAuthError{
			Code:        "invalid_endpoint",
			Description: "OAuth endpoint URL is missing or malformed",
			Cause:       ports.ErrInvalidInput,
		}
	}
	u, err := url.Parse(trimmed)
	if err != nil {
		return nil, &OAuthError{
			Code:        "invalid_endpoint",
			Description: "OAuth endpoint URL is invalid",
			Cause:       ports.ErrInvalidInput,
		}
	}
	scheme := strings.ToLower(u.Scheme)
	if scheme != "https" && scheme != "http" {
		return nil, &OAuthError{
			Code:        "ssrf_blocked",
			Description: fmt.Sprintf("OAuth endpoint scheme %q is not permitted", u.Scheme),
			Cause:       ErrSSRFBlocked,
		}
	}
	if u.Host == "" {
		return nil, &OAuthError{
			Code:        "invalid_endpoint",
			Description: "OAuth endpoint URL is missing host",
			Cause:       ports.ErrInvalidInput,
		}
	}
	if u.User != nil {
		return nil, &OAuthError{
			Code:        "invalid_endpoint",
			Description: "OAuth endpoint URL must not embed credentials",
			Cause:       ports.ErrInvalidInput,
		}
	}
	if !allowPrivate {
		if scheme != "https" {
			return nil, &OAuthError{
				Code:        "ssrf_blocked",
				Description: "OAuth endpoints require HTTPS unless private endpoints are explicitly permitted",
				Cause:       ErrSSRFBlocked,
			}
		}
		if err := checkPublicHost(u.Hostname()); err != nil {
			return nil, err
		}
	}
	return u, nil
}

func validateRedirectURI(raw string, mode CallbackMode, allowPrivate bool) error {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" || strings.ContainsAny(trimmed, "\r\n") {
		return fmt.Errorf("%w: redirect_uri is required", ports.ErrInvalidInput)
	}
	u, err := url.Parse(trimmed)
	if err != nil || u.Host == "" || u.User != nil {
		return fmt.Errorf("%w: invalid redirect_uri", ports.ErrInvalidInput)
	}
	scheme := strings.ToLower(u.Scheme)
	if scheme != "http" && scheme != "https" {
		return fmt.Errorf("%w: redirect_uri must use http or https", ports.ErrInvalidInput)
	}
	if mode == CallbackModeLoopback {
		host := strings.ToLower(u.Hostname())
		if host != "127.0.0.1" && host != "::1" && host != "localhost" {
			return fmt.Errorf("%w: loopback redirect_uri must target 127.0.0.1, ::1, or localhost", ports.ErrInvalidInput)
		}
		return nil
	}
	if !allowPrivate && scheme != "https" {
		return fmt.Errorf("%w: cloud redirect_uri must use https", ports.ErrInvalidInput)
	}
	return nil
}

func checkPublicHost(hostname string) error {
	h := strings.ToLower(strings.TrimSuffix(strings.TrimSpace(hostname), "."))
	if h == "" {
		return &OAuthError{
			Code:        "ssrf_blocked",
			Description: "OAuth endpoint missing hostname",
			Cause:       ErrSSRFBlocked,
		}
	}
	if h == "localhost" || strings.HasSuffix(h, ".localhost") ||
		h == "metadata.google.internal" || h == "metadata" || strings.HasSuffix(h, ".internal") {
		return &OAuthError{
			Code:        "ssrf_blocked",
			Description: "OAuth endpoint host is blocked by SSRF guard",
			Cause:       ErrSSRFBlocked,
		}
	}
	if addr, err := netip.ParseAddr(h); err == nil {
		if isBlockedIP(addr) {
			return &OAuthError{
				Code:        "ssrf_blocked",
				Description: "OAuth endpoint IP address is blocked by SSRF guard",
				Cause:       ErrSSRFBlocked,
			}
		}
	}
	return nil
}

func isBlockedIP(addr netip.Addr) bool {
	if !addr.IsValid() {
		return true
	}
	ip := addr.WithZone("").Unmap()
	if ip.IsLoopback() ||
		ip.IsPrivate() ||
		ip.IsLinkLocalUnicast() ||
		ip.IsLinkLocalMulticast() ||
		ip.IsInterfaceLocalMulticast() ||
		ip.IsMulticast() ||
		ip.IsUnspecified() {
		return true
	}
	for _, pfx := range blockedPrefixes {
		if pfx.Contains(ip) {
			return true
		}
	}
	return false
}

func ssrfSafeDialContext(baseDial func(ctx context.Context, network, addr string) (net.Conn, error)) func(ctx context.Context, network, addr string) (net.Conn, error) {
	if baseDial == nil {
		d := &net.Dialer{
			Timeout:   10 * time.Second,
			KeepAlive: 30 * time.Second,
		}
		baseDial = d.DialContext
	}
	return func(ctx context.Context, network, addr string) (net.Conn, error) {
		host, port, err := net.SplitHostPort(addr)
		if err != nil {
			return nil, &OAuthError{
				Code:        "ssrf_blocked",
				Description: "invalid target host:port",
				Cause:       ErrSSRFBlocked,
			}
		}
		if err := checkPublicHost(host); err != nil {
			return nil, err
		}
		if parsedIP, ipErr := netip.ParseAddr(host); ipErr == nil {
			if isBlockedIP(parsedIP) {
				return nil, &OAuthError{
					Code:        "ssrf_blocked",
					Description: "OAuth endpoint IP address is blocked by SSRF guard",
					Cause:       ErrSSRFBlocked,
				}
			}
			return baseDial(ctx, network, net.JoinHostPort(parsedIP.Unmap().String(), port))
		}

		ips, err := net.DefaultResolver.LookupNetIP(ctx, "ip", host)
		if err != nil || len(ips) == 0 {
			return nil, fmt.Errorf("resolve host: %w", err)
		}
		// Reject if any resolved record points to a private/link-local/loopback IP
		// to defend against DNS rebinding and split-horizon SSRF.
		for _, ip := range ips {
			if isBlockedIP(ip) {
				return nil, &OAuthError{
					Code:        "ssrf_blocked",
					Description: "OAuth endpoint resolved to a private or link-local IP address",
					Cause:       ErrSSRFBlocked,
				}
			}
		}
		var dialErr error
		for _, ip := range ips {
			conn, cErr := baseDial(ctx, network, net.JoinHostPort(ip.Unmap().String(), port))
			if cErr == nil {
				return conn, nil
			}
			dialErr = cErr
		}
		return nil, dialErr
	}
}

type ssrfRoundTripper struct {
	base         http.RoundTripper
	allowPrivate bool
}

func (s *ssrfRoundTripper) RoundTrip(req *http.Request) (*http.Response, error) {
	if _, err := validateEndpointURL(req.URL.String(), s.allowPrivate); err != nil {
		return nil, err
	}
	if !s.allowPrivate {
		host := req.URL.Hostname()
		if _, err := netip.ParseAddr(host); err != nil {
			ips, err := net.DefaultResolver.LookupNetIP(req.Context(), "ip", host)
			if err != nil || len(ips) == 0 {
				return nil, fmt.Errorf("resolve host: %w", err)
			}
			for _, ip := range ips {
				if isBlockedIP(ip) {
					return nil, &OAuthError{
						Code:        "ssrf_blocked",
						Description: "OAuth endpoint resolved to a private or link-local IP address",
						Cause:       ErrSSRFBlocked,
					}
				}
			}
		}
	}
	return s.base.RoundTrip(req)
}

func buildOAuthHTTPClient(base *http.Client, allowPrivate, allowRedirects bool) *http.Client {
	var c http.Client
	if base != nil {
		c = *base
	}
	c.Timeout = 0

	if c.Transport == nil {
		tr := http.DefaultTransport.(*http.Transport).Clone()
		tr.TLSHandshakeTimeout = 10 * time.Second
		if !allowPrivate {
			tr.DialContext = ssrfSafeDialContext(tr.DialContext)
		}
		c.Transport = tr
	} else if tr, ok := c.Transport.(*http.Transport); ok {
		cloned := tr.Clone()
		if !allowPrivate {
			cloned.DialContext = ssrfSafeDialContext(cloned.DialContext)
		}
		c.Transport = cloned
	} else {
		c.Transport = &ssrfRoundTripper{
			base:         c.Transport,
			allowPrivate: allowPrivate,
		}
	}

	c.CheckRedirect = func(req *http.Request, via []*http.Request) error {
		if !allowRedirects {
			return ErrRedirectBlocked
		}
		if len(via) >= maxDiscoveryRedirs {
			return &OAuthError{
				Code:        "too_many_redirects",
				Description: "OAuth discovery exceeded maximum redirect count",
				Cause:       ErrDiscoveryFailed,
			}
		}
		if len(via) > 0 && strings.EqualFold(via[0].URL.Scheme, "https") && !strings.EqualFold(req.URL.Scheme, "https") {
			return &OAuthError{
				Code:        "ssrf_blocked",
				Description: "refused HTTPS to HTTP redirect downgrade",
				Cause:       ErrSSRFBlocked,
			}
		}
		if _, err := validateEndpointURL(req.URL.String(), allowPrivate); err != nil {
			return err
		}
		return nil
	}
	return &c
}

func resolveCallbackMode(requested CallbackMode, placement registry.Placement) CallbackMode {
	switch requested {
	case CallbackModeLoopback, CallbackModeCloud:
		return requested
	}
	switch placement {
	case registry.RunsOnComputer, registry.RunsOnCloud, registry.RunsOnGateway:
		return CallbackModeCloud
	default:
		return CallbackModeLoopback
	}
}

func chooseTokenAuthMethod(supported []string) string {
	if len(supported) == 0 {
		return "none"
	}
	for _, m := range supported {
		if strings.EqualFold(strings.TrimSpace(m), "none") {
			return "none"
		}
	}
	for _, m := range supported {
		if strings.EqualFold(strings.TrimSpace(m), "client_secret_post") {
			return "client_secret_post"
		}
	}
	for _, m := range supported {
		if strings.EqualFold(strings.TrimSpace(m), "client_secret_basic") {
			return "client_secret_basic"
		}
	}
	return strings.TrimSpace(supported[0])
}

func selectScopes(requested []string, disc *DiscoveryResult) []string {
	if len(requested) > 0 {
		return dedupeScopes(requested)
	}
	if disc != nil && strings.TrimSpace(disc.ChallengeScope) != "" {
		return dedupeScopes(strings.Fields(disc.ChallengeScope))
	}
	if disc != nil && len(disc.ProtectedResource.ScopesSupported) > 0 {
		return dedupeScopes(disc.ProtectedResource.ScopesSupported)
	}
	if disc != nil && len(disc.AuthServer.ScopesSupported) > 0 {
		return dedupeScopes(disc.AuthServer.ScopesSupported)
	}
	return nil
}

func dedupeScopes(in []string) []string {
	seen := make(map[string]struct{}, len(in))
	out := make([]string, 0, len(in))
	for _, s := range in {
		trimmed := strings.TrimSpace(s)
		if trimmed == "" {
			continue
		}
		if _, ok := seen[trimmed]; ok {
			continue
		}
		seen[trimmed] = struct{}{}
		out = append(out, trimmed)
	}
	return out
}

func buildAuthorizationURL(endpoint, clientID, redirectURI, state, codeChallenge string, scopes []string, resource string) (string, error) {
	u, err := url.Parse(strings.TrimSpace(endpoint))
	if err != nil {
		return "", &OAuthError{
			Code:        "invalid_endpoint",
			Description: "invalid authorization_endpoint URL",
			Cause:       ErrDiscoveryFailed,
		}
	}
	q := u.Query()
	q.Set("response_type", "code")
	q.Set("client_id", clientID)
	q.Set("redirect_uri", redirectURI)
	q.Set("code_challenge", codeChallenge)
	q.Set("code_challenge_method", "S256")
	q.Set("state", state)
	if len(scopes) > 0 {
		q.Set("scope", strings.Join(scopes, " "))
	}
	if strings.TrimSpace(resource) != "" {
		q.Set("resource", strings.TrimSpace(resource))
	}
	u.RawQuery = q.Encode()
	return u.String(), nil
}

func generatePKCES256() (verifier, challenge string, err error) {
	verifier, err = randomBase64URL(randomTokenBytes)
	if err != nil {
		return "", "", err
	}
	sum := sha256.Sum256([]byte(verifier))
	challenge = base64.RawURLEncoding.EncodeToString(sum[:])
	return verifier, challenge, nil
}

func randomBase64URL(nBytes int) (string, error) {
	buf := make([]byte, nBytes)
	if _, err := rand.Read(buf); err != nil {
		return "", err
	}
	return base64.RawURLEncoding.EncodeToString(buf), nil
}

func normalizeTokenType(raw string) string {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" || strings.EqualFold(trimmed, "bearer") {
		return "Bearer"
	}
	return trimmed
}

func parseOAuthErrorBody(status int, body []byte, defaultCause error, secrets []string) error {
	var wire struct {
		Error            string `json:"error"`
		ErrorDescription string `json:"error_description"`
	}
	code := fmt.Sprintf("http_%d", status)
	desc := ""
	if err := json.Unmarshal(body, &wire); err == nil && strings.TrimSpace(wire.Error) != "" {
		code = scrubSecrets(strings.TrimSpace(wire.Error), secrets, true)
		desc = scrubSecrets(strings.TrimSpace(wire.ErrorDescription), secrets, true)
	} else if len(body) > 0 {
		collapsed := strings.Join(strings.Fields(string(body)), " ")
		if len(collapsed) > 200 {
			collapsed = collapsed[:200] + "..."
		}
		desc = scrubSecrets(collapsed, secrets, true)
	}
	cause := defaultCause
	switch strings.ToLower(wire.Error) {
	case "invalid_grant", "invalid_token":
		if errors.Is(defaultCause, ErrRefreshFailed) {
			cause = fmt.Errorf("%w: %w", ErrRefreshFailed, ErrTokenRevoked)
		}
	}
	return &OAuthError{
		Code:        code,
		Description: desc,
		StatusCode:  status,
		Cause:       cause,
	}
}

func classifyOAuthTransportErr(cause error, op string, err error, secrets []string) error {
	if err == nil {
		return nil
	}
	if errors.Is(err, ErrSSRFBlocked) {
		var oe *OAuthError
		if errors.As(err, &oe) {
			return oe
		}
		return &OAuthError{
			Code:        "ssrf_blocked",
			Description: "endpoint blocked by SSRF guard",
			Cause:       ErrSSRFBlocked,
		}
	}
	if errors.Is(err, ErrRedirectBlocked) {
		return &OAuthError{
			Code:        "redirect_blocked",
			Description: "redirect refused on OAuth endpoint",
			Cause:       ErrRedirectBlocked,
		}
	}
	var oe *OAuthError
	if errors.As(err, &oe) {
		return oe
	}
	if errors.Is(err, context.Canceled) {
		return context.Canceled
	}
	if errors.Is(err, context.DeadlineExceeded) {
		return &OAuthError{
			Code:        "timeout",
			Description: op + " timed out",
			Cause:       fmt.Errorf("%w: %w", cause, context.DeadlineExceeded),
		}
	}
	return &OAuthError{
		Code:        "transport_error",
		Description: scrubSecrets(op+": "+err.Error(), secrets, true),
		Cause:       cause,
	}
}

func scrubSecrets(text string, secrets []string, redactEmails bool) string {
	out := telemetry.ScrubString(text, redactEmails)
	for _, sec := range secrets {
		if len(sec) >= 4 && strings.Contains(out, sec) {
			out = strings.ReplaceAll(out, sec, telemetry.RedactedPlaceholder)
		}
		if len(sec) >= 4 {
			escaped := url.QueryEscape(sec)
			if escaped != sec && strings.Contains(out, escaped) {
				out = strings.ReplaceAll(out, escaped, telemetry.RedactedPlaceholder)
			}
		}
	}
	return out
}

func redactURLString(raw string) string {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil {
		return "[invalid-url]"
	}
	u.User = nil
	u.RawQuery = ""
	u.Fragment = ""
	return u.String()
}

func sanitizeSecretErr(err error) error {
	if err == nil {
		return nil
	}
	switch {
	case errors.Is(err, ports.ErrNotFound):
		return ports.ErrNotFound
	case errors.Is(err, ports.ErrInvalidSecretRef):
		return ports.ErrInvalidSecretRef
	case errors.Is(err, ports.ErrMissingAccount):
		return ports.ErrMissingAccount
	case errors.Is(err, context.Canceled):
		return context.Canceled
	case errors.Is(err, context.DeadlineExceeded):
		return context.DeadlineExceeded
	default:
		return errors.New("secret store operation failed")
	}
}
