package fleet

import (
	"context"
	"os"
	"strings"

	"github.com/hugo-ai/hugo/api/gen"
)

const (
	// ServiceComputerImage is the canonical corpus row service name for the
	// stamped HuGo Computer sandbox image (docs/spec/VERSIONING.md, S21).
	ServiceComputerImage = "computer-image"

	// ServicePluginsBundle is the canonical corpus row service name for the
	// stamped HuGo first-party plugins bundle (docs/spec/VERSIONING.md, S21).
	ServicePluginsBundle = "plugins-bundle"
)

// CorpusConfig configures ManifestCorpusProvider. All fields are optional and
// default to the responding process's stamped buildinfo identity.
type CorpusConfig struct {
	ServiceName       string
	BuildIdentityFunc func() BuildIdentity
	Getenv            func(string) string
}

// ManifestCorpusProvider supplies in-process corpus rows (`computer-image` and
// `plugins-bundle`) stamped from release buildinfo with optional environment
// overrides (`HUGO_COMPUTER_IMAGE_*`, `HUGO_PLUGINS_BUNDLE_*`).
//
// Closes G-102 so GET /api/v1/healthz?all=true emits version-matched corpus
// rows in compose, Helm, and GCP deployments without requiring external HTTP
// probes or source-tree mounts in distroless containers.
type ManifestCorpusProvider struct {
	serviceName string
	idFn        func() BuildIdentity
	getenv      func(string) string
}

// NewManifestCorpusProvider constructs the production CorpusProvider.
func NewManifestCorpusProvider(cfg CorpusConfig) *ManifestCorpusProvider {
	svc := strings.TrimSpace(cfg.ServiceName)
	if svc == "" {
		svc = ServiceCloudAPI
	}
	idFn := cfg.BuildIdentityFunc
	if idFn == nil {
		idFn = func() BuildIdentity {
			return CurrentBuildIdentity(svc)
		}
	}
	getenv := cfg.Getenv
	if getenv == nil {
		getenv = os.Getenv
	}
	return &ManifestCorpusProvider{
		serviceName: svc,
		idFn:        idFn,
		getenv:      getenv,
	}
}

// CorpusRows emits the `computer-image` and `plugins-bundle` corpus rows
// aligned with the stamped release build identity.
func (p *ManifestCorpusProvider) CorpusRows(_ context.Context, refShort string) ([]gen.FleetServiceRow, error) {
	id := p.idFn()
	fallbackShort := firstNonEmpty(strings.TrimSpace(id.ShortHash), strings.TrimSpace(refShort), "dev")
	fallbackHash := firstNonEmpty(strings.TrimSpace(id.Hash), fallbackShort)
	fallbackVersion := firstNonEmpty(strings.TrimSpace(id.Version), "0.0.0.0.dev")
	fallbackBase := strings.TrimSpace(id.BaseVersion)
	fallbackBuild := strings.TrimSpace(id.Build)
	fallbackDate := strings.TrimSpace(id.BuildDate)

	explicitComputerVersion := strings.TrimSpace(p.getenv("HUGO_COMPUTER_IMAGE_VERSION"))
	computerVersion := firstNonEmpty(explicitComputerVersion, fallbackVersion)
	explicitComputerHash := strings.TrimSpace(p.getenv("HUGO_COMPUTER_IMAGE_HASH"))
	computerHash := firstNonEmpty(explicitComputerHash, versionEmbeddedHash(explicitComputerVersion), fallbackHash)
	computerShort := resolveCorpusShortHash(
		strings.TrimSpace(p.getenv("HUGO_COMPUTER_IMAGE_SHORT_HASH")),
		explicitComputerVersion,
		explicitComputerHash,
		computerVersion,
		computerHash,
		fallbackShort,
	)
	computerDate := firstNonEmpty(strings.TrimSpace(p.getenv("HUGO_COMPUTER_IMAGE_BUILT_AT")), fallbackDate)
	computerBase, computerBuild := parseVersionParts(computerVersion, fallbackBase, fallbackBuild)

	explicitPluginsVersion := strings.TrimSpace(p.getenv("HUGO_PLUGINS_BUNDLE_VERSION"))
	pluginsVersion := firstNonEmpty(explicitPluginsVersion, fallbackVersion)
	explicitPluginsHash := strings.TrimSpace(p.getenv("HUGO_PLUGINS_BUNDLE_HASH"))
	pluginsHash := firstNonEmpty(explicitPluginsHash, versionEmbeddedHash(explicitPluginsVersion), fallbackHash)
	pluginsShort := resolveCorpusShortHash(
		strings.TrimSpace(p.getenv("HUGO_PLUGINS_BUNDLE_SHORT_HASH")),
		explicitPluginsVersion,
		explicitPluginsHash,
		pluginsVersion,
		pluginsHash,
		fallbackShort,
	)
	pluginsDate := firstNonEmpty(strings.TrimSpace(p.getenv("HUGO_PLUGINS_BUNDLE_BUILT_AT")), fallbackDate)
	pluginsBase, pluginsBuild := parseVersionParts(pluginsVersion, fallbackBase, fallbackBuild)

	return []gen.FleetServiceRow{
		{
			Service:     ServiceComputerImage,
			Program:     "hugo-computer",
			Module:      "images/computer",
			Kind:        KindCorpus,
			Status:      StatusOK,
			Version:     computerVersion,
			BaseVersion: strPtrIfNotEmpty(computerBase),
			Build:       strPtrIfNotEmpty(computerBuild),
			Hash:        strPtrIfNotEmpty(computerHash),
			ShortHash:   strPtrIfNotEmpty(computerShort),
			BuildDate:   strPtrIfNotEmpty(computerDate),
		},
		{
			Service:     ServicePluginsBundle,
			Program:     "hugo-plugins",
			Module:      "plugins",
			Kind:        KindCorpus,
			Status:      StatusOK,
			Version:     pluginsVersion,
			BaseVersion: strPtrIfNotEmpty(pluginsBase),
			Build:       strPtrIfNotEmpty(pluginsBuild),
			Hash:        strPtrIfNotEmpty(pluginsHash),
			ShortHash:   strPtrIfNotEmpty(pluginsShort),
			BuildDate:   strPtrIfNotEmpty(pluginsDate),
		},
	}, nil
}

// SkillsBundleVersion resolves the stamped skills bundle version for
// FleetReport.SkillsBundleVersion (overrideable via HUGO_SKILLS_BUNDLE_VERSION).
func (p *ManifestCorpusProvider) SkillsBundleVersion(_ context.Context) (string, error) {
	if explicit := strings.TrimSpace(p.getenv("HUGO_SKILLS_BUNDLE_VERSION")); explicit != "" {
		return explicit, nil
	}
	id := p.idFn()
	return strings.TrimSpace(id.Version), nil
}

func resolveCorpusShortHash(explicitShort, explicitVersion, explicitHash, version, fullHash, fallback string) string {
	if explicitShort != "" {
		return explicitShort
	}
	if explicitHash != "" {
		if short := shortHexFromHash(explicitHash); short != "" {
			return short
		}
	}
	if explicitVersion != "" {
		if parts := strings.Split(strings.TrimSpace(explicitVersion), "."); len(parts) == 5 {
			if candidate := strings.TrimSpace(parts[4]); candidate != "" {
				return candidate
			}
		}
	}
	if parts := strings.Split(strings.TrimSpace(version), "."); len(parts) == 5 {
		if candidate := strings.TrimSpace(parts[4]); candidate != "" {
			return candidate
		}
	}
	if short := shortHexFromHash(fullHash); short != "" {
		return short
	}
	return fallback
}

func versionEmbeddedHash(version string) string {
	if parts := strings.Split(strings.TrimSpace(version), "."); len(parts) == 5 {
		return strings.TrimSpace(parts[4])
	}
	return ""
}

func shortHexFromHash(raw string) string {
	cleaned := strings.TrimPrefix(strings.TrimSpace(raw), "sha256:")
	if len(cleaned) >= 9 && isHexString(cleaned[:9]) {
		return strings.ToLower(cleaned[:9])
	}
	if len(cleaned) >= 7 && isHexString(cleaned) {
		return strings.ToLower(cleaned)
	}
	return ""
}

func parseVersionParts(version, fallbackBase, fallbackBuild string) (base, build string) {
	parts := strings.Split(strings.TrimSpace(version), ".")
	if len(parts) == 5 {
		return strings.Join(parts[:3], "."), parts[3]
	}
	return fallbackBase, fallbackBuild
}

func isHexString(s string) bool {
	if s == "" {
		return false
	}
	for i := 0; i < len(s); i++ {
		c := s[i]
		if !((c >= '0' && c <= '9') || (c >= 'a' && c <= 'f') || (c >= 'A' && c <= 'F')) {
			return false
		}
	}
	return true
}
