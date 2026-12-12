package approvals_test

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
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	_ "github.com/jackc/pgx/v5/stdlib"
	_ "modernc.org/sqlite"

	"github.com/hugo-ai/hugo/internal/store/approvals"
	"github.com/hugo-ai/hugo/internal/store/migrate"
	"github.com/hugo-ai/hugo/pkg/ports"
	"github.com/hugo-ai/hugo/pkg/ports/core/conformance"
	"github.com/hugo-ai/hugo/pkg/ports/core/fakes"
)

type dialectHarness struct {
	name    string
	dialect approvals.Dialect
	open    func(t *testing.T, opts ...approvals.Option) (*approvals.Store, *sql.DB)
}

func testDialects(t *testing.T) []dialectHarness {
	t.Helper()
	harnesses := []dialectHarness{
		{
			name:    "sqlite",
			dialect: approvals.DialectSQLite,
			open:    openMigratedSQLite,
		},
	}

	if baseDSN, ok := resolvePostgresBaseDSN(t); ok {
		harnesses = append(harnesses, dialectHarness{
			name:    "postgres",
			dialect: approvals.DialectPostgres,
			open: func(t *testing.T, opts ...approvals.Option) (*approvals.Store, *sql.DB) {
				return openMigratedPostgres(t, baseDSN, opts...)
			},
		})
	} else if requirePostgresInTests {
		t.Fatalf("postgres is required with -tags db: set TEST_DATABASE_URL or DATABASE_URL or start local postgres:17")
	}

	return harnesses
}

func openMigratedSQLite(t *testing.T, opts ...approvals.Option) (*approvals.Store, *sql.DB) {
	t.Helper()
	ctx := context.Background()
	dbFile := filepath.Join(t.TempDir(), "approvals-bot.db")

	runner, err := migrate.OpenBot(ctx, dbFile)
	if err != nil {
		t.Fatalf("migrate.OpenBot: %v", err)
	}
	if _, err := runner.Up(ctx); err != nil {
		_ = runner.Close()
		t.Fatalf("migrate.OpenBot Up: %v", err)
	}
	if err := runner.Close(); err != nil {
		t.Fatalf("close bot migrator: %v", err)
	}

	sqlDB, err := sql.Open("sqlite", dbFile)
	if err != nil {
		t.Fatalf("sql.Open sqlite: %v", err)
	}
	sqlDB.SetMaxOpenConns(1)
	if _, err := sqlDB.ExecContext(ctx, "PRAGMA foreign_keys = ON; PRAGMA journal_mode = WAL; PRAGMA busy_timeout = 5000;"); err != nil {
		_ = sqlDB.Close()
		t.Fatalf("sqlite pragmas: %v", err)
	}
	t.Cleanup(func() { _ = sqlDB.Close() })

	store, err := approvals.Open(approvals.DialectSQLite, sqlDB, opts...)
	if err != nil {
		t.Fatalf("approvals.Open(sqlite): %v", err)
	}
	return store, sqlDB
}

func openMigratedPostgres(t *testing.T, baseDSN string, opts ...approvals.Option) (*approvals.Store, *sql.DB) {
	t.Helper()
	ctx := context.Background()
	tempDSN := createTempPostgresDB(t, baseDSN)

	runner, err := migrate.OpenCloud(ctx, tempDSN)
	if err != nil {
		t.Fatalf("migrate.OpenCloud: %v", err)
	}
	if _, err := runner.Up(ctx); err != nil {
		_ = runner.Close()
		t.Fatalf("migrate.OpenCloud Up: %v", err)
	}
	if err := runner.Close(); err != nil {
		t.Fatalf("close cloud migrator: %v", err)
	}

	sqlDB, err := sql.Open("pgx", tempDSN)
	if err != nil {
		t.Fatalf("sql.Open pgx: %v", err)
	}
	if err := sqlDB.PingContext(ctx); err != nil {
		_ = sqlDB.Close()
		t.Fatalf("ping temp postgres: %v", err)
	}
	t.Cleanup(func() { _ = sqlDB.Close() })

	store, err := approvals.Open(approvals.DialectPostgres, sqlDB, opts...)
	if err != nil {
		t.Fatalf("approvals.Open(postgres): %v", err)
	}
	return store, sqlDB
}

func resolvePostgresBaseDSN(t *testing.T) (string, bool) {
	t.Helper()
	baseDSN := strings.TrimSpace(os.Getenv("TEST_DATABASE_URL"))
	if baseDSN == "" {
		baseDSN = strings.TrimSpace(os.Getenv("DATABASE_URL"))
	}
	explicit := baseDSN != ""
	if baseDSN == "" {
		baseDSN = "postgres://hugo:hugo@127.0.0.1:5432/hugo?sslmode=disable"
	}

	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	adminDB, err := sql.Open("pgx", baseDSN)
	if err != nil {
		if explicit {
			t.Fatalf("open postgres DSN (%s): %v", migrate.RedactDSN(baseDSN), err)
		}
		return "", false
	}
	defer func() { _ = adminDB.Close() }()
	if err := adminDB.PingContext(ctx); err != nil {
		if explicit {
			t.Fatalf("ping postgres DSN (%s): %v", migrate.RedactDSN(baseDSN), err)
		}
		return "", false
	}
	return baseDSN, true
}

func createTempPostgresDB(t *testing.T, baseDSN string) string {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	adminDB, err := sql.Open("pgx", baseDSN)
	if err != nil {
		t.Fatalf("open admin postgres: %v", err)
	}

	var rnd [4]byte
	if _, err := rand.Read(rnd[:]); err != nil {
		_ = adminDB.Close()
		t.Fatalf("rand.Read: %v", err)
	}
	dbName := "hugo_approvals_" + hex.EncodeToString(rnd[:])
	if _, err := adminDB.ExecContext(ctx, "CREATE DATABASE "+dbName); err != nil {
		_ = adminDB.Close()
		t.Fatalf("CREATE DATABASE %s: %v", dbName, err)
	}

	t.Cleanup(func() {
		cleanCtx, cleanCancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cleanCancel()
		_, _ = adminDB.ExecContext(cleanCtx, "DROP DATABASE IF EXISTS "+dbName+" WITH (FORCE)")
		_ = adminDB.Close()
	})

	u, err := url.Parse(baseDSN)
	if err != nil {
		t.Fatalf("parse postgres DSN: %v", err)
	}
	u.Path = "/" + dbName
	return u.String()
}

// seedApprovalFKParents inserts parent accounts (Postgres), bots, and runs
// required by `approvals.run_id REFERENCES runs(id)`.
func seedApprovalFKParents(t *testing.T, dialect approvals.Dialect, sqlDB *sql.DB, accountID, botID, runID string) {
	t.Helper()
	ctx := context.Background()
	now := time.Date(2026, 12, 10, 12, 0, 0, 0, time.UTC)
	slug := strings.ToLower(strings.ReplaceAll(accountID, "_", "-"))

	if dialect == approvals.DialectPostgres {
		if _, err := sqlDB.ExecContext(ctx,
			`INSERT INTO accounts (id, name, slug, plan_id, created_at) VALUES ($1, $2, $3, 'free', $4) ON CONFLICT (id) DO NOTHING`,
			accountID, "Account "+accountID, slug, now,
		); err != nil {
			t.Fatalf("seed accounts(%s): %v", accountID, err)
		}
		if _, err := sqlDB.ExecContext(ctx,
			`INSERT INTO bots (id, account_id, name, instructions, models, placement, approval_mode, memory_on, version, created_at)
			 VALUES ($1, $2, $3, '', '{}'::jsonb, 'cloud', 'ask', false, 1, $4) ON CONFLICT (id) DO NOTHING`,
			botID, accountID, "Bot "+accountID, now,
		); err != nil {
			t.Fatalf("seed bots(%s): %v", botID, err)
		}
		if _, err := sqlDB.ExecContext(ctx,
			`INSERT INTO runs (id, account_id, bot_id, conversation_id, origin, status, fence, started_at)
			 VALUES ($1, $2, $3, '01J0CONV000000000000000001', 'chat', 'running', 1, $4) ON CONFLICT (id) DO NOTHING`,
			runID, accountID, botID, now,
		); err != nil {
			t.Fatalf("seed runs(%s): %v", runID, err)
		}
		return
	}

	if _, err := sqlDB.ExecContext(ctx,
		`INSERT OR IGNORE INTO bots (id, account_id, name, instructions, models, placement, approval_mode, memory_on, version, created_at)
		 VALUES (?, ?, ?, '', '{}', 'local', 'ask', 0, 1, ?)`,
		botID, accountID, "Bot "+accountID, now,
	); err != nil {
		t.Fatalf("seed sqlite bots(%s): %v", botID, err)
	}
	if _, err := sqlDB.ExecContext(ctx,
		`INSERT OR IGNORE INTO runs (id, account_id, bot_id, conversation_id, origin, status, fence, started_at)
		 VALUES (?, ?, ?, '01J0CONV000000000000000001', 'chat', 'running', 1, ?)`,
		runID, accountID, botID, now,
	); err != nil {
		t.Fatalf("seed sqlite runs(%s): %v", runID, err)
	}
}

func ptr(s string) *string { return &s }

func TestAC1_ReposPassPortConformanceAndTenantIsolation(t *testing.T) {
	baseTime := time.Date(2026, 12, 10, 14, 0, 0, 0, time.UTC)

	for _, h := range testDialects(t) {
		h := h
		t.Run(h.name, func(t *testing.T) {
			t.Run("ApprovalRepo_conformance", func(t *testing.T) {
				conformance.RunRepoSuite(t, func(t *testing.T) conformance.RepoFixture[approvals.Approval] {
					clk := fakes.NewFakeClock(baseTime)
					store, sqlDB := h.open(t, approvals.WithClock(clk))
					seedApprovalFKParents(t, h.dialect, sqlDB, conformance.AcmeAccountID, "01J0BOTALPHA00000000000001", "01J0RUNALPHA00000000000001")
					seedApprovalFKParents(t, h.dialect, sqlDB, conformance.GlobexAccountID, "01J0BOTBETA000000000000001", "01J0RUNBETA000000000000001")
					return conformance.RepoFixture[approvals.Approval]{
						Repo:         store.Approvals(),
						Tx:           store,
						FilterKey:    "summary",
						TenantScoped: true,
						NewItem: func(id, label string) approvals.Approval {
							return approvals.Approval{
								ID:         id,
								RunID:      "01J0RUNALPHA00000000000001",
								ToolCallID: "01J0TC00000000000000000001",
								Kind:       "email.send",
								Summary:    label,
								Detail:     approvals.JSONBytes(`{"to":"ops@acme.test"}`),
								Status:     approvals.ApprovalStatusOpen,
								CreatedAt:  baseTime,
							}
						},
						IDOf:    func(a approvals.Approval) string { return a.ID },
						LabelOf: func(a approvals.Approval) string { return a.Summary },
					}
				})
			})

			t.Run("PolicyRuleRepo_conformance_and_versioned_CAS", func(t *testing.T) {
				conformance.RunRepoSuite(t, func(t *testing.T) conformance.RepoFixture[approvals.PolicyRule] {
					clk := fakes.NewFakeClock(baseTime)
					store, _ := h.open(t, approvals.WithClock(clk))
					return conformance.RepoFixture[approvals.PolicyRule]{
						Repo:         store.PolicyRules(),
						Tx:           store,
						FilterKey:    "rule_id",
						TenantScoped: true,
						NewItem: func(id, label string) approvals.PolicyRule {
							return approvals.PolicyRule{
								ID:                id,
								Scope:             "account",
								RuleID:            label,
								WhenCEL:           `kind == "email.send"`,
								Then:              "ask",
								Reason:            ptr("confirm outbound mail"),
								GrantedOnKindCard: false,
								Version:           1,
							}
						},
						IDOf:    func(p approvals.PolicyRule) string { return p.ID },
						LabelOf: func(p approvals.PolicyRule) string { return p.RuleID },
					}
				})

				conformance.RunVersionedRepoSuite(t, func(t *testing.T) conformance.VersionedRepoFixture[approvals.PolicyRule] {
					clk := fakes.NewFakeClock(baseTime)
					store, _ := h.open(t, approvals.WithClock(clk))
					return conformance.VersionedRepoFixture[approvals.PolicyRule]{
						Repo:         store.PolicyRules(),
						Tx:           store,
						TenantScoped: true,
						NewItem: func(id, label string, version int64) approvals.PolicyRule {
							return approvals.PolicyRule{
								ID:                id,
								Scope:             "bot",
								RuleID:            label,
								WhenCEL:           `kind == "shell.exec"`,
								Then:              "deny",
								Reason:            ptr("policy cas test"),
								GrantedOnKindCard: version%2 == 0,
								Version:           version,
							}
						},
						IDOf:      func(p approvals.PolicyRule) string { return p.ID },
						LabelOf:   func(p approvals.PolicyRule) string { return p.RuleID },
						VersionOf: func(p approvals.PolicyRule) int64 { return p.Version },
					}
				})
			})

			t.Run("AuditEventRepo_conformance", func(t *testing.T) {
				conformance.RunRepoSuite(t, func(t *testing.T) conformance.RepoFixture[approvals.AuditEvent] {
					clk := fakes.NewFakeClock(baseTime)
					store, _ := h.open(t, approvals.WithClock(clk))
					return conformance.RepoFixture[approvals.AuditEvent]{
						Repo:         store.AuditEvents(),
						Tx:           store,
						FilterKey:    "action",
						TenantScoped: true,
						NewItem: func(id, label string) approvals.AuditEvent {
							return approvals.AuditEvent{
								ID:       id,
								At:       baseTime,
								Actor:    "owner@acme.test",
								Action:   label,
								Kind:     ptr("email.send"),
								Target:   ptr("ops@acme.test"),
								Outcome:  "allow",
								HashPrev: approvals.GenesisHash,
								Hash:     strings.Repeat("a", 64),
							}
						},
						IDOf:    func(e approvals.AuditEvent) string { return e.ID },
						LabelOf: func(e approvals.AuditEvent) string { return e.Action },
					}
				})
			})

			t.Run("InTx_Answer_Filters_and_Logging", func(t *testing.T) {
				var logBuf bytes.Buffer
				logger := slog.New(slog.NewJSONHandler(&logBuf, nil))
				clk := fakes.NewFakeClock(baseTime)
				store, sqlDB := h.open(t, approvals.WithClock(clk), approvals.WithLogger(logger))
				seedApprovalFKParents(t, h.dialect, sqlDB, "acc_acme", "01J0BOTACME000000000000001", "01J0RUNACME000000000000001")

				ctx := ports.WithAccount(context.Background(), "acc_acme")
				otherCtx := ports.WithAccount(context.Background(), "acc_other")

				// Rollback on error leaves zero rows.
				sentinelErr := errors.New("abort tx")
				err := store.InTx(ctx, func(txCtx context.Context) error {
					if err := store.PolicyRules().Put(txCtx, approvals.PolicyRule{
						ID:      "01J0RULEABORT0000000000001",
						Scope:   "account",
						RuleID:  "should-rollback",
						WhenCEL: "true",
						Then:    "deny",
						Version: 1,
					}); err != nil {
						return err
					}
					return sentinelErr
				})
				if !errors.Is(err, sentinelErr) {
					t.Fatalf("InTx rollback err = %v, want %v", err, sentinelErr)
				}
				if _, err := store.PolicyRules().Get(ctx, "01J0RULEABORT0000000000001"); !errors.Is(err, ports.ErrNotFound) {
					t.Fatalf("rolled-back rule Get err = %v, want ErrNotFound", err)
				}

				// Nested InTx commits cleanly.
				if err := store.InTx(ctx, func(txCtx context.Context) error {
					return store.InTx(txCtx, func(innerCtx context.Context) error {
						return store.PolicyRules().Put(innerCtx, approvals.PolicyRule{
							ID:                "01J0RULEALLOW0000000000001",
							Scope:             "bot",
							RuleID:            "allow-email",
							WhenCEL:           `kind == "email.send"`,
							Then:              "allow",
							GrantedOnKindCard: true,
							Version:           1,
						})
					})
				}); err != nil {
					t.Fatalf("nested InTx: %v", err)
				}

				// Filter PolicyRule by reserved keyword column `"then"` and boolean.
				page, err := store.PolicyRules().List(ctx, ports.ListOpts{
					Filter: map[string]string{
						"scope":                "bot",
						"then":                 "allow",
						"granted_on_kind_card": "true",
					},
				})
				if err != nil {
					t.Fatalf("PolicyRules.List filtered: %v", err)
				}
				if len(page.Items) != 1 || page.Items[0].ID != "01J0RULEALLOW0000000000001" {
					t.Fatalf("PolicyRules.List filtered = %+v, want 1 matching rule", page.Items)
				}

				// Atomic ApprovalRepo.Answer: open -> answered, double answer -> ErrConflict.
				ap := approvals.Approval{
					ID:         "01J0APPR000000000000000001",
					RunID:      "01J0RUNACME000000000000001",
					ToolCallID: "01J0TC00000000000000000001",
					Kind:       "email.send",
					Summary:    "Send quarterly update",
					Detail:     approvals.JSONBytes(`{"to":"board@acme.test"}`),
					Status:     approvals.ApprovalStatusOpen,
				}
				if err := store.Approvals().Put(ctx, ap); err != nil {
					t.Fatalf("Approvals.Put: %v", err)
				}
				if _, err := store.Approvals().Answer(otherCtx, ap.ID, "allow_once", "01J0USR0000000000000000002", baseTime); !errors.Is(err, ports.ErrNotFound) {
					t.Fatalf("cross-tenant Answer err = %v, want ErrNotFound", err)
				}
				answered, err := store.Approvals().Answer(ctx, ap.ID, "allow_once", "01J0USR0000000000000000001", baseTime.Add(time.Minute))
				if err != nil {
					t.Fatalf("Approvals.Answer: %v", err)
				}
				if answered.Status != approvals.ApprovalStatusAnswered || answered.Answer == nil || *answered.Answer != "allow_once" {
					t.Fatalf("answered approval = %+v, want status=answered answer=allow_once", answered)
				}
				if _, err := store.Approvals().Answer(ctx, ap.ID, "deny", "01J0USR0000000000000000001", baseTime.Add(2*time.Minute)); !errors.Is(err, ports.ErrConflict) {
					t.Fatalf("double Answer err = %v, want ErrConflict", err)
				}

				// Verify structured log line format.
				var logRec map[string]any
				if err := json.Unmarshal(bytes.TrimSpace(logBuf.Bytes()), &logRec); err != nil {
					t.Fatalf("unmarshal log line (%q): %v", logBuf.String(), err)
				}
				if logRec["msg"] != "db.db_approvals" || logRec["account_id"] != "acc_acme" || logRec["outcome"] != "approval_answered" {
					t.Fatalf("unexpected structured log record: %+v", logRec)
				}
			})
		})
	}
}

func TestAC2_AuditChainVerifyDetectsTamper(t *testing.T) {
	baseTime := time.Date(2026, 12, 10, 15, 0, 0, 123456000, time.UTC)

	for _, h := range testDialects(t) {
		h := h
		t.Run(h.name, func(t *testing.T) {
			clk := fakes.NewFakeClock(baseTime)
			store, sqlDB := h.open(t, approvals.WithClock(clk))
			chain := store.AuditChain()

			ctxA := ports.WithAccount(context.Background(), "acc_acme")
			ctxB := ports.WithAccount(context.Background(), "acc_beta")

			// Empty account chain verifies cleanly.
			if err := chain.Verify(ctxA, "acc_acme"); err != nil {
				t.Fatalf("Verify empty chain: %v", err)
			}

			// Append 20 sequential rows for acc_acme.
			appended := make([]approvals.AuditEvent, 0, 20)
			for i := 0; i < 20; i++ {
				clk.Advance(time.Millisecond)
				ev, err := chain.Append(ctxA, approvals.AuditEvent{
					Actor:   "owner@acme.test",
					BotID:   ptr("01J0BOTACME000000000000001"),
					RunID:   ptr("01J0RUNACME000000000000001"),
					Action:  fmt.Sprintf("tool.exec.%02d", i),
					Kind:    ptr("email.send"),
					Target:  ptr(fmt.Sprintf("user-%02d@acme.test", i)),
					RuleID:  ptr("rule-default"),
					Outcome: "allow",
				})
				if err != nil {
					t.Fatalf("Append[%d]: %v", i, err)
				}
				if i == 0 && ev.HashPrev != approvals.GenesisHash {
					t.Fatalf("row 0 HashPrev = %q, want genesis", ev.HashPrev)
				}
				if i > 0 && ev.HashPrev != appended[i-1].Hash {
					t.Fatalf("row %d HashPrev = %q, want prev Hash %q", i, ev.HashPrev, appended[i-1].Hash)
				}
				if i > 0 && ev.ID <= appended[i-1].ID {
					t.Fatalf("row %d ID %q is not strictly > prev ID %q", i, ev.ID, appended[i-1].ID)
				}
				appended = append(appended, ev)
			}

			// Concurrent appends on an independent account (acc_beta) must not fork.
			var wg sync.WaitGroup
			errCh := make(chan error, 8)
			for g := 0; g < 8; g++ {
				wg.Add(1)
				go func(idx int) {
					defer wg.Done()
					_, err := chain.Append(ctxB, approvals.AuditEvent{
						Actor:   "bot:beta",
						Action:  fmt.Sprintf("concurrent.%d", idx),
						Outcome: "allow",
					})
					if err != nil {
						errCh <- err
					}
				}(g)
			}
			wg.Wait()
			close(errCh)
			for err := range errCh {
				t.Fatalf("concurrent Append on acc_beta: %v", err)
			}

			// Both chains verify cleanly.
			if err := chain.Verify(ctxA, "acc_acme"); err != nil {
				t.Fatalf("Verify acc_acme (20 rows): %v", err)
			}
			if err := chain.Verify(ctxB, "acc_beta"); err != nil {
				t.Fatalf("Verify acc_beta (8 concurrent rows): %v", err)
			}

			// Cross-tenant Verify is refused with ErrNotFound.
			if err := chain.Verify(ctxB, "acc_acme"); !errors.Is(err, ports.ErrNotFound) {
				t.Fatalf("cross-tenant Verify err = %v, want ErrNotFound", err)
			}

			// Tamper case 1: mutate one field in row #10 via raw SQL.
			tamperID := appended[10].ID
			query := "UPDATE audit_events SET outcome = 'deny' WHERE id = ?"
			if h.dialect == approvals.DialectPostgres {
				query = "UPDATE audit_events SET outcome = 'deny' WHERE id = $1"
			}
			if _, err := sqlDB.ExecContext(context.Background(), query, tamperID); err != nil {
				t.Fatalf("raw tamper UPDATE: %v", err)
			}
			err := chain.Verify(ctxA, "acc_acme")
			if !errors.Is(err, approvals.ErrAuditChainBroken) {
				t.Fatalf("Verify after outcome tamper = %v, want ErrAuditChainBroken", err)
			}
			var verifyErr *approvals.ChainVerifyError
			if !errors.As(err, &verifyErr) || verifyErr.EventID != tamperID || verifyErr.Index != 10 {
				t.Fatalf("Verify error details = %+v, want event_id=%s index=10", verifyErr, tamperID)
			}

			// Restore row #10 and confirm acc_beta was unaffected and acc_acme verifies again.
			restoreQuery := "UPDATE audit_events SET outcome = 'allow' WHERE id = ?"
			if h.dialect == approvals.DialectPostgres {
				restoreQuery = "UPDATE audit_events SET outcome = 'allow' WHERE id = $1"
			}
			if _, err := sqlDB.ExecContext(context.Background(), restoreQuery, tamperID); err != nil {
				t.Fatalf("restore UPDATE: %v", err)
			}
			if err := chain.Verify(ctxA, "acc_acme"); err != nil {
				t.Fatalf("Verify after restore: %v", err)
			}
			if err := chain.Verify(ctxB, "acc_beta"); err != nil {
				t.Fatalf("Verify acc_beta unaffected: %v", err)
			}

			// Tamper case 2: delete middle row #5 -> breaks link at row #6.
			deleteQuery := "DELETE FROM audit_events WHERE id = ?"
			if h.dialect == approvals.DialectPostgres {
				deleteQuery = "DELETE FROM audit_events WHERE id = $1"
			}
			if _, err := sqlDB.ExecContext(context.Background(), deleteQuery, appended[5].ID); err != nil {
				t.Fatalf("raw tamper DELETE: %v", err)
			}
			err = chain.Verify(ctxA, "acc_acme")
			if !errors.Is(err, approvals.ErrAuditChainBroken) {
				t.Fatalf("Verify after middle-row delete = %v, want ErrAuditChainBroken", err)
			}
			verifyErr = nil
			if !errors.As(err, &verifyErr) || verifyErr.EventID != appended[6].ID || verifyErr.Reason != "hash_prev mismatch" {
				t.Fatalf("Verify delete error = %+v, want event_id=%s hash_prev mismatch", verifyErr, appended[6].ID)
			}
		})
	}
}

func TestAC3_MigrationsIdempotent(t *testing.T) {
	ctx := context.Background()

	t.Run("sqlite_migrations_idempotent", func(t *testing.T) {
		dbFile := filepath.Join(t.TempDir(), "idempotent-bot.db")
		runner, err := migrate.OpenBot(ctx, dbFile)
		if err != nil {
			t.Fatalf("OpenBot: %v", err)
		}
		defer func() { _ = runner.Close() }()

		first, err := runner.Up(ctx)
		if err != nil {
			t.Fatalf("first Up: %v", err)
		}
		if len(first.Applied) == 0 {
			t.Fatalf("first Up applied 0 migrations, want >= 1")
		}
		second, err := runner.Up(ctx)
		if err != nil {
			t.Fatalf("second Up: %v", err)
		}
		if len(second.Applied) != 0 || second.Pending != 0 {
			t.Fatalf("second Up = %+v, want 0 applied and 0 pending", second)
		}
	})

	if baseDSN, ok := resolvePostgresBaseDSN(t); ok {
		t.Run("postgres_migrations_idempotent", func(t *testing.T) {
			tempDSN := createTempPostgresDB(t, baseDSN)
			runner, err := migrate.OpenCloud(ctx, tempDSN)
			if err != nil {
				t.Fatalf("OpenCloud: %v", err)
			}
			defer func() { _ = runner.Close() }()

			first, err := runner.Up(ctx)
			if err != nil {
				t.Fatalf("first cloud Up: %v", err)
			}
			if len(first.Applied) < 4 {
				t.Fatalf("first cloud Up applied %d migrations, want >= 4", len(first.Applied))
			}

			second, err := runner.Up(ctx)
			if err != nil {
				t.Fatalf("second cloud Up: %v", err)
			}
			if len(second.Applied) != 0 || second.Pending != 0 {
				t.Fatalf("second cloud Up = %+v, want 0 applied and 0 pending", second)
			}

			// Re-executing 0004_approvals_audit.sql statements directly must also be idempotent.
			sqlDB, err := sql.Open("pgx", tempDSN)
			if err != nil {
				t.Fatalf("sql.Open pgx: %v", err)
			}
			defer func() { _ = sqlDB.Close() }()

			indexes := []string{
				"idx_approvals_account_status",
				"idx_policy_rules_account_scope",
				"idx_audit_events_account_id_id",
			}
			for _, idx := range indexes {
				var count int
				if err := sqlDB.QueryRowContext(ctx,
					"SELECT count(*) FROM pg_indexes WHERE schemaname = 'public' AND indexname = $1", idx,
				).Scan(&count); err != nil {
					t.Fatalf("query pg_indexes(%s): %v", idx, err)
				}
				if count != 1 {
					t.Fatalf("expected index %s to exist once, got %d", idx, count)
				}
			}
		})
	} else if requirePostgresInTests {
		t.Fatalf("postgres is required with -tags db")
	}
}

func TestAC4_CrossTenantReadReturnsNotFound(t *testing.T) {
	baseTime := time.Date(2026, 12, 10, 16, 0, 0, 0, time.UTC)

	for _, h := range testDialects(t) {
		h := h
		t.Run(h.name, func(t *testing.T) {
			clk := fakes.NewFakeClock(baseTime)
			store, sqlDB := h.open(t, approvals.WithClock(clk))
			seedApprovalFKParents(t, h.dialect, sqlDB, "acc_acme", "01J0BOTACME000000000000001", "01J0RUNACME000000000000001")
			seedApprovalFKParents(t, h.dialect, sqlDB, "acc_other", "01J0BOTOTHR000000000000001", "01J0RUNOTHR000000000000001")

			ctxAcme := ports.WithAccount(context.Background(), "acc_acme")
			ctxOther := ports.WithAccount(context.Background(), "acc_other")

			// Seed one row in every table under acc_acme.
			ap := approvals.Approval{
				ID:         "01J0APPRACME00000000000001",
				RunID:      "01J0RUNACME000000000000001",
				ToolCallID: "01J0TCACME0000000000000001",
				Kind:       "email.send",
				Summary:    "Secret acme approval",
				Detail:     approvals.JSONBytes(`{"subject":"confidential"}`),
				Status:     approvals.ApprovalStatusOpen,
			}
			if err := store.Approvals().Put(ctxAcme, ap); err != nil {
				t.Fatalf("Put approval: %v", err)
			}

			rule := approvals.PolicyRule{
				ID:      "01J0RULEACME00000000000001",
				Scope:   "account",
				RuleID:  "acme-only-rule",
				WhenCEL: `kind == "email.send"`,
				Then:    "ask",
				Version: 1,
			}
			if err := store.PolicyRules().Put(ctxAcme, rule); err != nil {
				t.Fatalf("Put policy rule: %v", err)
			}

			ev, err := store.AuditChain().Append(ctxAcme, approvals.AuditEvent{
				Actor:   "owner@acme.test",
				Action:  "policy.allow",
				Outcome: "allow",
			})
			if err != nil {
				t.Fatalf("Append audit event: %v", err)
			}

			// Cross-tenant Get -> ErrNotFound across all 3 tables.
			if _, err := store.Approvals().Get(ctxOther, ap.ID); !errors.Is(err, ports.ErrNotFound) {
				t.Fatalf("Approvals.Get cross-tenant = %v, want ErrNotFound", err)
			}
			if _, err := store.PolicyRules().Get(ctxOther, rule.ID); !errors.Is(err, ports.ErrNotFound) {
				t.Fatalf("PolicyRules.Get cross-tenant = %v, want ErrNotFound", err)
			}
			if _, err := store.AuditEvents().Get(ctxOther, ev.ID); !errors.Is(err, ports.ErrNotFound) {
				t.Fatalf("AuditEvents.Get cross-tenant = %v, want ErrNotFound", err)
			}

			// Cross-tenant List -> 0 rows across all 3 tables.
			if page, err := store.Approvals().List(ctxOther, ports.ListOpts{}); err != nil || len(page.Items) != 0 {
				t.Fatalf("Approvals.List cross-tenant = (%d, %v), want (0, nil)", len(page.Items), err)
			}
			if page, err := store.PolicyRules().List(ctxOther, ports.ListOpts{}); err != nil || len(page.Items) != 0 {
				t.Fatalf("PolicyRules.List cross-tenant = (%d, %v), want (0, nil)", len(page.Items), err)
			}
			if page, err := store.AuditEvents().List(ctxOther, ports.ListOpts{}); err != nil || len(page.Items) != 0 {
				t.Fatalf("AuditEvents.List cross-tenant = (%d, %v), want (0, nil)", len(page.Items), err)
			}

			// Cross-tenant Delete -> ErrNotFound, and acc_acme rows remain intact.
			if err := store.Approvals().Delete(ctxOther, ap.ID); !errors.Is(err, ports.ErrNotFound) {
				t.Fatalf("Approvals.Delete cross-tenant = %v, want ErrNotFound", err)
			}
			if err := store.PolicyRules().Delete(ctxOther, rule.ID); !errors.Is(err, ports.ErrNotFound) {
				t.Fatalf("PolicyRules.Delete cross-tenant = %v, want ErrNotFound", err)
			}
			if err := store.AuditEvents().Delete(ctxOther, ev.ID); !errors.Is(err, ports.ErrNotFound) {
				t.Fatalf("AuditEvents.Delete cross-tenant = %v, want ErrNotFound", err)
			}

			// Cross-tenant Put / PutIfVersion with colliding PK -> ErrConflict without mutating acc_acme.
			apHijack := ap
			apHijack.AccountID = ""
			apHijack.RunID = "01J0RUNOTHR000000000000001"
			apHijack.Summary = "hijacked"
			if err := store.Approvals().Put(ctxOther, apHijack); !errors.Is(err, ports.ErrConflict) {
				t.Fatalf("Approvals.Put cross-tenant = %v, want ErrConflict", err)
			}
			ruleHijack := rule
			ruleHijack.AccountID = ""
			ruleHijack.RuleID = "hijacked"
			if err := store.PolicyRules().Put(ctxOther, ruleHijack); !errors.Is(err, ports.ErrConflict) {
				t.Fatalf("PolicyRules.Put cross-tenant = %v, want ErrConflict", err)
			}
			if err := store.PolicyRules().PutIfVersion(ctxOther, ruleHijack, 1); !errors.Is(err, ports.ErrConflict) {
				t.Fatalf("PolicyRules.PutIfVersion cross-tenant = %v, want ErrConflict", err)
			}
			evHijack := ev
			evHijack.AccountID = ""
			evHijack.Outcome = "hijacked"
			if err := store.AuditEvents().Put(ctxOther, evHijack); !errors.Is(err, ports.ErrConflict) {
				t.Fatalf("AuditEvents.Put cross-tenant = %v, want ErrConflict", err)
			}

			// Missing account context -> ErrMissingAccount.
			noAcct := context.Background()
			if _, err := store.Approvals().Get(noAcct, ap.ID); !errors.Is(err, ports.ErrMissingAccount) {
				t.Fatalf("Approvals.Get missing account = %v, want ErrMissingAccount", err)
			}
			if _, err := store.AuditChain().Append(noAcct, approvals.AuditEvent{Actor: "x", Action: "y", Outcome: "allow"}); !errors.Is(err, ports.ErrMissingAccount) {
				t.Fatalf("AuditChain.Append missing account = %v, want ErrMissingAccount", err)
			}

			// Original acc_acme rows remain completely untouched.
			gotAp, err := store.Approvals().Get(ctxAcme, ap.ID)
			if err != nil || gotAp.Summary != "Secret acme approval" {
				t.Fatalf("acc_acme approval mutated: %+v, err=%v", gotAp, err)
			}
			gotRule, err := store.PolicyRules().Get(ctxAcme, rule.ID)
			if err != nil || gotRule.RuleID != "acme-only-rule" {
				t.Fatalf("acc_acme rule mutated: %+v, err=%v", gotRule, err)
			}
			if err := store.AuditChain().Verify(ctxAcme, "acc_acme"); err != nil {
				t.Fatalf("acc_acme audit chain broken: %v", err)
			}
		})
	}
}
