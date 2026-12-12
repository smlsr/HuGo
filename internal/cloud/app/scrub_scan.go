package app

import (
	"math/bits"
	"regexp"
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
	// scrubAssignKeyAtRe is scrubAssignKeyRe anchored at the start.
	scrubAssignKeyAtRe = regexp.MustCompile(`^(?:` + scrubAssignKeyRe.String() + `)`)
	// scrubKeyStartRe matches text that starts another secret assignment or
	// secret flag, which a spaced empty value must not swallow.
	scrubKeyStartRe   = regexp.MustCompile(`(?i)^(?:--` + scrubSecretKey + `(?:[= \t]|$)|(?:\\)*["']?` + scrubSecretKey + `(?:\\)*["']?[ \t]*[:=])`)
	scrubFlagNameRe   = regexp.MustCompile(`(?i)(--` + scrubSecretKey + `)[ \t]+`)
	scrubGSMPrefixRe  = regexp.MustCompile(`(?i)\bgsm:`)
	scrubFSOpPrefixRe = regexp.MustCompile(`\b(?:open|stat|lstat) `)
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

// closeQuote finds the token closing the string opened by open within
// s[from:limit]. When the string is unclosed, stop is where it ends: limit,
// or for '"' the start of a shallower quote that closes an enclosing string.
func closeQuote(s string, from, limit int, open quoteToken) (tok quoteToken, stop int, closed bool) {
	for i := from; ; {
		t, ok := nextQuote(s, i, limit, open.q)
		switch {
		case !ok:
			return quoteToken{}, limit, false
		case t.depth == open.depth:
			return t, t.start, true
		case open.q == '"' && t.depth < open.depth:
			return quoteToken{}, t.start, false
		}
		i = t.end
	}
}

// enclosingString reports the depth of the innermost double-quoted string
// that s[from:p] leaves open at p.
func enclosingString(s string, from, p int) (int, bool) {
	var open []int
	for i := from; ; {
		tok, ok := nextQuote(s, i, p, '"')
		if !ok {
			break
		}
		k := len(open) - 1
		for k >= 0 && open[k] != tok.depth {
			k--
		}
		if k >= 0 {
			open = open[:k]
		} else {
			open = append(open, tok.depth)
		}
		i = tok.end
	}
	if len(open) == 0 {
		return 0, false
	}
	return open[len(open)-1], true
}

// enclosingClose returns the start (backslash run included) of the first
// double quote in s[from:limit] at depth <= depth, which closes a string
// open at depth; limit when there is none.
func enclosingClose(s string, from, depth, limit int) int {
	for i := from; ; {
		tok, ok := nextQuote(s, i, limit, '"')
		if !ok {
			return limit
		}
		if tok.depth <= depth {
			return tok.start
		}
		i = tok.end
	}
}

// enclosingSpan pairs the double quotes of s[lineStart:at] left to right and
// reports whether a string opened there is still open at at, its escape
// depth, and closeAt, the first quote in s[from:limit] that closes it (at
// that depth or shallower), or limit.
func enclosingSpan(s string, lineStart, at, from, limit int) (open bool, depth, closeAt int) {
	depth, open = enclosingString(s, lineStart, at)
	if !open {
		return false, 0, limit
	}
	return true, depth, enclosingClose(s, from, depth, limit)
}

// valueBound returns where a value starting at v must end, given the
// double-quoted string, if any, that the pairing of s[lineStart:at] leaves
// open (enclosingSpan):
//   - no open string: the end of v's line, so a quote at v opens the value;
//   - the string closes past v: its closing quote. A {...} or [...] value
//     that does not balance before it may hold that quote only when the
//     value balances exactly where the string closes again, so the pairing
//     after the value is unchanged (msg="token={"k":"v"}");
//   - the string's closer is the quote at v: either it closes the string and
//     the value is empty (url="x?secret=" next="v"), or it opens a value
//     after an unmatched quote (err: "detail api_key="v") or nested in that
//     string ("postgres://h?api_key="v w""). The quotes pair up in every
//     reading, so none can be ruled out: the quote at v opens the value,
//     which ends before the next secret key or flag (nextSecretField), so
//     that field is scrubbed on its own in every reading.
func valueBound(s string, at, v int) int {
	lineEnd := len(s)
	if i := strings.IndexByte(s[v:], '\n'); i >= 0 {
		lineEnd = v + i
	}
	lineStart := strings.LastIndexByte(s[:at], '\n') + 1
	open, depth, closeAt := enclosingSpan(s, lineStart, at, v, lineEnd)
	switch {
	case !open:
		return lineEnd
	case closeAt == v:
		return nextSecretField(s, v+1, lineEnd)
	}
	if _, closed := balancedClose(s, v, closeAt); !closed {
		if end, closed := balancedClose(s, v, lineEnd); closed && enclosingClose(s, end, depth, lineEnd) == end {
			return end
		}
	}
	return closeAt
}

// nextSecretField returns the start of the first secret key or secret flag
// in s[from:limit], or limit.
func nextSecretField(s string, from, limit int) int {
	end := limit
	if m := scrubAssignKeyRe.FindStringIndex(s[from:limit]); m != nil {
		end = from + m[0]
	}
	if m := scrubFlagNameRe.FindStringIndex(s[from:end]); m != nil {
		end = from + m[0]
	}
	return end
}

// balancedEnd returns the index after the {...} or [...] value at v,
// skipping quoted strings, or bound when it is not closed before bound.
func balancedEnd(s string, v, bound int) int {
	end, _ := balancedClose(s, v, bound)
	return end
}

// balancedClose is balancedEnd that also reports whether the value closed.
func balancedClose(s string, v, bound int) (int, bool) {
	if v >= bound || s[v] != '{' && s[v] != '[' {
		return bound, false
	}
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
			end, _, closed := closeQuote(s, tok.end, bound, tok)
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

// redactValue returns the end of the value at v and its redacted form: a
// quoted value keeps its opening and closing quote tokens, a {...} or [...]
// JSON value becomes the marker whole, and a plain value becomes REDACTED.
// end == v means there is no value.
func redactValue(s string, v, bound int, plainStops string) (end int, repl string, plain bool) {
	if tok, ok := quoteTokenAt(s, v, bound); ok {
		closeTok, stop, closed := closeQuote(s, tok.end, bound, tok)
		if closed {
			return closeTok.end, s[tok.start:tok.end] + redacted + s[closeTok.start:closeTok.end], false
		}
		return stop, s[tok.start:tok.end] + redacted, false
	}
	if s[v] == '{' || s[v] == '[' {
		return balancedEnd(s, v, bound), redactedMarker, false
	}
	end = plainEnd(s, v, bound, plainStops)
	return end, redacted, true
}

// errorLabel reports whether the secret-named key, quoted by keyQuote and
// followed by sep with its value at v, is a Go error label ("invalid token:
// expired") rather than an assignment: an unquoted key mid-line whose colon
// has whitespace around it, before a value that is not quoted or JSON. An
// unspaced "key:value" is an assignment.
func errorLabel(s, keyQuote, sep string, v int, lineStart bool) bool {
	return strings.Contains(sep, ":") && sep != ":" && keyQuote == "" && !lineStart &&
		(v >= len(s) || strings.IndexByte(`"'\{[`, s[v]) < 0)
}

// assignmentValue decides one scrubAssignKeyRe match, loc (submatch indices
// into s): whether scrubAssignments redacts its value, the value's extent
// [v, end) and replacement, and where scanning resumes. It is the one
// definition of a secret field's value, shared with the URL scanner. Text
// from opaqueFrom up to the key is a URL token that scrubURLs replaces before
// scrubAssignments runs, so its quotes never pair with the line's: the
// value is bounded by the string enclosing opaqueFrom (len(s) for none).
//
// Nothing is redacted when the value is empty or past its enclosing string
// (valueBound), when a spaced empty value is followed by another secret key
// or flag ("password= api_token=x"; unspaced, "password=api_token==", the
// text is the value), or for an errorLabel, after whose colon scanning
// resumes so an assignment inside the text is still found.
func assignmentValue(s string, loc []int, opaqueFrom int) (v, end int, repl string, resume int, ok bool) {
	keyQuote, sep := s[loc[2]:loc[3]], s[loc[8]:loc[9]]
	v = loc[1]
	// An opening quote with no closing quote after the key opens the
	// string that encloses the assignment rather than quoting the key.
	at := loc[0]
	if keyQuote != "" && s[loc[6]:loc[7]] == "" {
		at = loc[4]
	}
	bound := valueBound(s, min(at, opaqueFrom), v)
	if v >= bound {
		return v, v, "", loc[1], false
	}
	if strings.ContainsAny(sep[len(sep)-1:], " \t") && scrubKeyStartRe.MatchString(s[v:bound]) {
		return v, v, "", v, false
	}
	lineStart := loc[0] == 0 || strings.LastIndexByte(s[:loc[0]], '\n') == len(strings.TrimRight(s[:loc[0]], " \t"))-1
	if errorLabel(s, keyQuote, sep, v, lineStart) {
		return v, v, "", loc[9], false
	}
	end, repl, _ = redactValue(s, v, bound, assignPlainStops)
	if end == v {
		return v, v, "", loc[1], false
	}
	return v, end, repl, end, true
}

// shiftIndexes moves submatch indices found in s[by:] to indices into s.
func shiftIndexes(loc []int, by int) {
	for i := range loc {
		if loc[i] >= 0 {
			loc[i] += by
		}
	}
}

// scrubAssignments redacts the value of every secret-named key=value, and
// of every key:value that is not an errorLabel (assignmentValue). A quoted
// value keeps its quote tokens so structured lines stay well formed; a JSON
// value is replaced whole.
func scrubAssignments(s string) string {
	var b strings.Builder
	prev := 0
	for from := 0; from < len(s); {
		loc := scrubAssignKeyRe.FindStringSubmatchIndex(s[from:])
		if loc == nil {
			break
		}
		shiftIndexes(loc, from)
		v, end, repl, resume, ok := assignmentValue(s, loc, len(s))
		if ok {
			b.WriteString(s[prev:v])
			b.WriteString(repl)
			prev = end
		}
		from = resume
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

// scrubFlags redacts the value after a secret-named "--flag value",
// leaving a following flag, a <placeholder>, [option] or (note), and the
// words in flagNonValues alone.
func scrubFlags(s string) string {
	var b strings.Builder
	prev := 0
	for from := 0; from < len(s); {
		loc := scrubFlagNameRe.FindStringIndex(s[from:])
		if loc == nil {
			break
		}
		at, v := from+loc[0], from+loc[1]
		from = v
		bound := valueBound(s, at, v)
		if v >= bound || strings.IndexByte("-<(", s[v]) >= 0 || s[v] == '[' && !looksLikeJSONArray(s, v, bound) {
			continue
		}
		end, repl, plain := redactValue(s, v, bound, flagPlainStops)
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
// parenthesized, angle-bracketed or bare, with gsm:REDACTED.
func scrubGSM(s string) string {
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
		end := me
		if bound := valueBound(s, at, w); w < bound {
			_, quoted := quoteTokenAt(s, w, bound)
			switch {
			case quoted:
				end, _, _ = redactValue(s, w, bound, gsmPlainStops)
			case s[w] == '(' || s[w] == '<':
				closer := byte(')')
				if s[w] == '<' {
					closer = '>'
				}
				end = bound
				if i := strings.IndexByte(s[w:bound], closer); i >= 0 {
					end = w + i + 1
				}
			default:
				if e := plainEnd(s, w, bound, gsmPlainStops); e > w {
					end = e
				}
			}
		}
		b.WriteString(s[prev:at])
		b.WriteString("gsm:" + redacted)
		prev, from = end, end
	}
	b.WriteString(s[prev:])
	return b.String()
}

// scrubFSOps redacts the operand of "open|stat|lstat <operand>:" (the
// fs.PathError shape) unless it is a plain path. A quoted operand runs to
// its closing quote at the same escape depth. An unquoted operand runs to
// the first ':' followed by whitespace, a closing double quote or the end of
// its bound, so colons inside it stay part of it; failing that, to the first
// ':' not followed by '/'.
func scrubFSOps(s string) string {
	var b strings.Builder
	prev := 0
	for from := 0; from < len(s); {
		loc := scrubFSOpPrefixRe.FindStringIndex(s[from:])
		if loc == nil {
			break
		}
		at, v := from+loc[0], from+loc[1]
		from = v
		bound := valueBound(s, at, v)
		if v >= bound {
			continue
		}
		opStart, opEnd := v, -1
		if tok, ok := quoteTokenAt(s, v, bound); ok && tok.q == '"' {
			closeTok, _, closed := closeQuote(s, tok.end, bound, tok)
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
