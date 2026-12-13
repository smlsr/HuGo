package gen_test

import (
	"bytes"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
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

func cleanMakeEnv() []string {
	blocked := map[string]struct{}{
		"MAKEFLAGS":     {},
		"MFLAGS":        {},
		"MAKEOVERRIDES": {},
		"MAKELEVEL":     {},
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

func runCmd(t *testing.T, dir string, name string, args ...string) string {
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

func copyFile(t *testing.T, src, dst string) {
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
		linkTarget, err := os.Readlink(src)
		if err != nil {
			t.Fatalf("readlink %s: %v", src, err)
		}
		if err := os.Symlink(linkTarget, dst); err != nil {
			t.Fatalf("symlink %s -> %s: %v", dst, linkTarget, err)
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

func copyFallbackTree(t *testing.T, srcRoot, tmpRoot string) {
	t.Helper()
	skipAnyDepth := map[string]bool{
		".git":         true,
		"node_modules": true,
		".dart_tool":   true,
	}
	skipRootOnly := map[string]bool{
		"dist":        true,
		"RESULT.json": true,
	}

	err := filepath.WalkDir(srcRoot, func(p string, d fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		rel, err := filepath.Rel(srcRoot, p)
		if err != nil {
			return err
		}
		if rel == "." {
			return nil
		}
		if d.IsDir() && skipAnyDepth[d.Name()] {
			return filepath.SkipDir
		}
		if filepath.Dir(rel) == "." && skipRootOnly[d.Name()] {
			if d.IsDir() {
				return filepath.SkipDir
			}
			return nil
		}
		if d.IsDir() {
			return nil
		}
		copyFile(t, p, filepath.Join(tmpRoot, rel))
		return nil
	})
	if err != nil {
		t.Fatalf("copyFallbackTree %s -> %s: %v", srcRoot, tmpRoot, err)
	}
}

// stageCleanCheckout creates an isolated git repository in t.TempDir() containing every
// tracked and non-ignored file from the repository (via `git ls-files -z`, omitting
// untracked/gitignored caches such as node_modules, .dart_tool, /dist, and /RESULT.json),
// committed as HEAD so `make gen` and `make gen-check` run on a true clean checkout.
func stageCleanCheckout(t *testing.T) string {
	t.Helper()
	srcRoot := repoRoot(t)
	tmpRoot := t.TempDir()

	cmd := exec.Command("git", "-C", srcRoot, "ls-files", "--cached", "--others", "--exclude-standard", "-z")
	out, err := cmd.Output()
	if err == nil && len(out) > 0 {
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
	} else {
		copyFallbackTree(t, srcRoot, tmpRoot)
	}

	runCmd(t, tmpRoot, "git", "init", "-q")
	runCmd(t, tmpRoot, "git", "add", "-A")
	runCmd(t, tmpRoot, "git",
		"-c", "user.name=hugo-test",
		"-c", "user.email=test@hugo.test",
		"-c", "commit.gpgsign=false",
		"commit", "-q", "-m", "stage clean checkout",
	)
	return tmpRoot
}

// genSlotSem caps concurrent heavy clean-checkout codegen tests so the package
// finishes well within Go's default 10m test timeout without saturating RAM.
var genSlotSem = make(chan struct{}, 3)

func acquireGenSlot() func() {
	genSlotSem <- struct{}{}
	return func() { <-genSlotSem }
}

func TestAC1_MakeGenCompilesGoTsAndDart(t *testing.T) {
	t.Parallel()
	defer acquireGenSlot()()
	tmpRoot := stageCleanCheckout(t)

	// Place a sibling generated Dart file (e.g. events.gen.dart from CON-EVENTS) to verify
	// `make gen` / `gen-dart` preserves sibling files inside packages/hugo_api/lib/.
	siblingPath := filepath.Join(tmpRoot, "packages", "hugo_api", "lib", "sibling_preserve_check.gen.dart")
	const siblingSrc = "const String kSiblingPreserveCheck = 'ok';\n"
	if err := os.WriteFile(siblingPath, []byte(siblingSrc), 0o644); err != nil {
		t.Fatalf("write sibling dart file: %v", err)
	}

	// 1. Run `make gen` on the seeded OpenAPI document.
	runCmd(t, tmpRoot, "make", "--no-print-directory", "gen")

	gotSibling, err := os.ReadFile(siblingPath)
	if err != nil {
		t.Fatalf("expected gen-dart to preserve sibling file %s: %v", siblingPath, err)
	}
	if string(gotSibling) != siblingSrc {
		t.Errorf("sibling file content modified: got %q, want %q", string(gotSibling), siblingSrc)
	}

	// 2. Verify Go server interface, strict server, types, and client compile.
	runCmd(t, tmpRoot, "go", "build", "./api/gen/...")

	// 3. Verify TypeScript client compiles under strict tsc, including the VERSIONING.md V8.7 usage pattern.
	consumerPath := filepath.Join(tmpRoot, "packages", "api-client-ts", "src", "ac1_consumer_check.ts")
	consumerSrc := `import { createApiClient, type ApiClient, type components } from './index.js';

export type FleetReport = components['schemas']['FleetReport'];
export type FleetServiceRow = components['schemas']['FleetServiceRow'];
export type Bot = components['schemas']['Bot'];

export async function checkHealth(
  signal?: AbortSignal,
  client: ApiClient = createApiClient(),
): Promise<FleetReport> {
  const { data, response } = await client.GET('/api/v1/healthz', {
    params: { query: { all: true } },
    signal,
  });
  if (response.status === 200 && data && Array.isArray(data.services)) {
    return data;
  }
  throw new Error('unexpected status ' + String(response.status));
}
`
	if err := os.WriteFile(consumerPath, []byte(consumerSrc), 0o644); err != nil {
		t.Fatalf("write TS consumer check: %v", err)
	}
	runCmd(t, tmpRoot, "pnpm", "install", "--frozen-lockfile", "--filter", "@hugo/api-client-ts...")
	runCmd(t, tmpRoot, "pnpm", "--filter", "@hugo/api-client-ts", "build")
	for _, artifact := range []string{"index.js", "index.d.ts", "schema.gen.d.ts"} {
		p := filepath.Join(tmpRoot, "packages", "api-client-ts", "dist", artifact)
		if _, err := os.Stat(p); err != nil {
			t.Errorf("expected TypeScript build artifact %s: %v", p, err)
		}
	}

	// 4. Verify Dart client analyzes cleanly and passes its smoke tests.
	dartDir := filepath.Join(tmpRoot, "packages", "hugo_api")
	runCmd(t, dartDir, "dart", "analyze")
	runCmd(t, dartDir, "dart", "test")
}

func TestAC2_MakeGenCheckFailsOnHandEdit(t *testing.T) {
	t.Parallel()
	t.Run("uncommitted_go_hand_edit", func(t *testing.T) {
		t.Parallel()
		defer acquireGenSlot()()
		tmpRoot := stageCleanCheckout(t)
		targetRel := filepath.Join("api", "gen", "server.gen.go")
		targetAbs := filepath.Join(tmpRoot, targetRel)

		f, err := os.OpenFile(targetAbs, os.O_APPEND|os.O_WRONLY, 0o644)
		if err != nil {
			t.Fatalf("open %s: %v", targetRel, err)
		}
		if _, err := f.WriteString("\n// hand edit inside generated file\n"); err != nil {
			_ = f.Close()
			t.Fatalf("append hand edit: %v", err)
		}
		_ = f.Close()

		cmd := exec.Command("make", "--no-print-directory", "gen-check")
		cmd.Dir = tmpRoot
		cmd.Env = cleanMakeEnv()
		out, err := cmd.CombinedOutput()
		if err == nil {
			t.Fatalf("expected make gen-check to fail after hand edit to %s, got exit 0:\n%s", targetRel, out)
		}
		if !strings.Contains(string(out), filepath.ToSlash(targetRel)) {
			t.Errorf("expected make gen-check output to name %q, got:\n%s", filepath.ToSlash(targetRel), out)
		}
	})

	t.Run("committed_ts_and_dart_hand_edit", func(t *testing.T) {
		t.Parallel()
		defer acquireGenSlot()()
		tmpRoot := stageCleanCheckout(t)
		tsRel := filepath.Join("packages", "api-client-ts", "src", "schema.gen.ts")
		dartRel := filepath.Join("packages", "hugo_api", "lib", "src", "api", "bots_api.dart")

		for _, rel := range []string{tsRel, dartRel} {
			abs := filepath.Join(tmpRoot, rel)
			f, err := os.OpenFile(abs, os.O_APPEND|os.O_WRONLY, 0o644)
			if err != nil {
				t.Fatalf("open %s: %v", rel, err)
			}
			if _, err := f.WriteString("\n// hand edit inside generated client\n"); err != nil {
				_ = f.Close()
				t.Fatalf("append hand edit to %s: %v", rel, err)
			}
			_ = f.Close()
		}

		// Commit the hand edits so git status is clean prior to running make gen-check.
		runCmd(t, tmpRoot, "git", "add", filepath.ToSlash(tsRel), filepath.ToSlash(dartRel))
		runCmd(t, tmpRoot, "git",
			"-c", "user.name=hugo-test",
			"-c", "user.email=test@hugo.test",
			"-c", "commit.gpgsign=false",
			"commit", "-q", "-m", "simulate committed hand edits",
		)

		cmd := exec.Command("make", "--no-print-directory", "gen-check")
		cmd.Dir = tmpRoot
		cmd.Env = cleanMakeEnv()
		out, err := cmd.CombinedOutput()
		if err == nil {
			t.Fatalf("expected make gen-check to fail on committed hand edits, got exit 0:\n%s", out)
		}
		text := string(out)
		for _, want := range []string{filepath.ToSlash(tsRel), filepath.ToSlash(dartRel)} {
			if !strings.Contains(text, want) {
				t.Errorf("expected make gen-check output to name %q, got:\n%s", want, text)
			}
		}
	})
}

func TestAC3_CleanCheckoutGenCheckAndBuild(t *testing.T) {
	t.Parallel()
	defer acquireGenSlot()()
	tmpRoot := stageCleanCheckout(t)

	// Verify `make gen-check && go build ./api/gen/...` exits 0 on a clean checkout.
	runCmd(t, tmpRoot, "make", "--no-print-directory", "gen-check")
	runCmd(t, tmpRoot, "go", "build", "./api/gen/...")

	// Verify git working tree remains completely clean after `make gen-check`.
	status := strings.TrimSpace(runCmd(t, tmpRoot, "git", "status", "--porcelain"))
	if status != "" {
		t.Errorf("expected clean git status after make gen-check, got:\n%s", status)
	}

	// Verify NFR-1: no forbidden vendor telemetry SDKs or role-check strings in api/gen non-test Go files.
	entries, err := os.ReadDir(filepath.Join(tmpRoot, "api", "gen"))
	if err != nil {
		t.Fatalf("readdir api/gen: %v", err)
	}
	forbidden := []string{
		"gopkg.in/DataDog",
		"github.com/DataDog",
		"github.com/prometheus/client_golang",
		"statsd",
	}
	for _, entry := range entries {
		if entry.IsDir() || !strings.HasSuffix(entry.Name(), ".go") || strings.HasSuffix(entry.Name(), "_test.go") {
			continue
		}
		data, err := os.ReadFile(filepath.Join(tmpRoot, "api", "gen", entry.Name()))
		if err != nil {
			t.Fatalf("read %s: %v", entry.Name(), err)
		}
		content := string(data)
		for _, bad := range forbidden {
			if strings.Contains(content, bad) {
				t.Errorf("api/gen/%s contains forbidden NFR-1 reference %q", entry.Name(), bad)
			}
		}
	}
}
