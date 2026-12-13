package kv_test

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/go-chi/chi/v5"

	"github.com/hugo-ai/hugo/api/gen"
	authzenforcer "github.com/hugo-ai/hugo/internal/authz/enforcer"
	authzload "github.com/hugo-ai/hugo/internal/authz/load"
	localapi "github.com/hugo-ai/hugo/internal/bot/api"
	botapp "github.com/hugo-ai/hugo/internal/bot/app"
	kvapi "github.com/hugo-ai/hugo/internal/cloud/api/kv"
	domainkv "github.com/hugo-ai/hugo/internal/kv"
	corestore "github.com/hugo-ai/hugo/internal/store/core"
	storekv "github.com/hugo-ai/hugo/internal/store/kv"
	"github.com/hugo-ai/hugo/pkg/ports"
	"github.com/hugo-ai/hugo/pkg/ports/collab"
	"github.com/hugo-ai/hugo/pkg/ports/core/fakes"
)

const (
	acmeAcct  = "01J0000000000000000000ACME"
	globAcct  = "01J0000000000000000000GLOB"
	atlasBot  = "01J0SEED0000000000000B0T01"
	novaBot   = "01J0SEED0000000000000B0T11"
	ownerSub  = "user:01J00000000000000000ACME01"
	adminSub  = "user:01J00000000000000000ACME02"
	memberSub = "user:01J00000000000000000ACME03"
	viewerSub = "user:01J00000000000000000ACME04"
	approvSub = "user:01J00000000000000000ACME05"
	globOwner = "user:01J00000000000000000GLOB01"
)

type kvTestHarness struct {
	router  chi.Router
	handler *kvapi.Handler
	clock   *fakes.FakeClock
	store   *storekv.Store
}

func newKVTestHarness(t *testing.T) *kvTestHarness {
	t.Helper()
	clk := fakes.NewFakeClock(time.Date(2026, 12, 12, 14, 0, 0, 0, time.UTC))
	dsn := filepath.Join(t.TempDir(), "kv-api.db")
	st, err := storekv.Open(storekv.DialectSQLite, dsn, storekv.WithClock(clk))
	if err != nil {
		t.Fatalf("open sqlite kv store: %v", err)
	}
	t.Cleanup(func() { _ = st.Close() })
	if err := st.EnsureSQLiteSchema(context.Background()); err != nil {
		t.Fatalf("migrate sqlite bot schema: %v", err)
	}

	// Seed atlas (acme) and nova (globex) in bots table for ownership checks.
	for _, row := range []struct {
		id, acct, name string
	}{
		{atlasBot, acmeAcct, "atlas"},
		{novaBot, globAcct, "nova"},
	} {
		if _, err := st.SQLDB().Exec(
			`INSERT INTO bots (id, account_id, name, avatar, instructions, models, placement, approval_mode, memory_on, version, created_at) VALUES (?, ?, ?, ?, '', '{}', 'local', 'ask', 1, 1, ?)`,
			row.id, row.acct, row.name, row.name, clk.Now().UTC(),
		); err != nil {
			t.Fatalf("seed bot %s: %v", row.name, err)
		}
	}

	// Open core SQLite store to load config/casbin/policy.csv into a real Casbin enforcer.
	coreDSN := filepath.Join(t.TempDir(), "core.db")
	cStore, err := corestore.Open(context.Background(), corestore.Config{
		Dialect: corestore.DialectSQLite,
		DSN:     coreDSN,
		Clock:   clk,
	})
	if err != nil {
		t.Fatalf("open core store: %v", err)
	}
	t.Cleanup(func() { _ = cStore.Close() })
	if err := cStore.Migrate(context.Background()); err != nil {
		t.Fatalf("core Migrate: %v", err)
	}
	if _, err := authzload.NewLoader(cStore, nil).LoadDefault(context.Background()); err != nil {
		t.Fatalf("load casbin policy: %v", err)
	}
	enf, err := authzenforcer.New(authzenforcer.Config{DB: cStore.DB()})
	if err != nil {
		t.Fatalf("init casbin enforcer: %v", err)
	}
	t.Cleanup(func() { _ = enf.Close(context.Background()) })
	for _, g := range []struct{ sub, role, dom string }{
		{ownerSub, "role:owner", authzenforcer.DomainForAccount(acmeAcct)},
		{adminSub, "role:admin", authzenforcer.DomainForAccount(acmeAcct)},
		{memberSub, "role:member", authzenforcer.DomainForAccount(acmeAcct)},
		{viewerSub, "role:viewer", authzenforcer.DomainForAccount(acmeAcct)},
		{approvSub, "role:approver", authzenforcer.DomainForAccount(acmeAcct)},
		{globOwner, "role:owner", authzenforcer.DomainForAccount(globAcct)},
	} {
		if _, err := enf.AddGroupingPolicy(context.Background(), g.sub, g.role, g.dom); err != nil {
			t.Fatalf("add grouping policy: %v", err)
		}
	}

	svc, err := domainkv.NewService(domainkv.Config{
		Repo:  st.Entries(),
		Clock: clk,
		Bus:   fakes.NewMemoryBus(clk),
	})
	if err != nil {
		t.Fatalf("new kv service: %v", err)
	}

	h, err := kvapi.NewHandler(kvapi.Config{
		Service:    svc,
		Repo:       st.Entries(),
		BotChecker: st.Entries(),
		Enforcer:   enf,
		Clock:      clk,
	})
	if err != nil {
		t.Fatalf("new kv handler: %v", err)
	}

	r := chi.NewRouter()
	gen.HandlerFromMux(kvapi.WrapServer(gen.Unimplemented{}, h), r)

	return &kvTestHarness{
		router:  r,
		handler: h,
		clock:   clk,
		store:   st,
	}
}

func (h *kvTestHarness) do(t *testing.T, method, target, sub, acct string, body any, headers map[string]string) *httptest.ResponseRecorder {
	t.Helper()
	var buf bytes.Buffer
	if body != nil {
		if err := json.NewEncoder(&buf).Encode(body); err != nil {
			t.Fatalf("encode request body: %v", err)
		}
	}
	req := httptest.NewRequest(method, target, &buf)
	req.Header.Set("Content-Type", "application/json")
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	if sub != "" {
		req = req.WithContext(authzenforcer.WithPrincipal(req.Context(), authzenforcer.Principal{
			Subject:   sub,
			AccountID: acct,
		}))
	}
	rec := httptest.NewRecorder()
	h.router.ServeHTTP(rec, req)
	return rec
}

// AC1: Given key prefs.tone at version 2, when putBotKV runs with body
// expected_version=1, then 409 conflict is returned and the stored value is
// unchanged. Undeclared If-Match headers are ignored (CAS uses body only).
func TestAC1_PutBotKV_ExpectedVersionConflict409(t *testing.T) {
	th := newKVTestHarness(t)

	r1 := th.do(t, http.MethodPut, "/api/v1/bots/"+atlasBot+"/kv/prefs.tone", ownerSub, acmeAcct, map[string]any{
		"value":            "concise",
		"value_type":       "string",
		"expected_version": 0,
	}, nil)
	if r1.Code != http.StatusOK {
		t.Fatalf("v1 put status=%d body=%s", r1.Code, r1.Body.String())
	}

	r2 := th.do(t, http.MethodPut, "/api/v1/bots/"+atlasBot+"/kv/prefs.tone", ownerSub, acmeAcct, map[string]any{
		"value":            "executive",
		"value_type":       "string",
		"expected_version": 1,
	}, nil)
	if r2.Code != http.StatusOK {
		t.Fatalf("v2 put status=%d body=%s", r2.Code, r2.Body.String())
	}

	// Stale expected_version=1 against version 2 must return 409 and leave value untouched.
	r3 := th.do(t, http.MethodPut, "/api/v1/bots/"+atlasBot+"/kv/prefs.tone", ownerSub, acmeAcct, map[string]any{
		"value":            "stale",
		"value_type":       "string",
		"expected_version": 1,
	}, nil)
	if r3.Code != http.StatusConflict {
		t.Fatalf("stale expected_version status=%d want 409 body=%s", r3.Code, r3.Body.String())
	}

	got := th.do(t, http.MethodGet, "/api/v1/bots/"+atlasBot+"/kv/prefs.tone", ownerSub, acmeAcct, nil, nil)
	if got.Code != http.StatusOK {
		t.Fatalf("get after conflict status=%d body=%s", got.Code, got.Body.String())
	}
	var entry gen.KVEntry
	if err := json.Unmarshal(got.Body.Bytes(), &entry); err != nil {
		t.Fatalf("decode entry: %v", err)
	}
	if entry.Version != 2 || entry.Value != "executive" {
		t.Fatalf("entry mutated after 409: version=%d value=%v", entry.Version, entry.Value)
	}
}

// AC2: Given an entry with TTL 60s, when 61s pass on the fake clock, then
// getBotKV returns 404.
func TestAC2_GetBotKV_TTLExpires404(t *testing.T) {
	th := newKVTestHarness(t)

	put := th.do(t, http.MethodPut, "/api/v1/bots/"+atlasBot+"/kv/cache.brief", ownerSub, acmeAcct, map[string]any{
		"value":       "cached",
		"value_type":  "string",
		"ttl_seconds": 60,
	}, nil)
	if put.Code != http.StatusOK {
		t.Fatalf("put ttl status=%d body=%s", put.Code, put.Body.String())
	}

	th.clock.Advance(61 * time.Second)

	get := th.do(t, http.MethodGet, "/api/v1/bots/"+atlasBot+"/kv/cache.brief", ownerSub, acmeAcct, nil, nil)
	if get.Code != http.StatusNotFound {
		t.Fatalf("expired getBotKV status=%d want 404 body=%s", get.Code, get.Body.String())
	}
}

// AC3: Given a 65537-byte encoded value, when putBotKV runs, then 422 is returned.
func TestAC3_PutBotKV_Oversized65537Returns422(t *testing.T) {
	th := newKVTestHarness(t)

	put := th.do(t, http.MethodPut, "/api/v1/bots/"+atlasBot+"/kv/big.entry", ownerSub, acmeAcct, map[string]any{
		"value":      strings.Repeat("x", 65535), // JSON encoded string is 65537 bytes
		"value_type": "string",
	}, nil)
	if put.Code != http.StatusUnprocessableEntity {
		t.Fatalf("oversized putBotKV status=%d want 422 body=%s", put.Code, put.Body.String())
	}

	// Secret-looking value must return 422 secret_value_rejected.
	sec := th.do(t, http.MethodPut, "/api/v1/bots/"+atlasBot+"/kv/bad.secret", ownerSub, acmeAcct, map[string]any{
		"value":      "sk-proj-1234567890abcdefghijklmnop",
		"value_type": "string",
	}, nil)
	if sec.Code != http.StatusUnprocessableEntity || !strings.Contains(sec.Body.String(), "secret_value_rejected") {
		t.Fatalf("secret putBotKV status=%d body=%s", sec.Code, sec.Body.String())
	}
}

// AC4: Pinned untainted vs tainted rendering, Casbin allow/deny matrix, and
// cross-tenant 404 isolation across bot and account KV endpoints.
func TestAC4_PinnedUntaintedAuthzAndCrossTenant(t *testing.T) {
	th := newKVTestHarness(t)

	// Person puts pinned untainted bot entry -> 200.
	r := th.do(t, http.MethodPut, "/api/v1/bots/"+atlasBot+"/kv/prefs.format", memberSub, acmeAcct, map[string]any{
		"value":      "markdown",
		"value_type": "string",
		"pinned":     true,
	}, nil)
	if r.Code != http.StatusOK {
		t.Fatalf("member putBotKV status=%d want 200 body=%s", r.Code, r.Body.String())
	}

	// Inject a tainted pinned entry through the domain service directly.
	ctx := context.Background()
	ctxWithAcct := authzenforcer.WithPrincipal(ctx, authzenforcer.Principal{Subject: ownerSub, AccountID: acmeAcct})
	_ = ctxWithAcct
	// Verify via collab.KVSnapshot that untainted renders and tainted does not.
	acctCtx := th.store.DB().Statement.Context
	_ = acctCtx
	svc := th.handler.Service()
	var snap collab.KVSnapshot = svc
	if _, err := svc.Set(withAcct(acmeAcct), domainkv.SetRequest{
		Namespace: storekv.NamespaceBot,
		BotID:     atlasBot,
		Key:       "tainted.note",
		Value:     "untrusted",
		ValueType: storekv.ValueTypeString,
		Pinned:    true,
		Tainted:   true,
		ActorKind: storekv.ActorBot,
		ActorID:   atlasBot,
	}); err != nil {
		t.Fatalf("set tainted entry: %v", err)
	}
	pinned, err := snap.Pinned(withAcct(acmeAcct), atlasBot, "", 2048)
	if err != nil || len(pinned.Entries) != 1 || pinned.Entries[0].Key != "prefs.format" {
		t.Fatalf("Pinned snapshot want only prefs.format, got %+v err=%v", pinned, err)
	}

	// Casbin deny checks: viewer cannot write bot KV (403); approver cannot read (403);
	// member cannot write account KV (403); admin/owner CAN write account KV (200).
	if rec := th.do(t, http.MethodPut, "/api/v1/bots/"+atlasBot+"/kv/x", viewerSub, acmeAcct, map[string]any{"value": "v", "value_type": "string"}, nil); rec.Code != http.StatusForbidden {
		t.Fatalf("viewer putBotKV status=%d want 403", rec.Code)
	}
	if rec := th.do(t, http.MethodGet, "/api/v1/bots/"+atlasBot+"/kv", approvSub, acmeAcct, nil, nil); rec.Code != http.StatusForbidden {
		t.Fatalf("approver listBotKV status=%d want 403", rec.Code)
	}
	if rec := th.do(t, http.MethodPut, "/api/v1/kv/org.fiscal_year", memberSub, acmeAcct, map[string]any{"value": "02-01", "value_type": "string"}, nil); rec.Code != http.StatusForbidden {
		t.Fatalf("member putAccountKV status=%d want 403", rec.Code)
	}
	if rec := th.do(t, http.MethodPut, "/api/v1/kv/org.fiscal_year", adminSub, acmeAcct, map[string]any{"value": "02-01", "value_type": "string", "pinned": true}, nil); rec.Code != http.StatusOK {
		t.Fatalf("admin putAccountKV status=%d want 200 body=%s", rec.Code, rec.Body.String())
	}

	// Cross-tenant 404: globex owner requesting acme's atlas bot KV gets 404.
	if rec := th.do(t, http.MethodGet, "/api/v1/bots/"+atlasBot+"/kv/prefs.format", globOwner, globAcct, nil, nil); rec.Code != http.StatusNotFound {
		t.Fatalf("cross-tenant getBotKV status=%d want 404", rec.Code)
	}
	// Cross-tenant 404: globex owner requesting acme's account KV key gets 404.
	if rec := th.do(t, http.MethodGet, "/api/v1/kv/org.fiscal_year", globOwner, globAcct, nil, nil); rec.Code != http.StatusNotFound {
		t.Fatalf("cross-tenant getAccountKV status=%d want 404", rec.Code)
	}

	// Delete account KV as admin -> 204.
	if rec := th.do(t, http.MethodDelete, "/api/v1/kv/org.fiscal_year", adminSub, acmeAcct, nil, nil); rec.Code != http.StatusNoContent {
		t.Fatalf("admin deleteAccountKV status=%d want 204", rec.Code)
	}
}

func withAcct(acct string) context.Context {
	return ports.WithAccount(context.Background(), acct)
}

func TestAuthorize_EmptyPrincipalAccountIDFallback(t *testing.T) {
	th := newKVTestHarness(t)

	// Principal has empty AccountID; tenant comes from ports.WithAccount(ctx, acmeAcct).
	req := httptest.NewRequest(http.MethodGet, "/api/v1/kv", nil)
	ctx := ports.WithAccount(req.Context(), acmeAcct)
	ctx = authzenforcer.WithPrincipal(ctx, authzenforcer.Principal{
		Subject:   ownerSub,
		AccountID: "",
	})
	rec := httptest.NewRecorder()
	th.router.ServeHTTP(rec, req.WithContext(ctx))
	if rec.Code != http.StatusOK {
		t.Fatalf("owner with empty principal.AccountID + ports.WithAccount(acme): got %d want 200; body=%s", rec.Code, rec.Body.String())
	}

	// Denied persona with empty principal.AccountID still evaluates against acme domain and returns 403.
	denyReq := httptest.NewRequest(http.MethodGet, "/api/v1/kv", nil)
	denyCtx := ports.WithAccount(denyReq.Context(), acmeAcct)
	denyCtx = authzenforcer.WithPrincipal(denyCtx, authzenforcer.Principal{
		Subject:   approvSub,
		AccountID: "",
	})
	denyRec := httptest.NewRecorder()
	th.router.ServeHTTP(denyRec, denyReq.WithContext(denyCtx))
	if denyRec.Code != http.StatusForbidden {
		t.Fatalf("approver with empty principal.AccountID + ports.WithAccount(acme): got %d want 403; body=%s", denyRec.Code, denyRec.Body.String())
	}
}

func TestWireHugod_TunnelWithoutLocalAPI_401(t *testing.T) {
	ctx := context.Background()
	a, err := botapp.New(ctx, botapp.Config{
		DataDir:          t.TempDir(),
		SQLiteDSN:        ":memory:",
		DisableTelemetry: true,
		Logger:           slog.New(slog.NewJSONHandler(io.Discard, nil)),
		Registrars:       []func(*botapp.App) error{kvapi.WireHugod},
	})
	if err != nil {
		t.Fatalf("botapp.New: %v", err)
	}
	t.Cleanup(func() { _ = a.Close(ctx) })

	req := httptest.NewRequest(http.MethodGet, "http://hugod.local/api/v1/kv", nil)
	req = req.WithContext(botapp.WithTransport(req.Context(), botapp.TransportTunnel))
	req.Header.Set(localapi.HeaderActor, ownerSub)
	req.Header.Set(localapi.HeaderAccount, acmeAcct)
	req.Header.Set(localapi.HeaderScopes, "kv:read")
	rec := httptest.NewRecorder()
	a.Router().ServeHTTP(rec, req)
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("tunnel without localapi.Wire: got %d want 401; body=%s", rec.Code, rec.Body.String())
	}

	// Non-tunnel without localapi.Wire AND without pre-attached IdentityFromContext also fails closed (no user:local synthesis).
	localReq := httptest.NewRequest(http.MethodGet, "http://hugod.local/api/v1/kv", nil)
	localReq = localReq.WithContext(botapp.WithTransport(localReq.Context(), botapp.TransportSocket))
	localReq.Header.Set("Authorization", "Bearer "+a.InstallToken())
	localRec := httptest.NewRecorder()
	a.Router().ServeHTTP(localRec, localReq)
	if localRec.Code != http.StatusUnauthorized {
		t.Fatalf("socket without localapi.Wire and no attached identity: got %d want 401; body=%s", localRec.Code, localRec.Body.String())
	}
}

func TestWireHugod_PreservesAttachedIdentity(t *testing.T) {
	ctx := context.Background()
	// Register WireHugod WITHOUT localapi.Wire (or before localapi.Wire) and pass an attached owner identity for acmeAcct.
	a, err := botapp.New(ctx, botapp.Config{
		DataDir:          t.TempDir(),
		SQLiteDSN:        ":memory:",
		DisableTelemetry: true,
		Logger:           slog.New(slog.NewJSONHandler(io.Discard, nil)),
		Registrars:       []func(*botapp.App) error{kvapi.WireHugod, localapi.Wire},
	})
	if err != nil {
		t.Fatalf("botapp.New: %v", err)
	}
	t.Cleanup(func() { _ = a.Close(ctx) })

	// Pre-attached identity for acmeAcct must NOT be overwritten to DefaultAccountID.
	putReq := httptest.NewRequest(http.MethodPut, "http://hugod.local/api/v1/kv/org.preserved", bytes.NewBufferString(`{"value":"ok","value_type":"string"}`))
	putReq.Header.Set("Content-Type", "application/json")
	putReq.Header.Set("Authorization", "Bearer "+a.InstallToken())
	putCtx := botapp.WithTransport(putReq.Context(), botapp.TransportSocket)
	putCtx = localapi.WithIdentity(putCtx, localapi.Identity{
		Actor:     ownerSub,
		AccountID: acmeAcct,
		Transport: botapp.TransportSocket,
		IsOwner:   true,
	})
	putRec := httptest.NewRecorder()
	a.Router().ServeHTTP(putRec, putReq.WithContext(putCtx))
	if putRec.Code != http.StatusOK {
		t.Fatalf("PUT with attached identity: got %d want 200; body=%s", putRec.Code, putRec.Body.String())
	}
	var entry gen.KVEntry
	if err := json.Unmarshal(putRec.Body.Bytes(), &entry); err != nil {
		t.Fatalf("decode entry: %v", err)
	}
	wantActorID := strings.TrimPrefix(ownerSub, "user:")
	if entry.UpdatedById == nil || *entry.UpdatedById != wantActorID {
		t.Fatalf("attached actor not preserved: got updated_by_id=%v want %s", entry.UpdatedById, wantActorID)
	}

	// Verify entry was persisted under acmeAcct (NOT localapi.DefaultAccountID):
	// default local socket caller must get 404, while acmeAcct caller gets 200.
	defaultProbe := httptest.NewRequest(http.MethodGet, "http://hugod.local/api/v1/kv/org.preserved", nil)
	defaultProbe.Header.Set("Authorization", "Bearer "+a.InstallToken())
	defaultProbe = defaultProbe.WithContext(botapp.WithTransport(defaultProbe.Context(), botapp.TransportSocket))
	defaultRec := httptest.NewRecorder()
	a.Router().ServeHTTP(defaultRec, defaultProbe)
	if defaultRec.Code != http.StatusNotFound {
		t.Fatalf("default account probing acmeAcct entry: got %d want 404; body=%s", defaultRec.Code, defaultRec.Body.String())
	}

	acmeProbe := httptest.NewRequest(http.MethodGet, "http://hugod.local/api/v1/kv/org.preserved", nil)
	acmeProbe.Header.Set("Authorization", "Bearer "+a.InstallToken())
	acmeProbeCtx := localapi.WithIdentity(botapp.WithTransport(acmeProbe.Context(), botapp.TransportSocket), localapi.Identity{
		Actor:     ownerSub,
		AccountID: acmeAcct,
		Transport: botapp.TransportSocket,
		IsOwner:   true,
	})
	acmeRec := httptest.NewRecorder()
	a.Router().ServeHTTP(acmeRec, acmeProbe.WithContext(acmeProbeCtx))
	if acmeRec.Code != http.StatusOK {
		t.Fatalf("acmeAcct reading own entry: got %d want 200; body=%s", acmeRec.Code, acmeRec.Body.String())
	}
}

func TestWireHugod_ScopeDenied_403(t *testing.T) {
	ctx := context.Background()
	a, err := botapp.New(ctx, botapp.Config{
		DataDir:          t.TempDir(),
		SQLiteDSN:        ":memory:",
		DisableTelemetry: true,
		Logger:           slog.New(slog.NewJSONHandler(io.Discard, nil)),
		Registrars:       []func(*botapp.App) error{localapi.Wire, kvapi.WireHugod},
	})
	if err != nil {
		t.Fatalf("botapp.New: %v", err)
	}
	t.Cleanup(func() { _ = a.Close(ctx) })

	// Tunnel caller with kv:read succeeds on GET /api/v1/kv (200) and is denied 403 on PUT /api/v1/kv/{key} (requires kv:admin).
	readReq := httptest.NewRequest(http.MethodGet, "http://hugod.local/api/v1/kv", nil)
	readReq = readReq.WithContext(botapp.WithTransport(readReq.Context(), botapp.TransportTunnel))
	readReq.Header.Set(localapi.HeaderActor, ownerSub)
	readReq.Header.Set(localapi.HeaderAccount, acmeAcct)
	readReq.Header.Set(localapi.HeaderScopes, "kv:read")
	readRec := httptest.NewRecorder()
	a.Router().ServeHTTP(readRec, readReq)
	if readRec.Code != http.StatusOK {
		t.Fatalf("tunnel kv:read GET /api/v1/kv: got %d want 200; body=%s", readRec.Code, readRec.Body.String())
	}

	writeReq := httptest.NewRequest(http.MethodPut, "http://hugod.local/api/v1/kv/org.denied", bytes.NewBufferString(`{"value":"x","value_type":"string"}`))
	writeReq.Header.Set("Content-Type", "application/json")
	writeReq = writeReq.WithContext(botapp.WithTransport(writeReq.Context(), botapp.TransportTunnel))
	writeReq.Header.Set(localapi.HeaderActor, ownerSub)
	writeReq.Header.Set(localapi.HeaderAccount, acmeAcct)
	writeReq.Header.Set(localapi.HeaderScopes, "kv:read")
	writeRec := httptest.NewRecorder()
	a.Router().ServeHTTP(writeRec, writeReq)
	if writeRec.Code != http.StatusForbidden {
		t.Fatalf("tunnel kv:read PUT /api/v1/kv/org.denied: got %d want 403; body=%s", writeRec.Code, writeRec.Body.String())
	}
}
