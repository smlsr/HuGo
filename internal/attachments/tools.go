package attachments

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"mime"
	"os"
	"path/filepath"
	"strings"

	"github.com/hugo-ai/hugo/internal/agent/loop"
	attstore "github.com/hugo-ai/hugo/internal/store/attachments"
	"github.com/hugo-ai/hugo/pkg/ports"
)

const (
	// AttachFileToolName registers the model-callable output attachment tool.
	AttachFileToolName = "attach_file"
	// AttachmentReadToolName registers the model-callable attachment reader tool.
	AttachmentReadToolName = "attachment_read"
)

type routineCtxKey struct{}

// RoutineFireContext attaches routine metadata to ctx when a routine run invokes
// `attach_file`, tagging created outputs with `source=routine_output`, `routine_id`, and `routine_fire_id`.
type RoutineFireContext struct {
	RoutineID string
	FireID    string
}

// WithRoutineFireContext embeds routine fire metadata into ctx.
func WithRoutineFireContext(ctx context.Context, rfc RoutineFireContext) context.Context {
	return context.WithValue(ctx, routineCtxKey{}, rfc)
}

// RoutineFireFromContext extracts routine fire metadata from ctx if present.
func RoutineFireFromContext(ctx context.Context) (RoutineFireContext, bool) {
	if ctx == nil {
		return RoutineFireContext{}, false
	}
	rfc, ok := ctx.Value(routineCtxKey{}).(RoutineFireContext)
	return rfc, ok && rfc.RoutineID != "" && rfc.FireID != ""
}

// ToolConfig configures workspace bounds and secret scrubbing for attachment tools.
type ToolConfig struct {
	WorkspaceDir string
	// WorkspaceDirForCall optionally resolves an isolated workspace directory per
	// tool invocation (e.g. per-account/per-bot isolation on a shared registry).
	// When set and attach_file supplies a file path, any error rejects the path read.
	WorkspaceDirForCall func(ctx context.Context, tc loop.ToolContext) (string, error)
	KnownSecrets        []string
}

var attachFileSchema = json.RawMessage(`{
	"type": "object",
	"properties": {
		"filename": {"type": "string", "description": "Output filename to present to the user."},
		"path": {"type": "string", "description": "Optional workspace-relative path to read bytes from."},
		"content": {"type": "string", "description": "Inline UTF-8 text content when not reading from path."},
		"content_base64": {"type": "string", "description": "Inline base64-encoded binary content."},
		"mime_type": {"type": "string", "description": "MIME type (inferred from filename if omitted)."},
		"role": {"type": "string", "enum": ["artifact", "report", "screenshot", "tool_result", "export"], "description": "Output attachment role."},
		"label": {"type": "string", "description": "Short human-readable label."}
	},
	"required": ["filename"]
}`)

var attachmentReadSchema = json.RawMessage(`{
	"type": "object",
	"properties": {
		"attachment_id": {"type": "string", "description": "Attachment ULID to read."},
		"max_bytes": {"type": "integer", "description": "Maximum bytes to return (default 4096, max 32768)."}
	},
	"required": ["attachment_id"]
}`)

// RegisterTools registers `attach_file` and `attachment_read` onto reg.
func RegisterTools(reg *loop.ToolRegistry, svc *Service, cfg ToolConfig) error {
	if reg == nil || svc == nil {
		return fmt.Errorf("%w: tool registry and attachment service are required", ports.ErrInvalidInput)
	}
	if err := reg.Register(
		AttachFileToolName,
		NewAttachFileHandler(svc, cfg),
		&ports.ToolAnnotations{ReadOnlyHint: false, IdempotentHint: false},
		loop.WithDescription("Attach an output file or report artifact to the current run or routine fire."),
		loop.WithInputSchema(attachFileSchema),
		loop.WithClass(loop.ToolClassBuiltin),
		loop.WithActionKind(ports.ActionKindChange),
	); err != nil {
		return err
	}
	if err := reg.Register(
		AttachmentReadToolName,
		NewAttachmentReadHandler(svc, cfg),
		&ports.ToolAnnotations{ReadOnlyHint: true, IdempotentHint: true},
		loop.WithDescription("Read text content from a task attachment with secret scrubbing and untrusted fencing."),
		loop.WithInputSchema(attachmentReadSchema),
		loop.WithClass(loop.ToolClassBuiltin),
		loop.WithActionKind(ports.ActionKindRead),
	); err != nil {
		return err
	}
	return nil
}

type attachFileArgs struct {
	Filename      string `json:"filename"`
	Path          string `json:"path,omitempty"`
	Content       string `json:"content,omitempty"`
	ContentBase64 string `json:"content_base64,omitempty"`
	MimeType      string `json:"mime_type,omitempty"`
	Role          string `json:"role,omitempty"`
	Label         string `json:"label,omitempty"`
}

// NewAttachFileHandler returns a loop.ToolHandler implementing `attach_file`.
func NewAttachFileHandler(svc *Service, cfg ToolConfig) loop.ToolHandler {
	return func(ctx context.Context, tc loop.ToolContext) (loop.ToolResult, error) {
		var args attachFileArgs
		if err := json.Unmarshal(tc.Call.Arguments, &args); err != nil {
			return loop.ToolResult{Content: "invalid attach_file arguments", IsError: true}, nil
		}

		wsDir := cfg.WorkspaceDir
		if cfg.WorkspaceDirForCall != nil && strings.TrimSpace(args.Path) != "" {
			resolved, rErr := cfg.WorkspaceDirForCall(ctx, tc)
			if rErr != nil {
				return loop.ToolResult{Content: rErr.Error(), IsError: true}, nil
			}
			wsDir = resolved
		}
		data, resolvedName, err := loadAttachmentPayload(args, wsDir, svc.MaxBytes())
		if err != nil {
			return loop.ToolResult{Content: err.Error(), IsError: true}, nil
		}
		filename := firstNonEmpty(args.Filename, resolvedName)
		mt := strings.TrimSpace(args.MimeType)
		if mt == "" {
			mt = inferMimeType(filename)
		}
		role := strings.TrimSpace(args.Role)
		if role == "" {
			role = "artifact"
		}

		source := "tool"
		var routineID, fireID string
		if rfc, ok := RoutineFireFromContext(ctx); ok {
			source = "routine_output"
			routineID = rfc.RoutineID
			fireID = rfc.FireID
		}

		acctCtx := ctx
		if _, err := ports.RequireAccount(acctCtx); err != nil && tc.AccountID != "" {
			acctCtx = ports.WithAccount(acctCtx, tc.AccountID)
		}

		att, err := svc.UploadAndAttach(acctCtx, UploadRequest{
			BotID:          tc.BotID,
			RunID:          tc.RunID,
			ConversationID: tc.ConversationID,
			RoutineID:      routineID,
			RoutineFireID:  fireID,
			Direction:      "output",
			Role:           role,
			Source:         source,
			Filename:       filename,
			MimeType:       mt,
			Label:          args.Label,
			Data:           data,
			Actor:          Actor{Kind: "bot", ID: firstNonEmpty(tc.BotID, "bot")},
		})
		if err != nil {
			return loop.ToolResult{Content: err.Error(), IsError: true}, nil
		}

		outJSON, _ := json.Marshal(map[string]any{
			"attachment_id": att.ID,
			"filename":      att.Filename,
			"mime_type":     att.MimeType,
			"size_bytes":    att.SizeBytes,
			"sha256":        att.BlobSHA256,
			"role":          att.Role,
			"source":        att.Source,
			"path":          WorkspacePath(att.ID, att.Filename),
		})
		return loop.ToolResult{
			Content:   string(outJSON),
			Summary:   fmt.Sprintf("attached %s (%d bytes)", att.Filename, att.SizeBytes),
			ResultRef: WorkspacePath(att.ID, att.Filename),
			Metadata: map[string]string{
				"attachment_id": att.ID,
				"sha256":        att.BlobSHA256,
			},
		}, nil
	}
}

type attachmentReadArgs struct {
	AttachmentID string `json:"attachment_id"`
	MaxBytes     int    `json:"max_bytes,omitempty"`
}

// NewAttachmentReadHandler returns a loop.ToolHandler implementing `attachment_read`.
func NewAttachmentReadHandler(svc *Service, cfg ToolConfig) loop.ToolHandler {
	return func(ctx context.Context, tc loop.ToolContext) (loop.ToolResult, error) {
		var args attachmentReadArgs
		if err := json.Unmarshal(tc.Call.Arguments, &args); err != nil {
			return loop.ToolResult{Content: "invalid attachment_read arguments", IsError: true}, nil
		}
		acctCtx := ctx
		if _, err := ports.RequireAccount(acctCtx); err != nil && tc.AccountID != "" {
			acctCtx = ports.WithAccount(acctCtx, tc.AccountID)
		}
		maxB := args.MaxBytes
		if maxB <= 0 {
			maxB = DefaultMaxExtractBytes
		}
		if maxB > 32768 {
			maxB = 32768
		}
		content, err := svc.ReadContent(acctCtx, args.AttachmentID, int64(maxB)+scrubLookaheadBytes+1)
		if err != nil {
			return loop.ToolResult{Content: err.Error(), IsError: true}, nil
		}
		scrubbed, truncated, readErr := scrubbedExtract(content.Body, maxB, cfg.KnownSecrets)
		_ = content.Body.Close()
		if readErr != nil {
			return loop.ToolResult{Content: readErr.Error(), IsError: true}, nil
		}
		if truncated {
			scrubbed += "\n...[truncated]"
		}
		trust := "trusted"
		if content.Attachment.Tainted {
			trust = "untrusted"
		}
		fenced := FenceAttachmentText(content.Attachment.ID, content.Attachment.Filename, trust, scrubbed)
		return loop.ToolResult{
			Content:   fenced,
			Untrusted: content.Attachment.Tainted,
			Source:    "file",
			Summary:   fmt.Sprintf("read %s (%d bytes)", content.Attachment.Filename, len(scrubbed)),
		}, nil
	}
}

func loadAttachmentPayload(args attachFileArgs, workspaceDir string, maxBytes int64) ([]byte, string, error) {
	switch {
	case strings.TrimSpace(args.Path) != "":
		if strings.TrimSpace(workspaceDir) == "" {
			return nil, "", fmt.Errorf("workspace directory not configured for path attachment")
		}
		rawPath := strings.TrimSpace(args.Path)
		normalized := strings.ReplaceAll(rawPath, "\\", "/")
		if filepath.IsAbs(rawPath) || strings.HasPrefix(normalized, "/") {
			return nil, "", fmt.Errorf("attachment path escapes workspace root")
		}
		cleanRel := filepath.Clean(filepath.FromSlash(normalized))
		if cleanRel == "." || cleanRel == ".." || strings.HasPrefix(cleanRel, ".."+string(filepath.Separator)) || filepath.IsAbs(cleanRel) {
			return nil, "", fmt.Errorf("attachment path escapes workspace root")
		}
		absRoot, err := filepath.Abs(workspaceDir)
		if err != nil {
			return nil, "", err
		}
		root, err := os.OpenRoot(absRoot)
		if err != nil {
			return nil, "", fmt.Errorf("open workspace root: %w", err)
		}
		defer func() { _ = root.Close() }()

		f, err := root.Open(cleanRel)
		if err != nil {
			return nil, "", fmt.Errorf("open attachment file: %w", err)
		}
		defer func() { _ = f.Close() }()

		info, err := f.Stat()
		if err != nil {
			return nil, "", fmt.Errorf("stat attachment file: %w", err)
		}
		if !info.Mode().IsRegular() {
			return nil, "", fmt.Errorf("attachment path is not a regular file")
		}
		if info.Size() <= 0 || info.Size() > maxBytes {
			return nil, "", fmt.Errorf("attachment file size (%d bytes) out of allowed bounds", info.Size())
		}
		data, err := io.ReadAll(io.LimitReader(f, maxBytes+1))
		if err != nil {
			return nil, "", fmt.Errorf("read attachment file: %w", err)
		}
		if len(data) == 0 || int64(len(data)) > maxBytes {
			return nil, "", fmt.Errorf("attachment file size (%d bytes) out of allowed bounds", len(data))
		}
		return data, filepath.Base(cleanRel), nil
	case strings.TrimSpace(args.ContentBase64) != "":
		data, err := base64.StdEncoding.DecodeString(strings.TrimSpace(args.ContentBase64))
		if err != nil {
			return nil, "", fmt.Errorf("invalid base64 content: %w", err)
		}
		return data, "", nil
	case args.Content != "":
		return []byte(args.Content), "", nil
	default:
		return nil, "", fmt.Errorf("attach_file requires path, content, or content_base64")
	}
}

func inferMimeType(filename string) string {
	ext := strings.ToLower(filepath.Ext(filename))
	switch ext {
	case ".md", ".markdown":
		return "text/markdown"
	case ".csv":
		return "text/csv"
	case ".json":
		return "application/json"
	case ".txt", ".log":
		return "text/plain"
	case ".pdf":
		return "application/pdf"
	case ".png":
		return "image/png"
	case ".jpg", ".jpeg":
		return "image/jpeg"
	}
	if mt := mime.TypeByExtension(ext); mt != "" {
		return mt
	}
	return "application/octet-stream"
}

// MediaLine represents one `MEDIA: <path>` directive parsed from a model reply (D-081).
type MediaLine struct {
	Path  string
	Label string
}

// ParseMediaLines extracts `MEDIA: <path>` or `MEDIA: <path> | <label>` lines
// from reply text and returns the cleaned reply alongside the parsed lines.
func ParseMediaLines(reply string) (string, []MediaLine) {
	if !strings.Contains(reply, "MEDIA:") {
		return reply, nil
	}
	rawLines := strings.Split(reply, "\n")
	kept := make([]string, 0, len(rawLines))
	var refs []MediaLine
	for _, line := range rawLines {
		trimmed := strings.TrimSpace(line)
		if strings.HasPrefix(trimmed, "MEDIA:") {
			rest := strings.TrimSpace(strings.TrimPrefix(trimmed, "MEDIA:"))
			if rest != "" {
				var pathPart, labelPart string
				if idx := strings.IndexByte(rest, '|'); idx >= 0 {
					pathPart = strings.TrimSpace(rest[:idx])
					labelPart = strings.TrimSpace(rest[idx+1:])
				} else {
					pathPart = rest
				}
				if pathPart != "" {
					refs = append(refs, MediaLine{Path: pathPart, Label: labelPart})
					continue
				}
			}
		}
		kept = append(kept, line)
	}
	return strings.TrimSpace(strings.Join(kept, "\n")), refs
}

// MaterializeMediaLines uploads workspace files referenced by `MEDIA:` reply
// lines into ports.Blobs and records them as output task_attachments.
func (s *Service) MaterializeMediaLines(
	ctx context.Context,
	workspaceDir string,
	refs []MediaLine,
	meta UploadRequest,
) ([]attstore.TaskAttachment, error) {
	if len(refs) == 0 || strings.TrimSpace(workspaceDir) == "" {
		return nil, nil
	}
	created := make([]attstore.TaskAttachment, 0, len(refs))
	for _, ref := range refs {
		data, baseName, err := loadAttachmentPayload(attachFileArgs{Path: ref.Path}, workspaceDir, s.MaxBytes())
		if err != nil {
			return created, err
		}
		req := meta
		req.Direction = "output"
		if req.Role == "" {
			req.Role = "artifact"
		}
		if req.Source == "" {
			if req.RoutineFireID != "" {
				req.Source = "routine_output"
			} else {
				req.Source = "tool"
			}
		}
		req.Filename = baseName
		req.MimeType = inferMimeType(baseName)
		req.Label = ref.Label
		req.Data = data
		att, err := s.UploadAndAttach(ctx, req)
		if err != nil {
			return created, err
		}
		created = append(created, att)
	}
	return created, nil
}

// ParseReplySentinel parses the CR-018 unattended reply contract sentinel
// (`[SILENT]`, `NEEDS INPUT:`, `[RUN_FAILURE]`, or `none`) from a routine reply.
func ParseReplySentinel(reply string) (sentinel string, cleanedSummary string) {
	trimmed := strings.TrimSpace(reply)
	if trimmed == "" {
		return "none", ""
	}
	upper := strings.ToUpper(trimmed)
	switch {
	case trimmed == "[SILENT]" || strings.HasPrefix(upper, "[SILENT]"):
		rest := strings.TrimSpace(trimmed[len("[SILENT]"):])
		return "silent", rest
	case strings.HasPrefix(upper, "NEEDS INPUT:"):
		rest := strings.TrimSpace(trimmed[len("NEEDS INPUT:"):])
		return "needs_input", rest
	case strings.HasPrefix(upper, "[RUN_FAILURE]"):
		rest := strings.TrimSpace(trimmed[len("[RUN_FAILURE]"):])
		return "failure", rest
	default:
		return "none", trimmed
	}
}
