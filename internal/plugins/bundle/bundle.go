// Package bundle reads, digests, packs, and validates HUGO plugin bundles
// (`plugin.json`, optional `mcp.json`, optional `hugo.json`, `skills/<name>/`,
// `routines/*.yaml`, `bots/*.yaml`, and `policies/*.cel.yaml`) from directories
// or `.hugoplugin` (`tar.zst`) archives per docs/spec/EXTENSIONS.md and
// docs/spec/DESIGN.md §13.
package bundle

import (
	"archive/tar"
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
	"time"

	"github.com/klauspost/compress/zstd"

	"github.com/hugo-ai/hugo/internal/policy/cel"
	"github.com/hugo-ai/hugo/internal/skills/loader"
	"github.com/hugo-ai/hugo/pkg/ports"
)

const (
	// LogEvent is the canonical structured log event name for PLG-BUNDLE.
	LogEvent = "plg.plg_bundle"

	// MaxBundleBytes is the maximum aggregate uncompressed file size permitted
	// across all files in a plugin bundle (20 MiB; docs/spec/EXTENSIONS.md).
	MaxBundleBytes int64 = 20 * 1024 * 1024

	// MaxCompressedArchiveBytes caps the compressed input size of a .hugoplugin
	// (tar.zst) archive stream.
	MaxCompressedArchiveBytes int64 = 20 * 1024 * 1024

	// MaxArchiveExpandedBytes caps total decompressed bytes read from a tar.zst
	// stream (tar headers + padding + file payloads) to stop decompression and
	// tar-header bombs before memory/CPU exhaustion.
	MaxArchiveExpandedBytes int64 = 24 * 1024 * 1024

	// MaxBundleFiles caps the maximum number of regular files allowed in a bundle.
	MaxBundleFiles = 500

	// maxTarHeaders bounds total tar headers (including directories) processed
	// from a tar.zst archive to stop empty-directory tar bombs.
	maxTarHeaders = MaxBundleFiles * 4

	// MaxPathDepth bounds directory nesting depth in a plugin bundle.
	MaxPathDepth = 32

	// MaxZstdWindowBytes caps the Zstandard decoder window size (8 MiB).
	MaxZstdWindowBytes = 8 * 1024 * 1024

	// MaxZstdDecoderMemory caps total Zstandard decoder memory allocation (32 MiB).
	MaxZstdDecoderMemory = 32 * 1024 * 1024

	// MaxNameLen is the maximum length of a plugin or server identifier.
	MaxNameLen = 64

	// MaxDescriptionRunes bounds plugin.json description length.
	MaxDescriptionRunes = 2000

	modeRegular    uint32 = 0o644
	modeExecutable uint32 = 0o755
)

var (
	// ErrMissingManifest indicates the bundle does not contain plugin.json.
	ErrMissingManifest = fmt.Errorf("%w: missing plugin.json", ports.ErrInvalidInput)
	// ErrInvalidManifest indicates plugin.json is malformed or fails validation.
	ErrInvalidManifest = fmt.Errorf("%w: invalid plugin.json", ports.ErrInvalidInput)
	// ErrInvalidMCP indicates mcp.json is malformed or fails validation.
	ErrInvalidMCP = fmt.Errorf("%w: invalid mcp.json", ports.ErrInvalidInput)
	// ErrInvalidHugo indicates hugo.json is malformed or fails validation.
	ErrInvalidHugo = fmt.Errorf("%w: invalid hugo.json", ports.ErrInvalidInput)
	// ErrInvalidName indicates a plugin or server name violates naming rules.
	ErrInvalidName = fmt.Errorf("%w: invalid plugin name", ports.ErrInvalidInput)
	// ErrInvalidVersion indicates a plugin version is missing or invalid SemVer.
	ErrInvalidVersion = fmt.Errorf("%w: invalid plugin version", ports.ErrInvalidInput)
	// ErrPlaceholderRejected indicates a forbidden ${VAR} placeholder was found.
	ErrPlaceholderRejected = fmt.Errorf("%w: placeholder ${VAR} rejected", ports.ErrInvalidInput)
	// ErrInsecureEndpoint indicates a remote MCP endpoint does not use public HTTPS.
	ErrInsecureEndpoint = fmt.Errorf("%w: insecure remote endpoint", ports.ErrInvalidInput)
	// ErrPrivateEndpoint indicates a remote MCP endpoint resolves to or targets a private/non-public IP range.
	ErrPrivateEndpoint = fmt.Errorf("%w: private_endpoint", ports.ErrInvalidInput)
	// ErrEndpointResolution indicates DNS resolution for a remote MCP endpoint failed.
	ErrEndpointResolution = fmt.Errorf("%w: endpoint resolution failed", ports.ErrInvalidInput)
	// ErrUnpinnedStdio indicates a stdio MCP server does not pin its package version.
	ErrUnpinnedStdio = fmt.Errorf("%w: unpinned stdio server package version", ports.ErrInvalidInput)
	// ErrInvalidSkill indicates a bundled skill folder failed SKL-LOADER validation.
	ErrInvalidSkill = fmt.Errorf("%w: invalid skill", ports.ErrInvalidInput)
	// ErrInvalidSkillScript indicates a skill script failed hugo.json permissions.skillScripts validation.
	ErrInvalidSkillScript = fmt.Errorf("%w: invalid or undeclared skill script", ports.ErrInvalidInput)
	// ErrInvalidRoutine indicates a bundled routine YAML failed validation.
	ErrInvalidRoutine = fmt.Errorf("%w: invalid routine", ports.ErrInvalidInput)
	// ErrInvalidBotTemplate indicates a bundled bot template YAML failed validation.
	ErrInvalidBotTemplate = fmt.Errorf("%w: invalid bot template", ports.ErrInvalidInput)
	// ErrInvalidPolicy indicates a bundled policy .cel.yaml file failed validation.
	ErrInvalidPolicy = fmt.Errorf("%w: invalid policy", ports.ErrInvalidInput)
	// ErrPathEscape indicates a symlink, hardlink, absolute path, traversal, or special file.
	ErrPathEscape = fmt.Errorf("%w: path escape, symlink, or absolute path", ports.ErrInvalidInput)
	// ErrBundleTooLarge indicates the bundle exceeds the 20 MiB size limit.
	ErrBundleTooLarge = fmt.Errorf("%w: bundle exceeds 20 MB limit", ports.ErrInvalidInput)
	// ErrTooManyFiles indicates the bundle exceeds MaxBundleFiles.
	ErrTooManyFiles = fmt.Errorf("%w: bundle exceeds max file count", ports.ErrInvalidInput)
	// ErrDecompressionBomb indicates a tar.zst archive expanded past safe bounds.
	ErrDecompressionBomb = fmt.Errorf("%w: decompression bomb", ErrBundleTooLarge)
	// ErrInvalidArchive indicates a corrupt or structurally invalid tar.zst archive.
	ErrInvalidArchive = fmt.Errorf("%w: invalid tar.zst archive", ports.ErrInvalidInput)
)

// Author identifies the plugin author in plugin.json. It accepts either an
// object (`{"name": "...", "url": "...", "email": "..."}`) or a JSON string.
type Author struct {
	Name  string `json:"name"`
	URL   string `json:"url,omitempty"`
	Email string `json:"email,omitempty"`
}

// UnmarshalJSON decodes Author from either a JSON object or a bare string.
func (a *Author) UnmarshalJSON(data []byte) error {
	trimmed := bytes.TrimSpace(data)
	if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) {
		*a = Author{}
		return nil
	}
	if trimmed[0] == '"' {
		var name string
		if err := json.Unmarshal(trimmed, &name); err != nil {
			return err
		}
		*a = Author{Name: name}
		return nil
	}
	type authorAlias Author
	var decoded authorAlias
	if err := json.Unmarshal(trimmed, &decoded); err != nil {
		return err
	}
	*a = Author(decoded)
	return nil
}

// PluginJSON models plugin.json identity metadata (docs/spec/EXTENSIONS.md).
type PluginJSON struct {
	Schema      string   `json:"$schema,omitempty"`
	Name        string   `json:"name"`
	Version     string   `json:"version"`
	Description string   `json:"description"`
	Author      Author   `json:"author,omitempty"`
	License     string   `json:"license,omitempty"`
	Keywords    []string `json:"keywords,omitempty"`
}

// MCPServerConfig models one server entry inside mcp.json `mcpServers`.
type MCPServerConfig struct {
	Type    string            `json:"type"`
	URL     string            `json:"url,omitempty"`
	Headers map[string]string `json:"headers,omitempty"`
	Command string            `json:"command,omitempty"`
	Args    []string          `json:"args,omitempty"`
}

// MCPJSON models optional mcp.json server definitions.
type MCPJSON struct {
	Schema     string                     `json:"$schema,omitempty"`
	MCPServers map[string]MCPServerConfig `json:"mcpServers"`
}

// StdioServerSpec models one sandboxed stdio MCP server declared in hugo.json.
type StdioServerSpec struct {
	Name    string   `json:"name"`
	Command string   `json:"command"`
	Args    []string `json:"args,omitempty"`
	RunsOn  string   `json:"runsOn"`
}

// SecretSpec models one secret declared in hugo.json `permissions.secrets[]`.
type SecretSpec struct {
	Name  string `json:"name"`
	Label string `json:"label"`
	Help  string `json:"help,omitempty"`
}

// SkillScriptSpec models one executable skill script declaration in hugo.json
// `permissions.skillScripts[]` (CR-003, D-041).
type SkillScriptSpec struct {
	Skill   string               `json:"skill"`
	Script  string               `json:"script"`
	Runtime loader.ScriptRuntime `json:"runtime"`
	SHA256  string               `json:"sha256"`
}

// Permissions models hugo.json `permissions`.
type Permissions struct {
	Sites        []string          `json:"sites,omitempty"`
	ActionKinds  []string          `json:"actionKinds,omitempty"`
	StdioServers []StdioServerSpec `json:"stdioServers,omitempty"`
	Secrets      []SecretSpec      `json:"secrets,omitempty"`
	SkillScripts []SkillScriptSpec `json:"skillScripts,omitempty"`
}

// PageRule models one browser extension page rule in hugo.json `pageRules[]`.
type PageRule struct {
	Match      string `json:"match"`
	OfferSkill string `json:"offerSkill"`
}

// HugoJSON models optional HUGO-specific extensions in hugo.json.
type HugoJSON struct {
	Hugo           string      `json:"hugo"`
	MinHugoVersion string      `json:"minHugoVersion,omitempty"`
	Permissions    Permissions `json:"permissions,omitempty"`
	Routines       []string    `json:"routines,omitempty"`
	BotTemplates   []string    `json:"botTemplates,omitempty"`
	Policies       []string    `json:"policies,omitempty"`
	PageRules      []PageRule  `json:"pageRules,omitempty"`
}

// RoutineTrigger models one trigger in a bundled routine YAML file.
type RoutineTrigger struct {
	Kind     string         `yaml:"kind" json:"kind"`
	Cron     string         `yaml:"cron,omitempty" json:"cron,omitempty"`
	Preset   string         `yaml:"preset,omitempty" json:"preset,omitempty"`
	TZ       string         `yaml:"tz,omitempty" json:"tz,omitempty"`
	Timezone string         `yaml:"timezone,omitempty" json:"timezone,omitempty"`
	At       string         `yaml:"at,omitempty" json:"at,omitempty"`
	RunAt    string         `yaml:"run_at,omitempty" json:"run_at,omitempty"`
	Extra    map[string]any `yaml:",inline" json:"extra,omitempty"`
}

// RoutineSpec models one routine YAML file (`routines/*.yaml`).
type RoutineSpec struct {
	Path        string           `yaml:"-" json:"path"`
	Name        string           `yaml:"name" json:"name"`
	Instruction string           `yaml:"instruction" json:"instruction"`
	Triggers    []RoutineTrigger `yaml:"triggers" json:"triggers"`
}

// BotModels models role-to-model overrides in a bot template (`bots/*.yaml`).
type BotModels struct {
	Main     string `yaml:"main,omitempty" json:"main,omitempty"`
	Computer string `yaml:"computer,omitempty" json:"computer,omitempty"`
	Approval string `yaml:"approval,omitempty" json:"approval,omitempty"`
	Upkeep   string `yaml:"upkeep,omitempty" json:"upkeep,omitempty"`
}

// BotComputer models computer preferences in a bot template (`bots/*.yaml`).
type BotComputer struct {
	Provider  string `yaml:"provider,omitempty" json:"provider,omitempty"`
	Size      string `yaml:"size,omitempty" json:"size,omitempty"`
	Placement string `yaml:"placement,omitempty" json:"placement,omitempty"`
}

// BotGrants models symbolic capability grants in a bot template (`bots/*.yaml`).
type BotGrants struct {
	MCP         []string `yaml:"mcp,omitempty" json:"mcp,omitempty"`
	Skills      []string `yaml:"skills,omitempty" json:"skills,omitempty"`
	Builtin     []string `yaml:"builtin,omitempty" json:"builtin,omitempty"`
	Delegate    []string `yaml:"delegate,omitempty" json:"delegate,omitempty"`
	Credentials []string `yaml:"credentials,omitempty" json:"credentials,omitempty"`
}

// BotTemplateSpec models one bot template YAML file (`bots/*.yaml`).
type BotTemplateSpec struct {
	Path           string         `yaml:"-" json:"path"`
	Name           string         `yaml:"name" json:"name"`
	Avatar         string         `yaml:"avatar,omitempty" json:"avatar,omitempty"`
	Instructions   string         `yaml:"instructions" json:"instructions"`
	Models         *BotModels     `yaml:"models,omitempty" json:"models,omitempty"`
	Computer       *BotComputer   `yaml:"computer,omitempty" json:"computer,omitempty"`
	BrowserRouting map[string]any `yaml:"browser_routing,omitempty" json:"browser_routing,omitempty"`
	ApprovalMode   string         `yaml:"approval_mode,omitempty" json:"approval_mode,omitempty"`
	Grants         *BotGrants     `yaml:"grants,omitempty" json:"grants,omitempty"`
	Routines       []RoutineSpec  `yaml:"routines,omitempty" json:"routines,omitempty"`
}

// PolicyFileSpec models one parsed policy `.cel.yaml` file (`policies/*.cel.yaml`).
type PolicyFileSpec struct {
	Path  string         `json:"path"`
	Rules []cel.RuleSpec `json:"rules"`
}

// FileEntry describes one normalized regular file in a plugin bundle.
type FileEntry struct {
	Path   string `json:"path"`
	SHA256 string `json:"sha256"`
	Mode   uint32 `json:"mode"`
	Size   int64  `json:"size"`
}

// InputFile supplies one file for in-memory bundle loading via ReadFiles.
type InputFile struct {
	Path    string
	Content []byte
	Mode    uint32
}

// Bundle is the immutable, digested representation of a loaded plugin bundle
// read from a directory, tar.zst archive, or in-memory file set.
type Bundle struct {
	Manifest   PluginJSON
	MCP        *MCPJSON
	Hugo       *HugoJSON
	Files      map[string][]byte
	Entries    []FileEntry
	Digest     [32]byte
	TotalBytes int64
	Source     string

	unknownManifestFields []string
	unknownMCPFields      []string
	unknownHugoFields     []string
}

// DigestHex returns the lowercase 64-character hex SHA-256 of the bundle.
func (b *Bundle) DigestHex() string {
	if b == nil {
		return ""
	}
	return hex.EncodeToString(b.Digest[:])
}

// CanonicalDigest returns the canonical `"sha256:<hex>"` digest string.
func (b *Bundle) CanonicalDigest() string {
	if b == nil {
		return ""
	}
	return "sha256:" + b.DigestHex()
}

// Ref returns the `<name>@<version>` plugin reference string.
func (b *Bundle) Ref() string {
	if b == nil {
		return ""
	}
	return b.Manifest.Name + "@" + b.Manifest.Version
}

// ReadOption configures optional telemetry and context metadata for Read*.
type ReadOption func(*readConfig)

type readConfig struct {
	ctx       context.Context
	logger    *slog.Logger
	accountID string
	botID     string
	runID     string
}

func defaultReadConfig(opts []ReadOption) readConfig {
	cfg := readConfig{ctx: context.Background()}
	for _, opt := range opts {
		if opt != nil {
			opt(&cfg)
		}
	}
	if cfg.ctx == nil {
		cfg.ctx = context.Background()
	}
	return cfg
}

// WithReadContext attaches a context for structured log correlation during reads.
func WithReadContext(ctx context.Context) ReadOption {
	return func(c *readConfig) {
		c.ctx = ctx
	}
}

// WithReadLogger attaches a structured slog.Logger for plg.plg_bundle events.
func WithReadLogger(l *slog.Logger) ReadOption {
	return func(c *readConfig) {
		c.logger = l
	}
}

// WithReadLogContext attaches tenant, bot, and run identifiers to plg.plg_bundle read logs.
func WithReadLogContext(accountID, botID, runID string) ReadOption {
	return func(c *readConfig) {
		c.accountID = strings.TrimSpace(accountID)
		c.botID = strings.TrimSpace(botID)
		c.runID = strings.TrimSpace(runID)
	}
}

// Read auto-detects whether path is a directory or a `.hugoplugin` (`tar.zst`)
// regular file, rejecting symlinks and non-regular/non-directory paths.
func Read(p string, opts ...ReadOption) (*Bundle, error) {
	trimmed := strings.TrimSpace(p)
	if trimmed == "" {
		return nil, fmt.Errorf("%w: bundle path is required", ports.ErrInvalidInput)
	}
	cleanPath := filepath.Clean(trimmed)
	info, err := os.Lstat(cleanPath)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", cleanPath, err)
	}
	if info.Mode()&os.ModeSymlink != 0 {
		return nil, fmt.Errorf("%s: %w: bundle path is a symlink", cleanPath, ErrPathEscape)
	}
	if info.IsDir() {
		return ReadDir(cleanPath, opts...)
	}
	if info.Mode().IsRegular() {
		return ReadArchive(cleanPath, opts...)
	}
	return nil, fmt.Errorf("%s: %w: bundle path must be a directory or regular file", cleanPath, ErrPathEscape)
}

// ReadDir reads and digests a plugin bundle from a directory on disk using
// os.OpenRoot path confinement, rejecting symlinks, special files, path escapes,
// file-count overflows, and bundles exceeding MaxBundleBytes (20 MiB).
func ReadDir(dir string, opts ...ReadOption) (*Bundle, error) {
	cfg := defaultReadConfig(opts)
	trimmed := strings.TrimSpace(dir)
	if trimmed == "" {
		return nil, fmt.Errorf("%w: bundle directory is required", ports.ErrInvalidInput)
	}
	cleanDir := filepath.Clean(trimmed)

	b, err := readFromDir(cleanDir)
	emitReadLog(cfg, b, err)
	return b, err
}

// ReadArchive reads and digests a `.hugoplugin` (`tar.zst`) archive file from disk.
func ReadArchive(archivePath string, opts ...ReadOption) (*Bundle, error) {
	cfg := defaultReadConfig(opts)
	trimmed := strings.TrimSpace(archivePath)
	if trimmed == "" {
		return nil, fmt.Errorf("%w: archive path is required", ports.ErrInvalidInput)
	}
	cleanPath := filepath.Clean(trimmed)

	b, err := readFromArchiveFile(cleanPath)
	emitReadLog(cfg, b, err)
	return b, err
}

// ReadTarZst reads and digests a `.hugoplugin` (`tar.zst`) stream from r,
// guarding against tar-slip, symlinks/hardlinks, duplicate entries, and
// Zstandard / tar decompression bombs.
func ReadTarZst(r io.Reader, opts ...ReadOption) (*Bundle, error) {
	cfg := defaultReadConfig(opts)
	if r == nil {
		return nil, fmt.Errorf("%w: nil archive reader", ErrInvalidArchive)
	}

	b, err := readFromTarZst("<tar.zst>", r)
	emitReadLog(cfg, b, err)
	return b, err
}

// ReadFiles reads and digests a plugin bundle supplied in memory.
func ReadFiles(source string, files []InputFile, opts ...ReadOption) (*Bundle, error) {
	cfg := defaultReadConfig(opts)
	label := strings.TrimSpace(source)
	if label == "" {
		label = "<bundle>"
	}

	b, err := readFromMemory(label, files)
	emitReadLog(cfg, b, err)
	return b, err
}

// Pack writes b as a deterministic `.hugoplugin` (`tar.zst`) archive to w.
// Entries are written in sorted path order with zeroed timestamps, zeroed
// ownership metadata, and canonical POSIX permissions (`0644`/`0755`).
func Pack(b *Bundle, w io.Writer) error {
	if b == nil {
		return fmt.Errorf("%w: nil bundle", ports.ErrInvalidInput)
	}
	if w == nil {
		return fmt.Errorf("%w: nil writer", ports.ErrInvalidInput)
	}

	entries := make([]FileEntry, len(b.Entries))
	copy(entries, b.Entries)
	if len(entries) == 0 && len(b.Files) > 0 {
		for p, data := range b.Files {
			clean, err := ValidateBundlePath(p)
			if err != nil {
				return err
			}
			sum := sha256.Sum256(data)
			entries = append(entries, FileEntry{
				Path:   clean,
				SHA256: hex.EncodeToString(sum[:]),
				Mode:   modeRegular,
				Size:   int64(len(data)),
			})
		}
	}
	slices.SortFunc(entries, func(a, b FileEntry) int {
		return strings.Compare(a.Path, b.Path)
	})

	zw, err := zstd.NewWriter(w, zstd.WithEncoderConcurrency(1))
	if err != nil {
		return fmt.Errorf("pack zstd writer: %w", err)
	}
	tw := tar.NewWriter(zw)

	var total int64
	for _, entry := range entries {
		clean, verr := ValidateBundlePath(entry.Path)
		if verr != nil {
			_ = tw.Close()
			_ = zw.Close()
			return verr
		}
		data, ok := b.Files[clean]
		if !ok {
			_ = tw.Close()
			_ = zw.Close()
			return fmt.Errorf("%w: missing file bytes for %q", ports.ErrInvalidInput, clean)
		}
		if int64(len(data)) > MaxBundleBytes-total {
			_ = tw.Close()
			_ = zw.Close()
			return fmt.Errorf("%w: exceeds %d bytes", ErrBundleTooLarge, MaxBundleBytes)
		}
		total += int64(len(data))

		mode := canonicalFileMode(os.FileMode(entry.Mode))
		hdr := &tar.Header{
			Typeflag: tar.TypeReg,
			Name:     clean,
			Size:     int64(len(data)),
			Mode:     int64(mode),
			ModTime:  time.Unix(0, 0).UTC(),
			Uid:      0,
			Gid:      0,
			Uname:    "",
			Gname:    "",
			Format:   tar.FormatPAX,
		}
		if err := tw.WriteHeader(hdr); err != nil {
			_ = tw.Close()
			_ = zw.Close()
			return fmt.Errorf("pack tar header %q: %w", clean, err)
		}
		if _, err := tw.Write(data); err != nil {
			_ = tw.Close()
			_ = zw.Close()
			return fmt.Errorf("pack tar body %q: %w", clean, err)
		}
	}

	if err := tw.Close(); err != nil {
		_ = zw.Close()
		return fmt.Errorf("pack close tar: %w", err)
	}
	if err := zw.Close(); err != nil {
		return fmt.Errorf("pack close zstd: %w", err)
	}
	return nil
}

// ComputeDigest computes the canonical SHA-256 digest over sorted
// `(path, sha256, canonical_mode)` entries so directory, archive, and in-memory
// representations of identical content produce the exact same digest.
func ComputeDigest(entries []FileEntry) [32]byte {
	sorted := make([]FileEntry, len(entries))
	copy(sorted, entries)
	slices.SortFunc(sorted, func(a, b FileEntry) int {
		return strings.Compare(a.Path, b.Path)
	})
	h := sha256.New()
	for _, e := range sorted {
		mode := canonicalFileMode(os.FileMode(e.Mode))
		fmt.Fprintf(h, "%s\x00%s\x00%04o\n", e.Path, strings.ToLower(e.SHA256), mode)
	}
	var out [32]byte
	copy(out[:], h.Sum(nil))
	return out
}

// ValidateBundlePath verifies that raw is a clean, relative POSIX file path
// free of absolute prefixes, drive letters, backslashes, `..`/`.` segments,
// NUL/control characters, and excessive nesting.
func ValidateBundlePath(raw string) (string, error) {
	if raw == "" {
		return "", fmt.Errorf("%w: empty path", ErrPathEscape)
	}
	for i := 0; i < len(raw); i++ {
		c := raw[i]
		if c < 0x20 || c == 0x7f {
			return "", fmt.Errorf("%w: path contains control character", ErrPathEscape)
		}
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
	if len(raw) >= 2 && raw[1] == ':' && ((raw[0] >= 'a' && raw[0] <= 'z') || (raw[0] >= 'A' && raw[0] <= 'Z')) {
		return "", fmt.Errorf("%w: drive-prefixed path %q is not allowed", ErrPathEscape, raw)
	}

	parts := strings.Split(raw, "/")
	if len(parts) > MaxPathDepth {
		return "", fmt.Errorf("%w: path %q exceeds max depth %d", ErrPathEscape, raw, MaxPathDepth)
	}
	for _, seg := range parts {
		if seg == "" || seg == "." || seg == ".." {
			return "", fmt.Errorf("%w: invalid path segment in %q", ErrPathEscape, raw)
		}
	}

	cleaned := path.Clean(raw)
	if cleaned != raw {
		return "", fmt.Errorf("%w: non-canonical path %q", ErrPathEscape, raw)
	}
	return cleaned, nil
}

func normalizeTarPath(raw string, isDir bool) (clean string, skipRoot bool, err error) {
	if raw == "" {
		return "", false, fmt.Errorf("%w: empty archive entry path", ErrPathEscape)
	}
	for i := 0; i < len(raw); i++ {
		c := raw[i]
		if c < 0x20 || c == 0x7f {
			return "", false, fmt.Errorf("%w: archive entry path contains control character", ErrPathEscape)
		}
	}
	if strings.ContainsRune(raw, '\\') {
		return "", false, fmt.Errorf("%w: backslashes are not allowed in %q", ErrPathEscape, raw)
	}
	if strings.HasPrefix(raw, "/") || filepath.IsAbs(raw) || filepath.VolumeName(raw) != "" {
		return "", false, fmt.Errorf("%w: absolute path %q is not allowed", ErrPathEscape, raw)
	}
	if len(raw) >= 2 && raw[1] == ':' && ((raw[0] >= 'a' && raw[0] <= 'z') || (raw[0] >= 'A' && raw[0] <= 'Z')) {
		return "", false, fmt.Errorf("%w: drive-prefixed path %q is not allowed", ErrPathEscape, raw)
	}

	trimmed := raw
	if isDir {
		if trimmed == "." || trimmed == "./" {
			return "", true, nil
		}
		trimmed = strings.TrimSuffix(trimmed, "/")
	}
	trimmed = strings.TrimPrefix(trimmed, "./")
	clean, err = ValidateBundlePath(trimmed)
	if err != nil {
		return "", false, err
	}
	return clean, false, nil
}

func canonicalFileMode(m os.FileMode) uint32 {
	if m&0o111 != 0 {
		return modeExecutable
	}
	return modeRegular
}

func readFromDir(dir string) (*Bundle, error) {
	dirInfo, err := os.Lstat(dir)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", dir, err)
	}
	if dirInfo.Mode()&os.ModeSymlink != 0 {
		return nil, fmt.Errorf("%s: %w: bundle directory is a symlink", dir, ErrPathEscape)
	}
	if !dirInfo.IsDir() {
		return nil, fmt.Errorf("%s: %w: bundle path is not a directory", dir, ports.ErrInvalidInput)
	}

	root, err := os.OpenRoot(dir)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", dir, err)
	}
	defer root.Close()

	files := make(map[string][]byte)
	var entries []FileEntry
	var totalBytes int64

	var walk func(relDir string, depth int) error
	walk = func(relDir string, depth int) error {
		if depth > MaxPathDepth {
			return fmt.Errorf("%s: %w: directory depth exceeds %d", dir, ErrPathEscape, MaxPathDepth)
		}
		target := "."
		if relDir != "" {
			target = relDir
		}
		df, oerr := root.Open(target)
		if oerr != nil {
			return fmt.Errorf("%s: %w", dir, oerr)
		}
		dirEntries, rerr := df.ReadDir(-1)
		_ = df.Close()
		if rerr != nil {
			return fmt.Errorf("%s: %w", dir, rerr)
		}
		slices.SortFunc(dirEntries, func(a, b os.DirEntry) int {
			return strings.Compare(a.Name(), b.Name())
		})

		for _, de := range dirEntries {
			name := de.Name()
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
				if err := walk(relPath, depth+1); err != nil {
					return err
				}
				continue
			}
			if !info.Mode().IsRegular() {
				return fmt.Errorf("%s: %w: non-regular file %q is not allowed", dir, ErrPathEscape, relPath)
			}

			clean, verr := ValidateBundlePath(relPath)
			if verr != nil {
				return fmt.Errorf("%s: %w", dir, verr)
			}
			if len(entries)+1 > MaxBundleFiles {
				return fmt.Errorf("%s: %w: exceeds %d files", dir, ErrTooManyFiles, MaxBundleFiles)
			}
			remaining := MaxBundleBytes - totalBytes
			if info.Size() > remaining {
				return fmt.Errorf("%s: %w: exceeds %d bytes", dir, ErrBundleTooLarge, MaxBundleBytes)
			}

			f, ferr := root.Open(clean)
			if ferr != nil {
				return fmt.Errorf("%s: %s: %w", dir, clean, ferr)
			}
			finfo, serr := f.Stat()
			if serr != nil {
				_ = f.Close()
				return fmt.Errorf("%s: %s: %w", dir, clean, serr)
			}
			if !finfo.Mode().IsRegular() || !os.SameFile(info, finfo) {
				_ = f.Close()
				return fmt.Errorf("%s: %w: file %q changed during read", dir, ErrPathEscape, clean)
			}

			data, cerr := io.ReadAll(io.LimitReader(f, remaining+1))
			_ = f.Close()
			if cerr != nil {
				return fmt.Errorf("%s: %s: %w", dir, clean, cerr)
			}
			if int64(len(data)) > remaining {
				return fmt.Errorf("%s: %w: exceeds %d bytes", dir, ErrBundleTooLarge, MaxBundleBytes)
			}
			totalBytes += int64(len(data))

			sum := sha256.Sum256(data)
			files[clean] = data
			entries = append(entries, FileEntry{
				Path:   clean,
				SHA256: hex.EncodeToString(sum[:]),
				Mode:   canonicalFileMode(finfo.Mode()),
				Size:   int64(len(data)),
			})
		}
		return nil
	}

	if err := walk("", 0); err != nil {
		return nil, err
	}

	return assembleBundle(dir, files, entries, totalBytes)
}

func readFromArchiveFile(archivePath string) (*Bundle, error) {
	linfo, err := os.Lstat(archivePath)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", archivePath, err)
	}
	if linfo.Mode()&os.ModeSymlink != 0 {
		return nil, fmt.Errorf("%s: %w: archive path is a symlink", archivePath, ErrPathEscape)
	}
	if !linfo.Mode().IsRegular() {
		return nil, fmt.Errorf("%s: %w: archive path is not a regular file", archivePath, ErrPathEscape)
	}
	if linfo.Size() > MaxCompressedArchiveBytes {
		return nil, fmt.Errorf("%s: %w: compressed archive exceeds %d bytes", archivePath, ErrBundleTooLarge, MaxCompressedArchiveBytes)
	}

	f, err := os.Open(archivePath)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", archivePath, err)
	}
	defer f.Close()

	finfo, err := f.Stat()
	if err != nil {
		return nil, fmt.Errorf("%s: %w", archivePath, err)
	}
	if !finfo.Mode().IsRegular() || !os.SameFile(linfo, finfo) {
		return nil, fmt.Errorf("%s: %w: archive changed during open", archivePath, ErrPathEscape)
	}
	if finfo.Size() > MaxCompressedArchiveBytes {
		return nil, fmt.Errorf("%s: %w: compressed archive exceeds %d bytes", archivePath, ErrBundleTooLarge, MaxCompressedArchiveBytes)
	}

	return readFromTarZst(archivePath, f)
}

type boundedReader struct {
	r         io.Reader
	limit     int64
	readBytes int64
	exceeded  bool
	limitErr  error
}

func (b *boundedReader) Read(p []byte) (int, error) {
	if b.exceeded {
		return 0, b.limitErr
	}
	rem := b.limit - b.readBytes
	if rem <= 0 {
		var probe [1]byte
		n, err := b.r.Read(probe[:])
		if n > 0 {
			b.exceeded = true
			return 0, b.limitErr
		}
		return 0, err
	}
	if int64(len(p)) > rem {
		p = p[:rem]
	}
	n, err := b.r.Read(p)
	b.readBytes += int64(n)
	return n, err
}

func readFromTarZst(source string, r io.Reader) (*Bundle, error) {
	compressed := &boundedReader{
		r:        r,
		limit:    MaxCompressedArchiveBytes,
		limitErr: fmt.Errorf("%s: %w: compressed archive exceeds %d bytes", source, ErrBundleTooLarge, MaxCompressedArchiveBytes),
	}

	dec, err := zstd.NewReader(
		compressed,
		zstd.WithDecoderConcurrency(1),
		zstd.WithDecoderMaxWindow(MaxZstdWindowBytes),
		zstd.WithDecoderMaxMemory(MaxZstdDecoderMemory),
		zstd.WithDecoderLowmem(true),
	)
	if err != nil {
		return nil, fmt.Errorf("%s: %w: %v", source, ErrInvalidArchive, err)
	}
	defer dec.Close()

	expanded := &boundedReader{
		r:        dec,
		limit:    MaxArchiveExpandedBytes,
		limitErr: fmt.Errorf("%s: %w: expanded tar stream exceeds %d bytes", source, ErrDecompressionBomb, MaxArchiveExpandedBytes),
	}

	tr := tar.NewReader(expanded)
	files := make(map[string][]byte)
	var entries []FileEntry
	var totalBytes int64
	headersSeen := 0

	for {
		hdr, err := tr.Next()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			if compressed.exceeded {
				return nil, compressed.limitErr
			}
			if expanded.exceeded || errors.Is(err, ErrDecompressionBomb) {
				return nil, expanded.limitErr
			}
			if errors.Is(err, zstd.ErrWindowSizeExceeded) || errors.Is(err, zstd.ErrDecoderSizeExceeded) {
				return nil, fmt.Errorf("%s: %w: %v", source, ErrDecompressionBomb, err)
			}
			return nil, fmt.Errorf("%s: %w: %v", source, ErrInvalidArchive, err)
		}

		headersSeen++
		if headersSeen > maxTarHeaders {
			return nil, fmt.Errorf("%s: %w: exceeds %d tar entries", source, ErrTooManyFiles, maxTarHeaders)
		}

		switch hdr.Typeflag {
		case tar.TypeSymlink:
			return nil, fmt.Errorf("%s: %w: symlink %q is not allowed", source, ErrPathEscape, hdr.Name)
		case tar.TypeLink:
			return nil, fmt.Errorf("%s: %w: hardlink %q is not allowed", source, ErrPathEscape, hdr.Name)
		case tar.TypeChar, tar.TypeBlock, tar.TypeFifo:
			return nil, fmt.Errorf("%s: %w: special file %q is not allowed", source, ErrPathEscape, hdr.Name)
		case tar.TypeDir:
			if _, _, perr := normalizeTarPath(hdr.Name, true); perr != nil {
				return nil, fmt.Errorf("%s: %w", source, perr)
			}
			continue
		case tar.TypeReg, tar.TypeRegA:
			clean, _, perr := normalizeTarPath(hdr.Name, false)
			if perr != nil {
				return nil, fmt.Errorf("%s: %w", source, perr)
			}
			if _, dup := files[clean]; dup {
				return nil, fmt.Errorf("%s: %w: duplicate archive entry %q", source, ErrInvalidArchive, clean)
			}
			if len(entries)+1 > MaxBundleFiles {
				return nil, fmt.Errorf("%s: %w: exceeds %d files", source, ErrTooManyFiles, MaxBundleFiles)
			}
			if hdr.Size < 0 {
				return nil, fmt.Errorf("%s: %w: negative file size for %q", source, ErrInvalidArchive, clean)
			}
			remaining := MaxBundleBytes - totalBytes
			if hdr.Size > remaining {
				return nil, fmt.Errorf("%s: %w: %q exceeds %d byte bundle cap", source, ErrDecompressionBomb, clean, MaxBundleBytes)
			}

			data, rerr := io.ReadAll(io.LimitReader(tr, remaining+1))
			if rerr != nil {
				if compressed.exceeded {
					return nil, compressed.limitErr
				}
				if expanded.exceeded || errors.Is(rerr, ErrDecompressionBomb) {
					return nil, expanded.limitErr
				}
				if errors.Is(rerr, zstd.ErrWindowSizeExceeded) || errors.Is(rerr, zstd.ErrDecoderSizeExceeded) {
					return nil, fmt.Errorf("%s: %w: %v", source, ErrDecompressionBomb, rerr)
				}
				return nil, fmt.Errorf("%s: %w: read %q: %v", source, ErrInvalidArchive, clean, rerr)
			}
			if int64(len(data)) > remaining {
				return nil, fmt.Errorf("%s: %w: exceeds %d bytes", source, ErrDecompressionBomb, MaxBundleBytes)
			}
			if int64(len(data)) != hdr.Size {
				return nil, fmt.Errorf("%s: %w: truncated entry %q", source, ErrInvalidArchive, clean)
			}
			totalBytes += int64(len(data))

			sum := sha256.Sum256(data)
			files[clean] = data
			entries = append(entries, FileEntry{
				Path:   clean,
				SHA256: hex.EncodeToString(sum[:]),
				Mode:   canonicalFileMode(os.FileMode(hdr.Mode)),
				Size:   int64(len(data)),
			})
		default:
			return nil, fmt.Errorf("%s: %w: unsupported tar entry type %q for %q", source, ErrPathEscape, hdr.Typeflag, hdr.Name)
		}
	}

	// Drain any remaining bytes up to MaxArchiveExpandedBytes to detect trailing
	// decompression-bomb frames appended after the tar EOF marker.
	if _, derr := io.Copy(io.Discard, expanded); derr != nil {
		if compressed.exceeded {
			return nil, compressed.limitErr
		}
		if expanded.exceeded || errors.Is(derr, ErrDecompressionBomb) {
			return nil, expanded.limitErr
		}
		if errors.Is(derr, zstd.ErrWindowSizeExceeded) || errors.Is(derr, zstd.ErrDecoderSizeExceeded) {
			return nil, fmt.Errorf("%s: %w: %v", source, ErrDecompressionBomb, derr)
		}
		return nil, fmt.Errorf("%s: %w: trailing archive data: %v", source, ErrInvalidArchive, derr)
	}

	return assembleBundle(source, files, entries, totalBytes)
}

func readFromMemory(source string, inputs []InputFile) (*Bundle, error) {
	if len(inputs) > MaxBundleFiles {
		return nil, fmt.Errorf("%s: %w: exceeds %d files", source, ErrTooManyFiles, MaxBundleFiles)
	}

	files := make(map[string][]byte, len(inputs))
	entries := make([]FileEntry, 0, len(inputs))
	var totalBytes int64

	for _, in := range inputs {
		if os.FileMode(in.Mode)&os.ModeSymlink != 0 {
			return nil, fmt.Errorf("%s: %w: symlink %q is not allowed", source, ErrPathEscape, in.Path)
		}
		clean, err := ValidateBundlePath(in.Path)
		if err != nil {
			return nil, fmt.Errorf("%s: %w", source, err)
		}
		if _, dup := files[clean]; dup {
			return nil, fmt.Errorf("%s: %w: duplicate file path %q", source, ports.ErrInvalidInput, clean)
		}
		size := int64(len(in.Content))
		if size > MaxBundleBytes-totalBytes {
			return nil, fmt.Errorf("%s: %w: exceeds %d bytes", source, ErrBundleTooLarge, MaxBundleBytes)
		}
		totalBytes += size

		cp := slices.Clone(in.Content)
		sum := sha256.Sum256(cp)
		mode := modeRegular
		if in.Mode != 0 {
			mode = canonicalFileMode(os.FileMode(in.Mode))
		}
		files[clean] = cp
		entries = append(entries, FileEntry{
			Path:   clean,
			SHA256: hex.EncodeToString(sum[:]),
			Mode:   mode,
			Size:   size,
		})
	}

	return assembleBundle(source, files, entries, totalBytes)
}

var (
	knownPluginJSONFields = map[string]struct{}{
		"$schema": {}, "name": {}, "version": {}, "description": {},
		"author": {}, "license": {}, "keywords": {},
	}
	knownMCPJSONFields = map[string]struct{}{
		"$schema": {}, "mcpServers": {},
	}
	knownHugoJSONFields = map[string]struct{}{
		"hugo": {}, "minHugoVersion": {}, "permissions": {},
		"routines": {}, "botTemplates": {}, "policies": {}, "pageRules": {},
	}
)

func assembleBundle(source string, files map[string][]byte, entries []FileEntry, totalBytes int64) (*Bundle, error) {
	slices.SortFunc(entries, func(a, b FileEntry) int {
		return strings.Compare(a.Path, b.Path)
	})

	manifestRaw, ok := files["plugin.json"]
	if !ok {
		return nil, fmt.Errorf("%s: %w", source, ErrMissingManifest)
	}
	var manifest PluginJSON
	unknownManifest, err := decodeJSONObject(manifestRaw, &manifest, knownPluginJSONFields)
	if err != nil {
		return nil, fmt.Errorf("%s: %w: %v", source, ErrInvalidManifest, err)
	}

	var mcpDoc *MCPJSON
	var unknownMCP []string
	if raw, exists := files["mcp.json"]; exists {
		var parsed MCPJSON
		unknownMCP, err = decodeJSONObject(raw, &parsed, knownMCPJSONFields)
		if err != nil {
			return nil, fmt.Errorf("%s: %w: %v", source, ErrInvalidMCP, err)
		}
		mcpDoc = &parsed
	}

	var hugoDoc *HugoJSON
	var unknownHugo []string
	if raw, exists := files["hugo.json"]; exists {
		var parsed HugoJSON
		unknownHugo, err = decodeJSONObject(raw, &parsed, knownHugoJSONFields)
		if err != nil {
			return nil, fmt.Errorf("%s: %w: %v", source, ErrInvalidHugo, err)
		}
		hugoDoc = &parsed
	}

	return &Bundle{
		Manifest:              manifest,
		MCP:                   mcpDoc,
		Hugo:                  hugoDoc,
		Files:                 files,
		Entries:               entries,
		Digest:                ComputeDigest(entries),
		TotalBytes:            totalBytes,
		Source:                source,
		unknownManifestFields: unknownManifest,
		unknownMCPFields:      unknownMCP,
		unknownHugoFields:     unknownHugo,
	}, nil
}

func decodeJSONObject(raw []byte, dst any, known map[string]struct{}) ([]string, error) {
	trimmed := bytes.TrimSpace(bytes.TrimPrefix(raw, []byte{0xEF, 0xBB, 0xBF}))
	if len(trimmed) == 0 || trimmed[0] != '{' {
		return nil, errors.New("expected JSON object")
	}

	var rawMap map[string]json.RawMessage
	decMap := json.NewDecoder(bytes.NewReader(trimmed))
	if err := decMap.Decode(&rawMap); err != nil {
		return nil, err
	}
	var trailing any
	if err := decMap.Decode(&trailing); err != io.EOF {
		return nil, errors.New("unexpected trailing JSON data")
	}

	var unknown []string
	for k := range rawMap {
		if _, ok := known[k]; !ok {
			unknown = append(unknown, k)
		}
	}
	slices.Sort(unknown)

	dec := json.NewDecoder(bytes.NewReader(trimmed))
	if err := dec.Decode(dst); err != nil {
		return nil, err
	}
	return unknown, nil
}

func emitReadLog(cfg readConfig, b *Bundle, err error) {
	if cfg.logger == nil {
		return
	}
	outcome := "ok"
	pluginName := ""
	pluginVersion := ""
	digest := ""
	fileCount := 0
	if b != nil {
		pluginName = b.Manifest.Name
		pluginVersion = b.Manifest.Version
		digest = b.CanonicalDigest()
		fileCount = len(b.Entries)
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
		slog.String("op", "read"),
		slog.String("plugin_name", pluginName),
		slog.String("plugin_version", pluginVersion),
		slog.String("digest", digest),
		slog.Int("file_count", fileCount),
	)
}
