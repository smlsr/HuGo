package fs

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"path"
	"strings"
	"time"

	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/codes"
	"go.opentelemetry.io/otel/trace"

	"github.com/hugo-ai/hugo/internal/agent/loop"
	"github.com/hugo-ai/hugo/pkg/ports"
)

var (
	readFileInputSchema  = json.RawMessage(`{"additionalProperties":false,"properties":{"limit":{"description":"Maximum bytes to read (0 reads through EOF up to BoxMaxFileBytes).","minimum":0,"type":"integer"},"offset":{"description":"Byte offset to start reading from.","minimum":0,"type":"integer"},"path":{"description":"File path relative to or inside the bot workspace.","type":"string"}},"required":["path"],"type":"object"}`)
	writeFileInputSchema = json.RawMessage(`{"additionalProperties":false,"properties":{"content":{"description":"Text content to write to the file.","type":"string"},"create_parents":{"description":"Create missing parent directories inside the bot workspace (default true).","type":"boolean"},"mode":{"description":"Optional Unix permission bits (default 0644).","maximum":4095,"minimum":0,"type":"integer"},"path":{"description":"File path relative to or inside the bot workspace.","type":"string"}},"required":["path","content"],"type":"object"}`)
	listDirInputSchema   = json.RawMessage(`{"additionalProperties":false,"properties":{"path":{"description":"Directory path relative to or inside the bot workspace (empty lists the workspace root).","type":"string"},"recursive":{"description":"Include nested subdirectories and files when true.","type":"boolean"}},"type":"object"}`)
)

// ReadFileArgs defines the JSON input accepted by `read_file`.
type ReadFileArgs struct {
	Path   string `json:"path"`
	Offset int64  `json:"offset,omitempty"`
	Limit  int64  `json:"limit,omitempty"`
}

// ReadFileResult captures the scrubbed file contents and metadata returned by `read_file`.
type ReadFileResult struct {
	Path    string `json:"path"`
	Content string `json:"content"`
	Size    int64  `json:"size"`
	Offset  int64  `json:"offset,omitempty"`
	EOF     bool   `json:"eof"`
}

// WriteFileArgs defines the JSON input accepted by `write_file`.
type WriteFileArgs struct {
	Path          string `json:"path"`
	Content       string `json:"content"`
	Mode          uint32 `json:"mode,omitempty"`
	CreateParents *bool  `json:"create_parents,omitempty"`
}

// WriteFileResult captures the metadata returned by `write_file`.
type WriteFileResult struct {
	Path         string    `json:"path"`
	BytesWritten int64     `json:"bytes_written"`
	ModTime      time.Time `json:"mod_time"`
}

// ListDirArgs defines the JSON input accepted by `list_dir`.
type ListDirArgs struct {
	Path      string `json:"path,omitempty"`
	Recursive bool   `json:"recursive,omitempty"`
}

// ListDirResult captures the workspace-confined directory listing returned by `list_dir`.
type ListDirResult struct {
	Path    string            `json:"path"`
	Entries []ports.FileEntry `json:"entries"`
}

// ReadFileHandler implements loop.ToolHandler for `read_file`.
func (t *Toolset) ReadFileHandler(ctx context.Context, tc loop.ToolContext) (loop.ToolResult, error) {
	var args ReadFileArgs
	if err := decodeToolArgs(tc.Call.Arguments, &args); err != nil {
		return loop.ToolResult{
			Content:   fmt.Sprintf("invalid read_file arguments: %v", err),
			IsError:   true,
			Untrusted: true,
			Source:    "file",
			Summary:   "read_file invalid arguments",
		}, err
	}

	res, err := t.ReadFile(ctx, tc, args)
	if err != nil {
		return loop.ToolResult{
			Content:   t.scrub(err.Error()),
			IsError:   true,
			Untrusted: true,
			Source:    "file",
			Summary:   fileErrSummary(ToolReadFile, err),
		}, err
	}

	payload, marshalErr := json.Marshal(res)
	if marshalErr != nil {
		return loop.ToolResult{
			Content:   "failed to encode read_file result",
			IsError:   true,
			Untrusted: true,
			Source:    "file",
			Summary:   "read_file encode error",
		}, marshalErr
	}

	return loop.ToolResult{
		Content:   string(payload),
		IsError:   false,
		Untrusted: true,
		Source:    "file",
		ResultRef: res.Path,
		Summary:   fmt.Sprintf("read %d bytes", len(res.Content)),
	}, nil
}

// ReadFile reads a workspace-confined file through ports.Box.Files.
func (t *Toolset) ReadFile(ctx context.Context, tc loop.ToolContext, args ReadFileArgs) (ReadFileResult, error) {
	ctx, span := t.tracer.Start(ctx, "tools.fs.read_file",
		trace.WithAttributes(attribute.String("tool", ToolReadFile)),
	)
	defer span.End()

	if err := ctx.Err(); err != nil {
		span.RecordError(err)
		span.SetStatus(codes.Error, "cancelled")
		t.logOutcome(ctx, tc, ToolReadFile, "cancelled", 0)
		return ReadFileResult{}, err
	}
	if strings.TrimSpace(args.Path) == "" {
		err := fmt.Errorf("%w: path is required", ports.ErrInvalidInput)
		span.RecordError(err)
		span.SetStatus(codes.Error, "invalid_input")
		t.logOutcome(ctx, tc, ToolReadFile, "invalid_input", 0)
		return ReadFileResult{}, err
	}
	if args.Offset < 0 || args.Limit < 0 {
		err := fmt.Errorf("%w: offset and limit must be non-negative", ports.ErrInvalidInput)
		span.RecordError(err)
		span.SetStatus(codes.Error, "invalid_input")
		t.logOutcome(ctx, tc, ToolReadFile, "invalid_input", 0)
		return ReadFileResult{}, err
	}

	target, err := resolveWorkspacePath(t.workspaceDir, args.Path, false)
	if err != nil {
		span.RecordError(err)
		span.SetStatus(codes.Error, "path_escape")
		t.logOutcome(ctx, tc, ToolReadFile, "path_escape", 0)
		return ReadFileResult{}, err
	}

	files := t.box.Files()
	if files == nil {
		err := fmt.Errorf("%w: box files service unavailable", ports.ErrProviderUnavailable)
		span.RecordError(err)
		span.SetStatus(codes.Error, "unavailable")
		t.logOutcome(ctx, tc, ToolReadFile, "error", 0)
		return ReadFileResult{}, err
	}

	res, err := files.Read(ctx, ports.FileReadRequest{
		Path:   target,
		Offset: args.Offset,
		Limit:  args.Limit,
	})
	if err != nil {
		outcome := fileErrOutcome(err)
		span.RecordError(err)
		span.SetStatus(codes.Error, outcome)
		t.logOutcome(ctx, tc, ToolReadFile, outcome, 0)
		return ReadFileResult{}, err
	}
	if res == nil {
		err := errors.New("fs: box files returned nil read result")
		span.RecordError(err)
		span.SetStatus(codes.Error, "error")
		t.logOutcome(ctx, tc, ToolReadFile, "error", 0)
		return ReadFileResult{}, err
	}

	if res.Path != "" && !isWithinWorkspace(res.Path, t.workspaceDir) {
		err := fmt.Errorf("%w: resolved path outside bot workspace", ports.ErrPathEscape)
		span.RecordError(err)
		span.SetStatus(codes.Error, "path_escape")
		t.logOutcome(ctx, tc, ToolReadFile, "path_escape", 0)
		return ReadFileResult{}, err
	}

	resolvedPath := res.Path
	if resolvedPath == "" {
		resolvedPath = target
	}

	span.SetStatus(codes.Ok, "ok")
	t.logOutcome(ctx, tc, ToolReadFile, "ok", 0)
	return ReadFileResult{
		Path:    resolvedPath,
		Content: t.scrub(string(res.Data)),
		Size:    res.Size,
		Offset:  args.Offset,
		EOF:     res.EOF,
	}, nil
}

// WriteFileHandler implements loop.ToolHandler for `write_file`.
func (t *Toolset) WriteFileHandler(ctx context.Context, tc loop.ToolContext) (loop.ToolResult, error) {
	var args WriteFileArgs
	if err := decodeToolArgs(tc.Call.Arguments, &args); err != nil {
		return loop.ToolResult{
			Content: fmt.Sprintf("invalid write_file arguments: %v", err),
			IsError: true,
			Summary: "write_file invalid arguments",
		}, err
	}

	res, err := t.WriteFile(ctx, tc, args)
	if err != nil {
		return loop.ToolResult{
			Content: t.scrub(err.Error()),
			IsError: true,
			Summary: fileErrSummary(ToolWriteFile, err),
		}, err
	}

	payload, marshalErr := json.Marshal(res)
	if marshalErr != nil {
		return loop.ToolResult{
			Content: "failed to encode write_file result",
			IsError: true,
			Summary: "write_file encode error",
		}, marshalErr
	}

	return loop.ToolResult{
		Content:   string(payload),
		IsError:   false,
		ResultRef: res.Path,
		Summary:   fmt.Sprintf("wrote %d bytes", res.BytesWritten),
	}, nil
}

// WriteFile writes a workspace-confined file through ports.Box.Files.
func (t *Toolset) WriteFile(ctx context.Context, tc loop.ToolContext, args WriteFileArgs) (WriteFileResult, error) {
	ctx, span := t.tracer.Start(ctx, "tools.fs.write_file",
		trace.WithAttributes(attribute.String("tool", ToolWriteFile)),
	)
	defer span.End()

	if err := ctx.Err(); err != nil {
		span.RecordError(err)
		span.SetStatus(codes.Error, "cancelled")
		t.logOutcome(ctx, tc, ToolWriteFile, "cancelled", 0)
		return WriteFileResult{}, err
	}
	if strings.TrimSpace(args.Path) == "" {
		err := fmt.Errorf("%w: path is required", ports.ErrInvalidInput)
		span.RecordError(err)
		span.SetStatus(codes.Error, "invalid_input")
		t.logOutcome(ctx, tc, ToolWriteFile, "invalid_input", 0)
		return WriteFileResult{}, err
	}
	if args.Mode > 0o7777 {
		err := fmt.Errorf("%w: file mode out of range", ports.ErrInvalidInput)
		span.RecordError(err)
		span.SetStatus(codes.Error, "invalid_input")
		t.logOutcome(ctx, tc, ToolWriteFile, "invalid_input", 0)
		return WriteFileResult{}, err
	}
	if int64(len(args.Content)) > ports.BoxMaxFileBytes {
		span.RecordError(ports.ErrBoxFileTooLarge)
		span.SetStatus(codes.Error, "file_too_large")
		t.logOutcome(ctx, tc, ToolWriteFile, "file_too_large", 0)
		return WriteFileResult{}, ports.ErrBoxFileTooLarge
	}

	target, err := resolveWorkspacePath(t.workspaceDir, args.Path, false)
	if err != nil {
		span.RecordError(err)
		span.SetStatus(codes.Error, "path_escape")
		t.logOutcome(ctx, tc, ToolWriteFile, "path_escape", 0)
		return WriteFileResult{}, err
	}

	files := t.box.Files()
	if files == nil {
		err := fmt.Errorf("%w: box files service unavailable", ports.ErrProviderUnavailable)
		span.RecordError(err)
		span.SetStatus(codes.Error, "unavailable")
		t.logOutcome(ctx, tc, ToolWriteFile, "error", 0)
		return WriteFileResult{}, err
	}

	if err := t.checkExistingConfinement(ctx, target); err != nil {
		span.RecordError(err)
		span.SetStatus(codes.Error, "path_escape")
		t.logOutcome(ctx, tc, ToolWriteFile, "path_escape", 0)
		return WriteFileResult{}, err
	}

	createParents := true
	if args.CreateParents != nil {
		createParents = *args.CreateParents
	}

	res, err := files.Write(ctx, ports.FileWriteRequest{
		Path:          target,
		Data:          []byte(args.Content),
		Mode:          args.Mode,
		CreateParents: createParents,
	})
	if err != nil {
		outcome := fileErrOutcome(err)
		span.RecordError(err)
		span.SetStatus(codes.Error, outcome)
		t.logOutcome(ctx, tc, ToolWriteFile, outcome, 0)
		return WriteFileResult{}, err
	}
	if res == nil {
		err := errors.New("fs: box files returned nil write result")
		span.RecordError(err)
		span.SetStatus(codes.Error, "error")
		t.logOutcome(ctx, tc, ToolWriteFile, "error", 0)
		return WriteFileResult{}, err
	}
	if res.Path != "" && !isWithinWorkspace(res.Path, t.workspaceDir) {
		err := fmt.Errorf("%w: resolved write path outside bot workspace", ports.ErrPathEscape)
		span.RecordError(err)
		span.SetStatus(codes.Error, "path_escape")
		t.logOutcome(ctx, tc, ToolWriteFile, "path_escape", 0)
		return WriteFileResult{}, err
	}

	span.SetStatus(codes.Ok, "ok")
	t.logOutcome(ctx, tc, ToolWriteFile, "ok", 0)
	return WriteFileResult{
		Path:         res.Path,
		BytesWritten: res.BytesWritten,
		ModTime:      res.ModTime,
	}, nil
}

// ListDirHandler implements loop.ToolHandler for `list_dir`.
func (t *Toolset) ListDirHandler(ctx context.Context, tc loop.ToolContext) (loop.ToolResult, error) {
	var args ListDirArgs
	if err := decodeToolArgs(tc.Call.Arguments, &args); err != nil {
		return loop.ToolResult{
			Content:   fmt.Sprintf("invalid list_dir arguments: %v", err),
			IsError:   true,
			Untrusted: true,
			Source:    "file",
			Summary:   "list_dir invalid arguments",
		}, err
	}

	res, err := t.ListDir(ctx, tc, args)
	if err != nil {
		return loop.ToolResult{
			Content:   t.scrub(err.Error()),
			IsError:   true,
			Untrusted: true,
			Source:    "file",
			Summary:   fileErrSummary(ToolListDir, err),
		}, err
	}

	payload, marshalErr := json.Marshal(res)
	if marshalErr != nil {
		return loop.ToolResult{
			Content:   "failed to encode list_dir result",
			IsError:   true,
			Untrusted: true,
			Source:    "file",
			Summary:   "list_dir encode error",
		}, marshalErr
	}

	return loop.ToolResult{
		Content:   string(payload),
		IsError:   false,
		Untrusted: true,
		Source:    "file",
		ResultRef: res.Path,
		Summary:   fmt.Sprintf("listed %d entries", len(res.Entries)),
	}, nil
}

// ListDir lists entries in a workspace-confined directory through ports.Box.Files.
func (t *Toolset) ListDir(ctx context.Context, tc loop.ToolContext, args ListDirArgs) (ListDirResult, error) {
	ctx, span := t.tracer.Start(ctx, "tools.fs.list_dir",
		trace.WithAttributes(attribute.String("tool", ToolListDir)),
	)
	defer span.End()

	if err := ctx.Err(); err != nil {
		span.RecordError(err)
		span.SetStatus(codes.Error, "cancelled")
		t.logOutcome(ctx, tc, ToolListDir, "cancelled", 0)
		return ListDirResult{}, err
	}

	target, err := resolveWorkspacePath(t.workspaceDir, args.Path, true)
	if err != nil {
		span.RecordError(err)
		span.SetStatus(codes.Error, "path_escape")
		t.logOutcome(ctx, tc, ToolListDir, "path_escape", 0)
		return ListDirResult{}, err
	}

	files := t.box.Files()
	if files == nil {
		err := fmt.Errorf("%w: box files service unavailable", ports.ErrProviderUnavailable)
		span.RecordError(err)
		span.SetStatus(codes.Error, "unavailable")
		t.logOutcome(ctx, tc, ToolListDir, "error", 0)
		return ListDirResult{}, err
	}

	res, err := files.List(ctx, ports.FileListRequest{
		Path:      target,
		Recursive: args.Recursive,
	})
	if err != nil {
		if errors.Is(err, ports.ErrBoxFileNotFound) && target == t.workspaceDir {
			span.SetStatus(codes.Ok, "ok")
			t.logOutcome(ctx, tc, ToolListDir, "ok", 0)
			return ListDirResult{
				Path:    t.workspaceDir,
				Entries: []ports.FileEntry{},
			}, nil
		}
		outcome := fileErrOutcome(err)
		span.RecordError(err)
		span.SetStatus(codes.Error, outcome)
		t.logOutcome(ctx, tc, ToolListDir, outcome, 0)
		return ListDirResult{}, err
	}
	if res == nil {
		err := errors.New("fs: box files returned nil list result")
		span.RecordError(err)
		span.SetStatus(codes.Error, "error")
		t.logOutcome(ctx, tc, ToolListDir, "error", 0)
		return ListDirResult{}, err
	}

	if res.Path != "" && !isWithinWorkspace(res.Path, t.workspaceDir) {
		err := fmt.Errorf("%w: resolved directory outside bot workspace", ports.ErrPathEscape)
		span.RecordError(err)
		span.SetStatus(codes.Error, "path_escape")
		t.logOutcome(ctx, tc, ToolListDir, "path_escape", 0)
		return ListDirResult{}, err
	}

	entries := make([]ports.FileEntry, 0, len(res.Entries))
	for _, entry := range res.Entries {
		if entry.Path != "" && !isWithinWorkspace(entry.Path, t.workspaceDir) {
			continue
		}
		entries = append(entries, entry)
	}

	resolvedPath := res.Path
	if resolvedPath == "" {
		resolvedPath = target
	}

	span.SetStatus(codes.Ok, "ok")
	t.logOutcome(ctx, tc, ToolListDir, "ok", 0)
	return ListDirResult{
		Path:    resolvedPath,
		Entries: entries,
	}, nil
}

// resolveWorkspacePath walks raw step-by-step relative to workspaceDir (or inside workspaceDir
// when absolute) and returns ports.ErrPathEscape if any intermediate or final step escapes
// workspaceDir, uses NUL/backslash characters, or targets workspaceDir when allowRoot is false.
func resolveWorkspacePath(workspaceDir, raw string, allowRoot bool) (string, error) {
	if strings.ContainsRune(raw, '\x00') || strings.ContainsRune(raw, '\\') {
		return "", fmt.Errorf("%w: invalid path characters", ports.ErrPathEscape)
	}
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		if allowRoot {
			return workspaceDir, nil
		}
		return "", fmt.Errorf("%w: empty path", ports.ErrPathEscape)
	}

	var relRaw string
	if strings.HasPrefix(trimmed, "/") {
		switch {
		case trimmed == workspaceDir:
			relRaw = ""
		case strings.HasPrefix(trimmed, workspaceDir+"/"):
			relRaw = strings.TrimPrefix(trimmed, workspaceDir+"/")
		default:
			return "", fmt.Errorf("%w: absolute path outside bot workspace", ports.ErrPathEscape)
		}
	} else {
		relRaw = trimmed
	}

	segments := make([]string, 0, 8)
	for _, part := range strings.Split(relRaw, "/") {
		if part == "" || part == "." {
			continue
		}
		if part == ".." {
			if len(segments) == 0 {
				return "", fmt.Errorf("%w: path escapes bot workspace", ports.ErrPathEscape)
			}
			segments = segments[:len(segments)-1]
			continue
		}
		segments = append(segments, part)
	}

	if len(segments) == 0 {
		if !allowRoot {
			return "", fmt.Errorf("%w: cannot target workspace root directly", ports.ErrPathEscape)
		}
		return workspaceDir, nil
	}

	resolved := workspaceDir + "/" + strings.Join(segments, "/")
	if !isWithinWorkspace(resolved, workspaceDir) {
		return "", fmt.Errorf("%w: resolved path outside bot workspace", ports.ErrPathEscape)
	}
	return resolved, nil
}

func isWithinWorkspace(candidate, workspaceDir string) bool {
	cleaned := path.Clean(candidate)
	return cleaned == workspaceDir || strings.HasPrefix(cleaned, workspaceDir+"/")
}

// checkExistingConfinement inspects target and its existing ancestors up to workspaceDir
// via BoxFiles.Stat (and parent BoxFiles.List when Stat reports ErrBoxFileNotFound to catch
// dangling symlinks) so symlinks inside the workspace pointing outside workspaceDir are
// rejected before write_file or shell cwd uses them.
func (t *Toolset) checkExistingConfinement(ctx context.Context, target string) error {
	files := t.box.Files()
	if files == nil {
		return nil
	}

	cur := target
	for {
		statRes, err := files.Stat(ctx, ports.FileStatRequest{Path: cur})
		if err == nil {
			if statRes != nil && statRes.Entry.Path != "" && !isWithinWorkspace(statRes.Entry.Path, t.workspaceDir) {
				return fmt.Errorf("%w: symlink resolves outside bot workspace", ports.ErrPathEscape)
			}
			break
		}
		if errors.Is(err, ports.ErrPathEscape) {
			return err
		}
		if !errors.Is(err, ports.ErrBoxFileNotFound) {
			// Let the actual operation surface non-confinement errors (e.g. ErrComputerNotRunning).
			return nil
		}
		if cur != t.workspaceDir && t.isDanglingSymlink(ctx, files, cur) {
			return fmt.Errorf("%w: dangling symlink inside bot workspace", ports.ErrPathEscape)
		}
		if cur == t.workspaceDir {
			break
		}
		parent := path.Dir(cur)
		if parent == cur || !isWithinWorkspace(parent, t.workspaceDir) {
			break
		}
		cur = parent
	}
	return nil
}

// isDanglingSymlink detects an entry that appears in its parent directory listing even though
// Stat returned ErrBoxFileNotFound (the signature of a dangling symlink).
func (t *Toolset) isDanglingSymlink(ctx context.Context, files ports.BoxFiles, candidate string) bool {
	parent := path.Dir(candidate)
	if !isWithinWorkspace(parent, t.workspaceDir) {
		return false
	}
	listRes, err := files.List(ctx, ports.FileListRequest{Path: parent})
	if err != nil || listRes == nil {
		return false
	}
	base := path.Base(candidate)
	for _, entry := range listRes.Entries {
		if entry.Path == candidate || entry.Name == base {
			return true
		}
	}
	return false
}

func decodeToolArgs(raw json.RawMessage, dst any) error {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) {
		return nil
	}
	if trimmed[0] != '{' {
		return fmt.Errorf("%w: tool arguments must be a JSON object", ports.ErrInvalidInput)
	}
	dec := json.NewDecoder(bytes.NewReader(trimmed))
	if err := dec.Decode(dst); err != nil {
		return fmt.Errorf("%w: %v", ports.ErrInvalidInput, err)
	}
	var trailing any
	if err := dec.Decode(&trailing); err != io.EOF {
		return fmt.Errorf("%w: unexpected trailing tokens in tool arguments", ports.ErrInvalidInput)
	}
	return nil
}

func fileErrOutcome(err error) string {
	switch {
	case errors.Is(err, ports.ErrPathEscape):
		return "path_escape"
	case errors.Is(err, ports.ErrBoxFileNotFound):
		return "not_found"
	case errors.Is(err, ports.ErrBoxFileTooLarge):
		return "file_too_large"
	case errors.Is(err, context.Canceled), errors.Is(err, context.DeadlineExceeded):
		return "cancelled"
	default:
		return "error"
	}
}

func fileErrSummary(tool string, err error) string {
	switch {
	case errors.Is(err, ports.ErrPathEscape):
		return tool + " path escape"
	case errors.Is(err, ports.ErrBoxFileNotFound):
		return tool + " not found"
	case errors.Is(err, ports.ErrBoxFileTooLarge):
		return tool + " file too large"
	default:
		return tool + " failed"
	}
}
