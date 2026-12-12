// Acceptance tests for SKL-LOADER (`internal/skills/loader/`).
package loader

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"

	"github.com/hugo-ai/hugo/internal/agent/contextasm"
	"github.com/hugo-ai/hugo/internal/agent/loop"
	"github.com/hugo-ai/hugo/internal/telemetry"
	"github.com/hugo-ai/hugo/pkg/ports"
)

func repoRoot(t *testing.T) string {
	t.Helper()
	_, file, _, ok := runtime.Caller(0)
	if !ok {
		t.Fatal("failed to locate caller path")
	}
	return filepath.Clean(filepath.Join(filepath.Dir(file), "..", "..", ".."))
}

func writeFile(t *testing.T, base, rel, content string, mode os.FileMode) {
	t.Helper()
	full := filepath.Join(base, filepath.FromSlash(rel))
	if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
		t.Fatalf("mkdir %s: %v", rel, err)
	}
	if err := os.WriteFile(full, []byte(content), mode); err != nil {
		t.Fatalf("write %s: %v", rel, err)
	}
}

func shaHex(s string) string {
	sum := sha256.Sum256([]byte(s))
	return hex.EncodeToString(sum[:])
}

func TestAC1_LoadExampleSkillFolder(t *testing.T) {
	exampleDir := filepath.Join(repoRoot(t), "examples", "skills", "linkedin-post")

	first, err := Load(exampleDir)
	if err != nil {
		t.Fatalf("Load(%s) failed: %v", exampleDir, err)
	}
	second, err := Load(exampleDir)
	if err != nil {
		t.Fatalf("second Load(%s) failed: %v", exampleDir, err)
	}

	if first.Name != "linkedin-post" {
		t.Fatalf("Name = %q, want %q", first.Name, "linkedin-post")
	}
	wantDesc := "Publish a text post, optionally with one image, to the signed-in LinkedIn account. Use when the user asks to post, share or announce something on LinkedIn."
	if first.Description != wantDesc {
		t.Fatalf("Description = %q, want %q", first.Description, wantDesc)
	}
	if !strings.Contains(first.Body(), "# Post to LinkedIn") || !strings.Contains(first.Body(), "## If something fails") {
		t.Fatalf("Body missing expected markdown sections: %q", first.Body())
	}
	if first.Source != SourceAuthored {
		t.Fatalf("default Source = %q, want %q", first.Source, SourceAuthored)
	}
	if first.Scope != ScopeBot {
		t.Fatalf("default Scope = %q, want %q", first.Scope, ScopeBot)
	}
	if first.Revision != 1 {
		t.Fatalf("default Revision = %d, want 1", first.Revision)
	}

	// Verify manifest.json fields.
	if first.Manifest == nil {
		t.Fatal("Manifest is nil; want populated manifest from examples/skills/linkedin-post/manifest.json")
	}
	if first.Manifest.ID != "linkedin-post" || first.Manifest.Version != "1.2.0" {
		t.Fatalf("Manifest ID/Version = %q/%q, want linkedin-post/1.2.0", first.Manifest.ID, first.Manifest.Version)
	}
	if len(first.Manifest.TriggerTerms) != 2 || first.Manifest.TriggerTerms[0] != "linkedin post" {
		t.Fatalf("Manifest.TriggerTerms = %v", first.Manifest.TriggerTerms)
	}
	if len(first.Manifest.RequiredCapabilities) != 1 || first.Manifest.RequiredCapabilities[0] != "browser" {
		t.Fatalf("Manifest.RequiredCapabilities = %v", first.Manifest.RequiredCapabilities)
	}
	if len(first.Manifest.Sites) != 1 || first.Manifest.Sites[0] != "linkedin.com" {
		t.Fatalf("Manifest.Sites = %v", first.Manifest.Sites)
	}
	if len(first.Manifest.ActionKinds) != 1 || first.Manifest.ActionKinds[0] != "publish" {
		t.Fatalf("Manifest.ActionKinds = %v", first.Manifest.ActionKinds)
	}
	if first.Manifest.Pace == nil || first.Manifest.Pace.MinDelayMs != 800 || first.Manifest.Pace.MaxActionsPerMinute != 20 {
		t.Fatalf("Manifest.Pace = %+v", first.Manifest.Pace)
	}
	if len(first.Manifest.Parameters) == 0 {
		t.Fatal("Manifest.Parameters should be populated")
	}

	// Verify replay.yaml fields.
	if first.Replay == nil {
		t.Fatal("Replay is nil; want populated replay from examples/skills/linkedin-post/replay.yaml")
	}
	if first.Replay.Version != 1 || first.Replay.StartURL != "https://www.linkedin.com/feed/" {
		t.Fatalf("Replay Version/StartURL = %d/%q", first.Replay.Version, first.Replay.StartURL)
	}
	if len(first.Replay.Steps) != 4 {
		t.Fatalf("Replay.Steps len = %d, want 4", len(first.Replay.Steps))
	}
	if first.Replay.Steps[0].ID != "open-composer" || first.Replay.Steps[0].Do != ReplayClick ||
		first.Replay.Steps[0].Expect == nil || first.Replay.Steps[0].Expect.WithinMS != 5000 {
		t.Fatalf("Replay step 0 mismatch: %+v", first.Replay.Steps[0])
	}
	if first.Replay.Steps[2].ID != "confirm" || first.Replay.Steps[2].Do != ReplayApprove || first.Replay.Steps[2].Summary != "Post to LinkedIn" {
		t.Fatalf("Replay step 2 mismatch: %+v", first.Replay.Steps[2])
	}
	if first.Replay.Steps[3].ID != "post" || !first.Replay.Steps[3].NoRetry {
		t.Fatalf("Replay step 3 mismatch: %+v", first.Replay.Steps[3])
	}

	// Verify deterministic folder digest.
	if !strings.HasPrefix(first.Digest, "sha256:") || !ports.IsValidSHA256(strings.TrimPrefix(first.Digest, "sha256:")) {
		t.Fatalf("Digest = %q, want sha256:<64hex>", first.Digest)
	}
	if first.Digest != second.Digest {
		t.Fatalf("Digest not stable across loads: %q vs %q", first.Digest, second.Digest)
	}
	if len(first.Files) != 3 {
		t.Fatalf("Files len = %d, want 3 (SKILL.md, manifest.json, replay.yaml)", len(first.Files))
	}
	// Verify LoadFiles reproduces the exact same digest from raw bytes.
	var inputs []InputFile
	for _, bf := range first.Files {
		raw, rerr := first.ReadFile(bf.Path)
		if rerr != nil {
			t.Fatalf("ReadFile(%s): %v", bf.Path, rerr)
		}
		inputs = append(inputs, InputFile{Path: bf.Path, Content: raw, Mode: bf.Mode})
	}
	fromMem, err := LoadFiles("linkedin-post", inputs)
	if err != nil {
		t.Fatalf("LoadFiles failed: %v", err)
	}
	if fromMem.Digest != first.Digest {
		t.Fatalf("LoadFiles digest %q != disk Load digest %q", fromMem.Digest, first.Digest)
	}
}

func TestAC2_MissingDescriptionReturnsErrMissingFrontMatterNamingFolder(t *testing.T) {
	cases := []struct {
		name    string
		folder  string
		skillMD string
		wantSub string
	}{
		{
			name:    "missing_description",
			folder:  "broken-no-description",
			skillMD: "---\nname: broken-skill\n---\n\n# Steps\n1. Do work.\n",
			wantSub: "description",
		},
		{
			name:    "blank_description",
			folder:  "broken-blank-description",
			skillMD: "---\nname: broken-skill\ndescription: \"   \"\n---\n\n# Steps\n",
			wantSub: "description",
		},
		{
			name:    "null_description",
			folder:  "broken-null-description",
			skillMD: "---\nname: broken-skill\ndescription: null\n---\n\n# Steps\n",
			wantSub: "description",
		},
		{
			name:    "missing_name",
			folder:  "broken-no-name",
			skillMD: "---\ndescription: A valid description without a name.\n---\n\n# Steps\n",
			wantSub: "name",
		},
		{
			name:    "no_front_matter_delimiters",
			folder:  "broken-no-frontmatter",
			skillMD: "# Just Markdown\nNo YAML block here.\n",
			wantSub: "front matter",
		},
		{
			name:    "unterminated_front_matter",
			folder:  "broken-unterminated",
			skillMD: "---\nname: broken-skill\ndescription: Never closed\n",
			wantSub: "front matter",
		},
		{
			name:    "empty_front_matter",
			folder:  "broken-empty-fm",
			skillMD: "---\n---\n\n# Body\n",
			wantSub: "front matter",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			dir := filepath.Join(t.TempDir(), tc.folder)
			writeFile(t, dir, "SKILL.md", tc.skillMD, 0o644)

			sk, err := Load(dir)
			if err == nil {
				t.Fatalf("Load(%s) succeeded unexpectedly: %+v", dir, sk)
			}
			if !errors.Is(err, ErrMissingFrontMatter) {
				t.Fatalf("Load(%s) err = %v, want ErrMissingFrontMatter", dir, err)
			}
			if !errors.Is(err, ports.ErrInvalidInput) {
				t.Fatalf("Load(%s) err = %v, want wrapped ports.ErrInvalidInput", dir, err)
			}
			if !strings.Contains(err.Error(), tc.folder) {
				t.Fatalf("Load(%s) err = %q, must name folder %q", dir, err.Error(), tc.folder)
			}
			if !strings.Contains(strings.ToLower(err.Error()), tc.wantSub) {
				t.Fatalf("Load(%s) err = %q, expected substring %q", dir, err.Error(), tc.wantSub)
			}
		})
	}
}

func TestAC3_SourcesLimitsIndexSkillUseAndTelemetry(t *testing.T) {
	t.Run("oversized_description_and_name_limits", func(t *testing.T) {
		base := t.TempDir()

		// Exact 80-rune name and 2000-rune description (using multi-byte runes) must succeed.
		okDir := filepath.Join(base, "exact-limits")
		exactName := strings.Repeat("é", MaxNameRunes)
		exactDesc := strings.Repeat("ü", MaxDescriptionRunes)
		writeFile(t, okDir, "SKILL.md", fmt.Sprintf("\xef\xbb\xbf---\r\nname: %s\r\ndescription: %s\r\n---\r\n\r\n# Exact\r\n", exactName, exactDesc), 0o644)
		sk, err := Load(okDir)
		if err != nil {
			t.Fatalf("exact limits Load failed: %v", err)
		}
		if sk.Name != exactName || sk.Description != exactDesc {
			t.Fatalf("exact limits mismatch: len(name)=%d len(desc)=%d", len(sk.Name), len(sk.Description))
		}
		if sk.Manifest != nil || sk.Replay != nil {
			t.Fatalf("optional manifest/replay should be nil when absent")
		}

		// 2001-rune description must fail with ErrDescriptionTooLong naming the folder.
		longDescDir := filepath.Join(base, "oversized-desc")
		writeFile(t, longDescDir, "SKILL.md", fmt.Sprintf("---\nname: long-desc\ndescription: %s\n---\n\n# Body\n", strings.Repeat("a", MaxDescriptionRunes+1)), 0o644)
		_, err = Load(longDescDir)
		if !errors.Is(err, ErrDescriptionTooLong) || !strings.Contains(err.Error(), "oversized-desc") {
			t.Fatalf("oversized desc err = %v, want ErrDescriptionTooLong naming folder", err)
		}

		// 81-rune name must fail with ErrNameTooLong naming the folder.
		longNameDir := filepath.Join(base, "oversized-name")
		writeFile(t, longNameDir, "SKILL.md", fmt.Sprintf("---\nname: %s\ndescription: ok\n---\n\n# Body\n", strings.Repeat("n", MaxNameRunes+1)), 0o644)
		_, err = Load(longNameDir)
		if !errors.Is(err, ErrNameTooLong) || !strings.Contains(err.Error(), "oversized-name") {
			t.Fatalf("oversized name err = %v, want ErrNameTooLong naming folder", err)
		}

		// Malformed YAML front matter, non-mapping front matter, duplicate keys, and control chars.
		badYAML := filepath.Join(base, "bad-yaml")
		writeFile(t, badYAML, "SKILL.md", "---\nname: [broken\ndescription: ok\n---\n", 0o644)
		if _, err := Load(badYAML); !errors.Is(err, ErrInvalidFrontMatter) {
			t.Fatalf("bad YAML err = %v, want ErrInvalidFrontMatter", err)
		}

		dupKey := filepath.Join(base, "dup-key")
		writeFile(t, dupKey, "SKILL.md", "---\nname: a\nname: b\ndescription: ok\n---\n", 0o644)
		if _, err := Load(dupKey); !errors.Is(err, ErrInvalidFrontMatter) {
			t.Fatalf("dup key err = %v, want ErrInvalidFrontMatter", err)
		}

		ctrlName := filepath.Join(base, "ctrl-name")
		writeFile(t, ctrlName, "SKILL.md", "---\nname: \"bad\\nname\"\ndescription: ok\n---\n", 0o644)
		if _, err := Load(ctrlName); !errors.Is(err, ErrInvalidFrontMatter) {
			t.Fatalf("control char name err = %v, want ErrInvalidFrontMatter", err)
		}
	})

	t.Run("all_five_sources_and_scopes", func(t *testing.T) {
		dir := filepath.Join(t.TempDir(), "src-skill")
		writeFile(t, dir, "SKILL.md", "---\nname: src-skill\ndescription: Test source enum.\n---\n\n# Body\n", 0o644)

		for _, src := range AllSources() {
			sk, err := Load(dir, WithSource(src), WithScope(ScopeAccount), WithRevision(3))
			if err != nil {
				t.Fatalf("Load(source=%s) failed: %v", src, err)
			}
			if sk.Source != src || sk.Scope != ScopeAccount || sk.Revision != 3 {
				t.Fatalf("got source=%s scope=%s rev=%d", sk.Source, sk.Scope, sk.Revision)
			}
		}

		if _, err := Load(dir, WithSource(Source("unknown"))); !errors.Is(err, ErrInvalidSource) {
			t.Fatalf("invalid source err = %v, want ErrInvalidSource", err)
		}
		if _, err := Load(dir, WithScope(Scope("global"))); !errors.Is(err, ErrInvalidScope) {
			t.Fatalf("invalid scope err = %v, want ErrInvalidScope", err)
		}
		if _, err := Load(dir, WithRevision(0)); !errors.Is(err, ports.ErrInvalidInput) {
			t.Fatalf("zero revision err = %v, want ports.ErrInvalidInput", err)
		}
	})

	t.Run("per_bot_index_progressive_disclosure_skill_use_and_concurrency", func(t *testing.T) {
		var logBuf bytes.Buffer
		logger := telemetry.NewLogger(
			"hugod",
			telemetry.WithLogOutput(&logBuf),
			telemetry.WithDisableOTelLogBridge(),
		)

		skillsRoot := t.TempDir()
		alphaDir := filepath.Join(skillsRoot, "alpha-report")
		writeFile(t, alphaDir, "SKILL.md", "---\nname: alpha-report\ndescription: Build the weekly alpha status report.\n---\n\n# Alpha Report Body\nSECRET-STEP-INSTRUCTION-42\n", 0o644)
		writeFile(t, alphaDir, "manifest.json", `{"id":"alpha-report","version":"1.0.0","triggerTerms":["weekly alpha","status report"]}`, 0o644)
		writeFile(t, alphaDir, "references/template.md", "# Template\n", 0o644)

		betaDir := filepath.Join(skillsRoot, "beta-triage")
		writeFile(t, betaDir, "SKILL.md", "---\nname: beta-triage\ndescription: Triage incoming beta tickets.\n---\n\n# Beta Triage Body\n", 0o644)

		idx := NewIndex(
			WithIndexLogger(logger),
			WithIndexIdentity("01ACCT00000000000000000001", "01BOT000000000000000000001"),
		)
		loaded, err := idx.LoadDir(skillsRoot, WithSource(SourceAuthored), WithLogger(logger), WithLogContext("01ACCT00000000000000000001", "01BOT000000000000000000001", "run_init"))
		if err != nil {
			t.Fatalf("LoadDir failed: %v", err)
		}
		if len(loaded) != 2 || idx.Len() != 2 {
			t.Fatalf("loaded=%d idx.Len=%d, want 2", len(loaded), idx.Len())
		}

		// Duplicate Add must return ports.ErrConflict; Put replaces cleanly.
		if err := idx.Add(loaded[0]); !errors.Is(err, ports.ErrConflict) {
			t.Fatalf("duplicate Add err = %v, want ports.ErrConflict", err)
		}

		// Progressive disclosure: Summaries and PromptSection include ONLY name & description, never body.
		summaries := idx.Summaries()
		if len(summaries) != 2 || summaries[0].Name != "alpha-report" || summaries[1].Name != "beta-triage" {
			t.Fatalf("Summaries = %+v", summaries)
		}
		promptSection := idx.PromptSection()
		if !strings.Contains(promptSection, "alpha-report") || !strings.Contains(promptSection, "Build the weekly alpha status report.") {
			t.Fatalf("PromptSection missing summary info: %s", promptSection)
		}
		if strings.Contains(promptSection, "SECRET-STEP-INSTRUCTION-42") {
			t.Fatalf("PromptSection leaked SKILL.md body: %s", promptSection)
		}

		// Verify compatibility with contextasm.Assemble.
		tc, err := contextasm.Assemble(context.Background(), contextasm.Input{
			Model:  "test-model",
			Skills: summaries,
			Tools:  []ports.ToolSpec{SkillUseToolSpec()},
		})
		if err != nil {
			t.Fatalf("contextasm.Assemble failed: %v", err)
		}
		reqBytes, err := contextasm.MarshalRequest(tc.Request())
		if err != nil {
			t.Fatalf("MarshalRequest failed: %v", err)
		}
		if !strings.Contains(string(reqBytes), "alpha-report") || strings.Contains(string(reqBytes), "SECRET-STEP-INSTRUCTION-42") {
			t.Fatalf("assembled TurnRequest did not preserve progressive disclosure")
		}

		// Trigger matching.
		matched := idx.MatchTrigger("Please draft the Weekly Alpha summary")
		if len(matched) != 1 || matched[0].Name != "alpha-report" {
			t.Fatalf("MatchTrigger = %+v, want [alpha-report]", matched)
		}

		// skill_use(name) loads the body on demand via Index.SkillUse and ToolRegistry dispatch.
		body, err := idx.SkillUse(context.Background(), "alpha-report")
		if err != nil {
			t.Fatalf("SkillUse failed: %v", err)
		}
		if !strings.Contains(body, "SECRET-STEP-INSTRUCTION-42") {
			t.Fatalf("SkillUse body missing instructions: %q", body)
		}

		if _, err := idx.SkillUse(context.Background(), "does-not-exist"); !errors.Is(err, ErrSkillNotFound) || !errors.Is(err, ports.ErrNotFound) {
			t.Fatalf("unknown SkillUse err = %v, want ErrSkillNotFound", err)
		}

		reg := loop.NewToolRegistry()
		if err := idx.RegisterSkillUseTool(reg); err != nil {
			t.Fatalf("RegisterSkillUseTool failed: %v", err)
		}
		regTool, ok := reg.Lookup(SkillUseToolName)
		if !ok || regTool.Class != loop.ToolClassSkill || regTool.ActionKind != ports.ActionKindRead {
			t.Fatalf("registered skill_use tool metadata mismatch: %+v ok=%v", regTool, ok)
		}

		toolRes, err := reg.Dispatch(context.Background(), loop.ToolContext{
			AccountID: "01ACCT00000000000000000001",
			BotID:     "01BOT000000000000000000001",
			RunID:     "run_skill_use_1",
			Call: ports.ToolCall{
				ID:        "call_1",
				Name:      SkillUseToolName,
				Arguments: json.RawMessage(`{"name":"alpha-report"}`),
			},
		})
		if err != nil || toolRes.IsError {
			t.Fatalf("skill_use dispatch failed: res=%+v err=%v", toolRes, err)
		}
		if !strings.Contains(toolRes.Content, "SECRET-STEP-INSTRUCTION-42") || !strings.Contains(toolRes.Content, "references/template.md") {
			t.Fatalf("skill_use tool content missing body or references: %s", toolRes.Content)
		}

		// Concurrent reads/writes under -race.
		var wg sync.WaitGroup
		for i := range 8 {
			wg.Add(1)
			go func(n int) {
				defer wg.Done()
				for range 20 {
					_ = idx.Summaries()
					_ = idx.Entries()
					_, _ = idx.Use(context.Background(), "alpha-report")
					_ = idx.PromptSection()
				}
				if n%2 == 0 {
					_ = idx.Put(loaded[1])
				}
			}(i)
		}
		wg.Wait()

		// Verify structured skl.skl_loader JSON log lines contain required fields and never leak body.
		logLines := strings.Split(strings.TrimSpace(logBuf.String()), "\n")
		if len(logLines) == 0 {
			t.Fatal("expected structured skl.skl_loader log lines")
		}
		sawSkillUseRun := false
		for _, line := range logLines {
			if strings.Contains(line, "SECRET-STEP-INSTRUCTION-42") {
				t.Fatalf("structured log leaked skill body: %s", line)
			}
			var rec map[string]any
			if err := json.Unmarshal([]byte(line), &rec); err != nil {
				t.Fatalf("invalid JSON log line: %v (%s)", err, line)
			}
			if rec["msg"] != LogEvent {
				continue
			}
			for _, field := range []string{"ts", "level", "msg", "service", "version", "commit", "trace_id", "span_id", "account_id", "bot_id", "run_id", "outcome"} {
				if _, exists := rec[field]; !exists {
					t.Fatalf("log line missing required field %q: %s", field, line)
				}
			}
			if rec["run_id"] == "run_skill_use_1" && rec["outcome"] == "ok" {
				sawSkillUseRun = true
			}
		}
		if !sawSkillUseRun {
			t.Fatalf("did not find skl.skl_loader event for run_skill_use_1 in logs:\n%s", logBuf.String())
		}
	})
}

func TestAC4_MultiFileBundleScriptsDigestsAndPathEscape(t *testing.T) {
	t.Run("multi_file_bundle_scripts_and_digests", func(t *testing.T) {
		dir := filepath.Join(t.TempDir(), "data-summarizer")
		skillMD := "---\nname: data-summarizer\ndescription: Summarize structured CSV/JSON files using Python and Bash helper scripts.\n---\n\n# Data Summarizer\nUse scripts/summarize.py after checking environment.\n"
		summarizePy := "#!/usr/bin/env python3\nprint('ok')\n"
		checkEnvSh := "#!/usr/bin/env bash\nset -euo pipefail\necho ready\n"
		reqsTxt := "pydantic==2.10.0\n"
		schemaMD := "# Schema Reference\nFields: id, name.\n"
		templateTxt := "Report: {{ title }}\n"
		manifestJSON := `{
  "id": "data-summarizer",
  "version": "1.0.0",
  "triggerTerms": ["summarize data"],
  "actionKinds": ["read", "exec"],
  "scripts": [
    {
      "path": "scripts/summarize.py",
      "runtime": "python3",
      "description": "Summarize structured input rows into JSON.",
      "timeoutSec": 60,
      "actionKinds": ["read"],
      "secrets": ["OPENAI_PROXY_TOKEN"],
      "requirementsFile": "scripts/requirements.txt"
    },
    {
      "path": "scripts/check_env.sh",
      "runtime": "bash",
      "description": "Verify required binaries exist in sandbox.",
      "timeoutSec": 15
    }
  ]
}`

		writeFile(t, dir, "SKILL.md", skillMD, 0o644)
		writeFile(t, dir, "manifest.json", manifestJSON, 0o644)
		writeFile(t, dir, "scripts/summarize.py", summarizePy, 0o755)
		writeFile(t, dir, "scripts/check_env.sh", checkEnvSh, 0o755)
		writeFile(t, dir, "scripts/requirements.txt", reqsTxt, 0o644)
		writeFile(t, dir, "references/schema.md", schemaMD, 0o644)
		writeFile(t, dir, "assets/template.txt", templateTxt, 0o644)

		sk, err := Load(dir, WithSource(SourcePlugin))
		if err != nil {
			t.Fatalf("Load multi-file skill failed: %v", err)
		}

		if len(sk.Files) != 7 {
			t.Fatalf("Files len = %d, want 7", len(sk.Files))
		}
		if len(sk.Scripts) != 3 {
			t.Fatalf("Scripts len = %d, want 3 (summarize.py, check_env.sh, requirements.txt)", len(sk.Scripts))
		}
		if len(sk.References) != 1 || sk.References[0].Path != "references/schema.md" {
			t.Fatalf("References = %+v", sk.References)
		}
		if len(sk.Assets) != 1 || sk.Assets[0].Path != "assets/template.txt" {
			t.Fatalf("Assets = %+v", sk.Assets)
		}

		// Verify script descriptors and resolved SHA-256 digests.
		if sk.Manifest == nil || len(sk.Manifest.Scripts) != 2 {
			t.Fatalf("Manifest.Scripts = %+v, want 2", sk.Manifest)
		}
		pySpec, ok := sk.ScriptSpecByPath("scripts/summarize.py")
		if !ok {
			t.Fatal("missing scripts/summarize.py spec")
		}
		if pySpec.Runtime != RuntimePython3 || pySpec.TimeoutSec != 60 || pySpec.RequirementsFile != "scripts/requirements.txt" {
			t.Fatalf("pySpec = %+v", pySpec)
		}
		if pySpec.SHA256 != shaHex(summarizePy) {
			t.Fatalf("pySpec.SHA256 = %q, want %q", pySpec.SHA256, shaHex(summarizePy))
		}
		shDigest, ok := sk.ScriptDigest("scripts/check_env.sh")
		if !ok || shDigest != shaHex(checkEnvSh) {
			t.Fatalf("ScriptDigest(check_env.sh) = %q (%v), want %q", shDigest, ok, shaHex(checkEnvSh))
		}
		refEntry, ok := sk.FileByPath("references/schema.md")
		if !ok || refEntry.SHA256 != shaHex(schemaMD) || refEntry.Mode != modeRegular {
			t.Fatalf("FileByPath(references/schema.md) = %+v (%v)", refEntry, ok)
		}

		// Verify on-demand ReadFile works inside folder and blocks escape.
		gotRef, err := sk.ReadFile("references/schema.md")
		if err != nil || string(gotRef) != schemaMD {
			t.Fatalf("ReadFile(references/schema.md) = %q, %v", string(gotRef), err)
		}
		if _, err := sk.ReadFile("../outside.txt"); !errors.Is(err, ErrPathEscape) {
			t.Fatalf("ReadFile(../outside.txt) err = %v, want ErrPathEscape", err)
		}

		// Verify digest stability across mode normalization (0644 vs 0664) and sensitivity to executable bit (0755 vs 0644).
		origDigest := sk.Digest
		if err := os.Chmod(filepath.Join(dir, "references", "schema.md"), 0o664); err != nil {
			t.Fatalf("chmod 0664: %v", err)
		}
		skUmask, err := Load(dir, WithSource(SourcePlugin))
		if err != nil {
			t.Fatalf("reload after 0664 chmod: %v", err)
		}
		if skUmask.Digest != origDigest {
			t.Fatalf("digest drifted on umask change 0644->0664: %q vs %q", skUmask.Digest, origDigest)
		}

		if err := os.Chmod(filepath.Join(dir, "scripts", "check_env.sh"), 0o644); err != nil {
			t.Fatalf("chmod 0644: %v", err)
		}
		skModeChanged, err := Load(dir, WithSource(SourcePlugin))
		if err != nil {
			t.Fatalf("reload after 0755->0644 chmod: %v", err)
		}
		if skModeChanged.Digest == origDigest {
			t.Fatalf("digest did not change when script executable mode changed 0755->0644")
		}
	})

	t.Run("symlinks_and_path_escape_rejected_with_ErrPathEscape", func(t *testing.T) {
		outside := filepath.Join(t.TempDir(), "secret.txt")
		if err := os.WriteFile(outside, []byte("top-secret"), 0o600); err != nil {
			t.Fatalf("write outside: %v", err)
		}

		// 1. Symlink file inside scripts/
		symFileDir := filepath.Join(t.TempDir(), "symlink-script")
		writeFile(t, symFileDir, "SKILL.md", "---\nname: sym\ndescription: symlink test\n---\n\n# Body\n", 0o644)
		if err := os.MkdirAll(filepath.Join(symFileDir, "scripts"), 0o755); err != nil {
			t.Fatalf("mkdir scripts: %v", err)
		}
		if err := os.Symlink(outside, filepath.Join(symFileDir, "scripts", "evil.py")); err != nil {
			t.Fatalf("symlink: %v", err)
		}
		if _, err := Load(symFileDir); !errors.Is(err, ErrPathEscape) {
			t.Fatalf("symlink file err = %v, want ErrPathEscape", err)
		}

		// 2. Broken symlink inside references/
		brokenSymDir := filepath.Join(t.TempDir(), "broken-symlink")
		writeFile(t, brokenSymDir, "SKILL.md", "---\nname: bsym\ndescription: broken symlink test\n---\n\n# Body\n", 0o644)
		if err := os.MkdirAll(filepath.Join(brokenSymDir, "references"), 0o755); err != nil {
			t.Fatalf("mkdir references: %v", err)
		}
		if err := os.Symlink("/nonexistent/target", filepath.Join(brokenSymDir, "references", "dangling.md")); err != nil {
			t.Fatalf("broken symlink: %v", err)
		}
		if _, err := Load(brokenSymDir); !errors.Is(err, ErrPathEscape) {
			t.Fatalf("broken symlink err = %v, want ErrPathEscape", err)
		}

		// 3. Symlink as skill root directory
		realSkill := filepath.Join(t.TempDir(), "real-skill")
		writeFile(t, realSkill, "SKILL.md", "---\nname: real\ndescription: real dir\n---\n\n# Body\n", 0o644)
		linkSkill := filepath.Join(t.TempDir(), "linked-skill")
		if err := os.Symlink(realSkill, linkSkill); err != nil {
			t.Fatalf("symlink root: %v", err)
		}
		if _, err := Load(linkSkill); !errors.Is(err, ErrPathEscape) {
			t.Fatalf("symlink root err = %v, want ErrPathEscape", err)
		}

		// 4. Disallowed top-level file or directory
		badTopDir := filepath.Join(t.TempDir(), "disallowed-top")
		writeFile(t, badTopDir, "SKILL.md", "---\nname: badtop\ndescription: ok\n---\n", 0o644)
		writeFile(t, badTopDir, ".env", "SECRET=1\n", 0o644)
		if _, err := Load(badTopDir); !errors.Is(err, ErrPathEscape) {
			t.Fatalf("disallowed top file err = %v, want ErrPathEscape", err)
		}

		// 5. manifest.json scripts[] declaring ../ or absolute path
		traversalManifestDir := filepath.Join(t.TempDir(), "traversal-manifest")
		writeFile(t, traversalManifestDir, "SKILL.md", "---\nname: trav\ndescription: ok\n---\n", 0o644)
		writeFile(t, traversalManifestDir, "manifest.json", `{"scripts":[{"path":"../escape.py","runtime":"python3","description":"bad"}]}`, 0o644)
		if _, err := Load(traversalManifestDir); !errors.Is(err, ErrPathEscape) {
			t.Fatalf("manifest ../ path err = %v, want ErrPathEscape", err)
		}

		absManifestDir := filepath.Join(t.TempDir(), "abs-manifest")
		writeFile(t, absManifestDir, "SKILL.md", "---\nname: abs\ndescription: ok\n---\n", 0o644)
		writeFile(t, absManifestDir, "manifest.json", `{"scripts":[{"path":"/etc/passwd","runtime":"bash","description":"bad"}]}`, 0o644)
		if _, err := Load(absManifestDir); !errors.Is(err, ErrPathEscape) {
			t.Fatalf("manifest abs path err = %v, want ErrPathEscape", err)
		}

		// 6. LoadFiles path traversal / absolute / backslash / symlink mode
		for _, badPath := range []string{
			"../SKILL.md",
			"scripts/../../evil.py",
			"/etc/passwd",
			`scripts\evil.py`,
			"C:scripts/evil.py",
			"scripts/./a.py",
			"unknown/file.txt",
		} {
			_, err := LoadFiles("mem-escape", []InputFile{
				{Path: "SKILL.md", Content: []byte("---\nname: x\ndescription: y\n---\n")},
				{Path: badPath, Content: []byte("x")},
			})
			if !errors.Is(err, ErrPathEscape) {
				t.Fatalf("LoadFiles(%q) err = %v, want ErrPathEscape", badPath, err)
			}
		}
	})

	t.Run("max_50_files_and_10mb_bundle_limits", func(t *testing.T) {
		// Exactly 50 files must succeed; 51 files must fail with ErrTooManyFiles.
		inputs := make([]InputFile, 0, MaxBundleFiles+1)
		inputs = append(inputs, InputFile{
			Path:    "SKILL.md",
			Content: []byte("---\nname: many-files\ndescription: boundary test\n---\n\n# Body\n"),
		})
		for i := 1; i < MaxBundleFiles; i++ {
			inputs = append(inputs, InputFile{
				Path:    fmt.Sprintf("references/ref-%02d.md", i),
				Content: []byte("ok"),
			})
		}
		if _, err := LoadFiles("exact-50", inputs); err != nil {
			t.Fatalf("50 files should succeed, got: %v", err)
		}

		overFiles := append(inputs, InputFile{Path: "references/ref-50.md", Content: []byte("extra")})
		if _, err := LoadFiles("over-50", overFiles); !errors.Is(err, ErrTooManyFiles) {
			t.Fatalf("51 files err = %v, want ErrTooManyFiles", err)
		}

		// Disk bundle > 50 files must also fail with ErrTooManyFiles.
		diskMany := filepath.Join(t.TempDir(), "disk-51")
		writeFile(t, diskMany, "SKILL.md", "---\nname: disk51\ndescription: ok\n---\n", 0o644)
		for i := 1; i <= MaxBundleFiles; i++ {
			writeFile(t, diskMany, fmt.Sprintf("assets/a-%02d.txt", i), "x", 0o644)
		}
		if _, err := Load(diskMany); !errors.Is(err, ErrTooManyFiles) {
			t.Fatalf("disk 51 files err = %v, want ErrTooManyFiles", err)
		}

		// Bundle exceeding 10 MiB must fail with ErrBundleTooLarge (both memory and disk).
		bigPayload := bytes.Repeat([]byte("a"), int(MaxBundleBytes))
		_, err := LoadFiles("over-10mb", []InputFile{
			{Path: "SKILL.md", Content: []byte("---\nname: big\ndescription: ok\n---\n")},
			{Path: "assets/huge.bin", Content: bigPayload},
		})
		if !errors.Is(err, ErrBundleTooLarge) {
			t.Fatalf("memory >10MB err = %v, want ErrBundleTooLarge", err)
		}

		diskBig := filepath.Join(t.TempDir(), "disk-10mb")
		writeFile(t, diskBig, "SKILL.md", "---\nname: diskbig\ndescription: ok\n---\n", 0o644)
		if err := os.MkdirAll(filepath.Join(diskBig, "assets"), 0o755); err != nil {
			t.Fatalf("mkdir assets: %v", err)
		}
		if err := os.WriteFile(filepath.Join(diskBig, "assets", "huge.bin"), bigPayload, 0o644); err != nil {
			t.Fatalf("write huge.bin: %v", err)
		}
		if _, err := Load(diskBig); !errors.Is(err, ErrBundleTooLarge) {
			t.Fatalf("disk >10MB err = %v, want ErrBundleTooLarge", err)
		}
	})

	t.Run("invalid_manifest_and_replay_rejected_loudly", func(t *testing.T) {
		validSkillMD := []byte("---\nname: validator\ndescription: validates manifest and replay\n---\n\n# Body\n")

		badManifests := []struct {
			name     string
			manifest string
			extra    []InputFile
		}{
			{name: "malformed_json", manifest: `{bad`},
			{name: "trailing_tokens", manifest: `{}{}`},
			{name: "unknown_action_kind", manifest: `{"actionKinds":["fly_to_mars"]}`},
			{name: "negative_pace", manifest: `{"pace":{"minDelayMs":-1}}`},
			{name: "bad_runtime", manifest: `{"scripts":[{"path":"scripts/a.py","runtime":"ruby","description":"d"}]}`, extra: []InputFile{{Path: "scripts/a.py", Content: []byte("x")}}},
			{name: "ext_mismatch", manifest: `{"scripts":[{"path":"scripts/a.sh","runtime":"python3","description":"d"}]}`, extra: []InputFile{{Path: "scripts/a.sh", Content: []byte("x")}}},
			{name: "missing_script_file", manifest: `{"scripts":[{"path":"scripts/missing.py","runtime":"python3","description":"d"}]}`},
			{name: "missing_requirements_file", manifest: `{"scripts":[{"path":"scripts/a.py","runtime":"python3","description":"d","requirementsFile":"scripts/reqs.txt"}]}`, extra: []InputFile{{Path: "scripts/a.py", Content: []byte("x")}}},
			{name: "missing_description", manifest: `{"scripts":[{"path":"scripts/a.py","runtime":"python3","description":"  "}]}`, extra: []InputFile{{Path: "scripts/a.py", Content: []byte("x")}}},
			{name: "negative_timeout", manifest: `{"scripts":[{"path":"scripts/a.py","runtime":"python3","description":"d","timeoutSec":-5}]}`, extra: []InputFile{{Path: "scripts/a.py", Content: []byte("x")}}},
		}
		for _, tc := range badManifests {
			t.Run("manifest_"+tc.name, func(t *testing.T) {
				files := append([]InputFile{
					{Path: "SKILL.md", Content: validSkillMD},
					{Path: "manifest.json", Content: []byte(tc.manifest)},
				}, tc.extra...)
				if _, err := LoadFiles("bad-manifest", files); !errors.Is(err, ErrInvalidManifest) {
					t.Fatalf("%s: err = %v, want ErrInvalidManifest", tc.name, err)
				}
			})
		}

		badReplays := []struct {
			name   string
			replay string
		}{
			{name: "empty", replay: ""},
			{name: "zero_version", replay: "version: 0\nstart_url: https://example.com\nsteps:\n  - id: s1\n    do: click\n"},
			{name: "missing_start_url", replay: "version: 1\nsteps:\n  - id: s1\n    do: click\n"},
			{name: "empty_steps", replay: "version: 1\nstart_url: https://example.com\nsteps: []\n"},
			{name: "duplicate_step_id", replay: "version: 1\nstart_url: https://example.com\nsteps:\n  - id: s1\n    do: click\n  - id: s1\n    do: click\n"},
			{name: "invalid_action", replay: "version: 1\nstart_url: https://example.com\nsteps:\n  - id: s1\n    do: hack\n"},
			{name: "negative_within_ms", replay: "version: 1\nstart_url: https://example.com\nsteps:\n  - id: s1\n    do: expect\n    expect: {text: ok, within_ms: -10}\n"},
		}
		for _, tc := range badReplays {
			t.Run("replay_"+tc.name, func(t *testing.T) {
				files := []InputFile{
					{Path: "SKILL.md", Content: validSkillMD},
					{Path: "replay.yaml", Content: []byte(tc.replay)},
				}
				if _, err := LoadFiles("bad-replay", files); !errors.Is(err, ErrInvalidReplay) {
					t.Fatalf("%s: err = %v, want ErrInvalidReplay", tc.name, err)
				}
			})
		}
	})
}
