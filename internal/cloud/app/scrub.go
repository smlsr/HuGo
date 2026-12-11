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
)

var (
	scrubSchemeRe = regexp.MustCompile(`(?i)[a-z][a-z0-9+.-]*://`)
	scrubGSMRe    = regexp.MustCompile(`(?i)\bgsm:(?:[ \t]*(?:"[^"\n]*"?|'[^'\n]*'?|\([^)\n]*\)?|<[^>\n]*>?|[^\s"'<>()]+))?`)
	scrubBearerRe = regexp.MustCompile(`(?i)\b(bearer|basic)\s+[A-Za-z0-9._~+/=-]+`)
	scrubAssignRe = regexp.MustCompile(`(?i)\b([a-z0-9_]*(?:password|passwd|pwd|secret|token|apikey|api_key|access_key|private_key|credential|dsn|database_url|redis_url|cacert_pem|cacert_b64)[a-z0-9_]*)(\s*=\s*)("[^"]*"|'[^']*'|[^\s,;&]+)`)
	scrubFSOpRe   = regexp.MustCompile(`\b(open|stat|lstat) ("[^"\n]*"|[^\s:"]+):(?:[^/]|$)`)
	safePathRe    = regexp.MustCompile(`^[A-Za-z0-9._/~-]*[./][A-Za-z0-9._/~-]*$`)
	safeHostRe    = regexp.MustCompile(`^(\[[0-9A-Fa-f:.]+\]|[A-Za-z0-9._-]+)(:[0-9]+)?$`)
	safeUserRe    = regexp.MustCompile(`^[A-Za-z0-9._-]{1,64}$`)
	safeURLPathRe = regexp.MustCompile(`^/[A-Za-z0-9._~/-]*$`)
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
		if !safePathRe.MatchString(v.Path) {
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
// bracketed or not; bearer tokens; secret-named key=value assignments; and
// "open|stat|lstat <value>:" operands that are not plain paths.
func ScrubText(s string) string {
	s = scrubURLs(s)
	s = scrubGSMRe.ReplaceAllString(s, "gsm:"+redacted)
	s = scrubBearerRe.ReplaceAllString(s, "$1 "+redacted)
	s = scrubAssignRe.ReplaceAllString(s, "${1}${2}"+redacted)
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
	if loc == nil || loc[0] != 0 {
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

func scrubFSOperand(m string) string {
	sub := scrubFSOpRe.FindStringSubmatch(m)
	operand := sub[2]
	quoted := strings.HasPrefix(operand, `"`)
	if quoted {
		operand = strings.Trim(operand, `"`)
	}
	if safePathRe.MatchString(operand) {
		return m
	}
	tail := m[len(sub[1])+1+len(sub[2]):]
	if quoted {
		return sub[1] + ` "` + redactedMarker + `"` + tail
	}
	return sub[1] + " " + redactedMarker + tail
}

const (
	scrubSpace      = " \t\r\n\v\f"
	scrubURLOpeners = "\"'([<{,;="
)

// scrubURLs scrubs every URL in free text. A URL token runs from "scheme://"
// to the first whitespace, so a "://" inside its userinfo, path or query stays
// part of it; trailing sentence punctuation and unmatched closing delimiters
// are peeled off and re-attached. A scheme that starts mid-word (not at the
// start of the text or after whitespace or an opening delimiter such as a
// quote, bracket, ',', ';' or '=') may itself be part of a password, so the
// rest of that word is replaced by a fixed marker. A password containing
// whitespace is only fully covered when the error carries the URL as a
// url.Error.
func scrubURLs(s string) string {
	var b strings.Builder
	prev := 0
	for prev < len(s) {
		loc := scrubSchemeRe.FindStringIndex(s[prev:])
		if loc == nil {
			break
		}
		start, schemeEnd := prev+loc[0], prev+loc[1]
		end := len(s)
		if ws := strings.IndexAny(s[schemeEnd:], scrubSpace); ws >= 0 {
			end = schemeEnd + ws
		}
		inner, trail := peelURLSuffix(s[schemeEnd:end])
		b.WriteString(s[prev:start])
		if start == 0 || strings.IndexByte(scrubSpace+scrubURLOpeners, s[start-1]) >= 0 {
			b.WriteString(s[start:schemeEnd])
			b.WriteString(scrubURLRest(inner))
		} else {
			b.WriteString(redactedMarker)
		}
		b.WriteString(trail)
		prev = end
	}
	b.WriteString(s[prev:])
	return b.String()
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
	mu  sync.Mutex
	w   io.Writer
	buf []byte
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
		if _, err := io.WriteString(s.w, ScrubText(line)); err != nil {
			return len(p), err
		}
	}
}

// Flush writes the scrubbed remainder of an unterminated line.
func (s *ScrubWriter) Flush() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if len(s.buf) == 0 {
		return nil
	}
	line := string(s.buf)
	s.buf = nil
	_, err := io.WriteString(s.w, ScrubText(line))
	return err
}
