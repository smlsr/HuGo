package provideradmin_test

import (
	"encoding/json"
	"net/http"
	"testing"

	"github.com/hugo-ai/hugo/api/gen"
)

func strPtrCR035(s string) *string { return &s }

// TestCR035_AC5_SingleActiveIDPPerOrgConflictAndAtomicActivate proves CR-035 AC-5:
//   - Only one OIDC IdP may be active (`enabled: true`) per organization at any time.
//   - Creating or enabling a second IdP while another is active returns `409 Conflict`
//     with error code `single_active_idp_conflict` unless `switch_active: true` is passed.
//   - `POST /api/v1/oidc-providers/{providerId}/activate` atomically deactivates all sibling
//     providers in the org, activates the target provider, and returns `deactivated_ids`.
//   - Casbin allows owner/admin (`sso:admin`), denies member (`403`), and isolates tenants (`404`).
func TestCR035_AC5_SingleActiveIDPPerOrgConflictAndAtomicActivate(t *testing.T) {
	fakeIssuer, _ := startFakeIDPServer(t)
	fx := setupCloudFixture(t, nil, 0)

	ownerTok := mintToken(t, "owner@acme.test", "acme")
	memberTok := mintToken(t, "member@acme.test", "acme")
	globexTok := mintToken(t, "owner@globex.test", "globex")

	enabledTrue := true
	enabledFalse := false
	switchTrue := true
	redir := []string{"https://hugo.localtest.me/api/v1/auth/sso/callback"}

	// 1. Create active IdP #1 ("okta-acme").
	rec := doReq(t, fx.app.Router, http.MethodPost, "/api/v1/oidc-providers", ownerTok, gen.OidcProviderCreateRequest{
		Idp:          strPtrCR035("okta-acme"),
		Issuer:       strPtrCR035(fakeIssuer),
		ClientId:     strPtrCR035("hugo-okta-client"),
		RedirectUris: &redir,
		Enabled:      &enabledTrue,
	}, nil)
	if rec.Code != http.StatusCreated && rec.Code != http.StatusOK {
		t.Fatalf("create okta-acme = %d, want 200/201 (body=%s)", rec.Code, rec.Body.String())
	}
	var idpA gen.OidcProvider
	if err := json.Unmarshal(rec.Body.Bytes(), &idpA); err != nil {
		t.Fatalf("decode idpA: %v", err)
	}
	if idpA.Enabled == nil || !*idpA.Enabled || idpA.Id == nil {
		t.Fatalf("expected idpA.enabled = true and non-nil id: %+v", idpA)
	}

	// 2. Creating a second active IdP ("google-acme") without switch_active returns 409 single_active_idp_conflict.
	rec = doReq(t, fx.app.Router, http.MethodPost, "/api/v1/oidc-providers", ownerTok, gen.OidcProviderCreateRequest{
		Idp:          strPtrCR035("google-acme"),
		Issuer:       strPtrCR035(fakeIssuer),
		ClientId:     strPtrCR035("hugo-google-client"),
		RedirectUris: &redir,
		Enabled:      &enabledTrue,
	}, nil)
	if rec.Code != http.StatusConflict {
		t.Fatalf("create second active IdP = %d, want 409 (body=%s)", rec.Code, rec.Body.String())
	}
	var errBody map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &errBody); err != nil {
		t.Fatalf("decode 409 body: %v", err)
	}
	codeStr, _ := errBody["code"].(string)
	if errObj, _ := errBody["error"].(map[string]any); errObj != nil && codeStr == "" {
		codeStr, _ = errObj["code"].(string)
	}
	if codeStr != "single_active_idp_conflict" {
		t.Fatalf("expected error code single_active_idp_conflict, got %s", rec.Body.String())
	}

	// 3. Create IdP #2 disabled -> 200/201.
	rec = doReq(t, fx.app.Router, http.MethodPost, "/api/v1/oidc-providers", ownerTok, gen.OidcProviderCreateRequest{
		Idp:          strPtrCR035("google-acme"),
		Issuer:       strPtrCR035(fakeIssuer),
		ClientId:     strPtrCR035("hugo-google-client"),
		RedirectUris: &redir,
		Enabled:      &enabledFalse,
	}, nil)
	if rec.Code != http.StatusCreated && rec.Code != http.StatusOK {
		t.Fatalf("create disabled google-acme = %d, want 200/201 (body=%s)", rec.Code, rec.Body.String())
	}
	var idpB gen.OidcProvider
	if err := json.Unmarshal(rec.Body.Bytes(), &idpB); err != nil {
		t.Fatalf("decode idpB: %v", err)
	}
	if idpB.Enabled != nil && *idpB.Enabled {
		t.Fatalf("expected idpB.enabled = false")
	}
	if idpB.Id == nil {
		t.Fatalf("expected non-nil idpB.Id")
	}

	// 4. Casbin deny: member cannot activate (403); globex cross-tenant gets 404.
	rec = doReq(t, fx.app.Router, http.MethodPost, "/api/v1/oidc-providers/"+*idpB.Id+"/activate", memberTok, nil, nil)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("member POST activate = %d, want 403", rec.Code)
	}
	rec = doReq(t, fx.app.Router, http.MethodPost, "/api/v1/oidc-providers/"+*idpB.Id+"/activate", globexTok, nil, nil)
	if rec.Code != http.StatusNotFound {
		t.Fatalf("globex POST activate acme IdP = %d, want 404", rec.Code)
	}

	// 5. Atomic one-click activate on idpB -> 200 with deactivated_ids=[*idpA.Id].
	rec = doReq(t, fx.app.Router, http.MethodPost, "/api/v1/oidc-providers/"+*idpB.Id+"/activate", ownerTok, nil, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("owner POST activate idpB = %d, want 200 (body=%s)", rec.Code, rec.Body.String())
	}
	var actResp gen.OidcProviderActivationResult
	if err := json.Unmarshal(rec.Body.Bytes(), &actResp); err != nil {
		t.Fatalf("decode activate resp: %v", err)
	}
	if actResp.Provider.Enabled == nil || !*actResp.Provider.Enabled || actResp.Provider.Id == nil || *actResp.Provider.Id != *idpB.Id {
		t.Fatalf("unexpected activated provider: %+v", actResp.Provider)
	}
	if len(actResp.DeactivatedIds) != 1 || actResp.DeactivatedIds[0] != *idpA.Id {
		t.Fatalf("deactivated_ids = %v, want [%s]", actResp.DeactivatedIds, *idpA.Id)
	}

	// Verify list shows exactly ONE active IdP (idpB) and idpA disabled.
	rec = doReq(t, fx.app.Router, http.MethodGet, "/api/v1/oidc-providers", ownerTok, nil, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("list providers = %d, want 200", rec.Code)
	}
	var listResp struct {
		Items []gen.OidcProvider `json:"items"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &listResp); err != nil {
		t.Fatalf("decode list: %v", err)
	}
	activeCount := 0
	for _, p := range listResp.Items {
		if p.Enabled != nil && *p.Enabled {
			activeCount++
			if p.Id == nil || *p.Id != *idpB.Id {
				t.Fatalf("expected active provider %s, got %v", *idpB.Id, p.Id)
			}
		}
	}
	if activeCount != 1 {
		t.Fatalf("active provider count = %d, want 1", activeCount)
	}

	// 6. Switch back via PATCH with switch_active: true.
	rec = doReq(t, fx.app.Router, http.MethodPatch, "/api/v1/oidc-providers/"+*idpA.Id, ownerTok, gen.OidcProviderUpdateRequest{
		Enabled:      &enabledTrue,
		SwitchActive: &switchTrue,
	}, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("PATCH switch_active on idpA = %d, want 200 (body=%s)", rec.Code, rec.Body.String())
	}
	var switched gen.OidcProvider
	if err := json.Unmarshal(rec.Body.Bytes(), &switched); err != nil {
		t.Fatalf("decode switched: %v", err)
	}
	if switched.Enabled == nil || !*switched.Enabled {
		t.Fatalf("expected idpA re-enabled via switch_active: true")
	}
}
