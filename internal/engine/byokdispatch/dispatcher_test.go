package byokdispatch_test

import (
	"context"
	"errors"
	"sync/atomic"
	"testing"

	"github.com/hugo-ai/hugo/internal/engine/byokdispatch"
	"github.com/hugo-ai/hugo/internal/store/inferencetiers"
	"github.com/hugo-ai/hugo/pkg/ports"
)

type spyDriver struct {
	name  string
	kind  ports.Kind
	calls atomic.Int32
	last  string
}

func (s *spyDriver) Kind() ports.Kind                 { return s.kind }
func (s *spyDriver) Describe() ports.EngineDescriptor { return ports.EngineDescriptor{ID: s.name} }
func (s *spyDriver) Models(context.Context) ([]ports.ModelInfo, error) {
	return nil, nil
}
func (s *spyDriver) Stream(_ context.Context, req ports.TurnRequest, out chan<- ports.Delta) (*ports.Message, error) {
	if out != nil {
		close(out)
	}
	s.calls.Add(1)
	s.last = req.Model
	return &ports.Message{
		Role:  ports.RoleAssistant,
		Model: req.Model,
	}, nil
}

type fakeKeys struct {
	teamCred     byokdispatch.ResolvedDirectCredential
	personalCred byokdispatch.ResolvedDirectCredential
}

func (f fakeKeys) ResolveTeamByokCredential(_ context.Context, _, _, _ string) (byokdispatch.ResolvedDirectCredential, error) {
	return f.teamCred, nil
}
func (f fakeKeys) ResolvePersonalByokCredential(_ context.Context, _, _, _, _ string) (byokdispatch.ResolvedDirectCredential, error) {
	return f.personalCred, nil
}

type fakeOrgPolicy struct {
	denied map[string]error
}

func (f fakeOrgPolicy) EvaluateOrgInferenceAccess(_ context.Context, _, modelRef string, _ []string) error {
	if err, ok := f.denied[modelRef]; ok {
		return err
	}
	return nil
}

func TestAC1_BifrostBoundary_StrictThreeTierDispatch(t *testing.T) {
	ctx := context.Background()
	bifrostSpy := &spyDriver{name: "cloud_bifrost", kind: ports.KindHugo}
	directSpy := &spyDriver{name: "direct_provider", kind: ports.KindAPI}
	var lastDirectCred byokdispatch.ResolvedDirectCredential

	disp := byokdispatch.NewDispatcher(
		bifrostSpy,
		func(_ context.Context, cred byokdispatch.ResolvedDirectCredential) (ports.Driver, error) {
			lastDirectCred = cred
			return directSpy, nil
		},
		fakeKeys{
			teamCred:     byokdispatch.ResolvedDirectCredential{KeyID: "TBK1", Provider: "openai", APIKey: "sk-team-secret"},
			personalCred: byokdispatch.ResolvedDirectCredential{KeyID: "UBK1", Provider: "anthropic", APIKey: "sk-user-secret"},
		},
		fakeOrgPolicy{denied: map[string]error{
			"gpt-5": inferencetiers.ErrModelNotEnabledByOrgAdmin,
		}},
	)

	// 1. Tier 1 (HuGo Inference) routes EXCLUSIVELY through Cloud Bifrost.
	res1, err := disp.Dispatch(ctx, byokdispatch.Request{
		AccountID: "01J0000000000000000000ACME",
		ModelRef:  "hugo/fast",
	})
	if err != nil {
		t.Fatalf("Dispatch(hugo/fast): %v", err)
	}
	if res1.Route.Tier != byokdispatch.TierHugoInference || res1.Route.RoutingPlane != inferencetiers.RoutingPlaneCloudBifrost {
		t.Fatalf("unexpected Tier 1 route: %+v", res1.Route)
	}
	if bifrostSpy.calls.Load() != 1 || directSpy.calls.Load() != 0 {
		t.Fatalf("counts after Tier 1: bifrost=%d direct=%d", bifrostSpy.calls.Load(), directSpy.calls.Load())
	}

	// 2. Tier 2 (Team BYOK) routes DIRECTLY to provider — ZERO Cloud Bifrost hits.
	res2, err := disp.Dispatch(ctx, byokdispatch.Request{
		AccountID: "01J0000000000000000000ACME",
		ModelRef:  "team_byok:openai/gpt-4.1-mini",
	})
	if err != nil {
		t.Fatalf("Dispatch(team_byok): %v", err)
	}
	if res2.Route.Tier != byokdispatch.TierTeamBYOK || res2.Route.RoutingPlane != inferencetiers.RoutingPlaneDirectProvider {
		t.Fatalf("unexpected Tier 2 route: %+v", res2.Route)
	}
	if bifrostSpy.calls.Load() != 1 || directSpy.calls.Load() != 1 || lastDirectCred.KeyID != "TBK1" {
		t.Fatalf("Team BYOK must never touch Cloud Bifrost; bifrost=%d direct=%d cred=%+v", bifrostSpy.calls.Load(), directSpy.calls.Load(), lastDirectCred)
	}

	// 3. Tier 3 (Personal BYOK) routes DIRECTLY to provider — ZERO Cloud Bifrost hits.
	res3, err := disp.Dispatch(ctx, byokdispatch.Request{
		AccountID: "01J0000000000000000000ACME",
		UserID:    "01J00000000000000000ACME01",
		ModelRef:  "personal_byok:anthropic/claude-sonnet-4-6",
	})
	if err != nil {
		t.Fatalf("Dispatch(personal_byok): %v", err)
	}
	if res3.Route.Tier != byokdispatch.TierPersonalBYOK || res3.Route.RoutingPlane != inferencetiers.RoutingPlaneDirectProvider {
		t.Fatalf("unexpected Tier 3 route: %+v", res3.Route)
	}
	if bifrostSpy.calls.Load() != 1 || directSpy.calls.Load() != 2 || lastDirectCred.KeyID != "UBK1" {
		t.Fatalf("Personal BYOK must never touch Cloud Bifrost; bifrost=%d direct=%d cred=%+v", bifrostSpy.calls.Load(), directSpy.calls.Load(), lastDirectCred)
	}

	// 4. Attempting to force BYOK onto cloud_bifrost fails closed.
	if _, err := disp.Dispatch(ctx, byokdispatch.Request{
		AccountID:            "01J0000000000000000000ACME",
		ModelRef:             "team_byok:openai/gpt-4.1-mini",
		ExplicitRoutingPlane: inferencetiers.RoutingPlaneCloudBifrost,
	}); !errors.Is(err, byokdispatch.ErrBifrostBoundaryViolation) {
		t.Fatalf("expected ErrBifrostBoundaryViolation for forced cloud_bifrost on team_byok, got %v", err)
	}

	// 5. Attempting to attach a BYOK key to a HuGo Inference request fails closed.
	if _, err := disp.Dispatch(ctx, byokdispatch.Request{
		AccountID:              "01J0000000000000000000ACME",
		ModelRef:               "hugo/fast",
		ExplicitByokKeyPresent: true,
	}); !errors.Is(err, byokdispatch.ErrBifrostBoundaryViolation) {
		t.Fatalf("expected ErrBifrostBoundaryViolation when BYOK key attached to HuGo Inference, got %v", err)
	}

	// 6. Org Admin disabled model is rejected BEFORE reaching Cloud Bifrost.
	if _, err := disp.Dispatch(ctx, byokdispatch.Request{
		AccountID: "01J0000000000000000000ACME",
		ModelRef:  "gpt-5",
	}); !errors.Is(err, inferencetiers.ErrModelNotEnabledByOrgAdmin) {
		t.Fatalf("expected ErrModelNotEnabledByOrgAdmin for disabled gpt-5, got %v", err)
	}
	if bifrostSpy.calls.Load() != 1 {
		t.Fatalf("Cloud Bifrost must not be invoked when Org Admin disabled model; calls=%d", bifrostSpy.calls.Load())
	}

	// 7. Nested cloud:cloud: BYOK smuggling fails closed before touching Cloud Bifrost.
	for _, smuggled := range []string{
		"cloud:team_byok:openai/gpt-4.1-mini",
		"cloud:cloud:team_byok:openai/gpt-4.1-mini",
		"cloud:cloud:personal_byok:anthropic/claude-sonnet-4-6",
	} {
		if _, err := byokdispatch.ResolveRoute(smuggled); !errors.Is(err, byokdispatch.ErrBifrostBoundaryViolation) {
			t.Fatalf("ResolveRoute(%q) = %v, want ErrBifrostBoundaryViolation", smuggled, err)
		}
	}
}
