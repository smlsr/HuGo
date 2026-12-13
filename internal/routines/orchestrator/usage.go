package orchestrator

import (
	"context"
	"fmt"
	"log/slog"
	"slices"
	"strings"
	"sync"
	"time"

	storeprodcap "github.com/hugo-ai/hugo/internal/store/prodcap"
	"github.com/hugo-ai/hugo/pkg/ports"
)

// CR-012 canonical routine usage metering constants (DOMAIN-FLOWS.md#F29, D-072,
// aligned with CAP-BIL-METER pkg/ports/billing_meter.go and fixtures/data/billing/price_list.json).
const (
	UsageKindRoutine         = string(ports.UsageKindRoutine)
	CallKindResource         = string(ports.CallKindResource)
	UsageProviderHugoCloud   = "hugo-cloud"
	HostedByHugoCloud        = string(ports.HostedByHugoCloud)
	HostedByLocal            = string(ports.HostedByLocal)
	HostedByBYOK             = string(ports.HostedByBYOK)
	HostedByPlatformIncluded = string(ports.HostedByPlatformIncluded)
	RoutineStepSKU           = "routine:dag:step"
	UsageUnitKindExecution   = string(ports.UsageUnitExecution)

	UsageOutcomeOK        = string(ports.UsageOutcomeOK)
	UsageOutcomeError     = string(ports.UsageOutcomeError)
	UsageOutcomeCancelled = string(ports.UsageOutcomeCancelled)

	logEventUsageRecorded = "usage.recorded"
)

// RoutineStepUsageIdempotencyKey builds the canonical CR-012 deduplication key
// (`routine:<fire_id>:<step_key>`) for a routine DAG step execution.
func RoutineStepUsageIdempotencyKey(fireID, stepKey string) string {
	return fmt.Sprintf("routine:%s:%s", strings.TrimSpace(fireID), strings.TrimSpace(stepKey))
}

// StepUsageRecord carries the full CR-012 routine DAG step execution usage
// attribution payload (DOMAIN-FLOWS.md#F29, PORTS.md).
type StepUsageRecord struct {
	AccountID                   string    `json:"account_id"`
	IdempotencyKey              string    `json:"idempotency_key"`
	At                          time.Time `json:"at"`
	Kind                        string    `json:"kind"`
	CallKind                    string    `json:"call_kind"`
	Provider                    string    `json:"provider"`
	SKU                         string    `json:"sku"`
	HostedBy                    string    `json:"hosted_by"`
	BotID                       string    `json:"bot_id,omitempty"`
	RoutineID                   string    `json:"routine_id"`
	RoutineRunID                string    `json:"routine_run_id"`
	FireID                      string    `json:"fire_id"`
	RunID                       string    `json:"run_id,omitempty"`
	StepID                      string    `json:"step_id,omitempty"`
	StepKey                     string    `json:"step_key"`
	StepIndex                   int       `json:"step_index"`
	UnitKind                    string    `json:"unit_kind"`
	Quantity                    int64     `json:"quantity"`
	Seconds                     int64     `json:"seconds"`
	LatencyMS                   int64     `json:"latency_ms"`
	Outcome                     string    `json:"outcome"`
	ProviderCostMicros          int64     `json:"provider_cost_micros"`
	BilledCostMicros            int64     `json:"billed_cost_micros"`
	EstimatedProviderCostMicros int64     `json:"estimated_provider_cost_micros"`
}

// StepUsageReceipt reports the idempotent persistence outcome for a StepUsageRecord.
type StepUsageReceipt struct {
	LedgerID         string          `json:"ledger_id"`
	IdempotencyKey   string          `json:"idempotency_key"`
	Duplicate        bool            `json:"duplicate"`
	BilledCostMicros int64           `json:"billed_cost_micros"`
	Record           StepUsageRecord `json:"record"`
}

// UsageRecorder persists CR-012 idempotent usage rows for cloud and local
// routine DAG step executions. Production callers wire CAP-BIL-METER
// ports.UsageMeter via WithUsageMeter / NewMeterUsageRecorder; tests may also
// use MemoryUsageRecorder or internal/billing/meter/fake.MemoryMeter.
type UsageRecorder interface {
	RecordRoutineStepUsage(ctx context.Context, rec StepUsageRecord) (StepUsageReceipt, error)
}

type usageLogEmitter interface {
	emitsUsageLog() bool
}

// MeterUsageRecorder adapts the shared CAP-BIL-METER ports.UsageMeter
// (implemented by internal/billing/meter.Meter and internal/billing/meter/fake.MemoryMeter)
// to UsageRecorder so deduplication on (account_id, idempotency_key), pricing,
// credit settlement, attribution tags, OTel counters, and usage.recorded logs
// are durably handled by CAP-BIL-METER.
type MeterUsageRecorder struct {
	meter ports.UsageMeter
	clock ports.Clock
}

var (
	_ UsageRecorder   = (*MeterUsageRecorder)(nil)
	_ usageLogEmitter = (*MeterUsageRecorder)(nil)
)

// NewMeterUsageRecorder wraps a CAP-BIL-METER ports.UsageMeter as a durable
// routine step UsageRecorder.
func NewMeterUsageRecorder(meter ports.UsageMeter, clk ports.Clock) (*MeterUsageRecorder, error) {
	if meter == nil {
		return nil, fmt.Errorf("%w: usage meter is required", ports.ErrInvalidInput)
	}
	if clk == nil {
		clk = ports.RealClock{}
	}
	return &MeterUsageRecorder{meter: meter, clock: clk}, nil
}

// emitsUsageLog reports true because CAP-BIL-METER's Meter.Record already emits
// the canonical CR-012 structured slog "usage.recorded" event and OTel counters.
func (r *MeterUsageRecorder) emitsUsageLog() bool { return true }

// RecordRoutineStepUsage translates rec into a canonical ports.UsageRecord and
// persists it durably and idempotently through ports.UsageMeter.Record.
func (r *MeterUsageRecorder) RecordRoutineStepUsage(ctx context.Context, rec StepUsageRecord) (StepUsageReceipt, error) {
	acct, err := ports.RequireAccount(ctx)
	if err != nil {
		return StepUsageReceipt{}, err
	}
	rec, err = normalizeStepUsageRecord(acct, rec, 0, r.clock)
	if err != nil {
		return StepUsageReceipt{}, err
	}

	stepIdx := rec.StepIndex
	tags := make(map[string]string, 2)
	if rec.RoutineID != "" {
		tags["routine_id"] = rec.RoutineID
	}
	if rec.StepKey != "" {
		tags["step_key"] = rec.StepKey
	}
	if len(tags) == 0 {
		tags = nil
	}
	portRec := ports.UsageRecord{
		AccountID:      acct,
		IdempotencyKey: rec.IdempotencyKey,
		At:             rec.At,
		Kind:           ports.UsageKind(rec.Kind),
		CallKind:       ports.CallKind(rec.CallKind),
		HostedBy:       ports.HostedBy(rec.HostedBy),
		Provider:       rec.Provider,
		SKU:            rec.SKU,
		UnitKind:       ports.UsageUnitKind(rec.UnitKind),
		Quantity:       rec.Quantity,
		BotID:          rec.BotID,
		RunID:          rec.RunID,
		RoutineRunID:   rec.RoutineRunID,
		StepIndex:      &stepIdx,
		Seconds:        rec.Seconds,
		LatencyMS:      int(rec.LatencyMS),
		Outcome:        ports.UsageOutcome(rec.Outcome),
		Tags:           tags,
	}

	saved, err := r.meter.Record(ctx, portRec)
	if err != nil {
		return StepUsageReceipt{}, fmt.Errorf("orchestrator: record routine step usage: %w", err)
	}

	rec.SKU = saved.SKU
	if rec.SKU == "" {
		rec.SKU = RoutineStepSKU
	}
	rec.UnitKind = string(saved.UnitKind)
	rec.ProviderCostMicros = saved.ProviderCostMicros
	rec.BilledCostMicros = saved.BilledCostMicros
	rec.EstimatedProviderCostMicros = saved.EstimatedProviderCostMicros

	return StepUsageReceipt{
		LedgerID:         saved.ID,
		IdempotencyKey:   rec.IdempotencyKey,
		Duplicate:        saved.Duplicate,
		BilledCostMicros: saved.BilledCostMicros,
		Record:           rec,
	}, nil
}

// UsageRecorderFunc adapts a function to UsageRecorder.
type UsageRecorderFunc func(ctx context.Context, rec StepUsageRecord) (StepUsageReceipt, error)

// RecordRoutineStepUsage invokes f(ctx, rec).
func (f UsageRecorderFunc) RecordRoutineStepUsage(ctx context.Context, rec StepUsageRecord) (StepUsageReceipt, error) {
	if f == nil {
		return StepUsageReceipt{}, fmt.Errorf("%w: usage recorder function must not be nil", ports.ErrInvalidInput)
	}
	return f(ctx, rec)
}

// MemoryUsageRecorder is a concurrency-safe, tenant-scoped, strictly idempotent
// in-memory UsageRecorder keyed by (account_id, idempotency_key).
type MemoryUsageRecorder struct {
	mu                    sync.RWMutex
	defaultStepCostMicros int64
	byKey                 map[string]StepUsageReceipt
	byAccount             map[string][]StepUsageRecord
	clock                 ports.Clock
}

var _ UsageRecorder = (*MemoryUsageRecorder)(nil)

// NewMemoryUsageRecorder constructs an in-memory idempotent UsageRecorder.
// defaultStepCostMicros sets the micro-dollar rate per cloud step execution
// when rec.BilledCostMicros is 0 on hosted_by=hugo_cloud rows (local/byok rows
// ALWAYS record BilledCostMicros = 0 per CR-012 D-071).
func NewMemoryUsageRecorder(defaultStepCostMicros int64, clk ports.Clock) *MemoryUsageRecorder {
	if clk == nil {
		clk = ports.RealClock{}
	}
	if defaultStepCostMicros < 0 {
		defaultStepCostMicros = 0
	}
	return &MemoryUsageRecorder{
		defaultStepCostMicros: defaultStepCostMicros,
		byKey:                 make(map[string]StepUsageReceipt),
		byAccount:             make(map[string][]StepUsageRecord),
		clock:                 clk,
	}
}

// RecordRoutineStepUsage records rec idempotently on (account_id, idempotency_key).
func (m *MemoryUsageRecorder) RecordRoutineStepUsage(ctx context.Context, rec StepUsageRecord) (StepUsageReceipt, error) {
	acct, err := ports.RequireAccount(ctx)
	if err != nil {
		return StepUsageReceipt{}, err
	}
	rec, err = normalizeStepUsageRecord(acct, rec, m.defaultStepCostMicros, m.clock)
	if err != nil {
		return StepUsageReceipt{}, err
	}

	dedupKey := acct + "|" + rec.IdempotencyKey

	m.mu.Lock()
	defer m.mu.Unlock()
	if existing, exists := m.byKey[dedupKey]; exists {
		dup := existing
		dup.Duplicate = true
		return dup, nil
	}

	receipt := StepUsageReceipt{
		LedgerID:         storeprodcap.NewULID(),
		IdempotencyKey:   rec.IdempotencyKey,
		Duplicate:        false,
		BilledCostMicros: rec.BilledCostMicros,
		Record:           rec,
	}
	m.byKey[dedupKey] = receipt
	m.byAccount[acct] = append(m.byAccount[acct], rec)
	return receipt, nil
}

// List returns a snapshot of all recorded routine step usage rows for the caller's tenant.
func (m *MemoryUsageRecorder) List(ctx context.Context) ([]StepUsageRecord, error) {
	acct, err := ports.RequireAccount(ctx)
	if err != nil {
		return nil, err
	}
	m.mu.RLock()
	defer m.mu.RUnlock()
	return slices.Clone(m.byAccount[acct]), nil
}

func normalizeStepUsageRecord(acct string, rec StepUsageRecord, defaultStepCostMicros int64, clk ports.Clock) (StepUsageRecord, error) {
	if rec.AccountID != "" && rec.AccountID != acct {
		return StepUsageRecord{}, ports.ErrNotFound
	}
	rec.AccountID = acct
	if strings.TrimSpace(rec.IdempotencyKey) == "" {
		if strings.TrimSpace(rec.FireID) == "" || strings.TrimSpace(rec.StepKey) == "" {
			return StepUsageRecord{}, fmt.Errorf("%w: idempotency_key or fire_id+step_key is required", ports.ErrInvalidInput)
		}
		rec.IdempotencyKey = RoutineStepUsageIdempotencyKey(rec.FireID, rec.StepKey)
	}
	if rec.At.IsZero() {
		if clk != nil {
			rec.At = clk.Now().UTC()
		} else {
			rec.At = time.Now().UTC()
		}
	} else {
		rec.At = rec.At.UTC()
	}
	if rec.Kind == "" {
		rec.Kind = UsageKindRoutine
	}
	if rec.CallKind == "" {
		rec.CallKind = CallKindResource
	}
	if rec.Provider == "" {
		rec.Provider = UsageProviderHugoCloud
	}
	if rec.SKU == "" {
		rec.SKU = RoutineStepSKU
	}
	if rec.HostedBy == "" {
		rec.HostedBy = HostedByHugoCloud
	}
	if rec.UnitKind == "" {
		rec.UnitKind = UsageUnitKindExecution
	}
	if rec.Quantity <= 0 {
		rec.Quantity = 1
	}
	if rec.Seconds < 0 {
		rec.Seconds = 0
	}
	if rec.LatencyMS < 0 {
		rec.LatencyMS = 0
	}
	if rec.Outcome == "" {
		rec.Outcome = UsageOutcomeOK
	}
	if rec.RoutineRunID == "" {
		rec.RoutineRunID = rec.FireID
	}

	// CR-012 D-071 invariant: local, byok, and platform_included NEVER incur
	// billed cloud cost (billed_cost_micros is strictly 0).
	if rec.HostedBy != HostedByHugoCloud {
		rec.BilledCostMicros = 0
	} else if rec.BilledCostMicros == 0 && defaultStepCostMicros > 0 {
		rec.BilledCostMicros = defaultStepCostMicros * rec.Quantity
	}
	if rec.ProviderCostMicros < 0 {
		rec.ProviderCostMicros = 0
	}
	if rec.BilledCostMicros < 0 {
		rec.BilledCostMicros = 0
	}
	if rec.EstimatedProviderCostMicros < 0 {
		rec.EstimatedProviderCostMicros = 0
	}
	return rec, nil
}

// logUsageRecorded emits the CR-012 structured slog `usage.recorded` record
// carrying strictly IDs, tags, latency, outcome, and micro-dollar costs — never
// prompt text, step output, tool arguments, secrets, or emails.
func logUsageRecorded(ctx context.Context, logger *slog.Logger, rec StepUsageRecord, duplicate bool) {
	if logger == nil {
		return
	}
	logger.InfoContext(ctx, logEventUsageRecorded,
		slog.String("account_id", rec.AccountID),
		slog.String("bot_id", rec.BotID),
		slog.String("run_id", rec.RunID),
		slog.String("routine_id", rec.RoutineID),
		slog.String("routine_run_id", rec.RoutineRunID),
		slog.String("fire_id", rec.FireID),
		slog.Int("step_index", rec.StepIndex),
		slog.String("step_key", rec.StepKey),
		slog.String("kind", rec.Kind),
		slog.String("call_kind", rec.CallKind),
		slog.String("provider", rec.Provider),
		slog.String("sku", rec.SKU),
		slog.String("hosted_by", rec.HostedBy),
		slog.String("unit_kind", rec.UnitKind),
		slog.Int64("quantity", rec.Quantity),
		slog.Int64("seconds", rec.Seconds),
		slog.Int64("latency_ms", rec.LatencyMS),
		slog.String("outcome", rec.Outcome),
		slog.Int64("provider_cost_micros", rec.ProviderCostMicros),
		slog.Int64("billed_cost_micros", rec.BilledCostMicros),
		slog.Int64("estimated_provider_cost_micros", rec.EstimatedProviderCostMicros),
		slog.String("idempotency_key", rec.IdempotencyKey),
		slog.Bool("duplicate", duplicate),
	)
}
