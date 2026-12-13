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
	At         time.Time
	End        time.Time
	Transition string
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

// projectComputerStateTx updates computers.state and atomically records
// idempotent compute runtime usage inside the active SQL transaction on
// running heartbeats and running -> paused|stopped|gone transitions.
//
// Invariants:
//  1. Preserve ev.PreviousState when non-empty instead of clobbering it with
//     existing.State (which lifecycle.Manager may already have transitioned).
//  2. Require prevState == "running" before isHeartbeat bills elapsed time so
//     waking from "stopped"/"paused" never bills the stopped interval.
//  3. Track the compute billing cursor separately via usage_ledger + lifecycle
//     device_events; NEVER mutate computers.last_active_at on heartbeats or
//     stops so lifecycle.Manager.EvaluateIdle's 15m idle timeout is preserved.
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

	prevState := strings.ToLower(strings.TrimSpace(ev.PreviousState))
	if prevState == "" && found {
		prevState = strings.ToLower(strings.TrimSpace(existing.State))
	}
	if prevState == "" && !found && (newState == "running" || newState == "paused" || newState == "stopped" || newState == "gone") {
		if lcKind, _, _, _, lcErr := findLatestComputerLifecycleEventTx(
			tx, acct, computerID, time.Time{}, time.Time{}, env.DeviceID, env.Seq,
		); lcErr == nil && lcKind == "start" {
			prevState = "running"
		}
	}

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

	isTerminalStop := (newState == "paused" || newState == "stopped" || newState == "gone") && prevState == "running"
	isHeartbeat := newState == "running" && prevState == "running"
	isWake := newState == "running" && prevState != "running"

	hb := ing.computeHeartbeat
	if hb <= 0 {
		hb = DefaultComputeHeartbeat
	}

	if isTerminalStop || isHeartbeat {
		var existingPtr *computers.Computer
		if found {
			existingPtr = &existing
		}
		obsStopAt, obsWakeAt := ing.getObservedLifecycle(acct, computerID)
		cursor, cErr := resolveComputeBillingCursorTx(tx, acct, computerID, existingPtr, hb, now, txBilledEnd, obsStopAt, obsWakeAt, env.DeviceID, env.Seq)
		if cErr != nil {
			return cErr
		}
		if isTerminalStop {
			winStart, _, secs := resolveComputeWindow(ev, cursor, at, true)
			if secs > 0 {
				if rec, ok := buildComputeUsageRecord(acct, compView, winStart, secs, env, ev, "stop"); ok {
					if err := ing.recordUsageItemTx(ctx, tx, acct, now, pendingUsageRecord{Record: rec}, txBilledEnd, post); err != nil {
						return err
					}
				}
			} else if txBilledEnd != nil {
				// Record an intra-tx zero-second stop boundary so subsequent
				// events in the same batch never bridge across this stop even
				// when it lands on a heartbeat boundary or slightly before
				// latestBilled.End due to clock skew.
				prev := txBilledEnd[computerID]
				stopEnd := at
				if cursor.After(stopEnd) {
					stopEnd = cursor
				}
				if prev.End.After(stopEnd) {
					stopEnd = prev.End
				}
				txBilledEnd[computerID] = computeCursorPoint{
					At:         at,
					End:        stopEnd,
					Transition: "stop",
				}
			}
		} else if strings.TrimSpace(ev.WindowStart) != "" || ev.Seconds > 0 {
			// Explicit window/seconds heartbeat: bill whole elapsed seconds
			// without rounding sub-second intervals up past at.
			winStart, _, secs := resolveComputeWindow(ev, cursor, at, false)
			if secs > 0 {
				if rec, ok := buildComputeUsageRecord(acct, compView, winStart, secs, env, ev, "heartbeat"); ok {
					if err := ing.recordUsageItemTx(ctx, tx, acct, now, pendingUsageRecord{Record: rec}, txBilledEnd, post); err != nil {
						return err
					}
				}
			}
		} else if !cursor.IsZero() {
			// Implicit running -> running heartbeat: slice strictly into
			// complete ComputeHeartbeat intervals matching MeterRunningComputers
			// so sub-interval events leave remainder unbilled until the next
			// full heartbeat or terminal stop and never collide on RFC3339 keys.
			end := parseOptionalTime(ev.WindowEnd, at).UTC()
			cur := cursor.UTC()
			hbSecs := int64(hb / time.Second)
			if hbSecs <= 0 {
				hbSecs = 1
			}
			step := time.Duration(hbSecs) * time.Second
			for !cur.Add(step).After(end) {
				if rec, ok := buildComputeUsageRecord(acct, compView, cur, hbSecs, env, ev, "heartbeat"); ok {
					if err := ing.recordUsageItemTx(ctx, tx, acct, now, pendingUsageRecord{Record: rec}, txBilledEnd, post); err != nil {
						return err
					}
				}
				cur = cur.Add(step)
			}
		}
	}

	if found {
		updates := map[string]any{
			"state": newState,
		}
		if isWake && (existing.LastActiveAt == nil || existing.LastActiveAt.UTC().Before(at)) {
			updates["last_active_at"] = at
		}
		return tx.Model(&computers.Computer{}).
			Where("id = ? AND account_id = ?", computerID, acct).
			Updates(updates).Error
	}
	return nil
}

// MeterRunningComputers scans currently running computers for the account in
// ctx and atomically records idempotent compute usage windows in
// BILLING_COMPUTE_HEARTBEAT_SEC increments without mutating
// computers.last_active_at.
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

	emitted := 0
	var post usagePostCommit
	var nonRunningIDs []string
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
		// Observe currently non-running companions so DB-only stop -> wake
		// transitions by lifecycle.Manager are detected across sweeps without
		// falsely advancing cursors on computers.last_active_at touches while
		// a computer stays continuously running.
		if err := tx.Table("computers").
			Select("id").
			Where("account_id = ? AND state <> ?", acct, "running").
			Pluck("id", &nonRunningIDs).Error; err != nil {
			return err
		}
		txBilledEnd := make(map[string]computeCursorPoint, len(rows))
		for i := range rows {
			comp := rows[i]
			obsStopAt, obsWakeAt := ing.getObservedLifecycle(acct, comp.ID)
			cursor, cErr := resolveComputeBillingCursorTx(tx, acct, comp.ID, &comp, hb, now, txBilledEnd, obsStopAt, obsWakeAt, "", 0)
			if cErr != nil {
				return cErr
			}
			hbSecs := int64(hb / time.Second)
			if hbSecs <= 0 {
				hbSecs = 1
			}
			step := time.Duration(hbSecs) * time.Second
			if cursor.IsZero() || cursor.Add(step).After(now) {
				continue
			}
			size := strings.ToLower(strings.TrimSpace(comp.Size))
			if size == "" {
				size = defaultComputeSize(entitlements.NormalizeProvider(comp.Provider))
			}
			comp.Size = size
			for !cursor.Add(step).After(now) {
				if rec, ok := buildComputeUsageRecord(acct, comp, cursor, hbSecs, gen.EventEnvelope{At: cursor.Add(step)}, computerStatePayload{}, "heartbeat"); ok {
					if err := ing.recordUsageItemTx(ctx, tx, acct, now, pendingUsageRecord{Record: rec}, txBilledEnd, &post); err != nil {
						return err
					}
					emitted++
				}
				cursor = cursor.Add(step)
			}
		}
		return nil
	})
	if txErr != nil {
		return 0, txErr
	}

	for _, rawID := range nonRunningIDs {
		ing.recordObservedStop(acct, trimChar26(rawID), now)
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

// ObserveComputerStateEvent records a computer.state stop or wake transition
// (for example published on ports.Bus by lifecycle.Manager) so DB-only
// stop -> wake intervals are bounded accurately without advancing billing
// cursors on computers.last_active_at updates while continuously running.
func (ing *Ingestor) ObserveComputerStateEvent(env gen.EventEnvelope) {
	if len(env.Data) == 0 {
		return
	}
	var ev computerStatePayload
	if json.Unmarshal(env.Data, &ev) != nil {
		return
	}
	acct := trimChar26(env.AccountID)
	compID := strings.TrimSpace(ev.ComputerID)
	if acct == "" || compID == "" {
		return
	}
	evAt := env.At.UTC()
	if evAt.IsZero() {
		evAt = ing.clock.Now().UTC()
	}
	st := strings.ToLower(strings.TrimSpace(ev.State))
	prev := strings.ToLower(strings.TrimSpace(ev.PreviousState))
	switch st {
	case "paused", "stopped", "gone", "sleeping":
		ing.recordObservedStop(acct, compID, evAt)
	case "running":
		if prev != "" && prev != "running" {
			ing.recordObservedWake(acct, compID, evAt)
		}
	}
}

func (ing *Ingestor) recordObservedStop(acct, compID string, at time.Time) {
	if acct == "" || compID == "" || at.IsZero() {
		return
	}
	at = at.UTC()
	key := acct + "\x00" + compID
	ing.compObsMu.Lock()
	defer ing.compObsMu.Unlock()
	if ing.observedStops == nil {
		ing.observedStops = make(map[string]time.Time)
	}
	if prev, ok := ing.observedStops[key]; !ok || at.After(prev) {
		ing.observedStops[key] = at
	}
	if wake, ok := ing.observedWakes[key]; ok && !wake.After(at) {
		delete(ing.observedWakes, key)
	}
}

func (ing *Ingestor) recordObservedWake(acct, compID string, at time.Time) {
	if acct == "" || compID == "" || at.IsZero() {
		return
	}
	at = at.UTC()
	key := acct + "\x00" + compID
	ing.compObsMu.Lock()
	defer ing.compObsMu.Unlock()
	if ing.observedWakes == nil {
		ing.observedWakes = make(map[string]time.Time)
	}
	if prev, ok := ing.observedWakes[key]; !ok || at.After(prev) {
		ing.observedWakes[key] = at
	}
}

func (ing *Ingestor) getObservedLifecycle(acct, compID string) (stopAt, wakeAt time.Time) {
	if acct == "" || compID == "" {
		return time.Time{}, time.Time{}
	}
	key := acct + "\x00" + compID
	ing.compObsMu.Lock()
	defer ing.compObsMu.Unlock()
	return ing.observedStops[key], ing.observedWakes[key]
}

func (ing *Ingestor) clearObservedStopIfBilled(acct, compID string, billedAt time.Time) {
	if acct == "" || compID == "" || billedAt.IsZero() {
		return
	}
	billedAt = billedAt.UTC()
	key := acct + "\x00" + compID
	ing.compObsMu.Lock()
	defer ing.compObsMu.Unlock()
	if stopAt, ok := ing.observedStops[key]; ok && !billedAt.Before(stopAt.Add(-postStopClockSkewTolerance)) {
		delete(ing.observedStops, key)
	}
	if wakeAt, ok := ing.observedWakes[key]; ok && !billedAt.Before(wakeAt.Add(-postStopClockSkewTolerance)) {
		delete(ing.observedWakes, key)
	}
}

// RunComputeHeartbeatLoop runs periodic multi-account compute heartbeat
// metering on the configured ComputeHeartbeat interval until ctx is canceled.
// When ports.Bus is configured, it also observes computer.state lifecycle
// events published by lifecycle.Manager.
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
						if json.Unmarshal(msg.Payload, &env) == nil {
							ing.ObserveComputerStateEvent(env)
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

// resolveComputeBillingCursorTx determines the start timestamp of the next
// unbilled compute interval without mutating computers.last_active_at.
//
// Invariants:
//   - Never advance the billing cursor forward using computers.last_active_at
//     while a computer stayed continuously running (lifecycle.Manager.BeginRun,
//     ViewerOpened, and Wake update last_active_at even when already running).
//     Only bound forward across a true stop/sleep -> wake transition (via
//     device_events, usage_ledger stop rows, or observed non-running/bus state)
//     or when comp.CreatedAt is strictly after base.
//   - Compare post-stop wake detection against actual stop timestamps (with
//     small clock-skew / sub-second rounding tolerance) and clamp the returned
//     billing start cursor to max(wakeAt, latestBilled.End) so already-billed
//     seconds are never double-billed and post-wake sessions are never zeroed.
//   - Classify bare state="running" events with empty previous_state as a start
//     only when they are the first running event following a non-running state.
func resolveComputeBillingCursorTx(
	tx *gorm.DB,
	acct, computerID string,
	comp *computers.Computer,
	hb time.Duration,
	now time.Time,
	txBilledEnd map[string]computeCursorPoint,
	obsStopAt, obsWakeAt time.Time,
	excludeDeviceID string,
	excludeSeq int64,
) (time.Time, error) {
	if hb <= 0 {
		hb = DefaultComputeHeartbeat
	}

	var latestBilled computeCursorPoint

	var lastRow struct {
		At      time.Time `gorm:"column:at"`
		Seconds *int64    `gorm:"column:seconds"`
		Tags    string    `gorm:"column:tags"`
	}
	err := tx.Table("usage_ledger").
		Select("at, seconds, tags").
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
		start := lastRow.At.UTC()
		end := start.Add(time.Duration(secs) * time.Second)
		tags := unmarshalUsageTags(lastRow.Tags)
		latestBilled = computeCursorPoint{
			At:         start,
			End:        end,
			Transition: strings.ToLower(strings.TrimSpace(tags["transition"])),
		}
	} else if !errors.Is(err, gorm.ErrRecordNotFound) {
		if !isMissingTableErr(err) {
			return time.Time{}, fmt.Errorf("lookup latest compute usage for %s: %w", computerID, err)
		}
	}

	if pt, ok := txBilledEnd[computerID]; ok && !pt.End.IsZero() && !pt.End.Before(latestBilled.End) {
		latestBilled = pt
	}

	// Compute a tight SQL lower bound on device_events.received_at while
	// allowing clock skew around the latest billed window (and handling fixed
	// test clocks where now < latestBilled.At).
	var lowerBound time.Time
	if !latestBilled.At.IsZero() {
		ref := latestBilled.At
		if !now.IsZero() && now.Before(ref) {
			ref = now.UTC()
		}
		lowerBound = ref.Add(-lifecycleClockSkewSlack)
	} else if comp != nil && !comp.CreatedAt.IsZero() {
		ref := comp.CreatedAt.UTC()
		if !now.IsZero() && now.Before(ref) {
			ref = now.UTC()
		}
		lowerBound = ref.Add(-lifecycleClockSkewSlack)
	}

	var priorStoppedAt time.Time
	if !latestBilled.At.IsZero() && latestBilled.Transition == "stop" {
		priorStoppedAt = latestBilled.At
	}
	if !obsStopAt.IsZero() && (priorStoppedAt.IsZero() || obsStopAt.After(priorStoppedAt)) {
		priorStoppedAt = obsStopAt.UTC()
	}

	lifecycleKind, lifecycleAt, lifecyclePriorStopAt, firstBareRunningAt, err := findLatestComputerLifecycleEventTx(
		tx, acct, computerID, lowerBound, priorStoppedAt, excludeDeviceID, excludeSeq,
	)
	if err != nil {
		return time.Time{}, err
	}

	// Merge in-process observed stop/wake transitions (from MeterRunningComputers
	// non-running scans and lifecycle.Manager's ports.Bus computer.state events)
	// when newer than persisted device_events.
	obsStopUTC := obsStopAt.UTC()
	obsWakeUTC := obsWakeAt.UTC()
	if !obsStopUTC.IsZero() && (lifecycleAt.IsZero() || obsStopUTC.After(lifecycleAt)) {
		if !obsWakeUTC.IsZero() && !obsWakeUTC.Before(obsStopUTC) && (lifecycleAt.IsZero() || obsWakeUTC.After(lifecycleAt)) {
			lifecycleKind = "start"
			lifecycleAt = obsWakeUTC
			lifecyclePriorStopAt = obsStopUTC
		} else {
			lifecycleKind = "stop"
			lifecycleAt = obsStopUTC
			lifecyclePriorStopAt = time.Time{}
		}
	} else if !obsWakeUTC.IsZero() && (lifecycleAt.IsZero() || obsWakeUTC.After(lifecycleAt)) {
		priorStop := obsStopUTC
		if lifecycleKind == "stop" && lifecycleAt.After(priorStop) {
			priorStop = lifecycleAt
		}
		if latestBilled.Transition == "stop" && latestBilled.At.After(priorStop) {
			priorStop = latestBilled.At
		}
		lifecycleKind = "start"
		lifecycleAt = obsWakeUTC
		lifecyclePriorStopAt = priorStop
	}

	var (
		compActive    time.Time
		compCreatedAt time.Time
		compRunning   bool
	)
	if comp != nil {
		compRunning = strings.EqualFold(strings.TrimSpace(comp.State), "running")
		if !comp.CreatedAt.IsZero() {
			compCreatedAt = comp.CreatedAt.UTC()
		}
		if comp.LastActiveAt != nil && !comp.LastActiveAt.IsZero() {
			compActive = comp.LastActiveAt.UTC()
		} else if !compCreatedAt.IsZero() {
			compActive = compCreatedAt
		}
	}

	// boundByCreatedAt advances base only when the computer row was created
	// after base (e.g. a recreated computer with the same ID). Never advance
	// base using computers.last_active_at while continuously running.
	boundByCreatedAt := func(base time.Time) time.Time {
		if !compCreatedAt.IsZero() && compCreatedAt.After(base) {
			if !compActive.IsZero() && !compActive.Before(compCreatedAt) {
				return compActive
			}
			return compCreatedAt
		}
		return base
	}

	clampToBilledEnd := func(cursor time.Time) time.Time {
		if !latestBilled.End.IsZero() && latestBilled.End.After(cursor) {
			return latestBilled.End
		}
		return cursor
	}

	// postStopWakeCursor resolves a wake cursor after a recorded stop.
	// It compares wake detection against the actual stop reference (allowing
	// sub-second stop rounding and minor clock skew, supporting explicit start
	// events even when comp == nil, and falling back to compActive when an
	// earlier start event precedes a later ledger stop) and clamps the returned
	// cursor to max(wakeAt, latestBilled.End) so already-billed seconds are
	// never double-billed while post-wake sessions are never zeroed out.
	tryPostStopWake := func(stopRef time.Time, stopFromLedger bool, wakeAt time.Time, isExplicit bool, wakePriorStopAt time.Time) time.Time {
		if wakeAt.IsZero() {
			return time.Time{}
		}
		if isExplicit && !wakePriorStopAt.IsZero() {
			if !stopFromLedger {
				if !wakePriorStopAt.Before(stopRef) {
					return clampToBilledEnd(wakeAt)
				}
			} else {
				if wakePriorStopAt.After(latestBilled.At) ||
					(!wakePriorStopAt.Before(latestBilled.At) && !latestBilled.End.After(latestBilled.At.Add(postStopClockSkewTolerance))) {
					return clampToBilledEnd(wakeAt)
				}
			}
		}

		if stopFromLedger {
			if !isExplicit && !compRunning && !wakeAt.After(latestBilled.End) {
				return time.Time{}
			}
			threshold := latestBilled.End.Add(-postStopClockSkewTolerance)
			if threshold.Before(latestBilled.At) {
				threshold = latestBilled.At
			}
			afterStart := !latestBilled.End.After(latestBilled.At) || wakeAt.After(latestBilled.At)
			if afterStart && !wakeAt.Before(threshold) {
				return clampToBilledEnd(wakeAt)
			}
			return time.Time{}
		}

		if !wakeAt.Before(stopRef) && (isExplicit || compRunning || wakeAt.After(stopRef)) {
			return clampToBilledEnd(wakeAt)
		}
		if (isExplicit || compRunning) && !wakeAt.Before(stopRef.Add(-postStopClockSkewTolerance)) {
			if latestBilled.At.IsZero() || wakeAt.After(latestBilled.At) {
				return clampToBilledEnd(wakeAt)
			}
		}
		return time.Time{}
	}

	postStopWakeCursor := func(stopRef time.Time, stopFromLedger bool, explicitWakeAt time.Time, wakePriorStopAt time.Time) time.Time {
		if cur := tryPostStopWake(stopRef, stopFromLedger, explicitWakeAt, true, wakePriorStopAt); !cur.IsZero() {
			return cur
		}
		return tryPostStopWake(stopRef, stopFromLedger, compActive, false, time.Time{})
	}

	switch lifecycleKind {
	case "start":
		if !latestBilled.End.IsZero() && latestBilled.End.After(lifecycleAt) {
			if latestBilled.Transition == "stop" {
				return postStopWakeCursor(latestBilled.At, true, lifecycleAt, lifecyclePriorStopAt), nil
			}
			return boundByCreatedAt(latestBilled.End), nil
		}
		return boundByCreatedAt(lifecycleAt), nil

	case "stop":
		// Only treat latestBilled as belonging to a post-stop session when its
		// window START (At) is at or after lifecycleAt. Pre-stop windows whose
		// End extends past a clock-skewed stop must never defeat the stop.
		if !latestBilled.At.IsZero() && !latestBilled.At.Before(lifecycleAt) {
			if latestBilled.Transition == "stop" {
				return postStopWakeCursor(latestBilled.At, true, obsWakeUTC, obsStopUTC), nil
			}
			return boundByCreatedAt(latestBilled.End), nil
		}
		return postStopWakeCursor(lifecycleAt, false, obsWakeUTC, obsStopUTC), nil

	default:
		if latestBilled.End.IsZero() {
			if !compActive.IsZero() {
				return compActive, nil
			}
			return firstBareRunningAt, nil
		}
		if latestBilled.Transition == "stop" {
			return postStopWakeCursor(latestBilled.At, true, obsWakeUTC, obsStopUTC), nil
		}
		return boundByCreatedAt(latestBilled.End), nil
	}
}

type computerLifecycleItem struct {
	evAt       time.Time
	receivedAt time.Time
	deviceID   string
	seq        int64
	state      string
	prev       string
	heartbeat  bool
}

func findLatestComputerLifecycleEventTx(
	tx *gorm.DB,
	acct, computerID string,
	receivedSince time.Time,
	priorStoppedAt time.Time,
	excludeDeviceID string,
	excludeSeq int64,
) (kind string, at time.Time, priorStopAt time.Time, firstBareRunningAt time.Time, err error) {
	var (
		hasCursor   bool
		lastRecvAt  time.Time
		lastDevID   string
		lastSeq     int64
		matched     []computerLifecycleItem
		compIDBytes = []byte(computerID)
	)

	for page := 0; page < maxLifecycleScanPages; page++ {
		q := tx.Table("device_events").
			Select("device_id, seq, payload, received_at").
			Where("account_id = ? AND type = ?", acct, string(gen.EventTypeComputerState))
		if !receivedSince.IsZero() {
			q = q.Where("received_at >= ?", receivedSince)
		}
		if hasCursor {
			q = q.Where(
				"(received_at < ? OR (received_at = ? AND (device_id < ? OR (device_id = ? AND seq < ?))))",
				lastRecvAt, lastRecvAt, lastDevID, lastDevID, lastSeq,
			)
		}
		var rows []devices.DeviceEvent
		if err := q.Order("received_at DESC, device_id DESC, seq DESC").Limit(lifecycleScanPageSize).Find(&rows).Error; err != nil {
			return "", time.Time{}, time.Time{}, time.Time{}, fmt.Errorf("lookup computer.state lifecycle events for %s: %w", computerID, err)
		}
		if len(rows) == 0 {
			break
		}
		foundAnchor := false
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
			evAt := env.At.UTC()
			if evAt.IsZero() {
				evAt = r.ReceivedAt.UTC()
			}
			st := strings.ToLower(strings.TrimSpace(ev.State))
			prev := strings.ToLower(strings.TrimSpace(ev.PreviousState))
			switch st {
			case "paused", "stopped", "gone", "sleeping", "creating":
				foundAnchor = true
			case "running":
				if prev != "" && prev != "running" {
					foundAnchor = true
				}
			default:
				continue
			}
			matched = append(matched, computerLifecycleItem{
				evAt:       evAt,
				receivedAt: r.ReceivedAt.UTC(),
				deviceID:   devID,
				seq:        r.Seq,
				state:      st,
				prev:       prev,
				heartbeat:  ev.Heartbeat,
			})
		}
		// Rows are ordered descending by (received_at, device_id, seq); once a
		// definitive anchor (non-running state or explicit transition into
		// running) appears on this page, no older page can affect the latest
		// lifecycle classification.
		if foundAnchor || len(rows) < lifecycleScanPageSize {
			break
		}
		tail := rows[len(rows)-1]
		hasCursor = true
		lastRecvAt = tail.ReceivedAt
		lastDevID = tail.DeviceID
		lastSeq = tail.Seq
	}

	if len(matched) == 0 {
		return "", time.Time{}, time.Time{}, time.Time{}, nil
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

	curState := ""
	appliedPriorStop := false
	var (
		latestStopAt    time.Time
		bestKind        string
		bestAt          time.Time
		bestPriorStopAt time.Time
	)
	for _, item := range matched {
		if !priorStoppedAt.IsZero() && !appliedPriorStop && item.evAt.After(priorStoppedAt) {
			curState = "stopped"
			appliedPriorStop = true
		}
		switch item.state {
		case "paused", "stopped", "gone", "sleeping":
			curState = "stopped"
			latestStopAt = item.evAt
			bestKind = "stop"
			bestAt = item.evAt
			bestPriorStopAt = time.Time{}
		case "creating":
			curState = "creating"
		case "running":
			if item.prev != "" && item.prev != "running" {
				// Explicit transition from a non-running state is always a start
				// (even when heartbeat: true is set).
				curState = "running"
				bestKind = "start"
				bestAt = item.evAt
				bestPriorStopAt = latestStopAt
			} else if item.prev == "" && !item.heartbeat && (curState == "stopped" || curState == "creating") {
				// First bare "running" event after a non-running state (or
				// after a usage_ledger stop row) starts the new session;
				// subsequent bare "running" events while already running do
				// not reset the deferred billing cursor.
				curState = "running"
				bestKind = "start"
				bestAt = item.evAt
				bestPriorStopAt = latestStopAt
			} else {
				if firstBareRunningAt.IsZero() && item.prev == "" && !item.heartbeat && curState == "" {
					firstBareRunningAt = item.evAt
				}
				curState = "running"
			}
		}
	}
	return bestKind, bestAt, bestPriorStopAt, firstBareRunningAt, nil
}

func resolveComputeWindow(ev computerStatePayload, prevCursor, eventAt time.Time, allowSubSecondMin bool) (start, end time.Time, seconds int64) {
	end = parseOptionalTime(ev.WindowEnd, eventAt).UTC()
	if strings.TrimSpace(ev.WindowStart) != "" {
		start = parseOptionalTime(ev.WindowStart, prevCursor).UTC()
	} else if !prevCursor.IsZero() && prevCursor.Before(end) {
		start = prevCursor.UTC()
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
		if seconds == 0 && allowSubSecondMin {
			seconds = 1
		}
	}
	return start, end, seconds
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
	if transition != "" {
		tags = map[string]string{"transition": transition}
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
