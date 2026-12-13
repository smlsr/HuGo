package authloopback

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/go-chi/chi/v5"

	"github.com/hugo-ai/hugo/api/gen"
	"github.com/hugo-ai/hugo/internal/auth/loopback"
	authweb "github.com/hugo-ai/hugo/internal/auth/web"
	"github.com/hugo-ai/hugo/internal/authz/enforcer"
	authzload "github.com/hugo-ai/hugo/internal/authz/load"
	"github.com/hugo-ai/hugo/internal/httpx"
	corestore "github.com/hugo-ai/hugo/internal/store/core"
	storeloopback "github.com/hugo-ai/hugo/internal/store/loopback"
	"github.com/hugo-ai/hugo/pkg/ports"
	"github.com/hugo-ai/hugo/pkg/ports/core/fakes"
)

const (
	acmeAccountID   = "01J00000000000000000000010"
	globexAccountID = "01J00000000000000000000020"
	ownerUserID     = "01J00000000000000000000001"
	operatorUserID  = "01J00000000000000000000009"
)

type syncBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (b *syncBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.Write(p)
}

func (b *syncBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.String()
}

type staticAuthenticator struct {
	tokens map[string]enforcer.Principal
}

func (a *staticAuthenticator) Authenticate(_ context.Context, r *http.Request) (enforcer.Principal, error) {
	hdr := strings.TrimSpace(r.Header.Get("Authorization"))
	if !strings.HasPrefix(hdr, "Bearer ") {
		return enforcer.Principal{}, enforcer.ErrUnauthenticated
	}
	tok := strings.TrimSpace(strings.TrimPrefix(hdr, "Bearer "))
	p, ok := a.tokens[tok]
	if !ok {
		return enforcer.Principal{}, enforcer.ErrUnauthenticated
	}
	return p, nil
}

type testHarness struct {
	router   chi.Router
	sessions *authweb.SessionService
	auditor  *enforcer.MemoryAuditRecorder
	clk      *fakes.FakeClock
	logBuf   *syncBuffer
	ownerJWT string
	opJWT    string
}

func newTestHarness(t *testing.T) *testHarness {
	t.Helper()
	ctx := context.Background()
	now := time.Date(2026, 12, 12, 12, 0, 0, 0, time.UTC)
	clk := fakes.NewFakeClock(now)

	dbPath := filepath.Join(t.TempDir(), "authloopback_test.db")
	cs, err := corestore.Open(ctx, corestore.Config{
		Dialect: corestore.DialectSQLite,
		DSN:     dbPath,
	})
	if err != nil {
		t.Fatalf("corestore.Open: %v", err)
	}
	t.Cleanup(func() { _ = cs.Close() })
	if err := cs.Migrate(ctx); err != nil {
		t.Fatalf("corestore.Migrate: %v", err)
	}
	db := cs.DB()

	ls, err := storeloopback.NewStore(db, corestore.DialectSQLite, storeloopback.WithClock(clk))
	if err != nil {
		t.Fatalf("storeloopback: %v", err)
	}
	if err := ls.MigrateSQLite(ctx); err != nil {
		t.Fatalf("storeloopback.MigrateSQLite: %v", err)
	}

	for _, acct := range []corestore.Account{
		{ID: acmeAccountID, Name: "Acme Robotics", Slug: "acme", PlanID: "pro", CreatedAt: now},
		{ID: globexAccountID, Name: "Globex", Slug: "globex", PlanID: "pro", CreatedAt: now},
	} {
		if err := cs.Accounts().Put(ctx, acct); err != nil {
			t.Fatalf("seed account: %v", err)
		}
	}

	ownerDN := "Owner Acme"
	opDN := "Operator Staff"
	for _, u := range []corestore.User{
		{ID: ownerUserID, Email: "owner@acme.test", DisplayName: &ownerDN, AuthType: "sso", Status: "active", CreatedAt: now},
		{ID: operatorUserID, Email: "operator@hugo.test", DisplayName: &opDN, AuthType: "sso", Status: "active", CreatedAt: now},
	} {
		if err := cs.Users().Put(ctx, u); err != nil {
			t.Fatalf("seed user: %v", err)
		}
	}
	for _, m := range []corestore.Membership{
		{ID: "01J00000000000000000000050", AccountID: acmeAccountID, UserID: ownerUserID, CreatedAt: now},
		{ID: "01J00000000000000000000051", AccountID: acmeAccountID, UserID: operatorUserID, CreatedAt: now},
	} {
		if err := cs.Memberships().Put(ports.WithAccount(ctx, m.AccountID), m); err != nil {
			t.Fatalf("seed membership: %v", err)
		}
	}

	if _, err := authzload.NewLoader(cs, nil).LoadDefault(ctx); err != nil {
		t.Fatalf("LoadDefault policy: %v", err)
	}

	logBuf := &syncBuffer{}
	l := slog.New(slog.NewJSONHandler(logBuf, nil))

	enf, err := enforcer.New(enforcer.Config{
		DB:     db,
		Logger: l,
	})
	if err != nil {
		t.Fatalf("enforcer.New: %v", err)
	}
	t.Cleanup(func() { _ = enf.Close(context.Background()) })

	// Bind owner@acme.test -> role:owner in acct:acme (has self:write),
	// and operator@hugo.test -> role:operator in * (does NOT have self:write).
	if _, err := enf.AddGroupingPolicy(ctx, enforcer.SubjectForUser(ownerUserID), "role:owner", enforcer.DomainForAccount(acmeAccountID)); err != nil {
		t.Fatalf("add owner grouping: %v", err)
	}
	if _, err := enf.AddGroupingPolicy(ctx, enforcer.SubjectForUser(operatorUserID), "role:operator", "*"); err != nil {
		t.Fatalf("add operator grouping: %v", err)
	}

	sessions, err := authweb.NewSessionService(authweb.SessionConfig{
		DB:     db,
		Env:    "local",
		Issuer: "https://hugo.localtest.me",
		Clock:  clk,
		Logger: l,
	})
	if err != nil {
		t.Fatalf("NewSessionService: %v", err)
	}

	auditor := enforcer.NewMemoryAuditRecorder()

	svc, err := loopback.NewService(loopback.Config{
		Store:           ls,
		Sessions:        sessions,
		AccountResolver: loopback.NewGORMAccountResolver(db),
		BaseURL:         "https://hugo.localtest.me",
		Clock:           clk,
		Logger:          l,
	})
	if err != nil {
		t.Fatalf("loopback.NewService: %v", err)
	}

	handler, err := NewHandler(HandlerConfig{
		Service:     svc,
		Enforcer:    enf,
		Auditor:     auditor,
		RateLimiter: httpx.NewRateLimiter(httpx.RateLimitConfig{Requests: 1000, Window: time.Minute, Clock: clk}),
		Clock:       clk,
		Logger:      l,
	})
	if err != nil {
		t.Fatalf("NewHandler: %v", err)
	}

	const ownerToken = "tok-owner-acme-test"
	const opToken = "tok-operator-hugo-test"
	authn := &staticAuthenticator{
		tokens: map[string]enforcer.Principal{
			ownerToken: {
				Subject:     enforcer.SubjectForUser(ownerUserID),
				UserID:      ownerUserID,
				AccountID:   acmeAccountID,
				AccountSlug: "acme",
				Email:       "owner@acme.test",
				DisplayName: ownerDN,
			},
			opToken: {
				Subject:     enforcer.SubjectForUser(operatorUserID),
				UserID:      operatorUserID,
				AccountID:   acmeAccountID,
				AccountSlug: "acme",
				Email:       "operator@hugo.test",
				DisplayName: opDN,
			},
		},
	}

	mw, err := enforcer.NewMiddleware(enforcer.MiddlewareConfig{
		Enforcer:      enf,
		Authenticator: authn,
		Auditor:       auditor,
		Logger:        l,
		Clock:         clk,
	})
	if err != nil {
		t.Fatalf("NewMiddleware: %v", err)
	}

	r := chi.NewRouter()
	r.Use(httpx.RequestID)
	r.Use(httpx.VersionHeaders)
	r.Use(mw.Handler)
	gen.HandlerFromMux(WrapServer(gen.Unimplemented{}, handler), r)

	return &testHarness{
		router:   r,
		sessions: sessions,
		auditor:  auditor,
		clk:      clk,
		logBuf:   logBuf,
		ownerJWT: ownerToken,
		opJWT:    opToken,
	}
}

func doJSON(t *testing.T, r http.Handler, method, path, bearer string, body any) *httptest.ResponseRecorder {
	t.Helper()
	var buf bytes.Buffer
	if body != nil {
		if err := json.NewEncoder(&buf).Encode(body); err != nil {
			t.Fatalf("encode body: %v", err)
		}
	}
	req := httptest.NewRequest(method, path, &buf)
	req.Header.Set("Content-Type", "application/json")
	req.RemoteAddr = "127.0.0.1:54321"
	if bearer != "" {
		req.Header.Set("Authorization", "Bearer "+bearer)
	}
	rec := httptest.NewRecorder()
	r.ServeHTTP(rec, req)
	return rec
}

func TestAC1LoopbackPostEndToEnd(t *testing.T) {
	h := newTestHarness(t)

	// Start a real ephemeral 127.0.0.1 loopback listener simulating the desktop/CLI client.
	ln, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen loopback: %v", err)
	}
	defer func() { _ = ln.Close() }()

	received := make(chan map[string]string, 1)
	cbSrv := &http.Server{
		Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.Method != http.MethodPost || r.URL.Path != "/auth/callback" {
				w.WriteHeader(http.StatusMethodNotAllowed)
				return
			}
			var payload map[string]string
			if err := json.NewDecoder(r.Body).Decode(&payload); err != nil {
				w.WriteHeader(http.StatusBadRequest)
				return
			}
			received <- payload
			w.WriteHeader(http.StatusOK)
		}),
	}
	go func() { _ = cbSrv.Serve(ln) }()
	t.Cleanup(func() { _ = cbSrv.Close() })

	verifier, challenge, _ := loopback.GeneratePKCE()
	state, _ := loopback.GenerateStateKey()
	handoffKey, handoffKeyHash, _ := loopback.GenerateHandoffKey()
	cbURL := "http://" + ln.Addr().String() + "/auth/callback"

	// 1. Start handoff (public endpoint -> 201).
	startRec := doJSON(t, h.router, http.MethodPost, "/api/v1/auth/app/handoffs", "", map[string]any{
		"client_kind":           "desktop",
		"callback_mode":         "loopback_post",
		"callback_url":          cbURL,
		"code_challenge":        challenge,
		"code_challenge_method": "S256",
		"state":                 state,
		"handoff_key_hash":      handoffKeyHash,
		"token_class":           "interactive_app",
	})
	if startRec.Code != http.StatusCreated {
		t.Fatalf("start status = %d, want 201; body=%s", startRec.Code, startRec.Body.String())
	}
	var startResp gen.AppAuthHandoffStartResponse
	if err := json.Unmarshal(startRec.Body.Bytes(), &startResp); err != nil {
		t.Fatalf("unmarshal startResp: %v", err)
	}
	parsedLogin, err := url.Parse(startResp.AuthorizeUrl)
	if err != nil || parsedLogin.Fragment != "" || parsedLogin.Query().Get("handoff") != startResp.HandoffId {
		t.Fatalf("authorize_url invalid or leaks fragment: %s", startResp.AuthorizeUrl)
	}

	// 2. Complete handoff as owner@acme.test (Casbin self:write -> 200).
	compRec := doJSON(t, h.router, http.MethodPost, "/api/v1/auth/app/handoffs/"+startResp.HandoffId+"/complete", h.ownerJWT, map[string]any{})
	if compRec.Code != http.StatusOK {
		t.Fatalf("complete status = %d, want 200; body=%s", compRec.Code, compRec.Body.String())
	}
	var compResp gen.AppAuthHandoffCompleteResponse
	if err := json.Unmarshal(compRec.Body.Bytes(), &compResp); err != nil {
		t.Fatalf("unmarshal compResp: %v", err)
	}
	if strings.Contains(compRec.Body.String(), "access_token") || strings.Contains(compRec.Body.String(), "refresh_token") {
		t.Fatalf("complete response must never contain raw session tokens: %s", compRec.Body.String())
	}

	// 3. Simulate /auth/app-complete posting {exchange_code, state, handoff_id} to 127.0.0.1 loopback.
	postBody, _ := json.Marshal(map[string]string{
		"handoff_id":    compResp.HandoffId,
		"exchange_code": compResp.ExchangeCode,
		"state":         compResp.State,
	})
	httpResp, err := http.Post(*compResp.CallbackUrl, "application/json", bytes.NewReader(postBody))
	if err != nil {
		t.Fatalf("POST loopback callback: %v", err)
	}
	_, _ = io.Copy(io.Discard, httpResp.Body)
	_ = httpResp.Body.Close()
	if httpResp.StatusCode != http.StatusOK {
		t.Fatalf("loopback POST status = %d, want 200", httpResp.StatusCode)
	}

	delivered := <-received
	if delivered["state"] != state || delivered["handoff_id"] != startResp.HandoffId {
		t.Fatalf("unexpected loopback payload: %+v", delivered)
	}

	// 4. Exchange code + PKCE verifier + state + handoff_key for interactive_app Session.
	exRec := doJSON(t, h.router, http.MethodPost, "/api/v1/auth/app/handoffs/exchange", "", map[string]any{
		"handoff_id":    delivered["handoff_id"],
		"exchange_code": delivered["exchange_code"],
		"code_verifier": verifier,
		"state":         delivered["state"],
		"handoff_key":   handoffKey,
	})
	if exRec.Code != http.StatusOK {
		t.Fatalf("exchange status = %d, want 200; body=%s", exRec.Code, exRec.Body.String())
	}
	if exRec.Header().Get("Cache-Control") != "no-store" {
		t.Fatalf("Cache-Control = %q, want no-store", exRec.Header().Get("Cache-Control"))
	}
	var sess gen.Session
	if err := json.Unmarshal(exRec.Body.Bytes(), &sess); err != nil {
		t.Fatalf("unmarshal session: %v", err)
	}
	if sess.AccessToken == nil || *sess.AccessToken == "" || sess.TokenClass == nil || *sess.TokenClass != gen.TokenClassInteractiveApp {
		t.Fatalf("unexpected exchanged session: %+v", sess)
	}
}

func TestAC2ManualFallbackCodeExchange(t *testing.T) {
	h := newTestHarness(t)
	verifier, challenge, _ := loopback.GeneratePKCE()
	state, _ := loopback.GenerateStateKey()
	handoffKey, handoffKeyHash, _ := loopback.GenerateHandoffKey()

	startRec := doJSON(t, h.router, http.MethodPost, "/api/v1/auth/app/handoffs", "", map[string]any{
		"client_kind":           "cli",
		"callback_mode":         "loopback_post",
		"callback_url":          "http://127.0.0.1:49999/auth/callback",
		"code_challenge":        challenge,
		"code_challenge_method": "S256",
		"state":                 state,
		"handoff_key_hash":      handoffKeyHash,
	})
	if startRec.Code != http.StatusCreated {
		t.Fatalf("start status = %d, want 201", startRec.Code)
	}
	var startResp gen.AppAuthHandoffStartResponse
	_ = json.Unmarshal(startRec.Body.Bytes(), &startResp)

	compRec := doJSON(t, h.router, http.MethodPost, "/api/v1/auth/app/handoffs/"+startResp.HandoffId+"/complete", h.ownerJWT, map[string]any{})
	if compRec.Code != http.StatusOK {
		t.Fatalf("complete status = %d, want 200", compRec.Code)
	}
	var compResp gen.AppAuthHandoffCompleteResponse
	_ = json.Unmarshal(compRec.Body.Bytes(), &compResp)

	// Client pastes manual_code instead of exchange_code when loopback port is unreachable.
	exRec := doJSON(t, h.router, http.MethodPost, "/api/v1/auth/app/handoffs/exchange", "", map[string]any{
		"handoff_id":    startResp.HandoffId,
		"exchange_code": compResp.ManualCode,
		"code_verifier": verifier,
		"state":         state,
		"handoff_key":   handoffKey,
	})
	if exRec.Code != http.StatusOK {
		t.Fatalf("manual code exchange status = %d, want 200; body=%s", exRec.Code, exRec.Body.String())
	}

	// Replaying exchange_code after manual_code succeeded -> uniform 401 invalid_credentials.
	replayRec := doJSON(t, h.router, http.MethodPost, "/api/v1/auth/app/handoffs/exchange", "", map[string]any{
		"handoff_id":    startResp.HandoffId,
		"exchange_code": compResp.ExchangeCode,
		"code_verifier": verifier,
		"state":         state,
		"handoff_key":   handoffKey,
	})
	if replayRec.Code != http.StatusUnauthorized {
		t.Fatalf("replay status = %d, want 401; body=%s", replayRec.Code, replayRec.Body.String())
	}
	if !strings.Contains(replayRec.Body.String(), `"code":"invalid_credentials"`) {
		t.Fatalf("replay body missing invalid_credentials: %s", replayRec.Body.String())
	}
}

func TestAC3ValidationAuthzAndUniformRefusals(t *testing.T) {
	h := newTestHarness(t)
	verifier, challenge, _ := loopback.GeneratePKCE()
	state, _ := loopback.GenerateStateKey()
	handoffKey, handoffKeyHash, _ := loopback.GenerateHandoffKey()

	// 1. Non-loopback callback_url -> 422 validation_failed.
	badHostRec := doJSON(t, h.router, http.MethodPost, "/api/v1/auth/app/handoffs", "", map[string]any{
		"client_kind":           "desktop",
		"callback_mode":         "loopback_post",
		"callback_url":          "https://attacker.example/auth/callback",
		"code_challenge":        challenge,
		"code_challenge_method": "S256",
		"state":                 state,
		"handoff_key_hash":      handoffKeyHash,
	})
	if badHostRec.Code != http.StatusUnprocessableEntity {
		t.Fatalf("external callback status = %d, want 422; body=%s", badHostRec.Code, badHostRec.Body.String())
	}

	// 2. Non-S256 challenge method -> 422 validation_failed.
	badMethodRec := doJSON(t, h.router, http.MethodPost, "/api/v1/auth/app/handoffs", "", map[string]any{
		"client_kind":           "desktop",
		"callback_mode":         "loopback_post",
		"callback_url":          "http://127.0.0.1:49215/auth/callback",
		"code_challenge":        challenge,
		"code_challenge_method": "plain",
		"state":                 state,
		"handoff_key_hash":      handoffKeyHash,
	})
	if badMethodRec.Code != http.StatusUnprocessableEntity {
		t.Fatalf("plain PKCE status = %d, want 422; body=%s", badMethodRec.Code, badMethodRec.Body.String())
	}

	// Start a valid handoff to test authz + exchange refusals.
	startRec := doJSON(t, h.router, http.MethodPost, "/api/v1/auth/app/handoffs", "", map[string]any{
		"client_kind":           "desktop",
		"callback_mode":         "loopback_post",
		"callback_url":          "http://127.0.0.1:49215/auth/callback",
		"code_challenge":        challenge,
		"code_challenge_method": "S256",
		"state":                 state,
		"handoff_key_hash":      handoffKeyHash,
	})
	var startResp gen.AppAuthHandoffStartResponse
	_ = json.Unmarshal(startRec.Body.Bytes(), &startResp)

	// 3. Complete without auth -> 401; operator without self:write -> 403; cross-tenant account_id -> 404.
	anonRec := doJSON(t, h.router, http.MethodPost, "/api/v1/auth/app/handoffs/"+startResp.HandoffId+"/complete", "", map[string]any{})
	if anonRec.Code != http.StatusUnauthorized {
		t.Fatalf("anonymous complete status = %d, want 401", anonRec.Code)
	}
	opRec := doJSON(t, h.router, http.MethodPost, "/api/v1/auth/app/handoffs/"+startResp.HandoffId+"/complete", h.opJWT, map[string]any{})
	if opRec.Code != http.StatusForbidden {
		t.Fatalf("operator complete status = %d, want 403; body=%s", opRec.Code, opRec.Body.String())
	}
	crossRec := doJSON(t, h.router, http.MethodPost, "/api/v1/auth/app/handoffs/"+startResp.HandoffId+"/complete", h.ownerJWT, map[string]any{
		"account_id": globexAccountID,
	})
	if crossRec.Code != http.StatusNotFound {
		t.Fatalf("cross-tenant complete status = %d, want 404; body=%s", crossRec.Code, crossRec.Body.String())
	}

	// Complete legitimately so we can test exchange refusal uniformity.
	compRec := doJSON(t, h.router, http.MethodPost, "/api/v1/auth/app/handoffs/"+startResp.HandoffId+"/complete", h.ownerJWT, map[string]any{})
	if compRec.Code != http.StatusOK {
		t.Fatalf("complete status = %d, want 200", compRec.Code)
	}
	var compResp gen.AppAuthHandoffCompleteResponse
	_ = json.Unmarshal(compRec.Body.Bytes(), &compResp)

	wrongVerifier, _, _ := loopback.GeneratePKCE()
	refusalCases := []struct {
		name string
		body map[string]any
	}{
		{
			name: "wrong_verifier",
			body: map[string]any{
				"handoff_id":    startResp.HandoffId,
				"exchange_code": compResp.ExchangeCode,
				"code_verifier": wrongVerifier,
				"state":         state,
				"handoff_key":   handoffKey,
			},
		},
		{
			name: "wrong_state",
			body: map[string]any{
				"handoff_id":    startResp.HandoffId,
				"exchange_code": compResp.ExchangeCode,
				"code_verifier": verifier,
				"state":         "st_wrong_state_000000000000",
				"handoff_key":   handoffKey,
			},
		},
		{
			name: "wrong_handoff_key",
			body: map[string]any{
				"handoff_id":    startResp.HandoffId,
				"exchange_code": compResp.ExchangeCode,
				"code_verifier": verifier,
				"state":         state,
				"handoff_key":   "hk_wrong_handoff_key_000000000000000000000",
			},
		},
		{
			name: "unknown_handoff",
			body: map[string]any{
				"handoff_id":    "01J00000000000000000099999",
				"exchange_code": compResp.ExchangeCode,
				"code_verifier": verifier,
				"state":         state,
				"handoff_key":   handoffKey,
			},
		},
	}

	normalizeProblem := func(raw []byte) map[string]any {
		var m map[string]any
		_ = json.Unmarshal(raw, &m)
		delete(m, "request_id")
		delete(m, "trace_id")
		return m
	}

	var canonicalBody string
	for _, tc := range refusalCases {
		rec := doJSON(t, h.router, http.MethodPost, "/api/v1/auth/app/handoffs/exchange", "", tc.body)
		if rec.Code != http.StatusUnauthorized {
			t.Fatalf("%s status = %d, want 401; body=%s", tc.name, rec.Code, rec.Body.String())
		}
		norm, _ := json.Marshal(normalizeProblem(rec.Body.Bytes()))
		if canonicalBody == "" {
			canonicalBody = string(norm)
		} else if string(norm) != canonicalBody {
			t.Fatalf("%s refusal body %s != canonical %s", tc.name, norm, canonicalBody)
		}
	}

	// Consume once, then verify replay matches the exact same canonical 401 body.
	okRec := doJSON(t, h.router, http.MethodPost, "/api/v1/auth/app/handoffs/exchange", "", map[string]any{
		"handoff_id":    startResp.HandoffId,
		"exchange_code": compResp.ExchangeCode,
		"code_verifier": verifier,
		"state":         state,
		"handoff_key":   handoffKey,
	})
	if okRec.Code != http.StatusOK {
		t.Fatalf("valid exchange status = %d, want 200", okRec.Code)
	}
	replayRec := doJSON(t, h.router, http.MethodPost, "/api/v1/auth/app/handoffs/exchange", "", map[string]any{
		"handoff_id":    startResp.HandoffId,
		"exchange_code": compResp.ExchangeCode,
		"code_verifier": verifier,
		"state":         state,
		"handoff_key":   handoffKey,
	})
	if replayRec.Code != http.StatusUnauthorized {
		t.Fatalf("replay status = %d, want 401", replayRec.Code)
	}
	replayNorm, _ := json.Marshal(normalizeProblem(replayRec.Body.Bytes()))
	if string(replayNorm) != canonicalBody {
		t.Fatalf("replay refusal body %s != canonical %s", replayNorm, canonicalBody)
	}

	// Verify zero secrets in structured logs.
	logs := h.logBuf.String()
	for _, secret := range []string{verifier, wrongVerifier, state, handoffKey, handoffKeyHash, compResp.ExchangeCode, compResp.ManualCode, "owner@acme.test"} {
		if strings.Contains(logs, secret) {
			t.Fatalf("secret %q leaked into logs: %s", secret, logs)
		}
	}
}

func TestAC4OpenAPIAndServerComposition(t *testing.T) {
	// Verify completeAppAuthHandoff is protected with self:write and start/exchange are public in authz.gen.go.
	completeAuthz, ok := gen.LookupOperationAuthz("completeAppAuthHandoff")
	if !ok || completeAuthz.Obj != "self" || completeAuthz.Act != "write" {
		t.Fatalf("completeAppAuthHandoff authz = (%+v, %v), want self:write", completeAuthz, ok)
	}
	if !gen.IsPublicOperation("startAppAuthHandoff") {
		t.Fatalf("startAppAuthHandoff should be public in authz.gen.go")
	}
	if !gen.IsPublicOperation("exchangeAppAuthHandoff") {
		t.Fatalf("exchangeAppAuthHandoff should be public in authz.gen.go")
	}
}

type domainAwareAuthorizer struct {
	mu      sync.Mutex
	allowed map[string]bool
	calls   []string
}

func (a *domainAwareAuthorizer) Enforce(_ context.Context, _ string, dom, _, _ string) (bool, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.calls = append(a.calls, dom)
	return a.allowed[dom], nil
}

func newRateLimitedHandler(t *testing.T, trustedProxies []*net.IPNet, limit int) (*Handler, *loopback.Service) {
	t.Helper()
	ctx := context.Background()
	now := time.Date(2026, 12, 12, 12, 0, 0, 0, time.UTC)
	clk := fakes.NewFakeClock(now)

	dbPath := filepath.Join(t.TempDir(), "ratelimit_test.db")
	cs, err := corestore.Open(ctx, corestore.Config{Dialect: corestore.DialectSQLite, DSN: dbPath})
	if err != nil {
		t.Fatalf("corestore.Open: %v", err)
	}
	t.Cleanup(func() { _ = cs.Close() })
	if err := cs.Migrate(ctx); err != nil {
		t.Fatalf("corestore.Migrate: %v", err)
	}
	ls, err := storeloopback.NewStore(cs.DB(), corestore.DialectSQLite, storeloopback.WithClock(clk))
	if err != nil {
		t.Fatalf("storeloopback: %v", err)
	}
	if err := ls.MigrateSQLite(ctx); err != nil {
		t.Fatalf("MigrateSQLite: %v", err)
	}
	sessions, err := authweb.NewSessionService(authweb.SessionConfig{
		DB:     cs.DB(),
		Env:    "local",
		Issuer: "https://hugo.localtest.me",
		Clock:  clk,
		Logger: slog.New(slog.DiscardHandler),
	})
	if err != nil {
		t.Fatalf("NewSessionService: %v", err)
	}
	svc, err := loopback.NewService(loopback.Config{
		Store:           ls,
		Sessions:        sessions,
		AccountResolver: loopback.NewGORMAccountResolver(cs.DB()),
		BaseURL:         "https://hugo.localtest.me",
		Clock:           clk,
		Logger:          slog.New(slog.DiscardHandler),
	})
	if err != nil {
		t.Fatalf("NewService: %v", err)
	}
	h, err := NewHandler(HandlerConfig{
		Service:        svc,
		TrustedProxies: trustedProxies,
		RateLimiter: httpx.NewRateLimiter(httpx.RateLimitConfig{
			Requests: limit,
			Window:   time.Minute,
			Clock:    clk,
		}),
		Clock:  clk,
		Logger: slog.New(slog.DiscardHandler),
	})
	if err != nil {
		t.Fatalf("NewHandler: %v", err)
	}
	return h, svc
}

func TestAC_RateLimit_SpoofedXFFIgnored(t *testing.T) {
	h, _ := newRateLimitedHandler(t, nil, DefaultRateRequests)
	_, challenge, _ := loopback.GeneratePKCE()

	for i := 0; i < DefaultRateRequests+1; i++ {
		state, _ := loopback.GenerateStateKey()
		_, hkHash, _ := loopback.GenerateHandoffKey()
		body, _ := json.Marshal(map[string]any{
			"client_kind":           "desktop",
			"callback_mode":         "loopback_post",
			"callback_url":          "http://127.0.0.1:49215/auth/callback",
			"code_challenge":        challenge,
			"code_challenge_method": "S256",
			"state":                 state,
			"handoff_key_hash":      hkHash,
		})
		req := httptest.NewRequest(http.MethodPost, "/api/v1/auth/app/handoffs", bytes.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		req.RemoteAddr = "198.51.100.77:54321"
		req.Header.Set("X-Forwarded-For", fmt.Sprintf("203.0.113.%d", i+1))
		rec := httptest.NewRecorder()
		h.StartAppAuthHandoff(rec, req, gen.StartAppAuthHandoffParams{})
		if i < DefaultRateRequests {
			if rec.Code != http.StatusCreated {
				t.Fatalf("request %d status = %d, want 201", i+1, rec.Code)
			}
		} else if rec.Code != http.StatusTooManyRequests {
			t.Fatalf("request %d with spoofed XFF status = %d, want 429", i+1, rec.Code)
		}
	}
}

func TestAC_RateLimit_TrustedProxyRightmost(t *testing.T) {
	proxies := ParseTrustedProxies("10.0.0.0/8, 127.0.0.1")
	if len(proxies) != 2 {
		t.Fatalf("ParseTrustedProxies returned %d entries, want 2", len(proxies))
	}
	h, _ := newRateLimitedHandler(t, proxies, 2)
	_, challenge, _ := loopback.GeneratePKCE()

	send := func(xff string) int {
		state, _ := loopback.GenerateStateKey()
		_, hkHash, _ := loopback.GenerateHandoffKey()
		body, _ := json.Marshal(map[string]any{
			"client_kind":           "desktop",
			"callback_mode":         "loopback_post",
			"callback_url":          "http://127.0.0.1:49215/auth/callback",
			"code_challenge":        challenge,
			"code_challenge_method": "S256",
			"state":                 state,
			"handoff_key_hash":      hkHash,
		})
		req := httptest.NewRequest(http.MethodPost, "/api/v1/auth/app/handoffs", bytes.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		req.RemoteAddr = "10.0.1.5:44321"
		req.Header.Add("X-Forwarded-For", xff)
		rec := httptest.NewRecorder()
		h.StartAppAuthHandoff(rec, req, gen.StartAppAuthHandoffParams{})
		return rec.Code
	}

	// Changing spoofed leftmost IP while real rightmost untrusted IP stays 203.0.113.9 must share one bucket!
	if code := send("198.51.100.1, 203.0.113.9"); code != http.StatusCreated {
		t.Fatalf("req 1 = %d, want 201", code)
	}
	if code := send("198.51.100.2, 203.0.113.9, 10.0.2.8"); code != http.StatusCreated {
		t.Fatalf("req 2 = %d, want 201", code)
	}
	if code := send("198.51.100.3, 203.0.113.9"); code != http.StatusTooManyRequests {
		t.Fatalf("req 3 from same rightmost client IP = %d, want 429", code)
	}
	// A different real client behind the same trusted proxy still has its own bucket.
	if code := send("198.51.100.3, 203.0.113.10"); code != http.StatusCreated {
		t.Fatalf("other real client IP = %d, want 201", code)
	}
}

func TestAC_OverrideAccountEnforcesCasbinInTargetDomain(t *testing.T) {
	ctx := context.Background()
	now := time.Date(2026, 12, 12, 12, 0, 0, 0, time.UTC)
	clk := fakes.NewFakeClock(now)

	const memberTargetAccountID = "01J00000000000000000000030"
	const nonMemberAccountID = "01J00000000000000000000040"

	dbPath := filepath.Join(t.TempDir(), "override_authz_test.db")
	cs, err := corestore.Open(ctx, corestore.Config{Dialect: corestore.DialectSQLite, DSN: dbPath})
	if err != nil {
		t.Fatalf("corestore.Open: %v", err)
	}
	t.Cleanup(func() { _ = cs.Close() })
	if err := cs.Migrate(ctx); err != nil {
		t.Fatalf("corestore.Migrate: %v", err)
	}
	ls, err := storeloopback.NewStore(cs.DB(), corestore.DialectSQLite, storeloopback.WithClock(clk))
	if err != nil {
		t.Fatalf("storeloopback: %v", err)
	}
	if err := ls.MigrateSQLite(ctx); err != nil {
		t.Fatalf("MigrateSQLite: %v", err)
	}

	dn := "Owner Acme"
	for _, acct := range []corestore.Account{
		{ID: acmeAccountID, Name: "Acme", Slug: "acme", PlanID: "pro", CreatedAt: now},
		{ID: memberTargetAccountID, Name: "Beta", Slug: "beta", PlanID: "pro", CreatedAt: now},
		{ID: nonMemberAccountID, Name: "Foreign", Slug: "foreign", PlanID: "pro", CreatedAt: now},
	} {
		_ = cs.Accounts().Put(ctx, acct)
	}
	_ = cs.Users().Put(ctx, corestore.User{ID: ownerUserID, Email: "owner@acme.test", DisplayName: &dn, AuthType: "sso", Status: "active", CreatedAt: now})
	// User is member of acme (home) AND beta (memberTarget), but NOT foreign (nonMember).
	_ = cs.Memberships().Put(ports.WithAccount(ctx, acmeAccountID), corestore.Membership{
		ID: "01J00000000000000000000060", AccountID: acmeAccountID, UserID: ownerUserID, CreatedAt: now,
	})
	_ = cs.Memberships().Put(ports.WithAccount(ctx, memberTargetAccountID), corestore.Membership{
		ID: "01J00000000000000000000061", AccountID: memberTargetAccountID, UserID: ownerUserID, CreatedAt: now,
	})

	sessions, err := authweb.NewSessionService(authweb.SessionConfig{
		DB:     cs.DB(),
		Env:    "local",
		Issuer: "https://hugo.localtest.me",
		Clock:  clk,
		Logger: slog.New(slog.DiscardHandler),
	})
	if err != nil {
		t.Fatalf("NewSessionService: %v", err)
	}
	svc, err := loopback.NewService(loopback.Config{
		Store:           ls,
		Sessions:        sessions,
		AccountResolver: loopback.NewGORMAccountResolver(cs.DB()),
		BaseURL:         "https://hugo.localtest.me",
		Clock:           clk,
		Logger:          slog.New(slog.DiscardHandler),
	})
	if err != nil {
		t.Fatalf("NewService: %v", err)
	}

	authz := &domainAwareAuthorizer{
		allowed: map[string]bool{
			enforcer.DomainForAccount(acmeAccountID):         true,
			enforcer.DomainForAccount(memberTargetAccountID): false,
		},
	}
	auditor := enforcer.NewMemoryAuditRecorder()
	handler, err := NewHandler(HandlerConfig{
		Service:     svc,
		Authorizer:  authz,
		Auditor:     auditor,
		RateLimiter: httpx.NewRateLimiter(httpx.RateLimitConfig{Requests: 1000, Window: time.Minute, Clock: clk}),
		Clock:       clk,
		Logger:      slog.New(slog.DiscardHandler),
	})
	if err != nil {
		t.Fatalf("NewHandler: %v", err)
	}

	startHandoff := func() string {
		_, ch, _ := loopback.GeneratePKCE()
		sk, _ := loopback.GenerateStateKey()
		_, hkHash, _ := loopback.GenerateHandoffKey()
		cb := "http://127.0.0.1:49215/auth/callback"
		resp, err := svc.Start(ctx, gen.AppAuthHandoffStartRequest{
			ClientKind:          gen.AppAuthClientKindDesktop,
			CallbackMode:        gen.AppAuthCallbackModeLoopbackPost,
			CallbackUrl:         &cb,
			CodeChallenge:       ch,
			CodeChallengeMethod: gen.S256,
			State:               sk,
			HandoffKeyHash:      hkHash,
		})
		if err != nil {
			t.Fatalf("svc.Start: %v", err)
		}
		return resp.HandoffId
	}

	callComplete := func(handoffID string, acctOverride string) *httptest.ResponseRecorder {
		raw, _ := json.Marshal(map[string]any{"account_id": acctOverride})
		req := httptest.NewRequest(http.MethodPost, "/api/v1/auth/app/handoffs/"+handoffID+"/complete", bytes.NewReader(raw))
		req.Header.Set("Content-Type", "application/json")
		p := enforcer.Principal{
			Subject:     enforcer.SubjectForUser(ownerUserID),
			UserID:      ownerUserID,
			AccountID:   acmeAccountID,
			AccountSlug: "acme",
			Email:       "owner@acme.test",
			DisplayName: dn,
		}
		req = req.WithContext(enforcer.WithPrincipal(req.Context(), p))
		rec := httptest.NewRecorder()
		handler.CompleteAppAuthHandoff(rec, req, handoffID, gen.CompleteAppAuthHandoffParams{})
		return rec
	}

	// 1. Non-member override -> 404, cross-tenant audit written, Enforce NEVER called with foreign domain.
	h1 := startHandoff()
	recForeign := callComplete(h1, nonMemberAccountID)
	if recForeign.Code != http.StatusNotFound {
		t.Fatalf("non-member override status = %d, want 404; body=%s", recForeign.Code, recForeign.Body.String())
	}
	if len(authz.calls) != 0 {
		t.Fatalf("Enforce must not be called for non-member foreign account, got calls=%v", authz.calls)
	}
	events := auditor.Events()
	if len(events) != 1 || events[0].Reason != "cross_tenant" || events[0].Status != http.StatusNotFound {
		t.Fatalf("expected cross_tenant audit row, got %+v", events)
	}

	// 2. Member override where home allows self:write but target denies self:write -> 403 + target refusal audit!
	recDenied := callComplete(h1, memberTargetAccountID)
	if recDenied.Code != http.StatusForbidden {
		t.Fatalf("target-denied override status = %d, want 403; body=%s", recDenied.Code, recDenied.Body.String())
	}
	events = auditor.Events()
	if len(events) != 2 || events[1].AccountID != memberTargetAccountID || events[1].Status != http.StatusForbidden {
		t.Fatalf("expected 403 audit row scoped to target account %s, got %+v", memberTargetAccountID, events)
	}

	// 3. Member override where target allows self:write -> 200 and persisted row bound to target account!
	authz.allowed[enforcer.DomainForAccount(memberTargetAccountID)] = true
	recAllowed := callComplete(h1, memberTargetAccountID)
	if recAllowed.Code != http.StatusOK {
		t.Fatalf("target-allowed override status = %d, want 200; body=%s", recAllowed.Code, recAllowed.Body.String())
	}
	row, err := ls.Get(ctx, h1)
	if err != nil {
		t.Fatalf("ls.Get: %v", err)
	}
	if row.AccountID == nil || *row.AccountID != memberTargetAccountID {
		t.Fatalf("row.AccountID = %v, want %s", row.AccountID, memberTargetAccountID)
	}
}
