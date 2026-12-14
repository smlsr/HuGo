// Package providers implements ssokit's provider.Store over the `oidc_providers`
// table and ssokit's shared oidc.StateStore over `sso_states` with KMS-encrypted
// pending state payloads (AUTH-PROVIDER-STORE, docs/spec/AUTH-TENANCY.md §§3-4).
package providers

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"strings"
	"sync"
	"time"
	"unicode"

	"github.com/hugo-ai/hugo/api/gen"
	"github.com/hugo-ai/hugo/internal/buildinfo"
	"github.com/hugo-ai/hugo/internal/cloud/app"
	corestore "github.com/hugo-ai/hugo/internal/store/core"
	"github.com/hugo-ai/hugo/internal/vault"
	"github.com/hugo-ai/hugo/pkg/ports"
	ssooidc "github.com/ttec-digital-humanify/ssokit/oidc"
	"github.com/ttec-digital-humanify/ssokit/provider"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

const (
	// LogEvent is the structured slog event name emitted by AUTH-PROVIDER-STORE.
	LogEvent = "auth.auth_provider_store"

	// RepoKeyProviderStore is the app.Repos registration key for *Store.
	RepoKeyProviderStore = "auth.provider_store"

	// RepoKeyStateStore is the app.Repos registration key for *StateStore.
	RepoKeyStateStore = "auth.state_store"

	// DefaultTokensKMSKeyRef is the ports.Secrets reference for the KMS `tokens`
	// key used to wrap per-state DEKs encrypting sso_states.pending payloads.
	DefaultTokensKMSKeyRef = "env:KMS_KEY_TOKENS"

	oidcProvidersTable = "oidc_providers"
	maxProviderIDLen   = 26

	// CanonicalGoogleIssuer is the sole OIDC issuer eligible for platform-plane
	// Google OIDC credential resolution from S41 `platform_secrets` (CR-023).
	CanonicalGoogleIssuer = "https://accounts.google.com"

	// GoogleOIDCClientIDSecretName and GoogleOIDCClientSecretName are the
	// canonical S41 platform_secrets names that override Google OIDC credentials
	// at runtime without requiring a restart (CR-023).
	GoogleOIDCClientIDSecretName = "HUGO_GOOGLE_OIDC_CLIENT_ID"
	GoogleOIDCClientSecretName   = "HUGO_GOOGLE_OIDC_CLIENT_SECRET"

	defaultGoogleClientIDSecretID     = "hugo-google-oidc-client-id"
	defaultGoogleClientSecretSecretID = "hugo-google-oidc-client-secret"

	// platformGoogleOIDCSecretRef is an internal-only secret_ref emitted strictly
	// in memory by EnabledByIDP for the canonical platform Google OIDC provider
	// (idp == "google" and issuer == "https://accounts.google.com") when an
	// active KMS-sealed HUGO_GOOGLE_OIDC_CLIENT_SECRET exists in platform_secrets.
	// ports.ParseSecretRef rejects the "platform:" scheme, so Store.Put and
	// provideradmin prevent tenant-scoped callers from ever persisting or
	// supplying this reference to read platform_secrets.
	platformGoogleOIDCSecretRef = "platform:" + GoogleOIDCClientSecretName

	// platformGoogleOIDCRevokedPrefix marks canonical platform Google rows that
	// ReconcileGoogleOIDC itself paused (`enabled = false`) due to KMS secret
	// revocation without external fallback, distinguishing them from rows
	// explicitly disabled by an administrator so re-creating the secret cleanly
	// restores `enabled = true`. The sentinel wraps the row's original
	// `secret_ref` verbatim (`platform_secret_revoked:secret:<orig>` or
	// `platform_secret_revoked:client_id:<orig>`) so custom provider refs are
	// never lost on revocation or partial PATCH updates. ports.ParseSecretRef
	// rejects this scheme, and rowToProvider unwraps it on read so admin PATCH
	// flows see the real underlying `secret_ref`.
	platformGoogleOIDCRevokedPrefix         = "platform_secret_revoked:"
	platformGoogleOIDCRevokedSecretPrefix   = platformGoogleOIDCRevokedPrefix + "secret:"
	platformGoogleOIDCRevokedClientIDPrefix = platformGoogleOIDCRevokedPrefix + "client_id:"
	// Legacy bare sentinel forms recognized for backwards compatibility when
	// parsing rows persisted before wrapped sentinels were introduced.
	legacyGoogleOIDCRevokedSecretRef   = platformGoogleOIDCRevokedPrefix + GoogleOIDCClientSecretName
	legacyGoogleOIDCRevokedClientIDRef = platformGoogleOIDCRevokedPrefix + GoogleOIDCClientIDSecretName
)

type explicitDisableCtxKey struct{}

type switchActiveIDPCtxKey struct{}

// WithSwitchActiveIDP marks a context passed to Store.Put so that enabling a
// provider atomically deactivates any previously active OIDC provider in the
// same organization (CR-035 single-active-IdP invariant).
func WithSwitchActiveIDP(ctx context.Context) context.Context {
	if ctx == nil {
		ctx = context.Background()
	}
	return context.WithValue(ctx, switchActiveIDPCtxKey{}, true)
}

func isSwitchActiveIDP(ctx context.Context) bool {
	if ctx == nil {
		return false
	}
	v, _ := ctx.Value(switchActiveIDPCtxKey{}).(bool)
	return v
}

// WithExplicitDisable marks a context passed to Store.Put when the caller
// explicitly requested `enabled: false` (for example, PATCH
// /api/v1/oidc-providers/{id} with `{"enabled": false}`). That clears any
// platform-secret revocation pause sentinel so later secret re-creation leaves
// the provider admin-disabled, whereas partial updates without an explicit
// disable preserve the pause sentinel.
func WithExplicitDisable(ctx context.Context) context.Context {
	if ctx == nil {
		ctx = context.Background()
	}
	return context.WithValue(ctx, explicitDisableCtxKey{}, true)
}

func isExplicitDisable(ctx context.Context) bool {
	if ctx == nil {
		return false
	}
	v, _ := ctx.Value(explicitDisableCtxKey{}).(bool)
	return v
}

func parseRevokedSecretRef(raw string) (paused bool, pausedByClientID bool, origSecretRef string) {
	trimmed := strings.TrimSpace(raw)
	switch {
	case strings.HasPrefix(trimmed, platformGoogleOIDCRevokedClientIDPrefix):
		return true, true, strings.TrimSpace(strings.TrimPrefix(trimmed, platformGoogleOIDCRevokedClientIDPrefix))
	case strings.HasPrefix(trimmed, platformGoogleOIDCRevokedSecretPrefix):
		return true, false, strings.TrimSpace(strings.TrimPrefix(trimmed, platformGoogleOIDCRevokedSecretPrefix))
	case trimmed == legacyGoogleOIDCRevokedClientIDRef:
		return true, true, ""
	case trimmed == legacyGoogleOIDCRevokedSecretRef:
		return true, false, ""
	case strings.HasPrefix(trimmed, platformGoogleOIDCRevokedPrefix):
		return true, false, strings.TrimSpace(strings.TrimPrefix(trimmed, platformGoogleOIDCRevokedPrefix))
	default:
		return false, false, trimmed
	}
}

func wrapRevokedSecretRef(secretRef string, pausedByClientID bool) string {
	clean := strings.TrimSpace(secretRef)
	for {
		paused, _, next := parseRevokedSecretRef(clean)
		if !paused {
			break
		}
		clean = next
	}
	if pausedByClientID {
		return platformGoogleOIDCRevokedClientIDPrefix + clean
	}
	return platformGoogleOIDCRevokedSecretPrefix + clean
}

// GoogleOIDCReconcileOptions describes a platform_secrets mutation triggering
// reconciliation of canonical platform Google `oidc_providers` rows (CR-023).
type GoogleOIDCReconcileOptions struct {
	// SecretName is the canonical mutated secret name
	// (GoogleOIDCClientIDSecretName or GoogleOIDCClientSecretName).
	SecretName string
	// Revoked is true when the secret was revoked in platform_secrets.
	Revoked bool
	// SecretIDs optionally maps canonical secret keys to Secret Manager IDs
	// (from HUGO_SECRET_IDS_JSON).
	SecretIDs map[string]string
}

// PlatformSecretResolver unwraps an active KMS-sealed `platform_managed`
// secret by canonical name strictly for internal auth runtime consumers.
type PlatformSecretResolver func(ctx context.Context, name string) (string, error)

// ErrNotFound is returned when an OIDC provider record does not exist in the
// caller's tenant (or when no enabled provider matches an IdP). It unwraps to
// both provider.ErrNotFound and ports.ErrNotFound so ssokit lookup/parties and
// HTTP handlers map missing or cross-tenant records to 404 without leaking
// existence across accounts.
var ErrNotFound = &multiError{
	msg:     "auth/providers: oidc provider not found",
	targets: []error{provider.ErrNotFound, ports.ErrNotFound},
}

// ErrDuplicateEnabledIDP is returned by Store.Put when another enabled record
// already exists for the same idp slug (HTTP 409 Conflict).
var ErrDuplicateEnabledIDP = fmt.Errorf("auth/providers: an enabled provider already exists for this idp: %w", ports.ErrConflict)

// ErrSingleActiveIDPConflict is returned by Store.Put when an organization
// already has a different active OIDC identity provider and the caller did not
// explicitly request switching the active provider (CR-035, HTTP 409 Conflict).
var ErrSingleActiveIDPConflict = fmt.Errorf("auth/providers: organization already has an active SSO identity provider: %w", ports.ErrConflict)

// ErrSecretResolution is returned when ResolveSecret cannot resolve a non-empty
// secret_ref through ports.Secrets. It wraps oidc.ErrProviderUnavailable so
// ssokit browser start maps resolution outages to HTTP 503.
var ErrSecretResolution = fmt.Errorf("auth/providers: failed to resolve provider secret_ref: %w", ssooidc.ErrProviderUnavailable)

type multiError struct {
	msg     string
	targets []error
}

func (e *multiError) Error() string { return e.msg }

func (e *multiError) Unwrap() []error { return e.targets }

func newInvalidSecretRefError() error {
	fe := &provider.FieldError{
		Field:   "secret_ref",
		Message: "secret_ref must be a valid secret reference (env:, gsm:, or keychain:)",
	}
	return &multiError{
		msg:     fe.Error(),
		targets: []error{fe, ports.ErrInvalidSecretRef, ports.ErrInvalidInput},
	}
}

func newInvalidIDError(msg string) error {
	fe := &provider.FieldError{
		Field:   "id",
		Message: msg,
	}
	return &multiError{
		msg:     fe.Error(),
		targets: []error{fe, ports.ErrInvalidInput},
	}
}

// StoreOption customizes Store construction.
type StoreOption func(*Store)

// WithLogger attaches a structured logger to Store.
func WithLogger(logger *slog.Logger) StoreOption {
	return func(s *Store) {
		if logger != nil {
			s.logger = logger
		}
	}
}

// WithPlatformSecretResolver attaches an optional internal KMS-vault lookup
// backed by `platform_secrets` (S41) so runtime-configured or rotated Google
// OIDC credentials take effect immediately without restart (CR-023).
func WithPlatformSecretResolver(fn PlatformSecretResolver) StoreOption {
	return func(s *Store) {
		s.platformSecretResolver = fn
	}
}

// Store implements github.com/ttec-digital-humanify/ssokit/provider.Store over
// the `oidc_providers` table. Provider rows persist `secret_ref` only; client
// secrets are never stored in the table and are resolved on demand through
// `platform_secrets` (when wired) and ports.Secrets.
type Store struct {
	db      *gorm.DB
	secrets ports.Secrets
	logger  *slog.Logger

	resolverMu             sync.RWMutex
	platformSecretResolver PlatformSecretResolver
}

// SetPlatformSecretResolver installs or replaces the internal `platform_secrets`
// resolver at wire time (thread-safe).
func (s *Store) SetPlatformSecretResolver(fn PlatformSecretResolver) {
	if s == nil {
		return
	}
	s.resolverMu.Lock()
	s.platformSecretResolver = fn
	s.resolverMu.Unlock()
}

func (s *Store) getPlatformSecretResolver() PlatformSecretResolver {
	if s == nil {
		return nil
	}
	s.resolverMu.RLock()
	fn := s.platformSecretResolver
	s.resolverMu.RUnlock()
	return fn
}

var _ provider.Store = (*Store)(nil)

// NewStore builds a provider.Store over db with optional ports.Secrets for
// on-demand client secret resolution.
func NewStore(db *gorm.DB, secrets ports.Secrets, opts ...StoreOption) (*Store, error) {
	if db == nil {
		return nil, fmt.Errorf("%w: nil gorm db", ports.ErrInvalidInput)
	}
	s := &Store{
		db:      db,
		secrets: secrets,
		logger:  slog.Default(),
	}
	for _, opt := range opts {
		if opt != nil {
			opt(s)
		}
	}
	return s, nil
}

// NewStoreFromCore builds a provider.Store backed by a *corestore.Store.
func NewStoreFromCore(cs *corestore.Store, secrets ports.Secrets, opts ...StoreOption) (*Store, error) {
	if cs == nil || cs.DB() == nil {
		return nil, fmt.Errorf("%w: nil core store", ports.ErrInvalidInput)
	}
	return NewStore(cs.DB(), secrets, opts...)
}

// List returns all OIDC providers belonging to the caller's account ordered by
// id. It requires an account in ctx via ports.RequireAccount.
func (s *Store) List(ctx context.Context) ([]provider.Provider, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	acct, err := ports.RequireAccount(ctx)
	if err != nil {
		s.logOutcome(ctx, slog.LevelWarn, "", "provider_list_missing_account")
		return nil, err
	}

	var rows []corestore.OIDCProvider
	if err := s.db.WithContext(ctx).
		Table(oidcProvidersTable).
		Where("account_id = ?", acct).
		Order("id ASC").
		Find(&rows).Error; err != nil {
		s.logOutcome(ctx, slog.LevelError, acct, "provider_list_error")
		return nil, mapDBError(err)
	}

	out := make([]provider.Provider, 0, len(rows))
	for _, row := range rows {
		out = append(out, rowToProvider(row))
	}
	s.logOutcome(ctx, slog.LevelInfo, acct, "provider_list_ok", slog.Int("count", len(out)))
	return out, nil
}

// Get returns one OIDC provider by id scoped to the caller's account. Missing
// records and records belonging to another account both return ErrNotFound (404).
func (s *Store) Get(ctx context.Context, id string) (provider.Provider, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return provider.Provider{}, err
	}
	acct, err := ports.RequireAccount(ctx)
	if err != nil {
		s.logOutcome(ctx, slog.LevelWarn, "", "provider_get_missing_account")
		return provider.Provider{}, err
	}
	id = strings.TrimRight(strings.TrimSpace(id), " ")
	if id == "" {
		return provider.Provider{}, ErrNotFound
	}

	var row corestore.OIDCProvider
	err = s.db.WithContext(ctx).
		Table(oidcProvidersTable).
		Where("id = ? AND account_id = ?", id, acct).
		First(&row).Error
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			s.logOutcome(ctx, slog.LevelInfo, acct, "provider_get_not_found")
			return provider.Provider{}, ErrNotFound
		}
		s.logOutcome(ctx, slog.LevelError, acct, "provider_get_error")
		return provider.Provider{}, mapDBError(err)
	}

	s.logOutcome(ctx, slog.LevelInfo, acct, "provider_get_ok", slog.String("idp", row.IDP))
	return rowToProvider(row), nil
}

// Put validates and upserts an OIDC provider record for the caller's account.
// It enforces:
//   - tenant scoping via ports.RequireAccount(ctx) (cross-tenant writes fail
//     with ports.ErrConflict);
//   - ssokit provider.Normalize and provider.Validate (*provider.FieldError);
//   - non-empty SecretRef must be a valid ports.SecretRef (env:, gsm:, keychain:)
//     so raw client secrets are never persisted;
//   - at most one enabled record per idp slug (second enabled record fails
//     atomically with ErrDuplicateEnabledIDP / ports.ErrConflict).
func (s *Store) Put(ctx context.Context, p provider.Provider) (provider.Provider, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return provider.Provider{}, err
	}
	acct, err := ports.RequireAccount(ctx)
	if err != nil {
		s.logOutcome(ctx, slog.LevelWarn, "", "provider_put_missing_account")
		return provider.Provider{}, err
	}

	p.Org = strings.TrimRight(strings.TrimSpace(p.Org), " ")
	if p.Org == "" {
		p.Org = acct
	} else if p.Org != acct {
		s.logOutcome(ctx, slog.LevelWarn, acct, "provider_put_cross_tenant_refused")
		return provider.Provider{}, ports.ErrConflict
	}

	p.ID = strings.TrimRight(strings.TrimSpace(p.ID), " ")
	if p.ID == "" {
		p.ID = corestore.NewULID()
	} else {
		if len(p.ID) > maxProviderIDLen {
			return provider.Provider{}, newInvalidIDError("id must be at most 26 characters")
		}
		if hasWhitespaceOrControl(p.ID) {
			return provider.Provider{}, newInvalidIDError("id must not contain whitespace or control characters")
		}
	}

	if p.RedirectURIs != nil {
		redirects := make([]string, len(p.RedirectURIs))
		copy(redirects, p.RedirectURIs)
		p.RedirectURIs = redirects
	}
	if p.Scopes != nil {
		scopes := make([]string, len(p.Scopes))
		copy(scopes, p.Scopes)
		p.Scopes = scopes
	}

	p = provider.Normalize(p)
	if err := provider.Validate(p); err != nil {
		s.logOutcome(ctx, slog.LevelWarn, acct, "provider_put_validation_failed")
		return provider.Provider{}, err
	}

	if p.SecretRef != "" {
		parsedRef, err := ports.ParseSecretRef(p.SecretRef)
		if err != nil {
			s.logOutcome(ctx, slog.LevelWarn, acct, "provider_put_invalid_secret_ref")
			return provider.Provider{}, newInvalidSecretRefError()
		}
		p.SecretRef = parsedRef.String()
	}

	row := providerToRow(p)
	err = s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if tx.Dialector.Name() == string(corestore.DialectPostgres) {
			if err := tx.Exec("SELECT set_config('app.account_id', ?, true)", acct).Error; err != nil {
				return mapDBError(err)
			}
			if row.Enabled {
				orgLockKey := "hugo:oidc_providers:active_org:" + row.AccountID
				if err := tx.Exec("SELECT pg_advisory_xact_lock(hashtext(?))", orgLockKey).Error; err != nil {
					return mapDBError(err)
				}
				lockKey := "hugo:oidc_providers:enabled_idp:" + row.IDP
				if err := tx.Exec("SELECT pg_advisory_xact_lock(hashtext(?))", lockKey).Error; err != nil {
					return mapDBError(err)
				}
			}
		}

		if row.Enabled {
			if isSwitchActiveIDP(ctx) {
				// Ensure no other organization owns an enabled provider with the same idp slug.
				var otherOrgSameIDP []string
				if err := tx.Table(oidcProvidersTable).
					Where("idp = ? AND enabled = ? AND id <> ? AND account_id <> ?", row.IDP, true, row.ID, row.AccountID).
					Limit(1).
					Pluck("id", &otherOrgSameIDP).Error; err != nil {
					return mapDBError(err)
				}
				if len(otherOrgSameIDP) > 0 {
					return ErrDuplicateEnabledIDP
				}
				// CR-035 single-active-IdP invariant: atomically deactivate prior active provider(s) in this org.
				if err := tx.Table(oidcProvidersTable).
					Where("account_id = ? AND enabled = ? AND id <> ?", row.AccountID, true, row.ID).
					Update("enabled", false).Error; err != nil {
					return mapDBError(err)
				}
			} else {
				var existingIDs []string
				if err := tx.Table(oidcProvidersTable).
					Where("idp = ? AND enabled = ? AND id <> ?", row.IDP, true, row.ID).
					Limit(1).
					Pluck("id", &existingIDs).Error; err != nil {
					return mapDBError(err)
				}
				if len(existingIDs) > 0 {
					return ErrDuplicateEnabledIDP
				}
				// CR-035 single-active-IdP invariant: at most one enabled OIDC provider per organization.
				var otherActiveInOrg []string
				if err := tx.Table(oidcProvidersTable).
					Where("account_id = ? AND enabled = ? AND id <> ?", row.AccountID, true, row.ID).
					Limit(1).
					Pluck("id", &otherActiveInOrg).Error; err != nil {
					return mapDBError(err)
				}
				if len(otherActiveInOrg) > 0 {
					return ErrSingleActiveIDPConflict
				}
			}
		} else if !isExplicitDisable(ctx) && isPlatformGoogleProvider(p) {
			// Preserve a platform-secret revocation pause sentinel across
			// partial updates (e.g., PATCH updating redirect_uris without
			// explicitly setting enabled=false), re-wrapping the incoming
			// SecretRef so custom secret_ref updates are kept too.
			var existingRows []corestore.OIDCProvider
			if err := tx.Table(oidcProvidersTable).
				Where("id = ? AND account_id = ?", row.ID, row.AccountID).
				Limit(1).
				Find(&existingRows).Error; err != nil {
				return mapDBError(err)
			}
			if len(existingRows) == 1 && !existingRows[0].Enabled && existingRows[0].SecretRef != nil {
				if paused, pausedByClientID, _ := parseRevokedSecretRef(*existingRows[0].SecretRef); paused {
					wrapped := wrapRevokedSecretRef(p.SecretRef, pausedByClientID)
					row.SecretRef = &wrapped
				}
			}
		}

		onConflict := clause.OnConflict{
			Columns:   []clause.Column{{Name: "id"}},
			DoUpdates: clause.AssignmentColumns([]string{"idp", "issuer", "client_id", "secret_ref", "redirect_uris", "enabled"}),
			Where: clause.Where{
				Exprs: []clause.Expression{
					clause.Expr{SQL: oidcProvidersTable + ".account_id = excluded.account_id"},
				},
			},
		}
		res := tx.Table(oidcProvidersTable).Clauses(onConflict).Create(&row)
		if res.Error != nil {
			return mapDBError(res.Error)
		}
		if res.RowsAffected == 0 {
			return ports.ErrConflict
		}
		return nil
	})
	if err != nil {
		outcome := "provider_put_error"
		if errors.Is(err, ErrSingleActiveIDPConflict) {
			outcome = "provider_put_single_active_idp_conflict"
		} else if errors.Is(err, ErrDuplicateEnabledIDP) {
			outcome = "provider_put_duplicate_enabled_idp"
		} else if errors.Is(err, ports.ErrConflict) {
			outcome = "provider_put_conflict"
		}
		s.logOutcome(ctx, slog.LevelWarn, acct, outcome, slog.String("idp", p.IDP))
		return provider.Provider{}, err
	}

	saved := rowToProvider(row)
	s.logOutcome(ctx, slog.LevelInfo, acct, "provider_put_ok",
		slog.String("idp", saved.IDP),
		slog.Bool("enabled", saved.Enabled),
	)
	return saved, nil
}

// Activate atomically marks the specified OIDC provider active (`enabled = true`)
// for the caller's organization and deactivates every other previously active
// provider in the same organization within a single SQL transaction (CR-035).
func (s *Store) Activate(ctx context.Context, id string) (provider.Provider, []string, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return provider.Provider{}, nil, err
	}
	acct, err := ports.RequireAccount(ctx)
	if err != nil {
		s.logOutcome(ctx, slog.LevelWarn, "", "provider_activate_missing_account")
		return provider.Provider{}, nil, err
	}
	id = strings.TrimRight(strings.TrimSpace(id), " ")
	if id == "" {
		return provider.Provider{}, nil, ErrNotFound
	}

	var activated corestore.OIDCProvider
	deactivatedIDs := make([]string, 0)
	err = s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if tx.Dialector.Name() == string(corestore.DialectPostgres) {
			if err := tx.Exec("SELECT set_config('app.account_id', ?, true)", acct).Error; err != nil {
				return mapDBError(err)
			}
			orgLockKey := "hugo:oidc_providers:active_org:" + acct
			if err := tx.Exec("SELECT pg_advisory_xact_lock(hashtext(?))", orgLockKey).Error; err != nil {
				return mapDBError(err)
			}
		}

		if err := tx.Table(oidcProvidersTable).
			Where("id = ? AND account_id = ?", id, acct).
			First(&activated).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return ErrNotFound
			}
			return mapDBError(err)
		}

		if tx.Dialector.Name() == string(corestore.DialectPostgres) {
			lockKey := "hugo:oidc_providers:enabled_idp:" + activated.IDP
			if err := tx.Exec("SELECT pg_advisory_xact_lock(hashtext(?))", lockKey).Error; err != nil {
				return mapDBError(err)
			}
		}

		// Ensure no other org already owns an enabled provider with the same idp slug.
		var otherOrgSameIDP []string
		if err := tx.Table(oidcProvidersTable).
			Where("idp = ? AND enabled = ? AND id <> ? AND account_id <> ?", activated.IDP, true, activated.ID, acct).
			Limit(1).
			Pluck("id", &otherOrgSameIDP).Error; err != nil {
			return mapDBError(err)
		}
		if len(otherOrgSameIDP) > 0 {
			return ErrDuplicateEnabledIDP
		}

		var prevActive []string
		if err := tx.Table(oidcProvidersTable).
			Where("account_id = ? AND enabled = ? AND id <> ?", acct, true, activated.ID).
			Order("id ASC").
			Pluck("id", &prevActive).Error; err != nil {
			return mapDBError(err)
		}
		for _, pid := range prevActive {
			deactivatedIDs = append(deactivatedIDs, strings.TrimRight(strings.TrimSpace(pid), " "))
		}
		if len(prevActive) > 0 {
			if err := tx.Table(oidcProvidersTable).
				Where("account_id = ? AND enabled = ? AND id <> ?", acct, true, activated.ID).
				Update("enabled", false).Error; err != nil {
				return mapDBError(err)
			}
		}

		if !activated.Enabled {
			if err := tx.Table(oidcProvidersTable).
				Where("id = ? AND account_id = ?", activated.ID, acct).
				Update("enabled", true).Error; err != nil {
				return mapDBError(err)
			}
			activated.Enabled = true
		}
		return nil
	})
	if err != nil {
		s.logOutcome(ctx, slog.LevelWarn, acct, "provider_activate_error")
		return provider.Provider{}, nil, err
	}

	out := rowToProvider(activated)
	s.logOutcome(ctx, slog.LevelInfo, acct, "provider_activate_ok",
		slog.String("idp", out.IDP),
		slog.Int("deactivated_count", len(deactivatedIDs)),
	)
	return out, deactivatedIDs, nil
}

// EnabledByIDP returns the sole enabled provider matching idp, or ErrNotFound
// when none is enabled. Pre-authentication login/callback flows may call
// EnabledByIDP without an account in ctx; when an account is present in ctx,
// the query narrows to that account.
func (s *Store) EnabledByIDP(ctx context.Context, idp string) (provider.Provider, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return provider.Provider{}, err
	}
	idp = strings.TrimSpace(idp)
	if idp == "" || !provider.IDPPattern.MatchString(idp) {
		return provider.Provider{}, ErrNotFound
	}

	acct, hasAcct := ports.AccountFromContext(ctx)
	q := s.db.WithContext(ctx).
		Table(oidcProvidersTable).
		Where("idp = ? AND enabled = ?", idp, true)
	if hasAcct {
		q = q.Where("account_id = ?", acct)
	}

	var rows []corestore.OIDCProvider
	if err := q.Order("id ASC").Limit(2).Find(&rows).Error; err != nil {
		s.logOutcome(ctx, slog.LevelError, acct, "provider_enabled_by_idp_error", slog.String("idp", idp))
		return provider.Provider{}, mapDBError(err)
	}
	if len(rows) == 0 {
		s.logOutcome(ctx, slog.LevelInfo, acct, "provider_enabled_by_idp_not_found", slog.String("idp", idp))
		return provider.Provider{}, ErrNotFound
	}
	if len(rows) > 1 {
		s.logOutcome(ctx, slog.LevelError, acct, "provider_enabled_by_idp_ambiguous", slog.String("idp", idp))
		return provider.Provider{}, fmt.Errorf("%w: %w", ErrDuplicateEnabledIDP, ssooidc.ErrProviderUnavailable)
	}

	out := rowToProvider(rows[0])
	if isPlatformGoogleProvider(out) {
		if cid, ok := s.resolveActiveKMSValue(ctx, GoogleOIDCClientIDSecretName); ok {
			out.ClientID = cid
		}
		if sec, ok := s.resolveActiveKMSValue(ctx, GoogleOIDCClientSecretName); ok {
			sec = ""
			_ = sec
			out.SecretRef = platformGoogleOIDCSecretRef
		}
	}
	s.logOutcome(ctx, slog.LevelInfo, out.Org, "provider_enabled_by_idp_ok", slog.String("idp", out.IDP))
	return out, nil
}

// ReconcileGoogleOIDC reconciles canonical platform Google `oidc_providers`
// rows (`idp == "google"` and issuer `https://accounts.google.com`) when
// `HUGO_GOOGLE_OIDC_CLIENT_ID` or `HUGO_GOOGLE_OIDC_CLIENT_SECRET` is created,
// rotated, or revoked in S41 `platform_secrets` (CR-023). Non-Google,
// custom-issuer, and admin-disabled rows are never modified. When a canonical
// row is paused by revocation without fallback, it records a non-secret
// `platform_secret_revoked:` sentinel so subsequently re-creating the secret
// cleanly restores `enabled = true` (provided no other `google` row is enabled).
func (s *Store) ReconcileGoogleOIDC(ctx context.Context, opts GoogleOIDCReconcileOptions) error {
	if s == nil || s.db == nil {
		return nil
	}
	if ctx == nil {
		ctx = context.Background()
	}

	var rows []corestore.OIDCProvider
	if err := s.db.WithContext(ctx).
		Table(oidcProvidersTable).
		Where("idp = ?", "google").
		Order("id ASC").
		Find(&rows).Error; err != nil {
		return mapDBError(err)
	}

	kmsClientID, kmsHasClientID := s.resolveActiveKMSValue(ctx, GoogleOIDCClientIDSecretName)
	extClientID, extHasClientID := s.resolveExternalFallbackValue(ctx, GoogleOIDCClientIDSecretName, defaultGoogleClientIDSecretID, opts.SecretIDs)
	effectiveClientID := ""
	if kmsHasClientID {
		effectiveClientID = kmsClientID
	} else if extHasClientID {
		effectiveClientID = extClientID
	}

	kmsSecretVal, kmsHasSecret := s.resolveActiveKMSValue(ctx, GoogleOIDCClientSecretName)
	kmsSecretVal = ""
	_ = kmsSecretVal
	extSecretRef, extHasSecret := s.resolveExternalFallbackRef(ctx, GoogleOIDCClientSecretName, defaultGoogleClientSecretSecretID, opts.SecretIDs)

	for _, row := range rows {
		if !isPlatformGoogleProvider(rowToProvider(row)) {
			continue
		}

		rawSecretRef := ""
		if row.SecretRef != nil {
			rawSecretRef = strings.TrimSpace(*row.SecretRef)
		}
		hasRevokedSentinel, pausedByClientIDRevoke, unwrappedSecretRef := parseRevokedSecretRef(rawSecretRef)
		pausedByRevoke := !row.Enabled && hasRevokedSentinel

		// Never touch or auto-enable canonical rows that were explicitly
		// disabled by an administrator without our revocation sentinel.
		if !row.Enabled && !pausedByRevoke {
			continue
		}

		rowHasResolvableSecretRef := unwrappedSecretRef != "" &&
			s.isExternalRefResolvable(ctx, unwrappedSecretRef)

		updates := map[string]any{}
		wantReenable := false

		if pausedByRevoke {
			hasValidSecret := kmsHasSecret || extHasSecret || rowHasResolvableSecretRef
			hasValidClientID := effectiveClientID != "" || (!pausedByClientIDRevoke && strings.TrimSpace(row.ClientID) != "")
			if opts.Revoked && opts.SecretName == GoogleOIDCClientIDSecretName && effectiveClientID == "" {
				wantSentinel := wrapRevokedSecretRef(unwrappedSecretRef, true)
				if rawSecretRef != wantSentinel {
					updates["secret_ref"] = wantSentinel
				}
			} else if hasValidSecret && hasValidClientID {
				wantReenable = true
				updates["enabled"] = true
				if effectiveClientID != "" && strings.TrimSpace(row.ClientID) != effectiveClientID {
					updates["client_id"] = effectiveClientID
				}
				switch {
				case rowHasResolvableSecretRef:
					updates["secret_ref"] = unwrappedSecretRef
				case extHasSecret:
					updates["secret_ref"] = extSecretRef
				case unwrappedSecretRef != "":
					updates["secret_ref"] = unwrappedSecretRef
				default:
					updates["secret_ref"] = nil
				}
			}
		} else {
			// Active canonical Google row (`row.Enabled == true`).
			if effectiveClientID != "" {
				if strings.TrimSpace(row.ClientID) != effectiveClientID {
					updates["client_id"] = effectiveClientID
				}
			} else if opts.Revoked && opts.SecretName == GoogleOIDCClientIDSecretName {
				updates["enabled"] = false
				updates["secret_ref"] = wrapRevokedSecretRef(unwrappedSecretRef, true)
			}

			if _, disabling := updates["enabled"]; !disabling {
				if kmsHasSecret {
					// Active KMS secret is resolved dynamically via
					// platformGoogleOIDCSecretRef in EnabledByIDP; never write an
					// unresolvable env: ref into the row.
					if unwrappedSecretRef == "" && extHasSecret {
						updates["secret_ref"] = extSecretRef
					} else if hasRevokedSentinel {
						if unwrappedSecretRef != "" {
							updates["secret_ref"] = unwrappedSecretRef
						} else {
							updates["secret_ref"] = nil
						}
					}
				} else if extHasSecret {
					if hasRevokedSentinel || unwrappedSecretRef == "" || !rowHasResolvableSecretRef {
						if rowHasResolvableSecretRef {
							updates["secret_ref"] = unwrappedSecretRef
						} else {
							updates["secret_ref"] = extSecretRef
						}
					}
				} else if !rowHasResolvableSecretRef {
					// No active KMS secret and no valid external fallback: wrap
					// any original secret_ref inside the revocation sentinel and
					// disable the row so login and /api/v1/auth/providers never
					// return 503 ErrSecretResolution, while allowing automatic
					// restoration when recreated.
					updates["secret_ref"] = wrapRevokedSecretRef(unwrappedSecretRef, false)
					updates["enabled"] = false
				} else if hasRevokedSentinel {
					updates["secret_ref"] = unwrappedSecretRef
				}
			}
		}

		if len(updates) == 0 {
			continue
		}
		acctID := strings.TrimRight(strings.TrimSpace(row.AccountID), " ")
		if err := s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
			if tx.Dialector.Name() == string(corestore.DialectPostgres) {
				if acctID != "" {
					if err := tx.Exec("SELECT set_config('app.account_id', ?, true)", acctID).Error; err != nil {
						return mapDBError(err)
					}
				}
				if wantReenable {
					if acctID != "" {
						orgLockKey := "hugo:oidc_providers:active_org:" + acctID
						if err := tx.Exec("SELECT pg_advisory_xact_lock(hashtext(?))", orgLockKey).Error; err != nil {
							return mapDBError(err)
						}
					}
					lockKey := "hugo:oidc_providers:enabled_idp:google"
					if err := tx.Exec("SELECT pg_advisory_xact_lock(hashtext(?))", lockKey).Error; err != nil {
						return mapDBError(err)
					}
				}
			}
			if wantReenable {
				var existingIDs []string
				if err := tx.Table(oidcProvidersTable).
					Where("((idp = ?) OR (account_id = ?)) AND enabled = ? AND id <> ?", "google", row.AccountID, true, row.ID).
					Limit(1).
					Pluck("id", &existingIDs).Error; err != nil {
					return mapDBError(err)
				}
				if len(existingIDs) > 0 {
					return nil
				}
			}
			return mapDBError(tx.Table(oidcProvidersTable).
				Where("id = ? AND account_id = ?", row.ID, row.AccountID).
				Updates(updates).Error)
		}); err != nil {
			s.logOutcome(ctx, slog.LevelWarn, acctID, "provider_google_reconcile_error", slog.String("idp", row.IDP))
			return err
		}
		s.logOutcome(ctx, slog.LevelInfo, acctID, "provider_google_reconcile_ok", slog.String("idp", row.IDP))
	}
	return nil
}

// Delete removes an OIDC provider belonging to the caller's account. Missing
// records and records belonging to another account both return ErrNotFound.
func (s *Store) Delete(ctx context.Context, id string) error {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	acct, err := ports.RequireAccount(ctx)
	if err != nil {
		s.logOutcome(ctx, slog.LevelWarn, "", "provider_delete_missing_account")
		return err
	}
	id = strings.TrimRight(strings.TrimSpace(id), " ")
	if id == "" {
		return ErrNotFound
	}

	res := s.db.WithContext(ctx).
		Table(oidcProvidersTable).
		Where("id = ? AND account_id = ?", id, acct).
		Delete(&corestore.OIDCProvider{})
	if res.Error != nil {
		s.logOutcome(ctx, slog.LevelError, acct, "provider_delete_error")
		return mapDBError(res.Error)
	}
	if res.RowsAffected == 0 {
		s.logOutcome(ctx, slog.LevelInfo, acct, "provider_delete_not_found")
		return ErrNotFound
	}
	s.logOutcome(ctx, slog.LevelInfo, acct, "provider_delete_ok")
	return nil
}

// ResolveProviderSecret resolves the OIDC client secret for p while enforcing
// strict plane isolation: `platform_secrets` lookup is permitted ONLY for the
// canonical platform Google OIDC provider (`idp == "google"` and issuer
// `https://accounts.google.com`) and ONLY for `HUGO_GOOGLE_OIDC_CLIENT_SECRET`.
// Tenant-configured or custom-issuer providers never consult `platform_secrets`.
func (s *Store) ResolveProviderSecret(ctx context.Context, p provider.Provider) (string, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return "", err
	}
	ref := strings.TrimSpace(p.SecretRef)
	if isPlatformGoogleProvider(p) {
		if val, ok := s.resolveActiveKMSValue(ctx, GoogleOIDCClientSecretName); ok {
			return val, nil
		}
		if ref == platformGoogleOIDCSecretRef || strings.HasPrefix(ref, platformGoogleOIDCRevokedPrefix) {
			s.logOutcome(ctx, slog.LevelError, p.Org, "provider_platform_secret_unavailable")
			return "", ErrSecretResolution
		}
	} else if ref == platformGoogleOIDCSecretRef || strings.HasPrefix(ref, platformGoogleOIDCRevokedPrefix) {
		s.logOutcome(ctx, slog.LevelWarn, p.Org, "provider_platform_secret_refused")
		return "", fmt.Errorf("%w: cross-plane secret reference refused", ErrSecretResolution)
	}
	if ref == "" {
		return "", nil
	}
	return s.resolveExternalSecretRef(ctx, ref)
}

// ResolveSecret resolves a provider's secret_ref on demand for confidential
// OIDC client code exchange. Empty refs return ("", nil) for public PKCE
// clients. Only the internal-only `platformGoogleOIDCSecretRef` emitted in
// memory by EnabledByIDP for the canonical platform Google provider can
// consult `platform_secrets` (strictly `HUGO_GOOGLE_OIDC_CLIENT_SECRET`).
// All `env:`, `gsm:`, and `keychain:` references resolve strictly through
// ports.Secrets and never touch `platform_secrets`. Neither the ref string nor
// the resolved secret value is ever logged or echoed in returned errors.
func (s *Store) ResolveSecret(ctx context.Context, ref string) (string, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return "", err
	}
	ref = strings.TrimSpace(ref)
	if ref == "" {
		return "", nil
	}
	if ref == platformGoogleOIDCSecretRef {
		if val, ok := s.resolveActiveKMSValue(ctx, GoogleOIDCClientSecretName); ok {
			return val, nil
		}
		s.logOutcome(ctx, slog.LevelError, "", "provider_platform_secret_unavailable")
		return "", ErrSecretResolution
	}
	return s.resolveExternalSecretRef(ctx, ref)
}

func (s *Store) resolveExternalSecretRef(ctx context.Context, ref string) (string, error) {
	parsedRef, err := ports.ParseSecretRef(ref)
	if err != nil {
		s.logOutcome(ctx, slog.LevelWarn, "", "provider_secret_ref_invalid")
		return "", fmt.Errorf("%w: invalid secret reference", ErrSecretResolution)
	}

	if s.secrets == nil {
		s.logOutcome(ctx, slog.LevelError, "", "provider_secret_store_unconfigured")
		return "", fmt.Errorf("%w: secrets port unavailable", ErrSecretResolution)
	}

	raw, err := s.secrets.Get(ctx, parsedRef.String())
	if err != nil && errors.Is(err, ports.ErrNotFound) && parsedRef.Scheme == ports.SecretSchemeEnv && parsedRef.Key == "HUGO_GOOGLE_OIDC_CLIENT_SECRET" {
		for _, fallbackRef := range []string{
			"gsm:HUGO_GOOGLE_OIDC_CLIENT_SECRET",
			"gsm:hugo-google-oidc-client-secret",
		} {
			if fbVal, fbErr := s.secrets.Get(ctx, fallbackRef); fbErr == nil && strings.TrimSpace(fbVal) != "" {
				raw, err = fbVal, nil
				break
			}
		}
	}
	if err != nil {
		s.logOutcome(ctx, slog.LevelError, "", "provider_secret_resolve_error")
		return "", ErrSecretResolution
	}

	secret := strings.TrimSpace(raw)
	if secret == "" {
		s.logOutcome(ctx, slog.LevelError, "", "provider_secret_empty")
		return "", fmt.Errorf("%w: empty client secret", ErrSecretResolution)
	}
	return secret, nil
}

func isPlatformGoogleProvider(p provider.Provider) bool {
	return strings.EqualFold(strings.TrimSpace(p.IDP), "google") && isCanonicalGoogleIssuer(p.Issuer)
}

func isCanonicalGoogleIssuer(issuer string) bool {
	normalized := strings.ToLower(strings.TrimRight(strings.TrimSpace(issuer), "/"))
	return normalized == CanonicalGoogleIssuer
}

func (s *Store) resolveActiveKMSValue(ctx context.Context, name string) (string, bool) {
	resolver := s.getPlatformSecretResolver()
	if resolver == nil {
		return "", false
	}
	val, err := resolver(ctx, name)
	if err != nil {
		return "", false
	}
	trimmed := strings.TrimSpace(val)
	if !isUsableSecretValue(trimmed) {
		return "", false
	}
	return trimmed, true
}

func (s *Store) resolveExternalFallbackValue(
	ctx context.Context,
	envKey string,
	defaultSecretID string,
	secretIDs map[string]string,
) (string, bool) {
	if s.secrets == nil {
		val := strings.TrimSpace(os.Getenv(envKey))
		if isUsableSecretValue(val) {
			return val, true
		}
		return "", false
	}

	secretID := defaultSecretID
	if override, ok := secretIDs[envKey]; ok && strings.TrimSpace(override) != "" {
		secretID = strings.TrimSpace(override)
	}
	gsmCandidates := make([]string, 0, 2)
	if secretID != "" {
		gsmCandidates = append(gsmCandidates, secretID)
	}
	if envKey != "" && envKey != secretID {
		gsmCandidates = append(gsmCandidates, envKey)
	}
	for _, cand := range gsmCandidates {
		gsmRef := string(ports.SecretSchemeGSM) + ":" + cand
		if strings.HasPrefix(strings.ToLower(cand), string(ports.SecretSchemeGSM)+":") {
			gsmRef = cand
		}
		if parsed, pErr := ports.ParseSecretRef(gsmRef); pErr == nil && parsed.Scheme == ports.SecretSchemeGSM {
			if val, err := s.secrets.Get(ctx, parsed.String()); err == nil {
				if trimmed := strings.TrimSpace(val); isUsableSecretValue(trimmed) {
					return trimmed, true
				}
			}
		}
	}

	envRef := string(ports.SecretSchemeEnv) + ":" + envKey
	if val, err := s.secrets.Get(ctx, envRef); err == nil {
		trimmed := strings.TrimSpace(val)
		if strings.HasPrefix(strings.ToLower(trimmed), string(ports.SecretSchemeGSM)+":") {
			if parsed, pErr := ports.ParseSecretRef(trimmed); pErr == nil && parsed.Scheme == ports.SecretSchemeGSM {
				if resolved, rErr := s.secrets.Get(ctx, parsed.String()); rErr == nil {
					if rTrimmed := strings.TrimSpace(resolved); isUsableSecretValue(rTrimmed) {
						return rTrimmed, true
					}
				}
			}
			return "", false
		}
		if isUsableSecretValue(trimmed) {
			return trimmed, true
		}
	}
	return "", false
}

func (s *Store) resolveExternalFallbackRef(
	ctx context.Context,
	envKey string,
	defaultSecretID string,
	secretIDs map[string]string,
) (string, bool) {
	if s.secrets == nil {
		val := strings.TrimSpace(os.Getenv(envKey))
		usable := isUsableSecretValue(val)
		val = ""
		_ = val
		if usable {
			return string(ports.SecretSchemeEnv) + ":" + envKey, true
		}
		return "", false
	}

	secretID := defaultSecretID
	if override, ok := secretIDs[envKey]; ok && strings.TrimSpace(override) != "" {
		secretID = strings.TrimSpace(override)
	}
	gsmCandidates := make([]string, 0, 2)
	if secretID != "" {
		gsmCandidates = append(gsmCandidates, secretID)
	}
	if envKey != "" && envKey != secretID {
		gsmCandidates = append(gsmCandidates, envKey)
	}
	for _, cand := range gsmCandidates {
		gsmRef := string(ports.SecretSchemeGSM) + ":" + cand
		if strings.HasPrefix(strings.ToLower(cand), string(ports.SecretSchemeGSM)+":") {
			gsmRef = cand
		}
		if parsed, pErr := ports.ParseSecretRef(gsmRef); pErr == nil && parsed.Scheme == ports.SecretSchemeGSM {
			if val, err := s.secrets.Get(ctx, parsed.String()); err == nil {
				usable := isUsableSecretValue(val)
				val = ""
				_ = val
				if usable {
					return parsed.String(), true
				}
			}
		}
	}

	envRef := string(ports.SecretSchemeEnv) + ":" + envKey
	if val, err := s.secrets.Get(ctx, envRef); err == nil {
		trimmed := strings.TrimSpace(val)
		val = ""
		_ = val
		if strings.HasPrefix(strings.ToLower(trimmed), string(ports.SecretSchemeGSM)+":") {
			if parsed, pErr := ports.ParseSecretRef(trimmed); pErr == nil && parsed.Scheme == ports.SecretSchemeGSM {
				if resolved, rErr := s.secrets.Get(ctx, parsed.String()); rErr == nil {
					usable := isUsableSecretValue(resolved)
					resolved = ""
					_ = resolved
					if usable {
						return parsed.String(), true
					}
				}
			}
			return "", false
		}
		if isUsableSecretValue(trimmed) {
			return envRef, true
		}
	}
	return "", false
}

func (s *Store) isExternalRefResolvable(ctx context.Context, ref string) bool {
	if s.secrets == nil {
		return false
	}
	parsed, err := ports.ParseSecretRef(strings.TrimSpace(ref))
	if err != nil {
		return false
	}
	val, err := s.secrets.Get(ctx, parsed.String())
	if err != nil {
		return false
	}
	usable := isUsableSecretValue(val)
	val = ""
	_ = val
	return usable
}

func isUsableSecretValue(raw string) bool {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return false
	}
	if strings.HasPrefix(trimmed, "__GENERATE") && strings.HasSuffix(trimmed, "__") {
		return false
	}
	if strings.HasPrefix(strings.ToLower(trimmed), string(ports.SecretSchemeGSM)+":") {
		return false
	}
	return true
}

// SecretResolver returns a callback compatible with kit.Config.Secrets and
// ssokit's oidc.BrowserDeps.Secrets.
func (s *Store) SecretResolver() func(ctx context.Context, ref string) (string, error) {
	return s.ResolveSecret
}

// ToAPI projects a stored provider.Provider onto the generated OpenAPI
// gen.OidcProvider DTO. It strips secret_ref, never carries a client secret,
// and never exposes account_id (AUTH-TENANCY.md §4 invariant 13).
func ToAPI(p provider.Provider) gen.OidcProvider {
	id := p.ID
	idp := p.IDP
	issuer := p.Issuer
	clientID := p.ClientID
	enabled := p.Enabled
	redirects := make([]string, len(p.RedirectURIs))
	copy(redirects, p.RedirectURIs)
	return gen.OidcProvider{
		Id:           &id,
		Idp:          &idp,
		Issuer:       &issuer,
		ClientId:     &clientID,
		RedirectUris: redirects,
		Enabled:      &enabled,
	}
}

// ToAPIList projects a slice of provider.Provider onto generated
// gen.OidcProvider DTOs without secret_ref or client secrets.
func ToAPIList(items []provider.Provider) []gen.OidcProvider {
	out := make([]gen.OidcProvider, 0, len(items))
	for _, item := range items {
		out = append(out, ToAPI(item))
	}
	return out
}

// GetAPI reads a provider for the caller's tenant and projects it onto the
// generated gen.OidcProvider DTO (guaranteed free of secret_ref and secrets).
func (s *Store) GetAPI(ctx context.Context, id string) (gen.OidcProvider, error) {
	p, err := s.Get(ctx, id)
	if err != nil {
		return gen.OidcProvider{}, err
	}
	return ToAPI(p), nil
}

// ListAPI reads all providers for the caller's tenant and projects them onto
// generated gen.OidcProvider DTOs (guaranteed free of secret_ref and secrets).
func (s *Store) ListAPI(ctx context.Context) ([]gen.OidcProvider, error) {
	items, err := s.List(ctx)
	if err != nil {
		return nil, err
	}
	return ToAPIList(items), nil
}

// WireApp registers the OIDC provider.Store ("auth.provider_store") and shared
// KMS-encrypted oidc.StateStore ("auth.state_store") on a.Repos when
// "core.store" is wired in hugo-cloud.
func WireApp(a *app.App) {
	if a == nil || a.Repos == nil {
		return
	}
	rawStore, ok := a.Repos.Lookup("core.store")
	if !ok {
		return
	}
	cs, ok := rawStore.(*corestore.Store)
	if !ok || cs == nil || cs.DB() == nil {
		return
	}

	provStore, err := NewStoreFromCore(cs, a.Secrets, WithLogger(a.Logger))
	if err != nil {
		logWireOutcome(a.Logger, slog.LevelError, "wire_provider_store_failed")
		return
	}
	a.Repos.Register(RepoKeyProviderStore, provStore)
	logWireOutcome(a.Logger, slog.LevelInfo, "wire_provider_store_ok")

	if a.Config.Role != "" && a.Config.Role != app.RoleAPI {
		return
	}

	if a.Secrets == nil {
		logWireOutcome(a.Logger, slog.LevelWarn, "wire_state_store_skipped_no_secrets")
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	wrapper, err := NewTokensKeyWrapperFromSecrets(ctx, a.Secrets, DefaultTokensKMSKeyRef)
	if err != nil {
		logWireOutcome(a.Logger, slog.LevelWarn, "wire_state_store_skipped_kms_unavailable")
		return
	}
	stateStore, err := NewStateStoreFromCore(cs, wrapper,
		WithStateClock(a.Clock),
		WithStateLogger(a.Logger),
	)
	if err != nil {
		if ring, ok := wrapper.(*vault.LocalKeyRing); ok {
			ring.Close()
		}
		logWireOutcome(a.Logger, slog.LevelError, "wire_state_store_failed")
		return
	}
	if ring, ok := wrapper.(*vault.LocalKeyRing); ok {
		a.AddCloser(func(context.Context) error {
			ring.Close()
			return nil
		})
	}
	a.Repos.Register(RepoKeyStateStore, stateStore)
	logWireOutcome(a.Logger, slog.LevelInfo, "wire_state_store_ok")
}

func rowToProvider(row corestore.OIDCProvider) provider.Provider {
	var secretRef string
	if row.SecretRef != nil {
		_, _, secretRef = parseRevokedSecretRef(*row.SecretRef)
	}
	redirects := make([]string, len(row.RedirectURIs))
	copy(redirects, row.RedirectURIs)
	return provider.Normalize(provider.Provider{
		ID:           strings.TrimRight(strings.TrimSpace(row.ID), " "),
		Org:          strings.TrimRight(strings.TrimSpace(row.AccountID), " "),
		IDP:          row.IDP,
		Issuer:       row.Issuer,
		ClientID:     row.ClientID,
		RedirectURIs: redirects,
		SecretRef:    secretRef,
		Enabled:      row.Enabled,
	})
}

func providerToRow(p provider.Provider) corestore.OIDCProvider {
	var secretRef *string
	if p.SecretRef != "" {
		ref := p.SecretRef
		secretRef = &ref
	}
	redirects := make(corestore.StringSliceJSON, len(p.RedirectURIs))
	copy(redirects, p.RedirectURIs)
	return corestore.OIDCProvider{
		ID:           p.ID,
		AccountID:    p.Org,
		IDP:          p.IDP,
		Issuer:       p.Issuer,
		ClientID:     p.ClientID,
		SecretRef:    secretRef,
		RedirectURIs: redirects,
		Enabled:      p.Enabled,
	}
}

func (s *Store) logOutcome(ctx context.Context, level slog.Level, accountID, outcome string, extra ...slog.Attr) {
	if s.logger == nil {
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
	s.logger.LogAttrs(ctx, level, LogEvent, attrs...)
}

func logWireOutcome(logger *slog.Logger, level slog.Level, outcome string) {
	if logger == nil {
		return
	}
	logger.LogAttrs(context.Background(), level, LogEvent,
		slog.String("account_id", ""),
		slog.String("bot_id", ""),
		slog.String("run_id", ""),
		slog.String("outcome", outcome),
		slog.String("version", buildinfo.FullVersion()),
		slog.String("commit", buildinfo.ShortHash()),
	)
}

func hasWhitespaceOrControl(s string) bool {
	for _, r := range s {
		if unicode.IsSpace(r) || unicode.IsControl(r) {
			return true
		}
	}
	return false
}

func mapDBError(err error) error {
	if err == nil {
		return nil
	}
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return ErrNotFound
	}
	msg := strings.ToLower(err.Error())
	if strings.Contains(msg, "uq_oidc_providers_one_active_per_account") ||
		strings.Contains(msg, "unique constraint failed: oidc_providers.account_id") {
		return ErrSingleActiveIDPConflict
	}
	if errors.Is(err, gorm.ErrDuplicatedKey) {
		return ports.ErrConflict
	}
	switch {
	case strings.Contains(msg, "unique constraint"),
		strings.Contains(msg, "duplicate key"),
		strings.Contains(msg, "sqlstate 23505"):
		return ports.ErrConflict
	case strings.Contains(msg, "foreign key constraint"),
		strings.Contains(msg, "sqlstate 23503"):
		return ports.ErrInvalidInput
	}
	return err
}

func zeroBytes(b []byte) {
	for i := range b {
		b[i] = 0
	}
}
