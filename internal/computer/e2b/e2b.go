// Package e2b implements ports.Provider and ports.ProviderLister for E2B
// sandboxes over the E2B Sandboxes REST API.
//
// Sandboxes boot a custom E2B template built from images/computer/Dockerfile
// running hugo-boxd on port 7718. No SDK-level retries are performed so a
// retried Create whose first attempt succeeded can never leak a sandbox.
// HTTP 429 responses map directly to ErrRateLimited (ports.ErrProviderRateLimited)
// carrying any Retry-After delay so callers such as internal/computer/lifecycle
// defer idle sleep instead of failing the computer.
package e2b

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"math"
	"net"
	"net/http"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/hugo-ai/hugo/internal/telemetry"
	"github.com/hugo-ai/hugo/pkg/ports"
	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/codes"
	"go.opentelemetry.io/otel/propagation"
	"go.opentelemetry.io/otel/trace"
)

const (
	// ProviderID is the stable ports.Provider identifier for E2B sandboxes.
	ProviderID = "e2b"

	// DefaultBaseURL is the production E2B Sandboxes REST API base URL.
	DefaultBaseURL = "https://api.e2b.app"

	// DefaultTemplateID is the custom E2B template built from images/computer/Dockerfile.
	DefaultTemplateID = "hugo-computer"

	// DefaultSandboxDomain is the fallback public domain for E2B port-host URLs.
	DefaultSandboxDomain = "e2b.app"

	// DefaultBoxPort is the TCP port where hugo-boxd serves /box inside each sandbox.
	DefaultBoxPort = 7718

	// DefaultTimeout is the default sandbox lifetime refreshed by keepalive during runs.
	DefaultTimeout = 3600 * time.Second

	// DefaultHTTPTimeout bounds individual E2B REST API requests.
	DefaultHTTPTimeout = 30 * time.Second

	maxResponseBodyBytes = 4 << 20
	maxErrorBodyBytes    = 4096
	logEventName         = "box.prov_e2b"
	tracerName           = "hugo.computer.e2b"
	apiKeyHeader         = "X-API-Key"
)

var (
	// ErrRateLimited aliases ports.ErrProviderRateLimited so errors.Is matches
	// both e2b.ErrRateLimited and ports.ErrProviderRateLimited.
	ErrRateLimited = ports.ErrProviderRateLimited

	// ErrAuthFailed indicates that the E2B API rejected credentials (HTTP 401/403)
	// or that a configured APIKeyRef could not be resolved.
	ErrAuthFailed = errors.New("e2b: authentication failed")
)

// RateLimitError wraps ErrRateLimited (ports.ErrProviderRateLimited) and
// carries any Retry-After backoff reported by the E2B API.
type RateLimitError struct {
	RetryAfter time.Duration
	Message    string
}

// Error implements error without leaking credentials or secrets.
func (e *RateLimitError) Error() string {
	switch {
	case e.RetryAfter > 0 && e.Message != "":
		return fmt.Sprintf("%s (retry after %s): %s", ErrRateLimited.Error(), e.RetryAfter, e.Message)
	case e.RetryAfter > 0:
		return fmt.Sprintf("%s (retry after %s)", ErrRateLimited.Error(), e.RetryAfter)
	case e.Message != "":
		return fmt.Sprintf("%s: %s", ErrRateLimited.Error(), e.Message)
	default:
		return ErrRateLimited.Error()
	}
}

// Unwrap allows errors.Is(err, e2b.ErrRateLimited) and
// errors.Is(err, ports.ErrProviderRateLimited) to match RateLimitError.
func (e *RateLimitError) Unwrap() error {
	return ErrRateLimited
}

type idempotencyKeyCtxKey struct{}

// WithIdempotencyKey attaches an explicit Idempotency-Key header value for Create.
func WithIdempotencyKey(ctx context.Context, key string) context.Context {
	return context.WithValue(ctx, idempotencyKeyCtxKey{}, strings.TrimSpace(key))
}

func idempotencyKeyFromContext(ctx context.Context) string {
	if ctx == nil {
		return ""
	}
	v, _ := ctx.Value(idempotencyKeyCtxKey{}).(string)
	return strings.TrimSpace(v)
}

// Config configures an E2B sandboxes Provider.
type Config struct {
	// APIKey supplies the E2B API key directly (sent in X-API-Key). Never logged.
	APIKey string

	// APIKeyRef optionally references a secret in Secrets (e.g. "env:E2B_API_KEY")
	// resolved when APIKey is empty.
	APIKeyRef string

	// Secrets resolves APIKeyRef when APIKey is empty.
	Secrets ports.Secrets

	// BaseURL overrides the E2B REST API base URL (defaults to DefaultBaseURL).
	// Query parameters (for example "?ratelimit=1" on hugo-fakes) are preserved.
	BaseURL string

	// TemplateID overrides the custom E2B template built from the computer image
	// (defaults to DefaultTemplateID).
	TemplateID string

	// SizeTemplates optionally maps hardware sizes to size-specific E2B template IDs.
	SizeTemplates map[ports.ComputerSize]string

	// SandboxDomain overrides the fallback domain used when the API omits
	// domain and portHostFormat (defaults to DefaultSandboxDomain).
	SandboxDomain string

	// BoxPort overrides the hugo-boxd port inside sandboxes (defaults to DefaultBoxPort).
	BoxPort int

	// Timeout overrides the initial/resumed sandbox lifetime (defaults to DefaultTimeout).
	Timeout time.Duration

	// InsecureWS forces ws:// instead of wss:// for non-loopback endpoints (local testing only).
	InsecureWS bool

	// HTTPClient optionally overrides the HTTP client. No SDK-level retries are performed.
	HTTPClient *http.Client

	// Clock overrides time.Now for HTTP-date Retry-After parsing (defaults to ports.RealClock{}).
	Clock ports.Clock

	// TracerProvider optionally overrides the OpenTelemetry TracerProvider.
	TracerProvider trace.TracerProvider

	// Logger receives structured box.prov_e2b events (defaults to a discard HUGO logger).
	Logger *slog.Logger
}

// Provider implements ports.Provider and ports.ProviderLister over the E2B
// Sandboxes REST API with zero SDK-level retries.
type Provider struct {
	apiKey        string
	apiKeyRef     string
	secrets       ports.Secrets
	baseURL       *url.URL
	templateID    string
	sizeTemplates map[ports.ComputerSize]string
	sandboxDomain string
	boxPort       int
	timeoutSec    int
	insecureWS    bool
	httpClient    *http.Client
	clock         ports.Clock
	tracer        trace.Tracer
	logger        *slog.Logger
}

var (
	_ ports.Provider       = (*Provider)(nil)
	_ ports.ProviderLister = (*Provider)(nil)
)

// New constructs an E2B sandboxes Provider from cfg.
func New(cfg Config) (*Provider, error) {
	rawBase := strings.TrimSpace(cfg.BaseURL)
	if rawBase == "" {
		rawBase = DefaultBaseURL
	}
	parsedBase, err := url.Parse(rawBase)
	if err != nil || (parsedBase.Scheme != "http" && parsedBase.Scheme != "https") || strings.TrimSpace(parsedBase.Host) == "" {
		return nil, fmt.Errorf("e2b: invalid base URL: %w", ports.ErrInvalidInput)
	}

	apiKey := strings.TrimSpace(cfg.APIKey)
	apiKeyRef := strings.TrimSpace(cfg.APIKeyRef)
	if apiKey == "" && apiKeyRef != "" && cfg.Secrets == nil {
		return nil, fmt.Errorf("e2b: secrets store is required when APIKeyRef is set: %w", ports.ErrInvalidInput)
	}

	templateID := strings.TrimSpace(cfg.TemplateID)
	if templateID == "" {
		templateID = DefaultTemplateID
	}

	var sizeTemplates map[ports.ComputerSize]string
	if len(cfg.SizeTemplates) > 0 {
		sizeTemplates = make(map[ports.ComputerSize]string, len(cfg.SizeTemplates))
		for k, v := range cfg.SizeTemplates {
			if trimmed := strings.TrimSpace(v); trimmed != "" {
				sizeTemplates[k] = trimmed
			}
		}
	}

	sandboxDomain := strings.TrimSpace(cfg.SandboxDomain)
	if sandboxDomain == "" {
		sandboxDomain = DefaultSandboxDomain
	}

	boxPort := cfg.BoxPort
	if boxPort == 0 {
		boxPort = DefaultBoxPort
	}
	if boxPort < 1 || boxPort > 65535 {
		return nil, fmt.Errorf("e2b: invalid box port %d: %w", boxPort, ports.ErrInvalidInput)
	}

	timeout := cfg.Timeout
	if timeout < 0 {
		return nil, fmt.Errorf("e2b: timeout must be non-negative: %w", ports.ErrInvalidInput)
	}
	if timeout == 0 {
		timeout = DefaultTimeout
	}
	timeoutSec := int(math.Ceil(timeout.Seconds()))
	if timeoutSec < 1 {
		timeoutSec = 1
	}

	var httpClient *http.Client
	if cfg.HTTPClient != nil {
		cp := *cfg.HTTPClient
		if cp.CheckRedirect == nil {
			cp.CheckRedirect = noRedirect
		}
		httpClient = &cp
	} else {
		httpClient = &http.Client{
			Timeout:       DefaultHTTPTimeout,
			CheckRedirect: noRedirect,
		}
	}

	clk := cfg.Clock
	if clk == nil {
		clk = ports.RealClock{}
	}

	tp := cfg.TracerProvider
	if tp == nil {
		tp = otel.GetTracerProvider()
	}

	logger := cfg.Logger
	if logger == nil {
		logger = telemetry.NewLogger(
			"hugo-boxd",
			telemetry.WithLogOutput(io.Discard),
			telemetry.WithDisableOTelLogBridge(),
		)
	}

	return &Provider{
		apiKey:        apiKey,
		apiKeyRef:     apiKeyRef,
		secrets:       cfg.Secrets,
		baseURL:       parsedBase,
		templateID:    templateID,
		sizeTemplates: sizeTemplates,
		sandboxDomain: sandboxDomain,
		boxPort:       boxPort,
		timeoutSec:    timeoutSec,
		insecureWS:    cfg.InsecureWS,
		httpClient:    httpClient,
		clock:         clk,
		tracer:        tp.Tracer(tracerName),
		logger:        logger,
	}, nil
}

func noRedirect(*http.Request, []*http.Request) error {
	return http.ErrUseLastResponse
}

// ID returns "e2b".
func (p *Provider) ID() string {
	return ProviderID
}

// Describe returns static metadata, credentials schema, sizes, regions, and capabilities.
func (p *Provider) Describe() ports.ProviderDescriptor {
	return ports.ProviderDescriptor{
		ID:    ProviderID,
		Label: "E2B Sandboxes",
		Credentials: []ports.ProviderCredentialField{
			{
				Key:         "E2B_API_KEY",
				Label:       "E2B API Key",
				Secret:      true,
				Required:    true,
				Placeholder: "e2b_...",
			},
		},
		Sizes: []ports.ComputerSize{
			ports.ComputerSizeSmall,
			ports.ComputerSizeStandard,
			ports.ComputerSizeLarge,
		},
		Regions: []string{"us-east", "us-west", "eu-west"},
		Capabilities: ports.Capabilities{
			Pause:             true,
			PersistentDisk:    true,
			BillsWhileRunning: true,
			Desktop:           true,
		},
	}
}

type createSandboxRequest struct {
	TemplateID string            `json:"templateID"`
	Timeout    int               `json:"timeout,omitempty"`
	Metadata   map[string]string `json:"metadata,omitempty"`
	EnvVars    map[string]string `json:"envVars,omitempty"`
}

type timeoutRequest struct {
	Timeout int `json:"timeout"`
}

type sandboxResponse struct {
	SandboxID      string            `json:"sandboxID"`
	TemplateID     string            `json:"templateID"`
	ClientID       string            `json:"clientID"`
	Alias          string            `json:"alias,omitempty"`
	State          string            `json:"state"`
	Metadata       map[string]string `json:"metadata,omitempty"`
	StartedAt      string            `json:"startedAt"`
	EndAt          string            `json:"endAt"`
	Domain         string            `json:"domain"`
	PortHostFormat string            `json:"portHostFormat"`
	ContainerID    string            `json:"containerID,omitempty"`
	HostPort       int               `json:"hostPort,omitempty"`
}

type errorEnvelope struct {
	Code       int    `json:"code"`
	Message    string `json:"message"`
	Error      string `json:"error"`
	RetryAfter int    `json:"retryAfter"`
}

// Create provisions a new E2B sandbox from the custom computer template.
// No SDK-level retries are attempted so an ambiguous network/API error never leaks a sandbox.
func (p *Provider) Create(ctx context.Context, spec ports.Spec) (*ports.Ref, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if spec.Size != "" && !isValidSize(spec.Size) {
		return nil, fmt.Errorf("e2b: unsupported computer size %q: %w", spec.Size, ports.ErrInvalidInput)
	}

	ctx, span := p.tracer.Start(ctx, "e2b.create",
		trace.WithAttributes(attribute.String("provider", ProviderID)),
	)
	defer span.End()

	templateID := p.templateForSize(spec.Size)

	metadata := make(map[string]string, len(spec.Labels)+3)
	for k, v := range spec.Labels {
		metadata[k] = v
	}
	if spec.ComputerID != "" && metadata["computer_id"] == "" {
		metadata["computer_id"] = spec.ComputerID
	}
	if spec.BotID != "" && metadata["bot_id"] == "" {
		metadata["bot_id"] = spec.BotID
	}
	if spec.Size != "" && metadata["size"] == "" {
		metadata["size"] = string(spec.Size)
	}
	if len(metadata) == 0 {
		metadata = nil
	}

	envVars := make(map[string]string, 6)
	if spec.BoxToken != "" {
		envVars["HUGO_BOX_TOKEN"] = spec.BoxToken
	}
	if spec.ComputerID != "" {
		envVars["HUGO_COMPUTER_ID"] = spec.ComputerID
	}
	if spec.BotID != "" {
		envVars["HUGO_BOT_ID"] = spec.BotID
	}
	if spec.Timezone != "" {
		envVars["TZ"] = spec.Timezone
	}
	if spec.Locale != "" {
		envVars["LANG"] = spec.Locale
		envVars["LC_ALL"] = spec.Locale
	}
	if len(envVars) == 0 {
		envVars = nil
	}

	var headers http.Header
	idempKey := idempotencyKeyFromContext(ctx)
	if idempKey == "" && strings.TrimSpace(spec.ComputerID) != "" {
		idempKey = "e2b-create-" + strings.TrimSpace(spec.ComputerID)
	}
	if idempKey != "" {
		headers = http.Header{"Idempotency-Key": []string{idempKey}}
	}

	reqPayload := createSandboxRequest{
		TemplateID: templateID,
		Timeout:    p.timeoutSec,
		Metadata:   metadata,
		EnvVars:    envVars,
	}

	var out sandboxResponse
	status, err := p.doJSON(ctx, http.MethodPost, "/sandboxes", nil, headers, reqPayload, &out, spec.BoxToken)
	if err != nil {
		span.RecordError(err)
		span.SetStatus(codes.Error, "create_failed")
		p.logEvent(ctx, spec.Labels["account_id"], spec.BotID, "", "create_failed",
			slog.String("operation", "create"),
			slog.Int("status", status),
		)
		return nil, err
	}

	sandboxID := strings.TrimSpace(out.SandboxID)
	if sandboxID == "" {
		err := fmt.Errorf("e2b: create response missing sandboxID: %w", ports.ErrProviderUnavailable)
		span.RecordError(err)
		span.SetStatus(codes.Error, "missing_sandbox_id")
		return nil, err
	}

	p.logEvent(ctx, spec.Labels["account_id"], spec.BotID, "", "created",
		slog.String("operation", "create"),
		slog.String("state", string(mapSandboxState(out.State))),
	)

	return &ports.Ref{
		Provider:    ProviderID,
		ProviderRef: sandboxID,
		Region:      spec.Region,
	}, nil
}

// Start resumes a paused E2B sandbox while preserving its memory and persistent disk.
func (p *Provider) Start(ctx context.Context, ref ports.Ref) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	id, err := validateRef(ref)
	if err != nil {
		return err
	}

	ctx, span := p.tracer.Start(ctx, "e2b.start",
		trace.WithAttributes(attribute.String("provider", ProviderID)),
	)
	defer span.End()

	path := "/sandboxes/" + url.PathEscape(id) + "/resume"
	status, err := p.doJSON(ctx, http.MethodPost, path, nil, nil, timeoutRequest{Timeout: p.timeoutSec}, nil, "")
	if err != nil {
		span.RecordError(err)
		span.SetStatus(codes.Error, "start_failed")
		p.logEvent(ctx, accountFromCtx(ctx), "", "", "start_failed",
			slog.String("operation", "start"),
			slog.Int("status", status),
		)
		return err
	}

	p.logEvent(ctx, accountFromCtx(ctx), "", "", "started",
		slog.String("operation", "start"),
		slog.String("state", string(ports.StateRunning)),
	)
	return nil
}

// Stop pauses a running E2B sandbox while preserving its memory and persistent disk.
// On HTTP 429, Stop returns ErrRateLimited without retrying so lifecycle managers
// defer idle sleep rather than marking the computer failed.
func (p *Provider) Stop(ctx context.Context, ref ports.Ref) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	id, err := validateRef(ref)
	if err != nil {
		return err
	}

	ctx, span := p.tracer.Start(ctx, "e2b.stop",
		trace.WithAttributes(attribute.String("provider", ProviderID)),
	)
	defer span.End()

	path := "/sandboxes/" + url.PathEscape(id) + "/pause"
	status, err := p.doJSON(ctx, http.MethodPost, path, nil, nil, nil, nil, "")
	if err != nil {
		span.RecordError(err)
		span.SetStatus(codes.Error, "stop_failed")
		outcome := "stop_failed"
		if errors.Is(err, ErrRateLimited) {
			outcome = "sleep_deferred_rate_limited"
		}
		p.logEvent(ctx, accountFromCtx(ctx), "", "", outcome,
			slog.String("operation", "stop"),
			slog.Int("status", status),
		)
		return err
	}

	p.logEvent(ctx, accountFromCtx(ctx), "", "", "paused",
		slog.String("operation", "stop"),
		slog.String("state", string(ports.StatePaused)),
	)
	return nil
}

// Destroy permanently kills an E2B sandbox and deletes its persistent disk.
// HTTP 404 is treated as success so Destroy is idempotent.
func (p *Provider) Destroy(ctx context.Context, ref ports.Ref) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	id, err := validateRef(ref)
	if err != nil {
		return err
	}

	ctx, span := p.tracer.Start(ctx, "e2b.destroy",
		trace.WithAttributes(attribute.String("provider", ProviderID)),
	)
	defer span.End()

	path := "/sandboxes/" + url.PathEscape(id)
	status, err := p.doJSON(ctx, http.MethodDelete, path, nil, nil, nil, nil, "")
	if err != nil {
		if errors.Is(err, ports.ErrComputerNotFound) {
			p.logEvent(ctx, accountFromCtx(ctx), "", "", "already_destroyed",
				slog.String("operation", "destroy"),
			)
			return nil
		}
		span.RecordError(err)
		span.SetStatus(codes.Error, "destroy_failed")
		p.logEvent(ctx, accountFromCtx(ctx), "", "", "destroy_failed",
			slog.String("operation", "destroy"),
			slog.Int("status", status),
		)
		return err
	}

	p.logEvent(ctx, accountFromCtx(ctx), "", "", "destroyed",
		slog.String("operation", "destroy"),
		slog.String("state", string(ports.StateGone)),
	)
	return nil
}

// State reports the sandbox's current lifecycle state without starting or mutating it.
// Returns StateGone with nil error when the sandbox no longer exists (HTTP 404).
func (p *Provider) State(ctx context.Context, ref ports.Ref) (ports.State, error) {
	if err := ctx.Err(); err != nil {
		return "", err
	}
	id, err := validateRef(ref)
	if err != nil {
		return "", err
	}

	ctx, span := p.tracer.Start(ctx, "e2b.state",
		trace.WithAttributes(attribute.String("provider", ProviderID)),
	)
	defer span.End()

	var out sandboxResponse
	path := "/sandboxes/" + url.PathEscape(id)
	_, err = p.doJSON(ctx, http.MethodGet, path, nil, nil, nil, &out, "")
	if err != nil {
		if errors.Is(err, ports.ErrComputerNotFound) {
			return ports.StateGone, nil
		}
		span.RecordError(err)
		span.SetStatus(codes.Error, "state_failed")
		return "", err
	}
	return mapSandboxState(out.State), nil
}

// Endpoint returns the WebSocket URL to hugo-boxd on a running E2B sandbox.
func (p *Provider) Endpoint(ctx context.Context, ref ports.Ref) (ports.Endpoint, error) {
	if err := ctx.Err(); err != nil {
		return ports.Endpoint{}, err
	}
	id, err := validateRef(ref)
	if err != nil {
		return ports.Endpoint{}, err
	}

	ctx, span := p.tracer.Start(ctx, "e2b.endpoint",
		trace.WithAttributes(attribute.String("provider", ProviderID)),
	)
	defer span.End()

	var out sandboxResponse
	path := "/sandboxes/" + url.PathEscape(id)
	if _, err := p.doJSON(ctx, http.MethodGet, path, nil, nil, nil, &out, ""); err != nil {
		span.RecordError(err)
		span.SetStatus(codes.Error, "endpoint_failed")
		return ports.Endpoint{}, err
	}
	if mapSandboxState(out.State) != ports.StateRunning {
		return ports.Endpoint{}, ports.ErrComputerNotRunning
	}

	if strings.TrimSpace(out.SandboxID) == "" {
		out.SandboxID = id
	}
	wsURL, err := p.endpointURL(out)
	if err != nil {
		span.RecordError(err)
		span.SetStatus(codes.Error, "invalid_endpoint")
		return ports.Endpoint{}, err
	}
	return ports.Endpoint{URL: wsURL}, nil
}

// List returns all active E2B sandboxes matching every key/value pair in labels
// so orphan cleanup sweeps can identify unmanaged or abandoned sandboxes.
func (p *Provider) List(ctx context.Context, labels map[string]string) ([]ports.MachineInfo, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}

	ctx, span := p.tracer.Start(ctx, "e2b.list",
		trace.WithAttributes(attribute.String("provider", ProviderID)),
	)
	defer span.End()

	var query url.Values
	if len(labels) > 0 {
		query = make(url.Values, len(labels))
		keys := make([]string, 0, len(labels))
		for k := range labels {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		for _, k := range keys {
			query.Set("metadata."+k, labels[k])
		}
	}

	var sandboxes []sandboxResponse
	if _, err := p.doJSON(ctx, http.MethodGet, "/sandboxes", query, nil, nil, &sandboxes, ""); err != nil {
		span.RecordError(err)
		span.SetStatus(codes.Error, "list_failed")
		return nil, err
	}

	out := make([]ports.MachineInfo, 0, len(sandboxes))
	for _, sbx := range sandboxes {
		if !labelsMatch(sbx.Metadata, labels) {
			continue
		}
		sbxID := strings.TrimSpace(sbx.SandboxID)
		if sbxID == "" {
			continue
		}
		createdAt := parseTimestamp(sbx.StartedAt)
		out = append(out, ports.MachineInfo{
			Ref: ports.Ref{
				Provider:    ProviderID,
				ProviderRef: sbxID,
			},
			State:     mapSandboxState(sbx.State),
			Labels:    cloneStringMap(sbx.Metadata),
			CreatedAt: createdAt,
		})
	}
	sort.Slice(out, func(i, j int) bool {
		return out[i].Ref.ProviderRef < out[j].Ref.ProviderRef
	})
	return out, nil
}

// RefreshTimeout extends the lifetime of a running E2B sandbox (keepalive while a run is active).
func (p *Provider) RefreshTimeout(ctx context.Context, ref ports.Ref, timeout time.Duration) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	id, err := validateRef(ref)
	if err != nil {
		return err
	}
	if timeout < 0 {
		return fmt.Errorf("e2b: timeout must be non-negative: %w", ports.ErrInvalidInput)
	}
	sec := p.timeoutSec
	if timeout > 0 {
		sec = int(math.Ceil(timeout.Seconds()))
		if sec < 1 {
			sec = 1
		}
	}

	ctx, span := p.tracer.Start(ctx, "e2b.refresh_timeout",
		trace.WithAttributes(attribute.String("provider", ProviderID)),
	)
	defer span.End()

	path := "/sandboxes/" + url.PathEscape(id) + "/timeout"
	if _, err := p.doJSON(ctx, http.MethodPost, path, nil, nil, timeoutRequest{Timeout: sec}, nil, ""); err != nil {
		span.RecordError(err)
		span.SetStatus(codes.Error, "refresh_timeout_failed")
		return err
	}
	return nil
}

func (p *Provider) resolveAPIKey(ctx context.Context) (string, error) {
	if p.apiKey != "" {
		return p.apiKey, nil
	}
	if p.apiKeyRef == "" {
		return "", nil
	}
	val, err := p.secrets.Get(ctx, p.apiKeyRef)
	if err != nil {
		return "", fmt.Errorf("e2b: resolve API key secret: %w", ErrAuthFailed)
	}
	val = strings.TrimSpace(val)
	if val == "" {
		return "", fmt.Errorf("e2b: resolved API key is empty: %w", ErrAuthFailed)
	}
	return val, nil
}

func (p *Provider) buildRequestURL(endpointPath string, extraQuery url.Values) string {
	u := *p.baseURL
	u.Path = strings.TrimRight(p.baseURL.Path, "/") + endpointPath
	u.RawPath = ""

	if len(extraQuery) > 0 {
		q := p.baseURL.Query()
		for k, vals := range extraQuery {
			q[k] = append([]string(nil), vals...)
		}
		u.RawQuery = q.Encode()
	}
	return u.String()
}

func (p *Provider) doJSON(
	ctx context.Context,
	method, endpointPath string,
	query url.Values,
	extraHeaders http.Header,
	reqBody any,
	dst any,
	extraSecret string,
) (int, error) {
	apiKey, err := p.resolveAPIKey(ctx)
	if err != nil {
		return 0, err
	}

	var bodyReader io.Reader
	if reqBody != nil {
		encoded, err := json.Marshal(reqBody)
		if err != nil {
			return 0, fmt.Errorf("e2b: encode request: %w", ports.ErrInvalidInput)
		}
		bodyReader = bytes.NewReader(encoded)
	}

	reqURL := p.buildRequestURL(endpointPath, query)
	req, err := http.NewRequestWithContext(ctx, method, reqURL, bodyReader)
	if err != nil {
		return 0, fmt.Errorf("e2b: build request: %s: %w", scrubSecrets(err.Error(), apiKey, extraSecret), ports.ErrInvalidInput)
	}
	req.Header.Set("Accept", "application/json")
	if reqBody != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if apiKey != "" {
		req.Header.Set(apiKeyHeader, apiKey)
	}
	for k, vals := range extraHeaders {
		for _, v := range vals {
			req.Header.Add(k, v)
		}
	}
	otel.GetTextMapPropagator().Inject(ctx, propagation.HeaderCarrier(req.Header))

	// Strict single-shot call: zero SDK-level retries.
	resp, err := p.httpClient.Do(req)
	if err != nil {
		if ctxErr := ctx.Err(); ctxErr != nil {
			return 0, ctxErr
		}
		return 0, fmt.Errorf("e2b: request failed: %s: %w", scrubSecrets(err.Error(), apiKey, extraSecret), ports.ErrProviderUnavailable)
	}
	defer func() {
		_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, maxErrorBodyBytes))
		_ = resp.Body.Close()
	}()

	if resp.StatusCode >= 200 && resp.StatusCode < 300 {
		if dst == nil || resp.StatusCode == http.StatusNoContent {
			return resp.StatusCode, nil
		}
		raw, err := io.ReadAll(io.LimitReader(resp.Body, maxResponseBodyBytes+1))
		if err != nil {
			return resp.StatusCode, fmt.Errorf("e2b: read response body: %s: %w", scrubSecrets(err.Error(), apiKey, extraSecret), ports.ErrProviderUnavailable)
		}
		if len(raw) > maxResponseBodyBytes {
			return resp.StatusCode, fmt.Errorf("e2b: response body exceeds %d bytes: %w", maxResponseBodyBytes, ports.ErrProviderUnavailable)
		}
		if len(bytes.TrimSpace(raw)) == 0 {
			return resp.StatusCode, nil
		}
		if err := json.Unmarshal(raw, dst); err != nil {
			return resp.StatusCode, fmt.Errorf("e2b: decode response body: %w", ports.ErrProviderUnavailable)
		}
		return resp.StatusCode, nil
	}

	errBody, _ := io.ReadAll(io.LimitReader(resp.Body, maxErrorBodyBytes))
	return resp.StatusCode, p.mapHTTPError(resp.StatusCode, resp.Header, errBody, apiKey, extraSecret)
}

func (p *Provider) mapHTTPError(status int, headers http.Header, body []byte, secrets ...string) error {
	var env errorEnvelope
	_ = json.Unmarshal(body, &env)

	msg := strings.TrimSpace(env.Message)
	if msg == "" {
		msg = strings.TrimSpace(env.Error)
	}
	if msg == "" {
		msg = strings.TrimSpace(string(body))
	}
	msg = scrubSecrets(msg, secrets...)
	if len(msg) > 256 {
		msg = msg[:256]
	}

	switch status {
	case http.StatusTooManyRequests:
		retryAfter := parseRetryAfter(headers.Get("Retry-After"), env.RetryAfter, p.clock.Now())
		return &RateLimitError{
			RetryAfter: retryAfter,
			Message:    msg,
		}
	case http.StatusNotFound:
		return ports.ErrComputerNotFound
	case http.StatusUnauthorized, http.StatusForbidden:
		return fmt.Errorf("e2b: unauthorized (HTTP %d): %w", status, ErrAuthFailed)
	case http.StatusBadRequest, http.StatusUnprocessableEntity:
		if msg != "" {
			return fmt.Errorf("e2b: invalid request (HTTP %d): %s: %w", status, msg, ports.ErrInvalidInput)
		}
		return fmt.Errorf("e2b: invalid request (HTTP %d): %w", status, ports.ErrInvalidInput)
	default:
		if msg != "" {
			return fmt.Errorf("e2b: provider error (HTTP %d): %s: %w", status, msg, ports.ErrProviderUnavailable)
		}
		return fmt.Errorf("e2b: provider error (HTTP %d): %w", status, ports.ErrProviderUnavailable)
	}
}

func (p *Provider) endpointURL(sbx sandboxResponse) (string, error) {
	domain := sanitizeHostCandidate(sbx.Domain)

	// 1. Loopback local endpoint (hugo-fakes Docker/in-memory double).
	if isLoopbackHostPort(domain) {
		if err := validateEndpointHost(domain); err != nil {
			return "", err
		}
		return "ws://" + domain + "/box", nil
	}
	if sbx.HostPort > 0 && sbx.HostPort <= 65535 && (domain == "" || isLoopbackHost(domain)) {
		return fmt.Sprintf("ws://127.0.0.1:%d/box", sbx.HostPort), nil
	}

	fallbackDomain := domain
	if fallbackDomain == "" {
		fallbackDomain = sanitizeHostCandidate(p.sandboxDomain)
	}

	// 2. Explicit port-host format from the API (e.g. "{port}-{sandboxID}.e2b.localtest.me").
	var host string
	if format := strings.TrimSpace(sbx.PortHostFormat); format != "" {
		r := strings.NewReplacer(
			"{port}", strconv.Itoa(p.boxPort),
			"{sandboxID}", sbx.SandboxID,
			"{sandbox_id}", sbx.SandboxID,
			"{domain}", fallbackDomain,
		)
		host = sanitizeHostCandidate(r.Replace(format))
	} else {
		if fallbackDomain == "" {
			return "", fmt.Errorf("e2b: cannot construct endpoint without sandbox domain: %w", ports.ErrProviderUnavailable)
		}
		host = fmt.Sprintf("%d-%s.%s", p.boxPort, sbx.SandboxID, fallbackDomain)
	}

	if err := validateEndpointHost(host); err != nil {
		return "", err
	}

	scheme := "wss"
	if p.insecureWS || isLoopbackHost(host) || isLoopbackHostPort(host) {
		scheme = "ws"
	}
	return scheme + "://" + host + "/box", nil
}

func (p *Provider) templateForSize(size ports.ComputerSize) string {
	if size != "" && len(p.sizeTemplates) > 0 {
		if tmpl := p.sizeTemplates[size]; tmpl != "" {
			return tmpl
		}
	}
	return p.templateID
}

func (p *Provider) logEvent(ctx context.Context, accountID, botID, runID, outcome string, extra ...slog.Attr) {
	attrs := make([]any, 0, 4+len(extra))
	attrs = append(attrs,
		slog.String("account_id", accountID),
		slog.String("bot_id", botID),
		slog.String("run_id", runID),
		slog.String("outcome", outcome),
	)
	for _, a := range extra {
		attrs = append(attrs, a)
	}
	p.logger.InfoContext(ctx, logEventName, attrs...)
}

func validateRef(ref ports.Ref) (string, error) {
	if ref.Provider != "" && ref.Provider != ProviderID {
		return "", fmt.Errorf("e2b: ref belongs to provider %q, want %q: %w", ref.Provider, ProviderID, ports.ErrInvalidInput)
	}
	id := strings.TrimSpace(ref.ProviderRef)
	if id == "" || id == "." || id == ".." || strings.Contains(id, "..") {
		return "", fmt.Errorf("e2b: invalid sandbox ref: %w", ports.ErrInvalidInput)
	}
	for _, r := range id {
		if r <= 0x20 || r == 0x7f || r == '/' || r == '\\' || r == '?' || r == '#' || r == '@' {
			return "", fmt.Errorf("e2b: invalid sandbox ref: %w", ports.ErrInvalidInput)
		}
	}
	return id, nil
}

func isValidSize(size ports.ComputerSize) bool {
	switch size {
	case ports.ComputerSizeSmall, ports.ComputerSizeStandard, ports.ComputerSizeLarge:
		return true
	default:
		return false
	}
}

func mapSandboxState(raw string) ports.State {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "running":
		return ports.StateRunning
	case "paused":
		return ports.StatePaused
	case "stopped":
		return ports.StateStopped
	case "creating", "starting", "booting":
		return ports.StateCreating
	case "killed", "destroyed", "gone":
		return ports.StateGone
	default:
		return ports.StateError
	}
}

const maxRetryAfterSeconds = 86400

func parseRetryAfter(headerVal string, bodyRetrySec int, now time.Time) time.Duration {
	headerVal = strings.TrimSpace(headerVal)
	if headerVal != "" {
		if secs, err := strconv.Atoi(headerVal); err == nil {
			if secs <= 0 {
				return 0
			}
			if secs > maxRetryAfterSeconds {
				secs = maxRetryAfterSeconds
			}
			return time.Duration(secs) * time.Second
		}
		if t, err := http.ParseTime(headerVal); err == nil {
			if d := t.Sub(now); d > 0 {
				maxDur := maxRetryAfterSeconds * time.Second
				if d > maxDur {
					return maxDur
				}
				return d
			}
			return 0
		}
	}
	if bodyRetrySec > 0 {
		if bodyRetrySec > maxRetryAfterSeconds {
			bodyRetrySec = maxRetryAfterSeconds
		}
		return time.Duration(bodyRetrySec) * time.Second
	}
	return 0
}

func parseTimestamp(raw string) time.Time {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return time.Time{}
	}
	if t, err := time.Parse(time.RFC3339Nano, raw); err == nil {
		return t.UTC()
	}
	if t, err := time.Parse(time.RFC3339, raw); err == nil {
		return t.UTC()
	}
	return time.Time{}
}

func sanitizeHostCandidate(raw string) string {
	s := strings.TrimSpace(raw)
	s = strings.TrimPrefix(s, "https://")
	s = strings.TrimPrefix(s, "http://")
	s = strings.TrimPrefix(s, "wss://")
	s = strings.TrimPrefix(s, "ws://")
	return strings.TrimRight(s, "/")
}

func validateEndpointHost(host string) error {
	if host == "" {
		return fmt.Errorf("e2b: empty sandbox endpoint host: %w", ports.ErrProviderUnavailable)
	}
	for _, r := range host {
		if r <= 0x20 || r == 0x7f || r == '/' || r == '\\' || r == '?' || r == '#' || r == '@' {
			return fmt.Errorf("e2b: malformed sandbox endpoint host: %w", ports.ErrProviderUnavailable)
		}
	}
	u, err := url.Parse("wss://" + host + "/box")
	if err != nil || u.Host != host || u.User != nil {
		return fmt.Errorf("e2b: malformed sandbox endpoint host: %w", ports.ErrProviderUnavailable)
	}
	return nil
}

func isLoopbackHost(host string) bool {
	if host == "" {
		return false
	}
	h := host
	if parsedHost, _, err := net.SplitHostPort(host); err == nil {
		h = parsedHost
	}
	h = strings.Trim(h, "[]")
	if strings.EqualFold(h, "localhost") {
		return true
	}
	ip := net.ParseIP(h)
	return ip != nil && ip.IsLoopback()
}

func isLoopbackHostPort(hostPort string) bool {
	if hostPort == "" {
		return false
	}
	h, portStr, err := net.SplitHostPort(hostPort)
	if err != nil || portStr == "" {
		return false
	}
	if port, err := strconv.Atoi(portStr); err != nil || port < 1 || port > 65535 {
		return false
	}
	return isLoopbackHost(h)
}

func scrubSecrets(s string, secrets ...string) string {
	out := telemetry.ScrubString(s, false)
	for _, sec := range secrets {
		if sec == "" {
			continue
		}
		out = strings.ReplaceAll(out, sec, telemetry.RedactedPlaceholder)
		if escaped := url.QueryEscape(sec); escaped != "" && escaped != sec {
			out = strings.ReplaceAll(out, escaped, telemetry.RedactedPlaceholder)
		}
	}
	return out
}

func accountFromCtx(ctx context.Context) string {
	if acct, ok := ports.AccountFromContext(ctx); ok {
		return acct
	}
	return ""
}

func cloneStringMap(in map[string]string) map[string]string {
	if len(in) == 0 {
		return nil
	}
	out := make(map[string]string, len(in))
	for k, v := range in {
		out[k] = v
	}
	return out
}

func labelsMatch(have, want map[string]string) bool {
	for k, v := range want {
		if have[k] != v {
			return false
		}
	}
	return true
}
