// Package loader parses, validates, digests, and indexes portable HUGO skill
// folders (`SKILL.md`, optional `manifest.json`, optional `replay.yaml`, and
// optional `scripts/`, `references/`, `assets/` files) per docs/spec/EXTENSIONS.md
// and docs/spec/DESIGN.md §11.
package loader

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"

	"go.yaml.in/yaml/v4"

	"github.com/hugo-ai/hugo/internal/agent/contextasm"
	"github.com/hugo-ai/hugo/internal/policy/kinds"
	"github.com/hugo-ai/hugo/pkg/ports"
)

const (
	// LogEvent is the canonical structured log event name for SKL-LOADER.
	LogEvent = "skl.skl_loader"

	// MaxNameRunes is the maximum rune count permitted for SKILL.md front matter `name`.
	MaxNameRunes = 80
	// MaxDescriptionRunes is the maximum rune count permitted for SKILL.md front matter `description`.
	MaxDescriptionRunes = 2000

	// MaxBundleFiles is the maximum number of regular files allowed in a skill bundle (CR-003, D-041).
	MaxBundleFiles = 50
	// MaxBundleBytes is the maximum aggregate byte size allowed across all files in a skill bundle (10 MiB; CR-003, D-041).
	MaxBundleBytes int64 = 10 * 1024 * 1024

	// SkillUseToolName is the progressive-disclosure tool name that loads a skill body on demand.
	SkillUseToolName = "skill_use"

	modeRegular    uint32 = 0o644
	modeExecutable uint32 = 0o755
)

var (
	// ErrMissingFrontMatter indicates SKILL.md is missing YAML front matter or required `name`/`description` fields.
	ErrMissingFrontMatter = fmt.Errorf("%w: missing front matter", ports.ErrInvalidInput)
	// ErrInvalidFrontMatter indicates SKILL.md YAML front matter is syntactically invalid or has invalid field types.
	ErrInvalidFrontMatter = fmt.Errorf("%w: invalid front matter", ports.ErrInvalidInput)
	// ErrNameTooLong indicates SKILL.md front matter `name` exceeds MaxNameRunes (80).
	ErrNameTooLong = fmt.Errorf("%w: skill name exceeds %d characters", ports.ErrInvalidInput, MaxNameRunes)
	// ErrDescriptionTooLong indicates SKILL.md front matter `description` exceeds MaxDescriptionRunes (2000).
	ErrDescriptionTooLong = fmt.Errorf("%w: skill description exceeds %d characters", ports.ErrInvalidInput, MaxDescriptionRunes)
	// ErrInvalidManifest indicates manifest.json is malformed or fails contract validation.
	ErrInvalidManifest = fmt.Errorf("%w: invalid manifest.json", ports.ErrInvalidInput)
	// ErrInvalidReplay indicates replay.yaml is malformed or fails step validation.
	ErrInvalidReplay = fmt.Errorf("%w: invalid replay.yaml", ports.ErrInvalidInput)
	// ErrPathEscape indicates a symlink, absolute path, `..` traversal, or disallowed file path inside a skill bundle.
	ErrPathEscape = fmt.Errorf("%w: path escape or disallowed path in skill bundle", ports.ErrInvalidInput)
	// ErrTooManyFiles indicates a skill bundle exceeds MaxBundleFiles (50).
	ErrTooManyFiles = fmt.Errorf("%w: skill bundle exceeds max file count", ports.ErrInvalidInput)
	// ErrBundleTooLarge indicates a skill bundle exceeds MaxBundleBytes (10 MiB).
	ErrBundleTooLarge = fmt.Errorf("%w: skill bundle exceeds max size", ports.ErrInvalidInput)
	// ErrInvalidSource indicates an unknown skill Source enum value.
	ErrInvalidSource = fmt.Errorf("%w: invalid skill source", ports.ErrInvalidInput)
	// ErrInvalidScope indicates an unknown skill Scope enum value.
	ErrInvalidScope = fmt.Errorf("%w: invalid skill scope", ports.ErrInvalidInput)
	// ErrSkillNotFound indicates a requested skill is not present in the index.
	ErrSkillNotFound = fmt.Errorf("%w: skill not found", ports.ErrNotFound)
)

// Source identifies how a skill was created or installed (DESIGN.md §11).
type Source string

const (
	SourceAuthored   Source = "authored"
	SourceTaught     Source = "taught"
	SourceSavedByBot Source = "saved_by_bot"
	SourcePlugin     Source = "plugin"
	SourceBuiltin    Source = "builtin"
)

// Valid reports whether s is one of the five canonical skill sources.
func (s Source) Valid() bool {
	switch s {
	case SourceAuthored, SourceTaught, SourceSavedByBot, SourcePlugin, SourceBuiltin:
		return true
	default:
		return false
	}
}

// AllSources returns a copy of all five canonical skill sources.
func AllSources() []Source {
	return []Source{
		SourceAuthored,
		SourceTaught,
		SourceSavedByBot,
		SourcePlugin,
		SourceBuiltin,
	}
}

// Scope identifies whether a skill is scoped to one bot or shared across an account.
type Scope string

const (
	ScopeBot     Scope = "bot"
	ScopeAccount Scope = "account"
)

// Valid reports whether sc is a valid skill scope.
func (sc Scope) Valid() bool {
	switch sc {
	case ScopeBot, ScopeAccount:
		return true
	default:
		return false
	}
}

// ScriptRuntime identifies a supported skill script runtime (CR-003, D-041).
type ScriptRuntime string

const (
	RuntimePython3 ScriptRuntime = "python3"
	RuntimeBash    ScriptRuntime = "bash"
)

// Valid reports whether r is a supported script runtime.
func (r ScriptRuntime) Valid() bool {
	return r == RuntimePython3 || r == RuntimeBash
}

// ScriptSpec describes one executable script declared in manifest.json `scripts[]`.
type ScriptSpec struct {
	Path             string        `json:"path"`
	Runtime          ScriptRuntime `json:"runtime"`
	Description      string        `json:"description"`
	TimeoutSec       int           `json:"timeoutSec,omitempty"`
	ActionKinds      []string      `json:"actionKinds,omitempty"`
	Secrets          []string      `json:"secrets,omitempty"`
	RequirementsFile string        `json:"requirementsFile,omitempty"`
	// SHA256 is populated by the loader from the resolved file bytes in the bundle
	// (64-character lowercase hex matching ports.BlobInfo.SHA256).
	SHA256 string `json:"sha256,omitempty"`
}

// Pace configures rate-limiting hints for browser or site skills.
type Pace struct {
	MinDelayMs          int `json:"minDelayMs,omitempty"`
	MaxActionsPerMinute int `json:"maxActionsPerMinute,omitempty"`
}

// Manifest models optional `manifest.json` metadata in a skill folder.
type Manifest struct {
	ID                   string          `json:"id,omitempty"`
	Version              string          `json:"version,omitempty"`
	DefaultEnabled       *bool           `json:"defaultEnabled,omitempty"`
	TriggerTerms         []string        `json:"triggerTerms,omitempty"`
	RequiredCapabilities []string        `json:"requiredCapabilities,omitempty"`
	Sites                []string        `json:"sites,omitempty"`
	ActionKinds          []string        `json:"actionKinds,omitempty"`
	Parameters           json.RawMessage `json:"parameters,omitempty"`
	Pace                 *Pace           `json:"pace,omitempty"`
	Scripts              []ScriptSpec    `json:"scripts,omitempty"`
}

// ReplayAction enumerates allowed step actions in `replay.yaml`.
type ReplayAction string

const (
	ReplayClick   ReplayAction = "click"
	ReplayType    ReplayAction = "type"
	ReplaySelect  ReplayAction = "select"
	ReplayUpload  ReplayAction = "upload"
	ReplayApprove ReplayAction = "approve"
	ReplayExpect  ReplayAction = "expect"
)

// Valid reports whether a is one of the six canonical replay step actions.
func (a ReplayAction) Valid() bool {
	switch a {
	case ReplayClick, ReplayType, ReplaySelect, ReplayUpload, ReplayApprove, ReplayExpect:
		return true
	default:
		return false
	}
}

// ReplayLocator identifies one target-resolution strategy inside a step's `find[]` list.
type ReplayLocator struct {
	Role         string `yaml:"role,omitempty" json:"role,omitempty"`
	Name         string `yaml:"name,omitempty" json:"name,omitempty"`
	NameContains string `yaml:"name_contains,omitempty" json:"name_contains,omitempty"`
	CSS          string `yaml:"css,omitempty" json:"css,omitempty"`
	Text         string `yaml:"text,omitempty" json:"text,omitempty"`
	TextContains string `yaml:"text_contains,omitempty" json:"text_contains,omitempty"`
	TestID       string `yaml:"test_id,omitempty" json:"test_id,omitempty"`
	Label        string `yaml:"label,omitempty" json:"label,omitempty"`
}

// ReplayStepExpect describes a post-step assertion in `replay.yaml`.
type ReplayStepExpect struct {
	Role         string `yaml:"role,omitempty" json:"role,omitempty"`
	Name         string `yaml:"name,omitempty" json:"name,omitempty"`
	NameContains string `yaml:"name_contains,omitempty" json:"name_contains,omitempty"`
	Text         string `yaml:"text,omitempty" json:"text,omitempty"`
	TextContains string `yaml:"text_contains,omitempty" json:"text_contains,omitempty"`
	CSS          string `yaml:"css,omitempty" json:"css,omitempty"`
	URLContains  string `yaml:"url_contains,omitempty" json:"url_contains,omitempty"`
	WithinMS     int    `yaml:"within_ms,omitempty" json:"within_ms,omitempty"`
}

// ReplayStep represents a single deterministic replay instruction in `replay.yaml`.
type ReplayStep struct {
	ID      string            `yaml:"id" json:"id"`
	Do      ReplayAction      `yaml:"do" json:"do"`
	Find    []ReplayLocator   `yaml:"find,omitempty" json:"find,omitempty"`
	Value   string            `yaml:"value,omitempty" json:"value,omitempty"`
	When    string            `yaml:"when,omitempty" json:"when,omitempty"`
	Summary string            `yaml:"summary,omitempty" json:"summary,omitempty"`
	Expect  *ReplayStepExpect `yaml:"expect,omitempty" json:"expect,omitempty"`
	NoRetry bool              `yaml:"no_retry,omitempty" json:"no_retry,omitempty"`
}

// Replay models optional `replay.yaml` deterministic browser steps.
type Replay struct {
	Version  int          `yaml:"version" json:"version"`
	StartURL string       `yaml:"start_url" json:"start_url"`
	Steps    []ReplayStep `yaml:"steps" json:"steps"`
}

// BundleFile describes one validated relative file in a skill bundle.
type BundleFile struct {
	Path   string `json:"path"`
	SHA256 string `json:"sha256"`
	Mode   uint32 `json:"mode"`
	Size   int64  `json:"size"`
}

// InputFile supplies one file for in-memory loading via LoadFiles.
type InputFile struct {
	Path    string
	Content []byte
	Mode    uint32
}

// Skill is the validated, immutable representation of a loaded skill folder.
type Skill struct {
	Name        string       `json:"name"`
	Description string       `json:"description"`
	Dir         string       `json:"dir,omitempty"`
	Source      Source       `json:"source"`
	Scope       Scope        `json:"scope"`
	Manifest    *Manifest    `json:"manifest,omitempty"`
	Replay      *Replay      `json:"replay,omitempty"`
	Revision    int          `json:"revision"`
	Digest      string       `json:"digest"`
	Files       []BundleFile `json:"files,omitempty"`
	Scripts     []BundleFile `json:"scripts,omitempty"`
	References  []BundleFile `json:"references,omitempty"`
	Assets      []BundleFile `json:"assets,omitempty"`

	body string
}

// Body returns the Markdown instruction body of SKILL.md (loaded on demand via skill_use).
func (s *Skill) Body() string {
	if s == nil {
		return ""
	}
	return s.body
}

// Summary projects only the progressive-disclosure metadata (name, description, origin)
// needed for the bot's system prompt.
func (s *Skill) Summary() contextasm.SkillSummary {
	if s == nil {
		return contextasm.SkillSummary{}
	}
	return contextasm.SkillSummary{
		Name:        s.Name,
		Description: s.Description,
		Source:      summarySource(s.Source, s.Scope),
	}
}

// FileByPath looks up a validated bundle file by its relative POSIX path.
func (s *Skill) FileByPath(relPath string) (BundleFile, bool) {
	if s == nil {
		return BundleFile{}, false
	}
	clean, err := ValidateRelativePath(relPath)
	if err != nil {
		return BundleFile{}, false
	}
	for _, f := range s.Files {
		if f.Path == clean {
			return f, true
		}
	}
	return BundleFile{}, false
}

// ScriptDigest returns the 64-character hex SHA-256 of a script file in the bundle.
func (s *Skill) ScriptDigest(relPath string) (string, bool) {
	if s == nil {
		return "", false
	}
	clean, err := ValidateRelativePath(relPath)
	if err != nil || !strings.HasPrefix(clean, "scripts/") {
		return "", false
	}
	for _, f := range s.Scripts {
		if f.Path == clean {
			return f.SHA256, true
		}
	}
	return "", false
}

// ScriptSpecByPath looks up a manifest-declared script descriptor by relative path.
func (s *Skill) ScriptSpecByPath(relPath string) (ScriptSpec, bool) {
	if s == nil || s.Manifest == nil {
		return ScriptSpec{}, false
	}
	clean, err := ValidateRelativePath(relPath)
	if err != nil {
		return ScriptSpec{}, false
	}
	for _, sc := range s.Manifest.Scripts {
		if sc.Path == clean {
			return cloneScriptSpec(sc), true
		}
	}
	return ScriptSpec{}, false
}

// ReadFile safely reads a relative file inside a disk-backed skill folder using
// os.OpenRoot path confinement and symlink rejection.
func (s *Skill) ReadFile(relPath string) ([]byte, error) {
	if s == nil || strings.TrimSpace(s.Dir) == "" {
		return nil, fmt.Errorf("%w: skill is not backed by a local directory", ports.ErrInvalidInput)
	}
	clean, err := ValidateRelativePath(relPath)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", s.Dir, err)
	}
	dirInfo, err := os.Lstat(s.Dir)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", s.Dir, err)
	}
	if dirInfo.Mode()&os.ModeSymlink != 0 {
		return nil, fmt.Errorf("%s: %w: skill folder is a symlink", s.Dir, ErrPathEscape)
	}
	if !dirInfo.IsDir() {
		return nil, fmt.Errorf("%s: %w: skill path is not a directory", s.Dir, ports.ErrInvalidInput)
	}
	root, err := os.OpenRoot(s.Dir)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", s.Dir, err)
	}
	defer root.Close()

	// Verify no symlink exists on any intermediate component or the leaf.
	parts := strings.Split(clean, "/")
	cur := ""
	var leafInfo os.FileInfo
	for _, part := range parts {
		if cur == "" {
			cur = part
		} else {
			cur += "/" + part
		}
		info, lerr := root.Lstat(cur)
		if lerr != nil {
			return nil, fmt.Errorf("%s: %s: %w", s.Dir, clean, lerr)
		}
		if info.Mode()&os.ModeSymlink != 0 {
			return nil, fmt.Errorf("%s: %w: symlink %q is not allowed", s.Dir, ErrPathEscape, cur)
		}
		leafInfo = info
	}

	if !leafInfo.Mode().IsRegular() {
		return nil, fmt.Errorf("%s: %w: %q is not a regular file", s.Dir, ErrPathEscape, clean)
	}
	if leafInfo.Size() > MaxBundleBytes {
		return nil, fmt.Errorf("%s: %w: %q exceeds %d bytes", s.Dir, ErrBundleTooLarge, clean, MaxBundleBytes)
	}

	f, err := root.Open(clean)
	if err != nil {
		return nil, fmt.Errorf("%s: %s: %w", s.Dir, clean, err)
	}
	defer f.Close()

	data, err := io.ReadAll(io.LimitReader(f, MaxBundleBytes+1))
	if err != nil {
		return nil, fmt.Errorf("%s: %s: %w", s.Dir, clean, err)
	}
	if int64(len(data)) > MaxBundleBytes {
		return nil, fmt.Errorf("%s: %w: %q exceeds %d bytes", s.Dir, ErrBundleTooLarge, clean, MaxBundleBytes)
	}
	return data, nil
}

// LoadOption configures optional metadata and telemetry for Load and LoadFiles.
type LoadOption func(*loadConfig)

type loadConfig struct {
	ctx       context.Context
	source    Source
	scope     Scope
	revision  int
	revSet    bool
	logger    *slog.Logger
	accountID string
	botID     string
	runID     string
}

func defaultLoadConfig(opts []LoadOption) (loadConfig, error) {
	cfg := loadConfig{
		ctx:      context.Background(),
		source:   SourceAuthored,
		scope:    ScopeBot,
		revision: 1,
	}
	for _, opt := range opts {
		if opt != nil {
			opt(&cfg)
		}
	}
	if cfg.ctx == nil {
		cfg.ctx = context.Background()
	}
	if !cfg.source.Valid() {
		return cfg, fmt.Errorf("%w: %q", ErrInvalidSource, cfg.source)
	}
	if !cfg.scope.Valid() {
		return cfg, fmt.Errorf("%w: %q", ErrInvalidScope, cfg.scope)
	}
	if cfg.revSet && cfg.revision <= 0 {
		return cfg, fmt.Errorf("%w: revision must be positive", ports.ErrInvalidInput)
	}
	return cfg, nil
}

// WithContext attaches a context for structured log correlation during loading.
func WithContext(ctx context.Context) LoadOption {
	return func(c *loadConfig) {
		c.ctx = ctx
	}
}

// WithSource sets the skill's origin source enum (authored, taught, saved_by_bot, plugin, builtin).
func WithSource(src Source) LoadOption {
	return func(c *loadConfig) {
		c.source = src
	}
}

// WithScope sets the skill's attachment scope (bot or account).
func WithScope(sc Scope) LoadOption {
	return func(c *loadConfig) {
		c.scope = sc
	}
}

// WithRevision sets the skill revision number (defaults to 1).
func WithRevision(rev int) LoadOption {
	return func(c *loadConfig) {
		c.revision = rev
		c.revSet = true
	}
}

// WithLogger attaches a structured slog.Logger for skl.skl_loader events.
func WithLogger(l *slog.Logger) LoadOption {
	return func(c *loadConfig) {
		c.logger = l
	}
}

// WithLogContext attaches tenant, bot, and run identifiers to skl.skl_loader events.
func WithLogContext(accountID, botID, runID string) LoadOption {
	return func(c *loadConfig) {
		c.accountID = strings.TrimSpace(accountID)
		c.botID = strings.TrimSpace(botID)
		c.runID = strings.TrimSpace(runID)
	}
}

// Load parses, validates, and digests a skill folder from disk at dir.
func Load(dir string, opts ...LoadOption) (*Skill, error) {
	cfg, err := defaultLoadConfig(opts)
	if err != nil {
		return nil, err
	}
	trimmed := strings.TrimSpace(dir)
	if trimmed == "" {
		return nil, fmt.Errorf("%w: skill directory is required", ports.ErrInvalidInput)
	}
	cleanDir := filepath.Clean(trimmed)

	skill, err := loadFromDir(cleanDir, cfg)
	emitLoadLog(cfg, skill, err)
	return skill, err
}

// LoadFiles parses, validates, and digests a skill bundle supplied in memory.
// folderName is included in error messages to identify the bundle.
func LoadFiles(folderName string, files []InputFile, opts ...LoadOption) (*Skill, error) {
	cfg, err := defaultLoadConfig(opts)
	if err != nil {
		return nil, err
	}
	label := strings.TrimSpace(folderName)
	if label == "" {
		label = "<bundle>"
	}

	skill, err := loadFromMemory(label, files, cfg)
	emitLoadLog(cfg, skill, err)
	return skill, err
}

// ComputeDigest computes the canonical folder SHA-256 digest ("sha256:<64hex>")
// over sorted `(path, sha256, mode)` entries.
func ComputeDigest(files []BundleFile) string {
	sorted := make([]BundleFile, len(files))
	copy(sorted, files)
	slices.SortFunc(sorted, func(a, b BundleFile) int {
		return strings.Compare(a.Path, b.Path)
	})
	h := sha256.New()
	for _, f := range sorted {
		mode := canonicalFileMode(os.FileMode(f.Mode))
		fmt.Fprintf(h, "%s\x00%s\x00%04o\n", f.Path, strings.ToLower(f.SHA256), mode)
	}
	return "sha256:" + hex.EncodeToString(h.Sum(nil))
}

// ValidateRelativePath verifies that raw is a clean, relative POSIX path permitted
// inside a HUGO skill bundle (`SKILL.md`, `manifest.json`, `replay.yaml`,
// `scripts/...`, `references/...`, `assets/...`) with no `..`, no absolute prefix,
// no backslashes, and no NUL bytes.
func ValidateRelativePath(raw string) (string, error) {
	if raw == "" {
		return "", fmt.Errorf("%w: empty path", ErrPathEscape)
	}
	if strings.ContainsRune(raw, '\x00') {
		return "", fmt.Errorf("%w: path contains NUL byte", ErrPathEscape)
	}
	if strings.ContainsRune(raw, '\\') {
		return "", fmt.Errorf("%w: backslashes are not allowed in %q", ErrPathEscape, raw)
	}
	if strings.HasPrefix(raw, "/") || filepath.IsAbs(raw) || filepath.VolumeName(raw) != "" {
		return "", fmt.Errorf("%w: absolute path %q is not allowed", ErrPathEscape, raw)
	}
	if strings.HasSuffix(raw, "/") {
		return "", fmt.Errorf("%w: path %q must refer to a file", ErrPathEscape, raw)
	}
	// Check Windows drive-letter prefix even on POSIX hosts (e.g. "C:foo").
	if len(raw) >= 2 && raw[1] == ':' && ((raw[0] >= 'a' && raw[0] <= 'z') || (raw[0] >= 'A' && raw[0] <= 'Z')) {
		return "", fmt.Errorf("%w: drive-prefixed path %q is not allowed", ErrPathEscape, raw)
	}

	parts := strings.Split(raw, "/")
	for _, seg := range parts {
		if seg == "" || seg == "." || seg == ".." {
			return "", fmt.Errorf("%w: invalid path segment in %q", ErrPathEscape, raw)
		}
	}

	cleaned := path.Clean(raw)
	if cleaned != raw {
		return "", fmt.Errorf("%w: non-canonical path %q", ErrPathEscape, raw)
	}
	if !isAllowedBundleFilePath(cleaned) {
		return "", fmt.Errorf("%w: path %q is outside allowed skill layout", ErrPathEscape, raw)
	}
	return cleaned, nil
}

func isAllowedBundleFilePath(rel string) bool {
	switch rel {
	case "SKILL.md", "manifest.json", "replay.yaml":
		return true
	}
	return strings.HasPrefix(rel, "scripts/") ||
		strings.HasPrefix(rel, "references/") ||
		strings.HasPrefix(rel, "assets/")
}

func isAllowedTopDir(name string) bool {
	return name == "scripts" || name == "references" || name == "assets"
}

func canonicalFileMode(m os.FileMode) uint32 {
	if m&0o111 != 0 {
		return modeExecutable
	}
	return modeRegular
}

func loadFromDir(dir string, cfg loadConfig) (*Skill, error) {
	dirInfo, err := os.Lstat(dir)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", dir, err)
	}
	if dirInfo.Mode()&os.ModeSymlink != 0 {
		return nil, fmt.Errorf("%s: %w: skill folder is a symlink", dir, ErrPathEscape)
	}
	if !dirInfo.IsDir() {
		return nil, fmt.Errorf("%s: %w: skill path is not a directory", dir, ports.ErrInvalidInput)
	}

	root, err := os.OpenRoot(dir)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", dir, err)
	}
	defer root.Close()

	var (
		files       []BundleFile
		totalBytes  int64
		skillMD     []byte
		hasSkillMD  bool
		manifestRaw []byte
		hasManifest bool
		replayRaw   []byte
		hasReplay   bool
	)

	var walk func(relDir string) error
	walk = func(relDir string) error {
		openTarget := "."
		if relDir != "" {
			openTarget = relDir
		}
		df, oerr := root.Open(openTarget)
		if oerr != nil {
			return fmt.Errorf("%s: %w", dir, oerr)
		}
		entries, rerr := df.ReadDir(-1)
		_ = df.Close()
		if rerr != nil {
			return fmt.Errorf("%s: %w", dir, rerr)
		}
		slices.SortFunc(entries, func(a, b os.DirEntry) int {
			return strings.Compare(a.Name(), b.Name())
		})

		for _, entry := range entries {
			name := entry.Name()
			if name == "" || name == "." || name == ".." || strings.ContainsAny(name, "/\\\x00") {
				return fmt.Errorf("%s: %w: invalid entry name %q", dir, ErrPathEscape, name)
			}
			relPath := name
			if relDir != "" {
				relPath = relDir + "/" + name
			}

			info, lerr := root.Lstat(relPath)
			if lerr != nil {
				return fmt.Errorf("%s: %s: %w", dir, relPath, lerr)
			}
			if info.Mode()&os.ModeSymlink != 0 {
				return fmt.Errorf("%s: %w: symlink %q is not allowed", dir, ErrPathEscape, relPath)
			}
			if info.IsDir() {
				if relDir == "" && !isAllowedTopDir(name) {
					return fmt.Errorf("%s: %w: disallowed directory %q", dir, ErrPathEscape, relPath)
				}
				if err := walk(relPath); err != nil {
					return err
				}
				continue
			}
			if !info.Mode().IsRegular() {
				return fmt.Errorf("%s: %w: non-regular file %q", dir, ErrPathEscape, relPath)
			}

			if _, verr := ValidateRelativePath(relPath); verr != nil {
				return fmt.Errorf("%s: %w", dir, verr)
			}

			if len(files)+1 > MaxBundleFiles {
				return fmt.Errorf("%s: %w: exceeds %d files", dir, ErrTooManyFiles, MaxBundleFiles)
			}

			remaining := MaxBundleBytes - totalBytes
			if info.Size() > remaining {
				return fmt.Errorf("%s: %w: exceeds %d bytes", dir, ErrBundleTooLarge, MaxBundleBytes)
			}

			f, ferr := root.Open(relPath)
			if ferr != nil {
				return fmt.Errorf("%s: %s: %w", dir, relPath, ferr)
			}

			needBytes := relPath == "SKILL.md" || relPath == "manifest.json" || relPath == "replay.yaml"
			h := sha256.New()
			var buf bytes.Buffer
			var dst io.Writer = h
			if needBytes {
				dst = io.MultiWriter(h, &buf)
			}
			n, cerr := io.Copy(dst, io.LimitReader(f, remaining+1))
			_ = f.Close()
			if cerr != nil {
				return fmt.Errorf("%s: %s: %w", dir, relPath, cerr)
			}
			if n > remaining {
				return fmt.Errorf("%s: %w: exceeds %d bytes", dir, ErrBundleTooLarge, MaxBundleBytes)
			}
			totalBytes += n

			switch relPath {
			case "SKILL.md":
				skillMD = buf.Bytes()
				hasSkillMD = true
			case "manifest.json":
				manifestRaw = buf.Bytes()
				hasManifest = true
			case "replay.yaml":
				replayRaw = buf.Bytes()
				hasReplay = true
			}

			files = append(files, BundleFile{
				Path:   relPath,
				SHA256: hex.EncodeToString(h.Sum(nil)),
				Mode:   canonicalFileMode(info.Mode()),
				Size:   n,
			})
		}
		return nil
	}

	if err := walk(""); err != nil {
		return nil, err
	}

	return assembleSkill(dir, dir, cfg, files, skillMD, hasSkillMD, manifestRaw, hasManifest, replayRaw, hasReplay)
}

func loadFromMemory(label string, inputs []InputFile, cfg loadConfig) (*Skill, error) {
	if len(inputs) > MaxBundleFiles {
		return nil, fmt.Errorf("%s: %w: exceeds %d files", label, ErrTooManyFiles, MaxBundleFiles)
	}

	seen := make(map[string]struct{}, len(inputs))
	files := make([]BundleFile, 0, len(inputs))
	var (
		totalBytes  int64
		skillMD     []byte
		hasSkillMD  bool
		manifestRaw []byte
		hasManifest bool
		replayRaw   []byte
		hasReplay   bool
	)

	for _, in := range inputs {
		if os.FileMode(in.Mode)&os.ModeSymlink != 0 {
			return nil, fmt.Errorf("%s: %w: symlink %q is not allowed", label, ErrPathEscape, in.Path)
		}
		clean, err := ValidateRelativePath(in.Path)
		if err != nil {
			return nil, fmt.Errorf("%s: %w", label, err)
		}
		if _, dup := seen[clean]; dup {
			return nil, fmt.Errorf("%s: %w: duplicate file path %q", label, ports.ErrInvalidInput, clean)
		}
		seen[clean] = struct{}{}

		size := int64(len(in.Content))
		if size > MaxBundleBytes-totalBytes {
			return nil, fmt.Errorf("%s: %w: exceeds %d bytes", label, ErrBundleTooLarge, MaxBundleBytes)
		}
		totalBytes += size

		sum := sha256.Sum256(in.Content)
		mode := modeRegular
		if in.Mode != 0 {
			mode = canonicalFileMode(os.FileMode(in.Mode))
		}

		switch clean {
		case "SKILL.md":
			skillMD = slices.Clone(in.Content)
			hasSkillMD = true
		case "manifest.json":
			manifestRaw = slices.Clone(in.Content)
			hasManifest = true
		case "replay.yaml":
			replayRaw = slices.Clone(in.Content)
			hasReplay = true
		}

		files = append(files, BundleFile{
			Path:   clean,
			SHA256: hex.EncodeToString(sum[:]),
			Mode:   mode,
			Size:   size,
		})
	}

	return assembleSkill(label, "", cfg, files, skillMD, hasSkillMD, manifestRaw, hasManifest, replayRaw, hasReplay)
}

func assembleSkill(
	label string,
	dir string,
	cfg loadConfig,
	files []BundleFile,
	skillMD []byte,
	hasSkillMD bool,
	manifestRaw []byte,
	hasManifest bool,
	replayRaw []byte,
	hasReplay bool,
) (*Skill, error) {
	if !hasSkillMD {
		return nil, fmt.Errorf("%s: SKILL.md: %w", label, os.ErrNotExist)
	}

	slices.SortFunc(files, func(a, b BundleFile) int {
		return strings.Compare(a.Path, b.Path)
	})

	fileMap := make(map[string]BundleFile, len(files))
	var scripts, references, assets []BundleFile
	for _, f := range files {
		fileMap[f.Path] = f
		switch {
		case strings.HasPrefix(f.Path, "scripts/"):
			scripts = append(scripts, f)
		case strings.HasPrefix(f.Path, "references/"):
			references = append(references, f)
		case strings.HasPrefix(f.Path, "assets/"):
			assets = append(assets, f)
		}
	}

	name, desc, body, err := parseSkillMarkdown(label, skillMD)
	if err != nil {
		return nil, err
	}

	var manifest *Manifest
	if hasManifest {
		manifest, err = parseManifest(label, manifestRaw, fileMap)
		if err != nil {
			return nil, err
		}
	}

	var replay *Replay
	if hasReplay {
		replay, err = parseReplay(label, replayRaw)
		if err != nil {
			return nil, err
		}
	}

	return &Skill{
		Name:        name,
		Description: desc,
		Dir:         dir,
		Source:      cfg.source,
		Scope:       cfg.scope,
		Manifest:    manifest,
		Replay:      replay,
		Revision:    cfg.revision,
		Digest:      ComputeDigest(files),
		Files:       files,
		Scripts:     scripts,
		References:  references,
		Assets:      assets,
		body:        body,
	}, nil
}

func parseSkillMarkdown(label string, raw []byte) (name, description, body string, err error) {
	text := string(raw)
	text = strings.TrimPrefix(text, "\xef\xbb\xbf")
	text = strings.ReplaceAll(text, "\r\n", "\n")
	text = strings.ReplaceAll(text, "\r", "\n")

	fm, bodyText, ok := splitFrontMatter(text)
	if !ok {
		return "", "", "", fmt.Errorf("%s: %w: SKILL.md requires YAML front matter delimited by ---", label, ErrMissingFrontMatter)
	}

	var doc yaml.Node
	if err := yaml.Unmarshal([]byte(fm), &doc); err != nil {
		return "", "", "", fmt.Errorf("%s: %w: %v", label, ErrInvalidFrontMatter, err)
	}
	if doc.Kind == 0 || len(doc.Content) == 0 {
		return "", "", "", fmt.Errorf("%s: %w: empty front matter", label, ErrMissingFrontMatter)
	}
	mapping := doc.Content[0]
	if mapping.Kind != yaml.MappingNode {
		return "", "", "", fmt.Errorf("%s: %w: front matter must be a YAML mapping", label, ErrInvalidFrontMatter)
	}

	var (
		hasName bool
		hasDesc bool
	)
	for i := 0; i+1 < len(mapping.Content); i += 2 {
		kNode := mapping.Content[i]
		vNode := mapping.Content[i+1]
		switch kNode.Value {
		case "name":
			if hasName {
				return "", "", "", fmt.Errorf("%s: %w: duplicate name key", label, ErrInvalidFrontMatter)
			}
			if vNode.Tag == "!!null" {
				continue
			}
			if vNode.Kind != yaml.ScalarNode || (vNode.Tag != "" && vNode.Tag != "!!str") {
				return "", "", "", fmt.Errorf("%s: %w: name must be a string", label, ErrInvalidFrontMatter)
			}
			hasName = true
			name = strings.TrimSpace(vNode.Value)
		case "description":
			if hasDesc {
				return "", "", "", fmt.Errorf("%s: %w: duplicate description key", label, ErrInvalidFrontMatter)
			}
			if vNode.Tag == "!!null" {
				continue
			}
			if vNode.Kind != yaml.ScalarNode || (vNode.Tag != "" && vNode.Tag != "!!str") {
				return "", "", "", fmt.Errorf("%s: %w: description must be a string", label, ErrInvalidFrontMatter)
			}
			hasDesc = true
			description = strings.TrimSpace(vNode.Value)
		}
	}

	if !hasName || name == "" {
		return "", "", "", fmt.Errorf("%s: %w: missing name", label, ErrMissingFrontMatter)
	}
	if !hasDesc || description == "" {
		return "", "", "", fmt.Errorf("%s: %w: missing description", label, ErrMissingFrontMatter)
	}

	for _, r := range name {
		if unicode.IsControl(r) {
			return "", "", "", fmt.Errorf("%s: %w: name must not contain control characters", label, ErrInvalidFrontMatter)
		}
	}
	if n := utf8.RuneCountInString(name); n > MaxNameRunes {
		return "", "", "", fmt.Errorf("%s: %w (got %d)", label, ErrNameTooLong, n)
	}
	if n := utf8.RuneCountInString(description); n > MaxDescriptionRunes {
		return "", "", "", fmt.Errorf("%s: %w (got %d)", label, ErrDescriptionTooLong, n)
	}

	body = strings.TrimLeft(bodyText, "\n")
	body = strings.TrimRight(body, " \t\n")
	return name, description, body, nil
}

func splitFrontMatter(text string) (frontMatter, body string, ok bool) {
	firstNL := strings.IndexByte(text, '\n')
	if firstNL < 0 {
		return "", "", false
	}
	if strings.TrimRight(text[:firstNL], " \t") != "---" {
		return "", "", false
	}

	rest := text[firstNL+1:]
	offset := 0
	for {
		nl := strings.IndexByte(rest[offset:], '\n')
		var line string
		var nextOffset int
		if nl < 0 {
			line = rest[offset:]
			nextOffset = len(rest)
		} else {
			line = rest[offset : offset+nl]
			nextOffset = offset + nl + 1
		}
		if strings.TrimRight(line, " \t") == "---" {
			return rest[:offset], rest[nextOffset:], true
		}
		if nl < 0 {
			return "", "", false
		}
		offset = nextOffset
	}
}

func parseManifest(label string, raw []byte, fileMap map[string]BundleFile) (*Manifest, error) {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || trimmed[0] != '{' {
		return nil, fmt.Errorf("%s: %w: expected JSON object", label, ErrInvalidManifest)
	}

	dec := json.NewDecoder(bytes.NewReader(trimmed))
	var m Manifest
	if err := dec.Decode(&m); err != nil {
		return nil, fmt.Errorf("%s: %w: %v", label, ErrInvalidManifest, err)
	}
	var trailing any
	if err := dec.Decode(&trailing); err != io.EOF {
		return nil, fmt.Errorf("%s: %w: unexpected trailing JSON data", label, ErrInvalidManifest)
	}

	if len(bytes.TrimSpace(m.Parameters)) > 0 && !bytes.Equal(bytes.TrimSpace(m.Parameters), []byte("null")) {
		var paramObj map[string]any
		if err := json.Unmarshal(m.Parameters, &paramObj); err != nil || paramObj == nil {
			return nil, fmt.Errorf("%s: %w: parameters must be a JSON Schema object", label, ErrInvalidManifest)
		}
	}

	for _, ak := range m.ActionKinds {
		if !kinds.Valid(ports.ActionKind(ak)) {
			return nil, fmt.Errorf("%s: %w: unknown actionKind %q", label, ErrInvalidManifest, ak)
		}
	}

	if m.Pace != nil {
		if m.Pace.MinDelayMs < 0 || m.Pace.MaxActionsPerMinute < 0 {
			return nil, fmt.Errorf("%s: %w: pace values must be non-negative", label, ErrInvalidManifest)
		}
	}

	seenScripts := make(map[string]struct{}, len(m.Scripts))
	for i := range m.Scripts {
		sc := &m.Scripts[i]
		cleanPath, err := ValidateRelativePath(sc.Path)
		if err != nil {
			return nil, fmt.Errorf("%s: manifest.json scripts[%d]: %w", label, i, err)
		}
		if !strings.HasPrefix(cleanPath, "scripts/") {
			return nil, fmt.Errorf("%s: manifest.json scripts[%d]: %w: script path %q must be under scripts/", label, i, ErrPathEscape, sc.Path)
		}
		if _, dup := seenScripts[cleanPath]; dup {
			return nil, fmt.Errorf("%s: %w: duplicate script path %q", label, ErrInvalidManifest, cleanPath)
		}
		seenScripts[cleanPath] = struct{}{}
		sc.Path = cleanPath

		if !sc.Runtime.Valid() {
			return nil, fmt.Errorf("%s: %w: script %q has unsupported runtime %q (valid: python3, bash)", label, ErrInvalidManifest, cleanPath, sc.Runtime)
		}
		if sc.Runtime == RuntimePython3 && !strings.HasSuffix(cleanPath, ".py") {
			return nil, fmt.Errorf("%s: %w: python3 script %q must end with .py", label, ErrInvalidManifest, cleanPath)
		}
		if sc.Runtime == RuntimeBash && !strings.HasSuffix(cleanPath, ".sh") {
			return nil, fmt.Errorf("%s: %w: bash script %q must end with .sh", label, ErrInvalidManifest, cleanPath)
		}

		sc.Description = strings.TrimSpace(sc.Description)
		if sc.Description == "" {
			return nil, fmt.Errorf("%s: %w: script %q requires a description", label, ErrInvalidManifest, cleanPath)
		}
		if sc.TimeoutSec < 0 {
			return nil, fmt.Errorf("%s: %w: script %q timeoutSec must be non-negative", label, ErrInvalidManifest, cleanPath)
		}
		for _, ak := range sc.ActionKinds {
			if !kinds.Valid(ports.ActionKind(ak)) {
				return nil, fmt.Errorf("%s: %w: script %q has unknown actionKind %q", label, ErrInvalidManifest, cleanPath, ak)
			}
		}
		for _, sec := range sc.Secrets {
			trimmedSec := strings.TrimSpace(sec)
			if trimmedSec == "" || trimmedSec != sec || strings.ContainsAny(sec, " \t\r\n") {
				return nil, fmt.Errorf("%s: %w: script %q declares invalid secret reference", label, ErrInvalidManifest, cleanPath)
			}
		}

		bf, ok := fileMap[cleanPath]
		if !ok {
			return nil, fmt.Errorf("%s: %w: declared script %q does not exist in folder", label, ErrInvalidManifest, cleanPath)
		}
		sc.SHA256 = bf.SHA256

		if sc.RequirementsFile != "" {
			cleanReq, rerr := ValidateRelativePath(sc.RequirementsFile)
			if rerr != nil {
				return nil, fmt.Errorf("%s: manifest.json scripts[%d] requirementsFile: %w", label, i, rerr)
			}
			if _, ok := fileMap[cleanReq]; !ok {
				return nil, fmt.Errorf("%s: %w: script %q requirementsFile %q does not exist in folder", label, ErrInvalidManifest, cleanPath, cleanReq)
			}
			sc.RequirementsFile = cleanReq
		}
	}

	return &m, nil
}

func parseReplay(label string, raw []byte) (*Replay, error) {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 {
		return nil, fmt.Errorf("%s: %w: empty replay.yaml", label, ErrInvalidReplay)
	}

	dec := yaml.NewDecoder(bytes.NewReader(trimmed))
	var r Replay
	if err := dec.Decode(&r); err != nil {
		return nil, fmt.Errorf("%s: %w: %v", label, ErrInvalidReplay, err)
	}
	var extra any
	if err := dec.Decode(&extra); err != io.EOF {
		return nil, fmt.Errorf("%s: %w: multiple YAML documents are not allowed", label, ErrInvalidReplay)
	}

	if r.Version <= 0 {
		return nil, fmt.Errorf("%s: %w: version must be >= 1", label, ErrInvalidReplay)
	}
	r.StartURL = strings.TrimSpace(r.StartURL)
	if r.StartURL == "" {
		return nil, fmt.Errorf("%s: %w: start_url is required", label, ErrInvalidReplay)
	}
	if len(r.Steps) == 0 {
		return nil, fmt.Errorf("%s: %w: steps must not be empty", label, ErrInvalidReplay)
	}

	seenIDs := make(map[string]struct{}, len(r.Steps))
	for i := range r.Steps {
		st := &r.Steps[i]
		st.ID = strings.TrimSpace(st.ID)
		if st.ID == "" {
			return nil, fmt.Errorf("%s: %w: steps[%d] id is required", label, ErrInvalidReplay, i)
		}
		if _, dup := seenIDs[st.ID]; dup {
			return nil, fmt.Errorf("%s: %w: duplicate step id %q", label, ErrInvalidReplay, st.ID)
		}
		seenIDs[st.ID] = struct{}{}

		if !st.Do.Valid() {
			return nil, fmt.Errorf("%s: %w: step %q has unsupported action %q", label, ErrInvalidReplay, st.ID, st.Do)
		}
		if st.Expect != nil && st.Expect.WithinMS < 0 {
			return nil, fmt.Errorf("%s: %w: step %q expect.within_ms must be non-negative", label, ErrInvalidReplay, st.ID)
		}
	}

	return &r, nil
}

func summarySource(src Source, sc Scope) string {
	if src == SourcePlugin {
		return "plugin"
	}
	if sc == ScopeAccount {
		return "account"
	}
	if sc == ScopeBot {
		return "bot"
	}
	return string(src)
}

func cloneScriptSpec(sc ScriptSpec) ScriptSpec {
	cp := sc
	cp.ActionKinds = slices.Clone(sc.ActionKinds)
	cp.Secrets = slices.Clone(sc.Secrets)
	return cp
}

func emitLoadLog(cfg loadConfig, sk *Skill, err error) {
	if cfg.logger == nil {
		return
	}
	outcome := "ok"
	skillName := ""
	digest := ""
	fileCount := 0
	if sk != nil {
		skillName = sk.Name
		digest = sk.Digest
		fileCount = len(sk.Files)
	}
	if err != nil {
		outcome = outcomeForError(err)
	}
	cfg.logger.InfoContext(
		cfg.ctx,
		LogEvent,
		slog.String("account_id", cfg.accountID),
		slog.String("bot_id", cfg.botID),
		slog.String("run_id", cfg.runID),
		slog.String("outcome", outcome),
		slog.String("op", "load"),
		slog.String("skill_name", skillName),
		slog.String("source", string(cfg.source)),
		slog.String("digest", digest),
		slog.Int("file_count", fileCount),
	)
}

func outcomeForError(err error) string {
	switch {
	case err == nil:
		return "ok"
	case errors.Is(err, ErrMissingFrontMatter):
		return "missing_front_matter"
	case errors.Is(err, ErrInvalidFrontMatter):
		return "invalid_front_matter"
	case errors.Is(err, ErrNameTooLong):
		return "name_too_long"
	case errors.Is(err, ErrDescriptionTooLong):
		return "description_too_long"
	case errors.Is(err, ErrInvalidManifest):
		return "invalid_manifest"
	case errors.Is(err, ErrInvalidReplay):
		return "invalid_replay"
	case errors.Is(err, ErrPathEscape):
		return "path_escape"
	case errors.Is(err, ErrTooManyFiles):
		return "too_many_files"
	case errors.Is(err, ErrBundleTooLarge):
		return "bundle_too_large"
	case errors.Is(err, ErrSkillNotFound):
		return "not_found"
	case errors.Is(err, os.ErrNotExist):
		return "not_found"
	default:
		return "error"
	}
}
