// Ticket: DB-BOTS
package bots

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"io/fs"
	"log/slog"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/hugo-ai/hugo/db"
	"github.com/hugo-ai/hugo/internal/store/migrate"
	"github.com/hugo-ai/hugo/pkg/ports"
	"github.com/hugo-ai/hugo/pkg/ports/core/conformance"
	"github.com/hugo-ai/hugo/pkg/ports/core/fakes"
)

const (
	acmeBotID          = "01J0ACMEBOT000000000000001"
	globexBotID        = "01J0GLBXBOT000000000000002"
	acmeChannelID      = "01J0ACMECHN000000000000001"
	globexChannelID    = "01J0GLBXCHN000000000000002"
	acmeConversationID = "01J0ACMECNV000000000000001"
	globexConvID       = "01J0GLBXCNV000000000000002"
	acmeRunID          = "01J0ACMERUN000000000000001"
	globexRunID        = "01J0GLBXRUN000000000000002"
)

func strPtr(s string) *string { return &s }
func intPtr(i int) *int       { return &i }

type dialectRunner struct {
	name     string
	dialect  Dialect
	newStore func(t *testing.T) *Store
}

func openTestSQLite(t *testing.T, opts ...Option) (*Store, string) {
	t.Helper()
	ctx := context.Background()
	dbFile := filepath.Join(t.TempDir(), "hugo-bots.db")

	runner, err := migrate.OpenBot(ctx, dbFile)
	if err != nil {
		t.Fatalf("migrate.OpenBot: %v", err)
	}
	if _, err := runner.Up(ctx); err != nil {
		_ = runner.Close()
		t.Fatalf("migrate.Up (bot): %v", err)
	}
	_ = runner.Close()

	st, err := Open(ctx, DialectSQLite, dbFile, opts...)
	if err != nil {
		t.Fatalf("bots.Open(sqlite): %v", err)
	}
	t.Cleanup(func() { _ = st.Close() })
	return st, dbFile
}

func activeDialects(t *testing.T) []dialectRunner {
	t.Helper()
	clk := fakes.NewFakeClock(time.Date(2026, 12, 12, 10, 0, 0, 0, time.UTC))
	runners := []dialectRunner{
		{
			name:    "sqlite",
			dialect: DialectSQLite,
			newStore: func(t *testing.T) *Store {
				t.Helper()
				st, _ := openTestSQLite(t, WithClock(clk))
				return st
			},
		},
	}
	if postgresEnabled() {
		pg := openTestPostgres(t, WithClock(clk))
		runners = append(runners, dialectRunner{
			name:    "postgres",
			dialect: DialectPostgres,
			newStore: func(t *testing.T) *Store {
				t.Helper()
				pg.reset(t)
				return pg.store
			},
		})
	}
	return runners
}

func seedParentBot(t *testing.T, st *Store, accountID, botID string) {
	t.Helper()
	ctx := ports.WithAccount(context.Background(), accountID)
	if err := st.Bots().Put(ctx, Bot{
		ID:           botID,
		Name:         "parent-bot-" + botID[len(botID)-3:],
		Instructions: "standing instructions",
		Models:       JSON(`{"main":"hugo/smart"}`),
		Placement:    "host",
		ApprovalMode: "auto",
		MemoryOn:     true,
		Version:      1,
	}); err != nil {
		t.Fatalf("seed parent bot %s: %v", botID, err)
	}
}

func seedParentChannel(t *testing.T, st *Store, accountID, chID string) {
	t.Helper()
	ctx := ports.WithAccount(context.Background(), accountID)
	if err := st.Channels().Put(ctx, Channel{
		ID:      chID,
		Name:    "channel-" + chID[len(chID)-3:],
		Routing: "lead",
		Version: 1,
	}); err != nil {
		t.Fatalf("seed parent channel %s: %v", chID, err)
	}
}

func seedParentConversation(t *testing.T, st *Store, accountID, botID, convID string) {
	t.Helper()
	seedParentBot(t, st, accountID, botID)
	ctx := ports.WithAccount(context.Background(), accountID)
	if err := st.Conversations().Put(ctx, Conversation{
		ID:    convID,
		BotID: strPtr(botID),
		Kind:  "direct",
		Title: strPtr("parent-conv"),
	}); err != nil {
		t.Fatalf("seed parent conversation %s: %v", convID, err)
	}
}

func seedParentRun(t *testing.T, st *Store, accountID, botID, convID, runID string) {
	t.Helper()
	seedParentConversation(t, st, accountID, botID, convID)
	ctx := ports.WithAccount(context.Background(), accountID)
	if err := st.Runs().Put(ctx, Run{
		ID:             runID,
		BotID:          botID,
		ConversationID: convID,
		Origin:         "person",
		Status:         "running",
		Fence:          1,
	}); err != nil {
		t.Fatalf("seed parent run %s: %v", runID, err)
	}
}

// TestAC1_ConformanceSuitePostgresAndSQLite verifies AC-1:
// Given the migration is applied, when the conformance suite runs on Postgres
// (-tags db) and on SQLite, then every case passes on both.
func TestAC1_ConformanceSuitePostgresAndSQLite(t *testing.T) {
	for _, d := range activeDialects(t) {
		t.Run(d.name, func(t *testing.T) {
			t.Run("BotRepo", func(t *testing.T) {
				conformance.RunRepoSuite(t, func(t *testing.T) conformance.RepoFixture[Bot] {
					st := d.newStore(t)
					return conformance.RepoFixture[Bot]{
						Repo: st.Bots(),
						Tx:   st,
						NewItem: func(id, label string) Bot {
							return Bot{
								ID:           id,
								Name:         label,
								Instructions: "be helpful",
								Models:       JSON(`{"main":"hugo/smart"}`),
								Placement:    "host",
								ApprovalMode: "auto",
								MemoryOn:     true,
								Version:      1,
							}
						},
						IDOf:         func(b Bot) string { return b.ID },
						LabelOf:      func(b Bot) string { return b.Name },
						FilterKey:    "name",
						TenantScoped: true,
					}
				})
				conformance.RunVersionedRepoSuite(t, func(t *testing.T) conformance.VersionedRepoFixture[Bot] {
					st := d.newStore(t)
					return conformance.VersionedRepoFixture[Bot]{
						Repo: st.Bots(),
						Tx:   st,
						NewItem: func(id, label string, version int64) Bot {
							return Bot{
								ID:           id,
								Name:         label,
								Instructions: "be helpful",
								Models:       JSON(`{"main":"hugo/smart"}`),
								Placement:    "host",
								ApprovalMode: "auto",
								MemoryOn:     true,
								Version:      version,
							}
						},
						IDOf:         func(b Bot) string { return b.ID },
						LabelOf:      func(b Bot) string { return b.Name },
						VersionOf:    func(b Bot) int64 { return b.Version },
						TenantScoped: true,
					}
				})
			})

			t.Run("BotGrantRepo", func(t *testing.T) {
				conformance.RunRepoSuite(t, func(t *testing.T) conformance.RepoFixture[BotGrant] {
					st := d.newStore(t)
					seedParentBot(t, st, conformance.AcmeAccountID, acmeBotID)
					return conformance.RepoFixture[BotGrant]{
						Repo: st.BotGrants(),
						Tx:   st,
						NewItem: func(id, label string) BotGrant {
							return BotGrant{
								ID:    id,
								BotID: acmeBotID,
								Kind:  "skill",
								Ref:   label,
							}
						},
						IDOf:         func(g BotGrant) string { return g.ID },
						LabelOf:      func(g BotGrant) string { return g.Ref },
						FilterKey:    "ref",
						TenantScoped: true,
					}
				})
			})

			t.Run("ChannelRepo", func(t *testing.T) {
				conformance.RunRepoSuite(t, func(t *testing.T) conformance.RepoFixture[Channel] {
					st := d.newStore(t)
					return conformance.RepoFixture[Channel]{
						Repo: st.Channels(),
						Tx:   st,
						NewItem: func(id, label string) Channel {
							return Channel{
								ID:      id,
								Name:    label,
								Routing: "lead",
								Version: 1,
							}
						},
						IDOf:         func(c Channel) string { return c.ID },
						LabelOf:      func(c Channel) string { return c.Name },
						FilterKey:    "name",
						TenantScoped: true,
					}
				})
				conformance.RunVersionedRepoSuite(t, func(t *testing.T) conformance.VersionedRepoFixture[Channel] {
					st := d.newStore(t)
					return conformance.VersionedRepoFixture[Channel]{
						Repo: st.Channels(),
						Tx:   st,
						NewItem: func(id, label string, version int64) Channel {
							return Channel{
								ID:      id,
								Name:    label,
								Routing: "auto",
								Version: version,
							}
						},
						IDOf:         func(c Channel) string { return c.ID },
						LabelOf:      func(c Channel) string { return c.Name },
						VersionOf:    func(c Channel) int64 { return c.Version },
						TenantScoped: true,
					}
				})
			})

			t.Run("ConversationRepo", func(t *testing.T) {
				conformance.RunRepoSuite(t, func(t *testing.T) conformance.RepoFixture[Conversation] {
					st := d.newStore(t)
					seedParentBot(t, st, conformance.AcmeAccountID, acmeBotID)
					return conformance.RepoFixture[Conversation]{
						Repo: st.Conversations(),
						Tx:   st,
						NewItem: func(id, label string) Conversation {
							return Conversation{
								ID:    id,
								BotID: strPtr(acmeBotID),
								Kind:  "direct",
								Title: strPtr(label),
							}
						},
						IDOf: func(c Conversation) string { return c.ID },
						LabelOf: func(c Conversation) string {
							if c.Title == nil {
								return ""
							}
							return *c.Title
						},
						FilterKey:    "title",
						TenantScoped: true,
					}
				})
			})

			t.Run("MessageRepo", func(t *testing.T) {
				conformance.RunRepoSuite(t, func(t *testing.T) conformance.RepoFixture[Message] {
					st := d.newStore(t)
					seedParentConversation(t, st, conformance.AcmeAccountID, acmeBotID, acmeConversationID)
					return conformance.RepoFixture[Message]{
						Repo: st.Messages(),
						Tx:   st,
						NewItem: func(id, label string) Message {
							return Message{
								ID:             id,
								ConversationID: acmeConversationID,
								Role:           label,
								Blocks:         JSON(`[{"kind":"text","text":"hello"}]`),
							}
						},
						IDOf:         func(m Message) string { return m.ID },
						LabelOf:      func(m Message) string { return m.Role },
						FilterKey:    "role",
						TenantScoped: true,
					}
				})
			})

			t.Run("RunRepo", func(t *testing.T) {
				conformance.RunRepoSuite(t, func(t *testing.T) conformance.RepoFixture[Run] {
					st := d.newStore(t)
					seedParentConversation(t, st, conformance.AcmeAccountID, acmeBotID, acmeConversationID)
					usage := JSON(`{"input_tokens":10,"output_tokens":20}`)
					return conformance.RepoFixture[Run]{
						Repo: st.Runs(),
						Tx:   st,
						NewItem: func(id, label string) Run {
							return Run{
								ID:             id,
								BotID:          acmeBotID,
								ConversationID: acmeConversationID,
								Origin:         "person",
								Status:         label,
								Fence:          7,
								Usage:          &usage,
							}
						},
						IDOf:         func(r Run) string { return r.ID },
						LabelOf:      func(r Run) string { return r.Status },
						FilterKey:    "status",
						TenantScoped: true,
					}
				})
			})

			t.Run("ToolCallRepo", func(t *testing.T) {
				conformance.RunRepoSuite(t, func(t *testing.T) conformance.RepoFixture[ToolCall] {
					st := d.newStore(t)
					seedParentRun(t, st, conformance.AcmeAccountID, acmeBotID, acmeConversationID, acmeRunID)
					return conformance.RepoFixture[ToolCall]{
						Repo: st.ToolCalls(),
						Tx:   st,
						NewItem: func(id, label string) ToolCall {
							return ToolCall{
								ID:         id,
								RunID:      acmeRunID,
								Tool:       "files.read",
								Kind:       "builtin",
								Args:       JSON(`{"path":"README.md"}`),
								Decision:   label,
								DurationMS: intPtr(42),
							}
						},
						IDOf:         func(tc ToolCall) string { return tc.ID },
						LabelOf:      func(tc ToolCall) string { return tc.Decision },
						FilterKey:    "decision",
						TenantScoped: true,
					}
				})
			})

			t.Run("AssignmentRepo", func(t *testing.T) {
				conformance.RunRepoSuite(t, func(t *testing.T) conformance.RepoFixture[Assignment] {
					st := d.newStore(t)
					return conformance.RepoFixture[Assignment]{
						Repo: st.Assignments(),
						Tx:   st,
						NewItem: func(id, label string) Assignment {
							return Assignment{
								ID:        id,
								RootID:    acmeRunID,
								Depth:     1,
								Origin:    "person",
								Requester: JSON(`{"kind":"user","id":"u1"}`),
								Assignee:  JSON(`{"kind":"bot","id":"b1"}`),
								Brief:     "summarize pipeline",
								Mode:      "work",
								Status:    label,
							}
						},
						IDOf:         func(a Assignment) string { return a.ID },
						LabelOf:      func(a Assignment) string { return a.Status },
						FilterKey:    "status",
						TenantScoped: true,
					}
				})
			})

			t.Run("MemoryFileRepo", func(t *testing.T) {
				conformance.RunRepoSuite(t, func(t *testing.T) conformance.RepoFixture[MemoryFile] {
					st := d.newStore(t)
					return conformance.RepoFixture[MemoryFile]{
						Repo: st.MemoryFiles().ForBot(acmeBotID),
						Tx:   st,
						NewItem: func(id, label string) MemoryFile {
							return MemoryFile{
								BotID:   acmeBotID,
								Path:    id,
								Content: label,
								Rev:     1,
							}
						},
						IDOf:         func(mf MemoryFile) string { return mf.Path },
						LabelOf:      func(mf MemoryFile) string { return mf.Content },
						FilterKey:    "",
						TenantScoped: true,
					}
				})
				conformance.RunVersionedRepoSuite(t, func(t *testing.T) conformance.VersionedRepoFixture[MemoryFile] {
					st := d.newStore(t)
					return conformance.VersionedRepoFixture[MemoryFile]{
						Repo: st.MemoryFiles().ForBot(acmeBotID),
						Tx:   st,
						NewItem: func(id, label string, version int64) MemoryFile {
							return MemoryFile{
								BotID:   acmeBotID,
								Path:    id,
								Content: label,
								Rev:     version,
							}
						},
						IDOf:         func(mf MemoryFile) string { return mf.Path },
						LabelOf:      func(mf MemoryFile) string { return mf.Content },
						VersionOf:    func(mf MemoryFile) int64 { return mf.Rev },
						TenantScoped: true,
					}
				})
			})

			t.Run("MemoryJournalRepo", func(t *testing.T) {
				conformance.RunRepoSuite(t, func(t *testing.T) conformance.RepoFixture[MemoryJournal] {
					st := d.newStore(t)
					return conformance.RepoFixture[MemoryJournal]{
						Repo: st.MemoryJournal(),
						Tx:   st,
						NewItem: func(id, label string) MemoryJournal {
							return MemoryJournal{
								ID:     id,
								BotID:  acmeBotID,
								Path:   "MEMORY.md",
								Before: strPtr("old fact"),
								After:  strPtr("new fact"),
								Actor:  label,
							}
						},
						IDOf:         func(mj MemoryJournal) string { return mj.ID },
						LabelOf:      func(mj MemoryJournal) string { return mj.Actor },
						FilterKey:    "actor",
						TenantScoped: true,
					}
				})
			})

			t.Run("ChannelMemberRepoAndTypedHelpers", func(t *testing.T) {
				st := d.newStore(t)
				acmeCtx := ports.WithAccount(context.Background(), conformance.AcmeAccountID)
				globexCtx := ports.WithAccount(context.Background(), conformance.GlobexAccountID)

				seedParentBot(t, st, conformance.AcmeAccountID, acmeBotID)
				seedParentChannel(t, st, conformance.AcmeAccountID, acmeChannelID)

				// Composite PK CRUD + idempotent upsert + pagination + ReplaceForChannel.
				m1 := ChannelMember{ChannelID: acmeChannelID, MemberKind: "bot", MemberID: acmeBotID}
				m2 := ChannelMember{ChannelID: acmeChannelID, MemberKind: "user", MemberID: "01J0USER000000000000000001"}
				m3 := ChannelMember{ChannelID: acmeChannelID, MemberKind: "user", MemberID: "01J0USER000000000000000002"}

				if err := st.ChannelMembers().Put(acmeCtx, m1); err != nil {
					t.Fatalf("Put m1: %v", err)
				}
				if err := st.ChannelMembers().Put(acmeCtx, m1); err != nil {
					t.Fatalf("idempotent Put m1: %v", err)
				}
				if err := st.ChannelMembers().Put(acmeCtx, m2); err != nil {
					t.Fatalf("Put m2: %v", err)
				}
				if err := st.ChannelMembers().Put(acmeCtx, m3); err != nil {
					t.Fatalf("Put m3: %v", err)
				}

				gotM1, err := st.ChannelMembers().Get(acmeCtx, m1.Key())
				if err != nil || gotM1.MemberID != m1.MemberID || gotM1.AccountID != conformance.AcmeAccountID {
					t.Fatalf("Get m1 mismatch: got=%+v err=%v", gotM1, err)
				}

				// Pagination with limit 2 across 3 members.
				p1, err := st.ChannelMembers().List(acmeCtx, ports.ListOpts{Limit: 2})
				if err != nil || len(p1.Items) != 2 || p1.NextCursor == "" {
					t.Fatalf("ChannelMembers page 1: items=%d cursor=%q err=%v", len(p1.Items), p1.NextCursor, err)
				}
				p2, err := st.ChannelMembers().List(acmeCtx, ports.ListOpts{Limit: 2, Cursor: p1.NextCursor})
				if err != nil || len(p2.Items) != 1 || p2.NextCursor != "" {
					t.Fatalf("ChannelMembers page 2: items=%d cursor=%q err=%v", len(p2.Items), p2.NextCursor, err)
				}

				// ReplaceForChannel atomically swaps member set.
				if err := st.ChannelMembers().ReplaceForChannel(acmeCtx, acmeChannelID, []ChannelMember{m2}); err != nil {
					t.Fatalf("ReplaceForChannel: %v", err)
				}
				listCh, err := st.ChannelMembers().ListByChannel(acmeCtx, acmeChannelID)
				if err != nil || len(listCh) != 1 || listCh[0].MemberID != m2.MemberID {
					t.Fatalf("ListByChannel after replace: got=%+v err=%v", listCh, err)
				}
				if err := st.ChannelMembers().ReplaceForChannel(globexCtx, acmeChannelID, nil); !errors.Is(err, ports.ErrNotFound) {
					t.Fatalf("cross-tenant ReplaceForChannel: want ErrNotFound, got %v", err)
				}
				if err := st.ChannelMembers().Delete(acmeCtx, m2.Key()); err != nil {
					t.Fatalf("Delete m2: %v", err)
				}
				if err := st.ChannelMembers().Delete(acmeCtx, m2.Key()); !errors.Is(err, ports.ErrNotFound) {
					t.Fatalf("second Delete m2: want ErrNotFound, got %v", err)
				}

				// ReplaceForBot + soft-delete bot with child grants/conversations/runs.
				g1 := BotGrant{ID: "01J0GRNT000000000000000001", BotID: acmeBotID, Kind: "mcp", Ref: "github"}
				g2 := BotGrant{ID: "01J0GRNT000000000000000002", BotID: acmeBotID, Kind: "skill", Ref: "triage"}
				if err := st.BotGrants().ReplaceForBot(acmeCtx, acmeBotID, []BotGrant{g1, g2}); err != nil {
					t.Fatalf("ReplaceForBot: %v", err)
				}
				grants, err := st.BotGrants().ListByBot(acmeCtx, acmeBotID)
				if err != nil || len(grants) != 2 {
					t.Fatalf("ListByBot: got=%d err=%v", len(grants), err)
				}
				if err := st.BotGrants().ReplaceForBot(globexCtx, acmeBotID, nil); !errors.Is(err, ports.ErrNotFound) {
					t.Fatalf("cross-tenant ReplaceForBot: want ErrNotFound, got %v", err)
				}

				// MemoryFiles composite key + path_prefix LIKE wildcard escaping.
				files := []MemoryFile{
					{BotID: acmeBotID, Path: "MEMORY.md", Content: "index", Rev: 1},
					{BotID: acmeBotID, Path: "memory/2026_01.md", Content: "jan", Rev: 1},
					{BotID: acmeBotID, Path: "memory/2026X01.md", Content: "trap", Rev: 1},
				}
				for _, mf := range files {
					if err := st.MemoryFiles().Put(acmeCtx, mf); err != nil {
						t.Fatalf("MemoryFiles.Put %s: %v", mf.Path, err)
					}
				}
				gotMF, err := st.MemoryFiles().Get(acmeCtx, MemoryFileKey(acmeBotID, "memory/2026_01.md"))
				if err != nil || gotMF.Content != "jan" {
					t.Fatalf("MemoryFiles.Get composite: got=%+v err=%v", gotMF, err)
				}
				prefPage, err := st.MemoryFiles().List(acmeCtx, ports.ListOpts{
					Filter: map[string]string{"bot_id": acmeBotID, "path_prefix": "memory/2026_"},
				})
				if err != nil || len(prefPage.Items) != 1 || prefPage.Items[0].Path != "memory/2026_01.md" {
					t.Fatalf("path_prefix underscore escape failed: items=%+v err=%v", prefPage.Items, err)
				}

				// Nested savepoint rollback leaves outer transaction intact.
				if err := st.InTx(acmeCtx, func(outerCtx context.Context) error {
					if err := st.Channels().Put(outerCtx, Channel{ID: "01J0OUTER00000000000000001", Name: "outer", Routing: "lead", Version: 1}); err != nil {
						return err
					}
					_ = st.InTx(outerCtx, func(innerCtx context.Context) error {
						if err := st.Channels().Put(innerCtx, Channel{ID: "01J0INNER00000000000000001", Name: "inner", Routing: "lead", Version: 1}); err != nil {
							return err
						}
						return errors.New("abort inner savepoint")
					})
					return nil
				}); err != nil {
					t.Fatalf("outer InTx failed: %v", err)
				}
				if _, err := st.Channels().Get(acmeCtx, "01J0OUTER00000000000000001"); err != nil {
					t.Fatalf("outer row missing after inner rollback: %v", err)
				}
				if _, err := st.Channels().Get(acmeCtx, "01J0INNER00000000000000001"); !errors.Is(err, ports.ErrNotFound) {
					t.Fatalf("inner rolled-back row leaked: err=%v", err)
				}

				// Soft-deleting a bot with child bot_grants succeeds cleanly.
				if err := st.Bots().Delete(acmeCtx, acmeBotID); err != nil {
					t.Fatalf("soft-delete bot with child grants: %v", err)
				}
				if _, err := st.Bots().Get(acmeCtx, acmeBotID); !errors.Is(err, ports.ErrNotFound) {
					t.Fatalf("Get soft-deleted bot: want ErrNotFound, got %v", err)
				}
			})
		})
	}
}

// TestAC2_CrossTenantReadReturnsErrNotFound verifies AC-2:
// Given a context for account globex, when a repository reads an acme row by id,
// then it returns ports.ErrNotFound (across all 11 tables on SQLite and Postgres).
func TestAC2_CrossTenantReadReturnsErrNotFound(t *testing.T) {
	for _, d := range activeDialects(t) {
		t.Run(d.name, func(t *testing.T) {
			st := d.newStore(t)
			acmeCtx := ports.WithAccount(context.Background(), conformance.AcmeAccountID)
			globexCtx := ports.WithAccount(context.Background(), conformance.GlobexAccountID)
			noAcct := context.Background()

			// Seed one row in EVERY one of the 11 tables under acme.
			bot := Bot{
				ID: acmeBotID, Name: "atlas", Instructions: "acme secret", Models: JSON(`{"main":"hugo/smart"}`),
				Placement: "host", ApprovalMode: "auto", MemoryOn: true, Version: 1,
			}
			grant := BotGrant{ID: "01J0ACMEGRNT00000000000001", BotID: acmeBotID, Kind: "mcp", Ref: "acme-crm"}
			ch := Channel{ID: acmeChannelID, Name: "ops", Routing: "lead", Version: 1}
			member := ChannelMember{ChannelID: acmeChannelID, MemberKind: "bot", MemberID: acmeBotID}
			conv := Conversation{ID: acmeConversationID, BotID: strPtr(acmeBotID), ChannelID: strPtr(acmeChannelID), Kind: "channel", Title: strPtr("incident")}
			msg := Message{ID: "01J0ACMEMSG000000000000001", ConversationID: acmeConversationID, Role: "user", Blocks: JSON(`[{"kind":"text","text":"secret"}]`)}
			run := Run{ID: acmeRunID, BotID: acmeBotID, ConversationID: acmeConversationID, Origin: "person", Status: "done", Fence: 1}
			tc := ToolCall{ID: "01J0ACMETC0000000000000001", RunID: acmeRunID, Tool: "shell", Kind: "builtin", Args: JSON(`{"cmd":"ls"}`), Decision: "allow"}
			asg := Assignment{
				ID: "01J0ACMEASG000000000000001", RootID: acmeRunID, Depth: 1, Origin: "person",
				Requester: JSON(`{"kind":"user"}`), Assignee: JSON(`{"kind":"bot"}`),
				Brief: "do work", Mode: "work", Status: "open",
			}
			mf := MemoryFile{BotID: acmeBotID, Path: "MEMORY.md", Content: "acme notes", Rev: 1}
			mj := MemoryJournal{ID: "01J0ACMEMJ0000000000000001", BotID: acmeBotID, Path: "MEMORY.md", Before: strPtr("a"), After: strPtr("b"), Actor: "owner"}

			if err := st.Bots().Put(acmeCtx, bot); err != nil {
				t.Fatalf("seed bot: %v", err)
			}
			if err := st.BotGrants().Put(acmeCtx, grant); err != nil {
				t.Fatalf("seed grant: %v", err)
			}
			if err := st.Channels().Put(acmeCtx, ch); err != nil {
				t.Fatalf("seed channel: %v", err)
			}
			if err := st.ChannelMembers().Put(acmeCtx, member); err != nil {
				t.Fatalf("seed channel_member: %v", err)
			}
			if err := st.Conversations().Put(acmeCtx, conv); err != nil {
				t.Fatalf("seed conversation: %v", err)
			}
			if err := st.Messages().Put(acmeCtx, msg); err != nil {
				t.Fatalf("seed message: %v", err)
			}
			if err := st.Runs().Put(acmeCtx, run); err != nil {
				t.Fatalf("seed run: %v", err)
			}
			if err := st.ToolCalls().Put(acmeCtx, tc); err != nil {
				t.Fatalf("seed tool_call: %v", err)
			}
			if err := st.Assignments().Put(acmeCtx, asg); err != nil {
				t.Fatalf("seed assignment: %v", err)
			}
			if err := st.MemoryFiles().Put(acmeCtx, mf); err != nil {
				t.Fatalf("seed memory_file: %v", err)
			}
			if err := st.MemoryJournal().Put(acmeCtx, mj); err != nil {
				t.Fatalf("seed memory_journal: %v", err)
			}

			// 1. Every cross-tenant Get (globex reading acme row by ID) MUST return ports.ErrNotFound.
			assertNotFound := func(label string, err error) {
				t.Helper()
				if !errors.Is(err, ports.ErrNotFound) {
					t.Errorf("%s: want ports.ErrNotFound, got %v", label, err)
				}
			}
			_, err := st.Bots().Get(globexCtx, bot.ID)
			assertNotFound("bots.Get", err)
			_, err = st.BotGrants().Get(globexCtx, grant.ID)
			assertNotFound("bot_grants.Get", err)
			_, err = st.Channels().Get(globexCtx, ch.ID)
			assertNotFound("channels.Get", err)
			_, err = st.ChannelMembers().Get(globexCtx, member.Key())
			assertNotFound("channel_members.Get", err)
			_, err = st.Conversations().Get(globexCtx, conv.ID)
			assertNotFound("conversations.Get", err)
			_, err = st.Messages().Get(globexCtx, msg.ID)
			assertNotFound("messages.Get", err)
			_, err = st.Runs().Get(globexCtx, run.ID)
			assertNotFound("runs.Get", err)
			_, err = st.ToolCalls().Get(globexCtx, tc.ID)
			assertNotFound("tool_calls.Get", err)
			_, err = st.Assignments().Get(globexCtx, asg.ID)
			assertNotFound("assignments.Get", err)
			_, err = st.MemoryFiles().Get(globexCtx, mf.Key())
			assertNotFound("memory_files.Get", err)
			_, err = st.MemoryJournal().Get(globexCtx, mj.ID)
			assertNotFound("memory_journal.Get", err)

			// 2. Every cross-tenant Delete MUST return ports.ErrNotFound.
			assertNotFound("bots.Delete", st.Bots().Delete(globexCtx, bot.ID))
			assertNotFound("bot_grants.Delete", st.BotGrants().Delete(globexCtx, grant.ID))
			assertNotFound("channels.Delete", st.Channels().Delete(globexCtx, ch.ID))
			assertNotFound("channel_members.Delete", st.ChannelMembers().Delete(globexCtx, member.Key()))
			assertNotFound("conversations.Delete", st.Conversations().Delete(globexCtx, conv.ID))
			assertNotFound("messages.Delete", st.Messages().Delete(globexCtx, msg.ID))
			assertNotFound("runs.Delete", st.Runs().Delete(globexCtx, run.ID))
			assertNotFound("tool_calls.Delete", st.ToolCalls().Delete(globexCtx, tc.ID))
			assertNotFound("assignments.Delete", st.Assignments().Delete(globexCtx, asg.ID))
			assertNotFound("memory_files.Delete", st.MemoryFiles().Delete(globexCtx, mf.Key()))
			assertNotFound("memory_journal.Delete", st.MemoryJournal().Delete(globexCtx, mj.ID))

			// 3. Cross-tenant parent FK attachment MUST fail closed with ports.ErrNotFound.
			assertNotFound("bot_grants cross-tenant parent Put", st.BotGrants().Put(globexCtx, BotGrant{
				ID: "01J0GLBXNEWGRNT00000000001", BotID: acmeBotID, Kind: "skill", Ref: "hijack",
			}))
			assertNotFound("channel_members cross-tenant parent Put", st.ChannelMembers().Put(globexCtx, ChannelMember{
				ChannelID: acmeChannelID, MemberKind: "user", MemberID: "01J0GLBXUSER00000000000001",
			}))
			assertNotFound("conversations cross-tenant bot Put", st.Conversations().Put(globexCtx, Conversation{
				ID: "01J0GLBXNEWCNV000000000001", BotID: strPtr(acmeBotID), Kind: "direct",
			}))
			assertNotFound("messages cross-tenant conv Put", st.Messages().Put(globexCtx, Message{
				ID: "01J0GLBXNEWMSG000000000001", ConversationID: acmeConversationID, Role: "user", Blocks: JSON(`[]`),
			}))
			assertNotFound("runs cross-tenant bot Put", st.Runs().Put(globexCtx, Run{
				ID: "01J0GLBXNEWRUN000000000001", BotID: acmeBotID, ConversationID: acmeConversationID, Origin: "person", Status: "queued",
			}))
			assertNotFound("tool_calls cross-tenant run Put", st.ToolCalls().Put(globexCtx, ToolCall{
				ID: "01J0GLBXNEWTC0000000000001", RunID: acmeRunID, Tool: "shell", Kind: "builtin", Args: JSON(`{}`), Decision: "allow",
			}))

			// 4. Cross-tenant Put colliding on PK MUST return ports.ErrConflict without altering acme.
			assertConflict := func(label string, err error) {
				t.Helper()
				if !errors.Is(err, ports.ErrConflict) {
					t.Errorf("%s: want ports.ErrConflict, got %v", label, err)
				}
			}
			assertConflict("bots cross-tenant PK Put", st.Bots().Put(globexCtx, Bot{
				ID: bot.ID, Name: "hijacked", Instructions: "bad", Models: JSON(`{}`), Placement: "host", ApprovalMode: "auto",
			}))
			assertConflict("channels cross-tenant PK Put", st.Channels().Put(globexCtx, Channel{
				ID: ch.ID, Name: "hijacked", Routing: "lead",
			}))
			assertConflict("memory_files cross-tenant PK Put", st.MemoryFiles().Put(globexCtx, MemoryFile{
				BotID: mf.BotID, Path: mf.Path, Content: "poisoned", Rev: 9,
			}))
			assertConflict("memory_journal cross-tenant PK Put", st.MemoryJournal().Put(globexCtx, MemoryJournal{
				ID: mj.ID, BotID: mj.BotID, Path: mj.Path, Actor: "attacker",
			}))

			// 5. Missing account context MUST refuse with ports.ErrMissingAccount.
			if _, err := st.Bots().Get(noAcct, bot.ID); !errors.Is(err, ports.ErrMissingAccount) {
				t.Errorf("Get without account: want ErrMissingAccount, got %v", err)
			}
			if _, err := st.MemoryFiles().List(noAcct, ports.ListOpts{}); !errors.Is(err, ports.ErrMissingAccount) {
				t.Errorf("MemoryFiles.List without account: want ErrMissingAccount, got %v", err)
			}

			// 6. Verify acme rows remain completely intact.
			gotBot, err := st.Bots().Get(acmeCtx, bot.ID)
			if err != nil || gotBot.Name != "atlas" {
				t.Fatalf("acme bot corrupted: got=%+v err=%v", gotBot, err)
			}
			gotMF, err := st.MemoryFiles().Get(acmeCtx, mf.Key())
			if err != nil || gotMF.Content != "acme notes" {
				t.Fatalf("acme memory_file corrupted: got=%+v err=%v", gotMF, err)
			}
		})
	}
}

// TestAC3_MigrationIdempotentRerun verifies AC-3:
// Given the migration runs twice, when it finishes, then no error is raised
// and the schema is unchanged.
func TestAC3_MigrationIdempotentRerun(t *testing.T) {
	t.Run("sqlite", func(t *testing.T) {
		ctx := context.Background()
		dbFile := filepath.Join(t.TempDir(), "idempotent.db")

		runner, err := migrate.OpenBot(ctx, dbFile)
		if err != nil {
			t.Fatalf("migrate.OpenBot: %v", err)
		}
		defer runner.Close()

		first, err := runner.Up(ctx)
		if err != nil {
			t.Fatalf("first Up: %v", err)
		}
		if len(first.Applied) == 0 {
			t.Fatalf("first Up applied 0 migrations")
		}
		before := snapshotSQLiteSchema(t, dbFile)

		second, err := runner.Up(ctx)
		if err != nil {
			t.Fatalf("second Up: %v", err)
		}
		if len(second.Applied) != 0 {
			t.Fatalf("second Up applied %d migrations, want 0", len(second.Applied))
		}

		// Also re-execute raw bot/0001_bot.sql -- +goose Up DDL directly.
		rawBytes, err := fs.ReadFile(db.BotMigrations(), "0001_bot.sql")
		if err != nil {
			t.Fatalf("read embedded 0001_bot.sql: %v", err)
		}
		upSQL := extractGooseUpSQL(t, string(rawBytes))

		rawDB, err := sql.Open("sqlite", dbFile)
		if err != nil {
			t.Fatalf("sql.Open sqlite: %v", err)
		}
		defer rawDB.Close()
		if _, err := rawDB.ExecContext(ctx, upSQL); err != nil {
			t.Fatalf("re-execute 0001_bot.sql Up DDL failed: %v", err)
		}

		after := snapshotSQLiteSchema(t, dbFile)
		if before != after {
			t.Fatalf("sqlite schema changed after re-running migration:\nBEFORE:\n%s\nAFTER:\n%s", before, after)
		}
	})

	if postgresEnabled() {
		t.Run("postgres", func(t *testing.T) {
			runPostgresMigrationIdempotencyCheck(t)
		})
	}
}

// TestAC4_CleanCheckoutContractsAndDialectParity verifies AC-4:
// Constructor validation, DSN redaction, ULID auto-generation, invalid input
// rejection, filter allowlisting, and structured db.db_bots logging without
// content or secret leakage.
func TestAC4_CleanCheckoutContractsAndDialectParity(t *testing.T) {
	ctx := context.Background()

	// Invalid dialect / empty DSN / nil DB checks.
	if _, err := Open(ctx, Dialect("mysql"), "dsn"); !errors.Is(err, ports.ErrInvalidInput) {
		t.Fatalf("Open invalid dialect: want ErrInvalidInput, got %v", err)
	}
	if _, err := Open(ctx, DialectSQLite, "   "); !errors.Is(err, ports.ErrInvalidInput) {
		t.Fatalf("Open empty dsn: want ErrInvalidInput, got %v", err)
	}
	if _, err := New(nil, DialectSQLite); !errors.Is(err, ports.ErrInvalidInput) {
		t.Fatalf("New nil gorm.DB: want ErrInvalidInput, got %v", err)
	}
	if _, err := NewFromSQL(nil, DialectSQLite); !errors.Is(err, ports.ErrInvalidInput) {
		t.Fatalf("NewFromSQL nil sql.DB: want ErrInvalidInput, got %v", err)
	}

	// Postgres and SQLite open failures MUST redact DSN credentials.
	const secretPass = "super-secret-pg-password-999"
	_, pgErr := Open(ctx, DialectPostgres, "postgres://hugo:"+secretPass+"@127.0.0.1:1/hugo?sslmode=disable")
	if pgErr == nil {
		t.Fatalf("expected error connecting to closed port")
	}
	if strings.Contains(pgErr.Error(), secretPass) {
		t.Fatalf("Open postgres error leaked password: %v", pgErr)
	}
	_, sqErr := Open(ctx, DialectSQLite, "file://hugo:"+secretPass+"@localhost/nonexistent-dir-hugo/bot.db")
	if sqErr == nil {
		t.Fatalf("expected error opening invalid sqlite userinfo URI")
	}
	if strings.Contains(sqErr.Error(), secretPass) {
		t.Fatalf("Open sqlite userinfo error leaked dsn secret: %v", sqErr)
	}
	_, sqQueryErr := Open(ctx, DialectSQLite, "file:/nonexistent-dir-hugo/bot.db?password="+secretPass)
	if sqQueryErr == nil {
		t.Fatalf("expected error opening nonexistent sqlite URI with query secret")
	}
	if strings.Contains(sqQueryErr.Error(), secretPass) {
		t.Fatalf("Open sqlite query error leaked dsn secret: %v", sqQueryErr)
	}

	// Structured db.db_bots logging check: required fields present, content absent.
	var logBuf syncBuffer
	logHandler := slog.NewJSONHandler(&logBuf, &slog.HandlerOptions{Level: slog.LevelInfo})
	clk := fakes.NewFakeClock(time.Date(2026, 12, 12, 12, 0, 0, 0, time.UTC))
	st, _ := openTestSQLite(t, WithClock(clk), WithLogger(slog.New(logHandler)))

	acmeCtx := ports.WithAccount(ctx, conformance.AcmeAccountID)
	const sensitiveInstruction = "TOP-SECRET-BOT-PROMPT-DO-NOT-LOG"
	if err := st.Bots().Put(acmeCtx, Bot{
		Name:         "auto-id-bot",
		Instructions: sensitiveInstruction,
		Models:       JSON(`{"main":"hugo/smart"}`),
		Placement:    "host",
		ApprovalMode: "auto",
		MemoryOn:     true,
	}); err != nil {
		t.Fatalf("Put bot with auto-generated ULID: %v", err)
	}

	page, err := st.Bots().List(acmeCtx, ports.ListOpts{Filter: map[string]string{"memory_on": "true"}})
	if err != nil || len(page.Items) != 1 {
		t.Fatalf("List after auto-ULID Put: items=%d err=%v", len(page.Items), err)
	}
	if len(page.Items[0].ID) != 26 {
		t.Fatalf("auto-generated ID length = %d (%q), want 26-char ULID", len(page.Items[0].ID), page.Items[0].ID)
	}

	// Verify db.db_bots structured log fields and zero content leakage.
	logText := logBuf.String()
	if strings.Contains(logText, sensitiveInstruction) {
		t.Fatalf("db.db_bots log leaked bot instructions:\n%s", logText)
	}
	foundEvent := false
	for _, line := range strings.Split(strings.TrimSpace(logText), "\n") {
		var rec map[string]any
		if json.Unmarshal([]byte(line), &rec) == nil && rec["msg"] == "db.db_bots" {
			foundEvent = true
			for _, key := range []string{"account_id", "bot_id", "run_id", "outcome"} {
				if _, ok := rec[key]; !ok {
					t.Errorf("db.db_bots log line missing required field %q: %s", key, line)
				}
			}
		}
	}
	if !foundEvent {
		t.Fatalf("expected db.db_bots structured log event in:\n%s", logText)
	}

	// Validation: unknown filter key, invalid cursor, invalid JSON, oversized ULID.
	if _, err := st.Bots().List(acmeCtx, ports.ListOpts{Filter: map[string]string{"1=1; DROP TABLE bots;--": "x"}}); !errors.Is(err, ports.ErrInvalidInput) {
		t.Fatalf("unknown filter key: want ErrInvalidInput, got %v", err)
	}
	if _, err := st.Bots().List(acmeCtx, ports.ListOpts{Cursor: "%%%invalid-base64%%%"}); !errors.Is(err, ports.ErrInvalidInput) {
		t.Fatalf("invalid cursor: want ErrInvalidInput, got %v", err)
	}
	if err := st.Bots().Put(acmeCtx, Bot{
		ID: "01J0BADJSON000000000000001", Name: "bad", Instructions: "x", Models: JSON(`{not-json`), Placement: "host", ApprovalMode: "auto",
	}); !errors.Is(err, ports.ErrInvalidInput) {
		t.Fatalf("invalid JSON Models: want ErrInvalidInput, got %v", err)
	}
	if err := st.Bots().Put(acmeCtx, Bot{
		ID: strings.Repeat("A", 27), Name: "too-long", Instructions: "x", Models: JSON(`{}`), Placement: "host", ApprovalMode: "auto",
	}); !errors.Is(err, ports.ErrInvalidInput) {
		t.Fatalf("27-char ULID: want ErrInvalidInput, got %v", err)
	}
	if err := st.MemoryFiles().Put(acmeCtx, MemoryFile{
		BotID: "bad:bot", Path: "MEMORY.md", Content: "x",
	}); !errors.Is(err, ports.ErrInvalidInput) {
		t.Fatalf("colon in memory_files.bot_id: want ErrInvalidInput, got %v", err)
	}
	if err := st.ChannelMembers().Put(acmeCtx, ChannelMember{
		ChannelID: acmeChannelID, MemberKind: "bad:kind", MemberID: acmeBotID,
	}); !errors.Is(err, ports.ErrInvalidInput) {
		t.Fatalf("colon in channel_members.member_kind: want ErrInvalidInput, got %v", err)
	}

	// Immutable created_at preservation on BotRepo.Put upsert.
	origBot := page.Items[0]
	clk.Advance(2 * time.Hour)
	if err := st.Bots().Put(acmeCtx, Bot{
		ID:           origBot.ID,
		Name:         "auto-id-bot-renamed",
		Instructions: "updated",
		Models:       JSON(`{"main":"hugo/smart"}`),
		Placement:    "host",
		ApprovalMode: "auto",
		MemoryOn:     true,
	}); err != nil {
		t.Fatalf("upsert bot: %v", err)
	}
	reloaded, err := st.Bots().Get(acmeCtx, origBot.ID)
	if err != nil {
		t.Fatalf("Get after upsert: %v", err)
	}
	if !reloaded.CreatedAt.Equal(origBot.CreatedAt) {
		t.Fatalf("created_at mutated on upsert: want %v, got %v", origBot.CreatedAt, reloaded.CreatedAt)
	}

	// Nested InTx savepoint commit + partial rollback on SQLite (and Postgres under -tags db).
	assertNestedSavepoints := func(t *testing.T, target *Store) {
		t.Helper()
		const outerID = "01J0SP00000000000000000001"
		const innerCommitID = "01J0SP00000000000000000002"
		const innerAbortID = "01J0SP00000000000000000003"
		err := target.InTx(acmeCtx, func(txCtx context.Context) error {
			if err := target.Bots().Put(txCtx, Bot{ID: outerID, Name: "outer", Instructions: "x", Models: JSON(`{}`), Placement: "host", ApprovalMode: "auto"}); err != nil {
				return err
			}
			if err := target.InTx(txCtx, func(spCtx context.Context) error {
				return target.Bots().Put(spCtx, Bot{ID: innerCommitID, Name: "inner-ok", Instructions: "x", Models: JSON(`{}`), Placement: "host", ApprovalMode: "auto"})
			}); err != nil {
				return err
			}
			innerErr := target.InTx(txCtx, func(spCtx context.Context) error {
				if err := target.Bots().Put(spCtx, Bot{ID: innerAbortID, Name: "inner-abort", Instructions: "x", Models: JSON(`{}`), Placement: "host", ApprovalMode: "auto"}); err != nil {
					return err
				}
				return errors.New("rollback savepoint")
			})
			if innerErr == nil {
				return errors.New("expected inner savepoint error")
			}
			return nil
		})
		if err != nil {
			t.Fatalf("nested InTx: %v", err)
		}
		if _, err := target.Bots().Get(acmeCtx, outerID); err != nil {
			t.Fatalf("outer bot missing: %v", err)
		}
		if _, err := target.Bots().Get(acmeCtx, innerCommitID); err != nil {
			t.Fatalf("committed savepoint bot missing: %v", err)
		}
		if _, err := target.Bots().Get(acmeCtx, innerAbortID); !errors.Is(err, ports.ErrNotFound) {
			t.Fatalf("rolled-back savepoint bot leaked: want ErrNotFound, got %v", err)
		}
	}
	t.Run("nested_savepoints/sqlite", func(t *testing.T) {
		assertNestedSavepoints(t, st)
	})
	if postgresEnabled() {
		t.Run("nested_savepoints/postgres", func(t *testing.T) {
			pg := openTestPostgres(t)
			assertNestedSavepoints(t, pg.store)
		})
	}
}

func extractGooseUpSQL(t *testing.T, content string) string {
	t.Helper()
	upMarker := "-- +goose Up"
	downMarker := "-- +goose Down"
	start := strings.Index(content, upMarker)
	if start < 0 {
		t.Fatalf("missing %q marker in migration", upMarker)
	}
	rest := content[start+len(upMarker):]
	if end := strings.Index(rest, downMarker); end >= 0 {
		rest = rest[:end]
	}
	return strings.TrimSpace(rest)
}

func snapshotSQLiteSchema(t *testing.T, dbFile string) string {
	t.Helper()
	rawDB, err := sql.Open("sqlite", dbFile)
	if err != nil {
		t.Fatalf("open sqlite for snapshot: %v", err)
	}
	defer rawDB.Close()

	rows, err := rawDB.Query(`SELECT type, name, tbl_name, COALESCE(sql, '') FROM sqlite_master WHERE name NOT LIKE 'sqlite_%' ORDER BY type, name`)
	if err != nil {
		t.Fatalf("query sqlite_master: %v", err)
	}
	defer rows.Close()

	var lines []string
	for rows.Next() {
		var typ, name, tbl, ddl string
		if err := rows.Scan(&typ, &name, &tbl, &ddl); err != nil {
			t.Fatalf("scan sqlite_master: %v", err)
		}
		lines = append(lines, typ+"|"+name+"|"+tbl+"|"+ddl)
	}
	if err := rows.Err(); err != nil {
		t.Fatalf("sqlite_master rows err: %v", err)
	}
	sort.Strings(lines)
	return strings.Join(lines, "\n")
}

type syncBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (b *syncBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.Write(p)
}

func (b *syncBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.String()
}
