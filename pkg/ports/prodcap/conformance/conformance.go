// Package conformance provides reusable contract test suites that every
// implementation of the nine pkg/ports/prodcap interfaces (fakes, Postgres 17
// cloud stores, SQLite bot stores, and runtime services) must pass.
package conformance

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/hugo-ai/hugo/pkg/ports"
	"github.com/hugo-ai/hugo/pkg/ports/prodcap"
)

const (
	// AcmeAccountID matches docs/spec/SEED.md default org acme.
	AcmeAccountID = "01J0ACME000000000000000001"
	// GlobexAccountID is the secondary tenant used for cross-tenant isolation tests.
	GlobexAccountID = "01J0GLBX000000000000000002"
	// AtlasBotID matches docs/spec/SEED.md default bot atlas.
	AtlasBotID = "01J0ATLS000000000000000001"
)

// RunVersionPolicyStoreSuite verifies global platform policy CRUD and V11 version
// evaluation semantics on any prodcap.VersionPolicyStore.
func RunVersionPolicyStoreSuite(t *testing.T, newStore func(t *testing.T) prodcap.VersionPolicyStore) {
	t.Helper()
	if newStore == nil {
		t.Fatal("RunVersionPolicyStoreSuite: newStore is nil")
	}

	t.Run("upsert_get_list_and_evaluate", func(t *testing.T) {
		ctx := context.Background()
		s := newStore(t)

		if _, err := s.GetPolicy(ctx, prodcap.PlatformMacOS); !errors.Is(err, ports.ErrNotFound) {
			t.Fatalf("missing GetPolicy err = %v, want ErrNotFound", err)
		}
		if _, err := s.GetPolicy(ctx, prodcap.Platform("invalid")); !errors.Is(err, ports.ErrInvalidInput) {
			t.Fatalf("invalid platform err = %v, want ErrInvalidInput", err)
		}

		// Inverted min > recommended must be rejected.
		if err := s.UpsertPolicy(ctx, prodcap.ClientVersionPolicy{
			Platform:            prodcap.PlatformMacOS,
			MinSupportedVersion: "2.0.0",
			RecommendedVersion:  "1.5.0",
			UpdateURL:           "https://hugo.localtest.me/downloads/macos",
			UpdatedBy:           "owner@acme.test",
		}); !errors.Is(err, ports.ErrInvalidInput) {
			t.Fatalf("inverted version bounds err = %v, want ErrInvalidInput", err)
		}

		pol := prodcap.ClientVersionPolicy{
			Platform:            prodcap.PlatformMacOS,
			MinSupportedVersion: "1.2.0",
			RecommendedVersion:  "1.5.0",
			ForceUpdate:         false,
			UpdateURL:           "https://hugo.localtest.me/downloads/macos",
			ReleaseNotesURL:     "https://hugo.localtest.me/releases/1.5.0",
			Message:             "Upgrade recommended",
			UpdatedBy:           "owner@acme.test",
		}
		if err := s.UpsertPolicy(ctx, pol); err != nil {
			t.Fatalf("UpsertPolicy: %v", err)
		}

		got, err := s.GetPolicy(ctx, prodcap.PlatformMacOS)
		if err != nil {
			t.Fatalf("GetPolicy: %v", err)
		}
		if got.MinSupportedVersion != "1.2.0" || got.RecommendedVersion != "1.5.0" || got.UpdateURL != pol.UpdateURL {
			t.Fatalf("GetPolicy = %+v, want %+v", got, pol)
		}

		// Evaluate below minimum -> update_required + force_update=true.
		evOld, err := s.EvaluateClient(ctx, prodcap.PlatformMacOS, "1.1.9")
		if err != nil {
			t.Fatalf("EvaluateClient(1.1.9): %v", err)
		}
		if evOld.Status != prodcap.VersionUpdateRequired || !evOld.ForceUpdate {
			t.Fatalf("EvaluateClient(1.1.9) = %+v, want update_required + force", evOld)
		}

		// Evaluate between minimum and recommended -> update_recommended.
		evMid, err := s.EvaluateClient(ctx, prodcap.PlatformMacOS, "1.3.0")
		if err != nil {
			t.Fatalf("EvaluateClient(1.3.0): %v", err)
		}
		if evMid.Status != prodcap.VersionUpdateRecommended || evMid.ForceUpdate {
			t.Fatalf("EvaluateClient(1.3.0) = %+v, want update_recommended", evMid)
		}

		// Evaluate at/above recommended -> ok.
		evOK, err := s.EvaluateClient(ctx, prodcap.PlatformMacOS, "1.5.0")
		if err != nil {
			t.Fatalf("EvaluateClient(1.5.0): %v", err)
		}
		if evOK.Status != prodcap.VersionOK || evOK.ForceUpdate {
			t.Fatalf("EvaluateClient(1.5.0) = %+v, want ok", evOK)
		}

		// Update existing policy to force_update=true and verify upsert overwrites.
		pol.ForceUpdate = true
		if err := s.UpsertPolicy(ctx, pol); err != nil {
			t.Fatalf("UpsertPolicy update: %v", err)
		}
		evForced, err := s.EvaluateClient(ctx, prodcap.PlatformMacOS, "1.3.0")
		if err != nil {
			t.Fatalf("EvaluateClient(1.3.0, forced): %v", err)
		}
		if evForced.Status != prodcap.VersionUpdateRequired || !evForced.ForceUpdate {
			t.Fatalf("EvaluateClient(1.3.0, forced) = %+v, want update_required", evForced)
		}

		all, err := s.ListPolicies(ctx)
		if err != nil {
			t.Fatalf("ListPolicies: %v", err)
		}
		if len(all) < 1 {
			t.Fatalf("ListPolicies returned %d items, want >= 1", len(all))
		}
	})
}

// RunIntegrationCatalogSuite verifies listing, lookup, secret-ref enforcement, and
// materialization on any prodcap.IntegrationCatalog.
func RunIntegrationCatalogSuite(t *testing.T, newCatalog func(t *testing.T) prodcap.IntegrationCatalog, sampleTemplateID string) {
	t.Helper()
	if newCatalog == nil {
		t.Fatal("RunIntegrationCatalogSuite: newCatalog is nil")
	}

	t.Run("list_get_materialize_and_reject_plaintext_secrets", func(t *testing.T) {
		ctx := ports.WithAccount(context.Background(), AcmeAccountID)
		cat := newCatalog(t)

		list, err := cat.ListTop20(ctx)
		if err != nil {
			t.Fatalf("ListTop20: %v", err)
		}
		if len(list) == 0 {
			t.Fatal("ListTop20 returned 0 templates")
		}

		tpl, err := cat.GetTemplate(ctx, sampleTemplateID)
		if err != nil {
			t.Fatalf("GetTemplate(%q): %v", sampleTemplateID, err)
		}
		if tpl.ID != sampleTemplateID || !tpl.ConnectorKind.Valid() || !tpl.Transport.Valid() {
			t.Fatalf("unexpected template: %+v", tpl)
		}

		if _, err := cat.GetTemplate(ctx, "does-not-exist"); !errors.Is(err, ports.ErrNotFound) {
			t.Fatalf("missing GetTemplate err = %v, want ErrNotFound", err)
		}

		// Plaintext secret must be rejected.
		if _, err := cat.MaterializeServerConfig(ctx, prodcap.MaterializeRequest{
			TemplateID: sampleTemplateID,
			AccountID:  AcmeAccountID,
			SecretRefs: map[string]string{"api_key": "raw-plaintext-secret-token"},
		}); !errors.Is(err, prodcap.ErrPlaintextSecretRejected) {
			t.Fatalf("plaintext secret err = %v, want ErrPlaintextSecretRejected", err)
		}

		// Valid secret refs succeed.
		refs := map[string]string{}
		for _, k := range tpl.RequiredSecretRefs {
			refs[k] = "vault:acme/" + k
		}
		cfg, err := cat.MaterializeServerConfig(ctx, prodcap.MaterializeRequest{
			TemplateID: sampleTemplateID,
			AccountID:  AcmeAccountID,
			BotID:      AtlasBotID,
			SecretRefs: refs,
		})
		if err != nil {
			t.Fatalf("MaterializeServerConfig: %v", err)
		}
		if cfg.TemplateID != sampleTemplateID || cfg.EndpointURL == "" {
			t.Fatalf("MaterializedServerConfig = %+v", cfg)
		}
	})
}

// RunIntegrationDetectorSuite verifies detector metadata and candidate discovery.
func RunIntegrationDetectorSuite(t *testing.T, newDetector func(t *testing.T) prodcap.IntegrationDetector, knownDomain string) {
	t.Helper()
	if newDetector == nil {
		t.Fatal("RunIntegrationDetectorSuite: newDetector is nil")
	}

	t.Run("name_detect_and_validation", func(t *testing.T) {
		ctx := context.Background()
		det := newDetector(t)
		if det.Name() == "" {
			t.Fatal("detector Name() is empty")
		}
		if _, err := det.Detect(ctx, ""); !errors.Is(err, ports.ErrInvalidInput) {
			t.Fatalf("empty domain err = %v, want ErrInvalidInput", err)
		}
		cands, err := det.Detect(ctx, knownDomain)
		if err != nil {
			t.Fatalf("Detect(%q): %v", knownDomain, err)
		}
		if len(cands) == 0 {
			t.Fatalf("Detect(%q) returned 0 candidates", knownDomain)
		}
		if !cands[0].Protocol.Valid() || cands[0].EndpointURL == "" {
			t.Fatalf("invalid candidate: %+v", cands[0])
		}
	})
}

// RunDNSResolverSuite verifies TXT and SRV resolution semantics on any prodcap.DNSResolver.
func RunDNSResolverSuite(t *testing.T, newResolver func(t *testing.T) prodcap.DNSResolver, txtHost, srvService, srvProto, srvDomain string) {
	t.Helper()
	if newResolver == nil {
		t.Fatal("RunDNSResolverSuite: newResolver is nil")
	}

	t.Run("txt_and_srv_lookup", func(t *testing.T) {
		ctx := context.Background()
		r := newResolver(t)

		if _, err := r.LookupTXT(ctx, ""); !errors.Is(err, ports.ErrInvalidInput) {
			t.Fatalf("empty LookupTXT err = %v, want ErrInvalidInput", err)
		}
		txt, err := r.LookupTXT(ctx, txtHost)
		if err != nil || len(txt) == 0 {
			t.Fatalf("LookupTXT(%q) = %v, %v", txtHost, txt, err)
		}
		if _, err := r.LookupTXT(ctx, "nxdomain.invalid"); !errors.Is(err, ports.ErrNotFound) {
			t.Fatalf("unknown TXT err = %v, want ErrNotFound", err)
		}

		cname, addrs, err := r.LookupSRV(ctx, srvService, srvProto, srvDomain)
		if err != nil || cname == "" || len(addrs) == 0 {
			t.Fatalf("LookupSRV(%q,%q,%q) = %q, %v, %v", srvService, srvProto, srvDomain, cname, addrs, err)
		}
	})
}

// IntegrationRouterFixture supplies a configured router and domains exercising each route outcome.
type IntegrationRouterFixture struct {
	NewRouter          func(t *testing.T) prodcap.IntegrationRouter
	DigitalDomain      string
	AskDomain          string
	ForceBrowserDomain string
	DigitalOnlyDenied  string
}

// RunIntegrationRouterSuite verifies digital, ask, force_browser, and denied routing outcomes.
func RunIntegrationRouterSuite(t *testing.T, fx IntegrationRouterFixture) {
	t.Helper()
	if fx.NewRouter == nil {
		t.Fatal("RunIntegrationRouterSuite: NewRouter is nil")
	}

	t.Run("route_decisions", func(t *testing.T) {
		ctx := ports.WithAccount(context.Background(), AcmeAccountID)
		r := fx.NewRouter(t)

		d, err := r.ResolveRoute(ctx, AcmeAccountID, AtlasBotID, fx.DigitalDomain)
		if err != nil || d.Decision != prodcap.RouteDigital {
			t.Fatalf("ResolveRoute(%q) = %+v, %v; want digital", fx.DigitalDomain, d, err)
		}

		a, err := r.ResolveRoute(ctx, AcmeAccountID, AtlasBotID, fx.AskDomain)
		if err != nil || a.Decision != prodcap.RouteAsk {
			t.Fatalf("ResolveRoute(%q) = %+v, %v; want ask", fx.AskDomain, a, err)
		}

		fb, err := r.ResolveRoute(ctx, AcmeAccountID, AtlasBotID, fx.ForceBrowserDomain)
		if err != nil || fb.Decision != prodcap.RouteForceBrowser {
			t.Fatalf("ResolveRoute(%q) = %+v, %v; want force_browser", fx.ForceBrowserDomain, fb, err)
		}

		den, err := r.ResolveRoute(ctx, AcmeAccountID, AtlasBotID, fx.DigitalOnlyDenied)
		if err != nil || den.Decision != prodcap.RouteDenied {
			t.Fatalf("ResolveRoute(%q) = %+v, %v; want denied", fx.DigitalOnlyDenied, den, err)
		}
	})
}

// RunResearchGathererSuite verifies bundle lifecycle, deliverable compilation, and tenant isolation.
func RunResearchGathererSuite(t *testing.T, newGatherer func(t *testing.T) prodcap.ResearchGatherer) {
	t.Helper()
	if newGatherer == nil {
		t.Fatal("RunResearchGathererSuite: newGatherer is nil")
	}

	t.Run("lifecycle_compile_and_tenant_isolation", func(t *testing.T) {
		g := newGatherer(t)
		acmeCtx := ports.WithAccount(context.Background(), AcmeAccountID)
		globexCtx := ports.WithAccount(context.Background(), GlobexAccountID)

		if _, err := g.StartBundle(context.Background(), prodcap.StartBundleRequest{
			BotID: AtlasBotID, Title: "Missing Acct", Query: "test",
		}); !errors.Is(err, ports.ErrMissingAccount) {
			t.Fatalf("StartBundle without account err = %v, want ErrMissingAccount", err)
		}

		bundle, err := g.StartBundle(acmeCtx, prodcap.StartBundleRequest{
			BotID:          AtlasBotID,
			Title:          "Q4 Competitive Landscape",
			Query:          "Compare enterprise agent orchestrators",
			ArtifactFormat: prodcap.ArtifactFormatMD,
			StorageTier:    prodcap.StorageTierCloud,
			SubQuestions:   []string{"Pricing", "Architecture"},
		})
		if err != nil {
			t.Fatalf("StartBundle: %v", err)
		}
		if bundle.ID == "" || bundle.AccountID != AcmeAccountID {
			t.Fatalf("unexpected bundle: %+v", bundle)
		}

		// Cross-tenant Status/Cancel/Compile must fail with ErrNotFound.
		if _, err := g.Status(globexCtx, bundle.ID); !errors.Is(err, ports.ErrNotFound) {
			t.Fatalf("cross-tenant Status err = %v, want ErrNotFound", err)
		}
		if err := g.Cancel(globexCtx, bundle.ID); !errors.Is(err, ports.ErrNotFound) {
			t.Fatalf("cross-tenant Cancel err = %v, want ErrNotFound", err)
		}

		deliv, err := g.CompileDeliverable(acmeCtx, bundle.ID, prodcap.ArtifactFormatHTML)
		if err != nil {
			t.Fatalf("CompileDeliverable: %v", err)
		}
		if deliv.BlobSHA == "" || deliv.Format != prodcap.ArtifactFormatHTML {
			t.Fatalf("unexpected deliverable: %+v", deliv)
		}

		st, err := g.Status(acmeCtx, bundle.ID)
		if err != nil || st.Status != prodcap.ResearchStatusDone {
			t.Fatalf("Status after compile = %+v, %v; want done", st, err)
		}

		b2, err := g.StartBundle(acmeCtx, prodcap.StartBundleRequest{
			BotID: AtlasBotID, Title: "Cancel Me", Query: "cancel test",
		})
		if err != nil {
			t.Fatalf("StartBundle b2: %v", err)
		}
		if err := g.Cancel(acmeCtx, b2.ID); err != nil {
			t.Fatalf("Cancel: %v", err)
		}
		st2, err := g.Status(acmeCtx, b2.ID)
		if err != nil || st2.Status != prodcap.ResearchStatusFailed {
			t.Fatalf("Status after Cancel = %+v, %v; want failed", st2, err)
		}
	})
}

// RunRoutineOrchestratorSuite verifies DAG validation, cycle rejection, execution, and tenant isolation.
func RunRoutineOrchestratorSuite(t *testing.T, newOrch func(t *testing.T) prodcap.RoutineOrchestrator) {
	t.Helper()
	if newOrch == nil {
		t.Fatal("RunRoutineOrchestratorSuite: newOrch is nil")
	}

	t.Run("validate_cycle_execute_and_tenant_isolation", func(t *testing.T) {
		o := newOrch(t)
		acmeCtx := ports.WithAccount(context.Background(), AcmeAccountID)
		globexCtx := ports.WithAccount(context.Background(), GlobexAccountID)

		// Cycle must be rejected.
		cyclic := []prodcap.DAGStepSpec{
			{StepKey: "a", Title: "A", DependsOn: []string{"b"}, OnFailure: prodcap.StepFailureAbort},
			{StepKey: "b", Title: "B", DependsOn: []string{"a"}, OnFailure: prodcap.StepFailureAbort},
		}
		valBad, err := o.ValidateDAG(acmeCtx, cyclic)
		if !errors.Is(err, prodcap.ErrCycleDetected) || valBad.Valid {
			t.Fatalf("ValidateDAG(cyclic) = %+v, %v; want ErrCycleDetected", valBad, err)
		}

		// Valid diamond DAG: fetch_cal + fetch_mail -> compile_briefing.
		steps := []prodcap.DAGStepSpec{
			{StepKey: "fetch_cal", Title: "Fetch Calendar", StepOrder: 1, OnFailure: prodcap.StepFailureContinue},
			{StepKey: "fetch_mail", Title: "Fetch Mail", StepOrder: 2, OnFailure: prodcap.StepFailureContinue},
			{StepKey: "compile", Title: "Compile Briefing", StepOrder: 3, DependsOn: []string{"fetch_cal", "fetch_mail"}, OnFailure: prodcap.StepFailureAbort},
		}
		valOK, err := o.ValidateDAG(acmeCtx, steps)
		if err != nil || !valOK.Valid || len(valOK.Waves) != 2 {
			t.Fatalf("ValidateDAG(diamond) = %+v, %v; want valid with 2 waves", valOK, err)
		}

		summary, err := o.ExecuteDAG(acmeCtx, prodcap.DAGExecuteRequest{
			AccountID: AcmeAccountID,
			RoutineID: "01J0RTN0000000000000000001",
			FireID:    "fire-2026-12-12-0800",
			Steps:     steps,
		})
		if err != nil {
			t.Fatalf("ExecuteDAG: %v", err)
		}
		if summary.StepsTotal != 3 || summary.StepsDone != 3 {
			t.Fatalf("unexpected ExecuteDAG summary: %+v", summary)
		}

		runs, err := o.StepRuns(acmeCtx, "01J0RTN0000000000000000001", "fire-2026-12-12-0800")
		if err != nil || len(runs) != 3 {
			t.Fatalf("StepRuns = %d, %v; want 3", len(runs), err)
		}

		if _, err := o.StepRuns(globexCtx, "01J0RTN0000000000000000001", "fire-2026-12-12-0800"); !errors.Is(err, ports.ErrNotFound) {
			t.Fatalf("cross-tenant StepRuns err = %v, want ErrNotFound", err)
		}
	})
}

// MFABrokerFixture supplies a configured broker and domain fixtures.
type MFABrokerFixture struct {
	NewBroker        func(t *testing.T) prodcap.MFABroker
	TOTPDomain       string
	TOTPSecretID     string
	MailOTPDomain    string
	AllowedSender    string
	DisallowedSender string
	Now              time.Time
}

// RunMFABrokerSuite verifies 4-layer strategy precedence, anti-lockout attempt cap,
// sender allowlist, freshness window, and HITL submission.
func RunMFABrokerSuite(t *testing.T, fx MFABrokerFixture) {
	t.Helper()
	if fx.NewBroker == nil {
		t.Fatal("RunMFABrokerSuite: NewBroker is nil")
	}

	t.Run("layers_attempt_cap_and_otp_guardrails", func(t *testing.T) {
		b := fx.NewBroker(t)
		acmeCtx := ports.WithAccount(context.Background(), AcmeAccountID)

		// Layer 1: trusted local host profile when preferred and available.
		dec1, err := b.ResolveStrategy(acmeCtx, prodcap.MFAStrategyRequest{
			AccountID:           AcmeAccountID,
			Domain:              "icloud.com",
			HasLocalHostProfile: true,
		})
		if err != nil || dec1.Strategy != prodcap.MFAStrategyTrustedHostProfile {
			t.Fatalf("ResolveStrategy(host profile) = %+v, %v", dec1, err)
		}

		// Layer 2: Vault TOTP + hard 3-attempt cap.
		dec2, err := b.ResolveStrategy(acmeCtx, prodcap.MFAStrategyRequest{
			AccountID: AcmeAccountID,
			Domain:    fx.TOTPDomain,
		})
		if err != nil || dec2.Strategy != prodcap.MFAStrategyVaultTOTP {
			t.Fatalf("ResolveStrategy(totp) = %+v, %v", dec2, err)
		}
		for i := 1; i <= 3; i++ {
			res, err := b.GenerateTOTP(acmeCtx, prodcap.TOTPRequest{
				AccountID:         AcmeAccountID,
				Domain:            fx.TOTPDomain,
				VaultTOTPSecretID: fx.TOTPSecretID,
				At:                fx.Now,
			})
			if err != nil || len(res.Code) != 6 || res.Attempt != i {
				t.Fatalf("GenerateTOTP attempt %d = %+v, %v", i, res, err)
			}
		}
		if _, err := b.GenerateTOTP(acmeCtx, prodcap.TOTPRequest{
			AccountID:         AcmeAccountID,
			Domain:            fx.TOTPDomain,
			VaultTOTPSecretID: fx.TOTPSecretID,
			At:                fx.Now,
		}); !errors.Is(err, prodcap.ErrMFAAttemptCapExceeded) {
			t.Fatalf("4th GenerateTOTP err = %v, want ErrMFAAttemptCapExceeded", err)
		}

		// Layer 3: scoped OTP sender allowlist and freshness window.
		if _, err := b.MatchScopedOTP(acmeCtx, prodcap.ScopedOTPRequest{
			AccountID:  AcmeAccountID,
			Domain:     fx.MailOTPDomain,
			Channel:    prodcap.OTPChannelMail,
			Sender:     fx.DisallowedSender,
			ReceivedAt: fx.Now.Add(-10 * time.Second),
			Body:       "Code: 123456",
		}); !errors.Is(err, prodcap.ErrMFADisallowedSender) {
			t.Fatalf("disallowed sender err = %v, want ErrMFADisallowedSender", err)
		}

		if _, err := b.MatchScopedOTP(acmeCtx, prodcap.ScopedOTPRequest{
			AccountID:  AcmeAccountID,
			Domain:     fx.MailOTPDomain,
			Channel:    prodcap.OTPChannelMail,
			Sender:     fx.AllowedSender,
			ReceivedAt: fx.Now.Add(-5 * time.Minute),
			Body:       "Code: 123456",
		}); !errors.Is(err, prodcap.ErrMFAWindowExpired) {
			t.Fatalf("expired OTP err = %v, want ErrMFAWindowExpired", err)
		}

		otpRes, err := b.MatchScopedOTP(acmeCtx, prodcap.ScopedOTPRequest{
			AccountID:  AcmeAccountID,
			Domain:     fx.MailOTPDomain,
			Channel:    prodcap.OTPChannelMail,
			Sender:     fx.AllowedSender,
			ReceivedAt: fx.Now.Add(-30 * time.Second),
			Body:       "Your verification code is 654321.",
		})
		if err != nil || otpRes.Code != "654321" {
			t.Fatalf("MatchScopedOTP valid = %+v, %v", otpRes, err)
		}

		// Layer 4: HITL quick-entry submission.
		hitlRes, err := b.SubmitHITLCode(acmeCtx, prodcap.HITLCodeSubmission{
			AccountID:   AcmeAccountID,
			Domain:      "bank.example.test",
			ChallengeID: "chal-01",
			Code:        "908172",
			SubmittedBy: "owner@acme.test",
		})
		if err != nil || hitlRes.Code != "908172" || hitlRes.Strategy != prodcap.MFAStrategyHITLQuickEntry {
			t.Fatalf("SubmitHITLCode = %+v, %v", hitlRes, err)
		}
	})
}

// CacheManagerFixture supplies a seeded CacheManager for conformance verification.
type CacheManagerFixture struct {
	NewManager     func(t *testing.T) prodcap.CacheManager
	DeviceID       string
	PinnedBlobSHA  string
	OldestBlobSHA  string
	NewestBlobSHA  string
	CapForEviction int64
}

// RunCacheManagerSuite verifies Summary, ListObjects, Pin/Unpin, protected auth
// profiles refusal, SetCap, RunEviction LRU ordering, and ClearCache.
func RunCacheManagerSuite(t *testing.T, fx CacheManagerFixture) {
	t.Helper()
	if fx.NewManager == nil {
		t.Fatal("RunCacheManagerSuite: NewManager is nil")
	}

	t.Run("summary_pin_protect_and_lru_eviction", func(t *testing.T) {
		m := fx.NewManager(t)
		acmeCtx := ports.WithAccount(context.Background(), AcmeAccountID)
		globexCtx := ports.WithAccount(context.Background(), GlobexAccountID)

		sum, err := m.Summary(acmeCtx, fx.DeviceID)
		if err != nil {
			t.Fatalf("Summary: %v", err)
		}
		if !sum.ProtectAuthProfiles || sum.TotalBytes == 0 {
			t.Fatalf("unexpected Summary: %+v", sum)
		}

		// Cross-tenant sees empty/isolated view and cannot pin acme's blobs.
		if err := m.Pin(globexCtx, fx.DeviceID, fx.OldestBlobSHA); !errors.Is(err, ports.ErrNotFound) {
			t.Fatalf("cross-tenant Pin err = %v, want ErrNotFound", err)
		}

		// Refuses clearing protected browser_auth_profiles category.
		if _, err := m.ClearCache(acmeCtx, fx.DeviceID, []prodcap.StorageCategory{prodcap.ProtectedAuthProfilesCategory}); !errors.Is(err, prodcap.ErrProtectedCategory) {
			t.Fatalf("ClearCache(browser_auth_profiles) err = %v, want ErrProtectedCategory", err)
		}

		// Pin and Unpin work cleanly.
		if err := m.Pin(acmeCtx, fx.DeviceID, fx.PinnedBlobSHA); err != nil {
			t.Fatalf("Pin: %v", err)
		}

		// Lower cap and run LRU eviction: oldest unpinned cloud-synced object evicted first, pinned survives.
		if err := m.SetCap(acmeCtx, fx.DeviceID, fx.CapForEviction); err != nil {
			t.Fatalf("SetCap: %v", err)
		}
		ev, err := m.RunEviction(acmeCtx, fx.DeviceID)
		if err != nil {
			t.Fatalf("RunEviction: %v", err)
		}
		if !ev.ProtectedAuthProfilesKept || ev.EvictedCount == 0 {
			t.Fatalf("RunEviction = %+v, want >= 1 evicted & auth profiles kept", ev)
		}

		remaining, err := m.ListObjects(acmeCtx, fx.DeviceID, prodcap.ListObjectsFilter{})
		if err != nil {
			t.Fatalf("ListObjects: %v", err)
		}
		hasPinned, hasOldest := false, false
		for _, obj := range remaining {
			if obj.BlobSHA == fx.PinnedBlobSHA {
				hasPinned = true
			}
			if obj.BlobSHA == fx.OldestBlobSHA {
				hasOldest = true
			}
		}
		if !hasPinned {
			t.Fatalf("pinned blob %q was evicted", fx.PinnedBlobSHA)
		}
		if hasOldest {
			t.Fatalf("oldest evictable blob %q should have been evicted first", fx.OldestBlobSHA)
		}

		if err := m.Unpin(acmeCtx, fx.DeviceID, fx.PinnedBlobSHA); err != nil {
			t.Fatalf("Unpin: %v", err)
		}
		cleared, err := m.ClearCache(acmeCtx, fx.DeviceID, nil)
		if err != nil {
			t.Fatalf("ClearCache: %v", err)
		}
		if !cleared.ProtectedAuthProfilesKept {
			t.Fatalf("ClearCache did not report ProtectedAuthProfilesKept=true")
		}
	})
}
