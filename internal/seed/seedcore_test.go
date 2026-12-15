package seed_test

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"maps"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"slices"
	"strings"
	"testing"
	"testing/fstest"
	"time"

	"github.com/go-chi/chi/v5"
	_ "github.com/jackc/pgx/v5/stdlib"

	"github.com/hugo-ai/hugo/api/gen"
	"github.com/hugo-ai/hugo/cmd/hugo-fakes/idp"
	"github.com/hugo-ai/hugo/internal/auth/directory"
	"github.com/hugo-ai/hugo/internal/auth/kit"
	authproviders "github.com/hugo-ai/hugo/internal/auth/providers"
	authweb "github.com/hugo-ai/hugo/internal/auth/web"
	authzenforcer "github.com/hugo-ai/hugo/internal/authz/enforcer"
	authzgrants "github.com/hugo-ai/hugo/internal/authz/grants"
	authzload "github.com/hugo-ai/hugo/internal/authz/load"
	secretsenv "github.com/hugo-ai/hugo/internal/secrets/env"
	"github.com/hugo-ai/hugo/internal/seed"
	corestore "github.com/hugo-ai/hugo/internal/store/core"
	"github.com/hugo-ai/hugo/internal/store/migrate"
	"github.com/hugo-ai/hugo/internal/vault"
	"github.com/hugo-ai/hugo/pkg/ports/core/fakes"
	"github.com/ttec-digital-humanify/ssokit/provider"
)

const (
	seedCoreAcmeID     = "01J0000000000000000000ACME"
	seedCoreGlobexID   = "01J0000000000000000000GLOB"
	seedCorePlatformID = "01J0000000000000000000PLAT"

	// 4 plans + 3 accounts + 11 users + 11 memberships + 12 grants + 10 sso_group_mappings + 2 oidc_providers.
	seedCoreExpectedTotalRecords = 53
)

var seedCoreManifestFiles = []string{
	"010-plans.yaml",
	"020-accounts.yaml",
	"030-users.yaml",
	"040-grants.yaml",
	"050-oidc.yaml",
}

func seedCoreRepoRoot(t *testing.T) string {
	t.Helper()
	_, file, _, ok := runtime.Caller(0)
	if !ok {
		t.Fatal("runtime.Caller failed")
	}
	return filepath.Clean(filepath.Join(filepath.Dir(file), "..", ".."))
}

// seedCoreFS returns a virtual manifest filesystem containing 000-index.yaml
// scoped to the five SEED-CORE manifests read verbatim from seed/manifests/.
func seedCoreFS(t *testing.T, root string) fstest.MapFS {
	t.Helper()
	manifestsDir := filepath.Join(root, "seed", "manifests")
	var idx strings.Builder
	idx.WriteString("version: 1\nmanifests:\n")
	fsys := fstest.MapFS{}
	for _, f := range seedCoreManifestFiles {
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

// sqliteSeedStore adapts a migrated SQLite *sql.DB to seed.Store so SEED-CORE
// manifests execute end-to-end against real SQL tables with natural-key upserts,
// change detection, and reverse-order --reset without requiring a live Postgres.
type sqliteSeedStore struct {
	db *sql.DB
}

type sqliteTxKey struct{}

type sqliteQuerier interface {
	ExecContext(ctx context.Context, query string, args ...any) (sql.Result, error)
	QueryContext(ctx context.Context, query string, args ...any) (*sql.Rows, error)
	QueryRowContext(ctx context.Context, query string, args ...any) *sql.Row
}

func (s *sqliteSeedStore) q(ctx context.Context) sqliteQuerier {
	if tx, ok := ctx.Value(sqliteTxKey{}).(*sql.Tx); ok && tx != nil {
		return tx
	}
	return s.db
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
		return 0, err
	}
	n, _ := res.RowsAffected()
	return int(n), nil
}

func (s *sqliteSeedStore) Upsert(ctx context.Context, section seed.Section, record seed.Record) (bool, error) {
	// Lookup existing row by natural key.
	whereClauses := make([]string, 0, len(section.NaturalKey))
	whereArgs := make([]any, 0, len(section.NaturalKey))
	for _, nk := range section.NaturalKey {
		v := sqliteEncodeValue(record[nk])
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
		if _, hasID := insertMap["id"]; !hasID && section.Entity != "plans" {
			insertMap["id"] = seed.DeterministicULID(section.Entity, section.NaturalKey, record)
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
			insArgs[i] = sqliteEncodeValue(insertMap[c])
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
		updArgs = append(updArgs, sqliteEncodeValue(record[c]))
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

func sqliteEncodeValue(v any) any {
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

func openSeedCoreSQLite(t *testing.T) (*corestore.Store, *sqliteSeedStore, *fakes.FakeClock, *slog.Logger) {
	t.Helper()
	ctx := context.Background()
	clk := fakes.NewFakeClock(time.Now().UTC().Truncate(time.Second))
	logger := slog.New(slog.NewJSONHandler(io.Discard, nil))

	dbPath := filepath.Join(t.TempDir(), "seedcore.db")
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
	// Ensure plans table exists (owned by 0007_computers_plans.sql on Postgres).
	if _, err := store.SQLDB().ExecContext(ctx, `
CREATE TABLE IF NOT EXISTS plans (
  id text PRIMARY KEY,
  name text NOT NULL,
  entitlements text NOT NULL
)`); err != nil {
		t.Fatalf("create plans table: %v", err)
	}

	return store, &sqliteSeedStore{db: store.SQLDB()}, clk, logger
}

type seedCoreAuthHarness struct {
	apiSrv   *httptest.Server
	idpSrv   *httptest.Server
	enf      *authzenforcer.Enforcer
	jwtAuthn *authzenforcer.JWTAuthenticator
	store    *corestore.Store
}

func startSeedCoreAuthHarness(t *testing.T, root string, store *corestore.Store, clk *fakes.FakeClock, logger *slog.Logger) *seedCoreAuthHarness {
	t.Helper()
	ctx := context.Background()

	if _, err := authzload.LoadDefaultGORM(ctx, store.DB(), authzload.WithLogger(logger)); err != nil {
		t.Fatalf("authzload.LoadDefaultGORM: %v", err)
	}
	if _, err := authzgrants.Backfill(ctx, store.DB(), authzgrants.WithBackfillLogger(logger)); err != nil {
		t.Fatalf("authzgrants.Backfill: %v", err)
	}

	fakeIDP, err := idp.NewHandlerFromDir(filepath.Join(root, "fixtures", "data"))
	if err != nil {
		t.Fatalf("idp.NewHandlerFromDir: %v", err)
	}
	idpSrv := httptest.NewServer(fakeIDP)
	t.Cleanup(idpSrv.Close)

	var rawKMSKey [32]byte
	if _, err := rand.Read(rawKMSKey[:]); err != nil {
		t.Fatalf("rand kms key: %v", err)
	}
	ring, err := vault.NewLocalKeyRing("v1", map[string][]byte{"v1": rawKMSKey[:]})
	if err != nil {
		t.Fatalf("NewLocalKeyRing: %v", err)
	}
	stateStore, err := authproviders.NewStateStoreFromCore(store, ring, authproviders.WithStateClock(clk), authproviders.WithStateLogger(logger))
	if err != nil {
		t.Fatalf("NewStateStoreFromCore: %v", err)
	}
	providerStore, err := authproviders.NewStore(store.DB(), secretsenv.New(), authproviders.WithLogger(logger))
	if err != nil {
		t.Fatalf("authproviders.NewStore: %v", err)
	}

	enf, err := authzenforcer.New(authzenforcer.Config{DB: store.DB(), Clock: clk, Logger: logger})
	if err != nil {
		t.Fatalf("authzenforcer.New: %v", err)
	}
	t.Cleanup(func() { _ = enf.Close(context.Background()) })

	grantSyncer, err := authzgrants.New(authzgrants.Config{DB: store.DB(), Enforcer: enf, Logger: logger})
	if err != nil {
		t.Fatalf("authzgrants.New: %v", err)
	}
	dir, err := directory.New(directory.Config{
		DB:              store.DB(),
		Clock:           clk,
		Logger:          logger,
		OnGrantsChanged: grantSyncer.OnGrantsChanged,
	})
	if err != nil {
		t.Fatalf("directory.New: %v", err)
	}
	scopePolicy, err := directory.DefaultScopePolicy()
	if err != nil {
		t.Fatalf("DefaultScopePolicy: %v", err)
	}

	var signingSeed [32]byte
	if _, err := rand.Read(signingSeed[:]); err != nil {
		t.Fatalf("rand signing seed: %v", err)
	}
	signingKeyHex := hex.EncodeToString(signingSeed[:])

	var handlerHolder http.Handler
	apiSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		handlerHolder.ServeHTTP(w, r)
	}))
	t.Cleanup(apiSrv.Close)

	// Point the seeded enabled `fake` OIDC provider at the ephemeral httptest
	// servers while preserving its seeded account_id, idp, client_id, and enabled state.
	callbackURI := apiSrv.URL + authweb.CallbackPath
	appLandingURI := apiSrv.URL + "/"
	redirectsJSON, _ := json.Marshal([]string{callbackURI, appLandingURI})
	if err := store.DB().Exec(
		`UPDATE oidc_providers SET issuer = ?, redirect_uris = ? WHERE idp = 'fake' AND enabled = 1`,
		idpSrv.URL+"/fake/idp", string(redirectsJSON),
	).Error; err != nil {
		t.Fatalf("update seeded fake oidc_provider for httptest: %v", err)
	}

	authKit, err := kit.New(kit.Config{
		Providers:  providerStore,
		States:     stateStore,
		Secrets:    providerStore.SecretResolver(),
		Directory:  dir,
		Policy:     scopePolicy.PolicyFunc(),
		HTTPClient: idpSrv.Client(),
		NewID:      directory.NewID,
		Now:        clk.Now,
		Logger:     logger,
	})
	if err != nil {
		t.Fatalf("kit.New: %v", err)
	}

	sessions, err := authweb.NewSessionService(authweb.SessionConfig{
		DB:         store.DB(),
		SigningKey: signingKeyHex,
		Env:        "local",
		Issuer:     apiSrv.URL,
		Clock:      clk,
		Logger:     logger,
	})
	if err != nil {
		t.Fatalf("NewSessionService: %v", err)
	}
	webHandler, err := authweb.NewHandler(authweb.HandlerConfig{
		Kit:      authKit,
		Parties:  provider.Parties(providerStore),
		Sessions: sessions,
		BaseURL:  apiSrv.URL,
		Clock:    clk,
		Logger:   logger,
	})
	if err != nil {
		t.Fatalf("authweb.NewHandler: %v", err)
	}
	jwtAuthn, err := authzenforcer.NewJWTAuthenticator(authzenforcer.JWTAuthenticatorConfig{
		SigningKey:     signingKeyHex,
		Env:            "local",
		ExpectedIssuer: apiSrv.URL,
		Store:          store,
		Clock:          clk,
	})
	if err != nil {
		t.Fatalf("NewJWTAuthenticator: %v", err)
	}
	mw, err := authzenforcer.NewMiddleware(authzenforcer.MiddlewareConfig{
		Enforcer:      enf,
		Authenticator: jwtAuthn,
		Logger:        logger,
	})
	if err != nil {
		t.Fatalf("NewMiddleware: %v", err)
	}
	meHandler := authzenforcer.NewMeHandler(enf, logger)
	combinedServer := authweb.WrapServer(authzenforcer.WrapServer(gen.Unimplemented{}, meHandler), webHandler)

	r := chi.NewRouter()
	gen.MountPlanned(r, combinedServer, gen.WithPlannedMiddlewares(mw.Handler))
	handlerHolder = r

	return &seedCoreAuthHarness{
		apiSrv:   apiSrv,
		idpSrv:   idpSrv,
		enf:      enf,
		jwtAuthn: jwtAuthn,
		store:    store,
	}
}

func signInPersonaViaFakeIDP(t *testing.T, h *seedCoreAuthHarness, email string) gen.Session {
	t.Helper()
	jar, err := cookiejar.New(nil)
	if err != nil {
		t.Fatalf("cookiejar: %v", err)
	}
	client := &http.Client{
		Jar: jar,
		CheckRedirect: func(*http.Request, []*http.Request) error {
			return http.ErrUseLastResponse
		},
	}

	callbackURI := h.apiSrv.URL + authweb.CallbackPath
	startURL := h.apiSrv.URL + "/api/v1/auth/sso/start?" + url.Values{
		"idp":        {"fake"},
		"return_to":  {callbackURI},
		"login_hint": {email},
	}.Encode()

	startResp, err := client.Get(startURL)
	if err != nil {
		t.Fatalf("sso/start(%s): %v", email, err)
	}
	_ = startResp.Body.Close()
	if startResp.StatusCode != http.StatusFound {
		t.Fatalf("sso/start(%s) status = %d, want 302", email, startResp.StatusCode)
	}

	idpResp, err := client.Get(startResp.Header.Get("Location"))
	if err != nil {
		t.Fatalf("fake idp authorize(%s): %v", email, err)
	}
	_ = idpResp.Body.Close()
	if idpResp.StatusCode != http.StatusFound {
		t.Fatalf("fake idp authorize(%s) status = %d, want 302", email, idpResp.StatusCode)
	}

	cbReq, err := http.NewRequest(http.MethodGet, idpResp.Header.Get("Location"), nil)
	if err != nil {
		t.Fatalf("new callback req(%s): %v", email, err)
	}
	cbReq.Header.Set("Accept", "application/json")
	cbResp, err := client.Do(cbReq)
	if err != nil {
		t.Fatalf("sso/callback(%s): %v", email, err)
	}
	defer cbResp.Body.Close()
	if cbResp.StatusCode != http.StatusOK {
		body, _ := io.ReadAll(cbResp.Body)
		t.Fatalf("sso/callback(%s) status = %d, want 200 (body=%s)", email, cbResp.StatusCode, string(body))
	}

	var sess gen.Session
	if err := json.NewDecoder(cbResp.Body).Decode(&sess); err != nil {
		t.Fatalf("decode session(%s): %v", email, err)
	}
	if sess.AccessToken == nil || strings.TrimSpace(*sess.AccessToken) == "" {
		t.Fatalf("empty access_token for %s", email)
	}
	return sess
}

func sessionToken(sess gen.Session) string {
	if sess.AccessToken == nil {
		return ""
	}
	return *sess.AccessToken
}

func expectedPermissionsForRole(t *testing.T, enf *authzenforcer.Enforcer, role string) []string {
	t.Helper()
	policies, err := enf.Synced().GetPolicy()
	if err != nil {
		t.Fatalf("GetPolicy: %v", err)
	}
	roleSub := "role:" + role
	seen := make(map[string]bool)
	var out []string
	for _, p := range policies {
		// p = sub, dom, obj, act, eft
		if len(p) < 5 || strings.TrimSpace(p[0]) != roleSub || strings.TrimSpace(p[4]) != "allow" {
			continue
		}
		key := strings.TrimSpace(p[2]) + ":" + strings.TrimSpace(p[3])
		if !seen[key] {
			seen[key] = true
			out = append(out, key)
		}
	}
	slices.Sort(out)
	return out
}

func assertTableCount(t *testing.T, db *sql.DB, table string, want int) {
	t.Helper()
	var got int
	if err := db.QueryRow(fmt.Sprintf(`SELECT COUNT(*) FROM "%s"`, table)).Scan(&got); err != nil {
		t.Fatalf("count %s: %v", table, err)
	}
	if got != want {
		t.Errorf("count(%s) = %d, want %d", table, got, want)
	}
}

// TestSEEDCORE_AC1_SignInAndPermissionsMatrix proves AC-1:
// Given an empty database, when SEED-CORE manifests are applied, all counts and
// natural keys match, all eleven personas sign in through the fake IdP, and
// GET /api/v1/me/permissions matches the Casbin role matrix for each.
func TestSEEDCORE_AC1_SignInAndPermissionsMatrix(t *testing.T) {
	root := seedCoreRepoRoot(t)
	ctx := context.Background()
	store, seedStore, clk, logger := openSeedCoreSQLite(t)

	runner, err := seed.NewRunner(seedStore, seed.WithFS(seedCoreFS(t, root)), seed.WithLogger(logger))
	if err != nil {
		t.Fatalf("NewRunner: %v", err)
	}
	rep, err := runner.Run(ctx, seed.RunOptions{})
	if err != nil {
		t.Fatalf("Runner.Run: %v", err)
	}
	if rep.TotalRecords != seedCoreExpectedTotalRecords || rep.RowsChanged != seedCoreExpectedTotalRecords {
		t.Fatalf("Run #1 = (total=%d, changed=%d), want (%d, %d)",
			rep.TotalRecords, rep.RowsChanged, seedCoreExpectedTotalRecords, seedCoreExpectedTotalRecords)
	}

	assertTableCount(t, store.SQLDB(), "plans", 4)
	assertTableCount(t, store.SQLDB(), "accounts", 3)
	assertTableCount(t, store.SQLDB(), "users", 11)
	assertTableCount(t, store.SQLDB(), "memberships", 11)
	assertTableCount(t, store.SQLDB(), "grants", 12)
	assertTableCount(t, store.SQLDB(), "sso_group_mappings", 10)
	assertTableCount(t, store.SQLDB(), "oidc_providers", 2)

	h := startSeedCoreAuthHarness(t, root, store, clk, logger)

	// Verify all 10 tenant personas sign in through the fake IdP and their
	// GET /api/v1/me/permissions matches the Casbin matrix for their role.
	tenantPersonas := []struct {
		email     string
		role      string
		accountID string
	}{
		{"owner@acme.test", "owner", seedCoreAcmeID},
		{"admin@acme.test", "admin", seedCoreAcmeID},
		{"member@acme.test", "member", seedCoreAcmeID},
		{"viewer@acme.test", "viewer", seedCoreAcmeID},
		{"approver@acme.test", "approver", seedCoreAcmeID},
		{"owner@globex.test", "owner", seedCoreGlobexID},
		{"admin@globex.test", "admin", seedCoreGlobexID},
		{"member@globex.test", "member", seedCoreGlobexID},
		{"viewer@globex.test", "viewer", seedCoreGlobexID},
		{"approver@globex.test", "approver", seedCoreGlobexID},
	}

	for _, tc := range tenantPersonas {
		t.Run(tc.email, func(t *testing.T) {
			sess := signInPersonaViaFakeIDP(t, h, tc.email)

			req, err := http.NewRequest(http.MethodGet, h.apiSrv.URL+"/api/v1/me/permissions", nil)
			if err != nil {
				t.Fatalf("new req: %v", err)
			}
			req.Header.Set("Authorization", "Bearer "+sessionToken(sess))
			resp, err := http.DefaultClient.Do(req)
			if err != nil {
				t.Fatalf("GET /api/v1/me/permissions: %v", err)
			}
			defer resp.Body.Close()
			if resp.StatusCode != http.StatusOK {
				body, _ := io.ReadAll(resp.Body)
				t.Fatalf("GET /api/v1/me/permissions status = %d, want 200 (body=%s)", resp.StatusCode, string(body))
			}

			var perms gen.MyPermissions
			if err := json.NewDecoder(resp.Body).Decode(&perms); err != nil {
				t.Fatalf("decode permissions: %v", err)
			}
			if perms.AccountId != tc.accountID {
				t.Errorf("account_id = %q, want %q", perms.AccountId, tc.accountID)
			}
			got := make([]string, 0, len(perms.Permissions))
			for _, p := range perms.Permissions {
				got = append(got, p.Obj+":"+p.Act)
			}
			slices.Sort(got)
			want := expectedPermissionsForRole(t, h.enf, tc.role)
			if !slices.Equal(got, want) {
				t.Errorf("permissions for %s (%s) mismatch:\ngot  (%d): %v\nwant (%d): %v", tc.email, tc.role, len(got), got, len(want), want)
			}
		})
	}

	// Verify the 11th persona (operator@hugo.test) signs in through the fake IdP
	// and holds the exact operator permissions in BOTH its authenticated session
	// domain (`acct:01J0000000000000000000PLAT`) and the platform wildcard domain `*`,
	// while remaining denied on tenant domains such as `acme`.
	t.Run("operator@hugo.test", func(t *testing.T) {
		sess := signInPersonaViaFakeIDP(t, h, "operator@hugo.test")
		tok := sessionToken(sess)
		if strings.TrimSpace(tok) == "" {
			t.Fatal("expected access_token for operator@hugo.test")
		}

		// Authenticate the real session JWT to obtain the exact Principal used by
		// enforcer.Middleware (`principal.Domain() == acct:01J0000000000000000000PLAT`).
		authReq, err := http.NewRequest(http.MethodGet, h.apiSrv.URL+"/api/v1/admin/plans", nil)
		if err != nil {
			t.Fatalf("new auth req: %v", err)
		}
		authReq.Header.Set("Authorization", "Bearer "+tok)
		principal, err := h.jwtAuthn.Authenticate(ctx, authReq)
		if err != nil {
			t.Fatalf("Authenticate(operator): %v", err)
		}
		if principal.AccountID != seedCorePlatformID {
			t.Fatalf("operator principal.AccountID = %q, want %q", principal.AccountID, seedCorePlatformID)
		}
		wantSessionDom := authzenforcer.DomainForAccount(seedCorePlatformID)
		if principal.Domain() != wantSessionDom {
			t.Fatalf("operator principal.Domain() = %q, want %q", principal.Domain(), wantSessionDom)
		}

		// Regression: Enforcer.Enforce MUST allow operator in principal.Domain()
		// (non-target platform routes) AND in PlatformDomain `*` (cross-tenant).
		for _, check := range []struct {
			dom string
			obj string
			act string
		}{
			{principal.Domain(), "platform", "read"},
			{principal.Domain(), "platform", "admin"},
			{principal.Domain(), "platform_admin", "read"},
			{principal.Domain(), "registry", "admin"},
			{authzenforcer.PlatformDomain, "platform", "read"},
			{authzenforcer.PlatformDomain, "platform", "admin"},
		} {
			ok, err := h.enf.Enforce(ctx, principal.Subject, check.dom, check.obj, check.act)
			if err != nil {
				t.Fatalf("Enforce(operator, %s, %s, %s): %v", check.dom, check.obj, check.act, err)
			}
			if !ok {
				t.Errorf("Enforce(operator, %s, %s, %s) = false, want true", check.dom, check.obj, check.act)
			}
		}

		want := expectedPermissionsForRole(t, h.enf, "operator")
		for _, dom := range []string{principal.Domain(), authzenforcer.PlatformDomain} {
			opPerms, err := h.enf.AllowedPermissions(ctx, principal.Subject, dom)
			if err != nil {
				t.Fatalf("AllowedPermissions(operator, %s): %v", dom, err)
			}
			got := make([]string, 0, len(opPerms))
			for _, p := range opPerms {
				got = append(got, p.Obj+":"+p.Act)
			}
			slices.Sort(got)
			if !slices.Equal(got, want) {
				t.Errorf("operator permissions in domain %s mismatch:\ngot  (%d): %v\nwant (%d): %v", dom, len(got), got, len(want), want)
			}
		}

		// End-to-end HTTP middleware check: GET /api/v1/admin/plans (`platform:read`)
		// passes Casbin authorization for operator@hugo.test (reaching the planned
		// unimplemented 501 handler rather than 401/403), while owner@acme.test gets 403.
		opResp, err := http.DefaultClient.Do(authReq)
		if err != nil {
			t.Fatalf("GET /api/v1/admin/plans as operator: %v", err)
		}
		_ = opResp.Body.Close()
		if opResp.StatusCode == http.StatusUnauthorized || opResp.StatusCode == http.StatusForbidden {
			t.Errorf("GET /api/v1/admin/plans as operator status = %d, want Casbin allow (not 401/403)", opResp.StatusCode)
		}

		acmeOwnerSess := signInPersonaViaFakeIDP(t, h, "owner@acme.test")
		ownerPlansReq, err := http.NewRequest(http.MethodGet, h.apiSrv.URL+"/api/v1/admin/plans", nil)
		if err != nil {
			t.Fatalf("new owner plans req: %v", err)
		}
		ownerPlansReq.Header.Set("Authorization", "Bearer "+sessionToken(acmeOwnerSess))
		ownerPlansResp, err := http.DefaultClient.Do(ownerPlansReq)
		if err != nil {
			t.Fatalf("GET /api/v1/admin/plans as owner@acme.test: %v", err)
		}
		_ = ownerPlansResp.Body.Close()
		if ownerPlansResp.StatusCode != http.StatusForbidden {
			t.Errorf("GET /api/v1/admin/plans as owner@acme.test status = %d, want 403", ownerPlansResp.StatusCode)
		}

		// Operator holds only platform-wide permissions (`platform*`, `registry`)
		// plus operator identity/password self-service (`self:read`, `profile:write`, CR-022)
		// via the `*` platformWildcard domain matcher and zero tenant resource permissions in acme.
		acmePerms, err := h.enf.AllowedPermissions(ctx, principal.Subject, authzenforcer.DomainForAccount(seedCoreAcmeID))
		if err != nil {
			t.Fatalf("AllowedPermissions(operator, acct:acme): %v", err)
		}
		for _, perm := range acmePerms {
			isSelfIdentity := (perm.Obj == "self" && perm.Act == "read") || (perm.Obj == "profile" && perm.Act == "write")
			if perm.Obj != "platform" && !strings.HasPrefix(perm.Obj, "platform_") && perm.Obj != "registry" && !isSelfIdentity {
				t.Errorf("operator unexpectedly holds tenant permission %+v in acme", perm)
			}
		}
		if ok, err := h.enf.Enforce(ctx, principal.Subject, authzenforcer.DomainForAccount(seedCoreAcmeID), "bot", "read"); err != nil || ok {
			t.Errorf("operator Enforce(acct:acme, bot, read) = (%v, %v), want (false, nil)", ok, err)
		}
	})
}

// TestSEEDCORE_AC2_IdempotentSecondRun proves AC-2:
// Running seed a second time reports 0 rows changed for all five SEED-CORE
// manifests, and Casbin `g` backfill reports 0 changes on the second run.
func TestSEEDCORE_AC2_IdempotentSecondRun(t *testing.T) {
	root := seedCoreRepoRoot(t)
	ctx := context.Background()
	store, seedStore, _, logger := openSeedCoreSQLite(t)

	runner, err := seed.NewRunner(seedStore, seed.WithFS(seedCoreFS(t, root)), seed.WithLogger(logger))
	if err != nil {
		t.Fatalf("NewRunner: %v", err)
	}

	r1, err := runner.Run(ctx, seed.RunOptions{})
	if err != nil {
		t.Fatalf("Run #1: %v", err)
	}
	if r1.RowsChanged != seedCoreExpectedTotalRecords {
		t.Fatalf("Run #1 rowsChanged = %d, want %d", r1.RowsChanged, seedCoreExpectedTotalRecords)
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

	// Verify Casbin g backfill is also 100% idempotent.
	if _, err := authzload.LoadDefaultGORM(ctx, store.DB(), authzload.WithLogger(logger)); err != nil {
		t.Fatalf("LoadDefaultGORM: %v", err)
	}
	bf1, err := authzgrants.Backfill(ctx, store.DB(), authzgrants.WithBackfillLogger(logger))
	if err != nil {
		t.Fatalf("Backfill #1: %v", err)
	}
	if bf1.Inserted != 12 {
		t.Fatalf("Backfill #1 inserted = %d, want 12", bf1.Inserted)
	}
	bf2, err := authzgrants.Backfill(ctx, store.DB(), authzgrants.WithBackfillLogger(logger))
	if err != nil {
		t.Fatalf("Backfill #2: %v", err)
	}
	if bf2.Changed != 0 {
		t.Fatalf("Backfill #2 changed = %d, want 0", bf2.Changed)
	}

	// If TEST_DATABASE_URL is set, also verify PostgresStore + AfterSeed directly.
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

// TestSEEDCORE_AC3_ResetAndOwnerAcmeUsable proves AC-3:
// `make seed -- --reset` clears and reloads 010-plans..050-oidc idempotently
// (second run changes 0 rows), preserves Casbin `p` rows, and leaves the demo
// usable as `owner@acme.test`.
func TestSEEDCORE_AC3_ResetAndOwnerAcmeUsable(t *testing.T) {
	root := seedCoreRepoRoot(t)
	ctx := context.Background()
	store, seedStore, clk, logger := openSeedCoreSQLite(t)

	if _, err := authzload.LoadDefaultGORM(ctx, store.DB(), authzload.WithLogger(logger)); err != nil {
		t.Fatalf("LoadDefaultGORM: %v", err)
	}
	var pCountBefore int
	if err := store.SQLDB().QueryRow(`SELECT COUNT(*) FROM casbin_rule WHERE ptype = 'p'`).Scan(&pCountBefore); err != nil {
		t.Fatalf("count p rows before: %v", err)
	}

	runner, err := seed.NewRunner(seedStore, seed.WithFS(seedCoreFS(t, root)), seed.WithLogger(logger))
	if err != nil {
		t.Fatalf("NewRunner: %v", err)
	}
	if _, err := runner.Run(ctx, seed.RunOptions{}); err != nil {
		t.Fatalf("initial Run: %v", err)
	}

	// Mutate acme's name so --reset visibly restores canonical seed state.
	if _, err := store.SQLDB().ExecContext(ctx, `UPDATE accounts SET name = 'Drifted Org' WHERE slug = 'acme'`); err != nil {
		t.Fatalf("mutate acme: %v", err)
	}

	resetRep, err := runner.Run(ctx, seed.RunOptions{Reset: true})
	if err != nil {
		t.Fatalf("Run --reset: %v", err)
	}
	if resetRep.RowsReset != seedCoreExpectedTotalRecords || resetRep.RowsChanged != seedCoreExpectedTotalRecords {
		t.Fatalf("Run --reset = (reset=%d, changed=%d), want (%d, %d)",
			resetRep.RowsReset, resetRep.RowsChanged, seedCoreExpectedTotalRecords, seedCoreExpectedTotalRecords)
	}

	// Second run after --reset changes 0 rows.
	afterRep, err := runner.Run(ctx, seed.RunOptions{})
	if err != nil {
		t.Fatalf("Run after --reset: %v", err)
	}
	if afterRep.RowsChanged != 0 {
		t.Fatalf("Run after --reset rowsChanged = %d, want 0", afterRep.RowsChanged)
	}

	// Verify acme was restored and Casbin `p` rows were untouched by --reset.
	var acmeName string
	if err := store.SQLDB().QueryRow(`SELECT name FROM accounts WHERE slug = 'acme'`).Scan(&acmeName); err != nil {
		t.Fatalf("query acme name: %v", err)
	}
	if acmeName != "Acme Robotics" {
		t.Errorf("acme name after --reset = %q, want %q", acmeName, "Acme Robotics")
	}
	var pCountAfter int
	if err := store.SQLDB().QueryRow(`SELECT COUNT(*) FROM casbin_rule WHERE ptype = 'p'`).Scan(&pCountAfter); err != nil {
		t.Fatalf("count p rows after: %v", err)
	}
	if pCountAfter != pCountBefore {
		t.Errorf("casbin_rule p count changed across --reset: got %d, want %d", pCountAfter, pCountBefore)
	}

	// Verify owner@acme.test signs in and GET /api/v1/me succeeds.
	h := startSeedCoreAuthHarness(t, root, store, clk, logger)
	sess := signInPersonaViaFakeIDP(t, h, "owner@acme.test")
	req, err := http.NewRequest(http.MethodGet, h.apiSrv.URL+"/api/v1/me", nil)
	if err != nil {
		t.Fatalf("new /me req: %v", err)
	}
	req.Header.Set("Authorization", "Bearer "+sessionToken(sess))
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("GET /api/v1/me: %v", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		body, _ := io.ReadAll(resp.Body)
		t.Fatalf("GET /api/v1/me status = %d, want 200 (body=%s)", resp.StatusCode, string(body))
	}
	var me gen.Me
	if err := json.NewDecoder(resp.Body).Decode(&me); err != nil {
		t.Fatalf("decode /me: %v", err)
	}
	if string(me.Email) != "owner@acme.test" || me.AccountId != seedCoreAcmeID {
		t.Errorf("/api/v1/me = (email=%q, account_id=%q), want (owner@acme.test, %s)", me.Email, me.AccountId, seedCoreAcmeID)
	}
}

// TestSEEDCORE_AC4_ManifestValidationAndReadme proves AC-4:
// seed/manifests validates cleanly from a clean checkout, all five SEED-CORE
// manifests are registered in dependency order in 000-index.yaml, and
// seed/seed-core/README.md documents every manifest and its ACs.
func TestSEEDCORE_AC4_ManifestValidationAndReadme(t *testing.T) {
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
	prev := -1
	for _, f := range seedCoreManifestFiles {
		idx, ok := pos[f]
		if !ok {
			t.Fatalf("manifest %s missing from seed/manifests/000-index.yaml", f)
		}
		if idx <= prev {
			t.Errorf("manifest %s out of dependency order (idx=%d <= prev=%d)", f, idx, prev)
		}
		prev = idx
	}

	readmePath := filepath.Join(root, "seed", "seed-core", "README.md")
	rawReadme, err := os.ReadFile(readmePath)
	if err != nil {
		t.Fatalf("read %s: %v", readmePath, err)
	}
	readme := string(rawReadme)
	for _, token := range []string{
		"010-plans.yaml",
		"020-accounts.yaml",
		"030-users.yaml",
		"040-grants.yaml",
		"050-oidc.yaml",
		"AC-1",
		"AC-2",
		"AC-3",
	} {
		if !strings.Contains(readme, token) {
			t.Errorf("seed/seed-core/README.md missing reference to %q", token)
		}
	}
}

type failingAfterSeedStore struct {
	*sqliteSeedStore
	sawTxInAfterSeed bool
	failErr          error
}

func (s *failingAfterSeedStore) AfterSeed(ctx context.Context, _ seed.Report) error {
	if tx, ok := ctx.Value(sqliteTxKey{}).(*sql.Tx); ok && tx != nil {
		s.sawTxInAfterSeed = true
	}
	return s.failErr
}

// TestSEEDCORE_AC2_AfterSeedRunsInsideTxAndRollsBackOnFailure verifies that
// Runner.Run executes postSeedHook.AfterSeed inside the same database
// transaction as --reset and manifest upserts, so an AfterSeed error rolls back
// all reset deletions and upserts cleanly without leaving partial state.
func TestSEEDCORE_AC2_AfterSeedRunsInsideTxAndRollsBackOnFailure(t *testing.T) {
	root := seedCoreRepoRoot(t)
	ctx := context.Background()
	store, seedStore, _, logger := openSeedCoreSQLite(t)

	// Populate initial state and mutate acme's name as a rollback sentinel.
	baseRunner, err := seed.NewRunner(seedStore, seed.WithFS(seedCoreFS(t, root)), seed.WithLogger(logger))
	if err != nil {
		t.Fatalf("NewRunner(base): %v", err)
	}
	if _, err := baseRunner.Run(ctx, seed.RunOptions{}); err != nil {
		t.Fatalf("initial Run: %v", err)
	}
	if _, err := store.SQLDB().ExecContext(ctx, `UPDATE accounts SET name = 'MustSurviveRollback' WHERE slug = 'acme'`); err != nil {
		t.Fatalf("set sentinel name: %v", err)
	}

	wantErr := fmt.Errorf("simulated casbin sync failure")
	wrapped := &failingAfterSeedStore{
		sqliteSeedStore: seedStore,
		failErr:         wantErr,
	}
	failRunner, err := seed.NewRunner(wrapped, seed.WithFS(seedCoreFS(t, root)), seed.WithLogger(logger))
	if err != nil {
		t.Fatalf("NewRunner(fail): %v", err)
	}
	if _, err := failRunner.Run(ctx, seed.RunOptions{Reset: true}); err == nil {
		t.Fatal("expected error from Run when AfterSeed fails, got nil")
	}
	if !wrapped.sawTxInAfterSeed {
		t.Fatal("AfterSeed did not execute inside the active seed transaction")
	}

	// Verify the --reset + upsert transaction rolled back completely.
	var acmeName string
	if err := store.SQLDB().QueryRow(`SELECT name FROM accounts WHERE slug = 'acme'`).Scan(&acmeName); err != nil {
		t.Fatalf("query acme after rollback: %v", err)
	}
	if acmeName != "MustSurviveRollback" {
		t.Errorf("acme name after rollback = %q, want %q (tx must roll back on AfterSeed error)", acmeName, "MustSurviveRollback")
	}
	assertTableCount(t, store.SQLDB(), "grants", 12)
}
