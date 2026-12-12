package toolpolicy

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"image"
	_ "image/gif"
	"image/jpeg"
	"image/png"
	"log/slog"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"strings"
	"sync/atomic"
	"unicode/utf8"

	"github.com/hugo-ai/hugo/internal/agent/loop"
	"github.com/hugo-ai/hugo/internal/telemetry"
	"github.com/hugo-ai/hugo/pkg/ports"
)

const (
	// DefaultMaxTextBytes is the 64 KB limit above which MCP text results are
	// offloaded to the bot's workspace with head, tail, and file pointer
	// (docs/spec/DESIGN.md §12).
	DefaultMaxTextBytes = 64 * 1024
	// DefaultHeadBytes is the UTF-8-safe head preview size retained inline.
	DefaultHeadBytes = 8 * 1024
	// DefaultTailBytes is the UTF-8-safe tail preview size retained inline.
	DefaultTailBytes = 8 * 1024

	// DefaultMaxStructuredBytes is the 64 KB limit up to which structuredContent
	// JSON is kept verbatim inline (docs/spec/DESIGN.md §12).
	DefaultMaxStructuredBytes = 64 * 1024

	// DefaultMaxImageDimension bounds width and height when downscaling images.
	DefaultMaxImageDimension = 1568
	// DefaultMaxImageBytes bounds the encoded inline size of a single image.
	DefaultMaxImageBytes = 512 * 1024
	// DefaultMaxImagePixels guards image decoding against decompression bombs.
	DefaultMaxImagePixels = 64_000_000
	// DefaultMaxRawImageBytes caps raw inbound image bytes before decoding.
	DefaultMaxRawImageBytes = 20 * 1024 * 1024

	toolResultsSubdir = "tool-results"
	redactedToken     = "[REDACTED]"
)

var (
	// ErrNoWorkspaceWriter is returned when an oversized MCP result needs to be
	// saved to the workspace but no WorkspaceWriter was configured.
	ErrNoWorkspaceWriter = errors.New("mcp toolpolicy: workspace writer is required to offload oversized result")
	// ErrInvalidWorkspacePath is returned when a workspace file path escapes confinement.
	ErrInvalidWorkspacePath = errors.New("mcp toolpolicy: invalid workspace path")
)

var localTmpSeq atomic.Uint64

// WorkspaceWriter persists offloaded MCP results inside the bot's workspace and
// returns the persisted workspace path included in the inline pointer.
// Both contextasm.LocalWorkspaceWriter and contextasm.BoxWorkspaceWriter
// satisfy this interface directly.
type WorkspaceWriter interface {
	WriteFile(ctx context.Context, relPath string, data []byte) (fullPath string, err error)
}

// LocalWorkspaceWriter persists offloaded MCP results atomically inside rootDir
// using os.Root path confinement.
type LocalWorkspaceWriter struct {
	rootDir string
}

// NewLocalWorkspaceWriter returns a WorkspaceWriter confined to rootDir.
func NewLocalWorkspaceWriter(rootDir string) *LocalWorkspaceWriter {
	return &LocalWorkspaceWriter{rootDir: rootDir}
}

// WriteFile atomically writes data to relPath inside rootDir and returns the
// full persisted path.
func (w *LocalWorkspaceWriter) WriteFile(ctx context.Context, relPath string, data []byte) (string, error) {
	if err := ctx.Err(); err != nil {
		return "", err
	}
	if w == nil || strings.TrimSpace(w.rootDir) == "" {
		return "", ErrInvalidWorkspacePath
	}
	cleanRel, err := validateRelWorkspacePath(relPath)
	if err != nil {
		return "", err
	}
	absRoot, err := filepath.Abs(w.rootDir)
	if err != nil {
		return "", fmt.Errorf("mcp toolpolicy: resolve workspace root: %w", err)
	}
	if err := os.MkdirAll(absRoot, 0o750); err != nil {
		return "", fmt.Errorf("mcp toolpolicy: create workspace root: %w", err)
	}
	root, err := os.OpenRoot(absRoot)
	if err != nil {
		return "", fmt.Errorf("mcp toolpolicy: open workspace root: %w", err)
	}
	defer root.Close()

	relOS := filepath.FromSlash(cleanRel)
	if dir := filepath.Dir(relOS); dir != "." && dir != "" {
		if err := root.MkdirAll(dir, 0o750); err != nil {
			return "", fmt.Errorf("mcp toolpolicy: create workspace subdir: %w", err)
		}
	}

	sum := sha256.Sum256(data)
	tmpName := filepath.Join(
		filepath.Dir(relOS),
		fmt.Sprintf(".tmp-%d-%d-%s", os.Getpid(), localTmpSeq.Add(1), hex.EncodeToString(sum[:6])),
	)
	f, err := root.OpenFile(tmpName, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o600)
	if err != nil {
		return "", fmt.Errorf("mcp toolpolicy: create temp workspace file: %w", err)
	}
	if _, err := f.Write(data); err != nil {
		_ = f.Close()
		_ = root.Remove(tmpName)
		return "", fmt.Errorf("mcp toolpolicy: write workspace file: %w", err)
	}
	if err := f.Close(); err != nil {
		_ = root.Remove(tmpName)
		return "", fmt.Errorf("mcp toolpolicy: close workspace file: %w", err)
	}
	if err := root.Rename(tmpName, relOS); err != nil {
		_ = root.Remove(tmpName)
		return "", fmt.Errorf("mcp toolpolicy: commit workspace file: %w", err)
	}
	return filepath.Join(absRoot, relOS), nil
}

// BoxWorkspaceWriter persists offloaded MCP results inside a companion computer
// workspace through ports.BoxFiles.
type BoxWorkspaceWriter struct {
	files   ports.BoxFiles
	baseDir string
}

// NewBoxWorkspaceWriter constructs a WorkspaceWriter backed by ports.BoxFiles
// rooted at baseDir (defaulting to /home/hugo/workspace).
func NewBoxWorkspaceWriter(files ports.BoxFiles, baseDir string) *BoxWorkspaceWriter {
	base := strings.TrimSpace(baseDir)
	if base == "" {
		base = path.Join(ports.BoxHomeDir, "workspace")
	}
	return &BoxWorkspaceWriter{
		files:   files,
		baseDir: path.Clean(base),
	}
}

// WriteFile writes data under baseDir via ports.BoxFiles.Write.
func (w *BoxWorkspaceWriter) WriteFile(ctx context.Context, relPath string, data []byte) (string, error) {
	if err := ctx.Err(); err != nil {
		return "", err
	}
	if w == nil || w.files == nil {
		return "", ErrNoWorkspaceWriter
	}
	cleanRel, err := validateRelWorkspacePath(relPath)
	if err != nil {
		return "", err
	}
	target := path.Join(w.baseDir, cleanRel)
	if target != ports.BoxHomeDir && !strings.HasPrefix(target, ports.BoxHomeDir+"/") {
		return "", ErrInvalidWorkspacePath
	}
	res, err := w.files.Write(ctx, ports.FileWriteRequest{
		Path:          target,
		Data:          append([]byte(nil), data...),
		Mode:          0o600,
		CreateParents: true,
	})
	if err != nil {
		return "", fmt.Errorf("mcp toolpolicy: write box workspace file: %w", err)
	}
	return res.Path, nil
}

// LimiterOption configures a Limiter created by NewLimiter.
type LimiterOption func(*Limiter)

// WithWorkspace sets the WorkspaceWriter used to save oversized results (>64 KB).
func WithWorkspace(w WorkspaceWriter) LimiterOption {
	return func(l *Limiter) {
		l.workspace = w
	}
}

// WithMaxTextBytes overrides DefaultMaxTextBytes (64 KB) when positive.
func WithMaxTextBytes(n int) LimiterOption {
	return func(l *Limiter) {
		if n > 0 {
			l.maxTextBytes = n
		}
	}
}

// WithHeadTailBytes overrides DefaultHeadBytes and DefaultTailBytes when positive.
func WithHeadTailBytes(head, tail int) LimiterOption {
	return func(l *Limiter) {
		if head > 0 {
			l.headBytes = head
		}
		if tail > 0 {
			l.tailBytes = tail
		}
	}
}

// WithMaxStructuredBytes overrides DefaultMaxStructuredBytes (64 KB) when positive.
func WithMaxStructuredBytes(n int) LimiterOption {
	return func(l *Limiter) {
		if n > 0 {
			l.maxStructuredBytes = n
		}
	}
}

// WithImageLimits overrides DefaultMaxImageDimension and DefaultMaxImageBytes when positive.
func WithImageLimits(maxDim, maxBytes int) LimiterOption {
	return func(l *Limiter) {
		if maxDim > 0 {
			l.maxImageDimension = maxDim
		}
		if maxBytes > 0 {
			l.maxImageBytes = maxBytes
		}
	}
}

// WithRedactor registers an additional secret redaction function applied before
// writing offloaded files or returning inline content to the model.
func WithRedactor(fn func(string) string) LimiterOption {
	return func(l *Limiter) {
		l.redactor = fn
	}
}

// WithKnownSecrets registers literal secret values (also scrubbed in URL-encoded
// and base64 forms) that must never reach the model or offloaded workspace files.
func WithKnownSecrets(secrets ...string) LimiterOption {
	return func(l *Limiter) {
		for _, s := range secrets {
			if len(s) >= 4 {
				l.knownSecrets = append(l.knownSecrets, s)
			}
		}
	}
}

// WithLimiterLogger attaches a structured slog.Logger for mcp.mcp_policy logs.
func WithLimiterLogger(logger *slog.Logger) LimiterOption {
	return func(l *Limiter) {
		l.logger = logger
	}
}

// WithLimiterTelemetry wires the structured logger from telemetry.Providers.
func WithLimiterTelemetry(p *telemetry.Providers) LimiterOption {
	return func(l *Limiter) {
		if p != nil && p.Logger != nil {
			l.logger = p.Logger
		}
	}
}

// LimitInput describes one raw MCP tool invocation result to bound and sanitize.
type LimitInput struct {
	AccountID  string
	BotID      string
	RunID      string
	ServerName string
	ToolName   string
	CallID     string
	Result     *ports.MCPToolResult
}

// ImageMeta reports dimensions and byte lengths for one processed image item.
type ImageMeta struct {
	OriginalWidth  int
	OriginalHeight int
	Width          int
	Height         int
	OriginalBytes  int
	FinalBytes     int
	MIMEType       string
	Downscaled     bool
	OffloadedPath  string
}

// LimitedResult is the bounded, secret-redacted, untrusted MCP tool output safe
// to pass back to the model and agent run loop.
type LimitedResult struct {
	// Text is the inline text shown to the model (<= MaxTextBytes). When
	// Offloaded is true, Text contains the head, tail, and workspace FilePath.
	Text string
	// Head is the UTF-8-safe head excerpt when Offloaded is true.
	Head string
	// Tail is the UTF-8-safe tail excerpt when Offloaded is true.
	Tail string
	// FilePath is the workspace file path holding the full output when Offloaded is true.
	FilePath string
	// Offloaded reports whether text output exceeded MaxTextBytes and was saved to workspace.
	Offloaded bool
	// OriginalTextBytes is the full byte length of the redacted text output.
	OriginalTextBytes int

	// StructuredContent holds the verbatim JSON payload when its size is within
	// MaxStructuredBytes (<= 64 KB). Nil when absent or offloaded.
	StructuredContent json.RawMessage
	// StructuredVerbatim reports whether StructuredContent was preserved verbatim inline.
	StructuredVerbatim bool
	// StructuredOffloaded reports whether StructuredContent exceeded MaxStructuredBytes and was saved to workspace.
	StructuredOffloaded bool
	// StructuredFilePath is the workspace path when StructuredOffloaded is true.
	StructuredFilePath string
	// StructuredSummary holds the head/tail/pointer text when StructuredOffloaded is true.
	StructuredSummary string

	// Content holds the bounded MCPContent items (text, downscaled images, resources).
	Content []ports.MCPContent
	// Images reports per-image downscale/offload telemetry.
	Images []ImageMeta
	// ImagesDownscaled counts how many image items were downscaled.
	ImagesDownscaled int

	// IsError preserves MCPToolResult.IsError.
	IsError bool
	// Untrusted is ALWAYS true for MCP results (DOMAIN-FLOWS.md F2).
	Untrusted bool
	// Source identifies the untrusted MCP origin ("mcp:<server>" or "mcp").
	Source string
}

// FormatForModel renders the bounded inline representation handed to the model,
// preserving verbatim structured content when within the limit.
func (r LimitedResult) FormatForModel() string {
	var parts []string
	if r.Text != "" {
		parts = append(parts, r.Text)
	}
	if len(r.StructuredContent) > 0 {
		parts = append(parts, string(r.StructuredContent))
	} else if r.StructuredSummary != "" {
		parts = append(parts, r.StructuredSummary)
	}
	return strings.Join(parts, "\n")
}

// ToLoopToolResult converts r into a loop.ToolResult tagged Untrusted=true with
// ResultRef pointing at any offloaded workspace file.
func (r LimitedResult) ToLoopToolResult() loop.ToolResult {
	ref := r.FilePath
	if ref == "" {
		ref = r.StructuredFilePath
	}
	return loop.ToolResult{
		Content:   r.FormatForModel(),
		IsError:   r.IsError,
		Untrusted: true,
		Source:    r.Source,
		ResultRef: ref,
	}
}

// Limiter enforces HUGO's MCP result limits (docs/spec/DESIGN.md §12):
//   - Text results over 64 KB are saved to the workspace and replaced with a
//     UTF-8-safe head, tail, and file pointer.
//   - Images exceeding dimension or byte caps are downscaled preserving aspect ratio.
//   - StructuredContent JSON is kept verbatim up to 64 KB, and offloaded with
//     head/tail/pointer above the limit.
//   - Secrets are scrubbed before saving or returning, and every result is
//     unconditionally marked Untrusted=true.
type Limiter struct {
	workspace          WorkspaceWriter
	maxTextBytes       int
	headBytes          int
	tailBytes          int
	maxStructuredBytes int
	maxImageDimension  int
	maxImageBytes      int
	maxImagePixels     int64
	maxRawImageBytes   int
	redactor           func(string) string
	knownSecrets       []string
	logger             *slog.Logger
}

// NewLimiter constructs a Limiter with HUGO's default 64 KB text/structured
// limits and 1568 px / 512 KB image limits.
func NewLimiter(opts ...LimiterOption) *Limiter {
	l := &Limiter{
		maxTextBytes:       DefaultMaxTextBytes,
		headBytes:          DefaultHeadBytes,
		tailBytes:          DefaultTailBytes,
		maxStructuredBytes: DefaultMaxStructuredBytes,
		maxImageDimension:  DefaultMaxImageDimension,
		maxImageBytes:      DefaultMaxImageBytes,
		maxImagePixels:     DefaultMaxImagePixels,
		maxRawImageBytes:   DefaultMaxRawImageBytes,
	}
	for _, opt := range opts {
		if opt != nil {
			opt(l)
		}
	}
	return l
}

// Apply bounds, downscales, redacts, and untrusted-tags in.Result.
func (l *Limiter) Apply(ctx context.Context, in LimitInput) (LimitedResult, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return LimitedResult{}, err
	}

	src := "mcp"
	if s := strings.TrimSpace(in.ServerName); s != "" {
		src = "mcp:" + s
	}

	out := LimitedResult{
		Untrusted: true,
		Source:    src,
	}
	if in.Result == nil {
		return out, nil
	}
	out.IsError = in.Result.IsError

	callToken := in.CallID
	if strings.TrimSpace(callToken) == "" {
		callToken = in.ToolName
	}

	// 1. Collect textual items and process images/binary resources.
	var textParts []string
	var nonTextContent []ports.MCPContent
	imgIdx := 0

	for _, item := range in.Result.Content {
		switch strings.ToLower(strings.TrimSpace(item.Type)) {
		case "", "text":
			redacted := l.redactText(item.Text)
			if redacted != "" {
				textParts = append(textParts, redacted)
			}

		case "image":
			imgIdx++
			procItem, meta, err := l.processImage(ctx, callToken, imgIdx, item)
			if err != nil {
				return LimitedResult{}, err
			}
			out.Images = append(out.Images, meta)
			if meta.Downscaled {
				out.ImagesDownscaled++
			}
			if procItem.Type == "text" {
				textParts = append(textParts, procItem.Text)
			} else {
				nonTextContent = append(nonTextContent, procItem)
			}

		case "resource":
			if item.Resource != nil && item.Resource.Text != "" {
				redacted := l.redactText(item.Resource.Text)
				textParts = append(textParts, redacted)
			} else {
				cp := item
				if item.Resource != nil {
					resCopy := *item.Resource
					if len(resCopy.Blob) > 0 {
						resCopy.Blob = append([]byte(nil), resCopy.Blob...)
					}
					cp.Resource = &resCopy
				}
				nonTextContent = append(nonTextContent, cp)
			}

		default:
			if item.Text != "" {
				textParts = append(textParts, l.redactText(item.Text))
			} else {
				cp := item
				if len(item.Data) > 0 {
					cp.Data = append([]byte(nil), item.Data...)
				}
				nonTextContent = append(nonTextContent, cp)
			}
		}
	}

	// 2. Enforce 64 KB limit across combined textual output.
	fullText := strings.Join(textParts, "\n")
	out.OriginalTextBytes = len(fullText)

	if len(fullText) > l.maxTextBytes {
		preview, head, tail, savedPath, err := l.offloadText(ctx, callToken, "txt", fullText, l.maxTextBytes)
		if err != nil {
			return LimitedResult{}, err
		}
		out.Text = preview
		out.Head = head
		out.Tail = tail
		out.FilePath = savedPath
		out.Offloaded = true
	} else {
		out.Text = fullText
	}

	if out.Text != "" {
		out.Content = append(out.Content, ports.MCPContent{
			Type: "text",
			Text: out.Text,
		})
	}
	out.Content = append(out.Content, nonTextContent...)

	// 3. Preserve StructuredContent verbatim up to MaxStructuredBytes (64 KB).
	if len(in.Result.StructuredContent) > 0 {
		rawStruct := append(json.RawMessage(nil), in.Result.StructuredContent...)
		// Only rewrite StructuredContent if secret redaction actually changes bytes;
		// otherwise keep exact verbatim bytes (preserving key order and formatting).
		rawStr := string(rawStruct)
		if redacted := l.redactText(rawStr); redacted != rawStr {
			rawStruct = json.RawMessage(redacted)
		}

		if len(rawStruct) <= l.maxStructuredBytes {
			out.StructuredContent = rawStruct
			out.StructuredVerbatim = true
		} else {
			summary, _, _, savedPath, err := l.offloadText(ctx, callToken+"-structured", "json", string(rawStruct), l.maxStructuredBytes)
			if err != nil {
				return LimitedResult{}, err
			}
			out.StructuredOffloaded = true
			out.StructuredFilePath = savedPath
			out.StructuredSummary = summary
		}
	}

	l.logApplied(ctx, in, out)
	return out, nil
}

func (l *Limiter) offloadText(
	ctx context.Context,
	token string,
	ext string,
	fullContent string,
	limitBytes int,
) (preview, head, tail, fullPath string, err error) {
	if l.workspace == nil {
		return "", "", "", "", ErrNoWorkspaceWriter
	}
	sum := sha256.Sum256([]byte(fullContent))
	safeID := sanitizeFilenameToken(token)
	relPath := path.Join(toolResultsSubdir, fmt.Sprintf("%s-%s.%s", safeID, hex.EncodeToString(sum[:6]), ext))

	fullPath, err = l.workspace.WriteFile(ctx, relPath, []byte(fullContent))
	if err != nil {
		return "", "", "", "", err
	}

	headLimit := l.headBytes
	if headLimit <= 0 {
		headLimit = DefaultHeadBytes
	}
	tailLimit := l.tailBytes
	if tailLimit <= 0 {
		tailLimit = DefaultTailBytes
	}

	const framingAllowance = 512
	avail := limitBytes - framingAllowance
	if avail < 64 {
		avail = limitBytes / 2
	}
	if headLimit+tailLimit > avail {
		headLimit = avail / 2
		tailLimit = avail - headLimit
	}

	head = sliceHeadUTF8(fullContent, headLimit)
	tail = sliceTailUTF8(fullContent, tailLimit)
	omitted := len(fullContent) - len(head) - len(tail)
	if omitted < 0 {
		omitted = 0
	}

	var b strings.Builder
	b.Grow(len(head) + len(tail) + len(fullPath)*2 + 256)
	fmt.Fprintf(&b, "[MCP tool result truncated: %d bytes exceeded %d-byte limit. Full output saved to: %s]\n\n",
		len(fullContent), limitBytes, fullPath)
	fmt.Fprintf(&b, "--- HEAD (%d bytes) ---\n", len(head))
	b.WriteString(head)
	fmt.Fprintf(&b, "\n\n--- ... omitted %d bytes (read %s for full output) ... ---\n\n", omitted, fullPath)
	fmt.Fprintf(&b, "--- TAIL (%d bytes) ---\n", len(tail))
	b.WriteString(tail)

	return b.String(), head, tail, fullPath, nil
}

func (l *Limiter) processImage(
	ctx context.Context,
	callToken string,
	idx int,
	item ports.MCPContent,
) (ports.MCPContent, ImageMeta, error) {
	raw := item.Data
	meta := ImageMeta{
		OriginalBytes: len(raw),
		FinalBytes:    len(raw),
		MIMEType:      item.MIMEType,
	}
	if len(raw) == 0 {
		return ports.MCPContent{
			Type: "text",
			Text: "[MCP image omitted: empty image payload]",
		}, meta, nil
	}

	if len(raw) > l.maxRawImageBytes {
		return l.offloadOrOmitImage(ctx, callToken, idx, item, meta, "image exceeds maximum raw byte cap")
	}

	cfg, format, err := image.DecodeConfig(bytes.NewReader(raw))
	if err != nil || cfg.Width <= 0 || cfg.Height <= 0 {
		if len(raw) <= l.maxImageBytes {
			// Unknown/non-stdlib format within byte cap (e.g. WebP): pass through safely.
			cp := item
			cp.Data = append([]byte(nil), raw...)
			return cp, meta, nil
		}
		return l.offloadOrOmitImage(ctx, callToken, idx, item, meta, "unsupported or invalid oversized image")
	}

	meta.OriginalWidth = cfg.Width
	meta.OriginalHeight = cfg.Height
	meta.Width = cfg.Width
	meta.Height = cfg.Height
	if meta.MIMEType == "" {
		meta.MIMEType = mimeForFormat(format)
	}

	if int64(cfg.Width)*int64(cfg.Height) > l.maxImagePixels {
		return l.offloadOrOmitImage(ctx, callToken, idx, item, meta, "image dimensions exceed pixel safety cap")
	}

	// Already within both dimension and byte limits: return untouched.
	if cfg.Width <= l.maxImageDimension && cfg.Height <= l.maxImageDimension && len(raw) <= l.maxImageBytes {
		cp := item
		cp.Data = append([]byte(nil), raw...)
		cp.MIMEType = meta.MIMEType
		return cp, meta, nil
	}

	srcImg, _, err := image.Decode(bytes.NewReader(raw))
	if err != nil {
		return l.offloadOrOmitImage(ctx, callToken, idx, item, meta, "failed to decode image for downscaling")
	}

	dstW, dstH := fitDimensions(cfg.Width, cfg.Height, l.maxImageDimension)
	var resized *image.NRGBA
	if dstW < cfg.Width || dstH < cfg.Height {
		resized = downscaleImage(srcImg, dstW, dstH)
		meta.Downscaled = true
	} else {
		resized = toNRGBA(srcImg)
	}

	encoded, outMIME, err := encodeBoundedImage(resized, format, l.maxImageBytes)
	if err != nil {
		return l.offloadOrOmitImage(ctx, callToken, idx, item, meta, "failed to re-encode downscaled image")
	}

	// If still above byte limit, progressively halve dimensions until it fits.
	for len(encoded) > l.maxImageBytes && (dstW > 64 || dstH > 64) {
		dstW = max(dstW/2, 1)
		dstH = max(dstH/2, 1)
		resized = downscaleImage(resized, dstW, dstH)
		meta.Downscaled = true
		encoded, outMIME, err = encodeBoundedImage(resized, "jpeg", l.maxImageBytes)
		if err != nil {
			break
		}
	}

	if len(encoded) > l.maxImageBytes {
		return l.offloadOrOmitImage(ctx, callToken, idx, item, meta, "downscaled image still exceeds byte cap")
	}

	meta.Width = dstW
	meta.Height = dstH
	meta.FinalBytes = len(encoded)
	meta.MIMEType = outMIME
	if meta.FinalBytes < meta.OriginalBytes {
		meta.Downscaled = true
	}

	return ports.MCPContent{
		Type:     "image",
		Data:     encoded,
		MIMEType: outMIME,
	}, meta, nil
}

func (l *Limiter) offloadOrOmitImage(
	ctx context.Context,
	callToken string,
	idx int,
	item ports.MCPContent,
	meta ImageMeta,
	reason string,
) (ports.MCPContent, ImageMeta, error) {
	if l.workspace != nil && len(item.Data) > 0 {
		ext := extForMIME(item.MIMEType)
		sum := sha256.Sum256(item.Data)
		relPath := path.Join(toolResultsSubdir, fmt.Sprintf("%s-img%d-%s.%s",
			sanitizeFilenameToken(callToken), idx, hex.EncodeToString(sum[:6]), ext))
		savedPath, err := l.workspace.WriteFile(ctx, relPath, item.Data)
		if err != nil {
			return ports.MCPContent{}, meta, err
		}
		meta.OffloadedPath = savedPath
		meta.FinalBytes = 0
		return ports.MCPContent{
			Type: "text",
			Text: fmt.Sprintf("[MCP image offloaded (%s; %d bytes): %s]", reason, len(item.Data), savedPath),
		}, meta, nil
	}
	meta.FinalBytes = 0
	return ports.MCPContent{
		Type: "text",
		Text: fmt.Sprintf("[MCP image omitted (%s; %d bytes)]", reason, len(item.Data)),
	}, meta, nil
}

func (l *Limiter) logApplied(ctx context.Context, in LimitInput, out LimitedResult) {
	if l.logger == nil {
		return
	}
	outcome := "passed"
	switch {
	case out.Offloaded || out.StructuredOffloaded:
		outcome = "offloaded"
	case out.ImagesDownscaled > 0:
		outcome = "images_downscaled"
	}
	l.logger.InfoContext(ctx, LogEvent,
		slog.String("account_id", in.AccountID),
		slog.String("bot_id", in.BotID),
		slog.String("run_id", in.RunID),
		slog.String("outcome", outcome),
		slog.String("server", in.ServerName),
		slog.String("tool", in.ToolName),
		slog.Int("original_text_bytes", out.OriginalTextBytes),
		slog.Bool("offloaded", out.Offloaded),
		slog.Bool("structured_verbatim", out.StructuredVerbatim),
		slog.Bool("structured_offloaded", out.StructuredOffloaded),
		slog.Int("images_downscaled", out.ImagesDownscaled),
	)
}

// --- Image downscaling helpers (pure Go stdlib, zero external dependencies) ---

func fitDimensions(srcW, srcH, maxDim int) (int, int) {
	if maxDim <= 0 || (srcW <= maxDim && srcH <= maxDim) {
		return srcW, srcH
	}
	if srcW >= srcH {
		dstW := maxDim
		dstH := int(int64(srcH) * int64(maxDim) / int64(srcW))
		if dstH < 1 {
			dstH = 1
		}
		return dstW, dstH
	}
	dstH := maxDim
	dstW := int(int64(srcW) * int64(maxDim) / int64(srcH))
	if dstW < 1 {
		dstW = 1
	}
	return dstW, dstH
}

func toNRGBA(src image.Image) *image.NRGBA {
	if nrgba, ok := src.(*image.NRGBA); ok {
		b := nrgba.Bounds()
		if b.Min.X == 0 && b.Min.Y == 0 {
			return nrgba
		}
	}
	b := src.Bounds()
	w, h := b.Dx(), b.Dy()
	dst := image.NewNRGBA(image.Rect(0, 0, w, h))
	for y := 0; y < h; y++ {
		rowOff := y * dst.Stride
		for x := 0; x < w; x++ {
			r, g, bl, a := src.At(b.Min.X+x, b.Min.Y+y).RGBA()
			off := rowOff + x*4
			if a == 0 {
				continue
			}
			if a == 0xffff {
				dst.Pix[off+0] = uint8(r >> 8)
				dst.Pix[off+1] = uint8(g >> 8)
				dst.Pix[off+2] = uint8(bl >> 8)
				dst.Pix[off+3] = 0xff
			} else {
				dst.Pix[off+0] = uint8((r * 0xff) / a)
				dst.Pix[off+1] = uint8((g * 0xff) / a)
				dst.Pix[off+2] = uint8((bl * 0xff) / a)
				dst.Pix[off+3] = uint8(a >> 8)
			}
		}
	}
	return dst
}

// downscaleImage resamples src to (dstW, dstH) using box-area averaging across
// each destination pixel footprint so high-ratio downscales remain sharp while
// avoiding per-pixel interface allocations.
func downscaleImage(src image.Image, dstW, dstH int) *image.NRGBA {
	nrgba := toNRGBA(src)
	sb := nrgba.Bounds()
	srcW := sb.Dx()
	srcH := sb.Dy()
	dst := image.NewNRGBA(image.Rect(0, 0, dstW, dstH))
	if srcW <= 0 || srcH <= 0 || dstW <= 0 || dstH <= 0 {
		return dst
	}

	scaleX := float64(srcW) / float64(dstW)
	scaleY := float64(srcH) / float64(dstH)
	srcPix := nrgba.Pix
	srcStride := nrgba.Stride
	dstPix := dst.Pix
	dstStride := dst.Stride

	for dy := 0; dy < dstH; dy++ {
		y0 := int(float64(dy) * scaleY)
		y1 := int(float64(dy+1) * scaleY)
		if y1 <= y0 {
			y1 = y0 + 1
		}
		if y1 > srcH {
			y1 = srcH
		}
		dstRow := dy * dstStride
		for dx := 0; dx < dstW; dx++ {
			x0 := int(float64(dx) * scaleX)
			x1 := int(float64(dx+1) * scaleX)
			if x1 <= x0 {
				x1 = x0 + 1
			}
			if x1 > srcW {
				x1 = srcW
			}

			var sumR, sumG, sumB, sumA uint64
			var count uint64
			for sy := y0; sy < y1; sy++ {
				rowOff := sy * srcStride
				for sx := x0; sx < x1; sx++ {
					off := rowOff + sx*4
					sumR += uint64(srcPix[off+0])
					sumG += uint64(srcPix[off+1])
					sumB += uint64(srcPix[off+2])
					sumA += uint64(srcPix[off+3])
					count++
				}
			}
			if count == 0 {
				continue
			}
			dOff := dstRow + dx*4
			dstPix[dOff+0] = uint8(sumR / count)
			dstPix[dOff+1] = uint8(sumG / count)
			dstPix[dOff+2] = uint8(sumB / count)
			dstPix[dOff+3] = uint8(sumA / count)
		}
	}
	return dst
}

func encodeBoundedImage(img image.Image, preferredFormat string, maxBytes int) ([]byte, string, error) {
	if preferredFormat == "png" || preferredFormat == "gif" {
		var buf bytes.Buffer
		enc := png.Encoder{CompressionLevel: png.BestCompression}
		if err := enc.Encode(&buf, img); err == nil && buf.Len() <= maxBytes {
			return buf.Bytes(), "image/png", nil
		}
	}

	// Fall back to JPEG with progressive quality steps until within maxBytes.
	var lastBytes []byte
	for _, quality := range []int{85, 72, 58, 42} {
		var buf bytes.Buffer
		if err := jpeg.Encode(&buf, img, &jpeg.Options{Quality: quality}); err != nil {
			return nil, "", err
		}
		lastBytes = buf.Bytes()
		if len(lastBytes) <= maxBytes {
			return lastBytes, "image/jpeg", nil
		}
	}
	return lastBytes, "image/jpeg", nil
}

func mimeForFormat(format string) string {
	switch strings.ToLower(format) {
	case "png":
		return "image/png"
	case "jpeg", "jpg":
		return "image/jpeg"
	case "gif":
		return "image/gif"
	default:
		return "application/octet-stream"
	}
}

func extForMIME(mime string) string {
	switch strings.ToLower(strings.TrimSpace(mime)) {
	case "image/png":
		return "png"
	case "image/jpeg", "image/jpg":
		return "jpg"
	case "image/gif":
		return "gif"
	case "image/webp":
		return "webp"
	default:
		return "bin"
	}
}

// --- Secret redaction helpers ---

var (
	pemBlockRe = regexp.MustCompile(`(?s)-----BEGIN [A-Z0-9 ]*PRIVATE KEY-----.*?-----END [A-Z0-9 ]*PRIVATE KEY-----`)
	// URL userinfo: scheme://user:pass@host (including empty-user DSNs like redis://:pass@host)
	urlUserinfoRe = regexp.MustCompile(`([a-zA-Z][a-zA-Z0-9+.-]*://)([^/\s:@]*):([^/\s@]+)@`)
	// Secret HTTP headers: Authorization, Cookie, Set-Cookie, x-bf-vk
	secretHeaderRe = regexp.MustCompile(`(?im)^([ \t]*(?:authorization|proxy-authorization|cookie|set-cookie|x-bf-vk|x-api-key|x-auth-token)[ \t]*:[ \t]*)(.+)$`)
	// Bearer tokens inline
	bearerTokenRe = regexp.MustCompile(`(?i)\bBearer[ \t]+[A-Za-z0-9._~+/=-]{8,}`)
	// High-confidence vendor token prefixes
	vendorTokenRe = regexp.MustCompile(`\b(?:sk-[A-Za-z0-9_-]{16,}|ghp_[A-Za-z0-9]{20,}|gho_[A-Za-z0-9]{20,}|github_pat_[A-Za-z0-9_]{20,}|xox[baprs]-[A-Za-z0-9-]{10,}|AKIA[0-9A-Z]{16})\b`)
	// Sensitive KEY=value or KEY: value (including escaped-quote JSON/log assignments and inline headers/DSNs)
	sensitiveAssignRe = regexp.MustCompile(`(?i)((?:^|[^a-zA-Z0-9_])\\?"?(?:api[_-]?key|secret[_-]?key|access[_-]?token|refresh[_-]?token|auth[_-]?token|id[_-]?token|session[_-]?token|client[_-]?secret|password|passwd|private[_-]?key|x-bf-vk|x-api-key|x-auth-token|authorization|proxy-authorization|cookie|set-cookie|dsn|database[_-]?url|connection[_-]?string)\\?"?[ \t]*[:=][ \t]*\\?"?)([^\s"',;}\\]+)`)
)

func (l *Limiter) redactText(text string) string {
	if text == "" {
		return ""
	}
	out := text
	for _, secret := range l.knownSecrets {
		if secret == "" {
			continue
		}
		out = strings.ReplaceAll(out, secret, redactedToken)
		if enc := url.QueryEscape(secret); enc != "" && enc != secret {
			out = strings.ReplaceAll(out, enc, redactedToken)
		}
		if b64 := base64.StdEncoding.EncodeToString([]byte(secret)); len(b64) >= 6 {
			out = strings.ReplaceAll(out, b64, redactedToken)
		}
		if rawB64 := base64.RawStdEncoding.EncodeToString([]byte(secret)); len(rawB64) >= 6 && rawB64 != secret {
			out = strings.ReplaceAll(out, rawB64, redactedToken)
		}
	}
	out = redactSecretPatterns(out)
	if l.redactor != nil {
		out = l.redactor(out)
	}
	return out
}

func redactSecretPatterns(s string) string {
	out := pemBlockRe.ReplaceAllString(s, redactedToken)
	out = urlUserinfoRe.ReplaceAllString(out, "${1}"+redactedToken+"@")
	out = secretHeaderRe.ReplaceAllString(out, "${1}"+redactedToken)
	out = bearerTokenRe.ReplaceAllString(out, "Bearer "+redactedToken)
	out = vendorTokenRe.ReplaceAllString(out, redactedToken)
	out = sensitiveAssignRe.ReplaceAllString(out, "${1}"+redactedToken)
	return out
}

// --- UTF-8 & path helpers ---

func sliceHeadUTF8(s string, maxBytes int) string {
	if maxBytes <= 0 || s == "" {
		return ""
	}
	if len(s) <= maxBytes {
		return s
	}
	cut := maxBytes
	for cut > 0 && !utf8.RuneStart(s[cut]) {
		cut--
	}
	return s[:cut]
}

func sliceTailUTF8(s string, maxBytes int) string {
	if maxBytes <= 0 || s == "" {
		return ""
	}
	if len(s) <= maxBytes {
		return s
	}
	start := len(s) - maxBytes
	for start < len(s) && !utf8.RuneStart(s[start]) {
		start++
	}
	return s[start:]
}

func sanitizeFilenameToken(raw string) string {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return "result"
	}
	var b strings.Builder
	b.Grow(min(len(trimmed), 48))
	for _, r := range trimmed {
		if b.Len() >= 48 {
			break
		}
		if (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') || r == '-' || r == '_' {
			b.WriteRune(r)
		} else {
			b.WriteByte('_')
		}
	}
	out := strings.Trim(b.String(), "_-")
	if out == "" {
		return "result"
	}
	return out
}

func validateRelWorkspacePath(rel string) (string, error) {
	trimmed := strings.TrimSpace(rel)
	if trimmed == "" || strings.HasPrefix(trimmed, "/") || strings.Contains(trimmed, "\\") {
		return "", ErrInvalidWorkspacePath
	}
	cleaned := path.Clean(trimmed)
	if cleaned == "." || cleaned == ".." || strings.HasPrefix(cleaned, "../") || strings.HasPrefix(cleaned, "/") {
		return "", ErrInvalidWorkspacePath
	}
	return cleaned, nil
}
