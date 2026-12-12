package registry

import (
	"bytes"
	"context"
	"errors"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/hugo-ai/hugo/internal/telemetry"
	"github.com/hugo-ai/hugo/pkg/ports"
	"github.com/hugo-ai/hugo/pkg/ports/core/fakes"
	"github.com/hugo-ai/hugo/pkg/ports/engine"
	fakeengine "github.com/hugo-ai/hugo/pkg/ports/engine/fake"
)

type countingDriver struct {
	ports.Driver
	mu          sync.Mutex
	modelsCalls atomic.Int32
	models      []ports.ModelInfo
	modelsErr   error
	desc        ports.EngineDescriptor
}

func newCountingDriver(id string, models []ports.ModelInfo, authFields ...ports.EngineAuthField) *countingDriver {
	base := fakeengine.New(fakeengine.WithCatalog(&fakeengine.Catalog{Models: models}))
	desc := base.Describe()
	desc.ID = id
	desc.DisplayName = "Test " + id
	desc.AuthFields = authFields
	return &countingDriver{
		Driver: base,
		models: append([]ports.ModelInfo(nil), models...),
		desc:   desc,
	}
}

func (c *countingDriver) Describe() ports.EngineDescriptor {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.desc
}

func (c *countingDriver) Models(ctx context.Context) ([]ports.ModelInfo, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	c.modelsCalls.Add(1)
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.modelsErr != nil {
		return nil, c.modelsErr
	}
	out := make([]ports.ModelInfo, len(c.models))
	copy(out, c.models)
	return out, nil
}

func (c *countingDriver) SetModels(models []ports.ModelInfo) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.models = append([]ports.ModelInfo(nil), models...)
}

func TestAC1_ValidateRolesRejectsTextOnlyComputerModel(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	drv := fakeengine.New(fakeengine.WithCatalog(&fakeengine.Catalog{
		Models: []ports.ModelInfo{
			{ID: "smart-multimodal", Vision: true, ToolCalls: true, ContextWindow: 200000},
			{ID: "text-only-fast", Vision: false, ToolCalls: true, ContextWindow: 128000},
			{ID: "vision-no-tools", Vision: true, ToolCalls: false, ContextWindow: 64000},
			{ID: "cheap-classifier", Vision: false, ToolCalls: false, ContextWindow: 32000},
		},
	}))

	reg := New()
	if err := reg.RegisterDriver("fake", drv); err != nil {
		t.Fatalf("RegisterDriver: %v", err)
	}

	// AC-1: computer role naming a text-only model must fail naming the role and missing capability.
	err := reg.ValidateRoles(ctx, ModelRoles{
		Main:     ModelRef{Engine: "fake", Model: "smart-multimodal"},
		Computer: &ModelRef{Engine: "fake", Model: "text-only-fast"},
	})
	if err == nil {
		t.Fatalf("expected validation error for text-only computer model, got nil")
	}
	if !errors.Is(err, ports.ErrInvalidInput) {
		t.Fatalf("expected errors.Is(err, ports.ErrInvalidInput), got %v", err)
	}
	var roleErr RoleValidationError
	if !errors.As(err, &roleErr) {
		t.Fatalf("expected RoleValidationError, got %T (%v)", err, err)
	}
	if roleErr.Role != RoleComputer {
		t.Fatalf("expected role %q, got %q", RoleComputer, roleErr.Role)
	}
	if roleErr.MissingCapability != CapabilityVision {
		t.Fatalf("expected missing capability %q, got %q", CapabilityVision, roleErr.MissingCapability)
	}
	if !strings.Contains(err.Error(), "computer") || !strings.Contains(err.Error(), "vision") {
		t.Fatalf("error message %q must name role 'computer' and capability 'vision'", err.Error())
	}

	// Main role without tool_calls must fail naming main and tool_calls.
	err = reg.ValidateRoles(ctx, ModelRoles{
		Main: ModelRef{Engine: "fake", Model: "vision-no-tools"},
	})
	if err == nil {
		t.Fatalf("expected validation error for main model without tool_calls")
	}
	var mainErr RoleValidationError
	if !errors.As(err, &mainErr) || mainErr.Role != RoleMain || mainErr.MissingCapability != CapabilityToolCalls {
		t.Fatalf("expected main missing tool_calls error, got %v", err)
	}

	// Valid configuration: main has tool_calls, computer has vision, approval/upkeep use cheap text models.
	err = reg.ValidateRoles(ctx, ModelRoles{
		Main:     ModelRef{Engine: "fake", Model: "smart-multimodal", Effort: "high"},
		Computer: &ModelRef{Engine: "fake", Model: "vision-no-tools"},
		Approval: &ModelRef{Engine: "fake", Model: "cheap-classifier"},
		Upkeep:   &ModelRef{Engine: "fake", Model: "cheap-classifier"},
	})
	if err != nil {
		t.Fatalf("expected valid roles to pass, got %v", err)
	}

	// Invalid effort must fail validation.
	err = reg.ValidateRoles(ctx, ModelRoles{
		Main: ModelRef{Engine: "fake", Model: "smart-multimodal", Effort: "turbo"},
	})
	if err == nil {
		t.Fatalf("expected invalid effort to fail validation")
	}
}

func TestAC2_EngineMissingKeyShowsUnavailableNoKey(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	secrets := fakes.NewMemorySecrets()
	var logBuf bytes.Buffer
	logger := telemetry.NewLogger("hugod-test", telemetry.WithLogOutput(&logBuf), telemetry.WithDisableOTelLogBridge())

	var factoryCalls atomic.Int32
	reg := New(
		WithSecrets(secrets),
		WithLogger(logger),
		WithFactory("anthropic", func(_ context.Context, _ EngineConfig, resolved map[string]string) (ports.Driver, error) {
			factoryCalls.Add(1)
			if resolved["api_key"] == "" {
				return nil, engine.ErrAuth
			}
			return newCountingDriver("anthropic", []ports.ModelInfo{
				{ID: "claude-sonnet-4", Vision: true, ToolCalls: true, ContextWindow: 200000},
			}), nil
		}),
	)

	cfg := EngineConfig{
		ID:          "anthropic",
		DriverName:  "anthropic",
		DisplayName: "Anthropic",
		Kind:        ports.KindAPI,
		AuthFields: []ports.EngineAuthField{
			{Name: "api_key", Label: "API Key", Secret: true, Required: true, EnvVar: "ANTHROPIC_API_KEY"},
		},
		SecretRefs: map[string]string{
			"api_key": "env:ANTHROPIC_API_KEY",
		},
	}

	if err := reg.LoadConfigs(ctx, []EngineConfig{cfg}); err != nil {
		t.Fatalf("LoadConfigs with missing key should not fail: %v", err)
	}
	if factoryCalls.Load() != 0 {
		t.Fatalf("expected factory not to be called when key is missing, got %d", factoryCalls.Load())
	}

	// AC-2: listing models reports unavailable with reason no_key rather than an empty available list.
	cat, err := reg.Models(ctx, "anthropic")
	if err != nil {
		t.Fatalf("Models(anthropic): %v", err)
	}
	if cat.Status != StatusUnavailable {
		t.Fatalf("expected status %q, got %q", StatusUnavailable, cat.Status)
	}
	if cat.Reason != ReasonNoKey {
		t.Fatalf("expected reason %q, got %q", ReasonNoKey, cat.Reason)
	}
	if cat.Models != nil {
		t.Fatalf("expected nil models slice for unavailable engine, got %v", cat.Models)
	}

	all, err := reg.ListCatalogs(ctx)
	if err != nil {
		t.Fatalf("ListCatalogs: %v", err)
	}
	if len(all) != 1 || all[0].Status != StatusUnavailable || all[0].Reason != ReasonNoKey {
		t.Fatalf("expected ListCatalogs to include unavailable no_key entry, got %+v", all)
	}

	if _, err := reg.For(ModelRef{Engine: "anthropic", Model: "claude-sonnet-4"}); !errors.Is(err, ErrEngineUnavailable) {
		t.Fatalf("expected ErrEngineUnavailable from For(), got %v", err)
	}

	// Once the secret is added, Models transitions the engine to available and never logs the secret.
	const secretValue = "sk-ant-super-secret-value-12345"
	if err := secrets.Put(ctx, "env:ANTHROPIC_API_KEY", secretValue); err != nil {
		t.Fatalf("secrets.Put: %v", err)
	}
	cat, err = reg.Models(ctx, "anthropic")
	if err != nil {
		t.Fatalf("Models(anthropic) after key set: %v", err)
	}
	if cat.Status != StatusAvailable || cat.Reason != ReasonNone || len(cat.Models) != 1 {
		t.Fatalf("expected available catalog with 1 model, got %+v", cat)
	}
	if _, err := reg.For(ModelRef{Engine: "anthropic", Model: "claude-sonnet-4"}); err != nil {
		t.Fatalf("expected For() to succeed after key set, got %v", err)
	}
	if strings.Contains(logBuf.String(), secretValue) {
		t.Fatalf("secret value leaked into logs: %s", logBuf.String())
	}
	if !strings.Contains(logBuf.String(), "eng.eng_catalog") {
		t.Fatalf("expected eng.eng_catalog log event, got: %s", logBuf.String())
	}
}

func TestAC3_CatalogCacheRefreshAndRoleFallbacks(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	clock := fakes.NewFakeClock(time.Date(2026, 12, 12, 12, 0, 0, 0, time.UTC))

	drv := newCountingDriver("fake", []ports.ModelInfo{
		{ID: "fake-fast", Vision: true, ToolCalls: true, ContextWindow: 128000},
		{ID: "fake-text", Vision: false, ToolCalls: true, ContextWindow: 128000},
	})

	disabled := false
	reg := New(WithClock(clock))
	if err := reg.RegisterDriver("fake", drv); err != nil {
		t.Fatalf("RegisterDriver: %v", err)
	}
	if err := reg.LoadConfigs(ctx, []EngineConfig{
		{
			ID:         "claude-cli",
			DriverName: "acp",
			Kind:       ports.KindSubscription,
			Enabled:    &disabled,
		},
	}); err != nil {
		t.Fatalf("LoadConfigs disabled engine: %v", err)
	}

	// 1. First call populates cache.
	cat, err := reg.Models(ctx, "fake")
	if err != nil {
		t.Fatalf("first Models: %v", err)
	}
	if cat.Status != StatusAvailable || len(cat.Models) != 2 {
		t.Fatalf("unexpected initial catalog: %+v", cat)
	}
	if got := drv.modelsCalls.Load(); got != 1 {
		t.Fatalf("expected 1 Models call, got %d", got)
	}

	// 2. Within 10 minutes, catalog is served from cache.
	clock.Advance(9*time.Minute + 59*time.Second)
	drv.SetModels([]ports.ModelInfo{
		{ID: "fake-fast", Vision: true, ToolCalls: true, ContextWindow: 128000},
		{ID: "fake-text", Vision: false, ToolCalls: true, ContextWindow: 128000},
		{ID: "fake-new", Vision: true, ToolCalls: true, ContextWindow: 256000},
	})
	cat, err = reg.Models(ctx, "fake")
	if err != nil {
		t.Fatalf("cached Models: %v", err)
	}
	if len(cat.Models) != 2 || drv.modelsCalls.Load() != 1 {
		t.Fatalf("expected cached 2 models and 1 call, got %d models and %d calls", len(cat.Models), drv.modelsCalls.Load())
	}

	// 3. Past 10 minutes, catalog refreshes from the driver.
	clock.Advance(2 * time.Second)
	cat, err = reg.Models(ctx, "fake")
	if err != nil {
		t.Fatalf("refreshed Models: %v", err)
	}
	if len(cat.Models) != 3 || drv.modelsCalls.Load() != 2 {
		t.Fatalf("expected refreshed 3 models and 2 calls, got %d models and %d calls", len(cat.Models), drv.modelsCalls.Load())
	}

	// 4. Disabled engine returns StatusUnavailable/ReasonDisabled and engine.ErrDisabled on For().
	disabledCat, err := reg.Models(ctx, "claude-cli")
	if err != nil {
		t.Fatalf("Models(claude-cli): %v", err)
	}
	if disabledCat.Status != StatusUnavailable || disabledCat.Reason != ReasonDisabled {
		t.Fatalf("expected unavailable/disabled, got %+v", disabledCat)
	}
	if _, err := reg.For(ModelRef{Engine: "claude-cli", Model: "default"}); !errors.Is(err, engine.ErrDisabled) {
		t.Fatalf("expected engine.ErrDisabled, got %v", err)
	}
	if _, err := reg.For(ModelRef{Engine: "unknown", Model: "m"}); !errors.Is(err, ErrEngineNotFound) {
		t.Fatalf("expected ErrEngineNotFound, got %v", err)
	}

	// 5. Fallback rules: Computer & Upkeep fall back to Main; Approval nil means AlwaysAsk (no fallback).
	roles := ModelRoles{Main: ModelRef{Engine: "fake", Model: "fake-fast"}}

	compRes, ok := ResolveRole(roles, RoleComputer)
	if !ok || !compRes.Fallback || compRes.UseComputerMode || compRes.Ref != roles.Main {
		t.Fatalf("expected Computer nil to fall back to Main without computer mode, got %+v (ok=%v)", compRes, ok)
	}
	upkeepRes, ok := ResolveRole(roles, RoleUpkeep)
	if !ok || !upkeepRes.Fallback || upkeepRes.Ref != roles.Main {
		t.Fatalf("expected Upkeep nil to fall back to Main, got %+v (ok=%v)", upkeepRes, ok)
	}
	approvalDrv, approvalRes, err := reg.DriverForRole(ctx, roles, RoleApproval)
	if err != nil || approvalDrv != nil || !approvalRes.AlwaysAsk {
		t.Fatalf("expected Approval nil to return AlwaysAsk with nil driver, got drv=%v res=%+v err=%v", approvalDrv, approvalRes, err)
	}

	// Dedicated computer model sets UseComputerMode=true.
	withComp := ModelRoles{
		Main:     ModelRef{Engine: "fake", Model: "fake-text"},
		Computer: &ModelRef{Engine: "fake", Model: "fake-fast"},
	}
	compDrv, compResolved, err := reg.DriverForRole(ctx, withComp, RoleComputer)
	if err != nil || compDrv == nil || compResolved.Fallback || !compResolved.UseComputerMode {
		t.Fatalf("expected dedicated Computer driver with UseComputerMode, got drv=%v res=%+v err=%v", compDrv, compResolved, err)
	}

	// Computer falling back to a text-only Main must fail capability check naming computer + vision.
	textMainRoles := ModelRoles{Main: ModelRef{Engine: "fake", Model: "fake-text"}}
	if _, _, err := reg.DriverForRole(ctx, textMainRoles, RoleComputer); err == nil {
		t.Fatalf("expected computer fallback to text-only Main to fail vision check")
	} else {
		var rve RoleValidationError
		if !errors.As(err, &rve) || rve.Role != RoleComputer || rve.MissingCapability != CapabilityVision {
			t.Fatalf("expected RoleComputer missing vision error, got %v", err)
		}
	}
}
