package proxy_test

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/hugo-ai/hugo/api/gen"
	"github.com/hugo-ai/hugo/internal/store/inferencetiers"
)

type stubOrgAccess struct {
	blocked map[string]error
}

func (s stubOrgAccess) EvaluateOrgInferenceAccess(_ context.Context, _ string, modelRef string, aliases []string) error {
	if err, ok := s.blocked[modelRef]; ok {
		return err
	}
	for _, a := range aliases {
		if err, ok := s.blocked[a]; ok {
			return err
		}
	}
	return nil
}

func TestAC1_ProxyRejectsTeamAndPersonalBYOK(t *testing.T) {
	fx := newTestFixture(t, fixtureOpts{initialBalance: 100_000_000})

	cases := []struct {
		name    string
		headers map[string]string
		body    map[string]any
	}{
		{
			name: "team_byok_model_prefix",
			body: map[string]any{"model": "team_byok:openai/gpt-4.1-mini", "messages": []any{map[string]any{"role": "user", "content": "hi"}}},
		},
		{
			name: "personal_byok_model_prefix",
			body: map[string]any{"model": "personal_byok:anthropic/claude-sonnet-4-6", "messages": []any{map[string]any{"role": "user", "content": "hi"}}},
		},
		{
			name: "user_byok_model_prefix",
			body: map[string]any{"model": "user_byok:openai/gpt-4.1", "messages": []any{map[string]any{"role": "user", "content": "hi"}}},
		},
		{
			name: "byok_header_team",
			headers: map[string]string{
				"X-Hugo-Team-Byok-Key": "sk-team-forbidden",
			},
			body: map[string]any{"model": "hugo/fast", "messages": []any{map[string]any{"role": "user", "content": "hi"}}},
		},
		{
			name: "byok_header_personal",
			headers: map[string]string{
				"X-Hugo-Personal-Byok-Key": "sk-user-forbidden",
			},
			body: map[string]any{"model": "hugo/fast", "messages": []any{map[string]any{"role": "user", "content": "hi"}}},
		},
		{
			name: "byok_body_field_user_byok_key",
			body: map[string]any{"model": "hugo/fast", "user_byok_key": "sk-user-forbidden", "messages": []any{map[string]any{"role": "user", "content": "hi"}}},
		},
		{
			name: "nested_cloud_team_byok_smuggle",
			body: map[string]any{"model": "cloud:cloud:team_byok:openai/gpt-4.1-mini", "messages": []any{map[string]any{"role": "user", "content": "hi"}}},
		},
		{
			name: "direct_provider_routing_plane",
			body: map[string]any{"model": "hugo/fast", "routing_plane": "direct_provider", "messages": []any{map[string]any{"role": "user", "content": "hi"}}},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			raw, _ := json.Marshal(tc.body)
			req := httptest.NewRequest(http.MethodPost, "/api/v1/inference/chat/completions", bytes.NewReader(raw))
			req.Header.Set("Content-Type", "application/json")
			for k, v := range tc.headers {
				req.Header.Set(k, v)
			}
			req = withPrincipal(req, ownerPrincipal())

			rec := httptest.NewRecorder()
			fx.router.ServeHTTP(rec, req)
			if rec.Code != http.StatusUnprocessableEntity {
				t.Fatalf("%s: status=%d want 422; body=%s", tc.name, rec.Code, rec.Body.String())
			}
		})
	}
	if fx.bifrostHits.Load() != 0 {
		t.Fatalf("Cloud Bifrost must receive ZERO hits for BYOK requests, got %d", fx.bifrostHits.Load())
	}
}

func TestAC3_ProxyEnforcesOrgAdminEnabledModelsAndTeamToken(t *testing.T) {
	fx := newTestFixture(t, fixtureOpts{
		initialBalance: 100_000_000,
		orgAccess: stubOrgAccess{
			blocked: map[string]error{
				"xai/grok-4": inferencetiers.ErrModelNotEnabledByOrgAdmin,
				"hugo/fast":  inferencetiers.ErrTeamTokenDisabled,
			},
		},
	})

	// 1. Org Admin disabled model returns 403 fail-closed with zero Bifrost hits.
	raw1, _ := json.Marshal(map[string]any{"model": "xai/grok-4", "messages": []any{map[string]any{"role": "user", "content": "hi"}}})
	req1 := withPrincipal(httptest.NewRequest(http.MethodPost, "/api/v1/inference/chat/completions", bytes.NewReader(raw1)), ownerPrincipal())
	req1.Header.Set("Content-Type", "application/json")
	rec1 := httptest.NewRecorder()
	fx.router.ServeHTTP(rec1, req1)
	if rec1.Code != http.StatusForbidden {
		t.Fatalf("disabled model status=%d want 403; body=%s", rec1.Code, rec1.Body.String())
	}

	// 2. Team/Org Token disabled returns 403 fail-closed with zero Bifrost hits.
	raw2, _ := json.Marshal(map[string]any{"model": "hugo/fast", "messages": []any{map[string]any{"role": "user", "content": "hi"}}})
	req2 := withPrincipal(httptest.NewRequest(http.MethodPost, "/api/v1/inference/chat/completions", bytes.NewReader(raw2)), ownerPrincipal())
	req2.Header.Set("Content-Type", "application/json")
	rec2 := httptest.NewRecorder()
	fx.router.ServeHTTP(rec2, req2)
	if rec2.Code != http.StatusForbidden {
		t.Fatalf("team token disabled status=%d want 403; body=%s", rec2.Code, rec2.Body.String())
	}
	if fx.bifrostHits.Load() != 0 {
		t.Fatalf("Cloud Bifrost must receive ZERO hits when Org Admin blocks model/token, got %d", fx.bifrostHits.Load())
	}

	// 3. ListInferenceModels filters out Org Admin disabled models.
	req3 := withPrincipal(httptest.NewRequest(http.MethodGet, "/api/v1/inference/models?limit=100", nil), ownerPrincipal())
	rec3 := httptest.NewRecorder()
	fx.router.ServeHTTP(rec3, req3)
	if rec3.Code != http.StatusOK {
		t.Fatalf("ListInferenceModels status=%d body=%s", rec3.Code, rec3.Body.String())
	}
	var listResp struct {
		Items []gen.InferenceModel `json:"items"`
	}
	if err := json.Unmarshal(rec3.Body.Bytes(), &listResp); err != nil {
		t.Fatalf("unmarshal InferenceModelsPage: %v", err)
	}
	for _, m := range listResp.Items {
		if m.Id == "xai/grok-4" || m.Id == "hugo/fast" {
			t.Fatalf("disabled model %q leaked into GET /api/v1/inference/models", m.Id)
		}
	}
}
