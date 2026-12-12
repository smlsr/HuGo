package extract

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"unicode"

	"github.com/chromedp/cdproto/dom"
	"github.com/chromedp/cdproto/target"
	"github.com/chromedp/chromedp"
	"go.opentelemetry.io/otel/codes"

	"github.com/hugo-ai/hugo/internal/browser/actions"
	"github.com/hugo-ai/hugo/internal/browser/session"
	"github.com/hugo-ai/hugo/internal/browser/snapshot"
	"github.com/hugo-ai/hugo/pkg/ports"
)

// TabController is the tab-management subset of *session.Session used by
// browser_tabs when driving a chromedp session directly.
type TabController interface {
	ID() string
	Tabs() []session.TabInfo
	NewTab(ctx context.Context, rawURL string) (session.TabInfo, error)
	SwitchTab(ctx context.Context, tabID target.ID) (session.TabInfo, error)
	CloseTab(ctx context.Context, tabID target.ID) error
}

var _ TabController = (*session.Session)(nil)

// BrowserTabController is an optional extension interface that a
// ports.BrowserSession may implement to support new/switch/close tab actions
// beyond read-only Tabs(ctx).
type BrowserTabController interface {
	NewTab(ctx context.Context, rawURL string) (ports.BrowserTab, error)
	SwitchTab(ctx context.Context, tabID string) (ports.BrowserTab, error)
	CloseTab(ctx context.Context, tabID string) error
}

// UploadRequest configures browser_upload(ref, paths).
type UploadRequest struct {
	Ref   string   `json:"ref"`
	Paths []string `json:"paths"`
}

// UploadResult describes a completed workspace-confined browser_upload call.
type UploadResult struct {
	OK             bool                     `json:"ok"`
	Action         string                   `json:"action"`
	URL            string                   `json:"url,omitempty"`
	Ref            string                   `json:"ref"`
	BackendKind    ports.BrowserBackendKind `json:"browser_backend,omitempty"`
	Tier           ports.BrowserTier        `json:"browser_tier,omitempty"`
	RoutingMode    ports.BrowserRoutingMode `json:"routing_mode,omitempty"`
	ActionKind     ports.ActionKind         `json:"action_kind,omitempty"`
	AuditID        string                   `json:"audit_id,omitempty"`
	WorkspacePaths []string                 `json:"workspace_paths"`
	Summary        string                   `json:"summary"`
	Tainted        bool                     `json:"tainted"`
}

// DownloadRequest configures browser_download(ref?, dest_path?, filename?).
type DownloadRequest struct {
	Ref      string `json:"ref,omitempty"`
	DestPath string `json:"dest_path,omitempty"`
	Filename string `json:"filename,omitempty"`
}

// DownloadResult describes a completed workspace-confined browser_download call.
type DownloadResult struct {
	OK            bool                     `json:"ok"`
	Action        string                   `json:"action"`
	URL           string                   `json:"url,omitempty"`
	Ref           string                   `json:"ref,omitempty"`
	BackendKind   ports.BrowserBackendKind `json:"browser_backend,omitempty"`
	Tier          ports.BrowserTier        `json:"browser_tier,omitempty"`
	RoutingMode   ports.BrowserRoutingMode `json:"routing_mode,omitempty"`
	ActionKind    ports.ActionKind         `json:"action_kind,omitempty"`
	AuditID       string                   `json:"audit_id,omitempty"`
	Filename      string                   `json:"filename"`
	WorkspacePath string                   `json:"workspace_path"`
	Path          string                   `json:"path"`
	Size          int64                    `json:"size"`
	MIMEType      string                   `json:"mime_type,omitempty"`
	Summary       string                   `json:"summary"`
	Tainted       bool                     `json:"tainted"`
}

// TabsRequest configures browser_tabs(action?, tab_id?, url?).
// Action defaults to "list". Supported actions: "list", "new", "switch", "close".
type TabsRequest struct {
	Action string `json:"action,omitempty"`
	TabID  string `json:"tab_id,omitempty"`
	URL    string `json:"url,omitempty"`
}

// TabsResult describes the sanitized visible/consented tabs returned by browser_tabs.
type TabsResult struct {
	OK          bool                     `json:"ok"`
	Action      string                   `json:"action"`
	Operation   string                   `json:"operation"`
	BackendKind ports.BrowserBackendKind `json:"browser_backend,omitempty"`
	Tier        ports.BrowserTier        `json:"browser_tier,omitempty"`
	RoutingMode ports.BrowserRoutingMode `json:"routing_mode,omitempty"`
	ActionKind  ports.ActionKind         `json:"action_kind,omitempty"`
	AuditID     string                   `json:"audit_id,omitempty"`
	ActiveTabID string                   `json:"active_tab_id,omitempty"`
	Tabs        []ports.BrowserTab       `json:"tabs"`
	Summary     string                   `json:"summary"`
	Tainted     bool                     `json:"tainted"`
}

// --- Strict workspace path confinement ---

// ConfineWorkspaceRoot validates and canonicalizes workspaceRoot, ensuring it
// exists and is a directory. Any empty, NUL-containing, missing, or
// non-directory root fails closed.
func ConfineWorkspaceRoot(workspaceRoot string) (string, error) {
	trimmed := strings.TrimSpace(workspaceRoot)
	if trimmed == "" {
		return "", ErrWorkspaceNotConfigured
	}
	if strings.ContainsRune(trimmed, '\x00') {
		return "", fmt.Errorf("%w: workspace root contains NUL byte", ErrPathEscape)
	}
	absRoot, err := filepath.Abs(trimmed)
	if err != nil {
		return "", fmt.Errorf("%w: resolve workspace root: %v", ErrPathEscape, err)
	}
	realRoot, err := filepath.EvalSymlinks(absRoot)
	if err != nil {
		return "", fmt.Errorf("%w: workspace root unavailable: %v", ErrPathEscape, err)
	}
	fi, err := os.Stat(realRoot)
	if err != nil {
		return "", fmt.Errorf("%w: stat workspace root: %v", ErrPathEscape, err)
	}
	if !fi.IsDir() {
		return "", fmt.Errorf("%w: workspace root is not a directory", ErrPathEscape)
	}
	return filepath.Clean(realRoot), nil
}

// ConfineUploadPath strictly confines rawPath inside workspaceRoot for
// browser_upload, rejecting empty/whitespace paths, NUL/control characters,
// backslashes, Windows drive prefixes, `..` traversal, absolute paths outside
// workspaceRoot, workspaceRoot itself, symlinks resolving outside workspaceRoot,
// dangling symlinks, and non-regular files (directories, FIFOs, devices).
//
// Returns the canonical absolute path inside workspaceRoot and the slash-clean
// workspace-relative path.
func ConfineUploadPath(workspaceRoot, rawPath string) (absPath string, relPath string, err error) {
	realRoot, err := ConfineWorkspaceRoot(workspaceRoot)
	if err != nil {
		return "", "", err
	}
	absRoot, _ := filepath.Abs(strings.TrimSpace(workspaceRoot))

	rel, err := normalizeWorkspaceRelativePath(absRoot, realRoot, rawPath)
	if err != nil {
		return "", "", err
	}

	root, err := os.OpenRoot(realRoot)
	if err != nil {
		return "", "", fmt.Errorf("%w: open workspace root: %v", ErrPathEscape, err)
	}
	defer func() { _ = root.Close() }()

	// Inspect every path component with Lstat so symlinks escaping realRoot or
	// dangling symlinks fail with ErrPathEscape rather than a generic open error.
	if err := verifyComponentsConfined(root, realRoot, rel, true); err != nil {
		return "", "", err
	}

	f, err := root.Open(rel)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return "", "", fmt.Errorf("upload file %q: %w", rel, os.ErrNotExist)
		}
		return "", "", fmt.Errorf("%w: open %q inside workspace: %v", ErrPathEscape, rel, err)
	}
	defer func() { _ = f.Close() }()

	fi, err := f.Stat()
	if err != nil {
		return "", "", fmt.Errorf("%w: stat %q inside workspace: %v", ErrPathEscape, rel, err)
	}
	if !fi.Mode().IsRegular() {
		return "", "", fmt.Errorf("%w: upload target %q is not a regular file", ErrPathEscape, rel)
	}

	candidateAbs := filepath.Join(realRoot, filepath.FromSlash(rel))
	resolved, err := filepath.EvalSymlinks(candidateAbs)
	if err != nil {
		return "", "", fmt.Errorf("%w: resolve upload path %q: %v", ErrPathEscape, rel, err)
	}
	if !isStrictlyWithinDir(resolved, realRoot) {
		return "", "", fmt.Errorf("%w: upload path %q resolves outside workspace", ErrPathEscape, rel)
	}
	relClean, err := filepath.Rel(realRoot, resolved)
	if err != nil || relClean == "." || relClean == ".." || strings.HasPrefix(relClean, ".."+string(filepath.Separator)) {
		return "", "", fmt.Errorf("%w: upload path %q escapes workspace", ErrPathEscape, rel)
	}
	return resolved, filepath.ToSlash(relClean), nil
}

// ConfineDownloadPath strictly confines a download destination inside
// workspaceRoot, creating any missing subdirectories inside workspaceRoot via
// kernel-confined os.OpenRoot.MkdirAll.
//
// When destPath is empty, the destination defaults to
// `<workspaceRoot>/downloads/<sanitized-filename>`.
func ConfineDownloadPath(workspaceRoot, destPath, fallbackFilename string) (absPath string, relPath string, err error) {
	return planDownloadPath(workspaceRoot, destPath, fallbackFilename, true)
}

func planDownloadPath(workspaceRoot, destPath, fallbackFilename string, createParents bool) (absPath string, relPath string, err error) {
	realRoot, err := ConfineWorkspaceRoot(workspaceRoot)
	if err != nil {
		return "", "", err
	}
	absRoot, _ := filepath.Abs(strings.TrimSpace(workspaceRoot))

	rawDest := strings.TrimSpace(destPath)
	var rel string
	if rawDest == "" {
		safeName := SanitizeDownloadFilename(fallbackFilename)
		rel = path.Join(DefaultDownloadsSubdir, safeName)
	} else {
		rel, err = normalizeWorkspaceRelativePath(absRoot, realRoot, rawDest)
		if err != nil {
			return "", "", err
		}
	}

	root, err := os.OpenRoot(realRoot)
	if err != nil {
		return "", "", fmt.Errorf("%w: open workspace root: %v", ErrPathEscape, err)
	}
	defer func() { _ = root.Close() }()

	if err := verifyComponentsConfined(root, realRoot, rel, false); err != nil {
		return "", "", err
	}

	// If the target already exists inside workspace and is a directory, place the
	// sanitized fallback filename inside it instead of trying to overwrite a dir.
	if fi, statErr := root.Lstat(rel); statErr == nil {
		if fi.Mode()&os.ModeSymlink != 0 {
			return "", "", fmt.Errorf("%w: download destination %q is a symlink", ErrPathEscape, rel)
		}
		if fi.IsDir() {
			rel = path.Join(rel, SanitizeDownloadFilename(fallbackFilename))
			if err := verifyComponentsConfined(root, realRoot, rel, false); err != nil {
				return "", "", err
			}
		}
	}

	parentRel := path.Dir(rel)
	if !createParents {
		// Non-mutating validation: verify deepest existing ancestor stays inside realRoot
		// without creating any directories prior to policy/approval/audit checks.
		if err := verifyExistingAncestorWithinRoot(realRoot, parentRel); err != nil {
			return "", "", err
		}
		plannedAbs := filepath.Join(realRoot, filepath.FromSlash(rel))
		if !isStrictlyWithinDir(plannedAbs, realRoot) {
			return "", "", fmt.Errorf("%w: download destination escapes workspace", ErrPathEscape)
		}
		return plannedAbs, rel, nil
	}

	if parentRel != "." && parentRel != "" {
		if err := root.MkdirAll(parentRel, 0o750); err != nil {
			return "", "", fmt.Errorf("%w: create download directory %q: %v", ErrPathEscape, parentRel, err)
		}
	}

	resolvedParent, err := filepath.EvalSymlinks(filepath.Join(realRoot, filepath.FromSlash(parentRel)))
	if err != nil {
		return "", "", fmt.Errorf("%w: resolve download parent directory: %v", ErrPathEscape, err)
	}
	if !isWithinOrEqualDir(resolvedParent, realRoot) {
		return "", "", fmt.Errorf("%w: download parent directory escapes workspace", ErrPathEscape)
	}

	finalAbs := filepath.Join(resolvedParent, path.Base(rel))
	if !isStrictlyWithinDir(finalAbs, realRoot) {
		return "", "", fmt.Errorf("%w: download destination escapes workspace", ErrPathEscape)
	}
	finalRel, err := filepath.Rel(realRoot, finalAbs)
	if err != nil || finalRel == "." || finalRel == ".." || strings.HasPrefix(finalRel, ".."+string(filepath.Separator)) {
		return "", "", fmt.Errorf("%w: download destination escapes workspace", ErrPathEscape)
	}
	return finalAbs, filepath.ToSlash(finalRel), nil
}

func verifyExistingAncestorWithinRoot(realRoot, parentRel string) error {
	if parentRel == "." || parentRel == "" {
		return nil
	}
	cur := parentRel
	for cur != "." && cur != "" && cur != "/" {
		cand := filepath.Join(realRoot, filepath.FromSlash(cur))
		if _, err := os.Lstat(cand); err == nil {
			resolved, evalErr := filepath.EvalSymlinks(cand)
			if evalErr != nil {
				return fmt.Errorf("%w: resolve download ancestor directory %q: %v", ErrPathEscape, cur, evalErr)
			}
			if !isWithinOrEqualDir(resolved, realRoot) {
				return fmt.Errorf("%w: download ancestor directory %q escapes workspace", ErrPathEscape, cur)
			}
			return nil
		}
		next := path.Dir(cur)
		if next == cur {
			break
		}
		cur = next
	}
	return nil
}

// WriteWorkspaceFile writes data safely into relPath inside workspaceRoot
// through os.OpenRoot, rejecting symlinks, traversal, and oversized payloads.
func WriteWorkspaceFile(workspaceRoot, relPath string, data []byte, maxBytes int64) (string, int64, error) {
	if maxBytes > 0 && int64(len(data)) > maxBytes {
		return "", 0, fmt.Errorf("%w: download payload (%d bytes) exceeds limit (%d bytes)", ports.ErrInvalidInput, len(data), maxBytes)
	}
	absPath, rel, err := ConfineDownloadPath(workspaceRoot, relPath, path.Base(relPath))
	if err != nil {
		return "", 0, err
	}
	realRoot, err := ConfineWorkspaceRoot(workspaceRoot)
	if err != nil {
		return "", 0, err
	}
	root, err := os.OpenRoot(realRoot)
	if err != nil {
		return "", 0, fmt.Errorf("%w: open workspace root: %v", ErrPathEscape, err)
	}
	defer func() { _ = root.Close() }()

	if fi, statErr := root.Lstat(rel); statErr == nil {
		if fi.Mode()&os.ModeSymlink != 0 || fi.IsDir() {
			return "", 0, fmt.Errorf("%w: refusing to overwrite symlink or directory %q", ErrPathEscape, rel)
		}
	}

	f, err := root.OpenFile(rel, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o600)
	if err != nil {
		return "", 0, fmt.Errorf("%w: open destination %q: %v", ErrPathEscape, rel, err)
	}
	n, writeErr := f.Write(data)
	closeErr := f.Close()
	if writeErr != nil {
		return "", 0, writeErr
	}
	if closeErr != nil {
		return "", 0, closeErr
	}
	return absPath, int64(n), nil
}

// SanitizeDownloadFilename returns a safe single path segment for a downloaded
// file, stripping directory prefixes, traversal, control chars, and NUL bytes.
func SanitizeDownloadFilename(raw string) string {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" || strings.ContainsRune(trimmed, '\x00') {
		return "download.bin"
	}
	trimmed = strings.ReplaceAll(trimmed, "\\", "/")
	base := path.Base(trimmed)
	if base == "" || base == "." || base == ".." || base == "/" {
		return "download.bin"
	}
	var b strings.Builder
	b.Grow(len(base))
	for _, r := range base {
		switch {
		case r < 0x20 || r == 0x7f || r == '/' || r == '\\' || r == ':':
			b.WriteByte('_')
		default:
			b.WriteRune(r)
		}
	}
	out := strings.Trim(strings.TrimSpace(b.String()), ".")
	if out == "" || out == "." || out == ".." {
		return "download.bin"
	}
	return out
}

func normalizeWorkspaceRelativePath(absRoot, realRoot, raw string) (string, error) {
	if raw == "" {
		return "", fmt.Errorf("%w: empty path", ErrPathEscape)
	}
	for _, r := range raw {
		if r == '\x00' || r < 0x20 || r == 0x7f {
			return "", fmt.Errorf("%w: path contains forbidden control or NUL character", ErrPathEscape)
		}
		if r == '\\' {
			return "", fmt.Errorf("%w: backslashes are not allowed in workspace path", ErrPathEscape)
		}
	}
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return "", fmt.Errorf("%w: empty path", ErrPathEscape)
	}
	// Reject Windows drive-letter prefixes such as "C:/..." or "C:foo".
	if len(trimmed) >= 2 && unicode.IsLetter(rune(trimmed[0])) && trimmed[1] == ':' {
		return "", fmt.Errorf("%w: drive-prefixed path is not allowed", ErrPathEscape)
	}

	var relCandidate string
	if strings.HasPrefix(trimmed, "/") {
		// Reject any `..` segment in an absolute path before prefix comparison.
		for _, seg := range strings.Split(trimmed, "/") {
			if seg == ".." {
				return "", fmt.Errorf("%w: path traversal segment in absolute path", ErrPathEscape)
			}
		}
		cleanAbs := filepath.Clean(trimmed)
		rootCandidates := workspaceRootAliases(absRoot, realRoot)
		matched := false
		for _, base := range rootCandidates {
			if isStrictlyWithinDir(cleanAbs, base) {
				rel, err := filepath.Rel(base, cleanAbs)
				if err != nil {
					return "", fmt.Errorf("%w: absolute path outside workspace", ErrPathEscape)
				}
				relCandidate = filepath.ToSlash(rel)
				matched = true
				break
			}
		}
		if !matched {
			return "", fmt.Errorf("%w: absolute path %q is outside workspace", ErrPathEscape, trimmed)
		}
	} else {
		relCandidate = trimmed
	}

	// Reject any `..` segment outright so symlink + `..` tricks cannot occur.
	parts := strings.Split(relCandidate, "/")
	cleanParts := make([]string, 0, len(parts))
	for _, seg := range parts {
		switch seg {
		case "", ".":
			continue
		case "..":
			return "", fmt.Errorf("%w: path traversal segment '..' is forbidden", ErrPathEscape)
		default:
			cleanParts = append(cleanParts, seg)
		}
	}
	if len(cleanParts) == 0 {
		return "", fmt.Errorf("%w: cannot target workspace root directly", ErrPathEscape)
	}
	return strings.Join(cleanParts, "/"), nil
}

func verifyComponentsConfined(root *os.Root, realRoot, rel string, mustExist bool) error {
	parts := strings.Split(rel, "/")
	cur := ""
	for i, seg := range parts {
		if cur == "" {
			cur = seg
		} else {
			cur = cur + "/" + seg
		}
		fi, err := root.Lstat(cur)
		if err != nil {
			if errors.Is(err, os.ErrNotExist) {
				if mustExist {
					// If an intermediate or final component is missing, let final Open
					// report os.ErrNotExist only if no earlier symlink escaped.
					return nil
				}
				return nil
			}
			return fmt.Errorf("%w: inspect %q inside workspace: %v", ErrPathEscape, cur, err)
		}
		if fi.Mode()&os.ModeSymlink != 0 {
			candidateAbs := filepath.Join(realRoot, filepath.FromSlash(cur))
			resolved, evalErr := filepath.EvalSymlinks(candidateAbs)
			if evalErr != nil {
				return fmt.Errorf("%w: dangling or unresolvable symlink %q inside workspace", ErrPathEscape, cur)
			}
			if !isStrictlyWithinDir(resolved, realRoot) {
				return fmt.Errorf("%w: symlink %q escapes workspace", ErrPathEscape, cur)
			}
			// For downloads (writes), refuse writing through a symlink target even
			// if it points inside workspace so bots cannot redirect overwrites.
			if !mustExist && i == len(parts)-1 {
				return fmt.Errorf("%w: download target %q must not be a symlink", ErrPathEscape, cur)
			}
		}
	}
	return nil
}

func isStrictlyWithinDir(candidate, dir string) bool {
	c := filepath.Clean(candidate)
	d := filepath.Clean(dir)
	if c == d {
		return false
	}
	if d == string(filepath.Separator) {
		return strings.HasPrefix(c, d)
	}
	return strings.HasPrefix(c, d+string(filepath.Separator))
}

func isWithinOrEqualDir(candidate, dir string) bool {
	c := filepath.Clean(candidate)
	d := filepath.Clean(dir)
	if c == d {
		return true
	}
	return isStrictlyWithinDir(c, d)
}

func workspaceRootAliases(absRoot, realRoot string) []string {
	var out []string
	add := func(p string) {
		c := filepath.Clean(strings.TrimSpace(p))
		if c != "" && c != "." && !slices.Contains(out, c) {
			out = append(out, c)
		}
	}
	add(realRoot)
	if absRoot != "" {
		add(absRoot)
		// Handle symlinked ancestors of the configured root (e.g. /var -> /private/var
		// on macOS combined with a symlinked workspace root).
		if evalParent, err := filepath.EvalSymlinks(filepath.Dir(absRoot)); err == nil && evalParent != "" {
			add(filepath.Join(evalParent, filepath.Base(absRoot)))
		}
	}
	return out
}

func (s *Service) effectiveWorkspaceRoot(target Target) string {
	if trimmed := strings.TrimSpace(target.WorkspaceRoot); trimmed != "" {
		return trimmed
	}
	return s.workspaceRoot
}

// --- browser_upload ---

// Upload runs `browser_upload(ref, paths)` with strict workspace confinement
// BEFORE opening any browser session or dispatching, fail-closed policy.Decide
// + pre-dispatch audit, live ref validation, taint propagation, and structured
// `brw.brw_extract` logging.
func (s *Service) Upload(ctx context.Context, target Target, req UploadRequest) (UploadResult, error) {
	ctx, span := s.tracer.Start(ctx, "browser.extract.upload")
	defer span.End()

	if err := ctx.Err(); err != nil {
		return UploadResult{}, err
	}
	if len(req.Paths) == 0 {
		return UploadResult{}, fmt.Errorf("%w: at least one upload path is required", ports.ErrInvalidInput)
	}

	if err := s.requirePolicyAndAudit(); err != nil {
		s.recordPolicyMetric(ctx, ports.ActionKindChange, ports.PolicyOutcomeDeny, "fail_closed")
		s.emitLog(ctx, target, ToolBrowserUpload, routeContext{}, ports.ActionKindChange, "denied")
		s.recordToolMetric(ctx, "denied")
		return UploadResult{}, err
	}

	// Enforce workspace confinement strictly BEFORE ref resolution, session open,
	// or any browser call (AC-2). PolicyModeFull can never override confinement.
	workspaceRoot := s.effectiveWorkspaceRoot(target)
	confinedAbs := make([]string, 0, len(req.Paths))
	confinedRel := make([]string, 0, len(req.Paths))
	for _, rawP := range req.Paths {
		absP, relP, err := ConfineUploadPath(workspaceRoot, rawP)
		if err != nil {
			if errors.Is(err, ErrPathEscape) {
				pageInfo := actions.BuildPageInfo(target.CurrentURL, nil, "", nil, false)
				callArgs, _ := json.Marshal(map[string]any{
					"ref":        snapshot.NormalizeRef(req.Ref),
					"file_count": len(req.Paths),
				})
				call := ports.ToolCall{ID: target.CallID, Name: ToolBrowserUpload, Arguments: callArgs}
				s.recordPathEscapeRefusal(ctx, target, ToolBrowserUpload, pageInfo, call)
			} else {
				s.emitLog(ctx, target, ToolBrowserUpload, fallbackRouteMeta(target), ports.ActionKindChange, "error")
				s.recordToolMetric(ctx, "error")
			}
			return UploadResult{}, err
		}
		confinedAbs = append(confinedAbs, absP)
		confinedRel = append(confinedRel, relP)
	}

	initialURL := strings.TrimSpace(target.CurrentURL)
	if initialURL != "" && isBlockedBrowserURL(initialURL) {
		rm := fallbackRouteMeta(target)
		blockedInfo := actions.BuildPageInfo(initialURL, nil, "", nil, false)
		callArgs, _ := json.Marshal(map[string]any{
			"ref":             snapshot.NormalizeRef(req.Ref),
			"workspace_paths": confinedRel,
		})
		call := ports.ToolCall{ID: target.CallID, Name: ToolBrowserUpload, Arguments: callArgs}
		ann := &ports.ToolAnnotations{ReadOnlyHint: false, OpenWorldHint: boolPtr(true)}
		_, _, _ = s.recordBlockedSite(ctx, target, rm, blockedInfo, call, ann)
		s.emitLog(ctx, target, ToolBrowserUpload, rm, blockedInfo.Classify(call, ann), "blocked")
		s.recordToolMetric(ctx, "blocked")
		return UploadResult{}, ErrSiteBlocked
	}

	plan, err := s.planExecutionTarget(ctx, target, initialURL)
	if err != nil {
		if errors.Is(err, ports.ErrSiteBlocked) {
			blockedURL := firstNonEmpty(plan.resolvedURL, initialURL)
			blockedInfo := actions.BuildPageInfo(blockedURL, nil, "", nil, false)
			callArgs, _ := json.Marshal(map[string]any{
				"ref":             snapshot.NormalizeRef(req.Ref),
				"workspace_paths": confinedRel,
			})
			call := ports.ToolCall{ID: target.CallID, Name: ToolBrowserUpload, Arguments: callArgs}
			ann := &ports.ToolAnnotations{ReadOnlyHint: false, OpenWorldHint: boolPtr(true)}
			_, _, _ = s.recordBlockedSite(ctx, target, plan.routeMeta, blockedInfo, call, ann)
			s.emitLog(ctx, target, ToolBrowserUpload, plan.routeMeta, blockedInfo.Classify(call, ann), "blocked")
			s.recordToolMetric(ctx, "blocked")
			return UploadResult{}, ErrSiteBlocked
		}
		s.emitLog(ctx, target, ToolBrowserUpload, plan.routeMeta, ports.ActionKindChange, "error")
		s.recordToolMetric(ctx, "error")
		return UploadResult{}, err
	}
	routeMeta := plan.routeMeta
	browserID := plan.refBrowserID
	if plan.resolvedURL != "" && (initialURL == "" || isAboutBlank(initialURL)) {
		initialURL = plan.resolvedURL
	}

	refTarget, err := s.snapshots.ResolveRef(browserID, req.Ref)
	if err != nil {
		s.emitLog(ctx, target, ToolBrowserUpload, routeMeta, ports.ActionKindChange, "stale_ref")
		s.recordToolMetric(ctx, "stale_ref")
		return UploadResult{}, err
	}

	pageInfo := actions.BuildPageInfo(initialURL, &refTarget, "", nil, false)
	callArgs, _ := json.Marshal(map[string]any{
		"ref":             refTarget.Ref,
		"workspace_paths": confinedRel,
	})
	call := ports.ToolCall{
		ID:        target.CallID,
		Name:      ToolBrowserUpload,
		Arguments: callArgs,
	}
	ann := &ports.ToolAnnotations{ReadOnlyHint: false, OpenWorldHint: boolPtr(true)}

	decision, auditID, err := s.authorizeAndAudit(ctx, target, routeMeta, pageInfo, call, ann, false)
	if err != nil {
		s.emitLog(ctx, target, ToolBrowserUpload, routeMeta, decision.Kind, outcomeLabel(err))
		s.recordToolMetric(ctx, outcomeLabel(err))
		return UploadResult{}, err
	}

	sess, cdpRunner, routeMeta, _, acqErr := s.acquireExecutionTarget(ctx, target, plan, initialURL)
	if acqErr != nil {
		s.emitLog(ctx, target, ToolBrowserUpload, routeMeta, decision.Kind, "error")
		s.recordToolMetric(ctx, "error")
		return UploadResult{}, s.scrubError(acqErr)
	}

	callCtx, cancel := s.deriveTimeout(ctx)
	defer cancel()

	switch {
	case sess != nil:
		dispatchRef := refTarget.Ref
		if strings.TrimSpace(refTarget.NativeRef) != "" {
			dispatchRef = refTarget.NativeRef
		}
		if upErr := sess.Upload(callCtx, ports.BrowserUploadRequest{
			Ref:   dispatchRef,
			Paths: slices.Clone(confinedAbs),
		}); upErr != nil {
			if errors.Is(upErr, ports.ErrUnknownElementRef) {
				s.emitLog(ctx, target, ToolBrowserUpload, routeMeta, decision.Kind, "stale_ref")
				s.recordToolMetric(ctx, "stale_ref")
				return UploadResult{}, &snapshot.StaleRefError{
					Code:    snapshot.StaleRefCode,
					Ref:     refTarget.Ref,
					Reason:  "unknown",
					Message: fmt.Sprintf("%s: element [%s] is no longer present; call browser_snapshot to refresh element refs", snapshot.StaleRefCode, refTarget.Ref),
				}
			}
			s.emitLog(ctx, target, ToolBrowserUpload, routeMeta, decision.Kind, "error")
			s.recordToolMetric(ctx, "error")
			return UploadResult{}, s.scrubError(upErr)
		}

	case cdpRunner != nil:
		if upErr := cdpSetFileInputFiles(callCtx, cdpRunner, refTarget, confinedAbs); upErr != nil {
			if snapshot.IsStaleRef(upErr) {
				s.emitLog(ctx, target, ToolBrowserUpload, routeMeta, decision.Kind, "stale_ref")
				s.recordToolMetric(ctx, "stale_ref")
				return UploadResult{}, upErr
			}
			s.emitLog(ctx, target, ToolBrowserUpload, routeMeta, decision.Kind, "error")
			s.recordToolMetric(ctx, "error")
			return UploadResult{}, s.scrubError(upErr)
		}

	default:
		return UploadResult{}, ErrNoBrowserTarget
	}

	s.recordBrowserTaint(target, routeMeta.backendKind, ToolBrowserUpload)

	res := UploadResult{
		OK:             true,
		Action:         ToolBrowserUpload,
		URL:            pageInfo.URL,
		Ref:            refTarget.Ref,
		BackendKind:    routeMeta.backendKind,
		Tier:           routeMeta.tier,
		RoutingMode:    routeMeta.routingMode,
		ActionKind:     decision.Kind,
		AuditID:        auditID,
		WorkspacePaths: confinedRel,
		Summary:        fmt.Sprintf("Uploaded %d workspace file(s) to [%s]", len(confinedRel), refTarget.Ref),
		Tainted:        true,
	}
	span.SetStatus(codes.Ok, "ok")
	s.emitLog(ctx, target, ToolBrowserUpload, routeMeta, decision.Kind, "ok", slog.Int("file_count", len(confinedRel)))
	s.recordToolMetric(ctx, "ok")
	return res, nil
}

func cdpSetFileInputFiles(ctx context.Context, runner snapshot.CDPRunner, rt snapshot.RefTarget, paths []string) error {
	if rt.BackendNodeID <= 0 {
		return &snapshot.StaleRefError{
			Code:    snapshot.StaleRefCode,
			Ref:     rt.Ref,
			Reason:  "missing_backend_node_id",
			Message: fmt.Sprintf("%s: element [%s] has no live CDP node id; call browser_snapshot to refresh element refs", snapshot.StaleRefCode, rt.Ref),
		}
	}
	err := runner.RunContext(ctx, chromedp.Func(func(tCtx context.Context, _ *chromedp.Target) error {
		_, _ = chromedp.Call(tCtx, dom.Enable, dom.EnableParams{})
		if _, sErr := chromedp.Call(tCtx, dom.SetFileInputFiles, dom.SetFileInputFilesParams{
			Files:         slices.Clone(paths),
			BackendNodeID: rt.BackendNodeID,
		}); sErr != nil {
			if isCDPNodeMissingError(sErr) {
				return &snapshot.StaleRefError{
					Code:    snapshot.StaleRefCode,
					Ref:     rt.Ref,
					Reason:  "node_gone",
					Message: fmt.Sprintf("%s: element [%s] is no longer present in the DOM; call browser_snapshot to refresh element refs", snapshot.StaleRefCode, rt.Ref),
				}
			}
			return sErr
		}
		return nil
	}))
	if err != nil && !snapshot.IsStaleRef(err) && isCDPNodeMissingError(err) {
		return &snapshot.StaleRefError{
			Code:    snapshot.StaleRefCode,
			Ref:     rt.Ref,
			Reason:  "node_gone",
			Message: fmt.Sprintf("%s: element [%s] is no longer present in the DOM; call browser_snapshot to refresh element refs", snapshot.StaleRefCode, rt.Ref),
		}
	}
	return err
}

func isCDPNodeMissingError(err error) bool {
	if err == nil {
		return false
	}
	if errors.Is(err, ports.ErrUnknownElementRef) {
		return true
	}
	low := strings.ToLower(err.Error())
	return strings.Contains(low, "could not find node") ||
		strings.Contains(low, "no node with given id") ||
		strings.Contains(low, "node is detached") ||
		strings.Contains(low, "does not belong to the document") ||
		strings.Contains(low, "-32000")
}

// --- browser_download ---

// Download runs `browser_download(ref?, dest_path?, filename?)`, confining the
// destination strictly inside the bot workspace BEFORE dispatch (without
// creating any directories until policy, approval, audit, and session checks
// succeed), enforcing fail-closed policy.Decide + pre-dispatch audit, verifying
// that the resulting file actually lands strictly within the workspace root
// (moving from DownloadStagingDir when configured, and rejecting any unexpected
// outside-workspace or missing path), and recording browser taint.
func (s *Service) Download(ctx context.Context, target Target, req DownloadRequest) (DownloadResult, error) {
	ctx, span := s.tracer.Start(ctx, "browser.extract.download")
	defer span.End()

	if err := ctx.Err(); err != nil {
		return DownloadResult{}, err
	}

	if err := s.requirePolicyAndAudit(); err != nil {
		s.recordPolicyMetric(ctx, ports.ActionKindChange, ports.PolicyOutcomeDeny, "fail_closed")
		s.emitLog(ctx, target, ToolBrowserDownload, routeContext{}, ports.ActionKindChange, "denied")
		s.recordToolMetric(ctx, "denied")
		return DownloadResult{}, err
	}

	workspaceRoot := s.effectiveWorkspaceRoot(target)
	realRoot, err := ConfineWorkspaceRoot(workspaceRoot)
	if err != nil {
		pageInfo := actions.BuildPageInfo(target.CurrentURL, nil, "", nil, false)
		callArgs, _ := json.Marshal(map[string]any{"ref": snapshot.NormalizeRef(req.Ref)})
		call := ports.ToolCall{ID: target.CallID, Name: ToolBrowserDownload, Arguments: callArgs}
		s.recordPathEscapeRefusal(ctx, target, ToolBrowserDownload, pageInfo, call)
		return DownloadResult{}, err
	}

	// Non-mutating validation before site/routing/ref/policy/audit checks:
	// NEVER create workspace subdirectories before policy + approval + audit succeed.
	fallbackName := firstNonEmpty(req.Filename, "download.bin")
	_, destRel, err := planDownloadPath(workspaceRoot, req.DestPath, fallbackName, false)
	if err != nil {
		if errors.Is(err, ErrPathEscape) {
			pageInfo := actions.BuildPageInfo(target.CurrentURL, nil, "", nil, false)
			callArgs, _ := json.Marshal(map[string]any{
				"ref":       snapshot.NormalizeRef(req.Ref),
				"dest_path": strings.TrimSpace(req.DestPath),
			})
			call := ports.ToolCall{ID: target.CallID, Name: ToolBrowserDownload, Arguments: callArgs}
			s.recordPathEscapeRefusal(ctx, target, ToolBrowserDownload, pageInfo, call)
		} else {
			s.emitLog(ctx, target, ToolBrowserDownload, fallbackRouteMeta(target), ports.ActionKindChange, "error")
			s.recordToolMetric(ctx, "error")
		}
		return DownloadResult{}, err
	}

	initialURL := strings.TrimSpace(target.CurrentURL)
	if initialURL != "" && isBlockedBrowserURL(initialURL) {
		rm := fallbackRouteMeta(target)
		blockedInfo := actions.BuildPageInfo(initialURL, nil, "", nil, false)
		callArgs, _ := json.Marshal(map[string]any{
			"ref":            snapshot.NormalizeRef(req.Ref),
			"workspace_path": destRel,
		})
		call := ports.ToolCall{ID: target.CallID, Name: ToolBrowserDownload, Arguments: callArgs}
		ann := &ports.ToolAnnotations{ReadOnlyHint: false, OpenWorldHint: boolPtr(true)}
		_, _, _ = s.recordBlockedSite(ctx, target, rm, blockedInfo, call, ann)
		s.emitLog(ctx, target, ToolBrowserDownload, rm, blockedInfo.Classify(call, ann), "blocked")
		s.recordToolMetric(ctx, "blocked")
		return DownloadResult{}, ErrSiteBlocked
	}

	plan, err := s.planExecutionTargetWithOptions(ctx, target, initialURL, planOptions{requireBrowserSession: true})
	if err != nil {
		if errors.Is(err, ports.ErrSiteBlocked) {
			blockedURL := firstNonEmpty(plan.resolvedURL, initialURL)
			blockedInfo := actions.BuildPageInfo(blockedURL, nil, "", nil, false)
			callArgs, _ := json.Marshal(map[string]any{
				"ref":            snapshot.NormalizeRef(req.Ref),
				"workspace_path": destRel,
			})
			call := ports.ToolCall{ID: target.CallID, Name: ToolBrowserDownload, Arguments: callArgs}
			ann := &ports.ToolAnnotations{ReadOnlyHint: false, OpenWorldHint: boolPtr(true)}
			_, _, _ = s.recordBlockedSite(ctx, target, plan.routeMeta, blockedInfo, call, ann)
			s.emitLog(ctx, target, ToolBrowserDownload, plan.routeMeta, blockedInfo.Classify(call, ann), "blocked")
			s.recordToolMetric(ctx, "blocked")
			return DownloadResult{}, ErrSiteBlocked
		}
		s.emitLog(ctx, target, ToolBrowserDownload, plan.routeMeta, ports.ActionKindChange, "error")
		s.recordToolMetric(ctx, "error")
		return DownloadResult{}, err
	}
	routeMeta := plan.routeMeta
	browserID := plan.refBrowserID
	if plan.resolvedURL != "" && (initialURL == "" || isAboutBlank(initialURL)) {
		initialURL = plan.resolvedURL
	}

	// Fail before policy/audit or directory creation when no ports.BrowserSession
	// is available or planned (e.g. a CDP-only target without BrowserSession).
	if plan.sess == nil && !plan.needsOpen {
		s.emitLog(ctx, target, ToolBrowserDownload, routeMeta, ports.ActionKindChange, "error")
		s.recordToolMetric(ctx, "error")
		return DownloadResult{}, fmt.Errorf("%w: browser_download requires a ports.BrowserSession", ports.ErrBackendUnavailable)
	}

	var refPtr *snapshot.RefTarget
	normRef := snapshot.NormalizeRef(req.Ref)
	if normRef != "" {
		rt, refErr := s.snapshots.ResolveRef(browserID, normRef)
		if refErr != nil {
			s.emitLog(ctx, target, ToolBrowserDownload, routeMeta, ports.ActionKindChange, "stale_ref")
			s.recordToolMetric(ctx, "stale_ref")
			return DownloadResult{}, refErr
		}
		refPtr = &rt
	}

	pageInfo := actions.BuildPageInfo(initialURL, refPtr, "", nil, false)
	refOut := ""
	dispatchRef := ""
	if refPtr != nil {
		refOut = refPtr.Ref
		dispatchRef = refPtr.Ref
		if strings.TrimSpace(refPtr.NativeRef) != "" {
			dispatchRef = refPtr.NativeRef
		}
	}
	callArgs, _ := json.Marshal(map[string]any{
		"ref":            refOut,
		"workspace_path": destRel,
	})
	call := ports.ToolCall{
		ID:        target.CallID,
		Name:      ToolBrowserDownload,
		Arguments: callArgs,
	}
	ann := &ports.ToolAnnotations{ReadOnlyHint: false, OpenWorldHint: boolPtr(true)}

	decision, auditID, err := s.authorizeAndAudit(ctx, target, routeMeta, pageInfo, call, ann, false)
	if err != nil {
		s.emitLog(ctx, target, ToolBrowserDownload, routeMeta, decision.Kind, outcomeLabel(err))
		s.recordToolMetric(ctx, outcomeLabel(err))
		return DownloadResult{}, err
	}

	sess, _, routeMeta, _, acqErr := s.acquireExecutionTarget(ctx, target, plan, initialURL)
	if acqErr != nil {
		s.emitLog(ctx, target, ToolBrowserDownload, routeMeta, decision.Kind, "error")
		s.recordToolMetric(ctx, "error")
		return DownloadResult{}, s.scrubError(acqErr)
	}
	if sess == nil {
		s.emitLog(ctx, target, ToolBrowserDownload, routeMeta, decision.Kind, "error")
		s.recordToolMetric(ctx, "error")
		return DownloadResult{}, fmt.Errorf("%w: browser_download requires a ports.BrowserSession", ports.ErrBackendUnavailable)
	}

	// Only create missing workspace parent directories AFTER policy, approval,
	// audit, ref validation, and session acquisition have all succeeded.
	destAbs, destRel, err := ConfineDownloadPath(workspaceRoot, req.DestPath, fallbackName)
	if err != nil {
		s.emitLog(ctx, target, ToolBrowserDownload, routeMeta, decision.Kind, outcomeLabel(err))
		s.recordToolMetric(ctx, outcomeLabel(err))
		return DownloadResult{}, err
	}

	callCtx, cancel := s.deriveTimeout(ctx)
	defer cancel()

	dl, dlErr := sess.Download(callCtx, ports.BrowserDownloadRequest{
		Ref:      dispatchRef,
		DestPath: destAbs,
	})
	if dlErr != nil {
		if errors.Is(dlErr, ports.ErrUnknownElementRef) && refOut != "" {
			s.emitLog(ctx, target, ToolBrowserDownload, routeMeta, decision.Kind, "stale_ref")
			s.recordToolMetric(ctx, "stale_ref")
			return DownloadResult{}, &snapshot.StaleRefError{
				Code:    snapshot.StaleRefCode,
				Ref:     refOut,
				Reason:  "unknown",
				Message: fmt.Sprintf("%s: element [%s] is no longer present; call browser_snapshot to refresh element refs", snapshot.StaleRefCode, refOut),
			}
		}
		s.emitLog(ctx, target, ToolBrowserDownload, routeMeta, decision.Kind, "error")
		s.recordToolMetric(ctx, "error")
		return DownloadResult{}, s.scrubError(dlErr)
	}

	// Verify the returned download path landed inside workspaceRoot (or safely
	// move it from the explicitly configured DownloadStagingDir into destRel).
	finalAbs, finalRel, verifiedSize, verifyErr := s.verifyAndLandDownload(workspaceRoot, realRoot, destAbs, destRel, dl)
	if verifyErr != nil {
		s.emitLog(ctx, target, ToolBrowserDownload, routeMeta, decision.Kind, outcomeLabel(verifyErr))
		s.recordToolMetric(ctx, outcomeLabel(verifyErr))
		return DownloadResult{}, verifyErr
	}

	filename := SanitizeDownloadFilename(firstNonEmpty(dl.Filename, path.Base(finalRel)))
	size := verifiedSize

	s.recordBrowserTaint(target, routeMeta.backendKind, ToolBrowserDownload)

	res := DownloadResult{
		OK:            true,
		Action:        ToolBrowserDownload,
		URL:           pageInfo.URL,
		Ref:           refOut,
		BackendKind:   routeMeta.backendKind,
		Tier:          routeMeta.tier,
		RoutingMode:   routeMeta.routingMode,
		ActionKind:    decision.Kind,
		AuditID:       auditID,
		Filename:      filename,
		WorkspacePath: finalRel,
		Path:          finalAbs,
		Size:          size,
		MIMEType:      strings.TrimSpace(dl.MIMEType),
		Summary:       fmt.Sprintf("Downloaded %s to %s (%d bytes)", filename, finalRel, size),
		Tainted:       true,
	}
	span.SetStatus(codes.Ok, "ok")
	s.emitLog(ctx, target, ToolBrowserDownload, routeMeta, decision.Kind, "ok", slog.Int64("bytes", size))
	s.recordToolMetric(ctx, "ok")
	return res, nil
}

func (s *Service) verifyAndLandDownload(
	workspaceRoot string,
	realRoot string,
	destAbs string,
	destRel string,
	dl ports.BrowserDownloadResult,
) (finalAbs string, finalRel string, diskSize int64, err error) {
	reported := strings.TrimSpace(dl.Path)
	if reported == "" {
		reported = destAbs
	}

	// Reject NUL/control chars, backslashes, drive prefixes, and `..` traversal
	// segments strictly BEFORE any filepath.Clean normalization.
	if err := validateRawReportedPath(reported); err != nil {
		return "", "", -1, err
	}

	// Case 1: Backend reported a path inside the workspace root (configured or canonical).
	if slashRel, matched, matchErr := resolveReportedPathUnderRoot(workspaceRoot, realRoot, reported); matchErr != nil {
		return "", "", -1, matchErr
	} else if matched {
		root, openErr := os.OpenRoot(realRoot)
		if openErr != nil {
			return "", "", -1, fmt.Errorf("%w: open workspace root: %v", ErrPathEscape, openErr)
		}
		defer func() { _ = root.Close() }()

		// Inspect every component inside realRoot BEFORE trusting the file.
		if err := verifyComponentsConfined(root, realRoot, slashRel, false); err != nil {
			return "", "", -1, err
		}

		fi, statErr := root.Lstat(slashRel)
		if statErr != nil {
			if errors.Is(statErr, os.ErrNotExist) {
				return "", "", -1, fmt.Errorf("downloaded file %q not found inside workspace: %w", slashRel, os.ErrNotExist)
			}
			return "", "", -1, fmt.Errorf("%w: verify downloaded file: %v", ErrPathEscape, statErr)
		}
		if fi.Mode()&os.ModeSymlink != 0 {
			return "", "", -1, fmt.Errorf("%w: downloaded file %q is a symlink", ErrPathEscape, slashRel)
		}
		if !fi.Mode().IsRegular() {
			return "", "", -1, fmt.Errorf("%w: downloaded target %q is not a regular file", ErrPathEscape, slashRel)
		}
		if s.maxDownloadBytes > 0 && fi.Size() > s.maxDownloadBytes {
			return "", "", -1, fmt.Errorf("%w: downloaded file exceeds max %d bytes", ports.ErrInvalidInput, s.maxDownloadBytes)
		}
		resolvedFile, evalErr := filepath.EvalSymlinks(filepath.Join(realRoot, filepath.FromSlash(slashRel)))
		if evalErr != nil || !isStrictlyWithinDir(resolvedFile, realRoot) {
			return "", "", -1, fmt.Errorf("%w: downloaded file %q resolves outside workspace", ErrPathEscape, slashRel)
		}
		relOut, relErr := filepath.Rel(realRoot, resolvedFile)
		if relErr != nil || relOut == "." || relOut == ".." || strings.HasPrefix(relOut, ".."+string(filepath.Separator)) {
			return "", "", -1, fmt.Errorf("%w: downloaded file %q escapes workspace", ErrPathEscape, slashRel)
		}
		return resolvedFile, filepath.ToSlash(relOut), fi.Size(), nil
	}

	// Case 2: Backend staged the download inside an explicitly configured
	// DownloadStagingDir (handling symlinked staging roots); copy bytes safely
	// into workspace via os.OpenRoot.
	if s.downloadStagingDir != "" {
		stagingRoot, stageErr := ConfineWorkspaceRoot(s.downloadStagingDir)
		if stageErr == nil {
			srcRel, matched, matchErr := resolveReportedPathUnderRoot(s.downloadStagingDir, stagingRoot, reported)
			if matchErr != nil {
				return "", "", -1, matchErr
			}
			if matched {
				srcAbs, confinedRel, confErr := ConfineUploadPath(stagingRoot, srcRel)
				if confErr != nil {
					if errors.Is(confErr, os.ErrNotExist) {
						return "", "", -1, fmt.Errorf("staged download %q not found: %w", srcRel, os.ErrNotExist)
					}
					return "", "", -1, fmt.Errorf("%w: staged download invalid: %v", ErrPathEscape, confErr)
				}
				data, readErr := readBoundedFile(stagingRoot, confinedRel, s.maxDownloadBytes)
				if readErr != nil {
					return "", "", -1, readErr
				}
				targetRel := destRel
				if strings.TrimSpace(dl.Filename) != "" && path.Base(destRel) == "download.bin" {
					targetRel = path.Join(path.Dir(destRel), SanitizeDownloadFilename(dl.Filename))
				}
				writtenAbs, writtenSize, writeErr := WriteWorkspaceFile(workspaceRoot, targetRel, data, s.maxDownloadBytes)
				if writeErr != nil {
					return "", "", -1, writeErr
				}
				_ = os.Remove(srcAbs)
				relOut, _ := filepath.Rel(realRoot, writtenAbs)
				return writtenAbs, filepath.ToSlash(relOut), writtenSize, nil
			}
		}
	}

	// Fail closed: backend reported a path outside the bot workspace.
	return "", "", -1, fmt.Errorf("%w: browser download landed outside workspace", ErrPathEscape)
}

func validateRawReportedPath(reported string) error {
	if reported == "" {
		return fmt.Errorf("%w: backend returned empty download path", ErrPathEscape)
	}
	for _, r := range reported {
		if r == '\x00' || r < 0x20 || r == 0x7f || r == '\\' {
			return fmt.Errorf("%w: backend returned invalid download path", ErrPathEscape)
		}
	}
	if len(reported) >= 2 && unicode.IsLetter(rune(reported[0])) && reported[1] == ':' {
		return fmt.Errorf("%w: backend returned drive-prefixed download path", ErrPathEscape)
	}
	for _, seg := range strings.Split(reported, "/") {
		if seg == ".." {
			return fmt.Errorf("%w: backend returned download path with traversal segment", ErrPathEscape)
		}
	}
	return nil
}

// resolveReportedPathUnderRoot checks whether rawPath (already validated to
// have no control chars, backslashes, drive prefixes, or `..` segments) maps
// inside configuredRoot or its symlink-resolved realRoot.
func resolveReportedPathUnderRoot(configuredRoot, realRoot, rawPath string) (string, bool, error) {
	absRoot, _ := filepath.Abs(strings.TrimSpace(configuredRoot))
	if !strings.HasPrefix(rawPath, "/") {
		return "", false, nil
	}
	if rel, err := normalizeWorkspaceRelativePath(absRoot, realRoot, rawPath); err == nil {
		return rel, true, nil
	}
	// Resolve symlinks on the existing parent directory of rawPath so symlinked
	// workspace/staging roots (or macOS /var -> /private/var ancestors) match realRoot.
	cleanReported := filepath.Clean(rawPath)
	parentDir := filepath.Dir(cleanReported)
	baseName := filepath.Base(cleanReported)
	if baseName == "" || baseName == "." || baseName == ".." || baseName == string(filepath.Separator) {
		return "", false, nil
	}
	resolvedParent, err := filepath.EvalSymlinks(parentDir)
	if err != nil {
		return "", false, nil
	}
	if !isWithinOrEqualDir(resolvedParent, realRoot) {
		return "", false, nil
	}
	candidate := filepath.Join(resolvedParent, baseName)
	if !isStrictlyWithinDir(candidate, realRoot) {
		return "", false, nil
	}
	rel, err := filepath.Rel(realRoot, candidate)
	if err != nil || rel == "." || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return "", false, fmt.Errorf("%w: download path escapes root", ErrPathEscape)
	}
	return filepath.ToSlash(rel), true, nil
}

func readBoundedFile(rootDir, relPath string, maxBytes int64) ([]byte, error) {
	root, err := os.OpenRoot(rootDir)
	if err != nil {
		return nil, fmt.Errorf("%w: open staging root: %v", ErrPathEscape, err)
	}
	defer func() { _ = root.Close() }()

	f, err := root.Open(relPath)
	if err != nil {
		return nil, err
	}
	defer func() { _ = f.Close() }()

	if maxBytes <= 0 {
		return io.ReadAll(f)
	}
	lr := io.LimitReader(f, maxBytes+1)
	data, err := io.ReadAll(lr)
	if err != nil {
		return nil, err
	}
	if int64(len(data)) > maxBytes {
		return nil, fmt.Errorf("%w: downloaded file exceeds max %d bytes", ports.ErrInvalidInput, maxBytes)
	}
	return data, nil
}

// --- browser_tabs ---

// Tabs runs `browser_tabs` (`list`, `new`, `switch`, `close`) with fail-closed
// policy.Decide + pre-dispatch audit, non-overridable sensitive-site filtering
// and URL sanitization (so unconsented personal tabs or URL tokens never leak),
// ref + actions page-cache invalidation on tab change, browser tainting, and
// `brw.brw_extract` logs.
func (s *Service) Tabs(ctx context.Context, target Target, req TabsRequest) (TabsResult, error) {
	ctx, span := s.tracer.Start(ctx, "browser.extract.tabs")
	defer span.End()

	if err := ctx.Err(); err != nil {
		return TabsResult{}, err
	}

	op := strings.ToLower(strings.TrimSpace(req.Action))
	if op == "" {
		op = "list"
	}
	switch op {
	case "list", "new", "switch", "close":
	default:
		return TabsResult{}, fmt.Errorf("%w: unsupported browser_tabs action %q (allowed: list, new, switch, close)", ports.ErrInvalidInput, req.Action)
	}

	readOnly := op == "list"
	kindHint := ports.ActionKindChange
	if readOnly {
		kindHint = ports.ActionKindRead
	}

	if err := s.requirePolicyAndAudit(); err != nil {
		s.recordPolicyMetric(ctx, kindHint, ports.PolicyOutcomeDeny, "fail_closed")
		s.emitLog(ctx, target, ToolBrowserTabs, routeContext{}, kindHint, "denied")
		s.recordToolMetric(ctx, "denied")
		return TabsResult{}, err
	}

	tabID := strings.TrimSpace(req.TabID)
	if (op == "switch" || op == "close") && tabID == "" {
		return TabsResult{}, fmt.Errorf("%w: tab_id is required for browser_tabs %s", ports.ErrInvalidInput, op)
	}

	// Only honor req.URL on op == "new". Ignore caller-supplied req.URL on
	// "list", "switch", and "close" so it can never spoof BrowserRouter.Resolve,
	// PolicyRequest.Site/Target, approval summaries, or AuditEntry.Target.
	newURL := ""
	if op == "new" {
		newURL = strings.TrimSpace(req.URL)
		if newURL != "" {
			if err := validateTabURL(newURL); err != nil {
				if errors.Is(err, ErrSiteBlocked) {
					rm := fallbackRouteMeta(target)
					blockedInfo := actions.BuildPageInfo(newURL, nil, "", nil, false)
					callArgs, _ := json.Marshal(map[string]any{"action": op, "url": blockedInfo.URL})
					call := ports.ToolCall{ID: target.CallID, Name: ToolBrowserTabs, Arguments: callArgs}
					ann := &ports.ToolAnnotations{ReadOnlyHint: false, OpenWorldHint: boolPtr(true)}
					_, _, _ = s.recordBlockedSite(ctx, target, rm, blockedInfo, call, ann)
					s.emitLog(ctx, target, ToolBrowserTabs, rm, ports.ActionKindChange, "blocked")
					s.recordToolMetric(ctx, "blocked")
				}
				return TabsResult{}, err
			}
		}
	}

	// Check target.CurrentURL against the non-overridable sensitive-site and
	// cloud-metadata blocklist (exempting "about:blank").
	currentURL := strings.TrimSpace(target.CurrentURL)
	if currentURL != "" && isBlockedBrowserURL(currentURL) {
		rm := fallbackRouteMeta(target)
		blockedInfo := actions.BuildPageInfo(currentURL, nil, "", nil, false)
		callArgs, _ := json.Marshal(map[string]any{"action": op, "tab_id": tabID})
		call := ports.ToolCall{ID: target.CallID, Name: ToolBrowserTabs, Arguments: callArgs}
		ann := &ports.ToolAnnotations{ReadOnlyHint: readOnly, OpenWorldHint: boolPtr(!readOnly)}
		_, _, _ = s.recordBlockedSite(ctx, target, rm, blockedInfo, call, ann)
		s.emitLog(ctx, target, ToolBrowserTabs, rm, blockedInfo.Classify(call, ann), "blocked")
		s.recordToolMetric(ctx, "blocked")
		return TabsResult{}, ErrSiteBlocked
	}

	tabCtrl := resolveTabController(target)

	// Determine the authoritative URL for routing, site-blocking, policy, and audit:
	// - op == "new" with non-empty newURL -> newURL
	// - op == "switch" -> resolve destination tab FIRST and evaluate destination URL
	// - op == "list" / "close" (or blank "new") -> target.CurrentURL
	policyURL := currentURL
	if op == "new" && newURL != "" {
		policyURL = newURL
	}

	var switchDestURL string
	if op == "switch" {
		destURL, found := s.preResolveSwitchTabURL(ctx, target, tabCtrl, tabID)
		if found && destURL != "" {
			if isBlockedTabNavigationURL(destURL) {
				rm := fallbackRouteMeta(target)
				blockedInfo := actions.BuildPageInfo(destURL, nil, "", nil, false)
				callArgs, _ := json.Marshal(map[string]any{"action": op, "tab_id": tabID})
				call := ports.ToolCall{ID: target.CallID, Name: ToolBrowserTabs, Arguments: callArgs}
				ann := &ports.ToolAnnotations{ReadOnlyHint: false, OpenWorldHint: boolPtr(true)}
				_, _, _ = s.recordBlockedSite(ctx, target, rm, blockedInfo, call, ann)
				s.emitLog(ctx, target, ToolBrowserTabs, rm, ports.ActionKindChange, "blocked")
				s.recordToolMetric(ctx, "blocked")
				return TabsResult{}, ErrSiteBlocked
			}
			switchDestURL = destURL
			policyURL = destURL
		}
	}

	var (
		plan      executionPlan
		routeMeta routeContext
		browserID string
	)
	if tabCtrl != nil && target.BrowserSession == nil {
		routeMeta = fallbackRouteMeta(target)
		if routeMeta.backendKind == "" {
			routeMeta.backendKind = ports.BrowserBackendBoxChromeDP
		}
		if routeMeta.tier == "" {
			routeMeta.tier = routeMeta.backendKind.DefaultTier()
		}
		browserID = firstNonEmpty(tabCtrl.ID(), target.browserID())
	} else {
		var planErr error
		preserveAboutBlank := (op == "new" && isAboutBlank(newURL)) || (op == "switch" && isAboutBlank(switchDestURL))
		allowBlockedLiveTab := false
		if currentURL == "" {
			if op == "list" {
				allowBlockedLiveTab = true
			} else if op == "close" {
				allowBlockedLiveTab = s.closeTargetIsBlocked(ctx, target, tabID)
			}
		}
		planOpts := planOptions{
			requireBrowserSession: true,
			preserveAboutBlank:    preserveAboutBlank,
			allowBlockedLiveTab:   allowBlockedLiveTab,
		}
		plan, planErr = s.planExecutionTargetWithOptions(ctx, target, policyURL, planOpts)
		if planErr != nil {
			if errors.Is(planErr, ports.ErrSiteBlocked) {
				blockedURL := firstNonEmpty(plan.resolvedURL, policyURL)
				blockedInfo := actions.BuildPageInfo(blockedURL, nil, "", nil, false)
				callArgs, _ := json.Marshal(map[string]any{"action": op, "tab_id": tabID})
				call := ports.ToolCall{ID: target.CallID, Name: ToolBrowserTabs, Arguments: callArgs}
				ann := &ports.ToolAnnotations{ReadOnlyHint: readOnly, OpenWorldHint: boolPtr(!readOnly)}
				_, _, _ = s.recordBlockedSite(ctx, target, plan.routeMeta, blockedInfo, call, ann)
				s.emitLog(ctx, target, ToolBrowserTabs, plan.routeMeta, blockedInfo.Classify(call, ann), "blocked")
				s.recordToolMetric(ctx, "blocked")
				return TabsResult{}, ErrSiteBlocked
			}
			s.emitLog(ctx, target, ToolBrowserTabs, plan.routeMeta, kindHint, outcomeLabel(planErr))
			s.recordToolMetric(ctx, outcomeLabel(planErr))
			return TabsResult{}, planErr
		}
		routeMeta = plan.routeMeta
		browserID = plan.refBrowserID
		if plan.resolvedURL != "" {
			policyURL = plan.resolvedURL
		}
	}

	pageInfo := actions.BuildPageInfo(policyURL, nil, "", nil, false)
	callArgs, _ := json.Marshal(map[string]any{
		"action": op,
		"tab_id": tabID,
	})
	call := ports.ToolCall{
		ID:        target.CallID,
		Name:      ToolBrowserTabs,
		Arguments: callArgs,
	}
	ann := &ports.ToolAnnotations{ReadOnlyHint: readOnly, OpenWorldHint: boolPtr(!readOnly)}

	decision, auditID, err := s.authorizeAndAudit(ctx, target, routeMeta, pageInfo, call, ann, readOnly)
	if err != nil {
		s.emitLog(ctx, target, ToolBrowserTabs, routeMeta, decision.Kind, outcomeLabel(err))
		s.recordToolMetric(ctx, outcomeLabel(err))
		return TabsResult{}, err
	}

	callCtx, cancel := s.deriveTimeout(ctx)
	defer cancel()

	var tabs []ports.BrowserTab
	var activeID string
	var blockedPostURL string

	aliasIDs := collectBrowserAliasIDs(target.browserID(), browserID)

	if tabCtrl != nil && target.BrowserSession == nil {
		tabs, activeID, blockedPostURL, err = s.dispatchTabController(callCtx, aliasIDs, tabCtrl, op, tabID, newURL)
	} else {
		sess, _, effRoute, effBrowserID, acqErr := s.acquireExecutionTarget(ctx, target, plan, policyURL)
		if acqErr != nil {
			s.emitLog(ctx, target, ToolBrowserTabs, routeMeta, decision.Kind, "error")
			s.recordToolMetric(ctx, "error")
			return TabsResult{}, s.scrubError(acqErr)
		}
		routeMeta = effRoute
		browserID = effBrowserID
		aliasIDs = collectBrowserAliasIDs(target.browserID(), browserID)
		if sess == nil {
			return TabsResult{}, ErrNoBrowserTarget
		}
		tabs, activeID, blockedPostURL, err = s.dispatchBrowserSessionTabs(callCtx, aliasIDs, sess, op, tabID, newURL)
	}
	if err != nil {
		if errors.Is(err, ErrSiteBlocked) {
			blockedInfo := actions.BuildPageInfo(firstNonEmpty(blockedPostURL, policyURL), nil, "", nil, false)
			_, _, _ = s.recordBlockedSite(ctx, target, routeMeta, blockedInfo, call, ann)
		}
		s.emitLog(ctx, target, ToolBrowserTabs, routeMeta, decision.Kind, outcomeLabel(err))
		s.recordToolMetric(ctx, outcomeLabel(err))
		return TabsResult{}, s.scrubError(err)
	}

	s.recordBrowserTaint(target, routeMeta.backendKind, ToolBrowserTabs)

	if tabs == nil {
		tabs = []ports.BrowserTab{}
	}
	res := TabsResult{
		OK:          true,
		Action:      ToolBrowserTabs,
		Operation:   op,
		BackendKind: routeMeta.backendKind,
		Tier:        routeMeta.tier,
		RoutingMode: routeMeta.routingMode,
		ActionKind:  decision.Kind,
		AuditID:     auditID,
		ActiveTabID: activeID,
		Tabs:        tabs,
		Summary:     fmt.Sprintf("browser_tabs %s (%d visible tab(s))", op, len(tabs)),
		Tainted:     true,
	}
	span.SetStatus(codes.Ok, "ok")
	s.emitLog(ctx, target, ToolBrowserTabs, routeMeta, decision.Kind, "ok", slog.String("operation", op), slog.Int("tab_count", len(tabs)))
	s.recordToolMetric(ctx, "ok")
	return res, nil
}

func (s *Service) preResolveSwitchTabURL(
	ctx context.Context,
	target Target,
	tabCtrl TabController,
	tabID string,
) (string, bool) {
	if tabCtrl != nil && target.BrowserSession == nil {
		for _, t := range tabCtrl.Tabs() {
			if string(t.ID) == tabID {
				return strings.TrimSpace(t.URL), true
			}
		}
		return "", false
	}
	sess := target.BrowserSession
	if sess == nil {
		sess = s.findAnyCachedSession(target.browserID())
	}
	if sess == nil {
		return "", false
	}
	callCtx, cancel := s.deriveTimeout(ctx)
	defer cancel()
	rawTabs, err := sess.Tabs(callCtx)
	if err != nil {
		return "", false
	}
	for _, t := range rawTabs {
		if t.ID == tabID {
			return strings.TrimSpace(t.URL), true
		}
	}
	return "", false
}

// closeTargetIsBlocked reports whether the tab targeted by a browser_tabs
// "close" operation on an existing BrowserSession is itself on a blocked URL
// (built-in sensitive/disallowed scheme or router ErrSiteBlocked). Closing an
// unblocked tab while another active tab is blocked returns false so planning
// fails closed with ErrSiteBlocked.
func (s *Service) closeTargetIsBlocked(ctx context.Context, target Target, tabID string) bool {
	sess := target.BrowserSession
	if sess == nil {
		sess = s.findAnyCachedSession(target.browserID())
	}
	if sess == nil {
		return false
	}
	callCtx, cancel := s.deriveTimeout(ctx)
	defer cancel()
	rawTabs, err := sess.Tabs(callCtx)
	if err != nil || len(rawTabs) == 0 {
		return false
	}
	var targetURL string
	if tabID != "" {
		found := false
		for _, t := range rawTabs {
			if t.ID == tabID {
				targetURL = strings.TrimSpace(t.URL)
				found = true
				break
			}
		}
		if !found {
			return false
		}
	} else {
		for _, t := range rawTabs {
			if t.Active {
				targetURL = strings.TrimSpace(t.URL)
				break
			}
		}
		if targetURL == "" && len(rawTabs) == 1 {
			targetURL = strings.TrimSpace(rawTabs[0].URL)
		}
	}
	if targetURL == "" || isAboutBlank(targetURL) {
		return false
	}
	if isBlockedBrowserURL(targetURL) || isDisallowedRedirectScheme(targetURL) {
		return true
	}
	if s.router != nil && target.RouteDecision == nil {
		hostOnline := true
		if target.HostOnline != nil {
			hostOnline = *target.HostOnline
		}
		if _, rErr := s.router.Resolve(ctx, ports.RouteRequest{
			AccountID:        resolveAccountID(ctx, target.AccountID),
			BotID:            strings.TrimSpace(target.BotID),
			URL:              targetURL,
			RunOrigin:        strings.TrimSpace(target.Origin),
			Placement:        strings.TrimSpace(target.Placement),
			HostOnline:       hostOnline,
			PreferredBackend: target.PreferredBackend,
		}); errors.Is(rErr, ports.ErrSiteBlocked) {
			return true
		}
	}
	return false
}

func collectBrowserAliasIDs(ids ...string) []string {
	var out []string
	for _, id := range ids {
		trimmed := strings.TrimSpace(id)
		if trimmed != "" && !slices.Contains(out, trimmed) {
			out = append(out, trimmed)
		}
	}
	if len(out) == 0 {
		out = append(out, "default")
	}
	return out
}

// invalidateBrowserState invalidates snapshot refs and clears/updates
// actions.Service cached page state (currentURL, title, fieldNames, nativeRefs)
// across all bound browser IDs whenever a tab mutation occurs.
func (s *Service) invalidateBrowserState(browserIDs []string, activeURL, activeTitle string) {
	for _, id := range browserIDs {
		s.snapshots.Refs(id).InvalidateAll()
	}
	if s.actions == nil {
		return
	}
	for _, id := range browserIDs {
		s.actions.ClearPageState(id)
	}
	trimmedURL := strings.TrimSpace(activeURL)
	if trimmedURL != "" && !isAboutBlank(trimmedURL) && !isBlockedTabNavigationURL(trimmedURL) {
		snap := snapshot.Snapshot{
			URL:   trimmedURL,
			Title: strings.TrimSpace(activeTitle),
		}
		for _, id := range browserIDs {
			s.actions.RecordSnapshot(id, snap)
		}
	}
}

func resolveTabController(t Target) TabController {
	if t.TabSession != nil {
		return t.TabSession
	}
	if t.CDPSession != nil {
		if tc, ok := t.CDPSession.(TabController); ok {
			return tc
		}
	}
	return nil
}

func (s *Service) dispatchTabController(
	ctx context.Context,
	browserIDs []string,
	ctrl TabController,
	op, tabID, newURL string,
) (tabs []ports.BrowserTab, activeID string, blockedURL string, err error) {
	switch op {
	case "list":
		rawTabs := ctrl.Tabs()
		return filterAndSanitizeSessionTabs(rawTabs), activeSessionTabID(rawTabs), "", nil

	case "new":
		prevActiveID := activeSessionTabID(ctrl.Tabs())
		info, err := ctrl.NewTab(ctx, newURL)
		if err != nil {
			return nil, "", "", err
		}
		rawTabs := ctrl.Tabs()
		liveURL := resolveSessionTabURL(rawTabs, info.ID, info.URL)
		if isBlockedTabNavigationURL(info.URL) || isBlockedTabNavigationURL(liveURL) {
			_ = ctrl.CloseTab(ctx, info.ID)
			if prevActiveID != "" && prevActiveID != string(info.ID) {
				_, _ = ctrl.SwitchTab(ctx, target.ID(prevActiveID))
			}
			s.invalidateBrowserState(browserIDs, "", "")
			return nil, "", firstNonEmpty(liveURL, info.URL), ErrSiteBlocked
		}
		sanitized := filterAndSanitizeSessionTabs(rawTabs)
		activeURL, activeTitle := findSanitizedTab(sanitized, string(info.ID))
		s.invalidateBrowserState(browserIDs, activeURL, activeTitle)
		return sanitized, string(info.ID), "", nil

	case "switch":
		preTabs := ctrl.Tabs()
		prevActiveID := activeSessionTabID(preTabs)
		for _, t := range preTabs {
			if string(t.ID) == tabID && isBlockedTabNavigationURL(t.URL) {
				return nil, "", t.URL, ErrSiteBlocked
			}
		}
		info, err := ctrl.SwitchTab(ctx, target.ID(tabID))
		if err != nil {
			return nil, "", "", err
		}
		rawTabs := ctrl.Tabs()
		liveURL := resolveSessionTabURL(rawTabs, info.ID, info.URL)
		if isBlockedTabNavigationURL(info.URL) || isBlockedTabNavigationURL(liveURL) {
			if prevActiveID != "" && prevActiveID != string(info.ID) {
				_, _ = ctrl.SwitchTab(ctx, target.ID(prevActiveID))
			}
			s.invalidateBrowserState(browserIDs, "", "")
			return nil, "", firstNonEmpty(liveURL, info.URL), ErrSiteBlocked
		}
		sanitized := filterAndSanitizeSessionTabs(rawTabs)
		activeURL, activeTitle := findSanitizedTab(sanitized, string(info.ID))
		s.invalidateBrowserState(browserIDs, activeURL, activeTitle)
		return sanitized, string(info.ID), "", nil

	case "close":
		if err := ctrl.CloseTab(ctx, target.ID(tabID)); err != nil {
			return nil, "", "", err
		}
		rawTabs := ctrl.Tabs()
		sanitized := filterAndSanitizeSessionTabs(rawTabs)
		active := activeSessionTabID(rawTabs)
		activeURL, activeTitle := findSanitizedTab(sanitized, active)
		s.invalidateBrowserState(browserIDs, activeURL, activeTitle)
		return sanitized, active, "", nil

	default:
		return nil, "", "", fmt.Errorf("%w: unsupported tab operation %q", ports.ErrInvalidInput, op)
	}
}

func (s *Service) dispatchBrowserSessionTabs(
	ctx context.Context,
	browserIDs []string,
	sess ports.BrowserSession,
	op, tabID, newURL string,
) (tabs []ports.BrowserTab, activeID string, blockedURL string, err error) {
	switch op {
	case "list":
		rawTabs, err := sess.Tabs(ctx)
		if err != nil {
			return nil, "", "", err
		}
		filtered := filterAndSanitizePortsTabs(rawTabs)
		return filtered, activePortsTabID(filtered), "", nil

	case "new":
		ctrl, ok := sess.(BrowserTabController)
		if !ok {
			return nil, "", "", fmt.Errorf("%w: backend %s does not support opening tabs", ports.ErrInvalidInput, sess.BackendKind())
		}
		prevActiveID := ""
		if preTabs, preErr := sess.Tabs(ctx); preErr == nil {
			prevActiveID = activePortsTabID(filterAndSanitizePortsTabs(preTabs))
		}
		created, err := ctrl.NewTab(ctx, newURL)
		if err != nil {
			return nil, "", "", err
		}
		if isBlockedTabNavigationURL(created.URL) {
			_ = ctrl.CloseTab(ctx, created.ID)
			if prevActiveID != "" && prevActiveID != created.ID {
				_, _ = ctrl.SwitchTab(ctx, prevActiveID)
			}
			s.invalidateBrowserState(browserIDs, "", "")
			return nil, "", created.URL, ErrSiteBlocked
		}
		rawTabs, tabsErr := sess.Tabs(ctx)
		if tabsErr != nil {
			// Never return an unfiltered blocked tab when follow-up Tabs fails.
			filtered := filterAndSanitizePortsTabs([]ports.BrowserTab{created})
			if len(filtered) == 0 {
				_ = ctrl.CloseTab(ctx, created.ID)
				if prevActiveID != "" && prevActiveID != created.ID {
					_, _ = ctrl.SwitchTab(ctx, prevActiveID)
				}
				s.invalidateBrowserState(browserIDs, "", "")
				return nil, "", created.URL, ErrSiteBlocked
			}
			s.invalidateBrowserState(browserIDs, filtered[0].URL, filtered[0].Title)
			return filtered, created.ID, "", nil
		}
		liveURL := resolvePortsTabURL(rawTabs, created.ID, created.URL)
		if isBlockedTabNavigationURL(liveURL) {
			_ = ctrl.CloseTab(ctx, created.ID)
			if prevActiveID != "" && prevActiveID != created.ID {
				_, _ = ctrl.SwitchTab(ctx, prevActiveID)
			}
			s.invalidateBrowserState(browserIDs, "", "")
			return nil, "", liveURL, ErrSiteBlocked
		}
		filtered := filterAndSanitizePortsTabs(rawTabs)
		active := firstNonEmpty(created.ID, activePortsTabID(filtered))
		activeURL, activeTitle := findSanitizedTab(filtered, active)
		s.invalidateBrowserState(browserIDs, activeURL, activeTitle)
		return filtered, active, "", nil

	case "switch":
		ctrl, ok := sess.(BrowserTabController)
		if !ok {
			return nil, "", "", fmt.Errorf("%w: backend %s does not support switching tabs", ports.ErrInvalidInput, sess.BackendKind())
		}
		prevActiveID := ""
		if preTabs, preErr := sess.Tabs(ctx); preErr == nil {
			prevActiveID = activePortsTabID(filterAndSanitizePortsTabs(preTabs))
			for _, t := range preTabs {
				if t.ID == tabID && isBlockedTabNavigationURL(t.URL) {
					return nil, "", t.URL, ErrSiteBlocked
				}
			}
		}
		switched, err := ctrl.SwitchTab(ctx, tabID)
		if err != nil {
			return nil, "", "", err
		}
		if isBlockedTabNavigationURL(switched.URL) {
			if prevActiveID != "" && prevActiveID != switched.ID {
				_, _ = ctrl.SwitchTab(ctx, prevActiveID)
			}
			s.invalidateBrowserState(browserIDs, "", "")
			return nil, "", switched.URL, ErrSiteBlocked
		}
		rawTabs, tabsErr := sess.Tabs(ctx)
		if tabsErr != nil {
			// Never return an unfiltered blocked tab when follow-up Tabs fails.
			filtered := filterAndSanitizePortsTabs([]ports.BrowserTab{switched})
			if len(filtered) == 0 {
				if prevActiveID != "" && prevActiveID != switched.ID {
					_, _ = ctrl.SwitchTab(ctx, prevActiveID)
				}
				s.invalidateBrowserState(browserIDs, "", "")
				return nil, "", switched.URL, ErrSiteBlocked
			}
			s.invalidateBrowserState(browserIDs, filtered[0].URL, filtered[0].Title)
			return filtered, switched.ID, "", nil
		}
		liveURL := resolvePortsTabURL(rawTabs, firstNonEmpty(switched.ID, tabID), switched.URL)
		if isBlockedTabNavigationURL(liveURL) {
			if prevActiveID != "" && prevActiveID != firstNonEmpty(switched.ID, tabID) {
				_, _ = ctrl.SwitchTab(ctx, prevActiveID)
			}
			s.invalidateBrowserState(browserIDs, "", "")
			return nil, "", liveURL, ErrSiteBlocked
		}
		filtered := filterAndSanitizePortsTabs(rawTabs)
		active := firstNonEmpty(switched.ID, activePortsTabID(filtered))
		activeURL, activeTitle := findSanitizedTab(filtered, active)
		s.invalidateBrowserState(browserIDs, activeURL, activeTitle)
		return filtered, active, "", nil

	case "close":
		ctrl, ok := sess.(BrowserTabController)
		if !ok {
			return nil, "", "", fmt.Errorf("%w: backend %s does not support closing tabs", ports.ErrInvalidInput, sess.BackendKind())
		}
		if err := ctrl.CloseTab(ctx, tabID); err != nil {
			return nil, "", "", err
		}
		rawTabs, tabsErr := sess.Tabs(ctx)
		if tabsErr != nil {
			s.invalidateBrowserState(browserIDs, "", "")
			return nil, "", "", nil
		}
		filtered := filterAndSanitizePortsTabs(rawTabs)
		active := activePortsTabID(filtered)
		activeURL, activeTitle := findSanitizedTab(filtered, active)
		s.invalidateBrowserState(browserIDs, activeURL, activeTitle)
		return filtered, active, "", nil

	default:
		return nil, "", "", fmt.Errorf("%w: unsupported tab operation %q", ports.ErrInvalidInput, op)
	}
}

func isBlockedTabNavigationURL(rawURL string) bool {
	trimmed := strings.TrimSpace(rawURL)
	if trimmed == "" || isAboutBlank(trimmed) {
		return false
	}
	return isBlockedBrowserURL(trimmed) || isDisallowedRedirectScheme(trimmed)
}

func resolveSessionTabURL(tabs []session.TabInfo, id target.ID, fallback string) string {
	for _, t := range tabs {
		if t.ID == id && strings.TrimSpace(t.URL) != "" {
			return strings.TrimSpace(t.URL)
		}
	}
	return strings.TrimSpace(fallback)
}

func resolvePortsTabURL(tabs []ports.BrowserTab, id string, fallback string) string {
	for _, t := range tabs {
		if t.ID == id && strings.TrimSpace(t.URL) != "" {
			return strings.TrimSpace(t.URL)
		}
	}
	return strings.TrimSpace(fallback)
}

func findSanitizedTab(tabs []ports.BrowserTab, id string) (string, string) {
	if id == "" {
		return "", ""
	}
	for _, t := range tabs {
		if t.ID == id {
			return t.URL, t.Title
		}
	}
	return "", ""
}

func validateTabURL(rawURL string) error {
	trimmed := strings.TrimSpace(rawURL)
	if trimmed == "" || isAboutBlank(trimmed) {
		return nil
	}
	if isBlockedBrowserURL(trimmed) {
		return ErrSiteBlocked
	}
	u, err := url.Parse(trimmed)
	if err != nil || u.Scheme == "" || u.Host == "" {
		return fmt.Errorf("%w: invalid tab url", ports.ErrInvalidInput)
	}
	switch strings.ToLower(u.Scheme) {
	case "http", "https":
		return nil
	default:
		return ErrSiteBlocked
	}
}

func filterAndSanitizeSessionTabs(tabs []session.TabInfo) []ports.BrowserTab {
	out := make([]ports.BrowserTab, 0, len(tabs))
	for _, t := range tabs {
		if isBlockedTabNavigationURL(t.URL) {
			continue
		}
		out = append(out, sanitizeBrowserTab(ports.BrowserTab{
			ID:     string(t.ID),
			URL:    t.URL,
			Title:  t.Title,
			Active: t.Active,
		}))
	}
	return out
}

func filterAndSanitizePortsTabs(tabs []ports.BrowserTab) []ports.BrowserTab {
	out := make([]ports.BrowserTab, 0, len(tabs))
	for _, t := range tabs {
		if isBlockedTabNavigationURL(t.URL) {
			continue
		}
		out = append(out, sanitizeBrowserTab(t))
	}
	return out
}

func sanitizeBrowserTab(tab ports.BrowserTab) ports.BrowserTab {
	rawURL := strings.TrimSpace(tab.URL)
	switch {
	case rawURL == "":
		tab.URL = ""
	case isAboutBlank(rawURL):
		tab.URL = "about:blank"
	default:
		cleanURL, _, _ := actions.SanitizePageURL(rawURL)
		// Clear tab.URL if SanitizePageURL returns empty or a non-origin fallback
		// so unredacted userinfo/query tokens on malformed URLs can never leak.
		if cleanURL == "" || extractOrigin(cleanURL) == "" {
			tab.URL = ""
		} else {
			tab.URL = snapshot.SanitizeForEventLog(cleanURL)
		}
	}
	// Always recompute Origin strictly from the sanitized URL rather than
	// preserving raw backend-supplied tab.Origin.
	tab.Origin = extractOrigin(tab.URL)
	tab.Title = snapshot.SanitizeForEventLog(tab.Title)
	return tab
}

func activeSessionTabID(tabs []session.TabInfo) string {
	for _, t := range tabs {
		if t.Active {
			if isBlockedTabNavigationURL(t.URL) {
				return ""
			}
			return string(t.ID)
		}
	}
	return ""
}

func activePortsTabID(tabs []ports.BrowserTab) string {
	for _, t := range tabs {
		if t.Active {
			return t.ID
		}
	}
	return ""
}
