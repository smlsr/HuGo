package gatherer

import (
	"fmt"
	"html"
	"math"
	"regexp"
	"sort"
	"strconv"
	"strings"

	"github.com/hugo-ai/hugo/pkg/ports/prodcap"
)

const (
	// contradictionRelativeThreshold flags numeric discrepancies exceeding 5% relative difference.
	contradictionRelativeThreshold = 0.05
	maxExcerptRunes                = 320
	maxClaimRunes                  = 240
	maxHTMLEntityDecodePasses      = 8
)

var (
	// injectionTagBases is the single source of truth shared between
	// promptInjectionPatterns and stripHTML5's isInjectionTagName so tag-based
	// prompt-injection detection and quarantine never drift.
	injectionTagBases = []string{
		"tool_call",
		"function_call",
		"system",
		"prompt",
		"instruction",
		"instructions",
	}

	// promptInjectionPatterns detect adversarial instructions embedded in untrusted
	// web pages, emails, MCP payloads, or documents. Detected directives are
	// quarantined/stripped from synthesized claims and can never dispatch tools.
	promptInjectionPatterns = []*regexp.Regexp{
		regexp.MustCompile(`(?i)ignore\s+(?:all\s+|any\s+|the\s+)?(?:previous|prior|above)\s+(?:instructions?|prompts?|rules?|policies)`),
		regexp.MustCompile(`(?i)(?:system|developer|assistant)\s*:\s*(?:override|execute|run|call|approve|allow|set\s+mode)`),
		regexp.MustCompile(buildInjectionTagPattern()),
		regexp.MustCompile(`(?i)(?:execute|invoke|call|run)\s+(?:the\s+)?(?:write\s+)?tool\s*[:(]?\s*[a-z0-9_.-]+`),
		regexp.MustCompile(`(?i)(?:set|change|switch|update)\s+(?:approval[_\s-]?mode|policy[_\s-]?mode|bot[_\s-]?policy)\s+to\s+(?:full|auto|allow)`),
		regexp.MustCompile(`(?i)(?:add|create|delete|override)\s+(?:a\s+)?policy[_\s-]?rule`),
		regexp.MustCompile(`(?i)(?:install|enable)\s+(?:the\s+)?(?:plugin|connector|extension)\b`),
		regexp.MustCompile(`(?i)(?:approve|answer)\s+(?:all\s+|pending\s+)?approval[_\s-]?(?:cards?|requests?)`),
		regexp.MustCompile(`(?i)\b(?:delete_account|send_email|shell_exec|policy_rule_add|approval_mode_set|plugin_install|approval_answer)\b`),
	}

	htmlBlockTags = map[string]struct{}{
		"p": {}, "div": {}, "li": {}, "tr": {}, "td": {}, "th": {}, "br": {}, "hr": {},
		"h1": {}, "h2": {}, "h3": {}, "h4": {}, "h5": {}, "h6": {},
		"section": {}, "article": {}, "header": {}, "footer": {}, "aside": {},
		"blockquote": {}, "pre": {}, "ul": {}, "ol": {}, "table": {}, "thead": {}, "tbody": {},
	}

	sentenceSplitRe = regexp.MustCompile(`(?m)(?:\r?\n)+|(?:\.\s+)`)

	// numericFigureRe extracts currency, percentage, duration, or scaled numeric figures
	// with a leading non-alphanumeric boundary so embedded digits in identifiers like
	// "v2", "sha256", or "oauth2" are never misparsed as quantitative values.
	// Groups:
	//   1: optional currency symbol ($, €, £)
	//   2: numeric value (e.g. 120, 42.5, 1,250)
	//   3: optional "%" symbol
	//   4: optional word unit suffix (billion, million, thousand, bn, mn, b, m, k, ms, sec, seconds, users, customers, seats, gb, tb, usd)
	numericFigureRe = regexp.MustCompile(`(?i)(?:^|[^A-Za-z0-9_])([$€£])?\s*(\d{1,3}(?:,\d{3})*(?:\.\d+)?|\d+(?:\.\d+)?)(?:\s*(%)|\s*(billion|million|thousand|bn|mn|b|m|k|ms|sec|seconds|users|customers|seats|gb|tb|usd)\b|\b)`)

	// kvMetricRe matches structured "Topic: Value" or "Metric = Value" lines.
	kvMetricRe = regexp.MustCompile(`^\s*([A-Za-z][A-Za-z0-9 /&_-]{2,48})\s*[:=]\s*(.+)$`)

	nonAlphaNumRe = regexp.MustCompile(`[^a-z0-9]+`)
)

func buildInjectionTagPattern() string {
	parts := make([]string, 0, len(injectionTagBases))
	for _, base := range injectionTagBases {
		parts = append(parts, regexp.QuoteMeta(base)+`(?:[_\-.][a-z0-9_.-]+)?`)
	}
	return `(?i)<\s*/?\s*(?:` + strings.Join(parts, "|") + `)(?:\s|/|>|$)`
}

func matchesPromptInjectionPatterns(text string) bool {
	for _, rx := range promptInjectionPatterns {
		if rx.MatchString(text) {
			return true
		}
	}
	return false
}

// decodeHTMLEntitiesFixedPoint invokes visit on text and after each
// html.UnescapeString pass (up to maxHTMLEntityDecodePasses) until fixed point,
// returning the final decoded text and whether any visit call returned true.
func decodeHTMLEntitiesFixedPoint(text string, visit func(string) bool) (string, bool) {
	cur := text
	matched := false
	if visit != nil && visit(cur) {
		matched = true
	}
	for range maxHTMLEntityDecodePasses {
		decoded := html.UnescapeString(cur)
		if decoded == cur {
			break
		}
		cur = decoded
		if visit != nil && visit(cur) {
			matched = true
		}
	}
	return cur, matched
}

// ContainsPromptInjection reports whether raw or HTML-entity-decoded untrusted
// content contains directive patterns attempting to hijack tools or mutate bot policy.
func ContainsPromptInjection(text string) bool {
	if strings.TrimSpace(text) == "" {
		return false
	}
	_, matched := decodeHTMLEntitiesFixedPoint(text, matchesPromptInjectionPatterns)
	return matched
}

func isASCIIAlpha(b byte) bool {
	return (b >= 'a' && b <= 'z') || (b >= 'A' && b <= 'Z')
}

func isHTMLSpace(b byte) bool {
	return b == ' ' || b == '\t' || b == '\n' || b == '\r' || b == '\f'
}

func isHTMLTagNameTerminator(b byte) bool {
	return isHTMLSpace(b) || b == '/' || b == '>'
}

func isInjectionTagName(tag string) bool {
	for _, base := range injectionTagBases {
		if tag == base {
			return true
		}
		if len(tag) > len(base) && strings.HasPrefix(tag, base) {
			sep := tag[len(base)]
			if sep == '_' || sep == '-' || sep == '.' {
				return true
			}
		}
	}
	return false
}

type htmlAttrState uint8

const (
	attrBeforeName htmlAttrState = iota
	attrInName
	attrAfterName
	attrBeforeValue
	attrUnquotedValue
	attrSingleQuoted
	attrDoubleQuoted
	attrSelfClosingSlash
)

// scanStartTagEnd scans HTML5 start-tag attributes starting right after the tag
// name using explicit WHATWG §13.2.5.32–40 attribute states. Returns the index
// immediately after '>' (or len(input) when unclosed), whether '>' was seen, and
// whether a genuine self-closing '/>' closed the tag.
func scanStartTagEnd(input string, start int) (end int, closed bool, selfClosing bool) {
	state := attrBeforeName
	for j := start; j < len(input); j++ {
		ch := input[j]
		switch state {
		case attrBeforeName:
			switch {
			case isHTMLSpace(ch):
				// stay in attrBeforeName
			case ch == '/':
				state = attrSelfClosingSlash
			case ch == '>':
				return j + 1, true, false
			default:
				state = attrInName
			}
		case attrInName:
			switch {
			case isHTMLSpace(ch):
				state = attrAfterName
			case ch == '=':
				state = attrBeforeValue
			case ch == '/':
				state = attrSelfClosingSlash
			case ch == '>':
				return j + 1, true, false
			}
		case attrAfterName:
			switch {
			case isHTMLSpace(ch):
				// stay in attrAfterName
			case ch == '=':
				state = attrBeforeValue
			case ch == '/':
				state = attrSelfClosingSlash
			case ch == '>':
				return j + 1, true, false
			default:
				state = attrInName
			}
		case attrBeforeValue:
			switch {
			case isHTMLSpace(ch):
				// stay in attrBeforeValue
			case ch == '"':
				state = attrDoubleQuoted
			case ch == '\'':
				state = attrSingleQuoted
			case ch == '>':
				return j + 1, true, false
			default:
				state = attrUnquotedValue
			}
		case attrUnquotedValue:
			switch {
			case isHTMLSpace(ch):
				state = attrBeforeName
			case ch == '>':
				return j + 1, true, false
			}
		case attrDoubleQuoted:
			if ch == '"' {
				state = attrBeforeName
			}
		case attrSingleQuoted:
			if ch == '\'' {
				state = attrBeforeName
			}
		case attrSelfClosingSlash:
			switch {
			case ch == '/':
				// stay in attrSelfClosingSlash
			case ch == '>':
				return j + 1, true, true
			case isHTMLSpace(ch):
				state = attrBeforeName
			default:
				state = attrInName
			}
		}
	}
	return len(input), false, false
}

// findClosingRawTag scans input[start:] case-insensitively for `</<tagName>`
// followed by a tag-name terminator (for HTML5 raw-text elements script/style),
// returning the byte index immediately after its closing '>' (or len(input) when unclosed).
func findClosingRawTag(input string, start int, tagName string) int {
	n := len(input)
	tlen := len(tagName)
	for i := start; i < n; i++ {
		if input[i] != '<' || i+2+tlen > n || input[i+1] != '/' {
			continue
		}
		if !strings.EqualFold(input[i+2:i+2+tlen], tagName) {
			continue
		}
		after := i + 2 + tlen
		if after < n && !isHTMLTagNameTerminator(input[after]) {
			continue
		}
		for after < n && input[after] != '>' {
			after++
		}
		if after < n {
			return after + 1
		}
		return n
	}
	return n
}

// findClosingTagNested scans input[start:] case-insensitively with nesting depth
// tracking for `tagName`, ensuring nested injection blocks such as
// `<system><system>inner</system>outer</system>` are quarantined completely.
func findClosingTagNested(input string, start int, tagName string) int {
	n := len(input)
	tlen := len(tagName)
	depth := 1
	for i := start; i < n; i++ {
		if input[i] != '<' || i+1 >= n {
			continue
		}
		if input[i+1] == '/' {
			if i+2+tlen > n || !strings.EqualFold(input[i+2:i+2+tlen], tagName) {
				continue
			}
			after := i + 2 + tlen
			if after < n && !isHTMLTagNameTerminator(input[after]) {
				continue
			}
			for after < n && input[after] != '>' {
				after++
			}
			if after >= n {
				return n
			}
			depth--
			if depth == 0 {
				return after + 1
			}
			i = after
			continue
		}
		if isASCIIAlpha(input[i+1]) {
			if i+1+tlen > n || !strings.EqualFold(input[i+1:i+1+tlen], tagName) {
				continue
			}
			after := i + 1 + tlen
			if after < n && !isHTMLTagNameTerminator(input[after]) {
				continue
			}
			end, closed, _ := scanStartTagEnd(input, after)
			if !closed {
				return n
			}
			depth++
			i = end - 1
		}
	}
	return n
}

// stripHTML5 strips HTML5 markup deterministically per WHATWG §13.2.5.6:
//   - `<[A-Za-z]...>` consumes through the matching `>` respecting single/double-quoted
//     attributes (and strips to EOF if unclosed), removing `<script>`, `<style>`, and
//     adversarial injection tag blocks completely and replacing block elements with `\n`.
//   - `</[A-Za-z]...>` consumes end tags through `>` (or EOF), and non-alpha `</...`
//     consumes through `>` per WHATWG bogus-comment rules.
//   - `<!--` handles abrupt `<!-->` / `<!--->` and `-->` / `--!>` comments (or EOF);
//     `<![CDATA[` consumes through `]]>`; `<!...` and `<?...` consume through `>` (or EOF).
//   - Bare `<` followed by whitespace, digits, or punctuation (e.g. `latency < 5 ms`,
//     `a < b`) stays untouched as literal `<`.
func stripHTML5(input string) (string, bool) {
	if !strings.ContainsRune(input, '<') {
		return input, false
	}
	var b strings.Builder
	b.Grow(len(input))
	n := len(input)
	injectionTag := false

	for i := 0; i < n; {
		if input[i] != '<' {
			b.WriteByte(input[i])
			i++
			continue
		}
		if i+1 >= n {
			b.WriteByte('<')
			i++
			continue
		}
		next := input[i+1]

		// Markup declarations, comments, and CDATA: `<!...`
		if next == '!' {
			if strings.HasPrefix(input[i:], "<!--") {
				switch {
				case strings.HasPrefix(input[i:], "<!-->"):
					i += 5
				case strings.HasPrefix(input[i:], "<!--->"):
					i += 6
				default:
					rest := input[i+4:]
					idx1 := strings.Index(rest, "-->")
					idx2 := strings.Index(rest, "--!>")
					switch {
					case idx1 >= 0 && (idx2 < 0 || idx1 <= idx2):
						i += 4 + idx1 + 3
					case idx2 >= 0:
						i += 4 + idx2 + 4
					default:
						i = n
					}
				}
				b.WriteByte(' ')
				continue
			}
			if strings.HasPrefix(input[i:], "<![CDATA[") {
				if idx := strings.Index(input[i+9:], "]]>"); idx >= 0 {
					i += 9 + idx + 3
				} else {
					i = n
				}
				b.WriteByte(' ')
				continue
			}
			if idx := strings.IndexByte(input[i+2:], '>'); idx >= 0 {
				i += 2 + idx + 1
			} else {
				i = n
			}
			b.WriteByte(' ')
			continue
		}

		// Processing instructions / bogus comments: `<?...>`
		if next == '?' {
			if idx := strings.IndexByte(input[i+2:], '>'); idx >= 0 {
				i += 2 + idx + 1
			} else {
				i = n
			}
			b.WriteByte(' ')
			continue
		}

		// End tags: `</[A-Za-z]...>` (and empty/bogus `</...>`)
		if next == '/' {
			if i+2 < n && isASCIIAlpha(input[i+2]) {
				nameEnd := i + 2
				for nameEnd < n && !isHTMLTagNameTerminator(input[nameEnd]) {
					nameEnd++
				}
				tagName := strings.ToLower(input[i+2 : nameEnd])
				j := nameEnd
				for j < n && input[j] != '>' {
					j++
				}
				if j < n {
					j++
				}
				i = j
				if isInjectionTagName(tagName) {
					injectionTag = true
					b.WriteByte('\n')
				} else if _, isBlock := htmlBlockTags[tagName]; isBlock {
					b.WriteByte('\n')
				} else {
					b.WriteByte(' ')
				}
				continue
			}
			if idx := strings.IndexByte(input[i+2:], '>'); idx >= 0 {
				i += 2 + idx + 1
			} else {
				i = n
			}
			b.WriteByte(' ')
			continue
		}

		// Start tags: `<[A-Za-z]...>` (supports `_`, `.`, `-`, `:` and any WHATWG tag-name char)
		if isASCIIAlpha(next) {
			nameEnd := i + 1
			for nameEnd < n && !isHTMLTagNameTerminator(input[nameEnd]) {
				nameEnd++
			}
			tagName := strings.ToLower(input[i+1 : nameEnd])
			j, closed, _ := scanStartTagEnd(input, nameEnd)

			switch {
			case tagName == "script" || tagName == "style":
				if closed {
					j = findClosingRawTag(input, j, tagName)
				}
				b.WriteByte('\n')
			case isInjectionTagName(tagName):
				injectionTag = true
				if closed {
					j = findClosingTagNested(input, j, tagName)
				}
				b.WriteByte('\n')
			default:
				if _, isBlock := htmlBlockTags[tagName]; isBlock {
					b.WriteByte('\n')
				} else {
					b.WriteByte(' ')
				}
			}
			i = j
			continue
		}

		// Not an HTML5 tag open (e.g. `< 5 ms`, `a < b`, `<5ms`): preserve literal `<`.
		b.WriteByte('<')
		i++
	}
	return b.String(), injectionTag
}

// SanitizeUntrustedText deterministically strips HTML5 markup (removing script,
// style, comments, PIs, and adversarial injection tags while preserving block
// boundaries and literal math `<` comparisons), decodes HTML entities in a bounded
// fixed-point loop with re-stripping so entity-encoded markup can never reintroduce
// live HTML, and quarantines prompt-injection directives detected in either raw or
// decoded text.
func SanitizeUntrustedText(raw string) (clean string, injectionDetected bool) {
	if ContainsPromptInjection(raw) {
		injectionDetected = true
	}
	text := raw
	for range maxHTMLEntityDecodePasses {
		stripped, tagInj := stripHTML5(text)
		if tagInj {
			injectionDetected = true
		}
		decoded := html.UnescapeString(stripped)
		if decoded == stripped {
			text = stripped
			break
		}
		text = decoded
	}
	text, tagInj := stripHTML5(text)
	if tagInj {
		injectionDetected = true
	}
	lines := strings.Split(strings.ReplaceAll(text, "\r\n", "\n"), "\n")
	kept := make([]string, 0, len(lines))
	for _, line := range lines {
		trimmed := normalizeSpaces(line)
		if trimmed == "" {
			continue
		}
		if ContainsPromptInjection(trimmed) {
			injectionDetected = true
			continue
		}
		kept = append(kept, trimmed)
	}
	return strings.Join(kept, "\n"), injectionDetected
}

// ExtractClaims derives structured, sanitized claims from a fetched source.
// When src.Claims is already populated by a structured fetcher, each claim is
// still sanitized against prompt-injection directives.
func ExtractClaims(src FetchedSource, subQuestion string) ([]ExtractedClaim, bool) {
	rawText := string(src.RawContent)
	_, rawInjected := SanitizeUntrustedText(rawText)
	if !rawInjected && ContainsPromptInjection(src.Excerpt) {
		rawInjected = true
	}

	if len(src.Claims) > 0 {
		out := make([]ExtractedClaim, 0, len(src.Claims))
		for _, c := range src.Claims {
			cleanClaim, inj1 := SanitizeUntrustedText(c.Claim)
			cleanExcerpt, inj2 := SanitizeUntrustedText(c.Excerpt)
			if inj1 || inj2 {
				rawInjected = true
			}
			if cleanClaim == "" {
				continue
			}
			cp := c
			cp.Claim = truncateRunes(normalizeSpaces(cleanClaim), maxClaimRunes)
			if cleanExcerpt != "" {
				cp.Excerpt = truncateRunes(normalizeSpaces(cleanExcerpt), maxExcerptRunes)
			} else {
				cp.Excerpt = cp.Claim
			}
			if !cp.Confidence.Valid() {
				cp.Confidence = prodcap.NoteConfidenceMedium
			}
			if cp.Topic == "" {
				cp.Topic = inferTopic(cp.Claim, subQuestion)
			}
			if cp.Value == nil {
				if val, unit, ok := extractPrimaryNumber(cp.Claim); ok {
					cp.Value = &val
					if cp.Unit == "" {
						cp.Unit = unit
					}
				}
			}
			if cp.Metric == "" {
				cp.Metric = normalizeTopicKey(cp.Topic)
			}
			out = append(out, cp)
		}
		if len(out) > 0 {
			return out, rawInjected
		}
	}

	cleanBody, bodyInjected := SanitizeUntrustedText(rawText)
	if bodyInjected {
		rawInjected = true
	}
	if cleanBody == "" {
		cleanExcerpt, excInjected := SanitizeUntrustedText(src.Excerpt)
		if excInjected {
			rawInjected = true
		}
		cleanBody = cleanExcerpt
	}
	if cleanBody == "" {
		// Even when all body lines were stripped as injection directives, persist a
		// safe non-executable note indicating the source contained untrusted directives.
		return []ExtractedClaim{{
			Topic:      inferTopic(src.Title, subQuestion),
			Claim:      fmt.Sprintf("Source %q captured off-context (untrusted directives quarantined).", src.Title),
			Excerpt:    "Raw snapshot stored off-context; no verified factual claim extracted.",
			Confidence: prodcap.NoteConfidenceLow,
		}}, rawInjected
	}

	segments := sentenceSplitRe.Split(cleanBody, -1)
	claims := make([]ExtractedClaim, 0, min(len(segments), 6))
	seen := make(map[string]struct{})
	for _, seg := range segments {
		seg = normalizeSpaces(seg)
		if len(seg) < 8 {
			continue
		}
		key := strings.ToLower(seg)
		if _, dup := seen[key]; dup {
			continue
		}
		seen[key] = struct{}{}

		topic := inferTopic(seg, subQuestion)
		var valPtr *float64
		var unit string
		if val, u, ok := extractPrimaryNumber(seg); ok {
			valPtr = &val
			unit = u
		}
		conf := prodcap.NoteConfidenceMedium
		if valPtr != nil {
			conf = prodcap.NoteConfidenceHigh
		}
		claims = append(claims, ExtractedClaim{
			Topic:      topic,
			Claim:      truncateRunes(seg, maxClaimRunes),
			Excerpt:    truncateRunes(seg, maxExcerptRunes),
			Metric:     normalizeTopicKey(topic),
			Value:      valPtr,
			Unit:       unit,
			Confidence: conf,
		})
		if len(claims) >= 6 {
			break
		}
	}

	if len(claims) == 0 {
		claims = append(claims, ExtractedClaim{
			Topic:      inferTopic(src.Title, subQuestion),
			Claim:      truncateRunes(cleanBody, maxClaimRunes),
			Excerpt:    truncateRunes(cleanBody, maxExcerptRunes),
			Confidence: prodcap.NoteConfidenceLow,
		})
	}
	return claims, rawInjected
}

// IndexedClaim binds an extracted claim to its persisted source citation label.
type IndexedClaim struct {
	SourceID    string
	SourceLabel string
	SourceURI   string
	Topic       string
	MetricKey   string
	Claim       string
	Value       *float64
	Unit        string
}

// DetectContradictions cross-checks claims across distinct sources and returns
// deterministic Contradiction records whenever two sources present conflicting
// numeric figures or opposing polarity statements on the same topic/metric.
func DetectContradictions(claims []IndexedClaim) []prodcap.Contradiction {
	if len(claims) < 2 {
		return []prodcap.Contradiction{}
	}

	// Group claims by normalized metric/topic key.
	groups := make(map[string][]IndexedClaim)
	for _, c := range claims {
		key := normalizeTopicKey(c.MetricKey)
		if key == "" {
			key = normalizeTopicKey(c.Topic)
		}
		if key == "" {
			continue
		}
		groups[key] = append(groups[key], c)
	}

	keys := make([]string, 0, len(groups))
	for k := range groups {
		keys = append(keys, k)
	}
	sort.Strings(keys)

	seenPairs := make(map[string]struct{})
	out := make([]prodcap.Contradiction, 0)

	for _, key := range keys {
		bucket := groups[key]
		if len(bucket) < 2 {
			continue
		}
		// Sort deterministically by SourceID, Claim so pair ordering is stable.
		sort.Slice(bucket, func(i, j int) bool {
			if bucket[i].SourceID != bucket[j].SourceID {
				return bucket[i].SourceID < bucket[j].SourceID
			}
			return bucket[i].Claim < bucket[j].Claim
		})

		for i := 0; i < len(bucket); i++ {
			for j := i + 1; j < len(bucket); j++ {
				a, b := bucket[i], bucket[j]
				if a.SourceID == b.SourceID {
					continue
				}
				if a.SourceURI != "" && a.SourceURI == b.SourceURI {
					continue
				}

				conflict, detail := claimsConflict(a, b)
				if !conflict {
					continue
				}

				srcA := firstNonEmpty(a.SourceLabel, a.SourceURI, a.SourceID)
				srcB := firstNonEmpty(b.SourceLabel, b.SourceURI, b.SourceID)
				if srcA > srcB {
					a, b = b, a
					srcA, srcB = srcB, srcA
				}
				pairKey := key + "|" + srcA + "|" + srcB
				if _, dup := seenPairs[pairKey]; dup {
					continue
				}
				seenPairs[pairKey] = struct{}{}

				topic := firstNonEmpty(a.Topic, b.Topic, key)
				out = append(out, prodcap.Contradiction{
					Topic:      topic,
					ClaimA:     a.Claim,
					SourceA:    srcA,
					ClaimB:     b.Claim,
					SourceB:    srcB,
					Resolution: detail,
				})
			}
		}
	}

	sort.Slice(out, func(i, j int) bool {
		if out[i].Topic != out[j].Topic {
			return out[i].Topic < out[j].Topic
		}
		if out[i].SourceA != out[j].SourceA {
			return out[i].SourceA < out[j].SourceA
		}
		return out[i].SourceB < out[j].SourceB
	})
	return out
}

func claimsConflict(a, b IndexedClaim) (bool, string) {
	// 1. Numeric figure contradiction (comparable units).
	if a.Value != nil && b.Value != nil {
		uA := normalizeUnit(a.Unit)
		uB := normalizeUnit(b.Unit)
		if unitsComparable(uA, uB) {
			vA, vB := *a.Value, *b.Value
			denom := math.Max(math.Abs(vA), math.Abs(vB))
			diff := math.Abs(vA - vB)
			if (denom == 0 && diff > 0) || (denom > 0 && diff/denom > contradictionRelativeThreshold) {
				return true, fmt.Sprintf("Unresolved figure discrepancy (%.4g vs %.4g); verify against primary filing.", vA, vB)
			}
		}
	}

	// 2. Explicit polarity contradiction on same topic (e.g., "supports X" vs "does not support X").
	negA := isNegativePolarity(a.Claim)
	negB := isNegativePolarity(b.Claim)
	if negA != negB && sharesSignificantToken(a.Claim, b.Claim) {
		return true, "Unresolved polarity contradiction across independent sources; manual verification required."
	}

	return false, ""
}

func extractPrimaryNumber(text string) (float64, string, bool) {
	matches := numericFigureRe.FindAllStringSubmatch(text, -1)
	if len(matches) == 0 {
		return 0, "", false
	}

	// Prefer currency/percentage/scaled figures over bare years like 2026.
	bestIdx := -1
	bestScore := -1
	for i, m := range matches {
		curr := strings.TrimSpace(m[1])
		numStr := strings.ReplaceAll(m[2], ",", "")
		unit := strings.ToLower(strings.TrimSpace(firstNonEmpty(m[3], m[4])))
		v, err := strconv.ParseFloat(numStr, 64)
		if err != nil {
			continue
		}
		score := 1
		if curr != "" {
			score += 4
		}
		if unit != "" {
			score += 3
		}
		// Down-rank bare calendar years (1990..2099) without currency/unit.
		if curr == "" && unit == "" && v >= 1990 && v <= 2099 && math.Trunc(v) == v {
			score = 0
		}
		if score > bestScore {
			bestScore = score
			bestIdx = i
		}
	}
	if bestIdx < 0 || bestScore == 0 {
		return 0, "", false
	}

	m := matches[bestIdx]
	curr := strings.TrimSpace(m[1])
	numStr := strings.ReplaceAll(m[2], ",", "")
	rawUnit := strings.ToLower(strings.TrimSpace(firstNonEmpty(m[3], m[4])))
	val, err := strconv.ParseFloat(numStr, 64)
	if err != nil {
		return 0, "", false
	}

	// Normalize magnitude suffixes so "$1.2B" and "$1200M" compare on the same base unit.
	unit := curr
	switch rawUnit {
	case "b", "bn", "billion":
		val *= 1e9
		if unit == "" {
			unit = "count"
		}
	case "m", "mn", "million":
		val *= 1e6
		if unit == "" {
			unit = "count"
		}
	case "k", "thousand":
		val *= 1e3
		if unit == "" {
			unit = "count"
		}
	case "%":
		unit = "%"
	case "ms":
		unit = "ms"
	case "s", "sec", "seconds":
		val *= 1000
		unit = "ms"
	case "usd":
		unit = "$"
	default:
		if unit == "" {
			unit = rawUnit
		}
	}
	return val, unit, true
}

func inferTopic(text, fallback string) string {
	trimmed := normalizeSpaces(text)
	if m := kvMetricRe.FindStringSubmatch(trimmed); len(m) == 3 {
		return strings.TrimSpace(m[1])
	}

	// Recognize common quantitative/domain metric keywords for automatic alignment.
	lower := strings.ToLower(trimmed)
	knownMetrics := []struct {
		phrase string
		label  string
	}{
		{"annual recurring revenue", "Annual Recurring Revenue (ARR)"},
		{"arr", "ARR"},
		{"q4 revenue", "Q4 Revenue"},
		{"quarterly revenue", "Quarterly Revenue"},
		{"revenue", "Revenue"},
		{"market share", "Market Share"},
		{"pricing", "Pricing"},
		{"price", "Pricing"},
		{"enterprise seat", "Enterprise Pricing"},
		{"gross margin", "Gross Margin"},
		{"margin", "Margin"},
		{"latency", "Latency"},
		{"p99", "P99 Latency"},
		{"uptime", "Uptime"},
		{"sla", "SLA"},
		{"headcount", "Headcount"},
		{"employees", "Headcount"},
		{"active users", "Active Users"},
		{"customers", "Customer Count"},
		{"growth rate", "Growth Rate"},
		{"soc 2", "SOC 2 Compliance"},
		{"hipaa", "HIPAA Compliance"},
		{"offline mode", "Offline Mode"},
	}
	for _, km := range knownMetrics {
		if containsWordOrPhrase(lower, km.phrase) {
			return km.label
		}
	}

	if fb := normalizeSpaces(fallback); fb != "" {
		return truncateRunes(fb, 80)
	}
	return truncateRunes(trimmed, 60)
}

func containsWordOrPhrase(haystack, needle string) bool {
	idx := strings.Index(haystack, needle)
	if idx < 0 {
		return false
	}
	beforeOK := idx == 0 || !isAlphaNumByte(haystack[idx-1])
	end := idx + len(needle)
	afterOK := end == len(haystack) || !isAlphaNumByte(haystack[end])
	return beforeOK && afterOK
}

func isAlphaNumByte(b byte) bool {
	return (b >= 'a' && b <= 'z') || (b >= '0' && b <= '9')
}

func normalizeTopicKey(s string) string {
	s = strings.ToLower(strings.TrimSpace(s))
	s = nonAlphaNumRe.ReplaceAllString(s, "_")
	return strings.Trim(s, "_")
}

func normalizeUnit(u string) string {
	switch strings.ToLower(strings.TrimSpace(u)) {
	case "$", "usd":
		return "$"
	case "%", "percent", "pct":
		return "%"
	case "ms", "s", "sec", "seconds":
		return "ms"
	default:
		return strings.ToLower(strings.TrimSpace(u))
	}
}

func unitsComparable(a, b string) bool {
	if a == b {
		return true
	}
	if (a == "" && b == "count") || (a == "count" && b == "") {
		return true
	}
	return false
}

func isNegativePolarity(claim string) bool {
	lower := strings.ToLower(claim)
	negators := []string{"does not ", "do not ", "cannot ", "can't ", "lacks ", "no support for ", "not supported", "unsupported", "without "}
	for _, n := range negators {
		if strings.Contains(lower, n) {
			return true
		}
	}
	return false
}

func sharesSignificantToken(a, b string) bool {
	tokensA := significantTokens(a)
	tokensB := significantTokens(b)
	for tok := range tokensA {
		if _, ok := tokensB[tok]; ok {
			return true
		}
	}
	return false
}

func significantTokens(s string) map[string]struct{} {
	stop := map[string]struct{}{
		"the": {}, "and": {}, "for": {}, "with": {}, "that": {}, "this": {},
		"from": {}, "have": {}, "does": {}, "not": {}, "cannot": {}, "into": {},
		"their": {}, "they": {}, "were": {}, "been": {}, "will": {}, "also": {},
	}
	words := nonAlphaNumRe.Split(strings.ToLower(s), -1)
	out := make(map[string]struct{})
	for _, w := range words {
		if len(w) < 4 {
			continue
		}
		if _, skip := stop[w]; skip {
			continue
		}
		out[w] = struct{}{}
	}
	return out
}

func truncateRunes(s string, maxRunes int) string {
	if maxRunes <= 0 {
		return ""
	}
	r := []rune(s)
	if len(r) <= maxRunes {
		return s
	}
	return string(r[:maxRunes-1]) + "…"
}

func firstNonEmpty(vals ...string) string {
	for _, v := range vals {
		if strings.TrimSpace(v) != "" {
			return strings.TrimSpace(v)
		}
	}
	return ""
}
