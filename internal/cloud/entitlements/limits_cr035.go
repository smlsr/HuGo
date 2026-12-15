package entitlements

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"net/http"
	"sort"
	"strings"
	"time"

	openapi_types "github.com/oapi-codegen/runtime/types"
	"gorm.io/gorm"

	"github.com/hugo-ai/hugo/api/gen"
	"github.com/hugo-ai/hugo/internal/authz/enforcer"
	"github.com/hugo-ai/hugo/internal/buildinfo"
	"github.com/hugo-ai/hugo/internal/httpx"
	"github.com/hugo-ai/hugo/internal/store/computers"
	corestore "github.com/hugo-ai/hugo/internal/store/core"
	"github.com/hugo-ai/hugo/pkg/ports"
)

const (
	// CR-035 override keys stored in account_entitlement_overrides.
	KeyPerMemberLimits     = "per_member_limits"
	KeyAggregateTeamLimits = "aggregate_team_limits"

	// CR-035 Casbin authz pairs for org limit configuration.
	authzObjBilling = "billing"

	// CR-035 limit error codes for metered usage / team caps.
	CodePerMemberTokenLimit         = "per_member_token_limit"
	CodePerMemberRunsLimit          = "per_member_runs_limit"
	CodePerMemberSpendLimit         = "per_member_spend_limit"
	CodeAggregateTeamTokenLimit     = "aggregate_team_token_limit"
	CodeAggregateTeamSpendLimit     = "aggregate_team_spend_limit"
	CodeAggregateTeamConcurrentRuns = "aggregate_team_concurrent_runs_limit"
	CodeAggregateTeamSeatLimit      = "aggregate_team_seat_limit"
)

// PerMemberLimits holds configurable, toggleable per-member limits (CR-035).
type PerMemberLimits struct {
	Enabled                bool  `json:"enabled"`
	MonthlyTokensLimit     int64 `json:"monthly_tokens_limit"`
	MaxBotsPerMember       int   `json:"max_bots_per_member"`
	MaxCompanionsPerMember int   `json:"max_companions_per_member"`
	MonthlyRunsLimit       int   `json:"monthly_runs_limit"`
	MonthlySpendCentsLimit int64 `json:"monthly_spend_cents_limit"`
}

// AggregateTeamLimits holds configurable, toggleable aggregate org/team limits (CR-035).
type AggregateTeamLimits struct {
	Enabled                bool  `json:"enabled"`
	MonthlyTokensLimit     int64 `json:"monthly_tokens_limit"`
	MaxSeats               int   `json:"max_seats"`
	MaxBots                int   `json:"max_bots"`
	MaxCompanions          int   `json:"max_companions"`
	MaxConcurrentRuns      int   `json:"max_concurrent_runs"`
	MonthlySpendCentsLimit int64 `json:"monthly_spend_cents_limit"`
}

// CheckMeteredUsageRequest describes a proposed metered inference or bot run
// check against enabled Per-Member and Aggregate Team limits (CR-035).
type CheckMeteredUsageRequest struct {
	MemberUserID        string
	EstimatedTokens     int64
	EstimatedSpendCents int64
	MemberTokensUsed    *int64
	MemberRunsUsed      *int
	MemberSpendCents    *int64
	TeamTokensUsed      *int64
	TeamSpendCents      *int64
	TeamConcurrentRuns  *int
}

// ParsePlanPricing extracts monthly price in cents and currency from plans.entitlements.
func ParsePlanPricing(raw computers.JSON) (priceMonthlyCents int64, currency string) {
	currency = "usd"
	if len(bytes.TrimSpace(raw)) == 0 {
		return 0, currency
	}
	var m map[string]any
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()
	if err := dec.Decode(&m); err != nil {
		return 0, currency
	}
	if cur, ok := m["currency"].(string); ok && strings.TrimSpace(cur) != "" {
		currency = strings.ToLower(strings.TrimSpace(cur))
	}
	if v, ok := readJSONInt64(m, "price_monthly_cents"); ok && v >= 0 {
		return v, currency
	}
	if v, ok := readJSONInt64(m, "price_cents"); ok && v >= 0 {
		interval, _ := m["billing_interval"].(string)
		if strings.EqualFold(strings.TrimSpace(interval), "year") {
			return v / 12, currency
		}
		return v, currency
	}
	return 0, currency
}

// ParsePlanLimitsCR035 parses explicit per_member_limits and aggregate_team_limits
// from plans.entitlements, falling back to plan-derived values (with Enabled=false
// when omitted so legacy plan fixtures stay backwards-compatible).
func ParsePlanLimitsCR035(raw computers.JSON, base Entitlements) (PerMemberLimits, AggregateTeamLimits) {
	var m map[string]any
	if len(bytes.TrimSpace(raw)) > 0 {
		dec := json.NewDecoder(bytes.NewReader(raw))
		dec.UseNumber()
		_ = dec.Decode(&m)
	}

	maxSeats := 1
	if v, ok := readJSONInt64(m, "max_seats"); ok && v > 0 {
		maxSeats = int(v)
	}
	monthlyTokens := int64(1_000_000)
	if v, ok := readJSONInt64(m, "monthly_token_limit"); ok && v > 0 {
		monthlyTokens = v
	}
	monthlySpendCents := int64(math.Round(base.InferenceCreditUSD * 100))
	if v, ok := readJSONFloat64(m, "monthly_spend_limit_usd"); ok && v > 0 {
		monthlySpendCents = int64(math.Round(v * 100))
	}

	perMember := PerMemberLimits{
		Enabled:                false,
		MonthlyTokensLimit:     max(int64(250_000), monthlyTokens/int64(max(1, maxSeats))),
		MaxBotsPerMember:       max(1, min(base.MaxBots, 5)),
		MaxCompanionsPerMember: max(1, min(base.MaxCompanions, 2)),
		MonthlyRunsLimit:       500,
		MonthlySpendCentsLimit: max(int64(0), monthlySpendCents/int64(max(1, maxSeats))),
	}
	aggTeam := AggregateTeamLimits{
		Enabled:                false,
		MonthlyTokensLimit:     monthlyTokens,
		MaxSeats:               maxSeats,
		MaxBots:                base.MaxBots,
		MaxCompanions:          base.MaxCompanions,
		MaxConcurrentRuns:      max(4, base.MaxBots*2),
		MonthlySpendCentsLimit: monthlySpendCents,
	}

	if m != nil {
		if pmRaw, ok := m[KeyPerMemberLimits]; ok && pmRaw != nil {
			if b, err := json.Marshal(pmRaw); err == nil {
				if parsed, err := decodePerMemberLimits(b); err == nil {
					perMember = parsed
				}
			}
		}
		if atRaw, ok := m[KeyAggregateTeamLimits]; ok && atRaw != nil {
			if b, err := json.Marshal(atRaw); err == nil {
				if parsed, err := decodeAggregateTeamLimits(b); err == nil {
					aggTeam = parsed
				}
			}
		}
	}
	return perMember, aggTeam
}

func applyCR035Overrides(
	basePM PerMemberLimits,
	baseAT AggregateTeamLimits,
	overrides []computers.EntitlementOverride,
) (PerMemberLimits, AggregateTeamLimits, error) {
	pm := basePM
	at := baseAT
	for _, ov := range overrides {
		switch strings.TrimSpace(ov.Key) {
		case KeyPerMemberLimits:
			parsed, err := decodePerMemberLimits(ov.Value)
			if err != nil {
				return PerMemberLimits{}, AggregateTeamLimits{}, err
			}
			pm = parsed
		case KeyAggregateTeamLimits:
			parsed, err := decodeAggregateTeamLimits(ov.Value)
			if err != nil {
				return PerMemberLimits{}, AggregateTeamLimits{}, err
			}
			at = parsed
		}
	}
	return pm, at, nil
}

func decodePerMemberLimits(raw []byte) (PerMemberLimits, error) {
	var pm PerMemberLimits
	if err := json.Unmarshal(raw, &pm); err != nil {
		return PerMemberLimits{}, fmt.Errorf("per_member_limits must be a JSON object: %w", ports.ErrInvalidInput)
	}
	if err := ValidatePerMemberLimits(pm); err != nil {
		return PerMemberLimits{}, err
	}
	return pm, nil
}

func decodeAggregateTeamLimits(raw []byte) (AggregateTeamLimits, error) {
	var at AggregateTeamLimits
	if err := json.Unmarshal(raw, &at); err != nil {
		return AggregateTeamLimits{}, fmt.Errorf("aggregate_team_limits must be a JSON object: %w", ports.ErrInvalidInput)
	}
	if err := ValidateAggregateTeamLimits(at); err != nil {
		return AggregateTeamLimits{}, err
	}
	return at, nil
}

// ValidatePerMemberLimits validates PerMemberLimits numeric fields.
func ValidatePerMemberLimits(pm PerMemberLimits) error {
	if pm.MonthlyTokensLimit < 0 {
		return fmt.Errorf("per_member_limits.monthly_tokens_limit must be >= 0: %w", ports.ErrInvalidInput)
	}
	if pm.MaxBotsPerMember < 0 {
		return fmt.Errorf("per_member_limits.max_bots_per_member must be >= 0: %w", ports.ErrInvalidInput)
	}
	if pm.MaxCompanionsPerMember < 0 {
		return fmt.Errorf("per_member_limits.max_companions_per_member must be >= 0: %w", ports.ErrInvalidInput)
	}
	if pm.MonthlyRunsLimit < 0 {
		return fmt.Errorf("per_member_limits.monthly_runs_limit must be >= 0: %w", ports.ErrInvalidInput)
	}
	if pm.MonthlySpendCentsLimit < 0 {
		return fmt.Errorf("per_member_limits.monthly_spend_cents_limit must be >= 0: %w", ports.ErrInvalidInput)
	}
	return nil
}

// ValidateAggregateTeamLimits validates AggregateTeamLimits numeric fields.
func ValidateAggregateTeamLimits(at AggregateTeamLimits) error {
	if at.MonthlyTokensLimit < 0 {
		return fmt.Errorf("aggregate_team_limits.monthly_tokens_limit must be >= 0: %w", ports.ErrInvalidInput)
	}
	if at.MaxSeats < 0 {
		return fmt.Errorf("aggregate_team_limits.max_seats must be >= 0: %w", ports.ErrInvalidInput)
	}
	if at.MaxBots < 0 {
		return fmt.Errorf("aggregate_team_limits.max_bots must be >= 0: %w", ports.ErrInvalidInput)
	}
	if at.MaxCompanions < 0 {
		return fmt.Errorf("aggregate_team_limits.max_companions must be >= 0: %w", ports.ErrInvalidInput)
	}
	if at.MaxConcurrentRuns < 0 {
		return fmt.Errorf("aggregate_team_limits.max_concurrent_runs must be >= 0: %w", ports.ErrInvalidInput)
	}
	if at.MonthlySpendCentsLimit < 0 {
		return fmt.Errorf("aggregate_team_limits.monthly_spend_cents_limit must be >= 0: %w", ports.ErrInvalidInput)
	}
	return nil
}

func toGenPerMemberLimits(pm PerMemberLimits) *gen.PerMemberLimits {
	out := gen.PerMemberLimits{
		Enabled:                pm.Enabled,
		MonthlyTokensLimit:     pm.MonthlyTokensLimit,
		MaxBotsPerMember:       pm.MaxBotsPerMember,
		MaxCompanionsPerMember: pm.MaxCompanionsPerMember,
		MonthlyRunsLimit:       pm.MonthlyRunsLimit,
		MonthlySpendCentsLimit: pm.MonthlySpendCentsLimit,
	}
	return &out
}

func toGenAggregateTeamLimits(at AggregateTeamLimits) *gen.AggregateTeamLimits {
	out := gen.AggregateTeamLimits{
		Enabled:                at.Enabled,
		MonthlyTokensLimit:     at.MonthlyTokensLimit,
		MaxSeats:               at.MaxSeats,
		MaxBots:                at.MaxBots,
		MaxCompanions:          at.MaxCompanions,
		MaxConcurrentRuns:      at.MaxConcurrentRuns,
		MonthlySpendCentsLimit: at.MonthlySpendCentsLimit,
	}
	return &out
}

func fromGenPerMemberLimits(in gen.PerMemberLimits) PerMemberLimits {
	return PerMemberLimits{
		Enabled:                in.Enabled,
		MonthlyTokensLimit:     in.MonthlyTokensLimit,
		MaxBotsPerMember:       in.MaxBotsPerMember,
		MaxCompanionsPerMember: in.MaxCompanionsPerMember,
		MonthlyRunsLimit:       in.MonthlyRunsLimit,
		MonthlySpendCentsLimit: in.MonthlySpendCentsLimit,
	}
}

func fromGenAggregateTeamLimits(in gen.AggregateTeamLimits) AggregateTeamLimits {
	return AggregateTeamLimits{
		Enabled:                in.Enabled,
		MonthlyTokensLimit:     in.MonthlyTokensLimit,
		MaxSeats:               in.MaxSeats,
		MaxBots:                in.MaxBots,
		MaxCompanions:          in.MaxCompanions,
		MaxConcurrentRuns:      in.MaxConcurrentRuns,
		MonthlySpendCentsLimit: in.MonthlySpendCentsLimit,
	}
}

// CheckProxyMeteredLimits satisfies proxy.MeteredLimitChecker so the cloud
// inference proxy enforces enabled CR-035 per-member and aggregate team limits.
func (s *Service) CheckProxyMeteredLimits(ctx context.Context, accountID, userID string, projectedTokens, projectedSpendCents int64) error {
	return s.CheckMeteredUsageLimits(ctx, accountID, CheckMeteredUsageRequest{
		MemberUserID:        userID,
		EstimatedTokens:     projectedTokens,
		EstimatedSpendCents: projectedSpendCents,
	})
}

// CheckMeteredUsageLimits enforces enabled Per-Member Limits and enabled
// Aggregate Team Limits before metered inference or bot execution (CR-035).
// Disabled limit groups are bypassed cleanly.
func (s *Service) CheckMeteredUsageLimits(ctx context.Context, accountID string, req CheckMeteredUsageRequest) error {
	resolved, err := s.ResolveDetailed(ctx, accountID)
	if err != nil {
		return err
	}
	if corestore.IsBlockedPlanID(resolved.PlanID) {
		s.log(ctx, resolved.AccountID, "", "", CodeAccountBlocked)
		return &LimitError{
			Code:    CodeAccountBlocked,
			Scope:   ScopeAccount,
			Upgrade: false,
			Detail:  "account is blocked or deactivated",
		}
	}
	pm := resolved.PerMemberLimits
	at := resolved.AggregateTeamLimits
	if !pm.Enabled && !at.Enabled {
		return nil
	}

	start, end := currentBillingPeriod(s.clock.Now().UTC())
	uid := strings.TrimSpace(req.MemberUserID)

	if pm.Enabled && uid != "" {
		memTokens, memRuns, memSpendCents := s.lookupMemberMonthlyUsage(ctx, resolved.AccountID, uid, start, end, req)
		if pm.MonthlyTokensLimit > 0 && (memTokens >= pm.MonthlyTokensLimit || memTokens+max(int64(0), req.EstimatedTokens) > pm.MonthlyTokensLimit) {
			s.log(ctx, resolved.AccountID, "", "", CodePerMemberTokenLimit)
			return &LimitError{
				Code:    CodePerMemberTokenLimit,
				Limit:   int(min(pm.MonthlyTokensLimit, int64(math.MaxInt32))),
				Used:    int(min(memTokens, int64(math.MaxInt32))),
				Upgrade: false,
				Scope:   ScopeMember,
				Detail:  fmt.Sprintf("per-member monthly token limit reached (%d/%d)", memTokens, pm.MonthlyTokensLimit),
			}
		}
		if pm.MonthlyRunsLimit > 0 && memRuns >= pm.MonthlyRunsLimit {
			s.log(ctx, resolved.AccountID, "", "", CodePerMemberRunsLimit)
			return &LimitError{
				Code:    CodePerMemberRunsLimit,
				Limit:   pm.MonthlyRunsLimit,
				Used:    memRuns,
				Upgrade: false,
				Scope:   ScopeMember,
				Detail:  fmt.Sprintf("per-member monthly runs limit reached (%d/%d)", memRuns, pm.MonthlyRunsLimit),
			}
		}
		if pm.MonthlySpendCentsLimit > 0 && (memSpendCents >= pm.MonthlySpendCentsLimit || memSpendCents+max(int64(0), req.EstimatedSpendCents) > pm.MonthlySpendCentsLimit) {
			s.log(ctx, resolved.AccountID, "", "", CodePerMemberSpendLimit)
			return &LimitError{
				Code:    CodePerMemberSpendLimit,
				Limit:   int(min(pm.MonthlySpendCentsLimit, int64(math.MaxInt32))),
				Used:    int(min(memSpendCents, int64(math.MaxInt32))),
				Upgrade: false,
				Scope:   ScopeMember,
				Detail:  fmt.Sprintf("per-member monthly spend limit reached ($%.2f/$%.2f)", float64(memSpendCents)/100.0, float64(pm.MonthlySpendCentsLimit)/100.0),
			}
		}
	}

	if at.Enabled {
		teamTokens, teamSpendCents, teamConcurrent := s.lookupTeamMonthlyUsage(ctx, resolved.AccountID, start, end, req)
		if at.MonthlyTokensLimit > 0 && (teamTokens >= at.MonthlyTokensLimit || teamTokens+max(int64(0), req.EstimatedTokens) > at.MonthlyTokensLimit) {
			s.log(ctx, resolved.AccountID, "", "", CodeAggregateTeamTokenLimit)
			return &LimitError{
				Code:    CodeAggregateTeamTokenLimit,
				Limit:   int(min(at.MonthlyTokensLimit, int64(math.MaxInt32))),
				Used:    int(min(teamTokens, int64(math.MaxInt32))),
				Upgrade: true,
				Scope:   ScopeAccount,
				Detail:  fmt.Sprintf("aggregate team monthly token limit reached (%d/%d)", teamTokens, at.MonthlyTokensLimit),
			}
		}
		if at.MonthlySpendCentsLimit > 0 && (teamSpendCents >= at.MonthlySpendCentsLimit || teamSpendCents+max(int64(0), req.EstimatedSpendCents) > at.MonthlySpendCentsLimit) {
			s.log(ctx, resolved.AccountID, "", "", CodeAggregateTeamSpendLimit)
			return &LimitError{
				Code:    CodeAggregateTeamSpendLimit,
				Limit:   int(min(at.MonthlySpendCentsLimit, int64(math.MaxInt32))),
				Used:    int(min(teamSpendCents, int64(math.MaxInt32))),
				Upgrade: true,
				Scope:   ScopeAccount,
				Detail:  fmt.Sprintf("aggregate team monthly spend limit reached ($%.2f/$%.2f)", float64(teamSpendCents)/100.0, float64(at.MonthlySpendCentsLimit)/100.0),
			}
		}
		if at.MaxConcurrentRuns > 0 && teamConcurrent >= at.MaxConcurrentRuns {
			s.log(ctx, resolved.AccountID, "", "", CodeAggregateTeamConcurrentRuns)
			return &LimitError{
				Code:    CodeAggregateTeamConcurrentRuns,
				Limit:   at.MaxConcurrentRuns,
				Used:    teamConcurrent,
				Upgrade: true,
				Scope:   ScopeAccount,
				Detail:  fmt.Sprintf("aggregate team concurrent runs limit reached (%d/%d)", teamConcurrent, at.MaxConcurrentRuns),
			}
		}
	}

	return nil
}

// UpdateOrgLimits allows org billing admins to update Per-Member Limits and
// Aggregate Team Limits for their active organization (CR-035).
func (s *Service) UpdateOrgLimits(ctx context.Context, accountID, actor string, req gen.UpdateOrgLimitsRequest) (gen.Entitlements, error) {
	if req.PerMemberLimits == nil && req.AggregateTeamLimits == nil {
		return gen.Entitlements{}, &httpx.FieldError{
			Field:   "/",
			Message: "at least one of per_member_limits or aggregate_team_limits is required",
		}
	}
	overrides := make(map[string]any, 2)
	if req.PerMemberLimits != nil {
		pm := fromGenPerMemberLimits(*req.PerMemberLimits)
		if err := ValidatePerMemberLimits(pm); err != nil {
			return gen.Entitlements{}, &httpx.FieldError{Field: "/per_member_limits", Message: err.Error()}
		}
		overrides[KeyPerMemberLimits] = pm
	}
	if req.AggregateTeamLimits != nil {
		at := fromGenAggregateTeamLimits(*req.AggregateTeamLimits)
		if err := ValidateAggregateTeamLimits(at); err != nil {
			return gen.Entitlements{}, &httpx.FieldError{Field: "/aggregate_team_limits", Message: err.Error()}
		}
		overrides[KeyAggregateTeamLimits] = at
	}
	reason := "Org plan limits updated"
	if req.Reason != nil && strings.TrimSpace(*req.Reason) != "" {
		reason = strings.TrimSpace(*req.Reason)
	}
	return s.PutOverrides(ctx, accountID, PutOverridesInput{
		SetBy:     actor,
		Reason:    reason,
		Overrides: overrides,
	})
}

// GetUsageTrends returns daily token/cost/run series, period-over-period %
// trend indicators, and per-member utilization breakdown for S24 (CR-035).
func (s *Service) GetUsageTrends(ctx context.Context, accountID string, windowDays int) (gen.EntitlementUsageTrendsResponse, error) {
	if windowDays < 7 {
		windowDays = 7
	}
	if windowDays > 30 {
		windowDays = 30
	}
	resolved, err := s.ResolveDetailed(ctx, accountID)
	if err != nil {
		return gen.EntitlementUsageTrendsResponse{}, err
	}

	now := s.clock.Now().UTC()
	today := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, time.UTC)
	curEnd := today.AddDate(0, 0, 1)
	curStart := curEnd.AddDate(0, 0, -windowDays)
	prevStart := curStart.AddDate(0, 0, -windowDays)
	periodStart, periodEnd := currentBillingPeriod(now)

	dailyMap := make(map[string]*gen.EntitlementUsageTrendPoint, windowDays)
	dailyActiveMembers := make(map[string]map[string]struct{}, windowDays)
	dailyDates := make([]string, 0, windowDays)
	for i := 0; i < windowDays; i++ {
		d := curStart.AddDate(0, 0, i).Format("2006-01-02")
		dailyDates = append(dailyDates, d)
		dailyMap[d] = &gen.EntitlementUsageTrendPoint{Date: d}
		dailyActiveMembers[d] = make(map[string]struct{})
	}

	var curTokens, prevTokens int64
	var curMicros, prevMicros int64
	var curRuns, prevRuns int

	type memberAgg struct {
		userID      string
		displayName string
		email       string
		role        string
		tokens      int64
		micros      int64
		runs        int
		bots        int
		companions  int
	}
	membersByID := make(map[string]*memberAgg)

	if s.db != nil {
		// 1. Load org members (display_name, email, role).
		type memRow struct {
			UserID string `gorm:"column:user_id"`
			Name   string `gorm:"column:name"`
			Email  string `gorm:"column:email"`
			Role   string `gorm:"column:role"`
		}
		var memRows []memRow
		nameExpr := "''"
		if hasTableColumn(ctx, s.db, "users", "display_name") {
			nameExpr = "COALESCE(users.display_name, '')"
		} else if hasTableColumn(ctx, s.db, "users", "name") {
			nameExpr = "COALESCE(users.name, '')"
		}
		roleExpr := "'member'"
		if hasTableColumn(ctx, s.db, "memberships", "role") {
			roleExpr = "COALESCE(memberships.role, 'member')"
		} else if hasTableColumn(ctx, s.db, "grants", "role") {
			roleExpr = "COALESCE((SELECT g.role FROM grants g WHERE g.account_id = memberships.account_id AND g.user_id = memberships.user_id AND g.scope_type IN ('acct', 'account') ORDER BY CASE LOWER(g.role) WHEN 'owner' THEN 0 WHEN 'admin' THEN 1 ELSE 2 END ASC, g.id ASC LIMIT 1), 'member')"
		}
		_ = s.db.WithContext(ctx).
			Table("memberships").
			Select(fmt.Sprintf("memberships.user_id, %s AS name, COALESCE(users.email, '') AS email, %s AS role", nameExpr, roleExpr)).
			Joins("LEFT JOIN users ON users.id = memberships.user_id").
			Where("memberships.account_id = ?", resolved.AccountID).
			Order("memberships.user_id ASC").
			Scan(&memRows).Error
		for _, mr := range memRows {
			uid := strings.TrimSpace(mr.UserID)
			if uid == "" {
				continue
			}
			dn := strings.TrimSpace(mr.Name)
			if dn == "" {
				dn = strings.TrimSpace(mr.Email)
			}
			if dn == "" {
				dn = uid
			}
			membersByID[uid] = &memberAgg{
				userID:      uid,
				displayName: dn,
				email:       strings.TrimSpace(mr.Email),
				role:        strings.TrimSpace(mr.Role),
			}
		}

		// 2. Query usage_ledger over [prevStart, curEnd) and current billing period.
		// If the trailing window ending today has zero rows (e.g. freshly seeded
		// historical ledger rows), anchor the visual trend window to the latest
		// available ledger day so charts stay truthful without showing flat zeroes.
		hasUserCol := hasTableColumn(ctx, s.db, "usage_ledger", "user_id")
		hasActor := hasTableColumn(ctx, s.db, "usage_ledger", "actor_user_id")
		hasBilled := hasTableColumn(ctx, s.db, "usage_ledger", "billed_cost_micros")
		hasTotalTok := hasTableColumn(ctx, s.db, "usage_ledger", "total_tokens")
		hasTokensIn := hasTableColumn(ctx, s.db, "usage_ledger", "tokens_in")
		hasTokensOut := hasTableColumn(ctx, s.db, "usage_ledger", "tokens_out")
		hasInputTok := hasTableColumn(ctx, s.db, "usage_ledger", "input_tokens")
		hasOutputTok := hasTableColumn(ctx, s.db, "usage_ledger", "output_tokens")

		tokExpr := "0"
		switch {
		case hasTotalTok && hasInputTok && hasOutputTok:
			tokExpr = "(CASE WHEN COALESCE(total_tokens,0) > 0 THEN total_tokens ELSE COALESCE(input_tokens,0)+COALESCE(output_tokens,0) END)"
		case hasInputTok && hasOutputTok && hasTokensIn && hasTokensOut:
			tokExpr = "(CASE WHEN COALESCE(input_tokens,0)+COALESCE(output_tokens,0) > 0 THEN COALESCE(input_tokens,0)+COALESCE(output_tokens,0) ELSE COALESCE(tokens_in,0)+COALESCE(tokens_out,0) END)"
		case hasTokensIn && hasTokensOut:
			tokExpr = "(COALESCE(tokens_in,0) + COALESCE(tokens_out,0))"
		case hasInputTok && hasOutputTok:
			tokExpr = "(COALESCE(input_tokens,0) + COALESCE(output_tokens,0))"
		}
		costExpr := "COALESCE(cost_micros, 0)"
		if hasBilled {
			costExpr = "(CASE WHEN COALESCE(billed_cost_micros,0) > 0 THEN billed_cost_micros ELSE COALESCE(cost_micros,0) END)"
		}
		actorExpr := "''"
		switch {
		case hasUserCol && hasActor:
			actorExpr = "COALESCE(NULLIF(TRIM(user_id), ''), COALESCE(actor_user_id, ''))"
		case hasUserCol:
			actorExpr = "COALESCE(TRIM(user_id), '')"
		case hasActor:
			actorExpr = "COALESCE(actor_user_id, '')"
		}

		var trailingCnt int64
		_ = s.db.WithContext(ctx).
			Table("usage_ledger").
			Where("account_id = ? AND at >= ? AND at < ?", resolved.AccountID, curStart, curEnd).
			Count(&trailingCnt).Error
		if trailingCnt == 0 {
			var latestRows []struct {
				At time.Time `gorm:"column:at"`
			}
			_ = s.db.WithContext(ctx).
				Table("usage_ledger").
				Select("at").
				Where("account_id = ?", resolved.AccountID).
				Order("at DESC").
				Limit(1).
				Scan(&latestRows).Error
			if len(latestRows) > 0 && !latestRows[0].At.IsZero() {
				maxAt := latestRows[0].At
				anchorDay := time.Date(maxAt.UTC().Year(), maxAt.UTC().Month(), maxAt.UTC().Day(), 0, 0, 0, 0, time.UTC)
				curEnd = anchorDay.AddDate(0, 0, 1)
				curStart = curEnd.AddDate(0, 0, -windowDays)
				prevStart = curStart.AddDate(0, 0, -windowDays)
				periodStart, periodEnd = currentBillingPeriod(maxAt)
				dailyMap = make(map[string]*gen.EntitlementUsageTrendPoint, windowDays)
				dailyActiveMembers = make(map[string]map[string]struct{}, windowDays)
				dailyDates = make([]string, 0, windowDays)
				for i := 0; i < windowDays; i++ {
					d := curStart.AddDate(0, 0, i).Format("2006-01-02")
					dailyDates = append(dailyDates, d)
					dailyMap[d] = &gen.EntitlementUsageTrendPoint{Date: d}
					dailyActiveMembers[d] = make(map[string]struct{})
				}
			}
		}

		queryStart := prevStart
		if periodStart.Before(queryStart) {
			queryStart = periodStart
		}

		type ledgerRow struct {
			At     time.Time `gorm:"column:at"`
			Tokens int64     `gorm:"column:toks"`
			Micros int64     `gorm:"column:micros"`
			Actor  string    `gorm:"column:actor"`
			RunID  string    `gorm:"column:run_id"`
		}
		var lRows []ledgerRow
		_ = s.db.WithContext(ctx).
			Table("usage_ledger").
			Select(fmt.Sprintf("at, %s AS toks, %s AS micros, %s AS actor, COALESCE(run_id, '') AS run_id", tokExpr, costExpr, actorExpr)).
			Where("account_id = ? AND at >= ? AND at < ?", resolved.AccountID, queryStart, curEnd).
			Scan(&lRows).Error

		curRunSeen := make(map[string]struct{})
		prevRunSeen := make(map[string]struct{})
		dayRunSeen := make(map[string]map[string]struct{})
		dayMicros := make(map[string]int64, windowDays)
		memRunSeen := make(map[string]map[string]struct{})

		for idx, lr := range lRows {
			at := lr.At.UTC()
			actor := strings.TrimSpace(lr.Actor)
			runKey := strings.TrimSpace(lr.RunID)
			if runKey == "" {
				runKey = fmt.Sprintf("evt-%d", idx)
			}

			if !at.Before(curStart) && at.Before(curEnd) {
				curTokens += lr.Tokens
				curMicros += lr.Micros
				curRunSeen[runKey] = struct{}{}

				dKey := at.Format("2006-01-02")
				if pt, ok := dailyMap[dKey]; ok {
					pt.Tokens += lr.Tokens
					dayMicros[dKey] += lr.Micros
					if dayRunSeen[dKey] == nil {
						dayRunSeen[dKey] = make(map[string]struct{})
					}
					dayRunSeen[dKey][runKey] = struct{}{}
					if actor != "" {
						dailyActiveMembers[dKey][actor] = struct{}{}
					}
				}
			} else if !at.Before(prevStart) && at.Before(curStart) {
				prevTokens += lr.Tokens
				prevMicros += lr.Micros
				prevRunSeen[runKey] = struct{}{}
			}

			if !at.Before(periodStart) && at.Before(periodEnd) && actor != "" {
				ma, ok := membersByID[actor]
				if !ok {
					ma = &memberAgg{userID: actor, displayName: actor, role: "member"}
					membersByID[actor] = ma
				}
				ma.tokens += lr.Tokens
				ma.micros += lr.Micros
				if memRunSeen[actor] == nil {
					memRunSeen[actor] = make(map[string]struct{})
				}
				memRunSeen[actor][runKey] = struct{}{}
			}
		}

		curRuns = len(curRunSeen)
		prevRuns = len(prevRunSeen)
		for dKey, pt := range dailyMap {
			pt.CostCents = (dayMicros[dKey] + 5_000) / 10_000
			pt.Runs = len(dayRunSeen[dKey])
			pt.ActiveMembers = len(dailyActiveMembers[dKey])
		}
		for uid, seen := range memRunSeen {
			if ma, ok := membersByID[uid]; ok {
				ma.runs = len(seen)
			}
		}

		// 3. Attribute devices/companions per member when created_by_user_id / run_by_user_id exist.
		if hasTableColumn(ctx, s.db, "devices", "created_by_user_id") {
			type devCount struct {
				UID string `gorm:"column:uid"`
				Cnt int    `gorm:"column:cnt"`
			}
			var dcRows []devCount
			_ = s.db.WithContext(ctx).
				Table("devices").
				Select("COALESCE(NULLIF(TRIM(run_by_user_id), ''), TRIM(created_by_user_id)) AS uid, COUNT(*) AS cnt").
				Where("account_id = ? AND revoked_at IS NULL", resolved.AccountID).
				Group("uid").
				Scan(&dcRows).Error
			for _, dc := range dcRows {
				if ma, ok := membersByID[strings.TrimSpace(dc.UID)]; ok {
					ma.companions = dc.Cnt
				}
			}
		}
		if hasTableColumn(ctx, s.db, "bots", "owner_user_id") {
			type botCount struct {
				UID string `gorm:"column:uid"`
				Cnt int    `gorm:"column:cnt"`
			}
			var bcRows []botCount
			_ = s.db.WithContext(ctx).
				Table("bots").
				Select("TRIM(owner_user_id) AS uid, COUNT(*) AS cnt").
				Where("account_id = ? AND deleted_at IS NULL AND owner_user_id IS NOT NULL", resolved.AccountID).
				Group("uid").
				Scan(&bcRows).Error
			for _, bc := range bcRows {
				if ma, ok := membersByID[strings.TrimSpace(bc.UID)]; ok {
					ma.bots = bc.Cnt
				}
			}
		}
	}

	daily := make([]gen.EntitlementUsageTrendPoint, 0, len(dailyDates))
	for _, d := range dailyDates {
		daily = append(daily, *dailyMap[d])
	}

	pm := resolved.PerMemberLimits
	members := make([]gen.EntitlementMemberUsageSummary, 0, len(membersByID))
	for _, ma := range membersByID {
		costCents := ma.micros / 10_000
		tokPct := 0
		if pm.MonthlyTokensLimit > 0 {
			tokPct = int(math.Round(float64(ma.tokens) * 100.0 / float64(pm.MonthlyTokensLimit)))
		}
		spendPct := 0
		if pm.MonthlySpendCentsLimit > 0 {
			spendPct = int(math.Round(float64(costCents) * 100.0 / float64(pm.MonthlySpendCentsLimit)))
		}
		email := ma.email
		if email == "" {
			email = "member@hugo.local"
		}
		members = append(members, gen.EntitlementMemberUsageSummary{
			UserId:              ma.userID,
			DisplayName:         ma.displayName,
			Email:               openapi_types.Email(email),
			Role:                ma.role,
			Tokens:              ma.tokens,
			CostCents:           costCents,
			Runs:                ma.runs,
			Bots:                ma.bots,
			Companions:          ma.companions,
			TokenUtilizationPct: tokPct,
			SpendUtilizationPct: spendPct,
		})
	}
	sort.Slice(members, func(i, j int) bool {
		if members[i].CostCents != members[j].CostCents {
			return members[i].CostCents > members[j].CostCents
		}
		return members[i].DisplayName < members[j].DisplayName
	})

	curCostCents := (curMicros + 5_000) / 10_000
	prevCostCents := (prevMicros + 5_000) / 10_000
	return gen.EntitlementUsageTrendsResponse{
		AccountId:         resolved.AccountID,
		Period:            periodStart.Format("2006-01"),
		WindowDays:        windowDays,
		CurrentTokens:     curTokens,
		PreviousTokens:    prevTokens,
		TokensTrendPct:    calcTrendPct(float64(curTokens), float64(prevTokens)),
		CurrentCostCents:  curCostCents,
		PreviousCostCents: prevCostCents,
		CostTrendPct:      calcTrendPct(float64(curCostCents), float64(prevCostCents)),
		CurrentRuns:       curRuns,
		PreviousRuns:      prevRuns,
		RunsTrendPct:      calcTrendPct(float64(curRuns), float64(prevRuns)),
		Daily:             daily,
		Members:           members,
	}, nil
}

func (s *Service) lookupMemberMonthlyUsage(
	ctx context.Context,
	accountID, userID string,
	start, end time.Time,
	req CheckMeteredUsageRequest,
) (tokens int64, runs int, spendCents int64) {
	if req.MemberTokensUsed != nil && req.MemberRunsUsed != nil && req.MemberSpendCents != nil {
		return *req.MemberTokensUsed, *req.MemberRunsUsed, *req.MemberSpendCents
	}
	userCol := ""
	if s.db != nil {
		if hasTableColumn(ctx, s.db, "usage_ledger", "user_id") {
			userCol = "user_id"
		} else if hasTableColumn(ctx, s.db, "usage_ledger", "actor_user_id") {
			userCol = "actor_user_id"
		}
	}
	if s.db != nil && userCol != "" {
		hasBilled := hasTableColumn(ctx, s.db, "usage_ledger", "billed_cost_micros")
		costExpr := "COALESCE(SUM(cost_micros), 0)"
		if hasBilled {
			costExpr = "COALESCE(SUM(CASE WHEN COALESCE(billed_cost_micros,0) > 0 THEN billed_cost_micros ELSE COALESCE(cost_micros,0) END), 0)"
		}
		tokExpr := "0"
		switch {
		case hasTableColumn(ctx, s.db, "usage_ledger", "total_tokens") && hasTableColumn(ctx, s.db, "usage_ledger", "input_tokens") && hasTableColumn(ctx, s.db, "usage_ledger", "output_tokens"):
			tokExpr = "COALESCE(SUM(CASE WHEN COALESCE(total_tokens,0) > 0 THEN total_tokens ELSE COALESCE(input_tokens,0)+COALESCE(output_tokens,0) END), 0)"
		case hasTableColumn(ctx, s.db, "usage_ledger", "input_tokens") && hasTableColumn(ctx, s.db, "usage_ledger", "output_tokens"):
			tokExpr = "COALESCE(SUM(COALESCE(input_tokens,0)+COALESCE(output_tokens,0)), 0)"
		case hasTableColumn(ctx, s.db, "usage_ledger", "tokens_in") && hasTableColumn(ctx, s.db, "usage_ledger", "tokens_out"):
			tokExpr = "COALESCE(SUM(COALESCE(tokens_in,0) + COALESCE(tokens_out,0)), 0)"
		}
		var agg struct {
			Tokens int64 `gorm:"column:tokens"`
			Micros int64 `gorm:"column:micros"`
			Cnt    int64 `gorm:"column:cnt"`
		}
		_ = s.db.WithContext(ctx).
			Table("usage_ledger").
			Select(fmt.Sprintf("%s AS tokens, %s AS micros, COUNT(DISTINCT COALESCE(NULLIF(run_id, ''), id)) AS cnt", tokExpr, costExpr)).
			Where(fmt.Sprintf("account_id = ? AND %s = ? AND at >= ? AND at < ?", userCol), accountID, userID, start, end).
			Scan(&agg).Error
		tokens = agg.Tokens
		runs = int(agg.Cnt)
		spendCents = agg.Micros / 10_000
	}
	if req.MemberTokensUsed != nil {
		tokens = *req.MemberTokensUsed
	}
	if req.MemberRunsUsed != nil {
		runs = *req.MemberRunsUsed
	}
	if req.MemberSpendCents != nil {
		spendCents = *req.MemberSpendCents
	}
	return tokens, runs, spendCents
}

func (s *Service) lookupTeamMonthlyUsage(
	ctx context.Context,
	accountID string,
	start, end time.Time,
	req CheckMeteredUsageRequest,
) (tokens int64, spendCents int64, concurrentRuns int) {
	if req.TeamTokensUsed != nil && req.TeamSpendCents != nil && req.TeamConcurrentRuns != nil {
		return *req.TeamTokensUsed, *req.TeamSpendCents, *req.TeamConcurrentRuns
	}
	if s.db != nil {
		hasBilled := hasTableColumn(ctx, s.db, "usage_ledger", "billed_cost_micros")
		costExpr := "COALESCE(SUM(cost_micros), 0)"
		if hasBilled {
			costExpr = "COALESCE(SUM(CASE WHEN COALESCE(billed_cost_micros,0) > 0 THEN billed_cost_micros ELSE COALESCE(cost_micros,0) END), 0)"
		}
		tokExpr := "0"
		switch {
		case hasTableColumn(ctx, s.db, "usage_ledger", "total_tokens") && hasTableColumn(ctx, s.db, "usage_ledger", "input_tokens") && hasTableColumn(ctx, s.db, "usage_ledger", "output_tokens"):
			tokExpr = "COALESCE(SUM(CASE WHEN COALESCE(total_tokens,0) > 0 THEN total_tokens ELSE COALESCE(input_tokens,0)+COALESCE(output_tokens,0) END), 0)"
		case hasTableColumn(ctx, s.db, "usage_ledger", "input_tokens") && hasTableColumn(ctx, s.db, "usage_ledger", "output_tokens"):
			tokExpr = "COALESCE(SUM(COALESCE(input_tokens,0)+COALESCE(output_tokens,0)), 0)"
		case hasTableColumn(ctx, s.db, "usage_ledger", "tokens_in") && hasTableColumn(ctx, s.db, "usage_ledger", "tokens_out"):
			tokExpr = "COALESCE(SUM(COALESCE(tokens_in,0) + COALESCE(tokens_out,0)), 0)"
		}
		var agg struct {
			Tokens int64 `gorm:"column:tokens"`
			Micros int64 `gorm:"column:micros"`
		}
		_ = s.db.WithContext(ctx).
			Table("usage_ledger").
			Select(fmt.Sprintf("%s AS tokens, %s AS micros", tokExpr, costExpr)).
			Where("account_id = ? AND at >= ? AND at < ?", accountID, start, end).
			Scan(&agg).Error
		tokens = agg.Tokens
		spendCents = agg.Micros / 10_000

		var active int64
		_ = s.db.WithContext(ctx).
			Table("runs").
			Where("account_id = ? AND status IN ('queued', 'running')", accountID).
			Count(&active).Error
		concurrentRuns = int(active)
	}
	if req.TeamTokensUsed != nil {
		tokens = *req.TeamTokensUsed
	}
	if req.TeamSpendCents != nil {
		spendCents = *req.TeamSpendCents
	}
	if req.TeamConcurrentRuns != nil {
		concurrentRuns = *req.TeamConcurrentRuns
	}
	return tokens, spendCents, concurrentRuns
}

// UpdateOrgLimits handles PUT /api/v1/entitlements/limits (`billing:admin`).
func (h *Handler) UpdateOrgLimits(w http.ResponseWriter, r *http.Request, params gen.UpdateOrgLimitsParams) {
	buildinfo.WriteHealthHeader(w)
	w.Header().Set("Cache-Control", "no-store")

	ctx := r.Context()
	principal, ok := enforcer.PrincipalFromContext(ctx)
	if !ok {
		httpx.ErrorContext(w, ctx, http.StatusUnauthorized, httpx.CodeInvalidCredentials, enforcer.ErrUnauthenticated)
		return
	}
	if h == nil || h.service == nil {
		httpx.ErrorContext(w, ctx, http.StatusServiceUnavailable, httpx.CodeUnavailable, errors.New("entitlements service unavailable"))
		return
	}
	if h.enforcer == nil {
		httpx.ErrorContext(w, ctx, http.StatusServiceUnavailable, httpx.CodeUnavailable, errors.New("authorization service unavailable"))
		return
	}

	targetAccountID := principal.AccountID
	crossTenantPlatform := false
	if targetRaw, hasTarget := explicitTargetAccount(r); hasTarget && !h.isSameTenant(ctx, principal, targetRaw) {
		platformAllowed, pErr := h.enforcer.Enforce(ctx, principal.Subject, enforcer.PlatformDomain, authzObjBilling, authzActAdmin)
		if pErr != nil {
			httpx.ErrorContext(w, ctx, http.StatusInternalServerError, httpx.CodeInternal, errors.New("authorization error"))
			return
		}
		if !platformAllowed {
			enforcer.RejectCrossTenant(w, r, principal, authzObjBilling, authzActAdmin, h.auditor, h.enforcer, h.logger)
			return
		}
		targetAccountID = targetRaw
		crossTenantPlatform = true
	}

	if !crossTenantPlatform {
		allowed, err := h.enforcer.Enforce(ctx, principal.Subject, principal.Domain(), authzObjBilling, authzActAdmin)
		if err != nil {
			httpx.ErrorContext(w, ctx, http.StatusInternalServerError, httpx.CodeInternal, errors.New("authorization error"))
			return
		}
		if !allowed {
			platformAllowed, pErr := h.enforcer.Enforce(ctx, principal.Subject, enforcer.PlatformDomain, authzObjBilling, authzActAdmin)
			if pErr != nil || !platformAllowed {
				httpx.ErrorContext(w, ctx, http.StatusForbidden, httpx.CodeForbidden, errors.New("forbidden"))
				return
			}
		}
	}

	if params.IdempotencyKey != nil {
		key := strings.TrimSpace(*params.IdempotencyKey)
		if key == "" || len(key) > httpx.MaxIdempotencyKeyLength {
			httpx.ErrorContext(w, ctx, http.StatusBadRequest, httpx.CodeInvalidRequest, errors.New("invalid Idempotency-Key header"))
			return
		}
	}

	if r.Body == nil {
		httpx.ErrorContext(w, ctx, http.StatusBadRequest, httpx.CodeInvalidRequest, errors.New("empty request body"))
		return
	}
	raw, err := io.ReadAll(io.LimitReader(r.Body, maxOverrideBodyBytes+1))
	if err != nil {
		httpx.ErrorContext(w, ctx, http.StatusBadRequest, httpx.CodeInvalidRequest, errors.New("failed to read body"))
		return
	}
	if len(raw) > maxOverrideBodyBytes {
		httpx.ErrorContext(w, ctx, http.StatusRequestEntityTooLarge, httpx.CodePayloadTooLarge, errors.New("request body too large"))
		return
	}
	var req gen.UpdateOrgLimitsRequest
	if err := json.Unmarshal(raw, &req); err != nil {
		httpx.ErrorContext(w, ctx, http.StatusBadRequest, httpx.CodeInvalidRequest, errors.New("invalid JSON request body"))
		return
	}

	payload, err := h.service.UpdateOrgLimits(ctx, targetAccountID, principal.Subject, req)
	if err != nil {
		h.writeServiceError(w, r, targetAccountID, "update_org_limits", err)
		return
	}

	h.logHTTP(ctx, payload.AccountId, "update_org_limits_ok")
	_ = httpx.WriteJSON(w, http.StatusOK, payload)
}

// GetEntitlementUsageTrends handles GET /api/v1/entitlements/usage-trends (`entitlement:read`).
func (h *Handler) GetEntitlementUsageTrends(w http.ResponseWriter, r *http.Request, params gen.GetEntitlementUsageTrendsParams) {
	buildinfo.WriteHealthHeader(w)
	w.Header().Set("Cache-Control", "no-store")

	ctx := r.Context()
	principal, ok := enforcer.PrincipalFromContext(ctx)
	if !ok {
		httpx.ErrorContext(w, ctx, http.StatusUnauthorized, httpx.CodeInvalidCredentials, enforcer.ErrUnauthenticated)
		return
	}
	if h == nil || h.service == nil {
		httpx.ErrorContext(w, ctx, http.StatusServiceUnavailable, httpx.CodeUnavailable, errors.New("entitlements service unavailable"))
		return
	}
	if h.enforcer == nil {
		httpx.ErrorContext(w, ctx, http.StatusServiceUnavailable, httpx.CodeUnavailable, errors.New("authorization service unavailable"))
		return
	}

	targetAccountID := principal.AccountID
	crossTenantPlatform := false
	if targetRaw, hasTarget := explicitTargetAccount(r); hasTarget && !h.isSameTenant(ctx, principal, targetRaw) {
		platformAllowed, err := h.enforcer.Enforce(ctx, principal.Subject, enforcer.PlatformDomain, authzObjEntitlement, authzActRead)
		if err != nil {
			httpx.ErrorContext(w, ctx, http.StatusInternalServerError, httpx.CodeInternal, errors.New("authorization error"))
			return
		}
		if !platformAllowed {
			enforcer.RejectCrossTenant(w, r, principal, authzObjEntitlement, authzActRead, h.auditor, h.enforcer, h.logger)
			return
		}
		targetAccountID = targetRaw
		crossTenantPlatform = true
	}

	if !crossTenantPlatform {
		allowed, err := h.enforcer.Enforce(ctx, principal.Subject, principal.Domain(), authzObjEntitlement, authzActRead)
		if err != nil {
			httpx.ErrorContext(w, ctx, http.StatusInternalServerError, httpx.CodeInternal, errors.New("authorization error"))
			return
		}
		if !allowed {
			platformAllowed, pErr := h.enforcer.Enforce(ctx, principal.Subject, enforcer.PlatformDomain, authzObjEntitlement, authzActRead)
			if pErr != nil || !platformAllowed {
				httpx.ErrorContext(w, ctx, http.StatusForbidden, httpx.CodeForbidden, errors.New("forbidden"))
				return
			}
		}
	}

	days := 14
	if params.Days != nil {
		if *params.Days < 7 || *params.Days > 30 {
			httpx.ErrorContext(w, ctx, http.StatusUnprocessableEntity, httpx.CodeValidationFailed, &httpx.FieldError{
				Field:   "/query/days",
				Message: "days must be between 7 and 30",
			})
			return
		}
		days = *params.Days
	}

	payload, err := h.service.GetUsageTrends(ctx, targetAccountID, days)
	if err != nil {
		h.writeServiceError(w, r, targetAccountID, "get_usage_trends", err)
		return
	}
	h.logHTTP(ctx, payload.AccountId, "get_usage_trends_ok")
	_ = httpx.WriteJSON(w, http.StatusOK, payload)
}

func (s *entitlementsServer) UpdateOrgLimits(w http.ResponseWriter, r *http.Request, params gen.UpdateOrgLimitsParams) {
	s.handler.UpdateOrgLimits(w, r, params)
}

func (s *entitlementsServer) GetEntitlementUsageTrends(w http.ResponseWriter, r *http.Request, params gen.GetEntitlementUsageTrendsParams) {
	s.handler.GetEntitlementUsageTrends(w, r, params)
}

func calcTrendPct(current, previous float64) float64 {
	if previous <= 0 {
		if current <= 0 {
			return 0
		}
		return 100
	}
	return roundDecimal(((current-previous)/previous)*100.0, 1)
}

func readJSONInt64(m map[string]any, key string) (int64, bool) {
	if m == nil {
		return 0, false
	}
	raw, ok := m[key]
	if !ok || raw == nil {
		return 0, false
	}
	switch v := raw.(type) {
	case int:
		return int64(v), true
	case int64:
		return v, true
	case float64:
		return int64(v), true
	case json.Number:
		if i, err := v.Int64(); err == nil {
			return i, true
		}
		if f, err := v.Float64(); err == nil {
			return int64(f), true
		}
	}
	return 0, false
}

func readJSONFloat64(m map[string]any, key string) (float64, bool) {
	if m == nil {
		return 0, false
	}
	raw, ok := m[key]
	if !ok || raw == nil {
		return 0, false
	}
	switch v := raw.(type) {
	case float64:
		return v, true
	case int:
		return float64(v), true
	case int64:
		return float64(v), true
	case json.Number:
		if f, err := v.Float64(); err == nil {
			return f, true
		}
	}
	return 0, false
}

// attachDB injects the shared *gorm.DB used for trends and member/team usage aggregation.
func (s *Service) SetDB(db *gorm.DB) {
	if s != nil {
		s.db = db
	}
}
