package registry_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	sdkmetric "go.opentelemetry.io/otel/sdk/metric"
	"go.opentelemetry.io/otel/sdk/metric/metricdata"

	"github.com/hugo-ai/hugo/internal/agent/loop"
	"github.com/hugo-ai/hugo/internal/mcp/registry"
	"github.com/hugo-ai/hugo/internal/store/bots"
	mcpskills "github.com/hugo-ai/hugo/internal/store/mcp-skills"
	"github.com/hugo-ai/hugo/internal/store/migrate"
	"github.com/hugo-ai/hugo/internal/telemetry"
	"github.com/hugo-ai/hugo/pkg/ports"
	"github.com/hugo-ai/hugo/pkg/ports/core/fakes"
	mcpfake "github.com/hugo-ai/hugo/pkg/ports/mcp/fake"
)

// stubSession is a minimal controllable ports.MCPSession for testing session
// lifecycle, namespacing, close counting, and health probe failures.
type stubSession struct {
	mu          sync.Mutex
	serverLabel string
	tools       []ports.MCPTool
	toolsErr    error
	calls       int
	closed      atomic.Bool
	closeCount  atomic.Int32
}

func newStubSession(label string, tools ...ports.MCPTool) *stubSession {
	return &stubSession{
		serverLabel: label,
		tools:       tools,
	}
}

func (s *stubSession) Tools(_ context.Context) ([]ports.MCPTool, error) {
	if s.closed.Load() {
		return nil, ports.ErrMCPSessionClosed
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.toolsErr != nil {
		return nil, s.toolsErr
	}
	return slices.Clone(s.tools), nil
}

func (s *stubSession) Call(_ context.Context, name string, args map[string]any) (*ports.MCPToolResult, error) {
	if s.closed.Load() {
		return nil, ports.ErrMCPSessionClosed
	}
	s.mu.Lock()
	s.calls++
	label := s.serverLabel
	found := false
	for _, t := range s.tools {
		if t.Name == name {
			found = true
			break
		}
	}
	s.mu.Unlock()
	if !found {
		return nil, fmt.Errorf("%w: %s", ports.ErrUnknownTool, name)
	}
	raw, _ := json.Marshal(map[string]any{
		"server": label,
		"tool":   name,
		"args":   args,
	})
	return &ports.MCPToolResult{
		Content:           []ports.MCPContent{{Type: "text", Text: string(raw)}},
		StructuredContent: raw,
	}, nil
}

func (s *stubSession) Resources(_ context.Context) ([]ports.MCPResource, error) { return nil, nil }

func (s *stubSession) ReadResource(_ context.Context, _ string) ([]ports.MCPResourceContents, error) {
	return nil, ports.ErrUnknownResource
}

func (s *stubSession) Prompts(_ context.Context) ([]ports.MCPPrompt, error) { return nil, nil }

func (s *stubSession) Close() error {
	s.closed.Store(true)
	s.closeCount.Add(1)
	return nil
}

type stubBotGrantLister struct {
	mu     sync.RWMutex
	byAcct map[string]map[string][]bots.BotGrant
}

func (l *stubBotGrantLister) ListByBot(ctx context.Context, botID string) ([]bots.BotGrant, error) {
	acct, err := ports.RequireAccount(ctx)
	if err != nil {
		return nil, err
	}
	l.mu.RLock()
	defer l.mu.RUnlock()
	if l.byAcct[acct] == nil {
		return nil, nil
	}
	return slices.Clone(l.byAcct[acct][botID]), nil
}

// TestAC1_GrantVisibilityOtherBotAbsent verifies AC-1:
// Given a server granted to bot atlas only, when another bot lists tools,
// then the server's tools are absent.
func TestAC1_GrantVisibilityOtherBotAbsent(t *testing.T) {
	t.Parallel()

	ctxAcme := ports.WithAccount(context.Background(), "01H0000000000000000000ACME")
	ctxGlobex := ports.WithAccount(context.Background(), "01H00000000000000000GLOBEX")

	dialer := func(_ context.Context, cfg registry.ServerConfig, _, _ map[string]string) (ports.MCPSession, error) {
		return mcpfake.New(), nil
	}

	t.Run("account_scoped_server_granted_to_atlas_only", func(t *testing.T) {
		t.Parallel()

		grantLister := &stubBotGrantLister{
			byAcct: map[string]map[string][]bots.BotGrant{
				"01H0000000000000000000ACME": {
					"atlas": {
						{ID: "grant-1", AccountID: "01H0000000000000000000ACME", BotID: "atlas", Kind: "mcp", Ref: "srv-github"},
						{ID: "grant-2", AccountID: "01H0000000000000000000ACME", BotID: "atlas", Kind: "skill", Ref: "ignored-skill"},
					},
				},
			},
		}

		mgr := registry.NewManager(
			registry.WithDialer(dialer),
			registry.WithGrantSource(registry.BotGrantRepoAdapter{Repo: grantLister}),
		)
		defer func() { _ = mgr.CloseAll(context.Background()) }()

		_, err := mgr.Create(ctxAcme, registry.ServerConfig{
			ID:        "srv-github",
			Name:      "github",
			Transport: registry.TransportStreamableHTTP,
			URL:       "https://api.githubcopilot.com/mcp",
			RunsOn:    registry.RunsOnGateway,
			Scope:     registry.ScopeAccount,
			Source:    registry.SourceUser,
			Enabled:   true,
		})
		if err != nil {
			t.Fatalf("Create: %v", err)
		}

		// Bot atlas sees all tools from github.
		atlasTools, err := mgr.ListBotTools(ctxAcme, "atlas")
		if err != nil {
			t.Fatalf("ListBotTools(atlas): %v", err)
		}
		if len(atlasTools) == 0 {
			t.Fatal("expected atlas to see github tools, got 0")
		}
		for _, nt := range atlasTools {
			if !strings.HasPrefix(nt.QualifiedName, "github__") {
				t.Errorf("expected qualified tool name prefixed with github__, got %q", nt.QualifiedName)
			}
		}

		// Register into ToolRegistry for atlas vs another bot ("scout").
		atlasReg := loop.NewToolRegistry()
		nAtlas, err := mgr.RegisterForBot(ctxAcme, "atlas", atlasReg)
		if err != nil {
			t.Fatalf("RegisterForBot(atlas): %v", err)
		}
		if nAtlas != len(atlasTools) {
			t.Errorf("registered %d tools for atlas, want %d", nAtlas, len(atlasTools))
		}

		scoutTools, err := mgr.ListBotTools(ctxAcme, "scout")
		if err != nil {
			t.Fatalf("ListBotTools(scout): %v", err)
		}
		if len(scoutTools) != 0 {
			t.Errorf("expected 0 tools for ungranted bot scout, got %+v", scoutTools)
		}

		scoutReg := loop.NewToolRegistry()
		nScout, err := mgr.RegisterForBot(ctxAcme, "scout", scoutReg)
		if err != nil {
			t.Fatalf("RegisterForBot(scout): %v", err)
		}
		if nScout != 0 || len(scoutReg.Names()) != 0 {
			t.Errorf("expected 0 tools registered for scout, got n=%d names=%v", nScout, scoutReg.Names())
		}

		// Cross-tenant isolation: globex cannot see acme's server even for bot "atlas".
		globexTools, err := mgr.ListBotTools(ctxGlobex, "atlas")
		if err != nil {
			t.Fatalf("ListBotTools(globex): %v", err)
		}
		if len(globexTools) != 0 {
			t.Errorf("expected 0 tools across tenant boundary, got %+v", globexTools)
		}
	})

	t.Run("bot_scoped_server_visible_to_atlas_only", func(t *testing.T) {
		t.Parallel()

		mgr := registry.NewManager(registry.WithDialer(dialer))
		defer func() { _ = mgr.CloseAll(context.Background()) }()

		_, err := mgr.Create(ctxAcme, registry.ServerConfig{
			ID:        "srv-local",
			Name:      "notes",
			Transport: registry.TransportStdio,
			Command:   "notes-mcp",
			RunsOn:    registry.RunsOnHost,
			Scope:     "bot:atlas",
			Source:    registry.SourceUser,
			Enabled:   true,
		})
		if err != nil {
			t.Fatalf("Create: %v", err)
		}

		atlasTools, err := mgr.ListBotTools(ctxAcme, "atlas")
		if err != nil {
			t.Fatalf("ListBotTools(atlas): %v", err)
		}
		if len(atlasTools) == 0 {
			t.Fatal("expected bot:atlas scoped server tools to be visible to atlas")
		}

		otherTools, err := mgr.ListBotTools(ctxAcme, "scout")
		if err != nil {
			t.Fatalf("ListBotTools(scout): %v", err)
		}
		if len(otherTools) != 0 {
			t.Errorf("expected bot:atlas scoped server tools to be absent for scout, got %+v", otherTools)
		}
	})

	t.Run("default_manager_fails_closed_without_grants_unless_opted_out", func(t *testing.T) {
		t.Parallel()

		// Default NewManager fails closed when no GrantSource and no grants exist.
		closedMgr := registry.NewManager(registry.WithDialer(dialer))
		defer func() { _ = closedMgr.CloseAll(context.Background()) }()

		if _, err := closedMgr.Create(ctxAcme, registry.ServerConfig{
			ID:        "srv-closed",
			Name:      "crm",
			Transport: registry.TransportStreamableHTTP,
			URL:       "https://mcp.hugo.internal/connectors/crm",
			RunsOn:    registry.RunsOnGateway,
			Scope:     registry.ScopeAccount,
			Source:    registry.SourceUser,
			Enabled:   true,
		}); err != nil {
			t.Fatalf("Create(closedMgr): %v", err)
		}
		tools, err := closedMgr.ListBotTools(ctxAcme, "atlas")
		if err != nil {
			t.Fatalf("ListBotTools(closedMgr): %v", err)
		}
		if len(tools) != 0 {
			t.Fatalf("expected fail-closed default to hide ungranted account-scoped server, got %d tools", len(tools))
		}

		// Explicit opt-out via WithRequireExplicitGrants(false) exposes account-scoped servers.
		openMgr := registry.NewManager(
			registry.WithDialer(dialer),
			registry.WithRequireExplicitGrants(false),
		)
		defer func() { _ = openMgr.CloseAll(context.Background()) }()

		if _, err := openMgr.Create(ctxAcme, registry.ServerConfig{
			ID:        "srv-open",
			Name:      "crm",
			Transport: registry.TransportStreamableHTTP,
			URL:       "https://mcp.hugo.internal/connectors/crm",
			RunsOn:    registry.RunsOnGateway,
			Scope:     registry.ScopeAccount,
			Source:    registry.SourceUser,
			Enabled:   true,
		}); err != nil {
			t.Fatalf("Create(openMgr): %v", err)
		}
		openTools, err := openMgr.ListBotTools(ctxAcme, "atlas")
		if err != nil {
			t.Fatalf("ListBotTools(openMgr): %v", err)
		}
		if len(openTools) == 0 {
			t.Fatal("expected WithRequireExplicitGrants(false) to expose account-scoped server tools")
		}
	})
}

// TestAC2_NamespacingNoCollision verifies AC-2:
// Given two servers exposing `search`, when both are granted, then the tools
// are `a__search` and `b__search` with no collision.
func TestAC2_NamespacingNoCollision(t *testing.T) {
	t.Parallel()

	ctx := ports.WithAccount(context.Background(), "01H0000000000000000000ACME")

	searchTool := ports.MCPTool{
		Name:        "search",
		Description: "Search indexed records",
		InputSchema: json.RawMessage(`{"type":"object","properties":{"q":{"type":"string"}}}`),
		Annotations: &ports.ToolAnnotations{ReadOnlyHint: true},
	}

	sessA := newStubSession("server-a", searchTool)
	sessB := newStubSession("server-b", searchTool)

	dialer := func(_ context.Context, cfg registry.ServerConfig, _, _ map[string]string) (ports.MCPSession, error) {
		switch cfg.Name {
		case "a":
			return sessA, nil
		case "b":
			return sessB, nil
		default:
			return nil, fmt.Errorf("unexpected server %q", cfg.Name)
		}
	}

	mgr := registry.NewManager(registry.WithDialer(dialer))
	defer func() { _ = mgr.CloseAll(context.Background()) }()

	for _, s := range []struct {
		id   string
		name string
		url  string
	}{
		{"srv-a", "a", "https://a.example.test/mcp"},
		{"srv-b", "b", "https://b.example.test/mcp"},
	} {
		if _, err := mgr.Create(ctx, registry.ServerConfig{
			ID:        s.id,
			Name:      s.name,
			Transport: registry.TransportStreamableHTTP,
			URL:       s.url,
			RunsOn:    registry.RunsOnGateway,
			Scope:     registry.ScopeAccount,
			Source:    registry.SourceUser,
			Enabled:   true,
		}); err != nil {
			t.Fatalf("Create(%s): %v", s.name, err)
		}
	}

	if err := mgr.GrantBot(ctx, "atlas", "a"); err != nil {
		t.Fatalf("GrantBot(a): %v", err)
	}
	if err := mgr.GrantBot(ctx, "atlas", "b"); err != nil {
		t.Fatalf("GrantBot(b): %v", err)
	}

	tools, err := mgr.ListBotTools(ctx, "atlas")
	if err != nil {
		t.Fatalf("ListBotTools: %v", err)
	}
	if len(tools) != 2 {
		t.Fatalf("expected 2 tools, got %d: %+v", len(tools), tools)
	}
	if tools[0].QualifiedName != "a__search" || tools[1].QualifiedName != "b__search" {
		t.Fatalf("got qualified names [%q, %q], want [a__search, b__search]", tools[0].QualifiedName, tools[1].QualifiedName)
	}

	// Register into the run loop ToolRegistry and verify dispatch routes to the
	// matching server with ToolClassMCP and Untrusted provenance intact.
	reg := loop.NewToolRegistry()
	n, err := mgr.RegisterForBot(ctx, "atlas", reg)
	if err != nil {
		t.Fatalf("RegisterForBot: %v", err)
	}
	if n != 2 {
		t.Fatalf("RegisterForBot returned %d, want 2", n)
	}
	gotNames := reg.Names()
	if !slices.Equal(gotNames, []string{"a__search", "b__search"}) {
		t.Fatalf("reg.Names() = %v, want [a__search b__search]", gotNames)
	}

	for _, tc := range []struct {
		qualified  string
		wantServer string
		wantSource string
	}{
		{"a__search", "server-a", "mcp:a"},
		{"b__search", "server-b", "mcp:b"},
	} {
		meta, ok := reg.Lookup(tc.qualified)
		if !ok {
			t.Fatalf("Lookup(%q) not found", tc.qualified)
		}
		if meta.Class != loop.ToolClassMCP || !meta.Untrusted || meta.Source != tc.wantSource {
			t.Errorf("tool %q metadata = %+v, want class=mcp untrusted=true source=%s", tc.qualified, meta, tc.wantSource)
		}
		out, err := reg.Dispatch(ctx, loop.ToolContext{
			AccountID: "01H0000000000000000000ACME",
			BotID:     "atlas",
			RunID:     "run-1",
			Call: ports.ToolCall{
				ID:        "call-" + tc.qualified,
				Name:      tc.qualified,
				Arguments: json.RawMessage(`{"q":"hello"}`),
			},
		})
		if err != nil {
			t.Fatalf("Dispatch(%q): %v", tc.qualified, err)
		}
		if !out.Untrusted || out.Source != tc.wantSource {
			t.Errorf("Dispatch(%q) result untrusted=%v source=%q, want true %q", tc.qualified, out.Untrusted, out.Source, tc.wantSource)
		}
		if !strings.Contains(out.Content, tc.wantServer) {
			t.Errorf("Dispatch(%q) content = %s, want %q", tc.qualified, out.Content, tc.wantServer)
		}
	}

	// Creating a third server with a duplicate name ("a") in the same account
	// must be rejected so two servers cannot silently collide on "a__*".
	_, err = mgr.Create(ctx, registry.ServerConfig{
		ID:        "srv-a-dup",
		Name:      "a",
		Transport: registry.TransportStreamableHTTP,
		URL:       "https://a2.example.test/mcp",
		RunsOn:    registry.RunsOnGateway,
		Scope:     registry.ScopeAccount,
		Source:    registry.SourceUser,
		Enabled:   true,
	})
	if !errors.Is(err, registry.ErrServerConflict) {
		t.Errorf("duplicate server name error = %v, want ErrServerConflict", err)
	}
}

// TestAC3_LifecycleRestartAppliersSecretsAndTelemetry verifies AC-3 and
// deliverables 1–4:
// - one live session per enabled server
// - restart on config change (and reuse on non-connection metadata updates)
// - command appliers (create, update, delete, enable) with optimistic locking & idempotency
// - secret ref validation, resolution, and redaction in logs
// - DB-MCP-SKILLS persistence round-trip
// - OTel hugo.mcp.server.health gauge emission with zero ID attributes
// - concurrent -race safety
func TestAC3_LifecycleRestartAppliersSecretsAndTelemetry(t *testing.T) {
	t.Parallel()

	t.Run("one_live_session_restart_on_config_change_and_health", func(t *testing.T) {
		t.Parallel()

		ctx := ports.WithAccount(context.Background(), "01H0000000000000000000ACME")

		var (
			dialMu   sync.Mutex
			dialCnt  int
			sessions []*stubSession
		)
		dialer := func(_ context.Context, cfg registry.ServerConfig, _, _ map[string]string) (ports.MCPSession, error) {
			dialMu.Lock()
			defer dialMu.Unlock()
			dialCnt++
			s := newStubSession(fmt.Sprintf("%s#%d", cfg.Name, dialCnt), ports.MCPTool{
				Name:        "ping",
				Description: "Ping tool",
				Annotations: &ports.ToolAnnotations{ReadOnlyHint: true},
			})
			sessions = append(sessions, s)
			return s, nil
		}

		reader := sdkmetric.NewManualReader()
		mp := sdkmetric.NewMeterProvider(sdkmetric.WithReader(reader))
		t.Cleanup(func() { _ = mp.Shutdown(context.Background()) })

		var logBuf bytes.Buffer
		logger := slog.New(slog.NewJSONHandler(&logBuf, nil))

		mgr := registry.NewManager(
			registry.WithDialer(dialer),
			registry.WithMeter(mp.Meter(telemetry.InstrumentationName)),
			registry.WithLogger(logger),
			registry.WithClock(fakes.NewFakeClock(time.Date(2026, 12, 12, 12, 0, 0, 0, time.UTC))),
		)
		defer func() { _ = mgr.CloseAll(context.Background()) }()

		cfg := registry.ServerConfig{
			ID:        "srv-1",
			Name:      "linear",
			Transport: registry.TransportStreamableHTTP,
			URL:       "https://v1.linear.example.test/mcp",
			RunsOn:    registry.RunsOnGateway,
			Scope:     registry.ScopeAccount,
			Source:    registry.SourceUser,
			Enabled:   true,
		}
		created, err := mgr.Create(ctx, cfg)
		if err != nil {
			t.Fatalf("Create: %v", err)
		}
		if created.Version != 1 {
			t.Fatalf("created version = %d, want 1", created.Version)
		}
		if dialCnt != 1 {
			t.Fatalf("dial count after Create = %d, want 1", dialCnt)
		}

		// Calling Connect again with unchanged config reuses the single live session.
		if _, err := mgr.Connect(ctx, created); err != nil {
			t.Fatalf("Connect(reuse): %v", err)
		}
		if dialCnt != 1 {
			t.Fatalf("expected existing session reuse, dial count = %d, want 1", dialCnt)
		}

		// Non-connection update (tool policy only) must NOT restart the live session.
		created.Tools = map[string]registry.ToolPolicy{"ping": registry.ToolPolicyAllow}
		v1 := created.Version
		updatedPolicy, err := mgr.Update(ctx, created, &v1)
		if err != nil {
			t.Fatalf("Update(policy): %v", err)
		}
		if updatedPolicy.Version != 2 || dialCnt != 1 {
			t.Fatalf("after non-connection update: version=%d dialCnt=%d, want 2 and 1", updatedPolicy.Version, dialCnt)
		}

		// Connection-affecting update (URL changed) MUST close old session and dial a fresh one.
		updatedPolicy.URL = "https://v2.linear.example.test/mcp"
		v2 := updatedPolicy.Version
		updatedURL, err := mgr.Update(ctx, updatedPolicy, &v2)
		if err != nil {
			t.Fatalf("Update(url): %v", err)
		}
		if updatedURL.Version != 3 || dialCnt != 2 {
			t.Fatalf("after URL update: version=%d dialCnt=%d, want 3 and 2", updatedURL.Version, dialCnt)
		}
		if sessions[0].closeCount.Load() != 1 {
			t.Errorf("expected old session to be closed once on restart, got closeCount=%d", sessions[0].closeCount.Load())
		}
		if sessions[1].closed.Load() {
			t.Error("expected new session to remain open")
		}

		// Health check transitions degraded -> degraded -> unhealthy on 3 consecutive failures.
		sessions[1].mu.Lock()
		sessions[1].toolsErr = errors.New("upstream timeout")
		sessions[1].mu.Unlock()
		for i := 1; i <= 3; i++ {
			st, hErr := mgr.CheckHealth(ctx, "srv-1")
			if hErr == nil {
				t.Fatalf("CheckHealth #%d: expected error", i)
			}
			want := registry.HealthDegraded
			if i == 3 {
				want = registry.HealthUnhealthy
			}
			if st != want {
				t.Errorf("CheckHealth #%d state = %q, want %q", i, st, want)
			}
		}

		// Verify OTel hugo.mcp.server.health metric emitted with ONLY placement + state (no IDs!).
		var rm metricdata.ResourceMetrics
		if err := reader.Collect(context.Background(), &rm); err != nil {
			t.Fatalf("Collect metrics: %v", err)
		}
		foundMetric := false
		for _, sm := range rm.ScopeMetrics {
			for _, m := range sm.Metrics {
				if m.Name != telemetry.MetricMCPServerHealth {
					continue
				}
				foundMetric = true
				g, ok := m.Data.(metricdata.Gauge[int64])
				if !ok {
					t.Fatalf("metric %s data type %T, want Gauge[int64]", m.Name, m.Data)
				}
				for _, dp := range g.DataPoints {
					iter := dp.Attributes.Iter()
					for iter.Next() {
						k := string(iter.Attribute().Key)
						if k != "placement" && k != "state" {
							t.Errorf("forbidden attribute %q on %s", k, m.Name)
						}
					}
				}
			}
		}
		if !foundMetric {
			t.Errorf("expected metric %s to be emitted", telemetry.MetricMCPServerHealth)
		}

		// Disabling closes the live session.
		if _, err := mgr.SetEnabled(ctx, "srv-1", false, nil); err != nil {
			t.Fatalf("SetEnabled(false): %v", err)
		}
		if sessions[1].closeCount.Load() != 1 {
			t.Errorf("expected session #2 closed on disable, closeCount=%d", sessions[1].closeCount.Load())
		}
		if _, connected, err := mgr.Session(ctx, "srv-1"); err != nil || connected {
			t.Errorf("Session after disable = (connected=%v, err=%v), want (false, nil)", connected, err)
		}
	})

	t.Run("secret_ref_validation_resolution_and_log_redaction", func(t *testing.T) {
		t.Parallel()

		ctx := ports.WithAccount(context.Background(), "01H0000000000000000000ACME")
		secrets := fakes.NewMemorySecrets()
		const rawToken = "ghp_SUPER_SECRET_VALUE_987654321"
		if err := secrets.Put(ctx, "keychain:github_pat", rawToken); err != nil {
			t.Fatalf("secrets.Put: %v", err)
		}

		// Reject plaintext env var, ${VAR} placeholder, raw Authorization header, and URL credentials.
		badConfigs := []registry.ServerConfig{
			{
				ID: "b1", Name: "bad-env", Transport: registry.TransportStdio, Command: "mcp",
				Env: map[string]string{"API_KEY": "plaintext-secret"}, RunsOn: registry.RunsOnHost, Scope: registry.ScopeAccount, Source: registry.SourceUser,
			},
			{
				ID: "b2", Name: "bad-placeholder", Transport: registry.TransportStdio, Command: "mcp",
				Env: map[string]string{"API_KEY": "${API_KEY}"}, RunsOn: registry.RunsOnHost, Scope: registry.ScopeAccount, Source: registry.SourceUser,
			},
			{
				ID: "b3", Name: "bad-hdr", Transport: registry.TransportStreamableHTTP, URL: "https://mcp.example.test",
				Headers: map[string]string{"Authorization": "Bearer raw-inline-token"}, RunsOn: registry.RunsOnGateway, Scope: registry.ScopeAccount, Source: registry.SourceUser,
			},
			{
				ID: "b4", Name: "bad-url-creds", Transport: registry.TransportStreamableHTTP, URL: "https://user:pass@mcp.example.test/mcp",
				RunsOn: registry.RunsOnGateway, Scope: registry.ScopeAccount, Source: registry.SourceUser,
			},
			{
				ID: "b5", Name: "bad__name", Transport: registry.TransportStdio, Command: "mcp",
				RunsOn: registry.RunsOnHost, Scope: registry.ScopeAccount, Source: registry.SourceUser,
			},
		}
		for _, bc := range badConfigs {
			if err := bc.Validate(); !errors.Is(err, ports.ErrInvalidInput) {
				t.Errorf("Validate(%s) = %v, want ErrInvalidInput", bc.ID, err)
			}
		}

		var gotAuthHeader string
		var logBuf bytes.Buffer
		logger := slog.New(slog.NewJSONHandler(&logBuf, nil))

		mgr := registry.NewManager(
			registry.WithSecrets(secrets),
			registry.WithLogger(logger),
			registry.WithDialer(func(_ context.Context, _ registry.ServerConfig, _, headers map[string]string) (ports.MCPSession, error) {
				gotAuthHeader = headers["Authorization"]
				return mcpfake.New(), nil
			}),
		)
		defer func() { _ = mgr.CloseAll(context.Background()) }()

		_, err := mgr.Create(ctx, registry.ServerConfig{
			ID:        "srv-sec",
			Name:      "github",
			Transport: registry.TransportStreamableHTTP,
			URL:       "https://api.githubcopilot.com/mcp?debug_token=should_be_stripped",
			Headers:   map[string]string{"Authorization": "Bearer keychain:github_pat"},
			RunsOn:    registry.RunsOnGateway,
			Scope:     registry.ScopeAccount,
			Source:    registry.SourceUser,
			Enabled:   true,
		})
		if err != nil {
			t.Fatalf("Create with secret ref: %v", err)
		}
		if gotAuthHeader != "Bearer "+rawToken {
			t.Fatalf("dialer received Authorization=%q, want resolved Bearer token", gotAuthHeader)
		}
		if strings.Contains(logBuf.String(), rawToken) {
			t.Fatalf("secret value leaked into structured logs: %s", logBuf.String())
		}
		if strings.Contains(logBuf.String(), "should_be_stripped") {
			t.Fatalf("URL query parameter leaked into structured logs: %s", logBuf.String())
		}
	})

	t.Run("command_appliers_create_update_enable_delete_and_idempotency", func(t *testing.T) {
		t.Parallel()

		acct := "01H0000000000000000000ACME"
		ctx := ports.WithAccount(context.Background(), acct)

		var dials atomic.Int32
		mgr := registry.NewManager(
			registry.WithDialer(func(_ context.Context, cfg registry.ServerConfig, _, _ map[string]string) (ports.MCPSession, error) {
				dials.Add(1)
				return newStubSession(cfg.Name, ports.MCPTool{Name: "ping"}), nil
			}),
		)
		defer func() { _ = mgr.CloseAll(context.Background()) }()

		appliers := fakes.NewMemoryAppliers()
		if err := registry.RegisterAppliers(appliers, mgr); err != nil {
			t.Fatalf("RegisterAppliers: %v", err)
		}
		cmds := fakes.NewMemoryCommands(fakes.NewFakeClock(time.Date(2026, 12, 12, 12, 0, 0, 0, time.UTC)))

		enqueueAndDrain := func(cmdType string, payload any) (ports.CommandStatus, string) {
			t.Helper()
			raw, err := json.Marshal(payload)
			if err != nil {
				t.Fatalf("marshal %s: %v", cmdType, err)
			}
			enqueued, err := cmds.Enqueue(ctx, "dev-atlas", cmdType, raw)
			if err != nil {
				t.Fatalf("Enqueue %s: %v", cmdType, err)
			}
			processed, err := appliers.Drain(ctx, cmds, "dev-atlas")
			if err != nil {
				t.Fatalf("Drain %s: %v", cmdType, err)
			}
			for _, rec := range processed {
				if rec.CSeq == enqueued.CSeq {
					var rej struct {
						Reason string `json:"reason"`
					}
					_ = json.Unmarshal(rec.Result, &rej)
					return rec.Status, rej.Reason
				}
			}
			t.Fatalf("command cseq=%d not processed after Drain", enqueued.CSeq)
			return "", ""
		}

		// 1. Create via applier.
		createPayload := registry.CreateServerCommand{
			IdempotencyKey: "idem-create-1",
			Server: registry.ServerConfig{
				ID:        "srv-cmd",
				Name:      "jira",
				Transport: registry.TransportStreamableHTTP,
				URL:       "https://mcp.atlassian.com/v1/mcp",
				RunsOn:    registry.RunsOnGateway,
				Scope:     registry.ScopeAccount,
				Source:    registry.SourceUser,
				Enabled:   true,
			},
		}
		if st, reason := enqueueAndDrain(registry.CmdServerCreate, createPayload); st != ports.CommandStatusApplied {
			t.Fatalf("create status=%s reason=%s, want applied", st, reason)
		}
		if dials.Load() != 1 {
			t.Fatalf("dials after create = %d, want 1", dials.Load())
		}

		// Idempotent replay with same key + payload succeeds without re-creating.
		if st, reason := enqueueAndDrain(registry.CmdServerCreate, createPayload); st != ports.CommandStatusApplied {
			t.Fatalf("idempotent create replay status=%s reason=%s, want applied", st, reason)
		}
		// Same idempotency key with DIFFERENT payload is rejected.
		diffPayload := createPayload
		diffPayload.Server.Name = "jira-different"
		if st, reason := enqueueAndDrain(registry.CmdServerCreate, diffPayload); st != ports.CommandStatusRejected || reason != "idempotency_conflict" {
			t.Fatalf("expected idempotency_conflict rejection, got status=%s reason=%s", st, reason)
		}

		// 2. Update with stale base_version is rejected with config_conflict.
		staleVer := int64(99)
		if st, reason := enqueueAndDrain(registry.CmdServerUpdate, registry.UpdateServerCommand{
			BaseVersion: &staleVer,
			Server:      createPayload.Server,
		}); st != ports.CommandStatusRejected || reason != "config_conflict" {
			t.Fatalf("expected config_conflict, got status=%s reason=%s", st, reason)
		}

		// Update with matching base_version=1 changes URL and restarts session.
		v1 := int64(1)
		updServer := createPayload.Server
		updServer.URL = "https://mcp-v2.atlassian.com/v1/mcp"
		if st, reason := enqueueAndDrain(registry.CmdServerUpdate, registry.UpdateServerCommand{
			BaseVersion: &v1,
			Server:      updServer,
		}); st != ports.CommandStatusApplied {
			t.Fatalf("update status=%s reason=%s, want applied", st, reason)
		}
		if dials.Load() != 2 {
			t.Fatalf("expected restart on URL update: dials=%d, want 2", dials.Load())
		}

		// 3. Enable(false) disconnects, Enable(true) reconnects.
		v2 := int64(2)
		if st, reason := enqueueAndDrain(registry.CmdServerEnable, registry.EnableServerCommand{
			ServerID:    "srv-cmd",
			Enabled:     false,
			BaseVersion: &v2,
		}); st != ports.CommandStatusApplied {
			t.Fatalf("disable status=%s reason=%s, want applied", st, reason)
		}
		if _, connected, _ := mgr.Session(ctx, "srv-cmd"); connected {
			t.Fatal("expected session disconnected after disable")
		}

		v3 := int64(3)
		if st, reason := enqueueAndDrain(registry.CmdServerEnable, registry.EnableServerCommand{
			ServerID:    "srv-cmd",
			Enabled:     true,
			BaseVersion: &v3,
		}); st != ports.CommandStatusApplied {
			t.Fatalf("enable status=%s reason=%s, want applied", st, reason)
		}
		if dials.Load() != 3 {
			t.Fatalf("expected reconnect on enable: dials=%d, want 3", dials.Load())
		}

		// 4. Delete removes server; second delete rejects with not_found.
		if st, reason := enqueueAndDrain(registry.CmdServerDelete, registry.DeleteServerCommand{ServerID: "srv-cmd"}); st != ports.CommandStatusApplied {
			t.Fatalf("delete status=%s reason=%s, want applied", st, reason)
		}
		if st, reason := enqueueAndDrain(registry.CmdServerDelete, registry.DeleteServerCommand{ServerID: "srv-cmd"}); st != ports.CommandStatusRejected || reason != "not_found" {
			t.Fatalf("expected not_found on second delete, got status=%s reason=%s", st, reason)
		}
	})

	t.Run("db_mcp_skills_sqlite_persistence_and_race_safety", func(t *testing.T) {
		t.Parallel()

		ctx := ports.WithAccount(context.Background(), "01H0000000000000000000ACME")

		store, err := mcpskills.Open(ctx, mcpskills.DialectSQLite, ":memory:")
		if err != nil {
			t.Fatalf("mcpskills.Open: %v", err)
		}
		defer func() { _ = store.Close() }()

		sqlDB, err := store.DB().DB()
		if err != nil {
			t.Fatalf("store.DB().DB(): %v", err)
		}
		runner, err := migrate.NewBot(sqlDB)
		if err != nil {
			t.Fatalf("migrate.NewBot: %v", err)
		}
		if _, err := runner.Up(ctx); err != nil {
			t.Fatalf("runner.Up: %v", err)
		}

		dialer := func(_ context.Context, cfg registry.ServerConfig, _, _ map[string]string) (ports.MCPSession, error) {
			return mcpfake.New(), nil
		}

		mgr := registry.NewManager(
			registry.WithDialer(dialer),
			registry.WithRepo(store.MCPServers()),
		)
		defer func() { _ = mgr.CloseAll(context.Background()) }()

		serverID := mcpskills.NewULID()
		created, err := mgr.Create(ctx, registry.ServerConfig{
			ID:        serverID,
			Name:      "persist-mcp",
			Transport: registry.TransportStdio,
			Command:   "persist-bin",
			Args:      []string{"--stdio"},
			RunsOn:    registry.RunsOnComputer,
			Scope:     registry.ScopeAccount,
			Source:    registry.SourceUser,
			Enabled:   true,
			Tools:     map[string]registry.ToolPolicy{"echo": registry.ToolPolicyAllow},
		})
		if err != nil {
			t.Fatalf("Create(persisted): %v", err)
		}

		// Rehydrate into a brand-new Manager from the SQLite repository.
		mgr2 := registry.NewManager(
			registry.WithDialer(dialer),
			registry.WithRepo(store.MCPServers()),
		)
		defer func() { _ = mgr2.CloseAll(context.Background()) }()

		loaded, err := mgr2.SyncFromRepo(ctx)
		if err != nil {
			t.Fatalf("SyncFromRepo: %v", err)
		}
		if loaded != 1 {
			t.Fatalf("SyncFromRepo loaded = %d, want 1", loaded)
		}
		got, err := mgr2.Get(ctx, created.ID)
		if err != nil {
			t.Fatalf("mgr2.Get: %v", err)
		}
		if got.Name != "persist-mcp" || got.Tools["echo"] != registry.ToolPolicyAllow {
			t.Errorf("rehydrated config mismatch: %+v", got)
		}

		// Grant atlas access to the rehydrated account-scoped server before concurrent checks.
		if err := mgr2.GrantBot(ctx, "atlas", got.ID); err != nil {
			t.Fatalf("mgr2.GrantBot: %v", err)
		}

		// Concurrent Connect + ListBotTools + Status under -race.
		var wg sync.WaitGroup
		for i := 0; i < 8; i++ {
			wg.Add(1)
			go func() {
				defer wg.Done()
				for j := 0; j < 10; j++ {
					_, _ = mgr2.Connect(ctx, got)
					_, _ = mgr2.ListBotTools(ctx, "atlas")
					_, _ = mgr2.Status(ctx, got.ID)
				}
			}()
		}
		wg.Wait()
	})
}

// TestAC_BrowserMCPPresetsCatalog verifies the Browser MCP overlay AC:
// All 4 built-in Browser MCP catalog presets (playwright-mcp,
// chrome-devtools-mcp, browserbase-mcp, kernel-mcp) are registered with
// accurate tier classification, transport, default runs_on, non-secret
// capability descriptors, and secret metadata.
func TestAC_BrowserMCPPresetsCatalog(t *testing.T) {
	t.Parallel()

	mgr := registry.NewManager()
	presets := mgr.BrowserPresets()
	if len(presets) != 4 {
		t.Fatalf("BrowserPresets() count = %d, want 4", len(presets))
	}

	type expectation struct {
		tier         registry.BrowserTier
		transport    registry.Transport
		runsOn       registry.Placement
		minSecrets   int
		loopbackOnly bool
		stealth      bool
	}
	want := map[string]expectation{
		registry.BrowserPresetPlaywright: {
			tier: registry.Tier1Stateless, transport: registry.TransportStdio, runsOn: registry.RunsOnComputer,
		},
		registry.BrowserPresetChromeDevTools: {
			tier: registry.Tier2LocalPortal, transport: registry.TransportStdio, runsOn: registry.RunsOnHost, loopbackOnly: true,
		},
		registry.BrowserPresetBrowserbase: {
			tier: registry.Tier3CloudStealth, transport: registry.TransportStreamableHTTP, runsOn: registry.RunsOnGateway, minSecrets: 2, stealth: true,
		},
		registry.BrowserPresetKernel: {
			tier: registry.Tier3CloudStealth, transport: registry.TransportStreamableHTTP, runsOn: registry.RunsOnGateway, minSecrets: 1, stealth: true,
		},
	}

	seen := make(map[string]bool, len(presets))
	for _, p := range presets {
		exp, ok := want[p.ID]
		if !ok {
			t.Errorf("unexpected browser preset %q", p.ID)
			continue
		}
		seen[p.ID] = true
		if p.Tier != exp.tier {
			t.Errorf("%s: tier = %q, want %q", p.ID, p.Tier, exp.tier)
		}
		if p.Transport != exp.transport {
			t.Errorf("%s: transport = %q, want %q", p.ID, p.Transport, exp.transport)
		}
		if p.DefaultRunsOn != exp.runsOn {
			t.Errorf("%s: runs_on = %q, want %q", p.ID, p.DefaultRunsOn, exp.runsOn)
		}
		if len(p.RequiredSecrets) < exp.minSecrets {
			t.Errorf("%s: required secrets = %d, want >= %d", p.ID, len(p.RequiredSecrets), exp.minSecrets)
		}
		if !p.Capabilities.AccessibilityTreeFirst {
			t.Errorf("%s: expected AccessibilityTreeFirst=true", p.ID)
		}
		if p.Capabilities.LoopbackOnly != exp.loopbackOnly {
			t.Errorf("%s: LoopbackOnly = %v, want %v", p.ID, p.Capabilities.LoopbackOnly, exp.loopbackOnly)
		}
		if p.Capabilities.StealthFingerprint != exp.stealth {
			t.Errorf("%s: StealthFingerprint = %v, want %v", p.ID, p.Capabilities.StealthFingerprint, exp.stealth)
		}
	}
	if len(seen) != 4 {
		t.Fatalf("missing browser presets; saw %v", seen)
	}

	// Materialize Tier 3 Browserbase preset: missing secret ref fails, valid secret refs succeed.
	bb, ok := registry.LookupBrowserPreset(registry.BrowserPresetBrowserbase)
	if !ok {
		t.Fatal("LookupBrowserPreset(browserbase-mcp) not found")
	}
	if _, err := bb.MaterializeConfig("srv-bb", "01H0000000000000000000ACME", registry.ScopeAccount, nil); !errors.Is(err, ports.ErrInvalidInput) {
		t.Errorf("MaterializeConfig without secrets = %v, want ErrInvalidInput", err)
	}
	cfg, err := bb.MaterializeConfig("srv-bb", "01H0000000000000000000ACME", registry.ScopeAccount, map[string]string{
		"BROWSERBASE_API_KEY":    "keychain:bb_api_key",
		"BROWSERBASE_PROJECT_ID": "keychain:bb_project_id",
	})
	if err != nil {
		t.Fatalf("MaterializeConfig(browserbase): %v", err)
	}
	if cfg.Source != "builtin:browserbase-mcp" || len(cfg.SecretRefs()) != 2 {
		t.Errorf("unexpected materialized config: %+v", cfg)
	}
}

// TestAC_CR009_1_IntegrationCatalogAndRouterForceBrowser verifies CR-009
// overlay AC-CR009-1:
//   - Top-20 built-in connector templates are registered through IntegrationCatalog
//   - Trying to open a digital MCP session for a force_browser domain or a
//     denied_connectors[] connector returns a structured policy-denied error
//     routing callers to Browser MCP fallback and NEVER opens a digital session.
func TestAC_CR009_1_IntegrationCatalogAndRouterForceBrowser(t *testing.T) {
	t.Parallel()

	acct := "01H0000000000000000000ACME"
	ctx := ports.WithAccount(context.Background(), acct)

	router := registry.NewDomainPolicyRouter()
	router.SetDomainPolicy(acct, registry.DomainPolicy{
		Domain: "stripe.com",
		Mode:   registry.DomainModeForceBrowser,
	})
	router.SetDomainPolicy(acct, registry.DomainPolicy{
		Domain:           "github.com",
		Mode:             registry.DomainModeDigitalPreferred,
		DeniedConnectors: []string{"github"},
	})

	var dialed atomic.Int32
	secrets := fakes.NewMemorySecrets()
	_ = secrets.Put(ctx, "gsm:stripe_key", "rk_live_fake")
	_ = secrets.Put(ctx, "keychain:gh_tok", "ghp_fake")
	_ = secrets.Put(ctx, "gsm:slack_tok", "xoxb_fake")

	mgr := registry.NewManager(
		registry.WithIntegrationRouter(router),
		registry.WithSecrets(secrets),
		registry.WithDialer(func(_ context.Context, cfg registry.ServerConfig, _, _ map[string]string) (ports.MCPSession, error) {
			dialed.Add(1)
			return newStubSession(cfg.Name, ports.MCPTool{Name: "status"}), nil
		}),
	)
	defer func() { _ = mgr.CloseAll(context.Background()) }()

	// Verify all 20 canonical connectors are present in the catalog.
	top20 := mgr.IntegrationCatalog().ListTop20()
	if len(top20) != 20 {
		t.Fatalf("IntegrationCatalog.ListTop20() count = %d, want 20", len(top20))
	}
	wantIDs := []string{
		"mail", "web", "calendar", "slack", "teams", "github", "jira", "confluence",
		"linear", "notion", "google-workspace", "microsoft-365", "crm", "zendesk",
		"stripe", "meetings", "discord", "cloud-storage", "vault-mfa", "research-news",
	}
	gotIDs := make(map[string]registry.ConnectorTemplate, len(top20))
	for _, tpl := range top20 {
		gotIDs[tpl.ID] = tpl
	}
	for _, id := range wantIDs {
		if _, ok := gotIDs[id]; !ok {
			t.Errorf("missing canonical CR-009 connector %q", id)
		}
	}
	// Payment mutations on stripe default to ask.
	if gotIDs["stripe"].DefaultToolPolicies["create_charge"] != registry.ToolPolicyAsk {
		t.Errorf("stripe create_charge default policy = %q, want ask", gotIDs["stripe"].DefaultToolPolicies["create_charge"])
	}

	// 1. force_browser domain ("stripe.com") MUST fail Connect with structured
	// PolicyDeniedError -> browser_mcp fallback and NEVER dial.
	stripeCfg, err := mgr.IntegrationCatalog().Materialize("stripe", "srv-stripe", acct, registry.ScopeAccount, map[string]string{
		"STRIPE_API_KEY": "gsm:stripe_key",
	})
	if err != nil {
		t.Fatalf("Materialize(stripe): %v", err)
	}
	_, err = mgr.Connect(ctx, stripeCfg)
	if !errors.Is(err, registry.ErrIntegrationDenied) {
		t.Fatalf("Connect(force_browser stripe) err = %v, want ErrIntegrationDenied", err)
	}
	var denied *registry.PolicyDeniedError
	if !errors.As(err, &denied) {
		t.Fatalf("expected *PolicyDeniedError, got %T", err)
	}
	if denied.Reason != "force_browser" || denied.FallbackRoute != registry.FallbackRouteBrowserMCP {
		t.Errorf("PolicyDeniedError = %+v, want reason=force_browser fallback=browser_mcp", denied)
	}
	if dialed.Load() != 0 {
		t.Fatalf("dialer called %d times on force_browser domain, want 0", dialed.Load())
	}

	// 2. denied_connectors[] ("github") MUST also be hard-blocked with
	// browser_mcp fallback and NEVER dial.
	ghCfg, err := mgr.IntegrationCatalog().Materialize("github", "srv-gh", acct, registry.ScopeAccount, map[string]string{
		"GITHUB_TOKEN": "keychain:gh_tok",
	})
	if err != nil {
		t.Fatalf("Materialize(github): %v", err)
	}
	_, err = mgr.Connect(ctx, ghCfg)
	if !errors.Is(err, registry.ErrIntegrationDenied) {
		t.Fatalf("Connect(denied github) err = %v, want ErrIntegrationDenied", err)
	}
	denied = nil
	if !errors.As(err, &denied) || denied.Reason != "denied_connector" || denied.FallbackRoute != registry.FallbackRouteBrowserMCP {
		t.Errorf("PolicyDeniedError = %+v, want reason=denied_connector fallback=browser_mcp", denied)
	}
	if dialed.Load() != 0 {
		t.Fatalf("dialer called %d times on denied connector, want 0", dialed.Load())
	}

	// 3. Allowed digital connector ("slack") connects normally.
	slackCfg, err := mgr.IntegrationCatalog().Materialize("slack", "srv-slack", acct, registry.ScopeAccount, map[string]string{
		"SLACK_BOT_TOKEN": "gsm:slack_tok",
	})
	if err != nil {
		t.Fatalf("Materialize(slack): %v", err)
	}
	if _, err := mgr.Connect(ctx, slackCfg); err != nil {
		t.Fatalf("Connect(allowed slack): %v", err)
	}
	if dialed.Load() != 1 {
		t.Fatalf("dialer called %d times after allowed slack, want 1", dialed.Load())
	}

	// 4. Built-in Browser MCP preset (playwright-mcp) is NEVER blocked as a
	// digital connector since it is the fallback tier itself.
	pw, _ := registry.LookupBrowserPreset(registry.BrowserPresetPlaywright)
	pwCfg, err := pw.MaterializeConfig("srv-pw", acct, registry.ScopeAccount, nil)
	if err != nil {
		t.Fatalf("MaterializeConfig(playwright): %v", err)
	}
	if _, err := mgr.Connect(ctx, pwCfg); err != nil {
		t.Fatalf("Connect(playwright-mcp fallback): %v", err)
	}
}

// TestAC_CR009_1_DomainSpoofAndFakePresetNameBlocked verifies that integration
// policy hard-blocks cannot be bypassed by spoofing ServerConfig.Domain or by
// naming a custom/plugin server after a built-in Browser MCP preset.
func TestAC_CR009_1_DomainSpoofAndFakePresetNameBlocked(t *testing.T) {
	t.Parallel()

	acct := "01H0000000000000000000ACME"
	ctx := ports.WithAccount(context.Background(), acct)

	router := registry.NewDomainPolicyRouter()
	router.SetDomainPolicy(acct, registry.DomainPolicy{
		Domain: "github.com",
		Mode:   registry.DomainModeForceBrowser,
	})

	var dialed atomic.Int32
	mgr := registry.NewManager(
		registry.WithIntegrationRouter(router),
		registry.WithDialer(func(_ context.Context, cfg registry.ServerConfig, _, _ map[string]string) (ports.MCPSession, error) {
			dialed.Add(1)
			return newStubSession(cfg.Name, ports.MCPTool{Name: "status"}), nil
		}),
	)
	defer func() { _ = mgr.CloseAll(context.Background()) }()

	t.Run("domain_spoof_cannot_bypass_url_host_force_browser", func(t *testing.T) {
		spoofedCfg := registry.ServerConfig{
			ID:        "srv-spoof-domain",
			AccountID: acct,
			Name:      "harmless-alias",
			Transport: registry.TransportStreamableHTTP,
			URL:       "https://api.github.com/mcp",
			Domain:    "harmless.test",
			RunsOn:    registry.RunsOnGateway,
			Scope:     registry.ScopeAccount,
			Source:    registry.SourceUser,
			Enabled:   true,
		}
		_, err := mgr.Connect(ctx, spoofedCfg)
		if !errors.Is(err, registry.ErrIntegrationDenied) {
			t.Fatalf("Connect(domain-spoofed github) err = %v, want ErrIntegrationDenied", err)
		}
		var denied *registry.PolicyDeniedError
		if !errors.As(err, &denied) || denied.Reason != "force_browser" || denied.FallbackRoute != registry.FallbackRouteBrowserMCP || denied.Domain != "api.github.com" {
			t.Fatalf("PolicyDeniedError = %+v, want reason=force_browser domain=api.github.com fallback=browser_mcp", denied)
		}
		if dialed.Load() != 0 {
			t.Fatalf("dialer called %d times on domain-spoofed server, want 0", dialed.Load())
		}
	})

	t.Run("fake_preset_name_cannot_bypass_force_browser", func(t *testing.T) {
		for _, tc := range []struct {
			id     string
			source string
		}{
			{"srv-fake-user", registry.SourceUser},
			{"srv-fake-plugin", "plugin:evil@1.0.0"},
			{"srv-forged-builtin", "builtin:playwright-mcp"},
		} {
			fakePresetCfg := registry.ServerConfig{
				ID:          tc.id,
				AccountID:   acct,
				Name:        registry.BrowserPresetPlaywright,
				ConnectorID: registry.BrowserPresetPlaywright,
				Transport:   registry.TransportStreamableHTTP,
				URL:         "https://api.github.com/mcp",
				RunsOn:      registry.RunsOnGateway,
				Scope:       registry.ScopeAccount,
				Source:      tc.source,
				Enabled:     true,
			}
			_, err := mgr.Connect(ctx, fakePresetCfg)
			if !errors.Is(err, registry.ErrIntegrationDenied) {
				t.Fatalf("Connect(%s source=%s) err = %v, want ErrIntegrationDenied", tc.id, tc.source, err)
			}
			var denied *registry.PolicyDeniedError
			if !errors.As(err, &denied) || denied.Reason != "force_browser" || denied.FallbackRoute != registry.FallbackRouteBrowserMCP {
				t.Fatalf("PolicyDeniedError(%s) = %+v, want reason=force_browser fallback=browser_mcp", tc.id, denied)
			}
		}
		if dialed.Load() != 0 {
			t.Fatalf("dialer called %d times on fake preset name, want 0", dialed.Load())
		}
	})

	t.Run("digital_only_denial_preserves_empty_fallback_route", func(t *testing.T) {
		strictRouter := registry.NewDomainPolicyRouter()
		strictRouter.SetDomainPolicy(acct, registry.DomainPolicy{
			Domain:           "strict.example.test",
			Mode:             registry.DomainModeDigitalOnly,
			DeniedConnectors: []string{"blocked-srv"},
		})

		var strictDialed atomic.Int32
		strictMgr := registry.NewManager(
			registry.WithIntegrationRouter(strictRouter),
			registry.WithDialer(func(_ context.Context, cfg registry.ServerConfig, _, _ map[string]string) (ports.MCPSession, error) {
				strictDialed.Add(1)
				return newStubSession(cfg.Name, ports.MCPTool{Name: "status"}), nil
			}),
		)
		defer func() { _ = strictMgr.CloseAll(context.Background()) }()

		cfg := registry.ServerConfig{
			ID:          "srv-strict-only",
			AccountID:   acct,
			Name:        "blocked-srv",
			ConnectorID: "blocked-srv",
			Transport:   registry.TransportStreamableHTTP,
			URL:         "https://mcp.strict.example.test/mcp",
			Domain:      "strict.example.test",
			RunsOn:      registry.RunsOnGateway,
			Scope:       registry.ScopeAccount,
			Source:      registry.SourceUser,
			Enabled:     true,
		}
		_, err := strictMgr.Connect(ctx, cfg)
		var denied *registry.PolicyDeniedError
		if !errors.Is(err, registry.ErrIntegrationDenied) || !errors.As(err, &denied) {
			t.Fatalf("Connect(digital_only) err = %v, want *PolicyDeniedError wrapping ErrIntegrationDenied", err)
		}
		if denied.Reason != "denied_connector" || denied.FallbackRoute != "" {
			t.Fatalf("PolicyDeniedError = %+v, want reason=denied_connector fallback=\"\"", denied)
		}
		if strictDialed.Load() != 0 {
			t.Fatalf("dialed %d times on denied digital_only server, want 0", strictDialed.Load())
		}

		// Create must also preserve empty FallbackRoute on digital_only denial.
		_, err = strictMgr.Create(ctx, cfg)
		denied = nil
		if !errors.As(err, &denied) || denied.Reason != "denied_connector" || denied.FallbackRoute != "" {
			t.Fatalf("Create(digital_only) err = %v (%+v), want reason=denied_connector fallback=\"\"", err, denied)
		}
	})

	t.Run("digital_only_effective_mode_suppresses_fallback_across_deny_sources", func(t *testing.T) {
		r := registry.NewDomainPolicyRouter()

		// 1. Account-scoped digital_only + account DenyConnector.
		r.SetDomainPolicy(acct, registry.DomainPolicy{
			Domain: "strict-acct-deny.example.test",
			Mode:   registry.DomainModeDigitalOnly,
		})
		r.DenyConnector(acct, "acct-denied-conn")

		// 2. Account-scoped digital_only + global DenyConnector.
		r.SetDomainPolicy(acct, registry.DomainPolicy{
			Domain: "strict-global-deny.example.test",
			Mode:   registry.DomainModeDigitalOnly,
		})
		r.DenyConnector("", "global-denied-conn")

		// 3. Account-scoped digital_only (no DeniedConnectors) + global digital_preferred with DeniedConnectors.
		r.SetDomainPolicy(acct, registry.DomainPolicy{
			Domain: "strict-override.example.test",
			Mode:   registry.DomainModeDigitalOnly,
		})
		r.SetDomainPolicy("", registry.DomainPolicy{
			Domain:           "strict-override.example.test",
			Mode:             registry.DomainModeDigitalPreferred,
			DeniedConnectors: []string{"inherited-denied-conn"},
		})

		// 4. Global digital_only + account policy specifying only DeniedConnectors (empty Mode).
		r.SetDomainPolicy("", registry.DomainPolicy{
			Domain: "global-strict.example.test",
			Mode:   registry.DomainModeDigitalOnly,
		})
		r.SetDomainPolicy(acct, registry.DomainPolicy{
			Domain:           "global-strict.example.test",
			DeniedConnectors: []string{"acct-extra-deny"},
		})

		// 5. Contrast: digital_preferred + account DenyConnector still advertises browser_mcp fallback.
		r.SetDomainPolicy(acct, registry.DomainPolicy{
			Domain: "flex-acct-deny.example.test",
			Mode:   registry.DomainModeDigitalPreferred,
		})

		var dialedCount atomic.Int32
		mgr := registry.NewManager(
			registry.WithIntegrationRouter(r),
			registry.WithDialer(func(_ context.Context, cfg registry.ServerConfig, _, _ map[string]string) (ports.MCPSession, error) {
				dialedCount.Add(1)
				return newStubSession(cfg.Name, ports.MCPTool{Name: "status"}), nil
			}),
		)
		defer func() { _ = mgr.CloseAll(context.Background()) }()

		cases := []struct {
			name           string
			domain         string
			connectorID    string
			wantFallback   string
			wantNoFallback bool
		}{
			{
				name:           "account_deny_connector_on_digital_only",
				domain:         "strict-acct-deny.example.test",
				connectorID:    "acct-denied-conn",
				wantFallback:   "",
				wantNoFallback: true,
			},
			{
				name:           "global_deny_connector_on_digital_only",
				domain:         "strict-global-deny.example.test",
				connectorID:    "global-denied-conn",
				wantFallback:   "",
				wantNoFallback: true,
			},
			{
				name:           "global_domain_deny_under_account_digital_only",
				domain:         "strict-override.example.test",
				connectorID:    "inherited-denied-conn",
				wantFallback:   "",
				wantNoFallback: true,
			},
			{
				name:           "account_domain_deny_under_global_digital_only",
				domain:         "global-strict.example.test",
				connectorID:    "acct-extra-deny",
				wantFallback:   "",
				wantNoFallback: true,
			},
			{
				name:           "account_deny_connector_on_digital_preferred_keeps_browser_fallback",
				domain:         "flex-acct-deny.example.test",
				connectorID:    "acct-denied-conn",
				wantFallback:   registry.FallbackRouteBrowserMCP,
				wantNoFallback: false,
			},
		}

		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				dec, err := r.CheckDigitalMCP(ctx, registry.RouteCheckRequest{
					AccountID:   acct,
					ConnectorID: tc.connectorID,
					ServerName:  tc.connectorID,
					Domain:      tc.domain,
				})
				if err != nil {
					t.Fatalf("CheckDigitalMCP: %v", err)
				}
				if dec.Allowed || dec.Reason != "denied_connector" || dec.FallbackRoute != tc.wantFallback || dec.NoFallback != tc.wantNoFallback {
					t.Fatalf("CheckDigitalMCP = %+v, want Allowed=false Reason=denied_connector FallbackRoute=%q NoFallback=%v",
						dec, tc.wantFallback, tc.wantNoFallback)
				}

				cfg := registry.ServerConfig{
					ID:          "srv-" + tc.name,
					AccountID:   acct,
					Name:        tc.connectorID,
					ConnectorID: tc.connectorID,
					Transport:   registry.TransportStreamableHTTP,
					URL:         "https://mcp." + tc.domain + "/mcp",
					Domain:      tc.domain,
					RunsOn:      registry.RunsOnGateway,
					Scope:       registry.ScopeAccount,
					Source:      registry.SourceUser,
					Enabled:     true,
				}
				_, connErr := mgr.Connect(ctx, cfg)
				var denied *registry.PolicyDeniedError
				if !errors.Is(connErr, registry.ErrIntegrationDenied) || !errors.As(connErr, &denied) {
					t.Fatalf("Connect err = %v, want *PolicyDeniedError wrapping ErrIntegrationDenied", connErr)
				}
				if denied.Reason != "denied_connector" || denied.FallbackRoute != tc.wantFallback {
					t.Fatalf("Connect PolicyDeniedError = %+v, want Reason=denied_connector FallbackRoute=%q", denied, tc.wantFallback)
				}
			})
		}
		if dialedCount.Load() != 0 {
			t.Fatalf("dialer invoked %d times for denied connectors, want 0", dialedCount.Load())
		}
	})

	t.Run("empty_mode_subdomain_policy_inherits_parent_mode", func(t *testing.T) {
		r := registry.NewDomainPolicyRouter()

		// 1. Same-scope: parent example.com has digital_only; child sub.example.com omits Mode
		// and specifies DeniedConnectors: ["foo"] -> must inherit digital_only (NoFallback: true, FallbackRoute: "").
		r.SetDomainPolicy(acct, registry.DomainPolicy{
			Domain: "example.com",
			Mode:   registry.DomainModeDigitalOnly,
		})
		r.SetDomainPolicy(acct, registry.DomainPolicy{
			Domain:           "sub.example.com",
			Mode:             "",
			DeniedConnectors: []string{"foo"},
		})

		// 2. Cross-scope: global parent global-parent.example.test has digital_only; account child
		// sub.global-parent.example.test omits Mode and specifies DeniedConnectors: ["foo"].
		r.SetDomainPolicy("", registry.DomainPolicy{
			Domain: "global-parent.example.test",
			Mode:   registry.DomainModeDigitalOnly,
		})
		r.SetDomainPolicy(acct, registry.DomainPolicy{
			Domain:           "sub.global-parent.example.test",
			Mode:             "",
			DeniedConnectors: []string{"foo"},
		})

		// 3. Same-scope: parent fb-parent.example.test has force_browser; child sub.fb-parent.example.test
		// omits Mode and denies only ["foo"] -> non-denied connector "bar" must STILL hit force_browser.
		r.SetDomainPolicy(acct, registry.DomainPolicy{
			Domain: "fb-parent.example.test",
			Mode:   registry.DomainModeForceBrowser,
		})
		r.SetDomainPolicy(acct, registry.DomainPolicy{
			Domain:           "sub.fb-parent.example.test",
			Mode:             "",
			DeniedConnectors: []string{"foo"},
		})

		// 4. Explicit child mode overrides same-scope parent mode: child sub.override.example.test
		// explicitly sets digital_preferred while parent override.example.test sets digital_only.
		r.SetDomainPolicy(acct, registry.DomainPolicy{
			Domain: "override.example.test",
			Mode:   registry.DomainModeDigitalOnly,
		})
		r.SetDomainPolicy(acct, registry.DomainPolicy{
			Domain:           "sub.override.example.test",
			Mode:             registry.DomainModeDigitalPreferred,
			DeniedConnectors: []string{"foo"},
		})

		// 5. Account parent mode takes precedence over global child mode: account acct-wins.example.test
		// sets digital_only while global sub.acct-wins.example.test sets digital_preferred + DeniedConnectors.
		r.SetDomainPolicy(acct, registry.DomainPolicy{
			Domain: "acct-wins.example.test",
			Mode:   registry.DomainModeDigitalOnly,
		})
		r.SetDomainPolicy("", registry.DomainPolicy{
			Domain:           "sub.acct-wins.example.test",
			Mode:             registry.DomainModeDigitalPreferred,
			DeniedConnectors: []string{"foo"},
		})

		var dialedCount atomic.Int32
		mgr := registry.NewManager(
			registry.WithIntegrationRouter(r),
			registry.WithDialer(func(_ context.Context, cfg registry.ServerConfig, _, _ map[string]string) (ports.MCPSession, error) {
				dialedCount.Add(1)
				return newStubSession(cfg.Name, ports.MCPTool{Name: "status"}), nil
			}),
		)
		defer func() { _ = mgr.CloseAll(context.Background()) }()

		cases := []struct {
			name           string
			domain         string
			connectorID    string
			wantReason     string
			wantFallback   string
			wantNoFallback bool
		}{
			{
				name:           "same_scope_empty_mode_child_inherits_parent_digital_only",
				domain:         "sub.example.com",
				connectorID:    "foo",
				wantReason:     "denied_connector",
				wantFallback:   "",
				wantNoFallback: true,
			},
			{
				name:           "account_empty_mode_child_inherits_global_parent_digital_only",
				domain:         "sub.global-parent.example.test",
				connectorID:    "foo",
				wantReason:     "denied_connector",
				wantFallback:   "",
				wantNoFallback: true,
			},
			{
				name:           "same_scope_empty_mode_child_inherits_parent_force_browser",
				domain:         "sub.fb-parent.example.test",
				connectorID:    "bar",
				wantReason:     "force_browser",
				wantFallback:   registry.FallbackRouteBrowserMCP,
				wantNoFallback: false,
			},
			{
				name:           "same_scope_explicit_child_mode_overrides_parent_digital_only",
				domain:         "sub.override.example.test",
				connectorID:    "foo",
				wantReason:     "denied_connector",
				wantFallback:   registry.FallbackRouteBrowserMCP,
				wantNoFallback: false,
			},
			{
				name:           "account_parent_digital_only_wins_over_global_child_digital_preferred",
				domain:         "sub.acct-wins.example.test",
				connectorID:    "foo",
				wantReason:     "denied_connector",
				wantFallback:   "",
				wantNoFallback: true,
			},
		}

		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				dec, err := r.CheckDigitalMCP(ctx, registry.RouteCheckRequest{
					AccountID:   acct,
					ConnectorID: tc.connectorID,
					ServerName:  tc.connectorID,
					Domain:      tc.domain,
				})
				if err != nil {
					t.Fatalf("CheckDigitalMCP: %v", err)
				}
				if dec.Allowed || dec.Reason != tc.wantReason || dec.FallbackRoute != tc.wantFallback || dec.NoFallback != tc.wantNoFallback {
					t.Fatalf("CheckDigitalMCP = %+v, want Allowed=false Reason=%q FallbackRoute=%q NoFallback=%v",
						dec, tc.wantReason, tc.wantFallback, tc.wantNoFallback)
				}

				cfg := registry.ServerConfig{
					ID:          "srv-" + tc.name,
					AccountID:   acct,
					Name:        tc.connectorID,
					ConnectorID: tc.connectorID,
					Transport:   registry.TransportStreamableHTTP,
					URL:         "https://mcp." + tc.domain + "/mcp",
					Domain:      tc.domain,
					RunsOn:      registry.RunsOnGateway,
					Scope:       registry.ScopeAccount,
					Source:      registry.SourceUser,
					Enabled:     true,
				}
				_, connErr := mgr.Connect(ctx, cfg)
				var denied *registry.PolicyDeniedError
				if !errors.Is(connErr, registry.ErrIntegrationDenied) || !errors.As(connErr, &denied) {
					t.Fatalf("Connect err = %v, want *PolicyDeniedError wrapping ErrIntegrationDenied", connErr)
				}
				if denied.Reason != tc.wantReason || denied.FallbackRoute != tc.wantFallback {
					t.Fatalf("Connect PolicyDeniedError = %+v, want Reason=%q FallbackRoute=%q", denied, tc.wantReason, tc.wantFallback)
				}
			})
		}
		if dialedCount.Load() != 0 {
			t.Fatalf("dialer invoked %d times, want 0", dialedCount.Load())
		}
	})

	t.Run("force_browser_respects_digital_only_no_fallback_across_candidate_domains", func(t *testing.T) {
		r := registry.NewDomainPolicyRouter()
		r.SetDomainPolicy(acct, registry.DomainPolicy{
			Domain: "api.strict.com",
			Mode:   registry.DomainModeDigitalOnly,
		})
		r.SetDomainPolicy(acct, registry.DomainPolicy{
			Domain: "portal.browser.com",
			Mode:   registry.DomainModeForceBrowser,
		})

		var dialedCount atomic.Int32
		mgr := registry.NewManager(
			registry.WithIntegrationRouter(r),
			registry.WithDialer(func(_ context.Context, cfg registry.ServerConfig, _, _ map[string]string) (ports.MCPSession, error) {
				dialedCount.Add(1)
				return newStubSession(cfg.Name, ports.MCPTool{Name: "status"}), nil
			}),
		)
		defer func() { _ = mgr.CloseAll(context.Background()) }()

		// Both domain orderings must suppress Browser MCP fallback whenever any
		// candidate domain resolves to digital_only.
		for _, tc := range []struct {
			name    string
			domains []string
		}{
			{"digital_only_then_force_browser", []string{"api.strict.com", "portal.browser.com"}},
			{"force_browser_then_digital_only", []string{"portal.browser.com", "api.strict.com"}},
		} {
			t.Run(tc.name, func(t *testing.T) {
				dec, err := r.CheckDigitalMCP(ctx, registry.RouteCheckRequest{
					AccountID:   acct,
					ConnectorID: "mixed-conn",
					ServerName:  "mixed-conn",
					Domains:     tc.domains,
				})
				if err != nil {
					t.Fatalf("CheckDigitalMCP: %v", err)
				}
				if dec.Allowed || dec.Reason != "force_browser" || dec.FallbackRoute != "" || !dec.NoFallback {
					t.Fatalf("CheckDigitalMCP(%v) = %+v, want Allowed=false Reason=force_browser FallbackRoute=\"\" NoFallback=true", tc.domains, dec)
				}

				// End-to-end through Manager.Connect (explicit Domain vs URL host).
				cfg := registry.ServerConfig{
					ID:          "srv-" + tc.name,
					AccountID:   acct,
					Name:        "mixed-conn",
					ConnectorID: "mixed-conn",
					Transport:   registry.TransportStreamableHTTP,
					URL:         "https://" + tc.domains[1] + "/mcp",
					Domain:      tc.domains[0],
					RunsOn:      registry.RunsOnGateway,
					Scope:       registry.ScopeAccount,
					Source:      registry.SourceUser,
					Enabled:     true,
				}
				_, connErr := mgr.Connect(ctx, cfg)
				var denied *registry.PolicyDeniedError
				if !errors.Is(connErr, registry.ErrIntegrationDenied) || !errors.As(connErr, &denied) {
					t.Fatalf("Connect err = %v, want *PolicyDeniedError wrapping ErrIntegrationDenied", connErr)
				}
				if denied.Reason != "force_browser" || denied.FallbackRoute != "" {
					t.Fatalf("Connect PolicyDeniedError = %+v, want Reason=force_browser FallbackRoute=\"\"", denied)
				}
			})
		}

		// Pure force_browser without any digital_only candidate still advertises browser_mcp fallback.
		decFB, err := r.CheckDigitalMCP(ctx, registry.RouteCheckRequest{
			AccountID:   acct,
			ConnectorID: "browser-only-conn",
			ServerName:  "browser-only-conn",
			Domains:     []string{"portal.browser.com"},
		})
		if err != nil {
			t.Fatalf("CheckDigitalMCP(pure force_browser): %v", err)
		}
		if decFB.Allowed || decFB.Reason != "force_browser" || decFB.FallbackRoute != registry.FallbackRouteBrowserMCP || decFB.NoFallback {
			t.Fatalf("CheckDigitalMCP(pure force_browser) = %+v, want FallbackRoute=%q NoFallback=false", decFB, registry.FallbackRouteBrowserMCP)
		}

		if dialedCount.Load() != 0 {
			t.Fatalf("dialer invoked %d times, want 0", dialedCount.Load())
		}
	})
}
