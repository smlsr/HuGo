package catalog_test

import (
	"bytes"
	"context"
	"errors"
	"io/fs"
	"log/slog"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"
	"testing/fstest"

	"github.com/hugo-ai/hugo/internal/agent/loop"
	botapp "github.com/hugo-ai/hugo/internal/bot/app"
	cloudapp "github.com/hugo-ai/hugo/internal/cloud/app"
	"github.com/hugo-ai/hugo/internal/integrations/catalog"
	"github.com/hugo-ai/hugo/internal/mcp/registry"
	"github.com/hugo-ai/hugo/pkg/ports"
	"github.com/hugo-ai/hugo/pkg/ports/core/fakes"
	"github.com/hugo-ai/hugo/pkg/ports/prodcap"
	"github.com/hugo-ai/hugo/pkg/ports/prodcap/conformance"
)

type connectorMCPSession struct {
	tools []ports.MCPTool
}

func (s *connectorMCPSession) Tools(_ context.Context) ([]ports.MCPTool, error) {
	return s.tools, nil
}
func (s *connectorMCPSession) Call(_ context.Context, name string, _ map[string]any) (*ports.MCPToolResult, error) {
	return &ports.MCPToolResult{Content: []ports.MCPContent{{Type: "text", Text: "ok:" + name}}}, nil
}
func (s *connectorMCPSession) Resources(_ context.Context) ([]ports.MCPResource, error) {
	return nil, nil
}
func (s *connectorMCPSession) ReadResource(_ context.Context, _ string) ([]ports.MCPResourceContents, error) {
	return nil, ports.ErrNotFound
}
func (s *connectorMCPSession) Prompts(_ context.Context) ([]ports.MCPPrompt, error) {
	return nil, nil
}
func (s *connectorMCPSession) Close() error { return nil }

func repoRoot(t *testing.T) string {
	t.Helper()
	wd, err := os.Getwd()
	if err != nil {
		t.Fatalf("getwd: %v", err)
	}
	dir := wd
	for range 6 {
		if _, err := os.Stat(filepath.Join(dir, "go.mod")); err == nil {
			return dir
		}
		dir = filepath.Dir(dir)
	}
	t.Fatalf("could not locate repo root from %s", wd)
	return ""
}

func TestAC1_ListTop20CanonicalConnectorsAndSchemas(t *testing.T) {
	cat, err := catalog.New()
	if err != nil {
		t.Fatalf("catalog.New: %v", err)
	}

	ctx := ports.WithAccount(context.Background(), conformance.AcmeAccountID)
	templates, err := cat.ListTop20(ctx)
	if err != nil {
		t.Fatalf("ListTop20: %v", err)
	}
	if len(templates) != 20 {
		t.Fatalf("ListTop20 len = %d, want 20", len(templates))
	}

	for i, wantID := range catalog.CanonicalTop20IDs {
		tpl := templates[i]
		if tpl.ID != wantID {
			t.Fatalf("rank %d: got ID %q, want %q", i+1, tpl.ID, wantID)
		}
		if tpl.Slug != wantID {
			t.Fatalf("%s: slug = %q, want %q", wantID, tpl.Slug, wantID)
		}
		if len(tpl.ToolAnnotations) == 0 {
			t.Fatalf("%s: ToolAnnotations is empty", wantID)
		}
		if len(tpl.PolicyDefaults) == 0 {
			t.Fatalf("%s: PolicyDefaults is empty", wantID)
		}
		if tpl.SetupCardHint == "" {
			t.Fatalf("%s: SetupCardHint is empty", wantID)
		}

		// Verify full manifest and 1-click setup card schema.
		m, err := cat.GetManifest(ctx, wantID)
		if err != nil {
			t.Fatalf("GetManifest(%q): %v", wantID, err)
		}
		if err := m.Validate(); err != nil {
			t.Fatalf("Manifest(%q).Validate(): %v", wantID, err)
		}
		card, err := cat.SetupCard(ctx, wantID)
		if err != nil {
			t.Fatalf("SetupCard(%q): %v", wantID, err)
		}
		if card.TestID != "integration-top20-connect-"+wantID {
			t.Fatalf("%s: setup card test_id = %q", wantID, card.TestID)
		}
		if card.CTALabel == "" || !card.AuthFlow.Valid() {
			t.Fatalf("%s: invalid setup card CTA/AuthFlow: %+v", wantID, card)
		}
		// Check explicit annotations on every tool.
		for _, tool := range m.Tools {
			if tool.Annotations.ReadOnlyHint == nil ||
				tool.Annotations.DestructiveHint == nil ||
				tool.Annotations.OpenWorldHint == nil ||
				tool.Annotations.IdempotentHint == nil {
				t.Fatalf("%s.%s missing explicit annotations", wantID, tool.Name)
			}
		}
	}

	// Verify exact 1:1 byte parity between catalog/integrations/*.yaml and
	// embedded internal/integrations/catalog/manifests/*.yaml, plus zero
	// legacy CR-011 branding anywhere in the YAML files.
	root := repoRoot(t)
	canonicalDir := filepath.Join(root, "catalog", "integrations")
	embeddedDir := filepath.Join(root, "internal", "integrations", "catalog", "manifests")

	canonicalEntries, err := os.ReadDir(canonicalDir)
	if err != nil {
		t.Fatalf("read catalog/integrations: %v", err)
	}
	embeddedEntries, err := os.ReadDir(embeddedDir)
	if err != nil {
		t.Fatalf("read embedded manifests: %v", err)
	}
	canonicalNames := yamlFileNames(canonicalEntries)
	embeddedNames := yamlFileNames(embeddedEntries)
	if len(canonicalNames) != 20 || len(embeddedNames) != 20 {
		t.Fatalf("yaml count mismatch: canonical=%d embedded=%d want 20", len(canonicalNames), len(embeddedNames))
	}
	for i := range canonicalNames {
		if canonicalNames[i] != embeddedNames[i] {
			t.Fatalf("filename mismatch at %d: %q vs %q", i, canonicalNames[i], embeddedNames[i])
		}
		a, err := os.ReadFile(filepath.Join(canonicalDir, canonicalNames[i]))
		if err != nil {
			t.Fatalf("read canonical %s: %v", canonicalNames[i], err)
		}
		b, err := os.ReadFile(filepath.Join(embeddedDir, embeddedNames[i]))
		if err != nil {
			t.Fatalf("read embedded %s: %v", embeddedNames[i], err)
		}
		if !bytes.Equal(a, b) {
			t.Fatalf("manifest drift detected: %s differs between catalog/integrations/ and internal/integrations/catalog/manifests/", canonicalNames[i])
		}
		if strings.Contains(strings.ToLower(string(a)), "human"+"ify") {
			t.Fatalf("CR-011 brand violation: %s contains forbidden legacy branding", canonicalNames[i])
		}
	}

	// Verify LoadFromDir succeeds against canonical catalog/integrations/.
	diskCat, err := catalog.LoadFromDir(canonicalDir)
	if err != nil {
		t.Fatalf("LoadFromDir(%q): %v", canonicalDir, err)
	}
	diskList, err := diskCat.ListTop20(ctx)
	if err != nil || len(diskList) != 20 {
		t.Fatalf("diskCat.ListTop20: len=%d err=%v", len(diskList), err)
	}

	// Run the shared pkg/ports/prodcap conformance suite for IntegrationCatalog.
	conformance.RunIntegrationCatalogSuite(t, func(_ *testing.T) prodcap.IntegrationCatalog {
		return cat
	}, "stripe")
}

func TestAC1_RejectsUnsafeOrCorruptManifests(t *testing.T) {
	// Missing explicit annotations, pay tool defaulting to allow, and legacy branding
	// must all fail Manifest.Validate().
	tr := true
	fa := false
	badCases := []struct {
		name   string
		mutate func(*catalog.Manifest)
	}{
		{
			name: "pay_tool_allow_rejected",
			mutate: func(m *catalog.Manifest) {
				for i := range m.Tools {
					if m.Tools[i].Name == "create_charge" {
						m.Tools[i].Policy = registry.ToolPolicyAllow
					}
				}
				m.PolicyDefaults["create_charge"] = "allow"
			},
		},
		{
			name: "missing_annotation_rejected",
			mutate: func(m *catalog.Manifest) {
				m.Tools[0].Annotations.OpenWorldHint = nil
			},
		},
		{
			name: "readonly_and_destructive_conflict_rejected",
			mutate: func(m *catalog.Manifest) {
				m.Tools[0].Annotations.ReadOnlyHint = &tr
				m.Tools[0].Annotations.DestructiveHint = &tr
			},
		},
		{
			name: "legacy_branding_rejected",
			mutate: func(m *catalog.Manifest) {
				m.Description = "Powered by " + "Human" + "ify legacy engine"
			},
		},
		{
			name: "endpoint_userinfo_rejected",
			mutate: func(m *catalog.Manifest) {
				m.EndpointURL = "https://user:secret@mcp.stripe.com"
			},
		},
		{
			name: "placeholder_secret_help_rejected",
			mutate: func(m *catalog.Manifest) {
				m.RequiredSecrets[0].Help = "Use ${STRIPE_KEY} directly"
			},
		},
		{
			name: "wrong_setup_testid_rejected",
			mutate: func(m *catalog.Manifest) {
				m.SetupCard.TestID = "wrong-testid"
			},
		},
		{
			name: "non_readonly_tool_allow_rejected",
			mutate: func(m *catalog.Manifest) {
				m.Tools[0].Annotations.ReadOnlyHint = &fa
				m.Tools[0].Policy = registry.ToolPolicyAllow
			},
		},
	}

	cat := catalog.MustNew()
	ctx := context.Background()
	for _, tc := range badCases {
		t.Run(tc.name, func(t *testing.T) {
			m, err := cat.GetManifest(ctx, "stripe")
			if err != nil {
				t.Fatalf("GetManifest: %v", err)
			}
			tc.mutate(&m)
			if err := m.Validate(); !errors.Is(err, catalog.ErrManifestInvalid) {
				t.Fatalf("Validate() err = %v, want ErrManifestInvalid", err)
			}
		})
	}

	// Incomplete catalog directory (missing canonical connectors) must fail LoadFromFS.
	if _, err := catalog.LoadFromFS(fstest.MapFS{}); !errors.Is(err, catalog.ErrManifestInvalid) {
		t.Fatalf("LoadFromFS(empty) err = %v, want ErrManifestInvalid", err)
	}
}

func TestAC2_MaterializeAndRegisterWithMCPRegistry(t *testing.T) {
	var logBuf bytes.Buffer
	logger := slog.New(slog.NewJSONHandler(&logBuf, &slog.HandlerOptions{Level: slog.LevelDebug}))
	cat := catalog.MustNew(catalog.WithLogger(logger))

	ctx := ports.WithAccount(context.Background(), "acct-acme")

	// 1. Verify prodcap.IntegrationCatalog.MaterializeServerConfig rejects plaintext
	//    secrets, ${VAR} placeholders, URL userinfo, missing account, and cross-tenant requests.
	if _, err := cat.MaterializeServerConfig(context.Background(), prodcap.MaterializeRequest{
		TemplateID: "stripe",
		AccountID:  "acct-acme",
		SecretRefs: map[string]string{"STRIPE_API_KEY": "gsm:STRIPE_API_KEY"},
	}); !errors.Is(err, ports.ErrMissingAccount) {
		t.Fatalf("missing account err = %v, want ErrMissingAccount", err)
	}

	if _, err := cat.MaterializeServerConfig(ctx, prodcap.MaterializeRequest{
		TemplateID: "stripe",
		AccountID:  "acct-other",
		SecretRefs: map[string]string{"STRIPE_API_KEY": "gsm:STRIPE_API_KEY"},
	}); !errors.Is(err, ports.ErrNotFound) {
		t.Fatalf("cross-tenant err = %v, want ErrNotFound", err)
	}

	for _, rawSecret := range []string{
		"sk_live_51RawPlaintextSecret",
		"${STRIPE_API_KEY}",
		"vault:acme/../escape",
		"keychain:has space",
	} {
		if _, err := cat.MaterializeServerConfig(ctx, prodcap.MaterializeRequest{
			TemplateID: "stripe",
			AccountID:  "acct-acme",
			SecretRefs: map[string]string{"STRIPE_API_KEY": rawSecret},
		}); !errors.Is(err, prodcap.ErrPlaintextSecretRejected) {
			t.Fatalf("raw secret %q err = %v, want ErrPlaintextSecretRejected", rawSecret, err)
		}
	}

	if _, err := cat.MaterializeServerConfig(ctx, prodcap.MaterializeRequest{
		TemplateID:       "stripe",
		AccountID:        "acct-acme",
		EndpointOverride: "https://user:pass@mcp.stripe.com",
		SecretRefs:       map[string]string{"STRIPE_API_KEY": "gsm:STRIPE_API_KEY"},
	}); !errors.Is(err, ports.ErrInvalidInput) {
		t.Fatalf("userinfo endpoint err = %v, want ErrInvalidInput", err)
	}

	// Valid MaterializeServerConfig succeeds and keeps pay tools ask-by-default.
	matStripe, err := cat.MaterializeServerConfig(ctx, prodcap.MaterializeRequest{
		TemplateID: "stripe",
		AccountID:  "acct-acme",
		BotID:      "bot-atlas",
		SecretRefs: map[string]string{"STRIPE_API_KEY": "gsm:STRIPE_API_KEY"},
	})
	if err != nil {
		t.Fatalf("MaterializeServerConfig(stripe): %v", err)
	}
	if matStripe.PolicyDefaults["create_charge"] != "ask" || matStripe.PolicyDefaults["create_refund"] != "ask" || matStripe.PolicyDefaults["pay"] != "ask" {
		t.Fatalf("stripe payment tools must default to ask: %+v", matStripe.PolicyDefaults)
	}
	if matStripe.PolicyDefaults["list_invoices"] != "allow" {
		t.Fatalf("stripe list_invoices policy = %q, want allow", matStripe.PolicyDefaults["list_invoices"])
	}
	// Secret ref value must NEVER appear in logs.
	if strings.Contains(logBuf.String(), "gsm:STRIPE_API_KEY") || strings.Contains(logBuf.String(), "sk_live_") {
		t.Fatalf("secret ref or raw key leaked into logs: %s", logBuf.String())
	}

	// 2. Register github, slack, and stripe cleanly with real MCP-REGISTRY Manager!
	secrets := fakes.NewMemorySecrets()
	for ref, val := range map[string]string{
		"keychain:github/token": "resolved-gh-secret-value",
		"gsm:SLACK_BOT_TOKEN":   "resolved-slack-secret-value",
		"gsm:STRIPE_API_KEY":    "resolved-stripe-secret-value",
	} {
		if err := secrets.Put(ctx, ref, val); err != nil {
			t.Fatalf("secrets.Put(%s): %v", ref, err)
		}
	}
	resolvedHeaders := map[string]string{}
	dialer := func(_ context.Context, cfg registry.ServerConfig, _, headers map[string]string) (ports.MCPSession, error) {
		resolvedHeaders[cfg.ConnectorID] = headers["Authorization"]
		m, err := cat.GetManifest(context.Background(), cfg.ConnectorID)
		if err != nil {
			return nil, err
		}
		mcpTools := make([]ports.MCPTool, len(m.Tools))
		for i, ts := range m.Tools {
			ro := *ts.Annotations.ReadOnlyHint
			des := *ts.Annotations.DestructiveHint
			ow := *ts.Annotations.OpenWorldHint
			idemp := *ts.Annotations.IdempotentHint
			mcpTools[i] = ports.MCPTool{
				Name:        ts.Name,
				Description: ts.Description,
				Annotations: &ports.ToolAnnotations{
					ReadOnlyHint:    ro,
					DestructiveHint: &des,
					OpenWorldHint:   &ow,
					IdempotentHint:  idemp,
				},
			}
		}
		return &connectorMCPSession{tools: mcpTools}, nil
	}

	mgr := registry.NewManager(
		registry.WithIntegrationCatalog(cat.RegistryAdapter()),
		registry.WithSecrets(secrets),
		registry.WithDialer(dialer),
	)
	if len(mgr.IntegrationCatalog().ListTop20()) != 20 {
		t.Fatalf("Manager IntegrationCatalog().ListTop20() = %d, want 20", len(mgr.IntegrationCatalog().ListTop20()))
	}

	// RegistryAdapter.Materialize must also reject plaintext secrets.
	if _, err := mgr.IntegrationCatalog().Materialize("stripe", "srv-bad", "acct-acme", "account", map[string]string{
		"STRIPE_API_KEY": "sk_live_plaintext_nope",
	}); !errors.Is(err, prodcap.ErrPlaintextSecretRejected) {
		t.Fatalf("RegistryAdapter.Materialize plaintext err = %v, want ErrPlaintextSecretRejected", err)
	}

	connectors := []struct {
		id         string
		serverID   string
		secretKey  string
		secretRef  string
		allowTools []string
		askTools   []string
	}{
		{
			id:         "github",
			serverID:   "srv-github",
			secretKey:  "GITHUB_TOKEN",
			secretRef:  "keychain:github/token",
			allowTools: []string{"list_issues", "get_pull_request", "list_workflows"},
			askTools:   []string{"create_issue", "create_commit", "merge_pull_request"},
		},
		{
			id:         "slack",
			serverID:   "srv-slack",
			secretKey:  "SLACK_BOT_TOKEN",
			secretRef:  "gsm:SLACK_BOT_TOKEN",
			allowTools: []string{"list_channels", "read_history", "search_messages"},
			askTools:   []string{"post_message", "send_dm"},
		},
		{
			id:         "stripe",
			serverID:   "srv-stripe",
			secretKey:  "STRIPE_API_KEY",
			secretRef:  "gsm:STRIPE_API_KEY",
			allowTools: []string{"list_customers", "list_invoices", "list_subscriptions"},
			askTools:   []string{"create_charge", "create_refund"},
		},
	}

	for _, tc := range connectors {
		cfg, err := mgr.IntegrationCatalog().Materialize(tc.id, tc.serverID, "acct-acme", "account", map[string]string{
			tc.secretKey: tc.secretRef,
		})
		if err != nil {
			t.Fatalf("Materialize(%s): %v", tc.id, err)
		}
		if cfg.Source != registry.SourceCatalogPrefix+tc.id {
			t.Fatalf("%s: source = %q, want %q", tc.id, cfg.Source, registry.SourceCatalogPrefix+tc.id)
		}
		// Ensure zero plaintext secret in headers/env — only secret ref!
		authHdr := cfg.Headers["Authorization"]
		if !strings.Contains(authHdr, tc.secretRef) {
			t.Fatalf("%s: Authorization header = %q, want secret ref %q", tc.id, authHdr, tc.secretRef)
		}

		created, err := mgr.Create(ctx, cfg)
		if err != nil {
			t.Fatalf("mgr.Create(%s): %v", tc.id, err)
		}
		if err := mgr.GrantBot(ctx, "bot-atlas", created.ID); err != nil {
			t.Fatalf("mgr.GrantBot(%s): %v", tc.id, err)
		}
		sess, err := mgr.Connect(ctx, created)
		if err != nil {
			t.Fatalf("mgr.Connect(%s): %v", tc.id, err)
		}
		tools, err := sess.Tools(ctx)
		if err != nil {
			t.Fatalf("sess.Tools(%s): %v", tc.id, err)
		}
		byName := make(map[string]ports.MCPTool, len(tools))
		for _, tool := range tools {
			byName[tool.Name] = tool
		}
		for _, name := range tc.allowTools {
			tool, ok := byName[name]
			if !ok {
				t.Fatalf("%s: missing expected allow tool %q", tc.id, name)
			}
			if got := registry.EffectiveToolPolicy(created, tool); got != registry.ToolPolicyAllow {
				t.Fatalf("%s.%s EffectiveToolPolicy = %q, want allow", tc.id, name, got)
			}
		}
		for _, name := range tc.askTools {
			tool, ok := byName[name]
			if !ok {
				t.Fatalf("%s: missing expected ask tool %q", tc.id, name)
			}
			if got := registry.EffectiveToolPolicy(created, tool); got != registry.ToolPolicyAsk {
				t.Fatalf("%s.%s EffectiveToolPolicy = %q, want ask", tc.id, name, got)
			}
		}
	}

	// Verify secret refs were resolved at dial time without storing plaintext on config.
	if resolvedHeaders["stripe"] != "Bearer resolved-stripe-secret-value" {
		t.Fatalf("resolved stripe auth header mismatch")
	}
	if resolvedHeaders["github"] != "Bearer resolved-gh-secret-value" {
		t.Fatalf("resolved github auth header mismatch")
	}
	if resolvedHeaders["slack"] != "Bearer resolved-slack-secret-value" {
		t.Fatalf("resolved slack auth header mismatch")
	}

	// Register all three connectors' tools onto a real bot ToolRegistry.
	toolReg := loop.NewToolRegistry()
	count, err := mgr.RegisterForBot(ctx, "bot-atlas", toolReg)
	if err != nil {
		t.Fatalf("mgr.RegisterForBot: %v", err)
	}
	if count != 16 { // github(6) + slack(5) + stripe(5)
		t.Fatalf("RegisterForBot registered %d tools, want 16", count)
	}
}

func TestAC4_WireCloudAndHugodCompositionRoots(t *testing.T) {
	// 1. hugo-cloud composition root wiring.
	cloudA := &cloudapp.App{
		Repos:  cloudapp.NewRepos(),
		Logger: slog.New(slog.NewTextHandler(&bytes.Buffer{}, nil)),
	}
	catalog.WireCloud(cloudA)
	wiredCloud, ok := catalog.FromCloudApp(cloudA)
	if !ok || wiredCloud == nil {
		t.Fatalf("FromCloudApp returned ok=%v cat=%v, want wired catalog", ok, wiredCloud)
	}
	if rawPort, ok := cloudA.Repos.Lookup(catalog.CloudRepoKeyIntegrationCatalog); !ok {
		t.Fatalf("missing %s on cloud App.Repos", catalog.CloudRepoKeyIntegrationCatalog)
	} else if _, ok := rawPort.(prodcap.IntegrationCatalog); !ok {
		t.Fatalf("repo %s does not implement prodcap.IntegrationCatalog", catalog.CloudRepoKeyIntegrationCatalog)
	}
	if rawReg, ok := cloudA.Repos.Lookup(catalog.CloudRepoKeyMCPRegistryCatalog); !ok {
		t.Fatalf("missing %s on cloud App.Repos", catalog.CloudRepoKeyMCPRegistryCatalog)
	} else if _, ok := rawReg.(registry.IntegrationCatalog); !ok {
		t.Fatalf("repo %s does not implement registry.IntegrationCatalog", catalog.CloudRepoKeyMCPRegistryCatalog)
	}

	// 2. hugod composition root wiring + cleanup hook.
	botA := &botapp.App{
		Logger: slog.New(slog.NewTextHandler(&bytes.Buffer{}, nil)),
	}
	if err := catalog.WireHugod(botA); err != nil {
		t.Fatalf("WireHugod: %v", err)
	}
	wiredBot := catalog.ForHugodApp(botA)
	if wiredBot == nil {
		t.Fatalf("ForHugodApp returned nil after WireHugod")
	}
	list, err := wiredBot.ListTop20(context.Background())
	if err != nil || len(list) != 20 {
		t.Fatalf("wiredBot.ListTop20: len=%d err=%v", len(list), err)
	}
	if err := botA.Close(context.Background()); err != nil {
		t.Fatalf("botA.Close: %v", err)
	}
	if got := catalog.ForHugodApp(botA); got != nil {
		t.Fatalf("ForHugodApp still non-nil after botA.Close")
	}
}

func yamlFileNames(entries []fs.DirEntry) []string {
	var out []string
	for _, e := range entries {
		if !e.IsDir() && strings.HasSuffix(e.Name(), ".yaml") {
			out = append(out, e.Name())
		}
	}
	sort.Strings(out)
	return out
}
