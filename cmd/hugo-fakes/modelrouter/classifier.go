package modelrouter

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"

	enginefake "github.com/hugo-ai/hugo/pkg/ports/engine/fake"
)

const (
	modelCloudNeon       = "cloud:google/gemini-4-neon"
	modelCloudHaiku      = "cloud:anthropic/claude-haiku-4-5"
	modelCloudOpus       = "cloud:anthropic/claude-opus-4-6"
	modelCloudFast       = "cloud:hugo/fast"
	modelCloudSmart      = "cloud:hugo/smart"
	modelLocalByokOpus   = "local:anthropic/claude-opus-4-6"
	modelLocalOllamaCode = "local:ollama/qwen3-coder:32b"
)

type fixtureEntry struct {
	name           string
	classification Classification
}

type classifierCatalog struct {
	byHash       map[string]fixtureEntry
	byName       map[string]fixtureEntry
	fixtureNames []string
}

func loadCatalogFromDir(dir string) (*classifierCatalog, error) {
	candidates := []string{
		filepath.Join(dir, "llm", "model_router.yaml"),
		filepath.Join(dir, "model_router.yaml"),
	}
	for _, path := range candidates {
		if info, err := os.Stat(path); err == nil && !info.IsDir() {
			cat, err := enginefake.LoadFile(path)
			if err != nil {
				return nil, fmt.Errorf("load model router fixtures from %q: %w", path, err)
			}
			return buildClassifierCatalog(cat)
		}
	}

	llmDir := dir
	if info, err := os.Stat(filepath.Join(dir, "llm")); err == nil && info.IsDir() {
		llmDir = filepath.Join(dir, "llm")
	}
	cat, err := enginefake.LoadDir(llmDir)
	if err != nil {
		return nil, fmt.Errorf("load llm fixtures from %q: %w", llmDir, err)
	}
	return buildClassifierCatalog(cat)
}

func buildClassifierCatalog(cat *enginefake.Catalog) (*classifierCatalog, error) {
	out := &classifierCatalog{
		byHash: make(map[string]fixtureEntry),
		byName: make(map[string]fixtureEntry),
	}
	if cat == nil {
		return out, nil
	}

	for _, sc := range cat.Scripts {
		steps := sc.NormalizedSteps()
		if len(steps) == 0 {
			continue
		}
		var cls Classification
		if err := json.Unmarshal([]byte(strings.TrimSpace(steps[0].Text)), &cls); err != nil {
			// Skip non-router scripts when loaded from a shared llm directory.
			continue
		}
		if cls.Target == "" || cls.ReasoningEffort == "" || cls.Complexity == "" {
			continue
		}
		entry := fixtureEntry{
			name:           sc.Name,
			classification: cls,
		}
		if sc.Name != "" {
			out.byName[sc.Name] = entry
			out.fixtureNames = append(out.fixtureNames, sc.Name)
		}
		if sc.Match.PromptSHA256 != "" {
			out.byHash[strings.ToLower(sc.Match.PromptSHA256)] = entry
		} else if sc.Match.Prompt != "" {
			out.byHash[enginefake.PromptHash(sc.Match.Prompt)] = entry
		}
	}
	sort.Strings(out.fixtureNames)
	return out, nil
}

func (c *classifierCatalog) lookupPrompt(prompt string) (fixtureEntry, bool) {
	if c == nil || prompt == "" {
		return fixtureEntry{}, false
	}
	if entry, ok := c.byHash[enginefake.PromptHash(prompt)]; ok {
		return entry, true
	}
	if entry, ok := c.byName[prompt]; ok {
		return entry, true
	}
	return fixtureEntry{}, false
}

func (c *classifierCatalog) classify(req ClassifyRequest) ClassifyResponse {
	for _, candidate := range buildLookupKeys(req) {
		if entry, ok := c.lookupPrompt(candidate); ok {
			return ClassifyResponse{
				Model:          ModelID,
				Source:         "fixture",
				FixtureName:    entry.name,
				Classification: entry.classification,
			}
		}
	}

	profile, task, mode := normalizeInputs(req)
	cls := classifyHeuristic(mode, profile, task, req.FallbackModel)
	return ClassifyResponse{
		Model:          ModelID,
		Source:         "heuristic",
		Classification: cls,
	}
}

func buildLookupKeys(req ClassifyRequest) []string {
	var keys []string
	if req.Prompt != "" {
		keys = append(keys, req.Prompt)
	}
	if req.ProfileInstructions != "" && req.TaskExcerpt != "" {
		keys = append(keys, "profile: "+req.ProfileInstructions+"\ntask: "+req.TaskExcerpt)
	}
	if req.Mode != "" && req.TaskExcerpt != "" {
		keys = append(keys, "mode: "+strings.ToLower(strings.TrimSpace(req.Mode))+"\ntask: "+req.TaskExcerpt)
	}
	return keys
}

func normalizeInputs(req ClassifyRequest) (profile, task, mode string) {
	mode = strings.ToLower(strings.TrimSpace(req.Mode))
	profile = strings.TrimSpace(req.ProfileInstructions)
	task = strings.TrimSpace(req.TaskExcerpt)

	if req.Prompt != "" && profile == "" && task == "" {
		p, t, m := parseStructuredPrompt(req.Prompt)
		if profile == "" {
			profile = p
		}
		if task == "" {
			task = t
		}
		if mode == "" {
			mode = m
		}
		if task == "" {
			task = strings.TrimSpace(req.Prompt)
		}
	}
	if mode == "" {
		if profile != "" {
			mode = "profile"
		} else {
			mode = "cloud"
		}
	}
	return profile, task, mode
}

func parseStructuredPrompt(raw string) (profile, task, mode string) {
	lines := strings.Split(strings.ReplaceAll(raw, "\r\n", "\n"), "\n")
	var taskLines []string
	inTask := false
	for _, line := range lines {
		trimmed := strings.TrimSpace(line)
		lower := strings.ToLower(trimmed)
		switch {
		case strings.HasPrefix(lower, "profile:"):
			inTask = false
			profile = strings.TrimSpace(trimmed[len("profile:"):])
		case strings.HasPrefix(lower, "profile_instructions:"):
			inTask = false
			profile = strings.TrimSpace(trimmed[len("profile_instructions:"):])
		case strings.HasPrefix(lower, "mode:"):
			inTask = false
			mode = strings.ToLower(strings.TrimSpace(trimmed[len("mode:"):]))
		case strings.HasPrefix(lower, "task:"):
			inTask = true
			taskLines = append(taskLines, strings.TrimSpace(trimmed[len("task:"):]))
		case strings.HasPrefix(lower, "task_excerpt:"):
			inTask = true
			taskLines = append(taskLines, strings.TrimSpace(trimmed[len("task_excerpt:"):]))
		case inTask:
			taskLines = append(taskLines, trimmed)
		}
	}
	task = strings.TrimSpace(strings.Join(taskLines, "\n"))
	return profile, task, mode
}

func classifyHeuristic(mode, profile, task, fallbackModel string) Classification {
	complexity := estimateComplexity(task)
	pLower := strings.ToLower(profile)
	tLower := strings.ToLower(task)

	// 1. Local Ollama coding preference
	if strings.Contains(pLower, "local:ollama/") || strings.Contains(pLower, "ollama") {
		target := extractExplicitModelRef(profile, "local:ollama/")
		if target == "" {
			target = modelLocalOllamaCode
		}
		return Classification{
			Target:          target,
			ReasoningEffort: effortForComplexity(complexity),
			Complexity:      complexity,
			RationaleShort:  "Task routed to local Ollama model per profile instructions.",
		}
	}

	// 2. Local BYOK preference (e.g. local:anthropic/claude-opus-4-6)
	if strings.Contains(pLower, "local:anthropic/") || (strings.Contains(pLower, "local:") && strings.Contains(pLower, "opus")) {
		if complexity == "easy" && strings.Contains(pLower, "haiku") {
			return Classification{
				Target:          modelCloudHaiku,
				ReasoningEffort: "low",
				Complexity:      "easy",
				RationaleShort:  "Quick lookup routed to Haiku per profile fallback.",
			}
		}
		target := extractExplicitModelRef(profile, "local:")
		if target == "" {
			target = modelLocalByokOpus
		}
		effort := effortForComplexity(complexity)
		if strings.Contains(tLower, "review") || strings.Contains(tLower, "architecture") {
			effort = "high"
			if complexity == "easy" || complexity == "medium" {
				complexity = "hard"
			}
		}
		return Classification{
			Target:          target,
			ReasoningEffort: effort,
			Complexity:      complexity,
			RationaleShort:  "Task matches local BYOK profile preference.",
		}
	}

	// 3. Tiered complexity profile (haiku / neon / opus)
	if strings.Contains(pLower, "haiku") && strings.Contains(pLower, "neon") && strings.Contains(pLower, "opus") {
		switch complexity {
		case "easy":
			return Classification{
				Target:          modelCloudHaiku,
				ReasoningEffort: "low",
				Complexity:      "easy",
				RationaleShort:  "Easy task routed to Haiku tier.",
			}
		case "medium":
			return Classification{
				Target:          modelCloudNeon,
				ReasoningEffort: "medium",
				Complexity:      "medium",
				RationaleShort:  "Medium-large task routed to NEON tier.",
			}
		default:
			return Classification{
				Target:          modelCloudOpus,
				ReasoningEffort: "high",
				Complexity:      complexity,
				RationaleShort:  "High-complexity task routed to Opus tier.",
			}
		}
	}

	// 4. Adaptive NEON effort profile
	if strings.Contains(pLower, "neon") {
		effort := effortForComplexity(complexity)
		return Classification{
			Target:          modelCloudNeon,
			ReasoningEffort: effort,
			Complexity:      complexity,
			RationaleShort:  fmt.Sprintf("Adaptive NEON profile selected %s thinking effort for %s task.", effort, complexity),
		}
	}

	// 5. CLOUD auto or explicit fallback
	if mode == "cloud" || profile == "" {
		if complexity == "easy" {
			return Classification{
				Target:          modelCloudFast,
				ReasoningEffort: "low",
				Complexity:      "easy",
				RationaleShort:  "Routine cloud auto request routed to cloud:hugo/fast.",
			}
		}
		return Classification{
			Target:          modelCloudSmart,
			ReasoningEffort: effortForComplexity(complexity),
			Complexity:      complexity,
			RationaleShort:  "Complex cloud auto request routed to cloud:hugo/smart.",
		}
	}

	target := strings.TrimSpace(fallbackModel)
	if target == "" {
		target = modelCloudSmart
	}
	return Classification{
		Target:          target,
		ReasoningEffort: effortForComplexity(complexity),
		Complexity:      complexity,
		RationaleShort:  "Deterministic heuristic classification applied.",
	}
}

func estimateComplexity(task string) string {
	lower := strings.ToLower(strings.TrimSpace(task))
	if lower == "" {
		return "easy"
	}

	expertSignals := []string{
		"consensus", "formal", "proof", "liveness", "audit", "security",
		"encryption", "isolation", "bypass", "deadlock", "distributed",
		"cryptograph", "threat model", "architecture", "invariant",
	}
	for _, sig := range expertSignals {
		if strings.Contains(lower, sig) {
			return "expert"
		}
	}

	hardSignals := []string{
		"race condition", "review this pull request", "concurrency",
		"migration", "zero-downtime", "memory leak", "multi-tenant",
	}
	for _, sig := range hardSignals {
		if strings.Contains(lower, sig) {
			return "hard"
		}
	}

	mediumSignals := []string{
		"refactor", "implement", "benchmark", "validation", "unit test",
		"table-driven", "redis", "lua", "handler", "endpoint", "write a go",
	}
	for _, sig := range mediumSignals {
		if strings.Contains(lower, sig) {
			return "medium"
		}
	}

	if len(lower) > 220 {
		return "hard"
	}
	if len(lower) > 80 {
		return "medium"
	}
	return "easy"
}

func effortForComplexity(complexity string) string {
	switch complexity {
	case "easy":
		return "low"
	case "medium":
		return "medium"
	default:
		return "high"
	}
}

func extractExplicitModelRef(text, prefix string) string {
	for _, field := range strings.Fields(text) {
		clean := strings.Trim(field, ".,;:\"'()[]{}")
		if (strings.HasPrefix(clean, prefix) && strings.Contains(clean[len(prefix):], "/")) ||
			(strings.HasSuffix(prefix, "/") && strings.HasPrefix(clean, prefix) && len(clean) > len(prefix)) {
			return clean
		}
	}
	return ""
}
