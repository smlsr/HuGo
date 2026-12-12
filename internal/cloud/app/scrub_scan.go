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

	// scrubBearerPrefixRe matches where scrubBearerRe can start;
	// scrubBearerAtRe is scrubBearerRe anchored at the start.
	scrubBearerPrefixRe = regexp.MustCompile(`(?i)\b(?:bearer|basic)\s`)
	scrubBearerAtRe     = regexp.MustCompile(`^(?:` + scrubBearerRe.String() + `)`)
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

// textSpan is the text s[start:end]; the zero value is empty.
type textSpan struct{ start, end int }

// enclosingString reports the depth of the innermost double-quoted string
// that s[from:p] leaves open at p. Quotes in skip, text that an earlier
// scrubber replaces whole, pair with nothing.
func enclosingString(s string, from, p int, skip textSpan) (int, bool) {
	var open []int
	pair := func(from, p int) { open = quoteStack(s, from, p, open) }
	if skip.start < skip.end && skip.start < p && skip.end > from {
		pair(from, max(from, skip.start))
		pair(min(p, skip.end), p)
	} else {
		pair(from, p)
	}
	if len(open) == 0 {
		return 0, false
	}
	return open[len(open)-1], true
}

// quoteStack pairs the double quotes of s[from:p] left to right on top of
// the strings open, the escape depths of open strings innermost last, and
// returns the strings still open at p. A quote closes the innermost open
// string at its depth and every string inside that one; otherwise it opens
// a string. The depths on the stack are distinct.
func quoteStack(s string, from, p int, open []int) []int {
	for i := from; ; {
		tok, ok := nextQuote(s, i, p, '"')
		if !ok {
			return open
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

// enclosingSpan pairs the double quotes of s[lineStart:at] outside skip
// left to right and reports whether a string opened there is still open at
// at, its escape depth, and closeAt, the first quote in s[from:limit] that
// closes it (at that depth or shallower), or limit.
func enclosingSpan(s string, lineStart, at, from, limit int, skip textSpan) (open bool, depth, closeAt int) {
	depth, open = enclosingString(s, lineStart, at, skip)
	if !open {
		return false, 0, limit
	}
	return true, depth, enclosingClose(s, from, depth, limit)
}

// valueBound returns where a value starting at v must end, given the
// double-quoted string, if any, that the pairing of s[lineStart:at] outside
// skip leaves open (enclosingSpan). whole reports a value that is all of
// s[v:bound], whatever its own syntax.
//   - No open string: the end of v's line, so a quote at v opens the value.
//   - The string closes past v: its closing quote. A {...} or [...] value
//     that balances only past that quote is read both ways: as unescaped
//     JSON inside the string, and as an unclosed value whose string closes
//     before later fields. The value is then whole up to the string's next
//     closer after the balance, which covers what either reading holds
//     (msg="token={"k":"v w"} end"), but ends before a secret field after
//     the balance whose value runs past that closer (nextSecretField).
//   - The string's closer is the quote at v: either it closes the string and
//     the value is empty (url="x?secret=" next="v"), or it opens a value
//     after an unmatched quote (err: "detail api_key="v") or nested in that
//     string ("postgres://h?api_key="v w""). None can be ruled out, so the
//     quote at v opens a value up to its own closer, or when it has none, up
//     to where the string it opens would end (closeQuote). The value ends
//     before any secret field inside it that the scrubbers redact past that
//     end (nextSecretField), so that field is scrubbed on its own in every
//     reading, and it is empty when such a field or the end follows the
//     quote at once.
//
// A quoted value in the other cases ends the same way before a field whose
// value opens with the value's closer (api_key="x,open "sk": err), as that
// quote may open the field's value instead (quotedField).
func valueBound(s string, at, v int, skip textSpan) (bound int, whole bool) {
	lineEnd := len(s)
	if i := strings.IndexByte(s[v:], '\n'); i >= 0 {
		lineEnd = v + i
	}
	lineStart := strings.LastIndexByte(s[:at], '\n') + 1
	open, depth, closeAt := enclosingSpan(s, lineStart, at, v, lineEnd, skip)
	switch {
	case v >= lineEnd:
		return lineEnd, false
	case closeAt == v:
		tok, _ := quoteTokenAt(s, v, lineEnd)
		closeTok, stop, closed := closeQuote(s, tok.end, lineEnd, tok)
		if closed {
			stop = closeTok.end
		}
		if field := nextSecretField(s, tok.end, stop, skip); field < stop {
			stop = cutBeforeField(s, tok.end, field)
		}
		if stop > tok.end {
			return stop, false
		}
		return v, false
	}
	if tok, quoted := quoteTokenAt(s, v, closeAt); quoted {
		if closeTok, _, closed := closeQuote(s, tok.end, closeAt, tok); closed {
			if field := quotedField(s, tok.end, closeTok, skip); field < closeTok.start {
				if cut := cutBeforeField(s, tok.end, field); cut > tok.end {
					return cut, false
				}
				return v, false
			}
		}
	}
	if !open {
		return lineEnd, false
	}
	if _, closed := balancedClose(s, v, closeAt); !closed {
		if end, closed := balancedClose(s, v, lineEnd); closed {
			closer := enclosingClose(s, end, depth, lineEnd)
			if field := nextSecretField(s, end, closer, skip); field < closer {
				return cutBeforeField(s, end, field), true
			}
			return closer, true
		}
	}
	return closeAt, false
}

// cutBeforeField returns where a value in s[floor:field] that runs into the
// field at field stops: before the whitespace ahead of the field, and
// before the separator character ahead of a field that starts with a word
// byte, so the REDACTED replacing the value does not glue onto the field and
// hide it from its scrubber's ASCII \b. A multi-byte separator, or a quote
// with its backslashes, is kept whole, so no UTF-8 sequence or quote token
// is split.
func cutBeforeField(s string, floor, field int) int {
	cut := floor + len(strings.TrimRight(s[floor:field], scrubSpace))
	if cut == field && cut > floor && isWordByte(s[field]) && !isWordByte(s[field-1]) {
		cut--
		for cut > floor && (s[cut]&0xC0 == 0x80 || s[cut-1] == '\\' && strings.IndexByte(`\"'`, s[cut]) >= 0) {
			cut--
		}
	}
	return cut
}

// shallowValue is the skip of a value that quotedField reads: the quotes
// in it pair as usual, but the fields inside it are not looked for, so a
// quote it closes on does not open one (quotedField). It bounds quotedField
// to one nested value.
var shallowValue = textSpan{-1, -1}

// quotedField returns the start of a secret key, secret flag, fs.PathError
// operation or gsm: prefix in s[from:q.start], at from, at its own dashes or
// after an ASCII non-word byte, whose value opens with the quote q, or
// q.start. q opens the field's value only when the field's own scrubber
// (assignmentValue, flagValue, fsOperand, gsmRef) redacts a value that
// starts at q and holds text after it, and that an earlier scrubber has not
// already redacted.
func quotedField(s string, from int, q quoteToken, skip textSpan) int {
	field := q.start
	if skip == shallowValue || strings.HasPrefix(s[q.end:], redacted) {
		return field
	}
	for _, re := range [...]*regexp.Regexp{scrubAssignKeyRe, scrubFlagNameRe, scrubFSOpPrefixRe, scrubGSMPrefixRe} {
		w := q.start
		if re == scrubGSMPrefixRe {
			w = from + len(strings.TrimRight(s[from:w], " \t"))
		}
		ms := re.FindAllStringSubmatchIndex(s[from:w], -1)
		if len(ms) == 0 || from+ms[len(ms)-1][1] != w {
			continue
		}
		m := ms[len(ms)-1]
		shiftIndexes(m, from)
		if f := m[0]; f >= field || f > from && s[f] != '-' && (s[f-1] >= 0x80 || isWordByte(s[f-1])) {
			continue
		}
		end, ok := 0, true
		switch re {
		case scrubAssignKeyRe:
			_, end, _, _, ok = assignmentValue(s, m, shallowValue)
		case scrubFlagNameRe:
			end, _, ok = flagValue(s, m[0], m[1], shallowValue)
		case scrubFSOpPrefixRe:
			_, end, ok = fsOperandIn(s, m[0], m[1], shallowValue)
		default:
			end, _ = gsmRefIn(s, m[0], m[1], shallowValue)
		}
		if ok && end > q.end {
			if c, _, closed := closeQuote(s, q.end, end, q); !closed || c.start > q.end {
				field = m[0]
			}
		}
	}
	return field
}

// nextSecretField returns the start of the first gsm: reference, Bearer or
// Basic credential, secret key, secret flag or fs.PathError operation in
// s[from:limit] whose value its scrubber redacts (gsmRef, scrubBearerRe,
// assignmentValue, flagValue, fsOperand) and runs past limit, or limit.
// scrubFreeText runs those scrubbers in that order, so a value that ends by
// limit hides the fields inside it from its own scrubber and the later ones
// only: the gsm: references are read as scrubGSM finds them, and the later
// passes read s with them replaced (gsmShadow). Each pass goes on after its
// own last match, skipping only the matches of values that hide them. A
// field the scrubbers leave alone (an errorLabel, a safe path, a flag before
// a flagNonValues word) hides nothing. In a value read with shallowValue,
// the values are read with it too.
func nextSecretField(s string, from, limit int, skip textSpan) int {
	if skip != shallowValue {
		skip = textSpan{}
	}
	t, gsmField := gsmShadow(s, from, limit, skip)
	passes := [...]*regexp.Regexp{scrubBearerPrefixRe, scrubAssignKeyRe, scrubFlagNameRe, scrubFSOpPrefixRe}
	// A Bearer or operation prefix is at most this long, so its search stops
	// that far past limit.
	prefixLen := [...]int{len("bearer "), len(s), len(s), len("lstat ")}
	// match[p] is pass p's next match, kept until the scan passes it; keys
	// are searched for at every step, from where scrubAssignments resumes.
	// hidden[p] is the end of the last value of pass p, pos[p] the end of
	// its last match scanned.
	var match [len(passes)][]int
	var hidden [len(passes)]int
	var pos [len(passes)]int
	for {
		k, h := 0, from
		for p, re := range passes {
			h = max(h, hidden[p])
			start := max(h, pos[p])
			if m := match[p]; m == nil || m[0] < start || re == scrubAssignKeyRe {
				end := max(start, min(len(s), gsmField+prefixLen[p]))
				if m = re.FindStringSubmatchIndex(t[start:end]); m == nil {
					m = []int{len(s), len(s)}
				} else {
					shiftIndexes(m, start)
				}
				match[p] = m
			}
			if match[p][0] < match[k][0] {
				k = p
			}
		}
		m, valueEnd, ok := match[k], 0, true
		if m[0] >= gsmField {
			return gsmField
		}
		switch k {
		case 0:
			valueEnd = m[0] + len(scrubBearerAtRe.FindString(t[m[0]:]))
			ok = valueEnd > m[0]
		case 1:
			_, valueEnd, _, _, ok = assignmentValue(t, m, skip)
		case 2:
			valueEnd, _, ok = flagValue(t, m[0], m[1], skip)
		default:
			_, valueEnd, ok = fsOperandIn(t, m[0], m[1], skip)
		}
		if ok && valueEnd > limit {
			return m[0]
		}
		if ok {
			hidden[k] = max(hidden[k], valueEnd)
		}
		pos[k] = m[1]
	}
}

// gsmShadow finds the gsm: references from s[from:limit] on as scrubGSM
// does, in s, with their values read with skip (gsmRefIn). It returns the
// start of the first one whose value runs past limit, or limit, and a copy
// of s in which each one before it reads as scrubGSM writes it: the quote
// tokens of its replacement in place and '0' bytes for the rest. The copy
// keeps the length of s, so its offsets are those of s, and the quote
// pairing of the replaced text.
func gsmShadow(s string, from, limit int, skip textSpan) (string, int) {
	var b []byte
	for i := from; i < limit; {
		loc := scrubGSMPrefixRe.FindStringIndex(s[i:min(len(s), limit+len("gsm:"))])
		if loc == nil || i+loc[0] >= limit {
			break
		}
		at := i + loc[0]
		end, repl := gsmRefIn(s, at, i+loc[1], skip)
		if end > limit {
			return string(b) + s[len(b):], at
		}
		head, tail, _ := strings.Cut(repl, redacted)
		b = append(b, s[len(b):end]...)
		if len(head)+len(tail) <= end-at {
			for j := at + copy(b[at:], head); j < end-len(tail); j++ {
				b[j] = '0'
			}
			copy(b[end-len(tail):], tail)
		}
		i = end
	}
	return string(b) + s[len(b):], limit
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
// whole value (valueBound) and a {...} or [...] JSON value become the
// marker whole, a quoted value keeps its opening and closing quote tokens,
// and a plain value becomes REDACTED. end == v means there is no value.
func redactValue(s string, v, bound int, whole bool, plainStops string) (end int, repl string, plain bool) {
	if whole {
		return bound, redactedMarker, false
	}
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
// definition of a secret field's value, shared with the URL scanner. opaque
// is the URL text before the key that scrubURLs replaces before
// scrubAssignments runs, so its quotes pair with nothing (valueBound); the
// quotes before it, and those between it and the key, still pair.
//
// Nothing is redacted when the value is empty or past its enclosing string
// (valueBound), when a spaced empty value is followed by another secret key
// or flag ("password= api_token=x"; unspaced, "password=api_token==", the
// text is the value), or for an errorLabel, after whose colon scanning
// resumes so an assignment inside the text is still found.
func assignmentValue(s string, loc []int, opaque textSpan) (v, end int, repl string, resume int, ok bool) {
	keyQuote, sep := s[loc[2]:loc[3]], s[loc[8]:loc[9]]
	v = loc[1]
	// An opening quote with no closing quote after the key opens the
	// string that encloses the assignment rather than quoting the key.
	at := loc[0]
	if keyQuote != "" && s[loc[6]:loc[7]] == "" {
		at = loc[4]
	}
	bound, whole := valueBound(s, at, v, opaque)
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
	end, repl, _ = redactValue(s, v, bound, whole, assignPlainStops)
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
		v, end, repl, resume, ok := assignmentValue(s, loc, textSpan{})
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

// flagValue decides the value at v after the secret flag name at at:
// whether scrubFlags redacts it, its end and its replacement. A following
// flag, a <placeholder>, [option] or (note), and the words in flagNonValues
// are not values. opaque is URL text that scrubURLs replaces first
// (assignmentValue).
func flagValue(s string, at, v int, opaque textSpan) (end int, repl string, ok bool) {
	bound, whole := valueBound(s, at, v, opaque)
	if v >= bound || strings.IndexByte("-<(", s[v]) >= 0 || s[v] == '[' && !looksLikeJSONArray(s, v, bound) {
		return v, "", false
	}
	end, repl, plain := redactValue(s, v, bound, whole, flagPlainStops)
	if end == v || plain && flagNonValues[strings.TrimRight(s[v:end], ".,;:)]")] {
		return v, "", false
	}
	return end, repl, true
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
		end, repl, ok := flagValue(s, at, v, textSpan{})
		if !ok {
			continue
		}
		b.WriteString(s[prev:v])
		b.WriteString(repl)
		prev, from = end, end
	}
	b.WriteString(s[prev:])
	return b.String()
}

// closesEnclosing reports whether the quote tok after the text at at closes
// the double-quoted string enclosing at. scrubGSM replaces a quoted
// reference with its quotes, so for such a quote it keeps the quote and
// redacts only the reference body after it: the rest of the line pairs as
// before.
func closesEnclosing(s string, at int, tok quoteToken) bool {
	depth, open := enclosingString(s, strings.LastIndexByte(s[:at], '\n')+1, at, textSpan{})
	return open && tok.q == '"' && tok.depth <= depth
}

// scrubGSM replaces every gsm: reference, quoted (at any escape depth),
// parenthesized, angle-bracketed or bare, with gsm:REDACTED. A quote that
// closes the enclosing string (closesEnclosing) stays, with only a body
// glued to it redacted (gsm:"REDACTED" when it has its own closer).
func scrubGSM(s string) string {
	var b strings.Builder
	prev := 0
	for from := 0; from < len(s); {
		loc := scrubGSMPrefixRe.FindStringIndex(s[from:])
		if loc == nil {
			break
		}
		at := from + loc[0]
		end, repl := gsmRef(s, at, from+loc[1])
		b.WriteString(s[prev:at])
		b.WriteString(repl)
		prev, from = end, end
	}
	b.WriteString(s[prev:])
	return b.String()
}

// gsmRef returns the end of the gsm: reference whose prefix is s[at:me] and
// what scrubGSM replaces s[at:end] with. A body after a quote that closes
// the enclosing string runs to that quote's own closer, kept, or when it
// has none, as far as a plain value. The quotes that take the line's open
// strings from before the body to after it are kept after the REDACTED
// (keptQuotes), so the rest of the line pairs as before.
func gsmRef(s string, at, me int) (end int, repl string) {
	return gsmRefIn(s, at, me, textSpan{})
}

// gsmRefIn is gsmRef with the skip of its value (valueBound).
func gsmRefIn(s string, at, me int, skip textSpan) (end int, repl string) {
	w := me
	for w < len(s) && (s[w] == ' ' || s[w] == '\t') {
		w++
	}
	end, repl = me, "gsm:"+redacted
	if tok, quoted := quoteTokenAt(s, w, len(s)); quoted && closesEnclosing(s, at, tok) {
		lineEnd := tok.end + strings.IndexByte(s[tok.end:]+"\n", '\n')
		stop := plainEnd(s, tok.end, lineEnd, gsmPlainStops)
		if closeTok, _, closed := closeQuote(s, tok.end, lineEnd, tok); closed && stop > tok.end {
			stop = closeTok.start
		}
		if field := nextSecretField(s, tok.end, stop, skip); field < stop {
			stop = cutBeforeField(s, tok.end, field)
		}
		if stop > tok.end {
			end, repl = stop, "gsm:"+s[me:tok.end]+redacted+keptQuotes(s, at, tok.end, stop)
		}
	} else if bound, _ := valueBound(s, at, w, skip); w < bound {
		_, quoted := quoteTokenAt(s, w, bound)
		switch {
		case quoted:
			end, _, _ = redactValue(s, w, bound, false, gsmPlainStops)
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
	return end, repl
}

// keptQuotes returns the double quotes that take the strings open on the
// line of at after s[:from] to those open after s[:to], so a replacement of
// s[from:to] that ends with them leaves the rest of the line paired as
// before: one at the depth of the outermost string the text closes, then one
// for each string it opens and leaves open, outermost first. Each stands for
// a quote of the text at its depth, so they are never longer than the text.
func keptQuotes(s string, at, from, to int) string {
	before := quoteStack(s, strings.LastIndexByte(s[:at], '\n')+1, from, nil)
	open, low := append([]int(nil), before...), len(before)
	for i := from; ; {
		tok, ok := nextQuote(s, i, to, '"')
		if !ok {
			break
		}
		open = quoteStack(s, tok.start, tok.end, open)
		low, i = min(low, len(open)), tok.end
	}
	depths := open[low:]
	if low < len(before) {
		depths = append([]int{before[low]}, depths...)
	}
	kept := ""
	for _, d := range depths {
		kept += strings.Repeat(`\`, 1<<d-1) + `"`
	}
	return kept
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
		opStart, opEnd, ok := fsOperand(s, at, v)
		if !ok {
			continue
		}
		b.WriteString(s[prev:opStart])
		b.WriteString(redactedMarker)
		prev, from = opEnd, opEnd
	}
	b.WriteString(s[prev:])
	return b.String()
}

// fsOperand returns the operand at v of the operation at at that scrubFSOps
// redacts, and whether it does. The ':' after a quoted operand may lie past
// the value's bound, which ends at that operand's closing quote when the
// quote at v closes the enclosing string (valueBound).
func fsOperand(s string, at, v int) (opStart, opEnd int, ok bool) {
	return fsOperandIn(s, at, v, textSpan{})
}

// fsOperandIn is fsOperand with the skip of its value (valueBound).
func fsOperandIn(s string, at, v int, skip textSpan) (opStart, opEnd int, ok bool) {
	bound, _ := valueBound(s, at, v, skip)
	if v >= bound {
		return 0, 0, false
	}
	opStart, opEnd = v, -1
	if tok, ok := quoteTokenAt(s, v, bound); ok && tok.q == '"' {
		closeTok, _, closed := closeQuote(s, tok.end, bound, tok)
		if !closed || closeTok.end >= len(s) || s[closeTok.end] != ':' ||
			closeTok.end+1 < len(s) && s[closeTok.end+1] == '/' {
			return 0, 0, false
		}
		opStart, opEnd = tok.end, closeTok.start
	} else {
		opEnd = fsOperandEnd(s, v, bound)
	}
	return opStart, opEnd, opEnd > opStart && !isSafePath(s[opStart:opEnd])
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
