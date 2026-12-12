package loader

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"

	"github.com/hugo-ai/hugo/internal/agent/contextasm"
	"github.com/hugo-ai/hugo/internal/agent/loop"
	"github.com/hugo-ai/hugo/pkg/ports"
)

var skillUseInputSchema = json.RawMessage(`{"additionalProperties":false,"properties":{"name":{"description":"Exact name of the skill to load from the bot's available skills index.","type":"string"}},"required":["name"],"type":"object"}`)

// IndexEntry is a lightweight progressive-disclosure catalog entry for one indexed skill.
type IndexEntry struct {
	Name         string   `json:"name"`
	Description  string   `json:"description"`
	Source       Source   `json:"source"`
	Scope        Scope    `json:"scope"`
	Revision     int      `json:"revision"`
	Digest       string   `json:"digest"`
	TriggerTerms []string `json:"trigger_terms,omitempty"`
	HasReplay    bool     `json:"has_replay,omitempty"`
	ScriptCount  int      `json:"script_count,omitempty"`
}

// UseResult is returned by Index.Use when the model invokes skill_use(name).
type UseResult struct {
	Name        string       `json:"name"`
	Description string       `json:"description"`
	Source      Source       `json:"source"`
	Scope       Scope        `json:"scope"`
	Revision    int          `json:"revision"`
	Digest      string       `json:"digest"`
	Body        string       `json:"body"`
	References  []string     `json:"references,omitempty"`
	Scripts     []ScriptSpec `json:"scripts,omitempty"`
	HasReplay   bool         `json:"has_replay,omitempty"`
}

// IndexOption configures an Index constructed via NewIndex.
type IndexOption func(*Index)

// WithIndexLogger attaches a structured logger for skl.skl_loader events.
func WithIndexLogger(l *slog.Logger) IndexOption {
	return func(idx *Index) {
		idx.logger = l
	}
}

// WithIndexIdentity records account and bot IDs for structured log events.
func WithIndexIdentity(accountID, botID string) IndexOption {
	return func(idx *Index) {
		idx.accountID = strings.TrimSpace(accountID)
		idx.botID = strings.TrimSpace(botID)
	}
}

// Index maintains a concurrency-safe per-bot progressive-disclosure catalog of skills.
// Only each skill's name and description are exposed to the system prompt; the full
// SKILL.md body is loaded on demand via Use / SkillUse / skill_use(name).
type Index struct {
	mu        sync.RWMutex
	accountID string
	botID     string
	logger    *slog.Logger
	skills    map[string]*Skill
}

// NewIndex constructs an empty per-bot skill Index.
func NewIndex(opts ...IndexOption) *Index {
	idx := &Index{
		skills: make(map[string]*Skill),
	}
	for _, opt := range opts {
		if opt != nil {
			opt(idx)
		}
	}
	return idx
}

// Add registers skill into the index. Returns ports.ErrInvalidInput if skill is nil
// or unnamed, and ports.ErrConflict if a skill with the same name is already indexed.
func (idx *Index) Add(skill *Skill) error {
	return idx.put(skill, false)
}

// Put registers skill into the index, replacing any existing entry with the same name.
func (idx *Index) Put(skill *Skill) error {
	return idx.put(skill, true)
}

func (idx *Index) put(skill *Skill, overwrite bool) error {
	if idx == nil {
		return fmt.Errorf("%w: skill index is nil", ports.ErrInvalidInput)
	}
	if skill == nil {
		return fmt.Errorf("%w: skill is required", ports.ErrInvalidInput)
	}
	name := strings.TrimSpace(skill.Name)
	if name == "" {
		return fmt.Errorf("%w: skill name is required", ports.ErrInvalidInput)
	}
	cloned := cloneSkill(skill)
	cloned.Name = name

	idx.mu.Lock()
	defer idx.mu.Unlock()
	if idx.skills == nil {
		idx.skills = make(map[string]*Skill)
	}
	if !overwrite {
		if _, exists := idx.skills[name]; exists {
			return fmt.Errorf("%w: skill %q already indexed", ports.ErrConflict, name)
		}
	}
	idx.skills[name] = cloned
	return nil
}

// Remove deletes the named skill from the index and reports whether it existed.
func (idx *Index) Remove(name string) bool {
	if idx == nil {
		return false
	}
	idx.mu.Lock()
	defer idx.mu.Unlock()
	trimmed := strings.TrimSpace(name)
	if _, ok := idx.skills[trimmed]; !ok {
		return false
	}
	delete(idx.skills, trimmed)
	return true
}

// Len returns the number of skills currently in the index.
func (idx *Index) Len() int {
	if idx == nil {
		return 0
	}
	idx.mu.RLock()
	defer idx.mu.RUnlock()
	return len(idx.skills)
}

// Get returns a defensive copy of the named skill if present.
func (idx *Index) Get(name string) (*Skill, bool) {
	if idx == nil {
		return nil, false
	}
	idx.mu.RLock()
	defer idx.mu.RUnlock()
	sk, ok := idx.skills[strings.TrimSpace(name)]
	if !ok {
		return nil, false
	}
	return cloneSkill(sk), true
}

// Names returns all indexed skill names in deterministic ascending order.
func (idx *Index) Names() []string {
	if idx == nil {
		return nil
	}
	idx.mu.RLock()
	defer idx.mu.RUnlock()
	names := make([]string, 0, len(idx.skills))
	for name := range idx.skills {
		names = append(names, name)
	}
	slices.Sort(names)
	return names
}

// LoadDir scans dir for immediate child skill folders, validates and loads each in
// sorted order, and atomically inserts them into the index (putting on name match).
// Any symlink directly inside dir is rejected with ErrPathEscape.
func (idx *Index) LoadDir(dir string, opts ...LoadOption) ([]*Skill, error) {
	if idx == nil {
		return nil, fmt.Errorf("%w: skill index is nil", ports.ErrInvalidInput)
	}
	trimmed := strings.TrimSpace(dir)
	if trimmed == "" {
		return nil, fmt.Errorf("%w: skills directory is required", ports.ErrInvalidInput)
	}
	cleanDir := filepath.Clean(trimmed)
	dirInfo, err := os.Lstat(cleanDir)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", cleanDir, err)
	}
	if dirInfo.Mode()&os.ModeSymlink != 0 {
		return nil, fmt.Errorf("%s: %w: skills root directory is a symlink", cleanDir, ErrPathEscape)
	}
	if !dirInfo.IsDir() {
		return nil, fmt.Errorf("%s: %w: skills root is not a directory", cleanDir, ports.ErrInvalidInput)
	}

	entries, err := os.ReadDir(cleanDir)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", cleanDir, err)
	}
	slices.SortFunc(entries, func(a, b os.DirEntry) int {
		return strings.Compare(a.Name(), b.Name())
	})

	loaded := make([]*Skill, 0, len(entries))
	seenNames := make(map[string]struct{}, len(entries))
	for _, entry := range entries {
		childPath := filepath.Join(cleanDir, entry.Name())
		info, lerr := os.Lstat(childPath)
		if lerr != nil {
			return nil, fmt.Errorf("%s: %w", childPath, lerr)
		}
		if info.Mode()&os.ModeSymlink != 0 {
			return nil, fmt.Errorf("%s: %w: symlink skill directory %q is not allowed", cleanDir, ErrPathEscape, entry.Name())
		}
		if !info.IsDir() {
			continue
		}
		sk, serr := Load(childPath, opts...)
		if serr != nil {
			return nil, serr
		}
		if _, dup := seenNames[sk.Name]; dup {
			return nil, fmt.Errorf("%s: %w: duplicate skill name %q", cleanDir, ports.ErrConflict, sk.Name)
		}
		seenNames[sk.Name] = struct{}{}
		loaded = append(loaded, sk)
	}

	idx.mu.Lock()
	defer idx.mu.Unlock()
	if idx.skills == nil {
		idx.skills = make(map[string]*Skill, len(loaded))
	}
	out := make([]*Skill, len(loaded))
	for i, sk := range loaded {
		idx.skills[sk.Name] = cloneSkill(sk)
		out[i] = cloneSkill(sk)
	}
	return out, nil
}

// Entries returns sorted progressive-disclosure metadata entries for all indexed skills.
func (idx *Index) Entries() []IndexEntry {
	if idx == nil {
		return nil
	}
	idx.mu.RLock()
	defer idx.mu.RUnlock()
	if len(idx.skills) == 0 {
		return nil
	}
	names := make([]string, 0, len(idx.skills))
	for name := range idx.skills {
		names = append(names, name)
	}
	slices.Sort(names)

	out := make([]IndexEntry, 0, len(names))
	for _, name := range names {
		sk := idx.skills[name]
		var triggers []string
		scriptCount := len(sk.Scripts)
		if sk.Manifest != nil {
			triggers = slices.Clone(sk.Manifest.TriggerTerms)
			if len(sk.Manifest.Scripts) > scriptCount {
				scriptCount = len(sk.Manifest.Scripts)
			}
		}
		out = append(out, IndexEntry{
			Name:         sk.Name,
			Description:  sk.Description,
			Source:       sk.Source,
			Scope:        sk.Scope,
			Revision:     sk.Revision,
			Digest:       sk.Digest,
			TriggerTerms: triggers,
			HasReplay:    sk.Replay != nil,
			ScriptCount:  scriptCount,
		})
	}
	return out
}

// Summaries returns deterministic, sorted contextasm.SkillSummary items containing only
// each skill's name, description, and origin for progressive-disclosure system prompts.
func (idx *Index) Summaries() []contextasm.SkillSummary {
	if idx == nil {
		return nil
	}
	idx.mu.RLock()
	defer idx.mu.RUnlock()
	if len(idx.skills) == 0 {
		return nil
	}
	names := make([]string, 0, len(idx.skills))
	for name := range idx.skills {
		names = append(names, name)
	}
	slices.Sort(names)

	out := make([]contextasm.SkillSummary, 0, len(names))
	for _, name := range names {
		out = append(out, idx.skills[name].Summary())
	}
	return out
}

// PromptSection renders a deterministic progressive-disclosure Markdown section listing
// only each skill's name and description for inclusion in a bot's system prompt.
func (idx *Index) PromptSection() string {
	summaries := idx.Summaries()
	if len(summaries) == 0 {
		return ""
	}
	var sb strings.Builder
	sb.WriteString("## Available Skills\n")
	sb.WriteString("Call skill_use(name) to load a skill's instructions when relevant.\n")
	for _, sk := range summaries {
		sb.WriteString("- ")
		sb.WriteString(sk.Name)
		if sk.Source != "" {
			sb.WriteString(" [")
			sb.WriteString(sk.Source)
			sb.WriteString("]")
		}
		if sk.Description != "" {
			sb.WriteString(": ")
			sb.WriteString(collapseInline(sk.Description))
		}
		sb.WriteByte('\n')
	}
	return strings.TrimRight(sb.String(), "\n")
}

// MatchTrigger returns indexed skills whose manifest triggerTerms appear in prompt
// (case-insensitive substring match), sorted deterministically by skill name.
func (idx *Index) MatchTrigger(prompt string) []*Skill {
	if idx == nil {
		return nil
	}
	low := strings.ToLower(strings.TrimSpace(prompt))
	if low == "" {
		return nil
	}
	idx.mu.RLock()
	defer idx.mu.RUnlock()

	var matched []*Skill
	for _, sk := range idx.skills {
		if sk.Manifest == nil || len(sk.Manifest.TriggerTerms) == 0 {
			continue
		}
		for _, term := range sk.Manifest.TriggerTerms {
			t := strings.ToLower(strings.TrimSpace(term))
			if t != "" && strings.Contains(low, t) {
				matched = append(matched, cloneSkill(sk))
				break
			}
		}
	}
	slices.SortFunc(matched, func(a, b *Skill) int {
		return strings.Compare(a.Name, b.Name)
	})
	return matched
}

// Use loads the full SKILL.md body and supporting metadata for name on demand.
// Returns ports.ErrInvalidInput when name is blank and ErrSkillNotFound when absent.
func (idx *Index) Use(ctx context.Context, name string) (UseResult, error) {
	return idx.useWithContext(ctx, "", "", "", name)
}

func (idx *Index) useWithContext(ctx context.Context, accountID, botID, runID, name string) (UseResult, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return UseResult{}, err
	}
	if idx == nil {
		return UseResult{}, fmt.Errorf("%w: skill index is nil", ports.ErrInvalidInput)
	}
	trimmed := strings.TrimSpace(name)
	if trimmed == "" {
		idx.logUse(ctx, accountID, botID, runID, "", "invalid_input")
		return UseResult{}, fmt.Errorf("%w: skill name is required", ports.ErrInvalidInput)
	}

	idx.mu.RLock()
	sk, ok := idx.skills[trimmed]
	var cp *Skill
	if ok {
		cp = cloneSkill(sk)
	}
	idx.mu.RUnlock()

	if !ok {
		idx.logUse(ctx, accountID, botID, runID, trimmed, "not_found")
		return UseResult{}, fmt.Errorf("%w: %q", ErrSkillNotFound, trimmed)
	}

	refs := make([]string, len(cp.References))
	for i, r := range cp.References {
		refs[i] = r.Path
	}
	var scripts []ScriptSpec
	if cp.Manifest != nil && len(cp.Manifest.Scripts) > 0 {
		scripts = make([]ScriptSpec, len(cp.Manifest.Scripts))
		for i, sc := range cp.Manifest.Scripts {
			scripts[i] = cloneScriptSpec(sc)
		}
	}

	res := UseResult{
		Name:        cp.Name,
		Description: cp.Description,
		Source:      cp.Source,
		Scope:       cp.Scope,
		Revision:    cp.Revision,
		Digest:      cp.Digest,
		Body:        cp.body,
		References:  refs,
		Scripts:     scripts,
		HasReplay:   cp.Replay != nil,
	}
	idx.logUse(ctx, accountID, botID, runID, cp.Name, "ok")
	return res, nil
}

// SkillUse is a convenience wrapper around Use returning the SKILL.md instruction body.
func (idx *Index) SkillUse(ctx context.Context, name string) (string, error) {
	res, err := idx.Use(ctx, name)
	if err != nil {
		return "", err
	}
	return res.Body, nil
}

// SkillUseToolSpec returns the canonical ports.ToolSpec for the `skill_use` tool.
func SkillUseToolSpec() ports.ToolSpec {
	return ports.ToolSpec{
		Name:        SkillUseToolName,
		Description: "Load the full instructions (SKILL.md body) for one available skill by exact name.",
		InputSchema: slices.Clone(skillUseInputSchema),
	}
}

// SkillUseHandler returns a loop.ToolHandler implementing `skill_use(name)` against idx.
func (idx *Index) SkillUseHandler() loop.ToolHandler {
	return func(ctx context.Context, tc loop.ToolContext) (loop.ToolResult, error) {
		var args struct {
			Name string `json:"name"`
		}
		trimmed := strings.TrimSpace(string(tc.Call.Arguments))
		if trimmed == "" || trimmed == "null" {
			idx.logUse(ctx, tc.AccountID, tc.BotID, tc.RunID, "", "invalid_input")
			return loop.ToolResult{
				Content: "invalid arguments: name is required",
				IsError: true,
				Summary: "skill_use missing name",
			}, fmt.Errorf("%w: skill name is required", ports.ErrInvalidInput)
		}
		dec := json.NewDecoder(bytes.NewReader([]byte(trimmed)))
		dec.DisallowUnknownFields()
		if err := dec.Decode(&args); err != nil {
			idx.logUse(ctx, tc.AccountID, tc.BotID, tc.RunID, "", "invalid_input")
			return loop.ToolResult{
				Content: fmt.Sprintf("invalid arguments: %v", err),
				IsError: true,
				Summary: "skill_use invalid arguments",
			}, fmt.Errorf("%w: decode skill_use arguments: %v", ports.ErrInvalidInput, err)
		}
		var extra any
		if err := dec.Decode(&extra); err != io.EOF {
			idx.logUse(ctx, tc.AccountID, tc.BotID, tc.RunID, "", "invalid_input")
			return loop.ToolResult{
				Content: "invalid arguments: unexpected trailing data",
				IsError: true,
				Summary: "skill_use invalid arguments",
			}, fmt.Errorf("%w: unexpected trailing data in skill_use arguments", ports.ErrInvalidInput)
		}

		res, err := idx.useWithContext(ctx, tc.AccountID, tc.BotID, tc.RunID, args.Name)
		if err != nil {
			return loop.ToolResult{
				Content: err.Error(),
				IsError: true,
				Summary: fmt.Sprintf("skill_use(%s) failed", strings.TrimSpace(args.Name)),
			}, err
		}

		return loop.ToolResult{
			Content: formatUseResult(res),
			Summary: fmt.Sprintf("Loaded skill %s (rev %d)", res.Name, res.Revision),
			Metadata: map[string]string{
				"skill_name": res.Name,
				"digest":     res.Digest,
			},
		}, nil
	}
}

// RegisterSkillUseTool registers `skill_use` on reg with read-only annotations and ToolClassSkill.
func (idx *Index) RegisterSkillUseTool(reg *loop.ToolRegistry) error {
	if reg == nil {
		return fmt.Errorf("%w: tool registry is required", ports.ErrInvalidInput)
	}
	spec := SkillUseToolSpec()
	return reg.Register(
		spec.Name,
		idx.SkillUseHandler(),
		&ports.ToolAnnotations{ReadOnlyHint: true},
		loop.WithDescription(spec.Description),
		loop.WithInputSchema(spec.InputSchema),
		loop.WithClass(loop.ToolClassSkill),
		loop.WithActionKind(ports.ActionKindRead),
	)
}

func formatUseResult(res UseResult) string {
	var sb strings.Builder
	sb.WriteString("# Skill: ")
	sb.WriteString(res.Name)
	sb.WriteString("\n")
	if res.Digest != "" {
		fmt.Fprintf(&sb, "Revision: %d · Digest: %s\n", res.Revision, res.Digest)
	}
	if res.Body != "" {
		sb.WriteString("\n")
		sb.WriteString(res.Body)
		sb.WriteString("\n")
	}
	if len(res.References) > 0 {
		sb.WriteString("\n## References\n")
		for _, r := range res.References {
			sb.WriteString("- ")
			sb.WriteString(r)
			sb.WriteByte('\n')
		}
	}
	if len(res.Scripts) > 0 {
		sb.WriteString("\n## Scripts\n")
		for _, sc := range res.Scripts {
			fmt.Fprintf(&sb, "- %s (%s, sha256=%s): %s\n", sc.Path, sc.Runtime, sc.SHA256, sc.Description)
		}
	}
	return strings.TrimRight(sb.String(), "\n")
}

func (idx *Index) logUse(ctx context.Context, accountID, botID, runID, skillName, outcome string) {
	if idx == nil || idx.logger == nil {
		return
	}
	acct := strings.TrimSpace(accountID)
	if acct == "" {
		acct = idx.accountID
	}
	bot := strings.TrimSpace(botID)
	if bot == "" {
		bot = idx.botID
	}
	idx.logger.InfoContext(
		ctx,
		LogEvent,
		slog.String("account_id", acct),
		slog.String("bot_id", bot),
		slog.String("run_id", strings.TrimSpace(runID)),
		slog.String("outcome", outcome),
		slog.String("op", "skill_use"),
		slog.String("skill_name", skillName),
	)
}

func collapseInline(s string) string {
	return strings.Join(strings.Fields(s), " ")
}

func cloneSkill(s *Skill) *Skill {
	if s == nil {
		return nil
	}
	cp := *s
	cp.Files = slices.Clone(s.Files)
	cp.Scripts = slices.Clone(s.Scripts)
	cp.References = slices.Clone(s.References)
	cp.Assets = slices.Clone(s.Assets)
	if s.Manifest != nil {
		m := *s.Manifest
		if s.Manifest.DefaultEnabled != nil {
			v := *s.Manifest.DefaultEnabled
			m.DefaultEnabled = &v
		}
		m.TriggerTerms = slices.Clone(s.Manifest.TriggerTerms)
		m.RequiredCapabilities = slices.Clone(s.Manifest.RequiredCapabilities)
		m.Sites = slices.Clone(s.Manifest.Sites)
		m.ActionKinds = slices.Clone(s.Manifest.ActionKinds)
		m.Parameters = slices.Clone(s.Manifest.Parameters)
		if s.Manifest.Pace != nil {
			p := *s.Manifest.Pace
			m.Pace = &p
		}
		if len(s.Manifest.Scripts) > 0 {
			m.Scripts = make([]ScriptSpec, len(s.Manifest.Scripts))
			for i, sc := range s.Manifest.Scripts {
				m.Scripts[i] = cloneScriptSpec(sc)
			}
		}
		cp.Manifest = &m
	}
	if s.Replay != nil {
		r := *s.Replay
		if len(s.Replay.Steps) > 0 {
			r.Steps = make([]ReplayStep, len(s.Replay.Steps))
			for i, st := range s.Replay.Steps {
				stCopy := st
				stCopy.Find = slices.Clone(st.Find)
				if st.Expect != nil {
					ex := *st.Expect
					stCopy.Expect = &ex
				}
				r.Steps[i] = stCopy
			}
		}
		cp.Replay = &r
	}
	return &cp
}
