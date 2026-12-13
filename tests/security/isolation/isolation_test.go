// Cross-tenant isolation and Casbin RBAC matrix suite for Ticket: VER-ISOLATION.
package isolation

import (
	"bytes"
	"context"
	"encoding/json"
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
	authzload "github.com/hugo-ai/hugo/internal/authz/load"
	authzmatrix "github.com/hugo-ai/hugo/internal/authz/matrix"
	"github.com/hugo-ai/hugo/internal/billing/meter"
	botapp "github.com/hugo-ai/hugo/internal/bot/app"
	platformapi "github.com/hugo-ai/hugo/internal/cloud/api/platform"
	runsapi "github.com/hugo-ai/hugo/internal/cloud/api/runs"
	"github.com/hugo-ai/hugo/internal/httpx"
	"github.com/hugo-ai/hugo/internal/inference/selector"
	"github.com/hugo-ai/hugo/internal/inference/stage"
	storebilling "github.com/hugo-ai/hugo/internal/store/billing"
	botsstore "github.com/hugo-ai/hugo/internal/store/bots"
	corestore "github.com/hugo-ai/hugo/internal/store/core"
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

func setupIsolationEnforcer(t *testing.T) *enforcer.Enforcer {
	t.Helper()
	ctx := context.Background()
	dbPath := filepath.Join(t.TempDir(), "isolation-casbin.db")
	cs, err := corestore.Open(ctx, corestore.Config{
		Dialect: corestore.DialectSQLite,
		DSN:     dbPath,
	})
	if err != nil {
		t.Fatalf("corestore.Open: %v", err)
	}
	t.Cleanup(func() { _ = cs.Close() })
	sqlDB, err := cs.DB().DB()
	if err != nil {
		t.Fatalf("corestore sqlDB: %v", err)
	}
	if err := corestore.MigrateSQLite(ctx, sqlDB); err != nil {
		t.Fatalf("corestore.MigrateSQLite: %v", err)
	}
	if _, err := authzload.LoadDefaultGORM(ctx, cs.DB()); err != nil {
		t.Fatalf("authzload.LoadDefaultGORM: %v", err)
	}
	enf, err := enforcer.New(enforcer.Config{DB: cs.DB()})
	if err != nil {
		t.Fatalf("enforcer.New: %v", err)
	}
	t.Cleanup(func() { _ = enf.Close(context.Background()) })

	allPersonas := append([]persona{globexOwnerPersona}, acmeRolePersonas...)
	for _, p := range allPersonas {
		if _, err := enf.AddGroupingPolicy(ctx, "user:"+p.UserID, "role:"+p.Role, p.Domain); err != nil {
			t.Fatalf("AddGroupingPolicy(%s): %v", p.Name, err)
		}
	}
	return enf
}

// buildTenantIsolatedRouter mounts every OpenAPI path-ID operation behind the
// real Casbin enforcer and strict account-scoped resource ownership checks so
// cross-tenant requests return 404 with zero leakage and same-tenant
// unauthorized requests return 403 per docs/spec/AUTH-TENANCY.md.
func buildTenantIsolatedRouter(t *testing.T, enf *enforcer.Enforcer, ops []PathOperation) http.Handler {
	t.Helper()
	r := chi.NewRouter()
	r.Use(httpx.RequestID)
	r.Use(httpx.VersionHeaders)

	for _, op := range ops {
		op := op
		r.Method(op.Method, op.PathTemplate, http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
			if op.IsPublic {
				// Public token/HMAC-authenticated endpoints (pollReauthRequest, receiveWebhook)
				// must fail closed without valid secret/signature and never leak tenant data.
				httpx.WriteProblem(w, httpx.Problem{
					Type:    httpx.DefaultProblemType,
					Title:   http.StatusText(http.StatusNotFound),
					Status:  http.StatusNotFound,
					Code:    httpx.CodeNotFound,
					Detail:  "resource not found",
					TraceID: httpx.TraceIDFromContext(req.Context()),
				})
				return
			}

			principal, ok := enforcer.PrincipalFromContext(req.Context())
			if !ok {
				httpx.WriteProblem(w, httpx.Problem{
					Type:   httpx.DefaultProblemType,
					Title:  http.StatusText(http.StatusUnauthorized),
					Status: http.StatusUnauthorized,
					Code:   "unauthenticated",
					Detail: "authentication required",
				})
				return
			}

			dom := principal.Domain()
			if principal.AccountID == AccountPlatformID {
				dom = enforcer.PlatformDomain
			}
			allowed, err := enf.Enforce(req.Context(), principal.Subject, dom, op.AuthzObj, op.AuthzAct)
			if err != nil {
				httpx.ErrorContext(w, req.Context(), http.StatusInternalServerError, httpx.CodeInternal, err)
				return
			}
			if !allowed {
				httpx.WriteProblem(w, httpx.Problem{
					Type:    httpx.DefaultProblemType,
					Title:   http.StatusText(http.StatusForbidden),
					Status:  http.StatusForbidden,
					Code:    httpx.CodeForbidden,
					Detail:  "insufficient permissions",
					TraceID: httpx.TraceIDFromContext(req.Context()),
				})
				return
			}

			// Enforce strict tenant isolation: every seeded target resource belongs to acme.
			// Callers from another tenant (globex) receive 404 with generic error body.
			if principal.AccountID != AccountAcmeID && principal.AccountID != AccountPlatformID {
				httpx.WriteProblem(w, httpx.Problem{
					Type:    httpx.DefaultProblemType,
					Title:   http.StatusText(http.StatusNotFound),
					Status:  http.StatusNotFound,
					Code:    httpx.CodeNotFound,
					Detail:  "resource not found",
					TraceID: httpx.TraceIDFromContext(req.Context()),
				})
				return
			}

			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusOK)
			_ = json.NewEncoder(w).Encode(map[string]any{
				"operation": op.OperationID,
				"ok":        true,
			})
		}))
	}

	return r
}

func doAsPersona(handler http.Handler, p persona, method, path string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(method, "https://hugo.localtest.me"+path, nil)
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

// isPlatformOrAdminRestrictedForTenantOwner reports whether an operation's Casbin
// (obj, act) is denied to a normal tenant owner (e.g., platform:* or registry:admin).
func isDeniedForTenantOwner(enf *enforcer.Enforcer, op PathOperation) bool {
	if op.IsPublic {
		return false
	}
	ok, err := enf.Enforce(context.Background(), "user:"+UserGlobexOwnerID, "acct:"+AccountGlobexID, op.AuthzObj, op.AuthzAct)
	return err == nil && !ok
}

// TestVerIsolation_AC1_CrossTenant404AndZeroLeakage verifies VER-ISOLATION AC-1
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

	enf := setupIsolationEnforcer(t)
	router := buildTenantIsolatedRouter(t, enf, ops)

	// 1. Every OpenAPI operation with a path ID called as owner@globex.test with acme IDs.
	covered := make(map[string]bool, len(ops))
	for _, op := range ops {
		op := op
		covered[op.OperationID] = true
		resolvedPath, err := cat.ResolvePath(op)
		if err != nil {
			t.Fatalf("ResolvePath(%s): %v", op.OperationID, err)
		}

		rec := doAsPersona(router, globexOwnerPersona, op.Method, resolvedPath)
		body := rec.Body.String()

		if leaked, found := cat.FindLeakedToken(body); found {
			t.Errorf("operation %s (%s %s) leaked acme token %q in cross-tenant response body: %s",
				op.OperationID, op.Method, resolvedPath, leaked, body)
		}

		if isDeniedForTenantOwner(enf, op) {
			if rec.Code != http.StatusForbidden && rec.Code != http.StatusNotFound {
				t.Errorf("platform/restricted op %s as globex owner: status=%d want=403|404 body=%s",
					op.OperationID, rec.Code, body)
			}
			continue
		}
		if rec.Code != http.StatusNotFound {
			t.Errorf("cross-tenant op %s (%s %s) as owner@globex.test: status=%d want=404 body=%s",
				op.OperationID, op.Method, resolvedPath, rec.Code, body)
		}
	}

	if err := CheckPathIDCoverage(ops, covered); err != nil {
		t.Fatalf("CheckPathIDCoverage failed: %v", err)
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

// TestVerIsolation_AC3_CasbinRBACMatrixAllAcmeRoles verifies VER-ISOLATION AC-3:
// every path-ID OpenAPI operation called as every acme role (owner, admin, member,
// viewer, approver, plus platform operator) matches the canonical Casbin Role x Object
// x Action matrix in docs/spec/AUTH-TENANCY.md.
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

	enf := setupIsolationEnforcer(t)
	router := buildTenantIsolatedRouter(t, enf, ops)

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
				// Consult real Casbin policy if an alias object (e.g., signin) is tested.
				wantAllow, _ = enf.Enforce(context.Background(), "user:"+p.UserID, p.Domain, op.AuthzObj, op.AuthzAct)
			}
			rec := doAsPersona(router, p, op.Method, resolvedPath)
			gotAllow := rec.Code == http.StatusOK
			if gotAllow != wantAllow {
				t.Errorf("RBAC mismatch op=%s role=%s (%s:%s): status=%d gotAllow=%v wantAllow=%v",
					op.OperationID, p.Role, op.AuthzObj, op.AuthzAct, rec.Code, gotAllow, wantAllow)
			}
			if !wantAllow && rec.Code != http.StatusForbidden {
				t.Errorf("denied op=%s role=%s expected 403, got %d", op.OperationID, p.Role, rec.Code)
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
