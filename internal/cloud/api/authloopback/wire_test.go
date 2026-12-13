package authloopback

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/hugo-ai/hugo/api/gen"
	"github.com/hugo-ai/hugo/cmd/hugo/dev"
	"github.com/hugo-ai/hugo/internal/auth/apikeys"
	"github.com/hugo-ai/hugo/internal/auth/loopback"
	"github.com/hugo-ai/hugo/internal/authz/enforcer"
	authzload "github.com/hugo-ai/hugo/internal/authz/load"
	"github.com/hugo-ai/hugo/internal/cloud/app"
	corestore "github.com/hugo-ai/hugo/internal/store/core"
	"github.com/hugo-ai/hugo/internal/store/migrate"
	"github.com/hugo-ai/hugo/pkg/ports"
)

const testWireSigningKeyHex = "0102030405060708090a0b0c0d0e0f101112131415161718191a1b1c1d1e1f20"

type mapSecretStore map[string]string

func (m mapSecretStore) Get(_ context.Context, ref string) (string, error) {
	if v, ok := m[ref]; ok {
		return v, nil
	}
	return "", ports.ErrNotFound
}

func (m mapSecretStore) Put(_ context.Context, ref, value string) error {
	m[ref] = value
	return nil
}

func (m mapSecretStore) Delete(_ context.Context, ref string) error {
	delete(m, ref)
	return nil
}

func TestExtractCompleteHandoffID(t *testing.T) {
	cases := []struct {
		method string
		path   string
		wantID string
		wantOK bool
	}{
		{http.MethodPost, "/api/v1/auth/app/handoffs/01J00000000000000000000001/complete", "01J00000000000000000000001", true},
		{http.MethodGet, "/api/v1/auth/app/handoffs/01J00000000000000000000001/complete", "", false},
		{http.MethodPost, "/api/v1/auth/app/handoffs/complete", "", false},
		{http.MethodPost, "/api/v1/auth/app/handoffs//complete", "", false},
		{http.MethodPost, "/api/v1/auth/app/handoffs/a/b/complete", "", false},
		{http.MethodPost, "/api/v1/auth/app/handoffs/01J00000000000000000000001/complete/", "", false},
		{http.MethodPost, "/api/v1/auth/app/handoffs", "", false},
		{http.MethodPost, "/api/v1/auth/app/handoffs/exchange", "", false},
	}
	for _, tc := range cases {
		req := httptest.NewRequest(tc.method, tc.path, nil)
		gotID, gotOK := extractCompleteHandoffID(req)
		if gotOK != tc.wantOK || gotID != tc.wantID {
			t.Errorf("extractCompleteHandoffID(%s %s) = (%q, %v), want (%q, %v)",
				tc.method, tc.path, gotID, gotOK, tc.wantID, tc.wantOK)
		}
	}
}

// TestAC_WireApp_OverrideAccountBypassesHomeDomainPrecheck verifies that on a
// fully wired `hugo-cloud` RoleAPI App (`authzload.WireApp` +
// `enforcer.WireApp` + `authloopback.WireApp`), a multi-account caller whose
// home session domain (`acctA`) lacks `self:write` still succeeds (200) when
// overriding `body.account_id` to `acctB` where they hold `self:write`, and
// receives 404 + `cross_tenant` audit on foreign `acctC` (rather than an early
// 403 from `enforcer.Middleware` against `acctA`).
func TestAC_WireApp_OverrideAccountBypassesHomeDomainPrecheck(t *testing.T) {
	ctx := context.Background()
	const (
		acctA  = "01J00000000000000000000101"
		acctB  = "01J00000000000000000000102"
		acctC  = "01J00000000000000000000103"
		userID = "01J00000000000000000000111"
	)

	dbPath := filepath.Join(t.TempDir(), "wire_override_test.db")
	runner, err := migrate.OpenBot(ctx, dbPath)
	if err != nil {
		t.Fatalf("migrate.OpenBot: %v", err)
	}
	if _, err := runner.Up(ctx); err != nil {
		_ = runner.Close()
		t.Fatalf("migrate.OpenBot Up: %v", err)
	}
	_ = runner.Close()

	store, err := corestore.Open(ctx, corestore.Config{
		Dialect: corestore.DialectSQLite,
		DSN:     dbPath,
	})
	if err != nil {
		t.Fatalf("corestore.Open: %v", err)
	}
	t.Cleanup(func() { _ = store.Close() })
	if err := store.Migrate(ctx); err != nil {
		t.Fatalf("corestore.Migrate: %v", err)
	}

	now := time.Now().UTC().Truncate(time.Microsecond)
	for _, acct := range []corestore.Account{
		{ID: acctA, Name: "Home Viewer Org", Slug: "home-org", PlanID: "pro", CreatedAt: now},
		{ID: acctB, Name: "Target Member Org", Slug: "target-org", PlanID: "pro", CreatedAt: now},
		{ID: acctC, Name: "Foreign Org", Slug: "foreign-org", PlanID: "pro", CreatedAt: now},
	} {
		if err := store.Accounts().Put(ctx, acct); err != nil {
			t.Fatalf("seed account %s: %v", acct.Slug, err)
		}
	}

	dn := "Multi Workspace User"
	if err := store.Users().Put(ctx, corestore.User{
		ID:          userID,
		Email:       "multi@acme.test",
		DisplayName: &dn,
		AuthType:    "sso",
		Status:      "active",
		CreatedAt:   now,
	}); err != nil {
		t.Fatalf("seed user: %v", err)
	}

	for _, m := range []corestore.Membership{
		{ID: "01J00000000000000000000201", AccountID: acctA, UserID: userID, CreatedAt: now},
		{ID: "01J00000000000000000000202", AccountID: acctB, UserID: userID, CreatedAt: now},
	} {
		if err := store.Memberships().Put(ports.WithAccount(ctx, m.AccountID), m); err != nil {
			t.Fatalf("seed membership %s: %v", m.AccountID, err)
		}
	}

	if _, err := authzload.NewLoader(store, nil).LoadDefault(ctx); err != nil {
		t.Fatalf("LoadDefault: %v", err)
	}

	// Boot real hugo-cloud API App with enforcer.WireApp + authloopback.WireApp.
	cloudApp, err := app.New(ctx, app.Config{
		Role:    app.RoleAPI,
		Env:     "local",
		BaseURL: "https://hugo.localtest.me",
	},
		app.WithSecrets(mapSecretStore{"env:SESSION_SIGNING_KEY": testWireSigningKeyHex}),
		app.WithRegistrations(
			func(a *app.App) {
				a.Repos.Register("core.store", store)
			},
			authzload.WireApp,
			enforcer.WireApp,
			WireApp,
		),
	)
	if err != nil {
		t.Fatalf("app.New: %v", err)
	}
	t.Cleanup(func() { _ = cloudApp.Close(context.Background()) })

	enf, ok := cloudApp.Enforcer.(*enforcer.Enforcer)
	if !ok || enf == nil {
		t.Fatalf("expected concrete *enforcer.Enforcer on cloudApp")
	}
	sub := enforcer.SubjectForUser(userID)
	// Grant viewer in acctA with explicit deny on self:write (no self:write in home domain),
	// and grant owner in acctB (has self:write in target domain).
	if _, err := enf.AddGroupingPolicy(ctx, sub, "role:viewer", enforcer.DomainForAccount(acctA)); err != nil {
		t.Fatalf("AddGroupingPolicy acctA: %v", err)
	}
	if _, err := enf.AddPolicy(ctx, sub, enforcer.DomainForAccount(acctA), AuthzObj, AuthzActWrite, "deny"); err != nil {
		t.Fatalf("AddPolicy deny acctA: %v", err)
	}
	if _, err := enf.AddGroupingPolicy(ctx, sub, "role:owner", enforcer.DomainForAccount(acctB)); err != nil {
		t.Fatalf("AddGroupingPolicy acctB: %v", err)
	}

	// Mint a real Bearer EdDSA token scoped to home account acctA.
	var tokOut, tokErr bytes.Buffer
	code := dev.RunToken(ctx,
		[]string{"--user", "multi@acme.test", "--account", "home-org", "--ttl", "5m"},
		&tokOut,
		&tokErr,
		map[string]string{
			"HUGO_ENV":            "local",
			"HUGO_BASE_URL":       "https://hugo.localtest.me",
			"SESSION_SIGNING_KEY": testWireSigningKeyHex,
		},
	)
	if code != 0 {
		t.Fatalf("dev.RunToken exit=%d stderr=%s", code, tokErr.String())
	}
	homeToken := strings.TrimSpace(tokOut.String())

	srv := httptest.NewServer(cloudApp.Router)
	defer srv.Close()

	startHandoff := func() (handoffID, verifier, state, handoffKey string) {
		t.Helper()
		v, ch, err := loopback.GeneratePKCE()
		if err != nil {
			t.Fatalf("GeneratePKCE: %v", err)
		}
		sk, err := loopback.GenerateStateKey()
		if err != nil {
			t.Fatalf("GenerateStateKey: %v", err)
		}
		hk, hkHash, err := loopback.GenerateHandoffKey()
		if err != nil {
			t.Fatalf("GenerateHandoffKey: %v", err)
		}
		cb := "http://127.0.0.1:49215/auth/callback"
		raw, _ := json.Marshal(gen.AppAuthHandoffStartRequest{
			ClientKind:          gen.AppAuthClientKindDesktop,
			CallbackMode:        gen.AppAuthCallbackModeLoopbackPost,
			CallbackUrl:         &cb,
			CodeChallenge:       ch,
			CodeChallengeMethod: gen.S256,
			State:               sk,
			HandoffKeyHash:      hkHash,
		})
		resp, err := srv.Client().Post(srv.URL+"/api/v1/auth/app/handoffs", "application/json", bytes.NewReader(raw))
		if err != nil {
			t.Fatalf("POST start: %v", err)
		}
		defer resp.Body.Close()
		if resp.StatusCode != http.StatusCreated {
			t.Fatalf("POST start status = %d, want 201", resp.StatusCode)
		}
		var out gen.AppAuthHandoffStartResponse
		if err := json.NewDecoder(resp.Body).Decode(&out); err != nil {
			t.Fatalf("decode start response: %v", err)
		}
		return out.HandoffId, v, sk, hk
	}

	doComplete := func(handoffID string, bearer string, body any, headers map[string]string) *http.Response {
		t.Helper()
		raw, _ := json.Marshal(body)
		req, err := http.NewRequest(http.MethodPost, srv.URL+"/api/v1/auth/app/handoffs/"+handoffID+"/complete", bytes.NewReader(raw))
		if err != nil {
			t.Fatalf("NewRequest: %v", err)
		}
		req.Header.Set("Content-Type", "application/json")
		if bearer != "" {
			req.Header.Set("Authorization", "Bearer "+bearer)
		}
		for k, v := range headers {
			req.Header.Set(k, v)
		}
		resp, err := srv.Client().Do(req)
		if err != nil {
			t.Fatalf("POST complete: %v", err)
		}
		return resp
	}

	// 1. Anonymous request still gets 401 invalid_credentials.
	h1, v1, sk1, hk1 := startHandoff()
	respAnon := doComplete(h1, "", map[string]any{}, nil)
	_ = respAnon.Body.Close()
	if respAnon.StatusCode != http.StatusUnauthorized {
		t.Fatalf("anonymous complete status = %d, want 401", respAnon.StatusCode)
	}

	// 2. Without override, caller lacks self:write in home domain acctA -> 403 forbidden.
	respHomeDeny := doComplete(h1, homeToken, map[string]any{}, nil)
	_ = respHomeDeny.Body.Close()
	if respHomeDeny.StatusCode != http.StatusForbidden {
		t.Fatalf("home-domain denied complete status = %d, want 403", respHomeDeny.StatusCode)
	}

	// 3. With body.account_id = acctB (where caller holds self:write), complete succeeds (200)
	//    and exchange mints a session bound to acctB!
	respOverrideOK := doComplete(h1, homeToken, map[string]any{"account_id": acctB}, nil)
	var completeOut gen.AppAuthHandoffCompleteResponse
	if err := json.NewDecoder(respOverrideOK.Body).Decode(&completeOut); err != nil {
		_ = respOverrideOK.Body.Close()
		t.Fatalf("decode complete 200: %v", err)
	}
	_ = respOverrideOK.Body.Close()
	if respOverrideOK.StatusCode != http.StatusOK {
		t.Fatalf("target-domain allowed override status = %d, want 200", respOverrideOK.StatusCode)
	}
	if completeOut.ExchangeCode == "" {
		t.Fatalf("expected non-empty exchange_code on 200 complete")
	}

	exchRaw, _ := json.Marshal(gen.AppAuthHandoffExchangeRequest{
		HandoffId:    h1,
		ExchangeCode: completeOut.ExchangeCode,
		CodeVerifier: v1,
		State:        sk1,
		HandoffKey:   hk1,
	})
	respExch, err := srv.Client().Post(srv.URL+"/api/v1/auth/app/handoffs/exchange", "application/json", bytes.NewReader(exchRaw))
	if err != nil {
		t.Fatalf("POST exchange: %v", err)
	}
	var sess gen.Session
	if err := json.NewDecoder(respExch.Body).Decode(&sess); err != nil {
		_ = respExch.Body.Close()
		t.Fatalf("decode exchange session: %v", err)
	}
	_ = respExch.Body.Close()
	if respExch.StatusCode != http.StatusOK {
		t.Fatalf("POST exchange status = %d, want 200", respExch.StatusCode)
	}
	if sess.AccountId == nil || *sess.AccountId != acctB {
		t.Fatalf("exchanged session account_id = %v, want %q", sess.AccountId, acctB)
	}

	// 4. With body.account_id = acctC (foreign tenant), caller receives 404 not_found
	//    AND a durable `cross_tenant` refusal row is written to `audit_events` for acctA.
	h2, _, _, _ := startHandoff()
	respForeign := doComplete(h2, homeToken, map[string]any{"account_id": acctC}, nil)
	_ = respForeign.Body.Close()
	if respForeign.StatusCode != http.StatusNotFound {
		t.Fatalf("foreign account_id override status = %d, want 404 (not early 403)", respForeign.StatusCode)
	}

	// 5. Cross-tenant X-Hugo-Account header still fails closed with 404 not_found.
	respHdrForeign := doComplete(h2, homeToken, map[string]any{}, map[string]string{
		enforcer.HeaderTargetAccount: acctC,
	})
	_ = respHdrForeign.Body.Close()
	if respHdrForeign.StatusCode != http.StatusNotFound {
		t.Fatalf("foreign X-Hugo-Account header status = %d, want 404", respHdrForeign.StatusCode)
	}

	var auditRows []struct {
		AccountID string `gorm:"column:account_id"`
		RuleID    string `gorm:"column:rule_id"`
		Outcome   string `gorm:"column:outcome"`
	}
	if err := store.DB().Table("audit_events").
		Where("account_id = ? AND rule_id = ?", acctA, "cross_tenant").
		Find(&auditRows).Error; err != nil {
		t.Fatalf("query audit_events: %v", err)
	}
	if len(auditRows) < 2 {
		t.Fatalf("expected >= 2 cross_tenant audit_events rows for %s, got %d (%+v)", acctA, len(auditRows), auditRows)
	}
}

// TestAC_WireApp_APIKeyEnforcesCrossTenantAndCasbin verifies that `hugo_sk_`
// API key bearer tokens hitting `POST /api/v1/auth/app/handoffs/{id}/complete`
// authenticate dynamically via `auth.apikeys.authenticator` (even when
// `apikeys.WireApp` registers after `authloopback.WireApp`) and enforce
// cross-tenant 404 + `cross_tenant` audit and Casbin `self:write` 403 +
// `forbidden` audit identically to `enforcer.Middleware`.
func TestAC_WireApp_APIKeyEnforcesCrossTenantAndCasbin(t *testing.T) {
	ctx := context.Background()
	const (
		acctA  = "01J00000000000000000000301"
		acctC  = "01J00000000000000000000302"
		userID = "01J00000000000000000000311"
	)

	dbPath := filepath.Join(t.TempDir(), "wire_apikey_test.db")
	runner, err := migrate.OpenBot(ctx, dbPath)
	if err != nil {
		t.Fatalf("migrate.OpenBot: %v", err)
	}
	if _, err := runner.Up(ctx); err != nil {
		_ = runner.Close()
		t.Fatalf("migrate.OpenBot Up: %v", err)
	}
	_ = runner.Close()

	store, err := corestore.Open(ctx, corestore.Config{
		Dialect: corestore.DialectSQLite,
		DSN:     dbPath,
	})
	if err != nil {
		t.Fatalf("corestore.Open: %v", err)
	}
	t.Cleanup(func() { _ = store.Close() })
	if err := store.Migrate(ctx); err != nil {
		t.Fatalf("corestore.Migrate: %v", err)
	}

	now := time.Now().UTC().Truncate(time.Microsecond)
	for _, acct := range []corestore.Account{
		{ID: acctA, Name: "Acme Key Org", Slug: "acme-key", PlanID: "pro", CreatedAt: now},
		{ID: acctC, Name: "Foreign Key Org", Slug: "foreign-key", PlanID: "pro", CreatedAt: now},
	} {
		if err := store.Accounts().Put(ctx, acct); err != nil {
			t.Fatalf("seed account %s: %v", acct.Slug, err)
		}
	}
	dn := "Owner Key"
	if err := store.Users().Put(ctx, corestore.User{
		ID:          userID,
		Email:       "owner-key@acme.test",
		DisplayName: &dn,
		AuthType:    "sso",
		Status:      "active",
		CreatedAt:   now,
	}); err != nil {
		t.Fatalf("seed user: %v", err)
	}
	if err := store.Memberships().Put(ports.WithAccount(ctx, acctA), corestore.Membership{
		ID: "01J00000000000000000000321", AccountID: acctA, UserID: userID, CreatedAt: now,
	}); err != nil {
		t.Fatalf("seed membership: %v", err)
	}
	if _, err := authzload.NewLoader(store, nil).LoadDefault(ctx); err != nil {
		t.Fatalf("LoadDefault: %v", err)
	}

	// Register authloopback.WireApp BEFORE apikeys.WireApp to prove dynamic
	// per-request lookup of `auth.apikeys.authenticator` works in any order.
	cloudApp, err := app.New(ctx, app.Config{
		Role:    app.RoleAPI,
		Env:     "local",
		BaseURL: "https://hugo.localtest.me",
	},
		app.WithSecrets(mapSecretStore{"env:SESSION_SIGNING_KEY": testWireSigningKeyHex}),
		app.WithRegistrations(
			func(a *app.App) {
				a.Repos.Register("core.store", store)
			},
			authzload.WireApp,
			enforcer.WireApp,
			WireApp,
			apikeys.WireApp,
		),
	)
	if err != nil {
		t.Fatalf("app.New: %v", err)
	}
	t.Cleanup(func() { _ = cloudApp.Close(context.Background()) })

	enf := cloudApp.Enforcer.(*enforcer.Enforcer)
	if _, err := enf.AddGroupingPolicy(ctx, enforcer.SubjectForUser(userID), "role:owner", enforcer.DomainForAccount(acctA)); err != nil {
		t.Fatalf("AddGroupingPolicy: %v", err)
	}

	var tokOut, tokErr bytes.Buffer
	if code := dev.RunToken(ctx,
		[]string{"--user", "owner-key@acme.test", "--account", "acme-key", "--ttl", "5m"},
		&tokOut,
		&tokErr,
		map[string]string{
			"HUGO_ENV":            "local",
			"HUGO_BASE_URL":       "https://hugo.localtest.me",
			"SESSION_SIGNING_KEY": testWireSigningKeyHex,
		},
	); code != 0 {
		t.Fatalf("dev.RunToken exit=%d stderr=%s", code, tokErr.String())
	}
	ownerTok := strings.TrimSpace(tokOut.String())

	srv := httptest.NewServer(cloudApp.Router)
	defer srv.Close()

	// Create a real scoped `hugo_sk_` API key in acctA (without self:write).
	createKeyBody, _ := json.Marshal(map[string]any{
		"name":   "loopback-deny-test",
		"scopes": []string{"bot:read"},
	})
	createReq, _ := http.NewRequest(http.MethodPost, srv.URL+"/api/v1/api-keys", bytes.NewReader(createKeyBody))
	createReq.Header.Set("Content-Type", "application/json")
	createReq.Header.Set("Authorization", "Bearer "+ownerTok)
	createResp, err := srv.Client().Do(createReq)
	if err != nil {
		t.Fatalf("POST /api/v1/api-keys: %v", err)
	}
	var created gen.ApiKeyCreated
	if err := json.NewDecoder(createResp.Body).Decode(&created); err != nil {
		_ = createResp.Body.Close()
		t.Fatalf("decode created key: %v", err)
	}
	_ = createResp.Body.Close()
	if createResp.StatusCode != http.StatusOK || created.Key == nil || !strings.HasPrefix(*created.Key, apikeys.KeyPrefix) {
		t.Fatalf("createApiKey status=%d key=%v", createResp.StatusCode, created.Key)
	}
	apiKey := *created.Key

	// Start a pending handoff.
	_, ch, _ := loopback.GeneratePKCE()
	sk, _ := loopback.GenerateStateKey()
	_, hkHash, _ := loopback.GenerateHandoffKey()
	cb := "http://127.0.0.1:49215/auth/callback"
	startBody, _ := json.Marshal(gen.AppAuthHandoffStartRequest{
		ClientKind:          gen.AppAuthClientKindDesktop,
		CallbackMode:        gen.AppAuthCallbackModeLoopbackPost,
		CallbackUrl:         &cb,
		CodeChallenge:       ch,
		CodeChallengeMethod: gen.S256,
		State:               sk,
		HandoffKeyHash:      hkHash,
	})
	startResp, err := srv.Client().Post(srv.URL+"/api/v1/auth/app/handoffs", "application/json", bytes.NewReader(startBody))
	if err != nil {
		t.Fatalf("POST start: %v", err)
	}
	var started gen.AppAuthHandoffStartResponse
	_ = json.NewDecoder(startResp.Body).Decode(&started)
	_ = startResp.Body.Close()

	doComplete := func(bearer string, body any, headers map[string]string) int {
		t.Helper()
		raw, _ := json.Marshal(body)
		req, _ := http.NewRequest(http.MethodPost, srv.URL+"/api/v1/auth/app/handoffs/"+started.HandoffId+"/complete", bytes.NewReader(raw))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Authorization", "Bearer "+bearer)
		for k, v := range headers {
			req.Header.Set(k, v)
		}
		resp, err := srv.Client().Do(req)
		if err != nil {
			t.Fatalf("POST complete: %v", err)
		}
		_ = resp.Body.Close()
		return resp.StatusCode
	}

	// 1. Valid `hugo_sk_` key in its own account lacks `self:write` -> 403 forbidden + audit row.
	if st := doComplete(apiKey, map[string]any{}, nil); st != http.StatusForbidden {
		t.Fatalf("hugo_sk_ own-account complete status = %d, want 403", st)
	}

	// 2. Valid `hugo_sk_` key overriding body.account_id to foreign acctC -> 404 not_found + cross_tenant audit row.
	if st := doComplete(apiKey, map[string]any{"account_id": acctC}, nil); st != http.StatusNotFound {
		t.Fatalf("hugo_sk_ foreign body.account_id status = %d, want 404", st)
	}

	// 3. Valid `hugo_sk_` key with foreign X-Hugo-Account header -> 404 not_found + cross_tenant audit row.
	if st := doComplete(apiKey, map[string]any{}, map[string]string{enforcer.HeaderTargetAccount: acctC}); st != http.StatusNotFound {
		t.Fatalf("hugo_sk_ foreign X-Hugo-Account status = %d, want 404", st)
	}

	// 4. Unknown `hugo_sk_` key -> 401 invalid_credentials.
	if st := doComplete("hugo_sk_00000000000000000000000000000000", map[string]any{}, nil); st != http.StatusUnauthorized {
		t.Fatalf("invalid hugo_sk_ status = %d, want 401", st)
	}

	var rows []struct {
		Actor  string `gorm:"column:actor"`
		RuleID string `gorm:"column:rule_id"`
	}
	if err := store.DB().Table("audit_events").
		Where("account_id = ?", acctA).
		Order("id ASC").
		Find(&rows).Error; err != nil {
		t.Fatalf("query audit_events: %v", err)
	}
	var forbiddenCnt, crossTenantCnt int
	for _, r := range rows {
		if !strings.HasPrefix(r.Actor, "key:") {
			continue
		}
		switch r.RuleID {
		case "forbidden":
			forbiddenCnt++
		case "cross_tenant":
			crossTenantCnt++
		}
	}
	if forbiddenCnt != 1 || crossTenantCnt != 2 {
		t.Fatalf("expected 1 forbidden + 2 cross_tenant key:* audit rows for %s, got forbidden=%d cross_tenant=%d rows=%+v",
			acctA, forbiddenCnt, crossTenantCnt, rows)
	}
}
