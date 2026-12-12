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
		switch {
		case isStrictlyWithinDir(cleanAbs, realRoot):
			rel, err := filepath.Rel(realRoot, cleanAbs)
			if err != nil {
				return "", fmt.Errorf("%w: absolute path outside workspace", ErrPathEscape)
			}
			relCandidate = filepath.ToSlash(rel)
		case absRoot != "" && isStrictlyWithinDir(cleanAbs, absRoot):
			rel, err := filepath.Rel(absRoot, cleanAbs)
			if err != nil {
				return "", fmt.Errorf("%w: absolute path outside workspace", ErrPathEscape)
			}
			relCandidate = filepath.ToSlash(rel)
		default:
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
			blockedInfo := actions.BuildPageInfo(initialURL, nil, "", nil, false)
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
			outcome := "error"
			if snapshot.IsStaleRef(upErr) {
				outcome = "stale_ref"
			}
			s.emitLog(ctx, target, ToolBrowserUpload, routeMeta, decision.Kind, outcome)
			s.recordToolMetric(ctx, outcome)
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
	return runner.RunContext(ctx, chromedp.Func(func(tCtx context.Context, _ *chromedp.Target) error {
		_, _ = chromedp.Call(tCtx, dom.Enable, dom.EnableParams{})
		_, err := chromedp.Call(tCtx, dom.SetFileInputFiles, dom.SetFileInputFilesParams{
			Files:         slices.Clone(paths),
			BackendNodeID: rt.BackendNodeID,
		})
		return err
	}))
}

// --- browser_download ---

// Download runs `browser_download(ref?, dest_path?, filename?)`, confining the
// destination strictly inside the bot workspace BEFORE dispatch, enforcing
// fail-closed policy.Decide + pre-dispatch audit, verifying that the resulting
// file lands strictly within the workspace root (moving from DownloadStagingDir
// when configured, and rejecting any unexpected outside-workspace path with
// ports.ErrPathEscape), and recording browser taint.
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

	fallbackName := firstNonEmpty(req.Filename, "download.bin")
	destAbs, destRel, err := ConfineDownloadPath(realRoot, req.DestPath, fallbackName)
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

	plan, err := s.planExecutionTarget(ctx, target, initialURL)
	if err != nil {
		if errors.Is(err, ports.ErrSiteBlocked) {
			blockedInfo := actions.BuildPageInfo(initialURL, nil, "", nil, false)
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
		return DownloadResult{}, fmt.Errorf("%w: browser_download requires a ports.BrowserSession", ports.ErrBackendUnavailable)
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
	finalAbs, finalRel, verifiedSize, verifyErr := s.verifyAndLandDownload(realRoot, destAbs, destRel, dl)
	if verifyErr != nil {
		s.emitLog(ctx, target, ToolBrowserDownload, routeMeta, decision.Kind, outcomeLabel(verifyErr))
		s.recordToolMetric(ctx, outcomeLabel(verifyErr))
		return DownloadResult{}, verifyErr
	}

	filename := SanitizeDownloadFilename(firstNonEmpty(dl.Filename, path.Base(finalRel)))
	size := dl.Size
	if verifiedSize >= 0 {
		size = verifiedSize
	}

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
	realRoot string,
	destAbs string,
	destRel string,
	dl ports.BrowserDownloadResult,
) (finalAbs string, finalRel string, diskSize int64, err error) {
	reported := strings.TrimSpace(dl.Path)
	if reported == "" {
		reported = destAbs
	}

	// Reject NUL/control chars or backslashes in backend-reported paths.
	if strings.ContainsRune(reported, '\x00') || strings.ContainsRune(reported, '\\') {
		return "", "", -1, fmt.Errorf("%w: backend returned invalid download path", ErrPathEscape)
	}

	// Case 1: Backend reported a path inside the workspace root.
	cleanReported := filepath.Clean(reported)
	if isStrictlyWithinDir(cleanReported, realRoot) {
		relFromRoot, relErr := filepath.Rel(realRoot, cleanReported)
		if relErr != nil || relFromRoot == "." || relFromRoot == ".." || strings.HasPrefix(relFromRoot, ".."+string(filepath.Separator)) {
			return "", "", -1, fmt.Errorf("%w: download path escapes workspace", ErrPathEscape)
		}
		slashRel := filepath.ToSlash(relFromRoot)
		root, openErr := os.OpenRoot(realRoot)
		if openErr != nil {
			return "", "", -1, fmt.Errorf("%w: open workspace root: %v", ErrPathEscape, openErr)
		}
		defer func() { _ = root.Close() }()

		if fi, statErr := root.Lstat(slashRel); statErr == nil {
			if fi.Mode()&os.ModeSymlink != 0 {
				return "", "", -1, fmt.Errorf("%w: downloaded file %q is a symlink", ErrPathEscape, slashRel)
			}
			if !fi.Mode().IsRegular() {
				return "", "", -1, fmt.Errorf("%w: downloaded target %q is not a regular file", ErrPathEscape, slashRel)
			}
			if s.maxDownloadBytes > 0 && fi.Size() > s.maxDownloadBytes {
				return "", "", -1, fmt.Errorf("%w: downloaded file exceeds max %d bytes", ports.ErrInvalidInput, s.maxDownloadBytes)
			}
			return cleanReported, slashRel, fi.Size(), nil
		} else if !errors.Is(statErr, os.ErrNotExist) {
			return "", "", -1, fmt.Errorf("%w: verify downloaded file: %v", ErrPathEscape, statErr)
		}
		// In-memory fake backends (e.g. pkg/ports/browser/fake) return the confined
		// dest path without writing bytes to disk; confinement was still verified.
		return cleanReported, slashRel, -1, nil
	}

	// Case 2: Backend staged the download inside an explicitly configured
	// DownloadStagingDir; copy bytes safely into workspace via os.OpenRoot.
	if s.downloadStagingDir != "" {
		stagingRoot, stageErr := ConfineWorkspaceRoot(s.downloadStagingDir)
		if stageErr == nil && isStrictlyWithinDir(cleanReported, stagingRoot) {
			srcAbs, srcRel, confErr := ConfineUploadPath(stagingRoot, cleanReported)
			if confErr != nil {
				return "", "", -1, fmt.Errorf("%w: staged download invalid: %v", ErrPathEscape, confErr)
			}
			data, readErr := readBoundedFile(stagingRoot, srcRel, s.maxDownloadBytes)
			if readErr != nil {
				return "", "", -1, readErr
			}
			targetRel := destRel
			if strings.TrimSpace(dl.Filename) != "" && path.Base(destRel) == "download.bin" {
				targetRel = path.Join(path.Dir(destRel), SanitizeDownloadFilename(dl.Filename))
			}
			writtenAbs, writtenSize, writeErr := WriteWorkspaceFile(realRoot, targetRel, data, s.maxDownloadBytes)
			if writeErr != nil {
				return "", "", -1, writeErr
			}
			_ = os.Remove(srcAbs)
			relOut, _ := filepath.Rel(realRoot, writtenAbs)
			return writtenAbs, filepath.ToSlash(relOut), writtenSize, nil
		}
	}

	// Fail closed: backend reported a path outside the bot workspace.
	return "", "", -1, fmt.Errorf("%w: browser download landed outside workspace", ErrPathEscape)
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
// ref invalidation on tab change, browser tainting, and `brw.brw_extract` logs.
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

	// Validate new-tab URL before planning or opening sessions.
	newURL := strings.TrimSpace(req.URL)
	if op == "new" && newURL != "" {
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
	if (op == "switch" || op == "close") && strings.TrimSpace(req.TabID) == "" {
		return TabsResult{}, fmt.Errorf("%w: tab_id is required for browser_tabs %s", ports.ErrInvalidInput, op)
	}

	tabCtrl := resolveTabController(target)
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
		plan, planErr = s.planExecutionTarget(ctx, target, firstNonEmpty(newURL, target.CurrentURL))
		if planErr != nil {
			s.emitLog(ctx, target, ToolBrowserTabs, plan.routeMeta, kindHint, outcomeLabel(planErr))
			s.recordToolMetric(ctx, outcomeLabel(planErr))
			return TabsResult{}, planErr
		}
		routeMeta = plan.routeMeta
		browserID = plan.refBrowserID
	}

	pageURL := firstNonEmpty(newURL, target.CurrentURL)
	pageInfo := actions.BuildPageInfo(pageURL, nil, "", nil, false)
	callArgs, _ := json.Marshal(map[string]any{
		"action": op,
		"tab_id": strings.TrimSpace(req.TabID),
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

	if tabCtrl != nil && target.BrowserSession == nil {
		tabs, activeID, err = s.dispatchTabController(callCtx, browserID, tabCtrl, op, strings.TrimSpace(req.TabID), newURL)
	} else {
		sess, _, effRoute, effBrowserID, acqErr := s.acquireExecutionTarget(ctx, target, plan, pageURL)
		if acqErr != nil {
			s.emitLog(ctx, target, ToolBrowserTabs, routeMeta, decision.Kind, "error")
			s.recordToolMetric(ctx, "error")
			return TabsResult{}, s.scrubError(acqErr)
		}
		routeMeta = effRoute
		browserID = effBrowserID
		if sess == nil {
			return TabsResult{}, ErrNoBrowserTarget
		}
		tabs, activeID, err = s.dispatchBrowserSessionTabs(callCtx, browserID, sess, op, strings.TrimSpace(req.TabID), newURL)
	}
	if err != nil {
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
	browserID string,
	ctrl TabController,
	op, tabID, newURL string,
) ([]ports.BrowserTab, string, error) {
	switch op {
	case "list":
		return filterAndSanitizeSessionTabs(ctrl.Tabs()), activeSessionTabID(ctrl.Tabs()), nil

	case "new":
		info, err := ctrl.NewTab(ctx, newURL)
		if err != nil {
			return nil, "", err
		}
		s.snapshots.Refs(browserID).InvalidateAll()
		tabs := filterAndSanitizeSessionTabs(ctrl.Tabs())
		return tabs, string(info.ID), nil

	case "switch":
		// Refuse switching onto a sensitive-site tab.
		for _, t := range ctrl.Tabs() {
			if string(t.ID) == tabID && t.URL != "" && isBlockedBrowserURL(t.URL) {
				return nil, "", ErrSiteBlocked
			}
		}
		info, err := ctrl.SwitchTab(ctx, target.ID(tabID))
		if err != nil {
			return nil, "", err
		}
		s.snapshots.Refs(browserID).InvalidateAll()
		tabs := filterAndSanitizeSessionTabs(ctrl.Tabs())
		return tabs, string(info.ID), nil

	case "close":
		if err := ctrl.CloseTab(ctx, target.ID(tabID)); err != nil {
			return nil, "", err
		}
		s.snapshots.Refs(browserID).InvalidateAll()
		tabs := filterAndSanitizeSessionTabs(ctrl.Tabs())
		return tabs, activeSessionTabID(ctrl.Tabs()), nil

	default:
		return nil, "", fmt.Errorf("%w: unsupported tab operation %q", ports.ErrInvalidInput, op)
	}
}

func (s *Service) dispatchBrowserSessionTabs(
	ctx context.Context,
	browserID string,
	sess ports.BrowserSession,
	op, tabID, newURL string,
) ([]ports.BrowserTab, string, error) {
	switch op {
	case "list":
		rawTabs, err := sess.Tabs(ctx)
		if err != nil {
			return nil, "", err
		}
		filtered := filterAndSanitizePortsTabs(rawTabs)
		return filtered, activePortsTabID(filtered), nil

	case "new":
		ctrl, ok := sess.(BrowserTabController)
		if !ok {
			return nil, "", fmt.Errorf("%w: backend %s does not support opening tabs", ports.ErrInvalidInput, sess.BackendKind())
		}
		created, err := ctrl.NewTab(ctx, newURL)
		if err != nil {
			return nil, "", err
		}
		s.snapshots.Refs(browserID).InvalidateAll()
		rawTabs, err := sess.Tabs(ctx)
		if err != nil {
			return []ports.BrowserTab{sanitizeBrowserTab(created)}, created.ID, nil
		}
		filtered := filterAndSanitizePortsTabs(rawTabs)
		return filtered, firstNonEmpty(created.ID, activePortsTabID(filtered)), nil

	case "switch":
		ctrl, ok := sess.(BrowserTabController)
		if !ok {
			return nil, "", fmt.Errorf("%w: backend %s does not support switching tabs", ports.ErrInvalidInput, sess.BackendKind())
		}
		// Verify target tab is visible and not a blocked sensitive site.
		if rawTabs, err := sess.Tabs(ctx); err == nil {
			for _, t := range rawTabs {
				if t.ID == tabID && t.URL != "" && isBlockedBrowserURL(t.URL) {
					return nil, "", ErrSiteBlocked
				}
			}
		}
		switched, err := ctrl.SwitchTab(ctx, tabID)
		if err != nil {
			return nil, "", err
		}
		s.snapshots.Refs(browserID).InvalidateAll()
		rawTabs, err := sess.Tabs(ctx)
		if err != nil {
			return []ports.BrowserTab{sanitizeBrowserTab(switched)}, switched.ID, nil
		}
		filtered := filterAndSanitizePortsTabs(rawTabs)
		return filtered, firstNonEmpty(switched.ID, activePortsTabID(filtered)), nil

	case "close":
		ctrl, ok := sess.(BrowserTabController)
		if !ok {
			return nil, "", fmt.Errorf("%w: backend %s does not support closing tabs", ports.ErrInvalidInput, sess.BackendKind())
		}
		if err := ctrl.CloseTab(ctx, tabID); err != nil {
			return nil, "", err
		}
		s.snapshots.Refs(browserID).InvalidateAll()
		rawTabs, err := sess.Tabs(ctx)
		if err != nil {
			return nil, "", nil
		}
		filtered := filterAndSanitizePortsTabs(rawTabs)
		return filtered, activePortsTabID(filtered), nil

	default:
		return nil, "", fmt.Errorf("%w: unsupported tab operation %q", ports.ErrInvalidInput, op)
	}
}

func validateTabURL(rawURL string) error {
	trimmed := strings.TrimSpace(rawURL)
	if trimmed == "" {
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
		if t.URL != "" && !strings.EqualFold(t.URL, "about:blank") && isBlockedBrowserURL(t.URL) {
			continue
		}
		out = append(out, sanitizeBrowserTab(ports.BrowserTab{
			ID:     string(t.ID),
			URL:    t.URL,
			Origin: extractOrigin(t.URL),
			Title:  t.Title,
			Active: t.Active,
		}))
	}
	return out
}

func filterAndSanitizePortsTabs(tabs []ports.BrowserTab) []ports.BrowserTab {
	out := make([]ports.BrowserTab, 0, len(tabs))
	for _, t := range tabs {
		if t.URL != "" && !strings.EqualFold(t.URL, "about:blank") && isBlockedBrowserURL(t.URL) {
			continue
		}
		out = append(out, sanitizeBrowserTab(t))
	}
	return out
}

func sanitizeBrowserTab(tab ports.BrowserTab) ports.BrowserTab {
	if tab.URL != "" && !strings.EqualFold(tab.URL, "about:blank") {
		cleanURL, _, _ := actions.SanitizePageURL(tab.URL)
		if cleanURL != "" {
			tab.URL = cleanURL
		}
	}
	if tab.Origin == "" {
		tab.Origin = extractOrigin(tab.URL)
	}
	tab.Title = snapshot.SanitizeForEventLog(tab.Title)
	return tab
}

func activeSessionTabID(tabs []session.TabInfo) string {
	for _, t := range tabs {
		if t.Active {
			if t.URL != "" && !strings.EqualFold(t.URL, "about:blank") && isBlockedBrowserURL(t.URL) {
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
