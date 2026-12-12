package playwright

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"

	"github.com/hugo-ai/hugo/pkg/ports"
)

const (
	maxProfileIDLength = 128
	profileLockFile    = "hugo-profile.lock"
	profileDirPerm     = 0o700
	profileLockPerm    = 0o600
)

// ValidateProfileID rejects empty identifiers, path traversal segments,
// path separators, control characters, and overly long profile/bot/account IDs.
func ValidateProfileID(raw string) (string, error) {
	id := strings.TrimSpace(raw)
	if id == "" {
		return "", fmt.Errorf("%w: profile identifier is required", ports.ErrInvalidInput)
	}
	if len(id) > maxProfileIDLength {
		return "", fmt.Errorf("%w: profile identifier exceeds %d characters", ports.ErrInvalidInput, maxProfileIDLength)
	}
	if id == "." || id == ".." || strings.Contains(id, "..") || strings.ContainsAny(id, "/\\\x00") {
		return "", fmt.Errorf("%w: profile identifier contains forbidden path traversal component", ports.ErrPathEscape)
	}
	for i := 0; i < len(id); i++ {
		c := id[i]
		ok := (c >= 'a' && c <= 'z') ||
			(c >= 'A' && c <= 'Z') ||
			(c >= '0' && c <= '9') ||
			c == '-' || c == '_' || c == '.'
		if !ok {
			return "", fmt.Errorf("%w: profile identifier contains unsupported character", ports.ErrInvalidInput)
		}
	}
	return id, nil
}

// ResolveProfileDir derives a stable profile ID and OS-isolated directory path
// strictly confined beneath rootDir for (accountID, botID, requestedDir).
// Any path traversal or symlink escape outside rootDir fails closed with ports.ErrPathEscape.
func ResolveProfileDir(rootDir, accountID, botID, requestedDir string) (profileID string, absDir string, err error) {
	rootClean := strings.TrimSpace(rootDir)
	if rootClean == "" {
		return "", "", fmt.Errorf("%w: profile root directory is required", ports.ErrInvalidInput)
	}
	absRoot, err := filepath.Abs(rootClean)
	if err != nil {
		return "", "", fmt.Errorf("playwright: resolve profile root: %w", err)
	}
	if realRoot, err := evalSymlinksWithMissingTail(absRoot); err == nil {
		absRoot = realRoot
	}

	var validAccount string
	if strings.TrimSpace(accountID) != "" {
		validAccount, err = ValidateProfileID(accountID)
		if err != nil {
			return "", "", fmt.Errorf("playwright: invalid account_id: %w", err)
		}
	}

	var validBot string
	if strings.TrimSpace(botID) != "" {
		validBot, err = ValidateProfileID(botID)
		if err != nil {
			return "", "", fmt.Errorf("playwright: invalid bot_id: %w", err)
		}
	}

	req := strings.TrimSpace(requestedDir)
	var candidate string
	if req != "" {
		if strings.ContainsAny(req, "\x00\\") {
			return "", "", ports.ErrPathEscape
		}
		for _, seg := range strings.Split(req, "/") {
			if seg == ".." {
				return "", "", ports.ErrPathEscape
			}
		}
		if filepath.IsAbs(req) {
			candidate = filepath.Clean(req)
		} else {
			candidate = filepath.Clean(filepath.Join(absRoot, req))
		}
	} else {
		if validBot == "" {
			return "", "", fmt.Errorf("%w: bot_id or profile_dir is required for persistent profile", ports.ErrInvalidInput)
		}
		if validAccount != "" {
			candidate = filepath.Join(absRoot, validAccount, validBot)
		} else {
			candidate = filepath.Join(absRoot, validBot)
		}
	}

	if !isStrictSubpath(absRoot, candidate) {
		return "", "", ports.ErrPathEscape
	}

	if err := rejectSymlinkComponents(absRoot, candidate); err != nil {
		return "", "", err
	}

	resolved, err := evalSymlinksWithMissingTail(candidate)
	if err != nil {
		return "", "", ports.ErrPathEscape
	}
	if !isStrictSubpath(absRoot, resolved) {
		return "", "", ports.ErrPathEscape
	}

	switch {
	case validAccount != "" && validBot != "":
		profileID = validAccount + "__" + validBot
	case validBot != "":
		profileID = validBot
	default:
		rel, relErr := filepath.Rel(absRoot, resolved)
		if relErr != nil {
			return "", "", ports.ErrPathEscape
		}
		sanitized := strings.ReplaceAll(filepath.ToSlash(rel), "/", "__")
		profileID, err = ValidateProfileID(sanitized)
		if err != nil {
			return "", "", err
		}
	}

	if len(profileID) > maxProfileIDLength {
		return "", "", fmt.Errorf("%w: derived profile_id exceeds %d characters", ports.ErrInvalidInput, maxProfileIDLength)
	}

	return profileID, resolved, nil
}

// ProvisionProfileDir idempotently creates the persistent profile directory
// with strict 0700 permissions and rejects symlinks.
func ProvisionProfileDir(rootDir, profileDir string) error {
	absRoot, err := filepath.Abs(strings.TrimSpace(rootDir))
	if err != nil {
		return fmt.Errorf("playwright: resolve profile root: %w", err)
	}
	if realRoot, err := evalSymlinksWithMissingTail(absRoot); err == nil {
		absRoot = realRoot
	}
	if !isStrictSubpath(absRoot, profileDir) {
		return ports.ErrPathEscape
	}

	if err := os.MkdirAll(absRoot, profileDirPerm); err != nil {
		return fmt.Errorf("playwright: create profile root dir: %w", err)
	}
	if err := os.Chmod(absRoot, profileDirPerm); err != nil {
		return fmt.Errorf("playwright: chmod profile root dir: %w", err)
	}

	parentDir := filepath.Dir(profileDir)
	if parentDir != absRoot && isStrictSubpath(absRoot, parentDir) {
		if err := os.MkdirAll(parentDir, profileDirPerm); err != nil {
			return fmt.Errorf("playwright: create profile parent dir: %w", err)
		}
		if err := os.Chmod(parentDir, profileDirPerm); err != nil {
			return fmt.Errorf("playwright: chmod profile parent dir: %w", err)
		}
	}

	if info, err := os.Lstat(profileDir); err == nil {
		if info.Mode()&os.ModeSymlink != 0 || !info.IsDir() {
			return ports.ErrPathEscape
		}
	}

	if err := os.MkdirAll(profileDir, profileDirPerm); err != nil {
		return fmt.Errorf("playwright: create profile dir: %w", err)
	}
	if err := os.Chmod(profileDir, profileDirPerm); err != nil {
		return fmt.Errorf("playwright: chmod profile dir: %w", err)
	}
	return nil
}

// CleanSingletonLocks removes stale Chromium singleton lock files from a
// persistent profile directory during crash recovery while preserving cookies,
// local storage, history, and session data.
func CleanSingletonLocks(profileDir string) {
	for _, name := range []string{"SingletonLock", "SingletonCookie", "SingletonSocket"} {
		_ = os.Remove(filepath.Join(profileDir, name))
	}
}

// profileLocker enforces exclusive active ownership of each persistent profile
// directory in-process and on-disk via an O_EXCL lockfile with dead-PID recovery.
type profileLocker struct {
	mu     sync.Mutex
	active map[string]string // absDir -> owner session ID
}

func newProfileLocker() *profileLocker {
	return &profileLocker{
		active: make(map[string]string),
	}
}

func (l *profileLocker) Acquire(absDir, ownerID string) error {
	l.mu.Lock()
	defer l.mu.Unlock()

	if existing, ok := l.active[absDir]; ok && existing != ownerID {
		return fmt.Errorf("%w: persistent browser profile already locked by active session", ports.ErrConflict)
	}

	lockPath := filepath.Join(absDir, profileLockFile)
	if err := createExclusiveLockFile(lockPath, ownerID); err != nil {
		if errors.Is(err, os.ErrExist) {
			// Recover cleanly if a previous process crashed and left a stale lockfile.
			if isStaleLockFile(lockPath) {
				_ = os.Remove(lockPath)
				if retryErr := createExclusiveLockFile(lockPath, ownerID); retryErr != nil {
					return fmt.Errorf("%w: persistent browser profile lock busy", ports.ErrConflict)
				}
			} else {
				return fmt.Errorf("%w: persistent browser profile locked on disk", ports.ErrConflict)
			}
		} else {
			return fmt.Errorf("playwright: acquire profile lock: %w", err)
		}
	}

	// Safe to clean stale Chromium singleton locks now that we hold exclusive ownership.
	CleanSingletonLocks(absDir)
	l.active[absDir] = ownerID
	return nil
}

func (l *profileLocker) Release(absDir, ownerID string) {
	if absDir == "" {
		return
	}
	l.mu.Lock()
	defer l.mu.Unlock()

	if cur, ok := l.active[absDir]; ok && (cur == ownerID || ownerID == "") {
		delete(l.active, absDir)
		_ = os.Remove(filepath.Join(absDir, profileLockFile))
	}
}

func createExclusiveLockFile(lockPath, ownerID string) error {
	f, err := os.OpenFile(lockPath, os.O_CREATE|os.O_EXCL|os.O_WRONLY, profileLockPerm)
	if err != nil {
		return err
	}
	_, writeErr := fmt.Fprintf(f, "pid=%d\nowner=%s\n", os.Getpid(), ownerID)
	closeErr := f.Close()
	if writeErr != nil {
		_ = os.Remove(lockPath)
		return writeErr
	}
	if closeErr != nil {
		_ = os.Remove(lockPath)
		return closeErr
	}
	return nil
}

func isStaleLockFile(lockPath string) bool {
	raw, err := os.ReadFile(lockPath)
	if err != nil {
		return false
	}
	for _, line := range strings.Split(string(raw), "\n") {
		if strings.HasPrefix(line, "pid=") {
			pidStr := strings.TrimSpace(strings.TrimPrefix(line, "pid="))
			pid, parseErr := strconv.Atoi(pidStr)
			if parseErr != nil {
				return true
			}
			return isLockFileOwnerDead(pid)
		}
	}
	return false
}

func defaultProfileRootDir() (string, error) {
	if home, err := os.UserHomeDir(); err == nil && strings.TrimSpace(home) != "" {
		return filepath.Join(home, ".hugo", "browser", "profiles"), nil
	}
	if cache, err := os.UserCacheDir(); err == nil && strings.TrimSpace(cache) != "" {
		return filepath.Join(cache, "hugo", "browser", "profiles"), nil
	}
	return "", fmt.Errorf("%w: unable to determine persistent profile root directory", ports.ErrInvalidInput)
}

func isStrictSubpath(root, target string) bool {
	rel, err := filepath.Rel(root, target)
	if err != nil {
		return false
	}
	if rel == "." || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return false
	}
	return true
}

// rejectSymlinkComponents ensures no existing directory or leaf component
// beneath root is a symbolic link (blocking both escape and cross-tenant
// in-root symlink attacks).
func rejectSymlinkComponents(root, target string) error {
	rel, err := filepath.Rel(root, target)
	if err != nil {
		return ports.ErrPathEscape
	}
	cur := root
	for _, seg := range strings.Split(rel, string(filepath.Separator)) {
		if seg == "" || seg == "." {
			continue
		}
		if seg == ".." {
			return ports.ErrPathEscape
		}
		cur = filepath.Join(cur, seg)
		info, statErr := os.Lstat(cur)
		if statErr != nil {
			if errors.Is(statErr, os.ErrNotExist) {
				return nil
			}
			return ports.ErrPathEscape
		}
		if info.Mode()&os.ModeSymlink != 0 {
			return ports.ErrPathEscape
		}
	}
	return nil
}

func evalSymlinksWithMissingTail(target string) (string, error) {
	cur := filepath.Clean(target)
	var tail []string
	for {
		if resolved, err := filepath.EvalSymlinks(cur); err == nil {
			for i := len(tail) - 1; i >= 0; i-- {
				resolved = filepath.Join(resolved, tail[i])
			}
			return filepath.Clean(resolved), nil
		} else if !errors.Is(err, os.ErrNotExist) {
			return "", err
		}
		parent := filepath.Dir(cur)
		if parent == cur {
			return "", os.ErrNotExist
		}
		tail = append(tail, filepath.Base(cur))
		cur = parent
	}
}
