package sitepolicy_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"strings"
	"sync"
	"testing"

	"github.com/hugo-ai/hugo/internal/browser/sitepolicy"
	"github.com/hugo-ai/hugo/internal/policy/cel"
	policyengine "github.com/hugo-ai/hugo/internal/policy/engine"
	"github.com/hugo-ai/hugo/pkg/ports"
	"github.com/hugo-ai/hugo/pkg/ports/prodcap"
	prodcapfake "github.com/hugo-ai/hugo/pkg/ports/prodcap/fake"
)

// spyApprovals records every approval card shown via ports.Approvals.Await.
type spyApprovals struct {
	mu       sync.Mutex
	requests []ports.ApprovalRequest
	answer   ports.ApprovalAnswer
	err      error
}

func (s *spyApprovals) Await(_ context.Context, req ports.ApprovalRequest) (ports.ApprovalAnswer, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.requests = append(s.requests, req)
	if s.err != nil {
		return ports.ApprovalAnswer{}, s.err
	}
	return s.answer, nil
}

func (s *spyApprovals) Answer(_ context.Context, _ string, _ ports.ApprovalAnswer) error {
	return nil
}

func (s *spyApprovals) Count() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return len(s.requests)
}

func (s *spyApprovals) Requests() []ports.ApprovalRequest {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([]ports.ApprovalRequest, len(s.requests))
	copy(out, s.requests)
	return out
}

// spyPolicy wraps a real ports.Policy and captures every PolicyRequest sent to Decide.
type spyPolicy struct {
	mu       sync.Mutex
	inner    ports.Policy
	requests []ports.PolicyRequest
}

func (s *spyPolicy) Decide(ctx context.Context, req ports.PolicyRequest) (ports.PolicyDecision, error) {
	s.mu.Lock()
	s.requests = append(s.requests, req)
	s.mu.Unlock()
	return s.inner.Decide(ctx, req)
}

func (s *spyPolicy) Requests() []ports.PolicyRequest {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([]ports.PolicyRequest, len(s.requests))
	copy(out, s.requests)
	return out
}

// fakeRedirectSession implements ports.BrowserSession and returns a configured
// post-navigation redirect URL while tracking Close() calls.
type fakeRedirectSession struct {
	mu          sync.Mutex
	id          string
	kind        ports.BrowserBackendKind
	redirectURL string
	navErr      error
	closed      bool
	closeCount  int
	navCount    int
	lastNavURL  string
}

func (f *fakeRedirectSession) ID() string                            { return f.id }
func (f *fakeRedirectSession) BackendKind() ports.BrowserBackendKind { return f.kind }
func (f *fakeRedirectSession) Navigate(_ context.Context, rawURL string, _ ports.BrowserNavigateOpts) (ports.BrowserPageInfo, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.navCount++
	f.lastNavURL = rawURL
	if f.navErr != nil {
		return ports.BrowserPageInfo{}, f.navErr
	}
	final := f.redirectURL
	if final == "" {
		final = rawURL
	}
	return ports.BrowserPageInfo{
		URL:   final,
		Title: "Loaded Page",
		TabID: "tab-1",
	}, nil
}
func (f *fakeRedirectSession) Snapshot(context.Context, ports.BrowserSnapshotOpts) (ports.BrowserSnapshot, error) {
	return ports.BrowserSnapshot{}, nil
}
func (f *fakeRedirectSession) Click(context.Context, string, ports.BrowserClickOpts) error {
	return nil
}
func (f *fakeRedirectSession) Type(context.Context, string, string, ports.BrowserTypeOpts) error {
	return nil
}
func (f *fakeRedirectSession) Select(context.Context, string, []string) error { return nil }
func (f *fakeRedirectSession) Press(context.Context, string) error            { return nil }
func (f *fakeRedirectSession) Extract(context.Context, ports.BrowserExtractRequest) (ports.BrowserExtractResult, error) {
	return ports.BrowserExtractResult{}, nil
}
func (f *fakeRedirectSession) Screenshot(context.Context, ports.BrowserScreenshotOpts) (ports.BrowserScreenshot, error) {
	return ports.BrowserScreenshot{}, nil
}
func (f *fakeRedirectSession) Wait(context.Context, ports.BrowserWaitOpts) error { return nil }
func (f *fakeRedirectSession) Tabs(context.Context) ([]ports.BrowserTab, error)  { return nil, nil }
func (f *fakeRedirectSession) Upload(context.Context, ports.BrowserUploadRequest) error {
	return nil
}
func (f *fakeRedirectSession) Download(context.Context, ports.BrowserDownloadRequest) (ports.BrowserDownloadResult, error) {
	return ports.BrowserDownloadResult{}, nil
}
func (f *fakeRedirectSession) LiveView(context.Context) (ports.LiveViewHandoff, error) {
	return ports.LiveViewHandoff{}, nil
}
func (f *fakeRedirectSession) RemoteContextID() string { return "" }
func (f *fakeRedirectSession) RemoteSessionID() string { return "" }
func (f *fakeRedirectSession) Close() error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.closed = true
	f.closeCount++
	return nil
}
func (f *fakeRedirectSession) Closed() bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.closed
}
func (f *fakeRedirectSession) CloseCount() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.closeCount
}
func (f *fakeRedirectSession) NavCount() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.navCount
}
func (f *fakeRedirectSession) LastNavURL() string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.lastNavURL
}

var _ ports.BrowserSession = (*fakeRedirectSession)(nil)

// TestAC1_AllowListNavigationShowsNoCard verifies AC-1:
// Given a site on the bot's allow list, when navigated, then no card is shown.
// Also verifies ask, block, typing, and feeding `action.site` to policy.Engine.
func TestAC1_AllowListNavigationShowsNoCard(t *testing.T) {
	ctx := context.Background()

	store := sitepolicy.NewMemorySiteListStore()
	store.SetBotLists("acme", "atlas", sitepolicy.SiteLists{
		Allow: []string{"crm.acme.test", "*.docs.acme.test", "cel-denied.acme.test"},
		Ask:   []string{"shop.acme.test"},
		Block: []string{"blocked.acme.test"},
	})

	// Add a CEL rule over `action.site` to prove `action.site` is fed into policy.Engine.
	staticRules, err := cel.Compile([]cel.RuleSpec{
		{
			ID:     "org-deny-cel-site",
			Scope:  cel.ScopeOrg,
			When:   `action.site == "cel-denied.acme.test"`,
			Then:   ports.PolicyOutcomeDeny,
			Reason: "blocked_site",
			Source: "test",
		},
	})
	if err != nil {
		t.Fatalf("cel.Compile: %v", err)
	}

	approvals := &spyApprovals{
		answer: ports.ApprovalAnswer{
			ApprovalID: "appr-1",
			Kind:       ports.ApprovalAllowOnce,
			Allowed:    true,
			AnsweredBy: "owner@acme.test",
		},
	}

	// Build a temporary evaluator to wire SiteBlocker and RuleProvider into policy.Engine.
	helperEval, err := sitepolicy.New(sitepolicy.Config{SiteLists: store})
	if err != nil {
		t.Fatalf("sitepolicy.New helper: %v", err)
	}

	polEngine := policyengine.New(
		policyengine.WithRuleSet(staticRules),
		policyengine.WithSiteBlocker(helperEval),
		policyengine.WithRuleProvider(helperEval.RuleProvider()),
	)
	polSpy := &spyPolicy{inner: polEngine}

	eval, err := sitepolicy.New(sitepolicy.Config{
		SiteLists: store,
		Policy:    polSpy,
		Approvals: approvals,
	})
	if err != nil {
		t.Fatalf("sitepolicy.New: %v", err)
	}

	// 1. Happy path (AC-1): Navigate to an allow-listed site under PolicyModeAsk -> NO card shown!
	sess := &fakeRedirectSession{id: "sess-1", kind: ports.BrowserBackendPlaywrightMCP}
	navRes, err := eval.Navigate(ctx, sess, sitepolicy.Request{
		AccountID:   "acme",
		BotID:       "atlas",
		RunID:       "run-ac1",
		Mode:        ports.PolicyModeAsk,
		URL:         "https://crm.acme.test/leads?token=supersecret",
		BackendKind: ports.BrowserBackendPlaywrightMCP,
	}, ports.BrowserNavigateOpts{})
	if err != nil {
		t.Fatalf("Navigate(allow-listed site): unexpected error: %v", err)
	}
	if !navRes.Decision.Allowed || navRes.Decision.ApprovalShown {
		t.Fatalf("Decision = %+v, want Allowed=true ApprovalShown=false", navRes.Decision)
	}
	if approvals.Count() != 0 {
		t.Fatalf("approvals.Await called %d times, want 0 (no card shown for allow-listed site)", approvals.Count())
	}
	if sess.Closed() {
		t.Fatalf("session was unexpectedly closed for allowed site")
	}

	// Verify `action.site` was fed to policy.Engine and query token was scrubbed.
	polReqs := polSpy.Requests()
	if len(polReqs) == 0 {
		t.Fatalf("expected Policy.Decide to be invoked")
	}
	if polReqs[0].Site != "crm.acme.test" {
		t.Fatalf("PolicyRequest.Site = %q, want %q", polReqs[0].Site, "crm.acme.test")
	}
	if strings.Contains(polReqs[0].Target, "supersecret") {
		t.Fatalf("PolicyRequest.Target leaked query token: %q", polReqs[0].Target)
	}

	// 2. Wildcard allow list (`*.docs.acme.test`) and OpType also show no card.
	typeDec, err := eval.Evaluate(ctx, sitepolicy.Request{
		AccountID:   "acme",
		BotID:       "atlas",
		RunID:       "run-ac1",
		Mode:        ports.PolicyModeAsk,
		Operation:   sitepolicy.OpType,
		URL:         "https://api.docs.acme.test/search",
		BackendKind: ports.BrowserBackendPlaywrightMCP,
		FieldName:   "Search query",
	})
	if err != nil {
		t.Fatalf("Evaluate(OpType on wildcard allow-listed site): %v", err)
	}
	if !typeDec.Allowed || typeDec.ApprovalShown || approvals.Count() != 0 {
		t.Fatalf("expected allowed without card on wildcard allow list, got dec=%+v approvals=%d", typeDec, approvals.Count())
	}

	// 3. Typing into a password field on an allow-listed site still asks (AlwaysAsks kind gate preserved).
	pwDec, err := eval.Evaluate(ctx, sitepolicy.Request{
		AccountID:   "acme",
		BotID:       "atlas",
		RunID:       "run-ac1",
		Mode:        ports.PolicyModeAsk,
		Operation:   sitepolicy.OpType,
		URL:         "https://crm.acme.test/settings",
		BackendKind: ports.BrowserBackendPlaywrightMCP,
		FieldName:   "New password",
		FieldType:   "password",
	})
	if err != nil {
		t.Fatalf("Evaluate(OpType password field with approved card): %v", err)
	}
	if !pwDec.ApprovalShown || approvals.Count() != 1 {
		t.Fatalf("expected approval card for credential_change even on allow-listed site, got dec=%+v count=%d", pwDec, approvals.Count())
	}

	// 4. Ask-listed site prompts even in PolicyModeFull.
	askDec, err := eval.Evaluate(ctx, sitepolicy.Request{
		AccountID:   "acme",
		BotID:       "atlas",
		RunID:       "run-ac1",
		Mode:        ports.PolicyModeFull,
		Operation:   sitepolicy.OpNavigate,
		URL:         "https://shop.acme.test/cart",
		BackendKind: ports.BrowserBackendPlaywrightMCP,
	})
	if err != nil {
		t.Fatalf("Evaluate(ask-listed site approved): %v", err)
	}
	if !askDec.Allowed || !askDec.ApprovalShown || approvals.Count() != 2 {
		t.Fatalf("expected approval card shown on ask-listed site, got dec=%+v count=%d", askDec, approvals.Count())
	}

	// 5. Ask-listed site denied by user returns ErrApprovalDenied.
	approvals.answer = ports.ApprovalAnswer{
		ApprovalID: "appr-deny",
		Kind:       ports.ApprovalDeny,
		Allowed:    false,
		Note:       "not now",
	}
	denyAskDec, err := eval.Evaluate(ctx, sitepolicy.Request{
		AccountID:   "acme",
		BotID:       "atlas",
		RunID:       "run-ac1",
		Mode:        ports.PolicyModeFull,
		Operation:   sitepolicy.OpNavigate,
		URL:         "https://shop.acme.test/checkout",
		BackendKind: ports.BrowserBackendPlaywrightMCP,
	})
	if !errors.Is(err, sitepolicy.ErrApprovalDenied) {
		t.Fatalf("Evaluate(ask denied) err = %v, want ErrApprovalDenied", err)
	}
	if denyAskDec.Allowed || !denyAskDec.ApprovalShown {
		t.Fatalf("expected Allowed=false ApprovalShown=true on denied card, got %+v", denyAskDec)
	}

	// 6. Block-listed site returns blocked_site without showing an approval card.
	beforeBlock := approvals.Count()
	blockDec, err := eval.Evaluate(ctx, sitepolicy.Request{
		AccountID:   "acme",
		BotID:       "atlas",
		RunID:       "run-ac1",
		Mode:        ports.PolicyModeFull,
		Operation:   sitepolicy.OpNavigate,
		URL:         "https://blocked.acme.test/home",
		BackendKind: ports.BrowserBackendPlaywrightMCP,
	})
	if !errors.Is(err, ports.ErrSiteBlocked) || sitepolicy.ErrorCode(err) != sitepolicy.ErrCodeBlockedSite {
		t.Fatalf("Evaluate(bot block list) err = %v (code=%q), want ErrSiteBlocked/blocked_site", err, sitepolicy.ErrorCode(err))
	}
	if blockDec.Allowed || blockDec.ApprovalShown || approvals.Count() != beforeBlock {
		t.Fatalf("expected no card on block-listed site, got dec=%+v", blockDec)
	}

	// 7. CEL rule matching `action.site` denies even when site is in bot's Allow list.
	_, err = eval.Evaluate(ctx, sitepolicy.Request{
		AccountID:   "acme",
		BotID:       "atlas",
		RunID:       "run-ac1",
		Mode:        ports.PolicyModeFull,
		Operation:   sitepolicy.OpNavigate,
		URL:         "https://cel-denied.acme.test/page",
		BackendKind: ports.BrowserBackendPlaywrightMCP,
	})
	if !errors.Is(err, ports.ErrSiteBlocked) || sitepolicy.ErrorCode(err) != sitepolicy.ErrCodeBlockedSite {
		t.Fatalf("Evaluate(CEL action.site deny) err = %v (code=%q), want blocked_site", err, sitepolicy.ErrorCode(err))
	}
}

// TestAC2_RedirectIntoBlockedDomainClosesTabAndReturnsBlockedSite verifies AC-2:
// Given a redirect that lands on a blocked domain, when it completes, then the
// tab is closed and the tool returns `blocked_site`.
func TestAC2_RedirectIntoBlockedDomainClosesTabAndReturnsBlockedSite(t *testing.T) {
	ctx := context.Background()

	store := sitepolicy.NewMemorySiteListStore()
	store.SetBotLists("acme", "atlas", sitepolicy.SiteLists{
		Allow: []string{"crm.acme.test"},
		Block: []string{"blocked-partner.acme.test"},
	})

	helperEval, err := sitepolicy.New(sitepolicy.Config{
		SiteLists:    store,
		OrgBlocklist: []string{"competitor.example.test"},
	})
	if err != nil {
		t.Fatalf("sitepolicy.New helper: %v", err)
	}
	polEngine := policyengine.New(
		policyengine.WithSiteBlocker(helperEval),
		policyengine.WithRuleProvider(helperEval.RuleProvider()),
	)

	eval, err := sitepolicy.New(sitepolicy.Config{
		SiteLists:    store,
		OrgBlocklist: []string{"competitor.example.test"},
		Policy:       polEngine,
	})
	if err != nil {
		t.Fatalf("sitepolicy.New: %v", err)
	}

	cases := []struct {
		name        string
		redirectURL string
	}{
		{name: "built_in_banking", redirectURL: "https://online.chase.com/login?next=account"},
		{name: "built_in_password_manager", redirectURL: "https://vault.bitwarden.com/#/login"},
		{name: "built_in_health_portal", redirectURL: "https://mychart.hospital.org/MyChart/"},
		{name: "restricted_chrome_scheme", redirectURL: "chrome://settings/passwords"},
		{name: "restricted_file_scheme", redirectURL: "file:///etc/passwd"},
		{name: "cloud_metadata_ipv4", redirectURL: "http://169.254.169.254/latest/meta-data/"},
		{name: "cloud_metadata_hex_ipv4", redirectURL: "http://0xa9fea9fe/latest/meta-data/"},
		{name: "bot_blocklist", redirectURL: "https://sub.blocked-partner.acme.test/landing"},
		{name: "org_blocklist", redirectURL: "https://app.competitor.example.test/dashboard"},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			sess := &fakeRedirectSession{
				id:          "sess-redir-" + tc.name,
				kind:        ports.BrowserBackendPlaywrightMCP,
				redirectURL: tc.redirectURL,
			}

			res, err := eval.Navigate(ctx, sess, sitepolicy.Request{
				AccountID:   "acme",
				BotID:       "atlas",
				RunID:       "run-ac2",
				Mode:        ports.PolicyModeAsk,
				URL:         "https://crm.acme.test/go",
				BackendKind: ports.BrowserBackendPlaywrightMCP,
			}, ports.BrowserNavigateOpts{})

			if err == nil {
				t.Fatalf("Navigate(redirect -> %q) succeeded, want blocked_site error", tc.redirectURL)
			}
			if !errors.Is(err, ports.ErrSiteBlocked) {
				t.Fatalf("err = %v, want errors.Is(err, ports.ErrSiteBlocked)", err)
			}
			if gotCode := sitepolicy.ErrorCode(err); gotCode != sitepolicy.ErrCodeBlockedSite {
				t.Fatalf("ErrorCode(err) = %q, want %q", gotCode, sitepolicy.ErrCodeBlockedSite)
			}
			if !strings.Contains(err.Error(), sitepolicy.ErrCodeBlockedSite) {
				t.Fatalf("err.Error() = %q, want substring %q", err.Error(), sitepolicy.ErrCodeBlockedSite)
			}
			if !sess.Closed() || sess.CloseCount() != 1 {
				t.Fatalf("tab closed = %v (count=%d), want closed once on blocked redirect", sess.Closed(), sess.CloseCount())
			}
			if !res.Decision.TabClosed || res.Decision.Allowed || res.Decision.ErrorCode != sitepolicy.ErrCodeBlockedSite {
				t.Fatalf("Decision = %+v, want Allowed=false TabClosed=true ErrorCode=blocked_site", res.Decision)
			}

			// Verify tool-layer error envelope returns `blocked_site` and tab_closed=true.
			toolRes := sitepolicy.ToolResultFromError(sitepolicy.ToolBrowserNavigate, err)
			if !toolRes.IsError || toolRes.Metadata["error"] != sitepolicy.ErrCodeBlockedSite {
				t.Fatalf("ToolResultFromError = %+v, want IsError=true Metadata[error]=blocked_site", toolRes)
			}
			var payload map[string]any
			if unmarshalErr := json.Unmarshal([]byte(toolRes.Content), &payload); unmarshalErr != nil {
				t.Fatalf("unmarshal tool payload: %v", unmarshalErr)
			}
			if payload["error"] != sitepolicy.ErrCodeBlockedSite || payload["tab_closed"] != true {
				t.Fatalf("tool payload = %+v, want error=blocked_site tab_closed=true", payload)
			}
		})
	}

	// Same-host redirect on an allowed site keeps the tab open and succeeds.
	sameHostSess := &fakeRedirectSession{
		id:          "sess-same-host",
		kind:        ports.BrowserBackendPlaywrightMCP,
		redirectURL: "https://crm.acme.test/leads/open",
	}
	okRes, err := eval.Navigate(ctx, sameHostSess, sitepolicy.Request{
		AccountID:   "acme",
		BotID:       "atlas",
		RunID:       "run-ac2-ok",
		Mode:        ports.PolicyModeAsk,
		URL:         "https://crm.acme.test/leads",
		BackendKind: ports.BrowserBackendPlaywrightMCP,
	}, ports.BrowserNavigateOpts{})
	if err != nil {
		t.Fatalf("same-host redirect failed: %v", err)
	}
	if sameHostSess.Closed() || !okRes.Decision.Allowed {
		t.Fatalf("same-host redirect closed=%v allowed=%v, want open+allowed", sameHostSess.Closed(), okRes.Decision.Allowed)
	}
}

// TestAC3_DefaultsPrecedenceIsolationAndTelemetry verifies AC-3 supporting NFRs:
// defaults.yaml loading & validation, strictest-wins precedence, SiteBlocker
// contract with policy.Engine, tenant isolation, URL secret scrubbing, and
// structured `brw.brw_sitepolicy` logging with zero secret leakage.
func TestAC3_DefaultsPrecedenceIsolationAndTelemetry(t *testing.T) {
	ctx := context.Background()

	defs, err := sitepolicy.DefaultDefaults()
	if err != nil {
		t.Fatalf("DefaultDefaults: %v", err)
	}
	if defs.Version < 1 || len(defs.BlockedSchemes) == 0 || len(defs.Categories) < 4 {
		t.Fatalf("unexpected DefaultDefaults: version=%d schemes=%d categories=%d", defs.Version, len(defs.BlockedSchemes), len(defs.Categories))
	}
	if _, err := sitepolicy.ParseDefaults([]byte("version: 0\n")); !errors.Is(err, sitepolicy.ErrInvalidDefaults) {
		t.Fatalf("ParseDefaults(invalid) = %v, want ErrInvalidDefaults", err)
	}

	// False-positive safety: benign domains containing "bank" as a substring are NOT blocked.
	var logBuf bytes.Buffer
	logger := slog.New(slog.NewJSONHandler(&logBuf, &slog.HandlerOptions{Level: slog.LevelInfo}))

	store := sitepolicy.NewMemorySiteListStore()
	// Bare "*" in Allow MUST be ignored; Block > Ask > Allow precedence MUST hold.
	store.SetOrgLists("acme", sitepolicy.SiteLists{
		Block: []string{"org-blocked.acme.test"},
	})
	store.SetBotLists("acme", "atlas", sitepolicy.SiteLists{
		Allow: []string{"*", "org-blocked.acme.test", "both-ask-allow.acme.test", "foodbank.org"},
		Ask:   []string{"both-ask-allow.acme.test"},
	})
	// Different tenant has no allow rules for foodbank.org.
	store.SetBotLists("globex", "atlas", sitepolicy.SiteLists{
		Block: []string{"foodbank.org"},
	})

	helperEval, err := sitepolicy.New(sitepolicy.Config{SiteLists: store})
	if err != nil {
		t.Fatalf("sitepolicy.New helper: %v", err)
	}
	polEngine := policyengine.New(
		policyengine.WithSiteBlocker(helperEval),
		policyengine.WithRuleProvider(helperEval.RuleProvider()),
	)
	approvals := &spyApprovals{
		answer: ports.ApprovalAnswer{Kind: ports.ApprovalAllowOnce, Allowed: true},
	}

	eval, err := sitepolicy.New(sitepolicy.Config{
		SiteLists: store,
		Policy:    polEngine,
		Approvals: approvals,
		Logger:    logger,
	})
	if err != nil {
		t.Fatalf("sitepolicy.New: %v", err)
	}

	// Verify Evaluator satisfies policyengine.SiteBlocker directly.
	if blocked, _, err := eval.IsBlocked(ctx, "online.chase.com"); err != nil || !blocked {
		t.Fatalf("IsBlocked(online.chase.com) = (%v, %v), want (true, nil)", blocked, err)
	}
	if blocked, _, err := eval.IsBlocked(ctx, "fd00:ec2::254"); err != nil || !blocked {
		t.Fatalf("IsBlocked(fd00:ec2::254) = (%v, %v), want (true, nil)", blocked, err)
	}
	if blocked, _, err := eval.IsBlocked(ctx, "foodbank.org"); err != nil || blocked {
		t.Fatalf("IsBlocked(foodbank.org) = (%v, %v), want (false, nil)", blocked, err)
	}

	// Org block beats bot allow.
	if _, err := eval.Evaluate(ctx, sitepolicy.Request{
		AccountID: "acme",
		BotID:     "atlas",
		RunID:     "run-ac3",
		URL:       "https://user:s3cr3tpass@org-blocked.acme.test/path?api_key=sk_live_secretvalue123",
	}); !errors.Is(err, ports.ErrSiteBlocked) {
		t.Fatalf("org block vs bot allow: got %v, want ErrSiteBlocked", err)
	}

	// Ask beats Allow when domain is in both lists.
	dec, err := eval.Evaluate(ctx, sitepolicy.Request{
		AccountID: "acme",
		BotID:     "atlas",
		RunID:     "run-ac3",
		Mode:      ports.PolicyModeFull,
		URL:       "https://both-ask-allow.acme.test/page",
	})
	if err != nil || !dec.ApprovalShown {
		t.Fatalf("ask vs allow: got dec=%+v err=%v, want ApprovalShown=true", dec, err)
	}

	// Bare "*" in Allow does NOT allow unmatched domains under PolicyModeAsk.
	unmatchedDec, err := eval.Evaluate(ctx, sitepolicy.Request{
		AccountID: "acme",
		BotID:     "atlas",
		RunID:     "run-ac3",
		Mode:      ports.PolicyModeAsk,
		URL:       "https://random-unlisted.example.test/",
	})
	if err != nil || !unmatchedDec.ApprovalShown || unmatchedDec.ListMatch != sitepolicy.ListActionUnmatched {
		t.Fatalf("bare '*' in allow list must be ignored, got dec=%+v err=%v", unmatchedDec, err)
	}

	// Tenant isolation: foodbank.org is allowed for acme/atlas, blocked for globex/atlas.
	acmeDec, err := eval.Evaluate(ctx, sitepolicy.Request{
		AccountID: "acme",
		BotID:     "atlas",
		RunID:     "run-ac3",
		Mode:      ports.PolicyModeAsk,
		URL:       "https://foodbank.org/donate-info",
	})
	if err != nil || !acmeDec.Allowed || acmeDec.ApprovalShown {
		t.Fatalf("acme foodbank.org: got dec=%+v err=%v, want Allowed=true ApprovalShown=false", acmeDec, err)
	}
	if _, err := eval.Evaluate(ctx, sitepolicy.Request{
		AccountID: "globex",
		BotID:     "atlas",
		RunID:     "run-ac3",
		Mode:      ports.PolicyModeFull,
		URL:       "https://foodbank.org/",
	}); !errors.Is(err, ports.ErrSiteBlocked) {
		t.Fatalf("globex foodbank.org: got %v, want ErrSiteBlocked", err)
	}

	// Nil policy engine fails closed on non-blocked sites.
	nilPolEval, err := sitepolicy.New(sitepolicy.Config{SiteLists: store})
	if err != nil {
		t.Fatalf("sitepolicy.New(nil policy): %v", err)
	}
	if _, err := nilPolEval.Evaluate(ctx, sitepolicy.Request{
		AccountID: "acme",
		BotID:     "atlas",
		URL:       "https://foodbank.org/",
	}); !errors.Is(err, sitepolicy.ErrPolicyDenied) {
		t.Fatalf("nil policy must fail closed with ErrPolicyDenied, got %v", err)
	}

	// Structured logs emit `brw.brw_sitepolicy` with correlation fields and ZERO secret leakage.
	logged := logBuf.String()
	if !strings.Contains(logged, `"msg":"brw.brw_sitepolicy"`) {
		t.Fatalf("expected brw.brw_sitepolicy log event, got: %s", logged)
	}
	for _, secret := range []string{"s3cr3tpass", "sk_live_secretvalue123"} {
		if strings.Contains(logged, secret) {
			t.Fatalf("secret %q leaked into logs: %s", secret, logged)
		}
	}
}

// TestAC4_CR007_NonOverridableSensitiveBlocklistAcrossAllBackends verifies CR-007 AC:
// Given a navigation or tab-attach request to a banking domain, password manager,
// or `chrome://settings` across every BrowserBackendKind (including
// `chrome-devtools-mcp`, `browserbase-mcp`, and `kernel-mcp`), when checked by
// BRW-SITEPOLICY, then it returns `ErrSiteBlocked` even if the bot has an allow rule.
func TestAC4_CR007_NonOverridableSensitiveBlocklistAcrossAllBackends(t *testing.T) {
	ctx := context.Background()

	// Bot explicitly tries to allow EVERY sensitive site — must NEVER override!
	store := sitepolicy.NewMemorySiteListStore()
	store.SetBotLists("acme", "atlas", sitepolicy.SiteLists{
		Allow: []string{
			"chase.com",
			"online.chase.com",
			"online.banking.example.test",
			"1password.com",
			"vault.bitwarden.com",
			"mychart.com",
			"mychart.hospital.org",
			"chrome://settings",
			"chrome-extension://abcdef",
			"file:///etc/passwd",
			"169.254.169.254",
		},
	})

	// Even with AllowAllPolicy, the built-in sensitive-site blocklist MUST still return ErrSiteBlocked.
	eval, err := sitepolicy.New(sitepolicy.Config{
		SiteLists: store,
		Policy:    ports.AllowAllPolicy{},
	})
	if err != nil {
		t.Fatalf("sitepolicy.New: %v", err)
	}

	sensitiveURLs := []string{
		"https://online.chase.com/accounts",
		"https://www.bankofamerica.com/",
		"https://online.banking.example.test/accounts",
		"https://my.1password.com/vault",
		"https://vault.bitwarden.com/#/login",
		"https://mychart.com/login",
		"https://mychart.hospital.org/portal",
		"chrome://settings",
		"chrome-extension://abcdefghijklmnop/popup.html",
		"file:///etc/passwd",
		"view-source:https://chase.com/",
		"http://169.254.169.254/latest/meta-data/",
		"http://[fd00:ec2::254]/latest/meta-data/",
		"https://crm.acme.test\\@chase.com/",
	}

	ops := []sitepolicy.OperationKind{
		sitepolicy.OpNavigate,
		sitepolicy.OpTabAttach,
		sitepolicy.OpType,
	}

	backends := ports.AllBrowserBackendKinds()
	if len(backends) < 7 {
		t.Fatalf("expected all 7 BrowserBackendKinds, got %d", len(backends))
	}

	for _, backend := range backends {
		for _, op := range ops {
			for _, targetURL := range sensitiveURLs {
				dec, err := eval.Evaluate(ctx, sitepolicy.Request{
					AccountID:   "acme",
					BotID:       "atlas",
					RunID:       "run-cr007",
					Mode:        ports.PolicyModeFull,
					Operation:   op,
					URL:         targetURL,
					BackendKind: backend,
				})
				if !errors.Is(err, ports.ErrSiteBlocked) {
					t.Fatalf("backend=%s op=%s url=%q: err=%v, want ports.ErrSiteBlocked", backend, op, targetURL, err)
				}
				if dec.Allowed || dec.ErrorCode != sitepolicy.ErrCodeBlockedSite || dec.ApprovalShown {
					t.Fatalf("backend=%s op=%s url=%q: dec=%+v, want Allowed=false ErrorCode=blocked_site ApprovalShown=false", backend, op, targetURL, dec)
				}
				if dec.BackendKind != backend {
					t.Fatalf("backend=%s: Decision.BackendKind=%q, want %q", backend, dec.BackendKind, backend)
				}
			}
		}
	}
}

// stubIntegrationRouter is a local ports-only prodcap.IntegrationRouter fake
// used to test sitepolicy's IntegrationRouter consultation without coupling
// sitepolicy tests to internal/mcp/discovery.
type stubIntegrationRouter struct {
	mu     sync.RWMutex
	routes map[string]prodcap.RouteResult
}

func newStubIntegrationRouter() *stubIntegrationRouter {
	return &stubIntegrationRouter{routes: make(map[string]prodcap.RouteResult)}
}

func (s *stubIntegrationRouter) Set(accountID, domain string, res prodcap.RouteResult) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.routes[strings.ToLower(strings.TrimSpace(accountID))+"|"+strings.ToLower(strings.TrimSpace(domain))] = res
}

func (s *stubIntegrationRouter) ResolveRoute(ctx context.Context, accountID, _ string, domain string) (prodcap.RouteResult, error) {
	if err := ctx.Err(); err != nil {
		return prodcap.RouteResult{}, err
	}
	if strings.TrimSpace(accountID) == "" {
		return prodcap.RouteResult{}, ports.ErrMissingAccount
	}
	norm := strings.ToLower(strings.TrimSpace(domain))
	s.mu.RLock()
	res, ok := s.routes[strings.ToLower(strings.TrimSpace(accountID))+"|"+norm]
	s.mu.RUnlock()
	if !ok {
		return prodcap.RouteResult{
			Domain:   norm,
			Decision: prodcap.RouteForceBrowser,
			Mode:     prodcap.RoutingModeDigitalPreferred,
			Reason:   "no digital connector discovered; fallback to browser",
		}, nil
	}
	if res.Domain == "" {
		res.Domain = norm
	}
	return res, nil
}

var _ prodcap.IntegrationRouter = (*stubIntegrationRouter)(nil)

// TestAC5_CR009_IntegrationRouterForceBrowserAndDigitalOnly verifies CR-009 AC-CR009-1:
// Site policy consults `prodcap.IntegrationRouter` (`integration_domain_policies`) before
// browser navigation via the ports interface:
//   - `force_browser` (and `denied_connectors[]`) permits browser navigation even when a cloud-known MCP exists
//   - `digital_preferred` hints the approved digital MCP connector
//   - `digital_only` refuses browser automation with explicit reason
//   - `force_browser` never overrides the non-overridable sensitive-site blocklist
func TestAC5_CR009_IntegrationRouterForceBrowserAndDigitalOnly(t *testing.T) {
	ctx := context.Background()

	// Part A: Test via a local prodcap.IntegrationRouter fake covering all routing
	// decisions including ConnectorID hints and denied_connectors fallback.
	intRouter := newStubIntegrationRouter()
	intRouter.Set("acme", "legacy-portal.example.test", prodcap.RouteResult{
		Decision: prodcap.RouteForceBrowser,
		Mode:     prodcap.RoutingModeForceBrowser,
		Reason:   "vendor MCP misses invoice export; use Browser MCP",
	})
	intRouter.Set("acme", "linear.app", prodcap.RouteResult{
		Decision:    prodcap.RouteDigital,
		Mode:        prodcap.RoutingModeDigitalPreferred,
		ConnectorID: "linear",
		EndpointURL: "https://mcp.linear.app/mcp",
		Protocol:    prodcap.ProtocolCloudDirectory,
		TrustTier:   "verified_first_party",
	})
	intRouter.Set("acme", "denied-conn.example.test", prodcap.RouteResult{
		Decision: prodcap.RouteForceBrowser,
		Mode:     prodcap.RoutingModeDigitalPreferred,
		Reason:   "approved connector denied by denied_connectors[]; fallback to browser",
	})
	intRouter.Set("acme", "strict-api.acme.test", prodcap.RouteResult{
		Decision:    prodcap.RouteDigital,
		Mode:        prodcap.RoutingModeDigitalOnly,
		ConnectorID: "strict-mcp",
		EndpointURL: "https://mcp.strict-api.acme.test/mcp",
		Protocol:    prodcap.ProtocolCloudDirectory,
		TrustTier:   "verified_first_party",
		Reason:      "compliance mandates digital_only API access",
	})
	intRouter.Set("acme", "no-conn-digital-only.acme.test", prodcap.RouteResult{
		Decision: prodcap.RouteDenied,
		Mode:     prodcap.RoutingModeDigitalOnly,
		Reason:   "browser automation forbidden on digital_only domain",
	})
	intRouter.Set("acme", "chase.com", prodcap.RouteResult{
		Decision: prodcap.RouteForceBrowser,
		Mode:     prodcap.RoutingModeForceBrowser,
		Reason:   "attempted override on banking site",
	})

	siteStore := sitepolicy.NewMemorySiteListStore()
	siteStore.SetBotLists("acme", "atlas", sitepolicy.SiteLists{
		Allow: []string{
			"legacy-portal.example.test",
			"linear.app",
			"denied-conn.example.test",
			"strict-api.acme.test",
			"no-conn-digital-only.acme.test",
			"crm.acme.test",
		},
	})

	helperEval, err := sitepolicy.New(sitepolicy.Config{SiteLists: siteStore})
	if err != nil {
		t.Fatalf("sitepolicy.New helper: %v", err)
	}
	polEngine := policyengine.New(
		policyengine.WithSiteBlocker(helperEval),
		policyengine.WithRuleProvider(helperEval.RuleProvider()),
	)

	eval, err := sitepolicy.New(sitepolicy.Config{
		SiteLists:         siteStore,
		Policy:            polEngine,
		IntegrationRouter: intRouter,
	})
	if err != nil {
		t.Fatalf("sitepolicy.New: %v", err)
	}

	// 1. `force_browser` permits browser navigation even though a cloud-known MCP connector exists.
	fbDec, err := eval.Evaluate(ctx, sitepolicy.Request{
		AccountID:   "acme",
		BotID:       "atlas",
		RunID:       "run-cr009",
		Mode:        ports.PolicyModeAsk,
		Operation:   sitepolicy.OpNavigate,
		URL:         "https://legacy-portal.example.test/invoices",
		BackendKind: ports.BrowserBackendPlaywrightMCP,
	})
	if err != nil {
		t.Fatalf("force_browser Evaluate failed: %v", err)
	}
	if !fbDec.Allowed || fbDec.Integration == nil || !fbDec.Integration.BypassDigitalMCP || fbDec.Integration.Decision != prodcap.RouteForceBrowser {
		t.Fatalf("force_browser Decision = %+v, want Allowed=true Integration.BypassDigitalMCP=true Decision=force_browser", fbDec)
	}

	// 2. `denied_connectors[]` falls back straight to Browser MCP.
	deniedConnDec, err := eval.Evaluate(ctx, sitepolicy.Request{
		AccountID:   "acme",
		BotID:       "atlas",
		RunID:       "run-cr009",
		Mode:        ports.PolicyModeAsk,
		Operation:   sitepolicy.OpNavigate,
		URL:         "https://denied-conn.example.test/tasks",
		BackendKind: ports.BrowserBackendBrowserbaseMCP,
	})
	if err != nil {
		t.Fatalf("denied_connectors Evaluate failed: %v", err)
	}
	if !deniedConnDec.Allowed || deniedConnDec.Integration == nil || !deniedConnDec.Integration.BypassDigitalMCP {
		t.Fatalf("denied_connectors Decision = %+v, want Allowed=true BypassDigitalMCP=true", deniedConnDec)
	}

	// 3. `digital_preferred` hints the approved digital MCP connector.
	dpDec, err := eval.Evaluate(ctx, sitepolicy.Request{
		AccountID:   "acme",
		BotID:       "atlas",
		RunID:       "run-cr009",
		Mode:        ports.PolicyModeAsk,
		Operation:   sitepolicy.OpNavigate,
		URL:         "https://linear.app/acme/issues",
		BackendKind: ports.BrowserBackendPlaywrightMCP,
	})
	if err != nil {
		t.Fatalf("digital_preferred Evaluate failed: %v", err)
	}
	if !dpDec.Allowed || dpDec.Integration == nil ||
		dpDec.Integration.Decision != prodcap.RouteDigital ||
		dpDec.Integration.ConnectorID != "linear" ||
		dpDec.Integration.EndpointURL != "https://mcp.linear.app/mcp" {
		t.Fatalf("digital_preferred Decision = %+v, want Allowed=true Integration hinting linear MCP", dpDec)
	}

	// 4. `digital_only` refuses browser automation with explicit reason — BOTH when an approved
	// connector exists AND when none exists, even when the domain is on the bot's Allow list.
	for _, targetURL := range []string{
		"https://strict-api.acme.test/records",
		"https://no-conn-digital-only.acme.test/records",
	} {
		doDec, err := eval.Evaluate(ctx, sitepolicy.Request{
			AccountID:   "acme",
			BotID:       "atlas",
			RunID:       "run-cr009",
			Mode:        ports.PolicyModeFull,
			Operation:   sitepolicy.OpNavigate,
			URL:         targetURL,
			BackendKind: ports.BrowserBackendPlaywrightMCP,
		})
		if !errors.Is(err, sitepolicy.ErrDigitalOnly) {
			t.Fatalf("digital_only(%q) err = %v, want ErrDigitalOnly", targetURL, err)
		}
		if sitepolicy.ErrorCode(err) != sitepolicy.ErrCodeDigitalOnly {
			t.Fatalf("digital_only(%q) code = %q, want %q", targetURL, sitepolicy.ErrorCode(err), sitepolicy.ErrCodeDigitalOnly)
		}
		if !strings.Contains(strings.ToLower(err.Error()), "digital_only") || doDec.Allowed {
			t.Fatalf("digital_only(%q) dec=%+v err=%v, want Allowed=false and explicit digital_only reason", targetURL, doDec, err)
		}
	}

	// 5. Cross-host redirect onto a `digital_only` domain closes the tab and returns `digital_only`.
	redirSess := &fakeRedirectSession{
		id:          "sess-redir-digital-only",
		kind:        ports.BrowserBackendPlaywrightMCP,
		redirectURL: "https://strict-api.acme.test/oauth",
	}
	_, err = eval.Navigate(ctx, redirSess, sitepolicy.Request{
		AccountID:   "acme",
		BotID:       "atlas",
		RunID:       "run-cr009-redir",
		Mode:        ports.PolicyModeAsk,
		URL:         "https://crm.acme.test/go",
		BackendKind: ports.BrowserBackendPlaywrightMCP,
	}, ports.BrowserNavigateOpts{})
	if !errors.Is(err, sitepolicy.ErrDigitalOnly) || !redirSess.Closed() {
		t.Fatalf("redirect to digital_only: err=%v closed=%v, want ErrDigitalOnly + tab closed", err, redirSess.Closed())
	}

	// 6. `force_browser` on a banking site NEVER overrides the built-in sensitive-site blocklist.
	_, err = eval.Evaluate(ctx, sitepolicy.Request{
		AccountID:   "acme",
		BotID:       "atlas",
		RunID:       "run-cr009-bank",
		Mode:        ports.PolicyModeFull,
		Operation:   sitepolicy.OpNavigate,
		URL:         "https://chase.com/",
		BackendKind: ports.BrowserBackendPlaywrightMCP,
	})
	if !errors.Is(err, ports.ErrSiteBlocked) || sitepolicy.ErrorCode(err) != sitepolicy.ErrCodeBlockedSite {
		t.Fatalf("force_browser on chase.com must still return blocked_site, got err=%v", err)
	}

	// 7. Raw non-metadata IP literals (e.g. local loopback dev portal) skip DNS-based
	// IntegrationRouter lookup without failing domain normalization.
	ipDec, err := eval.Evaluate(ctx, sitepolicy.Request{
		AccountID:   "acme",
		BotID:       "atlas",
		RunID:       "run-cr009-ip",
		Mode:        ports.PolicyModeFull,
		Operation:   sitepolicy.OpNavigate,
		URL:         "http://127.0.0.1:8080/dashboard",
		BackendKind: ports.BrowserBackendPlaywrightPersistentMCP,
	})
	if err != nil || !ipDec.Allowed || ipDec.Integration != nil {
		t.Fatalf("loopback IP with IntegrationRouter: dec=%+v err=%v, want Allowed=true Integration=nil", ipDec, err)
	}

	// Part B: Verify full end-to-end compatibility with pkg/ports/prodcap/fake.MemoryIntegrationRouter
	// (force_browser, denied_connectors[], digital_preferred, and digital_only).
	det := prodcapfake.NewIntegrationDetector("cloud-dir")
	det.SetCandidates("linear.app", prodcap.DiscoveredCandidate{
		Domain:         "linear.app",
		EndpointURL:    "https://mcp.linear.app/mcp",
		Protocol:       prodcap.ProtocolCloudDirectory,
		VendorName:     "linear",
		TrustTier:      "verified_first_party",
		OriginVerified: true,
	})
	det.SetCandidates("denied-conn.example.test", prodcap.DiscoveredCandidate{
		Domain:         "denied-conn.example.test",
		EndpointURL:    "https://mcp.denied-conn.example.test/mcp",
		Protocol:       prodcap.ProtocolCloudDirectory,
		VendorName:     "flaky-mcp",
		TrustTier:      "verified_vendor",
		OriginVerified: true,
	})
	det.SetCandidates("legacy-portal.example.test", prodcap.DiscoveredCandidate{
		Domain:         "legacy-portal.example.test",
		EndpointURL:    "https://mcp.legacy-portal.example.test/v1",
		Protocol:       prodcap.ProtocolCloudDirectory,
		VendorName:     "legacy-mcp",
		TrustTier:      "verified_vendor",
		OriginVerified: true,
	})
	fakeRouter := prodcapfake.NewIntegrationRouter(det)
	fakeRouter.SetPolicy(prodcapfake.DomainPolicySpec{
		AccountID:   "acme",
		Domain:      "legacy-portal.example.test",
		RoutingMode: prodcap.RoutingModeForceBrowser,
		Reason:      "fake router force_browser policy",
	})
	fakeRouter.SetPolicy(prodcapfake.DomainPolicySpec{
		AccountID:        "acme",
		Domain:           "denied-conn.example.test",
		RoutingMode:      prodcap.RoutingModeDigitalPreferred,
		DeniedConnectors: []string{"flaky-mcp"},
	})
	fakeRouter.SetPolicy(prodcapfake.DomainPolicySpec{
		AccountID:          "acme",
		Domain:             "linear.app",
		RoutingMode:        prodcap.RoutingModeDigitalPreferred,
		ApprovedConnectors: []string{"linear"},
	})
	fakeRouter.SetPolicy(prodcapfake.DomainPolicySpec{
		AccountID:   "acme",
		Domain:      "fake-digital-only.acme.test",
		RoutingMode: prodcap.RoutingModeDigitalOnly,
		Reason:      "fake router digital_only policy",
	})
	fakeEval, err := sitepolicy.New(sitepolicy.Config{
		SiteLists:         siteStore,
		Policy:            ports.AllowAllPolicy{},
		IntegrationRouter: fakeRouter,
	})
	if err != nil {
		t.Fatalf("sitepolicy.New(fakeRouter): %v", err)
	}
	if dec, err := fakeEval.Evaluate(ctx, sitepolicy.Request{
		AccountID: "acme",
		BotID:     "atlas",
		URL:       "https://legacy-portal.example.test/",
	}); err != nil || !dec.Allowed || dec.Integration == nil || !dec.Integration.BypassDigitalMCP {
		t.Fatalf("fake MemoryIntegrationRouter force_browser: dec=%+v err=%v", dec, err)
	}
	if dec, err := fakeEval.Evaluate(ctx, sitepolicy.Request{
		AccountID: "acme",
		BotID:     "atlas",
		URL:       "https://denied-conn.example.test/",
	}); err != nil || !dec.Allowed || dec.Integration == nil || !dec.Integration.BypassDigitalMCP {
		t.Fatalf("fake MemoryIntegrationRouter denied_connectors: dec=%+v err=%v", dec, err)
	}
	if dec, err := fakeEval.Evaluate(ctx, sitepolicy.Request{
		AccountID: "acme",
		BotID:     "atlas",
		URL:       "https://linear.app/",
	}); err != nil || !dec.Allowed || dec.Integration == nil || dec.Integration.Decision != prodcap.RouteDigital {
		t.Fatalf("fake MemoryIntegrationRouter digital_preferred: dec=%+v err=%v", dec, err)
	}
	if _, err := fakeEval.Evaluate(ctx, sitepolicy.Request{
		AccountID: "acme",
		BotID:     "atlas",
		URL:       "https://fake-digital-only.acme.test/",
	}); !errors.Is(err, sitepolicy.ErrDigitalOnly) {
		t.Fatalf("fake MemoryIntegrationRouter digital_only: got %v, want ErrDigitalOnly", err)
	}
}

// TestBugbotRound1_EnforceRedirectAndIsBlockedFailClosedOnUnparsedHosts verifies
// Round 1 Finding 1: IsBlocked and EnforceRedirect fail closed whenever SanitizeURL
// fails to parse or produces an empty hostname (unescaped %, protocol-relative //host,
// single-slash http:/host, colon-only http:host, empty URL).
func TestBugbotRound1_EnforceRedirectAndIsBlockedFailClosedOnUnparsedHosts(t *testing.T) {
	ctx := context.Background()

	store := sitepolicy.NewMemorySiteListStore()
	store.SetBotLists("acme", "atlas", sitepolicy.SiteLists{
		Allow: []string{"crm.acme.test"},
	})
	eval, err := sitepolicy.New(sitepolicy.Config{
		SiteLists: store,
		Policy:    ports.AllowAllPolicy{},
	})
	if err != nil {
		t.Fatalf("sitepolicy.New: %v", err)
	}

	malformedURLs := []string{
		"",
		"   ",
		"https://chase.com/bad%zz",
		"https://crm.acme.test/path%zz",
		"//chase.com/login",
		"//crm.acme.test/leads",
		"http:/chase.com/login",
		"https:/crm.acme.test/leads",
		"http:chase.com",
		"https:crm.acme.test",
		"https://",
		"https://crm.acme.test%252f.evil.com/path",
	}

	for _, bad := range malformedURLs {
		blocked, _, err := eval.IsBlocked(ctx, bad)
		if err != nil {
			t.Fatalf("IsBlocked(%q) unexpected error: %v", bad, err)
		}
		if !blocked {
			t.Fatalf("IsBlocked(%q) = false, want true (fail closed)", bad)
		}

		sess := &fakeRedirectSession{
			id:   "sess-bad-redir",
			kind: ports.BrowserBackendPlaywrightMCP,
		}
		dec, redirErr := eval.EnforceRedirect(ctx, sitepolicy.Request{
			AccountID:   "acme",
			BotID:       "atlas",
			RunID:       "run-f1",
			Mode:        ports.PolicyModeFull,
			URL:         "https://crm.acme.test/start",
			BackendKind: ports.BrowserBackendPlaywrightMCP,
		}, bad, sess)
		if !errors.Is(redirErr, ports.ErrSiteBlocked) {
			t.Fatalf("EnforceRedirect(%q) err = %v, want ports.ErrSiteBlocked", bad, redirErr)
		}
		if dec.Allowed || dec.Outcome != ports.PolicyOutcomeDeny || dec.ErrorCode != sitepolicy.ErrCodeBlockedSite {
			t.Fatalf("EnforceRedirect(%q) dec = %+v, want Allowed=false Outcome=deny ErrorCode=blocked_site", bad, dec)
		}
		if !sess.Closed() || !dec.TabClosed {
			t.Fatalf("EnforceRedirect(%q) did not close tab: sess.Closed=%v dec.TabClosed=%v", bad, sess.Closed(), dec.TabClosed)
		}
	}

	// End-to-end Navigate: redirect onto a malformed URL must close the tab and block.
	redirSess := &fakeRedirectSession{
		id:          "sess-nav-bad-redir",
		kind:        ports.BrowserBackendPlaywrightMCP,
		redirectURL: "http:/chase.com/accounts",
	}
	res, err := eval.Navigate(ctx, redirSess, sitepolicy.Request{
		AccountID:   "acme",
		BotID:       "atlas",
		RunID:       "run-f1-nav",
		Mode:        ports.PolicyModeFull,
		URL:         "https://crm.acme.test/go",
		BackendKind: ports.BrowserBackendPlaywrightMCP,
	}, ports.BrowserNavigateOpts{})
	if !errors.Is(err, ports.ErrSiteBlocked) || !redirSess.Closed() || res.Decision.Allowed {
		t.Fatalf("Navigate malformed redirect: res=%+v err=%v closed=%v, want ErrSiteBlocked + tab closed", res, err, redirSess.Closed())
	}
}

// TestBugbotRound1_SchemePortAmbiguityUserinfoAndCanonicalNavigate verifies
// Round 1 Finding 2: single-colon schemes (including numeric suffixes like
// file:123, chrome:9222, http:80) are blocked, embedded userinfo is rejected
// without leaking credentials anywhere, and Evaluator.Navigate passes a
// canonicalized safe URL to sess.Navigate.
func TestBugbotRound1_SchemePortAmbiguityUserinfoAndCanonicalNavigate(t *testing.T) {
	ctx := context.Background()

	var logBuf bytes.Buffer
	logger := slog.New(slog.NewJSONHandler(&logBuf, &slog.HandlerOptions{Level: slog.LevelDebug}))

	store := sitepolicy.NewMemorySiteListStore()
	store.SetBotLists("acme", "atlas", sitepolicy.SiteLists{
		Allow: []string{"crm.acme.test"},
	})

	helperEval, err := sitepolicy.New(sitepolicy.Config{SiteLists: store})
	if err != nil {
		t.Fatalf("sitepolicy.New helper: %v", err)
	}
	spyPol := &spyPolicy{
		inner: policyengine.New(
			policyengine.WithSiteBlocker(helperEval),
			policyengine.WithRuleProvider(helperEval.RuleProvider()),
		),
	}
	eval, err := sitepolicy.New(sitepolicy.Config{
		SiteLists: store,
		Policy:    spyPol,
		Logger:    logger,
	})
	if err != nil {
		t.Fatalf("sitepolicy.New: %v", err)
	}

	// 1. Single-colon schemes (including numeric suffixes that resemble host:port).
	ambiguousSchemes := []string{
		"http:chase.com",
		"http:80/login",
		"http:/chase.com/login",
		"https:443/vault",
		"https:/crm.acme.test/leads",
		"file:123",
		"file:/etc/passwd",
		"chrome:9222/settings",
		"chrome:settings",
		"edge:80/settings",
		"edge:settings",
		"devtools:80/bundled",
		"ftp:21/pub",
		"ftp://files.acme.test/pub",
		"javascript:123",
		"data:123",
		"blob:80",
	}
	for _, raw := range ambiguousSchemes {
		blocked, _, err := eval.IsBlocked(ctx, raw)
		if err != nil || !blocked {
			t.Fatalf("IsBlocked(%q) = (%v, %v), want (true, nil)", raw, blocked, err)
		}
		sess := &fakeRedirectSession{id: "sess-scheme", kind: ports.BrowserBackendPlaywrightMCP}
		_, navErr := eval.Navigate(ctx, sess, sitepolicy.Request{
			AccountID:   "acme",
			BotID:       "atlas",
			RunID:       "run-f2-scheme",
			Mode:        ports.PolicyModeFull,
			URL:         raw,
			BackendKind: ports.BrowserBackendPlaywrightMCP,
		}, ports.BrowserNavigateOpts{})
		if !errors.Is(navErr, ports.ErrSiteBlocked) {
			t.Fatalf("Navigate(%q) err = %v, want ports.ErrSiteBlocked", raw, navErr)
		}
		if sess.NavCount() != 0 {
			t.Fatalf("Navigate(%q) must not call sess.Navigate, got navCount=%d", raw, sess.NavCount())
		}
	}

	// 2. Embedded userinfo and unknown-prefix credentials must be rejected with ZERO credential leakage.
	secretCases := []struct {
		raw     string
		secrets []string
	}{
		{
			raw:     "https://aliceUser99:s3cr3tPass88@crm.acme.test/leads?token=tokQuery77",
			secrets: []string{"aliceUser99", "s3cr3tPass88", "tokQuery77"},
		},
		{
			raw:     "https://bankUser99:bankPass88@chase.com/login",
			secrets: []string{"bankUser99", "bankPass88"},
		},
		{
			raw:     "bareUser99:barePass88@crm.acme.test/leads",
			secrets: []string{"bareUser99", "barePass88"},
		},
		{
			raw:     "numPassUser99:8080@crm.acme.test/leads",
			secrets: []string{"numPassUser99"},
		},
		{
			raw:     "https://userOnly99@crm.acme.test/leads",
			secrets: []string{"userOnly99"},
		},
		{
			raw:     "secretPrefix99:secretBody88",
			secrets: []string{"secretPrefix99", "secretBody88"},
		},
	}

	for _, tc := range secretCases {
		clean, host, scheme := sitepolicy.SanitizeURL(tc.raw)
		for _, sec := range tc.secrets {
			secLower := strings.ToLower(sec)
			if strings.Contains(strings.ToLower(clean), secLower) {
				t.Fatalf("SanitizeURL(%q) leaked %q in cleanURL %q", tc.raw, sec, clean)
			}
			if strings.Contains(strings.ToLower(host), secLower) {
				t.Fatalf("SanitizeURL(%q) leaked %q in host %q", tc.raw, sec, host)
			}
			if strings.Contains(strings.ToLower(scheme), secLower) {
				t.Fatalf("SanitizeURL(%q) leaked %q in scheme %q", tc.raw, sec, scheme)
			}
		}

		sess := &fakeRedirectSession{id: "sess-cred", kind: ports.BrowserBackendPlaywrightMCP}
		dec, navErr := eval.Navigate(ctx, sess, sitepolicy.Request{
			AccountID:   "acme",
			BotID:       "atlas",
			RunID:       "run-f2-cred",
			Mode:        ports.PolicyModeFull,
			URL:         tc.raw,
			BackendKind: ports.BrowserBackendPlaywrightMCP,
		}, ports.BrowserNavigateOpts{})
		if !errors.Is(navErr, ports.ErrSiteBlocked) {
			t.Fatalf("Navigate(%q) err = %v, want ports.ErrSiteBlocked", tc.raw, navErr)
		}
		if sess.NavCount() != 0 {
			t.Fatalf("Navigate(%q) must not call sess.Navigate, got navCount=%d", tc.raw, sess.NavCount())
		}
		toolRes := sitepolicy.ToolResultFromError("call-cred", navErr)
		for _, sec := range tc.secrets {
			if strings.Contains(navErr.Error(), sec) {
				t.Fatalf("BlockedError(%q) leaked %q: %s", tc.raw, sec, navErr.Error())
			}
			if strings.Contains(string(toolRes.Content), sec) {
				t.Fatalf("ToolResultFromError(%q) leaked %q: %s", tc.raw, sec, string(toolRes.Content))
			}
			if strings.Contains(dec.Decision.SanitizedURL, sec) || strings.Contains(dec.Decision.Reason, sec) {
				t.Fatalf("Decision(%q) leaked %q: %+v", tc.raw, sec, dec.Decision)
			}
		}
	}

	for _, req := range spyPol.Requests() {
		for _, tc := range secretCases {
			for _, sec := range tc.secrets {
				if strings.Contains(req.Target, sec) || strings.Contains(req.Site, sec) || strings.Contains(string(req.Call.Arguments), sec) {
					t.Fatalf("PolicyRequest leaked %q: %+v", sec, req)
				}
			}
		}
	}
	logged := logBuf.String()
	for _, tc := range secretCases {
		for _, sec := range tc.secrets {
			if strings.Contains(logged, sec) {
				t.Fatalf("logs leaked %q: %s", sec, logged)
			}
		}
	}

	// 3. Evaluator.Navigate passes canonicalized safe URL (never raw untrimmed/mixed-case/schemeless req.URL).
	for _, tc := range []struct {
		raw  string
		want string
	}{
		{raw: "  HTTPS://CRM.ACME.TEST/leads?page=2  ", want: "https://crm.acme.test/leads?page=2"},
		{raw: "CRM.ACME.TEST/accounts", want: "https://crm.acme.test/accounts"},
	} {
		sess := &fakeRedirectSession{id: "sess-canon", kind: ports.BrowserBackendPlaywrightMCP}
		res, navErr := eval.Navigate(ctx, sess, sitepolicy.Request{
			AccountID:   "acme",
			BotID:       "atlas",
			RunID:       "run-f2-canon",
			Mode:        ports.PolicyModeAsk,
			URL:         tc.raw,
			BackendKind: ports.BrowserBackendPlaywrightMCP,
		}, ports.BrowserNavigateOpts{})
		if navErr != nil || !res.Decision.Allowed {
			t.Fatalf("Navigate(%q) failed: res=%+v err=%v", tc.raw, res, navErr)
		}
		if sess.LastNavURL() != tc.want {
			t.Fatalf("Navigate(%q) passed %q to sess.Navigate, want canonical %q", tc.raw, sess.LastNavURL(), tc.want)
		}
	}
}

// TestBugbotRound1_AccountIDContextAndEmptyTenantFailClosed verifies Round 1 Finding 4:
// siteListRuleProvider.RulesFor resolves AccountID from context, and empty AccountID
// fails closed across RulesFor, SiteListsFor, Evaluate, and EnforceRedirect.
func TestBugbotRound1_AccountIDContextAndEmptyTenantFailClosed(t *testing.T) {
	ctx := context.Background()

	store := sitepolicy.NewMemorySiteListStore()
	store.SetBotLists("acme", "atlas", sitepolicy.SiteLists{
		Block: []string{"tenant-blocked.acme.test"},
		Ask:   []string{"tenant-ask.acme.test"},
		Allow: []string{"crm.acme.test"},
	})

	// 1. MemorySiteListStore.SiteListsFor fails closed on empty account and honors context account.
	if _, err := store.SiteListsFor(ctx, "", "atlas"); !errors.Is(err, ports.ErrMissingAccount) {
		t.Fatalf("SiteListsFor empty account err = %v, want ports.ErrMissingAccount", err)
	}
	acmeCtx := ports.WithAccount(ctx, "acme")
	lists, err := store.SiteListsFor(acmeCtx, "", "atlas")
	if err != nil || len(lists.Block) != 1 || lists.Block[0] != "tenant-blocked.acme.test" {
		t.Fatalf("SiteListsFor context account = (%+v, %v), want acme lists", lists, err)
	}
	// Cross-tenant mismatch fails closed with ErrNotFound.
	if _, err := store.SiteListsFor(acmeCtx, "globex", "atlas"); !errors.Is(err, ports.ErrNotFound) {
		t.Fatalf("SiteListsFor cross-tenant err = %v, want ports.ErrNotFound", err)
	}

	helperEval, err := sitepolicy.New(sitepolicy.Config{SiteLists: store})
	if err != nil {
		t.Fatalf("sitepolicy.New helper: %v", err)
	}

	// 2. RuleProvider.RulesFor fails closed on empty account (no context, empty req.AccountID).
	if _, err := helperEval.RuleProvider().RulesFor(ctx, ports.PolicyRequest{
		BotID: "atlas",
		Site:  "tenant-blocked.acme.test",
	}); !errors.Is(err, ports.ErrMissingAccount) {
		t.Fatalf("RuleProvider.RulesFor empty account err = %v, want ports.ErrMissingAccount", err)
	}

	// 3. RuleProvider.RulesFor resolves AccountID from ctx when req.AccountID is empty
	// so tenant-scoped Block and Ask lists are enforced through policy.Engine.
	polEngine := policyengine.New(
		policyengine.WithSiteBlocker(helperEval),
		policyengine.WithRuleProvider(helperEval.RuleProvider()),
	)
	blockDec, err := polEngine.Decide(acmeCtx, ports.PolicyRequest{
		BotID: "atlas",
		Mode:  ports.PolicyModeFull,
		Site:  "tenant-blocked.acme.test",
		Call:  ports.ToolCall{ID: "c1", Name: sitepolicy.ToolBrowserNavigate},
		Kind:  ports.ActionKindChange,
	})
	if err != nil || blockDec.Outcome != ports.PolicyOutcomeDeny {
		t.Fatalf("policy.Engine with context AccountID on blocked site = (%+v, %v), want deny", blockDec, err)
	}
	askDec, err := polEngine.Decide(acmeCtx, ports.PolicyRequest{
		BotID: "atlas",
		Mode:  ports.PolicyModeFull,
		Site:  "tenant-ask.acme.test",
		Call:  ports.ToolCall{ID: "c2", Name: sitepolicy.ToolBrowserNavigate},
		Kind:  ports.ActionKindChange,
	})
	if err != nil || askDec.Outcome != ports.PolicyOutcomeAsk {
		t.Fatalf("policy.Engine with context AccountID on ask site = (%+v, %v), want ask", askDec, err)
	}

	// 4. Evaluator.Evaluate and EnforceRedirect fail closed when AccountID is empty in both req and ctx.
	eval, err := sitepolicy.New(sitepolicy.Config{
		SiteLists: store,
		Policy:    polEngine,
	})
	if err != nil {
		t.Fatalf("sitepolicy.New: %v", err)
	}
	evalDec, evalErr := eval.Evaluate(ctx, sitepolicy.Request{
		BotID: "atlas",
		Mode:  ports.PolicyModeFull,
		URL:   "https://tenant-blocked.acme.test/",
	})
	if !errors.Is(evalErr, sitepolicy.ErrPolicyDenied) || !errors.Is(evalErr, ports.ErrMissingAccount) || evalDec.Allowed {
		t.Fatalf("Evaluate empty account = (%+v, %v), want ErrPolicyDenied + ErrMissingAccount", evalDec, evalErr)
	}

	redirSess := &fakeRedirectSession{id: "sess-empty-acct", kind: ports.BrowserBackendPlaywrightMCP}
	redirDec, redirErr := eval.EnforceRedirect(ctx, sitepolicy.Request{
		BotID: "atlas",
		Mode:  ports.PolicyModeFull,
		URL:   "https://crm.acme.test/",
	}, "https://tenant-blocked.acme.test/", redirSess)
	if !errors.Is(redirErr, sitepolicy.ErrPolicyDenied) || !errors.Is(redirErr, ports.ErrMissingAccount) || redirDec.Allowed || !redirSess.Closed() {
		t.Fatalf("EnforceRedirect empty account = (%+v, %v, closed=%v), want fail-closed + tab closed", redirDec, redirErr, redirSess.Closed())
	}

	// Context-only AccountID succeeds on allow-listed site and blocks tenant-blocked site.
	okDec, err := eval.Evaluate(acmeCtx, sitepolicy.Request{
		BotID: "atlas",
		Mode:  ports.PolicyModeAsk,
		URL:   "https://crm.acme.test/leads",
	})
	if err != nil || !okDec.Allowed {
		t.Fatalf("Evaluate with context AccountID on allow-listed site = (%+v, %v), want Allowed=true", okDec, err)
	}
	if _, err := eval.Evaluate(acmeCtx, sitepolicy.Request{
		BotID: "atlas",
		Mode:  ports.PolicyModeFull,
		URL:   "https://tenant-blocked.acme.test/",
	}); !errors.Is(err, ports.ErrSiteBlocked) {
		t.Fatalf("Evaluate with context AccountID on tenant-blocked site err = %v, want ErrSiteBlocked", err)
	}
}

// TestBugbotRound1_CompilePatternStripsPortOnSchemelessHostPort verifies Round 1 Finding 5:
// schemeless host:port and host:port/path patterns in OrgBlocklist, SiteLists.Block,
// SiteLists.Ask, and SiteLists.Allow strip :port so they match normalized hosts.
func TestBugbotRound1_CompilePatternStripsPortOnSchemelessHostPort(t *testing.T) {
	ctx := context.Background()

	// Unit checks on MatchPattern.
	for _, tc := range []struct {
		host    string
		pattern string
		want    bool
	}{
		{host: "blocked.acme.test", pattern: "blocked.acme.test:8443", want: true},
		{host: "sub.blocked.acme.test", pattern: "blocked.acme.test:8443/login", want: true},
		{host: "app.acme.test", pattern: "*.acme.test:8443", want: true},
		{host: "app.acme.test", pattern: "*.acme.test:8443/admin?x=1", want: true},
		{host: "::1", pattern: "[::1]:8080/health", want: true},
		{host: "fd00:ec2::254", pattern: "fd00:ec2::254", want: true},
		{host: "blocked.acme.test", pattern: "blocked.acme.test:notaport", want: false},
	} {
		if got := sitepolicy.MatchPattern(tc.host, tc.pattern, true); got != tc.want {
			t.Fatalf("MatchPattern(%q, %q) = %v, want %v", tc.host, tc.pattern, got, tc.want)
		}
	}

	store := sitepolicy.NewMemorySiteListStore()
	store.SetBotLists("acme", "atlas", sitepolicy.SiteLists{
		Block: []string{"port-bot-blocked.acme.test:8443", "port-bot-path.acme.test:9000/secret"},
		Ask:   []string{"port-ask.acme.test:8443/app"},
		Allow: []string{"*.port-allow.acme.test:8443/home"},
	})

	approvals := &spyApprovals{answer: ports.ApprovalAnswer{Kind: ports.ApprovalAllowOnce, Allowed: true}}
	helperEval, err := sitepolicy.New(sitepolicy.Config{
		SiteLists:    store,
		OrgBlocklist: []string{"port-org-blocked.acme.test:8443", "port-org-path.acme.test:9000/admin"},
	})
	if err != nil {
		t.Fatalf("sitepolicy.New helper: %v", err)
	}
	polEngine := policyengine.New(
		policyengine.WithSiteBlocker(helperEval),
		policyengine.WithRuleProvider(helperEval.RuleProvider()),
	)
	eval, err := sitepolicy.New(sitepolicy.Config{
		SiteLists:    store,
		OrgBlocklist: []string{"port-org-blocked.acme.test:8443", "port-org-path.acme.test:9000/admin"},
		Policy:       polEngine,
		Approvals:    approvals,
	})
	if err != nil {
		t.Fatalf("sitepolicy.New: %v", err)
	}

	// OrgBlocklist with host:port and host:port/path blocks normalized target hosts.
	for _, u := range []string{
		"https://port-org-blocked.acme.test/login",
		"https://sub.port-org-path.acme.test:443/other",
	} {
		if _, err := eval.Evaluate(ctx, sitepolicy.Request{
			AccountID: "acme",
			BotID:     "atlas",
			Mode:      ports.PolicyModeFull,
			URL:       u,
		}); !errors.Is(err, ports.ErrSiteBlocked) {
			t.Fatalf("OrgBlocklist host:port(%q) err = %v, want ErrSiteBlocked", u, err)
		}
	}

	// SiteLists.Block with host:port and host:port/path blocks normalized target hosts.
	for _, u := range []string{
		"https://port-bot-blocked.acme.test/",
		"https://port-bot-path.acme.test/",
	} {
		if _, err := eval.Evaluate(ctx, sitepolicy.Request{
			AccountID: "acme",
			BotID:     "atlas",
			Mode:      ports.PolicyModeFull,
			URL:       u,
		}); !errors.Is(err, ports.ErrSiteBlocked) {
			t.Fatalf("SiteLists.Block host:port(%q) err = %v, want ErrSiteBlocked", u, err)
		}
	}

	// SiteLists.Ask with host:port/path triggers approval card even in PolicyModeFull.
	askDec, err := eval.Evaluate(ctx, sitepolicy.Request{
		AccountID: "acme",
		BotID:     "atlas",
		Mode:      ports.PolicyModeFull,
		URL:       "https://port-ask.acme.test/other",
	})
	if err != nil || !askDec.Allowed || !askDec.ApprovalShown || askDec.ListMatch != sitepolicy.ListActionAsk {
		t.Fatalf("SiteLists.Ask host:port = (%+v, %v), want Allowed=true ApprovalShown=true ListMatch=ask", askDec, err)
	}

	// SiteLists.Allow with *.domain:port/path allows matching subdomain without prompt.
	allowDec, err := eval.Evaluate(ctx, sitepolicy.Request{
		AccountID: "acme",
		BotID:     "atlas",
		Mode:      ports.PolicyModeAsk,
		URL:       "https://app.port-allow.acme.test/dashboard",
	})
	if err != nil || !allowDec.Allowed || allowDec.ApprovalShown {
		t.Fatalf("SiteLists.Allow host:port = (%+v, %v), want Allowed=true ApprovalShown=false", allowDec, err)
	}
}

// TestBugbotRound1_PasswordFieldTypeTriggersCredentialChangeApproval verifies
// Round 1 Finding 6: OpType with FieldType == "password" (case-insensitive) or
// credential metadata ALWAYS sets Kind = credential_change and triggers the
// mandatory approval card on an allow-listed site even when FieldName is empty.
func TestBugbotRound1_PasswordFieldTypeTriggersCredentialChangeApproval(t *testing.T) {
	ctx := context.Background()

	store := sitepolicy.NewMemorySiteListStore()
	store.SetBotLists("acme", "atlas", sitepolicy.SiteLists{
		Allow: []string{"crm.acme.test"},
	})

	approvals := &spyApprovals{answer: ports.ApprovalAnswer{Kind: ports.ApprovalAllowOnce, Allowed: true}}
	helperEval, err := sitepolicy.New(sitepolicy.Config{SiteLists: store})
	if err != nil {
		t.Fatalf("sitepolicy.New helper: %v", err)
	}
	spyPol := &spyPolicy{
		inner: policyengine.New(
			policyengine.WithSiteBlocker(helperEval),
			policyengine.WithRuleProvider(helperEval.RuleProvider()),
		),
	}
	eval, err := sitepolicy.New(sitepolicy.Config{
		SiteLists: store,
		Policy:    spyPol,
		Approvals: approvals,
	})
	if err != nil {
		t.Fatalf("sitepolicy.New: %v", err)
	}

	cases := []struct {
		name      string
		mode      ports.PolicyMode
		fieldType string
		fieldName string
		meta      map[string]string
	}{
		{
			name:      "lowercase password FieldType with empty FieldName in ask mode",
			mode:      ports.PolicyModeAsk,
			fieldType: "password",
		},
		{
			name:      "uppercase PASSWORD FieldType with empty FieldName in full mode",
			mode:      ports.PolicyModeFull,
			fieldType: "PASSWORD",
		},
		{
			name: "metadata input_type=Password with empty FieldType and FieldName",
			mode: ports.PolicyModeFull,
			meta: map[string]string{"input_type": "Password"},
		},
	}

	for _, tc := range cases {
		beforeApprovals := approvals.Count()
		dec, err := eval.Evaluate(ctx, sitepolicy.Request{
			AccountID: "acme",
			BotID:     "atlas",
			RunID:     "run-f6",
			Mode:      tc.mode,
			Operation: sitepolicy.OpType,
			URL:       "https://crm.acme.test/settings",
			FieldType: tc.fieldType,
			FieldName: tc.fieldName,
			Metadata:  tc.meta,
		})
		if err != nil {
			t.Fatalf("%s: Evaluate err = %v", tc.name, err)
		}
		if !dec.Allowed || !dec.ApprovalShown || approvals.Count() != beforeApprovals+1 {
			t.Fatalf("%s: dec=%+v approvals=%d, want Allowed=true ApprovalShown=true", tc.name, dec, approvals.Count())
		}
		reqs := spyPol.Requests()
		lastReq := reqs[len(reqs)-1]
		if lastReq.Kind != ports.ActionKindCredentialChange {
			t.Fatalf("%s: PolicyRequest.Kind = %q, want %q", tc.name, lastReq.Kind, ports.ActionKindCredentialChange)
		}
		if lastReq.Metadata["field_type"] != "password" {
			t.Fatalf("%s: Metadata[field_type] = %q, want %q", tc.name, lastReq.Metadata["field_type"], "password")
		}
		if !strings.Contains(strings.ToLower(lastReq.Metadata["field_names"]), "password") {
			t.Fatalf("%s: Metadata[field_names] = %q, want to include password", tc.name, lastReq.Metadata["field_names"])
		}
	}

	// Denied approval on password input with empty FieldName must block typing.
	approvals.answer = ports.ApprovalAnswer{Kind: ports.ApprovalDeny, Allowed: false, Note: "user declined password entry"}
	denyDec, denyErr := eval.Evaluate(ctx, sitepolicy.Request{
		AccountID: "acme",
		BotID:     "atlas",
		RunID:     "run-f6-deny",
		Mode:      ports.PolicyModeFull,
		Operation: sitepolicy.OpType,
		URL:       "https://crm.acme.test/settings",
		FieldType: "password",
	})
	if !errors.Is(denyErr, sitepolicy.ErrApprovalDenied) || denyDec.Allowed || !denyDec.ApprovalShown {
		t.Fatalf("denied password typing = (%+v, %v), want ErrApprovalDenied + ApprovalShown=true", denyDec, denyErr)
	}

	// Non-credential text field ("shipping_address") must NOT falsely trigger credential_change.
	nonCredDec, err := eval.Evaluate(ctx, sitepolicy.Request{
		AccountID: "acme",
		BotID:     "atlas",
		RunID:     "run-f6-noncred",
		Mode:      ports.PolicyModeAsk,
		Operation: sitepolicy.OpType,
		URL:       "https://crm.acme.test/orders",
		FieldType: "text",
		FieldName: "shipping_address",
	})
	if err != nil || !nonCredDec.Allowed || nonCredDec.ApprovalShown {
		t.Fatalf("non-credential shipping_address = (%+v, %v), want Allowed=true ApprovalShown=false", nonCredDec, err)
	}
}

// TestBugbotRound2_IPv6CanonicalizationAndBracketedHostValidation verifies
// Round 2 Finding 1: expanded/zero-padded IPv6 and IPv4-mapped IPv6 hosts
// canonicalize identically to compilePattern so blocklists and SSRF/metadata
// checks cannot be bypassed, and malformed bracketed hosts (e.g. [example.com:443],
// [chase.com], [127.0.0.1]) fail closed everywhere.
func TestBugbotRound2_IPv6CanonicalizationAndBracketedHostValidation(t *testing.T) {
	ctx := context.Background()

	// 1. Direct NormalizeHost / SanitizeURL canonicalization checks.
	for _, tc := range []struct {
		raw      string
		wantHost string
		wantURL  string
	}{
		{raw: "https://[0:0:0:0:0:0:0:1]:8443/admin", wantHost: "::1", wantURL: "https://[::1]:8443/admin"},
		{raw: "https://[2001:0db8:0000::0001]/app", wantHost: "2001:db8::1", wantURL: "https://[2001:db8::1]/app"},
		{raw: "https://[::ffff:127.0.0.1]:8080/status", wantHost: "127.0.0.1", wantURL: "https://127.0.0.1:8080/status"},
		{raw: "https://[::ffff:7f00:0001]/status", wantHost: "127.0.0.1", wantURL: "https://127.0.0.1/status"},
		{raw: "https://[::ffff:169.254.169.254]/latest/meta-data/", wantHost: "169.254.169.254", wantURL: "https://169.254.169.254/latest/meta-data/"},
		{raw: "https://[0:0:0:0:0:ffff:a9fe:a9fe]/latest/meta-data/", wantHost: "169.254.169.254", wantURL: "https://169.254.169.254/latest/meta-data/"},
		{raw: "https://[fd00:0ec2:0000:0000:0000:0000:0000:0254]/latest/", wantHost: "fd00:ec2::254", wantURL: "https://[fd00:ec2::254]/latest/"},
		{raw: "[0:0:0:0:0:0:0:1]", wantHost: "::1", wantURL: "https://[::1]"},
		{raw: "::ffff:127.0.0.1", wantHost: "127.0.0.1", wantURL: "https://127.0.0.1"},
		// Malformed bracketed hosts must fail closed (empty host).
		{raw: "https://[example.com:443]/", wantHost: "", wantURL: ""},
		{raw: "https://[chase.com:443]/login", wantHost: "", wantURL: ""},
		{raw: "https://[chase.com]/login", wantHost: "", wantURL: ""},
		{raw: "https://[127.0.0.1]/", wantHost: "", wantURL: ""},
		{raw: "[example.com:443]/login", wantHost: "", wantURL: ""},
		{raw: "[127.0.0.1]", wantHost: "", wantURL: ""},
		{raw: "https://[2001::db8::1]/", wantHost: "", wantURL: ""},
	} {
		clean, host, _ := sitepolicy.SanitizeURL(tc.raw)
		if host != tc.wantHost || clean != tc.wantURL {
			t.Fatalf("SanitizeURL(%q) = (clean=%q, host=%q), want (clean=%q, host=%q)", tc.raw, clean, host, tc.wantURL, tc.wantHost)
		}
	}

	// 2. MatchPattern matches canonicalized IPv6 / IPv4-mapped IPv6 rules and rejects malformed bracketed patterns.
	for _, tc := range []struct {
		host    string
		pattern string
		want    bool
	}{
		{host: "0:0:0:0:0:0:0:1", pattern: "::1", want: true},
		{host: "::1", pattern: "[0:0:0:0:0:0:0:1]:8080", want: true},
		{host: "2001:0db8:0000::0001", pattern: "2001:db8::1", want: true},
		{host: "::ffff:127.0.0.1", pattern: "127.0.0.1", want: true},
		{host: "127.0.0.1", pattern: "[::ffff:7f00:1]:8080", want: true},
		{host: "example.com", pattern: "[example.com:443]", want: false},
		{host: "example.com", pattern: "https://[example.com:443]/", want: false},
	} {
		if got := sitepolicy.MatchPattern(tc.host, tc.pattern, true); got != tc.want {
			t.Fatalf("MatchPattern(%q, %q) = %v, want %v", tc.host, tc.pattern, got, tc.want)
		}
	}

	// 3. End-to-end Evaluator: OrgBlocklist, Bot Blocklist, built-in SSRF/metadata,
	//    IsBlocked, Navigate, and EnforceRedirect all block uncanonicalized IPv6 and
	//    malformed bracketed host:port variants.
	store := sitepolicy.NewMemorySiteListStore()
	store.SetBotLists("acme", "atlas", sitepolicy.SiteLists{
		Block: []string{"2001:db8::1", "127.0.0.1"},
		Allow: []string{"crm.acme.test", "2001:db8::2"},
	})

	helperEval, err := sitepolicy.New(sitepolicy.Config{
		SiteLists:    store,
		OrgBlocklist: []string{"::1"},
	})
	if err != nil {
		t.Fatalf("sitepolicy.New helper: %v", err)
	}
	polEngine := policyengine.New(
		policyengine.WithSiteBlocker(helperEval),
		policyengine.WithRuleProvider(helperEval.RuleProvider()),
	)
	eval, err := sitepolicy.New(sitepolicy.Config{
		SiteLists:    store,
		OrgBlocklist: []string{"::1"},
		Policy:       polEngine,
	})
	if err != nil {
		t.Fatalf("sitepolicy.New: %v", err)
	}

	mustBlockURLs := []string{
		// OrgBlocklist "::1" matched via expanded IPv6
		"https://[0:0:0:0:0:0:0:1]/secret",
		"https://[0000:0000:0000:0000:0000:0000:0000:0001]:8443/secret",
		// Bot blocklist "2001:db8::1" matched via expanded/zero-padded IPv6
		"https://[2001:0db8:0000::0001]/api",
		// Bot blocklist "127.0.0.1" matched via IPv4-mapped IPv6
		"http://[::ffff:127.0.0.1]:8080/admin",
		"http://[::ffff:7f00:0001]/admin",
		// Built-in cloud metadata / link-local / unspecified SSRF via expanded & IPv4-mapped IPv6
		"http://[::ffff:169.254.169.254]/latest/meta-data/",
		"http://[0:0:0:0:0:ffff:a9fe:a9fe]/latest/meta-data/",
		"http://[fd00:0ec2:0000:0000:0000:0000:0000:0254]/latest/meta-data/",
		"http://[::ffff:100.100.100.200]/latest/meta-data/",
		"http://[::ffff:192.0.0.192]/opc/v2/instance/",
		"http://[0:0:0:0:0:0:0:0]/",
		"http://[::ffff:0.0.0.0]/",
		"http://[fe80:0000:0000:0000::0001%25eth0]/",
		// Malformed bracketed hosts must fail closed
		"https://[example.com:443]/",
		"https://[chase.com:443]/accounts",
		"https://[chase.com]/accounts",
		"https://[crm.acme.test:443]/leads",
		"https://[127.0.0.1]/",
	}
	for _, target := range mustBlockURLs {
		sess := &fakeRedirectSession{id: "sess-r2-ipv6", kind: ports.BrowserBackendPlaywrightMCP}
		_, navErr := eval.Navigate(ctx, sess, sitepolicy.Request{
			AccountID:   "acme",
			BotID:       "atlas",
			RunID:       "run-r2-ipv6",
			Mode:        ports.PolicyModeFull,
			URL:         target,
			BackendKind: ports.BrowserBackendPlaywrightMCP,
		}, ports.BrowserNavigateOpts{})
		if !errors.Is(navErr, ports.ErrSiteBlocked) {
			t.Fatalf("Navigate(%q) err = %v, want ports.ErrSiteBlocked", target, navErr)
		}
		if sess.NavCount() != 0 {
			t.Fatalf("Navigate(%q) must not call sess.Navigate, got navCount=%d", target, sess.NavCount())
		}

		// Redirect onto the same target must close tab and return ErrSiteBlocked.
		redirSess := &fakeRedirectSession{id: "sess-r2-redir", kind: ports.BrowserBackendPlaywrightMCP}
		redirDec, redirErr := eval.EnforceRedirect(ctx, sitepolicy.Request{
			AccountID:   "acme",
			BotID:       "atlas",
			RunID:       "run-r2-redir",
			Mode:        ports.PolicyModeFull,
			URL:         "https://crm.acme.test/start",
			BackendKind: ports.BrowserBackendPlaywrightMCP,
		}, target, redirSess)
		if !errors.Is(redirErr, ports.ErrSiteBlocked) || !redirSess.Closed() || redirDec.Allowed {
			t.Fatalf("EnforceRedirect(%q) = (dec=%+v, err=%v, closed=%v), want ErrSiteBlocked + tab closed", target, redirDec, redirErr, redirSess.Closed())
		}
	}

	// Valid allow-listed expanded IPv6 navigates using compressed canonical IPv6 URL.
	okSess := &fakeRedirectSession{id: "sess-r2-ok-v6", kind: ports.BrowserBackendPlaywrightMCP}
	okRes, err := eval.Navigate(ctx, okSess, sitepolicy.Request{
		AccountID:   "acme",
		BotID:       "atlas",
		RunID:       "run-r2-ok-v6",
		Mode:        ports.PolicyModeAsk,
		URL:         "https://[2001:0db8:0000::0002]:8443/dashboard",
		BackendKind: ports.BrowserBackendPlaywrightMCP,
	}, ports.BrowserNavigateOpts{})
	if err != nil || !okRes.Decision.Allowed {
		t.Fatalf("allowed expanded IPv6 Navigate failed: res=%+v err=%v", okRes, err)
	}
	if okSess.LastNavURL() != "https://[2001:db8::2]:8443/dashboard" {
		t.Fatalf("Navigate canonical IPv6 URL = %q, want %q", okSess.LastNavURL(), "https://[2001:db8::2]:8443/dashboard")
	}
}

// TestBugbotRound2_SanitizeURLRedactsUnknownSchemeReturn verifies Round 2 Finding 2:
// unrecognized colon-prefixed schemes return "" for scheme (never leaking raw
// token/credential prefixes) while known restricted schemes still return their
// static scheme name with redacted cleanURL.
func TestBugbotRound2_SanitizeURLRedactsUnknownSchemeReturn(t *testing.T) {
	for _, tc := range []struct {
		raw   string
		token string
	}{
		{raw: "secretToken42:superPass99", token: "secrettoken42"},
		{raw: "api-key-alpha://payload", token: "api-key-alpha"},
		{raw: "BearerToken77:opaque/value", token: "bearertoken77"},
	} {
		clean, host, scheme := sitepolicy.SanitizeURL(tc.raw)
		if clean != "[redacted]" || host != "" || scheme != "" {
			t.Fatalf("SanitizeURL(%q) = (clean=%q, host=%q, scheme=%q), want (\"[redacted]\", \"\", \"\")", tc.raw, clean, host, scheme)
		}
		if strings.Contains(strings.ToLower(clean+host+scheme), tc.token) {
			t.Fatalf("SanitizeURL(%q) leaked %q across outputs (%q, %q, %q)", tc.raw, tc.token, clean, host, scheme)
		}
	}

	// Known restricted schemes still return their static scheme name with redacted URL.
	for _, tc := range []struct {
		raw        string
		wantClean  string
		wantScheme string
	}{
		{raw: "chrome://settings/passwords", wantClean: "chrome://[redacted]", wantScheme: "chrome"},
		{raw: "file:///etc/passwd", wantClean: "file://[redacted]", wantScheme: "file"},
		{raw: "javascript:alert(1)", wantClean: "javascript://[redacted]", wantScheme: "javascript"},
	} {
		clean, host, scheme := sitepolicy.SanitizeURL(tc.raw)
		if clean != tc.wantClean || host != "" || scheme != tc.wantScheme {
			t.Fatalf("SanitizeURL(%q) = (clean=%q, host=%q, scheme=%q), want (%q, \"\", %q)", tc.raw, clean, host, scheme, tc.wantClean, tc.wantScheme)
		}
	}
}
