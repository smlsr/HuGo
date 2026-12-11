package main

import (
	"bytes"
	"net/http"
	"path/filepath"
	"strings"
	"testing"

	"github.com/getkin/kin-openapi/openapi3"
	"github.com/go-chi/chi/v5"

	"github.com/hugo-ai/hugo/api/gen"
)

func repoSpecPath(t *testing.T, rel string) string {
	t.Helper()
	return filepath.Join("..", "..", rel)
}

func TestNormalizePath(t *testing.T) {
	cases := []struct {
		in   string
		want string
	}{
		{"/api/v1/bots", "/api/v1/bots"},
		{"/api/v1/bots/", "/api/v1/bots"},
		{"//api//v1/bots//", "/api/v1/bots"},
		{"/", "/"},
		{"/api/v1/bots/{botId:[0-9A-Z]+}", "/api/v1/bots/{botId}"},
		{"/api/v1/bots/{botId:[a-z]{2,4}}", "/api/v1/bots/{botId}"},
		{"/api/v1/oidc-providers/{providerId}:test", "/api/v1/oidc-providers/{providerId}:test"},
		{"/api/v1/routines/{routineId}/webhook:rotate", "/api/v1/routines/{routineId}/webhook:rotate"},
	}
	for _, tc := range cases {
		if got := NormalizePath(tc.in); got != tc.want {
			t.Errorf("NormalizePath(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}
}

func TestDefaultServerTargetsMatchSeededSpec(t *testing.T) {
	primary, err := LoadOpenAPISpec(repoSpecPath(t, "api/openapi/hugo.v1.yaml"))
	if err != nil {
		t.Fatalf("LoadOpenAPISpec primary: %v", err)
	}
	internal, err := LoadOpenAPISpec(repoSpecPath(t, "api/openapi/internal.yaml"))
	if err != nil {
		t.Fatalf("LoadOpenAPISpec internal: %v", err)
	}

	targets := DefaultServerTargets(primary, internal, NewFakeServerDeps())
	results, violations := CompareAllServers(targets)
	violations = append(violations, ValidateInternalSpecStatuses(internal)...)
	if len(violations) > 0 {
		t.Fatalf("expected 0 violations against seeded spec, got:\n%s", strings.Join(violations, "\n"))
	}
	if len(results) != 3 {
		t.Fatalf("expected 3 booted servers (hugo-cloud, hugod, hugo-boxd), got %d", len(results))
	}
	if results[0].PrimaryOps == 0 || results[0].ImplementedOps+results[0].PlannedOps != results[0].PrimaryOps || results[0].ImplementedOps < 1 {
		t.Errorf("unexpected hugo-cloud counts: %+v", results[0])
	}
	if results[0].InternalOps != 3 || results[2].InternalOps != 4 {
		t.Errorf("expected hugo-cloud=3 and hugo-boxd=4 scoped internal ops, got cloud=%d boxd=%d",
			results[0].InternalOps, results[2].InternalOps)
	}
}

func TestCompareRouterFailsOnUndocumentedRoute(t *testing.T) {
	primary, err := LoadOpenAPISpec(repoSpecPath(t, "api/openapi/hugo.v1.yaml"))
	if err != nil {
		t.Fatalf("LoadOpenAPISpec: %v", err)
	}

	r := gen.NewPlannedRouter(gen.WithPlannedSpec(primary))
	r.Post("/api/v1/undocumented-secret", func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
	})

	res := CompareRouter(ServerTarget{
		Name:        "hugo-cloud",
		Router:      r,
		PrimarySpec: primary,
	})
	if len(res.Violations) != 1 {
		t.Fatalf("expected 1 violation, got %d: %v", len(res.Violations), res.Violations)
	}
	msg := res.Violations[0]
	if !strings.Contains(msg, "POST") || !strings.Contains(msg, "/api/v1/undocumented-secret") {
		t.Errorf("violation must name method and path, got: %q", msg)
	}
}

func TestCompareRouterFailsOnMissingImplementedRouteAndMissingTicket(t *testing.T) {
	primary, err := LoadOpenAPISpec(repoSpecPath(t, "api/openapi/hugo.v1.yaml"))
	if err != nil {
		t.Fatalf("LoadOpenAPISpec: %v", err)
	}

	bots := primary.Paths.Find("/api/v1/bots")
	if bots == nil || bots.Get == nil || bots.Post == nil {
		t.Fatalf("missing /api/v1/bots GET/POST in spec")
	}

	// Pin both /api/v1/bots operations to planned-with-ticket first, so the
	// baseline (every other implemented operation missing from an empty router)
	// does not depend on whether /api/v1/bots is implemented in the live spec.
	for _, op := range []*openapi3.Operation{bots.Get, bots.Post} {
		op.Extensions["x-status"] = gen.StatusPlanned
		op.Extensions["x-ticket"] = "TEST-TICKET"
	}
	compareEmpty := func() []string {
		return CompareRouter(ServerTarget{
			Name:        "hugo-cloud",
			Router:      chi.NewRouter(),
			PrimarySpec: primary,
		}).Violations
	}
	baseline := compareEmpty()
	for _, v := range baseline {
		if strings.Contains(v, " /api/v1/bots ") {
			t.Fatalf("baseline must not mention /api/v1/bots after pinning it to planned, got: %s", v)
		}
	}

	// Mark GET /api/v1/bots as implemented, and remove x-ticket from POST /api/v1/bots.
	bots.Get.Extensions["x-status"] = "implemented"
	delete(bots.Post.Extensions, "x-ticket")

	violations := compareEmpty()
	wantViolations := len(baseline) + 2
	if len(violations) != wantViolations {
		t.Fatalf("expected %d violations (%d baseline + missing GET /api/v1/bots + missing x-ticket), got %d:\n%s",
			wantViolations, len(baseline), len(violations), strings.Join(violations, "\n"))
	}
	joined := strings.Join(violations, "\n")
	if !strings.Contains(joined, "GET /api/v1/bots") {
		t.Errorf("expected violation naming missing implemented route GET /api/v1/bots, got:\n%s", joined)
	}
	if !strings.Contains(joined, "POST /api/v1/bots") || !strings.Contains(joined, "x-ticket") {
		t.Errorf("expected violation naming planned route POST /api/v1/bots missing x-ticket, got:\n%s", joined)
	}
}

func TestCompareRouterChecksInternalAllowedExtraInBothDirections(t *testing.T) {
	t.Run("missing_implemented_internal_route_fails_on_scoped_server", func(t *testing.T) {
		primary, err := LoadOpenAPISpec(repoSpecPath(t, "api/openapi/hugo.v1.yaml"))
		if err != nil {
			t.Fatalf("LoadOpenAPISpec primary: %v", err)
		}
		internal, err := LoadOpenAPISpec(repoSpecPath(t, "api/openapi/internal.yaml"))
		if err != nil {
			t.Fatalf("LoadOpenAPISpec internal: %v", err)
		}

		// Mark /box (hugo-boxd only) as implemented while hugo-boxd only registers /healthz.
		internal.Paths.Find("/box").Get.Extensions["x-status"] = "implemented"

		targets := DefaultServerTargets(primary, internal, NewFakeServerDeps())
		results, violations := CompareAllServers(targets)
		if len(results[0].Violations) != 0 {
			t.Errorf("hugo-cloud should not require hugo-boxd route /box, got: %v", results[0].Violations)
		}
		if len(results[2].Violations) != 1 {
			t.Fatalf("expected 1 violation on hugo-boxd for missing GET /box, got %d: %v", len(results[2].Violations), results[2].Violations)
		}
		if !strings.Contains(violations[0], "GET /box") || !strings.Contains(violations[0], "hugo-boxd") {
			t.Errorf("expected violation naming hugo-boxd and GET /box, got: %q", violations[0])
		}
	})

	t.Run("implemented_every_process_route_passes_when_registered_and_fails_when_absent", func(t *testing.T) {
		internal, err := LoadOpenAPISpec(repoSpecPath(t, "api/openapi/internal.yaml"))
		if err != nil {
			t.Fatalf("LoadOpenAPISpec internal: %v", err)
		}
		internal.Paths.Find("/healthz").Get.Extensions["x-status"] = "implemented"
		internal.Paths.Find("/readyz").Get.Extensions["x-status"] = "implemented"

		r := chi.NewRouter()
		r.Get("/healthz", func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusOK) })

		res := CompareRouter(ServerTarget{
			Name:         "hugo-boxd",
			Router:       r,
			AllowedExtra: internalOpsForProcess(internal, "hugo-boxd"),
		})
		if len(res.Violations) != 1 || !strings.Contains(res.Violations[0], "GET /readyz") {
			t.Fatalf("expected exactly 1 violation for missing GET /readyz, got: %v", res.Violations)
		}

		// Register /readyz and verify it now passes.
		r.Get("/readyz", func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusOK) })
		res = CompareRouter(ServerTarget{
			Name:         "hugo-boxd",
			Router:       r,
			AllowedExtra: internalOpsForProcess(internal, "hugo-boxd"),
		})
		if len(res.Violations) != 0 {
			t.Fatalf("expected 0 violations once /healthz and /readyz are registered, got: %v", res.Violations)
		}
	})

	t.Run("invalid_x_status_in_internal_spec_fails", func(t *testing.T) {
		internal, err := LoadOpenAPISpec(repoSpecPath(t, "api/openapi/internal.yaml"))
		if err != nil {
			t.Fatalf("LoadOpenAPISpec internal: %v", err)
		}
		internal.Paths.Find("/readyz").Get.Extensions["x-status"] = "bogus"
		internal.Paths.Find("/fake/mcp").Post.Extensions["x-status"] = "invalid-mode"

		r := chi.NewRouter()
		r.Get("/healthz", func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusOK) })
		res := CompareRouter(ServerTarget{
			Name:         "hugo-boxd",
			Router:       r,
			AllowedExtra: internalOpsForProcess(internal, "hugo-boxd"),
		})
		if len(res.Violations) != 1 || !strings.Contains(res.Violations[0], "invalid x-status") || !strings.Contains(res.Violations[0], "/readyz") {
			t.Fatalf("expected invalid x-status violation for /readyz, got: %v", res.Violations)
		}

		allViolations := ValidateInternalSpecStatuses(internal)
		joined := strings.Join(allViolations, "\n")
		if !strings.Contains(joined, "/readyz") || !strings.Contains(joined, "/fake/mcp") {
			t.Fatalf("expected ValidateInternalSpecStatuses to catch both /readyz and /fake/mcp, got:\n%s", joined)
		}
	})

	t.Run("planned_internal_op_missing_or_empty_x_ticket", func(t *testing.T) {
		internal, err := LoadOpenAPISpec(repoSpecPath(t, "api/openapi/internal.yaml"))
		if err != nil {
			t.Fatalf("LoadOpenAPISpec internal: %v", err)
		}
		internal.Paths.Find("/version").Get.Extensions["x-ticket"] = "   "

		r := chi.NewRouter()
		r.Get("/healthz", func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusOK) })

		res := CompareRouter(ServerTarget{
			Name:               "hugo-boxd",
			Router:             r,
			AllowedExtra:       internalOpsForProcess(internal, "hugo-boxd"),
			RequireExtraTicket: false,
		})
		if len(res.Violations) != 1 || !strings.Contains(res.Violations[0], "/version") || !strings.Contains(res.Violations[0], "x-ticket") {
			t.Fatalf("expected empty x-ticket violation for /version, got: %v", res.Violations)
		}
	})
}

func TestRunCLISucceedsOnSeededSpec(t *testing.T) {
	var stdout, stderr bytes.Buffer
	code := runCLI([]string{
		"-spec", repoSpecPath(t, "api/openapi/hugo.v1.yaml"),
		"-internal-spec", repoSpecPath(t, "api/openapi/internal.yaml"),
		"-verbose",
	}, &stdout, &stderr)
	if code != 0 {
		t.Fatalf("runCLI exit=%d, stderr=%s, stdout=%s", code, stderr.String(), stdout.String())
	}
	if !strings.Contains(stdout.String(), "openapi routes-diff: OK") {
		t.Errorf("unexpected stdout: %s", stdout.String())
	}
}
