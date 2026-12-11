package app

import (
	"errors"
	"io/fs"
	"net"
	"net/url"
	"regexp"
	"strconv"
	"strings"
)

const redacted = "REDACTED"

var (
	scrubURLRe    = regexp.MustCompile(`(?i)\b[a-z][a-z0-9+.-]*://[^\s"'<>()]+`)
	scrubGSMRe    = regexp.MustCompile(`(?i)\bgsm:\S+`)
	scrubBearerRe = regexp.MustCompile(`(?i)\b(bearer|basic)\s+[A-Za-z0-9._~+/=-]+`)
	scrubAssignRe = regexp.MustCompile(`(?i)\b([a-z0-9_]*(?:password|passwd|pwd|secret|token|apikey|api_key|access_key|private_key|credential|dsn|database_url|redis_url|cacert_pem|cacert_b64)[a-z0-9_]*)(\s*=\s*)("[^"]*"|'[^']*'|[^\s,;&]+)`)
	safePathRe    = regexp.MustCompile(`^[A-Za-z0-9._/~-]*[./][A-Za-z0-9._/~-]*$`)
	safeAddrRe    = regexp.MustCompile(`^(\[[0-9A-Fa-f:.]+\]|[A-Za-z0-9._-]*):[0-9]+$`)
)

// ScrubError renders err for stderr without credentials (G-024). File paths
// and listen addresses carried by fs.PathError, net.AddrError and
// net.ParseError are echoed only when they are plain paths (containing '/' or
// '.') or host:port tokens. URLs keep scheme, host and path with userinfo passwords and query
// strings removed; gsm: references, bearer tokens and secret-named key=value
// assignments are replaced with REDACTED.
func ScrubError(err error) string {
	if err == nil {
		return ""
	}
	return ScrubText(scrubCarriedValues(err, err.Error()))
}

// ScrubText applies ScrubError's pattern rules to free text.
func ScrubText(s string) string {
	s = scrubURLRe.ReplaceAllStringFunc(s, scrubURL)
	s = scrubGSMRe.ReplaceAllString(s, "gsm:"+redacted)
	s = scrubBearerRe.ReplaceAllString(s, "$1 "+redacted)
	s = scrubAssignRe.ReplaceAllString(s, "${1}${2}"+redacted)
	return s
}

// SafeAddrLabel returns addr when it is a plain host:port token (port
// required), otherwise a fixed marker, for messages about a configured
// listen address.
func SafeAddrLabel(addr string) string {
	if safeAddrRe.MatchString(addr) {
		return addr
	}
	return "[" + redacted + "]"
}

func scrubCarriedValues(err error, msg string) string {
	var pathErr *fs.PathError
	if errors.As(err, &pathErr) && !safePathRe.MatchString(pathErr.Path) {
		msg = replaceRaw(msg, pathErr.Path, "["+redacted+"]")
	}
	var addrErr *net.AddrError
	if errors.As(err, &addrErr) {
		msg = replaceRaw(msg, addrErr.Addr, SafeAddrLabel(addrErr.Addr))
	}
	var parseErr *net.ParseError
	if errors.As(err, &parseErr) {
		msg = replaceRaw(msg, parseErr.Text, SafeAddrLabel(parseErr.Text))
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

func scrubURL(raw string) string {
	u, err := url.Parse(raw)
	if err != nil || u.Host == "" {
		scheme, _, _ := strings.Cut(raw, "://")
		return scheme + "://[" + redacted + "]"
	}
	out := url.URL{Scheme: u.Scheme, Host: u.Host, Path: u.Path}
	if u.User != nil {
		if _, hasPassword := u.User.Password(); hasPassword {
			out.User = url.UserPassword(u.User.Username(), redacted)
		} else {
			out.User = url.User(u.User.Username())
		}
	}
	if u.RawQuery != "" {
		out.RawQuery = redacted
	}
	return out.String()
}
