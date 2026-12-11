package core_test

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func repoRoot(t *testing.T) string {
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

func TestAC1_MakeHelpListsCoreTargets(t *testing.T) {
	root := repoRoot(t)

	makefileBytes, err := os.ReadFile(filepath.Join(root, "Makefile"))
	if err != nil {
		t.Fatalf("read Makefile: %v", err)
	}
	if got := strings.TrimSpace(string(makefileBytes)); got != "include make/*/*.mk" {
		t.Fatalf("Makefile must only include make/*/*.mk, got %q", got)
	}

	cmd := exec.Command("make", "--no-print-directory", "help")
	cmd.Dir = root
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("make help failed: %v\n%s", err, out)
	}

	text := string(out)
	for _, target := range []string{"help", "fmt", "lint", "test", "gen"} {
		if !strings.Contains(text, "  "+target+" ") {
			t.Errorf("make help output missing core target %q:\n%s", target, text)
		}
	}
}

func envWithout(env []string, drop ...string) []string {
	blocked := make(map[string]struct{}, len(drop))
	for _, k := range drop {
		blocked[k] = struct{}{}
	}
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

func TestAC2_MakeLintFailsOnOldGo(t *testing.T) {
	root := repoRoot(t)

	cases := []struct {
		name    string
		version string
	}{
		{name: "go1.22.2", version: "go version go1.22.2 linux/amd64"},
		{name: "go1.25.9", version: "go version go1.25.9 linux/amd64"},
		{name: "go1.26.0", version: "go version go1.26.0 linux/amd64"},
		{name: "go1.26.11", version: "go version go1.26.11 linux/amd64"},
		{name: "go1.26rc1", version: "go version go1.26rc1 linux/amd64"},
	}

	baseEnv := envWithout(os.Environ(), "GO", "MAKEFLAGS", "MFLAGS", "MAKEOVERRIDES", "PATH")

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			binDir := t.TempDir()
			stubGo := filepath.Join(binDir, "go")
			script := "#!/usr/bin/env bash\necho '" + tc.version + "'\n"
			if err := os.WriteFile(stubGo, []byte(script), 0o755); err != nil {
				t.Fatalf("write stub go: %v", err)
			}

			cmd := exec.Command("make", "--no-print-directory", "lint")
			cmd.Dir = root
			cmd.Env = append(append([]string(nil), baseEnv...), "PATH="+binDir+string(os.PathListSeparator)+os.Getenv("PATH"))

			start := time.Now()
			out, err := cmd.CombinedOutput()
			elapsed := time.Since(start)

			if err == nil {
				t.Fatalf("expected make lint to fail for %s, got success:\n%s", tc.version, out)
			}
			if elapsed >= 5*time.Second {
				t.Errorf("expected failure in under 5s, took %s", elapsed)
			}

			text := string(out)
			if !strings.Contains(text, "need go 1.26.12") {
				t.Errorf("expected output to contain %q, got:\n%s", "need go 1.26.12", text)
			}
			if !strings.Contains(text, "go install golang.org/dl/go1.26.12@latest") {
				t.Errorf("expected output to contain install command, got:\n%s", text)
			}
		})
	}
}

func TestAC3_MakeLintAndGoBuildCleanCheckout(t *testing.T) {
	root := repoRoot(t)

	if _, err := os.Stat(filepath.Join(root, "go.work")); !os.IsNotExist(err) {
		t.Fatalf("go.work must not exist in repository")
	}

	goModBytes, err := os.ReadFile(filepath.Join(root, "go.mod"))
	if err != nil {
		t.Fatalf("read go.mod: %v", err)
	}
	goMod := string(goModBytes)
	for _, want := range []string{
		"module github.com/hugo-ai/hugo",
		"go 1.26.0",
		"toolchain go1.26.12",
	} {
		if !strings.Contains(goMod, want) {
			t.Errorf("go.mod missing %q:\n%s", want, goMod)
		}
	}

	pnpmBytes, err := os.ReadFile(filepath.Join(root, "pnpm-workspace.yaml"))
	if err != nil {
		t.Fatalf("read pnpm-workspace.yaml: %v", err)
	}
	pnpmWorkspace := string(pnpmBytes)
	for _, ws := range []string{"apps/web", "apps/extension", "packages/*"} {
		if !strings.Contains(pnpmWorkspace, ws) {
			t.Errorf("pnpm-workspace.yaml missing workspace %q:\n%s", ws, pnpmWorkspace)
		}
	}

	turboBytes, err := os.ReadFile(filepath.Join(root, "turbo.json"))
	if err != nil {
		t.Fatalf("read turbo.json: %v", err)
	}
	var turbo struct {
		Tasks map[string]json.RawMessage `json:"tasks"`
	}
	if err := json.Unmarshal(turboBytes, &turbo); err != nil {
		t.Fatalf("parse turbo.json: %v", err)
	}
	for _, task := range []string{"build", "test", "lint"} {
		if _, ok := turbo.Tasks[task]; !ok {
			t.Errorf("turbo.json missing task %q", task)
		}
	}

	cmdReadmeBytes, err := os.ReadFile(filepath.Join(root, "cmd", "README.md"))
	if err != nil {
		t.Fatalf("read cmd/README.md: %v", err)
	}
	cmdReadme := string(cmdReadmeBytes)
	for _, want := range []string{
		"hugod",
		"hugo-cloud",
		"hugo-boxd",
		"`hugo`",
		"hugo-fakes",
		"hugo-healthshim",
		"wire.go",
		"append-only",
	} {
		if !strings.Contains(cmdReadme, want) {
			t.Errorf("cmd/README.md missing %q", want)
		}
	}

	codeownersBytes, err := os.ReadFile(filepath.Join(root, ".github", "CODEOWNERS"))
	if err != nil {
		t.Fatalf("read .github/CODEOWNERS: %v", err)
	}
	codeowners := string(codeownersBytes)
	for _, want := range []string{"@smlsr", "/HUGO/**", "READ-ONLY", "/make/", "/cmd/", "/internal/", "/docs/"} {
		if !strings.Contains(codeowners, want) {
			t.Errorf(".github/CODEOWNERS missing %q", want)
		}
	}

	lintCmd := exec.Command("make", "--no-print-directory", "lint")
	lintCmd.Dir = root
	if out, err := lintCmd.CombinedOutput(); err != nil {
		t.Fatalf("make lint failed: %v\n%s", err, out)
	}

	goBin := os.Getenv("GO")
	if goBin == "" {
		goBin = "go"
	}
	buildCmd := exec.Command(goBin, "build", "./...")
	buildCmd.Dir = root
	if out, err := buildCmd.CombinedOutput(); err != nil {
		t.Fatalf("%s build ./... failed: %v\n%s", goBin, err, out)
	}
}
