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
	"github.com/hugo-ai/hugo/internal/routines/fire"
	"github.com/hugo-ai/hugo/internal/store/approvals"
	"github.com/hugo-ai/hugo/internal/store/bots"
	"github.com/hugo-ai/hugo/internal/store/routines"
	"github.com/hugo-ai/hugo/pkg/ports"
)

// projectEventTx projects one accepted event envelope into the corresponding
// cloud read-model tables inside the active ingest SQL transaction.
func (ing *Ingestor) projectEventTx(
	ctx context.Context,
	tx *gorm.DB,
	acct string,
	env gen.EventEnvelope,
	now time.Time,
	txBilledEnd map[string]computeCursorPoint,
	post *usagePostCommit,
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
		return ing.projectUsageRecordedTx(ctx, tx, acct, now, env, txBilledEnd, post)
	case gen.EventTypeComputerState:
		return ing.projectComputerStateTx(ctx, tx, acct, now, env, txBilledEnd, post)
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

// projectRunStartedTx upserts a run row while preserving any already-terminal
// status/ended_at/usage when run.started arrives out of order after a terminal
// event (run.finished / run.failed / run.cancelled / run.interrupted).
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

	var existing bots.Run
	err := tx.Where("id = ?", runID).Take(&existing).Error
	switch {
	case err == nil:
		if trimChar26(existing.AccountID) != acct {
			return ports.ErrConflict
		}
		updates := map[string]any{
			"bot_id": botID,
			"origin": origin,
		}
		if convID != "" {
			updates["conversation_id"] = convID
		}
		if parentRun != nil {
			updates["parent_run"] = *parentRun
		}
		if env.Fence > existing.Fence {
			updates["fence"] = env.Fence
		}
		if existing.StartedAt.IsZero() || startedAt.Before(existing.StartedAt) {
			updates["started_at"] = startedAt
		}
		if !isTerminalRunStatus(existing.Status) {
			updates["status"] = status
		}
		return tx.Model(&bots.Run{}).
			Where("id = ? AND account_id = ?", runID, acct).
			Updates(updates).Error

	case errors.Is(err, gorm.ErrRecordNotFound):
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
		return tx.Create(&row).Error

	default:
		return fmt.Errorf("lookup run %s: %w", runID, err)
	}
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
		Where("id = ? AND account_id = ? AND status NOT IN ?", runID, acct, terminalRunStatuses).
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
	return projectRunTerminalTx(tx, acct, env, runID, status, endedAt, usageJSON)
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
	return projectRunTerminalTx(tx, acct, env, runID, status, endedAt, usageJSON)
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
	return projectRunTerminalTx(tx, acct, env, runID, status, endedAt, usageJSON)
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
	return projectRunTerminalTx(tx, acct, env, runID, "interrupted", endedAt, usageJSON)
}

// projectRunTerminalTx monotonically applies a terminal run transition. If the
// run row does not yet exist (out-of-order gap batch before run.started), it
// upserts a minimal terminal stub row when a tenant-owned bot_id can be
// resolved. If the run is already terminal, its status and ended_at are
// preserved.
func projectRunTerminalTx(
	tx *gorm.DB,
	acct string,
	env gen.EventEnvelope,
	runID, status string,
	endedAt time.Time,
	usageJSON *bots.JSON,
) error {
	var existing bots.Run
	err := tx.Where("id = ?", runID).Take(&existing).Error
	switch {
	case err == nil:
		if trimChar26(existing.AccountID) != acct {
			return ports.ErrConflict
		}
		updates := map[string]any{}
		if !isTerminalRunStatus(existing.Status) {
			updates["status"] = status
			updates["ended_at"] = endedAt
		}
		if usageJSON != nil && (!isTerminalRunStatus(existing.Status) || existing.Usage == nil) {
			updates["usage"] = usageJSON
		}
		if env.Fence > existing.Fence {
			updates["fence"] = env.Fence
		}
		if len(updates) == 0 {
			return nil
		}
		return tx.Model(&bots.Run{}).
			Where("id = ? AND account_id = ?", runID, acct).
			Updates(updates).Error

	case errors.Is(err, gorm.ErrRecordNotFound):
		botID, _, convID, origin := extractEventIdentity(env)
		if botID == "" && convID != "" {
			var convRow struct {
				BotID *string `gorm:"column:bot_id"`
			}
			cErr := tx.Table("conversations").
				Select("bot_id").
				Where("id = ? AND account_id = ?", convID, acct).
				Take(&convRow).Error
			if cErr == nil && convRow.BotID != nil {
				botID = trimChar26(*convRow.BotID)
			} else if cErr != nil && !errors.Is(cErr, gorm.ErrRecordNotFound) {
				return fmt.Errorf("lookup conversation %s for terminal run: %w", convID, cErr)
			}
		}
		if botID == "" {
			return nil
		}
		ok, bErr := tenantBotExistsTx(tx, acct, botID)
		if bErr != nil {
			return bErr
		}
		if !ok {
			return nil
		}
		if origin == "" {
			origin = "chat"
		}
		row := bots.Run{
			ID:             runID,
			AccountID:      acct,
			BotID:          botID,
			ConversationID: convID,
			Origin:         origin,
			Status:         status,
			Fence:          env.Fence,
			Usage:          usageJSON,
			StartedAt:      endedAt,
			EndedAt:        &endedAt,
		}
		return tx.Create(&row).Error

	default:
		return fmt.Errorf("lookup run %s: %w", runID, err)
	}
}

// ensureRunStubForChildTx checks whether runID already exists for acct; if not
// and a tenant-owned bot_id can be resolved from env, inserts a minimal
// non-terminal stub row so out-of-order approvals or tool_calls satisfy FK
// constraints before run.started arrives.
func ensureRunStubForChildTx(tx *gorm.DB, acct string, env gen.EventEnvelope, runID string) (bool, error) {
	if runID == "" {
		return false, nil
	}
	var existingAcct string
	err := tx.Table("runs").Select("account_id").Where("id = ?", runID).Take(&existingAcct).Error
	if err == nil {
		if trimChar26(existingAcct) != acct {
			return false, ports.ErrConflict
		}
		return true, nil
	}
	if !errors.Is(err, gorm.ErrRecordNotFound) {
		return false, fmt.Errorf("lookup parent run %s: %w", runID, err)
	}

	botID, _, convID, origin := extractEventIdentity(env)
	if botID == "" && convID != "" {
		var convRow struct {
			BotID *string `gorm:"column:bot_id"`
		}
		cErr := tx.Table("conversations").
			Select("bot_id").
			Where("id = ? AND account_id = ?", convID, acct).
			Take(&convRow).Error
		if cErr == nil && convRow.BotID != nil {
			botID = trimChar26(*convRow.BotID)
		} else if cErr != nil && !errors.Is(cErr, gorm.ErrRecordNotFound) {
			return false, cErr
		}
	}
	if botID == "" {
		return false, nil
	}
	ok, bErr := tenantBotExistsTx(tx, acct, botID)
	if bErr != nil || !ok {
		return false, bErr
	}
	if origin == "" {
		origin = "chat"
	}
	row := bots.Run{
		ID:             runID,
		AccountID:      acct,
		BotID:          botID,
		ConversationID: convID,
		Origin:         origin,
		Status:         "running",
		Fence:          env.Fence,
		StartedAt:      env.At,
	}
	if err := tx.Create(&row).Error; err != nil {
		return false, fmt.Errorf("insert stub run %s: %w", runID, err)
	}
	return true, nil
}

func tenantBotExistsTx(tx *gorm.DB, acct, botID string) (bool, error) {
	var cnt int64
	if err := tx.Table("bots").Where("id = ? AND account_id = ?", botID, acct).Count(&cnt).Error; err != nil {
		return false, fmt.Errorf("verify bot %s: %w", botID, err)
	}
	return cnt > 0, nil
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

	var existing bots.ToolCall
	err := tx.Where("id = ?", callID).Take(&existing).Error
	switch {
	case err == nil:
		if trimChar26(existing.AccountID) != acct {
			return ports.ErrConflict
		}
		updates := map[string]any{
			"run_id": runID,
			"tool":   firstNonEmpty(ev.Tool, existing.Tool, "unknown"),
			"kind":   firstNonEmpty(ev.Kind, existing.Kind, "read"),
			"args":   bots.JSON(argsRaw),
		}
		// Preserve terminal decision when tool.finished already arrived out of order.
		if existing.ResultRef == nil && existing.DurationMS == nil {
			updates["decision"] = firstNonEmpty(ev.Decision, existing.Decision, "allow")
		}
		return tx.Model(&bots.ToolCall{}).
			Where("id = ? AND account_id = ?", callID, acct).
			Updates(updates).Error

	case errors.Is(err, gorm.ErrRecordNotFound):
		if _, rErr := ensureRunStubForChildTx(tx, acct, env, runID); rErr != nil {
			return rErr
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
		return tx.Create(&row).Error

	default:
		return fmt.Errorf("lookup tool_call %s: %w", callID, err)
	}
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
	err := tx.Where("id = ?", callID).Take(&existing).Error
	if err == nil {
		if trimChar26(existing.AccountID) != acct {
			return ports.ErrConflict
		}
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
	if _, rErr := ensureRunStubForChildTx(tx, acct, env, runID); rErr != nil {
		return rErr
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
	return tx.Create(&row).Error
}

func isTerminalApprovalStatus(status string) bool {
	s := strings.ToLower(strings.TrimSpace(status))
	return s != "" && s != approvals.ApprovalStatusOpen
}

// projectApprovalRequestedTx inserts or backfills an approval row while
// preserving any already-terminal answer state when approval.requested arrives
// out of order after approval.answered.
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

	var existing approvals.Approval
	err := tx.Where("id = ?", id).Take(&existing).Error
	switch {
	case err == nil:
		if trimChar26(existing.AccountID) != acct {
			return ports.ErrConflict
		}
		updates := map[string]any{
			"run_id":       runID,
			"tool_call_id": toolCallID,
			"kind":         firstNonEmpty(ev.Kind, "tool"),
			"summary":      ev.Summary,
			"detail":       approvals.JSONBytes(detailRaw),
		}
		if existing.CreatedAt.IsZero() || env.At.Before(existing.CreatedAt) {
			updates["created_at"] = env.At
		}
		if !isTerminalApprovalStatus(existing.Status) {
			updates["status"] = approvals.ApprovalStatusOpen
		}
		return tx.Model(&approvals.Approval{}).
			Where("id = ? AND account_id = ?", id, acct).
			Updates(updates).Error

	case errors.Is(err, gorm.ErrRecordNotFound):
		if _, rErr := ensureRunStubForChildTx(tx, acct, env, runID); rErr != nil {
			return rErr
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
		return tx.Create(&row).Error

	default:
		return fmt.Errorf("lookup approval %s: %w", id, err)
	}
}

// projectApprovalAnsweredTx marks an approval as answered monotonically,
// upserting a minimal answered stub row if approval.requested has not yet
// arrived in an out-of-order gap batch.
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

	var existing approvals.Approval
	err := tx.Where("id = ?", id).Take(&existing).Error
	switch {
	case err == nil:
		if trimChar26(existing.AccountID) != acct {
			return ports.ErrConflict
		}
		if isTerminalApprovalStatus(existing.Status) {
			return nil
		}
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

	case errors.Is(err, gorm.ErrRecordNotFound):
		runID := firstNonEmpty(env.RunID, extractStringField(env.Data, "run_id"))
		if runID == "" {
			return nil
		}
		hasRun, rErr := ensureRunStubForChildTx(tx, acct, env, runID)
		if rErr != nil || !hasRun {
			return rErr
		}
		toolCallID := firstNonEmpty(extractStringField(env.Data, "tool_call_id"), id)
		kind := firstNonEmpty(extractStringField(env.Data, "kind"), "tool")
		row := approvals.Approval{
			ID:         id,
			AccountID:  acct,
			RunID:      runID,
			ToolCallID: toolCallID,
			Kind:       kind,
			Summary:    "",
			Detail:     approvals.JSONBytes(`{}`),
			Status:     approvals.ApprovalStatusAnswered,
			Answer:     &answer,
			AnsweredBy: answeredBy,
			AnsweredAt: &answeredAt,
			CreatedAt:  answeredAt,
		}
		return tx.Create(&row).Error

	default:
		return fmt.Errorf("lookup approval %s: %w", id, err)
	}
}

func isFinalRoutineStatus(status string) bool {
	s := strings.ToLower(strings.TrimSpace(status))
	if fire.RunStatus(s).IsTerminal() {
		return true
	}
	return s == "interrupted"
}

func isNonInitialRoutineStatus(status string) bool {
	s := strings.ToLower(strings.TrimSpace(status))
	return isFinalRoutineStatus(s) || s == "paused"
}

// projectRoutineFiredTx inserts or backfills a routine_runs row while
// preserving any already-paused or terminal status when routine.fired arrives
// out of order after routine.paused or routine.run.finished.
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

	var existing routines.RoutineRun
	err := tx.Where("fire_id = ?", fireID).Take(&existing).Error
	switch {
	case err == nil:
		if trimChar26(existing.AccountID) != acct {
			return ports.ErrConflict
		}
		updates := map[string]any{
			"routine_id":   routineID,
			"trigger_id":   triggerID,
			"scheduled_at": scheduledAt,
		}
		if devID != nil {
			updates["device_id"] = *devID
		}
		if runID != nil && existing.RunID == nil {
			updates["run_id"] = *runID
		}
		if existing.CreatedAt.IsZero() || env.At.Before(existing.CreatedAt) {
			updates["created_at"] = env.At
		}
		if !isNonInitialRoutineStatus(existing.Status) {
			updates["status"] = status
		}
		return tx.Model(&routines.RoutineRun{}).
			Where("fire_id = ? AND account_id = ?", fireID, acct).
			Updates(updates).Error

	case errors.Is(err, gorm.ErrRecordNotFound):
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
		return tx.Create(&row).Error

	default:
		return fmt.Errorf("lookup routine_run %s: %w", fireID, err)
	}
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
	runID := firstNonEmpty(env.RunID, extractStringField(env.Data, "run_id"))
	routineID := firstNonEmpty(ev.RoutineID, extractStringField(env.Data, "routine_id"))
	return projectRoutineTransitionTx(tx, acct, env, fireID, routineID, runID, status, true)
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
	runID := firstNonEmpty(env.RunID, extractStringField(env.Data, "run_id"))
	routineID := firstNonEmpty(ev.RoutineID, extractStringField(env.Data, "routine_id"))
	return projectRoutineTransitionTx(tx, acct, env, fireID, routineID, runID, status, false)
}

func projectRoutineTransitionTx(
	tx *gorm.DB,
	acct string,
	env gen.EventEnvelope,
	fireID, routineID, runID, status string,
	isFinal bool,
) error {
	var existing routines.RoutineRun
	err := tx.Where("fire_id = ?", fireID).Take(&existing).Error
	switch {
	case err == nil:
		if trimChar26(existing.AccountID) != acct {
			return ports.ErrConflict
		}
		updates := map[string]any{}
		if !isFinalRoutineStatus(existing.Status) && (isFinal || !isNonInitialRoutineStatus(existing.Status)) {
			updates["status"] = status
		}
		if runID != "" && existing.RunID == nil {
			updates["run_id"] = runID
		}
		if len(updates) == 0 {
			return nil
		}
		return tx.Model(&routines.RoutineRun{}).
			Where("fire_id = ? AND account_id = ?", fireID, acct).
			Updates(updates).Error

	case errors.Is(err, gorm.ErrRecordNotFound):
		if routineID == "" {
			return nil
		}
		var cnt int64
		if cErr := tx.Table("routines").
			Where("id = ? AND account_id = ?", routineID, acct).
			Count(&cnt).Error; cErr != nil {
			return fmt.Errorf("verify routine %s: %w", routineID, cErr)
		}
		if cnt == 0 {
			return nil
		}
		triggerID := firstNonEmpty(extractStringField(env.Data, "trigger_id"), routineID)
		row := routines.RoutineRun{
			FireID:      fireID,
			AccountID:   acct,
			RoutineID:   routineID,
			TriggerID:   triggerID,
			ScheduledAt: env.At,
			Status:      status,
			RunID:       optionalStringPtr(runID),
			DeviceID:    optionalStringPtr(env.DeviceID),
			CreatedAt:   env.At,
		}
		return tx.Create(&row).Error

	default:
		return fmt.Errorf("lookup routine_run %s: %w", fireID, err)
	}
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
			if trimChar26(existingAcct) != acct {
				return ports.ErrConflict
			}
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
		prevID = trimChar26(tip.ID)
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
