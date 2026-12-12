package routines

import (
	"context"
	"fmt"
	"log/slog"
	"strings"

	"gorm.io/gorm/clause"

	"github.com/hugo-ai/hugo/pkg/ports"
)

// ClaimFire atomically inserts a routine_runs row using
// INSERT ... ON CONFLICT (fire_id) DO NOTHING so at most one scheduler across
// cloud, host, and companion claims a given fire_id.
//
// Returns (true, nil) when this caller inserted the row and won the claim,
// (false, nil) when fire_id was already claimed, or (false, err) on validation,
// missing-account, or database failure.
func (r *RoutineRunRepo) ClaimFire(ctx context.Context, run RoutineRun) (bool, error) {
	ctx, acct, err := requireContextAccount(ctx)
	if err != nil {
		return false, err
	}
	if strings.TrimSpace(run.FireID) == "" ||
		strings.TrimSpace(run.RoutineID) == "" ||
		strings.TrimSpace(run.TriggerID) == "" {
		return false, fmt.Errorf("%w: fire_id, routine_id, and trigger_id are required", ports.ErrInvalidInput)
	}
	if err := validateAccountMatch(acct, run.AccountID); err != nil {
		return false, err
	}

	run.AccountID = acct
	if run.Status == "" {
		run.Status = "pending"
	}
	run.ScheduledAt = normalizeTimeUTC(run.ScheduledAt, true)
	run.CreatedAt = normalizeTimeUTC(run.CreatedAt, true)

	tx := r.store.dbFromContext(ctx).Clauses(clause.OnConflict{
		Columns:   []clause.Column{{Name: "fire_id"}},
		DoNothing: true,
	}).Create(&run)
	if tx.Error != nil {
		mapped := mapDBError(tx.Error)
		r.logClaimOutcome(ctx, acct, run, "error")
		return false, mapped
	}

	won := tx.RowsAffected == 1
	outcome := "duplicate"
	if won {
		outcome = "claimed"
	}
	r.logClaimOutcome(ctx, acct, run, outcome)
	return won, nil
}

func (r *RoutineRunRepo) logClaimOutcome(ctx context.Context, accountID string, run RoutineRun, outcome string) {
	if r.store == nil || r.store.logger == nil {
		return
	}
	runID := ""
	if run.RunID != nil {
		runID = *run.RunID
	}
	r.store.logger.InfoContext(ctx, "db.db_routines",
		slog.String("account_id", accountID),
		slog.String("bot_id", ""),
		slog.String("run_id", runID),
		slog.String("routine_id", run.RoutineID),
		slog.String("fire_id", run.FireID),
		slog.String("outcome", outcome),
	)
}
