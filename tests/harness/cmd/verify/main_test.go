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

	"github.com/hugo-ai/hugo/cmd/hugo-fakes/idp"
	"github.com/hugo-ai/hugo/tests/harness/report"
)

var testPNG = []byte{
	0x89, 0x50, 0x4e, 0x47, 0x0d, 0x0a, 0x1a, 0x0a,
	0x00, 0x00, 0x00, 0x0d, 0x49, 0x48, 0x44, 0x52,
	0x00, 0x00, 0x00, 0x01, 0x00, 0x00, 0x00, 0x01,
	0x08, 0x06, 0x00, 0x00, 0x00, 0x1f, 0x15, 0xc4,
	0x89, 0x00, 0x00, 0x00, 0x0a, 0x49, 0x44, 0x41,
	0x54, 0x78, 0x9c, 0x63, 0x00, 0x01, 0x00, 0x00,
	0x05, 0x00, 0x01, 0x0d, 0x0a, 0x2d, 0xb4, 0x00,
	0x00, 0x00, 0x00, 0x49, 0x45, 0x4e, 0x44, 0xae,
	0x42, 0x60, 0x82,
}

func repoRoot(t *testing.T) string {
	t.Helper()
	_, file, _, ok := runtime.Caller(0)
	if !ok {
		t.Fatal("cannot resolve caller path")
	}
	return filepath.Clean(filepath.Join(filepath.Dir(file), "..", "..", "..", ".."))
}

// TestAC1_VerifySmokePassesEverySeededPersona verifies AC-1:
// make verify-smoke produces verification/report.json and verification/report.html
// with a PASS for login of every seeded persona (all 11 active seeded personas).
func TestAC1_VerifySmokePassesEverySeededPersona(t *testing.T) {
	root := repoRoot(t)
	usersFile := filepath.Join(root, "fixtures", "data", "idp", "users.yaml")
	dir, err := idp.LoadUsersFile(usersFile)
	if err != nil {
		t.Fatalf("LoadUsersFile: %v", err)
	}

	var seededEmails []string
	for _, u := range dir.Users {
		if u.EmailVerified && len(u.Groups) > 0 && len(u.Accounts) <= 1 {
			seededEmails = append(seededEmails, u.Email)
		}
	}
	if len(seededEmails) != 11 {
		t.Fatalf("expected 11 active seeded personas in users.yaml, got %d", len(seededEmails))
	}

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

	tmp := t.TempDir()
	rawShot := filepath.Join(tmp, "pass.png")
	if err := os.WriteFile(rawShot, testPNG, 0o644); err != nil {
		t.Fatalf("write shot: %v", err)
	}

	specs := make([]any, 0, len(seededEmails))
	for _, email := range seededEmails {
		specs = append(specs, map[string]any{
			"title": "login succeeds for " + email,
			"file":  "smoke.spec.ts",
			"ok":    true,
			"tests": []any{
				map[string]any{
					"projectName": "chromium",
					"status":      "expected",
					"annotations": []any{
						map[string]any{"type": "case_id", "description": "smoke-login-" + email},
						map[string]any{"type": "persona", "description": email},
						map[string]any{"type": "url", "description": srv.URL + "/"},
						map[string]any{"type": "area", "description": "smoke"},
					},
					"results": []any{
						map[string]any{
							"status":   "passed",
							"duration": 100,
							"attachments": []any{
								map[string]any{
									"name":        "smoke-screenshot",
									"contentType": "image/png",
									"path":        rawShot,
								},
							},
						},
					},
				},
			},
		})
	}

	pwJSONPath := filepath.Join(tmp, "pw.json")
	pwPayload, err := json.Marshal(map[string]any{
		"suites": []any{
			map[string]any{
				"title": "smoke.spec.ts",
				"file":  "smoke.spec.ts",
				"specs": specs,
			},
		},
	})
	if err != nil {
		t.Fatalf("marshal pw json: %v", err)
	}
	if err := os.WriteFile(pwJSONPath, pwPayload, 0o644); err != nil {
		t.Fatalf("write pw json: %v", err)
	}

	outDir := filepath.Join(tmp, "verification")
	var stdout, stderr bytes.Buffer
	code := run(context.Background(), []string{
		"--mode=smoke",
		"--env=local",
		"--base-url=" + srv.URL,
		"--out-dir=" + outDir,
		"--users-file=" + usersFile,
		"--playwright-json=" + pwJSONPath,
	}, &stdout, &stderr)
	if code != 0 {
		t.Fatalf("expected exit 0, got %d; stdout=%s stderr=%s", code, stdout.String(), stderr.String())
	}

	rawReport, err := os.ReadFile(filepath.Join(outDir, "report.json"))
	if err != nil {
		t.Fatalf("read report.json: %v", err)
	}
	var rep report.Report
	if err := json.Unmarshal(rawReport, &rep); err != nil {
		t.Fatalf("unmarshal report.json: %v", err)
	}
	if !rep.Passed || rep.Summary.Failed != 0 {
		t.Fatalf("expected passing report, got passed=%v summary=%+v", rep.Passed, rep.Summary)
	}

	passedPersonas := make(map[string]bool)
	for _, c := range rep.Cases {
		if c.Source == report.SourcePlaywright && c.Status == report.StatusPass {
			passedPersonas[c.Persona] = true
			if c.ScreenshotPath == "" {
				t.Fatalf("missing screenshot for persona %s", c.Persona)
			}
			if _, err := os.Stat(filepath.Join(outDir, c.ScreenshotPath)); err != nil {
				t.Fatalf("screenshot missing on disk for %s: %v", c.Persona, err)
			}
		}
	}
	for _, email := range seededEmails {
		if !passedPersonas[email] {
			t.Fatalf("report.json missing PASS for seeded persona %s", email)
		}
	}

	htmlBytes, err := os.ReadFile(filepath.Join(outDir, "report.html"))
	if err != nil {
		t.Fatalf("read report.html: %v", err)
	}
	for _, email := range seededEmails {
		if !strings.Contains(string(htmlBytes), email) {
			t.Fatalf("report.html missing seeded persona %s", email)
		}
	}
}

// TestAC2_VerifyExits1AndNamesFailurePersonaURLScreenshot verifies AC-2:
// when any case fails, verify exits 1 and both verification/report.json and
// verification/report.html name the failing case, persona, URL, and screenshot path.
func TestAC2_VerifyExits1AndNamesFailurePersonaURLScreenshot(t *testing.T) {
	root := repoRoot(t)
	usersFile := filepath.Join(root, "fixtures", "data", "idp", "users.yaml")

	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/api/v1/ok" {
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"ok":true}`))
			return
		}
		w.WriteHeader(http.StatusInternalServerError)
	}))
	defer srv.Close()

	tmp := t.TempDir()
	casesDir := filepath.Join(tmp, "cases")
	if err := os.MkdirAll(casesDir, 0o755); err != nil {
		t.Fatalf("mkdir cases: %v", err)
	}
	casesYAML := `cases:
  - id: api-failing-endpoint
    name: Failing API contract check
    method: GET
    path: /api/v1/broken
    persona: member@acme.test
    expected_status: 200
    validate_schema: false
`
	if err := os.WriteFile(filepath.Join(casesDir, "fail.yaml"), []byte(casesYAML), 0o644); err != nil {
		t.Fatalf("write fail.yaml: %v", err)
	}

	failShot := filepath.Join(tmp, "failure-shot.png")
	if err := os.WriteFile(failShot, testPNG, 0o644); err != nil {
		t.Fatalf("write fail shot: %v", err)
	}

	pwJSONPath := filepath.Join(tmp, "pw-fail.json")
	pwPayload, err := json.Marshal(map[string]any{
		"suites": []any{
			map[string]any{
				"title": "ui.spec.ts",
				"file":  "ui.spec.ts",
				"specs": []any{
					map[string]any{
						"title": "Failing UI assertion for approver@acme.test",
						"file":  "ui.spec.ts",
						"ok":    false,
						"tests": []any{
							map[string]any{
								"projectName": "chromium",
								"status":      "unexpected",
								"annotations": []any{
									map[string]any{"type": "case_id", "description": "ui-approvals-card"},
									map[string]any{"type": "persona", "description": "approver@acme.test"},
									map[string]any{"type": "url", "description": srv.URL + "/approvals"},
								},
								"results": []any{
									map[string]any{
										"status":   "failed",
										"duration": 215,
										"error":    map[string]any{"message": "expected approval badge to be visible"},
										"attachments": []any{
											map[string]any{
												"name":        "failure-screenshot",
												"contentType": "image/png",
												"path":        failShot,
											},
										},
									},
								},
							},
						},
					},
				},
			},
		},
	})
	if err != nil {
		t.Fatalf("marshal pw fail json: %v", err)
	}
	if err := os.WriteFile(pwJSONPath, pwPayload, 0o644); err != nil {
		t.Fatalf("write pw fail json: %v", err)
	}

	outDir := filepath.Join(tmp, "verification")
	var stdout, stderr bytes.Buffer
	code := run(context.Background(), []string{
		"--mode=full",
		"--env=local",
		"--base-url=" + srv.URL,
		"--out-dir=" + outDir,
		"--api-cases-dir=" + casesDir,
		"--users-file=" + usersFile,
		"--playwright-json=" + pwJSONPath,
		"--playwright-exit-code=1",
	}, &stdout, &stderr)
	if code != 1 {
		t.Fatalf("expected exit 1 on failure, got %d; stdout=%s stderr=%s", code, stdout.String(), stderr.String())
	}

	rawReport, err := os.ReadFile(filepath.Join(outDir, "report.json"))
	if err != nil {
		t.Fatalf("read report.json: %v", err)
	}
	var rep report.Report
	if err := json.Unmarshal(rawReport, &rep); err != nil {
		t.Fatalf("unmarshal report.json: %v", err)
	}
	if rep.Passed || rep.Summary.Failed < 2 {
		t.Fatalf("expected failed report with >=2 failures, got passed=%v summary=%+v", rep.Passed, rep.Summary)
	}

	var foundUIFail, foundAPIFail bool
	var uiShotPath string
	for _, c := range rep.Cases {
		if c.Status != report.StatusFail {
			continue
		}
		if c.Source == report.SourcePlaywright && c.Persona == "approver@acme.test" && c.URL == srv.URL+"/approvals" && c.ScreenshotPath != "" {
			foundUIFail = true
			uiShotPath = c.ScreenshotPath
		}
		if c.Source == report.SourceAPI && c.ID == "api-failing-endpoint" && c.Persona == "member@acme.test" && c.URL == srv.URL+"/api/v1/broken" {
			foundAPIFail = true
		}
	}
	if !foundUIFail || !foundAPIFail {
		t.Fatalf("expected both UI (%v) and API (%v) failure entries with persona/URL/screenshot; cases=%+v", foundUIFail, foundAPIFail, rep.Cases)
	}
	if _, err := os.Stat(filepath.Join(outDir, uiShotPath)); err != nil {
		t.Fatalf("failure screenshot not copied to %s: %v", uiShotPath, err)
	}

	htmlBytes, err := os.ReadFile(filepath.Join(outDir, "report.html"))
	if err != nil {
		t.Fatalf("read report.html: %v", err)
	}
	htmlStr := string(htmlBytes)
	for _, want := range []string{
		"STATUS: FAIL",
		"Failing UI assertion for approver@acme.test",
		"approver@acme.test",
		srv.URL + "/approvals",
		uiShotPath,
		"Failing API contract check",
		"member@acme.test",
		srv.URL + "/api/v1/broken",
	} {
		if !strings.Contains(htmlStr, want) {
			t.Fatalf("report.html missing %q", want)
		}
	}
}

// TestAC3_PlaywrightWorkspaceAndHarnessLayout verifies AC-3:
// clean workspace registration, 3 browser projects, persona fixtures, and Make targets.
func TestAC3_PlaywrightWorkspaceAndHarnessLayout(t *testing.T) {
	root := repoRoot(t)

	wsBytes, err := os.ReadFile(filepath.Join(root, "pnpm-workspace.yaml"))
	if err != nil {
		t.Fatalf("read pnpm-workspace.yaml: %v", err)
	}
	if !strings.Contains(string(wsBytes), "tests/playwright") {
		t.Fatal("pnpm-workspace.yaml missing tests/playwright workspace entry")
	}

	pkgBytes, err := os.ReadFile(filepath.Join(root, "tests", "playwright", "package.json"))
	if err != nil {
		t.Fatalf("read tests/playwright/package.json: %v", err)
	}
	var pkg struct {
		Name    string            `json:"name"`
		Private bool              `json:"private"`
		Scripts map[string]string `json:"scripts"`
		DevDeps map[string]string `json:"devDependencies"`
	}
	if err := json.Unmarshal(pkgBytes, &pkg); err != nil {
		t.Fatalf("unmarshal tests/playwright/package.json: %v", err)
	}
	if pkg.Name != "playwright" || !pkg.Private || pkg.DevDeps["@playwright/test"] == "" {
		t.Fatalf("unexpected tests/playwright/package.json: %+v", pkg)
	}
	if pkg.Scripts["test"] == "playwright test" || !strings.Contains(pkg.Scripts["test"], "tsc --noEmit") {
		t.Fatalf("tests/playwright/package.json 'test' script must stay offline-safe (no live E2E), got %q", pkg.Scripts["test"])
	}
	if pkg.Scripts["e2e"] != "playwright test" || pkg.Scripts["verify"] != "playwright test" {
		t.Fatalf("tests/playwright/package.json must expose live Playwright on e2e/verify, got e2e=%q verify=%q", pkg.Scripts["e2e"], pkg.Scripts["verify"])
	}

	cfgBytes, err := os.ReadFile(filepath.Join(root, "tests", "playwright", "playwright.config.ts"))
	if err != nil {
		t.Fatalf("read playwright.config.ts: %v", err)
	}
	cfg := string(cfgBytes)
	for _, want := range []string{"chromium", "firefox", "webkit", "HUGO_BASE_URL", "https://hugo.localtest.me", "SHARD"} {
		if !strings.Contains(cfg, want) {
			t.Fatalf("playwright.config.ts missing %q", want)
		}
	}

	mkBytes, err := os.ReadFile(filepath.Join(root, "make", "verify", "verify.mk"))
	if err != nil {
		t.Fatalf("read make/verify/verify.mk: %v", err)
	}
	mk := string(mkBytes)
	for _, want := range []string{"verify:", "verify-smoke:", "AREA", "SHARD", "ENV", "run e2e"} {
		if !strings.Contains(mk, want) {
			t.Fatalf("make/verify/verify.mk missing %q", want)
		}
	}
}

func TestAreaFilteringRejectsUnknownAreaAndHandlesEmptyShards(t *testing.T) {
	root := repoRoot(t)
	usersFile := filepath.Join(root, "fixtures", "data", "idp", "users.yaml")

	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"ok":true}`))
	}))
	defer srv.Close()

	tmp := t.TempDir()
	casesDir := filepath.Join(tmp, "cases")
	if err := os.MkdirAll(casesDir, 0o755); err != nil {
		t.Fatalf("mkdir cases: %v", err)
	}
	casesYAML := `cases:
  - id: bots-ping
    area: bots
    method: GET
    path: /api/v1/bots
    expected_status: 200
    validate_schema: false
`
	if err := os.WriteFile(filepath.Join(casesDir, "bots.yaml"), []byte(casesYAML), 0o644); err != nil {
		t.Fatalf("write bots.yaml: %v", err)
	}

	// 1. Unknown/mistyped AREA without shard must NOT run data checks and MUST fail with exit 1.
	{
		outDir := filepath.Join(tmp, "out-bogus")
		var stdout, stderr bytes.Buffer
		code := run(context.Background(), []string{
			"--mode=full",
			"--env=local",
			"--base-url=" + srv.URL,
			"--area=bogus",
			"--out-dir=" + outDir,
			"--api-cases-dir=" + casesDir,
			"--users-file=" + usersFile,
		}, &stdout, &stderr)
		if code != 1 {
			t.Fatalf("AREA=bogus expected exit 1, got %d; stdout=%s stderr=%s", code, stdout.String(), stderr.String())
		}
		raw, err := os.ReadFile(filepath.Join(outDir, "report.json"))
		if err != nil {
			t.Fatalf("read report.json: %v", err)
		}
		var rep report.Report
		if err := json.Unmarshal(raw, &rep); err != nil {
			t.Fatalf("unmarshal report.json: %v", err)
		}
		if rep.Passed || rep.Summary.Total != 0 || rep.Summary.Data != 0 {
			t.Fatalf("AREA=bogus must produce passed=false and 0 total/data cases, got passed=%v summary=%+v", rep.Passed, rep.Summary)
		}
	}

	// 2. Unknown/mistyped AREA WITH a shard must STILL fail with exit 1 (0 unsharded matches).
	{
		outDir := filepath.Join(tmp, "out-bogus-shard")
		var stdout, stderr bytes.Buffer
		code := run(context.Background(), []string{
			"--mode=full",
			"--env=local",
			"--base-url=" + srv.URL,
			"--area=bogus",
			"--shard=1/4",
			"--playwright-unsharded-total=0",
			"--out-dir=" + outDir,
			"--api-cases-dir=" + casesDir,
			"--users-file=" + usersFile,
		}, &stdout, &stderr)
		if code != 1 {
			t.Fatalf("AREA=bogus SHARD=1/4 expected exit 1, got %d; stdout=%s stderr=%s", code, stdout.String(), stderr.String())
		}
	}

	// 3. Valid non-empty AREA (1 API case) on an empty shard (SHARD=2/4) must exit 0 cleanly.
	{
		outDir := filepath.Join(tmp, "out-valid-empty-shard")
		var stdout, stderr bytes.Buffer
		code := run(context.Background(), []string{
			"--mode=full",
			"--env=local",
			"--base-url=" + srv.URL,
			"--area=bots",
			"--shard=2/4",
			"--playwright-unsharded-total=0",
			"--out-dir=" + outDir,
			"--api-cases-dir=" + casesDir,
			"--users-file=" + usersFile,
		}, &stdout, &stderr)
		if code != 0 {
			t.Fatalf("AREA=bots SHARD=2/4 expected exit 0 for valid empty shard, got %d; stdout=%s stderr=%s", code, stdout.String(), stderr.String())
		}
		raw, err := os.ReadFile(filepath.Join(outDir, "report.json"))
		if err != nil {
			t.Fatalf("read report.json: %v", err)
		}
		var rep report.Report
		if err := json.Unmarshal(raw, &rep); err != nil {
			t.Fatalf("unmarshal report.json: %v", err)
		}
		if !rep.Passed || rep.Summary.Total != 0 {
			t.Fatalf("valid empty shard expected passed=true total=0, got passed=%v summary=%+v", rep.Passed, rep.Summary)
		}
	}

	// 4. Valid AREA=web empty shard (playwright unsharded=11, shard 12/12) exits 0.
	{
		outDir := filepath.Join(tmp, "out-web-empty-shard")
		var stdout, stderr bytes.Buffer
		code := run(context.Background(), []string{
			"--mode=full",
			"--env=local",
			"--base-url=" + srv.URL,
			"--area=web",
			"--shard=12/12",
			"--playwright-unsharded-total=11",
			"--out-dir=" + outDir,
			"--api-cases-dir=" + casesDir,
			"--users-file=" + usersFile,
		}, &stdout, &stderr)
		if code != 0 {
			t.Fatalf("AREA=web SHARD=12/12 expected exit 0, got %d; stdout=%s stderr=%s", code, stdout.String(), stderr.String())
		}
	}

	// 5. Invalid shard syntax exits 2.
	{
		var stdout, stderr bytes.Buffer
		code := run(context.Background(), []string{
			"--mode=full",
			"--shard=5/2",
			"--out-dir=" + filepath.Join(tmp, "out-bad-shard"),
		}, &stdout, &stderr)
		if code != 2 {
			t.Fatalf("invalid SHARD=5/2 expected exit 2, got %d", code)
		}
	}

	// 6. OpenAPI tag filtering (AREA=oidc) against real operations.yaml matches all oidc operations.
	{
		realCasesDir := filepath.Join(root, "tests", "plan", "cases", "api")
		outDir := filepath.Join(tmp, "out-oidc-tag")
		var stdout, stderr bytes.Buffer
		_ = run(context.Background(), []string{
			"--mode=full",
			"--env=local",
			"--base-url=" + srv.URL,
			"--area=oidc",
			"--out-dir=" + outDir,
			"--api-cases-dir=" + realCasesDir,
			"--users-file=" + usersFile,
		}, &stdout, &stderr)
		raw, err := os.ReadFile(filepath.Join(outDir, "report.json"))
		if err != nil {
			t.Fatalf("read oidc report.json: %v", err)
		}
		var rep report.Report
		if err := json.Unmarshal(raw, &rep); err != nil {
			t.Fatalf("unmarshal oidc report.json: %v", err)
		}
		if rep.Summary.API == 0 || rep.Summary.Data != 0 {
			t.Fatalf("AREA=oidc expected >0 API cases and 0 data checks, got summary=%+v", rep.Summary)
		}
		for _, c := range rep.Cases {
			if c.Area != "oidc" {
				t.Fatalf("AREA=oidc included case %s with unexpected area %q", c.ID, c.Area)
			}
		}
	}
}
