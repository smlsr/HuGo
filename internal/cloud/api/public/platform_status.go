package public

import (
	"context"
	"encoding/json"
	"log/slog"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/hugo-ai/hugo/api/gen"
	"github.com/hugo-ai/hugo/internal/buildinfo"
	"github.com/hugo-ai/hugo/internal/cloud/app"
	"github.com/hugo-ai/hugo/internal/cloud/fleet"
	"github.com/hugo-ai/hugo/pkg/ports"
)

const (
	// DefaultPublicPortalURL is the default primary HUGO Cloud portal origin.
	DefaultPublicPortalURL = "https://hugoai.smldev.net"

	// DefaultPublicDownloadsBaseURL is the default public downloads CDN base URL.
	DefaultPublicDownloadsBaseURL = "https://downloads.hugoai.smldev.net"

	// PlatformStatusSchemaVersion is the current public platform-status schema version.
	PlatformStatusSchemaVersion = 1

	// PlatformStatusCacheControl is the public Cache-Control header on platform-status.
	PlatformStatusCacheControl = "public, max-age=30, stale-while-revalidate=60"

	// PublicOpenAPICacheControl is the public Cache-Control header on external OpenAPI docs.
	PublicOpenAPICacheControl = "public, max-age=60"

	// PrivateOpenAPICacheControl is the Cache-Control header on private OpenAPI docs.
	PrivateOpenAPICacheControl = "private, no-store"
)

// ConnectedAgentsProvider optionally returns aggregate connected host daemon
// and companion counts (never identifiers, hostnames, emails, or tenant IDs).
type ConnectedAgentsProvider func(ctx context.Context) (hostsOnline, companionsOnline, windowSeconds int, err error)

// HandlerConfig configures the public platform-status and OpenAPI handlers.
type HandlerConfig struct {
	Prober               *fleet.Prober
	Registry             *fleet.Registry
	Enforcer             app.Enforcer
	PortalURL            string
	DownloadsBaseURL     string
	ReleasesManifestPath string
	ServiceName          string
	BuildIdentityFunc    func() fleet.BuildIdentity
	ConnectedAgents      ConnectedAgentsProvider
	Clock                ports.Clock
	Logger               *slog.Logger
}

// Handler serves GET /api/v1/public/platform-status,
// GET /api/v1/public/openapi.{json,yaml}, and GET /api/v1/openapi.{json,yaml}.
type Handler struct {
	prober               *fleet.Prober
	registry             *fleet.Registry
	enforcer             app.Enforcer
	portalURL            string
	downloadsBaseURL     string
	releasesManifestPath string
	serviceName          string
	buildIdentityFunc    func() fleet.BuildIdentity
	connectedAgents      ConnectedAgentsProvider
	clock                ports.Clock
	logger               *slog.Logger
}

// NewHandler constructs a Handler for public status and OpenAPI endpoints.
func NewHandler(cfg HandlerConfig) *Handler {
	serviceName := strings.TrimSpace(cfg.ServiceName)
	if serviceName == "" {
		serviceName = fleet.ServiceCloudAPI
	}
	portalURL := strings.TrimRight(nonEmpty(cfg.PortalURL, DefaultPublicPortalURL), "/")
	downloadsURL := strings.TrimRight(nonEmpty(cfg.DownloadsBaseURL, DefaultPublicDownloadsBaseURL), "/")
	clk := cfg.Clock
	if clk == nil {
		clk = ports.RealClock{}
	}
	idFn := cfg.BuildIdentityFunc
	if idFn == nil {
		idFn = func() fleet.BuildIdentity {
			return fleet.CurrentBuildIdentity(serviceName)
		}
	}
	return &Handler{
		prober:               cfg.Prober,
		registry:             cfg.Registry,
		enforcer:             cfg.Enforcer,
		portalURL:            portalURL,
		downloadsBaseURL:     downloadsURL,
		releasesManifestPath: strings.TrimSpace(cfg.ReleasesManifestPath),
		serviceName:          serviceName,
		buildIdentityFunc:    idFn,
		connectedAgents:      cfg.ConnectedAgents,
		clock:                clk,
		logger:               cfg.Logger,
	}
}

// GetPublicPlatformStatus serves GET /api/v1/public/platform-status.
// It always responds HTTP 200 OK with zero PII, zero secrets, and zero internal
// hostnames or error strings, even when downstream services are degraded or down.
func (h *Handler) GetPublicPlatformStatus(w http.ResponseWriter, r *http.Request) {
	now := h.clock.Now().UTC()
	id := h.buildIdentityFunc()

	h.writeVersionHeaders(w, id)
	w.Header().Set("Cache-Control", PlatformStatusCacheControl)
	w.Header().Set("Content-Type", "application/json; charset=utf-8")

	manifest := h.loadManifestWithFallback(id, now)
	cloudStatus := h.buildCloudStatus(r.Context(), id, manifest.Corpus, now)

	payload := gen.PublicPlatformStatus{
		SchemaVersion: PlatformStatusSchemaVersion,
		GeneratedAt:   now,
		Links: gen.PublicPlatformLinks{
			PortalUrl:     h.portalURL,
			LoginUrl:      h.portalURL + "/login",
			SignupUrl:     h.portalURL + "/signup",
			StatusPageUrl: h.portalURL + "/health",
		},
		Cloud:     cloudStatus,
		Clients:   manifest.Clients,
		Changelog: manifest.Changelog,
	}

	body, err := json.Marshal(payload)
	if err != nil {
		// Guaranteed fallback so the endpoint still honors the 200 contract.
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"schemaVersion":1,"cloud":{"status":"outage"}}`))
		return
	}
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(body)
}

func (h *Handler) writeVersionHeaders(w http.ResponseWriter, id fleet.BuildIdentity) {
	buildinfo.WriteHealthHeader(w)
	if v := strings.TrimSpace(id.Version); v != "" {
		w.Header().Set("X-Hugo-Version", v)
	}
	if c := strings.TrimSpace(id.ShortHash); c != "" {
		w.Header().Set("X-Hugo-Commit", c)
	}
}

func (h *Handler) loadManifestWithFallback(id fleet.BuildIdentity, now time.Time) StampedManifest {
	m, err := LoadStampedManifest(h.releasesManifestPath, id, h.portalURL, h.downloadsBaseURL, now)
	if err == nil {
		return m
	}
	if h.logger != nil {
		h.logger.Warn("public.releases_manifest_fallback", slog.String("outcome", "fallback_embedded"))
	}
	embedded, embedErr := LoadStampedManifest("", id, h.portalURL, h.downloadsBaseURL, now)
	if embedErr == nil {
		return embedded
	}
	return StampedManifest{
		Corpus: gen.PublicCorpusInfo{
			ComputerImageVersion: nonEmpty(id.Version, "0.0.0.0.dev"),
			PluginsBundleHash:    nonEmpty(id.ShortHash, "dev"),
			SchemaVersion:        "unknown",
			BuiltAt:              normalizeTimestamp(id.BuildDate, now),
		},
		Changelog: []gen.PublicChangelogEntry{},
	}
}

func (h *Handler) buildCloudStatus(ctx context.Context, id fleet.BuildIdentity, corpusDefaults gen.PublicCorpusInfo, now time.Time) gen.PublicCloudStatus {
	builtAt := normalizeTimestamp(id.BuildDate, now)
	base := gen.PublicCloudStatus{
		Status:          gen.PublicCloudOverallStatusOutage,
		AllUp:           false,
		AllVersionMatch: false,
		Version:         nonEmpty(id.Version, "0.0.0.0.dev"),
		BaseVersion:     nonEmpty(id.BaseVersion, "0.0.0"),
		Build:           nonEmpty(id.Build, "0"),
		ShortHash:       nonEmpty(id.ShortHash, "dev"),
		BuiltAt:         builtAt,
		ProbedSummary:   gen.PublicProbedSummary{},
		Corpus:          corpusDefaults,
		Services:        []gen.PublicServiceStatus{},
		ConnectedAgentsSummary: gen.PublicConnectedAgentsSummary{
			HostsOnline:            0,
			CompanionsOnline:       0,
			HeartbeatWindowSeconds: int(fleet.DefaultHeartbeatFreshness.Seconds()),
		},
	}

	if h.prober == nil {
		base.ConnectedAgentsSummary = h.resolveConnectedAgents(ctx, nil)
		return base
	}

	report, err := h.prober.ProbeAll(ctx)
	if err != nil || report == nil {
		base.ConnectedAgentsSummary = h.resolveConnectedAgents(ctx, nil)
		return base
	}

	// Keep cloud version metadata synchronized with the probed API gateway identity.
	if v := strings.TrimSpace(report.Version); v != "" {
		base.Version = v
	}
	if report.BaseVersion != nil && strings.TrimSpace(*report.BaseVersion) != "" {
		base.BaseVersion = strings.TrimSpace(*report.BaseVersion)
	}
	if report.Build != nil && strings.TrimSpace(*report.Build) != "" {
		base.Build = strings.TrimSpace(*report.Build)
	}
	if report.ShortHash != nil && strings.TrimSpace(*report.ShortHash) != "" {
		base.ShortHash = strings.TrimSpace(*report.ShortHash)
	}
	if report.BuildDate != nil {
		base.BuiltAt = normalizeTimestamp(*report.BuildDate, now)
	}
	if report.SchemaVersion != nil && strings.TrimSpace(*report.SchemaVersion) != "" {
		base.Corpus.SchemaVersion = strings.TrimSpace(*report.SchemaVersion)
	}
	if base.Corpus.BuiltAt == "" {
		base.Corpus.BuiltAt = base.BuiltAt
	}

	requiredSet := map[string]bool{}
	if h.registry != nil {
		requiredSet = h.registry.RequiredSet()
	}

	// Map probed services ONLY (never report.Runnerd heartbeat agents, per D-V6).
	services := make([]gen.PublicServiceStatus, 0, len(report.Services))
	var summary gen.PublicProbedSummary
	requiredDown := 0
	allUp := len(report.Services) > 0
	allVersionMatch := len(report.Services) > 0

	for _, row := range report.Services {
		optional := false
		if len(requiredSet) > 0 {
			optional = !requiredSet[row.Service]
		}
		svcStatus := mapServiceStatus(row.Status)
		parity := gen.Drift
		if row.VersionMatch {
			parity = gen.Synced
		}

		latency := 0
		if row.LatencyMs != nil && *row.LatencyMs > 0 {
			latency = *row.LatencyMs
		}
		var uptime int64
		if row.UptimeSec != nil {
			if parsed, pErr := strconv.ParseInt(strings.TrimSpace(*row.UptimeSec), 10, 64); pErr == nil && parsed > 0 {
				uptime = parsed
			}
		}

		services = append(services, gen.PublicServiceStatus{
			Id:            row.Service,
			DisplayName:   displayNameForService(row.Service),
			Area:          nonEmpty(row.Program, "Platform"),
			Role:          nonEmpty(row.Kind, "service"),
			Optional:      optional,
			Status:        svcStatus,
			Version:       nonEmpty(row.Version, "unknown"),
			Parity:        parity,
			LatencyMs:     latency,
			UptimeSeconds: uptime,
		})

		summary.Total++
		switch svcStatus {
		case gen.PublicServiceHealthStatusOperational:
			summary.Up++
		case gen.PublicServiceHealthStatusDegraded:
			summary.Degraded++
			allUp = false
		default:
			summary.Down++
			allUp = false
			if !optional {
				requiredDown++
			}
		}
		if parity == gen.Synced {
			summary.VersionMatched++
		} else {
			allVersionMatch = false
		}
	}

	overall := gen.PublicCloudOverallStatusOperational
	switch {
	case summary.Total == 0 || requiredDown > 0:
		overall = gen.PublicCloudOverallStatusOutage
	case summary.Degraded > 0 || summary.Down > 0 || !allVersionMatch || !allUp:
		overall = gen.PublicCloudOverallStatusDegraded
	}

	base.Status = overall
	base.AllUp = allUp
	base.AllVersionMatch = allVersionMatch
	base.ProbedSummary = summary
	base.Services = services
	base.ConnectedAgentsSummary = h.resolveConnectedAgents(ctx, report.Runnerd)
	return base
}

func (h *Handler) resolveConnectedAgents(ctx context.Context, runnerd []gen.FleetServiceRow) gen.PublicConnectedAgentsSummary {
	defaultWindow := int(fleet.DefaultHeartbeatFreshness.Seconds())
	if h.connectedAgents != nil {
		hosts, companions, win, err := h.connectedAgents(ctx)
		if err == nil {
			if hosts < 0 {
				hosts = 0
			}
			if companions < 0 {
				companions = 0
			}
			if win <= 0 {
				win = defaultWindow
			}
			return gen.PublicConnectedAgentsSummary{
				HostsOnline:            hosts,
				CompanionsOnline:       companions,
				HeartbeatWindowSeconds: win,
			}
		}
		return gen.PublicConnectedAgentsSummary{
			HostsOnline:            0,
			CompanionsOnline:       0,
			HeartbeatWindowSeconds: defaultWindow,
		}
	}

	hosts, companions := 0, 0
	for _, row := range runnerd {
		if !strings.EqualFold(strings.TrimSpace(row.Status), fleet.StatusOK) {
			continue
		}
		svcLower := strings.ToLower(strings.TrimSpace(row.Service))
		modLower := strings.ToLower(strings.TrimSpace(row.Module))
		if strings.Contains(svcLower, "boxd") || strings.Contains(svcLower, "companion") || strings.Contains(modLower, "box") || strings.Contains(modLower, "companion") {
			companions++
		} else {
			hosts++
		}
	}
	return gen.PublicConnectedAgentsSummary{
		HostsOnline:            hosts,
		CompanionsOnline:       companions,
		HeartbeatWindowSeconds: defaultWindow,
	}
}

func mapServiceStatus(raw string) gen.PublicServiceHealthStatus {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case fleet.StatusOK, "operational":
		return gen.PublicServiceHealthStatusOperational
	case fleet.StatusDegraded:
		return gen.PublicServiceHealthStatusDegraded
	default:
		return gen.PublicServiceHealthStatusDown
	}
}

func displayNameForService(id string) string {
	switch strings.TrimSpace(id) {
	case fleet.ServiceCloudAPI:
		return "Cloud API"
	case fleet.ServiceCloudHub:
		return "Tunnel Hub"
	case fleet.ServiceCloudScheduler:
		return "Job Scheduler"
	case fleet.ServiceCloudWorker:
		return "Background Worker"
	case fleet.ServiceWeb:
		return "Web Portal"
	case fleet.ServiceBifrost:
		return "AI Inference Gateway"
	case fleet.ServiceOTelCollector:
		return "Telemetry Collector"
	case fleet.ServiceBoxd:
		return "Sandbox Companion"
	case fleet.ServiceFakes:
		return "Test Doubles"
	default:
		trimmed := strings.TrimPrefix(strings.TrimSpace(id), "hugo-")
		if trimmed == "" {
			return "Service"
		}
		parts := strings.Split(trimmed, "-")
		for i, p := range parts {
			if len(p) > 0 {
				parts[i] = strings.ToUpper(p[:1]) + p[1:]
			}
		}
		return strings.Join(parts, " ")
	}
}
