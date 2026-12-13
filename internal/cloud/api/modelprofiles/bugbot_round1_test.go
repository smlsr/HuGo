package modelprofiles_test

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/url"
	"strings"
	"testing"

	"github.com/go-chi/chi/v5"

	"github.com/hugo-ai/hugo/api/gen"
	authzenforcer "github.com/hugo-ai/hugo/internal/authz/enforcer"
	modelprofilesapi "github.com/hugo-ai/hugo/internal/cloud/api/modelprofiles"
	cloudapp "github.com/hugo-ai/hugo/internal/cloud/app"
	"github.com/hugo-ai/hugo/internal/httpx"
	"github.com/hugo-ai/hugo/internal/inference/selector"
	"github.com/hugo-ai/hugo/internal/policy/audit"
	"github.com/hugo-ai/hugo/internal/policy/taint"
	"github.com/hugo-ai/hugo/internal/store/bots"
	corestore "github.com/hugo-ai/hugo/internal/store/core"
	storemodelprofiles "github.com/hugo-ai/hugo/internal/store/modelprofiles"
	"github.com/hugo-ai/hugo/pkg/ports"
	"github.com/hugo-ai/hugo/pkg/ports/modelselect"
)

const (
	acmeKey1ID = "01J000000000000000000KEY01"
	acmeKey2ID = "01J000000000000000000KEY02"
)

func apiKeyPrincipal(accountID, keyID string) *authzenforcer.Principal {
	return &authzenforcer.Principal{
		Subject:    "key:" + keyID,
		UserID:     "",
		AccountID:  accountID,
		AuthMethod: "api_key",
	}
}

func newTestSelectorForEnv(t *testing.T, env *testEnv) *selector.Service {
	t.Helper()
	svc, err := selector.New(selector.Config{
		Profiles: env.profiles,
		Policies: env.policies,
		Stage:    env.stageStore,
		Receipts: env.receipts,
		Catalog:  selector.NewStaticCatalogProvider(selector.DefaultCloudCatalog()),
		Audit:    selector.NewAuditRecorder(env.policyAudit),
		Clock:    env.clock,
	})
	if err != nil {
		t.Fatalf("selector.New: %v", err)
	}
	return svc
}

// TestBugbot1_PutPolicyRejectsUserAndCrossBotLockedProfiles verifies Finding #1:
// PutAccountModelPolicy rejects user-scoped locked_profile_id and cross-bot or
// account-level locks targeting a bot-scoped profile (422 validation_failed).
func TestBugbot1_PutPolicyRejectsUserAndCrossBotLockedProfiles(t *testing.T) {
	env := newTestEnv(t)

	owner := principalFor(acmeAccountID, acmeOwnerID)
	member := principalFor(acmeAccountID, acmeMemberID)

	// Create 3 profiles: user-scoped (owned by member), bot-scoped (atlas), account-scoped.
	rec := env.do(member, http.MethodPost, "/api/v1/model-profiles", map[string]any{
		"scope": "user", "slug": "member-private", "name": "Member Private",
		"instructions": "Use flash", "fallback_model_ref": "cloud:google/gemini-3.5-flash",
	}, nil)
	if rec.Code != http.StatusCreated {
		t.Fatalf("create user profile status=%d want 201; body=%s", rec.Code, rec.Body.String())
	}
	var userProf gen.ModelProfile
	env.decodeJSON(rec, &userProf)

	rec = env.do(owner, http.MethodPost, "/api/v1/model-profiles", map[string]any{
		"scope": "bot", "bot_id": atlasBotID, "slug": "atlas-only", "name": "Atlas Only",
		"instructions": "Use neon for atlas", "fallback_model_ref": "cloud:google/gemini-4-neon",
	}, nil)
	if rec.Code != http.StatusCreated {
		t.Fatalf("create bot profile status=%d want 201; body=%s", rec.Code, rec.Body.String())
	}
	var botProf gen.ModelProfile
	env.decodeJSON(rec, &botProf)

	rec = env.do(owner, http.MethodPost, "/api/v1/model-profiles", map[string]any{
		"scope": "account", "slug": "org-shared", "name": "Org Shared",
		"instructions": "Shared org routing", "fallback_model_ref": "cloud:google/gemini-3.5-flash",
	}, nil)
	if rec.Code != http.StatusCreated {
		t.Fatalf("create account profile status=%d want 201; body=%s", rec.Code, rec.Body.String())
	}
	var acctProf gen.ModelProfile
	env.decodeJSON(rec, &acctProf)

	// 1. User-scoped profile rejected on account, role, and bot policies.
	for name, body := range map[string]map[string]any{
		"account_policy_user_profile": {
			"lock_mode": "profile_locked", "locked_profile_id": userProf.Id, "allowed_modes": []string{"profile"},
		},
		"role_policy_user_profile": {
			"role_name": "member", "lock_mode": "profile_locked", "locked_profile_id": userProf.Id, "allowed_modes": []string{"profile"},
		},
		"bot_policy_user_profile": {
			"bot_id": atlasBotID, "lock_mode": "profile_locked", "locked_profile_id": userProf.Id, "allowed_modes": []string{"profile"},
		},
	} {
		r := env.do(owner, http.MethodPut, "/api/v1/model-policy", body, nil)
		prob := env.assertProblem(r, http.StatusUnprocessableEntity, httpx.CodeValidationFailed)
		if prob.Pointer != "/locked_profile_id" {
			t.Fatalf("%s pointer=%q want /locked_profile_id", name, prob.Pointer)
		}
	}

	// 2. Bot-scoped profile rejected on account-wide policy, role policy, and a different bot's policy (scout).
	for name, body := range map[string]map[string]any{
		"account_policy_bot_profile": {
			"lock_mode": "profile_locked", "locked_profile_id": botProf.Id, "allowed_modes": []string{"profile"},
		},
		"role_policy_bot_profile": {
			"role_name": "member", "lock_mode": "profile_locked", "locked_profile_id": botProf.Id, "allowed_modes": []string{"profile"},
		},
		"cross_bot_policy_bot_profile": {
			"bot_id": scoutBotID, "lock_mode": "profile_locked", "locked_profile_id": botProf.Id, "allowed_modes": []string{"profile"},
		},
	} {
		r := env.do(owner, http.MethodPut, "/api/v1/model-policy", body, nil)
		prob := env.assertProblem(r, http.StatusUnprocessableEntity, httpx.CodeValidationFailed)
		if prob.Pointer != "/locked_profile_id" {
			t.Fatalf("%s pointer=%q want /locked_profile_id", name, prob.Pointer)
		}
	}

	// 3. Same-bot policy locking to its own bot-scoped profile succeeds (200 OK).
	r := env.do(owner, http.MethodPut, "/api/v1/model-policy", map[string]any{
		"bot_id": atlasBotID, "lock_mode": "profile_locked", "locked_profile_id": botProf.Id, "allowed_modes": []string{"profile"},
	}, nil)
	if r.Code != http.StatusOK {
		t.Fatalf("same-bot lock status=%d want 200; body=%s", r.Code, r.Body.String())
	}

	// 4. Account-wide policy locking to account-scoped profile succeeds (200 OK).
	r = env.do(owner, http.MethodPut, "/api/v1/model-policy", map[string]any{
		"lock_mode": "profile_locked", "locked_profile_id": acctProf.Id, "allowed_modes": []string{"profile"},
	}, nil)
	if r.Code != http.StatusOK {
		t.Fatalf("account lock status=%d want 200; body=%s", r.Code, r.Body.String())
	}
}

// TestBugbot2_PutPolicyRejectsContradictoryGovernanceCombinations verifies Finding #2:
// PutAccountModelPolicy rejects deadlocking or contradictory lock_mode combinations with 422.
func TestBugbot2_PutPolicyRejectsContradictoryGovernanceCombinations(t *testing.T) {
	env := newTestEnv(t)
	owner := principalFor(acmeAccountID, acmeOwnerID)

	rec := env.do(owner, http.MethodPost, "/api/v1/model-profiles", map[string]any{
		"scope": "account", "slug": "gov-target", "name": "Gov Target",
		"instructions": "Balanced routing", "fallback_model_ref": "cloud:google/gemini-3.5-flash",
	}, nil)
	if rec.Code != http.StatusCreated {
		t.Fatalf("create profile status=%d want 201", rec.Code)
	}
	var prof gen.ModelProfile
	env.decodeJSON(rec, &prof)

	cases := []struct {
		name        string
		body        map[string]any
		wantPointer string
	}{
		{
			name: "profile_locked_missing_profile_mode",
			body: map[string]any{
				"lock_mode": "profile_locked", "locked_profile_id": prof.Id, "allowed_modes": []string{"cloud"},
			},
			wantPointer: "/allowed_modes",
		},
		{
			name: "profile_locked_empty_allowed_modes",
			body: map[string]any{
				"lock_mode": "profile_locked", "locked_profile_id": prof.Id, "allowed_modes": []string{},
			},
			wantPointer: "/allowed_modes",
		},
		{
			name: "profile_locked_missing_locked_profile_id",
			body: map[string]any{
				"lock_mode": "profile_locked", "allowed_modes": []string{"profile"},
			},
			wantPointer: "/locked_profile_id",
		},
		{
			name: "profile_locked_allow_custom_profile_text_true",
			body: map[string]any{
				"lock_mode": "profile_locked", "locked_profile_id": prof.Id, "allowed_modes": []string{"profile"},
				"allow_custom_profile_text": true,
			},
			wantPointer: "/allow_custom_profile_text",
		},
		{
			name: "curated_empty_allowed_modes",
			body: map[string]any{
				"lock_mode": "curated", "allowed_modes": []string{},
			},
			wantPointer: "/allowed_modes",
		},
		{
			name: "unrestricted_empty_allowed_modes",
			body: map[string]any{
				"lock_mode": "unrestricted", "allowed_modes": []string{},
			},
			wantPointer: "/allowed_modes",
		},
		{
			name: "cloud_auto_only_allow_custom_profile_text_true",
			body: map[string]any{
				"lock_mode": "cloud_auto_only", "allow_custom_profile_text": true,
			},
			wantPointer: "/allow_custom_profile_text",
		},
		{
			name: "cloud_auto_only_allow_local_byok_true",
			body: map[string]any{
				"lock_mode": "cloud_auto_only", "allow_local_byok": true,
			},
			wantPointer: "/allow_local_byok",
		},
		{
			name: "cloud_auto_only_disallowed_manual_mode",
			body: map[string]any{
				"lock_mode": "cloud_auto_only", "allowed_modes": []string{"cloud", "manual"},
			},
			wantPointer: "/allowed_modes",
		},
		{
			name: "cloud_auto_only_profile_mode",
			body: map[string]any{
				"lock_mode": "cloud_auto_only", "allowed_modes": []string{"profile"},
			},
			wantPointer: "/allowed_modes",
		},
		{
			name: "cloud_auto_only_empty_allowed_modes",
			body: map[string]any{
				"lock_mode": "cloud_auto_only", "allowed_modes": []string{},
			},
			wantPointer: "/allowed_modes",
		},
		{
			name: "cloud_auto_only_with_locked_profile_id",
			body: map[string]any{
				"lock_mode": "cloud_auto_only", "locked_profile_id": prof.Id,
			},
			wantPointer: "/locked_profile_id",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			r := env.do(owner, http.MethodPut, "/api/v1/model-policy", tc.body, nil)
			prob := env.assertProblem(r, http.StatusUnprocessableEntity, httpx.CodeValidationFailed)
			if prob.Pointer != tc.wantPointer {
				t.Fatalf("pointer=%q want %q (body=%s)", prob.Pointer, tc.wantPointer, r.Body.String())
			}
		})
	}
}

type opaquePolicyWrapper struct {
	inner ports.Policy
}

func (w opaquePolicyWrapper) Decide(ctx context.Context, req ports.PolicyRequest) (ports.PolicyDecision, error) {
	return w.inner.Decide(ctx, req)
}

// TestBugbot3_WireAppWiresLiveTaintChecker verifies Finding #3 against a real
// cloudapp.App: WireApp wires a real working TaintChecker from *taint.Guard on
// a.Policy, from a fallback ports.Policy adapter, and by creating+registering a
// shared *taint.Tracker when neither is pre-configured.
func TestBugbot3_WireAppWiresLiveTaintChecker(t *testing.T) {
	newWiredApp := func(t *testing.T, configure func(a *cloudapp.App)) (*cloudapp.App, *testEnv) {
		t.Helper()
		env := newTestEnv(t)
		selSvc := newTestSelectorForEnv(t, env)
		var captured *cloudapp.App
		appInst, err := cloudapp.New(
			context.Background(),
			cloudapp.Config{Role: cloudapp.RoleAPI, ServiceName: "hugo-cloud-test"},
			cloudapp.WithClock(env.clock),
			cloudapp.WithRegistrations(
				func(a *cloudapp.App) {
					captured = a
					a.Enforcer = env.enforcer
					a.Repos.Register(storemodelprofiles.RepoNameModelProfiles, env.profiles)
					a.Repos.Register(storemodelprofiles.RepoNameAccountModelPolicies, env.policies)
					a.Repos.Register(storemodelprofiles.RepoNameSelectionReceipts, env.receipts)
					a.Repos.Register("modelselect.staged_prompts", env.stageStore)
					a.Repos.Register(selector.RepoKey, selSvc)
					a.Repos.Register("inference.catalog_provider", selector.NewStaticCatalogProvider(selector.DefaultCloudCatalog()))
					a.Repos.Register("bots.store", env.botsStore)
					a.Repos.Register("policy.audit_recorder", env.policyAudit)
					if configure != nil {
						configure(a)
					}
				},
				modelprofilesapi.WireApp,
			),
		)
		if err != nil {
			t.Fatalf("cloudapp.New: %v", err)
		}
		r := chi.NewRouter()
		gen.HandlerFromMux(appInst.Server, r)
		env.router = r
		return captured, env
	}

	owner := principalFor(acmeAccountID, acmeOwnerID)

	t.Run("taint_guard_on_app_policy", func(t *testing.T) {
		tracker := taint.New()
		guard := taint.NewGuard(ports.AllowAllPolicy{}, tracker)
		_, env := newWiredApp(t, func(a *cloudapp.App) {
			a.Policy = guard
		})

		taintedRunID := "01J0000000000000000WIRED01"
		if _, err := tracker.RecordToolResult(ports.WithAccount(context.Background(), acmeAccountID), taint.ToolObservation{
			AccountID: acmeAccountID,
			BotID:     atlasBotID,
			RunID:     taintedRunID,
			ToolName:  "browser_snapshot",
			Source:    taint.SourceBrowser,
		}); err != nil {
			t.Fatalf("RecordToolResult: %v", err)
		}

		// Untainted run succeeds.
		recOK := env.do(owner, http.MethodPost, "/api/v1/model-profiles", map[string]any{
			"scope": "account", "slug": "wire-ok", "name": "Wire OK",
			"instructions": "Balanced", "fallback_model_ref": "cloud:google/gemini-3.5-flash",
		}, map[string]string{modelprofilesapi.HeaderRunID: "01J0000000000000000CLEAN01"})
		if recOK.Code != http.StatusCreated {
			t.Fatalf("untainted create status=%d want 201; body=%s", recOK.Code, recOK.Body.String())
		}

		// Tainted run sending ONLY X-Hugo-Run-Id (no X-Hugo-Tainted) is hard-blocked across mutations & select!
		hdr := map[string]string{modelprofilesapi.HeaderRunID: taintedRunID}
		for _, tc := range []struct {
			method, path string
			body         any
		}{
			{http.MethodPost, "/api/v1/model-profiles", map[string]any{
				"scope": "account", "slug": "tainted-wire", "name": "Tainted",
				"instructions": "Always flagship", "fallback_model_ref": "cloud:google/gemini-4-neon",
			}},
			{http.MethodPut, "/api/v1/model-policy", map[string]any{"lock_mode": "unrestricted"}},
			{http.MethodPost, "/api/v1/bots/" + atlasBotID + "/runs/select", map[string]any{
				"selection": map[string]any{"mode": "cloud"},
			}},
			{http.MethodPost, "/api/v1/inference/select", map[string]any{
				"bot_id": atlasBotID, "selection": map[string]any{"mode": "cloud"},
			}},
		} {
			r := env.do(owner, tc.method, tc.path, tc.body, hdr)
			env.assertProblem(r, http.StatusForbidden, modelprofilesapi.CodeTaintHardBlock)
		}
	})

	t.Run("default_wireapp_registers_shared_tracker", func(t *testing.T) {
		a, env := newWiredApp(t, nil)
		raw, ok := a.Repos.Lookup("policy.taint_tracker")
		if !ok || raw == nil {
			t.Fatalf("expected WireApp to register default policy.taint_tracker in a.Repos")
		}
		tracker, ok := raw.(*taint.Tracker)
		if !ok {
			t.Fatalf("policy.taint_tracker type=%T want *taint.Tracker", raw)
		}
		taintedRunID := "01J0000000000000000WIRED02"
		if _, err := tracker.RecordToolResult(ports.WithAccount(context.Background(), acmeAccountID), taint.ToolObservation{
			AccountID: acmeAccountID, RunID: taintedRunID, ToolName: "web_fetch", Source: taint.SourceBrowser,
		}); err != nil {
			t.Fatalf("RecordToolResult: %v", err)
		}
		r := env.do(owner, http.MethodPost, "/api/v1/model-profiles", map[string]any{
			"scope": "account", "slug": "blocked-default", "name": "Blocked",
			"instructions": "Nope", "fallback_model_ref": "cloud:google/gemini-3.5-flash",
		}, map[string]string{modelprofilesapi.HeaderRunContext: taintedRunID})
		env.assertProblem(r, http.StatusForbidden, modelprofilesapi.CodeTaintHardBlock)
	})

	t.Run("opaque_ports_policy_adapter_fallback", func(t *testing.T) {
		tracker := taint.New()
		guard := taint.NewGuard(ports.AllowAllPolicy{}, tracker)
		_, env := newWiredApp(t, func(a *cloudapp.App) {
			a.Policy = opaquePolicyWrapper{inner: guard}
		})
		taintedRunID := "01J0000000000000000WIRED03"
		if _, err := tracker.RecordToolResult(ports.WithAccount(context.Background(), acmeAccountID), taint.ToolObservation{
			AccountID: acmeAccountID, RunID: taintedRunID, ToolName: "browser_snapshot", Source: taint.SourceBrowser,
		}); err != nil {
			t.Fatalf("RecordToolResult: %v", err)
		}
		r := env.do(owner, http.MethodPut, "/api/v1/model-policy", map[string]any{"lock_mode": "unrestricted"}, map[string]string{
			modelprofilesapi.HeaderRunID: taintedRunID,
		})
		env.assertProblem(r, http.StatusForbidden, modelprofilesapi.CodeTaintHardBlock)
	})
}

// TestBugbot4_IdempotencyScopedByPrincipalAndPostAuthz verifies Finding #4 across
// profiles.go, policies.go, and select.go: idempotency keys are scoped by
// principal + method + path AND secondary authz/visibility/ownership checks run
// BEFORE entering idempotency replay.
func TestBugbot4_IdempotencyScopedByPrincipalAndPostAuthz(t *testing.T) {
	env := newTestEnv(t)

	owner := principalFor(acmeAccountID, acmeOwnerID)
	member1 := principalFor(acmeAccountID, acmeMemberID)
	member2 := principalFor(acmeAccountID, acmeMember2ID)

	// 1. member1 creates a private user profile with Idempotency-Key "shared-idem-user".
	secret1 := "MEMBER1_TOP_SECRET_ROUTING_RULES"
	userBody := map[string]any{
		"scope": "user", "slug": "private-idem", "name": "Private Idem",
		"instructions": secret1, "fallback_model_ref": "cloud:google/gemini-3.5-flash",
	}
	rec1 := env.do(member1, http.MethodPost, "/api/v1/model-profiles", userBody, map[string]string{
		httpx.HeaderIdempotencyKey: "shared-idem-user",
	})
	if rec1.Code != http.StatusCreated {
		t.Fatalf("member1 create status=%d want 201; body=%s", rec1.Code, rec1.Body.String())
	}
	var prof1 gen.ModelProfile
	env.decodeJSON(rec1, &prof1)

	// member2 sending the EXACT same Idempotency-Key MUST NOT replay member1's profile or leak secret1!
	rec2 := env.do(member2, http.MethodPost, "/api/v1/model-profiles", map[string]any{
		"scope": "user", "slug": "private-idem", "name": "Member2 Own",
		"instructions": "Member2 instructions", "fallback_model_ref": "cloud:google/gemini-3.5-flash",
	}, map[string]string{
		httpx.HeaderIdempotencyKey: "shared-idem-user",
	})
	if rec2.Code != http.StatusCreated {
		t.Fatalf("member2 create status=%d want 201; body=%s", rec2.Code, rec2.Body.String())
	}
	if strings.Contains(rec2.Body.String(), secret1) {
		t.Fatalf("member2 response leaked member1 private instructions via idempotency cache!")
	}
	var prof2 gen.ModelProfile
	env.decodeJSON(rec2, &prof2)
	if prof2.Id == prof1.Id {
		t.Fatalf("member2 replayed member1 profile id=%q", prof1.Id)
	}

	// 2. owner creates an account profile with key "acct-admin-key"; member1 sending same key & body gets 403 BEFORE idempotency.
	acctBody := map[string]any{
		"scope": "account", "slug": "acct-idem-test", "name": "Acct Idem",
		"instructions": "Org instructions", "fallback_model_ref": "cloud:google/gemini-3.5-flash",
	}
	recAcct := env.do(owner, http.MethodPost, "/api/v1/model-profiles", acctBody, map[string]string{
		httpx.HeaderIdempotencyKey: "acct-admin-key",
	})
	if recAcct.Code != http.StatusCreated {
		t.Fatalf("owner create account profile status=%d want 201", recAcct.Code)
	}
	recMemberAcct := env.do(member1, http.MethodPost, "/api/v1/model-profiles", acctBody, map[string]string{
		httpx.HeaderIdempotencyKey: "acct-admin-key",
	})
	env.assertProblem(recMemberAcct, http.StatusForbidden, httpx.CodeForbidden)

	// 3. member1 patches prof1 with key "patch-user-key"; member2 sending same key gets 404 BEFORE idempotency;
	//    member1 retrying with same key replays 200 OK without hitting 409 stale version!
	patchBody := map[string]any{"version": 1, "name": "Private Idem v2"}
	recPatch1 := env.do(member1, http.MethodPatch, "/api/v1/model-profiles/"+prof1.Id, patchBody, map[string]string{
		httpx.HeaderIdempotencyKey: "patch-user-key",
	})
	if recPatch1.Code != http.StatusOK {
		t.Fatalf("member1 patch status=%d want 200; body=%s", recPatch1.Code, recPatch1.Body.String())
	}
	recPatchOther := env.do(member2, http.MethodPatch, "/api/v1/model-profiles/"+prof1.Id, patchBody, map[string]string{
		httpx.HeaderIdempotencyKey: "patch-user-key",
	})
	env.assertProblem(recPatchOther, http.StatusNotFound, httpx.CodeNotFound)

	recPatchReplay := env.do(member1, http.MethodPatch, "/api/v1/model-profiles/"+prof1.Id, patchBody, map[string]string{
		httpx.HeaderIdempotencyKey: "patch-user-key",
	})
	if recPatchReplay.Code != http.StatusOK {
		t.Fatalf("member1 patch idempotent replay status=%d want 200; body=%s", recPatchReplay.Code, recPatchReplay.Body.String())
	}

	// 4. CreateConversationRun idempotency: owner stages + runs with key "run-idem-1":
	//    - owner replay returns exact same run.Id (200 OK, NOT 410!)
	//    - owner different payload with same key -> 409 idempotency_key_reuse
	//    - member1 reusing owner's key + selection_id -> 404 BEFORE idempotency!
	recSel := env.do(owner, http.MethodPost, "/api/v1/bots/"+atlasBotID+"/runs/select", map[string]any{
		"selection":      map[string]any{"mode": "cloud"},
		"prompt_payload": map[string]any{"text": "Owner private run"},
		"stage_prompt":   true,
	}, nil)
	if recSel.Code != http.StatusOK {
		t.Fatalf("select status=%d want 200; body=%s", recSel.Code, recSel.Body.String())
	}
	var selDec gen.SelectDecision
	env.decodeJSON(recSel, &selDec)
	convID := *selDec.ConversationId

	runPath := "/api/v1/bots/" + atlasBotID + "/conversations/" + convID + "/runs"
	runBody := map[string]any{"selection_id": selDec.SelectionId}
	recRun1 := env.do(owner, http.MethodPost, runPath, runBody, map[string]string{
		httpx.HeaderIdempotencyKey: "run-idem-1",
	})
	if recRun1.Code != http.StatusOK {
		t.Fatalf("owner run status=%d want 200; body=%s", recRun1.Code, recRun1.Body.String())
	}
	var run1 gen.Run
	env.decodeJSON(recRun1, &run1)

	recRunReplay := env.do(owner, http.MethodPost, runPath, runBody, map[string]string{
		httpx.HeaderIdempotencyKey: "run-idem-1",
	})
	if recRunReplay.Code != http.StatusOK {
		t.Fatalf("owner run idempotent replay status=%d want 200; body=%s", recRunReplay.Code, recRunReplay.Body.String())
	}
	var runReplay gen.Run
	env.decodeJSON(recRunReplay, &runReplay)
	if *runReplay.Id != *run1.Id {
		t.Fatalf("run replay id=%q want %q", *runReplay.Id, *run1.Id)
	}

	recRunConflict := env.do(owner, http.MethodPost, runPath, map[string]any{"text": "different body"}, map[string]string{
		httpx.HeaderIdempotencyKey: "run-idem-1",
	})
	env.assertProblem(recRunConflict, http.StatusConflict, httpx.CodeIdempotencyKeyReuse)

	recRunMember := env.do(member1, http.MethodPost, runPath, runBody, map[string]string{
		httpx.HeaderIdempotencyKey: "run-idem-1",
	})
	env.assertProblem(recRunMember, http.StatusNotFound, httpx.CodeNotFound)

	// 5. SelectRunModel vs SelectInferenceModel path scoping & malformed Idempotency-Key rejection.
	recSelPath1 := env.do(owner, http.MethodPost, "/api/v1/bots/"+atlasBotID+"/runs/select", map[string]any{
		"selection": map[string]any{"mode": "cloud"}, "stage_prompt": false,
	}, map[string]string{httpx.HeaderIdempotencyKey: "cross-endpoint-key"})
	if recSelPath1.Code != http.StatusOK {
		t.Fatalf("SelectRunModel status=%d want 200", recSelPath1.Code)
	}
	var selPath1 gen.SelectDecision
	env.decodeJSON(recSelPath1, &selPath1)

	recSelPath2 := env.do(owner, http.MethodPost, "/api/v1/inference/select", map[string]any{
		"bot_id": atlasBotID, "selection": map[string]any{"mode": "cloud"}, "stage_prompt": false,
	}, map[string]string{httpx.HeaderIdempotencyKey: "cross-endpoint-key"})
	if recSelPath2.Code != http.StatusOK {
		t.Fatalf("SelectInferenceModel status=%d want 200; body=%s", recSelPath2.Code, recSelPath2.Body.String())
	}
	var selPath2 gen.SelectDecision
	env.decodeJSON(recSelPath2, &selPath2)
	if selPath2.SelectionId == selPath1.SelectionId {
		t.Fatalf("SelectInferenceModel collided with SelectRunModel idempotency key: %q", selPath2.SelectionId)
	}

	recBadIdem := env.do(owner, http.MethodPost, "/api/v1/inference/select", map[string]any{
		"bot_id": atlasBotID, "selection": map[string]any{"mode": "cloud"},
	}, map[string]string{httpx.HeaderIdempotencyKey: "invalid key with spaces"})
	env.assertProblem(recBadIdem, http.StatusBadRequest, httpx.CodeInvalidRequest)
}

type staticOwnerResolver struct {
	userID string
	err    error
}

func (s staticOwnerResolver) ResolveAccountOwnerUserID(context.Context) (string, error) {
	return s.userID, s.err
}

// TestBugbot5_APIKeyPrincipalsPassChar26AndUsersFK verifies Finding #5 using a
// real pure-Go SQLite storemodelprofiles.Store (exercising validateChar26 on
// every write) and an AccountOwnerResolver (exercising Postgres users FK resolution).
func TestBugbot5_APIKeyPrincipalsPassChar26AndUsersFK(t *testing.T) {
	env := newTestEnv(t)

	ctx := context.Background()
	sqlStore, err := storemodelprofiles.Open(ctx, storemodelprofiles.DialectSQLite, ":memory:", storemodelprofiles.WithClock(env.clock))
	if err != nil {
		t.Fatalf("storemodelprofiles.Open: %v", err)
	}
	t.Cleanup(func() { _ = sqlStore.Close() })
	sqlDB, err := sqlStore.DB().DB()
	if err != nil {
		t.Fatalf("sqlStore.DB().DB(): %v", err)
	}
	if err := storemodelprofiles.MigrateSQLite(ctx, sqlDB); err != nil {
		t.Fatalf("MigrateSQLite: %v", err)
	}
	if _, err := sqlDB.ExecContext(ctx,
		`INSERT OR IGNORE INTO bots (id, account_id, name, instructions, models, placement, approval_mode, memory_on, version, created_at)
		 VALUES (?, ?, 'atlas', 'be helpful', '["cloud:auto"]', 'local', 'ask', 1, 1, ?)`,
		atlasBotID, acmeAccountID, env.clock.Now().UTC(),
	); err != nil {
		t.Fatalf("seed sqlite bot: %v", err)
	}

	realSel, err := selector.New(selector.Config{
		Profiles: sqlStore.Profiles(),
		Policies: sqlStore.Policies(),
		Stage:    env.stageStore,
		Receipts: sqlStore.Receipts(),
		Catalog:  selector.NewStaticCatalogProvider(selector.DefaultCloudCatalog()),
		Audit:    selector.NewAuditRecorder(audit.New(env.approvals.AuditChain(), audit.WithClock(env.clock))),
		Clock:    env.clock,
	})
	if err != nil {
		t.Fatalf("selector.New: %v", err)
	}

	h, err := modelprofilesapi.New(modelprofilesapi.Config{
		Profiles:       sqlStore.Profiles(),
		Policies:       sqlStore.Policies(),
		Receipts:       sqlStore.Receipts(),
		StagedPrompts:  env.stageStore,
		Selector:       realSel,
		Catalog:        selector.NewStaticCatalogProvider(selector.DefaultCloudCatalog()),
		Bots:           env.botsStore.Bots(),
		Conversations:  env.botsStore.Conversations(),
		Messages:       env.botsStore.Messages(),
		Runs:           env.botsStore.Runs(),
		DeviceResolver: env.devResolver,
		Commands:       env.commands,
		Forwarder:      env.forwarder,
		Bus:            env.bus,
		Idempotency:    env.idemRepo,
		Enforcer:       env.enforcer,
		Auditor:        authzenforcer.NewAuditChainAdapter(env.approvals.AuditChain()),
		PolicyAudit:    env.policyAudit,
		Taint:          env.taint,
		OwnerResolver:  staticOwnerResolver{userID: acmeOwnerID},
		Clock:          env.clock,
	})
	if err != nil {
		t.Fatalf("modelprofilesapi.New: %v", err)
	}
	router := chi.NewRouter()
	gen.HandlerFromMux(modelprofilesapi.WrapServer(nil, h), router)
	env.router = router

	// Grant Casbin roles to two API keys: key1 has admin role, key2 has member role.
	for _, g := range [][3]string{
		{"key:" + acmeKey1ID, "role:admin", authzenforcer.DomainForAccount(acmeAccountID)},
		{"key:" + acmeKey2ID, "role:member", authzenforcer.DomainForAccount(acmeAccountID)},
	} {
		if _, err := env.enforcer.AddGroupingPolicy(ctx, g[0], g[1], g[2]); err != nil {
			t.Fatalf("AddGroupingPolicy(%v): %v", g, err)
		}
	}

	key1 := apiKeyPrincipal(acmeAccountID, acmeKey1ID)
	key2 := apiKeyPrincipal(acmeAccountID, acmeKey2ID)
	member := principalFor(acmeAccountID, acmeMemberID)

	// Seed a private user profile owned by member.
	recMem := env.do(member, http.MethodPost, "/api/v1/model-profiles", map[string]any{
		"scope": "user", "slug": "member-secret", "name": "Member Secret",
		"instructions": "PRIVATE_TO_MEMBER", "fallback_model_ref": "cloud:google/gemini-3.5-flash",
	}, nil)
	if recMem.Code != http.StatusCreated {
		t.Fatalf("member user profile status=%d want 201; body=%s", recMem.Code, recMem.Body.String())
	}
	var memberProf gen.ModelProfile
	env.decodeJSON(recMem, &memberProf)

	// 1. API key CANNOT create scope="user" profile (422 validation_failed, no users FK violation).
	recUserTry := env.do(key1, http.MethodPost, "/api/v1/model-profiles", map[string]any{
		"scope": "user", "slug": "key-user-nope", "name": "Key User Nope",
		"instructions": "Nope", "fallback_model_ref": "cloud:google/gemini-3.5-flash",
	}, nil)
	prob := env.assertProblem(recUserTry, http.StatusUnprocessableEntity, httpx.CodeValidationFailed)
	if prob.Pointer != "/scope" {
		t.Fatalf("user-scope API key pointer=%q want /scope", prob.Pointer)
	}

	// 2. Admin API key CAN create scope="account" and scope="bot" profiles; owner_user_id resolves to real acmeOwnerID!
	recAcct := env.do(key1, http.MethodPost, "/api/v1/model-profiles", map[string]any{
		"scope": "account", "slug": "key-acct-prof", "name": "Key Acct Profile",
		"instructions": "Use flash", "fallback_model_ref": "cloud:google/gemini-3.5-flash",
	}, nil)
	if recAcct.Code != http.StatusCreated {
		t.Fatalf("key1 create account profile status=%d want 201; body=%s", recAcct.Code, recAcct.Body.String())
	}
	var acctProf gen.ModelProfile
	env.decodeJSON(recAcct, &acctProf)
	if acctProf.OwnerUserId == nil || *acctProf.OwnerUserId != acmeOwnerID {
		t.Fatalf("expected resolved owner_user_id=%q, got %v", acmeOwnerID, acctProf.OwnerUserId)
	}

	recBot := env.do(key2, http.MethodPost, "/api/v1/model-profiles", map[string]any{
		"scope": "bot", "bot_id": atlasBotID, "slug": "key-bot-prof", "name": "Key Bot Profile",
		"instructions": "Bot routing", "fallback_model_ref": "cloud:google/gemini-3.5-flash",
	}, nil)
	if recBot.Code != http.StatusCreated {
		t.Fatalf("key2 create bot profile status=%d want 201; body=%s", recBot.Code, recBot.Body.String())
	}

	// 3. Non-admin API key (key2) listing profiles gets account+bot profiles and NEVER sees member's user profile!
	recList := env.do(key2, http.MethodGet, "/api/v1/model-profiles", nil, nil)
	if recList.Code != http.StatusOK {
		t.Fatalf("key2 list status=%d want 200; body=%s", recList.Code, recList.Body.String())
	}
	var listResp gen.ModelProfileList
	env.decodeJSON(recList, &listResp)
	for _, it := range listResp.Items {
		if it.Id == memberProf.Id {
			t.Fatalf("non-admin API key leaked member private user profile %q", memberProf.Id)
		}
	}
	recGetPrivate := env.do(key2, http.MethodGet, "/api/v1/model-profiles/"+memberProf.Id, nil, nil)
	env.assertProblem(recGetPrivate, http.StatusNotFound, httpx.CodeNotFound)

	// 4. Admin API key (key1) PUT /api/v1/model-policy succeeds with updated_by == nil (SQL NULL, passes char(26))!
	recPol := env.do(key1, http.MethodPut, "/api/v1/model-policy", map[string]any{
		"lock_mode": "curated", "allowed_modes": []string{"cloud", "profile", "manual"}, "max_cost_tier": "flagship",
	}, nil)
	if recPol.Code != http.StatusOK {
		t.Fatalf("key1 PUT policy status=%d want 200; body=%s", recPol.Code, recPol.Body.String())
	}
	var pol gen.AccountModelPolicy
	env.decodeJSON(recPol, &pol)
	if pol.UpdatedBy != nil {
		t.Fatalf("expected nil updated_by for API key principal, got %q", *pol.UpdatedBy)
	}

	// 5. API key works across TestModelProfile, SelectRunModel, SelectInferenceModel, CreateConversationRun, EvictStagedSelection!
	recTest := env.do(key1, http.MethodPost, "/api/v1/model-profiles:test", map[string]any{
		"profile_id": acctProf.Id, "bot_id": atlasBotID, "sample_prompt": "Test from API key",
	}, nil)
	if recTest.Code != http.StatusOK {
		t.Fatalf("key1 testModelProfile status=%d want 200; body=%s", recTest.Code, recTest.Body.String())
	}

	recSel := env.do(key1, http.MethodPost, "/api/v1/bots/"+atlasBotID+"/runs/select", map[string]any{
		"selection":      map[string]any{"mode": "cloud"},
		"prompt_payload": map[string]any{"text": "API key staged run"},
		"stage_prompt":   true,
	}, nil)
	if recSel.Code != http.StatusOK {
		t.Fatalf("key1 selectRunModel status=%d want 200; body=%s", recSel.Code, recSel.Body.String())
	}
	var selDec gen.SelectDecision
	env.decodeJSON(recSel, &selDec)

	// Receipt persisted in real SQLite with 26-char stripped key ID (NOT 30-char "key:...").
	storedRec, err := sqlStore.Receipts().Get(ports.WithAccount(context.Background(), acmeAccountID), selDec.SelectionId)
	if err != nil {
		t.Fatalf("receipt Get: %v", err)
	}
	if storedRec.ActorUserID != acmeKey1ID {
		t.Fatalf("receipt actor_user_id=%q want %q", storedRec.ActorUserID, acmeKey1ID)
	}

	// Second API key (key2) cannot hijack or evict key1's selection_id (404)!
	recHijack := env.do(key2, http.MethodPost, "/api/v1/bots/"+atlasBotID+"/conversations/"+*selDec.ConversationId+"/runs", map[string]any{
		"selection_id": selDec.SelectionId,
	}, nil)
	env.assertProblem(recHijack, http.StatusNotFound, httpx.CodeNotFound)

	recHijackEvict := env.do(key2, http.MethodDelete, "/api/v1/inference/selections/"+selDec.SelectionId, nil, nil)
	env.assertProblem(recHijackEvict, http.StatusNotFound, httpx.CodeNotFound)

	// key1 consumes its own staged selection_id -> 200 OK!
	recRun := env.do(key1, http.MethodPost, "/api/v1/bots/"+atlasBotID+"/conversations/"+*selDec.ConversationId+"/runs", map[string]any{
		"selection_id": selDec.SelectionId,
	}, nil)
	if recRun.Code != http.StatusOK {
		t.Fatalf("key1 createConversationRun status=%d want 200; body=%s", recRun.Code, recRun.Body.String())
	}

	// key1 SelectInferenceModel + EvictStagedSelection!
	recInf := env.do(key1, http.MethodPost, "/api/v1/inference/select", map[string]any{
		"bot_id":         atlasBotID,
		"selection":      map[string]any{"mode": "cloud"},
		"prompt_payload": map[string]any{"text": "Evictable API key prompt"},
		"stage_prompt":   true,
	}, nil)
	if recInf.Code != http.StatusOK {
		t.Fatalf("key1 selectInferenceModel status=%d want 200; body=%s", recInf.Code, recInf.Body.String())
	}
	var infDec gen.SelectDecision
	env.decodeJSON(recInf, &infDec)

	recEvict := env.do(key1, http.MethodDelete, "/api/v1/inference/selections/"+infDec.SelectionId, nil, nil)
	if recEvict.Code != http.StatusNoContent {
		t.Fatalf("key1 evict status=%d want 204; body=%s", recEvict.Code, recEvict.Body.String())
	}
}

// TestBugbot6_MultiRoleCallersCannotBypassStricterRoleOverrides verifies Finding #6
// across TestModelProfile, SelectRunModel, SelectInferenceModel, and inline CreateConversationRun:
// multi-role callers are governed by the strictest-wins intersection of ALL roles, never roles[0].
func TestBugbot6_MultiRoleCallersCannotBypassStricterRoleOverrides(t *testing.T) {
	env := newTestEnv(t)
	owner := principalFor(acmeAccountID, acmeOwnerID)

	mkProf := func(slug, fallback string) gen.ModelProfile {
		r := env.do(owner, http.MethodPost, "/api/v1/model-profiles", map[string]any{
			"scope": "account", "slug": slug, "name": slug,
			"instructions": "Route carefully", "fallback_model_ref": fallback,
		}, nil)
		if r.Code != http.StatusCreated {
			t.Fatalf("create profile %s status=%d; body=%s", slug, r.Code, r.Body.String())
		}
		var p gen.ModelProfile
		env.decodeJSON(r, &p)
		return p
	}
	profLocked := mkProf("locked-prof", "cloud:google/gemini-3.5-flash")
	profOther := mkProf("other-prof", "cloud:google/gemini-4-neon")

	rConv := env.do(owner, http.MethodPost, "/api/v1/bots/"+atlasBotID+"/runs/select", map[string]any{
		"selection": map[string]any{"mode": "cloud"}, "stage_prompt": false,
	}, nil)
	if rConv.Code != http.StatusOK {
		t.Fatalf("seed conversation status=%d", rConv.Code)
	}
	var convDec gen.SelectDecision
	env.decodeJSON(rConv, &convDec)
	convID := *convDec.ConversationId

	// Assign dualUser BOTH "admin" (lexicographically first: roles[0]) AND "member" (roles[1]).
	dualUserID := "01H00000000000000000000U99"
	dualUser := principalFor(acmeAccountID, dualUserID)
	dom := authzenforcer.DomainForAccount(acmeAccountID)
	for _, role := range []string{"role:admin", "role:member"} {
		if _, err := env.enforcer.AddGroupingPolicy(context.Background(), "user:"+dualUserID, role, dom); err != nil {
			t.Fatalf("AddGroupingPolicy(%s): %v", role, err)
		}
	}

	// Subtest A: roles[0]=admin is unrestricted, roles[1]=member is cloud_auto_only!
	r := env.do(owner, http.MethodPut, "/api/v1/model-policy", map[string]any{
		"role_name": "admin", "lock_mode": "unrestricted", "max_cost_tier": "unlimited", "allow_local_byok": true,
	}, nil)
	if r.Code != http.StatusOK {
		t.Fatalf("put admin policy status=%d", r.Code)
	}
	r = env.do(owner, http.MethodPut, "/api/v1/model-policy", map[string]any{
		"role_name": "member", "lock_mode": "cloud_auto_only", "allowed_modes": []string{"cloud"},
		"max_cost_tier": "economy", "allow_local_byok": false,
	}, nil)
	if r.Code != http.StatusOK {
		t.Fatalf("put member cloud_auto_only status=%d; body=%s", r.Code, r.Body.String())
	}
	var memberPol gen.AccountModelPolicy
	env.decodeJSON(r, &memberPol)

	// ALL 4 endpoints MUST enforce member's cloud_auto_only (NOT admin's unrestricted)!
	env.assertProblem(
		env.do(dualUser, http.MethodPost, "/api/v1/model-profiles:test", map[string]any{
			"profile_id": profOther.Id, "bot_id": atlasBotID, "sample_prompt": "try bypass",
		}, nil),
		http.StatusForbidden, modelprofilesapi.CodeModelPolicyViolation,
	)
	env.assertProblem(
		env.do(dualUser, http.MethodPost, "/api/v1/bots/"+atlasBotID+"/runs/select", map[string]any{
			"selection": map[string]any{"mode": "manual", "model_ref": "cloud:google/gemini-4-neon"},
		}, nil),
		http.StatusForbidden, modelprofilesapi.CodeModelPolicyViolation,
	)
	env.assertProblem(
		env.do(dualUser, http.MethodPost, "/api/v1/inference/select", map[string]any{
			"bot_id": atlasBotID, "selection": map[string]any{"mode": "profile", "profile_id": profOther.Id},
		}, nil),
		http.StatusForbidden, modelprofilesapi.CodeModelPolicyViolation,
	)
	env.assertProblem(
		env.do(dualUser, http.MethodPost, "/api/v1/bots/"+atlasBotID+"/conversations/"+convID+"/runs", map[string]any{
			"text":      "inline bypass attempt",
			"selection": map[string]any{"mode": "manual", "model_ref": "cloud:google/gemini-4-neon"},
		}, nil),
		http.StatusForbidden, modelprofilesapi.CodeModelPolicyViolation,
	)
	// Pure cloud mode still succeeds and obeys economy ceiling!
	rCloud := env.do(dualUser, http.MethodPost, "/api/v1/bots/"+atlasBotID+"/runs/select", map[string]any{
		"selection": map[string]any{"mode": "cloud"}, "task_excerpt": "Quick check",
	}, nil)
	if rCloud.Code != http.StatusOK {
		t.Fatalf("dualUser mode=cloud status=%d want 200; body=%s", rCloud.Code, rCloud.Body.String())
	}

	// Subtest B: roles[1]=member switches to profile_locked (profLocked)!
	r = env.do(owner, http.MethodPut, "/api/v1/model-policy", map[string]any{
		"role_name": "member", "version": memberPol.Version,
		"lock_mode": "profile_locked", "locked_profile_id": profLocked.Id, "allowed_modes": []string{"profile"},
	}, nil)
	if r.Code != http.StatusOK {
		t.Fatalf("put member profile_locked status=%d; body=%s", r.Code, r.Body.String())
	}
	env.decodeJSON(r, &memberPol)

	// TestModelProfile with profOther -> 403 profile_locked; with profLocked -> 200 OK!
	env.assertProblem(
		env.do(dualUser, http.MethodPost, "/api/v1/model-profiles:test", map[string]any{
			"profile_id": profOther.Id, "bot_id": atlasBotID, "sample_prompt": "wrong profile",
		}, nil),
		http.StatusForbidden, modelprofilesapi.CodeProfileLocked,
	)
	rGoodTest := env.do(dualUser, http.MethodPost, "/api/v1/model-profiles:test", map[string]any{
		"profile_id": profLocked.Id, "bot_id": atlasBotID, "sample_prompt": "locked profile",
	}, nil)
	if rGoodTest.Code != http.StatusOK {
		t.Fatalf("dualUser test locked profile status=%d want 200; body=%s", rGoodTest.Code, rGoodTest.Body.String())
	}

	// Inline CreateConversationRun requesting mode=cloud MUST be forced onto profLocked!
	rForced := env.do(dualUser, http.MethodPost, "/api/v1/bots/"+atlasBotID+"/conversations/"+convID+"/runs", map[string]any{
		"text":      "must use locked profile",
		"selection": map[string]any{"mode": "cloud"},
	}, nil)
	if rForced.Code != http.StatusOK {
		t.Fatalf("dualUser inline run under profile_locked status=%d want 200; body=%s", rForced.Code, rForced.Body.String())
	}
	var forcedRun gen.Run
	env.decodeJSON(rForced, &forcedRun)
	if forcedRun.ProfileId == nil || *forcedRun.ProfileId != profLocked.Id {
		t.Fatalf("inline run bypassed roles[1] profile_locked: profile_id=%v want %q", forcedRun.ProfileId, profLocked.Id)
	}

	// Subtest C: split constraints across two roles (admin allows only cloud:google/*, member caps cost_tier=economy & effort=low).
	rAdmin := env.do(owner, http.MethodPut, "/api/v1/model-policy", map[string]any{
		"role_name": "admin", "version": 1, "lock_mode": "curated",
		"allowed_modes":        []string{"cloud", "profile", "manual"},
		"allowed_cloud_models": []string{"cloud:google/*"},
		"max_cost_tier":        "unlimited",
	}, nil)
	if rAdmin.Code != http.StatusOK {
		t.Fatalf("put admin google-only status=%d; body=%s", rAdmin.Code, rAdmin.Body.String())
	}
	rMem := env.do(owner, http.MethodPut, "/api/v1/model-policy", map[string]any{
		"role_name": "member", "version": memberPol.Version, "lock_mode": "curated",
		"allowed_modes":        []string{"cloud", "profile", "manual"},
		"max_cost_tier":        "economy",
		"max_reasoning_effort": "low",
	}, nil)
	if rMem.Code != http.StatusOK {
		t.Fatalf("put member economy/low status=%d; body=%s", rMem.Code, rMem.Body.String())
	}

	// Google flagship violates member's economy tier -> 403!
	env.assertProblem(
		env.do(dualUser, http.MethodPost, "/api/v1/bots/"+atlasBotID+"/runs/select", map[string]any{
			"selection": map[string]any{"mode": "manual", "model_ref": "cloud:google/gemini-4-neon"},
		}, nil),
		http.StatusForbidden, modelprofilesapi.CodeModelNotAllowed,
	)
	// Anthropic economy violates admin's cloud:google/* allowlist -> 403!
	env.assertProblem(
		env.do(dualUser, http.MethodPost, "/api/v1/bots/"+atlasBotID+"/runs/select", map[string]any{
			"selection": map[string]any{"mode": "manual", "model_ref": "cloud:anthropic/claude-haiku-4-5"},
		}, nil),
		http.StatusForbidden, modelprofilesapi.CodeModelNotAllowed,
	)
	// Google economy satisfies BOTH roles, and reasoning_effort=high is clamped to low!
	rBothOK := env.do(dualUser, http.MethodPost, "/api/v1/bots/"+atlasBotID+"/runs/select", map[string]any{
		"selection": map[string]any{"mode": "manual", "model_ref": "cloud:google/gemini-3-flash", "reasoning_effort": "high"},
	}, nil)
	if rBothOK.Code != http.StatusOK {
		t.Fatalf("dualUser Google economy status=%d want 200; body=%s", rBothOK.Code, rBothOK.Body.String())
	}
	var clampedDec gen.SelectDecision
	env.decodeJSON(rBothOK, &clampedDec)
	if clampedDec.ReasoningEffort != gen.ModelReasoningEffortLow {
		t.Fatalf("reasoning_effort=%q want low (clamped by roles[1])", clampedDec.ReasoningEffort)
	}
}

type failingListProfileRepo struct {
	modelselect.ModelProfileRepo
	listErr error
}

func (f failingListProfileRepo) List(context.Context, ports.ListOpts) (ports.Page[modelselect.ModelProfile], error) {
	return ports.Page[modelselect.ModelProfile]{}, f.listErr
}

type failingCommands struct {
	err error
}

func (f failingCommands) Enqueue(context.Context, string, string, json.RawMessage) (ports.Command, error) {
	return ports.Command{}, f.err
}

type failingConvPutRepo struct {
	ports.ConversationRepo[bots.Conversation]
	putErr error
}

func (f failingConvPutRepo) Put(context.Context, bots.Conversation) error {
	return f.putErr
}

// TestBugbot7_ListModelProfilesAndSelectPropagateErrors verifies Finding #7 + select.go audit:
// DB/queue errors are propagated as 500 instead of silently swallowed into 200 OK.
func TestBugbot7_ListModelProfilesAndSelectPropagateErrors(t *testing.T) {
	t.Run("listModelProfiles_bot_fetch_db_error_returns_500", func(t *testing.T) {
		env := newTestEnv(t)
		h, err := modelprofilesapi.New(modelprofilesapi.Config{
			Profiles: failingListProfileRepo{ModelProfileRepo: env.profiles, listErr: errors.New("db connection lost")},
			Policies: env.policies,
			Enforcer: env.enforcer,
			Clock:    env.clock,
		})
		if err != nil {
			t.Fatalf("New: %v", err)
		}
		r := chi.NewRouter()
		gen.HandlerFromMux(modelprofilesapi.WrapServer(nil, h), r)
		env.router = r

		member := principalFor(acmeAccountID, acmeMemberID)
		rec := env.do(member, http.MethodGet, "/api/v1/model-profiles", nil, nil)
		env.assertProblem(rec, http.StatusInternalServerError, httpx.CodeInternal)
	})

	t.Run("createConversationRun_enqueue_error_returns_500", func(t *testing.T) {
		env := newTestEnv(t)
		env.forwarder.online = false
		selSvc := newTestSelectorForEnv(t, env)
		h, err := modelprofilesapi.New(modelprofilesapi.Config{
			Profiles:       env.profiles,
			Policies:       env.policies,
			Receipts:       env.receipts,
			StagedPrompts:  env.stageStore,
			Selector:       selSvc,
			Bots:           env.botsStore.Bots(),
			Conversations:  env.botsStore.Conversations(),
			Messages:       env.botsStore.Messages(),
			Runs:           env.botsStore.Runs(),
			DeviceResolver: env.devResolver,
			Commands:       failingCommands{err: errors.New("queue unavailable")},
			Forwarder:      env.forwarder,
			Enforcer:       env.enforcer,
			Clock:          env.clock,
		})
		if err != nil {
			t.Fatalf("New: %v", err)
		}
		r := chi.NewRouter()
		gen.HandlerFromMux(modelprofilesapi.WrapServer(nil, h), r)
		env.router = r

		owner := principalFor(acmeAccountID, acmeOwnerID)
		convID := corestore.NewULID()
		botCopy := atlasBotID
		if err := env.botsStore.Conversations().Put(ports.WithAccount(context.Background(), acmeAccountID), bots.Conversation{
			ID: convID, AccountID: acmeAccountID, BotID: &botCopy, Kind: "direct", CreatedAt: env.clock.Now().UTC(),
		}); err != nil {
			t.Fatalf("seed conv: %v", err)
		}

		rec := env.do(owner, http.MethodPost, "/api/v1/bots/"+atlasBotID+"/conversations/"+convID+"/runs", map[string]any{
			"text": "offline enqueue failure", "selection": map[string]any{"mode": "cloud"},
		}, nil)
		env.assertProblem(rec, http.StatusInternalServerError, httpx.CodeInternal)
	})

	t.Run("selectRunModel_conversation_put_error_returns_500_and_evicts_stage", func(t *testing.T) {
		env := newTestEnv(t)
		selSvc := newTestSelectorForEnv(t, env)
		h, err := modelprofilesapi.New(modelprofilesapi.Config{
			Profiles:      env.profiles,
			Policies:      env.policies,
			Receipts:      env.receipts,
			StagedPrompts: env.stageStore,
			Selector:      selSvc,
			Bots:          env.botsStore.Bots(),
			Conversations: failingConvPutRepo{ConversationRepo: env.botsStore.Conversations(), putErr: errors.New("conv write failed")},
			Enforcer:      env.enforcer,
			Clock:         env.clock,
		})
		if err != nil {
			t.Fatalf("New: %v", err)
		}
		r := chi.NewRouter()
		gen.HandlerFromMux(modelprofilesapi.WrapServer(nil, h), r)
		env.router = r

		owner := principalFor(acmeAccountID, acmeOwnerID)
		rec := env.do(owner, http.MethodPost, "/api/v1/bots/"+atlasBotID+"/runs/select", map[string]any{
			"selection":      map[string]any{"mode": "cloud"},
			"prompt_payload": map[string]any{"text": "should be evicted on failure"},
			"stage_prompt":   true,
		}, nil)
		env.assertProblem(rec, http.StatusInternalServerError, httpx.CodeInternal)
	})
}

// TestBugbot8_PaginationValidationLinkHeaderAndSelectValidation verifies Finding #8
// and select.go input validation (limit bounds, opaque cursor, RFC 8288 Link header,
// stage_ttl_seconds bounds, and CreateConversationRun origin enum).
func TestBugbot8_PaginationValidationLinkHeaderAndSelectValidation(t *testing.T) {
	env := newTestEnv(t)
	owner := principalFor(acmeAccountID, acmeOwnerID)

	// Create 3 account profiles to paginate across 2 pages (limit=2).
	for _, slug := range []string{"page-a", "page-b", "page-c"} {
		r := env.do(owner, http.MethodPost, "/api/v1/model-profiles", map[string]any{
			"scope": "account", "slug": slug, "name": slug,
			"instructions": "Route " + slug, "fallback_model_ref": "cloud:google/gemini-3.5-flash",
		}, nil)
		if r.Code != http.StatusCreated {
			t.Fatalf("create %s status=%d", slug, r.Code)
		}
	}

	// 1. Invalid limit values -> 400 invalid_limit (non-numeric also rejected with 400).
	for _, q := range []string{"limit=0", "limit=-5", "limit=201"} {
		r := env.do(owner, http.MethodGet, "/api/v1/model-profiles?"+q, nil, nil)
		env.assertProblem(r, http.StatusBadRequest, httpx.CodeInvalidLimit)
	}
	if rNonInt := env.do(owner, http.MethodGet, "/api/v1/model-profiles?limit=abc", nil, nil); rNonInt.Code != http.StatusBadRequest {
		t.Fatalf("limit=abc status=%d want 400", rNonInt.Code)
	}

	// 2. Malformed cursor tokens -> 400 invalid_cursor.
	for _, q := range []string{"cursor=not!valid!base64", "cursor=YWJj=", "cursor=%20bad"} {
		r := env.do(owner, http.MethodGet, "/api/v1/model-profiles?"+q, nil, nil)
		env.assertProblem(r, http.StatusBadRequest, httpx.CodeInvalidCursor)
	}

	// 3. Valid opaque pagination + RFC 8288 Link header!
	recPage1 := env.do(owner, http.MethodGet, "/api/v1/model-profiles?scope=account&limit=2", nil, nil)
	if recPage1.Code != http.StatusOK {
		t.Fatalf("page1 status=%d want 200; body=%s", recPage1.Code, recPage1.Body.String())
	}
	var page1 gen.ModelProfileList
	env.decodeJSON(recPage1, &page1)
	if len(page1.Items) != 2 || page1.NextCursor == nil || *page1.NextCursor == "" {
		t.Fatalf("expected 2 items + next_cursor on page1, got len=%d next=%v", len(page1.Items), page1.NextCursor)
	}
	// Cursor must be an opaque base64url token, NOT the raw ULID.
	if *page1.NextCursor == page1.Items[1].Id {
		t.Fatalf("next_cursor must be opaque base64url token, not raw ID %q", *page1.NextCursor)
	}
	linkHdr := recPage1.Header().Get(httpx.HeaderLink)
	if !strings.Contains(linkHdr, `rel="next"`) || !strings.Contains(linkHdr, "cursor="+url.QueryEscape(*page1.NextCursor)) {
		t.Fatalf("expected RFC 8288 Link header with next_cursor, got %q", linkHdr)
	}

	// Page 2 using returned opaque cursor returns the remaining 1 item and NO Link header.
	recPage2 := env.do(owner, http.MethodGet, "/api/v1/model-profiles?scope=account&limit=2&cursor="+url.QueryEscape(*page1.NextCursor), nil, nil)
	if recPage2.Code != http.StatusOK {
		t.Fatalf("page2 status=%d want 200; body=%s", recPage2.Code, recPage2.Body.String())
	}
	var page2 gen.ModelProfileList
	env.decodeJSON(recPage2, &page2)
	if len(page2.Items) != 1 || page2.NextCursor != nil {
		t.Fatalf("expected 1 item + nil next_cursor on page2, got len=%d next=%v", len(page2.Items), page2.NextCursor)
	}
	if page2.Items[0].Id == page1.Items[0].Id || page2.Items[0].Id == page1.Items[1].Id {
		t.Fatalf("page2 returned duplicate item %q", page2.Items[0].Id)
	}
	if gotLink := recPage2.Header().Get(httpx.HeaderLink); gotLink != "" {
		t.Fatalf("expected empty Link header on final page, got %q", gotLink)
	}

	// 4. select.go input validation: stage_ttl_seconds out of [10, 300] and invalid origin enum.
	for _, ttl := range []int{-1, 0, 9, 301} {
		r := env.do(owner, http.MethodPost, "/api/v1/bots/"+atlasBotID+"/runs/select", map[string]any{
			"selection": map[string]any{"mode": "cloud"}, "stage_ttl_seconds": ttl,
		}, nil)
		prob := env.assertProblem(r, http.StatusUnprocessableEntity, httpx.CodeValidationFailed)
		if prob.Pointer != "/stage_ttl_seconds" {
			t.Fatalf("ttl=%d pointer=%q want /stage_ttl_seconds", ttl, prob.Pointer)
		}
	}

	convID := corestore.NewULID()
	botCopy := atlasBotID
	if err := env.botsStore.Conversations().Put(ports.WithAccount(context.Background(), acmeAccountID), bots.Conversation{
		ID: convID, AccountID: acmeAccountID, BotID: &botCopy, Kind: "direct", CreatedAt: env.clock.Now().UTC(),
	}); err != nil {
		t.Fatalf("seed conv: %v", err)
	}
	rBadOrigin := env.do(owner, http.MethodPost, "/api/v1/bots/"+atlasBotID+"/conversations/"+convID+"/runs", map[string]any{
		"text": "hello", "origin": "prompt_injected_origin",
	}, nil)
	prob := env.assertProblem(rBadOrigin, http.StatusUnprocessableEntity, httpx.CodeValidationFailed)
	if prob.Pointer != "/origin" {
		t.Fatalf("invalid origin pointer=%q want /origin", prob.Pointer)
	}
}

// TestBugbotR2_1_MultiRoleOrthogonalAutoSelectionAndNoOrphanReceipts verifies Bugbot R2 Finding #1:
// multi-role callers with orthogonal role restrictions (e.g. Role A allowlist + Role B cost tier)
// evaluate candidate filtering directly against the pre-intersected combinedEff policy inside
// ModelSelector.SelectAndStage and ModelSelector.TestProfile — selecting a valid permitted model
// without 403, and returning 403 with ZERO orphan SelectionReceipts when the intersection is empty.
func TestBugbotR2_1_MultiRoleOrthogonalAutoSelectionAndNoOrphanReceipts(t *testing.T) {
	env := newTestEnv(t)
	owner := principalFor(acmeAccountID, acmeOwnerID)
	dualUserID := corestore.NewULID()
	dualUser := principalFor(acmeAccountID, dualUserID)

	// Assign BOTH admin and member roles to dualUser.
	dom := authzenforcer.DomainForAccount(acmeAccountID)
	for _, role := range []string{"role:admin", "role:member"} {
		if _, err := env.enforcer.AddGroupingPolicy(context.Background(), "user:"+dualUserID, role, dom); err != nil {
			t.Fatalf("AddGroupingPolicy(%s): %v", role, err)
		}
	}

	// Role A (admin): allows only cloud:google/*, unlimited cost tier.
	rAdmin := env.do(owner, http.MethodPut, "/api/v1/model-policy", map[string]any{
		"role_name":            "admin",
		"lock_mode":            "curated",
		"allowed_modes":        []string{"cloud", "profile", "manual"},
		"allowed_cloud_models": []string{"cloud:google/*"},
		"max_cost_tier":        "unlimited",
		"max_reasoning_effort": "high",
	}, nil)
	if rAdmin.Code != http.StatusOK {
		t.Fatalf("put admin policy status=%d; body=%s", rAdmin.Code, rAdmin.Body.String())
	}
	var adminPol gen.AccountModelPolicy
	env.decodeJSON(rAdmin, &adminPol)

	// Role B (member): no allowlist restriction, but caps max_cost_tier=economy.
	// Note pickStrictestRole prefers member (economy < unlimited) over admin, so a
	// single-role ModelSelector would filter only by economy (picking Anthropic Haiku
	// or OpenAI mini) and then fail post-check with 403 + an orphan receipt!
	rMember := env.do(owner, http.MethodPut, "/api/v1/model-policy", map[string]any{
		"role_name":            "member",
		"lock_mode":            "curated",
		"allowed_modes":        []string{"cloud", "profile", "manual"},
		"max_cost_tier":        "economy",
		"max_reasoning_effort": "high",
	}, nil)
	if rMember.Code != http.StatusOK {
		t.Fatalf("put member policy status=%d; body=%s", rMember.Code, rMember.Body.String())
	}

	// 1. Auto cloud selection on /bots/{botId}/runs/select MUST succeed with 200 OK
	// and pick cloud:google/gemini-3-flash (the unique google + economy candidate).
	rBotSelect := env.do(dualUser, http.MethodPost, "/api/v1/bots/"+atlasBotID+"/runs/select", map[string]any{
		"selection":      map[string]any{"mode": "cloud"},
		"task_excerpt":   "quick lookup",
		"prompt_payload": map[string]any{"text": "quick lookup"},
		"stage_prompt":   true,
	}, nil)
	if rBotSelect.Code != http.StatusOK {
		t.Fatalf("orthogonal multi-role cloud auto select status=%d want 200; body=%s", rBotSelect.Code, rBotSelect.Body.String())
	}
	var botDec gen.SelectDecision
	env.decodeJSON(rBotSelect, &botDec)
	if botDec.ResolvedTarget != "cloud:google/gemini-3-flash" {
		t.Fatalf("bot select target=%q want cloud:google/gemini-3-flash", botDec.ResolvedTarget)
	}

	// 2. Account-wide /inference/select (without bot_id, selectorBotID="_inference") MUST
	// also evaluate combinedEff directly and pick cloud:google/gemini-3-flash.
	rInfSelect := env.do(dualUser, http.MethodPost, "/api/v1/inference/select", map[string]any{
		"selection":    map[string]any{"mode": "cloud"},
		"task_excerpt": "quick account-wide inference",
	}, nil)
	if rInfSelect.Code != http.StatusOK {
		t.Fatalf("orthogonal multi-role inference select status=%d want 200; body=%s", rInfSelect.Code, rInfSelect.Body.String())
	}
	var infDec gen.SelectDecision
	env.decodeJSON(rInfSelect, &infDec)
	if infDec.ResolvedTarget != "cloud:google/gemini-3-flash" {
		t.Fatalf("inference select target=%q want cloud:google/gemini-3-flash", infDec.ResolvedTarget)
	}

	// 3. TestModelProfile MUST also evaluate combinedEff directly.
	rProf := env.do(owner, http.MethodPost, "/api/v1/model-profiles", map[string]any{
		"scope": "account", "slug": "r2-multi-role-prof", "name": "R2 Multi Role Prof",
		"instructions":       "use Anthropic Opus if available, otherwise fast model",
		"fallback_model_ref": "cloud:anthropic/claude-opus-4-6",
	}, nil)
	if rProf.Code != http.StatusCreated {
		t.Fatalf("create profile status=%d; body=%s", rProf.Code, rProf.Body.String())
	}
	var prof gen.ModelProfile
	env.decodeJSON(rProf, &prof)

	rTest := env.do(dualUser, http.MethodPost, "/api/v1/model-profiles:test", map[string]any{
		"profile_id":    prof.Id,
		"bot_id":        atlasBotID,
		"sample_prompt": "summarize this email",
	}, nil)
	if rTest.Code != http.StatusOK {
		t.Fatalf("orthogonal multi-role TestModelProfile status=%d want 200; body=%s", rTest.Code, rTest.Body.String())
	}
	var testDec gen.SelectDecision
	env.decodeJSON(rTest, &testDec)
	if testDec.ResolvedTarget != "cloud:google/gemini-3-flash" {
		t.Fatalf("TestModelProfile target=%q want cloud:google/gemini-3-flash", testDec.ResolvedTarget)
	}

	// 4. Disjoint orthogonal constraints (admin allows only flagship Opus, member caps
	// max_cost_tier=economy) MUST fail with 403 model_not_allowed BEFORE persisting
	// any SelectionReceipt (zero orphan receipts!).
	rDisjoint := env.do(owner, http.MethodPut, "/api/v1/model-policy", map[string]any{
		"role_name":            "admin",
		"version":              adminPol.Version,
		"lock_mode":            "curated",
		"allowed_modes":        []string{"cloud", "profile", "manual"},
		"allowed_cloud_models": []string{"cloud:anthropic/claude-opus-4-6"},
		"max_cost_tier":        "unlimited",
		"max_reasoning_effort": "high",
	}, nil)
	if rDisjoint.Code != http.StatusOK {
		t.Fatalf("put disjoint admin policy status=%d; body=%s", rDisjoint.Code, rDisjoint.Body.String())
	}

	receiptsBefore := env.receipts.Count(acmeAccountID)
	rFail := env.do(dualUser, http.MethodPost, "/api/v1/bots/"+atlasBotID+"/runs/select", map[string]any{
		"selection":      map[string]any{"mode": "cloud"},
		"task_excerpt":   "cannot satisfy both roles",
		"prompt_payload": map[string]any{"text": "cannot satisfy both roles"},
		"stage_prompt":   true,
	}, nil)
	env.assertProblem(rFail, http.StatusForbidden, modelprofilesapi.CodeModelNotAllowed)
	if after := env.receipts.Count(acmeAccountID); after != receiptsBefore {
		t.Fatalf("disjoint multi-role failure persisted orphan SelectionReceipt(s): before=%d after=%d", receiptsBefore, after)
	}
}

// TestBugbotR2_2_MultiRoleClampedEffortPersistedInStageReceiptAndRun verifies Bugbot R2 Finding #2:
// when a secondary role carries a stricter MaxReasoningEffort ceiling than the role with stricter
// LockMode, ModelSelector clamps ReasoningEffort against combinedEff BEFORE staging in
// StagedPromptStore and persisting in SelectionReceiptRepo so CreateConversationRun executes with
// the clamped effort on both the two-step staged path and the inline path.
func TestBugbotR2_2_MultiRoleClampedEffortPersistedInStageReceiptAndRun(t *testing.T) {
	env := newTestEnv(t)
	owner := principalFor(acmeAccountID, acmeOwnerID)
	dualUserID := corestore.NewULID()
	dualUser := principalFor(acmeAccountID, dualUserID)

	dom := authzenforcer.DomainForAccount(acmeAccountID)
	for _, role := range []string{"role:admin", "role:member"} {
		if _, err := env.enforcer.AddGroupingPolicy(context.Background(), "user:"+dualUserID, role, dom); err != nil {
			t.Fatalf("AddGroupingPolicy(%s): %v", role, err)
		}
	}

	// Role A (admin): stricter LockMode (curated > unrestricted), high effort ceiling, google-only.
	// Role B (member): looser LockMode (unrestricted), stricter MaxReasoningEffort (low).
	// pickStrictestRole selects admin, so ONLY pre-intersected combinedEff enforcement
	// inside ModelSelector can clamp effort BEFORE staging & receipt persistence!
	rAdmin := env.do(owner, http.MethodPut, "/api/v1/model-policy", map[string]any{
		"role_name":            "admin",
		"lock_mode":            "curated",
		"allowed_modes":        []string{"cloud", "profile", "manual"},
		"allowed_cloud_models": []string{"cloud:google/*"},
		"max_reasoning_effort": "high",
	}, nil)
	if rAdmin.Code != http.StatusOK {
		t.Fatalf("put admin policy status=%d; body=%s", rAdmin.Code, rAdmin.Body.String())
	}
	rMember := env.do(owner, http.MethodPut, "/api/v1/model-policy", map[string]any{
		"role_name":            "member",
		"lock_mode":            "unrestricted",
		"allowed_modes":        []string{"cloud", "profile", "manual"},
		"max_reasoning_effort": "low",
	}, nil)
	if rMember.Code != http.StatusOK {
		t.Fatalf("put member policy status=%d; body=%s", rMember.Code, rMember.Body.String())
	}

	convID := corestore.NewULID()
	botCopy := atlasBotID
	acmeCtx := ports.WithAccount(context.Background(), acmeAccountID)
	if err := env.botsStore.Conversations().Put(acmeCtx, bots.Conversation{
		ID: convID, AccountID: acmeAccountID, BotID: &botCopy, Kind: "direct", CreatedAt: env.clock.Now().UTC(),
	}); err != nil {
		t.Fatalf("seed conv: %v", err)
	}

	// Step 1: F22 Select + Stage with reasoning_effort="high".
	rSel := env.do(dualUser, http.MethodPost, "/api/v1/bots/"+atlasBotID+"/runs/select", map[string]any{
		"conversation_id": convID,
		"selection":       map[string]any{"mode": "cloud", "reasoning_effort": "high"},
		"task_excerpt":    "deep reasoning request",
		"prompt_payload":  map[string]any{"text": "deep reasoning request"},
		"stage_prompt":    true,
	}, nil)
	if rSel.Code != http.StatusOK {
		t.Fatalf("select+stage status=%d want 200; body=%s", rSel.Code, rSel.Body.String())
	}
	var dec gen.SelectDecision
	env.decodeJSON(rSel, &dec)
	if !dec.Staged {
		t.Fatalf("expected staged=true")
	}
	if dec.ReasoningEffort != gen.ModelReasoningEffortLow {
		t.Fatalf("SelectDecision reasoning_effort=%q want low", dec.ReasoningEffort)
	}

	// SelectionReceiptRepo MUST have persisted the clamped effort ("low"), NOT "high".
	rec, err := env.receipts.Get(acmeCtx, dec.SelectionId)
	if err != nil {
		t.Fatalf("receipts.Get(%q): %v", dec.SelectionId, err)
	}
	if rec.ReasoningEffort != modelselect.ReasoningEffortLow {
		t.Fatalf("SelectionReceipt persisted unclamped reasoning_effort=%q, want low", rec.ReasoningEffort)
	}

	// Step 2: CreateConversationRun consuming the staged selection_id MUST execute with
	// clamped reasoning_effort="low" from StagedPromptStore (in both Run response and forwarded body).
	rRun := env.do(dualUser, http.MethodPost, "/api/v1/bots/"+atlasBotID+"/conversations/"+convID+"/runs", map[string]any{
		"selection_id": dec.SelectionId,
	}, nil)
	if rRun.Code != http.StatusOK {
		t.Fatalf("CreateConversationRun(staged) status=%d want 200; body=%s", rRun.Code, rRun.Body.String())
	}
	var run gen.Run
	env.decodeJSON(rRun, &run)
	if run.ReasoningEffort == nil || *run.ReasoningEffort != string(gen.ModelReasoningEffortLow) {
		t.Fatalf("staged Run reasoning_effort=%v want low", run.ReasoningEffort)
	}

	env.forwarder.mu.Lock()
	fwdBody := append([]byte(nil), env.forwarder.lastBody...)
	env.forwarder.mu.Unlock()
	var fwdPayload map[string]any
	if err := json.Unmarshal(fwdBody, &fwdPayload); err != nil {
		t.Fatalf("unmarshal forwarded payload: %v", err)
	}
	if got, _ := fwdPayload["reasoning_effort"].(string); got != "low" {
		t.Fatalf("forwarded staged run carried unclamped reasoning_effort=%q, want low", got)
	}

	// Step 3: Inline CreateConversationRun requesting reasoning_effort="high" MUST also
	// persist clamped "low" into SelectionReceiptRepo, Run, and forwarded device payload.
	rInline := env.do(dualUser, http.MethodPost, "/api/v1/bots/"+atlasBotID+"/conversations/"+convID+"/runs", map[string]any{
		"text":      "inline deep reasoning request",
		"selection": map[string]any{"mode": "cloud", "reasoning_effort": "high"},
	}, nil)
	if rInline.Code != http.StatusOK {
		t.Fatalf("CreateConversationRun(inline) status=%d want 200; body=%s", rInline.Code, rInline.Body.String())
	}
	var inlineRun gen.Run
	env.decodeJSON(rInline, &inlineRun)
	if inlineRun.ReasoningEffort == nil || *inlineRun.ReasoningEffort != string(gen.ModelReasoningEffortLow) {
		t.Fatalf("inline Run reasoning_effort=%v want low", inlineRun.ReasoningEffort)
	}
	if inlineRun.SelectionId == nil || *inlineRun.SelectionId == "" {
		t.Fatalf("expected inline Run selection_id to be populated")
	}
	inlineRec, err := env.receipts.Get(acmeCtx, *inlineRun.SelectionId)
	if err != nil {
		t.Fatalf("receipts.Get(inline): %v", err)
	}
	if inlineRec.ReasoningEffort != modelselect.ReasoningEffortLow {
		t.Fatalf("inline SelectionReceipt persisted unclamped reasoning_effort=%q, want low", inlineRec.ReasoningEffort)
	}
	env.forwarder.mu.Lock()
	inlineFwdBody := append([]byte(nil), env.forwarder.lastBody...)
	env.forwarder.mu.Unlock()
	var inlineFwdPayload map[string]any
	if err := json.Unmarshal(inlineFwdBody, &inlineFwdPayload); err != nil {
		t.Fatalf("unmarshal inline forwarded payload: %v", err)
	}
	if got, _ := inlineFwdPayload["reasoning_effort"].(string); got != "low" {
		t.Fatalf("forwarded inline run carried unclamped reasoning_effort=%q, want low", got)
	}
}
