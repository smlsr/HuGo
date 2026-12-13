// Ticket: CAP-TASK-TRANSFER-ATTACH-03
package transfer_test

import (
	"bytes"
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"maps"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/go-chi/chi/v5"
	_ "modernc.org/sqlite"

	"github.com/hugo-ai/hugo/api/gen"
	"github.com/hugo-ai/hugo/internal/agent/contextasm"
	"github.com/hugo-ai/hugo/internal/agent/park"
	attpkg "github.com/hugo-ai/hugo/internal/attachments"
	"github.com/hugo-ai/hugo/internal/authz/enforcer"
	authzload "github.com/hugo-ai/hugo/internal/authz/load"
	"github.com/hugo-ai/hugo/internal/bot/eventlog"
	attachmentsapi "github.com/hugo-ai/hugo/internal/cloud/api/attachments"
	transfersapi "github.com/hugo-ai/hugo/internal/cloud/api/transfers"
	"github.com/hugo-ai/hugo/internal/cloud/lease"
	"github.com/hugo-ai/hugo/internal/engine/registry"
	"github.com/hugo-ai/hugo/internal/seed"
	attstore "github.com/hugo-ai/hugo/internal/store/attachments"
	corestore "github.com/hugo-ai/hugo/internal/store/core"
	googlejitstore "github.com/hugo-ai/hugo/internal/store/googlejit"
	"github.com/hugo-ai/hugo/internal/store/migrate"
	notificationsstore "github.com/hugo-ai/hugo/internal/store/notifications"
	platformadminstore "github.com/hugo-ai/hugo/internal/store/platformadmin"
	profilestore "github.com/hugo-ai/hugo/internal/store/profile"
	promptstore "github.com/hugo-ai/hugo/internal/store/prompts"
	tokenpolicystore "github.com/hugo-ai/hugo/internal/store/tokenpolicy"
	xferstore "github.com/hugo-ai/hugo/internal/store/transfers"
	"github.com/hugo-ai/hugo/internal/transfer"
	"github.com/hugo-ai/hugo/pkg/ports"
	"github.com/hugo-ai/hugo/pkg/ports/collab"
	"github.com/hugo-ai/hugo/pkg/ports/core/fakes"
	apiharness "github.com/hugo-ai/hugo/tests/harness/api"
)

const (
	e2eAcmeAccountID   = "01J0000000000000000000ACME"
	e2eGlobexAccountID = "01J00000000000000000GL0BEX"
	e2eAtlasBotID      = "01J0SEED0000000000000B0T01"
	e2eHostDeviceID    = "01J0SEED000000000000DEV001"
	e2eCompDeviceID    = "01J0SEED000000000000DEV002"
	e2eConv1ID         = "01J0SEED000000000000C0NV01"
	e2eRun1ID          = "01J0SEED000000000000RVN001"
	e2eRoutine1ID      = "01J0SEED000000000000RTN001"
	e2eSeededAttID     = "01J0000000000000000000AF01"
	e2eSeededTxID      = "01J0000000000000000000TX01"
)

func repoRoot(t *testing.T) string {
	t.Helper()
	_, file, _, ok := runtime.Caller(0)
	if !ok {
		t.Fatal("runtime.Caller failed")
	}
	return filepath.Clean(filepath.Join(filepath.Dir(file), "..", "..", ".."))
}

// ---------- Deterministic Clock & Driver ----------

type e2eClock struct {
	mu  sync.Mutex
	now time.Time
}

func newE2EClock(t time.Time) *e2eClock { return &e2eClock{now: t.UTC()} }

func (c *e2eClock) Now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.now
}

func (c *e2eClock) Since(t time.Time) time.Duration { return c.Now().Sub(t) }
func (c *e2eClock) After(d time.Duration) <-chan time.Time {
	ch := make(chan time.Time, 1)
	ch <- c.Now().Add(d)
	return ch
}

type noopEventSink struct {
	mu     sync.Mutex
	events []eventlog.AppendRequest
}

func (s *noopEventSink) Append(_ context.Context, req eventlog.AppendRequest) (gen.EventEnvelope, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.events = append(s.events, req)
	return gen.EventEnvelope{Seq: int64(len(s.events))}, nil
}

type e2eFakeDriver struct {
	id     string
	models []string
}

func (d *e2eFakeDriver) Kind() ports.Kind { return ports.KindAPI }
func (d *e2eFakeDriver) Describe() ports.EngineDescriptor {
	return ports.EngineDescriptor{ID: d.id, Kind: ports.KindAPI}
}
func (d *e2eFakeDriver) Models(_ context.Context) ([]ports.ModelInfo, error) {
	out := make([]ports.ModelInfo, 0, len(d.models))
	for _, m := range d.models {
		out = append(out, ports.ModelInfo{ID: m})
	}
	return out, nil
}
func (d *e2eFakeDriver) Stream(_ context.Context, req ports.TurnRequest, out chan<- ports.Delta) (*ports.Message, error) {
	if out != nil {
		defer close(out)
		out <- ports.Delta{Kind: ports.DeltaText, Text: "Resumed task output"}
	}
	return &ports.Message{
		Role:   ports.RoleAssistant,
		Model:  req.Model,
		Blocks: []ports.ContentBlock{{Kind: ports.BlockKindText, Text: "Resumed task output"}},
	}, nil
}

// ---------- SQLite seed store adapter (idempotent natural-key upserts) ----------

type e2eSQLiteSeedStore struct {
	db      *sql.DB
	colInfo map[string]map[string]string
}

type e2eTxKey struct{}

func newE2ESQLiteSeedStore(db *sql.DB) *e2eSQLiteSeedStore {
	return &e2eSQLiteSeedStore{db: db, colInfo: make(map[string]map[string]string)}
}

type sqliteExecer interface {
	ExecContext(ctx context.Context, query string, args ...any) (sql.Result, error)
	QueryContext(ctx context.Context, query string, args ...any) (*sql.Rows, error)
}

func (s *e2eSQLiteSeedStore) q(ctx context.Context) sqliteExecer {
	if tx, ok := ctx.Value(e2eTxKey{}).(*sql.Tx); ok && tx != nil {
		return tx
	}
	return s.db
}

func (s *e2eSQLiteSeedStore) columns(ctx context.Context, entity string) (map[string]string, error) {
	if cols, ok := s.colInfo[entity]; ok {
		return cols, nil
	}
	rows, err := s.q(ctx).QueryContext(ctx, fmt.Sprintf(`PRAGMA table_info("%s")`, entity))
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	cols := make(map[string]string)
	for rows.Next() {
		var (
			cid       int
			name      string
			colType   string
			notNull   int
			dfltValue sql.NullString
			pk        int
		)
		if err := rows.Scan(&cid, &name, &colType, &notNull, &dfltValue, &pk); err != nil {
			return nil, err
		}
		cols[name] = strings.ToLower(colType)
	}
	if len(cols) == 0 {
		return nil, fmt.Errorf("table %q not found", entity)
	}
	s.colInfo[entity] = cols
	return cols, nil
}

func (s *e2eSQLiteSeedStore) InTx(ctx context.Context, fn func(context.Context) error) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	if err := fn(context.WithValue(ctx, e2eTxKey{}, tx)); err != nil {
		_ = tx.Rollback()
		return err
	}
	return tx.Commit()
}

func (s *e2eSQLiteSeedStore) Reset(ctx context.Context, entity string, _ bool) (int, error) {
	res, err := s.q(ctx).ExecContext(ctx, fmt.Sprintf(`DELETE FROM "%s"`, entity))
	if err != nil {
		return 0, err
	}
	n, _ := res.RowsAffected()
	return int(n), nil
}

func encodeSQLiteVal(v any, colType string) any {
	if v == nil {
		return nil
	}
	if strings.Contains(colType, "blob") {
		if str, ok := v.(string); ok {
			if raw, ok := strings.CutPrefix(str, "base64:"); ok {
				if b, err := base64.StdEncoding.DecodeString(raw); err == nil {
					return b
				}
			}
			if raw, ok := strings.CutPrefix(str, "hex:"); ok {
				if b, err := hex.DecodeString(raw); err == nil {
					return b
				}
			}
		}
	}
	switch x := v.(type) {
	case bool:
		if x {
			return int64(1)
		}
		return int64(0)
	case map[string]any, []any:
		raw, _ := json.Marshal(x)
		return string(raw)
	case time.Time:
		return x.UTC().Format(time.RFC3339Nano)
	default:
		return v
	}
}

func sqliteValsEqual(existing any, incoming any, colType string) bool {
	if existing == nil && incoming == nil {
		return true
	}
	if existing == nil || incoming == nil {
		return false
	}
	enc := encodeSQLiteVal(incoming, colType)
	if eb, ok := existing.([]byte); ok {
		if ib, ok := enc.([]byte); ok {
			return bytes.Equal(eb, ib)
		}
		existing = string(eb)
	}
	if strings.Contains(colType, "datetime") || strings.Contains(colType, "timestamp") {
		if et, ok := parseAnyTime(existing); ok {
			if it, ok := parseAnyTime(enc); ok {
				return et.UTC().Equal(it.UTC())
			}
		}
	}
	if es, ok := existing.(string); ok {
		if is, ok := enc.(string); ok {
			if (strings.HasPrefix(es, "{") && strings.HasPrefix(is, "{")) ||
				(strings.HasPrefix(es, "[") && strings.HasPrefix(is, "[")) {
				var a, b any
				if json.Unmarshal([]byte(es), &a) == nil && json.Unmarshal([]byte(is), &b) == nil {
					ra, _ := json.Marshal(a)
					rb, _ := json.Marshal(b)
					return bytes.Equal(ra, rb)
				}
			}
			return es == is
		}
	}
	return fmt.Sprint(existing) == fmt.Sprint(enc)
}

func parseAnyTime(v any) (time.Time, bool) {
	switch t := v.(type) {
	case time.Time:
		return t, true
	case string:
		for _, layout := range []string{time.RFC3339Nano, time.RFC3339, "2006-01-02 15:04:05Z07:00", "2006-01-02 15:04:05"} {
			if parsed, err := time.Parse(layout, t); err == nil {
				return parsed, true
			}
		}
	}
	return time.Time{}, false
}

func (s *e2eSQLiteSeedStore) Upsert(ctx context.Context, section seed.Section, record seed.Record) (bool, error) {
	colTypes, err := s.columns(ctx, section.Entity)
	if err != nil {
		return false, err
	}
	whereClauses := make([]string, 0, len(section.NaturalKey))
	whereArgs := make([]any, 0, len(section.NaturalKey))
	for _, nk := range section.NaturalKey {
		v := encodeSQLiteVal(record[nk], colTypes[nk])
		if v == nil {
			whereClauses = append(whereClauses, fmt.Sprintf(`"%s" IS NULL`, nk))
		} else {
			whereClauses = append(whereClauses, fmt.Sprintf(`"%s" = ?`, nk))
			whereArgs = append(whereArgs, v)
		}
	}
	cols := make([]string, 0, len(record))
	for c := range record {
		cols = append(cols, c)
	}
	slices.Sort(cols)
	quotedCols := make([]string, len(cols))
	for i, c := range cols {
		quotedCols[i] = `"` + c + `"`
	}
	selectQ := fmt.Sprintf(`SELECT %s FROM "%s" WHERE %s LIMIT 1`,
		strings.Join(quotedCols, ", "), section.Entity, strings.Join(whereClauses, " AND "))
	rows, err := s.q(ctx).QueryContext(ctx, selectQ, whereArgs...)
	if err != nil {
		return false, fmt.Errorf("select %s: %w", section.Entity, err)
	}
	defer rows.Close()

	if !rows.Next() {
		_ = rows.Close()
		insertMap := maps.Clone(record)
		if idColType, hasIDCol := colTypes["id"]; hasIDCol && !strings.Contains(idColType, "int") {
			if _, hasIDVal := insertMap["id"]; !hasIDVal {
				insertMap["id"] = seed.DeterministicULID(section.Entity, section.NaturalKey, record)
			}
		}
		insCols := make([]string, 0, len(insertMap))
		for c := range insertMap {
			insCols = append(insCols, c)
		}
		slices.Sort(insCols)
		insQuoted := make([]string, len(insCols))
		placeholders := make([]string, len(insCols))
		insArgs := make([]any, len(insCols))
		for i, c := range insCols {
			insQuoted[i] = `"` + c + `"`
			placeholders[i] = "?"
			insArgs[i] = encodeSQLiteVal(insertMap[c], colTypes[c])
		}
		insQ := fmt.Sprintf(`INSERT INTO "%s" (%s) VALUES (%s)`,
			section.Entity, strings.Join(insQuoted, ", "), strings.Join(placeholders, ", "))
		if _, err := s.q(ctx).ExecContext(ctx, insQ, insArgs...); err != nil {
			return false, fmt.Errorf("insert %s: %w", section.Entity, err)
		}
		return true, nil
	}

	rawVals := make([]any, len(cols))
	scanPtrs := make([]any, len(cols))
	for i := range rawVals {
		scanPtrs[i] = &rawVals[i]
	}
	if err := rows.Scan(scanPtrs...); err != nil {
		return false, err
	}
	_ = rows.Close()

	changed := false
	for i, c := range cols {
		if !sqliteValsEqual(rawVals[i], record[c], colTypes[c]) {
			changed = true
			break
		}
	}
	if !changed {
		return false, nil
	}

	nkSet := make(map[string]bool, len(section.NaturalKey))
	for _, nk := range section.NaturalKey {
		nkSet[nk] = true
	}
	setClauses := make([]string, 0, len(cols))
	updArgs := make([]any, 0, len(cols)+len(whereArgs))
	for _, c := range cols {
		if nkSet[c] {
			continue
		}
		setClauses = append(setClauses, fmt.Sprintf(`"%s" = ?`, c))
		updArgs = append(updArgs, encodeSQLiteVal(record[c], colTypes[c]))
	}
	if len(setClauses) == 0 {
		return false, nil
	}
	updArgs = append(updArgs, whereArgs...)
	updQ := fmt.Sprintf(`UPDATE "%s" SET %s WHERE %s`,
		section.Entity, strings.Join(setClauses, ", "), strings.Join(whereClauses, " AND "))
	if _, err := s.q(ctx).ExecContext(ctx, updQ, updArgs...); err != nil {
		return false, fmt.Errorf("update %s: %w", section.Entity, err)
	}
	return true, nil
}

// ---------- Migrated full SQLite DB helper ----------

func openSeededDB(t *testing.T) (*corestore.Store, *sql.DB, *seed.Runner) {
	t.Helper()
	ctx := context.Background()
	dbPath := filepath.Join(t.TempDir(), "e2e-transfer.sqlite")
	clk := newE2EClock(time.Date(2026, 1, 8, 12, 0, 0, 0, time.UTC))
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))

	botMig, err := migrate.OpenBot(ctx, dbPath)
	if err != nil {
		t.Fatalf("migrate.OpenBot: %v", err)
	}
	if _, err := botMig.Up(ctx); err != nil {
		_ = botMig.Close()
		t.Fatalf("bot migrate Up: %v", err)
	}
	if err := botMig.Close(); err != nil {
		t.Fatalf("bot migrate Close: %v", err)
	}

	cs, err := corestore.Open(ctx, corestore.Config{
		Dialect: corestore.DialectSQLite,
		DSN:     dbPath,
		Clock:   clk,
		Logger:  logger,
	})
	if err != nil {
		t.Fatalf("corestore.Open: %v", err)
	}
	t.Cleanup(func() { _ = cs.Close() })
	if err := cs.Migrate(ctx); err != nil {
		t.Fatalf("corestore.Migrate: %v", err)
	}

	sqlDB := cs.SQLDB()
	cloudDDL := []string{
		`CREATE TABLE IF NOT EXISTS plans (id text PRIMARY KEY, name text NOT NULL, entitlements text NOT NULL)`,
		`CREATE TABLE IF NOT EXISTS webhook_endpoints (id text PRIMARY KEY, account_id text NOT NULL, routine_id text NOT NULL REFERENCES routines(id), secret_hash text NOT NULL, created_at DATETIME NOT NULL)`,
		`CREATE TABLE IF NOT EXISTS mcp_gateway_connections (id text PRIMARY KEY, account_id text NOT NULL, server_id text NOT NULL REFERENCES mcp_servers(id), token_ciphertext blob, expires_at DATETIME, status text NOT NULL)`,
		`CREATE TABLE IF NOT EXISTS devices (id text PRIMARY KEY, account_id text NOT NULL REFERENCES accounts(id), name text NOT NULL, kind text NOT NULL, public_key blob NOT NULL, version text, last_seen_at DATETIME, revoked_at DATETIME, created_at DATETIME NOT NULL)`,
		`CREATE TABLE IF NOT EXISTS commands (device_id text NOT NULL REFERENCES devices(id), cseq integer NOT NULL, account_id text NOT NULL, type text NOT NULL, payload text NOT NULL, status text NOT NULL, result text, created_at DATETIME NOT NULL, PRIMARY KEY (device_id, cseq))`,
		`CREATE TABLE IF NOT EXISTS bot_leases (bot_id text PRIMARY KEY, account_id text NOT NULL, device_id text NOT NULL REFERENCES devices(id), fence integer NOT NULL, expires_at DATETIME NOT NULL)`,
		`CREATE TABLE IF NOT EXISTS computers (id text PRIMARY KEY, account_id text NOT NULL, name text NOT NULL, provider text NOT NULL, provider_ref text, size text NOT NULL, region text, state text NOT NULL, role text NOT NULL, always_on integer NOT NULL, device_id text, last_active_at DATETIME, created_at DATETIME NOT NULL)`,
		`CREATE TABLE IF NOT EXISTS price_list (model text PRIMARY KEY, input_per_mtok_micros integer NOT NULL, output_per_mtok_micros integer NOT NULL, upstream_model text NOT NULL, enabled integer NOT NULL, aliases text NOT NULL DEFAULT '[]', cost_tier text NOT NULL DEFAULT 'standard', supports_reasoning_effort integer NOT NULL DEFAULT 0, router_eligible integer NOT NULL DEFAULT 1, sku_kind text NOT NULL DEFAULT 'llm', provider text NOT NULL DEFAULT '', unit_kind text NOT NULL DEFAULT 'token', unit_price_micros integer NOT NULL DEFAULT 0, cache_read_per_mtok_micros integer NOT NULL DEFAULT 0, cache_write_per_mtok_micros integer NOT NULL DEFAULT 0, reasoning_per_mtok_micros integer NOT NULL DEFAULT 0, embedding_per_mtok_micros integer NOT NULL DEFAULT 0, audio_in_per_min_micros integer NOT NULL DEFAULT 0, audio_out_per_min_micros integer NOT NULL DEFAULT 0, image_per_unit_micros integer NOT NULL DEFAULT 0, markup_bps integer NOT NULL DEFAULT 0, rate_card_version text NOT NULL DEFAULT 'v1', effective_from DATETIME NOT NULL DEFAULT '2025-01-01T00:00:00Z', effective_to DATETIME)`,
		`CREATE TABLE IF NOT EXISTS credit_balances (account_id text PRIMARY KEY REFERENCES accounts(id), balance_micros integer NOT NULL, reserved_micros integer NOT NULL, updated_at DATETIME NOT NULL)`,
		`CREATE TABLE IF NOT EXISTS usage_budgets (id text PRIMARY KEY, account_id text NOT NULL REFERENCES accounts(id), bot_id text REFERENCES bots(id), monthly_limit_micros integer NOT NULL, alert_threshold_pct integer NOT NULL DEFAULT 80, hard_stop_enabled integer NOT NULL DEFAULT 0, last_alert_period text, version integer NOT NULL DEFAULT 1, updated_by text, updated_at DATETIME NOT NULL, created_at DATETIME NOT NULL)`,
		`CREATE TABLE IF NOT EXISTS usage_ledger (id text PRIMARY KEY, account_id text NOT NULL, at DATETIME NOT NULL, kind text NOT NULL, model text, input_tokens integer, output_tokens integer, seconds integer, cost_micros integer NOT NULL, run_id text, upstream_id text, idempotency_key text, hosted_by text NOT NULL DEFAULT 'hugo_cloud', call_kind text NOT NULL DEFAULT 'turn', provider text NOT NULL DEFAULT '', model_ref text, sku text, unit_kind text NOT NULL DEFAULT 'token', quantity integer NOT NULL DEFAULT 0, bot_id text, user_id text, conversation_id text, root_run_id text, step_index integer, tool_call_id text, selection_id text, routine_run_id text, computer_id text, browser_session_id text, billed_model text, auth_type text, uncached_input_tokens integer NOT NULL DEFAULT 0, cache_read_tokens integer NOT NULL DEFAULT 0, cache_write_tokens integer NOT NULL DEFAULT 0, reasoning_tokens integer NOT NULL DEFAULT 0, total_tokens integer NOT NULL DEFAULT 0, embedding_tokens integer NOT NULL DEFAULT 0, audio_input_seconds integer NOT NULL DEFAULT 0, audio_output_seconds integer NOT NULL DEFAULT 0, image_count integer NOT NULL DEFAULT 0, bytes integer NOT NULL DEFAULT 0, latency_ms integer NOT NULL DEFAULT 0, outcome text NOT NULL DEFAULT 'ok', provider_cost_micros integer NOT NULL DEFAULT 0, markup_micros integer NOT NULL DEFAULT 0, billed_cost_micros integer NOT NULL DEFAULT 0, estimated_provider_cost_micros integer NOT NULL DEFAULT 0, rate_card_version text NOT NULL DEFAULT 'v1', tags text NOT NULL DEFAULT '{}')`,
		`CREATE TABLE IF NOT EXISTS publishers (id text PRIMARY KEY, account_id text NOT NULL REFERENCES accounts(id), namespace text NOT NULL UNIQUE, verified_domain text, created_at DATETIME NOT NULL)`,
		`CREATE TABLE IF NOT EXISTS publisher_keys (id text PRIMARY KEY, publisher_id text NOT NULL REFERENCES publishers(id), public_key blob NOT NULL, revoked_at DATETIME)`,
		`CREATE TABLE IF NOT EXISTS registry_plugins (name text PRIMARY KEY, publisher_id text NOT NULL REFERENCES publishers(id), description text, keywords text, listing text NOT NULL)`,
		`CREATE TABLE IF NOT EXISTS registry_versions (name text NOT NULL REFERENCES registry_plugins(name), version text NOT NULL, digest text NOT NULL, signature blob NOT NULL, blob_sha text NOT NULL, permissions text NOT NULL, price_micros integer NOT NULL, revoked_at DATETIME, published_at DATETIME NOT NULL, PRIMARY KEY (name, version))`,
		`CREATE TABLE IF NOT EXISTS knowledge_entries (id text PRIMARY KEY, account_id text NOT NULL, layer text NOT NULL, scope_id text NOT NULL, key text NOT NULL, title text NOT NULL, content text NOT NULL, status text NOT NULL, rev integer NOT NULL, source_run_id text, source_bot_id text, updated_by text NOT NULL, approved_by text, updated_at DATETIME NOT NULL, created_at DATETIME NOT NULL, UNIQUE (account_id, layer, scope_id, key))`,
		`CREATE TABLE IF NOT EXISTS knowledge_revisions (id text PRIMARY KEY, account_id text NOT NULL, entry_id text NOT NULL REFERENCES knowledge_entries(id), layer text NOT NULL, scope_id text NOT NULL, key text NOT NULL, rev integer NOT NULL, "before" text, "after" text NOT NULL, summary text NOT NULL, run_id text, actor text NOT NULL, created_at DATETIME NOT NULL)`,
		`CREATE TABLE IF NOT EXISTS storage_policies (id text PRIMARY KEY, account_id text NOT NULL, device_id text NOT NULL, default_tier text NOT NULL, cache_cap_bytes integer NOT NULL, eviction_policy text NOT NULL DEFAULT 'lru_unpinned', protect_auth_profiles integer NOT NULL DEFAULT 1, updated_at DATETIME NOT NULL, UNIQUE (account_id, device_id))`,
		`CREATE TABLE IF NOT EXISTS storage_object_tiers (id text PRIMARY KEY, account_id text NOT NULL, device_id text NOT NULL, blob_sha text NOT NULL, category text NOT NULL, tier text NOT NULL, size_bytes integer NOT NULL, pinned integer NOT NULL DEFAULT 0, cloud_synced integer NOT NULL DEFAULT 0, last_accessed_at DATETIME NOT NULL, UNIQUE (account_id, device_id, blob_sha, category))`,
		`CREATE TABLE IF NOT EXISTS client_version_policies (platform text PRIMARY KEY, min_supported_version text NOT NULL, recommended_version text NOT NULL, force_update integer NOT NULL DEFAULT 0, update_url text NOT NULL, release_notes_url text, message text, updated_by text NOT NULL, updated_at DATETIME NOT NULL)`,
	}
	for _, stmt := range cloudDDL {
		if _, err := sqlDB.ExecContext(ctx, stmt); err != nil {
			t.Fatalf("exec cloud DDL: %v\n%s", err, stmt)
		}
	}
	if err := platformadminstore.ApplySQLiteSchema(ctx, sqlDB); err != nil {
		t.Fatalf("platformadminstore.ApplySQLiteSchema: %v", err)
	}
	if err := tokenpolicystore.MigrateSQLite(ctx, cs.DB()); err != nil {
		t.Fatalf("tokenpolicystore.MigrateSQLite: %v", err)
	}
	if err := googlejitstore.EnsureSchema(ctx, cs.DB()); err != nil {
		t.Fatalf("googlejitstore.EnsureSchema: %v", err)
	}
	if err := profilestore.EnsureSQLiteSchema(ctx, sqlDB); err != nil {
		t.Fatalf("profilestore.EnsureSQLiteSchema: %v", err)
	}
	if err := notificationsstore.MigrateSQLite(ctx, sqlDB); err != nil {
		t.Fatalf("notificationsstore.MigrateSQLite: %v", err)
	}
	pStore, err := promptstore.NewFromGORM(cs.DB(), promptstore.DialectSQLite, promptstore.WithClock(clk), promptstore.WithLogger(logger))
	if err != nil {
		t.Fatalf("promptstore.NewFromGORM: %v", err)
	}
	if err := pStore.AutoMigrate(ctx); err != nil {
		t.Fatalf("promptstore.AutoMigrate: %v", err)
	}

	manifestsFS := os.DirFS(filepath.Join(repoRoot(t), "seed", "manifests"))
	runner, err := seed.NewRunner(newE2ESQLiteSeedStore(sqlDB), seed.WithFS(manifestsFS), seed.WithLogger(logger))
	if err != nil {
		t.Fatalf("seed.NewRunner: %v", err)
	}
	return cs, sqlDB, runner
}

// ---------- In-process lease granter + dual-node park.Manager transport ----------

type memLeaseGranter struct {
	mu     sync.Mutex
	leases map[string]lease.Lease
}

func newMemLeaseGranter(botID, initialDeviceID string, initialFence int64) *memLeaseGranter {
	return &memLeaseGranter{
		leases: map[string]lease.Lease{
			botID: {
				AccountID: e2eAcmeAccountID,
				BotID:     botID,
				DeviceID:  initialDeviceID,
				Fence:     initialFence,
				ExpiresAt: time.Date(2026, 1, 8, 12, 30, 0, 0, time.UTC),
			},
		},
	}
}

func (l *memLeaseGranter) Current(_ context.Context, botID string) (lease.Lease, bool, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	cur, ok := l.leases[botID]
	return cur, ok, nil
}

func (l *memLeaseGranter) Pin(_ context.Context, botID, deviceID string, _ ...lease.GrantOptions) (lease.GrantResult, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	cur := l.leases[botID]
	prevDevice := cur.DeviceID
	nextFence := cur.Fence + 1
	if nextFence <= 1 {
		nextFence = 2
	}
	updated := lease.Lease{
		AccountID: e2eAcmeAccountID,
		BotID:     botID,
		DeviceID:  deviceID,
		Fence:     nextFence,
		ExpiresAt: time.Date(2026, 1, 8, 12, 30, 0, 0, time.UTC),
	}
	l.leases[botID] = updated
	return lease.GrantResult{
		Lease:            updated,
		Takeover:         prevDevice != "" && prevDevice != deviceID,
		Reason:           "pin",
		PreviousDeviceID: prevDevice,
	}, nil
}

type noopTransferAuditor struct {
	mu     sync.Mutex
	events []transfer.TransferAuditEvent
}

func (a *noopTransferAuditor) RecordTransferAudit(_ context.Context, ev transfer.TransferAuditEvent) error {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.events = append(a.events, ev)
	return nil
}

type alwaysOnlineLiveness struct{}

func (alwaysOnlineLiveness) IsDeviceOnline(_ context.Context, d xferstore.DeviceInfo) bool {
	return d.RevokedAt == nil
}

// dualNodeTransport connects two real park.Manager instances (desktop host and
// companion) backed by independent SQLite checkpoint stores so ExportForTransfer,
// ImportAndResumeFromTransfer, CloseTransferredSource, and ResumeAfterTransferCancel
// execute end-to-end across both devices.
type dualNodeTransport struct {
	mu          sync.Mutex
	nodes       map[string]*park.Manager
	stores      map[string]*park.SQLiteStore
	attachments collab.AttachmentStore
	closedCalls map[string]int64
}

func (d *dualNodeTransport) ParkAndExport(ctx context.Context, sourceDeviceID string, tx xferstore.RunTransfer, includeWorkspace, includeKV bool) (transfer.ExportedSnapshot, error) {
	d.mu.Lock()
	mgr := d.nodes[sourceDeviceID]
	d.mu.Unlock()
	if mgr == nil {
		return transfer.ExportedSnapshot{}, fmt.Errorf("unknown source device %q", sourceDeviceID)
	}

	var attRefs []park.AttachmentRef
	var attBytes int64
	if d.attachments != nil {
		list, err := d.attachments.ListForRun(ctx, tx.RunID, "")
		if err == nil {
			for _, a := range list {
				attRefs = append(attRefs, park.AttachmentRef{
					AttachmentID: a.ID,
					BlobSHA256:   a.BlobSHA256,
					Filename:     a.Filename,
					MimeType:     a.MimeType,
					SizeBytes:    a.SizeBytes,
					Direction:    string(a.Direction),
					Role:         a.Role,
					Source:       a.Source,
					Tainted:      a.Tainted,
				})
				attBytes += a.SizeBytes
			}
		}
	}

	kvVer := int64(0)
	if includeKV {
		kvVer = 7
	}
	bundle, raw, err := mgr.ExportForTransfer(ctx, park.ExportTransferRequest{
		TransferID:        tx.ID,
		RunID:             tx.RunID,
		SourceDeviceID:    sourceDeviceID,
		TargetDeviceID:    tx.TargetDeviceID,
		Mode:              tx.Mode,
		FromFence:         tx.FromFence,
		KVSnapshotVersion: kvVer,
		Attachments:       attRefs,
	})
	if err != nil {
		return transfer.ExportedSnapshot{}, err
	}

	manifestPayload := map[string]any{
		"version":           1,
		"transfer_id":       tx.ID,
		"run_id":            tx.RunID,
		"include_workspace": includeWorkspace,
		"attachments":       len(attRefs),
	}
	manifestBytes, _ := json.Marshal(manifestPayload)
	return transfer.ExportedSnapshot{
		BundleBytes:       raw,
		ManifestBytes:     manifestBytes,
		PromptPackSHA:     bundle.PromptPackSHA,
		KVSnapshotVersion: kvVer,
		AttachmentCount:   len(attRefs),
		AttachmentBytes:   attBytes,
		CopiedItems:       []string{"checkpoint", "attachments", "kv"},
	}, nil
}

func (d *dualNodeTransport) ResumeOnTarget(ctx context.Context, targetDeviceID string, tx xferstore.RunTransfer, bundleBytes, _ []byte, envelopeText string) error {
	d.mu.Lock()
	mgr := d.nodes[targetDeviceID]
	d.mu.Unlock()
	if mgr == nil {
		return fmt.Errorf("unknown target device %q", targetDeviceID)
	}
	var b park.TransferBundle
	if err := json.Unmarshal(bundleBytes, &b); err != nil {
		return err
	}
	toFence := tx.FromFence + 1
	if tx.ToFence != nil && *tx.ToFence > 0 {
		toFence = *tx.ToFence
	}
	wantSHA := ""
	if tx.PromptPackSHA != nil {
		wantSHA = *tx.PromptPackSHA
	}
	_, err := mgr.ImportAndResumeFromTransfer(ctx, park.ImportTransferRequest{
		Bundle:                b,
		ToFence:               toFence,
		ExpectedPromptPackSHA: wantSHA,
		TransferEnvelope:      envelopeText,
		AutoRun:               false,
	})
	return err
}

func (d *dualNodeTransport) CloseSource(ctx context.Context, sourceDeviceID, runID, targetDeviceID string, toFence int64) error {
	d.mu.Lock()
	mgr := d.nodes[sourceDeviceID]
	if d.closedCalls == nil {
		d.closedCalls = make(map[string]int64)
	}
	d.closedCalls[sourceDeviceID+":"+runID] = toFence
	d.mu.Unlock()
	if mgr == nil {
		return nil
	}
	return mgr.CloseTransferredSource(ctx, runID, targetDeviceID, toFence)
}

func (d *dualNodeTransport) ResumeSourceAfterCancel(ctx context.Context, sourceDeviceID, runID string) error {
	d.mu.Lock()
	mgr := d.nodes[sourceDeviceID]
	d.mu.Unlock()
	if mgr == nil {
		return nil
	}
	_, err := mgr.ResumeAfterTransferCancel(ctx, runID)
	return err
}

// ---------- Combined HTTP stack (attachments + transfers + real Casbin) ----------

type personaSpec struct {
	accountID string
	userID    string
	email     string
	role      string
}

var e2ePersonas = map[string]personaSpec{
	"owner@acme.test":    {accountID: e2eAcmeAccountID, userID: "01J00000000000000000ACME01", email: "owner@acme.test", role: "owner"},
	"admin@acme.test":    {accountID: e2eAcmeAccountID, userID: "01J00000000000000000ACME02", email: "admin@acme.test", role: "admin"},
	"member@acme.test":   {accountID: e2eAcmeAccountID, userID: "01J00000000000000000ACME03", email: "member@acme.test", role: "member"},
	"viewer@acme.test":   {accountID: e2eAcmeAccountID, userID: "01J00000000000000000ACME04", email: "viewer@acme.test", role: "viewer"},
	"approver@acme.test": {accountID: e2eAcmeAccountID, userID: "01J00000000000000000ACME05", email: "approver@acme.test", role: "approver"},
	"owner@globex.test":  {accountID: e2eGlobexAccountID, userID: "01J0000000000000000GLBEX01", email: "owner@globex.test", role: "owner"},
}

type e2eStack struct {
	server    *httptest.Server
	db        *sql.DB
	blobs     *fakes.MemoryBlobs
	bus       *fakes.MemoryBus
	transport *dualNodeTransport
	hostStore *park.SQLiteStore
	compStore *park.SQLiteStore
	auditor   *noopTransferAuditor
	leases    *memLeaseGranter
	attSvc    *attpkg.Service
	xferSvc   *transfer.Service
}

func openParkSQLite(t *testing.T, name string) *park.SQLiteStore {
	t.Helper()
	dsn := "file:" + filepath.Join(t.TempDir(), name+".db")
	db, err := sql.Open("sqlite", dsn)
	if err != nil {
		t.Fatalf("open park sqlite %s: %v", name, err)
	}
	t.Cleanup(func() { _ = db.Close() })
	st, err := park.NewSQLiteStore(context.Background(), db, nil)
	if err != nil {
		t.Fatalf("park.NewSQLiteStore(%s): %v", name, err)
	}
	return st
}

func startE2EStack(t *testing.T, cs *corestore.Store, sqlDB *sql.DB, initialRunCheckpoint *park.Checkpoint) *e2eStack {
	t.Helper()
	ctx := context.Background()
	clk := newE2EClock(time.Date(2026, 1, 8, 12, 0, 0, 0, time.UTC))
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))

	if _, err := authzload.NewLoader(cs, nil).LoadDefault(ctx); err != nil {
		t.Fatalf("authzload LoadDefault: %v", err)
	}
	enf, err := enforcer.New(enforcer.Config{DB: cs.DB(), Clock: clk})
	if err != nil {
		t.Fatalf("enforcer.New: %v", err)
	}
	t.Cleanup(func() { _ = enf.Close(context.Background()) })

	for _, p := range e2ePersonas {
		if _, err := enf.AddGroupingPolicy(ctx,
			enforcer.SubjectForUser(p.userID),
			"role:"+p.role,
			enforcer.DomainForAccount(p.accountID),
		); err != nil {
			t.Fatalf("AddGroupingPolicy(%s): %v", p.email, err)
		}
	}

	blobs := fakes.NewMemoryBlobs(clk)
	bus := fakes.NewMemoryBus(clk)

	// Pre-populate blob store from real fixture files under fixtures/data/attachments/
	// matching the 4 seeded attachment rows in seed/manifests/294-attachments-transfers.yaml.
	fixtureDir := filepath.Join(repoRoot(t), "fixtures", "data", "attachments")
	seedPayloads := []struct {
		filename string
		mimeType string
	}{
		{"report.md", "text/markdown"},
		{"morning-brief-context.md", "text/markdown"},
		{"leads-input.csv", "text/csv"},
		{"leads-summary.md", "text/markdown"},
	}
	acmeCtx := ports.WithAccount(ctx, e2eAcmeAccountID)
	for _, sp := range seedPayloads {
		raw, err := os.ReadFile(filepath.Join(fixtureDir, sp.filename))
		if err != nil {
			t.Fatalf("read attachment fixture %s: %v", sp.filename, err)
		}
		if _, err := blobs.Put(acmeCtx, bytes.NewReader(raw), sp.mimeType); err != nil {
			t.Fatalf("blobs.Put seed fixture %s: %v", sp.filename, err)
		}
	}

	attStore, err := attstore.New(cs.DB(), attstore.DialectSQLite, attstore.WithClock(clk), attstore.WithLogger(logger))
	if err != nil {
		t.Fatalf("attstore.New: %v", err)
	}
	xferStore, err := xferstore.New(cs.DB(), clk)
	if err != nil {
		t.Fatalf("xferstore.New: %v", err)
	}

	attSvc, err := attpkg.NewService(attpkg.Config{
		Store:  attStore,
		Blobs:  blobs,
		Bus:    bus,
		Clock:  clk,
		Logger: logger,
	})
	if err != nil {
		t.Fatalf("attpkg.NewService: %v", err)
	}

	drv := &e2eFakeDriver{id: "fake", models: []string{"fake-smart"}}
	resolver := func(_ context.Context, roles registry.ModelRoles, _ registry.RoleName) (ports.Driver, registry.ResolvedRole, error) {
		return drv, registry.ResolvedRole{Ref: roles.Main}, nil
	}

	hostStore := openParkSQLite(t, "host-node")
	compStore := openParkSQLite(t, "companion-node")
	if initialRunCheckpoint != nil {
		if err := hostStore.Save(acmeCtx, *initialRunCheckpoint); err != nil {
			t.Fatalf("hostStore.Save: %v", err)
		}
	}

	hostMgr, err := park.NewManager(park.ManagerConfig{
		Store:          hostStore,
		Events:         &noopEventSink{},
		DriverResolver: resolver,
		Clock:          clk,
	})
	if err != nil {
		t.Fatalf("park.NewManager(host): %v", err)
	}
	compMgr, err := park.NewManager(park.ManagerConfig{
		Store:          compStore,
		Events:         &noopEventSink{},
		DriverResolver: resolver,
		Clock:          clk,
	})
	if err != nil {
		t.Fatalf("park.NewManager(companion): %v", err)
	}

	transport := &dualNodeTransport{
		nodes: map[string]*park.Manager{
			e2eHostDeviceID: hostMgr,
			e2eCompDeviceID: compMgr,
		},
		stores: map[string]*park.SQLiteStore{
			e2eHostDeviceID: hostStore,
			e2eCompDeviceID: compStore,
		},
		attachments: attSvc,
	}
	leases := newMemLeaseGranter(e2eAtlasBotID, e2eHostDeviceID, 1)
	auditor := &noopTransferAuditor{}

	xferSvc, err := transfer.NewService(transfer.Config{
		Store:       xferStore,
		Blobs:       blobs,
		Bus:         bus,
		Leases:      leases,
		Transport:   transport,
		Attachments: attSvc,
		Auditor:     auditor,
		Liveness:    alwaysOnlineLiveness{},
		Clock:       clk,
		Logger:      logger,
	})
	if err != nil {
		t.Fatalf("transfer.NewService: %v", err)
	}

	attHandler, err := attachmentsapi.NewHandler(attachmentsapi.Config{
		Service:  attSvc,
		Enforcer: enf,
		Clock:    clk,
		Logger:   logger,
	})
	if err != nil {
		t.Fatalf("attachmentsapi.NewHandler: %v", err)
	}
	xferHandler, err := transfersapi.NewHandler(transfersapi.Config{
		Service:  xferSvc,
		Enforcer: enf,
		Clock:    clk,
		Logger:   logger,
	})
	if err != nil {
		t.Fatalf("transfersapi.NewHandler: %v", err)
	}

	var srv gen.ServerInterface = gen.Unimplemented{}
	srv = attachmentsapi.WrapServer(srv, attHandler)
	srv = transfersapi.WrapServer(srv, xferHandler)

	r := chi.NewRouter()
	r.Use(func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
			auth := strings.TrimSpace(req.Header.Get("Authorization"))
			tok := strings.TrimPrefix(auth, "Bearer ")
			email, _, _ := strings.Cut(tok, "|")
			email = strings.ToLower(strings.TrimSpace(email))
			p, ok := e2ePersonas[email]
			if !ok {
				http.Error(w, "unauthorized", http.StatusUnauthorized)
				return
			}
			principal := enforcer.Principal{
				Subject:   enforcer.SubjectForUser(p.userID),
				AccountID: p.accountID,
			}
			ctx := enforcer.WithPrincipal(req.Context(), principal)
			ctx = ports.WithAccount(ctx, p.accountID)
			next.ServeHTTP(w, req.WithContext(ctx))
		})
	})
	gen.HandlerFromMux(srv, r)

	ts := httptest.NewServer(r)
	t.Cleanup(ts.Close)

	return &e2eStack{
		server:    ts,
		db:        sqlDB,
		blobs:     blobs,
		bus:       bus,
		transport: transport,
		hostStore: hostStore,
		compStore: compStore,
		auditor:   auditor,
		leases:    leases,
		attSvc:    attSvc,
		xferSvc:   xferSvc,
	}
}

// TestAC1_SeedManifest294Idempotent proves CAP-TASK-TRANSFER-ATTACH-03 AC1:
// Given `make seed` (seed.Runner over seed/manifests/000-index.yaml) run twice,
// attachment, routine output, and transfer rows are populated on run #1, unchanged
// (0 rows changed) on run #2, and GET /api/v1/attachments shows the 4 seeded files once.
func TestAC1_SeedManifest294Idempotent(t *testing.T) {
	ctx := context.Background()
	cs, db, runner := openSeededDB(t)

	rep1, err := runner.Run(ctx, seed.RunOptions{})
	if err != nil {
		t.Fatalf("seed run #1: %v", err)
	}
	if rep1.RowsChanged == 0 {
		t.Fatalf("seed run #1 = (total=%d, changed=%d), expected rows inserted", rep1.TotalRecords, rep1.RowsChanged)
	}

	rep2, err := runner.Run(ctx, seed.RunOptions{})
	if err != nil {
		t.Fatalf("seed run #2: %v", err)
	}
	if rep2.RowsChanged != 0 {
		t.Fatalf("seed run #2 RowsChanged = %d, want 0 (idempotent)", rep2.RowsChanged)
	}

	var attCount, txCount, sentinelCount int
	if err := db.QueryRowContext(ctx, `SELECT COUNT(*) FROM task_attachments WHERE account_id = ?`, e2eAcmeAccountID).Scan(&attCount); err != nil {
		t.Fatalf("count task_attachments: %v", err)
	}
	if err := db.QueryRowContext(ctx, `SELECT COUNT(*) FROM run_transfers WHERE account_id = ?`, e2eAcmeAccountID).Scan(&txCount); err != nil {
		t.Fatalf("count run_transfers: %v", err)
	}
	if err := db.QueryRowContext(ctx, `SELECT COUNT(*) FROM routine_runs WHERE fire_id IN ('3f7e1c2b9a4d8e0f1a2b3c4d5e6f7a01', '3f7e1c2b9a4d8e0f1a2b3c4d5e6f7a02')`).Scan(&sentinelCount); err != nil {
		t.Fatalf("count routine_runs: %v", err)
	}
	if attCount != 4 || txCount != 2 || sentinelCount != 2 {
		t.Fatalf("seeded counts = (task_attachments=%d, run_transfers=%d, routine_runs=%d), want (4, 2, 2)",
			attCount, txCount, sentinelCount)
	}

	stack := startE2EStack(t, cs, db, nil)
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, stack.server.URL+"/api/v1/attachments", nil)
	if err != nil {
		t.Fatalf("NewRequest: %v", err)
	}
	req.Header.Set("Authorization", "Bearer owner@acme.test|acme")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("GET /api/v1/attachments: %v", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("GET /api/v1/attachments status = %d, want 200", resp.StatusCode)
	}
	var body struct {
		Items []gen.Attachment `json:"items"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&body); err != nil {
		t.Fatalf("decode attachments response: %v", err)
	}
	if len(body.Items) != 4 {
		t.Fatalf("GET /api/v1/attachments returned %d items, want 4 seeded files once", len(body.Items))
	}
}

// TestAC2_HarnessAttachmentsAndTransfersAllowDenyCrossTenant proves CAP-TASK-TRANSFER-ATTACH-03 AC2:
// Running the real API verification harness over all 15 attachment and transfer cases
// (tests/plan/cases/api/attachments.yaml and tests/plan/cases/api/transfers.yaml)
// passes every allow case, rejects every deny case with 403, and enforces cross-tenant 404
// with AllowPlanned=false (zero 501 skips).
func TestAC2_HarnessAttachmentsAndTransfersAllowDenyCrossTenant(t *testing.T) {
	ctx := context.Background()
	cs, db, runner := openSeededDB(t)
	if _, err := runner.Run(ctx, seed.RunOptions{}); err != nil {
		t.Fatalf("seed run: %v", err)
	}

	// Mark RVN001 running (and settle any other seeded active atlas runs that do
	// not have a dual-node park checkpoint in this harness) and close its seeded
	// open approval (APR001) so POST /api/v1/runs/{runId}/transfers and
	// POST /api/v1/bots/{botId}/transfers exercise the live 202 Accepted transfer
	// path for owner@acme.test (#26).
	if _, err := db.ExecContext(ctx, `UPDATE runs SET status = 'done', ended_at = '2026-01-08T12:00:00Z' WHERE bot_id = ? AND id != ? AND status NOT IN ('done', 'failed', 'cancelled', 'interrupted')`, e2eAtlasBotID, e2eRun1ID); err != nil {
		t.Fatalf("settle other seeded active atlas runs: %v", err)
	}
	if _, err := db.ExecContext(ctx, `UPDATE runs SET status = 'running', ended_at = NULL WHERE id = ?`, e2eRun1ID); err != nil {
		t.Fatalf("mark RVN001 running: %v", err)
	}
	if _, err := db.ExecContext(ctx, `UPDATE approvals SET status = 'approved', answered_at = '2026-01-08T12:00:00Z' WHERE run_id = ? AND status = 'open'`, e2eRun1ID); err != nil {
		t.Fatalf("close seeded open approval on RVN001: %v", err)
	}

	fence1 := int64(1)
	cp := &park.Checkpoint{
		AccountID:      e2eAcmeAccountID,
		RunID:          e2eRun1ID,
		BotID:          e2eAtlasBotID,
		ConversationID: e2eConv1ID,
		Origin:         "user",
		PolicyMode:     ports.PolicyModeAsk,
		Fence:          &fence1,
		Status:         park.StatusTransferring,
		State:          park.StateParked,
		WaitID:         "xfer_wait_ac2",
		WaitKind:       park.WaitKindTransfer,
		PinnedModels: registry.ModelRoles{
			Main: registry.ModelRef{Engine: "fake", Model: "fake-smart"},
		},
		AuthType: string(ports.KindAPI),
		Context: contextasm.Snapshot{
			AccountID: e2eAcmeAccountID,
			BotID:     e2eAtlasBotID,
			RunID:     e2eRun1ID,
			Model:     "fake-smart",
			System:    []ports.ContentBlock{{Kind: ports.BlockKindText, Text: "You are Atlas."}},
			Messages: []ports.Message{
				{Role: ports.RoleUser, Blocks: []ports.ContentBlock{{Kind: ports.BlockKindText, Text: "Export Q1 leads"}}},
			},
		},
		Step:          1,
		StepsExecuted: 1,
		MaxSteps:      8,
		StartedAt:     time.Date(2026, 1, 8, 12, 0, 0, 0, time.UTC),
	}
	cp.PromptPackSHA = park.ComputePromptPackSHA(cp.Context, cp.PinnedModels)

	stack := startE2EStack(t, cs, db, cp)
	root := repoRoot(t)

	for _, area := range []string{"attachments", "transfers"} {
		res, err := apiharness.Run(ctx, apiharness.RunnerOptions{
			BaseURL:      stack.server.URL,
			CasesDir:     filepath.Join(root, "tests", "plan", "cases", "api"),
			UsersFile:    filepath.Join(root, "fixtures", "data", "idp", "users.yaml"),
			Area:         area,
			AllowPlanned: false,
			HTTPClient:   stack.server.Client(),
			TokenMintFunc: func(email, account string) (string, error) {
				return email + "|" + account, nil
			},
			// Intentionally omit DefaultPathParams so every parameterized plan case
			// must supply its own explicit seeded path_params (#24).
		})
		if err != nil {
			t.Fatalf("apiharness.Run(%s): %v", area, err)
		}
		if res.Total == 0 {
			t.Fatalf("apiharness.Run(%s) executed 0 cases", area)
		}
		if res.SkipCnt != 0 {
			t.Fatalf("apiharness.Run(%s) had %d skipped cases (expected 0)", area, res.SkipCnt)
		}
		if !res.Passed || res.FailCnt != 0 {
			for _, c := range res.Cases {
				if c.Status != "pass" {
					t.Errorf("harness FAIL [%s] %s %s (%s): status=%d expected=%v err=%s schema=%v",
						c.ID, c.Method, c.URL, c.Persona, c.ActualStatus, c.ExpectedStatuses, c.Error, c.SchemaErrors)
				}
			}
			t.Fatalf("apiharness.Run(%s): passed=%d failed=%d total=%d", area, res.PassCnt, res.FailCnt, res.Total)
		}
		// #26: Pin exact HTTP 202 for owner on createRunTransfer and transferBotTasks
		// (both operations.yaml and transfers.yaml) rather than accepting 409/422.
		if area == "transfers" {
			want202 := map[string]bool{
				"createRunTransfer:allow:owner":    false,
				"transfers-run-create:allow:owner": false,
				"transferBotTasks:allow:owner":     false,
				"transfers-bot-batch:allow:owner":  false,
			}
			for _, c := range res.Cases {
				if _, tracked := want202[c.ID]; tracked {
					if c.ActualStatus != http.StatusAccepted {
						t.Errorf("case %s observed HTTP %d, want exact 202 Accepted (#26)", c.ID, c.ActualStatus)
					}
					want202[c.ID] = true
				}
			}
			for id, seen := range want202 {
				if !seen {
					t.Errorf("expected harness case %s to execute in transfers area", id)
				}
			}
		}
		t.Logf("harness area=%s PASSED (%d/%d cases, 0 skipped)", area, res.PassCnt, res.Total)
	}
}

// TestAC3_BidirectionalTransferHostCompanionE2E proves CAP-TASK-TRANSFER-ATTACH-03 AC3:
// Boots host (`acme-host-01`) and companion (`acme-companion-01`) park.Manager nodes,
// attaches input + output files to an active run, transfers host -> companion and then
// companion -> host over HTTP, verifying:
//   - both directions finish `resumed` (completed) within the test budget
//   - fences strictly advance (1 -> 2 -> 3)
//   - prompt_pack_sha and pinned models stay identical across both hops
//   - locked `envelope.transfer` slot is injected into the resumed TurnContext
//   - source device copy is closed after each hop (no double execution)
//   - run attachments survive intact across both hops
//   - secret-free `run.transfer.requested` and `run.transfer.completed` events emit on Bus
func TestAC3_BidirectionalTransferHostCompanionE2E(t *testing.T) {
	start := time.Now()
	ctx := context.Background()
	cs, db, runner := openSeededDB(t)
	if _, err := runner.Run(ctx, seed.RunOptions{}); err != nil {
		t.Fatalf("seed run: %v", err)
	}

	if _, err := db.ExecContext(ctx, `UPDATE runs SET status = 'running', ended_at = NULL WHERE id = ?`, e2eRun1ID); err != nil {
		t.Fatalf("mark RVN001 running: %v", err)
	}

	fence1 := int64(1)
	cp := &park.Checkpoint{
		AccountID:      e2eAcmeAccountID,
		RunID:          e2eRun1ID,
		BotID:          e2eAtlasBotID,
		ConversationID: e2eConv1ID,
		Origin:         "user",
		PolicyMode:     ports.PolicyModeAsk,
		Fence:          &fence1,
		Status:         park.StatusTransferring,
		State:          park.StateParked,
		WaitID:         "xfer_wait_ac3",
		WaitKind:       park.WaitKindTransfer,
		PinnedModels: registry.ModelRoles{
			Main: registry.ModelRef{Engine: "fake", Model: "fake-smart"},
		},
		AuthType: string(ports.KindAPI),
		Context: contextasm.Snapshot{
			AccountID: e2eAcmeAccountID,
			BotID:     e2eAtlasBotID,
			RunID:     e2eRun1ID,
			Model:     "fake-smart",
			System:    []ports.ContentBlock{{Kind: ports.BlockKindText, Text: "You are Atlas."}},
			Messages: []ports.Message{
				{Role: ports.RoleUser, Blocks: []ports.ContentBlock{{Kind: ports.BlockKindText, Text: "Compile Q1 revenue digest"}}},
			},
		},
		Step:          1,
		StepsExecuted: 1,
		MaxSteps:      8,
		StartedAt:     time.Date(2026, 1, 8, 12, 0, 0, 0, time.UTC),
	}
	wantPromptPackSHA := park.ComputePromptPackSHA(cp.Context, cp.PinnedModels)
	cp.PromptPackSHA = wantPromptPackSHA

	stack := startE2EStack(t, cs, db, cp)

	// Subscribe to Bus events to verify run.transfer.requested + run.transfer.completed.
	reqSub, err := stack.bus.Subscribe(ctx, transfer.TopicTransferRequested)
	if err != nil {
		t.Fatalf("bus.Subscribe(requested): %v", err)
	}
	t.Cleanup(func() { _ = reqSub.Unsubscribe() })
	compSub, err := stack.bus.Subscribe(ctx, transfer.TopicTransferCompleted)
	if err != nil {
		t.Fatalf("bus.Subscribe(completed): %v", err)
	}
	t.Cleanup(func() { _ = compSub.Unsubscribe() })

	// Upload a fresh input attachment blob + register it on RVN001 before transferring.
	inputContent := []byte("Q1 pipeline notes")
	acmeCtx := ports.WithAccount(ctx, e2eAcmeAccountID)
	blobInfo, err := stack.blobs.Put(acmeCtx, bytes.NewReader(inputContent), "text/plain")
	if err != nil {
		t.Fatalf("blobs.Put e2e-input.txt: %v", err)
	}
	uploadBody := map[string]any{
		"sha256":     blobInfo.SHA256,
		"filename":   "e2e-input.txt",
		"mime_type":  "text/plain",
		"size_bytes": len(inputContent),
		"role":       "input",
	}
	attResp := doJSONRequest(t, stack.server.Client(), http.MethodPost,
		stack.server.URL+"/api/v1/runs/"+e2eRun1ID+"/attachments",
		"owner@acme.test|acme", uploadBody, http.StatusCreated)
	var uploaded gen.Attachment
	if err := json.Unmarshal(attResp, &uploaded); err != nil {
		t.Fatalf("decode uploaded attachment: %v", err)
	}
	wantSHA := sha256.Sum256(inputContent)
	if uploaded.Sha256 != hex.EncodeToString(wantSHA[:]) {
		t.Fatalf("uploaded blob sha = %s, want %x", uploaded.Sha256, wantSHA)
	}

	// Bonus safety verification: seeded open approval card on RVN001 blocks transfer with 409 open_approval.
	_ = doJSONRequest(t, stack.server.Client(), http.MethodPost,
		stack.server.URL+"/api/v1/runs/"+e2eRun1ID+"/transfers",
		"owner@acme.test|acme",
		map[string]any{
			"target_placement": "companion",
			"target_device_id": e2eCompDeviceID,
			"mode":             "checkpoint",
		},
		http.StatusConflict,
	)
	if _, err := db.ExecContext(ctx, `UPDATE approvals SET status = 'approved' WHERE run_id = ? AND status = 'open'`, e2eRun1ID); err != nil {
		t.Fatalf("answer open approval on RVN001: %v", err)
	}

	// --- Direction 1: Host (DEV001) -> Companion (DEV002) ---
	tx1Raw := doJSONRequest(t, stack.server.Client(), http.MethodPost,
		stack.server.URL+"/api/v1/runs/"+e2eRun1ID+"/transfers",
		"owner@acme.test|acme",
		map[string]any{
			"target_placement":  "companion",
			"target_device_id":  e2eCompDeviceID,
			"mode":              "checkpoint",
			"include_workspace": true,
			"include_kv":        true,
			"reason":            "Move task from desktop host to always-on companion",
		},
		http.StatusAccepted,
	)
	var tx1 gen.RunTransfer
	if err := json.Unmarshal(tx1Raw, &tx1); err != nil {
		t.Fatalf("decode tx1: %v", err)
	}
	if tx1.Status != gen.RunTransferStatusResumed {
		t.Fatalf("direction 1 status = %q, want resumed", tx1.Status)
	}
	if tx1.SourceDeviceId == nil || *tx1.SourceDeviceId != e2eHostDeviceID || tx1.TargetDeviceId == nil || *tx1.TargetDeviceId != e2eCompDeviceID {
		t.Fatalf("direction 1 devices = (%v -> %v), want (%s -> %s)",
			tx1.SourceDeviceId, tx1.TargetDeviceId, e2eHostDeviceID, e2eCompDeviceID)
	}
	if tx1.FromFence == nil || *tx1.FromFence != 1 || tx1.ToFence == nil || *tx1.ToFence != 2 {
		t.Fatalf("direction 1 fences = (%v -> %v), want (1 -> 2)", tx1.FromFence, tx1.ToFence)
	}
	if tx1.PromptPackSha == nil || *tx1.PromptPackSha != wantPromptPackSHA {
		t.Fatalf("direction 1 prompt_pack_sha = %v, want %s", tx1.PromptPackSha, wantPromptPackSHA)
	}
	if tx1.AttachmentCount == nil || *tx1.AttachmentCount < 3 {
		t.Fatalf("direction 1 attachment_count = %v, want >= 3 (2 seeded + 1 uploaded)", tx1.AttachmentCount)
	}

	// Verify companion has resumed checkpoint with fence=2 and locked envelope.transfer,
	// while host source copy is closed.
	compCP, err := stack.compStore.Get(acmeCtx, e2eRun1ID)
	if err != nil {
		t.Fatalf("compStore.Get after hop 1: %v", err)
	}
	if compCP.Fence == nil || *compCP.Fence != 2 {
		t.Fatalf("companion checkpoint fence = %v, want 2", compCP.Fence)
	}
	if compCP.PromptPackSHA != wantPromptPackSHA {
		t.Fatalf("companion prompt_pack_sha = %s, want %s", compCP.PromptPackSHA, wantPromptPackSHA)
	}
	hasEnvelope := strings.Contains(compCP.TransferEnvelope, "[envelope.transfer | locked]") &&
		strings.Contains(compCP.TransferEnvelope, "from_device: acme-host-01") &&
		strings.Contains(compCP.TransferEnvelope, "to_device: acme-companion-01") &&
		strings.Contains(compCP.TransferEnvelope, "not_moved: browser_sessions")
	for _, msg := range compCP.Context.Messages {
		for _, blk := range msg.Blocks {
			if strings.Contains(blk.Text, "[envelope.transfer | locked]") &&
				strings.Contains(blk.Text, "from_device: acme-host-01") &&
				strings.Contains(blk.Text, "to_device: acme-companion-01") &&
				strings.Contains(blk.Text, "not_moved: browser_sessions") {
				hasEnvelope = true
			}
		}
	}
	if !hasEnvelope {
		t.Fatalf("companion checkpoint missing locked envelope.transfer notice; envelope=%q messages=%+v", compCP.TransferEnvelope, compCP.Context.Messages)
	}
	hostCP1, err := stack.hostStore.Get(acmeCtx, e2eRun1ID)
	if err != nil {
		t.Fatalf("hostStore.Get after hop 1: %v", err)
	}
	if hostCP1.State != park.StateInterrupted {
		t.Fatalf("host source checkpoint state = %s, want interrupted (closed on transfer)", hostCP1.State)
	}

	// --- Direction 2: Companion (DEV002) -> Host (DEV001) ---
	tx2Raw := doJSONRequest(t, stack.server.Client(), http.MethodPost,
		stack.server.URL+"/api/v1/runs/"+e2eRun1ID+"/transfers",
		"owner@acme.test|acme",
		map[string]any{
			"target_placement":  "host",
			"target_device_id":  e2eHostDeviceID,
			"mode":              "checkpoint",
			"include_workspace": true,
			"include_kv":        true,
			"reason":            "Pull task back from companion to desktop host",
		},
		http.StatusAccepted,
	)
	var tx2 gen.RunTransfer
	if err := json.Unmarshal(tx2Raw, &tx2); err != nil {
		t.Fatalf("decode tx2: %v", err)
	}
	if tx2.Status != gen.RunTransferStatusResumed {
		t.Fatalf("direction 2 status = %q, want resumed", tx2.Status)
	}
	if tx2.SourceDeviceId == nil || *tx2.SourceDeviceId != e2eCompDeviceID || tx2.TargetDeviceId == nil || *tx2.TargetDeviceId != e2eHostDeviceID {
		t.Fatalf("direction 2 devices = (%v -> %v), want (%s -> %s)",
			tx2.SourceDeviceId, tx2.TargetDeviceId, e2eCompDeviceID, e2eHostDeviceID)
	}
	if tx2.FromFence == nil || *tx2.FromFence != 2 || tx2.ToFence == nil || *tx2.ToFence != 3 {
		t.Fatalf("direction 2 fences = (%v -> %v), want (2 -> 3)", tx2.FromFence, tx2.ToFence)
	}
	if tx2.PromptPackSha == nil || *tx2.PromptPackSha != wantPromptPackSHA {
		t.Fatalf("direction 2 prompt_pack_sha = %v, want %s", tx2.PromptPackSha, wantPromptPackSHA)
	}

	hostCP2, err := stack.hostStore.Get(acmeCtx, e2eRun1ID)
	if err != nil {
		t.Fatalf("hostStore.Get after hop 2: %v", err)
	}
	if hostCP2.Fence == nil || *hostCP2.Fence != 3 {
		t.Fatalf("host checkpoint fence after return hop = %v, want 3", hostCP2.Fence)
	}
	compCP2, err := stack.compStore.Get(acmeCtx, e2eRun1ID)
	if err != nil {
		t.Fatalf("compStore.Get after hop 2: %v", err)
	}
	if compCP2.State != park.StateInterrupted {
		t.Fatalf("companion source checkpoint state after return hop = %s, want interrupted (closed on transfer)", compCP2.State)
	}

	// Verify run attachments remain intact and downloadable after round-trip.
	listAttRaw := doJSONRequest(t, stack.server.Client(), http.MethodGet,
		stack.server.URL+"/api/v1/runs/"+e2eRun1ID+"/attachments",
		"owner@acme.test|acme", nil, http.StatusOK)
	var listAtt struct {
		Items []gen.Attachment `json:"items"`
	}
	if err := json.Unmarshal(listAttRaw, &listAtt); err != nil {
		t.Fatalf("decode list attachments: %v", err)
	}
	if len(listAtt.Items) < 3 {
		t.Fatalf("run attachments after round-trip = %d, want >= 3", len(listAtt.Items))
	}

	// Verify transfer history lists both new hops plus the seeded transfer.
	listTxRaw := doJSONRequest(t, stack.server.Client(), http.MethodGet,
		stack.server.URL+"/api/v1/runs/"+e2eRun1ID+"/transfers",
		"owner@acme.test|acme", nil, http.StatusOK)
	var listTx struct {
		Items []gen.RunTransfer `json:"items"`
	}
	if err := json.Unmarshal(listTxRaw, &listTx); err != nil {
		t.Fatalf("decode list transfers: %v", err)
	}
	if len(listTx.Items) < 3 {
		t.Fatalf("run transfers after round-trip = %d, want >= 3 (1 seeded + 2 hops)", len(listTx.Items))
	}

	// Verify requested + completed events arrived on ports.Bus for both hops.
	reqCount := drainSub(reqSub.Messages())
	compCount := drainSub(compSub.Messages())
	if reqCount < 2 || compCount < 2 {
		t.Fatalf("bus transfer events (requested=%d, completed=%d), want >= 2 each", reqCount, compCount)
	}

	if elapsed := time.Since(start); elapsed > 15*time.Second {
		t.Fatalf("bidirectional E2E took %s, exceeded 15s test budget", elapsed)
	}
	t.Logf("bidirectional transfer E2E (host <-> companion) completed in %s (fences 1 -> 2 -> 3, prompt_pack_sha=%s)",
		time.Since(start).Round(time.Millisecond), wantPromptPackSHA[:12])
}

func doJSONRequest(t *testing.T, client *http.Client, method, url, bearer string, payload any, wantStatus int) []byte {
	t.Helper()
	var body io.Reader
	if payload != nil {
		raw, err := json.Marshal(payload)
		if err != nil {
			t.Fatalf("marshal request body: %v", err)
		}
		body = bytes.NewReader(raw)
	}
	req, err := http.NewRequestWithContext(context.Background(), method, url, body)
	if err != nil {
		t.Fatalf("NewRequest(%s %s): %v", method, url, err)
	}
	req.Header.Set("Authorization", "Bearer "+bearer)
	if payload != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := client.Do(req)
	if err != nil {
		t.Fatalf("%s %s: %v", method, url, err)
	}
	defer resp.Body.Close()
	respBytes, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatalf("read response body: %v", err)
	}
	if resp.StatusCode != wantStatus {
		t.Fatalf("%s %s status = %d, want %d; body=%s", method, url, resp.StatusCode, wantStatus, strconv.Quote(string(respBytes)))
	}
	return respBytes
}

func drainSub(ch <-chan ports.BusMessage) int {
	n := 0
	for {
		select {
		case <-ch:
			n++
		default:
			return n
		}
	}
}

// TestSeedFixturesAndPlanPathParamsMatchManifests guards #24 and #25:
//   - Every task_attachment in seed/manifests/294-attachments-transfers.yaml has
//     a real payload under fixtures/data/attachments/ matching blob_sha256 and
//     size_bytes, and TX01 bytes_total/bytes_moved equal the real sum of AF03+AF04.
//   - Every parameterized case in tests/plan/cases/api/{attachments,transfers}.yaml
//     AND its mirrored entry in operations.yaml defines explicit path_params
//     whose values exist in seed/manifests/*.yaml.
func TestSeedFixturesAndPlanPathParamsMatchManifests(t *testing.T) {
	root := repoRoot(t)
	manifestsDir := filepath.Join(root, "seed", "manifests")
	manifests, err := seed.LoadManifests(os.DirFS(manifestsDir))
	if err != nil {
		t.Fatalf("seed.LoadManifests: %v", err)
	}

	seededIDs := make(map[string]bool)
	var m294 *seed.Manifest
	for i := range manifests {
		m := &manifests[i]
		if m.File == "294-attachments-transfers.yaml" {
			m294 = m
		}
		for _, sec := range m.NormalizedSections() {
			for _, rec := range sec.Records {
				for _, key := range []string{"id", "fire_id"} {
					if v, ok := rec[key].(string); ok && v != "" {
						seededIDs[v] = true
					}
				}
			}
		}
	}
	if m294 == nil {
		t.Fatalf("294-attachments-transfers.yaml not loaded from %s", manifestsDir)
	}

	// #25: Verify real fixture payloads match 294-attachments-transfers.yaml digests and sizes.
	fixtureDir := filepath.Join(root, "fixtures", "data", "attachments")
	attSizesByID := make(map[string]int64)
	passwordSHA := fmt.Sprintf("%x", sha256.Sum256([]byte("password")))
	for _, sec := range m294.NormalizedSections() {
		switch sec.Entity {
		case "task_attachments":
			for _, rec := range sec.Records {
				id, _ := rec["id"].(string)
				fn, _ := rec["filename"].(string)
				wantSHA, _ := rec["blob_sha256"].(string)
				var wantSize int64
				switch v := rec["size_bytes"].(type) {
				case int:
					wantSize = int64(v)
				case int64:
					wantSize = v
				case uint64:
					wantSize = int64(v)
				}
				raw, err := os.ReadFile(filepath.Join(fixtureDir, fn))
				if err != nil {
					t.Fatalf("missing fixture for %s (%s): %v", id, fn, err)
				}
				gotSHA := fmt.Sprintf("%x", sha256.Sum256(raw))
				if gotSHA != wantSHA {
					t.Errorf("%s (%s): blob_sha256=%s, fixture sha256=%s", id, fn, wantSHA, gotSHA)
				}
				if int64(len(raw)) != wantSize {
					t.Errorf("%s (%s): size_bytes=%d, len(fixture)=%d", id, fn, wantSize, len(raw))
				}
				attSizesByID[id] = int64(len(raw))
			}
		case "run_transfers":
			for _, rec := range sec.Records {
				id, _ := rec["id"].(string)
				if sha, ok := rec["prompt_pack_sha"].(string); ok && sha == passwordSHA {
					t.Errorf("run_transfers %s still uses sha256(\"password\") for prompt_pack_sha", id)
				}
				if id == "01J0000000000000000000TX01" {
					wantSum := attSizesByID["01J0000000000000000000AF03"] + attSizesByID["01J0000000000000000000AF04"]
					for _, fld := range []string{"bytes_total", "bytes_moved"} {
						var got int64
						switch v := rec[fld].(type) {
						case int:
							got = int64(v)
						case int64:
							got = v
						}
						if got != wantSum {
							t.Errorf("TX01 %s=%d, want %d (AF03+AF04)", fld, got, wantSum)
						}
					}
				}
			}
		}
	}

	// #24: Verify every parameterized case in attachments.yaml, transfers.yaml, and
	// mirrored operations.yaml defines explicit path_params referencing real seeded IDs.
	trackedOps := map[string]bool{
		"listAttachments": true, "getAttachment": true, "downloadAttachment": true, "deleteAttachment": true,
		"listRunAttachments": true, "addRunAttachment": true, "addConversationAttachment": true,
		"listRoutineAttachments": true, "putRoutineAttachments": true, "getRoutineRunOutput": true,
		"createRunTransfer": true, "listRunTransfers": true, "transferBotTasks": true,
		"getRunTransfer": true, "cancelRunTransfer": true,
	}
	paramRe := regexp.MustCompile(`\{([^}]+)\}`)
	casesDir := filepath.Join(root, "tests", "plan", "cases", "api")
	for _, fname := range []string{"attachments.yaml", "transfers.yaml", "operations.yaml"} {
		specs, err := apiharness.LoadCasesFile(filepath.Join(casesDir, fname))
		if err != nil {
			t.Fatalf("LoadCasesFile(%s): %v", fname, err)
		}
		matched := 0
		for _, spec := range specs {
			if !trackedOps[spec.OperationID] {
				continue
			}
			matched++
			matches := paramRe.FindAllStringSubmatch(spec.Path, -1)
			for _, m := range matches {
				param := m[1]
				val, ok := spec.PathParams[param]
				if !ok || strings.TrimSpace(val) == "" {
					t.Errorf("%s operation %s (%s): missing explicit path_params[%q]", fname, spec.OperationID, spec.Path, param)
					continue
				}
				if !seededIDs[val] {
					t.Errorf("%s operation %s: path_params[%q]=%q not found in seed/manifests/*.yaml", fname, spec.OperationID, param, val)
				}
			}
		}
		if matched == 0 {
			t.Errorf("%s matched 0 tracked operations", fname)
		}
	}
}
