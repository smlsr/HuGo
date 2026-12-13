package attachments

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"path/filepath"
	"regexp"
	"strings"

	attstore "github.com/hugo-ai/hugo/internal/store/attachments"
	"github.com/hugo-ai/hugo/pkg/ports"
)

// DefaultMaxExtractBytes caps extracted text rendered per attachment in turn.attachments.
const DefaultMaxExtractBytes = 4096

// TurnAttachmentEntry is the structured manifest item rendered in the
// `turn.attachments` slot (docs/spec/PROMPTS.md, D-081).
type TurnAttachmentEntry struct {
	ID      string `json:"id"`
	Name    string `json:"name"`
	Mime    string `json:"mime"`
	Size    int64  `json:"size"`
	Path    string `json:"path"`
	Trust   string `json:"trust"` // "trusted" | "untrusted"
	Extract string `json:"extract,omitempty"`
}

// RenderOptions configures `turn.attachments` rendering.
type RenderOptions struct {
	Blobs           ports.Blobs
	MaxExtractBytes int
	KnownSecrets    []string
}

// RenderResult holds the rendered `turn.attachments` slot text and structured entries.
type RenderResult struct {
	Text       string
	Entries    []TurnAttachmentEntry
	AnyTainted bool
}

// WorkspacePath returns the deterministic workspace-relative path for an
// attachment (`attachments/<id><ext>`).
func WorkspacePath(id, filename string) string {
	clean := SanitizeFilename(filename)
	ext := strings.ToLower(filepath.Ext(clean))
	if len(ext) > 16 {
		ext = ""
	}
	return "attachments/" + id + ext
}

// RenderTurnAttachments renders input attachments for the `turn.attachments`
// prompt slot with `{name, mime, size, path, trust}`, secret scrubbing, and
// fenced text extracts so untrusted files can never spoof instructions.
func RenderTurnAttachments(ctx context.Context, items []attstore.TaskAttachment, opts RenderOptions) RenderResult {
	if len(items) == 0 {
		return RenderResult{}
	}
	maxExtract := opts.MaxExtractBytes
	if maxExtract <= 0 {
		maxExtract = DefaultMaxExtractBytes
	}

	var b strings.Builder
	b.WriteString("## Turn Attachments\n")
	entries := make([]TurnAttachmentEntry, 0, len(items))
	anyTainted := false

	for _, att := range items {
		trust := "trusted"
		if att.Tainted {
			trust = "untrusted"
			anyTainted = true
		}
		wsPath := WorkspacePath(att.ID, att.Filename)
		entry := TurnAttachmentEntry{
			ID:    att.ID,
			Name:  SanitizeFilename(att.Filename),
			Mime:  att.MimeType,
			Size:  att.SizeBytes,
			Path:  wsPath,
			Trust: trust,
		}

		if opts.Blobs != nil && isExtractableTextMime(att.MimeType, att.Filename) {
			if rc, _, err := opts.Blobs.Get(ctx, att.BlobSHA256); err == nil && rc != nil {
				raw, _ := io.ReadAll(io.LimitReader(rc, int64(maxExtract)+1))
				_ = rc.Close()
				truncated := len(raw) > maxExtract
				if truncated {
					raw = raw[:maxExtract]
				}
				cleaned := ScrubSecrets(string(raw), opts.KnownSecrets)
				if truncated {
					cleaned += "\n...[truncated]"
				}
				entry.Extract = cleaned
			}
		}

		entries = append(entries, entry)
		metaJSON, _ := json.Marshal(struct {
			Name  string `json:"name"`
			Mime  string `json:"mime"`
			Size  int64  `json:"size"`
			Path  string `json:"path"`
			Trust string `json:"trust"`
		}{
			Name:  entry.Name,
			Mime:  entry.Mime,
			Size:  entry.Size,
			Path:  entry.Path,
			Trust: entry.Trust,
		})
		b.WriteString("- ")
		b.Write(metaJSON)
		b.WriteByte('\n')

		if entry.Extract != "" {
			b.WriteString(FenceAttachmentText(entry.ID, entry.Name, entry.Trust, entry.Extract))
			b.WriteByte('\n')
		}
	}

	return RenderResult{
		Text:       strings.TrimRight(b.String(), "\n"),
		Entries:    entries,
		AnyTainted: anyTainted,
	}
}

// FenceAttachmentText wraps extracted attachment text inside an untrusted/fenced
// delimiter block and neutralizes forged closing markers or header spoofing.
func FenceAttachmentText(id, name, trust, text string) string {
	safe := strings.ReplaceAll(text, "<<<END_ATTACHMENT", "<<<_END_ATTACHMENT")
	safe = strings.ReplaceAll(safe, "<<<UNTRUSTED_ATTACHMENT", "<<<_UNTRUSTED_ATTACHMENT")
	safe = strings.ReplaceAll(safe, "<<<ATTACHMENT_EXTRACT", "<<<_ATTACHMENT_EXTRACT")
	// Neutralize spoofed [From ...] envelopes at line starts.
	lines := strings.Split(safe, "\n")
	for i, line := range lines {
		if strings.HasPrefix(strings.TrimLeft(line, " \t"), "[From ") {
			lines[i] = "> " + line
		}
	}
	safe = strings.Join(lines, "\n")
	tag := "UNTRUSTED_ATTACHMENT"
	if trust == "trusted" {
		tag = "ATTACHMENT_EXTRACT"
	}
	return fmt.Sprintf("<<<%s id=%q name=%q trust=%q>>>\n%s\n<<<END_ATTACHMENT id=%q>>>",
		tag, id, name, trust, safe, id)
}

func isExtractableTextMime(mimeType, filename string) bool {
	mt := strings.ToLower(strings.TrimSpace(mimeType))
	if idx := strings.IndexByte(mt, ';'); idx >= 0 {
		mt = strings.TrimSpace(mt[:idx])
	}
	if strings.HasPrefix(mt, "text/") {
		return true
	}
	switch mt {
	case "application/json", "application/xml", "application/yaml", "application/x-yaml",
		"application/csv", "application/markdown":
		return true
	}
	switch strings.ToLower(filepath.Ext(filename)) {
	case ".txt", ".md", ".csv", ".json", ".yaml", ".yml", ".xml", ".log":
		return true
	}
	return false
}

var secretPatterns = []*regexp.Regexp{
	regexp.MustCompile(`(?i)\bBearer\s+[A-Za-z0-9._\-]{8,}`),
	regexp.MustCompile(`\bsk-[A-Za-z0-9_\-]{12,}\b`),
	regexp.MustCompile(`\bgh[pousr]_[A-Za-z0-9]{16,}\b`),
	regexp.MustCompile(`\bhugo_(?:live|test|local)_[A-Za-z0-9_\-]{8,}\b`),
	regexp.MustCompile(`\bAKIA[0-9A-Z]{16}\b`),
	regexp.MustCompile(`-----BEGIN [A-Z0-9 ]+ PRIVATE KEY-----[\s\S]*?-----END [A-Z0-9 ]+ PRIVATE KEY-----`),
	regexp.MustCompile(`(?i)\b(api_key|api-key|secret|password|passwd|token)\s*[:=]\s*["']?[^\s"';,]{6,}["']?`),
}

// ScrubSecrets removes known secret literals and common credential patterns
// from text before it can enter a prompt slot or tool result.
func ScrubSecrets(text string, knownSecrets []string) string {
	out := text
	for _, secret := range knownSecrets {
		if len(secret) >= 4 {
			out = strings.ReplaceAll(out, secret, "[REDACTED]")
		}
	}
	for _, re := range secretPatterns {
		out = re.ReplaceAllString(out, "[REDACTED]")
	}
	return out
}
