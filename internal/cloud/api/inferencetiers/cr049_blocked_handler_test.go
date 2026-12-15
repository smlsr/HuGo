package inferencetiers_test

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"testing"
	"time"

	"github.com/hugo-ai/hugo/api/gen"
	authzenforcer "github.com/hugo-ai/hugo/internal/authz/enforcer"
	"github.com/hugo-ai/hugo/internal/authz/load"
	inferencetiersapi "github.com/hugo-ai/hugo/internal/cloud/api/inferencetiers"
	"github.com/hugo-ai/hugo/internal/httpx"
	corestore "github.com/hugo-ai/hugo/internal/store/core"
	"github.com/hugo-ai/hugo/internal/store/inferencetiers"
	"github.com/hugo-ai/hugo/internal/vault"
)

// TestCR049_PersonalByokHandler_BlockedAccountReturns403 verifies that
// `inferencetiers.Handler` maps `ErrAccountBlocked` to `403 account_blocked`
// instead of `500 internal`.
func TestCR049_PersonalByokHandler_BlockedAccountReturns403(t *testing.T) {
	ctx := context.Background()
	clk := fixedClk{t: time.Date(2026, 12, 15, 10, 0, 0, 0, time.UTC)}
	cs, err := corestore.Open(ctx, corestore.Config{
		Dialect: corestore.DialectSQLite,
		DSN:     filepath.Join(t.TempDir(), "cr049_handler_tiers.db"),
		Clock:   clk,
	})
	if err != nil {
		t.Fatalf("corestore.Open: %v", err)
	}
	t.Cleanup(func() { _ = cs.Close() })
	if err := cs.Migrate(ctx); err != nil {
		t.Fatalf("corestore.Migrate: %v", err)
	}
	if _, err := load.NewLoader(cs, nil).LoadDefault(ctx); err != nil {
		t.Fatalf("load default policy: %v", err)
	}
	enf, err := authzenforcer.New(authzenforcer.Config{DB: cs.DB()})
	if err != nil {
		t.Fatalf("enforcer.New: %v", err)
	}
	t.Cleanup(func() { _ = enf.Close(context.Background()) })

	if err := cs.DB().Exec(`INSERT INTO accounts(id, slug, name, kind, plan_id, created_at) VALUES (?, 'blocked-org', 'Blocked Org', 'org', 'blocked', CURRENT_TIMESTAMP)`, acmeAcctID).Error; err != nil {
		t.Fatalf("insert blocked account: %v", err)
	}
	if _, err := enf.AddGroupingPolicy(ctx, authzenforcer.SubjectForUser(acmeMemberID), "role:member", authzenforcer.DomainForAccount(acmeAcctID)); err != nil {
		t.Fatalf("AddGroupingPolicy: %v", err)
	}

	kek := make([]byte, 32)
	_, _ = rand.Read(kek)
	ring, err := vault.NewLocalKeyRing("v1", map[string][]byte{"v1": kek})
	if err != nil {
		t.Fatalf("NewLocalKeyRing: %v", err)
	}
	t.Cleanup(ring.Close)
	cipher, err := vault.NewEnvelopeCipher(ring)
	if err != nil {
		t.Fatalf("NewEnvelopeCipher: %v", err)
	}
	store, err := inferencetiers.New(inferencetiers.DialectSQLite, cs.DB(), inferencetiers.WithCipher(cipher), inferencetiers.WithClock(clk))
	if err != nil {
		t.Fatalf("inferencetiers.New: %v", err)
	}
	if err := store.EnsureSchema(ctx); err != nil {
		t.Fatalf("EnsureSchema: %v", err)
	}

	h, err := inferencetiersapi.New(inferencetiersapi.Config{
		Store:    store,
		DB:       cs.DB(),
		Enforcer: enf,
		Clock:    clk,
	})
	if err != nil {
		t.Fatalf("inferencetiersapi.New: %v", err)
	}

	req := withPrincipal(httptest.NewRequest(http.MethodPost, "/api/v1/me/byok/keys", bytes.NewReader([]byte(`{
		"provider": "openai",
		"label": "Personal Key",
		"api_key": "sk-blocked-account-key"
	}`))), acmeAcctID, acmeMemberID)
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	h.CreateMyByokKey(rec, req, gen.CreateMyByokKeyParams{})

	if rec.Code != http.StatusForbidden {
		t.Fatalf("POST /api/v1/me/byok/keys on blocked account status=%d want 403 body=%s", rec.Code, rec.Body.String())
	}
	var prob httpx.Problem
	if err := json.Unmarshal(rec.Body.Bytes(), &prob); err != nil || prob.Code != httpx.CodeAccountBlocked {
		t.Fatalf("problem=%+v want code=%q", prob, httpx.CodeAccountBlocked)
	}
}
