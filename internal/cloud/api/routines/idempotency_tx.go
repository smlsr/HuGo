package routines

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"slices"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"gorm.io/gorm"
	"gorm.io/gorm/clause"

	cloudlease "github.com/hugo-ai/hugo/internal/cloud/lease"
	"github.com/hugo-ai/hugo/internal/httpx"
	"github.com/hugo-ai/hugo/internal/routines/fire"
	storebots "github.com/hugo-ai/hugo/internal/store/bots"
	storecomputers "github.com/hugo-ai/hugo/internal/store/computers"
	storedevices "github.com/hugo-ai/hugo/internal/store/devices"
	prodcapstore "github.com/hugo-ai/hugo/internal/store/prodcap"
	storeroutines "github.com/hugo-ai/hugo/internal/store/routines"
	"github.com/hugo-ai/hugo/pkg/ports"
)

const (
	defaultIdempotencyTTL = httpx.DefaultIdempotencyTTL
	maxIdempotencyEntries = 4096
)

// --- Principal-scoped Idempotency-Key enforcement ---

type inflightIdempCall struct {
	done   chan struct{}
	record *httpx.IdempotencyRecord
}

type idempotencyGuard struct {
	repo       ports.Repo[httpx.IdempotencyRecord]
	clock      ports.Clock
	ttl        time.Duration
	maxEntries int

	mu       sync.Mutex
	entries  map[string]httpx.IdempotencyRecord
	order    []string
	inflight map[string]*inflightIdempCall
}

func newIdempotencyGuard(repo ports.Repo[httpx.IdempotencyRecord], clk ports.Clock, ttl time.Duration, maxEntries int) *idempotencyGuard {
	if clk == nil {
		clk = ports.RealClock{}
	}
	if ttl <= 0 {
		ttl = defaultIdempotencyTTL
	}
	if maxEntries <= 0 {
		maxEntries = maxIdempotencyEntries
	}
	return &idempotencyGuard{
		repo:       repo,
		clock:      clk,
		ttl:        ttl,
		maxEntries: maxEntries,
		entries:    make(map[string]httpx.IdempotencyRecord),
		inflight:   make(map[string]*inflightIdempCall),
	}
}

func extractIdempotencyKey(r *http.Request, paramKey *string) string {
	if paramKey != nil && strings.TrimSpace(*paramKey) != "" {
		return strings.TrimSpace(*paramKey)
	}
	if r == nil {
		return ""
	}
	return strings.TrimSpace(r.Header.Get(httpx.HeaderIdempotencyKey))
}

func validateIdempotencyKey(key string) error {
	if len(key) > httpx.MaxIdempotencyKeyLength {
		return fmt.Errorf("%w: Idempotency-Key must be at most %d characters", ports.ErrInvalidInput, httpx.MaxIdempotencyKeyLength)
	}
	for i := 0; i < len(key); i++ {
		if key[i] < 0x20 || key[i] == 0x7f {
			return fmt.Errorf("%w: Idempotency-Key must not contain control characters", ports.ErrInvalidInput)
		}
	}
	return nil
}

func buildIdempScopeID(accountID, subject, method, path, key string) string {
	h := sha256.New()
	_, _ = h.Write([]byte(strings.TrimSpace(accountID)))
	_, _ = h.Write([]byte{0})
	_, _ = h.Write([]byte(strings.TrimSpace(subject)))
	_, _ = h.Write([]byte{0})
	_, _ = h.Write([]byte(strings.ToUpper(strings.TrimSpace(method))))
	_, _ = h.Write([]byte{0})
	_, _ = h.Write([]byte(path))
	_, _ = h.Write([]byte{0})
	_, _ = h.Write([]byte(key))
	return hex.EncodeToString(h.Sum(nil))
}

func hashCanonicalRequestBody(raw []byte) string {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 {
		sum := sha256.Sum256(nil)
		return hex.EncodeToString(sum[:])
	}
	var decoded any
	dec := json.NewDecoder(bytes.NewReader(trimmed))
	dec.UseNumber()
	if err := dec.Decode(&decoded); err == nil {
		var trailing any
		if errors.Is(dec.Decode(&trailing), io.EOF) {
			if canonical, mErr := json.Marshal(decoded); mErr == nil {
				sum := sha256.Sum256(canonical)
				return hex.EncodeToString(sum[:])
			}
		}
	}
	sum := sha256.Sum256(trimmed)
	return hex.EncodeToString(sum[:])
}

func (g *idempotencyGuard) lookup(ctx context.Context, scopeID string, now time.Time) (httpx.IdempotencyRecord, bool, error) {
	if g.repo != nil {
		rec, err := g.repo.Get(ctx, scopeID)
		if err == nil {
			if !rec.ExpiresAt.IsZero() && !now.Before(rec.ExpiresAt) {
				_ = g.repo.Delete(ctx, scopeID)
				return httpx.IdempotencyRecord{}, false, nil
			}
			return httpx.CloneIdempotencyRecord(rec), true, nil
		}
		if !errors.Is(err, ports.ErrNotFound) {
			return httpx.IdempotencyRecord{}, false, err
		}
	}

	g.mu.Lock()
	defer g.mu.Unlock()
	rec, ok := g.entries[scopeID]
	if !ok {
		return httpx.IdempotencyRecord{}, false, nil
	}
	if !rec.ExpiresAt.IsZero() && !now.Before(rec.ExpiresAt) {
		delete(g.entries, scopeID)
		return httpx.IdempotencyRecord{}, false, nil
	}
	return httpx.CloneIdempotencyRecord(rec), true, nil
}

func (g *idempotencyGuard) store(ctx context.Context, rec httpx.IdempotencyRecord, now time.Time) {
	cloned := httpx.CloneIdempotencyRecord(rec)
	if g.repo != nil {
		persistCtx, cancel := context.WithTimeout(ports.WithAccount(context.Background(), rec.AccountID), httpx.DefaultIdempotencyPersistTimeout)
		_ = g.repo.Put(persistCtx, cloned)
		cancel()
	}

	g.mu.Lock()
	defer g.mu.Unlock()

	if len(g.entries) >= g.maxEntries || len(g.order) >= g.maxEntries*2 {
		g.evictLocked(now)
	}
	if _, existed := g.entries[rec.ID]; !existed {
		g.order = append(g.order, rec.ID)
	}
	g.entries[rec.ID] = cloned
}

func (g *idempotencyGuard) evictLocked(now time.Time) {
	liveOrder := g.order[:0]
	for _, id := range g.order {
		rec, ok := g.entries[id]
		if !ok {
			continue
		}
		if !rec.ExpiresAt.IsZero() && !now.Before(rec.ExpiresAt) {
			delete(g.entries, id)
			continue
		}
		liveOrder = append(liveOrder, id)
	}
	g.order = liveOrder

	for len(g.entries) >= g.maxEntries && len(g.order) > 0 {
		oldest := g.order[0]
		g.order = g.order[1:]
		delete(g.entries, oldest)
	}
}

type captureResponseWriter struct {
	header      http.Header
	status      int
	wroteHeader bool
	body        bytes.Buffer
}

func newCaptureResponseWriter() *captureResponseWriter {
	return &captureResponseWriter{header: make(http.Header)}
}

func (c *captureResponseWriter) Header() http.Header { return c.header }

func (c *captureResponseWriter) WriteHeader(code int) {
	if c.wroteHeader {
		return
	}
	c.status = code
	c.wroteHeader = true
}

func (c *captureResponseWriter) Write(p []byte) (int, error) {
	if !c.wroteHeader {
		c.WriteHeader(http.StatusOK)
	}
	return c.body.Write(p)
}

func copyReplayableHeaders(src http.Header) map[string][]string {
	if len(src) == 0 {
		return nil
	}
	out := make(map[string][]string)
	for _, name := range []string{"Content-Type", HeaderQueued, "Link", "Cache-Control"} {
		if vals := src.Values(name); len(vals) > 0 {
			out[name] = slices.Clone(vals)
		}
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

func writeCapturedResponse(w http.ResponseWriter, status int, headers http.Header, body []byte) {
	for k, vals := range headers {
		for _, v := range vals {
			w.Header().Add(k, v)
		}
	}
	if status == 0 {
		status = http.StatusOK
	}
	w.WriteHeader(status)
	if len(body) > 0 && status != http.StatusNoContent {
		_, _ = w.Write(body)
	}
}

func writeReplayedRecord(w http.ResponseWriter, rec httpx.IdempotencyRecord) {
	for k, vals := range rec.Headers {
		w.Header().Del(k)
		for _, v := range vals {
			w.Header().Add(k, v)
		}
	}
	status := rec.StatusCode
	if status == 0 {
		status = http.StatusOK
	}
	w.WriteHeader(status)
	if len(rec.Body) > 0 && status != http.StatusNoContent {
		_, _ = w.Write(rec.Body)
	}
}

// run executes fn with principal-, account-, method-, path-, and key-scoped
// idempotency replay and 409 idempotency_key_reuse conflict detection.
func (g *idempotencyGuard) run(
	ctx context.Context,
	w http.ResponseWriter,
	r *http.Request,
	accountID string,
	subject string,
	key string,
	rawBody []byte,
	fn func(http.ResponseWriter),
) {
	if key == "" || g == nil {
		fn(w)
		return
	}
	if err := validateIdempotencyKey(key); err != nil {
		httpx.ErrorContext(w, r.Context(), http.StatusBadRequest, httpx.CodeInvalidRequest, err)
		return
	}

	method := strings.ToUpper(r.Method)
	path := r.URL.Path
	scopeID := buildIdempScopeID(accountID, subject, method, path, key)
	reqHash := hashCanonicalRequestBody(rawBody)

	for {
		now := g.clock.Now().UTC()
		if rec, found, err := g.lookup(ctx, scopeID, now); err != nil {
			httpx.FromError(w, r, err)
			return
		} else if found {
			if rec.RequestHash != reqHash {
				httpx.ErrorContext(w, r.Context(), http.StatusConflict, httpx.CodeIdempotencyKeyReuse,
					errors.New("Idempotency-Key was already used with a different request payload"))
				return
			}
			writeReplayedRecord(w, rec)
			return
		}

		g.mu.Lock()
		if existing, ok := g.inflight[scopeID]; ok {
			g.mu.Unlock()
			select {
			case <-existing.done:
			case <-ctx.Done():
				httpx.ErrorContext(w, r.Context(), http.StatusRequestTimeout, httpx.CodeRequestCanceled, ctx.Err())
				return
			}
			if existing.record != nil {
				if existing.record.RequestHash != reqHash {
					httpx.ErrorContext(w, r.Context(), http.StatusConflict, httpx.CodeIdempotencyKeyReuse,
						errors.New("Idempotency-Key was already used with a different request payload"))
					return
				}
				writeReplayedRecord(w, *existing.record)
				return
			}
			// Leader failed with 5xx or panicked without storing a record: retry loop.
			continue
		}

		call := &inflightIdempCall{done: make(chan struct{})}
		g.inflight[scopeID] = call
		g.mu.Unlock()

		var completed *httpx.IdempotencyRecord
		func() {
			defer func() {
				g.mu.Lock()
				call.record = completed
				delete(g.inflight, scopeID)
				close(call.done)
				g.mu.Unlock()
			}()

			cw := newCaptureResponseWriter()
			fn(cw)

			status := cw.status
			if status == 0 {
				status = http.StatusOK
			}
			bodyBytes := slices.Clone(cw.body.Bytes())
			writeCapturedResponse(w, status, cw.header, bodyBytes)

			if isCacheableIdempotencyStatus(status) {
				finishedAt := g.clock.Now().UTC()
				rec := httpx.IdempotencyRecord{
					ID:          scopeID,
					AccountID:   accountID,
					Key:         key,
					Method:      method,
					Path:        path,
					RequestHash: reqHash,
					StatusCode:  status,
					Headers:     copyReplayableHeaders(cw.header),
					Body:        bodyBytes,
					CreatedAt:   finishedAt,
					ExpiresAt:   finishedAt.Add(g.ttl),
				}
				g.store(ctx, rec, finishedAt)
				completed = &rec
			}
		}()
		return
	}
}

func isCacheableIdempotencyStatus(status int) bool {
	if status >= http.StatusInternalServerError {
		return false
	}
	if status == http.StatusTooManyRequests || status == http.StatusRequestTimeout {
		return false
	}
	return true
}

// --- Unified single-transaction coordinator across routines, prodcap, and devices ---

type txRepos struct {
	routines          ports.RoutineRepo[storeroutines.Routine]
	triggers          ports.Repo[storeroutines.RoutineTrigger]
	runs              RunRepo
	items             ports.Repo[storeroutines.RoutineItem]
	webhooks          ports.WebhookEndpointRepo[storeroutines.WebhookEndpoint]
	webhooksAvailable func(context.Context) (bool, error)
	workflows         WorkflowRepo
	steps             ports.Repo[prodcapstore.RoutineStep]
	stepRuns          ports.Repo[prodcapstore.RoutineStepRun]
	commands          ports.Commands
}

type txCoordinator struct {
	tx                 ports.Tx
	txDB               *gorm.DB
	dialect            storeroutines.Dialect
	clock              ports.Clock
	logger             *slog.Logger
	base               txRepos
	sqlCommands        bool
	webhooksTableKnown *atomic.Bool
}

func newTxCoordinator(tx ports.Tx, clk ports.Clock, logger *slog.Logger, base txRepos, sqlCommands bool) txCoordinator {
	if clk == nil {
		clk = ports.RealClock{}
	}
	tc := txCoordinator{
		tx:                 tx,
		clock:              clk,
		logger:             logger,
		base:               base,
		sqlCommands:        sqlCommands,
		webhooksTableKnown: new(atomic.Bool),
	}
	if rStore, ok := tx.(*storeroutines.Store); ok && rStore != nil && rStore.DB() != nil {
		tc.txDB = rStore.DB()
		tc.dialect = rStore.Dialect()
		if tc.base.items == nil {
			tc.base.items = rStore.Items()
		}
		// Wire webhooks lazily without issuing any startup HasTable query;
		// existence is probed lazily inside the request transaction on delete
		// and only true results are cached.
		if tc.base.webhooks == nil {
			tc.base.webhooks = rStore.Webhooks()
		}
	}
	return tc
}

func shouldRebindSQLCommands(cmds ports.Commands, forceSQL bool) (bool, ports.Clock) {
	if cmds == nil {
		return false, nil
	}
	switch v := cmds.(type) {
	case devicesCommandAdapter:
		return true, v.clock
	case *devicesCommandAdapter:
		if v != nil {
			return true, v.clock
		}
	case *cloudlease.CommandRepoAdapter:
		if v != nil {
			return true, nil
		}
	}
	if sqlAware, ok := cmds.(interface{ SQLCommands() bool }); ok && sqlAware.SQLCommands() {
		return true, nil
	}
	if forceSQL {
		return true, nil
	}
	return false, nil
}

func (c txCoordinator) hasWebhooksTable(ctx context.Context, tx *gorm.DB) (bool, error) {
	if c.webhooksTableKnown != nil && c.webhooksTableKnown.Load() {
		return true, nil
	}
	if err := ctx.Err(); err != nil {
		return false, err
	}
	var exists bool
	switch c.dialect {
	case storeroutines.DialectSQLite:
		var count int64
		if err := tx.WithContext(ctx).
			Raw("SELECT COUNT(*) FROM sqlite_master WHERE type = 'table' AND name = ?", "webhook_endpoints").
			Scan(&count).Error; err != nil {
			return false, err
		}
		exists = count > 0
	default:
		if err := tx.WithContext(ctx).
			Raw("SELECT to_regclass(?) IS NOT NULL", "webhook_endpoints").
			Scan(&exists).Error; err != nil {
			return false, err
		}
	}
	if exists && c.webhooksTableKnown != nil {
		c.webhooksTableKnown.Store(true)
	}
	return exists, nil
}

func (c txCoordinator) run(ctx context.Context, fn func(txCtx context.Context, r txRepos) error) error {
	if c.txDB != nil {
		return c.txDB.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
			bound, err := c.bindToGormTx(tx)
			if err != nil {
				return err
			}
			return fn(ctx, bound)
		})
	}
	if c.tx != nil {
		return c.tx.InTx(ctx, func(txCtx context.Context) error {
			return fn(txCtx, c.base)
		})
	}
	return fn(ctx, c.base)
}

func (c txCoordinator) bindToGormTx(tx *gorm.DB) (txRepos, error) {
	bound := c.base

	rStore, err := storeroutines.NewFromGORM(c.dialect, tx, storeroutines.WithLogger(c.logger))
	if err != nil {
		return txRepos{}, err
	}
	if _, ok := c.base.routines.(*storeroutines.RoutineRepo); ok {
		bound.routines = rStore.Routines()
	}
	if _, ok := c.base.triggers.(*storeroutines.RoutineTriggerRepo); ok {
		bound.triggers = rStore.Triggers()
	}
	if _, ok := c.base.runs.(*storeroutines.RoutineRunRepo); ok {
		bound.runs = rStore.Runs()
	}
	if _, ok := c.base.items.(*storeroutines.RoutineItemRepo); ok {
		bound.items = rStore.Items()
	}
	if _, ok := c.base.webhooks.(*storeroutines.WebhookEndpointRepo); ok {
		bound.webhooks = rStore.Webhooks()
		bound.webhooksAvailable = func(callCtx context.Context) (bool, error) {
			return c.hasWebhooksTable(callCtx, tx)
		}
	}

	_, wfIsProdcap := c.base.workflows.(*prodcapstore.RoutineWorkflowRepo)
	_, stepIsProdcap := c.base.steps.(*prodcapstore.RoutineStepRepo)
	_, srIsProdcap := c.base.stepRuns.(*prodcapstore.RoutineStepRunRepo)
	if wfIsProdcap || stepIsProdcap || srIsProdcap {
		pDialect := prodcapstore.DialectPostgres
		if c.dialect == storeroutines.DialectSQLite {
			pDialect = prodcapstore.DialectSQLite
		}
		pStore, pErr := prodcapstore.NewFromGORM(tx, pDialect,
			prodcapstore.WithLogger(c.logger),
			prodcapstore.WithClock(c.clock),
		)
		if pErr != nil {
			return txRepos{}, pErr
		}
		if wfIsProdcap {
			bound.workflows = pStore.RoutineWorkflows()
		}
		if stepIsProdcap {
			bound.steps = pStore.RoutineSteps()
		}
		if srIsProdcap {
			bound.stepRuns = pStore.RoutineStepRuns()
		}
	}

	if rebind, cmdClk := shouldRebindSQLCommands(c.base.commands, c.sqlCommands); rebind {
		dDialect := storedevices.DialectPostgres
		if c.dialect == storeroutines.DialectSQLite {
			dDialect = storedevices.DialectSQLite
		}
		if cmdClk == nil {
			cmdClk = c.clock
		}
		bound.commands = txDevicesCommandAdapter{
			tx:      tx,
			dialect: dDialect,
			clock:   cmdClk,
		}
	}

	return bound, nil
}

type txDevicesCommandAdapter struct {
	tx      *gorm.DB
	dialect storedevices.Dialect
	clock   ports.Clock
}

func (a txDevicesCommandAdapter) Enqueue(ctx context.Context, deviceID, cmdType string, payload json.RawMessage) (ports.Command, error) {
	acct, err := ports.RequireAccount(ctx)
	if err != nil {
		return ports.Command{}, err
	}
	deviceID = strings.TrimSpace(deviceID)
	if deviceID == "" {
		return ports.Command{}, fmt.Errorf("%w: device_id is required", ports.ErrInvalidInput)
	}
	if strings.TrimSpace(cmdType) == "" {
		return ports.Command{}, fmt.Errorf("%w: command type must not be empty", ports.ErrInvalidInput)
	}
	if len(payload) == 0 {
		payload = json.RawMessage(`{}`)
	} else if !json.Valid(payload) {
		return ports.Command{}, fmt.Errorf("%w: command payload must be valid JSON", ports.ErrInvalidInput)
	}

	q := a.tx.WithContext(ctx).Table("devices").
		Select("id, revoked_at").
		Where("id = ? AND account_id = ?", deviceID, acct)
	if a.dialect == storedevices.DialectPostgres {
		q = q.Clauses(clause.Locking{Strength: "UPDATE"})
	}
	var devRow struct {
		ID        string     `gorm:"column:id"`
		RevokedAt *time.Time `gorm:"column:revoked_at"`
	}
	if err := q.Take(&devRow).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return ports.Command{}, ports.ErrNotFound
		}
		return ports.Command{}, err
	}
	if devRow.RevokedAt != nil {
		return ports.Command{}, ports.ErrBotOffline
	}

	var maxCSeq int64
	if err := a.tx.WithContext(ctx).Table("commands").
		Select("COALESCE(MAX(cseq), 0)").
		Where("device_id = ? AND account_id = ?", deviceID, acct).
		Scan(&maxCSeq).Error; err != nil {
		return ports.Command{}, err
	}

	clk := a.clock
	if clk == nil {
		clk = ports.RealClock{}
	}
	cmd := storedevices.Command{
		DeviceID:  deviceID,
		CSeq:      maxCSeq + 1,
		AccountID: acct,
		Type:      cmdType,
		Payload:   storedevices.JSONB(append([]byte(nil), payload...)),
		Status:    storedevices.CommandStatusPending,
		CreatedAt: clk.Now().UTC(),
	}
	if err := a.tx.WithContext(ctx).Create(&cmd).Error; err != nil {
		return ports.Command{}, err
	}
	return cmd.ToPortCommand(), nil
}

// --- Shared transactional step-sync & full child-first delete helpers ---

func listTriggersFromRepo(ctx context.Context, repo ports.Repo[storeroutines.RoutineTrigger], routineID string) ([]storeroutines.RoutineTrigger, error) {
	if repo == nil {
		return nil, nil
	}
	type byRoutineLister interface {
		ListByRoutine(ctx context.Context, routineID string) ([]storeroutines.RoutineTrigger, error)
	}
	if fast, ok := repo.(byRoutineLister); ok {
		return fast.ListByRoutine(ctx, routineID)
	}
	var out []storeroutines.RoutineTrigger
	cursor := ""
	for {
		page, err := repo.List(ctx, ports.ListOpts{
			Cursor: cursor,
			Limit:  ports.MaxPageLimit,
			Filter: map[string]string{"routine_id": routineID},
		})
		if err != nil {
			return nil, err
		}
		out = append(out, page.Items...)
		if page.NextCursor == "" {
			return out, nil
		}
		cursor = page.NextCursor
	}
}

func listStepsFromRepo(ctx context.Context, repo ports.Repo[prodcapstore.RoutineStep], routineID string) ([]prodcapstore.RoutineStep, error) {
	if repo == nil {
		return nil, nil
	}
	type byRoutineLister interface {
		ListByRoutine(ctx context.Context, routineID string) ([]prodcapstore.RoutineStep, error)
	}
	if fast, ok := repo.(byRoutineLister); ok {
		return fast.ListByRoutine(ctx, routineID)
	}
	var out []prodcapstore.RoutineStep
	cursor := ""
	for {
		page, err := repo.List(ctx, ports.ListOpts{
			Cursor: cursor,
			Limit:  ports.MaxPageLimit,
			Filter: map[string]string{"routine_id": routineID},
		})
		if err != nil {
			return nil, err
		}
		out = append(out, page.Items...)
		if page.NextCursor == "" {
			break
		}
		cursor = page.NextCursor
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].StepOrder != out[j].StepOrder {
			return out[i].StepOrder < out[j].StepOrder
		}
		return out[i].ID < out[j].ID
	})
	return out, nil
}

// syncRoutineTriggersTx updates preserved trigger IDs in place and deletes only
// removed triggers inside the active transaction.
func syncRoutineTriggersTx(
	ctx context.Context,
	r txRepos,
	acct string,
	routineID string,
	curTriggers []storeroutines.RoutineTrigger,
	nextTriggers []storeroutines.RoutineTrigger,
) error {
	if r.triggers == nil {
		return nil
	}
	kept := make(map[string]struct{}, len(nextTriggers))
	for _, tr := range nextTriggers {
		kept[tr.ID] = struct{}{}
	}
	for _, old := range curTriggers {
		if _, ok := kept[old.ID]; ok {
			continue
		}
		if err := r.triggers.Delete(ctx, old.ID); err != nil && !errors.Is(err, ports.ErrNotFound) {
			return err
		}
	}
	for _, tr := range nextTriggers {
		tr.AccountID = acct
		tr.RoutineID = routineID
		if err := r.triggers.Put(ctx, tr); err != nil {
			return err
		}
	}
	return nil
}

// syncRoutineStepsTx updates preserved step IDs in place (never deleting them,
// so existing routine_step_runs.step_id foreign keys remain intact) and deletes
// only removed step IDs (along with their dependent routine_step_runs) inside
// the active transaction.
func syncRoutineStepsTx(
	ctx context.Context,
	r txRepos,
	acct string,
	routineID string,
	curSteps []prodcapstore.RoutineStep,
	nextSteps []prodcapstore.RoutineStep,
) error {
	if r.steps == nil {
		return nil
	}
	keptIDs := make(map[string]struct{}, len(nextSteps))
	for _, st := range nextSteps {
		keptIDs[st.ID] = struct{}{}
	}

	removedIDs := make(map[string]struct{})
	curByID := make(map[string]prodcapstore.RoutineStep, len(curSteps))
	for _, old := range curSteps {
		curByID[old.ID] = old
		if _, ok := keptIDs[old.ID]; !ok {
			removedIDs[old.ID] = struct{}{}
		}
	}

	// 1. Delete dependent routine_step_runs for removed step IDs first, then delete removed steps.
	if len(removedIDs) > 0 && r.stepRuns != nil {
		if err := deleteStepRunsForSteps(ctx, r.stepRuns, routineID, removedIDs); err != nil {
			return err
		}
	}
	for _, old := range curSteps {
		if _, removed := removedIDs[old.ID]; !removed {
			continue
		}
		if err := r.steps.Delete(ctx, old.ID); err != nil && !errors.Is(err, ports.ErrNotFound) {
			return err
		}
	}

	// 2. Avoid UNIQUE(account_id, routine_id, step_key) collisions when any
	// incoming step takes over a step_key currently held by a different preserved step.
	desiredOwner := make(map[string]string, len(nextSteps))
	for _, st := range nextSteps {
		desiredOwner[st.StepKey] = st.ID
	}
	for _, old := range curSteps {
		if _, removed := removedIDs[old.ID]; removed {
			continue
		}
		if nextOwner, taken := desiredOwner[old.StepKey]; taken && nextOwner != old.ID {
			staged := old
			staged.AccountID = acct
			staged.RoutineID = routineID
			staged.StepKey = "__swap_" + old.ID
			if err := r.steps.Put(ctx, staged); err != nil {
				return err
			}
		}
	}

	// 3. Upsert preserved and newly created steps in place.
	for _, st := range nextSteps {
		st.AccountID = acct
		st.RoutineID = routineID
		if err := r.steps.Put(ctx, st); err != nil {
			return err
		}
	}
	return nil
}

func deleteStepRunsForSteps(
	ctx context.Context,
	repo ports.Repo[prodcapstore.RoutineStepRun],
	routineID string,
	stepIDs map[string]struct{},
) error {
	cursor := ""
	for {
		page, err := repo.List(ctx, ports.ListOpts{
			Cursor: cursor,
			Limit:  ports.MaxPageLimit,
			Filter: map[string]string{"routine_id": routineID},
		})
		if err != nil {
			return err
		}
		for _, sr := range page.Items {
			if stepIDs != nil {
				if _, ok := stepIDs[sr.StepID]; !ok {
					continue
				}
			}
			if err := repo.Delete(ctx, sr.ID); err != nil && !errors.Is(err, ports.ErrNotFound) {
				return err
			}
		}
		if page.NextCursor == "" {
			return nil
		}
		cursor = page.NextCursor
	}
}

// deleteRoutineGraphTx deletes a routine and every dependent child table in
// strict child-first foreign-key order inside ONE single transaction:
//  1. routine_step_runs
//  2. routine_steps
//  3. webhook_endpoints
//  4. routine_items
//  5. routine_triggers
//  6. routine_runs
//  7. routines
func deleteRoutineGraphTx(ctx context.Context, r txRepos, routineID string) error {
	// 1. routine_step_runs (FK -> routine_steps.id)
	if r.stepRuns != nil {
		if err := deleteStepRunsForSteps(ctx, r.stepRuns, routineID, nil); err != nil {
			return err
		}
	}

	// 2. routine_steps (FK -> routines.id)
	if r.steps != nil {
		steps, err := listStepsFromRepo(ctx, r.steps, routineID)
		if err != nil {
			return err
		}
		for _, st := range steps {
			if err := r.steps.Delete(ctx, st.ID); err != nil && !errors.Is(err, ports.ErrNotFound) {
				return err
			}
		}
	}

	// 3. webhook_endpoints (FK -> routines.id; cloud Postgres)
	if r.webhooks != nil {
		hasTable := true
		if r.webhooksAvailable != nil {
			var err error
			hasTable, err = r.webhooksAvailable(ctx)
			if err != nil {
				return err
			}
		}
		if hasTable {
			cursor := ""
			for {
				page, err := r.webhooks.List(ctx, ports.ListOpts{
					Cursor: cursor,
					Limit:  ports.MaxPageLimit,
					Filter: map[string]string{"routine_id": routineID},
				})
				if err != nil {
					return err
				}
				for _, wh := range page.Items {
					if err := r.webhooks.Delete(ctx, wh.ID); err != nil && !errors.Is(err, ports.ErrNotFound) {
						return err
					}
				}
				if page.NextCursor == "" {
					break
				}
				cursor = page.NextCursor
			}
		}
	}

	// 4. routine_items (routine_id scoped)
	if r.items != nil {
		cursor := ""
		for {
			page, err := r.items.List(ctx, ports.ListOpts{
				Cursor: cursor,
				Limit:  ports.MaxPageLimit,
				Filter: map[string]string{"routine_id": routineID},
			})
			if err != nil {
				return err
			}
			for _, item := range page.Items {
				id := storeroutines.FormatRoutineItemID(item.RoutineID, item.ItemKey)
				if err := r.items.Delete(ctx, id); err != nil && !errors.Is(err, ports.ErrNotFound) {
					return err
				}
			}
			if page.NextCursor == "" {
				break
			}
			cursor = page.NextCursor
		}
	}

	// 5. routine_triggers (FK -> routines.id)
	triggers, err := listTriggersFromRepo(ctx, r.triggers, routineID)
	if err != nil {
		return err
	}
	for _, tr := range triggers {
		if err := r.triggers.Delete(ctx, tr.ID); err != nil && !errors.Is(err, ports.ErrNotFound) {
			return err
		}
	}

	// 6. routine_runs (FK -> routines.id)
	cursor := ""
	for {
		page, err := r.runs.List(ctx, ports.ListOpts{
			Cursor: cursor,
			Limit:  ports.MaxPageLimit,
			Filter: map[string]string{"routine_id": routineID},
		})
		if err != nil {
			return err
		}
		for _, run := range page.Items {
			if err := r.runs.Delete(ctx, run.FireID); err != nil && !errors.Is(err, ports.ErrNotFound) {
				return err
			}
		}
		if page.NextCursor == "" {
			break
		}
		cursor = page.NextCursor
	}

	// 7. routines (parent row)
	if err := r.routines.Delete(ctx, routineID); err != nil && !errors.Is(err, ports.ErrNotFound) {
		return err
	}
	return nil
}

// --- Hardened device lease + unrevoked fallback resolution ---

// DevicesLeaseConfig configures NewDevicesLeaseResolver for cloud-side device
// resolution with strict revocation checks and paired-device fallbacks.
type DevicesLeaseConfig struct {
	Leases    ports.BotLeaseRepo[storedevices.BotLease]
	Devices   ports.DeviceRepo[storedevices.Device]
	Bots      BotReader
	Computers ports.ComputerRepo[storecomputers.Computer]
	Clock     ports.Clock
}

type devicesLeaseAdapter struct {
	leases    ports.BotLeaseRepo[storedevices.BotLease]
	devices   ports.DeviceRepo[storedevices.Device]
	bots      BotReader
	computers ports.ComputerRepo[storecomputers.Computer]
	clock     ports.Clock
}

// NewDevicesLeaseResolver constructs a LeaseResolver that:
//  1. Resolves active bot_leases rows while rejecting missing or revoked devices.
//  2. Falls back to bots.computer_id -> computers.device_id (unrevoked) when no
//     valid lease exists.
//  3. Falls back to an active unrevoked host device (desktop/server, then
//     companion) via devices.List(revoked="false") when no computer binding exists.
//  4. Returns ports.ErrNotFound when zero unrevoked devices exist.
func NewDevicesLeaseResolver(cfg DevicesLeaseConfig) LeaseResolver {
	return devicesLeaseAdapter{
		leases:    cfg.Leases,
		devices:   cfg.Devices,
		bots:      cfg.Bots,
		computers: cfg.Computers,
		clock:     cfg.Clock,
	}
}

func (a devicesLeaseAdapter) ResolveLease(ctx context.Context, botID string) (DeviceLease, error) {
	clk := a.clock
	if clk == nil {
		clk = ports.RealClock{}
	}
	now := clk.Now().UTC()

	// 1. Active lease table lookup — verify device exists and is NOT revoked.
	if a.leases != nil {
		lease, err := a.leases.Get(ctx, botID)
		if err == nil {
			if a.isDeviceUnrevoked(ctx, lease.DeviceID) {
				return DeviceLease{
					DeviceID: lease.DeviceID,
					Fence:    lease.Fence,
					Online:   lease.ExpiresAt.After(now),
				}, nil
			}
			// Leased device is revoked or missing: never route/queue onto it; fall back below.
		} else if !errors.Is(err, ports.ErrNotFound) {
			return DeviceLease{}, err
		}
	}

	// 2. Fallback via bots.computer_id -> computers.device_id (unrevoked).
	var botRow *storebots.Bot
	if a.bots != nil {
		b, err := a.bots.Get(ctx, botID)
		if err == nil {
			botRow = &b
			if b.ComputerID != nil && strings.TrimSpace(*b.ComputerID) != "" && a.computers != nil {
				comp, cErr := a.computers.Get(ctx, strings.TrimSpace(*b.ComputerID))
				if cErr == nil && comp.DeviceID != nil && strings.TrimSpace(*comp.DeviceID) != "" {
					devID := strings.TrimSpace(*comp.DeviceID)
					if a.isDeviceUnrevoked(ctx, devID) {
						return DeviceLease{
							DeviceID: devID,
							Fence:    0,
							Online:   false,
						}, nil
					}
				} else if cErr != nil && !errors.Is(cErr, ports.ErrNotFound) {
					return DeviceLease{}, cErr
				}
			}
		} else if !errors.Is(err, ports.ErrNotFound) {
			return DeviceLease{}, err
		}
	}

	// 3. Fallback to an active unrevoked host device in the tenant (revoked="false").
	if a.devices != nil {
		dev, found, err := a.findFallbackHostDevice(ctx, botRow)
		if err != nil {
			return DeviceLease{}, err
		}
		if found {
			return DeviceLease{
				DeviceID: dev.ID,
				Fence:    0,
				Online:   false,
			}, nil
		}
	}

	return DeviceLease{}, ports.ErrNotFound
}

func (a devicesLeaseAdapter) isDeviceUnrevoked(ctx context.Context, deviceID string) bool {
	deviceID = strings.TrimSpace(deviceID)
	if deviceID == "" {
		return false
	}
	if a.devices == nil {
		return true
	}
	dev, err := a.devices.Get(ctx, deviceID)
	if err != nil || dev.RevokedAt != nil {
		return false
	}
	return true
}

func (a devicesLeaseAdapter) findFallbackHostDevice(ctx context.Context, bot *storebots.Bot) (storedevices.Device, bool, error) {
	var bestHost *storedevices.Device
	var bestAny *storedevices.Device
	preferCompanion := bot != nil && strings.EqualFold(strings.TrimSpace(bot.Placement), "computer")

	cursor := ""
	for {
		page, err := a.devices.List(ctx, ports.ListOpts{
			Cursor: cursor,
			Limit:  ports.MaxPageLimit,
			Filter: map[string]string{"revoked": "false"},
		})
		if err != nil {
			return storedevices.Device{}, false, err
		}
		for i := range page.Items {
			dev := page.Items[i]
			if dev.RevokedAt != nil {
				continue
			}
			isHost := dev.Kind == storedevices.DeviceKindDesktop || dev.Kind == storedevices.DeviceKindServer
			if preferCompanion {
				if dev.Kind == storedevices.DeviceKindCompanion && (bestHost == nil || deviceBetter(dev, *bestHost)) {
					d := dev
					bestHost = &d
				}
			} else if isHost {
				if bestHost == nil || deviceBetter(dev, *bestHost) {
					d := dev
					bestHost = &d
				}
			}
			if bestAny == nil || deviceBetter(dev, *bestAny) {
				d := dev
				bestAny = &d
			}
		}
		if page.NextCursor == "" {
			break
		}
		cursor = page.NextCursor
	}

	if bestHost != nil {
		return *bestHost, true, nil
	}
	if bestAny != nil {
		return *bestAny, true, nil
	}
	return storedevices.Device{}, false, nil
}

func deviceBetter(a, b storedevices.Device) bool {
	if a.LastSeenAt != nil && b.LastSeenAt == nil {
		return true
	}
	if a.LastSeenAt == nil && b.LastSeenAt != nil {
		return false
	}
	if a.LastSeenAt != nil && b.LastSeenAt != nil && !a.LastSeenAt.Equal(*b.LastSeenAt) {
		return a.LastSeenAt.After(*b.LastSeenAt)
	}
	return a.ID < b.ID
}

// isTerminalFireOutcome returns true only for finished, non-retryable fire
// outcomes. Non-terminal states (pending, dispatched, fired, queued, running)
// and transient failures (failed) return false so command redelivery can retry.
func isTerminalFireOutcome(status string) bool {
	switch fire.RunStatus(strings.TrimSpace(status)) {
	case fire.StatusDone,
		fire.StatusNoChanges,
		fire.StatusCoalesced,
		fire.StatusSkipped,
		fire.StatusSkippedLate,
		fire.StatusCancelled:
		return true
	default:
		return false
	}
}
