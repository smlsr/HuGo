package platform_test

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/hugo-ai/hugo/api/gen"
	"github.com/hugo-ai/hugo/internal/store/approvals"
	corestore "github.com/hugo-ai/hugo/internal/store/core"
	"github.com/hugo-ai/hugo/internal/store/platformadmin"
	"github.com/hugo-ai/hugo/pkg/ports"
)

func installCR030Tables(t *testing.T, env *platformAdminTestEnv) {
	t.Helper()
	_ = env.store.DB().Exec(`ALTER TABLE accounts ADD COLUMN kind TEXT NOT NULL DEFAULT 'personal'`).Error
	ddl := []string{
		`CREATE TABLE IF NOT EXISTS bots (
			id TEXT PRIMARY KEY,
			account_id TEXT NOT NULL,
			name TEXT NOT NULL,
			description TEXT,
			approval_mode TEXT,
			created_at TIMESTAMP NOT NULL
		)`,
		`CREATE TABLE IF NOT EXISTS policy_rules (
			id TEXT PRIMARY KEY,
			account_id TEXT NOT NULL,
			scope TEXT NOT NULL,
			rule_id TEXT NOT NULL,
			when_cel TEXT NOT NULL,
			"then" TEXT NOT NULL,
			reason TEXT,
			created_at TIMESTAMP NOT NULL
		)`,
	}
	for _, stmt := range ddl {
		if err := env.store.DB().Exec(stmt).Error; err != nil {
			t.Fatalf("exec ddl %q: %v", stmt, err)
		}
	}
	if err := env.store.SetAccountKind(context.Background(), acmeAccountID, corestore.AccountKindOrg); err != nil {
		t.Fatalf("set acme org kind: %v", err)
	}
}

// TestCR030_AC3_PlatformOrgsAndAudit_CasbinAllowAndDeny verifies Casbin
// authorization across all CR-030 Platform Org and Platform Audit endpoints:
// `operator` is allowed (200/201), while tenant roles (`owner`, `admin`,
// `member`, `viewer`, `approver`) are denied with 403 Forbidden.
func TestCR030_AC3_PlatformOrgsAndAudit_CasbinAllowAndDeny(t *testing.T) {
	env := setupPlatformAdminTestEnv(t)
	installCR030Tables(t, env)

	tenantPersonas := []string{
		"owner@acme.test",
		"admin@acme.test",
		"member@acme.test",
		"viewer@acme.test",
		"approver@acme.test",
	}

	routes := []struct {
		method string
		path   string
		body   any
	}{
		{http.MethodGet, "/api/v1/platform/orgs", nil},
		{http.MethodPost, "/api/v1/platform/orgs", map[string]any{"name": "Denied Org", "slug": "denied-org"}},
		{http.MethodPatch, "/api/v1/platform/orgs/" + acmeAccountID, map[string]any{"name": "Renamed"}},
		{http.MethodGet, "/api/v1/platform/users", nil},
		{http.MethodPut, "/api/v1/platform/users/" + acmeMemberUserID + "/membership", map[string]any{"membership_type": "individual"}},
		{http.MethodGet, "/api/v1/platform/audit/events", nil},
		{http.MethodGet, "/api/v1/platform/audit/export?format=json", nil},
	}

	// Non-operator tenant personas must receive 403 Forbidden on every route.
	for _, persona := range tenantPersonas {
		for _, rt := range routes {
			_, rec := env.do(rt.method, rt.path, persona, nil, rt.body)
			if rec.Code != http.StatusForbidden {
				t.Fatalf("persona=%s %s %s status=%d want 403 (body=%s)", persona, rt.method, rt.path, rec.Code, rec.Body.String())
			}
		}
	}

	// Operator is allowed on read endpoints and responses conform to OpenAPI.
	for _, path := range []string{
		"/api/v1/platform/orgs",
		"/api/v1/platform/users",
		"/api/v1/platform/audit/events",
		"/api/v1/platform/audit/export?format=json",
	} {
		req, rec := env.do(http.MethodGet, path, "operator@hugo.test", nil, nil)
		if rec.Code != http.StatusOK {
			t.Fatalf("operator GET %s status=%d want 200 (body=%s)", path, rec.Code, rec.Body.String())
		}
		env.assertOpenAPIResponse(req, rec)
	}
}

// TestCR030_AC3_PlatformOrgsAndUsersManager_CRUDAndAssignment exercises full
// Teams/Orgs CRUD, `individual` vs `member` filtering, assigning an Individual
// user into an Org (and verifying Casbin + audit), last-owner 409 guard, and
// reverting a user back to `individual`.
func TestCR030_AC3_PlatformOrgsAndUsersManager_CRUDAndAssignment(t *testing.T) {
	env := setupPlatformAdminTestEnv(t)
	installCR030Tables(t, env)
	ctx := context.Background()
	now := env.clock.Now().UTC()

	// Seed a standalone Individual user with a personal workspace.
	soloAcctID := corestore.NewULID()
	soloUserID := corestore.NewULID()
	soloName := "Solo Builder"
	if err := env.store.Accounts().Put(ctx, corestore.Account{
		ID:        soloAcctID,
		Name:      "Solo Workspace",
		Slug:      "solo-workspace",
		PlanID:    "free",
		CreatedAt: now,
	}); err != nil {
		t.Fatalf("seed solo account: %v", err)
	}
	if err := env.store.SetAccountKind(ctx, soloAcctID, corestore.AccountKindPersonal); err != nil {
		t.Fatalf("set solo personal kind: %v", err)
	}
	if err := env.store.Users().Put(ctx, corestore.User{
		ID:          soloUserID,
		Email:       "solo@example.com",
		DisplayName: &soloName,
		AuthType:    "sso",
		Status:      "active",
		CreatedAt:   now,
	}); err != nil {
		t.Fatalf("seed solo user: %v", err)
	}
	if err := env.store.Memberships().Put(ports.WithAccount(ctx, soloAcctID), corestore.Membership{
		ID:        corestore.NewULID(),
		AccountID: soloAcctID,
		UserID:    soloUserID,
		CreatedAt: now,
	}); err != nil {
		t.Fatalf("seed solo membership: %v", err)
	}

	// 1. Create a new Team / Org with an initial owner.
	createReq, createRec := env.do(http.MethodPost, "/api/v1/platform/orgs", "operator@hugo.test", nil, map[string]any{
		"name":          "Vector Labs",
		"slug":          "vector-labs",
		"plan_id":       "pro",
		"kind":          "org",
		"owner_user_id": acmeOwnerID,
	})
	if createRec.Code != http.StatusCreated {
		t.Fatalf("CreatePlatformOrg status=%d body=%s", createRec.Code, createRec.Body.String())
	}
	env.assertOpenAPIResponse(createReq, createRec)

	var createdOrg gen.PlatformOrg
	if err := json.Unmarshal(createRec.Body.Bytes(), &createdOrg); err != nil {
		t.Fatalf("decode created org: %v", err)
	}
	if createdOrg.Slug != "vector-labs" || createdOrg.Kind != gen.PlatformOrgKindOrg || createdOrg.MemberCount != 1 {
		t.Fatalf("unexpected created org: %+v", createdOrg)
	}

	// 2. Update the created Org's display name.
	updateReq, updateRec := env.do(http.MethodPatch, "/api/v1/platform/orgs/"+createdOrg.Id, "operator@hugo.test", nil, map[string]any{
		"name": "Vector AI Labs",
	})
	if updateRec.Code != http.StatusOK {
		t.Fatalf("UpdatePlatformOrg status=%d body=%s", updateRec.Code, updateRec.Body.String())
	}
	env.assertOpenAPIResponse(updateReq, updateRec)
	var updatedOrg gen.PlatformOrg
	if err := json.Unmarshal(updateRec.Body.Bytes(), &updatedOrg); err != nil {
		t.Fatalf("decode updated org: %v", err)
	}
	if updatedOrg.Name != "Vector AI Labs" {
		t.Fatalf("updated org name = %q, want Vector AI Labs", updatedOrg.Name)
	}

	// 3. List platform users filtered to `individual` -> must include solo@example.com.
	indReq, indRec := env.do(http.MethodGet, "/api/v1/platform/users?membership_type=individual", "operator@hugo.test", nil, nil)
	if indRec.Code != http.StatusOK {
		t.Fatalf("ListPlatformUsers(individual) status=%d body=%s", indRec.Code, indRec.Body.String())
	}
	env.assertOpenAPIResponse(indReq, indRec)
	var indList gen.PlatformUserList
	if err := json.Unmarshal(indRec.Body.Bytes(), &indList); err != nil {
		t.Fatalf("decode individual users: %v", err)
	}
	foundSolo := false
	for _, u := range indList.Items {
		if u.Id == soloUserID && u.MembershipType == gen.PlatformUserMembershipTypeIndividual {
			foundSolo = true
		}
	}
	if !foundSolo {
		t.Fatalf("expected solo user %s in individual list, got %+v", soloUserID, indList.Items)
	}

	// 4. Assign the Individual user into Vector AI Labs as `admin` (Team Manager).
	assignReq, assignRec := env.do(http.MethodPut, "/api/v1/platform/users/"+soloUserID+"/membership", "operator@hugo.test", nil, map[string]any{
		"membership_type": "member",
		"account_id":      createdOrg.Id,
		"role":            "admin",
	})
	if assignRec.Code != http.StatusOK {
		t.Fatalf("AssignPlatformUserMembership(member) status=%d body=%s", assignRec.Code, assignRec.Body.String())
	}
	env.assertOpenAPIResponse(assignReq, assignRec)
	var assignedUser gen.PlatformUser
	if err := json.Unmarshal(assignRec.Body.Bytes(), &assignedUser); err != nil {
		t.Fatalf("decode assigned user: %v", err)
	}
	if assignedUser.MembershipType != gen.PlatformUserMembershipTypeMember {
		t.Fatalf("assigned user membership_type = %q, want member", assignedUser.MembershipType)
	}
	if assignedUser.PrimaryAccountSlug == nil || *assignedUser.PrimaryAccountSlug != "vector-labs" {
		t.Fatalf("assigned user primary_account_slug = %v, want vector-labs", assignedUser.PrimaryAccountSlug)
	}
	if assignedUser.PrimaryRole == nil || *assignedUser.PrimaryRole != "admin" {
		t.Fatalf("assigned user primary_role = %v, want admin", assignedUser.PrimaryRole)
	}

	// 5. Attempting to revert the sole owner (`acmeOwnerID`) of `vector-labs` to `individual` MUST return 409 Conflict.
	_, soleRec := env.do(http.MethodPut, "/api/v1/platform/users/"+acmeOwnerID+"/membership", "operator@hugo.test", nil, map[string]any{
		"membership_type": "individual",
	})
	if soleRec.Code != http.StatusConflict {
		t.Fatalf("sole owner revert status=%d want 409 (body=%s)", soleRec.Code, soleRec.Body.String())
	}

	// 6. Reverting non-sole-owner `soloUserID` back to `individual` succeeds and restores standalone status.
	revertReq, revertRec := env.do(http.MethodPut, "/api/v1/platform/users/"+soloUserID+"/membership", "operator@hugo.test", nil, map[string]any{
		"membership_type": "individual",
	})
	if revertRec.Code != http.StatusOK {
		t.Fatalf("revert solo user status=%d body=%s", revertRec.Code, revertRec.Body.String())
	}
	env.assertOpenAPIResponse(revertReq, revertRec)
	var revertedUser gen.PlatformUser
	if err := json.Unmarshal(revertRec.Body.Bytes(), &revertedUser); err != nil {
		t.Fatalf("decode reverted user: %v", err)
	}
	if revertedUser.MembershipType != gen.PlatformUserMembershipTypeIndividual {
		t.Fatalf("reverted user membership_type = %q, want individual", revertedUser.MembershipType)
	}

	// 7. Verify platform_admin_audit hash chain remains completely valid after all org/user mutations.
	if _, err := env.paStore.Audit().VerifyChain(ctx); err != nil {
		t.Fatalf("platform_admin_audit VerifyChain failed: %v", err)
	}
}

// TestCR030_AC4_PlatformAuditLogs_ScopeSearchFilterAndExport verifies platform
// and cross-org audit log querying (`scope=platform|org|all`, `q`, `actor`,
// `action`, `resource_type`, `outcome`, `account_id`) and CSV/JSON export with
// cryptographic chain verification.
func TestCR030_AC4_PlatformAuditLogs_ScopeSearchFilterAndExport(t *testing.T) {
	env := setupPlatformAdminTestEnv(t)
	installCR030Tables(t, env)
	ctx := context.Background()
	now := env.clock.Now().UTC()

	// Seed one platform_admin_audit event and one org audit_events row.
	if _, err := env.paStore.Audit().Append(ctx, platformadmin.PlatformAdminAudit{
		At:           now.Add(-2 * time.Minute),
		Actor:        "operator@hugo.test",
		Action:       "platform.org.created",
		ResourceType: "org",
		ResourceID:   acmeAccountID,
		Outcome:      "allow",
		Reason:       "created acme org",
		Metadata:     platformadmin.JSONMap{"slug": "acme"},
	}); err != nil {
		t.Fatalf("append platform audit: %v", err)
	}

	kindAuth := "auth"
	targetSession := "session:test-123"
	if _, err := env.auditChain.Append(ports.WithAccount(ctx, acmeAccountID), approvals.AuditEvent{
		AccountID: acmeAccountID,
		At:        now.Add(-1 * time.Minute),
		Actor:     "owner@acme.test",
		Action:    "auth.password.login",
		Kind:      &kindAuth,
		Target:    &targetSession,
		Outcome:   "allow",
	}); err != nil {
		t.Fatalf("append org audit: %v", err)
	}

	// 1. scope=all returns both platform and org events.
	allReq, allRec := env.do(http.MethodGet, "/api/v1/platform/audit/events?scope=all", "operator@hugo.test", nil, nil)
	if allRec.Code != http.StatusOK {
		t.Fatalf("ListPlatformAuditEvents(all) status=%d body=%s", allRec.Code, allRec.Body.String())
	}
	env.assertOpenAPIResponse(allReq, allRec)
	var allList gen.PlatformAuditEventList
	if err := json.Unmarshal(allRec.Body.Bytes(), &allList); err != nil {
		t.Fatalf("decode all audit events: %v", err)
	}
	var sawPlatform, sawOrg bool
	for _, ev := range allList.Items {
		if ev.Scope == gen.PlatformAuditEventScopePlatform && ev.Action == "platform.org.created" {
			sawPlatform = true
		}
		if ev.Scope == gen.PlatformAuditEventScopeOrg && ev.Action == "auth.password.login" {
			sawOrg = true
		}
	}
	if !sawPlatform || !sawOrg {
		t.Fatalf("scope=all missing expected events: sawPlatform=%v sawOrg=%v items=%+v", sawPlatform, sawOrg, allList.Items)
	}

	// 2. Search filter `q=password` narrows results cleanly.
	qReq, qRec := env.do(http.MethodGet, "/api/v1/platform/audit/events?scope=all&q=password", "operator@hugo.test", nil, nil)
	if qRec.Code != http.StatusOK {
		t.Fatalf("ListPlatformAuditEvents(q=password) status=%d body=%s", qRec.Code, qRec.Body.String())
	}
	env.assertOpenAPIResponse(qReq, qRec)
	var qList gen.PlatformAuditEventList
	if err := json.Unmarshal(qRec.Body.Bytes(), &qList); err != nil {
		t.Fatalf("decode filtered audit events: %v", err)
	}
	if len(qList.Items) != 1 || qList.Items[0].Action != "auth.password.login" {
		t.Fatalf("q=password got %+v, want 1 auth.password.login event", qList.Items)
	}

	// 3. Export JSON verifies chain and includes both items.
	expJSONReq, expJSONRec := env.do(http.MethodGet, "/api/v1/platform/audit/export?scope=all&format=json", "operator@hugo.test", nil, nil)
	if expJSONRec.Code != http.StatusOK {
		t.Fatalf("ExportPlatformAuditEvents(json) status=%d body=%s", expJSONRec.Code, expJSONRec.Body.String())
	}
	env.assertOpenAPIResponse(expJSONReq, expJSONRec)
	var expPayload gen.PlatformAuditEventExport
	if err := json.Unmarshal(expJSONRec.Body.Bytes(), &expPayload); err != nil {
		t.Fatalf("decode audit export: %v", err)
	}
	if !expPayload.ChainValid || expPayload.Count < 2 {
		t.Fatalf("unexpected export payload: chain_valid=%v count=%d", expPayload.ChainValid, expPayload.Count)
	}

	// 4. Export CSV returns valid text/csv header + rows.
	_, expCSVRec := env.do(http.MethodGet, "/api/v1/platform/audit/export?scope=platform&format=csv", "operator@hugo.test", nil, nil)
	if expCSVRec.Code != http.StatusOK {
		t.Fatalf("ExportPlatformAuditEvents(csv) status=%d body=%s", expCSVRec.Code, expCSVRec.Body.String())
	}
	if !strings.HasPrefix(expCSVRec.Header().Get("Content-Type"), "text/csv") {
		t.Fatalf("CSV content-type = %q, want text/csv", expCSVRec.Header().Get("Content-Type"))
	}
	if !strings.Contains(expCSVRec.Body.String(), "platform.org.created") {
		t.Fatalf("CSV body missing platform.org.created: %s", expCSVRec.Body.String())
	}

	// 5. Filtering by org slug (`account_id=acme`) resolves cleanly to Acme's org audit rows.
	slugReq, slugRec := env.do(http.MethodGet, "/api/v1/platform/audit/events?scope=org&account_id=acme", "operator@hugo.test", nil, nil)
	if slugRec.Code != http.StatusOK {
		t.Fatalf("ListPlatformAuditEvents(account_id=acme) status=%d body=%s", slugRec.Code, slugRec.Body.String())
	}
	env.assertOpenAPIResponse(slugReq, slugRec)
	var slugList gen.PlatformAuditEventList
	if err := json.Unmarshal(slugRec.Body.Bytes(), &slugList); err != nil {
		t.Fatalf("decode slug audit events: %v", err)
	}
	if len(slugList.Items) == 0 || slugList.Items[0].AccountId == nil || *slugList.Items[0].AccountId != acmeAccountID {
		t.Fatalf("account_id=acme slug filter returned %+v", slugList.Items)
	}

	// 6. Deep cursor pagination across scope=all (limit=1 across 5 total rows) yields every row without duplicates.
	for i := 0; i < 3; i++ {
		if _, err := env.paStore.Audit().Append(ctx, platformadmin.PlatformAdminAudit{
			At:           now.Add(time.Duration(i+1) * time.Second),
			Actor:        "operator@hugo.test",
			Action:       "platform.secret.rotated",
			ResourceType: "secret",
			ResourceID:   "sec-" + string(rune('a'+i)),
			Outcome:      "allow",
		}); err != nil {
			t.Fatalf("append extra platform audit %d: %v", i, err)
		}
	}
	seenIDs := make(map[string]bool)
	cursor := ""
	for page := 0; page < 10; page++ {
		path := "/api/v1/platform/audit/events?scope=all&limit=2"
		if cursor != "" {
			path += "&cursor=" + cursor
		}
		_, pageRec := env.do(http.MethodGet, path, "operator@hugo.test", nil, nil)
		if pageRec.Code != http.StatusOK {
			t.Fatalf("scope=all page %d status=%d body=%s", page, pageRec.Code, pageRec.Body.String())
		}
		var pageResp gen.PlatformAuditEventList
		if err := json.Unmarshal(pageRec.Body.Bytes(), &pageResp); err != nil {
			t.Fatalf("decode page %d: %v", page, err)
		}
		for _, item := range pageResp.Items {
			if seenIDs[item.Id] {
				t.Fatalf("duplicate audit item %s on page %d", item.Id, page)
			}
			seenIDs[item.Id] = true
		}
		if pageResp.NextCursor == nil || *pageResp.NextCursor == "" {
			break
		}
		cursor = *pageResp.NextCursor
	}
	if len(seenIDs) < 5 {
		t.Fatalf("scope=all deep pagination saw %d unique events, want >= 5", len(seenIDs))
	}
}

func TestCR030_AC3_AssignTenantRolePreservesOperatorCasbinGrant(t *testing.T) {
	env := setupPlatformAdminTestEnv(t)

	// Assign operator@hugo.test as a tenant member of acme, then verify operator still passes platform_org:read.
	_, assignRec := env.do(
		http.MethodPut,
		"/api/v1/platform/users/"+operatorUserID+"/membership",
		"operator@hugo.test",
		map[string]string{"Idempotency-Key": "preserve-op-1"},
		map[string]any{
			"membership_type": "member",
			"account_id":      "acme",
			"role":            "member",
		},
	)
	if assignRec.Code != http.StatusOK {
		t.Fatalf("assign operator tenant role status=%d body=%s", assignRec.Code, assignRec.Body.String())
	}

	// Verify operator@hugo.test still retains role:operator on platform org listing.
	_, listRec := env.do(http.MethodGet, "/api/v1/platform/orgs", "operator@hugo.test", nil, nil)
	if listRec.Code != http.StatusOK {
		t.Fatalf("operator lost platform access after tenant role assignment: status=%d body=%s", listRec.Code, listRec.Body.String())
	}

	// Revert operator@hugo.test to individual and verify role:operator is still intact.
	_, revertRec := env.do(
		http.MethodPut,
		"/api/v1/platform/users/"+operatorUserID+"/membership",
		"operator@hugo.test",
		map[string]string{"Idempotency-Key": "preserve-op-2"},
		map[string]any{"membership_type": "individual"},
	)
	if revertRec.Code != http.StatusOK {
		t.Fatalf("revert operator tenant role status=%d body=%s", revertRec.Code, revertRec.Body.String())
	}
	_, listRec2 := env.do(http.MethodGet, "/api/v1/platform/orgs", "operator@hugo.test", nil, nil)
	if listRec2.Code != http.StatusOK {
		t.Fatalf("operator lost platform access after reverting to individual: status=%d body=%s", listRec2.Code, listRec2.Body.String())
	}
}
