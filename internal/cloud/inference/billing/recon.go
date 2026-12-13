package billing

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"math"
	"net/http"
	"net/url"
	"os"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/trace"
	"gorm.io/gorm"

	"github.com/hugo-ai/hugo/api/gen"
	"github.com/hugo-ai/hugo/internal/billing/meter"
	"github.com/hugo-ai/hugo/internal/buildinfo"
	"github.com/hugo-ai/hugo/internal/cloud/inference/upstream"
	storebilling "github.com/hugo-ai/hugo/internal/store/billing"
	"github.com/hugo-ai/hugo/internal/telemetry"
	"github.com/hugo-ai/hugo/pkg/ports"
)

const (
	// EnvBillingReconDriftPct configures the nightly reconciliation drift alert
	// threshold percentage (default 1.0% = 100 basis points; docs/spec/CONFIG-KEYS.md).
	EnvBillingReconDriftPct = "BILLING_RECON_DRIFT_PCT"

	// DefaultReconDriftPct is the default 1.0% (100 bps) drift tolerance.
	DefaultReconDriftPct = 1.0

	// TopicUsageReconciled is the AsyncAPI event topic emitted per account/kind
	// when nightly reconciliation completes.
	TopicUsageReconciled = "usage.reconciled"

	defaultReconInterval     = 24 * time.Hour
	maxUpstreamTotalsRespLen = 4 << 20
)

// DriftThresholdPctFromEnv reads BILLING_RECON_DRIFT_PCT from the environment,
// defaulting to DefaultReconDriftPct (1.0%) when unset.
func DriftThresholdPctFromEnv() (float64, error) {
	raw := strings.TrimSpace(os.Getenv(EnvBillingReconDriftPct))
	if raw == "" {
		return DefaultReconDriftPct, nil
	}
	v, err := strconv.ParseFloat(raw, 64)
	if err != nil || math.IsNaN(v) || math.IsInf(v, 0) || v < 0 || v > 100 {
		return 0, fmt.Errorf("%w: %s must be a number in [0, 100]", ports.ErrInvalidInput, EnvBillingReconDriftPct)
	}
	return v, nil
}

// UpstreamUsageTotal holds one upstream provider's aggregated usage total for
// an account and reconciliation kind over a billing window.
type UpstreamUsageTotal struct {
	AccountID      string          `json:"account_id"`
	Kind           ports.UsageKind `json:"kind"`
	UpstreamMicros int64           `json:"upstream_micros"`
	Source         string          `json:"source,omitempty"`
}

// UpstreamTotalsFetcher retrieves aggregated provider totals (Bifrost LLM logs,
// cloud compute provider totals, and cloud browser provider totals) for the
// half-open UTC interval [periodStart, periodEnd).
type UpstreamTotalsFetcher interface {
	FetchTotals(ctx context.Context, periodStart, periodEnd time.Time) ([]UpstreamUsageTotal, error)
}

// UpstreamTotalsFetcherFunc adapts a plain function to UpstreamTotalsFetcher.
type UpstreamTotalsFetcherFunc func(ctx context.Context, periodStart, periodEnd time.Time) ([]UpstreamUsageTotal, error)

// FetchTotals calls f(ctx, periodStart, periodEnd).
func (f UpstreamTotalsFetcherFunc) FetchTotals(ctx context.Context, periodStart, periodEnd time.Time) ([]UpstreamUsageTotal, error) {
	return f(ctx, periodStart, periodEnd)
}

// CompositeTotalsFetcher merges totals across multiple upstream sources (e.g.
// Bifrost for llm, Fly/E2B for computer, Browserbase/Kernel for browser).
type CompositeTotalsFetcher struct {
	Fetchers []UpstreamTotalsFetcher
}

// FetchTotals invokes every configured fetcher and concatenates their totals.
func (c CompositeTotalsFetcher) FetchTotals(ctx context.Context, periodStart, periodEnd time.Time) ([]UpstreamUsageTotal, error) {
	var all []UpstreamUsageTotal
	for _, f := range c.Fetchers {
		if f == nil {
			continue
		}
		items, err := f.FetchTotals(ctx, periodStart, periodEnd)
		if err != nil {
			return nil, err
		}
		all = append(all, items...)
	}
	return all, nil
}

// BifrostTotalsClient queries a Bifrost (or hugo-fakes) admin usage endpoint
// for per-account upstream LLM totals over [periodStart, periodEnd).
type BifrostTotalsClient struct {
	BaseURL       string
	AdminUsername string
	AdminKey      string
	AdminKeyRef   string
	Secrets       ports.Secrets
	HTTPClient    *http.Client
}

// FetchTotals calls GET <BaseURL>/admin/usage?from=<RFC3339>&to=<RFC3339>
// authenticated with Bifrost admin HTTP Basic Auth.
func (c *BifrostTotalsClient) FetchTotals(ctx context.Context, periodStart, periodEnd time.Time) ([]UpstreamUsageTotal, error) {
	base := strings.TrimRight(strings.TrimSpace(c.BaseURL), "/")
	if base == "" {
		return nil, nil
	}
	u, err := url.Parse(base + "/admin/usage")
	if err != nil {
		return nil, err
	}
	q := u.Query()
	q.Set("from", periodStart.UTC().Format(time.RFC3339))
	q.Set("to", periodEnd.UTC().Format(time.RFC3339))
	u.RawQuery = q.Encode()

	adminKey, err := c.resolveAdminKey(ctx)
	if err != nil {
		return nil, err
	}
	username := strings.TrimSpace(c.AdminUsername)
	if username == "" {
		username = upstream.DefaultAdminUsername
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u.String(), nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Accept", "application/json")
	req.SetBasicAuth(username, adminKey)

	httpClient := c.HTTPClient
	if httpClient == nil {
		httpClient = &http.Client{Timeout: 15 * time.Second}
	}
	resp, err := httpClient.Do(req)
	if err != nil {
		return nil, fmt.Errorf("%w: bifrost usage fetch failed", ports.ErrUpstreamUnavailable)
	}
	defer resp.Body.Close()

	body, err := io.ReadAll(io.LimitReader(resp.Body, maxUpstreamTotalsRespLen))
	if err != nil {
		return nil, fmt.Errorf("%w: bifrost usage read failed", ports.ErrUpstreamUnavailable)
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, fmt.Errorf("%w: bifrost usage returned HTTP %d", ports.ErrUpstreamUnavailable, resp.StatusCode)
	}

	var payload struct {
		Items []UpstreamUsageTotal `json:"items"`
	}
	if err := json.Unmarshal(body, &payload); err != nil {
		return nil, fmt.Errorf("%w: invalid bifrost usage JSON", ports.ErrUpstreamUnavailable)
	}
	for i := range payload.Items {
		if payload.Items[i].Kind == "" {
			payload.Items[i].Kind = ports.UsageKindLLM
		}
		if payload.Items[i].Source == "" {
			payload.Items[i].Source = "bifrost"
		}
	}
	return payload.Items, nil
}

func (c *BifrostTotalsClient) resolveAdminKey(ctx context.Context) (string, error) {
	if direct := strings.TrimSpace(c.AdminKey); direct != "" {
		if strings.HasPrefix(direct, "__GENERATE") {
			return "", fmt.Errorf("bifrost: admin key placeholder not replaced: %w", ports.ErrUpstreamUnavailable)
		}
		return direct, nil
	}
	if c.Secrets == nil {
		return "", fmt.Errorf("bifrost: admin key not configured: %w", ports.ErrUpstreamUnavailable)
	}
	keyRef := strings.TrimSpace(c.AdminKeyRef)
	if keyRef == "" {
		keyRef = upstream.DefaultAdminKeySecretRef
	}
	if _, err := ports.ParseSecretRef(keyRef); err != nil {
		return "", fmt.Errorf("bifrost: invalid admin key secret ref: %w", err)
	}
	rawKey, err := c.Secrets.Get(ctx, keyRef)
	if err != nil {
		return "", fmt.Errorf("bifrost: admin key lookup failed: %w", err)
	}
	trimmed := strings.TrimSpace(rawKey)
	if trimmed == "" || strings.HasPrefix(trimmed, "__GENERATE") {
		return "", fmt.Errorf("bifrost: admin key unavailable: %w", ports.ErrUpstreamUnavailable)
	}
	return trimmed, nil
}

// ReconciliationAlertSink receives alerts whenever reconciliation drift exceeds
// the configured tolerance (default > 1.0% / 100 bps).
type ReconciliationAlertSink interface {
	OnReconciliationAlert(ctx context.Context, res ReconciliationResult) error
}

// ReconciliationAlertSinkFunc adapts a function to ReconciliationAlertSink.
type ReconciliationAlertSinkFunc func(ctx context.Context, res ReconciliationResult) error

// OnReconciliationAlert invokes f(ctx, res).
func (f ReconciliationAlertSinkFunc) OnReconciliationAlert(ctx context.Context, res ReconciliationResult) error {
	return f(ctx, res)
}

// ReconciliationResult reports the comparison outcome for one (account, kind)
// slice over a reconciliation period.
type ReconciliationResult struct {
	Period         string          `json:"period"`
	AccountID      string          `json:"account_id"`
	Kind           ports.UsageKind `json:"kind"`
	LedgerMicros   int64           `json:"ledger_micros"`
	UpstreamMicros int64           `json:"upstream_micros"`
	DriftBPS       int64           `json:"drift_bps"`
	ThresholdBPS   int64           `json:"threshold_bps"`
	AlertRaised    bool            `json:"alert_raised"`
	Skipped        bool            `json:"skipped,omitempty"`
}

// ReconcileReport summarizes one nightly reconciliation run.
type ReconcileReport struct {
	Period       string                 `json:"period"`
	PeriodStart  time.Time              `json:"period_start"`
	PeriodEnd    time.Time              `json:"period_end"`
	ThresholdBPS int64                  `json:"threshold_bps"`
	Results      []ReconciliationResult `json:"results"`
	AlertsRaised int                    `json:"alerts_raised"`
}

// ReconcileConfig configures the nightly billing Reconciler.
type ReconcileConfig struct {
	Store             *storebilling.Store
	Meter             *meter.Meter
	Fetcher           UpstreamTotalsFetcher
	DriftThresholdPct *float64
	Bus               ports.Bus
	AlertSink         ReconciliationAlertSink
	Instruments       *telemetry.Instruments
	Clock             ports.Clock
	Logger            *slog.Logger
	ServiceName       string
	Interval          time.Duration
}

// Reconciler compares HUGO Cloud usage_ledger totals against upstream Bifrost,
// cloud compute, and cloud browser provider totals per account, recording
// hugo.billing.recon.drift_bps and emitting usage.reconciled events and alerts
// when drift exceeds BILLING_RECON_DRIFT_PCT (default 1.0%).
type Reconciler struct {
	store        *storebilling.Store
	meter        *meter.Meter
	fetcher      UpstreamTotalsFetcher
	thresholdBPS int64
	bus          ports.Bus
	alertSink    ReconciliationAlertSink
	instruments  *telemetry.Instruments
	clock        ports.Clock
	logger       *slog.Logger
	serviceName  string
	interval     time.Duration

	claimMu sync.Mutex
	claimed map[string]struct{}
}

// NewReconciler constructs a nightly billing Reconciler.
func NewReconciler(cfg ReconcileConfig) (*Reconciler, error) {
	if cfg.Store == nil {
		return nil, errors.New("billing: reconciler requires a billing store")
	}
	pct := DefaultReconDriftPct
	if cfg.DriftThresholdPct != nil {
		v := *cfg.DriftThresholdPct
		if math.IsNaN(v) || math.IsInf(v, 0) || v < 0 || v > 100 {
			return nil, fmt.Errorf("%w: drift threshold pct must be in [0, 100]", ports.ErrInvalidInput)
		}
		pct = v
	} else {
		envPct, err := DriftThresholdPctFromEnv()
		if err != nil {
			return nil, err
		}
		pct = envPct
	}

	clk := cfg.Clock
	if clk == nil {
		clk = ports.RealClock{}
	}
	logger := cfg.Logger
	if logger == nil {
		logger = slog.New(slog.DiscardHandler)
	}
	svc := strings.TrimSpace(cfg.ServiceName)
	if svc == "" {
		svc = "hugo-cloud"
	}
	interval := cfg.Interval
	if interval <= 0 {
		interval = defaultReconInterval
	}
	return &Reconciler{
		store:        cfg.Store,
		meter:        cfg.Meter,
		fetcher:      cfg.Fetcher,
		thresholdBPS: int64(math.Round(pct * 100)),
		bus:          cfg.Bus,
		alertSink:    cfg.AlertSink,
		instruments:  cfg.Instruments,
		clock:        clk,
		logger:       logger,
		serviceName:  svc,
		interval:     interval,
		claimed:      make(map[string]struct{}),
	}, nil
}

// ThresholdBPS returns the configured drift tolerance in basis points.
func (r *Reconciler) ThresholdBPS() int64 { return r.thresholdBPS }

// ReconcilePreviousDay runs reconciliation for the previous completed UTC day.
func (r *Reconciler) ReconcilePreviousDay(ctx context.Context) (ReconcileReport, error) {
	now := r.clock.Now().UTC()
	end := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, time.UTC)
	start := end.AddDate(0, 0, -1)
	return r.ReconcileWindow(ctx, start, end, false)
}

// ReconcileWindow compares HUGO Cloud usage_ledger totals against upstream
// provider totals across [periodStart, periodEnd). When force is false, already
// claimed (period, account, kind) work items are skipped idempotently.
func (r *Reconciler) ReconcileWindow(ctx context.Context, periodStart, periodEnd time.Time, force bool) (ReconcileReport, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return ReconcileReport{}, err
	}
	start := periodStart.UTC()
	end := periodEnd.UTC()
	if !end.After(start) {
		return ReconcileReport{}, fmt.Errorf("%w: period_end must be after period_start", ports.ErrInvalidInput)
	}
	period := start.Format("2006-01-02")

	ledgerTotals, err := r.queryLedgerTotals(ctx, start, end)
	if err != nil {
		return ReconcileReport{}, err
	}

	upstreamTotals := make(map[reconKey]int64)
	if r.fetcher != nil {
		fetched, fErr := r.fetcher.FetchTotals(ctx, start, end)
		if fErr != nil {
			return ReconcileReport{}, fErr
		}
		for _, item := range fetched {
			acct := strings.TrimSpace(item.AccountID)
			if acct == "" || item.UpstreamMicros < 0 {
				continue
			}
			k := normalizeReconKind(item.Kind)
			upstreamTotals[reconKey{accountID: acct, kind: k}] += item.UpstreamMicros
		}
	}

	keySet := make(map[reconKey]struct{}, len(ledgerTotals)+len(upstreamTotals))
	for k := range ledgerTotals {
		keySet[k] = struct{}{}
	}
	for k := range upstreamTotals {
		keySet[k] = struct{}{}
	}

	keys := make([]reconKey, 0, len(keySet))
	for k := range keySet {
		keys = append(keys, k)
	}
	sort.Slice(keys, func(i, j int) bool {
		if keys[i].accountID != keys[j].accountID {
			return keys[i].accountID < keys[j].accountID
		}
		return keys[i].kind < keys[j].kind
	})

	report := ReconcileReport{
		Period:       period,
		PeriodStart:  start,
		PeriodEnd:    end,
		ThresholdBPS: r.thresholdBPS,
		Results:      make([]ReconciliationResult, 0, len(keys)),
	}

	for _, key := range keys {
		ledgerMicros := ledgerTotals[key]
		upstreamMicros := upstreamTotals[key]
		driftBPS := meter.ReconciliationDriftBPS(ledgerMicros, upstreamMicros)
		alertRaised := driftBPS > r.thresholdBPS

		res := ReconciliationResult{
			Period:         period,
			AccountID:      key.accountID,
			Kind:           key.kind,
			LedgerMicros:   ledgerMicros,
			UpstreamMicros: upstreamMicros,
			DriftBPS:       driftBPS,
			ThresholdBPS:   r.thresholdBPS,
			AlertRaised:    alertRaised,
		}

		claimKey := fmt.Sprintf("recon:%s:%s:%s", period, key.accountID, key.kind)
		if !force && !r.claim(claimKey) {
			res.Skipped = true
			report.Results = append(report.Results, res)
			continue
		}

		r.recordDriftMetric(ctx, key.kind, driftBPS)
		r.publishReconciledEvent(ctx, res)

		outcome := "reconciled_ok"
		level := slog.LevelInfo
		if alertRaised {
			report.AlertsRaised++
			outcome = "recon_drift_alert"
			level = slog.LevelWarn
			if r.alertSink != nil {
				if aErr := r.alertSink.OnReconciliationAlert(ctx, res); aErr != nil {
					r.logEvent(ctx, slog.LevelError, key.accountID, "recon_alert_sink_error", key.kind, driftBPS)
				}
			}
		}
		r.logEvent(ctx, level, key.accountID, outcome, key.kind, driftBPS)
		report.Results = append(report.Results, res)
	}

	return report, nil
}

// RunLoop executes ReconcilePreviousDay periodically until ctx is canceled.
// Registered on app.RoleScheduler via WireApp.
func (r *Reconciler) RunLoop(ctx context.Context) error {
	ticker := time.NewTicker(r.interval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return nil
		case <-ticker.C:
			if _, err := r.ReconcilePreviousDay(ctx); err != nil && !errors.Is(err, context.Canceled) {
				r.logEvent(ctx, slog.LevelError, "", "recon_run_error", ports.UsageKindLLM, 0)
			}
		}
	}
}

type reconKey struct {
	accountID string
	kind      ports.UsageKind
}

func normalizeReconKind(k ports.UsageKind) ports.UsageKind {
	switch k {
	case ports.UsageKindComputer:
		return ports.UsageKindComputer
	case ports.UsageKindBrowser:
		return ports.UsageKindBrowser
	default:
		// llm, router, embedding, multimodal are all proxied via Bifrost.
		return ports.UsageKindLLM
	}
}

func (r *Reconciler) queryLedgerTotals(ctx context.Context, start, end time.Time) (map[reconKey]int64, error) {
	type aggRow struct {
		AccountID string `gorm:"column:account_id"`
		Kind      string `gorm:"column:kind"`
		Total     int64  `gorm:"column:total"`
	}

	var rows []aggRow
	err := r.store.DB().WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		// Reconcile strictly HUGO Cloud (platform_managed) rows so BYOK/local
		// telemetry ($0 cloud charge) never creates false provider drift.
		return tx.Table("usage_ledger").
			Select("account_id, kind, COALESCE(SUM(CASE WHEN provider_cost_micros > 0 THEN provider_cost_micros WHEN billed_cost_micros > 0 THEN billed_cost_micros ELSE cost_micros END), 0) AS total").
			Where("hosted_by = ? AND at >= ? AND at < ?", string(ports.HostedByHugoCloud), start.UTC(), end.UTC()).
			Group("account_id, kind").
			Scan(&rows).Error
	})
	if err != nil {
		return nil, err
	}

	out := make(map[reconKey]int64, len(rows))
	for _, row := range rows {
		acct := strings.TrimSpace(row.AccountID)
		if acct == "" {
			continue
		}
		k := ports.UsageKind(strings.TrimSpace(row.Kind))
		// Only aggregate kinds that correspond to upstream provider billing
		// (Bifrost inference/router/embedding/multimodal, cloud compute, cloud browser).
		switch k {
		case ports.UsageKindLLM, ports.UsageKindRouter, ports.UsageKindEmbedding, ports.UsageKindMultimodal,
			ports.UsageKindComputer, ports.UsageKindBrowser:
			out[reconKey{accountID: acct, kind: normalizeReconKind(k)}] += row.Total
		}
	}
	return out, nil
}

func (r *Reconciler) claim(key string) bool {
	r.claimMu.Lock()
	defer r.claimMu.Unlock()
	if _, exists := r.claimed[key]; exists {
		return false
	}
	r.claimed[key] = struct{}{}
	return true
}

func (r *Reconciler) recordDriftMetric(ctx context.Context, kind ports.UsageKind, driftBPS int64) {
	if r.meter != nil {
		r.meter.RecordReconciliationDrift(ctx, kind, driftBPS)
		return
	}
	if r.instruments != nil {
		r.instruments.BillingReconDriftBPS.Record(ctx, driftBPS, attribute.String("kind", string(kind)))
	}
}

func (r *Reconciler) publishReconciledEvent(ctx context.Context, res ReconciliationResult) {
	if r.bus == nil {
		return
	}
	ev := gen.UsageReconciledEvent{
		Period:         res.Period,
		Kind:           string(res.Kind),
		LedgerMicros:   res.LedgerMicros,
		UpstreamMicros: res.UpstreamMicros,
		DriftBps:       res.DriftBPS,
		AlertRaised:    res.AlertRaised,
	}
	payload, err := gen.EncodeEventEnvelope(gen.EventEnvelope{
		Type:      ev.Type(),
		AccountID: res.AccountID,
		DeviceID:  r.serviceName,
		Seq:       1,
		Fence:     1,
		At:        r.clock.Now().UTC(),
	}, ev)
	if err != nil {
		return
	}
	_ = r.bus.Publish(ports.WithAccount(ctx, res.AccountID), TopicUsageReconciled, payload)
}

func (r *Reconciler) logEvent(ctx context.Context, level slog.Level, accountID, outcome string, kind ports.UsageKind, driftBPS int64) {
	if r.logger == nil {
		return
	}
	traceID, spanID := traceSpanIDs(ctx)
	r.logger.Log(ctx, level, "infer.infer_credits",
		slog.String("ts", r.clock.Now().UTC().Format(time.RFC3339Nano)),
		slog.String("service", r.serviceName),
		slog.String("version", buildinfo.FullVersion()),
		slog.String("commit", buildinfo.Commit()),
		slog.String("trace_id", traceID),
		slog.String("span_id", spanID),
		slog.String("account_id", accountID),
		slog.String("bot_id", ""),
		slog.String("run_id", ""),
		slog.String("kind", string(kind)),
		slog.Int64("drift_bps", driftBPS),
		slog.String("outcome", outcome),
	)
}

func traceSpanIDs(ctx context.Context) (string, string) {
	if ctx == nil {
		return "", ""
	}
	sc := trace.SpanContextFromContext(ctx)
	if !sc.IsValid() {
		return "", ""
	}
	return sc.TraceID().String(), sc.SpanID().String()
}
