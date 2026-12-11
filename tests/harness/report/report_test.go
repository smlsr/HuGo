package report

import (
	"encoding/base64"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// 1x1 transparent PNG bytes.
var tinyPNG = []byte{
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

func TestParsePlaywrightJSONAndScreenshots(t *testing.T) {
	tmp := t.TempDir()
	srcShot := filepath.Join(tmp, "raw-failure.png")
	if err := os.WriteFile(srcShot, tinyPNG, 0o644); err != nil {
		t.Fatalf("write raw screenshot: %v", err)
	}

	rawJSON := map[string]any{
		"suites": []any{
			map[string]any{
				"title": "smoke.spec.ts",
				"file":  "smoke.spec.ts",
				"suites": []any{
					map[string]any{
						"title": "Seeded persona login smoke",
						"file":  "smoke.spec.ts",
						"specs": []any{
							map[string]any{
								"title": "login succeeds for owner@acme.test",
								"file":  "smoke.spec.ts",
								"ok":    true,
								"tests": []any{
									map[string]any{
										"projectName": "chromium",
										"status":      "expected",
										"annotations": []any{
											map[string]any{"type": "case_id", "description": "smoke-login-owner@acme.test"},
											map[string]any{"type": "persona", "description": "owner@acme.test"},
											map[string]any{"type": "url", "description": "https://hugo.localtest.me/"},
											map[string]any{"type": "area", "description": "smoke"},
										},
										"results": []any{
											map[string]any{
												"status":   "passed",
												"duration": 420,
												"attachments": []any{
													map[string]any{
														"name":        "smoke-screenshot",
														"contentType": "image/png",
														"body":        base64.StdEncoding.EncodeToString(tinyPNG),
													},
												},
											},
										},
									},
								},
							},
							map[string]any{
								"title": "broken route for viewer@acme.test",
								"file":  "smoke.spec.ts",
								"ok":    false,
								"tests": []any{
									map[string]any{
										"projectName": "chromium",
										"status":      "unexpected",
										"annotations": []any{
											map[string]any{"type": "case_id", "description": "broken-route-viewer"},
											map[string]any{"type": "persona", "description": "viewer@acme.test"},
											map[string]any{"type": "url", "description": "https://hugo.localtest.me/bots/missing"},
										},
										"results": []any{
											map[string]any{
												"status":   "failed",
												"duration": 310,
												"error": map[string]any{
													"message": "\x1b[31mError\x1b[0m: Bearer secret_token_123 eyJhbGciOiJFZERTQSJ9.eyJzdWIiOiJ1MSJ9.c2lnbmF0dXJlMTIz",
												},
												"attachments": []any{
													map[string]any{
														"name":        "failure-screenshot",
														"contentType": "image/png",
														"path":        srcShot,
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
			},
		},
	}

	rawBytes, err := json.Marshal(rawJSON)
	if err != nil {
		t.Fatalf("marshal json: %v", err)
	}

	outDir := filepath.Join(tmp, "verification")
	cases, err := ParsePlaywrightJSONBytes(rawBytes, PlaywrightParseOptions{
		DefaultBaseURL:      "https://hugo.localtest.me",
		ScreenshotDir:       filepath.Join(outDir, "screenshots"),
		ScreenshotRelPrefix: "screenshots",
	})
	if err != nil {
		t.Fatalf("ParsePlaywrightJSONBytes error: %v", err)
	}
	if len(cases) != 2 {
		t.Fatalf("expected 2 cases, got %d", len(cases))
	}

	passCase := cases[0]
	if passCase.Status != StatusPass || passCase.Persona != "owner@acme.test" {
		t.Fatalf("unexpected pass case: %+v", passCase)
	}
	if !strings.HasPrefix(passCase.ScreenshotPath, "screenshots/") {
		t.Fatalf("expected base64 screenshot saved under screenshots/, got %q", passCase.ScreenshotPath)
	}
	if _, err := os.Stat(filepath.Join(outDir, passCase.ScreenshotPath)); err != nil {
		t.Fatalf("expected pass screenshot on disk: %v", err)
	}

	failCase := cases[1]
	if failCase.Status != StatusFail || failCase.Persona != "viewer@acme.test" || failCase.URL != "https://hugo.localtest.me/bots/missing" {
		t.Fatalf("unexpected fail case: %+v", failCase)
	}
	if strings.Contains(failCase.Error, "\x1b[") || strings.Contains(failCase.Error, "secret_token_123") || strings.Contains(failCase.Error, "eyJhbGciOiJFZERTQSJ9") {
		t.Fatalf("error was not sanitized: %q", failCase.Error)
	}
	if !strings.Contains(failCase.Error, "Bearer [REDACTED]") || !strings.Contains(failCase.Error, "[REDACTED_JWT]") {
		t.Fatalf("expected redaction markers in error, got %q", failCase.Error)
	}
	if _, err := os.Stat(filepath.Join(outDir, failCase.ScreenshotPath)); err != nil {
		t.Fatalf("expected failure screenshot copied to %s: %v", failCase.ScreenshotPath, err)
	}
}

func TestMergeWriteJSONAndHTML(t *testing.T) {
	outDir := t.TempDir()
	rep := Merge(
		Metadata{
			Env:         "local",
			BaseURL:     "https://hugo.localtest.me",
			Area:        "all",
			Shard:       "1/2",
			Version:     "0.1.0.42.abcdef1",
			Commit:      "abcdef1",
			GeneratedAt: time.Date(2026, 12, 11, 5, 0, 0, 0, time.UTC),
		},
		[]CaseResult{
			{
				ID:             "chromium:fail-case",
				Name:           "Failing UI case",
				Source:         SourcePlaywright,
				Project:        "chromium",
				Persona:        "admin@acme.test",
				URL:            "https://hugo.localtest.me/bots",
				Status:         StatusFail,
				DurationMS:     250,
				ScreenshotPath: "screenshots/fail.png",
				Error:          "<script>alert(1)</script> button missing",
			},
		},
		[]CaseResult{
			{
				ID:         "getHealthz:allow:owner",
				Name:       "getHealthz [allow owner]",
				Source:     SourceAPI,
				Project:    SourceAPI,
				Persona:    "owner@acme.test",
				Method:     "GET",
				URL:        "https://hugo.localtest.me/healthz",
				Status:     StatusPass,
				DurationMS: 12,
			},
		},
		[]CaseResult{
			{
				ID:         "data-audit-chain",
				Name:       "Audit hash chain",
				Source:     SourceData,
				Project:    SourceData,
				Status:     StatusSkip,
				DurationMS: 5,
			},
		},
	)

	if rep.Passed {
		t.Fatal("expected merged report Passed == false")
	}
	if rep.Summary.Total != 3 || rep.Summary.Passed != 1 || rep.Summary.Failed != 1 || rep.Summary.Skipped != 1 {
		t.Fatalf("unexpected summary: %+v", rep.Summary)
	}
	if rep.Summary.Playwright != 1 || rep.Summary.API != 1 || rep.Summary.Data != 1 {
		t.Fatalf("unexpected source breakdown: %+v", rep.Summary)
	}

	jsonPath, htmlPath, err := WriteAll(outDir, rep)
	if err != nil {
		t.Fatalf("WriteAll error: %v", err)
	}

	rawJSON, err := os.ReadFile(jsonPath)
	if err != nil {
		t.Fatalf("read report.json: %v", err)
	}
	var roundTrip Report
	if err := json.Unmarshal(rawJSON, &roundTrip); err != nil {
		t.Fatalf("unmarshal report.json: %v", err)
	}
	if roundTrip.Version != "0.1.0.42.abcdef1" || roundTrip.Commit != "abcdef1" || roundTrip.Passed {
		t.Fatalf("unexpected JSON round-trip: %+v", roundTrip)
	}

	rawHTML, err := os.ReadFile(htmlPath)
	if err != nil {
		t.Fatalf("read report.html: %v", err)
	}
	htmlStr := string(rawHTML)
	for _, want := range []string{
		"STATUS: FAIL",
		"Failing UI case",
		"admin@acme.test",
		"https://hugo.localtest.me/bots",
		"screenshots/fail.png",
		"0.1.0.42.abcdef1",
		"&lt;script&gt;alert(1)&lt;/script&gt;",
	} {
		if !strings.Contains(htmlStr, want) {
			t.Fatalf("report.html missing %q", want)
		}
	}
	if strings.Contains(htmlStr, "<script>alert(1)</script>") {
		t.Fatal("report.html did not escape script tag")
	}
}

func TestParseDataChecksJSON(t *testing.T) {
	dir := t.TempDir()
	arrFile := filepath.Join(dir, "arr.json")
	if err := os.WriteFile(arrFile, []byte(`[{"id":"d1","name":"Check 1","status":"pass"}]`), 0o644); err != nil {
		t.Fatalf("write arr.json: %v", err)
	}
	cases, err := ParseDataChecksJSON(arrFile)
	if err != nil || len(cases) != 1 || cases[0].Source != SourceData || cases[0].Status != StatusPass {
		t.Fatalf("unexpected array parse result: cases=%+v err=%v", cases, err)
	}

	objFile := filepath.Join(dir, "obj.json")
	if err := os.WriteFile(objFile, []byte(`{"checks":[{"id":"d2","name":"Check 2","status":"fail","error":"hash break"}]}`), 0o644); err != nil {
		t.Fatalf("write obj.json: %v", err)
	}
	cases, err = ParseDataChecksJSON(objFile)
	if err != nil || len(cases) != 1 || cases[0].Status != StatusFail {
		t.Fatalf("unexpected object parse result: cases=%+v err=%v", cases, err)
	}
}
