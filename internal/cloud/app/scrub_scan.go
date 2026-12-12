package app

import (
	"math/bits"
	"regexp"
	"sort"
	"strings"
)

// Quote tokens. A quote preceded by a run of n backslashes sits at escape
// depth trailing-zeros(n+1): '"' and '\\"' (an escaped backslash, then a
// delimiter) are depth 0, '\"' and '\\\\\"' depth 1, '\\\"' depth 2. Each
// embedding of a string in another doubles the run and adds one, so a string
// opened at depth d is closed only by the same quote character at depth d:
// a more deeply escaped quote is content, and a shallower double quote closes
// an enclosing string first. Only double quotes are tracked as enclosing
// strings; a lone apostrophe in prose opens nothing.
type quoteToken struct {
	start, end int // start of the backslash run; index after the quote
	depth      int
	q          byte
}

var (
	scrubAssignKeyRe = regexp.MustCompile(`(?i)((?:\\)*["']|)\b(` + scrubSecretKey + `)((?:\\)*["']|)([ \t]*[:=][ \t]*)`)
	// scrubKeyStartRe matches text that starts another secret assignment or
	// secret flag, which a spaced empty value must not swallow.
	scrubKeyStartRe   = regexp.MustCompile(`(?i)^(?:--` + scrubSecretKey + `(?:[= \t]|$)|(?:\\)*["']?` + scrubSecretKey + `(?:\\)*["']?[ \t]*[:=])`)
	scrubFlagNameRe   = regexp.MustCompile(`(?i)(--` + scrubSecretKey + `)[ \t]+`)
	scrubGSMPrefixRe  = regexp.MustCompile(`(?i)\bgsm:`)
	scrubBearerPrefRe = regexp.MustCompile(`(?i)\b(bearer|basic)[ \t]+`)
	scrubFSOpPrefixRe = regexp.MustCompile(`\b(?:open|stat|lstat) `)
	// scrubSecretTriggerRe detects another secret field, flag, gsm: ref,
	// Bearer/Basic header or fs operation inside a value body so fail-closed
	// passes never consume another field's trigger and leave its value open.
	scrubSecretTriggerRe = regexp.MustCompile(
		`(?i)(?:\b` + scrubSecretKey + `(?:\\)*["']?[ \t]*[:=]|--` + scrubSecretKey + `(?:[ \t=]|$)|\bgsm:|\b(?:bearer|basic)[ \t])|\b(?:open|stat|lstat) `,
	)
)

const (
	assignPlainStops = scrubSpace + `,;&"}`
	flagPlainStops   = scrubSpace + `"'`
	gsmPlainStops    = scrubSpace + `"'<>()`
)

func quoteDepth(run int) int { return bits.TrailingZeros(uint(run + 1)) }

// quoteTokenAt returns the quote token starting at i: a possibly empty run
// of backslashes followed by '"' or '\”, all before limit.
func quoteTokenAt(s string, i, limit int) (quoteToken, bool) {
	j := i
	for j < limit && s[j] == '\\' {
		j++
	}
	if j < limit && (s[j] == '"' || s[j] == '\'') {
		return quoteToken{start: i, end: j + 1, depth: quoteDepth(j - i), q: s[j]}, true
	}
	return quoteToken{}, false
}

// nextQuote returns the first token of quote character q in s[from:limit].
func nextQuote(s string, from, limit int, q byte) (quoteToken, bool) {
	for i := from; i < limit; {
		if s[i] != '\\' && s[i] != q {
			i++
			continue
		}
		if tok, ok := quoteTokenAt(s, i, limit); ok && tok.q == q {
			return tok, true
		}
		i = skipBackslashes(s, i, limit)
	}
	return quoteToken{}, false
}

// skipBackslashes returns the index after the backslash run at i, or i+1.
func skipBackslashes(s string, i, limit int) int {
	j := i
	for j < limit && s[j] == '\\' {
		j++
	}
	if j == i {
		return i + 1
	}
	return j
}

// lineQuotes indexes every double-quote token on a single line in O(L) time.
// Queries use binary search over at most O(log L) distinct depth buckets, so
// every pass stays linear and never rescans earlier parts of the line.
type lineQuotes struct {
	s       string
	toks    []quoteToken
	byDepth [][]int // byDepth[d] holds sorted indices into toks with depth == d
}

func newLineQuotes(s string) *lineQuotes {
	lq := &lineQuotes{s: s}
	for i := 0; i < len(s); {
		if s[i] != '"' && s[i] != '\\' {
			i++
			continue
		}
		tok, ok := quoteTokenAt(s, i, len(s))
		if !ok || tok.q != '"' {
			i = skipBackslashes(s, i, len(s))
			if i < len(s) && s[i] == '\'' {
				i++
			}
			continue
		}
		idx := len(lq.toks)
		lq.toks = append(lq.toks, tok)
		for len(lq.byDepth) <= tok.depth {
			lq.byDepth = append(lq.byDepth, nil)
		}
		lq.byDepth[tok.depth] = append(lq.byDepth[tok.depth], idx)
		i = tok.end
	}
	return lq
}

// firstCloseAtOrAfter returns the earliest double-quote token in s[from:limit]
// with depth <= maxDepth, or ok=false if none exists.
func (lq *lineQuotes) firstCloseAtOrAfter(from, maxDepth, limit int) (quoteToken, bool) {
	best := -1
	top := min(maxDepth, len(lq.byDepth)-1)
	for d := 0; d <= top; d++ {
		idxs := lq.byDepth[d]
		if len(idxs) == 0 {
			continue
		}
		j := sort.Search(len(idxs), func(k int) bool {
			return lq.toks[idxs[k]].start >= from
		})
		if j < len(idxs) {
			idx := idxs[j]
			if lq.toks[idx].start < limit && (best < 0 || lq.toks[idx].start < lq.toks[best].start) {
				best = idx
			}
		}
	}
	if best < 0 {
		return quoteToken{}, false
	}
	return lq.toks[best], true
}

// closeDoubleQuote finds the double-quote token closing open within
// s[from:limit], using the precomputed lineQuotes index in O(d log Q).
func (lq *lineQuotes) closeDoubleQuote(from, limit int, open quoteToken) (tok quoteToken, stop int, closed bool) {
	t, ok := lq.firstCloseAtOrAfter(from, open.depth, limit)
	if !ok {
		return quoteToken{}, limit, false
	}
	if t.depth == open.depth {
		return t, t.start, true
	}
	return quoteToken{}, t.start, false
}

// closeQuote finds the token closing the string opened by open within
// s[from:limit]. Double quotes use the O(d log Q) lineQuotes index; single
// quotes scan forward for a matching depth.
func (lq *lineQuotes) closeQuote(from, limit int, open quoteToken) (tok quoteToken, stop int, closed bool) {
	if open.q == '"' {
		return lq.closeDoubleQuote(from, limit, open)
	}
	for i := from; ; {
		t, ok := nextQuote(lq.s, i, limit, open.q)
		if !ok {
			return quoteToken{}, limit, false
		}
		if t.depth == open.depth {
			return t, t.start, true
		}
		i = t.end
	}
}

// qCursor tracks the open double-quoted string stack monotonically from left
// to right across a single line in O(Q) total time.
type qCursor struct {
	lq   *lineQuotes
	ti   int
	open []int
}

func (lq *lineQuotes) cursor() *qCursor { return &qCursor{lq: lq} }

func (c *qCursor) advanceTo(pos int) {
	for c.ti < len(c.lq.toks) && c.lq.toks[c.ti].end <= pos {
		d := c.lq.toks[c.ti].depth
		c.open = pushQuoteDepth(c.open, d)
		c.ti++
	}
}

func pushQuoteDepth(open []int, depth int) []int {
	for k := len(open) - 1; k >= 0; k-- {
		if open[k] == depth {
			return open[:k]
		}
	}
	return append(open, depth)
}

// enclosing reports whether pos sits inside an open double-quoted string on
// the line, its escape depth, and where that string closes at or after v
// (len(s) when unclosed).
func (c *qCursor) enclosing(pos, v int) (enclosed bool, depth, closeAt int) {
	c.advanceTo(pos)
	if len(c.open) == 0 {
		return false, 0, len(c.lq.s)
	}
	d := c.open[len(c.open)-1]
	if tok, ok := c.lq.firstCloseAtOrAfter(v, d, len(c.lq.s)); ok {
		return true, d, tok.start
	}
	return true, d, len(c.lq.s)
}

// trailingQuoteAtDepth reports whether s ends with a quote token of character
// q at escape depth starting at or after after.
func trailingQuoteAtDepth(s string, after, depth int, q byte) (int, bool) {
	if len(s) <= after || s[len(s)-1] != q {
		return 0, false
	}
	i := len(s) - 1
	for i > after && s[i-1] == '\\' {
		i--
	}
	if quoteDepth(len(s)-1-i) != depth {
		return 0, false
	}
	return i, true
}

// isCleanAfterQuote reports whether s[pos:] begins with end-of-line or a
// delimiter that can legitimately follow a closed quoted value.
func isCleanAfterQuote(s string, pos int) bool {
	if pos >= len(s) {
		return true
	}
	if strings.IndexByte(scrubSpace+",;)]}>:.", s[pos]) >= 0 {
		return true
	}
	return s[pos] == '\\' && pos+1 < len(s) && strings.IndexByte("nrt", s[pos+1]) >= 0
}

// isCleanAfterQuoteDepth reports whether s[pos:] begins with zero or more
// strictly shallower closing double-quote tokens (nested string closers)
// followed by end-of-line or a clean delimiter.
func isCleanAfterQuoteDepth(s string, pos, maxDepth int) bool {
	for pos < len(s) {
		tok, ok := quoteTokenAt(s, pos, len(s))
		if !ok || tok.q != '"' || tok.depth >= maxDepth {
			break
		}
		pos, maxDepth = tok.end, tok.depth
	}
	return isCleanAfterQuote(s, pos)
}

// isCleanAfterBound reports whether an enclosing string's closing quote at
// bound is followed by end-of-line or a clean delimiter.
func isCleanAfterBound(s string, bound int) bool {
	if bound >= len(s) {
		return true
	}
	if tok, ok := quoteTokenAt(s, bound, len(s)); ok {
		return isCleanAfterQuoteDepth(s, tok.end, tok.depth)
	}
	return isCleanAfterQuote(s, bound)
}

// gluedQuoteFollows reports whether s[end:] starts with a quote token
// immediately glued to non-delimiter content (e.g. password=abc"SecTok" or
// msg="password=abc"SecTok").
func gluedQuoteFollows(s string, end int) bool {
	if tok, ok := quoteTokenAt(s, end, len(s)); ok {
		return !isCleanAfterQuoteDepth(s, tok.end, tok.depth)
	}
	return false
}

// failClosedQuoted redacts from tok.end to the end of the line, preserving a
// matching closing quote only if it is the very last token on the line.
func failClosedQuoted(s string, tok quoteToken) (int, string) {
	if tailStart, ok := trailingQuoteAtDepth(s, tok.end, tok.depth, tok.q); ok {
		return len(s), s[tok.start:tok.end] + redacted + s[tailStart:]
	}
	return len(s), s[tok.start:tok.end] + redacted
}

// balancedClose returns the index after the balanced {...} or [...] value at
// v within s[:bound], skipping quoted strings, and whether it closed before
// bound.
func (lq *lineQuotes) balancedClose(v, bound int) (int, bool) {
	s := lq.s
	depth := 0
	for i := v; i < bound; {
		switch s[i] {
		case '{', '[':
			depth++
			i++
		case '}', ']':
			depth--
			i++
			if depth == 0 {
				return i, true
			}
		case '"', '\\':
			tok, ok := quoteTokenAt(s, i, bound)
			if !ok || tok.q != '"' {
				i = skipBackslashes(s, i, bound)
				continue
			}
			end, _, closed := lq.closeDoubleQuote(tok.end, bound, tok)
			if !closed {
				return bound, false
			}
			i = end.end
		default:
			i++
		}
	}
	return bound, false
}

// looksLikeJSONArray tells a JSON array after a flag from a [placeholder].
func looksLikeJSONArray(s string, v, bound int) bool {
	i := v + 1
	for i < bound && (s[i] == ' ' || s[i] == '\t') {
		i++
	}
	return i < bound && (strings.IndexByte(`"\{[]`, s[i]) >= 0 || s[i] >= '0' && s[i] <= '9')
}

// plainEnd returns where an unquoted value at v stops: at bound, a byte in
// stops, or a backslash run that escapes a double quote or reaches bound.
func plainEnd(s string, v, bound int, stops string) int {
	for i := v; i < bound; {
		c := s[i]
		if strings.IndexByte(stops, c) >= 0 {
			return i
		}
		if c != '\\' {
			i++
			continue
		}
		if tok, ok := quoteTokenAt(s, i, bound); ok && tok.q == '"' {
			return i
		}
		if i = skipBackslashes(s, i, bound); i == bound {
			return v + len(strings.TrimRight(s[v:bound], `\`))
		}
	}
	return bound
}

// redactValue returns the end of the value at v on a single line and its
// redacted form, failing closed to len(s) whenever quotes, brackets or
// embedded secret triggers make the value boundary ambiguous:
//   - when enclosed && closeAt == v, the quote at v could close the enclosing
//     string or open the value; anything after it on the line is redacted.
//   - a quoted value keeps its opening and closing quotes when it closes
//     cleanly inside bound with no embedded secret trigger and a clean
//     post-quote delimiter; otherwise it fails closed.
//   - a {...} or [...] value that closes cleanly before bound becomes
//     [REDACTED]; an unclosed one fails closed to len(s).
//   - a plain value whose body contains an embedded secret trigger before
//     end-of-line fails closed to len(s).
//
// end == v means there is no value.
func (lq *lineQuotes) redactValue(v int, enclosed bool, closeAt int, plainStops string) (end int, repl string, plain bool) {
	s := lq.s
	if v >= len(s) {
		return v, "", false
	}
	if enclosed && closeAt == v {
		tok, ok := quoteTokenAt(s, v, len(s))
		if !ok || tok.end >= len(s) {
			return v, "", false
		}
		end, repl = failClosedQuoted(s, tok)
		return end, repl, false
	}
	bound := len(s)
	if enclosed {
		bound = closeAt
	}
	if tok, ok := quoteTokenAt(s, v, bound); ok {
		return lq.redactQuotedValue(tok, bound)
	}
	if s[v] == '{' || s[v] == '[' {
		end, closed := lq.balancedClose(v, bound)
		if !closed {
			return len(s), redactedMarker, false
		}
		return end, redactedMarker, false
	}
	end = plainEnd(s, v, bound, plainStops)
	if end > v && end < len(s) && (scrubSecretTriggerRe.MatchString(s[v:fieldWindowEnd(s, end)]) || gluedQuoteFollows(s, end)) {
		return len(s), redacted, false
	}
	return end, redacted, true
}

func (lq *lineQuotes) redactQuotedValue(tok quoteToken, bound int) (int, string, bool) {
	s := lq.s
	closeTok, stop, closed := lq.closeQuote(tok.end, bound, tok)
	if !closed {
		if stop < len(s) && (stop < bound || scrubSecretTriggerRe.MatchString(s[tok.end:stop]) || !isCleanAfterBound(s, bound)) {
			end, repl := failClosedQuoted(s, tok)
			return end, repl, false
		}
		return stop, s[tok.start:tok.end] + redacted, false
	}
	body := s[tok.end:closeTok.start]
	hasTrigger := scrubSecretTriggerRe.MatchString(body)
	if closeTok.end == bound {
		if bound < len(s) && hasTrigger && !isCleanAfterBound(s, bound) {
			end, repl := failClosedQuoted(s, tok)
			return end, repl, false
		}
		return closeTok.end, s[tok.start:tok.end] + redacted + s[closeTok.start:closeTok.end], false
	}
	if !isCleanAfterQuoteDepth(s, closeTok.end, closeTok.depth) || hasTrigger {
		if bound < len(s) && !hasTrigger && isCleanAfterBound(s, bound) {
			return bound, s[tok.start:tok.end] + redacted, false
		}
		end, repl := failClosedQuoted(s, tok)
		return end, repl, false
	}
	return closeTok.end, s[tok.start:tok.end] + redacted + s[closeTok.start:closeTok.end], false
}

// scrubAssignments redacts every secret-named key=value, and every key:value
// whose key is quoted (JSON), whose separator is unspaced, whose value is
// quoted or a JSON object/array, or whose key starts the line (YAML). A bare
// "key: text" mid-line is a Go error label, not an assignment; scanning
// resumes after its colon so an assignment inside the text is still found.
func scrubAssignments(s string) string {
	lq := newLineQuotes(s)
	qc := lq.cursor()
	var b strings.Builder
	prev := 0
	for from := 0; from < len(s); {
		loc := scrubAssignKeyRe.FindStringSubmatchIndex(s[from:])
		if loc == nil {
			break
		}
		for i := range loc {
			if loc[i] >= 0 {
				loc[i] += from
			}
		}
		keyQuote, sep, v := s[loc[2]:loc[3]], s[loc[8]:loc[9]], loc[1]
		if v >= len(s) {
			from = v
			continue
		}
		// An opening quote with no closing quote after the key opens the
		// string that encloses the assignment rather than quoting the key.
		at := loc[0]
		if keyQuote != "" && s[loc[6]:loc[7]] == "" {
			at = loc[4]
		}
		enclosed, _, closeAt := qc.enclosing(at, v)
		bound := len(s)
		if enclosed && closeAt > v {
			bound = closeAt
		}
		// "password= api_token=x": a spaced empty value followed by another
		// secret key or flag leaves that key for the next match. Unspaced
		// ("password=api_token==") the text is the value.
		if strings.ContainsAny(sep[len(sep)-1:], " \t") && scrubKeyStartRe.MatchString(s[v:bound]) {
			from = v
			continue
		}
		lineStart := strings.TrimLeft(s[:loc[0]], " \t") == ""
		if strings.Contains(sep, ":") && strings.ContainsAny(sep, " \t") &&
			keyQuote == "" && strings.IndexByte(`"'\{[`, s[v]) < 0 && !lineStart {
			from = loc[9]
			continue
		}
		end, repl, _ := lq.redactValue(v, enclosed, closeAt, assignPlainStops)
		if end == v {
			from = v
			continue
		}
		b.WriteString(s[prev:v])
		b.WriteString(repl)
		prev, from = end, end
	}
	b.WriteString(s[prev:])
	return b.String()
}

// flagNonValues are the words usage and hint text puts after a flag name
// (pflag type placeholders and prose connectors); they are not values.
var flagNonValues = map[string]bool{
	"string": true, "strings": true, "stringArray": true, "int": true, "bool": true, "duration": true,
	"or": true, "and": true, "is": true, "to": true, "flag": true, "value": true, "not": true, "with": true,
}

// scrubFlags redacts the value after a secret-named "--flag value", leaving
// a following flag, a <placeholder>, [option] or (note), and the words in
// flagNonValues alone.
func scrubFlags(s string) string {
	lq := newLineQuotes(s)
	qc := lq.cursor()
	var b strings.Builder
	prev := 0
	for from := 0; from < len(s); {
		loc := scrubFlagNameRe.FindStringIndex(s[from:])
		if loc == nil {
			break
		}
		at, v := from+loc[0], from+loc[1]
		from = v
		if v >= len(s) {
			continue
		}
		enclosed, _, closeAt := qc.enclosing(at, v)
		bound := len(s)
		if enclosed && closeAt > v {
			bound = closeAt
		}
		if strings.IndexByte("-<(", s[v]) >= 0 || s[v] == '[' && !looksLikeJSONArray(s, v, bound) {
			continue
		}
		end, repl, plain := lq.redactValue(v, enclosed, closeAt, flagPlainStops)
		if end == v || plain && flagNonValues[strings.TrimRight(s[v:end], ".,;:)]")] {
			continue
		}
		b.WriteString(s[prev:v])
		b.WriteString(repl)
		prev, from = end, end
	}
	b.WriteString(s[prev:])
	return b.String()
}

// scrubGSM replaces every gsm: reference, quoted (at any escape depth),
// parenthesized, angle-bracketed or bare, with gsm:REDACTED, failing closed
// when an ambiguous quote or unclosed bracket crosses an enclosing string.
func scrubGSM(s string) string {
	lq := newLineQuotes(s)
	qc := lq.cursor()
	var b strings.Builder
	prev := 0
	for from := 0; from < len(s); {
		loc := scrubGSMPrefixRe.FindStringIndex(s[from:])
		if loc == nil {
			break
		}
		at, me := from+loc[0], from+loc[1]
		w := me
		for w < len(s) && (s[w] == ' ' || s[w] == '\t') {
			w++
		}
		end, repl := me, "gsm:"+redacted
		if w < len(s) {
			enclosed, _, closeAt := qc.enclosing(at, w)
			if enclosed && closeAt == w {
				if tok, ok := quoteTokenAt(s, w, len(s)); ok && tok.end < len(s) {
					var val string
					end, val = failClosedQuoted(s, tok)
					repl = "gsm:" + s[me:w] + val
				}
			} else {
				bound := len(s)
				if enclosed {
					bound = closeAt
				}
				if tok, ok := quoteTokenAt(s, w, bound); ok {
					end, _, _ = lq.redactQuotedValue(tok, bound)
				} else if s[w] == '(' || s[w] == '<' {
					closer := byte(')')
					if s[w] == '<' {
						closer = '>'
					}
					if i := strings.IndexByte(s[w:bound], closer); i >= 0 {
						end = w + i + 1
						if end < len(s) && scrubSecretTriggerRe.MatchString(s[w+1:w+i]) {
							end = len(s)
						}
					} else {
						end = len(s)
					}
				} else if e := plainEnd(s, w, bound, gsmPlainStops); e > w {
					end = e
					if end < len(s) && (scrubSecretTriggerRe.MatchString(s[w:fieldWindowEnd(s, end)]) || gluedQuoteFollows(s, end)) {
						end = len(s)
					}
				}
			}
		}
		b.WriteString(s[prev:at])
		b.WriteString(repl)
		prev, from = end, end
	}
	b.WriteString(s[prev:])
	return b.String()
}

// scrubBearer replaces Bearer and Basic credentials on a single line,
// handling quoted credentials and failing closed if a matched credential
// swallows another secret trigger before end-of-line.
func scrubBearer(s string) string {
	lq := newLineQuotes(s)
	qc := lq.cursor()
	var b strings.Builder
	prev := 0
	for from := 0; from < len(s); {
		loc := scrubBearerPrefRe.FindStringSubmatchIndex(s[from:])
		if loc == nil {
			break
		}
		at, v := from+loc[0], from+loc[1]
		scheme := s[from+loc[2] : from+loc[3]]
		from = v
		if v >= len(s) {
			continue
		}
		enclosed, _, closeAt := qc.enclosing(at, v)
		if enclosed && closeAt == v {
			if tok, ok := quoteTokenAt(s, v, len(s)); ok && tok.end < len(s) {
				end, repl := failClosedQuoted(s, tok)
				b.WriteString(s[prev:at])
				b.WriteString(scheme + " " + repl)
				prev, from = end, end
			}
			continue
		}
		bound := len(s)
		if enclosed {
			bound = closeAt
		}
		if tok, ok := quoteTokenAt(s, v, bound); ok {
			end, repl, _ := lq.redactQuotedValue(tok, bound)
			b.WriteString(s[prev:at])
			b.WriteString(scheme + " " + repl)
			prev, from = end, end
			continue
		}
		end := v
		for end < bound && isBearerByte(s[end]) {
			end++
		}
		if end == v {
			continue
		}
		if end < len(s) && (scrubSecretTriggerRe.MatchString(s[v:fieldWindowEnd(s, end)]) || gluedQuoteFollows(s, end)) {
			end = len(s)
		}
		b.WriteString(s[prev:at])
		b.WriteString(scheme + " " + redacted)
		prev, from = end, end
	}
	b.WriteString(s[prev:])
	return b.String()
}

func isBearerByte(c byte) bool {
	return c >= 'A' && c <= 'Z' || c >= 'a' && c <= 'z' || c >= '0' && c <= '9' ||
		strings.IndexByte("._~+/=:,-", c) >= 0
}

// scrubFSOps redacts the operand of "open|stat|lstat <operand>:" (the
// fs.PathError shape) unless it is a plain path. A quoted operand runs to
// its closing quote at the same escape depth. An unquoted operand runs to
// the first ':' followed by whitespace, a closing double quote or the end of
// its bound, so colons inside it stay part of it; failing that, to the first
// ':' not followed by '/'.
func scrubFSOps(s string) string {
	lq := newLineQuotes(s)
	qc := lq.cursor()
	var b strings.Builder
	prev := 0
	for from := 0; from < len(s); {
		loc := scrubFSOpPrefixRe.FindStringIndex(s[from:])
		if loc == nil {
			break
		}
		at, v := from+loc[0], from+loc[1]
		from = v
		if v >= len(s) {
			continue
		}
		enclosed, _, closeAt := qc.enclosing(at, v)
		bound := len(s)
		if enclosed && closeAt > v {
			bound = closeAt
		}
		opStart, opEnd := v, -1
		if tok, ok := quoteTokenAt(s, v, bound); ok && tok.q == '"' {
			closeTok, _, closed := lq.closeDoubleQuote(tok.end, bound, tok)
			if !closed || closeTok.end >= bound || s[closeTok.end] != ':' ||
				closeTok.end+1 < bound && s[closeTok.end+1] == '/' {
				continue
			}
			opStart, opEnd = tok.end, closeTok.start
		} else {
			opEnd = fsOperandEnd(s, v, bound)
		}
		if opEnd <= opStart || isSafePath(s[opStart:opEnd]) {
			continue
		}
		b.WriteString(s[prev:opStart])
		b.WriteString(redactedMarker)
		prev, from = opEnd, opEnd
	}
	b.WriteString(s[prev:])
	return b.String()
}

func fsOperandEnd(s string, v, bound int) int {
	fallback := -1
	for i := v; i < bound; i++ {
		c := s[i]
		if strings.IndexByte(scrubSpace+`"`, c) >= 0 {
			break
		}
		if c == '\\' {
			if tok, ok := quoteTokenAt(s, i, bound); ok && tok.q == '"' {
				break
			}
			continue
		}
		if c != ':' {
			continue
		}
		next := i + 1
		if next == bound || strings.IndexByte(scrubSpace, s[next]) >= 0 {
			return i
		}
		if tok, ok := quoteTokenAt(s, next, bound); ok && tok.q == '"' {
			return i
		}
		if fallback < 0 && s[next] != '/' {
			fallback = i
		}
	}
	return fallback
}
