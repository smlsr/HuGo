package loopback

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/url"
	"strings"
	"time"

	"go.opentelemetry.io/otel/attribute"
	"gorm.io/gorm"

	"github.com/hugo-ai/hugo/api/gen"
	authweb "github.com/hugo-ai/hugo/internal/auth/web"
	"github.com/hugo-ai/hugo/internal/httpx"
	corestore "github.com/hugo-ai/hugo/internal/store/core"
	storeloopback "github.com/hugo-ai/hugo/internal/store/loopback"
	"github.com/hugo-ai/hugo/internal/telemetry"
	"github.com/hugo-ai/hugo/pkg/ports"
)

const (
	// DefaultHandoffTTL is the 10-minute pending handoff lifetime (600 s).
	DefaultHandoffTTL = 10 * time.Minute

	// DefaultExchangeCodeTTL is the 120-second single-use exchange code lifetime.
	DefaultExchangeCodeTTL = 120 * time.Second

	// DefaultInteractiveAppMaxLifetime is the default absolute ceiling for
	// `interactive_app` sessions (`AUTH-TENANCY.md §9.2`).
	DefaultInteractiveAppMaxLifetime = 30 * 24 * time.Hour

	// DefaultInteractiveAppIdleExpiry is the default idle inactivity timeout for
	// `interactive_app` sessions (`AUTH-TENANCY.md §9.2`).
	DefaultInteractiveAppIdleExpiry = 14 * 24 * time.Hour

	// DefaultWebSessionIdleExpiry is the default idle inactivity timeout for
	// `web_session` sessions (`AUTH-TENANCY.md §9.2`).
	DefaultWebSessionIdleExpiry = 7 * 24 * time.Hour

	defaultBaseURL = "https://hugo.localtest.me"
)

// Domain errors mapped by the HTTP handler layer.
var (
	// ErrInvalidCredentials signals any exchange refusal (unknown handoff,
	// expired, already consumed, wrong code, wrong PKCE verifier, wrong state,
	// or inactive account). Always mapped to uniform `401 invalid_credentials`.
	ErrInvalidCredentials = errors.New("auth/loopback: invalid credentials")

	// ErrHandoffExpired signals a pending handoff that expired before completion.
	ErrHandoffExpired = errors.New("auth/loopback: handoff expired")

	// ErrHandoffConflict signals a handoff that was already completed or consumed.
	ErrHandoffConflict = errors.New("auth/loopback: handoff already completed")

	// ErrCrossTenantAccount signals a completion request naming an account the
	// authenticated user does not belong to (mapped to 404 not_found).
	ErrCrossTenantAccount = errors.New("auth/loopback: target account not found")
)

// SessionIssuer mints EdDSA access JWTs and rotating refresh tokens.
// Satisfied by `*authweb.SessionService`.
type SessionIssuer interface {
	IssueSession(ctx context.Context, ident authweb.AccountIdentity) (gen.Session, error)
}

// AccountResolver verifies active user membership in an account and resolves
// the AccountIdentity needed to mint a session.
type AccountResolver interface {
	ResolveActiveMembership(ctx context.Context, userID, accountID string) (authweb.AccountIdentity, bool, error)
}

// CallerIdentity identifies the authenticated browser caller completing a handoff.
type CallerIdentity struct {
	UserID      string
	AccountID   string
	AccountSlug string
	Email       string
	DisplayName string
}

// Config configures Service.
type Config struct {
	Store           *storeloopback.Store
	Sessions        SessionIssuer
	AccountResolver AccountResolver
	BaseURL         string
	HandoffTTL      time.Duration
	ExchangeCodeTTL time.Duration
	Clock           ports.Clock
	NewID           func() string
	Logger          *slog.Logger
	Instruments     *telemetry.Instruments
}

// Service implements web-login-first app authentication handoffs (`F30`).
type Service struct {
	store           *storeloopback.Store
	sessions        SessionIssuer
	accounts        AccountResolver
	baseURL         string
	handoffTTL      time.Duration
	exchangeCodeTTL time.Duration
	clock           ports.Clock
	newID           func() string
	logger          *slog.Logger
	instruments     *telemetry.Instruments
}

// NewService constructs a Service from cfg.
func NewService(cfg Config) (*Service, error) {
	if cfg.Store == nil {
		return nil, fmt.Errorf("%w: loopback store is required", ports.ErrInvalidInput)
	}
	if cfg.Sessions == nil {
		return nil, fmt.Errorf("%w: session issuer is required", ports.ErrInvalidInput)
	}
	baseURL := strings.TrimRight(strings.TrimSpace(cfg.BaseURL), "/")
	if baseURL == "" {
		baseURL = defaultBaseURL
	}
	handoffTTL := cfg.HandoffTTL
	if handoffTTL <= 0 {
		handoffTTL = DefaultHandoffTTL
	}
	exchangeTTL := cfg.ExchangeCodeTTL
	if exchangeTTL <= 0 {
		exchangeTTL = DefaultExchangeCodeTTL
	}
	clk := cfg.Clock
	if clk == nil {
		clk = ports.RealClock{}
	}
	newID := cfg.NewID
	if newID == nil {
		newID = corestore.NewULID
	}
	logger := cfg.Logger
	if logger == nil {
		logger = slog.New(slog.DiscardHandler)
	}
	return &Service{
		store:           cfg.Store,
		sessions:        cfg.Sessions,
		accounts:        cfg.AccountResolver,
		baseURL:         baseURL,
		handoffTTL:      handoffTTL,
		exchangeCodeTTL: exchangeTTL,
		clock:           clk,
		newID:           newID,
		logger:          logger,
		instruments:     cfg.Instruments,
	}, nil
}

// Start validates a client's handoff initiation request, persists a pending
// `app_auth_handoffs` row, and returns the cloud web login URL (`?handoff=<id>`)
// without placing any tokens or secrets into URLs or logs.
func (s *Service) Start(ctx context.Context, req gen.AppAuthHandoffStartRequest) (gen.AppAuthHandoffStartResponse, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	validated, fieldErr := ValidateStartRequest(req)
	if fieldErr != nil {
		s.logEvent(ctx, slog.LevelInfo, "", "start_validation_failed")
		return gen.AppAuthHandoffStartResponse{}, fieldErr
	}

	now := s.clock.Now().UTC()
	exp := now.Add(s.handoffTTL)
	handoffID := s.newID()

	var endpointKindStr *string
	if validated.EndpointKind != nil {
		ek := string(*validated.EndpointKind)
		endpointKindStr = &ek
	}

	row := storeloopback.AppAuthHandoff{
		ID:                  handoffID,
		ClientKind:          string(validated.ClientKind),
		CallbackMode:        string(validated.CallbackMode),
		CallbackURL:         validated.CallbackURL,
		LoopbackPort:        validated.LoopbackPort,
		CodeChallenge:       validated.CodeChallenge,
		CodeChallengeMethod: string(validated.CodeChallengeMethod),
		State:               validated.State,
		HandoffKeyHash:      validated.HandoffKeyHash,
		TokenClass:          string(validated.TokenClass),
		DeviceName:          validated.DeviceName,
		EndpointKind:        endpointKindStr,
		AppVersion:          validated.AppVersion,
		Status:              storeloopback.StatusPending,
		ExpiresAt:           exp,
		CreatedAt:           now,
	}

	if err := s.store.Create(ctx, row); err != nil {
		s.logEvent(ctx, slog.LevelError, "", "start_store_error")
		return gen.AppAuthHandoffStartResponse{}, err
	}

	authorizeURL := s.baseURL + "/login?handoff=" + url.QueryEscape(handoffID)
	s.logEvent(ctx, slog.LevelInfo, "", "start_ok",
		slog.String("client_kind", string(validated.ClientKind)),
		slog.String("callback_mode", string(validated.CallbackMode)),
	)

	return gen.AppAuthHandoffStartResponse{
		HandoffId:    handoffID,
		AuthorizeUrl: authorizeURL,
		CallbackMode: validated.CallbackMode,
		ExpiresIn:    int64(s.handoffTTL.Seconds()),
		ExpiresAt:    exp,
	}, nil
}

// ResolveTargetAccount resolves the tenant account for a handoff completion.
// When requested is nil/empty or matches caller.AccountID, it returns the
// caller's home account identity. When requested names a different account, it
// verifies an active membership for caller.UserID and returns
// ErrCrossTenantAccount when the user is not an active member (so callers fail
// closed with 404 before evaluating Casbin in the target domain).
func (s *Service) ResolveTargetAccount(
	ctx context.Context,
	caller CallerIdentity,
	requested *string,
) (authweb.AccountIdentity, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	userID := strings.TrimSpace(caller.UserID)
	homeAccountID := strings.TrimSpace(caller.AccountID)
	if userID == "" || homeAccountID == "" {
		return authweb.AccountIdentity{}, ErrInvalidCredentials
	}
	if requested == nil || strings.TrimSpace(*requested) == "" {
		return authweb.AccountIdentity{
			AccountID:   homeAccountID,
			AccountSlug: strings.TrimSpace(caller.AccountSlug),
			UserID:      userID,
			Email:       strings.TrimSpace(caller.Email),
			DisplayName: strings.TrimSpace(caller.DisplayName),
		}, nil
	}
	requestedAcct := strings.TrimSpace(*requested)
	if requestedAcct == homeAccountID {
		return authweb.AccountIdentity{
			AccountID:   homeAccountID,
			AccountSlug: strings.TrimSpace(caller.AccountSlug),
			UserID:      userID,
			Email:       strings.TrimSpace(caller.Email),
			DisplayName: strings.TrimSpace(caller.DisplayName),
		}, nil
	}
	if s.accounts == nil {
		s.logEvent(ctx, slog.LevelInfo, caller.AccountID, "complete_cross_tenant_denied")
		return authweb.AccountIdentity{}, ErrCrossTenantAccount
	}
	ident, ok, err := s.accounts.ResolveActiveMembership(ctx, userID, requestedAcct)
	if err != nil {
		return authweb.AccountIdentity{}, err
	}
	if !ok {
		s.logEvent(ctx, slog.LevelInfo, caller.AccountID, "complete_cross_tenant_denied")
		return authweb.AccountIdentity{}, ErrCrossTenantAccount
	}
	if strings.TrimSpace(ident.AccountID) == "" {
		ident.AccountID = requestedAcct
	}
	if strings.TrimSpace(ident.UserID) == "" {
		ident.UserID = userID
	}
	return ident, nil
}

// Complete binds a pending handoff to the authenticated browser caller's
// account and mints a single-use 120-second `exchange_code` and `manual_code`.
// Only SHA-256 hashes of those codes are persisted; raw session tokens are
// never returned here.
func (s *Service) Complete(
	ctx context.Context,
	handoffID string,
	caller CallerIdentity,
	req gen.AppAuthHandoffCompleteRequest,
) (gen.AppAuthHandoffCompleteResponse, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	handoffID = strings.TrimSpace(handoffID)
	if handoffID == "" {
		return gen.AppAuthHandoffCompleteResponse{}, ports.ErrNotFound
	}
	target, err := s.ResolveTargetAccount(ctx, caller, req.AccountId)
	if err != nil {
		return gen.AppAuthHandoffCompleteResponse{}, err
	}
	userID := strings.TrimSpace(target.UserID)
	targetAccountID := strings.TrimSpace(target.AccountID)
	if userID == "" || targetAccountID == "" {
		return gen.AppAuthHandoffCompleteResponse{}, ErrInvalidCredentials
	}

	exchangeCode, err := GenerateExchangeCode(handoffID)
	if err != nil {
		return gen.AppAuthHandoffCompleteResponse{}, err
	}
	manualCode, err := GenerateManualCode()
	if err != nil {
		return gen.AppAuthHandoffCompleteResponse{}, err
	}

	now := s.clock.Now().UTC()
	codeExp := now.Add(s.exchangeCodeTTL)

	updated, err := s.store.Complete(ctx, storeloopback.CompleteParams{
		ID:               handoffID,
		AccountID:        targetAccountID,
		UserID:           userID,
		ExchangeCodeHash: HashSecret(exchangeCode),
		ManualCodeHash:   HashSecret(NormalizeManualCode(manualCode)),
		CompletedAt:      now,
		CodeExpiresAt:    codeExp,
	})
	if err != nil {
		switch {
		case errors.Is(err, storeloopback.ErrHandoffExpired):
			s.logEvent(ctx, slog.LevelInfo, targetAccountID, "complete_expired")
			return gen.AppAuthHandoffCompleteResponse{}, ErrHandoffExpired
		case errors.Is(err, storeloopback.ErrHandoffConflict):
			s.logEvent(ctx, slog.LevelInfo, targetAccountID, "complete_conflict")
			return gen.AppAuthHandoffCompleteResponse{}, ErrHandoffConflict
		case errors.Is(err, ports.ErrNotFound):
			s.logEvent(ctx, slog.LevelInfo, targetAccountID, "complete_not_found")
			return gen.AppAuthHandoffCompleteResponse{}, ports.ErrNotFound
		default:
			s.logEvent(ctx, slog.LevelError, targetAccountID, "complete_store_error")
			return gen.AppAuthHandoffCompleteResponse{}, err
		}
	}

	s.logEvent(ctx, slog.LevelInfo, targetAccountID, "complete_ok",
		slog.String("callback_mode", updated.CallbackMode),
	)

	var port32 *int32
	if updated.LoopbackPort != nil {
		p := int32(*updated.LoopbackPort)
		port32 = &p
	}

	return gen.AppAuthHandoffCompleteResponse{
		HandoffId:    updated.ID,
		CallbackMode: gen.AppAuthCallbackMode(updated.CallbackMode),
		CallbackUrl:  updated.CallbackURL,
		LoopbackPort: port32,
		ExchangeCode: exchangeCode,
		ManualCode:   manualCode,
		State:        updated.State,
		ExpiresAt:    codeExp,
	}, nil
}

// Exchange atomically consumes a single-use `exchange_code` or `manual_code`,
// verifies `state`, `handoff_key` (`sha256(handoff_key) == handoff_key_hash`),
// and PKCE S256 `code_verifier` in constant time, and issues a class-scoped
// `Session` with zero secret logging.
//
// Every authentication refusal returns ErrInvalidCredentials (mapped to uniform
// HTTP `401 invalid_credentials`).
func (s *Service) Exchange(ctx context.Context, req gen.AppAuthHandoffExchangeRequest) (gen.Session, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	handoffID := strings.TrimSpace(req.HandoffId)
	presentedCode := strings.TrimSpace(req.ExchangeCode)
	verifier := strings.TrimSpace(req.CodeVerifier)
	state := strings.TrimSpace(req.State)
	handoffKey := strings.TrimSpace(req.HandoffKey)

	if handoffID == "" || presentedCode == "" || verifier == "" || state == "" || handoffKey == "" {
		s.logEvent(ctx, slog.LevelInfo, "", "exchange_refused")
		return gen.Session{}, ErrInvalidCredentials
	}

	now := s.clock.Now().UTC()
	presentedStateHash := HashSecret(state)
	presentedHandoffKeyHash := HashSecret(handoffKey)
	presentedExchangeHash := HashSecret(presentedCode)
	presentedManualHash := HashSecret(NormalizeManualCode(presentedCode))

	consumed, err := s.store.ConsumeAtomic(ctx, handoffID, now, func(row storeloopback.AppAuthHandoff) bool {
		if row.State == "" || !ConstantTimeHashEqual(HashSecret(row.State), presentedStateHash) {
			return false
		}
		if !ConstantTimeHashEqual(row.HandoffKeyHash, presentedHandoffKeyHash) {
			return false
		}
		if !VerifyPKCES256(verifier, row.CodeChallenge) {
			return false
		}
		exMatch := row.ExchangeCodeHash != nil && ConstantTimeHashEqual(*row.ExchangeCodeHash, presentedExchangeHash)
		manMatch := row.ManualCodeHash != nil && ConstantTimeHashEqual(*row.ManualCodeHash, presentedManualHash)
		return exMatch || manMatch
	})
	if err != nil {
		if errors.Is(err, storeloopback.ErrInvalidCredentials) {
			s.logEvent(ctx, slog.LevelInfo, "", "exchange_refused")
			return gen.Session{}, ErrInvalidCredentials
		}
		s.logEvent(ctx, slog.LevelError, "", "exchange_store_error")
		return gen.Session{}, err
	}

	if consumed.AccountID == nil || consumed.UserID == nil || *consumed.AccountID == "" || *consumed.UserID == "" {
		s.logEvent(ctx, slog.LevelInfo, "", "exchange_refused")
		return gen.Session{}, ErrInvalidCredentials
	}
	accountID := *consumed.AccountID
	userID := *consumed.UserID

	ident := authweb.AccountIdentity{
		AccountID: accountID,
		UserID:    userID,
	}
	if s.accounts != nil {
		resolved, ok, lookupErr := s.accounts.ResolveActiveMembership(ctx, userID, accountID)
		if lookupErr != nil {
			s.logEvent(ctx, slog.LevelError, accountID, "exchange_identity_error")
			return gen.Session{}, lookupErr
		}
		if !ok {
			s.logEvent(ctx, slog.LevelInfo, "", "exchange_refused")
			return gen.Session{}, ErrInvalidCredentials
		}
		ident = resolved
	}

	sess, err := s.sessions.IssueSession(ctx, ident)
	if err != nil {
		s.logEvent(ctx, slog.LevelError, accountID, "exchange_issue_error")
		return gen.Session{}, err
	}

	tc := gen.TokenClass(consumed.TokenClass)
	if !tc.Valid() {
		tc = gen.TokenClassInteractiveApp
	}
	maxExp := now.Add(DefaultInteractiveAppMaxLifetime)
	idleDur := DefaultInteractiveAppIdleExpiry
	if tc == gen.TokenClassWebSession {
		idleDur = DefaultWebSessionIdleExpiry
	}
	idleExp := now.Add(idleDur)
	reauthReq := false

	sess.TokenClass = &tc
	sess.MaxExpiresAt = &maxExp
	sess.IdleExpiresAt = &idleExp
	sess.ReauthRequired = &reauthReq

	s.logEvent(ctx, slog.LevelInfo, accountID, "exchange_ok",
		slog.String("token_class", string(tc)),
		slog.String("client_kind", consumed.ClientKind),
	)
	return sess, nil
}

func (s *Service) logEvent(ctx context.Context, level slog.Level, accountID, outcome string, extra ...slog.Attr) {
	if s == nil {
		return
	}
	if s.instruments != nil {
		switch outcome {
		case "exchange_ok":
			s.instruments.AuthDecisions.Add(ctx, 1,
				attribute.String("flow", "loopback_cli"),
				attribute.String("outcome", "allow"),
			)
		case "exchange_refused", "complete_cross_tenant_denied":
			s.instruments.AuthDecisions.Add(ctx, 1,
				attribute.String("flow", "loopback_cli"),
				attribute.String("outcome", "deny"),
			)
		case "exchange_store_error", "exchange_identity_error", "exchange_issue_error":
			s.instruments.AuthDecisions.Add(ctx, 1,
				attribute.String("flow", "loopback_cli"),
				attribute.String("outcome", "error"),
			)
		}
	}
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
	s.logger.LogAttrs(ctx, level, LogEventName, attrs...)
}

// GORMAccountResolver resolves active `(user_id, account_id)` memberships from
// `users`, `memberships`, and `accounts` in `core.Store`.
type GORMAccountResolver struct {
	db *gorm.DB
}

// NewGORMAccountResolver wraps a GORM DB containing `0001_core.sql` tables.
func NewGORMAccountResolver(db *gorm.DB) *GORMAccountResolver {
	return &GORMAccountResolver{db: db}
}

// ResolveActiveMembership checks that userID is active and holds a membership
// in accountID, returning the populated AccountIdentity.
func (r *GORMAccountResolver) ResolveActiveMembership(
	ctx context.Context,
	userID, accountID string,
) (authweb.AccountIdentity, bool, error) {
	if r == nil || r.db == nil {
		return authweb.AccountIdentity{}, false, nil
	}
	userID = strings.TrimSpace(userID)
	accountID = strings.TrimSpace(accountID)
	if userID == "" || accountID == "" {
		return authweb.AccountIdentity{}, false, nil
	}

	var (
		ident authweb.AccountIdentity
		found bool
	)

	err := r.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		var user corestore.User
		if err := tx.Table("users").Where("id = ?", userID).First(&user).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return nil
			}
			return err
		}
		if !strings.EqualFold(strings.TrimSpace(user.Status), "active") {
			return nil
		}

		if tx.Dialector != nil && strings.EqualFold(tx.Dialector.Name(), string(corestore.DialectPostgres)) {
			if err := tx.Exec("SELECT set_config('app.account_id', ?, true)", accountID).Error; err != nil {
				return err
			}
		}

		var membership corestore.Membership
		if err := tx.Table("memberships").
			Where("account_id = ? AND user_id = ?", accountID, userID).
			First(&membership).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return nil
			}
			return err
		}

		var account corestore.Account
		if err := tx.Table("accounts").Where("id = ?", accountID).First(&account).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return nil
			}
			return err
		}

		displayName := ""
		if user.DisplayName != nil {
			displayName = strings.TrimSpace(*user.DisplayName)
		}
		ident = authweb.AccountIdentity{
			MembershipID: strings.TrimSpace(membership.ID),
			AccountID:    strings.TrimSpace(account.ID),
			AccountSlug:  strings.TrimSpace(account.Slug),
			UserID:       strings.TrimSpace(user.ID),
			Email:        strings.TrimSpace(user.Email),
			DisplayName:  displayName,
		}
		found = true
		return nil
	})
	if err != nil {
		return authweb.AccountIdentity{}, false, err
	}
	return ident, found, nil
}

// FieldErrorPointer extracts the JSON pointer from a validation error if present.
func FieldErrorPointer(err error) (*httpx.FieldError, bool) {
	var fe *httpx.FieldError
	if errors.As(err, &fe) {
		return fe, true
	}
	return nil, false
}
