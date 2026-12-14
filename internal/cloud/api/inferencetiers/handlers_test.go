package inferencetiers_test

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/hugo-ai/hugo/api/gen"
	authzenforcer "github.com/hugo-ai/hugo/internal/authz/enforcer"
	"github.com/hugo-ai/hugo/internal/authz/load"
	inferencetiersapi "github.com/hugo-ai/hugo/internal/cloud/api/inferencetiers"
	corestore "github.com/hugo-ai/hugo/internal/store/core"
	"github.com/hugo-ai/hugo/internal/store/inferencetiers"
	"github.com/hugo-ai/hugo/internal/vault"
	"github.com/hugo-ai/hugo/pkg/ports"
)

const (
	acmeAcctID   = "01J0000000000000000000ACME"
	globexAcctID = "01J0000000000000000000GLOB"
	acmeOwnerID  = "01J00000000000000000ACME01"
	acmeAdminID  = "01J00000000000000000ACME02"
	acmeMemberID = "01J00000000000000000ACME03"
	acmeViewerID = "01J00000000000000000ACME04"
	acmeApprID   = "01J00000000000000000ACME05"
	globexOwnID  = "01J00000000000000000GLOB01"
)

type fixedClk struct{ t time.Time }

func (c fixedClk) Now() time.Time { return c.t }
func (c fixedClk) After(d time.Duration) <-chan time.Time {
	ch := make(chan time.Time, 1)
	ch <- c.t.Add(d)
	return ch
}

func newHandlerHarness(t *testing.T) (*inferencetiersapi.Handler, *inferencetiers.Store, *authzenforcer.Enforcer) {
	t.Helper()
	ctx := context.Background()
	clk := fixedClk{t: time.Date(2026, 12, 13, 15, 0, 0, 0, time.UTC)}
	cs, err := corestore.Open(ctx, corestore.Config{
		Dialect: corestore.DialectSQLite,
		DSN:     filepath.Join(t.TempDir(), "handlers.db"),
		Clock:   clk,
	})
	if err != nil {
		t.Fatalf("corestore.Open: %v", err)
	}
	t.Cleanup(func() { _ = cs.Close() })
	if err := cs.Migrate(ctx); err != nil {
		t.Fatalf("corestore.Migrate: %v", err)
	}
	db := cs.DB()
	if err := db.Exec(`INSERT INTO accounts(id, slug, name, kind, plan_id, created_at) VALUES
		(?, 'acme', 'Acme Corp', 'org', 'pro', '2026-12-13T00:00:00Z'),
		(?, 'globex', 'Globex Solo', 'personal', 'free', '2026-12-13T00:00:00Z')`, acmeAcctID, globexAcctID).Error; err != nil {
		t.Fatalf("insert accounts: %v", err)
	}
	if err := db.Exec(`INSERT INTO users(id, email, display_name, auth_type, status, created_at) VALUES
		(?, 'owner@acme.test', 'Acme Owner', 'oidc', 'active', '2026-12-13T00:00:00Z'),
		(?, 'admin@acme.test', 'Acme Admin', 'oidc', 'active', '2026-12-13T00:00:00Z'),
		(?, 'member@acme.test', 'Acme Member', 'oidc', 'active', '2026-12-13T00:00:00Z'),
		(?, 'viewer@acme.test', 'Acme Viewer', 'oidc', 'active', '2026-12-13T00:00:00Z'),
		(?, 'approver@acme.test', 'Acme Approver', 'oidc', 'active', '2026-12-13T00:00:00Z'),
		(?, 'owner@globex.test', 'Globex Owner', 'oidc', 'active', '2026-12-13T00:00:00Z')`,
		acmeOwnerID, acmeAdminID, acmeMemberID, acmeViewerID, acmeApprID, globexOwnID).Error; err != nil {
		t.Fatalf("insert users: %v", err)
	}

	var raw [32]byte
	if _, err := rand.Read(raw[:]); err != nil {
		t.Fatalf("rand.Read: %v", err)
	}
	ring, err := vault.NewLocalKeyRing("test-kek-v1", map[string][]byte{"test-kek-v1": raw[:]})
	if err != nil {
		t.Fatalf("NewLocalKeyRing: %v", err)
	}
	t.Cleanup(ring.Close)
	cipher, err := vault.NewEnvelopeCipher(ring)
	if err != nil {
		t.Fatalf("NewEnvelopeCipher: %v", err)
	}

	st, err := inferencetiers.New(inferencetiers.DialectSQLite, db, inferencetiers.WithClock(clk), inferencetiers.WithCipher(cipher))
	if err != nil {
		t.Fatalf("inferencetiers.New: %v", err)
	}
	if err := st.EnsureSchema(context.Background()); err != nil {
		t.Fatalf("EnsureSchema: %v", err)
	}

	if _, err := load.NewLoader(cs, nil).LoadDefault(ctx); err != nil {
		t.Fatalf("load default casbin policy: %v", err)
	}
	enf, err := authzenforcer.New(authzenforcer.Config{
		DB:    db,
		Clock: clk,
	})
	if err != nil {
		t.Fatalf("authzenforcer.New: %v", err)
	}
	t.Cleanup(func() { _ = enf.Close(context.Background()) })

	domAcme := authzenforcer.DomainForAccount(acmeAcctID)
	domGlobex := authzenforcer.DomainForAccount(globexAcctID)
	for _, g := range [][]string{
		{"user:" + acmeOwnerID, "role:owner", domAcme},
		{"user:" + acmeAdminID, "role:admin", domAcme},
		{"user:" + acmeMemberID, "role:member", domAcme},
		{"user:" + acmeViewerID, "role:viewer", domAcme},
		{"user:" + acmeApprID, "role:approver", domAcme},
		{"user:" + globexOwnID, "role:owner", domGlobex},
	} {
		if _, err := enf.Synced().AddGroupingPolicy(g[0], g[1], g[2]); err != nil {
			t.Fatalf("AddGroupingPolicy(%v): %v", g, err)
		}
	}

	h, err := inferencetiersapi.New(inferencetiersapi.Config{
		Store:    st,
		DB:       db,
		Enforcer: enf,
		Clock:    clk,
	})
	if err != nil {
		t.Fatalf("inferencetiersapi.New: %v", err)
	}
	return h, st, enf
}

func withPrincipal(req *http.Request, acctID, userID string) *http.Request {
	ctx := ports.WithAccount(req.Context(), acctID)
	ctx = authzenforcer.WithPrincipal(ctx, authzenforcer.Principal{
		Subject:   "user:" + userID,
		AccountID: acctID,
		UserID:    userID,
	})
	return req.WithContext(ctx)
}

func TestAC3_TeamOrgInferencePolicyAndBYOK(t *testing.T) {
	h, _, _ := newHandlerHarness(t)

	// 1. Standalone personal account (globex) is rejected with 403 team_inference_org_required.
	reqPers := withPrincipal(httptest.NewRequest(http.MethodGet, "/api/v1/team/inference", nil), globexAcctID, globexOwnID)
	recPers := httptest.NewRecorder()
	h.GetTeamInferenceConfig(recPers, reqPers)
	if recPers.Code != http.StatusForbidden || !strings.Contains(recPers.Body.String(), inferencetiersapi.CodeTeamInferenceOrgRequired) {
		t.Fatalf("personal account GET /team/inference status=%d body=%s", recPers.Code, recPers.Body.String())
	}

	// 2. Org Admin creates a Team BYOK OpenAI key (write-only; never echoed back).
	const teamSecret = "sk-proj-acme-team-secret-123456"
	bodyKey, _ := json.Marshal(map[string]any{
		"provider": "openai",
		"label":    "Acme Engineering OpenAI",
		"api_key":  teamSecret,
	})
	reqKey := withPrincipal(httptest.NewRequest(http.MethodPost, "/api/v1/team/inference/byok-keys", bytes.NewReader(bodyKey)), acmeAcctID, acmeAdminID)
	recKey := httptest.NewRecorder()
	h.CreateTeamByokKey(recKey, reqKey, gen.CreateTeamByokKeyParams{})
	if recKey.Code != http.StatusCreated {
		t.Fatalf("CreateTeamByokKey status=%d body=%s", recKey.Code, recKey.Body.String())
	}
	if strings.Contains(recKey.Body.String(), teamSecret) {
		t.Fatalf("plaintext Team BYOK api_key leaked in HTTP response")
	}
	var createdKey gen.TeamByokKey
	if err := json.Unmarshal(recKey.Body.Bytes(), &createdKey); err != nil {
		t.Fatalf("unmarshal TeamByokKey: %v", err)
	}
	if createdKey.RoutingPlane != gen.DirectProvider || createdKey.ProviderDisplayName != "OpenAI" {
		t.Fatalf("unexpected TeamByokKey metadata: %+v", createdKey)
	}

	// 3. Org Admin configures Team/Org Token + enables specific models only (leaving gpt-5 disabled).
	bodyPol, _ := json.Marshal(map[string]any{
		"team_token_enabled":    true,
		"monthly_budget_micros": 250_000_000,
		"team_byok_enabled":     true,
		"enabled_models":        []string{"hugo/fast", "claude-sonnet-4-6", "team_byok:openai/gpt-4.1-mini"},
	})
	reqPol := withPrincipal(httptest.NewRequest(http.MethodPut, "/api/v1/team/inference", bytes.NewReader(bodyPol)), acmeAcctID, acmeAdminID)
	recPol := httptest.NewRecorder()
	h.PutTeamInferenceConfig(recPol, reqPol, gen.PutTeamInferenceConfigParams{})
	if recPol.Code != http.StatusOK {
		t.Fatalf("PutTeamInferenceConfig status=%d body=%s", recPol.Code, recPol.Body.String())
	}
	var cfg gen.TeamInferenceConfig
	if err := json.Unmarshal(recPol.Body.Bytes(), &cfg); err != nil {
		t.Fatalf("unmarshal TeamInferenceConfig: %v", err)
	}
	if cfg.AccountName != "Acme Corp" || !cfg.TeamTokenAvailable || len(cfg.ByokKeys) != 1 {
		t.Fatalf("unexpected TeamInferenceConfig: %+v", cfg)
	}

	// 4. Org Member sees ONLY Org Admin enabled models in /me/available-models (not gpt-5!).
	reqAvail := withPrincipal(httptest.NewRequest(http.MethodGet, "/api/v1/me/available-models", nil), acmeAcctID, acmeMemberID)
	recAvail := httptest.NewRecorder()
	h.ListMyAvailableModels(recAvail, reqAvail)
	if recAvail.Code != http.StatusOK {
		t.Fatalf("ListMyAvailableModels status=%d body=%s", recAvail.Code, recAvail.Body.String())
	}
	var avail gen.AvailableModelsResponse
	if err := json.Unmarshal(recAvail.Body.Bytes(), &avail); err != nil {
		t.Fatalf("unmarshal AvailableModelsResponse: %v", err)
	}
	if avail.AccountName != "Acme Corp" || !avail.TeamTokenAvailable || !avail.TeamByokAvailable {
		t.Fatalf("unexpected AvailableModelsResponse header: %+v", avail)
	}
	foundTeamByok := false
	for _, m := range avail.TeamOrg {
		if m.ModelRef == "gpt-5" {
			t.Fatalf("Org Admin disabled model gpt-5 leaked into team_org available models")
		}
		if m.ModelRef == "team_byok:openai/gpt-4.1-mini" && m.RoutingPlane == gen.DirectProvider {
			foundTeamByok = true
		}
	}
	if !foundTeamByok {
		t.Fatalf("expected Org Admin enabled team_byok:openai/gpt-4.1-mini in team_org: %+v", avail.TeamOrg)
	}

	// 5. Rotate & revoke Team BYOK key.
	rotBody, _ := json.Marshal(map[string]any{"api_key": "sk-proj-acme-team-secret-rotated"})
	reqRot := withPrincipal(httptest.NewRequest(http.MethodPost, "/api/v1/team/inference/byok-keys/"+createdKey.Id+"/rotate", bytes.NewReader(rotBody)), acmeAcctID, acmeOwnerID)
	recRot := httptest.NewRecorder()
	h.RotateTeamByokKey(recRot, reqRot, createdKey.Id, gen.RotateTeamByokKeyParams{})
	if recRot.Code != http.StatusOK || strings.Contains(recRot.Body.String(), "sk-proj-acme-team-secret-rotated") {
		t.Fatalf("RotateTeamByokKey status=%d body=%s", recRot.Code, recRot.Body.String())
	}

	reqRev := withPrincipal(httptest.NewRequest(http.MethodDelete, "/api/v1/team/inference/byok-keys/"+createdKey.Id, nil), acmeAcctID, acmeOwnerID)
	recRev := httptest.NewRecorder()
	h.RevokeTeamByokKey(recRev, reqRev, createdKey.Id, gen.RevokeTeamByokKeyParams{})
	if recRev.Code != http.StatusOK {
		t.Fatalf("RevokeTeamByokKey status=%d body=%s", recRev.Code, recRev.Body.String())
	}
}

func TestAC4_PersonalBYOKKeysModelsAndCrossUserIsolation(t *testing.T) {
	h, _, _ := newHandlerHarness(t)

	// 1. member@acme creates a Personal BYOK Anthropic key and personal model.
	const personalSecret = "sk-ant-member-personal-secret-999"
	kBody, _ := json.Marshal(map[string]any{
		"provider": "anthropic",
		"label":    "My Personal Anthropic",
		"api_key":  personalSecret,
	})
	reqK := withPrincipal(httptest.NewRequest(http.MethodPost, "/api/v1/me/byok/keys", bytes.NewReader(kBody)), acmeAcctID, acmeMemberID)
	recK := httptest.NewRecorder()
	h.CreateMyByokKey(recK, reqK, gen.CreateMyByokKeyParams{})
	if recK.Code != http.StatusCreated || strings.Contains(recK.Body.String(), personalSecret) {
		t.Fatalf("CreateMyByokKey status=%d body=%s", recK.Code, recK.Body.String())
	}
	var myKey gen.UserByokKey
	_ = json.Unmarshal(recK.Body.Bytes(), &myKey)

	mBody, _ := json.Marshal(map[string]any{
		"key_id":          myKey.Id,
		"model_id":        "claude-sonnet-4-6",
		"display_name":    "My Personal Claude",
		"supports_tools":  true,
		"supports_vision": true,
		"context_window":  200000,
	})
	reqM := withPrincipal(httptest.NewRequest(http.MethodPost, "/api/v1/me/byok/models", bytes.NewReader(mBody)), acmeAcctID, acmeMemberID)
	recM := httptest.NewRecorder()
	h.CreateMyByokModel(recM, reqM, gen.CreateMyByokModelParams{})
	if recM.Code != http.StatusCreated {
		t.Fatalf("CreateMyByokModel status=%d body=%s", recM.Code, recM.Body.String())
	}
	var myModel gen.UserByokModel
	_ = json.Unmarshal(recM.Body.Bytes(), &myModel)
	if myModel.ModelRef != "personal_byok:anthropic/claude-sonnet-4-6" || myModel.RoutingPlane != gen.DirectProvider {
		t.Fatalf("unexpected UserByokModel: %+v", myModel)
	}

	// 2. member@acme sees the personal model in /me/available-models under personal_byok; owner@acme does NOT!
	reqAvailM := withPrincipal(httptest.NewRequest(http.MethodGet, "/api/v1/me/available-models", nil), acmeAcctID, acmeMemberID)
	recAvailM := httptest.NewRecorder()
	h.ListMyAvailableModels(recAvailM, reqAvailM)
	var availM gen.AvailableModelsResponse
	_ = json.Unmarshal(recAvailM.Body.Bytes(), &availM)
	if len(availM.PersonalByok) != 1 || availM.PersonalByok[0].DisplayName != "My Personal Claude" {
		t.Fatalf("member@acme personal_byok=%+v want 1 entry", availM.PersonalByok)
	}

	reqAvailO := withPrincipal(httptest.NewRequest(http.MethodGet, "/api/v1/me/available-models", nil), acmeAcctID, acmeOwnerID)
	recAvailO := httptest.NewRecorder()
	h.ListMyAvailableModels(recAvailO, reqAvailO)
	var availO gen.AvailableModelsResponse
	_ = json.Unmarshal(recAvailO.Body.Bytes(), &availO)
	if len(availO.PersonalByok) != 0 {
		t.Fatalf("owner@acme must NOT see member@acme personal models, got %+v", availO.PersonalByok)
	}

	// 3. owner@acme cannot rotate/revoke/update/delete member@acme's personal key or model -> 404.
	reqOtherDel := withPrincipal(httptest.NewRequest(http.MethodDelete, "/api/v1/me/byok/models/"+myModel.Id, nil), acmeAcctID, acmeOwnerID)
	recOtherDel := httptest.NewRecorder()
	h.DeleteMyByokModel(recOtherDel, reqOtherDel, myModel.Id)
	if recOtherDel.Code != http.StatusNotFound {
		t.Fatalf("cross-user DeleteMyByokModel status=%d want 404", recOtherDel.Code)
	}

	reqOtherRev := withPrincipal(httptest.NewRequest(http.MethodDelete, "/api/v1/me/byok/keys/"+myKey.Id, nil), acmeAcctID, acmeOwnerID)
	recOtherRev := httptest.NewRecorder()
	h.RevokeMyByokKey(recOtherRev, reqOtherRev, myKey.Id, gen.RevokeMyByokKeyParams{})
	if recOtherRev.Code != http.StatusNotFound {
		t.Fatalf("cross-user RevokeMyByokKey status=%d want 404", recOtherRev.Code)
	}

	// 4. Standalone personal account (globex) can use personal BYOK with empty team_org tier.
	reqGlobexAvail := withPrincipal(httptest.NewRequest(http.MethodGet, "/api/v1/me/available-models", nil), globexAcctID, globexOwnID)
	recGlobexAvail := httptest.NewRecorder()
	h.ListMyAvailableModels(recGlobexAvail, reqGlobexAvail)
	var availG gen.AvailableModelsResponse
	_ = json.Unmarshal(recGlobexAvail.Body.Bytes(), &availG)
	if availG.AccountKind != gen.AvailableModelsResponseAccountKindPersonal || len(availG.TeamOrg) != 0 || availG.TeamTokenAvailable {
		t.Fatalf("personal account must have empty team_org tier: %+v", availG)
	}
}

func TestAC5_CasbinAllowDenyMatrix(t *testing.T) {
	h, _, _ := newHandlerHarness(t)

	// team_inference:read -> owner/admin/member/viewer ALLOW, approver DENY (403)
	for _, tc := range []struct {
		name   string
		userID string
		want   int
	}{
		{"owner_read_team", acmeOwnerID, http.StatusOK},
		{"admin_read_team", acmeAdminID, http.StatusOK},
		{"member_read_team", acmeMemberID, http.StatusOK},
		{"viewer_read_team", acmeViewerID, http.StatusOK},
		{"approver_deny_read_team", acmeApprID, http.StatusForbidden},
	} {
		t.Run(tc.name, func(t *testing.T) {
			req := withPrincipal(httptest.NewRequest(http.MethodGet, "/api/v1/team/inference", nil), acmeAcctID, tc.userID)
			rec := httptest.NewRecorder()
			h.GetTeamInferenceConfig(rec, req)
			if rec.Code != tc.want {
				t.Fatalf("%s: status=%d want %d; body=%s", tc.name, rec.Code, tc.want, rec.Body.String())
			}
		})
	}

	// team_inference:admin -> owner/admin ALLOW, member/viewer/approver DENY (403)
	polBody, _ := json.Marshal(map[string]any{
		"team_token_enabled":    true,
		"monthly_budget_micros": 100_000_000,
		"team_byok_enabled":     true,
		"enabled_models":        []string{"hugo/fast"},
	})
	for _, tc := range []struct {
		name   string
		userID string
		want   int
	}{
		{"owner_admin_team", acmeOwnerID, http.StatusOK},
		{"admin_admin_team", acmeAdminID, http.StatusOK},
		{"member_deny_admin_team", acmeMemberID, http.StatusForbidden},
		{"viewer_deny_admin_team", acmeViewerID, http.StatusForbidden},
		{"approver_deny_admin_team", acmeApprID, http.StatusForbidden},
	} {
		t.Run(tc.name, func(t *testing.T) {
			req := withPrincipal(httptest.NewRequest(http.MethodPut, "/api/v1/team/inference", bytes.NewReader(polBody)), acmeAcctID, tc.userID)
			rec := httptest.NewRecorder()
			h.PutTeamInferenceConfig(rec, req, gen.PutTeamInferenceConfigParams{})
			if rec.Code != tc.want {
				t.Fatalf("%s: status=%d want %d; body=%s", tc.name, rec.Code, tc.want, rec.Body.String())
			}
		})
	}

	// user_byok:read & user_byok:write -> all 5 roles ALLOW; unauthenticated -> 401
	for _, uid := range []string{acmeOwnerID, acmeAdminID, acmeMemberID, acmeViewerID, acmeApprID} {
		req := withPrincipal(httptest.NewRequest(http.MethodGet, "/api/v1/me/byok/keys", nil), acmeAcctID, uid)
		rec := httptest.NewRecorder()
		h.ListMyByokKeys(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("user_byok:read user=%s status=%d want 200", uid, rec.Code)
		}
	}
	reqUnauth := httptest.NewRequest(http.MethodGet, "/api/v1/me/byok/keys", nil)
	recUnauth := httptest.NewRecorder()
	h.ListMyByokKeys(recUnauth, reqUnauth)
	if recUnauth.Code != http.StatusUnauthorized {
		t.Fatalf("unauthenticated status=%d want 401", recUnauth.Code)
	}
}

func TestBugbotR2_EmptyAllowlistDeniesAllAndCloudPrefixCanonical(t *testing.T) {
	h, _, _ := newHandlerHarness(t)

	// 1. Save an explicit policy with empty enabled_models -> denies all HuGo Inference models
	//    in BOTH GET /api/v1/team/inference and GET /api/v1/me/available-models.
	emptyPolBody, _ := json.Marshal(map[string]any{
		"team_token_enabled":    true,
		"team_byok_enabled":     true,
		"monthly_budget_micros": 10_000_000,
		"enabled_models":        []string{},
	})
	reqPut := withPrincipal(httptest.NewRequest(http.MethodPut, "/api/v1/team/inference", bytes.NewReader(emptyPolBody)), acmeAcctID, acmeOwnerID)
	recPut := httptest.NewRecorder()
	h.PutTeamInferenceConfig(recPut, reqPut, gen.PutTeamInferenceConfigParams{})
	if recPut.Code != http.StatusOK {
		t.Fatalf("PutTeamInferenceConfig empty allowlist status=%d body=%s", recPut.Code, recPut.Body.String())
	}
	var cfg gen.TeamInferenceConfig
	_ = json.Unmarshal(recPut.Body.Bytes(), &cfg)
	for _, m := range cfg.AvailableCatalogModels {
		if m.Enabled {
			t.Fatalf("empty saved allowlist must NOT mark %q enabled", m.ModelRef)
		}
	}

	reqAvail := withPrincipal(httptest.NewRequest(http.MethodGet, "/api/v1/me/available-models", nil), acmeAcctID, acmeMemberID)
	recAvail := httptest.NewRecorder()
	h.ListMyAvailableModels(recAvail, reqAvail)
	var avail gen.AvailableModelsResponse
	_ = json.Unmarshal(recAvail.Body.Bytes(), &avail)
	if len(avail.HugoInference) != 0 || len(avail.TeamOrg) != 0 {
		t.Fatalf("empty saved allowlist must advertise 0 HuGo/Team models, got hugo=%d team=%d", len(avail.HugoInference), len(avail.TeamOrg))
	}

	// 2. Re-enable hugo/fast and verify canonical cloud: prefix on available-models.
	allowPolBody, _ := json.Marshal(map[string]any{
		"team_token_enabled":    true,
		"team_byok_enabled":     true,
		"monthly_budget_micros": 10_000_000,
		"enabled_models":        []string{"hugo/fast", "org_byok:openai/gpt-4.1-mini"},
	})
	reqPut2 := withPrincipal(httptest.NewRequest(http.MethodPut, "/api/v1/team/inference", bytes.NewReader(allowPolBody)), acmeAcctID, acmeOwnerID)
	recPut2 := httptest.NewRecorder()
	h.PutTeamInferenceConfig(recPut2, reqPut2, gen.PutTeamInferenceConfigParams{})
	if recPut2.Code != http.StatusOK {
		t.Fatalf("PutTeamInferenceConfig re-enable status=%d body=%s", recPut2.Code, recPut2.Body.String())
	}

	reqAvail2 := withPrincipal(httptest.NewRequest(http.MethodGet, "/api/v1/me/available-models", nil), acmeAcctID, acmeMemberID)
	recAvail2 := httptest.NewRecorder()
	h.ListMyAvailableModels(recAvail2, reqAvail2)
	var avail2 gen.AvailableModelsResponse
	_ = json.Unmarshal(recAvail2.Body.Bytes(), &avail2)
	if len(avail2.HugoInference) == 0 || avail2.HugoInference[0].ModelRef != "cloud:hugo/fast" {
		t.Fatalf("expected canonical cloud:hugo/fast in available-models, got %+v", avail2.HugoInference)
	}

	// 3. Bugbot R3 regression: disabling team_byok_enabled preserves Team BYOK enabled_models flags in config response.
	disableTeamByokBody, _ := json.Marshal(map[string]any{
		"team_token_enabled":    true,
		"team_byok_enabled":     false,
		"monthly_budget_micros": 10_000_000,
		"enabled_models":        []string{"hugo/fast", "team_byok:openai/gpt-4.1-mini"},
	})
	reqPut3 := withPrincipal(httptest.NewRequest(http.MethodPut, "/api/v1/team/inference", bytes.NewReader(disableTeamByokBody)), acmeAcctID, acmeOwnerID)
	recPut3 := httptest.NewRecorder()
	h.PutTeamInferenceConfig(recPut3, reqPut3, gen.PutTeamInferenceConfigParams{})
	if recPut3.Code != http.StatusOK {
		t.Fatalf("PutTeamInferenceConfig disable team_byok status=%d body=%s", recPut3.Code, recPut3.Body.String())
	}
	var cfg3 gen.TeamInferenceConfig
	_ = json.Unmarshal(recPut3.Body.Bytes(), &cfg3)
	foundTeamByokEnabled := false
	for _, m := range cfg3.AvailableCatalogModels {
		if m.ModelRef == "team_byok:openai/gpt-4.1-mini" && m.Enabled {
			foundTeamByokEnabled = true
		}
	}
	if !foundTeamByokEnabled {
		t.Fatalf("disabling team_byok_enabled must preserve allowlist Enabled=true on team_byok:openai/gpt-4.1-mini")
	}

	// 4. Bugbot R3 regression: CreateMyByokModel rejects non-positive context_window with 422.
	keyBody, _ := json.Marshal(map[string]any{
		"provider": "openai",
		"label":    "Personal Validation Key",
		"api_key":  "sk-personal-validate-0001",
	})
	reqKey := withPrincipal(httptest.NewRequest(http.MethodPost, "/api/v1/me/byok/keys", bytes.NewReader(keyBody)), acmeAcctID, acmeMemberID)
	recKey := httptest.NewRecorder()
	h.CreateMyByokKey(recKey, reqKey, gen.CreateMyByokKeyParams{})
	if recKey.Code != http.StatusCreated {
		t.Fatalf("CreateMyByokKey status=%d body=%s", recKey.Code, recKey.Body.String())
	}
	var createdKey gen.UserByokKey
	_ = json.Unmarshal(recKey.Body.Bytes(), &createdKey)

	badCtxBody, _ := json.Marshal(map[string]any{
		"key_id":         createdKey.Id,
		"model_id":       "gpt-4.1-mini",
		"display_name":   "Bad Context Window",
		"context_window": -10,
	})
	reqBad := withPrincipal(httptest.NewRequest(http.MethodPost, "/api/v1/me/byok/models", bytes.NewReader(badCtxBody)), acmeAcctID, acmeMemberID)
	recBad := httptest.NewRecorder()
	h.CreateMyByokModel(recBad, reqBad, gen.CreateMyByokModelParams{})
	if recBad.Code != http.StatusUnprocessableEntity {
		t.Fatalf("negative context_window status=%d want 422; body=%s", recBad.Code, recBad.Body.String())
	}
}
