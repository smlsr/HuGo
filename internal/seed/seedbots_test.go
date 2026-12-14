package seed_test

import (
	"bytes"
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"testing/fstest"
	"time"

	_ "github.com/jackc/pgx/v5/stdlib"

	engineregistry "github.com/hugo-ai/hugo/internal/engine/registry"
	mcpregistry "github.com/hugo-ai/hugo/internal/mcp/registry"
	memstore "github.com/hugo-ai/hugo/internal/memory/store"
	routinescloud "github.com/hugo-ai/hugo/internal/routines/cloud"
	routinesfire "github.com/hugo-ai/hugo/internal/routines/fire"
	"github.com/hugo-ai/hugo/internal/seed"
	skillloader "github.com/hugo-ai/hugo/internal/skills/loader"
	skillstore "github.com/hugo-ai/hugo/internal/skills/store"
	botsstore "github.com/hugo-ai/hugo/internal/store/bots"
	corestore "github.com/hugo-ai/hugo/internal/store/core"
	mcpskillsstore "github.com/hugo-ai/hugo/internal/store/mcp-skills"
	"github.com/hugo-ai/hugo/internal/store/migrate"
	routinesstore "github.com/hugo-ai/hugo/internal/store/routines"
	"github.com/hugo-ai/hugo/pkg/ports"
	"github.com/hugo-ai/hugo/pkg/ports/core/fakes"
)

const (
	seedBotsAtlasID  = "01J0SEED0000000000000B0T01"
	seedBotsScoutID  = "01J0SEED0000000000000B0T02"
	seedBotsLedgerID = "01J0SEED0000000000000B0T03"
	seedBotsRelayID  = "01J0SEED0000000000000B0T04"
	seedBotsNovaID   = "01J0SEED0000000000000B0T11"

	seedBotsOpsChannelID = "01J0SEED0000000000000CH001"

	seedBotsMorningBriefID = "01J0SEED000000000000RTN001"
	seedBotsBuildWatchID   = "01J0SEED000000000000RTN002"
	seedBotsMorningTrgID   = "01J0SEED000000000000TRG001"
	seedBotsBuildTrgID     = "01J0SEED000000000000TRG002"

	seedBotsFixtureMCPID      = "01J0SEED000000000000MCP001"
	seedBotsFixtureOAuthMCPID = "01J0SEED000000000000MCP002"

	// 5 bots + 1 channel + 3 channel_members + 10 conversations + 10 runs + 35 messages + 18 tool_calls
	// + 3 skills + 3 skill_revisions + 1 teach_recordings
	// + 2 routines + 2 routine_triggers + 1 webhook_endpoints + 4 routine_runs + 2 routine_items
	// + 2 mcp_servers + 1 mcp_gateway_connections + 1 bot_grants
	// + 4 memory_files + 3 memory_journal = 111 SEED-BOTS records.
	seedBotsExpectedRecords = 111
	seedBotsTotalRecords    = seedCoreExpectedTotalRecords + seedBotsExpectedRecords
)

var seedBotsManifestFiles = []string{
	"110-bots.yaml",
	"120-conversations.yaml",
	"130-skills.yaml",
	"140-routines.yaml",
	"150-mcp.yaml",
	"160-memory.yaml",
}

// seedBotsFS builds a virtual manifest directory containing SEED-CORE + SEED-BOTS
// manifests read verbatim from seed/manifests/ in dependency order.
func seedBotsFS(t *testing.T, root string) fstest.MapFS {
	t.Helper()
	manifestsDir := filepath.Join(root, "seed", "manifests")
	files := append(slices.Clone(seedCoreManifestFiles), seedBotsManifestFiles...)
	var idx strings.Builder
	idx.WriteString("version: 1\nmanifests:\n")
	fsys := fstest.MapFS{}
	for _, f := range files {
		raw, err := os.ReadFile(filepath.Join(manifestsDir, f))
		if err != nil {
			t.Fatalf("read %s: %v", f, err)
		}
		fsys[f] = &fstest.MapFile{Data: raw}
		idx.WriteString("  - " + f + "\n")
	}
	fsys["000-index.yaml"] = &fstest.MapFile{Data: []byte(idx.String())}
	return fsys
}

// seedBotsSQLiteStore adapts a migrated SQLite *sql.DB (with foreign keys enabled)
// to seed.Store, supporting both `id`-keyed and composite-PK tables (such as
// channel_members, skill_revisions, routine_runs, routine_items, memory_files).
type seedBotsSQLiteStore struct {
	db      *sql.DB
	colInfo map[string]map[string]string
}

type seedBotsTxKey struct{}

func newSeedBotsSQLiteStore(db *sql.DB) *seedBotsSQLiteStore {
	return &seedBotsSQLiteStore{
		db:      db,
		colInfo: make(map[string]map[string]string),
	}
}

func (s *seedBotsSQLiteStore) q(ctx context.Context) sqliteQuerier {
	if tx, ok := ctx.Value(seedBotsTxKey{}).(*sql.Tx); ok && tx != nil {
		return tx
	}
	return s.db
}

func (s *seedBotsSQLiteStore) columns(ctx context.Context, entity string) (map[string]string, error) {
	if cols, ok := s.colInfo[entity]; ok {
		return cols, nil
	}
	rows, err := s.q(ctx).QueryContext(ctx, fmt.Sprintf(`PRAGMA table_info("%s")`, entity))
	if err != nil {
		return nil, fmt.Errorf("pragma table_info(%s): %w", entity, err)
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
	if err := rows.Err(); err != nil {
		return nil, err
	}
	if len(cols) == 0 {
		return nil, fmt.Errorf("table %q not found in sqlite schema", entity)
	}
	s.colInfo[entity] = cols
	return cols, nil
}

func (s *seedBotsSQLiteStore) InTx(ctx context.Context, fn func(context.Context) error) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	if err := fn(context.WithValue(ctx, seedBotsTxKey{}, tx)); err != nil {
		_ = tx.Rollback()
		return err
	}
	return tx.Commit()
}

func (s *seedBotsSQLiteStore) Reset(ctx context.Context, entity string, _ bool) (int, error) {
	res, err := s.q(ctx).ExecContext(ctx, fmt.Sprintf(`DELETE FROM "%s"`, entity))
	if err != nil {
		return 0, fmt.Errorf("reset %s: %w", entity, err)
	}
	n, _ := res.RowsAffected()
	return int(n), nil
}

func (s *seedBotsSQLiteStore) Upsert(ctx context.Context, section seed.Section, record seed.Record) (bool, error) {
	colTypes, err := s.columns(ctx, section.Entity)
	if err != nil {
		return false, err
	}

	whereClauses := make([]string, 0, len(section.NaturalKey))
	whereArgs := make([]any, 0, len(section.NaturalKey))
	for _, nk := range section.NaturalKey {
		v := encodeSeedBotsSQLiteValue(record[nk], colTypes[nk])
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
		strings.Join(quotedCols, ", "),
		section.Entity,
		strings.Join(whereClauses, " AND "),
	)
	rows, err := s.q(ctx).QueryContext(ctx, selectQ, whereArgs...)
	if err != nil {
		return false, fmt.Errorf("select %s: %w", section.Entity, err)
	}
	defer rows.Close()

	if !rows.Next() {
		if err := rows.Err(); err != nil {
			return false, err
		}
		_ = rows.Close()

		insertMap := maps.Clone(record)
		if _, hasIDCol := colTypes["id"]; hasIDCol {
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
			insArgs[i] = encodeSeedBotsSQLiteValue(insertMap[c], colTypes[c])
		}
		insQ := fmt.Sprintf(`INSERT INTO "%s" (%s) VALUES (%s)`,
			section.Entity,
			strings.Join(insQuoted, ", "),
			strings.Join(placeholders, ", "),
		)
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
		if !sqliteValuesEqual(rawVals[i], record[c]) {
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
		updArgs = append(updArgs, encodeSeedBotsSQLiteValue(record[c], colTypes[c]))
	}
	if len(setClauses) == 0 {
		return false, nil
	}
	updArgs = append(updArgs, whereArgs...)
	updQ := fmt.Sprintf(`UPDATE "%s" SET %s WHERE %s`,
		section.Entity,
		strings.Join(setClauses, ", "),
		strings.Join(whereClauses, " AND "),
	)
	res, err := s.q(ctx).ExecContext(ctx, updQ, updArgs...)
	if err != nil {
		return false, fmt.Errorf("update %s: %w", section.Entity, err)
	}
	n, _ := res.RowsAffected()
	return n > 0, nil
}

func encodeSeedBotsSQLiteValue(v any, colType string) any {
	if v == nil {
		return nil
	}
	if strings.Contains(colType, "blob") {
		if s, ok := v.(string); ok {
			if raw, ok := strings.CutPrefix(s, "base64:"); ok {
				if b, err := base64.StdEncoding.DecodeString(raw); err == nil {
					return b
				}
			}
			if raw, ok := strings.CutPrefix(s, "hex:"); ok {
				if b, err := hex.DecodeString(raw); err == nil {
					return b
				}
			}
			return []byte(s)
		}
	}
	return sqliteEncodeValue(v)
}

func openSeedBotsSQLite(t *testing.T) (*corestore.Store, *seedBotsSQLiteStore, *fakes.FakeClock, *slog.Logger) {
	t.Helper()
	ctx := context.Background()
	clk := fakes.NewFakeClock(time.Date(2026, 1, 8, 12, 0, 0, 0, time.UTC))
	logger := slog.New(slog.NewJSONHandler(io.Discard, nil))

	dbPath := filepath.Join(t.TempDir(), "seedbots.db")
	botMigrator, err := migrate.OpenBot(ctx, dbPath)
	if err != nil {
		t.Fatalf("migrate.OpenBot: %v", err)
	}
	if _, err := botMigrator.Up(ctx); err != nil {
		_ = botMigrator.Close()
		t.Fatalf("migrate.OpenBot Up: %v", err)
	}
	if err := botMigrator.Close(); err != nil {
		t.Fatalf("close bot migrator: %v", err)
	}

	store, err := corestore.Open(ctx, corestore.Config{
		Dialect: corestore.DialectSQLite,
		DSN:     dbPath,
		Clock:   clk,
		Logger:  logger,
	})
	if err != nil {
		t.Fatalf("corestore.Open: %v", err)
	}
	t.Cleanup(func() { _ = store.Close() })

	if err := corestore.MigrateSQLite(ctx, store.SQLDB()); err != nil {
		t.Fatalf("corestore.MigrateSQLite: %v", err)
	}

	// Ensure cloud-only tables (owned by Postgres migrations 0005, 0006, 0007)
	// exist with matching column definitions and FK references for SQLite tests.
	cloudDDL := []string{
		`CREATE TABLE IF NOT EXISTS plans (
			id text PRIMARY KEY,
			name text NOT NULL,
			entitlements text NOT NULL
		)`,
		`CREATE TABLE IF NOT EXISTS webhook_endpoints (
			id text PRIMARY KEY,
			account_id text NOT NULL,
			routine_id text NOT NULL REFERENCES routines(id),
			secret_hash text NOT NULL,
			created_at DATETIME NOT NULL
		)`,
		`CREATE TABLE IF NOT EXISTS mcp_gateway_connections (
			id text PRIMARY KEY,
			account_id text NOT NULL,
			server_id text NOT NULL REFERENCES mcp_servers(id),
			token_ciphertext blob,
			expires_at DATETIME,
			status text NOT NULL
		)`,
		`PRAGMA foreign_keys = ON`,
	}
	for _, stmt := range cloudDDL {
		if _, err := store.SQLDB().ExecContext(ctx, stmt); err != nil {
			t.Fatalf("exec cloud DDL: %v\n%s", err, stmt)
		}
	}

	return store, newSeedBotsSQLiteStore(store.SQLDB()), clk, logger
}

// TestSEEDBOTS_AC1_EmptyDBRosterHistorySkillsRoutinesMCPMemory proves AC-1:
// Given an empty database, running SEED-CORE + SEED-BOTS manifests populates:
//   - 4 bots in acme (atlas, scout, ledger, relay) and 1 bot in globex (nova), all on fake-smart
//   - ops channel with 3 bots (atlas, scout, ledger) and 3 direct conversations for atlas with tool activity
//   - 3 skills for atlas (export-leads taught + teach recording, weekly-report authored, linkedin-post plugin)
//   - 2 routines (morning-brief schedule, build-watch webhook + endpoint) with canonical fire_id run history
//   - 2 MCP servers (fixture granted to atlas, fixture-oauth gateway)
//   - MEMORY.md, 2 topic files, 3 journal entries for atlas, and shared/MEMORY.md readable via memory/store.
func TestSEEDBOTS_AC1_EmptyDBRosterHistorySkillsRoutinesMCPMemory(t *testing.T) {
	root := seedCoreRepoRoot(t)
	ctx := context.Background()
	store, seedStore, clk, logger := openSeedBotsSQLite(t)

	runner, err := seed.NewRunner(seedStore, seed.WithFS(seedBotsFS(t, root)), seed.WithLogger(logger))
	if err != nil {
		t.Fatalf("NewRunner: %v", err)
	}
	rep, err := runner.Run(ctx, seed.RunOptions{})
	if err != nil {
		t.Fatalf("Runner.Run: %v", err)
	}
	if rep.TotalRecords != seedBotsTotalRecords || rep.RowsChanged != seedBotsTotalRecords {
		t.Fatalf("Run #1 = (total=%d, changed=%d), want (%d, %d)",
			rep.TotalRecords, rep.RowsChanged, seedBotsTotalRecords, seedBotsTotalRecords)
	}

	// Verify exact row counts for every SEED-BOTS table.
	wantCounts := map[string]int{
		"bots":                    5,
		"channels":                1,
		"channel_members":         3,
		"conversations":           10,
		"runs":                    10,
		"messages":                35,
		"tool_calls":              18,
		"skills":                  3,
		"skill_revisions":         3,
		"teach_recordings":        1,
		"routines":                2,
		"routine_triggers":        2,
		"webhook_endpoints":       1,
		"routine_runs":            4,
		"routine_items":           2,
		"mcp_servers":             2,
		"mcp_gateway_connections": 1,
		"bot_grants":              1,
		"memory_files":            4,
		"memory_journal":          3,
	}
	for table, want := range wantCounts {
		assertTableCount(t, store.SQLDB(), table, want)
	}

	botsRepoStore, err := botsstore.NewFromSQL(store.SQLDB(), botsstore.DialectSQLite, botsstore.WithClock(clk), botsstore.WithLogger(logger))
	if err != nil {
		t.Fatalf("botsstore.NewFromSQL: %v", err)
	}
	routinesRepoStore, err := routinesstore.New(routinesstore.DialectSQLite, store.SQLDB(), routinesstore.WithLogger(logger))
	if err != nil {
		t.Fatalf("routinesstore.New: %v", err)
	}
	mcpSkillsRepoStore, err := mcpskillsstore.New(mcpskillsstore.DialectSQLite, store.SQLDB(), mcpskillsstore.WithClock(clk), mcpskillsstore.WithLogger(logger))
	if err != nil {
		t.Fatalf("mcpskillsstore.New: %v", err)
	}

	acmeCtx := ports.WithAccount(ctx, seedCoreAcmeID)
	globexCtx := ports.WithAccount(ctx, seedCoreGlobexID)

	// 1. Bots: 4 in acme + 1 in globex, all model roles on fake / fake-smart.
	acmeBots, err := botsRepoStore.Bots().List(acmeCtx, ports.ListOpts{Limit: 20})
	if err != nil {
		t.Fatalf("Bots.List(acme): %v", err)
	}
	if len(acmeBots.Items) != 4 {
		t.Fatalf("acme bots count = %d, want 4", len(acmeBots.Items))
	}
	acmeBotNames := make([]string, 0, len(acmeBots.Items))
	for _, b := range acmeBots.Items {
		acmeBotNames = append(acmeBotNames, b.Name)
		assertBotModelRolesFakeSmart(t, b)
	}
	slices.Sort(acmeBotNames)
	if !slices.Equal(acmeBotNames, []string{"atlas", "ledger", "relay", "scout"}) {
		t.Errorf("acme bot names = %v, want [atlas ledger relay scout]", acmeBotNames)
	}

	globexBots, err := botsRepoStore.Bots().List(globexCtx, ports.ListOpts{Limit: 20})
	if err != nil {
		t.Fatalf("Bots.List(globex): %v", err)
	}
	if len(globexBots.Items) != 1 || globexBots.Items[0].Name != "nova" || globexBots.Items[0].ID != seedBotsNovaID {
		t.Fatalf("globex bots = %+v, want single bot nova (%s)", globexBots.Items, seedBotsNovaID)
	}
	assertBotModelRolesFakeSmart(t, globexBots.Items[0])

	// 2. Channel `ops` with 3 bots + 3 direct conversations for atlas with tool activity.
	chans, err := botsRepoStore.Channels().List(acmeCtx, ports.ListOpts{Limit: 20})
	if err != nil {
		t.Fatalf("Channels.List(acme): %v", err)
	}
	if len(chans.Items) != 1 || chans.Items[0].Name != "ops" || chans.Items[0].LeadBotID == nil || *chans.Items[0].LeadBotID != seedBotsAtlasID || chans.Items[0].Routing != "lead" {
		t.Fatalf("acme channels = %+v, want ops channel led by atlas", chans.Items)
	}
	members, err := botsRepoStore.ChannelMembers().ListByChannel(acmeCtx, seedBotsOpsChannelID)
	if err != nil {
		t.Fatalf("ChannelMembers.ListByChannel(ops): %v", err)
	}
	if len(members) != 3 {
		t.Fatalf("ops channel members = %d, want 3", len(members))
	}
	memberIDs := make([]string, 0, len(members))
	for _, m := range members {
		if m.MemberKind != "bot" {
			t.Errorf("ops member %s kind = %q, want bot", m.MemberID, m.MemberKind)
		}
		memberIDs = append(memberIDs, m.MemberID)
	}
	slices.Sort(memberIDs)
	if !slices.Equal(memberIDs, []string{seedBotsAtlasID, seedBotsScoutID, seedBotsLedgerID}) {
		t.Errorf("ops member IDs = %v, want atlas/scout/ledger", memberIDs)
	}

	atlasConvs, err := botsRepoStore.Conversations().ListByBot(acmeCtx, seedBotsAtlasID, ports.ListOpts{Limit: 20})
	if err != nil {
		t.Fatalf("Conversations.ListByBot(atlas): %v", err)
	}
	if len(atlasConvs.Items) != 3 {
		t.Fatalf("atlas direct conversations = %d, want 3", len(atlasConvs.Items))
	}
	totalToolCalls := 0
	for _, c := range atlasConvs.Items {
		if c.Kind != "direct" {
			t.Errorf("conversation %s kind = %q, want direct", c.ID, c.Kind)
		}
		msgs, err := botsRepoStore.Messages().ListByConversation(acmeCtx, c.ID, ports.ListOpts{Limit: 20})
		if err != nil {
			t.Fatalf("Messages.ListByConversation(%s): %v", c.ID, err)
		}
		if len(msgs.Items) < 3 {
			t.Errorf("conversation %s messages = %d, want >= 3", c.ID, len(msgs.Items))
		}
		runs, err := botsRepoStore.Runs().ListByConversation(acmeCtx, c.ID, ports.ListOpts{Limit: 20})
		if err != nil {
			t.Fatalf("Runs.ListByConversation(%s): %v", c.ID, err)
		}
		if len(runs.Items) != 1 || runs.Items[0].Status != "done" {
			t.Fatalf("conversation %s runs = %+v, want 1 done run", c.ID, runs.Items)
		}
		tcs, err := botsRepoStore.ToolCalls().ListByRun(acmeCtx, runs.Items[0].ID, ports.ListOpts{Limit: 20})
		if err != nil {
			t.Fatalf("ToolCalls.ListByRun(%s): %v", runs.Items[0].ID, err)
		}
		if len(tcs.Items) == 0 {
			t.Errorf("conversation %s run %s has 0 tool calls, want >= 1", c.ID, runs.Items[0].ID)
		}
		totalToolCalls += len(tcs.Items)
	}
	if totalToolCalls != 6 {
		t.Errorf("atlas total tool calls across 3 conversations = %d, want 6", totalToolCalls)
	}

	// CR-029: scout, ledger, and relay also carry seeded direct conversations, done runs,
	// multi-turn transcripts, and recorded tool calls.
	for _, botCheck := range []struct {
		name      string
		id        string
		wantConvs int
		wantTools int
	}{
		{name: "scout", id: seedBotsScoutID, wantConvs: 2, wantTools: 4},
		{name: "ledger", id: seedBotsLedgerID, wantConvs: 2, wantTools: 4},
		{name: "relay", id: seedBotsRelayID, wantConvs: 2, wantTools: 4},
	} {
		convs, err := botsRepoStore.Conversations().ListByBot(acmeCtx, botCheck.id, ports.ListOpts{Limit: 20})
		if err != nil {
			t.Fatalf("Conversations.ListByBot(%s): %v", botCheck.name, err)
		}
		if len(convs.Items) != botCheck.wantConvs {
			t.Fatalf("%s direct conversations = %d, want %d", botCheck.name, len(convs.Items), botCheck.wantConvs)
		}
		botToolCalls := 0
		for _, c := range convs.Items {
			msgs, err := botsRepoStore.Messages().ListByConversation(acmeCtx, c.ID, ports.ListOpts{Limit: 20})
			if err != nil {
				t.Fatalf("Messages.ListByConversation(%s/%s): %v", botCheck.name, c.ID, err)
			}
			if len(msgs.Items) < 3 {
				t.Errorf("%s conversation %s messages = %d, want >= 3", botCheck.name, c.ID, len(msgs.Items))
			}
			runs, err := botsRepoStore.Runs().ListByConversation(acmeCtx, c.ID, ports.ListOpts{Limit: 20})
			if err != nil {
				t.Fatalf("Runs.ListByConversation(%s/%s): %v", botCheck.name, c.ID, err)
			}
			if len(runs.Items) != 1 || runs.Items[0].Status != "done" {
				t.Fatalf("%s conversation %s runs = %+v, want 1 done run", botCheck.name, c.ID, runs.Items)
			}
			tcs, err := botsRepoStore.ToolCalls().ListByRun(acmeCtx, runs.Items[0].ID, ports.ListOpts{Limit: 20})
			if err != nil {
				t.Fatalf("ToolCalls.ListByRun(%s/%s): %v", botCheck.name, runs.Items[0].ID, err)
			}
			botToolCalls += len(tcs.Items)
		}
		if botToolCalls != botCheck.wantTools {
			t.Errorf("%s total tool calls = %d, want %d", botCheck.name, botToolCalls, botCheck.wantTools)
		}
	}

	// 3. Skills: export-leads (taught), weekly-report (authored), linkedin-post (plugin).
	skillsPage, err := mcpSkillsRepoStore.Skills().List(acmeCtx, ports.ListOpts{Limit: 20})
	if err != nil {
		t.Fatalf("Skills.List(acme): %v", err)
	}
	if len(skillsPage.Items) != 3 {
		t.Fatalf("acme skills = %d, want 3", len(skillsPage.Items))
	}
	gotSkills := make(map[string]mcpskillsstore.Skill, len(skillsPage.Items))
	for _, sk := range skillsPage.Items {
		gotSkills[sk.Name] = sk
		if sk.BotID == nil || *sk.BotID != seedBotsAtlasID {
			t.Errorf("skill %s bot_id = %v, want %s", sk.Name, sk.BotID, seedBotsAtlasID)
		}
		if !sk.Enabled || sk.Revision != 1 {
			t.Errorf("skill %s enabled=%v revision=%d, want true/1", sk.Name, sk.Enabled, sk.Revision)
		}
		revs, err := mcpSkillsRepoStore.SkillRevisions().ListBySkill(acmeCtx, sk.ID, ports.ListOpts{Limit: 10})
		if err != nil {
			t.Fatalf("SkillRevisions.ListBySkill(%s): %v", sk.Name, err)
		}
		if len(revs.Items) != 1 || revs.Items[0].Digest != sk.Digest {
			t.Errorf("skill %s revisions = %+v, want 1 matching digest", sk.Name, revs.Items)
		}
	}
	wantSources := map[string]string{
		"export-leads":  "taught",
		"weekly-report": "authored",
		"linkedin-post": "plugin",
	}
	for name, wantSource := range wantSources {
		sk, ok := gotSkills[name]
		if !ok {
			t.Fatalf("missing skill %q", name)
		}
		if sk.Source != wantSource {
			t.Errorf("skill %q source = %q, want %q", name, sk.Source, wantSource)
		}
	}
	// Every seeded skill must store a canonical bundle digest distinct from its
	// content_ref blob SHA-256, and linkedin-post must match the full bundle under
	// examples/skills/linkedin-post/ (SKILL.md + manifest.json + replay.yaml).
	for _, sk := range gotSkills {
		rawBlobSHA := strings.TrimPrefix(sk.ContentRef, "blob:")
		if sk.Digest == "sha256:"+rawBlobSHA {
			t.Errorf("skill %q digest %q must be canonical bundle digest, not raw content_ref blob hash", sk.Name, sk.Digest)
		}
	}
	loadedLinkedIn, err := skillloader.Load(filepath.Join(root, "examples", "skills", "linkedin-post"),
		skillloader.WithSource(skillloader.SourcePlugin),
		skillloader.WithScope(skillloader.ScopeBot),
		skillloader.WithRevision(1),
	)
	if err != nil {
		t.Fatalf("skillloader.Load(examples/skills/linkedin-post): %v", err)
	}
	if gotSkills["linkedin-post"].Digest != loadedLinkedIn.Digest {
		t.Errorf("linkedin-post digest = %q, want canonical bundle digest %q", gotSkills["linkedin-post"].Digest, loadedLinkedIn.Digest)
	}
	recs, err := mcpSkillsRepoStore.TeachRecordings().ListByBot(acmeCtx, seedBotsAtlasID, ports.ListOpts{Limit: 10})
	if err != nil {
		t.Fatalf("TeachRecordings.ListByBot(atlas): %v", err)
	}
	if len(recs.Items) != 1 || recs.Items[0].Status != "drafted" || recs.Items[0].SkillID == nil || *recs.Items[0].SkillID != gotSkills["export-leads"].ID {
		t.Errorf("teach recordings = %+v, want 1 drafted recording linked to export-leads", recs.Items)
	}

	// 4. Routines: morning-brief (schedule) + build-watch (webhook) with canonical FireID history.
	rtns, err := routinesRepoStore.Routines().List(acmeCtx, ports.ListOpts{Limit: 20})
	if err != nil {
		t.Fatalf("Routines.List(acme): %v", err)
	}
	if len(rtns.Items) != 2 {
		t.Fatalf("acme routines = %d, want 2", len(rtns.Items))
	}
	trgsMorning, err := routinesRepoStore.Triggers().ListByRoutine(acmeCtx, seedBotsMorningBriefID)
	if err != nil {
		t.Fatalf("RoutineTriggers(morning-brief): %v", err)
	}
	if len(trgsMorning) != 1 || trgsMorning[0].Kind != "schedule" {
		t.Fatalf("morning-brief triggers = %+v, want 1 schedule trigger", trgsMorning)
	}
	sched, err := routinescloud.ParseScheduleSpec(json.RawMessage(trgsMorning[0].Spec))
	if err != nil {
		t.Fatalf("ParseScheduleSpec(morning-brief): %v", err)
	}
	if sched.Location().String() != "America/New_York" {
		t.Errorf("morning-brief schedule tz = %q, want America/New_York", sched.Location().String())
	}

	trgsBuild, err := routinesRepoStore.Triggers().ListByRoutine(acmeCtx, seedBotsBuildWatchID)
	if err != nil {
		t.Fatalf("RoutineTriggers(build-watch): %v", err)
	}
	if len(trgsBuild) != 1 || trgsBuild[0].Kind != "webhook" {
		t.Fatalf("build-watch triggers = %+v, want 1 webhook trigger", trgsBuild)
	}
	whEp, err := routinesRepoStore.Webhooks().GetByRoutine(acmeCtx, seedBotsBuildWatchID)
	if err != nil {
		t.Fatalf("WebhookEndpoints.GetByRoutine(build-watch): %v", err)
	}
	if !strings.HasPrefix(whEp.SecretHash, "sha256:") || len(whEp.SecretHash) != len("sha256:")+64 {
		t.Errorf("webhook secret_hash = %q, want sha256:<64 hex chars>", whEp.SecretHash)
	}

	wantFires := []struct {
		routineID   string
		triggerID   string
		scheduledAt string
		eventID     string
		status      string
	}{
		{seedBotsMorningBriefID, seedBotsMorningTrgID, "2026-01-06T14:00:00Z", "", "done"},
		{seedBotsMorningBriefID, seedBotsMorningTrgID, "2026-01-07T14:00:00Z", "", "done"},
		{seedBotsBuildWatchID, seedBotsBuildTrgID, "2026-01-06T18:15:00Z", "evt-build-4102", "done"},
		{seedBotsBuildWatchID, seedBotsBuildTrgID, "2026-01-07T11:30:00Z", "evt-build-4103", "no_changes"},
	}
	for _, wf := range wantFires {
		ts, err := time.Parse(time.RFC3339, wf.scheduledAt)
		if err != nil {
			t.Fatalf("parse %s: %v", wf.scheduledAt, err)
		}
		fid := routinesfire.FireID(wf.routineID, wf.triggerID, ts, wf.eventID)
		rr, err := routinesRepoStore.Runs().Get(acmeCtx, fid)
		if err != nil {
			t.Fatalf("RoutineRuns.Get(%s): %v", fid, err)
		}
		if rr.Status != wf.status || rr.RoutineID != wf.routineID || rr.TriggerID != wf.triggerID {
			t.Errorf("routine_run %s = %+v, want status=%s routine=%s trigger=%s", fid, rr, wf.status, wf.routineID, wf.triggerID)
		}
	}

	// 5. MCP servers: fixture (granted to atlas) + fixture-oauth (gateway).
	mcpPage, err := mcpSkillsRepoStore.MCPServers().List(acmeCtx, ports.ListOpts{Limit: 20})
	if err != nil {
		t.Fatalf("MCPServers.List(acme): %v", err)
	}
	if len(mcpPage.Items) != 2 {
		t.Fatalf("acme mcp_servers = %d, want 2", len(mcpPage.Items))
	}
	mcpByName := make(map[string]mcpskillsstore.MCPServer, 2)
	for _, srv := range mcpPage.Items {
		mcpByName[srv.Name] = srv
		cfg, err := mcpregistry.FromStoreModel(srv)
		if err != nil {
			t.Fatalf("mcpregistry.FromStoreModel(%s): %v", srv.Name, err)
		}
		if cfg.Transport != mcpregistry.TransportStreamableHTTP {
			t.Errorf("mcp %s transport = %q, want streamable-http", srv.Name, cfg.Transport)
		}
	}
	if mcpByName["fixture"].ID != seedBotsFixtureMCPID || mcpByName["fixture"].Health == nil || *mcpByName["fixture"].Health != "healthy" {
		t.Errorf("fixture mcp server = %+v, want healthy id=%s", mcpByName["fixture"], seedBotsFixtureMCPID)
	}
	if mcpByName["fixture-oauth"].ID != seedBotsFixtureOAuthMCPID || mcpByName["fixture-oauth"].RunsOn != "gateway" {
		t.Errorf("fixture-oauth mcp server = %+v, want runs_on=gateway id=%s", mcpByName["fixture-oauth"], seedBotsFixtureOAuthMCPID)
	}
	gwConn, err := mcpSkillsRepoStore.MCPGatewayConnections().GetByServerID(acmeCtx, seedBotsFixtureOAuthMCPID)
	if err != nil {
		t.Fatalf("MCPGatewayConnections.GetByServerID(fixture-oauth): %v", err)
	}
	if gwConn.Status != "auth_required" || len(gwConn.TokenCiphertext) != 0 {
		t.Errorf("fixture-oauth gateway connection = %+v, want status=auth_required and empty token_ciphertext", gwConn)
	}
	atlasGrants, err := botsRepoStore.BotGrants().ListByBot(acmeCtx, seedBotsAtlasID)
	if err != nil {
		t.Fatalf("BotGrants.ListByBot(atlas): %v", err)
	}
	if len(atlasGrants) != 1 || atlasGrants[0].Kind != "mcp" || atlasGrants[0].Ref != "fixture" {
		t.Errorf("atlas bot_grants = %+v, want single mcp grant to fixture", atlasGrants)
	}

	// 6. Memory: MEMORY.md + 2 topic files + 3 journal entries for atlas + shared/MEMORY.md.
	memFS, err := memstore.New(memstore.Config{
		MemoryFiles: botsRepoStore.MemoryFiles(),
		Journal:     botsRepoStore.MemoryJournal(),
		BotRepo:     botsRepoStore.Bots(),
		Clock:       clk,
	})
	if err != nil {
		t.Fatalf("memstore.New: %v", err)
	}
	runMem, err := memFS.LoadForRun(acmeCtx, seedBotsAtlasID)
	if err != nil {
		t.Fatalf("memFS.LoadForRun(atlas): %v", err)
	}
	if !strings.Contains(runMem.Memory, "Atlas Memory Index") {
		t.Errorf("atlas MEMORY.md missing expected heading: %q", runMem.Memory)
	}
	if !strings.Contains(runMem.SharedMemory, "Acme Robotics Shared Memory") {
		t.Errorf("shared/MEMORY.md missing expected heading: %q", runMem.SharedMemory)
	}
	atlasFiles, err := memFS.List(acmeCtx, seedBotsAtlasID)
	if err != nil {
		t.Fatalf("memFS.List(atlas): %v", err)
	}
	atlasFilePaths := make([]string, 0, len(atlasFiles))
	for _, f := range atlasFiles {
		atlasFilePaths = append(atlasFilePaths, f.Path)
	}
	slices.Sort(atlasFilePaths)
	wantPaths := []string{"MEMORY.md", "memory/crm-workflow.md", "memory/release-cadence.md"}
	if !slices.Equal(atlasFilePaths, wantPaths) {
		t.Errorf("atlas memory files = %v, want %v", atlasFilePaths, wantPaths)
	}
	journalEntries, err := memFS.ListJournal(acmeCtx, seedBotsAtlasID, "", 20)
	if err != nil {
		t.Fatalf("memFS.ListJournal(atlas): %v", err)
	}
	if len(journalEntries) != 3 {
		t.Errorf("atlas memory_journal entries = %d, want 3", len(journalEntries))
	}

	// Cross-tenant isolation check: globex cannot read acme's channels, skills, routines, MCP, or memory.
	globexChans, err := botsRepoStore.Channels().List(globexCtx, ports.ListOpts{Limit: 10})
	if err != nil {
		t.Fatalf("Channels.List(globex): %v", err)
	}
	if len(globexChans.Items) != 0 {
		t.Errorf("globex channels = %d, want 0", len(globexChans.Items))
	}
	globexSkills, err := mcpSkillsRepoStore.Skills().List(globexCtx, ports.ListOpts{Limit: 10})
	if err != nil {
		t.Fatalf("Skills.List(globex): %v", err)
	}
	if len(globexSkills.Items) != 0 {
		t.Errorf("globex skills = %d, want 0", len(globexSkills.Items))
	}
}

func assertBotModelRolesFakeSmart(t *testing.T, b botsstore.Bot) {
	t.Helper()
	var roles engineregistry.ModelRoles
	if err := json.Unmarshal(b.Models, &roles); err != nil {
		t.Fatalf("bot %s models unmarshal: %v", b.Name, err)
	}
	check := func(role string, ref *engineregistry.ModelRef) {
		if ref == nil {
			t.Errorf("bot %s role %s is nil, want fake/fake-smart", b.Name, role)
			return
		}
		if ref.Engine != "fake" || ref.Model != "fake-smart" {
			t.Errorf("bot %s role %s = %s/%s, want fake/fake-smart", b.Name, role, ref.Engine, ref.Model)
		}
	}
	check("main", &roles.Main)
	check("computer", roles.Computer)
	check("approval", roles.Approval)
	check("upkeep", roles.Upkeep)
	if b.ApprovalMode != "ask" {
		t.Errorf("bot %s approval_mode = %q, want ask", b.Name, b.ApprovalMode)
	}
	if !b.MemoryOn {
		t.Errorf("bot %s memory_on = false, want true", b.Name)
	}
}

// TestSEEDBOTS_AC2_IdempotentSecondRun proves AC-2:
// Running seed a second time reports 0 rows changed across all SEED-CORE and
// SEED-BOTS manifests (110-bots through 160-memory).
func TestSEEDBOTS_AC2_IdempotentSecondRun(t *testing.T) {
	root := seedCoreRepoRoot(t)
	ctx := context.Background()
	_, seedStore, _, logger := openSeedBotsSQLite(t)

	runner, err := seed.NewRunner(seedStore, seed.WithFS(seedBotsFS(t, root)), seed.WithLogger(logger))
	if err != nil {
		t.Fatalf("NewRunner: %v", err)
	}

	r1, err := runner.Run(ctx, seed.RunOptions{})
	if err != nil {
		t.Fatalf("Run #1: %v", err)
	}
	if r1.RowsChanged != seedBotsTotalRecords {
		t.Fatalf("Run #1 rowsChanged = %d, want %d", r1.RowsChanged, seedBotsTotalRecords)
	}

	r2, err := runner.Run(ctx, seed.RunOptions{})
	if err != nil {
		t.Fatalf("Run #2: %v", err)
	}
	if r2.RowsChanged != 0 {
		t.Fatalf("Run #2 rowsChanged = %d, want 0 (idempotent)", r2.RowsChanged)
	}
	for _, m := range r2.Manifests {
		if m.Changed != 0 || m.Unchanged != m.Total {
			t.Errorf("Run #2 manifest %s: changed=%d unchanged=%d total=%d, want 0/%d/%d",
				m.File, m.Changed, m.Unchanged, m.Total, m.Total, m.Total)
		}
	}

	// If TEST_DATABASE_URL is set, also verify PostgresStore end-to-end.
	if dsn := strings.TrimSpace(os.Getenv("TEST_DATABASE_URL")); dsn != "" {
		db, err := sql.Open("pgx", dsn)
		if err != nil {
			t.Fatalf("sql.Open: %v", err)
		}
		defer db.Close()
		pgStore, err := seed.NewPostgresStore(db)
		if err != nil {
			t.Fatalf("NewPostgresStore: %v", err)
		}
		pgRunner, err := seed.NewRunner(pgStore, seed.WithFS(os.DirFS(filepath.Join(root, "seed", "manifests"))))
		if err != nil {
			t.Fatalf("NewRunner(pg): %v", err)
		}
		if _, err := pgRunner.Run(ctx, seed.RunOptions{}); err != nil {
			t.Fatalf("pg Run #1: %v", err)
		}
		pgR2, err := pgRunner.Run(ctx, seed.RunOptions{})
		if err != nil {
			t.Fatalf("pg Run #2: %v", err)
		}
		if pgR2.RowsChanged != 0 {
			t.Fatalf("pg Run #2 rowsChanged = %d, want 0", pgR2.RowsChanged)
		}
	}
}

// TestSEEDBOTS_AC3_ResetIdempotencyAndOwnerAcmeUsable proves AC-3:
// `make seed -- --reset` cleanly deletes SEED-BOTS + SEED-CORE tables in reverse
// FK order, restores canonical state after drift, stays idempotent on re-run,
// and leaves the workspace immediately usable by `owner@acme.test`.
func TestSEEDBOTS_AC3_ResetIdempotencyAndOwnerAcmeUsable(t *testing.T) {
	root := seedCoreRepoRoot(t)
	ctx := context.Background()
	store, seedStore, clk, logger := openSeedBotsSQLite(t)

	runner, err := seed.NewRunner(seedStore, seed.WithFS(seedBotsFS(t, root)), seed.WithLogger(logger))
	if err != nil {
		t.Fatalf("NewRunner: %v", err)
	}
	if _, err := runner.Run(ctx, seed.RunOptions{}); err != nil {
		t.Fatalf("initial Run: %v", err)
	}

	// Introduce drift across multiple SEED-BOTS tables so --reset visibly restores canonical state.
	mutations := []string{
		`UPDATE bots SET approval_mode = 'auto' WHERE id = '` + seedBotsAtlasID + `'`,
		`UPDATE channels SET routing = 'auto' WHERE id = '` + seedBotsOpsChannelID + `'`,
		`UPDATE skills SET enabled = 0 WHERE name = 'export-leads'`,
		`UPDATE routines SET enabled = 0 WHERE name = 'morning-brief'`,
		`UPDATE mcp_servers SET health = 'unhealthy' WHERE name = 'fixture'`,
		`UPDATE memory_files SET content = 'drifted content' WHERE bot_id = '` + seedBotsAtlasID + `' AND path = 'MEMORY.md'`,
	}
	for _, stmt := range mutations {
		if _, err := store.SQLDB().ExecContext(ctx, stmt); err != nil {
			t.Fatalf("mutate %s: %v", stmt, err)
		}
	}

	resetRep, err := runner.Run(ctx, seed.RunOptions{Reset: true})
	if err != nil {
		t.Fatalf("Run --reset: %v", err)
	}
	if resetRep.RowsReset != seedBotsTotalRecords || resetRep.RowsChanged != seedBotsTotalRecords {
		t.Fatalf("Run --reset = (reset=%d, changed=%d), want (%d, %d)",
			resetRep.RowsReset, resetRep.RowsChanged, seedBotsTotalRecords, seedBotsTotalRecords)
	}

	afterRep, err := runner.Run(ctx, seed.RunOptions{})
	if err != nil {
		t.Fatalf("Run after --reset: %v", err)
	}
	if afterRep.RowsChanged != 0 {
		t.Fatalf("Run after --reset rowsChanged = %d, want 0", afterRep.RowsChanged)
	}

	// Verify canonical state restored after --reset.
	var approvalMode, routing, mcpHealth, memContent string
	var skillEnabled, routineEnabled bool
	if err := store.SQLDB().QueryRow(`SELECT approval_mode FROM bots WHERE id = ?`, seedBotsAtlasID).Scan(&approvalMode); err != nil {
		t.Fatalf("query atlas approval_mode: %v", err)
	}
	if approvalMode != "ask" {
		t.Errorf("atlas approval_mode after --reset = %q, want ask", approvalMode)
	}
	if err := store.SQLDB().QueryRow(`SELECT routing FROM channels WHERE id = ?`, seedBotsOpsChannelID).Scan(&routing); err != nil {
		t.Fatalf("query ops routing: %v", err)
	}
	if routing != "lead" {
		t.Errorf("ops routing after --reset = %q, want lead", routing)
	}
	if err := store.SQLDB().QueryRow(`SELECT enabled FROM skills WHERE name = 'export-leads'`).Scan(&skillEnabled); err != nil {
		t.Fatalf("query export-leads enabled: %v", err)
	}
	if !skillEnabled {
		t.Errorf("export-leads enabled after --reset = false, want true")
	}
	if err := store.SQLDB().QueryRow(`SELECT enabled FROM routines WHERE name = 'morning-brief'`).Scan(&routineEnabled); err != nil {
		t.Fatalf("query morning-brief enabled: %v", err)
	}
	if !routineEnabled {
		t.Errorf("morning-brief enabled after --reset = false, want true")
	}
	if err := store.SQLDB().QueryRow(`SELECT health FROM mcp_servers WHERE name = 'fixture'`).Scan(&mcpHealth); err != nil {
		t.Fatalf("query fixture health: %v", err)
	}
	if mcpHealth != "healthy" {
		t.Errorf("fixture health after --reset = %q, want healthy", mcpHealth)
	}
	if err := store.SQLDB().QueryRow(`SELECT content FROM memory_files WHERE bot_id = ? AND path = 'MEMORY.md'`, seedBotsAtlasID).Scan(&memContent); err != nil {
		t.Fatalf("query atlas MEMORY.md: %v", err)
	}
	if !strings.Contains(memContent, "Atlas Memory Index") {
		t.Errorf("atlas MEMORY.md after --reset = %q, want canonical index", memContent)
	}

	// Verify owner@acme.test signs in cleanly after --reset and holds permissions
	// for bots, channels, skills, routines, MCP, and memory in acme.
	h := startSeedCoreAuthHarness(t, root, store, clk, logger)
	sess := signInPersonaViaFakeIDP(t, h, "owner@acme.test")
	if strings.TrimSpace(sessionToken(sess)) == "" {
		t.Fatal("expected non-empty access token for owner@acme.test")
	}
	ownerPerms := expectedPermissionsForRole(t, h.enf, "owner")
	for _, perm := range []string{"bot:read", "channel:read", "conversation:read", "skill:read", "routine:read", "mcp_server:read", "memory:read"} {
		if !slices.Contains(ownerPerms, perm) {
			t.Errorf("owner@acme.test missing expected Casbin permission %q (have %v)", perm, ownerPerms)
		}
	}
}

// TestSEEDBOTS_AC4_ManifestValidationOrderNoSecretsAndReadme proves AC-4:
// seed/manifests validates cleanly from a clean checkout, all six SEED-BOTS
// manifests are registered in dependency order in 000-index.yaml after SEED-CORE,
// zero plaintext secrets appear in manifests, and seed/seed-bots/README.md
// documents every manifest and its ACs.
func TestSEEDBOTS_AC4_ManifestValidationOrderNoSecretsAndReadme(t *testing.T) {
	root := seedCoreRepoRoot(t)
	manifestsDir := filepath.Join(root, "seed", "manifests")
	fsys := os.DirFS(manifestsDir)

	if err := seed.ValidateDir(fsys); err != nil {
		t.Fatalf("ValidateDir(seed/manifests): %v", err)
	}
	manifests, err := seed.LoadManifests(fsys)
	if err != nil {
		t.Fatalf("LoadManifests(seed/manifests): %v", err)
	}

	pos := make(map[string]int, len(manifests))
	for i, m := range manifests {
		pos[m.File] = i
	}
	prev := pos["050-oidc.yaml"]
	for _, f := range seedBotsManifestFiles {
		idx, ok := pos[f]
		if !ok {
			t.Fatalf("manifest %s missing from seed/manifests/000-index.yaml", f)
		}
		if idx <= prev {
			t.Errorf("manifest %s out of dependency order (idx=%d <= prev=%d)", f, idx, prev)
		}
		prev = idx

		raw, err := os.ReadFile(filepath.Join(manifestsDir, f))
		if err != nil {
			t.Fatalf("read %s: %v", f, err)
		}
		text := string(raw)
		for _, forbidden := range []string{"BEGIN PRIVATE KEY", "sk-live-", "ghp_", "xoxb-"} {
			if strings.Contains(text, forbidden) {
				t.Errorf("manifest %s contains forbidden secret marker %q", f, forbidden)
			}
		}
	}

	readmePath := filepath.Join(root, "seed", "seed-bots", "README.md")
	rawReadme, err := os.ReadFile(readmePath)
	if err != nil {
		t.Fatalf("read %s: %v", readmePath, err)
	}
	readme := string(rawReadme)
	for _, token := range []string{
		"110-bots.yaml",
		"120-conversations.yaml",
		"130-skills.yaml",
		"140-routines.yaml",
		"150-mcp.yaml",
		"160-memory.yaml",
		"AC-1",
		"AC-2",
		"AC-3",
		"AC-4",
	} {
		if !strings.Contains(readme, token) {
			t.Errorf("seed/seed-bots/README.md missing reference to %q", token)
		}
	}
}

const (
	seedExportLeadsSkillMD = `---
name: export-leads
description: Export this week's qualified leads from the Acme CRM to a workspace CSV file.
---

# Export Leads

## Steps
1. Open https://hugo.localtest.me/fake/sites/crm.
2. Click ` + "`btn-export`" + ` to export this week's qualified leads to a workspace CSV file.
3. Return the exported row count and CSV workspace path.
`

	seedWeeklyReportSkillMD = `---
name: weekly-report
description: Compile weekly revenue, pipeline, and ops highlights into an executive digest.
---

# Weekly Report

## Steps
1. Read ` + "`memory/release-cadence.md`" + ` for the weekly executive digest structure.
2. Summarize revenue, active pipeline, and ` + "`#ops`" + ` highlights for ` + "`owner@acme.test`" + `.
3. Ask for human approval before sending the digest externally.
`
)

// TestSEEDBOTS_SkillBundleDigestVerification is a regression test ensuring all
// three seeded skills (`export-leads`, `weekly-report`, `linkedin-post`) and
// their revision-1 rows store canonical bundle digests computed by
// loader.ComputeDigest / ports.ComputeSkillBundleDigest (distinct from
// content_ref blob hashes) and pass skillstore.Store.LoadRevision without
// ErrDigestMismatch (including SKILL.md + manifest.json + replay.yaml for
// linkedin-post).
func TestSEEDBOTS_SkillBundleDigestVerification(t *testing.T) {
	root := seedCoreRepoRoot(t)
	ctx := context.Background()
	store, seedStore, clk, logger := openSeedBotsSQLite(t)

	runner, err := seed.NewRunner(seedStore, seed.WithFS(seedBotsFS(t, root)), seed.WithLogger(logger))
	if err != nil {
		t.Fatalf("NewRunner: %v", err)
	}
	if _, err := runner.Run(ctx, seed.RunOptions{}); err != nil {
		t.Fatalf("Runner.Run: %v", err)
	}

	mcpSkillsRepoStore, err := mcpskillsstore.New(mcpskillsstore.DialectSQLite, store.SQLDB(), mcpskillsstore.WithClock(clk), mcpskillsstore.WithLogger(logger))
	if err != nil {
		t.Fatalf("mcpskillsstore.New: %v", err)
	}

	acmeCtx := ports.WithAccount(ctx, seedCoreAcmeID)
	memBlobs := fakes.NewMemoryBlobs(clk)

	// Populate single-file SKILL.md blobs for export-leads and weekly-report.
	if _, err := memBlobs.Put(acmeCtx, bytes.NewReader([]byte(seedExportLeadsSkillMD)), "text/markdown"); err != nil {
		t.Fatalf("put export-leads blob: %v", err)
	}
	if _, err := memBlobs.Put(acmeCtx, bytes.NewReader([]byte(seedWeeklyReportSkillMD)), "text/markdown"); err != nil {
		t.Fatalf("put weekly-report blob: %v", err)
	}

	// Populate all 3 files + canonical bundle manifest JSON blob for linkedin-post.
	type seedBundleManifestFile struct {
		Path        string `json:"path"`
		BlobSHA     string `json:"blob_sha"`
		SHA256      string `json:"sha256"`
		Mode        uint32 `json:"mode"`
		Size        int64  `json:"size"`
		ContentType string `json:"content_type"`
		Executable  bool   `json:"executable"`
	}
	type seedBundleManifest struct {
		Version int                      `json:"version"`
		Digest  string                   `json:"digest"`
		Files   []seedBundleManifestFile `json:"files"`
	}

	lpDir := filepath.Join(root, "examples", "skills", "linkedin-post")
	lpFiles := []struct {
		rel string
		ct  string
	}{
		{"SKILL.md", "text/markdown"},
		{"manifest.json", "application/json"},
		{"replay.yaml", "application/yaml"},
	}
	var (
		lpBundleFiles   []skillloader.BundleFile
		lpManifestFiles []seedBundleManifestFile
	)
	for _, f := range lpFiles {
		data, err := os.ReadFile(filepath.Join(lpDir, f.rel))
		if err != nil {
			t.Fatalf("read %s: %v", f.rel, err)
		}
		info, err := memBlobs.Put(acmeCtx, bytes.NewReader(data), f.ct)
		if err != nil {
			t.Fatalf("put %s blob: %v", f.rel, err)
		}
		sum := sha256.Sum256(data)
		hexSum := hex.EncodeToString(sum[:])
		lpBundleFiles = append(lpBundleFiles, skillloader.BundleFile{
			Path:   f.rel,
			SHA256: hexSum,
			Mode:   0o644,
			Size:   int64(len(data)),
		})
		lpManifestFiles = append(lpManifestFiles, seedBundleManifestFile{
			Path:        f.rel,
			BlobSHA:     info.SHA256,
			SHA256:      hexSum,
			Mode:        0o644,
			Size:        int64(len(data)),
			ContentType: f.ct,
			Executable:  false,
		})
	}
	lpDigest := skillloader.ComputeDigest(lpBundleFiles)
	manifestJSON, err := json.Marshal(seedBundleManifest{
		Version: 1,
		Digest:  lpDigest,
		Files:   lpManifestFiles,
	})
	if err != nil {
		t.Fatalf("marshal linkedin-post manifest: %v", err)
	}
	if _, err := memBlobs.Put(acmeCtx, bytes.NewReader(manifestJSON), "application/vnd.hugo.skill-bundle+json"); err != nil {
		t.Fatalf("put linkedin-post manifest blob: %v", err)
	}

	skStore, err := skillstore.New(skillstore.Config{
		Skills:    mcpSkillsRepoStore.Skills(),
		Revisions: mcpSkillsRepoStore.SkillRevisions(),
		Blobs:     memBlobs,
		Clock:     clk,
		Logger:    logger,
	})
	if err != nil {
		t.Fatalf("skillstore.New: %v", err)
	}

	wantSkills := []struct {
		id        string
		name      string
		wantFiles []string
	}{
		{"01J0SEED000000000000SK0001", "export-leads", []string{"SKILL.md"}},
		{"01J0SEED000000000000SK0002", "weekly-report", []string{"SKILL.md"}},
		{"01J0SEED000000000000SK0003", "linkedin-post", []string{"SKILL.md", "manifest.json", "replay.yaml"}},
	}

	for _, tc := range wantSkills {
		t.Run(tc.name, func(t *testing.T) {
			saved, err := skStore.LoadRevision(acmeCtx, tc.id, 1)
			if err != nil {
				t.Fatalf("LoadRevision(%s, rev 1) failed: %v", tc.name, err)
			}
			if saved.Loaded.Digest != saved.Skill.Digest {
				t.Errorf("%s loaded digest = %q, skill digest = %q", tc.name, saved.Loaded.Digest, saved.Skill.Digest)
			}
			if saved.Loaded.Digest != saved.Revision.Digest {
				t.Errorf("%s loaded digest = %q, revision digest = %q", tc.name, saved.Loaded.Digest, saved.Revision.Digest)
			}
			if wantLoader := skillloader.ComputeDigest(saved.Loaded.Files); saved.Skill.Digest != wantLoader {
				t.Errorf("%s digest = %q, loader.ComputeDigest = %q", tc.name, saved.Skill.Digest, wantLoader)
			}
			portsFiles := make([]ports.SkillFile, 0, len(saved.Loaded.Files))
			gotPaths := make([]string, 0, len(saved.Files))
			for _, bf := range saved.Loaded.Files {
				portsFiles = append(portsFiles, ports.SkillFile{
					Path:       bf.Path,
					SHA256:     bf.SHA256,
					Executable: bf.Mode&0o111 != 0,
				})
				gotPaths = append(gotPaths, bf.Path)
			}
			if wantPorts := "sha256:" + ports.ComputeSkillBundleDigest(portsFiles); saved.Skill.Digest != wantPorts {
				t.Errorf("%s digest = %q, ports.ComputeSkillBundleDigest = %q", tc.name, saved.Skill.Digest, wantPorts)
			}
			rawBlobSHA := strings.TrimPrefix(saved.Revision.ContentRef, "blob:")
			if saved.Skill.Digest == "sha256:"+rawBlobSHA {
				t.Errorf("%s digest equals raw content_ref blob hash %q; must be canonical bundle digest", tc.name, saved.Skill.Digest)
			}
			slices.Sort(gotPaths)
			wantPaths := slices.Clone(tc.wantFiles)
			slices.Sort(wantPaths)
			if !slices.Equal(gotPaths, wantPaths) {
				t.Errorf("%s loaded files = %v, want %v", tc.name, gotPaths, wantPaths)
			}
		})
	}

	// Negative regression check: storing the raw SKILL.md SHA-256 as revision digest
	// must be rejected by skillstore.Store.LoadRevision with ErrDigestMismatch.
	var rawExportRef string
	if err := store.SQLDB().QueryRow(`SELECT content_ref FROM skill_revisions WHERE skill_id = ? AND revision = 1`, "01J0SEED000000000000SK0001").Scan(&rawExportRef); err != nil {
		t.Fatalf("query export-leads content_ref: %v", err)
	}
	rawDigest := "sha256:" + strings.TrimPrefix(rawExportRef, "blob:")
	if _, err := store.SQLDB().ExecContext(ctx, `UPDATE skill_revisions SET digest = ? WHERE skill_id = ? AND revision = 1`, rawDigest, "01J0SEED000000000000SK0001"); err != nil {
		t.Fatalf("corrupt export-leads digest: %v", err)
	}
	if _, err := skStore.LoadRevision(acmeCtx, "01J0SEED000000000000SK0001", 1); !errors.Is(err, skillstore.ErrDigestMismatch) {
		t.Fatalf("LoadRevision with raw file hash digest err = %v, want ErrDigestMismatch", err)
	}
}
