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
	scrubSchemeRe = regexp.MustCompile(`(?i)\b[a-z][a-z0-9+.-]*://`)
	scrubGSMRe    = regexp.MustCompile(`(?i)\bgsm:(?:[ \t]*(?:"[^"\n]*"?|'[^'\n]*'?|\([^)\n]*\)?|<[^>\n]*>?|[^\s"'<>()]+))?`)
	scrubBearerRe = regexp.MustCompile(`(?i)\b(bearer|basic)\s+[A-Za-z0-9._~+/=-]+`)
	scrubAssignRe = regexp.MustCompile(`(?i)\b([a-z0-9_]*(?:password|passwd|pwd|secret|token|apikey|api_key|access_key|private_key|credential|dsn|database_url|redis_url|cacert_pem|cacert_b64)[a-z0-9_]*)(\s*=\s*)("[^"]*"|'[^']*'|[^\s,;&]+)`)
	scrubFSOpRe   = regexp.MustCompile(`\b(open|stat|lstat) ("[^"\n]*"|[^\s:"]+):(?:[^/]|$)`)
	safePathRe    = regexp.MustCompile(`^[A-Za-z0-9._/~-]*[./][A-Za-z0-9._/~-]*$`)
	safeHostRe    = regexp.MustCompile(`^(\[[0-9A-Fa-f:.]+\]|[A-Za-z0-9._-]+)(:[0-9]+)?$`)
	safeUserRe    = regexp.MustCompile(`^[A-Za-z0-9._-]{1,64}$`)
	safeURLPathRe = regexp.MustCompile(`^/[A-Za-z0-9._~/-]*$`)
)

// ScrubError renders err for stderr without credentials (G-024). A url.Error
// anywhere in the chain is rebuilt from its operation, its URL reduced to
// scheme://host (or a fixed marker) and its inner error scrubbed recursively.
// Values carried by fs.PathError (shown only when a plain path containing '/'
// or '.'), net.AddrError, net.ParseError and net.DNSError (shown only per
// SafeAddrLabel) are rewritten, then ScrubText applies.
func ScrubError(err error) string {
	if err == nil {
		return ""
	}
	msg := err.Error()
	var urlErr *url.Error
	if errors.As(err, &urlErr) {
		safe := scrubURLError(urlErr)
		full := urlErr.Error()
		i := strings.Index(msg, full)
		if i < 0 {
			return safe
		}
		return ScrubText(scrubCarriedValues(err, msg[:i])) + safe + ScrubText(scrubCarriedValues(err, msg[i+len(full):]))
	}
	return ScrubText(scrubCarriedValues(err, msg))
}

// ScrubText redacts, in free text: URL userinfo (everything between
// "scheme://" and the last '@' before the next URL or line break, so passwords
// containing '/', '?', '#', quotes, brackets or spaces cannot leak); URL hosts
// that are not plain host[:port] lists; URL paths that are not plain
// [A-Za-z0-9._~/-]; query strings and fragments; gsm: references, quoted or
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

func scrubCarriedValues(err error, msg string) string {
	var pathErr *fs.PathError
	if errors.As(err, &pathErr) && !safePathRe.MatchString(pathErr.Path) {
		msg = replaceRaw(msg, pathErr.Path, redactedMarker)
	}
	var addrErr *net.AddrError
	if errors.As(err, &addrErr) {
		msg = replaceRaw(msg, addrErr.Addr, SafeAddrLabel(addrErr.Addr))
	}
	var parseErr *net.ParseError
	if errors.As(err, &parseErr) {
		msg = replaceRaw(msg, parseErr.Text, SafeAddrLabel(parseErr.Text))
	}
	var dnsErr *net.DNSError
	if errors.As(err, &dnsErr) {
		msg = replaceRaw(msg, dnsErr.Name, SafeAddrLabel(dnsErr.Name))
	}
	return msg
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
// becomes a fixed marker, and one containing whitespace or line breaks keeps
// only its scheme, since its host cannot be trusted.
func scrubSingleURL(raw string) string {
	loc := scrubSchemeRe.FindStringIndex(raw)
	if loc == nil || loc[0] != 0 {
		return redactedMarker
	}
	if strings.ContainsAny(raw, " \t\r\n\v\f") {
		return raw[:loc[1]] + redactedMarker
	}
	rest := raw[loc[1]:]
	if at := strings.LastIndexByte(rest, '@'); at >= 0 {
		rest = rest[at+1:]
	}
	if end := strings.IndexAny(rest, "/?#"); end >= 0 {
		rest = rest[:end]
	}
	if rest == "" || !validHostList(rest) {
		return raw[:loc[1]] + redactedMarker
	}
	return raw[:loc[1]] + rest
}

func replaceRaw(msg, raw, safe string) string {
	if raw == "" || raw == safe {
		return msg
	}
	msg = strings.ReplaceAll(msg, strconv.Quote(raw), strconv.Quote(safe))
	return strings.ReplaceAll(msg, raw, safe)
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

// scrubURLs scrubs every URL in free text. A URL runs from "scheme://" to the
// first whitespace, extended past whitespace up to the last '@' before the
// next URL or line break so a password containing spaces stays inside it.
// Trailing sentence punctuation and unmatched closing delimiters are peeled
// off, the rest is scrubbed as one URL, and the peeled suffix is re-attached.
func scrubURLs(s string) string {
	locs := scrubSchemeRe.FindAllStringIndex(s, -1)
	if len(locs) == 0 {
		return s
	}
	var b strings.Builder
	prev := 0
	for i, loc := range locs {
		if loc[0] < prev {
			continue
		}
		windowEnd := len(s)
		if nl := strings.IndexAny(s[loc[1]:], "\r\n"); nl >= 0 {
			windowEnd = loc[1] + nl
		}
		for _, next := range locs[i+1:] {
			if next[0] >= loc[1] {
				windowEnd = min(windowEnd, next[0])
				break
			}
		}
		from := loc[1]
		if at := strings.LastIndexByte(s[loc[1]:windowEnd], '@'); at >= 0 {
			from = loc[1] + at
		}
		end := windowEnd
		if ws := strings.IndexAny(s[from:windowEnd], " \t\v\f"); ws >= 0 {
			end = from + ws
		}
		inner, trail := peelURLSuffix(s[loc[1]:end])
		b.WriteString(s[prev:loc[1]])
		b.WriteString(scrubURLRest(inner))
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

// scrubURLRest scrubs the text after "scheme://" of one URL: userinfo up to
// the last '@', then a host[:port] list kept only when plain, a path kept only
// when plain (else "/REDACTED" and nothing after it), and any query or
// fragment reduced to "?REDACTED" / "#REDACTED".
func scrubURLRest(rest string) string {
	var b strings.Builder
	if at := strings.LastIndexByte(rest, '@'); at >= 0 {
		name, _, hasPassword := strings.Cut(rest[:at], ":")
		if hasPassword && (name == "" || safeUserRe.MatchString(name)) {
			b.WriteString(name + ":" + redacted + "@")
		} else {
			b.WriteString(redacted + "@")
		}
		rest = rest[at+1:]
	}

	hostEnd := strings.IndexAny(rest, "/?#")
	if hostEnd < 0 {
		hostEnd = len(rest)
	}
	host := rest[:hostEnd]
	if host != "" && !validHostList(host) {
		b.WriteString(redactedMarker)
		return b.String()
	}
	b.WriteString(host)
	rest = rest[hostEnd:]

	if strings.HasPrefix(rest, "/") {
		pathEnd := strings.IndexAny(rest, "?#")
		if pathEnd < 0 {
			pathEnd = len(rest)
		}
		if !safeURLPathRe.MatchString(rest[:pathEnd]) {
			b.WriteString("/" + redacted)
			return b.String()
		}
		b.WriteString(rest[:pathEnd])
		rest = rest[pathEnd:]
	}
	if rest != "" {
		b.WriteByte(rest[0])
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
