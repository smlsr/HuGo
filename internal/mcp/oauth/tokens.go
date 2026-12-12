package mcpoauth

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"sync/atomic"
	"time"
	"unicode"

	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/codes"
	"go.opentelemetry.io/otel/trace"

	gen "github.com/hugo-ai/hugo/api/gen"
	mcphttp "github.com/hugo-ai/hugo/internal/mcp/http"
	"github.com/hugo-ai/hugo/internal/mcp/registry"
	"github.com/hugo-ai/hugo/pkg/ports"
)

const (
	// DefaultRefreshSkew proactively refreshes tokens expiring within 60 s.
	DefaultRefreshSkew = 60 * time.Second

	// DefaultRefreshTimeout bounds a single OAuth token refresh HTTP request.
	DefaultRefreshTimeout = 15 * time.Second

	// EventTopicMCPReconnectNeeded is the AsyncAPI topic emitted when an OAuth
	// refresh fails and operator re-sign-in is required.
	EventTopicMCPReconnectNeeded = string(gen.EventTypeMcpReconnectNeeded)
)

// StoredToken is the OAuth 2.1 credential record persisted in ports.Secrets
// (keychain:mcp/oauth/<account>/<server>). Secret fields are never logged or
// formatted by String()/LogValue().
type StoredToken struct {
	AccessToken             string    `json:"access_token"`
	TokenType               string    `json:"token_type,omitempty"`
	RefreshToken            string    `json:"refresh_token,omitempty"`
	Scope                   string    `json:"scope,omitempty"`
	ExpiresAt               time.Time `json:"expires_at,omitempty"`
	IssuedAt                time.Time `json:"issued_at,omitempty"`
	ClientID                string    `json:"client_id,omitempty"`
	ClientSecret            string    `json:"client_secret,omitempty"`
	TokenEndpointAuthMethod string    `json:"token_endpoint_auth_method,omitempty"`
	TokenEndpoint           string    `json:"token_endpoint,omitempty"`
	RevocationEndpoint      string    `json:"revocation_endpoint,omitempty"`
	Resource                string    `json:"resource,omitempty"`
	Issuer                  string    `json:"issuer,omitempty"`
	Revoked                 bool      `json:"revoked,omitempty"`
	SignInCardPosted        bool      `json:"sign_in_card_posted,omitempty"`
	Generation              int64     `json:"generation,omitempty"`
}

// IsExpired reports whether t has expired or will expire within skew at now.
func (t StoredToken) IsExpired(now time.Time, skew time.Duration) bool {
	if t.ExpiresAt.IsZero() {
		return false
	}
	return !now.Add(skew).Before(t.ExpiresAt)
}

// Usable reports whether t carries a non-revoked, non-empty, unexpired access token.
func (t StoredToken) Usable(now time.Time, skew time.Duration) bool {
	return !t.Revoked && strings.TrimSpace(t.AccessToken) != "" && !t.IsExpired(now, skew)
}

// LogValue implements slog.LogValuer without leaking access_token,
// refresh_token, or client_secret.
func (t StoredToken) LogValue() slog.Value {
	return slog.GroupValue(
		slog.String("token_type", normalizeTokenType(t.TokenType)),
		slog.String("client_id", t.ClientID),
		slog.Bool("has_access_token", t.AccessToken != ""),
		slog.Bool("has_refresh_token", t.RefreshToken != ""),
		slog.Bool("revoked", t.Revoked),
		slog.Int64("generation", t.Generation),
		slog.Time("expires_at", t.ExpiresAt),
	)
}

// String returns a redacted representation safe for formatting.
func (t StoredToken) String() string {
	return fmt.Sprintf("StoredToken{client_id=%q, revoked=%t, gen=%d, has_access=%t, has_refresh=%t}",
		t.ClientID, t.Revoked, t.Generation, t.AccessToken != "", t.RefreshToken != "")
}

// SignInCard describes the single operator-facing sign-in card posted when an
// MCP server's OAuth token refresh fails or its token is revoked.
type SignInCard struct {
	AccountID  string             `json:"account_id"`
	ServerID   string             `json:"server_id"`
	ServerName string             `json:"server_name"`
	Placement  registry.Placement `json:"placement"`
	Action     string             `json:"action"` // "sign_in"
	State      string             `json:"state"`  // "auth_expired"
	Reason     string             `json:"reason"` // bounded safe code ("refresh_failed" | "token_revoked")
	CreatedAt  time.Time          `json:"created_at"`
}

// SignInCardPoster delivers sign-in cards to the UI / conversation surface.
type SignInCardPoster interface {
	PostSignInCard(ctx context.Context, card SignInCard) error
}

// SignInCardPosterFunc adapts a function into a SignInCardPoster.
type SignInCardPosterFunc func(ctx context.Context, card SignInCard) error

// PostSignInCard invokes f(ctx, card).
func (f SignInCardPosterFunc) PostSignInCard(ctx context.Context, card SignInCard) error {
	return f(ctx, card)
}

// TokenRequest identifies the MCP server whose OAuth token is being accessed or refreshed.
type TokenRequest struct {
	AccountID  string
	ServerID   string
	ServerName string
	Placement  registry.Placement
	DeviceID   string
	SecretRef  string // optional override; defaults to TokenSecretRef(AccountID, ServerID)
}

// TokenSecretRef builds the canonical OS-keychain secret reference for an MCP
// server's OAuth token record: "keychain:mcp/oauth/<accountID>/<serverID>".
func TokenSecretRef(accountID, serverID string) (string, error) {
	if err := validateRefSegment(accountID); err != nil {
		return "", fmt.Errorf("%w: invalid account_id for token secret ref", ports.ErrInvalidSecretRef)
	}
	if err := validateRefSegment(serverID); err != nil {
		return "", fmt.Errorf("%w: invalid server_id for token secret ref", ports.ErrInvalidSecretRef)
	}
	ref := fmt.Sprintf("keychain:mcp/oauth/%s/%s", accountID, serverID)
	if _, err := ports.ParseSecretRef(ref); err != nil {
		return "", err
	}
	return ref, nil
}

func validateRefSegment(seg string) error {
	if seg == "" || seg != strings.TrimSpace(seg) || strings.Contains(seg, "/") || seg == "." || seg == ".." {
		return ports.ErrInvalidSecretRef
	}
	for _, r := range seg {
		if unicode.IsSpace(r) || unicode.IsControl(r) || r == ':' {
			return ports.ErrInvalidSecretRef
		}
	}
	return nil
}

// TokenOption configures a TokenManager.
type TokenOption func(*TokenManager)

// WithTokenHTTPClient overrides the *http.Client used for token refresh and
// revocation requests. The client is shallow-copied and hardened with SSRF and
// no-redirect policies.
func WithTokenHTTPClient(c *http.Client) TokenOption {
	return func(m *TokenManager) {
		if c != nil {
			m.baseHTTPClient = c
		}
	}
}

// WithTokenClock injects a controllable ports.Clock for deterministic expiry tests.
func WithTokenClock(c ports.Clock) TokenOption {
	return func(m *TokenManager) {
		if c != nil {
			m.clock = c
		}
	}
}

// WithRefreshSkew overrides DefaultRefreshSkew (60 s).
func WithRefreshSkew(d time.Duration) TokenOption {
	return func(m *TokenManager) {
		if d >= 0 {
			m.refreshSkew = d
		}
	}
}

// WithRefreshTimeout overrides DefaultRefreshTimeout (15 s).
func WithRefreshTimeout(d time.Duration) TokenOption {
	return func(m *TokenManager) {
		if d > 0 {
			m.refreshTimeout = d
		}
	}
}

// WithLockDir configures the directory holding per-server flock files for
// cross-process single-flight token refresh.
func WithLockDir(dir string) TokenOption {
	return func(m *TokenManager) {
		m.lockDir = strings.TrimSpace(dir)
	}
}

// WithSignInCardPoster registers the sink invoked once per outage when OAuth
// token refresh fails or a token is revoked.
func WithSignInCardPoster(p SignInCardPoster) TokenOption {
	return func(m *TokenManager) {
		m.cardPoster = p
	}
}

// WithTokenBus injects ports.Bus for publishing mcp.reconnect.needed events
// with state="auth_expired" on refresh failure.
func WithTokenBus(b ports.Bus) TokenOption {
	return func(m *TokenManager) {
		m.bus = b
	}
}

// WithTokenLogger injects the structured logger for mcp.mcp_oauth events.
func WithTokenLogger(l *slog.Logger) TokenOption {
	return func(m *TokenManager) {
		m.logger = l
	}
}

// WithTokenTracer injects an OpenTelemetry tracer for token lifecycle spans.
func WithTokenTracer(tr trace.Tracer) TokenOption {
	return func(m *TokenManager) {
		if tr != nil {
			m.tracer = tr
		}
	}
}

// WithTokenAllowPrivateEndpoints explicitly permits private/loopback IPs and
// HTTP for token refresh/revocation endpoints (for local fakes and tests).
func WithTokenAllowPrivateEndpoints(allow bool) TokenOption {
	return func(m *TokenManager) {
		m.allowPrivate = allow
	}
}

type flightCall struct {
	done chan struct{}
	tok  *StoredToken
	err  error
}

type cardLatchKey struct {
	accountID string
	serverID  string
}

type cardLatchState struct {
	posterSent bool
	busSent    bool
	posted     bool
}

// TokenManager manages keychain persistence via ports.Secrets, in-process and
// cross-process single-flight refresh, one-card-per-outage sign-in card
// emission, and authenticated mcphttp session creation.
type TokenManager struct {
	secrets        ports.Secrets
	baseHTTPClient *http.Client
	clock          ports.Clock
	refreshSkew    time.Duration
	refreshTimeout time.Duration
	lockDir        string
	cardPoster     SignInCardPoster
	bus            ports.Bus
	logger         *slog.Logger
	tracer         trace.Tracer
	allowPrivate   bool
	eventSeq       atomic.Int64

	flightMu sync.Mutex
	flights  map[string]*flightCall

	cardMu     sync.Mutex
	cardStates map[cardLatchKey]*cardLatchState
}

// NewTokenManager constructs a TokenManager backed by secrets.
func NewTokenManager(secrets ports.Secrets, opts ...TokenOption) *TokenManager {
	m := &TokenManager{
		secrets:        secrets,
		clock:          ports.RealClock{},
		refreshSkew:    DefaultRefreshSkew,
		refreshTimeout: DefaultRefreshTimeout,
		tracer:         otel.Tracer("github.com/hugo-ai/hugo/internal/mcp/oauth"),
		flights:        make(map[string]*flightCall),
		cardStates:     make(map[cardLatchKey]*cardLatchState),
	}
	for _, opt := range opts {
		if opt != nil {
			opt(m)
		}
	}
	return m
}

// SaveToken persists tok in ports.Secrets under req's keychain reference and
// resets any active sign-in card latch when tok carries a valid access token.
func (m *TokenManager) SaveToken(ctx context.Context, req TokenRequest, tok StoredToken) error {
	if ctx == nil {
		ctx = context.Background()
	}
	if m.secrets == nil {
		return fmt.Errorf("%w: secrets store is required", ports.ErrInvalidInput)
	}
	ref, acct, serverID, err := resolveTokenRef(ctx, req)
	if err != nil {
		return err
	}
	tok.TokenType = normalizeTokenType(tok.TokenType)
	if tok.Generation <= 0 {
		tok.Generation = 1
	}
	if !tok.Revoked && strings.TrimSpace(tok.AccessToken) != "" {
		tok.SignInCardPosted = false
	}
	if err := saveStoredToken(ctx, m.secrets, ref, tok); err != nil {
		return err
	}
	if !tok.Revoked && strings.TrimSpace(tok.AccessToken) != "" {
		m.ResetSignInCard(acct, serverID)
	}
	return nil
}

// LoadToken reads the StoredToken for req from ports.Secrets.
func (m *TokenManager) LoadToken(ctx context.Context, req TokenRequest) (*StoredToken, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if m.secrets == nil {
		return nil, fmt.Errorf("%w: secrets store is required", ports.ErrInvalidInput)
	}
	ref, _, _, err := resolveTokenRef(ctx, req)
	if err != nil {
		return nil, err
	}
	return loadStoredToken(ctx, m.secrets, ref)
}

// ResetSignInCard clears the one-card latch for (accountID, serverID) after a
// successful sign-in or recovery.
func (m *TokenManager) ResetSignInCard(accountID, serverID string) {
	key := cardLatchKey{
		accountID: strings.TrimSpace(accountID),
		serverID:  strings.TrimSpace(serverID),
	}
	m.cardMu.Lock()
	delete(m.cardStates, key)
	m.cardMu.Unlock()
}

// EnsureValidToken returns a valid, non-revoked access token for req. If the
// stored token is expired (or within RefreshSkew), EnsureValidToken coordinates
// an in-process and cross-process single-flight refresh so concurrent callers
// perform exactly one refresh request. On refresh failure, at most one
// SignInCard is posted per outage.
func (m *TokenManager) EnsureValidToken(ctx context.Context, req TokenRequest) (*StoredToken, error) {
	return m.ensureToken(ctx, req, "")
}

// ForceRefresh triggers a single-flight refresh when the remote MCP server
// rejected failedAccessToken with HTTP 401. If another goroutine or process has
// already rotated past failedAccessToken, the newer token is returned without a
// duplicate refresh request.
func (m *TokenManager) ForceRefresh(ctx context.Context, req TokenRequest, failedAccessToken string) (*StoredToken, error) {
	return m.ensureToken(ctx, req, strings.TrimSpace(failedAccessToken))
}

func (m *TokenManager) ensureToken(ctx context.Context, req TokenRequest, rejectedAccessToken string) (*StoredToken, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if m.secrets == nil {
		return nil, fmt.Errorf("%w: secrets store is required", ports.ErrInvalidInput)
	}
	ref, acct, serverID, err := resolveTokenRef(ctx, req)
	if err != nil {
		return nil, err
	}
	req.AccountID = acct
	req.ServerID = serverID
	req.SecretRef = ref

	tok, err := loadStoredToken(ctx, m.secrets, ref)
	if err != nil {
		return nil, err
	}

	now := m.clock.Now().UTC()
	if tok.Revoked {
		if tok.SignInCardPosted {
			return nil, ErrTokenRevoked
		}
		return m.singleFlightRefresh(ctx, req, rejectedAccessToken)
	}
	if tok.Usable(now, m.refreshSkew) && (rejectedAccessToken == "" || tok.AccessToken != rejectedAccessToken) {
		return tok, nil
	}

	return m.singleFlightRefresh(ctx, req, rejectedAccessToken)
}

func (m *TokenManager) singleFlightRefresh(ctx context.Context, req TokenRequest, rejectedAccessToken string) (*StoredToken, error) {
	key := req.SecretRef

	m.flightMu.Lock()
	if active, ok := m.flights[key]; ok {
		m.flightMu.Unlock()
		select {
		case <-active.done:
			if active.err != nil {
				return nil, active.err
			}
			cp := *active.tok
			return &cp, nil
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}

	call := &flightCall{done: make(chan struct{})}
	m.flights[key] = call
	m.flightMu.Unlock()

	go func() {
		// Detach from the first caller's cancellation so a single canceled
		// waiter cannot abort a shared refresh for other concurrent callers.
		refreshCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), m.refreshTimeout)
		defer cancel()

		tok, err := m.executeLockedRefresh(refreshCtx, req, rejectedAccessToken)
		call.tok = tok
		call.err = err

		m.flightMu.Lock()
		delete(m.flights, key)
		m.flightMu.Unlock()
		close(call.done)
	}()

	select {
	case <-call.done:
		if call.err != nil {
			return nil, call.err
		}
		cp := *call.tok
		return &cp, nil
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

func (m *TokenManager) executeLockedRefresh(ctx context.Context, req TokenRequest, rejectedAccessToken string) (*StoredToken, error) {
	ctx, span := m.tracer.Start(ctx, "mcp.oauth.refresh")
	defer span.End()

	fl, err := acquireFileLock(ctx, m.lockDir, req.SecretRef)
	if err != nil {
		span.RecordError(err)
		span.SetStatus(codes.Error, "lock_failed")
		return nil, err
	}
	defer fl.release()

	// Double-checked re-read after acquiring the cross-process lock: if another
	// process just refreshed and stored a new token, reuse it with zero extra
	// HTTP refresh calls.
	latest, err := loadStoredToken(ctx, m.secrets, req.SecretRef)
	if err != nil {
		span.RecordError(err)
		span.SetStatus(codes.Error, "load_failed")
		return nil, err
	}

	now := m.clock.Now().UTC()
	if latest.Revoked {
		if posted := m.postSignInCardOnce(ctx, req, "token_revoked", latest.SignInCardPosted); posted && !latest.SignInCardPosted {
			updated := *latest
			updated.SignInCardPosted = true
			_ = saveStoredToken(ctx, m.secrets, req.SecretRef, updated)
		}
		return nil, ErrTokenRevoked
	}
	if latest.Usable(now, m.refreshSkew) && (rejectedAccessToken == "" || latest.AccessToken != rejectedAccessToken) {
		return latest, nil
	}

	if strings.TrimSpace(latest.RefreshToken) == "" || strings.TrimSpace(latest.TokenEndpoint) == "" {
		revoked := *latest
		revoked.AccessToken = ""
		revoked.RefreshToken = ""
		revoked.Revoked = true
		revoked.Generation++
		posted := m.postSignInCardOnce(ctx, req, "refresh_failed", latest.SignInCardPosted)
		if posted {
			revoked.SignInCardPosted = true
		}
		_ = saveStoredToken(ctx, m.secrets, req.SecretRef, revoked)
		m.logEvent(ctx, req.AccountID, "", "", req.ServerID, "refresh_missing_grant", "refresh")
		span.SetStatus(codes.Error, "missing_refresh_token")
		return nil, ErrRefreshFailed
	}

	form := url.Values{}
	form.Set("grant_type", "refresh_token")
	form.Set("refresh_token", latest.RefreshToken)
	if latest.ClientID != "" {
		form.Set("client_id", latest.ClientID)
	}
	if latest.Resource != "" {
		form.Set("resource", latest.Resource)
	}

	secretsToScrub := []string{latest.AccessToken, latest.RefreshToken, latest.ClientSecret}
	tr, err := postTokenEndpoint(
		ctx,
		m.baseHTTPClient,
		m.allowPrivate,
		m.refreshTimeout,
		latest.TokenEndpoint,
		form,
		latest.ClientID,
		latest.ClientSecret,
		latest.TokenEndpointAuthMethod,
		ErrRefreshFailed,
		secretsToScrub,
	)
	if err != nil {
		reason := "refresh_failed"
		if errors.Is(err, ErrTokenRevoked) {
			reason = "token_revoked"
		}
		posted := m.postSignInCardOnce(ctx, req, reason, latest.SignInCardPosted)
		if errors.Is(err, ErrTokenRevoked) {
			revoked := *latest
			revoked.AccessToken = ""
			revoked.RefreshToken = ""
			revoked.Revoked = true
			revoked.Generation++
			if posted {
				revoked.SignInCardPosted = true
			}
			_ = saveStoredToken(ctx, m.secrets, req.SecretRef, revoked)
		} else if posted && !latest.SignInCardPosted {
			updated := *latest
			updated.SignInCardPosted = true
			_ = saveStoredToken(ctx, m.secrets, req.SecretRef, updated)
		}
		m.logEvent(ctx, req.AccountID, "", "", req.ServerID, reason, "refresh")
		span.RecordError(err)
		span.SetStatus(codes.Error, reason)
		return nil, err
	}

	refreshedAt := m.clock.Now().UTC()
	next := *latest
	next.AccessToken = tr.AccessToken
	next.TokenType = normalizeTokenType(tr.TokenType)
	if tr.RefreshToken != "" {
		next.RefreshToken = tr.RefreshToken
	}
	if strings.TrimSpace(tr.Scope) != "" {
		next.Scope = strings.TrimSpace(tr.Scope)
	}
	next.IssuedAt = refreshedAt
	if tr.ExpiresIn > 0 {
		next.ExpiresAt = refreshedAt.Add(time.Duration(tr.ExpiresIn) * time.Second)
	} else {
		next.ExpiresAt = time.Time{}
	}
	next.Revoked = false
	next.SignInCardPosted = false
	next.Generation = latest.Generation + 1

	if err := saveStoredToken(ctx, m.secrets, req.SecretRef, next); err != nil {
		span.RecordError(err)
		span.SetStatus(codes.Error, "save_failed")
		return nil, err
	}
	m.ResetSignInCard(req.AccountID, req.ServerID)
	m.logEvent(ctx, req.AccountID, "", "", req.ServerID, "refreshed", "refresh")
	return &next, nil
}

// Revoke revokes the stored access and refresh tokens at revocation_endpoint
// (RFC 7009) when configured, then overwrites the keychain entry with a revoked
// tombstone so no secret material remains usable.
func (m *TokenManager) Revoke(ctx context.Context, req TokenRequest) error {
	if ctx == nil {
		ctx = context.Background()
	}
	if m.secrets == nil {
		return fmt.Errorf("%w: secrets store is required", ports.ErrInvalidInput)
	}
	ref, acct, serverID, err := resolveTokenRef(ctx, req)
	if err != nil {
		return err
	}

	tok, err := loadStoredToken(ctx, m.secrets, ref)
	if err != nil {
		if errors.Is(err, ports.ErrNotFound) {
			return nil
		}
		return err
	}

	if strings.TrimSpace(tok.RevocationEndpoint) != "" {
		for _, pair := range []struct {
			token string
			hint  string
		}{
			{tok.RefreshToken, "refresh_token"},
			{tok.AccessToken, "access_token"},
		} {
			if strings.TrimSpace(pair.token) == "" {
				continue
			}
			_ = m.postRevoke(ctx, tok, pair.token, pair.hint)
		}
	}

	tombstone := StoredToken{
		ClientID:           tok.ClientID,
		TokenEndpoint:      tok.TokenEndpoint,
		RevocationEndpoint: tok.RevocationEndpoint,
		Resource:           tok.Resource,
		Issuer:             tok.Issuer,
		Revoked:            true,
		Generation:         tok.Generation + 1,
	}
	if err := saveStoredToken(ctx, m.secrets, ref, tombstone); err != nil {
		return err
	}
	m.logEvent(ctx, acct, "", "", serverID, "revoked", "revoke")
	return nil
}

func (m *TokenManager) postRevoke(ctx context.Context, tok *StoredToken, tokenVal, hint string) error {
	if _, err := validateEndpointURL(tok.RevocationEndpoint, m.allowPrivate); err != nil {
		return err
	}
	form := url.Values{}
	form.Set("token", tokenVal)
	form.Set("token_type_hint", hint)
	if tok.ClientID != "" {
		form.Set("client_id", tok.ClientID)
	}
	useBasic := false
	if tok.ClientSecret != "" {
		if strings.EqualFold(strings.TrimSpace(tok.TokenEndpointAuthMethod), "client_secret_basic") {
			useBasic = true
		} else {
			form.Set("client_secret", tok.ClientSecret)
		}
	}

	reqCtx, cancel := context.WithTimeout(ctx, m.refreshTimeout)
	defer cancel()

	req, err := http.NewRequestWithContext(reqCtx, http.MethodPost, tok.RevocationEndpoint, strings.NewReader(form.Encode()))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	if useBasic {
		creds := url.QueryEscape(tok.ClientID) + ":" + url.QueryEscape(tok.ClientSecret)
		req.Header.Set("Authorization", "Basic "+base64.StdEncoding.EncodeToString([]byte(creds)))
	}

	client := buildOAuthHTTPClient(m.baseHTTPClient, m.allowPrivate, false)
	resp, err := client.Do(req)
	if err != nil {
		return err
	}
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, maxErrorBodyBytes))
	_ = resp.Body.Close()
	return nil
}

// postSignInCardOnce emits at most one SignInCard (and optional Bus event) per
// outage across both in-process retries and cross-process persisted state.
// Returns true when all configured sinks have succeeded (or already succeeded).
func (m *TokenManager) postSignInCardOnce(ctx context.Context, req TokenRequest, reason string, persistedPosted bool) bool {
	if persistedPosted {
		return true
	}
	key := cardLatchKey{accountID: req.AccountID, serverID: req.ServerID}

	m.cardMu.Lock()
	st := m.cardStates[key]
	if st == nil {
		st = &cardLatchState{}
		m.cardStates[key] = st
	}
	if st.posted {
		m.cardMu.Unlock()
		return true
	}
	needPoster := m.cardPoster != nil && !st.posterSent
	needBus := m.bus != nil && !st.busSent
	if !needPoster && !needBus {
		st.posted = true
		m.cardMu.Unlock()
		return true
	}
	m.cardMu.Unlock()

	now := m.clock.Now().UTC()
	serverName := strings.TrimSpace(req.ServerName)
	if serverName == "" {
		serverName = req.ServerID
	}
	placement := req.Placement
	if placement == "" {
		placement = registry.RunsOnHost
	}
	card := SignInCard{
		AccountID:  req.AccountID,
		ServerID:   req.ServerID,
		ServerName: serverName,
		Placement:  placement,
		Action:     mcphttp.FixActionSignIn,
		State:      "auth_expired",
		Reason:     reason,
		CreatedAt:  now,
	}

	posterOK := !needPoster
	if needPoster {
		if err := m.cardPoster.PostSignInCard(ctx, card); err == nil {
			posterOK = true
		}
	}
	busOK := !needBus
	if needBus {
		if err := m.publishSignInEvent(ctx, req, card); err == nil {
			busOK = true
		}
	}

	m.cardMu.Lock()
	cur := m.cardStates[key]
	if cur != nil {
		if needPoster && posterOK {
			cur.posterSent = true
		}
		if needBus && busOK {
			cur.busSent = true
		}
		if cur.posterSent || m.cardPoster == nil {
			if cur.busSent || m.bus == nil {
				cur.posted = true
			}
		}
		posted := cur.posted
		m.cardMu.Unlock()
		if posted {
			m.logEvent(ctx, req.AccountID, "", "", req.ServerID, "sign_in_card_posted", "refresh")
		}
		return posted
	}
	m.cardMu.Unlock()
	return false
}

func (m *TokenManager) publishSignInEvent(ctx context.Context, req TokenRequest, card SignInCard) error {
	if m.bus == nil {
		return nil
	}
	deviceID := strings.TrimSpace(req.DeviceID)
	if deviceID == "" {
		deviceID = req.ServerID
	}
	env := gen.EventEnvelope{
		Type:      EventTopicMCPReconnectNeeded,
		AccountID: card.AccountID,
		DeviceID:  deviceID,
		Seq:       m.eventSeq.Add(1),
		Fence:     0,
		At:        card.CreatedAt.UTC(),
	}
	ev := gen.McpReconnectNeededEvent{
		ServerID: card.ServerID,
		State:    card.State,
		Name:     card.ServerName,
		Reason:   card.Reason,
	}
	payload, err := gen.EncodeEventEnvelope(env, ev)
	if err != nil {
		return fmt.Errorf("mcp oauth: encode mcp.reconnect.needed: %w", err)
	}
	return m.bus.Publish(ctx, EventTopicMCPReconnectNeeded, payload)
}

func (m *TokenManager) logEvent(ctx context.Context, accountID, botID, runID, serverID, outcome, op string) {
	emitLog(ctx, m.logger, accountID, botID, runID, serverID, outcome, op)
}

// --- mcphttp & registry.Manager integration ---

// Connect opens an OAuth-authenticated MCP session to cfg using mcphttp.Connect.
// It resolves or refreshes the OAuth bearer token via TokenManager and retries
// once with a single-flight refresh if the remote server rejects the token with
// HTTP 401.
func (m *TokenManager) Connect(ctx context.Context, cfg registry.ServerConfig, baseHeaders map[string]string, httpOpts ...mcphttp.Option) (*Session, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	acct := strings.TrimSpace(cfg.AccountID)
	if acct == "" {
		if ctxAcct, ok := ports.AccountFromContext(ctx); ok {
			acct = ctxAcct
		}
	}
	req := TokenRequest{
		AccountID:  acct,
		ServerID:   cfg.ID,
		ServerName: cfg.Name,
		Placement:  cfg.RunsOn,
	}

	s := &Session{
		tokens:      m,
		cfg:         cfg.Clone(),
		tokenReq:    req,
		baseHeaders: cloneStringMap(baseHeaders),
		httpOpts:    append([]mcphttp.Option(nil), httpOpts...),
	}
	if err := s.connectOrRefresh(ctx); err != nil {
		return nil, err
	}
	return s, nil
}

// NewDialer returns a registry.Dialer that transparently authenticates remote
// MCP servers with stored OAuth 2.1 tokens (falling back to plain mcphttp.Connect
// when no OAuth token is stored or an explicit Authorization header is already
// supplied).
func (m *TokenManager) NewDialer(httpOpts ...mcphttp.Option) registry.Dialer {
	baseOpts := append([]mcphttp.Option(nil), httpOpts...)
	return func(ctx context.Context, cfg registry.ServerConfig, _ map[string]string, headers map[string]string) (ports.MCPSession, error) {
		if hasAuthorizationHeader(headers) {
			opts := append(append([]mcphttp.Option(nil), baseOpts...), mcphttp.WithHeaders(headers))
			return mcphttp.Connect(ctx, cfg, opts...)
		}
		acct := strings.TrimSpace(cfg.AccountID)
		if acct == "" {
			if ctxAcct, ok := ports.AccountFromContext(ctx); ok {
				acct = ctxAcct
			}
		}
		if acct != "" && strings.TrimSpace(cfg.ID) != "" && m.secrets != nil {
			_, err := m.LoadToken(ctx, TokenRequest{AccountID: acct, ServerID: cfg.ID})
			if err == nil {
				return m.Connect(ctx, cfg, headers, baseOpts...)
			}
			if !errors.Is(err, ports.ErrNotFound) {
				return nil, err
			}
		}
		opts := append(append([]mcphttp.Option(nil), baseOpts...), mcphttp.WithHeaders(headers))
		return mcphttp.Connect(ctx, cfg, opts...)
	}
}

// Session wraps an *mcphttp.Session with automatic single-flight OAuth token
// refresh before calls and transparent single-retry on HTTP 401. It implements
// ports.MCPSession and is safe for concurrent use.
type Session struct {
	tokens      *TokenManager
	cfg         registry.ServerConfig
	tokenReq    TokenRequest
	baseHeaders map[string]string
	httpOpts    []mcphttp.Option

	mu            sync.Mutex
	closed        bool
	inner         *mcphttp.Session
	activeToken   string
	activeExpires time.Time
}

var _ ports.MCPSession = (*Session)(nil)

func (s *Session) connectOrRefresh(ctx context.Context) error {
	tok, err := s.tokens.EnsureValidToken(ctx, s.tokenReq)
	if err != nil {
		return err
	}
	sess, err := s.dialWithToken(ctx, tok)
	if err != nil {
		if isHTTP401(err) {
			refreshed, rErr := s.tokens.ForceRefresh(ctx, s.tokenReq, tok.AccessToken)
			if rErr != nil {
				return rErr
			}
			sess, err = s.dialWithToken(ctx, refreshed)
			if err != nil {
				return err
			}
			tok = refreshed
		} else {
			return err
		}
	}

	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		_ = sess.Close()
		return ports.ErrMCPSessionClosed
	}
	old := s.inner
	s.inner = sess
	s.activeToken = tok.AccessToken
	s.activeExpires = tok.ExpiresAt
	s.mu.Unlock()
	if old != nil {
		_ = old.Close()
	}
	return nil
}

func (s *Session) dialWithToken(ctx context.Context, tok *StoredToken) (*mcphttp.Session, error) {
	hdrs := cloneStringMap(s.baseHeaders)
	if hdrs == nil {
		hdrs = make(map[string]string, 1)
	}
	hdrs["Authorization"] = normalizeTokenType(tok.TokenType) + " " + tok.AccessToken
	opts := make([]mcphttp.Option, 0, len(s.httpOpts)+1)
	opts = append(opts, s.httpOpts...)
	opts = append(opts, mcphttp.WithHeaders(hdrs))
	return mcphttp.Connect(ctx, s.cfg, opts...)
}

func (s *Session) currentSession(ctx context.Context) (*mcphttp.Session, string, error) {
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return nil, "", ports.ErrMCPSessionClosed
	}
	inner := s.inner
	activeTok := s.activeToken
	activeExp := s.activeExpires
	s.mu.Unlock()

	now := s.tokens.clock.Now().UTC()
	needsCheck := inner == nil || activeTok == "" || (!activeExp.IsZero() && !now.Add(s.tokens.refreshSkew).Before(activeExp))
	if !needsCheck {
		return inner, activeTok, nil
	}

	tok, err := s.tokens.EnsureValidToken(ctx, s.tokenReq)
	if err != nil {
		return nil, "", err
	}
	if inner != nil && tok.AccessToken == activeTok {
		return inner, activeTok, nil
	}

	return s.reconnectWithToken(ctx, tok)
}

func (s *Session) reconnectWithToken(ctx context.Context, tok *StoredToken) (*mcphttp.Session, string, error) {
	sess, err := s.dialWithToken(ctx, tok)
	if err != nil {
		return nil, "", err
	}
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		_ = sess.Close()
		return nil, "", ports.ErrMCPSessionClosed
	}
	// If another goroutine already installed this exact token while we dialed,
	// keep the existing session and close the redundant one.
	if s.inner != nil && s.activeToken == tok.AccessToken {
		existing := s.inner
		existingTok := s.activeToken
		s.mu.Unlock()
		_ = sess.Close()
		return existing, existingTok, nil
	}
	old := s.inner
	s.inner = sess
	s.activeToken = tok.AccessToken
	s.activeExpires = tok.ExpiresAt
	s.mu.Unlock()
	if old != nil {
		_ = old.Close()
	}
	return sess, tok.AccessToken, nil
}

func (s *Session) isClosed() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.closed
}

func withAuthRetry[T any](ctx context.Context, s *Session, fn func(inner *mcphttp.Session) (T, error)) (T, error) {
	var zero T
	inner, usedTok, err := s.currentSession(ctx)
	if err != nil {
		return zero, err
	}
	res, err := fn(inner)
	if err == nil {
		return res, nil
	}
	if errors.Is(err, ports.ErrMCPSessionClosed) && !s.isClosed() {
		// Another goroutine rotated the underlying session after a token refresh.
		inner, usedTok, err = s.currentSession(ctx)
		if err != nil {
			return zero, err
		}
		res, err = fn(inner)
		if err == nil {
			return res, nil
		}
	}
	if !isHTTP401(err) {
		return res, err
	}

	refreshed, rErr := s.tokens.ForceRefresh(ctx, s.tokenReq, usedTok)
	if rErr != nil {
		return zero, rErr
	}
	inner, _, err = s.reconnectWithToken(ctx, refreshed)
	if err != nil {
		return zero, err
	}
	return fn(inner)
}

// Tools lists tools from the remote MCP server, refreshing the OAuth token on expiry or 401.
func (s *Session) Tools(ctx context.Context) ([]ports.MCPTool, error) {
	return withAuthRetry(ctx, s, func(inner *mcphttp.Session) ([]ports.MCPTool, error) {
		return inner.Tools(ctx)
	})
}

// Call invokes a remote MCP tool, refreshing the OAuth token on expiry or 401.
func (s *Session) Call(ctx context.Context, name string, args map[string]any) (*ports.MCPToolResult, error) {
	return withAuthRetry(ctx, s, func(inner *mcphttp.Session) (*ports.MCPToolResult, error) {
		return inner.Call(ctx, name, args)
	})
}

// Resources lists resources from the remote MCP server.
func (s *Session) Resources(ctx context.Context) ([]ports.MCPResource, error) {
	return withAuthRetry(ctx, s, func(inner *mcphttp.Session) ([]ports.MCPResource, error) {
		return inner.Resources(ctx)
	})
}

// ReadResource reads a resource from the remote MCP server.
func (s *Session) ReadResource(ctx context.Context, uri string) ([]ports.MCPResourceContents, error) {
	return withAuthRetry(ctx, s, func(inner *mcphttp.Session) ([]ports.MCPResourceContents, error) {
		return inner.ReadResource(ctx, uri)
	})
}

// Prompts lists prompt templates from the remote MCP server.
func (s *Session) Prompts(ctx context.Context) ([]ports.MCPPrompt, error) {
	return withAuthRetry(ctx, s, func(inner *mcphttp.Session) ([]ports.MCPPrompt, error) {
		return inner.Prompts(ctx)
	})
}

// Close closes the underlying MCP HTTP session. Safe to call multiple times.
func (s *Session) Close() error {
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return nil
	}
	s.closed = true
	inner := s.inner
	s.inner = nil
	s.mu.Unlock()
	if inner != nil {
		return inner.Close()
	}
	return nil
}

// --- Secret persistence helpers ---

func resolveTokenRef(ctx context.Context, req TokenRequest) (ref, acct, serverID string, err error) {
	acct = strings.TrimSpace(req.AccountID)
	if acct == "" {
		if ctxAcct, ok := ports.AccountFromContext(ctx); ok {
			acct = ctxAcct
		}
	}
	serverID = strings.TrimSpace(req.ServerID)
	if custom := strings.TrimSpace(req.SecretRef); custom != "" {
		if _, err := ports.ParseSecretRef(custom); err != nil {
			return "", "", "", err
		}
		return custom, acct, serverID, nil
	}
	ref, err = TokenSecretRef(acct, serverID)
	if err != nil {
		return "", "", "", err
	}
	return ref, acct, serverID, nil
}

func saveStoredToken(ctx context.Context, store ports.Secrets, ref string, tok StoredToken) error {
	raw, err := json.Marshal(tok)
	if err != nil {
		return fmt.Errorf("mcp oauth: marshal token record: %w", err)
	}
	if err := store.Put(ctx, ref, string(raw)); err != nil {
		return fmt.Errorf("mcp oauth: store token in secrets: %w", sanitizeSecretErr(err))
	}
	return nil
}

func loadStoredToken(ctx context.Context, store ports.Secrets, ref string) (*StoredToken, error) {
	raw, err := store.Get(ctx, ref)
	if err != nil {
		return nil, fmt.Errorf("mcp oauth: load token from secrets: %w", sanitizeSecretErr(err))
	}
	var tok StoredToken
	if err := json.Unmarshal([]byte(raw), &tok); err != nil {
		return nil, fmt.Errorf("mcp oauth: stored token record is malformed: %w", ports.ErrInvalidInput)
	}
	return &tok, nil
}

func isHTTP401(err error) bool {
	if te, ok := mcphttp.AsTransportError(err); ok {
		return te.Class == mcphttp.ErrorClassAuthRequired && te.StatusCode == http.StatusUnauthorized
	}
	return errors.Is(err, mcphttp.ErrAuthRequired)
}

func hasAuthorizationHeader(headers map[string]string) bool {
	for k, v := range headers {
		if strings.EqualFold(strings.TrimSpace(k), "authorization") && strings.TrimSpace(v) != "" {
			return true
		}
	}
	return false
}

func cloneStringMap(in map[string]string) map[string]string {
	if len(in) == 0 {
		return nil
	}
	cp := make(map[string]string, len(in))
	for k, v := range in {
		cp[k] = v
	}
	return cp
}
