// Ticket: VER-DOCS
package docs_test

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"testing"
)

type docsCheckStats struct {
	ScreensSpec           int `json:"screens_spec"`
	ScreensDocumented     int `json:"screens_documented"`
	MakeTargetsDefined    int `json:"make_targets_defined"`
	MakeTargetsDocumented int `json:"make_targets_documented"`
	MarkdownFilesChecked  int `json:"markdown_files_checked"`
	LinksChecked          int `json:"links_checked"`
	CommandsChecked       int `json:"commands_checked"`
	OpenAPIRefsChecked    int `json:"openapi_refs_checked"`
}

type docsCheckReport struct {
	OK     bool           `json:"ok"`
	Stats  docsCheckStats `json:"stats"`
	Errors []string       `json:"errors"`
}

func repoRoot(t *testing.T) string {
	t.Helper()
	_, file, _, ok := runtime.Caller(0)
	if !ok {
		t.Fatal("runtime.Caller failed")
	}
	return filepath.Clean(filepath.Join(filepath.Dir(file), "..", ".."))
}

func runDocsCheck(t *testing.T, root string, extraArgs ...string) (int, string, string) {
	t.Helper()
	script := filepath.Join(root, "scripts", "docs", "check.sh")
	args := append([]string{script, "--root", root}, extraArgs...)
	cmd := exec.Command("bash", args...)
	cmd.Dir = root
	var stdout, stderr strings.Builder
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	err := cmd.Run()
	exitCode := 0
	if err != nil {
		if exitErr, ok := err.(*exec.ExitError); ok {
			exitCode = exitErr.ExitCode()
		} else {
			t.Fatalf("failed to run %s: %v", script, err)
		}
	}
	return exitCode, stdout.String(), stderr.String()
}

// TestVERDOCS_AC1_EveryScreenAndMakeTargetDocumented verifies AC-1:
// Given the docs tree, when scripts/docs/check.sh runs, every S01..S45 screen,
// every make target (including leading-underscore targets), all relative
// links/anchors, CLI/make/bash commands, and OpenAPI route references pass validation.
func TestVERDOCS_AC1_EveryScreenAndMakeTargetDocumented(t *testing.T) {
	t.Parallel()
	root := repoRoot(t)

	code, stdout, stderr := runDocsCheck(t, root, "--json")
	if code != 0 {
		t.Fatalf("scripts/docs/check.sh exited %d\nstdout:\n%s\nstderr:\n%s", code, stdout, stderr)
	}

	var report docsCheckReport
	if err := json.Unmarshal([]byte(stdout), &report); err != nil {
		t.Fatalf("unmarshal check.sh --json output: %v\nraw:\n%s", err, stdout)
	}
	if !report.OK {
		t.Fatalf("expected report.OK=true, errors=%v", report.Errors)
	}
	if report.Stats.ScreensDocumented < 45 || report.Stats.ScreensDocumented != report.Stats.ScreensSpec {
		t.Fatalf("screen coverage mismatch: documented=%d total=%d (want >=45 and equal)", report.Stats.ScreensDocumented, report.Stats.ScreensSpec)
	}
	if report.Stats.MakeTargetsDocumented < 60 || report.Stats.MakeTargetsDocumented != report.Stats.MakeTargetsDefined {
		t.Fatalf("make target coverage mismatch: documented=%d total=%d", report.Stats.MakeTargetsDocumented, report.Stats.MakeTargetsDefined)
	}
	if report.Stats.LinksChecked < 50 {
		t.Fatalf("expected at least 50 verified markdown links, got %d", report.Stats.LinksChecked)
	}
	if report.Stats.CommandsChecked < 50 {
		t.Fatalf("expected at least 50 verified doc commands, got %d", report.Stats.CommandsChecked)
	}
	if report.Stats.OpenAPIRefsChecked < 10 {
		t.Fatalf("expected at least 10 verified OpenAPI references, got %d", report.Stats.OpenAPIRefsChecked)
	}
}

// TestVERDOCS_AC2_MissingScreenOrMakeTargetFailsNamingIt verifies AC-2:
// Given a screen added to docs/spec/SCREENS.md without a user-doc section, or a
// missing make target in docs/technical/README.md, or a broken markdown link /
// stale OpenAPI endpoint / unresolvable OpenAPI $ref / unbounded final screen
// section, scripts/docs/check.sh fails non-zero and names the exact issue.
func TestVERDOCS_AC2_MissingScreenOrMakeTargetFailsNamingIt(t *testing.T) {
	t.Parallel()
	root := repoRoot(t)

	t.Run("missing_screen_in_user_doc_fails_naming_screen", func(t *testing.T) {
		t.Parallel()
		tmpDir := t.TempDir()
		origScreens, err := os.ReadFile(filepath.Join(root, "docs", "spec", "SCREENS.md"))
		if err != nil {
			t.Fatalf("read SCREENS.md: %v", err)
		}
		mutatedScreens := filepath.Join(tmpDir, "SCREENS.md")
		augmented := string(origScreens) + "\n## S99 Phantom Telemetry Screen\n- Route: `/phantom`\n"
		if err := os.WriteFile(mutatedScreens, []byte(augmented), 0o644); err != nil {
			t.Fatalf("write mutated SCREENS.md: %v", err)
		}

		code, stdout, stderr := runDocsCheck(t, root, "--screens", mutatedScreens)
		if code == 0 {
			t.Fatalf("expected scripts/docs/check.sh to fail for undocumented S99, but exited 0\nstdout:\n%s", stdout)
		}
		combined := stdout + "\n" + stderr
		if !strings.Contains(combined, "S99") {
			t.Fatalf("expected failure output to name missing screen S99, got:\n%s", combined)
		}
	})

	t.Run("missing_make_target_in_technical_doc_fails_naming_target", func(t *testing.T) {
		t.Parallel()
		tmpDir := t.TempDir()
		origTech, err := os.ReadFile(filepath.Join(root, "docs", "technical", "README.md"))
		if err != nil {
			t.Fatalf("read docs/technical/README.md: %v", err)
		}
		// Strip references to `ci-local` from the temporary copy.
		stripped := strings.ReplaceAll(string(origTech), "ci-local", "removed-target-placeholder")
		mutatedTech := filepath.Join(tmpDir, "technical-README.md")
		if err := os.WriteFile(mutatedTech, []byte(stripped), 0o644); err != nil {
			t.Fatalf("write mutated technical README: %v", err)
		}

		code, stdout, stderr := runDocsCheck(t, root, "--tech-doc", mutatedTech)
		if code == 0 {
			t.Fatalf("expected scripts/docs/check.sh to fail for missing make target ci-local, exited 0")
		}
		combined := stdout + "\n" + stderr
		if !strings.Contains(combined, "ci-local") {
			t.Fatalf("expected failure output to name missing make target ci-local, got:\n%s", combined)
		}
	})

	t.Run("missing_screenshot_in_user_doc_fails_naming_screen", func(t *testing.T) {
		t.Parallel()
		tmpDir := t.TempDir()
		origUser, err := os.ReadFile(filepath.Join(root, "docs", "user", "README.md"))
		if err != nil {
			t.Fatalf("read docs/user/README.md: %v", err)
		}
		// Remove both the current-build screenshot and design-reference .png on S12.
		mutated := strings.ReplaceAll(string(origUser), "s12-skills-<hash>.png", "removed-image-ref.txt")
		mutated = strings.ReplaceAll(mutated, "S12-skills.png", "removed-design-ref.txt")
		mutatedUser := filepath.Join(tmpDir, "user-README.md")
		if err := os.WriteFile(mutatedUser, []byte(mutated), 0o644); err != nil {
			t.Fatalf("write mutated user README: %v", err)
		}

		code, stdout, stderr := runDocsCheck(t, root, "--user-doc", mutatedUser)
		if code == 0 {
			t.Fatalf("expected scripts/docs/check.sh to fail when S12 screenshot reference is missing, exited 0")
		}
		combined := stdout + "\n" + stderr
		if !strings.Contains(combined, "S12") {
			t.Fatalf("expected failure output to name S12, got:\n%s", combined)
		}
	})

	t.Run("final_screen_s45_section_bounded_before_trailing_headings", func(t *testing.T) {
		t.Parallel()
		tmpDir := t.TempDir()
		origUser, err := os.ReadFile(filepath.Join(root, "docs", "user", "README.md"))
		if err != nil {
			t.Fatalf("read docs/user/README.md: %v", err)
		}
		mutated := strings.ReplaceAll(string(origUser), "s45-token-policies-<hash>.png", "removed-s45-ref.txt")
		mutatedUser := filepath.Join(tmpDir, "user-README.md")
		if err := os.WriteFile(mutatedUser, []byte(mutated), 0o644); err != nil {
			t.Fatalf("write mutated user README: %v", err)
		}

		code, stdout, stderr := runDocsCheck(t, root, "--user-doc", mutatedUser)
		if code == 0 {
			t.Fatalf("expected scripts/docs/check.sh to fail when S45 screenshot reference is missing (must not swallow trailing headings)")
		}
		combined := stdout + "\n" + stderr
		if !strings.Contains(combined, "S45") {
			t.Fatalf("expected failure output to name S45, got:\n%s", combined)
		}
	})

	t.Run("override_user_doc_checked_for_links_and_cr012_tokens", func(t *testing.T) {
		t.Parallel()
		tmpDir := t.TempDir()
		origUser, err := os.ReadFile(filepath.Join(root, "docs", "user", "README.md"))
		if err != nil {
			t.Fatalf("read docs/user/README.md: %v", err)
		}
		mutated := strings.ReplaceAll(string(origUser), "billed_cost_micros", "removed_token") +
			"\nSee [broken](./nonexistent-guide.md).\n"
		mutatedUser := filepath.Join(tmpDir, "user-README.md")
		if err := os.WriteFile(mutatedUser, []byte(mutated), 0o644); err != nil {
			t.Fatalf("write mutated user README: %v", err)
		}

		code, stdout, stderr := runDocsCheck(t, root, "--user-doc", mutatedUser)
		if code == 0 {
			t.Fatalf("expected scripts/docs/check.sh to fail on overridden --user-doc violations")
		}
		combined := stdout + "\n" + stderr
		if !strings.Contains(combined, "billed_cost_micros") || !strings.Contains(combined, "nonexistent-guide.md") {
			t.Fatalf("expected override check to report both missing CR-012 token and broken link, got:\n%s", combined)
		}
	})

	t.Run("broken_openapi_ref_fails_closed", func(t *testing.T) {
		t.Parallel()
		tmpDir := t.TempDir()
		brokenSpec := filepath.Join(tmpDir, "broken.v1.yaml")
		body := "openapi: 3.1.0\npaths:\n  /api/v1/broken:\n    $ref: './paths/does-not-exist.yaml#/broken'\n"
		if err := os.WriteFile(brokenSpec, []byte(body), 0o644); err != nil {
			t.Fatalf("write broken openapi spec: %v", err)
		}

		code, stdout, stderr := runDocsCheck(t, root, "--openapi", brokenSpec)
		if code == 0 {
			t.Fatalf("expected scripts/docs/check.sh to fail closed on broken OpenAPI $ref")
		}
		combined := stdout + "\n" + stderr
		if !strings.Contains(combined, "broken OpenAPI $ref") {
			t.Fatalf("expected failure output to report broken OpenAPI $ref, got:\n%s", combined)
		}
	})
}

// TestVERDOCS_AC3_UserGuideScreenScreenshotsFromCurrentBuildVersion verifies AC-3:
// docs/user/README.md covers every S01..S45 screen, references the real flat
// verification/screenshots/<slug>-<hash>.png output path produced by make verify,
// and preserves the dynamic build version stamp without hard-coding a stale build number.
func TestVERDOCS_AC3_UserGuideScreenScreenshotsFromCurrentBuildVersion(t *testing.T) {
	t.Parallel()
	root := repoRoot(t)

	raw, err := os.ReadFile(filepath.Join(root, "docs", "user", "README.md"))
	if err != nil {
		t.Fatalf("read docs/user/README.md: %v", err)
	}
	content := string(raw)

	versionBytes, err := os.ReadFile(filepath.Join(root, "VERSION"))
	if err != nil {
		t.Fatalf("read VERSION: %v", err)
	}
	baseVersion := strings.TrimSpace(string(versionBytes))
	if !strings.Contains(content, "scripts/buildinfo.sh") {
		t.Fatalf("docs/user/README.md must reference scripts/buildinfo.sh for build-stamped screenshot versions")
	}
	if baseVersion == "" {
		t.Fatal("root VERSION file must not be empty")
	}

	sectionRe := regexp.MustCompile(`(?m)^### (S\d{2})\b`)
	nextHeadingRe := regexp.MustCompile(`(?m)^#{1,3}\s+`)
	matches := sectionRe.FindAllStringSubmatchIndex(content, -1)
	if len(matches) < 45 {
		t.Fatalf("expected at least 45 Snn screen sections in docs/user/README.md, got %d", len(matches))
	}

	shotRe := regexp.MustCompile(`verification/screenshots/[a-z0-9-]+-<hash>\.(png|webp|jpg)`)
	seen := make(map[string]bool, len(matches))
	for _, loc := range matches {
		sid := content[loc[2]:loc[3]]
		seen[sid] = true
		end := len(content)
		if nxt := nextHeadingRe.FindStringIndex(content[loc[1]:]); nxt != nil {
			end = loc[1] + nxt[0]
		}
		block := content[loc[0]:end]
		if !shotRe.MatchString(block) {
			t.Errorf("screen section %s in docs/user/README.md is missing a flat verification/screenshots/<slug>-<hash>.png reference", sid)
		}
	}
	for n := 1; n <= 45; n++ {
		sid := "S" + string(rune('0'+n/10)) + string(rune('0'+n%10))
		if !seen[sid] {
			t.Errorf("missing screen section %s in docs/user/README.md", sid)
		}
	}
}

// TestVERDOCS_AC4_CleanCheckoutDocsCheckAndOverlayFreshness verifies AC-4:
// Running `bash scripts/docs/check.sh` directly from a clean checkout exits 0,
// all required ADRs, runbooks, user/operator/developer/technical guides exist,
// and CR-007 / CR-009 / CR-010 / CR-012 documentation deliverables are present
// while leaving root INSTALL.md untouched (owned by CR-019).
func TestVERDOCS_AC4_CleanCheckoutDocsCheckAndOverlayFreshness(t *testing.T) {
	t.Parallel()
	root := repoRoot(t)

	code, stdout, stderr := runDocsCheck(t, root)
	if code != 0 {
		t.Fatalf("bash scripts/docs/check.sh exited %d\nstdout:\n%s\nstderr:\n%s", code, stdout, stderr)
	}
	if !strings.Contains(stdout, "docs/check: PASS") {
		t.Fatalf("expected PASS summary from check.sh, got:\n%s", stdout)
	}

	requiredFiles := []string{
		"docs/user/README.md",
		"docs/user/getting-started.md",
		"docs/user/model-selection-profiles.md",
		"docs/user/browser-backends.md",
		"docs/user/usage-billing.md",
		"docs/operator/README.md",
		"docs/developer/README.md",
		"docs/technical/README.md",
		"docs/technical/model-router-staging.md",
		"docs/runbooks/README.md",
		"docs/runbooks/deploy.md",
		"docs/runbooks/rollback.md",
		"docs/runbooks/failover.md",
		"docs/runbooks/restore-from-backup.md",
		"docs/runbooks/rotate-keys.md",
		"docs/runbooks/revoke-plugin.md",
		"docs/runbooks/inference-outage.md",
		"docs/runbooks/browser-mcp-byok-vpn.md",
		"docs/runbooks/force-update-gate.md",
		"docs/adr/README.md",
		"docs/adr/001-flutter-client.md",
		"docs/adr/002-gke-autopilot-cloud-runtime.md",
		"docs/adr/003-bifrost-llm-gateway.md",
		"docs/adr/004-dual-schedulers.md",
		"docs/adr/005-cloud-mcp-gateway.md",
		"docs/adr/006-five-part-versioning.md",
	}
	for _, rel := range requiredFiles {
		info, err := os.Stat(filepath.Join(root, rel))
		if err != nil {
			t.Errorf("required doc file missing: %s (%v)", rel, err)
			continue
		}
		if info.Size() == 0 {
			t.Errorf("required doc file is empty: %s", rel)
		}
	}

	// Guardrail: root INSTALL.md is owned by CR-019 (now merged on main);
	// VER-DOCS must never shadow it under docs/.
	for _, shadow := range []string{"docs/INSTALL.md", "docs/operator/INSTALL.md", "docs/user/INSTALL.md"} {
		if _, err := os.Stat(filepath.Join(root, shadow)); err == nil {
			t.Errorf("guardrail violation: %s shadows CR-019 root INSTALL.md", shadow)
		}
	}
}
