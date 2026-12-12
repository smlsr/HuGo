// Package fleet implements the HUGO fleet target registry, concurrent /healthz
// prober with 5s singleflight caching, version parity/rollup computation, and
// the unauthenticated GET /api/v1/healthz HTTP handler per VERSIONING.md V4/V8.4.
package fleet

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"net/url"
	"strings"
)

// Target kinds matching docs/spec/VERSIONING.md V4 and FleetServiceRow.kind.
const (
	KindGateway = "gateway"
	KindWorker  = "worker"
	KindEngine  = "engine"
	KindAgent   = "agent"
	KindCorpus  = "corpus"
)

// Canonical fleet service names (docs/spec/VERSIONING.md V4).
const (
	ServiceCloudAPI       = "hugo-cloud-api"
	ServiceCloudHub       = "hugo-cloud-hub"
	ServiceCloudScheduler = "hugo-cloud-scheduler"
	ServiceCloudWorker    = "hugo-cloud-worker"
	ServiceWeb            = "hugo-web"
	ServiceBifrost        = "hugo-bifrost"
	ServiceOTelCollector  = "hugo-otel-collector"
	ServiceFakes          = "hugo-fakes"
	ServiceBoxd           = "hugo-boxd"
)

// ErrInvalidFleetEndpoints is returned when FLEET_ENDPOINTS (fleet.endpoints)
// is malformed JSON or contains an invalid or credential-bearing URL. Its text
// is fixed so mistyped secrets in configuration are never echoed.
var ErrInvalidFleetEndpoints = errors.New(`fleet.endpoints: invalid JSON object of {"service": "http(s)://host[:port]"} URLs`)

// Target describes one registered service in the ordered fleet target registry.
type Target struct {
	Service     string
	Program     string
	Module      string
	Kind        string
	Endpoint    string
	Optional    bool
	NonProdOnly bool
	Self        bool
}

// RegistryConfig configures the ordered fleet target registry.
type RegistryConfig struct {
	// Env is the deployment environment (e.g. "local", "dev", "staging", "prod").
	// NonProdOnly targets (such as hugo-fakes) are omitted in prod/production.
	Env string

	// SelfService overrides the service name for the in-process API gateway row.
	// Defaults to "hugo-cloud-api".
	SelfService string

	// BifrostURL supplies the default endpoint for hugo-bifrost when not
	// overridden by EndpointsRaw or EndpointOverrides.
	BifrostURL string

	// EndpointsRaw is the raw JSON string from FLEET_ENDPOINTS (fleet.endpoints).
	EndpointsRaw string

	// EndpointOverrides applies programmatic per-service base URL overrides on
	// top of EndpointsRaw (primarily for tests and custom wiring).
	EndpointOverrides map[string]string
}

// Registry holds the resolved, ordered fleet targets for an API instance.
type Registry struct {
	self    Target
	targets []Target
}

func defaultTargets(selfService, bifrostURL string) []Target {
	if strings.TrimSpace(selfService) == "" {
		selfService = ServiceCloudAPI
	}
	if strings.TrimSpace(bifrostURL) == "" {
		bifrostURL = "http://hugo-bifrost:8080"
	}
	return []Target{
		{
			Service:  selfService,
			Program:  "Platform",
			Module:   "API",
			Kind:     KindGateway,
			Optional: false,
			Self:     true,
		},
		{
			Service:  ServiceCloudHub,
			Program:  "Platform",
			Module:   "TUNNEL",
			Kind:     KindWorker,
			Endpoint: "http://hugo-cloud-hub:8080",
			Optional: false,
		},
		{
			Service:  ServiceCloudScheduler,
			Program:  "Platform",
			Module:   "SCHEDULER",
			Kind:     KindWorker,
			Endpoint: "http://hugo-cloud-scheduler:8080",
			Optional: false,
		},
		{
			Service:  ServiceCloudWorker,
			Program:  "Platform",
			Module:   "WORKER",
			Kind:     KindWorker,
			Endpoint: "http://hugo-cloud-worker:8080",
			Optional: false,
		},
		{
			Service:  ServiceWeb,
			Program:  "Clients",
			Module:   "WEB",
			Kind:     KindGateway,
			Endpoint: "http://hugo-web:8080",
			Optional: false,
		},
		{
			Service:  ServiceBifrost,
			Program:  "AI",
			Module:   "GATEWAY",
			Kind:     KindEngine,
			Endpoint: bifrostURL,
			Optional: false,
		},
		{
			Service:  ServiceOTelCollector,
			Program:  "Platform",
			Module:   "TELEMETRY",
			Kind:     KindWorker,
			Endpoint: "http://hugo-otel-collector:8080",
			Optional: true,
		},
		{
			Service:     ServiceFakes,
			Program:     "Test",
			Module:      "FAKES",
			Kind:        KindWorker,
			Endpoint:    "http://hugo-fakes:8080",
			Optional:    true,
			NonProdOnly: true,
		},
		{
			Service:  ServiceBoxd,
			Program:  "Computer",
			Module:   "BOX",
			Kind:     KindAgent,
			Endpoint: "",
			Optional: true,
		},
	}
}

// NewRegistry builds the ordered fleet target registry per VERSIONING.md V4,
// applying FLEET_ENDPOINTS (fleet.endpoints) overrides and environment filters.
func NewRegistry(cfg RegistryConfig) (*Registry, error) {
	parsed, err := ParseEndpointOverrides(cfg.EndpointsRaw)
	if err != nil {
		return nil, err
	}

	overrides := make(map[string]string, len(parsed)+len(cfg.EndpointOverrides))
	for k, v := range parsed {
		overrides[k] = v
	}
	for rawKey, rawVal := range cfg.EndpointOverrides {
		key := strings.TrimSpace(rawKey)
		if key == "" {
			return nil, ErrInvalidFleetEndpoints
		}
		trimmed := strings.TrimSpace(rawVal)
		if trimmed == "" {
			overrides[key] = ""
			continue
		}
		cleanURL, err := ValidateEndpointURL(trimmed)
		if err != nil {
			return nil, ErrInvalidFleetEndpoints
		}
		overrides[key] = cleanURL
	}

	bifrostDefault := strings.TrimSpace(cfg.BifrostURL)
	if bifrostDefault != "" {
		if _, hasOverride := overrides[ServiceBifrost]; !hasOverride {
			cleanBifrost, err := ValidateEndpointURL(bifrostDefault)
			if err != nil {
				return nil, ErrInvalidFleetEndpoints
			}
			bifrostDefault = cleanBifrost
		}
	}

	prod := isProdEnv(cfg.Env)
	defaults := defaultTargets(cfg.SelfService, bifrostDefault)

	resolved := make([]Target, 0, len(defaults))
	var self Target
	for _, t := range defaults {
		if prod && t.NonProdOnly {
			continue
		}
		if t.Self {
			self = t
			resolved = append(resolved, t)
			continue
		}
		if override, ok := overrides[t.Service]; ok {
			t.Endpoint = override
		}
		if t.Endpoint == "" {
			if t.Optional {
				// Optional target with no configured endpoint counts as not deployed.
				continue
			}
			return nil, ErrInvalidFleetEndpoints
		}
		resolved = append(resolved, t)
	}

	return &Registry{
		self:    self,
		targets: resolved,
	}, nil
}

// NewCustomRegistry builds a Registry from an explicit ordered slice of targets.
// Primarily used by tests and custom topologies; every non-self target with a
// non-empty endpoint is validated via ValidateEndpointURL.
func NewCustomRegistry(targets []Target) (*Registry, error) {
	resolved := make([]Target, 0, len(targets))
	var self Target
	var hasSelf bool

	for _, t := range targets {
		t.Service = strings.TrimSpace(t.Service)
		if t.Service == "" {
			return nil, ErrInvalidFleetEndpoints
		}
		if t.Self {
			if hasSelf {
				return nil, ErrInvalidFleetEndpoints
			}
			t.Endpoint = ""
			self = t
			hasSelf = true
			resolved = append(resolved, t)
			continue
		}
		ep := strings.TrimSpace(t.Endpoint)
		if ep == "" {
			if t.Optional {
				continue
			}
			return nil, ErrInvalidFleetEndpoints
		}
		cleanURL, err := ValidateEndpointURL(ep)
		if err != nil {
			return nil, ErrInvalidFleetEndpoints
		}
		t.Endpoint = cleanURL
		resolved = append(resolved, t)
	}

	if !hasSelf {
		self = Target{
			Service:  ServiceCloudAPI,
			Program:  "Platform",
			Module:   "API",
			Kind:     KindGateway,
			Optional: false,
			Self:     true,
		}
	}

	return &Registry{
		self:    self,
		targets: resolved,
	}, nil
}

// Targets returns a defensive copy of the ordered fleet targets.
func (r *Registry) Targets() []Target {
	if r == nil {
		return nil
	}
	out := make([]Target, len(r.targets))
	copy(out, r.targets)
	return out
}

// SelfTarget returns the in-process API gateway target metadata.
func (r *Registry) SelfTarget() Target {
	if r == nil {
		return Target{
			Service: ServiceCloudAPI,
			Program: "Platform",
			Module:  "API",
			Kind:    KindGateway,
			Self:    true,
		}
	}
	return r.self
}

// RequiredSet returns a map of required (non-optional) service names in r.
func (r *Registry) RequiredSet() map[string]bool {
	req := make(map[string]bool)
	if r == nil {
		return req
	}
	for _, t := range r.targets {
		if !t.Optional {
			req[t.Service] = true
		}
	}
	return req
}

// ParseEndpointOverrides parses and validates FLEET_ENDPOINTS (fleet.endpoints),
// a JSON object mapping service name -> base HTTP(S) URL (or "" to omit an
// optional target). Errors return the fixed sentinel ErrInvalidFleetEndpoints.
func ParseEndpointOverrides(raw string) (map[string]string, error) {
	trimmed := bytes.TrimSpace([]byte(raw))
	if len(trimmed) == 0 {
		return nil, nil
	}
	if trimmed[0] != '{' {
		return nil, ErrInvalidFleetEndpoints
	}

	var rawMap map[string]string
	dec := json.NewDecoder(bytes.NewReader(trimmed))
	if err := dec.Decode(&rawMap); err != nil {
		return nil, ErrInvalidFleetEndpoints
	}
	// Anything after the object, including a stray `}` or `]` that Decode
	// reports as a syntax error rather than a value, makes the input invalid.
	var trailing any
	if err := dec.Decode(&trailing); !errors.Is(err, io.EOF) {
		return nil, ErrInvalidFleetEndpoints
	}

	out := make(map[string]string, len(rawMap))
	for rawKey, rawVal := range rawMap {
		key := strings.TrimSpace(rawKey)
		if key == "" {
			return nil, ErrInvalidFleetEndpoints
		}
		val := strings.TrimSpace(rawVal)
		if val == "" {
			out[key] = ""
			continue
		}
		clean, err := ValidateEndpointURL(val)
		if err != nil {
			return nil, ErrInvalidFleetEndpoints
		}
		out[key] = clean
	}
	return out, nil
}

// ValidateEndpointURL validates that rawURL is an http or https base URL with
// a non-empty host, no embedded credentials, and no query string or fragment.
func ValidateEndpointURL(rawURL string) (string, error) {
	trimmed := strings.TrimSpace(rawURL)
	if trimmed == "" || strings.ContainsAny(trimmed, " \t\r\n") {
		return "", ErrInvalidFleetEndpoints
	}
	u, err := url.Parse(trimmed)
	if err != nil {
		return "", ErrInvalidFleetEndpoints
	}
	scheme := strings.ToLower(u.Scheme)
	if scheme != "http" && scheme != "https" {
		return "", ErrInvalidFleetEndpoints
	}
	if u.Host == "" || u.Hostname() == "" {
		return "", ErrInvalidFleetEndpoints
	}
	if u.User != nil {
		return "", ErrInvalidFleetEndpoints
	}
	// A bare trailing "?" sets only ForceQuery; ProbeURL would then yield "?/healthz".
	if u.RawQuery != "" || u.ForceQuery || u.Fragment != "" || strings.Contains(trimmed, "#") {
		return "", ErrInvalidFleetEndpoints
	}
	u.Scheme = scheme
	u.Path = strings.TrimRight(u.Path, "/")
	u.RawPath = ""
	return u.String(), nil
}

// ProbeURL resolves the concrete /healthz probe URL for a validated endpoint.
func ProbeURL(endpoint string) string {
	ep := strings.TrimRight(strings.TrimSpace(endpoint), "/")
	if strings.HasSuffix(ep, "/healthz") {
		return ep
	}
	return ep + "/healthz"
}

func isProdEnv(env string) bool {
	switch strings.ToLower(strings.TrimSpace(env)) {
	case "prod", "production":
		return true
	default:
		return false
	}
}
