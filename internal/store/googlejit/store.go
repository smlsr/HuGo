package googlejit

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/url"
	"regexp"
	"sort"
	"strings"
	"sync"
	"time"

	"gorm.io/gorm"

	"github.com/hugo-ai/hugo/internal/authz/grants"
	"github.com/hugo-ai/hugo/internal/store/approvals"
	corestore "github.com/hugo-ai/hugo/internal/store/core"
	"github.com/hugo-ai/hugo/pkg/ports"
)

const (
	PresetCustom  = "custom"
	PresetGeneric = PresetCustom
	PresetGoogle  = "google"
	PresetOkta    = "okta"
	PresetEntra   = "entra"
	PresetFake    = "fake"

	DefaultPlanID = "free"

	ActionJITProvisioned = "sso_jit_provisioned"
	ActionSSOBound       = "sso_bound"
	ActionSSOUnknownUser = "sso_unknown_user"
	ActionSSORefused     = "sso_refused"

	auditKindSSO    = "auth.sso"
	unknownAuditOrg = "*"
	statusActive    = "active"
	authTypeSSO     = "sso"
	roleOwner       = "owner"
	scopeTypeAcct   = "acct"
	logEventName    = "store.googlejit"
)

var (
	// ErrNilDB indicates a nil *gorm.DB was supplied.
	ErrNilDB = errors.New("googlejit: db is required")
	// ErrIdentityConflict indicates a non-SSO or other-IdP user cannot be matched by email.
	ErrIdentityConflict = errors.New("googlejit: identity conflict")
	// ErrBindConflict indicates a subject mismatch or concurrent bind race.
	ErrBindConflict = errors.New("googlejit: bind conflict")
	// ErrNoActiveAccount indicates a user is disabled or holds no active memberships.
	ErrNoActiveAccount = errors.New("googlejit: no active account")
	// ErrUnknownUser indicates no existing user matched and JIT provisioning is disabled.
	ErrUnknownUser = errors.New("googlejit: unknown user")
)

var slugSanitizeRe = regexp.MustCompile(`[^a-z0-9-]+`)

// ProviderConfig holds the extended OIDC provider settings stored in oidc_providers.
type ProviderConfig struct {
	ID                  string
	AccountID           string
	IDP                 string
	Issuer              string
	ClientID            string
	Enabled             bool
	ProviderPreset      string
	JITProvision        bool
	JITDefaultPlanID    string
	AllowedEmailDomains []string
}

// ProviderMeta holds the CAP-AUTH-GMAIL-JIT columns on oidc_providers.
type ProviderMeta struct {
	ProviderPreset      string
	JITProvision        bool
	JITDefaultPlanID    string
	AllowedEmailDomains []string
}

// PublicProvider is the sanitized login provider projection returned by
// GET /api/v1/auth/providers before authentication.
type PublicProvider struct {
	IDP            string
	DisplayName    string
	ProviderPreset string
	JITProvision   bool
	StartURL       string
}

// Identity models a row in the `identities` table.
type Identity struct {
	ID             string     `gorm:"column:id;primaryKey"`
	UserID         string     `gorm:"column:user_id"`
	IDP            string     `gorm:"column:idp"`
	Issuer         string     `gorm:"column:issuer"`
	Subject        string     `gorm:"column:subject"`
	Email          string     `gorm:"column:email"`
	EmailVerified  bool       `gorm:"column:email_verified"`
	ProviderPreset string     `gorm:"column:provider_preset"`
	LinkedAt       time.Time  `gorm:"column:linked_at"`
	LastUsedAt     *time.Time `gorm:"column:last_used_at"`
}

func (Identity) TableName() string { return "identities" }

// AccountBinding describes one active workspace membership for a resolved user.
type AccountBinding struct {
	MembershipID string
	AccountID    string
	AccountSlug  string
	UserID       string
	Email        string
	DisplayName  string
	AuthType     string
	Status       string
	IDP          string
	Subject      string
	Grants       []corestore.Grant
}

// GoogleLoginInput carries verified, normalized claims for ResolveOrProvisionGoogleUser.
type GoogleLoginInput struct {
	IDP            string
	Issuer         string
	Subject        string
	Email          string
	DisplayName    string
	AvatarURL      string
	Locale         string
	DefaultPlanID  string
	ProviderPreset string
}

// GoogleLoginResult is the outcome of ResolveOrProvisionGoogleUser.
type GoogleLoginResult struct {
	UserID      string
	Provisioned bool
	Accounts    []AccountBinding
	Identity    Identity
}

// Option customizes a Store.
type Option func(*Store)

// WithGrantSyncer installs the Casbin grant syncer used during atomic JIT provisioning.
func WithGrantSyncer(syncer *grants.Syncer) Option {
	return func(s *Store) {
		if syncer != nil {
			s.grantSyncer = syncer
		}
	}
}

// WithClock overrides wall-clock time for deterministic tests.
func WithClock(clock ports.Clock) Option {
	return func(s *Store) {
		if clock != nil {
			s.clock = clock
		}
	}
}

// WithLogger sets the structured logger for store operations.
func WithLogger(logger *slog.Logger) Option {
	return func(s *Store) {
		if logger != nil {
			s.logger = logger
		}
	}
}

// WithEnv sets the runtime environment (e.g. "local", "test", "dev", "prod")
// used to apply cloud OIDC provider hygiene in ListPublicProviders.
func WithEnv(env string) Option {
	return func(s *Store) {
		s.env = strings.TrimSpace(env)
	}
}

// WithSecrets attaches ports.Secrets for cloud OIDC secret_ref readiness checks
// and GSM-backed Google OIDC client_id reconciliation.
func WithSecrets(secrets ports.Secrets) Option {
	return func(s *Store) {
		if secrets != nil {
			s.secrets = secrets
		}
	}
}

// WithBaseURL sets the canonical public site base URL (e.g. "https://hugoai.smldev.net")
// used when reconciling cloud Google OIDC redirect_uris.
func WithBaseURL(baseURL string) Option {
	return func(s *Store) {
		s.baseURL = strings.TrimRight(strings.TrimSpace(baseURL), "/")
	}
}

// WithGCPProject sets the GCP project ID used for canonical Secret Manager refs.
func WithGCPProject(project string) Option {
	return func(s *Store) {
		s.gcpProject = strings.TrimSpace(project)
	}
}

// Store persists Google JIT OIDC provider metadata, external identities, and
// atomic JIT user/account/membership/grant/Casbin records.
type Store struct {
	db          *gorm.DB
	isPostgres  bool
	grantSyncer *grants.Syncer
	clock       ports.Clock
	logger      *slog.Logger
	env         string
	secrets     ports.Secrets
	baseURL     string
	gcpProject  string

	reconcileMu   sync.Mutex
	lastReconcile time.Time

	// sqliteMu serializes SQLite write transactions for deterministic concurrency tests.
	sqliteMu sync.Mutex
}

// New creates a Store backed by db.
func New(db *gorm.DB, opts ...Option) (*Store, error) {
	if db == nil {
		return nil, ErrNilDB
	}
	s := &Store{
		db:         db,
		isPostgres: isPostgres(db),
		clock:      ports.RealClock{},
		logger:     slog.New(slog.DiscardHandler),
	}
	for _, opt := range opts {
		if opt != nil {
			opt(s)
		}
	}
	if s.grantSyncer == nil {
		syncer, err := grants.New(grants.Config{
			DB:     db,
			Clock:  s.clock,
			Logger: s.logger,
		})
		if err != nil {
			return nil, fmt.Errorf("googlejit: init default grant syncer: %w", err)
		}
		s.grantSyncer = syncer
	}
	return s, nil
}

// EnsureSchema ensures the 0020_google_jit_oidc columns and tables exist.
func (s *Store) EnsureSchema(ctx context.Context) error {
	if s == nil || s.db == nil {
		return ErrNilDB
	}
	return EnsureSchema(ctx, s.db)
}

// SetProviderMetadata updates the CAP-AUTH-GMAIL-JIT metadata columns on an
// existing oidc_providers row identified by (accountID, idp).
func (s *Store) SetProviderMetadata(ctx context.Context, accountID, idp string, meta ProviderMeta) error {
	if s == nil || s.db == nil {
		return ErrNilDB
	}
	if ctx == nil {
		ctx = context.Background()
	}
	preset := NormalizePreset(meta.ProviderPreset)
	planID := strings.TrimSpace(meta.JITDefaultPlanID)
	if planID == "" {
		planID = DefaultPlanID
	}
	domains := NormalizeAllowedDomains(meta.AllowedEmailDomains)
	rawDomains, err := json.Marshal(domains)
	if err != nil {
		return fmt.Errorf("googlejit: marshal allowed_email_domains: %w", err)
	}
	res := s.db.WithContext(ctx).
		Table("oidc_providers").
		Where("account_id = ? AND idp = ?", strings.TrimSpace(accountID), strings.TrimSpace(idp)).
		Updates(map[string]any{
			"provider_preset":       preset,
			"jit_provision":         meta.JITProvision,
			"jit_default_plan_id":   planID,
			"allowed_email_domains": string(rawDomains),
		})
	if res.Error != nil {
		return fmt.Errorf("googlejit: update provider metadata: %w", res.Error)
	}
	if res.RowsAffected == 0 {
		return ports.ErrNotFound
	}
	return nil
}

type providerRow struct {
	ID                  string `gorm:"column:id"`
	AccountID           string `gorm:"column:account_id"`
	IDP                 string `gorm:"column:idp"`
	Issuer              string `gorm:"column:issuer"`
	ClientID            string `gorm:"column:client_id"`
	Enabled             bool   `gorm:"column:enabled"`
	ProviderPreset      string `gorm:"column:provider_preset"`
	JITProvision        bool   `gorm:"column:jit_provision"`
	JITDefaultPlanID    string `gorm:"column:jit_default_plan_id"`
	AllowedEmailDomains string `gorm:"column:allowed_email_domains"`
}

// GetEnabledProvider looks up the enabled oidc_providers row for idp including
// Google JIT metadata columns.
func (s *Store) GetEnabledProvider(ctx context.Context, idp string) (ProviderConfig, bool, error) {
	if s == nil || s.db == nil {
		return ProviderConfig{}, false, ErrNilDB
	}
	if ctx == nil {
		ctx = context.Background()
	}
	trimmed := strings.TrimSpace(idp)
	if trimmed == "" {
		return ProviderConfig{}, false, nil
	}
	var row providerRow
	err := s.db.WithContext(ctx).
		Table("oidc_providers").
		Select("id, account_id, idp, issuer, client_id, enabled, provider_preset, jit_provision, jit_default_plan_id, allowed_email_domains").
		Where("idp = ? AND enabled = ?", trimmed, true).
		Order("account_id ASC, id ASC").
		Limit(1).
		Take(&row).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return ProviderConfig{}, false, nil
	}
	if err != nil {
		return ProviderConfig{}, false, fmt.Errorf("googlejit: lookup enabled provider: %w", err)
	}
	return decodeProviderRow(row), true, nil
}

// ListPublicProviders returns the sanitized list of enabled OIDC sign-in
// providers without ever reading or returning secrets, secret_ref, or client_id
// in the returned DTOs. When accountSlug is non-empty, only providers configured
// for that account slug are returned (returning an empty list if the slug does
// not exist so tenant existence is never leaked).
func (s *Store) ListPublicProviders(ctx context.Context, accountSlug string) ([]PublicProvider, error) {
	if s == nil {
		return nil, ErrNilDB
	}
	return s.ListPublicProvidersForEnv(ctx, accountSlug, s.env, s.secrets)
}

// ListPublicProvidersForEnv returns enabled public login providers applying
// CR-022 cloud OIDC provider hygiene when env is neither local nor test:
//   - excludes fake / hugo-fakes / .localtest.me providers;
//   - excludes providers with empty or placeholder client_id;
//   - excludes Google or confidential providers whose secret_ref cannot resolve
//     to a non-empty, non-placeholder secret via secrets.
func (s *Store) ListPublicProvidersForEnv(
	ctx context.Context,
	accountSlug, env string,
	secrets ports.Secrets,
) ([]PublicProvider, error) {
	if s == nil || s.db == nil {
		return nil, ErrNilDB
	}
	if ctx == nil {
		ctx = context.Background()
	}

	enforceCloudHygiene := !IsLocalOrTestEnv(env)
	if enforceCloudHygiene {
		s.maybeReconcileCloudGoogle(ctx, env, secrets)
	}

	type publicRow struct {
		IDP            string  `gorm:"column:idp"`
		ProviderPreset string  `gorm:"column:provider_preset"`
		JITProvision   bool    `gorm:"column:jit_provision"`
		Issuer         string  `gorm:"column:issuer"`
		ClientID       string  `gorm:"column:client_id"`
		SecretRef      *string `gorm:"column:secret_ref"`
	}

	query := s.db.WithContext(ctx).
		Table("oidc_providers").
		Select("oidc_providers.idp, oidc_providers.provider_preset, oidc_providers.jit_provision, oidc_providers.issuer, oidc_providers.client_id, oidc_providers.secret_ref").
		Where("oidc_providers.enabled = ?", true)

	trimmedSlug := strings.ToLower(strings.TrimSpace(accountSlug))
	if trimmedSlug != "" {
		query = query.
			Joins("JOIN accounts ON accounts.id = oidc_providers.account_id").
			Where("LOWER(accounts.slug) = ?", trimmedSlug)
	}

	var rows []publicRow
	if err := query.Order("oidc_providers.idp ASC").Find(&rows).Error; err != nil {
		return nil, fmt.Errorf("googlejit: list public providers: %w", err)
	}

	// Deduplicate by idp while preferring provider_preset == google / jit_provision == true.
	byIDP := make(map[string]PublicProvider, len(rows))
	for _, r := range rows {
		idp := strings.TrimSpace(r.IDP)
		if idp == "" {
			continue
		}
		preset := NormalizePreset(r.ProviderPreset)
		if enforceCloudHygiene {
			if IsLocalOrFakeProvider(idp, preset, r.Issuer) {
				continue
			}
			if IsPlaceholderClientID(r.ClientID) {
				continue
			}
			secretRef := ""
			if r.SecretRef != nil {
				secretRef = strings.TrimSpace(*r.SecretRef)
			}
			requiresSecret := preset == PresetGoogle || strings.EqualFold(idp, PresetGoogle) || secretRef != ""
			if requiresSecret {
				if secretRef == "" {
					continue
				}
				resolved, err := ResolveProviderSecret(ctx, secrets, secretRef)
				if err != nil || IsPlaceholderSecret(resolved) {
					continue
				}
			}
		}
		cand := PublicProvider{
			IDP:            idp,
			DisplayName:    DisplayNameForProvider(idp, preset),
			ProviderPreset: preset,
			JITProvision:   r.JITProvision,
			StartURL:       StartURLForProvider(idp),
		}
		if prev, exists := byIDP[idp]; exists {
			if prev.ProviderPreset == PresetGoogle || (!cand.JITProvision && prev.JITProvision) {
				continue
			}
		}
		byIDP[idp] = cand
	}

	out := make([]PublicProvider, 0, len(byIDP))
	for _, p := range byIDP {
		out = append(out, p)
	}
	sort.Slice(out, func(i, j int) bool {
		pi := presetSortRank(out[i].ProviderPreset)
		pj := presetSortRank(out[j].ProviderPreset)
		if pi != pj {
			return pi < pj
		}
		return out[i].IDP < out[j].IDP
	})
	return out, nil
}

// ListUserIdentities returns all external OIDC identities bound to userID.
func (s *Store) ListUserIdentities(ctx context.Context, userID string) ([]Identity, error) {
	if s == nil || s.db == nil {
		return nil, ErrNilDB
	}
	if ctx == nil {
		ctx = context.Background()
	}
	var rows []Identity
	if err := s.db.WithContext(ctx).
		Where("user_id = ?", strings.TrimSpace(userID)).
		Order("linked_at ASC, id ASC").
		Find(&rows).Error; err != nil {
		return nil, fmt.Errorf("googlejit: list user identities: %w", err)
	}
	for i := range rows {
		rows[i].ID = strings.TrimSpace(rows[i].ID)
		rows[i].UserID = strings.TrimSpace(rows[i].UserID)
	}
	return rows, nil
}

// ResolveOrProvisionGoogleUser resolves an already-verified Google/Gmail OIDC
// identity inside a single serialized database transaction:
//   - Existing bound or verified-email SSO user: enforces AUTH-TENANCY §4
//     invariants (#2, #3, #5), atomically CAS-binds (issuer, sub) in `users`
//     and `identities`, backfills only missing profile fields, and returns
//     active accounts with Provisioned=false.
//   - Unknown user when allowJIT == true: atomically creates `users`, personal
//     `accounts` (`plan_id = DefaultPlanID`), `memberships`, `owner` `grants`
//   - Casbin `g` rule via `internal/authz/grants`, `identities`, and a
//     hash-chained `sso_jit_provisioned` audit row, then notifies the Casbin
//     enforcer post-commit and returns Provisioned=true.
//   - Unknown user when allowJIT == false: appends an email-free
//     `sso_unknown_user` audit row and returns ErrUnknownUser.
func (s *Store) ResolveOrProvisionGoogleUser(ctx context.Context, in GoogleLoginInput, allowJIT bool) (GoogleLoginResult, error) {
	if s == nil || s.db == nil {
		return GoogleLoginResult{}, ErrNilDB
	}
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return GoogleLoginResult{}, err
	}

	email := strings.ToLower(strings.TrimSpace(in.Email))
	idp := strings.TrimSpace(in.IDP)
	issuer := strings.TrimSpace(in.Issuer)
	subject := strings.TrimSpace(in.Subject)
	if email == "" || idp == "" || issuer == "" || subject == "" {
		return GoogleLoginResult{}, ErrIdentityConflict
	}
	preset := NormalizePreset(in.ProviderPreset)
	planID := strings.TrimSpace(in.DefaultPlanID)
	if planID == "" {
		planID = DefaultPlanID
	}

	if !s.isPostgres {
		s.sqliteMu.Lock()
		defer s.sqliteMu.Unlock()
	}

	now := s.clock.Now().UTC().Truncate(time.Microsecond)
	var result GoogleLoginResult
	var needNotify bool

	txErr := s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if s.isPostgres {
			if err := tx.Exec(
				"SELECT pg_advisory_xact_lock(hashtextextended(?, 0))",
				"hugo:google_jit:"+email,
			).Error; err != nil {
				return fmt.Errorf("googlejit: advisory lock: %w", err)
			}
		}

		// 1. Direct lookup in `identities` by (issuer, subject).
		var existingIdent Identity
		identErr := tx.Where("issuer = ? AND subject = ?", issuer, subject).Take(&existingIdent).Error
		if identErr == nil {
			res, err := s.resolveBoundUserTx(tx, strings.TrimSpace(existingIdent.UserID), idp, issuer, subject, email, preset, in, now, &existingIdent)
			if err != nil {
				return err
			}
			result = res
			return nil
		}
		if !errors.Is(identErr, gorm.ErrRecordNotFound) {
			return fmt.Errorf("googlejit: lookup identity by issuer+subject: %w", identErr)
		}

		// 2. Direct lookup on `users` by (idp, idp_subject) for pre-0020 bound users.
		var userRow userFullRow
		subErr := tx.Table("users").
			Select("id, email, display_name, auth_type, idp, idp_subject, status, avatar_url, locale, email_verified_at, created_at").
			Where("idp = ? AND idp_subject = ?", idp, subject).
			Take(&userRow).Error
		if subErr == nil {
			res, err := s.resolveExistingUserTx(tx, userRow, idp, issuer, subject, email, preset, in, now)
			if err != nil {
				return err
			}
			result = res
			return nil
		}
		if !errors.Is(subErr, gorm.ErrRecordNotFound) {
			return fmt.Errorf("googlejit: lookup user by idp+subject: %w", subErr)
		}

		// 3. Canonical verified-email lookup on `users`.
		emailErr := tx.Table("users").
			Select("id, email, display_name, auth_type, idp, idp_subject, status, avatar_url, locale, email_verified_at, created_at").
			Where("LOWER(TRIM(email)) = ?", email).
			Take(&userRow).Error
		if emailErr == nil {
			if strings.EqualFold(strings.TrimSpace(userRow.Status), corestore.UserStatusInvited) {
				inv, foundInv, invErr := corestore.LookupPendingInviteByEmailTx(tx, email)
				if invErr != nil {
					return fmt.Errorf("googlejit: lookup pending invite: %w", invErr)
				}
				if !foundInv || inv == nil {
					return ErrNoActiveAccount
				}
				res, err := s.claimInvitedUserTx(tx, userRow, inv, idp, issuer, subject, email, preset, in, now)
				if err != nil {
					return err
				}
				result = res
				needNotify = true
				return nil
			}
			res, err := s.resolveExistingUserTx(tx, userRow, idp, issuer, subject, email, preset, in, now)
			if err != nil {
				return err
			}
			result = res
			return nil
		}
		if !errors.Is(emailErr, gorm.ErrRecordNotFound) {
			return fmt.Errorf("googlejit: lookup user by email: %w", emailErr)
		}

		// 4. No existing user found.
		if !allowJIT {
			if err := s.appendAuditTx(tx, unknownAuditOrg, now, "anonymous", ActionSSOUnknownUser, "idp:"+idp+":unknown", "idp:"+idp, "deny"); err != nil {
				return err
			}
			return ErrUnknownUser
		}

		// 5. Atomically JIT-provision user + personal account (using Platform onboarding
		//    default JIT plan when configured, falling back to provider planID / free)
		//    + membership + owner grant + Casbin + identity + audit.
		resolvedPlanID := corestore.ResolveDefaultJITPlanIDTx(tx, planID)
		res, err := s.provisionNewUserTx(tx, idp, issuer, subject, email, preset, resolvedPlanID, in, now)
		if err != nil {
			return err
		}
		result = res
		needNotify = true
		return nil
	})
	if txErr != nil {
		return GoogleLoginResult{}, txErr
	}

	if needNotify && s.grantSyncer != nil {
		if err := s.grantSyncer.Notify(ctx); err != nil {
			// Best-effort post-commit notification; DB & Casbin rows are already committed atomically.
			s.logger.LogAttrs(ctx, slog.LevelWarn, logEventName,
				slog.String("account_id", firstAccountID(result.Accounts)),
				slog.String("outcome", "grant_notify_error"),
			)
		}
	}

	return result, nil
}

// RecordRefusalAudit writes an email-free, token-free hash-chained audit row
// for a rejected Google/OIDC sign-in attempt.
func (s *Store) RecordRefusalAudit(ctx context.Context, idp, action string) error {
	if s == nil || s.db == nil {
		return ErrNilDB
	}
	if ctx == nil {
		ctx = context.Background()
	}
	if !s.isPostgres {
		s.sqliteMu.Lock()
		defer s.sqliteMu.Unlock()
	}
	trimmedIDP := strings.TrimSpace(idp)
	if trimmedIDP == "" {
		trimmedIDP = "unknown"
	}
	trimmedAction := strings.TrimSpace(action)
	if trimmedAction == "" {
		trimmedAction = ActionSSORefused
	}
	now := s.clock.Now().UTC().Truncate(time.Microsecond)
	return s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		return s.appendAuditTx(tx, unknownAuditOrg, now, "anonymous", trimmedAction, "idp:"+trimmedIDP, "idp:"+trimmedIDP, "deny")
	})
}

type userFullRow struct {
	ID              string     `gorm:"column:id"`
	Email           string     `gorm:"column:email"`
	DisplayName     *string    `gorm:"column:display_name"`
	AuthType        string     `gorm:"column:auth_type"`
	IDP             *string    `gorm:"column:idp"`
	IDPSubject      *string    `gorm:"column:idp_subject"`
	Status          string     `gorm:"column:status"`
	AvatarURL       *string    `gorm:"column:avatar_url"`
	Locale          *string    `gorm:"column:locale"`
	EmailVerifiedAt *time.Time `gorm:"column:email_verified_at"`
	CreatedAt       time.Time  `gorm:"column:created_at"`
}

func (s *Store) resolveBoundUserTx(
	tx *gorm.DB,
	userID, idp, issuer, subject, email, preset string,
	in GoogleLoginInput,
	now time.Time,
	ident *Identity,
) (GoogleLoginResult, error) {
	var userRow userFullRow
	if err := tx.Table("users").
		Select("id, email, display_name, auth_type, idp, idp_subject, status, avatar_url, locale, email_verified_at, created_at").
		Where("id = ?", userID).
		Take(&userRow).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return GoogleLoginResult{}, ErrUnknownUser
		}
		return GoogleLoginResult{}, fmt.Errorf("googlejit: load bound user: %w", err)
	}
	if !strings.EqualFold(strings.TrimSpace(userRow.AuthType), authTypeSSO) {
		return GoogleLoginResult{}, ErrIdentityConflict
	}
	if !strings.EqualFold(strings.TrimSpace(userRow.Status), statusActive) {
		return GoogleLoginResult{}, ErrNoActiveAccount
	}

	if err := tx.Table("identities").
		Where("id = ?", strings.TrimSpace(ident.ID)).
		Update("last_used_at", now).Error; err != nil {
		return GoogleLoginResult{}, fmt.Errorf("googlejit: touch identity last_used_at: %w", err)
	}
	ident.ID = strings.TrimSpace(ident.ID)
	ident.UserID = strings.TrimSpace(ident.UserID)
	ident.LastUsedAt = &now

	if err := s.backfillUserProfileTx(tx, &userRow, in, now); err != nil {
		return GoogleLoginResult{}, err
	}

	accounts, err := s.loadUserAccountsTx(tx, userRow, idp, subject)
	if err != nil {
		return GoogleLoginResult{}, err
	}
	if len(accounts) == 0 {
		return GoogleLoginResult{}, ErrNoActiveAccount
	}
	return GoogleLoginResult{
		UserID:      strings.TrimSpace(userRow.ID),
		Provisioned: false,
		Accounts:    accounts,
		Identity:    *ident,
	}, nil
}

func (s *Store) resolveExistingUserTx(
	tx *gorm.DB,
	userRow userFullRow,
	idp, issuer, subject, email, preset string,
	in GoogleLoginInput,
	now time.Time,
) (GoogleLoginResult, error) {
	userID := strings.TrimSpace(userRow.ID)

	// AUTH-TENANCY §4 invariant #3: non-SSO accounts and accounts bound to another IdP
	// are never matched by email.
	if !strings.EqualFold(strings.TrimSpace(userRow.AuthType), authTypeSSO) {
		return GoogleLoginResult{}, ErrIdentityConflict
	}
	boundIDP := derefTrim(userRow.IDP)
	boundSub := derefTrim(userRow.IDPSubject)
	if boundIDP != "" && boundIDP != idp {
		return GoogleLoginResult{}, ErrIdentityConflict
	}
	// AUTH-TENANCY §4 invariant #2: bound to a different subject is never matched by email.
	if boundSub != "" && boundSub != subject {
		return GoogleLoginResult{}, ErrBindConflict
	}
	if !strings.EqualFold(strings.TrimSpace(userRow.Status), statusActive) {
		return GoogleLoginResult{}, ErrNoActiveAccount
	}

	// Check whether this user already has an identity bound to the same issuer with a different subject.
	var issuerIdent Identity
	issuerErr := tx.Where("user_id = ? AND issuer = ?", userID, issuer).Take(&issuerIdent).Error
	switch {
	case issuerErr == nil:
		if strings.TrimSpace(issuerIdent.Subject) != subject {
			return GoogleLoginResult{}, ErrBindConflict
		}
		if err := tx.Table("identities").
			Where("id = ?", strings.TrimSpace(issuerIdent.ID)).
			Update("last_used_at", now).Error; err != nil {
			return GoogleLoginResult{}, fmt.Errorf("googlejit: update identity last_used_at: %w", err)
		}
		issuerIdent.ID = strings.TrimSpace(issuerIdent.ID)
		issuerIdent.UserID = strings.TrimSpace(issuerIdent.UserID)
		issuerIdent.LastUsedAt = &now
	case errors.Is(issuerErr, gorm.ErrRecordNotFound):
		// Atomic compare-and-set bind on `users` when unbound.
		firstBind := boundSub == ""
		if firstBind {
			res := tx.Table("users").
				Where(
					"id = ? AND LOWER(auth_type) = ? AND (idp_subject IS NULL OR idp_subject = '') AND (idp IS NULL OR idp = '' OR idp = ?)",
					userID, authTypeSSO, idp,
				).
				Updates(map[string]any{
					"idp":         idp,
					"idp_subject": subject,
				})
			if res.Error != nil {
				return GoogleLoginResult{}, fmt.Errorf("googlejit: cas bind user subject: %w", res.Error)
			}
			if res.RowsAffected == 0 {
				return GoogleLoginResult{}, ErrBindConflict
			}
			userRow.IDP = &idp
			userRow.IDPSubject = &subject
		}

		issuerIdent = Identity{
			ID:             corestore.NewULID(),
			UserID:         userID,
			IDP:            idp,
			Issuer:         issuer,
			Subject:        subject,
			Email:          email,
			EmailVerified:  true,
			ProviderPreset: preset,
			LinkedAt:       now,
			LastUsedAt:     &now,
		}
		if err := tx.Create(&issuerIdent).Error; err != nil {
			if isUniqueConstraintError(err) {
				return GoogleLoginResult{}, ErrBindConflict
			}
			return GoogleLoginResult{}, fmt.Errorf("googlejit: insert identity: %w", err)
		}

		if firstBind {
			accounts, err := s.loadUserAccountsTx(tx, userRow, idp, subject)
			if err != nil {
				return GoogleLoginResult{}, err
			}
			if len(accounts) == 0 {
				return GoogleLoginResult{}, ErrNoActiveAccount
			}
			if err := s.backfillUserProfileTx(tx, &userRow, in, now); err != nil {
				return GoogleLoginResult{}, err
			}
			if err := s.appendAuditTx(tx, accounts[0].AccountID, now, "user:"+userID, ActionSSOBound, "user:"+userID, "idp:"+idp, "allow"); err != nil {
				return GoogleLoginResult{}, err
			}
			// Re-hydrate display_name in accounts if backfilled.
			accounts, err = s.loadUserAccountsTx(tx, userRow, idp, subject)
			if err != nil {
				return GoogleLoginResult{}, err
			}
			return GoogleLoginResult{
				UserID:      userID,
				Provisioned: false,
				Accounts:    accounts,
				Identity:    issuerIdent,
			}, nil
		}
	default:
		return GoogleLoginResult{}, fmt.Errorf("googlejit: lookup user issuer identity: %w", issuerErr)
	}

	if err := s.backfillUserProfileTx(tx, &userRow, in, now); err != nil {
		return GoogleLoginResult{}, err
	}
	accounts, err := s.loadUserAccountsTx(tx, userRow, idp, subject)
	if err != nil {
		return GoogleLoginResult{}, err
	}
	if len(accounts) == 0 {
		return GoogleLoginResult{}, ErrNoActiveAccount
	}
	return GoogleLoginResult{
		UserID:      userID,
		Provisioned: false,
		Accounts:    accounts,
		Identity:    issuerIdent,
	}, nil
}

func (s *Store) claimInvitedUserTx(
	tx *gorm.DB,
	userRow userFullRow,
	inv *corestore.UserInvite,
	idp, issuer, subject, email, preset string,
	in GoogleLoginInput,
	now time.Time,
) (GoogleLoginResult, error) {
	userID := strings.TrimSpace(userRow.ID)
	boundIDP := derefTrim(userRow.IDP)
	boundSub := derefTrim(userRow.IDPSubject)
	if boundIDP != "" && boundIDP != idp {
		return GoogleLoginResult{}, ErrIdentityConflict
	}
	if boundSub != "" && boundSub != subject {
		return GoogleLoginResult{}, ErrBindConflict
	}

	planID := strings.ToLower(strings.TrimSpace(inv.PlanID))
	if planID == "" {
		planID = corestore.DefaultOnboardingPlanID
	}

	displayName := derefTrim(userRow.DisplayName)
	if displayName == "" {
		displayName = strings.TrimSpace(in.DisplayName)
	}
	if displayName == "" {
		displayName = fallbackDisplayNameFromEmail(email)
	}

	updates := map[string]any{
		"status":            statusActive,
		"auth_type":         authTypeSSO,
		"idp":               idp,
		"idp_subject":       subject,
		"email_verified_at": now,
		"display_name":      displayName,
	}
	if avatarURL := strings.TrimSpace(in.AvatarURL); avatarURL != "" && derefTrim(userRow.AvatarURL) == "" {
		updates["avatar_url"] = avatarURL
	}
	if locale := strings.TrimSpace(in.Locale); locale != "" && derefTrim(userRow.Locale) == "" {
		updates["locale"] = locale
	}
	if corestore.HasColumn(tx, "users", "updated_at") {
		updates["updated_at"] = now
	}

	res := tx.Table("users").
		Where("id = ? AND LOWER(status) = ?", userID, corestore.UserStatusInvited).
		Updates(updates)
	if res.Error != nil {
		return GoogleLoginResult{}, fmt.Errorf("googlejit: activate invited user: %w", res.Error)
	}
	if res.RowsAffected == 0 {
		return GoogleLoginResult{}, ErrBindConflict
	}

	accountID := corestore.NewULID()
	membershipID := corestore.NewULID()
	grantID := corestore.NewULID()
	identityID := corestore.NewULID()

	accountName := personalWorkspaceName(displayName)
	accountSlug := personalWorkspaceSlug(email, accountID)
	account := corestore.Account{
		ID:        accountID,
		Name:      accountName,
		Slug:      accountSlug,
		PlanID:    planID,
		CreatedAt: now,
	}
	if err := tx.Create(&account).Error; err != nil {
		return GoogleLoginResult{}, fmt.Errorf("googlejit: insert invited personal account: %w", err)
	}

	membership := corestore.Membership{
		ID:        membershipID,
		AccountID: accountID,
		UserID:    userID,
		CreatedAt: now,
	}
	if err := tx.Create(&membership).Error; err != nil {
		return GoogleLoginResult{}, fmt.Errorf("googlejit: insert invited membership: %w", err)
	}

	grant := corestore.Grant{
		ID:        grantID,
		AccountID: accountID,
		UserID:    userID,
		Role:      roleOwner,
		ScopeType: scopeTypeAcct,
		ScopeID:   accountID,
		GrantedBy: "invite:" + idp,
		CreatedAt: now,
	}
	if _, err := s.grantSyncer.Apply(tx, grants.Change{
		Grant:  grant,
		Action: grants.ActionGrant,
	}); err != nil {
		return GoogleLoginResult{}, fmt.Errorf("googlejit: apply invited owner grant + casbin sync: %w", err)
	}

	ident := Identity{
		ID:             identityID,
		UserID:         userID,
		IDP:            idp,
		Issuer:         issuer,
		Subject:        subject,
		Email:          email,
		EmailVerified:  true,
		ProviderPreset: preset,
		LinkedAt:       now,
		LastUsedAt:     &now,
	}
	if err := tx.Create(&ident).Error; err != nil {
		if isUniqueConstraintError(err) {
			return GoogleLoginResult{}, ErrBindConflict
		}
		return GoogleLoginResult{}, fmt.Errorf("googlejit: insert invited identity: %w", err)
	}

	if err := corestore.MarkInviteClaimedTx(tx, inv.ID, userID, now); err != nil {
		return GoogleLoginResult{}, err
	}

	if err := s.appendAuditTx(tx, accountID, now, "user:"+userID, ActionJITProvisioned, "user:"+userID, "idp:"+idp, "allow"); err != nil {
		return GoogleLoginResult{}, err
	}

	binding := AccountBinding{
		MembershipID: membershipID,
		AccountID:    accountID,
		AccountSlug:  accountSlug,
		UserID:       userID,
		Email:        email,
		DisplayName:  displayName,
		AuthType:     authTypeSSO,
		Status:       statusActive,
		IDP:          idp,
		Subject:      subject,
		Grants:       []corestore.Grant{grant},
	}
	return GoogleLoginResult{
		UserID:      userID,
		Provisioned: true,
		Accounts:    []AccountBinding{binding},
		Identity:    ident,
	}, nil
}

func (s *Store) provisionNewUserTx(
	tx *gorm.DB,
	idp, issuer, subject, email, preset, planID string,
	in GoogleLoginInput,
	now time.Time,
) (GoogleLoginResult, error) {
	userID := corestore.NewULID()
	accountID := corestore.NewULID()
	membershipID := corestore.NewULID()
	grantID := corestore.NewULID()
	identityID := corestore.NewULID()

	displayName := strings.TrimSpace(in.DisplayName)
	if displayName == "" {
		displayName = fallbackDisplayNameFromEmail(email)
	}
	avatarURL := strings.TrimSpace(in.AvatarURL)
	locale := strings.TrimSpace(in.Locale)

	userRecord := map[string]any{
		"id":                userID,
		"email":             email,
		"display_name":      displayName,
		"auth_type":         authTypeSSO,
		"idp":               idp,
		"idp_subject":       subject,
		"status":            statusActive,
		"email_verified_at": now,
		"created_at":        now,
	}
	if avatarURL != "" {
		userRecord["avatar_url"] = avatarURL
	}
	if locale != "" {
		userRecord["locale"] = locale
	}
	if err := tx.Table("users").Create(userRecord).Error; err != nil {
		if isUniqueConstraintError(err) {
			return GoogleLoginResult{}, ErrBindConflict
		}
		return GoogleLoginResult{}, fmt.Errorf("googlejit: insert user: %w", err)
	}

	accountName := personalWorkspaceName(displayName)
	accountSlug := personalWorkspaceSlug(email, accountID)
	account := corestore.Account{
		ID:        accountID,
		Name:      accountName,
		Slug:      accountSlug,
		PlanID:    planID,
		CreatedAt: now,
	}
	if err := tx.Create(&account).Error; err != nil {
		return GoogleLoginResult{}, fmt.Errorf("googlejit: insert personal account: %w", err)
	}

	membership := corestore.Membership{
		ID:        membershipID,
		AccountID: accountID,
		UserID:    userID,
		CreatedAt: now,
	}
	if err := tx.Create(&membership).Error; err != nil {
		return GoogleLoginResult{}, fmt.Errorf("googlejit: insert membership: %w", err)
	}

	grant := corestore.Grant{
		ID:        grantID,
		AccountID: accountID,
		UserID:    userID,
		Role:      roleOwner,
		ScopeType: scopeTypeAcct,
		ScopeID:   accountID,
		GrantedBy: "jit:" + idp,
		CreatedAt: now,
	}
	if _, err := s.grantSyncer.Apply(tx, grants.Change{
		Grant:  grant,
		Action: grants.ActionGrant,
	}); err != nil {
		return GoogleLoginResult{}, fmt.Errorf("googlejit: apply owner grant + casbin sync: %w", err)
	}

	ident := Identity{
		ID:             identityID,
		UserID:         userID,
		IDP:            idp,
		Issuer:         issuer,
		Subject:        subject,
		Email:          email,
		EmailVerified:  true,
		ProviderPreset: preset,
		LinkedAt:       now,
		LastUsedAt:     &now,
	}
	if err := tx.Create(&ident).Error; err != nil {
		if isUniqueConstraintError(err) {
			return GoogleLoginResult{}, ErrBindConflict
		}
		return GoogleLoginResult{}, fmt.Errorf("googlejit: insert jit identity: %w", err)
	}

	if err := s.appendAuditTx(tx, accountID, now, "user:"+userID, ActionJITProvisioned, "user:"+userID, "idp:"+idp, "allow"); err != nil {
		return GoogleLoginResult{}, err
	}

	binding := AccountBinding{
		MembershipID: membershipID,
		AccountID:    accountID,
		AccountSlug:  accountSlug,
		UserID:       userID,
		Email:        email,
		DisplayName:  displayName,
		AuthType:     authTypeSSO,
		Status:       statusActive,
		IDP:          idp,
		Subject:      subject,
		Grants:       []corestore.Grant{grant},
	}

	return GoogleLoginResult{
		UserID:      userID,
		Provisioned: true,
		Accounts:    []AccountBinding{binding},
		Identity:    ident,
	}, nil
}

// backfillUserProfileTx fills only missing (NULL or blank) profile fields on
// `users` so user-edited profile metadata is never overwritten by Google claims.
func (s *Store) backfillUserProfileTx(tx *gorm.DB, user *userFullRow, in GoogleLoginInput, now time.Time) error {
	updates := make(map[string]any)
	if derefTrim(user.DisplayName) == "" && strings.TrimSpace(in.DisplayName) != "" {
		name := strings.TrimSpace(in.DisplayName)
		updates["display_name"] = name
		user.DisplayName = &name
	}
	if derefTrim(user.AvatarURL) == "" && strings.TrimSpace(in.AvatarURL) != "" {
		avatar := strings.TrimSpace(in.AvatarURL)
		updates["avatar_url"] = avatar
		user.AvatarURL = &avatar
	}
	if derefTrim(user.Locale) == "" && strings.TrimSpace(in.Locale) != "" {
		loc := strings.TrimSpace(in.Locale)
		updates["locale"] = loc
		user.Locale = &loc
	}
	if user.EmailVerifiedAt == nil {
		updates["email_verified_at"] = now
		user.EmailVerifiedAt = &now
	}
	if len(updates) == 0 {
		return nil
	}
	if err := tx.Table("users").Where("id = ?", strings.TrimSpace(user.ID)).Updates(updates).Error; err != nil {
		return fmt.Errorf("googlejit: backfill user profile: %w", err)
	}
	return nil
}

func (s *Store) loadUserAccountsTx(tx *gorm.DB, user userFullRow, idp, subject string) ([]AccountBinding, error) {
	userID := strings.TrimSpace(user.ID)
	type membershipAccountRow struct {
		MembershipID string `gorm:"column:membership_id"`
		AccountID    string `gorm:"column:account_id"`
		AccountSlug  string `gorm:"column:account_slug"`
	}
	var rows []membershipAccountRow
	if err := tx.Table("memberships").
		Select("memberships.id AS membership_id, memberships.account_id AS account_id, accounts.slug AS account_slug").
		Joins("JOIN accounts ON accounts.id = memberships.account_id").
		Where("memberships.user_id = ?", userID).
		Order("memberships.account_id ASC, memberships.id ASC").
		Scan(&rows).Error; err != nil {
		return nil, fmt.Errorf("googlejit: list memberships: %w", err)
	}

	out := make([]AccountBinding, 0, len(rows))
	for _, r := range rows {
		acctID := strings.TrimSpace(r.AccountID)
		var grantRows []corestore.Grant
		if err := tx.Where("account_id = ? AND user_id = ?", acctID, userID).
			Order("created_at ASC, id ASC").
			Find(&grantRows).Error; err != nil {
			return nil, fmt.Errorf("googlejit: list grants for user: %w", err)
		}
		for i := range grantRows {
			grantRows[i].ID = strings.TrimSpace(grantRows[i].ID)
			grantRows[i].AccountID = strings.TrimSpace(grantRows[i].AccountID)
			grantRows[i].UserID = strings.TrimSpace(grantRows[i].UserID)
		}
		out = append(out, AccountBinding{
			MembershipID: strings.TrimSpace(r.MembershipID),
			AccountID:    acctID,
			AccountSlug:  strings.TrimSpace(r.AccountSlug),
			UserID:       userID,
			Email:        strings.TrimSpace(user.Email),
			DisplayName:  derefTrim(user.DisplayName),
			AuthType:     strings.TrimSpace(user.AuthType),
			Status:       strings.TrimSpace(user.Status),
			IDP:          idp,
			Subject:      subject,
			Grants:       grantRows,
		})
	}
	return out, nil
}

func (s *Store) appendAuditTx(tx *gorm.DB, accountID string, at time.Time, actor, action, target, ruleID, outcome string) error {
	acct := strings.TrimSpace(accountID)
	if acct == "" {
		acct = unknownAuditOrg
	}
	if s.isPostgres {
		if err := tx.Exec("SELECT pg_advisory_xact_lock(hashtextextended(?, 0))", "hugo:audit_chain:"+acct).Error; err != nil {
			return fmt.Errorf("googlejit: lock audit chain: %w", err)
		}
	}

	var tip struct {
		ID   string `gorm:"column:id"`
		Hash string `gorm:"column:hash"`
	}
	prevID := ""
	hashPrev := approvals.GenesisHash
	tipErr := tx.Table("audit_events").
		Select("id, hash").
		Where("account_id = ?", acct).
		Order("id DESC").
		Limit(1).
		Take(&tip).Error
	switch {
	case errors.Is(tipErr, gorm.ErrRecordNotFound):
	case tipErr != nil:
		return fmt.Errorf("googlejit: read audit tip: %w", tipErr)
	default:
		prevID = strings.TrimSpace(tip.ID)
		hashPrev = tip.Hash
	}

	at = at.UTC().Truncate(time.Microsecond)
	id, err := approvals.NextMonotonicULID(at, prevID)
	if err != nil {
		return fmt.Errorf("googlejit: next audit ulid: %w", err)
	}
	kind := auditKindSSO
	row := approvals.AuditEvent{
		ID:        id,
		AccountID: acct,
		At:        at,
		Actor:     actor,
		Action:    action,
		Kind:      &kind,
		Outcome:   outcome,
	}
	if target != "" {
		row.Target = &target
	}
	if ruleID != "" {
		row.RuleID = &ruleID
	}
	row.HashPrev = hashPrev
	row.Hash = approvals.ComputeAuditHash(hashPrev, row)
	if err := tx.Create(&row).Error; err != nil {
		return fmt.Errorf("googlejit: insert audit event: %w", err)
	}
	return nil
}

// NormalizePreset maps raw provider_preset values onto the canonical OpenAPI enum.
func NormalizePreset(raw string) string {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case PresetGoogle:
		return PresetGoogle
	case PresetOkta:
		return PresetOkta
	case PresetEntra:
		return PresetEntra
	case PresetFake:
		return PresetFake
	default:
		return PresetCustom
	}
}

// NormalizeAllowedDomains trims, lowercases, and deduplicates email domain entries.
func NormalizeAllowedDomains(domains []string) []string {
	if len(domains) == 0 {
		return []string{}
	}
	seen := make(map[string]struct{}, len(domains))
	out := make([]string, 0, len(domains))
	for _, d := range domains {
		norm := strings.ToLower(strings.TrimPrefix(strings.TrimSpace(d), "@"))
		if norm == "" {
			continue
		}
		if _, ok := seen[norm]; ok {
			continue
		}
		seen[norm] = struct{}{}
		out = append(out, norm)
	}
	sort.Strings(out)
	return out
}

// DisplayNameForProvider returns the safe button label for a public login provider.
func DisplayNameForProvider(idp, preset string) string {
	switch NormalizePreset(preset) {
	case PresetGoogle:
		return "Continue with Google"
	case PresetOkta:
		return "Continue with Okta"
	case PresetEntra:
		return "Continue with Microsoft"
	case PresetFake:
		return "Continue with Demo SSO"
	default:
		trimmed := strings.TrimSpace(idp)
		if trimmed == "" {
			return "Continue with SSO"
		}
		return "Continue with " + strings.ToUpper(trimmed[:1]) + trimmed[1:]
	}
}

// StartURLForProvider returns the relative browser OIDC start path for idp.
func StartURLForProvider(idp string) string {
	return "/api/v1/auth/sso/start?idp=" + url.QueryEscape(strings.TrimSpace(idp))
}

func presetSortRank(preset string) int {
	switch NormalizePreset(preset) {
	case PresetGoogle:
		return 0
	case PresetOkta:
		return 1
	case PresetEntra:
		return 2
	case PresetFake:
		return 3
	default:
		return 4
	}
}

func decodeProviderRow(row providerRow) ProviderConfig {
	var domains []string
	raw := strings.TrimSpace(row.AllowedEmailDomains)
	if raw != "" {
		_ = json.Unmarshal([]byte(raw), &domains)
	}
	planID := strings.TrimSpace(row.JITDefaultPlanID)
	if planID == "" {
		planID = DefaultPlanID
	}
	return ProviderConfig{
		ID:                  strings.TrimSpace(row.ID),
		AccountID:           strings.TrimSpace(row.AccountID),
		IDP:                 strings.TrimSpace(row.IDP),
		Issuer:              strings.TrimSpace(row.Issuer),
		ClientID:            strings.TrimSpace(row.ClientID),
		Enabled:             row.Enabled,
		ProviderPreset:      NormalizePreset(row.ProviderPreset),
		JITProvision:        row.JITProvision,
		JITDefaultPlanID:    planID,
		AllowedEmailDomains: NormalizeAllowedDomains(domains),
	}
}

func personalWorkspaceName(displayName string) string {
	trimmed := strings.TrimSpace(displayName)
	if trimmed == "" {
		return "Personal Workspace"
	}
	return trimmed + "'s Workspace"
}

func personalWorkspaceSlug(email, accountID string) string {
	local := email
	if at := strings.IndexByte(local, '@'); at > 0 {
		local = local[:at]
	}
	base := strings.ToLower(local)
	base = slugSanitizeRe.ReplaceAllString(base, "-")
	base = strings.Trim(base, "-")
	if base == "" {
		base = "user"
	}
	if len(base) > 40 {
		base = strings.TrimRight(base[:40], "-")
	}
	suffix := strings.ToLower(strings.TrimSpace(accountID))
	if len(suffix) > 8 {
		suffix = suffix[len(suffix)-8:]
	}
	if suffix == "" {
		suffix = "personal"
	}
	return base + "-" + suffix
}

func fallbackDisplayNameFromEmail(email string) string {
	local := email
	if at := strings.IndexByte(local, '@'); at > 0 {
		local = local[:at]
	}
	local = strings.TrimSpace(local)
	if local == "" {
		return "HUGO User"
	}
	return local
}

func derefTrim(p *string) string {
	if p == nil {
		return ""
	}
	return strings.TrimSpace(*p)
}

func firstAccountID(accounts []AccountBinding) string {
	if len(accounts) == 0 {
		return ""
	}
	return accounts[0].AccountID
}

func isUniqueConstraintError(err error) bool {
	if err == nil {
		return false
	}
	msg := strings.ToLower(err.Error())
	return strings.Contains(msg, "unique") ||
		strings.Contains(msg, "duplicate key") ||
		strings.Contains(msg, "sqlstate 23505")
}
