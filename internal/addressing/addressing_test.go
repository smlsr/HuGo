package addressing_test

import (
	"context"
	"errors"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/hugo-ai/hugo/internal/addressing"
	addrstore "github.com/hugo-ai/hugo/internal/store/addressing"
	botsstore "github.com/hugo-ai/hugo/internal/store/bots"
	corestore "github.com/hugo-ai/hugo/internal/store/core"
	"github.com/hugo-ai/hugo/internal/store/migrate"
	"github.com/hugo-ai/hugo/pkg/ports"
)

const (
	acctAcme   = "01J0000000000000000000ACME"
	acctGlobex = "01J0000000000000000000GLOB"
	botAtlas   = "01J0SEED0000000000000B0T01"
	botScout   = "01J0SEED0000000000000B0T02"
	botNova    = "01J0SEED0000000000000B0T11"
	userOwner  = "01J00000000000000000ACME01"
	userMember = "01J00000000000000000ACME03"
	convAtlas  = "01J0SEED000000000000C0NV01"
	runAtlas1  = "01J0SEED000000000000RVN001"
	runAtlas2  = "01J0SEED000000000000RVN002"
)

func setupTestAddressing(t *testing.T) (*addressing.Service, *corestore.Store) {
	t.Helper()
	ctx := context.Background()
	dbPath := filepath.Join(t.TempDir(), "addr.db")

	botMig, err := migrate.OpenBot(ctx, dbPath)
	if err != nil {
		t.Fatalf("OpenBot: %v", err)
	}
	if _, err := botMig.Up(ctx); err != nil {
		_ = botMig.Close()
		t.Fatalf("bot Up: %v", err)
	}
	_ = botMig.Close()

	cs, err := corestore.Open(ctx, corestore.Config{Dialect: corestore.DialectSQLite, DSN: dbPath})
	if err != nil {
		t.Fatalf("corestore.Open: %v", err)
	}
	t.Cleanup(func() { _ = cs.Close() })
	if err := corestore.MigrateSQLite(ctx, cs.SQLDB()); err != nil {
		t.Fatalf("MigrateSQLite: %v", err)
	}

	now := time.Date(2026, 12, 12, 12, 0, 0, 0, time.UTC)
	db := cs.DB()
	exec := func(q string, args ...any) {
		t.Helper()
		if err := db.Exec(q, args...).Error; err != nil {
			t.Fatalf("exec %q: %v", q, err)
		}
	}

	exec(`INSERT INTO accounts (id, name, slug, plan_id, kind, created_at) VALUES (?, 'Acme Robotics', 'acme', 'pro', 'org', ?)`, acctAcme, now)
	exec(`INSERT INTO accounts (id, name, slug, plan_id, kind, created_at) VALUES (?, 'Globex', 'globex', 'free', 'personal', ?)`, acctGlobex, now)
	exec(`INSERT INTO users (id, email, display_name, auth_type, status, created_at) VALUES (?, 'owner@acme.test', 'Acme Owner', 'sso', 'active', ?)`, userOwner, now)
	exec(`INSERT INTO users (id, email, display_name, auth_type, status, created_at) VALUES (?, 'member@acme.test', 'Acme Member', 'sso', 'active', ?)`, userMember, now)
	exec(`INSERT INTO memberships (id, account_id, user_id, created_at) VALUES ('01J0MEM0000000000000000001', ?, ?, ?)`, acctAcme, userOwner, now)
	exec(`INSERT INTO memberships (id, account_id, user_id, created_at) VALUES ('01J0MEM0000000000000000002', ?, ?, ?)`, acctAcme, userMember, now)

	exec(`INSERT INTO bots (id, account_id, name, instructions, models, placement, approval_mode, memory_on, version, created_at, handle, peer_card, timezone, owner_user_id, peer_inbound_mode)
	      VALUES (?, ?, 'atlas', 'ops', '{}', 'local', 'ask', 1, 1, ?, 'atlas', 'Primary ops bot', 'America/New_York', ?, 'approve_requests')`,
		botAtlas, acctAcme, now, userOwner)
	exec(`INSERT INTO bots (id, account_id, name, instructions, models, placement, approval_mode, memory_on, version, created_at, handle, peer_card, peer_inbound_mode)
	      VALUES (?, ?, 'scout', 'research', '{}', 'local', 'ask', 1, 1, ?, 'scout', 'Research specialist', 'allow_all')`,
		botScout, acctAcme, now)
	exec(`INSERT INTO bots (id, account_id, name, instructions, models, placement, approval_mode, memory_on, version, created_at, handle, peer_card, peer_inbound_mode)
	      VALUES (?, ?, 'nova', 'globex', '{}', 'local', 'ask', 1, 1, ?, 'nova', 'Globex helper', 'approve_requests')`,
		botNova, acctGlobex, now)

	exec(`INSERT INTO conversations (id, account_id, bot_id, kind, title, created_at) VALUES (?, ?, ?, 'direct', 'Weekly Report', ?)`, convAtlas, acctAcme, botAtlas, now)
	exec(`INSERT INTO runs (id, account_id, bot_id, conversation_id, origin, status, fence, started_at) VALUES (?, ?, ?, ?, 'user', 'running', 1, ?)`, runAtlas1, acctAcme, botAtlas, convAtlas, now)
	exec(`INSERT INTO runs (id, account_id, bot_id, conversation_id, origin, status, fence, started_at) VALUES (?, ?, ?, ?, 'user', 'running', 1, ?)`, runAtlas2, acctAcme, botAtlas, convAtlas, now.Add(time.Minute))

	bs, err := botsstore.New(db, botsstore.DialectSQLite)
	if err != nil {
		t.Fatalf("botsstore.New: %v", err)
	}
	st, err := addrstore.New(bs.DB(), addrstore.DialectSQLite)
	if err != nil {
		t.Fatalf("addrstore.New: %v", err)
	}
	svc, err := addressing.New(st, nil)
	if err != nil {
		t.Fatalf("addressing.New: %v", err)
	}
	return svc, cs
}

// AC1: @atlas/weekly-report resolves to the open task run.
func TestAC1_ResolveBotAndNamedTaskRun(t *testing.T) {
	svc, _ := setupTestAddressing(t)
	ctx := context.Background()

	slug := "weekly-report"
	task, handle, err := svc.SetRunTaskName(ctx, acctAcme, runAtlas1, "Weekly Report", &slug)
	if err != nil {
		t.Fatalf("SetRunTaskName: %v", err)
	}
	if handle != "atlas" || task.TaskSlug != "weekly-report" {
		t.Fatalf("unexpected task result: handle=%q slug=%q", handle, task.TaskSlug)
	}

	// Duplicate open task_slug on the same bot must fail with ErrTaskSlugTaken.
	if _, _, err := svc.SetRunTaskName(ctx, acctAcme, runAtlas2, "Weekly Report 2", &slug); !errors.Is(err, addressing.ErrTaskSlugTaken) {
		t.Fatalf("expected ErrTaskSlugTaken, got %v", err)
	}

	res, err := svc.ResolveAddress(ctx, acctAcme, "@atlas/weekly-report")
	if err != nil {
		t.Fatalf("ResolveAddress @atlas/weekly-report: %v", err)
	}
	if res.Kind != "task" || res.BotID != botAtlas || res.TaskSlug != "weekly-report" || res.LatestRunID != runAtlas1 {
		t.Fatalf("unexpected resolved task: %+v", res)
	}
	if res.Canonical != "hugo:acme/bot/atlas/task/weekly-report" {
		t.Fatalf("canonical = %q", res.Canonical)
	}

	ep, err := svc.Resolve(ports.WithAccount(ctx, acctAcme), "@atlas/weekly-report")
	if err != nil {
		t.Fatalf("collab.AddressResolver.Resolve: %v", err)
	}
	if ep.BotID != botAtlas || ep.TaskSlug != "weekly-report" {
		t.Fatalf("unexpected endpoint: %+v", ep)
	}

	dir, err := svc.RenderDirectoryText(ports.WithAccount(ctx, acctAcme), "", 8000)
	if err != nil {
		t.Fatalf("RenderDirectoryText: %v", err)
	}
	if !strings.Contains(dir, "@atlas") || !strings.Contains(dir, "@atlas/weekly-report") {
		t.Fatalf("directory missing expected entries:\n%s", dir)
	}
}

// AC2: Duplicate handle in the same account is rejected with ErrHandleTaken (409).
func TestAC2_DuplicateHandleRejected(t *testing.T) {
	svc, _ := setupTestAddressing(t)
	ctx := context.Background()

	card := "Updated scout card"
	tz := "America/Chicago"
	_, err := svc.PutBotIdentity(ctx, acctAcme, botScout, "ATLAS", &card, &tz, nil)
	if !errors.Is(err, addressing.ErrHandleTaken) {
		t.Fatalf("expected ErrHandleTaken on case-insensitive duplicate, got %v", err)
	}

	// Setting a fresh unique handle succeeds and returns canonical address.
	id, err := svc.PutBotIdentity(ctx, acctAcme, botScout, "scout-ops", &card, &tz, nil)
	if err != nil {
		t.Fatalf("PutBotIdentity unique handle: %v", err)
	}
	if id.Handle != "scout-ops" || id.Canonical != "hugo:acme/bot/scout-ops" || id.Timezone != tz {
		t.Fatalf("unexpected identity: %+v", id)
	}
}

// AC3: Cross-account address resolves ONLY when sharing a public community board; else 404.
func TestAC3_CrossAccountPrivacyRequiresSharedPublicCommunityBoard(t *testing.T) {
	svc, cs := setupTestAddressing(t)
	ctx := context.Background()

	// Without a shared public community board -> 404 (no existence leak).
	if _, err := svc.Resolve(ports.WithAccount(ctx, acctAcme), "@globex:nova"); !errors.Is(err, ports.ErrNotFound) {
		t.Fatalf("expected 404 for cross-account bot without shared board, got %v", err)
	}

	// Add a public community board with both acme (atlas) and globex (nova) as active members.
	now := time.Date(2026, 12, 12, 12, 30, 0, 0, time.UTC)
	db := cs.DB()
	boardID := "01J0SEED000000000000BRD099"
	if err := db.Exec(`INSERT INTO channels (id, account_id, name, routing, version, kind, tier, slug, visibility, posting, bot_access, moderation, auto_membership, guards, created_at)
	                   VALUES (?, ?, 'go-agents', 'auto', 1, 'board', 'community', 'go-agents', 'public', 'members', 'read_post', 'pre', 0, '{}', ?)`,
		boardID, acctAcme, now).Error; err != nil {
		t.Fatalf("insert community board: %v", err)
	}
	if err := db.Exec(`INSERT INTO channel_members (channel_id, member_kind, member_id, account_id, member_account_id, mode, notify, filter, via, joined_at)
	                   VALUES (?, 'bot', ?, ?, ?, 'subscribed', 'mentions', '{}', 'self', ?)`,
		boardID, botAtlas, acctAcme, acctAcme, now).Error; err != nil {
		t.Fatalf("insert atlas member: %v", err)
	}
	if err := db.Exec(`INSERT INTO channel_members (channel_id, member_kind, member_id, account_id, member_account_id, mode, notify, filter, via, joined_at)
	                   VALUES (?, 'bot', ?, ?, ?, 'subscribed', 'mentions', '{}', 'self', ?)`,
		boardID, botNova, acctAcme, acctGlobex, now).Error; err != nil {
		t.Fatalf("insert nova member: %v", err)
	}

	res, err := svc.ResolveAddress(ctx, acctAcme, "@globex:nova")
	if err != nil {
		t.Fatalf("expected cross-account resolution via shared public community board, got %v", err)
	}
	if !res.CrossAccount || res.BotID != botNova || res.AccountID != acctGlobex || res.Address != "@globex:nova" {
		t.Fatalf("unexpected cross-account resolution: %+v", res)
	}

	// #board and #board/topic are rejected with 422 ErrInvalidInput by ResolveAddress (OpenAPI contract).
	if _, err := svc.ResolveAddress(ctx, acctGlobex, "#go-agents"); !errors.Is(err, ports.ErrInvalidInput) {
		t.Fatalf("expected ErrInvalidInput for #go-agents, got %v", err)
	}
	if _, err := svc.ResolveAddress(ctx, acctGlobex, "#go-agents/topic"); !errors.Is(err, ports.ErrInvalidInput) {
		t.Fatalf("expected ErrInvalidInput for #go-agents/topic, got %v", err)
	}
	// Internal store.ResolveBoardTopic resolves safely with parameterized ordering.
	bt, err := svc.Store().ResolveBoardTopic(ctx, acctGlobex, "go-agents", "")
	if err != nil {
		t.Fatalf("ResolveBoardTopic go-agents: %v", err)
	}
	if bt.BoardID != boardID {
		t.Fatalf("expected board %q, got %+v", boardID, bt)
	}
}

func TestAC5_TaskSlugConstraintsAndAssignmentsJSONB(t *testing.T) {
	svc, cs := setupTestAddressing(t)
	db := cs.DB()
	ctx := context.Background()

	// SlugifyTaskName ensures ^[a-z][a-z0-9-]{1,47}$ (t- prefix for digits / 1-char, capped at 48).
	if got := addressing.SlugifyTaskName("2026 Q4 Launch"); got != "t-2026-q4-launch" || !addressing.TaskSlugPattern.MatchString(got) {
		t.Fatalf("unexpected digit-leading slug: %q", got)
	}
	if got := addressing.SlugifyTaskName("x"); got != "t-x" || !addressing.TaskSlugPattern.MatchString(got) {
		t.Fatalf("unexpected 1-char slug: %q", got)
	}
	if got := addressing.SlugifyTaskName(strings.Repeat("a", 100)); len(got) != 48 || !addressing.TaskSlugPattern.MatchString(got) {
		t.Fatalf("expected 48-char capped slug, got len=%d (%q)", len(got), got)
	}

	// MaxTaskNameLen = 80 enforced.
	if _, _, err := svc.SetRunTaskName(ctx, acctAcme, "01J000000000000000000RUN01", strings.Repeat("a", 81), nil); !errors.Is(err, ports.ErrInvalidInput) {
		t.Fatalf("expected ErrInvalidInput for >80 char task_name, got %v", err)
	}

	// Interrupted runs are terminal and allow reusing the task_slug on a new run.
	now := time.Now().UTC()
	if err := db.Exec(`INSERT INTO runs (id, account_id, bot_id, conversation_id, origin, status, fence, started_at, task_name, task_slug) VALUES (?, ?, ?, ?, 'user', 'interrupted', 1, ?, 'Old Task', 'weekly-sync')`,
		"01J000000000000000000RUN10", acctAcme, botAtlas, convAtlas, now).Error; err != nil {
		t.Fatalf("insert interrupted run: %v", err)
	}
	if err := db.Exec(`INSERT INTO runs (id, account_id, bot_id, conversation_id, origin, status, fence, started_at) VALUES (?, ?, ?, ?, 'user', 'running', 1, ?)`,
		"01J000000000000000000RUN11", acctAcme, botAtlas, convAtlas, now).Error; err != nil {
		t.Fatalf("insert active run: %v", err)
	}
	slug := "weekly-sync"
	if _, _, err := svc.SetRunTaskName(ctx, acctAcme, "01J000000000000000000RUN11", "New Sync", &slug); err != nil {
		t.Fatalf("expected interrupted run not to block task_slug reuse, got %v", err)
	}

	// Assignments JSONB assignee extraction in ListBotTasks.
	if err := db.Exec(`INSERT INTO assignments (id, account_id, root_id, depth, origin, requester, assignee, brief, mode, status, task_slug, task_title)
	                   VALUES (?, ?, ?, 0, 'user', '{}', ?, 'triage', 'work', 'open', 'assign-triage', 'Triage Queue')`,
		"01J000000000000000000ASN01", acctAcme, "01J000000000000000000ASN01", `{"bot_id":"`+botAtlas+`"}`).Error; err != nil {
		t.Fatalf("insert assignment: %v", err)
	}
	page, err := svc.ListBotTasks(ctx, acctAcme, botAtlas, "", 50)
	if err != nil {
		t.Fatalf("ListBotTasks: %v", err)
	}
	foundAssign := false
	for _, it := range page.Items {
		if it.Kind == "assignment" && it.TaskSlug == "assign-triage" && it.TaskName == "Triage Queue" {
			foundAssign = true
		}
	}
	if !foundAssign {
		t.Fatalf("expected assignment task from jsonb assignee, got %+v", page.Items)
	}
}
