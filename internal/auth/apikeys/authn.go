package apikeys

import (
	"context"
	"crypto/subtle"
	"errors"
	"log/slog"
	"net/http"
	"strings"

	"github.com/hugo-ai/hugo/internal/authz/enforcer"
	corestore "github.com/hugo-ai/hugo/internal/store/core"
	"github.com/hugo-ai/hugo/pkg/ports"
)

const minAPIKeyLength = len(KeyPrefix) + 16

// AccountSlugLookup resolves an account ULID to its slug so API-key principals
// carry AccountSlug for same-tenant header matching in `enforcer.Middleware`.
type AccountSlugLookup interface {
	Get(ctx context.Context, id string) (corestore.Account, error)
}

// AuthenticatorConfig configures a BearerAuthenticator for `hugo_sk_…` keys.
type AuthenticatorConfig struct {
	// Service provides the repository, Casbin enforcer, and scope sync logic.
	Service *Service

	// Accounts optionally resolves `AccountID -> Slug` so `Principal.AccountSlug`
	// is populated alongside `Principal.AccountID`.
	Accounts AccountSlugLookup

	// Clock supplies timestamps for `last_used_at` updates. Defaults to
	// ports.RealClock{}.
	Clock ports.Clock

	// Logger receives structured `auth.auth_apikeys` log events without tokens,
	// secrets, hashes, or emails.
	Logger *slog.Logger
}

// BearerAuthenticator implements `enforcer.Authenticator` for account API keys
// (`Authorization: Bearer hugo_sk_…`). It verifies keys strictly by SHA-256
// hash lookup, rejects revoked keys immediately, ensures Casbin `p` rows exist
// for `key:<id>` in `acct:<account_id>`, updates `last_used_at`, and returns a
// Principal with `Subject: "key:<id>"`.
type BearerAuthenticator struct {
	svc      *Service
	accounts AccountSlugLookup
	clock    ports.Clock
	logger   *slog.Logger
}

var _ enforcer.Authenticator = (*BearerAuthenticator)(nil)

// NewBearerAuthenticator validates cfg and returns a BearerAuthenticator.
func NewBearerAuthenticator(cfg AuthenticatorConfig) (*BearerAuthenticator, error) {
	if cfg.Service == nil {
		return nil, errors.New("apikeys: authenticator requires a non-nil Service")
	}
	clk := cfg.Clock
	if clk == nil {
		clk = cfg.Service.clock
	}
	if clk == nil {
		clk = ports.RealClock{}
	}
	logger := cfg.Logger
	if logger == nil {
		logger = cfg.Service.logger
	}
	if logger == nil {
		logger = slog.New(slog.DiscardHandler)
	}
	return &BearerAuthenticator{
		svc:      cfg.Service,
		accounts: cfg.Accounts,
		clock:    clk,
		logger:   logger,
	}, nil
}

// Authenticate resolves an `Authorization: Bearer hugo_sk_…` header into an
// `enforcer.Principal` with subject `key:<id>` and its granted scopes installed
// as Casbin policy rows.
func (a *BearerAuthenticator) Authenticate(ctx context.Context, r *http.Request) (enforcer.Principal, error) {
	if a == nil || a.svc == nil || r == nil {
		return enforcer.Principal{}, enforcer.ErrUnauthenticated
	}
	if ctx == nil {
		ctx = r.Context()
	}

	token, ok := extractBearerToken(r)
	if !ok || !IsAPIKeyToken(token) || len(token) < minAPIKeyLength {
		a.logEvent(ctx, "", "invalid_key")
		return enforcer.Principal{}, enforcer.ErrUnauthenticated
	}

	hash := HashKey(token)
	row, err := a.svc.repo.GetByKeyHash(ctx, hash)
	if err != nil {
		a.logEvent(ctx, "", "invalid_key")
		return enforcer.Principal{}, enforcer.ErrUnauthenticated
	}

	if subtle.ConstantTimeCompare([]byte(row.KeyHash), []byte(hash)) != 1 {
		a.logEvent(ctx, "", "invalid_key")
		return enforcer.Principal{}, enforcer.ErrUnauthenticated
	}

	if row.RevokedAt != nil {
		// Best-effort sweep if any stale Casbin rows remain for the revoked key.
		_ = a.svc.removeKeyPolicies(ctx, row.ID, row.AccountID, row.Scopes)
		a.logEvent(ctx, row.AccountID, "revoked_key")
		return enforcer.Principal{}, enforcer.ErrUnauthenticated
	}

	if err := a.svc.EnsureKeyPolicies(ctx, row); err != nil {
		a.logEvent(ctx, row.AccountID, "policy_sync_failed")
		return enforcer.Principal{}, enforcer.ErrUnauthenticated
	}

	acctCtx := ports.WithAccount(ctx, row.AccountID)
	_ = a.svc.repo.TouchLastUsed(acctCtx, row.ID, a.clock.Now().UTC())

	accountSlug := ""
	if a.accounts != nil {
		if acct, aErr := a.accounts.Get(ctx, row.AccountID); aErr == nil {
			accountSlug = strings.TrimSpace(acct.Slug)
		}
	}

	a.logEvent(ctx, row.AccountID, "authenticated")
	return enforcer.Principal{
		Subject:     SubjectForKey(row.ID),
		AccountID:   row.AccountID,
		AccountSlug: accountSlug,
		AuthMethod:  AuthMethodAPIKey,
	}, nil
}

func (a *BearerAuthenticator) logEvent(ctx context.Context, accountID, outcome string) {
	if a == nil || a.logger == nil {
		return
	}
	a.logger.LogAttrs(ctx, slog.LevelInfo, LogEvent,
		slog.String("account_id", strings.TrimSpace(accountID)),
		slog.String("bot_id", ""),
		slog.String("run_id", ""),
		slog.String("outcome", strings.TrimSpace(outcome)),
	)
}

// IsAPIKeyToken reports whether token carries HUGO's `hugo_sk_` API key prefix.
func IsAPIKeyToken(token string) bool {
	return strings.HasPrefix(strings.TrimSpace(token), KeyPrefix)
}

// CompositeAuthenticator dispatches `Authorization: Bearer hugo_sk_…` tokens
// strictly to the API key BearerAuthenticator and all other bearer tokens to
// the fallback session authenticator (e.g. `enforcer.JWTAuthenticator`).
type CompositeAuthenticator struct {
	apiKeys  *BearerAuthenticator
	fallback enforcer.Authenticator
}

var _ enforcer.Authenticator = (*CompositeAuthenticator)(nil)

// NewCompositeAuthenticator builds an Authenticator supporting both `hugo_sk_…`
// account API keys and session JWTs.
func NewCompositeAuthenticator(apiKeys *BearerAuthenticator, fallback enforcer.Authenticator) *CompositeAuthenticator {
	return &CompositeAuthenticator{
		apiKeys:  apiKeys,
		fallback: fallback,
	}
}

// Authenticate inspects the Authorization header and delegates `hugo_sk_…`
// tokens to the API key authenticator without falling back to JWT verification.
func (c *CompositeAuthenticator) Authenticate(ctx context.Context, r *http.Request) (enforcer.Principal, error) {
	if c == nil || r == nil {
		return enforcer.Principal{}, enforcer.ErrUnauthenticated
	}
	token, ok := extractBearerToken(r)
	if ok && IsAPIKeyToken(token) {
		if c.apiKeys == nil {
			return enforcer.Principal{}, enforcer.ErrUnauthenticated
		}
		return c.apiKeys.Authenticate(ctx, r)
	}
	if c.fallback == nil {
		return enforcer.Principal{}, enforcer.ErrUnauthenticated
	}
	return c.fallback.Authenticate(ctx, r)
}

func extractBearerToken(r *http.Request) (string, bool) {
	if r == nil {
		return "", false
	}
	authz := strings.TrimSpace(r.Header.Get("Authorization"))
	if authz == "" {
		return "", false
	}
	parts := strings.SplitN(authz, " ", 2)
	if len(parts) != 2 || !strings.EqualFold(strings.TrimSpace(parts[0]), "Bearer") {
		return "", false
	}
	token := strings.TrimSpace(parts[1])
	if token == "" || strings.ContainsAny(token, " \t\r\n") {
		return "", false
	}
	return token, true
}
