package ingest

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"sort"
	"strings"
	"sync"
	"time"

	"gorm.io/gorm"

	"github.com/hugo-ai/hugo/api/gen"
	"github.com/hugo-ai/hugo/internal/billing/meter"
	"github.com/hugo-ai/hugo/internal/cloud/entitlements"
	"github.com/hugo-ai/hugo/internal/store/computers"
	"github.com/hugo-ai/hugo/internal/store/devices"
	"github.com/hugo-ai/hugo/pkg/ports"
)

const (
	accountSweepPageSize       = 500
	lifecycleScanPageSize      = 100
	maxLifecycleScanPages      = 10
	lifecycleClockSkewSlack    = 5 * time.Minute
	postStopClockSkewTolerance = time.Second
)

// pendingUsageRecord pairs a CR-012 usage_ledger write with an optional
// client-reported BYOK provider cost estimate used only when no global
// price_list entry covers the BYOK model.
type pendingUsageRecord struct {
	Record                              ports.UsageRecord
	FallbackEstimatedProviderCostMicros int64
}

type computeCursorPoint struct {
	ID         string
	At         time.Time
	End        time.Time
	Transition string
	StopAt     time.Time
	WakeAt     time.Time
	Tags       map[string]string
}

func computeCursorPointFromTags(id string, at time.Time, seconds int64, tags map[string]string) computeCursorPoint {
	start := at.UTC().Truncate(time.Microsecond)
	if seconds < 0 {
		seconds = 0
	}
	end := start.Add(time.Duration(seconds) * time.Second)
	var cloned map[string]string
	var transition string
	var stopAt, wakeAt time.Time
	if len(tags) > 0 {
		cloned = make(map[string]string, len(tags))
		for k, v := range tags {
			cloned[k] = v
		}
		transition = strings.ToLower(strings.TrimSpace(tags["transition"]))
		stopAt = parseOptionalTime(tags["stop_at"], time.Time{})
		wakeAt = parseOptionalTime(tags["wake_at"], time.Time{})
	}
	return computeCursorPoint{
		ID:         trimChar26(id),
		At:         start,
		End:        end,
		Transition: transition,
		StopAt:     stopAt,
		WakeAt:     wakeAt,
		Tags:       cloned,
	}
}

type usagePostCommit struct {
	Records      []ports.UsageLedgerRecord
	StorageOps   []string
	BudgetEvents []ports.BudgetEvent
}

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

type computerStatePayload struct {
	gen.ComputerStateEvent
	Size        string `json:"size,omitempty"`
	Role        string `json:"role,omitempty"`
	ProviderRef string `json:"provider_ref,omitempty"`
	WindowStart string `json:"window_start,omitempty"`
	WindowEnd   string `json:"window_end,omitempty"`
	Seconds     int64  `json:"seconds,omitempty"`
	Heartbeat   bool   `json:"heartbeat,omitempty"`
	BotID       string `json:"bot_id,omitempty"`
	RunID       string `json:"run_id,omitempty"`
	RootRunID   string `json:"root_run_id,omitempty"`
}

// projectUsageRecordedTx records a bot-reported local/BYOK LLM or tool usage
// event (CR-012) atomically inside the active ingest SQL transaction.
//
// Security invariant: cloud-billed inference is metered exclusively by
// INFER-PROXY. Incoming bot usage.recorded events claiming hosted_by=hugo_cloud
// are ignored so a compromised device cannot forge cloud charges or debit
// credit_balances.
func (ing *Ingestor) projectUsageRecordedTx(
	ctx context.Context,
	tx *gorm.DB,
	acct string,
	now time.Time,
	env gen.EventEnvelope,
	txBilledEnd map[string]computeCursorPoint,
	post *usagePostCommit,
) error {
	var ev usageRecordedPayload
	if err := json.Unmarshal(env.Data, &ev); err != nil {
		return fmt.Errorf("%w: decode usage.recorded: %v", ports.ErrInvalidInput, err)
	}

	rawHosted := strings.ToLower(strings.TrimSpace(firstNonEmpty(ev.HostedBy, ev.BillingMode)))
	var hostedBy ports.HostedBy
	switch rawHosted {
	case string(ports.HostedByHugoCloud):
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
		callKind = defaultUsageCallKind(kind)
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
	if fallbackEst < 0 || hostedBy != ports.HostedByBYOK {
		fallbackEst = 0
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

	return ing.recordUsageItemTx(ctx, tx, acct, now, pendingUsageRecord{
		Record:                              rec,
		FallbackEstimatedProviderCostMicros: fallbackEst,
	}, txBilledEnd, post)
}

// computeSession represents the SQL-durable billing session state for one
// computer, derived from the latest compute usage_ledger row's tags
// (transition, stop_at, wake_at) under per-computer locking.
type computeSession struct {
	L      *computeCursorPoint // latest compute row (nil if none or recreated)
	Open   bool                // L != nil && L.Transition != "stop"
	Cursor time.Time           // start of next unbilled interval (zero => fail-closed)
}

func isComputeStopState(st string) bool {
	switch st {
	case "paused", "stopped", "gone", "sleeping":
		return true
	default:
		return false
	}
}

// lockComputeTx acquires a per-(account, computer) transaction-scoped advisory
// lock on Postgres to serialize hub ingest, worker/api sweep, and bus lifecycle
// writers. SQLite writers already hold ing.sqliteMu. Callers with multiple
// computers MUST lock in ascending computerID order.
func lockComputeTx(tx *gorm.DB, acct, computerID string) error {
	if tx == nil || computerID == "" || isSQLiteDB(tx) {
		return nil
	}
	key := "compute:" + acct + ":" + computerID
	return tx.Exec("SELECT pg_advisory_xact_lock(hashtextextended(?, 0))", key).Error
}

func extractSortedComputerStateIDs(events []gen.EventEnvelope) []string {
	seen := make(map[string]struct{})
	var ids []string
	for _, env := range events {
		if env.Type != string(gen.EventTypeComputerState) || len(env.Data) == 0 {
			continue
		}
		var ev computerStatePayload
		if json.Unmarshal(env.Data, &ev) != nil {
			continue
		}
		id := strings.TrimSpace(ev.ComputerID)
		if id == "" {
			continue
		}
		if _, ok := seen[id]; ok {
			continue
		}
		seen[id] = struct{}{}
		ids = append(ids, id)
	}
	sort.Strings(ids)
	return ids
}

// computeWakeQualifies enforces the single staleness rule for post-stop wake
// timestamps against the latest compute ledger row L:
//   - When L == nil: W must be >= lowerNil (when lowerNil is non-zero).
//   - When L carries an exact stop_at tag: W >= L.StopAt (pre-stop wakes are always stale).
//   - For legacy/seeded stop rows without stop_at: W > L.At (when End > At)
//     and W >= max(L.At, L.End - 1s) to tolerate 1s sub-second rounding and skew.
func computeWakeQualifies(L *computeCursorPoint, lowerNil, W time.Time) bool {
	if W.IsZero() {
		return false
	}
	W = W.UTC()
	if L == nil {
		return lowerNil.IsZero() || !W.Before(lowerNil)
	}
	if !L.StopAt.IsZero() {
		return !W.Before(L.StopAt)
	}
	threshold := L.End.Add(-postStopClockSkewTolerance)
	if threshold.Before(L.At) {
		threshold = L.At
	}
	afterStart := !L.End.After(L.At) || W.After(L.At)
	return afterStart && !W.Before(threshold)
}

// projectComputerStateTx updates computers.state and atomically records
// idempotent compute runtime usage inside the active SQL transaction using
// the SQL-durable ledger-tag session state machine (transition, stop_at,
// wake_at) under the pre-acquired per-computer lock.
//
// Invariants:
//  1. Session open/closed state and boundaries persist in usage_ledger.tags so
//     RoleHub, RoleWorker, RoleAPI, and restarted pods read one source of truth.
//  2. Running billing is keyed on durable session state rather than prevState
//     heuristics; bare running events without a computers row meter cleanly.
//  3. NEVER mutate computers.last_active_at on heartbeats or stops so
//     lifecycle.Manager.EvaluateIdle's 15m idle timeout is preserved.
//  4. Classify own-provider / BYOK Fly and E2B companions as HostedByBYOK
//     (billed_cost_micros=0, zero cloud included-hours, zero budget hard-stop).
func (ing *Ingestor) projectComputerStateTx(
	ctx context.Context,
	tx *gorm.DB,
	acct string,
	now time.Time,
	env gen.EventEnvelope,
	txBilledEnd map[string]computeCursorPoint,
	post *usagePostCommit,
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

	at := env.At
	if at.IsZero() {
		at = now
	}
	at = at.UTC().Truncate(time.Microsecond)

	var existing computers.Computer
	found := false
	err := tx.Where("id = ? AND account_id = ?", computerID, acct).Take(&existing).Error
	if err == nil {
		found = true
	} else if !errors.Is(err, gorm.ErrRecordNotFound) {
		return fmt.Errorf("lookup computer %s: %w", computerID, err)
	}

	pre := ""
	if found {
		pre = strings.ToLower(strings.TrimSpace(existing.State))
	}
	prevEv := strings.ToLower(strings.TrimSpace(ev.PreviousState))

	compView := existing
	if !found {
		compView = computers.Computer{
			ID:        computerID,
			AccountID: acct,
			Provider:  strings.TrimSpace(ev.Provider),
			Size:      strings.TrimSpace(ev.Size),
			Role:      strings.TrimSpace(ev.Role),
		}
		if ref := strings.TrimSpace(ev.ProviderRef); ref != "" {
			compView.ProviderRef = &ref
		}
	} else {
		if strings.TrimSpace(compView.Provider) == "" && strings.TrimSpace(ev.Provider) != "" {
			compView.Provider = strings.TrimSpace(ev.Provider)
		}
		if strings.TrimSpace(compView.Size) == "" && strings.TrimSpace(ev.Size) != "" {
			compView.Size = strings.TrimSpace(ev.Size)
		}
		if strings.TrimSpace(compView.Role) == "" && strings.TrimSpace(ev.Role) != "" {
			compView.Role = strings.TrimSpace(ev.Role)
		}
		if (compView.ProviderRef == nil || strings.TrimSpace(*compView.ProviderRef) == "") && strings.TrimSpace(ev.ProviderRef) != "" {
			ref := strings.TrimSpace(ev.ProviderRef)
			compView.ProviderRef = &ref
		}
	}

	size := strings.ToLower(strings.TrimSpace(compView.Size))
	if size == "" {
		size = defaultComputeSize(entitlements.NormalizeProvider(compView.Provider))
	}
	compView.Size = size

	hb := ing.computeHeartbeat
	if hb <= 0 {
		hb = DefaultComputeHeartbeat
	}

	var existingPtr *computers.Computer
	if found {
		existingPtr = &existing
	}

	switch {
	case newState == "running":
		explicit := (prevEv != "" && prevEv != "running") || (found && pre != "running")
		L, lErr := loadLatestComputeLedgerRowTx(tx, acct, computerID, txBilledEnd)
		if lErr != nil {
			return lErr
		}
		var lowerNil time.Time
		if found && !existing.CreatedAt.IsZero() {
			lowerNil = existing.CreatedAt.UTC().Add(-lifecycleClockSkewSlack)
		}
		if L != nil && found && !existing.CreatedAt.IsZero() && existing.CreatedAt.UTC().After(L.End) {
			L = nil
			lowerNil = existing.CreatedAt.UTC()
		}

		// Reject stale running reports predating the latest durable stop boundary
		// without billing, stamping wake_at, or flipping computers.state.
		if L != nil && L.Transition == "stop" && !computeWakeQualifies(L, lowerNil, at) {
			return nil
		}

		if explicit {
			if L != nil && L.Transition == "stop" {
				if err := stampComputeWakeTx(tx, acct, computerID, L, at, txBilledEnd); err != nil {
					return err
				}
			} else if L != nil {
				if !at.Before(L.End) {
					// Missed stop: close previous open session at L.End and stamp wake_at=at.
					if err := retagComputeLedgerTx(tx, acct, computerID, L, "stop", L.End, at, txBilledEnd); err != nil {
						return err
					}
				} else if found && pre != "running" && at.Before(L.At) {
					// Stale pre-window running event while computer is stopped in DB.
					return nil
				}
			}
		} else {
			sess, sErr := ing.resolveComputeSessionTx(ctx, tx, acct, computerID, existingPtr, now, txBilledEnd, env.DeviceID, env.Seq)
			if sErr != nil {
				return sErr
			}
			if sess.L != nil && sess.L.Transition == "stop" && !computeWakeQualifies(sess.L, lowerNil, at) {
				return nil
			}
			if !sess.Cursor.IsZero() {
				if strings.TrimSpace(ev.WindowStart) != "" || ev.Seconds > 0 {
					end := parseOptionalTime(ev.WindowEnd, at).UTC()
					start := parseOptionalTime(ev.WindowStart, sess.Cursor).UTC()
					if start.Before(sess.Cursor) {
						start = sess.Cursor
					}
					var secs int64
					if end.After(start) {
						maxSecs := int64(end.Sub(start) / time.Second)
						if ev.Seconds > 0 && ev.Seconds < maxSecs {
							secs = ev.Seconds
						} else {
							secs = maxSecs
						}
					}
					if secs > 0 {
						if rec, ok := buildComputeUsageRecord(acct, compView, start, secs, env, ev, "heartbeat", time.Time{}); ok {
							if err := ing.recordUsageItemTx(ctx, tx, acct, now, pendingUsageRecord{Record: rec}, txBilledEnd, post); err != nil {
								return err
							}
						}
					}
				} else {
					// Implicit running continuation: slice strictly into complete
					// ComputeHeartbeat windows matching MeterRunningComputers.
					end := parseOptionalTime(ev.WindowEnd, at).UTC()
					cur := sess.Cursor.UTC()
					hbSecs := int64(hb / time.Second)
					if hbSecs <= 0 {
						hbSecs = 1
					}
					step := time.Duration(hbSecs) * time.Second
					for !cur.Add(step).After(end) {
						if rec, ok := buildComputeUsageRecord(acct, compView, cur, hbSecs, env, ev, "heartbeat", time.Time{}); ok {
							if err := ing.recordUsageItemTx(ctx, tx, acct, now, pendingUsageRecord{Record: rec}, txBilledEnd, post); err != nil {
								return err
							}
						}
						cur = cur.Add(step)
					}
				}
			}
		}

		if found {
			updates := map[string]any{"state": newState}
			if explicit && (existing.LastActiveAt == nil || existing.LastActiveAt.UTC().Before(at)) {
				updates["last_active_at"] = at
			}
			return tx.Model(&computers.Computer{}).
				Where("id = ? AND account_id = ?", computerID, acct).
				Updates(updates).Error
		}
		return nil

	case isComputeStopState(newState):
		sess, sErr := ing.resolveComputeSessionTx(ctx, tx, acct, computerID, existingPtr, now, txBilledEnd, env.DeviceID, env.Seq)
		if sErr != nil {
			return sErr
		}
		if sess.Open || !sess.Cursor.IsZero() || prevEv == "running" || (found && pre == "running") {
			if err := ing.closeComputeSessionTx(ctx, tx, acct, now, compView, env, ev, sess, at, txBilledEnd, post); err != nil {
				return err
			}
		}
		if found {
			// Skip flipping state when this stop is stale relative to a newer wake.
			if pre == "running" && existing.LastActiveAt != nil && existing.LastActiveAt.UTC().After(at) {
				return nil
			}
			return tx.Model(&computers.Computer{}).
				Where("id = ? AND account_id = ?", computerID, acct).
				Update("state", newState).Error
		}
		return nil

	default:
		if found {
			return tx.Model(&computers.Computer{}).
				Where("id = ? AND account_id = ?", computerID, acct).
				Update("state", newState).Error
		}
		return nil
	}
}

// MeterRunningComputers scans currently running computers for the account in
// ctx and atomically records idempotent compute usage windows in
// BILLING_COMPUTE_HEARTBEAT_SEC increments without mutating
// computers.last_active_at. Non-running computers whose latest compute row is
// still open are durably retagged {transition:"stop", stop_at:now} under the
// per-computer lock so all roles and restarts observe the closed boundary.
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
	now = now.Truncate(time.Microsecond)
	hb := ing.computeHeartbeat
	if hb <= 0 {
		hb = DefaultComputeHeartbeat
	}
	hbSecs := int64(hb / time.Second)
	if hbSecs <= 0 {
		hbSecs = 1
	}
	step := time.Duration(hbSecs) * time.Second

	if isSQLiteDB(db) {
		ing.sqliteMu.Lock()
		defer ing.sqliteMu.Unlock()
	}

	emitted := 0
	var post usagePostCommit
	txErr := db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if err := setPostgresAccountConfigTx(tx, acct); err != nil {
			return err
		}

		var rawRunningIDs []string
		if err := tx.Table("computers").
			Select("id").
			Where("account_id = ? AND state = ?", acct, "running").
			Order("id ASC").
			Pluck("id", &rawRunningIDs).Error; err != nil {
			return err
		}

		// Find non-running computers whose latest compute row is still open so
		// DB-only stops are durably recorded in usage_ledger.tags without
		// querying device_events.
		var nonRunningRows []struct {
			ID   string `gorm:"column:id"`
			Tags string `gorm:"column:tags"`
		}
		if err := tx.Raw(`
			SELECT c.id, u.tags
			FROM computers c
			JOIN usage_ledger u
			  ON u.account_id = c.account_id
			 AND u.computer_id = c.id
			 AND u.kind = ?
			 AND u.at = (
			       SELECT MAX(u2.at)
			       FROM usage_ledger u2
			       WHERE u2.account_id = c.account_id
			         AND u2.computer_id = c.id
			         AND u2.kind = ?
			     )
			WHERE c.account_id = ?
			  AND c.state <> ?
			ORDER BY c.id ASC
		`, string(ports.UsageKindComputer), string(ports.UsageKindComputer), acct, "running").Scan(&nonRunningRows).Error; err != nil && !isMissingTableErr(err) {
			return err
		}

		runningIDs := make([]string, 0, len(rawRunningIDs))
		allSeen := make(map[string]struct{}, len(rawRunningIDs)+len(nonRunningRows))
		allIDs := make([]string, 0, len(rawRunningIDs)+len(nonRunningRows))
		for _, raw := range rawRunningIDs {
			id := trimChar26(raw)
			if id == "" {
				continue
			}
			if _, ok := allSeen[id]; !ok {
				allSeen[id] = struct{}{}
				allIDs = append(allIDs, id)
			}
			runningIDs = append(runningIDs, id)
		}

		nonRunningSet := make(map[string]struct{}, len(nonRunningRows))
		for _, r := range nonRunningRows {
			id := trimChar26(r.ID)
			if id == "" {
				continue
			}
			tags := unmarshalUsageTags(r.Tags)
			if strings.EqualFold(strings.TrimSpace(tags["transition"]), "stop") {
				continue
			}
			nonRunningSet[id] = struct{}{}
			if _, ok := allSeen[id]; !ok {
				allSeen[id] = struct{}{}
				allIDs = append(allIDs, id)
			}
		}

		sort.Strings(allIDs)
		for _, id := range allIDs {
			if err := lockComputeTx(tx, acct, id); err != nil {
				return err
			}
		}

		txBilledEnd := make(map[string]computeCursorPoint, len(allIDs))

		sort.Strings(runningIDs)
		for _, compID := range runningIDs {
			var comp computers.Computer
			err := tx.Where("id = ? AND account_id = ?", compID, acct).Take(&comp).Error
			if errors.Is(err, gorm.ErrRecordNotFound) {
				continue
			}
			if err != nil {
				return err
			}
			if !strings.EqualFold(strings.TrimSpace(comp.State), "running") {
				nonRunningSet[compID] = struct{}{}
				continue
			}

			sess, sErr := ing.resolveComputeSessionTx(ctx, tx, acct, comp.ID, &comp, now, txBilledEnd, "", 0)
			if sErr != nil {
				return sErr
			}
			cursor := sess.Cursor
			if cursor.IsZero() || cursor.Add(step).After(now) {
				continue
			}
			size := strings.ToLower(strings.TrimSpace(comp.Size))
			if size == "" {
				size = defaultComputeSize(entitlements.NormalizeProvider(comp.Provider))
			}
			comp.Size = size
			for !cursor.Add(step).After(now) {
				if rec, ok := buildComputeUsageRecord(acct, comp, cursor, hbSecs, gen.EventEnvelope{At: cursor.Add(step)}, computerStatePayload{}, "heartbeat", time.Time{}); ok {
					if err := ing.recordUsageItemTx(ctx, tx, acct, now, pendingUsageRecord{Record: rec}, txBilledEnd, &post); err != nil {
						return err
					}
					emitted++
				}
				cursor = cursor.Add(step)
			}
		}

		if len(nonRunningSet) > 0 {
			closeIDs := make([]string, 0, len(nonRunningSet))
			for id := range nonRunningSet {
				closeIDs = append(closeIDs, id)
			}
			sort.Strings(closeIDs)
			for _, compID := range closeIDs {
				// Re-read computer state under the per-computer lock so a
				// concurrent wake to running is never clobbered.
				var curState string
				stErr := tx.Table("computers").
					Select("state").
					Where("id = ? AND account_id = ?", compID, acct).
					Take(&curState).Error
				if errors.Is(stErr, gorm.ErrRecordNotFound) {
					continue
				}
				if stErr != nil {
					return stErr
				}
				if strings.EqualFold(strings.TrimSpace(curState), "running") {
					continue
				}

				L, lErr := loadLatestComputeLedgerRowTx(tx, acct, compID, txBilledEnd)
				if lErr != nil {
					return lErr
				}
				if L != nil && L.Transition != "stop" {
					if err := retagComputeLedgerTx(tx, acct, compID, L, "stop", now, time.Time{}, txBilledEnd); err != nil {
						return err
					}
				}
			}
		}

		return nil
	})
	if txErr != nil {
		return 0, txErr
	}

	ing.emitPostCommitUsage(ctx, &post)
	return emitted, nil
}

// MeterAllRunningComputers sweeps running computers across all accounts in
// deterministic ID order, binding each tenant via ports.WithAccount so Postgres
// RLS (app.account_id) is set per account transaction.
func (ing *Ingestor) MeterAllRunningComputers(ctx context.Context, now time.Time) (int, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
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

	totalEmitted := 0
	var errs []error
	afterID := ""
	for {
		if err := ctx.Err(); err != nil {
			return totalEmitted, err
		}
		var acctIDs []string
		q := db.WithContext(ctx).Table("accounts").Select("id")
		if afterID != "" {
			q = q.Where("id > ?", afterID)
		}
		if err := q.Order("id ASC").Limit(accountSweepPageSize).Pluck("id", &acctIDs).Error; err != nil {
			return totalEmitted, fmt.Errorf("list accounts for compute sweep: %w", err)
		}
		if len(acctIDs) == 0 {
			break
		}
		for _, rawID := range acctIDs {
			acctID := trimChar26(rawID)
			if acctID == "" {
				continue
			}
			n, mErr := ing.MeterRunningComputers(ports.WithAccount(ctx, acctID), now)
			totalEmitted += n
			if mErr != nil {
				ing.logger.WarnContext(ctx, "compute heartbeat metering failed for account",
					slog.String("account_id", acctID),
					slog.String("error", mErr.Error()),
				)
				errs = append(errs, fmt.Errorf("account %s: %w", acctID, mErr))
			}
		}
		afterID = acctIDs[len(acctIDs)-1]
		if len(acctIDs) < accountSweepPageSize {
			break
		}
	}
	return totalEmitted, errors.Join(errs...)
}

// ObserveComputerStateEvent durably records a bus-published computer.state
// stop or explicit wake transition (for example from lifecycle.Manager) into
// usage_ledger.tags under the per-computer lock without modifying computers.
// Device-origin envelopes already persisted in device_events are skipped.
func (ing *Ingestor) ObserveComputerStateEvent(ctx context.Context, env gen.EventEnvelope) error {
	if ctx == nil {
		ctx = context.Background()
	}
	if len(env.Data) == 0 {
		return nil
	}
	var ev computerStatePayload
	if json.Unmarshal(env.Data, &ev) != nil {
		return nil
	}
	acct := trimChar26(env.AccountID)
	computerID := strings.TrimSpace(ev.ComputerID)
	if acct == "" || computerID == "" {
		return nil
	}
	st := strings.ToLower(strings.TrimSpace(ev.State))
	prev := strings.ToLower(strings.TrimSpace(ev.PreviousState))
	isStop := isComputeStopState(st)
	isExplicitWake := st == "running" && prev != "" && prev != "running"
	if !isStop && !isExplicitWake {
		return nil
	}

	db, err := ing.resolveDB()
	if err != nil {
		return err
	}
	now := ing.clock.Now().UTC().Truncate(time.Microsecond)
	evAt := env.At.UTC().Truncate(time.Microsecond)
	if evAt.IsZero() {
		evAt = now
	}

	if isSQLiteDB(db) {
		ing.sqliteMu.Lock()
		defer ing.sqliteMu.Unlock()
	}

	var post usagePostCommit
	txErr := db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if err := setPostgresAccountConfigTx(tx, acct); err != nil {
			return err
		}

		// Skip device-origin envelopes already projected by IngestBatch.
		exists, existErr := lookupExistingDeviceEventTx(tx, acct, env.DeviceID, env.Seq)
		if existErr != nil {
			return existErr
		}
		if exists {
			return nil
		}

		var comp computers.Computer
		if err := tx.Where("id = ? AND account_id = ?", computerID, acct).Take(&comp).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return nil
			}
			return err
		}

		if err := lockComputeTx(tx, acct, computerID); err != nil {
			return err
		}
		if err := tx.Where("id = ? AND account_id = ?", computerID, acct).Take(&comp).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return nil
			}
			return err
		}

		size := strings.ToLower(strings.TrimSpace(comp.Size))
		if size == "" {
			size = defaultComputeSize(entitlements.NormalizeProvider(comp.Provider))
		}
		comp.Size = size

		txBilledEnd := make(map[string]computeCursorPoint, 1)
		if isStop {
			sess, sErr := ing.resolveComputeSessionTx(ctx, tx, acct, computerID, &comp, now, txBilledEnd, "", 0)
			if sErr != nil {
				return sErr
			}
			return ing.closeComputeSessionTx(ctx, tx, acct, now, comp, env, ev, sess, evAt, txBilledEnd, &post)
		}

		L, lErr := loadLatestComputeLedgerRowTx(tx, acct, computerID, txBilledEnd)
		if lErr != nil {
			return lErr
		}
		if L != nil && !comp.CreatedAt.IsZero() && comp.CreatedAt.UTC().After(L.End) {
			return nil
		}
		if L != nil && L.Transition == "stop" {
			return stampComputeWakeTx(tx, acct, computerID, L, evAt, txBilledEnd)
		}
		if L != nil && !evAt.Before(L.End) {
			return retagComputeLedgerTx(tx, acct, computerID, L, "stop", L.End, evAt, txBilledEnd)
		}
		return nil
	})
	if txErr != nil {
		return txErr
	}

	ing.emitPostCommitUsage(ctx, &post)
	return nil
}

// RunComputeHeartbeatLoop runs periodic multi-account compute heartbeat
// metering on the configured ComputeHeartbeat interval until ctx is canceled.
// When ports.Bus is configured, it also durably observes computer.state
// lifecycle events published by lifecycle.Manager.
// Registered as an app.RoleRunner in WireApp on Postgres-backed roles.
func (ing *Ingestor) RunComputeHeartbeatLoop(ctx context.Context) error {
	if ctx == nil {
		ctx = context.Background()
	}
	hb := ing.computeHeartbeat
	if hb <= 0 {
		hb = DefaultComputeHeartbeat
	}

	var busWG sync.WaitGroup
	if bus := ing.resolveBus(); bus != nil {
		sub, err := bus.Subscribe(ctx, string(gen.EventTypeComputerState))
		if err != nil {
			if !errors.Is(err, context.Canceled) {
				ing.logger.WarnContext(ctx, "compute heartbeat loop failed to subscribe computer.state",
					slog.String("error", err.Error()),
				)
			}
		} else {
			defer func() {
				_ = sub.Unsubscribe()
				busWG.Wait()
			}()
			busWG.Add(1)
			go func() {
				defer busWG.Done()
				for {
					select {
					case <-ctx.Done():
						return
					case msg, ok := <-sub.Messages():
						if !ok {
							return
						}
						var env gen.EventEnvelope
						if json.Unmarshal(msg.Payload, &env) != nil {
							continue
						}
						if obsErr := ing.ObserveComputerStateEvent(ctx, env); obsErr != nil && !errors.Is(obsErr, context.Canceled) {
							ing.logger.WarnContext(ctx, "compute heartbeat loop failed to observe computer.state",
								slog.String("error", obsErr.Error()),
							)
						}
					}
				}
			}()
		}
	}

	for {
		if ctx.Err() != nil {
			return nil
		}
		select {
		case <-ctx.Done():
			return nil
		case <-ing.clock.After(hb):
			if ctx.Err() != nil {
				return nil
			}
			if _, err := ing.resolveDB(); err != nil {
				continue
			}
			if _, err := ing.MeterAllRunningComputers(ctx, ing.clock.Now().UTC()); err != nil && !errors.Is(err, context.Canceled) {
				ing.logger.WarnContext(ctx, "periodic compute heartbeat sweep failed",
					slog.String("error", err.Error()),
				)
			}
		}
	}
}

func loadLatestComputeLedgerRowTx(
	tx *gorm.DB,
	acct, computerID string,
	txBilledEnd map[string]computeCursorPoint,
) (*computeCursorPoint, error) {
	var L *computeCursorPoint

	var lastRow struct {
		ID      string    `gorm:"column:id"`
		At      time.Time `gorm:"column:at"`
		Seconds *int64    `gorm:"column:seconds"`
		Tags    string    `gorm:"column:tags"`
	}
	err := tx.Table("usage_ledger").
		Select("id, at, seconds, tags").
		Where("account_id = ? AND kind = ? AND computer_id = ?",
			acct, string(ports.UsageKindComputer), computerID).
		Order("at DESC, id DESC").
		Limit(1).
		Take(&lastRow).Error
	if err == nil {
		secs := int64(0)
		if lastRow.Seconds != nil && *lastRow.Seconds > 0 {
			secs = *lastRow.Seconds
		}
		pt := computeCursorPointFromTags(lastRow.ID, lastRow.At, secs, unmarshalUsageTags(lastRow.Tags))
		L = &pt
	} else if !errors.Is(err, gorm.ErrRecordNotFound) {
		if !isMissingTableErr(err) {
			return nil, fmt.Errorf("lookup latest compute usage for %s: %w", computerID, err)
		}
	}

	if txBilledEnd != nil {
		if pt, ok := txBilledEnd[computerID]; ok && !pt.End.IsZero() && (L == nil || !pt.End.Before(L.End)) {
			cp := pt
			L = &cp
		}
	}
	return L, nil
}

// retagComputeLedgerTx updates only the JSON tags column of the latest compute
// usage_ledger row L (never inserting an extra row or changing seconds/cost)
// and updates the intra-tx overlay txBilledEnd.
func retagComputeLedgerTx(
	tx *gorm.DB,
	acct, computerID string,
	L *computeCursorPoint,
	transition string,
	stopAt, wakeAt time.Time,
	txBilledEnd map[string]computeCursorPoint,
) error {
	if L == nil {
		return nil
	}
	merged := make(map[string]string, len(L.Tags)+3)
	for k, v := range L.Tags {
		merged[k] = v
	}
	if transition != "" {
		merged["transition"] = transition
	}
	if !stopAt.IsZero() {
		stopAt = stopAt.UTC().Truncate(time.Microsecond)
		merged["stop_at"] = stopAt.Format(time.RFC3339Nano)
	} else {
		delete(merged, "stop_at")
	}
	if !wakeAt.IsZero() {
		wakeAt = wakeAt.UTC().Truncate(time.Microsecond)
		merged["wake_at"] = wakeAt.Format(time.RFC3339Nano)
	} else {
		delete(merged, "wake_at")
	}

	encoded := marshalUsageTags(merged)
	q := tx.Table("usage_ledger")
	if L.ID != "" {
		q = q.Where("account_id = ? AND id = ?", acct, L.ID)
	} else {
		q = q.Where("account_id = ? AND idempotency_key = ?", acct, meter.ComputeIdempotencyKey(computerID, L.At))
	}
	if err := q.Update("tags", encoded).Error; err != nil {
		return fmt.Errorf("retag compute usage_ledger (%s): %w", computerID, err)
	}

	L.Transition = strings.ToLower(strings.TrimSpace(merged["transition"]))
	L.StopAt = stopAt
	L.WakeAt = wakeAt
	L.Tags = merged
	if txBilledEnd != nil {
		txBilledEnd[computerID] = *L
	}
	return nil
}

// stampComputeWakeTx records the earliest qualifying post-stop wake timestamp
// in L.tags["wake_at"]. Idempotent and safe under out-of-order delivery.
func stampComputeWakeTx(
	tx *gorm.DB,
	acct, computerID string,
	L *computeCursorPoint,
	wakeAt time.Time,
	txBilledEnd map[string]computeCursorPoint,
) error {
	if L == nil || L.Transition != "stop" || !computeWakeQualifies(L, time.Time{}, wakeAt) {
		return nil
	}
	w := wakeAt.UTC().Truncate(time.Microsecond)
	if !L.WakeAt.IsZero() && !w.Before(L.WakeAt) {
		return nil
	}
	return retagComputeLedgerTx(tx, acct, computerID, L, "stop", L.StopAt, w, txBilledEnd)
}

// closeComputeSessionTx closes an active compute session at stopAt, writing
// the final [Cursor, stopAt) stop row (minimum 1s when stopAt > Cursor) with
// tags {transition:"stop", stop_at:stopAt}, or retagging the latest row L when
// zero billable tail remains.
func (ing *Ingestor) closeComputeSessionTx(
	ctx context.Context,
	tx *gorm.DB,
	acct string,
	now time.Time,
	comp computers.Computer,
	env gen.EventEnvelope,
	ev computerStatePayload,
	sess computeSession,
	stopAt time.Time,
	txBilledEnd map[string]computeCursorPoint,
	post *usagePostCommit,
) error {
	stopAt = stopAt.UTC().Truncate(time.Microsecond)
	end := parseOptionalTime(ev.WindowEnd, stopAt).UTC()

	if !sess.Cursor.IsZero() && end.After(sess.Cursor) {
		dur := end.Sub(sess.Cursor)
		secs := int64(dur / time.Second)
		if secs == 0 {
			secs = 1
		}
		if rec, ok := buildComputeUsageRecord(acct, comp, sess.Cursor, secs, env, ev, "stop", stopAt); ok {
			return ing.recordUsageItemTx(ctx, tx, acct, now, pendingUsageRecord{Record: rec}, txBilledEnd, post)
		}
		return nil
	}

	if sess.L != nil {
		// Never clobber an open window or a newer wake with a stale stop.
		if sess.Open && stopAt.Before(sess.L.At) {
			return nil
		}
		if !sess.Open && !sess.Cursor.IsZero() && stopAt.Before(sess.Cursor) {
			return nil
		}
		if !sess.Open && !sess.L.WakeAt.IsZero() && stopAt.Before(sess.L.WakeAt) {
			return nil
		}
		newStopAt := stopAt
		if !sess.L.StopAt.IsZero() && sess.L.StopAt.After(newStopAt) {
			newStopAt = sess.L.StopAt
		}
		if !sess.Open && sess.L.WakeAt.IsZero() && !sess.L.StopAt.IsZero() && !newStopAt.After(sess.L.StopAt) {
			return nil
		}
		return retagComputeLedgerTx(tx, acct, comp.ID, sess.L, "stop", newStopAt, time.Time{}, txBilledEnd)
	}
	return nil
}

// resolveComputeSessionTx resolves the single SQL-durable compute billing
// session state from usage_ledger (L) and bounded device_events scans.
func (ing *Ingestor) resolveComputeSessionTx(
	ctx context.Context,
	tx *gorm.DB,
	acct, computerID string,
	comp *computers.Computer,
	now time.Time,
	txBilledEnd map[string]computeCursorPoint,
	excludeDeviceID string,
	excludeSeq int64,
) (computeSession, error) {
	L, err := loadLatestComputeLedgerRowTx(tx, acct, computerID, txBilledEnd)
	if err != nil {
		return computeSession{}, err
	}

	var lowerNil time.Time
	if comp != nil && !comp.CreatedAt.IsZero() {
		lowerNil = comp.CreatedAt.UTC().Add(-lifecycleClockSkewSlack)
	}

	// Recreated computer ID: treat prior rows ending before comp.CreatedAt as
	// belonging to an earlier incarnation.
	if L != nil && comp != nil && !comp.CreatedAt.IsZero() && comp.CreatedAt.UTC().After(L.End) {
		L = nil
		lowerNil = comp.CreatedAt.UTC()
	}

	// Open session: L != nil && L.Transition != "stop".
	if L != nil && L.Transition != "stop" {
		ref := L.At
		if !now.IsZero() && now.UTC().Before(ref) {
			ref = now.UTC()
		}
		recvLower := ref.Add(-lifecycleClockSkewSlack)
		scan, scanErr := scanComputeReportsTx(tx, acct, computerID, recvLower, excludeDeviceID, excludeSeq)
		if scanErr != nil {
			return computeSession{}, scanErr
		}
		switch {
		case scan.anchorKind == "start" && !scan.anchorAt.Before(L.End):
			// Missed stop: close L at L.End and stamp wake_at at the explicit start.
			if err := retagComputeLedgerTx(tx, acct, computerID, L, "stop", L.End, scan.anchorAt, txBilledEnd); err != nil {
				return computeSession{}, err
			}
			return computeSession{L: L, Open: false, Cursor: scan.anchorAt}, nil
		case scan.anchorKind == "stop" && !scan.anchorAt.Before(L.End):
			// Unprojected stop report: retag L closed and fall through to closed resolution.
			if err := retagComputeLedgerTx(tx, acct, computerID, L, "stop", scan.anchorAt, time.Time{}, txBilledEnd); err != nil {
				return computeSession{}, err
			}
		default:
			// Continuously open session: cursor is L.End; never consult last_active_at.
			return computeSession{L: L, Open: true, Cursor: L.End}, nil
		}
	}

	// Closed session: L == nil || L.Transition == "stop".
	var anchor time.Time
	if L != nil && !L.WakeAt.IsZero() {
		anchor = L.WakeAt
	} else {
		var recvLower time.Time
		if L != nil {
			ref := L.StopAt
			if ref.IsZero() {
				ref = L.End
			}
			if !now.IsZero() && now.UTC().Before(ref) {
				ref = now.UTC()
			}
			recvLower = ref.Add(-lifecycleClockSkewSlack)
		} else if comp != nil && !comp.CreatedAt.IsZero() {
			ref := comp.CreatedAt.UTC()
			if !now.IsZero() && now.UTC().Before(ref) {
				ref = now.UTC()
			}
			recvLower = ref.Add(-lifecycleClockSkewSlack)
		}

		scan, scanErr := scanComputeReportsTx(tx, acct, computerID, recvLower, excludeDeviceID, excludeSeq)
		if scanErr != nil {
			return computeSession{}, scanErr
		}

		var devCand time.Time
		if scan.foundAnchor || scan.complete {
			devCand = selectClosedDevCandidate(scan.matched, L, lowerNil)
		}

		var dbCand time.Time
		if comp != nil {
			if comp.LastActiveAt != nil && !comp.LastActiveAt.IsZero() {
				dbCand = comp.LastActiveAt.UTC()
			} else if L == nil && strings.EqualFold(strings.TrimSpace(comp.State), "running") && !comp.CreatedAt.IsZero() {
				dbCand = comp.CreatedAt.UTC()
			}
		}

		for _, c := range []time.Time{devCand, dbCand} {
			if computeWakeQualifies(L, lowerNil, c) && (anchor.IsZero() || c.Before(anchor)) {
				anchor = c
			}
		}
	}

	if anchor.IsZero() {
		ing.logOutcome(ctx, acct, "", "", "compute_unanchored")
		return computeSession{L: L, Open: false, Cursor: time.Time{}}, nil
	}

	cursor := anchor
	if L != nil && L.End.After(cursor) {
		cursor = L.End
	}
	return computeSession{L: L, Open: false, Cursor: cursor}, nil
}

type computeReportItem struct {
	evAt       time.Time
	receivedAt time.Time
	deviceID   string
	seq        int64
	state      string
	prev       string
}

type computeReportScan struct {
	foundAnchor bool
	anchorKind  string // "start" or "stop"
	anchorAt    time.Time
	matched     []computeReportItem
	complete    bool
}

// selectClosedDevCandidate chooses the qualifying post-stop device-reported
// running cursor from ascending-sorted computer.state events without allowing
// pre-stop events inside the 5-minute clock-skew window to shadow later valid
// running reports.
func selectClosedDevCandidate(matched []computeReportItem, L *computeCursorPoint, lowerNil time.Time) time.Time {
	if len(matched) == 0 {
		return time.Time{}
	}
	latestStopIdx := -1
	for i, item := range matched {
		if isComputeStopState(item.state) {
			latestStopIdx = i
		}
	}
	startIdx := 0
	var stopFloor time.Time
	if latestStopIdx >= 0 {
		startIdx = latestStopIdx + 1
		stopFloor = matched[latestStopIdx].evAt
	}

	var latestExplicitStart time.Time
	var earliestRunning time.Time
	for i := startIdx; i < len(matched); i++ {
		item := matched[i]
		if item.state != "running" {
			continue
		}
		if !stopFloor.IsZero() && item.evAt.Before(stopFloor) {
			continue
		}
		if !computeWakeQualifies(L, lowerNil, item.evAt) {
			continue
		}
		if item.prev != "" && item.prev != "running" {
			latestExplicitStart = item.evAt
		}
		if earliestRunning.IsZero() {
			earliestRunning = item.evAt
		}
	}
	if !latestExplicitStart.IsZero() {
		return latestExplicitStart
	}
	return earliestRunning
}

// scanComputeReportsTx performs a bounded descending scan of computer.state
// device_events for computerID, stopping immediately after the page containing
// a definitive anchor (non-running report or explicit transition into running)
// or after maxLifecycleScanPages pages.
func scanComputeReportsTx(
	tx *gorm.DB,
	acct, computerID string,
	recvLower time.Time,
	excludeDeviceID string,
	excludeSeq int64,
) (computeReportScan, error) {
	var (
		hasCursor   bool
		lastRecvAt  time.Time
		lastDevID   string
		lastSeq     int64
		matched     []computeReportItem
		compIDBytes = []byte(computerID)
		foundAnchor bool
		complete    bool
	)

	for page := 0; page < maxLifecycleScanPages; page++ {
		q := tx.Table("device_events").
			Select("device_id, seq, payload, received_at").
			Where("account_id = ? AND type = ?", acct, string(gen.EventTypeComputerState))
		if !recvLower.IsZero() {
			q = q.Where("received_at >= ?", recvLower)
		}
		if hasCursor {
			q = q.Where(
				"(received_at < ? OR (received_at = ? AND (device_id < ? OR (device_id = ? AND seq < ?))))",
				lastRecvAt, lastRecvAt, lastDevID, lastDevID, lastSeq,
			)
		}
		var rows []devices.DeviceEvent
		if err := q.Order("received_at DESC, device_id DESC, seq DESC").Limit(lifecycleScanPageSize).Find(&rows).Error; err != nil {
			return computeReportScan{}, fmt.Errorf("scan computer.state reports for %s: %w", computerID, err)
		}
		if len(rows) == 0 {
			complete = true
			break
		}

		for _, r := range rows {
			devID := trimChar26(r.DeviceID)
			if excludeDeviceID != "" && devID == excludeDeviceID && r.Seq == excludeSeq {
				continue
			}
			if !bytes.Contains(r.Payload, compIDBytes) {
				continue
			}
			var env gen.EventEnvelope
			if json.Unmarshal(r.Payload, &env) != nil {
				continue
			}
			var ev computerStatePayload
			if len(env.Data) == 0 || json.Unmarshal(env.Data, &ev) != nil {
				continue
			}
			if strings.TrimSpace(ev.ComputerID) != computerID {
				continue
			}
			evAt := env.At.UTC().Truncate(time.Microsecond)
			if evAt.IsZero() {
				evAt = r.ReceivedAt.UTC().Truncate(time.Microsecond)
			}
			st := strings.ToLower(strings.TrimSpace(ev.State))
			prev := strings.ToLower(strings.TrimSpace(ev.PreviousState))
			if isComputeStopState(st) {
				foundAnchor = true
			} else if st == "running" {
				if prev != "" && prev != "running" {
					foundAnchor = true
				}
			} else {
				continue
			}
			matched = append(matched, computeReportItem{
				evAt:       evAt,
				receivedAt: r.ReceivedAt.UTC(),
				deviceID:   devID,
				seq:        r.Seq,
				state:      st,
				prev:       prev,
			})
		}

		if len(rows) < lifecycleScanPageSize {
			complete = true
			break
		}
		if foundAnchor {
			break
		}
		tail := rows[len(rows)-1]
		hasCursor = true
		lastRecvAt = tail.ReceivedAt
		lastDevID = tail.DeviceID
		lastSeq = tail.Seq
	}

	if len(matched) == 0 {
		return computeReportScan{complete: complete}, nil
	}

	sort.Slice(matched, func(i, j int) bool {
		if !matched[i].evAt.Equal(matched[j].evAt) {
			return matched[i].evAt.Before(matched[j].evAt)
		}
		if !matched[i].receivedAt.Equal(matched[j].receivedAt) {
			return matched[i].receivedAt.Before(matched[j].receivedAt)
		}
		if matched[i].deviceID != matched[j].deviceID {
			return matched[i].deviceID < matched[j].deviceID
		}
		return matched[i].seq < matched[j].seq
	})

	anchorIdx := -1
	var anchorKind string
	var anchorAt time.Time
	for i, item := range matched {
		if isComputeStopState(item.state) {
			anchorIdx = i
			anchorKind = "stop"
			anchorAt = item.evAt
		} else if item.state == "running" && item.prev != "" && item.prev != "running" {
			anchorIdx = i
			anchorKind = "start"
			anchorAt = item.evAt
		}
	}

	return computeReportScan{
		foundAnchor: anchorIdx >= 0,
		anchorKind:  anchorKind,
		anchorAt:    anchorAt,
		matched:     matched,
		complete:    complete,
	}, nil
}

// classifyComputerHosting mirrors entitlements.IsLocalDockerComputer and
// entitlements.IsOwnProviderComputer so own-provider / BYOK Fly and E2B
// companions are NEVER billed as hugo_cloud.
func classifyComputerHosting(comp computers.Computer) (ports.HostedBy, string, bool) {
	rawProv := strings.ToLower(strings.TrimSpace(comp.Provider))
	normProv := entitlements.NormalizeProvider(comp.Provider)

	if entitlements.IsLocalDockerComputer(comp) ||
		normProv == "docker" || normProv == "local" || normProv == "local_docker" ||
		rawProv == "local_docker" {
		return ports.HostedByLocal, "docker", true
	}

	if entitlements.IsOwnProviderComputer(comp) {
		if normProv == "" {
			normProv = rawProv
		}
		if normProv == "" {
			return "", "", false
		}
		return ports.HostedByBYOK, normProv, true
	}

	switch normProv {
	case "fly", "e2b":
		return ports.HostedByHugoCloud, normProv, true
	default:
		return "", "", false
	}
}

func buildComputeUsageRecord(
	acct string,
	comp computers.Computer,
	windowStart time.Time,
	seconds int64,
	env gen.EventEnvelope,
	ev computerStatePayload,
	transition string,
	stopAt time.Time,
) (ports.UsageRecord, bool) {
	if seconds <= 0 {
		return ports.UsageRecord{}, false
	}
	hostedBy, prov, ok := classifyComputerHosting(comp)
	if !ok {
		return ports.UsageRecord{}, false
	}

	size := strings.ToLower(strings.TrimSpace(comp.Size))
	if size == "" {
		size = defaultComputeSize(prov)
	}
	sku := fmt.Sprintf("compute:%s:%s", prov, size)
	botID := firstNonEmpty(ev.BotID, env.BotID)
	runID := firstNonEmpty(ev.RunID, env.RunID)
	rootRunID := firstNonEmpty(ev.RootRunID, runID)

	var tags map[string]string
	if transition != "" || !stopAt.IsZero() {
		tags = make(map[string]string, 2)
		if transition != "" {
			tags["transition"] = transition
		}
		if !stopAt.IsZero() {
			tags["stop_at"] = stopAt.UTC().Truncate(time.Microsecond).Format(time.RFC3339Nano)
		}
	}

	return ports.UsageRecord{
		AccountID:      acct,
		IdempotencyKey: meter.ComputeIdempotencyKey(comp.ID, windowStart),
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
		ComputerID:     comp.ID,
		BotID:          botID,
		RunID:          runID,
		RootRunID:      rootRunID,
		Outcome:        ports.UsageOutcomeOK,
		Tags:           tags,
	}, true
}
