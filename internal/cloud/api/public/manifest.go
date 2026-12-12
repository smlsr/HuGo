package public

import (
	"fmt"
	"os"
	"strings"
	"time"

	"go.yaml.in/yaml/v4"

	"github.com/hugo-ai/hugo/api/gen"
	"github.com/hugo-ai/hugo/config/releases"
	"github.com/hugo-ai/hugo/internal/cloud/fleet"
)

type rawManifest struct {
	Corpus    rawCorpus           `yaml:"corpus" json:"corpus"`
	Clients   rawClientsCatalog   `yaml:"clients" json:"clients"`
	Changelog []rawChangelogEntry `yaml:"changelog" json:"changelog"`
}

type rawCorpus struct {
	ComputerImageVersion string `yaml:"computerImageVersion" json:"computerImageVersion"`
	PluginsBundleHash    string `yaml:"pluginsBundleHash" json:"pluginsBundleHash"`
	BuiltAt              string `yaml:"builtAt" json:"builtAt"`
}

type rawClientsCatalog struct {
	MacOS     rawClientRelease `yaml:"macos" json:"macos"`
	Windows   rawClientRelease `yaml:"windows" json:"windows"`
	Linux     rawClientRelease `yaml:"linux" json:"linux"`
	IOS       rawClientRelease `yaml:"ios" json:"ios"`
	Android   rawClientRelease `yaml:"android" json:"android"`
	Extension rawClientRelease `yaml:"extension" json:"extension"`
	CLI       rawClientRelease `yaml:"cli" json:"cli"`
}

type rawClientRelease struct {
	Platform            string              `yaml:"platform" json:"platform"`
	Channel             string              `yaml:"channel" json:"channel"`
	Version             string              `yaml:"version" json:"version"`
	BaseVersion         string              `yaml:"baseVersion" json:"baseVersion"`
	ReleasedAt          string              `yaml:"releasedAt" json:"releasedAt"`
	BuildNumber         string              `yaml:"buildNumber" json:"buildNumber"`
	MinSupportedVersion string              `yaml:"minSupportedVersion" json:"minSupportedVersion"`
	ForceUpdateBelow    string              `yaml:"forceUpdateBelow" json:"forceUpdateBelow"`
	Requirements        string              `yaml:"requirements" json:"requirements"`
	Signing             string              `yaml:"signing" json:"signing"`
	AppcastURL          string              `yaml:"appcastUrl" json:"appcastUrl"`
	InstallCommand      string              `yaml:"installCommand" json:"installCommand"`
	Downloads           []rawClientDownload `yaml:"downloads" json:"downloads"`
}

type rawClientDownload struct {
	Label     string `yaml:"label" json:"label"`
	Kind      string `yaml:"kind" json:"kind"`
	Arch      string `yaml:"arch" json:"arch"`
	URL       string `yaml:"url" json:"url"`
	SHA256    string `yaml:"sha256" json:"sha256"`
	SizeBytes int64  `yaml:"sizeBytes" json:"sizeBytes"`
}

type rawChangelogEntry struct {
	Version    string   `yaml:"version" json:"version"`
	Date       string   `yaml:"date" json:"date"`
	Channel    string   `yaml:"channel" json:"channel"`
	Title      string   `yaml:"title" json:"title"`
	Highlights []string `yaml:"highlights" json:"highlights"`
}

// StampedManifest holds the resolved, buildinfo-stamped corpus defaults,
// seven-platform client catalog, and changelog entries.
type StampedManifest struct {
	Corpus    gen.PublicCorpusInfo
	Clients   gen.PublicClientsCatalog
	Changelog []gen.PublicChangelogEntry
}

// LoadStampedManifest parses the release manifest YAML/JSON (from filePath when
// non-empty, else the embedded config/releases/manifest.yaml) and dynamically
// stamps all buildinfo and base URL placeholders.
func LoadStampedManifest(filePath string, id fleet.BuildIdentity, portalURL, downloadsBaseURL string, now time.Time) (StampedManifest, error) {
	raw := releases.DefaultManifestYAML
	if strings.TrimSpace(filePath) != "" {
		b, err := os.ReadFile(strings.TrimSpace(filePath))
		if err != nil {
			return StampedManifest{}, fmt.Errorf("read releases manifest: %w", err)
		}
		raw = b
	}
	return ParseAndStampManifest(raw, id, portalURL, downloadsBaseURL, now)
}

// ParseAndStampManifest parses raw YAML/JSON manifest bytes and stamps
// buildinfo and URL placeholders into generated OpenAPI response structs.
func ParseAndStampManifest(raw []byte, id fleet.BuildIdentity, portalURL, downloadsBaseURL string, now time.Time) (StampedManifest, error) {
	var parsed rawManifest
	if err := yaml.Unmarshal(raw, &parsed); err != nil {
		return StampedManifest{}, fmt.Errorf("parse releases manifest: %w", err)
	}

	builtAt := normalizeTimestamp(id.BuildDate, now)
	releaseDate := builtAt
	if len(releaseDate) >= 10 {
		releaseDate = releaseDate[:10]
	}

	replacer := strings.NewReplacer(
		"{{VERSION}}", nonEmpty(id.Version, "0.0.0.0.dev"),
		"{{BASE_VERSION}}", nonEmpty(id.BaseVersion, "0.0.0"),
		"{{BUILD}}", nonEmpty(id.Build, "0"),
		"{{SHORT_HASH}}", nonEmpty(id.ShortHash, "dev"),
		"{{BUILT_AT}}", builtAt,
		"{{RELEASE_DATE}}", releaseDate,
		"{{PORTAL_URL}}", strings.TrimRight(nonEmpty(portalURL, DefaultPublicPortalURL), "/"),
		"{{DOWNLOADS_BASE_URL}}", strings.TrimRight(nonEmpty(downloadsBaseURL, DefaultPublicDownloadsBaseURL), "/"),
	)

	stamp := func(s string) string {
		return replacer.Replace(strings.TrimSpace(s))
	}
	stampOpt := func(s string) *string {
		v := stamp(s)
		if v == "" {
			return nil
		}
		return &v
	}

	convertClient := func(key string, rc rawClientRelease) (gen.PublicClientRelease, error) {
		ch, err := parseClientChannel(stamp(rc.Channel))
		if err != nil {
			return gen.PublicClientRelease{}, fmt.Errorf("clients.%s: %w", key, err)
		}
		platform := nonEmpty(stamp(rc.Platform), key)
		downloads := make([]gen.PublicClientDownload, 0, len(rc.Downloads))
		for _, d := range rc.Downloads {
			size := d.SizeBytes
			if size < 0 {
				size = 0
			}
			downloads = append(downloads, gen.PublicClientDownload{
				Label:     stamp(d.Label),
				Kind:      stamp(d.Kind),
				Arch:      stamp(d.Arch),
				Url:       stamp(d.URL),
				Sha256:    stamp(d.SHA256),
				SizeBytes: size,
			})
		}
		return gen.PublicClientRelease{
			Platform:            platform,
			Channel:             ch,
			Version:             nonEmpty(stamp(rc.Version), nonEmpty(id.Version, "0.0.0.0.dev")),
			BaseVersion:         nonEmpty(stamp(rc.BaseVersion), nonEmpty(id.BaseVersion, "0.0.0")),
			ReleasedAt:          nonEmpty(stamp(rc.ReleasedAt), builtAt),
			BuildNumber:         stampOpt(rc.BuildNumber),
			MinSupportedVersion: stampOpt(rc.MinSupportedVersion),
			ForceUpdateBelow:    stampOpt(rc.ForceUpdateBelow),
			Requirements:        stampOpt(rc.Requirements),
			Signing:             stampOpt(rc.Signing),
			AppcastUrl:          stampOpt(rc.AppcastURL),
			InstallCommand:      stampOpt(rc.InstallCommand),
			Downloads:           downloads,
		}, nil
	}

	macos, err := convertClient("macos", parsed.Clients.MacOS)
	if err != nil {
		return StampedManifest{}, err
	}
	windows, err := convertClient("windows", parsed.Clients.Windows)
	if err != nil {
		return StampedManifest{}, err
	}
	linux, err := convertClient("linux", parsed.Clients.Linux)
	if err != nil {
		return StampedManifest{}, err
	}
	ios, err := convertClient("ios", parsed.Clients.IOS)
	if err != nil {
		return StampedManifest{}, err
	}
	android, err := convertClient("android", parsed.Clients.Android)
	if err != nil {
		return StampedManifest{}, err
	}
	ext, err := convertClient("extension", parsed.Clients.Extension)
	if err != nil {
		return StampedManifest{}, err
	}
	cli, err := convertClient("cli", parsed.Clients.CLI)
	if err != nil {
		return StampedManifest{}, err
	}

	changelog := make([]gen.PublicChangelogEntry, 0, len(parsed.Changelog))
	for idx, entry := range parsed.Changelog {
		ch, err := parseClientChannel(stamp(entry.Channel))
		if err != nil {
			return StampedManifest{}, fmt.Errorf("changelog[%d]: %w", idx, err)
		}
		highlights := make([]string, 0, len(entry.Highlights))
		for _, h := range entry.Highlights {
			if hs := stamp(h); hs != "" {
				highlights = append(highlights, hs)
			}
		}
		changelog = append(changelog, gen.PublicChangelogEntry{
			Version:    nonEmpty(stamp(entry.Version), nonEmpty(id.BaseVersion, "0.0.0")),
			Date:       nonEmpty(stamp(entry.Date), releaseDate),
			Channel:    ch,
			Title:      stamp(entry.Title),
			Highlights: highlights,
		})
	}

	return StampedManifest{
		Corpus: gen.PublicCorpusInfo{
			ComputerImageVersion: nonEmpty(stamp(parsed.Corpus.ComputerImageVersion), nonEmpty(id.Version, "0.0.0.0.dev")),
			PluginsBundleHash:    nonEmpty(stamp(parsed.Corpus.PluginsBundleHash), nonEmpty(id.ShortHash, "dev")),
			SchemaVersion:        "unknown",
			BuiltAt:              nonEmpty(stamp(parsed.Corpus.BuiltAt), builtAt),
		},
		Clients: gen.PublicClientsCatalog{
			Macos:     macos,
			Windows:   windows,
			Linux:     linux,
			Ios:       ios,
			Android:   android,
			Extension: ext,
			Cli:       cli,
		},
		Changelog: changelog,
	}, nil
}

func parseClientChannel(raw string) (gen.PublicClientChannel, error) {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case string(gen.Stable):
		return gen.Stable, nil
	case string(gen.Testflight):
		return gen.Testflight, nil
	case string(gen.Beta):
		return gen.Beta, nil
	case string(gen.EarlyAccess):
		return gen.EarlyAccess, nil
	default:
		return "", fmt.Errorf("invalid client channel %q", raw)
	}
}

func normalizeTimestamp(raw string, fallback time.Time) string {
	trimmed := strings.TrimSpace(raw)
	if trimmed != "" && !strings.EqualFold(trimmed, "unknown") {
		if t, err := time.Parse(time.RFC3339, trimmed); err == nil {
			return t.UTC().Format(time.RFC3339)
		}
	}
	if fallback.IsZero() {
		return time.Unix(0, 0).UTC().Format(time.RFC3339)
	}
	return fallback.UTC().Format(time.RFC3339)
}

func nonEmpty(v, fallback string) string {
	if s := strings.TrimSpace(v); s != "" {
		return s
	}
	return fallback
}
