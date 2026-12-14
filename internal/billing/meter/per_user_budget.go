package meter

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"math"
	"sort"
	"strings"
	"time"

	"gorm.io/gorm"
	"gorm.io/gorm/clause"

	storebilling "github.com/hugo-ai/hugo/internal/store/billing"
	"github.com/hugo-ai/hugo/pkg/ports"
)

const (
	// microsPerCent converts integer USD cents into ledger micro-dollars (1 USD = 1_000_000 micros = 100 cents).
	microsPerCent int64 = 10_000

	// MaxPerUserBudgetCents caps per-user budget thresholds so cents * microsPerCent never overflows int64.
	MaxPerUserBudgetCents int64 = math.MaxInt64 / microsPerCent

	// DefaultBudgetAlertSender is the default From address for soft per-user budget alert emails.
	DefaultBudgetAlertSender = "billing-alerts@hugo.localtest.me"
)

// ErrPerUserBudgetExceeded wraps ports.ErrBudgetExceeded so callers can match
// either generic budget stops or the specific per-user hard budget cap (CR-035).
var ErrPerUserBudgetExceeded = fmt.Errorf("%w: per-user hard budget exceeded", ports.ErrBudgetExceeded)

// OrgPerUserBudgetRow maps `org_per_user_budgets` (0032_fleet_budgets_limits_sso_prompts.sql).
type OrgPerUserBudgetRow struct {
	AccountID       string    `gorm:"column:account_id;primaryKey;size:26;not null"`
	Enabled         bool      `gorm:"column:enabled;not null"`
	SoftBudgetCents int64     `gorm:"column:soft_budget_cents;not null"`
	HardBudgetCents int64     `gorm:"column:hard_budget_cents;not null"`
	Version         int64     `gorm:"column:version;not null"`
	UpdatedBy       string    `gorm:"column:updated_by;type:text;not null"`
	UpdatedAt       time.Time `gorm:"column:updated_at;not null"`
}

func (OrgPerUserBudgetRow) TableName() string { return "org_per_user_budgets" }

// PerUserBudgetAlertRow maps `per_user_budget_alerts` (0032_fleet_budgets_limits_sso_prompts.sql).
type PerUserBudgetAlertRow struct {
	AccountID       string    `gorm:"column:account_id;primaryKey;size:26;not null"`
	UserID          string    `gorm:"column:user_id;primaryKey;size:26;not null"`
	Period          string    `gorm:"column:period;primaryKey;type:text;not null"`
	SpendCents      int64     `gorm:"column:spend_cents;not null"`
	SoftBudgetCents int64     `gorm:"column:soft_budget_cents;not null"`
	RecipientEmail  string    `gorm:"column:recipient_email;type:text;not null"`
	SentAt          time.Time `gorm:"column:sent_at;not null"`
}

func (PerUserBudgetAlertRow) TableName() string { return "per_user_budget_alerts" }

// PerUserBudgetConfig is the org-wide per-member monthly budget policy.
type PerUserBudgetConfig struct {
	Enabled         bool
	SoftBudgetCents int64
	HardBudgetCents int64
	Version         int64
	UpdatedBy       string
	UpdatedAt       *time.Time
}

// PerUserBudgetMember summarizes one member's current-period HUGO Cloud spend
// relative to the org-wide per-user soft and hard caps.
type PerUserBudgetMember struct {
	UserID          string
	Email           string
	DisplayName     string
	Role            string
	SpendMicros     int64
	SpendCents      int64
	SoftPct         int
	HardPct         int
	Status          string // "ok" | "soft_alert_sent" | "hard_stopped"
	SoftAlertSentAt *time.Time
}

// PerUserBudgetCheckResult captures the decision of CheckAndAlert.
type PerUserBudgetCheckResult struct {
	Allowed         bool
	Enabled         bool
	Period          string
	UserID          string
	SpendMicros     int64
	SpendCents      int64
	SoftBudgetCents int64
	HardBudgetCents int64
	SoftAlertSent   bool
	HardStopped     bool
}

// PerUserBudgetStore persists org-wide per-user budgets, tracks once-per-period
// soft alert email emissions, and enforces per-member hard stops (CR-035).
type PerUserBudgetStore struct {
	dialect storebilling.Dialect
	db      *gorm.DB
	clock   ports.Clock
	mail    ports.Mail
	logger  *slog.Logger
	sender  string
}

// NewPerUserBudgetStore builds a PerUserBudgetStore over store.
func NewPerUserBudgetStore(store *storebilling.Store, clock ports.Clock, mail ports.Mail, logger *slog.Logger) *PerUserBudgetStore {
	if store == nil {
		return nil
	}
	if clock == nil {
		clock = ports.RealClock{}
	}
	if logger == nil {
		logger = slog.New(slog.DiscardHandler)
	}
	return &PerUserBudgetStore{
		dialect: store.Dialect(),
		db:      store.DB(),
		clock:   clock,
		mail:    mail,
		logger:  logger,
		sender:  DefaultBudgetAlertSender,
	}
}

// SetMail attaches or replaces the outbound ports.Mail implementation.
func (s *PerUserBudgetStore) SetMail(mail ports.Mail) {
	if s != nil {
		s.mail = mail
	}
}

// GetConfig returns the active org-wide per-user budget config (or a disabled
// zero default when no row exists yet).
func (s *PerUserBudgetStore) GetConfig(ctx context.Context, accountID string) (PerUserBudgetConfig, error) {
	if s == nil || s.db == nil {
		return PerUserBudgetConfig{Version: 1}, nil
	}
	accountID = trimChar26(accountID)
	if accountID == "" {
		return PerUserBudgetConfig{}, ports.ErrInvalidInput
	}
	if !sqlTableExists(ctx, s.db, "org_per_user_budgets") {
		return PerUserBudgetConfig{Version: 0}, nil
	}
	var row OrgPerUserBudgetRow
	err := s.db.WithContext(ctx).
		Where("account_id = ?", accountID).
		Take(&row).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return PerUserBudgetConfig{Version: 0}, nil
	}
	if err != nil {
		return PerUserBudgetConfig{}, mapGormErr(err)
	}
	uAt := row.UpdatedAt.UTC()
	return PerUserBudgetConfig{
		Enabled:         row.Enabled,
		SoftBudgetCents: row.SoftBudgetCents,
		HardBudgetCents: row.HardBudgetCents,
		Version:         row.Version,
		UpdatedBy:       strings.TrimSpace(row.UpdatedBy),
		UpdatedAt:       &uAt,
	}, nil
}

// PutConfig creates or updates the org-wide per-user budget configuration.
// When baseVersion is provided, optimistic concurrency is enforced against version
// (0 for an unconfigured org, or the current stored version >= 1 for updates).
func (s *PerUserBudgetStore) PutConfig(
	ctx context.Context,
	accountID string,
	cfg PerUserBudgetConfig,
	baseVersion *int64,
	updatedBy string,
) (PerUserBudgetConfig, error) {
	if s == nil || s.db == nil {
		return PerUserBudgetConfig{}, errors.New("meter: per-user budget store unavailable")
	}
	accountID = trimChar26(accountID)
	if accountID == "" {
		return PerUserBudgetConfig{}, ports.ErrInvalidInput
	}
	if cfg.SoftBudgetCents < 0 || cfg.HardBudgetCents < 0 {
		return PerUserBudgetConfig{}, fmt.Errorf("%w: budget cents must be >= 0", ports.ErrInvalidInput)
	}
	if cfg.SoftBudgetCents > MaxPerUserBudgetCents || cfg.HardBudgetCents > MaxPerUserBudgetCents {
		return PerUserBudgetConfig{}, fmt.Errorf("%w: budget cents must be <= %d", ports.ErrInvalidInput, MaxPerUserBudgetCents)
	}
	if cfg.SoftBudgetCents > 0 && cfg.HardBudgetCents > 0 && cfg.SoftBudgetCents > cfg.HardBudgetCents {
		return PerUserBudgetConfig{}, fmt.Errorf("%w: soft_budget_cents must be <= hard_budget_cents", ports.ErrInvalidInput)
	}

	now := s.clock.Now().UTC()
	var saved PerUserBudgetConfig
	err := s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if err := setPostgresAccountConfig(ctx, s.dialect, tx, accountID); err != nil {
			return err
		}
		var existing OrgPerUserBudgetRow
		qErr := tx.Where("account_id = ?", accountID).Take(&existing).Error
		if errors.Is(qErr, gorm.ErrRecordNotFound) {
			if baseVersion != nil && *baseVersion != 0 {
				return ports.ErrConflict
			}
			row := OrgPerUserBudgetRow{
				AccountID:       accountID,
				Enabled:         cfg.Enabled,
				SoftBudgetCents: cfg.SoftBudgetCents,
				HardBudgetCents: cfg.HardBudgetCents,
				Version:         1,
				UpdatedBy:       strings.TrimSpace(updatedBy),
				UpdatedAt:       now,
			}
			if cErr := tx.Create(&row).Error; cErr != nil {
				return mapGormErr(cErr)
			}
			uAt := row.UpdatedAt.UTC()
			saved = PerUserBudgetConfig{
				Enabled:         row.Enabled,
				SoftBudgetCents: row.SoftBudgetCents,
				HardBudgetCents: row.HardBudgetCents,
				Version:         row.Version,
				UpdatedBy:       row.UpdatedBy,
				UpdatedAt:       &uAt,
			}
			return nil
		}
		if qErr != nil {
			return mapGormErr(qErr)
		}
		if baseVersion != nil && existing.Version != *baseVersion {
			return ports.ErrConflict
		}
		nextVer := existing.Version + 1
		res := tx.Model(&OrgPerUserBudgetRow{}).
			Where("account_id = ? AND version = ?", accountID, existing.Version).
			Updates(map[string]any{
				"enabled":           cfg.Enabled,
				"soft_budget_cents": cfg.SoftBudgetCents,
				"hard_budget_cents": cfg.HardBudgetCents,
				"version":           nextVer,
				"updated_by":        strings.TrimSpace(updatedBy),
				"updated_at":        now,
			})
		if res.Error != nil {
			return mapGormErr(res.Error)
		}
		if res.RowsAffected == 0 {
			return ports.ErrConflict
		}
		uAt := now
		saved = PerUserBudgetConfig{
			Enabled:         cfg.Enabled,
			SoftBudgetCents: cfg.SoftBudgetCents,
			HardBudgetCents: cfg.HardBudgetCents,
			Version:         nextVer,
			UpdatedBy:       strings.TrimSpace(updatedBy),
			UpdatedAt:       &uAt,
		}
		return nil
	})
	if err != nil {
		return PerUserBudgetConfig{}, err
	}
	return saved, nil
}

// MemberStatuses returns the active org-wide per-user budget config alongside
// every organization member's current calendar-month HUGO Cloud spend and status.
func (s *PerUserBudgetStore) MemberStatuses(
	ctx context.Context,
	accountID string,
	at time.Time,
) (string, PerUserBudgetConfig, []PerUserBudgetMember, error) {
	accountID = trimChar26(accountID)
	if accountID == "" {
		return "", PerUserBudgetConfig{}, nil, ports.ErrInvalidInput
	}
	if at.IsZero() {
		at = s.clock.Now().UTC()
	} else {
		at = at.UTC()
	}
	period, start, end := billingMonthWindow(at)

	cfg, err := s.GetConfig(ctx, accountID)
	if err != nil {
		return "", PerUserBudgetConfig{}, nil, err
	}

	spendByUser, err := s.monthlyCloudSpendByUser(ctx, accountID, start, end)
	if err != nil {
		return "", PerUserBudgetConfig{}, nil, err
	}
	alertsByUser, err := s.alertsForPeriod(ctx, accountID, period)
	if err != nil {
		return "", PerUserBudgetConfig{}, nil, err
	}

	members := make([]PerUserBudgetMember, 0)
	seen := make(map[string]struct{})

	if sqlTableExists(ctx, s.db, "memberships") && sqlTableExists(ctx, s.db, "users") {
		type mRow struct {
			UserID      string  `gorm:"column:user_id"`
			Role        string  `gorm:"column:role"`
			Email       string  `gorm:"column:email"`
			DisplayName *string `gorm:"column:display_name"`
		}
		var rows []mRow
		q := s.db.WithContext(ctx).
			Table("memberships m").
			Joins("JOIN users u ON u.id = m.user_id").
			Where("m.account_id = ?", accountID)
		if sqlColumnExists(ctx, s.db, "memberships", "role") {
			q = q.Select("m.user_id, COALESCE(m.role, 'member') AS role, u.email, u.display_name")
		} else if sqlTableExists(ctx, s.db, "grants") {
			q = q.Select("m.user_id, COALESCE((SELECT g.role FROM grants g WHERE g.account_id = m.account_id AND g.user_id = m.user_id AND g.scope_type IN ('acct', 'account') ORDER BY CASE LOWER(g.role) WHEN 'owner' THEN 0 WHEN 'admin' THEN 1 ELSE 2 END ASC, g.id ASC LIMIT 1), 'member') AS role, u.email, u.display_name")
		} else {
			q = q.Select("m.user_id, 'member' AS role, u.email, u.display_name")
		}
		if err := q.Order("u.email ASC").Find(&rows).Error; err != nil {
			return "", PerUserBudgetConfig{}, nil, mapGormErr(err)
		}
		for _, r := range rows {
			uid := trimChar26(r.UserID)
			if uid == "" {
				continue
			}
			seen[uid] = struct{}{}
			display := strings.TrimSpace(r.Email)
			if r.DisplayName != nil && strings.TrimSpace(*r.DisplayName) != "" {
				display = strings.TrimSpace(*r.DisplayName)
			}
			members = append(members, buildMemberStatus(uid, strings.TrimSpace(r.Email), display, strings.TrimSpace(r.Role), spendByUser[uid], alertsByUser[uid], cfg))
		}
	}

	// Include any user_id with usage in this period not already listed in memberships.
	for uid, spendMicros := range spendByUser {
		if _, ok := seen[uid]; ok || uid == "" {
			continue
		}
		email, display := s.lookupUserContact(ctx, uid)
		if email == "" {
			email = uid + "@unknown.local"
		}
		if display == "" {
			display = email
		}
		members = append(members, buildMemberStatus(uid, email, display, "member", spendMicros, alertsByUser[uid], cfg))
	}

	// Sort highest spend first, then by display name for deterministic rendering.
	sort.SliceStable(members, func(i, j int) bool {
		if members[i].SpendMicros != members[j].SpendMicros {
			return members[i].SpendMicros > members[j].SpendMicros
		}
		return members[i].DisplayName < members[j].DisplayName
	})

	return period, cfg, members, nil
}

// CheckAndAlert evaluates the org-wide per-user budget for (accountID, userID):
//   - Non-hugo_cloud calls (BYOK, local, platform_included) are always allowed.
//   - If enabled and spend reaches soft_budget_cents, atomically sends one
//     soft-budget alert email per (account, user, period) via ports.Mail.
//   - If enabled and spend (or spend + additionalCloudMicros) crosses
//     hard_budget_cents, returns ErrPerUserBudgetExceeded (stop usage for this
//     user only; other members below cap continue unimpeded).
func (s *PerUserBudgetStore) CheckAndAlert(
	ctx context.Context,
	accountID, userID string,
	additionalCloudMicros int64,
	hostedBy ports.HostedBy,
	at time.Time,
) (PerUserBudgetCheckResult, error) {
	if at.IsZero() {
		if s != nil && s.clock != nil {
			at = s.clock.Now().UTC()
		} else {
			at = time.Now().UTC()
		}
	} else {
		at = at.UTC()
	}
	period, start, end := billingMonthWindow(at)

	if s == nil || s.db == nil || !hostedBy.IsCloudBilled() {
		return PerUserBudgetCheckResult{Allowed: true, Period: period, UserID: userID}, nil
	}
	accountID = trimChar26(accountID)
	userID = trimChar26(userID)
	if accountID == "" || userID == "" {
		return PerUserBudgetCheckResult{Allowed: true, Period: period, UserID: userID}, nil
	}
	if additionalCloudMicros < 0 {
		additionalCloudMicros = 0
	}

	cfg, err := s.GetConfig(ctx, accountID)
	if err != nil {
		return PerUserBudgetCheckResult{}, err
	}
	res := PerUserBudgetCheckResult{
		Allowed:         true,
		Enabled:         cfg.Enabled,
		Period:          period,
		UserID:          userID,
		SoftBudgetCents: cfg.SoftBudgetCents,
		HardBudgetCents: cfg.HardBudgetCents,
	}
	if !cfg.Enabled {
		return res, nil
	}

	spendMicros, err := s.monthlyUserCloudSpend(ctx, accountID, userID, start, end)
	if err != nil {
		return PerUserBudgetCheckResult{}, err
	}
	res.SpendMicros = spendMicros
	res.SpendCents = (spendMicros + microsPerCent/2) / microsPerCent

	projectedMicros := spendMicros + additionalCloudMicros
	if projectedMicros < spendMicros {
		projectedMicros = spendMicros
	}

	// Soft threshold: emit budget alert email at most once per (account, user, period).
	if cfg.SoftBudgetCents > 0 {
		softMicros := cfg.SoftBudgetCents * microsPerCent
		if spendMicros >= softMicros || projectedMicros >= softMicros {
			sent, alertErr := s.recordAndSendSoftAlert(ctx, accountID, userID, period, res.SpendCents, cfg.SoftBudgetCents, at)
			if alertErr != nil {
				s.logger.WarnContext(ctx, "billing.per_user_budget.soft_alert_error",
					slog.String("account_id", accountID),
					slog.String("period", period),
					slog.String("error", alertErr.Error()),
				)
			} else if sent {
				res.SoftAlertSent = true
			}
		}
	}

	// Hard threshold: stop metered usage for this member.
	if cfg.HardBudgetCents > 0 {
		hardMicros := cfg.HardBudgetCents * microsPerCent
		if spendMicros >= hardMicros || projectedMicros > hardMicros {
			res.Allowed = false
			res.HardStopped = true
			s.logger.WarnContext(ctx, "billing.per_user_budget.hard_stopped",
				slog.String("account_id", accountID),
				slog.String("period", period),
				slog.Int64("spend_cents", res.SpendCents),
				slog.Int64("hard_budget_cents", cfg.HardBudgetCents),
			)
			return res, ErrPerUserBudgetExceeded
		}
	}

	return res, nil
}

// EvaluateSoftAlert evaluates soft-budget alerting for userID after a new
// hugo_cloud usage row is recorded (never returns a hard stop error).
func (s *PerUserBudgetStore) EvaluateSoftAlert(ctx context.Context, accountID, userID string, at time.Time) (bool, error) {
	res, err := s.CheckAndAlert(ctx, accountID, userID, 0, ports.HostedByHugoCloud, at)
	if err != nil && !errors.Is(err, ErrPerUserBudgetExceeded) {
		return false, err
	}
	return res.SoftAlertSent, nil
}

// EvaluateAllMembersSoftAlerts checks all org members after an admin updates
// the per-user budget so anyone already over the newly saved soft threshold
// receives their once-per-period soft alert email immediately.
func (s *PerUserBudgetStore) EvaluateAllMembersSoftAlerts(ctx context.Context, accountID string, at time.Time) {
	if s == nil || s.db == nil {
		return
	}
	_, cfg, members, err := s.MemberStatuses(ctx, accountID, at)
	if err != nil || !cfg.Enabled || cfg.SoftBudgetCents <= 0 {
		return
	}
	for _, m := range members {
		if m.SoftAlertSentAt == nil && m.SpendMicros >= cfg.SoftBudgetCents*microsPerCent {
			_, _ = s.EvaluateSoftAlert(ctx, accountID, m.UserID, at)
		}
	}
}

func (s *PerUserBudgetStore) recordAndSendSoftAlert(
	ctx context.Context,
	accountID, userID, period string,
	spendCents, softBudgetCents int64,
	at time.Time,
) (bool, error) {
	if !sqlTableExists(ctx, s.db, "per_user_budget_alerts") {
		return false, nil
	}
	if s.mail == nil {
		s.logger.WarnContext(ctx, "billing.per_user_budget.mail_provider_unconfigured",
			slog.String("account_id", accountID),
			slog.String("period", period),
		)
		return false, nil
	}
	email, displayName := s.lookupUserContact(ctx, userID)
	if email == "" {
		s.logger.WarnContext(ctx, "billing.per_user_budget.recipient_email_missing",
			slog.String("account_id", accountID),
			slog.String("period", period),
		)
		return false, nil
	}

	won := false
	err := s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if err := setPostgresAccountConfig(ctx, s.dialect, tx, accountID); err != nil {
			return err
		}
		row := PerUserBudgetAlertRow{
			AccountID:       accountID,
			UserID:          userID,
			Period:          period,
			SpendCents:      spendCents,
			SoftBudgetCents: softBudgetCents,
			RecipientEmail:  email,
			SentAt:          at.UTC(),
		}
		res := tx.Clauses(clause.OnConflict{
			Columns:   []clause.Column{{Name: "account_id"}, {Name: "user_id"}, {Name: "period"}},
			DoNothing: true,
		}).Create(&row)
		if res.Error != nil {
			return mapGormErr(res.Error)
		}
		won = res.RowsAffected > 0
		return nil
	})
	if err != nil || !won {
		return false, err
	}

	if displayName == "" {
		displayName = email
	}
	subject := fmt.Sprintf("[HuGo] Monthly soft budget threshold reached (%s)", period)
	body := fmt.Sprintf(
		"Hello %s,\n\nYour HUGO Cloud inference spend for billing period %s has reached $%.2f, crossing your organization's per-user soft budget threshold of $%.2f.\n\nThis is a once-per-period notice. Metered HUGO Cloud usage continues until your organization's per-user hard cap is reached.\n",
		displayName,
		period,
		float64(spendCents)/100.0,
		float64(softBudgetCents)/100.0,
	)
	_, mailErr := s.mail.Send(ctx, ports.MailMessage{
		AccountID:      accountID,
		From:           s.sender,
		To:             []string{email},
		Subject:        subject,
		TextBody:       body,
		IdempotencyKey: fmt.Sprintf("per-user-budget-soft:%s:%s:%s", accountID, userID, period),
	})
	if mailErr != nil {
		// Release the dedup slot on delivery failure so transient mail errors can retry.
		_ = s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
			if err := setPostgresAccountConfig(ctx, s.dialect, tx, accountID); err != nil {
				return err
			}
			return tx.Where("account_id = ? AND user_id = ? AND period = ?", accountID, userID, period).
				Delete(&PerUserBudgetAlertRow{}).Error
		})
		s.logger.WarnContext(ctx, "billing.per_user_budget.mail_send_failed",
			slog.String("account_id", accountID),
			slog.String("period", period),
			slog.String("error", mailErr.Error()),
		)
		return false, mailErr
	}
	return true, nil
}

func (s *PerUserBudgetStore) monthlyUserCloudSpend(ctx context.Context, accountID, userID string, start, end time.Time) (int64, error) {
	if !sqlTableExists(ctx, s.db, "usage_ledger") {
		return 0, nil
	}
	var total int64
	err := s.db.WithContext(ctx).
		Table("usage_ledger").
		Select("COALESCE(SUM(CASE WHEN billed_cost_micros > 0 THEN billed_cost_micros ELSE cost_micros END), 0)").
		Where("account_id = ? AND user_id = ? AND hosted_by = ? AND at >= ? AND at < ?",
			accountID, userID, string(ports.HostedByHugoCloud), start.UTC(), end.UTC()).
		Scan(&total).Error
	if err != nil {
		return 0, mapGormErr(err)
	}
	return total, nil
}

func (s *PerUserBudgetStore) monthlyCloudSpendByUser(ctx context.Context, accountID string, start, end time.Time) (map[string]int64, error) {
	out := make(map[string]int64)
	if !sqlTableExists(ctx, s.db, "usage_ledger") {
		return out, nil
	}
	type row struct {
		UserID string `gorm:"column:user_id"`
		Total  int64  `gorm:"column:total"`
	}
	var rows []row
	err := s.db.WithContext(ctx).
		Table("usage_ledger").
		Select("user_id, COALESCE(SUM(CASE WHEN billed_cost_micros > 0 THEN billed_cost_micros ELSE cost_micros END), 0) AS total").
		Where("account_id = ? AND user_id IS NOT NULL AND user_id <> '' AND hosted_by = ? AND at >= ? AND at < ?",
			accountID, string(ports.HostedByHugoCloud), start.UTC(), end.UTC()).
		Group("user_id").
		Find(&rows).Error
	if err != nil {
		return nil, mapGormErr(err)
	}
	for _, r := range rows {
		uid := trimChar26(r.UserID)
		if uid != "" {
			out[uid] = r.Total
		}
	}
	return out, nil
}

func (s *PerUserBudgetStore) alertsForPeriod(ctx context.Context, accountID, period string) (map[string]time.Time, error) {
	out := make(map[string]time.Time)
	if !sqlTableExists(ctx, s.db, "per_user_budget_alerts") {
		return out, nil
	}
	var rows []PerUserBudgetAlertRow
	if err := s.db.WithContext(ctx).
		Where("account_id = ? AND period = ?", accountID, period).
		Find(&rows).Error; err != nil {
		return nil, mapGormErr(err)
	}
	for _, r := range rows {
		uid := trimChar26(r.UserID)
		if uid != "" {
			out[uid] = r.SentAt.UTC()
		}
	}
	return out, nil
}

func (s *PerUserBudgetStore) lookupUserContact(ctx context.Context, userID string) (email, displayName string) {
	if s.db == nil || userID == "" || !sqlTableExists(ctx, s.db, "users") {
		return "", ""
	}
	type uRow struct {
		Email       string  `gorm:"column:email"`
		DisplayName *string `gorm:"column:display_name"`
	}
	var r uRow
	if err := s.db.WithContext(ctx).Table("users").
		Select("email, display_name").
		Where("id = ?", userID).
		Take(&r).Error; err != nil {
		return "", ""
	}
	email = strings.TrimSpace(r.Email)
	if r.DisplayName != nil {
		displayName = strings.TrimSpace(*r.DisplayName)
	}
	return email, displayName
}

func safeBudgetPct(spendMicros, budgetCents int64) int {
	if budgetCents <= 0 || spendMicros <= 0 {
		return 0
	}
	denom := float64(budgetCents) * float64(microsPerCent)
	if denom <= 0 {
		return 0
	}
	pct := math.Floor((float64(spendMicros) * 100.0) / denom)
	if pct >= float64(math.MaxInt32) {
		return math.MaxInt32
	}
	return int(pct)
}

func buildMemberStatus(
	userID, email, displayName, role string,
	spendMicros int64,
	alertSentAt time.Time,
	cfg PerUserBudgetConfig,
) PerUserBudgetMember {
	spendCents := (spendMicros + microsPerCent/2) / microsPerCent
	softPct := safeBudgetPct(spendMicros, cfg.SoftBudgetCents)
	hardPct := safeBudgetPct(spendMicros, cfg.HardBudgetCents)
	status := "ok"
	var alertPtr *time.Time
	if !alertSentAt.IsZero() {
		t := alertSentAt.UTC()
		alertPtr = &t
	}
	if cfg.Enabled {
		if cfg.HardBudgetCents > 0 && cfg.HardBudgetCents <= MaxPerUserBudgetCents && spendMicros >= cfg.HardBudgetCents*microsPerCent {
			status = "hard_stopped"
		} else if cfg.SoftBudgetCents > 0 && cfg.SoftBudgetCents <= MaxPerUserBudgetCents && (alertPtr != nil || spendMicros >= cfg.SoftBudgetCents*microsPerCent) {
			status = "soft_alert_sent"
		}
	}
	return PerUserBudgetMember{
		UserID:          userID,
		Email:           email,
		DisplayName:     displayName,
		Role:            role,
		SpendMicros:     spendMicros,
		SpendCents:      spendCents,
		SoftPct:         softPct,
		HardPct:         hardPct,
		Status:          status,
		SoftAlertSentAt: alertPtr,
	}
}

func sqlTableExists(ctx context.Context, db *gorm.DB, table string) bool {
	if db == nil || strings.TrimSpace(table) == "" {
		return false
	}
	dialect := ""
	if db.Dialector != nil {
		dialect = strings.ToLower(strings.TrimSpace(db.Dialector.Name()))
	}
	var cnt int64
	if strings.Contains(dialect, "sqlite") {
		if err := db.WithContext(ctx).Raw("SELECT COUNT(*) FROM sqlite_master WHERE type = 'table' AND name = ?", table).Scan(&cnt).Error; err == nil {
			return cnt > 0
		}
		return false
	}
	if strings.Contains(dialect, "postgres") {
		if err := db.WithContext(ctx).Raw("SELECT COUNT(*) FROM information_schema.tables WHERE table_schema = current_schema() AND table_name = ?", table).Scan(&cnt).Error; err == nil {
			return cnt > 0
		}
		return false
	}
	return db.WithContext(ctx).Migrator().HasTable(table)
}

func sqlColumnExists(ctx context.Context, db *gorm.DB, table, column string) bool {
	if db == nil || strings.TrimSpace(table) == "" || strings.TrimSpace(column) == "" {
		return false
	}
	dialect := ""
	if db.Dialector != nil {
		dialect = strings.ToLower(strings.TrimSpace(db.Dialector.Name()))
	}
	var cnt int64
	if strings.Contains(dialect, "sqlite") {
		query := fmt.Sprintf("SELECT COUNT(*) FROM pragma_table_info(%q) WHERE name = ?", table)
		if err := db.WithContext(ctx).Raw(query, column).Scan(&cnt).Error; err == nil {
			return cnt > 0
		}
		return false
	}
	if strings.Contains(dialect, "postgres") {
		if err := db.WithContext(ctx).Raw("SELECT COUNT(*) FROM information_schema.columns WHERE table_schema = current_schema() AND table_name = ? AND column_name = ?", table, column).Scan(&cnt).Error; err == nil {
			return cnt > 0
		}
		return false
	}
	return db.WithContext(ctx).Migrator().HasColumn(table, column)
}
