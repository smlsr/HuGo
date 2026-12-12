package app

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"math/bits"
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
	scrubBearerRe = regexp.MustCompile(`(?i)\b(bearer|basic)\s+[A-Za-z0-9._~+/=:,-]+`)
	// pemContinuationRe matches the lines a multi-line private key block can
	// hold after its BEGIN line: RFC 1421 armor headers, a blank separator,
	// Base64 body lines and the END line.
	pemContinuationRe = regexp.MustCompile(`^(?:[ \t]*|(?:Proc-Type|DEK-Info|Content-Domain|Key-Info|MIC-Info|Originator-[A-Za-z-]+|Recipient-ID-[A-Za-z]+|Issuer-Certificate|CRL): .*|[ \t]*[A-Za-z0-9+/=]+[ \t]*)\r?\n?$`)
	// pemQuotedTailRe matches the last Base64 line of a key streamed inside a
	// quoted string: the body, then the string's closing quote token.
	pemQuotedTailRe = regexp.MustCompile(`(?s)^([ \t]*)[A-Za-z0-9+/=]+(\\*".*)$`)
	pemBeginRe      = regexp.MustCompile(`-----BEGIN [A-Z0-9 ]*PRIVATE KEY-----`)
	pemEndRe        = regexp.MustCompile(`-----END [A-Z0-9 ]*PRIVATE KEY-----`)
	jwtLikeRe       = regexp.MustCompile(`(?:^|[^A-Za-z0-9])eyJ[A-Za-z0-9_-]{8,}|[A-Za-z0-9_-]{8,}\.[A-Za-z0-9_-]{8,}\.[A-Za-z0-9_-]{8,}`)
	tokenPrefixRe   = regexp.MustCompile(`(?i)^(?:sk|pk|rk)_(?:live|test)_|^(?:hgs|ghp|gho|ghu|ghs|ghr|xox[abpors])[_-]`)
	safePathRe      = regexp.MustCompile(`^[A-Za-z0-9._/~-]*[./][A-Za-z0-9._/~-]*$`)
	safeHostRe      = regexp.MustCompile(`^(\[[0-9A-Fa-f:.]+\]|[A-Za-z0-9._-]+)(:[0-9]+)?$`)
	safeUserRe      = regexp.MustCompile(`^[A-Za-z0-9._-]{1,64}$`)
	safeURLPathRe   = regexp.MustCompile(`^/[A-Za-z0-9._~/-]*$`)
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
// segments with a protected segment holding safe. An occurrence that would
// cut a URL (a host or base URL repeated inside a longer, credentialed URL)
// is left to ScrubText, which must see that URL whole.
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
			i := indexProtectable(text, raw)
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

// indexProtectable returns the first word-bounded occurrence of sub in s
// that does not cut a URL: it either misses every URL token or holds the
// whole token (trailing punctuation aside).
func indexProtectable(s, sub string) int {
	type span struct{ start, end int }
	var urls []span
	for _, m := range scrubSchemeRe.FindAllStringIndex(s, -1) {
		start := strings.LastIndexAny(s[:m[0]], scrubURLTokenBounds) + 1
		end := len(s)
		if i := strings.IndexAny(s[m[1]:], scrubURLTokenBounds); i >= 0 {
			end = m[1] + i
		}
		inner, _ := peelURLSuffix(s[start:end])
		urls = append(urls, span{start, start + len(inner)})
	}
	for from := 0; ; {
		i := indexWordBounded(s, sub, from)
		if i < 0 {
			return -1
		}
		end := i + len(sub)
		cuts := false
		for _, u := range urls {
			if i < u.end && end > u.start && (i > u.start || end < u.end) {
				cuts = true
				break
			}
		}
		if !cuts {
			return i
		}
		from = i + 1
	}
}

// indexWordBounded finds sub in s at or after from where a word character at
// either end of sub is not glued to another word character in s.
func indexWordBounded(s, sub string, from int) int {
	for from <= len(s)-len(sub) {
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
		c.Err = scrubCarriedErr(v.Err, nil)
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
		c.Err = scrubCarriedErr(v.Err, v.UnwrapErr)
		return c.Error(), v.Name, c.Name, true
	}
	return "", "", "", false
}

// scrubCarriedErr scrubs the message text a net error carries in its Err
// field, which ends up inside that error's protected rebuilt text. Where it
// repeats the wrapped error's message, that part is rendered by ScrubError
// and the rest by ScrubText.
func scrubCarriedErr(text string, inner error) string {
	if inner != nil {
		if raw := inner.Error(); raw != "" && strings.Contains(text, raw) {
			parts := strings.Split(text, raw)
			for i := range parts {
				parts[i] = ScrubText(parts[i])
			}
			return strings.Join(parts, ScrubError(inner))
		}
	}
	return ScrubText(text)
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
// "open|stat|lstat <value>:" operands that are not plain paths. Value extents
// come from the quote scanner in scrub_scan.go, never from regexes: a value
// inside a double-quoted string never runs past that string's closing quote.
// A JSON object or array, the whole text or any one line of it (NDJSON), is
// scrubbed structurally instead (scrubJSONDocument).
func ScrubText(s string) string {
	if out, ok := scrubJSONDocument(s); ok {
		return out
	}
	s = scrubPEMBlocks(s)
	if !strings.Contains(strings.TrimRight(s, "\n"), "\n") {
		return scrubFreeText(s)
	}
	var b strings.Builder
	pending := 0
	for pos := 0; pos < len(s); {
		end := len(s)
		if i := strings.IndexByte(s[pos:], '\n'); i >= 0 {
			end = pos + i + 1
		}
		if t := strings.TrimLeft(s[pos:end], " \t"); t != "" && (t[0] == '{' || t[0] == '[') {
			if out, ok := scrubJSONDocument(s[pos:end]); ok {
				b.WriteString(scrubFreeText(s[pending:pos]))
				b.WriteString(out)
				pending = end
			}
		}
		pos = end
	}
	b.WriteString(scrubFreeText(s[pending:]))
	return b.String()
}

func scrubFreeText(s string) string {
	if s == "" {
		return s
	}
	s = scrubURLs(s)
	s = scrubGSM(s)
	s = scrubBearerRe.ReplaceAllString(s, "$1 "+redacted)
	s = scrubAssignments(s)
	s = scrubFlags(s)
	return scrubFSOps(s)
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
// Userinfo that may hide a neighbouring field is not trusted either
// (userinfoHidesField).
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
		if userinfoHidesField(rest[:lastAt]) {
			return "", "", false
		}
		host = rest[lastAt+1 : firstDelim]
	default:
		return "", "", false
	}
	if host != "" && !validHostList(host) {
		return "", "", false
	}
	return host, rest[firstDelim:], true
}

// userinfoHidesField reports whether userinfo may be a finished URL followed
// by a neighbouring field whose value holds the '@' (example.com;password=a@b):
// it holds an IPv6 literal's '[' or ']', which userinfo never may, or a
// separator (',', ';', '&', ')', '}', a quote, '<', '>', '`' or '\\') that
// follows a whole host list or is followed by an '='.
func userinfoHidesField(userinfo string) bool {
	if strings.ContainsAny(userinfo, "[]") {
		return true
	}
	for k := 0; k < len(userinfo); k++ {
		if strings.IndexByte(",;&)}\"'<>`\\", userinfo[k]) < 0 {
			continue
		}
		if k > 0 && validHostList(userinfo[:k]) || strings.Contains(userinfo[k+1:], "=") {
			return true
		}
	}
	return false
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

// hasSecretStem reports whether name is itself secret-named (password,
// token, api_key, ...), as when a credential is typed as a URL user name.
func hasSecretStem(name string) bool {
	return scrubSecretKeyNameRe.MatchString(name)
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

// scrubPEMBlocks replaces each private key block with a fixed marker. A block
// runs from BEGIN to its END line. Without an END, a block that began inside
// a double-quoted string stops before that string's closing quote (at the
// string's escape depth; or a '}' when the string is never closed), so a JSON
// record stays well formed; otherwise it runs to the end of the text, keeping
// a final line break.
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
		if d, ok := enclosingString(s, 0, begin, textSpan{}); ok {
			stop := enclosingClose(s, begin, d, len(s))
			if stop == len(s) {
				if i := strings.IndexByte(s[begin:], '}'); i >= 0 {
					stop = begin + i
				}
			}
			if stop < len(s) {
				pos = stop
				continue
			}
		}
		if strings.HasSuffix(s, "\n") {
			b.WriteByte('\n')
		}
		return b.String()
	}
}

// pemOpensBlock reports whether line leaves a private key block open past its
// end: its last BEGIN has no later END and is either outside any quoted
// string or inside one that stays open across the line break (a multi-line
// key streamed inside quotes). A string that closes later on the same line
// already ended the block in scrubPEMBlocks.
func pemOpensBlock(line string) bool {
	begins := pemBeginRe.FindAllStringIndex(line, -1)
	if begins == nil {
		return false
	}
	last := begins[len(begins)-1]
	if ends := pemEndRe.FindAllStringIndex(line, -1); ends != nil && ends[len(ends)-1][0] > last[0] {
		return false
	}
	d, ok := enclosingString(line, 0, last[0], textSpan{})
	if !ok {
		return true
	}
	lineEnd := len(strings.TrimRight(line, "\r\n"))
	return enclosingClose(line, last[1], d, lineEnd) >= lineEnd
}

const (
	scrubSpace      = " \t\r\n\v\f"
	scrubURLOpeners = "\"'([<{,;=`"
	// scrubURLTokenBounds start the token a mid-word "://" redacts, so
	// everything after whitespace or a quote, '=' and ',' included, is hidden.
	scrubURLTokenBounds = scrubSpace + "\"'`<>"
)

// scrubURLs scrubs every URL in free text. Where each URL token ends, and
// whether it is too ambiguous to show any part of, is decided by
// urlTokenEnd. A URL inside a double-quoted string never runs past that
// string's closing quote, wherever in the string it starts
// (enclosingString). An ambiguous token becomes a fixed marker after
// "scheme://"; any other is scrubbed by scrubURLRest. A "://" inside the
// token stays part of it. Trailing sentence punctuation and unmatched closing
// delimiters are peeled off and re-attached. A scheme that starts mid-token
// (not at the start of the text or after whitespace or an opening delimiter
// such as a quote, '`', bracket, ',', ';' or '='), or a "://" not preceded by a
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
		limit, depth := len(s), 0
		lineStart := strings.LastIndexByte(s[:start], '\n') + 1
		if d, ok := enclosingString(s, lineStart, start, textSpan{}); ok {
			limit, depth = enclosingClose(s, schemeEnd, d, len(s)), d
		}
		end, ambiguous := urlTokenEnd(s, limit, start, schemeEnd, depth)
		inner, trail := peelURLSuffix(s[schemeEnd:end])
		atBoundary := start == 0 || strings.IndexByte(scrubSpace+scrubURLOpeners, opener) >= 0
		if atBoundary && validSchemeRe.MatchString(s[start:schemeEnd]) {
			b.WriteString(s[prev:schemeEnd])
			if ambiguous {
				b.WriteString(redactedMarker)
			} else {
				b.WriteString(scrubURLRest(inner))
			}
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

// urlTokenEnd returns where the URL that starts at start, with its scheme
// ending at schemeEnd, stops, and whether the token is ambiguous and must
// become a fixed marker whole. The URL ends by limit, the closing quote of
// any double-quoted string enclosing it, opened at escape depth depth.
//
// Two invariants hand every neighbouring secret field to the assignment and
// flag scrubbers whole, using their own definition of a field's value
// (assignmentValue), so they never disagree about where a value starts or
// ends:
//   - scanURLToken never ends a URL at a stop or separator before the URL's
//     '@' unless the field after it holds that '@' in its value, so no part
//     of a credential before the '@' is left between the two;
//   - the token never holds a secret key or flag whose value starts at or
//     past the token's end, or whose quoted or JSON value runs past it
//     (swallowedField); the URL ends before that key or flag instead.
//
// The token is ambiguous when it still holds the stop that scanURLToken
// ran past to reach an '@' it could not trust, or when it was cut before a
// field and the text before the cut, as written and before peelURLSuffix
// trims any trailing punctuation, is not a complete authority.
func urlTokenEnd(s string, limit, start, schemeEnd, depth int) (end int, ambiguous bool) {
	end, ambiguousAt, cut := scanURLToken(s, limit, start, schemeEnd, depth)
	if k, ok := swallowedField(s, start, schemeEnd, end); ok {
		end, cut = k, true
	}
	ambiguous = ambiguousAt >= 0 && ambiguousAt < end
	return end, ambiguous || cut && !completeAuthority(s[schemeEnd:end])
}

// scanURLToken bounds the URL by its container: the text up to whitespace
// and, when the URL was opened by a quote, up to that quote's closer
// (quoteContainerEnd), all before limit. Inside it, a stop (urlStopLen) after
// the container's last '@' ends the URL, and ',', ';', '&', ')', ']' (unless
// it closes a bracket opened in the URL) and '}' are part of it. Before that
// '@', a stop or separator followed by a field whose value holds the '@'
// (neighbourField) ends the URL, and cut reports it. A field may start at
// an escape's own backslashes, so the field is read from there, and for an
// escaped quote also past the quote. Any other
// stop there runs the URL on toward the '@', and every later stop before it
// is checked the same way: as plain userinfo when the text before the stop
// is unfinished "user:pass" userinfo and the text up to the '@' holds no
// '=' or ':' of a neighbouring field; else ambiguousAt records the first
// such stop, since either stopping or keeping the host after the '@' could
// show a secret.
func scanURLToken(s string, limit, start, schemeEnd, depth int) (end, ambiguousAt int, cut bool) {
	bound := limit
	if ws := strings.IndexAny(s[schemeEnd:limit], scrubSpace); ws >= 0 {
		bound = schemeEnd + ws
	}
	open, quoted := urlOpenQuote(s, start)
	if quoted {
		bound = quoteContainerEnd(s, schemeEnd, bound, open)
		depth = open.depth
	}
	w := s[schemeEnd:bound]
	lastAt := strings.LastIndexByte(w, '@')
	ambiguousAt = -1
	for i := 0; i < len(w); {
		n := urlStopLen(w, i, depth, quoted)
		if n == 0 && !urlSeparator(w, i) {
			i = skipBackslashes(w, i, len(w))
			continue
		}
		if i > lastAt {
			if n > 0 {
				return schemeEnd + i, ambiguousAt, false
			}
			i++
			continue
		}
		from := schemeEnd + i
		if w[i] != '\\' {
			from += max(n, 1)
		}
		opaque := replacedSpan(s, start, schemeEnd, schemeEnd+i)
		valueEnd, ok := neighbourField(s, opaque, from, bound)
		if !ok && w[i] == '\\' && w[i+n-1] == '"' {
			valueEnd, ok = neighbourField(s, opaque, from+n, bound)
		}
		if ok && valueEnd > schemeEnd+lastAt {
			return schemeEnd + i, ambiguousAt, true
		}
		if n > 0 && ambiguousAt < 0 && !unfinishedUserinfo(w[:i], w[i:lastAt]) {
			ambiguousAt = schemeEnd + i
		}
		i += max(n, 1)
	}
	return bound, ambiguousAt, false
}

// urlSeparator reports whether w[i] is ',', ';', '&', ')', '}' or a ']' that
// does not close a bracket opened in w[:i], such as an IPv6 literal's.
func urlSeparator(w string, i int) bool {
	return strings.IndexByte(",;&)}", w[i]) >= 0 || w[i] == ']' && !closesBracket(w[:i])
}

func closesBracket(prefix string) bool {
	return strings.Count(prefix, "[") > strings.Count(prefix, "]")
}

// urlStopLen returns the length of the URL stop at w[i], or 0: a \n, \r or
// \t escape of the URL's container or of a string enclosing it (a backslash
// run whose escape depth, its trailing zero bits, is at most depth; a deeper
// run is literal backslashes), and, outside a quoted container, '"' after
// any backslash run, '<', '>' and '`'.
func urlStopLen(w string, i, depth int, quoted bool) int {
	if w[i] == '\\' {
		j := skipBackslashes(w, i, len(w))
		switch {
		case j == len(w):
			return 0
		case strings.IndexByte("nrt", w[j]) >= 0 && bits.TrailingZeros(uint(j-i)) <= depth, !quoted && w[j] == '"':
			return j - i + 1
		}
		return 0
	}
	if !quoted && strings.IndexByte("\"<>`", w[i]) >= 0 {
		return 1
	}
	return 0
}

// neighbourField reports whether s[from:], past separators and backslash
// runs within the URL's container (which ends at bound, before any
// whitespace), opens a secret field whose value the assignment scrubber
// redacts, and returns where that value ends. opaque is the URL text that
// scrubURLs replaces if the URL ends at from (replacedSpan). A run before 'n', 'r' or 't'
// is an escape or literal backslashes depending on its escape depth
// (urlStopLen), but scrubAssignments finds keys anywhere, so both readings
// are tried: the key at the letter ("\\token=", "\\napi_key=") and past it
// ("\npassword=" at depth 0, `\\n"password":`). Any other run is skipped.
func neighbourField(s string, opaque textSpan, from, bound int) (valueEnd int, ok bool) {
	at := from
	for at < bound {
		if strings.IndexByte(",;&)]}>`", s[at]) >= 0 {
			at++
			continue
		}
		if s[at] != '\\' {
			break
		}
		j := skipBackslashes(s, at, bound)
		if j < bound && strings.IndexByte("nrt", s[j]) >= 0 {
			if valueEnd, ok := fieldValueAt(s, opaque, j, bound); ok {
				return valueEnd, true
			}
			j++
		}
		at = j
	}
	return fieldValueAt(s, opaque, at, bound)
}

// fieldValueAt reports whether a secret field the assignment scrubber
// redacts starts at s[at:bound], flag dashes included (a "--key=value" flag
// is that assignment), and returns where its value ends. The URL text in
// opaque pairs no quotes with the value's (assignmentValue).
func fieldValueAt(s string, opaque textSpan, at, bound int) (valueEnd int, ok bool) {
	if strings.HasPrefix(s[at:bound], "--") {
		at += 2
	}
	if at >= bound {
		return 0, false
	}
	loc := scrubAssignKeyAtRe.FindStringSubmatchIndex(s[at:])
	if loc == nil {
		return 0, false
	}
	shiftIndexes(loc, at)
	_, valueEnd, _, _, ok = assignmentValue(s, loc, opaque)
	return valueEnd, ok
}

// swallowedField returns where the URL token s[from:end] must end instead:
// before the first secret field that starts in it and whose value lies
// outside it, with the backslashes and separators before that field left to
// it. That is a secret flag whose dashes start a word (not "my--token") or
// follow an escape's letter ("\\n--api-key"; scrubFlags matches flags
// anywhere) and whose value scrubFlags redacts (flagValue), which always
// follows whitespace, or a secret key (assignmentValue) whose value starts at or
// past end, or is quoted or JSON and runs past end. The key's whitespace
// and ':' or '=' may lie past end too, and so may its closing quote when
// the key opened with the same quote: an unquoted key never pairs with the
// quote that closes the URL's container. Every key in the token is checked,
// including one inside another key's value, since the assignment scrubber
// never sees the token's text, and the URL text that scrubURLs replaces
// when cut before the key (replacedSpan) pairs no quotes with its value.
func swallowedField(s string, urlStart, from, end int) (int, bool) {
	window := fieldWindowEnd(s, end)
	for i := from; i < end; {
		key := scrubAssignKeyRe.FindStringIndex(s[i:window])
		if flag := scrubFlagNameRe.FindStringIndex(s[i:window]); flag != nil && i+flag[0] < end && (key == nil || flag[0] <= key[0]) {
			f := i + flag[0]
			if f == from || !isWordByte(s[f-1]) || f >= from+2 && s[f-2] == '\\' && strings.IndexByte("nrt", s[f-1]) >= 0 {
				cut := fieldCut(s, from, f)
				if _, _, ok := flagValue(s, f, i+flag[1], replacedSpan(s, urlStart, from, cut)); ok {
					return cut, true
				}
			}
			i += flag[1]
			continue
		}
		if key == nil || i+key[0] >= end {
			return 0, false
		}
		loc := scrubAssignKeyAtRe.FindStringSubmatchIndex(s[i+key[0]:])
		shiftIndexes(loc, i+key[0])
		if loc[6] < loc[7] && loc[6] >= end && (loc[2] == loc[3] || s[loc[3]-1] != s[loc[7]-1]) {
			i = loc[5]
			continue
		}
		cut := fieldCut(s, from, loc[0])
		v, valueEnd, _, _, ok := assignmentValue(s, loc, replacedSpan(s, urlStart, from, cut))
		if ok && (v >= end || valueEnd > end && delimitedValue(s, v)) {
			return cut, true
		}
		i = loc[1]
	}
	return 0, false
}

// replacedSpan returns the text that scrubURLs replaces when the URL that
// starts at urlStart, with its scheme ending at schemeEnd, ends at cut: all
// of it but the suffix that peelURLSuffix leaves in place.
func replacedSpan(s string, urlStart, schemeEnd, cut int) textSpan {
	inner, _ := peelURLSuffix(s[schemeEnd:cut])
	return textSpan{urlStart, schemeEnd + len(inner)}
}

// fieldWindowEnd returns the end of the text past a URL token's end that a
// field starting inside the token may still need for its key quote, the
// whitespace around its ':' or '=', or a flag's whitespace.
func fieldWindowEnd(s string, end int) int {
	j := end
	for j < len(s) && s[j] == '\\' {
		j++
	}
	if j < len(s) && (s[j] == '"' || s[j] == '\'') {
		j++
	}
	for j < len(s) && (s[j] == ' ' || s[j] == '\t') {
		j++
	}
	if j < len(s) && (s[j] == ':' || s[j] == '=') {
		j++
	}
	for j < len(s) && (s[j] == ' ' || s[j] == '\t') {
		j++
	}
	return j
}

// fieldCut moves a cut before the field at k back over the backslashes and
// separators between the URL text from from and the field.
func fieldCut(s string, from, k int) int {
	for k > from && (s[k-1] == '\\' || urlSeparator(s[from:k], k-1-from)) {
		k--
	}
	return k
}

func delimitedValue(s string, v int) bool {
	_, quoted := quoteTokenAt(s, v, len(s))
	return quoted || s[v] == '{' || s[v] == '['
}

// unfinishedUserinfo reports whether prefix, the URL text before a stop, is
// the start of a "user:password" userinfo that is not yet a valid authority,
// and seg, the text from the stop to the last '@', holds no '=' or ':' that
// would make it a neighbouring field.
func unfinishedUserinfo(prefix, seg string) bool {
	return strings.Contains(prefix, ":") && !strings.Contains(prefix, "@") &&
		!completeAuthority(prefix) && !strings.ContainsAny(seg, "=:")
}

// urlOpenQuote returns the quote token (its backslash run included) right
// before start when the URL was opened by a quote.
func urlOpenQuote(s string, start int) (quoteToken, bool) {
	if start == 0 || (s[start-1] != '"' && s[start-1] != '\'') {
		return quoteToken{}, false
	}
	at := start - 1
	for at > 0 && s[at-1] == '\\' {
		at--
	}
	return quoteTokenAt(s, at, start)
}

// quoteContainerEnd returns where the container of a URL opened by the
// quote token open ends within s[from:bound]: at the first quote of open's
// character at open's escape depth or shallower (its own closing quote, or
// one closing an outer string), before that quote's backslash run so the
// escape stays outside the token. A deeper quote (a %q-escaped \" inside a
// "..." URL) and the other quote character are ordinary URL characters, in
// userinfo, host, path, query and fragment alike.
func quoteContainerEnd(s string, from, bound int, open quoteToken) int {
	for i := from; i < bound; {
		if s[i] == open.q {
			return i
		}
		if s[i] != '\\' {
			i++
			continue
		}
		j := skipBackslashes(s, i, bound)
		if j < bound && s[j] == open.q {
			if quoteDepth(j-i) <= open.depth {
				return i
			}
			j++
		}
		i = j
	}
	return bound
}

// completeAuthority reports whether prefix, the start of a URL after
// "scheme://", already holds a trusted, non-empty host.
func completeAuthority(prefix string) bool {
	host, _, ok := splitURLAuthority(prefix)
	return ok && host != ""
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
			peel = strings.Count(body, string(c))%2 == 1 && (end < 2 || body[end-2] != '\\')
		}
		if !peel {
			break
		}
		end--
	}
	return token[:end], token[end:]
}

// scrubURLRest scrubs the text after "scheme://" of one URL: userinfo
// (before the authority's last '@') becomes "user:REDACTED@" when it holds a
// non-empty password and an empty or plain user name that is not
// token-shaped or secret-named, else "REDACTED@" (an API key typed as the
// user, or Basic auth with an empty password), a host[:port] list is kept only when plain, a path is kept only when plain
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
		name, pass, hasPassword := strings.Cut(rest[:at], ":")
		if hasPassword && pass != "" && (name == "" || safeUserRe.MatchString(name) && !looksLikeToken(name) &&
			!jwtLikeRe.MatchString(name) && !hasSecretStem(name)) {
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

// validHostList reports whether host is a list of plain host[:port] entries
// whose ports are in 1..65535.
func validHostList(host string) bool {
	for _, h := range strings.Split(host, ",") {
		if !safeHostRe.MatchString(h) {
			return false
		}
		if c := strings.LastIndexByte(h, ':'); c > strings.LastIndexByte(h, ']') {
			if p, err := strconv.Atoi(h[c+1:]); err != nil || p < 1 || p > 65535 {
				return false
			}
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
// body are dropped up to and including its END line. A Base64 line ending in
// a closing quote (the last line of a key streamed inside a quoted string)
// ends the block: its body is dropped and the quote and what follows are
// kept. Any other line (a new JSON record or log message) ends the block and
// is scrubbed as usual.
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
			if m := pemQuotedTailRe.FindStringSubmatch(line); m != nil {
				line = m[1] + m[2]
			}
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
