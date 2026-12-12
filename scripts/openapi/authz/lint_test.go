package main

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/hugo-ai/hugo/api/gen"
)

func repoRoot(t *testing.T) string {
	t.Helper()
	wd, err := os.Getwd()
	if err != nil {
		t.Fatalf("getwd: %v", err)
	}
	dir := wd
	for {
		if _, err := os.Stat(filepath.Join(dir, "go.mod")); err == nil {
			return dir
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			t.Fatalf("could not locate repo root from %s", wd)
		}
		dir = parent
	}
}

func loadRepoMatrix(t *testing.T) *PolicyMatrix {
	t.Helper()
	root := repoRoot(t)
	m, err := LoadMatrix(filepath.Join(root, "config", "casbin", "policy.csv"))
	if err != nil {
		t.Fatalf("LoadMatrix(config/casbin/policy.csv): %v", err)
	}
	return m
}

// AC-1: Given the seeded document, when the lint runs, then it passes and the
// generated table has one entry per protected operation.
func TestAUTH_XAUTHZ_LINT_AC1_SeededDocumentPassesAndGeneratesTable(t *testing.T) {
	root := repoRoot(t)
	specPath := filepath.Join(root, "api", "openapi", "hugo.v1.yaml")
	internalSpecPath := filepath.Join(root, "api", "openapi", "internal.yaml")
	policyPath := filepath.Join(root, "config", "casbin", "policy.csv")

	matrix, err := LoadMatrix(policyPath)
	if err != nil {
		t.Fatalf("LoadMatrix: %v", err)
	}

	primaryDoc, err := LoadOpenAPISpec(specPath)
	if err != nil {
		t.Fatalf("LoadOpenAPISpec(hugo.v1.yaml): %v", err)
	}
	internalDoc, err := LoadOpenAPISpec(internalSpecPath)
	if err != nil {
		t.Fatalf("LoadOpenAPISpec(internal.yaml): %v", err)
	}

	primaryRes, err := LintSpec(primaryDoc, matrix)
	if err != nil {
		t.Fatalf("LintSpec(hugo.v1.yaml): %v", err)
	}
	if !primaryRes.OK() {
		t.Fatalf("expected 0 violations on seeded hugo.v1.yaml, got %d:\n%v", len(primaryRes.Violations), primaryRes.Violations)
	}

	allRes, err := LintDocuments([]NamedSpec{
		{Name: "api/openapi/hugo.v1.yaml", Doc: primaryDoc},
		{Name: "api/openapi/internal.yaml", Doc: internalDoc},
	}, matrix)
	if err != nil {
		t.Fatalf("LintDocuments: %v", err)
	}
	if !allRes.OK() {
		t.Fatalf("expected 0 violations across seeded specs, got %d:\n%v", len(allRes.Violations), allRes.Violations)
	}

	if len(primaryRes.Protected) == 0 {
		t.Fatal("expected non-empty protected operations in seeded hugo.v1.yaml")
	}
	if len(gen.OperationAuthzTable) != len(primaryRes.Protected) {
		t.Fatalf("gen.OperationAuthzTable has %d entries, want %d (one per protected operation)",
			len(gen.OperationAuthzTable), len(primaryRes.Protected))
	}
	if len(gen.PublicOperationAuthzTable) != len(primaryRes.Public) {
		t.Fatalf("gen.PublicOperationAuthzTable has %d entries, want %d (one per public operation)",
			len(gen.PublicOperationAuthzTable), len(primaryRes.Public))
	}

	for _, want := range primaryRes.Protected {
		got, ok := gen.LookupOperationAuthz(want.OperationID)
		if !ok {
			t.Fatalf("gen.LookupOperationAuthz(%q) missing", want.OperationID)
		}
		if got.Obj != want.Obj || got.Act != want.Act || got.Method != want.Method || got.Path != want.Path {
			t.Fatalf("gen.OperationAuthzTable[%q] = %+v, want %+v", want.OperationID, got, want)
		}
		if gen.IsPublicOperation(want.OperationID) {
			t.Fatalf("protected operation %q must not be reported as public", want.OperationID)
		}
		byRoute, ok := gen.LookupRouteAuthz(strings.ToLower(want.Method), want.Path)
		if !ok || byRoute != got {
			t.Fatalf("gen.LookupRouteAuthz(%q, %q) = (%+v, %v), want (%+v, true)",
				want.Method, want.Path, byRoute, ok, got)
		}
	}

	for _, pub := range primaryRes.Public {
		if !gen.IsPublicOperation(pub.OperationID) {
			t.Fatalf("public operation %q missing from gen.PublicOperationAuthzTable", pub.OperationID)
		}
		if !gen.IsPublicRoute(strings.ToLower(pub.Method), pub.Path) {
			t.Fatalf("public route %s %s missing from gen.IsPublicRoute", pub.Method, pub.Path)
		}
		if _, ok := gen.LookupOperationAuthz(pub.OperationID); ok {
			t.Fatalf("public operation %q must not appear in gen.OperationAuthzTable", pub.OperationID)
		}
	}

	// Verify committed api/gen/authz.gen.go matches generator output byte-for-byte.
	wantBytes, err := FormatAuthzGo(primaryRes, "gen", "api/openapi/hugo.v1.yaml", "config/casbin/policy.csv")
	if err != nil {
		t.Fatalf("FormatAuthzGo: %v", err)
	}
	gotBytes, err := os.ReadFile(filepath.Join(root, "api", "gen", "authz.gen.go"))
	if err != nil {
		t.Fatalf("read api/gen/authz.gen.go: %v", err)
	}
	if !bytes.Equal(gotBytes, wantBytes) {
		t.Fatalf("api/gen/authz.gen.go is out of date with generator output (run make gen-authz)")
	}
}

// AC-2: Given an operation with obj `bots` (not in the matrix), when it runs,
// then it fails naming the operation.
func TestAUTH_XAUTHZ_LINT_AC2_UnknownObjFailsNamingOperation(t *testing.T) {
	matrix := loadRepoMatrix(t)

	specYAML := `openapi: 3.1.0
info:
  title: Fixture API
  version: v1
components:
  securitySchemes:
    session:
      type: http
      scheme: bearer
paths:
  /api/v1/bots:
    get:
      operationId: listBotsWithBadObj
      security:
        - session: []
      x-authz:
        obj: bots
        act: read
      responses:
        '200':
          description: OK
`
	doc, err := LoadOpenAPISpecData([]byte(specYAML))
	if err != nil {
		t.Fatalf("LoadOpenAPISpecData: %v", err)
	}

	res, err := LintSpec(doc, matrix)
	if err != nil {
		t.Fatalf("LintSpec: %v", err)
	}
	if res.OK() {
		t.Fatal("expected lint to fail for obj 'bots' not in matrix, but it passed")
	}
	if len(res.Violations) != 1 {
		t.Fatalf("expected 1 violation, got %d: %v", len(res.Violations), res.Violations)
	}
	msg := res.Violations[0].String()
	if !strings.Contains(msg, "listBotsWithBadObj") {
		t.Fatalf("expected violation to name operation 'listBotsWithBadObj', got: %s", msg)
	}
	if !strings.Contains(msg, `"bots"`) {
		t.Fatalf("expected violation to name offending obj \"bots\", got: %s", msg)
	}

	// Verify CLI also exits 1 naming the operation and refuses to write output on gen.
	tmpDir := t.TempDir()
	badSpecPath := filepath.Join(tmpDir, "bad.yaml")
	if err := os.WriteFile(badSpecPath, []byte(specYAML), 0o644); err != nil {
		t.Fatalf("write fixture spec: %v", err)
	}
	outPath := filepath.Join(tmpDir, "authz.gen.go")
	policyPath := filepath.Join(repoRoot(t), "config", "casbin", "policy.csv")

	var stdout, stderr bytes.Buffer
	code := runCLI([]string{
		"gen",
		"-spec", badSpecPath,
		"-internal-spec", "",
		"-policy", policyPath,
		"-out", outPath,
	}, &stdout, &stderr)
	if code == 0 {
		t.Fatalf("expected non-zero CLI exit code for unknown obj 'bots', got 0 (stdout=%s)", stdout.String())
	}
	if !strings.Contains(stderr.String(), "listBotsWithBadObj") {
		t.Fatalf("expected CLI stderr to name operation 'listBotsWithBadObj', got: %s", stderr.String())
	}
	if _, err := os.Stat(outPath); !os.IsNotExist(err) {
		t.Fatalf("expected gen not to write %s when lint fails", outPath)
	}
}

// AC-3: Fixture coverage for every failure mode, CLI lint/gen execution, and
// clean `go test ./scripts/openapi/authz/...` execution.
func TestAUTH_XAUTHZ_LINT_AC3_FailureFixturesAndCLI(t *testing.T) {
	matrix := loadRepoMatrix(t)

	fixtures := []struct {
		name         string
		specYAML     string
		wantContains []string
	}{
		{
			name: "missing_x_authz_on_protected_operation",
			specYAML: `openapi: 3.1.0
info: { title: Fixture, version: v1 }
components:
  securitySchemes:
    session: { type: http, scheme: bearer }
paths:
  /api/v1/bots:
    get:
      operationId: listBotsMissingAuthz
      security:
        - session: []
      responses:
        '200': { description: OK }
`,
			wantContains: []string{"listBotsMissingAuthz", "missing x-authz"},
		},
		{
			name: "unknown_act_for_known_obj",
			specYAML: `openapi: 3.1.0
info: { title: Fixture, version: v1 }
components:
  securitySchemes:
    session: { type: http, scheme: bearer }
paths:
  /api/v1/bots:
    post:
      operationId: launchBot
      security:
        - session: []
      x-authz:
        obj: bot
        act: fly
      responses:
        '200': { description: OK }
`,
			wantContains: []string{"launchBot", `"bot"`, `"fly"`, "not in policy matrix"},
		},
		{
			name: "missing_security_declaration",
			specYAML: `openapi: 3.1.0
info: { title: Fixture, version: v1 }
paths:
  /api/v1/bots:
    get:
      operationId: openBotEndpoint
      x-authz:
        obj: bot
        act: read
      responses:
        '200': { description: OK }
`,
			wantContains: []string{"openBotEndpoint", "missing security declaration"},
		},
		{
			name: "empty_security_requirement_object",
			specYAML: `openapi: 3.1.0
info: { title: Fixture, version: v1 }
components:
  securitySchemes:
    session: { type: http, scheme: bearer }
paths:
  /api/v1/bots:
    get:
      operationId: anonymousBotEndpoint
      security:
        - session: []
        - {}
      x-authz:
        obj: bot
        act: read
      responses:
        '200': { description: OK }
`,
			wantContains: []string{"anonymousBotEndpoint", "empty requirement {}"},
		},
		{
			name: "public_operation_missing_public_reason",
			specYAML: `openapi: 3.1.0
info: { title: Fixture, version: v1 }
paths:
  /api/v1/healthz:
    get:
      operationId: publicNoReason
      security: []
      responses:
        '200': { description: OK }
`,
			wantContains: []string{"publicNoReason", "x-public-reason"},
		},
		{
			name: "public_operation_whitespace_public_reason",
			specYAML: `openapi: 3.1.0
info: { title: Fixture, version: v1 }
paths:
  /api/v1/healthz:
    get:
      operationId: publicBlankReason
      security: []
      x-public-reason: "   "
      responses:
        '200': { description: OK }
`,
			wantContains: []string{"publicBlankReason", "x-public-reason"},
		},
		{
			name: "public_operation_with_x_authz",
			specYAML: `openapi: 3.1.0
info: { title: Fixture, version: v1 }
paths:
  /api/v1/healthz:
    get:
      operationId: publicWithAuthz
      security: []
      x-public-reason: status page must work logged out
      x-authz:
        obj: bot
        act: read
      responses:
        '200': { description: OK }
`,
			wantContains: []string{"publicWithAuthz", "must not declare x-authz"},
		},
		{
			name: "protected_operation_with_x_public_reason",
			specYAML: `openapi: 3.1.0
info: { title: Fixture, version: v1 }
components:
  securitySchemes:
    session: { type: http, scheme: bearer }
paths:
  /api/v1/bots:
    get:
      operationId: protectedWithPublicReason
      security:
        - session: []
      x-public-reason: not actually public
      x-authz:
        obj: bot
        act: read
      responses:
        '200': { description: OK }
`,
			wantContains: []string{"protectedWithPublicReason", "must not declare x-public-reason"},
		},
		{
			name: "invalid_x_authz_missing_act",
			specYAML: `openapi: 3.1.0
info: { title: Fixture, version: v1 }
components:
  securitySchemes:
    session: { type: http, scheme: bearer }
paths:
  /api/v1/bots:
    get:
      operationId: missingActOp
      security:
        - session: []
      x-authz:
        obj: bot
      responses:
        '200': { description: OK }
`,
			wantContains: []string{"missingActOp", "missing act"},
		},
		{
			name: "invalid_x_authz_unexpected_key",
			specYAML: `openapi: 3.1.0
info: { title: Fixture, version: v1 }
components:
  securitySchemes:
    session: { type: http, scheme: bearer }
paths:
  /api/v1/bots:
    get:
      operationId: extraKeyOp
      security:
        - session: []
      x-authz:
        obj: bot
        act: read
        role: admin
      responses:
        '200': { description: OK }
`,
			wantContains: []string{"extraKeyOp", `unexpected key "role"`},
		},
		{
			name: "invalid_x_authz_non_object",
			specYAML: `openapi: 3.1.0
info: { title: Fixture, version: v1 }
components:
  securitySchemes:
    session: { type: http, scheme: bearer }
paths:
  /api/v1/bots:
    get:
      operationId: stringAuthzOp
      security:
        - session: []
      x-authz: "bot:read"
      responses:
        '200': { description: OK }
`,
			wantContains: []string{"stringAuthzOp", "expected object {obj, act}"},
		},
		{
			name: "missing_operation_id",
			specYAML: `openapi: 3.1.0
info: { title: Fixture, version: v1 }
paths:
  /api/v1/healthz:
    get:
      security: []
      x-public-reason: liveness
      responses:
        '200': { description: OK }
`,
			wantContains: []string{"missing operationId", "GET /api/v1/healthz"},
		},
	}

	for _, tc := range fixtures {
		t.Run(tc.name, func(t *testing.T) {
			doc, err := LoadOpenAPISpecData([]byte(tc.specYAML))
			if err != nil {
				t.Fatalf("LoadOpenAPISpecData: %v", err)
			}
			res, err := LintSpec(doc, matrix)
			if err != nil {
				t.Fatalf("LintSpec: %v", err)
			}
			if res.OK() {
				t.Fatalf("expected lint failure for fixture %s, got 0 violations", tc.name)
			}
			var combined strings.Builder
			for _, v := range res.Violations {
				combined.WriteString(v.String())
				combined.WriteByte('\n')
			}
			for _, want := range tc.wantContains {
				if !strings.Contains(combined.String(), want) {
					t.Errorf("violations %q missing expected substring %q", combined.String(), want)
				}
			}
		})
	}

	t.Run("cross_spec_duplicate_operation_id", func(t *testing.T) {
		doc1, err := LoadOpenAPISpecData([]byte(`openapi: 3.1.0
info: { title: Spec 1, version: v1 }
components:
  securitySchemes:
    session: { type: http, scheme: bearer }
paths:
  /api/v1/bots:
    get:
      operationId: dupOp
      security:
        - session: []
      x-authz:
        obj: bot
        act: read
      responses:
        '200': { description: OK }
`))
		if err != nil {
			t.Fatalf("LoadOpenAPISpecData(doc1): %v", err)
		}
		doc2, err := LoadOpenAPISpecData([]byte(`openapi: 3.1.0
info: { title: Spec 2, version: v1 }
paths:
  /healthz:
    get:
      operationId: dupOp
      security: []
      x-public-reason: liveness
      responses:
        '200': { description: OK }
`))
		if err != nil {
			t.Fatalf("LoadOpenAPISpecData(doc2): %v", err)
		}
		res, err := LintDocuments([]NamedSpec{
			{Name: "spec1.yaml", Doc: doc1},
			{Name: "spec2.yaml", Doc: doc2},
		}, matrix)
		if err != nil {
			t.Fatalf("LintDocuments: %v", err)
		}
		if res.OK() {
			t.Fatal("expected duplicate operationId across specs to fail")
		}
		if !strings.Contains(res.Violations[0].String(), "duplicate operationId") || !strings.Contains(res.Violations[0].String(), "dupOp") {
			t.Fatalf("unexpected violation: %s", res.Violations[0].String())
		}
	})

	t.Run("cli_lint_and_gen_roundtrip", func(t *testing.T) {
		root := repoRoot(t)
		specPath := filepath.Join(root, "api", "openapi", "hugo.v1.yaml")
		internalPath := filepath.Join(root, "api", "openapi", "internal.yaml")
		policyPath := filepath.Join(root, "config", "casbin", "policy.csv")

		var stdout, stderr bytes.Buffer
		if code := runCLI([]string{
			"lint",
			"-spec", specPath,
			"-internal-spec", internalPath,
			"-policy", policyPath,
		}, &stdout, &stderr); code != 0 {
			t.Fatalf("CLI lint exited %d: stderr=%s", code, stderr.String())
		}
		if !strings.Contains(stdout.String(), "openapi x-authz lint: OK") {
			t.Fatalf("unexpected lint stdout: %s", stdout.String())
		}

		tmpOut := filepath.Join(t.TempDir(), "authz.gen.go")
		stdout.Reset()
		stderr.Reset()
		if code := runCLI([]string{
			"gen",
			"-spec", specPath,
			"-internal-spec", internalPath,
			"-policy", policyPath,
			"-out", tmpOut,
		}, &stdout, &stderr); code != 0 {
			t.Fatalf("CLI gen exited %d: stderr=%s", code, stderr.String())
		}
		if !strings.Contains(stdout.String(), "openapi x-authz gen: wrote") {
			t.Fatalf("unexpected gen stdout: %s", stdout.String())
		}
		generated, err := os.ReadFile(tmpOut)
		if err != nil {
			t.Fatalf("read generated file: %v", err)
		}
		if !strings.Contains(string(generated), "var OperationAuthzTable = map[string]OperationAuthz{") {
			t.Fatalf("generated file missing OperationAuthzTable declaration")
		}

		stdout.Reset()
		stderr.Reset()
		if code := runCLI([]string{"bogus"}, &stdout, &stderr); code != 2 {
			t.Fatalf("expected exit code 2 for unknown subcommand, got %d", code)
		}
	})

	t.Run("format_refuses_violations", func(t *testing.T) {
		bad := &LintResult{
			Violations: []Violation{{OperationID: "badOp", Method: "GET", Path: "/x", Message: "boom"}},
		}
		if _, err := FormatAuthzGo(bad, "gen"); err == nil {
			t.Fatal("expected FormatAuthzGo to refuse LintResult with violations")
		}
		if _, err := FormatAuthzGo(nil, "gen"); err == nil {
			t.Fatal("expected FormatAuthzGo to refuse nil LintResult")
		}
	})
}
