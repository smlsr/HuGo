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
	"time"

	"github.com/hugo-ai/hugo/internal/browser/sitepolicy"
	"github.com/hugo-ai/hugo/internal/mcp/discovery"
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
}

func (f *fakeRedirectSession) ID() string                            { return f.id }
func (f *fakeRedirectSession) BackendKind() ports.BrowserBackendKind { return f.kind }
func (f *fakeRedirectSession) Navigate(_ context.Context, rawURL string, _ ports.BrowserNavigateOpts) (ports.BrowserPageInfo, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.navCount++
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

// TestAC5_CR009_IntegrationRouterForceBrowserAndDigitalOnly verifies CR-009 AC-CR009-1:
// Site policy consults `ports.IntegrationRouter` (`integration_domain_policies`) before
// browser navigation:
//   - `force_browser` (and `denied_connectors[]`) permits browser navigation even when a cloud-known MCP exists
//   - `digital_preferred` hints the approved digital MCP connector
//   - `digital_only` refuses browser automation with explicit reason
//   - `force_browser` never overrides the non-overridable sensitive-site blocklist
func TestAC5_CR009_IntegrationRouterForceBrowserAndDigitalOnly(t *testing.T) {
	ctx := context.Background()

	// Part A: Test with the real CAP-MCP-DISCOVERY Router (discovery.NewRouter).
	routerStore := discovery.NewMemoryRouterStore()
	// Seed a cloud-known / approved connector on legacy-portal.example.test,
	// linear.app, denied-conn.example.test, and strict-api.acme.test.
	now := time.Now().UTC()
	for _, conn := range []discovery.ApprovedConnector{
		{
			AccountID:   "acme",
			Domain:      "legacy-portal.example.test",
			ConnectorID: "legacy-mcp",
			EndpointURL: "https://mcp.legacy-portal.example.test/v1",
			Protocol:    prodcap.ProtocolCloudDirectory,
			TrustTier:   "verified_vendor",
			ApprovedBy:  "owner@acme.test",
			ApprovedAt:  now,
		},
		{
			AccountID:   "acme",
			Domain:      "linear.app",
			ConnectorID: "linear",
			EndpointURL: "https://mcp.linear.app/mcp",
			Protocol:    prodcap.ProtocolCloudDirectory,
			TrustTier:   "verified_first_party",
			ApprovedBy:  "owner@acme.test",
			ApprovedAt:  now,
		},
		{
			AccountID:   "acme",
			Domain:      "denied-conn.example.test",
			ConnectorID: "flaky-mcp",
			EndpointURL: "https://mcp.denied-conn.example.test/mcp",
			Protocol:    prodcap.ProtocolCloudDirectory,
			TrustTier:   "verified_vendor",
			ApprovedBy:  "owner@acme.test",
			ApprovedAt:  now,
		},
		{
			AccountID:   "acme",
			Domain:      "strict-api.acme.test",
			ConnectorID: "strict-mcp",
			EndpointURL: "https://mcp.strict-api.acme.test/mcp",
			Protocol:    prodcap.ProtocolCloudDirectory,
			TrustTier:   "verified_first_party",
			ApprovedBy:  "owner@acme.test",
			ApprovedAt:  now,
		},
	} {
		if err := routerStore.SaveApprovedConnector(ctx, conn); err != nil {
			t.Fatalf("SaveApprovedConnector(%s): %v", conn.Domain, err)
		}
	}

	for _, pol := range []discovery.DomainPolicyRecord{
		{
			AccountID: "acme",
			Domain:    "legacy-portal.example.test",
			Mode:      prodcap.RoutingModeForceBrowser,
			Reason:    "vendor MCP misses invoice export; use Browser MCP",
		},
		{
			AccountID: "acme",
			Domain:    "linear.app",
			Mode:      prodcap.RoutingModeDigitalPreferred,
		},
		{
			AccountID:        "acme",
			Domain:           "denied-conn.example.test",
			Mode:             prodcap.RoutingModeDigitalPreferred,
			DeniedConnectors: []string{"flaky-mcp"},
		},
		{
			AccountID: "acme",
			Domain:    "strict-api.acme.test",
			Mode:      prodcap.RoutingModeDigitalOnly,
			Reason:    "compliance mandates digital_only API access",
		},
		{
			AccountID: "acme",
			Domain:    "no-conn-digital-only.acme.test",
			Mode:      prodcap.RoutingModeDigitalOnly,
			Reason:    "browser automation forbidden on digital_only domain",
		},
		{
			AccountID: "acme",
			Domain:    "chase.com",
			Mode:      prodcap.RoutingModeForceBrowser,
			Reason:    "attempted override on banking site",
		},
	} {
		if err := routerStore.SetPolicy(pol); err != nil {
			t.Fatalf("SetPolicy(%s): %v", pol.Domain, err)
		}
	}

	intRouter := discovery.NewRouter(discovery.RouterConfig{
		Policies: routerStore,
		Approved: routerStore,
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

	// Part B: Verify compatibility with pkg/ports/prodcap/fake.MemoryIntegrationRouter.
	fakeRouter := prodcapfake.NewIntegrationRouter()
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
	if _, err := fakeEval.Evaluate(ctx, sitepolicy.Request{
		AccountID: "acme",
		BotID:     "atlas",
		URL:       "https://fake-digital-only.acme.test/",
	}); !errors.Is(err, sitepolicy.ErrDigitalOnly) {
		t.Fatalf("fake MemoryIntegrationRouter digital_only: got %v, want ErrDigitalOnly", err)
	}
}
