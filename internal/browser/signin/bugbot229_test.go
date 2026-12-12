package signin_test

import (
	"context"
	"crypto/hmac"
	"crypto/sha1"
	"crypto/sha256"
	"crypto/sha512"
	"encoding/base32"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"hash"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/hugo-ai/hugo/internal/agent/loop"
	"github.com/hugo-ai/hugo/internal/agent/park"
	botapp "github.com/hugo-ai/hugo/internal/bot/app"
	"github.com/hugo-ai/hugo/internal/browser/live"
	"github.com/hugo-ai/hugo/internal/browser/signin"
	"github.com/hugo-ai/hugo/internal/mfa"
	"github.com/hugo-ai/hugo/internal/policy/cel"
	policyengine "github.com/hugo-ai/hugo/internal/policy/engine"
	"github.com/hugo-ai/hugo/internal/policy/taint"
	"github.com/hugo-ai/hugo/internal/store/browserbackends"
	"github.com/hugo-ai/hugo/internal/store/computers"
	prodcapstore "github.com/hugo-ai/hugo/internal/store/prodcap"
	"github.com/hugo-ai/hugo/internal/vault"
	"github.com/hugo-ai/hugo/pkg/ports"
	"github.com/hugo-ai/hugo/pkg/ports/core/fakes"
	"github.com/hugo-ai/hugo/pkg/ports/prodcap"
)

// ---------------------------------------------------------------------------
// Focused test doubles for Round 1 Bugbot PR #229 coverage (Items 1..27)
// ---------------------------------------------------------------------------

type countingPolicy struct {
	inner    ports.Policy
	calls    atomic.Int32
	lastReq  ports.PolicyRequest
	mu       sync.Mutex
	outcome  ports.PolicyOutcome
	override bool
}

func (p *countingPolicy) Decide(ctx context.Context, req ports.PolicyRequest) (ports.PolicyDecision, error) {
	p.calls.Add(1)
	p.mu.Lock()
	p.lastReq = req
	ov := p.override
	out := p.outcome
	p.mu.Unlock()
	if ov {
		return ports.PolicyDecision{Outcome: out, RuleID: "test_override", Reason: "override"}, nil
	}
	return p.inner.Decide(ctx, req)
}

func (p *countingPolicy) LastRequest() ports.PolicyRequest {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.lastReq
}

type failingLiveViewStore struct {
	inner   signin.LiveViewStore
	failSet atomic.Bool
	setErr  error
}

func (f *failingLiveViewStore) SetLiveViewHandoff(ctx context.Context, reqID string, handoff ports.LiveViewHandoff) error {
	if f.failSet.Load() {
		if f.setErr != nil {
			return f.setErr
		}
		return errors.New("live view store write failed")
	}
	return f.inner.SetLiveViewHandoff(ctx, reqID, handoff)
}

func (f *failingLiveViewStore) GetLiveViewHandoff(ctx context.Context, reqID string, decryptURL bool) (ports.LiveViewHandoff, error) {
	return f.inner.GetLiveViewHandoff(ctx, reqID, decryptURL)
}

type toggleSignInStore struct {
	inner      signin.SignInStore
	failUpdate atomic.Bool
	updateErr  error
}

func (s *toggleSignInStore) Put(ctx context.Context, req computers.SignInRequest) error {
	return s.inner.Put(ctx, req)
}

func (s *toggleSignInStore) Get(ctx context.Context, id string) (computers.SignInRequest, error) {
	return s.inner.Get(ctx, id)
}

func (s *toggleSignInStore) UpdateStatus(ctx context.Context, id, status string) error {
	if s.failUpdate.Load() {
		if s.updateErr != nil {
			return s.updateErr
		}
		return errors.New("store update failed")
	}
	return s.inner.UpdateStatus(ctx, id, status)
}

func (s *toggleSignInStore) List(ctx context.Context, opts ports.ListOpts) (ports.Page[computers.SignInRequest], error) {
	return s.inner.List(ctx, opts)
}

type failingParkResumer struct {
	mu      sync.Mutex
	failErr error
	calls   int
	lastReq park.ResumeRequest
}

func (r *failingParkResumer) Resume(_ context.Context, req park.ResumeRequest) (*park.Result, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.calls++
	r.lastReq = req
	if r.failErr != nil {
		return nil, r.failErr
	}
	return &park.Result{RunID: req.RunID, Status: loop.StatusDone}, nil
}

// customTabsSession embeds *fixtureSession and allows fine-grained control over
// tabs, LiveView minting, and mid-call TOCTOU URL mutation during testing.
type customTabsSession struct {
	*fixtureSession
	ctMu         sync.Mutex
	kind         ports.BrowserBackendKind
	tabs         []ports.BrowserTab
	tabsErr      error
	liveViewInfo ports.LiveViewHandoff
	liveViewErr  error
	liveViewCnt  atomic.Int32
	onTabsCall   func(callNum int, s *customTabsSession)
	tabsCalls    int
}

func newCustomTabsSession(id string, kind ports.BrowserBackendKind, tabs []ports.BrowserTab, lv ports.LiveViewHandoff) *customTabsSession {
	startURL := ""
	for _, tab := range tabs {
		if tab.Active {
			startURL = tab.URL
			break
		}
	}
	return &customTabsSession{
		fixtureSession: newFixtureSession(id, startURL),
		kind:           kind,
		tabs:           tabs,
		liveViewInfo:   lv,
	}
}

func (s *customTabsSession) BackendKind() ports.BrowserBackendKind {
	if s.kind != "" {
		return s.kind
	}
	return ports.BrowserBackendBoxChromeDP
}

func (s *customTabsSession) Tabs(_ context.Context) ([]ports.BrowserTab, error) {
	s.ctMu.Lock()
	s.tabsCalls++
	n := s.tabsCalls
	cb := s.onTabsCall
	s.ctMu.Unlock()
	if cb != nil {
		cb(n, s)
	}
	s.ctMu.Lock()
	defer s.ctMu.Unlock()
	if s.tabsErr != nil {
		return nil, s.tabsErr
	}
	out := make([]ports.BrowserTab, len(s.tabs))
	copy(out, s.tabs)
	return out, nil
}

func (s *customTabsSession) LiveView(_ context.Context) (ports.LiveViewHandoff, error) {
	s.liveViewCnt.Add(1)
	s.ctMu.Lock()
	defer s.ctMu.Unlock()
	return s.liveViewInfo, s.liveViewErr
}

func (s *customTabsSession) SetTabs(tabs []ports.BrowserTab) {
	s.ctMu.Lock()
	defer s.ctMu.Unlock()
	s.tabs = tabs
}

func (s *customTabsSession) SetLiveView(lv ports.LiveViewHandoff) {
	s.ctMu.Lock()
	defer s.ctMu.Unlock()
	s.liveViewInfo = lv
}

func openSignInTestSQLite(t *testing.T) (*computers.Store, *browserbackends.Store, browserbackends.EnvelopeCipher) {
	t.Helper()
	_, db := openMigratedBotSQLite(t)
	kek := make([]byte, 32)
	for i := range kek {
		kek[i] = byte(0x42 + i)
	}
	kms, err := browserbackends.NewStaticKMSWrapper(kek)
	if err != nil {
		t.Fatalf("NewStaticKMSWrapper: %v", err)
	}
	cipher, err := browserbackends.NewEnvelopeCipher(kms)
	if err != nil {
		t.Fatalf("NewEnvelopeCipher: %v", err)
	}
	compStore, err := computers.OpenSQLDB(db, computers.DialectSQLite)
	if err != nil {
		t.Fatalf("computers.OpenSQLDB: %v", err)
	}
	brwStore, err := browserbackends.OpenSQLDB(db, browserbackends.DialectSQLite, browserbackends.WithCipher(cipher))
	if err != nil {
		t.Fatalf("browserbackends.OpenSQLDB: %v", err)
	}
	return compStore, brwStore, cipher
}

func newTestTakeover(t *testing.T, computerID, botID string) *live.TakeoverController {
	t.Helper()
	tk, err := live.NewTakeoverController(live.TakeoverConfig{
		ComputerID: computerID,
		BotID:      botID,
	})
	if err != nil {
		t.Fatalf("NewTakeoverController: %v", err)
	}
	return tk
}

func openTestVaultService(t *testing.T, clk *fakes.FakeClock) *vault.Service {
	t.Helper()
	logger, _ := newCaptureLogger()
	pol := newGrantedPolicyEngine(t)
	return newTestVaultService(t, pol, nil, vault.NewScrubber(), clk, logger,
		struct{ id, acct, name string }{"bot-atlas", "acct-acme", "atlas"},
	)
}

func createGrantedVaultCred(
	t *testing.T,
	ctx context.Context,
	svc *vault.Service,
	name string,
	kind ports.CredentialKind,
	sitePatterns []string,
	allowedTools []string,
	payload map[string]string,
) ports.CredentialMeta {
	t.Helper()
	meta, err := svc.Create(ctx, ports.CredentialCreateRequest{
		Scope:        ports.CredentialScopeAccount,
		Name:         name,
		Kind:         kind,
		SitePatterns: sitePatterns,
		AllowedTools: allowedTools,
		CreatedBy:    "01J0USER000000000000000001",
		Payload:      payload,
	})
	if err != nil {
		t.Fatalf("vault.Create(%s): %v", name, err)
	}
	if err := svc.SetBotGrants(ctx, meta.ID, []string{"bot-atlas"}, "01J0USER000000000000000001"); err != nil {
		t.Fatalf("vault.SetBotGrants(%s): %v", name, err)
	}
	return meta
}

func computeExpectedRFC6238(t *testing.T, secretB32, algo string, digits, period int, at time.Time) string {
	t.Helper()
	key, err := base32.StdEncoding.WithPadding(base32.NoPadding).DecodeString(strings.ToUpper(strings.TrimSpace(secretB32)))
	if err != nil {
		t.Fatalf("base32 decode: %v", err)
	}
	var hFn func() hash.Hash
	switch strings.ToUpper(algo) {
	case "SHA1", "":
		hFn = sha1.New
	case "SHA256":
		hFn = sha256.New
	case "SHA512":
		hFn = sha512.New
	default:
		t.Fatalf("unsupported algo %s", algo)
	}
	counter := uint64(at.UTC().Unix() / int64(period))
	var buf [8]byte
	binary.BigEndian.PutUint64(buf[:], counter)
	mac := hmac.New(hFn, key)
	mac.Write(buf[:])
	sum := mac.Sum(nil)
	offset := sum[len(sum)-1] & 0x0f
	code := (uint32(sum[offset]&0x7f) << 24) |
		(uint32(sum[offset+1]) << 16) |
		(uint32(sum[offset+2]) << 8) |
		uint32(sum[offset+3])
	mod := uint32(1)
	for i := 0; i < digits; i++ {
		mod *= 10
	}
	return fmt.Sprintf("%0*d", digits, code%mod)
}

func newOpenTestMFABroker(t *testing.T, clk *fakes.FakeClock, vaultSvc ports.CredentialVault) (*mfa.Broker, *prodcapstore.Store) {
	t.Helper()
	ctx := context.Background()
	pcStore, err := prodcapstore.Open(ctx, prodcapstore.DialectSQLite, ":memory:", prodcapstore.WithClock(clk))
	if err != nil {
		t.Fatalf("prodcapstore.Open: %v", err)
	}
	t.Cleanup(func() { _ = pcStore.Close() })
	pcSQL, err := pcStore.DB().DB()
	if err != nil {
		t.Fatalf("pcStore.DB().DB(): %v", err)
	}
	if err := prodcapstore.MigrateSQLite(ctx, pcSQL); err != nil {
		t.Fatalf("prodcapstore.MigrateSQLite: %v", err)
	}
	opts := []mfa.BrokerOption{
		mfa.WithPolicyRepo(pcStore.MFASitePolicies()),
		mfa.WithPolicy(newGrantedPolicyEngine(t)),
		mfa.WithAuditSink(mfa.NewMemoryAuditSink()),
		mfa.WithScrubber(vault.NewScrubber()),
		mfa.WithClock(clk),
	}
	if vaultSvc != nil {
		opts = append(opts, mfa.WithVault(vaultSvc))
	}
	return mfa.NewBroker(opts...), pcStore
}

// ---------------------------------------------------------------------------
// Item 1: Sensitive-site blocklist checked on site, siteOrigin, liveURL, CurrentURL
// ---------------------------------------------------------------------------

func TestBRWSignin_Bugbot229_1_SensitiveSiteBlocklist(t *testing.T) {
	ctx := ports.WithAccount(context.Background(), "acct-acme")
	clk := fakes.NewFakeClock(time.Date(2026, 12, 12, 20, 0, 0, 0, time.UTC))
	aud := signin.NewMemoryAuditRecorder()

	compStore, brwStore, cipher := openSignInTestSQLite(t)
	mgr := signin.NewManager(signin.ManagerConfig{
		Policy:        policyengine.New(),
		Audit:         aud,
		Store:         compStore.SignInRequests(),
		LiveViewStore: brwStore.SignInLiveViews(),
		Cipher:        cipher,
		Resumer:       newFakeParkResumer(),
		Scrubber:      vault.NewScrubber(),
		Clock:         clk,
	})

	t.Run("deny_sensitive_site_param_does_not_mint_live_view", func(t *testing.T) {
		sess := newCustomTabsSession(
			"sess-bb-1",
			ports.BrowserBackendBrowserbaseMCP,
			[]ports.BrowserTab{{ID: "t1", URL: "https://app.acme.localtest.me/home", Active: true}},
			ports.LiveViewHandoff{
				URL:         "https://live.browserbase.localtest.me/view/tok_should_never_mint_1234",
				BackendKind: ports.BrowserBackendBrowserbaseMCP,
			},
		)
		_, err := mgr.RequestSignIn(ctx, signin.RequestSignInInput{
			Target: signin.Target{
				AccountID:  "acct-acme",
				BotID:      "bot-atlas",
				RunID:      "run-s1",
				Session:    sess,
				CurrentURL: "https://app.acme.localtest.me/home",
				Mode:       ports.PolicyModeFull,
			},
			Site: "chase.com",
		})
		if !errors.Is(err, signin.ErrSiteBlocked) {
			t.Fatalf("expected ErrSiteBlocked for site=chase.com, got %v", err)
		}
		if sess.liveViewCnt.Load() != 0 {
			t.Fatalf("expected 0 LiveView calls on sensitive site, got %d", sess.liveViewCnt.Load())
		}
		recs := aud.Entries()
		if len(recs) == 0 || recs[len(recs)-1].Outcome != string(ports.PolicyOutcomeDeny) || recs[len(recs)-1].RuleID != "hard_block:sensitive_site" {
			t.Fatalf("expected deny audit row with hard_block:sensitive_site, got %+v", recs)
		}
	})

	t.Run("deny_sensitive_live_active_tab", func(t *testing.T) {
		sess := newCustomTabsSession(
			"sess-bb-2",
			ports.BrowserBackendBoxChromeDP,
			[]ports.BrowserTab{{ID: "t1", URL: "https://chase.com/login", Active: true}},
			ports.LiveViewHandoff{},
		)
		_, err := mgr.RequestSignIn(ctx, signin.RequestSignInInput{
			Target: signin.Target{
				AccountID:  "acct-acme",
				BotID:      "bot-atlas",
				RunID:      "run-s2",
				Session:    sess,
				CurrentURL: "https://app.acme.localtest.me/home",
				Mode:       ports.PolicyModeFull,
			},
			Site: "app.acme.localtest.me",
		})
		if !errors.Is(err, signin.ErrSiteBlocked) {
			t.Fatalf("expected ErrSiteBlocked when active tab is chase.com, got %v", err)
		}
	})

	t.Run("deny_sensitive_scheme_chrome", func(t *testing.T) {
		_, err := mgr.RequestSignIn(ctx, signin.RequestSignInInput{
			Target: signin.Target{
				AccountID: "acct-acme",
				BotID:     "bot-atlas",
				RunID:     "run-s3",
				Mode:      ports.PolicyModeFull,
			},
			Site: "chrome://settings",
		})
		if !errors.Is(err, signin.ErrSiteBlocked) {
			t.Fatalf("expected ErrSiteBlocked for chrome://settings, got %v", err)
		}
	})

	t.Run("allow_benign_site", func(t *testing.T) {
		sess := newCustomTabsSession(
			"sess-ok-1",
			ports.BrowserBackendBoxChromeDP,
			[]ports.BrowserTab{{ID: "t1", URL: "https://app.acme.localtest.me/login", Active: true}},
			ports.LiveViewHandoff{},
		)
		res, err := mgr.RequestSignIn(ctx, signin.RequestSignInInput{
			Target: signin.Target{
				AccountID:  "acct-acme",
				BotID:      "bot-atlas",
				RunID:      "run-ok-1",
				Session:    sess,
				CurrentURL: "https://app.acme.localtest.me/login",
				Mode:       ports.PolicyModeFull,
			},
			Site: "app.acme.localtest.me",
		})
		if err != nil {
			t.Fatalf("expected benign site allowed, got %v", err)
		}
		if res.Request.Site != "app.acme.localtest.me" {
			t.Fatalf("unexpected site %q", res.Request.Site)
		}
	})
}

// ---------------------------------------------------------------------------
// Item 2: normalizeSiteAndOrigin does not cross-borrow another host's origin
// ---------------------------------------------------------------------------

func TestBRWSignin_Bugbot229_2_NormalizeSiteAndOriginNoCrossHostBorrow(t *testing.T) {
	ctx := ports.WithAccount(context.Background(), "acct-acme")
	mgr := signin.NewManager(signin.ManagerConfig{
		Policy:  policyengine.New(),
		Audit:   signin.NewMemoryAuditRecorder(),
		Resumer: newFakeParkResumer(),
	})

	// Active tab is on a different host with a custom port; must NOT be borrowed.
	otherSess := newCustomTabsSession(
		"sess-other",
		ports.BrowserBackendBoxChromeDP,
		[]ports.BrowserTab{{ID: "t1", URL: "https://other.acme.localtest.me:8443/dash", Active: true}},
		ports.LiveViewHandoff{},
	)
	res, err := mgr.RequestSignIn(ctx, signin.RequestSignInInput{
		Target: signin.Target{
			AccountID: "acct-acme",
			BotID:     "bot-atlas",
			RunID:     "run-n1",
			Session:   otherSess,
			Mode:      ports.PolicyModeFull,
		},
		Site: "target.acme.localtest.me",
	})
	if err != nil {
		t.Fatalf("RequestSignIn: %v", err)
	}
	if res.Request.SiteOrigin != "https://target.acme.localtest.me" {
		t.Fatalf("expected SiteOrigin https://target.acme.localtest.me, got %q", res.Request.SiteOrigin)
	}

	// Active tab on matching host with custom port IS borrowed.
	sameSess := newCustomTabsSession(
		"sess-same",
		ports.BrowserBackendBoxChromeDP,
		[]ports.BrowserTab{{ID: "t1", URL: "https://target.acme.localtest.me:8443/login", Active: true}},
		ports.LiveViewHandoff{},
	)
	res2, err := mgr.RequestSignIn(ctx, signin.RequestSignInInput{
		Target: signin.Target{
			AccountID: "acct-acme",
			BotID:     "bot-atlas",
			RunID:     "run-n2",
			Session:   sameSess,
			Mode:      ports.PolicyModeFull,
		},
		Site: "target.acme.localtest.me",
	})
	if err != nil {
		t.Fatalf("RequestSignIn same host: %v", err)
	}
	if res2.Request.SiteOrigin != "https://target.acme.localtest.me:8443" {
		t.Fatalf("expected matched active origin with port, got %q", res2.Request.SiteOrigin)
	}

	// Inactive-tab-only session cannot supply site via P1 fallback.
	inactiveSess := newCustomTabsSession(
		"sess-inactive",
		ports.BrowserBackendBoxChromeDP,
		[]ports.BrowserTab{{ID: "t1", URL: "https://stale.acme.localtest.me/login", Active: false}},
		ports.LiveViewHandoff{},
	)
	_, err = mgr.RequestSignIn(ctx, signin.RequestSignInInput{
		Target: signin.Target{
			AccountID:  "acct-acme",
			BotID:      "bot-atlas",
			RunID:      "run-n3",
			Session:    inactiveSess,
			CurrentURL: "https://stale.acme.localtest.me/login",
			Mode:       ports.PolicyModeFull,
		},
		Site: "",
	})
	if !errors.Is(err, ports.ErrInvalidInput) {
		t.Fatalf("expected ErrInvalidInput when site empty and no active tab, got %v", err)
	}
}

// ---------------------------------------------------------------------------
// Item 3: Empty bot_id rejected before policy when store is configured
// ---------------------------------------------------------------------------

func TestBRWSignin_Bugbot229_3_EmptyBotIDRejectedWithStore(t *testing.T) {
	ctx := ports.WithAccount(context.Background(), "acct-acme")
	compStore, _, _ := openSignInTestSQLite(t)
	pol := &countingPolicy{inner: policyengine.New()}

	mgr := signin.NewManager(signin.ManagerConfig{
		Policy:  pol,
		Audit:   signin.NewMemoryAuditRecorder(),
		Store:   compStore.SignInRequests(),
		Resumer: newFakeParkResumer(),
	})

	_, err := mgr.RequestSignIn(ctx, signin.RequestSignInInput{
		Target: signin.Target{
			AccountID: "acct-acme",
			BotID:     "",
			RunID:     "run-nobot",
			Mode:      ports.PolicyModeFull,
		},
		Site: "app.acme.localtest.me",
	})
	if !errors.Is(err, ports.ErrInvalidInput) {
		t.Fatalf("expected ErrInvalidInput on empty bot_id with store, got %v", err)
	}
	if pol.calls.Load() != 0 {
		t.Fatalf("expected 0 policy calls before bot_id rejection, got %d", pol.calls.Load())
	}
	page, listErr := compStore.SignInRequests().List(ctx, ports.ListOpts{Limit: 10})
	if listErr != nil || len(page.Items) != 0 {
		t.Fatalf("expected 0 persisted sign_in_requests, got %d (err=%v)", len(page.Items), listErr)
	}
}

// ---------------------------------------------------------------------------
// Item 4: Partial persistence failure cancels orphan row in store
// ---------------------------------------------------------------------------

func TestBRWSignin_Bugbot229_4_PartialPersistenceCleanupCancelsOrphan(t *testing.T) {
	ctx := ports.WithAccount(context.Background(), "acct-acme")
	compStore, brwStore, cipher := openSignInTestSQLite(t)

	lvFail := &failingLiveViewStore{inner: brwStore.SignInLiveViews()}
	lvFail.failSet.Store(true)

	mgr := signin.NewManager(signin.ManagerConfig{
		Policy:        policyengine.New(),
		Audit:         signin.NewMemoryAuditRecorder(),
		Store:         compStore.SignInRequests(),
		LiveViewStore: lvFail,
		Cipher:        cipher,
		Resumer:       newFakeParkResumer(),
		Scrubber:      vault.NewScrubber(),
	})

	sess := newCustomTabsSession(
		"sess-orphan",
		ports.BrowserBackendBrowserbaseMCP,
		[]ports.BrowserTab{{ID: "t1", URL: "https://app.acme.localtest.me/login", Active: true}},
		ports.LiveViewHandoff{
			URL:             "https://live.browserbase.localtest.me/view/tok_orphan_cleanup_1234",
			BackendKind:     ports.BrowserBackendBrowserbaseMCP,
			RemoteSessionID: "bb_sess_1",
			RemoteContextID: "bb_ctx_1",
		},
	)

	_, err := mgr.RequestSignIn(ctx, signin.RequestSignInInput{
		Target: signin.Target{
			AccountID: "acct-acme",
			BotID:     "bot-atlas",
			RunID:     "run-orphan",
			Session:   sess,
			Mode:      ports.PolicyModeFull,
		},
		Site: "app.acme.localtest.me",
	})
	if err == nil {
		t.Fatalf("expected RequestSignIn to fail when SetLiveViewHandoff fails")
	}

	page, listErr := compStore.SignInRequests().List(ctx, ports.ListOpts{Limit: 10})
	if listErr != nil {
		t.Fatalf("store.List: %v", listErr)
	}
	for _, row := range page.Items {
		if row.Status != signin.StatusCancelled {
			t.Fatalf("expected orphan row %s to be marked %q, got %q", row.ID, signin.StatusCancelled, row.Status)
		}
	}
}

// ---------------------------------------------------------------------------
// Item 5: Store rehydration across restart + List merge + nil-session box conflict
// ---------------------------------------------------------------------------

func TestBRWSignin_Bugbot229_5_RehydrateStoreAcrossRestartAndListMerge(t *testing.T) {
	ctx := ports.WithAccount(context.Background(), "acct-acme")
	clk := fakes.NewFakeClock(time.Date(2026, 12, 12, 20, 0, 0, 0, time.UTC))
	compStore, brwStore, cipher := openSignInTestSQLite(t)

	mgr1 := signin.NewManager(signin.ManagerConfig{
		Policy:        policyengine.New(),
		Audit:         signin.NewMemoryAuditRecorder(),
		Store:         compStore.SignInRequests(),
		LiveViewStore: brwStore.SignInLiveViews(),
		Cipher:        cipher,
		Resumer:       newFakeParkResumer(),
		Scrubber:      vault.NewScrubber(),
		Clock:         clk,
		DefaultTTL:    10 * time.Minute,
	})

	req1, err := mgr1.RequestSignIn(ctx, signin.RequestSignInInput{
		Target: signin.Target{
			AccountID: "acct-acme",
			BotID:     "bot-atlas",
			RunID:     "run-rehydrate-1",
			Mode:      ports.PolicyModeFull,
		},
		Site: "crm.acme.localtest.me",
	})
	if err != nil {
		t.Fatalf("mgr1 RequestSignIn: %v", err)
	}

	// Simulate process restart: fresh Manager pointing at the same SQLite stores.
	resumer2 := newFakeParkResumer()
	mgr2 := signin.NewManager(signin.ManagerConfig{
		Policy:        policyengine.New(),
		Audit:         signin.NewMemoryAuditRecorder(),
		Store:         compStore.SignInRequests(),
		LiveViewStore: brwStore.SignInLiveViews(),
		Cipher:        cipher,
		Resumer:       resumer2,
		Scrubber:      vault.NewScrubber(),
		Clock:         clk,
		DefaultTTL:    10 * time.Minute,
	})

	// List merges persisted store rows with non-zero ExpiresAt.
	listed, err := mgr2.List(ctx, "bot-atlas")
	if err != nil {
		t.Fatalf("mgr2.List: %v", err)
	}
	if len(listed) != 1 || listed[0].ID != req1.Request.ID {
		t.Fatalf("expected 1 merged persisted request %s, got %+v", req1.Request.ID, listed)
	}
	if listed[0].ExpiresAt.IsZero() {
		t.Fatalf("expected non-zero ExpiresAt on rehydrated SignInRequest")
	}

	// TakeOver on rehydrated box_screencast record with nil session & no boxURL fails closed with ErrConflict.
	_, err = mgr2.TakeOver(ctx, signin.TakeOverInput{
		RequestID: req1.Request.ID,
		Actor:     "user:owner",
		Origin:    "user",
	})
	if !errors.Is(err, ports.ErrConflict) {
		t.Fatalf("expected ErrConflict on rehydrated box_screencast TakeOver without session/boxURL, got %v", err)
	}

	// Finish rehydrates from store, transitions to finished in SQLite, and succeeds.
	fin, err := mgr2.Finish(ctx, signin.FinishInput{
		RequestID:  req1.Request.ID,
		AnsweredBy: "user:owner",
		Origin:     "user",
	})
	if err != nil {
		t.Fatalf("mgr2 Finish rehydrated record: %v", err)
	}
	if fin.Request.Status != signin.StatusFinished {
		t.Fatalf("expected status finished, got %q", fin.Request.Status)
	}
	stored, err := compStore.SignInRequests().Get(ctx, req1.Request.ID)
	if err != nil || stored.Status != signin.StatusFinished {
		t.Fatalf("expected SQLite row finished, got status=%q err=%v", stored.Status, err)
	}
}

// ---------------------------------------------------------------------------
// Item 6: Create idempotency matches open-only + same RunID and is race-safe
// ---------------------------------------------------------------------------

func TestBRWSignin_Bugbot229_6_CreateIdempotencyOpenOnlyAndRaceSafe(t *testing.T) {
	ctx := ports.WithAccount(context.Background(), "acct-acme")
	compStore, _, _ := openSignInTestSQLite(t)
	mgr := signin.NewManager(signin.ManagerConfig{
		Policy:  policyengine.New(),
		Audit:   signin.NewMemoryAuditRecorder(),
		Store:   compStore.SignInRequests(),
		Resumer: newFakeParkResumer(),
	})

	r1, err := mgr.RequestSignIn(ctx, signin.RequestSignInInput{
		Target:         signin.Target{AccountID: "acct-acme", BotID: "bot-atlas", RunID: "run-idem-1", Mode: ports.PolicyModeFull},
		Site:           "app.acme.localtest.me",
		IdempotencyKey: "key-1",
	})
	if err != nil {
		t.Fatalf("r1: %v", err)
	}

	// Same key + same RunID while open -> replays same ID.
	r1Replay, err := mgr.RequestSignIn(ctx, signin.RequestSignInInput{
		Target:         signin.Target{AccountID: "acct-acme", BotID: "bot-atlas", RunID: "run-idem-1", Mode: ports.PolicyModeFull},
		Site:           "app.acme.localtest.me",
		IdempotencyKey: "key-1",
	})
	if err != nil || r1Replay.Request.ID != r1.Request.ID {
		t.Fatalf("expected replay of %s, got %s err=%v", r1.Request.ID, r1Replay.Request.ID, err)
	}

	// Same key + different RunID -> MUST NOT collide with run-idem-1.
	rOtherRun, err := mgr.RequestSignIn(ctx, signin.RequestSignInInput{
		Target:         signin.Target{AccountID: "acct-acme", BotID: "bot-atlas", RunID: "run-idem-2", Mode: ports.PolicyModeFull},
		Site:           "app.acme.localtest.me",
		IdempotencyKey: "key-1",
	})
	if err != nil || rOtherRun.Request.ID == r1.Request.ID {
		t.Fatalf("expected distinct request for different run_id, got %s vs %s err=%v", rOtherRun.Request.ID, r1.Request.ID, err)
	}

	// Finish r1, then reuse key-1 on run-idem-1 -> MUST create a new open request, not replay finished row!
	if _, err := mgr.Finish(ctx, signin.FinishInput{RequestID: r1.Request.ID, AnsweredBy: "user:owner", Origin: "user"}); err != nil {
		t.Fatalf("Finish r1: %v", err)
	}
	rFresh, err := mgr.RequestSignIn(ctx, signin.RequestSignInInput{
		Target:         signin.Target{AccountID: "acct-acme", BotID: "bot-atlas", RunID: "run-idem-1", Mode: ports.PolicyModeFull},
		Site:           "app.acme.localtest.me",
		IdempotencyKey: "key-1",
	})
	if err != nil || rFresh.Request.ID == r1.Request.ID || rFresh.Request.Status != signin.StatusOpen {
		t.Fatalf("expected fresh open request after terminal r1, got id=%s status=%s err=%v", rFresh.Request.ID, rFresh.Request.Status, err)
	}

	// Concurrent race with identical IdempotencyKey + RunID -> single winning ID.
	const n = 8
	ids := make([]string, n)
	var wg sync.WaitGroup
	start := make(chan struct{})
	for i := 0; i < n; i++ {
		i := i
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-start
			out, reqErr := mgr.RequestSignIn(ctx, signin.RequestSignInInput{
				Target:         signin.Target{AccountID: "acct-acme", BotID: "bot-atlas", RunID: "run-race-idem", Mode: ports.PolicyModeFull},
				Site:           "app.acme.localtest.me",
				IdempotencyKey: "race-key",
			})
			if reqErr != nil {
				t.Errorf("goroutine %d error: %v", i, reqErr)
				return
			}
			ids[i] = out.Request.ID
		}()
	}
	close(start)
	wg.Wait()
	for i := 1; i < n; i++ {
		if ids[i] != ids[0] || ids[0] == "" {
			t.Fatalf("expected all concurrent idempotent creates to return %q, got %v", ids[0], ids)
		}
	}
}

// ---------------------------------------------------------------------------
// Item 7: resolve strict 7-step commit order + fail-fast nil Resumer
// ---------------------------------------------------------------------------

func TestBRWSignin_Bugbot229_7_ResolveStrictCommitOrderAndFailFastResumer(t *testing.T) {
	ctx := ports.WithAccount(context.Background(), "acct-acme")

	t.Run("nil_resumer_with_run_id_fails_fast_before_audit_or_cleanup", func(t *testing.T) {
		aud := signin.NewMemoryAuditRecorder()
		tk := newTestTakeover(t, "box-1", "bot-atlas")
		mgr := signin.NewManager(signin.ManagerConfig{
			Policy:   policyengine.New(),
			Audit:    aud,
			Takeover: tk,
			Resumer:  nil, // intentionally nil
		})
		sess := newFixtureSession("sess-nilres", "https://app.acme.localtest.me/login")
		reqOut, err := mgr.RequestSignIn(ctx, signin.RequestSignInInput{
			Target: signin.Target{
				AccountID: "acct-acme", BotID: "bot-atlas", RunID: "run-nilres",
				ComputerID: "box-1", Session: sess, Mode: ports.PolicyModeFull,
			},
			Site: "app.acme.localtest.me",
		})
		if err != nil {
			t.Fatalf("RequestSignIn: %v", err)
		}
		if _, err := mgr.TakeOver(ctx, signin.TakeOverInput{RequestID: reqOut.Request.ID, Actor: "user:owner", Origin: "user"}); err != nil {
			t.Fatalf("TakeOver: %v", err)
		}
		beforeAud := len(aud.Entries())
		_, err = mgr.Finish(ctx, signin.FinishInput{RequestID: reqOut.Request.ID, AnsweredBy: "user:owner", Origin: "user"})
		if !errors.Is(err, ports.ErrProviderUnavailable) {
			t.Fatalf("expected ErrProviderUnavailable on nil Resumer with RunID, got %v", err)
		}
		if len(aud.Entries()) != beforeAud {
			t.Fatalf("expected 0 audit rows written when failing fast before step 2")
		}
		got, _ := mgr.Get(ctx, reqOut.Request.ID)
		if got.Status != signin.StatusTakenOver {
			t.Fatalf("expected status to remain taken_over, got %q", got.Status)
		}
	})

	t.Run("store_update_failure_rolls_back_only_inflight_and_preserves_lease", func(t *testing.T) {
		compStore, _, _ := openSignInTestSQLite(t)
		togStore := &toggleSignInStore{inner: compStore.SignInRequests()}
		tk := newTestTakeover(t, "box-2", "bot-atlas")
		mgr := signin.NewManager(signin.ManagerConfig{
			Policy:   policyengine.New(),
			Audit:    signin.NewMemoryAuditRecorder(),
			Store:    togStore,
			Takeover: tk,
			Resumer:  newFakeParkResumer(),
		})
		sess := newFixtureSession("sess-stfail", "https://app.acme.localtest.me/login")
		reqOut, err := mgr.RequestSignIn(ctx, signin.RequestSignInInput{
			Target: signin.Target{
				AccountID: "acct-acme", BotID: "bot-atlas", RunID: "run-stfail",
				ComputerID: "box-2", Session: sess, Mode: ports.PolicyModeFull,
			},
			Site: "app.acme.localtest.me",
		})
		if err != nil {
			t.Fatalf("RequestSignIn: %v", err)
		}
		if _, err := mgr.TakeOver(ctx, signin.TakeOverInput{RequestID: reqOut.Request.ID, Actor: "user:owner", Origin: "user"}); err != nil {
			t.Fatalf("TakeOver: %v", err)
		}

		// Fail step 4 (store.UpdateStatus); lease MUST still be held and status still taken_over.
		togStore.failUpdate.Store(true)
		if _, err := mgr.Finish(ctx, signin.FinishInput{RequestID: reqOut.Request.ID, AnsweredBy: "user:owner", Origin: "user"}); err == nil {
			t.Fatalf("expected store failure error")
		}
		got, _ := mgr.Get(ctx, reqOut.Request.ID)
		if got.Status != signin.StatusTakenOver {
			t.Fatalf("expected status to stay taken_over after step 4 failure, got %q", got.Status)
		}
		if _, held, _ := tk.ActiveLease(ctx); !held {
			t.Fatalf("expected takeover lease STILL held when step 4 fails before commit")
		}

		// Once store recovers, retry succeeds and hands back lease!
		togStore.failUpdate.Store(false)
		fin, err := mgr.Finish(ctx, signin.FinishInput{RequestID: reqOut.Request.ID, AnsweredBy: "user:owner", Origin: "user"})
		if err != nil || fin.Request.Status != signin.StatusFinished {
			t.Fatalf("expected retry Finish to succeed, got status=%s err=%v", fin.Request.Status, err)
		}
		if _, held, _ := tk.ActiveLease(ctx); held {
			t.Fatalf("expected takeover lease released after step 5 commit")
		}
	})

	t.Run("resume_failure_after_commit_does_not_rollback_memory_or_cancel_guard", func(t *testing.T) {
		compStore, _, _ := openSignInTestSQLite(t)
		resumer := &failingParkResumer{failErr: errors.New("resume bus offline")}
		mgr := signin.NewManager(signin.ManagerConfig{
			Policy:  policyengine.New(),
			Audit:   signin.NewMemoryAuditRecorder(),
			Store:   compStore.SignInRequests(),
			Resumer: resumer,
		})
		reqOut, err := mgr.RequestSignIn(ctx, signin.RequestSignInInput{
			Target: signin.Target{
				AccountID: "acct-acme", BotID: "bot-atlas", RunID: "run-resfail",
				Mode: ports.PolicyModeFull,
			},
			Site: "app.acme.localtest.me",
		})
		if err != nil {
			t.Fatalf("RequestSignIn: %v", err)
		}
		_, cancelErr := mgr.Cancel(ctx, signin.CancelInput{
			RequestID:  reqOut.Request.ID,
			AnsweredBy: "user:owner",
			Origin:     "user",
		})
		if cancelErr == nil {
			t.Fatalf("expected resume error returned")
		}
		// Memory and store MUST stay consistent as cancelled (NEVER rolled back!).
		got, _ := mgr.Get(ctx, reqOut.Request.ID)
		if got.Status != signin.StatusCancelled {
			t.Fatalf("expected memory status cancelled after step 7 resume failure, got %q", got.Status)
		}
		stored, _ := compStore.SignInRequests().Get(ctx, reqOut.Request.ID)
		if stored.Status != signin.StatusCancelled {
			t.Fatalf("expected store status cancelled, got %q", stored.Status)
		}
		// Cancel guard MUST still suppress retries for the same run+site.
		retryRes, retryErr := mgr.RequestSignIn(ctx, signin.RequestSignInInput{
			Target: signin.Target{
				AccountID: "acct-acme", BotID: "bot-atlas", RunID: "run-resfail",
				Mode: ports.PolicyModeFull,
			},
			Site: "app.acme.localtest.me",
		})
		if retryErr != nil || !retryRes.RetrySuppressed {
			t.Fatalf("expected RetrySuppressed=true preserved after step 7 failure, got %+v err=%v", retryRes, retryErr)
		}
	})
}

// ---------------------------------------------------------------------------
// Item 8: Live View scrub -> defaults -> validate order + refresh error propagation
// ---------------------------------------------------------------------------

func TestBRWSignin_Bugbot229_8_LiveViewScrubDefaultsValidateOrderAndRefreshError(t *testing.T) {
	ctx := ports.WithAccount(context.Background(), "acct-acme")
	clk := fakes.NewFakeClock(time.Date(2026, 12, 12, 20, 0, 0, 0, time.UTC))
	compStore, brwStore, cipher := openSignInTestSQLite(t)
	lvWrapper := &failingLiveViewStore{inner: brwStore.SignInLiveViews()}
	scrubber := vault.NewScrubber()

	mgr := signin.NewManager(signin.ManagerConfig{
		Policy:        policyengine.New(),
		Audit:         signin.NewMemoryAuditRecorder(),
		Store:         compStore.SignInRequests(),
		LiveViewStore: lvWrapper,
		Cipher:        cipher,
		Resumer:       newFakeParkResumer(),
		Scrubber:      scrubber,
		Clock:         clk,
	})

	// Empty BackendKind in LiveViewHandoff -> defaults applied BEFORE validation so valid handoff succeeds!
	sessValid := newCustomTabsSession(
		"sess-lv-valid",
		ports.BrowserBackendBrowserbaseMCP,
		[]ports.BrowserTab{{ID: "t1", URL: "https://app.acme.localtest.me/login", Active: true}},
		ports.LiveViewHandoff{
			URL:       "https://live.browserbase.localtest.me/v/tok_valid_order_1234",
			ExpiresAt: clk.Now().Add(30 * time.Second),
		},
	)
	res, err := mgr.RequestSignIn(ctx, signin.RequestSignInInput{
		Target: signin.Target{
			AccountID: "acct-acme", BotID: "bot-atlas", RunID: "run-lv-ok",
			Session: sessValid, Mode: ports.PolicyModeFull,
		},
		Site: "app.acme.localtest.me",
	})
	if err != nil {
		t.Fatalf("expected valid LiveView with defaulted Mode/BackendKind to succeed, got %v", err)
	}

	// On refresh during TakeOver, SetLiveViewHandoff error MUST be returned (not ignored!).
	clk.Advance(2 * time.Minute) // force expired Live View refresh
	sessValid.SetLiveView(ports.LiveViewHandoff{
		URL:       "https://live.browserbase.localtest.me/v/tok_refreshed_987654",
		ExpiresAt: clk.Now().Add(5 * time.Minute),
	})
	lvWrapper.failSet.Store(true)
	_, err = mgr.TakeOver(ctx, signin.TakeOverInput{
		RequestID: res.Request.ID,
		Actor:     "user:owner",
		Origin:    "user",
	})
	if err == nil {
		t.Fatalf("expected TakeOver refresh to return SetLiveViewHandoff error")
	}
	lvWrapper.failSet.Store(false)

	// Invalid HTTP Live View URL containing a secret token -> validation error MUST scrub the token!
	const badToken = "tok_invalid_secret_55555"
	sessBad := newCustomTabsSession(
		"sess-lv-bad",
		ports.BrowserBackendBrowserbaseMCP,
		[]ports.BrowserTab{{ID: "t1", URL: "https://app.acme.localtest.me/login", Active: true}},
		ports.LiveViewHandoff{
			URL: "http://live.browserbase.localtest.me/v/" + badToken,
		},
	)
	_, badErr := mgr.RequestSignIn(ctx, signin.RequestSignInInput{
		Target: signin.Target{
			AccountID: "acct-acme", BotID: "bot-atlas", RunID: "run-lv-bad",
			Session: sessBad, Mode: ports.PolicyModeFull,
		},
		Site: "app.acme.localtest.me",
	})
	if badErr == nil {
		t.Fatalf("expected validation error for insecure http:// Live View URL")
	}
	if strings.Contains(badErr.Error(), badToken) {
		t.Fatalf("CRITICAL: Live View token leaked into scrubbed validation error: %v", badErr)
	}
}

// ---------------------------------------------------------------------------
// Item 9: Provider cipher checked BEFORE minting & empty URL rejected before persist
// ---------------------------------------------------------------------------

func TestBRWSignin_Bugbot229_9_ProviderCipherCheckedBeforeMintAndEmptyURLRejected(t *testing.T) {
	ctx := ports.WithAccount(context.Background(), "acct-acme")

	t.Run("missing_cipher_fails_before_calling_Session_LiveView", func(t *testing.T) {
		mgr := signin.NewManager(signin.ManagerConfig{
			Policy:   policyengine.New(),
			Audit:    signin.NewMemoryAuditRecorder(),
			Resumer:  newFakeParkResumer(),
			Scrubber: vault.NewScrubber(),
			// Cipher and LiveViewStore both nil
		})
		sess := newCustomTabsSession(
			"sess-nocipher",
			ports.BrowserBackendBrowserbaseMCP,
			[]ports.BrowserTab{{ID: "t1", URL: "https://app.acme.localtest.me/login", Active: true}},
			ports.LiveViewHandoff{
				URL: "https://live.browserbase.localtest.me/v/should_never_be_called",
			},
		)
		_, err := mgr.RequestSignIn(ctx, signin.RequestSignInInput{
			Target: signin.Target{
				AccountID: "acct-acme", BotID: "bot-atlas", RunID: "run-nc",
				Session: sess, Mode: ports.PolicyModeFull,
			},
			Site: "app.acme.localtest.me",
		})
		if !errors.Is(err, signin.ErrLiveViewEncryptionRequired) {
			t.Fatalf("expected ErrLiveViewEncryptionRequired, got %v", err)
		}
		if sess.liveViewCnt.Load() != 0 {
			t.Fatalf("expected 0 calls to Session.LiveView when cipher missing, got %d", sess.liveViewCnt.Load())
		}
	})

	t.Run("provider_mode_without_url_rejected_before_persisting", func(t *testing.T) {
		compStore, brwStore, cipher := openSignInTestSQLite(t)
		mgr := signin.NewManager(signin.ManagerConfig{
			Policy:        policyengine.New(),
			Audit:         signin.NewMemoryAuditRecorder(),
			Store:         compStore.SignInRequests(),
			LiveViewStore: brwStore.SignInLiveViews(),
			Cipher:        cipher,
			Resumer:       newFakeParkResumer(),
		})
		sess := newCustomTabsSession(
			"sess-nourl",
			ports.BrowserBackendBrowserbaseMCP,
			[]ports.BrowserTab{{ID: "t1", URL: "https://app.acme.localtest.me/login", Active: true}},
			ports.LiveViewHandoff{URL: ""}, // empty!
		)
		_, err := mgr.RequestSignIn(ctx, signin.RequestSignInInput{
			Target: signin.Target{
				AccountID: "acct-acme", BotID: "bot-atlas", RunID: "run-nourl",
				Session: sess, Mode: ports.PolicyModeFull,
			},
			Site: "app.acme.localtest.me",
		})
		if !errors.Is(err, ports.ErrInvalidInput) {
			t.Fatalf("expected ErrInvalidInput on provider_live_view without URL, got %v", err)
		}
		page, _ := compStore.SignInRequests().List(ctx, ports.ListOpts{Limit: 10})
		if len(page.Items) != 0 {
			t.Fatalf("expected 0 persisted rows when provider URL is missing, got %d", len(page.Items))
		}
	})
}

// ---------------------------------------------------------------------------
// Item 10: registerLiveViewSecrets scrubs individual query values and fragment
// ---------------------------------------------------------------------------

func TestBRWSignin_Bugbot229_10_RegisterLiveViewSecretsQueryAndFragment(t *testing.T) {
	ctx := ports.WithAccount(context.Background(), "acct-acme")
	compStore, brwStore, cipher := openSignInTestSQLite(t)
	scrubber := vault.NewScrubber()

	mgr := signin.NewManager(signin.ManagerConfig{
		Policy:        policyengine.New(),
		Audit:         signin.NewMemoryAuditRecorder(),
		Store:         compStore.SignInRequests(),
		LiveViewStore: brwStore.SignInLiveViews(),
		Cipher:        cipher,
		Resumer:       newFakeParkResumer(),
		Scrubber:      scrubber,
	})

	const qTok = "QueryTokenSecret99911"
	const fragTok = "FragmentSecret88822"
	sess := newCustomTabsSession(
		"sess-qfrag",
		ports.BrowserBackendBrowserbaseMCP,
		[]ports.BrowserTab{{ID: "t1", URL: "https://app.acme.localtest.me/login", Active: true}},
		ports.LiveViewHandoff{
			URL:       "https://live.browserbase.localtest.me/v/view1?a=1&token=" + qTok + "#" + fragTok,
			ExpiresAt: time.Now().UTC().Add(10 * time.Minute),
		},
	)
	if _, err := mgr.RequestSignIn(ctx, signin.RequestSignInInput{
		Target: signin.Target{
			AccountID: "acct-acme", BotID: "bot-atlas", RunID: "run-qf",
			Session: sess, Mode: ports.PolicyModeFull,
		},
		Site: "app.acme.localtest.me",
	}); err != nil {
		t.Fatalf("RequestSignIn: %v", err)
	}

	if scrubbed := scrubber.ScrubString("upstream echoed " + qTok + " alone"); strings.Contains(scrubbed, qTok) {
		t.Fatalf("expected individual query value %q scrubbed, got %q", qTok, scrubbed)
	}
	if scrubbed := scrubber.ScrubString("fragment leaked " + fragTok); strings.Contains(scrubbed, fragTok) {
		t.Fatalf("expected fragment %q scrubbed, got %q", fragTok, scrubbed)
	}
}

// ---------------------------------------------------------------------------
// Item 11 (P3): scrubError preserves underlying error sentinels via Unwrap()
// ---------------------------------------------------------------------------

func TestBRWSignin_Bugbot229_11_ScrubErrorPreservesSentinels(t *testing.T) {
	ctx := ports.WithAccount(context.Background(), "acct-acme")
	compStore, brwStore, cipher := openSignInTestSQLite(t)
	scrubber := vault.NewScrubber()

	const tok = "SuperSecretTok77777"
	lvErr := &failingLiveViewStore{
		inner:  brwStore.SignInLiveViews(),
		setErr: fmt.Errorf("%w: token %s rejected", ports.ErrConflict, tok),
	}
	lvErr.failSet.Store(true)

	mgr := signin.NewManager(signin.ManagerConfig{
		Policy:        policyengine.New(),
		Audit:         signin.NewMemoryAuditRecorder(),
		Store:         compStore.SignInRequests(),
		LiveViewStore: lvErr,
		Cipher:        cipher,
		Resumer:       newFakeParkResumer(),
		Scrubber:      scrubber,
	})

	sess := newCustomTabsSession(
		"sess-p3",
		ports.BrowserBackendBrowserbaseMCP,
		[]ports.BrowserTab{{ID: "t1", URL: "https://app.acme.localtest.me/login", Active: true}},
		ports.LiveViewHandoff{
			URL:       "https://live.browserbase.localtest.me/v/" + tok,
			ExpiresAt: time.Now().UTC().Add(10 * time.Minute),
		},
	)
	_, err := mgr.RequestSignIn(ctx, signin.RequestSignInInput{
		Target: signin.Target{
			AccountID: "acct-acme", BotID: "bot-atlas", RunID: "run-p3",
			Session: sess, Mode: ports.PolicyModeFull,
		},
		Site: "app.acme.localtest.me",
	})
	if !errors.Is(err, ports.ErrConflict) {
		t.Fatalf("expected scrubbed error to preserve ports.ErrConflict via Unwrap(), got %v", err)
	}
	if strings.Contains(err.Error(), tok) {
		t.Fatalf("expected scrubbed error message to hide %q, got %q", tok, err.Error())
	}
}

// ---------------------------------------------------------------------------
// Item 12 (P4): Unset PolicyMode defaults to Ask; Target.Gated satisfies Ask
// ---------------------------------------------------------------------------

func TestBRWSignin_Bugbot229_12_UnsetPolicyModeDefaultsToAskAndTargetGated(t *testing.T) {
	ctx := ports.WithAccount(context.Background(), "acct-acme")
	pol := &countingPolicy{inner: policyengine.New()}
	mgr := signin.NewManager(signin.ManagerConfig{
		Policy:  pol,
		Audit:   signin.NewMemoryAuditRecorder(),
		Resumer: newFakeParkResumer(),
	})

	// Unset Mode MUST default to PolicyModeAsk (never Full).
	pol.override = true
	pol.outcome = ports.PolicyOutcomeAsk
	_, err := mgr.RequestSignIn(ctx, signin.RequestSignInInput{
		Target: signin.Target{
			AccountID: "acct-acme", BotID: "bot-atlas", RunID: "run-p4-1",
			Mode: "", Gated: false,
		},
		Site: "app.acme.localtest.me",
	})
	if !errors.Is(err, signin.ErrApprovalRequired) {
		t.Fatalf("expected ErrApprovalRequired when Mode unset and Gated=false, got %v", err)
	}
	if pol.LastRequest().Mode != ports.PolicyModeAsk {
		t.Fatalf("expected default mode %q, got %q", ports.PolicyModeAsk, pol.LastRequest().Mode)
	}

	// Via RegisterTools with tc.Decision.Outcome == PolicyOutcomeAsk -> Target.Gated=true satisfies Ask.
	reg := loop.NewToolRegistry()
	signin.RegisterTools(reg, mgr, nil, func(_ context.Context, tc loop.ToolContext) (signin.Target, error) {
		return signin.Target{AccountID: tc.AccountID, BotID: tc.BotID, RunID: tc.RunID}, nil
	})
	_, dispatchErr := reg.Dispatch(ctx, loop.ToolContext{
		AccountID: "acct-acme",
		BotID:     "bot-atlas",
		RunID:     "run-p4-2",
		Origin:    "user",
		Decision:  ports.PolicyDecision{Outcome: ports.PolicyOutcomeAsk},
		Call: ports.ToolCall{
			ID:        "c-p4-2",
			Name:      signin.ToolRequestSignIn,
			Arguments: json.RawMessage(`{"site":"app.acme.localtest.me"}`),
		},
	})
	if _, isWait := park.AsWaitUser(dispatchErr); !isWait {
		t.Fatalf("expected park.WaitUserError when loop gated Ask decision, got %v", dispatchErr)
	}

	// PolicyOutcomeDeny ALWAYS denies even when Target.Gated=true.
	pol.override = true
	pol.outcome = ports.PolicyOutcomeDeny
	_, denyErr := mgr.RequestSignIn(ctx, signin.RequestSignInInput{
		Target: signin.Target{
			AccountID: "acct-acme", BotID: "bot-atlas", RunID: "run-p4-3",
			Mode: "", Gated: true,
		},
		Site: "app.acme.localtest.me",
	})
	if !errors.Is(denyErr, signin.ErrPolicyDenied) {
		t.Fatalf("expected ErrPolicyDenied even with Gated=true, got %v", denyErr)
	}
}

// ---------------------------------------------------------------------------
// Item 13: wire.go resolves env:KMS_KEY_TOKENS (no ephemeral random KEK)
// ---------------------------------------------------------------------------

func TestBRWSignin_Bugbot229_13_WireConfiguredKMSKeyFailClosedWhenMissing(t *testing.T) {
	ctx := ports.WithAccount(context.Background(), "acct-acme")

	t.Run("missing_kms_key_fails_closed_without_ephemeral_key", func(t *testing.T) {
		logger, logBuf := newCaptureLogger()
		cfg := botapp.Config{
			DataDir:          t.TempDir(),
			Logger:           logger,
			Secrets:          fakes.NewMemorySecrets(), // no env:KMS_KEY_TOKENS
			DisableTelemetry: true,
		}

		a, err := botapp.New(ctx, cfg)
		if err != nil {
			t.Fatalf("botapp.New: %v", err)
		}
		defer func() { _ = a.Close(ctx) }()

		if err := signin.Wire(a); err != nil {
			t.Fatalf("signin.Wire: %v", err)
		}
		if !strings.Contains(logBuf.String(), "kms_unavailable") {
			t.Fatalf("expected kms_unavailable warning log, got %s", logBuf.String())
		}
		signin.SetBotDeps(a, signin.BotDeps{
			Policy:  policyengine.New(),
			Audit:   signin.NewMemoryAuditRecorder(),
			Resumer: newFakeParkResumer(),
		})
		rt := signin.FromApp(a)
		sess := newCustomTabsSession(
			"sess-nokms",
			ports.BrowserBackendBrowserbaseMCP,
			[]ports.BrowserTab{{ID: "t1", URL: "https://app.acme.localtest.me/login", Active: true}},
			ports.LiveViewHandoff{URL: "https://live.browserbase.localtest.me/v/tok_12345678"},
		)
		_, err = rt.Manager.RequestSignIn(ctx, signin.RequestSignInInput{
			Target: signin.Target{
				AccountID: "acct-acme", BotID: "bot-atlas", RunID: "run-nokms",
				Session: sess, Mode: ports.PolicyModeFull,
			},
			Site: "app.acme.localtest.me",
		})
		if !errors.Is(err, signin.ErrLiveViewEncryptionRequired) {
			t.Fatalf("expected ErrLiveViewEncryptionRequired when KMS_KEY_TOKENS unset, got %v", err)
		}
	})

	t.Run("configured_kms_key_decrypts_across_app_restart", func(t *testing.T) {
		dataDir := t.TempDir()
		kekHex := hex.EncodeToString([]byte("0123456789abcdef0123456789abcdef"))
		secrets := fakes.NewMemorySecrets()
		if err := secrets.Put(ctx, browserbackends.DefaultKMSKeySecretRef, kekHex); err != nil {
			t.Fatalf("secrets.Put: %v", err)
		}

		// App 1 encrypts and persists Live View URL.
		cfg1 := botapp.Config{
			DataDir:          dataDir,
			Secrets:          secrets,
			DisableTelemetry: true,
		}
		a1, err := botapp.New(ctx, cfg1)
		if err != nil {
			t.Fatalf("botapp.New a1: %v", err)
		}
		if err := signin.Wire(a1); err != nil {
			t.Fatalf("Wire a1: %v", err)
		}
		signin.SetBotDeps(a1, signin.BotDeps{
			Policy:  policyengine.New(),
			Audit:   signin.NewMemoryAuditRecorder(),
			Resumer: newFakeParkResumer(),
		})
		const lvURL = "https://live.browserbase.localtest.me/v/tok_persisted_987654"
		sess := newCustomTabsSession(
			"sess-kms-1",
			ports.BrowserBackendBrowserbaseMCP,
			[]ports.BrowserTab{{ID: "t1", URL: "https://app.acme.localtest.me/login", Active: true}},
			ports.LiveViewHandoff{
				URL:       lvURL,
				ExpiresAt: time.Now().UTC().Add(15 * time.Minute),
			},
		)
		reqRes, err := signin.FromApp(a1).Manager.RequestSignIn(ctx, signin.RequestSignInInput{
			Target: signin.Target{
				AccountID: "acct-acme", BotID: "bot-atlas", RunID: "run-kms-1",
				Session: sess, Mode: ports.PolicyModeFull,
			},
			Site: "app.acme.localtest.me",
		})
		if err != nil {
			t.Fatalf("RequestSignIn a1: %v", err)
		}
		_ = a1.Close(ctx)

		// App 2 opens same SQLite with same KMS_KEY_TOKENS and decrypts Live View URL on TakeOver!
		cfg2 := botapp.Config{
			DataDir:          dataDir,
			Secrets:          secrets,
			DisableTelemetry: true,
		}
		a2, err := botapp.New(ctx, cfg2)
		if err != nil {
			t.Fatalf("botapp.New a2: %v", err)
		}
		defer func() { _ = a2.Close(ctx) }()
		if err := signin.Wire(a2); err != nil {
			t.Fatalf("Wire a2: %v", err)
		}
		signin.SetBotDeps(a2, signin.BotDeps{
			Policy:  policyengine.New(),
			Audit:   signin.NewMemoryAuditRecorder(),
			Resumer: newFakeParkResumer(),
		})
		toRes, err := signin.FromApp(a2).Manager.TakeOver(ctx, signin.TakeOverInput{
			RequestID: reqRes.Request.ID,
			Actor:     "user:owner",
			Origin:    "user",
		})
		if err != nil {
			t.Fatalf("TakeOver across restart: %v", err)
		}
		if toRes.LiveView == nil || toRes.LiveView.URL != lvURL {
			t.Fatalf("expected decrypted LiveView URL %q after restart, got %+v", lvURL, toRes.LiveView)
		}
	})
}

// ---------------------------------------------------------------------------
// Item 14: wire.go returns wrapped error when store open fails
// ---------------------------------------------------------------------------

func TestBRWSignin_Bugbot229_14_WireReturnsStoreOpenErrors(t *testing.T) {
	ctx := context.Background()
	cfg := botapp.Config{
		DataDir:          t.TempDir(),
		DisableTelemetry: true,
	}
	a, err := botapp.New(ctx, cfg)
	if err != nil {
		t.Fatalf("botapp.New: %v", err)
	}
	defer func() { _ = a.Close(ctx) }()

	// Close the underlying SQLite handle before Wire so browserbackends.OpenSQLDB fails.
	if err := a.Store.DB().Close(); err != nil {
		t.Fatalf("close db: %v", err)
	}
	if err := signin.Wire(a); err == nil {
		t.Fatalf("expected signin.Wire to return wrapped store open error when DB is closed")
	}
	if signin.FromApp(a) != nil {
		t.Fatalf("expected no partial Runtime registered when Wire fails")
	}
}

// ---------------------------------------------------------------------------
// Item 15: SetBotDeps re-binds live Manager and SecretTyper after Wire
// ---------------------------------------------------------------------------

func TestBRWSignin_Bugbot229_15_SetBotDepsRebindsLiveRuntime(t *testing.T) {
	ctx := ports.WithAccount(context.Background(), "acct-acme")
	cfg := botapp.Config{
		DataDir:          t.TempDir(),
		DisableTelemetry: true,
	}
	a, err := botapp.New(ctx, cfg)
	if err != nil {
		t.Fatalf("botapp.New: %v", err)
	}
	defer func() { _ = a.Close(ctx) }()

	// Wire BEFORE SetBotDeps -> initially deny-all.
	if err := signin.Wire(a); err != nil {
		t.Fatalf("Wire: %v", err)
	}
	rt := signin.FromApp(a)
	sess := newFixtureSession("sess-rebind", "https://crm.acme.localtest.me/login")
	_, err = rt.Typer.TypeSecret(ctx, signin.Target{
		AccountID: "acct-acme", BotID: "bot-atlas", RunID: "run-rb",
		Session: sess, Mode: ports.PolicyModeFull,
	}, signin.TypeSecretRequest{Ref: "e1", Secret: "my_pass"})
	if !errors.Is(err, signin.ErrPolicyDenied) {
		t.Fatalf("expected ErrPolicyDenied before SetBotDeps, got %v", err)
	}

	// Re-bind dependencies LIVE after Wire without calling Wire again!
	kc := fakes.NewMemorySecrets()
	_ = kc.Put(ctx, "keychain:my_pass", "LiveBoundSecret#1")
	signin.SetBotDeps(a, signin.BotDeps{
		Policy:   newGrantedPolicyEngine(t),
		Audit:    signin.NewMemoryAuditRecorder(),
		Resumer:  newFakeParkResumer(),
		Keychain: kc,
	})
	if err := rt.Typer.BindKeychainOrigin("acct-acme", "my_pass", signin.KeychainOriginBinding{
		SitePatterns: []string{"https://crm.acme.localtest.me"},
	}); err != nil {
		t.Fatalf("BindKeychainOrigin: %v", err)
	}

	// Existing rt.Manager and rt.Typer immediately observe the re-bound deps!
	if _, err := rt.Typer.TypeSecret(ctx, signin.Target{
		AccountID: "acct-acme", BotID: "bot-atlas", RunID: "run-rb",
		Session: sess, Mode: ports.PolicyModeFull,
	}, signin.TypeSecretRequest{Ref: "e1", Secret: "my_pass"}); err != nil {
		t.Fatalf("expected TypeSecret to succeed after live SetBotDeps re-bind, got %v", err)
	}
	if _, err := rt.Manager.RequestSignIn(ctx, signin.RequestSignInInput{
		Target: signin.Target{
			AccountID: "acct-acme", BotID: "bot-atlas", RunID: "run-rb",
			Session: sess, Mode: ports.PolicyModeFull,
		},
		Site: "crm.acme.localtest.me",
	}); err != nil {
		t.Fatalf("expected RequestSignIn to succeed after live SetBotDeps re-bind, got %v", err)
	}
}

// ---------------------------------------------------------------------------
// Item 16: BotDeps struct & daemon a.Secrets is NEVER wired as Keychain
// ---------------------------------------------------------------------------

func TestBRWSignin_Bugbot229_16_SetBotDepsStructAndNoDaemonSecretsAsKeychain(t *testing.T) {
	ctx := ports.WithAccount(context.Background(), "acct-acme")
	daemonSecrets := fakes.NewMemorySecrets()
	_ = daemonSecrets.Put(ctx, "keychain:daemon_only_token", "DaemonSecretShouldNotLeak")

	cfg := botapp.Config{
		DataDir:          t.TempDir(),
		Secrets:          daemonSecrets,
		DisableTelemetry: true,
	}
	a, err := botapp.New(ctx, cfg)
	if err != nil {
		t.Fatalf("botapp.New: %v", err)
	}
	defer func() { _ = a.Close(ctx) }()

	if err := signin.Wire(a); err != nil {
		t.Fatalf("Wire: %v", err)
	}
	clk := fakes.NewFakeClock(time.Date(2026, 12, 12, 20, 0, 0, 0, time.UTC))
	vaultSvc := openTestVaultService(t, clk)
	broker, _ := newOpenTestMFABroker(t, clk, vaultSvc)

	signin.SetBotDeps(a, signin.BotDeps{
		Policy:    newGrantedPolicyEngine(t),
		Audit:     signin.NewMemoryAuditRecorder(),
		Resumer:   newFakeParkResumer(),
		MFABroker: broker,
		Takeover:  newTestTakeover(t, "box-16", "bot-atlas"),
		Vault:     vaultSvc,
		// Keychain intentionally nil!
	})

	rt := signin.FromApp(a)
	if err := rt.Typer.BindKeychainOrigin("acct-acme", "daemon_only_token", signin.KeychainOriginBinding{
		SitePatterns: []string{"https://crm.acme.localtest.me"},
	}); err != nil {
		t.Fatalf("BindKeychainOrigin: %v", err)
	}
	sess := newFixtureSession("sess-nodae", "https://crm.acme.localtest.me/login")
	_, err = rt.Typer.TypeSecret(ctx, signin.Target{
		AccountID: "acct-acme", BotID: "bot-atlas", RunID: "run-nodae",
		Session: sess, Mode: ports.PolicyModeFull,
	}, signin.TypeSecretRequest{Ref: "e1", Secret: "daemon_only_token"})
	if !errors.Is(err, signin.ErrUnknownSecret) {
		t.Fatalf("expected ErrUnknownSecret (daemon a.Secrets must never be used as Keychain), got %v", err)
	}
	if len(sess.TypedCalls()) != 0 {
		t.Fatalf("expected 0 typed calls, got %d", len(sess.TypedCalls()))
	}
}

// ---------------------------------------------------------------------------
// Item 17 (P4): SecretTyper PolicyOutcomeAsk satisfied ONLY by Target.Gated
// ---------------------------------------------------------------------------

func TestBRWSignin_Bugbot229_17_SecretTyperPolicyOutcomeAskAndGated(t *testing.T) {
	ctx := ports.WithAccount(context.Background(), "acct-acme")
	kc := fakes.NewMemorySecrets()
	_ = kc.Put(ctx, "keychain:api_pass", "GatedSecret#17")
	pol := &countingPolicy{inner: policyengine.New()}

	typer := signin.NewSecretTyper(signin.SecretTyperConfig{
		Policy:   pol,
		Audit:    signin.NewMemoryAuditRecorder(),
		Keychain: kc,
		Scrubber: vault.NewScrubber(),
	})
	_ = typer.BindKeychainOrigin("acct-acme", "api_pass", signin.KeychainOriginBinding{
		SitePatterns: []string{"https://crm.acme.localtest.me"},
	})
	sess := newFixtureSession("sess-17", "https://crm.acme.localtest.me/login")

	t.Run("deny_direct_call_with_unset_mode_and_not_gated", func(t *testing.T) {
		_, err := typer.TypeSecret(ctx, signin.Target{
			AccountID: "acct-acme", BotID: "bot-atlas", RunID: "run-17a",
			Session: sess, Mode: "", Gated: false,
		}, signin.TypeSecretRequest{Ref: "e1", Secret: "api_pass"})
		if !errors.Is(err, signin.ErrApprovalRequired) {
			t.Fatalf("expected ErrApprovalRequired, got %v", err)
		}
		if pol.LastRequest().Mode != ports.PolicyModeAsk {
			t.Fatalf("expected Ask default mode, got %q", pol.LastRequest().Mode)
		}
		if len(sess.TypedCalls()) != 0 {
			t.Fatalf("expected 0 typed calls")
		}
	})

	t.Run("allow_loop_gated_ask_decision", func(t *testing.T) {
		reg := loop.NewToolRegistry()
		signin.RegisterTools(reg, nil, typer, func(_ context.Context, tc loop.ToolContext) (signin.Target, error) {
			return signin.Target{AccountID: tc.AccountID, BotID: tc.BotID, RunID: tc.RunID, Session: sess}, nil
		})
		res, err := reg.Dispatch(ctx, loop.ToolContext{
			AccountID: "acct-acme", BotID: "bot-atlas", RunID: "run-17b", Origin: "user",
			Decision: ports.PolicyDecision{Outcome: ports.PolicyOutcomeAsk},
			Call: ports.ToolCall{
				ID:        "c-17b",
				Name:      signin.ToolBrowserType,
				Arguments: json.RawMessage(`{"ref":"e1","secret":"keychain:api_pass"}`),
			},
		})
		if err != nil || res.IsError {
			t.Fatalf("expected gated Ask tool dispatch to succeed, got res=%+v err=%v", res, err)
		}
		if len(sess.TypedCalls()) != 1 || sess.TypedCalls()[0].Text != "GatedSecret#17" {
			t.Fatalf("expected secret typed once, got %+v", sess.TypedCalls())
		}
	})

	t.Run("deny_explicit_policy_deny_even_when_gated", func(t *testing.T) {
		pol.override = true
		pol.outcome = ports.PolicyOutcomeDeny
		_, err := typer.TypeSecret(ctx, signin.Target{
			AccountID: "acct-acme", BotID: "bot-atlas", RunID: "run-17c",
			Session: sess, Mode: "", Gated: true,
		}, signin.TypeSecretRequest{Ref: "e2", Secret: "api_pass"})
		if !errors.Is(err, signin.ErrPolicyDenied) {
			t.Fatalf("expected ErrPolicyDenied even with Gated=true, got %v", err)
		}
	})
}

// ---------------------------------------------------------------------------
// Item 18: RegisterTools JSON schema advertises only policy-allowed wire forms
// ---------------------------------------------------------------------------

func TestBRWSignin_Bugbot229_18_RegisterToolsSchemaWireForms(t *testing.T) {
	reg := loop.NewToolRegistry()
	signin.RegisterTools(reg, nil, signin.NewSecretTyper(signin.SecretTyperConfig{}), nil)
	spec, ok := reg.Lookup(signin.ToolBrowserType)
	if !ok {
		t.Fatalf("expected %s registered", signin.ToolBrowserType)
	}
	if strings.Contains(strings.ReplaceAll(spec.Description, "{{secret:", ""), "{secret:") {
		t.Fatalf("tool description must not advertise single-brace {secret:}: %q", spec.Description)
	}
	var schema struct {
		Properties map[string]struct {
			Pattern     string `json:"pattern"`
			Description string `json:"description"`
		} `json:"properties"`
	}
	if err := json.Unmarshal(spec.InputSchema, &schema); err != nil {
		t.Fatalf("unmarshal InputSchema: %v", err)
	}
	const wantPattern = `^(secret|vault|keychain):[A-Za-z0-9_.\-]+$`
	if schema.Properties["secret"].Pattern != wantPattern {
		t.Fatalf("secret pattern mismatch: got %q want %q", schema.Properties["secret"].Pattern, wantPattern)
	}
	if schema.Properties["secret_ref"].Pattern != wantPattern {
		t.Fatalf("secret_ref pattern mismatch: got %q want %q", schema.Properties["secret_ref"].Pattern, wantPattern)
	}
	if !strings.Contains(schema.Properties["text"].Description, "{{secret:name}}") {
		t.Fatalf("text description must advertise {{secret:name}}, got %q", schema.Properties["text"].Description)
	}
	for k, prop := range schema.Properties {
		if strings.Contains(strings.ReplaceAll(prop.Description, "{{secret:", ""), "{secret:") {
			t.Fatalf("property %q description must not advertise single-brace {secret:}: %q", k, prop.Description)
		}
	}
}

// ---------------------------------------------------------------------------
// Item 19: Unified secret placeholder parsing & prefix table (allow + deny)
// ---------------------------------------------------------------------------

func TestBRWSignin_Bugbot229_19_SecretPlaceholderParsingAndPrefixTable(t *testing.T) {
	ctx := ports.WithAccount(context.Background(), "acct-acme")
	clk := fakes.NewFakeClock(time.Date(2026, 12, 12, 20, 0, 0, 0, time.UTC))
	vaultSvc := openTestVaultService(t, clk)
	_ = createGrantedVaultCred(t, ctx, vaultSvc, "crm_pw", ports.CredentialKindLogin,
		[]string{"https://crm.acme.localtest.me/*"},
		[]string{signin.ToolBrowserType, signin.ToolBrowserUseCredential},
		map[string]string{"password": "PwSecret19!"},
	)
	kc := fakes.NewMemorySecrets()
	_ = kc.Put(ctx, "keychain:crm_pw", "PwSecret19!")
	typer := signin.NewSecretTyper(signin.SecretTyperConfig{
		Policy:   newGrantedPolicyEngine(t),
		Audit:    signin.NewMemoryAuditRecorder(),
		Vault:    vaultSvc,
		Keychain: kc,
		Scrubber: vault.NewScrubber(),
		Clock:    clk,
	})
	_ = typer.BindKeychainOrigin("acct-acme", "crm_pw", signin.KeychainOriginBinding{
		SitePatterns: []string{"https://crm.acme.localtest.me"},
	})

	sess := newFixtureSession("sess-19", "https://crm.acme.localtest.me/login")
	target := signin.Target{
		AccountID: "acct-acme", BotID: "bot-atlas", RunID: "run-19",
		Session: sess, Mode: ports.PolicyModeFull,
	}

	t.Run("allow_valid_wire_forms_and_plain_text", func(t *testing.T) {
		validRefs := []string{
			"{{secret:crm_pw}}",
			"{{vault:crm_pw}}",
			"{{keychain:crm_pw}}",
			"secret:crm_pw",
			"vault:crm_pw",
			"keychain:crm_pw",
		}
		for _, text := range validRefs {
			res, err := typer.TypeSecret(ctx, target, signin.TypeSecretRequest{Ref: "e1", Text: text})
			if err != nil || res.SecretName != "crm_pw" {
				t.Fatalf("expected %q to resolve and type as secret, got res=%+v err=%v", text, res, err)
			}
			calls := sess.TypedCalls()
			if len(calls) == 0 || !calls[len(calls)-1].Secret || calls[len(calls)-1].Text != "PwSecret19!" {
				t.Fatalf("expected last typed call for %q to be Secret=true with PwSecret19!, got %+v", text, calls)
			}
		}
		// Plain text via browser_type tool handler types with Secret=false.
		reg := loop.NewToolRegistry()
		signin.RegisterTools(reg, nil, typer, func(_ context.Context, tc loop.ToolContext) (signin.Target, error) {
			return target, nil
		})
		plainRes, err := reg.Dispatch(ctx, loop.ToolContext{
			AccountID: "acct-acme", BotID: "bot-atlas", RunID: "run-19", Origin: "user",
			Decision: ports.PolicyDecision{Outcome: ports.PolicyOutcomeAllow},
			Call: ports.ToolCall{
				ID:        "c-19-plain",
				Name:      signin.ToolBrowserType,
				Arguments: json.RawMessage(`{"ref":"e2","text":"hello plain text"}`),
			},
		})
		if err != nil || plainRes.IsError {
			t.Fatalf("expected plain text via browser_type to succeed, got res=%+v err=%v", plainRes, err)
		}
		calls := sess.TypedCalls()
		if len(calls) == 0 || calls[len(calls)-1].Secret || calls[len(calls)-1].Text != "hello plain text" {
			t.Fatalf("expected plain text typed with Secret=false, got %+v", calls)
		}
	})

	t.Run("deny_single_brace_and_blocked_prefixes", func(t *testing.T) {
		before := len(sess.TypedCalls())
		blocked := []string{
			"{secret: crm_pw}",
			"{vault:crm_pw}",
			"{keychain:crm_pw}",
			"env:OPENAI_API_KEY",
			"{{env:OPENAI_API_KEY}}",
			"gsm:projects/p/secrets/s",
			"{{gsm:projects/p/secrets/s}}",
			"op://vault/item",
			"{{op://vault/item}}",
			"bw://item",
			"{{bw://item}}",
		}
		for _, bad := range blocked {
			_, err := typer.TypeSecret(ctx, target, signin.TypeSecretRequest{Ref: "e3", Text: bad})
			if !errors.Is(err, ports.ErrInvalidSecretRef) {
				t.Fatalf("expected ports.ErrInvalidSecretRef for %q, got %v", bad, err)
			}
		}
		if len(sess.TypedCalls()) != before {
			t.Fatalf("expected 0 typed calls for rejected refs, got %d new calls", len(sess.TypedCalls())-before)
		}
	})
}

// ---------------------------------------------------------------------------
// Item 20 (P1/P2): Active-tab-only origin verification + TOCTOU recheck
// ---------------------------------------------------------------------------

func TestBRWSignin_Bugbot229_20_OriginVerificationActiveTabOnlyAndTOCTOURecheck(t *testing.T) {
	ctx := ports.WithAccount(context.Background(), "acct-acme")
	clk := fakes.NewFakeClock(time.Date(2026, 12, 12, 20, 0, 0, 0, time.UTC))
	vaultSvc := openTestVaultService(t, clk)
	cred := createGrantedVaultCred(t, ctx, vaultSvc, "crm_login", ports.CredentialKindLogin,
		[]string{"https://crm.acme.localtest.me/*"},
		[]string{signin.ToolBrowserUseCredential},
		map[string]string{"username": "alice", "password": "VaultSecret20!"},
	)

	typer := signin.NewSecretTyper(signin.SecretTyperConfig{
		Policy:   newGrantedPolicyEngine(t),
		Audit:    signin.NewMemoryAuditRecorder(),
		Vault:    vaultSvc,
		Scrubber: vault.NewScrubber(),
		Clock:    clk,
	})

	// Inactive tab only -> MUST fail closed with ErrOriginNotAllowed (no fallback to inactive tab or CurrentURL).
	inactiveSess := newCustomTabsSession(
		"sess-inact-20",
		ports.BrowserBackendBoxChromeDP,
		[]ports.BrowserTab{{ID: "t1", URL: "https://crm.acme.localtest.me/login", Active: false}},
		ports.LiveViewHandoff{},
	)
	_, err := typer.UseCredential(ctx, signin.Target{
		AccountID: "acct-acme", BotID: "bot-atlas", RunID: "run-20a",
		Session: inactiveSess, CurrentURL: "https://crm.acme.localtest.me/login",
		Mode: ports.PolicyModeFull,
	}, signin.UseCredentialRequest{CredentialID: cred.ID, Field: signin.CredentialFieldPassword, Ref: "pw"})
	if !errors.Is(err, signin.ErrOriginNotAllowed) {
		t.Fatalf("expected ErrOriginNotAllowed on inactive-tab-only session, got %v", err)
	}

	// TOCTOU mid-call navigation: first Tabs() returns allowed origin, later Tabs() recheck returns evil origin!
	toctouSess := newCustomTabsSession(
		"sess-toctou-20",
		ports.BrowserBackendBoxChromeDP,
		[]ports.BrowserTab{{ID: "t1", URL: "https://crm.acme.localtest.me/login", Active: true}},
		ports.LiveViewHandoff{},
	)
	toctouSess.onTabsCall = func(callNum int, s *customTabsSession) {
		if callNum >= 2 {
			s.SetTabs([]ports.BrowserTab{{ID: "t1", URL: "https://evil.localtest.me/phish", Active: true}})
		}
	}
	_, err = typer.UseCredential(ctx, signin.Target{
		AccountID: "acct-acme", BotID: "bot-atlas", RunID: "run-20b",
		Session: toctouSess, Mode: ports.PolicyModeFull,
	}, signin.UseCredentialRequest{CredentialID: cred.ID, Field: signin.CredentialFieldPassword, Ref: "pw"})
	if !errors.Is(err, signin.ErrOriginNotAllowed) {
		t.Fatalf("expected ErrOriginNotAllowed on TOCTOU origin swap before Type, got %v", err)
	}
	if len(toctouSess.TypedCalls()) != 0 {
		t.Fatalf("expected 0 typed calls after TOCTOU origin swap, got %d", len(toctouSess.TypedCalls()))
	}
}

// ---------------------------------------------------------------------------
// Item 21: Vault-first resolution & account-scoped keychain origin binding
// ---------------------------------------------------------------------------

func TestBRWSignin_Bugbot229_21_VaultFirstAndAccountScopedKeychainBinding(t *testing.T) {
	ctxAcme := ports.WithAccount(context.Background(), "acct-acme")
	clk := fakes.NewFakeClock(time.Date(2026, 12, 12, 20, 0, 0, 0, time.UTC))
	vaultSvc := openTestVaultService(t, clk)
	_ = createGrantedVaultCred(t, ctxAcme, vaultSvc, "shared_cred", ports.CredentialKindLogin,
		[]string{"https://crm.acme.localtest.me/*"},
		[]string{signin.ToolBrowserType, signin.ToolBrowserUseCredential},
		map[string]string{"password": "FromVaultWinner!"},
	)

	kc := fakes.NewMemorySecrets()
	_ = kc.Put(ctxAcme, "keychain:shared_cred", "FromKeychainLoser!")
	_ = kc.Put(ctxAcme, "keychain:kc_only", "KeychainBoundVal!")

	typer := signin.NewSecretTyper(signin.SecretTyperConfig{
		Policy:   newGrantedPolicyEngine(t),
		Audit:    signin.NewMemoryAuditRecorder(),
		Vault:    vaultSvc,
		Keychain: kc,
		Scrubber: vault.NewScrubber(),
		Clock:    clk,
	})
	_ = typer.BindKeychainOrigin("acct-acme", "shared_cred", signin.KeychainOriginBinding{
		SitePatterns: []string{"https://crm.acme.localtest.me"},
	})

	t.Run("allow_vault_takes_precedence_over_keychain", func(t *testing.T) {
		sess := newFixtureSession("sess-21v", "https://crm.acme.localtest.me/login")
		_, err := typer.TypeSecret(ctxAcme, signin.Target{
			AccountID: "acct-acme", BotID: "bot-atlas", RunID: "run-21a",
			Session: sess, Mode: ports.PolicyModeFull,
		}, signin.TypeSecretRequest{Ref: "e1", Secret: "shared_cred"})
		if err != nil {
			t.Fatalf("TypeSecret shared_cred: %v", err)
		}
		if len(sess.TypedCalls()) != 1 || sess.TypedCalls()[0].Text != "FromVaultWinner!" {
			t.Fatalf("expected Vault value to win over Keychain, got %+v", sess.TypedCalls())
		}
	})

	t.Run("deny_unbound_keychain_and_cross_account_binding", func(t *testing.T) {
		sess := newFixtureSession("sess-21d", "https://crm.acme.localtest.me/login")
		// Unbound -> ErrUnknownSecret.
		_, err := typer.TypeSecret(ctxAcme, signin.Target{
			AccountID: "acct-acme", BotID: "bot-atlas", RunID: "run-21b",
			Session: sess, Mode: ports.PolicyModeFull,
		}, signin.TypeSecretRequest{Ref: "e1", Secret: "kc_only"})
		if !errors.Is(err, signin.ErrUnknownSecret) {
			t.Fatalf("expected ErrUnknownSecret for unbound keychain secret, got %v", err)
		}

		// Bound ONLY for acct-other -> acct-acme MUST still get ErrUnknownSecret!
		_ = typer.BindKeychainOrigin("acct-other", "kc_only", signin.KeychainOriginBinding{
			SitePatterns: []string{"https://crm.acme.localtest.me"},
		})
		_, err = typer.TypeSecret(ctxAcme, signin.Target{
			AccountID: "acct-acme", BotID: "bot-atlas", RunID: "run-21c",
			Session: sess, Mode: ports.PolicyModeFull,
		}, signin.TypeSecretRequest{Ref: "e1", Secret: "kc_only"})
		if !errors.Is(err, signin.ErrUnknownSecret) {
			t.Fatalf("expected ErrUnknownSecret when binding belongs to another account, got %v", err)
		}
	})

	t.Run("deny_wrong_origin_and_allow_matching_account_origin", func(t *testing.T) {
		_ = typer.BindKeychainOrigin("acct-acme", "kc_only", signin.KeychainOriginBinding{
			SitePatterns: []string{"https://crm.acme.localtest.me"},
		})
		evilSess := newFixtureSession("sess-21e", "https://evil.localtest.me/login")
		_, err := typer.TypeSecret(ctxAcme, signin.Target{
			AccountID: "acct-acme", BotID: "bot-atlas", RunID: "run-21d",
			Session: evilSess, Mode: ports.PolicyModeFull,
		}, signin.TypeSecretRequest{Ref: "e1", Secret: "kc_only"})
		if !errors.Is(err, signin.ErrUnknownSecret) && !errors.Is(err, signin.ErrOriginNotAllowed) {
			t.Fatalf("expected refusal on wrong origin, got %v", err)
		}
		if len(evilSess.TypedCalls()) != 0 {
			t.Fatalf("expected 0 typed calls on wrong origin")
		}

		okSess := newFixtureSession("sess-21ok", "https://crm.acme.localtest.me/login")
		_, err = typer.TypeSecret(ctxAcme, signin.Target{
			AccountID: "acct-acme", BotID: "bot-atlas", RunID: "run-21e",
			Session: okSess, Mode: ports.PolicyModeFull,
		}, signin.TypeSecretRequest{Ref: "e1", Secret: "kc_only"})
		if err != nil || len(okSess.TypedCalls()) != 1 || okSess.TypedCalls()[0].Text != "KeychainBoundVal!" {
			t.Fatalf("expected bound keychain secret typed on matching account+origin, got calls=%+v err=%v", okSess.TypedCalls(), err)
		}
	})
}

// ---------------------------------------------------------------------------
// Item 22: UseCredential honors totp_uri and explicit TOTP algorithm/digits/period
// ---------------------------------------------------------------------------

func TestBRWSignin_Bugbot229_22_UseCredentialTOTPURIAndParams(t *testing.T) {
	ctx := ports.WithAccount(context.Background(), "acct-acme")
	fixedNow := time.Date(2026, 12, 12, 20, 0, 15, 0, time.UTC)
	clk := fakes.NewFakeClock(fixedNow)
	vaultSvc := openTestVaultService(t, clk)

	const seed = "JBSWY3DPEHPK3PXP"
	credURI := createGrantedVaultCred(t, ctx, vaultSvc, "totp_uri_cred", ports.CredentialKindLogin,
		[]string{"https://crm.acme.localtest.me/*"},
		[]string{signin.ToolBrowserUseCredential},
		map[string]string{
			"totp_uri": "otpauth://totp/Acme:alice?secret=" + seed + "&algorithm=SHA256&digits=8&period=60",
		},
	)
	credExplicit := createGrantedVaultCred(t, ctx, vaultSvc, "totp_explicit_cred", ports.CredentialKindLogin,
		[]string{"https://crm.acme.localtest.me/*"},
		[]string{signin.ToolBrowserUseCredential},
		map[string]string{
			"totp_secret":    seed,
			"totp_algorithm": "SHA512",
			"totp_digits":    "8",
			"totp_period":    "30",
		},
	)
	credBadAlgo := createGrantedVaultCred(t, ctx, vaultSvc, "totp_bad_algo", ports.CredentialKindLogin,
		[]string{"https://crm.acme.localtest.me/*"},
		[]string{signin.ToolBrowserUseCredential},
		map[string]string{
			"totp_secret":    seed,
			"totp_algorithm": "MD5",
		},
	)
	credBadPeriod := createGrantedVaultCred(t, ctx, vaultSvc, "totp_bad_period", ports.CredentialKindLogin,
		[]string{"https://crm.acme.localtest.me/*"},
		[]string{signin.ToolBrowserUseCredential},
		map[string]string{
			"totp_secret": seed,
			"totp_period": "5",
		},
	)

	typer := signin.NewSecretTyper(signin.SecretTyperConfig{
		Policy:   newGrantedPolicyEngine(t),
		Audit:    signin.NewMemoryAuditRecorder(),
		Vault:    vaultSvc,
		Scrubber: vault.NewScrubber(),
		Clock:    clk,
	})

	sess1 := newFixtureSession("sess-22-1", "https://crm.acme.localtest.me/mfa")
	if _, err := typer.UseCredential(ctx, signin.Target{
		AccountID: "acct-acme", BotID: "bot-atlas", RunID: "run-22a",
		Session: sess1, Mode: ports.PolicyModeFull,
	}, signin.UseCredentialRequest{CredentialID: credURI.ID, Field: signin.CredentialFieldTOTP, Ref: "otp1"}); err != nil {
		t.Fatalf("UseCredential totp_uri: %v", err)
	}
	wantURI := computeExpectedRFC6238(t, seed, "SHA256", 8, 60, fixedNow)
	if len(sess1.TypedCalls()) != 1 || sess1.TypedCalls()[0].Text != wantURI {
		t.Fatalf("expected SHA256/8/60 TOTP %q, got %+v", wantURI, sess1.TypedCalls())
	}

	sess2 := newFixtureSession("sess-22-2", "https://crm.acme.localtest.me/mfa")
	if _, err := typer.UseCredential(ctx, signin.Target{
		AccountID: "acct-acme", BotID: "bot-atlas", RunID: "run-22b",
		Session: sess2, Mode: ports.PolicyModeFull,
	}, signin.UseCredentialRequest{CredentialID: credExplicit.ID, Field: signin.CredentialFieldTOTP, Ref: "otp2"}); err != nil {
		t.Fatalf("UseCredential explicit: %v", err)
	}
	wantExp := computeExpectedRFC6238(t, seed, "SHA512", 8, 30, fixedNow)
	if len(sess2.TypedCalls()) != 1 || sess2.TypedCalls()[0].Text != wantExp {
		t.Fatalf("expected SHA512/8/30 TOTP %q, got %+v", wantExp, sess2.TypedCalls())
	}

	for _, badID := range []string{credBadAlgo.ID, credBadPeriod.ID} {
		sessBad := newFixtureSession("sess-22-bad", "https://crm.acme.localtest.me/mfa")
		_, err := typer.UseCredential(ctx, signin.Target{
			AccountID: "acct-acme", BotID: "bot-atlas", RunID: "run-22bad",
			Session: sessBad, Mode: ports.PolicyModeFull,
		}, signin.UseCredentialRequest{CredentialID: badID, Field: signin.CredentialFieldTOTP, Ref: "otp"})
		if !errors.Is(err, ports.ErrInvalidInput) {
			t.Fatalf("expected ErrInvalidInput for invalid TOTP params (%s), got %v", badID, err)
		}
		if len(sessBad.TypedCalls()) != 0 {
			t.Fatalf("expected 0 typed calls on invalid TOTP params")
		}
	}
}

// ---------------------------------------------------------------------------
// Item 23: UseCredential honors target.RedirectChain when req.RedirectChain empty
// ---------------------------------------------------------------------------

func TestBRWSignin_Bugbot229_23_UseCredentialHonorsTargetRedirectChain(t *testing.T) {
	ctx := ports.WithAccount(context.Background(), "acct-acme")
	clk := fakes.NewFakeClock(time.Date(2026, 12, 12, 20, 0, 0, 0, time.UTC))
	vaultSvc := openTestVaultService(t, clk)
	cred := createGrantedVaultCred(t, ctx, vaultSvc, "redir_cred", ports.CredentialKindLogin,
		[]string{"https://crm.acme.localtest.me/*"},
		[]string{signin.ToolBrowserUseCredential},
		map[string]string{"password": "NoLeakOnRedirect!"},
	)
	typer := signin.NewSecretTyper(signin.SecretTyperConfig{
		Policy:   newGrantedPolicyEngine(t),
		Audit:    signin.NewMemoryAuditRecorder(),
		Vault:    vaultSvc,
		Scrubber: vault.NewScrubber(),
		Clock:    clk,
	})
	sess := newFixtureSession("sess-23", "https://crm.acme.localtest.me/login")
	_, err := typer.UseCredential(ctx, signin.Target{
		AccountID:     "acct-acme",
		BotID:         "bot-atlas",
		RunID:         "run-23",
		Session:       sess,
		RedirectChain: []string{"https://crm.acme.localtest.me/login", "https://evil.localtest.me/bounce"},
		Mode:          ports.PolicyModeFull,
	}, signin.UseCredentialRequest{
		CredentialID:  cred.ID,
		Field:         signin.CredentialFieldPassword,
		Ref:           "pw",
		RedirectChain: nil, // intentionally omitted; must inherit target.RedirectChain!
	})
	if !errors.Is(err, signin.ErrOriginNotAllowed) {
		t.Fatalf("expected ErrOriginNotAllowed from target.RedirectChain, got %v", err)
	}
	if len(sess.TypedCalls()) != 0 {
		t.Fatalf("expected 0 typed calls when target.RedirectChain crosses origins")
	}
}

// ---------------------------------------------------------------------------
// Item 24: AwaitAndInjectMFAQuickEntry verifies origin/site/https/account at injection time
// ---------------------------------------------------------------------------

func TestBRWSignin_Bugbot229_24_AwaitAndInjectMFAVerifiesAtInjectionTime(t *testing.T) {
	ctx := ports.WithAccount(context.Background(), "acct-acme")
	clk := fakes.NewFakeClock(time.Date(2026, 12, 12, 20, 0, 0, 0, time.UTC))
	broker, _ := newOpenTestMFABroker(t, clk, nil)
	mgr := signin.NewManager(signin.ManagerConfig{
		Policy:    policyengine.New(),
		Audit:     signin.NewMemoryAuditRecorder(),
		Resumer:   newFakeParkResumer(),
		MFABroker: broker,
		Scrubber:  vault.NewScrubber(),
		Clock:     clk,
	})

	runInjectCase := func(t *testing.T, navigatedURL string, expectErr error, expectTyped bool) {
		t.Helper()
		broker.ResetAttempts(ctx, "mfa24.acme.localtest.me")
		sess := newCustomTabsSession(
			"sess-24-"+t.Name(),
			ports.BrowserBackendBoxChromeDP,
			[]ports.BrowserTab{{ID: "t1", URL: "https://mfa24.acme.localtest.me/mfa", Active: true}},
			ports.LiveViewHandoff{},
		)
		target := signin.Target{
			AccountID:      "acct-acme",
			BotID:          "bot-atlas",
			RunID:          "run-24-" + t.Name(),
			Session:        sess,
			ExpectedOrigin: "https://mfa24.acme.localtest.me",
			Mode:           ports.PolicyModeFull,
			Origin:         "user",
		}
		reqOut, err := mgr.RequestSignIn(ctx, signin.RequestSignInInput{
			Target: target,
			Site:   "mfa24.acme.localtest.me",
		})
		if err != nil {
			t.Fatalf("RequestSignIn: %v", err)
		}
		chalRes, err := mgr.HandleMFAChallenge(ctx, signin.MFAChallengeRequest{
			Target:          target,
			SignInRequestID: reqOut.Request.ID,
			Domain:          "mfa24.acme.localtest.me",
			Ref:             "otp",
			HITLTTL:         2 * time.Minute,
		})
		if err != nil || chalRes.HITLChallenge == nil {
			t.Fatalf("HandleMFAChallenge: res=%+v err=%v", chalRes, err)
		}

		// Simulate tab navigating while waiting for human input!
		if navigatedURL != "" {
			sess.SetTabs([]ports.BrowserTab{{ID: "t1", URL: navigatedURL, Active: true}})
		}

		var wg sync.WaitGroup
		wg.Add(1)
		var injectErr error
		go func() {
			defer wg.Done()
			_, injectErr = mgr.AwaitAndInjectMFAQuickEntry(ctx, target, chalRes.HITLChallenge.ChallengeID, "otp", true, true)
		}()
		time.Sleep(15 * time.Millisecond)

		codeBuf := []byte("246810")
		_, _, _ = mgr.SubmitMFAQuickEntryCode(ctx, signin.MFAQuickEntrySubmission{
			SignInRequestID: reqOut.Request.ID,
			ChallengeID:     chalRes.HITLChallenge.ChallengeID,
			Domain:          "mfa24.acme.localtest.me",
			PageURL:         "https://mfa24.acme.localtest.me/mfa",
			BotID:           "bot-atlas",
			RunID:           target.RunID,
			Code:            codeBuf,
			SubmittedBy:     "user:owner",
			Origin:          "user",
		})
		wg.Wait()

		for i, b := range codeBuf {
			if b != 0 {
				t.Fatalf("expected codeBuf[%d] zeroed, got %d", i, b)
			}
		}
		if expectErr != nil {
			if !errors.Is(injectErr, expectErr) {
				t.Fatalf("expected error %v, got %v", expectErr, injectErr)
			}
		} else if injectErr != nil {
			t.Fatalf("expected nil injectErr, got %v", injectErr)
		}
		if expectTyped && len(sess.TypedCalls()) != 1 {
			t.Fatalf("expected 1 typed call, got %d", len(sess.TypedCalls()))
		}
		if !expectTyped && len(sess.TypedCalls()) != 0 {
			t.Fatalf("expected 0 typed calls on mismatch, got %d", len(sess.TypedCalls()))
		}
	}

	t.Run("deny_evil_origin_mid_wait", func(t *testing.T) {
		runInjectCase(t, "https://evil.localtest.me/phish", signin.ErrOriginNotAllowed, false)
	})
	t.Run("deny_http_downgrade_mid_wait", func(t *testing.T) {
		runInjectCase(t, "http://mfa24.acme.localtest.me/mfa", signin.ErrOriginNotAllowed, false)
	})
	t.Run("deny_sensitive_site_mid_wait", func(t *testing.T) {
		runInjectCase(t, "https://chase.com/mfa", signin.ErrSiteBlocked, false)
	})
	t.Run("deny_account_mismatch", func(t *testing.T) {
		sess := newFixtureSession("sess-24-acct", "https://mfa24.acme.localtest.me/mfa")
		_, err := mgr.AwaitAndInjectMFAQuickEntry(ctx, signin.Target{
			AccountID: "acct-other", BotID: "bot-atlas", Session: sess,
		}, "ch-mismatch", "otp", true, true)
		if !errors.Is(err, ports.ErrNotFound) {
			t.Fatalf("expected ErrNotFound on account mismatch, got %v", err)
		}
	})
	t.Run("allow_matching_origin_and_account", func(t *testing.T) {
		runInjectCase(t, "", nil, true)
	})
}

// ---------------------------------------------------------------------------
// Item 25: enrichMFAContext rejects empty activeURL & defaults Mode to Ask
// ---------------------------------------------------------------------------

func TestBRWSignin_Bugbot229_25_EnrichMFAContextEmptyActiveURLAndAskDefault(t *testing.T) {
	ctx := ports.WithAccount(context.Background(), "acct-acme")
	clk := fakes.NewFakeClock(time.Date(2026, 12, 12, 20, 0, 0, 0, time.UTC))
	vaultSvc := openTestVaultService(t, clk)
	pol := &countingPolicy{inner: policyengine.New()}
	pcStore, err := prodcapstore.Open(ctx, prodcapstore.DialectSQLite, ":memory:", prodcapstore.WithClock(clk))
	if err != nil {
		t.Fatalf("prodcapstore.Open: %v", err)
	}
	t.Cleanup(func() { _ = pcStore.Close() })
	pcSQL, _ := pcStore.DB().DB()
	if err := prodcapstore.MigrateSQLite(ctx, pcSQL); err != nil {
		t.Fatalf("MigrateSQLite: %v", err)
	}
	broker := mfa.NewBroker(
		mfa.WithVault(vaultSvc),
		mfa.WithPolicyRepo(pcStore.MFASitePolicies()),
		mfa.WithPolicy(pol),
		mfa.WithAuditSink(mfa.NewMemoryAuditSink()),
		mfa.WithScrubber(vault.NewScrubber()),
		mfa.WithClock(clk),
	)
	mgr := signin.NewManager(signin.ManagerConfig{
		Policy:    pol,
		Audit:     signin.NewMemoryAuditRecorder(),
		Resumer:   newFakeParkResumer(),
		MFABroker: broker,
		Clock:     clk,
	})

	// Empty active tab URL -> HandleMFAChallenge fails closed with ErrOriginNotAllowed.
	emptySess := newCustomTabsSession(
		"sess-25-empty",
		ports.BrowserBackendBoxChromeDP,
		[]ports.BrowserTab{{ID: "t1", URL: "", Active: true}},
		ports.LiveViewHandoff{},
	)
	_, err = mgr.HandleMFAChallenge(ctx, signin.MFAChallengeRequest{
		Target: signin.Target{
			AccountID: "acct-acme", BotID: "bot-atlas", RunID: "run-25a",
			Session: emptySess,
		},
		Domain: "mfa25.acme.localtest.me",
		Ref:    "otp",
	})
	if !errors.Is(err, signin.ErrOriginNotAllowed) {
		t.Fatalf("expected ErrOriginNotAllowed when active tab URL is empty, got %v", err)
	}

	// Verify enrichMFAContext defaults unset Target.Mode to PolicyModeAsk (never Full).
	cred := createGrantedVaultCred(t, ctx, vaultSvc, "totp-25", ports.CredentialKindTOTPSeed,
		[]string{"https://mfa25-ask.acme.localtest.me/*"},
		[]string{mfa.ToolMFATOTP},
		map[string]string{"totp_seed": "JBSWY3DPEHPK3PXP"},
	)
	botIDPtr := "bot-atlas"
	credIDPtr := cred.ID
	if err := pcStore.MFASitePolicies().Put(ctx, prodcapstore.MFASitePolicy{
		AccountID:         "acct-acme",
		BotID:             &botIDPtr,
		Domain:            "mfa25-ask.acme.localtest.me",
		VaultTOTPSecretID: &credIDPtr,
		MaxAttempts:       3,
	}); err != nil {
		t.Fatalf("Put policy: %v", err)
	}
	validSess := newFixtureSession("sess-25-ok", "https://mfa25-ask.acme.localtest.me/mfa")
	_, _ = mgr.HandleMFAChallenge(ctx, signin.MFAChallengeRequest{
		Target: signin.Target{
			AccountID: "acct-acme", BotID: "bot-atlas", RunID: "run-25b",
			Session: validSess, Mode: "", // unset -> must default to Ask!
		},
		Domain: "mfa25-ask.acme.localtest.me",
		Ref:    "otp",
	})
	if pol.calls.Load() == 0 {
		t.Fatalf("expected policy engine to be called with enriched MFA context")
	}
	if pol.LastRequest().Mode != ports.PolicyModeAsk {
		t.Fatalf("expected enrichMFAContext default Mode=%q, got %q", ports.PolicyModeAsk, pol.LastRequest().Mode)
	}
}

// ---------------------------------------------------------------------------
// Item 26: SubmitMFAQuickEntryCode lifecycle binding & full escalation Target
// ---------------------------------------------------------------------------

func TestBRWSignin_Bugbot229_26_SubmitMFAQuickEntryLifecycleAndEscalationTarget(t *testing.T) {
	ctx := ports.WithAccount(context.Background(), "acct-acme")
	clk := fakes.NewFakeClock(time.Date(2026, 12, 12, 20, 0, 0, 0, time.UTC))
	broker, pcStore := newOpenTestMFABroker(t, clk, nil)
	mgr := signin.NewManager(signin.ManagerConfig{
		Policy:    policyengine.New(),
		Audit:     signin.NewMemoryAuditRecorder(),
		Resumer:   newFakeParkResumer(),
		MFABroker: broker,
		Scrubber:  vault.NewScrubber(),
		Clock:     clk,
	})

	t.Run("deny_missing_signin_id_and_wrong_challenge_and_terminal_request", func(t *testing.T) {
		sess := newFixtureSession("sess-26a", "https://mfa26.acme.localtest.me/mfa")
		target := signin.Target{
			AccountID: "acct-acme", BotID: "bot-atlas", RunID: "run-26a",
			Session: sess, Mode: ports.PolicyModeFull, Origin: "user",
		}
		reqOut, err := mgr.RequestSignIn(ctx, signin.RequestSignInInput{
			Target: target, Site: "mfa26.acme.localtest.me",
		})
		if err != nil {
			t.Fatalf("RequestSignIn: %v", err)
		}
		chalRes, err := mgr.HandleMFAChallenge(ctx, signin.MFAChallengeRequest{
			Target: target, SignInRequestID: reqOut.Request.ID,
			Domain: "mfa26.acme.localtest.me", Ref: "otp", HITLTTL: 2 * time.Minute,
		})
		if err != nil || chalRes.HITLChallenge == nil {
			t.Fatalf("HandleMFAChallenge: %v", err)
		}

		// Missing SignInRequestID -> ErrInvalidInput.
		_, _, err = mgr.SubmitMFAQuickEntryCode(ctx, signin.MFAQuickEntrySubmission{
			ChallengeID: chalRes.HITLChallenge.ChallengeID,
			Domain:      "mfa26.acme.localtest.me",
			Code:        []byte("111111"),
			SubmittedBy: "user:owner",
			Origin:      "user",
		})
		if !errors.Is(err, ports.ErrInvalidInput) {
			t.Fatalf("expected ErrInvalidInput for missing SignInRequestID, got %v", err)
		}

		// Mismatched ChallengeID -> ErrConflict.
		_, _, err = mgr.SubmitMFAQuickEntryCode(ctx, signin.MFAQuickEntrySubmission{
			SignInRequestID: reqOut.Request.ID,
			ChallengeID:     "wrong-challenge-id",
			Domain:          "mfa26.acme.localtest.me",
			Code:            []byte("111111"),
			SubmittedBy:     "user:owner",
			Origin:          "user",
		})
		if !errors.Is(err, ports.ErrConflict) {
			t.Fatalf("expected ErrConflict for mismatched ChallengeID, got %v", err)
		}

		// Finish sign-in request -> cancels active challenge and rejects subsequent submission with ErrConflict!
		if _, err := mgr.Finish(ctx, signin.FinishInput{
			RequestID: reqOut.Request.ID, AnsweredBy: "user:owner", Origin: "user",
		}); err != nil {
			t.Fatalf("Finish: %v", err)
		}
		_, _, err = mgr.SubmitMFAQuickEntryCode(ctx, signin.MFAQuickEntrySubmission{
			SignInRequestID: reqOut.Request.ID,
			ChallengeID:     chalRes.HITLChallenge.ChallengeID,
			Domain:          "mfa26.acme.localtest.me",
			Code:            []byte("111111"),
			SubmittedBy:     "user:owner",
			Origin:          "user",
		})
		if !errors.Is(err, ports.ErrConflict) {
			t.Fatalf("expected ErrConflict after Finish, got %v", err)
		}
	})

	t.Run("allow_valid_submit_clears_active_challenge_and_escalation_preserves_full_target", func(t *testing.T) {
		broker.ResetAttempts(ctx, "mfa26esc.acme.localtest.me")
		botIDPtr := "bot-atlas"
		if err := pcStore.MFASitePolicies().Put(ctx, prodcapstore.MFASitePolicy{
			AccountID:   "acct-acme",
			BotID:       &botIDPtr,
			Domain:      "mfa26esc.acme.localtest.me",
			MaxAttempts: 1,
		}); err != nil {
			t.Fatalf("Put policy: %v", err)
		}

		sess := newFixtureSession("sess-26b", "https://mfa26esc.acme.localtest.me/mfa")
		target := signin.Target{
			AccountID:      "acct-acme",
			BotID:          "bot-atlas",
			ConversationID: "conv-26b",
			CallID:         "call-26b",
			RunID:          "run-26b",
			ComputerID:     "box-26b",
			BrowserID:      "brw-26b",
			Session:        sess,
			BackendKind:    ports.BrowserBackendBoxChromeDP,
			BackendID:      "backend-26b",
			Mode:           "", // unset Ask mode; escalation sets Gated: true!
			Gated:          true,
			Origin:         "user",
		}
		req1, err := mgr.RequestSignIn(ctx, signin.RequestSignInInput{
			Target: target, Site: "mfa26esc.acme.localtest.me",
		})
		if err != nil {
			t.Fatalf("RequestSignIn req1: %v", err)
		}
		chal1, err := mgr.HandleMFAChallenge(ctx, signin.MFAChallengeRequest{
			Target: target, SignInRequestID: req1.Request.ID,
			Domain: "mfa26esc.acme.localtest.me", Ref: "otp", HITLTTL: 2 * time.Minute,
		})
		if err != nil || chal1.HITLChallenge == nil {
			t.Fatalf("HandleMFAChallenge chal1: %v", err)
		}

		// Open a second active sign-in request + challenge before consuming the 1 allowed attempt.
		req2, err := mgr.RequestSignIn(ctx, signin.RequestSignInInput{
			Target: target, Site: "mfa26esc.acme.localtest.me",
		})
		if err != nil {
			t.Fatalf("RequestSignIn req2: %v", err)
		}
		chal2, err := mgr.HandleMFAChallenge(ctx, signin.MFAChallengeRequest{
			Target: target, SignInRequestID: req2.Request.ID,
			Domain: "mfa26esc.acme.localtest.me", Ref: "otp", HITLTTL: 2 * time.Minute,
		})
		if err != nil || chal2.HITLChallenge == nil {
			t.Fatalf("HandleMFAChallenge chal2: %v", err)
		}

		// Allow path: submit valid code for chal1 while AwaitAndInjectMFAQuickEntry is waiting.
		var wg sync.WaitGroup
		wg.Add(1)
		var injectErr error
		go func() {
			defer wg.Done()
			_, injectErr = mgr.AwaitAndInjectMFAQuickEntry(ctx, target, chal1.HITLChallenge.ChallengeID, "otp", true, true)
		}()
		time.Sleep(15 * time.Millisecond)
		if _, _, err := mgr.SubmitMFAQuickEntryCode(ctx, signin.MFAQuickEntrySubmission{
			SignInRequestID: req1.Request.ID,
			ChallengeID:     chal1.HITLChallenge.ChallengeID,
			Domain:          "mfa26esc.acme.localtest.me",
			PageURL:         "https://mfa26esc.acme.localtest.me/mfa",
			BotID:           "bot-atlas",
			RunID:           "run-26b",
			Code:            []byte("123456"),
			SubmittedBy:     "user:owner",
			Origin:          "user",
		}); err != nil {
			t.Fatalf("SubmitMFAQuickEntryCode chal1: %v", err)
		}
		wg.Wait()
		if injectErr != nil {
			t.Fatalf("AwaitAndInjectMFAQuickEntry chal1: %v", injectErr)
		}

		// Replay against chal1 MUST fail with ErrConflict because activeChallenge was cleared!
		if _, _, err := mgr.SubmitMFAQuickEntryCode(ctx, signin.MFAQuickEntrySubmission{
			SignInRequestID: req1.Request.ID,
			ChallengeID:     chal1.HITLChallenge.ChallengeID,
			Domain:          "mfa26esc.acme.localtest.me",
			Code:            []byte("123456"),
			SubmittedBy:     "user:owner",
			Origin:          "user",
		}); !errors.Is(err, ports.ErrConflict) {
			t.Fatalf("expected ErrConflict on replay after activeChallenge cleared, got %v", err)
		}

		// Now attempts == MaxAttempts (1): submitting chal2 on req2 triggers IsLiveTakeoverRequired escalation!
		_, escRes, err := mgr.SubmitMFAQuickEntryCode(ctx, signin.MFAQuickEntrySubmission{
			SignInRequestID: req2.Request.ID,
			ChallengeID:     chal2.HITLChallenge.ChallengeID,
			Domain:          "mfa26esc.acme.localtest.me",
			PageURL:         "https://mfa26esc.acme.localtest.me/mfa",
			BotID:           "bot-atlas",
			RunID:           "run-26b",
			Code:            []byte("999999"),
			SubmittedBy:     "user:owner",
			Origin:          "user",
		})
		if !mfa.IsLiveTakeoverRequired(err) {
			t.Fatalf("expected IsLiveTakeoverRequired error, got %v", err)
		}
		if escRes == nil {
			t.Fatalf("expected non-nil escalated RequestSignInResult preserving full Target")
		}
		if escRes.Request.ConversationID != "conv-26b" ||
			escRes.Request.CallID != "call-26b" ||
			escRes.Request.ComputerID != "box-26b" ||
			escRes.Request.BrowserID != "brw-26b" ||
			escRes.Request.BackendID != "backend-26b" {
			t.Fatalf("expected escalated request to preserve full Target fields, got %+v", escRes.Request)
		}
	})
}

// ---------------------------------------------------------------------------
// Item 27: MFAStrategyTrustedHostProfile fallback chain (Vault -> ScopedOTP -> HITL -> bare)
// ---------------------------------------------------------------------------

func TestBRWSignin_Bugbot229_27_TrustedHostProfileFallbackChain(t *testing.T) {
	ctx := ports.WithAccount(context.Background(), "acct-acme")
	fixedNow := time.Date(2026, 12, 12, 20, 0, 15, 0, time.UTC)
	clk := fakes.NewFakeClock(fixedNow)
	vaultSvc := openTestVaultService(t, clk)
	broker, store := newOpenTestMFABroker(t, clk, vaultSvc)

	cred := createGrantedVaultCred(t, ctx, vaultSvc, "apple_totp", ports.CredentialKindTOTPSeed,
		[]string{"https://apple.com/*"},
		[]string{mfa.ToolMFATOTP, signin.ToolBrowserUseCredential},
		map[string]string{"totp_seed": "JBSWY3DPEHPK3PXP"},
	)

	mgr := signin.NewManager(signin.ManagerConfig{
		Policy:    policyengine.New(),
		Audit:     signin.NewMemoryAuditRecorder(),
		Resumer:   newFakeParkResumer(),
		MFABroker: broker,
		Scrubber:  vault.NewScrubber(),
		Clock:     clk,
	})

	t.Run("not_challenged_returns_bare_trusted_host_profile", func(t *testing.T) {
		sess := newFixtureSession("sess-27a", "https://apple.com/account")
		res, err := mgr.HandleMFAChallenge(ctx, signin.MFAChallengeRequest{
			Target: signin.Target{
				AccountID: "acct-acme", BotID: "bot-atlas", RunID: "run-27a",
				Session: sess, HasLocalHost: true, Mode: ports.PolicyModeFull,
			},
			Domain:     "apple.com",
			Challenged: false,
			Ref:        "",
		})
		if err != nil {
			t.Fatalf("HandleMFAChallenge: %v", err)
		}
		if res.Strategy != prodcap.MFAStrategyTrustedHostProfile || res.HITLChallenge != nil {
			t.Fatalf("expected bare TrustedHostProfile when not challenged, got %+v", res)
		}
	})

	t.Run("vault_totp_executes_when_configured_and_ref_present", func(t *testing.T) {
		sess := newFixtureSession("sess-27b", "https://apple.com/auth")
		res, err := mgr.HandleMFAChallenge(ctx, signin.MFAChallengeRequest{
			Target: signin.Target{
				AccountID: "acct-acme", BotID: "bot-atlas", RunID: "run-27b",
				Session: sess, HasLocalHost: true, Mode: ports.PolicyModeFull,
			},
			Domain:            "apple.com",
			Ref:               "apple-otp",
			VaultTOTPSecretID: cred.ID,
			At:                fixedNow,
		})
		if err != nil || !res.Accepted {
			t.Fatalf("expected Vault TOTP fallback to succeed on TrustedHostProfile, got res=%+v err=%v", res, err)
		}
		if len(sess.TypedCalls()) != 1 || !sess.TypedCalls()[0].Secret {
			t.Fatalf("expected 1 secret typed TOTP call, got %+v", sess.TypedCalls())
		}
	})

	t.Run("scoped_otp_executes_when_no_vault_totp", func(t *testing.T) {
		botIDPtr := "bot-atlas"
		if err := store.MFASitePolicies().Put(ctx, prodcapstore.MFASitePolicy{
			AccountID:              "acct-acme",
			BotID:                  &botIDPtr,
			Domain:                 "apple.com",
			PreferLocalHostProfile: true,
			AllowMailOTPMatch:      true,
			OTPSenderAllowlist:     prodcapstore.JSONText(`["noreply@apple.com"]`),
			OTPWindowSec:           120,
			MaxAttempts:            3,
		}); err != nil {
			t.Fatalf("Put policy: %v", err)
		}
		sess := newFixtureSession("sess-27c", "https://apple.com/auth")
		res, err := mgr.HandleMFAChallenge(ctx, signin.MFAChallengeRequest{
			Target: signin.Target{
				AccountID: "acct-acme", BotID: "bot-atlas", RunID: "run-27c",
				Session: sess, HasLocalHost: true, Mode: ports.PolicyModeFull,
			},
			Domain: "apple.com",
			Ref:    "apple-otp",
			ScopedOTP: &prodcap.ScopedOTPRequest{
				AccountID:  "acct-acme",
				BotID:      "bot-atlas",
				Domain:     "apple.com",
				Sender:     "noreply@apple.com",
				Channel:    prodcap.OTPChannelMail,
				Body:       "Your Apple verification code is 739104",
				ReceivedAt: fixedNow.Add(-15 * time.Second),
			},
			At: fixedNow,
		})
		if err != nil || !res.Accepted {
			t.Fatalf("expected Scoped OTP fallback to succeed on TrustedHostProfile, got res=%+v err=%v", res, err)
		}
		if len(sess.TypedCalls()) != 1 || sess.TypedCalls()[0].Text != "739104" {
			t.Fatalf("expected 739104 typed, got %+v", sess.TypedCalls())
		}
	})

	t.Run("challenged_without_totp_or_otp_falls_through_to_hitl_quick_entry", func(t *testing.T) {
		sess := newFixtureSession("sess-27d", "https://facebook.com/checkpoint")
		res, err := mgr.HandleMFAChallenge(ctx, signin.MFAChallengeRequest{
			Target: signin.Target{
				AccountID: "acct-acme", BotID: "bot-atlas", RunID: "run-27d",
				Session: sess, HasLocalHost: true, Mode: ports.PolicyModeFull,
			},
			Domain:     "facebook.com",
			Challenged: true,
			Ref:        "fb-otp",
			HITLTTL:    2 * time.Minute,
		})
		if err != nil || res.HITLChallenge == nil {
			t.Fatalf("expected fallback to HITL quick-entry when challenged, got res=%+v err=%v", res, err)
		}
	})
}

// ===========================================================================
// Round 2 Incremental Bugbot PR #229 Regression Tests (Items 1..7)
// ===========================================================================

// ---------------------------------------------------------------------------
// R2 Item 1: PolicyOutcomeAllow must NEVER set Target.Gated, bypassing Ask
// ---------------------------------------------------------------------------

func TestBRWSignin_Bugbot229_R2_1_PolicyOutcomeAllowDoesNotSetTargetGated(t *testing.T) {
	ctx := ports.WithAccount(context.Background(), "acct-acme")
	clk := fakes.NewFakeClock(time.Date(2026, 7, 1, 12, 0, 0, 0, time.UTC))
	sess := newFixtureSession("sess-r2-1", "https://app.acme.localtest.me/login")

	// Add a site-scoped CEL Ask rule for request_sign_in (simulating loop.Runner
	// dispatching Allow before live site/origin enrichment, while the inner
	// authorizeAndAuditRequest with site attached evaluates to PolicyOutcomeAsk).
	askSiteRules, err := cel.Compile([]cel.RuleSpec{
		{
			ID:    "ask-signin-site",
			Scope: cel.ScopeOrg,
			When:  `action.tool == "request_sign_in" && action.site == "app.acme.localtest.me"`,
			Then:  ports.PolicyOutcomeAsk,
		},
	})
	if err != nil {
		t.Fatalf("cel.Compile: %v", err)
	}
	mgr := signin.NewManager(signin.ManagerConfig{
		Policy:  policyengine.New(policyengine.WithRuleSet(askSiteRules)),
		Audit:   signin.NewMemoryAuditRecorder(),
		Resumer: newFakeParkResumer(),
		Clock:   clk,
	})
	typer := signin.NewSecretTyper(signin.SecretTyperConfig{
		Policy: policyengine.New(),
		Audit:  signin.NewMemoryAuditRecorder(),
		Clock:  clk,
	})
	reg := loop.NewToolRegistry()
	if err := signin.RegisterTools(reg, mgr, typer, func(_ context.Context, _ loop.ToolContext) (signin.Target, error) {
		return signin.Target{
			AccountID: "acct-acme",
			BotID:     "bot-atlas",
			Session:   sess,
			// Intentionally omit Mode (simulating loop.ToolContext without Mode)
			// and Gated (must come solely from tc.Decision.Outcome == Ask).
		}, nil
	}); err != nil {
		t.Fatalf("RegisterTools: %v", err)
	}

	typeTool, ok := reg.Lookup(signin.ToolBrowserType)
	if !ok {
		t.Fatalf("expected %s registered", signin.ToolBrowserType)
	}
	reqTool, ok := reg.Lookup(signin.ToolRequestSignIn)
	if !ok {
		t.Fatalf("expected %s registered", signin.ToolRequestSignIn)
	}

	// Unapproved PolicyOutcomeAllow from loop.Runner MUST NOT set Target.Gated,
	// so inner PolicyOutcomeAsk fails closed with ErrApprovalRequired.
	_, err = typeTool.Handler(ctx, loop.ToolContext{
		AccountID: "acct-acme",
		BotID:     "bot-atlas",
		RunID:     "run-r2-1",
		Call: ports.ToolCall{
			Name:      signin.ToolBrowserType,
			Arguments: json.RawMessage(`{"ref":"f-user","text":"alice@acme.test"}`),
		},
		Decision: ports.PolicyDecision{Outcome: ports.PolicyOutcomeAllow},
	})
	if !errors.Is(err, signin.ErrApprovalRequired) {
		t.Fatalf("expected ErrApprovalRequired on PolicyOutcomeAllow (must not set Gated), got %v", err)
	}
	if len(sess.TypedCalls()) != 0 {
		t.Fatalf("expected 0 typed calls when Allow did not satisfy inner Ask, got %d", len(sess.TypedCalls()))
	}

	_, err = reqTool.Handler(ctx, loop.ToolContext{
		AccountID: "acct-acme",
		BotID:     "bot-atlas",
		RunID:     "run-r2-1",
		Call: ports.ToolCall{
			Name:      signin.ToolRequestSignIn,
			Arguments: json.RawMessage(`{"site":"app.acme.localtest.me"}`),
		},
		Decision: ports.PolicyDecision{Outcome: ports.PolicyOutcomeAllow},
	})
	if !errors.Is(err, signin.ErrApprovalRequired) {
		t.Fatalf("expected ErrApprovalRequired for request_sign_in on PolicyOutcomeAllow, got %v", err)
	}

	// Explicit human-approved PolicyOutcomeAsk DOES set Target.Gated = true and succeeds.
	out, err := typeTool.Handler(ctx, loop.ToolContext{
		AccountID: "acct-acme",
		BotID:     "bot-atlas",
		RunID:     "run-r2-1",
		Call: ports.ToolCall{
			Name:      signin.ToolBrowserType,
			Arguments: json.RawMessage(`{"ref":"f-user","text":"alice@acme.test"}`),
		},
		Decision: ports.PolicyDecision{Outcome: ports.PolicyOutcomeAsk},
	})
	if err != nil || out.IsError {
		t.Fatalf("expected browser_type to succeed after approved PolicyOutcomeAsk, got out=%+v err=%v", out, err)
	}
	if len(sess.TypedCalls()) != 1 {
		t.Fatalf("expected 1 typed call after approved PolicyOutcomeAsk, got %d", len(sess.TypedCalls()))
	}

	reqOut, err := reqTool.Handler(ctx, loop.ToolContext{
		AccountID: "acct-acme",
		BotID:     "bot-atlas",
		RunID:     "run-r2-1",
		Call: ports.ToolCall{
			Name:      signin.ToolRequestSignIn,
			Arguments: json.RawMessage(`{"site":"app.acme.localtest.me"}`),
		},
		Decision: ports.PolicyDecision{Outcome: ports.PolicyOutcomeAsk},
	})
	// request_sign_in parks the run via park.ErrWaitUser on success (NOT ErrApprovalRequired).
	if !errors.Is(err, park.ErrWaitUser) {
		t.Fatalf("expected request_sign_in to park with park.ErrWaitUser after approved PolicyOutcomeAsk, got out=%+v err=%v", reqOut, err)
	}
}

// ---------------------------------------------------------------------------
// R2 Item 2: Vault credential typing succeeds after gated Ask approval
//            (and still enforces CEL Deny rules)
// ---------------------------------------------------------------------------

type modeAwareCredentialPolicy struct {
	denySite string
}

func (p modeAwareCredentialPolicy) Decide(_ context.Context, req ports.PolicyRequest) (ports.PolicyDecision, error) {
	if p.denySite != "" && strings.EqualFold(req.Site, p.denySite) {
		return ports.PolicyDecision{
			Outcome: ports.PolicyOutcomeDeny,
			Kind:    req.Kind,
			Reason:  "cel_deny_site",
			RuleID:  "deny-site",
		}, nil
	}
	if req.Mode == ports.PolicyModeFull {
		return ports.PolicyDecision{
			Outcome: ports.PolicyOutcomeAllow,
			Kind:    req.Kind,
			Reason:  "mode_full",
		}, nil
	}
	return ports.PolicyDecision{
		Outcome: ports.PolicyOutcomeAsk,
		Kind:    req.Kind,
		Reason:  "mode_ask",
	}, nil
}

func TestBRWSignin_Bugbot229_R2_2_VaultCredentialTypingAfterGatedAskApproval(t *testing.T) {
	ctx := ports.WithAccount(context.Background(), "acct-acme")
	clk := fakes.NewFakeClock(time.Date(2026, 7, 1, 12, 0, 0, 0, time.UTC))
	logger, _ := newCaptureLogger()

	t.Run("TypeSecret_vault_ref_after_gated_Ask_with_real_policyengine", func(t *testing.T) {
		// Real policyengine.New() with ZERO rules wired through signin.WrapVaultPolicy:
		// browser_type secret_ref always classifies as ActionKindCredentialChange
		// (AlwaysAsks) regardless of URL path, so unapproved calls fail closed and
		// human-approved Gated=true calls succeed while still enforcing hard blocks
		// and CEL Deny rules.
		pol := policyengine.New()
		vaultSvc := newTestVaultService(t, signin.WrapVaultPolicy(pol), nil, vault.NewScrubber(), clk, logger,
			struct{ id, acct, name string }{"bot-atlas", "acct-acme", "atlas"},
		)
		createGrantedVaultCred(t, ctx, vaultSvc, "crm_secret", ports.CredentialKindLogin,
			[]string{"https://crm.acme.localtest.me"}, []string{signin.ToolBrowserType},
			map[string]string{"password": "Vault-Gated-Pass-R2!"},
		)

		typer := signin.NewSecretTyper(signin.SecretTyperConfig{
			Policy: pol,
			Audit:  signin.NewMemoryAuditRecorder(),
			Vault:  vaultSvc,
			Clock:  clk,
		})
		sess := newFixtureSession("sess-r2-2a", "https://crm.acme.localtest.me/app")

		// Without Gated, PolicyModeAsk fails closed with ErrApprovalRequired.
		_, err := typer.TypeSecret(ctx, signin.Target{
			AccountID: "acct-acme",
			BotID:     "bot-atlas",
			RunID:     "run-r2-2a",
			Session:   sess,
			Mode:      ports.PolicyModeAsk,
			Gated:     false,
		}, signin.TypeSecretRequest{
			Ref:       "f-pass",
			SecretRef: "vault:crm_secret",
		})
		if !errors.Is(err, signin.ErrApprovalRequired) {
			t.Fatalf("expected ErrApprovalRequired without Gated, got %v", err)
		}

		// With Gated == true (human approved Ask) and Mode unset/Ask, vault resolution
		// MUST succeed instead of failing with vault.ErrPolicyDenied.
		res, err := typer.TypeSecret(ctx, signin.Target{
			AccountID: "acct-acme",
			BotID:     "bot-atlas",
			RunID:     "run-r2-2a",
			Session:   sess,
			Mode:      "", // unset Mode (e.g. from loop.ToolContext)
			Gated:     true,
		}, signin.TypeSecretRequest{
			Ref:       "f-pass",
			SecretRef: "vault:crm_secret",
		})
		if err != nil || !res.OK {
			t.Fatalf("expected TypeSecret vault: after gated Ask to succeed, got res=%+v err=%v", res, err)
		}
		if len(sess.TypedCalls()) != 1 || !sess.TypedCalls()[0].Secret || sess.TypedCalls()[0].Text != "Vault-Gated-Pass-R2!" {
			t.Fatalf("unexpected typed calls: %+v", sess.TypedCalls())
		}
	})

	t.Run("TypeSecret_vault_still_enforces_CEL_Deny_when_Gated", func(t *testing.T) {
		denyRules, err := cel.Compile([]cel.RuleSpec{
			{
				ID:    "deny-crm-vault",
				Scope: cel.ScopeOrg,
				When:  `action.tool == "browser_type" && action.site == "crm.acme.localtest.me"`,
				Then:  ports.PolicyOutcomeDeny,
			},
		})
		if err != nil {
			t.Fatalf("cel.Compile: %v", err)
		}
		// Outer typer policy allows via Ask+Gated, while vault's policy has a CEL Deny rule.
		vaultPol := policyengine.New(policyengine.WithRuleSet(denyRules))
		vaultSvc := newTestVaultService(t, signin.WrapVaultPolicy(vaultPol), nil, vault.NewScrubber(), clk, logger,
			struct{ id, acct, name string }{"bot-atlas", "acct-acme", "atlas"},
		)
		createGrantedVaultCred(t, ctx, vaultSvc, "denied_secret", ports.CredentialKindLogin,
			[]string{"https://crm.acme.localtest.me"}, []string{signin.ToolBrowserType},
			map[string]string{"password": "Never-Decrypt-Me!"},
		)

		typer := signin.NewSecretTyper(signin.SecretTyperConfig{
			Policy: policyengine.New(),
			Audit:  signin.NewMemoryAuditRecorder(),
			Vault:  vaultSvc,
			Clock:  clk,
		})
		sess := newFixtureSession("sess-r2-2b", "https://crm.acme.localtest.me/login")
		_, err = typer.TypeSecret(ctx, signin.Target{
			AccountID: "acct-acme",
			BotID:     "bot-atlas",
			RunID:     "run-r2-2b",
			Session:   sess,
			Mode:      ports.PolicyModeAsk,
			Gated:     true,
		}, signin.TypeSecretRequest{
			Ref:       "f-pass",
			SecretRef: "vault:denied_secret",
		})
		if !errors.Is(err, vault.ErrPolicyDenied) {
			t.Fatalf("expected vault.ErrPolicyDenied when vault CEL Deny matches even with Gated=true, got %v", err)
		}
		if len(sess.TypedCalls()) != 0 {
			t.Fatalf("expected 0 typed calls on CEL Deny, got %d", len(sess.TypedCalls()))
		}
	})

	t.Run("UseCredential_after_gated_Ask_succeeds_with_empty_mode_and_tainted_run", func(t *testing.T) {
		pol := modeAwareCredentialPolicy{denySite: "blocked.acme.localtest.me"}
		vaultSvc := newTestVaultService(t, pol, nil, vault.NewScrubber(), clk, logger,
			struct{ id, acct, name string }{"bot-atlas", "acct-acme", "atlas"},
		)
		cred := createGrantedVaultCred(t, ctx, vaultSvc, "portal_cred", ports.CredentialKindLogin,
			[]string{"https://portal.acme.localtest.me"}, []string{signin.ToolBrowserUseCredential},
			map[string]string{"username": "owner@acme.test", "password": "Portal-Cred-R2!"},
		)

		typer := signin.NewSecretTyper(signin.SecretTyperConfig{
			Policy: pol,
			Audit:  signin.NewMemoryAuditRecorder(),
			Vault:  vaultSvc,
			Clock:  clk,
		})
		sess := newFixtureSession("sess-r2-2c", "https://portal.acme.localtest.me/login")

		// Tainted run + empty Mode + Gated=true (human approved Ask card).
		res, err := typer.UseCredential(ctx, signin.Target{
			AccountID: "acct-acme",
			BotID:     "bot-atlas",
			RunID:     "run-r2-2c",
			Session:   sess,
			Mode:      "",
			Tainted:   true,
			Gated:     true,
		}, signin.UseCredentialRequest{
			CredentialID: cred.ID,
			Field:        signin.CredentialFieldPassword,
			Ref:          "f-pass",
		})
		if err != nil || !res.OK {
			t.Fatalf("expected UseCredential after gated Ask to succeed, got res=%+v err=%v", res, err)
		}
		if len(sess.TypedCalls()) != 1 || sess.TypedCalls()[0].Text != "Portal-Cred-R2!" {
			t.Fatalf("unexpected typed calls: %+v", sess.TypedCalls())
		}

		// Also verify real policyengine with GrantedOnKindCard rule on a tainted run:
		// taint escalates to Ask -> human approves (Gated=true) -> vault decrypt succeeds!
		grantPol := newGrantedPolicyEngine(t)
		grantVault := newTestVaultService(t, grantPol, nil, vault.NewScrubber(), clk, logger,
			struct{ id, acct, name string }{"bot-atlas", "acct-acme", "atlas"},
		)
		cred2 := createGrantedVaultCred(t, ctx, grantVault, "tainted_cred", ports.CredentialKindLogin,
			[]string{"https://portal.acme.localtest.me"}, []string{signin.ToolBrowserUseCredential},
			map[string]string{"password": "Tainted-Approved-R2!"},
		)
		typer2 := signin.NewSecretTyper(signin.SecretTyperConfig{
			Policy: grantPol,
			Audit:  signin.NewMemoryAuditRecorder(),
			Vault:  grantVault,
			Clock:  clk,
		})
		sess2 := newFixtureSession("sess-r2-2d", "https://portal.acme.localtest.me/login")
		res2, err := typer2.UseCredential(ctx, signin.Target{
			AccountID: "acct-acme",
			BotID:     "bot-atlas",
			RunID:     "run-r2-2d",
			Session:   sess2,
			Mode:      ports.PolicyModeAsk,
			Tainted:   true,
			Gated:     true,
		}, signin.UseCredentialRequest{
			CredentialID: cred2.ID,
			Field:        signin.CredentialFieldPassword,
			Ref:          "f-pass",
		})
		if err != nil || !res2.OK {
			t.Fatalf("expected tainted UseCredential after gated Ask to succeed with real policyengine, got res=%+v err=%v", res2, err)
		}
		if len(sess2.TypedCalls()) != 1 || sess2.TypedCalls()[0].Text != "Tainted-Approved-R2!" {
			t.Fatalf("unexpected typed calls on tainted approved run: %+v", sess2.TypedCalls())
		}
	})
}

// ---------------------------------------------------------------------------
// R2 Item 3: Rehydrated Finish and Cancel resume parked runs by WaitID
// ---------------------------------------------------------------------------

type waitIDResumer struct {
	mu      sync.Mutex
	byWait  map[string]string // waitID -> runID
	resumed []park.ResumeRequest
}

func newWaitIDResumer() *waitIDResumer {
	return &waitIDResumer{byWait: make(map[string]string)}
}

func (r *waitIDResumer) Park(runID, waitID string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.byWait[waitID] = runID
}

func (r *waitIDResumer) Resume(_ context.Context, req park.ResumeRequest) (*park.Result, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.resumed = append(r.resumed, req)
	runID, ok := r.byWait[req.WaitID]
	if !ok {
		return nil, ports.ErrNotFound
	}
	if req.RunID != "" && req.RunID != runID {
		return nil, ports.ErrNotFound
	}
	return &park.Result{
		RunID:  runID,
		Status: loop.StatusDone,
	}, nil
}

func (r *waitIDResumer) Calls() []park.ResumeRequest {
	r.mu.Lock()
	defer r.mu.Unlock()
	out := make([]park.ResumeRequest, len(r.resumed))
	copy(out, r.resumed)
	return out
}

func TestBRWSignin_Bugbot229_R2_3_RehydratedFinishAndCancelResumeParkedRuns(t *testing.T) {
	ctx := ports.WithAccount(context.Background(), "acct-acme")
	clk := fakes.NewFakeClock(time.Date(2026, 7, 1, 12, 0, 0, 0, time.UTC))
	compStore, brwStore, cipher := openSignInTestSQLite(t)

	t.Run("rehydrated_Finish_resumes_by_WaitID", func(t *testing.T) {
		resumer := newWaitIDResumer()
		mgr1 := signin.NewManager(signin.ManagerConfig{
			Policy:        policyengine.New(),
			Audit:         signin.NewMemoryAuditRecorder(),
			Store:         compStore.SignInRequests(),
			LiveViewStore: brwStore.SignInLiveViews(),
			Cipher:        cipher,
			Resumer:       resumer,
			Clock:         clk,
		})
		reqOut, err := mgr1.RequestSignIn(ctx, signin.RequestSignInInput{
			Target: signin.Target{
				AccountID: "acct-acme",
				BotID:     "bot-atlas",
				RunID:     "run-r2-3-fin",
				Mode:      ports.PolicyModeFull,
			},
			Site: "crm.acme.localtest.me",
		})
		if err != nil {
			t.Fatalf("RequestSignIn: %v", err)
		}
		if reqOut.Request.WaitID != reqOut.Request.ID || reqOut.WaitRequest.WaitID != reqOut.Request.ID {
			t.Fatalf("expected deterministic WaitID == Request.ID, got req=%q wait=%q id=%q",
				reqOut.Request.WaitID, reqOut.WaitRequest.WaitID, reqOut.Request.ID)
		}
		resumer.Park("run-r2-3-fin", reqOut.WaitRequest.WaitID)

		// Restarted manager with empty in-memory map.
		mgr2 := signin.NewManager(signin.ManagerConfig{
			Policy:        policyengine.New(),
			Audit:         signin.NewMemoryAuditRecorder(),
			Store:         compStore.SignInRequests(),
			LiveViewStore: brwStore.SignInLiveViews(),
			Cipher:        cipher,
			Resumer:       resumer,
			Clock:         clk,
		})
		fin, err := mgr2.Finish(ctx, signin.FinishInput{
			RequestID:  reqOut.Request.ID,
			AnsweredBy: "user:owner",
			Origin:     "user",
		})
		if err != nil {
			t.Fatalf("mgr2.Finish: %v", err)
		}
		if fin.Resume == nil || fin.Resume.RunID != "run-r2-3-fin" {
			t.Fatalf("expected rehydrated Finish to resume parked run run-r2-3-fin, got %+v", fin.Resume)
		}
		if fin.Request.RunID != "run-r2-3-fin" {
			t.Fatalf("expected resumed RunID backfilled onto Request, got %q", fin.Request.RunID)
		}
		calls := resumer.Calls()
		if len(calls) != 1 || calls[0].WaitID != reqOut.Request.ID || calls[0].RunID != "" {
			t.Fatalf("expected 1 Resume call by WaitID with empty RunID, got %+v", calls)
		}
	})

	t.Run("rehydrated_Cancel_resumes_by_WaitID_and_suppresses_retries", func(t *testing.T) {
		resumer := newWaitIDResumer()
		mgr1 := signin.NewManager(signin.ManagerConfig{
			Policy:        policyengine.New(),
			Audit:         signin.NewMemoryAuditRecorder(),
			Store:         compStore.SignInRequests(),
			LiveViewStore: brwStore.SignInLiveViews(),
			Cipher:        cipher,
			Resumer:       resumer,
			Clock:         clk,
		})
		reqOut, err := mgr1.RequestSignIn(ctx, signin.RequestSignInInput{
			Target: signin.Target{
				AccountID: "acct-acme",
				BotID:     "bot-atlas",
				RunID:     "run-r2-3-can",
				Mode:      ports.PolicyModeFull,
			},
			Site: "billing.acme.localtest.me",
		})
		if err != nil {
			t.Fatalf("RequestSignIn: %v", err)
		}
		resumer.Park("run-r2-3-can", reqOut.WaitRequest.WaitID)

		mgr2 := signin.NewManager(signin.ManagerConfig{
			Policy:        policyengine.New(),
			Audit:         signin.NewMemoryAuditRecorder(),
			Store:         compStore.SignInRequests(),
			LiveViewStore: brwStore.SignInLiveViews(),
			Cipher:        cipher,
			Resumer:       resumer,
			Clock:         clk,
		})
		can, err := mgr2.Cancel(ctx, signin.CancelInput{
			RequestID:  reqOut.Request.ID,
			AnsweredBy: "user:owner",
			Origin:     "user",
		})
		if err != nil {
			t.Fatalf("mgr2.Cancel: %v", err)
		}
		if can.Resume == nil || can.Resume.RunID != "run-r2-3-can" {
			t.Fatalf("expected rehydrated Cancel to resume parked run run-r2-3-can, got %+v", can.Resume)
		}
		calls := resumer.Calls()
		if len(calls) != 1 || calls[0].WaitID != reqOut.Request.ID || calls[0].User == nil || !calls[0].User.Cancelled {
			t.Fatalf("expected 1 Cancel Resume call by WaitID, got %+v", calls)
		}

		// Per-run cancel guard must also be populated using the resumed RunID.
		retryRes, err := mgr2.RequestSignIn(ctx, signin.RequestSignInInput{
			Target: signin.Target{
				AccountID: "acct-acme",
				BotID:     "bot-atlas",
				RunID:     "run-r2-3-can",
				Mode:      ports.PolicyModeFull,
			},
			Site: "billing.acme.localtest.me",
		})
		if err != nil || !retryRes.RetrySuppressed {
			t.Fatalf("expected RetrySuppressed=true after rehydrated Cancel, got res=%+v err=%v", retryRes, err)
		}
	})

	t.Run("standalone_non_parked_request_succeeds_without_checkpoint", func(t *testing.T) {
		resumer := newWaitIDResumer() // no checkpoint parked
		mgr1 := signin.NewManager(signin.ManagerConfig{
			Policy:  policyengine.New(),
			Audit:   signin.NewMemoryAuditRecorder(),
			Store:   compStore.SignInRequests(),
			Resumer: resumer,
			Clock:   clk,
		})
		reqOut, err := mgr1.RequestSignIn(ctx, signin.RequestSignInInput{
			Target: signin.Target{
				AccountID: "acct-acme",
				BotID:     "bot-atlas",
				RunID:     "", // standalone sign-in request without run
				Mode:      ports.PolicyModeFull,
			},
			Site: "standalone.acme.localtest.me",
		})
		if err != nil {
			t.Fatalf("RequestSignIn standalone: %v", err)
		}

		// Rehydrate and finish cleanly even though park.Manager returns ErrNotFound.
		mgr2 := signin.NewManager(signin.ManagerConfig{
			Policy:  policyengine.New(),
			Audit:   signin.NewMemoryAuditRecorder(),
			Store:   compStore.SignInRequests(),
			Resumer: resumer,
			Clock:   clk,
		})
		fin, err := mgr2.Finish(ctx, signin.FinishInput{
			RequestID:  reqOut.Request.ID,
			AnsweredBy: "user:owner",
			Origin:     "user",
		})
		if err != nil {
			t.Fatalf("expected standalone rehydrated Finish to ignore ErrNotFound, got %v", err)
		}
		if fin.Resume != nil || fin.Request.Status != signin.StatusFinished {
			t.Fatalf("expected nil Resume and finished status, got res=%+v", fin)
		}
	})

	t.Run("rehydrated_Finish_fails_closed_when_Resumer_nil", func(t *testing.T) {
		mgr1 := signin.NewManager(signin.ManagerConfig{
			Policy:  policyengine.New(),
			Audit:   signin.NewMemoryAuditRecorder(),
			Store:   compStore.SignInRequests(),
			Resumer: newFakeParkResumer(),
			Clock:   clk,
		})
		reqOut, err := mgr1.RequestSignIn(ctx, signin.RequestSignInInput{
			Target: signin.Target{
				AccountID: "acct-acme",
				BotID:     "bot-atlas",
				RunID:     "run-r2-3-nil",
				Mode:      ports.PolicyModeFull,
			},
			Site: "nilres.acme.localtest.me",
		})
		if err != nil {
			t.Fatalf("RequestSignIn: %v", err)
		}
		mgrNoResumer := signin.NewManager(signin.ManagerConfig{
			Policy:  policyengine.New(),
			Audit:   signin.NewMemoryAuditRecorder(),
			Store:   compStore.SignInRequests(),
			Resumer: nil,
			Clock:   clk,
		})
		_, err = mgrNoResumer.Finish(ctx, signin.FinishInput{
			RequestID:  reqOut.Request.ID,
			AnsweredBy: "user:owner",
			Origin:     "user",
		})
		if !errors.Is(err, ports.ErrProviderUnavailable) {
			t.Fatalf("expected ErrProviderUnavailable for rehydrated Finish with nil Resumer, got %v", err)
		}
	})
}

// ---------------------------------------------------------------------------
// R2 Item 4: Rehydration preserves RemoteContextID / RemoteSessionID for Live View
// ---------------------------------------------------------------------------

func TestBRWSignin_Bugbot229_R2_4_RehydrationPreservesRemoteContextForProviderLiveView(t *testing.T) {
	acctID := computers.NewULID()
	botID := computers.NewULID()
	runID := computers.NewULID()
	backendID := computers.NewULID()
	ctx := ports.WithAccount(context.Background(), acctID)
	clk := fakes.NewFakeClock(time.Date(2026, 7, 1, 12, 0, 0, 0, time.UTC))
	compStore, brwStore, cipher := openSignInTestSQLite(t)

	// Seed bot row so browser_sessions foreign/tenant ownership check succeeds.
	if err := brwStore.DB().Exec(
		`INSERT INTO bots (id, account_id, name, instructions, models, placement, approval_mode, memory_on, version, created_at) VALUES (?, ?, 'atlas', 'ops', '{}', 'cloud', 'full', 1, 1, ?)`,
		botID, acctID, clk.Now().Format(time.RFC3339),
	).Error; err != nil {
		t.Fatalf("seed bots: %v", err)
	}

	if err := brwStore.Backends().Put(ctx, ports.BrowserBackendConfig{
		ID:      backendID,
		Name:    "Browserbase R2-4",
		Kind:    ports.BrowserBackendBrowserbaseMCP,
		RunsOn:  ports.BrowserRunsOnGateway,
		Enabled: true,
	}); err != nil {
		t.Fatalf("seed browser_backends: %v", err)
	}

	const (
		remoteSessID = "bb-sess-r2-4"
		remoteCtxID  = "ctx-r2-4-persisted"
		lvURL        = "https://live.browserbase.localtest.me/v/tok_r2_4_secret"
	)

	sess := newCustomTabsSession(
		"sess-r2-4",
		ports.BrowserBackendBrowserbaseMCP,
		[]ports.BrowserTab{{ID: "t1", URL: "https://cloud.acme.localtest.me/login", Active: true}},
		ports.LiveViewHandoff{
			Mode:            ports.LiveViewModeProviderLiveView,
			BackendKind:     ports.BrowserBackendBrowserbaseMCP,
			URL:             lvURL,
			ExpiresAt:       clk.Now().Add(15 * time.Minute),
			RemoteSessionID: remoteSessID,
			RemoteContextID: remoteCtxID,
		},
	)

	mgr1 := signin.NewManager(signin.ManagerConfig{
		Policy:              policyengine.New(),
		Audit:               signin.NewMemoryAuditRecorder(),
		Store:               compStore.SignInRequests(),
		LiveViewStore:       brwStore.SignInLiveViews(),
		SessionContextStore: brwStore.Sessions(),
		Cipher:              cipher,
		Resumer:             newFakeParkResumer(),
		Clock:               clk,
	})
	reqOut, err := mgr1.RequestSignIn(ctx, signin.RequestSignInInput{
		Target: signin.Target{
			AccountID:   acctID,
			BotID:       botID,
			RunID:       runID,
			Session:     sess,
			BackendKind: ports.BrowserBackendBrowserbaseMCP,
			BackendID:   backendID,
			Mode:        ports.PolicyModeFull,
		},
		Site:        "cloud.acme.localtest.me",
		HandoffMode: ports.LiveViewModeProviderLiveView,
	})
	if err != nil {
		t.Fatalf("mgr1.RequestSignIn: %v", err)
	}

	// Simulate hugod restart: fresh Manager pointing at the same SQLite stores.
	var capturedResume signin.ResumeSessionRequest
	sessionResumerCalled := false
	mgr2 := signin.NewManager(signin.ManagerConfig{
		Policy:              policyengine.New(),
		Audit:               signin.NewMemoryAuditRecorder(),
		Store:               compStore.SignInRequests(),
		LiveViewStore:       brwStore.SignInLiveViews(),
		SessionContextStore: brwStore.Sessions(),
		Cipher:              cipher,
		Resumer:             newFakeParkResumer(),
		Clock:               clk,
		SessionResumer: func(_ context.Context, rReq signin.ResumeSessionRequest) (ports.BrowserSession, error) {
			sessionResumerCalled = true
			capturedResume = rReq
			return sess, nil
		},
	})

	// Get and List must both hydrate RemoteContextID, RemoteSessionID, and BackendID.
	got, err := mgr2.Get(ctx, reqOut.Request.ID)
	if err != nil {
		t.Fatalf("mgr2.Get: %v", err)
	}
	if got.RemoteContextID != remoteCtxID || got.RemoteSessionID != remoteSessID || got.BackendID != backendID {
		t.Fatalf("mgr2.Get dropped remote context: got ctx=%q sess=%q backend=%q",
			got.RemoteContextID, got.RemoteSessionID, got.BackendID)
	}

	listed, err := mgr2.List(ctx, botID)
	if err != nil || len(listed) != 1 {
		t.Fatalf("mgr2.List: len=%d err=%v", len(listed), err)
	}
	if listed[0].RemoteContextID != remoteCtxID || listed[0].RemoteSessionID != remoteSessID || listed[0].BackendID != backendID {
		t.Fatalf("mgr2.List dropped remote context: got ctx=%q sess=%q backend=%q",
			listed[0].RemoteContextID, listed[0].RemoteSessionID, listed[0].BackendID)
	}

	// Finish on restarted manager must invoke SessionResumer with the restored RemoteContextID!
	fin, err := mgr2.Finish(ctx, signin.FinishInput{
		RequestID:  reqOut.Request.ID,
		AnsweredBy: "user:owner",
		Origin:     "user",
	})
	if err != nil {
		t.Fatalf("mgr2.Finish: %v", err)
	}
	if !sessionResumerCalled {
		t.Fatalf("expected SessionResumer to be invoked on rehydrated provider_live_view Finish")
	}
	if capturedResume.RemoteContextID != remoteCtxID || capturedResume.RemoteSessionID != remoteSessID || capturedResume.BackendID != backendID {
		t.Fatalf("SessionResumer received wrong context: %+v", capturedResume)
	}
	if fin.RemoteContextID != remoteCtxID {
		t.Fatalf("Finish result RemoteContextID = %q, want %q", fin.RemoteContextID, remoteCtxID)
	}
}

// ---------------------------------------------------------------------------
// R2 Item 5: Post-restart TakeOver adopts rehydrated taken_over request
// ---------------------------------------------------------------------------

func TestBRWSignin_Bugbot229_R2_5_PostRestartTakeOverAdoptsTakenOverRequest(t *testing.T) {
	ctx := ports.WithAccount(context.Background(), "acct-acme")
	clk := fakes.NewFakeClock(time.Date(2026, 7, 1, 12, 0, 0, 0, time.UTC))
	compStore, brwStore, cipher := openSignInTestSQLite(t)

	const lvURL = "https://live.browserbase.localtest.me/v/tok_r2_5_recover"
	sess := newCustomTabsSession(
		"sess-r2-5",
		ports.BrowserBackendBrowserbaseMCP,
		[]ports.BrowserTab{{ID: "t1", URL: "https://erp.acme.localtest.me/login", Active: true}},
		ports.LiveViewHandoff{
			Mode:        ports.LiveViewModeProviderLiveView,
			BackendKind: ports.BrowserBackendBrowserbaseMCP,
			URL:         lvURL,
			ExpiresAt:   clk.Now().Add(15 * time.Minute),
		},
	)

	mgr1 := signin.NewManager(signin.ManagerConfig{
		Policy:        policyengine.New(),
		Audit:         signin.NewMemoryAuditRecorder(),
		Store:         compStore.SignInRequests(),
		LiveViewStore: brwStore.SignInLiveViews(),
		Cipher:        cipher,
		Resumer:       newFakeParkResumer(),
		Clock:         clk,
	})
	reqOut, err := mgr1.RequestSignIn(ctx, signin.RequestSignInInput{
		Target: signin.Target{
			AccountID:   "acct-acme",
			BotID:       "bot-atlas",
			RunID:       "run-r2-5",
			Session:     sess,
			BackendKind: ports.BrowserBackendBrowserbaseMCP,
			Mode:        ports.PolicyModeFull,
		},
		Site:        "erp.acme.localtest.me",
		HandoffMode: ports.LiveViewModeProviderLiveView,
	})
	if err != nil {
		t.Fatalf("mgr1.RequestSignIn: %v", err)
	}
	to1, err := mgr1.TakeOver(ctx, signin.TakeOverInput{
		RequestID:      reqOut.Request.ID,
		Actor:          "user:owner",
		Origin:         "user",
		IdempotencyKey: "tk-pre-restart",
	})
	if err != nil || to1.LiveView == nil || to1.LiveView.URL != lvURL {
		t.Fatalf("mgr1.TakeOver: res=%+v err=%v", to1, err)
	}

	// Simulate hugod restart: SQLite row has status = taken_over, TakenOverBy is empty in DB.
	mgr2 := signin.NewManager(signin.ManagerConfig{
		Policy:        policyengine.New(),
		Audit:         signin.NewMemoryAuditRecorder(),
		Store:         compStore.SignInRequests(),
		LiveViewStore: brwStore.SignInLiveViews(),
		Cipher:        cipher,
		Resumer:       newFakeParkResumer(),
		Clock:         clk,
	})

	// Same-account human adopts the rehydrated taken_over row and recovers live_view_url!
	to2, err := mgr2.TakeOver(ctx, signin.TakeOverInput{
		RequestID:      reqOut.Request.ID,
		Actor:          "user:owner",
		Origin:         "user",
		IdempotencyKey: "tk-post-restart",
	})
	if err != nil {
		t.Fatalf("mgr2.TakeOver post-restart recovery failed: %v", err)
	}
	if to2.LiveView == nil || to2.LiveView.URL != lvURL {
		t.Fatalf("expected decrypted live_view_url %q after restart, got %+v", lvURL, to2.LiveView)
	}
	if to2.Request.TakenOverBy != "user:owner" {
		t.Fatalf("expected TakenOverBy adopted as user:owner, got %q", to2.Request.TakenOverBy)
	}

	// Once adopted in memory, a different actor cannot hijack the taken_over request.
	_, err = mgr2.TakeOver(ctx, signin.TakeOverInput{
		RequestID:      reqOut.Request.ID,
		Actor:          "user:other",
		Origin:         "user",
		IdempotencyKey: "tk-hijack",
	})
	if !errors.Is(err, signin.ErrRequestAlreadyResolved) {
		t.Fatalf("expected ErrRequestAlreadyResolved for different actor after adoption, got %v", err)
	}

	// Cross-tenant recovery remains blocked with ErrNotFound.
	otherCtx := ports.WithAccount(context.Background(), "acct-beta")
	_, err = mgr2.TakeOver(otherCtx, signin.TakeOverInput{
		RequestID: reqOut.Request.ID,
		Actor:     "user:beta",
		Origin:    "user",
	})
	if !errors.Is(err, ports.ErrNotFound) {
		t.Fatalf("expected ErrNotFound cross-tenant TakeOver, got %v", err)
	}
}

// ---------------------------------------------------------------------------
// R2 Item 6: Concurrent idempotent create avoids phantom cancelled rows, and
//            orphan cleanup succeeds even when caller ctx is cancelled
// ---------------------------------------------------------------------------

type slowCountingSignInStore struct {
	inner    signin.SignInStore
	putCalls atomic.Int32
	putDelay time.Duration
}

func (s *slowCountingSignInStore) Get(ctx context.Context, id string) (computers.SignInRequest, error) {
	return s.inner.Get(ctx, id)
}

func (s *slowCountingSignInStore) List(ctx context.Context, opts ports.ListOpts) (ports.Page[computers.SignInRequest], error) {
	return s.inner.List(ctx, opts)
}

func (s *slowCountingSignInStore) Put(ctx context.Context, item computers.SignInRequest) error {
	s.putCalls.Add(1)
	if s.putDelay > 0 {
		time.Sleep(s.putDelay)
	}
	return s.inner.Put(ctx, item)
}

func (s *slowCountingSignInStore) UpdateStatus(ctx context.Context, id, status string) error {
	return s.inner.UpdateStatus(ctx, id, status)
}

type cancelCallerLiveViewStore struct {
	cancel context.CancelFunc
}

func (s *cancelCallerLiveViewStore) SetLiveViewHandoff(ctx context.Context, _ string, _ ports.LiveViewHandoff) error {
	if s.cancel != nil {
		s.cancel()
	}
	return ctx.Err()
}

func (s *cancelCallerLiveViewStore) GetLiveViewHandoff(_ context.Context, _ string, _ bool) (ports.LiveViewHandoff, error) {
	return ports.LiveViewHandoff{}, ports.ErrNotFound
}

func TestBRWSignin_Bugbot229_R2_6_IdempotentCreateSerializesAndOrphanCleanupSurvivesCancel(t *testing.T) {
	t.Run("concurrent_idempotent_RequestSignIn_writes_single_store_row", func(t *testing.T) {
		ctx := ports.WithAccount(context.Background(), "acct-acme")
		compStore, _, _ := openSignInTestSQLite(t)
		counting := &slowCountingSignInStore{
			inner:    compStore.SignInRequests(),
			putDelay: 15 * time.Millisecond,
		}
		mgr := signin.NewManager(signin.ManagerConfig{
			Policy:  policyengine.New(),
			Audit:   signin.NewMemoryAuditRecorder(),
			Store:   counting,
			Resumer: newFakeParkResumer(),
		})

		const workers = 16
		ids := make([]string, workers)
		errs := make([]error, workers)
		var wg sync.WaitGroup
		wg.Add(workers)
		for i := range workers {
			go func(idx int) {
				defer wg.Done()
				res, err := mgr.RequestSignIn(ctx, signin.RequestSignInInput{
					Target: signin.Target{
						AccountID: "acct-acme",
						BotID:     "bot-atlas",
						RunID:     "run-r2-6-race",
						Mode:      ports.PolicyModeFull,
					},
					Site:           "race.acme.localtest.me",
					IdempotencyKey: "idem-r2-6",
				})
				if err != nil {
					errs[idx] = err
					return
				}
				ids[idx] = res.Request.ID
			}(i)
		}
		wg.Wait()

		for i, err := range errs {
			if err != nil {
				t.Fatalf("worker %d failed: %v", i, err)
			}
			if ids[i] == "" || ids[i] != ids[0] {
				t.Fatalf("worker %d got ID %q, want %q", i, ids[i], ids[0])
			}
		}
		if gotPuts := counting.putCalls.Load(); gotPuts != 1 {
			t.Fatalf("expected exactly 1 store.Put call across %d concurrent idempotent callers, got %d", workers, gotPuts)
		}
		page, err := compStore.SignInRequests().List(ctx, ports.ListOpts{Limit: ports.MaxPageLimit})
		if err != nil {
			t.Fatalf("store.List: %v", err)
		}
		if len(page.Items) != 1 || page.Items[0].Status != signin.StatusOpen {
			t.Fatalf("expected exactly 1 open row in SQLite (zero phantom cancelled rows), got %+v", page.Items)
		}
	})

	t.Run("cancelOrphanRow_cancels_persisted_row_even_on_cancelled_caller_ctx", func(t *testing.T) {
		baseCtx := ports.WithAccount(context.Background(), "acct-acme")
		callerCtx, cancel := context.WithCancel(baseCtx)
		defer cancel()

		compStore, _, cipher := openSignInTestSQLite(t)
		clk := fakes.NewFakeClock(time.Date(2026, 7, 1, 12, 0, 0, 0, time.UTC))
		sess := newCustomTabsSession(
			"sess-r2-6b",
			ports.BrowserBackendBrowserbaseMCP,
			[]ports.BrowserTab{{ID: "t1", URL: "https://orphan.acme.localtest.me/login", Active: true}},
			ports.LiveViewHandoff{
				Mode:        ports.LiveViewModeProviderLiveView,
				BackendKind: ports.BrowserBackendBrowserbaseMCP,
				URL:         "https://live.browserbase.localtest.me/v/tok_r2_6_orphan",
				ExpiresAt:   clk.Now().Add(10 * time.Minute),
			},
		)

		mgr := signin.NewManager(signin.ManagerConfig{
			Policy:        policyengine.New(),
			Audit:         signin.NewMemoryAuditRecorder(),
			Store:         compStore.SignInRequests(),
			LiveViewStore: &cancelCallerLiveViewStore{cancel: cancel},
			Cipher:        cipher,
			Resumer:       newFakeParkResumer(),
			Clock:         clk,
		})

		_, err := mgr.RequestSignIn(callerCtx, signin.RequestSignInInput{
			Target: signin.Target{
				AccountID:   "acct-acme",
				BotID:       "bot-atlas",
				RunID:       "run-r2-6-cancel",
				Session:     sess,
				BackendKind: ports.BrowserBackendBrowserbaseMCP,
				Mode:        ports.PolicyModeFull,
			},
			Site:        "orphan.acme.localtest.me",
			HandoffMode: ports.LiveViewModeProviderLiveView,
		})
		if err == nil {
			t.Fatalf("expected error when SetLiveViewHandoff cancels caller ctx")
		}

		// Verify the row written by store.Put was transitioned to cancelled (NOT left open).
		page, err := compStore.SignInRequests().List(baseCtx, ports.ListOpts{Limit: ports.MaxPageLimit})
		if err != nil {
			t.Fatalf("store.List: %v", err)
		}
		if len(page.Items) != 1 {
			t.Fatalf("expected 1 persisted row, got %d", len(page.Items))
		}
		if page.Items[0].Status != signin.StatusCancelled {
			t.Fatalf("expected orphan row status %q after caller ctx cancellation, got %q",
				signin.StatusCancelled, page.Items[0].Status)
		}
	})
}

// ---------------------------------------------------------------------------
// R2 Item 7: fromStoreSignInRequest does not double-prefix scheme on URL sites
// ---------------------------------------------------------------------------

func TestBRWSignin_Bugbot229_R2_7_FromStoreSiteOriginHandlesFullURLs(t *testing.T) {
	ctx := ports.WithAccount(context.Background(), "acct-acme")
	clk := fakes.NewFakeClock(time.Date(2026, 7, 1, 12, 0, 0, 0, time.UTC))
	compStore, _, _ := openSignInTestSQLite(t)

	cases := []struct {
		name       string
		storedSite string
		wantOrigin string
	}{
		{
			name:       "https_url_with_path_and_query",
			storedSite: "https://app.example.com/login?next=/dashboard",
			wantOrigin: "https://app.example.com",
		},
		{
			name:       "http_url_with_port",
			storedSite: "http://127.0.0.1:8080/signin",
			wantOrigin: "http://127.0.0.1:8080",
		},
		{
			name:       "uppercase_https_with_default_port",
			storedSite: "HTTPS://APP.EXAMPLE.COM:443/auth",
			wantOrigin: "https://app.example.com",
		},
		{
			name:       "bare_hostname",
			storedSite: "plain.example.com",
			wantOrigin: "https://plain.example.com",
		},
	}

	mgr := signin.NewManager(signin.ManagerConfig{
		Policy:  policyengine.New(),
		Audit:   signin.NewMemoryAuditRecorder(),
		Store:   compStore.SignInRequests(),
		Resumer: newFakeParkResumer(),
		Clock:   clk,
	})

	idToWant := make(map[string]string, len(cases))
	for _, tc := range cases {
		id := computers.NewULID()
		reason := "Sign in"
		if err := compStore.SignInRequests().Put(ctx, computers.SignInRequest{
			ID:         id,
			AccountID:  "acct-acme",
			BotID:      "bot-atlas",
			ComputerID: "comp-r2-7",
			Site:       tc.storedSite,
			Reason:     &reason,
			Status:     signin.StatusOpen,
			CreatedAt:  clk.Now(),
		}); err != nil {
			t.Fatalf("Put(%s): %v", tc.name, err)
		}
		idToWant[id] = tc.wantOrigin

		got, err := mgr.Get(ctx, id)
		if err != nil {
			t.Fatalf("mgr.Get(%s): %v", tc.name, err)
		}
		if got.SiteOrigin != tc.wantOrigin {
			t.Fatalf("mgr.Get(%s) SiteOrigin = %q, want %q", tc.name, got.SiteOrigin, tc.wantOrigin)
		}
	}

	listed, err := mgr.List(ctx, "bot-atlas")
	if err != nil {
		t.Fatalf("mgr.List: %v", err)
	}
	if len(listed) != len(cases) {
		t.Fatalf("mgr.List returned %d items, want %d", len(listed), len(cases))
	}
	for _, item := range listed {
		want := idToWant[item.ID]
		if item.SiteOrigin != want {
			t.Fatalf("mgr.List item %s SiteOrigin = %q, want %q", item.ID, item.SiteOrigin, want)
		}
	}
}

// ---------------------------------------------------------------------------
// R3: Production-wired real policyengine.Engine + taint.Tracker / taint.Guard +
//     CEL Ask/Deny rules + one-time UseCredential approval paired with real
//     vault.Service via signin.WrapVaultPolicy
// ---------------------------------------------------------------------------

func TestBRWSignin_Bugbot229_R3_ProductionPolicyEngineAndVaultGatedAsk(t *testing.T) {
	ctx := ports.WithAccount(context.Background(), "acct-acme")
	clk := fakes.NewFakeClock(time.Date(2026, 7, 1, 13, 0, 0, 0, time.UTC))
	logger, _ := newCaptureLogger()

	if signin.WrapVaultPolicy(nil) != nil {
		t.Fatalf("expected WrapVaultPolicy(nil) == nil")
	}

	t.Run("a_UseCredential_one_time_approval_without_GrantedOnKindCard", func(t *testing.T) {
		// Real policyengine.New() with ZERO pre-stored GrantedOnKindCard rules:
		// browser_use_credential always classifies as KindCredential (AlwaysAsks).
		_, db := openMigratedBotSQLite(t)
		chain, auditRec := openAuditChainAndRecorder(t, db, clk)
		pol := policyengine.New()
		vaultSvc := newTestVaultService(t, signin.WrapVaultPolicy(pol), auditRec, vault.NewScrubber(), clk, logger,
			struct{ id, acct, name string }{"bot-atlas", "acct-acme", "atlas"},
		)
		cred := createGrantedVaultCred(t, ctx, vaultSvc, "onetime_login", ports.CredentialKindLogin,
			[]string{"https://onetime.acme.localtest.me"}, []string{signin.ToolBrowserUseCredential},
			map[string]string{"username": "owner@acme.test", "password": "OneTime-UseCred-R3!"},
		)
		typer := signin.NewSecretTyper(signin.SecretTyperConfig{
			Policy: pol,
			Audit:  signin.NewAuditChainAdapter(chain, clk),
			Vault:  vaultSvc,
			Clock:  clk,
		})
		sess := newFixtureSession("sess-r3-a", "https://onetime.acme.localtest.me/login")

		// Unapproved Ask (Gated == false) fails closed BEFORE vault decryption.
		if _, err := typer.UseCredential(ctx, signin.Target{
			AccountID: "acct-acme",
			BotID:     "bot-atlas",
			RunID:     "run-r3-a",
			Session:   sess,
			Mode:      ports.PolicyModeFull,
			Gated:     false,
		}, signin.UseCredentialRequest{
			CredentialID: cred.ID,
			Field:        signin.CredentialFieldPassword,
			Ref:          "f-pass",
		}); !errors.Is(err, signin.ErrApprovalRequired) {
			t.Fatalf("expected ErrApprovalRequired when Gated=false, got %v", err)
		}
		if len(sess.TypedCalls()) != 0 {
			t.Fatalf("expected 0 typed calls when Gated=false, got %d", len(sess.TypedCalls()))
		}

		// Direct vault call without SecretTyper's approved-ask grant STILL fails closed.
		directCtx := vault.WithPolicyContext(vault.WithRunID(ctx, "run-r3-a"), vault.PolicyContext{
			RunID: "run-r3-a",
			Mode:  ports.PolicyModeFull,
			Kind:  ports.ActionKindChange,
		})
		if _, err := vaultSvc.ResolveForAction(directCtx, ports.ResolveCredentialRequest{
			CredentialID: cred.ID,
			BotID:        "bot-atlas",
			Tool:         signin.ToolBrowserUseCredential,
			Origin:       "https://onetime.acme.localtest.me/login",
		}); !errors.Is(err, vault.ErrPolicyDenied) {
			t.Fatalf("expected direct vault.ResolveForAction to fail closed with vault.ErrPolicyDenied, got %v", err)
		}

		// One-time human approval (Gated == true) succeeds end-to-end through real
		// policyengine.Engine + real vault.Service and preserves RunID in vault audit.
		res, err := typer.UseCredential(ctx, signin.Target{
			AccountID: "acct-acme",
			BotID:     "bot-atlas",
			RunID:     "run-r3-a",
			Session:   sess,
			Mode:      ports.PolicyModeAsk,
			Gated:     true,
		}, signin.UseCredentialRequest{
			CredentialID: cred.ID,
			Field:        signin.CredentialFieldPassword,
			Ref:          "f-pass",
		})
		if err != nil || !res.OK {
			t.Fatalf("expected one-time gated UseCredential to succeed, got res=%+v err=%v", res, err)
		}
		if len(sess.TypedCalls()) != 1 || !sess.TypedCalls()[0].Secret || sess.TypedCalls()[0].Text != "OneTime-UseCred-R3!" {
			t.Fatalf("unexpected typed calls: %+v", sess.TypedCalls())
		}
		var allowCount int
		if err := db.QueryRowContext(ctx,
			`SELECT COUNT(*) FROM audit_events WHERE account_id = ? AND action = ? AND outcome = 'allow' AND run_id = ?`,
			"acct-acme", "vault.resolve:"+signin.ToolBrowserUseCredential, "run-r3-a",
		).Scan(&allowCount); err != nil {
			t.Fatalf("query audit_events: %v", err)
		}
		if allowCount != 1 {
			t.Fatalf("expected 1 vault.resolve:%s allow audit row with run_id=run-r3-a, got %d", signin.ToolBrowserUseCredential, allowCount)
		}
		if err := chain.Verify(ctx, "acct-acme"); err != nil {
			t.Fatalf("audit chain verify failed: %v", err)
		}
	})

	t.Run("b_CEL_Ask_rule_ahead_of_Mode_for_TypeSecret_and_UseCredential", func(t *testing.T) {
		// Even with a GrantedOnKindCard allow rule + PolicyModeFull, a matching
		// CEL Ask rule is evaluated at Step 3 ahead of Mode and returns Ask.
		rs, err := cel.Compile([]cel.RuleSpec{
			{
				ID:                "grant-cred-kind",
				Scope:             cel.ScopeOrg,
				When:              `action.kind == "credential_change"`,
				Then:              ports.PolicyOutcomeAllow,
				GrantedOnKindCard: true,
			},
			{
				ID:    "cel-ask-site",
				Scope: cel.ScopeOrg,
				When:  `action.site == "askrule.acme.localtest.me"`,
				Then:  ports.PolicyOutcomeAsk,
			},
		})
		if err != nil {
			t.Fatalf("cel.Compile: %v", err)
		}
		pol := policyengine.New(policyengine.WithRuleSet(rs))
		vaultSvc := newTestVaultService(t, signin.WrapVaultPolicy(pol), nil, vault.NewScrubber(), clk, logger,
			struct{ id, acct, name string }{"bot-atlas", "acct-acme", "atlas"},
		)
		cred := createGrantedVaultCred(t, ctx, vaultSvc, "cel_ask_secret", ports.CredentialKindLogin,
			[]string{"https://askrule.acme.localtest.me"},
			[]string{signin.ToolBrowserType, signin.ToolBrowserUseCredential},
			map[string]string{"password": "CEL-Ask-Approved-R3!"},
		)
		typer := signin.NewSecretTyper(signin.SecretTyperConfig{
			Policy: pol,
			Audit:  signin.NewMemoryAuditRecorder(),
			Vault:  vaultSvc,
			Clock:  clk,
		})
		sess := newFixtureSession("sess-r3-b", "https://askrule.acme.localtest.me/login")

		// TypeSecret (vault:) without Gated fails closed.
		if _, err := typer.TypeSecret(ctx, signin.Target{
			AccountID: "acct-acme",
			BotID:     "bot-atlas",
			RunID:     "run-r3-b",
			Session:   sess,
			Mode:      ports.PolicyModeFull,
			Gated:     false,
		}, signin.TypeSecretRequest{
			Ref:       "f-pass",
			SecretRef: "vault:cel_ask_secret",
		}); !errors.Is(err, signin.ErrApprovalRequired) {
			t.Fatalf("expected TypeSecret ErrApprovalRequired under CEL Ask when Gated=false, got %v", err)
		}

		// TypeSecret (vault:) with Gated=true succeeds through real vault.Service.
		if res, err := typer.TypeSecret(ctx, signin.Target{
			AccountID: "acct-acme",
			BotID:     "bot-atlas",
			RunID:     "run-r3-b",
			Session:   sess,
			Mode:      ports.PolicyModeFull,
			Gated:     true,
		}, signin.TypeSecretRequest{
			Ref:       "f-pass",
			SecretRef: "vault:cel_ask_secret",
		}); err != nil || !res.OK {
			t.Fatalf("expected TypeSecret vault: under CEL Ask with Gated=true to succeed, got res=%+v err=%v", res, err)
		}

		// UseCredential without Gated fails closed.
		if _, err := typer.UseCredential(ctx, signin.Target{
			AccountID: "acct-acme",
			BotID:     "bot-atlas",
			RunID:     "run-r3-b",
			Session:   sess,
			Mode:      ports.PolicyModeFull,
			Gated:     false,
		}, signin.UseCredentialRequest{
			CredentialID: cred.ID,
			Field:        signin.CredentialFieldPassword,
			Ref:          "f-pass",
		}); !errors.Is(err, signin.ErrApprovalRequired) {
			t.Fatalf("expected UseCredential ErrApprovalRequired under CEL Ask when Gated=false, got %v", err)
		}

		// UseCredential with Gated=true succeeds through real vault.Service.
		if res, err := typer.UseCredential(ctx, signin.Target{
			AccountID: "acct-acme",
			BotID:     "bot-atlas",
			RunID:     "run-r3-b",
			Session:   sess,
			Mode:      ports.PolicyModeFull,
			Gated:     true,
		}, signin.UseCredentialRequest{
			CredentialID: cred.ID,
			Field:        signin.CredentialFieldPassword,
			Ref:          "f-pass",
		}); err != nil || !res.OK {
			t.Fatalf("expected UseCredential under CEL Ask with Gated=true to succeed, got res=%+v err=%v", res, err)
		}
		if len(sess.TypedCalls()) != 2 {
			t.Fatalf("expected 2 typed calls (TypeSecret + UseCredential), got %d", len(sess.TypedCalls()))
		}
	})

	t.Run("c_Tainted_RunID_with_WithTaintChecker_and_taint_Guard", func(t *testing.T) {
		tracker := taint.New()
		taintedRunID := "run-r3-tainted"
		if tainted, err := tracker.RecordToolResult(ctx, taint.ToolObservation{
			AccountID: "acct-acme",
			BotID:     "bot-atlas",
			RunID:     taintedRunID,
			ToolName:  "browser_snapshot",
			Source:    taint.SourceBrowser,
		}); err != nil || !tainted {
			t.Fatalf("RecordToolResult: tainted=%v err=%v", tainted, err)
		}

		grantRS, err := cel.Compile([]cel.RuleSpec{
			{
				ID:                "grant-cred-kind",
				Scope:             cel.ScopeOrg,
				When:              `action.kind == "credential_change"`,
				Then:              ports.PolicyOutcomeAllow,
				GrantedOnKindCard: true,
			},
		})
		if err != nil {
			t.Fatalf("cel.Compile: %v", err)
		}

		cases := []struct {
			name   string
			policy ports.Policy
		}{
			{
				name: "engine_WithTaintChecker",
				policy: policyengine.New(
					policyengine.WithRuleSet(grantRS),
					policyengine.WithTaintChecker(tracker),
				),
			},
			{
				name: "taint_Guard_wrapping_engine",
				policy: taint.NewGuard(
					policyengine.New(policyengine.WithRuleSet(grantRS)),
					tracker,
				),
			},
		}

		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				_, db := openMigratedBotSQLite(t)
				chain, auditRec := openAuditChainAndRecorder(t, db, clk)
				// Verify WrapVaultPolicy is idempotent if wrapped twice.
				wrappedPol := signin.WrapVaultPolicy(signin.WrapVaultPolicy(tc.policy))
				vaultSvc := newTestVaultService(t, wrappedPol, auditRec, vault.NewScrubber(), clk, logger,
					struct{ id, acct, name string }{"bot-atlas", "acct-acme", "atlas"},
				)
				cred := createGrantedVaultCred(t, ctx, vaultSvc, "tainted_login", ports.CredentialKindLogin,
					[]string{"https://tainted.acme.localtest.me"},
					[]string{signin.ToolBrowserType, signin.ToolBrowserUseCredential},
					map[string]string{"password": "Tainted-Approved-R3!"},
				)
				typer := signin.NewSecretTyper(signin.SecretTyperConfig{
					Policy: tc.policy,
					Audit:  signin.NewAuditChainAdapter(chain, clk),
					Vault:  vaultSvc,
					Clock:  clk,
				})
				sess := newFixtureSession("sess-r3-c-"+tc.name, "https://tainted.acme.localtest.me/login")

				// Note Target.Tainted is FALSE — tracker restores taint strictly from RunID!
				if _, err := typer.UseCredential(ctx, signin.Target{
					AccountID: "acct-acme",
					BotID:     "bot-atlas",
					RunID:     taintedRunID,
					Session:   sess,
					Mode:      ports.PolicyModeFull,
					Tainted:   false,
					Gated:     false,
				}, signin.UseCredentialRequest{
					CredentialID: cred.ID,
					Field:        signin.CredentialFieldPassword,
					Ref:          "f-pass",
				}); !errors.Is(err, signin.ErrApprovalRequired) {
					t.Fatalf("expected ErrApprovalRequired on tainted RunID with Gated=false, got %v", err)
				}

				// With Gated=true, both UseCredential and TypeSecret (vault:) succeed
				// while preserving taintedRunID on vault audit records.
				if res, err := typer.UseCredential(ctx, signin.Target{
					AccountID: "acct-acme",
					BotID:     "bot-atlas",
					RunID:     taintedRunID,
					Session:   sess,
					Mode:      ports.PolicyModeFull,
					Tainted:   false,
					Gated:     true,
				}, signin.UseCredentialRequest{
					CredentialID: cred.ID,
					Field:        signin.CredentialFieldPassword,
					Ref:          "f-pass",
				}); err != nil || !res.OK {
					t.Fatalf("expected gated UseCredential on tainted RunID to succeed, got res=%+v err=%v", res, err)
				}

				if res, err := typer.TypeSecret(ctx, signin.Target{
					AccountID: "acct-acme",
					BotID:     "bot-atlas",
					RunID:     taintedRunID,
					Session:   sess,
					Mode:      ports.PolicyModeFull,
					Tainted:   false,
					Gated:     true,
				}, signin.TypeSecretRequest{
					Ref:       "f-pass",
					SecretRef: "vault:tainted_login",
				}); err != nil || !res.OK {
					t.Fatalf("expected gated TypeSecret vault: on tainted RunID to succeed, got res=%+v err=%v", res, err)
				}

				if len(sess.TypedCalls()) != 2 {
					t.Fatalf("expected 2 typed calls on tainted approved run, got %d", len(sess.TypedCalls()))
				}
				var allowCount int
				if err := db.QueryRowContext(ctx,
					`SELECT COUNT(*) FROM audit_events WHERE account_id = ? AND action LIKE 'vault.resolve:%' AND outcome = 'allow' AND run_id = ?`,
					"acct-acme", taintedRunID,
				).Scan(&allowCount); err != nil {
					t.Fatalf("query audit_events: %v", err)
				}
				if allowCount != 2 {
					t.Fatalf("expected 2 vault.resolve:* allow audit rows preserving run_id=%s, got %d", taintedRunID, allowCount)
				}
				if err := chain.Verify(ctx, "acct-acme"); err != nil {
					t.Fatalf("audit chain verify failed: %v", err)
				}
			})
		}
	})

	t.Run("d_CEL_Deny_and_tainted_Deny_still_fail_closed_even_when_Gated", func(t *testing.T) {
		// 1) Shared CEL Deny rule on site fails closed in authorizeAndAudit before vault.
		denyRS, err := cel.Compile([]cel.RuleSpec{
			{
				ID:    "deny-forbidden-site",
				Scope: cel.ScopeOrg,
				When:  `action.site == "denied.acme.localtest.me"`,
				Then:  ports.PolicyOutcomeDeny,
			},
		})
		if err != nil {
			t.Fatalf("cel.Compile deny: %v", err)
		}
		denyPol := policyengine.New(policyengine.WithRuleSet(denyRS))
		vaultSvc := newTestVaultService(t, signin.WrapVaultPolicy(denyPol), nil, vault.NewScrubber(), clk, logger,
			struct{ id, acct, name string }{"bot-atlas", "acct-acme", "atlas"},
		)
		cred := createGrantedVaultCred(t, ctx, vaultSvc, "denied_cred", ports.CredentialKindLogin,
			[]string{"https://denied.acme.localtest.me"},
			[]string{signin.ToolBrowserType, signin.ToolBrowserUseCredential},
			map[string]string{"password": "Never-Release-R3!"},
		)
		typer := signin.NewSecretTyper(signin.SecretTyperConfig{
			Policy: denyPol,
			Audit:  signin.NewMemoryAuditRecorder(),
			Vault:  vaultSvc,
			Clock:  clk,
		})
		sess := newFixtureSession("sess-r3-d1", "https://denied.acme.localtest.me/login")
		if _, err := typer.UseCredential(ctx, signin.Target{
			AccountID: "acct-acme",
			BotID:     "bot-atlas",
			RunID:     "run-r3-d1",
			Session:   sess,
			Mode:      ports.PolicyModeFull,
			Gated:     true,
		}, signin.UseCredentialRequest{
			CredentialID: cred.ID,
			Field:        signin.CredentialFieldPassword,
			Ref:          "f-pass",
		}); !errors.Is(err, signin.ErrPolicyDenied) {
			t.Fatalf("expected ErrPolicyDenied under CEL Deny even with Gated=true, got %v", err)
		}
		if len(sess.TypedCalls()) != 0 {
			t.Fatalf("expected 0 typed calls on CEL Deny, got %d", len(sess.TypedCalls()))
		}

		// 2) Defense-in-depth: an extra CEL Deny rule inspecting action.tainted == true
		//    attached ONLY to vault.Service's wrapped policy STILL denies when
		//    Target.Tainted == true and Target.Gated == true (WrapVaultPolicy restores
		//    origTainted before delegating and NEVER overrides PolicyOutcomeDeny).
		taintedDenyRS, err := cel.Compile([]cel.RuleSpec{
			{
				ID:    "deny-tainted-vault-read",
				Scope: cel.ScopeOrg,
				When:  `action.tainted == true`,
				Then:  ports.PolicyOutcomeDeny,
			},
		})
		if err != nil {
			t.Fatalf("cel.Compile tainted deny: %v", err)
		}
		vaultOnlyDenyPol := policyengine.New(policyengine.WithRuleSet(taintedDenyRS))
		vaultSvc2 := newTestVaultService(t, signin.WrapVaultPolicy(vaultOnlyDenyPol), nil, vault.NewScrubber(), clk, logger,
			struct{ id, acct, name string }{"bot-atlas", "acct-acme", "atlas"},
		)
		cred2 := createGrantedVaultCred(t, ctx, vaultSvc2, "tainted_deny_cred", ports.CredentialKindLogin,
			[]string{"https://tainted-deny.acme.localtest.me"},
			[]string{signin.ToolBrowserUseCredential},
			map[string]string{"password": "Never-Release-Tainted-R3!"},
		)
		typer2 := signin.NewSecretTyper(signin.SecretTyperConfig{
			Policy: policyengine.New(), // asks on UseCredential -> Gated=true proceeds to vault
			Audit:  signin.NewMemoryAuditRecorder(),
			Vault:  vaultSvc2,
			Clock:  clk,
		})
		sess2 := newFixtureSession("sess-r3-d2", "https://tainted-deny.acme.localtest.me/login")
		if _, err := typer2.UseCredential(ctx, signin.Target{
			AccountID: "acct-acme",
			BotID:     "bot-atlas",
			RunID:     "run-r3-d2",
			Session:   sess2,
			Mode:      ports.PolicyModeAsk,
			Tainted:   true,
			Gated:     true,
		}, signin.UseCredentialRequest{
			CredentialID: cred2.ID,
			Field:        signin.CredentialFieldPassword,
			Ref:          "f-pass",
		}); !errors.Is(err, vault.ErrPolicyDenied) {
			t.Fatalf("expected vault.ErrPolicyDenied when vault CEL tainted Deny rule matches, got %v", err)
		}
		if len(sess2.TypedCalls()) != 0 {
			t.Fatalf("expected 0 typed calls when vault CEL tainted Deny matches, got %d", len(sess2.TypedCalls()))
		}
	})

	t.Run("e_Grant_is_single_use_and_cannot_be_replayed", func(t *testing.T) {
		pol := policyengine.New()
		vaultSvc := newTestVaultService(t, signin.WrapVaultPolicy(pol), nil, vault.NewScrubber(), clk, logger,
			struct{ id, acct, name string }{"bot-atlas", "acct-acme", "atlas"},
		)
		cred := createGrantedVaultCred(t, ctx, vaultSvc, "single_use_cred", ports.CredentialKindLogin,
			[]string{"https://replay.acme.localtest.me"},
			[]string{signin.ToolBrowserUseCredential},
			map[string]string{"password": "SingleUse-R3!"},
		)

		var capturedCtx context.Context
		spyVault := &ctxCaptureVault{
			CredentialVault: vaultSvc,
			onResolve: func(c context.Context) {
				capturedCtx = c
			},
		}
		typer := signin.NewSecretTyper(signin.SecretTyperConfig{
			Policy: pol,
			Audit:  signin.NewMemoryAuditRecorder(),
			Vault:  spyVault,
			Clock:  clk,
		})
		sess := newFixtureSession("sess-r3-e", "https://replay.acme.localtest.me/login")

		if res, err := typer.UseCredential(ctx, signin.Target{
			AccountID: "acct-acme",
			BotID:     "bot-atlas",
			RunID:     "run-r3-e",
			Session:   sess,
			Mode:      ports.PolicyModeAsk,
			Gated:     true,
		}, signin.UseCredentialRequest{
			CredentialID: cred.ID,
			Field:        signin.CredentialFieldPassword,
			Ref:          "f-pass",
		}); err != nil || !res.OK {
			t.Fatalf("initial gated UseCredential failed: res=%+v err=%v", res, err)
		}
		if capturedCtx == nil {
			t.Fatalf("expected spyVault to capture vaultCtx")
		}

		// Replaying the captured vaultCtx a second time MUST fail closed with vault.ErrPolicyDenied.
		if _, err := vaultSvc.ResolveForAction(capturedCtx, ports.ResolveCredentialRequest{
			CredentialID: cred.ID,
			BotID:        "bot-atlas",
			Tool:         signin.ToolBrowserUseCredential,
			Origin:       "https://replay.acme.localtest.me/login",
		}); !errors.Is(err, vault.ErrPolicyDenied) {
			t.Fatalf("expected replayed vaultCtx to fail closed with vault.ErrPolicyDenied, got %v", err)
		}
	})
}

type ctxCaptureVault struct {
	ports.CredentialVault
	onResolve func(context.Context)
}

func (v *ctxCaptureVault) ResolveForAction(ctx context.Context, req ports.ResolveCredentialRequest) (ports.ResolvedCredential, error) {
	if v.onResolve != nil {
		v.onResolve(ctx)
	}
	return v.CredentialVault.ResolveForAction(ctx, req)
}

// ---------------------------------------------------------------------------
// R4: Preserve ActionKindCredentialChange (and secret_ref Call.Arguments) on
//     non-credential URL paths (e.g. https://portal.acme.test/dashboard) across
//     buildVaultPolicyContext and WrapVaultPolicy.Decide
// ---------------------------------------------------------------------------

func TestBRWSignin_Bugbot229_R4_PreserveCredentialKindOnNonCredentialURLPath(t *testing.T) {
	ctx := ports.WithAccount(context.Background(), "acct-acme")
	clk := fakes.NewFakeClock(time.Date(2026, 7, 1, 14, 0, 0, 0, time.UTC))
	logger, _ := newCaptureLogger()

	const dashURL = "https://portal.acme.test/dashboard"

	t.Run("1_PolicyModeFull_replay_rejected_on_non_credential_path_including_tainted_runs", func(t *testing.T) {
		tracker := taint.New()
		taintedRunID := "run-r4-tainted-replay"
		if tainted, err := tracker.RecordToolResult(ctx, taint.ToolObservation{
			AccountID: "acct-acme",
			BotID:     "bot-atlas",
			RunID:     taintedRunID,
			ToolName:  "browser_snapshot",
			Source:    taint.SourceBrowser,
		}); err != nil || !tainted {
			t.Fatalf("RecordToolResult: tainted=%v err=%v", tainted, err)
		}

		grantRS, err := cel.Compile([]cel.RuleSpec{
			{
				ID:                "allow-always-cred-change",
				Scope:             cel.ScopeOrg,
				When:              `action.kind == "credential_change"`,
				Then:              ports.PolicyOutcomeAllow,
				GrantedOnKindCard: true,
			},
		})
		if err != nil {
			t.Fatalf("cel.Compile grantRS: %v", err)
		}

		cases := []struct {
			name   string
			runID  string
			policy ports.Policy
		}{
			{
				name:   "plain_engine_PolicyModeFull",
				runID:  "run-r4-clean-replay",
				policy: policyengine.New(),
			},
			{
				name:  "WithTaintChecker_with_GrantedOnKindCard_PolicyModeFull",
				runID: taintedRunID,
				policy: policyengine.New(
					policyengine.WithRuleSet(grantRS),
					policyengine.WithTaintChecker(tracker),
				),
			},
			{
				name:  "taint_Guard_with_GrantedOnKindCard_PolicyModeFull",
				runID: taintedRunID,
				policy: taint.NewGuard(
					policyengine.New(policyengine.WithRuleSet(grantRS)),
					tracker,
				),
			},
		}

		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				vaultSvc := newTestVaultService(t, signin.WrapVaultPolicy(tc.policy), nil, vault.NewScrubber(), clk, logger,
					struct{ id, acct, name string }{"bot-atlas", "acct-acme", "atlas"},
				)
				createGrantedVaultCred(t, ctx, vaultSvc, "dash_secret", ports.CredentialKindLogin,
					[]string{"https://portal.acme.test"}, []string{signin.ToolBrowserType},
					map[string]string{"password": "Dash-SingleUse-R4!"},
				)

				var capturedCtx context.Context
				spyVault := &ctxCaptureVault{
					CredentialVault: vaultSvc,
					onResolve: func(c context.Context) {
						capturedCtx = c
					},
				}
				typer := signin.NewSecretTyper(signin.SecretTyperConfig{
					Policy: tc.policy,
					Audit:  signin.NewMemoryAuditRecorder(),
					Vault:  spyVault,
					Clock:  clk,
				})
				sess := newFixtureSession("sess-r4-1-"+tc.name, dashURL)

				res, err := typer.TypeSecret(ctx, signin.Target{
					AccountID: "acct-acme",
					BotID:     "bot-atlas",
					RunID:     tc.runID,
					Session:   sess,
					Mode:      ports.PolicyModeFull,
					Gated:     true,
				}, signin.TypeSecretRequest{
					Ref:       "f-secret",
					SecretRef: "vault:dash_secret",
				})
				if err != nil || !res.OK {
					t.Fatalf("initial gated TypeSecret on %s failed: res=%+v err=%v", dashURL, res, err)
				}
				if capturedCtx == nil {
					t.Fatalf("expected spyVault to capture vaultCtx")
				}

				// Replaying the consumed vaultCtx on /dashboard under PolicyModeFull
				// MUST fail closed because ActionKindCredentialChange (AlwaysAsks) and
				// secret_ref classification are preserved (never downgraded to ActionKindChange).
				if _, err := vaultSvc.ResolveForAction(capturedCtx, ports.ResolveCredentialRequest{
					CredentialName: "dash_secret",
					BotID:          "bot-atlas",
					Tool:           signin.ToolBrowserType,
					Origin:         dashURL,
				}); !errors.Is(err, vault.ErrPolicyDenied) {
					t.Fatalf("expected replayed vaultCtx on %s to fail closed with vault.ErrPolicyDenied, got %v", dashURL, err)
				}
			})
		}
	})

	t.Run("2_Vault_CEL_Deny_on_credential_change_enforced_on_non_credential_path", func(t *testing.T) {
		// Vault-only CEL Deny matching action.kind == "credential_change" MUST fire
		// even on /dashboard (no credential path keyword) and even when SecretTyper's
		// policy returned Ask with Target.Gated == true.
		denyRS, err := cel.Compile([]cel.RuleSpec{
			{
				ID:    "deny-cred-change-portal",
				Scope: cel.ScopeOrg,
				When:  `action.kind == "credential_change" && action.site == "portal.acme.test"`,
				Then:  ports.PolicyOutcomeDeny,
			},
		})
		if err != nil {
			t.Fatalf("cel.Compile denyRS: %v", err)
		}
		vaultPol := policyengine.New(policyengine.WithRuleSet(denyRS))
		vaultSvc := newTestVaultService(t, signin.WrapVaultPolicy(vaultPol), nil, vault.NewScrubber(), clk, logger,
			struct{ id, acct, name string }{"bot-atlas", "acct-acme", "atlas"},
		)
		createGrantedVaultCred(t, ctx, vaultSvc, "dash_denied", ports.CredentialKindLogin,
			[]string{"https://portal.acme.test"}, []string{signin.ToolBrowserType},
			map[string]string{"password": "Never-Decrypt-R4!"},
		)

		typer := signin.NewSecretTyper(signin.SecretTyperConfig{
			Policy: policyengine.New(), // asks -> Target.Gated=true -> forwards to vault
			Audit:  signin.NewMemoryAuditRecorder(),
			Vault:  vaultSvc,
			Clock:  clk,
		})
		sess := newFixtureSession("sess-r4-2", dashURL)

		if _, err := typer.TypeSecret(ctx, signin.Target{
			AccountID: "acct-acme",
			BotID:     "bot-atlas",
			RunID:     "run-r4-2",
			Session:   sess,
			Mode:      ports.PolicyModeAsk,
			Gated:     true,
		}, signin.TypeSecretRequest{
			Ref:       "f-secret",
			SecretRef: "vault:dash_denied",
		}); !errors.Is(err, vault.ErrPolicyDenied) {
			t.Fatalf("expected vault.ErrPolicyDenied for vault CEL Deny on action.kind==credential_change on %s, got %v", dashURL, err)
		}
		if len(sess.TypedCalls()) != 0 {
			t.Fatalf("expected 0 typed calls on CEL credential_change Deny, got %d", len(sess.TypedCalls()))
		}
	})

	t.Run("3_GrantedOnKindCard_AllowAlways_under_PolicyModeAsk_succeeds_on_non_credential_path", func(t *testing.T) {
		// GrantedOnKindCard / ApprovalAllowAlways on credential_change allows in
		// authorizeAndAudit (askApproved == false, no vaultApprovedAskGrant) and
		// MUST also match credential_change inside vault.Service under PolicyModeAsk
		// on /dashboard (both wrapped with WrapVaultPolicy and unwrapped).
		allowRS, err := cel.Compile([]cel.RuleSpec{
			{
				ID:                "allow-always-credential-change",
				Scope:             cel.ScopeOrg,
				When:              `action.kind == "credential_change"`,
				Then:              ports.PolicyOutcomeAllow,
				GrantedOnKindCard: true,
			},
		})
		if err != nil {
			t.Fatalf("cel.Compile allowRS: %v", err)
		}
		pol := policyengine.New(policyengine.WithRuleSet(allowRS))

		for _, tc := range []struct {
			name     string
			vaultPol ports.Policy
		}{
			{name: "wrapped_with_WrapVaultPolicy", vaultPol: signin.WrapVaultPolicy(pol)},
			{name: "unwrapped_policyengine", vaultPol: pol},
		} {
			t.Run(tc.name, func(t *testing.T) {
				vaultSvc := newTestVaultService(t, tc.vaultPol, nil, vault.NewScrubber(), clk, logger,
					struct{ id, acct, name string }{"bot-atlas", "acct-acme", "atlas"},
				)
				createGrantedVaultCred(t, ctx, vaultSvc, "dash_allowed", ports.CredentialKindLogin,
					[]string{"https://portal.acme.test"}, []string{signin.ToolBrowserType},
					map[string]string{"password": "Dash-GrantedCard-R4!"},
				)
				typer := signin.NewSecretTyper(signin.SecretTyperConfig{
					Policy: pol,
					Audit:  signin.NewMemoryAuditRecorder(),
					Vault:  vaultSvc,
					Clock:  clk,
				})
				sess := newFixtureSession("sess-r4-3-"+tc.name, dashURL)

				res, err := typer.TypeSecret(ctx, signin.Target{
					AccountID: "acct-acme",
					BotID:     "bot-atlas",
					RunID:     "run-r4-3",
					Session:   sess,
					Mode:      ports.PolicyModeAsk,
					Gated:     false,
				}, signin.TypeSecretRequest{
					Ref:       "f-secret",
					SecretRef: "vault:dash_allowed",
				})
				if err != nil || !res.OK {
					t.Fatalf("expected GrantedOnKindCard TypeSecret under PolicyModeAsk on %s to succeed, got res=%+v err=%v", dashURL, res, err)
				}
				if len(sess.TypedCalls()) != 1 || !sess.TypedCalls()[0].Secret || sess.TypedCalls()[0].Text != "Dash-GrantedCard-R4!" {
					t.Fatalf("unexpected typed calls: %+v", sess.TypedCalls())
				}
			})
		}
	})
}
