package providers

import (
	"bytes"
	"context"
	"crypto"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"math/big"
	"net/http"
	"net/http/httptest"
	"net/url"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/hugo-ai/hugo/api/gen"
	"github.com/hugo-ai/hugo/internal/auth/kit"
	"github.com/hugo-ai/hugo/internal/cloud/app"
	corestore "github.com/hugo-ai/hugo/internal/store/core"
	"github.com/hugo-ai/hugo/internal/telemetry"
	"github.com/hugo-ai/hugo/internal/vault"
	"github.com/hugo-ai/hugo/pkg/ports"
	"github.com/hugo-ai/hugo/pkg/ports/core/fakes"
	ssooidc "github.com/ttec-digital-humanify/ssokit/oidc"
	"github.com/ttec-digital-humanify/ssokit/provider"
)

const (
	testTokensKeyHexV1 = "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"
	testTokensKeyHexV2 = "fedcba9876543210fedcba9876543210fedcba9876543210fedcba9876543210"
)

func openTestCoreStore(t *testing.T) (*corestore.Store, string, string) {
	t.Helper()
	dsn := filepath.Join(t.TempDir(), "providers-test.sqlite")
	cs, err := corestore.Open(context.Background(), corestore.Config{
		Dialect: corestore.DialectSQLite,
		DSN:     dsn,
	})
	if err != nil {
		t.Fatalf("corestore.Open: %v", err)
	}
	t.Cleanup(func() { _ = cs.Close() })
	if err := cs.Migrate(context.Background()); err != nil {
		t.Fatalf("corestore.Migrate: %v", err)
	}

	ctx := context.Background()
	acmeID := corestore.NewULID()
	globexID := corestore.NewULID()
	if err := cs.Accounts().Put(ctx, corestore.Account{
		ID: acmeID, Name: "Acme Robotics", Slug: "acme", PlanID: "free",
	}); err != nil {
		t.Fatalf("seed acme account: %v", err)
	}
	if err := cs.Accounts().Put(ctx, corestore.Account{
		ID: globexID, Name: "Globex Corp", Slug: "globex", PlanID: "free",
	}); err != nil {
		t.Fatalf("seed globex account: %v", err)
	}
	return cs, acmeID, globexID
}

func putSecret(t *testing.T, s *fakes.MemorySecrets, ref, val string) {
	t.Helper()
	if err := s.Put(context.Background(), ref, val); err != nil {
		t.Fatalf("put secret %q: %v", ref, err)
	}
}

func newTestKeyRing(t *testing.T, spec string) *vault.LocalKeyRing {
	t.Helper()
	ring, err := vault.NewLocalKeyRingFromString(spec)
	if err != nil {
		t.Fatalf("NewLocalKeyRingFromString: %v", err)
	}
	t.Cleanup(ring.Close)
	return ring
}

func sampleProvider(idp, secretRef string, enabled bool) provider.Provider {
	return provider.Provider{
		IDP:          idp,
		Issuer:       "https://idp.acme.test/" + idp,
		ClientID:     "hugo-client-" + idp,
		RedirectURIs: []string{"https://hugo.localtest.me/api/v1/auth/sso/callback"},
		SecretRef:    secretRef,
		Enabled:      enabled,
	}
}

// TestAC1_StateSingleUseReturnsNotFoundOnReplay verifies AC-1:
// Given a state is consumed, when it is presented again, then the store returns not found.
func TestAC1_StateSingleUseReturnsNotFoundOnReplay(t *testing.T) {
	cs, _, _ := openTestCoreStore(t)
	now := time.Date(2026, 6, 1, 12, 0, 0, 0, time.UTC)
	clk := fakes.NewFakeClock(now)
	ring := newTestKeyRing(t, testTokensKeyHexV1)

	replicaA, err := NewStateStoreFromCore(cs, ring, WithStateClock(clk))
	if err != nil {
		t.Fatalf("NewStateStoreFromCore replicaA: %v", err)
	}
	replicaB, err := NewStateStoreFromCore(cs, ring, WithStateClock(clk))
	if err != nil {
		t.Fatalf("NewStateStoreFromCore replicaB: %v", err)
	}

	ctx := context.Background()
	want := ssooidc.Pending{
		IDP:          "okta",
		ReturnTo:     "https://hugo.localtest.me/api/v1/auth/sso/callback",
		Nonce:        "nonce-ac1-991",
		Verifier:     "pkce-verifier-secret-ac1",
		ClientID:     "hugo-web",
		ClientSecret: "oidc-client-secret-ac1",
		Issuer:       "https://okta.acme.test",
		Scopes:       []string{"openid", "email", "profile"},
		Expires:      now.Add(DefaultStateTTL),
	}

	if err := replicaA.Put(ctx, "state-ac1-single-use", want); err != nil {
		t.Fatalf("replicaA.Put: %v", err)
	}

	// Consume on a different replica sharing the same sso_states table.
	got, ok, err := replicaB.Take(ctx, "state-ac1-single-use", now.Add(30*time.Second))
	if err != nil || !ok {
		t.Fatalf("first Take: ok=%v err=%v", ok, err)
	}
	if got.IDP != want.IDP || got.ReturnTo != want.ReturnTo || got.Nonce != want.Nonce ||
		got.Verifier != want.Verifier || got.ClientID != want.ClientID ||
		got.ClientSecret != want.ClientSecret || got.Issuer != want.Issuer ||
		!got.Expires.Equal(want.Expires) || len(got.Scopes) != len(want.Scopes) {
		t.Fatalf("consumed pending mismatch: got=%+v want=%+v", got, want)
	}

	// Second presentation via Take must report not found (ok=false, err=nil) per ssokit contract.
	again, ok, err := replicaA.Take(ctx, "state-ac1-single-use", now.Add(31*time.Second))
	if err != nil {
		t.Fatalf("replay Take unexpected error: %v", err)
	}
	if ok || again.ClientSecret != "" || again.Verifier != "" {
		t.Fatalf("replay Take must return not found: ok=%v pending=%+v", ok, again)
	}

	// Direct Consume must return ErrStateNotFound (matching both ports.ErrNotFound and oidc.ErrBrowserState).
	if _, err := replicaB.Consume(ctx, "state-ac1-single-use", now.Add(32*time.Second)); !errors.Is(err, ErrStateNotFound) ||
		!errors.Is(err, ports.ErrNotFound) || !errors.Is(err, ssooidc.ErrBrowserState) {
		t.Fatalf("replay Consume err = %v, want ErrStateNotFound/ErrNotFound/ErrBrowserState", err)
	}

	// Concurrent replay race: only one caller may win.
	if err := replicaA.Put(ctx, "state-ac1-race", want); err != nil {
		t.Fatalf("Put race state: %v", err)
	}
	const contenders = 12
	var winners atomic.Int32
	var errs atomic.Int32
	var wg sync.WaitGroup
	start := make(chan struct{})
	for i := 0; i < contenders; i++ {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			<-start
			st := replicaA
			if idx%2 == 1 {
				st = replicaB
			}
			_, ok, err := st.Take(ctx, "state-ac1-race", now.Add(time.Second))
			if err != nil {
				errs.Add(1)
				return
			}
			if ok {
				winners.Add(1)
			}
		}(i)
	}
	close(start)
	wg.Wait()
	if errs.Load() != 0 {
		t.Fatalf("concurrent Take unexpected errors: %d", errs.Load())
	}
	if winners.Load() != 1 {
		t.Fatalf("concurrent Take winners = %d, want exactly 1", winners.Load())
	}
}

// TestAC2_ProviderAPISerializationOmitsSecretRefAndClientSecret verifies AC-2:
// Given a provider record is read through the API layer, when serialized, then it
// contains no secret_ref value and no client secret.
func TestAC2_ProviderAPISerializationOmitsSecretRefAndClientSecret(t *testing.T) {
	cs, acmeID, _ := openTestCoreStore(t)
	const (
		secretRef   = "env:OIDC_OKTA_CLIENT_SECRET"
		secretValue = "top-secret-oidc-client-value-ac2-xyz"
	)
	memSecrets := fakes.NewMemorySecrets()
	putSecret(t, memSecrets, secretRef, secretValue)

	store, err := NewStoreFromCore(cs, memSecrets)
	if err != nil {
		t.Fatalf("NewStoreFromCore: %v", err)
	}
	ctx := ports.WithAccount(context.Background(), acmeID)

	saved, err := store.Put(ctx, sampleProvider("okta", secretRef, true))
	if err != nil {
		t.Fatalf("Put: %v", err)
	}
	if saved.SecretRef != secretRef {
		t.Fatalf("stored SecretRef = %q, want %q", saved.SecretRef, secretRef)
	}

	// Internal provider.Provider records never contain the resolved client secret.
	gotInternal, err := store.Get(ctx, saved.ID)
	if err != nil {
		t.Fatalf("Get: %v", err)
	}
	rawInternal, err := json.Marshal(gotInternal)
	if err != nil {
		t.Fatalf("marshal internal provider: %v", err)
	}
	if bytes.Contains(rawInternal, []byte(secretValue)) {
		t.Fatalf("internal provider record leaked client secret")
	}

	// API-layer projection (generated gen.OidcProvider) omits secret_ref AND client secret.
	dto, err := store.GetAPI(ctx, saved.ID)
	if err != nil {
		t.Fatalf("GetAPI: %v", err)
	}
	assertAPIDTOFreeOfSecrets(t, dto, saved, secretRef, secretValue, acmeID)

	listDTOs, err := store.ListAPI(ctx)
	if err != nil {
		t.Fatalf("ListAPI: %v", err)
	}
	if len(listDTOs) != 1 {
		t.Fatalf("ListAPI len = %d, want 1", len(listDTOs))
	}
	assertAPIDTOFreeOfSecrets(t, listDTOs[0], saved, secretRef, secretValue, acmeID)

	// Even raw corestore.OIDCProvider JSON serialization must omit SecretRef (json:"-").
	coreRow, err := cs.OIDCProviders().Get(ctx, saved.ID)
	if err != nil {
		t.Fatalf("corestore Get: %v", err)
	}
	coreJSON, err := json.Marshal(coreRow)
	if err != nil {
		t.Fatalf("marshal core row: %v", err)
	}
	if bytes.Contains(coreJSON, []byte(secretRef)) || bytes.Contains(coreJSON, []byte(secretValue)) {
		t.Fatalf("corestore row JSON leaked secret_ref or secret: %s", string(coreJSON))
	}

	// On-demand secret resolution via ports.Secrets works for confidential clients and
	// returns empty for public PKCE clients without mutating stored records.
	resolved, err := store.ResolveSecret(ctx, gotInternal.SecretRef)
	if err != nil || resolved != secretValue {
		t.Fatalf("ResolveSecret = (%q, %v), want (%q, nil)", resolved, err, secretValue)
	}
	pubSecret, err := store.ResolveSecret(ctx, "")
	if err != nil || pubSecret != "" {
		t.Fatalf("ResolveSecret empty = (%q, %v), want (\"\", nil)", pubSecret, err)
	}
}

func assertAPIDTOFreeOfSecrets(t *testing.T, dto gen.OidcProvider, saved provider.Provider, secretRef, secretValue, accountID string) {
	t.Helper()
	b, err := json.Marshal(dto)
	if err != nil {
		t.Fatalf("json.Marshal(gen.OidcProvider): %v", err)
	}
	s := string(b)
	for _, forbidden := range []string{
		"secret_ref",
		"secretRef",
		"client_secret",
		"clientSecret",
		"account_id",
		secretRef,
		secretValue,
		accountID,
	} {
		if strings.Contains(s, forbidden) {
			t.Fatalf("API serialized provider contains forbidden token %q: %s", forbidden, s)
		}
	}
	var m map[string]any
	if err := json.Unmarshal(b, &m); err != nil {
		t.Fatalf("unmarshal dto map: %v", err)
	}
	if m["id"] != saved.ID || m["idp"] != saved.IDP || m["issuer"] != saved.Issuer || m["client_id"] != saved.ClientID {
		t.Fatalf("unexpected DTO fields: %v", m)
	}
	if enabled, ok := m["enabled"].(bool); !ok || !enabled {
		t.Fatalf("expected enabled=true, got %v", m["enabled"])
	}
}

// TestAC3_EndToEndKitIntegration verifies AC-3:
// Clean checkout hermetic integration of Store + StateStore with internal/auth/kit
// (ssokit Browser + Validator) through an in-process fake OIDC IdP, confirming
// encryption at rest, PKCE + confidential client_secret resolution, and single-use replay rejection.
func TestAC3_EndToEndKitIntegration(t *testing.T) {
	cs, acmeID, _ := openTestCoreStore(t)
	now := time.Date(2026, 6, 1, 15, 0, 0, 0, time.UTC)
	clk := fakes.NewFakeClock(now)
	ring := newTestKeyRing(t, testTokensKeyHexV1)

	const (
		issuer       = "https://idp.acme.test"
		clientID     = "hugo-cloud-client"
		returnTo     = "https://hugo.localtest.me/api/v1/auth/sso/callback"
		secretRef    = "env:OIDC_ACME_CLIENT_SECRET"
		clientSecret = "super-confidential-secret-ac3"
		nonce        = "fixed-nonce-ac3"
	)

	idp := newFakeOIDCServer(t, issuer, clientID, nonce, now)

	memSecrets := fakes.NewMemorySecrets()
	putSecret(t, memSecrets, secretRef, clientSecret)

	provStore, err := NewStoreFromCore(cs, memSecrets)
	if err != nil {
		t.Fatalf("NewStoreFromCore: %v", err)
	}
	stateStore, err := NewStateStoreFromCore(cs, ring, WithStateClock(clk))
	if err != nil {
		t.Fatalf("NewStateStoreFromCore: %v", err)
	}

	acctCtx := ports.WithAccount(context.Background(), acmeID)
	saved, err := provStore.Put(acctCtx, provider.Provider{
		IDP:          "okta",
		Issuer:       issuer,
		ClientID:     clientID,
		RedirectURIs: []string{returnTo},
		SecretRef:    secretRef,
		Enabled:      true,
	})
	if err != nil {
		t.Fatalf("provStore.Put: %v", err)
	}
	if _, err := provStore.GetAPI(acctCtx, saved.ID); err != nil {
		t.Fatalf("GetAPI: %v", err)
	}

	k, err := kit.New(kit.Config{
		Providers:  provStore,
		States:     stateStore,
		Secrets:    provStore.SecretResolver(),
		HTTPClient: idp.client,
		Now:        clk.Now,
		Nonce:      func() (string, error) { return nonce, nil },
	})
	if err != nil {
		t.Fatalf("kit.New: %v", err)
	}

	// Pre-auth browser start (no account in ctx): uses EnabledByIDP + ResolveSecret + StateStore.Put.
	authorizeURL, err := k.Start(context.Background(), "okta", returnTo)
	if err != nil {
		t.Fatalf("kit.Start: %v", err)
	}
	parsedAuth, err := url.Parse(authorizeURL)
	if err != nil {
		t.Fatalf("parse authorize URL: %v", err)
	}
	state := parsedAuth.Query().Get("state")
	if state == "" {
		t.Fatal("missing state parameter in authorize URL")
	}

	// Inspect raw sso_states.pending bytes in SQLite: clientSecret and nonce must be encrypted at rest.
	var rawPending []byte
	if err := cs.DB().Raw("SELECT pending FROM sso_states WHERE state = ?", state).Row().Scan(&rawPending); err != nil {
		t.Fatalf("query raw sso_states.pending: %v", err)
	}
	if len(rawPending) == 0 {
		t.Fatal("expected encrypted pending row in sso_states")
	}
	for _, secret := range []string{clientSecret, nonce, clientID} {
		if bytes.Contains(rawPending, []byte(secret)) {
			t.Fatalf("raw sso_states.pending leaked plaintext %q", secret)
		}
	}

	// Browser callback: consumes encrypted state, exchanges code with PKCE verifier & resolved clientSecret.
	cb, err := k.Complete(context.Background(), "code-1", state)
	if err != nil {
		t.Fatalf("kit.Complete: %v", err)
	}
	gotVerifier, gotSecret := idp.exchanged()
	if gotVerifier == "" {
		t.Fatal("expected non-empty PKCE code_verifier at token endpoint")
	}
	if gotSecret != clientSecret {
		t.Fatalf("exchanged client secret = %q, want %q", gotSecret, clientSecret)
	}
	if bytes.Contains(rawPending, []byte(gotVerifier)) {
		t.Fatal("raw sso_states.pending leaked PKCE verifier")
	}

	// Validate the returned ID token using the stored provider through ssokit.
	identity, err := k.Validate(context.Background(), cb.IDP, cb.IDToken, cb.Nonce)
	if err != nil {
		t.Fatalf("kit.Validate: %v", err)
	}
	if identity.Subject != "user-ac3" || identity.Email != "owner@acme.test" {
		t.Fatalf("unexpected validated identity: %+v", identity)
	}

	// Replaying the same state must fail with ErrBrowserState (HTTP 401 invalid_state).
	if _, err := k.Complete(context.Background(), "code-1", state); !errors.Is(err, ssooidc.ErrBrowserState) {
		t.Fatalf("replay Complete err = %v, want oidc.ErrBrowserState", err)
	}
}

func TestStateStore_ExpiryAndTenMinuteTTL(t *testing.T) {
	cs, _, _ := openTestCoreStore(t)
	t0 := time.Date(2026, 6, 1, 10, 0, 0, 0, time.UTC)
	clk := fakes.NewFakeClock(t0)
	ring := newTestKeyRing(t, testTokensKeyHexV1)

	st, err := NewStateStoreFromCore(cs, ring, WithStateClock(clk))
	if err != nil {
		t.Fatalf("NewStateStoreFromCore: %v", err)
	}
	ctx := context.Background()

	// 1. Zero Expires defaults to exact 10-minute TTL.
	if err := st.Put(ctx, "state-default-ttl", ssooidc.Pending{
		IDP:          "okta",
		ClientSecret: "s-default",
	}); err != nil {
		t.Fatalf("Put default ttl: %v", err)
	}
	// At exact 10m boundary (now == Expires), state is expired.
	if _, ok, err := st.Take(ctx, "state-default-ttl", t0.Add(DefaultStateTTL)); err != nil || ok {
		t.Fatalf("Take at exact expiry boundary: ok=%v err=%v, want false/nil", ok, err)
	}

	// 2. Overlong Expires (> 10m) is clamped to 10-minute ceiling.
	if err := st.Put(ctx, "state-clamped-ttl", ssooidc.Pending{
		IDP:          "okta",
		ClientSecret: "s-clamped",
		Expires:      t0.Add(2 * time.Hour),
	}); err != nil {
		t.Fatalf("Put clamped ttl: %v", err)
	}
	if _, ok, err := st.Take(ctx, "state-clamped-ttl", t0.Add(DefaultStateTTL+time.Second)); err != nil || ok {
		t.Fatalf("Take after clamped 10m ceiling: ok=%v err=%v, want false/nil", ok, err)
	}

	// 3. Valid right before expiry (1 microsecond before 10m).
	if err := st.Put(ctx, "state-just-in-time", ssooidc.Pending{
		IDP:          "okta",
		ClientSecret: "s-jit",
	}); err != nil {
		t.Fatalf("Put jit: %v", err)
	}
	got, ok, err := st.Take(ctx, "state-just-in-time", t0.Add(DefaultStateTTL-time.Microsecond))
	if err != nil || !ok || got.ClientSecret != "s-jit" {
		t.Fatalf("Take 1us before expiry: ok=%v err=%v got=%+v", ok, err, got)
	}

	// 4. Defense in depth: tampering sso_states.expires_at forward in SQL cannot revive an expired state
	// because Pending.Expires is authenticated inside the AES-256-GCM ciphertext.
	if err := st.Put(ctx, "state-tampered-exp", ssooidc.Pending{
		IDP:          "okta",
		ClientSecret: "s-tampered",
		Expires:      t0.Add(time.Minute),
	}); err != nil {
		t.Fatalf("Put tampered-exp: %v", err)
	}
	if err := cs.DB().Exec(
		"UPDATE sso_states SET expires_at = ? WHERE state = ?",
		t0.Add(24*time.Hour), "state-tampered-exp",
	).Error; err != nil {
		t.Fatalf("tamper expires_at: %v", err)
	}
	if _, ok, err := st.Take(ctx, "state-tampered-exp", t0.Add(2*time.Minute)); err != nil || ok {
		t.Fatalf("Take on tampered expires_at must still reject expired payload: ok=%v err=%v", ok, err)
	}

	// 5. PruneExpired deletes expired states and preserves live ones.
	if err := st.Put(ctx, "state-live-prune", ssooidc.Pending{
		IDP:     "okta",
		Expires: t0.Add(9 * time.Minute),
	}); err != nil {
		t.Fatalf("Put live-prune: %v", err)
	}
	pruned, err := st.PruneExpired(ctx, t0.Add(5*time.Minute))
	if err != nil {
		t.Fatalf("PruneExpired: %v", err)
	}
	if pruned < 0 {
		t.Fatalf("unexpected negative pruned count: %d", pruned)
	}
	gotLive, ok, err := st.Take(ctx, "state-live-prune", t0.Add(5*time.Minute))
	if err != nil || !ok || gotLive.IDP != "okta" {
		t.Fatalf("live state unexpectedly pruned: ok=%v err=%v", ok, err)
	}
}

func TestStateStore_EncryptionAtRestTamperAndKeyRotation(t *testing.T) {
	cs, _, _ := openTestCoreStore(t)
	t0 := time.Date(2026, 6, 1, 11, 0, 0, 0, time.UTC)
	clk := fakes.NewFakeClock(t0)

	ringV1 := newTestKeyRing(t, "v1="+testTokensKeyHexV1)
	stV1, err := NewStateStoreFromCore(cs, ringV1, WithStateClock(clk))
	if err != nil {
		t.Fatalf("NewStateStoreFromCore v1: %v", err)
	}
	ctx := context.Background()

	pend := ssooidc.Pending{
		IDP:          "okta",
		ReturnTo:     "https://hugo.localtest.me/api/v1/auth/sso/callback",
		Nonce:        "secret-nonce-777",
		Verifier:     "secret-pkce-verifier-888",
		ClientID:     "client-xyz",
		ClientSecret: "secret-client-credential-999",
		Issuer:       "https://idp.acme.test",
		Scopes:       []string{"openid", "email"},
		Expires:      t0.Add(DefaultStateTTL),
	}

	if err := stV1.Put(ctx, "state-enc-a", pend); err != nil {
		t.Fatalf("Put state-enc-a: %v", err)
	}
	if err := stV1.Put(ctx, "state-enc-b", pend); err != nil {
		t.Fatalf("Put state-enc-b: %v", err)
	}

	var blobA, blobB []byte
	if err := cs.DB().Raw("SELECT pending FROM sso_states WHERE state = ?", "state-enc-a").Row().Scan(&blobA); err != nil {
		t.Fatalf("read blobA: %v", err)
	}
	if err := cs.DB().Raw("SELECT pending FROM sso_states WHERE state = ?", "state-enc-b").Row().Scan(&blobB); err != nil {
		t.Fatalf("read blobB: %v", err)
	}
	if bytes.Equal(blobA, blobB) {
		t.Fatal("identical Pending values must produce distinct ciphertexts (fresh DEK + nonce)")
	}
	for _, secret := range []string{pend.ClientSecret, pend.Verifier, pend.Nonce} {
		if bytes.Contains(blobA, []byte(secret)) || bytes.Contains(blobB, []byte(secret)) {
			t.Fatalf("ciphertext leaked plaintext %q", secret)
		}
	}

	// Cross-state ciphertext transplant (AAD binds state key) must fail decryption.
	if err := cs.DB().Exec("UPDATE sso_states SET pending = ? WHERE state = ?", blobA, "state-enc-b").Error; err != nil {
		t.Fatalf("transplant blob: %v", err)
	}
	if _, ok, err := stV1.Take(ctx, "state-enc-b", t0.Add(time.Minute)); !errors.Is(err, ssooidc.ErrProviderUnavailable) || ok {
		t.Fatalf("transplanted ciphertext: ok=%v err=%v, want false/ErrProviderUnavailable", ok, err)
	}

	// Bit-flip tamper must fail decryption.
	tampered := append([]byte(nil), blobA...)
	tampered[len(tampered)-1] ^= 0xff
	if err := cs.DB().Exec(
		"INSERT INTO sso_states(state, pending, expires_at) VALUES (?, ?, ?)",
		"state-tampered", tampered, t0.Add(DefaultStateTTL),
	).Error; err != nil {
		t.Fatalf("insert tampered row: %v", err)
	}
	if _, ok, err := stV1.Take(ctx, "state-tampered", t0.Add(time.Minute)); !errors.Is(err, ssooidc.ErrProviderUnavailable) || ok {
		t.Fatalf("tampered ciphertext: ok=%v err=%v, want false/ErrProviderUnavailable", ok, err)
	}

	// Zero-downtime KMS key rotation: v2 primary + v1 retained decrypts in-flight v1 states.
	ringRotated := newTestKeyRing(t, "v2="+testTokensKeyHexV2+",v1="+testTokensKeyHexV1)
	stV2, err := NewStateStoreFromCore(cs, ringRotated, WithStateClock(clk))
	if err != nil {
		t.Fatalf("NewStateStoreFromCore rotated: %v", err)
	}
	got, ok, err := stV2.Take(ctx, "state-enc-a", t0.Add(time.Minute))
	if err != nil || !ok || got.ClientSecret != pend.ClientSecret {
		t.Fatalf("rotated keyring failed to decrypt v1 state: ok=%v err=%v got=%+v", ok, err, got)
	}

	// New states encrypted under v2 cannot be decrypted by old v1-only ring.
	if err := stV2.Put(ctx, "state-enc-v2", pend); err != nil {
		t.Fatalf("Put under v2: %v", err)
	}
	if _, ok, err := stV1.Take(ctx, "state-enc-v2", t0.Add(time.Minute)); !errors.Is(err, ssooidc.ErrProviderUnavailable) || ok {
		t.Fatalf("v1 ring unexpectedly decrypted v2 state: ok=%v err=%v", ok, err)
	}
}

func TestStateStore_GCPKMSWrapperAndSecretRefValidation(t *testing.T) {
	cs, _, _ := openTestCoreStore(t)
	t0 := time.Date(2026, 6, 1, 13, 0, 0, 0, time.UTC)
	clk := fakes.NewFakeClock(t0)

	// Verify NewTokensKeyWrapperFromSecrets rejects placeholders and missing keys,
	// and succeeds for valid env:KMS_KEY_TOKENS.
	memSecrets := fakes.NewMemorySecrets()
	if _, err := NewTokensKeyWrapperFromSecrets(context.Background(), memSecrets, ""); !errors.Is(err, ssooidc.ErrProviderUnavailable) {
		t.Fatalf("missing KMS_KEY_TOKENS: err=%v, want ErrProviderUnavailable", err)
	}
	putSecret(t, memSecrets, DefaultTokensKMSKeyRef, "__GENERATE_HEX32__")
	if _, err := NewTokensKeyWrapperFromSecrets(context.Background(), memSecrets, ""); !errors.Is(err, ports.ErrInvalidInput) {
		t.Fatalf("placeholder KMS_KEY_TOKENS: err=%v, want ErrInvalidInput", err)
	}
	putSecret(t, memSecrets, DefaultTokensKMSKeyRef, testTokensKeyHexV1)
	stFromSecrets, err := NewStateStoreFromSecrets(context.Background(), cs.SSOStates(), memSecrets, "", WithStateClock(clk))
	if err != nil {
		t.Fatalf("NewStateStoreFromSecrets: %v", err)
	}
	defer func() { _ = stFromSecrets.Close() }()

	if err := stFromSecrets.Put(context.Background(), "state-from-secrets", ssooidc.Pending{
		IDP:          "google",
		ClientSecret: "from-secrets-secret",
	}); err != nil {
		t.Fatalf("Put via NewStateStoreFromSecrets: %v", err)
	}
	got, ok, err := stFromSecrets.Take(context.Background(), "state-from-secrets", t0.Add(time.Minute))
	if err != nil || !ok || got.ClientSecret != "from-secrets-secret" {
		t.Fatalf("Take via NewStateStoreFromSecrets: ok=%v err=%v got=%+v", ok, err, got)
	}

	// Verify GCP Cloud KMS wrapper integration (projects/.../cryptoKeys/tokens).
	const keyResource = "projects/hugo-test/locations/us/keyRings/hugo/cryptoKeys/tokens"
	backingRing := newTestKeyRing(t, "v1="+testTokensKeyHexV1)
	kmsServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case strings.HasSuffix(r.URL.Path, ":encrypt"):
			var req struct {
				Plaintext                   string `json:"plaintext"`
				AdditionalAuthenticatedData string `json:"additionalAuthenticatedData"`
			}
			if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
				http.Error(w, err.Error(), http.StatusBadRequest)
				return
			}
			pt, _ := base64.StdEncoding.DecodeString(req.Plaintext)
			aad, _ := base64.StdEncoding.DecodeString(req.AdditionalAuthenticatedData)
			ct, _, err := backingRing.WrapDEK(r.Context(), pt, aad)
			if err != nil {
				http.Error(w, err.Error(), http.StatusInternalServerError)
				return
			}
			_ = json.NewEncoder(w).Encode(map[string]string{
				"name":       keyResource + "/cryptoKeyVersions/7",
				"ciphertext": base64.StdEncoding.EncodeToString(ct),
			})
		case strings.HasSuffix(r.URL.Path, ":decrypt"):
			var req struct {
				Ciphertext                  string `json:"ciphertext"`
				AdditionalAuthenticatedData string `json:"additionalAuthenticatedData"`
			}
			if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
				http.Error(w, err.Error(), http.StatusBadRequest)
				return
			}
			ct, _ := base64.StdEncoding.DecodeString(req.Ciphertext)
			aad, _ := base64.StdEncoding.DecodeString(req.AdditionalAuthenticatedData)
			pt, err := backingRing.UnwrapDEK(r.Context(), "v1", ct, aad)
			if err != nil {
				http.Error(w, "invalid ciphertext", http.StatusBadRequest)
				return
			}
			_ = json.NewEncoder(w).Encode(map[string]string{
				"plaintext": base64.StdEncoding.EncodeToString(pt),
			})
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(kmsServer.Close)

	gcpWrapper, err := vault.NewGCPKMSWrapper(vault.GCPKMSConfig{
		KeyName:    keyResource,
		Endpoint:   kmsServer.URL,
		HTTPClient: kmsServer.Client(),
		TokenSource: func(context.Context) (string, error) {
			return "fake-gcp-access-token", nil
		},
	})
	if err != nil {
		t.Fatalf("NewGCPKMSWrapper: %v", err)
	}
	stKMS, err := NewStateStoreFromCore(cs, gcpWrapper, WithStateClock(clk))
	if err != nil {
		t.Fatalf("NewStateStoreFromCore gcp: %v", err)
	}
	if err := stKMS.Put(context.Background(), "state-gcp-kms", ssooidc.Pending{
		IDP:          "entra",
		ClientSecret: "entra-kms-protected-secret",
		Verifier:     "entra-pkce-verifier",
	}); err != nil {
		t.Fatalf("Put via GCPKMSWrapper: %v", err)
	}
	gotKMS, ok, err := stKMS.Take(context.Background(), "state-gcp-kms", t0.Add(time.Minute))
	if err != nil || !ok || gotKMS.ClientSecret != "entra-kms-protected-secret" || gotKMS.Verifier != "entra-pkce-verifier" {
		t.Fatalf("Take via GCPKMSWrapper: ok=%v err=%v got=%+v", ok, err, gotKMS)
	}
}

func TestProviderStore_CRUDValidationAndUniqueness(t *testing.T) {
	cs, acmeID, _ := openTestCoreStore(t)
	memSecrets := fakes.NewMemorySecrets()
	putSecret(t, memSecrets, "gsm:oidc-okta-secret", "gsm-secret-value")

	store, err := NewStoreFromCore(cs, memSecrets)
	if err != nil {
		t.Fatalf("NewStoreFromCore: %v", err)
	}
	ctx := ports.WithAccount(context.Background(), acmeID)

	// Validation: bad secret_ref (raw secret) returns *provider.FieldError + ErrInvalidSecretRef
	// WITHOUT echoing the raw secret value.
	rawSecret := "raw-client-secret-must-never-be-echoed"
	_, err = store.Put(ctx, sampleProvider("okta", rawSecret, true))
	var fe *provider.FieldError
	if !errors.As(err, &fe) || fe.Field != "secret_ref" || !errors.Is(err, ports.ErrInvalidSecretRef) {
		t.Fatalf("raw secret_ref err = %v, want *provider.FieldError{Field: secret_ref} + ErrInvalidSecretRef", err)
	}
	if strings.Contains(err.Error(), rawSecret) {
		t.Fatalf("error message echoed raw secret: %v", err)
	}

	// Validation: non-HTTP issuer returns *provider.FieldError{Field: "issuer"}.
	badIssuer := sampleProvider("okta", "", true)
	badIssuer.Issuer = "ftp://invalid.example"
	_, err = store.Put(ctx, badIssuer)
	if !errors.As(err, &fe) || fe.Field != "issuer" {
		t.Fatalf("invalid issuer err = %v, want FieldError on issuer", err)
	}

	// Validation: overly long id rejected.
	longID := sampleProvider("okta", "", true)
	longID.ID = strings.Repeat("A", 27)
	_, err = store.Put(ctx, longID)
	if !errors.As(err, &fe) || fe.Field != "id" {
		t.Fatalf("long id err = %v, want FieldError on id", err)
	}

	// Create first enabled okta provider (auto-assigned ULID, normalized Scopes & GroupsClaim).
	p1, err := store.Put(ctx, sampleProvider("okta", "gsm:oidc-okta-secret", true))
	if err != nil {
		t.Fatalf("Put p1: %v", err)
	}
	if !corestore.IsValidULID(p1.ID) {
		t.Fatalf("expected generated ULID, got %q", p1.ID)
	}
	if p1.GroupsClaim != provider.DefaultGroupsClaim || len(p1.Scopes) != 3 {
		t.Fatalf("normalization failed: scopes=%v groups_claim=%q", p1.Scopes, p1.GroupsClaim)
	}

	// Saving a second enabled record for the same idp must fail with ErrDuplicateEnabledIDP / ErrConflict (409).
	_, err = store.Put(ctx, sampleProvider("okta", "", true))
	if !errors.Is(err, ErrDuplicateEnabledIDP) || !errors.Is(err, ports.ErrConflict) {
		t.Fatalf("second enabled okta err = %v, want ErrDuplicateEnabledIDP/ErrConflict", err)
	}

	// Updating the SAME enabled record in place is allowed.
	p1.ClientID = "hugo-client-okta-v2"
	p1Updated, err := store.Put(ctx, p1)
	if err != nil || p1Updated.ClientID != "hugo-client-okta-v2" {
		t.Fatalf("in-place update failed: got=%+v err=%v", p1Updated, err)
	}

	// Multiple disabled providers for the same idp are allowed.
	p2, err := store.Put(ctx, sampleProvider("okta", "", false))
	if err != nil {
		t.Fatalf("Put disabled p2: %v", err)
	}
	if _, err := store.Put(ctx, sampleProvider("okta", "", false)); err != nil {
		t.Fatalf("Put disabled p3: %v", err)
	}

	// EnabledByIDP returns p1 (works pre-auth without account in ctx, and with account in ctx).
	enabled, err := store.EnabledByIDP(context.Background(), "okta")
	if err != nil || enabled.ID != p1.ID {
		t.Fatalf("EnabledByIDP pre-auth: got=%+v err=%v", enabled, err)
	}
	enabledScoped, err := store.EnabledByIDP(ctx, "okta")
	if err != nil || enabledScoped.ID != p1.ID {
		t.Fatalf("EnabledByIDP scoped: got=%+v err=%v", enabledScoped, err)
	}

	// Works directly with ssokit's provider.Lookup and provider.Parties adapters.
	lookup := provider.Lookup(store)
	iss, ok, err := lookup(context.Background(), "okta")
	if err != nil || !ok || iss.Issuer != p1.Issuer || iss.Audience != p1Updated.ClientID {
		t.Fatalf("provider.Lookup(store): iss=%+v ok=%v err=%v", iss, ok, err)
	}
	if _, ok, err := lookup(context.Background(), "missing-idp"); err != nil || ok {
		t.Fatalf("provider.Lookup missing: ok=%v err=%v, want false/nil", ok, err)
	}
	party, err := provider.Parties(store).Party(context.Background(), "okta")
	if err != nil || party.ClientID != p1Updated.ClientID || party.SecretRef != "gsm:oidc-okta-secret" {
		t.Fatalf("provider.Parties: party=%+v err=%v", party, err)
	}

	// Disabling p1 allows enabling p2.
	p1Updated.Enabled = false
	if _, err := store.Put(ctx, p1Updated); err != nil {
		t.Fatalf("disable p1: %v", err)
	}
	if _, err := store.EnabledByIDP(context.Background(), "okta"); !errors.Is(err, provider.ErrNotFound) || !errors.Is(err, ports.ErrNotFound) {
		t.Fatalf("EnabledByIDP after disable = %v, want ErrNotFound", err)
	}
	p2.Enabled = true
	if _, err := store.Put(ctx, p2); err != nil {
		t.Fatalf("enable p2 after disabling p1: %v", err)
	}
	enabled2, err := store.EnabledByIDP(context.Background(), "okta")
	if err != nil || enabled2.ID != p2.ID {
		t.Fatalf("EnabledByIDP after swap: got=%+v err=%v", enabled2, err)
	}

	// List returns all 3 records ordered by id; Delete removes one.
	all, err := store.List(ctx)
	if err != nil || len(all) != 3 {
		t.Fatalf("List: len=%d err=%v, want 3", len(all), err)
	}
	if err := store.Delete(ctx, p1.ID); err != nil {
		t.Fatalf("Delete p1: %v", err)
	}
	if _, err := store.Get(ctx, p1.ID); !errors.Is(err, ErrNotFound) || !errors.Is(err, provider.ErrNotFound) || !errors.Is(err, ports.ErrNotFound) {
		t.Fatalf("Get deleted p1 = %v, want ErrNotFound", err)
	}
}

func TestProviderStore_TenantIsolation(t *testing.T) {
	cs, acmeID, globexID := openTestCoreStore(t)
	store, err := NewStoreFromCore(cs, fakes.NewMemorySecrets())
	if err != nil {
		t.Fatalf("NewStoreFromCore: %v", err)
	}

	// Missing account in ctx refused.
	if _, err := store.List(context.Background()); !errors.Is(err, ports.ErrMissingAccount) {
		t.Fatalf("List without account = %v, want ErrMissingAccount", err)
	}
	if _, err := store.Get(context.Background(), "id1"); !errors.Is(err, ports.ErrMissingAccount) {
		t.Fatalf("Get without account = %v, want ErrMissingAccount", err)
	}
	if _, err := store.Put(context.Background(), sampleProvider("okta", "", true)); !errors.Is(err, ports.ErrMissingAccount) {
		t.Fatalf("Put without account = %v, want ErrMissingAccount", err)
	}

	acmeCtx := ports.WithAccount(context.Background(), acmeID)
	globexCtx := ports.WithAccount(context.Background(), globexID)

	acmeProv, err := store.Put(acmeCtx, sampleProvider("acme-okta", "", true))
	if err != nil {
		t.Fatalf("acme Put: %v", err)
	}

	// Globex cannot see Acme's provider via List, Get (404), Delete (404), or scoped EnabledByIDP (404).
	globexList, err := store.List(globexCtx)
	if err != nil || len(globexList) != 0 {
		t.Fatalf("globex List = %+v, err=%v, want empty", globexList, err)
	}
	if _, err := store.Get(globexCtx, acmeProv.ID); !errors.Is(err, provider.ErrNotFound) || !errors.Is(err, ports.ErrNotFound) {
		t.Fatalf("cross-tenant Get = %v, want ErrNotFound (404)", err)
	}
	if err := store.Delete(globexCtx, acmeProv.ID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("cross-tenant Delete = %v, want ErrNotFound (404)", err)
	}
	if _, err := store.EnabledByIDP(globexCtx, "acme-okta"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("cross-tenant EnabledByIDP = %v, want ErrNotFound", err)
	}

	// Globex cannot overwrite Acme's provider by reusing its ID or Org (ErrConflict).
	hijack := acmeProv
	hijack.Org = ""
	hijack.Enabled = false
	if _, err := store.Put(globexCtx, hijack); !errors.Is(err, ports.ErrConflict) {
		t.Fatalf("cross-tenant PK overwrite = %v, want ErrConflict", err)
	}
	wrongOrg := sampleProvider("globex-okta", "", true)
	wrongOrg.Org = acmeID
	if _, err := store.Put(globexCtx, wrongOrg); !errors.Is(err, ports.ErrConflict) {
		t.Fatalf("cross-tenant Org mismatch = %v, want ErrConflict", err)
	}
}

func TestLogRedaction_NeverLogsSecretsTokensOrRefs(t *testing.T) {
	cs, acmeID, _ := openTestCoreStore(t)
	var logBuf bytes.Buffer
	logger := slog.New(slog.NewJSONHandler(&logBuf, &slog.HandlerOptions{Level: slog.LevelDebug}))

	const (
		secretRef    = "env:SUPER_SENSITIVE_OIDC_REF"
		secretValue  = "extremely-secret-client-secret-777"
		rawBadSecret = "raw-leaked-secret-value-888"
		stateToken   = "state-token-sensitive-999"
		verifier     = "pkce-verifier-sensitive-555"
		nonce        = "nonce-sensitive-444"
	)

	memSecrets := fakes.NewMemorySecrets()
	putSecret(t, memSecrets, secretRef, secretValue)

	store, err := NewStoreFromCore(cs, memSecrets, WithLogger(logger))
	if err != nil {
		t.Fatalf("NewStoreFromCore: %v", err)
	}
	ring := newTestKeyRing(t, testTokensKeyHexV1)
	stateStore, err := NewStateStoreFromCore(cs, ring, WithStateLogger(logger))
	if err != nil {
		t.Fatalf("NewStateStoreFromCore: %v", err)
	}

	ctx := ports.WithAccount(context.Background(), acmeID)
	saved, err := store.Put(ctx, sampleProvider("okta", secretRef, true))
	if err != nil {
		t.Fatalf("Put: %v", err)
	}
	_, _ = store.Get(ctx, saved.ID)
	_, _ = store.Put(ctx, sampleProvider("bad", rawBadSecret, false))
	_, _ = store.ResolveSecret(ctx, secretRef)
	_, _ = store.ResolveSecret(ctx, "env:MISSING_SECRET_REF_NAME")
	_, _ = store.ResolveSecret(ctx, rawBadSecret)

	_ = stateStore.Put(context.Background(), stateToken, ssooidc.Pending{
		IDP:          "okta",
		Nonce:        nonce,
		Verifier:     verifier,
		ClientSecret: secretValue,
	})
	_, _, _ = stateStore.Take(context.Background(), stateToken, time.Now().Add(time.Second))
	_, _, _ = stateStore.Take(context.Background(), stateToken, time.Now().Add(2*time.Second))

	logs := logBuf.String()
	if !strings.Contains(logs, LogEvent) {
		t.Fatalf("expected structured %q log events, got: %s", LogEvent, logs)
	}
	for _, sensitive := range []string{
		secretRef,
		secretValue,
		rawBadSecret,
		"MISSING_SECRET_REF_NAME",
		stateToken,
		verifier,
		nonce,
		testTokensKeyHexV1,
	} {
		if strings.Contains(logs, sensitive) {
			t.Fatalf("log output leaked sensitive material %q:\n%s", sensitive, logs)
		}
	}
}

func TestWireApp_RegistersProviderAndStateStores(t *testing.T) {
	cs, _, _ := openTestCoreStore(t)
	memSecrets := fakes.NewMemorySecrets()
	putSecret(t, memSecrets, DefaultTokensKMSKeyRef, testTokensKeyHexV1)

	telOpts := app.WithTelemetryOptions(
		telemetry.WithEndpoint("http://127.0.0.1:1"),
		telemetry.WithExportTimeout(50*time.Millisecond),
		telemetry.WithMetricInterval(time.Hour),
		telemetry.WithLogWriter(io.Discard),
	)

	a, err := app.New(
		context.Background(),
		app.Config{
			Role: app.RoleAPI,
			Env:  "local",
		},
		telOpts,
		app.WithSecrets(memSecrets),
		app.WithRegistrations(
			func(a *app.App) { a.Repos.Register("core.store", cs) },
			WireApp,
		),
	)
	if err != nil {
		t.Fatalf("app.New: %v", err)
	}
	t.Cleanup(func() { _ = a.Close(context.Background()) })

	rawProv, ok := a.Repos.Lookup(RepoKeyProviderStore)
	if !ok {
		t.Fatalf("expected %q registered on a.Repos", RepoKeyProviderStore)
	}
	if _, ok := rawProv.(*Store); !ok {
		t.Fatalf("registered %q has type %T, want *Store", RepoKeyProviderStore, rawProv)
	}

	rawState, ok := a.Repos.Lookup(RepoKeyStateStore)
	if !ok {
		t.Fatalf("expected %q registered on a.Repos", RepoKeyStateStore)
	}
	st, ok := rawState.(*StateStore)
	if !ok {
		t.Fatalf("registered %q has type %T, want *StateStore", RepoKeyStateStore, rawState)
	}
	if err := st.Put(context.Background(), "wired-state", ssooidc.Pending{
		IDP:          "okta",
		ClientSecret: "wired-secret",
	}); err != nil {
		t.Fatalf("wired StateStore.Put: %v", err)
	}
	got, ok, err := st.Take(context.Background(), "wired-state", time.Now().Add(time.Second))
	if err != nil || !ok || got.ClientSecret != "wired-secret" {
		t.Fatalf("wired StateStore.Take: ok=%v err=%v got=%+v", ok, err, got)
	}

	// Without KMS_KEY_TOKENS, provider_store still wires while state_store fails closed (skipped).
	aNoKMS, err := app.New(
		context.Background(),
		app.Config{
			Role: app.RoleAPI,
			Env:  "local",
		},
		telOpts,
		app.WithSecrets(fakes.NewMemorySecrets()),
		app.WithRegistrations(
			func(a *app.App) { a.Repos.Register("core.store", cs) },
			WireApp,
		),
	)
	if err != nil {
		t.Fatalf("app.New without KMS: %v", err)
	}
	t.Cleanup(func() { _ = aNoKMS.Close(context.Background()) })
	if _, ok := aNoKMS.Repos.Lookup(RepoKeyProviderStore); !ok {
		t.Fatalf("expected %q registered even without KMS_KEY_TOKENS", RepoKeyProviderStore)
	}
	if _, ok := aNoKMS.Repos.Lookup(RepoKeyStateStore); ok {
		t.Fatalf("expected %q NOT registered when KMS_KEY_TOKENS is missing", RepoKeyStateStore)
	}
}

type failingStateRepo struct {
	err error
}

func (f failingStateRepo) Put(context.Context, corestore.SSOState) error { return f.err }
func (f failingStateRepo) Consume(context.Context, string, time.Time) (corestore.SSOState, error) {
	return corestore.SSOState{}, f.err
}
func (f failingStateRepo) PruneExpired(context.Context, time.Time) (int64, error) { return 0, f.err }

func TestStateStore_StorageErrorRedaction(t *testing.T) {
	ring := newTestKeyRing(t, testTokensKeyHexV1)
	st, err := NewStateStore(failingStateRepo{err: errors.New("postgres down: secret-backend-detail")}, ring)
	if err != nil {
		t.Fatalf("NewStateStore: %v", err)
	}
	putErr := st.Put(context.Background(), "state-fail-secret-key", ssooidc.Pending{
		IDP:          "okta",
		ClientSecret: "never-leak-this-secret",
		Verifier:     "never-leak-this-verifier",
	})
	if !errors.Is(putErr, ssooidc.ErrProviderUnavailable) {
		t.Fatalf("Put err = %v, want ErrProviderUnavailable", putErr)
	}
	for _, secret := range []string{"state-fail-secret-key", "never-leak-this-secret", "never-leak-this-verifier", "secret-backend-detail"} {
		if strings.Contains(putErr.Error(), secret) {
			t.Fatalf("Put error leaked %q: %v", secret, putErr)
		}
	}
	_, ok, takeErr := st.Take(context.Background(), "state-fail-secret-key", time.Now())
	if ok || !errors.Is(takeErr, ssooidc.ErrProviderUnavailable) {
		t.Fatalf("Take err = (%v, %v), want (false, ErrProviderUnavailable)", ok, takeErr)
	}
	if strings.Contains(takeErr.Error(), "state-fail-secret-key") || strings.Contains(takeErr.Error(), "secret-backend-detail") {
		t.Fatalf("Take error leaked sensitive detail: %v", takeErr)
	}
}

type fakeOIDCServer struct {
	issuer   string
	clientID string
	idToken  string
	jwks     []byte
	client   *http.Client

	mu       sync.Mutex
	verifier string
	secret   string
}

func newFakeOIDCServer(t *testing.T, issuer, clientID, nonce string, now time.Time) *fakeOIDCServer {
	t.Helper()
	priv, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatalf("rsa.GenerateKey: %v", err)
	}
	const kid = "test-kid-1"
	nB64 := base64.RawURLEncoding.EncodeToString(priv.PublicKey.N.Bytes())
	eB64 := base64.RawURLEncoding.EncodeToString(big.NewInt(int64(priv.PublicKey.E)).Bytes())
	jwksBytes, err := json.Marshal(map[string]any{
		"keys": []map[string]any{{
			"kty": "RSA",
			"alg": "RS256",
			"use": "sig",
			"kid": kid,
			"n":   nB64,
			"e":   eB64,
		}},
	})
	if err != nil {
		t.Fatalf("marshal jwks: %v", err)
	}

	idToken := signTestRS256JWT(t, priv, kid, map[string]any{
		"iss":            issuer,
		"sub":            "user-ac3",
		"aud":            clientID,
		"iat":            now.Unix(),
		"exp":            now.Add(15 * time.Minute).Unix(),
		"nonce":          nonce,
		"email":          "owner@acme.test",
		"email_verified": true,
		"groups":         []string{"admins"},
	})

	f := &fakeOIDCServer{
		issuer:   issuer,
		clientID: clientID,
		idToken:  idToken,
		jwks:     jwksBytes,
	}
	srv := httptest.NewServer(http.HandlerFunc(f.serve))
	t.Cleanup(srv.Close)

	dest, err := url.Parse(srv.URL)
	if err != nil {
		t.Fatalf("parse srv url: %v", err)
	}
	host, err := url.Parse(issuer)
	if err != nil {
		t.Fatalf("parse issuer: %v", err)
	}
	f.client = &http.Client{
		Timeout: 5 * time.Second,
		Transport: hostRewriteTransport{
			expectedHost: host.Host,
			dest:         dest,
		},
	}
	return f
}

func (f *fakeOIDCServer) serve(w http.ResponseWriter, r *http.Request) {
	switch r.URL.Path {
	case "/.well-known/openid-configuration":
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]string{
			"issuer":                 f.issuer,
			"authorization_endpoint": f.issuer + "/authorize",
			"token_endpoint":         f.issuer + "/token",
			"jwks_uri":               f.issuer + "/keys",
		})
	case "/keys":
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write(f.jwks)
	case "/token":
		if err := r.ParseForm(); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		_, secret, _ := r.BasicAuth()
		f.mu.Lock()
		f.verifier = r.Form.Get("code_verifier")
		f.secret = secret
		f.mu.Unlock()
		if r.Form.Get("code") != "code-1" || r.Form.Get("code_verifier") == "" {
			http.Error(w, "invalid code or verifier", http.StatusBadRequest)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]string{
			"access_token": "at-" + hex.EncodeToString([]byte("test")),
			"token_type":   "Bearer",
			"id_token":     f.idToken,
		})
	default:
		http.NotFound(w, r)
	}
}

func (f *fakeOIDCServer) exchanged() (verifier, secret string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.verifier, f.secret
}

type hostRewriteTransport struct {
	expectedHost string
	dest         *url.URL
}

func (rt hostRewriteTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	if req.URL.Host != rt.expectedHost {
		return nil, fmt.Errorf("unexpected host %s", req.URL.Host)
	}
	out := req.Clone(req.Context())
	u := *out.URL
	u.Scheme, u.Host = rt.dest.Scheme, rt.dest.Host
	out.URL, out.Host = &u, rt.dest.Host
	return http.DefaultTransport.RoundTrip(out)
}

func signTestRS256JWT(t *testing.T, priv *rsa.PrivateKey, kid string, claims map[string]any) string {
	t.Helper()
	hdrBytes, err := json.Marshal(map[string]string{"alg": "RS256", "typ": "JWT", "kid": kid})
	if err != nil {
		t.Fatalf("marshal jwt header: %v", err)
	}
	payBytes, err := json.Marshal(claims)
	if err != nil {
		t.Fatalf("marshal jwt payload: %v", err)
	}
	signingInput := base64.RawURLEncoding.EncodeToString(hdrBytes) + "." + base64.RawURLEncoding.EncodeToString(payBytes)
	sum := sha256.Sum256([]byte(signingInput))
	sig, err := rsa.SignPKCS1v15(rand.Reader, priv, crypto.SHA256, sum[:])
	if err != nil {
		t.Fatalf("rsa.SignPKCS1v15: %v", err)
	}
	return signingInput + "." + base64.RawURLEncoding.EncodeToString(sig)
}

func TestCR023_PlatformSecretsRuntimeGoogleOIDCResolutionAndReconciliation(t *testing.T) {
	ctx := context.Background()
	cs, acmeID, _ := openTestCoreStore(t)

	// Configure fallback ports.Secrets with env credentials so we verify KMS
	// platform_secrets takes precedence at runtime and revoking reverts cleanly.
	memSecrets := fakes.NewMemorySecrets()
	const fallbackEnvClientID = "fallback-env-google-client-id"
	const fallbackEnvSecret = "fallback-env-google-secret-111"
	const vaultSecretV1 = "vault-google-secret-v1-222"
	const vaultSecretV2 = "vault-google-secret-v2-333"
	const vaultClientID = "999888777.apps.googleusercontent.com"

	if err := memSecrets.Put(ctx, "env:HUGO_GOOGLE_OIDC_CLIENT_ID", fallbackEnvClientID); err != nil {
		t.Fatalf("memSecrets.Put client_id: %v", err)
	}
	if err := memSecrets.Put(ctx, "env:HUGO_GOOGLE_OIDC_CLIENT_SECRET", fallbackEnvSecret); err != nil {
		t.Fatalf("memSecrets.Put secret: %v", err)
	}

	var logBuf bytes.Buffer
	logger := slog.New(slog.NewJSONHandler(&logBuf, &slog.HandlerOptions{Level: slog.LevelDebug}))
	provStore, err := NewStoreFromCore(cs, memSecrets, WithLogger(logger))
	if err != nil {
		t.Fatalf("NewStoreFromCore: %v", err)
	}

	acctCtx := ports.WithAccount(ctx, acmeID)
	googleProv, err := provStore.Put(acctCtx, provider.Provider{
		IDP:          "google",
		Issuer:       CanonicalGoogleIssuer,
		ClientID:     "initial-google-client-id",
		RedirectURIs: []string{"https://hugoai.smldev.net/api/v1/auth/sso/callback"},
		SecretRef:    "",
		Enabled:      true,
	})
	if err != nil {
		t.Fatalf("provStore.Put google: %v", err)
	}

	// Before platform_secrets is populated, fallback env secret resolves cleanly.
	gotFallback, err := provStore.ResolveSecret(ctx, "env:HUGO_GOOGLE_OIDC_CLIENT_SECRET")
	if err != nil || gotFallback != fallbackEnvSecret {
		t.Fatalf("ResolveSecret(fallback) = (%q, %v), want (%q, nil)", gotFallback, err, fallbackEnvSecret)
	}

	// Wire a dynamic platform_secrets resolver (matching platformsvc.Service.ResolveSecretByName).
	vaultValues := map[string]string{
		GoogleOIDCClientIDSecretName: vaultClientID,
		GoogleOIDCClientSecretName:   vaultSecretV1,
	}
	provStore.SetPlatformSecretResolver(func(_ context.Context, name string) (string, error) {
		if v, ok := vaultValues[name]; ok {
			return v, nil
		}
		return "", ports.ErrNotFound
	})

	// 1. EnabledByIDP overlays HUGO_GOOGLE_OIDC_CLIENT_ID and binds internal
	// platformGoogleOIDCSecretRef for canonical Google provider; ssokit's
	// ResolveSecret(ctx, enabled.SecretRef) resolves the active KMS secret.
	enabled, err := provStore.EnabledByIDP(context.Background(), "google")
	if err != nil {
		t.Fatalf("EnabledByIDP(google): %v", err)
	}
	if enabled.ClientID != vaultClientID {
		t.Fatalf("EnabledByIDP ClientID = %q, want %q", enabled.ClientID, vaultClientID)
	}
	if enabled.SecretRef != platformGoogleOIDCSecretRef {
		t.Fatalf("EnabledByIDP SecretRef = %q, want %q", enabled.SecretRef, platformGoogleOIDCSecretRef)
	}
	gotKMS, err := provStore.ResolveSecret(ctx, enabled.SecretRef)
	if err != nil || gotKMS != vaultSecretV1 {
		t.Fatalf("ResolveSecret(platform ref) = (%q, %v), want (%q, nil)", gotKMS, err, vaultSecretV1)
	}

	// ResolveProviderSecret also resolves KMS first for canonical Google refs.
	for _, ref := range []string{
		"",
		"env:HUGO_GOOGLE_OIDC_CLIENT_SECRET",
		"gsm:hugo-google-oidc-client-secret",
		"gsm:projects/hugo-517401/secrets/hugo-google-oidc-client-secret/versions/latest",
	} {
		candidate := googleProv
		candidate.SecretRef = ref
		got, rErr := provStore.ResolveProviderSecret(ctx, candidate)
		if rErr != nil || got != vaultSecretV1 {
			t.Fatalf("ResolveProviderSecret(ref=%q) = (%q, %v), want (%q, nil)", ref, got, rErr, vaultSecretV1)
		}
	}

	// 2. Rotating the secret takes effect immediately without restart.
	vaultValues[GoogleOIDCClientSecretName] = vaultSecretV2
	gotRotated, err := provStore.ResolveSecret(ctx, enabled.SecretRef)
	if err != nil || gotRotated != vaultSecretV2 {
		t.Fatalf("ResolveSecret(after rotate) = (%q, %v), want (%q, nil)", gotRotated, err, vaultSecretV2)
	}

	// 3. ReconcileGoogleOIDC updates oidc_providers.client_id in DB.
	if err := provStore.ReconcileGoogleOIDC(ctx, GoogleOIDCReconcileOptions{
		SecretName: GoogleOIDCClientIDSecretName,
	}); err != nil {
		t.Fatalf("ReconcileGoogleOIDC(create): %v", err)
	}
	persisted, err := provStore.Get(acctCtx, googleProv.ID)
	if err != nil {
		t.Fatalf("provStore.Get: %v", err)
	}
	if persisted.ClientID != vaultClientID {
		t.Fatalf("persisted ClientID = %q, want %q", persisted.ClientID, vaultClientID)
	}

	// 4. Revoking from platform_secrets with valid external fallback reverts
	// client_id and secret_ref cleanly while keeping Google enabled.
	delete(vaultValues, GoogleOIDCClientIDSecretName)
	delete(vaultValues, GoogleOIDCClientSecretName)
	if err := provStore.ReconcileGoogleOIDC(ctx, GoogleOIDCReconcileOptions{
		SecretName: GoogleOIDCClientSecretName,
		Revoked:    true,
	}); err != nil {
		t.Fatalf("ReconcileGoogleOIDC(revoke with fallback): %v", err)
	}
	reverted, err := provStore.Get(acctCtx, googleProv.ID)
	if err != nil {
		t.Fatalf("provStore.Get(reverted): %v", err)
	}
	if !reverted.Enabled {
		t.Fatal("expected canonical Google provider to stay enabled when external fallback exists")
	}
	if reverted.ClientID != fallbackEnvClientID {
		t.Fatalf("reverted ClientID = %q, want %q", reverted.ClientID, fallbackEnvClientID)
	}
	if reverted.SecretRef != "env:HUGO_GOOGLE_OIDC_CLIENT_SECRET" {
		t.Fatalf("reverted SecretRef = %q, want env:HUGO_GOOGLE_OIDC_CLIENT_SECRET", reverted.SecretRef)
	}
	enabledAfterRevoke, err := provStore.EnabledByIDP(context.Background(), "google")
	if err != nil {
		t.Fatalf("EnabledByIDP(after revoke): %v", err)
	}
	gotAfterRevoke, err := provStore.ResolveSecret(ctx, enabledAfterRevoke.SecretRef)
	if err != nil || gotAfterRevoke != fallbackEnvSecret {
		t.Fatalf("ResolveSecret(after revoke) = (%q, %v), want (%q, nil)", gotAfterRevoke, err, fallbackEnvSecret)
	}

	// 5. Zero plaintext secrets ever logged.
	logged := logBuf.String()
	for _, forbidden := range []string{fallbackEnvSecret, vaultSecretV1, vaultSecretV2} {
		if strings.Contains(logged, forbidden) {
			t.Fatalf("auth/providers logs leaked client secret %q", forbidden)
		}
	}
}

func TestCR023_TenantCustomIssuerCannotExfiltratePlatformSecrets(t *testing.T) {
	ctx := context.Background()
	cs, acmeID, _ := openTestCoreStore(t)

	// Empty ports.Secrets so any secret resolution could ONLY succeed by
	// improperly reading platform_secrets.
	memSecrets := fakes.NewMemorySecrets()
	provStore, err := NewStoreFromCore(cs, memSecrets)
	if err != nil {
		t.Fatalf("NewStoreFromCore: %v", err)
	}

	const sensitiveGoogleSecret = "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-exfiltrate"
	const sensitiveBootstrapPassword = "super-secret-bootstrap-admin-password-never-exfiltrate"
	resolverCalls := 0
	provStore.SetPlatformSecretResolver(func(_ context.Context, name string) (string, error) {
		resolverCalls++
		switch name {
		case GoogleOIDCClientSecretName:
			return sensitiveGoogleSecret, nil
		case "HUGO_BOOTSTRAP_ADMIN_PASSWORD":
			return sensitiveBootstrapPassword, nil
		default:
			return "", ports.ErrNotFound
		}
	})

	acctCtx := ports.WithAccount(ctx, acmeID)

	// 1. Store.Put rejects the internal platform: scheme so tenant callers
	// cannot persist platformGoogleOIDCSecretRef.
	if _, err := provStore.Put(acctCtx, provider.Provider{
		IDP:          "attacker-platform",
		Issuer:       "https://attacker.example",
		ClientID:     "attacker-client",
		RedirectURIs: []string{"https://hugo.localtest.me/api/v1/auth/sso/callback"},
		SecretRef:    platformGoogleOIDCSecretRef,
		Enabled:      true,
	}); !errors.Is(err, ports.ErrInvalidSecretRef) {
		t.Fatalf("Put(platform: ref) err = %v, want ErrInvalidSecretRef", err)
	}

	// 2. Tenant provider with custom issuer referencing platform secret names
	// (including HUGO_GOOGLE_OIDC_CLIENT_SECRET and HUGO_BOOTSTRAP_ADMIN_PASSWORD)
	// MUST NEVER invoke platformSecretResolver or resolve platform_secrets.
	attackCases := []struct {
		name      string
		idp       string
		issuer    string
		secretRef string
	}{
		{
			name:      "custom_idp_env_google_secret",
			idp:       "attacker-oidc-1",
			issuer:    "https://attacker.example",
			secretRef: "env:HUGO_GOOGLE_OIDC_CLIENT_SECRET",
		},
		{
			name:      "custom_idp_env_bootstrap_password",
			idp:       "attacker-oidc-2",
			issuer:    "https://attacker.example",
			secretRef: "env:HUGO_BOOTSTRAP_ADMIN_PASSWORD",
		},
		{
			name:      "custom_idp_gsm_google_secret",
			idp:       "attacker-oidc-3",
			issuer:    "https://attacker.example",
			secretRef: "gsm:hugo-google-oidc-client-secret",
		},
		{
			name:      "google_idp_spoofed_fake_suffix_issuer",
			idp:       "google",
			issuer:    "https://attacker.example/fake/idp/google",
			secretRef: "env:HUGO_GOOGLE_OIDC_CLIENT_SECRET",
		},
	}

	for _, tc := range attackCases {
		t.Run(tc.name, func(t *testing.T) {
			resolverCalls = 0
			saved, putErr := provStore.Put(acctCtx, provider.Provider{
				IDP:          tc.idp,
				Issuer:       tc.issuer,
				ClientID:     "attacker-client-id",
				RedirectURIs: []string{"https://hugo.localtest.me/api/v1/auth/sso/callback"},
				SecretRef:    tc.secretRef,
				Enabled:      true,
			})
			if putErr != nil {
				t.Fatalf("Put(%s): %v", tc.name, putErr)
			}
			t.Cleanup(func() { _ = provStore.Delete(acctCtx, saved.ID) })

			enabled, eErr := provStore.EnabledByIDP(context.Background(), tc.idp)
			if eErr != nil {
				t.Fatalf("EnabledByIDP(%s): %v", tc.idp, eErr)
			}
			if enabled.SecretRef == platformGoogleOIDCSecretRef {
				t.Fatalf("EnabledByIDP(%s) emitted internal platformGoogleOIDCSecretRef for custom issuer %q", tc.idp, tc.issuer)
			}

			if got, sErr := provStore.ResolveSecret(ctx, enabled.SecretRef); !errors.Is(sErr, ErrSecretResolution) || got != "" {
				t.Fatalf("ResolveSecret(%s) = (%q, %v), want (\"\", ErrSecretResolution)", tc.name, got, sErr)
			}
			if got, pErr := provStore.ResolveProviderSecret(ctx, enabled); !errors.Is(pErr, ErrSecretResolution) || got != "" {
				t.Fatalf("ResolveProviderSecret(%s) = (%q, %v), want (\"\", ErrSecretResolution)", tc.name, got, pErr)
			}
			// Even forging platformGoogleOIDCSecretRef on a non-Google provider must be refused.
			forged := enabled
			forged.SecretRef = platformGoogleOIDCSecretRef
			if got, fErr := provStore.ResolveProviderSecret(ctx, forged); !errors.Is(fErr, ErrSecretResolution) || got != "" {
				t.Fatalf("ResolveProviderSecret(forged %s) = (%q, %v), want (\"\", ErrSecretResolution)", tc.name, got, fErr)
			}
			if resolverCalls != 0 {
				t.Fatalf("platformSecretResolver was invoked %d time(s) for untrusted provider %s, want 0", resolverCalls, tc.name)
			}
		})
	}
}

func TestCR023_ReconcileGoogleOIDCRevokeDisablesWithoutFallbackAndPreservesCustomIssuers(t *testing.T) {
	ctx := context.Background()
	cs, acmeID, globexID := openTestCoreStore(t)

	// Empty external ports.Secrets (no external env/GSM fallback for Google OIDC).
	memSecrets := fakes.NewMemorySecrets()
	provStore, err := NewStoreFromCore(cs, memSecrets)
	if err != nil {
		t.Fatalf("NewStoreFromCore: %v", err)
	}

	vaultValues := map[string]string{
		GoogleOIDCClientIDSecretName: "kms-google-client-id-001",
		GoogleOIDCClientSecretName:   "kms-google-secret-001",
	}
	provStore.SetPlatformSecretResolver(func(_ context.Context, name string) (string, error) {
		if v, ok := vaultValues[name]; ok {
			return v, nil
		}
		return "", ports.ErrNotFound
	})

	acmeCtx := ports.WithAccount(ctx, acmeID)
	globexCtx := ports.WithAccount(ctx, globexID)

	// Canonical platform Google provider row in acme (starts with blank secret_ref).
	canonicalGoogle, err := provStore.Put(acmeCtx, provider.Provider{
		IDP:          "google",
		Issuer:       CanonicalGoogleIssuer,
		ClientID:     "old-google-client-id",
		RedirectURIs: []string{"https://hugoai.smldev.net/api/v1/auth/sso/callback"},
		SecretRef:    "",
		Enabled:      true,
	})
	if err != nil {
		t.Fatalf("Put canonical google: %v", err)
	}

	// Admin-disabled canonical Google row in globex (enabled=false without
	// revoked sentinel) MUST stay disabled even when secrets are recreated.
	adminDisabledGoogle, err := provStore.Put(globexCtx, provider.Provider{
		IDP:          "google",
		Issuer:       CanonicalGoogleIssuer,
		ClientID:     "admin-disabled-client-id",
		RedirectURIs: []string{"https://globex.example/api/v1/auth/sso/callback"},
		SecretRef:    "",
		Enabled:      false,
	})
	if err != nil {
		t.Fatalf("Put admin-disabled canonical google: %v", err)
	}

	// Custom-issuer tenant row with idp="google" (disabled so duplicate enabled idp check passes)
	// MUST NEVER be touched by ReconcileGoogleOIDC.
	customIssuerGoogle, err := provStore.Put(globexCtx, provider.Provider{
		IDP:          "google",
		Issuer:       "https://tenant-custom-idp.example",
		ClientID:     "tenant-custom-client-id",
		RedirectURIs: []string{"https://tenant.example/callback"},
		SecretRef:    "env:TENANT_CUSTOM_SECRET",
		Enabled:      false,
	})
	if err != nil {
		t.Fatalf("Put custom issuer google: %v", err)
	}

	// 1. Create -> Reconcile updates canonical client_id, does NOT write an
	// unresolvable env: ref, and leaves custom-issuer and admin-disabled rows untouched.
	if err := provStore.ReconcileGoogleOIDC(ctx, GoogleOIDCReconcileOptions{
		SecretName: GoogleOIDCClientSecretName,
	}); err != nil {
		t.Fatalf("ReconcileGoogleOIDC(create): %v", err)
	}

	gotCanonical, err := provStore.Get(acmeCtx, canonicalGoogle.ID)
	if err != nil {
		t.Fatalf("Get canonical: %v", err)
	}
	if !gotCanonical.Enabled || gotCanonical.ClientID != "kms-google-client-id-001" {
		t.Fatalf("canonical after create = %+v, want enabled=true client_id=kms-google-client-id-001", gotCanonical)
	}
	if gotCanonical.SecretRef != "" {
		t.Fatalf("canonical SecretRef after create without env fallback = %q, want empty", gotCanonical.SecretRef)
	}

	gotCustom, err := provStore.Get(globexCtx, customIssuerGoogle.ID)
	if err != nil {
		t.Fatalf("Get custom: %v", err)
	}
	if gotCustom.ClientID != "tenant-custom-client-id" || gotCustom.SecretRef != "env:TENANT_CUSTOM_SECRET" {
		t.Fatalf("custom-issuer row was modified by ReconcileGoogleOIDC: %+v", gotCustom)
	}

	// 2. Revoke HUGO_GOOGLE_OIDC_CLIENT_SECRET with no external fallback:
	// canonical Google row is disabled (enabled=false) with the internal
	// revoked sentinel in DB (stripped from Get DTOs); EnabledByIDP returns ErrNotFound.
	delete(vaultValues, GoogleOIDCClientSecretName)
	if err := provStore.ReconcileGoogleOIDC(ctx, GoogleOIDCReconcileOptions{
		SecretName: GoogleOIDCClientSecretName,
		Revoked:    true,
	}); err != nil {
		t.Fatalf("ReconcileGoogleOIDC(revoke): %v", err)
	}

	afterRevoke, err := provStore.Get(acmeCtx, canonicalGoogle.ID)
	if err != nil {
		t.Fatalf("Get canonical after revoke: %v", err)
	}
	if afterRevoke.Enabled {
		t.Fatal("expected canonical Google provider to be disabled after secret revoke without fallback")
	}
	if afterRevoke.SecretRef != "" {
		t.Fatalf("expected stripped empty SecretRef on Get after revoke, got %q", afterRevoke.SecretRef)
	}
	if _, err := provStore.EnabledByIDP(context.Background(), "google"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("EnabledByIDP(google) after revoke = %v, want ErrNotFound", err)
	}

	// 3. Re-creating HUGO_GOOGLE_OIDC_CLIENT_SECRET via CreateSecret + ReconcileGoogleOIDC
	// restores enabled=true on the revocation-paused canonical row while leaving
	// the admin-disabled canonical row and custom-issuer row untouched.
	const recreatedSecret = "kms-google-secret-recreated-002"
	vaultValues[GoogleOIDCClientSecretName] = recreatedSecret
	if err := provStore.ReconcileGoogleOIDC(ctx, GoogleOIDCReconcileOptions{
		SecretName: GoogleOIDCClientSecretName,
		Revoked:    false,
	}); err != nil {
		t.Fatalf("ReconcileGoogleOIDC(recreate): %v", err)
	}

	afterRecreate, err := provStore.Get(acmeCtx, canonicalGoogle.ID)
	if err != nil {
		t.Fatalf("Get canonical after recreate: %v", err)
	}
	if !afterRecreate.Enabled {
		t.Fatal("expected revocation-paused canonical Google provider to be re-enabled after secret recreation")
	}
	if afterRecreate.SecretRef != "" {
		t.Fatalf("expected clean empty DB SecretRef after KMS recreate without external fallback, got %q", afterRecreate.SecretRef)
	}
	enabledAfterRecreate, err := provStore.EnabledByIDP(context.Background(), "google")
	if err != nil {
		t.Fatalf("EnabledByIDP(google) after recreate: %v", err)
	}
	if enabledAfterRecreate.ID != canonicalGoogle.ID {
		t.Fatalf("EnabledByIDP returned ID %q, want %q", enabledAfterRecreate.ID, canonicalGoogle.ID)
	}
	gotRecreated, err := provStore.ResolveSecret(ctx, enabledAfterRecreate.SecretRef)
	if err != nil || gotRecreated != recreatedSecret {
		t.Fatalf("ResolveSecret after recreate = (%q, %v), want (%q, nil)", gotRecreated, err, recreatedSecret)
	}

	// Admin-disabled canonical row MUST remain disabled and unmodified.
	gotAdminDisabled, err := provStore.Get(globexCtx, adminDisabledGoogle.ID)
	if err != nil {
		t.Fatalf("Get admin-disabled canonical: %v", err)
	}
	if gotAdminDisabled.Enabled {
		t.Fatal("admin-disabled canonical Google row was improperly re-enabled by ReconcileGoogleOIDC")
	}
	if gotAdminDisabled.ClientID != "admin-disabled-client-id" {
		t.Fatalf("admin-disabled canonical row ClientID modified to %q, want admin-disabled-client-id", gotAdminDisabled.ClientID)
	}

	// 4. Revoking HUGO_GOOGLE_OIDC_CLIENT_ID without fallback pauses the row,
	// and re-creating it restores enabled=true with the new client_id.
	delete(vaultValues, GoogleOIDCClientIDSecretName)
	if err := provStore.ReconcileGoogleOIDC(ctx, GoogleOIDCReconcileOptions{
		SecretName: GoogleOIDCClientIDSecretName,
		Revoked:    true,
	}); err != nil {
		t.Fatalf("ReconcileGoogleOIDC(revoke client_id): %v", err)
	}
	afterClientIDRevoke, err := provStore.Get(acmeCtx, canonicalGoogle.ID)
	if err != nil {
		t.Fatalf("Get after client_id revoke: %v", err)
	}
	if afterClientIDRevoke.Enabled {
		t.Fatal("expected canonical Google provider to be disabled after client_id revoke without fallback")
	}
	// Re-running secret reconcile while client_id is still absent must NOT re-enable.
	if err := provStore.ReconcileGoogleOIDC(ctx, GoogleOIDCReconcileOptions{
		SecretName: GoogleOIDCClientSecretName,
	}); err != nil {
		t.Fatalf("ReconcileGoogleOIDC(secret while client_id missing): %v", err)
	}
	stillPaused, err := provStore.Get(acmeCtx, canonicalGoogle.ID)
	if err != nil {
		t.Fatalf("Get stillPaused: %v", err)
	}
	if stillPaused.Enabled {
		t.Fatal("expected provider paused by client_id revoke to stay disabled until client_id is restored")
	}
	vaultValues[GoogleOIDCClientIDSecretName] = "kms-google-client-id-002"
	if err := provStore.ReconcileGoogleOIDC(ctx, GoogleOIDCReconcileOptions{
		SecretName: GoogleOIDCClientIDSecretName,
	}); err != nil {
		t.Fatalf("ReconcileGoogleOIDC(recreate client_id): %v", err)
	}
	restoredClientID, err := provStore.Get(acmeCtx, canonicalGoogle.ID)
	if err != nil {
		t.Fatalf("Get restoredClientID: %v", err)
	}
	if !restoredClientID.Enabled || restoredClientID.ClientID != "kms-google-client-id-002" {
		t.Fatalf("restoredClientID = %+v, want enabled=true client_id=kms-google-client-id-002", restoredClientID)
	}

	// Custom-issuer row is still completely untouched throughout the full lifecycle.
	gotCustomAfter, err := provStore.Get(globexCtx, customIssuerGoogle.ID)
	if err != nil {
		t.Fatalf("Get custom after lifecycle: %v", err)
	}
	if gotCustomAfter.ClientID != "tenant-custom-client-id" || gotCustomAfter.SecretRef != "env:TENANT_CUSTOM_SECRET" {
		t.Fatalf("custom-issuer row was modified during lifecycle: %+v", gotCustomAfter)
	}
}

func TestCR023_CanonicalGoogleCustomSecretIDsJSONHonorsKMSOverrideFirst(t *testing.T) {
	ctx := context.Background()
	cs, acmeID, _ := openTestCoreStore(t)

	const (
		customGSMSecretID = "prod-custom-google-oauth-secret"
		customGSMRef      = "gsm:" + customGSMSecretID
		customGSMValue    = "GOCSPX-custom-gsm-fallback-value"
		kmsOverrideValue  = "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"
	)

	memSecrets := fakes.NewMemorySecrets()
	if err := memSecrets.Put(ctx, customGSMRef, customGSMValue); err != nil {
		t.Fatalf("memSecrets.Put custom gsm: %v", err)
	}

	provStore, err := NewStoreFromCore(cs, memSecrets)
	if err != nil {
		t.Fatalf("NewStoreFromCore: %v", err)
	}

	vaultValues := map[string]string{}
	resolverCalls := 0
	provStore.SetPlatformSecretResolver(func(_ context.Context, name string) (string, error) {
		resolverCalls++
		if v, ok := vaultValues[name]; ok {
			return v, nil
		}
		return "", ports.ErrNotFound
	})

	acctCtx := ports.WithAccount(ctx, acmeID)
	googleProv, err := provStore.Put(acctCtx, provider.Provider{
		IDP:          "google",
		Issuer:       CanonicalGoogleIssuer,
		ClientID:     "custom-gsm-client-id",
		RedirectURIs: []string{"https://hugoai.smldev.net/api/v1/auth/sso/callback"},
		SecretRef:    "",
		Enabled:      true,
	})
	if err != nil {
		t.Fatalf("Put canonical google: %v", err)
	}

	secretIDs := map[string]string{
		GoogleOIDCClientSecretName: customGSMSecretID,
	}

	// 1. Without an active KMS secret, ReconcileGoogleOIDC writes the custom
	// HUGO_SECRET_IDS_JSON gsm: ref and both EnabledByIDP and ResolveProviderSecret
	// fall back to the custom GSM secret.
	if err := provStore.ReconcileGoogleOIDC(ctx, GoogleOIDCReconcileOptions{
		SecretName: GoogleOIDCClientSecretName,
		SecretIDs:  secretIDs,
	}); err != nil {
		t.Fatalf("ReconcileGoogleOIDC(custom gsm): %v", err)
	}
	persisted, err := provStore.Get(acctCtx, googleProv.ID)
	if err != nil {
		t.Fatalf("Get canonical google: %v", err)
	}
	if persisted.SecretRef != customGSMRef {
		t.Fatalf("persisted SecretRef = %q, want %q", persisted.SecretRef, customGSMRef)
	}
	enabledFallback, err := provStore.EnabledByIDP(context.Background(), "google")
	if err != nil {
		t.Fatalf("EnabledByIDP(fallback): %v", err)
	}
	if enabledFallback.SecretRef != customGSMRef {
		t.Fatalf("EnabledByIDP(fallback) SecretRef = %q, want %q", enabledFallback.SecretRef, customGSMRef)
	}
	gotFallback, err := provStore.ResolveProviderSecret(ctx, persisted)
	if err != nil || gotFallback != customGSMValue {
		t.Fatalf("ResolveProviderSecret(fallback) = (%q, %v), want (%q, nil)", gotFallback, err, customGSMValue)
	}

	// 2. When an active KMS HUGO_GOOGLE_OIDC_CLIENT_SECRET is stored in
	// platform_secrets, both EnabledByIDP -> ResolveSecret and
	// ResolveProviderSecret MUST resolve the KMS value first even though the
	// canonical row holds a custom HUGO_SECRET_IDS_JSON gsm: secret_ref.
	vaultValues[GoogleOIDCClientSecretName] = kmsOverrideValue

	enabledKMS, err := provStore.EnabledByIDP(context.Background(), "google")
	if err != nil {
		t.Fatalf("EnabledByIDP(kms override): %v", err)
	}
	if enabledKMS.SecretRef != platformGoogleOIDCSecretRef {
		t.Fatalf("EnabledByIDP(kms override) SecretRef = %q, want %q", enabledKMS.SecretRef, platformGoogleOIDCSecretRef)
	}
	gotViaEnabled, err := provStore.ResolveSecret(ctx, enabledKMS.SecretRef)
	if err != nil || gotViaEnabled != kmsOverrideValue {
		t.Fatalf("ResolveSecret(enabledKMS) = (%q, %v), want (%q, nil)", gotViaEnabled, err, kmsOverrideValue)
	}
	gotViaProvider, err := provStore.ResolveProviderSecret(ctx, persisted)
	if err != nil || gotViaProvider != kmsOverrideValue {
		t.Fatalf("ResolveProviderSecret(custom gsm row with kms active) = (%q, %v), want (%q, nil)", gotViaProvider, err, kmsOverrideValue)
	}

	// 3. A custom-issuer tenant provider referencing the same custom gsm: ref
	// MUST NEVER invoke platformSecretResolver or receive kmsOverrideValue.
	resolverCalls = 0
	tenantCustomProv := provider.Provider{
		ID:           "tenant-evil-custom-gsm",
		Org:          acmeID,
		IDP:          "evil-idp",
		Issuer:       "https://attacker.example",
		ClientID:     "attacker-client",
		RedirectURIs: []string{"https://hugoai.smldev.net/api/v1/auth/sso/callback"},
		SecretRef:    customGSMRef,
		Enabled:      true,
	}
	gotTenant, err := provStore.ResolveProviderSecret(ctx, tenantCustomProv)
	if err != nil || gotTenant != customGSMValue {
		t.Fatalf("ResolveProviderSecret(tenant custom issuer) = (%q, %v), want (%q, nil)", gotTenant, err, customGSMValue)
	}
	if resolverCalls != 0 {
		t.Fatalf("platformSecretResolver invoked %d time(s) for custom-issuer provider, want 0", resolverCalls)
	}
}

func TestCR023_ClientIDRevokePreservesCustomProviderSecretRefAcrossRecovery(t *testing.T) {
	ctx := context.Background()
	cs, acmeID, _ := openTestCoreStore(t)

	const (
		customSecretRef   = "gsm:custom-google-secret"
		customSecretValue = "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t"
	)

	memSecrets := fakes.NewMemorySecrets()
	if err := memSecrets.Put(ctx, customSecretRef, customSecretValue); err != nil {
		t.Fatalf("memSecrets.Put custom ref: %v", err)
	}

	provStore, err := NewStoreFromCore(cs, memSecrets)
	if err != nil {
		t.Fatalf("NewStoreFromCore: %v", err)
	}

	// Only CLIENT_ID is managed in platform_secrets; CLIENT_SECRET comes from
	// the provider row's own custom `gsm:custom-google-secret` ref (no KMS
	// secret and no HUGO_SECRET_IDS_JSON fallback).
	vaultValues := map[string]string{
		GoogleOIDCClientIDSecretName: "kms-client-id-initial",
	}
	provStore.SetPlatformSecretResolver(func(_ context.Context, name string) (string, error) {
		if v, ok := vaultValues[name]; ok {
			return v, nil
		}
		return "", ports.ErrNotFound
	})

	acctCtx := ports.WithAccount(ctx, acmeID)
	googleProv, err := provStore.Put(acctCtx, provider.Provider{
		IDP:          "google",
		Issuer:       CanonicalGoogleIssuer,
		ClientID:     "kms-client-id-initial",
		RedirectURIs: []string{"https://hugoai.smldev.net/api/v1/auth/sso/callback"},
		SecretRef:    customSecretRef,
		Enabled:      true,
	})
	if err != nil {
		t.Fatalf("Put canonical google: %v", err)
	}

	// 1. Revoke HUGO_GOOGLE_OIDC_CLIENT_ID without external fallback -> pauses
	// the canonical row while preserving `gsm:custom-google-secret` inside the
	// wrapped sentinel (unwrapped on Get).
	delete(vaultValues, GoogleOIDCClientIDSecretName)
	if err := provStore.ReconcileGoogleOIDC(ctx, GoogleOIDCReconcileOptions{
		SecretName: GoogleOIDCClientIDSecretName,
		Revoked:    true,
	}); err != nil {
		t.Fatalf("ReconcileGoogleOIDC(revoke client_id): %v", err)
	}

	paused, err := provStore.Get(acctCtx, googleProv.ID)
	if err != nil {
		t.Fatalf("Get paused: %v", err)
	}
	if paused.Enabled {
		t.Fatal("expected canonical Google provider to be paused after client_id revoke")
	}
	if paused.SecretRef != customSecretRef {
		t.Fatalf("Get while paused returned SecretRef = %q, want unwrapped %q", paused.SecretRef, customSecretRef)
	}
	if _, err := provStore.EnabledByIDP(context.Background(), "google"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("EnabledByIDP while paused = %v, want ErrNotFound", err)
	}

	// Verify raw DB column stores wrapped sentinel without double-wrapping.
	var rawRow corestore.OIDCProvider
	if err := cs.DB().WithContext(ctx).Table(oidcProvidersTable).Where("id = ?", googleProv.ID).First(&rawRow).Error; err != nil {
		t.Fatalf("read raw paused row: %v", err)
	}
	wantRaw := wrapRevokedSecretRef(customSecretRef, true)
	if rawRow.SecretRef == nil || *rawRow.SecretRef != wantRaw {
		t.Fatalf("raw DB secret_ref = %v, want %q", rawRow.SecretRef, wantRaw)
	}
	if doubleWrapped := wrapRevokedSecretRef(wantRaw, true); doubleWrapped != wantRaw {
		t.Fatalf("wrapRevokedSecretRef double-wrapped sentinel: got %q, want %q", doubleWrapped, wantRaw)
	}

	// 2. Re-creating HUGO_GOOGLE_OIDC_CLIENT_ID without KMS CLIENT_SECRET or
	// HUGO_SECRET_IDS_JSON MUST re-enable the row using its preserved custom
	// secret_ref and resolve the custom GSM secret.
	vaultValues[GoogleOIDCClientIDSecretName] = "kms-client-id-recreated"
	if err := provStore.ReconcileGoogleOIDC(ctx, GoogleOIDCReconcileOptions{
		SecretName: GoogleOIDCClientIDSecretName,
	}); err != nil {
		t.Fatalf("ReconcileGoogleOIDC(recreate client_id): %v", err)
	}

	recovered, err := provStore.Get(acctCtx, googleProv.ID)
	if err != nil {
		t.Fatalf("Get recovered: %v", err)
	}
	if !recovered.Enabled || recovered.ClientID != "kms-client-id-recreated" || recovered.SecretRef != customSecretRef {
		t.Fatalf("recovered = %+v, want enabled=true client_id=kms-client-id-recreated secret_ref=%q", recovered, customSecretRef)
	}
	enabled, err := provStore.EnabledByIDP(context.Background(), "google")
	if err != nil {
		t.Fatalf("EnabledByIDP after recovery: %v", err)
	}
	if enabled.ClientID != "kms-client-id-recreated" || enabled.SecretRef != customSecretRef {
		t.Fatalf("EnabledByIDP = %+v, want client_id=kms-client-id-recreated secret_ref=%q", enabled, customSecretRef)
	}
	gotSecret, err := provStore.ResolveProviderSecret(ctx, recovered)
	if err != nil || gotSecret != customSecretValue {
		t.Fatalf("ResolveProviderSecret(recovered) = (%q, %v), want (%q, nil)", gotSecret, err, customSecretValue)
	}
}

func TestCR023_PartialPutPreservesRevocationPauseWhileExplicitDisableClearsIt(t *testing.T) {
	ctx := context.Background()
	cs, acmeID, _ := openTestCoreStore(t)

	memSecrets := fakes.NewMemorySecrets()
	provStore, err := NewStoreFromCore(cs, memSecrets)
	if err != nil {
		t.Fatalf("NewStoreFromCore: %v", err)
	}

	vaultValues := map[string]string{
		GoogleOIDCClientIDSecretName: "kms-client-id-patch",
		GoogleOIDCClientSecretName:   "kms-secret-patch-v1",
	}
	provStore.SetPlatformSecretResolver(func(_ context.Context, name string) (string, error) {
		if v, ok := vaultValues[name]; ok {
			return v, nil
		}
		return "", ports.ErrNotFound
	})

	acctCtx := ports.WithAccount(ctx, acmeID)
	googleProv, err := provStore.Put(acctCtx, provider.Provider{
		IDP:          "google",
		Issuer:       CanonicalGoogleIssuer,
		ClientID:     "kms-client-id-patch",
		RedirectURIs: []string{"https://hugoai.smldev.net/api/v1/auth/sso/callback"},
		SecretRef:    "",
		Enabled:      true,
	})
	if err != nil {
		t.Fatalf("Put canonical google: %v", err)
	}

	// 1. Revoke CLIENT_SECRET without fallback -> paused with sentinel.
	delete(vaultValues, GoogleOIDCClientSecretName)
	if err := provStore.ReconcileGoogleOIDC(ctx, GoogleOIDCReconcileOptions{
		SecretName: GoogleOIDCClientSecretName,
		Revoked:    true,
	}); err != nil {
		t.Fatalf("ReconcileGoogleOIDC(revoke #1): %v", err)
	}

	// 2. Partial update (Get -> modify RedirectURIs -> Put without
	// WithExplicitDisable) MUST preserve the revocation sentinel so recreating
	// the secret re-enables the row with the updated RedirectURIs.
	paused, err := provStore.Get(acctCtx, googleProv.ID)
	if err != nil {
		t.Fatalf("Get paused: %v", err)
	}
	if paused.Enabled {
		t.Fatal("expected row to be paused after revoke #1")
	}
	updatedRedirect := "https://hugoai.smldev.net/api/v1/auth/sso/callback-v2"
	paused.RedirectURIs = []string{updatedRedirect}
	savedPartial, err := provStore.Put(acctCtx, paused)
	if err != nil {
		t.Fatalf("Put(partial update while paused): %v", err)
	}
	if savedPartial.Enabled || savedPartial.SecretRef != "" {
		t.Fatalf("savedPartial = %+v, want enabled=false secret_ref=\"\"", savedPartial)
	}

	vaultValues[GoogleOIDCClientSecretName] = "kms-secret-patch-v2"
	if err := provStore.ReconcileGoogleOIDC(ctx, GoogleOIDCReconcileOptions{
		SecretName: GoogleOIDCClientSecretName,
	}); err != nil {
		t.Fatalf("ReconcileGoogleOIDC(recreate after partial update): %v", err)
	}
	reEnabled, err := provStore.Get(acctCtx, googleProv.ID)
	if err != nil {
		t.Fatalf("Get reEnabled: %v", err)
	}
	if !reEnabled.Enabled {
		t.Fatal("expected canonical Google provider to re-enable after partial update + secret recreation")
	}
	if len(reEnabled.RedirectURIs) != 1 || reEnabled.RedirectURIs[0] != updatedRedirect {
		t.Fatalf("reEnabled RedirectURIs = %v, want [%q]", reEnabled.RedirectURIs, updatedRedirect)
	}

	// 3. Revoke again, then explicitly disable via WithExplicitDisable(acctCtx):
	// sentinel MUST be cleared so recreating the secret leaves the row disabled.
	delete(vaultValues, GoogleOIDCClientSecretName)
	if err := provStore.ReconcileGoogleOIDC(ctx, GoogleOIDCReconcileOptions{
		SecretName: GoogleOIDCClientSecretName,
		Revoked:    true,
	}); err != nil {
		t.Fatalf("ReconcileGoogleOIDC(revoke #2): %v", err)
	}
	pausedAgain, err := provStore.Get(acctCtx, googleProv.ID)
	if err != nil {
		t.Fatalf("Get pausedAgain: %v", err)
	}
	if pausedAgain.Enabled {
		t.Fatal("expected row to be paused after revoke #2")
	}
	if _, err := provStore.Put(WithExplicitDisable(acctCtx), pausedAgain); err != nil {
		t.Fatalf("Put(WithExplicitDisable): %v", err)
	}

	vaultValues[GoogleOIDCClientSecretName] = "kms-secret-patch-v3"
	if err := provStore.ReconcileGoogleOIDC(ctx, GoogleOIDCReconcileOptions{
		SecretName: GoogleOIDCClientSecretName,
	}); err != nil {
		t.Fatalf("ReconcileGoogleOIDC(recreate after explicit disable): %v", err)
	}
	stillDisabled, err := provStore.Get(acctCtx, googleProv.ID)
	if err != nil {
		t.Fatalf("Get stillDisabled: %v", err)
	}
	if stillDisabled.Enabled {
		t.Fatal("expected explicitly admin-disabled provider to remain disabled after secret recreation")
	}
}

func TestCR023_KMSFirstCoexistsWithCR022GSMFallback(t *testing.T) {
	ctx := context.Background()
	cs, acmeID, _ := openTestCoreStore(t)

	memSecrets := fakes.NewMemorySecrets()
	if err := memSecrets.Put(ctx, "gsm:HUGO_GOOGLE_OIDC_CLIENT_SECRET", "gsm-envname-fallback-secret"); err != nil {
		t.Fatalf("Put gsm env-name fallback: %v", err)
	}

	provStore, err := NewStoreFromCore(cs, memSecrets)
	if err != nil {
		t.Fatalf("NewStoreFromCore: %v", err)
	}

	vaultValues := map[string]string{
		GoogleOIDCClientIDSecretName: "kms-google-client-id-priority",
		GoogleOIDCClientSecretName:   "kms-google-secret-priority",
	}
	provStore.SetPlatformSecretResolver(func(_ context.Context, name string) (string, error) {
		if v, ok := vaultValues[name]; ok {
			return v, nil
		}
		return "", ports.ErrNotFound
	})

	acctCtx := ports.WithAccount(ctx, acmeID)
	googleProv, err := provStore.Put(acctCtx, provider.Provider{
		IDP:          "google",
		Issuer:       CanonicalGoogleIssuer,
		ClientID:     "orig-google-client-id",
		RedirectURIs: []string{"https://hugoai.smldev.net/api/v1/auth/sso/callback"},
		SecretRef:    "env:HUGO_GOOGLE_OIDC_CLIENT_SECRET",
		Enabled:      true,
	})
	if err != nil {
		t.Fatalf("Put canonical google: %v", err)
	}

	// 1. With active KMS secret, EnabledByIDP + ResolveSecret + ResolveProviderSecret
	// must prefer KMS over both env: and CR-022's gsm: fallback.
	got, err := provStore.EnabledByIDP(ctx, "google")
	if err != nil {
		t.Fatalf("EnabledByIDP(kms active): %v", err)
	}
	if got.ClientID != "kms-google-client-id-priority" {
		t.Fatalf("ClientID = %q, want KMS priority value", got.ClientID)
	}
	sec, err := provStore.ResolveSecret(ctx, got.SecretRef)
	if err != nil {
		t.Fatalf("ResolveSecret(kms active): %v", err)
	}
	if sec != "kms-google-secret-priority" {
		t.Fatalf("ResolveSecret = %q, want kms-google-secret-priority", sec)
	}
	provSec, err := provStore.ResolveProviderSecret(ctx, googleProv)
	if err != nil {
		t.Fatalf("ResolveProviderSecret(kms active): %v", err)
	}
	if provSec != "kms-google-secret-priority" {
		t.Fatalf("ResolveProviderSecret = %q, want kms-google-secret-priority", provSec)
	}

	// 2. Revoke KMS secret while CR-022 gsm:HUGO_GOOGLE_OIDC_CLIENT_SECRET exists:
	// ReconcileGoogleOIDC must keep the provider enabled with the GSM fallback ref,
	// and ResolveSecret on env:HUGO_GOOGLE_OIDC_CLIENT_SECRET must also fall back via CR-022.
	delete(vaultValues, GoogleOIDCClientSecretName)
	if err := provStore.ReconcileGoogleOIDC(ctx, GoogleOIDCReconcileOptions{
		SecretName: GoogleOIDCClientSecretName,
		Revoked:    true,
	}); err != nil {
		t.Fatalf("ReconcileGoogleOIDC(revoke with gsm envname fallback): %v", err)
	}
	afterRevoke, err := provStore.EnabledByIDP(ctx, "google")
	if err != nil {
		t.Fatalf("EnabledByIDP(after revoke with fallback): %v", err)
	}
	if !afterRevoke.Enabled || afterRevoke.SecretRef != "gsm:HUGO_GOOGLE_OIDC_CLIENT_SECRET" {
		t.Fatalf("afterRevoke = %+v, want enabled=true secret_ref=gsm:HUGO_GOOGLE_OIDC_CLIENT_SECRET", afterRevoke)
	}
	fallbackSec, err := provStore.ResolveSecret(ctx, afterRevoke.SecretRef)
	if err != nil || fallbackSec != "gsm-envname-fallback-secret" {
		t.Fatalf("ResolveSecret(gsm fallback) = (%q, %v), want (gsm-envname-fallback-secret, nil)", fallbackSec, err)
	}
	envFallbackSec, err := provStore.ResolveSecret(ctx, "env:HUGO_GOOGLE_OIDC_CLIENT_SECRET")
	if err != nil || envFallbackSec != "gsm-envname-fallback-secret" {
		t.Fatalf("ResolveSecret(env->gsm CR-022 fallback) = (%q, %v), want (gsm-envname-fallback-secret, nil)", envFallbackSec, err)
	}

	// 3. Switch fallback to kebab-case gsm:hugo-google-oidc-client-secret (CR-022 second fallback)
	// and verify env:HUGO_GOOGLE_OIDC_CLIENT_SECRET resolves it when env is unset.
	memSecrets.Delete("gsm:HUGO_GOOGLE_OIDC_CLIENT_SECRET")
	if err := memSecrets.Put(ctx, "gsm:hugo-google-oidc-client-secret", "gsm-kebab-fallback-secret"); err != nil {
		t.Fatalf("Put gsm kebab fallback: %v", err)
	}
	kebabSec, err := provStore.ResolveSecret(ctx, "env:HUGO_GOOGLE_OIDC_CLIENT_SECRET")
	if err != nil || kebabSec != "gsm-kebab-fallback-secret" {
		t.Fatalf("ResolveSecret(env->gsm kebab CR-022 fallback) = (%q, %v), want (gsm-kebab-fallback-secret, nil)", kebabSec, err)
	}

	// 4. Remove all GSM fallbacks and reconcile revocation -> row pauses safely with sentinel.
	memSecrets.Delete("gsm:hugo-google-oidc-client-secret")
	if err := provStore.ReconcileGoogleOIDC(ctx, GoogleOIDCReconcileOptions{
		SecretName: GoogleOIDCClientSecretName,
		Revoked:    true,
	}); err != nil {
		t.Fatalf("ReconcileGoogleOIDC(no fallback left): %v", err)
	}
	paused, err := provStore.Get(acctCtx, googleProv.ID)
	if err != nil {
		t.Fatalf("Get(paused): %v", err)
	}
	if paused.Enabled {
		t.Fatal("expected canonical Google provider to pause once all KMS and GSM fallbacks are removed")
	}
}
