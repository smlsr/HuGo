package load

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"log/slog"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"testing"

	_ "modernc.org/sqlite"

	casbinconfig "github.com/hugo-ai/hugo/config/casbin"
	"github.com/hugo-ai/hugo/internal/cloud/app"
	corestore "github.com/hugo-ai/hugo/internal/store/core"
)

func repoRoot(t *testing.T) string {
	t.Helper()
	_, file, _, ok := runtime.Caller(0)
	if !ok {
		t.Fatal("runtime.Caller failed")
	}
	return filepath.Clean(filepath.Join(filepath.Dir(file), "..", "..", ".."))
}

func newTestCoreStore(t *testing.T) *corestore.Store {
	t.Helper()
	dsn := filepath.Join(t.TempDir(), "casbin-test.sqlite")
	store, err := corestore.Open(context.Background(), corestore.Config{
		Dialect: corestore.DialectSQLite,
		DSN:     dsn,
	})
	if err != nil {
		t.Fatalf("open sqlite core store: %v", err)
	}
	t.Cleanup(func() { _ = store.Close() })
	if err := store.Migrate(context.Background()); err != nil {
		t.Fatalf("migrate sqlite core store: %v", err)
	}
	return store
}

type matrixCellKey struct {
	role string
	obj  string
	act  string
}

// parseAuthTenancyMatrix parses every Role x Object x Action matrix table in
// docs/spec/AUTH-TENANCY.md (main matrix, CR-003 extensions, and CR-009 §8)
// honoring each table's column header order and mapping platform_operator to
// operator.
func parseAuthTenancyMatrix(t *testing.T, md string) (map[matrixCellKey]bool, int) {
	t.Helper()
	cells := make(map[matrixCellKey]bool)
	pairs := make(map[string]struct{})

	lines := strings.Split(md, "\n")
	for i := 0; i < len(lines); i++ {
		line := strings.TrimSpace(lines[i])
		if !strings.HasPrefix(line, "|") || !strings.HasSuffix(line, "|") {
			continue
		}
		header := splitMarkdownRow(line)
		roleCols, ok := extractMatrixRoleColumns(header)
		if !ok {
			continue
		}
		if i+1 >= len(lines) || !strings.Contains(lines[i+1], "---") {
			continue
		}
		for j := i + 2; j < len(lines); j++ {
			rowLine := strings.TrimSpace(lines[j])
			if !strings.HasPrefix(rowLine, "|") || !strings.HasSuffix(rowLine, "|") {
				i = j - 1
				break
			}
			cols := splitMarkdownRow(rowLine)
			if len(cols) < 2 {
				continue
			}
			obj := strings.Trim(cols[0], "` ")
			act := strings.Trim(cols[1], "` ")
			pairs[obj+":"+act] = struct{}{}
			for role, colIdx := range roleCols {
				if colIdx >= len(cols) {
					t.Fatalf("matrix row %q missing column %d for role %s", rowLine, colIdx, role)
				}
				val := strings.ToLower(strings.TrimSpace(cols[colIdx]))
				var allow bool
				switch val {
				case "allow":
					allow = true
				case "deny":
					allow = false
				default:
					t.Fatalf("matrix row %q has unexpected cell %q for role %s", rowLine, val, role)
				}
				k := matrixCellKey{role: role, obj: obj, act: act}
				if prev, exists := cells[k]; exists && prev != allow {
					t.Fatalf("conflicting matrix definitions in AUTH-TENANCY.md for %+v", k)
				}
				cells[k] = allow
			}
			if j == len(lines)-1 {
				i = j
			}
		}
	}
	if len(pairs) == 0 {
		t.Fatal("failed to parse any matrix rows from docs/spec/AUTH-TENANCY.md")
	}
	return cells, len(pairs)
}

func splitMarkdownRow(line string) []string {
	trimmed := strings.TrimSpace(line)
	trimmed = strings.TrimPrefix(trimmed, "|")
	trimmed = strings.TrimSuffix(trimmed, "|")
	raw := strings.Split(trimmed, "|")
	out := make([]string, len(raw))
	for i, c := range raw {
		out[i] = strings.TrimSpace(c)
	}
	return out
}

func extractMatrixRoleColumns(header []string) (map[string]int, bool) {
	if len(header) < 8 {
		return nil, false
	}
	h0 := strings.ToLower(header[0])
	h1 := strings.ToLower(header[1])
	if !strings.Contains(h0, "obj") || !strings.Contains(h1, "act") {
		return nil, false
	}
	roleCols := make(map[string]int, 6)
	for idx := 2; idx < len(header); idx++ {
		col := strings.ToLower(strings.Trim(header[idx], "` "))
		if col == "platform_operator" {
			col = "operator"
		}
		if IsValidRole(col) {
			roleCols[col] = idx
		}
	}
	if len(roleCols) != len(canonicalRoles) {
		return nil, false
	}
	return roleCols, true
}

// referenceEvaluator mirrors config/casbin/model.conf:
//
//	m = g(r.sub, p.sub, r.dom) && (p.dom == "*" || p.dom == r.dom) && keyMatch2(r.obj, p.obj) && r.act == p.act
//	e = some(where (p.eft == allow)) && !some(where (p.eft == deny))
type referenceEvaluator struct {
	pRows []PolicyRow
	gRows [][3]string
}

func (e *referenceEvaluator) enforce(sub, dom, obj, act string) bool {
	hasAllow := false
	hasDeny := false
	for _, p := range e.pRows {
		if !e.hasGrouping(sub, p.Sub, dom) {
			continue
		}
		if p.Dom != "*" && p.Dom != dom {
			continue
		}
		if !keyMatch2(obj, p.Obj) {
			continue
		}
		if act != p.Act {
			continue
		}
		if p.Eft == "allow" {
			hasAllow = true
		}
		if p.Eft == "deny" {
			hasDeny = true
		}
	}
	return hasAllow && !hasDeny
}

func (e *referenceEvaluator) hasGrouping(sub, role, dom string) bool {
	for _, g := range e.gRows {
		if g[0] == sub && g[1] == role && g[2] == dom {
			return true
		}
	}
	return false
}

var keyMatch2ParamRe = regexp.MustCompile(`:[^/]+`)

func keyMatch2(key1, key2 string) bool {
	key2 = strings.ReplaceAll(key2, "/*", "/.*")
	key2 = keyMatch2ParamRe.ReplaceAllString(key2, "[^/]+")
	re := regexp.MustCompile("^" + key2 + "$")
	return re.MatchString(key1)
}

func loadEvaluatorFromStore(t *testing.T, store *corestore.Store) *referenceEvaluator {
	t.Helper()
	rules, err := store.CasbinRules().List(context.Background())
	if err != nil {
		t.Fatalf("list casbin_rule: %v", err)
	}
	ev := &referenceEvaluator{}
	for _, r := range rules {
		switch r.PType {
		case "p":
			ev.pRows = append(ev.pRows, PolicyRow{
				PType: r.PType,
				Sub:   derefString(r.V0),
				Dom:   derefString(r.V1),
				Obj:   derefString(r.V2),
				Act:   derefString(r.V3),
				Eft:   derefString(r.V4),
			})
		case "g":
			ev.gRows = append(ev.gRows, [3]string{
				derefString(r.V0),
				derefString(r.V1),
				derefString(r.V2),
			})
		}
	}
	return ev
}

func assertRoleMatrix(t *testing.T, ev *referenceEvaluator, expected map[string]map[string][]string) {
	t.Helper()
	domainFor := map[string]string{
		"owner":    "acct:acme",
		"admin":    "acct:acme",
		"member":   "acct:acme",
		"viewer":   "acct:acme",
		"approver": "acct:acme",
		"operator": "*",
	}
	for role, dom := range domainFor {
		ev.gRows = append(ev.gRows, [3]string{"user:" + role, "role:" + role, dom})
	}
	for obj, actions := range expected {
		for act, allowedRoles := range actions {
			allowSet := make(map[string]bool, len(allowedRoles))
			for _, r := range allowedRoles {
				allowSet[r] = true
			}
			for _, role := range CanonicalRoles() {
				want := allowSet[role]
				got := ev.enforce("user:"+role, domainFor[role], obj, act)
				if got != want {
					t.Errorf("role=%s dom=%s obj=%s act=%s: got allow=%v, want %v", role, domainFor[role], obj, act, got, want)
				}
			}
		}
	}
}

// TestAC1_LoadPolicyTwiceIdempotentAndMatchesMatrix covers AC-1:
// Given the policy file, when it is loaded twice, then casbin_rule holds
// exactly one `p` row per matrix cell in docs/spec/AUTH-TENANCY.md, reload is
// idempotent (Changed == 0 on run 2), and existing `g` rows are preserved.
func TestAC1_LoadPolicyTwiceIdempotentAndMatchesMatrix(t *testing.T) {
	ctx := context.Background()
	root := repoRoot(t)

	// 1. Parse AUTH-TENANCY.md matrix tables and count allow cells.
	specBytes, err := os.ReadFile(filepath.Join(root, "docs", "spec", "AUTH-TENANCY.md"))
	if err != nil {
		t.Fatalf("read docs/spec/AUTH-TENANCY.md: %v", err)
	}
	matrixCells, pairCount := parseAuthTenancyMatrix(t, string(specBytes))
	expectedAllowCount := 0
	for _, allow := range matrixCells {
		if allow {
			expectedAllowCount++
		}
	}
	if pairCount != 142 || expectedAllowCount != 419 {
		t.Fatalf("unexpected AUTH-TENANCY matrix totals: pairs=%d allowCells=%d, want pairs=142 allowCells=419", pairCount, expectedAllowCount)
	}

	// 2. Verify SQLite via raw *sql.DB (migration / seed path) and via GORM core.Store.
	for _, mode := range []string{"sql", "gorm"} {
		t.Run(mode, func(t *testing.T) {
			store := newTestCoreStore(t)

			// Seed two `g` role-assignment rows and one stale `p` row prior to load.
			gSub1, gRole1, gDom1 := "user:01J000000000000000000OWNER", "role:owner", "acct:acme"
			gSub2, gRole2, gDom2 := "user:01J0000000000000000000OPER", "role:operator", "*"
			g1, err := store.CasbinRules().Add(ctx, corestore.CasbinRule{PType: "g", V0: &gSub1, V1: &gRole1, V2: &gDom1})
			if err != nil {
				t.Fatalf("seed g1: %v", err)
			}
			g2, err := store.CasbinRules().Add(ctx, corestore.CasbinRule{PType: "g", V0: &gSub2, V1: &gRole2, V2: &gDom2})
			if err != nil {
				t.Fatalf("seed g2: %v", err)
			}
			staleSub, staleDom, staleObj, staleAct, staleEft := "role:viewer", "*", "stale_obj", "write", "allow"
			if _, err := store.CasbinRules().Add(ctx, corestore.CasbinRule{
				PType: "p", V0: &staleSub, V1: &staleDom, V2: &staleObj, V3: &staleAct, V4: &staleEft,
			}); err != nil {
				t.Fatalf("seed stale p: %v", err)
			}

			policyPath := filepath.Join(root, "config", "casbin", "policy.csv")
			runLoad := func() (Result, error) {
				if mode == "sql" {
					return LoadFile(ctx, store.SQLDB(), DialectSQLite, policyPath)
				}
				return LoadDefaultGORM(ctx, store.DB())
			}

			// First load replaces stale `p` row with exact matrix `p` rows.
			res1, err := runLoad()
			if err != nil {
				t.Fatalf("first load failed: %v", err)
			}
			if res1.Total != expectedAllowCount || res1.Inserted != expectedAllowCount || res1.Deleted != 1 || res1.Changed != expectedAllowCount {
				t.Fatalf("first load result = %+v, want total=%d inserted=%d deleted=1 changed=%d",
					res1, expectedAllowCount, expectedAllowCount, expectedAllowCount)
			}

			// Second load is strictly idempotent: Changed == 0, Unchanged == expectedAllowCount.
			res2, err := runLoad()
			if err != nil {
				t.Fatalf("second load failed: %v", err)
			}
			if res2.Total != expectedAllowCount || res2.Changed != 0 || res2.Inserted != 0 || res2.Deleted != 0 || res2.Unchanged != expectedAllowCount {
				t.Fatalf("second load result = %+v, want unchanged=%d changed=0", res2, expectedAllowCount)
			}

			// Inspect persisted casbin_rule rows.
			allRules, err := store.CasbinRules().List(ctx)
			if err != nil {
				t.Fatalf("list casbin_rule: %v", err)
			}
			var pRows []corestore.CasbinRule
			var gRows []corestore.CasbinRule
			for _, r := range allRules {
				switch r.PType {
				case "p":
					pRows = append(pRows, r)
				case "g":
					gRows = append(gRows, r)
				default:
					t.Fatalf("unexpected ptype %q in casbin_rule", r.PType)
				}
			}

			// `g` rows must be completely untouched (same IDs and values).
			if len(gRows) != 2 || gRows[0].ID != g1.ID || gRows[1].ID != g2.ID {
				t.Fatalf("g rows altered by p load: got=%+v want IDs [%d, %d]", gRows, g1.ID, g2.ID)
			}

			// `p` rows must be an exact 1-to-1 bijection with AUTH-TENANCY.md allow cells.
			if len(pRows) != expectedAllowCount {
				t.Fatalf("casbin_rule p row count = %d, want %d (across %d obj:act pairs)", len(pRows), expectedAllowCount, pairCount)
			}
			loadedSet := make(map[matrixCellKey]int, len(pRows))
			for _, r := range pRows {
				role := strings.TrimPrefix(derefString(r.V0), rolePrefix)
				key := matrixCellKey{role: role, obj: derefString(r.V2), act: derefString(r.V3)}
				loadedSet[key]++
				if derefString(r.V1) != "*" || derefString(r.V4) != "allow" || r.V5 != nil {
					t.Errorf("unexpected p row fields: %+v", r)
				}
				if !matrixCells[key] {
					t.Errorf("orphan p row in casbin_rule without allow cell in AUTH-TENANCY.md: %+v", key)
				}
			}
			for cell, allow := range matrixCells {
				count := loadedSet[cell]
				if allow && count != 1 {
					t.Errorf("matrix allow cell %+v present %d time(s) in casbin_rule, want 1", cell, count)
				}
				if !allow && count != 0 {
					t.Errorf("matrix deny cell %+v unexpectedly present %d time(s) in casbin_rule", cell, count)
				}
			}
		})
	}
}

// TestAC2_UnknownRoleFailsNamingRow covers AC-2:
// Given a policy row naming a role that is not in the role list, when load
// runs, then it fails naming the row and leaves casbin_rule untouched.
func TestAC2_UnknownRoleFailsNamingRow(t *testing.T) {
	ctx := context.Background()
	store := newTestCoreStore(t)

	// Pre-load the valid default policy so we can assert a failed load makes zero DB mutations.
	initial, err := LoadDefault(ctx, store.SQLDB(), DialectSQLite)
	if err != nil {
		t.Fatalf("initial LoadDefault: %v", err)
	}

	badRow := "p, role:superadmin, *, bot, admin, allow"
	badCSV := "# valid header\np, role:owner, *, bot, read, allow\n" + badRow + "\n"

	_, err = LoadSQL(ctx, store.SQLDB(), DialectSQLite, strings.NewReader(badCSV))
	if err == nil {
		t.Fatal("expected error for unknown role, got nil")
	}
	if !errors.Is(err, ErrUnknownRole) {
		t.Fatalf("expected ErrUnknownRole, got %v", err)
	}
	if !strings.Contains(err.Error(), badRow) || !strings.Contains(err.Error(), "line 3") || !strings.Contains(err.Error(), "superadmin") {
		t.Fatalf("error %q must name line number, unknown role, and offending row %q", err.Error(), badRow)
	}

	// Verify DB was not mutated by the failed load.
	rulesAfter, err := store.CasbinRules().List(ctx)
	if err != nil {
		t.Fatalf("list casbin_rule after failed load: %v", err)
	}
	if len(rulesAfter) != initial.Total {
		t.Fatalf("casbin_rule count changed after failed load: got %d, want %d", len(rulesAfter), initial.Total)
	}

	// Additional negative parsing checks (all must name the row and return typed errors).
	cases := []struct {
		name    string
		csv     string
		wantErr error
		wantSub string
	}{
		{
			name:    "missing_role_prefix",
			csv:     "p, owner, *, bot, read, allow\n",
			wantErr: ErrUnknownRole,
			wantSub: "p, owner, *, bot, read, allow",
		},
		{
			name:    "non_p_ptype",
			csv:     "g, user:123, role:owner, acct:acme, extra, allow\n",
			wantErr: ErrInvalidPolicyRow,
			wantSub: "g, user:123, role:owner, acct:acme, extra, allow",
		},
		{
			name:    "wrong_field_count",
			csv:     "p, role:owner, *, bot, read\n",
			wantErr: ErrInvalidPolicyRow,
			wantSub: "p, role:owner, *, bot, read",
		},
		{
			name:    "invalid_effect",
			csv:     "p, role:owner, *, bot, read, maybe\n",
			wantErr: ErrInvalidPolicyRow,
			wantSub: "p, role:owner, *, bot, read, maybe",
		},
		{
			name:    "invalid_domain",
			csv:     "p, role:owner, bad domain, bot, read, allow\n",
			wantErr: ErrInvalidPolicyRow,
			wantSub: "bad domain",
		},
		{
			name:    "duplicate_row",
			csv:     "p, role:owner, *, bot, read, allow\np, role:owner, *, bot, read, allow\n",
			wantErr: ErrDuplicatePolicyRow,
			wantSub: "line 2",
		},
		{
			name:    "empty_policy",
			csv:     "# comments only\n\n",
			wantErr: ErrEmptyPolicy,
			wantSub: "no p rows",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, err := LoadGORM(ctx, store.DB(), strings.NewReader(tc.csv))
			if !errors.Is(err, tc.wantErr) {
				t.Fatalf("got err=%v, want %v", err, tc.wantErr)
			}
			if !strings.Contains(err.Error(), tc.wantSub) {
				t.Fatalf("err=%q missing %q", err.Error(), tc.wantSub)
			}
		})
	}
}

// TestAC3_CleanCheckoutContractsTelemetryAndWiring covers AC-3:
// Validates config/casbin/model.conf (RBAC with domains, deny overrides,
// keyMatch2), embedded-vs-disk parity, structured auth.auth_casbin_model
// logging without secret leakage, and hugo-cloud WireApp registration.
func TestAC3_CleanCheckoutContractsTelemetryAndWiring(t *testing.T) {
	ctx := context.Background()
	root := repoRoot(t)

	// 1. Validate embedded and on-disk model.conf + policy.csv parity.
	if err := ValidateDefaultModel(); err != nil {
		t.Fatalf("ValidateDefaultModel failed: %v", err)
	}
	diskModel, err := os.ReadFile(filepath.Join(root, "config", "casbin", "model.conf"))
	if err != nil {
		t.Fatalf("read disk model.conf: %v", err)
	}
	if string(diskModel) != casbinconfig.ModelConf {
		t.Fatal("embedded ModelConf differs from config/casbin/model.conf")
	}
	diskPolicy, err := os.ReadFile(filepath.Join(root, "config", "casbin", "policy.csv"))
	if err != nil {
		t.Fatalf("read disk policy.csv: %v", err)
	}
	if string(diskPolicy) != casbinconfig.PolicyCSV {
		t.Fatal("embedded PolicyCSV differs from config/casbin/policy.csv")
	}
	if err := ValidateModel(strings.NewReader("[request_definition]\nr = sub, obj, act\n")); !errors.Is(err, ErrInvalidModel) {
		t.Fatalf("ValidateModel accepted malformed model: %v", err)
	}

	// 2. Verify model.conf semantics: domain isolation, operator `*`, keyMatch2, deny-overrides.
	store := newTestCoreStore(t)
	var logBuf bytes.Buffer
	logger := slog.New(slog.NewJSONHandler(&logBuf, &slog.HandlerOptions{Level: slog.LevelDebug}))
	if _, err := LoadDefault(ctx, store.SQLDB(), DialectSQLite, WithLogger(logger)); err != nil {
		t.Fatalf("LoadDefault with logger: %v", err)
	}

	ev := loadEvaluatorFromStore(t, store)
	ev.gRows = append(ev.gRows,
		[3]string{"user:acme-owner", "role:owner", "acct:acme"},
		[3]string{"user:op", "role:operator", "*"},
	)
	if !ev.enforce("user:acme-owner", "acct:acme", "bot", "write") {
		t.Error("expected acme owner allowed bot:write in acct:acme")
	}
	if ev.enforce("user:acme-owner", "acct:globex", "bot", "write") {
		t.Error("expected acme owner DENIED bot:write in acct:globex (domain isolation)")
	}
	if !ev.enforce("user:op", "*", "platform", "admin") {
		t.Error("expected operator allowed platform:admin in domain *")
	}
	if ev.enforce("user:acme-owner", "acct:acme", "platform", "admin") {
		t.Error("expected acme owner DENIED platform:admin")
	}
	// Verify deny overrides allow per e = some(allow) && !some(deny) and keyMatch2 on obj.
	ev.pRows = append(ev.pRows,
		PolicyRow{PType: "p", Sub: "role:owner", Dom: "*", Obj: "bot/:id", Act: "read", Eft: "allow"},
		PolicyRow{PType: "p", Sub: "role:owner", Dom: "acct:acme", Obj: "bot/locked", Act: "read", Eft: "deny"},
	)
	if !ev.enforce("user:acme-owner", "acct:acme", "bot/atlas", "read") {
		t.Error("expected keyMatch2 bot/:id to allow bot/atlas")
	}
	if ev.enforce("user:acme-owner", "acct:acme", "bot/locked", "read") {
		t.Error("expected explicit deny row to override keyMatch2 allow row")
	}

	// 3. Verify structured auth.auth_casbin_model telemetry log record.
	foundLog := false
	for _, line := range strings.Split(strings.TrimSpace(logBuf.String()), "\n") {
		if strings.TrimSpace(line) == "" {
			continue
		}
		var rec map[string]any
		if err := json.Unmarshal([]byte(line), &rec); err != nil {
			t.Fatalf("parse json log line %q: %v", line, err)
		}
		if rec["msg"] == "auth.auth_casbin_model" {
			foundLog = true
			for _, field := range []string{"account_id", "bot_id", "run_id", "outcome", "dialect", "total", "changed"} {
				if _, ok := rec[field]; !ok {
					t.Errorf("auth.auth_casbin_model log missing field %q", field)
				}
			}
		}
	}
	if !foundLog {
		t.Fatalf("expected auth.auth_casbin_model log record, got: %s", logBuf.String())
	}

	// 4. Verify WireApp registers authz.policy_loader cleanly on hugo-cloud App.
	t.Setenv("OTEL_SDK_DISABLED", "true")
	testApp, err := app.New(ctx, app.Config{
		Role:        app.RoleAPI,
		Env:         "local",
		DatabaseURL: "postgres://hugo:hugo@127.0.0.1:5432/hugo?sslmode=disable",
	}, app.WithRegistrations(corestore.WireApp, WireApp))
	if err != nil {
		t.Fatalf("app.New with WireApp: %v", err)
	}
	defer func() { _ = testApp.Close(ctx) }()

	rawLoader, ok := testApp.Repos.Lookup("authz.policy_loader")
	if !ok {
		t.Fatal("WireApp did not register authz.policy_loader")
	}
	if _, ok := rawLoader.(*Loader); !ok {
		t.Fatalf("authz.policy_loader has type %T, want *Loader", rawLoader)
	}

	// 5. Verify nil/unsupported dialect defensive error handling.
	if _, err := LoadSQL(ctx, nil, DialectSQLite, strings.NewReader(casbinconfig.PolicyCSV)); err == nil {
		t.Error("expected error for nil sql.DB")
	}
	if _, err := LoadSQL(ctx, &sql.DB{}, Dialect("mysql"), strings.NewReader(casbinconfig.PolicyCSV)); !errors.Is(err, ErrUnsupportedDialect) {
		t.Errorf("expected ErrUnsupportedDialect, got %v", err)
	}
}

// TestAC4_CR003_CapabilitiesPolicyMatrix verifies every CR-003 Casbin cell
// across all 6 roles (including viewer denied credential:read and member denied
// knowledge:admin, credential:admin, skill:admin).
func TestAC4_CR003_CapabilitiesPolicyMatrix(t *testing.T) {
	store := newTestCoreStore(t)
	if _, err := LoadDefaultGORM(context.Background(), store.DB()); err != nil {
		t.Fatalf("LoadDefaultGORM: %v", err)
	}
	ev := loadEvaluatorFromStore(t, store)
	assertRoleMatrix(t, ev, map[string]map[string][]string{
		"assignment": {
			"read":  {"owner", "admin", "member", "viewer", "approver"},
			"write": {"owner", "admin", "member"},
		},
		"bot": {
			"delegate": {"owner", "admin", "member"},
		},
		"knowledge": {
			"read":  {"owner", "admin", "member", "viewer"},
			"write": {"owner", "admin", "member"},
			"admin": {"owner", "admin"},
		},
		"credential": {
			"read":  {"owner", "admin", "member"},
			"write": {"owner", "admin", "member"},
			"admin": {"owner", "admin"},
			"use":   {"owner", "admin", "member"},
		},
		"skill": {
			"admin": {"owner", "admin"},
		},
	})
}

// TestAC5_CR007_BrowserBackendsPolicyMatrix verifies every CR-007 Casbin cell
// for browser_backend and browser_routing across all 6 roles.
func TestAC5_CR007_BrowserBackendsPolicyMatrix(t *testing.T) {
	store := newTestCoreStore(t)
	if _, err := LoadDefaultGORM(context.Background(), store.DB()); err != nil {
		t.Fatalf("LoadDefaultGORM: %v", err)
	}
	ev := loadEvaluatorFromStore(t, store)
	assertRoleMatrix(t, ev, map[string]map[string][]string{
		"browser_backend": {
			"read":  {"owner", "admin", "member", "viewer"},
			"write": {"owner", "admin", "member"},
			"admin": {"owner", "admin"},
		},
		"browser_routing": {
			"read":  {"owner", "admin", "member", "viewer"},
			"write": {"owner", "admin", "member"},
			"admin": {"owner", "admin"},
		},
	})
}

// TestAC6_CR009_ProductCapabilitiesPolicyMatrix verifies every CR-009 Casbin
// cell in docs/spec/AUTH-TENANCY.md §8 across all 6 roles (confirming member is
// denied integration_policy:write, viewer is denied mfa_policy:read, approver
// is allowed signin:write, and platform:admin is operator-only).
func TestAC6_CR009_ProductCapabilitiesPolicyMatrix(t *testing.T) {
	store := newTestCoreStore(t)
	if _, err := LoadDefaultGORM(context.Background(), store.DB()); err != nil {
		t.Fatalf("LoadDefaultGORM: %v", err)
	}
	ev := loadEvaluatorFromStore(t, store)
	assertRoleMatrix(t, ev, map[string]map[string][]string{
		"research": {
			"read":  {"owner", "admin", "member", "viewer", "approver"},
			"write": {"owner", "admin", "member"},
		},
		"storage": {
			"read":  {"owner", "admin", "member", "viewer", "approver"},
			"write": {"owner", "admin", "member"},
			"admin": {"owner", "admin"},
		},
		"integration_policy": {
			"read":  {"owner", "admin", "member", "viewer", "approver"},
			"write": {"owner", "admin"},
			"admin": {"owner", "admin"},
		},
		"mfa_policy": {
			"read":  {"owner", "admin", "member", "approver"},
			"admin": {"owner", "admin"},
		},
		"signin": {
			"write": {"owner", "admin", "member", "approver"},
		},
		"platform": {
			"admin": {"operator"},
		},
	})
}

// TestAC7_CR010_ModelSelectionPolicyMatrix verifies every CR-010 Casbin cell
// for model_profile and model_policy across all 6 roles.
func TestAC7_CR010_ModelSelectionPolicyMatrix(t *testing.T) {
	store := newTestCoreStore(t)
	if _, err := LoadDefaultGORM(context.Background(), store.DB()); err != nil {
		t.Fatalf("LoadDefaultGORM: %v", err)
	}
	ev := loadEvaluatorFromStore(t, store)
	assertRoleMatrix(t, ev, map[string]map[string][]string{
		"model_profile": {
			"read":  {"owner", "admin", "member", "viewer"},
			"write": {"owner", "admin", "member"},
			"admin": {"owner", "admin"},
		},
		"model_policy": {
			"read":  {"owner", "admin", "member", "viewer"},
			"admin": {"owner", "admin"},
		},
	})
}
