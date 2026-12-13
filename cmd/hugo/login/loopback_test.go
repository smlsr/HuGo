package login

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/url"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/go-chi/chi/v5"

	"github.com/hugo-ai/hugo/api/gen"
	clicore "github.com/hugo-ai/hugo/cmd/hugo/core"
	"github.com/hugo-ai/hugo/internal/auth/loopback"
	authweb "github.com/hugo-ai/hugo/internal/auth/web"
	"github.com/hugo-ai/hugo/internal/authz/enforcer"
	authzload "github.com/hugo-ai/hugo/internal/authz/load"
	"github.com/hugo-ai/hugo/internal/cloud/api/authloopback"
	"github.com/hugo-ai/hugo/internal/httpx"
	corestore "github.com/hugo-ai/hugo/internal/store/core"
	storeloopback "github.com/hugo-ai/hugo/internal/store/loopback"
	"github.com/hugo-ai/hugo/pkg/ports"
	"github.com/hugo-ai/hugo/pkg/ports/core/fakes"
)

const (
	testAccountID = "01J00000000000000000000010"
	testUserID    = "01J00000000000000000000001"
)

type staticAuth struct {
	principal enforcer.Principal
}

func (a staticAuth) Authenticate(_ context.Context, r *http.Request) (enforcer.Principal, error) {
	if r.Header.Get("Authorization") == "Bearer owner-jwt" {
		return a.principal, nil
	}
	return enforcer.Principal{}, enforcer.ErrUnauthenticated
}

func newCloudTestServer(t *testing.T) (*httptest.Server, *fakes.FakeClock) {
	t.Helper()
	ctx := context.Background()
	now := time.Date(2026, 12, 12, 12, 0, 0, 0, time.UTC)
	clk := fakes.NewFakeClock(now)

	dbPath := filepath.Join(t.TempDir(), "cli_login_test.db")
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
	ls, err := storeloopback.NewStore(cs.DB(), corestore.DialectSQLite, storeloopback.WithClock(clk))
	if err != nil {
		t.Fatalf("storeloopback: %v", err)
	}
	if err := ls.MigrateSQLite(ctx); err != nil {
		t.Fatalf("MigrateSQLite: %v", err)
	}

	dn := "Owner Acme"
	_ = cs.Accounts().Put(ctx, corestore.Account{ID: testAccountID, Name: "Acme", Slug: "acme", PlanID: "pro", CreatedAt: now})
	_ = cs.Users().Put(ctx, corestore.User{ID: testUserID, Email: "owner@acme.test", DisplayName: &dn, AuthType: "sso", Status: "active", CreatedAt: now})
	_ = cs.Memberships().Put(ports.WithAccount(ctx, testAccountID), corestore.Membership{
		ID: "01J00000000000000000000050", AccountID: testAccountID, UserID: testUserID, CreatedAt: now,
	})
	_, _ = authzload.NewLoader(cs, nil).LoadDefault(ctx)

	enf, err := enforcer.New(enforcer.Config{DB: cs.DB(), Logger: slog.New(slog.DiscardHandler)})
	if err != nil {
		t.Fatalf("enforcer.New: %v", err)
	}
	t.Cleanup(func() { _ = enf.Close(context.Background()) })
	_, _ = enf.AddGroupingPolicy(ctx, enforcer.SubjectForUser(testUserID), "role:owner", enforcer.DomainForAccount(testAccountID))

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

	var srvURL string
	svc, err := loopback.NewService(loopback.Config{
		Store:           ls,
		Sessions:        sessions,
		AccountResolver: loopback.NewGORMAccountResolver(cs.DB()),
		BaseURL:         "https://hugo.localtest.me",
		Clock:           clk,
		Logger:          slog.New(slog.DiscardHandler),
	})
	if err != nil {
		t.Fatalf("loopback.NewService: %v", err)
	}
	handler, err := authloopback.NewHandler(authloopback.HandlerConfig{
		Service:     svc,
		Enforcer:    enf,
		Auditor:     enforcer.NewMemoryAuditRecorder(),
		RateLimiter: httpx.NewRateLimiter(httpx.RateLimitConfig{Requests: 1000, Window: time.Minute, Clock: clk}),
		Clock:       clk,
		Logger:      slog.New(slog.DiscardHandler),
	})
	if err != nil {
		t.Fatalf("NewHandler: %v", err)
	}
	mw, err := enforcer.NewMiddleware(enforcer.MiddlewareConfig{
		Enforcer: enf,
		Authenticator: staticAuth{principal: enforcer.Principal{
			Subject:     enforcer.SubjectForUser(testUserID),
			UserID:      testUserID,
			AccountID:   testAccountID,
			AccountSlug: "acme",
			Email:       "owner@acme.test",
			DisplayName: dn,
		}},
		Auditor: enforcer.NewMemoryAuditRecorder(),
		Clock:   clk,
	})
	if err != nil {
		t.Fatalf("NewMiddleware: %v", err)
	}

	r := chi.NewRouter()
	r.Use(httpx.RequestID)
	r.Use(mw.Handler)
	gen.HandlerFromMux(authloopback.WrapServer(gen.Unimplemented{}, handler), r)

	ts := httptest.NewServer(r)
	srvURL = ts.URL
	_ = srvURL
	t.Cleanup(ts.Close)
	return ts, clk
}

func completeInBrowser(t *testing.T, cloudBaseURL, handoffID string) gen.AppAuthHandoffCompleteResponse {
	t.Helper()
	req, _ := http.NewRequest(http.MethodPost, cloudBaseURL+"/api/v1/auth/app/handoffs/"+handoffID+"/complete", strings.NewReader(`{}`))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer owner-jwt")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("complete HTTP: %v", err)
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		b, _ := io.ReadAll(resp.Body)
		t.Fatalf("complete status = %d, want 200; body=%s", resp.StatusCode, string(b))
	}
	var out gen.AppAuthHandoffCompleteResponse
	if err := json.NewDecoder(resp.Body).Decode(&out); err != nil {
		t.Fatalf("decode complete resp: %v", err)
	}
	return out
}

func TestAC1CLILoopbackPostAndSessionPersist(t *testing.T) {
	ts, _ := newCloudTestServer(t)
	secrets := fakes.NewMemorySecrets()
	var out bytes.Buffer

	res, err := Run(context.Background(), Config{
		BaseURL: ts.URL,
		Secrets: secrets,
		Out:     &out,
		Timeout: 10 * time.Second,
		OpenBrowser: func(loginURL string) error {
			parsed, err := url.Parse(loginURL)
			if err != nil {
				t.Errorf("parse loginURL: %v", err)
				return err
			}
			handoffID := parsed.Query().Get("handoff")
			fragValues, _ := url.ParseQuery(parsed.Fragment)
			handoffKey := fragValues.Get("handoff_key")
			go func() {
				comp := completeInBrowser(t, ts.URL, handoffID)
				body, _ := json.Marshal(CallbackPayload{
					HandoffID:    comp.HandoffId,
					ExchangeCode: comp.ExchangeCode,
					State:        comp.State,
				})
				req, _ := http.NewRequest(http.MethodPost, *comp.CallbackUrl, bytes.NewReader(body))
				req.Header.Set("Content-Type", "application/json")
				req.Header.Set("Origin", ts.URL)
				req.Header.Set(HandoffKeyHeader, handoffKey)
				resp, postErr := http.DefaultClient.Do(req)
				if postErr != nil {
					t.Errorf("loopback POST: %v", postErr)
					return
				}
				defer func() { _ = resp.Body.Close() }()
				if resp.StatusCode != http.StatusOK {
					t.Errorf("loopback POST status = %d, want 200", resp.StatusCode)
				}
				if gotOrigin := resp.Header.Get("Access-Control-Allow-Origin"); gotOrigin != ts.URL {
					t.Errorf("ACAO = %q, want %q", gotOrigin, ts.URL)
				}
			}()
			return nil
		},
	})
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if res.UsedManual || res.TokenClass != string(gen.TokenClassInteractiveApp) {
		t.Fatalf("unexpected result: %+v", res)
	}

	tok, err := secrets.Get(context.Background(), clicore.SessionTokenSecretRef)
	if err != nil || len(tok) == 0 {
		t.Fatalf("expected access_token persisted under %s: err=%v", clicore.SessionTokenSecretRef, err)
	}
	if _, err := secrets.Get(context.Background(), clicore.RefreshTokenSecretRef); err != nil {
		t.Fatalf("expected refresh_token persisted under %s: err=%v", clicore.RefreshTokenSecretRef, err)
	}
	if strings.Contains(out.String(), tok) {
		t.Fatalf("access token must never be printed to CLI stdout")
	}
}

func TestAC2CLIManualCodeFallback(t *testing.T) {
	ts, _ := newCloudTestServer(t)
	secrets := fakes.NewMemorySecrets()
	pr, pw := io.Pipe()

	res, err := Run(context.Background(), Config{
		BaseURL:     ts.URL,
		Secrets:     secrets,
		ManualOnly:  true,
		ManualInput: pr,
		Timeout:     10 * time.Second,
		OpenBrowser: func(loginURL string) error {
			parsed, _ := url.Parse(loginURL)
			handoffID := parsed.Query().Get("handoff")
			go func() {
				comp := completeInBrowser(t, ts.URL, handoffID)
				_, _ = io.WriteString(pw, comp.ManualCode+"\n")
				_ = pw.Close()
			}()
			return nil
		},
	})
	if err != nil {
		t.Fatalf("Run manual fallback: %v", err)
	}
	if !res.UsedManual {
		t.Fatalf("expected UsedManual = true")
	}
	if _, err := secrets.Get(context.Background(), clicore.SessionTokenSecretRef); err != nil {
		t.Fatalf("expected access_token persisted under %s: %v", clicore.SessionTokenSecretRef, err)
	}
}

func TestAC3CLIRefusesWildcardCORSAndBadOrigin(t *testing.T) {
	state, _ := loopback.GenerateStateKey()
	handoffKey, _, _ := loopback.GenerateHandoffKey()
	ln, err := NewListener("https://hugo.localtest.me", state, handoffKey)
	if err != nil {
		t.Fatalf("NewListener: %v", err)
	}
	defer func() { _ = ln.Close() }()

	// GET must return 405 Method Not Allowed.
	getResp, err := http.Get(ln.CallbackURL())
	if err != nil {
		t.Fatalf("GET loopback: %v", err)
	}
	_ = getResp.Body.Close()
	if getResp.StatusCode != http.StatusMethodNotAllowed {
		t.Fatalf("GET status = %d, want 405", getResp.StatusCode)
	}

	// Wrong Origin POST must return 403 and never Access-Control-Allow-Origin: *.
	req, _ := http.NewRequest(http.MethodPost, ln.CallbackURL(), strings.NewReader(`{"exchange_code":"abc","state":"`+state+`"}`))
	req.Header.Set("Origin", "https://attacker.example")
	req.Header.Set(HandoffKeyHeader, handoffKey)
	badOriginResp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("POST bad origin: %v", err)
	}
	_ = badOriginResp.Body.Close()
	if badOriginResp.StatusCode != http.StatusForbidden {
		t.Fatalf("bad origin status = %d, want 403", badOriginResp.StatusCode)
	}
	if badOriginResp.Header.Get("Access-Control-Allow-Origin") != "" {
		t.Fatalf("unexpected ACAO on bad origin: %q", badOriginResp.Header.Get("Access-Control-Allow-Origin"))
	}

	// Preflight from allowed origin must echo exact origin, never "*".
	optReq, _ := http.NewRequest(http.MethodOptions, ln.CallbackURL(), nil)
	optReq.Header.Set("Origin", "https://hugo.localtest.me")
	optResp, err := http.DefaultClient.Do(optReq)
	if err != nil {
		t.Fatalf("OPTIONS loopback: %v", err)
	}
	_ = optResp.Body.Close()
	if optResp.StatusCode != http.StatusNoContent {
		t.Fatalf("OPTIONS status = %d, want 204", optResp.StatusCode)
	}
	if got := optResp.Header.Get("Access-Control-Allow-Origin"); got != "https://hugo.localtest.me" {
		t.Fatalf("OPTIONS ACAO = %q, want exact origin", got)
	}
}

func TestCLISecretRefsMatchCore(t *testing.T) {
	if DefaultSessionTokenRef != clicore.SessionTokenSecretRef {
		t.Fatalf("DefaultSessionTokenRef = %q, want %q", DefaultSessionTokenRef, clicore.SessionTokenSecretRef)
	}
	if DefaultRefreshTokenRef != clicore.RefreshTokenSecretRef {
		t.Fatalf("DefaultRefreshTokenRef = %q, want %q", DefaultRefreshTokenRef, clicore.RefreshTokenSecretRef)
	}
}

func TestCanonicalOriginNormalization(t *testing.T) {
	cases := []struct {
		in      string
		want    string
		wantErr bool
	}{
		{in: "https://hugo.localtest.me:443", want: "https://hugo.localtest.me"},
		{in: "https://HUGO.LocalTest.ME:443/", want: "https://hugo.localtest.me"},
		{in: "http://hugo.localtest.me:80", want: "http://hugo.localtest.me"},
		{in: "https://hugo.localtest.me:8443", want: "https://hugo.localtest.me:8443"},
		{in: "http://[::1]:80", want: "http://[::1]"},
		{in: "http://[::1]:8080", want: "http://[::1]:8080"},
		{in: "https://user:pass@hugo.localtest.me", wantErr: true},
		{in: "https://hugo.localtest.me/extra", wantErr: true},
		{in: "https://hugo.localtest.me?q=1", wantErr: true},
		{in: "https://hugo.localtest.me#frag", wantErr: true},
		{in: "ftp://hugo.localtest.me", wantErr: true},
	}
	for _, tc := range cases {
		got, err := canonicalOrigin(tc.in)
		if tc.wantErr {
			if err == nil {
				t.Errorf("canonicalOrigin(%q) = %q, want error", tc.in, got)
			}
			continue
		}
		if err != nil {
			t.Errorf("canonicalOrigin(%q) unexpected err: %v", tc.in, err)
			continue
		}
		if got != tc.want {
			t.Errorf("canonicalOrigin(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}
}
