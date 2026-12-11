// Package buildinfo holds build-time stamped version metadata and exposes
// single-service liveness health payloads and response headers per
// docs/spec/VERSIONING.md.
package buildinfo

import (
	"net/http"
	"os"
	"runtime"
	"runtime/debug"
	"strconv"
	"strings"
	"sync"
	"time"
)

// Linker-stamped build metadata variables populated via `-ldflags` from
// `scripts/buildinfo.sh --ldflags`.
var (
	Version     = "dev"
	BaseVersion = "0.0.0"
	BuildNumber = "0"
	CommitHash  = "unknown"
	BuildDate   = "unknown"
)

const (
	// HeaderVersion is the HTTP response header carrying the 5-part build version.
	HeaderVersion = "X-Hugo-Version"
	// HeaderCommit is the HTTP response header carrying the short commit hash ("dev" when unknown).
	HeaderCommit = "X-Hugo-Commit"

	defaultBaseVersion = "0.0.0"
	defaultBuildNumber = "0"
	unknown            = "unknown"
	devHash            = "dev"
	shortHashLen       = 9
	versionParts       = 5
	timeLayout         = "2006-01-02T15:04:05Z"
)

var (
	startedAt     = time.Now().UTC().Truncate(time.Second)
	startedMono   = time.Now()
	hostnameOnce  sync.Once
	hostnameValue string

	readBuildInfo = debug.ReadBuildInfo
	nowFunc       = time.Now
)

func vcsSetting(key string) string {
	info, ok := readBuildInfo()
	if !ok || info == nil {
		return ""
	}
	for _, s := range info.Settings {
		if s.Key == key {
			return s.Value
		}
	}
	return ""
}

func baseVersion() string {
	if b := strings.TrimSpace(BaseVersion); b != "" {
		return b
	}
	return defaultBaseVersion
}

func buildNumber() string {
	if b := strings.TrimSpace(BuildNumber); b != "" {
		return b
	}
	return defaultBuildNumber
}

func isFivePart(v string) bool {
	parts := strings.Split(v, ".")
	if len(parts) != versionParts {
		return false
	}
	for _, p := range parts {
		if p == "" {
			return false
		}
	}
	return true
}

func shortHashFromCommit(c string) string {
	if c == unknown {
		return devHash
	}
	if len(c) > shortHashLen {
		return c[:shortHashLen]
	}
	return c
}

func fullVersion(short string) string {
	if v := strings.TrimSpace(Version); isFivePart(v) {
		return v
	}
	return baseVersion() + "." + buildNumber() + "." + short
}

// Commit returns the stamped lowercase commit SHA, falling back to Go build
// VCS metadata (`vcs.revision`) and finally "unknown".
func Commit() string {
	if c := strings.TrimSpace(CommitHash); c != "" && !strings.EqualFold(c, unknown) {
		return strings.ToLower(c)
	}
	if rev := strings.TrimSpace(vcsSetting("vcs.revision")); rev != "" {
		return strings.ToLower(rev)
	}
	return unknown
}

// Built returns the stamped RFC 3339 UTC build timestamp, falling back to Go
// build VCS metadata (`vcs.time`) and finally "unknown".
func Built() string {
	if d := strings.TrimSpace(BuildDate); d != "" && !strings.EqualFold(d, unknown) {
		return d
	}
	if t := strings.TrimSpace(vcsSetting("vcs.time")); t != "" {
		return t
	}
	return unknown
}

// ShortHash returns the first 9 characters of Commit(), or "dev" when unknown.
func ShortHash() string {
	return shortHashFromCommit(Commit())
}

// FullVersion returns a fully stamped 5-part Version verbatim; any non-5-part
// value (such as a 3-part SemVer or "dev") is composed as
// `<BaseVersion>.<BuildNumber>.<ShortHash()>`.
func FullVersion() string {
	return fullVersion(ShortHash())
}

// StartedAt returns the UTC process start time captured at package initialization,
// truncated to whole seconds.
func StartedAt() time.Time { return startedAt }

// UptimeSeconds returns the non-negative whole seconds elapsed since process start.
func UptimeSeconds() int64 {
	d := nowFunc().Sub(startedMono)
	if d < 0 {
		return 0
	}
	return int64(d / time.Second)
}

// Hostname returns the OS hostname resolved once per process, or "unknown" on error.
func Hostname() string {
	hostnameOnce.Do(func() {
		name, err := os.Hostname()
		if err != nil || name == "" {
			name = unknown
		}
		hostnameValue = name
	})
	return hostnameValue
}

// HealthMap builds the canonical /healthz JSON payload for the named service.
func HealthMap(service string) map[string]any {
	commit := Commit()
	short := shortHashFromCommit(commit)
	return map[string]any{
		"status":      "ok",
		"service":     service,
		"version":     fullVersion(short),
		"baseVersion": baseVersion(),
		"build":       buildNumber(),
		"hash":        commit,
		"shortHash":   short,
		"commit":      commit,
		"buildDate":   Built(),
		"runtime":     runtime.Version(),
		"os":          runtime.GOOS + "/" + runtime.GOARCH,
		"hostname":    Hostname(),
		"startedAt":   StartedAt().Format(timeLayout),
		"uptimeSec":   strconv.FormatInt(UptimeSeconds(), 10),
	}
}

// WriteHealthHeader sets X-Hugo-Version and X-Hugo-Commit on w.
func WriteHealthHeader(w http.ResponseWriter) {
	if w == nil {
		return
	}
	short := ShortHash()
	h := w.Header()
	h.Set(HeaderVersion, fullVersion(short))
	h.Set(HeaderCommit, short)
}
