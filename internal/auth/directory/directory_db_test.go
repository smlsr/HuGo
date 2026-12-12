// Tests for AUTH-DIRECTORY (link.Directory over HUGO tables with ScopePolicy).
//
// Runs all ssokit linking, compare-and-set subject binding, ScopePolicy, group
// sync, and hash-chained audit scenarios over real SQL (always on pure-Go
// SQLite so `go test -tags db ./internal/auth/directory/...` and `make ci-local`
// exit 0 from a clean checkout without external services, and also against
// PostgreSQL 17 whenever TEST_DATABASE_URL, HUGO_TEST_POSTGRES_DSN, or
// DATABASE_URL is set or local Postgres is reachable).
package directory_test

import (
	"bytes"
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	_ "github.com/jackc/pgx/v5/stdlib"
	"github.com/ttec-digital-humanify/ssokit"
	"github.com/ttec-digital-humanify/ssokit/link"
	"gorm.io/gorm"

	"github.com/hugo-ai/hugo/internal/auth/directory"
	"github.com/hugo-ai/hugo/internal/auth/kit"
	"github.com/hugo-ai/hugo/internal/cloud/app"
	"github.com/hugo-ai/hugo/internal/store/approvals"
	corestore "github.com/hugo-ai/hugo/internal/store/core"
	"github.com/hugo-ai/hugo/internal/store/migrate"
	"github.com/hugo-ai/hugo/pkg/ports"
)

type fixedClock struct {
	t time.Time
}

func (c fixedClock) Now() time.Time                         { return c.t }
func (c fixedClock) After(d time.Duration) <-chan time.Time { return time.After(d) }

type testHarness struct {
	name      string
	core      *corestore.Store
	approvals *approvals.Store
	dir       *directory.Directory
	policy    *directory.ScopePolicyChecker
	linker    *link.Linker
	logs      *bytes.Buffer
	clock     fixedClock
}

func forEachSQLBackend(t *testing.T, fn func(t *testing.T, h *testHarness)) {
	t.Helper()

	t.Run("sqlite", func(t *testing.T) {
		h := newSQLiteHarness(t, nil)
		fn(t, h)
	})

	if baseDSN, ok := availablePostgresDSN(t); ok {
		t.Run("postgres", func(t *testing.T) {
			h := newPostgresHarness(t, baseDSN, nil)
			fn(t, h)
		})
	}
}

func newSQLiteHarness(t *testing.T, onGrantsChanged directory.GrantSyncHook) *testHarness {
	t.Helper()
	ctx := context.Background()
	dbFile := filepath.Join(t.TempDir(), "auth-directory.db")

	botMigrator, err := migrate.OpenBot(ctx, dbFile)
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

	clk := fixedClock{t: time.Date(2026, 6, 15, 12, 0, 0, 0, time.UTC)}
	core, err := corestore.Open(ctx, corestore.Config{
		Dialect: corestore.DialectSQLite,
		DSN:     dbFile,
		Clock:   clk,
	})
	if err != nil {
		t.Fatalf("corestore.Open(sqlite): %v", err)
	}
	t.Cleanup(func() { _ = core.Close() })

	if err := corestore.MigrateSQLite(ctx, core.SQLDB()); err != nil {
		t.Fatalf("corestore.MigrateSQLite: %v", err)
	}

	return buildHarness(t, "sqlite", core, clk, onGrantsChanged)
}

func availablePostgresDSN(t *testing.T) (string, bool) {
	t.Helper()
	explicit := false
	baseDSN := ""
	for _, key := range []string{"TEST_DATABASE_URL", "HUGO_TEST_POSTGRES_DSN", "DATABASE_URL"} {
		if v := strings.TrimSpace(os.Getenv(key)); v != "" {
			baseDSN = v
			explicit = true
			break
		}
	}
	if baseDSN == "" {
		baseDSN = "postgres://hugo:hugo@127.0.0.1:5432/hugo?sslmode=disable"
	}

	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	db, err := sql.Open("pgx", baseDSN)
	if err != nil {
		if explicit {
			t.Fatalf("open explicit postgres DSN: %v", err)
		}
		return "", false
	}
	defer func() { _ = db.Close() }()
	if err := db.PingContext(ctx); err != nil {
		if explicit {
			t.Fatalf("ping explicit postgres DSN: %v", err)
		}
		return "", false
	}
	return baseDSN, true
}

func newPostgresHarness(t *testing.T, baseDSN string, onGrantsChanged directory.GrantSyncHook) *testHarness {
	t.Helper()
	ctx := context.Background()

	var suffix [6]byte
	if _, err := rand.Read(suffix[:]); err != nil {
		t.Fatalf("rand db suffix: %v", err)
	}
	dbName := "hugo_authdir_" + hex.EncodeToString(suffix[:])

	adminDB, err := sql.Open("pgx", baseDSN)
	if err != nil {
		t.Fatalf("open postgres admin: %v", err)
	}
	if _, err := adminDB.ExecContext(ctx, fmt.Sprintf("CREATE DATABASE %s", dbName)); err != nil {
		_ = adminDB.Close()
		t.Fatalf("create temp postgres db %s: %v", dbName, err)
	}
	t.Cleanup(func() {
		_, _ = adminDB.ExecContext(context.Background(),
			"SELECT pg_terminate_backend(pid) FROM pg_stat_activity WHERE datname = $1 AND pid <> pg_backend_pid()", dbName)
		_, _ = adminDB.ExecContext(context.Background(), fmt.Sprintf("DROP DATABASE IF EXISTS %s", dbName))
		_ = adminDB.Close()
	})

	u, err := url.Parse(baseDSN)
	if err != nil {
		t.Fatalf("parse postgres dsn: %v", err)
	}
	u.Path = "/" + dbName
	tempDSN := u.String()

	cloudMigrator, err := migrate.OpenCloud(ctx, tempDSN)
	if err != nil {
		t.Fatalf("migrate.OpenCloud: %v", err)
	}
	if _, err := cloudMigrator.Up(ctx); err != nil {
		_ = cloudMigrator.Close()
		t.Fatalf("migrate.OpenCloud Up: %v", err)
	}
	if err := cloudMigrator.Close(); err != nil {
		t.Fatalf("close cloud migrator: %v", err)
	}

	clk := fixedClock{t: time.Date(2026, 6, 15, 12, 0, 0, 0, time.UTC)}
	core, err := corestore.Open(ctx, corestore.Config{
		Dialect: corestore.DialectPostgres,
		DSN:     tempDSN,
		Clock:   clk,
	})
	if err != nil {
		t.Fatalf("corestore.Open(postgres): %v", err)
	}
	t.Cleanup(func() { _ = core.Close() })

	return buildHarness(t, "postgres", core, clk, onGrantsChanged)
}

func buildHarness(t *testing.T, name string, core *corestore.Store, clk fixedClock, onGrantsChanged directory.GrantSyncHook) *testHarness {
	t.Helper()

	var logBuf bytes.Buffer
	logger := slog.New(slog.NewJSONHandler(&logBuf, &slog.HandlerOptions{Level: slog.LevelDebug}))

	appStore, err := approvals.OpenGORM(core.DB(), approvals.WithClock(clk), approvals.WithLogger(logger))
	if err != nil {
		t.Fatalf("approvals.OpenGORM: %v", err)
	}

	dir, err := directory.New(directory.Config{
		Store:           core,
		Clock:           clk,
		Logger:          logger,
		OnGrantsChanged: onGrantsChanged,
	})
	if err != nil {
		t.Fatalf("directory.New: %v", err)
	}

	pol, err := directory.DefaultScopePolicy()
	if err != nil {
		t.Fatalf("directory.DefaultScopePolicy: %v", err)
	}

	linker, err := link.New(link.Config{
		Directory: dir,
		Policy:    pol.PolicyFunc(),
		Now:       clk.Now,
		NewID:     directory.NewID,
	})
	if err != nil {
		t.Fatalf("link.New: %v", err)
	}

	return &testHarness{
		name:      name,
		core:      core,
		approvals: appStore,
		dir:       dir,
		policy:    pol,
		linker:    linker,
		logs:      &logBuf,
		clock:     clk,
	}
}

func seedAccount(t *testing.T, s *corestore.Store, slug, name string) corestore.Account {
	t.Helper()
	acct := corestore.Account{
		ID:        corestore.NewULID(),
		Name:      name,
		Slug:      slug,
		PlanID:    "pro",
		CreatedAt: time.Date(2026, 6, 1, 0, 0, 0, 0, time.UTC),
	}
	if err := s.Accounts().Put(context.Background(), acct); err != nil {
		t.Fatalf("seed account %s: %v", slug, err)
	}
	return acct
}

func seedUser(t *testing.T, s *corestore.Store, email, authType, status, idp, sub string) corestore.User {
	t.Helper()
	name := "Test User"
	u := corestore.User{
		ID:          corestore.NewULID(),
		Email:       email,
		DisplayName: &name,
		AuthType:    authType,
		Status:      status,
		CreatedAt:   time.Date(2026, 6, 1, 0, 0, 0, 0, time.UTC),
	}
	if idp != "" {
		v := idp
		u.IDP = &v
	}
	if sub != "" {
		v := sub
		u.IDPSubject = &v
	}
	if err := s.Users().Put(context.Background(), u); err != nil {
		t.Fatalf("seed user %s: %v", email, err)
	}
	return u
}

func seedMembership(t *testing.T, s *corestore.Store, accountID, userID string) corestore.Membership {
	t.Helper()
	m := corestore.Membership{
		ID:        corestore.NewULID(),
		AccountID: accountID,
		UserID:    userID,
		CreatedAt: time.Date(2026, 6, 1, 0, 0, 0, 0, time.UTC),
	}
	ctx := ports.WithAccount(context.Background(), accountID)
	if err := s.Memberships().Put(ctx, m); err != nil {
		t.Fatalf("seed membership: %v", err)
	}
	return m
}

func seedMapping(t *testing.T, s *corestore.Store, accountID, idp, group, role, scopeType, scopeID string) corestore.SSOGroupMapping {
	t.Helper()
	m := corestore.SSOGroupMapping{
		ID:        corestore.NewULID(),
		AccountID: accountID,
		IDP:       idp,
		IDPGroup:  group,
		Role:      role,
		ScopeType: scopeType,
		ScopeID:   scopeID,
	}
	ctx := ports.WithAccount(context.Background(), accountID)
	if err := s.SSOGroupMappings().Put(ctx, m); err != nil {
		t.Fatalf("seed mapping: %v", err)
	}
	return m
}

func seedGrant(t *testing.T, s *corestore.Store, accountID, userID, role, scopeType, scopeID, grantedBy string) corestore.Grant {
	t.Helper()
	g := corestore.Grant{
		ID:        corestore.NewULID(),
		AccountID: accountID,
		UserID:    userID,
		Role:      role,
		ScopeType: scopeType,
		ScopeID:   scopeID,
		GrantedBy: grantedBy,
		CreatedAt: time.Date(2026, 6, 1, 0, 0, 0, 0, time.UTC),
	}
	ctx := ports.WithAccount(context.Background(), accountID)
	if err := s.Grants().Put(ctx, g); err != nil {
		t.Fatalf("seed grant: %v", err)
	}
	return g
}

func listAllAuditRows(t *testing.T, db *gorm.DB) []approvals.AuditEvent {
	t.Helper()
	var rows []approvals.AuditEvent
	if err := db.Order("id ASC").Find(&rows).Error; err != nil {
		t.Fatalf("list audit_events: %v", err)
	}
	for i := range rows {
		rows[i].ID = strings.TrimSpace(rows[i].ID)
		rows[i].AccountID = strings.TrimSpace(rows[i].AccountID)
	}
	return rows
}

func assertAuditRowsOmitString(t *testing.T, rows []approvals.AuditEvent, forbidden string) {
	t.Helper()
	needle := strings.ToLower(forbidden)
	for _, r := range rows {
		fields := []string{r.ID, r.AccountID, r.Actor, r.Action, r.Outcome}
		if r.Kind != nil {
			fields = append(fields, *r.Kind)
		}
		if r.Target != nil {
			fields = append(fields, *r.Target)
		}
		if r.RuleID != nil {
			fields = append(fields, *r.RuleID)
		}
		for _, f := range fields {
			if strings.Contains(strings.ToLower(f), needle) {
				t.Fatalf("audit row %s leaked forbidden string %q in field %q", r.ID, forbidden, f)
			}
		}
	}
}

// TestAC1_BoundAccountNeverMatchedByEmailForAnotherSubjectAndAuditOmitsEmail
// verifies AC-1: given an account bound to subject A, when subject B presents
// the same verified e-mail, no match is made, an audit row is written without
// the e-mail, logs omit the e-mail, and the existing binding stays intact.
func TestAC1_BoundAccountNeverMatchedByEmailForAnotherSubjectAndAuditOmitsEmail(t *testing.T) {
	forEachSQLBackend(t, func(t *testing.T, h *testHarness) {
		ctx := context.Background()
		email := "owner@acme.test"

		acme := seedAccount(t, h.core, "acme", "Acme Robotics")
		u := seedUser(t, h.core, email, "sso", "active", "fake", "sub-a")
		seedMembership(t, h.core, acme.ID, u.ID)
		seedMapping(t, h.core, acme.ID, "fake", "hugo-owners", "owner", directory.ScopeTypeAccount, acme.ID)

		accounts, err := h.linker.Link(ctx, sso.Identity{
			IDP:          "fake",
			Subject:      "sub-b",
			Email:        email,
			EmailTrusted: true,
			Groups:       []string{"hugo-owners"},
		})
		if !errors.Is(err, link.ErrUnknownUser) {
			t.Fatalf("Link(sub-b with bound email) err = %v, want link.ErrUnknownUser (accounts=%+v)", err, accounts)
		}
		if len(accounts) != 0 {
			t.Fatalf("expected 0 linked accounts, got %d", len(accounts))
		}

		mapped := kit.MapError(err)
		if mapped.Status != http.StatusUnauthorized || mapped.Code != "invalid_credentials" {
			t.Fatalf("kit.MapError(ErrUnknownUser) = %+v, want 401 invalid_credentials", mapped)
		}

		rows := listAllAuditRows(t, h.core.DB())
		if len(rows) != 1 {
			t.Fatalf("audit_events count = %d, want 1 (%+v)", len(rows), rows)
		}
		ev := rows[0]
		if ev.Action != link.ActionUnknownUser || ev.AccountID != "*" || ev.Actor != "anonymous" || ev.Outcome != "deny" {
			t.Fatalf("unexpected unknown-user audit row: %+v", ev)
		}
		assertAuditRowsOmitString(t, rows, email)

		if err := h.approvals.AuditChain().Verify(ctx, "*"); err != nil {
			t.Fatalf("AuditChain.Verify(*): %v", err)
		}

		if strings.Contains(strings.ToLower(h.logs.String()), strings.ToLower(email)) {
			t.Fatalf("directory logs leaked e-mail %q on auth refusal: %s", email, h.logs.String())
		}

		// Verify user remains bound to sub-a and received zero grants.
		reloaded, err := h.core.Users().Get(ctx, u.ID)
		if err != nil {
			t.Fatalf("reload user: %v", err)
		}
		if reloaded.IDPSubject == nil || *reloaded.IDPSubject != "sub-a" {
			t.Fatalf("user idp_subject mutated to %v, want sub-a", reloaded.IDPSubject)
		}

		// Defense-in-depth: even if AppendEvent is called with an e-mail-shaped actor
		// or subject, sanitizeAuditToken ensures no e-mail is ever persisted.
		if err := h.dir.AppendEvent(ctx, link.Event{
			Org:    "*",
			UserID: "unknown",
			Action: link.ActionUnknownUser,
			Actor:  "attacker@evil.test",
			At:     h.clock.Now().Add(time.Second),
			After:  map[string]string{"idp": "fake", "idp_subject": "victim@acme.test"},
		}); err != nil {
			t.Fatalf("AppendEvent defense-in-depth: %v", err)
		}
		allRows := listAllAuditRows(t, h.core.DB())
		assertAuditRowsOmitString(t, allRows, "attacker@evil.test")
		assertAuditRowsOmitString(t, allRows, "victim@acme.test")
		if err := h.approvals.AuditChain().Verify(ctx, "*"); err != nil {
			t.Fatalf("AuditChain.Verify(*) after second append: %v", err)
		}
	})
}

// TestAC2_CrossAccountMappingIgnoredByGroupSyncAndScopePolicy verifies AC-2:
// mapping rows belonging to another account (as well as cross-account scope_id,
// platform/* scopes, platform-only roles like operator, and roles absent from
// config/casbin/policy.csv) are ignored during group sync.
func TestAC2_CrossAccountMappingIgnoredByGroupSyncAndScopePolicy(t *testing.T) {
	forEachSQLBackend(t, func(t *testing.T, h *testHarness) {
		ctx := context.Background()

		acme := seedAccount(t, h.core, "acme", "Acme Robotics")
		globex := seedAccount(t, h.core, "globex", "Globex")

		u := seedUser(t, h.core, "owner@acme.test", "sso", "active", "fake", "sub-owner")
		seedMembership(t, h.core, acme.ID, u.ID)

		// 1. Valid own-account mapping for acme.
		seedMapping(t, h.core, acme.ID, "fake", "hugo-owners", "owner", directory.ScopeTypeAccount, acme.ID)
		// 2. Mapping row owned by another account (globex) with the same IdP & group.
		seedMapping(t, h.core, globex.ID, "fake", "hugo-owners", "admin", directory.ScopeTypeAccount, globex.ID)
		// 3. Cross-account scope_id stuffed inside acme's mappings table.
		seedMapping(t, h.core, acme.ID, "fake", "hugo-owners", "admin", directory.ScopeTypeAccount, globex.ID)
		// 4. Platform / wildcard scope escalation attempt.
		seedMapping(t, h.core, acme.ID, "fake", "hugo-owners", "operator", "platform", "*")
		// 5. Wildcard scope_id with acct scope_type.
		seedMapping(t, h.core, acme.ID, "fake", "hugo-owners", "owner", directory.ScopeTypeAccount, "*")
		// 6. Platform-only role (`operator`) even when scope_type is acct and scope_id is own account.
		seedMapping(t, h.core, acme.ID, "fake", "hugo-owners", "operator", directory.ScopeTypeAccount, acme.ID)
		// 7. Unknown role absent from config/casbin/policy.csv.
		seedMapping(t, h.core, acme.ID, "fake", "hugo-owners", "superadmin", directory.ScopeTypeAccount, acme.ID)
		// 8. Mapping for a different IdP.
		seedMapping(t, h.core, acme.ID, "okta", "hugo-owners", "member", directory.ScopeTypeAccount, acme.ID)

		// Direct SQL check: Directory.GroupRoles never returns globex's or okta's rows for acme/fake.
		rawMappings, err := h.dir.GroupRoles(ctx, acme.ID, "fake", []string{"hugo-owners"})
		if err != nil {
			t.Fatalf("GroupRoles: %v", err)
		}
		for _, m := range rawMappings {
			if m.Org != acme.ID {
				t.Fatalf("GroupRoles leaked cross-account mapping: %+v", m)
			}
			if m.IDP != "fake" {
				t.Fatalf("GroupRoles leaked other-IdP mapping: %+v", m)
			}
		}

		// Full Linker sync: only the single valid own-account policy.csv role survives.
		linked, err := h.linker.Link(ctx, sso.Identity{
			IDP:          "fake",
			Subject:      "sub-owner",
			Email:        "owner@acme.test",
			EmailTrusted: true,
			Groups:       []string{"hugo-owners"},
		})
		if err != nil {
			t.Fatalf("Link: %v", err)
		}
		if len(linked) != 1 {
			t.Fatalf("linked count = %d, want 1", len(linked))
		}
		if len(linked[0].Grants) != 1 {
			t.Fatalf("grants = %+v, want exactly 1 valid acme owner grant", linked[0].Grants)
		}
		g := linked[0].Grants[0]
		if g.Role != "owner" || g.ScopeType != directory.ScopeTypeAccount || g.ScopeID != acme.ID || g.GrantedBy != "sso:fake" {
			t.Fatalf("unexpected grant = %+v, want owner/acct/%s by sso:fake", g, acme.ID)
		}
		if err := h.approvals.AuditChain().Verify(ctx, acme.ID); err != nil {
			t.Fatalf("AuditChain.Verify(acme): %v", err)
		}

		// Direct ScopePolicy unit matrix covering every tenant role in policy.csv and every refusal vector.
		wantAllowedRoles := []string{"admin", "approver", "member", "owner", "viewer"}
		if gotRoles := h.policy.AllowedRoles(); !slices.Equal(gotRoles, wantAllowedRoles) {
			t.Fatalf("AllowedRoles() = %v, want %v", gotRoles, wantAllowedRoles)
		}
		for _, role := range wantAllowedRoles {
			ok, err := h.policy.Allow(ctx, acme.ID, link.GroupRole{
				Org: acme.ID, IDP: "fake", Group: "g", Role: role,
				ScopeType: directory.ScopeTypeAccount, ScopeID: acme.ID,
			})
			if err != nil || !ok {
				t.Fatalf("ScopePolicy rejected valid tenant role %q: ok=%v err=%v", role, ok, err)
			}
		}

		deniedCases := []struct {
			name string
			org  string
			m    link.GroupRole
		}{
			{"other_org_row", acme.ID, link.GroupRole{Org: globex.ID, Role: "owner", ScopeType: "acct", ScopeID: globex.ID}},
			{"cross_account_scope", acme.ID, link.GroupRole{Org: acme.ID, Role: "owner", ScopeType: "acct", ScopeID: globex.ID}},
			{"platform_scope_type", acme.ID, link.GroupRole{Org: acme.ID, Role: "owner", ScopeType: "platform", ScopeID: acme.ID}},
			{"wildcard_scope_id", acme.ID, link.GroupRole{Org: acme.ID, Role: "owner", ScopeType: "acct", ScopeID: "*"}},
			{"wildcard_org", "*", link.GroupRole{Org: "*", Role: "owner", ScopeType: "acct", ScopeID: "*"}},
			{"empty_org", "", link.GroupRole{Org: "", Role: "owner", ScopeType: "acct", ScopeID: ""}},
			{"platform_operator_role", acme.ID, link.GroupRole{Org: acme.ID, Role: "operator", ScopeType: "acct", ScopeID: acme.ID}},
			{"prefixed_role_name", acme.ID, link.GroupRole{Org: acme.ID, Role: "role:owner", ScopeType: "acct", ScopeID: acme.ID}},
			{"unknown_role", acme.ID, link.GroupRole{Org: acme.ID, Role: "root", ScopeType: "acct", ScopeID: acme.ID}},
			{"wrong_scope_type_account", acme.ID, link.GroupRole{Org: acme.ID, Role: "owner", ScopeType: "account", ScopeID: acme.ID}},
		}
		for _, tc := range deniedCases {
			ok, err := h.policy.Allow(ctx, tc.org, tc.m)
			if err != nil || ok {
				t.Fatalf("ScopePolicy(%s) = (%v, %v), want (false, nil)", tc.name, ok, err)
			}
		}
	})
}

type bindBarrierDirectory struct {
	link.Directory
	ready   sync.WaitGroup
	release chan struct{}
}

func (b *bindBarrierDirectory) BindSubject(ctx context.Context, id, idp, subject string, ev link.Event) (bool, error) {
	b.ready.Done()
	<-b.release
	return b.Directory.BindSubject(ctx, id, idp, subject, ev)
}

// TestAC3_ConcurrentFirstLoginsDifferentSubjectsExactlyOneSucceeds verifies AC-3:
// given two concurrent first logins binding different subjects, when both
// commit, exactly one succeeds and the other login is refused with
// link.ErrBindRace (mapped to 401 invalid_credentials).
func TestAC3_ConcurrentFirstLoginsDifferentSubjectsExactlyOneSucceeds(t *testing.T) {
	forEachSQLBackend(t, func(t *testing.T, h *testHarness) {
		ctx := context.Background()

		t.Run("deterministic_barrier_race", func(t *testing.T) {
			acme := seedAccount(t, h.core, "acme-race-"+corestore.NewULID()[:6], "Acme Race")
			u := seedUser(t, h.core, "race@acme.test", "sso", "active", "", "")
			seedMembership(t, h.core, acme.ID, u.ID)
			seedMapping(t, h.core, acme.ID, "fake", "hugo-owners", "owner", directory.ScopeTypeAccount, acme.ID)

			barrier := &bindBarrierDirectory{
				Directory: h.dir,
				release:   make(chan struct{}),
			}
			barrier.ready.Add(2)

			racingLinker, err := link.New(link.Config{
				Directory: barrier,
				Policy:    h.policy.PolicyFunc(),
				Now:       h.clock.Now,
				NewID:     directory.NewID,
			})
			if err != nil {
				t.Fatalf("link.New: %v", err)
			}

			type result struct {
				sub      string
				accounts []link.Account
				err      error
			}
			results := make(chan result, 2)

			startLogin := func(sub string) {
				accts, linkErr := racingLinker.Link(ctx, sso.Identity{
					IDP:          "fake",
					Subject:      sub,
					Email:        "race@acme.test",
					EmailTrusted: true,
					Groups:       []string{"hugo-owners"},
				})
				results <- result{sub: sub, accounts: accts, err: linkErr}
			}

			go startLogin("sub-alpha")
			go startLogin("sub-beta")

			// Wait until BOTH logins have read the unbound user and reached BindSubject.
			barrier.ready.Wait()
			close(barrier.release)

			r1 := <-results
			r2 := <-results

			var winners, losers []result
			for _, r := range []result{r1, r2} {
				if r.err == nil {
					winners = append(winners, r)
				} else {
					losers = append(losers, r)
				}
			}
			if len(winners) != 1 || len(losers) != 1 {
				t.Fatalf("race outcomes: winners=%d losers=%d (r1=%+v, r2=%+v); want exactly 1 winner and 1 loser",
					len(winners), len(losers), r1, r2)
			}

			winner := winners[0]
			loser := losers[0]

			if !errors.Is(loser.err, link.ErrBindRace) {
				t.Fatalf("loser err = %v, want link.ErrBindRace", loser.err)
			}
			if mapped := kit.MapError(loser.err); mapped.Status != http.StatusUnauthorized || mapped.Code != "invalid_credentials" {
				t.Fatalf("kit.MapError(loser) = %+v, want 401 invalid_credentials", mapped)
			}
			if len(winner.accounts) != 1 || winner.accounts[0].Subject != winner.sub || len(winner.accounts[0].Grants) != 1 {
				t.Fatalf("unexpected winner accounts: %+v", winner.accounts)
			}

			// Verify persisted state: user bound strictly to winner, 1 sso_bound + 1 role_granted audit row.
			reloaded, err := h.core.Users().Get(ctx, u.ID)
			if err != nil {
				t.Fatalf("reload user: %v", err)
			}
			if reloaded.IDPSubject == nil || *reloaded.IDPSubject != winner.sub {
				t.Fatalf("persisted idp_subject = %v, want %q", reloaded.IDPSubject, winner.sub)
			}

			var acmeAudits []approvals.AuditEvent
			if err := h.core.DB().Where("account_id = ?", acme.ID).Order("id ASC").Find(&acmeAudits).Error; err != nil {
				t.Fatalf("query acme audit rows: %v", err)
			}
			boundCount, grantedCount := 0, 0
			for _, ev := range acmeAudits {
				switch ev.Action {
				case link.ActionBound:
					boundCount++
				case link.ActionGranted:
					grantedCount++
				}
			}
			if boundCount != 1 || grantedCount != 1 {
				t.Fatalf("acme audit counts bound=%d granted=%d, want 1 and 1 (%+v)", boundCount, grantedCount, acmeAudits)
			}
			if err := h.approvals.AuditChain().Verify(ctx, acme.ID); err != nil {
				t.Fatalf("AuditChain.Verify(acme): %v", err)
			}
		})

		t.Run("multi_goroutine_unhooked_race", func(t *testing.T) {
			acme := seedAccount(t, h.core, "acme-swarm-"+corestore.NewULID()[:6], "Acme Swarm")
			u := seedUser(t, h.core, "swarm@acme.test", "sso", "active", "", "")
			seedMembership(t, h.core, acme.ID, u.ID)
			seedMapping(t, h.core, acme.ID, "fake", "hugo-owners", "owner", directory.ScopeTypeAccount, acme.ID)

			const racers = 8
			start := make(chan struct{})
			errs := make(chan error, racers)
			for i := range racers {
				sub := fmt.Sprintf("sub-swarm-%d", i)
				go func() {
					<-start
					_, err := h.linker.Link(ctx, sso.Identity{
						IDP:          "fake",
						Subject:      sub,
						Email:        "swarm@acme.test",
						EmailTrusted: true,
						Groups:       []string{"hugo-owners"},
					})
					errs <- err
				}()
			}
			close(start)

			successes := 0
			for range racers {
				err := <-errs
				switch {
				case err == nil:
					successes++
				case errors.Is(err, link.ErrBindRace), errors.Is(err, link.ErrUnknownUser):
					// Refused cleanly by CAS or post-commit subject check.
				default:
					t.Fatalf("unexpected concurrent login error: %v", err)
				}
			}
			if successes != 1 {
				t.Fatalf("concurrent swarm successes = %d, want exactly 1", successes)
			}
			if err := h.approvals.AuditChain().Verify(ctx, acme.ID); err != nil {
				t.Fatalf("AuditChain.Verify(acme swarm): %v", err)
			}
		})
	})
}

// TestAC4_KitScenariosOverSQLAndTransactions verifies AC-4 and the remaining
// ssokit DATABASE.md / AUTH-TENANCY.md §4 scenarios over SQL:
//   - unverified e-mail never matches;
//   - non-SSO and other-IdP accounts never match by e-mail;
//   - inactive accounts return ErrNoActiveAccount;
//   - group sync touches only `granted_by = sso:<idp>`, preserves manual and
//     other-IdP grants, invokes OnGrantsChanged atomically, and is idempotent;
//   - case-insensitive e-mail & multi-account linking for the chooser;
//   - transaction rollback on failure;
//   - compatibility with ssokit's default 32-char hex NewID on char(26) PKs;
//   - WireApp repository registration.
func TestAC4_KitScenariosOverSQLAndTransactions(t *testing.T) {
	forEachSQLBackend(t, func(t *testing.T, h *testHarness) {
		ctx := context.Background()

		t.Run("unverified_email_never_matches", func(t *testing.T) {
			acme := seedAccount(t, h.core, "acme-unv-"+corestore.NewULID()[:6], "Acme Unverified")
			u := seedUser(t, h.core, "unverified@acme.test", "sso", "active", "", "")
			seedMembership(t, h.core, acme.ID, u.ID)

			_, err := h.linker.Link(ctx, sso.Identity{
				IDP:          "fake",
				Subject:      "sub-unverified",
				Email:        "unverified@acme.test",
				EmailTrusted: false,
			})
			if !errors.Is(err, link.ErrUnknownUser) {
				t.Fatalf("unverified email err = %v, want ErrUnknownUser", err)
			}
			reloaded, err := h.core.Users().Get(ctx, u.ID)
			if err != nil {
				t.Fatalf("reload user: %v", err)
			}
			if reloaded.IDPSubject != nil && *reloaded.IDPSubject != "" {
				t.Fatalf("unverified login bound subject %q", *reloaded.IDPSubject)
			}
		})

		t.Run("non_sso_and_other_idp_never_matched_by_email", func(t *testing.T) {
			acme := seedAccount(t, h.core, "acme-idp-"+corestore.NewULID()[:6], "Acme IDP")
			uLocal := seedUser(t, h.core, "local@acme.test", "standard", "active", "", "")
			seedMembership(t, h.core, acme.ID, uLocal.ID)

			uEntra := seedUser(t, h.core, "entra@acme.test", "sso", "active", "entra", "")
			seedMembership(t, h.core, acme.ID, uEntra.ID)

			if _, err := h.linker.Link(ctx, sso.Identity{
				IDP: "fake", Subject: "sub-local", Email: "local@acme.test", EmailTrusted: true,
			}); !errors.Is(err, link.ErrUnknownUser) {
				t.Fatalf("non-SSO account matched: err = %v", err)
			}

			if _, err := h.linker.Link(ctx, sso.Identity{
				IDP: "fake", Subject: "sub-entra", Email: "entra@acme.test", EmailTrusted: true,
			}); !errors.Is(err, link.ErrUnknownUser) {
				t.Fatalf("other-IdP account matched: err = %v", err)
			}
		})

		t.Run("inactive_account_returns_err_no_active_account", func(t *testing.T) {
			acme := seedAccount(t, h.core, "acme-inact-"+corestore.NewULID()[:6], "Acme Inactive")
			u := seedUser(t, h.core, "disabled@acme.test", "sso", "disabled", "", "")
			seedMembership(t, h.core, acme.ID, u.ID)

			if _, err := h.linker.Link(ctx, sso.Identity{
				IDP: "fake", Subject: "sub-disabled", Email: "disabled@acme.test", EmailTrusted: true,
			}); !errors.Is(err, link.ErrNoActiveAccount) {
				t.Fatalf("inactive user err = %v, want link.ErrNoActiveAccount", err)
			}
		})

		t.Run("group_sync_touches_only_sso_idp_grants_and_is_idempotent", func(t *testing.T) {
			var hookAdded, hookRemoved []corestore.Grant
			hookCalled := 0
			var hookHarness *testHarness
			if h.name == "sqlite" {
				hookHarness = newSQLiteHarness(t, func(_ context.Context, _ *gorm.DB, _, _ string, added, removed []corestore.Grant) error {
					hookCalled++
					hookAdded = append(hookAdded, added...)
					hookRemoved = append(hookRemoved, removed...)
					return nil
				})
			} else {
				hookHarness = h
			}

			acme := seedAccount(t, hookHarness.core, "acme-sync-"+corestore.NewULID()[:6], "Acme Sync")
			u := seedUser(t, hookHarness.core, "sync@acme.test", "sso", "active", "", "")
			m := seedMembership(t, hookHarness.core, acme.ID, u.ID)

			manualGrant := seedGrant(t, hookHarness.core, acme.ID, u.ID, "viewer", directory.ScopeTypeAccount, acme.ID, "manual")
			oktaGrant := seedGrant(t, hookHarness.core, acme.ID, u.ID, "approver", directory.ScopeTypeAccount, acme.ID, "sso:okta")
			staleFakeGrant := seedGrant(t, hookHarness.core, acme.ID, u.ID, "member", directory.ScopeTypeAccount, acme.ID, "sso:fake")

			seedMapping(t, hookHarness.core, acme.ID, "fake", "hugo-owners", "owner", directory.ScopeTypeAccount, acme.ID)

			id := sso.Identity{
				IDP:          "fake",
				Subject:      "sub-sync",
				Email:        "SYNC@ACME.TEST",
				EmailTrusted: true,
				Groups:       []string{"hugo-owners"},
			}
			got, err := hookHarness.linker.Link(ctx, id)
			if err != nil {
				t.Fatalf("first Link: %v", err)
			}
			if len(got) != 1 || got[0].ID != m.ID || got[0].Subject != "sub-sync" {
				t.Fatalf("unexpected linked account: %+v", got)
			}

			host, ok := got[0].Host.(directory.AccountHost)
			if !ok || host.UserID != u.ID || host.AccountID != acme.ID || host.MembershipID != m.ID {
				t.Fatalf("unexpected AccountHost: %#v", got[0].Host)
			}

			if at, stamped := hookHarness.dir.LastLogin(m.ID); !stamped || !at.Equal(hookHarness.clock.Now()) {
				t.Fatalf("LastLogin = (%v, %v), want (%v, true)", at, stamped, hookHarness.clock.Now())
			}

			// Verify grants: manual & sso:okta preserved, stale sso:fake removed, owner sso:fake added.
			var ids, roles []string
			for _, g := range got[0].Grants {
				ids = append(ids, g.ID)
				roles = append(roles, g.Role)
			}
			if !slices.Contains(ids, manualGrant.ID) || !slices.Contains(ids, oktaGrant.ID) {
				t.Fatalf("non-sso:fake grants were modified: %+v", got[0].Grants)
			}
			if slices.Contains(ids, staleFakeGrant.ID) {
				t.Fatalf("stale sso:fake grant was not revoked: %+v", got[0].Grants)
			}
			if !slices.Contains(roles, "owner") || len(got[0].Grants) != 3 {
				t.Fatalf("grants = %+v, want [viewer(manual), approver(sso:okta), owner(sso:fake)]", got[0].Grants)
			}

			if h.name == "sqlite" {
				if hookCalled != 1 || len(hookAdded) != 1 || hookAdded[0].Role != "owner" || len(hookRemoved) != 1 || hookRemoved[0].ID != staleFakeGrant.ID {
					t.Fatalf("OnGrantsChanged hook mismatch: called=%d added=%+v removed=%+v", hookCalled, hookAdded, hookRemoved)
				}
			}

			var auditsBefore []approvals.AuditEvent
			if err := hookHarness.core.DB().Where("account_id = ?", acme.ID).Order("id ASC").Find(&auditsBefore).Error; err != nil {
				t.Fatalf("query audits: %v", err)
			}
			actions := make([]string, 0, len(auditsBefore))
			for _, a := range auditsBefore {
				actions = append(actions, a.Action)
			}
			wantActions := []string{link.ActionBound, link.ActionGranted, link.ActionRevoked}
			if !slices.Equal(actions, wantActions) {
				t.Fatalf("audit actions = %v, want %v", actions, wantActions)
			}

			// Second unchanged login must be idempotent and write zero new audit rows.
			again, err := hookHarness.linker.Link(ctx, id)
			if err != nil || len(again) != 1 || len(again[0].Grants) != 3 {
				t.Fatalf("second Link = (%+v, %v), want identical 3 grants", again, err)
			}
			var auditsAfter []approvals.AuditEvent
			if err := hookHarness.core.DB().Where("account_id = ?", acme.ID).Order("id ASC").Find(&auditsAfter).Error; err != nil {
				t.Fatalf("query audits after second login: %v", err)
			}
			if len(auditsAfter) != len(auditsBefore) {
				t.Fatalf("idempotent second login wrote %d extra audit rows", len(auditsAfter)-len(auditsBefore))
			}

			// Direct ApplySync guard: attempting to remove manual grant or re-add duplicate grant is ignored.
			err = hookHarness.dir.ApplySync(ctx, link.SyncPlan{
				UserID: m.ID,
				IDP:    "fake",
				Add: []link.Grant{{
					ID:        corestore.NewULID(),
					Role:      "owner",
					ScopeType: directory.ScopeTypeAccount,
					ScopeID:   acme.ID,
					GrantedBy: "sso:fake",
					GrantedAt: hookHarness.clock.Now(),
				}},
				Remove: []link.Grant{{
					ID:        manualGrant.ID,
					Role:      manualGrant.Role,
					ScopeType: manualGrant.ScopeType,
					ScopeID:   manualGrant.ScopeID,
					GrantedBy: manualGrant.GrantedBy,
				}},
				Events: []link.Event{
					{
						Org:    acme.ID,
						UserID: m.ID,
						Action: link.ActionGranted,
						Actor:  m.ID,
						At:     hookHarness.clock.Now(),
						After:  map[string]string{"role": "owner", "scope_type": directory.ScopeTypeAccount, "scope_id": acme.ID, "granted_by": "sso:fake"},
					},
					{
						Org:    acme.ID,
						UserID: m.ID,
						Action: link.ActionRevoked,
						Actor:  m.ID,
						At:     hookHarness.clock.Now(),
						Before: map[string]string{"role": "viewer", "scope_type": directory.ScopeTypeAccount, "scope_id": acme.ID, "granted_by": "manual"},
					},
				},
			})
			if err != nil {
				t.Fatalf("ApplySync guard: %v", err)
			}
			fresh, err := hookHarness.dir.Account(ctx, m.ID)
			if err != nil {
				t.Fatalf("Account after ApplySync guard: %v", err)
			}
			if len(fresh.Grants) != 3 {
				t.Fatalf("grants after ApplySync guard = %+v, want 3 unchanged grants", fresh.Grants)
			}
			if err := hookHarness.approvals.AuditChain().Verify(ctx, acme.ID); err != nil {
				t.Fatalf("AuditChain.Verify(acme): %v", err)
			}
		})

		t.Run("multi_account_first_and_second_login_for_chooser", func(t *testing.T) {
			acme := seedAccount(t, h.core, "acme-multi-"+corestore.NewULID()[:6], "Acme Multi")
			globex := seedAccount(t, h.core, "globex-multi-"+corestore.NewULID()[:6], "Globex Multi")

			u := seedUser(t, h.core, "multi@acme.test", "sso", "active", "", "")
			seedMembership(t, h.core, acme.ID, u.ID)
			seedMembership(t, h.core, globex.ID, u.ID)

			seedMapping(t, h.core, acme.ID, "fake", "hugo-owners", "owner", directory.ScopeTypeAccount, acme.ID)
			seedMapping(t, h.core, globex.ID, "fake", "hugo-members", "member", directory.ScopeTypeAccount, globex.ID)

			id := sso.Identity{
				IDP:          "fake",
				Subject:      "sub-multi",
				Email:        "Multi@Acme.Test",
				EmailTrusted: true,
				Groups:       []string{"hugo-owners", "hugo-members"},
			}

			linked, err := h.linker.Link(ctx, id)
			if err != nil {
				t.Fatalf("first multi-account Link: %v", err)
			}
			if len(linked) != 2 {
				t.Fatalf("linked count = %d, want 2: %+v", len(linked), linked)
			}
			orgs := []string{linked[0].Org, linked[1].Org}
			wantOrgs := []string{acme.ID, globex.ID}
			slices.Sort(orgs)
			slices.Sort(wantOrgs)
			if !slices.Equal(orgs, wantOrgs) {
				t.Fatalf("linked orgs = %v, want %v", orgs, wantOrgs)
			}
			for _, acct := range linked {
				if len(acct.Grants) != 1 {
					t.Fatalf("org %s grants = %+v, want 1", acct.Org, acct.Grants)
				}
				if acct.Org == acme.ID && acct.Grants[0].Role != "owner" {
					t.Fatalf("acme grant role = %q, want owner", acct.Grants[0].Role)
				}
				if acct.Org == globex.ID && acct.Grants[0].Role != "member" {
					t.Fatalf("globex grant role = %q, want member", acct.Grants[0].Role)
				}
			}

			// Second login must return the same 2 accounts with zero extra binds.
			again, err := h.linker.Link(ctx, id)
			if err != nil || len(again) != 2 {
				t.Fatalf("second multi-account Link = (%+v, %v), want 2 accounts", again, err)
			}

			if err := h.approvals.AuditChain().Verify(ctx, acme.ID); err != nil {
				t.Fatalf("AuditChain.Verify(acme multi): %v", err)
			}
			if err := h.approvals.AuditChain().Verify(ctx, globex.ID); err != nil {
				t.Fatalf("AuditChain.Verify(globex multi): %v", err)
			}
		})

		t.Run("default_32char_ssokit_newid_compatible_with_char26_pks", func(t *testing.T) {
			acme := seedAccount(t, h.core, "acme-hexid-"+corestore.NewULID()[:6], "Acme HexID")
			u := seedUser(t, h.core, "hexid@acme.test", "sso", "active", "", "")
			seedMembership(t, h.core, acme.ID, u.ID)
			seedMapping(t, h.core, acme.ID, "fake", "hugo-owners", "owner", directory.ScopeTypeAccount, acme.ID)

			// Intentionally leave NewID nil so ssokit mints 32-char hex IDs.
			defaultIDLinker, err := link.New(link.Config{
				Directory: h.dir,
				Policy:    h.policy.PolicyFunc(),
				Now:       h.clock.Now,
			})
			if err != nil {
				t.Fatalf("link.New(default NewID): %v", err)
			}
			linked, err := defaultIDLinker.Link(ctx, sso.Identity{
				IDP:          "fake",
				Subject:      "sub-hexid",
				Email:        "hexid@acme.test",
				EmailTrusted: true,
				Groups:       []string{"hugo-owners"},
			})
			if err != nil {
				t.Fatalf("Link with default 32-char NewID: %v", err)
			}
			if len(linked) != 1 || len(linked[0].Grants) != 1 || len(linked[0].Grants[0].ID) != 26 {
				t.Fatalf("expected 26-char ULID grant ID, got %+v", linked)
			}
			if err := h.approvals.AuditChain().Verify(ctx, acme.ID); err != nil {
				t.Fatalf("AuditChain.Verify(acme hexid): %v", err)
			}
		})

		t.Run("apply_sync_rollback_is_atomic", func(t *testing.T) {
			if h.name != "sqlite" {
				return
			}
			boom := errors.New("simulated hook failure")
			rb := newSQLiteHarness(t, func(_ context.Context, _ *gorm.DB, _, _ string, _, _ []corestore.Grant) error {
				return boom
			})
			acme := seedAccount(t, rb.core, "acme-rb", "Acme Rollback")
			u := seedUser(t, rb.core, "rb@acme.test", "sso", "active", "fake", "sub-rb")
			m := seedMembership(t, rb.core, acme.ID, u.ID)
			seedMapping(t, rb.core, acme.ID, "fake", "hugo-owners", "owner", directory.ScopeTypeAccount, acme.ID)

			_, err := rb.linker.Link(ctx, sso.Identity{
				IDP:          "fake",
				Subject:      "sub-rb",
				Email:        "rb@acme.test",
				EmailTrusted: true,
				Groups:       []string{"hugo-owners"},
			})
			if !errors.Is(err, boom) {
				t.Fatalf("expected rollback error %v, got %v", boom, err)
			}

			acct, err := rb.dir.Account(ctx, m.ID)
			if err != nil {
				t.Fatalf("Account after rollback: %v", err)
			}
			if len(acct.Grants) != 0 {
				t.Fatalf("grants were not rolled back: %+v", acct.Grants)
			}
			if rows := listAllAuditRows(t, rb.core.DB()); len(rows) != 0 {
				t.Fatalf("audit rows were not rolled back: %+v", rows)
			}
		})

		t.Run("wire_app_registers_directory_and_scope_policy", func(t *testing.T) {
			a := &app.App{
				Config: app.Config{Role: app.RoleAPI},
				Repos:  app.NewRepos(),
				Clock:  h.clock,
				Logger: slog.New(slog.DiscardHandler),
			}
			a.Repos.Register("core.store", h.core)

			directory.WireApp(a)

			rawDir, ok := a.Repos.Lookup("auth.directory")
			if !ok {
				t.Fatal("auth.directory not registered by WireApp")
			}
			if _, ok := rawDir.(*directory.Directory); !ok {
				t.Fatalf("auth.directory has type %T, want *directory.Directory", rawDir)
			}

			rawPol, ok := a.Repos.Lookup("auth.scope_policy")
			if !ok {
				t.Fatal("auth.scope_policy not registered by WireApp")
			}
			if _, ok := rawPol.(*directory.ScopePolicyChecker); !ok {
				t.Fatalf("auth.scope_policy has type %T, want *directory.ScopePolicyChecker", rawPol)
			}
		})

		t.Run("end_to_end_kit_recorded_tokens_over_sql_directory", func(t *testing.T) {
			var eh *testHarness
			if h.name == "sqlite" {
				eh = newSQLiteHarness(t, nil)
			} else if baseDSN, ok := availablePostgresDSN(t); ok {
				eh = newPostgresHarness(t, baseDSN, nil)
			} else {
				eh = h
			}

			root := repoRoot(t)
			meta := loadRecordedTokenMetadata(t, root)
			jwksSrv := newRecordedJWKSServer(t, root, meta.JWKSFile)

			acme := seedAccount(t, eh.core, "acme-kit", "Acme Kit")
			globex := seedAccount(t, eh.core, "globex-kit", "Globex Kit")

			uOwner := seedUser(t, eh.core, "owner@acme.test", "sso", "active", "", "")
			seedMembership(t, eh.core, acme.ID, uOwner.ID)

			uUnverified := seedUser(t, eh.core, "unverified@acme.test", "sso", "active", "", "")
			seedMembership(t, eh.core, acme.ID, uUnverified.ID)

			uNoGroups := seedUser(t, eh.core, "nogroups@acme.test", "sso", "active", "", "")
			seedMembership(t, eh.core, acme.ID, uNoGroups.ID)

			uMulti := seedUser(t, eh.core, "multi@acme.test", "sso", "active", "", "")
			seedMembership(t, eh.core, acme.ID, uMulti.ID)
			seedMembership(t, eh.core, globex.ID, uMulti.ID)

			seedMapping(t, eh.core, acme.ID, "fake", "hugo-owners", "owner", directory.ScopeTypeAccount, acme.ID)
			seedMapping(t, eh.core, globex.ID, "fake", "hugo-members", "member", directory.ScopeTypeAccount, globex.ID)
			seedMapping(t, eh.core, acme.ID, "fake", "hugo-owners", "operator", "platform", "*")

			issuersJSON := fmt.Sprintf(
				`{"fake":{"issuer":%q,"audience":%q,"groups_claim":"groups","jwks_uri":%q}}`,
				meta.Issuer, meta.Audience, jwksSrv.URL,
			)
			k, err := kit.New(kit.Config{
				StaticIssuersJSON: issuersJSON,
				HTTPClient:        jwksSrv.Client(),
				Directory:         eh.dir,
				Policy:            eh.policy.PolicyFunc(),
				Now:               eh.clock.Now,
			})
			if err != nil {
				t.Fatalf("kit.New: %v", err)
			}

			// 1. good.jwt binds owner@acme.test and grants only owner (platform operator rejected).
			_, accts, err := k.ValidateAndLink(ctx, "fake", readRecordedToken(t, root, "good.jwt"), meta.Nonce)
			if err != nil {
				t.Fatalf("ValidateAndLink(good.jwt): %v", err)
			}
			if len(accts) != 1 || len(accts[0].Grants) != 1 || accts[0].Grants[0].Role != "owner" {
				t.Fatalf("good.jwt linked = %+v, want 1 account with 1 owner grant", accts)
			}

			// 2. unverified_email.jwt is refused with ErrUnknownUser and 401.
			if _, _, err := k.ValidateAndLink(ctx, "fake", readRecordedToken(t, root, "unverified_email.jwt"), meta.Nonce); !errors.Is(err, link.ErrUnknownUser) {
				t.Fatalf("unverified_email.jwt err = %v, want ErrUnknownUser", err)
			}

			// 3. unknown_user.jwt is refused with ErrUnknownUser and audited without email.
			if _, _, err := k.ValidateAndLink(ctx, "fake", readRecordedToken(t, root, "unknown_user.jwt"), meta.Nonce); !errors.Is(err, link.ErrUnknownUser) {
				t.Fatalf("unknown_user.jwt err = %v, want ErrUnknownUser", err)
			}

			// 4. multi_account.jwt links both acme and globex for the chooser.
			_, multiAccts, err := k.ValidateAndLink(ctx, "fake", readRecordedToken(t, root, "multi_account.jwt"), meta.Nonce)
			if err != nil || len(multiAccts) != 2 {
				t.Fatalf("multi_account.jwt = (%+v, %v), want 2 accounts", multiAccts, err)
			}

			// 5. no_groups.jwt links with zero grants.
			_, noGroupAccts, err := k.ValidateAndLink(ctx, "fake", readRecordedToken(t, root, "no_groups.jwt"), meta.Nonce)
			if err != nil || len(noGroupAccts) != 1 || len(noGroupAccts[0].Grants) != 0 {
				t.Fatalf("no_groups.jwt = (%+v, %v), want 1 account with 0 grants", noGroupAccts, err)
			}

			for _, acctID := range []string{acme.ID, globex.ID, "*"} {
				if err := eh.approvals.AuditChain().Verify(ctx, acctID); err != nil {
					t.Fatalf("AuditChain.Verify(%s): %v", acctID, err)
				}
			}
		})

		t.Run("scope_policy_csv_and_directory_edge_errors", func(t *testing.T) {
			if _, err := directory.NewScopePolicyFromCSV(strings.NewReader("p, role:operator, *, platform, admin, allow\n")); !errors.Is(err, directory.ErrEmptyPolicyRoles) {
				t.Fatalf("platform-only CSV err = %v, want ErrEmptyPolicyRoles", err)
			}
			custom, err := directory.NewScopePolicyFromCSV(strings.NewReader("p, role:member, *, bot, read, allow\n"))
			if err != nil {
				t.Fatalf("NewScopePolicyFromCSV(member): %v", err)
			}
			if !slices.Equal(custom.AllowedRoles(), []string{"member"}) {
				t.Fatalf("custom AllowedRoles = %v, want [member]", custom.AllowedRoles())
			}

			if _, err := h.dir.AccountBySubject(ctx, "", "sub"); !errors.Is(err, link.ErrNotFound) {
				t.Fatalf("AccountBySubject empty idp err = %v, want ErrNotFound", err)
			}
			if _, err := h.dir.Account(ctx, "01J0000000000000000MISSING"); !errors.Is(err, link.ErrNotFound) {
				t.Fatalf("Account missing err = %v, want ErrNotFound", err)
			}
			if err := h.dir.TouchLogin(ctx, "01J0000000000000000MISSING", h.clock.Now()); !errors.Is(err, link.ErrNotFound) {
				t.Fatalf("TouchLogin missing err = %v, want ErrNotFound", err)
			}
			if err := h.dir.ApplySync(ctx, link.SyncPlan{UserID: "01J0000000000000000MISSING", IDP: "fake"}); !errors.Is(err, link.ErrNotFound) {
				t.Fatalf("ApplySync missing err = %v, want ErrNotFound", err)
			}
			if _, err := directory.New(directory.Config{}); !errors.Is(err, ports.ErrInvalidInput) {
				t.Fatalf("New(empty) err = %v, want ErrInvalidInput", err)
			}
		})
	})
}

type recordedTokenMetadata struct {
	Issuer   string `json:"issuer"`
	Audience string `json:"audience"`
	Nonce    string `json:"nonce"`
	JWKSFile string `json:"jwks_file"`
}

func repoRoot(t *testing.T) string {
	t.Helper()
	_, file, _, ok := runtime.Caller(0)
	if !ok {
		t.Fatal("runtime.Caller failed")
	}
	return filepath.Clean(filepath.Join(filepath.Dir(file), "..", "..", ".."))
}

func loadRecordedTokenMetadata(t *testing.T, root string) recordedTokenMetadata {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join(root, "fixtures", "data", "idp", "tokens", "metadata.json"))
	if err != nil {
		t.Fatalf("read metadata.json: %v", err)
	}
	var m recordedTokenMetadata
	if err := json.Unmarshal(raw, &m); err != nil {
		t.Fatalf("unmarshal metadata.json: %v", err)
	}
	return m
}

func readRecordedToken(t *testing.T, root, name string) string {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join(root, "fixtures", "data", "idp", "tokens", name))
	if err != nil {
		t.Fatalf("read token %s: %v", name, err)
	}
	return strings.TrimSpace(string(raw))
}

func newRecordedJWKSServer(t *testing.T, root, jwksFile string) *httptest.Server {
	t.Helper()
	jwksPath := filepath.Join(root, "fixtures", "data", "idp", "tokens", jwksFile)
	body, err := os.ReadFile(jwksPath)
	if err != nil {
		t.Fatalf("read jwks %s: %v", jwksPath, err)
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write(body)
	}))
	t.Cleanup(srv.Close)
	return srv
}
