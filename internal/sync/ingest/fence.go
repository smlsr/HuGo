package ingest

import (
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"gorm.io/gorm"
	"gorm.io/gorm/clause"

	"github.com/hugo-ai/hugo/api/gen"
	"github.com/hugo-ai/hugo/internal/store/bots"
	"github.com/hugo-ai/hugo/internal/store/devices"
)

var terminalRunStatuses = []string{"done", "failed", "cancelled", "interrupted"}

func isTerminalRunStatus(status string) bool {
	switch strings.ToLower(strings.TrimSpace(status)) {
	case "done", "failed", "cancelled", "interrupted":
		return true
	default:
		return false
	}
}

// fenceCheckResult captures the lease-fence check outcome for one event.
type fenceCheckResult struct {
	Stale          bool
	BotID          string
	RunID          string
	ConversationID string
	Origin         string
	PresentedFence int64
	CurrentFence   int64
}

type eventIdentity struct {
	BotID          string
	RunID          string
	ConversationID string
	Origin         string
	RoutineID      string
	FireID         string
	ApprovalID     string
	CallID         string
}

// checkFenceTx inspects the bot's current lease in bot_leases and reports
// whether env.Fence is strictly below the active lease fence. When env.BotID
// is omitted on the envelope, checkFenceTx resolves bot_id from the payload
// and referenced tenant entities (approvals, tool_calls, routine_runs, runs,
// conversations, routines) so stale lease holders cannot bypass fencing by
// omitting bot_id.
func checkFenceTx(tx *gorm.DB, acct string, env gen.EventEnvelope) (fenceCheckResult, error) {
	id := extractEventIdentityFull(env)

	// 1. Resolve run_id from approvals when approval_id is referenced.
	if id.RunID == "" && id.ApprovalID != "" {
		var row struct {
			RunID string `gorm:"column:run_id"`
		}
		err := tx.Table("approvals").
			Select("run_id").
			Where("id = ? AND account_id = ?", id.ApprovalID, acct).
			Take(&row).Error
		if err == nil {
			id.RunID = strings.TrimRight(row.RunID, " ")
		} else if !errors.Is(err, gorm.ErrRecordNotFound) {
			return fenceCheckResult{}, fmt.Errorf("fence lookup approval %s: %w", id.ApprovalID, err)
		}
	}

	// 2. Resolve run_id from tool_calls when call_id/tool_call_id is referenced.
	if id.RunID == "" && id.CallID != "" {
		var row struct {
			RunID string `gorm:"column:run_id"`
		}
		err := tx.Table("tool_calls").
			Select("run_id").
			Where("id = ? AND account_id = ?", id.CallID, acct).
			Take(&row).Error
		if err == nil {
			id.RunID = strings.TrimRight(row.RunID, " ")
		} else if !errors.Is(err, gorm.ErrRecordNotFound) {
			return fenceCheckResult{}, fmt.Errorf("fence lookup tool_call %s: %w", id.CallID, err)
		}
	}

	// 3. Resolve routine_id / run_id from routine_runs when fire_id is referenced.
	if (id.RoutineID == "" || id.RunID == "") && id.FireID != "" {
		var row struct {
			RoutineID string  `gorm:"column:routine_id"`
			RunID     *string `gorm:"column:run_id"`
		}
		err := tx.Table("routine_runs").
			Select("routine_id, run_id").
			Where("fire_id = ? AND account_id = ?", id.FireID, acct).
			Take(&row).Error
		if err == nil {
			if id.RoutineID == "" {
				id.RoutineID = strings.TrimRight(row.RoutineID, " ")
			}
			if id.RunID == "" && row.RunID != nil {
				id.RunID = strings.TrimRight(*row.RunID, " ")
			}
		} else if !errors.Is(err, gorm.ErrRecordNotFound) {
			return fenceCheckResult{}, fmt.Errorf("fence lookup routine_run %s: %w", id.FireID, err)
		}
	}

	// 4. Resolve bot_id (and conversation_id/origin) from runs when run_id is known.
	if id.BotID == "" && id.RunID != "" {
		var runRow struct {
			BotID          string `gorm:"column:bot_id"`
			ConversationID string `gorm:"column:conversation_id"`
			Origin         string `gorm:"column:origin"`
		}
		err := tx.Table("runs").
			Select("bot_id, conversation_id, origin").
			Where("id = ? AND account_id = ?", id.RunID, acct).
			Take(&runRow).Error
		if err == nil {
			id.BotID = strings.TrimRight(runRow.BotID, " ")
			if id.ConversationID == "" {
				id.ConversationID = strings.TrimRight(runRow.ConversationID, " ")
			}
			if id.Origin == "" {
				id.Origin = runRow.Origin
			}
		} else if !errors.Is(err, gorm.ErrRecordNotFound) {
			return fenceCheckResult{}, fmt.Errorf("fence lookup run %s: %w", id.RunID, err)
		}
	}

	// 5. Resolve bot_id from conversations when conversation_id is known.
	if id.BotID == "" && id.ConversationID != "" {
		var convRow struct {
			BotID *string `gorm:"column:bot_id"`
		}
		err := tx.Table("conversations").
			Select("bot_id").
			Where("id = ? AND account_id = ?", id.ConversationID, acct).
			Take(&convRow).Error
		if err == nil && convRow.BotID != nil {
			id.BotID = strings.TrimRight(*convRow.BotID, " ")
		} else if err != nil && !errors.Is(err, gorm.ErrRecordNotFound) {
			return fenceCheckResult{}, fmt.Errorf("fence lookup conversation %s: %w", id.ConversationID, err)
		}
	}

	// 6. Resolve bot_id from routines when routine_id is known.
	if id.BotID == "" && id.RoutineID != "" {
		var rtnRow struct {
			BotID string `gorm:"column:bot_id"`
		}
		err := tx.Table("routines").
			Select("bot_id").
			Where("id = ? AND account_id = ?", id.RoutineID, acct).
			Take(&rtnRow).Error
		if err == nil {
			id.BotID = strings.TrimRight(rtnRow.BotID, " ")
		} else if !errors.Is(err, gorm.ErrRecordNotFound) {
			return fenceCheckResult{}, fmt.Errorf("fence lookup routine %s: %w", id.RoutineID, err)
		}
	}

	res := fenceCheckResult{
		BotID:          id.BotID,
		RunID:          id.RunID,
		ConversationID: id.ConversationID,
		Origin:         id.Origin,
		PresentedFence: env.Fence,
	}
	if id.BotID == "" {
		return res, nil
	}

	var lease devices.BotLease
	err := tx.Where("bot_id = ? AND account_id = ?", id.BotID, acct).Take(&lease).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return res, nil
	}
	if err != nil {
		return fenceCheckResult{}, fmt.Errorf("fence lookup bot_lease %s: %w", id.BotID, err)
	}

	res.CurrentFence = lease.Fence
	if env.Fence < lease.Fence {
		res.Stale = true
	}
	return res, nil
}

// markRunInterruptedTx marks a non-terminal run referenced by a stale-fence
// event as "interrupted" inside the active ingest transaction and builds a
// cloud-emitted run.interrupted event envelope for post-commit bus publication.
// Already-terminal runs ("done", "failed", "cancelled", "interrupted"), runs
// owned by a current or newer lease fence, and missing runs without a valid
// tenant-owned bot are never clobbered and emit no event.
func markRunInterruptedTx(
	tx *gorm.DB,
	acct string,
	now time.Time,
	env gen.EventEnvelope,
	fr fenceCheckResult,
) (*gen.EventEnvelope, error) {
	if fr.RunID == "" {
		return nil, nil
	}

	var existing bots.Run
	err := tx.Where("id = ? AND account_id = ?", fr.RunID, acct).Take(&existing).Error
	switch {
	case err == nil:
		// Guard against a stale device clobbering a run already owned by the
		// current/newer lease fence epoch or already in a terminal status.
		if existing.Fence >= fr.CurrentFence || isTerminalRunStatus(existing.Status) {
			return nil, nil
		}
		endedAt := now
		if existing.EndedAt != nil && !existing.EndedAt.IsZero() {
			endedAt = existing.EndedAt.UTC().Truncate(time.Microsecond)
		}
		updRes := tx.Model(&bots.Run{}).
			Where("id = ? AND account_id = ? AND fence < ? AND status NOT IN ?",
				fr.RunID, acct, fr.CurrentFence, terminalRunStatuses).
			Updates(map[string]any{
				"status":   "interrupted",
				"ended_at": endedAt,
			})
		if updRes.Error != nil {
			return nil, fmt.Errorf("mark run %s interrupted: %w", fr.RunID, updRes.Error)
		}
		if updRes.RowsAffected == 0 {
			return nil, nil
		}
		if fr.ConversationID == "" {
			fr.ConversationID = existing.ConversationID
		}
		if fr.BotID == "" {
			fr.BotID = existing.BotID
		}

	case errors.Is(err, gorm.ErrRecordNotFound):
		// If the stale event references a run not yet materialized in cloud
		// (for example a stale run.started arriving after failover), insert it
		// in status="interrupted" ONLY when fr.BotID belongs to acct.
		if fr.BotID == "" {
			return nil, nil
		}
		var botCount int64
		if cntErr := tx.Table("bots").
			Where("id = ? AND account_id = ?", fr.BotID, acct).
			Count(&botCount).Error; cntErr != nil {
			return nil, fmt.Errorf("verify bot %s for interrupted run: %w", fr.BotID, cntErr)
		}
		if botCount == 0 {
			return nil, nil
		}

		origin := fr.Origin
		if origin == "" {
			origin = "chat"
		}
		startedAt := env.At
		if startedAt.IsZero() {
			startedAt = now
		}
		endedAt := now
		row := bots.Run{
			ID:             fr.RunID,
			AccountID:      acct,
			BotID:          fr.BotID,
			ConversationID: fr.ConversationID,
			Origin:         origin,
			Status:         "interrupted",
			Fence:          fr.PresentedFence,
			StartedAt:      startedAt,
			EndedAt:        &endedAt,
		}
		insRes := tx.Clauses(clause.OnConflict{
			Columns: []clause.Column{{Name: "id"}},
			DoUpdates: clause.AssignmentColumns([]string{
				"status", "ended_at",
			}),
			Where: clause.Where{
				Exprs: []clause.Expression{
					clause.Eq{
						Column: clause.Column{Table: "runs", Name: "account_id"},
						Value:  acct,
					},
					clause.Lt{
						Column: clause.Column{Table: "runs", Name: "fence"},
						Value:  fr.CurrentFence,
					},
					clause.Expr{SQL: "runs.status NOT IN ('done', 'failed', 'cancelled', 'interrupted')"},
				},
			},
		}).Create(&row)
		if insRes.Error != nil {
			return nil, fmt.Errorf("insert interrupted run %s: %w", fr.RunID, insRes.Error)
		}
		if insRes.RowsAffected == 0 {
			return nil, nil
		}

	default:
		return nil, fmt.Errorf("lookup run %s for stale fence: %w", fr.RunID, err)
	}

	expectedFence := fr.CurrentFence
	payload := gen.RunInterruptedEvent{
		RunID:         fr.RunID,
		Status:        "interrupted",
		EndedAt:       now.Format(time.RFC3339Nano),
		ExpectedFence: &expectedFence,
		Reason:        ReasonStaleFence,
	}
	raw, mErr := json.Marshal(payload)
	if mErr != nil {
		return nil, fmt.Errorf("marshal run.interrupted event: %w", mErr)
	}

	return &gen.EventEnvelope{
		Type:           string(gen.EventTypeRunInterrupted),
		AccountID:      acct,
		DeviceID:       env.DeviceID,
		Seq:            0,
		Fence:          fr.CurrentFence,
		At:             now,
		BotID:          fr.BotID,
		ConversationID: fr.ConversationID,
		RunID:          fr.RunID,
		Data:           raw,
	}, nil
}

// extractEventIdentity reads bot_id, run_id, conversation_id, and origin from
// the envelope and, when omitted on the envelope, falls back to JSON payload fields.
func extractEventIdentity(env gen.EventEnvelope) (botID, runID, convID, origin string) {
	id := extractEventIdentityFull(env)
	return id.BotID, id.RunID, id.ConversationID, id.Origin
}

func extractEventIdentityFull(env gen.EventEnvelope) eventIdentity {
	id := eventIdentity{
		BotID:          strings.TrimSpace(env.BotID),
		RunID:          strings.TrimSpace(env.RunID),
		ConversationID: strings.TrimSpace(env.ConversationID),
	}

	if len(env.Data) == 0 {
		return id
	}

	var meta struct {
		ID             string `json:"id"`
		BotID          string `json:"bot_id"`
		RunID          string `json:"run_id"`
		ConversationID string `json:"conversation_id"`
		Origin         string `json:"origin"`
		RoutineID      string `json:"routine_id"`
		FireID         string `json:"fire_id"`
		ApprovalID     string `json:"approval_id"`
		CallID         string `json:"call_id"`
		ToolCallID     string `json:"tool_call_id"`
	}
	if json.Unmarshal(env.Data, &meta) != nil {
		return id
	}

	if id.BotID == "" {
		id.BotID = strings.TrimSpace(meta.BotID)
	}
	if id.RunID == "" {
		id.RunID = strings.TrimSpace(meta.RunID)
	}
	if id.ConversationID == "" {
		id.ConversationID = strings.TrimSpace(meta.ConversationID)
	}
	if id.Origin == "" {
		id.Origin = strings.TrimSpace(meta.Origin)
	}
	id.RoutineID = strings.TrimSpace(meta.RoutineID)
	id.FireID = strings.TrimSpace(meta.FireID)
	id.ApprovalID = strings.TrimSpace(meta.ApprovalID)
	if id.ApprovalID == "" && strings.HasPrefix(env.Type, "approval.") {
		id.ApprovalID = strings.TrimSpace(meta.ID)
	}
	id.CallID = firstNonEmpty(meta.CallID, meta.ToolCallID)
	return id
}
