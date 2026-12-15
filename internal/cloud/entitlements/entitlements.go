// Package entitlements resolves account subscription plans merged with
// operator overrides and enforces create-time resource limits for bots,
// companion computers, always-on companions, routines, and included cloud
// compute hours.
package entitlements

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"math"
	"net/http"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"go.opentelemetry.io/otel/attribute"
	"gorm.io/gorm"

	"github.com/hugo-ai/hugo/api/gen"
	"github.com/hugo-ai/hugo/internal/httpx"
	"github.com/hugo-ai/hugo/internal/store/bots"
	"github.com/hugo-ai/hugo/internal/store/computers"
	corestore "github.com/hugo-ai/hugo/internal/store/core"
	"github.com/hugo-ai/hugo/internal/store/routines"
	"github.com/hugo-ai/hugo/internal/telemetry"
	"github.com/hugo-ai/hugo/pkg/ports"
)

const (
	// LogEventName is the canonical structured telemetry log event for API-ENTITLEMENTS.
	LogEventName = "api.api_entitlements"

	// DefaultMaxRoutinesPerBot is applied when a plan JSON omits max_routines_per_bot.
	DefaultMaxRoutinesPerBot = 50

	// MaxReasonRunes caps the mandatory audit reason length on override mutations.
	MaxReasonRunes = 1000

	// Canonical entitlement override keys stored in account_entitlement_overrides.
	KeyMaxBots            = "max_bots"
	KeyMaxCompanions      = "max_companions"
	KeyMaxAlwaysOn        = "max_always_on"
	KeyAllowedSizes       = "allowed_sizes"
	KeyAllowedProviders   = "allowed_providers"
	KeyComputerHoursPerMo = "computer_hours_per_mo"
	KeyMaxRoutinesPerBot  = "max_routines_per_bot"
	KeyInferenceCreditUSD = "inference_credit_usd"
	KeyMemberAllocations  = "member_allocations"

	// KeyMemberAllocationPrefix prefixes single-member sub-allocation keys
	// (`member_allocation:<user_id>` or `member_allocation:*`).
	KeyMemberAllocationPrefix = "member_allocation:"

	// Limit error codes returned by Check* methods.
	CodeCompanionLimit     = "companion_limit"
	CodeSizeNotAllowed     = "size_not_allowed"
	CodeProviderNotAllowed = "provider_not_allowed"
	CodeBotLimit           = "bot_limit"
	CodeAlwaysOnLimit      = "always_on_limit"
	CodeRoutineLimit       = "routine_limit"
	CodeComputerHoursLimit = "computer_hours_limit"
	CodeAccountBlocked     = "account_blocked"

	// LimitError scopes distinguishing account-pool vs per-member vs per-bot ceilings.
	ScopeAccount = "account"
	ScopeMember  = "member"
	ScopeBot     = "bot"

	// WildcardMemberUserID selects the org-wide default per-member sub-allocation.
	WildcardMemberUserID = "*"
)

var (
	validSizes     = []string{string(ports.ComputerSizeSmall), string(ports.ComputerSizeStandard), string(ports.ComputerSizeLarge)}
	validProviders = []string{"docker", "e2b", "fly"}
)

// Entitlements holds the resolved resource limits and allowed compute options
// for an account (or a member after organization sub-allocation clamping).
type Entitlements struct {
	MaxBots                        int      `json:"max_bots"`
	MaxCompanions                  int      `json:"max_companions"`
	MaxAlwaysOn                    int      `json:"max_always_on"`
	AllowedSizes                   []string `json:"allowed_sizes"`
	AllowedProviders               []string `json:"allowed_providers"`
	ComputerHoursPerMo             int      `json:"computer_hours_per_mo"`
	MaxRoutinesPerBot              int      `json:"max_routines_per_bot"`
	InferenceCreditUSD             float64  `json:"inference_credit_usd"`
	HugoInferenceEnabled           bool     `json:"hugo_inference_enabled"`
	CloudInferenceModels           []string `json:"cloud_inference_models,omitempty"`
	CloudInferenceModelsConfigured bool     `json:"-"`
}

// MemberAllocation defines a per-member sub-allocation cap within an
// organization's pooled entitlements (for example 2 companions per member out
// of an org pool of 40). UserID may be a member user ULID or "*".
type MemberAllocation struct {
	UserID             string `json:"user_id"`
	MaxCompanions      *int   `json:"max_companions,omitempty"`
	MaxBots            *int   `json:"max_bots,omitempty"`
	MaxAlwaysOn        *int   `json:"max_always_on,omitempty"`
	ComputerHoursPerMo *int   `json:"computer_hours_per_mo,omitempty"`
}

// ResolvedEntitlements contains an account's plan defaults, active overrides,
// parsed member sub-allocations, and merged effective Entitlements.
type ResolvedEntitlements struct {
	AccountID           string
	PlanID              string
	PlanName            string
	PriceMonthlyCents   int64
	Currency            string
	PlanDefaults        Entitlements
	Effective           Entitlements
	Overrides           []computers.EntitlementOverride
	MemberAllocations   []MemberAllocation
	PerMemberLimits     PerMemberLimits
	AggregateTeamLimits AggregateTeamLimits
}

// Usage reports an account's current consumption against its resolved limits.
type Usage struct {
	Bots                   int
	Companions             int
	ManagedCompanions      int
	OwnProviderCompanions  int
	LocalDockerComputers   int
	AlwaysOn               int
	ComputerHoursUsed      float64
	RoutinesMaxPerBot      int
	InferenceCreditUsedUSD float64
}

// LimitError is returned by Check* methods when an operation would exceed an
// account, member sub-allocation, or per-bot entitlement limit or use a
// disallowed computer size or provider.
type LimitError struct {
	Code    string `json:"code"`
	Limit   int    `json:"limit,omitempty"`
	Used    int    `json:"used,omitempty"`
	Upgrade bool   `json:"upgrade,omitempty"`
	Scope   string `json:"scope,omitempty"`
	Detail  string `json:"detail,omitempty"`
}

// Error implements error.
func (e *LimitError) Error() string {
	if e == nil {
		return ""
	}
	if e.Detail != "" {
		return fmt.Sprintf("%s: %s", e.Code, e.Detail)
	}
	if e.Limit > 0 {
		return fmt.Sprintf("%s (limit=%d, used=%d)", e.Code, e.Limit, e.Used)
	}
	return e.Code
}

// HTTPStatus returns HTTP 403 Forbidden (matching Q7 `403 companion_limit`).
func (e *LimitError) HTTPStatus() int {
	return http.StatusForbidden
}

// ToProblem converts e into an RFC 9457 application/problem+json payload.
func (e *LimitError) ToProblem() httpx.Problem {
	detail := e.Detail
	if detail == "" {
		detail = e.Error()
	}
	return httpx.Problem{
		Type:   httpx.DefaultProblemType,
		Title:  http.StatusText(e.HTTPStatus()),
		Status: e.HTTPStatus(),
		Code:   e.Code,
		Detail: detail,
	}
}

// CreateCompanionRequest describes a companion computer creation request to be
// checked before dispatching any provider API call.
type CreateCompanionRequest struct {
	Size                 string
	Provider             string
	Role                 string
	ProviderRef          string
	AlwaysOn             bool
	OwnProvider          bool
	MemberUserID         string
	MemberCompanionsUsed *int
	MemberAlwaysOnUsed   *int
}

// CheckBotRequest optionally scopes a bot creation check to a member's
// organization sub-allocation.
type CheckBotRequest struct {
	MemberUserID   string
	MemberBotsUsed *int
}

// CheckAlwaysOnRequest optionally scopes an always-on check to a computer
// provider or a member's organization sub-allocation.
type CheckAlwaysOnRequest struct {
	Provider           string
	Role               string
	MemberUserID       string
	MemberAlwaysOnUsed *int
}

// CheckComputerHoursRequest evaluates included monthly cloud companion hours
// for a proposed run or provisioning window.
type CheckComputerHoursRequest struct {
	Provider        string
	Role            string
	ProviderRef     string
	OwnProvider     bool
	EstimatedHours  float64
	MemberUserID    string
	MemberHoursUsed *float64
}

// PutOverridesInput carries a validated operator request to update or clear
// per-account entitlement overrides.
type PutOverridesInput struct {
	SetBy             string
	Reason            string
	Overrides         map[string]any
	Clear             []string
	MemberAllocations *[]MemberAllocation
}

// AccountStore looks up tenant account records (specifically `plan_id`) by ID or slug.
type AccountStore interface {
	Get(ctx context.Context, id string) (corestore.Account, error)
	GetBySlug(ctx context.Context, slug string) (corestore.Account, error)
}

// BotCounter counts active (non-deleted) bots for the context account.
type BotCounter interface {
	CountActiveBots(ctx context.Context) (int, error)
}

// RoutineCounter counts routines per bot for the context account.
type RoutineCounter interface {
	CountRoutinesByBot(ctx context.Context, botID string) (int, error)
	MaxRoutinesPerBot(ctx context.Context) (int, error)
}

// MonthlyUsageTotals aggregates included monthly compute seconds and cloud
// inference spend for a single UTC billing period.
type MonthlyUsageTotals struct {
	IncludedComputerSeconds int64
	CloudInferenceMicros    int64
}

// UsageMeterSource reads monthly included compute and cloud inference totals
// for the context account, strictly excluding own-provider (`byok`) and local
// Docker (`local`) compute from included hours.
type UsageMeterSource interface {
	MonthlyUsage(ctx context.Context, periodStart, periodEnd time.Time) (MonthlyUsageTotals, error)
}

// MemberUsageSource optionally resolves a member's current resource counts
// inside an organization when per-member sub-allocations are configured.
type MemberUsageSource interface {
	CountMemberCompanions(ctx context.Context, userID string) (int, error)
	CountMemberBots(ctx context.Context, userID string) (int, error)
	CountMemberAlwaysOn(ctx context.Context, userID string) (int, error)
	MemberComputerHoursUsed(ctx context.Context, userID string, periodStart, periodEnd time.Time) (float64, error)
}

// OverrideAuditEvent describes an operator entitlement override mutation.
type OverrideAuditEvent struct {
	At          time.Time
	AccountID   string
	Actor       string
	UpdatedKeys []string
	ClearedKeys []string
	Reason      string
}

// AuditWriter persists a fail-closed audit row before committing operator
// entitlement override mutations.
type AuditWriter interface {
	RecordOverrideMutation(ctx context.Context, ev OverrideAuditEvent) error
}

// AccountMutationLocker optionally serializes entitlement override mutations
// for an account across replicas (for example via PostgreSQL advisory locks).
type AccountMutationLocker interface {
	WithAccountLock(ctx context.Context, accountID string, fn func(ctx context.Context) error) error
}

// Config configures a Service.
type Config struct {
	Accounts    AccountStore
	Plans       ports.PlanRepo[computers.Plan]
	Overrides   ports.EntitlementOverrideRepo[computers.EntitlementOverride]
	Computers   ports.ComputerRepo[computers.Computer]
	Bots        BotCounter
	Routines    RoutineCounter
	Usage       UsageMeterSource
	MemberUsage MemberUsageSource
	Tx          ports.Tx
	Locker      AccountMutationLocker
	Auditor     AuditWriter
	DB          *gorm.DB
	Clock       ports.Clock
	Logger      *slog.Logger
	Instruments *telemetry.Instruments
}

type accountLockEntry struct {
	mu   sync.Mutex
	refs int
}

type accountLocker struct {
	mu      sync.Mutex
	entries map[string]*accountLockEntry
}

func (l *accountLocker) Lock(accountID string) func() {
	l.mu.Lock()
	if l.entries == nil {
		l.entries = make(map[string]*accountLockEntry)
	}
	entry, ok := l.entries[accountID]
	if !ok {
		entry = &accountLockEntry{}
		l.entries[accountID] = entry
	}
	entry.refs++
	l.mu.Unlock()

	entry.mu.Lock()
	return func() {
		entry.mu.Unlock()
		l.mu.Lock()
		entry.refs--
		if entry.refs == 0 {
			delete(l.entries, accountID)
		}
		l.mu.Unlock()
	}
}

// Service resolves account entitlements, aggregates usage, persists operator
// overrides, and enforces create-time limits.
type Service struct {
	accounts    AccountStore
	plans       ports.PlanRepo[computers.Plan]
	overrides   ports.EntitlementOverrideRepo[computers.EntitlementOverride]
	computers   ports.ComputerRepo[computers.Computer]
	bots        BotCounter
	routines    RoutineCounter
	usage       UsageMeterSource
	memberUsage MemberUsageSource
	tx          ports.Tx
	locker      AccountMutationLocker
	auditor     AuditWriter
	db          *gorm.DB
	clock       ports.Clock
	logger      *slog.Logger
	instruments *telemetry.Instruments
	acctLocks   accountLocker
}

// NewService constructs a Service after validating required store dependencies.
func NewService(cfg Config) (*Service, error) {
	if cfg.Accounts == nil {
		return nil, fmt.Errorf("entitlements: accounts store is required: %w", ports.ErrInvalidInput)
	}
	if cfg.Plans == nil {
		return nil, fmt.Errorf("entitlements: plans repo is required: %w", ports.ErrInvalidInput)
	}
	if cfg.Overrides == nil {
		return nil, fmt.Errorf("entitlements: overrides repo is required: %w", ports.ErrInvalidInput)
	}
	if cfg.Computers == nil {
		return nil, fmt.Errorf("entitlements: computers repo is required: %w", ports.ErrInvalidInput)
	}
	clk := cfg.Clock
	if clk == nil {
		clk = ports.RealClock{}
	}
	logger := cfg.Logger
	if logger == nil {
		logger = slog.New(slog.DiscardHandler)
	}
	return &Service{
		accounts:    cfg.Accounts,
		plans:       cfg.Plans,
		overrides:   cfg.Overrides,
		computers:   cfg.Computers,
		bots:        cfg.Bots,
		routines:    cfg.Routines,
		usage:       cfg.Usage,
		memberUsage: cfg.MemberUsage,
		tx:          cfg.Tx,
		locker:      cfg.Locker,
		auditor:     cfg.Auditor,
		db:          cfg.DB,
		clock:       clk,
		logger:      logger,
		instruments: cfg.Instruments,
	}, nil
}

// Resolve merges the account's plan defaults with all active rows from
// `account_entitlement_overrides`.
func (s *Service) Resolve(ctx context.Context, accountID string) (Entitlements, error) {
	detailed, err := s.ResolveDetailed(ctx, accountID)
	if err != nil {
		return Entitlements{}, err
	}
	return detailed.Effective, nil
}

// ResolveAccountID resolves an account ULID or slug to its canonical account record.
func (s *Service) ResolveAccount(ctx context.Context, idOrSlug string) (corestore.Account, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	key := strings.TrimSpace(idOrSlug)
	if key == "" {
		return corestore.Account{}, fmt.Errorf("entitlements: account_id is required: %w", ports.ErrInvalidInput)
	}
	acct, err := s.accounts.Get(ctx, key)
	if err == nil {
		return acct, nil
	}
	if !errors.Is(err, ports.ErrNotFound) && !errors.Is(err, ports.ErrInvalidInput) {
		return corestore.Account{}, err
	}
	acct, slugErr := s.accounts.GetBySlug(ctx, strings.ToLower(key))
	if slugErr != nil {
		if errors.Is(slugErr, ports.ErrNotFound) || errors.Is(slugErr, ports.ErrInvalidInput) {
			return corestore.Account{}, ports.ErrNotFound
		}
		return corestore.Account{}, slugErr
	}
	return acct, nil
}

// ResolveDetailed resolves plan defaults, overrides, member sub-allocations,
// and merged effective Entitlements for accountID.
func (s *Service) ResolveDetailed(ctx context.Context, accountID string) (ResolvedEntitlements, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return ResolvedEntitlements{}, err
	}
	acct, err := s.ResolveAccount(ctx, accountID)
	if err != nil {
		s.log(ctx, accountID, "", "", "resolve_account_error")
		return ResolvedEntitlements{}, err
	}

	if corestore.IsBlockedPlanID(acct.PlanID) {
		planName := corestore.BlockedPlanName
		if s.plans != nil {
			if plan, pErr := s.plans.Get(ctx, acct.PlanID); pErr == nil && strings.TrimSpace(plan.Name) != "" {
				planName = strings.TrimSpace(plan.Name)
			}
		}
		zero := Entitlements{
			AllowedSizes:                   []string{},
			AllowedProviders:               []string{},
			CloudInferenceModels:           []string{},
			CloudInferenceModelsConfigured: true,
		}
		s.log(ctx, acct.ID, "", "", "resolved_blocked")
		return ResolvedEntitlements{
			AccountID:         acct.ID,
			PlanID:            corestore.BlockedPlanID,
			PlanName:          planName,
			PriceMonthlyCents: 0,
			Currency:          "USD",
			PlanDefaults:      zero,
			Effective:         zero,
		}, nil
	}

	plan, err := s.plans.Get(ctx, acct.PlanID)
	if err != nil {
		s.log(ctx, acct.ID, "", "", "resolve_plan_error")
		return ResolvedEntitlements{}, fmt.Errorf("entitlements: load plan %q: %w", acct.PlanID, err)
	}

	defaults, err := parsePlanEntitlements(plan.Entitlements)
	if err != nil {
		s.log(ctx, acct.ID, "", "", "resolve_plan_invalid")
		return ResolvedEntitlements{}, fmt.Errorf("entitlements: parse plan %q: %w", plan.ID, err)
	}

	acctCtx := ports.WithAccount(ctx, acct.ID)
	overrides, err := s.listAllOverrides(acctCtx)
	if err != nil {
		s.log(ctx, acct.ID, "", "", "resolve_overrides_error")
		return ResolvedEntitlements{}, err
	}

	sort.Slice(overrides, func(i, j int) bool {
		return overrides[i].Key < overrides[j].Key
	})

	effective, allocs, err := applyOverrides(defaults, overrides)
	if err != nil {
		s.log(ctx, acct.ID, "", "", "resolve_overrides_invalid")
		return ResolvedEntitlements{}, err
	}

	priceMonthlyCents, currency := ParsePlanPricing(plan.Entitlements)
	basePM, baseAT := ParsePlanLimitsCR035(plan.Entitlements, defaults)
	effPM, effAT, err := applyCR035Overrides(basePM, baseAT, overrides)
	if err != nil {
		s.log(ctx, acct.ID, "", "", "resolve_cr035_overrides_invalid")
		return ResolvedEntitlements{}, err
	}

	s.log(ctx, acct.ID, "", "", "resolved")
	return ResolvedEntitlements{
		AccountID:           acct.ID,
		PlanID:              plan.ID,
		PlanName:            plan.Name,
		PriceMonthlyCents:   priceMonthlyCents,
		Currency:            currency,
		PlanDefaults:        defaults,
		Effective:           effective,
		Overrides:           overrides,
		MemberAllocations:   allocs,
		PerMemberLimits:     effPM,
		AggregateTeamLimits: effAT,
	}, nil
}

// ResolveForMember computes effective entitlements for a specific organization
// member, applying that member's sub-allocation (or the "*" wildcard default)
// clamped strictly to the account's pooled ceiling.
func (s *Service) ResolveForMember(ctx context.Context, accountID, userID string) (Entitlements, error) {
	detailed, err := s.ResolveDetailed(ctx, accountID)
	if err != nil {
		return Entitlements{}, err
	}
	return clampForMember(detailed.Effective, detailed.MemberAllocations, userID), nil
}

// Usage computes the account's live resource consumption across bots,
// computers, routines, and current UTC monthly compute/inference usage.
func (s *Service) Usage(ctx context.Context, accountID string) (Usage, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return Usage{}, err
	}
	acct, err := s.ResolveAccount(ctx, accountID)
	if err != nil {
		return Usage{}, err
	}
	acctCtx := ports.WithAccount(ctx, acct.ID)

	comps, err := s.listAllComputers(acctCtx)
	if err != nil {
		return Usage{}, err
	}

	var u Usage
	for _, c := range comps {
		if isGoneComputer(c) {
			continue
		}
		if IsLocalDockerComputer(c) {
			u.LocalDockerComputers++
			continue
		}
		if IsOwnProviderComputer(c) {
			u.OwnProviderCompanions++
		} else {
			u.ManagedCompanions++
		}
		u.Companions++
		if c.AlwaysOn {
			u.AlwaysOn++
		}
	}

	if s.bots != nil {
		n, botErr := s.bots.CountActiveBots(acctCtx)
		if botErr != nil {
			return Usage{}, botErr
		}
		u.Bots = n
	}

	if s.routines != nil {
		maxR, rtnErr := s.routines.MaxRoutinesPerBot(acctCtx)
		if rtnErr != nil {
			return Usage{}, rtnErr
		}
		u.RoutinesMaxPerBot = maxR
	}

	if s.usage != nil {
		start, end := currentBillingPeriod(s.clock.Now().UTC())
		totals, meterErr := s.usage.MonthlyUsage(acctCtx, start, end)
		if meterErr != nil {
			return Usage{}, meterErr
		}
		if totals.IncludedComputerSeconds > 0 {
			u.ComputerHoursUsed = roundDecimal(float64(totals.IncludedComputerSeconds)/3600.0, 4)
		}
		if totals.CloudInferenceMicros > 0 {
			u.InferenceCreditUsedUSD = roundDecimal(float64(totals.CloudInferenceMicros)/1_000_000.0, 6)
		}
	}

	return u, nil
}

// GetEntitlements builds the generated OpenAPI `gen.Entitlements` payload
// combining resolved limits, plan defaults, active overrides, member
// sub-allocations, and current usage.
func (s *Service) GetEntitlements(ctx context.Context, accountID string) (gen.Entitlements, error) {
	resolved, err := s.ResolveDetailed(ctx, accountID)
	if err != nil {
		return gen.Entitlements{}, err
	}
	usage, err := s.Usage(ctx, resolved.AccountID)
	if err != nil {
		s.log(ctx, resolved.AccountID, "", "", "usage_error")
		return gen.Entitlements{}, err
	}
	return toGenEntitlements(resolved, usage), nil
}

// PutOverrides validates and persists operator entitlement overrides and
// optional member sub-allocations, recording the mandatory audit reason on
// every row, then returns the updated `gen.Entitlements` payload.
func (s *Service) PutOverrides(ctx context.Context, accountID string, in PutOverridesInput) (gen.Entitlements, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return gen.Entitlements{}, err
	}

	acct, err := s.ResolveAccount(ctx, accountID)
	if err != nil {
		s.log(ctx, accountID, "", "", "put_overrides_account_not_found")
		return gen.Entitlements{}, err
	}

	reason := strings.TrimSpace(in.Reason)
	if reason == "" {
		s.log(ctx, acct.ID, "", "", "put_overrides_missing_reason")
		return gen.Entitlements{}, &httpx.FieldError{Field: "/reason", Message: "reason is required"}
	}
	if utf8.RuneCountInString(reason) > MaxReasonRunes {
		s.log(ctx, acct.ID, "", "", "put_overrides_reason_too_long")
		return gen.Entitlements{}, &httpx.FieldError{
			Field:   "/reason",
			Message: fmt.Sprintf("reason must not exceed %d characters", MaxReasonRunes),
		}
	}

	if len(in.Overrides) == 0 && len(in.Clear) == 0 && in.MemberAllocations == nil {
		s.log(ctx, acct.ID, "", "", "put_overrides_empty")
		return gen.Entitlements{}, &httpx.FieldError{
			Field:   "/overrides",
			Message: "at least one entry in overrides, clear, or member_allocations is required",
		}
	}

	setBy := strings.TrimSpace(in.SetBy)
	if setBy == "" {
		setBy = "operator"
	}

	toDelete := make(map[string]struct{}, len(in.Clear))
	reconcileMemberAllocations := false
	for i, rawKey := range in.Clear {
		key, keyErr := normalizeOverrideKey(rawKey)
		if keyErr != nil {
			return gen.Entitlements{}, &httpx.FieldError{
				Field:   fmt.Sprintf("/clear/%d", i),
				Message: keyErr.Error(),
			}
		}
		if key == KeyMemberAllocations {
			reconcileMemberAllocations = true
		}
		toDelete[key] = struct{}{}
	}

	now := s.clock.Now().UTC()
	toPut := make(map[string]computers.EntitlementOverride, len(in.Overrides)+1)

	for rawKey, rawVal := range in.Overrides {
		key, keyErr := normalizeOverrideKey(rawKey)
		if keyErr != nil {
			return gen.Entitlements{}, &httpx.FieldError{
				Field:   "/overrides/" + rawKey,
				Message: keyErr.Error(),
			}
		}
		if key == KeyMemberAllocations {
			reconcileMemberAllocations = true
		}
		if rawVal == nil {
			toDelete[key] = struct{}{}
			delete(toPut, key)
			continue
		}
		encoded, valErr := validateAndEncodeOverride(key, rawVal)
		if valErr != nil {
			return gen.Entitlements{}, &httpx.FieldError{
				Field:   "/overrides/" + key,
				Message: valErr.Error(),
			}
		}
		delete(toDelete, key)
		toPut[key] = computers.EntitlementOverride{
			AccountID: acct.ID,
			Key:       key,
			Value:     encoded,
			SetBy:     setBy,
			Reason:    reason,
			SetAt:     now,
		}
	}

	if in.MemberAllocations != nil {
		reconcileMemberAllocations = true
		allocs := *in.MemberAllocations
		if len(allocs) == 0 {
			toDelete[KeyMemberAllocations] = struct{}{}
			delete(toPut, KeyMemberAllocations)
		} else {
			encoded, allocErr := validateAndEncodeMemberAllocations(allocs)
			if allocErr != nil {
				return gen.Entitlements{}, &httpx.FieldError{
					Field:   "/member_allocations",
					Message: allocErr.Error(),
				}
			}
			delete(toDelete, KeyMemberAllocations)
			toPut[KeyMemberAllocations] = computers.EntitlementOverride{
				AccountID: acct.ID,
				Key:       KeyMemberAllocations,
				Value:     encoded,
				SetBy:     setBy,
				Reason:    reason,
				SetAt:     now,
			}
		}
	}

	// Serialize per-account override mutations in-process and (when configured)
	// across PostgreSQL replicas so concurrent pool reductions and member
	// sub-allocation increases cannot race past the pool invariant check.
	unlock := s.acctLocks.Lock(acct.ID)
	defer unlock()
	if err := ctx.Err(); err != nil {
		return gen.Entitlements{}, err
	}

	var result gen.Entitlements
	runLocked := func(lockCtx context.Context) error {
		plan, err := s.plans.Get(lockCtx, acct.PlanID)
		if err != nil {
			return fmt.Errorf("entitlements: load plan %q: %w", acct.PlanID, err)
		}
		defaults, err := parsePlanEntitlements(plan.Entitlements)
		if err != nil {
			return err
		}

		// Pre-validate post-mutation state (including reconciling stale
		// `member_allocation:<user_id>` rows) before writing the audit event so
		// invalid requests never leave audit rows behind.
		acctCtx := ports.WithAccount(lockCtx, acct.ID)
		updatedKeys, clearedKeys, err := s.reconcileAndValidateOverrides(
			acctCtx, defaults, toPut, toDelete, reconcileMemberAllocations,
		)
		if err != nil {
			return err
		}

		// Write the hash-chained audit record first (fail-closed, outside the
		// override repository transaction so stores with independent GORM tx
		// context keys never nest transactions or deadlock single-connection pools).
		if s.auditor != nil {
			if auditErr := s.auditor.RecordOverrideMutation(acctCtx, OverrideAuditEvent{
				At:          now,
				AccountID:   acct.ID,
				Actor:       setBy,
				UpdatedKeys: updatedKeys,
				ClearedKeys: clearedKeys,
				Reason:      reason,
			}); auditErr != nil {
				return fmt.Errorf("entitlements: record audit event: %w", auditErr)
			}
		}

		persist := func(txCtx context.Context) error {
			scopedCtx := ports.WithAccount(txCtx, acct.ID)
			// Re-read existing overrides, reconcile stale per-member keys, and
			// re-validate pool invariants atomically inside the transaction.
			txUpdatedKeys, txClearedKeys, txErr := s.reconcileAndValidateOverrides(
				scopedCtx, defaults, toPut, toDelete, reconcileMemberAllocations,
			)
			if txErr != nil {
				return txErr
			}
			for _, k := range txClearedKeys {
				if delErr := s.overrides.Delete(scopedCtx, k); delErr != nil && !errors.Is(delErr, ports.ErrNotFound) {
					return delErr
				}
			}
			for _, k := range txUpdatedKeys {
				if putErr := s.overrides.Put(scopedCtx, toPut[k]); putErr != nil {
					return putErr
				}
			}
			return nil
		}

		if s.tx != nil {
			if err := s.tx.InTx(lockCtx, persist); err != nil {
				return err
			}
		} else {
			if err := persist(lockCtx); err != nil {
				return err
			}
		}

		result, err = s.GetEntitlements(lockCtx, acct.ID)
		return err
	}

	if s.locker != nil {
		err = s.locker.WithAccountLock(ctx, acct.ID, runLocked)
	} else {
		err = runLocked(ctx)
	}
	if err != nil {
		s.log(ctx, acct.ID, "", "", "put_overrides_error")
		return gen.Entitlements{}, err
	}

	s.log(ctx, acct.ID, "", "", "put_overrides_ok")
	return result, nil
}

func (s *Service) reconcileAndValidateOverrides(
	acctCtx context.Context,
	defaults Entitlements,
	toPut map[string]computers.EntitlementOverride,
	baseToDelete map[string]struct{},
	reconcileMemberAllocations bool,
) (updatedKeys []string, clearedKeys []string, err error) {
	existing, err := s.listAllOverrides(acctCtx)
	if err != nil {
		return nil, nil, err
	}

	effectiveDelete := make(map[string]struct{}, len(baseToDelete))
	for k := range baseToDelete {
		effectiveDelete[k] = struct{}{}
	}
	if reconcileMemberAllocations {
		for _, ov := range existing {
			k := strings.TrimSpace(ov.Key)
			if strings.HasPrefix(k, KeyMemberAllocationPrefix) {
				if _, explicitlySet := toPut[k]; !explicitlySet {
					effectiveDelete[k] = struct{}{}
				}
			}
		}
	}

	mergedMap := make(map[string]computers.EntitlementOverride, len(existing)+len(toPut))
	for _, ov := range existing {
		if _, del := effectiveDelete[ov.Key]; del {
			continue
		}
		mergedMap[ov.Key] = ov
	}
	for k, ov := range toPut {
		mergedMap[k] = ov
	}
	mergedList := make([]computers.EntitlementOverride, 0, len(mergedMap))
	for _, ov := range mergedMap {
		mergedList = append(mergedList, ov)
	}
	sort.Slice(mergedList, func(i, j int) bool { return mergedList[i].Key < mergedList[j].Key })

	postLimits, postAllocs, err := applyOverrides(defaults, mergedList)
	if err != nil {
		return nil, nil, &httpx.FieldError{Field: "/overrides", Message: err.Error()}
	}
	if err := validateMemberAllocationsAgainstPool(postAllocs, postLimits); err != nil {
		return nil, nil, err
	}

	updatedKeys = make([]string, 0, len(toPut))
	for k := range toPut {
		updatedKeys = append(updatedKeys, k)
	}
	sort.Strings(updatedKeys)

	clearedKeys = make([]string, 0, len(effectiveDelete))
	for k := range effectiveDelete {
		clearedKeys = append(clearedKeys, k)
	}
	sort.Strings(clearedKeys)

	return updatedKeys, clearedKeys, nil
}

// CheckCreateCompanion enforces provider allowlist, size allowlist, account
// MaxCompanions ceiling (counting managed and own-provider companions while
// excluding local Docker computers), optional per-member sub-allocation, and
// AlwaysOn limits when req.AlwaysOn is true.
func (s *Service) CheckCreateCompanion(ctx context.Context, accountID string, req CreateCompanionRequest) error {
	resolved, err := s.ResolveDetailed(ctx, accountID)
	if err != nil {
		return err
	}
	if corestore.IsBlockedPlanID(resolved.PlanID) {
		s.log(ctx, resolved.AccountID, "", "", CodeAccountBlocked)
		return &LimitError{
			Code:   CodeAccountBlocked,
			Scope:  ScopeAccount,
			Detail: "account is blocked or deactivated",
		}
	}
	limits := resolved.Effective

	if baseProvider := NormalizeProvider(req.Provider); baseProvider != "" {
		if !slices.Contains(limits.AllowedProviders, baseProvider) {
			s.log(ctx, resolved.AccountID, "", "", CodeProviderNotAllowed)
			return &LimitError{
				Code:   CodeProviderNotAllowed,
				Scope:  ScopeAccount,
				Detail: fmt.Sprintf("provider %q is not allowed on plan %q", baseProvider, resolved.PlanID),
			}
		}
	}

	if size := strings.ToLower(strings.TrimSpace(req.Size)); size != "" {
		if !slices.Contains(limits.AllowedSizes, size) {
			s.log(ctx, resolved.AccountID, "", "", CodeSizeNotAllowed)
			return &LimitError{
				Code:   CodeSizeNotAllowed,
				Scope:  ScopeAccount,
				Detail: fmt.Sprintf("size %q is not allowed on plan %q", size, resolved.PlanID),
			}
		}
	}

	// Local Docker computers on the user's own machine are not counted toward
	// cloud companion limits or always-on companion limits (DESIGN.md §9).
	if isLocalDockerSpec(req.Provider, req.Role) {
		s.log(ctx, resolved.AccountID, "", "", "check_companion_local_docker_ok")
		return nil
	}

	usage, err := s.Usage(ctx, resolved.AccountID)
	if err != nil {
		return err
	}
	if usage.Companions >= limits.MaxCompanions {
		s.log(ctx, resolved.AccountID, "", "", CodeCompanionLimit)
		return &LimitError{
			Code:    CodeCompanionLimit,
			Limit:   limits.MaxCompanions,
			Used:    usage.Companions,
			Upgrade: true,
			Scope:   ScopeAccount,
			Detail:  fmt.Sprintf("account companion limit reached (%d/%d)", usage.Companions, limits.MaxCompanions),
		}
	}

	if resolved.AggregateTeamLimits.Enabled && resolved.AggregateTeamLimits.MaxCompanions > 0 && usage.Companions >= resolved.AggregateTeamLimits.MaxCompanions {
		s.log(ctx, resolved.AccountID, "", "", CodeCompanionLimit)
		return &LimitError{
			Code:    CodeCompanionLimit,
			Limit:   resolved.AggregateTeamLimits.MaxCompanions,
			Used:    usage.Companions,
			Upgrade: true,
			Scope:   ScopeAccount,
			Detail:  fmt.Sprintf("aggregate team companion limit reached (%d/%d)", usage.Companions, resolved.AggregateTeamLimits.MaxCompanions),
		}
	}

	if resolved.PerMemberLimits.Enabled && resolved.PerMemberLimits.MaxCompanionsPerMember > 0 && strings.TrimSpace(req.MemberUserID) != "" {
		memberUsed, mErr := s.resolveMemberCount(ctx, resolved.AccountID, req.MemberUserID, req.MemberCompanionsUsed, func(acctCtx context.Context, uid string) (int, error) {
			if s.memberUsage == nil {
				return 0, nil
			}
			return s.memberUsage.CountMemberCompanions(acctCtx, uid)
		})
		if mErr != nil {
			return mErr
		}
		if memberUsed >= resolved.PerMemberLimits.MaxCompanionsPerMember {
			s.log(ctx, resolved.AccountID, "", "", CodeCompanionLimit)
			return &LimitError{
				Code:    CodeCompanionLimit,
				Limit:   resolved.PerMemberLimits.MaxCompanionsPerMember,
				Used:    memberUsed,
				Upgrade: false,
				Scope:   ScopeMember,
				Detail:  fmt.Sprintf("per-member companion limit reached (%d/%d)", memberUsed, resolved.PerMemberLimits.MaxCompanionsPerMember),
			}
		}
	}

	if alloc, ok := findMemberAllocation(resolved.MemberAllocations, req.MemberUserID); ok && alloc.MaxCompanions != nil {
		capVal := min(*alloc.MaxCompanions, limits.MaxCompanions)
		memberUsed, mErr := s.resolveMemberCount(ctx, resolved.AccountID, req.MemberUserID, req.MemberCompanionsUsed, func(acctCtx context.Context, uid string) (int, error) {
			if s.memberUsage == nil {
				return 0, nil
			}
			return s.memberUsage.CountMemberCompanions(acctCtx, uid)
		})
		if mErr != nil {
			return mErr
		}
		if memberUsed >= capVal {
			s.log(ctx, resolved.AccountID, "", "", CodeCompanionLimit)
			return &LimitError{
				Code:    CodeCompanionLimit,
				Limit:   capVal,
				Used:    memberUsed,
				Upgrade: false,
				Scope:   ScopeMember,
				Detail:  fmt.Sprintf("member companion allocation reached (%d/%d)", memberUsed, capVal),
			}
		}
	}

	if req.AlwaysOn {
		if err := s.checkAlwaysOnWithUsage(ctx, resolved, usage, CheckAlwaysOnRequest{
			Provider:           req.Provider,
			Role:               req.Role,
			MemberUserID:       req.MemberUserID,
			MemberAlwaysOnUsed: req.MemberAlwaysOnUsed,
		}); err != nil {
			return err
		}
	}

	s.log(ctx, resolved.AccountID, "", "", "check_companion_ok")
	return nil
}

// CheckCreateBot enforces the account's active MaxBots ceiling and optional
// per-member bot sub-allocation.
func (s *Service) CheckCreateBot(ctx context.Context, accountID string, opts ...CheckBotRequest) error {
	var req CheckBotRequest
	if len(opts) > 0 {
		req = opts[0]
	}
	resolved, err := s.ResolveDetailed(ctx, accountID)
	if err != nil {
		return err
	}
	if corestore.IsBlockedPlanID(resolved.PlanID) {
		s.log(ctx, resolved.AccountID, "", "", CodeAccountBlocked)
		return &LimitError{
			Code:   CodeAccountBlocked,
			Scope:  ScopeAccount,
			Detail: "account is blocked or deactivated",
		}
	}
	limits := resolved.Effective

	acctCtx := ports.WithAccount(ctx, resolved.AccountID)
	used := 0
	if s.bots != nil {
		used, err = s.bots.CountActiveBots(acctCtx)
		if err != nil {
			return err
		}
	}
	if used >= limits.MaxBots {
		s.log(ctx, resolved.AccountID, "", "", CodeBotLimit)
		return &LimitError{
			Code:    CodeBotLimit,
			Limit:   limits.MaxBots,
			Used:    used,
			Upgrade: true,
			Scope:   ScopeAccount,
			Detail:  fmt.Sprintf("account bot limit reached (%d/%d)", used, limits.MaxBots),
		}
	}

	if resolved.AggregateTeamLimits.Enabled && resolved.AggregateTeamLimits.MaxBots > 0 && used >= resolved.AggregateTeamLimits.MaxBots {
		s.log(ctx, resolved.AccountID, "", "", CodeBotLimit)
		return &LimitError{
			Code:    CodeBotLimit,
			Limit:   resolved.AggregateTeamLimits.MaxBots,
			Used:    used,
			Upgrade: true,
			Scope:   ScopeAccount,
			Detail:  fmt.Sprintf("aggregate team bot limit reached (%d/%d)", used, resolved.AggregateTeamLimits.MaxBots),
		}
	}

	if resolved.PerMemberLimits.Enabled && resolved.PerMemberLimits.MaxBotsPerMember > 0 && strings.TrimSpace(req.MemberUserID) != "" {
		memberUsed, mErr := s.resolveMemberCount(ctx, resolved.AccountID, req.MemberUserID, req.MemberBotsUsed, func(scopedCtx context.Context, uid string) (int, error) {
			if s.memberUsage == nil {
				return 0, nil
			}
			return s.memberUsage.CountMemberBots(scopedCtx, uid)
		})
		if mErr != nil {
			return mErr
		}
		if memberUsed >= resolved.PerMemberLimits.MaxBotsPerMember {
			s.log(ctx, resolved.AccountID, "", "", CodeBotLimit)
			return &LimitError{
				Code:    CodeBotLimit,
				Limit:   resolved.PerMemberLimits.MaxBotsPerMember,
				Used:    memberUsed,
				Upgrade: false,
				Scope:   ScopeMember,
				Detail:  fmt.Sprintf("per-member bot limit reached (%d/%d)", memberUsed, resolved.PerMemberLimits.MaxBotsPerMember),
			}
		}
	}

	if alloc, ok := findMemberAllocation(resolved.MemberAllocations, req.MemberUserID); ok && alloc.MaxBots != nil {
		capVal := min(*alloc.MaxBots, limits.MaxBots)
		memberUsed, mErr := s.resolveMemberCount(ctx, resolved.AccountID, req.MemberUserID, req.MemberBotsUsed, func(scopedCtx context.Context, uid string) (int, error) {
			if s.memberUsage == nil {
				return 0, nil
			}
			return s.memberUsage.CountMemberBots(scopedCtx, uid)
		})
		if mErr != nil {
			return mErr
		}
		if memberUsed >= capVal {
			s.log(ctx, resolved.AccountID, "", "", CodeBotLimit)
			return &LimitError{
				Code:    CodeBotLimit,
				Limit:   capVal,
				Used:    memberUsed,
				Upgrade: false,
				Scope:   ScopeMember,
				Detail:  fmt.Sprintf("member bot allocation reached (%d/%d)", memberUsed, capVal),
			}
		}
	}

	s.log(ctx, resolved.AccountID, "", "", "check_bot_ok")
	return nil
}

// CheckAlwaysOn enforces the account's MaxAlwaysOn ceiling for cloud companion
// computers (excluding local Docker computers) and optional per-member
// sub-allocations.
func (s *Service) CheckAlwaysOn(ctx context.Context, accountID string, opts ...CheckAlwaysOnRequest) error {
	var req CheckAlwaysOnRequest
	if len(opts) > 0 {
		req = opts[0]
	}
	resolved, err := s.ResolveDetailed(ctx, accountID)
	if err != nil {
		return err
	}
	if corestore.IsBlockedPlanID(resolved.PlanID) {
		s.log(ctx, resolved.AccountID, "", "", CodeAccountBlocked)
		return &LimitError{
			Code:   CodeAccountBlocked,
			Scope:  ScopeAccount,
			Detail: "account is blocked or deactivated",
		}
	}
	if isLocalDockerSpec(req.Provider, req.Role) {
		s.log(ctx, resolved.AccountID, "", "", "check_always_on_local_docker_ok")
		return nil
	}
	usage, err := s.Usage(ctx, resolved.AccountID)
	if err != nil {
		return err
	}
	if err := s.checkAlwaysOnWithUsage(ctx, resolved, usage, req); err != nil {
		return err
	}
	s.log(ctx, resolved.AccountID, "", "", "check_always_on_ok")
	return nil
}

func (s *Service) checkAlwaysOnWithUsage(ctx context.Context, resolved ResolvedEntitlements, usage Usage, req CheckAlwaysOnRequest) error {
	limits := resolved.Effective
	if usage.AlwaysOn >= limits.MaxAlwaysOn {
		s.log(ctx, resolved.AccountID, "", "", CodeAlwaysOnLimit)
		return &LimitError{
			Code:    CodeAlwaysOnLimit,
			Limit:   limits.MaxAlwaysOn,
			Used:    usage.AlwaysOn,
			Upgrade: true,
			Scope:   ScopeAccount,
			Detail:  fmt.Sprintf("account always-on companion limit reached (%d/%d)", usage.AlwaysOn, limits.MaxAlwaysOn),
		}
	}
	if alloc, ok := findMemberAllocation(resolved.MemberAllocations, req.MemberUserID); ok && alloc.MaxAlwaysOn != nil {
		capVal := min(*alloc.MaxAlwaysOn, limits.MaxAlwaysOn)
		memberUsed, mErr := s.resolveMemberCount(ctx, resolved.AccountID, req.MemberUserID, req.MemberAlwaysOnUsed, func(scopedCtx context.Context, uid string) (int, error) {
			if s.memberUsage == nil {
				return 0, nil
			}
			return s.memberUsage.CountMemberAlwaysOn(scopedCtx, uid)
		})
		if mErr != nil {
			return mErr
		}
		if memberUsed >= capVal {
			s.log(ctx, resolved.AccountID, "", "", CodeAlwaysOnLimit)
			return &LimitError{
				Code:    CodeAlwaysOnLimit,
				Limit:   capVal,
				Used:    memberUsed,
				Upgrade: false,
				Scope:   ScopeMember,
				Detail:  fmt.Sprintf("member always-on allocation reached (%d/%d)", memberUsed, capVal),
			}
		}
	}
	return nil
}

// CheckRoutine enforces the per-bot MaxRoutinesPerBot limit (default 50).
func (s *Service) CheckRoutine(ctx context.Context, accountID, botID string) error {
	trimmedBot := strings.TrimSpace(botID)
	if trimmedBot == "" {
		return fmt.Errorf("entitlements: bot_id is required: %w", ports.ErrInvalidInput)
	}
	resolved, err := s.ResolveDetailed(ctx, accountID)
	if err != nil {
		return err
	}
	if corestore.IsBlockedPlanID(resolved.PlanID) {
		s.log(ctx, resolved.AccountID, trimmedBot, "", CodeAccountBlocked)
		return &LimitError{
			Code:   CodeAccountBlocked,
			Scope:  ScopeAccount,
			Detail: "account is blocked or deactivated",
		}
	}
	limits := resolved.Effective

	acctCtx := ports.WithAccount(ctx, resolved.AccountID)
	used := 0
	if s.routines != nil {
		used, err = s.routines.CountRoutinesByBot(acctCtx, trimmedBot)
		if err != nil {
			return err
		}
	}
	if used >= limits.MaxRoutinesPerBot {
		s.log(ctx, resolved.AccountID, trimmedBot, "", CodeRoutineLimit)
		return &LimitError{
			Code:    CodeRoutineLimit,
			Limit:   limits.MaxRoutinesPerBot,
			Used:    used,
			Upgrade: true,
			Scope:   ScopeBot,
			Detail:  fmt.Sprintf("bot routine limit reached (%d/%d)", used, limits.MaxRoutinesPerBot),
		}
	}

	s.log(ctx, resolved.AccountID, trimmedBot, "", "check_routine_ok")
	return nil
}

// CheckComputerHours enforces the monthly included ComputerHoursPerMo ceiling.
// Own-provider companions and local Docker computers consume zero included
// hours and always pass without deducting from the included allowance.
func (s *Service) CheckComputerHours(ctx context.Context, accountID string, req CheckComputerHoursRequest) error {
	resolved, err := s.ResolveDetailed(ctx, accountID)
	if err != nil {
		return err
	}
	if corestore.IsBlockedPlanID(resolved.PlanID) {
		s.log(ctx, resolved.AccountID, "", "", CodeAccountBlocked)
		return &LimitError{
			Code:   CodeAccountBlocked,
			Scope:  ScopeAccount,
			Detail: "account is blocked or deactivated",
		}
	}
	if !ConsumesIncludedHours(req.Provider, req.Role, req.ProviderRef, req.OwnProvider) {
		s.log(ctx, accountID, "", "", "check_hours_unmetered_ok")
		return nil
	}
	usage, err := s.Usage(ctx, resolved.AccountID)
	if err != nil {
		return err
	}
	est := req.EstimatedHours
	if est < 0 || math.IsNaN(est) || math.IsInf(est, 0) {
		est = 0
	}
	limits := resolved.Effective
	if (est == 0 && usage.ComputerHoursUsed >= float64(limits.ComputerHoursPerMo)) ||
		(est > 0 && usage.ComputerHoursUsed+est > float64(limits.ComputerHoursPerMo)) {
		s.log(ctx, resolved.AccountID, "", "", CodeComputerHoursLimit)
		return &LimitError{
			Code:    CodeComputerHoursLimit,
			Limit:   limits.ComputerHoursPerMo,
			Used:    int(math.Floor(usage.ComputerHoursUsed)),
			Upgrade: true,
			Scope:   ScopeAccount,
			Detail:  fmt.Sprintf("monthly included computer hours exhausted (%.2f/%d h)", usage.ComputerHoursUsed, limits.ComputerHoursPerMo),
		}
	}
	if alloc, ok := findMemberAllocation(resolved.MemberAllocations, req.MemberUserID); ok && alloc.ComputerHoursPerMo != nil {
		capVal := min(*alloc.ComputerHoursPerMo, limits.ComputerHoursPerMo)
		var memberUsed float64
		if req.MemberHoursUsed != nil {
			memberUsed = *req.MemberHoursUsed
		} else if s.memberUsage != nil {
			start, end := currentBillingPeriod(s.clock.Now().UTC())
			memberUsed, err = s.memberUsage.MemberComputerHoursUsed(ports.WithAccount(ctx, resolved.AccountID), req.MemberUserID, start, end)
			if err != nil {
				return err
			}
		}
		if (est == 0 && memberUsed >= float64(capVal)) ||
			(est > 0 && memberUsed+est > float64(capVal)) {
			s.log(ctx, resolved.AccountID, "", "", CodeComputerHoursLimit)
			return &LimitError{
				Code:    CodeComputerHoursLimit,
				Limit:   capVal,
				Used:    int(math.Floor(memberUsed)),
				Upgrade: false,
				Scope:   ScopeMember,
				Detail:  fmt.Sprintf("member computer hours allocation exhausted (%.2f/%d h)", memberUsed, capVal),
			}
		}
	}
	s.log(ctx, resolved.AccountID, "", "", "check_hours_ok")
	return nil
}

// ConsumesIncludedHours reports whether a computer draws from HUGO's monthly
// included ComputerHoursPerMo allowance. Local Docker computers and companions
// running on the account's own provider connection (own:/byok:) return false.
func ConsumesIncludedHours(provider, role, providerRef string, ownProvider bool) bool {
	if ownProvider {
		return false
	}
	if isLocalDockerSpec(provider, role) {
		return false
	}
	if isOwnProviderSpec(provider, role, providerRef) {
		return false
	}
	return true
}

// NormalizeProvider strips any own:/byok: prefix and normalizes provider names
// to lowercase for AllowedProviders comparison.
func NormalizeProvider(provider string) string {
	p := strings.ToLower(strings.TrimSpace(provider))
	p = strings.TrimPrefix(p, "own:")
	p = strings.TrimPrefix(p, "byok:")
	return strings.TrimSpace(p)
}

// IsLocalDockerComputer reports whether c is a local Docker computer on the
// user's own machine (excluded from MaxCompanions, MaxAlwaysOn, and included hours).
func IsLocalDockerComputer(c computers.Computer) bool {
	return isLocalDockerSpec(c.Provider, c.Role)
}

// IsOwnProviderComputer reports whether c runs on the account's own provider
// connection (counts toward MaxCompanions, consumes 0 included hours).
func IsOwnProviderComputer(c computers.Computer) bool {
	var ref string
	if c.ProviderRef != nil {
		ref = *c.ProviderRef
	}
	return isOwnProviderSpec(c.Provider, c.Role, ref)
}

func isLocalDockerSpec(provider, role string) bool {
	p := strings.ToLower(strings.TrimSpace(provider))
	r := strings.ToLower(strings.TrimSpace(role))
	return p == "docker" || r == "host"
}

func isOwnProviderSpec(provider, role, providerRef string) bool {
	p := strings.ToLower(strings.TrimSpace(provider))
	r := strings.ToLower(strings.TrimSpace(role))
	ref := strings.ToLower(strings.TrimSpace(providerRef))
	return strings.HasPrefix(p, "own:") ||
		strings.HasPrefix(p, "byok:") ||
		strings.HasPrefix(ref, "own:") ||
		strings.HasPrefix(ref, "byok:") ||
		r == "own_provider" ||
		r == "byok_companion"
}

func isGoneComputer(c computers.Computer) bool {
	return strings.EqualFold(strings.TrimSpace(c.State), "gone")
}

func (s *Service) listAllComputers(acctCtx context.Context) ([]computers.Computer, error) {
	var all []computers.Computer
	cursor := ""
	for pageNum := 0; pageNum < 1000; pageNum++ {
		page, err := s.computers.List(acctCtx, ports.ListOpts{
			Cursor: cursor,
			Limit:  ports.MaxPageLimit,
		})
		if err != nil {
			return nil, err
		}
		all = append(all, page.Items...)
		if page.NextCursor == "" || len(page.Items) == 0 {
			break
		}
		cursor = page.NextCursor
	}
	return all, nil
}

func (s *Service) listAllOverrides(acctCtx context.Context) ([]computers.EntitlementOverride, error) {
	var all []computers.EntitlementOverride
	cursor := ""
	for pageNum := 0; pageNum < 1000; pageNum++ {
		page, err := s.overrides.List(acctCtx, ports.ListOpts{
			Cursor: cursor,
			Limit:  ports.MaxPageLimit,
		})
		if err != nil {
			return nil, err
		}
		all = append(all, page.Items...)
		if page.NextCursor == "" || len(page.Items) == 0 {
			break
		}
		cursor = page.NextCursor
	}
	return all, nil
}

func (s *Service) resolveMemberCount(
	ctx context.Context,
	accountID string,
	userID string,
	override *int,
	fetch func(acctCtx context.Context, uid string) (int, error),
) (int, error) {
	if override != nil {
		return *override, nil
	}
	return fetch(ports.WithAccount(ctx, accountID), userID)
}

func (s *Service) log(ctx context.Context, accountID, botID, runID, outcome string) {
	if s == nil {
		return
	}
	if s.instruments != nil {
		switch outcome {
		case "check_companion_ok", "check_companion_local_docker_ok",
			"check_bot_ok", "check_always_on_ok", "check_always_on_local_docker_ok",
			"check_routine_ok", "check_hours_ok", "check_hours_unmetered_ok":
			s.instruments.QuotaChecks.Add(ctx, 1,
				attribute.String("limit_kind", "plan_quota"),
				attribute.String("action", "allow"),
			)
		case CodeProviderNotAllowed, CodeSizeNotAllowed, CodeCompanionLimit,
			CodeBotLimit, CodeAlwaysOnLimit, CodeRoutineLimit, CodeComputerHoursLimit:
			s.instruments.QuotaChecks.Add(ctx, 1,
				attribute.String("limit_kind", "plan_quota"),
				attribute.String("action", "hard_stop"),
			)
		}
	}
	if s.logger == nil {
		return
	}
	s.logger.LogAttrs(ctx, slog.LevelInfo, LogEventName,
		slog.String("account_id", strings.TrimSpace(accountID)),
		slog.String("bot_id", strings.TrimSpace(botID)),
		slog.String("run_id", strings.TrimSpace(runID)),
		slog.String("outcome", outcome),
	)
}

// --- Plan & override parsing ---

type planEntitlementsDTO struct {
	MaxBots              int       `json:"max_bots"`
	MaxCompanions        int       `json:"max_companions"`
	MaxAlwaysOn          int       `json:"max_always_on"`
	AllowedSizes         []string  `json:"allowed_sizes"`
	AllowedProviders     []string  `json:"allowed_providers"`
	ComputerHoursPerMo   int       `json:"computer_hours_per_mo"`
	MaxRoutinesPerBot    *int      `json:"max_routines_per_bot"`
	InferenceCreditUSD   float64   `json:"inference_credit_usd"`
	HugoInferenceEnabled *bool     `json:"hugo_inference_enabled"`
	CloudInferenceModels *[]string `json:"cloud_inference_models"`
}

func parsePlanEntitlements(raw computers.JSON) (Entitlements, error) {
	if len(raw) == 0 {
		return Entitlements{}, fmt.Errorf("plan entitlements JSON is empty: %w", ports.ErrInvalidInput)
	}
	var dto planEntitlementsDTO
	if err := json.Unmarshal(raw, &dto); err != nil {
		return Entitlements{}, fmt.Errorf("invalid plan entitlements JSON: %w", ports.ErrInvalidInput)
	}
	if dto.MaxBots < 0 || dto.MaxCompanions < 0 || dto.MaxAlwaysOn < 0 || dto.ComputerHoursPerMo < 0 {
		return Entitlements{}, fmt.Errorf("plan integer limits must be non-negative: %w", ports.ErrInvalidInput)
	}
	if dto.InferenceCreditUSD < 0 || math.IsNaN(dto.InferenceCreditUSD) || math.IsInf(dto.InferenceCreditUSD, 0) {
		return Entitlements{}, fmt.Errorf("plan inference_credit_usd must be a non-negative finite number: %w", ports.ErrInvalidInput)
	}
	maxRoutines := DefaultMaxRoutinesPerBot
	if dto.MaxRoutinesPerBot != nil {
		if *dto.MaxRoutinesPerBot < 0 {
			return Entitlements{}, fmt.Errorf("plan max_routines_per_bot must be non-negative: %w", ports.ErrInvalidInput)
		}
		maxRoutines = *dto.MaxRoutinesPerBot
	}
	sizes, err := validateStringEnumList(dto.AllowedSizes, validSizes, KeyAllowedSizes)
	if err != nil {
		return Entitlements{}, err
	}
	providers, err := validateStringEnumList(dto.AllowedProviders, validProviders, KeyAllowedProviders)
	if err != nil {
		return Entitlements{}, err
	}
	hugoInfEnabled := true
	if dto.HugoInferenceEnabled != nil {
		hugoInfEnabled = *dto.HugoInferenceEnabled
	}
	var cloudModels []string
	cloudModelsConfigured := false
	if dto.CloudInferenceModels != nil {
		cloudModelsConfigured = true
		seen := make(map[string]struct{}, len(*dto.CloudInferenceModels))
		cloudModels = make([]string, 0, len(*dto.CloudInferenceModels))
		for _, m := range *dto.CloudInferenceModels {
			trimmed := strings.TrimSpace(m)
			if trimmed == "" {
				continue
			}
			key := strings.ToLower(trimmed)
			if _, ok := seen[key]; ok {
				continue
			}
			seen[key] = struct{}{}
			cloudModels = append(cloudModels, trimmed)
		}
	}
	return Entitlements{
		MaxBots:                        dto.MaxBots,
		MaxCompanions:                  dto.MaxCompanions,
		MaxAlwaysOn:                    dto.MaxAlwaysOn,
		AllowedSizes:                   sizes,
		AllowedProviders:               providers,
		ComputerHoursPerMo:             dto.ComputerHoursPerMo,
		MaxRoutinesPerBot:              maxRoutines,
		InferenceCreditUSD:             dto.InferenceCreditUSD,
		HugoInferenceEnabled:           hugoInfEnabled,
		CloudInferenceModels:           cloudModels,
		CloudInferenceModelsConfigured: cloudModelsConfigured,
	}, nil
}

func applyOverrides(defaults Entitlements, overrides []computers.EntitlementOverride) (Entitlements, []MemberAllocation, error) {
	eff := Entitlements{
		MaxBots:                        defaults.MaxBots,
		MaxCompanions:                  defaults.MaxCompanions,
		MaxAlwaysOn:                    defaults.MaxAlwaysOn,
		AllowedSizes:                   slices.Clone(defaults.AllowedSizes),
		AllowedProviders:               slices.Clone(defaults.AllowedProviders),
		ComputerHoursPerMo:             defaults.ComputerHoursPerMo,
		MaxRoutinesPerBot:              defaults.MaxRoutinesPerBot,
		InferenceCreditUSD:             defaults.InferenceCreditUSD,
		HugoInferenceEnabled:           defaults.HugoInferenceEnabled,
		CloudInferenceModels:           slices.Clone(defaults.CloudInferenceModels),
		CloudInferenceModelsConfigured: defaults.CloudInferenceModelsConfigured,
	}
	allocMap := make(map[string]MemberAllocation)
	var singleMemberOverrides []computers.EntitlementOverride

	for _, ov := range overrides {
		key := strings.TrimSpace(ov.Key)
		if strings.HasPrefix(key, KeyMemberAllocationPrefix) {
			singleMemberOverrides = append(singleMemberOverrides, ov)
			continue
		}
		switch key {
		case KeyMaxBots:
			v, err := decodeNonNegativeInt(ov.Value, key)
			if err != nil {
				return Entitlements{}, nil, err
			}
			eff.MaxBots = v
		case KeyMaxCompanions:
			v, err := decodeNonNegativeInt(ov.Value, key)
			if err != nil {
				return Entitlements{}, nil, err
			}
			eff.MaxCompanions = v
		case KeyMaxAlwaysOn:
			v, err := decodeNonNegativeInt(ov.Value, key)
			if err != nil {
				return Entitlements{}, nil, err
			}
			eff.MaxAlwaysOn = v
		case KeyComputerHoursPerMo:
			v, err := decodeNonNegativeInt(ov.Value, key)
			if err != nil {
				return Entitlements{}, nil, err
			}
			eff.ComputerHoursPerMo = v
		case KeyMaxRoutinesPerBot:
			v, err := decodeNonNegativeInt(ov.Value, key)
			if err != nil {
				return Entitlements{}, nil, err
			}
			eff.MaxRoutinesPerBot = v
		case KeyInferenceCreditUSD:
			v, err := decodeNonNegativeFloat(ov.Value, key)
			if err != nil {
				return Entitlements{}, nil, err
			}
			eff.InferenceCreditUSD = v
		case KeyAllowedSizes:
			v, err := decodeEnumList(ov.Value, validSizes, key)
			if err != nil {
				return Entitlements{}, nil, err
			}
			eff.AllowedSizes = v
		case KeyAllowedProviders:
			v, err := decodeEnumList(ov.Value, validProviders, key)
			if err != nil {
				return Entitlements{}, nil, err
			}
			eff.AllowedProviders = v
		case KeyMemberAllocations:
			list, err := decodeMemberAllocations(ov.Value)
			if err != nil {
				return Entitlements{}, nil, err
			}
			for _, item := range list {
				allocMap[item.UserID] = item
			}
		case KeyPerMemberLimits:
			if _, err := decodePerMemberLimits(ov.Value); err != nil {
				return Entitlements{}, nil, err
			}
		case KeyAggregateTeamLimits:
			if _, err := decodeAggregateTeamLimits(ov.Value); err != nil {
				return Entitlements{}, nil, err
			}
		default:
			return Entitlements{}, nil, fmt.Errorf("unknown entitlement override key %q: %w", key, ports.ErrInvalidInput)
		}
	}

	// Single-member keys (`member_allocation:<user_id>`) overlay the bulk map.
	for _, ov := range singleMemberOverrides {
		uid := strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(ov.Key), KeyMemberAllocationPrefix))
		if uid == "" {
			return Entitlements{}, nil, fmt.Errorf("empty user_id in override key %q: %w", ov.Key, ports.ErrInvalidInput)
		}
		item, err := decodeSingleMemberAllocation(uid, ov.Value)
		if err != nil {
			return Entitlements{}, nil, err
		}
		allocMap[item.UserID] = item
	}

	allocs := make([]MemberAllocation, 0, len(allocMap))
	for _, item := range allocMap {
		allocs = append(allocs, item)
	}
	sort.Slice(allocs, func(i, j int) bool {
		return allocs[i].UserID < allocs[j].UserID
	})

	return eff, allocs, nil
}

func normalizeOverrideKey(raw string) (string, error) {
	key := strings.TrimSpace(raw)
	if key == "" {
		return "", errors.New("override key must not be empty")
	}
	if strings.HasPrefix(key, KeyMemberAllocationPrefix) {
		uid := strings.TrimSpace(strings.TrimPrefix(key, KeyMemberAllocationPrefix))
		if uid == "" {
			return "", errors.New("member_allocation key requires a non-empty user_id or '*'")
		}
		return KeyMemberAllocationPrefix + uid, nil
	}
	switch key {
	case KeyMaxBots, KeyMaxCompanions, KeyMaxAlwaysOn, KeyAllowedSizes,
		KeyAllowedProviders, KeyComputerHoursPerMo, KeyMaxRoutinesPerBot,
		KeyInferenceCreditUSD, KeyMemberAllocations, KeyPerMemberLimits, KeyAggregateTeamLimits:
		return key, nil
	default:
		return "", fmt.Errorf("unknown entitlement override key %q", key)
	}
}

func validateAndEncodeOverride(key string, val any) (computers.JSON, error) {
	raw, err := json.Marshal(val)
	if err != nil {
		return nil, fmt.Errorf("marshal value for %q: %w", key, err)
	}
	switch {
	case key == KeyMaxBots || key == KeyMaxCompanions || key == KeyMaxAlwaysOn ||
		key == KeyComputerHoursPerMo || key == KeyMaxRoutinesPerBot:
		v, decErr := decodeNonNegativeInt(raw, key)
		if decErr != nil {
			return nil, decErr
		}
		out, _ := json.Marshal(v)
		return computers.JSON(out), nil
	case key == KeyInferenceCreditUSD:
		v, decErr := decodeNonNegativeFloat(raw, key)
		if decErr != nil {
			return nil, decErr
		}
		out, _ := json.Marshal(v)
		return computers.JSON(out), nil
	case key == KeyAllowedSizes:
		v, decErr := decodeEnumList(raw, validSizes, key)
		if decErr != nil {
			return nil, decErr
		}
		out, _ := json.Marshal(v)
		return computers.JSON(out), nil
	case key == KeyAllowedProviders:
		v, decErr := decodeEnumList(raw, validProviders, key)
		if decErr != nil {
			return nil, decErr
		}
		out, _ := json.Marshal(v)
		return computers.JSON(out), nil
	case key == KeyMemberAllocations:
		list, decErr := decodeMemberAllocations(raw)
		if decErr != nil {
			return nil, decErr
		}
		return validateAndEncodeMemberAllocations(list)
	case key == KeyPerMemberLimits:
		pm, decErr := decodePerMemberLimits(raw)
		if decErr != nil {
			return nil, decErr
		}
		out, _ := json.Marshal(pm)
		return computers.JSON(out), nil
	case key == KeyAggregateTeamLimits:
		at, decErr := decodeAggregateTeamLimits(raw)
		if decErr != nil {
			return nil, decErr
		}
		out, _ := json.Marshal(at)
		return computers.JSON(out), nil
	case strings.HasPrefix(key, KeyMemberAllocationPrefix):
		uid := strings.TrimPrefix(key, KeyMemberAllocationPrefix)
		item, decErr := decodeSingleMemberAllocation(uid, raw)
		if decErr != nil {
			return nil, decErr
		}
		out, _ := json.Marshal(item)
		return computers.JSON(out), nil
	default:
		return nil, fmt.Errorf("unknown entitlement override key %q", key)
	}
}

func validateAndEncodeMemberAllocations(allocs []MemberAllocation) (computers.JSON, error) {
	seen := make(map[string]struct{}, len(allocs))
	cleaned := make([]MemberAllocation, 0, len(allocs))
	for _, a := range allocs {
		uid := strings.TrimSpace(a.UserID)
		if uid == "" {
			return nil, errors.New("member allocation user_id is required")
		}
		if _, dup := seen[uid]; dup {
			return nil, fmt.Errorf("duplicate member allocation for user_id %q", uid)
		}
		if err := validateMemberAllocationFields(a); err != nil {
			return nil, err
		}
		seen[uid] = struct{}{}
		a.UserID = uid
		cleaned = append(cleaned, a)
	}
	sort.Slice(cleaned, func(i, j int) bool { return cleaned[i].UserID < cleaned[j].UserID })
	raw, err := json.Marshal(cleaned)
	if err != nil {
		return nil, err
	}
	return computers.JSON(raw), nil
}

func validateMemberAllocationFields(a MemberAllocation) error {
	if a.MaxCompanions != nil && *a.MaxCompanions < 0 {
		return fmt.Errorf("member %q max_companions must be non-negative", a.UserID)
	}
	if a.MaxBots != nil && *a.MaxBots < 0 {
		return fmt.Errorf("member %q max_bots must be non-negative", a.UserID)
	}
	if a.MaxAlwaysOn != nil && *a.MaxAlwaysOn < 0 {
		return fmt.Errorf("member %q max_always_on must be non-negative", a.UserID)
	}
	if a.ComputerHoursPerMo != nil && *a.ComputerHoursPerMo < 0 {
		return fmt.Errorf("member %q computer_hours_per_mo must be non-negative", a.UserID)
	}
	return nil
}

func validateMemberAllocationsAgainstPool(allocs []MemberAllocation, pool Entitlements) error {
	for _, a := range allocs {
		if a.MaxCompanions != nil && *a.MaxCompanions > pool.MaxCompanions {
			return &httpx.FieldError{
				Field:   "/member_allocations",
				Message: fmt.Sprintf("member %q max_companions (%d) exceeds account pool (%d)", a.UserID, *a.MaxCompanions, pool.MaxCompanions),
			}
		}
		if a.MaxBots != nil && *a.MaxBots > pool.MaxBots {
			return &httpx.FieldError{
				Field:   "/member_allocations",
				Message: fmt.Sprintf("member %q max_bots (%d) exceeds account pool (%d)", a.UserID, *a.MaxBots, pool.MaxBots),
			}
		}
		if a.MaxAlwaysOn != nil && *a.MaxAlwaysOn > pool.MaxAlwaysOn {
			return &httpx.FieldError{
				Field:   "/member_allocations",
				Message: fmt.Sprintf("member %q max_always_on (%d) exceeds account pool (%d)", a.UserID, *a.MaxAlwaysOn, pool.MaxAlwaysOn),
			}
		}
		if a.ComputerHoursPerMo != nil && *a.ComputerHoursPerMo > pool.ComputerHoursPerMo {
			return &httpx.FieldError{
				Field:   "/member_allocations",
				Message: fmt.Sprintf("member %q computer_hours_per_mo (%d) exceeds account pool (%d)", a.UserID, *a.ComputerHoursPerMo, pool.ComputerHoursPerMo),
			}
		}
	}
	return nil
}

func decodeNonNegativeInt(raw []byte, key string) (int, error) {
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()
	var val any
	if err := dec.Decode(&val); err != nil {
		return 0, fmt.Errorf("%s must be a non-negative integer: %w", key, ports.ErrInvalidInput)
	}
	num, ok := val.(json.Number)
	if !ok {
		return 0, fmt.Errorf("%s must be a non-negative integer: %w", key, ports.ErrInvalidInput)
	}
	if i, err := num.Int64(); err == nil {
		if i < 0 || i > math.MaxInt32 {
			return 0, fmt.Errorf("%s must be a non-negative integer: %w", key, ports.ErrInvalidInput)
		}
		return int(i), nil
	}
	f, err := num.Float64()
	if err != nil || math.IsNaN(f) || math.IsInf(f, 0) || f < 0 || f > math.MaxInt32 || math.Trunc(f) != f {
		return 0, fmt.Errorf("%s must be a non-negative integer: %w", key, ports.ErrInvalidInput)
	}
	return int(f), nil
}

func decodeNonNegativeFloat(raw []byte, key string) (float64, error) {
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()
	var val any
	if err := dec.Decode(&val); err != nil {
		return 0, fmt.Errorf("%s must be a non-negative number: %w", key, ports.ErrInvalidInput)
	}
	num, ok := val.(json.Number)
	if !ok {
		return 0, fmt.Errorf("%s must be a non-negative number: %w", key, ports.ErrInvalidInput)
	}
	f, err := num.Float64()
	if err != nil || math.IsNaN(f) || math.IsInf(f, 0) || f < 0 {
		return 0, fmt.Errorf("%s must be a non-negative finite number: %w", key, ports.ErrInvalidInput)
	}
	return f, nil
}

func decodeEnumList(raw []byte, allowed []string, key string) ([]string, error) {
	var list []string
	if err := json.Unmarshal(raw, &list); err != nil {
		return nil, fmt.Errorf("%s must be an array of strings: %w", key, ports.ErrInvalidInput)
	}
	return validateStringEnumList(list, allowed, key)
}

func validateStringEnumList(list []string, allowed []string, key string) ([]string, error) {
	seen := make(map[string]struct{}, len(list))
	out := make([]string, 0, len(list))
	for _, rawItem := range list {
		item := strings.ToLower(strings.TrimSpace(rawItem))
		if !slices.Contains(allowed, item) {
			return nil, fmt.Errorf("%s contains unsupported value %q: %w", key, rawItem, ports.ErrInvalidInput)
		}
		if _, dup := seen[item]; dup {
			continue
		}
		seen[item] = struct{}{}
		out = append(out, item)
	}
	return out, nil
}

func decodeMemberAllocations(raw []byte) ([]MemberAllocation, error) {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 {
		return nil, fmt.Errorf("member_allocations cannot be empty: %w", ports.ErrInvalidInput)
	}
	if trimmed[0] == '[' {
		var list []MemberAllocation
		if err := json.Unmarshal(trimmed, &list); err != nil {
			return nil, fmt.Errorf("member_allocations must be an array of MemberAllocation objects: %w", ports.ErrInvalidInput)
		}
		for i := range list {
			list[i].UserID = strings.TrimSpace(list[i].UserID)
			if list[i].UserID == "" {
				return nil, fmt.Errorf("member_allocations[%d].user_id is required: %w", i, ports.ErrInvalidInput)
			}
			if err := validateMemberAllocationFields(list[i]); err != nil {
				return nil, fmt.Errorf("%v: %w", err, ports.ErrInvalidInput)
			}
		}
		return list, nil
	}
	if trimmed[0] == '{' {
		var byUser map[string]MemberAllocation
		if err := json.Unmarshal(trimmed, &byUser); err != nil {
			return nil, fmt.Errorf("member_allocations map is invalid: %w", ports.ErrInvalidInput)
		}
		list := make([]MemberAllocation, 0, len(byUser))
		for uid, item := range byUser {
			uid = strings.TrimSpace(uid)
			if uid == "" {
				return nil, fmt.Errorf("member_allocations map contains empty user_id: %w", ports.ErrInvalidInput)
			}
			item.UserID = uid
			if err := validateMemberAllocationFields(item); err != nil {
				return nil, fmt.Errorf("%v: %w", err, ports.ErrInvalidInput)
			}
			list = append(list, item)
		}
		sort.Slice(list, func(i, j int) bool { return list[i].UserID < list[j].UserID })
		return list, nil
	}
	return nil, fmt.Errorf("member_allocations must be a JSON array or object: %w", ports.ErrInvalidInput)
}

func decodeSingleMemberAllocation(userID string, raw []byte) (MemberAllocation, error) {
	var item MemberAllocation
	if err := json.Unmarshal(raw, &item); err != nil {
		return MemberAllocation{}, fmt.Errorf("member_allocation:%s must be a JSON object: %w", userID, ports.ErrInvalidInput)
	}
	item.UserID = userID
	if err := validateMemberAllocationFields(item); err != nil {
		return MemberAllocation{}, fmt.Errorf("%v: %w", err, ports.ErrInvalidInput)
	}
	return item, nil
}

func findMemberAllocation(allocs []MemberAllocation, userID string) (MemberAllocation, bool) {
	uid := strings.TrimSpace(userID)
	if uid == "" {
		return MemberAllocation{}, false
	}
	var wildcard *MemberAllocation
	for i := range allocs {
		if allocs[i].UserID == uid {
			return allocs[i], true
		}
		if allocs[i].UserID == WildcardMemberUserID {
			a := allocs[i]
			wildcard = &a
		}
	}
	if wildcard != nil {
		return *wildcard, true
	}
	return MemberAllocation{}, false
}

func clampForMember(pool Entitlements, allocs []MemberAllocation, userID string) Entitlements {
	out := Entitlements{
		MaxBots:                        pool.MaxBots,
		MaxCompanions:                  pool.MaxCompanions,
		MaxAlwaysOn:                    pool.MaxAlwaysOn,
		AllowedSizes:                   slices.Clone(pool.AllowedSizes),
		AllowedProviders:               slices.Clone(pool.AllowedProviders),
		ComputerHoursPerMo:             pool.ComputerHoursPerMo,
		MaxRoutinesPerBot:              pool.MaxRoutinesPerBot,
		InferenceCreditUSD:             pool.InferenceCreditUSD,
		HugoInferenceEnabled:           pool.HugoInferenceEnabled,
		CloudInferenceModels:           slices.Clone(pool.CloudInferenceModels),
		CloudInferenceModelsConfigured: pool.CloudInferenceModelsConfigured,
	}
	alloc, ok := findMemberAllocation(allocs, userID)
	if !ok {
		return out
	}
	if alloc.MaxCompanions != nil && *alloc.MaxCompanions < out.MaxCompanions {
		out.MaxCompanions = *alloc.MaxCompanions
	}
	if alloc.MaxBots != nil && *alloc.MaxBots < out.MaxBots {
		out.MaxBots = *alloc.MaxBots
	}
	if alloc.MaxAlwaysOn != nil && *alloc.MaxAlwaysOn < out.MaxAlwaysOn {
		out.MaxAlwaysOn = *alloc.MaxAlwaysOn
	}
	if alloc.ComputerHoursPerMo != nil && *alloc.ComputerHoursPerMo < out.ComputerHoursPerMo {
		out.ComputerHoursPerMo = *alloc.ComputerHoursPerMo
	}
	return out
}

func currentBillingPeriod(now time.Time) (time.Time, time.Time) {
	utc := now.UTC()
	start := time.Date(utc.Year(), utc.Month(), 1, 0, 0, 0, 0, time.UTC)
	end := start.AddDate(0, 1, 0)
	return start, end
}

func roundDecimal(v float64, places int) float64 {
	factor := math.Pow(10, float64(places))
	return math.Round(v*factor) / factor
}

// --- OpenAPI DTO conversion ---

func toGenEntitlementLimits(e Entitlements) gen.EntitlementLimits {
	sizes := make([]gen.EntitlementLimitsAllowedSizes, 0, len(e.AllowedSizes))
	for _, sz := range e.AllowedSizes {
		sizes = append(sizes, gen.EntitlementLimitsAllowedSizes(sz))
	}
	providers := make([]gen.EntitlementLimitsAllowedProviders, 0, len(e.AllowedProviders))
	for _, p := range e.AllowedProviders {
		providers = append(providers, gen.EntitlementLimitsAllowedProviders(p))
	}
	return gen.EntitlementLimits{
		MaxBots:            e.MaxBots,
		MaxCompanions:      e.MaxCompanions,
		MaxAlwaysOn:        e.MaxAlwaysOn,
		AllowedSizes:       sizes,
		AllowedProviders:   providers,
		ComputerHoursPerMo: e.ComputerHoursPerMo,
		MaxRoutinesPerBot:  e.MaxRoutinesPerBot,
		InferenceCreditUsd: e.InferenceCreditUSD,
	}
}

func toGenEntitlements(resolved ResolvedEntitlements, usage Usage) gen.Entitlements {
	ovEntries := make([]gen.EntitlementOverrideEntry, 0, len(resolved.Overrides))
	for _, ov := range resolved.Overrides {
		var val any
		_ = json.Unmarshal(ov.Value, &val)
		ovEntries = append(ovEntries, gen.EntitlementOverrideEntry{
			Key:    ov.Key,
			Value:  val,
			SetBy:  ov.SetBy,
			Reason: ov.Reason,
			SetAt:  ov.SetAt.UTC(),
		})
	}
	allocEntries := make([]gen.MemberAllocation, 0, len(resolved.MemberAllocations))
	for _, a := range resolved.MemberAllocations {
		allocEntries = append(allocEntries, gen.MemberAllocation{
			UserId:             a.UserID,
			MaxCompanions:      cloneIntPtr(a.MaxCompanions),
			MaxBots:            cloneIntPtr(a.MaxBots),
			MaxAlwaysOn:        cloneIntPtr(a.MaxAlwaysOn),
			ComputerHoursPerMo: cloneIntPtr(a.ComputerHoursPerMo),
		})
	}
	priceMonthly := resolved.PriceMonthlyCents
	currency := resolved.Currency
	if strings.TrimSpace(currency) == "" {
		currency = "usd"
	}
	return gen.Entitlements{
		AccountId:         resolved.AccountID,
		PlanId:            resolved.PlanID,
		PlanName:          resolved.PlanName,
		PriceMonthlyCents: &priceMonthly,
		Currency:          &currency,
		Limits:            toGenEntitlementLimits(resolved.Effective),
		PlanDefaults:      toGenEntitlementLimits(resolved.PlanDefaults),
		Usage: gen.EntitlementUsage{
			Bots:                   usage.Bots,
			Companions:             usage.Companions,
			ManagedCompanions:      usage.ManagedCompanions,
			OwnProviderCompanions:  usage.OwnProviderCompanions,
			LocalDockerComputers:   usage.LocalDockerComputers,
			AlwaysOn:               usage.AlwaysOn,
			ComputerHoursUsed:      usage.ComputerHoursUsed,
			RoutinesMaxPerBot:      usage.RoutinesMaxPerBot,
			InferenceCreditUsedUsd: usage.InferenceCreditUsedUSD,
		},
		Overrides:           ovEntries,
		MemberAllocations:   allocEntries,
		PerMemberLimits:     toGenPerMemberLimits(resolved.PerMemberLimits),
		AggregateTeamLimits: toGenAggregateTeamLimits(resolved.AggregateTeamLimits),
	}
}

func cloneIntPtr(p *int) *int {
	if p == nil {
		return nil
	}
	v := *p
	return &v
}

// --- Port & GORM store adapters ---

// BotRepoCounter adapts a tenant-scoped ports.Repo[bots.Bot] to BotCounter.
type BotRepoCounter struct {
	Repo ports.Repo[bots.Bot]
}

// CountActiveBots counts non-deleted bots in the context account.
func (c BotRepoCounter) CountActiveBots(ctx context.Context) (int, error) {
	if c.Repo == nil {
		return 0, nil
	}
	count := 0
	cursor := ""
	for pageNum := 0; pageNum < 1000; pageNum++ {
		page, err := c.Repo.List(ctx, ports.ListOpts{Cursor: cursor, Limit: ports.MaxPageLimit})
		if err != nil {
			return 0, err
		}
		for _, b := range page.Items {
			if b.DeletedAt == nil {
				count++
			}
		}
		if page.NextCursor == "" || len(page.Items) == 0 {
			break
		}
		cursor = page.NextCursor
	}
	return count, nil
}

// RoutineRepoCounter adapts a tenant-scoped ports.Repo[routines.Routine] to RoutineCounter.
type RoutineRepoCounter struct {
	Repo ports.Repo[routines.Routine]
}

// CountRoutinesByBot returns the number of routines attached to botID in the context account.
func (c RoutineRepoCounter) CountRoutinesByBot(ctx context.Context, botID string) (int, error) {
	if c.Repo == nil {
		return 0, nil
	}
	count := 0
	cursor := ""
	for pageNum := 0; pageNum < 1000; pageNum++ {
		page, err := c.Repo.List(ctx, ports.ListOpts{
			Cursor: cursor,
			Limit:  ports.MaxPageLimit,
			Filter: map[string]string{"bot_id": botID},
		})
		if err != nil {
			return 0, err
		}
		count += len(page.Items)
		if page.NextCursor == "" || len(page.Items) == 0 {
			break
		}
		cursor = page.NextCursor
	}
	return count, nil
}

// MaxRoutinesPerBot returns the highest number of routines on any single bot in the context account.
func (c RoutineRepoCounter) MaxRoutinesPerBot(ctx context.Context) (int, error) {
	if c.Repo == nil {
		return 0, nil
	}
	counts := make(map[string]int)
	cursor := ""
	for pageNum := 0; pageNum < 1000; pageNum++ {
		page, err := c.Repo.List(ctx, ports.ListOpts{Cursor: cursor, Limit: ports.MaxPageLimit})
		if err != nil {
			return 0, err
		}
		for _, r := range page.Items {
			counts[r.BotID]++
		}
		if page.NextCursor == "" || len(page.Items) == 0 {
			break
		}
		cursor = page.NextCursor
	}
	maxCount := 0
	for _, n := range counts {
		if n > maxCount {
			maxCount = n
		}
	}
	return maxCount, nil
}

// UsageMeterAdapter adapts ports.UsageMeter to UsageMeterSource.
type UsageMeterAdapter struct {
	Meter ports.UsageMeter
}

// MonthlyUsage queries ports.UsageMeter for included cloud compute seconds
// (excluding own-provider BYOK and local Docker) and cloud-billed inference cost.
func (a UsageMeterAdapter) MonthlyUsage(ctx context.Context, periodStart, periodEnd time.Time) (MonthlyUsageTotals, error) {
	if a.Meter == nil {
		return MonthlyUsageTotals{}, nil
	}
	var totals MonthlyUsageTotals
	compSummary, err := a.Meter.Summary(ctx, ports.UsageQuery{
		From:    &periodStart,
		To:      &periodEnd,
		Kind:    ports.UsageKindComputer,
		GroupBy: ports.UsageGroupByHostedBy,
	})
	if err != nil {
		return MonthlyUsageTotals{}, err
	}
	for _, row := range compSummary.Rows {
		hb := ports.HostedBy(strings.ToLower(strings.TrimSpace(row.GroupKey)))
		if hb == "" || hb == ports.HostedByHugoCloud || hb == ports.HostedByPlatformIncluded {
			totals.IncludedComputerSeconds += row.Seconds
		}
	}

	for _, kind := range []ports.UsageKind{
		ports.UsageKindLLM,
		ports.UsageKindRouter,
		ports.UsageKindEmbedding,
		ports.UsageKindMultimodal,
	} {
		infSummary, infErr := a.Meter.Summary(ctx, ports.UsageQuery{
			From:     &periodStart,
			To:       &periodEnd,
			Kind:     kind,
			HostedBy: ports.HostedByHugoCloud,
		})
		if infErr != nil {
			return MonthlyUsageTotals{}, infErr
		}
		totals.CloudInferenceMicros += infSummary.TotalBilledCostMicros
	}
	return totals, nil
}

// GORMUsageQueries implements BotCounter, RoutineCounter, and UsageMeterSource
// directly against a shared *gorm.DB (PostgreSQL or SQLite) without opening
// extra connection pools.
type GORMUsageQueries struct {
	db *gorm.DB
}

// NewGORMUsageQueries wraps db for read-only entitlement usage queries.
func NewGORMUsageQueries(db *gorm.DB) *GORMUsageQueries {
	return &GORMUsageQueries{db: db}
}

// CountActiveBots counts non-deleted bots for the context account.
func (q *GORMUsageQueries) CountActiveBots(ctx context.Context) (int, error) {
	if q == nil || q.db == nil {
		return 0, nil
	}
	acct, err := ports.RequireAccount(ctx)
	if err != nil {
		return 0, err
	}
	var count int64
	if err := q.db.WithContext(ctx).Table("bots").
		Where("account_id = ? AND deleted_at IS NULL", acct).
		Count(&count).Error; err != nil {
		return 0, err
	}
	return int(count), nil
}

// CountRoutinesByBot counts routines for botID within the context account.
func (q *GORMUsageQueries) CountRoutinesByBot(ctx context.Context, botID string) (int, error) {
	if q == nil || q.db == nil {
		return 0, nil
	}
	acct, err := ports.RequireAccount(ctx)
	if err != nil {
		return 0, err
	}
	var count int64
	if err := q.db.WithContext(ctx).Table("routines").
		Where("account_id = ? AND bot_id = ?", acct, botID).
		Count(&count).Error; err != nil {
		return 0, err
	}
	return int(count), nil
}

// MaxRoutinesPerBot returns the maximum routine count on any single bot in the context account.
func (q *GORMUsageQueries) MaxRoutinesPerBot(ctx context.Context) (int, error) {
	if q == nil || q.db == nil {
		return 0, nil
	}
	acct, err := ports.RequireAccount(ctx)
	if err != nil {
		return 0, err
	}
	type row struct {
		Cnt int64 `gorm:"column:cnt"`
	}
	var res row
	err = q.db.WithContext(ctx).Table("routines").
		Select("COUNT(*) AS cnt").
		Where("account_id = ?", acct).
		Group("bot_id").
		Order("cnt DESC").
		Limit(1).
		Scan(&res).Error
	if err != nil {
		return 0, err
	}
	return int(res.Cnt), nil
}

// MonthlyUsage aggregates current-month included computer seconds and
// cloud-billed inference micro-dollars from usage_ledger.
func (q *GORMUsageQueries) MonthlyUsage(ctx context.Context, periodStart, periodEnd time.Time) (MonthlyUsageTotals, error) {
	if q == nil || q.db == nil {
		return MonthlyUsageTotals{}, nil
	}
	acct, err := ports.RequireAccount(ctx)
	if err != nil {
		return MonthlyUsageTotals{}, err
	}

	hasHostedBy := hasTableColumn(ctx, q.db, "usage_ledger", "hosted_by")
	hasBilled := hasTableColumn(ctx, q.db, "usage_ledger", "billed_cost_micros")

	var totals MonthlyUsageTotals
	compQuery := q.db.WithContext(ctx).Table("usage_ledger").
		Select("COALESCE(SUM(COALESCE(seconds, 0)), 0)").
		Where("account_id = ? AND kind = ? AND at >= ? AND at < ?", acct, "computer", periodStart, periodEnd)
	if hasHostedBy {
		compQuery = compQuery.Where("COALESCE(hosted_by, '') IN ('', 'hugo_cloud', 'platform_included')")
	}
	if err := compQuery.Scan(&totals.IncludedComputerSeconds).Error; err != nil {
		return MonthlyUsageTotals{}, err
	}

	costExpr := "COALESCE(SUM(cost_micros), 0)"
	if hasBilled {
		costExpr = "COALESCE(SUM(CASE WHEN billed_cost_micros > 0 THEN billed_cost_micros ELSE cost_micros END), 0)"
	}
	infQuery := q.db.WithContext(ctx).Table("usage_ledger").
		Select(costExpr).
		Where("account_id = ? AND kind IN ('llm', 'router', 'embedding', 'multimodal', 'inference') AND at >= ? AND at < ?", acct, periodStart, periodEnd)
	if hasHostedBy {
		infQuery = infQuery.Where("COALESCE(hosted_by, '') IN ('', 'hugo_cloud')")
	}
	if err := infQuery.Scan(&totals.CloudInferenceMicros).Error; err != nil {
		return MonthlyUsageTotals{}, err
	}
	return totals, nil
}

func hasTableColumn(ctx context.Context, db *gorm.DB, table, column string) bool {
	if db == nil {
		return false
	}
	dialect := ""
	if db.Dialector != nil {
		dialect = strings.ToLower(strings.TrimSpace(db.Dialector.Name()))
	}
	var count int64
	switch {
	case strings.Contains(dialect, "sqlite"):
		// Only called with static internal table names ("usage_ledger").
		query := fmt.Sprintf("SELECT COUNT(*) FROM pragma_table_info(%q) WHERE name = ?", table)
		if err := db.WithContext(ctx).Raw(query, column).Scan(&count).Error; err == nil {
			return count > 0
		}
	case strings.Contains(dialect, "postgres"):
		const pgQuery = `SELECT COUNT(*) FROM information_schema.columns WHERE table_schema = current_schema() AND table_name = ? AND column_name = ?`
		if err := db.WithContext(ctx).Raw(pgQuery, table, column).Scan(&count).Error; err == nil {
			return count > 0
		}
	}
	return db.WithContext(ctx).Migrator().HasColumn(table, column)
}

// WithAccountLock acquires a PostgreSQL transaction-scoped advisory lock for
// accountID so concurrent override mutations across replicas serialize cleanly.
// On SQLite (single-connection pool) it delegates directly to fn, relying on
// Service's in-process per-account mutex.
func (q *GORMUsageQueries) WithAccountLock(ctx context.Context, accountID string, fn func(ctx context.Context) error) error {
	if fn == nil {
		return nil
	}
	if q == nil || q.db == nil || !isPostgresDialect(q.db) {
		return fn(ctx)
	}
	lockKey := advisoryLockKey(accountID)
	return q.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if err := tx.Exec("SELECT pg_advisory_xact_lock(?)", lockKey).Error; err != nil {
			return err
		}
		return fn(ctx)
	})
}

func isPostgresDialect(db *gorm.DB) bool {
	if db == nil || db.Dialector == nil {
		return false
	}
	return strings.Contains(strings.ToLower(strings.TrimSpace(db.Dialector.Name())), "postgres")
}

func advisoryLockKey(accountID string) int64 {
	sum := sha256.Sum256([]byte("hugo:entitlements:overrides:" + strings.TrimSpace(accountID)))
	return int64(binary.BigEndian.Uint64(sum[:8]))
}
