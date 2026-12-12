package install_test

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/hugo-ai/hugo/api/gen"
	"github.com/hugo-ai/hugo/internal/bot/eventlog"
	"github.com/hugo-ai/hugo/internal/mcp/registry"
	"github.com/hugo-ai/hugo/internal/plugins/bundle"
	"github.com/hugo-ai/hugo/internal/plugins/install"
	"github.com/hugo-ai/hugo/internal/policy/audit"
	"github.com/hugo-ai/hugo/internal/policy/taint"
	"github.com/hugo-ai/hugo/internal/skills/loader"
	skillstore "github.com/hugo-ai/hugo/internal/skills/store"
	"github.com/hugo-ai/hugo/internal/store/approvals"
	mcpskills "github.com/hugo-ai/hugo/internal/store/mcp-skills"
	"github.com/hugo-ai/hugo/internal/store/routines"
	"github.com/hugo-ai/hugo/pkg/ports"
	"github.com/hugo-ai/hugo/pkg/ports/core/fakes"
)

const (
	testAccountA = "01J0ACCTAAAAAAAAAAAAAAAAAA"
	testAccountB = "01J0ACCTBBBBBBBBBBBBBBBBBB"
	testBotAtlas = "01J0BOTATLAS00000000000001"
	testPersona  = "owner@acme.test"
)

// --- Test Harness & Doubles ---

type memEventSink struct {
	mu     sync.Mutex
	events []eventlog.AppendRequest
}

func (s *memEventSink) Append(_ context.Context, req eventlog.AppendRequest) (gen.EventEnvelope, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.events = append(s.events, req)
	return gen.EventEnvelope{
		Type: req.Event.Type(),
	}, nil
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

func (s *memEventSink) total() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return len(s.events)
}

type memAuditRecorder struct {
	mu      sync.Mutex
	entries []audit.Entry
	failErr error
}

func (a *memAuditRecorder) Record(_ context.Context, entry audit.Entry) (approvals.AuditEvent, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.failErr != nil {
		return approvals.AuditEvent{}, &audit.UnavailableError{Cause: a.failErr}
	}
	a.entries = append(a.entries, entry)
	return approvals.AuditEvent{
		ID:        mcpskills.NewULID(),
		AccountID: entry.AccountID,
		Actor:     entry.Actor,
		Action:    entry.Tool,
		Outcome:   entry.Outcome,
	}, nil
}

func (a *memAuditRecorder) countTool(tool string) int {
	a.mu.Lock()
	defer a.mu.Unlock()
	n := 0
	for _, e := range a.entries {
		if e.Tool == tool {
			n++
		}
	}
	return n
}

type failingRoutineRepo struct {
	ports.RoutineRepo[routines.Routine]
	failPut error
}

func (r *failingRoutineRepo) Put(ctx context.Context, item routines.Routine) error {
	if r.failPut != nil {
		return r.failPut
	}
	return r.RoutineRepo.Put(ctx, item)
}

type testEnv struct {
	clock           *fakes.FakeClock
	tx              *fakes.MemoryTx
	pluginsRepo     *fakes.MemoryRepo[mcpskills.PluginInstalled]
	mcpRepo         *fakes.MemoryRepo[mcpskills.MCPServer]
	mcpMgr          *registry.Manager
	skillsRepo      *fakes.MemoryRepo[mcpskills.Skill]
	revisionsRepo   *fakes.MemoryRepo[mcpskills.SkillRevision]
	blobs           *fakes.MemoryBlobs
	skillFiles      *fakes.MemorySkillFileRepo
	scriptApprovals *fakes.MemorySkillScriptApprovalRepo
	skillIndex      *loader.Index
	skillStore      *skillstore.Store
	routinesRepo    *fakes.MemoryRepo[routines.Routine]
	triggersRepo    *fakes.MemoryRepo[routines.RoutineTrigger]
	policiesRepo    *fakes.MemoryRepo[approvals.PolicyRule]
	revocations     *install.MemoryRevocationList
	events          *memEventSink
	bus             *fakes.MemoryBus
	audit           *memAuditRecorder
	taint           *taint.Tracker
	pluginDir       string
	logBuf          *bytes.Buffer
	noticesMu       sync.Mutex
	notices         []install.RevocationNotice
	installer       *install.Installer
}

func newTestEnv(t *testing.T, opts ...func(*install.Config)) *testEnv {
	t.Helper()
	clock := fakes.NewFakeClock(time.Date(2026, 12, 12, 10, 0, 0, 0, time.UTC))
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
	aud := &memAuditRecorder{}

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
		t.Fatalf("new skill store: %v", err)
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
	taintTracker := taint.New()
	pluginDir := filepath.Join(t.TempDir(), "plugins")
	var logBuf bytes.Buffer
	logger := slog.New(slog.NewJSONHandler(&logBuf, nil))

	env := &testEnv{
		clock:           clock,
		tx:              tx,
		pluginsRepo:     pluginsRepo,
		mcpRepo:         mcpRepo,
		mcpMgr:          mcpMgr,
		skillsRepo:      skillsRepo,
		revisionsRepo:   revisionsRepo,
		blobs:           blobs,
		skillFiles:      skillFiles,
		scriptApprovals: scriptApprovals,
		skillIndex:      skillIndex,
		skillStore:      skStore,
		routinesRepo:    routinesRepo,
		triggersRepo:    triggersRepo,
		policiesRepo:    policiesRepo,
		revocations:     revocations,
		events:          events,
		bus:             bus,
		audit:           aud,
		taint:           taintTracker,
		pluginDir:       pluginDir,
		logBuf:          &logBuf,
	}

	publicResolver := bundle.ResolverFunc(func(_ context.Context, _ string) ([]net.IPAddr, error) {
		return []net.IPAddr{{IP: net.ParseIP("93.184.216.34")}}, nil
	})

	cfg := install.Config{
		Plugins:         pluginsRepo,
		MCPServers:      mcpMgr,
		Skills:          skStore,
		ScriptApprovals: scriptApprovals,
		Routines:        routinesRepo,
		RoutineTriggers: triggersRepo,
		Policies:        policiesRepo,
		Revocations:     revocations,
		PluginDir:       pluginDir,
		DefaultBotID:    testBotAtlas,
		ValidateOpts: []bundle.ValidateOption{
			bundle.WithResolver(publicResolver),
			bundle.WithAllowedHosts("hugo.localtest.me"),
		},
		Tx:           tx,
		Events:       events,
		Bus:          bus,
		Audit:        aud,
		TaintChecker: taintTracker,
		Clock:        clock,
		Logger:       logger,
		OnNotice: func(_ context.Context, n install.RevocationNotice) {
			env.noticesMu.Lock()
			env.notices = append(env.notices, n)
			env.noticesMu.Unlock()
		},
	}
	for _, fn := range opts {
		fn(&cfg)
	}
	inst, err := install.New(cfg)
	if err != nil {
		t.Fatalf("new installer: %v", err)
	}
	env.installer = inst
	return env
}

func (e *testEnv) getNotices() []install.RevocationNotice {
	e.noticesMu.Lock()
	defer e.noticesMu.Unlock()
	cp := make([]install.RevocationNotice, len(e.notices))
	copy(cp, e.notices)
	return cp
}

func acctCtx(accountID string) context.Context {
	return ports.WithAccount(context.Background(), accountID)
}

func loadExampleAcmeBundle(t *testing.T) *bundle.Bundle {
	t.Helper()
	exampleDir := filepath.Join("..", "..", "..", "examples", "plugins", "acme-crm")
	b, err := bundle.ReadDir(exampleDir)
	if err != nil {
		t.Fatalf("read example acme-crm bundle: %v", err)
	}
	return b
}

func sha256Hex(b []byte) string {
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:])
}

func buildScriptPluginBundle(t *testing.T, version string, pyScript []byte, extraSites []string) *bundle.Bundle {
	t.Helper()
	scriptSHA := sha256Hex(pyScript)
	sites := append([]string{"hugo.localtest.me"}, extraSites...)

	pluginJSON, err := json.Marshal(map[string]any{
		"name":        "py-analytics",
		"version":     version,
		"description": "Analytics plugin with a bundled Python script.",
		"author":      map[string]string{"name": "Acme Analytics"},
		"license":     "Apache-2.0",
	})
	if err != nil {
		t.Fatalf("marshal plugin.json: %v", err)
	}
	mcpJSON, err := json.Marshal(map[string]any{
		"mcpServers": map[string]any{
			"analytics": map[string]any{
				"type": "streamable-http",
				"url":  "https://hugo.localtest.me/fake/mcp",
			},
		},
	})
	if err != nil {
		t.Fatalf("marshal mcp.json: %v", err)
	}
	hugoJSON, err := json.Marshal(map[string]any{
		"hugo":           "1",
		"minHugoVersion": "0.1.0",
		"permissions": map[string]any{
			"sites":       sites,
			"actionKinds": []string{"read", "exec"},
			"secrets": []map[string]string{
				{"name": "ANALYTICS_API_KEY", "label": "Analytics API Key"},
			},
			"skillScripts": []map[string]string{
				{
					"skill":   "data-prep",
					"script":  "scripts/transform.py",
					"runtime": "python3",
					"sha256":  scriptSHA,
				},
			},
		},
		"routines": []string{"routines/daily-prep.yaml"},
		"policies": []string{"policies/guard.cel.yaml"},
	})
	if err != nil {
		t.Fatalf("marshal hugo.json: %v", err)
	}

	routineYAML := []byte("name: Daily prep\ninstruction: Run data-prep on exported CSV.\ntriggers:\n  - kind: schedule\n    cron: \"0 9 * * *\"\n    tz: UTC\n")
	policyYAML := []byte("rules:\n  - id: analytics-read-allow\n    when: action.kind == \"read\" && action.site == \"hugo.localtest.me\"\n    then: allow\n    reason: read-only analytics fetch\n")

	manifestJSON, err := json.Marshal(map[string]any{
		"id":      "data-prep",
		"version": version,
		"scripts": []map[string]any{
			{
				"path":        "scripts/transform.py",
				"runtime":     "python3",
				"description": "Transform exported CSV data.",
				"actionKinds": []string{"read"},
			},
		},
	})
	if err != nil {
		t.Fatalf("marshal skill manifest.json: %v", err)
	}

	skillMD := []byte("---\nname: data-prep\ndescription: Prepare analytics datasets using transform.py.\n---\n\nRun scripts/transform.py on the exported CSV.\n")

	b, err := bundle.ReadFiles("py-analytics-"+version, []bundle.InputFile{
		{Path: "plugin.json", Content: pluginJSON, Mode: 0o644},
		{Path: "mcp.json", Content: mcpJSON, Mode: 0o644},
		{Path: "hugo.json", Content: hugoJSON, Mode: 0o644},
		{Path: "routines/daily-prep.yaml", Content: routineYAML, Mode: 0o644},
		{Path: "policies/guard.cel.yaml", Content: policyYAML, Mode: 0o644},
		{Path: "skills/data-prep/SKILL.md", Content: skillMD, Mode: 0o644},
		{Path: "skills/data-prep/manifest.json", Content: manifestJSON, Mode: 0o644},
		{Path: "skills/data-prep/scripts/transform.py", Content: pyScript, Mode: 0o755},
	})
	if err != nil {
		t.Fatalf("ReadFiles py-analytics: %v", err)
	}
	return b
}

// --- AC-1: Signed example plugin + consent => server disabled, skill available, routine paused ---

func TestAC1_InstallSignedExamplePluginWithConsent(t *testing.T) {
	env := newTestEnv(t)
	ctx := acctCtx(testAccountA)

	dirBundle := loadExampleAcmeBundle(t)

	// Pack into .hugoplugin (tar.zst) and read back to confirm identical canonical digest.
	var archive bytes.Buffer
	if err := bundle.Pack(dirBundle, &archive); err != nil {
		t.Fatalf("pack example bundle: %v", err)
	}
	b, err := bundle.ReadTarZst(&archive)
	if err != nil {
		t.Fatalf("read packed tar.zst: %v", err)
	}
	if b.Digest != dirBundle.Digest {
		t.Fatalf("packed digest mismatch: dir=%s tar=%s", dirBundle.CanonicalDigest(), b.CanonicalDigest())
	}

	pub, priv, err := install.GenerateKeyPair()
	if err != nil {
		t.Fatalf("generate keypair: %v", err)
	}
	sig, err := install.Sign(b, priv)
	if err != nil {
		t.Fatalf("sign bundle: %v", err)
	}

	// Write and read .sig sidecar file round-trip.
	sigPath := filepath.Join(t.TempDir(), "acme-crm-1.4.0.hugoplugin.sig")
	sigEnv, err := install.NewSignatureEnvelope(b, sig, "key-acme-1", "acme")
	if err != nil {
		t.Fatalf("new signature envelope: %v", err)
	}
	if err := install.WriteSignatureFile(sigPath, sigEnv); err != nil {
		t.Fatalf("write sig file: %v", err)
	}
	readEnv, readSig, err := install.ReadSignatureFile(sigPath)
	if err != nil {
		t.Fatalf("read sig file: %v", err)
	}
	if readEnv.Digest != b.CanonicalDigest() || !bytes.Equal(readSig, sig) {
		t.Fatalf("sig file round-trip mismatch")
	}

	// Preview install card before granting consent — must write nothing.
	card, err := env.installer.PreviewInstall(ctx, install.InstallRequest{
		Bundle:    b,
		Signature: readSig,
		PublicKey: pub,
		Publisher: "acme",
		Verified:  true,
	})
	if err != nil {
		t.Fatalf("PreviewInstall: %v", err)
	}
	if card.PluginName != "acme-crm" || card.Version != "1.4.0" || !card.SignatureOK || !card.Verified {
		t.Fatalf("unexpected card header: %+v", card)
	}
	if len(card.MCPServers) != 1 || card.MCPServers[0].Name != "acme" || card.MCPServers[0].EnabledByDefault {
		t.Fatalf("expected 1 disabled-by-default MCP server on card, got %+v", card.MCPServers)
	}
	if len(card.Skills) != 1 || card.Skills[0].Name != "export-leads" {
		t.Fatalf("expected export-leads skill on card, got %+v", card.Skills)
	}
	if len(card.Routines) != 1 || card.Routines[0].Name != "Weekly pipeline" || !card.Routines[0].PausedByDefault {
		t.Fatalf("expected 1 paused-by-default routine on card, got %+v", card.Routines)
	}

	// Perform transactional install with explicit consent from persona owner@acme.test.
	consent := install.ConsentFromCard(card, testPersona, false)
	res, err := env.installer.Install(ctx, install.InstallRequest{
		Bundle:         b,
		Signature:      readSig,
		PublicKey:      pub,
		Publisher:      "acme",
		Verified:       true,
		Consent:        consent,
		BotID:          testBotAtlas,
		RunID:          "run-ac1",
		IdempotencyKey: "idem-acme-1.4.0",
	})
	if err != nil {
		t.Fatalf("Install: %v", err)
	}

	// 1. MCP server is listed DISABLED until tested.
	servers, err := env.mcpMgr.List(ctx)
	if err != nil {
		t.Fatalf("mcp list: %v", err)
	}
	if len(servers) != 1 {
		t.Fatalf("expected 1 MCP server, got %d", len(servers))
	}
	if servers[0].Name != "acme" || servers[0].Enabled {
		t.Fatalf("expected MCP server 'acme' listed disabled, got name=%q enabled=%v", servers[0].Name, servers[0].Enabled)
	}
	if servers[0].Source != "plugin:acme-crm@1.4.0" {
		t.Fatalf("unexpected MCP server source %q", servers[0].Source)
	}

	// 2. Skill is available in store AND live progressive-disclosure index.
	if len(res.Skills) != 1 || !res.Skills[0].Enabled || res.Skills[0].Name != "export-leads" {
		t.Fatalf("expected enabled export-leads skill, got %+v", res.Skills)
	}
	if _, ok := env.skillIndex.Get("export-leads"); !ok {
		t.Fatalf("expected export-leads skill available in live skill index")
	}

	// 3. Routine is added PAUSED (`Enabled == false`) with its schedule trigger.
	routinesPage, err := env.routinesRepo.List(ctx, ports.ListOpts{})
	if err != nil {
		t.Fatalf("list routines: %v", err)
	}
	if len(routinesPage.Items) != 1 {
		t.Fatalf("expected 1 routine, got %d", len(routinesPage.Items))
	}
	rt := routinesPage.Items[0]
	if rt.Name != "Weekly pipeline" || rt.Enabled || rt.BotID != testBotAtlas {
		t.Fatalf("expected paused routine 'Weekly pipeline' for atlas, got %+v", rt)
	}
	trigsPage, err := env.triggersRepo.List(ctx, ports.ListOpts{})
	if err != nil {
		t.Fatalf("list routine triggers: %v", err)
	}
	if len(trigsPage.Items) != 1 || trigsPage.Items[0].RoutineID != rt.ID || trigsPage.Items[0].Kind != "schedule" {
		t.Fatalf("expected 1 schedule trigger bound to routine, got %+v", trigsPage.Items)
	}

	// 4. Bundle unpacked safely into `<PluginDir>/acme-crm@1.4.0/`.
	unpackedManifest := filepath.Join(env.pluginDir, "acme-crm@1.4.0", "plugin.json")
	if _, err := os.Stat(unpackedManifest); err != nil {
		t.Fatalf("expected unpacked plugin.json at %s: %v", unpackedManifest, err)
	}

	// 5. `plugins_installed` record, audit row, events, and structured log verified.
	storedRow, storedState, err := env.installer.Get(ctx, "acme-crm")
	if err != nil {
		t.Fatalf("Get installed plugin: %v", err)
	}
	if storedRow.Version != "1.4.0" || !storedRow.SignatureOK || storedRow.Digest != b.CanonicalDigest() {
		t.Fatalf("unexpected plugins_installed row: %+v", storedRow)
	}
	if storedState.Status != install.StatusActive {
		t.Fatalf("expected active plugin status, got %q", storedState.Status)
	}
	if env.audit.countTool("plugin_install") != 1 {
		t.Fatalf("expected 1 plugin_install audit row, got %d", env.audit.countTool("plugin_install"))
	}
	if env.events.countType("plugin.installed") != 1 {
		t.Fatalf("expected 1 plugin.installed event, got %d", env.events.countType("plugin.installed"))
	}
	if !strings.Contains(env.logBuf.String(), `"msg":"plg.plg_install"`) || !strings.Contains(env.logBuf.String(), `"outcome":"ok"`) {
		t.Fatalf("expected structured plg.plg_install log, got %s", env.logBuf.String())
	}

	// 6. Idempotent replay with same IdempotencyKey succeeds without duplicating artifacts.
	replay, err := env.installer.Install(ctx, install.InstallRequest{
		Bundle:         b,
		Signature:      readSig,
		PublicKey:      pub,
		Publisher:      "acme",
		Verified:       true,
		Consent:        consent,
		BotID:          testBotAtlas,
		RunID:          "run-ac1",
		IdempotencyKey: "idem-acme-1.4.0",
	})
	if err != nil {
		t.Fatalf("idempotent replay Install: %v", err)
	}
	if !replay.Idempotent || replay.Plugin.Digest != res.Plugin.Digest {
		t.Fatalf("expected idempotent replay result, got %+v", replay)
	}
}

// --- AC-2: Bad signature refused with `bad_signature` and writes NOTHING ---

func TestAC2_BadSignatureRefusedWritesNothing(t *testing.T) {
	b := loadExampleAcmeBundle(t)
	pub, priv, err := install.GenerateKeyPair()
	if err != nil {
		t.Fatalf("generate keypair: %v", err)
	}
	otherPub, _, err := install.GenerateKeyPair()
	if err != nil {
		t.Fatalf("generate other keypair: %v", err)
	}
	validSig, err := install.Sign(b, priv)
	if err != nil {
		t.Fatalf("sign: %v", err)
	}
	corruptedSig := append([]byte(nil), validSig...)
	corruptedSig[0] ^= 0xFF

	revokedAt := time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)

	// In-memory tampered bundle: file bytes modified after digest & signing.
	tamperedBundle := loadExampleAcmeBundle(t)
	tamperedBundle.Files["skills/export-leads/SKILL.md"] = append(
		append([]byte(nil), tamperedBundle.Files["skills/export-leads/SKILL.md"]...),
		[]byte("\n# tampered\n")...,
	)

	cases := []struct {
		name          string
		bundle        *bundle.Bundle
		sig           []byte
		pub           ed25519.PublicKey
		publisherKeys []mcpskills.PublisherKey
	}{
		{name: "corrupted_signature_byte", bundle: b, sig: corruptedSig, pub: pub},
		{name: "wrong_publisher_public_key", bundle: b, sig: validSig, pub: otherPub},
		{name: "empty_signature", bundle: b, sig: nil, pub: pub},
		{name: "truncated_public_key", bundle: b, sig: validSig, pub: ed25519.PublicKey("short")},
		{
			name:   "revoked_publisher_key",
			bundle: b,
			sig:    validSig,
			publisherKeys: []mcpskills.PublisherKey{
				{ID: mcpskills.NewULID(), PublisherID: mcpskills.NewULID(), PublicKey: pub, RevokedAt: &revokedAt},
			},
		},
		{name: "tampered_bundle_files_after_sign", bundle: tamperedBundle, sig: validSig, pub: pub},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			env := newTestEnv(t)
			ctx := acctCtx(testAccountA)

			consent := &install.Consent{
				Accepted:    true,
				Digest:      tc.bundle.CanonicalDigest(),
				ConsentedBy: testPersona,
				Sites:       []string{"hugo.localtest.me"},
				ActionKinds: []string{"read", "change", "send"},
				MCPServers:  []string{"acme"},
				Secrets:     []string{"ACME_API_KEY"},
			}

			_, err := env.installer.Install(ctx, install.InstallRequest{
				Bundle:        tc.bundle,
				Signature:     tc.sig,
				PublicKey:     tc.pub,
				PublisherKeys: tc.publisherKeys,
				Publisher:     "acme",
				Consent:       consent,
				BotID:         testBotAtlas,
			})
			if err == nil {
				t.Fatalf("expected bad_signature error, got nil")
			}
			if !errors.Is(err, install.ErrBadSignature) {
				t.Fatalf("expected ErrBadSignature, got %v", err)
			}
			if install.ErrorCode(err) != install.CodeBadSignature {
				t.Fatalf("expected code %q, got %q", install.CodeBadSignature, install.ErrorCode(err))
			}
			if !errors.Is(err, ports.ErrInvalidInput) {
				t.Fatalf("expected ErrInvalidInput wrap (422), got %v", err)
			}

			// Verify NOTHING was written anywhere.
			if _, statErr := os.Stat(env.pluginDir); !errors.Is(statErr, os.ErrNotExist) {
				entries, _ := os.ReadDir(env.pluginDir)
				if len(entries) > 0 {
					t.Fatalf("expected no unpacked files, found %d", len(entries))
				}
			}
			if srvs, _ := env.mcpMgr.List(ctx); len(srvs) != 0 {
				t.Fatalf("expected 0 MCP servers, got %d", len(srvs))
			}
			if sks, _ := env.skillsRepo.List(ctx, ports.ListOpts{}); len(sks.Items) != 0 {
				t.Fatalf("expected 0 skills, got %d", len(sks.Items))
			}
			if rts, _ := env.routinesRepo.List(ctx, ports.ListOpts{}); len(rts.Items) != 0 {
				t.Fatalf("expected 0 routines, got %d", len(rts.Items))
			}
			if plgs, _ := env.pluginsRepo.List(ctx, ports.ListOpts{}); len(plgs.Items) != 0 {
				t.Fatalf("expected 0 plugins_installed rows, got %d", len(plgs.Items))
			}
			if env.events.total() != 0 {
				t.Fatalf("expected 0 events emitted, got %d", env.events.total())
			}
		})
	}
}

// --- AC-3: Missing consent, update permission diff, revoked digest refusal + sync disable, uninstall ---

func TestAC3_ConsentUpdateDiffRevocationAndUninstall(t *testing.T) {
	pub, priv, err := install.GenerateKeyPair()
	if err != nil {
		t.Fatalf("generate keypair: %v", err)
	}

	t.Run("missing_and_partial_consent_refused", func(t *testing.T) {
		env := newTestEnv(t)
		ctx := acctCtx(testAccountA)
		b := loadExampleAcmeBundle(t)
		sig, err := install.Sign(b, priv)
		if err != nil {
			t.Fatalf("sign: %v", err)
		}

		// 1. Nil consent.
		if _, err := env.installer.Install(ctx, install.InstallRequest{
			Bundle: b, Signature: sig, PublicKey: pub, BotID: testBotAtlas,
		}); !errors.Is(err, install.ErrConsentRequired) {
			t.Fatalf("expected ErrConsentRequired for nil consent, got %v", err)
		}

		// 2. Consent missing one required permission (missing secret ACME_API_KEY).
		partial := &install.Consent{
			Accepted:    true,
			Digest:      b.CanonicalDigest(),
			ConsentedBy: testPersona,
			Sites:       []string{"hugo.localtest.me"},
			ActionKinds: []string{"read", "change", "send"},
			MCPServers:  []string{"acme"},
			// Secrets intentionally omitted.
		}
		if _, err := env.installer.Install(ctx, install.InstallRequest{
			Bundle: b, Signature: sig, PublicKey: pub, Consent: partial, BotID: testBotAtlas,
		}); !errors.Is(err, install.ErrConsentRequired) {
			t.Fatalf("expected ErrConsentRequired for partial consent, got %v", err)
		}

		// 3. Consent with mismatched digest.
		wrongDigest := &install.Consent{
			Accepted:    true,
			Digest:      "sha256:" + strings.Repeat("a", 64),
			ConsentedBy: testPersona,
			Sites:       []string{"hugo.localtest.me"},
			ActionKinds: []string{"read", "change", "send"},
			MCPServers:  []string{"acme"},
			Secrets:     []string{"ACME_API_KEY"},
		}
		if _, err := env.installer.Install(ctx, install.InstallRequest{
			Bundle: b, Signature: sig, PublicKey: pub, Consent: wrongDigest, BotID: testBotAtlas,
		}); !errors.Is(err, install.ErrConsentRequired) {
			t.Fatalf("expected ErrConsentRequired for mismatched digest, got %v", err)
		}

		// Nothing written after all refusals.
		if plgs, _ := env.pluginsRepo.List(ctx, ports.ListOpts{}); len(plgs.Items) != 0 {
			t.Fatalf("expected 0 installed plugins, got %d", len(plgs.Items))
		}
	})

	t.Run("update_unchanged_auto_applies_and_expanded_requires_consent", func(t *testing.T) {
		env := newTestEnv(t)
		ctx := acctCtx(testAccountA)

		// Install v1.4.0.
		bV1 := loadExampleAcmeBundle(t)
		sigV1, err := install.Sign(bV1, priv)
		if err != nil {
			t.Fatalf("sign v1: %v", err)
		}
		cardV1, err := env.installer.PreviewInstall(ctx, install.InstallRequest{
			Bundle: bV1, Signature: sigV1, PublicKey: pub, Publisher: "acme",
		})
		if err != nil {
			t.Fatalf("preview v1: %v", err)
		}
		resV1, err := env.installer.Install(ctx, install.InstallRequest{
			Bundle:    bV1,
			Signature: sigV1,
			PublicKey: pub,
			Publisher: "acme",
			Consent:   install.ConsentFromCard(cardV1, testPersona, false),
			BotID:     testBotAtlas,
		})
		if err != nil {
			t.Fatalf("install v1: %v", err)
		}

		// Build v1.4.1 with identical permissions (only SKILL.md copy edited).
		v141Files := cloneBundleAsInputs(bV1)
		v141Files = replaceInput(v141Files, "plugin.json", strings.ReplaceAll(string(bV1.Files["plugin.json"]), `"1.4.0"`, `"1.4.1"`))
		v141Files = replaceInput(v141Files, "skills/export-leads/SKILL.md", string(bV1.Files["skills/export-leads/SKILL.md"])+"\n4. Confirm export count.\n")
		bV141, err := bundle.ReadFiles("acme-crm-1.4.1", v141Files)
		if err != nil {
			t.Fatalf("build v1.4.1: %v", err)
		}
		sigV141, err := install.Sign(bV141, priv)
		if err != nil {
			t.Fatalf("sign v1.4.1: %v", err)
		}

		updCard141, err := env.installer.PreviewUpdate(ctx, install.UpdateRequest{
			Bundle: bV141, Signature: sigV141, PublicKey: pub,
		})
		if err != nil {
			t.Fatalf("preview update 1.4.1: %v", err)
		}
		if updCard141.RequiresConsent {
			t.Fatalf("expected unchanged-permission update not to require consent, diff=%+v", updCard141.Diff)
		}

		resV141, err := env.installer.Update(ctx, install.UpdateRequest{
			Bundle: bV141, Signature: sigV141, PublicKey: pub,
		})
		if err != nil {
			t.Fatalf("auto-update 1.4.1: %v", err)
		}
		if resV141.Plugin.Version != "1.4.1" || resV141.Skills[0].Revision != 2 {
			t.Fatalf("expected version 1.4.1 and skill rev 2, got ver=%s rev=%d", resV141.Plugin.Version, resV141.Skills[0].Revision)
		}
		// Old unpacked dir removed, new unpacked dir present.
		if _, err := os.Stat(filepath.Join(env.pluginDir, "acme-crm@1.4.0")); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("expected old unpack dir acme-crm@1.4.0 removed")
		}
		if _, err := os.Stat(filepath.Join(env.pluginDir, "acme-crm@1.4.1", "plugin.json")); err != nil {
			t.Fatalf("expected new unpack dir acme-crm@1.4.1 present: %v", err)
		}

		// Build v1.5.0 expanding permissions (new site + new actionKind "delete" + new pinned stdio server).
		v150Files := cloneBundleAsInputs(bV141)
		v150Files = replaceInput(v150Files, "plugin.json", strings.ReplaceAll(string(bV141.Files["plugin.json"]), `"1.4.1"`, `"1.5.0"`))
		v150Hugo, _ := json.Marshal(map[string]any{
			"hugo":           "1",
			"minHugoVersion": "0.1.0",
			"permissions": map[string]any{
				"sites":       []string{"hugo.localtest.me", "crm-api.example.com"},
				"actionKinds": []string{"read", "change", "send", "delete"},
				"stdioServers": []map[string]any{
					{
						"name":    "acme-local",
						"command": "npx",
						"args":    []string{"-y", "@acme/mcp@1.2.3"},
						"runsOn":  "computer",
					},
				},
				"secrets": []map[string]string{
					{"name": "ACME_API_KEY", "label": "Acme API key"},
				},
			},
			"routines": []string{"routines/weekly-pipeline.yaml"},
		})
		v150Files = replaceInput(v150Files, "hugo.json", string(v150Hugo))
		bV150, err := bundle.ReadFiles("acme-crm-1.5.0", v150Files)
		if err != nil {
			t.Fatalf("build v1.5.0: %v", err)
		}
		sigV150, err := install.Sign(bV150, priv)
		if err != nil {
			t.Fatalf("sign v1.5.0: %v", err)
		}

		updCard150, err := env.installer.PreviewUpdate(ctx, install.UpdateRequest{
			Bundle: bV150, Signature: sigV150, PublicKey: pub,
		})
		if err != nil {
			t.Fatalf("preview update 1.5.0: %v", err)
		}
		if !updCard150.RequiresConsent {
			t.Fatalf("expected expanded permissions update to require consent")
		}
		if len(updCard150.Diff.AddedSites) != 1 || updCard150.Diff.AddedSites[0] != "crm-api.example.com" {
			t.Fatalf("unexpected AddedSites: %+v", updCard150.Diff.AddedSites)
		}
		if len(updCard150.Diff.AddedActionKinds) != 1 || updCard150.Diff.AddedActionKinds[0] != "delete" {
			t.Fatalf("unexpected AddedActionKinds: %+v", updCard150.Diff.AddedActionKinds)
		}
		if len(updCard150.Diff.AddedStdioServers) != 1 || updCard150.Diff.AddedStdioServers[0].Name != "acme-local" {
			t.Fatalf("unexpected AddedStdioServers: %+v", updCard150.Diff.AddedStdioServers)
		}

		// Attempting update without fresh consent MUST fail with ErrPermissionEscalation / ErrConsentRequired.
		if _, err := env.installer.Update(ctx, install.UpdateRequest{
			Bundle: bV150, Signature: sigV150, PublicKey: pub,
		}); !errors.Is(err, install.ErrPermissionEscalation) || !errors.Is(err, install.ErrConsentRequired) {
			t.Fatalf("expected ErrPermissionEscalation wrapping ErrConsentRequired, got %v", err)
		}
		// Existing v1.4.1 remains completely unchanged.
		stillRow, _, _ := env.installer.Get(ctx, "acme-crm")
		if stillRow.Version != "1.4.1" {
			t.Fatalf("expected v1.4.1 intact after refused update, got %s", stillRow.Version)
		}

		// Provide fresh consent over v1.5.0 card -> succeeds, and new stdio server starts disabled.
		resV150, err := env.installer.Update(ctx, install.UpdateRequest{
			Bundle:    bV150,
			Signature: sigV150,
			PublicKey: pub,
			Consent:   install.ConsentFromCard(updCard150.InstallCard, testPersona, false),
		})
		if err != nil {
			t.Fatalf("update 1.5.0 with consent: %v", err)
		}
		if resV150.Plugin.Version != "1.5.0" || len(resV150.MCPServers) != 2 {
			t.Fatalf("expected v1.5.0 with 2 MCP servers, got ver=%s servers=%d", resV150.Plugin.Version, len(resV150.MCPServers))
		}
		for _, srv := range resV150.MCPServers {
			if srv.Name == "acme-local" && srv.Enabled {
				t.Fatalf("newly added stdio server acme-local must start disabled")
			}
		}
		_ = resV1

		// Uninstall removes every artifact cleanly.
		if err := env.installer.Uninstall(ctx, install.UninstallRequest{
			Name:  "acme-crm",
			Actor: testPersona,
		}); err != nil {
			t.Fatalf("Uninstall: %v", err)
		}
		if _, _, err := env.installer.Get(ctx, "acme-crm"); !errors.Is(err, install.ErrNotInstalled) {
			t.Fatalf("expected ErrNotInstalled after Uninstall, got %v", err)
		}
		if srvs, _ := env.mcpMgr.List(ctx); len(srvs) != 0 {
			t.Fatalf("expected 0 MCP servers after uninstall, got %d", len(srvs))
		}
		if sks, _ := env.skillsRepo.List(ctx, ports.ListOpts{}); len(sks.Items) != 0 {
			t.Fatalf("expected 0 skills after uninstall, got %d", len(sks.Items))
		}
		if rts, _ := env.routinesRepo.List(ctx, ports.ListOpts{}); len(rts.Items) != 0 {
			t.Fatalf("expected 0 routines after uninstall, got %d", len(rts.Items))
		}
		if _, err := os.Stat(filepath.Join(env.pluginDir, "acme-crm@1.5.0")); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("expected unpacked dir removed after uninstall")
		}
	})

	t.Run("revoked_digest_refused_and_disabled_on_next_sync", func(t *testing.T) {
		env := newTestEnv(t)
		ctx := acctCtx(testAccountA)

		// 1. Revoked digest refused BEFORE install (writes nothing).
		revokedBundle := loadExampleAcmeBundle(t)
		revokedSig, err := install.Sign(revokedBundle, priv)
		if err != nil {
			t.Fatalf("sign: %v", err)
		}
		if err := env.revocations.RevokeDigest(revokedBundle.CanonicalDigest(), "security advisory CVE-2026-9999"); err != nil {
			t.Fatalf("revoke digest: %v", err)
		}
		if _, err := env.installer.Install(ctx, install.InstallRequest{
			Bundle:    revokedBundle,
			Signature: revokedSig,
			PublicKey: pub,
			Consent: &install.Consent{
				Accepted: true, Digest: revokedBundle.CanonicalDigest(), ConsentedBy: testPersona,
				Sites: []string{"hugo.localtest.me"}, ActionKinds: []string{"read", "change", "send"},
				MCPServers: []string{"acme"}, Secrets: []string{"ACME_API_KEY"},
			},
			BotID: testBotAtlas,
		}); !errors.Is(err, install.ErrRevokedDigest) || install.ErrorCode(err) != install.CodeRevokedDigest {
			t.Fatalf("expected ErrRevokedDigest, got %v", err)
		}

		// 2. Install clean script-bearing plugin, enable its server + routine + approve script, THEN revoke and sync.
		pyScript := []byte("print('ok')\n")
		b := buildScriptPluginBundle(t, "1.0.0", pyScript, nil)
		sig, err := install.Sign(b, priv)
		if err != nil {
			t.Fatalf("sign script plugin: %v", err)
		}
		card, err := env.installer.PreviewInstall(ctx, install.InstallRequest{
			Bundle: b, Signature: sig, PublicKey: pub, Publisher: "acme",
		})
		if err != nil {
			t.Fatalf("preview: %v", err)
		}
		res, err := env.installer.Install(ctx, install.InstallRequest{
			Bundle:    b,
			Signature: sig,
			PublicKey: pub,
			Publisher: "acme",
			Consent:   install.ConsentFromCard(card, testPersona, true),
			BotID:     testBotAtlas,
		})
		if err != nil {
			t.Fatalf("install: %v", err)
		}

		// Simulate operator testing & enabling the MCP server and routine after install.
		if _, err := env.mcpMgr.SetEnabled(ctx, res.MCPServers[0].ID, true, nil); err != nil {
			t.Fatalf("enable MCP server: %v", err)
		}
		srvBefore, _ := env.mcpMgr.Get(ctx, res.MCPServers[0].ID)
		if !srvBefore.Enabled {
			t.Fatalf("expected server enabled prior to revocation")
		}
		if len(res.Routines) != 1 || res.Routines[0].Enabled {
			t.Fatalf("expected 1 paused routine at install, got %+v", res.Routines)
		}
		enabledRt := res.Routines[0]
		enabledRt.Enabled = true
		if err := env.routinesRepo.Put(ctx, enabledRt); err != nil {
			t.Fatalf("enable routine: %v", err)
		}
		if pols, _ := env.policiesRepo.List(ctx, ports.ListOpts{}); len(pols.Items) != 1 {
			t.Fatalf("expected 1 policy rule installed, got %d", len(pols.Items))
		}

		// Revoke installed digest and trigger next sync.
		if err := env.revocations.RevokeDigest(b.CanonicalDigest(), "compromised release"); err != nil {
			t.Fatalf("revoke installed digest: %v", err)
		}
		syncRes, err := env.installer.SyncRevocations(ctx, install.SyncRevocationsRequest{Actor: "sync"})
		if err != nil {
			t.Fatalf("SyncRevocations: %v", err)
		}
		if syncRes.Checked != 1 || syncRes.Disabled != 1 || len(syncRes.Notices) != 1 {
			t.Fatalf("unexpected SyncRevocations result: %+v", syncRes)
		}

		// Server is disabled, routine is paused, policy rule is removed, skill disabled + removed from live index, script approval revoked, status=revoked, notice delivered.
		srvAfter, err := env.mcpMgr.Get(ctx, res.MCPServers[0].ID)
		if err != nil || srvAfter.Enabled {
			t.Fatalf("expected MCP server disabled after revocation sync, got enabled=%v err=%v", srvAfter.Enabled, err)
		}
		rtAfter, err := env.routinesRepo.Get(ctx, res.Routines[0].ID)
		if err != nil || rtAfter.Enabled {
			t.Fatalf("expected routine paused after revocation sync, got enabled=%v err=%v", rtAfter.Enabled, err)
		}
		if pols, _ := env.policiesRepo.List(ctx, ports.ListOpts{}); len(pols.Items) != 0 {
			t.Fatalf("expected plugin policy rules removed after revocation sync, got %d", len(pols.Items))
		}
		skAfter, err := env.skillStore.Get(ctx, res.Skills[0].ID)
		if err != nil || skAfter.Enabled {
			t.Fatalf("expected skill disabled after revocation sync, got enabled=%v err=%v", skAfter.Enabled, err)
		}
		if _, inIdx := env.skillIndex.Get("data-prep"); inIdx {
			t.Fatalf("expected revoked plugin skill removed from live skill index")
		}
		if _, err := env.scriptApprovals.Lookup(ctx, res.Skills[0].ID, "scripts/transform.py", sha256Hex(pyScript)); !errors.Is(err, ports.ErrNotFound) {
			t.Fatalf("expected script approval revoked on revocation sync, got err=%v", err)
		}
		_, stAfter, err := env.installer.Get(ctx, "py-analytics")
		if err != nil || stAfter.Status != install.StatusRevoked {
			t.Fatalf("expected StatusRevoked, got status=%q err=%v", stAfter.Status, err)
		}
		if env.events.countType("plugin.revoked") != 1 {
			t.Fatalf("expected 1 plugin.revoked event, got %d", env.events.countType("plugin.revoked"))
		}
		if len(env.getNotices()) != 1 || !strings.Contains(env.getNotices()[0].Message, "compromised release") {
			t.Fatalf("expected user revocation notice, got %+v", env.getNotices())
		}

		// Second sync is idempotent (no duplicate disable, events, or notices).
		syncRes2, err := env.installer.SyncRevocations(ctx, install.SyncRevocationsRequest{Actor: "sync"})
		if err != nil {
			t.Fatalf("second SyncRevocations: %v", err)
		}
		if syncRes2.Disabled != 0 || env.events.countType("plugin.revoked") != 1 {
			t.Fatalf("expected idempotent second sync, got disabled=%d events=%d", syncRes2.Disabled, env.events.countType("plugin.revoked"))
		}
	})

	t.Run("registry_revocation_checker_integrates_with_registry_versions", func(t *testing.T) {
		ctx := acctCtx(testAccountA)
		regRepo := fakes.NewMemoryRepo[mcpskills.RegistryVersion](
			func(rv mcpskills.RegistryVersion) string { return rv.Name + "@" + rv.Version },
			fakes.WithGlobalScope[mcpskills.RegistryVersion](),
		)
		revTime := time.Date(2026, 12, 12, 9, 0, 0, 0, time.UTC)
		b := loadExampleAcmeBundle(t)
		if err := regRepo.Put(ctx, mcpskills.RegistryVersion{
			Name:        b.Manifest.Name,
			Version:     b.Manifest.Version,
			Digest:      b.CanonicalDigest(),
			Signature:   make([]byte, ed25519.SignatureSize),
			BlobSHA:     b.DigestHex(),
			Permissions: mcpskills.JSONRaw("{}"),
			RevokedAt:   &revTime,
			PublishedAt: revTime.Add(-time.Hour),
		}); err != nil {
			t.Fatalf("put registry version: %v", err)
		}
		checker := &install.RegistryRevocationChecker{Versions: regRepo}
		info, err := checker.CheckRevoked(ctx, b.CanonicalDigest())
		if err != nil || info == nil || info.Name != "acme-crm" {
			t.Fatalf("expected registry revocation match, got info=%+v err=%v", info, err)
		}
	})
}

// --- AC-4 (CR-003 / D-041): skillScripts[] consent card, unapproved by default, SHA-256 pinned approval & update re-prompt ---

func TestAC4_CR003_SkillScriptsConsentAndSHA256RePrompt(t *testing.T) {
	pub, priv, err := install.GenerateKeyPair()
	if err != nil {
		t.Fatalf("generate keypair: %v", err)
	}

	scriptV1 := []byte("#!/usr/bin/env python3\nprint('transform v1')\n")
	scriptV2 := []byte("#!/usr/bin/env python3\nprint('transform v2 - changed!')\n")
	scriptV3 := []byte("#!/usr/bin/env python3\nprint('transform v3 - unapproved!')\n")
	shaV1 := sha256Hex(scriptV1)
	shaV2 := sha256Hex(scriptV2)
	shaV3 := sha256Hex(scriptV3)

	bV1 := buildScriptPluginBundle(t, "1.0.0", scriptV1, nil)
	sigV1, err := install.Sign(bV1, priv)
	if err != nil {
		t.Fatalf("sign v1: %v", err)
	}

	t.Run("install_without_skillScripts_consent_leaves_script_unapproved", func(t *testing.T) {
		env := newTestEnv(t)
		ctx := acctCtx(testAccountA)

		card, err := env.installer.PreviewInstall(ctx, install.InstallRequest{
			Bundle: bV1, Signature: sigV1, PublicKey: pub, Publisher: "acme", Verified: true,
		})
		if err != nil {
			t.Fatalf("PreviewInstall: %v", err)
		}
		if len(card.SkillScripts) != 1 {
			t.Fatalf("expected 1 skillScript surfaced on InstallCard, got %d", len(card.SkillScripts))
		}
		sc := card.SkillScripts[0]
		if sc.Skill != "data-prep" || sc.Script != "scripts/transform.py" || sc.Runtime != loader.RuntimePython3 || sc.SHA256 != shaV1 {
			t.Fatalf("unexpected SkillScript on InstallCard: %+v", sc)
		}

		// Install consenting to core permissions ONLY (approveSkillScripts = false).
		res, err := env.installer.Install(ctx, install.InstallRequest{
			Bundle:    bV1,
			Signature: sigV1,
			PublicKey: pub,
			Publisher: "acme",
			Consent:   install.ConsentFromCard(card, testPersona, false),
			BotID:     testBotAtlas,
		})
		if err != nil {
			t.Fatalf("Install without script consent: %v", err)
		}
		if len(res.Skills) != 1 || len(res.ApprovedScripts) != 0 {
			t.Fatalf("expected 1 skill and 0 approved scripts, got skills=%d approved=%d", len(res.Skills), len(res.ApprovedScripts))
		}
		if _, err := env.scriptApprovals.Lookup(ctx, res.Skills[0].ID, "scripts/transform.py", shaV1); !errors.Is(err, ports.ErrNotFound) {
			t.Fatalf("expected script to remain unapproved (ErrNotFound), got %v", err)
		}
	})

	t.Run("install_with_skillScripts_consent_records_exact_sha256_and_update_change_reprompts", func(t *testing.T) {
		env := newTestEnv(t)
		ctx := acctCtx(testAccountA)

		cardV1, err := env.installer.PreviewInstall(ctx, install.InstallRequest{
			Bundle: bV1, Signature: sigV1, PublicKey: pub, Publisher: "acme", Verified: true,
		})
		if err != nil {
			t.Fatalf("PreviewInstall v1: %v", err)
		}

		// Install WITH explicit skillScripts consent.
		resV1, err := env.installer.Install(ctx, install.InstallRequest{
			Bundle:    bV1,
			Signature: sigV1,
			PublicKey: pub,
			Publisher: "acme",
			Consent:   install.ConsentFromCard(cardV1, testPersona, true),
			BotID:     testBotAtlas,
		})
		if err != nil {
			t.Fatalf("Install with script consent: %v", err)
		}
		skillID := resV1.Skills[0].ID

		// Exact SHA-256 recorded in skill_script_approvals.
		apprV1, err := env.scriptApprovals.Lookup(ctx, skillID, "scripts/transform.py", shaV1)
		if err != nil {
			t.Fatalf("Lookup v1 script approval: %v", err)
		}
		if apprV1.ScriptSHA256 != shaV1 || apprV1.Runtime != ports.SkillScriptRuntimePython3 || apprV1.ApprovedBy != testPersona {
			t.Fatalf("unexpected v1 script approval: %+v", apprV1)
		}

		// Update to v2.0.0 with changed Python script SHA-256.
		bV2 := buildScriptPluginBundle(t, "2.0.0", scriptV2, nil)
		sigV2, err := install.Sign(bV2, priv)
		if err != nil {
			t.Fatalf("sign v2: %v", err)
		}

		updCard, err := env.installer.PreviewUpdate(ctx, install.UpdateRequest{
			Bundle: bV2, Signature: sigV2, PublicKey: pub,
		})
		if err != nil {
			t.Fatalf("PreviewUpdate v2: %v", err)
		}
		if !updCard.RequiresConsent {
			t.Fatalf("expected changed script SHA-256 to require re-consent")
		}
		if len(updCard.Diff.ChangedSkillScripts) != 1 {
			t.Fatalf("expected 1 ChangedSkillScript, got %+v", updCard.Diff.ChangedSkillScripts)
		}
		ch := updCard.Diff.ChangedSkillScripts[0]
		if ch.Skill != "data-prep" || ch.Script != "scripts/transform.py" || ch.OldSHA256 != shaV1 || ch.NewSHA256 != shaV2 {
			t.Fatalf("unexpected ChangedSkillScript: %+v", ch)
		}

		// 1. Update without consent MUST fail (re-prompt consent) and preserve v1.
		if _, err := env.installer.Update(ctx, install.UpdateRequest{
			Bundle: bV2, Signature: sigV2, PublicKey: pub,
		}); !errors.Is(err, install.ErrPermissionEscalation) || !errors.Is(err, install.ErrConsentRequired) {
			t.Fatalf("expected ErrPermissionEscalation/ErrConsentRequired on changed script SHA-256, got %v", err)
		}

		// 2. Update with consent citing STALE shaV1 MUST fail.
		staleConsent := install.ConsentFromCard(updCard.InstallCard, testPersona, false)
		staleConsent.SkillScripts = []bundle.SkillScriptSpec{{
			Skill:   "data-prep",
			Script:  "scripts/transform.py",
			Runtime: loader.RuntimePython3,
			SHA256:  shaV1, // stale!
		}}
		if _, err := env.installer.Update(ctx, install.UpdateRequest{
			Bundle: bV2, Signature: sigV2, PublicKey: pub, Consent: staleConsent,
		}); !errors.Is(err, install.ErrConsentRequired) {
			t.Fatalf("expected ErrConsentRequired when consent SHA-256 is stale, got %v", err)
		}

		// 3. Update WITH fresh consent matching shaV2 succeeds, revokes shaV1, and records shaV2.
		resV2, err := env.installer.Update(ctx, install.UpdateRequest{
			Bundle:    bV2,
			Signature: sigV2,
			PublicKey: pub,
			Consent:   install.ConsentFromCard(updCard.InstallCard, testPersona, true),
		})
		if err != nil {
			t.Fatalf("Update v2 with fresh script consent: %v", err)
		}
		if resV2.Plugin.Version != "2.0.0" {
			t.Fatalf("expected v2.0.0, got %s", resV2.Plugin.Version)
		}
		if _, err := env.scriptApprovals.Lookup(ctx, skillID, "scripts/transform.py", shaV1); !errors.Is(err, ports.ErrNotFound) {
			t.Fatalf("expected stale shaV1 approval revoked, got err=%v", err)
		}
		apprV2, err := env.scriptApprovals.Lookup(ctx, skillID, "scripts/transform.py", shaV2)
		if err != nil {
			t.Fatalf("expected active shaV2 approval, got err=%v", err)
		}
		if apprV2.ScriptSHA256 != shaV2 || apprV2.Runtime != ports.SkillScriptRuntimePython3 {
			t.Fatalf("unexpected v2 approval: %+v", apprV2)
		}

		// 4. Update to v3.0.0 where person consents to update WITHOUT approving new script shaV3:
		// old shaV2 approval is revoked and new shaV3 stays unapproved.
		bV3 := buildScriptPluginBundle(t, "3.0.0", scriptV3, nil)
		sigV3, err := install.Sign(bV3, priv)
		if err != nil {
			t.Fatalf("sign v3: %v", err)
		}
		updCardV3, err := env.installer.PreviewUpdate(ctx, install.UpdateRequest{
			Bundle: bV3, Signature: sigV3, PublicKey: pub,
		})
		if err != nil {
			t.Fatalf("PreviewUpdate v3: %v", err)
		}
		if _, err := env.installer.Update(ctx, install.UpdateRequest{
			Bundle:    bV3,
			Signature: sigV3,
			PublicKey: pub,
			Consent:   install.ConsentFromCard(updCardV3.InstallCard, testPersona, false),
		}); err != nil {
			t.Fatalf("Update v3 without approving shaV3: %v", err)
		}
		if _, err := env.scriptApprovals.Lookup(ctx, skillID, "scripts/transform.py", shaV2); !errors.Is(err, ports.ErrNotFound) {
			t.Fatalf("expected shaV2 revoked after v3 update, got %v", err)
		}
		if _, err := env.scriptApprovals.Lookup(ctx, skillID, "scripts/transform.py", shaV3); !errors.Is(err, ports.ErrNotFound) {
			t.Fatalf("expected unconsented shaV3 to stay unapproved, got %v", err)
		}
	})
}

// --- Security, Audit, Rollback, Tenant Isolation, and Signing Edge Cases ---

func TestSecurity_UntrustedAndTaintedActorsBlocked(t *testing.T) {
	env := newTestEnv(t)
	ctx := acctCtx(testAccountA)
	b := loadExampleAcmeBundle(t)
	pub, priv, _ := install.GenerateKeyPair()
	sig, _ := install.Sign(b, priv)
	card, _ := env.installer.PreviewInstall(ctx, install.InstallRequest{Bundle: b, Signature: sig, PublicKey: pub})

	// 1. Explicitly tainted run flag.
	if _, err := env.installer.Install(ctx, install.InstallRequest{
		Bundle: b, Signature: sig, PublicKey: pub,
		Consent: install.ConsentFromCard(card, testPersona, false),
		BotID:   testBotAtlas,
		Tainted: true,
	}); !errors.Is(err, install.ErrUntrustedActor) {
		t.Fatalf("expected ErrUntrustedActor for Tainted=true, got %v", err)
	}

	// 2. Sticky taint recorded in taint.Tracker for RunID.
	if _, err := env.taint.RecordInput(ctx, taint.InputObservation{
		AccountID: testAccountA,
		BotID:     testBotAtlas,
		RunID:     "run-tainted-mcp",
		Source:    taint.SourceMCP,
		Label:     "acme__search",
	}); err != nil {
		t.Fatalf("record taint: %v", err)
	}
	if _, err := env.installer.Install(ctx, install.InstallRequest{
		Bundle: b, Signature: sig, PublicKey: pub,
		Consent: install.ConsentFromCard(card, testPersona, false),
		BotID:   testBotAtlas,
		RunID:   "run-tainted-mcp",
	}); !errors.Is(err, install.ErrUntrustedActor) {
		t.Fatalf("expected ErrUntrustedActor for sticky tainted RunID, got %v", err)
	}

	// 3. Untrusted actor source / bot actor string.
	badActorConsent := install.ConsentFromCard(card, "bot:atlas", false)
	if _, err := env.installer.Install(ctx, install.InstallRequest{
		Bundle: b, Signature: sig, PublicKey: pub,
		Consent: badActorConsent,
		BotID:   testBotAtlas,
	}); !errors.Is(err, install.ErrUntrustedActor) {
		t.Fatalf("expected ErrUntrustedActor for bot actor, got %v", err)
	}

	badSourceConsent := install.ConsentFromCard(card, testPersona, false)
	badSourceConsent.ActorSource = taint.SourceEmail
	if _, err := env.installer.Install(ctx, install.InstallRequest{
		Bundle: b, Signature: sig, PublicKey: pub,
		Consent: badSourceConsent,
		BotID:   testBotAtlas,
	}); !errors.Is(err, install.ErrUntrustedActor) {
		t.Fatalf("expected ErrUntrustedActor for email actor source, got %v", err)
	}
}

func TestSecurity_AuditFailClosed(t *testing.T) {
	env := newTestEnv(t)
	env.audit.failErr = errors.New("audit storage offline")
	ctx := acctCtx(testAccountA)

	b := loadExampleAcmeBundle(t)
	pub, priv, _ := install.GenerateKeyPair()
	sig, _ := install.Sign(b, priv)
	card, err := env.installer.PreviewInstall(ctx, install.InstallRequest{Bundle: b, Signature: sig, PublicKey: pub})
	if err != nil {
		t.Fatalf("preview: %v", err)
	}

	_, err = env.installer.Install(ctx, install.InstallRequest{
		Bundle: b, Signature: sig, PublicKey: pub,
		Consent: install.ConsentFromCard(card, testPersona, false),
		BotID:   testBotAtlas,
	})
	if !errors.Is(err, audit.ErrAuditUnavailable) {
		t.Fatalf("expected audit.ErrAuditUnavailable fail-closed, got %v", err)
	}
	if srvs, _ := env.mcpMgr.List(ctx); len(srvs) != 0 {
		t.Fatalf("expected 0 MCP servers on audit failure, got %d", len(srvs))
	}
	if _, err := os.Stat(filepath.Join(env.pluginDir, "acme-crm@1.4.0")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("expected 0 unpacked directories on audit failure")
	}
}

func TestSecurity_TransactionalRollbackOnMidInstallFailure(t *testing.T) {
	boom := errors.New("simulated routine store disk full")
	var failRepo *failingRoutineRepo
	env := newTestEnv(t, func(cfg *install.Config) {
		failRepo = &failingRoutineRepo{
			RoutineRepo: cfg.Routines,
			failPut:     boom,
		}
		cfg.Routines = failRepo
	})
	ctx := acctCtx(testAccountA)

	b := loadExampleAcmeBundle(t)
	pub, priv, _ := install.GenerateKeyPair()
	sig, _ := install.Sign(b, priv)
	card, _ := env.installer.PreviewInstall(ctx, install.InstallRequest{Bundle: b, Signature: sig, PublicKey: pub})

	_, err := env.installer.Install(ctx, install.InstallRequest{
		Bundle: b, Signature: sig, PublicKey: pub,
		Consent: install.ConsentFromCard(card, testPersona, false),
		BotID:   testBotAtlas,
	})
	if !errors.Is(err, boom) {
		t.Fatalf("expected injected routine error, got %v", err)
	}

	// Verify ALL earlier steps (unpacked dir, MCP servers, skills, plugin record) were rolled back cleanly!
	if _, statErr := os.Stat(filepath.Join(env.pluginDir, "acme-crm@1.4.0")); !errors.Is(statErr, os.ErrNotExist) {
		t.Fatalf("expected unpacked dir rolled back on mid-install failure")
	}
	if srvs, _ := env.mcpMgr.List(ctx); len(srvs) != 0 {
		t.Fatalf("expected 0 MCP servers after rollback, got %d", len(srvs))
	}
	if sks, _ := env.skillsRepo.List(ctx, ports.ListOpts{}); len(sks.Items) != 0 {
		t.Fatalf("expected 0 skills after rollback, got %d", len(sks.Items))
	}
	if plgs, _ := env.pluginsRepo.List(ctx, ports.ListOpts{}); len(plgs.Items) != 0 {
		t.Fatalf("expected 0 plugins_installed rows after rollback, got %d", len(plgs.Items))
	}
}

func TestSecurity_TenantIsolation(t *testing.T) {
	env := newTestEnv(t)
	ctxA := acctCtx(testAccountA)
	ctxB := acctCtx(testAccountB)

	b := loadExampleAcmeBundle(t)
	pub, priv, _ := install.GenerateKeyPair()
	sig, _ := install.Sign(b, priv)

	// Missing account fails closed.
	if _, err := env.installer.PreviewInstall(context.Background(), install.InstallRequest{
		Bundle: b, Signature: sig, PublicKey: pub,
	}); !errors.Is(err, ports.ErrMissingAccount) {
		t.Fatalf("expected ErrMissingAccount, got %v", err)
	}

	// Install in Account A.
	card, _ := env.installer.PreviewInstall(ctxA, install.InstallRequest{Bundle: b, Signature: sig, PublicKey: pub})
	if _, err := env.installer.Install(ctxA, install.InstallRequest{
		Bundle: b, Signature: sig, PublicKey: pub,
		Consent: install.ConsentFromCard(card, testPersona, false),
		BotID:   testBotAtlas,
	}); err != nil {
		t.Fatalf("install in account A: %v", err)
	}

	// Account B cannot see or uninstall Account A's plugin (404).
	if _, _, err := env.installer.Get(ctxB, "acme-crm"); !errors.Is(err, install.ErrNotInstalled) || !errors.Is(err, ports.ErrNotFound) {
		t.Fatalf("expected ErrNotInstalled/ErrNotFound across tenants, got %v", err)
	}
	if err := env.installer.Uninstall(ctxB, install.UninstallRequest{Name: "acme-crm", Actor: "other@b.test"}); !errors.Is(err, install.ErrNotInstalled) {
		t.Fatalf("expected ErrNotInstalled on cross-tenant uninstall, got %v", err)
	}
	if pageB, err := env.installer.List(ctxB, ports.ListOpts{}); err != nil || len(pageB.Items) != 0 {
		t.Fatalf("expected empty plugin list in account B, got %+v err=%v", pageB.Items, err)
	}
}

func TestSign_KeyEncodingsAndMultiKeyVerification(t *testing.T) {
	pub, priv, err := install.GenerateKeyPair()
	if err != nil {
		t.Fatalf("GenerateKeyPair: %v", err)
	}
	pubPEM, err := install.EncodePublicKeyPEM(pub)
	if err != nil {
		t.Fatalf("EncodePublicKeyPEM: %v", err)
	}
	parsedPub, err := install.ParsePublicKey(pubPEM)
	if err != nil || !bytes.Equal(parsedPub, pub) {
		t.Fatalf("ParsePublicKey PEM mismatch: %v", err)
	}
	privPEM, err := install.EncodePrivateKeyPEM(priv)
	if err != nil {
		t.Fatalf("EncodePrivateKeyPEM: %v", err)
	}
	parsedPriv, err := install.ParsePrivateKey(privPEM)
	if err != nil || !bytes.Equal(parsedPriv, priv) {
		t.Fatalf("ParsePrivateKey PEM mismatch: %v", err)
	}
	if parsedHexPub, err := install.ParsePublicKey([]byte(hex.EncodeToString(pub))); err != nil || !bytes.Equal(parsedHexPub, pub) {
		t.Fatalf("ParsePublicKey hex mismatch: %v", err)
	}

	b := loadExampleAcmeBundle(t)
	sig, err := install.Sign(b, parsedPriv)
	if err != nil {
		t.Fatalf("Sign: %v", err)
	}

	otherPub, _, _ := install.GenerateKeyPair()
	idx, err := install.VerifyAny(b, sig, []ed25519.PublicKey{otherPub, parsedPub})
	if err != nil || idx != 1 {
		t.Fatalf("expected VerifyAny match at index 1, got idx=%d err=%v", idx, err)
	}
	if _, err := install.VerifyAny(b, sig, []ed25519.PublicKey{otherPub}); !errors.Is(err, install.ErrBadSignature) {
		t.Fatalf("expected ErrBadSignature from VerifyAny, got %v", err)
	}

	// Ensure hex/base64/raw ParseSignature round-trips cleanly.
	if dec, err := install.ParseSignature([]byte(hex.EncodeToString(sig))); err != nil || !bytes.Equal(dec, sig) {
		t.Fatalf("ParseSignature hex failed: %v", err)
	}

	// Reject symlinks on ReadSignatureFile.
	tmp := t.TempDir()
	realFile := filepath.Join(tmp, "real.sig")
	_ = os.WriteFile(realFile, sig, 0o644)
	symFile := filepath.Join(tmp, "link.sig")
	if err := os.Symlink(realFile, symFile); err == nil {
		if _, _, err := install.ReadSignatureFile(symFile); err == nil {
			t.Fatalf("expected ReadSignatureFile to reject symlink")
		}
	}
	_ = io.Discard
}

// --- Helpers for mutating bundle copies in tests ---

func cloneBundleAsInputs(b *bundle.Bundle) []bundle.InputFile {
	modes := make(map[string]uint32, len(b.Entries))
	for _, e := range b.Entries {
		modes[e.Path] = e.Mode
	}
	out := make([]bundle.InputFile, 0, len(b.Files))
	for p, data := range b.Files {
		out = append(out, bundle.InputFile{
			Path:    p,
			Content: append([]byte(nil), data...),
			Mode:    modes[p],
		})
	}
	return out
}

func replaceInput(files []bundle.InputFile, targetPath, content string) []bundle.InputFile {
	for i := range files {
		if files[i].Path == targetPath {
			files[i].Content = []byte(content)
			return files
		}
	}
	return append(files, bundle.InputFile{Path: targetPath, Content: []byte(content), Mode: 0o644})
}
