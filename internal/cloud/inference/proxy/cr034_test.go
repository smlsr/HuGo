package proxy_test

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/hugo-ai/hugo/internal/store/inferencetiers"
)

func TestCR034_AC4_ProxyFailClosedGovernanceSentinels(t *testing.T) {
	cases := []struct {
		name string
		err  error
	}{
		{name: "org_cloud_inference_disabled", err: inferencetiers.ErrOrgCloudInferenceDisabled},
		{name: "plan_cloud_inference_disabled", err: inferencetiers.ErrPlanCloudInferenceDisabled},
		{name: "model_not_enabled_in_bifrost", err: inferencetiers.ErrModelNotEnabledInBifrost},
		{name: "model_not_enabled_in_plan", err: inferencetiers.ErrModelNotEnabledInPlan},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			fx := newTestFixture(t, fixtureOpts{
				initialBalance: 100_000_000,
				orgAccess: stubOrgAccess{
					blocked: map[string]error{
						"cloud:hugo/fast": tc.err,
						"hugo/fast":       tc.err,
					},
				},
			})

			raw, _ := json.Marshal(map[string]any{
				"model":    "hugo/fast",
				"messages": []any{map[string]any{"role": "user", "content": "hello"}},
			})
			req := httptest.NewRequest(http.MethodPost, "/api/v1/inference/chat/completions", bytes.NewReader(raw))
			req.Header.Set("Content-Type", "application/json")
			req = withPrincipal(req, ownerPrincipal())

			rec := httptest.NewRecorder()
			fx.router.ServeHTTP(rec, req)

			if rec.Code != http.StatusForbidden {
				t.Fatalf("case=%s status=%d want 403 body=%s", tc.name, rec.Code, rec.Body.String())
			}
			if fx.bifrostHits.Load() != 0 {
				t.Fatalf("case=%s upstream Bifrost must not be called on 403 governance denial, got %d calls", tc.name, fx.bifrostHits.Load())
			}
		})
	}
}
