package enforcer_test

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/hugo-ai/hugo/api/gen"
	authzenforcer "github.com/hugo-ai/hugo/internal/authz/enforcer"
	corestore "github.com/hugo-ai/hugo/internal/store/core"
	"github.com/hugo-ai/hugo/pkg/ports"
)

// TestCR030_AC1_MeEnrichesIndividualVsOrgMember verifies GET /api/v1/me exposes
// `account_kind` (`org` vs `personal`), `membership_type` (`member` vs
// `individual`), active org metadata, and all memberships for both Org members
// and standalone Individual users.
func TestCR030_AC1_MeEnrichesIndividualVsOrgMember(t *testing.T) {
	fx := setupSeededFixture(t, nil)
	ctx := context.Background()
	now := time.Now().UTC().Truncate(time.Microsecond)

	// Ensure `accounts.kind` column exists (migration 0027 installs it on fresh DBs).
	_ = fx.store.DB().Exec(`ALTER TABLE accounts ADD COLUMN kind TEXT NOT NULL DEFAULT 'personal'`).Error
	if err := fx.store.SetAccountKind(ctx, acmeAccountID, corestore.AccountKindOrg); err != nil {
		t.Fatalf("set acme org kind: %v", err)
	}
	if err := fx.store.SetAccountKind(ctx, globexAccountID, corestore.AccountKindPersonal); err != nil {
		t.Fatalf("set globex personal kind: %v", err)
	}

	// Seed memberships & grants for acmeOwner (org member) and globexOwner (individual).
	if err := fx.store.Memberships().Put(ports.WithAccount(ctx, acmeAccountID), corestore.Membership{
		ID:        corestore.NewULID(),
		AccountID: acmeAccountID,
		UserID:    acmeOwnerID,
		CreatedAt: now,
	}); err != nil {
		t.Fatalf("seed acme membership: %v", err)
	}
	if err := fx.store.Grants().Put(ports.WithAccount(ctx, acmeAccountID), corestore.Grant{
		ID:        corestore.NewULID(),
		AccountID: acmeAccountID,
		UserID:    acmeOwnerID,
		Role:      "owner",
		ScopeType: "acct",
		ScopeID:   acmeAccountID,
		GrantedBy: acmeOwnerID,
		CreatedAt: now,
	}); err != nil {
		t.Fatalf("seed acme grant: %v", err)
	}
	if err := fx.store.Memberships().Put(ports.WithAccount(ctx, globexAccountID), corestore.Membership{
		ID:        corestore.NewULID(),
		AccountID: globexAccountID,
		UserID:    globexOwnerID,
		CreatedAt: now,
	}); err != nil {
		t.Fatalf("seed globex membership: %v", err)
	}
	if err := fx.store.Grants().Put(ports.WithAccount(ctx, globexAccountID), corestore.Grant{
		ID:        corestore.NewULID(),
		AccountID: globexAccountID,
		UserID:    globexOwnerID,
		Role:      "owner",
		ScopeType: "acct",
		ScopeID:   globexAccountID,
		GrantedBy: globexOwnerID,
		CreatedAt: now,
	}); err != nil {
		t.Fatalf("seed globex grant: %v", err)
	}

	meHandler := authzenforcer.NewMeHandler(fx.enforcer, nil)
	meHandler.SetStore(fx.store)

	// 1. Org member (`owner@acme.test` in org `acme`).
	orgReq := httptest.NewRequest(http.MethodGet, "/api/v1/me", nil)
	orgCtx := authzenforcer.WithPrincipal(orgReq.Context(), authzenforcer.Principal{
		Subject:     "user:" + acmeOwnerID,
		UserID:      acmeOwnerID,
		AccountID:   acmeAccountID,
		AccountSlug: "acme",
		Email:       "owner@acme.test",
		DisplayName: "Owner Acme",
		AuthMethod:  "jwt",
	})
	orgRec := httptest.NewRecorder()
	meHandler.GetMe(orgRec, orgReq.WithContext(orgCtx))
	if orgRec.Code != http.StatusOK {
		t.Fatalf("org GetMe status=%d body=%s", orgRec.Code, orgRec.Body.String())
	}
	var orgMe gen.Me
	if err := json.Unmarshal(orgRec.Body.Bytes(), &orgMe); err != nil {
		t.Fatalf("decode org Me: %v", err)
	}
	if orgMe.AccountKind == nil || *orgMe.AccountKind != gen.MeAccountKindOrg {
		t.Fatalf("org Me account_kind = %v, want org", orgMe.AccountKind)
	}
	if orgMe.MembershipType == nil || *orgMe.MembershipType != gen.MeMembershipTypeMember {
		t.Fatalf("org Me membership_type = %v, want member", orgMe.MembershipType)
	}
	if orgMe.OrgId == nil || *orgMe.OrgId != acmeAccountID {
		t.Fatalf("org Me org_id = %v, want %s", orgMe.OrgId, acmeAccountID)
	}
	if orgMe.OrgSlug == nil || *orgMe.OrgSlug != "acme" {
		t.Fatalf("org Me org_slug = %v, want acme", orgMe.OrgSlug)
	}
	if orgMe.OrgRole == nil || *orgMe.OrgRole != "owner" {
		t.Fatalf("org Me org_role = %v, want owner", orgMe.OrgRole)
	}
	if orgMe.Memberships == nil || len(*orgMe.Memberships) != 1 {
		t.Fatalf("org Me memberships = %v, want 1", orgMe.Memberships)
	}

	// 2. Standalone individual user (`owner@globex.test` in personal workspace `globex`).
	indReq := httptest.NewRequest(http.MethodGet, "/api/v1/me", nil)
	indCtx := authzenforcer.WithPrincipal(indReq.Context(), authzenforcer.Principal{
		Subject:     "user:" + globexOwnerID,
		UserID:      globexOwnerID,
		AccountID:   globexAccountID,
		AccountSlug: "globex",
		Email:       "owner@globex.test",
		DisplayName: "Owner Globex",
		AuthMethod:  "jwt",
	})
	indRec := httptest.NewRecorder()
	meHandler.GetMe(indRec, indReq.WithContext(indCtx))
	if indRec.Code != http.StatusOK {
		t.Fatalf("individual GetMe status=%d body=%s", indRec.Code, indRec.Body.String())
	}
	var indMe gen.Me
	if err := json.Unmarshal(indRec.Body.Bytes(), &indMe); err != nil {
		t.Fatalf("decode individual Me: %v", err)
	}
	if indMe.AccountKind == nil || *indMe.AccountKind != gen.MeAccountKindPersonal {
		t.Fatalf("individual Me account_kind = %v, want personal", indMe.AccountKind)
	}
	if indMe.MembershipType == nil || *indMe.MembershipType != gen.MeMembershipTypeIndividual {
		t.Fatalf("individual Me membership_type = %v, want individual", indMe.MembershipType)
	}
	if indMe.OrgId != nil {
		t.Fatalf("individual Me org_id = %v, want nil", *indMe.OrgId)
	}
	if indMe.OrgRole != nil {
		t.Fatalf("individual Me org_role = %v, want nil", *indMe.OrgRole)
	}
}
