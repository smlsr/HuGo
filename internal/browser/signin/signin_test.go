package signin_test

import (
	"bytes"
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"net/url"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	_ "modernc.org/sqlite"

	"github.com/hugo-ai/hugo/cmd/hugo-fakes/browsermcp"
	"github.com/hugo-ai/hugo/internal/agent/loop"
	"github.com/hugo-ai/hugo/internal/agent/park"
	botapp "github.com/hugo-ai/hugo/internal/bot/app"
	"github.com/hugo-ai/hugo/internal/browser/cloudmcp"
	"github.com/hugo-ai/hugo/internal/browser/live"
	"github.com/hugo-ai/hugo/internal/browser/signin"
	"github.com/hugo-ai/hugo/internal/mfa"
	"github.com/hugo-ai/hugo/internal/policy/audit"
	"github.com/hugo-ai/hugo/internal/policy/cel"
	policyengine "github.com/hugo-ai/hugo/internal/policy/engine"
	"github.com/hugo-ai/hugo/internal/store/approvals"
	"github.com/hugo-ai/hugo/internal/store/browserbackends"
	"github.com/hugo-ai/hugo/internal/store/capabilities"
	"github.com/hugo-ai/hugo/internal/store/computers"
	"github.com/hugo-ai/hugo/internal/store/migrate"
	prodcapstore "github.com/hugo-ai/hugo/internal/store/prodcap"
	"github.com/hugo-ai/hugo/internal/tools/ask"
	"github.com/hugo-ai/hugo/internal/vault"
	"github.com/hugo-ai/hugo/pkg/ports"
	"github.com/hugo-ai/hugo/pkg/ports/core/fakes"
	"github.com/hugo-ai/hugo/pkg/ports/prodcap"
)

// ---------------------------------------------------------------------------
// Deterministic test harness helpers
// ---------------------------------------------------------------------------

type syncedBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (b *syncedBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.Write(p)
}

func (b *syncedBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.String()
}

func newCaptureLogger() (*slog.Logger, *syncedBuffer) {
	buf := &syncedBuffer{}
	h := slog.NewJSONHandler(buf, &slog.HandlerOptions{Level: slog.LevelDebug})
	return slog.New(h), buf
}

func collectBusPayloads(mb *fakes.MemoryBus, topics ...string) string {
	var b strings.Builder
	for _, topic := range topics {
		for _, msg := range mb.Published(topic) {
			b.Write(msg.Payload)
			b.WriteByte('\n')
		}
	}
	return b.String()
}

// fakeParkResumer implements signin.Resumer (the exact contract satisfied by
// *park.Manager) so tests can assert waiting_user checkpoints and resumed outcomes.
type fakeParkResumer struct {
	mu      sync.Mutex
	parked  map[string]park.WaitUserRequest
	resumed map[string]park.ResumeRequest
}

func newFakeParkResumer() *fakeParkResumer {
	return &fakeParkResumer{
		parked:  make(map[string]park.WaitUserRequest),
		resumed: make(map[string]park.ResumeRequest),
	}
}

func (r *fakeParkResumer) RecordPark(runID string, req park.WaitUserRequest) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.parked[runID] = req
}

func (r *fakeParkResumer) Resume(_ context.Context, req park.ResumeRequest) (*park.Result, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.resumed[req.RunID] = req
	return &park.Result{
		RunID:  req.RunID,
		Status: loop.StatusDone,
	}, nil
}

func (r *fakeParkResumer) LastResume(runID string) (park.ResumeRequest, bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	req, ok := r.resumed[runID]
	return req, ok
}

// typedCall records one browser Session.Type invocation.
type typedCall struct {
	Ref    string
	Text   string
	Secret bool
	Clear  bool
	Submit bool
}

// fixtureSession is a real cookie-jar-backed ports.BrowserSession driving the
// fixture login HTTP server and recording all typed inputs, snapshots, and URLs.
type fixtureSession struct {
	mu          sync.Mutex
	id          string
	currentURL  string
	title       string
	lastBody    string
	client      *http.Client
	typed       []typedCall
	snapshots   []string
	screenshots [][]byte
	liveView    ports.LiveViewHandoff
	typeErr     error
	onType      func(ref, text string, opts ports.BrowserTypeOpts)
}

func newFixtureSession(id, startURL string) *fixtureSession {
	jar, _ := cookiejar.New(nil)
	return &fixtureSession{
		id:         id,
		currentURL: startURL,
		client:     &http.Client{Jar: jar, Timeout: 5 * time.Second},
	}
}

func (s *fixtureSession) ID() string { return s.id }
func (s *fixtureSession) BackendKind() ports.BrowserBackendKind {
	return ports.BrowserBackendBoxChromeDP
}
func (s *fixtureSession) RemoteSessionID() string { return "" }
func (s *fixtureSession) RemoteContextID() string { return "" }

func (s *fixtureSession) Navigate(ctx context.Context, rawURL string, _ ports.BrowserNavigateOpts) (ports.BrowserPageInfo, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if strings.HasPrefix(rawURL, "http://127.0.0.1") || strings.HasPrefix(rawURL, "http://localhost") {
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, rawURL, nil)
		if err != nil {
			return ports.BrowserPageInfo{}, err
		}
		resp, err := s.client.Do(req)
		if err != nil {
			return ports.BrowserPageInfo{}, err
		}
		defer resp.Body.Close()
		body, _ := io.ReadAll(resp.Body)
		s.currentURL = resp.Request.URL.String()
		s.lastBody = string(body)
		s.title = extractTitle(s.lastBody)
		return ports.BrowserPageInfo{URL: s.currentURL, Title: s.title, TabID: "tab-1"}, nil
	}
	s.currentURL = rawURL
	return ports.BrowserPageInfo{URL: rawURL, TabID: "tab-1"}, nil
}

func (s *fixtureSession) HumanSignInFormSubmit(ctx context.Context, loginURL, user, pass string) (string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	form := url.Values{}
	form.Set("username", user)
	form.Set("password", pass)
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, loginURL, strings.NewReader(form.Encode()))
	if err != nil {
		return "", err
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	resp, err := s.client.Do(req)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(resp.Body)
	s.currentURL = resp.Request.URL.String()
	s.lastBody = string(body)
	s.title = extractTitle(s.lastBody)
	return s.lastBody, nil
}

func (s *fixtureSession) Snapshot(_ context.Context, _ ports.BrowserSnapshotOpts) (ports.BrowserSnapshot, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	snap := fmt.Sprintf("url=%s title=%s body=%s", s.currentURL, s.title, s.lastBody)
	s.snapshots = append(s.snapshots, snap)
	return ports.BrowserSnapshot{
		Page:        ports.BrowserPageInfo{URL: s.currentURL, Title: s.title, TabID: "tab-1"},
		BackendKind: ports.BrowserBackendBoxChromeDP,
		Nodes:       []ports.BrowserNode{{Ref: "body", Role: "document", Name: s.lastBody}},
		Tainted:     true,
	}, nil
}

func (s *fixtureSession) Screenshot(_ context.Context, _ ports.BrowserScreenshotOpts) (ports.BrowserScreenshot, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	img := []byte("PNG-MASKED-FRAME:" + s.currentURL)
	s.screenshots = append(s.screenshots, img)
	return ports.BrowserScreenshot{Data: img, MIMEType: "image/png", Tainted: true}, nil
}

func (s *fixtureSession) Click(context.Context, string, ports.BrowserClickOpts) error { return nil }

func (s *fixtureSession) Type(_ context.Context, ref, text string, opts ports.BrowserTypeOpts) error {
	s.mu.Lock()
	err := s.typeErr
	cb := s.onType
	if err == nil {
		s.typed = append(s.typed, typedCall{
			Ref:    ref,
			Text:   text,
			Secret: opts.Secret,
			Clear:  opts.ClearFirst,
			Submit: opts.Submit,
		})
	}
	s.mu.Unlock()
	if cb != nil && err == nil {
		cb(ref, text, opts)
	}
	return err
}

func (s *fixtureSession) Select(context.Context, string, []string) error { return nil }
func (s *fixtureSession) Press(context.Context, string) error            { return nil }
func (s *fixtureSession) Extract(_ context.Context, _ ports.BrowserExtractRequest) (ports.BrowserExtractResult, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return ports.BrowserExtractResult{Text: s.lastBody, Tainted: true}, nil
}
func (s *fixtureSession) Wait(context.Context, ports.BrowserWaitOpts) error { return nil }

func (s *fixtureSession) Tabs(_ context.Context) ([]ports.BrowserTab, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return []ports.BrowserTab{{ID: "tab-1", URL: s.currentURL, Title: s.title, Active: true}}, nil
}

func (s *fixtureSession) Upload(context.Context, ports.BrowserUploadRequest) error { return nil }
func (s *fixtureSession) Download(context.Context, ports.BrowserDownloadRequest) (ports.BrowserDownloadResult, error) {
	return ports.BrowserDownloadResult{}, nil
}

func (s *fixtureSession) LiveView(_ context.Context) (ports.LiveViewHandoff, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.liveView, nil
}

func (s *fixtureSession) Close() error { return nil }

func (s *fixtureSession) TypedCalls() []typedCall {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([]typedCall, len(s.typed))
	copy(out, s.typed)
	return out
}

func extractTitle(html string) string {
	start := strings.Index(html, "<title>")
	end := strings.Index(html, "</title>")
	if start >= 0 && end > start+7 {
		return html[start+7 : end]
	}
	return ""
}

// decryptSpyVault wraps *vault.Service and counts every secret-decrypting call
// so CR-003 tests prove zero decryptions happen on mismatched origins.
type decryptSpyVault struct {
	inner        *vault.Service
	decryptCalls atomic.Int32
}

func (v *decryptSpyVault) ListMeta(ctx context.Context, opts ports.ListOpts) (ports.Page[ports.CredentialMeta], error) {
	return v.inner.ListMeta(ctx, opts)
}
func (v *decryptSpyVault) GetMeta(ctx context.Context, id string) (ports.CredentialMeta, error) {
	return v.inner.GetMeta(ctx, id)
}
func (v *decryptSpyVault) Create(ctx context.Context, req ports.CredentialCreateRequest) (ports.CredentialMeta, error) {
	return v.inner.Create(ctx, req)
}
func (v *decryptSpyVault) Rotate(ctx context.Context, req ports.CredentialRotateRequest) (ports.CredentialMeta, error) {
	return v.inner.Rotate(ctx, req)
}
func (v *decryptSpyVault) Revoke(ctx context.Context, id string, revokedAt time.Time) error {
	return v.inner.Revoke(ctx, id, revokedAt)
}
func (v *decryptSpyVault) SetBotGrants(ctx context.Context, credentialID string, botIDs []string, grantedBy string) error {
	return v.inner.SetBotGrants(ctx, credentialID, botIDs, grantedBy)
}
func (v *decryptSpyVault) ResolveForAction(ctx context.Context, req ports.ResolveCredentialRequest) (ports.ResolvedCredential, error) {
	v.decryptCalls.Add(1)
	return v.inner.ResolveForAction(ctx, req)
}
func (v *decryptSpyVault) ResolveForRedirectChain(ctx context.Context, req ports.ResolveCredentialRequest, chain []string) (ports.ResolvedCredential, error) {
	v.decryptCalls.Add(1)
	return v.inner.ResolveForRedirectChain(ctx, req, chain)
}

func openMigratedBotSQLite(t *testing.T) (string, *sql.DB) {
	t.Helper()
	ctx := context.Background()
	dbFile := filepath.Join(t.TempDir(), "signin-bot.db")

	runner, err := migrate.OpenBot(ctx, dbFile)
	if err != nil {
		t.Fatalf("migrate.OpenBot: %v", err)
	}
	if _, err := runner.Up(ctx); err != nil {
		_ = runner.Close()
		t.Fatalf("migrate.OpenBot Up: %v", err)
	}
	if err := runner.Close(); err != nil {
		t.Fatalf("close bot migrator: %v", err)
	}

	sqlDB, err := sql.Open("sqlite", dbFile)
	if err != nil {
		t.Fatalf("sql.Open sqlite: %v", err)
	}
	sqlDB.SetMaxOpenConns(1)
	if _, err := sqlDB.ExecContext(ctx, "PRAGMA foreign_keys = ON; PRAGMA journal_mode = WAL; PRAGMA busy_timeout = 5000;"); err != nil {
		_ = sqlDB.Close()
		t.Fatalf("sqlite pragmas: %v", err)
	}
	t.Cleanup(func() { _ = sqlDB.Close() })
	return dbFile, sqlDB
}

func openAuditChainAndRecorder(t *testing.T, db *sql.DB, clk ports.Clock) (*approvals.AuditChain, *audit.Recorder) {
	t.Helper()
	appStore, err := approvals.Open(approvals.DialectSQLite, db, approvals.WithClock(clk))
	if err != nil {
		t.Fatalf("approvals.Open: %v", err)
	}
	chain := appStore.AuditChain()
	rec := audit.New(chain, audit.WithClock(clk))
	return chain, rec
}

func newTestEnvelopeCipher(t *testing.T) browserbackends.EnvelopeCipher {
	t.Helper()
	kek := make([]byte, 32)
	if _, err := rand.Read(kek); err != nil {
		t.Fatalf("rand kek: %v", err)
	}
	wrapper, err := browserbackends.NewStaticKMSWrapper(kek)
	if err != nil {
		t.Fatalf("static kms wrapper: %v", err)
	}
	cipher, err := browserbackends.NewEnvelopeCipher(wrapper)
	if err != nil {
		t.Fatalf("envelope cipher: %v", err)
	}
	return cipher
}

func newGrantedPolicyEngine(t *testing.T) *policyengine.Engine {
	t.Helper()
	rs, err := cel.Compile([]cel.RuleSpec{
		{
			ID:                "grant-browser-type-secret",
			Scope:             cel.ScopeUser,
			When:              `action.tool == "browser_type"`,
			Then:              ports.PolicyOutcomeAllow,
			GrantedOnKindCard: true,
		},
		{
			ID:                "grant-browser-use-credential",
			Scope:             cel.ScopeUser,
			When:              `action.tool == "browser_use_credential"`,
			Then:              ports.PolicyOutcomeAllow,
			GrantedOnKindCard: true,
		},
		{
			ID:                "grant-mfa-totp",
			Scope:             cel.ScopeUser,
			When:              `action.tool == "mfa_totp"`,
			Then:              ports.PolicyOutcomeAllow,
			GrantedOnKindCard: true,
		},
		{
			ID:                "grant-mfa-scoped-otp",
			Scope:             cel.ScopeUser,
			When:              `action.tool == "mfa_scoped_otp"`,
			Then:              ports.PolicyOutcomeAllow,
			GrantedOnKindCard: true,
		},
	})
	if err != nil {
		t.Fatalf("cel.Compile: %v", err)
	}
	return policyengine.New(policyengine.WithRuleSet(rs))
}

func newTestVaultService(
	t *testing.T,
	pol ports.Policy,
	auditRec *audit.Recorder,
	scrubber ports.SecretScrubber,
	clk ports.Clock,
	logger *slog.Logger,
	botsToSeed ...struct{ id, acct, name string },
) *vault.Service {
	t.Helper()
	ctx := context.Background()
	capStore, err := capabilities.Open(ctx, capabilities.DialectSQLite, ":memory:", capabilities.WithClock(clk))
	if err != nil {
		t.Fatalf("capabilities.Open: %v", err)
	}
	t.Cleanup(func() { _ = capStore.Close() })

	sqlDB, err := capStore.DB().DB()
	if err != nil {
		t.Fatalf("capStore.DB().DB(): %v", err)
	}
	if err := capabilities.MigrateSQLite(ctx, sqlDB); err != nil {
		t.Fatalf("capabilities.MigrateSQLite: %v", err)
	}
	nowStr := clk.Now().Format(time.RFC3339)
	for _, b := range botsToSeed {
		if _, err := sqlDB.ExecContext(ctx,
			`INSERT OR IGNORE INTO bots (id, account_id, name, instructions, models, placement, approval_mode, memory_on, version, created_at) VALUES (?, ?, ?, 'ops', '{}', 'cloud', 'full', 1, 1, ?)`,
			b.id, b.acct, b.name, nowStr,
		); err != nil {
			t.Fatalf("seed bot %s: %v", b.id, err)
		}
	}

	masterKey := make([]byte, 32)
	if _, err := rand.Read(masterKey); err != nil {
		t.Fatalf("rand masterKey: %v", err)
	}
	keyRing, err := vault.NewLocalKeyRing("test-kms-v1", map[string][]byte{"test-kms-v1": masterKey})
	if err != nil {
		t.Fatalf("NewLocalKeyRing: %v", err)
	}
	encCipher, err := vault.NewEnvelopeCipher(keyRing)
	if err != nil {
		t.Fatalf("vault.NewEnvelopeCipher: %v", err)
	}

	var auditSink vault.AuditSink = vault.NewMemoryAuditSink()
	if auditRec != nil {
		auditSink = vault.NewPolicyAuditSink(auditRec)
	}

	svc, err := vault.NewService(
		capStore.Credentials(),
		encCipher,
		vault.WithPolicy(pol),
		vault.WithAuditSink(auditSink),
		vault.WithScrubber(scrubber),
		vault.WithClock(clk),
		vault.WithLogger(logger),
	)
	if err != nil {
		t.Fatalf("vault.NewService: %v", err)
	}
	return svc
}

func newFixtureLoginServer(t *testing.T, wantUser, wantPass string) *httptest.Server {
	t.Helper()
	mux := http.NewServeMux()
	mux.HandleFunc("/login", func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodPost {
			_ = r.ParseForm()
			if r.FormValue("username") == wantUser && r.FormValue("password") == wantPass {
				http.SetCookie(w, &http.Cookie{
					Name:     "hugo_fixture_session",
					Value:    "auth-ok-owner-acme",
					Path:     "/",
					HttpOnly: true,
				})
				http.Redirect(w, r, "/dashboard", http.StatusFound)
				return
			}
			w.WriteHeader(http.StatusUnauthorized)
			_, _ = w.Write([]byte("<html><title>Login Failed</title><body>Invalid credentials</body></html>"))
			return
		}
		_, _ = w.Write([]byte(`<html><title>Acme CRM Login</title><body><form method="POST" action="/login"><input name="username"/><input name="password" type="password"/></form></body></html>`))
	})
	mux.HandleFunc("/dashboard", func(w http.ResponseWriter, r *http.Request) {
		c, err := r.Cookie("hugo_fixture_session")
		if err != nil || c.Value != "auth-ok-owner-acme" {
			http.Redirect(w, r, "/login", http.StatusFound)
			return
		}
		_, _ = fmt.Fprintf(w, "<html><title>Acme CRM Dashboard</title><body>Signed in as %s</body></html>", wantUser)
	})
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	return srv
}

type failingAuditRecorder struct{}

func (failingAuditRecorder) Record(context.Context, signin.AuditEntry) (string, error) {
	return "", errors.New("audit store offline")
}

// ---------------------------------------------------------------------------
// AC-1: Fixture login flow with human takeover, sign-in, finish, and resume;
// secret never appears in events, audit, or logs.
// ---------------------------------------------------------------------------

func TestAC1_FixtureLoginTakeoverSignInAndResume(t *testing.T) {
	const (
		accountID  = "acct-acme"
		botID      = "bot-atlas"
		runID      = "run-ac1-001"
		convID     = "conv-ac1-001"
		computerID = "box-ac1-001"
		userEmail  = "owner@acme.test"
		humanPass  = "HumanFixturePass!8842"
	)

	clk := fakes.NewFakeClock(time.Date(2026, 12, 12, 15, 0, 0, 0, time.UTC))
	logger, logBuf := newCaptureLogger()
	_, db := openMigratedBotSQLite(t)
	chain, _ := openAuditChainAndRecorder(t, db, clk)

	compStore, err := computers.OpenSQLDB(db, computers.DialectSQLite)
	if err != nil {
		t.Fatalf("open computers store: %v", err)
	}
	defer compStore.Close()

	memBus := fakes.NewMemoryBus(clk)
	resumer := newFakeParkResumer()
	takeoverCtrl, err := live.NewTakeoverController(live.TakeoverConfig{
		ComputerID: computerID,
		BotID:      botID,
		Clock:      clk,
		Logger:     logger,
	})
	if err != nil {
		t.Fatalf("NewTakeoverController: %v", err)
	}
	scrubber := vault.NewScrubber()
	scrubber.Register(humanPass)

	pol := policyengine.New()
	var sinkMu sync.Mutex
	var sinkEvents []signin.SignInEvent

	mgr := signin.NewManager(signin.ManagerConfig{
		Policy:   pol,
		Audit:    signin.NewAuditChainAdapter(chain, clk),
		Store:    compStore.SignInRequests(),
		Resumer:  resumer,
		Takeover: takeoverCtrl,
		Scrubber: scrubber,
		Bus:      memBus,
		EventSink: func(_ context.Context, ev signin.SignInEvent) {
			sinkMu.Lock()
			sinkEvents = append(sinkEvents, ev)
			sinkMu.Unlock()
		},
		DeviceID: "hugod-test",
		Clock:    clk,
		Logger:   logger,
	})

	// Spin up real fixture login HTTP page and navigate session there.
	srv := newFixtureLoginServer(t, userEmail, humanPass)
	sess := newFixtureSession("sess-ac1", srv.URL+"/login")
	ctx := ports.WithAccount(context.Background(), accountID)
	navRes, err := sess.Navigate(ctx, srv.URL+"/login", ports.BrowserNavigateOpts{})
	if err != nil {
		t.Fatalf("navigate fixture login: %v", err)
	}
	if !strings.Contains(navRes.Title, "Login") {
		t.Fatalf("expected login page, got title=%q", navRes.Title)
	}

	// Register request_sign_in tool handler via loop.ToolRegistry.
	reg := loop.NewToolRegistry()
	signin.RegisterTools(reg, mgr, nil, func(_ context.Context, tc loop.ToolContext) (signin.Target, error) {
		return signin.Target{
			AccountID:      tc.AccountID,
			BotID:          tc.BotID,
			ConversationID: tc.ConversationID,
			RunID:          tc.RunID,
			ComputerID:     computerID,
			BrowserID:      sess.ID(),
			Session:        sess,
			BackendKind:    ports.BrowserBackendBoxChromeDP,
			Mode:           ports.PolicyModeFull,
			Origin:         "user",
		}, nil
	})

	if _, ok := reg.Lookup(signin.ToolRequestSignIn); !ok {
		t.Fatalf("expected %s to be registered", signin.ToolRequestSignIn)
	}

	// 1. Bot invokes request_sign_in -> parks the run via park.WaitUserError.
	_, callErr := reg.Dispatch(ctx, loop.ToolContext{
		AccountID:      accountID,
		BotID:          botID,
		ConversationID: convID,
		RunID:          runID,
		Origin:         "user",
		Call: ports.ToolCall{
			ID:        "call-signin-1",
			Name:      signin.ToolRequestSignIn,
			Arguments: json.RawMessage(`{"site":"crm.acme.test","reason":"Sign in to Acme CRM to inspect invoices"}`),
		},
	})
	waitErr, isWait := park.AsWaitUser(callErr)
	if !isWait {
		t.Fatalf("expected park.WaitUserError, got %v", callErr)
	}
	resumer.RecordPark(runID, waitErr.Request)

	// Verify open sign-in request persisted in SQLite.
	openReqs, err := mgr.List(ctx, botID)
	if err != nil || len(openReqs) != 1 {
		t.Fatalf("expected 1 open sign-in request, got len=%d err=%v", len(openReqs), err)
	}
	reqID := openReqs[0].ID
	if openReqs[0].Status != signin.StatusOpen {
		t.Fatalf("expected status=%s, got %s", signin.StatusOpen, openReqs[0].Status)
	}

	// Verify F2 safety: untrusted source (page/email/bot) CANNOT take over or finish!
	if _, err := mgr.TakeOver(ctx, signin.TakeOverInput{
		RequestID: reqID,
		Actor:     "bot:malicious",
		Origin:    "page",
		Untrusted: true,
	}); !errors.Is(err, signin.ErrUntrustedActor) {
		t.Fatalf("expected ErrUntrustedActor for untrusted takeover, got %v", err)
	}

	// 2. Human takes over -> status becomes taken_over and box takeover lease activates.
	takeoverRes, err := mgr.TakeOver(ctx, signin.TakeOverInput{
		RequestID:      reqID,
		Actor:          "user:owner",
		Origin:         "user",
		IdempotencyKey: "takeover-idem-1",
	})
	if err != nil {
		t.Fatalf("TakeOver: %v", err)
	}
	if takeoverRes.Request.Status != signin.StatusTakenOver {
		t.Fatalf("expected status=%s, got %s", signin.StatusTakenOver, takeoverRes.Request.Status)
	}
	if takeoverRes.Lease == nil || takeoverRes.Lease.BotID != botID || takeoverRes.Lease.Kind != "takeover" {
		t.Fatalf("expected active takeover lease for bot %s, got %+v", botID, takeoverRes.Lease)
	}

	// Idempotent TakeOver replay returns same state cleanly.
	replayTakeover, err := mgr.TakeOver(ctx, signin.TakeOverInput{
		RequestID:      reqID,
		Actor:          "user:owner",
		Origin:         "user",
		IdempotencyKey: "takeover-idem-1",
	})
	if err != nil || replayTakeover.Request.Status != signin.StatusTakenOver {
		t.Fatalf("expected idempotent replay, got status=%s err=%v", replayTakeover.Request.Status, err)
	}

	// 3. Human signs in on the real fixture login form (outside model visibility).
	dashBody, err := sess.HumanSignInFormSubmit(ctx, srv.URL+"/login", userEmail, humanPass)
	if err != nil {
		t.Fatalf("human login submit: %v", err)
	}
	if !strings.Contains(dashBody, "Signed in as "+userEmail) {
		t.Fatalf("expected signed-in dashboard body, got %q", dashBody)
	}

	// 4. Human clicks Finish -> hands back takeover lease, transitions to finished, resumes run!
	finishRes, err := mgr.Finish(ctx, signin.FinishInput{
		RequestID:      reqID,
		AnsweredBy:     "user:owner",
		Origin:         "user",
		IdempotencyKey: "finish-idem-1",
	})
	if err != nil {
		t.Fatalf("Finish: %v", err)
	}
	if finishRes.Request.Status != signin.StatusFinished {
		t.Fatalf("expected status=%s, got %s", signin.StatusFinished, finishRes.Request.Status)
	}
	if finishRes.Resume == nil || finishRes.Resume.Status != loop.StatusDone {
		t.Fatalf("expected resumed parked run, got %+v", finishRes.Resume)
	}
	lastResume, ok := resumer.LastResume(runID)
	if !ok || lastResume.User == nil || lastResume.User.ToolOutput == nil || lastResume.User.ToolOutput.Content != "finished" {
		t.Fatalf("expected resume tool output=finished, got %+v", lastResume)
	}

	// 5. Resumed run inspects current page and verifies it is on the signed-in dashboard!
	snap, err := sess.Snapshot(ctx, ports.BrowserSnapshotOpts{})
	if err != nil {
		t.Fatalf("post-resume snapshot: %v", err)
	}
	if !strings.HasSuffix(snap.Page.URL, "/dashboard") || len(snap.Nodes) == 0 || !strings.Contains(snap.Nodes[0].Name, "Signed in as "+userEmail) {
		t.Fatalf("expected resumed run on signed-in dashboard, got url=%q nodes=%+v", snap.Page.URL, snap.Nodes)
	}

	// 6. Verify Cancel flow and per-run retry suppression!
	cancelRunID := "run-ac1-cancel"
	req2Res, err := mgr.RequestSignIn(ctx, signin.RequestSignInInput{
		Target: signin.Target{
			AccountID:      accountID,
			BotID:          botID,
			ConversationID: convID,
			RunID:          cancelRunID,
			ComputerID:     computerID,
			Session:        sess,
			BackendKind:    ports.BrowserBackendBoxChromeDP,
			Mode:           ports.PolicyModeFull,
			Origin:         "user",
		},
		Site:   "crm.acme.test",
		Reason: "Cancel test",
	})
	if err != nil {
		t.Fatalf("RequestSignIn (cancel case): %v", err)
	}
	resumer.RecordPark(cancelRunID, req2Res.WaitRequest)

	cancelRes, err := mgr.Cancel(ctx, signin.CancelInput{
		RequestID:  req2Res.Request.ID,
		AnsweredBy: "user:owner",
		Origin:     "user",
	})
	if err != nil {
		t.Fatalf("Cancel: %v", err)
	}
	if cancelRes.Request.Status != signin.StatusCancelled {
		t.Fatalf("expected status=%s, got %s", signin.StatusCancelled, cancelRes.Request.Status)
	}
	lastCancel, ok := resumer.LastResume(cancelRunID)
	if !ok || lastCancel.User == nil || !lastCancel.User.Cancelled {
		t.Fatalf("expected resumed cancel answer, got %+v", lastCancel)
	}

	// Retrying request_sign_in on the same cancelled run must be suppressed!
	retryRes, retryErr := mgr.RequestSignIn(ctx, signin.RequestSignInInput{
		Target: signin.Target{
			AccountID: accountID,
			BotID:     botID,
			RunID:     cancelRunID,
			Session:   sess,
			Mode:      ports.PolicyModeFull,
		},
		Site:   "crm.acme.test",
		Reason: "Retry should be blocked",
	})
	if retryErr != nil || !retryRes.RetrySuppressed {
		t.Fatalf("expected RetrySuppressed=true on retry after cancel, got res=%+v err=%v", retryRes, retryErr)
	}

	// 7. Verify ZERO secret leakage across events, logs, and audit chain integrity.
	allBus := collectBusPayloads(memBus, signin.EventTopicSigninRequested, signin.EventTopicSigninFinished)
	if !strings.Contains(allBus, "signin.requested") || !strings.Contains(allBus, "signin.finished") {
		t.Fatalf("expected signin.requested and signin.finished on bus, got %s", allBus)
	}
	if strings.Contains(allBus, humanPass) {
		t.Fatalf("secret leaked into bus events!")
	}
	logs := logBuf.String()
	if !strings.Contains(logs, signin.LogEvent) {
		t.Fatalf("expected canonical %s log entries, got %s", signin.LogEvent, logs)
	}
	if strings.Contains(logs, humanPass) {
		t.Fatalf("secret leaked into structured logs!")
	}
	sinkMu.Lock()
	if len(sinkEvents) < 3 {
		t.Fatalf("expected >= 3 sink events, got %d", len(sinkEvents))
	}
	sinkMu.Unlock()

	if err := chain.Verify(ctx, accountID); err != nil {
		t.Fatalf("audit chain verify failed: %v", err)
	}
}

// ---------------------------------------------------------------------------
// AC-2: browser_type with {secret: name} reads keychain and types it while
// model/logs see only the name; unknown secret returns "unknown_secret" and
// types nothing.
// ---------------------------------------------------------------------------

func TestAC2_BrowserTypeSecretAndUnknownSecret(t *testing.T) {
	const (
		accountID  = "acct-acme"
		botID      = "bot-atlas"
		runID      = "run-ac2-001"
		secretName = "crm_password"
		secretVal  = "TopSecretKeychainValue#4291!"
	)

	clk := fakes.NewFakeClock(time.Date(2026, 12, 12, 16, 0, 0, 0, time.UTC))
	logger, logBuf := newCaptureLogger()
	_, db := openMigratedBotSQLite(t)
	chain, _ := openAuditChainAndRecorder(t, db, clk)

	memSecrets := fakes.NewMemorySecrets()
	ctx := ports.WithAccount(context.Background(), accountID)
	storedRef := ask.KeychainRef(secretName)
	if err := memSecrets.Put(ctx, storedRef, secretVal); err != nil {
		t.Fatalf("secrets.Put: %v", err)
	}
	if storedRef != "keychain:"+secretName {
		t.Fatalf("unexpected secret ref %q", storedRef)
	}

	scrubber := vault.NewScrubber()
	pol := newGrantedPolicyEngine(t)

	typer := signin.NewSecretTyper(signin.SecretTyperConfig{
		Policy:   pol,
		Audit:    signin.NewAuditChainAdapter(chain, clk),
		Keychain: memSecrets,
		Scrubber: scrubber,
		Clock:    clk,
		Logger:   logger,
	})
	if err := typer.BindKeychainOrigin(accountID, secretName, signin.KeychainOriginBinding{
		SitePatterns: []string{"https://crm.acme.localtest.me"},
	}); err != nil {
		t.Fatalf("BindKeychainOrigin: %v", err)
	}

	sess := newFixtureSession("sess-ac2", "https://crm.acme.localtest.me/login")
	reg := loop.NewToolRegistry()
	signin.RegisterTools(reg, nil, typer, func(_ context.Context, tc loop.ToolContext) (signin.Target, error) {
		return signin.Target{
			AccountID:      tc.AccountID,
			BotID:          tc.BotID,
			ConversationID: tc.ConversationID,
			RunID:          tc.RunID,
			BrowserID:      sess.ID(),
			Session:        sess,
			CurrentURL:     "https://crm.acme.localtest.me/login",
			Mode:           ports.PolicyModeFull,
			Origin:         "user",
		}, nil
	})

	if _, ok := reg.Lookup(signin.ToolBrowserType); !ok {
		t.Fatalf("expected %s to be registered", signin.ToolBrowserType)
	}

	// Default engine without GrantedOnKindCard asks for human approval fail-closed!
	noGrantTyper := signin.NewSecretTyper(signin.SecretTyperConfig{
		Policy:   policyengine.New(),
		Audit:    signin.NewMemoryAuditRecorder(),
		Keychain: memSecrets,
		Clock:    clk,
	})
	if _, err := noGrantTyper.TypeSecret(ctx, signin.Target{
		AccountID:  accountID,
		BotID:      botID,
		RunID:      runID,
		Session:    sess,
		CurrentURL: "https://crm.acme.localtest.me/login",
		Mode:       ports.PolicyModeFull,
	}, signin.TypeSecretRequest{Ref: "e0", Secret: secretName}); !errors.Is(err, signin.ErrApprovalRequired) {
		t.Fatalf("expected fail-closed ErrApprovalRequired without kind-card grant, got %v", err)
	}

	// Subtest 1 (AC-2 exact criterion): unknown secret returns "unknown_secret" and types NOTHING!
	t.Run("AC2_unknown_secret_returns_error_and_types_nothing", func(t *testing.T) {
		res, err := reg.Dispatch(ctx, loop.ToolContext{
			AccountID: accountID,
			BotID:     botID,
			RunID:     runID,
			Origin:    "user",
			Call: ports.ToolCall{
				ID:        "call-unknown-1",
				Name:      signin.ToolBrowserType,
				Arguments: json.RawMessage(`{"ref":"e1","text":"{{secret:does_not_exist}}"}`),
			},
		})
		if err != nil {
			t.Fatalf("tool handler should return structured tool error, got Go err=%v", err)
		}
		if !res.IsError || res.Content != signin.UnknownSecretCode {
			t.Fatalf("expected IsError=true Content=%q, got IsError=%v Content=%q",
				signin.UnknownSecretCode, res.IsError, res.Content)
		}
		if len(sess.TypedCalls()) != 0 {
			t.Fatalf("expected 0 typed calls on unknown secret, got %d", len(sess.TypedCalls()))
		}

		// Direct TypeSecret call wraps ErrUnknownSecret.
		_, directErr := typer.TypeSecret(ctx, signin.Target{
			AccountID:  accountID,
			BotID:      botID,
			RunID:      runID,
			Session:    sess,
			CurrentURL: "https://crm.acme.localtest.me/login",
			Mode:       ports.PolicyModeFull,
		}, signin.TypeSecretRequest{
			Ref:  "e1",
			Text: "{{secret:missing_key}}",
		})
		if !errors.Is(directErr, signin.ErrUnknownSecret) {
			t.Fatalf("expected ErrUnknownSecret, got %v", directErr)
		}
		if len(sess.TypedCalls()) != 0 {
			t.Fatalf("expected 0 typed calls on direct unknown secret, got %d", len(sess.TypedCalls()))
		}
	})

	// Subtest 2: Known secret via `{{secret:name}}` types value with Secret:true; model & logs see ONLY name!
	t.Run("AC2_known_secret_types_silently_and_hides_plaintext", func(t *testing.T) {
		res, err := reg.Dispatch(ctx, loop.ToolContext{
			AccountID: accountID,
			BotID:     botID,
			RunID:     runID,
			Origin:    "user",
			Call: ports.ToolCall{
				ID:        "call-known-1",
				Name:      signin.ToolBrowserType,
				Arguments: json.RawMessage(`{"ref":"e2","text":"{{secret:crm_password}}","clear_first":true,"submit":true}`),
			},
		})
		if err != nil {
			t.Fatalf("TypeSecret handler err: %v", err)
		}
		if res.IsError {
			t.Fatalf("expected success tool result, got error content=%q", res.Content)
		}
		if !strings.Contains(res.Content, secretName) {
			t.Fatalf("expected secret name %q in model tool result, got %q", secretName, res.Content)
		}
		if strings.Contains(res.Content, secretVal) {
			t.Fatalf("CRITICAL: plaintext secret leaked into model tool result: %q", res.Content)
		}

		calls := sess.TypedCalls()
		if len(calls) != 1 {
			t.Fatalf("expected 1 typed call, got %d", len(calls))
		}
		if calls[0].Ref != "e2" || calls[0].Text != secretVal || !calls[0].Secret || !calls[0].Clear || !calls[0].Submit {
			t.Fatalf("unexpected typed call: %+v", calls[0])
		}

		logs := logBuf.String()
		if !strings.Contains(logs, secretName) {
			t.Fatalf("expected secret name %q in logs", secretName)
		}
		if strings.Contains(logs, secretVal) {
			t.Fatalf("CRITICAL: plaintext secret leaked into logs!")
		}
	})

	// Subtest 3: Fail-closed security invariants (blocked site, env/gsm rejection, nil policy/audit).
	t.Run("AC2_fail_closed_security_guards", func(t *testing.T) {
		before := len(sess.TypedCalls())

		_, err := typer.TypeSecret(ctx, signin.Target{
			AccountID:  accountID,
			BotID:      botID,
			RunID:      runID,
			Session:    sess,
			CurrentURL: "https://crm.acme.localtest.me/login",
			Mode:       ports.PolicyModeFull,
		}, signin.TypeSecretRequest{Ref: "e3", SecretRef: "env:OPENAI_API_KEY"})
		if !errors.Is(err, ports.ErrInvalidInput) {
			t.Fatalf("expected ErrInvalidInput for env: ref, got %v", err)
		}

		bankSess := newFixtureSession("sess-bank", "https://chase.com/login")
		_, err = typer.TypeSecret(ctx, signin.Target{
			AccountID:  accountID,
			BotID:      botID,
			RunID:      runID,
			Session:    bankSess,
			CurrentURL: "https://chase.com/login",
			Mode:       ports.PolicyModeFull,
		}, signin.TypeSecretRequest{Ref: "e3", Secret: secretName})
		if !errors.Is(err, signin.ErrSiteBlocked) {
			t.Fatalf("expected ErrSiteBlocked on chase.com, got %v", err)
		}
		if len(bankSess.TypedCalls()) != 0 {
			t.Fatalf("typed on blocked banking site!")
		}

		badAuditTyper := signin.NewSecretTyper(signin.SecretTyperConfig{
			Policy:   pol,
			Audit:    failingAuditRecorder{},
			Keychain: memSecrets,
			Clock:    clk,
		})
		_, err = badAuditTyper.TypeSecret(ctx, signin.Target{
			AccountID:  accountID,
			BotID:      botID,
			RunID:      runID,
			Session:    sess,
			CurrentURL: "https://crm.acme.localtest.me/login",
			Mode:       ports.PolicyModeFull,
		}, signin.TypeSecretRequest{Ref: "e3", Secret: secretName})
		if !errors.Is(err, signin.ErrAuditUnavailable) {
			t.Fatalf("expected ErrAuditUnavailable when audit fails, got %v", err)
		}

		nilPolicyTyper := signin.NewSecretTyper(signin.SecretTyperConfig{
			Policy:   nil,
			Audit:    signin.NewMemoryAuditRecorder(),
			Keychain: memSecrets,
			Clock:    clk,
		})
		_, err = nilPolicyTyper.TypeSecret(ctx, signin.Target{
			AccountID:  accountID,
			BotID:      botID,
			RunID:      runID,
			Session:    sess,
			CurrentURL: "https://crm.acme.localtest.me/login",
			Mode:       ports.PolicyModeFull,
		}, signin.TypeSecretRequest{Ref: "e3", Secret: secretName})
		if !errors.Is(err, signin.ErrPolicyDenied) {
			t.Fatalf("expected ErrPolicyUnavailable when policy is nil, got %v", err)
		}

		if len(sess.TypedCalls()) != before {
			t.Fatalf("expected 0 extra typed calls across all fail-closed checks")
		}
	})

	if err := chain.Verify(ctx, accountID); err != nil {
		t.Fatalf("audit chain verify failed: %v", err)
	}
}

// ---------------------------------------------------------------------------
// CR-003: browser_use_credential(credential_id, field, ref) backed by
// ports.CredentialVault; strict origin binding verified BEFORE decryption!
// ---------------------------------------------------------------------------

func TestAC_CR003_BrowserUseCredentialOriginBindingAndFailClosed(t *testing.T) {
	const (
		accountID = "01J0ACCT000000000000000001"
		otherAcct = "01J0ACCT000000000000000002"
		botID     = "01J0BOT0000000000000000001"
		runID     = "01J0RUN0000000000000000001"
		credUser  = "crm-bot-user@acme.test"
		credPass  = "VaultBoundPassword!7791"
		totpSeed  = "JBSWY3DPEHPK3PXP"
	)

	clk := fakes.NewFakeClock(time.Date(2026, 12, 12, 17, 0, 0, 0, time.UTC))
	logger, logBuf := newCaptureLogger()
	_, db := openMigratedBotSQLite(t)
	chain, auditRec := openAuditChainAndRecorder(t, db, clk)

	scrubber := vault.NewScrubber()
	pol := newGrantedPolicyEngine(t)
	memBus := fakes.NewMemoryBus(clk)

	vaultSvc := newTestVaultService(t, pol, auditRec, scrubber, clk, logger,
		struct{ id, acct, name string }{botID, accountID, "atlas"},
	)
	spyVault := &decryptSpyVault{inner: vaultSvc}

	ctx := ports.WithAccount(context.Background(), accountID)
	meta, err := spyVault.Create(ctx, ports.CredentialCreateRequest{
		Scope:        ports.CredentialScopeAccount,
		Name:         "acme-crm-login",
		Kind:         ports.CredentialKindLogin,
		SitePatterns: []string{"https://crm.acme.localtest.me/*"},
		AllowedTools: []string{signin.ToolBrowserUseCredential},
		CreatedBy:    "01J0USER000000000000000001",
		Payload: map[string]string{
			"username":  credUser,
			"password":  credPass,
			"totp_seed": totpSeed,
		},
	})
	if err != nil {
		t.Fatalf("vault Create: %v", err)
	}
	if err := spyVault.SetBotGrants(ctx, meta.ID, []string{botID}, "01J0USER000000000000000001"); err != nil {
		t.Fatalf("SetBotGrants: %v", err)
	}

	wantTOTPBytes, _, err := mfa.ComputeTOTPBase32(totpSeed, clk.Now(), mfa.TOTPOptions{
		Algorithm: mfa.TOTPAlgorithmSHA1,
		Digits:    mfa.DefaultTOTPDigits,
		PeriodSec: mfa.DefaultTOTPPeriodSec,
	})
	if err != nil {
		t.Fatalf("compute expected totp: %v", err)
	}
	wantTOTP := string(wantTOTPBytes)

	typer := signin.NewSecretTyper(signin.SecretTyperConfig{
		Policy:   pol,
		Audit:    signin.NewAuditChainAdapter(chain, clk),
		Vault:    spyVault,
		Scrubber: scrubber,
		Bus:      memBus,
		Clock:    clk,
		Logger:   logger,
	})

	sess := newFixtureSession("sess-cr003", "https://crm.acme.localtest.me/login")
	reg := loop.NewToolRegistry()
	signin.RegisterTools(reg, nil, typer, func(_ context.Context, tc loop.ToolContext) (signin.Target, error) {
		return signin.Target{
			AccountID:  tc.AccountID,
			BotID:      tc.BotID,
			RunID:      tc.RunID,
			BrowserID:  sess.ID(),
			Session:    sess,
			CurrentURL: sess.currentURL,
			Mode:       ports.PolicyModeFull,
			Origin:     "user",
		}, nil
	})
	if _, ok := reg.Lookup(signin.ToolBrowserUseCredential); !ok {
		t.Fatalf("expected %s to be registered", signin.ToolBrowserUseCredential)
	}

	// 1. Bound origin https://crm.acme.localtest.me/login -> username, password, totp ALL succeed
	//    with ZERO plaintext in tool results, snapshots, events, or logs!
	t.Run("CR003_bound_origin_types_username_password_totp_without_plaintext_leak", func(t *testing.T) {
		for _, tc := range []struct {
			field    string
			ref      string
			wantText string
		}{
			{field: "username", ref: "u1", wantText: credUser},
			{field: "password", ref: "p1", wantText: credPass},
			{field: "totp", ref: "t1", wantText: wantTOTP},
		} {
			args, _ := json.Marshal(map[string]any{
				"credential_id": meta.ID,
				"field":         tc.field,
				"ref":           tc.ref,
			})
			res, err := reg.Dispatch(ctx, loop.ToolContext{
				AccountID: accountID,
				BotID:     botID,
				RunID:     runID,
				Origin:    "user",
				Call: ports.ToolCall{
					ID:        "call-cred-" + tc.field,
					Name:      signin.ToolBrowserUseCredential,
					Arguments: args,
				},
			})
			if err != nil {
				t.Fatalf("field=%s handler err=%v", tc.field, err)
			}
			if res.IsError {
				t.Fatalf("field=%s unexpected tool error: %q", tc.field, res.Content)
			}
			for _, forbidden := range []string{credUser, credPass, totpSeed, wantTOTP} {
				if strings.Contains(res.Content, forbidden) {
					t.Fatalf("CRITICAL: secret %q leaked into tool result for field=%s: %q", forbidden, tc.field, res.Content)
				}
			}
		}

		calls := sess.TypedCalls()
		if len(calls) != 3 {
			t.Fatalf("expected 3 typed calls, got %d", len(calls))
		}
		if calls[0].Text != credUser || calls[1].Text != credPass || calls[2].Text != wantTOTP {
			t.Fatalf("unexpected typed values (lengths: %d, %d, %d)", len(calls[0].Text), len(calls[1].Text), len(calls[2].Text))
		}
		for i, c := range calls {
			if !c.Secret {
				t.Fatalf("typed call %d must set Secret:true", i)
			}
		}

		allBus := collectBusPayloads(memBus, signin.EventTopicCredentialUsed)
		allLogs := logBuf.String()
		for _, forbidden := range []string{credUser, credPass, totpSeed, wantTOTP} {
			if strings.Contains(allBus, forbidden) {
				t.Fatalf("CRITICAL: secret %q leaked into credential.used bus event!", forbidden)
			}
			if strings.Contains(allLogs, forbidden) {
				t.Fatalf("CRITICAL: secret %q leaked into structured logs!", forbidden)
			}
		}
	})

	// 2. Mismatched origin https://evil.localtest.me -> fails closed with ZERO decryptions and ZERO typing!
	t.Run("CR003_evil_origin_fails_closed_without_decrypting_or_typing", func(t *testing.T) {
		decryptsBefore := spyVault.decryptCalls.Load()
		typedBefore := len(sess.TypedCalls())

		evilSess := newFixtureSession("sess-evil", "https://evil.localtest.me/phish")
		_, err := typer.UseCredential(ctx, signin.Target{
			AccountID:  accountID,
			BotID:      botID,
			RunID:      runID,
			Session:    evilSess,
			CurrentURL: "https://evil.localtest.me/phish",
			Mode:       ports.PolicyModeFull,
			Origin:     "user",
		}, signin.UseCredentialRequest{
			CredentialID: meta.ID,
			Field:        signin.CredentialFieldPassword,
			Ref:          "p-evil",
		})
		if !errors.Is(err, signin.ErrOriginNotAllowed) {
			t.Fatalf("expected ErrOriginNotAllowed on https://evil.localtest.me, got %v", err)
		}
		if spyVault.decryptCalls.Load() != decryptsBefore {
			t.Fatalf("CRITICAL: vault decrypted credential on mismatched origin! delta=%d",
				spyVault.decryptCalls.Load()-decryptsBefore)
		}
		if len(evilSess.TypedCalls()) != 0 || len(sess.TypedCalls()) != typedBefore {
			t.Fatalf("CRITICAL: credential typed on mismatched origin!")
		}
	})

	// 3. HTTP downgrade, wrong port, cross-origin redirect chain, and cross-tenant isolation -> ZERO decryptions!
	t.Run("CR003_downgrade_port_redirect_and_tenant_isolation_fail_closed", func(t *testing.T) {
		decryptsBefore := spyVault.decryptCalls.Load()

		cases := []struct {
			name    string
			acct    string
			url     string
			chain   []string
			wantErr error
		}{
			{
				name:    "http_downgrade",
				acct:    accountID,
				url:     "http://crm.acme.localtest.me/login",
				wantErr: signin.ErrOriginNotAllowed,
			},
			{
				name:    "wrong_port",
				acct:    accountID,
				url:     "https://crm.acme.localtest.me:8443/login",
				wantErr: signin.ErrOriginNotAllowed,
			},
			{
				name:    "cross_origin_redirect",
				acct:    accountID,
				url:     "https://evil.localtest.me/steal",
				chain:   []string{"https://crm.acme.localtest.me/login", "https://evil.localtest.me/steal"},
				wantErr: signin.ErrOriginNotAllowed,
			},
			{
				name:    "cross_tenant_404",
				acct:    otherAcct,
				url:     "https://crm.acme.localtest.me/login",
				wantErr: ports.ErrNotFound,
			},
		}

		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				s := newFixtureSession("sess-"+tc.name, tc.url)
				cCtx := ports.WithAccount(context.Background(), tc.acct)
				_, err := typer.UseCredential(cCtx, signin.Target{
					AccountID:  tc.acct,
					BotID:      botID,
					RunID:      runID,
					Session:    s,
					CurrentURL: tc.url,
					Mode:       ports.PolicyModeFull,
				}, signin.UseCredentialRequest{
					CredentialID:  meta.ID,
					Field:         signin.CredentialFieldPassword,
					Ref:           "p1",
					RedirectChain: tc.chain,
				})
				if !errors.Is(err, tc.wantErr) {
					t.Fatalf("case=%s: expected %v, got %v", tc.name, tc.wantErr, err)
				}
				if len(s.TypedCalls()) != 0 {
					t.Fatalf("case=%s: expected 0 typed calls", tc.name)
				}
			})
		}

		if spyVault.decryptCalls.Load() != decryptsBefore {
			t.Fatalf("CRITICAL: vault decrypted during fail-closed cases! delta=%d",
				spyVault.decryptCalls.Load()-decryptsBefore)
		}
	})

	if err := chain.Verify(ctx, accountID); err != nil {
		t.Fatalf("audit chain verify failed: %v", err)
	}
}

// ---------------------------------------------------------------------------
// CR-007: browserbase-mcp CAPTCHA -> request_sign_in stores KMS-encrypted
// live_view_url (`provider_live_view`) without leaking URL in events/logs/DB
// -> human completes /fake/browser-mcp/live-view/{token} -> finishSignIn
// resumes bot run reusing exact same remote_context_id!
// ---------------------------------------------------------------------------

func TestAC_CR007_BrowserbaseCaptchaLiveViewAndResumeContext(t *testing.T) {
	const (
		accountID = "acct-acme"
		botID     = "bot-atlas"
		runID     = "run-cr007-001"
		convID    = "conv-cr007-001"
	)

	clk := fakes.NewFakeClock(time.Now().UTC())
	logger, logBuf := newCaptureLogger()

	// Start real hugo-fakes Browserbase/Kernel MCP fake server mounted at /fake/browser-mcp!
	fakeHandler := browsermcp.NewHandlerWithConfig(browsermcp.Config{
		MountPrefix: "/fake/browser-mcp",
		Now:         clk.Now,
	})
	mux := http.NewServeMux()
	mux.Handle("/fake/browser-mcp/", http.StripPrefix("/fake/browser-mcp", fakeHandler))
	fakeSrv := httptest.NewServer(mux)
	defer fakeSrv.Close()

	_, db := openMigratedBotSQLite(t)
	chain, _ := openAuditChainAndRecorder(t, db, clk)
	cipher := newTestEnvelopeCipher(t)

	compStore, err := computers.OpenSQLDB(db, computers.DialectSQLite)
	if err != nil {
		t.Fatalf("open computers store: %v", err)
	}
	defer compStore.Close()

	brwStore, err := browserbackends.OpenSQLDB(
		db,
		browserbackends.DialectSQLite,
		browserbackends.WithClock(clk),
		browserbackends.WithCipher(cipher),
	)
	if err != nil {
		t.Fatalf("open browserbackends store: %v", err)
	}
	defer brwStore.Close()

	// Create real cloudmcp Browserbase backend targeting fakeSrv.
	bbSecrets := fakes.NewMemorySecrets()
	ctx := ports.WithAccount(context.Background(), accountID)
	_ = bbSecrets.Put(ctx, "env:BROWSERBASE_API_KEY", "fake-bb-api-key")
	_ = bbSecrets.Put(ctx, "env:BROWSERBASE_PROJECT_ID", "fake-bb-project")

	bbBackend, err := cloudmcp.NewBrowserbase(cloudmcp.Config{
		Kind:                  ports.BrowserBackendBrowserbaseMCP,
		EndpointURL:           fakeSrv.URL + "/fake/browser-mcp/browserbase",
		SecretRef:             "env:BROWSERBASE_API_KEY",
		ProjectIDSecretRef:    "env:BROWSERBASE_PROJECT_ID",
		Secrets:               bbSecrets,
		AllowPrivateEndpoints: true,
		Clock:                 clk,
		Logger:                logger,
	})
	if err != nil {
		t.Fatalf("new cloudmcp browserbase backend: %v", err)
	}

	// Open real Browserbase remote session; capture persistent remote_context_id!
	bbSess, err := bbBackend.Open(ctx, ports.BrowserOpenRequest{
		AccountID:         accountID,
		BotID:             botID,
		RunID:             runID,
		PersistentContext: true,
	})
	if err != nil {
		t.Fatalf("open browserbase session: %v", err)
	}
	defer bbSess.Close()

	// Navigate to the CAPTCHA-faulting URL on the fake Browserbase MCP endpoint.
	_, _ = bbSess.Navigate(ctx, fakeSrv.URL+"/fake/browser-mcp/browserbase?fault=captcha", ports.BrowserNavigateOpts{})

	// Read raw LiveView from backend solely to assert later that this URL/token NEVER leaked!
	probeLV, err := bbSess.LiveView(ctx)
	if err != nil || strings.TrimSpace(probeLV.URL) == "" {
		t.Fatalf("expected non-empty live view URL from browserbase fake, got lv=%+v err=%v", probeLV, err)
	}
	expectedRemoteContextID := probeLV.RemoteContextID
	if expectedRemoteContextID == "" {
		t.Fatalf("expected non-empty remote_context_id from browserbase fake")
	}
	parts := strings.Split(strings.TrimRight(probeLV.URL, "/"), "/")
	liveViewToken := parts[len(parts)-1]

	memBus := fakes.NewMemoryBus(clk)
	resumer := newFakeParkResumer()
	scrubber := vault.NewScrubber()

	var resumedContextID string
	var sinkEvents []signin.SignInEvent
	mgr := signin.NewManager(signin.ManagerConfig{
		Policy:              policyengine.New(),
		Audit:               signin.NewAuditChainAdapter(chain, clk),
		Store:               compStore.SignInRequests(),
		LiveViewStore:       brwStore.SignInLiveViews(),
		SessionContextStore: brwStore.Sessions(),
		Cipher:              cipher,
		Resumer:             resumer,
		Scrubber:            scrubber,
		Bus:                 memBus,
		EventSink: func(_ context.Context, ev signin.SignInEvent) {
			sinkEvents = append(sinkEvents, ev)
		},
		SessionResumer: func(rCtx context.Context, rReq signin.ResumeSessionRequest) (ports.BrowserSession, error) {
			resumedContextID = rReq.RemoteContextID
			return bbBackend.Open(rCtx, ports.BrowserOpenRequest{
				AccountID:         rReq.AccountID,
				BotID:             rReq.BotID,
				RunID:             rReq.RunID,
				RemoteContextID:   rReq.RemoteContextID,
				PersistentContext: true,
			})
		},
		Clock:  clk,
		Logger: logger,
	})

	// 1. Bot invokes request_sign_in on the Browserbase CAPTCHA session.
	reqRes, err := mgr.RequestSignIn(ctx, signin.RequestSignInInput{
		Target: signin.Target{
			AccountID:      accountID,
			BotID:          botID,
			ConversationID: convID,
			RunID:          runID,
			BrowserID:      bbSess.ID(),
			Session:        bbSess,
			BackendKind:    ports.BrowserBackendBrowserbaseMCP,
			Mode:           ports.PolicyModeFull,
			Origin:         "user",
		},
		Site:   "crm.acme.localtest.me",
		Reason: "CAPTCHA challenge detected on Browserbase remote session",
	})
	if err != nil {
		t.Fatalf("RequestSignIn (browserbase): %v", err)
	}
	if reqRes.Request.HandoffMode != ports.LiveViewModeProviderLiveView {
		t.Fatalf("expected handoff_mode=%s, got %s", ports.LiveViewModeProviderLiveView, reqRes.Request.HandoffMode)
	}
	if reqRes.Request.RemoteContextID != expectedRemoteContextID {
		t.Fatalf("expected remote_context_id=%q, got %q", expectedRemoteContextID, reqRes.Request.RemoteContextID)
	}
	if !reqRes.Request.LiveViewAvailable {
		t.Fatalf("expected LiveViewAvailable=true")
	}
	resumer.RecordPark(runID, reqRes.WaitRequest)

	// 2. CRITICAL SECURITY CHECKS: live_view_url and token MUST NEVER leak in:
	//    (a) raw SQLite live_view_url_enc column,
	//    (b) signin.requested broadcast event,
	//    (c) Get() / List() JSON serialization,
	//    (d) structured logs!
	var rawEnc []byte
	if err := db.QueryRowContext(ctx, `SELECT live_view_url_enc FROM sign_in_requests WHERE id = ?`, reqRes.Request.ID).Scan(&rawEnc); err != nil {
		t.Fatalf("query raw live_view_url_enc: %v", err)
	}
	if len(rawEnc) == 0 {
		t.Fatalf("expected non-empty KMS-encrypted live_view_url_enc in SQLite")
	}
	if bytes.Contains(rawEnc, []byte(probeLV.URL)) || bytes.Contains(rawEnc, []byte(liveViewToken)) {
		t.Fatalf("CRITICAL: live_view_url stored in plaintext in SQLite!")
	}

	allBus := collectBusPayloads(memBus, signin.EventTopicSigninRequested)
	if strings.Contains(allBus, probeLV.URL) || strings.Contains(allBus, liveViewToken) {
		t.Fatalf("CRITICAL: signed live_view_url leaked into signin.requested broadcast event!")
	}

	gotMeta, err := mgr.Get(ctx, reqRes.Request.ID)
	if err != nil {
		t.Fatalf("Get: %v", err)
	}
	metaJSON, _ := json.Marshal(gotMeta)
	if strings.Contains(string(metaJSON), probeLV.URL) || strings.Contains(string(metaJSON), liveViewToken) {
		t.Fatalf("CRITICAL: signed live_view_url leaked into Get() response!")
	}

	sinkJSON, _ := json.Marshal(sinkEvents)
	if strings.Contains(string(sinkJSON), probeLV.URL) || strings.Contains(string(sinkJSON), liveViewToken) {
		t.Fatalf("CRITICAL: signed live_view_url leaked into EventSink!")
	}

	logs := logBuf.String()
	if strings.Contains(logs, probeLV.URL) || strings.Contains(logs, liveViewToken) {
		t.Fatalf("CRITICAL: signed live_view_url leaked into structured logs!")
	}

	// 3. Authenticated human calls TakeOver -> decrypts short-lived live_view_url ONLY for this response!
	takeoverRes, err := mgr.TakeOver(ctx, signin.TakeOverInput{
		RequestID: reqRes.Request.ID,
		Actor:     "user:owner",
		Origin:    "user",
	})
	if err != nil {
		t.Fatalf("TakeOver (provider_live_view): %v", err)
	}
	if takeoverRes.LiveView == nil || takeoverRes.LiveView.URL == "" {
		t.Fatalf("expected decrypted LiveView handoff in authenticated TakeOver response")
	}
	if !strings.Contains(takeoverRes.LiveView.URL, "/fake/browser-mcp/live-view/") {
		t.Fatalf("unexpected LiveView URL: %q", takeoverRes.LiveView.URL)
	}

	// 4. Human opens & completes the CAPTCHA via /fake/browser-mcp/live-view/{token}!
	completeReq, err := http.NewRequestWithContext(ctx, http.MethodPost, takeoverRes.LiveView.URL, strings.NewReader(`{"action":"complete"}`))
	if err != nil {
		t.Fatalf("build live view completion request: %v", err)
	}
	completeReq.Header.Set("Content-Type", "application/json")
	completeResp, err := http.DefaultClient.Do(completeReq)
	if err != nil {
		t.Fatalf("complete live view: %v", err)
	}
	_ = completeResp.Body.Close()
	if completeResp.StatusCode != http.StatusOK {
		t.Fatalf("expected 200 OK completing fake live-view, got %d", completeResp.StatusCode)
	}

	// 5. Human calls Finish -> resumes parked run reusing exact same remote_context_id!
	finishRes, err := mgr.Finish(ctx, signin.FinishInput{
		RequestID:  reqRes.Request.ID,
		AnsweredBy: "user:owner",
		Origin:     "user",
	})
	if err != nil {
		t.Fatalf("Finish: %v", err)
	}
	if finishRes.Request.Status != signin.StatusFinished {
		t.Fatalf("expected finished status, got %s", finishRes.Request.Status)
	}
	if finishRes.RemoteContextID != expectedRemoteContextID || resumedContextID != expectedRemoteContextID {
		t.Fatalf("expected reused remote_context_id=%q, got finish=%q callback=%q",
			expectedRemoteContextID, finishRes.RemoteContextID, resumedContextID)
	}
	if finishRes.Resume == nil || finishRes.Resume.Status != loop.StatusDone {
		t.Fatalf("expected parked run to resume, got %+v", finishRes.Resume)
	}
	if finishRes.ResumedSession == nil {
		t.Fatalf("expected ResumedSession reopened with persistent remote_context_id")
	}
	defer finishRes.ResumedSession.Close()
	if finishRes.ResumedSession.RemoteContextID() != expectedRemoteContextID {
		t.Fatalf("expected resumed session RemoteContextID=%q, got %q",
			expectedRemoteContextID, finishRes.ResumedSession.RemoteContextID())
	}

	// 6. Verify persisted remote_context_id lookup returns the exact context AND snapshot succeeds!
	persistedCtxID, err := mgr.LatestRemoteContextID(ctx, botID, "https://crm.acme.localtest.me")
	if err != nil || persistedCtxID != expectedRemoteContextID {
		t.Fatalf("expected LatestRemoteContextID=%q, got %q err=%v", expectedRemoteContextID, persistedCtxID, err)
	}
	snap, err := finishRes.ResumedSession.Snapshot(ctx, ports.BrowserSnapshotOpts{})
	if err != nil {
		t.Fatalf("post-finish snapshot on resumed browserbase session: %v", err)
	}
	if snap.Page.URL == "" && len(snap.Nodes) == 0 {
		t.Fatalf("expected populated snapshot from resumed remote context")
	}

	if err := chain.Verify(ctx, accountID); err != nil {
		t.Fatalf("audit chain verify failed: %v", err)
	}
}

// ---------------------------------------------------------------------------
// CR-009 (AC-CR009-1): 4-Layer MFA Integration —
//  Layer 1: Local residential host profile affinity (Apple/Facebook/Google)
//  Layer 2: Vault RFC 6238 TOTP silent ref injection under SecretScrubber
//  Layer 3: Opt-in scoped <=120s Mail/SMS deterministic OTP matcher
//  Layer 4: 1-tap HITL MFA quick-entry + 3-attempt anti-lockout cap escalating
//           immediately to Live Browser Takeover (`request_sign_in` + park).
// ---------------------------------------------------------------------------

func TestAC_CR009_1_FourLayerMFAAndThreeFailureTakeoverEscalation(t *testing.T) {
	const (
		accountID = "01J0ACCT000000000000000001"
		botID     = "01J0BOT0000000000000000001"
		runID     = "01J0RUN0000000000000000001"
		convID    = "01J0CONV000000000000000001"
		totpSeed  = "JBSWY3DPEHPK3PXP"
	)

	clk := fakes.NewFakeClock(time.Date(2026, 12, 12, 18, 0, 0, 0, time.UTC))
	logger, logBuf := newCaptureLogger()
	_, db := openMigratedBotSQLite(t)
	chain, auditRec := openAuditChainAndRecorder(t, db, clk)

	pcStore, err := prodcapstore.Open(context.Background(), prodcapstore.DialectSQLite, ":memory:", prodcapstore.WithClock(clk))
	if err != nil {
		t.Fatalf("open prodcap store: %v", err)
	}
	defer pcStore.Close()
	pcSQL, err := pcStore.DB().DB()
	if err != nil {
		t.Fatalf("pcStore.DB().DB(): %v", err)
	}
	if err := prodcapstore.MigrateSQLite(context.Background(), pcSQL); err != nil {
		t.Fatalf("prodcapstore.MigrateSQLite: %v", err)
	}

	compStore, err := computers.OpenSQLDB(db, computers.DialectSQLite)
	if err != nil {
		t.Fatalf("open computers store: %v", err)
	}
	defer compStore.Close()

	scrubber := vault.NewScrubber()
	pol := newGrantedPolicyEngine(t)
	memBus := fakes.NewMemoryBus(clk)

	vaultSvc := newTestVaultService(t, pol, auditRec, scrubber, clk, logger,
		struct{ id, acct, name string }{botID, accountID, "atlas"},
	)

	ctx := ports.WithAccount(context.Background(), accountID)
	totpMeta, err := vaultSvc.Create(ctx, ports.CredentialCreateRequest{
		Scope:        ports.CredentialScopeAccount,
		Name:         "acme-sso-totp",
		Kind:         ports.CredentialKindTOTPSeed,
		SitePatterns: []string{"https://sso.acme.localtest.me/*"},
		AllowedTools: []string{mfa.ToolMFATOTP, signin.ToolBrowserUseCredential},
		CreatedBy:    "01J0USER000000000000000001",
		Payload:      map[string]string{"totp_seed": totpSeed},
	})
	if err != nil {
		t.Fatalf("store totp credential: %v", err)
	}
	if err := vaultSvc.SetBotGrants(ctx, totpMeta.ID, []string{botID}, "01J0USER000000000000000001"); err != nil {
		t.Fatalf("SetBotGrants(totp): %v", err)
	}

	botIDPtr := botID
	totpIDPtr := totpMeta.ID
	if err := pcStore.MFASitePolicies().Put(ctx, prodcapstore.MFASitePolicy{
		AccountID:         accountID,
		BotID:             &botIDPtr,
		Domain:            "sso.acme.localtest.me",
		VaultTOTPSecretID: &totpIDPtr,
		MaxAttempts:       3,
	}); err != nil {
		t.Fatalf("put totp policy: %v", err)
	}
	if err := pcStore.MFASitePolicies().Put(ctx, prodcapstore.MFASitePolicy{
		AccountID:          accountID,
		BotID:              &botIDPtr,
		Domain:             "otp.acme.localtest.me",
		AllowMailOTPMatch:  true,
		OTPSenderAllowlist: prodcapstore.JSONText(`["security@acme.localtest.me"]`),
		OTPWindowSec:       120,
		MaxAttempts:        3,
	}); err != nil {
		t.Fatalf("put scoped otp policy: %v", err)
	}

	mfaBroker := mfa.NewBroker(
		mfa.WithVault(vaultSvc),
		mfa.WithPolicyRepo(pcStore.MFASitePolicies()),
		mfa.WithPolicy(pol),
		mfa.WithAuditSink(mfa.NewMemoryAuditSink()),
		mfa.WithScrubber(scrubber),
		mfa.WithClock(clk),
		mfa.WithLogger(logger),
	)

	resumer := newFakeParkResumer()
	mgr := signin.NewManager(signin.ManagerConfig{
		Policy:    pol,
		Audit:     signin.NewAuditChainAdapter(chain, clk),
		Store:     compStore.SignInRequests(),
		Resumer:   resumer,
		MFABroker: mfaBroker,
		Scrubber:  scrubber,
		Bus:       memBus,
		Clock:     clk,
		Logger:    logger,
	})

	// Layer 1: Local residential host profile affinity for Apple / Facebook / Google!
	t.Run("Layer1_high_friction_sites_prefer_local_host_profile", func(t *testing.T) {
		for _, domain := range []string{"apple.com", "facebook.com", "accounts.google.com"} {
			rec, err := mgr.ResolveProfileAffinity(ctx, signin.Target{
				AccountID:    accountID,
				BotID:        botID,
				RunID:        runID,
				HasLocalHost: true,
			}, domain)
			if err != nil {
				t.Fatalf("ResolveProfileAffinity(%s): %v", domain, err)
			}
			if !rec.PreferLocalHostProfile || !rec.HighFrictionSite || !rec.ProtectedAuthProfile {
				t.Fatalf("domain=%s expected local host profile affinity, got %+v", domain, rec)
			}
			if rec.PreferredBackend != ports.BrowserBackendPlaywrightPersistentMCP {
				t.Fatalf("domain=%s expected playwright-persistent-mcp, got %s", domain, rec.PreferredBackend)
			}
		}
	})

	// Layer 2: Vault RFC 6238 TOTP silent ref injection under live SecretScrubber!
	t.Run("Layer2_vault_totp_silent_injection_never_leaks_digits", func(t *testing.T) {
		sess := newFixtureSession("sess-totp", "https://sso.acme.localtest.me/mfa")
		wantCodeBytes, _, err := mfa.ComputeTOTPBase32(totpSeed, clk.Now(), mfa.TOTPOptions{
			Algorithm: mfa.TOTPAlgorithmSHA1,
			Digits:    mfa.DefaultTOTPDigits,
			PeriodSec: mfa.DefaultTOTPPeriodSec,
		})
		if err != nil {
			t.Fatalf("compute totp: %v", err)
		}
		wantDigits := string(wantCodeBytes)

		res, err := mgr.HandleMFAChallenge(ctx, signin.MFAChallengeRequest{
			Target: signin.Target{
				AccountID:      accountID,
				BotID:          botID,
				ConversationID: convID,
				RunID:          runID,
				Session:        sess,
				CurrentURL:     "https://sso.acme.localtest.me/mfa",
				Mode:           ports.PolicyModeFull,
				Origin:         "user",
			},
			Domain: "sso.acme.localtest.me",
			Ref:    "otp-input",
			Submit: true,
			At:     clk.Now(),
		})
		if err != nil {
			t.Fatalf("HandleMFAChallenge (vault_totp): %v", err)
		}
		if !res.Injected || !res.Accepted || !res.ScreenshotsMasked {
			t.Fatalf("expected injected=true accepted=true screenshots_masked=true, got %+v", res)
		}
		calls := sess.TypedCalls()
		if len(calls) != 1 || calls[0].Text != wantDigits || !calls[0].Secret {
			t.Fatalf("expected 1 secret typed call matching TOTP length %d", len(wantDigits))
		}

		resJSON, _ := json.Marshal(res)
		if strings.Contains(string(resJSON), wantDigits) {
			t.Fatalf("CRITICAL: TOTP digits leaked into MFAChallengeResult JSON!")
		}
		if strings.Contains(logBuf.String(), wantDigits) {
			t.Fatalf("CRITICAL: TOTP digits leaked into structured logs!")
		}
		scrubbedTranscript := scrubber.ScrubString("Attempted login with " + wantDigits)
		if strings.Contains(scrubbedTranscript, wantDigits) {
			t.Fatalf("CRITICAL: SecretScrubber failed to scrub TOTP digits from transcript!")
		}

		mfaBroker.ResetAttempts(ctx, "sso.acme.localtest.me")
	})

	// Layer 3: Opt-in scoped <= 120s Mail/SMS deterministic OTP matcher!
	t.Run("Layer3_scoped_mail_otp_matcher_and_window_enforcement", func(t *testing.T) {
		sess := newFixtureSession("sess-otp", "https://otp.acme.localtest.me/verify")
		res, err := mgr.HandleMFAChallenge(ctx, signin.MFAChallengeRequest{
			Target: signin.Target{
				AccountID:      accountID,
				BotID:          botID,
				ConversationID: convID,
				RunID:          runID,
				Session:        sess,
				CurrentURL:     "https://otp.acme.localtest.me/verify",
				Mode:           ports.PolicyModeFull,
				Origin:         "user",
			},
			Domain: "otp.acme.localtest.me",
			Ref:    "otp-field",
			ScopedOTP: &prodcap.ScopedOTPRequest{
				AccountID:  accountID,
				BotID:      botID,
				Domain:     "otp.acme.localtest.me",
				Sender:     "security@acme.localtest.me",
				Channel:    prodcap.OTPChannelMail,
				Body:       "Your Acme verification code is 739104. Valid for 2 minutes.",
				ReceivedAt: clk.Now().Add(-30 * time.Second),
			},
		})
		if err != nil {
			t.Fatalf("HandleMFAChallenge (scoped_otp): %v", err)
		}
		if !res.Injected || res.Strategy != prodcap.MFAStrategyScopedOTPMatch {
			t.Fatalf("expected scoped_otp_match injection, got %+v", res)
		}
		calls := sess.TypedCalls()
		if len(calls) != 1 || calls[0].Text != "739104" || !calls[0].Secret {
			t.Fatalf("expected 1 secret typed OTP call")
		}
		if strings.Contains(logBuf.String(), "739104") {
			t.Fatalf("CRITICAL: scoped OTP leaked into logs!")
		}

		// Expired OTP (> 120s old) must be rejected!
		_, err = mgr.HandleMFAChallenge(ctx, signin.MFAChallengeRequest{
			Target: signin.Target{
				AccountID:  accountID,
				BotID:      botID,
				RunID:      runID,
				Session:    sess,
				CurrentURL: "https://otp.acme.localtest.me/verify",
				Mode:       ports.PolicyModeFull,
			},
			Domain: "otp.acme.localtest.me",
			Ref:    "otp-field",
			ScopedOTP: &prodcap.ScopedOTPRequest{
				AccountID:  accountID,
				BotID:      botID,
				Domain:     "otp.acme.localtest.me",
				Sender:     "security@acme.localtest.me",
				Channel:    prodcap.OTPChannelMail,
				Body:       "Your stale code is 998877",
				ReceivedAt: clk.Now().Add(-180 * time.Second),
			},
		})
		if err == nil {
			t.Fatalf("expected error for >120s expired OTP")
		}
	})

	// Layer 4: 1-tap HITL MFA quick-entry (with byte zeroization + F2 untrusted rejection).
	t.Run("Layer4_hitl_quick_entry_and_zeroization", func(t *testing.T) {
		sess := newFixtureSession("sess-hitl", "https://custom-mfa.acme.localtest.me/mfa")
		target := signin.Target{
			AccountID:      accountID,
			BotID:          botID,
			ConversationID: convID,
			RunID:          runID,
			Session:        sess,
			CurrentURL:     "https://custom-mfa.acme.localtest.me/mfa",
			Mode:           ports.PolicyModeFull,
			Origin:         "user",
		}
		reqOut, err := mgr.RequestSignIn(ctx, signin.RequestSignInInput{
			Target: target,
			Site:   "custom-mfa.acme.localtest.me",
			Reason: "MFA quick entry",
		})
		if err != nil {
			t.Fatalf("RequestSignIn for HITL: %v", err)
		}
		res, err := mgr.HandleMFAChallenge(ctx, signin.MFAChallengeRequest{
			Target:          target,
			SignInRequestID: reqOut.Request.ID,
			Domain:          "custom-mfa.acme.localtest.me",
			Ref:             "hitl-input",
			HITLTTL:         2 * time.Minute,
		})
		if err != nil || res.HITLChallenge == nil {
			t.Fatalf("expected HITL challenge opened, got res=%+v err=%v", res, err)
		}

		// Untrusted actor MUST be rejected (F2)!
		if _, _, err := mgr.SubmitMFAQuickEntryCode(ctx, signin.MFAQuickEntrySubmission{
			SignInRequestID: reqOut.Request.ID,
			ChallengeID:     res.HITLChallenge.ChallengeID,
			Domain:          "custom-mfa.acme.localtest.me",
			BotID:           botID,
			RunID:           runID,
			Code:            []byte("123456"),
			SubmittedBy:     "bot:rogue",
			Origin:          "email",
			Untrusted:       true,
		}); !errors.Is(err, signin.ErrUntrustedActor) {
			t.Fatalf("expected ErrUntrustedActor on untrusted HITL submission, got %v", err)
		}

		codeBuf := []byte("654321")
		var wg sync.WaitGroup
		wg.Add(1)
		var injectErr error
		go func() {
			defer wg.Done()
			_, injectErr = mgr.AwaitAndInjectMFAQuickEntry(ctx, target, res.HITLChallenge.ChallengeID, "hitl-input", true, true)
		}()
		time.Sleep(15 * time.Millisecond)
		if _, _, err := mgr.SubmitMFAQuickEntryCode(ctx, signin.MFAQuickEntrySubmission{
			SignInRequestID: reqOut.Request.ID,
			ChallengeID:     res.HITLChallenge.ChallengeID,
			Domain:          "custom-mfa.acme.localtest.me",
			PageURL:         "https://custom-mfa.acme.localtest.me/mfa",
			BotID:           botID,
			RunID:           runID,
			Code:            codeBuf,
			SubmittedBy:     "user:owner",
			Origin:          "user",
		}); err != nil {
			t.Fatalf("SubmitMFAQuickEntryCode: %v", err)
		}
		wg.Wait()
		if injectErr != nil {
			t.Fatalf("AwaitAndInjectMFAQuickEntry: %v", injectErr)
		}
		for i, b := range codeBuf {
			if b != 0 {
				t.Fatalf("expected codeBuf[%d] == 0 after zeroization, got %d", i, b)
			}
		}
		calls := sess.TypedCalls()
		if len(calls) != 1 || calls[0].Text != "654321" || !calls[0].Secret {
			t.Fatalf("expected 1 secret typed HITL call")
		}
		if strings.Contains(logBuf.String(), "654321") {
			t.Fatalf("CRITICAL: HITL quick-entry code leaked into logs!")
		}
	})

	// AC-CR009-1: 3 failed MFA attempts IMMEDIATELY pause and escalate to Live Browser Takeover!
	t.Run("AC_CR009_1_three_failed_mfa_attempts_escalate_to_live_takeover", func(t *testing.T) {
		mfaBroker.ResetAttempts(ctx, "sso.acme.localtest.me")
		sess := newFixtureSession("sess-3fail", "https://sso.acme.localtest.me/mfa")
		target := signin.Target{
			AccountID:      accountID,
			BotID:          botID,
			ConversationID: convID,
			RunID:          "run-cr009-escalate",
			ComputerID:     "box-cr009",
			Session:        sess,
			CurrentURL:     "https://sso.acme.localtest.me/mfa",
			BackendKind:    ports.BrowserBackendBoxChromeDP,
			Mode:           ports.PolicyModeFull,
			Origin:         "user",
		}
		alwaysReject := func(context.Context) (bool, error) { return false, nil }

		// Attempt 1 -> rejected, 2 remaining, not yet escalated.
		r1, err := mgr.HandleMFAChallenge(ctx, signin.MFAChallengeRequest{
			Target: target,
			Domain: "sso.acme.localtest.me",
			Ref:    "otp-input",
			Verify: alwaysReject,
			At:     clk.Now(),
		})
		if err != nil || r1.Accepted || r1.EscalatedToTakeover || r1.AttemptsRemaining != 2 {
			t.Fatalf("attempt 1: expected rejected remaining=2, got res=%+v err=%v", r1, err)
		}

		// Attempt 2 -> rejected, 1 remaining, not yet escalated.
		r2, err := mgr.HandleMFAChallenge(ctx, signin.MFAChallengeRequest{
			Target: target,
			Domain: "sso.acme.localtest.me",
			Ref:    "otp-input",
			Verify: alwaysReject,
			At:     clk.Now(),
		})
		if err != nil || r2.Accepted || r2.EscalatedToTakeover || r2.AttemptsRemaining != 1 {
			t.Fatalf("attempt 2: expected rejected remaining=1, got res=%+v err=%v", r2, err)
		}

		// Attempt 3 -> IMMEDIATELY pauses (`park.WaitUserError`) and escalates to Live Browser Takeover!
		r3, err := mgr.HandleMFAChallenge(ctx, signin.MFAChallengeRequest{
			Target: target,
			Domain: "sso.acme.localtest.me",
			Ref:    "otp-input",
			Verify: alwaysReject,
			At:     clk.Now(),
		})
		if _, isWait := park.AsWaitUser(err); !isWait {
			t.Fatalf("attempt 3: expected park.WaitUserError escalation, got err=%v", err)
		}
		if !r3.EscalatedToTakeover || r3.SignInRequest == nil || r3.SignInRequest.Status != signin.StatusOpen {
			t.Fatalf("attempt 3: expected EscalatedToTakeover=true with open SignInRequest, got %+v", r3)
		}
		if r3.AttemptsRemaining != 0 {
			t.Fatalf("attempt 3: expected AttemptsRemaining=0, got %d", r3.AttemptsRemaining)
		}

		// Verify signin.requested was emitted to notify the human for Live Browser Takeover!
		busData := collectBusPayloads(memBus, signin.EventTopicSigninRequested)
		if !strings.Contains(busData, r3.SignInRequest.ID) {
			t.Fatalf("expected escalated sign-in request ID %s in signin.requested event", r3.SignInRequest.ID)
		}

		// Attempt 4 before human finishes takeover is ALSO immediately blocked/escalated without typing!
		typedBefore4 := len(sess.TypedCalls())
		_, err4 := mgr.HandleMFAChallenge(ctx, signin.MFAChallengeRequest{
			Target: target,
			Domain: "sso.acme.localtest.me",
			Ref:    "otp-input",
			Verify: alwaysReject,
			At:     clk.Now(),
		})
		if _, isWait4 := park.AsWaitUser(err4); !isWait4 {
			t.Fatalf("attempt 4: expected immediate takeover pause, got %v", err4)
		}
		if len(sess.TypedCalls()) != typedBefore4 {
			t.Fatalf("attempt 4 must NOT type another code after 3-attempt cap!")
		}
	})

	if err := chain.Verify(ctx, accountID); err != nil {
		t.Fatalf("audit chain verify failed: %v", err)
	}
}

// ---------------------------------------------------------------------------
// AC-3: hugod Wire lifecycle, concurrent -race safety, and audit integrity.
// ---------------------------------------------------------------------------

func TestAC3_HugodWireAndConcurrentRaceSafety(t *testing.T) {
	ctx := context.Background()
	app, err := botapp.New(ctx, botapp.Config{
		SkipSQLite: true,
	})
	if err != nil {
		t.Fatalf("botapp.New: %v", err)
	}
	if err := signin.Wire(app); err != nil {
		t.Fatalf("signin.Wire: %v", err)
	}
	rt := signin.FromApp(app)
	if rt == nil || rt.Manager == nil || rt.Typer == nil || rt.Scrubber == nil {
		t.Fatalf("expected wired signin Runtime from app, got %+v", rt)
	}

	// Default wired runtime fails closed when no policy/audit is bound yet.
	acctCtx := ports.WithAccount(ctx, "acct-acme")
	_, err = rt.Typer.TypeSecret(acctCtx, signin.Target{
		AccountID:  "acct-acme",
		BotID:      "bot-atlas",
		RunID:      "run-wire-1",
		Session:    newFixtureSession("s-wire", "https://crm.acme.localtest.me/login"),
		CurrentURL: "https://crm.acme.localtest.me/login",
		Mode:       ports.PolicyModeFull,
	}, signin.TypeSecretRequest{Ref: "e1", Secret: "test"})
	if !errors.Is(err, signin.ErrPolicyDenied) {
		t.Fatalf("expected fail-closed ErrPolicyUnavailable on unbound runtime, got %v", err)
	}

	if err := app.Close(ctx); err != nil {
		t.Fatalf("app.Close: %v", err)
	}
	if signin.FromApp(app) != nil {
		t.Fatalf("expected runtime unregistered after app.Close")
	}

	// Concurrent -race stress test on Manager and SecretTyper.
	clk := fakes.NewFakeClock(time.Date(2026, 12, 12, 19, 0, 0, 0, time.UTC))
	memSecrets := fakes.NewMemorySecrets()
	_ = memSecrets.Put(acctCtx, "keychain:shared_secret", "RaceSecretValue#909")

	mgr := signin.NewManager(signin.ManagerConfig{
		Policy:   policyengine.New(),
		Audit:    signin.NewMemoryAuditRecorder(),
		Resumer:  newFakeParkResumer(),
		Scrubber: vault.NewScrubber(),
		Clock:    clk,
	})
	typer := signin.NewSecretTyper(signin.SecretTyperConfig{
		Policy:   newGrantedPolicyEngine(t),
		Audit:    signin.NewMemoryAuditRecorder(),
		Keychain: memSecrets,
		Scrubber: vault.NewScrubber(),
		Clock:    clk,
	})
	if err := typer.BindKeychainOrigin("acct-acme", "shared_secret", signin.KeychainOriginBinding{
		SitePatterns: []string{"https://crm.acme.localtest.me"},
	}); err != nil {
		t.Fatalf("BindKeychainOrigin: %v", err)
	}

	var wg sync.WaitGroup
	for i := 0; i < 8; i++ {
		i := i
		wg.Add(1)
		go func() {
			defer wg.Done()
			s := newFixtureSession(fmt.Sprintf("sess-race-%d", i), "https://crm.acme.localtest.me/login")
			target := signin.Target{
				AccountID:  "acct-acme",
				BotID:      "bot-atlas",
				RunID:      fmt.Sprintf("run-race-%d", i),
				Session:    s,
				CurrentURL: "https://crm.acme.localtest.me/login",
				Mode:       ports.PolicyModeFull,
				Origin:     "user",
			}
			res, err := mgr.RequestSignIn(acctCtx, signin.RequestSignInInput{
				Target: target,
				Site:   "crm.acme.localtest.me",
				Reason: "Concurrent sign-in",
			})
			if err != nil {
				t.Errorf("goroutine %d RequestSignIn: %v", i, err)
				return
			}
			if _, err := mgr.TakeOver(acctCtx, signin.TakeOverInput{
				RequestID: res.Request.ID,
				Actor:     "user:owner",
				Origin:    "user",
			}); err != nil {
				t.Errorf("goroutine %d TakeOver: %v", i, err)
				return
			}
			if _, err := mgr.Finish(acctCtx, signin.FinishInput{
				RequestID:  res.Request.ID,
				AnsweredBy: "user:owner",
				Origin:     "user",
			}); err != nil {
				t.Errorf("goroutine %d Finish: %v", i, err)
				return
			}
			if _, err := typer.TypeSecret(acctCtx, target, signin.TypeSecretRequest{
				Ref:  "e1",
				Text: "{{secret:shared_secret}}",
			}); err != nil {
				t.Errorf("goroutine %d TypeSecret: %v", i, err)
			}
		}()
	}
	wg.Wait()
}
