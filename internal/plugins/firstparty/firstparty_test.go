package firstparty_test

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/hugo-ai/hugo/api/gen"
	"github.com/hugo-ai/hugo/internal/bot/eventlog"
	"github.com/hugo-ai/hugo/internal/browser/actions"
	"github.com/hugo-ai/hugo/internal/browser/snapshot"
	"github.com/hugo-ai/hugo/internal/mcp/registry"
	"github.com/hugo-ai/hugo/internal/plugins/bundle"
	"github.com/hugo-ai/hugo/internal/plugins/firstparty"
	"github.com/hugo-ai/hugo/internal/plugins/install"
	"github.com/hugo-ai/hugo/internal/policy/audit"
	polcel "github.com/hugo-ai/hugo/internal/policy/cel"
	polengine "github.com/hugo-ai/hugo/internal/policy/engine"
	"github.com/hugo-ai/hugo/internal/policy/taint"
	"github.com/hugo-ai/hugo/internal/skills/loader"
	skillstore "github.com/hugo-ai/hugo/internal/skills/store"
	"github.com/hugo-ai/hugo/internal/store/approvals"
	mcpskills "github.com/hugo-ai/hugo/internal/store/mcp-skills"
	"github.com/hugo-ai/hugo/internal/store/routines"
	"github.com/hugo-ai/hugo/internal/teach/replay"
	"github.com/hugo-ai/hugo/pkg/ports"
	"github.com/hugo-ai/hugo/pkg/ports/core/fakes"
)

const (
	seededAccountAcme = "01J0ACCTACME00000000000001"
	seededBotAtlas    = "01J0BOTATLAS00000000000001"
	seededPersona     = "owner@acme.test"
	seededConvID      = "01J0CONVACME00000000000001"
	seededRunID       = "01J0RUNACME000000000000001"
)

// --- Offline DNS resolver for public first-party MCP endpoints (no live network) ---

type offlinePublicResolver struct{}

func (offlinePublicResolver) LookupIPAddr(_ context.Context, host string) ([]net.IPAddr, error) {
	switch strings.ToLower(strings.TrimSpace(host)) {
	case "api.githubcopilot.com":
		return []net.IPAddr{{IP: net.ParseIP("140.82.114.6")}}, nil
	case "mcp.slack.com":
		return []net.IPAddr{{IP: net.ParseIP("54.192.18.42")}}, nil
	default:
		return []net.IPAddr{{IP: net.ParseIP("93.184.216.34")}}, nil
	}
}

// --- Fixture-backed offline BrowserSession for social-web site skills ---

type siteFixture struct {
	Site         string                      `json:"site"`
	StartURL     string                      `json:"start_url"`
	Title        string                      `json:"title"`
	InitialState string                      `json:"initial_state"`
	States       map[string]siteFixtureState `json:"states"`
	Transitions  []siteFixtureTransition     `json:"transitions"`
}

type siteFixtureState struct {
	Nodes []ports.BrowserNode `json:"nodes"`
}

type siteFixtureTransition struct {
	From      string `json:"from"`
	OnAction  string `json:"on_action"`
	TargetRef string `json:"target_ref"`
	To        string `json:"to"`
}

type fixtureBrowserSession struct {
	mu          sync.Mutex
	id          string
	fixture     siteFixture
	state       string
	currentURL  string
	clickCounts map[string]int
	typed       map[string]string
	uploaded    map[string][]string
	navigated   []string
}

func loadSiteFixtureSession(t *testing.T, repoRoot, filename string) *fixtureBrowserSession {
	t.Helper()
	path := filepath.Join(repoRoot, "fixtures", "data", "sites", "social-web", filename)
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read site fixture %s: %v", path, err)
	}
	var fx siteFixture
	if err := json.Unmarshal(raw, &fx); err != nil {
		t.Fatalf("unmarshal site fixture %s: %v", path, err)
	}
	if _, ok := fx.States[fx.InitialState]; !ok {
		t.Fatalf("site fixture %s missing initial_state %q", path, fx.InitialState)
	}
	return &fixtureBrowserSession{
		id:          "sess_fixture_" + strings.TrimSuffix(filename, ".json"),
		fixture:     fx,
		state:       fx.InitialState,
		currentURL:  fx.StartURL,
		clickCounts: make(map[string]int),
		typed:       make(map[string]string),
		uploaded:    make(map[string][]string),
	}
}

func (s *fixtureBrowserSession) ID() string { return s.id }
func (s *fixtureBrowserSession) BackendKind() ports.BrowserBackendKind {
	return ports.BrowserBackendBoxChromeDP
}
func (s *fixtureBrowserSession) RemoteSessionID() string { return "" }
func (s *fixtureBrowserSession) RemoteContextID() string { return "" }

func (s *fixtureBrowserSession) Navigate(_ context.Context, rawURL string, _ ports.BrowserNavigateOpts) (ports.BrowserPageInfo, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.currentURL = rawURL
	s.navigated = append(s.navigated, rawURL)
	return ports.BrowserPageInfo{URL: s.currentURL, Title: s.fixture.Title}, nil
}

func (s *fixtureBrowserSession) Snapshot(_ context.Context, _ ports.BrowserSnapshotOpts) (ports.BrowserSnapshot, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	st := s.fixture.States[s.state]
	return ports.BrowserSnapshot{
		Page:        ports.BrowserPageInfo{URL: s.currentURL, Title: s.fixture.Title},
		BackendKind: ports.BrowserBackendBoxChromeDP,
		Tier:        ports.BrowserTierLocalPortal,
		Nodes:       slices.Clone(st.Nodes),
		Tainted:     true,
	}, nil
}

func (s *fixtureBrowserSession) Click(_ context.Context, ref string, _ ports.BrowserClickOpts) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.clickCounts[ref]++
	s.applyTransitionLocked("click", ref)
	return nil
}

func (s *fixtureBrowserSession) Type(_ context.Context, ref string, text string, _ ports.BrowserTypeOpts) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.typed[ref] = text
	s.applyTransitionLocked("type", ref)
	return nil
}

func (s *fixtureBrowserSession) Select(_ context.Context, _ string, _ []string) error { return nil }
func (s *fixtureBrowserSession) Press(_ context.Context, _ string) error              { return nil }
func (s *fixtureBrowserSession) Extract(_ context.Context, _ ports.BrowserExtractRequest) (ports.BrowserExtractResult, error) {
	return ports.BrowserExtractResult{Tainted: true}, nil
}
func (s *fixtureBrowserSession) Screenshot(_ context.Context, _ ports.BrowserScreenshotOpts) (ports.BrowserScreenshot, error) {
	return ports.BrowserScreenshot{}, nil
}
func (s *fixtureBrowserSession) Wait(_ context.Context, _ ports.BrowserWaitOpts) error { return nil }
func (s *fixtureBrowserSession) Tabs(_ context.Context) ([]ports.BrowserTab, error)    { return nil, nil }

func (s *fixtureBrowserSession) Upload(_ context.Context, req ports.BrowserUploadRequest) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.uploaded[req.Ref] = slices.Clone(req.Paths)
	s.applyTransitionLocked("upload", req.Ref)
	return nil
}

func (s *fixtureBrowserSession) Download(_ context.Context, _ ports.BrowserDownloadRequest) (ports.BrowserDownloadResult, error) {
	return ports.BrowserDownloadResult{}, nil
}
func (s *fixtureBrowserSession) LiveView(_ context.Context) (ports.LiveViewHandoff, error) {
	return ports.LiveViewHandoff{}, nil
}
func (s *fixtureBrowserSession) Close() error { return nil }

func (s *fixtureBrowserSession) applyTransitionLocked(action, ref string) {
	for _, tr := range s.fixture.Transitions {
		if tr.From == s.state && tr.OnAction == action && tr.TargetRef == ref {
			s.state = tr.To
			return
		}
	}
}

func (s *fixtureBrowserSession) ClickCount(ref string) int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.clickCounts[ref]
}

func (s *fixtureBrowserSession) TypedValue(ref string) string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.typed[ref]
}

func (s *fixtureBrowserSession) UploadedPaths(ref string) []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return slices.Clone(s.uploaded[ref])
}

// --- Instantaneous clock that records requested pace delays ---

type recordingClock struct {
	mu     sync.Mutex
	now    time.Time
	delays []time.Duration
}

func newRecordingClock(start time.Time) *recordingClock {
	return &recordingClock{now: start}
}

func (c *recordingClock) Now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.now
}

func (c *recordingClock) After(d time.Duration) <-chan time.Time {
	c.mu.Lock()
	c.delays = append(c.delays, d)
	c.now = c.now.Add(d)
	t := c.now
	c.mu.Unlock()
	ch := make(chan time.Time, 1)
	ch <- t
	return ch
}

func (c *recordingClock) RecordedDelays() []time.Duration {
	c.mu.Lock()
	defer c.mu.Unlock()
	return slices.Clone(c.delays)
}

// --- Test doubles for installer & replay stack ---

type memEventSink struct {
	mu     sync.Mutex
	events []eventlog.AppendRequest
}

func (s *memEventSink) Append(_ context.Context, req eventlog.AppendRequest) (gen.EventEnvelope, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.events = append(s.events, req)
	return gen.EventEnvelope{Type: req.Event.Type()}, nil
}

func (s *memEventSink) countType(eventType string) int {
	s.mu.Lock()
	defer s.mu.Unlock()
	n := 0
	for _, ev := range s.events {
		if ev.Event.Type() == eventType {
			n++
		}
	}
	return n
}

type memInstallAudit struct {
	mu      sync.Mutex
	entries []audit.Entry
}

func (a *memInstallAudit) Record(_ context.Context, entry audit.Entry) (approvals.AuditEvent, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.entries = append(a.entries, entry)
	return approvals.AuditEvent{
		ID:        mcpskills.NewULID(),
		AccountID: entry.AccountID,
		Actor:     entry.Actor,
		Action:    entry.Tool,
		Outcome:   entry.Outcome,
	}, nil
}

type recordingApprovals struct {
	mu       sync.Mutex
	requests []ports.ApprovalRequest
	answer   ports.ApprovalAnswer
	decide   func(req ports.ApprovalRequest) ports.ApprovalAnswer
}

func (a *recordingApprovals) Await(_ context.Context, req ports.ApprovalRequest) (ports.ApprovalAnswer, error) {
	a.mu.Lock()
	a.requests = append(a.requests, req)
	var ans ports.ApprovalAnswer
	if a.decide != nil {
		ans = a.decide(req)
	} else {
		ans = a.answer
	}
	if ans.ApprovalID == "" {
		ans.ApprovalID = fmt.Sprintf("apr_%d", len(a.requests))
	}
	a.mu.Unlock()
	return ans, nil
}

func (a *recordingApprovals) Answer(_ context.Context, _ string, _ ports.ApprovalAnswer) error {
	return nil
}

func (a *recordingApprovals) Requests() []ports.ApprovalRequest {
	a.mu.Lock()
	defer a.mu.Unlock()
	return slices.Clone(a.requests)
}

// alwaysAllowAutoReviewer proves that PolicyModeAuto cannot bypass publish approvals.
type alwaysAllowAutoReviewer struct {
	mu    sync.Mutex
	calls int
}

func (r *alwaysAllowAutoReviewer) Review(_ context.Context, _ ports.PolicyRequest, _ polcel.Action) (ports.PolicyOutcome, string, error) {
	r.mu.Lock()
	r.calls++
	r.mu.Unlock()
	return ports.PolicyOutcomeAllow, "auto-reviewer would allow if reached", nil
}

type seededPluginStack struct {
	repoRoot     string
	pubKey       ed25519.PublicKey
	privKey      ed25519.PrivateKey
	clock        *fakes.FakeClock
	pluginsRepo  *fakes.MemoryRepo[mcpskills.PluginInstalled]
	mcpMgr       *registry.Manager
	skillIndex   *loader.Index
	skillStore   *skillstore.Store
	policiesRepo *fakes.MemoryRepo[approvals.PolicyRule]
	events       *memEventSink
	audit        *memInstallAudit
	installer    *install.Installer
	pluginDir    string
	logBuf       *bytes.Buffer
	logger       *slog.Logger
}

func newSeededPluginStack(t *testing.T) *seededPluginStack {
	t.Helper()
	repoRoot, err := firstparty.FindRepoRoot("")
	if err != nil {
		t.Fatalf("FindRepoRoot: %v", err)
	}
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatalf("GenerateKey: %v", err)
	}

	clock := fakes.NewFakeClock(time.Date(2026, 12, 12, 12, 0, 0, 0, time.UTC))
	tx := fakes.NewMemoryTx()

	pluginsRepo := fakes.NewMemoryRepo[mcpskills.PluginInstalled](
		func(p mcpskills.PluginInstalled) string { return p.Name },
		fakes.WithTx[mcpskills.PluginInstalled](tx),
	)
	mcpRepo := fakes.NewMemoryRepo[mcpskills.MCPServer](
		func(s mcpskills.MCPServer) string { return s.ID },
		fakes.WithTx[mcpskills.MCPServer](tx),
		fakes.WithVersionCheck[mcpskills.MCPServer](func(s mcpskills.MCPServer) int64 { return s.Version }),
	)
	mcpMgr := registry.NewManager(
		registry.WithRepo(mcpRepo),
		registry.WithClock(clock),
	)

	skillsRepo := fakes.NewMemoryRepo[mcpskills.Skill](
		func(s mcpskills.Skill) string { return s.ID },
		fakes.WithTx[mcpskills.Skill](tx),
		fakes.WithVersionCheck[mcpskills.Skill](func(s mcpskills.Skill) int64 { return int64(s.Revision) }),
	)
	revisionsRepo := fakes.NewMemoryRepo[mcpskills.SkillRevision](
		func(r mcpskills.SkillRevision) string { return mcpskills.EncodeSkillRevisionID(r.SkillID, r.Revision) },
		fakes.WithTx[mcpskills.SkillRevision](tx),
	)
	blobs := fakes.NewMemoryBlobs(clock)
	skillFiles := fakes.NewMemorySkillFileRepo(clock, blobs)
	scriptApprovals := fakes.NewMemorySkillScriptApprovalRepo(clock)
	skillIndex := loader.NewIndex()
	events := &memEventSink{}
	aud := &memInstallAudit{}

	skStore, err := skillstore.New(skillstore.Config{
		Skills:          skillsRepo,
		Revisions:       revisionsRepo,
		Blobs:           blobs,
		SkillFiles:      skillFiles,
		ScriptApprovals: scriptApprovals,
		Tx:              tx,
		Events:          events,
		Audit:           aud,
		Index:           skillIndex,
		Clock:           clock,
	})
	if err != nil {
		t.Fatalf("skillstore.New: %v", err)
	}

	routinesRepo := fakes.NewMemoryRepo[routines.Routine](
		func(r routines.Routine) string { return r.ID },
		fakes.WithTx[routines.Routine](tx),
	)
	triggersRepo := fakes.NewMemoryRepo[routines.RoutineTrigger](
		func(tr routines.RoutineTrigger) string { return tr.ID },
		fakes.WithTx[routines.RoutineTrigger](tx),
	)
	policiesRepo := fakes.NewMemoryRepo[approvals.PolicyRule](
		func(p approvals.PolicyRule) string { return p.ID },
		fakes.WithTx[approvals.PolicyRule](tx),
	)

	revocations := install.NewMemoryRevocationList(clock)
	bus := fakes.NewMemoryBus(clock)
	pluginDir := filepath.Join(t.TempDir(), "plugins")
	var logBuf bytes.Buffer
	logger := slog.New(slog.NewJSONHandler(&logBuf, nil))

	inst, err := install.New(install.Config{
		Plugins:         pluginsRepo,
		MCPServers:      mcpMgr,
		Skills:          skStore,
		ScriptApprovals: scriptApprovals,
		Routines:        routinesRepo,
		RoutineTriggers: triggersRepo,
		Policies:        policiesRepo,
		Revocations:     revocations,
		PluginDir:       pluginDir,
		DefaultBotID:    seededBotAtlas,
		ValidateOpts:    []bundle.ValidateOption{bundle.WithResolver(offlinePublicResolver{})},
		Tx:              tx,
		Events:          events,
		Bus:             bus,
		Audit:           aud,
		Clock:           clock,
		Logger:          logger,
	})
	if err != nil {
		t.Fatalf("install.NewInstaller: %v", err)
	}

	return &seededPluginStack{
		repoRoot:     repoRoot,
		pubKey:       pub,
		privKey:      priv,
		clock:        clock,
		pluginsRepo:  pluginsRepo,
		mcpMgr:       mcpMgr,
		skillIndex:   skillIndex,
		skillStore:   skStore,
		policiesRepo: policiesRepo,
		events:       events,
		audit:        aud,
		installer:    inst,
		pluginDir:    pluginDir,
		logBuf:       &logBuf,
		logger:       logger,
	}
}

func compileInstalledPolicies(t *testing.T, ctx context.Context, repo *fakes.MemoryRepo[approvals.PolicyRule]) *polcel.RuleSet {
	t.Helper()
	page, err := repo.List(ctx, ports.ListOpts{Limit: 200})
	if err != nil {
		t.Fatalf("list installed policy rules: %v", err)
	}
	specs := make([]polcel.RuleSpec, 0, len(page.Items))
	for _, r := range page.Items {
		reason := ""
		if r.Reason != nil {
			reason = *r.Reason
		}
		specs = append(specs, polcel.RuleSpec{
			ID:                r.RuleID,
			RecordID:          r.ID,
			RawScope:          r.Scope,
			When:              r.WhenCEL,
			RawThen:           r.Then,
			Reason:            reason,
			GrantedOnKindCard: r.GrantedOnKindCard,
			Version:           r.Version,
		})
	}
	rs, err := polcel.Compile(specs)
	if err != nil {
		t.Fatalf("compile installed CEL policies: %v", err)
	}
	return rs
}

// --- AC-1: Given the five plugin folders, when each is validated and installed on the seeded stack, then all succeed. ---

func TestAC1_ValidateAndInstallAllFiveFirstPartyPlugins(t *testing.T) {
	stack := newSeededPluginStack(t)
	ctx := ports.WithAccount(context.Background(), seededAccountAcme)

	// 1. Validate all five first-party plugin folders directly from disk.
	validated, err := firstparty.ValidateAll(ctx, stack.repoRoot,
		firstparty.WithLogger(stack.logger),
		firstparty.WithValidateOptions(bundle.WithResolver(offlinePublicResolver{})),
		firstparty.WithLogContext(seededAccountAcme, seededBotAtlas, seededRunID),
	)
	if err != nil {
		t.Fatalf("ValidateAll failed: %v", err)
	}
	if len(validated) != 5 {
		t.Fatalf("expected 5 validated first-party plugins, got %d", len(validated))
	}

	// Verify deterministic .tar.zst pack + round-trip digest stability for all five plugins.
	for _, vp := range validated {
		var archive bytes.Buffer
		if err := bundle.Pack(vp.Bundle, &archive); err != nil {
			t.Fatalf("bundle.Pack(%s): %v", vp.Descriptor.Name, err)
		}
		roundTrip, err := bundle.ReadTarZst(bytes.NewReader(archive.Bytes()))
		if err != nil {
			t.Fatalf("bundle.ReadTarZst(%s): %v", vp.Descriptor.Name, err)
		}
		if roundTrip.CanonicalDigest() != vp.Bundle.CanonicalDigest() {
			t.Fatalf("plugin %s digest drift after pack/read: got %s want %s",
				vp.Descriptor.Name, roundTrip.CanonicalDigest(), vp.Bundle.CanonicalDigest())
		}
	}

	// 2. Install all five plugins on the seeded stack (acme / atlas / owner@acme.test).
	results, err := firstparty.InstallAll(ctx, stack.installer, stack.repoRoot, firstparty.InstallAllRequest{
		SigningKey:     stack.privKey,
		PublicKey:      stack.pubKey,
		Actor:          seededPersona,
		BotID:          seededBotAtlas,
		Scope:          "account",
		RunID:          seededRunID,
		ConversationID: seededConvID,
		ValidateOpts:   []bundle.ValidateOption{bundle.WithResolver(offlinePublicResolver{})},
	}, firstparty.WithLogger(stack.logger))
	if err != nil {
		t.Fatalf("InstallAll failed: %v", err)
	}
	if len(results) != 5 {
		t.Fatalf("expected 5 installed plugin results, got %d", len(results))
	}

	// 3. Assert every installed plugin is active, unpacked, and accounted for.
	installedByName := make(map[string]*install.InstallResult, len(results))
	for _, res := range results {
		installedByName[res.Plugin.Name] = res
		if res.State.Status != install.StatusActive || !res.Plugin.SignatureOK {
			t.Fatalf("plugin %s state.status = %q signature_ok=%v, want %q/true",
				res.Plugin.Name, res.State.Status, res.Plugin.SignatureOK, install.StatusActive)
		}
		if _, err := os.Stat(filepath.Join(res.UnpackDir, "plugin.json")); err != nil {
			t.Fatalf("plugin %s unpack missing plugin.json at %s: %v", res.Plugin.Name, res.UnpackDir, err)
		}
	}
	for _, wantName := range firstparty.Names() {
		if _, ok := installedByName[wantName]; !ok {
			t.Fatalf("expected installed plugin %q, missing from results", wantName)
		}
	}

	// 4. Assert MCP servers are registered disabled by default with exact transport & placement.
	servers, err := stack.mcpMgr.List(ctx)
	if err != nil {
		t.Fatalf("mcpMgr.List: %v", err)
	}
	if len(servers) != 4 {
		t.Fatalf("expected 4 registered MCP servers (github, slack, filesystem, postgres), got %d", len(servers))
	}
	srvByName := make(map[string]registry.ServerConfig, len(servers))
	for _, srv := range servers {
		srvByName[srv.Name] = srv
		if srv.Enabled {
			t.Fatalf("MCP server %q must be registered disabled until tested", srv.Name)
		}
	}
	if srvByName["github"].Transport != registry.TransportStreamableHTTP || srvByName["github"].URL != "https://api.githubcopilot.com/mcp/" {
		t.Fatalf("unexpected github MCP server config: %+v", srvByName["github"])
	}
	if srvByName["slack"].Transport != registry.TransportStreamableHTTP || srvByName["slack"].URL != "https://mcp.slack.com/mcp" {
		t.Fatalf("unexpected slack MCP server config: %+v", srvByName["slack"])
	}
	if srvByName["filesystem"].Transport != registry.TransportStdio || srvByName["filesystem"].RunsOn != registry.RunsOnHost {
		t.Fatalf("filesystem server must be stdio on host, got transport=%s runsOn=%s",
			srvByName["filesystem"].Transport, srvByName["filesystem"].RunsOn)
	}
	if !slices.Contains(srvByName["filesystem"].Args, "@modelcontextprotocol/server-filesystem@2025.3.28") {
		t.Fatalf("filesystem server must be pinned by version, got args=%v", srvByName["filesystem"].Args)
	}
	pgSrv := srvByName["postgres"]
	if pgSrv.Transport != registry.TransportStdio {
		t.Fatalf("postgres server must be stdio, got %+v", pgSrv)
	}
	if !slices.Contains(pgSrv.Args, "@modelcontextprotocol/server-postgres@0.6.2") {
		t.Fatalf("postgres server must be pinned by version, got args=%v", pgSrv.Args)
	}
	if slices.Contains(pgSrv.Args, "--read-only") {
		t.Fatalf("postgres server must not pass unsupported --read-only CLI flag, got args=%v", pgSrv.Args)
	}
	if len(pgSrv.Args) < 3 {
		t.Fatalf("postgres server must pass positional PostgreSQL connection URL, got args=%v", pgSrv.Args)
	}
	pgURL, err := url.Parse(pgSrv.Args[len(pgSrv.Args)-1])
	if err != nil || (pgURL.Scheme != "postgresql" && pgURL.Scheme != "postgres") || pgURL.Host == "" {
		t.Fatalf("postgres server positional arg must be a valid PostgreSQL URL, got %q (err=%v)", pgSrv.Args[len(pgSrv.Args)-1], err)
	}
	if pgURL.User != nil {
		t.Fatalf("postgres server default URL must not embed credentials, got %q", pgSrv.Args[len(pgSrv.Args)-1])
	}
	if !strings.Contains(pgURL.Query().Get("options"), "default_transaction_read_only=on") {
		t.Fatalf("postgres server default URL must enforce default_transaction_read_only=on, got %q", pgSrv.Args[len(pgSrv.Args)-1])
	}

	// 5. Assert all 8 skills across the 5 plugins are indexed.
	wantSkills := []string{
		"triage-issues",
		"channel-summary",
		"workspace-files",
		"query-postgres",
		"linkedin-post",
		"linkedin-notifications",
		"facebook-page-post",
		"x-post",
	}
	indexed := stack.skillIndex.Summaries()
	indexedNames := make(map[string]bool, len(indexed))
	for _, s := range indexed {
		indexedNames[s.Name] = true
	}
	for _, want := range wantSkills {
		if !indexedNames[want] {
			t.Fatalf("expected skill %q in skill index, got %v", want, indexedNames)
		}
	}

	// 6. Assert plugin CEL rules were installed and postgres read-only default blocks non-read actions.
	rs := compileInstalledPolicies(t, ctx, stack.policiesRepo)
	pol := polengine.New(polengine.WithRuleSet(rs))
	decRead, err := pol.Decide(ctx, ports.PolicyRequest{
		AccountID: seededAccountAcme,
		BotID:     seededBotAtlas,
		RunID:     seededRunID,
		Origin:    "user",
		Mode:      ports.PolicyModeFull,
		Kind:      ports.ActionKindRead,
		Call:      ports.ToolCall{ID: "tc_pg_read", Name: "postgres__query"},
	})
	if err != nil {
		t.Fatalf("Decide postgres read: %v", err)
	}
	if decRead.Outcome != ports.PolicyOutcomeAllow {
		t.Fatalf("postgres read in full mode outcome = %s, want allow", decRead.Outcome)
	}
	decWrite, err := pol.Decide(ctx, ports.PolicyRequest{
		AccountID: seededAccountAcme,
		BotID:     seededBotAtlas,
		RunID:     seededRunID,
		Origin:    "user",
		Mode:      ports.PolicyModeFull,
		Kind:      ports.ActionKindChange,
		Call:      ports.ToolCall{ID: "tc_pg_write", Name: "postgres__execute"},
	})
	if err != nil {
		t.Fatalf("Decide postgres write: %v", err)
	}
	if decWrite.Outcome != ports.PolicyOutcomeDeny {
		t.Fatalf("postgres non-read action must be blocked by read-only CEL rule, got %s (%s)", decWrite.Outcome, decWrite.Reason)
	}

	// 7. Assert plugin.installed events & structured plg.plg_firstparty logs.
	if got := stack.events.countType("plugin.installed"); got != 5 {
		t.Fatalf("plugin.installed event count = %d, want 5", got)
	}
	logText := stack.logBuf.String()
	if !strings.Contains(logText, firstparty.LogEvent) {
		t.Fatalf("expected structured log event %q in logs", firstparty.LogEvent)
	}
	if !strings.Contains(logText, seededAccountAcme) || !strings.Contains(logText, seededBotAtlas) || !strings.Contains(logText, seededRunID) {
		t.Fatalf("expected account_id, bot_id, run_id in %q logs", firstparty.LogEvent)
	}
}

// --- AC-2: Given the linkedin-post skill, when it reaches the post step, then it always requests a publish approval regardless of mode. ---

func TestAC2_LinkedInPostAlwaysRequestsPublishApprovalRegardlessOfMode(t *testing.T) {
	stack := newSeededPluginStack(t)
	ctx := ports.WithAccount(context.Background(), seededAccountAcme)

	// Install all first-party plugins so linkedin-post and social-publish CEL policy come from the installed stack.
	if _, err := firstparty.InstallAll(ctx, stack.installer, stack.repoRoot, firstparty.InstallAllRequest{
		SigningKey:   stack.privKey,
		PublicKey:    stack.pubKey,
		Actor:        seededPersona,
		BotID:        seededBotAtlas,
		Scope:        "account",
		RunID:        seededRunID,
		ValidateOpts: []bundle.ValidateOption{bundle.WithResolver(offlinePublicResolver{})},
	}); err != nil {
		t.Fatalf("InstallAll: %v", err)
	}

	// Load linkedin-post directly from the installed first-party plugin folder.
	socialBundle, err := firstparty.Load(stack.repoRoot, firstparty.PluginSocialWeb)
	if err != nil {
		t.Fatalf("Load hugo-social-web: %v", err)
	}
	report, err := bundle.Validate(ctx, socialBundle, bundle.WithResolver(offlinePublicResolver{}))
	if err != nil {
		t.Fatalf("Validate hugo-social-web: %v", err)
	}
	var linkedInSkill *loader.Skill
	for _, sk := range report.Skills {
		if sk.Name == "linkedin-post" {
			linkedInSkill = sk
			break
		}
	}
	if linkedInSkill == nil {
		t.Fatalf("linkedin-post skill not found in hugo-social-web")
	}

	rs := compileInstalledPolicies(t, ctx, stack.policiesRepo)
	modes := []ports.PolicyMode{
		ports.PolicyModeAsk,
		ports.PolicyModeAuto,
		ports.PolicyModeFull,
	}

	for _, mode := range modes {
		t.Run("mode_"+string(mode)+"_denied_blocks_post", func(t *testing.T) {
			sess := loadSiteFixtureSession(t, stack.repoRoot, "linkedin-feed.json")
			taintTracker := taint.New()
			snapSvc := snapshot.NewService(snapshot.Config{Taint: taintTracker})
			memAudit := actions.NewMemoryAuditRecorder()
			autoRev := &alwaysAllowAutoReviewer{}
			pol := polengine.New(
				polengine.WithRuleSet(rs),
				polengine.WithAutoReviewer(autoRev),
			)
			appr := &recordingApprovals{
				decide: func(req ports.ApprovalRequest) ports.ApprovalAnswer {
					if req.Decision.Kind == ports.ActionKindPublish {
						return ports.ApprovalAnswer{
							Kind:    ports.ApprovalDeny,
							Allowed: false,
							Note:    "human denied publish",
						}
					}
					return ports.ApprovalAnswer{
						Kind:    ports.ApprovalAllowOnce,
						Allowed: true,
					}
				},
			}
			actSvc := actions.NewService(actions.Config{
				Snapshots:    snapSvc,
				Policy:       pol,
				Approvals:    appr,
				Audit:        memAudit,
				TaintTracker: taintTracker,
			})
			clk := newRecordingClock(time.Date(2026, 12, 12, 12, 30, 0, 0, time.UTC))
			runner, err := replay.NewRunner(replay.RunnerConfig{
				Actions:      actSvc,
				Policy:       pol,
				Approvals:    appr,
				Audit:        memAudit,
				TaintTracker: taintTracker,
				Clock:        clk,
			})
			if err != nil {
				t.Fatalf("replay.NewRunner: %v", err)
			}

			res, runErr := runner.Run(ctx, replay.RunRequest{
				AccountID:      seededAccountAcme,
				BotID:          seededBotAtlas,
				ConversationID: seededConvID,
				RunID:          seededRunID + "_" + string(mode) + "_deny",
				Origin:         "user",
				Skill:          linkedInSkill,
				Params: map[string]any{
					"text": "Shipping HuGo first-party plugins with deterministic replay!",
				},
				Target: actions.Target{
					AccountID:      seededAccountAcme,
					BotID:          seededBotAtlas,
					ConversationID: seededConvID,
					RunID:          seededRunID + "_" + string(mode) + "_deny",
					Origin:         "user",
					Mode:           mode,
					BrowserID:      seededBotAtlas,
					BrowserSession: sess,
				},
			})
			if !errors.Is(runErr, actions.ErrApprovalDenied) {
				t.Fatalf("mode %s: expected ErrApprovalDenied, got err=%v res=%+v", mode, runErr, res)
			}
			if res.Outcome != replay.OutcomeApprovalDenied {
				t.Fatalf("mode %s: outcome = %s, want %s", mode, res.Outcome, replay.OutcomeApprovalDenied)
			}
			if res.ModelCalls != 0 || res.FellBack {
				t.Fatalf("mode %s: denied publish must never fall back to guided mode (modelCalls=%d fellBack=%v)",
					mode, res.ModelCalls, res.FellBack)
			}
			if sess.ClickCount("e13") != 0 {
				t.Fatalf("mode %s: Post button (e13) must not be clicked when approval denied, got %d", mode, sess.ClickCount("e13"))
			}

			reqs := appr.Requests()
			foundPublish := false
			for _, ar := range reqs {
				if ar.Decision.Kind == ports.ActionKindPublish {
					foundPublish = true
					break
				}
			}
			if !foundPublish {
				t.Fatalf("mode %s: expected a publish approval request before post step, got %+v", mode, reqs)
			}
		})

		t.Run("mode_"+string(mode)+"_approved_publishes_once", func(t *testing.T) {
			sess := loadSiteFixtureSession(t, stack.repoRoot, "linkedin-feed.json")
			taintTracker := taint.New()
			snapSvc := snapshot.NewService(snapshot.Config{Taint: taintTracker})
			memAudit := actions.NewMemoryAuditRecorder()
			autoRev := &alwaysAllowAutoReviewer{}
			pol := polengine.New(
				polengine.WithRuleSet(rs),
				polengine.WithAutoReviewer(autoRev),
			)
			appr := &recordingApprovals{
				answer: ports.ApprovalAnswer{
					Kind:    ports.ApprovalAllowOnce,
					Allowed: true,
				},
			}
			actSvc := actions.NewService(actions.Config{
				Snapshots:    snapSvc,
				Policy:       pol,
				Approvals:    appr,
				Audit:        memAudit,
				TaintTracker: taintTracker,
			})
			clk := newRecordingClock(time.Date(2026, 12, 12, 12, 45, 0, 0, time.UTC))
			runner, err := replay.NewRunner(replay.RunnerConfig{
				Actions:      actSvc,
				Policy:       pol,
				Approvals:    appr,
				Audit:        memAudit,
				TaintTracker: taintTracker,
				Clock:        clk,
			})
			if err != nil {
				t.Fatalf("replay.NewRunner: %v", err)
			}

			postText := "Announcing HuGo v1 first-party social-web skills (" + string(mode) + ")"
			res, runErr := runner.Run(ctx, replay.RunRequest{
				AccountID:      seededAccountAcme,
				BotID:          seededBotAtlas,
				ConversationID: seededConvID,
				RunID:          seededRunID + "_" + string(mode) + "_allow",
				Origin:         "user",
				Skill:          linkedInSkill,
				Params: map[string]any{
					"text": postText,
				},
				Target: actions.Target{
					AccountID:      seededAccountAcme,
					BotID:          seededBotAtlas,
					ConversationID: seededConvID,
					RunID:          seededRunID + "_" + string(mode) + "_allow",
					Origin:         "user",
					Mode:           mode,
					BrowserID:      seededBotAtlas,
					BrowserSession: sess,
				},
			})
			if runErr != nil {
				t.Fatalf("mode %s: approved linkedin-post failed: %v", mode, runErr)
			}
			if !res.Completed || res.Outcome != replay.OutcomeFastOK {
				t.Fatalf("mode %s: expected completed fast_ok, got completed=%v outcome=%s", mode, res.Completed, res.Outcome)
			}
			if res.ModelCalls != 0 {
				t.Fatalf("mode %s: expected 0 model calls, got %d", mode, res.ModelCalls)
			}
			if sess.TypedValue("e11") != postText {
				t.Fatalf("mode %s: typed post text = %q, want %q", mode, sess.TypedValue("e11"), postText)
			}
			if sess.ClickCount("e13") != 1 {
				t.Fatalf("mode %s: Post button click count = %d, want 1", mode, sess.ClickCount("e13"))
			}

			reqs := appr.Requests()
			foundPublish := false
			for _, ar := range reqs {
				if ar.Decision.Kind == ports.ActionKindPublish {
					foundPublish = true
					break
				}
			}
			if !foundPublish {
				t.Fatalf("mode %s: expected publish approval request even when approved, got %+v", mode, reqs)
			}
		})
	}
}

// --- AC-3: All social-web site skills run against offline fixture sites, honor pace limits, and satisfy NFRs. ---

func TestAC3_SiteSkillsFixtureReplayAndNFRCompliance(t *testing.T) {
	stack := newSeededPluginStack(t)
	ctx := ports.WithAccount(context.Background(), seededAccountAcme)

	if _, err := firstparty.InstallAll(ctx, stack.installer, stack.repoRoot, firstparty.InstallAllRequest{
		SigningKey:   stack.privKey,
		PublicKey:    stack.pubKey,
		Actor:        seededPersona,
		BotID:        seededBotAtlas,
		Scope:        "account",
		RunID:        seededRunID,
		ValidateOpts: []bundle.ValidateOption{bundle.WithResolver(offlinePublicResolver{})},
	}); err != nil {
		t.Fatalf("InstallAll: %v", err)
	}

	socialBundle, err := firstparty.Load(stack.repoRoot, firstparty.PluginSocialWeb)
	if err != nil {
		t.Fatalf("Load hugo-social-web: %v", err)
	}
	report, err := bundle.Validate(ctx, socialBundle, bundle.WithResolver(offlinePublicResolver{}))
	if err != nil {
		t.Fatalf("Validate hugo-social-web: %v", err)
	}
	skillByName := make(map[string]*loader.Skill, len(report.Skills))
	for _, sk := range report.Skills {
		skillByName[sk.Name] = sk
	}

	rs := compileInstalledPolicies(t, ctx, stack.policiesRepo)
	pol := polengine.New(polengine.WithRuleSet(rs))

	type siteCase struct {
		skillName          string
		fixtureFile        string
		params             map[string]any
		expectPublishAsk   bool
		wantMinDelayMs     int
		checkAfterComplete func(t *testing.T, sess *fixtureBrowserSession)
	}

	longTweet := strings.Repeat("a", 320)
	cases := []siteCase{
		{
			skillName:   "linkedin-post",
			fixtureFile: "linkedin-feed.json",
			params: map[string]any{
				"text":       "Launching HuGo with an attached architecture diagram.",
				"image_path": "/tmp/architecture.png",
			},
			expectPublishAsk: true,
			wantMinDelayMs:   800,
			checkAfterComplete: func(t *testing.T, sess *fixtureBrowserSession) {
				t.Helper()
				if got := sess.UploadedPaths("e12"); !slices.Equal(got, []string{"/tmp/architecture.png"}) {
					t.Fatalf("expected optional image upload on e12, got %v", got)
				}
				if sess.ClickCount("e13") != 1 {
					t.Fatalf("expected Post click count 1, got %d", sess.ClickCount("e13"))
				}
			},
		},
		{
			skillName:        "linkedin-notifications",
			fixtureFile:      "linkedin-notifications.json",
			params:           map[string]any{"max_items": 10},
			expectPublishAsk: false,
			wantMinDelayMs:   600,
			checkAfterComplete: func(t *testing.T, sess *fixtureBrowserSession) {
				t.Helper()
				if sess.ClickCount("e2") != 1 {
					t.Fatalf("expected All notifications tab clicked once, got %d", sess.ClickCount("e2"))
				}
			},
		},
		{
			skillName:   "facebook-page-post",
			fixtureFile: "facebook-page.json",
			params: map[string]any{
				"page_name": "Acme Official",
				"text":      "Weekly product changelog is live!",
			},
			expectPublishAsk: true,
			wantMinDelayMs:   1000,
			checkAfterComplete: func(t *testing.T, sess *fixtureBrowserSession) {
				t.Helper()
				if sess.ClickCount("e1") != 1 || sess.ClickCount("e2") != 0 {
					t.Fatalf("expected Acme Official (e1) selected once and Acme Support (e2) untouched, got e1=%d e2=%d",
						sess.ClickCount("e1"), sess.ClickCount("e2"))
				}
				if sess.TypedValue("e13") != "Weekly product changelog is live!" {
					t.Fatalf("unexpected Facebook post text on Acme Official: %q", sess.TypedValue("e13"))
				}
				if sess.ClickCount("e14") != 1 || sess.ClickCount("e24") != 0 {
					t.Fatalf("expected Facebook Post click count e14=1 e24=0, got e14=%d e24=%d",
						sess.ClickCount("e14"), sess.ClickCount("e24"))
				}
			},
		},
		{
			skillName:   "x-post",
			fixtureFile: "x-home.json",
			params: map[string]any{
				"text": longTweet,
			},
			expectPublishAsk: true,
			wantMinDelayMs:   900,
			checkAfterComplete: func(t *testing.T, sess *fixtureBrowserSession) {
				t.Helper()
				typed := sess.TypedValue("e1")
				if len(typed) != 280 {
					t.Fatalf("x-post must truncate text to 280 chars, got len=%d", len(typed))
				}
				if sess.ClickCount("e2") != 1 {
					t.Fatalf("expected X Post click count 1, got %d", sess.ClickCount("e2"))
				}
			},
		},
	}

	for _, tc := range cases {
		t.Run("site_skill_"+tc.skillName, func(t *testing.T) {
			sk, ok := skillByName[tc.skillName]
			if !ok {
				t.Fatalf("missing skill %q in hugo-social-web", tc.skillName)
			}
			if sk.Manifest == nil || sk.Manifest.Pace == nil || sk.Manifest.Pace.MinDelayMs != tc.wantMinDelayMs {
				t.Fatalf("skill %q pace.minDelayMs mismatch: got %+v want %d", tc.skillName, sk.Manifest.Pace, tc.wantMinDelayMs)
			}

			sess := loadSiteFixtureSession(t, stack.repoRoot, tc.fixtureFile)
			taintTracker := taint.New()
			snapSvc := snapshot.NewService(snapshot.Config{Taint: taintTracker})
			memAudit := actions.NewMemoryAuditRecorder()
			appr := &recordingApprovals{
				answer: ports.ApprovalAnswer{Kind: ports.ApprovalAllowOnce, Allowed: true},
			}
			actSvc := actions.NewService(actions.Config{
				Snapshots:    snapSvc,
				Policy:       pol,
				Approvals:    appr,
				Audit:        memAudit,
				TaintTracker: taintTracker,
			})
			clk := newRecordingClock(time.Date(2026, 12, 12, 13, 0, 0, 0, time.UTC))
			runner, err := replay.NewRunner(replay.RunnerConfig{
				Actions:      actSvc,
				Policy:       pol,
				Approvals:    appr,
				Audit:        memAudit,
				TaintTracker: taintTracker,
				Clock:        clk,
			})
			if err != nil {
				t.Fatalf("replay.NewRunner: %v", err)
			}

			res, err := runner.Run(ctx, replay.RunRequest{
				AccountID:      seededAccountAcme,
				BotID:          seededBotAtlas,
				ConversationID: seededConvID,
				RunID:          seededRunID + "_" + tc.skillName,
				Origin:         "user",
				Skill:          sk,
				Params:         tc.params,
				Target: actions.Target{
					AccountID:      seededAccountAcme,
					BotID:          seededBotAtlas,
					ConversationID: seededConvID,
					RunID:          seededRunID + "_" + tc.skillName,
					Origin:         "user",
					Mode:           ports.PolicyModeFull,
					BrowserID:      seededBotAtlas,
					BrowserSession: sess,
				},
			})
			if err != nil {
				t.Fatalf("skill %s replay failed: %v", tc.skillName, err)
			}
			if !res.Completed || res.Outcome != replay.OutcomeFastOK {
				t.Fatalf("skill %s expected fast_ok, got completed=%v outcome=%s", tc.skillName, res.Completed, res.Outcome)
			}
			if res.ModelCalls != 0 {
				t.Fatalf("skill %s expected 0 model calls, got %d", tc.skillName, res.ModelCalls)
			}

			// Verify pace delay was applied between steps.
			wantDelay := time.Duration(tc.wantMinDelayMs) * time.Millisecond
			delays := clk.RecordedDelays()
			if !slices.Contains(delays, wantDelay) {
				t.Fatalf("skill %s expected pace delay %v to be enforced, recorded delays=%v", tc.skillName, wantDelay, delays)
			}

			// Verify publish approval expectation.
			reqs := appr.Requests()
			hasPublish := false
			for _, ar := range reqs {
				if ar.Decision.Kind == ports.ActionKindPublish {
					hasPublish = true
					break
				}
			}
			if tc.expectPublishAsk && !hasPublish {
				t.Fatalf("skill %s expected publish approval request, got %+v", tc.skillName, reqs)
			}
			if !tc.expectPublishAsk && len(reqs) != 0 {
				t.Fatalf("read-only skill %s in full mode should not request approval, got %+v", tc.skillName, reqs)
			}

			tc.checkAfterComplete(t, sess)
		})
	}

	t.Run("facebook_page_post_selects_second_page", func(t *testing.T) {
		sk := skillByName["facebook-page-post"]
		sess := loadSiteFixtureSession(t, stack.repoRoot, "facebook-page.json")
		taintTracker := taint.New()
		snapSvc := snapshot.NewService(snapshot.Config{Taint: taintTracker})
		memAudit := actions.NewMemoryAuditRecorder()
		appr := &recordingApprovals{
			answer: ports.ApprovalAnswer{Kind: ports.ApprovalAllowOnce, Allowed: true},
		}
		actSvc := actions.NewService(actions.Config{
			Snapshots:    snapSvc,
			Policy:       pol,
			Approvals:    appr,
			Audit:        memAudit,
			TaintTracker: taintTracker,
		})
		clk := newRecordingClock(time.Date(2026, 12, 12, 13, 15, 0, 0, time.UTC))
		runner, err := replay.NewRunner(replay.RunnerConfig{
			Actions:      actSvc,
			Policy:       pol,
			Approvals:    appr,
			Audit:        memAudit,
			TaintTracker: taintTracker,
			Clock:        clk,
		})
		if err != nil {
			t.Fatalf("replay.NewRunner: %v", err)
		}

		res, err := runner.Run(ctx, replay.RunRequest{
			AccountID:      seededAccountAcme,
			BotID:          seededBotAtlas,
			ConversationID: seededConvID,
			RunID:          seededRunID + "_fb_support",
			Origin:         "user",
			Skill:          sk,
			Params: map[string]any{
				"page_name": "Acme Support",
				"text":      "Scheduled maintenance complete.",
			},
			Target: actions.Target{
				AccountID:      seededAccountAcme,
				BotID:          seededBotAtlas,
				ConversationID: seededConvID,
				RunID:          seededRunID + "_fb_support",
				Origin:         "user",
				Mode:           ports.PolicyModeFull,
				BrowserID:      seededBotAtlas,
				BrowserSession: sess,
			},
		})
		if err != nil || !res.Completed || res.Outcome != replay.OutcomeFastOK {
			t.Fatalf("expected fast_ok on Acme Support page, got err=%v res=%+v", err, res)
		}
		if sess.ClickCount("e2") != 1 || sess.ClickCount("e1") != 0 {
			t.Fatalf("expected Acme Support (e2) selected and Acme Official (e1) untouched, got e2=%d e1=%d",
				sess.ClickCount("e2"), sess.ClickCount("e1"))
		}
		if sess.TypedValue("e23") != "Scheduled maintenance complete." || sess.TypedValue("e13") != "" {
			t.Fatalf("expected text typed only on Acme Support composer, got e23=%q e13=%q",
				sess.TypedValue("e23"), sess.TypedValue("e13"))
		}
		if sess.ClickCount("e24") != 1 || sess.ClickCount("e14") != 0 {
			t.Fatalf("expected Post clicked only on Acme Support (e24=1 e14=0), got e24=%d e14=%d",
				sess.ClickCount("e24"), sess.ClickCount("e14"))
		}
	})

	t.Run("facebook_page_post_aborts_when_page_missing", func(t *testing.T) {
		sk := skillByName["facebook-page-post"]
		sess := loadSiteFixtureSession(t, stack.repoRoot, "facebook-page.json")
		taintTracker := taint.New()
		snapSvc := snapshot.NewService(snapshot.Config{Taint: taintTracker})
		memAudit := actions.NewMemoryAuditRecorder()
		appr := &recordingApprovals{
			answer: ports.ApprovalAnswer{Kind: ports.ApprovalAllowOnce, Allowed: true},
		}
		actSvc := actions.NewService(actions.Config{
			Snapshots:    snapSvc,
			Policy:       pol,
			Approvals:    appr,
			Audit:        memAudit,
			TaintTracker: taintTracker,
		})
		clk := newRecordingClock(time.Date(2026, 12, 12, 13, 20, 0, 0, time.UTC))
		runner, err := replay.NewRunner(replay.RunnerConfig{
			Actions:      actSvc,
			Policy:       pol,
			Approvals:    appr,
			Audit:        memAudit,
			TaintTracker: taintTracker,
			Clock:        clk,
		})
		if err != nil {
			t.Fatalf("replay.NewRunner: %v", err)
		}

		res, runErr := runner.Run(ctx, replay.RunRequest{
			AccountID:      seededAccountAcme,
			BotID:          seededBotAtlas,
			ConversationID: seededConvID,
			RunID:          seededRunID + "_fb_missing",
			Origin:         "user",
			Skill:          sk,
			Params: map[string]any{
				"page_name": "Nonexistent Page",
				"text":      "Must never post to the wrong page.",
			},
			Target: actions.Target{
				AccountID:      seededAccountAcme,
				BotID:          seededBotAtlas,
				ConversationID: seededConvID,
				RunID:          seededRunID + "_fb_missing",
				Origin:         "user",
				Mode:           ports.PolicyModeFull,
				BrowserID:      seededBotAtlas,
				BrowserSession: sess,
			},
		})
		if runErr == nil || res.Completed {
			t.Fatalf("expected missing target page to abort replay, got err=%v res=%+v", runErr, res)
		}
		if sess.ClickCount("e14") != 0 || sess.ClickCount("e24") != 0 {
			t.Fatalf("must never click Post on any page when target page is missing, got e14=%d e24=%d",
				sess.ClickCount("e14"), sess.ClickCount("e24"))
		}
		if len(appr.Requests()) != 0 {
			t.Fatalf("must abort at select-page before reaching publish approval, got %+v", appr.Requests())
		}
	})

	// Verify offline fixtures for GitHub and Slack exist in fixtures/data/ (no live vendors).
	for _, rel := range []string{
		filepath.Join("fixtures", "data", "integrations", "top20", "github.json"),
		filepath.Join("fixtures", "data", "integrations", "top20", "slack.json"),
	} {
		full := filepath.Join(stack.repoRoot, rel)
		if _, err := os.Stat(full); err != nil {
			t.Fatalf("expected offline integration fixture %s: %v", full, err)
		}
	}

	// Verify fail-closed catalog & error guards.
	if _, err := firstparty.Load(stack.repoRoot, "unknown-plugin"); !errors.Is(err, ports.ErrNotFound) {
		t.Fatalf("expected ErrNotFound for unknown plugin, got %v", err)
	}
	if _, err := firstparty.InstallAll(ctx, nil, stack.repoRoot, firstparty.InstallAllRequest{}); !errors.Is(err, ports.ErrInvalidInput) {
		t.Fatalf("expected ErrInvalidInput for nil installer, got %v", err)
	}
	cat := firstparty.Catalog()
	cat[0].Name = "mutated"
	if firstparty.Catalog()[0].Name != firstparty.PluginGitHub {
		t.Fatalf("Catalog() must return a defensive copy")
	}
}

func TestInstallAll_BotScopeNormalization(t *testing.T) {
	t.Run("bot_scope_with_bot_id_normalizes_and_installs", func(t *testing.T) {
		stack := newSeededPluginStack(t)
		ctx := ports.WithAccount(context.Background(), seededAccountAcme)

		results, err := firstparty.InstallAll(ctx, stack.installer, stack.repoRoot, firstparty.InstallAllRequest{
			SigningKey:   stack.privKey,
			PublicKey:    stack.pubKey,
			Actor:        seededPersona,
			BotID:        "atlas",
			Scope:        "bot",
			RunID:        seededRunID + "_bot_scope",
			ValidateOpts: []bundle.ValidateOption{bundle.WithResolver(offlinePublicResolver{})},
		})
		if err != nil {
			t.Fatalf("InstallAll(Scope=bot, BotID=atlas) failed: %v", err)
		}
		if len(results) != 5 {
			t.Fatalf("expected 5 installed plugins, got %d", len(results))
		}
		for _, res := range results {
			if res.State.Artifacts.Scope != "bot:atlas" || res.State.Artifacts.BotID != "atlas" {
				t.Fatalf("plugin %s artifacts scope=%q bot_id=%q, want bot:atlas / atlas",
					res.Plugin.Name, res.State.Artifacts.Scope, res.State.Artifacts.BotID)
			}
		}

		servers, err := stack.mcpMgr.List(ctx)
		if err != nil {
			t.Fatalf("mcpMgr.List: %v", err)
		}
		if len(servers) != 4 {
			t.Fatalf("expected 4 MCP servers, got %d", len(servers))
		}
		for _, srv := range servers {
			if srv.Scope != "bot:atlas" {
				t.Fatalf("MCP server %q scope = %q, want bot:atlas", srv.Name, srv.Scope)
			}
		}
	})

	t.Run("bot_scope_without_bot_id_rejected", func(t *testing.T) {
		stack := newSeededPluginStack(t)
		ctx := ports.WithAccount(context.Background(), seededAccountAcme)

		_, err := firstparty.InstallAll(ctx, stack.installer, stack.repoRoot, firstparty.InstallAllRequest{
			SigningKey:   stack.privKey,
			PublicKey:    stack.pubKey,
			Actor:        seededPersona,
			BotID:        "",
			Scope:        "bot",
			ValidateOpts: []bundle.ValidateOption{bundle.WithResolver(offlinePublicResolver{})},
		})
		if !errors.Is(err, ports.ErrInvalidInput) {
			t.Fatalf("expected ErrInvalidInput for Scope=bot with empty BotID, got %v", err)
		}
	})
}

func TestInstallAll_ExplicitBotPrefixScopeWithoutBotID(t *testing.T) {
	t.Run("explicit_bot_prefix_extracts_bot_id_and_logs", func(t *testing.T) {
		stack := newSeededPluginStack(t)
		ctx := ports.WithAccount(context.Background(), seededAccountAcme)

		// Installer has DefaultBotID=seededBotAtlas, so passing Scope="bot:scout"
		// with BotID="" must extract "scout" rather than colliding with DefaultBotID.
		results, err := firstparty.InstallAll(ctx, stack.installer, stack.repoRoot, firstparty.InstallAllRequest{
			SigningKey:   stack.privKey,
			PublicKey:    stack.pubKey,
			Actor:        seededPersona,
			BotID:        "",
			Scope:        "bot:scout",
			RunID:        seededRunID + "_bot_prefix",
			ValidateOpts: []bundle.ValidateOption{bundle.WithResolver(offlinePublicResolver{})},
		}, firstparty.WithLogger(stack.logger))
		if err != nil {
			t.Fatalf("InstallAll(Scope=bot:scout, BotID=\"\") failed: %v", err)
		}
		if len(results) != 5 {
			t.Fatalf("expected 5 installed plugins, got %d", len(results))
		}
		for _, res := range results {
			if res.State.Artifacts.Scope != "bot:scout" || res.State.Artifacts.BotID != "scout" {
				t.Fatalf("plugin %s artifacts scope=%q bot_id=%q, want bot:scout / scout",
					res.Plugin.Name, res.State.Artifacts.Scope, res.State.Artifacts.BotID)
			}
		}

		servers, err := stack.mcpMgr.List(ctx)
		if err != nil {
			t.Fatalf("mcpMgr.List: %v", err)
		}
		for _, srv := range servers {
			if srv.Scope != "bot:scout" {
				t.Fatalf("MCP server %q scope = %q, want bot:scout", srv.Name, srv.Scope)
			}
		}

		logText := stack.logBuf.String()
		if !strings.Contains(logText, `"msg":"`+firstparty.LogEvent+`"`) || !strings.Contains(logText, `"bot_id":"scout"`) {
			t.Fatalf("expected structured %q logs with bot_id=\"scout\", got: %s", firstparty.LogEvent, logText)
		}
	})

	t.Run("explicit_bot_prefix_with_empty_id_rejected", func(t *testing.T) {
		stack := newSeededPluginStack(t)
		ctx := ports.WithAccount(context.Background(), seededAccountAcme)

		_, err := firstparty.InstallAll(ctx, stack.installer, stack.repoRoot, firstparty.InstallAllRequest{
			SigningKey:   stack.privKey,
			PublicKey:    stack.pubKey,
			Actor:        seededPersona,
			BotID:        "",
			Scope:        "bot:   ",
			ValidateOpts: []bundle.ValidateOption{bundle.WithResolver(offlinePublicResolver{})},
		})
		if !errors.Is(err, ports.ErrInvalidInput) {
			t.Fatalf("expected ErrInvalidInput for empty bot:<id>, got %v", err)
		}
	})

	t.Run("explicit_bot_prefix_mismatched_bot_id_rejected", func(t *testing.T) {
		stack := newSeededPluginStack(t)
		ctx := ports.WithAccount(context.Background(), seededAccountAcme)

		_, err := firstparty.InstallAll(ctx, stack.installer, stack.repoRoot, firstparty.InstallAllRequest{
			SigningKey:   stack.privKey,
			PublicKey:    stack.pubKey,
			Actor:        seededPersona,
			BotID:        "atlas",
			Scope:        "bot:scout",
			ValidateOpts: []bundle.ValidateOption{bundle.WithResolver(offlinePublicResolver{})},
		})
		if !errors.Is(err, ports.ErrInvalidInput) {
			t.Fatalf("expected ErrInvalidInput for mismatched BotID vs bot:<id>, got %v", err)
		}
	})
}
