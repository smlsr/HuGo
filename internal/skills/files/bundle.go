// Package files manages multi-file skill bundles (`SKILL.md`, `manifest.json`,
// `replay.yaml`, `scripts/`, `references/`, `assets/`), content-addressed blob
// sync, strict path/symlink/size validation, atomic revision bumping, per-bot
// skill grants, and verified workspace materialization on host and companion
// computers (CAP-SKILL-FILES / CR-003 / D-041).
package files

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"
	"unicode"

	"github.com/hugo-ai/hugo/internal/buildinfo"
	"github.com/hugo-ai/hugo/internal/skills/loader"
	"github.com/hugo-ai/hugo/internal/store/bots"
	mcpskills "github.com/hugo-ai/hugo/internal/store/mcp-skills"
	"github.com/hugo-ai/hugo/pkg/ports"
)

const (
	// LogEvent is the canonical structured log event name for CAP-SKILL-FILES.
	LogEvent = "cap.cap_skill_files"

	serviceName = "skill-files"

	// MaxBundleBytes is the maximum aggregate byte size across all files in a
	// multi-file skill bundle (10 MiB, per docs/spec/EXTENSIONS.md and D-041).
	MaxBundleBytes int64 = ports.MaxSkillBundleBytes

	// MaxBundleFiles is the maximum number of files permitted in a single
	// multi-file skill bundle (50, per docs/spec/EXTENSIONS.md and D-041).
	MaxBundleFiles = ports.MaxSkillBundleFiles

	// GrantKindSkill is the bot_grants.kind value used to attach an
	// account-scoped skill to a bot without altering unrelated grants.
	GrantKindSkill = "skill"

	// DefaultBoxSkillsDir is the default skills workspace root inside
	// ports.BoxHomeDir on a companion computer.
	DefaultBoxSkillsDir = ".hugo/skills"

	modeRegular    os.FileMode = 0o644
	modeExecutable os.FileMode = 0o755
	ulidMaxLen                 = 26
	maxIdemEntries             = 4096
)

var (
	// ErrPathEscape indicates a path traversal, absolute path, symlink,
	// non-regular file, or path outside the allowed skill bundle layout.
	// Wraps ports.ErrPathEscape.
	ErrPathEscape = fmt.Errorf("%w: skill file path escapes allowed bundle layout", ports.ErrPathEscape)

	// ErrTooManyFiles indicates a skill bundle exceeds MaxBundleFiles (50).
	// Wraps ports.ErrInvalidInput.
	ErrTooManyFiles = fmt.Errorf("%w: skill bundle exceeds max file count (%d)", ports.ErrInvalidInput, MaxBundleFiles)

	// ErrBundleTooLarge indicates a skill bundle exceeds MaxBundleBytes (10 MiB).
	// Wraps ports.ErrInvalidInput.
	ErrBundleTooLarge = fmt.Errorf("%w: skill bundle exceeds max size (%d bytes)", ports.ErrInvalidInput, MaxBundleBytes)

	// ErrDigestMismatch indicates a blob's bytes did not match its expected SHA-256
	// digest or recorded byte length. Wraps ports.ErrDigestMismatch (which wraps
	// ports.ErrInvalidInput).
	ErrDigestMismatch = fmt.Errorf("%w: skill file digest mismatch", ports.ErrDigestMismatch)
)

type runIDContextKey struct{}

// WithRunID attaches an optional run ID to ctx for cap.cap_skill_files structured logs.
func WithRunID(ctx context.Context, runID string) context.Context {
	if ctx == nil {
		ctx = context.Background()
	}
	return context.WithValue(ctx, runIDContextKey{}, strings.TrimSpace(runID))
}

// RunIDFromContext returns the optional run ID stored on ctx, or "".
func RunIDFromContext(ctx context.Context) string {
	if ctx == nil {
		return ""
	}
	v, _ := ctx.Value(runIDContextKey{}).(string)
	return v
}

// Config configures a multi-file skill bundle Manager.
type Config struct {
	// Skills stores versioned skill headers (`skills` table). Required.
	Skills ports.VersionedRepo[mcpskills.Skill]

	// Revisions optionally records immutable `skill_revisions` entries on every
	// atomic revision bump.
	Revisions ports.Repo[mcpskills.SkillRevision]

	// SkillFiles persists per-revision bundle file metadata (`skill_files`). Required.
	SkillFiles ports.SkillFileRepo

	// Blobs stores content-addressed file bytes keyed by account and SHA-256. Required.
	Blobs ports.Blobs

	// Grants stores per-bot capability grants (`bot_grants`). Required for
	// AttachBotSkill, DetachBotSkill, ListAttachedSkills, and MaterializeBot.
	Grants ports.Repo[bots.BotGrant]

	// Bots optionally validates tenant ownership of target bots on attach,
	// detach, and workspace materialization.
	Bots ports.BotRepo[bots.Bot]

	// ScriptApprovals optionally revokes prior digest-pinned script approvals
	// when a file under scripts/ is modified (new SHA-256) or deleted.
	ScriptApprovals ports.SkillScriptApprovalRepo

	// Tx optionally wraps multi-table state updates in an atomic transaction.
	Tx ports.Tx

	// Clock supplies UTC timestamps (defaults to ports.RealClock{}).
	Clock ports.Clock

	// Logger receives structured cap.cap_skill_files events when non-nil.
	Logger *slog.Logger

	// NewID generates ULIDs for new bot_grants rows (defaults to mcpskills.NewULID).
	NewID func() string
}

type idempotencyKey struct {
	accountID string
	skillID   string
	op        string
	key       string
}

type idempotencyRecord struct {
	reqHash string
	result  MutationResult
}

// Manager coordinates multi-file skill bundle validation, content-addressed blob
// sync, atomic revision bumping, per-bot skill grants, and verified workspace
// materialization.
type Manager struct {
	skills    ports.VersionedRepo[mcpskills.Skill]
	revisions ports.Repo[mcpskills.SkillRevision]
	files     ports.SkillFileRepo
	blobs     ports.Blobs
	grants    ports.Repo[bots.BotGrant]
	bots      ports.BotRepo[bots.Bot]
	approvals ports.SkillScriptApprovalRepo
	tx        ports.Tx
	clock     ports.Clock
	logger    *slog.Logger
	newID     func() string

	idemMu    sync.Mutex
	idemOrder []idempotencyKey
	idemCache map[idempotencyKey]idempotencyRecord
}

// NewManager constructs a validated skill bundle Manager.
func NewManager(cfg Config) (*Manager, error) {
	if cfg.Skills == nil {
		return nil, fmt.Errorf("%w: Skills repository is required", ports.ErrInvalidInput)
	}
	if cfg.SkillFiles == nil {
		return nil, fmt.Errorf("%w: SkillFiles repository is required", ports.ErrInvalidInput)
	}
	if cfg.Blobs == nil {
		return nil, fmt.Errorf("%w: Blobs store is required", ports.ErrInvalidInput)
	}
	clk := cfg.Clock
	if clk == nil {
		clk = ports.RealClock{}
	}
	idGen := cfg.NewID
	if idGen == nil {
		idGen = mcpskills.NewULID
	}
	return &Manager{
		skills:    cfg.Skills,
		revisions: cfg.Revisions,
		files:     cfg.SkillFiles,
		blobs:     cfg.Blobs,
		grants:    cfg.Grants,
		bots:      cfg.Bots,
		approvals: cfg.ScriptApprovals,
		tx:        cfg.Tx,
		clock:     clk,
		logger:    cfg.Logger,
		newID:     idGen,
		idemCache: make(map[idempotencyKey]idempotencyRecord),
	}, nil
}

// PutFileInput describes one file to upload or replace in a skill bundle.
type PutFileInput struct {
	Path           string
	Content        []byte
	ContentType    string
	Executable     bool
	Mode           os.FileMode
	Author         string
	IdempotencyKey string
}

// DeleteFileInput carries optional metadata for DeleteFile mutations.
type DeleteFileInput struct {
	Author         string
	IdempotencyKey string
}

// FileContent pairs a skill file's persisted metadata with its verified bytes.
type FileContent struct {
	Meta    ports.SkillFile
	Content []byte
}

// MutationResult reports the atomic post-commit state of a skill bundle
// mutation (PutFile, PutFiles, PutFromDir, DeleteFile).
type MutationResult struct {
	SkillID    string
	Revision   int
	Digest     string
	FileCount  int
	TotalBytes int64
	Files      []ports.SkillFile
}

// ValidatePath validates that raw is a clean, canonical, relative POSIX path
// within the CR-003 / D-041 allowlist (`SKILL.md`, `manifest.json`,
// `replay.yaml`, `scripts/...`, `references/...`, `assets/...`).
//
// Empty paths return ports.ErrInvalidInput; traversal (`..`), absolute paths,
// drive prefixes, backslashes, NUL/control characters, and paths outside the
// allowlist return ErrPathEscape (wrapping ports.ErrPathEscape).
func ValidatePath(raw string) (string, error) {
	if raw == "" {
		return "", fmt.Errorf("%w: empty skill file path", ports.ErrInvalidInput)
	}
	for _, r := range raw {
		if r == 0 || unicode.IsControl(r) {
			return "", fmt.Errorf("%w: path contains control or NUL character", ErrPathEscape)
		}
	}
	if strings.ContainsRune(raw, '\\') {
		return "", fmt.Errorf("%w: backslashes are not allowed in %q", ErrPathEscape, raw)
	}
	if strings.HasPrefix(raw, "/") || filepath.IsAbs(raw) || filepath.VolumeName(raw) != "" {
		return "", fmt.Errorf("%w: absolute path %q is not allowed", ErrPathEscape, raw)
	}
	if len(raw) >= 2 && raw[1] == ':' && ((raw[0] >= 'a' && raw[0] <= 'z') || (raw[0] >= 'A' && raw[0] <= 'Z')) {
		return "", fmt.Errorf("%w: drive-prefixed path %q is not allowed", ErrPathEscape, raw)
	}
	if strings.HasSuffix(raw, "/") {
		return "", fmt.Errorf("%w: trailing slash in %q", ErrPathEscape, raw)
	}
	parts := strings.Split(raw, "/")
	for _, seg := range parts {
		if seg == "" || seg == "." || seg == ".." {
			return "", fmt.Errorf("%w: illegal path segment in %q", ErrPathEscape, raw)
		}
	}
	cleaned := path.Clean(raw)
	if cleaned != raw {
		return "", fmt.Errorf("%w: non-canonical path %q", ErrPathEscape, raw)
	}
	if err := ports.ValidateSkillFilePath(cleaned); err != nil {
		return "", fmt.Errorf("%w: %q is outside allowed skill layout", ErrPathEscape, raw)
	}
	return cleaned, nil
}

// ValidateFileMode rejects symlinks and any non-regular file mode bits with
// ErrPathEscape (wrapping ports.ErrPathEscape). Zero mode is treated as a
// regular file.
func ValidateFileMode(mode os.FileMode) error {
	if mode == 0 {
		return nil
	}
	if mode&os.ModeSymlink != 0 {
		return fmt.Errorf("%w: symlinks are not allowed in skill bundles", ErrPathEscape)
	}
	if mode&os.ModeType != 0 {
		return fmt.Errorf("%w: non-regular file mode %v is not allowed in skill bundles", ErrPathEscape, mode&os.ModeType)
	}
	return nil
}

// ValidateSkillDirName validates that name is a safe single directory segment
// for `<skillsRoot>/<name>/` workspace materialization.
func ValidateSkillDirName(name string) (string, error) {
	trimmed := strings.TrimSpace(name)
	if trimmed == "" {
		return "", fmt.Errorf("%w: skill directory name is required", ports.ErrInvalidInput)
	}
	if trimmed == "." || trimmed == ".." || strings.HasPrefix(trimmed, ".") {
		return "", fmt.Errorf("%w: unsafe skill directory name %q", ErrPathEscape, name)
	}
	for _, r := range trimmed {
		if r == 0 || r == '/' || r == '\\' || unicode.IsControl(r) {
			return "", fmt.Errorf("%w: unsafe skill directory name %q", ErrPathEscape, name)
		}
	}
	if len(trimmed) >= 2 && trimmed[1] == ':' && ((trimmed[0] >= 'a' && trimmed[0] <= 'z') || (trimmed[0] >= 'A' && trimmed[0] <= 'Z')) {
		return "", fmt.Errorf("%w: drive-prefixed skill directory name %q", ErrPathEscape, name)
	}
	return trimmed, nil
}

// ComputeDigest returns the canonical folder digest ("sha256:<64hex>") over
// sorted `(path, sha256, mode)` entries matching internal/skills/loader and
// ports.ComputeSkillBundleDigest (D-041).
func ComputeDigest(files []ports.SkillFile) string {
	normalized := make([]ports.SkillFile, len(files))
	for i, f := range files {
		f.SHA256 = strings.ToLower(strings.TrimSpace(f.SHA256))
		normalized[i] = f
	}
	return "sha256:" + ports.ComputeSkillBundleDigest(normalized)
}

// PutFile validates and uploads a single file into skillID's bundle, syncs its
// content-addressed blob, snapshots all bundle files into `revision + 1`, and
// atomically bumps `skills.revision` and `skills.digest`.
//
// Validation (path, symlink/mode, size, 50-file/10 MiB caps, tenant ownership)
// runs completely before any blob or database write so rejected inputs cause
// zero partial writes.
func (m *Manager) PutFile(ctx context.Context, skillID string, input PutFileInput) (MutationResult, error) {
	return m.PutFiles(ctx, skillID, []PutFileInput{input}, input.Author, input.IdempotencyKey)
}

type preparedFile struct {
	path        string
	content     []byte
	contentType string
	executable  bool
	sha256      string
	size        int64
}

// PutFiles atomically adds or updates one or more files in skillID's bundle in
// a single revision bump. All inputs are validated against path, symlink,
// duplicate, file-count, and total-byte caps BEFORE any blob or database write.
func (m *Manager) PutFiles(
	ctx context.Context,
	skillID string,
	inputs []PutFileInput,
	author string,
	idemKey string,
) (MutationResult, error) {
	if err := checkCtx(ctx); err != nil {
		return MutationResult{}, err
	}
	acct, err := ports.RequireAccount(ctx)
	if err != nil {
		return MutationResult{}, err
	}
	if err := validateID("skill_id", skillID); err != nil {
		return MutationResult{}, err
	}
	if len(inputs) == 0 {
		return MutationResult{}, fmt.Errorf("%w: at least one file is required", ports.ErrInvalidInput)
	}
	if len(inputs) > MaxBundleFiles {
		m.logEvent(ctx, acct, "", skillID, "too_many_files", "put_files")
		return MutationResult{}, ErrTooManyFiles
	}

	// Phase 1: Validate every input strictly before touching Blobs or DB.
	prepared := make([]preparedFile, 0, len(inputs))
	seen := make(map[string]struct{}, len(inputs))
	var batchBytes int64
	for _, in := range inputs {
		if err := ValidateFileMode(in.Mode); err != nil {
			m.logEvent(ctx, acct, "", skillID, "path_escape", "put_files")
			return MutationResult{}, err
		}
		cleanPath, err := ValidatePath(in.Path)
		if err != nil {
			m.logEvent(ctx, acct, "", skillID, outcomeForErr(err), "put_files")
			return MutationResult{}, err
		}
		if _, dup := seen[cleanPath]; dup {
			m.logEvent(ctx, acct, "", skillID, "invalid_input", "put_files")
			return MutationResult{}, fmt.Errorf("%w: duplicate file path %q", ports.ErrInvalidInput, cleanPath)
		}
		seen[cleanPath] = struct{}{}

		size := int64(len(in.Content))
		if size > MaxBundleBytes || size > MaxBundleBytes-batchBytes {
			m.logEvent(ctx, acct, "", skillID, "bundle_too_large", "put_files")
			return MutationResult{}, ErrBundleTooLarge
		}
		batchBytes += size

		executable := in.Executable || (in.Mode&0o111 != 0)
		ct := strings.TrimSpace(in.ContentType)
		if ct == "" {
			ct = detectContentType(cleanPath, in.Content)
		}
		prepared = append(prepared, preparedFile{
			path:        cleanPath,
			content:     in.Content,
			contentType: ct,
			executable:  executable,
			sha256:      sha256Hex(in.Content),
			size:        size,
		})
	}
	slices.SortFunc(prepared, func(a, b preparedFile) int {
		return strings.Compare(a.path, b.path)
	})

	idemKey = strings.TrimSpace(idemKey)
	reqHash := ""
	if idemKey != "" {
		reqHash = hashPutRequest(prepared, author)
		if cached, hit, conflict := m.lookupIdempotency(acct, skillID, "put", idemKey, reqHash); conflict {
			m.logEvent(ctx, acct, "", skillID, "conflict", "put_files")
			return MutationResult{}, fmt.Errorf("%w: idempotency key reused with different payload", ports.ErrConflict)
		} else if hit {
			return cloneMutationResult(cached), nil
		}
	}

	// Phase 2: Pre-check tenant ownership and projected bundle limits BEFORE
	// writing any content-addressed blobs so invalid requests cause zero writes.
	skill, err := m.skills.Get(ctx, skillID)
	if err != nil {
		m.logEvent(ctx, acct, "", skillID, outcomeForErr(err), "put_files")
		return MutationResult{}, err
	}
	var currentFiles []ports.SkillFile
	if skill.Revision >= 1 {
		currentFiles, err = m.files.ListFiles(ctx, skillID, skill.Revision)
		if err != nil {
			m.logEvent(ctx, acct, derefString(skill.BotID), skillID, outcomeForErr(err), "put_files")
			return MutationResult{}, err
		}
	}
	if _, _, err := projectBundleAfterPut(currentFiles, prepared); err != nil {
		m.logEvent(ctx, acct, derefString(skill.BotID), skillID, outcomeForErr(err), "put_files")
		return MutationResult{}, err
	}

	// Phase 3: Upload content-addressed blobs and verify returned digest + size.
	blobSHAs := make(map[string]string, len(prepared))
	for _, pf := range prepared {
		info, err := m.blobs.Put(ctx, bytes.NewReader(pf.content), pf.contentType)
		if err != nil {
			m.logEvent(ctx, acct, derefString(skill.BotID), skillID, outcomeForErr(err), "put_files")
			return MutationResult{}, fmt.Errorf("skill files: put blob for %s: %w", pf.path, err)
		}
		gotSHA := strings.ToLower(strings.TrimSpace(info.SHA256))
		if gotSHA != pf.sha256 || info.Size != pf.size {
			m.logEvent(ctx, acct, derefString(skill.BotID), skillID, "digest_mismatch", "put_files")
			return MutationResult{}, fmt.Errorf("%w: blob store mismatch for %s", ErrDigestMismatch, pf.path)
		}
		blobSHAs[pf.path] = gotSHA
	}

	// Phase 4: Atomically bump skills.revision, write next-revision skill_files
	// snapshot, append skill_revisions, and revoke invalidated script approvals.
	var result MutationResult
	err = m.inTx(ctx, func(txCtx context.Context) error {
		cur, err := m.skills.Get(txCtx, skillID)
		if err != nil {
			return err
		}
		if cur.Revision != skill.Revision {
			return ports.ErrConflict
		}
		var existing []ports.SkillFile
		if cur.Revision >= 1 {
			existing, err = m.files.ListFiles(txCtx, skillID, cur.Revision)
			if err != nil {
				return err
			}
		}

		existingByPath := make(map[string]ports.SkillFile, len(existing))
		for _, ef := range existing {
			existingByPath[ef.Path] = ef
		}

		nextCount, nextTotal, err := projectBundleAfterPut(existing, prepared)
		if err != nil {
			return err
		}

		now := m.clock.Now().UTC()
		nextRev := cur.Revision + 1

		nextByPath := make(map[string]ports.SkillFile, nextCount)
		for _, ef := range existing {
			cp := ef
			cp.AccountID = acct
			cp.SkillID = skillID
			cp.Revision = nextRev
			nextByPath[cp.Path] = cp
		}

		changedScripts := make(map[string]string)
		for _, pf := range prepared {
			nf := ports.SkillFile{
				SkillID:     skillID,
				Revision:    nextRev,
				Path:        pf.path,
				AccountID:   acct,
				BlobSHA:     blobSHAs[pf.path],
				Size:        pf.size,
				ContentType: pf.contentType,
				Executable:  pf.executable,
				SHA256:      pf.sha256,
				CreatedAt:   now,
			}
			if strings.HasPrefix(pf.path, "scripts/") {
				if prev, existed := existingByPath[pf.path]; existed && strings.ToLower(prev.SHA256) != pf.sha256 {
					changedScripts[pf.path] = pf.sha256
				}
			}
			nextByPath[pf.path] = nf
		}

		nextFiles := make([]ports.SkillFile, 0, len(nextByPath))
		for _, f := range nextByPath {
			nextFiles = append(nextFiles, f)
		}
		slices.SortFunc(nextFiles, func(a, b ports.SkillFile) int {
			return strings.Compare(a.Path, b.Path)
		})

		digest := ComputeDigest(nextFiles)
		updated := cur
		updated.Revision = nextRev
		updated.Digest = digest
		if skillMD, ok := nextByPath["SKILL.md"]; ok {
			updated.ContentRef = "blob:" + skillMD.BlobSHA
		} else if strings.TrimSpace(updated.ContentRef) == "" {
			updated.ContentRef = "bundle:" + digest
		}

		if err := m.skills.PutIfVersion(txCtx, updated, int64(cur.Revision)); err != nil {
			return err
		}
		for _, f := range nextFiles {
			if err := m.files.PutFile(txCtx, f); err != nil {
				return err
			}
		}
		if m.revisions != nil {
			revAuthor := strings.TrimSpace(author)
			if revAuthor == "" {
				revAuthor = "system"
			}
			if err := m.revisions.Put(txCtx, mcpskills.SkillRevision{
				SkillID:    skillID,
				Revision:   nextRev,
				AccountID:  acct,
				Digest:     digest,
				ContentRef: updated.ContentRef,
				Author:     revAuthor,
				CreatedAt:  now,
			}); err != nil {
				return err
			}
		}
		if err := m.revokeChangedScriptApprovals(txCtx, skillID, changedScripts, now); err != nil {
			return err
		}

		result = MutationResult{
			SkillID:    skillID,
			Revision:   nextRev,
			Digest:     digest,
			FileCount:  len(nextFiles),
			TotalBytes: nextTotal,
			Files:      nextFiles,
		}
		return nil
	})
	if err != nil {
		m.logEvent(ctx, acct, derefString(skill.BotID), skillID, outcomeForErr(err), "put_files")
		return MutationResult{}, err
	}
	if idemKey != "" {
		m.storeIdempotency(acct, skillID, "put", idemKey, reqHash, result)
	}
	m.logEvent(ctx, acct, derefString(skill.BotID), skillID, "ok", "put_files")
	return cloneMutationResult(result), nil
}

// PutFromDir reads a local skill folder confined via os.OpenRoot (rejecting any
// symlinks, non-regular files, path escapes, or size/count violations) and
// atomically uploads every file into skillID's bundle.
func (m *Manager) PutFromDir(ctx context.Context, skillID, dir, author string) (MutationResult, error) {
	if err := checkCtx(ctx); err != nil {
		return MutationResult{}, err
	}
	acct, err := ports.RequireAccount(ctx)
	if err != nil {
		return MutationResult{}, err
	}
	if err := validateID("skill_id", skillID); err != nil {
		return MutationResult{}, err
	}
	trimmed := strings.TrimSpace(dir)
	if trimmed == "" {
		return MutationResult{}, fmt.Errorf("%w: skill source directory is required", ports.ErrInvalidInput)
	}
	cleanDir := filepath.Clean(trimmed)
	dirInfo, err := os.Lstat(cleanDir)
	if err != nil {
		return MutationResult{}, err
	}
	if dirInfo.Mode()&os.ModeSymlink != 0 {
		m.logEvent(ctx, acct, "", skillID, "path_escape", "put_from_dir")
		return MutationResult{}, fmt.Errorf("%w: skill source directory %q is a symlink", ErrPathEscape, cleanDir)
	}
	if !dirInfo.IsDir() {
		return MutationResult{}, fmt.Errorf("%w: skill source path is not a directory", ports.ErrInvalidInput)
	}

	root, err := os.OpenRoot(cleanDir)
	if err != nil {
		return MutationResult{}, err
	}
	defer root.Close()

	var inputs []PutFileInput
	var totalBytes int64

	var walk func(relDir string) error
	walk = func(relDir string) error {
		openTarget := "."
		if relDir != "" {
			openTarget = relDir
		}
		df, err := root.Open(openTarget)
		if err != nil {
			return mapRootErr(err)
		}
		entries, rerr := df.ReadDir(-1)
		_ = df.Close()
		if rerr != nil {
			return mapRootErr(rerr)
		}
		slices.SortFunc(entries, func(a, b os.DirEntry) int {
			return strings.Compare(a.Name(), b.Name())
		})

		for _, entry := range entries {
			name := entry.Name()
			if name == "" || name == "." || name == ".." || strings.ContainsAny(name, "/\\\x00") {
				return fmt.Errorf("%w: invalid entry name %q", ErrPathEscape, name)
			}
			relPath := name
			if relDir != "" {
				relPath = relDir + "/" + name
			}
			info, lerr := root.Lstat(filepath.FromSlash(relPath))
			if lerr != nil {
				return mapRootErr(lerr)
			}
			if info.Mode()&os.ModeSymlink != 0 {
				return fmt.Errorf("%w: symlink %q is not allowed", ErrPathEscape, relPath)
			}
			if info.IsDir() {
				if relDir == "" && !isAllowedTopDir(name) {
					return fmt.Errorf("%w: disallowed directory %q", ErrPathEscape, relPath)
				}
				if err := walk(relPath); err != nil {
					return err
				}
				continue
			}
			if !info.Mode().IsRegular() {
				return fmt.Errorf("%w: non-regular file %q is not allowed", ErrPathEscape, relPath)
			}
			cleanRel, verr := ValidatePath(relPath)
			if verr != nil {
				return verr
			}
			if len(inputs)+1 > MaxBundleFiles {
				return ErrTooManyFiles
			}
			remaining := MaxBundleBytes - totalBytes
			if info.Size() > remaining {
				return ErrBundleTooLarge
			}

			f, ferr := root.Open(filepath.FromSlash(cleanRel))
			if ferr != nil {
				return mapRootErr(ferr)
			}
			data, rerr := io.ReadAll(io.LimitReader(f, remaining+1))
			_ = f.Close()
			if rerr != nil {
				return rerr
			}
			if int64(len(data)) > remaining {
				return ErrBundleTooLarge
			}
			totalBytes += int64(len(data))

			inputs = append(inputs, PutFileInput{
				Path:       cleanRel,
				Content:    data,
				Executable: info.Mode()&0o111 != 0,
				Author:     author,
			})
		}
		return nil
	}

	if err := walk(""); err != nil {
		m.logEvent(ctx, acct, "", skillID, outcomeForErr(err), "put_from_dir")
		return MutationResult{}, err
	}
	if len(inputs) == 0 {
		return MutationResult{}, fmt.Errorf("%w: skill source directory has no files", ports.ErrInvalidInput)
	}
	return m.PutFiles(ctx, skillID, inputs, author, "")
}

// ListFiles returns all files belonging to (skillID, revision) sorted by Path
// within the caller's tenant. When revision is 0, the skill's current revision
// is resolved automatically.
func (m *Manager) ListFiles(ctx context.Context, skillID string, revision int) ([]ports.SkillFile, error) {
	if err := checkCtx(ctx); err != nil {
		return nil, err
	}
	acct, err := ports.RequireAccount(ctx)
	if err != nil {
		return nil, err
	}
	if err := validateID("skill_id", skillID); err != nil {
		return nil, err
	}
	if revision < 0 {
		return nil, fmt.Errorf("%w: revision must be >= 0", ports.ErrInvalidInput)
	}

	skill, err := m.skills.Get(ctx, skillID)
	if err != nil {
		m.logEvent(ctx, acct, "", skillID, outcomeForErr(err), "list_files")
		return nil, err
	}
	if revision == 0 {
		revision = skill.Revision
	}
	if revision < 1 {
		return nil, nil
	}
	files, err := m.files.ListFiles(ctx, skillID, revision)
	if err != nil {
		m.logEvent(ctx, acct, derefString(skill.BotID), skillID, outcomeForErr(err), "list_files")
		return nil, err
	}
	slices.SortFunc(files, func(a, b ports.SkillFile) int {
		return strings.Compare(a.Path, b.Path)
	})
	return files, nil
}

// GetFile fetches a single file's metadata and SHA-256-verified blob bytes from
// (skillID, revision) within the caller's tenant. When revision is 0, the
// skill's current revision is used.
func (m *Manager) GetFile(ctx context.Context, skillID string, revision int, relPath string) (FileContent, error) {
	if err := checkCtx(ctx); err != nil {
		return FileContent{}, err
	}
	acct, err := ports.RequireAccount(ctx)
	if err != nil {
		return FileContent{}, err
	}
	if err := validateID("skill_id", skillID); err != nil {
		return FileContent{}, err
	}
	if revision < 0 {
		return FileContent{}, fmt.Errorf("%w: revision must be >= 0", ports.ErrInvalidInput)
	}
	cleanPath, err := ValidatePath(relPath)
	if err != nil {
		m.logEvent(ctx, acct, "", skillID, outcomeForErr(err), "get_file")
		return FileContent{}, err
	}

	skill, err := m.skills.Get(ctx, skillID)
	if err != nil {
		m.logEvent(ctx, acct, "", skillID, outcomeForErr(err), "get_file")
		return FileContent{}, err
	}
	if revision == 0 {
		revision = skill.Revision
	}
	if revision < 1 {
		return FileContent{}, ports.ErrNotFound
	}
	meta, err := m.files.GetFile(ctx, skillID, revision, cleanPath)
	if err != nil {
		m.logEvent(ctx, acct, derefString(skill.BotID), skillID, outcomeForErr(err), "get_file")
		return FileContent{}, err
	}
	data, err := m.readVerifiedBlob(ctx, meta, MaxBundleBytes)
	if err != nil {
		m.logEvent(ctx, acct, derefString(skill.BotID), skillID, outcomeForErr(err), "get_file")
		return FileContent{}, err
	}
	return FileContent{Meta: meta, Content: data}, nil
}

// DeleteFile atomically removes relPath from skillID's bundle by creating
// `revision + 1` with all remaining files, updating `skills.revision` and
// `skills.digest`, and revoking any active script approvals for relPath.
func (m *Manager) DeleteFile(ctx context.Context, skillID, relPath string, opts ...DeleteFileInput) (MutationResult, error) {
	if err := checkCtx(ctx); err != nil {
		return MutationResult{}, err
	}
	acct, err := ports.RequireAccount(ctx)
	if err != nil {
		return MutationResult{}, err
	}
	if err := validateID("skill_id", skillID); err != nil {
		return MutationResult{}, err
	}
	cleanPath, err := ValidatePath(relPath)
	if err != nil {
		m.logEvent(ctx, acct, "", skillID, outcomeForErr(err), "delete_file")
		return MutationResult{}, err
	}

	var opt DeleteFileInput
	if len(opts) > 0 {
		opt = opts[0]
	}
	idemKey := strings.TrimSpace(opt.IdempotencyKey)
	reqHash := ""
	if idemKey != "" {
		reqHash = hashDeleteRequest(cleanPath, opt.Author)
		if cached, hit, conflict := m.lookupIdempotency(acct, skillID, "delete", idemKey, reqHash); conflict {
			m.logEvent(ctx, acct, "", skillID, "conflict", "delete_file")
			return MutationResult{}, fmt.Errorf("%w: idempotency key reused with different payload", ports.ErrConflict)
		} else if hit {
			return cloneMutationResult(cached), nil
		}
	}

	var botID string
	var result MutationResult
	err = m.inTx(ctx, func(txCtx context.Context) error {
		cur, err := m.skills.Get(txCtx, skillID)
		if err != nil {
			return err
		}
		botID = derefString(cur.BotID)
		if cur.Revision < 1 {
			return ports.ErrNotFound
		}
		existing, err := m.files.ListFiles(txCtx, skillID, cur.Revision)
		if err != nil {
			return err
		}

		found := false
		now := m.clock.Now().UTC()
		nextRev := cur.Revision + 1
		nextFiles := make([]ports.SkillFile, 0, len(existing))
		var totalBytes int64
		var skillMDBlob string
		for _, ef := range existing {
			if ef.Path == cleanPath {
				found = true
				continue
			}
			cp := ef
			cp.AccountID = acct
			cp.SkillID = skillID
			cp.Revision = nextRev
			nextFiles = append(nextFiles, cp)
			totalBytes += cp.Size
			if cp.Path == "SKILL.md" {
				skillMDBlob = cp.BlobSHA
			}
		}
		if !found {
			return ports.ErrNotFound
		}
		slices.SortFunc(nextFiles, func(a, b ports.SkillFile) int {
			return strings.Compare(a.Path, b.Path)
		})

		digest := ComputeDigest(nextFiles)
		updated := cur
		updated.Revision = nextRev
		updated.Digest = digest
		if skillMDBlob != "" {
			updated.ContentRef = "blob:" + skillMDBlob
		} else if strings.TrimSpace(updated.ContentRef) == "" {
			updated.ContentRef = "bundle:" + digest
		}

		if err := m.skills.PutIfVersion(txCtx, updated, int64(cur.Revision)); err != nil {
			return err
		}
		for _, f := range nextFiles {
			if err := m.files.PutFile(txCtx, f); err != nil {
				return err
			}
		}
		if m.revisions != nil {
			revAuthor := strings.TrimSpace(opt.Author)
			if revAuthor == "" {
				revAuthor = "system"
			}
			if err := m.revisions.Put(txCtx, mcpskills.SkillRevision{
				SkillID:    skillID,
				Revision:   nextRev,
				AccountID:  acct,
				Digest:     digest,
				ContentRef: updated.ContentRef,
				Author:     revAuthor,
				CreatedAt:  now,
			}); err != nil {
				return err
			}
		}
		if strings.HasPrefix(cleanPath, "scripts/") {
			if err := m.revokeChangedScriptApprovals(txCtx, skillID, map[string]string{cleanPath: ""}, now); err != nil {
				return err
			}
		}

		result = MutationResult{
			SkillID:    skillID,
			Revision:   nextRev,
			Digest:     digest,
			FileCount:  len(nextFiles),
			TotalBytes: totalBytes,
			Files:      nextFiles,
		}
		return nil
	})
	if err != nil {
		m.logEvent(ctx, acct, botID, skillID, outcomeForErr(err), "delete_file")
		return MutationResult{}, err
	}
	if idemKey != "" {
		m.storeIdempotency(acct, skillID, "delete", idemKey, reqHash, result)
	}
	m.logEvent(ctx, acct, botID, skillID, "ok", "delete_file")
	return cloneMutationResult(result), nil
}

// ValidateBundle loads and SHA-256 verifies all files of (skillID, revision)
// and validates the complete bundle using internal/skills/loader.LoadFiles.
func (m *Manager) ValidateBundle(ctx context.Context, skillID string, revision int) (*loader.Skill, error) {
	if err := checkCtx(ctx); err != nil {
		return nil, err
	}
	if _, err := ports.RequireAccount(ctx); err != nil {
		return nil, err
	}
	if err := validateID("skill_id", skillID); err != nil {
		return nil, err
	}
	if revision < 0 {
		return nil, fmt.Errorf("%w: revision must be >= 0", ports.ErrInvalidInput)
	}

	skill, err := m.skills.Get(ctx, skillID)
	if err != nil {
		return nil, err
	}
	if revision == 0 {
		revision = skill.Revision
	}
	verified, err := m.loadAndVerifyRevision(ctx, skill, revision)
	if err != nil {
		return nil, err
	}

	inputs := make([]loader.InputFile, len(verified.files))
	for i, vf := range verified.files {
		mode := uint32(modeRegular)
		if vf.meta.Executable {
			mode = uint32(modeExecutable)
		}
		inputs[i] = loader.InputFile{
			Path:    vf.meta.Path,
			Content: vf.data,
			Mode:    mode,
		}
	}

	opts := []loader.LoadOption{
		loader.WithContext(ctx),
		loader.WithRevision(revision),
	}
	if src := loader.Source(skill.Source); src.Valid() {
		opts = append(opts, loader.WithSource(src))
	}
	if skill.BotID == nil || *skill.BotID == "" {
		opts = append(opts, loader.WithScope(loader.ScopeAccount))
	} else {
		opts = append(opts, loader.WithScope(loader.ScopeBot))
	}
	return loader.LoadFiles(skill.Name, inputs, opts...)
}

// --- Internal helpers ---

func (m *Manager) inTx(ctx context.Context, fn func(context.Context) error) error {
	if m.tx == nil {
		return fn(ctx)
	}
	return m.tx.InTx(ctx, fn)
}

func (m *Manager) readVerifiedBlob(ctx context.Context, meta ports.SkillFile, maxBytes int64) ([]byte, error) {
	if meta.Size < 0 || meta.Size > maxBytes {
		return nil, ErrBundleTooLarge
	}
	wantSHA := strings.ToLower(strings.TrimSpace(meta.SHA256))
	wantBlob := strings.ToLower(strings.TrimSpace(meta.BlobSHA))
	if !ports.IsValidSHA256(wantSHA) || !ports.IsValidSHA256(wantBlob) {
		return nil, fmt.Errorf("%w: invalid recorded sha256 for %s", ErrDigestMismatch, meta.Path)
	}
	if wantSHA != wantBlob {
		return nil, fmt.Errorf("%w: blob_sha and sha256 disagree for %s", ErrDigestMismatch, meta.Path)
	}

	rc, _, err := m.blobs.Get(ctx, wantBlob)
	if err != nil {
		return nil, fmt.Errorf("skill files: fetch blob for %s: %w", meta.Path, err)
	}
	data, readErr := io.ReadAll(io.LimitReader(rc, maxBytes+1))
	closeErr := rc.Close()
	if readErr != nil {
		return nil, fmt.Errorf("skill files: read blob for %s: %w", meta.Path, readErr)
	}
	if closeErr != nil {
		return nil, fmt.Errorf("skill files: close blob for %s: %w", meta.Path, closeErr)
	}
	if int64(len(data)) > maxBytes {
		return nil, ErrBundleTooLarge
	}
	if int64(len(data)) != meta.Size {
		return nil, fmt.Errorf("%w: byte length mismatch for %s (got %d, want %d)", ErrDigestMismatch, meta.Path, len(data), meta.Size)
	}
	gotSHA := sha256Hex(data)
	if gotSHA != wantSHA {
		return nil, fmt.Errorf("%w: sha256 mismatch for %s", ErrDigestMismatch, meta.Path)
	}
	return data, nil
}

func (m *Manager) revokeChangedScriptApprovals(ctx context.Context, skillID string, changedScripts map[string]string, now time.Time) error {
	if m.approvals == nil || len(changedScripts) == 0 {
		return nil
	}
	approvals, err := m.approvals.ListBySkill(ctx, skillID)
	if err != nil {
		return err
	}
	ts := now.UTC()
	for _, ap := range approvals {
		if ap.RevokedAt != nil {
			continue
		}
		newSHA, affected := changedScripts[ap.ScriptPath]
		if !affected {
			continue
		}
		if newSHA == "" || strings.ToLower(ap.ScriptSHA256) != strings.ToLower(newSHA) {
			if err := m.approvals.Revoke(ctx, ap.ID, ts); err != nil {
				return err
			}
		}
	}
	return nil
}

func projectBundleAfterPut(existing []ports.SkillFile, incoming []preparedFile) (int, int64, error) {
	sizes := make(map[string]int64, len(existing)+len(incoming))
	for _, ef := range existing {
		sizes[ef.Path] = ef.Size
	}
	for _, pf := range incoming {
		sizes[pf.path] = pf.size
	}
	if len(sizes) > MaxBundleFiles {
		return 0, 0, ErrTooManyFiles
	}
	var total int64
	for _, sz := range sizes {
		if sz < 0 || sz > MaxBundleBytes-total {
			return 0, 0, ErrBundleTooLarge
		}
		total += sz
	}
	return len(sizes), total, nil
}

func (m *Manager) lookupIdempotency(acct, skillID, op, key, reqHash string) (MutationResult, bool, bool) {
	m.idemMu.Lock()
	defer m.idemMu.Unlock()
	rec, ok := m.idemCache[idempotencyKey{accountID: acct, skillID: skillID, op: op, key: key}]
	if !ok {
		return MutationResult{}, false, false
	}
	if rec.reqHash != reqHash {
		return MutationResult{}, false, true
	}
	return rec.result, true, false
}

func (m *Manager) storeIdempotency(acct, skillID, op, key, reqHash string, res MutationResult) {
	m.idemMu.Lock()
	defer m.idemMu.Unlock()
	k := idempotencyKey{accountID: acct, skillID: skillID, op: op, key: key}
	if _, exists := m.idemCache[k]; !exists {
		if len(m.idemOrder) >= maxIdemEntries {
			evict := m.idemOrder[0]
			m.idemOrder = m.idemOrder[1:]
			delete(m.idemCache, evict)
		}
		m.idemOrder = append(m.idemOrder, k)
	}
	m.idemCache[k] = idempotencyRecord{
		reqHash: reqHash,
		result:  cloneMutationResult(res),
	}
}

func hashPutRequest(files []preparedFile, author string) string {
	h := sha256.New()
	_, _ = fmt.Fprintf(h, "put\x00%s\n", strings.TrimSpace(author))
	for _, f := range files {
		_, _ = fmt.Fprintf(h, "%s\x00%s\x00%t\x00%s\n", f.path, f.sha256, f.executable, f.contentType)
	}
	return hex.EncodeToString(h.Sum(nil))
}

func hashDeleteRequest(relPath, author string) string {
	h := sha256.New()
	_, _ = fmt.Fprintf(h, "delete\x00%s\x00%s\n", relPath, strings.TrimSpace(author))
	return hex.EncodeToString(h.Sum(nil))
}

func cloneMutationResult(r MutationResult) MutationResult {
	r.Files = slices.Clone(r.Files)
	return r
}

func (m *Manager) logEvent(ctx context.Context, accountID, botID, skillID, outcome, op string) {
	if m == nil || m.logger == nil {
		return
	}
	m.logger.InfoContext(
		ctx,
		LogEvent,
		slog.String("service", serviceName),
		slog.String("account_id", accountID),
		slog.String("bot_id", botID),
		slog.String("run_id", RunIDFromContext(ctx)),
		slog.String("outcome", outcome),
		slog.String("op", op),
		slog.String("skill_id", skillID),
		slog.String("version", buildinfo.FullVersion()),
		slog.String("commit", buildinfo.ShortHash()),
	)
}

func sha256Hex(b []byte) string {
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:])
}

func detectContentType(relPath string, data []byte) string {
	switch strings.ToLower(path.Ext(relPath)) {
	case ".md":
		return "text/markdown; charset=utf-8"
	case ".json":
		return "application/json"
	case ".yaml", ".yml":
		return "application/yaml"
	case ".py":
		return "text/x-python"
	case ".sh":
		return "text/x-shellscript"
	case ".txt", ".csv":
		return "text/plain; charset=utf-8"
	case ".svg":
		return "image/svg+xml"
	case ".png":
		return "image/png"
	case ".jpg", ".jpeg":
		return "image/jpeg"
	}
	if len(data) == 0 {
		return "application/octet-stream"
	}
	return http.DetectContentType(data)
}

func isAllowedTopDir(name string) bool {
	return name == "scripts" || name == "references" || name == "assets"
}

func validateID(field, value string) error {
	trimmed := strings.TrimSpace(value)
	if trimmed == "" || trimmed != value || len(value) > ulidMaxLen {
		return fmt.Errorf("%w: invalid %s", ports.ErrInvalidInput, field)
	}
	return nil
}

func derefString(p *string) string {
	if p == nil {
		return ""
	}
	return *p
}

func checkCtx(ctx context.Context) error {
	if ctx == nil {
		return nil
	}
	return ctx.Err()
}

func outcomeForErr(err error) string {
	switch {
	case err == nil:
		return "ok"
	case errors.Is(err, ports.ErrPathEscape):
		return "path_escape"
	case errors.Is(err, ErrTooManyFiles):
		return "too_many_files"
	case errors.Is(err, ErrBundleTooLarge):
		return "bundle_too_large"
	case errors.Is(err, ports.ErrDigestMismatch):
		return "digest_mismatch"
	case errors.Is(err, ports.ErrMissingAccount):
		return "missing_account"
	case errors.Is(err, ports.ErrNotFound):
		return "not_found"
	case errors.Is(err, ports.ErrConflict):
		return "conflict"
	case errors.Is(err, ports.ErrInvalidInput):
		return "invalid_input"
	default:
		return "error"
	}
}
