// Package contract provides the reusable kin-openapi contract test harness
// validating real HTTP responses against api/openapi/hugo.v1.yaml, plus the
// named acceptance-criterion tests for CON-OPENAPI-SYNC.
package contract

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"io/fs"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/getkin/kin-openapi/openapi3"
	"github.com/getkin/kin-openapi/openapi3filter"
	"github.com/getkin/kin-openapi/routers"
	"github.com/go-chi/chi/v5"

	"github.com/hugo-ai/hugo/api/gen"
	"github.com/hugo-ai/hugo/internal/buildinfo"
	"github.com/hugo-ai/hugo/internal/httpx"
	"github.com/hugo-ai/hugo/pkg/ports"
)

// ContractHarness validates HTTP requests and responses against an OpenAPI 3.x document
// using kin-openapi's openapi3filter and a Chi-backed route matcher supporting all HUGO
// path patterns (including colon-action endpoints such as /oidc-providers/{providerId}:test).
type ContractHarness struct {
	Doc    *openapi3.T
	Router routers.Router
}

// NewContractHarness loads api/openapi/hugo.v1.yaml from the repository root and returns
// a ready-to-use ContractHarness.
func NewContractHarness(t testing.TB) *ContractHarness {
	t.Helper()
	specPath := filepath.Join(repoRoot(t), "api", "openapi", "hugo.v1.yaml")
	return NewContractHarnessFromFile(t, specPath)
}

// NewContractHarnessFromFile loads and structurally validates specPath via kin-openapi.
func NewContractHarnessFromFile(t testing.TB, specPath string) *ContractHarness {
	t.Helper()
	loader := openapi3.NewLoader()
	loader.IsExternalRefsAllowed = true
	doc, err := loader.LoadFromFile(specPath)
	if err != nil {
		t.Fatalf("load OpenAPI spec %s: %v", specPath, err)
	}
	if err := doc.Validate(context.Background(), openapi3.DisableExamplesValidation()); err != nil {
		t.Fatalf("validate OpenAPI spec %s: %v", specPath, err)
	}
	return NewContractHarnessFromSpec(t, doc)
}

// NewContractHarnessFromSpec builds a ContractHarness from an already-parsed OpenAPI document.
func NewContractHarnessFromSpec(t testing.TB, doc *openapi3.T) *ContractHarness {
	t.Helper()
	if doc == nil {
		t.Fatalf("OpenAPI spec must not be nil")
	}
	return &ContractHarness{
		Doc:    doc,
		Router: newChiSpecRouter(doc),
	}
}

type chiSpecRouteEntry struct {
	pathTemplate string
	pathItem     *openapi3.PathItem
	method       string
	operation    *openapi3.Operation
}

type chiSpecRouter struct {
	doc        *openapi3.T
	mux        *chi.Mux
	byPattern  map[string]chiSpecRouteEntry
	knownPaths map[string]bool
}

var noopHandler = http.HandlerFunc(func(http.ResponseWriter, *http.Request) {})

func newChiSpecRouter(doc *openapi3.T) routers.Router {
	mux := chi.NewRouter()
	byPattern := make(map[string]chiSpecRouteEntry)
	knownPaths := make(map[string]bool)

	if doc.Paths != nil {
		for pathTemplate, pathItem := range doc.Paths.Map() {
			if pathItem == nil {
				continue
			}
			knownPaths[pathTemplate] = true
			for method, op := range pathItem.Operations() {
				if op == nil {
					continue
				}
				m := strings.ToUpper(method)
				mux.Method(m, pathTemplate, noopHandler)
				byPattern[m+" "+pathTemplate] = chiSpecRouteEntry{
					pathTemplate: pathTemplate,
					pathItem:     pathItem,
					method:       m,
					operation:    op,
				}
			}
		}
	}

	return &chiSpecRouter{
		doc:        doc,
		mux:        mux,
		byPattern:  byPattern,
		knownPaths: knownPaths,
	}
}

func (r *chiSpecRouter) FindRoute(req *http.Request) (*routers.Route, map[string]string, error) {
	reqPath := req.URL.Path
	if reqPath == "" {
		reqPath = "/"
	}
	method := strings.ToUpper(req.Method)

	rctx := chi.NewRouteContext()
	if !r.mux.Match(rctx, method, reqPath) {
		for _, otherMethod := range []string{
			http.MethodGet, http.MethodPost, http.MethodPut, http.MethodPatch,
			http.MethodDelete, http.MethodHead, http.MethodOptions,
		} {
			if otherMethod == method {
				continue
			}
			altCtx := chi.NewRouteContext()
			if r.mux.Match(altCtx, otherMethod, reqPath) {
				return nil, nil, routers.ErrMethodNotAllowed
			}
		}
		return nil, nil, routers.ErrPathNotFound
	}

	pattern := rctx.RoutePattern()
	entry, ok := r.byPattern[method+" "+pattern]
	if !ok {
		return nil, nil, routers.ErrPathNotFound
	}

	params := make(map[string]string, len(rctx.URLParams.Keys))
	for i, k := range rctx.URLParams.Keys {
		if i < len(rctx.URLParams.Values) {
			params[k] = rctx.URLParams.Values[i]
		}
	}

	route := &routers.Route{
		Spec:      r.doc,
		Path:      entry.pathTemplate,
		PathItem:  entry.pathItem,
		Method:    entry.method,
		Operation: entry.operation,
	}
	return route, params, nil
}

// ValidateResponse strictly validates resp (status, Content-Type, headers, JSON/Problem schema)
// against the matching OpenAPI operation for req using kin-openapi. The response body is
// buffered and restored so callers may still read resp.Body afterward.
func (h *ContractHarness) ValidateResponse(ctx context.Context, req *http.Request, resp *http.Response) error {
	route, pathParams, err := h.Router.FindRoute(req)
	if err != nil {
		return fmt.Errorf("match OpenAPI route for %s %s: %w", req.Method, req.URL.Path, err)
	}

	var bodyBytes []byte
	if resp.Body != nil {
		bodyBytes, err = io.ReadAll(resp.Body)
		if err != nil {
			return fmt.Errorf("read response body: %w", err)
		}
		_ = resp.Body.Close()
		resp.Body = io.NopCloser(bytes.NewReader(bodyBytes))
	}

	reqInput := &openapi3filter.RequestValidationInput{
		Request:    req,
		PathParams: pathParams,
		Route:      route,
		Options: &openapi3filter.Options{
			AuthenticationFunc: openapi3filter.NoopAuthenticationFunc,
		},
	}

	respInput := &openapi3filter.ResponseValidationInput{
		RequestValidationInput: reqInput,
		Status:                 resp.StatusCode,
		Header:                 resp.Header.Clone(),
		Options: &openapi3filter.Options{
			IncludeResponseStatus: true,
			MultiError:            true,
			AuthenticationFunc:    openapi3filter.NoopAuthenticationFunc,
		},
	}
	respInput.SetBodyBytes(bodyBytes)

	if err := openapi3filter.ValidateResponse(ctx, respInput); err != nil {
		return fmt.Errorf("validate response for %s %s (status %d): %w", req.Method, req.URL.Path, resp.StatusCode, err)
	}
	return nil
}

// Do executes req against handler using httptest.NewRecorder and returns the *http.Response.
func (h *ContractHarness) Do(t testing.TB, handler http.Handler, req *http.Request) *http.Response {
	t.Helper()
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	return rec.Result()
}

// DoAndValidate executes req against handler and fails t if the response violates OpenAPI.
func (h *ContractHarness) DoAndValidate(t testing.TB, handler http.Handler, req *http.Request) *http.Response {
	t.Helper()
	resp := h.Do(t, handler, req)
	h.AssertResponseValid(t, req, resp)
	return resp
}

// AssertResponseValid fails t if resp does not conform to the OpenAPI specification for req.
func (h *ContractHarness) AssertResponseValid(t testing.TB, req *http.Request, resp *http.Response) {
	t.Helper()
	if err := h.ValidateResponse(context.Background(), req, resp); err != nil {
		t.Fatalf("contract validation failed: %v", err)
	}
}

// AssertResponseInvalid fails t if resp unexpectedly passes OpenAPI contract validation.
func (h *ContractHarness) AssertResponseInvalid(t testing.TB, req *http.Request, resp *http.Response) {
	t.Helper()
	if err := h.ValidateResponse(context.Background(), req, resp); err == nil {
		t.Fatalf("expected contract validation error for %s %s (status %d), got nil", req.Method, req.URL.Path, resp.StatusCode)
	}
}

// AssertPlannedResponse validates a 501 application/problem+json planned-route response
// against components.schemas.Problem and verifies x-ticket parity with the OpenAPI spec.
func (h *ContractHarness) AssertPlannedResponse(t testing.TB, req *http.Request, resp *http.Response) {
	t.Helper()
	route, _, err := h.Router.FindRoute(req)
	if err != nil {
		t.Fatalf("FindRoute %s %s: %v", req.Method, req.URL.Path, err)
	}

	wantTicket := extensionString(route.Operation.Extensions, "x-ticket")
	if wantTicket == "" {
		t.Fatalf("planned operation %s %s (%s) missing x-ticket in spec", req.Method, route.Path, route.Operation.OperationID)
	}

	if resp.StatusCode != http.StatusNotImplemented {
		t.Fatalf("%s %s status = %d, want 501", req.Method, req.URL.Path, resp.StatusCode)
	}
	if ct := resp.Header.Get("Content-Type"); !strings.HasPrefix(ct, gen.ProblemContentType) {
		t.Errorf("%s %s Content-Type = %q, want %q", req.Method, req.URL.Path, ct, gen.ProblemContentType)
	}
	if got := resp.Header.Get("X-Ticket"); got != wantTicket {
		t.Errorf("%s %s X-Ticket header = %q, want %q", req.Method, req.URL.Path, got, wantTicket)
	}

	bodyBytes, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatalf("read planned response body: %v", err)
	}
	_ = resp.Body.Close()
	resp.Body = io.NopCloser(bytes.NewReader(bodyBytes))

	var payload map[string]any
	if err := json.Unmarshal(bodyBytes, &payload); err != nil {
		t.Fatalf("unmarshal 501 problem body: %v\nbody=%s", err, string(bodyBytes))
	}

	problemSchema := h.Doc.Components.Schemas["Problem"]
	if problemSchema == nil || problemSchema.Value == nil {
		t.Fatalf("OpenAPI document missing components.schemas.Problem")
	}
	if err := problemSchema.Value.VisitJSON(payload); err != nil {
		t.Errorf("%s %s 501 body violates components.schemas.Problem: %v\nbody=%s", req.Method, req.URL.Path, err, string(bodyBytes))
	}
	if payload["code"] != gen.CodeNotImplemented {
		t.Errorf("%s %s problem.code = %v, want %q", req.Method, req.URL.Path, payload["code"], gen.CodeNotImplemented)
	}
	if payload["x-ticket"] != wantTicket {
		t.Errorf("%s %s problem.x-ticket = %v, want %q", req.Method, req.URL.Path, payload["x-ticket"], wantTicket)
	}
}

// ============================================================================
// Named Acceptance Criterion Tests (CON-OPENAPI-SYNC AC-1 through AC-4)
// ============================================================================

// TestAC1_OpenAPISyncSeededDocAndPlannedRouter verifies AC-1:
// Given the seeded document and the planned router, when `make openapi-sync` runs,
// then it passes with every operation either implemented or planned with a ticket id.
func TestAC1_OpenAPISyncSeededDocAndPlannedRouter(t *testing.T) {
	root := repoRoot(t)
	h := NewContractHarness(t)

	// Verify every operation in the seeded spec is implemented or planned with a non-empty x-ticket.
	ops := gen.OperationsFromSpec(h.Doc)
	if len(ops) == 0 {
		t.Fatalf("expected operations in api/openapi/hugo.v1.yaml, got 0")
	}
	for key, op := range ops {
		if op.Status == gen.StatusPlanned && strings.TrimSpace(op.Ticket) == "" {
			t.Errorf("planned operation %s %s (%s) is missing x-ticket", key.Method, key.Path, op.OperationID)
		}
	}

	// Exercise the planned router with synthetic x-status: planned entries (now that
	// 100% of hugo.v1.yaml operations are implemented) and verify 501 problem+json + x-ticket parity.
	plannedDoc, err := gen.GetSpec()
	if err != nil {
		t.Fatalf("gen.GetSpec: %v", err)
	}
	for _, specMark := range []struct{ path, method, ticket string }{
		{"/api/v1/platform/otel/status", http.MethodGet, "CAP-PLAT-OTEL-SUPERVISOR"},
		{"/api/v1/platform/bifrost/status", http.MethodGet, "CAP-PLAT-BIFROST-VERTEX"},
	} {
		if pi := plannedDoc.Paths.Find(specMark.path); pi != nil {
			if op := pi.GetOperation(specMark.method); op != nil {
				if op.Extensions == nil {
					op.Extensions = map[string]any{}
				}
				op.Extensions["x-status"] = gen.StatusPlanned
				op.Extensions["x-ticket"] = specMark.ticket
			}
		}
	}
	plannedRouter := gen.NewPlannedRouter(gen.WithPlannedSpec(plannedDoc))
	probes := []struct {
		method string
		target string
	}{
		{http.MethodGet, "/api/v1/platform/otel/status"},
		{http.MethodGet, "/api/v1/platform/bifrost/status"},
	}
	for _, p := range probes {
		req := httptest.NewRequest(p.method, p.target, nil)
		resp := h.Do(t, plannedRouter, req)
		h.AssertPlannedResponse(t, req, resp)
	}

	// Run the non-mutating openapi-sync gates (lint, routes-diff, breaking) directly against the repo.
	runCmd(t, root, "make", "--no-print-directory", "openapi-lint")
	runCmd(t, root, "make", "--no-print-directory", "openapi-routes-diff")
	runCmd(t, root, "make", "--no-print-directory", "openapi-breaking")
}

// TestAC2_UndocumentedRouteFailsNamingMethodAndPath verifies AC-2:
// Given a handler registers a route missing from the document, when it runs,
// then it fails naming the method and path.
func TestAC2_UndocumentedRouteFailsNamingMethodAndPath(t *testing.T) {
	root := repoRoot(t)

	t.Run("routes_diff_cli_fails_when_router_has_route_missing_from_spec", func(t *testing.T) {
		tmpDir := t.TempDir()
		copyDir(t, filepath.Join(root, "api", "openapi"), filepath.Join(tmpDir, "openapi"))

		// Remove DELETE /api/v1/bots/{botId} from the copied OpenAPI document while keeping
		// the booted Chi routers intact so DELETE /api/v1/bots/{botId} is undocumented.
		botsPath := filepath.Join(tmpDir, "openapi", "paths", "bots.yaml")
		raw, err := os.ReadFile(botsPath)
		if err != nil {
			t.Fatalf("read copied bots.yaml: %v", err)
		}
		text := string(raw)
		startIdx := strings.Index(text, "  delete:\n    operationId: deleteBot\n")
		if startIdx == -1 {
			t.Fatalf("could not locate deleteBot block in bots.yaml")
		}
		nextPathIdx := strings.Index(text[startIdx:], "\n/api/v1/bots/{botId}/instructions:")
		if nextPathIdx == -1 {
			t.Fatalf("could not locate next path item after deleteBot in bots.yaml")
		}
		mutated := text[:startIdx] + text[startIdx+nextPathIdx+1:]
		if err := os.WriteFile(botsPath, []byte(mutated), 0o644); err != nil {
			t.Fatalf("write mutated bots.yaml: %v", err)
		}

		cmd := exec.Command(
			"go", "run", "./scripts/openapi/routes_diff.go",
			"-spec", filepath.Join(tmpDir, "openapi", "hugo.v1.yaml"),
			"-internal-spec", filepath.Join(tmpDir, "openapi", "internal.yaml"),
		)
		cmd.Dir = root
		cmd.Env = cleanMakeEnv()
		out, err := cmd.CombinedOutput()
		if err == nil {
			t.Fatalf("expected routes_diff.go to fail when DELETE /api/v1/bots/{botId} is missing from spec, got exit 0:\n%s", out)
		}
		outStr := string(out)
		if !strings.Contains(outStr, "DELETE") || !strings.Contains(outStr, "/api/v1/bots/{botId}") {
			t.Errorf("expected failure output to name method DELETE and path /api/v1/bots/{botId}, got:\n%s", outStr)
		}
	})

	t.Run("routes_diff_unit_fails_for_extra_handler_and_contract_harness_rejects_it", func(t *testing.T) {
		// Verify routes_diff's direct Chi router test fails naming POST /api/v1/undocumented-secret.
		runCmd(t, root, "go", "test", "-count=1", "-run", "TestCompareRouterFailsOnUndocumentedRoute", "./scripts/openapi/...")

		// Verify the kin-openapi contract harness also rejects an undocumented route on a live router.
		h := NewContractHarness(t)
		r := gen.NewPlannedRouter(gen.WithPlannedSpec(h.Doc))
		r.Post("/api/v1/rogue-undocumented", func(w http.ResponseWriter, _ *http.Request) {
			w.WriteHeader(http.StatusOK)
		})
		req := httptest.NewRequest(http.MethodPost, "/api/v1/rogue-undocumented", nil)
		resp := h.Do(t, r, req)
		err := h.ValidateResponse(context.Background(), req, resp)
		if err == nil {
			t.Fatalf("expected contract harness to fail on undocumented POST /api/v1/rogue-undocumented")
		}
		if !strings.Contains(err.Error(), "POST") || !strings.Contains(err.Error(), "/api/v1/rogue-undocumented") {
			t.Errorf("expected error naming method and path, got: %v", err)
		}
	})

	t.Run("routes_diff_cli_fails_when_planned_operation_lacks_x_ticket", func(t *testing.T) {
		tmpDir := t.TempDir()
		copyDir(t, filepath.Join(root, "api", "openapi"), filepath.Join(tmpDir, "openapi"))

		platformPath := filepath.Join(tmpDir, "openapi", "paths", "platform.yaml")
		raw, err := os.ReadFile(platformPath)
		if err != nil {
			t.Fatalf("read copied platform.yaml: %v", err)
		}
		mutated := strings.Replace(
			string(raw),
			"    x-status: implemented\n    x-ticket: CAP-PLAT-OTEL-SUPERVISOR\n",
			"    x-status: planned\n",
			1,
		)
		if mutated == string(raw) {
			t.Fatalf("expected to convert getPlatformOtelStatus to planned without x-ticket in platform.yaml")
		}
		if err := os.WriteFile(platformPath, []byte(mutated), 0o644); err != nil {
			t.Fatalf("write mutated platform.yaml: %v", err)
		}

		cmd := exec.Command(
			"go", "run", "./scripts/openapi/routes_diff.go",
			"-spec", filepath.Join(tmpDir, "openapi", "hugo.v1.yaml"),
			"-internal-spec", filepath.Join(tmpDir, "openapi", "internal.yaml"),
		)
		cmd.Dir = root
		cmd.Env = cleanMakeEnv()
		out, err := cmd.CombinedOutput()
		if err == nil {
			t.Fatalf("expected routes_diff.go to fail when x-ticket is missing, got exit 0:\n%s", out)
		}
		outStr := string(out)
		if !strings.Contains(outStr, "x-ticket") || !strings.Contains(outStr, "getPlatformOtelStatus") {
			t.Errorf("expected failure naming getPlatformOtelStatus and x-ticket, got:\n%s", outStr)
		}
	})
}

// TestAC3_LintFailsWithoutXAuthzOrEmptySecurity verifies AC-3:
// Given an operation without `x-authz` and without `security: []`, when lint runs,
// then it fails on that operation. Also covers every other HUGO rule in api/openapi/.redocly.yaml.
func TestAC3_LintFailsWithoutXAuthzOrEmptySecurity(t *testing.T) {
	root := repoRoot(t)
	redoclyCfg := filepath.Join(root, "api", "openapi", ".redocly.yaml")

	lintFixture := func(t *testing.T, name, specYAML string) (string, error) {
		t.Helper()
		specFile := filepath.Join(t.TempDir(), name+".yaml")
		if err := os.WriteFile(specFile, []byte(specYAML), 0o644); err != nil {
			t.Fatalf("write fixture %s: %v", name, err)
		}
		var cmd *exec.Cmd
		if _, err := exec.LookPath("redocly"); err == nil {
			cmd = exec.Command("redocly", "lint", "--config", redoclyCfg, specFile)
		} else {
			cmd = exec.Command("npx", "--yes", "@redocly/cli@2.90.0", "lint", "--config", redoclyCfg, specFile)
		}
		cmd.Dir = root
		cmd.Env = cleanMakeEnv()
		out, err := cmd.CombinedOutput()
		return string(out), err
	}

	const specHeader = `openapi: 3.1.0
info:
  title: HUGO Lint Fixture
  version: v1
servers:
  - url: https://hugo.localtest.me
components:
  securitySchemes:
    session:
      type: http
      scheme: bearer
paths:
`

	cases := []struct {
		name         string
		pathsYAML    string
		wantFail     bool
		wantContains []string
	}{
		{
			name: "secured_operation_missing_x_authz",
			pathsYAML: `  /api/v1/widgets:
    get:
      operationId: listWidgets
      summary: List widgets
      x-audience: external
      security:
        - session: []
      responses:
        '200':
          description: OK
          content:
            application/json:
              schema:
                type: object
              example: {}
        '400':
          description: Bad request
        '500':
          description: Internal error
`,
			wantFail:     true,
			wantContains: []string{"listWidgets", "/api/v1/widgets", "x-authz"},
		},
		{
			name: "operation_missing_security_and_x_authz",
			pathsYAML: `  /api/v1/unprotected:
    post:
      operationId: createUnprotected
      summary: Create unprotected resource
      x-audience: external
      responses:
        '200':
          description: OK
          content:
            application/json:
              schema:
                type: object
              example: {}
        '400':
          description: Bad request
        '500':
          description: Internal error
`,
			wantFail:     true,
			wantContains: []string{"createUnprotected", "/api/v1/unprotected", "security"},
		},
		{
			name: "public_operation_missing_x_public_reason",
			pathsYAML: `  /api/v1/public-ping:
    get:
      operationId: publicPing
      summary: Public ping
      x-audience: external
      security: []
      responses:
        '200':
          description: OK
          content:
            application/json:
              schema:
                type: object
              example: {}
        '400':
          description: Bad request
        '500':
          description: Internal error
`,
			wantFail:     true,
			wantContains: []string{"publicPing", "x-public-reason"},
		},
		{
			name: "empty_security_object_rejected",
			pathsYAML: `  /api/v1/anon-sneak:
    get:
      operationId: anonSneak
      summary: Anonymous via empty security object
      x-audience: external
      security:
        - {}
      x-authz:
        obj: bot
        act: read
      responses:
        '200':
          description: OK
          content:
            application/json:
              schema:
                type: object
              example: {}
        '400':
          description: Bad request
        '500':
          description: Internal error
`,
			wantFail:     true,
			wantContains: []string{"anonSneak", "security: []"},
		},
		{
			name: "missing_x_audience",
			pathsYAML: `  /api/v1/no-audience:
    get:
      operationId: noAudience
      summary: Missing audience
      security: []
      x-public-reason: test public endpoint
      responses:
        '200':
          description: OK
          content:
            application/json:
              schema:
                type: object
              example: {}
        '400':
          description: Bad request
        '500':
          description: Internal error
`,
			wantFail:     true,
			wantContains: []string{"noAudience", "x-audience"},
		},
		{
			name: "missing_error_responses",
			pathsYAML: `  /api/v1/no-errors:
    get:
      operationId: noErrors
      summary: Missing error responses
      x-audience: external
      security: []
      x-public-reason: test public endpoint
      responses:
        '200':
          description: OK
          content:
            application/json:
              schema:
                type: object
              example: {}
`,
			wantFail:     true,
			wantContains: []string{"noErrors", "4xx"},
		},
		{
			name: "missing_example",
			pathsYAML: `  /api/v1/no-example:
    get:
      operationId: noExample
      summary: Missing example
      x-audience: external
      security: []
      x-public-reason: test public endpoint
      responses:
        '200':
          description: OK
          content:
            application/json:
              schema:
                type: object
        '400':
          description: Bad request
        '500':
          description: Internal error
`,
			wantFail:     true,
			wantContains: []string{"noExample", "example"},
		},
		{
			name: "planned_missing_x_ticket",
			pathsYAML: `  /api/v1/no-ticket:
    get:
      operationId: noTicket
      summary: Planned without ticket
      x-audience: external
      x-status: planned
      security: []
      x-public-reason: test public endpoint
      responses:
        '200':
          description: OK
          content:
            application/json:
              schema:
                type: object
              example: {}
        '400':
          description: Bad request
        '500':
          description: Internal error
`,
			wantFail:     true,
			wantContains: []string{"noTicket", "x-ticket"},
		},
		{
			name: "valid_secured_and_public_operations_pass",
			pathsYAML: `  /api/v1/valid-secured:
    get:
      operationId: validSecured
      summary: Valid secured operation
      x-audience: external
      x-status: planned
      x-ticket: API-BOTS
      security:
        - session: []
      x-authz:
        obj: bot
        act: read
      responses:
        '200':
          description: OK
          content:
            application/json:
              schema:
                type: object
              example: {}
        '400':
          description: Bad request
        '500':
          description: Internal error
  /api/v1/valid-public:
    get:
      operationId: validPublic
      summary: Valid public operation
      x-audience: external
      security: []
      x-public-reason: health status check works unauthenticated
      responses:
        '200':
          description: OK
          content:
            application/json:
              schema:
                type: object
              example: {}
        '400':
          description: Bad request
        '500':
          description: Internal error
`,
			wantFail: false,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			out, err := lintFixture(t, tc.name, specHeader+tc.pathsYAML)
			if tc.wantFail {
				if err == nil {
					t.Fatalf("expected redocly lint to fail for %s, got exit 0:\n%s", tc.name, out)
				}
				for _, want := range tc.wantContains {
					if !strings.Contains(out, want) {
						t.Errorf("lint failure for %s missing %q; output:\n%s", tc.name, want, out)
					}
				}
			} else if err != nil {
				t.Fatalf("expected redocly lint to pass for %s, got error %v:\n%s", tc.name, err, out)
			}
		})
	}
}

type contractTestServer struct {
	gen.Unimplemented
}

func (contractTestServer) ListBots(w http.ResponseWriter, r *http.Request, _ gen.ListBotsParams) {
	switch r.URL.Query().Get("mode") {
	case "unauthorized":
		httpx.Error(w, http.StatusUnauthorized, httpx.CodeInvalidCredentials, nil)
		return
	case "not_found":
		httpx.FromError(w, r, ports.ErrNotFound)
		return
	case "validation":
		httpx.FromError(w, r, &httpx.FieldError{Field: "/name", Message: "name is required"})
		return
	case "bad_missing_items":
		_ = httpx.WriteJSON(w, http.StatusOK, map[string]any{"wrong_field": []any{}})
		return
	case "bad_ulid":
		_ = httpx.WriteJSON(w, http.StatusOK, map[string]any{
			"items": []map[string]any{{"id": "not-a-valid-ulid", "name": "atlas"}},
		})
		return
	case "bad_status":
		_ = httpx.WriteJSON(w, http.StatusTeapot, map[string]any{"items": []any{}})
		return
	case "bad_content_type":
		w.Header().Set("Content-Type", "text/plain")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte("plain text"))
		return
	case "bad_problem_schema":
		w.Header().Set("Content-Type", httpx.ContentTypeProblemJSON)
		w.WriteHeader(http.StatusNotFound)
		_, _ = w.Write([]byte(`{"type":"about:blank","title":"Not Found","status":404}`))
		return
	}

	buildinfo.WriteHealthHeader(w)
	w.Header().Set("X-RateLimit-Remaining", "59")
	_ = httpx.WriteJSON(w, http.StatusOK, map[string]any{
		"items": []map[string]any{
			{
				"id":   "01J00000000000000000000000",
				"name": "atlas",
			},
		},
	})
}

func (contractTestServer) TestOidcProvider(w http.ResponseWriter, _ *http.Request, _ string, _ gen.TestOidcProviderParams) {
	buildinfo.WriteHealthHeader(w)
	w.Header().Set("X-RateLimit-Remaining", "59")
	_ = httpx.WriteJSON(w, http.StatusOK, map[string]any{
		"id":      "01J00000000000000000000001",
		"idp":     "okta",
		"enabled": true,
	})
}

func (contractTestServer) DeleteBot(w http.ResponseWriter, _ *http.Request, _ string, _ gen.DeleteBotParams) {
	w.WriteHeader(http.StatusNoContent)
}

// TestAC4_CleanCheckoutOpenAPISyncContractHarnessAndBreakingCheck verifies AC-4:
// `make openapi-sync` exits 0 from a clean checkout, every AC maps to a named test,
// the kin-openapi harness validates real responses and catches schema/status/content-type
// violations, `scripts/openapi/breaking.sh` enforces API-Breaking + CR/D governance,
// and NFR-1 has no forbidden telemetry SDKs or hand-written role checks.
func TestAC4_CleanCheckoutOpenAPISyncContractHarnessAndBreakingCheck(t *testing.T) {
	root := repoRoot(t)

	t.Run("kin_openapi_validates_real_responses_and_rejects_drift", func(t *testing.T) {
		h := NewContractHarness(t)

		// Clone spec via fresh load so we can mark specific operations implemented on the test server.
		specPath := filepath.Join(root, "api", "openapi", "hugo.v1.yaml")
		testHarness := NewContractHarnessFromFile(t, specPath)
		testHarness.Doc.Paths.Find("/api/v1/bots").Get.Extensions["x-status"] = "implemented"
		testHarness.Doc.Paths.Find("/api/v1/bots/{botId}").Delete.Extensions["x-status"] = "implemented"
		testHarness.Doc.Paths.Find("/api/v1/oidc-providers/{providerId}:test").Post.Extensions["x-status"] = "implemented"

		router := chi.NewRouter()
		router.Use(httpx.RequestID)
		router.Use(httpx.VersionHeaders)
		gen.MountPlanned(router, contractTestServer{}, gen.WithPlannedSpec(testHarness.Doc))

		// Serve over a real loopback HTTP server to exercise full net/http wire validation.
		srv := httptest.NewServer(router)
		defer srv.Close()

		doLive := func(method, target string, body io.Reader, contentType string) (*http.Request, *http.Response) {
			t.Helper()
			req, err := http.NewRequest(method, srv.URL+target, body)
			if err != nil {
				t.Fatalf("new request: %v", err)
			}
			if contentType != "" {
				req.Header.Set("Content-Type", contentType)
			}
			resp, err := srv.Client().Do(req)
			if err != nil {
				t.Fatalf("http %s %s: %v", method, target, err)
			}
			return req, resp
		}

		// Valid implemented 200 list response.
		req, resp := doLive(http.MethodGet, "/api/v1/bots", nil, "")
		defer resp.Body.Close()
		h.AssertResponseValid(t, req, resp)

		// Valid RFC 9457 application/problem+json error responses from internal/httpx.
		for _, mode := range []string{"unauthorized", "not_found", "validation"} {
			eReq, eResp := doLive(http.MethodGet, "/api/v1/bots?mode="+mode, nil, "")
			h.AssertResponseValid(t, eReq, eResp)
			_ = eResp.Body.Close()
		}

		// Valid colon-action POST route response.
		cReq, cResp := doLive(http.MethodPost, "/api/v1/oidc-providers/01J00000000000000000000001:test", strings.NewReader(`{}`), "application/json")
		h.AssertResponseValid(t, cReq, cResp)
		_ = cResp.Body.Close()

		// Valid 204 No Content DELETE response.
		dReq, dResp := doLive(http.MethodDelete, "/api/v1/bots/01J00000000000000000000000", nil, "")
		h.AssertResponseValid(t, dReq, dResp)
		_ = dResp.Body.Close()

		// Negative responses must be rejected by kin-openapi.
		for _, badMode := range []string{"bad_missing_items", "bad_ulid", "bad_status", "bad_content_type", "bad_problem_schema"} {
			bReq, bResp := doLive(http.MethodGet, "/api/v1/bots?mode="+badMode, nil, "")
			h.AssertResponseInvalid(t, bReq, bResp)
			_ = bResp.Body.Close()
		}
	})

	t.Run("breaking_sh_governance_rules", func(t *testing.T) {
		tmpRepo := t.TempDir()
		scriptPath := filepath.Join(root, "scripts", "openapi", "breaking.sh")

		baseSpec := `openapi: 3.1.0
info:
  title: Breaking Test API
  version: v1
servers:
  - url: https://hugo.localtest.me
paths:
  /api/v1/widgets:
    get:
      operationId: listWidgets
      summary: List widgets
      responses:
        '200':
          description: OK
          content:
            application/json:
              schema:
                type: object
                properties:
                  items:
                    type: array
                    items:
                      type: string
  /api/v1/legacy:
    get:
      operationId: getLegacy
      summary: Legacy endpoint
      responses:
        '200':
          description: OK
          content:
            application/json:
              schema:
                type: object
`
		additiveSpec := baseSpec + `  /api/v1/gadgets:
    get:
      operationId: listGadgets
      summary: List gadgets
      responses:
        '200':
          description: OK
`
		breakingSpec := `openapi: 3.1.0
info:
  title: Breaking Test API
  version: v1
servers:
  - url: https://hugo.localtest.me
paths:
  /api/v1/widgets:
    get:
      operationId: listWidgets
      summary: List widgets
      responses:
        '200':
          description: OK
          content:
            application/json:
              schema:
                type: object
                properties:
                  items:
                    type: array
                    items:
                      type: string
`
		changesHeader := "# CHANGES\n\n| id | request (verbatim) | scope | spec pages | docs | seed | tests | issue |\n| --- | --- | --- | --- | --- | --- | --- | --- |\n"
		decisionsHeader := "# DECISIONS\n\n| id | question | answer | who | date | pages changed |\n| --- | --- | --- | --- | --- | --- |\n"

		writeRel := func(rel, content string) {
			t.Helper()
			abs := filepath.Join(tmpRepo, filepath.FromSlash(rel))
			if err := os.MkdirAll(filepath.Dir(abs), 0o755); err != nil {
				t.Fatalf("mkdir %s: %v", rel, err)
			}
			if err := os.WriteFile(abs, []byte(content), 0o644); err != nil {
				t.Fatalf("write %s: %v", rel, err)
			}
		}

		writeRel("api/openapi/hugo.v1.yaml", baseSpec)
		writeRel("docs/spec/CHANGES.md", changesHeader)
		writeRel("docs/spec/DECISIONS.md", decisionsHeader)

		runCmd(t, tmpRepo, "git", "init", "-q", "-b", "main")
		runCmd(t, tmpRepo, "git", "add", "-A")
		runCmd(t, tmpRepo, "git", "-c", "user.name=hugo-test", "-c", "user.email=test@hugo.test", "-c", "commit.gpgsign=false", "commit", "-q", "-m", "initial base spec")
		runCmd(t, tmpRepo, "git", "checkout", "-q", "-b", "feature/breaking-test")

		runBreaking := func(extraArgs ...string) (string, error) {
			args := append([]string{scriptPath, "--base-ref", "main", "--spec", "api/openapi/hugo.v1.yaml"}, extraArgs...)
			cmd := exec.Command("bash", args...)
			cmd.Dir = tmpRepo
			cmd.Env = cleanMakeEnv()
			out, err := cmd.CombinedOutput()
			return string(out), err
		}

		// 1. Additive non-breaking change passes.
		writeRel("api/openapi/hugo.v1.yaml", additiveSpec)
		if out, err := runBreaking(); err != nil {
			t.Fatalf("expected non-breaking additive change to pass, got %v:\n%s", err, out)
		}

		// 2. Breaking change with neither trailer nor CR/D entry fails naming both.
		writeRel("api/openapi/hugo.v1.yaml", breakingSpec)
		out, err := runBreaking()
		if err == nil {
			t.Fatalf("expected breaking change without trailer or CR/D to fail, got exit 0:\n%s", out)
		}
		if !strings.Contains(out, "API-Breaking:") || !strings.Contains(out, "CR-nnn") {
			t.Errorf("expected output to name both missing API-Breaking trailer and CR-nnn/D-nnn entry, got:\n%s", out)
		}

		// 3. Breaking change with API-Breaking trailer only (no CR/D entry) fails naming CR/D.
		msgFile := filepath.Join(t.TempDir(), "commit-msg.txt")
		if err := os.WriteFile(msgFile, []byte("Remove legacy endpoint\n\nAPI-Breaking: removed deprecated /api/v1/legacy after sunset\n"), 0o644); err != nil {
			t.Fatalf("write commit msg file: %v", err)
		}
		out, err = runBreaking("--commit-msg-file", msgFile)
		if err == nil {
			t.Fatalf("expected breaking change with trailer only (no CR/D) to fail, got exit 0:\n%s", out)
		}
		if !strings.Contains(out, "CR-nnn") {
			t.Errorf("expected failure naming missing CR-nnn/D-nnn entry, got:\n%s", out)
		}

		// 4. Breaking change with CR-001 entry only (no API-Breaking trailer) fails naming trailer.
		writeRel("docs/spec/CHANGES.md", changesHeader+"| CR-001 | remove legacy | api | CICD.md | none | none | contract | - |\n")
		out, err = runBreaking()
		if err == nil {
			t.Fatalf("expected breaking change with CR entry only (no trailer) to fail, got exit 0:\n%s", out)
		}
		if !strings.Contains(out, "API-Breaking:") {
			t.Errorf("expected failure naming missing API-Breaking trailer, got:\n%s", out)
		}

		// 5. Breaking change with BOTH API-Breaking trailer (in commit) AND CR-001 entry passes.
		runCmd(t, tmpRepo, "git", "add", "-A")
		runCmd(t, tmpRepo, "git", "-c", "user.name=hugo-test", "-c", "user.email=test@hugo.test", "-c", "commit.gpgsign=false",
			"commit", "-q", "-m", "Remove legacy route\n\nAPI-Breaking: removed /api/v1/legacy per CR-001")
		if out, err := runBreaking(); err != nil {
			t.Fatalf("expected breaking change with API-Breaking trailer + CR-001 to pass, got %v:\n%s", err, out)
		}

		// 6. Breaking change approved with D-099 in DECISIONS.md instead of CHANGES.md also passes.
		writeRel("docs/spec/CHANGES.md", changesHeader)
		writeRel("docs/spec/DECISIONS.md", decisionsHeader+"| D-099 | Remove legacy? | Yes | test | 2026-12-10 | CICD.md |\n")
		if out, err := runBreaking(); err != nil {
			t.Fatalf("expected breaking change with API-Breaking trailer + D-099 to pass, got %v:\n%s", err, out)
		}
	})

	t.Run("clean_checkout_make_openapi_sync_exits_0", func(t *testing.T) {
		tmpRoot := stageCleanCheckout(t)
		out := runCmd(t, tmpRoot, "make", "--no-print-directory", "openapi-sync")
		if !strings.Contains(out, "openapi routes-diff: OK") {
			t.Errorf("expected routes-diff OK in make openapi-sync output, got:\n%s", out)
		}
		if !strings.Contains(out, "openapi breaking: OK") {
			t.Errorf("expected breaking OK in make openapi-sync output, got:\n%s", out)
		}
		status := strings.TrimSpace(runCmd(t, tmpRoot, "git", "status", "--porcelain"))
		if status != "" {
			t.Errorf("expected clean git status after make openapi-sync, got:\n%s", status)
		}
	})

	t.Run("nfr1_no_forbidden_imports_or_role_checks", func(t *testing.T) {
		forbidden := []string{
			"gopkg.in/DataDog",
			"github.com/DataDog",
			"github.com/prometheus/client_golang",
			"statsd",
			"if role ==",
		}
		dirs := []string{
			filepath.Join(root, "scripts", "openapi"),
			filepath.Join(root, "tests", "contract"),
		}
		for _, dir := range dirs {
			entries, err := os.ReadDir(dir)
			if err != nil {
				t.Fatalf("readdir %s: %v", dir, err)
			}
			for _, e := range entries {
				if e.IsDir() || !strings.HasSuffix(e.Name(), ".go") || strings.HasSuffix(e.Name(), "_test.go") {
					continue
				}
				data, err := os.ReadFile(filepath.Join(dir, e.Name()))
				if err != nil {
					t.Fatalf("read %s: %v", e.Name(), err)
				}
				content := string(data)
				for _, bad := range forbidden {
					if strings.Contains(content, bad) {
						t.Errorf("%s/%s contains forbidden NFR-1 pattern %q", dir, e.Name(), bad)
					}
				}
			}
		}
	})
}

// ============================================================================
// Shared test helpers
// ============================================================================

func repoRoot(t testing.TB) string {
	t.Helper()
	wd, err := os.Getwd()
	if err != nil {
		t.Fatalf("getwd: %v", err)
	}
	root := filepath.Clean(filepath.Join(wd, "..", ".."))
	if _, err := os.Stat(filepath.Join(root, "Makefile")); err != nil {
		t.Fatalf("expected Makefile at repo root %s: %v", root, err)
	}
	return root
}

func cleanMakeEnv() []string {
	blocked := map[string]struct{}{
		"MAKEFLAGS":     {},
		"MFLAGS":        {},
		"MAKEOVERRIDES": {},
		"MAKELEVEL":     {},
		"GIT_DIR":       {},
		"GIT_WORK_TREE": {},
	}
	env := os.Environ()
	out := make([]string, 0, len(env))
	for _, kv := range env {
		key, _, _ := strings.Cut(kv, "=")
		if _, skip := blocked[key]; skip {
			continue
		}
		out = append(out, kv)
	}
	return out
}

func runCmd(t testing.TB, dir, name string, args ...string) string {
	t.Helper()
	cmd := exec.Command(name, args...)
	cmd.Dir = dir
	cmd.Env = cleanMakeEnv()
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("%s %s (in %s) failed: %v\n%s", name, strings.Join(args, " "), dir, err, out)
	}
	return string(out)
}

func copyFile(t testing.TB, src, dst string) {
	t.Helper()
	info, err := os.Lstat(src)
	if err != nil {
		if os.IsNotExist(err) {
			return
		}
		t.Fatalf("lstat %s: %v", src, err)
	}
	if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
		t.Fatalf("mkdir %s: %v", filepath.Dir(dst), err)
	}
	if info.Mode()&os.ModeSymlink != 0 {
		target, err := os.Readlink(src)
		if err != nil {
			t.Fatalf("readlink %s: %v", src, err)
		}
		if err := os.Symlink(target, dst); err != nil {
			t.Fatalf("symlink %s -> %s: %v", dst, target, err)
		}
		return
	}
	if info.IsDir() {
		return
	}
	in, err := os.Open(src)
	if err != nil {
		t.Fatalf("open %s: %v", src, err)
	}
	defer in.Close()
	out, err := os.OpenFile(dst, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, info.Mode().Perm())
	if err != nil {
		t.Fatalf("create %s: %v", dst, err)
	}
	if _, err := io.Copy(out, in); err != nil {
		_ = out.Close()
		t.Fatalf("copy %s -> %s: %v", src, dst, err)
	}
	if err := out.Close(); err != nil {
		t.Fatalf("close %s: %v", dst, err)
	}
}

func copyDir(t testing.TB, src, dst string) {
	t.Helper()
	err := filepath.WalkDir(src, func(p string, d fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		rel, err := filepath.Rel(src, p)
		if err != nil {
			return err
		}
		if rel == "." || d.IsDir() {
			return nil
		}
		copyFile(t, p, filepath.Join(dst, rel))
		return nil
	})
	if err != nil {
		t.Fatalf("copyDir %s -> %s: %v", src, dst, err)
	}
}

func stageCleanCheckout(t testing.TB) string {
	t.Helper()
	srcRoot := repoRoot(t)
	tmpRoot := t.TempDir()

	cmd := exec.Command("git", "-C", srcRoot, "ls-files", "--cached", "--others", "--exclude-standard", "-z")
	out, err := cmd.Output()
	if err != nil || len(out) == 0 {
		t.Fatalf("git ls-files in %s failed: %v", srcRoot, err)
	}
	seen := make(map[string]struct{})
	for _, entry := range bytes.Split(out, []byte{0}) {
		if len(entry) == 0 {
			continue
		}
		rel := string(entry)
		if _, dup := seen[rel]; dup {
			continue
		}
		seen[rel] = struct{}{}
		copyFile(t, filepath.Join(srcRoot, filepath.FromSlash(rel)), filepath.Join(tmpRoot, filepath.FromSlash(rel)))
	}

	runCmd(t, tmpRoot, "git", "init", "-q", "-b", "main")
	runCmd(t, tmpRoot, "git", "add", "-A")
	runCmd(t, tmpRoot, "git",
		"-c", "user.name=hugo-test",
		"-c", "user.email=test@hugo.test",
		"-c", "commit.gpgsign=false",
		"commit", "-q", "-m", "stage clean checkout",
	)
	return tmpRoot
}

func extensionString(ext map[string]any, key string) string {
	if ext == nil {
		return ""
	}
	v, ok := ext[key]
	if !ok || v == nil {
		return ""
	}
	switch s := v.(type) {
	case string:
		return s
	case json.RawMessage:
		var out string
		if err := json.Unmarshal(s, &out); err == nil {
			return out
		}
		return strings.Trim(string(s), `"`)
	default:
		return fmt.Sprint(s)
	}
}
