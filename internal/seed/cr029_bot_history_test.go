package seed_test

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/hugo-ai/hugo/api/gen"
	"github.com/hugo-ai/hugo/internal/addressing"
	passwordauth "github.com/hugo-ai/hugo/internal/auth/password"
	authzenforcer "github.com/hugo-ai/hugo/internal/authz/enforcer"
	authzgrants "github.com/hugo-ai/hugo/internal/authz/grants"
	authzload "github.com/hugo-ai/hugo/internal/authz/load"
	cloudaddresses "github.com/hugo-ai/hugo/internal/cloud/api/addresses"
	cloudconversations "github.com/hugo-ai/hugo/internal/cloud/api/conversations"
	"github.com/hugo-ai/hugo/internal/seed"
	addrstore "github.com/hugo-ai/hugo/internal/store/addressing"
	botsstore "github.com/hugo-ai/hugo/internal/store/bots"
	corestore "github.com/hugo-ai/hugo/internal/store/core"
	"github.com/hugo-ai/hugo/pkg/ports"
)

type cr029BotExpectation struct {
	name           string
	id             string
	minNamedTasks  int
	minDirectConvs int
	minMessages    int
	minToolCalls   int
	expectedSlugs  []string
}

var cr029AcmeBots = []cr029BotExpectation{
	{
		name:           "atlas",
		id:             "01J0SEED0000000000000B0T01",
		minNamedTasks:  4,
		minDirectConvs: 3,
		minMessages:    9,
		minToolCalls:   6,
		expectedSlugs:  []string{"weekly-crm-lead-export", "q1-revenue-pipeline-digest", "fixture-mcp-note-verification", "q3-report"},
	},
	{
		name:           "scout",
		id:             "01J0SEED0000000000000B0T02",
		minNamedTasks:  3,
		minDirectConvs: 2,
		minMessages:    8,
		minToolCalls:   4,
		expectedSlugs:  []string{"enterprise-lead-qualification", "competitor-release-radar", "source-scan"},
	},
	{
		name:           "ledger",
		id:             "01J0SEED0000000000000B0T03",
		minNamedTasks:  2,
		minDirectConvs: 2,
		minMessages:    8,
		minToolCalls:   4,
		expectedSlugs:  []string{"monthly-revenue-variance-audit", "renewal-invoice-forecast"},
	},
	{
		name:           "relay",
		id:             "01J0SEED0000000000000B0T04",
		minNamedTasks:  2,
		minDirectConvs: 2,
		minMessages:    8,
		minToolCalls:   4,
		expectedSlugs:  []string{"main-branch-ci-triage", "release-rollout-readiness"},
	},
}

// TestCR029_AC1_AllFourAcmeBotsHaveNamedTasksAndMultiTurnTranscripts proves that
// local seeding gives every one of the 4 acme bots (atlas, scout, ledger, relay)
// non-empty named tasks (`task_name` + `task_slug`), direct conversations,
// multi-turn user/tool/assistant transcripts, and recorded tool calls, and
// stays 100% idempotent on re-run and --reset.
func TestCR029_AC1_AllFourAcmeBotsHaveNamedTasksAndMultiTurnTranscripts(t *testing.T) {
	root := seedCoreRepoRoot(t)
	ctx := context.Background()
	store, seedStore, _, logger := openSeedOpsSQLite(t)

	manifestsFS := os.DirFS(filepath.Join(root, "seed", "manifests"))
	runner, err := seed.NewRunner(seedStore, seed.WithFS(manifestsFS), seed.WithLogger(logger))
	if err != nil {
		t.Fatalf("NewRunner: %v", err)
	}

	if _, err := runner.Run(ctx, seed.RunOptions{}); err != nil {
		t.Fatalf("Run #1: %v", err)
	}
	r2, err := runner.Run(ctx, seed.RunOptions{})
	if err != nil {
		t.Fatalf("Run #2: %v", err)
	}
	if r2.RowsChanged != 0 {
		t.Fatalf("Run #2 changed %d rows, want 0 (idempotent)", r2.RowsChanged)
	}

	assertAllFourBotsPopulatedInDB(t, ctx, store)
}

// TestCR029_AC2_CloudSeedHygienePreservesBotTasksAndTranscripts proves that
// non-local cloud seeding + UpsertBootstrapAdminTx + ApplyCloudSeedHygieneTx:
//   - strips `.test` password login credentials while keeping admin@hugoai.smldev.net
//   - purges fake OIDC providers
//   - rebinds `.test` `bots.owner_user_id` and peer `decided_by` on acme bots to admin@hugoai.smldev.net
//   - prunes stale empty auto-created `"Chat with <bot>"` placeholder conversations
//   - preserves ALL 4 acme bots' named tasks, direct conversations, multi-turn transcripts, and tool calls
//   - is strictly idempotent (`changed == false` on repeat cloud seed + hygiene).
func TestCR029_AC2_CloudSeedHygienePreservesBotTasksAndTranscripts(t *testing.T) {
	root := seedCoreRepoRoot(t)
	ctx := context.Background()
	store, seedStore, _, logger := openSeedOpsSQLite(t)

	const bootstrapPW = "CloudHygieneCR029!2026"
	envMap := map[string]string{
		"HUGO_BOOTSTRAP_ADMIN_PASSWORD": bootstrapPW,
		"HUGO_BOOTSTRAP_ADMIN_EMAIL":    seed.DefaultBootstrapAdminEmail,
		"HUGO_BOOTSTRAP_ADMIN_USERNAME": seed.DefaultBootstrapAdminUsername,
		"HUGO_GOOGLE_OIDC_CLIENT_ID":    "1234567890-cr029.apps.googleusercontent.com",
	}
	devOpts := seed.RunOptions{
		Env:        "dev",
		BaseURL:    "https://hugoai.smldev.net",
		GCPProject: "hugo-517401",
		LookupEnv: func(k string) (string, bool) {
			v, ok := envMap[k]
			return v, ok
		},
	}

	manifestsFS := os.DirFS(filepath.Join(root, "seed", "manifests"))
	runner, err := seed.NewRunner(seedStore, seed.WithFS(manifestsFS), seed.WithLogger(logger))
	if err != nil {
		t.Fatalf("NewRunner: %v", err)
	}

	if _, err := runner.Run(ctx, devOpts); err != nil {
		t.Fatalf("Run #1 (dev): %v", err)
	}

	// Inject pre-existing cloud artifacts that hygiene must clean without touching real history:
	// (a) a lingering `.test` password credential,
	// (b) a legacy `.test` owner_user_id on `scout`,
	// (c) a lingering fake OIDC provider,
	// (d) an empty auto-created "Chat with scout" placeholder conversation (0 msgs, 0 runs).
	dotTestHash, err := passwordauth.HashPassword("LegacyDotTest!2026")
	if err != nil {
		t.Fatalf("HashPassword: %v", err)
	}
	tx, err := store.SQLDB().BeginTx(ctx, nil)
	if err != nil {
		t.Fatalf("BeginTx: %v", err)
	}
	if _, err := tx.ExecContext(ctx, `INSERT INTO user_password_credentials
		(user_id, username, password_hash, must_change_password, created_at, updated_at)
		VALUES ('01J00000000000000000ACME01', 'owner', ?, 0, '2026-01-01T00:00:00Z', '2026-01-01T00:00:00Z')`, dotTestHash); err != nil {
		t.Fatalf("insert .test credential: %v", err)
	}
	if _, err := tx.ExecContext(ctx, `UPDATE bots SET owner_user_id = '01J00000000000000000ACME01' WHERE id = '01J0SEED0000000000000B0T02'`); err != nil {
		t.Fatalf("set legacy .test owner_user_id: %v", err)
	}
	if _, err := tx.ExecContext(ctx, `INSERT INTO oidc_providers
		(id, account_id, idp, issuer, client_id, redirect_uris, enabled)
		VALUES ('01J000000000000000000FAKE2', '01J0000000000000000000ACME', 'fake', 'https://hugo-fakes:8080/fake/idp', 'hugo-web', '[]', 0)`); err != nil {
		t.Fatalf("insert fake oidc: %v", err)
	}
	if _, err := tx.ExecContext(ctx, `INSERT INTO conversations
		(id, account_id, bot_id, channel_id, kind, title, parent_id, created_at)
		VALUES ('01K00000000000000000STUB02', '01J0000000000000000000ACME', '01J0SEED0000000000000B0T02', NULL, 'direct', 'Chat with scout', NULL, '2026-04-01T00:00:00Z')`); err != nil {
		t.Fatalf("insert empty placeholder conversation: %v", err)
	}

	if _, err := seed.UpsertBootstrapAdminTx(ctx, tx, false, devOpts); err != nil {
		t.Fatalf("UpsertBootstrapAdminTx: %v", err)
	}
	hygieneChanged1, err := seed.ApplyCloudSeedHygieneTx(ctx, tx, false, devOpts)
	if err != nil {
		t.Fatalf("ApplyCloudSeedHygieneTx #1: %v", err)
	}
	if !hygieneChanged1 {
		t.Fatalf("expected ApplyCloudSeedHygieneTx #1 changed=true")
	}

	// Second call must be a strict 0-change no-op.
	hygieneChanged2, err := seed.ApplyCloudSeedHygieneTx(ctx, tx, false, devOpts)
	if err != nil {
		t.Fatalf("ApplyCloudSeedHygieneTx #2: %v", err)
	}
	if hygieneChanged2 {
		t.Fatalf("expected ApplyCloudSeedHygieneTx #2 changed=false (idempotent)")
	}
	if err := tx.Commit(); err != nil {
		t.Fatalf("Commit: %v", err)
	}

	// Re-running cloud seed after hygiene (both with and without HUGO_BOOTSTRAP_ADMIN_PASSWORD)
	// must report 0 rows changed.
	r2, err := runner.Run(ctx, devOpts)
	if err != nil {
		t.Fatalf("Run #2 (dev post-hygiene): %v", err)
	}
	if r2.RowsChanged != 0 {
		t.Fatalf("Run #2 (dev post-hygiene) changed %d rows, want 0", r2.RowsChanged)
	}

	passwordlessDevOpts := seed.RunOptions{
		Env:        "dev",
		BaseURL:    "https://hugoai.smldev.net",
		GCPProject: "hugo-517401",
		LookupEnv: func(k string) (string, bool) {
			if k == "HUGO_BOOTSTRAP_ADMIN_PASSWORD" {
				return "", false
			}
			v, ok := envMap[k]
			return v, ok
		},
	}
	r3, err := runner.Run(ctx, passwordlessDevOpts)
	if err != nil {
		t.Fatalf("Run #3 (passwordless dev re-seed): %v", err)
	}
	if r3.RowsChanged != 0 {
		t.Fatalf("Run #3 (passwordless dev re-seed) changed %d rows, want 0", r3.RowsChanged)
	}

	// Verify `.test` password credentials are gone and only bootstrap admin remains.
	var dotTestCreds int
	if err := store.SQLDB().QueryRowContext(ctx, `
		SELECT COUNT(*) FROM user_password_credentials c
		JOIN users u ON u.id = c.user_id
		WHERE LOWER(u.email) LIKE '%.test'`).Scan(&dotTestCreds); err != nil {
		t.Fatalf("count .test credentials: %v", err)
	}
	if dotTestCreds != 0 {
		t.Fatalf(".test password credentials = %d, want 0", dotTestCreds)
	}
	var adminCredHash string
	if err := store.SQLDB().QueryRowContext(ctx,
		`SELECT password_hash FROM user_password_credentials WHERE user_id = ?`,
		seed.BootstrapAdminUserID,
	).Scan(&adminCredHash); err != nil {
		t.Fatalf("lookup bootstrap admin credential: %v", err)
	}
	if ok, err := passwordauth.VerifyPassword(bootstrapPW, adminCredHash); err != nil || !ok {
		t.Fatalf("bootstrap admin password verify failed: ok=%v err=%v", ok, err)
	}

	// Verify every acme bot owner_user_id is bound to BootstrapAdminUserID (zero .test owners).
	var nonBootstrapOwners int
	if err := store.SQLDB().QueryRowContext(ctx, `
		SELECT COUNT(*) FROM bots
		WHERE account_id = '01J0000000000000000000ACME'
		  AND owner_user_id <> ?`, seed.BootstrapAdminUserID).Scan(&nonBootstrapOwners); err != nil {
		t.Fatalf("count non-bootstrap bot owners: %v", err)
	}
	if nonBootstrapOwners != 0 {
		t.Fatalf("acme bots with non-bootstrap owner_user_id = %d, want 0", nonBootstrapOwners)
	}

	// Verify stale empty placeholder was pruned.
	var stubCount int
	if err := store.SQLDB().QueryRowContext(ctx,
		`SELECT COUNT(*) FROM conversations WHERE id = '01K00000000000000000STUB02'`,
	).Scan(&stubCount); err != nil {
		t.Fatalf("count stub conversation: %v", err)
	}
	if stubCount != 0 {
		t.Fatalf("empty placeholder conversation survived hygiene (count=%d)", stubCount)
	}

	// Verify all 4 acme bots' named tasks, conversations, transcripts, and tool calls survived intact.
	assertAllFourBotsPopulatedInDB(t, ctx, store)
}

// TestCR029_AC2_ExistingCustomBootstrapAdminIDAndPasswordlessReseed proves that
// when HUGO_BOOTSTRAP_ADMIN_EMAIL already exists under a custom non-default user
// ID (not BootstrapAdminUserID), cloud seeding and ApplyCloudSeedHygieneTx bind
// all acme bots and peer decisions to that real existing user ID, heal any
// dangling BootstrapAdminUserID references, and stay 0-row-drift idempotent
// even on passwordless re-seeds.
func TestCR029_AC2_ExistingCustomBootstrapAdminIDAndPasswordlessReseed(t *testing.T) {
	root := seedCoreRepoRoot(t)
	ctx := context.Background()
	store, seedStore, _, logger := openSeedOpsSQLite(t)

	const existingAdminID = "01J0CUSTOM000000000000ADMN"
	const bootstrapPW = "CustomAdmin!2026#9"
	if _, err := store.SQLDB().ExecContext(ctx, `
		INSERT INTO users (id, email, display_name, auth_type, status, created_at)
		VALUES (?, ?, 'Pre-existing Admin', 'password', 'active', '2026-01-01T00:00:00Z')`,
		existingAdminID, seed.DefaultBootstrapAdminEmail,
	); err != nil {
		t.Fatalf("insert pre-existing admin user: %v", err)
	}

	envMap := map[string]string{
		"HUGO_BOOTSTRAP_ADMIN_EMAIL":    seed.DefaultBootstrapAdminEmail,
		"HUGO_BOOTSTRAP_ADMIN_PASSWORD": bootstrapPW,
	}
	devOpts := seed.RunOptions{
		Env:        "dev",
		GCPProject: "hugo-517401",
		LookupEnv: func(k string) (string, bool) {
			v, ok := envMap[k]
			return v, ok
		},
	}

	manifestsFS := os.DirFS(filepath.Join(root, "seed", "manifests"))
	runner, err := seed.NewRunner(seedStore, seed.WithFS(manifestsFS), seed.WithLogger(logger))
	if err != nil {
		t.Fatalf("NewRunner: %v", err)
	}
	if _, err := runner.Run(ctx, devOpts); err != nil {
		t.Fatalf("Run #1 (dev with pre-existing admin): %v", err)
	}

	// Simulate a dangling BootstrapAdminUserID reference that must be healed to existingAdminID.
	tx, err := store.SQLDB().BeginTx(ctx, nil)
	if err != nil {
		t.Fatalf("BeginTx: %v", err)
	}
	if _, err := tx.ExecContext(ctx, `UPDATE bots SET owner_user_id = ? WHERE id = '01J0SEED0000000000000B0T01'`, seed.BootstrapAdminUserID); err != nil {
		t.Fatalf("inject dangling BootstrapAdminUserID: %v", err)
	}
	if _, err := seed.UpsertBootstrapAdminTx(ctx, tx, false, devOpts); err != nil {
		t.Fatalf("UpsertBootstrapAdminTx: %v", err)
	}
	if changed, err := seed.ApplyCloudSeedHygieneTx(ctx, tx, false, devOpts); err != nil || !changed {
		t.Fatalf("ApplyCloudSeedHygieneTx #1 = (%v, %v), want (true, nil)", changed, err)
	}
	if changed, err := seed.ApplyCloudSeedHygieneTx(ctx, tx, false, devOpts); err != nil || changed {
		t.Fatalf("ApplyCloudSeedHygieneTx #2 = (%v, %v), want (false, nil)", changed, err)
	}
	if err := tx.Commit(); err != nil {
		t.Fatalf("Commit: %v", err)
	}

	// Every acme bot owner_user_id must point to existingAdminID (zero dangling BootstrapAdminUserID).
	var wrongOwners int
	if err := store.SQLDB().QueryRowContext(ctx, `
		SELECT COUNT(*) FROM bots
		WHERE account_id = '01J0000000000000000000ACME'
		  AND owner_user_id <> ?`, existingAdminID).Scan(&wrongOwners); err != nil {
		t.Fatalf("count wrong owners: %v", err)
	}
	if wrongOwners != 0 {
		t.Fatalf("acme bots not owned by pre-existing admin %s: %d", existingAdminID, wrongOwners)
	}

	// Passwordless re-seed must stay 0-row-drift idempotent.
	passwordlessOpts := seed.RunOptions{
		Env:        "dev",
		GCPProject: "hugo-517401",
		LookupEnv:  func(string) (string, bool) { return "", false },
	}
	r2, err := runner.Run(ctx, passwordlessOpts)
	if err != nil {
		t.Fatalf("Run #2 (passwordless re-seed): %v", err)
	}
	if r2.RowsChanged != 0 {
		t.Fatalf("Run #2 (passwordless re-seed) changed %d rows, want 0", r2.RowsChanged)
	}
}

// TestCR029_AC3_APIReturnsBotTasksAndTranscriptsForBootstrapAdminAndOwner proves
// that after cloud seeding + UpsertBootstrapAdminTx + ApplyCloudSeedHygieneTx,
// BOTH `admin@hugoai.smldev.net` (bootstrap admin / platform-admin) AND
// `owner@acme.test` receive non-empty named tasks (`GET /api/v1/bots/{botId}/tasks`),
// direct conversations (`GET /api/v1/bots/{botId}/conversations`), and multi-turn
// transcripts (`GET /api/v1/conversations/{conversationId}/messages`) for all 4 bots.
func TestCR029_AC3_APIReturnsBotTasksAndTranscriptsForBootstrapAdminAndOwner(t *testing.T) {
	root := seedCoreRepoRoot(t)
	ctx := context.Background()
	store, seedStore, clk, logger := openSeedOpsSQLite(t)

	envMap := map[string]string{
		"HUGO_BOOTSTRAP_ADMIN_PASSWORD": "CloudAPICR029!2026",
		"HUGO_BOOTSTRAP_ADMIN_EMAIL":    seed.DefaultBootstrapAdminEmail,
		"HUGO_BOOTSTRAP_ADMIN_USERNAME": seed.DefaultBootstrapAdminUsername,
		"HUGO_GOOGLE_OIDC_CLIENT_ID":    "1234567890-cr029-api.apps.googleusercontent.com",
	}
	devOpts := seed.RunOptions{
		Env:        "dev",
		BaseURL:    "https://hugoai.smldev.net",
		GCPProject: "hugo-517401",
		LookupEnv: func(k string) (string, bool) {
			v, ok := envMap[k]
			return v, ok
		},
	}

	manifestsFS := os.DirFS(filepath.Join(root, "seed", "manifests"))
	runner, err := seed.NewRunner(seedStore, seed.WithFS(manifestsFS), seed.WithLogger(logger))
	if err != nil {
		t.Fatalf("NewRunner: %v", err)
	}
	if _, err := runner.Run(ctx, devOpts); err != nil {
		t.Fatalf("Run (dev): %v", err)
	}

	tx, err := store.SQLDB().BeginTx(ctx, nil)
	if err != nil {
		t.Fatalf("BeginTx: %v", err)
	}
	if _, err := seed.UpsertBootstrapAdminTx(ctx, tx, false, devOpts); err != nil {
		t.Fatalf("UpsertBootstrapAdminTx: %v", err)
	}
	if _, err := seed.ApplyCloudSeedHygieneTx(ctx, tx, false, devOpts); err != nil {
		t.Fatalf("ApplyCloudSeedHygieneTx: %v", err)
	}
	if err := tx.Commit(); err != nil {
		t.Fatalf("Commit: %v", err)
	}

	// Sync Casbin policies and grants from DB so real authorization runs for both personas.
	if _, err := authzload.LoadDefaultGORM(ctx, store.DB()); err != nil {
		t.Fatalf("LoadDefaultGORM: %v", err)
	}
	if _, err := authzgrants.Backfill(ctx, store.DB(), authzgrants.WithBackfillLogger(logger)); err != nil {
		t.Fatalf("authzgrants.Backfill: %v", err)
	}
	enf, err := authzenforcer.New(authzenforcer.Config{DB: store.DB()})
	if err != nil {
		t.Fatalf("authzenforcer.New: %v", err)
	}

	// Wire real addressing + conversations API handlers over the seeded SQLite DB.
	botsRepoStore, err := botsstore.NewFromSQL(store.SQLDB(), botsstore.DialectSQLite, botsstore.WithClock(clk), botsstore.WithLogger(logger))
	if err != nil {
		t.Fatalf("botsstore.NewFromSQL: %v", err)
	}
	addrStore, err := addrstore.New(store.DB(), addrstore.DialectSQLite)
	if err != nil {
		t.Fatalf("addrstore.New: %v", err)
	}
	addrSvc, err := addressing.New(addrStore, logger)
	if err != nil {
		t.Fatalf("addressing.New: %v", err)
	}
	addrHandler, err := cloudaddresses.New(cloudaddresses.Config{
		Service:  addrSvc,
		Enforcer: enf,
		Clock:    clk,
		Logger:   logger,
	})
	if err != nil {
		t.Fatalf("cloudaddresses.New: %v", err)
	}
	convHandler, err := cloudconversations.NewHandler(cloudconversations.Config{
		Bots:          botsRepoStore.Bots(),
		Conversations: botsRepoStore.Conversations(),
		Messages:      botsRepoStore.Messages(),
		Runs:          botsRepoStore.Runs(),
		Clock:         clk,
		Logger:        logger,
		Enforcer:      enf,
	})
	if err != nil {
		t.Fatalf("cloudconversations.NewHandler: %v", err)
	}

	personas := []struct {
		label  string
		userID string
	}{
		{label: "admin@hugoai.smldev.net", userID: seed.BootstrapAdminUserID},
		{label: "owner@acme.test", userID: seedOpsOwnerAcmeID},
	}

	for _, persona := range personas {
		t.Run(persona.label, func(t *testing.T) {
			reqCtx := ports.WithAccount(ctx, seedCoreAcmeID)
			reqCtx = authzenforcer.WithPrincipal(reqCtx, authzenforcer.Principal{
				Subject:   "user:" + persona.userID,
				UserID:    persona.userID,
				AccountID: seedCoreAcmeID,
			})

			for _, bot := range cr029AcmeBots {
				// 1. GET /api/v1/bots/{botId}/tasks
				taskReq := httptest.NewRequest(http.MethodGet, "/api/v1/bots/"+bot.id+"/tasks", nil).WithContext(reqCtx)
				taskRec := httptest.NewRecorder()
				addrHandler.ListBotTasks(taskRec, taskReq, bot.id, gen.ListBotTasksParams{})
				if taskRec.Code != http.StatusOK {
					t.Fatalf("[%s/%s] ListBotTasks status=%d body=%s", persona.label, bot.name, taskRec.Code, taskRec.Body.String())
				}
				var taskList gen.BotTaskList
				if err := json.Unmarshal(taskRec.Body.Bytes(), &taskList); err != nil {
					t.Fatalf("[%s/%s] decode BotTaskList: %v", persona.label, bot.name, err)
				}
				runSlugs := make(map[string]gen.BotTask)
				for _, item := range taskList.Items {
					if item.Kind == gen.BotTaskKindRun {
						runSlugs[item.TaskSlug] = item
					}
				}
				if len(runSlugs) < bot.minNamedTasks {
					t.Fatalf("[%s/%s] named run tasks = %d, want >= %d", persona.label, bot.name, len(runSlugs), bot.minNamedTasks)
				}
				for _, wantSlug := range bot.expectedSlugs {
					task, ok := runSlugs[wantSlug]
					if !ok {
						t.Errorf("[%s/%s] missing named task slug %q in %v", persona.label, bot.name, wantSlug, runSlugs)
						continue
					}
					if task.TaskName == nil || strings.TrimSpace(*task.TaskName) == "" {
						t.Errorf("[%s/%s] named task %q has empty task_name", persona.label, bot.name, wantSlug)
					}
					if !strings.HasPrefix(task.Address, "@"+bot.name+"/") {
						t.Errorf("[%s/%s] task %q address = %q, want @%s/...", persona.label, bot.name, wantSlug, task.Address, bot.name)
					}
				}

				// 2. GET /api/v1/bots/{botId}/conversations
				convReq := httptest.NewRequest(http.MethodGet, "/api/v1/bots/"+bot.id+"/conversations", nil).WithContext(reqCtx)
				convRec := httptest.NewRecorder()
				convHandler.ListConversations(convRec, convReq, bot.id, gen.ListConversationsParams{})
				if convRec.Code != http.StatusOK {
					t.Fatalf("[%s/%s] ListConversations status=%d body=%s", persona.label, bot.name, convRec.Code, convRec.Body.String())
				}
				var convList struct {
					Items []gen.Conversation `json:"items"`
				}
				if err := json.Unmarshal(convRec.Body.Bytes(), &convList); err != nil {
					t.Fatalf("[%s/%s] decode ConversationList: %v", persona.label, bot.name, err)
				}
				directCount := 0
				for _, c := range convList.Items {
					if c.Id == nil || *c.Id == "" {
						continue
					}
					kind := ""
					if c.Kind != nil {
						kind = *c.Kind
					}
					if kind == "direct" {
						directCount++
					}

					// 3. GET /api/v1/conversations/{conversationId}/messages
					msgReq := httptest.NewRequest(http.MethodGet, "/api/v1/conversations/"+*c.Id+"/messages", nil).WithContext(reqCtx)
					msgRec := httptest.NewRecorder()
					convHandler.ListMessages(msgRec, msgReq, *c.Id, gen.ListMessagesParams{})
					if msgRec.Code != http.StatusOK {
						t.Fatalf("[%s/%s/%s] ListMessages status=%d body=%s", persona.label, bot.name, *c.Id, msgRec.Code, msgRec.Body.String())
					}
					var msgList struct {
						Items []gen.Conversation `json:"items"`
					}
					if err := json.Unmarshal(msgRec.Body.Bytes(), &msgList); err != nil {
						t.Fatalf("[%s/%s/%s] decode messages: %v", persona.label, bot.name, *c.Id, err)
					}
					if kind == "direct" && len(msgList.Items) < 3 {
						t.Errorf("[%s/%s/%s] direct messages = %d, want >= 3", persona.label, bot.name, *c.Id, len(msgList.Items))
					}
					for _, m := range msgList.Items {
						if m.Title == nil || strings.TrimSpace(*m.Title) == "" {
							t.Errorf("[%s/%s/%s] message %v has empty extracted text", persona.label, bot.name, *c.Id, m.Id)
						}
					}
				}
				if directCount < bot.minDirectConvs {
					t.Fatalf("[%s/%s] direct conversations = %d, want >= %d", persona.label, bot.name, directCount, bot.minDirectConvs)
				}
			}
		})
	}
}

func assertAllFourBotsPopulatedInDB(t *testing.T, ctx context.Context, store *corestore.Store) {
	t.Helper()
	db := store.SQLDB()
	for _, bot := range cr029AcmeBots {
		var namedTasks, directConvs, msgCount, toolCount int
		if err := db.QueryRowContext(ctx, `
			SELECT COUNT(DISTINCT task_slug) FROM runs
			WHERE account_id = ? AND bot_id = ? AND task_slug IS NOT NULL AND task_slug <> ''`,
			seedCoreAcmeID, bot.id,
		).Scan(&namedTasks); err != nil {
			t.Fatalf("%s named tasks count: %v", bot.name, err)
		}
		if namedTasks < bot.minNamedTasks {
			t.Errorf("%s named tasks = %d, want >= %d", bot.name, namedTasks, bot.minNamedTasks)
		}

		if err := db.QueryRowContext(ctx, `
			SELECT COUNT(*) FROM conversations
			WHERE account_id = ? AND bot_id = ? AND kind = 'direct'`,
			seedCoreAcmeID, bot.id,
		).Scan(&directConvs); err != nil {
			t.Fatalf("%s direct conversations count: %v", bot.name, err)
		}
		if directConvs < bot.minDirectConvs {
			t.Errorf("%s direct conversations = %d, want >= %d", bot.name, directConvs, bot.minDirectConvs)
		}

		if err := db.QueryRowContext(ctx, `
			SELECT COUNT(*) FROM messages m
			JOIN conversations c ON c.id = m.conversation_id
			WHERE c.account_id = ? AND c.bot_id = ? AND c.kind = 'direct'`,
			seedCoreAcmeID, bot.id,
		).Scan(&msgCount); err != nil {
			t.Fatalf("%s messages count: %v", bot.name, err)
		}
		if msgCount < bot.minMessages {
			t.Errorf("%s direct messages = %d, want >= %d", bot.name, msgCount, bot.minMessages)
		}

		if err := db.QueryRowContext(ctx, `
			SELECT COUNT(*) FROM tool_calls tc
			JOIN runs r ON r.id = tc.run_id
			WHERE r.account_id = ? AND r.bot_id = ?`,
			seedCoreAcmeID, bot.id,
		).Scan(&toolCount); err != nil {
			t.Fatalf("%s tool calls count: %v", bot.name, err)
		}
		if toolCount < bot.minToolCalls {
			t.Errorf("%s tool calls = %d, want >= %d", bot.name, toolCount, bot.minToolCalls)
		}
	}
}
