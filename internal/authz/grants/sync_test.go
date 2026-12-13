package grants_test

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"log/slog"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	_ "github.com/jackc/pgx/v5/stdlib"
	"github.com/ttec-digital-humanify/ssokit"
	"github.com/ttec-digital-humanify/ssokit/link"
	"gorm.io/gorm"

	"github.com/hugo-ai/hugo/internal/auth/directory"
	"github.com/hugo-ai/hugo/internal/authz/enforcer"
	"github.com/hugo-ai/hugo/internal/authz/grants"
	authzload "github.com/hugo-ai/hugo/internal/authz/load"
	corestore "github.com/hugo-ai/hugo/internal/store/core"
	"github.com/hugo-ai/hugo/internal/store/migrate"
	"github.com/hugo-ai/hugo/pkg/ports"
)

type fixedClock struct {
	t time.Time
}

func (c fixedClock) Now() time.Time                         { return c.t }
func (c fixedClock) After(d time.Duration) <-chan time.Time { return time.After(d) }

type lockedBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (b *lockedBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.Write(p)
}

func (b *lockedBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.String()
}

type syncTestEnv struct {
	name          string
	core          *corestore.Store
	enforcerA     *enforcer.Enforcer
	enforcerB     *enforcer.Enforcer
	hub           *enforcer.MemoryWatcherHub
	syncer        *grants.Syncer
	dir           *directory.Directory
	linker        *link.Linker
	logs          *lockedBuffer
	clock         fixedClock
	notifyCount   *atomic.Int64
	notifyChannel string
	isPostgres    bool
}

func forEachBackend(t *testing.T, fn func(t *testing.T, env *syncTestEnv)) {
	t.Helper()

	t.Run("sqlite", func(t *testing.T) {
		env := newSQLiteEnv(t)
		fn(t, env)
	})

	if baseDSN, ok := availablePostgresDSN(t); ok {
		t.Run("postgres", func(t *testing.T) {
			env := newPostgresEnv(t, baseDSN)
			fn(t, env)
		})
	}
}

func newSQLiteEnv(t *testing.T) *syncTestEnv {
	t.Helper()
	ctx := context.Background()
	dbFile := filepath.Join(t.TempDir(), "auth-grant-sync.db")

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
	store, err := corestore.Open(ctx, corestore.Config{
		Dialect: corestore.DialectSQLite,
		DSN:     dbFile,
		Clock:   clk,
	})
	if err != nil {
		t.Fatalf("corestore.Open(sqlite): %v", err)
	}
	t.Cleanup(func() { _ = store.Close() })

	if err := corestore.MigrateSQLite(ctx, store.SQLDB()); err != nil {
		t.Fatalf("corestore.MigrateSQLite: %v", err)
	}

	return buildTestEnv(t, "sqlite", store, clk, "", false)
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

func newPostgresEnv(t *testing.T, baseDSN string) *syncTestEnv {
	t.Helper()
	ctx := context.Background()

	schemaName := "grants_test_" + strings.ToLower(corestore.NewULID())
	adminDB, err := sql.Open("pgx", baseDSN)
	if err != nil {
		t.Fatalf("open postgres admin db: %v", err)
	}
	if _, err := adminDB.ExecContext(ctx, fmt.Sprintf(`CREATE SCHEMA "%s"`, schemaName)); err != nil {
		_ = adminDB.Close()
		t.Fatalf("create postgres schema %s: %v", schemaName, err)
	}
	t.Cleanup(func() {
		_, _ = adminDB.ExecContext(context.Background(), fmt.Sprintf(`DROP SCHEMA IF EXISTS "%s" CASCADE`, schemaName))
		_ = adminDB.Close()
	})

	sep := "?"
	if strings.Contains(baseDSN, "?") {
		sep = "&"
	}
	schemaDSN := baseDSN + sep + "search_path=" + schemaName

	clk := fixedClock{t: time.Date(2026, 6, 15, 12, 0, 0, 0, time.UTC)}
	store, err := corestore.Open(ctx, corestore.Config{
		Dialect: corestore.DialectPostgres,
		DSN:     schemaDSN,
		Clock:   clk,
	})
	if err != nil {
		t.Fatalf("corestore.Open(postgres): %v", err)
	}
	t.Cleanup(func() { _ = store.Close() })

	if err := store.Migrate(ctx); err != nil {
		t.Fatalf("store.Migrate(postgres): %v", err)
	}

	return buildTestEnv(t, "postgres", store, clk, schemaDSN, true)
}

func buildTestEnv(t *testing.T, name string, store *corestore.Store, clk fixedClock, pgDSN string, isPG bool) *syncTestEnv {
	t.Helper()
	ctx := context.Background()

	if _, err := authzload.LoadDefaultGORM(ctx, store.DB()); err != nil {
		t.Fatalf("authzload.LoadDefaultGORM: %v", err)
	}

	var logBuf lockedBuffer
	logger := slog.New(slog.NewJSONHandler(&logBuf, &slog.HandlerOptions{Level: slog.LevelDebug}))

	var (
		enfA    *enforcer.Enforcer
		enfB    *enforcer.Enforcer
		hub     *enforcer.MemoryWatcherHub
		channel = grants.DefaultNotifyChannel
		err     error
	)

	if isPG {
		channel = "hugo_casbin_" + strings.ToLower(corestore.NewULID()[:12])
		wA, wErr := enforcer.NewPostgresWatcher(enforcer.PostgresWatcherConfig{
			DSN:     pgDSN,
			Channel: channel,
			DB:      store.DB(),
			Logger:  logger,
		})
		if wErr != nil {
			t.Fatalf("NewPostgresWatcher A: %v", wErr)
		}
		wB, wErr := enforcer.NewPostgresWatcher(enforcer.PostgresWatcherConfig{
			DSN:     pgDSN,
			Channel: channel,
			DB:      store.DB(),
			Logger:  logger,
		})
		if wErr != nil {
			t.Fatalf("NewPostgresWatcher B: %v", wErr)
		}
		enfA, err = enforcer.New(enforcer.Config{DB: store.DB(), Watcher: wA, Logger: logger, Clock: clk})
		if err != nil {
			t.Fatalf("enforcer.New A: %v", err)
		}
		enfB, err = enforcer.New(enforcer.Config{DB: store.DB(), Watcher: wB, Logger: logger, Clock: clk})
		if err != nil {
			t.Fatalf("enforcer.New B: %v", err)
		}
		if err := enfA.StartWatcher(ctx); err != nil {
			t.Fatalf("enfA.StartWatcher: %v", err)
		}
		if err := enfB.StartWatcher(ctx); err != nil {
			t.Fatalf("enfB.StartWatcher: %v", err)
		}
	} else {
		hub = enforcer.NewMemoryWatcherHub()
		enfA, err = enforcer.New(enforcer.Config{DB: store.DB(), Watcher: hub.NewWatcher(), Logger: logger, Clock: clk})
		if err != nil {
			t.Fatalf("enforcer.New A: %v", err)
		}
		enfB, err = enforcer.New(enforcer.Config{DB: store.DB(), Watcher: hub.NewWatcher(), Logger: logger, Clock: clk})
		if err != nil {
			t.Fatalf("enforcer.New B: %v", err)
		}
	}
	t.Cleanup(func() {
		_ = enfA.Close(context.Background())
		_ = enfB.Close(context.Background())
	})

	notifyCount := &atomic.Int64{}
	syncer, err := grants.New(grants.Config{
		DB:            store.DB(),
		Enforcer:      enfA,
		NotifyChannel: channel,
		NotifyTimeout: 3 * time.Second,
		OnNotify: func(_ context.Context) error {
			notifyCount.Add(1)
			return nil
		},
		Logger: logger,
		Clock:  clk,
	})
	if err != nil {
		t.Fatalf("grants.New: %v", err)
	}

	dir, err := directory.New(directory.Config{
		Store:           store,
		Clock:           clk,
		Logger:          logger,
		OnGrantsChanged: syncer.OnGrantsChanged,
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

	return &syncTestEnv{
		name:          name,
		core:          store,
		enforcerA:     enfA,
		enforcerB:     enfB,
		hub:           hub,
		syncer:        syncer,
		dir:           dir,
		linker:        linker,
		logs:          &logBuf,
		clock:         clk,
		notifyCount:   notifyCount,
		notifyChannel: channel,
		isPostgres:    isPG,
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

func seedUser(t *testing.T, s *corestore.Store, email, idp, sub string) corestore.User {
	t.Helper()
	name := "Test User"
	u := corestore.User{
		ID:          corestore.NewULID(),
		Email:       email,
		DisplayName: &name,
		AuthType:    "sso",
		Status:      "active",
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
	if err := s.Memberships().Put(ports.WithAccount(context.Background(), accountID), m); err != nil {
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
	if err := s.SSOGroupMappings().Put(ports.WithAccount(context.Background(), accountID), m); err != nil {
		t.Fatalf("seed sso_group_mapping: %v", err)
	}
	return m
}

func listGroupingRules(t *testing.T, db *gorm.DB) []grants.Rule {
	t.Helper()
	var rows []corestore.CasbinRule
	if err := db.Table((corestore.CasbinRule{}).TableName()).Where("ptype = ?", "g").Order("id ASC").Find(&rows).Error; err != nil {
		t.Fatalf("query casbin_rule g rows: %v", err)
	}
	out := make([]grants.Rule, 0, len(rows))
	for _, r := range rows {
		var v0, v1, v2 string
		if r.V0 != nil {
			v0 = strings.TrimSpace(*r.V0)
		}
		if r.V1 != nil {
			v1 = strings.TrimSpace(*r.V1)
		}
		if r.V2 != nil {
			v2 = strings.TrimSpace(*r.V2)
		}
		out = append(out, grants.Rule{Subject: v0, Role: v1, Domain: v2})
	}
	return out
}

func countPolicyRows(t *testing.T, db *gorm.DB) int64 {
	t.Helper()
	var n int64
	if err := db.Table((corestore.CasbinRule{}).TableName()).Where("ptype = ?", "p").Count(&n).Error; err != nil {
		t.Fatalf("count casbin_rule p rows: %v", err)
	}
	return n
}

func listGrants(t *testing.T, db *gorm.DB) []corestore.Grant {
	t.Helper()
	var rows []corestore.Grant
	if err := db.Table((corestore.Grant{}).TableName()).Order("id ASC").Find(&rows).Error; err != nil {
		t.Fatalf("query grants: %v", err)
	}
	return rows
}

func waitForEnforce(t *testing.T, enf *enforcer.Enforcer, sub, dom, obj, act string, want bool) {
	t.Helper()
	deadline := time.Now().Add(2 * time.Second)
	for {
		got, err := enf.Enforce(context.Background(), sub, dom, obj, act)
		if err != nil {
			t.Fatalf("Enforce(%s, %s, %s, %s): %v", sub, dom, obj, act, err)
		}
		if got == want {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("Enforce(%s, %s, %s, %s) = %v, want %v (timed out waiting for reload)", sub, dom, obj, act, got, want)
		}
		time.Sleep(15 * time.Millisecond)
	}
}

// TestAC1_GrantInsertRollbackLeavesZeroGroupingRow verifies AC-1:
// Given a grant insert rolls back, when the transaction ends, then no `g` row
// exists (across explicit rollback, gorm Transaction error rollback, nested
// savepoint rollback, revoke rollback, and backfill tx rollback).
func TestAC1_GrantInsertRollbackLeavesZeroGroupingRow(t *testing.T) {
	forEachBackend(t, func(t *testing.T, env *syncTestEnv) {
		ctx := context.Background()
		acme := seedAccount(t, env.core, "acme-"+strings.ToLower(corestore.NewULID()[:8]), "Acme Robotics")
		alice := seedUser(t, env.core, "alice-"+strings.ToLower(corestore.NewULID()[:8])+"@acme.test", "fake", "sub-alice-"+corestore.NewULID()[:8])
		seedMembership(t, env.core, acme.ID, alice.ID)

		initialPCount := countPolicyRows(t, env.core.DB())
		if initialPCount == 0 {
			t.Fatal("expected policy.csv p rows to be loaded")
		}

		t.Run("explicit_begin_rollback", func(t *testing.T) {
			tx := env.core.DB().WithContext(ctx).Begin()
			if tx.Error != nil {
				t.Fatalf("Begin: %v", tx.Error)
			}

			res, err := grants.Apply(tx, grants.Change{
				Action: grants.ActionGrant,
				Grant: corestore.Grant{
					AccountID: acme.ID,
					UserID:    alice.ID,
					Role:      "admin",
					ScopeType: grants.ScopeTypeAccount,
					ScopeID:   acme.ID,
					GrantedBy: grants.GrantedByManual,
				},
			})
			if err != nil {
				_ = tx.Rollback()
				t.Fatalf("grants.Apply: %v", err)
			}
			if !res.GrantWritten || res.RuleInserted != 1 {
				_ = tx.Rollback()
				t.Fatalf("unexpected ApplyResult inside tx: %+v", res)
			}

			// Verify both the grant row and the Casbin g row exist inside the open transaction.
			if got := listGroupingRules(t, tx); len(got) != 1 || got[0] != (grants.Rule{
				Subject: "user:" + alice.ID,
				Role:    "role:admin",
				Domain:  "acct:" + acme.ID,
			}) {
				_ = tx.Rollback()
				t.Fatalf("g rows inside tx = %+v, want 1 matching rule", got)
			}

			if err := tx.Rollback().Error; err != nil {
				t.Fatalf("Rollback: %v", err)
			}

			// After rollback: zero grants, zero g rows, p rows untouched, enforcer denies.
			if got := listGrants(t, env.core.DB()); len(got) != 0 {
				t.Fatalf("grants after rollback = %d, want 0", len(got))
			}
			if got := listGroupingRules(t, env.core.DB()); len(got) != 0 {
				t.Fatalf("casbin_rule g rows after rollback = %+v, want 0", got)
			}
			if gotP := countPolicyRows(t, env.core.DB()); gotP != initialPCount {
				t.Fatalf("p row count changed on rollback: got %d, want %d", gotP, initialPCount)
			}
			if err := env.enforcerA.ReloadPolicy(ctx); err != nil {
				t.Fatalf("ReloadPolicy: %v", err)
			}
			allowed, err := env.enforcerA.EnforceDomain(ctx, "user:"+alice.ID, acme.ID, "account", "admin")
			if err != nil {
				t.Fatalf("EnforceDomain: %v", err)
			}
			if allowed {
				t.Fatal("enforcer allowed rolled-back grant")
			}
		})

		t.Run("gorm_transaction_error_rollback_emits_no_notify", func(t *testing.T) {
			beforeNotify := env.notifyCount.Load()
			boom := errors.New("simulated downstream failure")

			err := env.core.DB().WithContext(ctx).Transaction(func(tx *gorm.DB) error {
				if _, applyErr := env.syncer.Apply(tx, grants.Change{
					Action: grants.ActionGrant,
					Grant: corestore.Grant{
						AccountID: acme.ID,
						UserID:    alice.ID,
						Role:      "owner",
						ScopeType: grants.ScopeTypeAccount,
						ScopeID:   acme.ID,
						GrantedBy: grants.GrantedByManual,
					},
				}); applyErr != nil {
					return applyErr
				}
				return boom
			})
			if !errors.Is(err, boom) {
				t.Fatalf("Transaction err = %v, want %v", err, boom)
			}
			if got := listGrants(t, env.core.DB()); len(got) != 0 {
				t.Fatalf("grants after tx error = %d, want 0", len(got))
			}
			if got := listGroupingRules(t, env.core.DB()); len(got) != 0 {
				t.Fatalf("g rows after tx error = %+v, want 0", got)
			}
			if env.notifyCount.Load() != beforeNotify {
				t.Fatalf("notify callback fired on rolled-back tx: got %d, want %d", env.notifyCount.Load(), beforeNotify)
			}
		})

		t.Run("savepoint_rollback_preserves_outer_grant_only", func(t *testing.T) {
			err := env.core.DB().WithContext(ctx).Transaction(func(tx *gorm.DB) error {
				if _, applyErr := env.syncer.Apply(tx, grants.Change{
					Action: grants.ActionGrant,
					Grant: corestore.Grant{
						AccountID: acme.ID,
						UserID:    alice.ID,
						Role:      "viewer",
						ScopeType: grants.ScopeTypeAccount,
						ScopeID:   acme.ID,
						GrantedBy: grants.GrantedByManual,
					},
				}); applyErr != nil {
					return applyErr
				}

				if spErr := tx.SavePoint("sp_grant_rollback").Error; spErr != nil {
					return spErr
				}
				if _, applyErr := env.syncer.Apply(tx, grants.Change{
					Action: grants.ActionGrant,
					Grant: corestore.Grant{
						AccountID: acme.ID,
						UserID:    alice.ID,
						Role:      "owner",
						ScopeType: grants.ScopeTypeAccount,
						ScopeID:   acme.ID,
						GrantedBy: grants.GrantedByManual,
					},
				}); applyErr != nil {
					return applyErr
				}
				return tx.RollbackTo("sp_grant_rollback").Error
			})
			if err != nil {
				t.Fatalf("savepoint transaction failed: %v", err)
			}

			gotRules := listGroupingRules(t, env.core.DB())
			wantRule := grants.Rule{Subject: "user:" + alice.ID, Role: "role:viewer", Domain: "acct:" + acme.ID}
			if len(gotRules) != 1 || gotRules[0] != wantRule {
				t.Fatalf("g rows after savepoint rollback = %+v, want [%+v]", gotRules, wantRule)
			}
		})

		t.Run("revoke_rollback_keeps_existing_grant_and_g_row", func(t *testing.T) {
			boom := errors.New("abort revoke")
			err := env.core.DB().WithContext(ctx).Transaction(func(tx *gorm.DB) error {
				res, applyErr := env.syncer.Apply(tx, grants.Change{
					Delete: true,
					Grant: corestore.Grant{
						AccountID: acme.ID,
						UserID:    alice.ID,
						Role:      "viewer",
						ScopeType: grants.ScopeTypeAccount,
						ScopeID:   acme.ID,
						GrantedBy: grants.GrantedByManual,
					},
				})
				if applyErr != nil {
					return applyErr
				}
				if res.GrantDeleted != 1 || res.RuleDeleted != 1 {
					return fmt.Errorf("expected delete inside tx, got %+v", res)
				}
				return boom
			})
			if !errors.Is(err, boom) {
				t.Fatalf("revoke tx err = %v, want %v", err, boom)
			}
			if got := listGrants(t, env.core.DB()); len(got) != 1 {
				t.Fatalf("grants after revoke rollback = %d, want 1", len(got))
			}
			if got := listGroupingRules(t, env.core.DB()); len(got) != 1 {
				t.Fatalf("g rows after revoke rollback = %d, want 1", len(got))
			}
		})

		t.Run("directory_apply_sync_rollback_leaves_zero_new_g_row", func(t *testing.T) {
			bobEmail := "bob-rb-" + strings.ToLower(corestore.NewULID()[:8]) + "@acme.test"
			bobSub := "sub-bob-rb-" + corestore.NewULID()[:8]
			bob := seedUser(t, env.core, bobEmail, "fake", bobSub)
			seedMembership(t, env.core, acme.ID, bob.ID)
			seedMapping(t, env.core, acme.ID, "fake", "hugo-admins", "admin", grants.ScopeTypeAccount, acme.ID)

			boom := errors.New("post-hook abort inside ApplySync tx")
			var sawRuleInTx bool
			abortDir, err := directory.New(directory.Config{
				Store: env.core,
				Clock: env.clock,
				OnGrantsChanged: func(hookCtx context.Context, tx *gorm.DB, accountID, userID string, added, removed []corestore.Grant) error {
					if err := env.syncer.OnGrantsChanged(hookCtx, tx, accountID, userID, added, removed); err != nil {
						return err
					}
					for _, r := range listGroupingRules(t, tx) {
						if r == (grants.Rule{Subject: "user:" + bob.ID, Role: "role:admin", Domain: "acct:" + acme.ID}) {
							sawRuleInTx = true
						}
					}
					return boom
				},
			})
			if err != nil {
				t.Fatalf("directory.New(abortDir): %v", err)
			}
			pol, err := directory.DefaultScopePolicy()
			if err != nil {
				t.Fatalf("DefaultScopePolicy: %v", err)
			}
			abortLinker, err := link.New(link.Config{
				Directory: abortDir,
				Policy:    pol.PolicyFunc(),
				Now:       env.clock.Now,
				NewID:     directory.NewID,
			})
			if err != nil {
				t.Fatalf("link.New(abortLinker): %v", err)
			}

			_, linkErr := abortLinker.Link(ctx, sso.Identity{
				IDP:          "fake",
				Subject:      bobSub,
				Email:        bobEmail,
				EmailTrusted: true,
				Groups:       []string{"hugo-admins"},
			})
			if !errors.Is(linkErr, boom) {
				t.Fatalf("abortLinker.Link err = %v, want %v", linkErr, boom)
			}
			if !sawRuleInTx {
				t.Fatal("expected OnGrantsChanged to write bob's g row inside tx before rollback")
			}

			var bobGrants []corestore.Grant
			if err := env.core.DB().Where("user_id = ?", bob.ID).Find(&bobGrants).Error; err != nil {
				t.Fatalf("query bob grants: %v", err)
			}
			if len(bobGrants) != 0 {
				t.Fatalf("bob grants after ApplySync rollback = %d, want 0", len(bobGrants))
			}
			for _, r := range listGroupingRules(t, env.core.DB()) {
				if r.Subject == "user:"+bob.ID {
					t.Fatalf("orphan g row remained after ApplySync rollback: %+v", r)
				}
			}
		})
	})
}

// TestAC2_SSOSyncRemovingGroupPreservesManualGrantAndGroupingRow verifies AC-2:
// Given a manual grant and an SSO sync removing the user's group, when sync
// runs, then the manual grant and its `g` row remain (covering distinct roles,
// overlapping identical roles, multi-IdP isolation, and multi-replica enforcer
// reload).
func TestAC2_SSOSyncRemovingGroupPreservesManualGrantAndGroupingRow(t *testing.T) {
	forEachBackend(t, func(t *testing.T, env *syncTestEnv) {
		ctx := context.Background()
		acme := seedAccount(t, env.core, "acme-"+strings.ToLower(corestore.NewULID()[:8]), "Acme Robotics")
		seedMapping(t, env.core, acme.ID, "fake", "hugo-members", "member", grants.ScopeTypeAccount, acme.ID)
		seedMapping(t, env.core, acme.ID, "fake", "hugo-admins", "admin", grants.ScopeTypeAccount, acme.ID)

		t.Run("distinct_manual_role_and_sso_group_removal", func(t *testing.T) {
			aliceEmail := "alice-" + strings.ToLower(corestore.NewULID()[:8]) + "@acme.test"
			aliceSub := "sub-alice-" + corestore.NewULID()[:8]
			alice := seedUser(t, env.core, aliceEmail, "fake", aliceSub)
			seedMembership(t, env.core, acme.ID, alice.ID)

			// 1. Grant manual `viewer` role via Syncer.Grant (atomic tx + post-commit notify).
			manualRes, err := env.syncer.Grant(ctx, corestore.Grant{
				AccountID: acme.ID,
				UserID:    alice.ID,
				Role:      "viewer",
				ScopeType: grants.ScopeTypeAccount,
				ScopeID:   acme.ID,
				GrantedBy: grants.GrantedByManual,
			})
			if err != nil {
				t.Fatalf("Syncer.Grant manual viewer: %v", err)
			}
			if !manualRes.GrantWritten || manualRes.RuleInserted != 1 {
				t.Fatalf("unexpected manual Grant result: %+v", manualRes)
			}
			waitForEnforce(t, env.enforcerA, "user:"+alice.ID, "acct:"+acme.ID, "bot", "read", true)
			waitForEnforce(t, env.enforcerA, "user:"+alice.ID, "acct:"+acme.ID, "bot", "write", false)
			waitForEnforce(t, env.enforcerB, "user:"+alice.ID, "acct:"+acme.ID, "bot", "read", true)

			// 2. SSO login #1 with group `hugo-members` -> Directory.ApplySync inserts `sso:fake` member + `g` row.
			if _, err := env.linker.Link(ctx, sso.Identity{
				IDP:          "fake",
				Subject:      aliceSub,
				Email:        aliceEmail,
				EmailTrusted: true,
				Groups:       []string{"hugo-members"},
			}); err != nil {
				t.Fatalf("linker.Link (add hugo-members): %v", err)
			}
			if !env.isPostgres {
				if err := env.syncer.Notify(ctx); err != nil {
					t.Fatalf("syncer.Notify after SSO add: %v", err)
				}
			}

			waitForEnforce(t, env.enforcerA, "user:"+alice.ID, "acct:"+acme.ID, "bot", "write", true)
			waitForEnforce(t, env.enforcerB, "user:"+alice.ID, "acct:"+acme.ID, "bot", "write", true)

			// 3. SSO login #2 after removing `hugo-members` -> Directory.ApplySync removes ONLY `sso:fake` grant & its `g` row.
			if _, err := env.linker.Link(ctx, sso.Identity{
				IDP:          "fake",
				Subject:      aliceSub,
				Email:        aliceEmail,
				EmailTrusted: true,
				Groups:       []string{},
			}); err != nil {
				t.Fatalf("linker.Link (remove hugo-members): %v", err)
			}
			if !env.isPostgres {
				if err := env.syncer.Notify(ctx); err != nil {
					t.Fatalf("syncer.Notify after SSO remove: %v", err)
				}
			}

			// Verify grants table: manual viewer remains, sso:fake member is gone.
			var aliceGrants []corestore.Grant
			if err := env.core.DB().Where("account_id = ? AND user_id = ?", acme.ID, alice.ID).Find(&aliceGrants).Error; err != nil {
				t.Fatalf("query alice grants: %v", err)
			}
			if len(aliceGrants) != 1 || aliceGrants[0].Role != "viewer" || aliceGrants[0].GrantedBy != grants.GrantedByManual {
				t.Fatalf("alice grants after SSO group removal = %+v, want single manual viewer grant", aliceGrants)
			}

			// Verify casbin_rule g rows for alice: viewer remains, member is gone.
			var aliceRules []grants.Rule
			for _, r := range listGroupingRules(t, env.core.DB()) {
				if r.Subject == "user:"+alice.ID {
					aliceRules = append(aliceRules, r)
				}
			}
			wantViewer := grants.Rule{Subject: "user:" + alice.ID, Role: "role:viewer", Domain: "acct:" + acme.ID}
			if len(aliceRules) != 1 || aliceRules[0] != wantViewer {
				t.Fatalf("alice g rows after SSO group removal = %+v, want [%+v]", aliceRules, wantViewer)
			}

			// Verify live Casbin enforcement on BOTH replicas.
			waitForEnforce(t, env.enforcerA, "user:"+alice.ID, "acct:"+acme.ID, "bot", "write", false)
			waitForEnforce(t, env.enforcerA, "user:"+alice.ID, "acct:"+acme.ID, "bot", "read", true)
			waitForEnforce(t, env.enforcerB, "user:"+alice.ID, "acct:"+acme.ID, "bot", "write", false)
			waitForEnforce(t, env.enforcerB, "user:"+alice.ID, "acct:"+acme.ID, "bot", "read", true)
		})

		t.Run("overlapping_same_role_manual_and_sso_preserves_g_row", func(t *testing.T) {
			bobEmail := "bob-" + strings.ToLower(corestore.NewULID()[:8]) + "@acme.test"
			bobSub := "sub-bob-" + corestore.NewULID()[:8]
			bob := seedUser(t, env.core, bobEmail, "fake", bobSub)
			seedMembership(t, env.core, acme.ID, bob.ID)

			// 1. SSO sync grants `member` (`sso:fake`) first.
			if _, err := env.linker.Link(ctx, sso.Identity{
				IDP:          "fake",
				Subject:      bobSub,
				Email:        bobEmail,
				EmailTrusted: true,
				Groups:       []string{"hugo-members"},
			}); err != nil {
				t.Fatalf("linker.Link (bob add hugo-members): %v", err)
			}

			// 2. An org admin ALSO grants bob manual `member` for the same role and scope.
			if _, err := env.syncer.Grant(ctx, corestore.Grant{
				AccountID: acme.ID,
				UserID:    bob.ID,
				Role:      "member",
				ScopeType: grants.ScopeTypeAccount,
				ScopeID:   acme.ID,
				GrantedBy: grants.GrantedByManual,
			}); err != nil {
				t.Fatalf("Syncer.Grant overlapping manual member: %v", err)
			}

			// Ensure no duplicate g row was created for bob's overlapping grants.
			var bobRulesBefore []grants.Rule
			for _, r := range listGroupingRules(t, env.core.DB()) {
				if r.Subject == "user:"+bob.ID {
					bobRulesBefore = append(bobRulesBefore, r)
				}
			}
			if len(bobRulesBefore) != 1 {
				t.Fatalf("bob g rows before SSO removal = %+v, want exactly 1 deduplicated g row", bobRulesBefore)
			}

			// 3. SSO sync removes `hugo-members` -> deletes ONLY `sso:fake` row; manual `member` + its `g` row MUST remain!
			if _, err := env.linker.Link(ctx, sso.Identity{
				IDP:          "fake",
				Subject:      bobSub,
				Email:        bobEmail,
				EmailTrusted: true,
				Groups:       []string{},
			}); err != nil {
				t.Fatalf("linker.Link (bob remove hugo-members): %v", err)
			}
			if !env.isPostgres {
				if err := env.syncer.Notify(ctx); err != nil {
					t.Fatalf("syncer.Notify: %v", err)
				}
			}

			var bobGrants []corestore.Grant
			if err := env.core.DB().Where("account_id = ? AND user_id = ?", acme.ID, bob.ID).Find(&bobGrants).Error; err != nil {
				t.Fatalf("query bob grants: %v", err)
			}
			if len(bobGrants) != 1 || bobGrants[0].Role != "member" || bobGrants[0].GrantedBy != grants.GrantedByManual {
				t.Fatalf("bob grants after SSO removal = %+v, want manual member preserved", bobGrants)
			}

			var bobRulesAfter []grants.Rule
			for _, r := range listGroupingRules(t, env.core.DB()) {
				if r.Subject == "user:"+bob.ID {
					bobRulesAfter = append(bobRulesAfter, r)
				}
			}
			wantMember := grants.Rule{Subject: "user:" + bob.ID, Role: "role:member", Domain: "acct:" + acme.ID}
			if len(bobRulesAfter) != 1 || bobRulesAfter[0] != wantMember {
				t.Fatalf("bob g rows after SSO removal = %+v, want [%+v] preserved by manual grant", bobRulesAfter, wantMember)
			}

			waitForEnforce(t, env.enforcerA, "user:"+bob.ID, "acct:"+acme.ID, "bot", "write", true)
			waitForEnforce(t, env.enforcerB, "user:"+bob.ID, "acct:"+acme.ID, "bot", "write", true)
		})

		t.Run("other_idp_grant_unaffected_by_fake_idp_sync", func(t *testing.T) {
			carolEmail := "carol-" + strings.ToLower(corestore.NewULID()[:8]) + "@acme.test"
			carolSub := "sub-carol-" + corestore.NewULID()[:8]
			carol := seedUser(t, env.core, carolEmail, "fake", carolSub)
			seedMembership(t, env.core, acme.ID, carol.ID)

			// Carol holds an existing grant from a different IdP (`sso:okta` admin).
			if _, err := env.syncer.Grant(ctx, corestore.Grant{
				AccountID: acme.ID,
				UserID:    carol.ID,
				Role:      "admin",
				ScopeType: grants.ScopeTypeAccount,
				ScopeID:   acme.ID,
				GrantedBy: "sso:okta",
			}); err != nil {
				t.Fatalf("Syncer.Grant sso:okta admin: %v", err)
			}

			// Fake IdP sync adds and later removes `member` (`sso:fake`).
			if _, err := env.linker.Link(ctx, sso.Identity{
				IDP:          "fake",
				Subject:      carolSub,
				Email:        carolEmail,
				EmailTrusted: true,
				Groups:       []string{"hugo-members"},
			}); err != nil {
				t.Fatalf("linker.Link add fake member: %v", err)
			}
			if _, err := env.linker.Link(ctx, sso.Identity{
				IDP:          "fake",
				Subject:      carolSub,
				Email:        carolEmail,
				EmailTrusted: true,
				Groups:       []string{},
			}); err != nil {
				t.Fatalf("linker.Link remove fake member: %v", err)
			}
			if !env.isPostgres {
				if err := env.syncer.Notify(ctx); err != nil {
					t.Fatalf("syncer.Notify: %v", err)
				}
			}

			var carolGrants []corestore.Grant
			if err := env.core.DB().Where("account_id = ? AND user_id = ?", acme.ID, carol.ID).Find(&carolGrants).Error; err != nil {
				t.Fatalf("query carol grants: %v", err)
			}
			if len(carolGrants) != 1 || carolGrants[0].GrantedBy != "sso:okta" || carolGrants[0].Role != "admin" {
				t.Fatalf("carol grants = %+v, want only sso:okta admin", carolGrants)
			}
			waitForEnforce(t, env.enforcerA, "user:"+carol.ID, "acct:"+acme.ID, "account", "admin", true)
		})
	})
}

// TestAC3_ConcurrencyBackfillIdempotencyAndContracts verifies AC-3:
// - Backfill idempotency (seed + repair across tenant, overlapping, and platform `*` grants, preserving all `p` rows)
// - Non-canceled bounded context for post-commit Notify / reload
// - `-race` concurrency across Grant, Revoke, Directory.ApplySync, Backfill, Notify, and Enforce
// - Validation, tenant boundary guards, structured `auth.auth_grant_sync` logging, and NFR-1 static compliance.
func TestAC3_ConcurrencyBackfillIdempotencyAndContracts(t *testing.T) {
	t.Run("backfill_idempotency_repair_and_platform_scope", func(t *testing.T) {
		forEachBackend(t, func(t *testing.T, env *syncTestEnv) {
			ctx := context.Background()
			acme := seedAccount(t, env.core, "acme-"+strings.ToLower(corestore.NewULID()[:8]), "Acme Robotics")
			globex := seedAccount(t, env.core, "globex-"+strings.ToLower(corestore.NewULID()[:8]), "Globex Corp")
			platformAcct := seedAccount(t, env.core, "platform-"+strings.ToLower(corestore.NewULID()[:8]), "HuGo Platform")

			u1 := seedUser(t, env.core, "u1-"+strings.ToLower(corestore.NewULID()[:8])+"@acme.test", "fake", "sub-u1-"+corestore.NewULID()[:8])
			u2 := seedUser(t, env.core, "u2-"+strings.ToLower(corestore.NewULID()[:8])+"@globex.test", "fake", "sub-u2-"+corestore.NewULID()[:8])
			opUser := seedUser(t, env.core, "op-"+strings.ToLower(corestore.NewULID()[:8])+"@hugo.test", "fake", "sub-op-"+corestore.NewULID()[:8])

			initialPCount := countPolicyRows(t, env.core.DB())

			// Insert grants directly (simulating seed or out-of-band DB rows before backfill),
			// including overlapping manual+SSO grants for u1 and a platform `*` operator grant.
			rawGrants := []corestore.Grant{
				{
					ID:        corestore.NewULID(),
					AccountID: acme.ID,
					UserID:    u1.ID,
					Role:      "owner",
					ScopeType: grants.ScopeTypeAccount,
					ScopeID:   acme.ID,
					GrantedBy: grants.GrantedByManual,
					CreatedAt: env.clock.Now(),
				},
				{
					ID:        corestore.NewULID(),
					AccountID: acme.ID,
					UserID:    u1.ID,
					Role:      "owner",
					ScopeType: grants.ScopeTypeAccount,
					ScopeID:   acme.ID,
					GrantedBy: "sso:fake",
					CreatedAt: env.clock.Now(),
				},
				{
					ID:        corestore.NewULID(),
					AccountID: globex.ID,
					UserID:    u2.ID,
					Role:      "approver",
					ScopeType: grants.ScopeTypeAccount,
					ScopeID:   globex.ID,
					GrantedBy: grants.GrantedByManual,
					CreatedAt: env.clock.Now(),
				},
				{
					ID:        corestore.NewULID(),
					AccountID: platformAcct.ID,
					UserID:    opUser.ID,
					Role:      "operator",
					ScopeType: grants.ScopeTypePlatform,
					ScopeID:   grants.PlatformDomain,
					GrantedBy: "seed",
					CreatedAt: env.clock.Now(),
				},
			}
			for i := range rawGrants {
				if err := env.core.DB().Create(&rawGrants[i]).Error; err != nil {
					t.Fatalf("insert raw grant[%d]: %v", i, err)
				}
			}

			// Corrupt casbin_rule with:
			// 1. a stale orphan g row,
			// 2. two duplicate copies of u1's valid g row,
			// 3. a malformed g row with non-empty v3.
			strPtr := func(s string) *string { return &s }
			corruptRows := []corestore.CasbinRule{
				{PType: "g", V0: strPtr("user:ghost"), V1: strPtr("role:admin"), V2: strPtr("acct:" + acme.ID)},
				{PType: "g", V0: strPtr("user:" + u1.ID), V1: strPtr("role:owner"), V2: strPtr("acct:" + acme.ID)},
				{PType: "g", V0: strPtr("user:" + u1.ID), V1: strPtr("role:owner"), V2: strPtr("acct:" + acme.ID)},
				{PType: "g", V0: strPtr("user:" + u1.ID), V1: strPtr("role:owner"), V2: strPtr("acct:" + acme.ID), V3: strPtr("extra")},
			}
			for i := range corruptRows {
				if err := env.core.DB().Create(&corruptRows[i]).Error; err != nil {
					t.Fatalf("insert corrupt g row[%d]: %v", i, err)
				}
			}

			// Run #1: Backfill repairs stale/duplicate/malformed rows and inserts missing rules.
			rep1, err := env.syncer.Backfill(ctx)
			if err != nil {
				t.Fatalf("Backfill run #1: %v", err)
			}
			if rep1.TotalGrants != 4 || rep1.DesiredRules != 3 || rep1.Unchanged != 1 || rep1.Inserted != 2 || rep1.Deleted != 3 || rep1.Changed != 5 {
				t.Fatalf("unexpected Backfill run #1 report: %+v", rep1)
			}
			if !rep1.Notified {
				t.Fatalf("expected Backfill run #1 to notify enforcer, got %+v", rep1)
			}

			// All p rows untouched.
			if gotP := countPolicyRows(t, env.core.DB()); gotP != initialPCount {
				t.Fatalf("p row count changed by Backfill: got %d, want %d", gotP, initialPCount)
			}

			// Exact deduplicated g rows exist.
			wantRules := []grants.Rule{
				{Subject: "user:" + opUser.ID, Role: "role:operator", Domain: grants.PlatformDomain},
				{Subject: "user:" + u1.ID, Role: "role:owner", Domain: "acct:" + acme.ID},
				{Subject: "user:" + u2.ID, Role: "role:approver", Domain: "acct:" + globex.ID},
			}
			gotRules := listGroupingRules(t, env.core.DB())
			slices.SortFunc(gotRules, func(a, b grants.Rule) int { return strings.Compare(a.String(), b.String()) })
			slices.SortFunc(wantRules, func(a, b grants.Rule) int { return strings.Compare(a.String(), b.String()) })
			if !slices.Equal(gotRules, wantRules) {
				t.Fatalf("g rows after Backfill = %+v, want %+v", gotRules, wantRules)
			}

			// Live enforcement on both replicas reflects repaired tenant + platform `*` rules.
			waitForEnforce(t, env.enforcerA, "user:"+u1.ID, "acct:"+acme.ID, "account", "admin", true)
			waitForEnforce(t, env.enforcerA, "user:"+u1.ID, "acct:"+globex.ID, "account", "admin", false)
			waitForEnforce(t, env.enforcerA, "user:"+u2.ID, "acct:"+globex.ID, "approval", "answer", true)
			waitForEnforce(t, env.enforcerA, "user:"+opUser.ID, grants.PlatformDomain, "platform", "admin", true)
			waitForEnforce(t, env.enforcerB, "user:"+opUser.ID, grants.PlatformDomain, "platform", "admin", true)

			// Run #2 via BackfillStore & Run #3 via BackfillSQL: strictly idempotent (zero changes, zero notify churn).
			rep2, err := grants.BackfillStore(ctx, env.core, grants.WithBackfillEnforcer(env.enforcerA))
			if err != nil {
				t.Fatalf("BackfillStore run #2: %v", err)
			}
			if rep2.Changed != 0 || rep2.Inserted != 0 || rep2.Deleted != 0 || rep2.Unchanged != 3 || rep2.Notified {
				t.Fatalf("Backfill run #2 was not idempotent: %+v", rep2)
			}

			dialect := corestore.DialectSQLite
			if env.isPostgres {
				dialect = corestore.DialectPostgres
			}
			rep3, err := grants.BackfillSQL(ctx, env.core.SQLDB(), dialect)
			if err != nil {
				t.Fatalf("BackfillSQL run #3: %v", err)
			}
			if rep3.Changed != 0 || rep3.Unchanged != 3 {
				t.Fatalf("BackfillSQL run #3 was not idempotent: %+v", rep3)
			}

			// BackfillTx rollback restores prior state cleanly.
			boom := errors.New("rollback backfill")
			if err := env.core.DB().WithContext(ctx).Transaction(func(tx *gorm.DB) error {
				if delErr := tx.Exec("DELETE FROM grants").Error; delErr != nil {
					return delErr
				}
				repTx, bfErr := grants.BackfillTx(ctx, tx)
				if bfErr != nil {
					return bfErr
				}
				if repTx.Deleted != 3 {
					return fmt.Errorf("expected 3 deleted inside BackfillTx, got %+v", repTx)
				}
				return boom
			}); !errors.Is(err, boom) {
				t.Fatalf("BackfillTx rollback err = %v, want %v", err, boom)
			}
			if got := listGroupingRules(t, env.core.DB()); len(got) != 3 {
				t.Fatalf("g rows after BackfillTx rollback = %d, want 3", len(got))
			}

			// Malformed grant row causes Backfill to fail and roll back without altering existing g rows.
			badGrant := corestore.Grant{
				ID:        corestore.NewULID(),
				AccountID: acme.ID,
				UserID:    u1.ID,
				Role:      "not_a_real_role",
				ScopeType: grants.ScopeTypeAccount,
				ScopeID:   acme.ID,
				GrantedBy: "manual",
				CreatedAt: env.clock.Now(),
			}
			if err := env.core.DB().Create(&badGrant).Error; err != nil {
				t.Fatalf("insert bad grant: %v", err)
			}
			if _, err := env.syncer.Backfill(ctx); !errors.Is(err, grants.ErrInvalidGrant) || !errors.Is(err, ports.ErrInvalidInput) {
				t.Fatalf("Backfill with invalid grant err = %v, want ErrInvalidGrant + ErrInvalidInput", err)
			}
			if got := listGroupingRules(t, env.core.DB()); len(got) != 3 {
				t.Fatalf("g rows corrupted after failed Backfill: got %d, want 3", len(got))
			}
		})
	})

	t.Run("backfill_repairs_whitespace_padded_casbin_rows_for_revoke", func(t *testing.T) {
		forEachBackend(t, func(t *testing.T, env *syncTestEnv) {
			ctx := context.Background()
			acme := seedAccount(t, env.core, "ws-"+strings.ToLower(corestore.NewULID()[:8]), "Whitespace Corp")
			u := seedUser(t, env.core, "ws-"+strings.ToLower(corestore.NewULID()[:8])+"@acme.test", "fake", "sub-ws-"+corestore.NewULID()[:8])

			seedGrants := []corestore.Grant{
				{
					ID:        corestore.NewULID(),
					AccountID: acme.ID,
					UserID:    u.ID,
					Role:      "owner",
					ScopeType: grants.ScopeTypeAccount,
					ScopeID:   acme.ID,
					GrantedBy: grants.GrantedByManual,
					CreatedAt: env.clock.Now(),
				},
				{
					ID:        corestore.NewULID(),
					AccountID: acme.ID,
					UserID:    u.ID,
					Role:      "admin",
					ScopeType: grants.ScopeTypeAccount,
					ScopeID:   acme.ID,
					GrantedBy: grants.GrantedByManual,
					CreatedAt: env.clock.Now(),
				},
				{
					ID:        corestore.NewULID(),
					AccountID: acme.ID,
					UserID:    u.ID,
					Role:      "member",
					ScopeType: grants.ScopeTypeAccount,
					ScopeID:   acme.ID,
					GrantedBy: grants.GrantedByManual,
					CreatedAt: env.clock.Now(),
				},
			}
			for i := range seedGrants {
				if err := env.core.DB().Create(&seedGrants[i]).Error; err != nil {
					t.Fatalf("insert seed grant[%d]: %v", i, err)
				}
			}

			strPtr := func(s string) *string { return &s }
			initialPCount := countPolicyRows(t, env.core.DB())
			malformed := []corestore.CasbinRule{
				// Leading/trailing whitespace in V0.
				{PType: "g", V0: strPtr(" user:" + u.ID + " "), V1: strPtr("role:owner"), V2: strPtr("acct:" + acme.ID)},
				// Whitespace-only text in V3.
				{PType: "g", V0: strPtr("user:" + u.ID), V1: strPtr("role:admin"), V2: strPtr("acct:" + acme.ID), V3: strPtr("   ")},
				// Tab/newline-padded PType plus padded V1 and V2.
				{PType: "\tg\n", V0: strPtr("user:" + u.ID), V1: strPtr(" role:member "), V2: strPtr("acct:" + acme.ID + "\t")},
			}
			for i := range malformed {
				if err := env.core.DB().Create(&malformed[i]).Error; err != nil {
					t.Fatalf("insert malformed casbin_rule[%d]: %v", i, err)
				}
			}

			rep, err := env.syncer.Backfill(ctx)
			if err != nil {
				t.Fatalf("Backfill: %v", err)
			}
			if rep.Deleted != 3 || rep.Inserted != 3 || rep.Unchanged != 0 || rep.Changed != 6 {
				t.Fatalf("Backfill report = %+v, want Deleted=3 Inserted=3 Unchanged=0 Changed=6", rep)
			}
			if gotP := countPolicyRows(t, env.core.DB()); gotP != initialPCount {
				t.Fatalf("p row count changed by whitespace Backfill: got %d, want %d", gotP, initialPCount)
			}

			// Verify every persisted g row is strictly untrimmed and canonical.
			var allRows []corestore.CasbinRule
			if err := env.core.DB().Table((corestore.CasbinRule{}).TableName()).Find(&allRows).Error; err != nil {
				t.Fatalf("query raw casbin_rule rows: %v", err)
			}
			var rawRows []corestore.CasbinRule
			for _, r := range allRows {
				if strings.TrimSpace(r.PType) == "g" {
					rawRows = append(rawRows, r)
				}
			}
			if len(rawRows) != 3 {
				t.Fatalf("raw g rows after Backfill = %d, want 3", len(rawRows))
			}
			for _, r := range rawRows {
				if r.PType != "g" || r.V0 == nil || r.V1 == nil || r.V2 == nil ||
					strings.TrimSpace(*r.V0) != *r.V0 || strings.TrimSpace(*r.V1) != *r.V1 || strings.TrimSpace(*r.V2) != *r.V2 ||
					(r.V3 != nil && *r.V3 != "") || (r.V4 != nil && *r.V4 != "") || (r.V5 != nil && *r.V5 != "") {
					t.Fatalf("non-canonical g row survived Backfill: %+v", r)
				}
			}

			// Subsequent Syncer.Revoke must cleanly delete every repaired g row.
			for i := range seedGrants {
				res, err := env.syncer.Revoke(ctx, corestore.Grant{
					ID:        seedGrants[i].ID,
					AccountID: acme.ID,
				})
				if err != nil {
					t.Fatalf("Revoke[%d]: %v", i, err)
				}
				if res.GrantDeleted != 1 || res.RuleDeleted != 1 {
					t.Fatalf("Revoke[%d] result = %+v, want GrantDeleted=1 RuleDeleted=1", i, res)
				}
			}

			var afterRows []corestore.CasbinRule
			if err := env.core.DB().Table((corestore.CasbinRule{}).TableName()).Find(&afterRows).Error; err != nil {
				t.Fatalf("query casbin_rule after revoke: %v", err)
			}
			remaining := 0
			for _, r := range afterRows {
				if strings.TrimSpace(r.PType) == "g" {
					remaining++
				}
			}
			if remaining != 0 {
				t.Fatalf("remaining g rows after revoking repaired grants = %d, want 0", remaining)
			}
			waitForEnforce(t, env.enforcerA, "user:"+u.ID, "acct:"+acme.ID, "bot", "read", false)
		})
	})

	t.Run("post_commit_notify_uses_non_canceled_bounded_context", func(t *testing.T) {
		var (
			reloadCtxErr      error
			reloadHasDeadline bool
			reloadTTL         time.Duration
			notifyCtxErr      error
			notifyHasDeadline bool
			cbCtxErr          error
			cbHasDeadline     bool
		)
		fakeReloader := &stubReloader{
			reloadFn: func(ctx context.Context) error {
				reloadCtxErr = ctx.Err()
				dl, ok := ctx.Deadline()
				reloadHasDeadline = ok
				if ok {
					reloadTTL = time.Until(dl)
				}
				return nil
			},
			notifyFn: func(ctx context.Context) error {
				notifyCtxErr = ctx.Err()
				_, notifyHasDeadline = ctx.Deadline()
				return nil
			},
		}

		const timeout = 250 * time.Millisecond
		syncer, err := grants.New(grants.Config{
			Enforcer:      fakeReloader,
			NotifyTimeout: timeout,
			OnNotify: func(ctx context.Context) error {
				cbCtxErr = ctx.Err()
				_, cbHasDeadline = ctx.Deadline()
				return nil
			},
		})
		if err != nil {
			t.Fatalf("grants.New: %v", err)
		}

		canceledCtx, cancel := context.WithCancel(context.Background())
		cancel()

		if err := syncer.Notify(canceledCtx); err != nil {
			t.Fatalf("Notify(canceledCtx) failed: %v", err)
		}
		if reloadCtxErr != nil || notifyCtxErr != nil || cbCtxErr != nil {
			t.Fatalf("Notify passed canceled context: reload=%v notify=%v cb=%v", reloadCtxErr, notifyCtxErr, cbCtxErr)
		}
		if !reloadHasDeadline || !notifyHasDeadline || !cbHasDeadline {
			t.Fatalf("Notify context missing bounded deadline: reload=%v notify=%v cb=%v", reloadHasDeadline, notifyHasDeadline, cbHasDeadline)
		}
		if reloadTTL <= 0 || reloadTTL > timeout+100*time.Millisecond {
			t.Fatalf("Notify deadline out of expected bound: ttl=%v want <= %v", reloadTTL, timeout)
		}
	})

	t.Run("race_concurrency_apply_sync_backfill_and_enforce", func(t *testing.T) {
		forEachBackend(t, func(t *testing.T, env *syncTestEnv) {
			ctx := context.Background()
			acme := seedAccount(t, env.core, "race-"+strings.ToLower(corestore.NewULID()[:8]), "Race Corp")
			seedMapping(t, env.core, acme.ID, "fake", "hugo-members", "member", grants.ScopeTypeAccount, acme.ID)
			seedMapping(t, env.core, acme.ID, "fake", "hugo-admins", "admin", grants.ScopeTypeAccount, acme.ID)

			const workerCount = 6
			users := make([]corestore.User, workerCount)
			subs := make([]string, workerCount)
			for i := 0; i < workerCount; i++ {
				subs[i] = fmt.Sprintf("sub-race-%d-%s", i, corestore.NewULID()[:8])
				users[i] = seedUser(t, env.core, fmt.Sprintf("race-%d-%s@acme.test", i, strings.ToLower(corestore.NewULID()[:8])), "fake", subs[i])
				seedMembership(t, env.core, acme.ID, users[i].ID)
			}

			var wg sync.WaitGroup
			errCh := make(chan error, workerCount*4)

			// Concurrent manual Grant + Revoke + SSO Directory.ApplySync + Backfill + Enforce.
			for i := 0; i < workerCount; i++ {
				i := i
				wg.Add(1)
				go func() {
					defer wg.Done()
					u := users[i]

					// Manual viewer grant (kept across SSO syncs).
					if _, err := env.syncer.Grant(ctx, corestore.Grant{
						AccountID: acme.ID,
						UserID:    u.ID,
						Role:      "viewer",
						ScopeType: grants.ScopeTypeAccount,
						ScopeID:   acme.ID,
						GrantedBy: grants.GrantedByManual,
					}); err != nil {
						errCh <- fmt.Errorf("worker %d manual grant: %w", i, err)
						return
					}

					// SSO add hugo-members, then promote to hugo-admins, then remove all groups.
					for _, groups := range [][]string{{"hugo-members"}, {"hugo-admins"}, {}} {
						if _, err := env.linker.Link(ctx, sso.Identity{
							IDP:          "fake",
							Subject:      subs[i],
							Email:        u.Email,
							EmailTrusted: true,
							Groups:       groups,
						}); err != nil {
							errCh <- fmt.Errorf("worker %d link(%v): %w", i, groups, err)
							return
						}
						if err := env.syncer.Notify(ctx); err != nil {
							errCh <- fmt.Errorf("worker %d notify: %w", i, err)
							return
						}
						if _, err := env.enforcerA.EnforceDomain(ctx, "user:"+u.ID, acme.ID, "bot", "read"); err != nil {
							errCh <- fmt.Errorf("worker %d enforce: %w", i, err)
							return
						}
					}

					// Temporary manual approver grant, then revoke it by ID.
					grantRes, err := env.syncer.Grant(ctx, corestore.Grant{
						AccountID: acme.ID,
						UserID:    u.ID,
						Role:      "approver",
						ScopeType: grants.ScopeTypeAccount,
						ScopeID:   acme.ID,
						GrantedBy: grants.GrantedByManual,
					})
					if err != nil {
						errCh <- fmt.Errorf("worker %d approver grant: %w", i, err)
						return
					}
					if _, err := env.syncer.Revoke(ctx, corestore.Grant{
						ID:        grantRes.Grant.ID,
						AccountID: acme.ID,
					}); err != nil {
						errCh <- fmt.Errorf("worker %d approver revoke: %w", i, err)
						return
					}
				}()
			}

			// Concurrent Backfill runner executing alongside Grant/Revoke/ApplySync.
			wg.Add(1)
			go func() {
				defer wg.Done()
				for i := 0; i < 3; i++ {
					if _, err := env.syncer.Backfill(ctx); err != nil {
						errCh <- fmt.Errorf("backfill iteration %d: %w", i, err)
						return
					}
				}
			}()

			wg.Wait()
			close(errCh)
			for err := range errCh {
				t.Fatal(err)
			}

			// Final steady-state: every worker retains exactly its manual viewer grant & g row.
			if err := env.syncer.Notify(ctx); err != nil {
				t.Fatalf("final Notify: %v", err)
			}
			gotGrants := listGrants(t, env.core.DB())
			gotRules := listGroupingRules(t, env.core.DB())
			if len(gotGrants) != workerCount || len(gotRules) != workerCount {
				t.Fatalf("final grants=%d rules=%d, want %d each", len(gotGrants), len(gotRules), workerCount)
			}
			for _, u := range users {
				waitForEnforce(t, env.enforcerA, "user:"+u.ID, "acct:"+acme.ID, "bot", "read", true)
				waitForEnforce(t, env.enforcerA, "user:"+u.ID, "acct:"+acme.ID, "bot", "write", false)
				waitForEnforce(t, env.enforcerB, "user:"+u.ID, "acct:"+acme.ID, "bot", "read", true)
			}

			// Running Backfill after concurrency confirms zero drift (Changed == 0).
			rep, err := env.syncer.Backfill(ctx)
			if err != nil {
				t.Fatalf("post-concurrency Backfill: %v", err)
			}
			if rep.Changed != 0 {
				t.Fatalf("post-concurrency drift detected by Backfill: %+v", rep)
			}
		})
	})

	t.Run("validation_tenant_boundaries_conflict_and_structured_logging", func(t *testing.T) {
		env := newSQLiteEnv(t)
		ctx := context.Background()
		acme := seedAccount(t, env.core, "acme-val", "Acme Validation")
		globex := seedAccount(t, env.core, "globex-val", "Globex Validation")
		alice := seedUser(t, env.core, "secret-alice@acme.test", "fake", "sub-val-alice")

		invalidCases := []struct {
			name  string
			grant corestore.Grant
		}{
			{
				name: "empty_user_id",
				grant: corestore.Grant{
					AccountID: acme.ID, UserID: "", Role: "member", ScopeType: "acct", ScopeID: acme.ID, GrantedBy: "manual",
				},
			},
			{
				name: "user_id_with_colon",
				grant: corestore.Grant{
					AccountID: acme.ID, UserID: "user:" + alice.ID, Role: "member", ScopeType: "acct", ScopeID: acme.ID, GrantedBy: "manual",
				},
			},
			{
				name: "unknown_role",
				grant: corestore.Grant{
					AccountID: acme.ID, UserID: alice.ID, Role: "superadmin", ScopeType: "acct", ScopeID: acme.ID, GrantedBy: "manual",
				},
			},
			{
				name: "prefixed_role",
				grant: corestore.Grant{
					AccountID: acme.ID, UserID: alice.ID, Role: "role:owner", ScopeType: "acct", ScopeID: acme.ID, GrantedBy: "manual",
				},
			},
			{
				name: "cross_account_scope_id",
				grant: corestore.Grant{
					AccountID: acme.ID, UserID: alice.ID, Role: "owner", ScopeType: "acct", ScopeID: globex.ID, GrantedBy: "manual",
				},
			},
			{
				name: "wildcard_account_scope",
				grant: corestore.Grant{
					AccountID: acme.ID, UserID: alice.ID, Role: "owner", ScopeType: "acct", ScopeID: "*", GrantedBy: "manual",
				},
			},
			{
				name: "sso_platform_wildcard_escalation",
				grant: corestore.Grant{
					AccountID: acme.ID, UserID: alice.ID, Role: "operator", ScopeType: "platform", ScopeID: "*", GrantedBy: "sso:fake",
				},
			},
			{
				name: "missing_granted_by",
				grant: corestore.Grant{
					AccountID: acme.ID, UserID: alice.ID, Role: "member", ScopeType: "acct", ScopeID: acme.ID, GrantedBy: "",
				},
			},
		}

		for _, tc := range invalidCases {
			t.Run(tc.name, func(t *testing.T) {
				_, err := env.syncer.Grant(ctx, tc.grant)
				if !errors.Is(err, ports.ErrInvalidInput) || !errors.Is(err, grants.ErrInvalidGrant) {
					t.Fatalf("Grant(%s) err = %v, want ports.ErrInvalidInput + ErrInvalidGrant", tc.name, err)
				}
			})
		}

		// Explicit ID conflict with mismatched attributes returns ports.ErrConflict.
		fixedID := corestore.NewULID()
		if _, err := env.syncer.Grant(ctx, corestore.Grant{
			ID:        fixedID,
			AccountID: acme.ID,
			UserID:    alice.ID,
			Role:      "viewer",
			ScopeType: "acct",
			ScopeID:   acme.ID,
			GrantedBy: "manual",
		}); err != nil {
			t.Fatalf("initial fixed-ID Grant: %v", err)
		}
		if _, err := env.syncer.Grant(ctx, corestore.Grant{
			ID:        fixedID,
			AccountID: acme.ID,
			UserID:    alice.ID,
			Role:      "owner",
			ScopeType: "acct",
			ScopeID:   acme.ID,
			GrantedBy: "manual",
		}); !errors.Is(err, ports.ErrConflict) {
			t.Fatalf("conflicting fixed-ID Grant err = %v, want ports.ErrConflict", err)
		}

		// Revoke without AccountID is rejected; cross-tenant ID revoke and mismatched
		// ID+tuple revoke never delete the wrong grant or orphan its g row.
		if _, err := env.syncer.Revoke(ctx, corestore.Grant{ID: fixedID}); !errors.Is(err, grants.ErrInvalidGrant) {
			t.Fatalf("Revoke without AccountID err = %v, want ErrInvalidGrant", err)
		}
		if res, err := env.syncer.Revoke(ctx, corestore.Grant{ID: fixedID, AccountID: globex.ID}); err != nil || res.GrantDeleted != 0 || res.RuleDeleted != 0 {
			t.Fatalf("cross-tenant Revoke by ID = (%+v, %v), want no-op", res, err)
		}
		if res, err := env.syncer.Revoke(ctx, corestore.Grant{
			ID:        fixedID,
			AccountID: acme.ID,
			UserID:    alice.ID,
			Role:      "owner",
			ScopeType: "acct",
			ScopeID:   acme.ID,
		}); err != nil || res.GrantDeleted != 0 || res.RuleDeleted != 0 {
			t.Fatalf("mismatched ID+role Revoke = (%+v, %v), want no-op", res, err)
		}
		if got := listGroupingRules(t, env.core.DB()); len(got) != 1 {
			t.Fatalf("g rows after guarded no-op revokes = %+v, want 1 preserved", got)
		}

		// Verify structured `auth.auth_grant_sync` log lines carry required fields and never leak emails.
		foundGrantSyncEvent := false
		for _, line := range strings.Split(strings.TrimSpace(env.logs.String()), "\n") {
			if strings.TrimSpace(line) == "" {
				continue
			}
			var entry map[string]any
			if err := json.Unmarshal([]byte(line), &entry); err != nil {
				t.Fatalf("invalid JSON log line %q: %v", line, err)
			}
			if entry["msg"] != "auth.auth_grant_sync" {
				continue
			}
			foundGrantSyncEvent = true
			for _, field := range []string{"account_id", "bot_id", "run_id", "outcome"} {
				if _, ok := entry[field]; !ok {
					t.Fatalf("auth.auth_grant_sync log missing field %q: %s", field, line)
				}
			}
			if strings.Contains(line, "secret-alice@acme.test") {
				t.Fatalf("auth.auth_grant_sync log leaked email PII: %s", line)
			}
		}
		if !foundGrantSyncEvent {
			t.Fatal("expected at least one structured auth.auth_grant_sync log event")
		}
	})

	t.Run("nfr1_static_compliance", func(t *testing.T) {
		_, file, _, ok := runtime.Caller(0)
		if !ok {
			t.Fatal("runtime.Caller failed")
		}
		dir := filepath.Dir(file)
		entries, err := os.ReadDir(dir)
		if err != nil {
			t.Fatalf("ReadDir(%s): %v", dir, err)
		}

		forbiddenImports := []string{
			"statsd",
			"dd-trace",
			"datadog",
			"prometheus",
			"auth0",
			"okta",
			"ssokit",
			"internal/auth/directory",
		}
		forbiddenSnippets := []string{
			"if role ==",
			"role == \"owner\"",
			"role == \"admin\"",
			"role == \"operator\"",
		}

		fset := token.NewFileSet()
		for _, entry := range entries {
			name := entry.Name()
			if entry.IsDir() || !strings.HasSuffix(name, ".go") || strings.HasSuffix(name, "_test.go") {
				continue
			}
			fullPath := filepath.Join(dir, name)
			raw, readErr := os.ReadFile(fullPath)
			if readErr != nil {
				t.Fatalf("ReadFile(%s): %v", fullPath, readErr)
			}
			content := string(raw)
			for _, snippet := range forbiddenSnippets {
				if strings.Contains(content, snippet) {
					t.Fatalf("NFR-1 violation in %s: forbidden role check %q", name, snippet)
				}
			}
			parsed, parseErr := parser.ParseFile(fset, fullPath, raw, parser.ImportsOnly)
			if parseErr != nil {
				t.Fatalf("ParseFile(%s): %v", fullPath, parseErr)
			}
			for _, imp := range parsed.Imports {
				impPath := strings.Trim(imp.Path.Value, `"`)
				for _, bad := range forbiddenImports {
					if strings.Contains(impPath, bad) {
						t.Fatalf("NFR-1/G-046 violation in %s: forbidden import %q", name, impPath)
					}
				}
			}
			// Verify no hard-coded semantic version literals in production files.
			fullAST, err := parser.ParseFile(fset, fullPath, raw, 0)
			if err != nil {
				t.Fatalf("ParseFile(%s): %v", fullPath, err)
			}
			ast.Inspect(fullAST, func(n ast.Node) bool {
				lit, ok := n.(*ast.BasicLit)
				if ok && lit.Kind == token.STRING && strings.Contains(lit.Value, "0.1.0") {
					t.Fatalf("NFR-1 violation in %s: hard-coded version string %s", name, lit.Value)
				}
				return true
			})
		}
	})
}

type stubReloader struct {
	reloadFn func(ctx context.Context) error
	notifyFn func(ctx context.Context) error
}

func (s *stubReloader) ReloadPolicy(ctx context.Context) error {
	if s.reloadFn != nil {
		return s.reloadFn(ctx)
	}
	return nil
}

func (s *stubReloader) NotifyChange(ctx context.Context) error {
	if s.notifyFn != nil {
		return s.notifyFn(ctx)
	}
	return nil
}
