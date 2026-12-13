package ingest

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"strings"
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
	accountSweepPageSize    = 500
	lifecycleScanPageSize   = 100
	maxLifecycleScanPages   = 10
	lifecycleClockSkewSlack = 5 * time.Minute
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
		cursor, cErr := resolveComputeBillingCursorTx(tx, acct, computerID, existingPtr, hb, now, txBilledEnd, env.DeviceID, env.Seq)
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
		txBilledEnd := make(map[string]computeCursorPoint, len(rows))
		for i := range rows {
			comp := rows[i]
			cursor, cErr := resolveComputeBillingCursorTx(tx, acct, comp.ID, &comp, hb, now, txBilledEnd, "", 0)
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

// RunComputeHeartbeatLoop runs periodic multi-account compute heartbeat
// metering on the configured ComputeHeartbeat interval until ctx is canceled.
// Registered as an app.RoleRunner in WireApp on Postgres-backed roles.
func (ing *Ingestor) RunComputeHeartbeatLoop(ctx context.Context) error {
	if ctx == nil {
		ctx = context.Background()
	}
	hb := ing.computeHeartbeat
	if hb <= 0 {
		hb = DefaultComputeHeartbeat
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
//   - Never bridge across stopped intervals, whether the stop/wake occurred via
//     device_events (including zero-second or clock-skewed stops and wakes with
//     heartbeat=true), usage_ledger stop rows, or DB-only lifecycle.Manager
//     sleep/wake transitions where computers.last_active_at advances by >= hb.
//   - Preserve in-session Wake() bumps (< hb past latestBilled.End) so live
//     running companions never drop unbilled runtime.
func resolveComputeBillingCursorTx(
	tx *gorm.DB,
	acct, computerID string,
	comp *computers.Computer,
	hb time.Duration,
	now time.Time,
	txBilledEnd map[string]computeCursorPoint,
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

	lifecycleKind, lifecycleAt, err := findLatestComputerLifecycleEventTx(
		tx, acct, computerID, lowerBound, excludeDeviceID, excludeSeq,
	)
	if err != nil {
		return time.Time{}, err
	}

	var compActive time.Time
	compRunning := false
	if comp != nil {
		compRunning = strings.EqualFold(strings.TrimSpace(comp.State), "running")
		if comp.LastActiveAt != nil && !comp.LastActiveAt.IsZero() {
			compActive = comp.LastActiveAt.UTC()
		} else if !comp.CreatedAt.IsZero() {
			compActive = comp.CreatedAt.UTC()
		}
	}

	// boundByCompActive advances the cursor to compActive when a companion's
	// last_active_at jumped at least one heartbeat interval past base, which
	// indicates a DB-only lifecycle.Manager stop+wake without device_events or
	// a usage_ledger "stop" row, while preserving mid-interval Wake() touches.
	boundByCompActive := func(base time.Time) time.Time {
		if !compActive.IsZero() && !compActive.Before(base.Add(hb)) {
			return compActive
		}
		return base
	}

	// postStopWakeCursor resolves a wake cursor after a recorded stop at stopAt.
	postStopWakeCursor := func(stopAt time.Time) time.Time {
		if !compActive.IsZero() && !compActive.Before(stopAt) && (compRunning || compActive.After(stopAt)) {
			if !latestBilled.End.IsZero() && latestBilled.End.After(compActive) {
				return latestBilled.End
			}
			return compActive
		}
		return time.Time{}
	}

	switch lifecycleKind {
	case "start":
		if !latestBilled.End.IsZero() && latestBilled.End.After(lifecycleAt) {
			if latestBilled.Transition == "stop" {
				return postStopWakeCursor(latestBilled.End), nil
			}
			return boundByCompActive(latestBilled.End), nil
		}
		return boundByCompActive(lifecycleAt), nil

	case "stop":
		// Only treat latestBilled as belonging to a post-stop session when its
		// window START (At) is at or after lifecycleAt. Pre-stop windows whose
		// End extends past a clock-skewed stop must never defeat the stop.
		if !latestBilled.At.IsZero() && !latestBilled.At.Before(lifecycleAt) {
			if latestBilled.Transition == "stop" {
				return postStopWakeCursor(latestBilled.End), nil
			}
			return boundByCompActive(latestBilled.End), nil
		}
		return postStopWakeCursor(lifecycleAt), nil

	default:
		if latestBilled.End.IsZero() {
			return compActive, nil
		}
		if latestBilled.Transition == "stop" {
			return postStopWakeCursor(latestBilled.End), nil
		}
		return boundByCompActive(latestBilled.End), nil
	}
}

func findLatestComputerLifecycleEventTx(
	tx *gorm.DB,
	acct, computerID string,
	receivedSince time.Time,
	excludeDeviceID string,
	excludeSeq int64,
) (kind string, at time.Time, err error) {
	var (
		hasCursor   bool
		lastRecvAt  time.Time
		lastDevID   string
		lastSeq     int64
		bestKind    string
		bestAt      time.Time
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
			return "", time.Time{}, fmt.Errorf("lookup computer.state lifecycle events for %s: %w", computerID, err)
		}
		if len(rows) == 0 {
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
			evAt := env.At.UTC()
			if evAt.IsZero() {
				evAt = r.ReceivedAt.UTC()
			}
			st := strings.ToLower(strings.TrimSpace(ev.State))
			prev := strings.ToLower(strings.TrimSpace(ev.PreviousState))
			var candKind string
			switch st {
			case "paused", "stopped", "gone":
				candKind = "stop"
			case "running":
				// Honor transitions from non-running states as start/wake even
				// when heartbeat: true is set; skip only running->running or
				// unset-previous-state heartbeats.
				if prev == "running" || (prev == "" && ev.Heartbeat) {
					continue
				}
				candKind = "start"
			default:
				continue
			}
			if bestKind == "" || evAt.After(bestAt) {
				bestKind = candKind
				bestAt = evAt
			}
		}
		// Rows are ordered descending by (received_at, device_id, seq); stop
		// paging immediately once the latest matching lifecycle event for
		// computerID has been found on this page.
		if bestKind != "" || len(rows) < lifecycleScanPageSize {
			break
		}
		tail := rows[len(rows)-1]
		hasCursor = true
		lastRecvAt = tail.ReceivedAt
		lastDevID = tail.DeviceID
		lastSeq = tail.Seq
	}
	return bestKind, bestAt, nil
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
