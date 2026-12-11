package app

import (
	"bytes"
	"errors"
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
	scrubGSMRe    = regexp.MustCompile(`(?i)\bgsm:(?:[ \t]*[^\s"'<>()]+)?`)
	scrubBearerRe = regexp.MustCompile(`(?i)\b(bearer|basic)\s+[A-Za-z0-9._~+/=-]+`)
	scrubAssignRe = regexp.MustCompile(`(?i)\b([a-z0-9_]*(?:password|passwd|pwd|secret|token|apikey|api_key|access_key|private_key|credential|dsn|database_url|redis_url|cacert_pem|cacert_b64)[a-z0-9_]*)(\s*=\s*)("[^"]*"|'[^']*'|[^\s,;&]+)`)
	safePathRe    = regexp.MustCompile(`^[A-Za-z0-9._/~-]*[./][A-Za-z0-9._/~-]*$`)
	safeHostRe    = regexp.MustCompile(`^(\[[0-9A-Fa-f:.]+\]|[A-Za-z0-9._-]+)(:[0-9]+)?$`)
	safeUserRe    = regexp.MustCompile(`^[A-Za-z0-9._-]{1,64}$`)
	safePathSegRe = regexp.MustCompile(`^[A-Za-z0-9._~/-]*`)
)

// ScrubError renders err for stderr without credentials (G-024). Values
// carried by fs.PathError (shown only when a plain path containing '/' or
// '.'), net.AddrError, net.ParseError and net.DNSError (shown only per
// SafeAddrLabel) and url.Error (the URL scrubbed, the parse reason replaced)
// are rewritten first, then ScrubText applies.
func ScrubError(err error) string {
	if err == nil {
		return ""
	}
	return ScrubText(scrubCarriedValues(err, err.Error()))
}

// ScrubText redacts URL userinfo (everything between "scheme://" and the last
// '@' before the next URL or line break, so passwords containing '/', '?',
// '#', quotes, brackets or spaces cannot leak), URL hosts that are not plain
// host[:port] lists, query strings and fragments, gsm: references, bearer
// tokens and secret-named key=value assignments.
func ScrubText(s string) string {
	s = scrubURLs(s)
	s = scrubGSMRe.ReplaceAllString(s, "gsm:"+redacted)
	s = scrubBearerRe.ReplaceAllString(s, "$1 "+redacted)
	s = scrubAssignRe.ReplaceAllString(s, "${1}${2}"+redacted)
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
	var urlErr *url.Error
	if errors.As(err, &urlErr) {
		if urlErr.Err != nil {
			msg = replaceRaw(msg, urlErr.Err.Error(), "invalid URL")
		}
		safeURL := redactedMarker
		if strings.Contains(urlErr.URL, "://") {
			safeURL = scrubURLs(urlErr.URL)
		}
		msg = replaceRaw(msg, urlErr.URL, safeURL)
	}
	return msg
}

func replaceRaw(msg, raw, safe string) string {
	if raw == "" || raw == safe {
		return msg
	}
	msg = strings.ReplaceAll(msg, strconv.Quote(raw), strconv.Quote(safe))
	return strings.ReplaceAll(msg, raw, safe)
}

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
		end := len(s)
		if nl := strings.IndexAny(s[loc[1]:], "\r\n"); nl >= 0 {
			end = loc[1] + nl
		}
		for _, next := range locs[i+1:] {
			if next[0] >= loc[1] {
				end = min(end, next[0])
				break
			}
		}
		body, consumed := scrubURLBody(s[loc[1]:end])
		b.WriteString(s[prev:loc[1]])
		b.WriteString(body)
		prev = loc[1] + consumed
	}
	b.WriteString(s[prev:])
	return b.String()
}

// scrubURLBody rewrites the text after "scheme://" (up to the next URL or
// line break) and reports how many bytes it consumed.
func scrubURLBody(rest string) (string, int) {
	var b strings.Builder
	pos := 0
	if at := strings.LastIndexByte(rest, '@'); at >= 0 {
		name, _, hasPassword := strings.Cut(rest[:at], ":")
		if hasPassword && (name == "" || safeUserRe.MatchString(name)) {
			b.WriteString(name + ":" + redacted + "@")
		} else {
			b.WriteString(redacted + "@")
		}
		pos = at + 1
	}

	hostEnd := pos
	for hostEnd < len(rest) && isHostByte(rest[hostEnd]) {
		hostEnd++
	}
	for hostEnd > pos && strings.IndexByte(".,:", rest[hostEnd-1]) >= 0 {
		hostEnd--
	}
	host := rest[pos:hostEnd]
	if host != "" && !validHostList(host) {
		b.WriteString(redactedMarker)
		return b.String(), tokenEnd(rest, pos)
	}
	b.WriteString(host)
	pos = hostEnd

	if pos < len(rest) && rest[pos] == '/' {
		seg := safePathSegRe.FindString(rest[pos:])
		b.WriteString(seg)
		pos += len(seg)
	}
	if pos < len(rest) && (rest[pos] == '?' || rest[pos] == '#') {
		b.WriteByte(rest[pos])
		b.WriteString(redacted)
		return b.String(), tokenEnd(rest, pos)
	}
	if pos < len(rest) && !isTokenBoundary(rest[pos]) && strings.IndexByte(".,:;", rest[pos]) < 0 {
		b.WriteString(redacted)
		return b.String(), tokenEnd(rest, pos)
	}
	return b.String(), pos
}

func isHostByte(c byte) bool {
	return c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || strings.IndexByte(".-_[]:,", c) >= 0
}

func isTokenBoundary(c byte) bool {
	return c == ' ' || c == '\t' || strings.IndexByte(`)]}>"'`, c) >= 0
}

func tokenEnd(rest string, from int) int {
	for i := from; i < len(rest); i++ {
		if isTokenBoundary(rest[i]) {
			return i
		}
	}
	return len(rest)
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
