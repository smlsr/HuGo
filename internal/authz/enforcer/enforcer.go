// Package enforcer implements HUGO's tenant-scoped Casbin authorization
// enforcer, GORM persistence adapter over `casbin_rule`, PostgreSQL
// LISTEN/NOTIFY multi-replica policy reload watcher, OpenAPI `x-authz` HTTP
// enforcement middleware, and `GET /api/v1/me` + `GET /api/v1/me/permissions`
// handlers (docs/spec/AUTH-TENANCY.md, ticket AUTH-ENFORCER).
//
// All authorization decisions flow exclusively through a single
// `*casbin.SyncedEnforcer` backed by `config/casbin/model.conf` and the
// `casbin_rule` table. No role checks are written in Go code.
package enforcer

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"log/slog"
	"regexp"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/casbin/casbin/v2"
	"github.com/casbin/casbin/v2/model"
	"github.com/casbin/casbin/v2/persist"
	"github.com/jackc/pgx/v5"
	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/metric"
	"gorm.io/gorm"

	casbinconfig "github.com/hugo-ai/hugo/config/casbin"
	"github.com/hugo-ai/hugo/internal/cloud/app"
	corestore "github.com/hugo-ai/hugo/internal/store/core"
	"github.com/hugo-ai/hugo/internal/telemetry"
	"github.com/hugo-ai/hugo/pkg/ports"
)

const (
	// DefaultNotifyChannel is the PostgreSQL LISTEN/NOTIFY channel used to
	// broadcast Casbin policy and grant changes across API replicas.
	DefaultNotifyChannel = "hugo_casbin_policy"

	// PlatformDomain is the Casbin domain for platform-wide operator rules.
	PlatformDomain = "*"

	// AccountDomainPrefix prefixes tenant account identifiers in Casbin domains
	// (`acct:<account_id>` per docs/spec/AUTH-TENANCY.md §1).
	AccountDomainPrefix = "acct:"

	// UserSubjectPrefix prefixes user identifiers in Casbin subjects
	// (`user:<user_id>` per docs/spec/AUTH-TENANCY.md §5).
	UserSubjectPrefix = "user:"

	defaultReconnectMinDelay = 100 * time.Millisecond
	defaultReconnectMaxDelay = 2 * time.Second
	coldReloadMinInterval    = time.Second
)

var safePGChannelRe = regexp.MustCompile(`^[a-zA-Z_][a-zA-Z0-9_]{0,62}$`)

// Permission represents one allowed `(obj, act)` capability pair returned by
// `GET /api/v1/me/permissions`.
type Permission struct {
	Obj string `json:"obj"`
	Act string `json:"act"`
}

// DomainForAccount formats an account identifier as a Casbin tenant domain
// (`acct:<account_id>`). Values already carrying the `acct:` prefix or `*` are
// normalized cleanly.
func DomainForAccount(accountID string) string {
	trimmed := strings.TrimSpace(accountID)
	if trimmed == "" {
		return ""
	}
	if trimmed == PlatformDomain || strings.HasPrefix(trimmed, AccountDomainPrefix) {
		return trimmed
	}
	return AccountDomainPrefix + trimmed
}

// AccountFromDomain extracts the account identifier from a Casbin domain
// formatted as `acct:<account_id>`, returning empty string for non-tenant
// domains such as `*`.
func AccountFromDomain(dom string) string {
	trimmed := strings.TrimSpace(dom)
	if !strings.HasPrefix(trimmed, AccountDomainPrefix) {
		return ""
	}
	return strings.TrimSpace(strings.TrimPrefix(trimmed, AccountDomainPrefix))
}

// SubjectForUser formats a user identifier as a Casbin subject (`user:<id>`).
func SubjectForUser(userID string) string {
	trimmed := strings.TrimSpace(userID)
	if trimmed == "" {
		return ""
	}
	if strings.HasPrefix(trimmed, UserSubjectPrefix) {
		return trimmed
	}
	return UserSubjectPrefix + trimmed
}

// Watcher extends Casbin's persist.Watcher with optional lifecycle control for
// background listeners such as PostgresWatcher.
type Watcher interface {
	persist.Watcher
}

// LifecycleWatcher is an optional interface implemented by watchers that run a
// background subscription loop (such as PostgresWatcher).
type LifecycleWatcher interface {
	Watcher
	Start(ctx context.Context) error
}

// Config configures a Casbin Enforcer backed by GORM over `casbin_rule`.
type Config struct {
	// DB is the required GORM database handle pointing at a schema containing
	// the `casbin_rule` table (PostgreSQL 17 or pure-Go SQLite).
	DB *gorm.DB

	// ModelText overrides the embedded config/casbin/model.conf when non-empty.
	ModelText string

	// Watcher overrides the default watcher. If nil and PostgresDSN is set,
	// New constructs a PostgresWatcher on NotifyChannel.
	Watcher Watcher

	// PostgresDSN enables automatic PostgresWatcher construction when Watcher
	// is nil and DB uses the PostgreSQL dialect.
	PostgresDSN string

	// NotifyChannel is the PostgreSQL LISTEN/NOTIFY channel name. Defaults to
	// DefaultNotifyChannel ("hugo_casbin_policy").
	NotifyChannel string

	// Logger receives structured `auth.auth_enforcer` events without tokens,
	// secrets, passwords, message content, or emails on auth refusal.
	Logger *slog.Logger

	// DecisionsCounter records `hugo.authz.decisions` measurements. When unset,
	// Enforcer initializes one from MeterProvider (or otel.GetMeterProvider()).
	DecisionsCounter telemetry.Int64Counter

	// AuthDecisionsCounter records `hugo.auth.decisions` measurements for
	// `flow="casbin_authz"`. When unset, Enforcer initializes one from
	// MeterProvider (or otel.GetMeterProvider()).
	AuthDecisionsCounter telemetry.Int64Counter

	// MeterProvider optionally provides the OTel MeterProvider used to create
	// `hugo.authz.decisions` and `hugo.auth.decisions` when counters are unset.
	MeterProvider metric.MeterProvider

	// Clock supplies timestamps for reload throttling and diagnostics.
	Clock ports.Clock

	// LazyLoad defers fatal LoadPolicy errors during construction (used by
	// composition-root WireApp alongside corestore.OpenLazy when Postgres may
	// not yet be reachable before /readyz turns green).
	LazyLoad bool
}

// Enforcer wraps a single thread-safe `*casbin.SyncedEnforcer` with HUGO's
// GORM adapter, LISTEN/NOTIFY watcher, OTel decision counter, and structured
// logger. It implements `app.Enforcer`.
type Enforcer struct {
	synced        *casbin.SyncedEnforcer
	adapter       *GORMAdapter
	watcher       Watcher
	logger        *slog.Logger
	decisions     telemetry.Int64Counter
	authDecisions telemetry.Int64Counter
	clock         ports.Clock

	reloadMu       sync.Mutex
	lastColdReload time.Time
	reloadCount    atomic.Int64
	watcherStarted atomic.Bool
	closed         atomic.Bool

	runMu     sync.Mutex
	runCancel context.CancelFunc
	runDone   chan struct{}
}

var _ app.Enforcer = (*Enforcer)(nil)

// New constructs a synchronized Casbin Enforcer backed by cfg.DB, loads all
// rules from `casbin_rule`, and wires any configured or PostgreSQL watcher.
func New(cfg Config) (*Enforcer, error) {
	if cfg.DB == nil {
		return nil, errors.New("authz/enforcer: gorm DB must not be nil")
	}

	modelText := strings.TrimSpace(cfg.ModelText)
	if modelText == "" {
		modelText = casbinconfig.ModelConf
	}
	m, err := model.NewModelFromString(modelText)
	if err != nil {
		return nil, fmt.Errorf("authz/enforcer: parse casbin model: %w", err)
	}

	logger := cfg.Logger
	if logger == nil {
		logger = slog.New(slog.DiscardHandler)
	}
	clk := cfg.Clock
	if clk == nil {
		clk = ports.RealClock{}
	}

	decisions := cfg.DecisionsCounter
	authDecisions := cfg.AuthDecisionsCounter
	mp := cfg.MeterProvider
	if mp == nil {
		mp = otel.GetMeterProvider()
	}
	if decisions.Name() == "" && mp != nil {
		counter, cErr := telemetry.NewAuthzDecisions(mp.Meter(telemetry.InstrumentationName))
		if cErr != nil {
			return nil, fmt.Errorf("authz/enforcer: init hugo.authz.decisions counter: %w", cErr)
		}
		decisions = counter
	}
	if authDecisions.Name() == "" && mp != nil {
		if ac, acErr := telemetry.NewAuthDecisions(mp.Meter(telemetry.InstrumentationName)); acErr == nil {
			authDecisions = ac
		}
	}

	adapter := NewGORMAdapter(cfg.DB)
	var synced *casbin.SyncedEnforcer
	if cfg.LazyLoad {
		synced, err = casbin.NewSyncedEnforcer(m)
		if err != nil {
			return nil, fmt.Errorf("authz/enforcer: create synced enforcer: %w", err)
		}
		synced.SetAdapter(adapter)
	} else {
		synced, err = casbin.NewSyncedEnforcer(m, adapter)
		if err != nil {
			return nil, fmt.Errorf("authz/enforcer: create synced enforcer: %w", err)
		}
	}
	synced.EnableAutoSave(true)
	synced.EnableAutoNotifyWatcher(true)

	// Allow platform-wide `g, user:<id>, role:operator, *` bindings to satisfy
	// requests evaluated in any caller tenant domain (`acct:<id>`) without
	// allowing tenant-scoped `g` bindings (`acct:A`) to match `acct:B` or `*`.
	synced.AddNamedDomainMatchingFunc("g", "platformWildcard", func(str, pattern string) bool {
		return str == pattern || pattern == PlatformDomain
	})

	watcher := cfg.Watcher
	if watcher == nil && strings.TrimSpace(cfg.PostgresDSN) != "" && isPostgresDB(cfg.DB) {
		pw, wErr := NewPostgresWatcher(PostgresWatcherConfig{
			DSN:     cfg.PostgresDSN,
			Channel: cfg.NotifyChannel,
			DB:      cfg.DB,
			Logger:  logger,
		})
		if wErr != nil {
			return nil, fmt.Errorf("authz/enforcer: create postgres watcher: %w", wErr)
		}
		watcher = pw
	}

	e := &Enforcer{
		synced:        synced,
		adapter:       adapter,
		watcher:       watcher,
		logger:        logger,
		decisions:     decisions,
		authDecisions: authDecisions,
		clock:         clk,
	}

	if watcher != nil {
		if err := synced.SetWatcher(watcher); err != nil {
			return nil, fmt.Errorf("authz/enforcer: set watcher: %w", err)
		}
		if err := watcher.SetUpdateCallback(func(_ string) {
			_ = e.ReloadPolicy(context.Background())
		}); err != nil {
			return nil, fmt.Errorf("authz/enforcer: set watcher callback: %w", err)
		}
	}

	if cfg.LazyLoad {
		if loadErr := synced.LoadPolicy(); loadErr != nil {
			e.logEvent(context.Background(), slog.LevelWarn, "", "lazy_initial_load_deferred", "", "")
		}
	}

	return e, nil
}

// NewFromCoreStore constructs an Enforcer over a `*corestore.Store`, enabling
// Postgres LISTEN/NOTIFY automatically when postgresDSN is non-empty on a
// PostgreSQL store.
func NewFromCoreStore(store *corestore.Store, postgresDSN string, opts ...func(*Config)) (*Enforcer, error) {
	if store == nil || store.DB() == nil {
		return nil, errors.New("authz/enforcer: core store must not be nil")
	}
	cfg := Config{
		DB:          store.DB(),
		PostgresDSN: postgresDSN,
	}
	for _, opt := range opts {
		if opt != nil {
			opt(&cfg)
		}
	}
	return New(cfg)
}

// Synced returns the underlying `*casbin.SyncedEnforcer`.
func (e *Enforcer) Synced() *casbin.SyncedEnforcer {
	if e == nil {
		return nil
	}
	return e.synced
}

// ReloadCount returns how many times ReloadPolicy has completed on this replica.
func (e *Enforcer) ReloadCount() int64 {
	if e == nil {
		return 0
	}
	return e.reloadCount.Load()
}

// Enforce evaluates `(sub, dom, obj, act)` through Casbin, increments the
// `hugo.authz.decisions` OTel counter without entity IDs, and logs an
// `auth.auth_enforcer` event.
func (e *Enforcer) Enforce(ctx context.Context, sub, dom, obj, act string) (bool, error) {
	if e == nil || e.synced == nil {
		return false, errors.New("authz/enforcer: enforcer is not initialized")
	}
	if ctx == nil {
		ctx = context.Background()
	}

	sub = strings.TrimSpace(sub)
	dom = strings.TrimSpace(dom)
	obj = strings.TrimSpace(obj)
	act = strings.TrimSpace(act)

	if sub == "" || dom == "" || obj == "" || act == "" {
		e.recordDecision(ctx, dom, obj, act, "deny")
		return false, nil
	}

	e.maybeReloadColdPolicy(ctx)

	allowed, err := e.synced.Enforce(sub, dom, obj, act)
	if err != nil {
		e.recordDecision(ctx, dom, obj, act, "error")
		return false, fmt.Errorf("authz/enforcer: enforce: %w", err)
	}

	outcome := "deny"
	if allowed {
		outcome = "allow"
	}
	e.recordDecision(ctx, dom, obj, act, outcome)
	return allowed, nil
}

// EnforceDomain evaluates `(sub, "acct:"+accountID, obj, act)`.
func (e *Enforcer) EnforceDomain(ctx context.Context, sub, accountID, obj, act string) (bool, error) {
	return e.Enforce(ctx, sub, DomainForAccount(accountID), obj, act)
}

// AllowedPermissions evaluates every distinct `(obj, act)` capability present
// in the loaded policy table through the same Casbin `SyncedEnforcer` and
// returns the sorted list of permitted pairs for `(sub, dom)`.
func (e *Enforcer) AllowedPermissions(ctx context.Context, sub, dom string) ([]Permission, error) {
	if e == nil || e.synced == nil {
		return nil, errors.New("authz/enforcer: enforcer is not initialized")
	}
	if ctx == nil {
		ctx = context.Background()
	}

	sub = strings.TrimSpace(sub)
	dom = strings.TrimSpace(dom)
	if sub == "" || dom == "" {
		return []Permission{}, nil
	}

	e.maybeReloadColdPolicy(ctx)

	policies, err := e.synced.GetPolicy()
	if err != nil {
		return nil, fmt.Errorf("authz/enforcer: read policies: %w", err)
	}

	seen := make(map[Permission]struct{}, len(policies))
	candidates := make([]Permission, 0, len(policies))
	for _, rule := range policies {
		// p = sub, dom, obj, act, eft
		if len(rule) < 4 {
			continue
		}
		pair := Permission{
			Obj: strings.TrimSpace(rule[2]),
			Act: strings.TrimSpace(rule[3]),
		}
		if pair.Obj == "" || pair.Act == "" {
			continue
		}
		if _, dup := seen[pair]; dup {
			continue
		}
		seen[pair] = struct{}{}
		candidates = append(candidates, pair)
	}

	allowed := make([]Permission, 0, len(candidates))
	for _, pair := range candidates {
		ok, enfErr := e.synced.Enforce(sub, dom, pair.Obj, pair.Act)
		if enfErr != nil {
			return nil, fmt.Errorf("authz/enforcer: evaluate permission %s:%s: %w", pair.Obj, pair.Act, enfErr)
		}
		if ok {
			allowed = append(allowed, pair)
		}
	}

	sort.Slice(allowed, func(i, j int) bool {
		if allowed[i].Obj != allowed[j].Obj {
			return allowed[i].Obj < allowed[j].Obj
		}
		return allowed[i].Act < allowed[j].Act
	})
	return allowed, nil
}

// ReloadPolicy reloads all `p` and `g` rows from `casbin_rule` into the
// synchronized in-memory Casbin model.
func (e *Enforcer) ReloadPolicy(ctx context.Context) error {
	if e == nil || e.synced == nil {
		return errors.New("authz/enforcer: enforcer is not initialized")
	}
	if ctx == nil {
		ctx = context.Background()
	}
	if err := e.synced.LoadPolicy(); err != nil {
		e.logEvent(ctx, slog.LevelError, "", "reload_failed", "", "")
		return fmt.Errorf("authz/enforcer: load policy: %w", err)
	}
	e.reloadCount.Add(1)
	e.logEvent(ctx, slog.LevelInfo, "", "policy_reloaded", "", "")
	return nil
}

// AddGroupingPolicy persists `g, sub, role, dom` to `casbin_rule` and notifies
// peer replicas through the configured watcher.
func (e *Enforcer) AddGroupingPolicy(ctx context.Context, sub, role, dom string) (bool, error) {
	if e == nil || e.synced == nil {
		return false, errors.New("authz/enforcer: enforcer is not initialized")
	}
	added, err := e.synced.AddGroupingPolicy(strings.TrimSpace(sub), strings.TrimSpace(role), strings.TrimSpace(dom))
	if err != nil {
		return false, fmt.Errorf("authz/enforcer: add grouping policy: %w", err)
	}
	if added {
		e.logEvent(ctx, slog.LevelInfo, AccountFromDomain(dom), "grant_added", "", "")
	}
	return added, nil
}

// RemoveGroupingPolicy deletes `g, sub, role, dom` from `casbin_rule` and
// notifies peer replicas through the configured watcher.
func (e *Enforcer) RemoveGroupingPolicy(ctx context.Context, sub, role, dom string) (bool, error) {
	if e == nil || e.synced == nil {
		return false, errors.New("authz/enforcer: enforcer is not initialized")
	}
	removed, err := e.synced.RemoveGroupingPolicy(strings.TrimSpace(sub), strings.TrimSpace(role), strings.TrimSpace(dom))
	if err != nil {
		return false, fmt.Errorf("authz/enforcer: remove grouping policy: %w", err)
	}
	if removed {
		e.logEvent(ctx, slog.LevelInfo, AccountFromDomain(dom), "grant_revoked", "", "")
	}
	return removed, nil
}

// AddPolicy persists `p, sub, dom, obj, act, eft` to `casbin_rule` and
// notifies peer replicas through the configured watcher.
func (e *Enforcer) AddPolicy(ctx context.Context, sub, dom, obj, act, eft string) (bool, error) {
	if e == nil || e.synced == nil {
		return false, errors.New("authz/enforcer: enforcer is not initialized")
	}
	added, err := e.synced.AddPolicy(
		strings.TrimSpace(sub),
		strings.TrimSpace(dom),
		strings.TrimSpace(obj),
		strings.TrimSpace(act),
		strings.TrimSpace(eft),
	)
	if err != nil {
		return false, fmt.Errorf("authz/enforcer: add policy: %w", err)
	}
	if added {
		e.logEvent(ctx, slog.LevelInfo, AccountFromDomain(dom), "policy_added", obj, act)
	}
	return added, nil
}

// RemovePolicy deletes `p, sub, dom, obj, act, eft` from `casbin_rule` and
// notifies peer replicas through the configured watcher.
func (e *Enforcer) RemovePolicy(ctx context.Context, sub, dom, obj, act, eft string) (bool, error) {
	if e == nil || e.synced == nil {
		return false, errors.New("authz/enforcer: enforcer is not initialized")
	}
	removed, err := e.synced.RemovePolicy(
		strings.TrimSpace(sub),
		strings.TrimSpace(dom),
		strings.TrimSpace(obj),
		strings.TrimSpace(act),
		strings.TrimSpace(eft),
	)
	if err != nil {
		return false, fmt.Errorf("authz/enforcer: remove policy: %w", err)
	}
	if removed {
		e.logEvent(ctx, slog.LevelInfo, AccountFromDomain(dom), "policy_removed", obj, act)
	}
	return removed, nil
}

// NotifyChange triggers the configured watcher so peer replicas reload policy
// after an out-of-band transactional write to `casbin_rule`.
func (e *Enforcer) NotifyChange(_ context.Context) error {
	if e == nil || e.watcher == nil {
		return nil
	}
	if err := e.watcher.Update(); err != nil {
		return fmt.Errorf("authz/enforcer: notify policy change: %w", err)
	}
	return nil
}

// StartWatcher starts the background watcher loop if the configured watcher
// implements LifecycleWatcher. Calling StartWatcher multiple times is a no-op.
func (e *Enforcer) StartWatcher(ctx context.Context) error {
	if e == nil || e.watcher == nil || e.closed.Load() {
		return nil
	}
	lw, ok := e.watcher.(LifecycleWatcher)
	if !ok {
		return nil
	}
	if !e.watcherStarted.CompareAndSwap(false, true) {
		return nil
	}
	if ctx == nil {
		ctx = context.Background()
	}
	if err := lw.Start(ctx); err != nil {
		e.watcherStarted.Store(false)
		return err
	}
	return nil
}

// RunWatcher runs the watcher lifecycle until ctx is canceled, suitable for
// registration with `app.App.AddRoleRunner`.
func (e *Enforcer) RunWatcher(ctx context.Context) error {
	if e == nil || e.watcher == nil {
		<-ctx.Done()
		return nil
	}
	runCtx, cancel := context.WithCancel(ctx)
	done := make(chan struct{})

	e.runMu.Lock()
	e.runCancel = cancel
	e.runDone = done
	e.runMu.Unlock()

	defer func() {
		cancel()
		close(done)
	}()

	if err := e.StartWatcher(runCtx); err != nil && !errors.Is(err, context.Canceled) {
		e.logEvent(runCtx, slog.LevelWarn, "", "watcher_start_failed", "", "")
	}
	<-runCtx.Done()
	return nil
}

// Close stops the configured watcher and waits for any background runner loop
// to exit cleanly.
func (e *Enforcer) Close(_ context.Context) error {
	if e == nil || !e.closed.CompareAndSwap(false, true) {
		return nil
	}
	e.runMu.Lock()
	cancel := e.runCancel
	done := e.runDone
	e.runMu.Unlock()

	if cancel != nil {
		cancel()
	}
	if e.watcher != nil {
		e.watcher.Close()
	}
	if done != nil {
		<-done
	}
	return nil
}

// maybeReloadColdPolicy performs a bounded reload if the in-memory model holds
// zero `p` rules (for example, when hugo-cloud-api booted before `make seed`
// populated `casbin_rule`). Steady-state requests never hit the database.
func (e *Enforcer) maybeReloadColdPolicy(ctx context.Context) {
	policies, err := e.synced.GetPolicy()
	if err == nil && len(policies) > 0 {
		return
	}
	e.reloadMu.Lock()
	now := e.clock.Now()
	if !e.lastColdReload.IsZero() && now.Sub(e.lastColdReload) < coldReloadMinInterval {
		e.reloadMu.Unlock()
		return
	}
	e.lastColdReload = now
	e.reloadMu.Unlock()

	_ = e.ReloadPolicy(ctx)
}

func (e *Enforcer) recordDecision(ctx context.Context, dom, obj, act, outcome string) {
	if e.decisions.Name() != "" {
		// Metric cardinality rule (OBSERVABILITY.md): NEVER include account_id,
		// user_id, or any entity ID in metric attributes.
		e.decisions.Add(ctx, 1,
			attribute.String("outcome", outcome),
			attribute.String("obj", obj),
			attribute.String("act", act),
		)
	}
	if e.authDecisions.Name() != "" {
		e.authDecisions.Add(ctx, 1,
			attribute.String("flow", "casbin_authz"),
			attribute.String("outcome", outcome),
		)
	}
	lvl := slog.LevelInfo
	if outcome == "error" {
		lvl = slog.LevelError
	}
	e.logEvent(ctx, lvl, AccountFromDomain(dom), outcome, obj, act)
}

func (e *Enforcer) logEvent(ctx context.Context, level slog.Level, accountID, outcome, obj, act string) {
	if e == nil || e.logger == nil {
		return
	}
	attrs := []slog.Attr{
		slog.String("account_id", accountID),
		slog.String("bot_id", ""),
		slog.String("run_id", ""),
		slog.String("outcome", outcome),
	}
	if obj != "" {
		attrs = append(attrs, slog.String("obj", obj))
	}
	if act != "" {
		attrs = append(attrs, slog.String("act", act))
	}
	e.logger.LogAttrs(ctx, level, "auth.auth_enforcer", attrs...)
}

// --- GORM Casbin Adapter (`casbin_rule`) ---

// GORMAdapter implements Casbin's `persist.Adapter` and `persist.BatchAdapter`
// over HUGO's `casbin_rule` table using `*gorm.DB` (supporting both PostgreSQL
// 17 and pure-Go SQLite without pulling extra SQL drivers).
type GORMAdapter struct {
	db *gorm.DB
}

var (
	_ persist.Adapter      = (*GORMAdapter)(nil)
	_ persist.BatchAdapter = (*GORMAdapter)(nil)
)

// NewGORMAdapter returns a Casbin adapter bound to db's `casbin_rule` table.
func NewGORMAdapter(db *gorm.DB) *GORMAdapter {
	return &GORMAdapter{db: db}
}

// LoadPolicy loads every row from `casbin_rule` ordered by id into m.
func (a *GORMAdapter) LoadPolicy(m model.Model) error {
	if a == nil || a.db == nil {
		return errors.New("authz/enforcer: adapter db is nil")
	}
	var rows []corestore.CasbinRule
	if err := a.db.Table((corestore.CasbinRule{}).TableName()).Order("id ASC").Find(&rows).Error; err != nil {
		return fmt.Errorf("authz/enforcer: query casbin_rule: %w", err)
	}
	for i := range rows {
		tokens := casbinRuleToTokens(rows[i])
		if len(tokens) < 2 {
			continue
		}
		if err := persist.LoadPolicyArray(tokens, m); err != nil {
			return fmt.Errorf("authz/enforcer: load policy row id=%d: %w", rows[i].ID, err)
		}
	}
	return nil
}

// SavePolicy replaces all rows in `casbin_rule` with the rules currently in m
// inside a single database transaction.
func (a *GORMAdapter) SavePolicy(m model.Model) error {
	if a == nil || a.db == nil {
		return errors.New("authz/enforcer: adapter db is nil")
	}
	var rows []corestore.CasbinRule
	for _, sec := range []string{"p", "g"} {
		for ptype, ast := range m[sec] {
			if ast == nil {
				continue
			}
			for _, rule := range ast.Policy {
				rows = append(rows, tokensToCasbinRule(ptype, rule))
			}
		}
	}
	return a.db.Transaction(func(tx *gorm.DB) error {
		table := (corestore.CasbinRule{}).TableName()
		if err := tx.Exec("DELETE FROM " + table).Error; err != nil {
			return fmt.Errorf("authz/enforcer: clear casbin_rule: %w", err)
		}
		for i := range rows {
			if err := tx.Table(table).Create(&rows[i]).Error; err != nil {
				return fmt.Errorf("authz/enforcer: insert casbin_rule: %w", err)
			}
		}
		return nil
	})
}

// AddPolicy inserts one rule row into `casbin_rule`.
func (a *GORMAdapter) AddPolicy(_ string, ptype string, rule []string) error {
	if a == nil || a.db == nil {
		return errors.New("authz/enforcer: adapter db is nil")
	}
	row := tokensToCasbinRule(ptype, rule)
	return a.db.Table(row.TableName()).Create(&row).Error
}

// AddPolicies inserts multiple rule rows inside a single transaction.
func (a *GORMAdapter) AddPolicies(_ string, ptype string, rules [][]string) error {
	if a == nil || a.db == nil {
		return errors.New("authz/enforcer: adapter db is nil")
	}
	if len(rules) == 0 {
		return nil
	}
	return a.db.Transaction(func(tx *gorm.DB) error {
		table := (corestore.CasbinRule{}).TableName()
		for _, rule := range rules {
			row := tokensToCasbinRule(ptype, rule)
			if err := tx.Table(table).Create(&row).Error; err != nil {
				return err
			}
		}
		return nil
	})
}

// RemovePolicy deletes rows matching `(ptype, rule...)` from `casbin_rule`.
func (a *GORMAdapter) RemovePolicy(_ string, ptype string, rule []string) error {
	if a == nil || a.db == nil {
		return errors.New("authz/enforcer: adapter db is nil")
	}
	return deleteMatchingRule(a.db, ptype, rule)
}

// RemovePolicies deletes multiple matching rules inside a single transaction.
func (a *GORMAdapter) RemovePolicies(_ string, ptype string, rules [][]string) error {
	if a == nil || a.db == nil {
		return errors.New("authz/enforcer: adapter db is nil")
	}
	if len(rules) == 0 {
		return nil
	}
	return a.db.Transaction(func(tx *gorm.DB) error {
		for _, rule := range rules {
			if err := deleteMatchingRule(tx, ptype, rule); err != nil {
				return err
			}
		}
		return nil
	})
}

// RemoveFilteredPolicy deletes rows matching non-empty fieldValues starting at
// fieldIndex (`v0`..`v5`).
func (a *GORMAdapter) RemoveFilteredPolicy(_ string, ptype string, fieldIndex int, fieldValues ...string) error {
	if a == nil || a.db == nil {
		return errors.New("authz/enforcer: adapter db is nil")
	}
	q := a.db.Table((corestore.CasbinRule{}).TableName()).Where("ptype = ?", ptype)
	cols := []string{"v0", "v1", "v2", "v3", "v4", "v5"}
	for idx, col := range cols {
		if fieldIndex <= idx && idx < fieldIndex+len(fieldValues) {
			val := fieldValues[idx-fieldIndex]
			if val != "" {
				q = q.Where(col+" = ?", val)
			}
		}
	}
	return q.Delete(&corestore.CasbinRule{}).Error
}

func deleteMatchingRule(db *gorm.DB, ptype string, rule []string) error {
	q := db.Table((corestore.CasbinRule{}).TableName()).Where("ptype = ?", ptype)
	cols := []string{"v0", "v1", "v2", "v3", "v4", "v5"}
	for i, col := range cols {
		if i < len(rule) && rule[i] != "" {
			q = q.Where(col+" = ?", rule[i])
		} else {
			q = q.Where("(" + col + " IS NULL OR " + col + " = '')")
		}
	}
	return q.Delete(&corestore.CasbinRule{}).Error
}

func casbinRuleToTokens(row corestore.CasbinRule) []string {
	ptype := strings.TrimSpace(row.PType)
	if ptype == "" {
		return nil
	}
	vals := [6]string{
		derefTrim(row.V0),
		derefTrim(row.V1),
		derefTrim(row.V2),
		derefTrim(row.V3),
		derefTrim(row.V4),
		derefTrim(row.V5),
	}
	last := -1
	for i := len(vals) - 1; i >= 0; i-- {
		if vals[i] != "" {
			last = i
			break
		}
	}
	if last < 0 {
		return nil
	}
	tokens := make([]string, 0, last+2)
	tokens = append(tokens, ptype)
	for i := 0; i <= last; i++ {
		tokens = append(tokens, vals[i])
	}
	return tokens
}

func tokensToCasbinRule(ptype string, rule []string) corestore.CasbinRule {
	row := corestore.CasbinRule{PType: strings.TrimSpace(ptype)}
	setPtr := func(idx int) *string {
		if idx >= len(rule) {
			return nil
		}
		v := strings.TrimSpace(rule[idx])
		if v == "" {
			return nil
		}
		return &v
	}
	row.V0 = setPtr(0)
	row.V1 = setPtr(1)
	row.V2 = setPtr(2)
	row.V3 = setPtr(3)
	row.V4 = setPtr(4)
	row.V5 = setPtr(5)
	return row
}

func derefTrim(p *string) string {
	if p == nil {
		return ""
	}
	return strings.TrimSpace(*p)
}

func isPostgresDB(db *gorm.DB) bool {
	if db == nil || db.Dialector == nil {
		return false
	}
	return strings.EqualFold(db.Dialector.Name(), "postgres")
}

// --- PostgreSQL LISTEN/NOTIFY Watcher ---

// PostgresWatcherConfig configures PostgresWatcher.
type PostgresWatcherConfig struct {
	// DSN is the PostgreSQL connection string for the dedicated LISTEN
	// connection.
	DSN string
	// Channel is the PostgreSQL NOTIFY channel name (defaults to
	// DefaultNotifyChannel).
	Channel string
	// DB is an optional GORM handle used to send `SELECT pg_notify($1, $2)`
	// without opening a transient connection on Update().
	DB *gorm.DB
	// Logger receives watcher diagnostic events (never logs DSN secrets).
	Logger *slog.Logger
	// InstanceID overrides the unique replica identifier used to skip
	// self-originated NOTIFY echoes.
	InstanceID string
	// ReconnectMinDelay / ReconnectMaxDelay bound retry backoff after a dropped
	// LISTEN connection.
	ReconnectMinDelay time.Duration
	ReconnectMaxDelay time.Duration
}

// PostgresWatcher implements `persist.Watcher` and `LifecycleWatcher` using
// PostgreSQL `LISTEN` / `pg_notify` so every API replica reloads its Casbin
// model within milliseconds of a policy or grant change.
type PostgresWatcher struct {
	dsn               string
	channel           string
	db                *gorm.DB
	logger            *slog.Logger
	instanceID        string
	reconnectMinDelay time.Duration
	reconnectMaxDelay time.Duration

	cbMu     sync.RWMutex
	callback func(string)

	stateMu sync.Mutex
	started bool
	closed  bool
	cancel  context.CancelFunc
	done    chan struct{}
}

var (
	_ persist.Watcher  = (*PostgresWatcher)(nil)
	_ LifecycleWatcher = (*PostgresWatcher)(nil)
)

// NewPostgresWatcher validates cfg and constructs a PostgresWatcher. Call
// Start(ctx) to begin listening for notifications.
func NewPostgresWatcher(cfg PostgresWatcherConfig) (*PostgresWatcher, error) {
	dsn := strings.TrimSpace(cfg.DSN)
	if dsn == "" {
		return nil, errors.New("authz/enforcer: postgres watcher requires a non-empty DSN")
	}
	channel := strings.TrimSpace(cfg.Channel)
	if channel == "" {
		channel = DefaultNotifyChannel
	}
	if !safePGChannelRe.MatchString(channel) {
		return nil, fmt.Errorf("authz/enforcer: invalid postgres notify channel %q", channel)
	}
	logger := cfg.Logger
	if logger == nil {
		logger = slog.New(slog.DiscardHandler)
	}
	instanceID := strings.TrimSpace(cfg.InstanceID)
	if instanceID == "" {
		instanceID = newRandomID()
	}
	minDelay := cfg.ReconnectMinDelay
	if minDelay <= 0 {
		minDelay = defaultReconnectMinDelay
	}
	maxDelay := cfg.ReconnectMaxDelay
	if maxDelay <= 0 {
		maxDelay = defaultReconnectMaxDelay
	}
	if maxDelay < minDelay {
		maxDelay = minDelay
	}

	return &PostgresWatcher{
		dsn:               dsn,
		channel:           channel,
		db:                cfg.DB,
		logger:            logger,
		instanceID:        instanceID,
		reconnectMinDelay: minDelay,
		reconnectMaxDelay: maxDelay,
	}, nil
}

// Channel returns the PostgreSQL LISTEN/NOTIFY channel name.
func (w *PostgresWatcher) Channel() string { return w.channel }

// SetUpdateCallback registers the callback invoked when another replica
// publishes a notification on Channel.
func (w *PostgresWatcher) SetUpdateCallback(cb func(string)) error {
	w.cbMu.Lock()
	w.callback = cb
	w.cbMu.Unlock()
	return nil
}

// Update broadcasts a policy-change notification via PostgreSQL `pg_notify`.
func (w *PostgresWatcher) Update() error {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	if w.db != nil && isPostgresDB(w.db) {
		if err := w.db.WithContext(ctx).Exec("SELECT pg_notify(?, ?)", w.channel, w.instanceID).Error; err != nil {
			return fmt.Errorf("authz/enforcer: pg_notify failed: %w", err)
		}
		return nil
	}

	conn, err := pgx.Connect(ctx, w.dsn)
	if err != nil {
		return errors.New("authz/enforcer: pg_notify connect failed")
	}
	defer func() { _ = conn.Close(ctx) }()
	if _, err := conn.Exec(ctx, "SELECT pg_notify($1, $2)", w.channel, w.instanceID); err != nil {
		return fmt.Errorf("authz/enforcer: pg_notify exec failed: %w", err)
	}
	return nil
}

// Start opens a dedicated PostgreSQL connection, executes `LISTEN <channel>`,
// and dispatches incoming notifications to the registered callback in a
// background goroutine until ctx is canceled or Close is called. If the initial
// connection fails (e.g. Postgres is still warming up), the goroutine retries
// with bounded backoff.
func (w *PostgresWatcher) Start(ctx context.Context) error {
	if ctx == nil {
		ctx = context.Background()
	}

	w.stateMu.Lock()
	if w.closed {
		w.stateMu.Unlock()
		return errors.New("authz/enforcer: postgres watcher is closed")
	}
	if w.started {
		w.stateMu.Unlock()
		return nil
	}
	loopCtx, cancel := context.WithCancel(ctx)
	done := make(chan struct{})
	w.started = true
	w.cancel = cancel
	w.done = done
	w.stateMu.Unlock()

	// Attempt an immediate LISTEN handshake so callers starting against a live
	// database receive notifications right after Start returns.
	initialConn, initialErr := w.connectAndListen(loopCtx)
	if initialErr != nil {
		w.logger.LogAttrs(loopCtx, slog.LevelWarn, "auth.auth_enforcer",
			slog.String("account_id", ""),
			slog.String("bot_id", ""),
			slog.String("run_id", ""),
			slog.String("outcome", "watcher_connect_retry"),
		)
	}

	go w.listenLoop(loopCtx, initialConn, done)
	return nil
}

func (w *PostgresWatcher) connectAndListen(ctx context.Context) (*pgx.Conn, error) {
	connCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()

	conn, err := pgx.Connect(connCtx, w.dsn)
	if err != nil {
		return nil, errors.New("authz/enforcer: connect postgres listener failed")
	}
	if _, err := conn.Exec(connCtx, "LISTEN "+w.channel); err != nil {
		_ = conn.Close(context.Background())
		return nil, fmt.Errorf("authz/enforcer: LISTEN %s failed: %w", w.channel, err)
	}
	return conn, nil
}

func (w *PostgresWatcher) listenLoop(ctx context.Context, conn *pgx.Conn, done chan struct{}) {
	defer close(done)
	defer func() {
		if conn != nil {
			_ = conn.Close(context.Background())
		}
	}()

	backoff := w.reconnectMinDelay
	for {
		if ctx.Err() != nil {
			return
		}
		if conn == nil {
			var err error
			conn, err = w.connectAndListen(ctx)
			if err != nil {
				timer := time.NewTimer(backoff)
				select {
				case <-ctx.Done():
					timer.Stop()
					return
				case <-timer.C:
				}
				backoff *= 2
				if backoff > w.reconnectMaxDelay {
					backoff = w.reconnectMaxDelay
				}
				continue
			}
			backoff = w.reconnectMinDelay
			// After a reconnect, reload once in case notifications arrived while
			// disconnected.
			w.dispatchCallback("reconnected")
		}

		notif, err := conn.WaitForNotification(ctx)
		if err != nil {
			_ = conn.Close(context.Background())
			conn = nil
			if ctx.Err() != nil {
				return
			}
			w.logger.LogAttrs(ctx, slog.LevelWarn, "auth.auth_enforcer",
				slog.String("account_id", ""),
				slog.String("bot_id", ""),
				slog.String("run_id", ""),
				slog.String("outcome", "watcher_reconnecting"),
			)
			continue
		}
		if notif != nil && notif.Payload != w.instanceID {
			w.dispatchCallback(notif.Payload)
		}
	}
}

func (w *PostgresWatcher) dispatchCallback(payload string) {
	w.cbMu.RLock()
	cb := w.callback
	w.cbMu.RUnlock()
	if cb != nil {
		cb(payload)
	}
}

// Close stops the listener goroutine and releases the PostgreSQL connection.
func (w *PostgresWatcher) Close() {
	w.stateMu.Lock()
	if w.closed {
		w.stateMu.Unlock()
		return
	}
	w.closed = true
	cancel := w.cancel
	done := w.done
	w.stateMu.Unlock()

	if cancel != nil {
		cancel()
	}
	if done != nil {
		<-done
	}
	w.cbMu.Lock()
	w.callback = nil
	w.cbMu.Unlock()
}

// --- In-Process Pub/Sub Watcher Hub (for multi-replica SQLite / hermetic tests) ---

// MemoryWatcherHub broadcasts policy-change notifications across multiple
// in-process Enforcer replicas sharing a database (such as SQLite in hermetic
// tests) using the exact same `persist.Watcher` callback flow as
// PostgresWatcher.
type MemoryWatcherHub struct {
	mu       sync.RWMutex
	watchers map[*memoryWatcher]struct{}
}

// NewMemoryWatcherHub creates an in-process multi-replica watcher hub.
func NewMemoryWatcherHub() *MemoryWatcherHub {
	return &MemoryWatcherHub{
		watchers: make(map[*memoryWatcher]struct{}),
	}
}

// NewWatcher registers a new replica watcher on h.
func (h *MemoryWatcherHub) NewWatcher() Watcher {
	w := &memoryWatcher{
		hub:        h,
		instanceID: newRandomID(),
	}
	h.mu.Lock()
	h.watchers[w] = struct{}{}
	h.mu.Unlock()
	return w
}

func (h *MemoryWatcherHub) broadcast(sender *memoryWatcher) {
	h.mu.RLock()
	targets := make([]func(string), 0, len(h.watchers))
	for w := range h.watchers {
		if w == sender {
			continue
		}
		if cb := w.getCallback(); cb != nil {
			targets = append(targets, cb)
		}
	}
	h.mu.RUnlock()

	for _, cb := range targets {
		go cb(sender.instanceID)
	}
}

func (h *MemoryWatcherHub) remove(w *memoryWatcher) {
	h.mu.Lock()
	delete(h.watchers, w)
	h.mu.Unlock()
}

type memoryWatcher struct {
	hub        *MemoryWatcherHub
	instanceID string

	mu       sync.RWMutex
	callback func(string)
	closed   bool
}

func (w *memoryWatcher) SetUpdateCallback(cb func(string)) error {
	w.mu.Lock()
	if !w.closed {
		w.callback = cb
	}
	w.mu.Unlock()
	return nil
}

func (w *memoryWatcher) getCallback() func(string) {
	w.mu.RLock()
	defer w.mu.RUnlock()
	if w.closed {
		return nil
	}
	return w.callback
}

func (w *memoryWatcher) Update() error {
	if w.hub == nil {
		return nil
	}
	w.hub.broadcast(w)
	return nil
}

func (w *memoryWatcher) Close() {
	w.mu.Lock()
	w.closed = true
	w.callback = nil
	w.mu.Unlock()
	if w.hub != nil {
		w.hub.remove(w)
	}
}

func newRandomID() string {
	var b [8]byte
	if _, err := rand.Read(b[:]); err != nil {
		return fmt.Sprintf("inst-%d", time.Now().UnixNano())
	}
	return hex.EncodeToString(b[:])
}
