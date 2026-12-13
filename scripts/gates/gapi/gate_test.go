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
		{
			name:   "unclosed multiline pem private key",
			status: 500,
			in:     "key load error:\n-----BEGIN RSA PRIVATE KEY-----\nMIIEpAIBAAKCAQEA123456\nSECONDLINEKEYMATERIAL==\nTHIRDLINELEAK",
			forbid: []string{"MIIEpAIBAAKCAQEA123456", "SECONDLINEKEYMATERIAL==", "THIRDLINELEAK"},
		},
		{
			name:   "url-encoded percent-40 email in SCIM filter on 403",
			status: 403,
			in:     `GET https://hugo.localtest.me/scim/v2/Users?filter=userName+eq+%22owner%40acme.test%22&alt=user%2Btag%40globex.test`,
			forbid: []string{"owner%40acme.test", "user%2Btag%40globex.test"},
		},
		{
			name:   "url-encoded percent-40 uppercase email on 401",
			status: 401,
			in:     `unauthorized lookup for viewer%40acme.test and admin@globex.test`,
			forbid: []string{"viewer%40acme.test", "admin@globex.test"},
		},
		{
			name:   "hugo_sk tokens and manifest secret keys",
			status: 500,
			in:     `tok=hugo_sk_live_abc123XYZ_999 KMS_KEY_DATA=hexdata9876 KMS_KEY_TOKENS=hextokens5432 APNS_KEY=apnssecret123 WEBPUSH_VAPID_PRIVATE=vapidpriv456 HUGO_COMPANION_LINK=linksecret789 {"KMS_KEY_DATA": "jsonhexsecret", "my_tokens": unquoted_tok_val, "app_private": "privval", "bot_link": "linkval", "ok": true} \"APNS_KEY\":\"escaped_apns_secret\"`,
			forbid: []string{
				"hugo_sk_live_abc123XYZ_999",
				"hexdata9876",
				"hextokens5432",
				"apnssecret123",
				"vapidpriv456",
				"linksecret789",
				"jsonhexsecret",
				"unquoted_tok_val",
				"privval",
				"linkval",
				"escaped_apns_secret",
			},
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

	// Non-secret URL path segments containing words like "secrets" or "token-policies"
	// must not corrupt subsequent diagnostic text.
	urlErr := `Get "https://hugo.localtest.me/api/v1/platform/secrets": dial tcp 127.0.0.1:443: connect: connection refused`
	if got := RedactDiagnostic(500, urlErr); !strings.Contains(got, "dial tcp 127.0.0.1:443") {
		t.Errorf("RedactDiagnostic unexpectedly mangled URL error: %q", got)
	}
	scimOut := RedactDiagnostic(403, `GET https://hugo.localtest.me/scim/v2/Users?filter=userName+eq+%22owner%40acme.test%22`)
	if !strings.Contains(scimOut, "%22<redacted-email>%22") {
		t.Errorf("expected SCIM filter %%22 delimiters preserved around redacted email, got %q", scimOut)
	}

	// Deterministic email scrubbing across raw '%', %40, %2540 (double-encoded), and %2e/%252e domains
	// without leaking any leading prefix.
	emailCases := []struct {
		name   string
		in     string
		want   string
		forbid []string
	}{
		{
			name:   "double-encoded percent-2540 and percent-252e with SCIM quotes",
			in:     `GET /redirect?next=%2Fscim%2Fv2%2FUsers%3Ffilter%3DuserName%2B%2522owner%2540acme%252Etest%2522`,
			want:   `%2522<redacted-email>%2522`,
			forbid: []string{"owner", "acme", "%2540"},
		},
		{
			name:   "encoded percent in local-part and percent-2e domain",
			in:     `GET /users?email=alice%25tag%40sub%2Eacme%2Etest&ok=1`,
			want:   `email=<redacted-email>&ok=1`,
			forbid: []string{"alice", "tag", "acme", "%40"},
		},
		{
			name:   "literal percent in local-part",
			in:     `denied for alice%ops@acme.test on /bots`,
			want:   `denied for <redacted-email> on /bots`,
			forbid: []string{"alice", "ops", "acme.test"},
		},
		{
			name:   "raw at-sign inside percent-22 SCIM quotes",
			in:     `filter=userName+eq+%22owner@acme.test%22`,
			want:   `filter=userName+eq+%22<redacted-email>%22`,
			forbid: []string{"owner", "acme.test"},
		},
		{
			name:   "percent-20 space inside local-part",
			in:     `denied for alice%20bob@acme.test on /bots`,
			want:   `denied for <redacted-email> on /bots`,
			forbid: []string{"alice", "bob", "acme.test"},
		},
		{
			name:   "utf-8 percent-encoded local-part",
			in:     `denied for alice%C3%A9@acme.test on /bots`,
			want:   `denied for <redacted-email> on /bots`,
			forbid: []string{"alice", "%C3", "%A9", "acme.test"},
		},
		{
			name:   "literal percent followed by hex in local-part",
			in:     `denied for 100%beef@acme.test on /bots`,
			want:   `denied for <redacted-email> on /bots`,
			forbid: []string{"100%beef", "beef", "acme.test"},
		},
		{
			name:   "json backslash-n escape before email stays valid JSON",
			in:     `{"err":"refused\nowner@acme.test"}`,
			want:   `{"err":"refused\n<redacted-email>"}`,
			forbid: []string{"owner", "acme.test"},
		},
		{
			name:   "json unicode escape before email stays valid JSON",
			in:     `{"err":"refused\u0020owner@acme.test"}`,
			want:   `{"err":"refused <redacted-email>"}`,
			forbid: []string{"owner", "acme.test"},
		},
		{
			name:   "raw json fragment with backslash escapes preserves escapes",
			in:     `fragment "err":"refused\nowner@acme.test" and "\u0020bob@acme.test" and "\x20carol@acme.test" and "\\dave@acme.test"`,
			want:   `fragment "err":"refused\n<redacted-email>" and "\u0020<redacted-email>" and "\x20<redacted-email>" and "\\<redacted-email>"`,
			forbid: []string{"owner", "bob", "carol", "dave", "acme.test"},
		},
	}
	for _, tc := range emailCases {
		t.Run("emails/"+tc.name, func(t *testing.T) {
			got := RedactDiagnostic(403, tc.in)
			if !strings.Contains(got, tc.want) {
				t.Errorf("RedactDiagnostic(403, %q) = %q, want substring %q", tc.in, got, tc.want)
			}
			for _, bad := range tc.forbid {
				if strings.Contains(got, bad) {
					t.Errorf("RedactDiagnostic(403, %q) leaked %q in %q", tc.in, bad, got)
				}
			}
			if strings.HasPrefix(tc.in, "{") {
				var check map[string]any
				if err := json.Unmarshal([]byte(got), &check); err != nil {
					t.Errorf("RedactDiagnostic(403, %q) produced invalid JSON %q: %v", tc.in, got, err)
				}
			}
		})
	}

	// Deterministic JSON redaction (objects, arrays, nested escaped JSON, Go-quoted JSON)
	// plus KV escaped quotes, empty ""/'' values, and arbitrary Authorization schemes.
	t.Run("json_objects_arrays_nested_escaped_and_kv_edge_cases", func(t *testing.T) {
		jsonIn := `{"FCM_CREDENTIALS":{"client_email":"svc@proj.iam","private_key":"secret-priv"},"tokens":["tok_one","tok_two"],"nested":"{\"APNS_KEY\":\"nested_apns\",\"credentials\":{\"raw\":\"deep_secret\"},\"safe\":\"ok\"}","password":"p@ss\"word","ok":true,"empty_secret":null}`
		gotJSON := Redact(jsonIn)
		for _, bad := range []string{"svc@proj.iam", "secret-priv", "tok_one", "tok_two", "nested_apns", "deep_secret", `p@ss\"word`, "p@ss"} {
			if strings.Contains(gotJSON, bad) {
				t.Errorf("JSON Redact leaked %q in %q", bad, gotJSON)
			}
		}
		var parsed map[string]any
		if err := json.Unmarshal([]byte(gotJSON), &parsed); err != nil {
			t.Fatalf("expected valid JSON after Redact, got err=%v raw=%q", err, gotJSON)
		}
		for _, k := range []string{"FCM_CREDENTIALS", "tokens", "password"} {
			if parsed[k] != "[REDACTED]" {
				t.Errorf("expected parsed[%q] == \"[REDACTED]\", got %#v", k, parsed[k])
			}
		}
		if parsed["ok"] != true || parsed["empty_secret"] != nil {
			t.Errorf("expected ok=true and empty_secret=null preserved, got %#v", parsed)
		}
		nestedStr, _ := parsed["nested"].(string)
		if !strings.Contains(nestedStr, `"APNS_KEY":"[REDACTED]"`) || !strings.Contains(nestedStr, `"credentials":"[REDACTED]"`) || !strings.Contains(nestedStr, `"safe":"ok"`) {
			t.Errorf("expected nested escaped JSON deterministically redacted, got %q", nestedStr)
		}

		// Embedded Go-quoted escaped JSON and secret-key JSON assignment in diagnostic text.
		embeddedIn := `err detail="{\"api_key\":\"embedded_api_secret\"}" FCM_CREDENTIALS={"client_id":"cid_secret","project_id":"proj_secret"} safe=visible`
		gotEmbedded := Redact(embeddedIn)
		for _, bad := range []string{"embedded_api_secret", "cid_secret", "proj_secret"} {
			if strings.Contains(gotEmbedded, bad) {
				t.Errorf("embedded JSON Redact leaked %q in %q", bad, gotEmbedded)
			}
		}
		if !strings.Contains(gotEmbedded, "safe=visible") {
			t.Errorf("expected safe=visible preserved in %q", gotEmbedded)
		}

		// KV fallback: escaped quotes inside values, empty "" / '' / unquoted values must NOT eat the next key.
		kvIn := `password="foo\"bar" next_a=keep_a secret="" next_b=keep_b token='' next_c=keep_c api_key= next_d=keep_d`
		gotKV := Redact(kvIn)
		for _, bad := range []string{"foo", "bar"} {
			if strings.Contains(gotKV, bad) {
				t.Errorf("KV Redact leaked %q in %q", bad, gotKV)
			}
		}
		for _, keep := range []string{"next_a=keep_a", "next_b=keep_b", "next_c=keep_c", "next_d=keep_d"} {
			if !strings.Contains(gotKV, keep) {
				t.Errorf("KV Redact unexpectedly ate %q in %q", keep, gotKV)
			}
		}

		// Authorization / Proxy-Authorization headers redact entire line BEFORE embedded JSON
		// scanning so JSON inside a header never leaks trailing tokens, while mid-sentence
		// prose containing "authorization:" is NOT wiped.
		hdrIn := "GET /api/v1/bots HTTP/1.1\nAuthorization: AWS4-HMAC-SHA256 Credential=AKIA1234567890ABCDEF/20261212/us-east-1/s3/aws4_request, SignedHeaders=host, Signature=deadbeef999\nProxy-Authorization: Digest username=\"Mufasa\", realm=\"test\", response=\"digestsecret777\"\nAuthorization: CustomScheme {\"kid\":\"k1\"} trailing-header-secret\nX-Request-Id: req-keep-123\nnote: check authorization: role policy keeps trailing prose"
		gotHdr := Redact(hdrIn)
		for _, bad := range []string{"AWS4-HMAC-SHA256", "deadbeef999", "Mufasa", "digestsecret777", "CustomScheme", "trailing-header-secret"} {
			if strings.Contains(gotHdr, bad) {
				t.Errorf("Authorization header Redact leaked %q in %q", bad, gotHdr)
			}
		}
		if !strings.Contains(gotHdr, "X-Request-Id: req-keep-123") {
			t.Errorf("expected subsequent header X-Request-Id preserved, got %q", gotHdr)
		}
		if !strings.Contains(gotHdr, "policy keeps trailing prose") {
			t.Errorf("expected mid-sentence prose after authorization: preserved, got %q", gotHdr)
		}

		// URL path ending in /secrets: before JSON must NOT swallow 401/403 status diagnostics.
		urlJSONIn := `https://host/api/v1/secrets: {"status":401,"detail":"denied for owner@acme.test"}`
		gotURLJSON := RedactDiagnostic(0, urlJSONIn)
		if !strings.Contains(gotURLJSON, `"status":401`) {
			t.Errorf("expected URL path /secrets: not to swallow JSON status:401, got %q", gotURLJSON)
		}
		if strings.Contains(gotURLJSON, "owner@acme.test") || !strings.Contains(gotURLJSON, "<redacted-email>") {
			t.Errorf("expected 401 diagnostic email scrubbed after /secrets: URL prefix, got %q", gotURLJSON)
		}

		// Quote-parity resilience: escaped \", unpaired quotes, and RFC 8259 \/ before/inside JSON.
		escapedQuoteIn := `prefix=\"quoted {"client_secret": {"raw": "escaped_quote_leak"}}`
		gotEscapedQuote := Redact(escapedQuoteIn)
		if strings.Contains(gotEscapedQuote, "escaped_quote_leak") || !strings.Contains(gotEscapedQuote, `"client_secret":"[REDACTED]"`) {
			t.Errorf("expected escaped quote before JSON not to skip JSON redaction, got %q", gotEscapedQuote)
		}

		unpairedQuoteIn := `unpaired " before {"client_secret": {"raw": "unpaired_quote_leak"}}`
		gotUnpairedQuote := Redact(unpairedQuoteIn)
		if strings.Contains(gotUnpairedQuote, "unpaired_quote_leak") || !strings.Contains(gotUnpairedQuote, `"client_secret":"[REDACTED]"`) {
			t.Errorf("expected unpaired quote before JSON not to skip JSON redaction, got %q", gotUnpairedQuote)
		}

		slashEscapeIn := `detail="{\"url\":\"https:\/\/api.example\/v1\",\"api_key\":\"slash_escape_secret\"}"`
		gotSlashEscape := Redact(slashEscapeIn)
		if strings.Contains(gotSlashEscape, "slash_escape_secret") || !strings.Contains(gotSlashEscape, `[REDACTED]`) {
			t.Errorf("expected RFC 8259 \\/ inside quoted JSON string to redact api_key, got %q", gotSlashEscape)
		}
	})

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

func TestNon501CaseDoesNotSteal501Attribution(t *testing.T) {
	root := repoRootForTest(t)
	dir := t.TempDir()
	specPath := writeFixtureSpec(t, dir, false)
	casesYAML := `cases:
  - id: list-bots-ok
    operationId: listBots
    method: GET
    path: /api/v1/bots
    persona: owner@acme.test
    expected_status: 200
  - id: get-bot-ok
    operationId: getBot
    method: GET
    path: /api/v1/bots/{botId}
    persona: owner@acme.test
    expected_status: 200
  - id: credits-owner-200
    operationId: listCredits
    method: GET
    path: /api/v1/credits
    persona: owner@acme.test
    expected_status: 200
  - id: credits-viewer-403
    operationId: listCredits
    method: GET
    path: /api/v1/credits
    persona: viewer@acme.test
    expected_status: 403
  - id: credits-admin-501
    operationId: listCredits
    method: GET
    path: /api/v1/credits
    persona: admin@acme.test
    expected_status: 200
`
	casesDir := writeFixtureCases(t, dir, casesYAML)

	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		auth := r.Header.Get("Authorization")
		switch r.URL.Path {
		case "/api/v1/bots":
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"items":[]}`))
		case "/api/v1/bots/atlas":
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"id":"atlas","name":"Atlas"}`))
		case "/api/v1/credits":
			if strings.Contains(auth, "viewer") {
				w.Header().Set("Content-Type", apigen.ProblemContentType)
				w.WriteHeader(http.StatusForbidden)
				_, _ = w.Write([]byte(`{"type":"about:blank","title":"Forbidden","status":403,"code":"forbidden"}`))
				return
			}
			if strings.Contains(auth, "admin") {
				apigen.WriteNotImplemented(w, r, apigen.PlannedOperation{
					OperationID: "listCredits",
					Method:      http.MethodGet,
					Path:        "/api/v1/credits",
					Status:      apigen.StatusPlanned,
					Ticket:      "INFER-CREDITS",
				})
				return
			}
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"balance":250}`))
		default:
			w.WriteHeader(http.StatusNotFound)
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
	if rep.OK {
		t.Fatal("expected gate failure when third case on same METHOD URL returns 501")
	}
	if rep.Contracts.Passed != 4 || rep.Contracts.Failed != 1 {
		t.Fatalf("expected 4 passed and 1 failed, got passed=%d failed=%d", rep.Contracts.Passed, rep.Contracts.Failed)
	}
	if len(rep.Contracts.NotImplemented) != 1 {
		t.Fatalf("expected exactly 1 NotImplemented hit (no stealing by 200/403 cases), got %+v", rep.Contracts.NotImplemented)
	}
	hit := rep.Contracts.NotImplemented[0]
	if hit.CaseID != "credits-admin-501" || hit.OperationID != "listCredits" || hit.Ticket != "INFER-CREDITS" {
		t.Fatalf("expected 501 attributed exclusively to credits-admin-501 (listCredits / INFER-CREDITS), got %+v", hit)
	}
}

func TestSpecIndexColonActionNotShadowedByParamRoute(t *testing.T) {
	dir := t.TempDir()
	specYAML := `openapi: 3.1.0
info:
  title: Colon Action Routing Test
  version: 0.1.0
paths:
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
    post:
      operationId: updateBot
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
  /api/v1/bots/{botId}:archive:
    post:
      operationId: archiveBot
      x-status: implemented
      x-ticket: BOT-LIFECYCLE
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
  /api/v1/bots/{botId}:export:
    get:
      operationId: getBotExport
      x-status: implemented
      x-ticket: BOT-EXPORT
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
    post:
      operationId: exportBot
      x-status: implemented
      x-ticket: BOT-EXPORT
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
  /api/v1/catalog/{connectorId}:
    get:
      operationId: getCatalogConnector
      x-status: implemented
      x-ticket: DISCOVERY-CATALOG
      parameters:
        - name: connectorId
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
  /api/v1/models/{modelId}:
    get:
      operationId: getModel
      x-status: implemented
      x-ticket: INFER-MODELS
      parameters:
        - name: modelId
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
`
	specPath := filepath.Join(dir, "spec.yaml")
	if err := os.WriteFile(specPath, []byte(specYAML), 0o644); err != nil {
		t.Fatalf("write spec: %v", err)
	}
	doc, err := LoadOpenAPISpec(specPath)
	if err != nil {
		t.Fatalf("LoadOpenAPISpec: %v", err)
	}
	idx := newSpecIndex(doc)

	checks := []struct {
		method   string
		rawURL   string
		wantOpID string
		wantTkt  string
	}{
		{"POST", "https://hugo.localtest.me/api/v1/bots/bot_1:export", "exportBot", "BOT-EXPORT"},
		{"GET", "https://hugo.localtest.me/api/v1/bots/bot_1:export", "getBotExport", "BOT-EXPORT"},
		{"POST", "https://hugo.localtest.me/api/v1/bots/bot_1:archive", "archiveBot", "BOT-LIFECYCLE"},
		{"GET", "https://hugo.localtest.me/api/v1/bots/bot_1", "getBot", "BOT-API"},
		{"POST", "https://hugo.localtest.me/api/v1/bots/bot_1", "updateBot", "BOT-API"},
		// Routes WITHOUT a :action sibling at that segment position allow colon-containing IDs.
		{"GET", "https://hugo.localtest.me/api/v1/catalog/catalog:slack", "getCatalogConnector", "DISCOVERY-CATALOG"},
		{"GET", "https://hugo.localtest.me/api/v1/models/cloud:openai", "getModel", "INFER-MODELS"},
		{"GET", "https://hugo.localtest.me/api/v1/models/cloud:openai%2Fgpt-4o", "getModel", "INFER-MODELS"},
	}
	for _, tc := range checks {
		got, ok := idx.lookup("", tc.method, "", tc.rawURL)
		if !ok {
			t.Fatalf("lookup(%s %s) returned not found", tc.method, tc.rawURL)
		}
		if got.OperationID != tc.wantOpID || got.Ticket != tc.wantTkt {
			t.Errorf("lookup(%s %s) = (%s, %s), want (%s, %s)", tc.method, tc.rawURL, got.OperationID, got.Ticket, tc.wantOpID, tc.wantTkt)
		}
	}

	// Verify an unknown :action does NOT erroneously match bare /{botId}.
	if got, ok := idx.lookup("", "POST", "", "https://hugo.localtest.me/api/v1/bots/bot_1:unknown"); ok {
		t.Errorf("expected unknown :action not to match bare {botId}, got %+v", got)
	}

	// End-to-end bare 501 check on POST /api/v1/bots/bot_1:export without operationId in case YAML.
	casesYAML := `cases:
  - id: get-bot
    method: GET
    path: /api/v1/bots/bot_1
    persona: owner@acme.test
    expected_status: 200
  - id: update-bot
    method: POST
    path: /api/v1/bots/bot_1
    persona: owner@acme.test
    expected_status: 200
  - id: archive-bot
    method: POST
    path: /api/v1/bots/bot_1:archive
    persona: owner@acme.test
    expected_status: 200
  - id: get-export
    method: GET
    path: /api/v1/bots/bot_1:export
    persona: owner@acme.test
    expected_status: 200
  - id: post-export-bare-501
    method: POST
    path: /api/v1/bots/bot_1:export
    persona: owner@acme.test
    expected_status: 200
  - id: get-catalog-colon-id
    method: GET
    path: /api/v1/catalog/catalog:slack
    persona: owner@acme.test
    expected_status: 200
  - id: get-model-colon-id
    method: GET
    path: /api/v1/models/cloud:openai%2Fgpt-4o
    persona: owner@acme.test
    expected_status: 200
`
	casesDir := writeFixtureCases(t, dir, casesYAML)
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodPost && r.URL.Path == "/api/v1/bots/bot_1:export" {
			w.WriteHeader(http.StatusNotImplemented)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{}`))
	}))
	defer srv.Close()

	root := repoRootForTest(t)
	rep, err := Run(context.Background(), Config{
		RepoRoot:      root,
		BaseURL:       srv.URL,
		Env:           "local",
		SpecPath:      specPath,
		CasesDir:      casesDir,
		UsersFile:     filepath.Join(root, "fixtures", "data", "idp", "users.yaml"),
		OutPath:       "",
		Version:       "0.1.0.190.4ec9fcc71",
		Commit:        "4ec9fcc7103ba92c200e8b838233dc5bcba70c15",
		HTTPClient:    srv.Client(),
		TokenMintFunc: fakeTokenMint,
		MatrixRunner:  passingMatrixRunner,
	})
	if err != nil {
		t.Fatalf("Run error: %v", err)
	}
	if len(rep.Contracts.NotImplemented) != 1 || rep.Contracts.NotImplemented[0].OperationID != "exportBot" || rep.Contracts.NotImplemented[0].Ticket != "BOT-EXPORT" {
		t.Fatalf("expected bare 501 on :export to resolve to exportBot / BOT-EXPORT, got %+v", rep.Contracts.NotImplemented)
	}
}

func TestEmptyOutPathSkipsFileWrite(t *testing.T) {
	root := repoRootForTest(t)
	tempRepo := t.TempDir()
	specPath := writeFixtureSpec(t, tempRepo, false)
	casesDir := writeFixtureCases(t, tempRepo, fullFixtureCasesYAML)
	srv := mockSeededIngress(t, "ok", "ok")
	defer srv.Close()

	// 1. Direct Run with explicit empty OutPath must not create <repo>/gates/G-API.json.
	rep, err := Run(context.Background(), Config{
		RepoRoot:      tempRepo,
		BaseURL:       srv.URL,
		Env:           "local",
		SpecPath:      specPath,
		CasesDir:      casesDir,
		UsersFile:     filepath.Join(root, "fixtures", "data", "idp", "users.yaml"),
		OutPath:       "",
		Version:       "0.1.0.190.4ec9fcc71",
		Commit:        "4ec9fcc7103ba92c200e8b838233dc5bcba70c15",
		HTTPClient:    srv.Client(),
		TokenMintFunc: fakeTokenMint,
		MatrixRunner:  passingMatrixRunner,
	})
	if err != nil {
		t.Fatalf("Run with empty OutPath returned error: %v", err)
	}
	if !rep.OK {
		t.Fatalf("expected PASS, got failures=%+v", rep.Failures)
	}
	if _, statErr := os.Stat(filepath.Join(tempRepo, defaultOutPath)); !os.IsNotExist(statErr) {
		t.Fatalf("expected no gates/G-API.json written when OutPath is empty, statErr=%v", statErr)
	}

	// 2. CLI invocation with explicit --out="" must also perform a no-write evaluation.
	var stdout, stderr bytes.Buffer
	rc := runCLI([]string{
		"--repo-root", tempRepo,
		"--base-url", srv.URL,
		"--env", "local",
		"--spec", specPath,
		"--cases-dir", casesDir,
		"--users-file", filepath.Join(root, "fixtures", "data", "idp", "users.yaml"),
		"--out=",
		"--version", "0.1.0.190.4ec9fcc71",
		"--commit", "4ec9fcc7103ba92c200e8b838233dc5bcba70c15",
		"--matrix-pkg", "./nonexistent-matrix-skip",
	}, &stdout, &stderr)
	if rc == 0 {
		t.Fatalf("expected non-zero exit from nonexistent matrix pkg, stdout=%s", stdout.String())
	}
	if _, statErr := os.Stat(filepath.Join(tempRepo, defaultOutPath)); !os.IsNotExist(statErr) {
		t.Fatalf("expected --out=\"\" not to write gates/G-API.json, statErr=%v", statErr)
	}
	if !strings.Contains(stderr.String(), "evidence=<none>") {
		t.Errorf("expected evidence=<none> in CLI summary when --out is empty, got %q", stderr.String())
	}
}

func toString(v any) string {
	if s, ok := v.(string); ok {
		return s
	}
	return ""
}
