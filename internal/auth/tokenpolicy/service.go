package tokenpolicy

import (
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
	"strings"
	"time"

	openapi_types "github.com/oapi-codegen/runtime/types"
	"gorm.io/gorm"

	"github.com/hugo-ai/hugo/api/gen"
	"github.com/hugo-ai/hugo/cmd/hugo/dev"
	authdevices "github.com/hugo-ai/hugo/internal/auth/devices"
	"github.com/hugo-ai/hugo/internal/store/approvals"
	corestore "github.com/hugo-ai/hugo/internal/store/core"
	storetp "github.com/hugo-ai/hugo/internal/store/tokenpolicy"
	"github.com/hugo-ai/hugo/pkg/ports"
)

const (
	// DefaultReauthTTL is the 15-minute window a pending re-auth request stays open.
	DefaultReauthTTL = 15 * time.Minute

	// DefaultPollIntervalSeconds is the polling interval returned to companions/subagents.
	DefaultPollIntervalSeconds int64 = 5

	// ReauthProofPrefix namespaces Ed25519 device re-auth continuity signatures.
	ReauthProofPrefix = "hugo-reauth-v1:"

	// TokenUseSession matches internal/auth/web session access JWT token_use.
	TokenUseSession = "session"

	pollSecretPrefix   = "rps_"
	refreshTokenPrefix = "rt_"
	secretRandomBytes  = 32
	maxReasonLen       = 256
	maxParkedRunIDLen  = 64
	defaultBaseURL     = dev.DefaultIssuer
	defaultAudience    = dev.DefaultAudience
	defaultEnv         = "local"
	reauthApprovePath  = "/settings/profile?reauth="
	reauthCreatePath   = "/api/v1/auth/reauth/requests"
)

// Sentinel domain errors returned by Service.
var (
	// ErrReauthRequired indicates a session reached its absolute max_expires_at or
	// sliding idle_expires_at ceiling and requires fresh owner authorization.
	ErrReauthRequired = errors.New("auth/tokenpolicy: re-authorization required")

	// ErrIdempotencyKeyReuse indicates an Idempotency-Key was reused with
	// different request parameters against an active pending reauth request.
	ErrIdempotencyKeyReuse = errors.New("auth/tokenpolicy: idempotency key reused with different payload")
)

// ReauthCaller identifies the verified headless caller of a public re-auth request.
type ReauthCaller struct {
	AccountID    string
	UserID       string
	DeviceID     string
	DeviceName   string
	ProofSubject string
	ProofMode    string
}

// AuditAppender records immutable hash-chained audit rows.
type AuditAppender interface {
	Append(ctx context.Context, ev approvals.AuditEvent) (approvals.AuditEvent, error)
}

// Config configures a Service.
type Config struct {
	Store      *storetp.Store
	CoreDB     *gorm.DB
	PrivateKey ed25519.PrivateKey
	Issuer     string
	Audience   string
	Env        string
	BaseURL    string
	Notifier   ReauthNotifier
	Auditor    AuditAppender
	Clock      func() time.Time
	Logger     *slog.Logger
	ReauthTTL  time.Duration
}

// Service implements token policy resolution, bounds validation, class-scoped
// session issuance/refresh, and companion/subagent re-authorization (F31).
type Service struct {
	store     *storetp.Store
	coreDB    *gorm.DB
	privKey   ed25519.PrivateKey
	pubKey    ed25519.PublicKey
	kid       string
	issuer    string
	audience  string
	env       string
	baseURL   string
	notifier  ReauthNotifier
	auditor   AuditAppender
	clock     func() time.Time
	logger    *slog.Logger
	reauthTTL time.Duration
}

// NewService constructs a validated tokenpolicy Service.
func NewService(cfg Config) (*Service, error) {
	if cfg.Store == nil {
		return nil, errors.New("auth/tokenpolicy: store is required")
	}
	coreDB := cfg.CoreDB
	if coreDB == nil {
		coreDB = cfg.Store.DB()
	}
	envName := strings.TrimSpace(cfg.Env)
	if envName == "" {
		envName = defaultEnv
	}
	priv := cfg.PrivateKey
	if len(priv) == 0 {
		if !dev.IsAllowedEnv(envName) {
			return nil, errors.New("auth/tokenpolicy: signing key required outside local/ci/dev")
		}
		priv = dev.DefaultLocalSigningKey()
	}
	if len(priv) != ed25519.PrivateKeySize {
		return nil, errors.New("auth/tokenpolicy: invalid Ed25519 private key")
	}
	pub := priv.Public().(ed25519.PublicKey)
	issuer := strings.TrimRight(strings.TrimSpace(cfg.Issuer), "/")
	if issuer == "" {
		issuer = defaultBaseURL
	}
	audience := strings.TrimSpace(cfg.Audience)
	if audience == "" {
		audience = defaultAudience
	}
	baseURL := strings.TrimRight(strings.TrimSpace(cfg.BaseURL), "/")
	if baseURL == "" {
		baseURL = defaultBaseURL
	}
	clock := cfg.Clock
	if clock == nil {
		clock = func() time.Time { return time.Now().UTC() }
	}
	logger := cfg.Logger
	if logger == nil {
		logger = slog.Default()
	}
	reauthTTL := cfg.ReauthTTL
	if reauthTTL <= 0 {
		reauthTTL = DefaultReauthTTL
	}
	return &Service{
		store:     cfg.Store,
		coreDB:    coreDB,
		privKey:   priv,
		pubKey:    pub,
		kid:       dev.KeyID(pub),
		issuer:    issuer,
		audience:  audience,
		env:       envName,
		baseURL:   baseURL,
		notifier:  cfg.Notifier,
		auditor:   cfg.Auditor,
		clock:     clock,
		logger:    logger,
		reauthTTL: reauthTTL,
	}, nil
}

// PublicKey exposes the Ed25519 verification key for tests and token verifiers.
func (s *Service) PublicKey() ed25519.PublicKey { return s.pubKey }

// ListPlatformPolicies returns all 5 canonical platform token policies (DB
// values overlaid on canonical defaults).
func (s *Service) ListPlatformPolicies(ctx context.Context) (gen.PlatformTokenPolicyList, error) {
	defaults := CanonicalPlatformDefaults(s.clock())
	rows, err := s.store.Platform.List(ctx)
	if err != nil {
		return gen.PlatformTokenPolicyList{}, err
	}
	byClass := make(map[string]storetp.PlatformTokenPolicy, len(rows))
	for _, r := range rows {
		byClass[r.TokenClass] = r
	}
	items := make([]gen.PlatformTokenPolicy, 0, len(storetp.AllTokenClasses))
	for _, cls := range storetp.AllTokenClasses {
		row, ok := byClass[cls]
		if !ok {
			row = defaults[cls]
		}
		items = append(items, ToGenPlatformPolicy(row))
	}
	return gen.PlatformTokenPolicyList{Items: items}, nil
}

// PutPlatformPolicy validates and persists platform-wide defaults and hard
// min/max bounds for one TokenClass.
func (s *Service) PutPlatformPolicy(
	ctx context.Context,
	actorAccountID, actorUserID string,
	class gen.TokenClass,
	req gen.PlatformTokenPolicyPutRequest,
) (gen.PlatformTokenPolicy, error) {
	existing, err := s.loadPlatformPolicyWith(ctx, s.store, string(class))
	if err != nil {
		return gen.PlatformTokenPolicy{}, err
	}
	now := s.clock().UTC()
	updatedBy := strings.TrimSpace(actorUserID)
	if updatedBy == "" {
		updatedBy = "operator"
	}
	candidate, err := ValidatePlatformPut(class, req, existing, updatedBy, now)
	if err != nil {
		return gen.PlatformTokenPolicy{}, err
	}
	saved, err := s.store.Platform.Upsert(ctx, candidate)
	if err != nil {
		return gen.PlatformTokenPolicy{}, err
	}
	s.appendAudit(ctx, actorAccountID, actorUserID, "token_policy.platform.put", string(class), map[string]any{
		"token_class":                  string(class),
		"min_access_ttl_seconds":       saved.MinAccessTTLSec,
		"max_access_ttl_seconds":       saved.MaxAccessTTLSec,
		"default_access_ttl_seconds":   saved.DefaultAccessTTLSec,
		"max_lifetime_ceiling_seconds": saved.MaxMaxLifetimeSec,
		"default_max_lifetime_seconds": saved.DefaultMaxLifetimeSec,
		"default_idle_expiry_seconds":  saved.DefaultIdleExpirySec,
	})
	return ToGenPlatformPolicy(saved), nil
}

// ListTenantPolicies returns effective token policies for all 5 classes in
// accountID, clamped inside current platform min/max bounds.
func (s *Service) ListTenantPolicies(ctx context.Context, accountID string) (gen.TokenPolicyList, error) {
	if strings.TrimSpace(accountID) == "" {
		return gen.TokenPolicyList{}, ports.ErrMissingAccount
	}
	platMap, err := s.loadPlatformPolicyMap(ctx)
	if err != nil {
		return gen.TokenPolicyList{}, err
	}
	tenantRows, err := s.store.Tenant.List(ctx, accountID)
	if err != nil {
		return gen.TokenPolicyList{}, err
	}
	tenantMap := make(map[string]storetp.TokenPolicy, len(tenantRows))
	for _, r := range tenantRows {
		tenantMap[r.TokenClass] = r
	}
	items := make([]gen.TokenPolicy, 0, len(storetp.AllTokenClasses))
	for _, cls := range storetp.AllTokenClasses {
		plat := platMap[cls]
		var tenantPtr *storetp.TokenPolicy
		if row, ok := tenantMap[cls]; ok {
			rCopy := row
			tenantPtr = &rCopy
		}
		items = append(items, EffectiveTokenPolicy(tenantPtr, plat))
	}
	return gen.TokenPolicyList{Items: items}, nil
}

// ResolveEffectivePolicy returns the effective TokenPolicy for `(accountID, class)`.
func (s *Service) ResolveEffectivePolicy(ctx context.Context, accountID string, class gen.TokenClass) (gen.TokenPolicy, error) {
	return s.resolveEffectivePolicyWith(ctx, s.store, accountID, class)
}

func (s *Service) resolveEffectivePolicyWith(ctx context.Context, st *storetp.Store, accountID string, class gen.TokenClass) (gen.TokenPolicy, error) {
	if !storetp.IsValidTokenClass(string(class)) {
		return gen.TokenPolicy{}, &ValidationError{
			Pointer: "/token_class",
			Message: fmt.Sprintf("unsupported token_class %q", class),
		}
	}
	plat, err := s.loadPlatformPolicyWith(ctx, st, string(class))
	if err != nil {
		return gen.TokenPolicy{}, err
	}
	var tenantPtr *storetp.TokenPolicy
	if strings.TrimSpace(accountID) != "" {
		row, err := st.Tenant.Get(ctx, accountID, string(class))
		if err == nil {
			tenantPtr = &row
		} else if !errors.Is(err, ports.ErrNotFound) {
			return gen.TokenPolicy{}, err
		}
	}
	return EffectiveTokenPolicy(tenantPtr, plat), nil
}

// PutTenantPolicy validates a tenant policy against current platform bounds,
// persists it, writes an immutable audit row, and returns the effective policy.
func (s *Service) PutTenantPolicy(
	ctx context.Context,
	accountID, actorUserID string,
	class gen.TokenClass,
	req gen.TokenPolicyPutRequest,
) (gen.TokenPolicy, error) {
	if strings.TrimSpace(accountID) == "" {
		return gen.TokenPolicy{}, ports.ErrMissingAccount
	}
	if !storetp.IsValidTokenClass(string(class)) {
		return gen.TokenPolicy{}, &ValidationError{
			Pointer: "/tokenClass",
			Message: fmt.Sprintf("unsupported token_class %q", class),
		}
	}
	plat, err := s.loadPlatformPolicyWith(ctx, s.store, string(class))
	if err != nil {
		return gen.TokenPolicy{}, err
	}
	notifyBefore, err := ValidateTenantPut(class, req, plat)
	if err != nil {
		return gen.TokenPolicy{}, err
	}
	now := s.clock().UTC()
	var updatedBy *string
	if trimmed := strings.TrimSpace(actorUserID); trimmed != "" {
		updatedBy = &trimmed
	}
	saved, err := s.store.Tenant.Upsert(ctx, storetp.TokenPolicy{
		AccountID:      accountID,
		TokenClass:     string(class),
		AccessTTLSec:   req.AccessTtlSeconds,
		MaxLifetimeSec: req.MaxLifetimeSeconds,
		IdleExpirySec:  req.IdleExpirySeconds,
		ReauthGraceSec: notifyBefore,
		UpdatedBy:      updatedBy,
		UpdatedAt:      now,
	})
	if err != nil {
		return gen.TokenPolicy{}, err
	}
	s.appendAudit(ctx, accountID, actorUserID, "token_policy.put", saved.ID, map[string]any{
		"token_class":                  string(class),
		"access_ttl_seconds":           saved.AccessTTLSec,
		"max_lifetime_seconds":         saved.MaxLifetimeSec,
		"idle_expiry_seconds":          saved.IdleExpirySec,
		"reauth_notify_before_seconds": saved.ReauthGraceSec,
		"version":                      saved.Version,
	})
	return EffectiveTokenPolicy(&saved, plat), nil
}

// SessionIssueInput captures the parameters required to mint a class-scoped
// session honoring the tenant's active TokenPolicy.
type SessionIssueInput struct {
	AccountID   string
	AccountSlug string
	UserID      string
	Email       string
	DisplayName string
	TokenClass  gen.TokenClass
	DeviceID    string
	ClientLabel string
}

// IssueClassSession resolves the tenant's effective TokenPolicy for
// `in.TokenClass`, persists a session row with additive class/expiry columns
// and device expiry metadata atomically, and returns a class-scoped `gen.Session`.
func (s *Service) IssueClassSession(ctx context.Context, in SessionIssueInput) (gen.Session, error) {
	var out gen.Session
	err := s.coreDB.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		st := s.store.WithTx(tx)
		sess, err := s.issueClassSessionWith(ctx, tx, st, in)
		if err != nil {
			return err
		}
		out = sess
		return nil
	})
	if err != nil {
		return gen.Session{}, err
	}
	return out, nil
}

func (s *Service) issueClassSessionWith(
	ctx context.Context,
	db *gorm.DB,
	st *storetp.Store,
	in SessionIssueInput,
) (gen.Session, error) {
	if in.TokenClass == "" {
		in.TokenClass = gen.TokenClassWebSession
	}
	if !storetp.IsValidTokenClass(string(in.TokenClass)) {
		return gen.Session{}, &ValidationError{
			Pointer: "/token_class",
			Message: fmt.Sprintf("unsupported token_class %q", in.TokenClass),
		}
	}
	policy, err := s.resolveEffectivePolicyWith(ctx, st, in.AccountID, in.TokenClass)
	if err != nil {
		return gen.Session{}, err
	}

	now := s.clock().UTC()
	sessionID, err := storetp.NewULID(now)
	if err != nil {
		return gen.Session{}, err
	}
	rawRefresh, err := generatePrefixedSecret(refreshTokenPrefix)
	if err != nil {
		return gen.Session{}, err
	}

	accessTTL := time.Duration(policy.AccessTtlSeconds) * time.Second
	maxLifetime := time.Duration(policy.MaxLifetimeSeconds) * time.Second
	idleExpiry := time.Duration(policy.IdleExpirySeconds) * time.Second
	if idleExpiry > maxLifetime {
		idleExpiry = maxLifetime
	}

	expiresAt := now.Add(accessTTL)
	maxExpiresAt := now.Add(maxLifetime)
	idleExpiresAt := now.Add(idleExpiry)
	reauthRequired := false

	accessJWT, err := s.signSessionJWT(sessionID, in, now, expiresAt)
	if err != nil {
		return gen.Session{}, err
	}

	sessRow := corestore.Session{
		ID:          sessionID,
		UserID:      in.UserID,
		AccountID:   in.AccountID,
		RefreshHash: storetp.HashSecret(rawRefresh),
		ExpiresAt:   maxExpiresAt,
	}
	if err := db.WithContext(ctx).Create(&sessRow).Error; err != nil {
		return gen.Session{}, fmt.Errorf("auth/tokenpolicy: insert session: %w", err)
	}

	var devPtr *string
	if d := strings.TrimSpace(in.DeviceID); d != "" {
		devPtr = &d
	}
	var labelPtr *string
	if l := strings.TrimSpace(in.ClientLabel); l != "" {
		labelPtr = &l
	}
	if err := st.UpdateSessionMetadata(ctx, sessionID, storetp.SessionExpiryMetadata{
		TokenClass:     string(in.TokenClass),
		MaxExpiresAt:   &maxExpiresAt,
		IdleExpiresAt:  &idleExpiresAt,
		LastUsedAt:     &now,
		DeviceID:       devPtr,
		ClientLabel:    labelPtr,
		ReauthRequired: reauthRequired,
	}); err != nil {
		return gen.Session{}, err
	}

	if devPtr != nil {
		if err := st.UpdateDeviceMetadata(ctx, in.AccountID, *devPtr, storetp.DeviceExpiryMetadata{
			TokenClass:         string(in.TokenClass),
			TokenExpiresAt:     &expiresAt,
			TokenMaxExpiresAt:  &maxExpiresAt,
			TokenIdleExpiresAt: &idleExpiresAt,
			ReauthRequired:     false,
		}); err != nil {
			return gen.Session{}, err
		}
	}

	return buildGenSession(sessionID, accessJWT, rawRefresh, in, policy.AccessTtlSeconds, expiresAt, maxExpiresAt, idleExpiresAt, reauthRequired), nil
}

// RefreshClassSession rotates a session refresh token while enforcing its
// absolute max_expires_at and sliding idle_expires_at bounds, keeping bound
// device expiry metadata synchronized.
func (s *Service) RefreshClassSession(ctx context.Context, rawRefresh string) (gen.Session, error) {
	rawRefresh = strings.TrimSpace(rawRefresh)
	if rawRefresh == "" {
		return gen.Session{}, storetp.ErrInvalidCredentials
	}
	now := s.clock().UTC()
	hash := storetp.HashSecret(rawRefresh)

	var sess corestore.Session
	if err := s.coreDB.WithContext(ctx).Where("refresh_hash = ?", hash).Take(&sess).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return gen.Session{}, storetp.ErrInvalidCredentials
		}
		return gen.Session{}, fmt.Errorf("auth/tokenpolicy: lookup session: %w", err)
	}
	sess.ID = strings.TrimSpace(sess.ID)
	sess.AccountID = strings.TrimSpace(sess.AccountID)
	sess.UserID = strings.TrimSpace(sess.UserID)
	if sess.RevokedAt != nil {
		return gen.Session{}, storetp.ErrInvalidCredentials
	}

	meta, err := s.store.GetSessionMetadata(ctx, sess.ID)
	if err != nil {
		return gen.Session{}, err
	}
	tokenClass := gen.TokenClass(meta.TokenClass)
	if !storetp.IsValidTokenClass(string(tokenClass)) {
		tokenClass = gen.TokenClassWebSession
	}

	maxExpiresAt := sess.ExpiresAt.UTC()
	if meta.MaxExpiresAt != nil && !meta.MaxExpiresAt.IsZero() {
		maxExpiresAt = meta.MaxExpiresAt.UTC()
	}
	if !now.Before(maxExpiresAt) {
		reason := "max_lifetime_reached"
		meta.ReauthRequired = true
		meta.ReauthReason = &reason
		_ = s.store.UpdateSessionMetadata(ctx, sess.ID, meta)
		if meta.DeviceID != nil {
			_ = s.store.MarkDeviceReauthRequired(ctx, sess.AccountID, *meta.DeviceID, string(tokenClass), reason)
		}
		return gen.Session{}, ErrReauthRequired
	}
	if meta.IdleExpiresAt != nil && !meta.IdleExpiresAt.IsZero() && !now.Before(meta.IdleExpiresAt.UTC()) {
		reason := "idle_expired"
		meta.ReauthRequired = true
		meta.ReauthReason = &reason
		_ = s.store.UpdateSessionMetadata(ctx, sess.ID, meta)
		if meta.DeviceID != nil {
			_ = s.store.MarkDeviceReauthRequired(ctx, sess.AccountID, *meta.DeviceID, string(tokenClass), reason)
		}
		return gen.Session{}, ErrReauthRequired
	}

	policy, err := s.resolveEffectivePolicyWith(ctx, s.store, sess.AccountID, tokenClass)
	if err != nil {
		return gen.Session{}, err
	}
	identity, err := s.loadIdentityWith(ctx, s.coreDB, sess.AccountID, sess.UserID)
	if err != nil {
		return gen.Session{}, err
	}
	identity.TokenClass = tokenClass
	if meta.DeviceID != nil {
		identity.DeviceID = *meta.DeviceID
	}
	if meta.ClientLabel != nil {
		identity.ClientLabel = *meta.ClientLabel
	}

	newRefresh, err := generatePrefixedSecret(refreshTokenPrefix)
	if err != nil {
		return gen.Session{}, err
	}
	newHash := storetp.HashSecret(newRefresh)

	res := s.coreDB.WithContext(ctx).
		Model(&corestore.Session{}).
		Where("id = ? AND refresh_hash = ? AND revoked_at IS NULL", sess.ID, hash).
		Update("refresh_hash", newHash)
	if res.Error != nil {
		return gen.Session{}, fmt.Errorf("auth/tokenpolicy: rotate session: %w", res.Error)
	}
	if res.RowsAffected != 1 {
		return gen.Session{}, storetp.ErrInvalidCredentials
	}

	accessTTL := time.Duration(policy.AccessTtlSeconds) * time.Second
	expiresAt := now.Add(accessTTL)
	if expiresAt.After(maxExpiresAt) {
		expiresAt = maxExpiresAt
	}
	idleExpiresAt := now.Add(time.Duration(policy.IdleExpirySeconds) * time.Second)
	if idleExpiresAt.After(maxExpiresAt) {
		idleExpiresAt = maxExpiresAt
	}
	notifyLead := time.Duration(policy.ReauthNotifyBeforeSeconds) * time.Second
	reauthRequired := notifyLead > 0 && !now.Add(notifyLead).Before(maxExpiresAt)

	accessJWT, err := s.signSessionJWT(sess.ID, identity, now, expiresAt)
	if err != nil {
		return gen.Session{}, err
	}

	meta.MaxExpiresAt = &maxExpiresAt
	meta.IdleExpiresAt = &idleExpiresAt
	meta.LastUsedAt = &now
	meta.ReauthRequired = reauthRequired
	if err := s.store.UpdateSessionMetadata(ctx, sess.ID, meta); err != nil {
		return gen.Session{}, err
	}
	if meta.DeviceID != nil {
		if err := s.store.UpdateDeviceMetadata(ctx, sess.AccountID, *meta.DeviceID, storetp.DeviceExpiryMetadata{
			TokenClass:         string(tokenClass),
			TokenExpiresAt:     &expiresAt,
			TokenMaxExpiresAt:  &maxExpiresAt,
			TokenIdleExpiresAt: &idleExpiresAt,
			ReauthRequired:     reauthRequired,
		}); err != nil {
			return gen.Session{}, err
		}
	}

	expiresIn := int64(expiresAt.Sub(now).Seconds())
	if expiresIn < 0 {
		expiresIn = 0
	}
	return buildGenSession(sess.ID, accessJWT, newRefresh, identity, expiresIn, expiresAt, maxExpiresAt, idleExpiresAt, reauthRequired), nil
}

// CreateReauthRequest initiates a deterministic companion_daemon or
// subagent_worker re-authorization handoff (F31), persists only SHA-256 of
// poll_secret, supports hash-only idempotent secret rotation without storing
// plaintext secrets, and dispatches an urgent account-wide human-endpoint alert.
func (s *Service) CreateReauthRequest(
	ctx context.Context,
	req gen.ReauthRequestCreateRequest,
	idemKey string,
) (gen.ReauthRequestCreateResponse, error) {
	if !storetp.IsHeadlessReauthClass(string(req.TokenClass)) {
		return gen.ReauthRequestCreateResponse{}, &ValidationError{
			Pointer: "/token_class",
			Message: "re-auth requests are only supported for companion_daemon and subagent_worker",
		}
	}
	reason := strings.TrimSpace(req.Reason)
	if reason == "" || len(reason) > maxReasonLen {
		return gen.ReauthRequestCreateResponse{}, &ValidationError{
			Pointer: "/reason",
			Message: fmt.Sprintf("reason is required and must be at most %d characters", maxReasonLen),
		}
	}
	var parkedRunID string
	if req.ParkedRunId != nil {
		parkedRunID = strings.TrimSpace(*req.ParkedRunId)
		if len(parkedRunID) > maxParkedRunIDLen {
			return gen.ReauthRequestCreateResponse{}, &ValidationError{
				Pointer: "/parked_run_id",
				Message: fmt.Sprintf("parked_run_id must be at most %d characters", maxParkedRunIDLen),
			}
		}
	}

	caller, err := s.VerifyReauthCaller(ctx, req, parkedRunID, reason)
	if err != nil {
		return gen.ReauthRequestCreateResponse{}, err
	}

	now := s.clock().UTC()
	var idemHash string
	var idemHashPtr *string
	if trimmedKey := strings.TrimSpace(idemKey); trimmedKey != "" {
		idemHash = storetp.HashSecret(
			caller.AccountID + "|" + caller.UserID + "|" + caller.ProofSubject + "|" + caller.ProofMode + "|POST|" + reauthCreatePath + "|" + trimmedKey,
		)
		idemHashPtr = &idemHash
	}

	rotateExisting := func(existing storetp.ReauthRequest) (gen.ReauthRequestCreateResponse, error) {
		if existing.UserID != caller.UserID ||
			existing.TokenClass != string(req.TokenClass) ||
			ptrStr(existing.DeviceID) != caller.DeviceID ||
			ptrStr(existing.RunID) != parkedRunID ||
			existing.Reason != reason {
			return gen.ReauthRequestCreateResponse{}, ErrIdempotencyKeyReuse
		}
		newSecret, secErr := generatePrefixedSecret(pollSecretPrefix)
		if secErr != nil {
			return gen.ReauthRequestCreateResponse{}, secErr
		}
		rotated, rotErr := s.store.Reauth.RotateChallenge(ctx, existing.ID, caller.AccountID, storetp.HashSecret(newSecret), now)
		if rotErr != nil {
			return gen.ReauthRequestCreateResponse{}, rotErr
		}
		s.appendAudit(ctx, caller.AccountID, caller.UserID, "auth.reauth.rotated", rotated.ID, map[string]any{
			"request_id":    rotated.ID,
			"token_class":   string(req.TokenClass),
			"device_id":     caller.DeviceID,
			"parked_run_id": parkedRunID,
		})
		return gen.ReauthRequestCreateResponse{
			RequestId:       rotated.ID,
			Status:          gen.ReauthStatusPending,
			TokenClass:      req.TokenClass,
			PollSecret:      newSecret,
			ApproveUrl:      s.baseURL + reauthApprovePath + rotated.ID,
			IntervalSeconds: DefaultPollIntervalSeconds,
			ExpiresAt:       rotated.ExpiresAt.UTC(),
		}, nil
	}

	var devPtr *string
	if caller.DeviceID != "" {
		d := caller.DeviceID
		devPtr = &d
	}
	var runPtr *string
	if parkedRunID != "" {
		r := parkedRunID
		runPtr = &r
	}

	var (
		created    storetp.ReauthRequest
		pollSecret string
		expiresAt  time.Time
	)
	const maxIdemAttempts = 2
	for attempt := 0; attempt < maxIdemAttempts; attempt++ {
		if idemHash != "" {
			existing, findErr := s.store.Reauth.FindPendingByIdempotencyHash(ctx, caller.AccountID, idemHash, now)
			if findErr == nil {
				rotatedResp, rotErr := rotateExisting(existing)
				if rotErr == nil {
					return rotatedResp, nil
				}
				if errors.Is(rotErr, storetp.ErrExpired) || errors.Is(rotErr, storetp.ErrConflict) || errors.Is(rotErr, ports.ErrNotFound) {
					// Competing pending row expired or was decided right before rotation;
					// fall through to create a fresh pending request now that the slot is free.
				} else {
					return gen.ReauthRequestCreateResponse{}, rotErr
				}
			} else if !errors.Is(findErr, ports.ErrNotFound) {
				return gen.ReauthRequestCreateResponse{}, findErr
			}
		}

		var secErr error
		pollSecret, secErr = generatePrefixedSecret(pollSecretPrefix)
		if secErr != nil {
			return gen.ReauthRequestCreateResponse{}, secErr
		}
		expiresAt = now.Add(s.reauthTTL)

		var createErr error
		created, createErr = s.store.Reauth.Create(ctx, storetp.ReauthRequest{
			AccountID:       caller.AccountID,
			UserID:          caller.UserID,
			TokenClass:      string(req.TokenClass),
			DeviceID:        devPtr,
			RunID:           runPtr,
			ChallengeHash:   storetp.HashSecret(pollSecret),
			IdempotencyHash: idemHashPtr,
			Reason:          reason,
			Status:          storetp.ReauthStatusPending,
			ExpiresAt:       expiresAt,
			CreatedAt:       now,
		})
		if createErr == nil {
			break
		}
		if idemHash != "" && errors.Is(createErr, storetp.ErrDuplicateIdemKey) {
			existing, findErr := s.store.Reauth.FindPendingByIdempotencyHash(ctx, caller.AccountID, idemHash, now)
			if findErr == nil {
				rotatedResp, rotErr := rotateExisting(existing)
				if rotErr == nil {
					return rotatedResp, nil
				}
				if errors.Is(rotErr, storetp.ErrExpired) || errors.Is(rotErr, storetp.ErrConflict) || errors.Is(rotErr, ports.ErrNotFound) {
					if attempt+1 < maxIdemAttempts {
						continue
					}
					return gen.ReauthRequestCreateResponse{}, storetp.ErrConflict
				}
				return gen.ReauthRequestCreateResponse{}, rotErr
			}
			if errors.Is(findErr, ports.ErrNotFound) {
				if attempt+1 < maxIdemAttempts {
					continue
				}
				return gen.ReauthRequestCreateResponse{}, storetp.ErrConflict
			}
			return gen.ReauthRequestCreateResponse{}, findErr
		}
		return gen.ReauthRequestCreateResponse{}, createErr
	}

	approveURL := s.baseURL + reauthApprovePath + created.ID

	if devPtr != nil {
		if markErr := s.store.MarkDeviceReauthRequired(ctx, caller.AccountID, *devPtr, string(req.TokenClass), reason); markErr != nil {
			s.logger.WarnContext(ctx, "auth.tokenpolicy.mark_device_reauth_failed",
				slog.String("request_id", created.ID),
				slog.String("account_id", caller.AccountID),
				slog.String("error", markErr.Error()),
			)
		}
	}

	if s.notifier != nil {
		title := fmt.Sprintf("Re-authorization required for %s", req.TokenClass)
		body := fmt.Sprintf("Headless %s paused work (%s). Approve in Profile to resume.", req.TokenClass, reason)
		if caller.DeviceName != "" {
			title = fmt.Sprintf("Re-authorization required for %s", caller.DeviceName)
		}
		meta := map[string]string{
			"request_id":  created.ID,
			"token_class": string(req.TokenClass),
			"reason":      reason,
		}
		if parkedRunID != "" {
			meta["parked_run_id"] = parkedRunID
		}
		if caller.DeviceID != "" {
			meta["device_id"] = caller.DeviceID
		}
		if notifyErr := s.notifier.NotifyReauthRequested(ctx, ReauthAlert{
			AccountID:         caller.AccountID,
			UserID:            caller.UserID,
			RequestID:         created.ID,
			TokenClass:        req.TokenClass,
			DeviceID:          caller.DeviceID,
			DeviceName:        caller.DeviceName,
			ParkedRunID:       parkedRunID,
			Reason:            reason,
			ApproveURL:        approveURL,
			Scope:             ReauthAlertScope,
			Priority:          ReauthAlertPriority,
			Category:          ReauthAlertCategory,
			ExcludeCompanions: true,
			Title:             title,
			Body:              body,
			Metadata:          meta,
		}); notifyErr != nil {
			s.logger.WarnContext(ctx, "auth.tokenpolicy.reauth_notify_failed",
				slog.String("request_id", created.ID),
				slog.String("account_id", caller.AccountID),
				slog.String("error", notifyErr.Error()),
			)
		}
	}

	s.appendAudit(ctx, caller.AccountID, caller.UserID, "auth.reauth.requested", created.ID, map[string]any{
		"request_id":    created.ID,
		"token_class":   string(req.TokenClass),
		"device_id":     caller.DeviceID,
		"parked_run_id": parkedRunID,
		"reason":        reason,
	})

	return gen.ReauthRequestCreateResponse{
		RequestId:       created.ID,
		Status:          gen.ReauthStatusPending,
		TokenClass:      req.TokenClass,
		PollSecret:      pollSecret,
		ApproveUrl:      approveURL,
		IntervalSeconds: DefaultPollIntervalSeconds,
		ExpiresAt:       expiresAt,
	}, nil
}

// ListReauthRequests lists cursor-paginated re-auth requests belonging to the
// authenticated owner `(accountID, userID)` without ever exposing challenge_hash.
func (s *Service) ListReauthRequests(
	ctx context.Context,
	accountID, userID, cursor string,
	limit int,
) (gen.ReauthRequestList, error) {
	rows, nextCursor, err := s.store.Reauth.ListForUser(ctx, accountID, userID, cursor, limit)
	if err != nil {
		return gen.ReauthRequestList{}, err
	}
	now := s.clock().UTC()
	items := make([]gen.ReauthRequest, 0, len(rows))
	for _, r := range rows {
		status := gen.ReauthStatus(r.Status)
		if status == gen.ReauthStatusPending && !now.Before(r.ExpiresAt) {
			status = gen.ReauthStatusExpired
		}
		var devName *string
		if r.DeviceID != nil && *r.DeviceID != "" {
			if name := s.lookupDeviceName(ctx, accountID, *r.DeviceID); name != "" {
				n := name
				devName = &n
			}
		}
		items = append(items, gen.ReauthRequest{
			Id:          r.ID,
			TokenClass:  gen.TokenClass(r.TokenClass),
			DeviceId:    r.DeviceID,
			DeviceName:  devName,
			ParkedRunId: r.RunID,
			Status:      status,
			Reason:      r.Reason,
			ExpiresAt:   r.ExpiresAt.UTC(),
			ApprovedAt:  r.ApprovedAt,
			CreatedAt:   r.CreatedAt.UTC(),
		})
	}
	var nextPtr *string
	if nextCursor != "" {
		nextPtr = &nextCursor
	}
	return gen.ReauthRequestList{
		Items:      items,
		NextCursor: nextPtr,
	}, nil
}

// ApproveReauthRequest approves or denies a pending companion or subagent
// re-auth request belonging to `(accountID, userID)`.
func (s *Service) ApproveReauthRequest(
	ctx context.Context,
	accountID, userID, requestID string,
	req gen.ReauthRequestApproveRequest,
) (gen.ReauthRequestApproveResponse, error) {
	if !req.Decision.Valid() {
		return gen.ReauthRequestApproveResponse{}, &ValidationError{
			Pointer: "/decision",
			Message: "decision must be approve or deny",
		}
	}
	targetStatus := storetp.ReauthStatusApproved
	auditAction := "auth.reauth.approved"
	if req.Decision == gen.ReauthDecisionDeny {
		targetStatus = storetp.ReauthStatusDenied
		auditAction = "auth.reauth.denied"
	}

	now := s.clock().UTC()
	updated, err := s.store.Reauth.Decide(ctx, accountID, userID, requestID, targetStatus, userID, now)
	if err != nil {
		return gen.ReauthRequestApproveResponse{}, err
	}

	s.appendAudit(ctx, accountID, userID, auditAction, updated.ID, map[string]any{
		"request_id":  updated.ID,
		"token_class": updated.TokenClass,
		"decision":    string(req.Decision),
	})

	return gen.ReauthRequestApproveResponse{
		Id:         updated.ID,
		Status:     gen.ReauthStatus(updated.Status),
		TokenClass: gen.TokenClass(updated.TokenClass),
		ApprovedAt: updated.ApprovedAt,
		ExpiresAt:  updated.ExpiresAt.UTC(),
	}, nil
}

// PollReauthRequest polls a re-auth request with its single-use poll_secret.
// When approved, atomically consumes the request and issues one fresh
// class-scoped Session in a single database transaction so any failure rolls
// back cleanly without burning the single-use poll_secret.
func (s *Service) PollReauthRequest(
	ctx context.Context,
	requestID string,
	req gen.ReauthRequestPollRequest,
) (gen.ReauthRequestPollResponse, error) {
	if req.PollSecret == nil || strings.TrimSpace(*req.PollSecret) == "" {
		return gen.ReauthRequestPollResponse{}, storetp.ErrInvalidCredentials
	}
	now := s.clock().UTC()
	secretHash := storetp.HashSecret(strings.TrimSpace(*req.PollSecret))

	var (
		resp        gen.ReauthRequestPollResponse
		consumedReq storetp.ReauthRequest
		issuedSess  gen.Session
		didConsume  bool
	)

	err := s.coreDB.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		st := s.store.WithTx(tx)
		outcome, err := st.Reauth.PollAndConsume(ctx, requestID, secretHash, now)
		if err != nil {
			return err
		}

		if !outcome.Consumed {
			resp = gen.ReauthRequestPollResponse{
				RequestId: outcome.Request.ID,
				Status:    gen.ReauthStatus(outcome.Request.Status),
				ExpiresAt: outcome.Request.ExpiresAt.UTC(),
			}
			if outcome.Request.Status == storetp.ReauthStatusPending {
				interval := DefaultPollIntervalSeconds
				resp.IntervalSeconds = &interval
			}
			return nil
		}

		if !s.isActiveMemberWith(ctx, tx, outcome.Request.AccountID, outcome.Request.UserID) {
			return storetp.ErrInvalidCredentials
		}

		identity, err := s.loadIdentityWith(ctx, tx, outcome.Request.AccountID, outcome.Request.UserID)
		if err != nil {
			return err
		}
		identity.TokenClass = gen.TokenClass(outcome.Request.TokenClass)
		if outcome.Request.DeviceID != nil {
			identity.DeviceID = *outcome.Request.DeviceID
		}
		if outcome.Request.RunID != nil {
			identity.ClientLabel = "run:" + *outcome.Request.RunID
		}

		sess, err := s.issueClassSessionWith(ctx, tx, st, identity)
		if err != nil {
			return err
		}

		didConsume = true
		consumedReq = outcome.Request
		issuedSess = sess
		resp = gen.ReauthRequestPollResponse{
			RequestId: outcome.Request.ID,
			Status:    gen.ReauthStatusConsumed,
			ExpiresAt: outcome.Request.ExpiresAt.UTC(),
			Session:   &issuedSess,
		}
		return nil
	})
	if err != nil {
		return gen.ReauthRequestPollResponse{}, err
	}

	if didConsume {
		s.appendAudit(ctx, consumedReq.AccountID, consumedReq.UserID, "auth.reauth.consumed", consumedReq.ID, map[string]any{
			"request_id":  consumedReq.ID,
			"token_class": consumedReq.TokenClass,
			"session_id":  ptrStr(issuedSess.SessionId),
		})
	}
	return resp, nil
}

// SignDeviceReauthProof produces the canonical Ed25519 proof signature for a
// companion daemon requesting re-authorization.
func SignDeviceReauthProof(priv ed25519.PrivateKey, tokenClass gen.TokenClass, deviceID, parkedRunID, reason string) string {
	msg := canonicalReauthProofMessage(tokenClass, deviceID, parkedRunID, reason)
	sig := ed25519.Sign(priv, []byte(msg))
	return base64.RawURLEncoding.EncodeToString(sig)
}

func canonicalReauthProofMessage(tokenClass gen.TokenClass, deviceID, parkedRunID, reason string) string {
	return ReauthProofPrefix + string(tokenClass) + ":" + deviceID + ":" + parkedRunID + ":" + reason
}

// VerifyReauthCaller verifies the cryptographic proof submitted on a public
// re-auth initiation request and returns the verified caller identity.
func (s *Service) VerifyReauthCaller(
	ctx context.Context,
	req gen.ReauthRequestCreateRequest,
	parkedRunID, reason string,
) (ReauthCaller, error) {
	proof := ""
	if req.Proof != nil {
		proof = strings.TrimSpace(*req.Proof)
	}
	if proof == "" {
		return ReauthCaller{}, storetp.ErrInvalidCredentials
	}

	// Path A: device_id present (required for companion_daemon, optional for subagent_worker).
	if req.DeviceId != nil && strings.TrimSpace(*req.DeviceId) != "" {
		deviceID := strings.TrimSpace(*req.DeviceId)
		devRow, devErr := s.lookupDevice(ctx, deviceID)
		if devErr != nil || devRow.RevokedAt != nil {
			return ReauthCaller{}, storetp.ErrInvalidCredentials
		}

		// A1. Canonical Ed25519 device signature bound to (class, device, run, reason).
		deviceCryptoOK := false
		if len(devRow.PublicKey) == ed25519.PublicKeySize {
			pub := ed25519.PublicKey(devRow.PublicKey)
			if sigBytes, ok := decodeSignature(proof); ok {
				canonicalMsg := []byte(canonicalReauthProofMessage(req.TokenClass, deviceID, parkedRunID, reason))
				if ed25519.Verify(pub, canonicalMsg, sigBytes) {
					deviceCryptoOK = true
				}
			}
		}

		// A2. Device credential JWT (expired exp allowed) matching device & public key digest.
		if !deviceCryptoOK {
			var devClaims authdevices.DeviceCredentialClaims
			if err := s.verifyEdDSAAllowExpired(proof, &devClaims); err == nil {
				if s.verifyDeviceCredentialClaims(devClaims, devRow) {
					deviceCryptoOK = true
				}
			}
		}

		accountID := devRow.AccountID
		var userID string
		proofMode := "device_crypto"
		if deviceCryptoOK {
			if req.SessionId != nil && strings.TrimSpace(*req.SessionId) != "" {
				uid, ok, lookupErr := s.lookupDeviceSessionUser(ctx, accountID, deviceID, strings.TrimSpace(*req.SessionId))
				if lookupErr != nil {
					return ReauthCaller{}, lookupErr
				}
				if !ok {
					return ReauthCaller{}, storetp.ErrInvalidCredentials
				}
				userID = uid
			} else {
				uid, ok, lookupErr := s.lookupNewestDeviceSessionUser(ctx, accountID, deviceID)
				if lookupErr != nil {
					return ReauthCaller{}, lookupErr
				}
				if ok {
					userID = uid
				} else {
					userID = s.resolveAccountOwnerUser(ctx, s.coreDB, accountID)
				}
			}
			if userID == "" {
				return ReauthCaller{}, storetp.ErrInvalidCredentials
			}
		} else {
			// A3. User session JWT (expired exp allowed) bound to this device and account.
			proofMode = "device_session"
			sessAcct, sessUser, err := s.verifySessionJWTProof(ctx, s.coreDB, proof, req.SessionId, deviceID)
			if err != nil || sessAcct != accountID {
				return ReauthCaller{}, storetp.ErrInvalidCredentials
			}
			userID = sessUser
		}

		if !s.isActiveMemberWith(ctx, s.coreDB, accountID, userID) {
			return ReauthCaller{}, storetp.ErrInvalidCredentials
		}
		return ReauthCaller{
			AccountID:    accountID,
			UserID:       userID,
			DeviceID:     deviceID,
			DeviceName:   devRow.Name,
			ProofSubject: "device:" + deviceID,
			ProofMode:    proofMode,
		}, nil
	}

	// companion_daemon requires a linked device_id; subagent_worker may prove
	// continuity via a signed (possibly expired) non-revoked user session JWT.
	if req.TokenClass == gen.TokenClassCompanionDaemon {
		return ReauthCaller{}, &ValidationError{
			Pointer: "/device_id",
			Message: "device_id is required for companion_daemon re-auth requests",
		}
	}

	// Path B: User session JWT without device_id.
	accountID, userID, err := s.verifySessionJWTProof(ctx, s.coreDB, proof, req.SessionId, "")
	if err != nil {
		return ReauthCaller{}, storetp.ErrInvalidCredentials
	}
	if !s.isActiveMemberWith(ctx, s.coreDB, accountID, userID) {
		return ReauthCaller{}, storetp.ErrInvalidCredentials
	}
	return ReauthCaller{
		AccountID:    accountID,
		UserID:       userID,
		ProofSubject: "user:" + userID,
		ProofMode:    "user_session",
	}, nil
}

func (s *Service) verifyDeviceCredentialClaims(claims authdevices.DeviceCredentialClaims, devRow deviceLookupRow) bool {
	if claims.TokenUse != authdevices.TokenUseDevice || claims.Audience != authdevices.DeviceCredentialAudience {
		return false
	}
	if claims.Subject != "device:"+devRow.ID || claims.DeviceID != devRow.ID || claims.AccountID != devRow.AccountID {
		return false
	}
	if strings.TrimRight(strings.TrimSpace(claims.Issuer), "/") != s.issuer {
		return false
	}
	if len(devRow.PublicKey) == 0 {
		return false
	}
	pkSum := sha256.Sum256(devRow.PublicKey)
	wantHex := hex.EncodeToString(pkSum[:])
	gotHex := strings.ToLower(strings.TrimSpace(claims.PKSHA256))
	return subtle.ConstantTimeCompare([]byte(gotHex), []byte(wantHex)) == 1
}

func (s *Service) verifySessionJWTProof(
	ctx context.Context,
	db *gorm.DB,
	proof string,
	reqSessionID *string,
	requiredDeviceID string,
) (accountID, userID string, err error) {
	var claims dev.Claims
	if err := s.verifyEdDSAAllowExpired(proof, &claims); err != nil {
		return "", "", storetp.ErrInvalidCredentials
	}
	switch claims.TokenUse {
	case TokenUseSession:
		// valid in all environments
	case dev.TokenUseTestSession:
		if !dev.IsAllowedEnv(s.env) {
			return "", "", storetp.ErrInvalidCredentials
		}
	default:
		return "", "", storetp.ErrInvalidCredentials
	}
	if strings.TrimRight(strings.TrimSpace(claims.Issuer), "/") != s.issuer {
		return "", "", storetp.ErrInvalidCredentials
	}
	if strings.TrimSpace(claims.Audience) != s.audience {
		return "", "", storetp.ErrInvalidCredentials
	}
	uid, ok := parseUserSubject(claims.Subject)
	if !ok {
		return "", "", storetp.ErrInvalidCredentials
	}
	acct := strings.TrimSpace(claims.Acct)
	sid := strings.TrimSpace(claims.Session)
	if acct == "" || sid == "" {
		return "", "", storetp.ErrInvalidCredentials
	}
	if reqSessionID != nil && strings.TrimSpace(*reqSessionID) != "" && strings.TrimSpace(*reqSessionID) != sid {
		return "", "", storetp.ErrInvalidCredentials
	}

	var sessRow struct {
		ID        string     `gorm:"column:id"`
		AccountID string     `gorm:"column:account_id"`
		UserID    string     `gorm:"column:user_id"`
		DeviceID  *string    `gorm:"column:device_id"`
		RevokedAt *time.Time `gorm:"column:revoked_at"`
	}
	if err := db.WithContext(ctx).
		Table("sessions").
		Select("id, account_id, user_id, device_id, revoked_at").
		Where("id = ? AND account_id = ? AND user_id = ? AND revoked_at IS NULL", sid, acct, uid).
		Take(&sessRow).Error; err != nil {
		return "", "", storetp.ErrInvalidCredentials
	}
	if requiredDeviceID != "" {
		if sessRow.DeviceID == nil || strings.TrimSpace(*sessRow.DeviceID) != requiredDeviceID {
			return "", "", storetp.ErrInvalidCredentials
		}
	}
	return acct, uid, nil
}

// verifyEdDSAAllowExpired verifies the EdDSA JWS signature using s.pubKey
// and unmarshals the payload into dst while intentionally permitting an
// expired `exp` claim (since re-auth is triggered when a worker token expires).
func (s *Service) verifyEdDSAAllowExpired(token string, dst any) error {
	parts := strings.Split(strings.TrimSpace(token), ".")
	if len(parts) != 3 {
		return storetp.ErrInvalidCredentials
	}
	hdrBytes, err := base64.RawURLEncoding.DecodeString(parts[0])
	if err != nil {
		return storetp.ErrInvalidCredentials
	}
	var hdr dev.Header
	if err := json.Unmarshal(hdrBytes, &hdr); err != nil || hdr.Alg != "EdDSA" {
		return storetp.ErrInvalidCredentials
	}
	sig, err := base64.RawURLEncoding.DecodeString(parts[2])
	if err != nil || len(sig) != ed25519.SignatureSize {
		return storetp.ErrInvalidCredentials
	}
	signingInput := parts[0] + "." + parts[1]
	if !ed25519.Verify(s.pubKey, []byte(signingInput), sig) {
		return storetp.ErrInvalidCredentials
	}
	payloadBytes, err := base64.RawURLEncoding.DecodeString(parts[1])
	if err != nil {
		return storetp.ErrInvalidCredentials
	}
	if err := json.Unmarshal(payloadBytes, dst); err != nil {
		return storetp.ErrInvalidCredentials
	}
	return nil
}

func parseUserSubject(sub string) (string, bool) {
	sub = strings.TrimSpace(sub)
	if !strings.HasPrefix(sub, "user:") {
		return "", false
	}
	id := sub[len("user:"):]
	if len(id) != 26 {
		return "", false
	}
	for i := 0; i < len(id); i++ {
		c := id[i]
		if !((c >= '0' && c <= '9') || (c >= 'A' && c <= 'Z') || (c >= 'a' && c <= 'z')) {
			return "", false
		}
	}
	return id, true
}

func decodeSignature(raw string) ([]byte, bool) {
	raw = strings.TrimSpace(raw)
	for _, enc := range []*base64.Encoding{
		base64.RawURLEncoding,
		base64.URLEncoding,
		base64.RawStdEncoding,
		base64.StdEncoding,
	} {
		if b, err := enc.DecodeString(raw); err == nil && len(b) == ed25519.SignatureSize {
			return b, true
		}
	}
	if b, err := hex.DecodeString(raw); err == nil && len(b) == ed25519.SignatureSize {
		return b, true
	}
	return nil, false
}

func (s *Service) signSessionJWT(sessionID string, in SessionIssueInput, now, expiresAt time.Time) (string, error) {
	hdr := dev.Header{
		Alg: "EdDSA",
		Typ: "JWT",
		Kid: s.kid,
	}
	claims := dev.Claims{
		Issuer:   s.issuer,
		Audience: s.audience,
		Subject:  "user:" + in.UserID,
		Account:  in.AccountSlug,
		Acct:     in.AccountID,
		Session:  sessionID,
		Email:    in.Email,
		Env:      s.env,
		TokenUse: TokenUseSession,
		IssuedAt: now.Unix(),
		Expires:  expiresAt.Unix(),
	}
	hdrJSON, err := json.Marshal(hdr)
	if err != nil {
		return "", err
	}
	claimsJSON, err := json.Marshal(claims)
	if err != nil {
		return "", err
	}
	encHdr := base64.RawURLEncoding.EncodeToString(hdrJSON)
	encClaims := base64.RawURLEncoding.EncodeToString(claimsJSON)
	signingInput := encHdr + "." + encClaims
	sig := ed25519.Sign(s.privKey, []byte(signingInput))
	return signingInput + "." + base64.RawURLEncoding.EncodeToString(sig), nil
}

func buildGenSession(
	sessionID, accessJWT, rawRefresh string,
	in SessionIssueInput,
	expiresIn int64,
	expiresAt, maxExpiresAt, idleExpiresAt time.Time,
	reauthRequired bool,
) gen.Session {
	tokenType := "Bearer"
	tc := in.TokenClass
	email := openapi_types.Email(in.Email)
	sess := gen.Session{
		SessionId:      &sessionID,
		AccessToken:    &accessJWT,
		RefreshToken:   &rawRefresh,
		TokenType:      &tokenType,
		TokenClass:     &tc,
		ExpiresIn:      &expiresIn,
		ExpiresAt:      &expiresAt,
		MaxExpiresAt:   &maxExpiresAt,
		IdleExpiresAt:  &idleExpiresAt,
		ReauthRequired: &reauthRequired,
		AccountId:      &in.AccountID,
		AccountSlug:    &in.AccountSlug,
		UserId:         &in.UserID,
		Email:          &email,
	}
	if strings.TrimSpace(in.DisplayName) != "" {
		dn := in.DisplayName
		sess.DisplayName = &dn
	}
	if strings.TrimSpace(in.DeviceID) != "" {
		did := in.DeviceID
		sess.DeviceId = &did
	}
	return sess
}

func (s *Service) loadPlatformPolicyWith(ctx context.Context, st *storetp.Store, class string) (storetp.PlatformTokenPolicy, error) {
	defaults := CanonicalPlatformDefaults(s.clock())
	row, err := st.Platform.Get(ctx, class)
	if err == nil {
		return row, nil
	}
	if errors.Is(err, ports.ErrNotFound) {
		if def, ok := defaults[class]; ok {
			return def, nil
		}
		return storetp.PlatformTokenPolicy{}, &ValidationError{
			Pointer: "/tokenClass",
			Message: fmt.Sprintf("unsupported token_class %q", class),
		}
	}
	return storetp.PlatformTokenPolicy{}, err
}

func (s *Service) loadPlatformPolicyMap(ctx context.Context) (map[string]storetp.PlatformTokenPolicy, error) {
	defaults := CanonicalPlatformDefaults(s.clock())
	rows, err := s.store.Platform.List(ctx)
	if err != nil {
		return nil, err
	}
	for _, r := range rows {
		defaults[r.TokenClass] = r
	}
	return defaults, nil
}

type deviceLookupRow struct {
	ID        string     `gorm:"column:id"`
	AccountID string     `gorm:"column:account_id"`
	Name      string     `gorm:"column:name"`
	PublicKey []byte     `gorm:"column:public_key"`
	RevokedAt *time.Time `gorm:"column:revoked_at"`
}

func (s *Service) lookupDevice(ctx context.Context, deviceID string) (deviceLookupRow, error) {
	var row deviceLookupRow
	err := s.coreDB.WithContext(ctx).
		Table("devices").
		Select("id, account_id, name, public_key, revoked_at").
		Where("id = ?", deviceID).
		Take(&row).Error
	if err != nil {
		return deviceLookupRow{}, err
	}
	row.ID = strings.TrimSpace(row.ID)
	row.AccountID = strings.TrimSpace(row.AccountID)
	return row, nil
}

func (s *Service) lookupDeviceName(ctx context.Context, accountID, deviceID string) string {
	var row struct {
		Name string `gorm:"column:name"`
	}
	if err := s.coreDB.WithContext(ctx).
		Table("devices").
		Select("name").
		Where("id = ? AND account_id = ?", deviceID, accountID).
		Take(&row).Error; err != nil {
		return ""
	}
	return row.Name
}

func (s *Service) lookupDeviceSessionUser(ctx context.Context, accountID, deviceID, sessionID string) (string, bool, error) {
	var row struct {
		UserID string `gorm:"column:user_id"`
	}
	err := s.coreDB.WithContext(ctx).
		Table("sessions").
		Select("user_id").
		Where("id = ? AND account_id = ? AND device_id = ? AND revoked_at IS NULL", sessionID, accountID, deviceID).
		Take(&row).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return "", false, nil
	}
	if err != nil {
		return "", false, fmt.Errorf("auth/tokenpolicy: lookup device session user: %w", err)
	}
	uid := strings.TrimSpace(row.UserID)
	return uid, uid != "", nil
}

func (s *Service) lookupNewestDeviceSessionUser(ctx context.Context, accountID, deviceID string) (string, bool, error) {
	var row struct {
		UserID string `gorm:"column:user_id"`
	}
	err := s.coreDB.WithContext(ctx).
		Table("sessions").
		Select("user_id").
		Where("account_id = ? AND device_id = ? AND revoked_at IS NULL", accountID, deviceID).
		Order("id DESC").
		Take(&row).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return "", false, nil
	}
	if err != nil {
		return "", false, fmt.Errorf("auth/tokenpolicy: lookup newest device session user: %w", err)
	}
	uid := strings.TrimSpace(row.UserID)
	return uid, uid != "", nil
}

func (s *Service) resolveAccountOwnerUser(ctx context.Context, db *gorm.DB, accountID string) string {
	var grantRow struct {
		UserID string `gorm:"column:user_id"`
	}
	if err := db.WithContext(ctx).
		Table("grants").
		Select("user_id").
		Where("account_id = ? AND role IN ?", accountID, []string{"owner", "admin"}).
		Order("created_at ASC").
		Take(&grantRow).Error; err == nil && strings.TrimSpace(grantRow.UserID) != "" {
		return strings.TrimSpace(grantRow.UserID)
	}
	var memberRow struct {
		UserID string `gorm:"column:user_id"`
	}
	if err := db.WithContext(ctx).
		Table("memberships").
		Select("user_id").
		Where("account_id = ?", accountID).
		Order("created_at ASC").
		Take(&memberRow).Error; err == nil && strings.TrimSpace(memberRow.UserID) != "" {
		return strings.TrimSpace(memberRow.UserID)
	}
	return ""
}

func (s *Service) isActiveMemberWith(ctx context.Context, db *gorm.DB, accountID, userID string) bool {
	var count int64
	if err := db.WithContext(ctx).
		Table("memberships").
		Where("account_id = ? AND user_id = ?", accountID, userID).
		Count(&count).Error; err != nil || count == 0 {
		return false
	}
	var userRow struct {
		Status string `gorm:"column:status"`
	}
	if err := db.WithContext(ctx).
		Table("users").
		Select("status").
		Where("id = ?", userID).
		Take(&userRow).Error; err != nil {
		return false
	}
	return strings.EqualFold(userRow.Status, "active") || userRow.Status == ""
}

func (s *Service) loadIdentityWith(ctx context.Context, db *gorm.DB, accountID, userID string) (SessionIssueInput, error) {
	var acct corestore.Account
	if err := db.WithContext(ctx).Where("id = ?", accountID).Take(&acct).Error; err != nil {
		return SessionIssueInput{}, fmt.Errorf("auth/tokenpolicy: load account: %w", err)
	}
	var user corestore.User
	if err := db.WithContext(ctx).Where("id = ?", userID).Take(&user).Error; err != nil {
		return SessionIssueInput{}, fmt.Errorf("auth/tokenpolicy: load user: %w", err)
	}
	dn := ""
	if user.DisplayName != nil {
		dn = *user.DisplayName
	}
	return SessionIssueInput{
		AccountID:   strings.TrimSpace(acct.ID),
		AccountSlug: acct.Slug,
		UserID:      strings.TrimSpace(user.ID),
		Email:       user.Email,
		DisplayName: dn,
	}, nil
}

func (s *Service) appendAudit(ctx context.Context, accountID, actorUserID, action, target string, payload map[string]any) {
	if s.auditor == nil || strings.TrimSpace(accountID) == "" {
		return
	}
	actor := strings.TrimSpace(actorUserID)
	if actor == "" {
		actor = "system"
	} else if !strings.HasPrefix(actor, "user:") && actor != "system" {
		actor = "user:" + actor
	}
	kind := "token_policy"
	if v, ok := payload["token_class"].(string); ok && v != "" {
		kind = v
	}
	var targetPtr *string
	if trimmed := strings.TrimSpace(target); trimmed != "" {
		targetPtr = &trimmed
	}
	auditCtx := ports.WithAccount(ctx, accountID)
	_, _ = s.auditor.Append(auditCtx, approvals.AuditEvent{
		AccountID: accountID,
		At:        s.clock().UTC(),
		Actor:     actor,
		Action:    action,
		Kind:      &kind,
		Target:    targetPtr,
		Outcome:   "allow",
	})
}

func generatePrefixedSecret(prefix string) (string, error) {
	buf := make([]byte, secretRandomBytes)
	if _, err := rand.Read(buf); err != nil {
		return "", fmt.Errorf("auth/tokenpolicy: random secret: %w", err)
	}
	return prefix + base64.RawURLEncoding.EncodeToString(buf), nil
}

func ptrStr(s *string) string {
	if s == nil {
		return ""
	}
	return *s
}
