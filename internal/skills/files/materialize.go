package files

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"unicode"

	mcpskills "github.com/hugo-ai/hugo/internal/store/mcp-skills"
	"github.com/hugo-ai/hugo/pkg/ports"
)

var tmpFileSeq atomic.Uint64

// WorkspaceTarget selects the destination workspace for MaterializeBot: either
// a local host directory (confined via os.OpenRoot) or a companion computer
// filesystem (via ports.Box / ports.BoxFiles).
type WorkspaceTarget struct {
	// HostSkillsDir is the host skills directory (e.g. ~/.hugo/skills or
	// ~/.hugo/bots/<bot-id>/skills). Mutually exclusive with Box/BoxFiles.
	HostSkillsDir string

	// Box is an optional companion computer client whose Box.Files() receives
	// materialized skill bundles when BoxFiles is nil.
	Box ports.Box

	// BoxFiles directly supplies a companion computer ports.BoxFiles client.
	BoxFiles ports.BoxFiles

	// BoxSkillsDir is the skills root under ports.BoxHomeDir (defaults to
	// DefaultBoxSkillsDir = ".hugo/skills").
	BoxSkillsDir string

	// PruneDetached removes skill directories under the target skills root that
	// are no longer attached to the bot.
	PruneDetached bool
}

// MaterializedSkill describes one verified skill bundle materialized to a
// host or companion workspace.
type MaterializedSkill struct {
	SkillID    string
	SkillName  string
	DirName    string
	Revision   int
	Digest     string
	DestDir    string
	FileCount  int
	TotalBytes int64
	Files      []ports.SkillFile
}

// MaterializeResult reports the outcome of MaterializeBot.
type MaterializeResult struct {
	BotID   string
	Skills  []MaterializedSkill
	Skipped []string
}

type verifiedFile struct {
	meta ports.SkillFile
	data []byte
}

type verifiedBundle struct {
	skill      mcpskills.Skill
	dirName    string
	revision   int
	digest     string
	totalBytes int64
	files      []verifiedFile
	metas      []ports.SkillFile
}

// DefaultHostSkillsDir returns `<hugoHome>/skills` for host workspace sync.
func DefaultHostSkillsDir(hugoHome string) string {
	return filepath.Join(filepath.Clean(hugoHome), "skills")
}

// BotHostSkillsDir returns `<hugoHome>/bots/<botID>/skills` for per-bot host sync.
func BotHostSkillsDir(hugoHome, botID string) string {
	return filepath.Join(filepath.Clean(hugoHome), "bots", botID, "skills")
}

// Materialize materializes a single skill revision into a host directory destDir
// using os.OpenRoot confinement and SHA-256 verification, returning the
// canonical folder digest ("sha256:<64hex>").
func (m *Manager) Materialize(ctx context.Context, skillID string, revision int, destDir string) (string, error) {
	res, err := m.MaterializeSkillToHost(ctx, skillID, revision, destDir)
	if err != nil {
		return "", err
	}
	return res.Digest, nil
}

// MaterializeSkillToHost verifies every file's path, caps, and SHA-256 against
// ports.Blobs BEFORE writing any byte into destDir through an os.OpenRoot handle.
func (m *Manager) MaterializeSkillToHost(ctx context.Context, skillID string, revision int, destDir string) (MaterializedSkill, error) {
	if err := checkCtx(ctx); err != nil {
		return MaterializedSkill{}, err
	}
	acct, err := ports.RequireAccount(ctx)
	if err != nil {
		return MaterializedSkill{}, err
	}
	if err := validateID("skill_id", skillID); err != nil {
		return MaterializedSkill{}, err
	}
	if revision < 0 {
		return MaterializedSkill{}, fmt.Errorf("%w: revision must be >= 0", ports.ErrInvalidInput)
	}
	if strings.TrimSpace(destDir) == "" {
		return MaterializedSkill{}, fmt.Errorf("%w: destination directory is required", ports.ErrInvalidInput)
	}

	skill, err := m.skills.Get(ctx, skillID)
	if err != nil {
		m.logEvent(ctx, acct, "", skillID, outcomeForErr(err), "materialize_host")
		return MaterializedSkill{}, err
	}
	if revision == 0 {
		revision = skill.Revision
	}

	bundle, err := m.loadAndVerifyRevision(ctx, skill, revision)
	if err != nil {
		m.logEvent(ctx, acct, derefString(skill.BotID), skillID, outcomeForErr(err), "materialize_host")
		return MaterializedSkill{}, err
	}

	root, absDest, err := openConfinedHostDir(destDir)
	if err != nil {
		m.logEvent(ctx, acct, derefString(skill.BotID), skillID, outcomeForErr(err), "materialize_host")
		return MaterializedSkill{}, err
	}
	defer root.Close()

	if err := writeVerifiedBundleToHostRoot(root, bundle); err != nil {
		m.logEvent(ctx, acct, derefString(skill.BotID), skillID, outcomeForErr(err), "materialize_host")
		return MaterializedSkill{}, err
	}

	m.logEvent(ctx, acct, derefString(skill.BotID), skillID, "ok", "materialize_host")
	return MaterializedSkill{
		SkillID:    skill.ID,
		SkillName:  skill.Name,
		DirName:    bundle.dirName,
		Revision:   bundle.revision,
		Digest:     bundle.digest,
		DestDir:    absDest,
		FileCount:  len(bundle.metas),
		TotalBytes: bundle.totalBytes,
		Files:      bundle.metas,
	}, nil
}

// MaterializeSkillToBox verifies every file's path, caps, and SHA-256 against
// ports.Blobs BEFORE writing files into a companion computer via ports.BoxFiles.
func (m *Manager) MaterializeSkillToBox(
	ctx context.Context,
	skillID string,
	revision int,
	boxFiles ports.BoxFiles,
	destRelDir string,
) (MaterializedSkill, error) {
	if err := checkCtx(ctx); err != nil {
		return MaterializedSkill{}, err
	}
	acct, err := ports.RequireAccount(ctx)
	if err != nil {
		return MaterializedSkill{}, err
	}
	if err := validateID("skill_id", skillID); err != nil {
		return MaterializedSkill{}, err
	}
	if revision < 0 {
		return MaterializedSkill{}, fmt.Errorf("%w: revision must be >= 0", ports.ErrInvalidInput)
	}
	if boxFiles == nil {
		return MaterializedSkill{}, fmt.Errorf("%w: box files client is required", ports.ErrInvalidInput)
	}
	cleanBoxDir, err := validateBoxDirPath(destRelDir)
	if err != nil {
		m.logEvent(ctx, acct, "", skillID, outcomeForErr(err), "materialize_box")
		return MaterializedSkill{}, err
	}

	skill, err := m.skills.Get(ctx, skillID)
	if err != nil {
		m.logEvent(ctx, acct, "", skillID, outcomeForErr(err), "materialize_box")
		return MaterializedSkill{}, err
	}
	if revision == 0 {
		revision = skill.Revision
	}

	bundle, err := m.loadAndVerifyRevision(ctx, skill, revision)
	if err != nil {
		m.logEvent(ctx, acct, derefString(skill.BotID), skillID, outcomeForErr(err), "materialize_box")
		return MaterializedSkill{}, err
	}

	if err := writeVerifiedBundleToBox(ctx, boxFiles, cleanBoxDir, bundle); err != nil {
		m.logEvent(ctx, acct, derefString(skill.BotID), skillID, outcomeForErr(err), "materialize_box")
		return MaterializedSkill{}, err
	}

	m.logEvent(ctx, acct, derefString(skill.BotID), skillID, "ok", "materialize_box")
	return MaterializedSkill{
		SkillID:    skill.ID,
		SkillName:  skill.Name,
		DirName:    bundle.dirName,
		Revision:   bundle.revision,
		Digest:     bundle.digest,
		DestDir:    cleanBoxDir,
		FileCount:  len(bundle.metas),
		TotalBytes: bundle.totalBytes,
		Files:      bundle.metas,
	}, nil
}

// MaterializeBot resolves all skills attached to botID (`skills.bot_id` +
// `bot_grants` with `kind='skill'`), verifies every file's path, caps, and
// SHA-256 BEFORE writing anything, and materializes every bundle into either
// target.HostSkillsDir (confined via os.OpenRoot) or the companion computer's
// ports.BoxFiles (`<BoxSkillsDir>/<skill>/`).
func (m *Manager) MaterializeBot(ctx context.Context, botID string, target WorkspaceTarget) (MaterializeResult, error) {
	if err := checkCtx(ctx); err != nil {
		return MaterializeResult{}, err
	}
	acct, err := ports.RequireAccount(ctx)
	if err != nil {
		return MaterializeResult{}, err
	}
	if err := validateID("bot_id", botID); err != nil {
		return MaterializeResult{}, err
	}

	boxFiles := target.BoxFiles
	if boxFiles == nil && target.Box != nil {
		boxFiles = target.Box.Files()
	}
	useHost := strings.TrimSpace(target.HostSkillsDir) != ""
	useBox := boxFiles != nil
	if useHost == useBox {
		return MaterializeResult{}, fmt.Errorf("%w: specify exactly one of HostSkillsDir or Box/BoxFiles", ports.ErrInvalidInput)
	}

	var boxSkillsRoot string
	if useBox {
		rawRoot := strings.TrimSpace(target.BoxSkillsDir)
		if rawRoot == "" {
			rawRoot = DefaultBoxSkillsDir
		}
		boxSkillsRoot, err = validateBoxDirPath(rawRoot)
		if err != nil {
			m.logEvent(ctx, acct, botID, "", outcomeForErr(err), "materialize_bot")
			return MaterializeResult{}, err
		}
	}

	attached, err := m.ListAttachedSkills(ctx, botID)
	if err != nil {
		m.logEvent(ctx, acct, botID, "", outcomeForErr(err), "materialize_bot")
		return MaterializeResult{}, err
	}

	// Phase 1: Load and SHA-256 verify ALL attached skill bundles before writing
	// any file to the workspace so corruption or path escape leaves zero partial writes.
	bundles := make([]verifiedBundle, 0, len(attached))
	skipped := make([]string, 0)
	seenDirs := make(map[string]string, len(attached))
	for _, sk := range attached {
		dirName, err := ValidateSkillDirName(sk.Name)
		if err != nil {
			m.logEvent(ctx, acct, botID, sk.ID, outcomeForErr(err), "materialize_bot")
			return MaterializeResult{}, err
		}
		if prevSkillID, dup := seenDirs[dirName]; dup {
			m.logEvent(ctx, acct, botID, sk.ID, "conflict", "materialize_bot")
			return MaterializeResult{}, fmt.Errorf("%w: attached skills %s and %s collide on directory %q", ports.ErrConflict, prevSkillID, sk.ID, dirName)
		}
		seenDirs[dirName] = sk.ID

		bundle, err := m.loadAndVerifyRevision(ctx, sk, sk.Revision)
		if err != nil {
			if errors.Is(err, ports.ErrNotFound) {
				skipped = append(skipped, sk.ID)
				continue
			}
			m.logEvent(ctx, acct, botID, sk.ID, outcomeForErr(err), "materialize_bot")
			return MaterializeResult{}, err
		}
		bundle.dirName = dirName
		bundles = append(bundles, bundle)
	}

	// Phase 2: Materialize every verified bundle to host or companion workspace.
	res := MaterializeResult{
		BotID:   botID,
		Skills:  make([]MaterializedSkill, 0, len(bundles)),
		Skipped: skipped,
	}

	if useHost {
		skillsRoot, absRoot, err := openConfinedHostDir(target.HostSkillsDir)
		if err != nil {
			m.logEvent(ctx, acct, botID, "", outcomeForErr(err), "materialize_bot")
			return MaterializeResult{}, err
		}
		defer skillsRoot.Close()

		// Pre-check that no target skill directory is an existing symlink before writing any skill.
		for _, b := range bundles {
			if err := verifyNoSymlinkSegments(skillsRoot, b.dirName, true); err != nil {
				m.logEvent(ctx, acct, botID, b.skill.ID, outcomeForErr(err), "materialize_bot")
				return MaterializeResult{}, err
			}
		}

		activeDirs := make(map[string]struct{}, len(bundles))
		for _, b := range bundles {
			activeDirs[b.dirName] = struct{}{}
			if err := skillsRoot.MkdirAll(b.dirName, 0o750); err != nil {
				m.logEvent(ctx, acct, botID, b.skill.ID, outcomeForErr(err), "materialize_bot")
				return MaterializeResult{}, mapRootErr(err)
			}
			skillRoot, err := skillsRoot.OpenRoot(b.dirName)
			if err != nil {
				m.logEvent(ctx, acct, botID, b.skill.ID, outcomeForErr(err), "materialize_bot")
				return MaterializeResult{}, mapRootErr(err)
			}
			werr := writeVerifiedBundleToHostRoot(skillRoot, b)
			_ = skillRoot.Close()
			if werr != nil {
				m.logEvent(ctx, acct, botID, b.skill.ID, outcomeForErr(werr), "materialize_bot")
				return MaterializeResult{}, werr
			}

			res.Skills = append(res.Skills, MaterializedSkill{
				SkillID:    b.skill.ID,
				SkillName:  b.skill.Name,
				DirName:    b.dirName,
				Revision:   b.revision,
				Digest:     b.digest,
				DestDir:    filepath.Join(absRoot, b.dirName),
				FileCount:  len(b.metas),
				TotalBytes: b.totalBytes,
				Files:      b.metas,
			})
		}

		if target.PruneDetached {
			if err := pruneDetachedHostSkills(skillsRoot, activeDirs); err != nil {
				m.logEvent(ctx, acct, botID, "", outcomeForErr(err), "materialize_bot")
				return MaterializeResult{}, err
			}
		}
	} else {
		activeDirs := make(map[string]struct{}, len(bundles))
		for _, b := range bundles {
			activeDirs[b.dirName] = struct{}{}
			skillBoxDir := path.Join(boxSkillsRoot, b.dirName)
			if err := writeVerifiedBundleToBox(ctx, boxFiles, skillBoxDir, b); err != nil {
				m.logEvent(ctx, acct, botID, b.skill.ID, outcomeForErr(err), "materialize_bot")
				return MaterializeResult{}, err
			}
			res.Skills = append(res.Skills, MaterializedSkill{
				SkillID:    b.skill.ID,
				SkillName:  b.skill.Name,
				DirName:    b.dirName,
				Revision:   b.revision,
				Digest:     b.digest,
				DestDir:    skillBoxDir,
				FileCount:  len(b.metas),
				TotalBytes: b.totalBytes,
				Files:      b.metas,
			})
		}

		if target.PruneDetached {
			if err := pruneDetachedBoxSkills(ctx, boxFiles, boxSkillsRoot, activeDirs); err != nil {
				m.logEvent(ctx, acct, botID, "", outcomeForErr(err), "materialize_bot")
				return MaterializeResult{}, err
			}
		}
	}

	m.logEvent(ctx, acct, botID, "", "ok", "materialize_bot")
	return res, nil
}

// --- Verification & Confined I/O Helpers ---

func (m *Manager) loadAndVerifyRevision(ctx context.Context, skill mcpskills.Skill, revision int) (verifiedBundle, error) {
	if revision < 1 {
		return verifiedBundle{}, ports.ErrNotFound
	}
	files, err := m.files.ListFiles(ctx, skill.ID, revision)
	if err != nil {
		return verifiedBundle{}, err
	}
	if len(files) == 0 {
		return verifiedBundle{}, ports.ErrNotFound
	}
	if len(files) > MaxBundleFiles {
		return verifiedBundle{}, ErrTooManyFiles
	}

	slices.SortFunc(files, func(a, b ports.SkillFile) int {
		return strings.Compare(a.Path, b.Path)
	})

	verified := make([]verifiedFile, 0, len(files))
	metas := make([]ports.SkillFile, 0, len(files))
	seen := make(map[string]struct{}, len(files))
	var totalBytes int64

	for _, f := range files {
		cleanPath, err := ValidatePath(f.Path)
		if err != nil {
			return verifiedBundle{}, err
		}
		if _, dup := seen[cleanPath]; dup {
			return verifiedBundle{}, fmt.Errorf("%w: duplicate skill file path %q", ports.ErrInvalidInput, cleanPath)
		}
		seen[cleanPath] = struct{}{}

		remaining := MaxBundleBytes - totalBytes
		if f.Size < 0 || f.Size > remaining {
			return verifiedBundle{}, ErrBundleTooLarge
		}
		f.Path = cleanPath
		data, err := m.readVerifiedBlob(ctx, f, remaining)
		if err != nil {
			return verifiedBundle{}, err
		}
		totalBytes += int64(len(data))
		verified = append(verified, verifiedFile{meta: f, data: data})
		metas = append(metas, f)
	}

	dirName, _ := ValidateSkillDirName(skill.Name)
	return verifiedBundle{
		skill:      skill,
		dirName:    dirName,
		revision:   revision,
		digest:     ComputeDigest(metas),
		totalBytes: totalBytes,
		files:      verified,
		metas:      metas,
	}, nil
}

// openConfinedHostDir validates that destDir is not a symlink (nor traverses a
// symlinked target parent when creating missing directories), creates missing
// directories through an os.OpenRoot handle on the closest existing ancestor,
// and returns an os.Root strictly confined to destDir.
func openConfinedHostDir(destDir string) (*os.Root, string, error) {
	trimmed := strings.TrimSpace(destDir)
	if trimmed == "" {
		return nil, "", fmt.Errorf("%w: destination directory is required", ports.ErrInvalidInput)
	}
	absDest, err := filepath.Abs(filepath.Clean(trimmed))
	if err != nil {
		return nil, "", fmt.Errorf("%w: resolve destination directory: %v", ports.ErrInvalidInput, err)
	}

	info, err := os.Lstat(absDest)
	if err != nil {
		if !errors.Is(err, os.ErrNotExist) {
			return nil, "", err
		}
		// Walk up to the closest existing ancestor so we can reject a symlinked
		// ancestor (e.g. `<tmp>/symlink/sub`) before creating missing segments.
		cur := absDest
		var missing []string
		for {
			parent := filepath.Dir(cur)
			if parent == cur {
				return nil, "", fmt.Errorf("%w: destination root does not exist", ports.ErrInvalidInput)
			}
			missing = append(missing, filepath.Base(cur))
			pInfo, pErr := os.Lstat(parent)
			if pErr == nil {
				if pInfo.Mode()&os.ModeSymlink != 0 {
					return nil, "", fmt.Errorf("%w: destination ancestor %q is a symlink", ErrPathEscape, parent)
				}
				if !pInfo.IsDir() {
					return nil, "", fmt.Errorf("%w: destination ancestor %q is not a directory", ports.ErrInvalidInput, parent)
				}
				ancRoot, oErr := os.OpenRoot(parent)
				if oErr != nil {
					return nil, "", mapRootErr(oErr)
				}
				slices.Reverse(missing)
				relCreate := filepath.Join(missing...)
				mkErr := ancRoot.MkdirAll(relCreate, 0o750)
				_ = ancRoot.Close()
				if mkErr != nil {
					return nil, "", mapRootErr(mkErr)
				}
				break
			}
			if !errors.Is(pErr, os.ErrNotExist) {
				return nil, "", pErr
			}
			cur = parent
		}
		info, err = os.Lstat(absDest)
		if err != nil {
			return nil, "", err
		}
	}

	if info.Mode()&os.ModeSymlink != 0 {
		return nil, "", fmt.Errorf("%w: destination directory %q is a symlink", ErrPathEscape, absDest)
	}
	if !info.IsDir() {
		return nil, "", fmt.Errorf("%w: destination path %q is not a directory", ports.ErrInvalidInput, absDest)
	}

	root, err := os.OpenRoot(absDest)
	if err != nil {
		return nil, "", mapRootErr(err)
	}
	return root, absDest, nil
}

func writeVerifiedBundleToHostRoot(root *os.Root, bundle verifiedBundle) error {
	// Pre-check that no target path or intermediate directory inside root is a
	// symlink before mutating any file on disk.
	desired := make(map[string]struct{}, len(bundle.files))
	for _, vf := range bundle.files {
		if err := verifyNoSymlinkSegments(root, vf.meta.Path, true); err != nil {
			return err
		}
		desired[vf.meta.Path] = struct{}{}
	}

	// Atomically write each verified file via temp file + chmod + rename inside root.
	for _, vf := range bundle.files {
		relOS := filepath.FromSlash(vf.meta.Path)
		parentOS := filepath.Dir(relOS)
		if parentOS != "." && parentOS != "" {
			if err := root.MkdirAll(parentOS, 0o750); err != nil {
				return mapRootErr(err)
			}
		}
		if err := verifyNoSymlinkSegments(root, vf.meta.Path, true); err != nil {
			return err
		}

		mode := modeRegular
		if vf.meta.Executable {
			mode = modeExecutable
		}
		tmpName := filepath.Join(parentOS, fmt.Sprintf(".tmp-skill-%d-%d", os.Getpid(), tmpFileSeq.Add(1)))
		f, err := root.OpenFile(tmpName, os.O_CREATE|os.O_WRONLY|os.O_EXCL, mode)
		if err != nil {
			return mapRootErr(err)
		}
		if len(vf.data) > 0 {
			if _, err := f.Write(vf.data); err != nil {
				_ = f.Close()
				_ = root.Remove(tmpName)
				return fmt.Errorf("skill files: write temp file %s: %w", vf.meta.Path, err)
			}
		}
		if err := f.Chmod(mode); err != nil {
			_ = f.Close()
			_ = root.Remove(tmpName)
			return fmt.Errorf("skill files: chmod temp file %s: %w", vf.meta.Path, err)
		}
		if err := f.Close(); err != nil {
			_ = root.Remove(tmpName)
			return fmt.Errorf("skill files: close temp file %s: %w", vf.meta.Path, err)
		}
		if err := root.Rename(tmpName, relOS); err != nil {
			_ = root.Remove(tmpName)
			return mapRootErr(err)
		}
	}

	// Remove stale files left over from earlier revisions inside this skill root.
	return pruneStaleHostFiles(root, "", desired)
}

func pruneStaleHostFiles(root *os.Root, relDir string, desired map[string]struct{}) error {
	openTarget := "."
	if relDir != "" {
		openTarget = filepath.FromSlash(relDir)
	}
	df, err := root.Open(openTarget)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil
		}
		return mapRootErr(err)
	}
	entries, rerr := df.ReadDir(-1)
	_ = df.Close()
	if rerr != nil {
		return mapRootErr(rerr)
	}

	for _, entry := range entries {
		name := entry.Name()
		relPath := name
		if relDir != "" {
			relPath = relDir + "/" + name
		}
		relOS := filepath.FromSlash(relPath)
		info, lerr := root.Lstat(relOS)
		if lerr != nil {
			return mapRootErr(lerr)
		}
		if info.Mode()&os.ModeSymlink != 0 {
			return fmt.Errorf("%w: unexpected symlink %q in skill workspace", ErrPathEscape, relPath)
		}
		if info.IsDir() {
			if err := pruneStaleHostFiles(root, relPath, desired); err != nil {
				return err
			}
			// Remove directory if it is now empty.
			sub, oerr := root.Open(relOS)
			if oerr == nil {
				remaining, _ := sub.ReadDir(1)
				_ = sub.Close()
				if len(remaining) == 0 {
					_ = root.Remove(relOS)
				}
			}
			continue
		}
		if _, keep := desired[relPath]; !keep {
			if err := root.Remove(relOS); err != nil && !errors.Is(err, os.ErrNotExist) {
				return mapRootErr(err)
			}
		}
	}
	return nil
}

func pruneDetachedHostSkills(skillsRoot *os.Root, activeDirs map[string]struct{}) error {
	df, err := skillsRoot.Open(".")
	if err != nil {
		return mapRootErr(err)
	}
	entries, rerr := df.ReadDir(-1)
	_ = df.Close()
	if rerr != nil {
		return mapRootErr(rerr)
	}
	for _, entry := range entries {
		name := entry.Name()
		if _, keep := activeDirs[name]; keep {
			continue
		}
		info, lerr := skillsRoot.Lstat(name)
		if lerr != nil {
			return mapRootErr(lerr)
		}
		if info.Mode()&os.ModeSymlink != 0 {
			return fmt.Errorf("%w: symlink %q inside skills directory", ErrPathEscape, name)
		}
		if !info.IsDir() {
			continue
		}
		if err := removeAllConfined(skillsRoot, name); err != nil {
			return err
		}
	}
	return nil
}

func removeAllConfined(root *os.Root, relDir string) error {
	relOS := filepath.FromSlash(relDir)
	df, err := root.Open(relOS)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil
		}
		return mapRootErr(err)
	}
	entries, rerr := df.ReadDir(-1)
	_ = df.Close()
	if rerr != nil {
		return mapRootErr(rerr)
	}
	for _, entry := range entries {
		child := relDir + "/" + entry.Name()
		childOS := filepath.FromSlash(child)
		info, lerr := root.Lstat(childOS)
		if lerr != nil {
			return mapRootErr(lerr)
		}
		if info.Mode()&os.ModeSymlink != 0 {
			return fmt.Errorf("%w: symlink %q inside detached skill directory", ErrPathEscape, child)
		}
		if info.IsDir() {
			if err := removeAllConfined(root, child); err != nil {
				return err
			}
		} else if err := root.Remove(childOS); err != nil && !errors.Is(err, os.ErrNotExist) {
			return mapRootErr(err)
		}
	}
	return root.Remove(relOS)
}

func writeVerifiedBundleToBox(ctx context.Context, boxFiles ports.BoxFiles, destBoxDir string, bundle verifiedBundle) error {
	// Snapshot existing entries before writing so stale files can be pruned only
	// after all new verified files succeed.
	var existingEntries []ports.FileEntry
	var listBase string
	if listRes, err := boxFiles.List(ctx, ports.FileListRequest{Path: destBoxDir, Recursive: true}); err == nil && listRes != nil {
		existingEntries = listRes.Entries
		listBase = strings.TrimSuffix(listRes.Path, "/") + "/"
		for _, entry := range existingEntries {
			if os.FileMode(entry.Mode)&os.ModeSymlink != 0 {
				return fmt.Errorf("%w: symlink %q inside companion skill directory", ErrPathEscape, entry.Path)
			}
		}
	} else if err != nil && !errors.Is(err, ports.ErrBoxFileNotFound) {
		return err
	}

	desired := make(map[string]struct{}, len(bundle.files))
	for _, vf := range bundle.files {
		desired[vf.meta.Path] = struct{}{}
		mode := uint32(modeRegular)
		if vf.meta.Executable {
			mode = uint32(modeExecutable)
		}
		targetPath := path.Join(destBoxDir, vf.meta.Path)
		wRes, err := boxFiles.Write(ctx, ports.FileWriteRequest{
			Path:          targetPath,
			Data:          vf.data,
			Mode:          mode,
			CreateParents: true,
		})
		if err != nil {
			return err
		}
		if wRes != nil && wRes.BytesWritten != int64(len(vf.data)) {
			return fmt.Errorf("%w: short write to companion box for %s (wrote %d, want %d)", ErrDigestMismatch, vf.meta.Path, wRes.BytesWritten, len(vf.data))
		}
	}

	// Prune stale files and empty stale subdirectories from earlier revisions on the companion box.
	if listBase != "" {
		desiredDirs := make(map[string]struct{})
		for rel := range desired {
			for dir := path.Dir(rel); dir != "." && dir != "/"; dir = path.Dir(dir) {
				desiredDirs[dir] = struct{}{}
			}
		}
		var staleFiles []string
		var staleDirs []string
		for _, entry := range existingEntries {
			if !strings.HasPrefix(entry.Path, listBase) {
				continue
			}
			rel := strings.TrimPrefix(entry.Path, listBase)
			if entry.IsDir {
				if _, keep := desiredDirs[rel]; !keep {
					staleDirs = append(staleDirs, entry.Path)
				}
				continue
			}
			if _, keep := desired[rel]; !keep {
				staleFiles = append(staleFiles, entry.Path)
			}
		}
		for _, p := range staleFiles {
			if _, err := boxFiles.Delete(ctx, ports.FileDeleteRequest{Path: p}); err != nil && !errors.Is(err, ports.ErrBoxFileNotFound) {
				return err
			}
		}
		// Delete stale directories deepest-first so empty children are removed before parents.
		slices.SortFunc(staleDirs, func(a, b string) int {
			if len(a) != len(b) {
				return len(b) - len(a)
			}
			return strings.Compare(b, a)
		})
		for _, d := range staleDirs {
			if _, err := boxFiles.Delete(ctx, ports.FileDeleteRequest{Path: d}); err != nil && !errors.Is(err, ports.ErrBoxFileNotFound) && !errors.Is(err, ports.ErrBoxDirNotEmpty) {
				return err
			}
		}
	}
	return nil
}

func pruneDetachedBoxSkills(ctx context.Context, boxFiles ports.BoxFiles, boxSkillsRoot string, activeDirs map[string]struct{}) error {
	listRes, err := boxFiles.List(ctx, ports.FileListRequest{Path: boxSkillsRoot, Recursive: false})
	if err != nil {
		if errors.Is(err, ports.ErrBoxFileNotFound) {
			return nil
		}
		return err
	}
	if listRes == nil {
		return nil
	}
	for _, entry := range listRes.Entries {
		if !entry.IsDir {
			continue
		}
		if _, keep := activeDirs[entry.Name]; keep {
			continue
		}
		if _, err := boxFiles.Delete(ctx, ports.FileDeleteRequest{Path: entry.Path, Recursive: true}); err != nil && !errors.Is(err, ports.ErrBoxFileNotFound) {
			return err
		}
	}
	return nil
}

func validateBoxDirPath(raw string) (string, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return "", fmt.Errorf("%w: box skills directory is required", ports.ErrInvalidInput)
	}
	for _, r := range trimmed {
		if r == 0 || unicode.IsControl(r) {
			return "", fmt.Errorf("%w: box path contains control or NUL character", ErrPathEscape)
		}
	}
	if strings.ContainsRune(trimmed, '\\') {
		return "", fmt.Errorf("%w: backslashes are not allowed in box path %q", ErrPathEscape, raw)
	}
	if strings.HasPrefix(trimmed, "/") {
		for _, seg := range strings.Split(strings.TrimPrefix(trimmed, "/"), "/") {
			if seg == ".." {
				return "", fmt.Errorf("%w: traversal segment in box path %q", ErrPathEscape, raw)
			}
		}
		cleaned := path.Clean(trimmed)
		if cleaned != ports.BoxHomeDir && !strings.HasPrefix(cleaned, ports.BoxHomeDir+"/") {
			return "", fmt.Errorf("%w: box path %q escapes %s", ErrPathEscape, raw, ports.BoxHomeDir)
		}
		return cleaned, nil
	}
	parts := strings.Split(trimmed, "/")
	for _, seg := range parts {
		if seg == "" || seg == "." || seg == ".." {
			return "", fmt.Errorf("%w: invalid box path segment in %q", ErrPathEscape, raw)
		}
	}
	cleaned := path.Clean(trimmed)
	if cleaned == "." || cleaned == ".." || strings.HasPrefix(cleaned, "../") {
		return "", fmt.Errorf("%w: box path %q escapes %s", ErrPathEscape, raw, ports.BoxHomeDir)
	}
	return cleaned, nil
}

// verifyNoSymlinkSegments checks every existing path prefix of relSlash inside
// root via root.Lstat and rejects any symlink component with ErrPathEscape.
func verifyNoSymlinkSegments(root *os.Root, relSlash string, allowMissing bool) error {
	parts := strings.Split(relSlash, "/")
	cur := ""
	for i, part := range parts {
		if cur == "" {
			cur = part
		} else {
			cur += "/" + part
		}
		info, err := root.Lstat(filepath.FromSlash(cur))
		if err != nil {
			if errors.Is(err, os.ErrNotExist) {
				if allowMissing {
					return nil
				}
				return ports.ErrNotFound
			}
			return mapRootErr(err)
		}
		if info.Mode()&os.ModeSymlink != 0 {
			return fmt.Errorf("%w: symlink %q is not allowed", ErrPathEscape, cur)
		}
		if i < len(parts)-1 && !info.IsDir() {
			return fmt.Errorf("%w: path component %q is not a directory", ports.ErrInvalidInput, cur)
		}
	}
	return nil
}

func mapRootErr(err error) error {
	if err == nil {
		return nil
	}
	msg := strings.ToLower(err.Error())
	if strings.Contains(msg, "escapes from parent") || strings.Contains(msg, "path escapes") {
		return fmt.Errorf("%w: %v", ErrPathEscape, err)
	}
	return err
}
