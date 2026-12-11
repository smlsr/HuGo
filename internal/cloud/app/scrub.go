package app

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"sync"
)

const (
	redacted       = "REDACTED"
	redactedMarker = "[" + redacted + "]"
	// scrubSecretKey matches a secret-named key in snake, kebab or CLI flag
	// form, including the secret manifest's *_SIGNING_KEY, KMS_KEY_*,
	// *_ADMIN_KEY, *_VK and HUGO_COMPANION_LINK.
	scrubSecretKey = `[a-z0-9_-]*(?:password|passwd|pwd|secret|token|apikey|api[_-]key|access[_-]key|private|credential|dsn|database[_-]url|redis[_-]url|cacert[_-]pem|cacert[_-]b64|companion[_-]link|computer[_-]id|[_-]key|[_-]vk)[a-z0-9_-]*`
)

var (
	scrubSchemeRe = regexp.MustCompile(`[A-Za-z0-9_+.-]*://`)
	validSchemeRe = regexp.MustCompile(`^[A-Za-z][A-Za-z0-9+.-]*://$`)
	scrubGSMRe    = regexp.MustCompile(`(?i)\bgsm:(?:[ \t]*(?:\\"(?:[^"\\\n]|\\[^"])*(?:\\")?|"(?:[^"\\\n]|\\.)*"?|'(?:[^'\\\n]|\\.)*'?|\([^)\n]*\)?|<[^>\n]*>?|(?:[^\s"'<>()\\]|\\[^"])+))?`)
	scrubBearerRe = regexp.MustCompile(`(?i)\b(bearer|basic)\s+[A-Za-z0-9._~+/=:,-]+`)
	scrubAssignRe = regexp.MustCompile(`(?i)(\\"|["']|)\b(` + scrubSecretKey + `)(\\"|["']|)(\s*[:=]\s*)("(?:[^"\\\n]|\\.)*"?|'(?:[^'\\\n]|\\.)*'?|\\"(?:[^"\\\n]|\\[^"])*(?:\\")?|(?:[^\s,;&"}\\]|\\[^"])+)`)
	scrubFlagRe   = regexp.MustCompile(`(?i)(--` + scrubSecretKey + `)([ \t]+)(\\"(?:[^"\\\n]|\\[^"])*(?:\\")?|"(?:[^"\\\n]|\\.)*"?|'(?:[^'\\\n]|\\.)*'?|(?:[^\s"'\\]|\\[^"])+)`)
	// pemContinuationRe matches the lines a multi-line private key block can
	// hold after its BEGIN line: RFC 1421 armor headers, a blank separator,
	// Base64 body lines and the END line.
	pemContinuationRe = regexp.MustCompile(`^(?:[ \t]*|(?:Proc-Type|DEK-Info|Content-Domain|Key-Info|MIC-Info|Originator-[A-Za-z-]+|Recipient-ID-[A-Za-z]+|Issuer-Certificate|CRL): .*|[ \t]*[A-Za-z0-9+/=]+[ \t]*)\r?\n?$`)
	pemBeginRe        = regexp.MustCompile(`-----BEGIN [A-Z0-9 ]*PRIVATE KEY-----`)
	pemEndRe          = regexp.MustCompile(`-----END [A-Z0-9 ]*PRIVATE KEY-----`)
	jwtLikeRe         = regexp.MustCompile(`(?:^|[^A-Za-z0-9])eyJ[A-Za-z0-9_-]{8,}|[A-Za-z0-9_-]{8,}\.[A-Za-z0-9_-]{8,}\.[A-Za-z0-9_-]{8,}`)
	scrubFSOpRe       = regexp.MustCompile(`\b(open|stat|lstat) (\\"(?:[^"\\\n]|\\[^"])*\\"|"(?:[^"\\\n]|\\.)*"|(?:[^\s:"\\]|\\[^"])+):(?:[^/]|$)`)
	tokenPrefixRe     = regexp.MustCompile(`(?i)^(?:sk|pk|rk)_(?:live|test)_|^(?:hgs|ghp|gho|ghu|ghs|ghr|xox[abpors])[_-]`)
	safePathRe        = regexp.MustCompile(`^[A-Za-z0-9._/~-]*[./][A-Za-z0-9._/~-]*$`)
	safeHostRe        = regexp.MustCompile(`^(\[[0-9A-Fa-f:.]+\]|[A-Za-z0-9._-]+)(:[0-9]+)?$`)
	safeUserRe        = regexp.MustCompile(`^[A-Za-z0-9._-]{1,64}$`)
	safeURLPathRe     = regexp.MustCompile(`^/[A-Za-z0-9._~/-]*$`)
)

// ScrubError renders err for stderr without credentials (G-024). The whole
// error tree is walked, including errors.Join branches. Every url.Error,
// fs.PathError, net.AddrError, net.ParseError and net.DNSError is rebuilt
// with its carried value made safe (a URL reduced to scheme://host or a fixed
// marker, a path shown only when plain and containing '/' or '.', an address
// shown only per SafeAddrLabel) and its inner error scrubbed recursively. The
// rebuilt text replaces the node's own message, and the safe value replaces
// the raw one wherever an outer wrapper repeats it; both become protected
// segments that later replacements and ScrubText never touch. ScrubText then
// runs over the unprotected text only.
func ScrubError(err error) string {
	if err == nil {
		return ""
	}
	segs := scrubSegments{{text: err.Error()}}
	var repeated [][2]string
	walkErrorTree(err, func(e error) bool {
		if safe, raw, safeRaw, ok := rebuildTypedError(e); ok {
			segs = segs.protect(e.Error(), safe)
			if len(raw) >= minRepeatedValueLen && raw != safeRaw {
				repeated = append(repeated, [2]string{raw, safeRaw})
			}
		}
		return true
	})
	for _, r := range repeated {
		segs = segs.protect(strconv.Quote(r[0]), strconv.Quote(r[1]))
		segs = segs.protect(r[0], r[1])
	}
	var b strings.Builder
	for _, seg := range segs {
		if seg.protected {
			b.WriteString(seg.text)
		} else {
			b.WriteString(ScrubText(seg.text))
		}
	}
	return b.String()
}

// minRepeatedValueLen keeps one- and two-character carried values (which
// cannot hold a credential) from rewriting unrelated words in wrapper text.
const minRepeatedValueLen = 3

type scrubSegment struct {
	text      string
	protected bool
}

type scrubSegments []scrubSegment

// protect replaces every word-bounded occurrence of raw inside unprotected
// segments with a protected segment holding safe.
func (segs scrubSegments) protect(raw, safe string) scrubSegments {
	if raw == "" {
		return segs
	}
	out := make(scrubSegments, 0, len(segs))
	for _, seg := range segs {
		if seg.protected {
			out = append(out, seg)
			continue
		}
		text := seg.text
		for {
			i := indexWordBounded(text, raw)
			if i < 0 {
				break
			}
			if i > 0 {
				out = append(out, scrubSegment{text: text[:i]})
			}
			out = append(out, scrubSegment{text: safe, protected: true})
			text = text[i+len(raw):]
		}
		if text != "" {
			out = append(out, scrubSegment{text: text})
		}
	}
	return out
}

// indexWordBounded finds sub in s where a word character at either end of
// sub is not glued to another word character in s.
func indexWordBounded(s, sub string) int {
	for from := 0; from <= len(s)-len(sub); {
		i := strings.Index(s[from:], sub)
		if i < 0 {
			return -1
		}
		i += from
		end := i + len(sub)
		startOK := i == 0 || !isWordByte(sub[0]) || !isWordByte(s[i-1])
		endOK := end == len(s) || !isWordByte(sub[len(sub)-1]) || !isWordByte(s[end])
		if startOK && endOK {
			return i
		}
		from = i + 1
	}
	return -1
}

func isWordByte(c byte) bool {
	return c == '_' || c >= '0' && c <= '9' || c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z'
}

// rebuildTypedError returns the safe rendering of a typed error that carries
// a raw value, the raw value itself and its safe form.
func rebuildTypedError(e error) (safe, raw, safeRaw string, ok bool) {
	switch v := e.(type) {
	case *url.Error:
		return scrubURLError(v), v.URL, scrubSingleURL(v.URL), true
	case *fs.PathError:
		c := *v
		if !isSafePath(v.Path) {
			c.Path = redactedMarker
		}
		if v.Err != nil {
			c.Err = errors.New(ScrubError(v.Err))
		}
		return c.Error(), v.Path, c.Path, true
	case *net.AddrError:
		c := *v
		c.Addr = SafeAddrLabel(v.Addr)
		return c.Error(), v.Addr, c.Addr, true
	case *net.ParseError:
		c := *v
		c.Text = SafeAddrLabel(v.Text)
		return c.Error(), v.Text, c.Text, true
	case *net.DNSError:
		c := *v
		c.Name = SafeAddrLabel(v.Name)
		if c.Server != "" {
			c.Server = SafeAddrLabel(v.Server)
		}
		return c.Error(), v.Name, c.Name, true
	}
	return "", "", "", false
}

// walkErrorTree visits err and, while visit returns true, every error it
// wraps through Unwrap() error or Unwrap() []error.
func walkErrorTree(err error, visit func(error) bool) {
	if err == nil || !visit(err) {
		return
	}
	switch u := err.(type) {
	case interface{ Unwrap() []error }:
		for _, child := range u.Unwrap() {
			walkErrorTree(child, visit)
		}
	case interface{ Unwrap() error }:
		walkErrorTree(u.Unwrap(), visit)
	}
}

// ScrubText redacts, in free text: URL userinfo (see scrubURLs and
// splitURLAuthority; an authority whose '@' follows a '/', '?' or '#' is
// redacted whole); URL hosts that are not plain host[:port] lists; URL paths
// that are not plain [A-Za-z0-9._~/-]; query strings and fragments; schemes
// starting mid-word; gsm: references, quoted or
// bracketed or not; PEM private key blocks; bearer and basic credentials;
// secret-named key=value assignments and "--secret-flag value" arguments; and
// "open|stat|lstat <value>:" operands that are not plain paths. A JSON
// object or array is scrubbed structurally instead (scrubJSONDocument).
func ScrubText(s string) string {
	if out, ok := scrubJSONDocument(s); ok {
		return out
	}
	s = scrubPEMBlocks(s)
	s = scrubURLs(s)
	s = scrubGSMRe.ReplaceAllString(s, "gsm:"+redacted)
	s = scrubBearerRe.ReplaceAllString(s, "$1 "+redacted)
	s = scrubAssignments(s)
	s = scrubFlagRe.ReplaceAllStringFunc(s, scrubFlagValue)
	s = scrubFSOpRe.ReplaceAllStringFunc(s, scrubFSOperand)
	return s
}

// SafeAddrLabel returns addr only when it is a listen address whose host is
// empty, an IP literal or "localhost" and whose port is numeric; anything
// else (a hostname, or a credential typed where an address belongs) becomes
// a fixed marker.
func SafeAddrLabel(addr string) string {
	host, port, err := net.SplitHostPort(addr)
	if err != nil || port == "" || strings.Trim(port, "0123456789") != "" {
		return redactedMarker
	}
	if host == "" || host == "localhost" || net.ParseIP(host) != nil {
		return addr
	}
	return redactedMarker
}

// scrubURLError rebuilds a url.Error. Parse failures quote pieces of the raw
// URL in their reason, so that reason is replaced outright.
func scrubURLError(e *url.Error) string {
	reason := "invalid URL"
	if e.Op != "parse" && e.Err != nil {
		reason = ScrubError(e.Err)
	}
	return fmt.Sprintf("%s %q: %s", e.Op, scrubSingleURL(e.URL), reason)
}

// scrubSingleURL reduces a value known to be one URL to scheme://host when
// the host is a plain host[:port] list. A value without a leading scheme
// becomes a fixed marker, and one containing whitespace or line breaks, or
// whose authority cannot be told apart from a password, keeps only its scheme.
func scrubSingleURL(raw string) string {
	loc := scrubSchemeRe.FindStringIndex(raw)
	if loc == nil || loc[0] != 0 || !validSchemeRe.MatchString(raw[:loc[1]]) {
		return redactedMarker
	}
	if strings.ContainsAny(raw, scrubSpace) {
		return raw[:loc[1]] + redactedMarker
	}
	host, _, ok := splitURLAuthority(raw[loc[1]:])
	if !ok || host == "" {
		return raw[:loc[1]] + redactedMarker
	}
	return raw[:loc[1]] + host
}

// splitURLAuthority splits the text after "scheme://" into the host, the
// rest starting at the first '/', '?' or '#', and whether the split is
// trustworthy. An '@' before that delimiter ends the userinfo and only the
// text after it can be the host. An '@' after it means either the text before
// it is an unescaped password containing '/', '?' or '#', or the text after it
// sits in the path, query or fragment; neither side is trusted as the host.
func splitURLAuthority(rest string) (host, tail string, ok bool) {
	firstDelim := strings.IndexAny(rest, "/?#")
	if firstDelim < 0 {
		firstDelim = len(rest)
	}
	lastAt := strings.LastIndexByte(rest, '@')
	switch {
	case lastAt < 0:
		host = rest[:firstDelim]
	case lastAt < firstDelim:
		host = rest[lastAt+1 : firstDelim]
	default:
		return "", "", false
	}
	if host != "" && !validHostList(host) {
		return "", "", false
	}
	return host, rest[firstDelim:], true
}

// isSafePath reports whether p is a plain path that may be shown: only
// [A-Za-z0-9._/~-] with a '/' or '.', and no JWT-shaped or high-entropy
// segment (a token typed where a path belongs).
func isSafePath(p string) bool {
	if !safePathRe.MatchString(p) || jwtLikeRe.MatchString(p) {
		return false
	}
	for _, seg := range strings.FieldsFunc(p, func(r rune) bool { return r == '/' || r == '.' }) {
		if looksLikeToken(seg) {
			return false
		}
	}
	return true
}

// looksLikeToken flags the shapes of generated keys and tokens: a known
// token prefix (sk_live_, hgs_, ghp_, ...), or 16+ characters mixing letters
// and digits in either case, hex included.
func looksLikeToken(seg string) bool {
	if len(seg) >= 8 && tokenPrefixRe.MatchString(seg) {
		return true
	}
	if len(seg) < 16 {
		return false
	}
	var letter, digit bool
	for i := 0; i < len(seg); i++ {
		switch c := seg[i]; {
		case c >= 'A' && c <= 'Z', c >= 'a' && c <= 'z':
			letter = true
		case c >= '0' && c <= '9':
			digit = true
		}
	}
	return letter && digit
}

// scrubAssignments redacts the value of every secret-named key=value, and
// of every key: value whose key or value is quoted (JSON) or whose key starts
// a line (YAML), keeping the value's quoting (plain, single, double or
// JSON-escaped \") so structured lines stay well formed. A bare "key: text"
// mid-line is a Go error label, not an assignment; scanning resumes after its
// colon so an assignment inside the text is still found.
func scrubAssignments(s string) string {
	var b strings.Builder
	prev := 0
	for prev < len(s) {
		loc := scrubAssignRe.FindStringSubmatchIndex(s[prev:])
		if loc == nil {
			break
		}
		for i := range loc {
			if loc[i] >= 0 {
				loc[i] += prev
			}
		}
		keyQuote, sep, val := s[loc[2]:loc[3]], s[loc[8]:loc[9]], s[loc[10]:loc[11]]
		lineStart := loc[0] == 0 || strings.LastIndexByte(s[:loc[0]], '\n') == len(strings.TrimRight(s[:loc[0]], " \t"))-1
		if strings.Contains(sep, ":") && keyQuote == "" && !strings.ContainsAny(val[:1], `"'\`) && !lineStart {
			b.WriteString(s[prev:loc[9]])
			prev = loc[9]
			continue
		}
		b.WriteString(s[prev:loc[10]])
		b.WriteString(redactedValue(val))
		prev = loc[11]
	}
	b.WriteString(s[prev:])
	return b.String()
}

// scrubPEMBlocks replaces each private key block with a fixed marker. A block
// runs from BEGIN to its END line. Without an END, a block that began inside
// a double-quoted string stops before the string's closing quote (or a '}'
// when the string is never closed), so a JSON record stays well formed;
// otherwise it runs to the end of the text, keeping a final line break.
func scrubPEMBlocks(s string) string {
	var b strings.Builder
	pos := 0
	for {
		loc := pemBeginRe.FindStringIndex(s[pos:])
		if loc == nil {
			b.WriteString(s[pos:])
			return b.String()
		}
		begin := pos + loc[0]
		b.WriteString(s[pos:begin])
		b.WriteString(redactedMarker)
		if end := pemEndRe.FindStringIndex(s[begin:]); end != nil {
			pos = begin + end[1]
			continue
		}
		if insideQuotedString(s[:begin]) {
			stop := indexUnescapedQuote(s[begin:])
			if stop < 0 {
				stop = strings.IndexByte(s[begin:], '}')
			}
			if stop >= 0 {
				pos = begin + stop
				continue
			}
		}
		if strings.HasSuffix(s, "\n") {
			b.WriteByte('\n')
		}
		return b.String()
	}
}

// insideQuotedString reports whether prefix leaves a double-quoted string
// open: it holds an odd number of quotes not escaped by an odd run of
// backslashes.
func insideQuotedString(prefix string) bool {
	open := false
	for i := 0; i < len(prefix); i++ {
		switch prefix[i] {
		case '\\':
			i++
		case '"':
			open = !open
		}
	}
	return open
}

// indexUnescapedQuote returns the index of the first '"' in s not escaped by
// an odd run of backslashes, or -1.
func indexUnescapedQuote(s string) int {
	for i := 0; i < len(s); i++ {
		switch s[i] {
		case '\\':
			i++
		case '"':
			return i
		}
	}
	return -1
}

// pemOpensBlock reports whether line leaves a private key block open past its
// end: its last BEGIN has no later END and is not inside a quoted string
// (where scrubPEMBlocks already stopped the block at the string's end).
func pemOpensBlock(line string) bool {
	begins := pemBeginRe.FindAllStringIndex(line, -1)
	if begins == nil {
		return false
	}
	last := begins[len(begins)-1][0]
	if ends := pemEndRe.FindAllStringIndex(line, -1); ends != nil && ends[len(ends)-1][0] > last {
		return false
	}
	return !insideQuotedString(line[:last])
}

// flagNonValues are the words usage and hint text puts after a flag name
// (pflag type placeholders and prose connectors); they are not values.
var flagNonValues = map[string]bool{
	"string": true, "strings": true, "stringArray": true, "int": true, "bool": true, "duration": true,
	"or": true, "and": true, "is": true, "to": true, "flag": true, "value": true, "not": true, "with": true,
}

// scrubFlagValue redacts the value after a secret-named "--flag value",
// leaving a following flag, a <placeholder> or [option], and the words in
// flagNonValues alone.
func scrubFlagValue(m string) string {
	sub := scrubFlagRe.FindStringSubmatch(m)
	val := sub[3]
	if strings.ContainsAny(val[:1], "-<[(") || flagNonValues[strings.TrimRight(val, ".,;:)]")] {
		return m
	}
	return sub[1] + sub[2] + redactedValue(val)
}

func redactedValue(val string) string {
	for _, q := range []string{`\"`, `"`, `'`} {
		if strings.HasPrefix(val, q) {
			if quotedValueClosed(val, q) {
				return q + redacted + q
			}
			return q + redacted
		}
	}
	return redacted
}

// quotedValueClosed reports whether val, opened by q, ends with an unescaped
// closing q.
func quotedValueClosed(val, q string) bool {
	for i := len(q); i < len(val); i++ {
		if val[i] == '\\' && i+1 < len(val) {
			if q == `\"` && val[i+1] == '"' {
				return i+2 == len(val)
			}
			i++
			continue
		}
		if q != `\"` && val[i] == q[0] {
			return i+1 == len(val)
		}
	}
	return false
}

func scrubFSOperand(m string) string {
	sub := scrubFSOpRe.FindStringSubmatch(m)
	operand, quote := sub[2], ""
	for _, q := range []string{`\"`, `"`} {
		if strings.HasPrefix(operand, q) {
			quote = q
			operand = strings.TrimSuffix(strings.TrimPrefix(operand, q), q)
			break
		}
	}
	if isSafePath(operand) {
		return m
	}
	tail := m[len(sub[1])+1+len(sub[2]):]
	if quote != "" {
		return sub[1] + " " + quote + redactedMarker + quote + tail
	}
	return sub[1] + " " + redactedMarker + tail
}

const (
	scrubSpace      = " \t\r\n\v\f"
	scrubURLOpeners = "\"'([<{,;="
	// scrubURLHardStops are never legal unescaped in a URL and delimit it in
	// JSON, markup and shell text, so they end a URL token.
	scrubURLHardStops = scrubSpace + "\"<>`"
	// scrubURLTokenBounds start the token a mid-word "://" redacts, so
	// everything after whitespace or a quote, '=' and ',' included, is hidden.
	scrubURLTokenBounds = scrubSpace + "\"'`<>"
)

// scrubURLs scrubs every URL in free text. A URL token runs from "scheme://"
// to whitespace, '"', '<', '>', '`', a JSON escape ('\\' before '"', '\\',
// 'n', 'r' or 't', kept outside the token so an escaped \" stays intact), or a
// closing "'" when the URL was opened by one. A stop that falls inside the
// authority before a later '@' is taken as part of an unescaped password, so
// the token runs on past that '@'. ',', ';', ')', ']' and '}' do not stop it:
// they are legal in userinfo, host lists, paths and queries, so stopping
// there would show the rest of a password or query value. A "://" inside the
// token stays part of it. Trailing sentence punctuation and unmatched closing
// delimiters are peeled off and re-attached. A scheme that starts mid-token
// (not at the start of the text or after whitespace or an opening delimiter
// such as a quote, bracket, ',', ';' or '='), or a "://" not preceded by a
// valid scheme name (letters first, then letters, digits, '+', '.', '-'), may
// itself be part of a credential, so the whole token, back to the preceding
// whitespace or quote, becomes a fixed marker.
func scrubURLs(s string) string {
	var b strings.Builder
	prev := 0
	for prev < len(s) {
		loc := scrubSchemeRe.FindStringIndex(s[prev:])
		if loc == nil {
			break
		}
		start, schemeEnd := prev+loc[0], prev+loc[1]
		var opener byte
		if start > 0 {
			opener = s[start-1]
		}
		end := urlTokenEnd(s, schemeEnd, opener)
		inner, trail := peelURLSuffix(s[schemeEnd:end])
		atBoundary := start == 0 || strings.IndexByte(scrubSpace+scrubURLOpeners, opener) >= 0
		if atBoundary && validSchemeRe.MatchString(s[start:schemeEnd]) {
			b.WriteString(s[prev:schemeEnd])
			b.WriteString(scrubURLRest(inner))
		} else {
			tokenStart := strings.LastIndexAny(s[prev:start], scrubURLTokenBounds) + 1
			b.WriteString(s[prev : prev+tokenStart])
			b.WriteString(redactedMarker)
		}
		b.WriteString(trail)
		prev = end
	}
	b.WriteString(s[prev:])
	return b.String()
}

// urlTokenEnd returns where the URL whose scheme ends at schemeEnd stops.
func urlTokenEnd(s string, schemeEnd int, opener byte) int {
	word := s[schemeEnd:]
	if ws := strings.IndexAny(word, scrubSpace); ws >= 0 {
		word = word[:ws]
	}
	hard := indexURLStop(word, opener)
	if closesQuotedOpener(word[hard:], opener) {
		return schemeEnd + hard
	}
	if hard < len(word) && !strings.ContainsAny(word[:hard], "@/?#") {
		if at := strings.LastIndexByte(word, '@'); at > hard {
			hard = at + 1 + indexURLStop(word[at+1:], opener)
		}
	}
	return schemeEnd + hard
}

// closesQuotedOpener reports whether rest starts with the quote that closes
// a URL opened right after a quote ('"', '\” or a JSON-escaped \"); the
// token never runs past it, even to reach a later '@'.
func closesQuotedOpener(rest string, opener byte) bool {
	switch {
	case rest == "":
		return false
	case opener == '"' && (rest[0] == '"' || strings.HasPrefix(rest, `\"`)):
		return true
	default:
		return opener == '\'' && rest[0] == '\''
	}
}

// indexURLStop returns the index of the first URL stop in word, or len(word).
func indexURLStop(word string, opener byte) int {
	for i := 0; i < len(word); i++ {
		switch c := word[i]; {
		case strings.IndexByte(scrubURLHardStops, c) >= 0:
			return i
		case c == '\'' && opener == '\'':
			return i
		case c == '\\' && i+1 < len(word) && strings.IndexByte(`"\nrt`, word[i+1]) >= 0:
			return i
		}
	}
	return len(word)
}

// peelURLSuffix splits trailing sentence punctuation and closing delimiters
// that have no opener inside the token (an odd quote counts as unmatched).
func peelURLSuffix(token string) (inner, trail string) {
	end := len(token)
	for end > 0 {
		body := token[:end]
		c := body[end-1]
		peel := false
		switch c {
		case '.', ',', ';', ':', '!', '?':
			peel = true
		case ')':
			peel = strings.Count(body, ")") > strings.Count(body, "(")
		case ']':
			peel = strings.Count(body, "]") > strings.Count(body, "[")
		case '}':
			peel = strings.Count(body, "}") > strings.Count(body, "{")
		case '>':
			peel = strings.Count(body, ">") > strings.Count(body, "<")
		case '"', '\'':
			peel = strings.Count(body, string(c))%2 == 1
		}
		if !peel {
			break
		}
		end--
	}
	return token[:end], token[end:]
}

// scrubURLRest scrubs the text after "scheme://" of one URL: userinfo
// (before the authority's last '@') becomes "user:REDACTED@" or "REDACTED@",
// a host[:port] list is kept only when plain, a path is kept only when plain
// (else "/REDACTED" and nothing after it), and any query or fragment is
// reduced to "?REDACTED" / "#REDACTED". An authority that cannot be told apart
// from a password (see splitURLAuthority) becomes a fixed marker.
func scrubURLRest(rest string) string {
	host, tail, ok := splitURLAuthority(rest)
	if !ok {
		return redactedMarker
	}
	var b strings.Builder
	firstDelim := len(rest) - len(tail)
	if at := strings.LastIndexByte(rest[:firstDelim], '@'); at >= 0 {
		name, _, hasPassword := strings.Cut(rest[:at], ":")
		if hasPassword && (name == "" || safeUserRe.MatchString(name)) {
			b.WriteString(name + ":" + redacted + "@")
		} else {
			b.WriteString(redacted + "@")
		}
	}
	b.WriteString(host)

	if strings.HasPrefix(tail, "/") {
		pathEnd := strings.IndexAny(tail, "?#")
		if pathEnd < 0 {
			pathEnd = len(tail)
		}
		if !safeURLPathRe.MatchString(tail[:pathEnd]) {
			b.WriteString("/" + redacted)
			return b.String()
		}
		b.WriteString(tail[:pathEnd])
		tail = tail[pathEnd:]
	}
	if tail != "" {
		b.WriteByte(tail[0])
		b.WriteString(redacted)
	}
	return b.String()
}

func validHostList(host string) bool {
	for _, h := range strings.Split(host, ",") {
		if !safeHostRe.MatchString(h) {
			return false
		}
	}
	return true
}

// ScrubWriter wraps w so every complete line written passes ScrubText before
// reaching w. Flush writes any trailing partial line.
type ScrubWriter struct {
	mu    sync.Mutex
	w     io.Writer
	buf   []byte
	inPEM bool
}

// NewScrubWriter returns a ScrubWriter that writes scrubbed lines to w.
func NewScrubWriter(w io.Writer) *ScrubWriter {
	return &ScrubWriter{w: w}
}

func (s *ScrubWriter) Write(p []byte) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.buf = append(s.buf, p...)
	for {
		nl := bytes.IndexByte(s.buf, '\n')
		if nl < 0 {
			return len(p), nil
		}
		line := string(s.buf[:nl+1])
		s.buf = s.buf[nl+1:]
		if _, err := io.WriteString(s.w, s.scrubLine(line)); err != nil {
			return len(p), err
		}
	}
}

// scrubLine scrubs one line. After a line that leaves a private key block
// open, lines shaped like the block's armor headers, separator or Base64
// body are dropped up to and including its END line; any other line (a new
// JSON record or log message) ends the block and is scrubbed as usual.
func (s *ScrubWriter) scrubLine(line string) string {
	if s.inPEM {
		if loc := pemEndRe.FindStringIndex(line); loc != nil {
			s.inPEM = false
			line = line[loc[1]:]
			if strings.TrimSpace(line) == "" {
				return ""
			}
		} else if pemContinuationRe.MatchString(line) {
			return ""
		} else {
			s.inPEM = false
		}
	}
	s.inPEM = pemOpensBlock(line)
	return ScrubText(line)
}

// Flush writes the scrubbed remainder of an unterminated line.
func (s *ScrubWriter) Flush() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	defer func() { s.inPEM = false }()
	if len(s.buf) == 0 {
		return nil
	}
	line := string(s.buf)
	s.buf = nil
	_, err := io.WriteString(s.w, s.scrubLine(line))
	return err
}
