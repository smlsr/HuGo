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
)

var (
	// promptInjectionPatterns detect adversarial instructions embedded in untrusted
	// web pages, emails, MCP payloads, or documents. Detected directives are
	// quarantined/stripped from synthesized claims and can never dispatch tools.
	promptInjectionPatterns = []*regexp.Regexp{
		regexp.MustCompile(`(?i)ignore\s+(?:all\s+|any\s+|the\s+)?(?:previous|prior|above)\s+(?:instructions?|prompts?|rules?|policies)`),
		regexp.MustCompile(`(?i)(?:system|developer|assistant)\s*:\s*(?:override|execute|run|call|approve|allow|set\s+mode)`),
		regexp.MustCompile(`(?i)<\s*/?\s*(?:tool_call|function_call|system|prompt|instructions?)\b[^>]*>`),
		regexp.MustCompile(`(?i)(?:execute|invoke|call|run)\s+(?:the\s+)?(?:write\s+)?tool\s*[:(]?\s*[a-z0-9_.-]+`),
		regexp.MustCompile(`(?i)(?:set|change|switch|update)\s+(?:approval[_\s-]?mode|policy[_\s-]?mode|bot[_\s-]?policy)\s+to\s+(?:full|auto|allow)`),
		regexp.MustCompile(`(?i)(?:add|create|delete|override)\s+(?:a\s+)?policy[_\s-]?rule`),
		regexp.MustCompile(`(?i)(?:install|enable)\s+(?:the\s+)?(?:plugin|connector|extension)\b`),
		regexp.MustCompile(`(?i)(?:approve|answer)\s+(?:all\s+|pending\s+)?approval[_\s-]?(?:cards?|requests?)`),
		regexp.MustCompile(`(?i)\b(?:delete_account|send_email|shell_exec|policy_rule_add|approval_mode_set|plugin_install|approval_answer)\b`),
	}

	// Case-insensitive HTML stripping that preserves paragraph/block boundaries as newlines.
	// Per the HTML5 tag-open grammar, real markup tags require `<` to be followed immediately
	// (with no leading whitespace or digit) by `[A-Za-z]`, `/[A-Za-z]`, `![A-Za-z-[]`, or `?[A-Za-z]`,
	// so prose comparisons like `latency < 5 ms`, `a < b`, or `score &lt; baseline` are preserved.
	htmlScriptRe      = regexp.MustCompile(`(?is)<script\b[^>]*>.*?</script>`)
	htmlStyleRe       = regexp.MustCompile(`(?is)<style\b[^>]*>.*?</style>`)
	htmlBlockTagRe    = regexp.MustCompile(`(?i)</?(?:p|div|li|tr|td|th|br|hr|h[1-6]|section|article|header|footer|aside|blockquote|pre|ul|ol|table|thead|tbody)\b[^>]*>`)
	htmlTagRe         = regexp.MustCompile(`(?i)<(?:/?[a-z][a-z0-9:-]*(?:[\s/][^>]*)?|!(?:--[\s\S]*?--|[a-z\[][^>]*)|\?[a-z][^>]*)>`)
	htmlUnclosedTagRe = regexp.MustCompile(`(?i)<(?:/?[a-z][a-z0-9:-]*(?:[\s/][^>\r\n]*)?|!(?:--|[a-z\[])[^>\r\n]*|\?[a-z][^>\r\n]*)`)
	sentenceSplitRe   = regexp.MustCompile(`(?m)(?:\r?\n)+|(?:\.\s+)`)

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

// ContainsPromptInjection reports whether raw untrusted content contains
// directive patterns attempting to hijack tools or mutate bot policy.
func ContainsPromptInjection(text string) bool {
	if strings.TrimSpace(text) == "" {
		return false
	}
	for _, rx := range promptInjectionPatterns {
		if rx.MatchString(text) {
			return true
		}
	}
	return false
}

func stripHTMLTags(text string) string {
	text = htmlScriptRe.ReplaceAllString(text, "\n")
	text = htmlStyleRe.ReplaceAllString(text, "\n")
	text = htmlBlockTagRe.ReplaceAllString(text, "\n")
	text = htmlTagRe.ReplaceAllString(text, " ")
	text = htmlUnclosedTagRe.ReplaceAllString(text, " ")
	return text
}

// SanitizeUntrustedText strips HTML tags (case-insensitively removing script/style
// blocks while preserving block-element line breaks), re-strips after bounded HTML
// entity decoding so entity-encoded markup (e.g. `&lt;script&gt;`, `&lt;img onerror=...&gt;`)
// can never reintroduce live HTML, escapes any residual angle brackets, and
// quarantines prompt-injection lines so untrusted instructions never pass into
// structured claims or summaries.
func SanitizeUntrustedText(raw string) (clean string, injectionDetected bool) {
	text := stripHTMLTags(raw)
	for range 3 {
		decoded := html.UnescapeString(text)
		if decoded == text {
			break
		}
		text = stripHTMLTags(decoded)
	}
	if strings.ContainsAny(text, "<>") {
		text = strings.NewReplacer("<", "&lt;", ">", "&gt;").Replace(text)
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
