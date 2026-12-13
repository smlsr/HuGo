package main

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	apigen "github.com/hugo-ai/hugo/api/gen"
)

func repoRootForTest(t *testing.T) string {
	t.Helper()
	_, file, _, ok := runtime.Caller(0)
	if !ok {
		t.Fatal("cannot resolve test caller path")
	}
	return filepath.Clean(filepath.Join(filepath.Dir(file), "..", "..", ".."))
}

func writeFixtureSpec(t *testing.T, dir string, includePlanned bool) string {
	t.Helper()
	creditsStatus := "implemented"
	if includePlanned {
		creditsStatus = "planned"
	}
	spec := `openapi: 3.1.0
info:
  title: HuGo Test API
  version: 0.1.0
paths:
  /api/v1/bots:
    get:
      operationId: listBots
      x-status: implemented
      x-ticket: BOT-API
      responses:
        '200':
          description: OK
          content:
            application/json:
              schema:
                type: object
                required: [items]
                properties:
                  items:
                    type: array
                    items:
                      type: object
        '401':
          description: Unauthorized
          content:
            application/problem+json:
              schema:
                type: object
        '403':
          description: Forbidden
          content:
            application/problem+json:
              schema:
                type: object
  /api/v1/bots/{botId}:
    get:
      operationId: getBot
      x-status: implemented
      x-ticket: BOT-API
      parameters:
        - name: botId
          in: path
          required: true
          schema:
            type: string
      responses:
        '200':
          description: OK
          content:
            application/json:
              schema:
                type: object
                required: [id, name]
                properties:
                  id:
                    type: string
                  name:
                    type: string
        '403':
          description: Forbidden
          content:
            application/problem+json:
              schema:
                type: object
        '404':
          description: Not Found
          content:
            application/problem+json:
              schema:
                type: object
  /api/v1/credits:
    get:
      operationId: listCredits
      x-status: ` + creditsStatus + `
      x-ticket: INFER-CREDITS
      responses:
        '200':
          description: OK
          content:
            application/json:
              schema:
                type: object
                required: [balance]
                properties:
                  balance:
                    type: integer
        '403':
          description: Forbidden
          content:
            application/problem+json:
              schema:
                type: object
`
	p := filepath.Join(dir, "hugo.v1.yaml")
	if err := os.WriteFile(p, []byte(spec), 0o644); err != nil {
		t.Fatalf("write fixture spec: %v", err)
	}
	return p
}

func writeFixtureCases(t *testing.T, dir string, content string) string {
	t.Helper()
	casesDir := filepath.Join(dir, "cases")
	if err := os.MkdirAll(casesDir, 0o755); err != nil {
		t.Fatalf("mkdir casesDir: %v", err)
	}
	if err := os.WriteFile(filepath.Join(casesDir, "operations.yaml"), []byte(content), 0o644); err != nil {
		t.Fatalf("write fixture cases: %v", err)
	}
	return casesDir
}

const fullFixtureCasesYAML = `cases:
  - operationId: listBots
    method: GET
    path: /api/v1/bots
    allow: [owner]
    deny: [anonymous]
  - operationId: getBot
    method: GET
    path: /api/v1/bots/{botId}
    allow: [owner]
    deny: [viewer]
    cross_tenant: "404"
  - operationId: listCredits
    method: GET
    path: /api/v1/credits
    allow: [owner]
    deny: [viewer]
`

func mockSeededIngress(t *testing.T, creditsMode, botMode string) *httptest.Server {
	t.Helper()
	return httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		auth := r.Header.Get("Authorization")
		switch r.URL.Path {
		case "/api/v1/bots":
			if auth == "" {
				w.Header().Set("Content-Type", apigen.ProblemContentType)
				w.WriteHeader(http.StatusUnauthorized)
				_, _ = w.Write([]byte(`{"type":"about:blank","title":"Unauthorized","status":401,"code":"invalid_credentials"}`))
				return
			}
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"items":[{"id":"atlas"}]}`))
		case "/api/v1/bots/atlas":
			if botMode == "bare501" {
				w.WriteHeader(http.StatusNotImplemented)
				return
			}
			if strings.Contains(auth, "globex") {
				w.Header().Set("Content-Type", apigen.ProblemContentType)
				w.WriteHeader(http.StatusNotFound)
				_, _ = w.Write([]byte(`{"type":"about:blank","title":"Not Found","status":404,"code":"not_found"}`))
				return
			}
			if strings.Contains(auth, "viewer") {
				w.Header().Set("Content-Type", apigen.ProblemContentType)
				w.WriteHeader(http.StatusForbidden)
				_, _ = w.Write([]byte(`{"type":"about:blank","title":"Forbidden","status":403,"code":"forbidden"}`))
				return
			}
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"id":"atlas","name":"Atlas"}`))
		case "/api/v1/credits":
			if creditsMode == "problem501" {
				apigen.WriteNotImplemented(w, r, apigen.PlannedOperation{
					OperationID: "listCredits",
					Method:      http.MethodGet,
					Path:        "/api/v1/credits",
					Status:      apigen.StatusPlanned,
					Ticket:      "INFER-CREDITS",
				})
				return
			}
			if strings.Contains(auth, "viewer") {
				w.Header().Set("Content-Type", apigen.ProblemContentType)
				w.WriteHeader(http.StatusForbidden)
				_, _ = w.Write([]byte(`{"type":"about:blank","title":"Forbidden","status":403,"code":"forbidden"}`))
				return
			}
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"balance":1000}`))
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
}

func fakeTokenMint(email, account string) (string, error) {
	return "tok-" + account + "-" + strings.Split(email, "@")[0], nil
}

func passingMatrixRunner(_ context.Context, cfg Config) MatrixReport {
	return MatrixReport{
		OK:         true,
		Package:    cfg.MatrixPackage,
		Command:    "go test -race -count=1 " + cfg.MatrixPackage,
		ExitCode:   0,
		DurationMS: 12,
		Summary:    "ok github.com/hugo-ai/hugo/internal/authz/matrix 0.012s",
	}
}

func TestAC1_ZeroPlannedAndAllContractCasesPass(t *testing.T) {
	root := repoRootForTest(t)
	dir := t.TempDir()
	specPath := writeFixtureSpec(t, dir, false)
	casesDir := writeFixtureCases(t, dir, fullFixtureCasesYAML)
	outPath := filepath.Join(dir, "gates", "G-API.json")
	srv := mockSeededIngress(t, "ok", "ok")
	defer srv.Close()

	var logBuf bytes.Buffer
	rep, err := Run(context.Background(), Config{
		RepoRoot:      root,
		BaseURL:       srv.URL,
		Env:           "local",
		SpecPath:      specPath,
		CasesDir:      casesDir,
		UsersFile:     filepath.Join(root, "fixtures", "data", "idp", "users.yaml"),
		OutPath:       outPath,
		Version:       "0.1.0.190.4ec9fcc71",
		Commit:        "4ec9fcc7103ba92c200e8b838233dc5bcba70c15",
		HTTPClient:    srv.Client(),
		TokenMintFunc: fakeTokenMint,
		MatrixRunner:  passingMatrixRunner,
		LogJSON:       true,
		LogWriter:     &logBuf,
		Now:           func() time.Time { return time.Date(2026, 12, 13, 3, 0, 0, 0, time.UTC) },
	})
	if err != nil {
		t.Fatalf("Run returned error: %v", err)
	}
	if !rep.OK || rep.Status != "pass" {
		t.Fatalf("expected Gate G-API PASS, got ok=%v status=%q failures=%+v", rep.OK, rep.Status, rep.Failures)
	}
	if !rep.Planned.OK || rep.Planned.PlannedOperations != 0 || rep.Planned.TotalOperations != 3 {
		t.Fatalf("unexpected planned report: %+v", rep.Planned)
	}
	if !rep.Contracts.OK || rep.Contracts.Total != 7 || rep.Contracts.Passed != 7 || rep.Contracts.Failed != 0 || rep.Contracts.Skipped != 0 {
		t.Fatalf("unexpected contracts report: %+v", rep.Contracts)
	}
	if len(rep.Contracts.NotImplemented) != 0 || len(rep.Contracts.UncoveredOperations) != 0 {
		t.Fatalf("expected 0 notImplemented and 0 uncovered, got %+v / %+v", rep.Contracts.NotImplemented, rep.Contracts.UncoveredOperations)
	}
	if !rep.PolicyMatrix.OK {
		t.Fatalf("expected policyMatrix OK, got %+v", rep.PolicyMatrix)
	}

	raw, err := os.ReadFile(outPath)
	if err != nil {
		t.Fatalf("read gates/G-API.json: %v", err)
	}
	var disk Report
	if err := json.Unmarshal(raw, &disk); err != nil {
		t.Fatalf("unmarshal gates/G-API.json: %v", err)
	}
	if disk.Gate != "G-API" || disk.Ticket != "G-API" || !disk.OK || disk.Status != "pass" || disk.CheckedAt != "2026-12-13T03:00:00Z" {
		t.Fatalf("unexpected on-disk G-API.json: %+v", disk)
	}

	var logEntry map[string]any
	if err := json.Unmarshal(bytes.TrimSpace(logBuf.Bytes()), &logEntry); err != nil {
		t.Fatalf("unmarshal structured log %q: %v", logBuf.String(), err)
	}
	for _, field := range []string{"ts", "level", "msg", "service", "version", "commit", "trace_id", "span_id", "account_id", "bot_id", "run_id", "outcome"} {
		v, ok := logEntry[field]
		if !ok || strings.TrimSpace(toString(v)) == "" {
			t.Errorf("structured log missing required field %q: %s", field, logBuf.String())
		}
	}
	if logEntry["msg"] != "api.g_api" || logEntry["level"] != "info" || logEntry["outcome"] != "passed" {
		t.Fatalf("unexpected structured log values: %+v", logEntry)
	}
	if strings.Contains(logBuf.String(), "tok-") || strings.Contains(logBuf.String(), "@acme.test") {
		t.Fatalf("structured log leaked token or email: %s", logBuf.String())
	}
}

func TestAC2_OperationAnswers501NamesOperationIDAndTicket(t *testing.T) {
	root := repoRootForTest(t)
	usersFile := filepath.Join(root, "fixtures", "data", "idp", "users.yaml")

	t.Run("problem+json 501 with X-Ticket", func(t *testing.T) {
		dir := t.TempDir()
		specPath := writeFixtureSpec(t, dir, false)
		casesDir := writeFixtureCases(t, dir, fullFixtureCasesYAML)
		outPath := filepath.Join(dir, "G-API.json")
		srv := mockSeededIngress(t, "problem501", "ok")
		defer srv.Close()

		rep, err := Run(context.Background(), Config{
			RepoRoot:      root,
			BaseURL:       srv.URL,
			Env:           "local",
			SpecPath:      specPath,
			CasesDir:      casesDir,
			UsersFile:     usersFile,
			OutPath:       outPath,
			Version:       "0.1.0.190.4ec9fcc71",
			Commit:        "4ec9fcc7103ba92c200e8b838233dc5bcba70c15",
			HTTPClient:    srv.Client(),
			TokenMintFunc: fakeTokenMint,
			MatrixRunner:  passingMatrixRunner,
		})
		if err != nil {
			t.Fatalf("Run error: %v", err)
		}
		if rep.OK || rep.Status != "fail" || rep.Contracts.OK {
			t.Fatalf("expected gate FAIL on 501, got ok=%v status=%q", rep.OK, rep.Status)
		}
		if len(rep.Contracts.NotImplemented) == 0 {
			t.Fatalf("expected NotImplemented hit, got none (failures=%+v)", rep.Failures)
		}
		hit := rep.Contracts.NotImplemented[0]
		if hit.OperationID != "listCredits" || hit.Ticket != "INFER-CREDITS" || hit.Status != http.StatusNotImplemented {
			t.Fatalf("expected listCredits / INFER-CREDITS 501 hit, got %+v", hit)
		}

		var stdout, stderr bytes.Buffer
		printSummary(&stdout, &stderr, rep, outPath)
		if !strings.Contains(stderr.String(), "listCredits") || !strings.Contains(stderr.String(), "INFER-CREDITS") {
			t.Fatalf("expected stderr to name operationId and ticket, got: %s", stderr.String())
		}
	})

	t.Run("bare empty-body 501 falls back to OpenAPI x-ticket", func(t *testing.T) {
		dir := t.TempDir()
		specPath := writeFixtureSpec(t, dir, false)
		casesYAML := `cases:
  - id: list-bots
    operationId: listBots
    method: GET
    path: /api/v1/bots
    persona: owner@acme.test
    expected_status: 200
  - id: explicit-get-bot-no-opid
    method: GET
    path: /api/v1/bots/atlas
    persona: owner@acme.test
    expected_status: 200
  - id: list-credits
    operationId: listCredits
    method: GET
    path: /api/v1/credits
    persona: owner@acme.test
    expected_status: 200
`
		casesDir := writeFixtureCases(t, dir, casesYAML)
		srv := mockSeededIngress(t, "ok", "bare501")
		defer srv.Close()

		rep, err := Run(context.Background(), Config{
			RepoRoot:      root,
			BaseURL:       srv.URL,
			Env:           "local",
			SpecPath:      specPath,
			CasesDir:      casesDir,
			UsersFile:     usersFile,
			OutPath:       filepath.Join(dir, "G-API.json"),
			Version:       "0.1.0.190.4ec9fcc71",
			Commit:        "4ec9fcc7103ba92c200e8b838233dc5bcba70c15",
			HTTPClient:    srv.Client(),
			TokenMintFunc: fakeTokenMint,
			MatrixRunner:  passingMatrixRunner,
		})
		if err != nil {
			t.Fatalf("Run error: %v", err)
		}
		if rep.OK || len(rep.Contracts.NotImplemented) != 1 {
			t.Fatalf("expected single bare-501 hit, got ok=%v hits=%+v", rep.OK, rep.Contracts.NotImplemented)
		}
		hit := rep.Contracts.NotImplemented[0]
		if hit.OperationID != "getBot" || hit.Ticket != "BOT-API" {
			t.Fatalf("expected OpenAPI fallback getBot / BOT-API, got %+v", hit)
		}
	})

	t.Run("spec x-status planned fails naming operationId and ticket", func(t *testing.T) {
		dir := t.TempDir()
		specPath := writeFixtureSpec(t, dir, true)
		casesDir := writeFixtureCases(t, dir, fullFixtureCasesYAML)
		srv := mockSeededIngress(t, "ok", "ok")
		defer srv.Close()

		rep, err := Run(context.Background(), Config{
			RepoRoot:      root,
			BaseURL:       srv.URL,
			Env:           "local",
			SpecPath:      specPath,
			CasesDir:      casesDir,
			UsersFile:     usersFile,
			OutPath:       filepath.Join(dir, "G-API.json"),
			Version:       "0.1.0.190.4ec9fcc71",
			Commit:        "4ec9fcc7103ba92c200e8b838233dc5bcba70c15",
			HTTPClient:    srv.Client(),
			TokenMintFunc: fakeTokenMint,
			MatrixRunner:  passingMatrixRunner,
		})
		if err != nil {
			t.Fatalf("Run error: %v", err)
		}
		if rep.OK || rep.Planned.OK || rep.Planned.PlannedOperations != 1 {
			t.Fatalf("expected planned failure, got ok=%v planned=%+v", rep.OK, rep.Planned)
		}
		if rep.Planned.Items[0].OperationID != "listCredits" || rep.Planned.Items[0].Ticket != "INFER-CREDITS" {
			t.Fatalf("expected planned item listCredits/INFER-CREDITS, got %+v", rep.Planned.Items[0])
		}
	})

	t.Run("allow_planned case cannot bypass 501", func(t *testing.T) {
		dir := t.TempDir()
		specPath := writeFixtureSpec(t, dir, false)
		casesYAML := `cases:
  - operationId: listBots
    method: GET
    path: /api/v1/bots
    persona: owner@acme.test
    expected_status: 200
  - operationId: getBot
    method: GET
    path: /api/v1/bots/{botId}
    persona: owner@acme.test
    expected_status: 200
  - operationId: listCredits
    method: GET
    path: /api/v1/credits
    persona: owner@acme.test
    expected_status: 200
    allow_planned: true
`
		casesDir := writeFixtureCases(t, dir, casesYAML)
		srv := mockSeededIngress(t, "problem501", "ok")
		defer srv.Close()

		rep, err := Run(context.Background(), Config{
			RepoRoot:      root,
			BaseURL:       srv.URL,
			Env:           "local",
			SpecPath:      specPath,
			CasesDir:      casesDir,
			UsersFile:     usersFile,
			OutPath:       filepath.Join(dir, "G-API.json"),
			Version:       "0.1.0.190.4ec9fcc71",
			Commit:        "4ec9fcc7103ba92c200e8b838233dc5bcba70c15",
			HTTPClient:    srv.Client(),
			TokenMintFunc: fakeTokenMint,
			MatrixRunner:  passingMatrixRunner,
		})
		if err != nil {
			t.Fatalf("Run error: %v", err)
		}
		if rep.OK || rep.Contracts.Skipped != 0 || len(rep.Contracts.NotImplemented) != 1 {
			t.Fatalf("allow_planned must not bypass 501: ok=%v skipped=%d hits=%+v", rep.OK, rep.Contracts.Skipped, rep.Contracts.NotImplemented)
		}
	})
}

func TestAC3_SeededStackIngressCoverageMatrixAndRealSpecLoad(t *testing.T) {
	root := repoRootForTest(t)

	// Verify the live repository OpenAPI spec loads and every planned op has an x-ticket.
	doc, err := LoadOpenAPISpec(filepath.Join(root, defaultSpecPath))
	if err != nil {
		t.Fatalf("LoadOpenAPISpec(api/openapi/hugo.v1.yaml): %v", err)
	}
	idx := newSpecIndex(doc)
	if len(idx.all) < 200 {
		t.Fatalf("expected >= 200 operations in hugo.v1.yaml, got %d", len(idx.all))
	}
	for _, op := range idx.all {
		if strings.EqualFold(op.Status, apigen.StatusPlanned) && strings.TrimSpace(op.Ticket) == "" {
			t.Errorf("planned operation %s (%s %s) missing x-ticket", op.OperationID, op.Method, op.Path)
		}
	}

	// Verify policy matrix failure and uncovered operation fail Gate G-API cleanly.
	dir := t.TempDir()
	specPath := writeFixtureSpec(t, dir, false)
	// Omit listCredits from cases to verify coverage check.
	casesYAML := `cases:
  - operationId: listBots
    method: GET
    path: /api/v1/bots
    allow: [owner]
  - operationId: getBot
    method: GET
    path: /api/v1/bots/{botId}
    allow: [owner]
`
	casesDir := writeFixtureCases(t, dir, casesYAML)
	srv := mockSeededIngress(t, "ok", "ok")
	defer srv.Close()

	rep, err := Run(context.Background(), Config{
		RepoRoot:      root,
		BaseURL:       srv.URL,
		Env:           "local",
		SpecPath:      specPath,
		CasesDir:      casesDir,
		UsersFile:     filepath.Join(root, "fixtures", "data", "idp", "users.yaml"),
		OutPath:       filepath.Join(dir, "G-API.json"),
		Version:       "bad-version",
		Commit:        "4ec9fcc7103ba92c200e8b838233dc5bcba70c15",
		HTTPClient:    srv.Client(),
		TokenMintFunc: fakeTokenMint,
		MatrixRunner: func(_ context.Context, cfg Config) MatrixReport {
			return MatrixReport{
				OK:       false,
				Package:  cfg.MatrixPackage,
				Command:  "go test -race -count=1 " + cfg.MatrixPackage,
				ExitCode: 1,
				Error:    "FAIL internal/authz/matrix: Bearer eyJhbGciOiJFZERTQSJ9.eyJzdWIiOiJ1MSJ9.sig",
			}
		},
	})
	if err != nil {
		t.Fatalf("Run error: %v", err)
	}
	if rep.OK || rep.Status != "fail" {
		t.Fatalf("expected FAIL when version invalid, op uncovered, and matrix red: %+v", rep)
	}
	if len(rep.Contracts.UncoveredOperations) != 1 || rep.Contracts.UncoveredOperations[0].OperationID != "listCredits" || rep.Contracts.UncoveredOperations[0].Ticket != "INFER-CREDITS" {
		t.Fatalf("expected uncovered op listCredits/INFER-CREDITS, got %+v", rep.Contracts.UncoveredOperations)
	}
	raw, _ := os.ReadFile(filepath.Join(dir, "G-API.json"))
	if strings.Contains(string(raw), "eyJhbGciOiJFZERTQSJ9") {
		t.Fatalf("G-API.json leaked bearer JWT in policy matrix error: %s", string(raw))
	}
}

func TestAC4_RedactionNoSecretOrEmailLeakOnAuthRefusal(t *testing.T) {
	samples := []struct {
		name   string
		status int
		in     string
		forbid []string
	}{
		{
			name:   "bearer jwt and api keys",
			status: 500,
			in:     "Authorization: Bearer eyJhbGciOiJFZERTQSJ9.eyJzdWIiOiJ1MSJ9.sig123 api_key=sk-supersecretkey123456 password=\"p@ss!\" postgres://user:topsecret@db.local/hugo",
			forbid: []string{"eyJhbGciOiJFZERTQSJ9", "sk-supersecretkey123456", "p@ss!", "topsecret"},
		},
		{
			name:   "email scrubbed on 403 auth refusal",
			status: 403,
			in:     "forbidden for viewer@acme.test on /api/v1/bots",
			forbid: []string{"viewer@acme.test"},
		},
		{
			name:   "email scrubbed on 401 auth refusal",
			status: 401,
			in:     "unauthorized login owner@globex.test with token=ghp_1234567890abcdef",
			forbid: []string{"owner@globex.test", "ghp_1234567890abcdef"},
		},
		{
			name:   "pem private key",
			status: 500,
			in:     "-----BEGIN PRIVATE KEY-----\nMIIEvQIBADANBg==\n-----END PRIVATE KEY-----",
			forbid: []string{"MIIEvQIBADANBg=="},
		},
	}

	for _, tc := range samples {
		t.Run(tc.name, func(t *testing.T) {
			got := RedactDiagnostic(tc.status, tc.in)
			for _, bad := range tc.forbid {
				if strings.Contains(got, bad) {
					t.Errorf("RedactDiagnostic(%d) leaked %q in %q", tc.status, bad, got)
				}
			}
		})
	}

	// End-to-end check: when a cross-tenant case returns 403 instead of 404,
	// gates/G-API.json must NOT contain the user's email address anywhere.
	root := repoRootForTest(t)
	dir := t.TempDir()
	specPath := writeFixtureSpec(t, dir, false)
	casesDir := writeFixtureCases(t, dir, fullFixtureCasesYAML)
	outPath := filepath.Join(dir, "G-API.json")

	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/api/v1/bots/atlas" && strings.Contains(r.Header.Get("Authorization"), "globex") {
			w.Header().Set("Content-Type", apigen.ProblemContentType)
			w.WriteHeader(http.StatusForbidden)
			_, _ = w.Write([]byte(`{"type":"about:blank","title":"Forbidden","status":403,"code":"forbidden"}`))
			return
		}
		if r.URL.Path == "/api/v1/bots" && r.Header.Get("Authorization") == "" {
			w.Header().Set("Content-Type", apigen.ProblemContentType)
			w.WriteHeader(http.StatusUnauthorized)
			_, _ = w.Write([]byte(`{"type":"about:blank","title":"Unauthorized","status":401,"code":"invalid_credentials"}`))
			return
		}
		if strings.Contains(r.Header.Get("Authorization"), "viewer") {
			w.Header().Set("Content-Type", apigen.ProblemContentType)
			w.WriteHeader(http.StatusForbidden)
			_, _ = w.Write([]byte(`{"type":"about:blank","title":"Forbidden","status":403,"code":"forbidden"}`))
			return
		}
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/api/v1/bots":
			_, _ = w.Write([]byte(`{"items":[]}`))
		case "/api/v1/bots/atlas":
			_, _ = w.Write([]byte(`{"id":"atlas","name":"Atlas"}`))
		default:
			_, _ = w.Write([]byte(`{"balance":100}`))
		}
	}))
	defer srv.Close()

	rep, err := Run(context.Background(), Config{
		RepoRoot:      root,
		BaseURL:       srv.URL,
		Env:           "local",
		SpecPath:      specPath,
		CasesDir:      casesDir,
		UsersFile:     filepath.Join(root, "fixtures", "data", "idp", "users.yaml"),
		OutPath:       outPath,
		Version:       "0.1.0.190.4ec9fcc71",
		Commit:        "4ec9fcc7103ba92c200e8b838233dc5bcba70c15",
		HTTPClient:    srv.Client(),
		TokenMintFunc: fakeTokenMint,
		MatrixRunner:  passingMatrixRunner,
	})
	if err != nil {
		t.Fatalf("Run error: %v", err)
	}
	if rep.OK {
		t.Fatal("expected failure when cross-tenant returned 403 instead of 404")
	}
	raw, err := os.ReadFile(outPath)
	if err != nil {
		t.Fatalf("read outPath: %v", err)
	}
	if strings.Contains(string(raw), "owner@globex.test") {
		t.Fatalf("G-API.json leaked email on 403 auth refusal: %s", string(raw))
	}
}

func toString(v any) string {
	if s, ok := v.(string); ok {
		return s
	}
	return ""
}
