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

// checkFenceTx inspects the bot's current lease in bot_leases and reports
// whether env.Fence is strictly below the active lease fence. Events without
// an associated bot_id (or bots with no active lease row) are not fenced.
func checkFenceTx(tx *gorm.DB, acct string, env gen.EventEnvelope) (fenceCheckResult, error) {
	botID, runID, convID, origin := extractEventIdentity(env)

	// If bot_id was omitted on the envelope but run_id is present, resolve
	// bot_id (and conversation_id/origin) from the runs table.
	if botID == "" && runID != "" {
		var runRow struct {
			BotID          string `gorm:"column:bot_id"`
			ConversationID string `gorm:"column:conversation_id"`
			Origin         string `gorm:"column:origin"`
		}
		err := tx.Table("runs").
			Select("bot_id, conversation_id, origin").
			Where("id = ? AND account_id = ?", runID, acct).
			Take(&runRow).Error
		if err == nil {
			botID = strings.TrimRight(runRow.BotID, " ")
			if convID == "" {
				convID = strings.TrimRight(runRow.ConversationID, " ")
			}
			if origin == "" {
				origin = runRow.Origin
			}
		} else if !errors.Is(err, gorm.ErrRecordNotFound) {
			return fenceCheckResult{}, fmt.Errorf("fence lookup run %s: %w", runID, err)
		}
	}

	res := fenceCheckResult{
		BotID:          botID,
		RunID:          runID,
		ConversationID: convID,
		Origin:         origin,
		PresentedFence: env.Fence,
	}
	if botID == "" {
		return res, nil
	}

	var lease devices.BotLease
	err := tx.Where("bot_id = ? AND account_id = ?", botID, acct).Take(&lease).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return res, nil
	}
	if err != nil {
		return fenceCheckResult{}, fmt.Errorf("fence lookup bot_lease %s: %w", botID, err)
	}

	res.CurrentFence = lease.Fence
	if env.Fence < lease.Fence {
		res.Stale = true
	}
	return res, nil
}

// markRunInterruptedTx marks the run referenced by a stale-fence event as
// "interrupted" inside the active ingest transaction and builds a cloud-emitted
// run.interrupted event envelope for post-commit bus publication.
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
		// current or newer lease fence epoch.
		if existing.Fence >= fr.CurrentFence {
			return nil, nil
		}
		endedAt := now
		if existing.EndedAt != nil && !existing.EndedAt.IsZero() {
			endedAt = existing.EndedAt.UTC().Truncate(time.Microsecond)
		}
		if updErr := tx.Model(&bots.Run{}).
			Where("id = ? AND account_id = ?", fr.RunID, acct).
			Updates(map[string]any{
				"status":   "interrupted",
				"ended_at": endedAt,
			}).Error; updErr != nil {
			return nil, fmt.Errorf("mark run %s interrupted: %w", fr.RunID, updErr)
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
		// in status="interrupted" provided the parent bot belongs to acct.
		if fr.BotID != "" {
			var botCount int64
			if cntErr := tx.Table("bots").
				Where("id = ? AND account_id = ?", fr.BotID, acct).
				Count(&botCount).Error; cntErr != nil {
				return nil, fmt.Errorf("verify bot %s for interrupted run: %w", fr.BotID, cntErr)
			}
			if botCount > 0 {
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
				if insErr := tx.Clauses(clause.OnConflict{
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
						},
					},
				}).Create(&row).Error; insErr != nil {
					return nil, fmt.Errorf("insert interrupted run %s: %w", fr.RunID, insErr)
				}
			}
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
	botID = strings.TrimSpace(env.BotID)
	runID = strings.TrimSpace(env.RunID)
	convID = strings.TrimSpace(env.ConversationID)

	if len(env.Data) > 0 && (botID == "" || runID == "" || convID == "" || origin == "") {
		var meta struct {
			BotID          string `json:"bot_id"`
			RunID          string `json:"run_id"`
			ConversationID string `json:"conversation_id"`
			Origin         string `json:"origin"`
		}
		if json.Unmarshal(env.Data, &meta) == nil {
			if botID == "" {
				botID = strings.TrimSpace(meta.BotID)
			}
			if runID == "" {
				runID = strings.TrimSpace(meta.RunID)
			}
			if convID == "" {
				convID = strings.TrimSpace(meta.ConversationID)
			}
			if origin == "" {
				origin = strings.TrimSpace(meta.Origin)
			}
		}
	}
	return botID, runID, convID, origin
}
