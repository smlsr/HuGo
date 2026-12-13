// Package web implements HUGO's browser OIDC sign-in start/callback handlers
// (`ssoStart`, `ssoCallback`), EdDSA session/chooser token issuance, and
// rotating refresh token exchange (`refreshSession`) over `ssokit`
// (`docs/spec/AUTH-TENANCY.md`, ticket AUTH-START-CB).
package web

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"strings"
	"time"

	openapi_types "github.com/oapi-codegen/runtime/types"
	"github.com/ttec-digital-humanify/ssokit"
	"github.com/ttec-digital-humanify/ssokit/link"
	ssooidc "github.com/ttec-digital-humanify/ssokit/oidc"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"

	"github.com/hugo-ai/hugo/api/gen"
	"github.com/hugo-ai/hugo/cmd/hugo/dev"
	"github.com/hugo-ai/hugo/internal/auth/directory"
	"github.com/hugo-ai/hugo/internal/auth/kit"
	"github.com/hugo-ai/hugo/internal/buildinfo"
	"github.com/hugo-ai/hugo/internal/store/approvals"
	"github.com/hugo-ai/hugo/internal/httpx"
	corestore "github.com/hugo-ai/hugo/internal/store/core"
	"github.com/hugo-ai/hugo/pkg/ports"
)

const (
	// DefaultAccessTTL is the 15-minute access JWT lifetime per AUTH-TENANCY.md.
	DefaultAccessTTL = 15 * time.Minute

	// DefaultRefreshTTL is the rolling refresh token lifetime stored in sessions.
	DefaultRefreshTTL = 30 * 24 * time.Hour

	// DefaultChooserTTL is the 5-minute signed chooser ticket lifetime.
	DefaultChooserTTL = 5 * time.Minute

	// TokenUseSession marks production/local EdDSA session access JWTs issued
	// by the authentication service (distinct from `test_session` dev tokens).
	TokenUseSession = "session"

	// TokenUseChooser marks short-lived EdDSA multi-account chooser tickets.
	TokenUseChooser = "chooser"

	// RefreshCookieName is the HttpOnly cookie carrying the rotating refresh token.
	RefreshCookieName = "hugo_refresh"

	// ReturnCookieName is the signed HttpOnly cookie binding a validated
	// post-login `return_to` destination across API replicas during browser SSO.
	ReturnCookieName = "hugo_sso_return"

	// ChooserCookieName is the HttpOnly cookie carrying a short-lived chooser
	// ticket when a multi-account browser login redirects to `/login`.
	ChooserCookieName = "hugo_chooser"

	// LogEventName is the structured slog event name for AUTH-START-CB.
	LogEventName = "auth.auth_start_cb"

	refreshTokenPrefix = "rt_"
	refreshTokenBytes  = 32
	maxRefreshBodySize = 64 * 1024
)

// Sentinel errors returned by SessionService and VerifyChooserTicket.
var (
	ErrInvalidRefresh = errors.New("auth/web: invalid or expired refresh token")
	ErrRefreshReplay  = errors.New("auth/web: refresh token replay detected")
	ErrInvalidChooser = errors.New("auth/web: invalid or expired chooser ticket")
	ErrSigningKey     = errors.New("auth/web: session signing key is required")
)

// AccountIdentity captures the resolved user and active tenant account metadata
// needed to issue a session JWT and populate `gen.Session`.
type AccountIdentity struct {
	MembershipID string
	AccountID    string
	AccountSlug  string
	UserID       string
	Email        string
	DisplayName  string
}

// ChooserAccountClaim represents one selectable tenant account embedded inside
// a signed chooser ticket.
type ChooserAccountClaim struct {
	AccountID   string `json:"account_id"`
	AccountSlug string `json:"account_slug,omitempty"`
	UserID      string `json:"user_id"`
	Email       string `json:"email,omitempty"`
	DisplayName string `json:"display_name,omitempty"`
}

// ChooserClaims is the signed JWS payload of a 5-minute multi-account chooser
// ticket issued when `Linker.Link` returns more than one active account.
type ChooserClaims struct {
	Issuer     string                `json:"iss"`
	Audience   string                `json:"aud"`
	Subject    string                `json:"sub"`
	IDP        string                `json:"idp"`
	IDPSubject string                `json:"idp_sub"`
	Accounts   []ChooserAccountClaim `json:"accounts"`
	TokenUse   string                `json:"token_use"`
	IssuedAt   int64                 `json:"iat"`
	Expires    int64                 `json:"exp"`
}

// SessionConfig configures SessionService.
type SessionConfig struct {
	// DB is the required GORM database handle containing `sessions`, `users`,
	// `accounts`, and `memberships` from `0001_core.sql`.
	DB *gorm.DB

	// SigningKey is the raw SESSION_SIGNING_KEY value (hex/PEM/base64/secret).
	// When empty and Env is `local`, `ci`, or `dev`, DefaultLocalSigningKey is used.
	SigningKey string

	// PrivateKey overrides SigningKey directly when provided (primarily tests).
	PrivateKey ed25519.PrivateKey

	// Env is the runtime environment name (`local`, `ci`, `dev`, `staging`, `prod`).
	Env string

	// Issuer is the JWT `iss` claim (defaults to `https://hugo.localtest.me`).
	Issuer string

	// Audience is the JWT `aud` claim (defaults to `hugo-api`).
	Audience string

	// AccessTTL overrides DefaultAccessTTL (15m).
	AccessTTL time.Duration

	// RefreshTTL overrides DefaultRefreshTTL (30d).
	RefreshTTL time.Duration

	// ChooserTTL overrides DefaultChooserTTL (5m).
	ChooserTTL time.Duration

	// Clock supplies wall time for issuance and expiry checks.
	Clock ports.Clock

	// NewID mints 26-character ULIDs for session rows (defaults to corestore.NewULID).
	NewID func() string

	// Logger emits structured `auth.auth_start_cb` records without tokens,
	// secrets, passwords, message content, or e-mail on auth refusal.
	Logger *slog.Logger
}

// SessionService issues 15-minute EdDSA access JWTs, stores SHA-256 hashed
// rotating refresh tokens in `sessions`, performs atomic single-use refresh
// rotation with replay detection, and mints 5-minute EdDSA chooser tickets.
type SessionService struct {
	db         *gorm.DB
	priv       ed25519.PrivateKey
	pub        ed25519.PublicKey
	kid        string
	env        string
	issuer     string
	audience   string
	accessTTL  time.Duration
	refreshTTL time.Duration
	chooserTTL time.Duration
	clock      ports.Clock
	newID      func() string
	logger     *slog.Logger
}

// NewSessionService constructs a SessionService from cfg.
func NewSessionService(cfg SessionConfig) (*SessionService, error) {
	if cfg.DB == nil {
		return nil, errors.New("auth/web: DB is required")
	}

	env := strings.ToLower(strings.TrimSpace(cfg.Env))
	if env == "" {
		env = dev.DefaultEnv
	}

	priv, err := resolveSigningPrivateKey(cfg.PrivateKey, cfg.SigningKey, env)
	if err != nil {
		return nil, err
	}
	pub := priv.Public().(ed25519.PublicKey)

	issuer := strings.TrimRight(strings.TrimSpace(cfg.Issuer), "/")
	if issuer == "" {
		issuer = dev.DefaultIssuer
	}
	audience := strings.TrimSpace(cfg.Audience)
	if audience == "" {
		audience = dev.DefaultAudience
	}

	accessTTL := cfg.AccessTTL
	if accessTTL <= 0 {
		accessTTL = DefaultAccessTTL
	}
	refreshTTL := cfg.RefreshTTL
	if refreshTTL <= 0 {
		refreshTTL = DefaultRefreshTTL
	}
	chooserTTL := cfg.ChooserTTL
	if chooserTTL <= 0 {
		chooserTTL = DefaultChooserTTL
	}

	clk := cfg.Clock
	if clk == nil {
		clk = ports.RealClock{}
	}
	newID := cfg.NewID
	if newID == nil {
		newID = corestore.NewULID
	}

	return &SessionService{
		db:         cfg.DB,
		priv:       priv,
		pub:        pub,
		kid:        dev.KeyID(pub),
		env:        env,
		issuer:     issuer,
		audience:   audience,
		accessTTL:  accessTTL,
		refreshTTL: refreshTTL,
		chooserTTL: chooserTTL,
		clock:      clk,
		newID:      newID,
		logger:     cfg.Logger,
	}, nil
}

// PublicKey returns the Ed25519 public key corresponding to this issuer's
// signing key.
func (s *SessionService) PublicKey() ed25519.PublicKey {
	out := make(ed25519.PublicKey, len(s.pub))
	copy(out, s.pub)
	return out
}

// HashRefreshToken returns the canonical lowercase hex SHA-256 digest stored in
// `sessions.refresh_hash`. Plaintext refresh tokens are never persisted.
func HashRefreshToken(raw string) string {
	sum := sha256.Sum256([]byte(raw))
	return hex.EncodeToString(sum[:])
}

// IssueSession creates a new row in `sessions` storing only the SHA-256 hash of
// a freshly generated refresh token, signs a 15-minute EdDSA access JWT, and
// returns the generated `gen.Session` payload.
func (s *SessionService) IssueSession(ctx context.Context, ident AccountIdentity) (gen.Session, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return gen.Session{}, err
	}
	ident.UserID = strings.TrimSpace(ident.UserID)
	ident.AccountID = strings.TrimSpace(ident.AccountID)
	ident.AccountSlug = strings.TrimSpace(ident.AccountSlug)
	ident.Email = strings.TrimSpace(ident.Email)
	ident.DisplayName = strings.TrimSpace(ident.DisplayName)
	if ident.UserID == "" || ident.AccountID == "" {
		return gen.Session{}, fmt.Errorf("%w: user_id and account_id are required", ports.ErrInvalidInput)
	}

	rawRefresh, err := generateRefreshToken()
	if err != nil {
		return gen.Session{}, err
	}
	now := s.clock.Now().UTC()
	sid := s.newID()
	row := corestore.Session{
		ID:          sid,
		UserID:      ident.UserID,
		AccountID:   ident.AccountID,
		RefreshHash: HashRefreshToken(rawRefresh),
		ExpiresAt:   now.Add(s.refreshTTL),
	}

	if err := s.db.WithContext(ctx).Table("sessions").Create(&row).Error; err != nil {
		return gen.Session{}, fmt.Errorf("auth/web: create session: %w", err)
	}

	accessJWT, accessExp, err := s.signAccessJWT(ident, sid, now)
	if err != nil {
		return gen.Session{}, err
	}

	s.recordSessionIssuedAudit(ctx, ident, sid, now)
	return buildSessionResponse(sid, accessJWT, rawRefresh, accessExp, s.accessTTL, ident), nil
}

func (s *SessionService) recordSessionIssuedAudit(ctx context.Context, ident AccountIdentity, sessionID string, at time.Time) {
	if s == nil || s.db == nil || ident.AccountID == "" || ident.UserID == "" {
		return
	}
	if !s.db.Migrator().HasTable("audit_events") {
		return
	}
	appStore, err := approvals.OpenGORM(s.db, approvals.WithClock(s.clock), approvals.WithLogger(s.logger))
	if err != nil {
		return
	}
	kind := "auth"
	target := "session:" + sessionID
	_, _ = appStore.AuditChain().Append(ports.WithAccount(ctx, ident.AccountID), approvals.AuditEvent{
		AccountID: ident.AccountID,
		At:        at.UTC(),
		Actor:     "user:" + ident.UserID,
		Action:    "auth.session.issued",
		Kind:      &kind,
		Target:    &target,
		Outcome:   "allow",
	})
}

// RotateRefresh atomically validates and rotates a refresh token stored SHA-256
// hashed in `sessions`.
//
// Security invariants:
//   - Unknown, empty, or expired tokens return ErrInvalidRefresh without
//     mutating any session row.
//   - Replaying an already-rotated or revoked refresh token revokes every
//     unrevoked session for that `(user_id, account_id)` in a committed
//     transaction and returns ErrRefreshReplay.
//   - Concurrent use of the same refresh token lets at most one caller succeed
//     via an atomic `WHERE id = ? AND refresh_hash = ? AND revoked_at IS NULL`
//     compare-and-set; the losing caller triggers replay revocation.
func (s *SessionService) RotateRefresh(ctx context.Context, rawRefresh string) (gen.Session, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return gen.Session{}, err
	}

	rawRefresh = strings.TrimSpace(rawRefresh)
	if rawRefresh == "" {
		return gen.Session{}, ErrInvalidRefresh
	}

	presentedHash := HashRefreshToken(rawRefresh)
	now := s.clock.Now().UTC()

	newRawRefresh, err := generateRefreshToken()
	if err != nil {
		return gen.Session{}, err
	}
	newHash := HashRefreshToken(newRawRefresh)
	newSID := s.newID()

	var (
		resolvedIdent AccountIdentity
		authErr       error
	)

	txErr := s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		q := tx.Table("sessions").Where("refresh_hash = ?", presentedHash)
		if tx.Dialector != nil && strings.EqualFold(tx.Dialector.Name(), string(corestore.DialectPostgres)) {
			q = q.Clauses(clause.Locking{Strength: "UPDATE"})
		}
		var existing corestore.Session
		err := q.First(&existing).Error
		if err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				authErr = ErrInvalidRefresh
				return nil
			}
			return err
		}

		// Replay detection: a previously rotated or logged-out refresh token
		// was presented again. Revoke all active sessions for this user in
		// this account and commit the revocation before returning 401.
		if existing.RevokedAt != nil {
			if revErr := revokeAccountSessionsTx(tx, existing.UserID, existing.AccountID, now); revErr != nil {
				return revErr
			}
			authErr = ErrRefreshReplay
			return nil
		}

		if !existing.ExpiresAt.After(now) {
			authErr = ErrInvalidRefresh
			return nil
		}

		// Atomic single-use CAS: only one caller may rotate this session row.
		res := tx.Table("sessions").
			Where("id = ? AND refresh_hash = ? AND revoked_at IS NULL", existing.ID, presentedHash).
			Update("revoked_at", now)
		if res.Error != nil {
			return res.Error
		}
		if res.RowsAffected == 0 {
			if revErr := revokeAccountSessionsTx(tx, existing.UserID, existing.AccountID, now); revErr != nil {
				return revErr
			}
			authErr = ErrRefreshReplay
			return nil
		}

		ident, ok, lookupErr := loadActiveAccountIdentityTx(ctx, tx, existing.UserID, existing.AccountID)
		if lookupErr != nil {
			return lookupErr
		}
		if !ok {
			// Commit the revocation of the stale session row so it cannot be reused.
			authErr = ErrInvalidRefresh
			return nil
		}

		replacement := corestore.Session{
			ID:          newSID,
			UserID:      ident.UserID,
			AccountID:   ident.AccountID,
			RefreshHash: newHash,
			ExpiresAt:   now.Add(s.refreshTTL),
		}
		if err := tx.Table("sessions").Create(&replacement).Error; err != nil {
			return err
		}

		resolvedIdent = ident
		return nil
	})
	if txErr != nil {
		return gen.Session{}, fmt.Errorf("auth/web: rotate refresh: %w", txErr)
	}
	if authErr != nil {
		return gen.Session{}, authErr
	}

	accessJWT, accessExp, err := s.signAccessJWT(resolvedIdent, newSID, now)
	if err != nil {
		return gen.Session{}, err
	}

	return buildSessionResponse(newSID, accessJWT, newRawRefresh, accessExp, s.accessTTL, resolvedIdent), nil
}

// IssueChooser signs a 5-minute EdDSA chooser ticket listing every active
// account returned by `ssokit`'s `Linker.Link`.
func (s *SessionService) IssueChooser(ctx context.Context, ident sso.Identity, accounts []link.Account) (gen.ChooserChallenge, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return gen.ChooserChallenge{}, err
	}
	if len(accounts) == 0 {
		return gen.ChooserChallenge{}, link.ErrUnknownUser
	}

	now := s.clock.Now().UTC()
	exp := now.Add(s.chooserTTL)

	claimAccounts := make([]ChooserAccountClaim, 0, len(accounts))
	apiAccounts := make([]gen.ChooserAccount, 0, len(accounts))
	var primaryUserID string

	for _, acct := range accounts {
		ai := extractAccountIdentity(acct, ident.Email)
		if primaryUserID == "" && ai.UserID != "" {
			primaryUserID = ai.UserID
		}
		claimAccounts = append(claimAccounts, ChooserAccountClaim{
			AccountID:   ai.AccountID,
			AccountSlug: ai.AccountSlug,
			UserID:      ai.UserID,
			Email:       ai.Email,
			DisplayName: ai.DisplayName,
		})

		apiAcct := gen.ChooserAccount{
			AccountId: ai.AccountID,
			UserId:    ai.UserID,
		}
		if ai.AccountSlug != "" {
			slug := ai.AccountSlug
			apiAcct.AccountSlug = &slug
		}
		if ai.Email != "" {
			em := openapi_types.Email(ai.Email)
			apiAcct.Email = &em
		}
		if ai.DisplayName != "" {
			dn := ai.DisplayName
			apiAcct.DisplayName = &dn
		}
		apiAccounts = append(apiAccounts, apiAcct)
	}

	sub := ident.Subject
	if primaryUserID != "" {
		sub = "user:" + primaryUserID
	}

	claims := ChooserClaims{
		Issuer:     s.issuer,
		Audience:   s.audience,
		Subject:    sub,
		IDP:        ident.IDP,
		IDPSubject: ident.Subject,
		Accounts:   claimAccounts,
		TokenUse:   TokenUseChooser,
		IssuedAt:   now.Unix(),
		Expires:    exp.Unix(),
	}
	ticket, err := s.signJWT(claims)
	if err != nil {
		return gen.ChooserChallenge{}, err
	}

	return gen.ChooserChallenge{
		ChooserTicket: ticket,
		ExpiresIn:     int64(s.chooserTTL.Seconds()),
		ExpiresAt:     exp,
		Accounts:      apiAccounts,
	}, nil
}

// VerifyChooserTicket verifies the EdDSA signature, token_use, and expiry of a
// chooser ticket minted by IssueChooser.
func VerifyChooserTicket(token string, pub ed25519.PublicKey, now time.Time) (ChooserClaims, error) {
	if len(pub) != ed25519.PublicKeySize {
		return ChooserClaims{}, ErrInvalidChooser
	}
	parts := strings.Split(strings.TrimSpace(token), ".")
	if len(parts) != 3 {
		return ChooserClaims{}, ErrInvalidChooser
	}

	hdrBytes, err := base64.RawURLEncoding.DecodeString(parts[0])
	if err != nil {
		return ChooserClaims{}, ErrInvalidChooser
	}
	var hdr dev.Header
	if err := json.Unmarshal(hdrBytes, &hdr); err != nil {
		return ChooserClaims{}, ErrInvalidChooser
	}
	if hdr.Alg != "EdDSA" {
		return ChooserClaims{}, ErrInvalidChooser
	}

	sig, err := base64.RawURLEncoding.DecodeString(parts[2])
	if err != nil || len(sig) != ed25519.SignatureSize {
		return ChooserClaims{}, ErrInvalidChooser
	}
	signingInput := parts[0] + "." + parts[1]
	if !ed25519.Verify(pub, []byte(signingInput), sig) {
		return ChooserClaims{}, ErrInvalidChooser
	}

	claimsBytes, err := base64.RawURLEncoding.DecodeString(parts[1])
	if err != nil {
		return ChooserClaims{}, ErrInvalidChooser
	}
	var claims ChooserClaims
	if err := json.Unmarshal(claimsBytes, &claims); err != nil {
		return ChooserClaims{}, ErrInvalidChooser
	}
	if claims.TokenUse != TokenUseChooser || len(claims.Accounts) == 0 {
		return ChooserClaims{}, ErrInvalidChooser
	}
	if now.IsZero() {
		now = time.Now().UTC()
	}
	if claims.Expires <= now.UTC().Unix() {
		return ChooserClaims{}, ErrInvalidChooser
	}
	return claims, nil
}

// signReturnCookiePayload signs a short-lived EdDSA token binding a validated
// post-login `return_to` URL to the SHA-256 hash of the OIDC `state` token.
type returnStateClaims struct {
	StateHash string `json:"sh"`
	ReturnTo  string `json:"rt"`
	Expires   int64  `json:"exp"`
	TokenUse  string `json:"token_use"`
}

const tokenUseReturnState = "sso_return"

func (s *SessionService) signReturnCookie(state, returnTo string, exp time.Time) (string, error) {
	claims := returnStateClaims{
		StateHash: HashRefreshToken(state),
		ReturnTo:  returnTo,
		Expires:   exp.UTC().Unix(),
		TokenUse:  tokenUseReturnState,
	}
	return s.signJWT(claims)
}

func (s *SessionService) verifyReturnCookie(cookieVal, state string, now time.Time) (string, bool) {
	parts := strings.Split(strings.TrimSpace(cookieVal), ".")
	if len(parts) != 3 {
		return "", false
	}
	hdrBytes, err := base64.RawURLEncoding.DecodeString(parts[0])
	if err != nil {
		return "", false
	}
	var hdr dev.Header
	if err := json.Unmarshal(hdrBytes, &hdr); err != nil || hdr.Alg != "EdDSA" {
		return "", false
	}
	sig, err := base64.RawURLEncoding.DecodeString(parts[2])
	if err != nil || len(sig) != ed25519.SignatureSize {
		return "", false
	}
	if !ed25519.Verify(s.pub, []byte(parts[0]+"."+parts[1]), sig) {
		return "", false
	}
	claimsBytes, err := base64.RawURLEncoding.DecodeString(parts[1])
	if err != nil {
		return "", false
	}
	var claims returnStateClaims
	if err := json.Unmarshal(claimsBytes, &claims); err != nil {
		return "", false
	}
	if claims.TokenUse != tokenUseReturnState || claims.Expires <= now.UTC().Unix() {
		return "", false
	}
	if claims.StateHash != HashRefreshToken(state) || strings.TrimSpace(claims.ReturnTo) == "" {
		return "", false
	}
	return claims.ReturnTo, true
}

func (s *SessionService) signAccessJWT(ident AccountIdentity, sid string, now time.Time) (string, time.Time, error) {
	exp := now.Add(s.accessTTL)
	accountName := ident.AccountSlug
	if accountName == "" {
		accountName = ident.AccountID
	}
	claims := dev.Claims{
		Issuer:   s.issuer,
		Audience: s.audience,
		Subject:  "user:" + ident.UserID,
		Account:  accountName,
		Acct:     ident.AccountID,
		Session:  sid,
		Email:    ident.Email,
		Env:      s.env,
		TokenUse: TokenUseSession,
		IssuedAt: now.Unix(),
		Expires:  exp.Unix(),
	}
	tok, err := s.signJWT(claims)
	if err != nil {
		return "", time.Time{}, err
	}
	return tok, exp, nil
}

func (s *SessionService) signJWT(payload any) (string, error) {
	hdr := dev.Header{
		Alg: "EdDSA",
		Typ: "JWT",
		Kid: s.kid,
	}
	hdrJSON, err := json.Marshal(hdr)
	if err != nil {
		return "", fmt.Errorf("auth/web: marshal jwt header: %w", err)
	}
	claimsJSON, err := json.Marshal(payload)
	if err != nil {
		return "", fmt.Errorf("auth/web: marshal jwt claims: %w", err)
	}
	encHdr := base64.RawURLEncoding.EncodeToString(hdrJSON)
	encClaims := base64.RawURLEncoding.EncodeToString(claimsJSON)
	signingInput := encHdr + "." + encClaims
	sig := ed25519.Sign(s.priv, []byte(signingInput))
	return signingInput + "." + base64.RawURLEncoding.EncodeToString(sig), nil
}

// RefreshSession implements `POST /api/v1/auth/refresh` (gen.ServerInterface).
func (h *Handler) RefreshSession(w http.ResponseWriter, r *http.Request, params gen.RefreshSessionParams) {
	ctx := r.Context()
	writeNoStoreHeaders(w)

	if params.IdempotencyKey != nil {
		if !isValidIdempotencyKey(string(*params.IdempotencyKey)) {
			httpx.ErrorContext(w, ctx, http.StatusBadRequest, httpx.CodeInvalidRequest, httpx.Problem{
				Status:  http.StatusBadRequest,
				Code:    httpx.CodeInvalidRequest,
				Detail:  "Idempotency-Key must be 1 to 128 printable ASCII characters",
				Pointer: "/header/Idempotency-Key",
			})
			return
		}
	}

	if h == nil || h.sessions == nil {
		kit.WriteError(w, r, ssooidc.ErrProviderUnavailable)
		return
	}

	rawRefresh, badBody := readRefreshTokenFromRequest(w, r)
	if badBody {
		return
	}
	if rawRefresh == "" {
		h.logEvent(ctx, slog.LevelWarn, "", "refresh_missing_token")
		writeUniformAuthRefusal(w, r)
		return
	}

	sess, err := h.sessions.RotateRefresh(ctx, rawRefresh)
	if err != nil {
		switch {
		case errors.Is(err, ErrRefreshReplay):
			h.logEvent(ctx, slog.LevelWarn, "", "refresh_replay_revoked")
			clearRefreshCookie(w, r)
			writeUniformAuthRefusal(w, r)
		case errors.Is(err, ErrInvalidRefresh):
			h.logEvent(ctx, slog.LevelWarn, "", "refresh_invalid")
			clearRefreshCookie(w, r)
			writeUniformAuthRefusal(w, r)
		default:
			h.logEvent(ctx, slog.LevelError, "", "refresh_internal_error")
			httpx.ErrorContext(w, ctx, http.StatusInternalServerError, httpx.CodeInternal, httpx.Problem{
				Status: http.StatusInternalServerError,
				Code:   httpx.CodeInternal,
				Detail: "failed to refresh session",
			})
		}
		return
	}

	setRefreshCookie(w, r, derefString(sess.RefreshToken), h.sessions.refreshTTL)
	h.logEvent(ctx, slog.LevelInfo, derefString(sess.AccountId), "refresh_ok")
	httpx.WriteJSON(w, http.StatusOK, sess)
}

func readRefreshTokenFromRequest(w http.ResponseWriter, r *http.Request) (string, bool) {
	var body gen.RefreshSessionRequest
	if r.Body != nil {
		limited := http.MaxBytesReader(w, r.Body, maxRefreshBodySize)
		rawBytes, err := io.ReadAll(limited)
		if err != nil {
			httpx.FromError(w, r, err)
			return "", true
		}
		trimmed := bytes.TrimSpace(rawBytes)
		if len(trimmed) > 0 {
			dec := json.NewDecoder(bytes.NewReader(trimmed))
			if err := dec.Decode(&body); err != nil {
				httpx.ErrorContext(w, r.Context(), http.StatusBadRequest, httpx.CodeInvalidRequest, httpx.Problem{
					Status: http.StatusBadRequest,
					Code:   httpx.CodeInvalidRequest,
					Detail: "request body must be a JSON object",
				})
				return "", true
			}
			var trailing any
			if err := dec.Decode(&trailing); !errors.Is(err, io.EOF) {
				httpx.ErrorContext(w, r.Context(), http.StatusBadRequest, httpx.CodeInvalidRequest, httpx.Problem{
					Status: http.StatusBadRequest,
					Code:   httpx.CodeInvalidRequest,
					Detail: "request body must contain a single JSON object",
				})
				return "", true
			}
		}
	}

	if body.RefreshToken != nil {
		if tok := strings.TrimSpace(*body.RefreshToken); tok != "" {
			return tok, false
		}
	}
	if c, err := r.Cookie(RefreshCookieName); err == nil {
		if tok := strings.TrimSpace(c.Value); tok != "" {
			return tok, false
		}
	}
	return "", false
}

func revokeAccountSessionsTx(tx *gorm.DB, userID, accountID string, now time.Time) error {
	return tx.Table("sessions").
		Where("user_id = ? AND account_id = ? AND revoked_at IS NULL", userID, accountID).
		Update("revoked_at", now).Error
}

const canonicalPlatformOperatorDomain = "acct:01J0000000000000000000PLAT"

func loadActiveAccountIdentityTx(ctx context.Context, tx *gorm.DB, userID, accountID string) (AccountIdentity, bool, error) {
	if ctx != nil {
		tx = tx.WithContext(ctx)
	}
	var user corestore.User
	if err := tx.Table("users").Where("id = ?", userID).First(&user).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return AccountIdentity{}, false, nil
		}
		return AccountIdentity{}, false, err
	}
	if !strings.EqualFold(strings.TrimSpace(user.Status), "active") {
		return AccountIdentity{}, false, nil
	}

	if tx.Dialector != nil && strings.EqualFold(tx.Dialector.Name(), string(corestore.DialectPostgres)) {
		if err := tx.Exec("SELECT set_config('app.account_id', ?, true)", accountID).Error; err != nil {
			return AccountIdentity{}, false, err
		}
	}

	var account corestore.Account
	if err := tx.Table("accounts").Where("id = ?", accountID).First(&account).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return AccountIdentity{}, false, nil
		}
		return AccountIdentity{}, false, err
	}

	membershipID := ""
	var membership corestore.Membership
	if err := tx.Table("memberships").
		Where("account_id = ? AND user_id = ?", accountID, userID).
		First(&membership).Error; err != nil {
		if !errors.Is(err, gorm.ErrRecordNotFound) {
			return AccountIdentity{}, false, err
		}
		// Pure platform operators (e.g. platform-admin@hugo.test or cloud bootstrap
		// admins without tenant rows) hold sessions bound to the canonical `platform`
		// account backed by an active `platform_admins` row or Casbin `role:operator`
		// grant in the platform domain rather than a tenant `memberships` row.
		if !strings.EqualFold(strings.TrimSpace(account.Slug), "platform") {
			return AccountIdentity{}, false, nil
		}
		isOp, opErr := isActivePlatformOperatorTx(ctx, tx, userID)
		if opErr != nil {
			return AccountIdentity{}, false, opErr
		}
		if !isOp {
			return AccountIdentity{}, false, nil
		}
		membershipID = "plat-" + strings.TrimSpace(user.ID)
	} else {
		membershipID = strings.TrimSpace(membership.ID)
	}

	displayName := ""
	if user.DisplayName != nil {
		displayName = strings.TrimSpace(*user.DisplayName)
	}
	return AccountIdentity{
		MembershipID: membershipID,
		AccountID:    strings.TrimSpace(account.ID),
		AccountSlug:  strings.TrimSpace(account.Slug),
		UserID:       strings.TrimSpace(user.ID),
		Email:        strings.TrimSpace(user.Email),
		DisplayName:  displayName,
	}, true, nil
}

func isActivePlatformOperatorTx(ctx context.Context, tx *gorm.DB, userID string) (bool, error) {
	if tx == nil || strings.TrimSpace(userID) == "" {
		return false, nil
	}
	if ctx != nil {
		tx = tx.WithContext(ctx)
	}
	isPostgres := tx.Dialector != nil && strings.EqualFold(tx.Dialector.Name(), string(corestore.DialectPostgres))

	hasPA, err := hasTableTx(tx, isPostgres, "platform_admins")
	if err != nil {
		return false, err
	}
	if hasPA {
		var cnt int64
		if err := tx.Table("platform_admins").
			Where("user_id = ? AND LOWER(status) = ?", userID, "active").
			Count(&cnt).Error; err != nil {
			return false, fmt.Errorf("auth/web: query platform_admins: %w", err)
		}
		if cnt > 0 {
			return true, nil
		}
	}

	hasCasbin, err := hasTableTx(tx, isPostgres, "casbin_rule")
	if err != nil {
		return false, err
	}
	if hasCasbin {
		var cnt int64
		if err := tx.Table("casbin_rule").
			Where("ptype = ? AND v0 = ? AND v1 = ? AND v2 IN ?",
				"g", "user:"+userID, "role:operator",
				[]string{"*", canonicalPlatformOperatorDomain},
			).
			Count(&cnt).Error; err != nil {
			return false, fmt.Errorf("auth/web: query casbin_rule platform operator: %w", err)
		}
		if cnt > 0 {
			return true, nil
		}
	}
	return false, nil
}

func hasTableTx(tx *gorm.DB, isPostgres bool, name string) (bool, error) {
	if tx == nil || name == "" {
		return false, nil
	}
	if isPostgres {
		var exists bool
		if err := tx.Raw("SELECT to_regclass(?) IS NOT NULL", name).Scan(&exists).Error; err != nil {
			return false, fmt.Errorf("auth/web: check table %s: %w", name, err)
		}
		return exists, nil
	}
	var cnt int64
	if err := tx.Raw("SELECT COUNT(*) FROM sqlite_master WHERE type = 'table' AND name = ?", name).Scan(&cnt).Error; err != nil {
		return false, fmt.Errorf("auth/web: check table %s: %w", name, err)
	}
	return cnt > 0, nil
}

func buildSessionResponse(
	sid, accessJWT, refreshToken string,
	accessExp time.Time,
	accessTTL time.Duration,
	ident AccountIdentity,
) gen.Session {
	tokenType := "Bearer"
	expUTC := accessExp.UTC()
	expiresIn := int64(accessTTL.Seconds())
	accountID := ident.AccountID
	out := gen.Session{
		SessionId:    &sid,
		AccessToken:  &accessJWT,
		RefreshToken: &refreshToken,
		TokenType:    &tokenType,
		ExpiresIn:    &expiresIn,
		ExpiresAt:    &expUTC,
		AccountId:    &accountID,
	}
	if ident.AccountSlug != "" {
		slug := ident.AccountSlug
		out.AccountSlug = &slug
	}
	if ident.UserID != "" {
		uid := ident.UserID
		out.UserId = &uid
	}
	if ident.Email != "" {
		em := openapi_types.Email(ident.Email)
		out.Email = &em
	}
	if ident.DisplayName != "" {
		dn := ident.DisplayName
		out.DisplayName = &dn
	}
	return out
}

func derefString(p *string) string {
	if p == nil {
		return ""
	}
	return *p
}

func extractAccountIdentity(acct link.Account, fallbackEmail string) AccountIdentity {
	if host, ok := acct.Host.(directory.AccountHost); ok {
		return AccountIdentity{
			MembershipID: strings.TrimSpace(host.MembershipID),
			AccountID:    strings.TrimSpace(host.AccountID),
			AccountSlug:  strings.TrimSpace(host.AccountSlug),
			UserID:       strings.TrimSpace(host.UserID),
			Email:        strings.TrimSpace(host.Email),
			DisplayName:  strings.TrimSpace(host.DisplayName),
		}
	}
	if host, ok := acct.Host.(*directory.AccountHost); ok && host != nil {
		return AccountIdentity{
			MembershipID: strings.TrimSpace(host.MembershipID),
			AccountID:    strings.TrimSpace(host.AccountID),
			AccountSlug:  strings.TrimSpace(host.AccountSlug),
			UserID:       strings.TrimSpace(host.UserID),
			Email:        strings.TrimSpace(host.Email),
			DisplayName:  strings.TrimSpace(host.DisplayName),
		}
	}
	return AccountIdentity{
		MembershipID: strings.TrimSpace(acct.ID),
		AccountID:    strings.TrimSpace(acct.Org),
		AccountSlug:  strings.TrimSpace(acct.Tenant),
		UserID:       strings.TrimSpace(acct.ID),
		Email:        strings.TrimSpace(fallbackEmail),
	}
}

func resolveSigningPrivateKey(explicit ed25519.PrivateKey, raw, env string) (ed25519.PrivateKey, error) {
	if len(explicit) == ed25519.PrivateKeySize {
		cp := make(ed25519.PrivateKey, ed25519.PrivateKeySize)
		copy(cp, explicit)
		return cp, nil
	}
	if trimmed := strings.TrimSpace(raw); trimmed != "" && trimmed != "__GENERATE_HEX32__" {
		priv, err := dev.ParseSigningKey(trimmed)
		if err != nil {
			return nil, fmt.Errorf("%w: %v", ErrSigningKey, err)
		}
		return priv, nil
	}
	if dev.IsAllowedEnv(env) {
		return dev.DefaultLocalSigningKey(), nil
	}
	return nil, ErrSigningKey
}

func generateRefreshToken() (string, error) {
	var buf [refreshTokenBytes]byte
	if _, err := rand.Read(buf[:]); err != nil {
		return "", fmt.Errorf("auth/web: generate refresh token: %w", err)
	}
	return refreshTokenPrefix + base64.RawURLEncoding.EncodeToString(buf[:]), nil
}

func writeNoStoreHeaders(w http.ResponseWriter) {
	buildinfo.WriteHealthHeader(w)
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Pragma", "no-cache")
}

func writeUniformAuthRefusal(w http.ResponseWriter, r *http.Request) {
	kit.WriteError(w, r, ssooidc.ErrInvalidToken)
}

func setRefreshCookie(w http.ResponseWriter, r *http.Request, refreshToken string, ttl time.Duration) {
	maxAge := int(ttl.Seconds())
	if maxAge <= 0 {
		maxAge = int(DefaultRefreshTTL.Seconds())
	}
	http.SetCookie(w, &http.Cookie{
		Name:     RefreshCookieName,
		Value:    refreshToken,
		Path:     "/api/v1/auth",
		MaxAge:   maxAge,
		HttpOnly: true,
		Secure:   isSecureRequest(r),
		SameSite: http.SameSiteLaxMode,
	})
}

func clearRefreshCookie(w http.ResponseWriter, r *http.Request) {
	http.SetCookie(w, &http.Cookie{
		Name:     RefreshCookieName,
		Value:    "",
		Path:     "/api/v1/auth",
		MaxAge:   -1,
		HttpOnly: true,
		Secure:   isSecureRequest(r),
		SameSite: http.SameSiteLaxMode,
	})
}

func isSecureRequest(r *http.Request) bool {
	if r == nil {
		return false
	}
	if r.TLS != nil {
		return true
	}
	proto := strings.TrimSpace(strings.Split(r.Header.Get("X-Forwarded-Proto"), ",")[0])
	return strings.EqualFold(proto, "https")
}

func isValidIdempotencyKey(raw string) bool {
	key := strings.TrimSpace(raw)
	if key == "" || len(key) > httpx.MaxIdempotencyKeyLength {
		return false
	}
	for i := 0; i < len(key); i++ {
		if key[i] < 0x21 || key[i] > 0x7e {
			return false
		}
	}
	return true
}
