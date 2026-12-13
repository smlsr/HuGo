package api

import (
	"context"
	"crypto/sha1" //nolint:gosec // RFC 6455 Sec-WebSocket-Accept handshake test
	"encoding/base64"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/getkin/kin-openapi/openapi3"
	apigen "github.com/hugo-ai/hugo/api/gen"
	"github.com/hugo-ai/hugo/cmd/hugo-fakes/idp"
	"github.com/hugo-ai/hugo/tests/harness/report"
)

func repoRoot(t *testing.T) string {
	t.Helper()
	_, file, _, ok := runtime.Caller(0)
	if !ok {
		t.Fatal("cannot resolve caller path")
	}
	return filepath.Clean(filepath.Join(filepath.Dir(file), "..", "..", ".."))
}

func TestLoadCasesRealOperationsYAML(t *testing.T) {
	root := repoRoot(t)
	casesDir := filepath.Join(root, "tests", "plan", "cases", "api")
	usersFile := filepath.Join(root, "fixtures", "data", "idp", "users.yaml")

	specs, err := LoadCases(casesDir)
	if err != nil {
		t.Fatalf("LoadCases(%q) error: %v", casesDir, err)
	}
	if len(specs) < 10 {
		t.Fatalf("expected >= 10 operation specs from operations.yaml, got %d", len(specs))
	}

	// Verify YAML anchor/alias resolution populated allow lists (e.g. *id001).
	foundAllow := false
	foundDeny := false
	foundCrossTenant := false
	for _, s := range specs {
		if len(s.Allow) > 0 {
			foundAllow = true
		}
		if len(s.Deny) > 0 {
			foundDeny = true
		}
		if s.CrossTenant == "404" {
			foundCrossTenant = true
		}
	}
	if !foundAllow || !foundDeny || !foundCrossTenant {
		t.Fatalf("expected operations.yaml to contain allow (%v), deny (%v), and cross_tenant=404 (%v)", foundAllow, foundDeny, foundCrossTenant)
	}

	expanded, err := ExpandCases(specs, usersFile, "", "")
	if err != nil {
		t.Fatalf("ExpandCases error: %v", err)
	}
	if len(expanded) <= len(specs) {
		t.Fatalf("expected expanded matrix cases (%d) > raw specs (%d)", len(expanded), len(specs))
	}

	// Confirm persona resolution mapped roles to real seeded emails.
	seenAcmeOwner := false
	seenGlobexOwner := false
	for _, c := range expanded {
		if c.Persona == "owner@acme.test" {
			seenAcmeOwner = true
		}
		if c.Persona == "owner@globex.test" && strings.Contains(c.ID, ":cross-tenant:") {
			seenGlobexOwner = true
		}
	}
	if !seenAcmeOwner || !seenGlobexOwner {
		t.Fatalf("expected expanded cases to resolve owner@acme.test (%v) and cross-tenant owner@globex.test (%v)", seenAcmeOwner, seenGlobexOwner)
	}
}

func TestLoadCasesListWithComments(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "sample.yaml")
	content := `# Leading comment before sequence
- id: health-check
  method: get
  path: /healthz
  expected_status: 200
`
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatalf("write sample yaml: %v", err)
	}

	specs, err := LoadCases(dir)
	if err != nil {
		t.Fatalf("LoadCases error: %v", err)
	}
	if len(specs) != 1 {
		t.Fatalf("expected 1 case, got %d", len(specs))
	}
	if specs[0].ID != "health-check" || specs[0].Method != http.MethodGet || specs[0].Path != "/healthz" {
		t.Fatalf("unexpected parsed spec: %+v", specs[0])
	}
}

func TestExpandCasesAreaAndShard(t *testing.T) {
	specs := []CaseSpec{
		{ID: "c1", Method: "GET", Path: "/api/v1/bots", Area: "bots", ExpectedStatus: 200},
		{ID: "c2", Method: "GET", Path: "/api/v1/bots/{botId}", Area: "bots", ExpectedStatus: 200},
		{ID: "c3", Method: "GET", Path: "/api/v1/audit", Area: "audit", Tags: []string{"bots"}, ExpectedStatus: 200},
		{ID: "c4", Method: "GET", Path: "/api/v1/healthz", Area: "health", ExpectedStatus: 200},
	}

	botsOnly, err := ExpandCases(specs, "", "bots", "")
	if err != nil {
		t.Fatalf("ExpandCases area=bots error: %v", err)
	}
	if len(botsOnly) != 3 {
		t.Fatalf("expected 3 cases matching area/tag bots, got %d", len(botsOnly))
	}

	// Verify sharding partitions all 4 cases cleanly with zero overlap.
	seen := make(map[string]bool)
	for i := 1; i <= 3; i++ {
		part, err := ExpandCases(specs, "", "", string(rune('0'+i))+"/3")
		if err != nil {
			t.Fatalf("ExpandCases shard %d/3 error: %v", i, err)
		}
		for _, c := range part {
			if seen[c.ID] {
				t.Fatalf("duplicate case %q across shards", c.ID)
			}
			seen[c.ID] = true
		}
	}
	if len(seen) != 4 {
		t.Fatalf("expected all 4 cases across 3 shards, got %d", len(seen))
	}

	if _, err := ParseShard("0/2"); err == nil {
		t.Fatal("expected error for shard 0/2")
	}
	if _, err := ParseShard("3/2"); err == nil {
		t.Fatal("expected error for shard 3/2")
	}
	if _, err := ParseShard("bad"); err == nil {
		t.Fatal("expected error for invalid shard")
	}
}

func TestRunExpandedAuthSchemaAndFailures(t *testing.T) {
	root := repoRoot(t)
	usersFile := filepath.Join(root, "fixtures", "data", "idp", "users.yaml")

	var gotAuthHeader string
	var gotCustomHeader string
	var gotQuery string
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/v1/healthz":
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(map[string]any{
				"status":          "ok",
				"service":         "hugo-api",
				"mode":            "local",
				"checkedAt":       "2026-12-11T05:00:00Z",
				"version":         "0.1.0.1.abc1234",
				"allUp":           true,
				"allVersionMatch": true,
				"totalServices":   1,
				"upServices":      1,
				"matchedServices": 1,
				"services":        []any{},
				"runnerd":         []any{},
			})
		case "/api/v1/bots":
			gotAuthHeader = r.Header.Get("Authorization")
			gotCustomHeader = r.Header.Get("X-Verify-Test")
			gotQuery = r.URL.Query().Get("limit")
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(map[string]any{
				"items": []any{},
			})
		case "/api/v1/bad-schema":
			w.Header().Set("Content-Type", "application/json")
			// Missing required FleetReport fields when validated against getFleetHealth.
			_ = json.NewEncoder(w).Encode(map[string]any{
				"unexpected": true,
			})
		case "/api/v1/planned":
			w.WriteHeader(http.StatusNotImplemented)
		case "/api/v1/broken":
			w.WriteHeader(http.StatusInternalServerError)
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()

	dir := t.TempDir()
	casesYAML := `cases:
  - id: health-pass
    operationId: getFleetHealth
    method: GET
    path: /api/v1/healthz
    expected_status: 200
    expected_json:
      status: ok
      service: hugo-api
      allUp: true
    validate_schema: true
  - id: bots-owner-pass
    method: GET
    path: /api/v1/bots
    persona: owner@acme.test
    headers:
      X-Verify-Test: yes
    query:
      limit: "5"
    expected_status: 200
    expected_json:
      items: []
    validate_schema: false
  - id: schema-fail
    operationId: getFleetHealth
    method: GET
    path: /api/v1/bad-schema
    persona: admin@acme.test
    expected_status: 200
    validate_schema: true
  - id: planned-skip
    method: GET
    path: /api/v1/planned
    expected_status: 200
    allow_planned: true
  - id: explicit-skip
    method: GET
    path: /api/v1/broken
    skip: true
    skip_reason: deferred
  - id: status-fail
    method: GET
    path: /api/v1/broken
    persona: viewer@acme.test
    expected_status: 200
`
	if err := os.WriteFile(filepath.Join(dir, "cases.yaml"), []byte(casesYAML), 0o644); err != nil {
		t.Fatalf("write cases yaml: %v", err)
	}

	insecure := true
	res, err := Run(context.Background(), RunnerOptions{
		BaseURL:            srv.URL,
		Env:                "local",
		CasesDir:           dir,
		UsersFile:          usersFile,
		WorkDir:            t.TempDir(),
		InsecureSkipVerify: &insecure,
	})
	if err != nil {
		t.Fatalf("Run error: %v", err)
	}

	if res.Passed {
		t.Fatal("expected overall RunResult.Passed == false")
	}
	if res.Total != 6 || res.PassCnt != 2 || res.FailCnt != 2 || res.SkipCnt != 2 {
		t.Fatalf("unexpected counts: total=%d pass=%d fail=%d skip=%d", res.Total, res.PassCnt, res.FailCnt, res.SkipCnt)
	}
	if !strings.HasPrefix(gotAuthHeader, "Bearer eyJ") {
		t.Fatalf("expected EdDSA JWT Bearer token to be attached, got %q", gotAuthHeader)
	}
	if gotCustomHeader != "yes" || gotQuery != "5" {
		t.Fatalf("expected custom header and query param forwarded, got header=%q query=%q", gotCustomHeader, gotQuery)
	}

	byID := make(map[string]CaseResult, len(res.Cases))
	for _, c := range res.Cases {
		byID[c.ID] = c
	}
	if byID["health-pass"].Status != string(report.StatusPass) {
		t.Fatalf("expected health-pass to pass, got %+v", byID["health-pass"])
	}
	if byID["schema-fail"].Status != string(report.StatusFail) || len(byID["schema-fail"].SchemaErrors) == 0 {
		t.Fatalf("expected schema-fail to fail OpenAPI validation, got %+v", byID["schema-fail"])
	}
	if byID["planned-skip"].Status != string(report.StatusSkip) {
		t.Fatalf("expected planned-skip to be skipped, got %+v", byID["planned-skip"])
	}
	if byID["status-fail"].Status != string(report.StatusFail) || byID["status-fail"].Persona != "viewer@acme.test" {
		t.Fatalf("expected status-fail with persona viewer@acme.test, got %+v", byID["status-fail"])
	}

	repCases := res.ToReportCases()
	if len(repCases) != 6 {
		t.Fatalf("expected 6 report cases, got %d", len(repCases))
	}
	for _, rc := range repCases {
		if strings.Contains(rc.Error, "eyJ") {
			t.Fatalf("report error leaked token: %q", rc.Error)
		}
	}
}

func TestRunSmokeChecksWithRealFakeIDP(t *testing.T) {
	root := repoRoot(t)
	idpHandler, err := idp.NewHandlerFromDir(filepath.Join(root, "fixtures", "data", "idp"))
	if err != nil {
		t.Fatalf("NewHandlerFromDir: %v", err)
	}

	mux := http.NewServeMux()
	mux.HandleFunc("/_ready/ingress", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"status":"ok"}`))
	})
	mux.Handle("/fake/idp/", http.StripPrefix("/fake/idp", idpHandler))

	srv := httptest.NewTLSServer(mux)
	defer srv.Close()

	insecure := true
	cases := RunSmokeChecks(context.Background(), srv.URL, "local", &insecure, srv.Client())
	if len(cases) != 2 {
		t.Fatalf("expected 2 smoke checks, got %d", len(cases))
	}
	for _, c := range cases {
		if c.Status != report.StatusPass {
			t.Fatalf("smoke check %s failed: %s", c.ID, c.Error)
		}
	}
}

func TestStrictOpenAPIResponseValidation(t *testing.T) {
	// Build a minimal OpenAPI 3.1 spec with:
	// - GET /api/v1/items: documents 200 application/json (required object) only
	// - DELETE /api/v1/items/{id}: documents 204 with empty content only
	itemSchema := openapi3.NewObjectSchema().
		WithProperty("id", openapi3.NewStringSchema()).
		WithRequired([]string{"id"})
	spec := &openapi3.T{
		OpenAPI: "3.1.0",
		Paths:   openapi3.NewPaths(),
	}
	spec.Paths.Set("/api/v1/items", &openapi3.PathItem{
		Get: &openapi3.Operation{
			OperationID: "listItems",
			Responses: openapi3.NewResponses(
				openapi3.WithStatus(200, &openapi3.ResponseRef{
					Value: openapi3.NewResponse().
						WithDescription("OK").
						WithJSONSchema(itemSchema),
				}),
			),
		},
	})
	spec.Paths.Set("/api/v1/items/{id}", &openapi3.PathItem{
		Delete: &openapi3.Operation{
			OperationID: "deleteItem",
			Responses: openapi3.NewResponses(
				openapi3.WithStatus(204, &openapi3.ResponseRef{
					Value: openapi3.NewResponse().WithDescription("No Content"),
				}),
			),
		},
	})

	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Query().Get("mode") {
		case "html":
			w.Header().Set("Content-Type", "text/html; charset=utf-8")
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte("<!doctype html><html><body>SPA fallback</body></html>"))
		case "text":
			w.Header().Set("Content-Type", "text/plain")
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte("plain text"))
		case "empty200":
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusOK)
		case "noct":
			w.Header()["Content-Type"] = nil
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte(`{"id":"1"}`))
		case "undoc201":
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusCreated)
			_, _ = w.Write([]byte(`{"id":"1"}`))
		case "ok204":
			w.WriteHeader(http.StatusNoContent)
		case "body204":
			w.WriteHeader(http.StatusNoContent)
			_, _ = w.Write([]byte("unexpected"))
		default:
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte(`{"id":"1"}`))
		}
	}))
	defer srv.Close()

	cases := []ExpandedCase{
		{ID: "spa-html-fallback", OperationID: "listItems", Method: "GET", PathTemplate: "/api/v1/items", Query: map[string]string{"mode": "html"}, Expected2xx: true, ValidateSchema: true},
		{ID: "plain-text", OperationID: "listItems", Method: "GET", PathTemplate: "/api/v1/items", Query: map[string]string{"mode": "text"}, Expected2xx: true, ValidateSchema: true},
		{ID: "empty-200", OperationID: "listItems", Method: "GET", PathTemplate: "/api/v1/items", Query: map[string]string{"mode": "empty200"}, Expected2xx: true, ValidateSchema: true},
		{ID: "undocumented-201", OperationID: "listItems", Method: "GET", PathTemplate: "/api/v1/items", Query: map[string]string{"mode": "undoc201"}, Expected2xx: true, ValidateSchema: true},
		{ID: "valid-200", OperationID: "listItems", Method: "GET", PathTemplate: "/api/v1/items", Query: map[string]string{"mode": "ok"}, Expected2xx: true, ValidateSchema: true},
		{ID: "valid-204-empty", OperationID: "deleteItem", Method: "DELETE", PathTemplate: "/api/v1/items/{id}", Query: map[string]string{"mode": "ok204"}, ExpectedStatuses: []int{204}, ValidateSchema: true},
	}

	insecure := true
	res, err := RunExpanded(context.Background(), cases, RunnerOptions{
		BaseURL:            srv.URL,
		Env:                "local",
		OpenAPISpec:        spec,
		InsecureSkipVerify: &insecure,
		HTTPClient:         srv.Client(),
	})
	if err != nil {
		t.Fatalf("RunExpanded error: %v", err)
	}

	byID := make(map[string]CaseResult, len(res.Cases))
	for _, c := range res.Cases {
		byID[c.ID] = c
	}

	for _, wantFail := range []struct {
		id         string
		substrHint string
	}{
		{"spa-html-fallback", `unexpected Content-Type "text/html"`},
		{"plain-text", `unexpected Content-Type "text/plain"`},
		{"empty-200", "empty response body"},
		{"undocumented-201", "HTTP status 201 is not documented"},
	} {
		got := byID[wantFail.id]
		if got.Status != string(report.StatusFail) {
			t.Fatalf("case %s: expected FAIL, got %+v", wantFail.id, got)
		}
		joined := strings.Join(got.SchemaErrors, "; ")
		if !strings.Contains(joined, wantFail.substrHint) {
			t.Fatalf("case %s: expected schema error containing %q, got %q", wantFail.id, wantFail.substrHint, joined)
		}
	}

	for _, wantPass := range []string{"valid-200", "valid-204-empty"} {
		if byID[wantPass].Status != string(report.StatusPass) {
			t.Fatalf("case %s: expected PASS, got %+v", wantPass, byID[wantPass])
		}
	}

	// Verify direct validateAgainstOpenAPI rejects missing Content-Type and non-empty 204 body.
	if errs := validateAgainstOpenAPI(spec, cases[4], 200, "", []byte(`{"id":"1"}`)); len(errs) == 0 || !strings.Contains(errs[0], "missing Content-Type") {
		t.Fatalf("expected missing Content-Type error, got %v", errs)
	}
	if errs := validateAgainstOpenAPI(spec, cases[5], 204, "", []byte("not empty")); len(errs) == 0 || !strings.Contains(errs[0], "must not include a response body") {
		t.Fatalf("expected non-empty 204 error, got %v", errs)
	}
}

func TestSynthesizeRequestBodiesAndAllPathParams(t *testing.T) {
	root := repoRoot(t)
	spec, err := apigen.GetSpec()
	if err != nil {
		t.Fatalf("GetSpec: %v", err)
	}

	// 1. Every path parameter in api/openapi and operations.yaml must exist in builtinPathParams.
	ops, err := LoadCasesFile(filepath.Join(root, "tests", "plan", "cases", "api", "operations.yaml"))
	if err != nil {
		t.Fatalf("LoadCasesFile(operations.yaml): %v", err)
	}
	checkedParams := make(map[string]bool)
	checkTemplate := func(tmpl string) {
		for _, match := range pathParamPattern.FindAllStringSubmatch(tmpl, -1) {
			name := match[1]
			checkedParams[name] = true
			if v, ok := builtinPathParams[name]; !ok || v == "" {
				t.Errorf("path parameter {%s} in %q is missing from builtinPathParams", name, tmpl)
			}
		}
	}
	for _, opSpec := range ops {
		checkTemplate(opSpec.Path)
	}
	for p := range spec.Paths.Map() {
		checkTemplate(p)
	}
	if len(checkedParams) < 26 {
		t.Fatalf("expected >= 26 OpenAPI path parameters verified, got %d", len(checkedParams))
	}

	// 2. Every OpenAPI operation declaring a JSON requestBody must synthesize a schema-valid body.
	synthCount := 0
	for pathStr, pathItem := range spec.Paths.Map() {
		if pathItem == nil {
			continue
		}
		for method, op := range pathItem.Operations() {
			if op == nil || op.RequestBody == nil || op.RequestBody.Value == nil {
				continue
			}
			body, ct, ok := SynthesizeRequestBody(op, method)
			if !ok {
				t.Errorf("expected synthesized request body for %s %s (%s)", method, pathStr, op.OperationID)
				continue
			}
			synthCount++
			if !isJSONContentType(ct) {
				t.Errorf("expected JSON content type for %s %s, got %q", method, pathStr, ct)
			}
			media := op.RequestBody.Value.Content.Get(ct)
			if media != nil && media.Schema != nil && media.Schema.Value != nil {
				raw, err := json.Marshal(body)
				if err != nil {
					t.Errorf("marshal synthesized body for %s %s: %v", method, pathStr, err)
					continue
				}
				var decoded any
				if err := json.Unmarshal(raw, &decoded); err != nil {
					t.Errorf("unmarshal synthesized body for %s %s: %v", method, pathStr, err)
					continue
				}
				if err := media.Schema.Value.VisitJSON(decoded, openapi3.EnableJSONSchema2020()); err != nil {
					t.Errorf("synthesized body for %s %s (%s) failed OpenAPI schema validation: %v", method, pathStr, op.OperationID, err)
				}
			}
		}
	}
	if synthCount < 80 {
		t.Fatalf("expected >= 80 OpenAPI requestBody operations validated, got %d", synthCount)
	}

	// 3. Complex schema synthesis (required fields, enum, formats, min/max, ULID pattern, allOf, oneOf).
	minVal := 10.0
	maxVal := 100.0
	complexSchema := &openapi3.Schema{
		Type:     &openapi3.Types{"object"},
		Required: []string{"id", "email", "role", "count", "tags", "nested", "choice"},
		Properties: openapi3.Schemas{
			"id": &openapi3.SchemaRef{Value: &openapi3.Schema{
				Type:    &openapi3.Types{"string"},
				Pattern: `^[0-9A-HJKMNP-TV-Z]{26}$`,
			}},
			"email": &openapi3.SchemaRef{Value: &openapi3.Schema{
				Type:   &openapi3.Types{"string"},
				Format: "email",
			}},
			"role": &openapi3.SchemaRef{Value: &openapi3.Schema{
				Type: &openapi3.Types{"string"},
				Enum: []any{"admin", "member"},
			}},
			"count": &openapi3.SchemaRef{Value: &openapi3.Schema{
				Type:         &openapi3.Types{"integer"},
				ExclusiveMin: openapi3.ExclusiveBound{Value: &minVal},
				Max:          &maxVal,
			}},
			"tags": &openapi3.SchemaRef{Value: &openapi3.Schema{
				Type:     &openapi3.Types{"array"},
				MinItems: 2,
				Items: &openapi3.SchemaRef{Value: &openapi3.Schema{
					Type:      &openapi3.Types{"string"},
					MinLength: 6,
				}},
			}},
			"nested": &openapi3.SchemaRef{Value: &openapi3.Schema{
				AllOf: openapi3.SchemaRefs{
					{Value: openapi3.NewObjectSchema().WithProperty("a", openapi3.NewStringSchema()).WithRequired([]string{"a"})},
					{Value: openapi3.NewObjectSchema().WithProperty("b", openapi3.NewBoolSchema()).WithRequired([]string{"b"})},
				},
			}},
			"choice": &openapi3.SchemaRef{Value: &openapi3.Schema{
				OneOf: openapi3.SchemaRefs{
					{Value: &openapi3.Schema{Type: &openapi3.Types{"null"}}},
					{Value: &openapi3.Schema{Type: &openapi3.Types{"string"}, Format: "uuid"}},
				},
			}},
		},
	}
	complexOp := &openapi3.Operation{
		OperationID: "complexPost",
		RequestBody: &openapi3.RequestBodyRef{
			Value: &openapi3.RequestBody{
				Required: true,
				Content: openapi3.Content{
					"application/scim+json": &openapi3.MediaType{
						Schema: &openapi3.SchemaRef{Value: complexSchema},
					},
				},
			},
		},
	}
	synthVal, synthCT, ok := SynthesizeRequestBody(complexOp, http.MethodPost)
	if !ok || synthCT != "application/scim+json" {
		t.Fatalf("unexpected complex synthesis: ok=%v ct=%q", ok, synthCT)
	}
	rawComplex, err := json.Marshal(synthVal)
	if err != nil {
		t.Fatalf("marshal complex synth: %v", err)
	}
	var decodedComplex any
	if err := json.Unmarshal(rawComplex, &decodedComplex); err != nil {
		t.Fatalf("unmarshal complex synth: %v", err)
	}
	if err := complexSchema.VisitJSON(decodedComplex, openapi3.EnableJSONSchema2020()); err != nil {
		t.Fatalf("complex synthesized body failed VisitJSON: %v (body=%s)", err, string(rawComplex))
	}

	// 4. Verify live matrix POST request sends valid JSON + Content-Type (never 0-byte EOF).
	var gotBody []byte
	var gotCT string
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotCT = r.Header.Get("Content-Type")
		gotBody, _ = io.ReadAll(r.Body)
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{}`))
	}))
	defer srv.Close()

	insecure := true
	res, err := RunExpanded(context.Background(), []ExpandedCase{
		{
			ID:             "createBot:allow:owner",
			OperationID:    "createBot",
			Method:         http.MethodPost,
			PathTemplate:   "/api/v1/bots",
			Persona:        "owner@acme.test",
			Account:        "acme",
			Expected2xx:    true,
			ValidateSchema: true,
		},
	}, RunnerOptions{
		BaseURL:            srv.URL,
		Env:                "local",
		WorkDir:            t.TempDir(),
		InsecureSkipVerify: &insecure,
		HTTPClient:         srv.Client(),
	})
	if err != nil {
		t.Fatalf("RunExpanded matrix POST error: %v", err)
	}
	if !res.Passed {
		t.Fatalf("expected matrix POST to pass, got %+v", res.Cases)
	}
	if !strings.HasPrefix(gotCT, "application/json") {
		t.Fatalf("expected application/json Content-Type on synthesized matrix POST, got %q", gotCT)
	}
	var sent any
	if err := json.Unmarshal(gotBody, &sent); err != nil {
		t.Fatalf("expected valid JSON body on synthesized matrix POST, got %q (%v)", string(gotBody), err)
	}
}

func TestWebSocket101OperationsHandshakeAndDeny(t *testing.T) {
	spec, err := apigen.GetSpec()
	if err != nil {
		t.Fatalf("GetSpec: %v", err)
	}

	// Verify all four WebSocket operations in api/openapi are detected as 101-only.
	for _, opID := range []string{"openEventStream", "openComputerScreen", "openComputerTerminal", "openTunnel"} {
		op := findOpenAPIOperation(spec, opID, http.MethodGet, "")
		if op == nil {
			t.Fatalf("expected OpenAPI operation %q to exist", opID)
		}
		if !operationOnlySuccessIs101(op) {
			t.Fatalf("expected operation %q to be detected as 101-only success", opID)
		}
	}

	const wsGUID = "258EAFA5-E914-47DA-95CA-C5AB0DC85B11"
	hijackClosed := make(chan struct{}, 2)

	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		// Verify RFC 6455 WebSocket upgrade headers are attached on every request to a 101 op.
		if !strings.EqualFold(r.Header.Get("Upgrade"), "websocket") ||
			!strings.Contains(strings.ToLower(r.Header.Get("Connection")), "upgrade") ||
			r.Header.Get("Sec-WebSocket-Version") != "13" {
			w.Header().Set("Content-Type", "application/problem+json")
			w.WriteHeader(http.StatusBadRequest)
			_, _ = w.Write([]byte(`{"type":"about:blank","title":"Missing WebSocket Upgrade Headers","status":400,"code":"invalid_request"}`))
			return
		}
		wsKey := r.Header.Get("Sec-WebSocket-Key")
		rawKey, keyErr := base64.StdEncoding.DecodeString(wsKey)
		if keyErr != nil || len(rawKey) != 16 {
			w.Header().Set("Content-Type", "application/problem+json")
			w.WriteHeader(http.StatusBadRequest)
			_, _ = w.Write([]byte(`{"type":"about:blank","title":"Invalid Sec-WebSocket-Key","status":400,"code":"invalid_request"}`))
			return
		}

		switch r.URL.Query().Get("mode") {
		case "deny403":
			w.Header().Set("Content-Type", "application/problem+json")
			w.WriteHeader(http.StatusForbidden)
			_, _ = w.Write([]byte(`{"type":"about:blank","title":"Forbidden","status":403,"code":"forbidden"}`))
			return
		case "deny401":
			w.Header().Set("Content-Type", "application/problem+json")
			w.WriteHeader(http.StatusUnauthorized)
			_, _ = w.Write([]byte(`{"type":"about:blank","title":"Unauthorized","status":401,"code":"invalid_credentials"}`))
			return
		case "bad200":
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte(`{"unexpected":true}`))
			return
		}

		hj, ok := w.(http.Hijacker)
		if !ok {
			http.Error(w, "hijacking not supported", http.StatusInternalServerError)
			return
		}
		conn, buf, err := hj.Hijack()
		if err != nil {
			return
		}

		sum := sha1.Sum([]byte(wsKey + wsGUID)) //nolint:gosec // RFC 6455 §1.3 Sec-WebSocket-Accept
		accept := base64.StdEncoding.EncodeToString(sum[:])
		_, _ = buf.WriteString("HTTP/1.1 101 Switching Protocols\r\n")
		_, _ = buf.WriteString("Upgrade: websocket\r\n")
		_, _ = buf.WriteString("Connection: Upgrade\r\n")
		_, _ = buf.WriteString("Sec-WebSocket-Accept: " + accept + "\r\n\r\n")
		_ = buf.Flush()

		// Keep the upgraded TCP connection open until the client closes it;
		// if the runner called io.ReadAll(resp.Body) it would block until Timeout.
		go func() {
			defer conn.Close()
			_ = conn.SetReadDeadline(time.Now().Add(5 * time.Second))
			var tmp [16]byte
			for {
				if _, err := conn.Read(tmp[:]); err != nil {
					break
				}
			}
			hijackClosed <- struct{}{}
		}()
	}))
	defer srv.Close()

	cases := []ExpandedCase{
		{
			ID:             "openEventStream:allow:owner",
			OperationID:    "openEventStream",
			Method:         http.MethodGet,
			PathTemplate:   "/api/v1/events",
			Persona:        "owner@acme.test",
			Account:        "acme",
			Expected2xx:    true,
			ValidateSchema: true,
		},
		{
			ID:               "openEventStream:deny:approver",
			OperationID:      "openEventStream",
			Method:           http.MethodGet,
			PathTemplate:     "/api/v1/events",
			Query:            map[string]string{"mode": "deny403"},
			Persona:          "approver@acme.test",
			Account:          "acme",
			ExpectedStatuses: []int{http.StatusForbidden},
			ValidateSchema:   true,
		},
		{
			ID:               "openEventStream:deny:anonymous",
			OperationID:      "openEventStream",
			Method:           http.MethodGet,
			PathTemplate:     "/api/v1/events",
			Query:            map[string]string{"mode": "deny401"},
			ExpectedStatuses: []int{http.StatusUnauthorized},
			ValidateSchema:   true,
		},
		{
			ID:             "openEventStream:wrong-200",
			OperationID:    "openEventStream",
			Method:         http.MethodGet,
			PathTemplate:   "/api/v1/events",
			Query:          map[string]string{"mode": "bad200"},
			Persona:        "owner@acme.test",
			Account:        "acme",
			Expected2xx:    true,
			ValidateSchema: true,
		},
	}

	insecure := true
	start := time.Now()
	res, err := RunExpanded(context.Background(), cases, RunnerOptions{
		BaseURL:            srv.URL,
		Env:                "local",
		OpenAPISpec:        spec,
		WorkDir:            t.TempDir(),
		Timeout:            3 * time.Second,
		InsecureSkipVerify: &insecure,
		HTTPClient:         srv.Client(),
	})
	elapsed := time.Since(start)
	if err != nil {
		t.Fatalf("RunExpanded WebSocket error: %v", err)
	}
	if elapsed > 1*time.Second {
		t.Fatalf("expected 101 WebSocket handshake to return immediately without hanging, took %s", elapsed)
	}

	byID := make(map[string]CaseResult, len(res.Cases))
	for _, c := range res.Cases {
		byID[c.ID] = c
	}

	allowRes := byID["openEventStream:allow:owner"]
	if allowRes.Status != string(report.StatusPass) || allowRes.ActualStatus != http.StatusSwitchingProtocols {
		t.Fatalf("expected openEventStream allow to PASS with 101, got %+v", allowRes)
	}
	if allowRes.DurationMS >= 500 {
		t.Fatalf("expected 101 allow case duration < 500ms, got %dms", allowRes.DurationMS)
	}

	select {
	case <-hijackClosed:
	case <-time.After(1 * time.Second):
		t.Fatal("expected upgraded 101 connection to be closed promptly by API runner")
	}

	if got := byID["openEventStream:deny:approver"]; got.Status != string(report.StatusPass) || got.ActualStatus != http.StatusForbidden {
		t.Fatalf("expected openEventStream 403 deny to PASS, got %+v", got)
	}
	if got := byID["openEventStream:deny:anonymous"]; got.Status != string(report.StatusPass) || got.ActualStatus != http.StatusUnauthorized {
		t.Fatalf("expected openEventStream 401 deny to PASS, got %+v", got)
	}
	if got := byID["openEventStream:wrong-200"]; got.Status != string(report.StatusFail) || !strings.Contains(got.Error, "expected 101") {
		t.Fatalf("expected 200 on 101-only op to FAIL with expected 101, got %+v", got)
	}
}

func TestAreaFilteringMatchesEveryOpenAPITag(t *testing.T) {
	root := repoRoot(t)
	spec, err := apigen.GetSpec()
	if err != nil {
		t.Fatalf("GetSpec: %v", err)
	}
	ops, err := LoadCasesFile(filepath.Join(root, "tests", "plan", "cases", "api", "operations.yaml"))
	if err != nil {
		t.Fatalf("LoadCasesFile(operations.yaml): %v", err)
	}
	usersFile := filepath.Join(root, "fixtures", "data", "idp", "users.yaml")

	// Collect every OpenAPI tag -> expected set of operationIds.
	tagOps := make(map[string]map[string]bool)
	for _, pathItem := range spec.Paths.Map() {
		if pathItem == nil {
			continue
		}
		for _, op := range pathItem.Operations() {
			if op == nil || op.OperationID == "" {
				continue
			}
			for _, tag := range op.Tags {
				norm := strings.ToLower(strings.TrimSpace(tag))
				if norm == "" {
					continue
				}
				if tagOps[norm] == nil {
					tagOps[norm] = make(map[string]bool)
				}
				tagOps[norm][strings.ToLower(op.OperationID)] = true
			}
		}
	}
	if len(tagOps) < 30 {
		t.Fatalf("expected >= 30 OpenAPI tags in hugo.v1.yaml, got %d", len(tagOps))
	}

	for tag, wantOpIDs := range tagOps {
		for _, query := range []string{tag, strings.ToUpper(tag)} {
			expanded, unshardedTotal, err := ExpandCasesWithSpec(ops, spec, usersFile, query, "")
			if err != nil {
				t.Fatalf("ExpandCasesWithSpec(area=%q): %v", query, err)
			}
			if unshardedTotal == 0 || len(expanded) == 0 {
				t.Fatalf("AREA=%q matched 0 cases (expected %d operations)", query, len(wantOpIDs))
			}

			gotOpIDs := make(map[string]bool)
			for _, c := range expanded {
				gotOpIDs[strings.ToLower(c.OperationID)] = true
				hasTag := false
				for _, ct := range c.Tags {
					if strings.EqualFold(ct, tag) {
						hasTag = true
						break
					}
				}
				if !hasTag {
					t.Errorf("case %s matched AREA=%q but is missing tag %q in Tags=%v", c.ID, query, tag, c.Tags)
				}
			}

			for wantID := range wantOpIDs {
				if !gotOpIDs[wantID] {
					t.Errorf("AREA=%q missed OpenAPI operation %q", query, wantID)
				}
			}
			for gotID := range gotOpIDs {
				if !wantOpIDs[gotID] {
					t.Errorf("AREA=%q unexpectedly matched operation %q", query, gotID)
				}
			}
		}
	}
}

func TestBugbot6_PlatformImplementedOperationsProvidePayloads(t *testing.T) {
	root := repoRoot(t)
	spec, err := apigen.GetSpec()
	if err != nil {
		t.Fatalf("GetSpec: %v", err)
	}
	ops, err := LoadCasesFile(filepath.Join(root, "tests", "plan", "cases", "api", "operations.yaml"))
	if err != nil {
		t.Fatalf("LoadCasesFile(operations.yaml): %v", err)
	}
	byOpID := make(map[string]CaseSpec, len(ops))
	for _, c := range ops {
		byOpID[strings.ToLower(strings.TrimSpace(c.OperationID))] = c
	}

	checked := 0
	for _, pathItem := range spec.Paths.Map() {
		if pathItem == nil {
			continue
		}
		for _, op := range pathItem.Operations() {
			if op == nil || op.OperationID == "" {
				continue
			}
			isPlatform := false
			for _, tag := range op.Tags {
				if strings.EqualFold(strings.TrimSpace(tag), "platform") {
					isPlatform = true
					break
				}
			}
			if !isPlatform {
				continue
			}
			statusRaw, _ := op.Extensions["x-status"].(string)
			if !strings.EqualFold(strings.TrimSpace(statusRaw), "implemented") {
				continue
			}
			checked++
			specCase, ok := byOpID[strings.ToLower(strings.TrimSpace(op.OperationID))]
			if !ok {
				t.Errorf("implemented platform operation %q missing from operations.yaml", op.OperationID)
				continue
			}
			for _, paramRef := range op.Parameters {
				if paramRef == nil || paramRef.Value == nil {
					continue
				}
				p := paramRef.Value
				if p.In == "query" && p.Required {
					if strings.TrimSpace(specCase.Query[p.Name]) == "" {
						t.Errorf("operations.yaml entry %q missing required query param %q", op.OperationID, p.Name)
					}
				}
			}
			if op.RequestBody != nil && op.RequestBody.Value != nil && op.RequestBody.Value.Required {
				if specCase.Body == nil {
					t.Errorf("operations.yaml entry %q missing required request body", op.OperationID)
				}
			}
			if strings.EqualFold(op.OperationID, "removePlatformAdmin") && specCase.PathParams["adminId"] == "plat-admin-1" {
				t.Errorf("operations.yaml removePlatformAdmin must not target primary operator plat-admin-1")
			}
		}
	}
	if checked < 17 {
		t.Fatalf("expected >= 17 implemented platform operations, checked %d", checked)
	}
}

func TestCR022_PasswordOperationsNonMutatingAndFullRoleMatrix(t *testing.T) {
	root := repoRoot(t)
	spec, err := apigen.GetSpec()
	if err != nil {
		t.Fatalf("GetSpec: %v", err)
	}
	ops, err := LoadCasesFile(filepath.Join(root, "tests", "plan", "cases", "api", "operations.yaml"))
	if err != nil {
		t.Fatalf("LoadCasesFile(operations.yaml): %v", err)
	}

	var pwSpecs []CaseSpec
	for _, c := range ops {
		if c.OperationID == "passwordLogin" || c.OperationID == "changeMyPassword" {
			pwSpecs = append(pwSpecs, c)
		}
	}
	if len(pwSpecs) != 2 {
		t.Fatalf("expected both passwordLogin and changeMyPassword in operations.yaml, found %d", len(pwSpecs))
	}

	usersFile := filepath.Join(root, "fixtures", "data", "idp", "users.yaml")
	expanded, _, err := ExpandCasesWithSpec(pwSpecs, spec, usersFile, "", "")
	if err != nil {
		t.Fatalf("ExpandCasesWithSpec: %v", err)
	}

	gotCases := make(map[string]ExpandedCase, len(expanded))
	for _, c := range expanded {
		gotCases[c.ID] = c
	}

	loginCase, ok := gotCases["passwordLogin:allow:anonymous"]
	if !ok {
		t.Fatalf("missing passwordLogin:allow:anonymous case")
	}
	if loginCase.Body == nil || loginCase.Expected2xx || len(loginCase.ExpectedStatuses) != 1 || loginCase.ExpectedStatuses[0] != http.StatusUnauthorized {
		t.Fatalf("passwordLogin case must send explicit body and expect [401], got body=%#v expected2xx=%v statuses=%v",
			loginCase.Body, loginCase.Expected2xx, loginCase.ExpectedStatuses)
	}

	for _, role := range []string{"owner", "admin", "member", "viewer", "approver", "operator"} {
		id := "changeMyPassword:allow:" + role
		c, ok := gotCases[id]
		if !ok {
			t.Fatalf("missing %s case", id)
		}
		if c.Body == nil || c.Expected2xx || len(c.ExpectedStatuses) != 1 || c.ExpectedStatuses[0] != http.StatusUnprocessableEntity {
			t.Fatalf("%s must send non-mutating short new_password and expect [422], got body=%#v expected2xx=%v statuses=%v",
				id, c.Body, c.Expected2xx, c.ExpectedStatuses)
		}
	}
	anonDeny, ok := gotCases["changeMyPassword:deny:anonymous"]
	if !ok {
		t.Fatalf("missing changeMyPassword:deny:anonymous case")
	}
	if len(anonDeny.ExpectedStatuses) != 1 || anonDeny.ExpectedStatuses[0] != http.StatusUnauthorized {
		t.Fatalf("changeMyPassword:deny:anonymous expected [401], got %v", anonDeny.ExpectedStatuses)
	}

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodPost && r.URL.Path == "/api/v1/auth/password/login":
			w.Header().Set("Content-Type", "application/problem+json")
			w.WriteHeader(http.StatusUnauthorized)
			_, _ = w.Write([]byte(`{"type":"about:blank","title":"Unauthorized","status":401,"code":"invalid_credentials","detail":"invalid credentials"}`))
		case r.Method == http.MethodPut && r.URL.Path == "/api/v1/me/password":
			if strings.TrimSpace(r.Header.Get("Authorization")) == "" {
				w.Header().Set("Content-Type", "application/problem+json")
				w.WriteHeader(http.StatusUnauthorized)
				_, _ = w.Write([]byte(`{"type":"about:blank","title":"Unauthorized","status":401,"code":"invalid_credentials","detail":"authentication required"}`))
				return
			}
			w.Header().Set("Content-Type", "application/problem+json")
			w.WriteHeader(http.StatusUnprocessableEntity)
			_, _ = w.Write([]byte(`{"type":"about:blank","title":"Unprocessable Entity","status":422,"code":"validation_failed","detail":"new_password must be at least 12 characters","pointer":"/new_password"}`))
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()

	res, err := RunExpanded(context.Background(), expanded, RunnerOptions{
		BaseURL:     srv.URL,
		Env:         "local",
		HTTPClient:  srv.Client(),
		OpenAPISpec: spec,
		TokenMintFunc: func(email, account string) (string, error) {
			return "test-tok-" + email + "-" + account, nil
		},
	})
	if err != nil {
		t.Fatalf("RunExpanded: %v", err)
	}
	if !res.Passed || res.FailCnt != 0 || res.PassCnt != 8 {
		t.Fatalf("expected all 8 password cases to pass OpenAPI schema validation, got passed=%v pass=%d fail=%d cases=%+v",
			res.Passed, res.PassCnt, res.FailCnt, res.Cases)
	}
}
