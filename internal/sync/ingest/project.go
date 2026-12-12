package ingest

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"gorm.io/gorm"
	"gorm.io/gorm/clause"

	"github.com/hugo-ai/hugo/api/gen"
	"github.com/hugo-ai/hugo/internal/billing/meter"
	"github.com/hugo-ai/hugo/internal/store/approvals"
	"github.com/hugo-ai/hugo/internal/store/bots"
	"github.com/hugo-ai/hugo/internal/store/computers"
	"github.com/hugo-ai/hugo/internal/store/routines"
	"github.com/hugo-ai/hugo/pkg/ports"
)

// pendingUsageRecord captures a CR-012 usage or compute metering record derived
// during transactional event projection and flushed through ports.UsageMeter.Record
// immediately after commit (deduplicated by (account_id, idempotency_key)).
type pendingUsageRecord struct {
	Record                              ports.UsageRecord
	FallbackEstimatedProviderCostMicros int64
}

// projectEventTx projects one accepted event envelope into the corresponding
// cloud read-model tables inside the active ingest SQL transaction.
func (ing *Ingestor) projectEventTx(
	tx *gorm.DB,
	acct string,
	env gen.EventEnvelope,
	now time.Time,
	pendingUsage *[]pendingUsageRecord,
) error {
	switch gen.EventType(env.Type) {
	case gen.EventTypeMessageCreated:
		return projectMessageCreatedTx(tx, acct, env)
	case gen.EventTypeRunStarted:
		return projectRunStartedTx(tx, acct, env)
	case gen.EventTypeRunDelta:
		return projectRunDeltaTx(tx, acct, env)
	case gen.EventTypeRunFinished:
		return projectRunFinishedTx(tx, acct, env)
	case gen.EventTypeRunFailed:
		return projectRunFailedTx(tx, acct, env)
	case gen.EventTypeRunCancelled:
		return projectRunCancelledTx(tx, acct, env)
	case gen.EventTypeRunInterrupted:
		return projectRunInterruptedTx(tx, acct, env)
	case gen.EventTypeToolStarted:
		return projectToolStartedTx(tx, acct, env)
	case gen.EventTypeToolFinished:
		return projectToolFinishedTx(tx, acct, env)
	case gen.EventTypeApprovalRequested:
		return projectApprovalRequestedTx(tx, acct, env)
	case gen.EventTypeApprovalAnswered:
		return projectApprovalAnsweredTx(tx, acct, env)
	case gen.EventTypeRoutineFired:
		return projectRoutineFiredTx(tx, acct, env)
	case gen.EventTypeRoutineRunFinished:
		return projectRoutineRunFinishedTx(tx, acct, env)
	case gen.EventTypeRoutinePaused:
		return projectRoutinePausedTx(tx, acct, env)
	case gen.EventTypeMemoryChanged:
		return projectMemoryChangedTx(tx, acct, env, now)
	case gen.EventTypeAuditAppended:
		return projectAuditAppendedTx(tx, acct, env, now)
	case gen.EventTypeUsageRecorded:
		return collectUsageRecorded(acct, env, pendingUsage)
	case gen.EventTypeComputerState:
		return ing.projectComputerStateTx(tx, acct, env, pendingUsage)
	default:
		// All other registered AsyncAPI events are persisted in device_events
		// and published on ports.Bus without additional table projections.
		return nil
	}
}

func projectMessageCreatedTx(tx *gorm.DB, acct string, env gen.EventEnvelope) error {
	var ev gen.MessageCreatedEvent
	if err := json.Unmarshal(env.Data, &ev); err != nil {
		return fmt.Errorf("%w: decode message.created: %v", ports.ErrInvalidInput, err)
	}
	msgID := strings.TrimSpace(ev.ID)
	convID := firstNonEmpty(ev.ConversationID, env.ConversationID)
	if msgID == "" || convID == "" {
		return fmt.Errorf("%w: message.created requires id and conversation_id", ports.ErrInvalidInput)
	}
	role := strings.TrimSpace(ev.Role)
	if role == "" {
		role = "assistant"
	}

	// Preserve raw blocks JSON if provided in env.Data so arbitrary structured
	// block attributes round-trip faithfully; fall back to marshaling ev.Blocks.
	blocksRaw := extractRawJSONField(env.Data, "blocks")
	if len(blocksRaw) == 0 {
		if len(ev.Blocks) == 0 {
			blocksRaw = json.RawMessage(`[]`)
		} else {
			b, err := json.Marshal(ev.Blocks)
			if err != nil {
				return err
			}
			blocksRaw = b
		}
	}

	createdAt := parseOptionalTime(ev.CreatedAt, env.At)
	runID := optionalStringPtr(firstNonEmpty(ev.RunID, env.RunID))

	row := bots.Message{
		ID:             msgID,
		AccountID:      acct,
		ConversationID: convID,
		Role:           role,
		Blocks:         bots.JSON(blocksRaw),
		RunID:          runID,
		CreatedAt:      createdAt,
	}

	return upsertTenantRowTx(tx, "messages", []string{"id"}, []string{
		"conversation_id", "role", "blocks", "run_id",
	}, acct, &row)
}

func projectRunStartedTx(tx *gorm.DB, acct string, env gen.EventEnvelope) error {
	var ev gen.RunStartedEvent
	if err := json.Unmarshal(env.Data, &ev); err != nil {
		return fmt.Errorf("%w: decode run.started: %v", ports.ErrInvalidInput, err)
	}
	botID, runID, convID, origin := extractEventIdentity(env)
	runID = firstNonEmpty(ev.RunID, runID)
	if runID == "" || botID == "" {
		return fmt.Errorf("%w: run.started requires run_id and bot_id", ports.ErrInvalidInput)
	}
	status := firstNonEmpty(ev.Status, "running")
	origin = firstNonEmpty(ev.Origin, origin, "chat")
	startedAt := parseOptionalTime(ev.StartedAt, env.At)
	parentRun := optionalStringPtr(ev.ParentRunID)

	row := bots.Run{
		ID:             runID,
		AccountID:      acct,
		BotID:          botID,
		ConversationID: convID,
		Origin:         origin,
		ParentRun:      parentRun,
		Status:         status,
		Fence:          env.Fence,
		StartedAt:      startedAt,
	}

	return upsertTenantRowTx(tx, "runs", []string{"id"}, []string{
		"bot_id", "conversation_id", "origin", "parent_run", "status", "fence",
	}, acct, &row)
}

func projectRunDeltaTx(tx *gorm.DB, acct string, env gen.EventEnvelope) error {
	var ev gen.RunDeltaEvent
	if err := json.Unmarshal(env.Data, &ev); err != nil {
		return fmt.Errorf("%w: decode run.delta: %v", ports.ErrInvalidInput, err)
	}
	runID := firstNonEmpty(ev.RunID, env.RunID)
	status := strings.TrimSpace(ev.Status)
	if runID == "" || status == "" {
		return nil
	}
	return tx.Model(&bots.Run{}).
		Where("id = ? AND account_id = ? AND status NOT IN ?", runID, acct, []string{"done", "failed", "cancelled", "interrupted"}).
		Update("status", status).Error
}

func projectRunFinishedTx(tx *gorm.DB, acct string, env gen.EventEnvelope) error {
	var ev gen.RunFinishedEvent
	if err := json.Unmarshal(env.Data, &ev); err != nil {
		return fmt.Errorf("%w: decode run.finished: %v", ports.ErrInvalidInput, err)
	}
	runID := firstNonEmpty(ev.RunID, env.RunID)
	if runID == "" {
		return fmt.Errorf("%w: run.finished requires run_id", ports.ErrInvalidInput)
	}
	status := firstNonEmpty(ev.Status, "done")
	endedAt := parseOptionalTime(ev.EndedAt, env.At)
	usageJSON, err := marshalUsageJSON(extractRawJSONField(env.Data, "usage"), &ev.Usage)
	if err != nil {
		return err
	}
	updates := map[string]any{
		"status":   status,
		"ended_at": endedAt,
	}
	if usageJSON != nil {
		updates["usage"] = usageJSON
	}
	return tx.Model(&bots.Run{}).
		Where("id = ? AND account_id = ?", runID, acct).
		Updates(updates).Error
}

func projectRunFailedTx(tx *gorm.DB, acct string, env gen.EventEnvelope) error {
	var ev gen.RunFailedEvent
	if err := json.Unmarshal(env.Data, &ev); err != nil {
		return fmt.Errorf("%w: decode run.failed: %v", ports.ErrInvalidInput, err)
	}
	runID := firstNonEmpty(ev.RunID, env.RunID)
	if runID == "" {
		return fmt.Errorf("%w: run.failed requires run_id", ports.ErrInvalidInput)
	}
	status := firstNonEmpty(ev.Status, "failed")
	endedAt := parseOptionalTime(ev.EndedAt, env.At)
	usageJSON, err := marshalUsageJSON(extractRawJSONField(env.Data, "usage"), ev.Usage)
	if err != nil {
		return err
	}
	updates := map[string]any{
		"status":   status,
		"ended_at": endedAt,
	}
	if usageJSON != nil {
		updates["usage"] = usageJSON
	}
	return tx.Model(&bots.Run{}).
		Where("id = ? AND account_id = ?", runID, acct).
		Updates(updates).Error
}

func projectRunCancelledTx(tx *gorm.DB, acct string, env gen.EventEnvelope) error {
	var ev gen.RunCancelledEvent
	if err := json.Unmarshal(env.Data, &ev); err != nil {
		return fmt.Errorf("%w: decode run.cancelled: %v", ports.ErrInvalidInput, err)
	}
	runID := firstNonEmpty(ev.RunID, env.RunID)
	if runID == "" {
		return fmt.Errorf("%w: run.cancelled requires run_id", ports.ErrInvalidInput)
	}
	status := firstNonEmpty(ev.Status, "cancelled")
	endedAt := parseOptionalTime(ev.EndedAt, env.At)
	usageJSON, err := marshalUsageJSON(extractRawJSONField(env.Data, "usage"), ev.Usage)
	if err != nil {
		return err
	}
	updates := map[string]any{
		"status":   status,
		"ended_at": endedAt,
	}
	if usageJSON != nil {
		updates["usage"] = usageJSON
	}
	return tx.Model(&bots.Run{}).
		Where("id = ? AND account_id = ?", runID, acct).
		Updates(updates).Error
}

func projectRunInterruptedTx(tx *gorm.DB, acct string, env gen.EventEnvelope) error {
	var ev gen.RunInterruptedEvent
	if err := json.Unmarshal(env.Data, &ev); err != nil {
		return fmt.Errorf("%w: decode run.interrupted: %v", ports.ErrInvalidInput, err)
	}
	runID := firstNonEmpty(ev.RunID, env.RunID)
	if runID == "" {
		return fmt.Errorf("%w: run.interrupted requires run_id", ports.ErrInvalidInput)
	}
	endedAt := parseOptionalTime(ev.EndedAt, env.At)
	usageJSON, err := marshalUsageJSON(extractRawJSONField(env.Data, "usage"), ev.Usage)
	if err != nil {
		return err
	}
	updates := map[string]any{
		"status":   "interrupted",
		"ended_at": endedAt,
	}
	if usageJSON != nil {
		updates["usage"] = usageJSON
	}
	return tx.Model(&bots.Run{}).
		Where("id = ? AND account_id = ?", runID, acct).
		Updates(updates).Error
}

func projectToolStartedTx(tx *gorm.DB, acct string, env gen.EventEnvelope) error {
	var ev gen.ToolStartedEvent
	if err := json.Unmarshal(env.Data, &ev); err != nil {
		return fmt.Errorf("%w: decode tool.started: %v", ports.ErrInvalidInput, err)
	}
	callID := strings.TrimSpace(ev.CallID)
	runID := firstNonEmpty(env.RunID, extractStringField(env.Data, "run_id"))
	if callID == "" || runID == "" {
		return fmt.Errorf("%w: tool.started requires call_id and run_id", ports.ErrInvalidInput)
	}
	argsRaw := extractRawJSONField(env.Data, "args")
	if len(argsRaw) == 0 {
		argsRaw = json.RawMessage(`{}`)
	}

	row := bots.ToolCall{
		ID:        callID,
		AccountID: acct,
		RunID:     runID,
		Tool:      firstNonEmpty(ev.Tool, "unknown"),
		Kind:      firstNonEmpty(ev.Kind, "read"),
		Args:      bots.JSON(argsRaw),
		Decision:  firstNonEmpty(ev.Decision, "allow"),
	}

	return upsertTenantRowTx(tx, "tool_calls", []string{"id"}, []string{
		"run_id", "tool", "kind", "args", "decision",
	}, acct, &row)
}

func projectToolFinishedTx(tx *gorm.DB, acct string, env gen.EventEnvelope) error {
	var ev gen.ToolFinishedEvent
	if err := json.Unmarshal(env.Data, &ev); err != nil {
		return fmt.Errorf("%w: decode tool.finished: %v", ports.ErrInvalidInput, err)
	}
	callID := strings.TrimSpace(ev.CallID)
	if callID == "" {
		return fmt.Errorf("%w: tool.finished requires call_id", ports.ErrInvalidInput)
	}
	var durPtr *int
	if ev.DurationMs != nil {
		d := int(*ev.DurationMs)
		durPtr = &d
	}
	resultRef := optionalStringPtr(ev.ResultRef)

	var existing bots.ToolCall
	err := tx.Where("id = ? AND account_id = ?", callID, acct).Take(&existing).Error
	if err == nil {
		updates := map[string]any{
			"decision": firstNonEmpty(ev.Decision, existing.Decision),
		}
		if resultRef != nil {
			updates["result_ref"] = *resultRef
		}
		if durPtr != nil {
			updates["duration_ms"] = *durPtr
		}
		return tx.Model(&bots.ToolCall{}).
			Where("id = ? AND account_id = ?", callID, acct).
			Updates(updates).Error
	}
	if !errors.Is(err, gorm.ErrRecordNotFound) {
		return err
	}

	runID := firstNonEmpty(env.RunID, extractStringField(env.Data, "run_id"))
	if runID == "" {
		return fmt.Errorf("%w: tool.finished for unknown call_id requires run_id", ports.ErrInvalidInput)
	}
	argsRaw := extractRawJSONField(env.Data, "args")
	if len(argsRaw) == 0 {
		argsRaw = json.RawMessage(`{}`)
	}
	row := bots.ToolCall{
		ID:         callID,
		AccountID:  acct,
		RunID:      runID,
		Tool:       firstNonEmpty(ev.Tool, "unknown"),
		Kind:       firstNonEmpty(ev.Kind, "read"),
		Args:       bots.JSON(argsRaw),
		ResultRef:  resultRef,
		Decision:   firstNonEmpty(ev.Decision, "allow"),
		DurationMS: durPtr,
	}
	return upsertTenantRowTx(tx, "tool_calls", []string{"id"}, []string{
		"run_id", "tool", "kind", "args", "result_ref", "decision", "duration_ms",
	}, acct, &row)
}

func projectApprovalRequestedTx(tx *gorm.DB, acct string, env gen.EventEnvelope) error {
	var ev gen.ApprovalRequestedEvent
	if err := json.Unmarshal(env.Data, &ev); err != nil {
		return fmt.Errorf("%w: decode approval.requested: %v", ports.ErrInvalidInput, err)
	}
	id := strings.TrimSpace(ev.ID)
	runID := firstNonEmpty(env.RunID, extractStringField(env.Data, "run_id"))
	toolCallID := strings.TrimSpace(ev.ToolCallID)
	if id == "" || runID == "" {
		return fmt.Errorf("%w: approval.requested requires id and run_id", ports.ErrInvalidInput)
	}
	if toolCallID == "" {
		toolCallID = id
	}
	detailRaw := extractRawJSONField(env.Data, "detail")
	if len(detailRaw) == 0 {
		detailRaw = json.RawMessage(`{}`)
	}

	row := approvals.Approval{
		ID:         id,
		AccountID:  acct,
		RunID:      runID,
		ToolCallID: toolCallID,
		Kind:       firstNonEmpty(ev.Kind, "tool"),
		Summary:    ev.Summary,
		Detail:     approvals.JSONBytes(detailRaw),
		Status:     approvals.ApprovalStatusOpen,
		CreatedAt:  env.At,
	}

	return upsertTenantRowTx(tx, "approvals", []string{"id"}, []string{
		"run_id", "tool_call_id", "kind", "summary", "detail", "status",
	}, acct, &row)
}

func projectApprovalAnsweredTx(tx *gorm.DB, acct string, env gen.EventEnvelope) error {
	var ev gen.ApprovalAnsweredEvent
	if err := json.Unmarshal(env.Data, &ev); err != nil {
		return fmt.Errorf("%w: decode approval.answered: %v", ports.ErrInvalidInput, err)
	}
	id := strings.TrimSpace(ev.ID)
	if id == "" {
		return fmt.Errorf("%w: approval.answered requires id", ports.ErrInvalidInput)
	}
	answeredAt := parseOptionalTime(ev.AnsweredAt, env.At)
	answer := strings.TrimSpace(ev.Answer)
	answeredBy := optionalStringPtr(ev.AnsweredBy)

	updates := map[string]any{
		"status":      approvals.ApprovalStatusAnswered,
		"answer":      answer,
		"answered_at": answeredAt,
	}
	if answeredBy != nil {
		updates["answered_by"] = *answeredBy
	}

	return tx.Model(&approvals.Approval{}).
		Where("id = ? AND account_id = ?", id, acct).
		Updates(updates).Error
}

func projectRoutineFiredTx(tx *gorm.DB, acct string, env gen.EventEnvelope) error {
	var ev gen.RoutineFiredEvent
	if err := json.Unmarshal(env.Data, &ev); err != nil {
		return fmt.Errorf("%w: decode routine.fired: %v", ports.ErrInvalidInput, err)
	}
	fireID := strings.TrimSpace(ev.FireID)
	routineID := strings.TrimSpace(ev.RoutineID)
	if fireID == "" || routineID == "" {
		return fmt.Errorf("%w: routine.fired requires fire_id and routine_id", ports.ErrInvalidInput)
	}
	triggerID := firstNonEmpty(ev.TriggerID, routineID)
	scheduledAt := parseOptionalTime(ev.ScheduledAt, env.At)
	status := firstNonEmpty(ev.Status, "running")
	runID := optionalStringPtr(firstNonEmpty(env.RunID, extractStringField(env.Data, "run_id")))
	devID := optionalStringPtr(env.DeviceID)

	row := routines.RoutineRun{
		FireID:      fireID,
		AccountID:   acct,
		RoutineID:   routineID,
		TriggerID:   triggerID,
		ScheduledAt: scheduledAt,
		Status:      status,
		RunID:       runID,
		DeviceID:    devID,
		CreatedAt:   env.At,
	}

	return upsertTenantRowTx(tx, "routine_runs", []string{"fire_id"}, []string{
		"routine_id", "trigger_id", "scheduled_at", "status", "run_id", "device_id",
	}, acct, &row)
}

func projectRoutineRunFinishedTx(tx *gorm.DB, acct string, env gen.EventEnvelope) error {
	var ev gen.RoutineRunFinishedEvent
	if err := json.Unmarshal(env.Data, &ev); err != nil {
		return fmt.Errorf("%w: decode routine.run.finished: %v", ports.ErrInvalidInput, err)
	}
	fireID := strings.TrimSpace(ev.FireID)
	if fireID == "" {
		return fmt.Errorf("%w: routine.run.finished requires fire_id", ports.ErrInvalidInput)
	}
	status := firstNonEmpty(ev.Status, "done")
	updates := map[string]any{"status": status}
	if runID := firstNonEmpty(env.RunID, extractStringField(env.Data, "run_id")); runID != "" {
		updates["run_id"] = runID
	}
	return tx.Model(&routines.RoutineRun{}).
		Where("fire_id = ? AND account_id = ?", fireID, acct).
		Updates(updates).Error
}

func projectRoutinePausedTx(tx *gorm.DB, acct string, env gen.EventEnvelope) error {
	var ev gen.RoutinePausedEvent
	if err := json.Unmarshal(env.Data, &ev); err != nil {
		return fmt.Errorf("%w: decode routine.paused: %v", ports.ErrInvalidInput, err)
	}
	fireID := strings.TrimSpace(ev.FireID)
	if fireID == "" {
		return nil
	}
	status := firstNonEmpty(ev.Status, "paused")
	return tx.Model(&routines.RoutineRun{}).
		Where("fire_id = ? AND account_id = ?", fireID, acct).
		Update("status", status).Error
}

type memoryChangedPayload struct {
	gen.MemoryChangedEvent
	BotID     string  `json:"bot_id,omitempty"`
	Content   *string `json:"content,omitempty"`
	Before    *string `json:"before,omitempty"`
	After     *string `json:"after,omitempty"`
	JournalID string  `json:"journal_id,omitempty"`
}

func projectMemoryChangedTx(tx *gorm.DB, acct string, env gen.EventEnvelope, now time.Time) error {
	var ev memoryChangedPayload
	if err := json.Unmarshal(env.Data, &ev); err != nil {
		return fmt.Errorf("%w: decode memory.changed: %v", ports.ErrInvalidInput, err)
	}
	botID := firstNonEmpty(env.BotID, ev.BotID)
	path := strings.TrimSpace(ev.Path)
	if botID == "" || path == "" {
		return fmt.Errorf("%w: memory.changed requires bot_id and path", ports.ErrInvalidInput)
	}

	var existing bots.MemoryFile
	exErr := tx.Where("bot_id = ? AND path = ? AND account_id = ?", botID, path, acct).Take(&existing).Error
	hasExisting := exErr == nil
	if exErr != nil && !errors.Is(exErr, gorm.ErrRecordNotFound) {
		return exErr
	}

	beforePtr := ev.Before
	if beforePtr == nil && hasExisting {
		c := existing.Content
		beforePtr = &c
	}

	op := strings.ToLower(strings.TrimSpace(ev.Operation))
	var afterPtr *string
	if op == "delete" {
		if err := tx.Where("bot_id = ? AND path = ? AND account_id = ?", botID, path, acct).
			Delete(&bots.MemoryFile{}).Error; err != nil {
			return err
		}
		afterPtr = ev.After
	} else {
		content := ""
		if ev.Content != nil {
			content = *ev.Content
		} else if ev.After != nil {
			content = *ev.After
		} else if hasExisting {
			content = existing.Content
		}
		afterVal := content
		if ev.After != nil {
			afterVal = *ev.After
		}
		afterPtr = &afterVal

		rev := ev.Rev
		if rev <= 0 {
			rev = 1
		}
		// Only overwrite memory_files when rev is >= existing.Rev so out-of-order
		// events do not regress newer memory revisions.
		if !hasExisting || rev >= existing.Rev {
			fileRow := bots.MemoryFile{
				BotID:     botID,
				Path:      path,
				AccountID: acct,
				Content:   content,
				Rev:       rev,
				UpdatedAt: env.At,
			}
			if err := upsertTenantRowTx(tx, "memory_files", []string{"bot_id", "path"}, []string{
				"content", "rev", "updated_at",
			}, acct, &fileRow); err != nil {
				return err
			}
		}
	}

	journalID := strings.TrimSpace(ev.JournalID)
	if journalID == "" {
		journalID = bots.NewULID(fixedClock{t: now})
	}
	actor := firstNonEmpty(ev.Actor, "bot")
	runID := optionalStringPtr(env.RunID)

	journalRow := bots.MemoryJournal{
		ID:        journalID,
		AccountID: acct,
		BotID:     botID,
		Path:      path,
		Before:    beforePtr,
		After:     afterPtr,
		RunID:     runID,
		Actor:     actor,
		CreatedAt: env.At,
	}
	return tx.Clauses(clause.OnConflict{
		Columns:   []clause.Column{{Name: "id"}},
		DoNothing: true,
	}).Create(&journalRow).Error
}

func projectAuditAppendedTx(tx *gorm.DB, acct string, env gen.EventEnvelope, now time.Time) error {
	var ev gen.AuditAppendedEvent
	if err := json.Unmarshal(env.Data, &ev); err != nil {
		return fmt.Errorf("%w: decode audit.appended: %v", ports.ErrInvalidInput, err)
	}
	action := strings.TrimSpace(ev.Action)
	outcome := strings.TrimSpace(ev.Outcome)
	if action == "" || outcome == "" {
		return fmt.Errorf("%w: audit.appended requires action and outcome", ports.ErrInvalidInput)
	}
	actor := firstNonEmpty(ev.Actor, "bot:"+env.DeviceID)

	explicitID := strings.TrimSpace(ev.ID)
	if explicitID != "" {
		var existingAcct string
		chkErr := tx.Table("audit_events").Select("account_id").Where("id = ?", explicitID).Take(&existingAcct).Error
		if chkErr == nil {
			if strings.TrimRight(existingAcct, " ") != acct {
				return ports.ErrConflict
			}
			// Already projected idempotently.
			return nil
		}
		if !errors.Is(chkErr, gorm.ErrRecordNotFound) {
			return chkErr
		}
	}

	// Serialize concurrent account writers on Postgres to guarantee a single
	// linear SHA-256 audit hash chain compatible with approvals.AuditChain.Verify.
	if tx.Dialector != nil && strings.ToLower(tx.Dialector.Name()) == "postgres" {
		if err := tx.Exec("SELECT pg_advisory_xact_lock(hashtextextended(?, 0))", "hugo:audit_chain:"+acct).Error; err != nil {
			return fmt.Errorf("lock audit chain: %w", err)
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
		return fmt.Errorf("read audit chain tip: %w", tipErr)
	default:
		prevID = strings.TrimRight(tip.ID, " ")
		hashPrev = tip.Hash
	}

	at := env.At
	if at.IsZero() {
		at = now
	}
	at = at.UTC().Truncate(time.Microsecond)

	id := explicitID
	if id == "" || len(id) > 26 || (prevID != "" && id <= prevID) {
		generated, genErr := approvals.NextMonotonicULID(at, prevID)
		if genErr != nil {
			return fmt.Errorf("generate audit event id: %w", genErr)
		}
		id = generated
	}

	row := approvals.AuditEvent{
		ID:        id,
		AccountID: acct,
		At:        at,
		Actor:     actor,
		BotID:     optionalStringPtr(env.BotID),
		RunID:     optionalStringPtr(env.RunID),
		Action:    action,
		Kind:      optionalStringPtr(ev.Kind),
		Target:    optionalStringPtr(ev.Target),
		RuleID:    optionalStringPtr(ev.RuleID),
		Outcome:   outcome,
		HashPrev:  hashPrev,
	}
	row.Hash = approvals.ComputeAuditHash(hashPrev, row)

	return tx.Create(&row).Error
}

// --- CR-012 Usage & Compute Metering Projections ---

// usageRecordedPayload decodes both the base AsyncAPI gen.UsageRecordedEvent
// and the additive CR-012 usage metering fields carried in bot usage.recorded
// events.
type usageRecordedPayload struct {
	gen.UsageRecordedEvent
	IdempotencyKey              string             `json:"idempotency_key,omitempty"`
	CallKind                    string             `json:"call_kind,omitempty"`
	HostedBy                    string             `json:"hosted_by,omitempty"`
	BillingMode                 string             `json:"billing_mode,omitempty"`
	Provider                    string             `json:"provider,omitempty"`
	ModelRef                    string             `json:"model_ref,omitempty"`
	SKU                         string             `json:"sku,omitempty"`
	UnitKind                    string             `json:"unit_kind,omitempty"`
	Quantity                    int64              `json:"quantity,omitempty"`
	BotID                       string             `json:"bot_id,omitempty"`
	UserID                      string             `json:"user_id,omitempty"`
	ConversationID              string             `json:"conversation_id,omitempty"`
	RunID                       string             `json:"run_id,omitempty"`
	RootRunID                   string             `json:"root_run_id,omitempty"`
	StepIndex                   *int               `json:"step_index,omitempty"`
	ToolCallID                  string             `json:"tool_call_id,omitempty"`
	SelectionID                 string             `json:"selection_id,omitempty"`
	RoutineRunID                string             `json:"routine_run_id,omitempty"`
	ComputerID                  string             `json:"computer_id,omitempty"`
	BrowserSessionID            string             `json:"browser_session_id,omitempty"`
	UpstreamID                  string             `json:"upstream_id,omitempty"`
	Tokens                      *ports.TokenCounts `json:"tokens,omitempty"`
	UncachedInputTokens         int64              `json:"uncached_input_tokens,omitempty"`
	CacheReadTokens             int64              `json:"cache_read_tokens,omitempty"`
	CacheWriteTokens            int64              `json:"cache_write_tokens,omitempty"`
	ReasoningTokens             int64              `json:"reasoning_tokens,omitempty"`
	TotalTokens                 int64              `json:"total_tokens,omitempty"`
	EmbeddingTokens             int64              `json:"embedding_tokens,omitempty"`
	AudioInputSeconds           int64              `json:"audio_input_seconds,omitempty"`
	AudioOutputSeconds          int64              `json:"audio_output_seconds,omitempty"`
	ImageCount                  int                `json:"image_count,omitempty"`
	Bytes                       int64              `json:"bytes,omitempty"`
	LatencyMS                   int                `json:"latency_ms,omitempty"`
	Outcome                     string             `json:"outcome,omitempty"`
	EstimatedProviderCostMicros int64              `json:"estimated_provider_cost_micros,omitempty"`
	Tags                        map[string]string  `json:"tags,omitempty"`
}

func collectUsageRecorded(acct string, env gen.EventEnvelope, pending *[]pendingUsageRecord) error {
	var ev usageRecordedPayload
	if err := json.Unmarshal(env.Data, &ev); err != nil {
		return fmt.Errorf("%w: decode usage.recorded: %v", ports.ErrInvalidInput, err)
	}

	rawHosted := strings.ToLower(strings.TrimSpace(firstNonEmpty(ev.HostedBy, ev.BillingMode)))
	var hostedBy ports.HostedBy
	switch rawHosted {
	case string(ports.HostedByHugoCloud):
		// CR-012 invariant: cloud-billed inference is metered exclusively by
		// INFER-PROXY. Incoming bot usage.recorded events may NEVER debit
		// credit_balances or record billed_cost_micros > 0.
		return nil
	case string(ports.HostedByBYOK):
		hostedBy = ports.HostedByBYOK
	case string(ports.HostedByLocal):
		hostedBy = ports.HostedByLocal
	case string(ports.HostedByPlatformIncluded):
		hostedBy = ports.HostedByPlatformIncluded
	case "":
		if isLocalProvider(ev.Provider, ev.ModelRef, ev.Model) {
			hostedBy = ports.HostedByLocal
		} else {
			hostedBy = ports.HostedByBYOK
		}
	default:
		return fmt.Errorf("%w: unsupported bot usage.recorded hosted_by %q", ports.ErrInvalidInput, rawHosted)
	}

	kind := ports.UsageKind(strings.ToLower(strings.TrimSpace(ev.Kind)))
	if kind == "" {
		kind = ports.UsageKindLLM
	}
	if !kind.Valid() {
		return fmt.Errorf("%w: invalid usage kind %q", ports.ErrInvalidInput, ev.Kind)
	}

	callKind := ports.CallKind(strings.ToLower(strings.TrimSpace(ev.CallKind)))
	if callKind == "" {
		callKind = defaultCallKindForUsage(kind)
	}
	if !callKind.Valid() {
		return fmt.Errorf("%w: invalid call_kind %q", ports.ErrInvalidInput, ev.CallKind)
	}

	outcome := ports.UsageOutcome(strings.ToLower(strings.TrimSpace(ev.Outcome)))
	if outcome == "" {
		outcome = ports.UsageOutcomeOK
	}
	if !outcome.Valid() {
		return fmt.Errorf("%w: invalid outcome %q", ports.ErrInvalidInput, ev.Outcome)
	}

	tokens := ports.TokenCounts{
		InputTokens:         ev.InputTokens,
		UncachedInputTokens: ev.UncachedInputTokens,
		CacheReadTokens:     ev.CacheReadTokens,
		CacheWriteTokens:    ev.CacheWriteTokens,
		OutputTokens:        ev.OutputTokens,
		ReasoningTokens:     ev.ReasoningTokens,
		TotalTokens:         ev.TotalTokens,
		EmbeddingTokens:     ev.EmbeddingTokens,
	}
	if ev.Tokens != nil {
		if tokens.InputTokens == 0 {
			tokens.InputTokens = ev.Tokens.InputTokens
		}
		if tokens.UncachedInputTokens == 0 {
			tokens.UncachedInputTokens = ev.Tokens.UncachedInputTokens
		}
		if tokens.CacheReadTokens == 0 {
			tokens.CacheReadTokens = ev.Tokens.CacheReadTokens
		}
		if tokens.CacheWriteTokens == 0 {
			tokens.CacheWriteTokens = ev.Tokens.CacheWriteTokens
		}
		if tokens.OutputTokens == 0 {
			tokens.OutputTokens = ev.Tokens.OutputTokens
		}
		if tokens.ReasoningTokens == 0 {
			tokens.ReasoningTokens = ev.Tokens.ReasoningTokens
		}
		if tokens.TotalTokens == 0 {
			tokens.TotalTokens = ev.Tokens.TotalTokens
		}
		if tokens.EmbeddingTokens == 0 {
			tokens.EmbeddingTokens = ev.Tokens.EmbeddingTokens
		}
	}

	runID := firstNonEmpty(ev.RunID, env.RunID)
	rootRunID := firstNonEmpty(ev.RootRunID, runID)
	botID := firstNonEmpty(ev.BotID, env.BotID)
	convID := firstNonEmpty(ev.ConversationID, env.ConversationID)

	idemKey := strings.TrimSpace(ev.IdempotencyKey)
	if idemKey == "" {
		if strings.TrimSpace(ev.LedgerID) != "" {
			idemKey = "local:" + strings.TrimSpace(ev.LedgerID)
		} else if runID != "" {
			step := 0
			if ev.StepIndex != nil {
				step = *ev.StepIndex
			}
			idemKey = meter.LocalUsageIdempotencyKey(env.DeviceID, runID, step, callKind)
		} else {
			idemKey = fmt.Sprintf("local:%s:seq:%d", env.DeviceID, env.Seq)
		}
	}

	var secs int64
	if ev.Seconds != nil && *ev.Seconds > 0 {
		secs = *ev.Seconds
	}

	fallbackEst := ev.EstimatedProviderCostMicros
	if fallbackEst == 0 && hostedBy == ports.HostedByBYOK && ev.CostMicros > 0 {
		fallbackEst = ev.CostMicros
	}

	rec := ports.UsageRecord{
		AccountID:          acct,
		IdempotencyKey:     idemKey,
		At:                 env.At,
		Kind:               kind,
		CallKind:           callKind,
		HostedBy:           hostedBy,
		Provider:           strings.TrimSpace(ev.Provider),
		Model:              strings.TrimSpace(ev.Model),
		ModelRef:           strings.TrimSpace(ev.ModelRef),
		SKU:                strings.TrimSpace(ev.SKU),
		UnitKind:           ports.UsageUnitKind(strings.ToLower(strings.TrimSpace(ev.UnitKind))),
		Quantity:           ev.Quantity,
		BotID:              botID,
		UserID:             strings.TrimSpace(ev.UserID),
		ConversationID:     convID,
		RunID:              runID,
		RootRunID:          rootRunID,
		StepIndex:          ev.StepIndex,
		ToolCallID:         strings.TrimSpace(ev.ToolCallID),
		SelectionID:        strings.TrimSpace(ev.SelectionID),
		RoutineRunID:       strings.TrimSpace(ev.RoutineRunID),
		ComputerID:         strings.TrimSpace(ev.ComputerID),
		BrowserSessionID:   strings.TrimSpace(ev.BrowserSessionID),
		UpstreamID:         strings.TrimSpace(ev.UpstreamID),
		Tokens:             tokens,
		AudioInputSeconds:  ev.AudioInputSeconds,
		AudioOutputSeconds: ev.AudioOutputSeconds,
		ImageCount:         ev.ImageCount,
		Seconds:            secs,
		Bytes:              ev.Bytes,
		LatencyMS:          ev.LatencyMS,
		Outcome:            outcome,
		Tags:               ev.Tags,
	}

	*pending = append(*pending, pendingUsageRecord{
		Record:                              rec,
		FallbackEstimatedProviderCostMicros: fallbackEst,
	})
	return nil
}

type computerStatePayload struct {
	gen.ComputerStateEvent
	Size        string `json:"size,omitempty"`
	WindowStart string `json:"window_start,omitempty"`
	WindowEnd   string `json:"window_end,omitempty"`
	Seconds     int64  `json:"seconds,omitempty"`
	Heartbeat   bool   `json:"heartbeat,omitempty"`
	BotID       string `json:"bot_id,omitempty"`
	RunID       string `json:"run_id,omitempty"`
	RootRunID   string `json:"root_run_id,omitempty"`
}

func (ing *Ingestor) projectComputerStateTx(
	tx *gorm.DB,
	acct string,
	env gen.EventEnvelope,
	pending *[]pendingUsageRecord,
) error {
	var ev computerStatePayload
	if err := json.Unmarshal(env.Data, &ev); err != nil {
		return fmt.Errorf("%w: decode computer.state: %v", ports.ErrInvalidInput, err)
	}
	computerID := strings.TrimSpace(ev.ComputerID)
	newState := strings.ToLower(strings.TrimSpace(ev.State))
	if computerID == "" || newState == "" {
		return fmt.Errorf("%w: computer.state requires computer_id and state", ports.ErrInvalidInput)
	}

	var existing computers.Computer
	exErr := tx.Where("id = ? AND account_id = ?", computerID, acct).Take(&existing).Error
	hasExisting := exErr == nil
	if exErr != nil && !errors.Is(exErr, gorm.ErrRecordNotFound) {
		return exErr
	}

	prevState := strings.ToLower(strings.TrimSpace(ev.PreviousState))
	if hasExisting && strings.TrimSpace(existing.State) != "" {
		prevState = strings.ToLower(strings.TrimSpace(existing.State))
	}

	provider := strings.ToLower(strings.TrimSpace(ev.Provider))
	if hasExisting && strings.TrimSpace(existing.Provider) != "" {
		provider = strings.ToLower(strings.TrimSpace(existing.Provider))
	}
	size := strings.ToLower(strings.TrimSpace(ev.Size))
	if hasExisting && strings.TrimSpace(existing.Size) != "" {
		size = strings.ToLower(strings.TrimSpace(existing.Size))
	}
	if size == "" {
		size = defaultComputeSize(provider)
	}

	var prevActiveAt time.Time
	if hasExisting && existing.LastActiveAt != nil {
		prevActiveAt = existing.LastActiveAt.UTC()
	}

	at := env.At.UTC()
	nextActiveAt := at

	// Build compute runtime metering windows for:
	//   1. Transitions out of running: running -> paused | stopped | gone
	//   2. Running heartbeat ticks aligned to BILLING_COMPUTE_HEARTBEAT_SEC
	evPrevRunning := strings.ToLower(strings.TrimSpace(ev.PreviousState)) == "running"
	wasRunning := prevState == "running" || (evPrevRunning && (strings.TrimSpace(ev.WindowStart) != "" || ev.Seconds > 0))
	isTerminalStop := newState == "paused" || newState == "stopped" || newState == "gone"
	isHeartbeat := newState == "running" && (ev.Heartbeat || prevState == "running")

	switch {
	case wasRunning && isTerminalStop:
		winStart, winEnd, secs := resolveComputeWindow(ev, prevActiveAt, at)
		if secs > 0 {
			if rec, ok := buildComputeUsageRecord(acct, computerID, provider, size, winStart, secs, env, ev); ok {
				*pending = append(*pending, pendingUsageRecord{Record: rec})
			}
		}
		nextActiveAt = winEnd

	case isHeartbeat:
		// If the event supplies an explicit window/seconds heartbeat payload,
		// meter that exact window; otherwise slice complete heartbeat windows
		// of ing.computeHeartbeat from prevActiveAt up to at.
		if ev.Seconds > 0 || strings.TrimSpace(ev.WindowStart) != "" {
			winStart, winEnd, secs := resolveComputeWindow(ev, prevActiveAt, at)
			if secs > 0 {
				if rec, ok := buildComputeUsageRecord(acct, computerID, provider, size, winStart, secs, env, ev); ok {
					*pending = append(*pending, pendingUsageRecord{Record: rec})
				}
			}
			nextActiveAt = winEnd
		} else if !prevActiveAt.IsZero() && at.After(prevActiveAt) {
			hb := ing.computeHeartbeat
			if hb <= 0 {
				hb = DefaultComputeHeartbeat
			}
			cursor := prevActiveAt
			for !cursor.Add(hb).After(at) {
				secs := int64(hb / time.Second)
				if rec, ok := buildComputeUsageRecord(acct, computerID, provider, size, cursor, secs, env, ev); ok {
					*pending = append(*pending, pendingUsageRecord{Record: rec})
				}
				cursor = cursor.Add(hb)
			}
			// Advance last_active_at only to the end of the last emitted window
			// so unbilled remainder seconds are carried into the next heartbeat
			// or terminal transition without drift or double billing.
			nextActiveAt = cursor
		}
	}

	if hasExisting {
		updates := map[string]any{
			"state": newState,
		}
		if !nextActiveAt.IsZero() && (newState == "running" || isTerminalStop) {
			updates["last_active_at"] = nextActiveAt.UTC().Truncate(time.Microsecond)
		}
		return tx.Model(&computers.Computer{}).
			Where("id = ? AND account_id = ?", computerID, acct).
			Updates(updates).Error
	}
	return nil
}

// MeterRunningComputers scans currently running computers for the account in
// ctx (advancing their last_active_at cursor in BILLING_COMPUTE_HEARTBEAT_SEC
// increments) and records idempotent compute usage windows via ports.UsageMeter.
func (ing *Ingestor) MeterRunningComputers(ctx context.Context, now time.Time) (int, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	acct, err := ports.RequireAccount(ctx)
	if err != nil {
		return 0, err
	}
	db, err := ing.resolveDB()
	if err != nil {
		return 0, err
	}
	if now.IsZero() {
		now = ing.clock.Now().UTC()
	} else {
		now = now.UTC()
	}
	hb := ing.computeHeartbeat
	if hb <= 0 {
		hb = DefaultComputeHeartbeat
	}

	isSQLite := isSQLiteDB(db)
	if isSQLite {
		ing.sqliteMu.Lock()
		defer ing.sqliteMu.Unlock()
	}

	var pending []pendingUsageRecord
	txErr := db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if err := setPostgresAccountConfigTx(tx, acct); err != nil {
			return err
		}
		var rows []computers.Computer
		if err := tx.Where("account_id = ? AND state = ?", acct, "running").
			Order("id ASC").
			Find(&rows).Error; err != nil {
			return err
		}
		for _, comp := range rows {
			if comp.LastActiveAt == nil || comp.LastActiveAt.IsZero() {
				continue
			}
			cursor := comp.LastActiveAt.UTC()
			if cursor.Add(hb).After(now) {
				continue
			}
			size := strings.ToLower(strings.TrimSpace(comp.Size))
			if size == "" {
				size = defaultComputeSize(comp.Provider)
			}
			advanced := false
			for !cursor.Add(hb).After(now) {
				secs := int64(hb / time.Second)
				if rec, ok := buildComputeUsageRecord(acct, comp.ID, comp.Provider, size, cursor, secs, gen.EventEnvelope{At: cursor.Add(hb)}, computerStatePayload{}); ok {
					pending = append(pending, pendingUsageRecord{Record: rec})
				}
				cursor = cursor.Add(hb)
				advanced = true
			}
			if advanced {
				if err := tx.Model(&computers.Computer{}).
					Where("id = ? AND account_id = ?", comp.ID, acct).
					Update("last_active_at", cursor.UTC().Truncate(time.Microsecond)).Error; err != nil {
					return err
				}
			}
		}
		return nil
	})
	if txErr != nil {
		return 0, txErr
	}
	if len(pending) == 0 {
		return 0, nil
	}
	if err := ing.recordPendingUsage(ctx, db, acct, pending); err != nil {
		return 0, err
	}
	return len(pending), nil
}

func resolveComputeWindow(ev computerStatePayload, prevActiveAt, eventAt time.Time) (start, end time.Time, seconds int64) {
	end = parseOptionalTime(ev.WindowEnd, eventAt).UTC()
	if strings.TrimSpace(ev.WindowStart) != "" {
		start = parseOptionalTime(ev.WindowStart, prevActiveAt).UTC()
	} else if !prevActiveAt.IsZero() && prevActiveAt.Before(end) {
		start = prevActiveAt.UTC()
	} else if ev.Seconds > 0 {
		start = end.Add(-time.Duration(ev.Seconds) * time.Second).UTC()
	} else {
		start = end
	}

	if ev.Seconds > 0 {
		seconds = ev.Seconds
	} else if end.After(start) {
		dur := end.Sub(start)
		seconds = int64(dur / time.Second)
		if seconds == 0 {
			seconds = 1
		}
	}
	return start, end, seconds
}

func buildComputeUsageRecord(
	acct, computerID, provider, size string,
	windowStart time.Time,
	seconds int64,
	env gen.EventEnvelope,
	ev computerStatePayload,
) (ports.UsageRecord, bool) {
	if seconds <= 0 {
		return ports.UsageRecord{}, false
	}
	prov := strings.ToLower(strings.TrimSpace(provider))
	var hostedBy ports.HostedBy
	switch prov {
	case "fly", "e2b":
		hostedBy = ports.HostedByHugoCloud
	case "docker", "local", "local_docker":
		hostedBy = ports.HostedByLocal
		if prov == "local_docker" {
			prov = "docker"
		}
	default:
		return ports.UsageRecord{}, false
	}

	sku := fmt.Sprintf("compute:%s:%s", prov, size)
	botID := firstNonEmpty(ev.BotID, env.BotID)
	runID := firstNonEmpty(ev.RunID, env.RunID)
	rootRunID := firstNonEmpty(ev.RootRunID, runID)

	return ports.UsageRecord{
		AccountID:      acct,
		IdempotencyKey: meter.ComputeIdempotencyKey(computerID, windowStart),
		At:             windowStart.UTC(),
		Kind:           ports.UsageKindComputer,
		CallKind:       ports.CallKindResource,
		HostedBy:       hostedBy,
		Provider:       prov,
		Model:          sku,
		SKU:            sku,
		UnitKind:       ports.UsageUnitSecond,
		Quantity:       seconds,
		Seconds:        seconds,
		ComputerID:     computerID,
		BotID:          botID,
		RunID:          runID,
		RootRunID:      rootRunID,
		Outcome:        ports.UsageOutcomeOK,
	}, true
}

func (ing *Ingestor) recordPendingUsage(ctx context.Context, db *gorm.DB, acct string, items []pendingUsageRecord) error {
	um := ing.resolveUsageMeter()
	if um == nil {
		return nil
	}
	acctCtx := ports.WithAccount(ctx, acct)
	for _, item := range items {
		saved, err := um.Record(acctCtx, item.Record)
		if err != nil {
			return fmt.Errorf("record usage (%s): %w", item.Record.IdempotencyKey, err)
		}
		// If a BYOK bot usage.recorded event supplied an explicit
		// estimated_provider_cost_micros for a model absent from cloud
		// price_list, preserve that estimate while strictly keeping
		// billed_cost_micros = 0.
		if !saved.Duplicate &&
			item.Record.HostedBy == ports.HostedByBYOK &&
			saved.EstimatedProviderCostMicros == 0 &&
			item.FallbackEstimatedProviderCostMicros > 0 &&
			saved.ID != "" &&
			db != nil {
			_ = db.WithContext(ctx).Table("usage_ledger").
				Where("id = ? AND account_id = ? AND billed_cost_micros = 0 AND estimated_provider_cost_micros = 0", saved.ID, acct).
				Update("estimated_provider_cost_micros", item.FallbackEstimatedProviderCostMicros).Error
		}
	}
	return nil
}

// --- Helpers ---

func upsertTenantRowTx(tx *gorm.DB, table string, pkCols, updateCols []string, acct string, row any) error {
	cols := make([]clause.Column, len(pkCols))
	for i, c := range pkCols {
		cols[i] = clause.Column{Name: c}
	}
	res := tx.Clauses(clause.OnConflict{
		Columns:   cols,
		DoUpdates: clause.AssignmentColumns(updateCols),
		Where: clause.Where{
			Exprs: []clause.Expression{
				clause.Eq{
					Column: clause.Column{Table: table, Name: "account_id"},
					Value:  acct,
				},
			},
		},
	}).Create(row)
	if res.Error != nil {
		return fmt.Errorf("upsert %s: %w", table, res.Error)
	}
	if res.RowsAffected == 0 {
		return ports.ErrConflict
	}
	return nil
}

func extractRawJSONField(data json.RawMessage, key string) json.RawMessage {
	if len(data) == 0 {
		return nil
	}
	var obj map[string]json.RawMessage
	if err := json.Unmarshal(data, &obj); err != nil {
		return nil
	}
	raw, ok := obj[key]
	if !ok || len(raw) == 0 || string(raw) == "null" {
		return nil
	}
	return raw
}

func extractStringField(data json.RawMessage, key string) string {
	raw := extractRawJSONField(data, key)
	if len(raw) == 0 {
		return ""
	}
	var s string
	if err := json.Unmarshal(raw, &s); err != nil {
		return ""
	}
	return strings.TrimSpace(s)
}

func marshalUsageJSON(raw json.RawMessage, typed *gen.EventRunUsage) (*bots.JSON, error) {
	if len(raw) > 0 && json.Valid(raw) {
		j := bots.JSON(raw)
		return &j, nil
	}
	if typed == nil {
		return nil, nil
	}
	b, err := json.Marshal(typed)
	if err != nil {
		return nil, err
	}
	j := bots.JSON(b)
	return &j, nil
}

func parseOptionalTime(raw string, fallback time.Time) time.Time {
	s := strings.TrimSpace(raw)
	if s != "" {
		if t, err := time.Parse(time.RFC3339Nano, s); err == nil {
			return t.UTC().Truncate(time.Microsecond)
		}
		if t, err := time.Parse(time.RFC3339, s); err == nil {
			return t.UTC().Truncate(time.Microsecond)
		}
	}
	return fallback.UTC().Truncate(time.Microsecond)
}

func firstNonEmpty(vals ...string) string {
	for _, v := range vals {
		if trimmed := strings.TrimSpace(v); trimmed != "" {
			return trimmed
		}
	}
	return ""
}

func optionalStringPtr(s string) *string {
	trimmed := strings.TrimSpace(s)
	if trimmed == "" {
		return nil
	}
	return &trimmed
}

func defaultCallKindForUsage(kind ports.UsageKind) ports.CallKind {
	switch kind {
	case ports.UsageKindRouter:
		return ports.CallKindRouter
	case ports.UsageKindComputer, ports.UsageKindBrowser, ports.UsageKindMCP, ports.UsageKindRoutine, ports.UsageKindStorage:
		return ports.CallKindResource
	default:
		return ports.CallKindTurn
	}
}

func isLocalProvider(provider, modelRef, model string) bool {
	p := strings.ToLower(strings.TrimSpace(provider))
	if p == "ollama" || p == "local" || p == "docker" || p == "mlx" || p == "llamacpp" {
		return true
	}
	ref := strings.ToLower(strings.TrimSpace(modelRef))
	if strings.HasPrefix(ref, "local:ollama") || strings.HasPrefix(ref, "ollama/") {
		return true
	}
	m := strings.ToLower(strings.TrimSpace(model))
	return strings.HasPrefix(m, "ollama/")
}

func defaultComputeSize(provider string) string {
	switch strings.ToLower(strings.TrimSpace(provider)) {
	case "fly":
		return "standard"
	case "e2b":
		return "small"
	default:
		return "local"
	}
}

type fixedClock struct{ t time.Time }

func (c fixedClock) Now() time.Time                         { return c.t }
func (c fixedClock) After(d time.Duration) <-chan time.Time { return ports.RealClock{}.After(d) }
