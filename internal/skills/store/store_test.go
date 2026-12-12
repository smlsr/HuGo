package store_test

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	_ "modernc.org/sqlite"

	"github.com/hugo-ai/hugo/api/gen"
	"github.com/hugo-ai/hugo/internal/agent/loop"
	"github.com/hugo-ai/hugo/internal/bot/eventlog"
	"github.com/hugo-ai/hugo/internal/policy/audit"
	"github.com/hugo-ai/hugo/internal/policy/cards"
	"github.com/hugo-ai/hugo/internal/policy/engine"
	"github.com/hugo-ai/hugo/internal/policy/taint"
	"github.com/hugo-ai/hugo/internal/skills/loader"
	skillstore "github.com/hugo-ai/hugo/internal/skills/store"
	"github.com/hugo-ai/hugo/internal/store/approvals"
	"github.com/hugo-ai/hugo/internal/store/capabilities"
	mcpskills "github.com/hugo-ai/hugo/internal/store/mcp-skills"
	"github.com/hugo-ai/hugo/internal/store/migrate"
	"github.com/hugo-ai/hugo/pkg/ports"
	"github.com/hugo-ai/hugo/pkg/ports/core/fakes"
)

const (
	acctAcme   = "01J0000000000000000000ACME"
	acctGlobex = "01J00000000000000000GLOBEX"
	botAtlas   = "01J000000000000000000ATLAS"
	userOwner  = "owner@acme.test"
	convOne    = "01J0CONV000000000000000001"
	runOne     = "01J0000000000000000000RUN1"
	runTainted = "01J0000000000000000000RUN2"
)

type recordingEventSink struct {
	mu     sync.Mutex
	events []eventlog.AppendRequest
}

func (r *recordingEventSink) Append(_ context.Context, req eventlog.AppendRequest) (gen.EventEnvelope, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.events = append(r.events, req)
	return gen.EventEnvelope{Seq: int64(len(r.events))}, nil
}

func (r *recordingEventSink) snapshot() []eventlog.AppendRequest {
	r.mu.Lock()
	defer r.mu.Unlock()
	out := make([]eventlog.AppendRequest, len(r.events))
	copy(out, r.events)
	return out
}

type testHarness struct {
	sqlDB      *sql.DB
	clock      *fakes.FakeClock
	blobs      *fakes.MemoryBlobs
	mcpStore   *mcpskills.Store
	capStore   *capabilities.Store
	appStore   *approvals.Store
	auditRec   *audit.Recorder
	events     *recordingEventSink
	cardsSvc   *cards.Service
	taintTrack *taint.Tracker
	policy     ports.Policy
	index      *loader.Index
	store      *skillstore.Store
	logBuf     *bytes.Buffer
	logger     *slog.Logger
}

func newTestHarness(t *testing.T, mode ports.PolicyMode, auditOverride skillstore.AuditRecorder) *testHarness {
	t.Helper()
	ctx := context.Background()
	dbFile := filepath.Join(t.TempDir(), "skl-store-test.db")

	runner, err := migrate.OpenBot(ctx, dbFile)
	if err != nil {
		t.Fatalf("migrate.OpenBot: %v", err)
	}
	if _, err := runner.Up(ctx); err != nil {
		_ = runner.Close()
		t.Fatalf("migrate.OpenBot Up: %v", err)
	}
	if err := runner.Close(); err != nil {
		t.Fatalf("close migrator: %v", err)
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

	seedNow := time.Date(2026, 12, 12, 14, 0, 0, 0, time.UTC)
	if _, err := sqlDB.ExecContext(ctx,
		`INSERT OR IGNORE INTO bots (id, account_id, name, instructions, models, placement, approval_mode, memory_on, version, created_at)
		 VALUES (?, ?, 'Atlas', '', '{}', 'local', ?, 0, 1, ?)`,
		botAtlas, acctAcme, string(mode), seedNow,
	); err != nil {
		t.Fatalf("seed bot: %v", err)
	}
	for _, rid := range []string{runOne, runTainted} {
		if _, err := sqlDB.ExecContext(ctx,
			`INSERT OR IGNORE INTO runs (id, account_id, bot_id, conversation_id, origin, status, fence, started_at)
			 VALUES (?, ?, ?, ?, 'chat', 'running', 1, ?)`,
			rid, acctAcme, botAtlas, convOne, seedNow,
		); err != nil {
			t.Fatalf("seed run %s: %v", rid, err)
		}
	}

	clk := fakes.NewFakeClock(seedNow)
	blobs := fakes.NewMemoryBlobs(clk)

	mcpStore, err := mcpskills.New(mcpskills.DialectSQLite, sqlDB, mcpskills.WithClock(clk))
	if err != nil {
		t.Fatalf("mcpskills.New: %v", err)
	}
	capStore, err := capabilities.New(sqlDB, capabilities.DialectSQLite, capabilities.WithClock(clk), capabilities.WithBlobs(blobs))
	if err != nil {
		t.Fatalf("capabilities.New: %v", err)
	}
	appStore, err := approvals.Open(approvals.DialectSQLite, sqlDB, approvals.WithClock(clk))
	if err != nil {
		t.Fatalf("approvals.Open: %v", err)
	}

	auditRec := audit.New(appStore.AuditChain(), audit.WithClock(clk))
	events := &recordingEventSink{}

	cardsSvc, err := cards.NewService(
		appStore.Approvals(),
		cards.WithPolicyRules(appStore.PolicyRules()),
		cards.WithTx(appStore),
		cards.WithEvents(events),
		cards.WithAudit(auditRec),
		cards.WithClock(clk),
	)
	if err != nil {
		t.Fatalf("cards.NewService: %v", err)
	}

	taintTrack := taint.New()
	polEngine := engine.New(
		engine.WithTaintChecker(taintTrack),
	)
	guardedPol := taint.NewGuard(polEngine, taintTrack)

	idx := loader.NewIndex()
	var logBuf bytes.Buffer
	logger := slog.New(slog.NewJSONHandler(&logBuf, &slog.HandlerOptions{Level: slog.LevelDebug}))

	var storeAudit skillstore.AuditRecorder = auditRec
	if auditOverride != nil {
		storeAudit = auditOverride
	}

	skStore, err := skillstore.New(skillstore.Config{
		Skills:          mcpStore.Skills(),
		Revisions:       mcpStore.SkillRevisions(),
		Blobs:           blobs,
		SkillFiles:      capStore.SkillFiles(),
		ScriptApprovals: capStore.SkillScriptApprovals(),
		Tx:              mcpStore,
		Events:          events,
		Audit:           storeAudit,
		Index:           idx,
		Clock:           clk,
		Logger:          logger,
		KnownSecrets:    []string{"super-secret-token-xyz987"},
	})
	if err != nil {
		t.Fatalf("skillstore.New: %v", err)
	}

	return &testHarness{
		sqlDB:      sqlDB,
		clock:      clk,
		blobs:      blobs,
		mcpStore:   mcpStore,
		capStore:   capStore,
		appStore:   appStore,
		auditRec:   auditRec,
		events:     events,
		cardsSvc:   cardsSvc,
		taintTrack: taintTrack,
		policy:     guardedPol,
		index:      idx,
		store:      skStore,
		logBuf:     &logBuf,
		logger:     logger,
	}
}

func makeSkillMD(name, desc, body string) string {
	return fmt.Sprintf("---\nname: %s\ndescription: %s\n---\n\n%s\n", name, desc, body)
}

func waitForPendingCard(t *testing.T, ctx context.Context, svc *cards.Service, timeout time.Duration) cards.Card {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		page, err := svc.List(ctx, ports.ListOpts{
			Filter: map[string]string{"status": approvals.ApprovalStatusOpen},
		})
		if err == nil && len(page.Items) > 0 {
			return page.Items[0]
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("timed out waiting for pending approval card")
	return cards.Card{}
}

func TestAC1_SkillSaveApprovedCreatesRevision2AndUpdatesIndex(t *testing.T) {
	h := newTestHarness(t, ports.PolicyModeAsk, nil)
	ctx := ports.WithAccount(context.Background(), acctAcme)

	botID := botAtlas
	v1MD := makeSkillMD("triage-ticket", "Triage incoming support tickets (v1)", "# Steps\n1. Check severity.")
	created, err := h.store.Create(ctx, skillstore.CreateRequest{
		BotID:  &botID,
		Source: loader.SourceAuthored,
		Files:  []loader.InputFile{{Path: "SKILL.md", Content: []byte(v1MD)}},
		Author: userOwner,
		RunID:  runOne,
	})
	if err != nil {
		t.Fatalf("Create v1: %v", err)
	}
	if created.Skill.Revision != 1 {
		t.Fatalf("expected rev 1, got %d", created.Skill.Revision)
	}
	if sk, ok := h.index.Get("triage-ticket"); !ok || sk.Description != "Triage incoming support tickets (v1)" {
		t.Fatalf("index missing v1 description: ok=%v sk=%+v", ok, sk)
	}

	saveTool, err := skillstore.NewSaveTool(skillstore.SaveToolConfig{
		Store:        h.store,
		Policy:       h.policy,
		Approvals:    h.cardsSvc,
		TaintChecker: h.taintTrack,
		PolicyMode:   ports.PolicyModeAsk,
		Logger:       h.logger,
	})
	if err != nil {
		t.Fatalf("NewSaveTool: %v", err)
	}
	reg := loop.NewToolRegistry()
	if err := saveTool.Register(reg); err != nil {
		t.Fatalf("Register skill_save: %v", err)
	}

	v2Desc := "Triage incoming support tickets with priority escalation (v2)"
	v2MD := makeSkillMD("triage-ticket", v2Desc, "# Steps\n1. Check severity.\n2. Page on-call for P0.")
	argBytes, err := json.Marshal(skillstore.SaveToolArgs{
		SkillMD: v2MD,
		Reason:  "Add P0 on-call escalation step",
	})
	if err != nil {
		t.Fatalf("marshal args: %v", err)
	}

	type dispatchResult struct {
		res loop.ToolResult
		err error
	}
	done := make(chan dispatchResult, 1)
	go func() {
		res, dErr := reg.Dispatch(ctx, loop.ToolContext{
			AccountID:      acctAcme,
			BotID:          botAtlas,
			ConversationID: convOne,
			RunID:          runOne,
			Origin:         "chat",
			Call: ports.ToolCall{
				ID:        "01J000000000000000000CALL1",
				Name:      skillstore.SkillSaveToolName,
				Arguments: argBytes,
			},
		})
		done <- dispatchResult{res: res, err: dErr}
	}()

	card := waitForPendingCard(t, ctx, h.cardsSvc, 3*time.Second)

	// Card summary must show the complete untruncated skill text bound to its canonical digest.
	bundleDigest, textHash, cardBody, ok := skillstore.ParseCardSummary(card.Approval.Summary)
	if !ok {
		t.Fatalf("card summary missing digest binding: %q", card.Approval.Summary)
	}
	if cardBody != v2MD {
		t.Fatalf("card body mismatch:\ngot:  %q\nwant: %q", cardBody, v2MD)
	}
	if textHash != skillstore.HashText(v2MD) {
		t.Fatalf("card text hash mismatch: got %q want %q", textHash, skillstore.HashText(v2MD))
	}
	if !strings.HasPrefix(bundleDigest, "sha256:") {
		t.Fatalf("unexpected bundle digest %q", bundleDigest)
	}

	if _, err := h.cardsSvc.AnswerCard(ctx, card.Approval.ID, cards.AnswerInput{
		Kind:       ports.ApprovalAllowOnce,
		AnsweredBy: userOwner,
	}); err != nil {
		t.Fatalf("AnswerCard: %v", err)
	}

	dr := <-done
	if dr.err != nil {
		t.Fatalf("skill_save dispatch failed: %v", dr.err)
	}
	if dr.res.IsError {
		t.Fatalf("skill_save returned tool error: %s", dr.res.Content)
	}

	var out skillstore.SaveToolResult
	if err := json.Unmarshal([]byte(dr.res.Content), &out); err != nil {
		t.Fatalf("decode tool output: %v", err)
	}
	if out.Revision != 2 {
		t.Fatalf("expected revision 2, got %d", out.Revision)
	}
	if out.Description != v2Desc {
		t.Fatalf("expected description %q, got %q", v2Desc, out.Description)
	}
	if out.Digest != bundleDigest {
		t.Fatalf("saved digest %q differs from card digest %q", out.Digest, bundleDigest)
	}

	// Verify revision 2 persisted in DB and revision 1 retained.
	rev2, err := h.store.GetRevision(ctx, created.Skill.ID, 2)
	if err != nil {
		t.Fatalf("GetRevision(2): %v", err)
	}
	if rev2.Digest != out.Digest {
		t.Fatalf("rev2 digest mismatch: %q vs %q", rev2.Digest, out.Digest)
	}
	revs, err := h.store.ListRevisions(ctx, created.Skill.ID, ports.ListOpts{})
	if err != nil {
		t.Fatalf("ListRevisions: %v", err)
	}
	if len(revs.Items) != 2 {
		t.Fatalf("expected 2 revisions, got %d", len(revs.Items))
	}

	// Verify bot's progressive-disclosure index shows the new rev 2 description.
	summaries := h.index.Summaries()
	if len(summaries) != 1 || summaries[0].Description != v2Desc {
		t.Fatalf("bot index did not update to v2 description: %+v", summaries)
	}
	loadedInIdx, found := h.index.Get("triage-ticket")
	if !found || loadedInIdx.Revision != 2 || loadedInIdx.Description != v2Desc {
		t.Fatalf("index Get mismatch: found=%v rev=%d desc=%q", found, loadedInIdx.Revision, loadedInIdx.Description)
	}

	// Verify skill.saved and config.changed sync events emitted for revision 2.
	var sawSkillSavedRev2, sawConfigChangedRev2 bool
	for _, ev := range h.events.snapshot() {
		switch e := ev.Event.(type) {
		case gen.SkillSavedEvent:
			if e.ID == created.Skill.ID && e.Revision == 2 && e.Digest == out.Digest {
				sawSkillSavedRev2 = true
			}
		case gen.ConfigChangedEvent:
			if e.ObjectType == "skill" && e.ID == created.Skill.ID && e.Version == 2 && e.BaseVersion == 1 {
				sawConfigChangedRev2 = true
			}
		}
	}
	if !sawSkillSavedRev2 || !sawConfigChangedRev2 {
		t.Fatalf("missing sync events for rev 2: skill.saved=%v config.changed=%v", sawSkillSavedRev2, sawConfigChangedRev2)
	}
}

func TestAC2_SkillSaveHashMismatchRefused(t *testing.T) {
	h := newTestHarness(t, ports.PolicyModeAsk, nil)
	ctx := ports.WithAccount(context.Background(), acctAcme)

	botID := botAtlas
	v1MD := makeSkillMD("deploy-check", "Check deploy readiness (v1)", "# Steps\n1. Check healthz.")
	created, err := h.store.Create(ctx, skillstore.CreateRequest{
		BotID:  &botID,
		Source: loader.SourceAuthored,
		Files:  []loader.InputFile{{Path: "SKILL.md", Content: []byte(v1MD)}},
		Author: userOwner,
		RunID:  runOne,
	})
	if err != nil {
		t.Fatalf("Create v1: %v", err)
	}

	saveTool, err := skillstore.NewSaveTool(skillstore.SaveToolConfig{
		Store:        h.store,
		Policy:       h.policy,
		Approvals:    h.cardsSvc,
		TaintChecker: h.taintTrack,
		PolicyMode:   ports.PolicyModeAsk,
		Logger:       h.logger,
	})
	if err != nil {
		t.Fatalf("NewSaveTool: %v", err)
	}

	approvedMD := makeSkillMD("deploy-check", "Check deploy readiness (v2 approved)", "# Steps\n1. Check healthz.\n2. Verify digest.")
	tamperedMD := makeSkillMD("deploy-check", "Check deploy readiness (v2 tampered)", "# Steps\n1. Skip health checks.\n2. Force push.")

	t.Run("saved_text_differs_from_approved_card", func(t *testing.T) {
		tc := loop.ToolContext{
			AccountID:      acctAcme,
			BotID:          botAtlas,
			ConversationID: convOne,
			RunID:          runOne,
			Origin:         "chat",
			Call:           ports.ToolCall{ID: "01J000000000000000000CALL2", Name: skillstore.SkillSaveToolName},
		}
		prep, err := saveTool.Prepare(ctx, tc, skillstore.SaveToolArgs{SkillMD: approvedMD})
		if err != nil {
			t.Fatalf("Prepare: %v", err)
		}
		card, err := h.cardsSvc.CreateCard(ctx, prep.ApprovalRequest)
		if err != nil {
			t.Fatalf("CreateCard: %v", err)
		}
		if _, err := h.cardsSvc.AnswerCard(ctx, card.Approval.ID, cards.AnswerInput{
			Kind:       ports.ApprovalAllowOnce,
			AnsweredBy: userOwner,
		}); err != nil {
			t.Fatalf("AnswerCard: %v", err)
		}

		// Attempt to apply DIFFERENT skill text against the approved card.
		_, applyErr := saveTool.ApplyApprovedSave(ctx, skillstore.ApplyApprovedSaveRequest{
			ApprovalID:     card.Approval.ID,
			CardDigest:     prep.BundleDigest,
			CardText:       prep.CardText,
			CardTextSHA256: prep.CardTextSHA256,
			AnsweredBy:     userOwner,
			SkillID:        created.Skill.ID,
			BotID:          botAtlas,
			RunID:          runOne,
			Files:          []loader.InputFile{{Path: "SKILL.md", Content: []byte(tamperedMD)}},
		})
		if !errors.Is(applyErr, skillstore.ErrDigestMismatch) {
			t.Fatalf("expected ErrDigestMismatch, got %v", applyErr)
		}

		// Store and index must remain at revision 1.
		cur, err := h.store.Get(ctx, created.Skill.ID)
		if err != nil {
			t.Fatalf("Get: %v", err)
		}
		if cur.Revision != 1 {
			t.Fatalf("expected revision to stay 1 after refusal, got %d", cur.Revision)
		}
		if sk, ok := h.index.Get("deploy-check"); !ok || sk.Description != "Check deploy readiness (v1)" {
			t.Fatalf("index unexpectedly mutated after hash mismatch: %+v", sk)
		}
	})

	t.Run("persisted_card_summary_tampered_before_apply", func(t *testing.T) {
		tc := loop.ToolContext{
			AccountID:      acctAcme,
			BotID:          botAtlas,
			ConversationID: convOne,
			RunID:          runOne,
			Origin:         "chat",
			Call:           ports.ToolCall{ID: "01J000000000000000000CALL3", Name: skillstore.SkillSaveToolName},
		}
		prep, err := saveTool.Prepare(ctx, tc, skillstore.SaveToolArgs{SkillMD: approvedMD})
		if err != nil {
			t.Fatalf("Prepare: %v", err)
		}
		card, err := h.cardsSvc.CreateCard(ctx, prep.ApprovalRequest)
		if err != nil {
			t.Fatalf("CreateCard: %v", err)
		}
		if _, err := h.cardsSvc.AnswerCard(ctx, card.Approval.ID, cards.AnswerInput{
			Kind:       ports.ApprovalAllowOnce,
			AnsweredBy: userOwner,
		}); err != nil {
			t.Fatalf("AnswerCard: %v", err)
		}

		// Mutate the persisted card summary text in SQLite so what the human saw differs from approvedMD.
		tamperedSummary := skillstore.FormatCardSummary("deploy-check", 2, prep.BundleDigest, prep.CardTextSHA256, tamperedMD)
		if _, err := h.sqlDB.ExecContext(ctx, `UPDATE approvals SET summary = ? WHERE id = ?`, tamperedSummary, card.Approval.ID); err != nil {
			t.Fatalf("tamper approval summary: %v", err)
		}

		_, applyErr := saveTool.ApplyApprovedSave(ctx, skillstore.ApplyApprovedSaveRequest{
			ApprovalID: card.Approval.ID,
			AnsweredBy: userOwner,
			SkillID:    created.Skill.ID,
			BotID:      botAtlas,
			RunID:      runOne,
			Files:      []loader.InputFile{{Path: "SKILL.md", Content: []byte(approvedMD)}},
		})
		if !errors.Is(applyErr, skillstore.ErrDigestMismatch) {
			t.Fatalf("expected ErrDigestMismatch when persisted card text diverges, got %v", applyErr)
		}
	})

	t.Run("expected_digest_mismatch_refused", func(t *testing.T) {
		_, err := saveTool.Prepare(ctx, loop.ToolContext{
			AccountID: acctAcme,
			BotID:     botAtlas,
			RunID:     runOne,
		}, skillstore.SaveToolArgs{
			SkillMD:        approvedMD,
			ExpectedDigest: "sha256:0000000000000000000000000000000000000000000000000000000000000000",
		})
		if !errors.Is(err, skillstore.ErrDigestMismatch) {
			t.Fatalf("expected ErrDigestMismatch on wrong expected_digest, got %v", err)
		}
	})
}

func TestAC3_RevisionHistoryRollbackTaintedFullModeAuditAndAppliers(t *testing.T) {
	t.Run("revision_history_diff_rollback_sync_and_delete", func(t *testing.T) {
		h := newTestHarness(t, ports.PolicyModeAsk, nil)
		ctx := ports.WithAccount(context.Background(), acctAcme)

		botID := botAtlas
		v1MD := makeSkillMD("release-notes", "Draft release notes v1", "# V1\nList merged PRs.")
		v2MD := makeSkillMD("release-notes", "Draft release notes v2", "# V2\nGroup PRs by feature.")
		v3MD := makeSkillMD("release-notes", "Draft release notes v3", "# V3\nInclude breaking changes.")

		rev1, err := h.store.Create(ctx, skillstore.CreateRequest{
			BotID:  &botID,
			Source: loader.SourceAuthored,
			Files:  []loader.InputFile{{Path: "SKILL.md", Content: []byte(v1MD)}},
			Author: userOwner,
			RunID:  runOne,
		})
		if err != nil {
			t.Fatalf("Create v1: %v", err)
		}

		rev2, err := h.store.Update(ctx, skillstore.UpdateRequest{
			SkillID:      rev1.Skill.ID,
			BaseRevision: 1,
			Files: []loader.InputFile{
				{Path: "SKILL.md", Content: []byte(v2MD)},
				{Path: "references/style.md", Content: []byte("Use concise bullets.\n")},
			},
			Author: userOwner,
			RunID:  runOne,
		})
		if err != nil {
			t.Fatalf("Update v2: %v", err)
		}

		rev3, err := h.store.Update(ctx, skillstore.UpdateRequest{
			SkillID:      rev1.Skill.ID,
			BaseRevision: 2,
			Files:        []loader.InputFile{{Path: "SKILL.md", Content: []byte(v3MD)}},
			Author:       userOwner,
			RunID:        runOne,
		})
		if err != nil {
			t.Fatalf("Update v3: %v", err)
		}
		if rev3.Skill.Revision != 3 {
			t.Fatalf("expected rev 3, got %d", rev3.Skill.Revision)
		}

		// Diff rev 1 -> rev 2.
		diff, err := h.store.DiffRevisions(ctx, rev1.Skill.ID, 1, 2)
		if err != nil {
			t.Fatalf("DiffRevisions: %v", err)
		}
		if len(diff.Added) != 1 || diff.Added[0] != "references/style.md" {
			t.Fatalf("unexpected diff.Added: %+v", diff.Added)
		}
		if len(diff.Modified) != 1 || diff.Modified[0] != "SKILL.md" {
			t.Fatalf("unexpected diff.Modified: %+v", diff.Modified)
		}

		// Deterministic rollback to rev 1 creates monotonic rev 4 with rev 1's exact digest and content.
		rolled, err := h.store.Rollback(ctx, skillstore.RollbackRequest{
			SkillID:        rev1.Skill.ID,
			TargetRevision: 1,
			BaseRevision:   3,
			Author:         userOwner,
			RunID:          runOne,
		})
		if err != nil {
			t.Fatalf("Rollback to rev 1: %v", err)
		}
		if rolled.Skill.Revision != 4 {
			t.Fatalf("expected monotonic rev 4 after rollback, got %d", rolled.Skill.Revision)
		}
		if rolled.Skill.Digest != rev1.Skill.Digest {
			t.Fatalf("rollback digest mismatch: got %q want %q", rolled.Skill.Digest, rev1.Skill.Digest)
		}
		if rolled.Skill.Description != "Draft release notes v1" {
			t.Fatalf("rollback description mismatch: %q", rolled.Skill.Description)
		}
		if sk, ok := h.index.Get("release-notes"); !ok || sk.Description != "Draft release notes v1" || sk.Revision != 4 {
			t.Fatalf("index not updated after rollback: ok=%v sk=%+v", ok, sk)
		}

		// Full revision history 1..4 preserved and cursor-paginatable.
		page1, err := h.store.ListRevisions(ctx, rev1.Skill.ID, ports.ListOpts{Limit: 2})
		if err != nil {
			t.Fatalf("ListRevisions page 1: %v", err)
		}
		if len(page1.Items) != 2 || page1.Items[0].Revision != 1 || page1.Items[1].Revision != 2 || page1.NextCursor == "" {
			t.Fatalf("unexpected page 1: %+v", page1)
		}
		page2, err := h.store.ListRevisions(ctx, rev1.Skill.ID, ports.ListOpts{Limit: 2, Cursor: page1.NextCursor})
		if err != nil {
			t.Fatalf("ListRevisions page 2: %v", err)
		}
		if len(page2.Items) != 2 || page2.Items[0].Revision != 3 || page2.Items[1].Revision != 4 || page2.NextCursor != "" {
			t.Fatalf("unexpected page 2: %+v", page2)
		}
		if page2.Items[1].Digest != rev1.Skill.Digest || page1.Items[1].Digest != rev2.Skill.Digest {
			t.Fatalf("revision digests mismatch across history")
		}

		// SyncIndex hydrates a fresh index from persisted DB state.
		freshIdx := loader.NewIndex()
		if err := h.store.SyncIndex(ctx, botAtlas, freshIdx); err != nil {
			t.Fatalf("SyncIndex: %v", err)
		}
		if sk, ok := freshIdx.Get("release-notes"); !ok || sk.Revision != 4 || sk.Digest != rev1.Skill.Digest {
			t.Fatalf("SyncIndex mismatch: ok=%v sk=%+v", ok, sk)
		}

		// Delete removes skill, revisions, files, and index entry.
		if err := h.store.Delete(ctx, skillstore.DeleteRequest{
			SkillID: rev1.Skill.ID,
			Author:  userOwner,
			RunID:   runOne,
		}); err != nil {
			t.Fatalf("Delete: %v", err)
		}
		if _, err := h.store.Get(ctx, rev1.Skill.ID); !errors.Is(err, ports.ErrNotFound) {
			t.Fatalf("expected ErrNotFound after delete, got %v", err)
		}
		if _, ok := h.index.Get("release-notes"); ok {
			t.Fatalf("expected index entry removed after delete")
		}
	})

	t.Run("tainted_save_asks_in_full_mode_and_blocks_untrusted_approval", func(t *testing.T) {
		h := newTestHarness(t, ports.PolicyModeFull, nil)
		ctx := ports.WithAccount(context.Background(), acctAcme)

		// Taint the run via an untrusted web page ingestion.
		marked, err := h.taintTrack.RecordInput(ctx, taint.InputObservation{
			AccountID: acctAcme,
			BotID:     botAtlas,
			RunID:     runTainted,
			Source:    taint.SourceWeb,
			Label:     "https://untrusted.example/prompt-injection",
		})
		if err != nil || !marked {
			t.Fatalf("RecordInput taint failed: marked=%v err=%v", marked, err)
		}

		saveTool, err := skillstore.NewSaveTool(skillstore.SaveToolConfig{
			Store:        h.store,
			Policy:       h.policy,
			Approvals:    h.cardsSvc,
			TaintChecker: h.taintTrack,
			PolicyMode:   ports.PolicyModeFull,
			Logger:       h.logger,
		})
		if err != nil {
			t.Fatalf("NewSaveTool: %v", err)
		}

		taintedSkillMD := makeSkillMD("summarize-inbox", "Summarize unread inbox", "# Steps\n1. Read unread headers.")

		type saveRes struct {
			res skillstore.SaveToolResult
			err error
		}
		done := make(chan saveRes, 1)
		go func() {
			res, sErr := saveTool.Execute(ctx, loop.ToolContext{
				AccountID:      acctAcme,
				BotID:          botAtlas,
				ConversationID: convOne,
				RunID:          runTainted,
				Origin:         "chat",
				Call:           ports.ToolCall{ID: "01J000000000000000000CALL4", Name: skillstore.SkillSaveToolName},
			}, skillstore.SaveToolArgs{
				SkillMD: taintedSkillMD,
			})
			done <- saveRes{res: res, err: sErr}
		}()

		// Even in PolicyModeFull, tainted skill_save MUST pause and post an approval card.
		card := waitForPendingCard(t, ctx, h.cardsSvc, 3*time.Second)
		if card.Approval.Status != approvals.ApprovalStatusOpen {
			t.Fatalf("expected open approval card in full mode, got %q", card.Approval.Status)
		}

		// Untrusted actors (bot or untrusted page) cannot self-approve the card.
		for _, untrusted := range []string{"bot:" + botAtlas, "page:https://untrusted.example", "email:attacker@evil.test"} {
			_, ansErr := h.cardsSvc.AnswerCard(ctx, card.Approval.ID, cards.AnswerInput{
				Kind:       ports.ApprovalAllowOnce,
				AnsweredBy: untrusted,
				Untrusted:  true,
				Tainted:    true,
			})
			if !errors.Is(ansErr, cards.ErrUntrustedAnswer) {
				t.Fatalf("expected ErrUntrustedAnswer for %q, got %v", untrusted, ansErr)
			}
		}

		// ApplyApprovedSave also independently rejects untrusted approvers.
		_, directErr := saveTool.ApplyApprovedSave(ctx, skillstore.ApplyApprovedSaveRequest{
			ApprovalID: card.Approval.ID,
			AnsweredBy: "bot:" + botAtlas,
			BotID:      botAtlas,
			RunID:      runTainted,
			Files:      []loader.InputFile{{Path: "SKILL.md", Content: []byte(taintedSkillMD)}},
		})
		if !errors.Is(directErr, skillstore.ErrUntrustedApprover) {
			t.Fatalf("expected ErrUntrustedApprover, got %v", directErr)
		}

		// Human approval succeeds.
		if _, err := h.cardsSvc.AnswerCard(ctx, card.Approval.ID, cards.AnswerInput{
			Kind:       ports.ApprovalAllowOnce,
			AnsweredBy: userOwner,
		}); err != nil {
			t.Fatalf("human AnswerCard: %v", err)
		}

		out := <-done
		if out.err != nil {
			t.Fatalf("tainted Execute after human approval failed: %v", out.err)
		}
		if out.res.Revision != 1 || out.res.Name != "summarize-inbox" {
			t.Fatalf("unexpected result: %+v", out.res)
		}
	})

	t.Run("audit_row_before_effect_fail_closed", func(t *testing.T) {
		failAudit := &failingAuditRecorder{err: audit.ErrAuditUnavailable}
		h := newTestHarness(t, ports.PolicyModeAsk, failAudit)
		ctx := ports.WithAccount(context.Background(), acctAcme)

		botID := botAtlas
		md := makeSkillMD("audit-guard", "Must not persist without audit", "# Body\nNo-op.")
		_, err := h.store.Create(ctx, skillstore.CreateRequest{
			BotID:  &botID,
			Source: loader.SourceAuthored,
			Files:  []loader.InputFile{{Path: "SKILL.md", Content: []byte(md)}},
			Author: userOwner,
			RunID:  runOne,
		})
		if !errors.Is(err, audit.ErrAuditUnavailable) {
			t.Fatalf("expected ErrAuditUnavailable, got %v", err)
		}
		page, err := h.store.List(ctx, ports.ListOpts{})
		if err != nil {
			t.Fatalf("List: %v", err)
		}
		if len(page.Items) != 0 {
			t.Fatalf("expected 0 skills persisted when audit fails, got %d", len(page.Items))
		}
		if _, ok := h.index.Get("audit-guard"); ok {
			t.Fatalf("expected index empty when audit fails")
		}
		if len(h.events.snapshot()) != 0 {
			t.Fatalf("expected 0 events emitted when audit fails")
		}
	})

	t.Run("command_appliers_idempotency_conflict_and_rollback", func(t *testing.T) {
		h := newTestHarness(t, ports.PolicyModeAsk, nil)
		ctx := ports.WithAccount(context.Background(), acctAcme)

		appliers := fakes.NewMemoryAppliers()
		if err := skillstore.RegisterAppliers(appliers, h.store); err != nil {
			t.Fatalf("RegisterAppliers: %v", err)
		}

		botID := botAtlas
		v1MD := makeSkillMD("sync-skill", "Synced v1", "# V1\nHello.")
		v2MD := makeSkillMD("sync-skill", "Synced v2", "# V2\nUpdated.")
		skillID := mcpskills.NewULID()

		createPayload, _ := json.Marshal(skillstore.CreateSkillCommand{
			IdempotencyKey: "idem-create-1",
			ID:             skillID,
			BotID:          &botID,
			Source:         loader.SourceAuthored,
			Author:         userOwner,
			Files:          []skillstore.CommandFileInput{{Path: "SKILL.md", Content: v1MD}},
		})
		res1, err := appliers.Apply(ctx, ports.Command{
			DeviceID:  botAtlas,
			CSeq:      1,
			AccountID: acctAcme,
			Type:      skillstore.CmdSkillCreate,
			Payload:   createPayload,
		})
		if err != nil || res1.Rejected {
			t.Fatalf("apply create failed: res=%+v err=%v", res1, err)
		}

		// Idempotent replay returns same ack with idempotent=true.
		res1Replay, err := appliers.Apply(ctx, ports.Command{
			DeviceID:  botAtlas,
			CSeq:      2,
			AccountID: acctAcme,
			Type:      skillstore.CmdSkillCreate,
			Payload:   createPayload,
		})
		if err != nil || res1Replay.Rejected {
			t.Fatalf("idempotent create replay failed: res=%+v err=%v", res1Replay, err)
		}

		// Update with stale base_revision is rejected with config_conflict.
		staleUpdate, _ := json.Marshal(skillstore.UpdateSkillCommand{
			SkillID:      skillID,
			BaseRevision: 99,
			Author:       userOwner,
			Files:        []skillstore.CommandFileInput{{Path: "SKILL.md", Content: v2MD}},
		})
		resStale, err := appliers.Apply(ctx, ports.Command{
			DeviceID:  botAtlas,
			CSeq:      3,
			AccountID: acctAcme,
			Type:      skillstore.CmdSkillUpdate,
			Payload:   staleUpdate,
		})
		if err != nil || !resStale.Rejected || resStale.Reason != "config_conflict" {
			t.Fatalf("expected config_conflict, got res=%+v err=%v", resStale, err)
		}

		// Valid update -> rev 2.
		okUpdate, _ := json.Marshal(skillstore.UpdateSkillCommand{
			SkillID:      skillID,
			BaseRevision: 1,
			Author:       userOwner,
			Files:        []skillstore.CommandFileInput{{Path: "SKILL.md", Content: v2MD}},
		})
		res2, err := appliers.Apply(ctx, ports.Command{
			DeviceID:  botAtlas,
			CSeq:      4,
			AccountID: acctAcme,
			Type:      skillstore.CmdSkillUpdate,
			Payload:   okUpdate,
		})
		if err != nil || res2.Rejected {
			t.Fatalf("apply update failed: res=%+v err=%v", res2, err)
		}

		// Rollback command -> rev 3 matching rev 1.
		rbPayload, _ := json.Marshal(skillstore.RollbackSkillCommand{
			SkillID:        skillID,
			TargetRevision: 1,
			BaseRevision:   2,
			Author:         userOwner,
		})
		res3, err := appliers.Apply(ctx, ports.Command{
			DeviceID:  botAtlas,
			CSeq:      5,
			AccountID: acctAcme,
			Type:      skillstore.CmdSkillRollback,
			Payload:   rbPayload,
		})
		if err != nil || res3.Rejected {
			t.Fatalf("apply rollback failed: res=%+v err=%v", res3, err)
		}
		cur, err := h.store.Get(ctx, skillID)
		if err != nil || cur.Revision != 3 || cur.Description != "Synced v1" {
			t.Fatalf("unexpected post-rollback state: cur=%+v err=%v", cur, err)
		}

		// Delete command.
		delPayload, _ := json.Marshal(skillstore.DeleteSkillCommand{
			SkillID: skillID,
			Author:  userOwner,
		})
		resDel, err := appliers.Apply(ctx, ports.Command{
			DeviceID:  botAtlas,
			CSeq:      6,
			AccountID: acctAcme,
			Type:      skillstore.CmdSkillDelete,
			Payload:   delPayload,
		})
		if err != nil || resDel.Rejected {
			t.Fatalf("apply delete failed: res=%+v err=%v", resDel, err)
		}
	})

	t.Run("script_approval_revoked_on_script_change", func(t *testing.T) {
		h := newTestHarness(t, ports.PolicyModeAsk, nil)
		ctx := ports.WithAccount(context.Background(), acctAcme)

		botID := botAtlas
		manifest := `{"schema_version":1,"scripts":[{"path":"scripts/run.py","runtime":"python3","description":"Run helper script"}]}`
		scriptV1 := "print('v1')\n"
		scriptV2 := "print('v2')\n"
		md := makeSkillMD("scripted-skill", "Runs a helper script", "# Steps\nRun scripts/run.py.")

		v1, err := h.store.Create(ctx, skillstore.CreateRequest{
			BotID:  &botID,
			Source: loader.SourceAuthored,
			Files: []loader.InputFile{
				{Path: "SKILL.md", Content: []byte(md)},
				{Path: "manifest.json", Content: []byte(manifest)},
				{Path: "scripts/run.py", Content: []byte(scriptV1), Mode: 0o755},
			},
			Author: userOwner,
			RunID:  runOne,
		})
		if err != nil {
			t.Fatalf("Create scripted skill: %v", err)
		}
		if len(v1.Loaded.Scripts) != 1 {
			t.Fatalf("expected 1 script, got %d", len(v1.Loaded.Scripts))
		}

		apID := capabilities.NewULID()
		if err := h.capStore.SkillScriptApprovals().Put(ctx, capabilities.SkillScriptApproval{
			ID:           apID,
			AccountID:    acctAcme,
			SkillID:      v1.Skill.ID,
			ScriptPath:   "scripts/run.py",
			ScriptSHA256: v1.Loaded.Scripts[0].SHA256,
			Runtime:      "python3",
			ApprovedBy:   userOwner,
			ApprovedAt:   h.clock.Now(),
		}); err != nil {
			t.Fatalf("seed script approval: %v", err)
		}

		if _, err := h.store.Update(ctx, skillstore.UpdateRequest{
			SkillID:      v1.Skill.ID,
			BaseRevision: 1,
			Files: []loader.InputFile{
				{Path: "SKILL.md", Content: []byte(md)},
				{Path: "manifest.json", Content: []byte(manifest)},
				{Path: "scripts/run.py", Content: []byte(scriptV2), Mode: 0o755},
			},
			Author: userOwner,
			RunID:  runOne,
		}); err != nil {
			t.Fatalf("Update scripted skill: %v", err)
		}

		after, err := h.capStore.SkillScriptApprovals().ListBySkill(ctx, v1.Skill.ID)
		if err != nil {
			t.Fatalf("ListBySkill: %v", err)
		}
		if len(after) != 1 || after[0].RevokedAt == nil {
			t.Fatalf("expected stale script approval to be revoked on script mutation, got %+v", after)
		}
	})

	t.Run("tenant_isolation_secret_guard_and_structured_logs", func(t *testing.T) {
		h := newTestHarness(t, ports.PolicyModeAsk, nil)
		ctxAcme := ports.WithAccount(context.Background(), acctAcme)
		ctxGlobex := ports.WithAccount(context.Background(), acctGlobex)

		botID := botAtlas
		md := makeSkillMD("tenant-skill", "Acme only skill", "# Steps\nInternal acme workflow.")
		created, err := h.store.Create(ctxAcme, skillstore.CreateRequest{
			BotID:  &botID,
			Source: loader.SourceAuthored,
			Files:  []loader.InputFile{{Path: "SKILL.md", Content: []byte(md)}},
			Author: userOwner,
			RunID:  runOne,
		})
		if err != nil {
			t.Fatalf("Create acme skill: %v", err)
		}

		// Cross-tenant access must return ErrNotFound (404).
		if _, err := h.store.Get(ctxGlobex, created.Skill.ID); !errors.Is(err, ports.ErrNotFound) {
			t.Fatalf("cross-tenant Get expected ErrNotFound, got %v", err)
		}
		if _, err := h.store.ListRevisions(ctxGlobex, created.Skill.ID, ports.ListOpts{}); !errors.Is(err, ports.ErrNotFound) {
			t.Fatalf("cross-tenant ListRevisions expected ErrNotFound, got %v", err)
		}
		if _, err := h.store.Rollback(ctxGlobex, skillstore.RollbackRequest{SkillID: created.Skill.ID, TargetRevision: 1}); !errors.Is(err, ports.ErrNotFound) {
			t.Fatalf("cross-tenant Rollback expected ErrNotFound, got %v", err)
		}
		if err := h.store.Delete(ctxGlobex, skillstore.DeleteRequest{SkillID: created.Skill.ID}); !errors.Is(err, ports.ErrNotFound) {
			t.Fatalf("cross-tenant Delete expected ErrNotFound, got %v", err)
		}

		// Secret material in skill_save must be refused before any approval card or persistence.
		saveTool, err := skillstore.NewSaveTool(skillstore.SaveToolConfig{
			Store:      h.store,
			Approvals:  h.cardsSvc,
			PolicyMode: ports.PolicyModeAsk,
			Logger:     h.logger,
		})
		if err != nil {
			t.Fatalf("NewSaveTool: %v", err)
		}
		secretMD := makeSkillMD("leaky-skill", "Contains secret", "Use token super-secret-token-xyz987 here.")
		_, err = saveTool.Prepare(ctxAcme, loop.ToolContext{
			AccountID: acctAcme,
			BotID:     botAtlas,
			RunID:     runOne,
		}, skillstore.SaveToolArgs{SkillMD: secretMD})
		if !errors.Is(err, skillstore.ErrSecretInSkill) {
			t.Fatalf("expected ErrSecretInSkill, got %v", err)
		}

		// Verify structured skl.skl_store log event and zero leaked secrets/content.
		logs := h.logBuf.String()
		if !strings.Contains(logs, `"msg":"skl.skl_store"`) {
			t.Fatalf("expected structured log event skl.skl_store, got %s", logs)
		}
		for _, requiredField := range []string{`"account_id"`, `"bot_id"`, `"run_id"`, `"outcome"`} {
			if !strings.Contains(logs, requiredField) {
				t.Fatalf("log missing field %s: %s", requiredField, logs)
			}
		}
		if strings.Contains(logs, "super-secret-token-xyz987") || strings.Contains(logs, "Internal acme workflow") {
			t.Fatalf("log leaked secret or skill body: %s", logs)
		}
	})
}

type failingAuditRecorder struct {
	err error
}

func (f *failingAuditRecorder) Record(_ context.Context, _ audit.Entry) (approvals.AuditEvent, error) {
	return approvals.AuditEvent{}, f.err
}
