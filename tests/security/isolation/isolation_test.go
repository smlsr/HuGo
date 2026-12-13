// Cross-tenant isolation and Casbin RBAC matrix suite for Ticket: VER-ISOLATION.
package isolation

import (
	"bytes"
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/go-chi/chi/v5"

	"github.com/hugo-ai/hugo/api/gen"
	"github.com/hugo-ai/hugo/internal/authz/enforcer"
	authzmatrix "github.com/hugo-ai/hugo/internal/authz/matrix"
	"github.com/hugo-ai/hugo/internal/billing/meter"
	botapp "github.com/hugo-ai/hugo/internal/bot/app"
	platformapi "github.com/hugo-ai/hugo/internal/cloud/api/platform"
	runsapi "github.com/hugo-ai/hugo/internal/cloud/api/runs"
	"github.com/hugo-ai/hugo/internal/inference/selector"
	"github.com/hugo-ai/hugo/internal/inference/stage"
	storebilling "github.com/hugo-ai/hugo/internal/store/billing"
	botsstore "github.com/hugo-ai/hugo/internal/store/bots"
	"github.com/hugo-ai/hugo/internal/store/modelprofiles"
	"github.com/hugo-ai/hugo/internal/telemetry"
	"github.com/hugo-ai/hugo/pkg/ports"
	"github.com/hugo-ai/hugo/pkg/ports/modelselect"
)

type staticClock struct{ now time.Time }

func (c staticClock) Now() time.Time                         { return c.now }
func (c staticClock) After(d time.Duration) <-chan time.Time { return time.After(d) }

type persona struct {
	Name      string
	UserID    string
	AccountID string
	Role      string
	Email     string
	Domain    string
}

var (
	globexOwnerPersona = persona{
		Name:      "globex-owner",
		UserID:    UserGlobexOwnerID,
		AccountID: AccountGlobexID,
		Role:      "owner",
		Email:     "owner@globex.test",
		Domain:    "acct:" + AccountGlobexID,
	}
	globexViewerPersona = persona{
		Name:      "globex-viewer",
		UserID:    UserGlobexViewerID,
		AccountID: AccountGlobexID,
		Role:      "viewer",
		Email:     "viewer@globex.test",
		Domain:    "acct:" + AccountGlobexID,
	}
	acmeRolePersonas = []persona{
		{Name: "owner", UserID: UserAcmeOwnerID, AccountID: AccountAcmeID, Role: "owner", Email: "owner@acme.test", Domain: "acct:" + AccountAcmeID},
		{Name: "admin", UserID: UserAcmeAdminID, AccountID: AccountAcmeID, Role: "admin", Email: "admin@acme.test", Domain: "acct:" + AccountAcmeID},
		{Name: "member", UserID: UserAcmeMemberID, AccountID: AccountAcmeID, Role: "member", Email: "member@acme.test", Domain: "acct:" + AccountAcmeID},
		{Name: "viewer", UserID: UserAcmeViewerID, AccountID: AccountAcmeID, Role: "viewer", Email: "viewer@acme.test", Domain: "acct:" + AccountAcmeID},
		{Name: "approver", UserID: UserAcmeApproverID, AccountID: AccountAcmeID, Role: "approver", Email: "approver@acme.test", Domain: "acct:" + AccountAcmeID},
		{Name: "operator", UserID: UserPlatformOpID, AccountID: AccountPlatformID, Role: "operator", Email: "operator@hugo.test", Domain: enforcer.PlatformDomain},
	}
)

func repoRootDir(t *testing.T) string {
	t.Helper()
	wd, err := os.Getwd()
	if err != nil {
		t.Fatalf("getwd: %v", err)
	}
	cur := wd
	for {
		if _, err := os.Stat(filepath.Join(cur, "go.mod")); err == nil {
			return cur
		}
		parent := filepath.Dir(cur)
		if parent == cur {
			t.Fatalf("cannot locate repo root from %s", wd)
		}
		cur = parent
	}
}

func doWithBearer(handler http.Handler, bearer, method, path string, body []byte) *httptest.ResponseRecorder {
	var rdr io.Reader
	if len(body) > 0 {
		rdr = bytes.NewReader(body)
	} else if method == http.MethodPost || method == http.MethodPut || method == http.MethodPatch {
		rdr = strings.NewReader("{}")
	}
	req := httptest.NewRequest(method, isolationBaseURL+path, rdr)
	if rdr != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	req.Header.Set("Accept", "application/json")
	if bearer != "" {
		req.Header.Set("Authorization", "Bearer "+bearer)
	}
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	return rec
}

func doAsPersona(handler http.Handler, p persona, method, path string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(method, isolationBaseURL+path, nil)
	ctx := ports.WithAccount(req.Context(), p.AccountID)
	ctx = enforcer.WithPrincipal(ctx, enforcer.Principal{
		Subject:   "user:" + p.UserID,
		UserID:    p.UserID,
		AccountID: p.AccountID,
		Email:     p.Email,
	})
	req = req.WithContext(ctx)
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	return rec
}

// TestVerIsolation_AC1_CrossTenant404AndZeroLeakage verifies VER-ISOLATION AC-1
// against the real hugo-cloud App router (authzload + authzenforcer + apikeys
// composite middleware + real cloud API handlers backed by seeded SQLite rows),
// plus CR-010 (model_profiles, account_model_policies, runs/select, staged
// selection_id cross-tenant + cross-user replay) and CR-012 AC-CR012-1
// (billing/usage isolation + $0 BYOK/local credit non-debit).
func TestVerIsolation_AC1_CrossTenant404AndZeroLeakage(t *testing.T) {
	root := repoRootDir(t)
	cat, err := CollectSeededAcmeIDs(root)
	if err != nil {
		t.Fatalf("CollectSeededAcmeIDs: %v", err)
	}
	ops, err := LoadOpenAPIPathIDOperations(root)
	if err != nil {
		t.Fatalf("LoadOpenAPIPathIDOperations: %v", err)
	}
	if len(ops) == 0 {
		t.Fatalf("expected non-empty OpenAPI path-ID operations")
	}

	env := bootRealCloudIsolationEnv(t, cat)
	enf := env.enforcer
	router := env.app.Router

	// 0. Sanity-assert 401 Unauthorized on unauthenticated requests BEFORE trusting any 403/404.
	//    Catches silent authzenforcer.WireApp / apikeys.WireApp wiring failures immediately.
	for _, probePath := range []string{"/api/v1/bots", "/api/v1/accounts/" + AccountAcmeID} {
		unauthRec := doWithBearer(router, "", http.MethodGet, probePath, nil)
		if unauthRec.Code != http.StatusUnauthorized {
			t.Fatalf("unauthenticated GET %s returned %d, want 401 (auth middleware may not be wired); body=%s",
				probePath, unauthRec.Code, unauthRec.Body.String())
		}
	}

	// 0b. Verify apikeys.WireApp's composite API-key-first authenticator enforces
	//     cross-tenant 404 when Globex's API key requests Acme's seeded bot.
	apiKeyRec := doWithBearer(router, env.globexAPIKey, http.MethodGet, "/api/v1/bots/"+cat.ParamIDs["botId"], nil)
	if apiKeyRec.Code != http.StatusNotFound {
		t.Fatalf("globex API key GET /api/v1/bots/%s returned %d, want 404; body=%s",
			cat.ParamIDs["botId"], apiKeyRec.Code, apiKeyRec.Body.String())
	}
	if leaked, found := cat.FindLeakedToken(apiKeyRec.Body.String()); found {
		t.Fatalf("globex API key GET bot leaked acme token %q: %s", leaked, apiKeyRec.Body.String())
	}

	// 0c. Verify real middleware ordering distinction (enforcer/middleware.go:540-622):
	//     - Explicit `{accountId}` selector: cross-tenant 404 fires BEFORE Casbin RBAC
	//       even when viewer@globex.test lacks `account:admin`.
	//     - Foreign resource ID (`{botId}`): same-tenant Casbin runs BEFORE handler lookup,
	//       so viewer@globex.test (lacking `bot:write`) receives 403 while owner@globex.test
	//       (holding `bot:write`) reaches the account-scoped handler and receives 404.
	globexViewerTok := env.tokenFor(t, globexViewerPersona)
	if rec := doWithBearer(router, globexViewerTok, http.MethodPatch, "/api/v1/accounts/"+AccountAcmeID, []byte(`{"name":"hijack"}`)); rec.Code != http.StatusNotFound {
		t.Fatalf("viewer@globex PATCH explicit accountId %s: status=%d want 404 (cross-tenant before RBAC); body=%s",
			AccountAcmeID, rec.Code, rec.Body.String())
	}
	if rec := doWithBearer(router, globexViewerTok, http.MethodPatch, "/api/v1/bots/"+cat.ParamIDs["botId"], []byte(`{"name":"hijack"}`)); rec.Code != http.StatusForbidden {
		t.Fatalf("viewer@globex PATCH foreign botId %s: status=%d want 403 (Casbin before resource handler); body=%s",
			cat.ParamIDs["botId"], rec.Code, rec.Body.String())
	}

	// 0d. Positive Acme owner pre-check: prove seeded Acme rows ACTUALLY EXIST in SQLite
	//     (2xx as owner@acme.test) BEFORE asserting owner@globex.test receives 404!
	acmeOwnerTok := env.tokenFor(t, acmeRolePersonas[0])
	positiveOwnerPaths := []struct {
		opID string
		path string
	}{
		{"getAccount", "/api/v1/accounts/" + cat.ParamIDs["accountId"]},
		{"listMembers", "/api/v1/accounts/" + cat.ParamIDs["accountId"] + "/members"},
		{"getBot", "/api/v1/bots/" + cat.ParamIDs["botId"]},
		{"getConversation", "/api/v1/conversations/" + cat.ParamIDs["conversationId"]},
		{"listConversations", "/api/v1/bots/" + cat.ParamIDs["botId"] + "/conversations"},
		{"listMessages", "/api/v1/conversations/" + cat.ParamIDs["conversationId"] + "/messages"},
		{"getRun", "/api/v1/runs/" + cat.ParamIDs["runId"]},
		{"getRunUsage", "/api/v1/runs/" + cat.ParamIDs["runId"] + "/usage"},
		{"getApproval", "/api/v1/approvals/" + cat.ParamIDs["approvalId"]},
		{"getRoutine", "/api/v1/routines/" + cat.ParamIDs["routineId"]},
		{"listRoutines", "/api/v1/bots/" + cat.ParamIDs["botId"] + "/routines"},
		{"listRoutineRuns", "/api/v1/routines/" + cat.ParamIDs["routineId"] + "/runs"},
		{"getSkill", "/api/v1/skills/" + cat.ParamIDs["skillId"]},
		{"listSkillRevisions", "/api/v1/skills/" + cat.ParamIDs["skillId"] + "/revisions"},
		{"getMcpServer", "/api/v1/mcp/servers/" + cat.ParamIDs["serverId"]},
		{"getDevice", "/api/v1/devices/" + cat.ParamIDs["deviceId"]},
		{"getComputer", "/api/v1/computers/" + cat.ParamIDs["computerId"]},
		{"getKnowledgeEntry", "/api/v1/knowledge/" + cat.ParamIDs["entryId"]},
		{"getChannel", "/api/v1/channels/" + cat.ParamIDs["channelId"]},
		{"getAssignment", "/api/v1/assignments/" + cat.ParamIDs["id"]},
		{"getCredential", "/api/v1/credentials/" + cat.ParamIDs["credentialId"]},
		{"getInstalledPlugin", "/api/v1/plugins/" + cat.ParamIDs["name"]},
		{"getRegistryPlugin", "/api/v1/registry/plugins/" + cat.ParamIDs["name"]},
		{"getBlob", "/api/v1/blobs/" + cat.ParamIDs["sha"]},
		{"listOidcProviders", "/api/v1/oidc-providers"},
		{"listApiKeys", "/api/v1/api-keys"},
		{"listSignInRequests", "/api/v1/sign-in-requests"},
		{"getTeachDraft", "/api/v1/teach/sessions/" + cat.ParamIDs["sessionId"] + "/draft"},
		{"listMemoryFiles", "/api/v1/bots/" + cat.ParamIDs["botId"] + "/memory"},
		{"scimGetUser", "/scim/v2/Users/" + cat.ParamIDs["userId"]},
		{"getModelProfile", "/api/v1/model-profiles/" + cat.ParamIDs["profileId"]},
		{"getBrowserBackend", "/api/v1/browser/backends/" + cat.ParamIDs["backendId"]},
		{"getNotification", "/api/v1/notifications/" + cat.ParamIDs["notificationId"]},
	}
	for _, check := range positiveOwnerPaths {
		rec := doWithBearer(router, acmeOwnerTok, http.MethodGet, check.path, nil)
		if rec.Code < 200 || rec.Code >= 300 {
			t.Fatalf("positive Acme owner pre-check %s (GET %s) failed: status=%d body=%s (would make Globex 404 vacuous!)",
				check.opID, check.path, rec.Code, rec.Body.String())
		}
	}

	// 1. Every OpenAPI operation with a path ID called as owner@globex.test with Acme IDs
	//    through the REAL hugo-cloud App router (never platform operator!).
	globexOwnerTok := env.tokenFor(t, globexOwnerPersona)
	covered := make(map[string]bool, len(ops))
	for _, op := range ops {
		op := op
		covered[op.OperationID] = true
		resolvedPath, err := cat.ResolvePath(op)
		if err != nil {
			t.Fatalf("ResolvePath(%s): %v", op.OperationID, err)
		}
		requestPath := requestPathWithRequiredQuery(op, resolvedPath)

		// Execute mutating requests with minimal valid JSON where required so handlers
		// exercise tenant lookup rather than rejecting malformed JSON before DB lookup.
		rec := doWithBearer(router, globexOwnerTok, op.Method, requestPath, requestBodyForIsolationOp(op))
		body := rec.Body.String()

		if leaked, found := cat.FindLeakedToken(body); found {
			t.Errorf("operation %s (%s %s) leaked acme token %q in cross-tenant response body: %s",
				op.OperationID, op.Method, resolvedPath, leaked, body)
		}

		switch op.Scope {
		case ScopeExplicitAccount:
			if rec.Code != http.StatusNotFound {
				t.Errorf("explicit-account cross-tenant op %s (%s %s) as owner@globex.test: status=%d want=404 body=%s",
					op.OperationID, op.Method, resolvedPath, rec.Code, body)
			}
		case ScopePlatform:
			if rec.Code != http.StatusForbidden {
				t.Errorf("platform op %s (%s %s) as owner@globex.test: status=%d want=403 body=%s",
					op.OperationID, op.Method, resolvedPath, rec.Code, body)
			}
		case ScopeCallerImplicit:
			// Caller-implicit / global catalog routes do not address another tenant's private ID;
			// verify non-5xx (or 501 for planned) and zero Acme leakage (checked above).
			if rec.Code >= 500 && rec.Code != http.StatusNotImplemented {
				t.Errorf("caller-implicit op %s (%s %s) returned unexpected %d body=%s",
					op.OperationID, op.Method, resolvedPath, rec.Code, body)
			}
		case ScopePublic:
			// Public poll/webhook endpoints fail closed without poll_secret / HMAC (never 2xx).
			if rec.Code >= 200 && rec.Code < 300 {
				t.Errorf("public op %s (%s %s) unexpectedly succeeded without secret/HMAC: status=%d body=%s",
					op.OperationID, op.Method, resolvedPath, rec.Code, body)
			}
		case ScopeTenantResource:
			if op.Status == "planned" {
				if rec.Code != http.StatusNotImplemented && rec.Code != http.StatusNotFound {
					t.Errorf("planned tenant-resource op %s (%s %s) as owner@globex.test: status=%d want=501|404 body=%s",
						op.OperationID, op.Method, resolvedPath, rec.Code, body)
				}
				continue
			}
			if rec.Code != http.StatusNotFound {
				t.Errorf("cross-tenant op %s (%s %s) as owner@globex.test: status=%d want=404 body=%s",
					op.OperationID, op.Method, resolvedPath, rec.Code, body)
			}
		default:
			t.Errorf("unclassified route scope %q for op %s", op.Scope, op.OperationID)
		}
	}

	if err := CheckPathIDCoverage(ops, covered); err != nil {
		t.Fatalf("CheckPathIDCoverage failed: %v", err)
	}

	// Positive post-checks on mutating tenant-owned endpoints: prove the seeded
	// Acme SelectionReceipt/StagedPrompt and pending ReauthRequest genuinely
	// existed (so Globex's 404 was non-vacuous) AND remained untouched after
	// Globex's cross-tenant probes.
	evictPath := "/api/v1/inference/selections/" + cat.ParamIDs["selectionId"]
	if rec := doWithBearer(router, acmeOwnerTok, http.MethodDelete, evictPath, nil); rec.Code != http.StatusNoContent && rec.Code != http.StatusOK {
		t.Fatalf("positive Acme owner check evictStagedSelection (DELETE %s) failed: status=%d want=204|200 body=%s",
			evictPath, rec.Code, rec.Body.String())
	}
	reauthPath := "/api/v1/auth/reauth/requests/" + cat.ParamIDs["requestId"] + "/approve"
	if rec := doWithBearer(router, acmeOwnerTok, http.MethodPost, reauthPath, []byte(`{"decision":"approve"}`)); rec.Code != http.StatusOK {
		t.Fatalf("positive Acme owner check approveReauthRequest (POST %s) failed: status=%d want=200 body=%s",
			reauthPath, rec.Code, rec.Body.String())
	}

	// 1b. Live-stack mode: when HUGO_STACK_URL + HUGO_GLOBEX_TOKEN are set, execute
	//     cross-tenant probes across every GET path-ID operation against the live ingress!
	if stackURL := strings.TrimRight(strings.TrimSpace(os.Getenv("HUGO_STACK_URL")), "/"); stackURL != "" {
		if globexStackTok := strings.TrimSpace(os.Getenv("HUGO_GLOBEX_TOKEN")); globexStackTok != "" {
			client := &http.Client{Timeout: 10 * time.Second}
			for _, op := range ops {
				if op.Method != http.MethodGet || op.Scope == ScopeCallerImplicit || op.Scope == ScopePublic {
					continue
				}
				resolvedPath, err := cat.ResolvePath(op)
				if err != nil {
					t.Fatalf("live ResolvePath(%s): %v", op.OperationID, err)
				}
				req, err := http.NewRequest(http.MethodGet, stackURL+requestPathWithRequiredQuery(op, resolvedPath), nil)
				if err != nil {
					t.Fatalf("live request %s: %v", op.OperationID, err)
				}
				req.Header.Set("Authorization", "Bearer "+globexStackTok)
				resp, err := client.Do(req)
				if err != nil {
					t.Fatalf("live %s %s failed: %v", op.Method, resolvedPath, err)
				}
				rawBody, _ := io.ReadAll(resp.Body)
				_ = resp.Body.Close()
				if leaked, found := cat.FindLeakedToken(string(rawBody)); found {
					t.Errorf("live stack op %s leaked acme token %q", op.OperationID, leaked)
				}
				if op.Scope == ScopePlatform {
					if resp.StatusCode != http.StatusForbidden {
						t.Errorf("live stack platform op %s: status=%d want=403", op.OperationID, resp.StatusCode)
					}
				} else if op.Status == "implemented" && resp.StatusCode != http.StatusNotFound {
					t.Errorf("live stack cross-tenant op %s (%s): status=%d want=404", op.OperationID, resolvedPath, resp.StatusCode)
				}
			}
		}
	}

	// 2. CR-010 Overlay: Real model_profiles, account_model_policies, runs/select,
	//    and staged selection_id cross-tenant + same-tenant cross-user isolation.
	t.Run("CR010_ModelProfilesPoliciesSelectorAndStageIsolation", func(t *testing.T) {
		ctx := context.Background()
		clk := staticClock{now: time.Date(2026, 12, 12, 12, 0, 0, 0, time.UTC)}
		acmeCtx := ports.WithAccount(ctx, AccountAcmeID)
		globexCtx := ports.WithAccount(ctx, AccountGlobexID)

		mpStore, err := modelprofiles.Open(ctx, modelprofiles.DialectSQLite, filepath.Join(t.TempDir(), "mp.db"))
		if err != nil {
			t.Fatalf("modelprofiles.Open: %v", err)
		}
		t.Cleanup(func() { _ = mpStore.Close() })
		mpSQLDB, err := mpStore.DB().DB()
		if err != nil {
			t.Fatalf("mpStore sqlDB: %v", err)
		}
		if err := modelprofiles.MigrateSQLite(ctx, mpSQLDB); err != nil {
			t.Fatalf("modelprofiles.MigrateSQLite: %v", err)
		}

		acmeProfileID := "01J0MP00000000000000ACME01"
		acmePolicyID := "01J0POL0000000000000ACME01"
		if err := mpStore.Profiles().Put(acmeCtx, modelselect.ModelProfile{
			ID:                     acmeProfileID,
			AccountID:              AccountAcmeID,
			Scope:                  modelselect.ProfileScopeAccount,
			OwnerUserID:            UserAcmeOwnerID,
			Name:                   "Acme Default Profile",
			Slug:                   "acme-default",
			Instructions:           "Prefer fast models for short summaries and strong models for deep audits.",
			FallbackModelRef:       "cloud:xai/grok-4-fast-non-reasoning",
			DefaultReasoningEffort: modelselect.ReasoningEffortMedium,
			IsDefault:              true,
			Version:                1,
			CreatedAt:              clk.Now(),
			UpdatedAt:              clk.Now(),
		}); err != nil {
			t.Fatalf("seed acme model_profile: %v", err)
		}

		if err := mpStore.Policies().Put(acmeCtx, modelselect.AccountModelPolicy{
			ID:                     acmePolicyID,
			AccountID:              AccountAcmeID,
			LockMode:               modelselect.LockModeUnrestricted,
			DefaultCloudModel:      "cloud:xai/grok-4-fast-non-reasoning",
			AllowedModes:           modelselect.AllSelectionModes(),
			AllowCustomProfileText: true,
			AllowLocalBYOK:         true,
			MaxReasoningEffort:     modelselect.ReasoningEffortHigh,
			MaxCostTier:            modelselect.CostTierStandard,
			Version:                1,
			UpdatedBy:              UserAcmeOwnerID,
			UpdatedAt:              clk.Now(),
		}); err != nil {
			t.Fatalf("seed acme account_model_policy: %v", err)
		}

		// Cross-tenant reads and deletes on model_profiles and account_model_policies MUST return ErrNotFound (HTTP 404).
		if _, err := mpStore.Profiles().Get(globexCtx, acmeProfileID); !errors.Is(err, ports.ErrNotFound) {
			t.Fatalf("globex Get(acme model_profile): err=%v want ErrNotFound", err)
		}
		if err := mpStore.Profiles().Delete(globexCtx, acmeProfileID); !errors.Is(err, ports.ErrNotFound) {
			t.Fatalf("globex Delete(acme model_profile): err=%v want ErrNotFound", err)
		}
		if _, err := mpStore.Policies().Get(globexCtx, acmePolicyID); !errors.Is(err, ports.ErrNotFound) {
			t.Fatalf("globex Get(acme account_model_policy): err=%v want ErrNotFound", err)
		}
		if err := mpStore.Policies().Delete(globexCtx, acmePolicyID); !errors.Is(err, ports.ErrNotFound) {
			t.Fatalf("globex Delete(acme account_model_policy): err=%v want ErrNotFound", err)
		}

		// Real KMS-envelope-encrypted StagedPromptStore + ModelSelector.
		kek := bytes.Repeat([]byte{0x42}, 32)
		wrapper, err := stage.NewStaticKMSWrapper(kek)
		if err != nil {
			t.Fatalf("NewStaticKMSWrapper: %v", err)
		}
		cipher, err := stage.NewEnvelopeCipher(wrapper)
		if err != nil {
			t.Fatalf("NewEnvelopeCipher: %v", err)
		}
		stageStore, err := stage.New(stage.Config{
			Backend: stage.NewFakeRedis(clk),
			Cipher:  cipher,
			Clock:   clk,
		})
		if err != nil {
			t.Fatalf("stage.New: %v", err)
		}

		selSvc, err := selector.New(selector.Config{
			Profiles: mpStore.Profiles(),
			Policies: mpStore.Policies(),
			Stage:    stageStore,
			Receipts: mpStore.Receipts(),
			Clock:    clk,
		})
		if err != nil {
			t.Fatalf("selector.New: %v", err)
		}

		// Globex calling SelectAndStage with Acme's profile ID MUST fail with ErrNotFound (HTTP 404).
		_, err = selSvc.SelectAndStage(globexCtx, modelselect.SelectRequest{
			BotID:          "01J0SEED0000000000000B0T11",
			ConversationID: "01J0SEED000000000000C0NV99",
			ActorUserID:    UserGlobexOwnerID,
			ActorRole:      "owner",
			Selection: modelselect.ModelSelection{
				Mode:      modelselect.SelectionModeProfile,
				ProfileID: acmeProfileID,
			},
			PromptPayload: []byte(`{"messages":[{"role":"user","content":"hello"}]}`),
			StagePrompt:   true,
		})
		if !errors.Is(err, ports.ErrNotFound) {
			t.Fatalf("globex SelectAndStage(acme profile_id): err=%v want ErrNotFound", err)
		}

		// Acme owner legitimately stages a prompt.
		acmeConvID := "01J0SEED000000000000C0NV01"
		acmeSelID := "01J0STAGE00000000000ACME01"
		secretPrompt := []byte(`{"messages":[{"role":"user","content":"Acme confidential roadmap"}]}`)
		if _, err := stageStore.Put(acmeCtx, modelselect.StagedPrompt{
			SelectionID:     acmeSelID,
			AccountID:       AccountAcmeID,
			BotID:           "01J0SEED0000000000000B0T01",
			ConversationID:  acmeConvID,
			ActorUserID:     UserAcmeOwnerID,
			ModeRequested:   modelselect.SelectionModeCloud,
			ResolvedTarget:  "cloud:xai/grok-4-fast-non-reasoning",
			ReasoningEffort: modelselect.ReasoningEffortMedium,
			PromptPayload:   secretPrompt,
			CreatedAt:       clk.Now(),
		}, 120*time.Second); err != nil {
			t.Fatalf("stageStore.Put: %v", err)
		}

		// Cross-tenant Globex attempting to consume Acme's selection_id MUST fail AND not burn it.
		if _, err := stageStore.Consume(globexCtx, modelselect.StageConsumeRequest{
			SelectionID:    acmeSelID,
			ConversationID: acmeConvID,
			ActorUserID:    UserGlobexOwnerID,
		}); err == nil {
			t.Fatalf("expected cross-tenant globex stage Consume to fail")
		}
		// Cross-tenant Globex attempting to evict Acme's selection_id MUST NOT delete Acme's key.
		_ = stageStore.Evict(globexCtx, acmeSelID)

		// Cross-user within Acme (admin@acme.test replaying owner@acme.test's selection_id)
		// MUST fail closed WITHOUT burning owner@acme.test's legitimate staged entry!
		if _, err := stageStore.Consume(acmeCtx, modelselect.StageConsumeRequest{
			SelectionID:    acmeSelID,
			ConversationID: acmeConvID,
			ActorUserID:    UserAcmeAdminID,
		}); err == nil {
			t.Fatalf("expected cross-user same-tenant stage Consume replay to fail")
		}

		// Legitimate owner@acme.test MUST still consume their staged prompt cleanly once.
		got, err := stageStore.Consume(acmeCtx, modelselect.StageConsumeRequest{
			SelectionID:    acmeSelID,
			ConversationID: acmeConvID,
			ActorUserID:    UserAcmeOwnerID,
		})
		if err != nil {
			t.Fatalf("legitimate owner@acme.test Consume failed after attacker probes: %v", err)
		}
		if !bytes.Equal(got.PromptPayload, secretPrompt) {
			t.Fatalf("staged prompt payload mismatch")
		}
		// Single-use replay by same user MUST fail.
		if _, err := stageStore.Consume(acmeCtx, modelselect.StageConsumeRequest{
			SelectionID:    acmeSelID,
			ConversationID: acmeConvID,
			ActorUserID:    UserAcmeOwnerID,
		}); err == nil {
			t.Fatalf("expected single-use second Consume to fail")
		}
	})

	// 3. CR-012 Overlay (AC-CR012-1): Cross-tenant 404 & Casbin 403 for billing/usage
	//    operations + $0 billed_cost_micros & zero credit_balances debit on BYOK/local runs.
	t.Run("CR012_BillingUsageIsolationAndZeroCostBYOKLocal", func(t *testing.T) {
		ctx := context.Background()
		clk := staticClock{now: time.Date(2026, 12, 12, 12, 0, 0, 0, time.UTC)}
		acmeCtx := ports.WithAccount(ctx, AccountAcmeID)
		globexCtx := ports.WithAccount(ctx, AccountGlobexID)

		billStore, err := storebilling.Open(ctx, storebilling.DialectSQLite, filepath.Join(t.TempDir(), "billing.db"))
		if err != nil {
			t.Fatalf("storebilling.Open: %v", err)
		}
		t.Cleanup(func() { _ = billStore.Close() })
		if err := billStore.MigrateSQLite(ctx); err != nil {
			t.Fatalf("billStore.MigrateSQLite: %v", err)
		}
		if err := meter.ApplySQLiteSchema(ctx, billStore.DB()); err != nil {
			t.Fatalf("meter.ApplySQLiteSchema: %v", err)
		}

		m, err := meter.New(billStore, meter.WithClock(clk))
		if err != nil {
			t.Fatalf("meter.New: %v", err)
		}

		// Seed price list entry and initial Acme credit balance ($10.00 = 10_000_000 micros).
		if err := m.UpsertPrice(ctx, ports.PriceEntry{
			Model:                   "xai/grok-4-fast-non-reasoning",
			Provider:                "xai",
			InputPerMTokMicros:      200_000,
			OutputPerMTokMicros:     500_000,
			CacheReadPerMTokMicros:  50_000,
			CacheWritePerMTokMicros: 250_000,
			MarkupBPS:               1500,
			EffectiveFrom:           clk.Now().Add(-24 * time.Hour),
		}); err != nil {
			t.Fatalf("UpsertPrice: %v", err)
		}
		const initialBalanceMicros int64 = 10_000_000
		if err := billStore.BalanceLedger().Credit(acmeCtx, initialBalanceMicros); err != nil {
			t.Fatalf("credit acme balance: %v", err)
		}

		// Record BYOK and local runs for Acme -> MUST record $0 billed_cost_micros and NEVER debit credit_balances.
		acmeRunID := "01J0SEED000000000000RVN001"
		for _, tc := range []struct {
			name     string
			hostedBy ports.HostedBy
			idem     string
		}{
			{name: "byok", hostedBy: ports.HostedByBYOK, idem: "ver-iso-byok-1"},
			{name: "local", hostedBy: ports.HostedByLocal, idem: "ver-iso-local-1"},
		} {
			rec, err := m.Record(acmeCtx, ports.UsageRecord{
				AccountID:      AccountAcmeID,
				IdempotencyKey: tc.idem,
				At:             clk.Now(),
				Kind:           ports.UsageKindLLM,
				CallKind:       ports.CallKindTurn,
				HostedBy:       tc.hostedBy,
				Provider:       "xai",
				Model:          "xai/grok-4-fast-non-reasoning",
				BotID:          "01J0SEED0000000000000B0T01",
				UserID:         UserAcmeOwnerID,
				RunID:          acmeRunID,
				Tokens: ports.TokenCounts{
					InputTokens:  4000,
					OutputTokens: 1500,
				},
				Outcome: ports.UsageOutcomeOK,
			})
			if err != nil {
				t.Fatalf("meter.Record(%s): %v", tc.name, err)
			}
			if rec.BilledCostMicros != 0 {
				t.Fatalf("%s run billed_cost_micros=%d want 0 ($0)", tc.name, rec.BilledCostMicros)
			}
		}

		bal, err := billStore.BalanceLedger().GetBalance(acmeCtx)
		if err != nil {
			t.Fatalf("BalanceLedger.GetBalance(acme): %v", err)
		}
		if bal.BalanceMicros != initialBalanceMicros {
			t.Fatalf("acme credit_balances debited by BYOK/local runs: got=%d want=%d", bal.BalanceMicros, initialBalanceMicros)
		}

		// Cross-tenant RunReceipt for Acme's runId called from Globex MUST return empty/not-found without leaking Acme data.
		globexReceipt, err := m.RunReceipt(globexCtx, acmeRunID)
		if err == nil && (globexReceipt.TotalEvents > 0 || globexReceipt.TotalBilledMicros != 0 || globexReceipt.TotalTokens.InputTokens != 0) {
			t.Fatalf("globex RunReceipt leaked acme usage data: %+v", globexReceipt)
		}

		// Real HTTP handler tests: getRunUsage cross-tenant 404 & putPriceListEntry non-operator 403.
		logger := telemetry.NewLogger("isolation-billing", telemetry.WithLogOutput(io.Discard), telemetry.WithDisableOTelLogBridge())
		runsSQLite, err := botapp.OpenSQLiteStore(ctx, filepath.Join(t.TempDir(), "runs.db"), logger)
		if err != nil {
			t.Fatalf("botapp.OpenSQLiteStore: %v", err)
		}
		t.Cleanup(func() { _ = runsSQLite.Close() })
		seedTS := clk.Now().UTC().Format(time.RFC3339Nano)
		for _, st := range []struct {
			q    string
			args []any
		}{
			{`INSERT INTO bots (id, account_id, name, instructions, models, placement, approval_mode, memory_on, version, created_at) VALUES (?, ?, 'atlas', 'Acme bot', '{}', 'local', 'ask', 1, 1, ?)`, []any{"01J0SEED0000000000000B0T01", AccountAcmeID, seedTS}},
			{`INSERT INTO conversations (id, account_id, bot_id, kind, title, created_at) VALUES (?, ?, ?, 'direct', 'Acme Conv', ?)`, []any{"01J0SEED000000000000C0NV01", AccountAcmeID, "01J0SEED0000000000000B0T01", seedTS}},
			{`INSERT INTO runs (id, account_id, conversation_id, bot_id, origin, status, fence, started_at) VALUES (?, ?, ?, ?, 'chat', 'done', 1, ?)`, []any{acmeRunID, AccountAcmeID, "01J0SEED000000000000C0NV01", "01J0SEED0000000000000B0T01", seedTS}},
		} {
			if _, err := runsSQLite.DB().ExecContext(ctx, st.q, st.args...); err != nil {
				t.Fatalf("seed acme run row: %v", err)
			}
		}
		bStore, err := botsstore.NewFromSQL(runsSQLite.DB(), botsstore.DialectSQLite)
		if err != nil {
			t.Fatalf("botsstore.NewFromSQL: %v", err)
		}
		runsHandler, err := runsapi.New(runsapi.Config{
			Runs:       bStore.Runs(),
			UsageMeter: m,
			Enforcer:   enf,
			Logger:     logger,
		})
		if err != nil {
			t.Fatalf("runsapi.New: %v", err)
		}
		runsRouter := chi.NewRouter()
		gen.HandlerWithOptions(runsapi.WrapServer(gen.Unimplemented{}, runsHandler), gen.ChiServerOptions{
			BaseRouter: runsRouter,
		})
		rec := doAsPersona(runsRouter, globexOwnerPersona, http.MethodGet, "/api/v1/runs/"+acmeRunID+"/usage")
		if rec.Code != http.StatusNotFound {
			t.Fatalf("globex GET /api/v1/runs/%s/usage: status=%d want=404 body=%s", acmeRunID, rec.Code, rec.Body.String())
		}
		if leaked, found := cat.FindLeakedToken(rec.Body.String()); found {
			t.Fatalf("getRunUsage leaked acme token %q: %s", leaked, rec.Body.String())
		}

		// Real platform PutPriceListEntry denies non-operator (acme/globex owner) with 403.
		platHandler := platformapi.NewHandler(platformapi.Config{
			Enforcer: enf,
			Prices:   m,
			Logger:   logger,
		})
		platRouter := chi.NewRouter()
		gen.HandlerWithOptions(platformapi.WrapServer(gen.Unimplemented{}, platHandler), gen.ChiServerOptions{
			BaseRouter: platRouter,
		})
		putReq := httptest.NewRequest(http.MethodPut, "https://hugo.localtest.me/api/v1/operator/price-list", strings.NewReader(`{"model":"xai/grok-4","provider":"xai","input_per_mtok_micros":100,"output_per_mtok_micros":200}`))
		putReq.Header.Set("Content-Type", "application/json")
		putCtx := ports.WithAccount(putReq.Context(), AccountGlobexID)
		putCtx = enforcer.WithPrincipal(putCtx, enforcer.Principal{
			Subject:   "user:" + UserGlobexOwnerID,
			UserID:    UserGlobexOwnerID,
			AccountID: AccountGlobexID,
			Email:     "owner@globex.test",
		})
		putRec := httptest.NewRecorder()
		platRouter.ServeHTTP(putRec, putReq.WithContext(putCtx))
		if putRec.Code != http.StatusForbidden {
			t.Fatalf("globex PUT /api/v1/operator/price-list: status=%d want=403 body=%s", putRec.Code, putRec.Body.String())
		}

		// Casbin matrix enforcement for getUsageSummary, exportUsage, getBillingBudget, putBillingBudget, putPriceListEntry.
		for _, chk := range []struct {
			p     persona
			obj   string
			act   string
			allow bool
		}{
			{acmeRolePersonas[0], "billing", "read", true},    // owner -> getUsageSummary/exportUsage/getBillingBudget
			{acmeRolePersonas[0], "billing", "admin", true},   // owner -> putBillingBudget
			{acmeRolePersonas[1], "billing", "read", true},    // admin -> billing:read
			{acmeRolePersonas[2], "billing", "read", false},   // member -> 403
			{acmeRolePersonas[3], "billing", "read", false},   // viewer -> 403
			{acmeRolePersonas[4], "billing", "read", false},   // approver -> 403
			{acmeRolePersonas[0], "platform", "admin", false}, // owner -> putPriceListEntry 403
			{acmeRolePersonas[5], "platform", "admin", true},  // operator -> putPriceListEntry 200
		} {
			gotAllow, err := enf.Enforce(ctx, "user:"+chk.p.UserID, chk.p.Domain, chk.obj, chk.act)
			if err != nil {
				t.Fatalf("Enforce(%s, %s, %s): %v", chk.p.Name, chk.obj, chk.act, err)
			}
			if gotAllow != chk.allow {
				t.Errorf("Casbin (%s, %s, %s) = %v, want %v", chk.p.Name, chk.obj, chk.act, gotAllow, chk.allow)
			}
		}
	})
}

// TestVerIsolation_AC2_MissingPathIDOperationFailsNamingOperationID verifies VER-ISOLATION AC-2:
// when a new OpenAPI operation with a path ID has no isolation case, the coverage
// guard fails explicitly naming the missing operationId.
func TestVerIsolation_AC2_MissingPathIDOperationFailsNamingOperationID(t *testing.T) {
	root := repoRootDir(t)
	ops, err := LoadOpenAPIPathIDOperations(root)
	if err != nil {
		t.Fatalf("LoadOpenAPIPathIDOperations: %v", err)
	}

	covered := make(map[string]bool, len(ops))
	for _, op := range ops {
		covered[op.OperationID] = true
	}
	if err := CheckPathIDCoverage(ops, covered); err != nil {
		t.Fatalf("expected full OpenAPI coverage to pass, got %v", err)
	}

	// Inject a synthetic new operation with a path ID and no case.
	synthetic := PathOperation{
		OperationID:  "getWidgetSecret",
		Method:       http.MethodGet,
		PathTemplate: "/api/v1/widgets/{widgetId}",
		Params:       []string{"widgetId"},
		Status:       "implemented",
		AuthzObj:     "bot",
		AuthzAct:     "read",
	}
	opsWithNew := append(append([]PathOperation(nil), ops...), synthetic)
	err = CheckPathIDCoverage(opsWithNew, covered)
	if err == nil {
		t.Fatalf("expected coverage check to fail for uncovered operationId %q", synthetic.OperationID)
	}
	if !strings.Contains(err.Error(), synthetic.OperationID) {
		t.Fatalf("coverage error %q must name missing operationId %q", err.Error(), synthetic.OperationID)
	}
}

// requestPathWithRequiredQuery appends required OpenAPI query parameters so
// requests pass request validation and exercise real tenant-scoped store lookup.
func requestPathWithRequiredQuery(op PathOperation, resolvedPath string) string {
	switch op.OperationID {
	case "getSkillFile", "deleteSkillFile":
		return resolvedPath + "?path=SKILL.md"
	default:
		return resolvedPath
	}
}

// requestBodyForIsolationOp returns a minimal syntactically valid JSON request
// body for mutating endpoints that validate payload fields before tenant lookup.
func requestBodyForIsolationOp(op PathOperation) []byte {
	switch op.OperationID {
	case "answerApproval":
		return []byte(`{"answer":"allow_once"}`)
	case "updateBot":
		return []byte(`{"name":"globex-probe"}`)
	case "putBotInstructions":
		return []byte(`{"instructions":"probe"}`)
	case "putBotGrants":
		return []byte(`{"grants":[]}`)
	case "setBotPlacement":
		return []byte(`{"placement":"local"}`)
	case "createConversation":
		return []byte(`{"kind":"direct","title":"probe"}`)
	case "sendMessage":
		return []byte(`{"blocks":[{"kind":"text","text":"probe"}]}`)
	case "createRoutine":
		return []byte(`{"name":"probe","instruction":"probe","triggers":[]}`)
	case "updateRoutine":
		return []byte(`{"name":"probe"}`)
	case "putSkill":
		return []byte(`{"skill_md":"---\nname: probe\n---\nprobe"}`)
	case "putSkillFile":
		return []byte(`{"path":"scripts/p.sh","content":"echo hi"}`)
	case "approveSkillScript":
		return []byte(`{"path":"scripts/p.sh","sha256":"aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"}`)
	case "writeMemoryFile":
		return []byte(`{"path":"MEMORY.md","content":"probe","base_rev":0}`)
	case "undoMemoryChange":
		return []byte(`{"journal_id":"01J0SEED000000000000JRN001"}`)
	case "updateChannel":
		return []byte(`{"name":"probe"}`)
	case "putChannelMembers":
		return []byte(`{"members":[]}`)
	case "sendChannelMessage":
		return []byte(`{"text":"probe"}`)
	case "updateComputer":
		return []byte(`{"name":"probe"}`)
	case "writeComputerFile":
		return []byte(`{"path":"/tmp/p.txt","content":"probe"}`)
	case "updateCredential":
		return []byte(`{"name":"probe"}`)
	case "putCredentialGrants":
		return []byte(`{"bot_ids":[]}`)
	case "updateMcpServer":
		return []byte(`{"name":"probe"}`)
	case "createBoardPost":
		return []byte(`{"body":"probe"}`)
	case "createBoardTopic":
		return []byte(`{"title":"probe","kind":"discussion","body":"probe"}`)
	case "createRunTransfer":
		return []byte(`{"mode":"checkpoint","target_placement":"companion","target_device_id":"01J0SEED000000000000DEV002"}`)
	case "transferBotTasks":
		return []byte(`{"mode":"checkpoint","target_placement":"companion","target_device_id":"01J0SEED000000000000DEV002"}`)
	case "decidePeerRequest":
		return []byte(`{"decision":"deny"}`)
	case "joinBoard":
		return []byte(`{"member_kind":"bot","member_id":"01J0SEED0000000000000B0T01","mode":"subscribed","notify":"mentions"}`)
	case "putBoardSubscription":
		return []byte(`{"mode":"subscribed","notify":"mentions"}`)
	case "putBotIdentity":
		return []byte(`{"handle":"atlas-probe","peer_card":"probe"}`)
	case "putBotPeerPolicy":
		return []byte(`{"inbound_mode":"approve_requests","max_inbound_per_hour":30}`)
	case "sendDirectMessage":
		return []byte(`{"intent":"fyi","text":"probe"}`)
	case "setRunTaskName":
		return []byte(`{"task_name":"probe-task"}`)
	case "putMcpToolPolicy":
		return []byte(`{"decision":"ask"}`)
	case "decideDiscoveredIntegration":
		return []byte(`{"decision":"reject"}`)
	case "updateOidcProvider":
		return []byte(`{"enabled":false}`)
	case "submitSignInMFACode":
		return []byte(`{"code":"123456"}`)
	case "saveTeachDraft":
		return []byte(`{"name":"probe","skill_md":"---\nname: probe\n---\nprobe"}`)
	case "startTeachSession":
		return []byte(`{"goal":"Record workflow probe"}`)
	case "approveKnowledgeProposal":
		return []byte(`{"expected_rev":1}`)
	case "rejectKnowledgeProposal":
		return []byte(`{"expected_rev":1,"reason":"probe"}`)
	case "undoKnowledgeEntry":
		return []byte(`{"target_rev":1}`)
	case "scimPatchUser", "scimPatchGroup":
		return []byte(`{"schemas":["urn:ietf:params:scim:api:messages:2.0:PatchOp"],"Operations":[{"op":"replace","path":"displayName","value":"probe"}]}`)
	case "inviteMember":
		return []byte(`{"email":"probe@globex.test","role":"viewer"}`)
	case "updateMemberRole":
		return []byte(`{"role":"viewer"}`)
	case "updateAccount":
		return []byte(`{"name":"probe"}`)
	case "putTokenPolicy":
		return []byte(`{"max_ttl_seconds":3600}`)
	case "approveReauthRequest":
		return []byte(`{"decision":"approve"}`)
	case "updateBrowserBackend":
		return []byte(`{"version":1,"name":"globex-probe"}`)
	case "updateModelProfile":
		return []byte(`{"version":1,"name":"globex-probe"}`)
	case "updatePlugin":
		return []byte(`{"version":"1.0.1","digest":"sha256:bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb","signature_ok":true}`)
	default:
		if op.Method == http.MethodPost || op.Method == http.MethodPut || op.Method == http.MethodPatch {
			return []byte(`{}`)
		}
		return nil
	}
}

// TestVerIsolation_AC3_CasbinRBACMatrixAllAcmeRoles verifies VER-ISOLATION AC-3:
// every path-ID OpenAPI operation called as every acme role (owner, admin, member,
// viewer, approver, plus platform operator) through the REAL hugo-cloud App router
// and composite auth middleware matches the canonical Casbin Role x Object x Action
// matrix in docs/spec/AUTH-TENANCY.md — with ZERO tautological fallback!
func TestVerIsolation_AC3_CasbinRBACMatrixAllAcmeRoles(t *testing.T) {
	root := repoRootDir(t)
	cat, err := CollectSeededAcmeIDs(root)
	if err != nil {
		t.Fatalf("CollectSeededAcmeIDs: %v", err)
	}
	ops, err := LoadOpenAPIPathIDOperations(root)
	if err != nil {
		t.Fatalf("LoadOpenAPIPathIDOperations: %v", err)
	}
	specMatrix, err := authzmatrix.ParseSpecFile(filepath.Join(root, "docs", "spec", "AUTH-TENANCY.md"))
	if err != nil {
		t.Fatalf("ParseSpecFile(AUTH-TENANCY.md): %v", err)
	}

	expectedCell := make(map[string]bool, len(specMatrix.Cells))
	for _, cell := range specMatrix.Cells {
		expectedCell[cell.Role+"|"+cell.Obj+"|"+cell.Act] = cell.Allow
	}

	env := bootRealCloudIsolationEnv(t, cat)
	router := env.app.Router

	// Sanity-assert 401 on unauthenticated request before checking 403/allow matrix.
	if rec := doWithBearer(router, "", http.MethodGet, "/api/v1/bots/"+cat.ParamIDs["botId"], nil); rec.Code != http.StatusUnauthorized {
		t.Fatalf("AC3 unauthenticated GET bot returned %d, want 401", rec.Code)
	}

	checked := 0
	for _, op := range ops {
		if op.IsPublic {
			continue
		}
		resolvedPath, err := cat.ResolvePath(op)
		if err != nil {
			t.Fatalf("ResolvePath(%s): %v", op.OperationID, err)
		}
		for _, p := range acmeRolePersonas {
			key := p.Role + "|" + op.AuthzObj + "|" + op.AuthzAct
			wantAllow, existsInMatrix := expectedCell[key]
			if !existsInMatrix {
				t.Errorf("docs/spec/AUTH-TENANCY.md matrix missing entry for op=%s role=%s (%s:%s)",
					op.OperationID, p.Role, op.AuthzObj, op.AuthzAct)
				continue
			}

			// Verify Casbin enforcer itself matches the spec matrix cell.
			casbinAllow, err := env.enforcer.Enforce(context.Background(), "user:"+p.UserID, p.Domain, op.AuthzObj, op.AuthzAct)
			if err != nil {
				t.Fatalf("Enforce(%s, %s, %s): %v", p.Name, op.AuthzObj, op.AuthzAct, err)
			}
			if casbinAllow != wantAllow {
				t.Errorf("Casbin policy.csv drift vs AUTH-TENANCY.md for op=%s role=%s (%s:%s): casbin=%v spec=%v",
					op.OperationID, p.Role, op.AuthzObj, op.AuthzAct, casbinAllow, wantAllow)
			}

			// Verify the REAL hugo-cloud HTTP middleware enforces the exact same allow/deny!
			// Avoid mutating destructive endpoints in-loop by verifying read/write middleware gate
			// without burning the seeded account/bot/approval rows before later personas run:
			// denied personas MUST be rejected by middleware BEFORE the handler with 403
			// (or 404 when platform operator targets an explicit tenant `{accountId}` without allow).
			if !wantAllow {
				tok := env.tokenFor(t, p)
				rec := doWithBearer(router, tok, op.Method, resolvedPath, requestBodyForIsolationOp(op))
				if p.Role == "operator" && op.Scope == ScopeExplicitAccount {
					if rec.Code != http.StatusNotFound && rec.Code != http.StatusForbidden {
						t.Errorf("denied operator explicit-account op=%s (%s %s): status=%d want 404|403 body=%s",
							op.OperationID, op.Method, resolvedPath, rec.Code, rec.Body.String())
					}
				} else if rec.Code != http.StatusForbidden {
					t.Errorf("denied op=%s role=%s (%s:%s) via real cloud middleware: status=%d want 403 body=%s",
						op.OperationID, p.Role, op.AuthzObj, op.AuthzAct, rec.Code, rec.Body.String())
				}
			} else if op.Method == http.MethodGet {
				// For allowed GET operations, verify real cloud middleware NEVER returns 401 or 403!
				tok := env.tokenFor(t, p)
				rec := doWithBearer(router, tok, op.Method, resolvedPath, nil)
				if rec.Code == http.StatusUnauthorized || rec.Code == http.StatusForbidden {
					t.Errorf("allowed GET op=%s role=%s (%s:%s) unexpectedly rejected by real middleware: status=%d body=%s",
						op.OperationID, p.Role, op.AuthzObj, op.AuthzAct, rec.Code, rec.Body.String())
				}
			}
			checked++
		}
	}
	if checked == 0 {
		t.Fatalf("expected >0 RBAC matrix checks")
	}
}

// TestVerIsolation_AC4_SeededCatalogAndStackModeSupport verifies VER-ISOLATION AC-4:
// seeded acme IDs load from seed/manifests/*.yaml, every OpenAPI path parameter
// resolves without error, and HUGO_STACK_URL stack mode is cleanly configurable.
func TestVerIsolation_AC4_SeededCatalogAndStackModeSupport(t *testing.T) {
	root := repoRootDir(t)
	cat, err := CollectSeededAcmeIDs(root)
	if err != nil {
		t.Fatalf("CollectSeededAcmeIDs: %v", err)
	}
	if cat.ParamIDs["accountId"] != AccountAcmeID {
		t.Fatalf("expected accountId=%s got %q", AccountAcmeID, cat.ParamIDs["accountId"])
	}
	if len(cat.LeakTokens) < 10 {
		t.Fatalf("expected >=10 acme leak tokens, got %d", len(cat.LeakTokens))
	}
	ops, err := LoadOpenAPIPathIDOperations(root)
	if err != nil {
		t.Fatalf("LoadOpenAPIPathIDOperations: %v", err)
	}
	for _, op := range ops {
		if _, err := cat.ResolvePath(op); err != nil {
			t.Errorf("ResolvePath(%s): %v", op.OperationID, err)
		}
	}
	if stackURL := strings.TrimSpace(os.Getenv("HUGO_STACK_URL")); stackURL != "" {
		// Smoke-check live stack unauthenticated isolation probe when HUGO_STACK_URL is explicitly configured.
		resp, err := http.Get(strings.TrimRight(stackURL, "/") + "/api/v1/bots/" + cat.ParamIDs["botId"])
		if err != nil {
			t.Fatalf("live stack isolation probe failed: %v", err)
		}
		_ = resp.Body.Close()
		if resp.StatusCode != http.StatusUnauthorized && resp.StatusCode != http.StatusForbidden && resp.StatusCode != http.StatusNotFound {
			t.Fatalf("live stack unauthenticated probe returned unexpected status %d", resp.StatusCode)
		}
	}
}
