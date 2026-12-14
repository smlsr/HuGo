package googlejit

import (
	"context"
	"errors"
	"log/slog"
	"strings"
	"time"

	"github.com/ttec-digital-humanify/ssokit/link"
	ssooidc "github.com/ttec-digital-humanify/ssokit/oidc"

	"github.com/hugo-ai/hugo/internal/auth/directory"
	"github.com/hugo-ai/hugo/internal/auth/kit"
	authweb "github.com/hugo-ai/hugo/internal/auth/web"
	googlejitstore "github.com/hugo-ai/hugo/internal/store/googlejit"
)

const (
	// RepoKeyService is the app.Repos key for the Google JIT callback resolver.
	RepoKeyService = "auth.google_jit"
	// RepoKeyStore is the app.Repos key for the Google JIT store.
	RepoKeyStore = "store.googlejit"

	logEventName = "auth.google_jit"
)

// Config configures the Google JIT authentication service.
type Config struct {
	// Kit is the ssokit wrapper used for all OIDC cryptographic verification
	// and non-Google enterprise account linking.
	Kit *kit.Kit

	// Store persists oidc_providers JIT metadata, identities, and atomic JIT
	// user/account/membership/grant/Casbin creation.
	Store *googlejitstore.Store

	// Logger receives structured `auth.google_jit` events without tokens,
	// secrets, passwords, or e-mail addresses.
	Logger *slog.Logger
}

// Service implements authweb.CallbackResolver for Google/Gmail OIDC login
// strictly over ssokit while preserving AUTH-TENANCY §4 invariants for
// enterprise and non-JIT providers.
type Service struct {
	kit    *kit.Kit
	store  *googlejitstore.Store
	logger *slog.Logger
}

// New constructs a Service from cfg.
func New(cfg Config) (*Service, error) {
	if cfg.Kit == nil {
		return nil, errors.New("googlejit: kit is required")
	}
	if cfg.Store == nil {
		return nil, errors.New("googlejit: store is required")
	}
	logger := cfg.Logger
	if logger == nil {
		logger = slog.New(slog.DiscardHandler)
	}
	return &Service{
		kit:    cfg.Kit,
		store:  cfg.Store,
		logger: logger,
	}, nil
}

// ResolveCallback implements authweb.CallbackResolver.
//
// Every callback first validates the ID token and nonce through ssokit's
// Validator.Validate. For providers with `provider_preset == "google"`, it
// enforces explicit `email_verified == true`, canonicalizes email as
// `lower(trim(email))`, enforces `allowed_email_domains`, binds existing
// verified SSO users (`provisioned: false`), or atomically JIT-provisions a
// net-new user + personal free workspace + owner grant + Casbin rule +
// identity (`provisioned: true`) when `jit_provision == true`.
//
// Every refusal maps to ssokit sentinel errors rendered as the single uniform
// `401 invalid_credentials` response and NEVER logs email addresses or tokens.
func (s *Service) ResolveCallback(ctx context.Context, cb ssooidc.Callback) (authweb.CallbackResolution, error) {
	if s == nil || s.kit == nil || s.store == nil {
		return authweb.CallbackResolution{}, ssooidc.ErrProviderUnavailable
	}

	// Step 1: Always validate ID token signature, issuer, audience, expiry, and nonce via ssokit.
	ident, err := s.kit.Validate(ctx, cb.IDP, cb.IDToken, cb.Nonce)
	if err != nil {
		s.logEvent(ctx, slog.LevelWarn, "", "validate_refused")
		return authweb.CallbackResolution{}, err
	}

	// Step 2: Load provider preset & JIT metadata from oidc_providers.
	providerCfg, found, err := s.store.GetEnabledProvider(ctx, cb.IDP)
	if err != nil {
		s.logEvent(ctx, slog.LevelError, "", "provider_lookup_error")
		return authweb.CallbackResolution{}, ssooidc.ErrProviderUnavailable
	}

	// Step 3: Enforce optional allowed_email_domains whenever configured on the provider.
	if found && len(providerCfg.AllowedEmailDomains) > 0 {
		if !CheckAllowedEmailDomain(ident.Email, providerCfg.AllowedEmailDomains) {
			_ = s.store.RecordRefusalAudit(ctx, cb.IDP, "sso_domain_denied")
			s.logEvent(ctx, slog.LevelWarn, "", "domain_refused")
			return authweb.CallbackResolution{}, link.ErrUnknownUser
		}
	}

	// Step 4: Non-Google enterprise providers stay strictly on ssokit's standard Linker path.
	if !found || providerCfg.ProviderPreset != googlejitstore.PresetGoogle {
		accounts, linkErr := s.kit.Link(ctx, ident)
		if linkErr != nil {
			s.logEvent(ctx, slog.LevelInfo, "", "enterprise_link_refused")
			return authweb.CallbackResolution{}, linkErr
		}
		return authweb.CallbackResolution{
			Identity:       ident,
			Accounts:       accounts,
			Provisioned:    false,
			HasProvisioned: false,
		}, nil
	}

	// Step 5: Google preset — require explicit email_verified == true and extract verified claims.
	claims, err := ExtractVerifiedClaims(cb.IDToken, ident)
	if err != nil {
		_ = s.store.RecordRefusalAudit(ctx, cb.IDP, "sso_unverified_email")
		s.logEvent(ctx, slog.LevelWarn, "", "claims_refused")
		return authweb.CallbackResolution{}, ssooidc.ErrInvalidToken
	}

	// Re-check domain allowlist against canonical normalized verified email.
	if !CheckAllowedEmailDomain(claims.Email, providerCfg.AllowedEmailDomains) {
		_ = s.store.RecordRefusalAudit(ctx, cb.IDP, "sso_domain_denied")
		s.logEvent(ctx, slog.LevelWarn, "", "domain_refused")
		return authweb.CallbackResolution{}, link.ErrUnknownUser
	}

	issuer := claims.Issuer
	if issuer == "" {
		issuer = providerCfg.Issuer
	}

	// Step 6: Resolve existing verified user or atomically JIT-provision when jit_provision == true.
	res, err := s.store.ResolveOrProvisionGoogleUser(ctx, googlejitstore.GoogleLoginInput{
		IDP:            cb.IDP,
		Issuer:         issuer,
		Subject:        claims.Subject,
		Email:          claims.Email,
		DisplayName:    claims.Name,
		AvatarURL:      claims.Picture,
		Locale:         claims.Locale,
		DefaultPlanID:  providerCfg.JITDefaultPlanID,
		ProviderPreset: providerCfg.ProviderPreset,
	}, providerCfg.JITProvision)
	if err != nil {
		s.logEvent(ctx, slog.LevelWarn, "", "google_resolve_refused")
		return authweb.CallbackResolution{}, mapStoreError(err)
	}

	// Normalize ident.Email to canonical lowercased verified email for downstream session/chooser issuance.
	ident.Email = claims.Email
	ident.EmailTrusted = true

	accounts := toLinkAccounts(res.Accounts)
	outcome := "existing_linked"
	if res.Provisioned {
		outcome = "jit_provisioned"
	}
	acctID := ""
	if len(res.Accounts) > 0 {
		acctID = res.Accounts[0].AccountID
	}
	s.logEvent(ctx, slog.LevelInfo, acctID, outcome, slog.Bool("provisioned", res.Provisioned))

	return authweb.CallbackResolution{
		Identity:       ident,
		Accounts:       accounts,
		Provisioned:    res.Provisioned,
		HasProvisioned: true,
	}, nil
}

func mapStoreError(err error) error {
	switch {
	case errors.Is(err, googlejitstore.ErrUnknownUser):
		return link.ErrUnknownUser
	case errors.Is(err, googlejitstore.ErrBindConflict), errors.Is(err, googlejitstore.ErrIdentityConflict):
		return link.ErrBindRace
	case errors.Is(err, googlejitstore.ErrNoActiveAccount):
		return link.ErrNoActiveAccount
	default:
		return ssooidc.ErrProviderUnavailable
	}
}

func toLinkAccounts(bindings []googlejitstore.AccountBinding) []link.Account {
	out := make([]link.Account, 0, len(bindings))
	for _, b := range bindings {
		linkGrants := make([]link.Grant, 0, len(b.Grants))
		for _, g := range b.Grants {
			linkGrants = append(linkGrants, link.Grant{
				ID:        strings.TrimSpace(g.ID),
				Role:      g.Role,
				ScopeType: g.ScopeType,
				ScopeID:   g.ScopeID,
				GrantedBy: g.GrantedBy,
				GrantedAt: g.CreatedAt.UTC().Truncate(time.Microsecond),
			})
		}
		out = append(out, link.Account{
			ID:      b.MembershipID,
			Org:     b.AccountID,
			Tenant:  "",
			Active:  strings.EqualFold(b.Status, "active"),
			SSO:     strings.EqualFold(b.AuthType, "sso"),
			IDP:     b.IDP,
			Subject: b.Subject,
			Grants:  linkGrants,
			Host: directory.AccountHost{
				MembershipID: b.MembershipID,
				AccountID:    b.AccountID,
				AccountSlug:  b.AccountSlug,
				UserID:       b.UserID,
				Email:        b.Email,
				DisplayName:  b.DisplayName,
				AuthType:     b.AuthType,
				Status:       b.Status,
			},
		})
	}
	return out
}

func (s *Service) logEvent(ctx context.Context, level slog.Level, accountID, outcome string, extra ...slog.Attr) {
	if s == nil || s.logger == nil {
		return
	}
	attrs := make([]slog.Attr, 0, 4+len(extra))
	attrs = append(attrs,
		slog.String("account_id", accountID),
		slog.String("bot_id", ""),
		slog.String("run_id", ""),
		slog.String("outcome", outcome),
	)
	attrs = append(attrs, extra...)
	s.logger.LogAttrs(ctx, level, logEventName, attrs...)
}
