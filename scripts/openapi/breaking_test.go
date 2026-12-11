package main

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func exitCode(err error) int {
	if err == nil {
		return 0
	}
	var exitErr *exec.ExitError
	if errors.As(err, &exitErr) {
		return exitErr.ExitCode()
	}
	return -1
}

func setupBreakingTestRepo(t *testing.T) (repoDir, scriptPath string) {
	t.Helper()
	wd, err := os.Getwd()
	if err != nil {
		t.Fatalf("getwd: %v", err)
	}
	scriptPath = filepath.Join(wd, "breaking.sh")
	repoDir = t.TempDir()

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
  /api/v1/legacy:
    get:
      operationId: getLegacy
      summary: Legacy endpoint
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
`
	changesHeader := "# CHANGES\n\n| id | request (verbatim) | scope | spec pages | docs | seed | tests | issue |\n| --- | --- | --- | --- | --- | --- | --- | --- |\n"
	decisionsHeader := "# DECISIONS\n\n| id | question | answer | who | date | pages changed |\n| --- | --- | --- | --- | --- | --- |\n"

	writeRel := func(rel, content string) {
		t.Helper()
		abs := filepath.Join(repoDir, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(abs), 0o755); err != nil {
			t.Fatalf("mkdir %s: %v", rel, err)
		}
		if err := os.WriteFile(abs, []byte(content), 0o644); err != nil {
			t.Fatalf("write %s: %v", rel, err)
		}
	}

	runGit := func(args ...string) {
		t.Helper()
		cmd := exec.Command("git", args...)
		cmd.Dir = repoDir
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %s failed: %v\n%s", strings.Join(args, " "), err, out)
		}
	}

	writeRel("api/openapi/hugo.v1.yaml", baseSpec)
	writeRel("docs/spec/CHANGES.md", changesHeader)
	writeRel("docs/spec/DECISIONS.md", decisionsHeader)

	runGit("init", "-q", "-b", "main")
	runGit("add", "-A")
	runGit("-c", "user.name=hugo-test", "-c", "user.email=test@hugo.test", "-c", "commit.gpgsign=false", "commit", "-q", "-m", "initial base spec")
	runGit("checkout", "-q", "-b", "feature/breaking-test")

	// Stage an approved breaking change on the branch (breaking spec + CR-001 + API-Breaking trailer).
	writeRel("api/openapi/hugo.v1.yaml", breakingSpec)
	writeRel("docs/spec/CHANGES.md", changesHeader+"| CR-001 | remove legacy | api | CICD.md | none | none | contract | - |\n")
	runGit("add", "-A")
	runGit("-c", "user.name=hugo-test", "-c", "user.email=test@hugo.test", "-c", "commit.gpgsign=false",
		"commit", "-q", "-m", "Remove legacy route\n\nAPI-Breaking: removed /api/v1/legacy per CR-001")

	return repoDir, scriptPath
}

func TestBreakingShOperationalFailuresNeverBypassedByApproval(t *testing.T) {
	repoDir, scriptPath := setupBreakingTestRepo(t)

	writeStub := func(name, body string) string {
		t.Helper()
		p := filepath.Join(t.TempDir(), name)
		if err := os.WriteFile(p, []byte("#!/usr/bin/env bash\n"+body+"\n"), 0o755); err != nil {
			t.Fatalf("write stub %s: %v", name, err)
		}
		return p
	}

	// Sanity check: with real oasdiff, the approved breaking change passes (exit 0).
	cmd := exec.Command("bash", scriptPath, "--base-ref", "main", "--spec", "api/openapi/hugo.v1.yaml")
	cmd.Dir = repoDir
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("expected approved breaking change baseline to pass, got %v:\n%s", err, out)
	}

	cases := []struct {
		name     string
		extraEnv []string
		wantText string
	}{
		{
			name: "oasdiff_exit_1_with_non_json_stderr",
			extraEnv: []string{
				"OASDIFF=" + writeStub("fake-oasdiff-nonjson", `echo "go: module download failed" >&2; exit 1`),
			},
			wantText: "operational failure",
		},
		{
			name: "oasdiff_exit_1_with_empty_json_array",
			extraEnv: []string{
				"OASDIFF=" + writeStub("fake-oasdiff-empty", `echo "[]"; exit 1`),
			},
			wantText: "operational failure",
		},
		{
			name: "oasdiff_exit_102_spec_parse_error",
			extraEnv: []string{
				"OASDIFF=" + writeStub("fake-oasdiff-102", `echo "Error: failed to load spec" >&2; exit 102`),
			},
			wantText: "operational failure",
		},
		{
			name: "oasdiff_exit_0_with_non_json_stdout",
			extraEnv: []string{
				"OASDIFF=" + writeStub("fake-oasdiff-bad0", `echo "not json"; exit 0`),
			},
			wantText: "operational failure",
		},
		{
			name: "go_install_build_failure_when_oasdiff_missing_from_path",
			extraEnv: []string{
				"OASDIFF=oasdiff",
				"OASDIFF_CACHE_DIR=" + t.TempDir(),
				"GO=" + writeStub("fake-go-fail", `echo "go: simulated build failure" >&2; exit 1`),
				// Exclude directories containing oasdiff so the go install fallback is exercised.
				"PATH=" + pathWithoutBinary(t, "oasdiff"),
			},
			wantText: "operational failure",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			c := exec.Command("bash", scriptPath, "--base-ref", "main", "--spec", "api/openapi/hugo.v1.yaml")
			c.Dir = repoDir
			c.Env = mergeEnv(os.Environ(), tc.extraEnv)
			out, err := c.CombinedOutput()
			code := exitCode(err)
			if code != 2 {
				t.Fatalf("expected operational failure exit code 2 even with API-Breaking + CR-001, got %d:\n%s", code, out)
			}
			if !strings.Contains(string(out), tc.wantText) {
				t.Errorf("expected output to contain %q, got:\n%s", tc.wantText, out)
			}
		})
	}
}

func TestBreakingShNormalizesSpecPathAndRejectsEscapes(t *testing.T) {
	repoDir, scriptPath := setupBreakingTestRepo(t)

	// Reset branch to an UNAPPROVED breaking change so any silent skip (exit 0) is caught immediately.
	runGit := func(args ...string) {
		t.Helper()
		cmd := exec.Command("git", args...)
		cmd.Dir = repoDir
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %s failed: %v\n%s", strings.Join(args, " "), err, out)
		}
	}
	runGit("reset", "--hard", "-q", "main")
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
`
	if err := os.WriteFile(filepath.Join(repoDir, "api", "openapi", "hugo.v1.yaml"), []byte(breakingSpec), 0o644); err != nil {
		t.Fatalf("write breaking spec: %v", err)
	}

	cases := []struct {
		name     string
		dir      string
		specArg  string
		wantCode int
		wantText string
	}{
		{
			name:     "dot_slash_relative_path",
			dir:      repoDir,
			specArg:  "./api/openapi/hugo.v1.yaml",
			wantCode: 1,
			wantText: "api-path-removed-without-deprecation",
		},
		{
			name:     "dotdot_unnormalized_path",
			dir:      repoDir,
			specArg:  "api/openapi/../openapi/hugo.v1.yaml",
			wantCode: 1,
			wantText: "api-path-removed-without-deprecation",
		},
		{
			name:     "absolute_path_inside_repo",
			dir:      repoDir,
			specArg:  filepath.Join(repoDir, "api", "openapi", "hugo.v1.yaml"),
			wantCode: 1,
			wantText: "api-path-removed-without-deprecation",
		},
		{
			name:     "invoked_from_subdirectory",
			dir:      filepath.Join(repoDir, "api", "openapi"),
			specArg:  "./hugo.v1.yaml",
			wantCode: 1,
			wantText: "api-path-removed-without-deprecation",
		},
		{
			name:     "path_escaping_repo_root_rejected",
			dir:      repoDir,
			specArg:  filepath.Join(t.TempDir(), "outside.yaml"),
			wantCode: 2,
			wantText: "outside repository root",
		},
		{
			name:     "relative_dotdot_escape_rejected",
			dir:      repoDir,
			specArg:  "../../outside.yaml",
			wantCode: 2,
			wantText: "outside repository root",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			c := exec.Command("bash", scriptPath, "--base-ref", "main", "--spec", tc.specArg)
			c.Dir = tc.dir
			out, err := c.CombinedOutput()
			code := exitCode(err)
			if code != tc.wantCode {
				t.Fatalf("--spec %q: got exit code %d, want %d\noutput:\n%s", tc.specArg, code, tc.wantCode, out)
			}
			if !strings.Contains(string(out), tc.wantText) {
				t.Errorf("--spec %q: output missing %q:\n%s", tc.specArg, tc.wantText, out)
			}
		})
	}
}

func pathWithoutBinary(t *testing.T, binary string) string {
	t.Helper()
	// Create a symlink mirror dir for all binaries in PATH dirs except `binary`
	// so redocly, python3, node, git, tar, etc. remain available while `binary` is hidden.
	shimDir := t.TempDir()
	var filtered []string
	for _, dir := range filepath.SplitList(os.Getenv("PATH")) {
		if dir == "" {
			continue
		}
		if _, err := os.Stat(filepath.Join(dir, binary)); err == nil {
			entries, readErr := os.ReadDir(dir)
			if readErr != nil {
				continue
			}
			for _, e := range entries {
				if e.Name() == binary {
					continue
				}
				dst := filepath.Join(shimDir, e.Name())
				if _, lstatErr := os.Lstat(dst); lstatErr == nil {
					continue
				}
				_ = os.Symlink(filepath.Join(dir, e.Name()), dst)
			}
			filtered = append(filtered, shimDir)
			continue
		}
		filtered = append(filtered, dir)
	}
	return strings.Join(filtered, string(os.PathListSeparator))
}

func mergeEnv(base, overrides []string) []string {
	keys := make(map[string]string, len(overrides))
	for _, kv := range overrides {
		if k, v, ok := strings.Cut(kv, "="); ok {
			keys[k] = v
		}
	}
	out := make([]string, 0, len(base)+len(overrides))
	seen := make(map[string]bool, len(overrides))
	for _, kv := range base {
		k, _, _ := strings.Cut(kv, "=")
		if v, ok := keys[k]; ok {
			out = append(out, k+"="+v)
			seen[k] = true
			continue
		}
		out = append(out, kv)
	}
	for k, v := range keys {
		if !seen[k] {
			out = append(out, k+"="+v)
		}
	}
	return out
}
