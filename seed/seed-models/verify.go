// Package seedmodels provides reusable verification suites for CAP-MDL-SEED
// (seed/manifests/185-model-profiles.yaml). Both seed/seed-models/seed_models_test.go
// and internal/seed/seedmodels_test.go invoke these checks so direct package runs
// and go-core CI execute the exact same assertions.
package seedmodels

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"maps"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"slices"
	"strings"
	"testing"
	"testing/fstest"
	"time"

	_ "github.com/jackc/pgx/v5/stdlib"

	"github.com/hugo-ai/hugo/internal/seed"
	corestore "github.com/hugo-ai/hugo/internal/store/core"
	"github.com/hugo-ai/hugo/internal/store/migrate"
	"github.com/hugo-ai/hugo/internal/store/modelprofiles"
	"github.com/hugo-ai/hugo/pkg/ports"
	"github.com/hugo-ai/hugo/pkg/ports/core/fakes"
	"github.com/hugo-ai/hugo/pkg/ports/modelselect"
)

const (
	acmeAccountID   = "01J0000000000000000000ACME"
	globexAccountID = "01J0000000000000000000GLOB"
	acmeOwnerUserID = "01J00000000000000000ACME01"
	globOwnerUserID = "01J00000000000000000GLOB01"
	atlasBotID      = "01J0SEED0000000000000B0T01"
	novaBotID       = "01J0SEED0000000000000B0T11"

	adaptiveNeonProfileID = "01J0SEED000000000000MP0001"
	tieredProfileID       = "01J0SEED000000000000MP0002"
	atlasCodingProfileID  = "01J0SEED000000000000MP0003"

	acmePolicyID   = "01J0SEED000000000000AP0001"
	globexPolicyID = "01J0SEED000000000000AP0002"

	// 3 model_profiles + 2 account_model_policies + 1 bots default_selection update = 6 records.
	modelProfilesManifestRecords = 6
)

var seedModelsManifestFiles = []string{
	"010-plans.yaml",
	"020-accounts.yaml",
	"030-users.yaml",
	"110-bots.yaml",
	"185-model-profiles.yaml",
}

func repoRoot(t *testing.T) string {
	t.Helper()
	_, file, _, ok := runtime.Caller(0)
	if !ok {
		t.Fatal("runtime.Caller failed")
	}
	return filepath.Clean(filepath.Join(filepath.Dir(file), "..", ".."))
}

// buildSeedModelsFS creates an in-memory manifest directory containing the exact
// prerequisite manifests (010-plans, 020-accounts, 030-users, 110-bots) plus
// 185-model-profiles.yaml read verbatim from seed/manifests/.
func buildSeedModelsFS(t *testing.T, root string) fstest.MapFS {
	t.Helper()
	manifestsDir := filepath.Join(root, "seed", "manifests")
	var idx strings.Builder
	idx.WriteString("version: 1\nmanifests:\n")
	fsys := fstest.MapFS{}
	for _, f := range seedModelsManifestFiles {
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

type sqliteQuerier interface {
	ExecContext(ctx context.Context, query string, args ...any) (sql.Result, error)
	QueryContext(ctx context.Context, query string, args ...any) (*sql.Rows, error)
	QueryRowContext(ctx context.Context, query string, args ...any) *sql.Row
}

type sqliteTxKey struct{}

// sqliteSeedStore adapts a migrated SQLite *sql.DB (with PRAGMA foreign_keys = ON)
// to seed.Store for full SQL natural-key upsert and --reset verification.
type sqliteSeedStore struct {
	db      *sql.DB
	colInfo map[string]map[string]string
}

func newSQLiteSeedStore(db *sql.DB) *sqliteSeedStore {
	return &sqliteSeedStore{
		db:      db,
		colInfo: make(map[string]map[string]string),
	}
}

func (s *sqliteSeedStore) q(ctx context.Context) sqliteQuerier {
	if tx, ok := ctx.Value(sqliteTxKey{}).(*sql.Tx); ok && tx != nil {
		return tx
	}
	return s.db
}

func (s *sqliteSeedStore) columns(ctx context.Context, entity string) (map[string]string, error) {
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

func (s *sqliteSeedStore) InTx(ctx context.Context, fn func(context.Context) error) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	if err := fn(context.WithValue(ctx, sqliteTxKey{}, tx)); err != nil {
		_ = tx.Rollback()
		return err
	}
	return tx.Commit()
}

func (s *sqliteSeedStore) Reset(ctx context.Context, entity string, _ bool) (int, error) {
	res, err := s.q(ctx).ExecContext(ctx, fmt.Sprintf(`DELETE FROM "%s"`, entity))
	if err != nil {
		return 0, fmt.Errorf("reset %s: %w", entity, err)
	}
	n, _ := res.RowsAffected()
	return int(n), nil
}

func (s *sqliteSeedStore) Upsert(ctx context.Context, section seed.Section, record seed.Record) (bool, error) {
	colTypes, err := s.columns(ctx, section.Entity)
	if err != nil {
		return false, err
	}
	for c := range record {
		if _, ok := colTypes[c]; !ok {
			return false, fmt.Errorf("table %s has no column %q", section.Entity, c)
		}
	}

	whereClauses := make([]string, 0, len(section.NaturalKey))
	whereArgs := make([]any, 0, len(section.NaturalKey))
	for _, nk := range section.NaturalKey {
		v := encodeSQLiteValue(record[nk])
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
			insArgs[i] = encodeSQLiteValue(insertMap[c])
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
		updArgs = append(updArgs, encodeSQLiteValue(record[c]))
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

func encodeSQLiteValue(v any) any {
	if v == nil {
		return nil
	}
	switch tv := v.(type) {
	case map[string]any, []any, []string:
		b, _ := json.Marshal(tv)
		return string(b)
	case bool:
		if tv {
			return int64(1)
		}
		return int64(0)
	default:
		return v
	}
}

func sqliteValuesEqual(existing, desired any) bool {
	if existing == nil && desired == nil {
		return true
	}
	if existing == nil || desired == nil {
		return false
	}
	switch d := desired.(type) {
	case map[string]any, []any, []string:
		var gotAny, wantAny any
		switch e := existing.(type) {
		case string:
			_ = json.Unmarshal([]byte(e), &gotAny)
		case []byte:
			_ = json.Unmarshal(e, &gotAny)
		default:
			return false
		}
		wb, _ := json.Marshal(d)
		_ = json.Unmarshal(wb, &wantAny)
		return reflect.DeepEqual(gotAny, wantAny)
	case bool:
		wantInt := int64(0)
		if d {
			wantInt = 1
		}
		switch e := existing.(type) {
		case bool:
			return e == d
		case int64:
			return e == wantInt
		default:
			return false
		}
	case string:
		switch e := existing.(type) {
		case string:
			return strings.TrimRight(e, " ") == d
		case []byte:
			return strings.TrimRight(string(e), " ") == d
		case time.Time:
			if parsed, err := time.Parse(time.RFC3339, d); err == nil {
				return e.UTC().Equal(parsed.UTC())
			}
			return false
		default:
			return fmt.Sprint(e) == d
		}
	default:
		return fmt.Sprint(existing) == fmt.Sprint(desired)
	}
}

// openMigratedSQLite runs bot migrations (including 0006_local_model_profiles.sql)
// plus core SQLite tables (accounts, users, memberships, plans) and enforces
// PRAGMA foreign_keys = ON so every FK constraint is actively checked.
func openMigratedSQLite(t *testing.T) (*sql.DB, *sqliteSeedStore, *modelprofiles.Store, *slog.Logger) {
	t.Helper()
	ctx := context.Background()
	clk := fakes.NewFakeClock(time.Date(2026, 1, 8, 12, 0, 0, 0, time.UTC))
	logger := slog.New(slog.NewJSONHandler(io.Discard, nil))

	dbPath := filepath.Join(t.TempDir(), "seedmodels.db")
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

	cStore, err := corestore.Open(ctx, corestore.Config{
		Dialect: corestore.DialectSQLite,
		DSN:     dbPath,
		Clock:   clk,
		Logger:  logger,
	})
	if err != nil {
		t.Fatalf("corestore.Open: %v", err)
	}
	t.Cleanup(func() { _ = cStore.Close() })

	if err := corestore.MigrateSQLite(ctx, cStore.SQLDB()); err != nil {
		t.Fatalf("corestore.MigrateSQLite: %v", err)
	}
	for _, stmt := range []string{
		`CREATE TABLE IF NOT EXISTS plans (
			id text PRIMARY KEY,
			name text NOT NULL,
			entitlements text NOT NULL
		)`,
		`PRAGMA foreign_keys = ON`,
	} {
		if _, err := cStore.SQLDB().ExecContext(ctx, stmt); err != nil {
			t.Fatalf("exec sqlite setup DDL: %v\n%s", err, stmt)
		}
	}

	var fkEnabled int
	if err := cStore.SQLDB().QueryRowContext(ctx, `PRAGMA foreign_keys`).Scan(&fkEnabled); err != nil {
		t.Fatalf("query PRAGMA foreign_keys: %v", err)
	}
	if fkEnabled != 1 {
		t.Fatalf("PRAGMA foreign_keys = %d, want 1", fkEnabled)
	}

	mpStore, err := modelprofiles.New(cStore.SQLDB(), modelprofiles.DialectSQLite, modelprofiles.WithClock(clk), modelprofiles.WithLogger(logger))
	if err != nil {
		t.Fatalf("modelprofiles.New: %v", err)
	}

	return cStore.SQLDB(), newSQLiteSeedStore(cStore.SQLDB()), mpStore, logger
}

// RunAC1ValidateDirAndManifestOrder proves AC1:
// seed.ValidateDir accepts seed/manifests/000-index.yaml with
// 185-model-profiles.yaml in valid dependency order after 020-accounts,
// 030-users, and 110-bots, with zero plaintext secrets.
func RunAC1ValidateDirAndManifestOrder(t *testing.T) {
	t.Helper()
	root := repoRoot(t)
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
	var mdlManifest *seed.Manifest
	for i := range manifests {
		pos[manifests[i].File] = i
		if manifests[i].File == "185-model-profiles.yaml" {
			mdlManifest = &manifests[i]
		}
	}
	if mdlManifest == nil {
		t.Fatal("185-model-profiles.yaml missing from seed/manifests/000-index.yaml")
	}

	mdlIdx := pos["185-model-profiles.yaml"]
	for _, dep := range []string{"020-accounts.yaml", "030-users.yaml", "110-bots.yaml"} {
		depIdx, ok := pos[dep]
		if !ok {
			t.Fatalf("prerequisite manifest %s missing from 000-index.yaml", dep)
		}
		if mdlIdx <= depIdx {
			t.Errorf("185-model-profiles.yaml (idx=%d) must appear after %s (idx=%d)", mdlIdx, dep, depIdx)
		}
	}

	wantDeps := []string{"020-accounts", "030-users", "110-bots"}
	if !slices.Equal(mdlManifest.DependsOn, wantDeps) {
		t.Errorf("depends_on = %v, want %v", mdlManifest.DependsOn, wantDeps)
	}

	secs := mdlManifest.NormalizedSections()
	if len(secs) != 3 {
		t.Fatalf("sections count = %d, want 3 (model_profiles, account_model_policies, bots)", len(secs))
	}
	if secs[0].Entity != "model_profiles" || len(secs[0].Records) != 3 {
		t.Errorf("section 0 = (%s, %d records), want (model_profiles, 3)", secs[0].Entity, len(secs[0].Records))
	}
	if secs[1].Entity != "account_model_policies" || len(secs[1].Records) != 2 {
		t.Errorf("section 1 = (%s, %d records), want (account_model_policies, 2)", secs[1].Entity, len(secs[1].Records))
	}
	if secs[2].Entity != "bots" || len(secs[2].Records) != 1 {
		t.Errorf("section 2 = (%s, %d records), want (bots, 1)", secs[2].Entity, len(secs[2].Records))
	}

	raw, err := os.ReadFile(filepath.Join(manifestsDir, "185-model-profiles.yaml"))
	if err != nil {
		t.Fatalf("read 185-model-profiles.yaml: %v", err)
	}
	text := string(raw)
	for _, forbidden := range []string{"BEGIN PRIVATE KEY", "sk-live-", "ghp_", "xoxb-"} {
		if strings.Contains(text, forbidden) {
			t.Errorf("185-model-profiles.yaml contains forbidden secret marker %q", forbidden)
		}
	}
}

// RunAC2TwoConsecutiveRunsIdempotent proves AC2:
// Running seed twice against a migrated SQL database with foreign keys enabled
// populates acme's 3 profiles + curated policy, globex's cloud_auto_only policy,
// and atlas's default_selection on run 1, and reports rowsChanged == 0 on run 2.
func RunAC2TwoConsecutiveRunsIdempotent(t *testing.T) {
	t.Helper()
	root := repoRoot(t)
	ctx := context.Background()
	sqlDB, seedStore, mpStore, logger := openMigratedSQLite(t)

	runner, err := seed.NewRunner(seedStore, seed.WithFS(buildSeedModelsFS(t, root)), seed.WithLogger(logger))
	if err != nil {
		t.Fatalf("NewRunner: %v", err)
	}

	r1, err := runner.Run(ctx, seed.RunOptions{})
	if err != nil {
		t.Fatalf("Run #1: %v", err)
	}
	if r1.RowsChanged != r1.TotalRecords || r1.RowsChanged == 0 {
		t.Fatalf("Run #1 = (total=%d, changed=%d), want all records changed", r1.TotalRecords, r1.RowsChanged)
	}

	var mdlReport *seed.ManifestReport
	for i := range r1.Manifests {
		if r1.Manifests[i].File == "185-model-profiles.yaml" {
			mdlReport = &r1.Manifests[i]
			break
		}
	}
	if mdlReport == nil || mdlReport.Total != modelProfilesManifestRecords || mdlReport.Changed != modelProfilesManifestRecords {
		t.Fatalf("Run #1 185-model-profiles.yaml report = %+v, want total=%d changed=%d",
			mdlReport, modelProfilesManifestRecords, modelProfilesManifestRecords)
	}

	// Second consecutive run MUST be a strict no-op (rowsChanged == 0).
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

	// Verify all seeded rows via the real GORM modelprofiles store + SQL FK checks.
	acmeCtx := ports.WithAccount(ctx, acmeAccountID)
	globexCtx := ports.WithAccount(ctx, globexAccountID)

	acmeProfiles, err := mpStore.Profiles().List(acmeCtx, ports.ListOpts{Limit: 20})
	if err != nil {
		t.Fatalf("Profiles.List(acme): %v", err)
	}
	if len(acmeProfiles.Items) != 3 {
		t.Fatalf("acme profiles count = %d, want 3", len(acmeProfiles.Items))
	}

	bySlug := make(map[string]modelselect.ModelProfile, 3)
	for _, p := range acmeProfiles.Items {
		if err := modelselect.ValidateModelProfile(p); err != nil {
			t.Errorf("profile %s failed ValidateModelProfile: %v", p.Slug, err)
		}
		if p.OwnerUserID != acmeOwnerUserID {
			t.Errorf("profile %s owner_user_id = %q, want %q", p.Slug, p.OwnerUserID, acmeOwnerUserID)
		}
		assertRowExists(t, sqlDB, "accounts", "id", p.AccountID)
		assertRowExists(t, sqlDB, "users", "id", p.OwnerUserID)
		if p.BotID != "" {
			assertRowExists(t, sqlDB, "bots", "id", p.BotID)
		}
		bySlug[p.Slug] = p
	}

	neon, ok := bySlug["adaptive-neon"]
	if !ok || neon.ID != adaptiveNeonProfileID || neon.Name != "Adaptive NEON" || neon.Scope != modelselect.ProfileScopeAccount || !neon.IsDefault {
		t.Fatalf("adaptive-neon profile = %+v, want account default Adaptive NEON (%s)", neon, adaptiveNeonProfileID)
	}
	if neon.Instructions != "use NEON model adjusting thinking based on complexity" {
		t.Errorf("adaptive-neon instructions = %q", neon.Instructions)
	}

	tiered, ok := bySlug["tiered-haiku-neon-opus"]
	if !ok || tiered.ID != tieredProfileID || tiered.Name != "Tiered Haiku / NEON / Opus" || tiered.Scope != modelselect.ProfileScopeAccount || tiered.IsDefault {
		t.Fatalf("tiered profile = %+v, want account shared Tiered Haiku / NEON / Opus (%s)", tiered, tieredProfileID)
	}

	coding, ok := bySlug["atlas-deep-coding"]
	if !ok || coding.ID != atlasCodingProfileID || coding.Name != "Atlas Deep Coding" || coding.Scope != modelselect.ProfileScopeBot || coding.BotID != atlasBotID {
		t.Fatalf("atlas-deep-coding profile = %+v, want bot-scoped Atlas Deep Coding (%s, bot=%s)", coding, atlasCodingProfileID, atlasBotID)
	}

	// Verify acme curated policy.
	acmePol, err := mpStore.Policies().GetAccountDefault(acmeCtx)
	if err != nil {
		t.Fatalf("Policies.GetAccountDefault(acme): %v", err)
	}
	if err := modelselect.ValidateAccountModelPolicy(acmePol); err != nil {
		t.Fatalf("ValidateAccountModelPolicy(acme): %v", err)
	}
	if acmePol.ID != acmePolicyID || acmePol.LockMode != modelselect.LockModeCurated || !acmePol.AllowCustomProfileText || !acmePol.AllowLocalBYOK || acmePol.MaxReasoningEffort != modelselect.ReasoningEffortHigh {
		t.Fatalf("acme policy = %+v, want curated with custom text, local BYOK, high effort", acmePol)
	}
	if !slices.Equal(acmePol.AllowedModes, modelselect.AllSelectionModes()) {
		t.Errorf("acme allowed_modes = %v, want %v", acmePol.AllowedModes, modelselect.AllSelectionModes())
	}
	assertRowExists(t, sqlDB, "users", "id", acmePol.UpdatedBy)

	// Verify globex cloud_auto_only Auto Lockdown policy & governance invariants.
	globexPol, err := mpStore.Policies().GetAccountDefault(globexCtx)
	if err != nil {
		t.Fatalf("Policies.GetAccountDefault(globex): %v", err)
	}
	if err := modelselect.ValidateAccountModelPolicy(globexPol); err != nil {
		t.Fatalf("ValidateAccountModelPolicy(globex): %v", err)
	}
	if globexPol.ID != globexPolicyID || globexPol.LockMode != modelselect.LockModeCloudAutoOnly {
		t.Fatalf("globex policy = %+v, want id=%s lock_mode=cloud_auto_only", globexPol, globexPolicyID)
	}
	if !slices.Equal(globexPol.AllowedModes, []modelselect.SelectionMode{modelselect.SelectionModeCloud}) {
		t.Errorf("globex allowed_modes = %v, want [cloud]", globexPol.AllowedModes)
	}
	if globexPol.AllowCustomProfileText || globexPol.AllowLocalBYOK || globexPol.LockedProfileID != "" {
		t.Errorf("globex cloud_auto_only invariants violated: custom=%v local=%v locked_profile=%q",
			globexPol.AllowCustomProfileText, globexPol.AllowLocalBYOK, globexPol.LockedProfileID)
	}
	assertRowExists(t, sqlDB, "users", "id", globexPol.UpdatedBy)

	// Verify atlas bots.default_selection references Adaptive NEON.
	var rawSel sql.NullString
	if err := sqlDB.QueryRowContext(ctx, `SELECT default_selection FROM bots WHERE id = ?`, atlasBotID).Scan(&rawSel); err != nil {
		t.Fatalf("query atlas default_selection: %v", err)
	}
	if !rawSel.Valid || strings.TrimSpace(rawSel.String) == "" {
		t.Fatal("atlas default_selection is NULL/empty, want Adaptive NEON profile selection")
	}
	var sel modelselect.ModelSelection
	if err := json.Unmarshal([]byte(rawSel.String), &sel); err != nil {
		t.Fatalf("unmarshal atlas default_selection: %v", err)
	}
	if err := modelselect.ValidateModelSelection(sel); err != nil {
		t.Fatalf("ValidateModelSelection(atlas): %v", err)
	}
	if sel.Mode != modelselect.SelectionModeProfile || sel.ProfileID != adaptiveNeonProfileID || sel.ReasoningEffort != modelselect.ReasoningEffortAuto {
		t.Errorf("atlas default_selection = %+v, want {mode:profile, profile_id:%s, reasoning_effort:auto}", sel, adaptiveNeonProfileID)
	}

	// If TEST_DATABASE_URL is set, also prove PostgresStore end-to-end.
	if dsn := strings.TrimSpace(os.Getenv("TEST_DATABASE_URL")); dsn != "" {
		pgDB, err := sql.Open("pgx", dsn)
		if err != nil {
			t.Fatalf("sql.Open(pgx): %v", err)
		}
		defer pgDB.Close()
		pgStore, err := seed.NewPostgresStore(pgDB)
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

// RunAC3ResetReloadsWithoutFKViolations proves AC3:
// `make seed -- --reset` cleanly resets and reloads all model_profiles,
// account_model_policies, and bots rows with foreign keys enabled, restores
// canonical state after drift, and stays idempotent on a subsequent run.
func RunAC3ResetReloadsWithoutFKViolations(t *testing.T) {
	t.Helper()
	root := repoRoot(t)
	ctx := context.Background()
	sqlDB, seedStore, mpStore, logger := openMigratedSQLite(t)

	runner, err := seed.NewRunner(seedStore, seed.WithFS(buildSeedModelsFS(t, root)), seed.WithLogger(logger))
	if err != nil {
		t.Fatalf("NewRunner: %v", err)
	}
	if _, err := runner.Run(ctx, seed.RunOptions{}); err != nil {
		t.Fatalf("initial Run: %v", err)
	}

	// Introduce drift across model_profiles, account_model_policies, and bots.default_selection.
	mutations := []string{
		`UPDATE model_profiles SET instructions = 'drifted instructions' WHERE id = '` + adaptiveNeonProfileID + `'`,
		`UPDATE account_model_policies SET lock_mode = 'unrestricted', allow_local_byok = 1 WHERE id = '` + globexPolicyID + `'`,
		`UPDATE bots SET default_selection = '{"mode":"cloud"}' WHERE id = '` + atlasBotID + `'`,
	}
	for _, stmt := range mutations {
		if _, err := sqlDB.ExecContext(ctx, stmt); err != nil {
			t.Fatalf("mutate %s: %v", stmt, err)
		}
	}

	resetRep, err := runner.Run(ctx, seed.RunOptions{Reset: true})
	if err != nil {
		t.Fatalf("Run --reset: %v", err)
	}
	if resetRep.RowsReset == 0 || resetRep.RowsChanged != resetRep.TotalRecords {
		t.Fatalf("Run --reset = (reset=%d, changed=%d, total=%d), want full reset & reload",
			resetRep.RowsReset, resetRep.RowsChanged, resetRep.TotalRecords)
	}

	afterRep, err := runner.Run(ctx, seed.RunOptions{})
	if err != nil {
		t.Fatalf("Run after --reset: %v", err)
	}
	if afterRep.RowsChanged != 0 {
		t.Fatalf("Run after --reset rowsChanged = %d, want 0", afterRep.RowsChanged)
	}

	// Verify canonical state restored.
	acmeCtx := ports.WithAccount(ctx, acmeAccountID)
	globexCtx := ports.WithAccount(ctx, globexAccountID)

	neon, err := mpStore.Profiles().Get(acmeCtx, adaptiveNeonProfileID)
	if err != nil {
		t.Fatalf("Profiles.Get(adaptive-neon): %v", err)
	}
	if neon.Instructions != "use NEON model adjusting thinking based on complexity" {
		t.Errorf("adaptive-neon instructions after --reset = %q", neon.Instructions)
	}

	globexPol, err := mpStore.Policies().GetAccountDefault(globexCtx)
	if err != nil {
		t.Fatalf("Policies.GetAccountDefault(globex): %v", err)
	}
	if globexPol.LockMode != modelselect.LockModeCloudAutoOnly || globexPol.AllowLocalBYOK {
		t.Errorf("globex policy after --reset = %+v, want cloud_auto_only with allow_local_byok=false", globexPol)
	}

	var rawSel string
	if err := sqlDB.QueryRowContext(ctx, `SELECT default_selection FROM bots WHERE id = ?`, atlasBotID).Scan(&rawSel); err != nil {
		t.Fatalf("query atlas default_selection: %v", err)
	}
	var sel modelselect.ModelSelection
	if err := json.Unmarshal([]byte(rawSel), &sel); err != nil {
		t.Fatalf("unmarshal atlas default_selection: %v", err)
	}
	if sel.Mode != modelselect.SelectionModeProfile || sel.ProfileID != adaptiveNeonProfileID {
		t.Errorf("atlas default_selection after --reset = %+v, want Adaptive NEON profile", sel)
	}
}

// RunAC4GovernanceInvariantsAndCrossTenantIsolation proves AC4:
// Effective policies resolved from the seeded DB strictly enforce acme's
// curated policy and globex's cloud_auto_only Auto Lockdown with full
// cross-tenant isolation.
func RunAC4GovernanceInvariantsAndCrossTenantIsolation(t *testing.T) {
	t.Helper()
	root := repoRoot(t)
	ctx := context.Background()
	_, seedStore, mpStore, logger := openMigratedSQLite(t)

	runner, err := seed.NewRunner(seedStore, seed.WithFS(buildSeedModelsFS(t, root)), seed.WithLogger(logger))
	if err != nil {
		t.Fatalf("NewRunner: %v", err)
	}
	if _, err := runner.Run(ctx, seed.RunOptions{}); err != nil {
		t.Fatalf("Run: %v", err)
	}

	acmeCtx := ports.WithAccount(ctx, acmeAccountID)
	globexCtx := ports.WithAccount(ctx, globexAccountID)

	// Cross-tenant isolation: globex sees 0 profiles from acme.
	globexProfiles, err := mpStore.Profiles().List(globexCtx, ports.ListOpts{Limit: 20})
	if err != nil {
		t.Fatalf("Profiles.List(globex): %v", err)
	}
	if len(globexProfiles.Items) != 0 {
		t.Errorf("globex profiles = %d, want 0", len(globexProfiles.Items))
	}
	if _, err := mpStore.Profiles().Get(globexCtx, adaptiveNeonProfileID); err != ports.ErrNotFound {
		t.Errorf("globex Get(acme profile) err = %v, want ErrNotFound", err)
	}

	// Visible profiles for owner@acme.test on atlas includes all 3 seeded profiles.
	visible, err := mpStore.Profiles().ListVisible(acmeCtx, acmeOwnerUserID, atlasBotID)
	if err != nil {
		t.Fatalf("Profiles.ListVisible(acme, owner, atlas): %v", err)
	}
	if len(visible) != 3 {
		t.Errorf("ListVisible(acme, owner, atlas) = %d, want 3", len(visible))
	}

	// Acme effective policy: curated, all 3 modes, custom text & local BYOK allowed, effort ceiling high.
	acmeEff, err := mpStore.Policies().ResolveEffectivePolicy(acmeCtx, atlasBotID, "member")
	if err != nil {
		t.Fatalf("ResolveEffectivePolicy(acme): %v", err)
	}
	if acmeEff.LockMode != modelselect.LockModeCurated || !acmeEff.AllowCustomProfileText || !acmeEff.AllowLocalBYOK {
		t.Errorf("acme effective policy = %+v", acmeEff)
	}
	for _, m := range modelselect.AllSelectionModes() {
		if !acmeEff.AllowsMode(m) {
			t.Errorf("acme effective policy should allow mode %q", m)
		}
	}
	if !acmeEff.AllowsLocalProvider("anthropic") || !acmeEff.AllowsLocalProvider("ollama") {
		t.Errorf("acme effective policy should allow local BYOK providers")
	}

	// Globex effective policy: cloud_auto_only Auto Lockdown (cloud only, no custom text, no local BYOK).
	globexEff, err := mpStore.Policies().ResolveEffectivePolicy(globexCtx, novaBotID, "owner")
	if err != nil {
		t.Fatalf("ResolveEffectivePolicy(globex): %v", err)
	}
	if globexEff.LockMode != modelselect.LockModeCloudAutoOnly {
		t.Fatalf("globex effective lock_mode = %q, want cloud_auto_only", globexEff.LockMode)
	}
	if !globexEff.AllowsMode(modelselect.SelectionModeCloud) || globexEff.AllowsMode(modelselect.SelectionModeProfile) || globexEff.AllowsMode(modelselect.SelectionModeManual) {
		t.Errorf("globex effective allowed_modes = %v, want [cloud] only", globexEff.AllowedModes)
	}
	if globexEff.AllowCustomProfileText || globexEff.AllowLocalBYOK || globexEff.AllowsLocalProvider("ollama") {
		t.Errorf("globex effective policy leaked custom text or local BYOK: %+v", globexEff)
	}
}

func assertRowExists(t *testing.T, db *sql.DB, table, col, id string) {
	t.Helper()
	var count int
	if err := db.QueryRow(fmt.Sprintf(`SELECT COUNT(*) FROM "%s" WHERE "%s" = ?`, table, col), id).Scan(&count); err != nil {
		t.Fatalf("query %s.%s=%s: %v", table, col, id, err)
	}
	if count != 1 {
		t.Errorf("FK check %s.%s=%s count = %d, want 1", table, col, id, count)
	}
}
