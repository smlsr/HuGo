package gatherer

import (
	"bytes"
	"fmt"
	"html"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/hugo-ai/hugo/pkg/ports/prodcap"
)

// CompileInput bundles all off-context persisted records needed to render a
// cited deliverable in Markdown, HTML, or PDF without re-reading raw web pages.
type CompileInput struct {
	Bundle      prodcap.ResearchBundleView
	Sources     []SourceRecord
	Notes       []NoteRecord
	GeneratedAt time.Time
}

// CompileOutput holds the rendered deliverable bytes, content type, and compact
// executive summary returned to the chat thread.
type CompileOutput struct {
	Bytes       []byte
	ContentType string
	Summary     string
}

type indexedSource struct {
	Number int
	Record SourceRecord
}

// Compile renders a cited deliverable for format (md, html, or pdf).
func Compile(in CompileInput, format prodcap.ArtifactFormat) (CompileOutput, error) {
	if !format.Valid() {
		return CompileOutput{}, fmt.Errorf("research gatherer: unsupported artifact format %q", format)
	}
	sources, byID := indexSources(in.Sources)
	notes := sortNotes(in.Notes)
	summary := buildExecutiveSummary(in.Bundle, sources, notes)

	switch format {
	case prodcap.ArtifactFormatMD:
		body := renderMarkdown(in, sources, byID, notes, summary)
		return CompileOutput{
			Bytes:       []byte(body),
			ContentType: "text/markdown; charset=utf-8",
			Summary:     summary,
		}, nil
	case prodcap.ArtifactFormatHTML:
		body := renderHTML(in, sources, byID, notes, summary)
		return CompileOutput{
			Bytes:       []byte(body),
			ContentType: "text/html; charset=utf-8",
			Summary:     summary,
		}, nil
	case prodcap.ArtifactFormatPDF:
		mdLines := buildPDFLines(in, sources, byID, notes, summary)
		pdfBytes := buildMinimalPDF(in.Bundle.Title, mdLines)
		return CompileOutput{
			Bytes:       pdfBytes,
			ContentType: "application/pdf",
			Summary:     summary,
		}, nil
	default:
		return CompileOutput{}, fmt.Errorf("research gatherer: unsupported artifact format %q", format)
	}
}

func indexSources(in []SourceRecord) ([]indexedSource, map[string]indexedSource) {
	cloned := slices.Clone(in)
	sort.Slice(cloned, func(i, j int) bool {
		if cloned[i].URI != cloned[j].URI {
			return cloned[i].URI < cloned[j].URI
		}
		return cloned[i].ID < cloned[j].ID
	})
	list := make([]indexedSource, 0, len(cloned))
	byID := make(map[string]indexedSource, len(cloned))
	for i, s := range cloned {
		item := indexedSource{Number: i + 1, Record: s}
		list = append(list, item)
		byID[s.ID] = item
	}
	return list, byID
}

func sortNotes(in []NoteRecord) []NoteRecord {
	cloned := slices.Clone(in)
	sort.Slice(cloned, func(i, j int) bool {
		if cloned[i].SubQuestionIdx != cloned[j].SubQuestionIdx {
			return cloned[i].SubQuestionIdx < cloned[j].SubQuestionIdx
		}
		if cloned[i].SourceID != cloned[j].SourceID {
			return cloned[i].SourceID < cloned[j].SourceID
		}
		return cloned[i].ID < cloned[j].ID
	})
	return cloned
}

func buildExecutiveSummary(b prodcap.ResearchBundleView, sources []indexedSource, notes []NoteRecord) string {
	var parts []string
	parts = append(parts, fmt.Sprintf("Compiled research bundle %q (%s) across %d sub-question(s), %d off-context tainted source(s), and %d structured note(s).",
		b.Title, b.ID, len(b.SubQuestions), len(sources), len(notes)))
	if len(b.Contradictions) > 0 {
		topics := make([]string, 0, len(b.Contradictions))
		for _, c := range b.Contradictions {
			topics = append(topics, c.Topic)
		}
		parts = append(parts, fmt.Sprintf("Flagged %d contradiction(s): %s.", len(b.Contradictions), strings.Join(topics, "; ")))
	} else {
		parts = append(parts, "No cross-source contradictions detected.")
	}
	return strings.Join(parts, " ")
}

func renderMarkdown(in CompileInput, sources []indexedSource, byID map[string]indexedSource, notes []NoteRecord, summary string) string {
	var b strings.Builder
	fmt.Fprintf(&b, "# %s\n\n", in.Bundle.Title)
	fmt.Fprintf(&b, "- **Bundle ID:** `%s`\n", in.Bundle.ID)
	fmt.Fprintf(&b, "- **Query:** %s\n", in.Bundle.Query)
	fmt.Fprintf(&b, "- **Storage Tier:** `%s`\n", in.Bundle.StorageTier)
	fmt.Fprintf(&b, "- **Generated At:** %s\n", in.GeneratedAt.UTC().Format(time.RFC3339))
	fmt.Fprintf(&b, "- **Source Trust Posture:** All %d fetched source(s) persisted off-context with `tainted=true` (`POL-TAINT`)\n\n", len(sources))

	b.WriteString("## Executive Summary\n\n")
	b.WriteString(summary)
	b.WriteString("\n\n")

	b.WriteString("## Findings by Sub-Question\n\n")
	notesBySubQ := make(map[int][]NoteRecord)
	for _, n := range notes {
		notesBySubQ[n.SubQuestionIdx] = append(notesBySubQ[n.SubQuestionIdx], n)
	}
	for idx, sq := range in.Bundle.SubQuestions {
		fmt.Fprintf(&b, "### %d. %s\n\n", idx+1, sq)
		sqNotes := notesBySubQ[idx]
		if len(sqNotes) == 0 {
			b.WriteString("- No verified notes recorded for this sub-question.\n\n")
			continue
		}
		for _, n := range sqNotes {
			cite := ""
			if src, ok := byID[n.SourceID]; ok {
				cite = fmt.Sprintf(" [%d]", src.Number)
			}
			fmt.Fprintf(&b, "- %s%s *(confidence: %s)*\n", n.Claim, cite, n.Confidence)
		}
		b.WriteString("\n")
	}

	b.WriteString("## Contradictions\n\n")
	if len(in.Bundle.Contradictions) == 0 {
		b.WriteString("No conflicting figures or claims were detected across gathered sources.\n\n")
	} else {
		b.WriteString("| Topic | Claim A | Source A | Claim B | Source B | Resolution |\n")
		b.WriteString("| --- | --- | --- | --- | --- | --- |\n")
		for _, c := range in.Bundle.Contradictions {
			fmt.Fprintf(&b, "| %s | %s | %s | %s | %s | %s |\n",
				escapeMDCell(c.Topic),
				escapeMDCell(c.ClaimA),
				escapeMDCell(c.SourceA),
				escapeMDCell(c.ClaimB),
				escapeMDCell(c.SourceB),
				escapeMDCell(c.Resolution),
			)
		}
		b.WriteString("\n")
	}

	b.WriteString("## References\n\n")
	if len(sources) == 0 {
		b.WriteString("No external sources persisted.\n")
	} else {
		for _, s := range sources {
			title := firstNonEmpty(s.Record.Title, s.Record.URI)
			fmt.Fprintf(&b, "[%d] %s — %s (`kind: %s`, `snapshot: %s`, `tainted: %t`)\n",
				s.Number, title, s.Record.URI, s.Record.SourceKind, s.Record.SnapshotBlobSHA, s.Record.Tainted)
		}
	}
	return b.String()
}

func renderHTML(in CompileInput, sources []indexedSource, byID map[string]indexedSource, notes []NoteRecord, summary string) string {
	var b strings.Builder
	b.WriteString("<!DOCTYPE html>\n<html lang=\"en\">\n<head>\n<meta charset=\"utf-8\">\n")
	fmt.Fprintf(&b, "<title>%s</title>\n", html.EscapeString(in.Bundle.Title))
	b.WriteString("<style>body{font-family:system-ui,-apple-system,sans-serif;max-width:900px;margin:2rem auto;padding:0 1.25rem;line-height:1.55;color:#111827}h1,h2,h3{color:#0f172a}table{border-collapse:collapse;width:100%;margin:1rem 0}th,td{border:1px solid #cbd5e1;padding:.5rem;text-align:left;vertical-align:top}.callout{border-left:4px solid #d97706;background:#fffbeb;padding:.75rem 1rem;margin:1rem 0}.meta{color:#475569;font-size:.9rem}code{background:#f1f5f9;padding:.1rem .3rem;border-radius:3px}</style>\n")
	b.WriteString("</head>\n<body>\n")
	fmt.Fprintf(&b, "<h1>%s</h1>\n", html.EscapeString(in.Bundle.Title))
	fmt.Fprintf(&b, "<p class=\"meta\">Bundle <code>%s</code> &middot; Query: %s &middot; Storage tier: <code>%s</code> &middot; Generated %s &middot; All %d source(s) marked <code>tainted=true</code></p>\n",
		html.EscapeString(in.Bundle.ID),
		html.EscapeString(in.Bundle.Query),
		html.EscapeString(string(in.Bundle.StorageTier)),
		html.EscapeString(in.GeneratedAt.UTC().Format(time.RFC3339)),
		len(sources),
	)

	b.WriteString("<section><h2>Executive Summary</h2>\n")
	fmt.Fprintf(&b, "<p>%s</p>\n</section>\n", html.EscapeString(summary))

	b.WriteString("<section><h2>Findings by Sub-Question</h2>\n")
	notesBySubQ := make(map[int][]NoteRecord)
	for _, n := range notes {
		notesBySubQ[n.SubQuestionIdx] = append(notesBySubQ[n.SubQuestionIdx], n)
	}
	for idx, sq := range in.Bundle.SubQuestions {
		fmt.Fprintf(&b, "<h3>%d. %s</h3>\n<ul>\n", idx+1, html.EscapeString(sq))
		sqNotes := notesBySubQ[idx]
		if len(sqNotes) == 0 {
			b.WriteString("<li>No verified notes recorded for this sub-question.</li>\n")
		} else {
			for _, n := range sqNotes {
				cite := ""
				if src, ok := byID[n.SourceID]; ok {
					cite = fmt.Sprintf(" <a href=\"#ref-%d\">[%d]</a>", src.Number, src.Number)
				}
				fmt.Fprintf(&b, "<li>%s%s <em>(confidence: %s)</em></li>\n",
					html.EscapeString(n.Claim), cite, html.EscapeString(string(n.Confidence)))
			}
		}
		b.WriteString("</ul>\n")
	}
	b.WriteString("</section>\n")

	b.WriteString("<section><h2>Contradictions</h2>\n")
	if len(in.Bundle.Contradictions) == 0 {
		b.WriteString("<p>No conflicting figures or claims were detected across gathered sources.</p>\n")
	} else {
		fmt.Fprintf(&b, "<div class=\"callout\"><strong>%d contradiction(s) flagged</strong> across independent sources.</div>\n", len(in.Bundle.Contradictions))
		b.WriteString("<table><thead><tr><th>Topic</th><th>Claim A</th><th>Source A</th><th>Claim B</th><th>Source B</th><th>Resolution</th></tr></thead><tbody>\n")
		for _, c := range in.Bundle.Contradictions {
			fmt.Fprintf(&b, "<tr><td>%s</td><td>%s</td><td>%s</td><td>%s</td><td>%s</td><td>%s</td></tr>\n",
				html.EscapeString(c.Topic),
				html.EscapeString(c.ClaimA),
				html.EscapeString(c.SourceA),
				html.EscapeString(c.ClaimB),
				html.EscapeString(c.SourceB),
				html.EscapeString(c.Resolution),
			)
		}
		b.WriteString("</tbody></table>\n")
	}
	b.WriteString("</section>\n")

	b.WriteString("<section><h2>References</h2>\n<ol>\n")
	for _, s := range sources {
		title := firstNonEmpty(s.Record.Title, s.Record.URI)
		fmt.Fprintf(&b, "<li id=\"ref-%d\">[%d] %s &mdash; <code>%s</code> (kind: <code>%s</code>, snapshot: <code>%s</code>, tainted: <code>%t</code>)</li>\n",
			s.Number,
			s.Number,
			html.EscapeString(title),
			html.EscapeString(s.Record.URI),
			html.EscapeString(string(s.Record.SourceKind)),
			html.EscapeString(s.Record.SnapshotBlobSHA),
			s.Record.Tainted,
		)
	}
	b.WriteString("</ol>\n</section>\n</body>\n</html>\n")
	return b.String()
}

func buildPDFLines(in CompileInput, sources []indexedSource, byID map[string]indexedSource, notes []NoteRecord, summary string) []string {
	lines := make([]string, 0, 64)
	addWrapped := func(prefix, text string) {
		for _, seg := range wrapText(text, 88-len(prefix)) {
			lines = append(lines, prefix+seg)
			prefix = strings.Repeat(" ", len(prefix))
		}
	}

	addWrapped("", in.Bundle.Title)
	addWrapped("Bundle ID: ", in.Bundle.ID)
	addWrapped("Query: ", in.Bundle.Query)
	addWrapped("Storage Tier: ", string(in.Bundle.StorageTier))
	addWrapped("Generated At: ", in.GeneratedAt.UTC().Format(time.RFC3339))
	lines = append(lines, "")
	lines = append(lines, "EXECUTIVE SUMMARY")
	addWrapped("", summary)
	lines = append(lines, "")

	lines = append(lines, "FINDINGS BY SUB-QUESTION")
	notesBySubQ := make(map[int][]NoteRecord)
	for _, n := range notes {
		notesBySubQ[n.SubQuestionIdx] = append(notesBySubQ[n.SubQuestionIdx], n)
	}
	for idx, sq := range in.Bundle.SubQuestions {
		addWrapped(fmt.Sprintf("%d. ", idx+1), sq)
		for _, n := range notesBySubQ[idx] {
			cite := ""
			if src, ok := byID[n.SourceID]; ok {
				cite = fmt.Sprintf(" [%d]", src.Number)
			}
			addWrapped("  - ", fmt.Sprintf("%s%s (confidence: %s)", n.Claim, cite, n.Confidence))
		}
	}
	lines = append(lines, "")

	lines = append(lines, "CONTRADICTIONS")
	if len(in.Bundle.Contradictions) == 0 {
		lines = append(lines, "  No conflicting figures or claims detected.")
	} else {
		for _, c := range in.Bundle.Contradictions {
			addWrapped("  * ", fmt.Sprintf("%s: %s (%s) VS %s (%s) -- %s", c.Topic, c.ClaimA, c.SourceA, c.ClaimB, c.SourceB, c.Resolution))
		}
	}
	lines = append(lines, "")

	lines = append(lines, "REFERENCES")
	for _, s := range sources {
		title := firstNonEmpty(s.Record.Title, s.Record.URI)
		addWrapped(fmt.Sprintf("[%d] ", s.Number), fmt.Sprintf("%s - %s (kind=%s, snapshot=%s, tainted=%t)",
			title, s.Record.URI, s.Record.SourceKind, s.Record.SnapshotBlobSHA, s.Record.Tainted))
	}
	return lines
}

// buildMinimalPDF builds a standards-compliant, self-contained PDF 1.4 document
// with paginated Helvetica text streams and an exact byte-offset xref table.
func buildMinimalPDF(title string, lines []string) []byte {
	const linesPerPage = 48
	if len(lines) == 0 {
		lines = []string{firstNonEmpty(title, "Research Deliverable")}
	}

	var pages [][]string
	for i := 0; i < len(lines); i += linesPerPage {
		end := min(i+linesPerPage, len(lines))
		pages = append(pages, lines[i:end])
	}

	// Object numbering:
	//   1: Catalog
	//   2: Pages
	//   3: Font (Helvetica)
	//   For each page p (0..P-1):
	//     4 + 2*p:     Page object
	//     4 + 2*p + 1: Content stream object
	numPages := len(pages)
	totalObjs := 3 + 2*numPages
	offsets := make([]int, totalObjs+1)

	var buf bytes.Buffer
	buf.WriteString("%PDF-1.4\n%\xE2\xE3\xCF\xD3\n")

	writeObj := func(id int, body string) {
		offsets[id] = buf.Len()
		fmt.Fprintf(&buf, "%d 0 obj\n%s\nendobj\n", id, body)
	}

	writeObj(1, "<< /Type /Catalog /Pages 2 0 R >>")

	kids := make([]string, numPages)
	for p := range numPages {
		kids[p] = fmt.Sprintf("%d 0 R", 4+2*p)
	}
	writeObj(2, fmt.Sprintf("<< /Type /Pages /Kids [%s] /Count %d >>", strings.Join(kids, " "), numPages))
	writeObj(3, "<< /Type /Font /Subtype /Type1 /BaseFont /Helvetica >>")

	for p, pageLines := range pages {
		pageObjID := 4 + 2*p
		contentObjID := pageObjID + 1

		var stream bytes.Buffer
		stream.WriteString("BT\n/F1 10 Tf\n14 TL\n50 750 Td\n")
		for idx, rawLine := range pageLines {
			escaped := escapePDFString(toASCIIPrintable(rawLine))
			if idx == 0 {
				fmt.Fprintf(&stream, "(%s) Tj\n", escaped)
			} else {
				fmt.Fprintf(&stream, "T* (%s) Tj\n", escaped)
			}
		}
		stream.WriteString("ET\n")

		writeObj(pageObjID, fmt.Sprintf(
			"<< /Type /Page /Parent 2 0 R /MediaBox [0 0 612 792] /Resources << /Font << /F1 3 0 R >> >> /Contents %d 0 R >>",
			contentObjID,
		))
		writeObj(contentObjID, fmt.Sprintf("<< /Length %d >>\nstream\n%sendstream", stream.Len(), stream.String()))
	}

	xrefOffset := buf.Len()
	fmt.Fprintf(&buf, "xref\n0 %d\n", totalObjs+1)
	buf.WriteString("0000000000 65535 f \n")
	for id := 1; id <= totalObjs; id++ {
		fmt.Fprintf(&buf, "%010d 00000 n \n", offsets[id])
	}
	fmt.Fprintf(&buf, "trailer\n<< /Size %d /Root 1 0 R >>\nstartxref\n%d\n%%%%EOF\n", totalObjs+1, xrefOffset)
	return buf.Bytes()
}

func escapeMDCell(s string) string {
	s = normalizeSpaces(s)
	return strings.ReplaceAll(s, "|", `\|`)
}

func wrapText(s string, width int) []string {
	if width < 20 {
		width = 20
	}
	s = normalizeSpaces(s)
	if len(s) <= width {
		return []string{s}
	}
	words := strings.Fields(s)
	var lines []string
	var cur strings.Builder
	for _, w := range words {
		if cur.Len() > 0 && cur.Len()+1+len(w) > width {
			lines = append(lines, cur.String())
			cur.Reset()
		}
		if cur.Len() > 0 {
			cur.WriteByte(' ')
		}
		cur.WriteString(w)
	}
	if cur.Len() > 0 {
		lines = append(lines, cur.String())
	}
	return lines
}

func toASCIIPrintable(s string) string {
	var b strings.Builder
	b.Grow(len(s))
	for _, r := range s {
		switch {
		case r >= 32 && r <= 126:
			b.WriteRune(r)
		case r == '\t' || r == '\n' || r == '\r':
			b.WriteByte(' ')
		case r == '—' || r == '–':
			b.WriteString("--")
		case r == '…':
			b.WriteString("...")
		case r == '“' || r == '”':
			b.WriteByte('"')
		case r == '‘' || r == '’':
			b.WriteByte('\'')
		default:
			b.WriteByte('?')
		}
	}
	return b.String()
}

func escapePDFString(s string) string {
	s = strings.ReplaceAll(s, `\`, `\\`)
	s = strings.ReplaceAll(s, "(", `\(`)
	s = strings.ReplaceAll(s, ")", `\)`)
	return s
}
