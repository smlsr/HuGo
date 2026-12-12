// Package fly implements ports.Provider and ports.ProviderLister for Fly.io
// Machines over the Fly Machines v1 REST API.
//
// Each tenant account maps to a single Fly app created on first use, each
// companion computer gets one persistent Fly volume mounted at /home/hugo and
// one Machine exposing hugo-boxd port 7718 behind TLS/HTTP port 443, and
// Endpoint returns wss://<app>.fly.dev/box with fly-force-instance-id.
package fly

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"maps"
	"net/http"
	"net/url"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/hugo-ai/hugo/internal/telemetry"
	"github.com/hugo-ai/hugo/pkg/ports"
	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/codes"
	"go.opentelemetry.io/otel/trace"
)

const (
	// ProviderID is the stable ports.Provider identifier for Fly Machines.
	ProviderID = "fly"

	// DefaultBaseURL is the production Fly Machines v1 REST API base URL.
	DefaultBaseURL = "https://api.machines.dev/v1"

	// DefaultRegion is used when Spec.Region is empty.
	DefaultRegion = "iad"

	// DefaultOrgSlug is the Fly organization slug used when creating per-account apps.
	DefaultOrgSlug = "personal"

	// DefaultAppPrefix prefixes generated per-account Fly app names.
	DefaultAppPrefix = "hugo-acct"

	// DefaultVolumeSizeGB is the persistent /home/hugo volume size in GiB.
	DefaultVolumeSizeGB = 20

	// BoxInternalPort is the internal TCP port served by hugo-boxd inside each Machine.
	BoxInternalPort = 7718

	// BoxExternalPort is the public TLS/HTTP port exposed by Fly for hugo-boxd.
	BoxExternalPort = 443

	// HeaderForceInstanceID routes Fly edge WebSocket connections to a specific Machine ID.
	HeaderForceInstanceID = "fly-force-instance-id"

	tracerName           = "github.com/hugo-ai/hugo/internal/computer/fly"
	logEventName         = "box.prov_fly"
	defaultHTTPTimeout   = 30 * time.Second
	maxJSONResponseBytes = 4 << 20
	maxErrorBodyBytes    = 16 << 10
	maxFlyAppNameLen     = 63
	maxFlyMachineNameLen = 63
	maxFlyVolumeNameLen  = 30
)

// ErrAuth indicates the Fly Machines API rejected authentication or authorization (HTTP 401/403).
var ErrAuth = errors.New("fly: authentication failed")

// Config configures a Fly Machines ports.Provider.
type Config struct {
	// BaseURL overrides the Fly Machines API base URL (defaults to DefaultBaseURL).
	// Accepts URLs with or without a trailing "/v1" path segment.
	BaseURL string

	// APIToken supplies the Fly API bearer token directly (primarily for tests or local dev).
	// Prefer APITokenRef + Secrets in production. Never logged.
	APIToken string

	// APITokenRef references the Fly API token in Secrets (e.g. "env:FLY_API_TOKEN" or "gsm:hugo-fly-api-token").
	APITokenRef string

	// Secrets resolves APITokenRef when set.
	Secrets ports.Secrets

	// OrgSlug is the Fly organization slug used when creating per-account apps (defaults to DefaultOrgSlug).
	OrgSlug string

	// AppPrefix prefixes generated per-account Fly app names (defaults to DefaultAppPrefix).
	AppPrefix string

	// DefaultRegion sets the fallback region when Spec.Region is empty (defaults to DefaultRegion).
	DefaultRegion string

	// DefaultImage sets the fallback container image when Spec.Image is empty.
	DefaultImage string

	// VolumeSizeGB sets the persistent /home/hugo volume size in GiB (defaults to DefaultVolumeSizeGB).
	VolumeSizeGB int

	// UseSuspend halts machines via Fly's /suspend endpoint (memory snapshot -> StatePaused)
	// instead of /stop (-> StateStopped) when Stop is called.
	UseSuspend bool

	// Apps optionally seeds the set of Fly app names queried by List when labels do not
	// identify a single account. Apps created or touched by this Provider are tracked automatically.
	Apps []string

	// HTTPClient overrides the HTTP client used for Fly API calls.
	// Defaults to telemetry.NewHTTPClient with a 30s timeout.
	HTTPClient *http.Client

	// Logger receives structured box.prov_fly logs. Never logs tokens or secrets.
	Logger *slog.Logger
}

// Provider implements ports.Provider and ports.ProviderLister against the Fly Machines v1 REST API.
type Provider struct {
	baseURL       string
	requireAuth   bool
	apiToken      string
	apiTokenRef   string
	secrets       ports.Secrets
	orgSlug       string
	appPrefix     string
	defaultRegion string
	defaultImage  string
	volumeSizeGB  int
	useSuspend    bool
	client        *http.Client
	logger        *slog.Logger

	mu             sync.RWMutex
	knownApps      map[string]struct{}
	verifiedApps   map[string]struct{}
	machineVolumes map[string][]string
}

var (
	_ ports.Provider       = (*Provider)(nil)
	_ ports.ProviderLister = (*Provider)(nil)
)

// New constructs a validated Fly Machines Provider.
func New(cfg Config) (*Provider, error) {
	baseURL, parsedHost, err := normalizeBaseURL(cfg.BaseURL)
	if err != nil {
		return nil, err
	}

	token := strings.TrimSpace(cfg.APIToken)
	tokenRef := strings.TrimSpace(cfg.APITokenRef)
	if tokenRef != "" && cfg.Secrets == nil && token == "" {
		return nil, fmt.Errorf("fly: secrets store is required when api_token_ref is set: %w", ports.ErrInvalidInput)
	}

	requireAuth := !isLocalOrFakeHost(parsedHost)
	if requireAuth && token == "" && tokenRef == "" {
		return nil, fmt.Errorf("fly: FLY_API_TOKEN or api_token_ref is required for %s: %w", parsedHost, ports.ErrInvalidInput)
	}

	orgSlug := strings.TrimSpace(cfg.OrgSlug)
	if orgSlug == "" {
		orgSlug = DefaultOrgSlug
	}

	appPrefix := sanitizeDNSLabel(cfg.AppPrefix)
	if appPrefix == "" {
		appPrefix = DefaultAppPrefix
	}
	if len(appPrefix) > 24 {
		appPrefix = strings.TrimRight(appPrefix[:24], "-")
	}
	if appPrefix == "" {
		appPrefix = DefaultAppPrefix
	}

	defaultRegion := strings.TrimSpace(cfg.DefaultRegion)
	if defaultRegion == "" {
		defaultRegion = DefaultRegion
	}

	volSize := cfg.VolumeSizeGB
	if volSize <= 0 {
		volSize = DefaultVolumeSizeGB
	}

	httpClient := cfg.HTTPClient
	if httpClient == nil {
		httpClient = telemetry.NewHTTPClient(
			telemetry.WithHTTPClientTimeout(defaultHTTPTimeout),
			telemetry.WithHTTPClientSpanNameFormatter(func(_ string, r *http.Request) string {
				return "fly " + r.Method
			}),
		)
	}

	logger := cfg.Logger
	if logger == nil {
		logger = telemetry.NewLogger(
			"hugo-boxd",
			telemetry.WithLogOutput(io.Discard),
			telemetry.WithDisableOTelLogBridge(),
		)
	}

	knownApps := make(map[string]struct{}, len(cfg.Apps))
	for _, a := range cfg.Apps {
		if trimmed := strings.TrimSpace(a); trimmed != "" {
			knownApps[trimmed] = struct{}{}
		}
	}

	return &Provider{
		baseURL:        baseURL,
		requireAuth:    requireAuth,
		apiToken:       token,
		apiTokenRef:    tokenRef,
		secrets:        cfg.Secrets,
		orgSlug:        orgSlug,
		appPrefix:      appPrefix,
		defaultRegion:  defaultRegion,
		defaultImage:   strings.TrimSpace(cfg.DefaultImage),
		volumeSizeGB:   volSize,
		useSuspend:     cfg.UseSuspend,
		client:         httpClient,
		logger:         logger,
		knownApps:      knownApps,
		verifiedApps:   make(map[string]struct{}),
		machineVolumes: make(map[string][]string),
	}, nil
}

// ID returns "fly".
func (p *Provider) ID() string {
	return ProviderID
}

// Describe returns static metadata, credential schema, hardware tiers, regions, and capabilities.
func (p *Provider) Describe() ports.ProviderDescriptor {
	return ports.ProviderDescriptor{
		ID:    ProviderID,
		Label: "Fly Machines",
		Credentials: []ports.ProviderCredentialField{
			{
				Key:         "FLY_API_TOKEN",
				Label:       "Fly API Token",
				Secret:      true,
				Required:    true,
				Placeholder: "fo1_...",
			},
			{
				Key:         "FLY_ORG_SLUG",
				Label:       "Fly Organization Slug",
				Secret:      false,
				Required:    false,
				Placeholder: DefaultOrgSlug,
			},
		},
		Sizes: []ports.ComputerSize{
			ports.ComputerSizeSmall,
			ports.ComputerSizeStandard,
			ports.ComputerSizeLarge,
		},
		Regions: []string{
			"iad", "ord", "sjc", "lax", "dfw",
			"lhr", "ams", "fra",
			"nrt", "sin", "syd",
		},
		Capabilities: ports.Capabilities{
			Pause:             p.useSuspend,
			PersistentDisk:    true,
			BillsWhileRunning: true,
			Desktop:           true,
		},
	}
}

// Create provisions a Fly Machine with one per-account Fly app, one persistent
// volume mounted at /home/hugo, and a TLS/HTTP service on 443 -> 7718.
//
// Create is idempotent by deterministic machine name: if a prior attempt
// succeeded on the Fly side before returning 5xx, retrying Create finds the
// existing machine by name and returns its Ref without creating a second one.
func (p *Provider) Create(ctx context.Context, spec ports.Spec) (*ports.Ref, error) {
	ctx, span := otel.Tracer(tracerName).Start(ctx, "fly.create",
		trace.WithSpanKind(trace.SpanKindClient),
		trace.WithAttributes(attribute.String("provider", ProviderID)),
	)
	defer span.End()

	if err := ctx.Err(); err != nil {
		span.RecordError(err)
		span.SetStatus(codes.Error, err.Error())
		return nil, err
	}

	computerID := strings.TrimSpace(spec.ComputerID)
	if computerID == "" && spec.Labels != nil {
		computerID = strings.TrimSpace(spec.Labels["computer_id"])
	}
	if computerID == "" {
		err := fmt.Errorf("fly: computer_id is required: %w", ports.ErrInvalidInput)
		span.RecordError(err)
		span.SetStatus(codes.Error, err.Error())
		return nil, err
	}

	guest, err := guestFor(spec.Size)
	if err != nil {
		span.RecordError(err)
		span.SetStatus(codes.Error, err.Error())
		return nil, err
	}

	account := accountFromSpec(ctx, spec.Labels)
	app := p.appFor(account)
	region := strings.TrimSpace(spec.Region)
	if region == "" {
		region = p.defaultRegion
	}
	image := strings.TrimSpace(spec.Image)
	if image == "" {
		image = p.defaultImage
	}
	machineName := machineNameFor(computerID)

	if err := p.ensureApp(ctx, app); err != nil {
		err = scrubErrSecret(err, spec.BoxToken)
		p.logEvent(ctx, account, spec.BotID, "", "create_failed",
			slog.String("app", app),
			slog.String("region", region),
		)
		span.RecordError(err)
		span.SetStatus(codes.Error, err.Error())
		return nil, err
	}

	// Idempotent check by deterministic machine name before creating any volume
	// or issuing POST /machines so 5xx retries never leak duplicate resources.
	if existing, found, err := p.findMachineByName(ctx, app, machineName); err != nil {
		err = scrubErrSecret(err, spec.BoxToken)
		p.logEvent(ctx, account, spec.BotID, "", "create_failed",
			slog.String("app", app),
			slog.String("region", region),
		)
		span.RecordError(err)
		span.SetStatus(codes.Error, err.Error())
		return nil, err
	} else if found {
		if err := p.ensureExistingRunning(ctx, app, existing); err != nil {
			err = scrubErrSecret(err, spec.BoxToken)
			span.RecordError(err)
			span.SetStatus(codes.Error, err.Error())
			return nil, err
		}
		ref := p.recordCreatedMachine(app, existing, region)
		p.logEvent(ctx, account, spec.BotID, "", "create_idempotent_hit",
			slog.String("app", app),
			slog.String("machine_id", existing.ID),
			slog.String("region", ref.Region),
		)
		return &ref, nil
	}

	vol, err := p.ensureVolume(ctx, app, computerID, region)
	if err != nil {
		err = scrubErrSecret(err, spec.BoxToken)
		p.logEvent(ctx, account, spec.BotID, "", "create_failed",
			slog.String("app", app),
			slog.String("region", region),
		)
		span.RecordError(err)
		span.SetStatus(codes.Error, err.Error())
		return nil, err
	}

	env := make(map[string]string, 5)
	env["HUGO_COMPUTER_ID"] = computerID
	if spec.BoxToken != "" {
		env["HUGO_BOX_TOKEN"] = spec.BoxToken
	}
	if tz := strings.TrimSpace(spec.Timezone); tz != "" {
		env["TZ"] = tz
	}
	if loc := strings.TrimSpace(spec.Locale); loc != "" {
		env["LANG"] = loc
		env["LC_ALL"] = loc
	}

	metadata := buildMetadata(spec, account)

	payload := flyCreateMachineRequest{
		Name:   machineName,
		Region: region,
		Config: flyMachineConfig{
			Image: image,
			Guest: guest,
			Env:   env,
			Mounts: []flyMachineMount{
				{
					Volume: vol.ID,
					Path:   ports.BoxHomeDir,
				},
			},
			Metadata: metadata,
			Services: []flyMachineService{
				{
					Protocol:     "tcp",
					InternalPort: BoxInternalPort,
					Ports: []flyServicePort{
						{
							Port:     BoxExternalPort,
							Handlers: []string{"tls", "http"},
						},
					},
				},
			},
			Restart: &flyRestartPolicy{Policy: "on-failure"},
		},
	}

	var created flyMachine
	idempKey := "hugo-machine-" + app + "-" + machineName
	err = p.doJSON(ctx, http.MethodPost, "/apps/"+url.PathEscape(app)+"/machines", payload, &created, idempKey)
	if err != nil {
		// Handle concurrent creation race where Fly reports name conflict (409/422).
		var apiErr *apiStatusError
		if errors.As(err, &apiErr) && (apiErr.status == http.StatusConflict || apiErr.status == http.StatusUnprocessableEntity) {
			if existing, found, findErr := p.findMachineByName(ctx, app, machineName); findErr == nil && found {
				if startErr := p.ensureExistingRunning(ctx, app, existing); startErr != nil {
					startErr = scrubErrSecret(startErr, spec.BoxToken)
					span.RecordError(startErr)
					span.SetStatus(codes.Error, startErr.Error())
					return nil, startErr
				}
				ref := p.recordCreatedMachine(app, existing, region)
				p.logEvent(ctx, account, spec.BotID, "", "create_idempotent_hit",
					slog.String("app", app),
					slog.String("machine_id", existing.ID),
					slog.String("region", ref.Region),
				)
				return &ref, nil
			}
		}

		err = scrubErrSecret(err, spec.BoxToken)
		p.logEvent(ctx, account, spec.BotID, "", "create_failed",
			slog.String("app", app),
			slog.String("region", region),
		)
		span.RecordError(err)
		span.SetStatus(codes.Error, err.Error())
		return nil, err
	}

	if strings.TrimSpace(created.ID) == "" {
		err := fmt.Errorf("fly: create machine returned empty machine id: %w", ports.ErrProviderUnavailable)
		span.RecordError(err)
		span.SetStatus(codes.Error, err.Error())
		return nil, err
	}

	ref := p.recordCreatedMachine(app, created, region)
	if vol.ID != "" {
		p.rememberMachineVolumes(ref.ProviderRef, []string{vol.ID})
	}
	p.logEvent(ctx, account, spec.BotID, "", "create",
		slog.String("app", app),
		slog.String("machine_id", created.ID),
		slog.String("region", ref.Region),
	)
	return &ref, nil
}

// Start resumes a stopped or suspended Fly Machine while preserving its /home/hugo volume.
func (p *Provider) Start(ctx context.Context, ref ports.Ref) error {
	ctx, span := otel.Tracer(tracerName).Start(ctx, "fly.start",
		trace.WithSpanKind(trace.SpanKindClient),
		trace.WithAttributes(attribute.String("provider", ProviderID)),
	)
	defer span.End()

	if err := ctx.Err(); err != nil {
		span.RecordError(err)
		span.SetStatus(codes.Error, err.Error())
		return err
	}

	app, id, err := splitProviderRef(ref)
	if err != nil {
		span.RecordError(err)
		span.SetStatus(codes.Error, err.Error())
		return err
	}
	p.rememberApp(app)

	path := "/apps/" + url.PathEscape(app) + "/machines/" + url.PathEscape(id) + "/start"
	if err := p.doJSON(ctx, http.MethodPost, path, nil, nil, ""); err != nil {
		mapped := mapNotFoundErr(err)
		p.logEvent(ctx, accountFromCtx(ctx), "", "", "start_failed",
			slog.String("app", app),
			slog.String("machine_id", id),
		)
		span.RecordError(mapped)
		span.SetStatus(codes.Error, mapped.Error())
		return mapped
	}

	p.logEvent(ctx, accountFromCtx(ctx), "", "", "start",
		slog.String("app", app),
		slog.String("machine_id", id),
	)
	return nil
}

// Stop halts (or suspends when UseSuspend is enabled) a Fly Machine while keeping its volume intact.
func (p *Provider) Stop(ctx context.Context, ref ports.Ref) error {
	op := "stop"
	if p.useSuspend {
		op = "suspend"
	}
	ctx, span := otel.Tracer(tracerName).Start(ctx, "fly."+op,
		trace.WithSpanKind(trace.SpanKindClient),
		trace.WithAttributes(attribute.String("provider", ProviderID)),
	)
	defer span.End()

	if err := ctx.Err(); err != nil {
		span.RecordError(err)
		span.SetStatus(codes.Error, err.Error())
		return err
	}

	app, id, err := splitProviderRef(ref)
	if err != nil {
		span.RecordError(err)
		span.SetStatus(codes.Error, err.Error())
		return err
	}
	p.rememberApp(app)

	path := "/apps/" + url.PathEscape(app) + "/machines/" + url.PathEscape(id) + "/" + op
	if err := p.doJSON(ctx, http.MethodPost, path, nil, nil, ""); err != nil {
		mapped := mapNotFoundErr(err)
		p.logEvent(ctx, accountFromCtx(ctx), "", "", op+"_failed",
			slog.String("app", app),
			slog.String("machine_id", id),
		)
		span.RecordError(mapped)
		span.SetStatus(codes.Error, mapped.Error())
		return mapped
	}

	p.logEvent(ctx, accountFromCtx(ctx), "", "", op,
		slog.String("app", app),
		slog.String("machine_id", id),
	)
	return nil
}

// Destroy permanently deletes the Fly Machine and its attached persistent volume(s).
func (p *Provider) Destroy(ctx context.Context, ref ports.Ref) error {
	ctx, span := otel.Tracer(tracerName).Start(ctx, "fly.destroy",
		trace.WithSpanKind(trace.SpanKindClient),
		trace.WithAttributes(attribute.String("provider", ProviderID)),
	)
	defer span.End()

	if err := ctx.Err(); err != nil {
		span.RecordError(err)
		span.SetStatus(codes.Error, err.Error())
		return err
	}

	app, id, err := splitProviderRef(ref)
	if err != nil {
		span.RecordError(err)
		span.SetStatus(codes.Error, err.Error())
		return err
	}
	p.rememberApp(app)

	volSet := make(map[string]struct{})
	for _, v := range p.cachedVolumes(ref.ProviderRef) {
		if v != "" {
			volSet[v] = struct{}{}
		}
	}

	// Inspect the machine first to capture mounted volume IDs even across provider restarts.
	var machine flyMachine
	getPath := "/apps/" + url.PathEscape(app) + "/machines/" + url.PathEscape(id)
	machineExists := true
	if err := p.doJSON(ctx, http.MethodGet, getPath, nil, &machine, ""); err != nil {
		if isStatusNotFound(err) {
			machineExists = false
		} else {
			span.RecordError(err)
			span.SetStatus(codes.Error, err.Error())
			return err
		}
	} else {
		for _, m := range machine.Config.Mounts {
			if v := strings.TrimSpace(m.Volume); v != "" {
				volSet[v] = struct{}{}
			}
		}
	}

	volIDs := make([]string, 0, len(volSet))
	for v := range volSet {
		volIDs = append(volIDs, v)
	}
	sort.Strings(volIDs)
	// Cache discovered volume IDs before deleting the machine so a retry after a
	// transient volume-delete failure still cleans them up once the machine is 404.
	if len(volIDs) > 0 {
		p.rememberMachineVolumes(ref.ProviderRef, volIDs)
	}

	if machineExists {
		delPath := getPath + "?force=true"
		if err := p.doJSON(ctx, http.MethodDelete, delPath, nil, nil, ""); err != nil && !isStatusNotFound(err) {
			p.logEvent(ctx, accountFromCtx(ctx), "", "", "destroy_failed",
				slog.String("app", app),
				slog.String("machine_id", id),
			)
			span.RecordError(err)
			span.SetStatus(codes.Error, err.Error())
			return err
		}
	}

	for _, volID := range volIDs {
		volPath := "/apps/" + url.PathEscape(app) + "/volumes/" + url.PathEscape(volID)
		if err := p.doJSON(ctx, http.MethodDelete, volPath, nil, nil, ""); err != nil && !isStatusNotFound(err) {
			p.logEvent(ctx, accountFromCtx(ctx), "", "", "destroy_volume_failed",
				slog.String("app", app),
				slog.String("machine_id", id),
				slog.String("volume_id", volID),
			)
			span.RecordError(err)
			span.SetStatus(codes.Error, err.Error())
			return err
		}
	}

	p.forgetMachineVolumes(ref.ProviderRef)
	p.logEvent(ctx, accountFromCtx(ctx), "", "", "destroy",
		slog.String("app", app),
		slog.String("machine_id", id),
	)
	return nil
}

// State reports the Fly Machine's current lifecycle state without starting or mutating it.
// Returns ports.StateGone with nil error when the machine no longer exists.
func (p *Provider) State(ctx context.Context, ref ports.Ref) (ports.State, error) {
	ctx, span := otel.Tracer(tracerName).Start(ctx, "fly.state",
		trace.WithSpanKind(trace.SpanKindClient),
		trace.WithAttributes(attribute.String("provider", ProviderID)),
	)
	defer span.End()

	if err := ctx.Err(); err != nil {
		span.RecordError(err)
		span.SetStatus(codes.Error, err.Error())
		return "", err
	}

	app, id, err := splitProviderRef(ref)
	if err != nil {
		span.RecordError(err)
		span.SetStatus(codes.Error, err.Error())
		return "", err
	}
	p.rememberApp(app)

	var machine flyMachine
	path := "/apps/" + url.PathEscape(app) + "/machines/" + url.PathEscape(id)
	if err := p.doJSON(ctx, http.MethodGet, path, nil, &machine, ""); err != nil {
		if isStatusNotFound(err) {
			return ports.StateGone, nil
		}
		span.RecordError(err)
		span.SetStatus(codes.Error, err.Error())
		return "", err
	}

	return mapFlyState(machine.State), nil
}

// Endpoint returns the wss://<app>.fly.dev/box WebSocket endpoint and
// fly-force-instance-id routing header for a running Fly Machine.
func (p *Provider) Endpoint(ctx context.Context, ref ports.Ref) (ports.Endpoint, error) {
	ctx, span := otel.Tracer(tracerName).Start(ctx, "fly.endpoint",
		trace.WithSpanKind(trace.SpanKindClient),
		trace.WithAttributes(attribute.String("provider", ProviderID)),
	)
	defer span.End()

	if err := ctx.Err(); err != nil {
		span.RecordError(err)
		span.SetStatus(codes.Error, err.Error())
		return ports.Endpoint{}, err
	}

	app, id, err := splitProviderRef(ref)
	if err != nil {
		span.RecordError(err)
		span.SetStatus(codes.Error, err.Error())
		return ports.Endpoint{}, err
	}
	p.rememberApp(app)

	var machine flyMachine
	path := "/apps/" + url.PathEscape(app) + "/machines/" + url.PathEscape(id)
	if err := p.doJSON(ctx, http.MethodGet, path, nil, &machine, ""); err != nil {
		mapped := mapNotFoundErr(err)
		span.RecordError(mapped)
		span.SetStatus(codes.Error, mapped.Error())
		return ports.Endpoint{}, mapped
	}

	if st := mapFlyState(machine.State); st != ports.StateRunning {
		err := fmt.Errorf("fly: machine %s/%s is %s: %w", app, id, st, ports.ErrComputerNotRunning)
		span.RecordError(err)
		span.SetStatus(codes.Error, err.Error())
		return ports.Endpoint{}, err
	}

	return ports.Endpoint{
		URL: "wss://" + app + ".fly.dev/box",
		Headers: map[string]string{
			HeaderForceInstanceID: id,
		},
	}, nil
}

// List implements ports.ProviderLister, returning all non-destroyed Fly Machines
// matching every key/value pair in labels for orphan cleanup sweeps.
func (p *Provider) List(ctx context.Context, labels map[string]string) ([]ports.MachineInfo, error) {
	ctx, span := otel.Tracer(tracerName).Start(ctx, "fly.list",
		trace.WithSpanKind(trace.SpanKindClient),
		trace.WithAttributes(attribute.String("provider", ProviderID)),
	)
	defer span.End()

	if err := ctx.Err(); err != nil {
		span.RecordError(err)
		span.SetStatus(codes.Error, err.Error())
		return nil, err
	}

	apps := p.appsForList(ctx, labels)
	if len(apps) == 0 {
		return nil, nil
	}

	query := url.Values{}
	if len(labels) > 0 {
		keys := make([]string, 0, len(labels))
		for k := range labels {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		for _, k := range keys {
			query.Set("metadata."+k, labels[k])
		}
	}
	encodedQuery := query.Encode()

	var out []ports.MachineInfo
	for _, app := range apps {
		path := "/apps/" + url.PathEscape(app) + "/machines"
		if encodedQuery != "" {
			path += "?" + encodedQuery
		}
		var machines []flyMachine
		if err := p.doJSON(ctx, http.MethodGet, path, nil, &machines, ""); err != nil {
			if isStatusNotFound(err) {
				continue
			}
			span.RecordError(err)
			span.SetStatus(codes.Error, err.Error())
			return nil, err
		}
		for _, m := range machines {
			st := mapFlyState(m.State)
			if st == ports.StateGone {
				continue
			}
			if !labelsMatch(m.Config.Metadata, labels) {
				continue
			}
			out = append(out, ports.MachineInfo{
				Ref: ports.Ref{
					Provider:    ProviderID,
					ProviderRef: app + "/" + m.ID,
					Region:      m.Region,
				},
				State:     st,
				Labels:    maps.Clone(m.Config.Metadata),
				CreatedAt: parseFlyTimestamp(m.CreatedAt),
			})
		}
	}

	sort.Slice(out, func(i, j int) bool {
		return out[i].Ref.ProviderRef < out[j].Ref.ProviderRef
	})
	return out, nil
}

// AppFor returns the deterministic Fly app name mapped to account.
func (p *Provider) AppFor(account string) string {
	return p.appFor(account)
}

// AppNameForAccount derives the deterministic, DNS-safe Fly app name for an account.
func AppNameForAccount(prefix, account string) string {
	p := sanitizeDNSLabel(strings.TrimSpace(prefix))
	if p == "" {
		p = DefaultAppPrefix
	}
	raw := strings.TrimSpace(account)
	if raw == "" {
		raw = "default"
	}
	clean := sanitizeDNSLabel(raw)
	if clean == raw && clean != "" && len(p)+1+len(clean) <= maxFlyAppNameLen {
		return p + "-" + clean
	}
	hash := shortSHA256(raw)
	budget := maxFlyAppNameLen - len(p) - 1 - len(hash) - 1
	if clean == "" || budget <= 0 {
		return p + "-" + hash
	}
	if len(clean) > budget {
		clean = strings.TrimRight(clean[:budget], "-")
	}
	if clean == "" {
		return p + "-" + hash
	}
	return p + "-" + clean + "-" + hash
}

func (p *Provider) appFor(account string) string {
	return AppNameForAccount(p.appPrefix, account)
}

func (p *Provider) ensureApp(ctx context.Context, app string) error {
	p.mu.RLock()
	_, verified := p.verifiedApps[app]
	p.mu.RUnlock()
	if verified {
		return nil
	}

	getPath := "/apps/" + url.PathEscape(app)
	err := p.doJSON(ctx, http.MethodGet, getPath, nil, nil, "")
	if err == nil {
		p.markAppVerified(app)
		return nil
	}
	if !isStatusNotFound(err) {
		return err
	}

	createReq := flyCreateAppRequest{
		AppName: app,
		OrgSlug: p.orgSlug,
	}
	if err := p.doJSON(ctx, http.MethodPost, "/apps", createReq, nil, "hugo-app-"+app); err != nil {
		var apiErr *apiStatusError
		if errors.As(err, &apiErr) && (apiErr.status == http.StatusConflict || apiErr.status == http.StatusUnprocessableEntity) {
			p.markAppVerified(app)
			return nil
		}
		return err
	}
	p.markAppVerified(app)
	return nil
}

func (p *Provider) findMachineByName(ctx context.Context, app, machineName string) (flyMachine, bool, error) {
	path := "/apps/" + url.PathEscape(app) + "/machines?name=" + url.QueryEscape(machineName)
	var machines []flyMachine
	if err := p.doJSON(ctx, http.MethodGet, path, nil, &machines, ""); err != nil {
		if isStatusNotFound(err) {
			return flyMachine{}, false, nil
		}
		return flyMachine{}, false, err
	}
	for _, m := range machines {
		if m.Name == machineName && mapFlyState(m.State) != ports.StateGone {
			return m, true, nil
		}
	}
	return flyMachine{}, false, nil
}

func (p *Provider) ensureExistingRunning(ctx context.Context, app string, m flyMachine) error {
	switch mapFlyState(m.State) {
	case ports.StateStopped, ports.StatePaused:
		path := "/apps/" + url.PathEscape(app) + "/machines/" + url.PathEscape(m.ID) + "/start"
		return mapNotFoundErr(p.doJSON(ctx, http.MethodPost, path, nil, nil, ""))
	default:
		return nil
	}
}

func (p *Provider) ensureVolume(ctx context.Context, app, computerID, region string) (flyVolume, error) {
	volName := volumeNameFor(computerID)
	listPath := "/apps/" + url.PathEscape(app) + "/volumes"
	var volumes []flyVolume
	if err := p.doJSON(ctx, http.MethodGet, listPath, nil, &volumes, ""); err != nil {
		if !isStatusNotFound(err) {
			return flyVolume{}, err
		}
	} else {
		for _, v := range volumes {
			if v.Name != volName || strings.EqualFold(v.State, "destroyed") {
				continue
			}
			if region != "" && v.Region != "" && v.Region != region {
				continue
			}
			return v, nil
		}
	}

	req := flyCreateVolumeRequest{
		Name:   volName,
		Region: region,
		SizeGB: p.volumeSizeGB,
	}
	var created flyVolume
	idempKey := "hugo-vol-" + app + "-" + volName
	if err := p.doJSON(ctx, http.MethodPost, listPath, req, &created, idempKey); err != nil {
		return flyVolume{}, err
	}
	if strings.TrimSpace(created.ID) == "" {
		return flyVolume{}, fmt.Errorf("fly: create volume returned empty volume id: %w", ports.ErrProviderUnavailable)
	}
	return created, nil
}

func (p *Provider) recordCreatedMachine(app string, m flyMachine, fallbackRegion string) ports.Ref {
	p.rememberApp(app)
	region := strings.TrimSpace(m.Region)
	if region == "" {
		region = fallbackRegion
	}
	ref := ports.Ref{
		Provider:    ProviderID,
		ProviderRef: app + "/" + m.ID,
		Region:      region,
	}
	if len(m.Config.Mounts) > 0 {
		vols := make([]string, 0, len(m.Config.Mounts))
		for _, mt := range m.Config.Mounts {
			if v := strings.TrimSpace(mt.Volume); v != "" {
				vols = append(vols, v)
			}
		}
		if len(vols) > 0 {
			p.rememberMachineVolumes(ref.ProviderRef, vols)
		}
	}
	return ref
}

func (p *Provider) rememberApp(app string) {
	if app == "" {
		return
	}
	p.mu.Lock()
	p.knownApps[app] = struct{}{}
	p.mu.Unlock()
}

func (p *Provider) markAppVerified(app string) {
	if app == "" {
		return
	}
	p.mu.Lock()
	p.knownApps[app] = struct{}{}
	p.verifiedApps[app] = struct{}{}
	p.mu.Unlock()
}

func (p *Provider) rememberMachineVolumes(providerRef string, vols []string) {
	if providerRef == "" || len(vols) == 0 {
		return
	}
	p.mu.Lock()
	existing := p.machineVolumes[providerRef]
	seen := make(map[string]struct{}, len(existing)+len(vols))
	merged := make([]string, 0, len(existing)+len(vols))
	for _, v := range existing {
		if v != "" {
			if _, ok := seen[v]; !ok {
				seen[v] = struct{}{}
				merged = append(merged, v)
			}
		}
	}
	for _, v := range vols {
		if v != "" {
			if _, ok := seen[v]; !ok {
				seen[v] = struct{}{}
				merged = append(merged, v)
			}
		}
	}
	p.machineVolumes[providerRef] = merged
	p.mu.Unlock()
}

func (p *Provider) cachedVolumes(providerRef string) []string {
	p.mu.RLock()
	vols := append([]string(nil), p.machineVolumes[providerRef]...)
	p.mu.RUnlock()
	return vols
}

func (p *Provider) forgetMachineVolumes(providerRef string) {
	p.mu.Lock()
	delete(p.machineVolumes, providerRef)
	p.mu.Unlock()
}

func (p *Provider) appsForList(ctx context.Context, labels map[string]string) []string {
	if labels != nil {
		if acct := strings.TrimSpace(labels["account"]); acct != "" {
			return []string{p.appFor(acct)}
		}
		if acct := strings.TrimSpace(labels["account_id"]); acct != "" {
			return []string{p.appFor(acct)}
		}
	}
	if acct := strings.TrimSpace(accountFromCtx(ctx)); acct != "" {
		return []string{p.appFor(acct)}
	}

	p.mu.RLock()
	apps := make([]string, 0, len(p.knownApps))
	for app := range p.knownApps {
		apps = append(apps, app)
	}
	p.mu.RUnlock()
	sort.Strings(apps)
	return apps
}

func (p *Provider) resolveToken(ctx context.Context) (string, error) {
	if p.apiTokenRef != "" && p.secrets != nil {
		val, err := p.secrets.Get(ctx, p.apiTokenRef)
		if err != nil {
			if p.apiToken != "" {
				return p.apiToken, nil
			}
			return "", fmt.Errorf("fly: resolve api token secret %q: %w", p.apiTokenRef, ErrAuth)
		}
		if trimmed := strings.TrimSpace(val); trimmed != "" {
			return trimmed, nil
		}
	}
	if p.apiToken != "" {
		return p.apiToken, nil
	}
	if p.requireAuth {
		return "", fmt.Errorf("fly: missing API token: %w", ErrAuth)
	}
	return "", nil
}

func (p *Provider) doJSON(ctx context.Context, method, path string, reqBody any, respBody any, idempotencyKey string) error {
	token, err := p.resolveToken(ctx)
	if err != nil {
		return err
	}

	var bodyReader io.Reader
	if reqBody != nil {
		encoded, mErr := json.Marshal(reqBody)
		if mErr != nil {
			return fmt.Errorf("fly: marshal %s %s request: %w", method, path, mErr)
		}
		bodyReader = bytes.NewReader(encoded)
	}

	req, err := http.NewRequestWithContext(ctx, method, p.baseURL+path, bodyReader)
	if err != nil {
		return fmt.Errorf("fly: build %s request: %w", method, err)
	}
	req.Header.Set("Accept", "application/json")
	if reqBody != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	if idempotencyKey != "" {
		req.Header.Set("Idempotency-Key", idempotencyKey)
	}

	resp, err := p.client.Do(req)
	if err != nil {
		if ctxErr := ctx.Err(); ctxErr != nil {
			return ctxErr
		}
		return fmt.Errorf("fly: %s %s: %s: %w", method, sanitizePathForError(path), scrubToken(err.Error(), token), ports.ErrProviderUnavailable)
	}
	defer func() {
		_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 4096))
		_ = resp.Body.Close()
	}()

	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		rawErr, _ := io.ReadAll(io.LimitReader(resp.Body, maxErrorBodyBytes))
		return classifyHTTPError(method, sanitizePathForError(path), resp.StatusCode, rawErr, token)
	}

	if respBody == nil || resp.StatusCode == http.StatusNoContent {
		return nil
	}

	raw, err := io.ReadAll(io.LimitReader(resp.Body, maxJSONResponseBytes))
	if err != nil {
		if ctxErr := ctx.Err(); ctxErr != nil {
			return ctxErr
		}
		return fmt.Errorf("fly: read %s %s response: %w", method, sanitizePathForError(path), ports.ErrProviderUnavailable)
	}
	if len(bytes.TrimSpace(raw)) == 0 {
		return nil
	}
	if err := json.Unmarshal(raw, respBody); err != nil {
		return fmt.Errorf("fly: decode %s %s response: %s: %w", method, sanitizePathForError(path), scrubToken(err.Error(), token), ports.ErrProviderUnavailable)
	}
	return nil
}

func (p *Provider) logEvent(ctx context.Context, accountID, botID, runID, outcome string, extra ...slog.Attr) {
	attrs := make([]any, 0, 5+len(extra))
	attrs = append(attrs,
		slog.String("account_id", accountID),
		slog.String("bot_id", botID),
		slog.String("run_id", runID),
		slog.String("outcome", outcome),
		slog.String("provider", ProviderID),
	)
	for _, a := range extra {
		attrs = append(attrs, a)
	}
	p.logger.InfoContext(ctx, logEventName, attrs...)
}

type apiStatusError struct {
	method  string
	path    string
	status  int
	message string
	target  error
}

func (e *apiStatusError) Error() string {
	if e.message != "" {
		return fmt.Sprintf("fly: %s %s returned HTTP %d: %s", e.method, e.path, e.status, e.message)
	}
	return fmt.Sprintf("fly: %s %s returned HTTP %d", e.method, e.path, e.status)
}

func (e *apiStatusError) Unwrap() error {
	return e.target
}

func classifyHTTPError(method, path string, status int, body []byte, token string, extraSecrets ...string) error {
	var target error
	var msg string
	switch {
	case status == http.StatusUnauthorized:
		target = ErrAuth
		msg = "authentication failed"
	case status == http.StatusForbidden:
		target = ErrAuth
		msg = "authorization failed"
	case status == http.StatusTooManyRequests:
		target = ports.ErrProviderRateLimited
	case status >= 500:
		target = ports.ErrProviderUnavailable
	}

	if msg == "" {
		msg = extractFlyErrorMessage(body)
		msg = scrubSecrets(msg, append([]string{token}, extraSecrets...)...)
		if len(msg) > 256 {
			msg = msg[:256]
		}
	}

	return &apiStatusError{
		method:  method,
		path:    path,
		status:  status,
		message: msg,
		target:  target,
	}
}

func extractFlyErrorMessage(body []byte) string {
	trimmed := bytes.TrimSpace(body)
	if len(trimmed) == 0 {
		return ""
	}
	var payload struct {
		Error   string `json:"error"`
		Message string `json:"message"`
	}
	if err := json.Unmarshal(trimmed, &payload); err == nil {
		if s := strings.TrimSpace(payload.Error); s != "" {
			return s
		}
		if s := strings.TrimSpace(payload.Message); s != "" {
			return s
		}
	}
	return strings.TrimSpace(string(trimmed))
}

func scrubSecrets(s string, secrets ...string) string {
	out := telemetry.ScrubString(s, true)
	for _, secret := range secrets {
		if secret != "" {
			out = strings.ReplaceAll(out, secret, telemetry.RedactedPlaceholder)
		}
	}
	return out
}

func scrubToken(s, token string) string {
	return scrubSecrets(s, token)
}

func scrubErrSecret(err error, secret string) error {
	if err == nil || secret == "" {
		return err
	}
	var apiErr *apiStatusError
	if errors.As(err, &apiErr) {
		apiErr.message = scrubSecrets(apiErr.message, secret)
		return err
	}
	return err
}

func sanitizePathForError(path string) string {
	if idx := strings.IndexByte(path, '?'); idx >= 0 {
		return path[:idx]
	}
	return path
}

func isStatusNotFound(err error) bool {
	var apiErr *apiStatusError
	return errors.As(err, &apiErr) && apiErr.status == http.StatusNotFound
}

func mapNotFoundErr(err error) error {
	if isStatusNotFound(err) {
		return fmt.Errorf("%s: %w", err.Error(), ports.ErrComputerNotFound)
	}
	return err
}

func normalizeBaseURL(raw string) (string, string, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		trimmed = DefaultBaseURL
	}
	u, err := url.Parse(trimmed)
	if err != nil {
		return "", "", fmt.Errorf("fly: invalid base_url: %w", ports.ErrInvalidInput)
	}
	if u.Scheme != "http" && u.Scheme != "https" {
		return "", "", fmt.Errorf("fly: base_url scheme must be http or https: %w", ports.ErrInvalidInput)
	}
	if u.Host == "" {
		return "", "", fmt.Errorf("fly: base_url host is required: %w", ports.ErrInvalidInput)
	}
	if u.User != nil {
		return "", "", fmt.Errorf("fly: base_url must not contain embedded userinfo credentials: %w", ports.ErrInvalidInput)
	}
	u.RawQuery = ""
	u.Fragment = ""
	u.Path = strings.TrimRight(u.Path, "/")
	if !strings.HasSuffix(u.Path, "/v1") {
		u.Path += "/v1"
	}
	return u.String(), strings.ToLower(u.Hostname()), nil
}

func isLocalOrFakeHost(host string) bool {
	switch host {
	case "localhost", "127.0.0.1", "::1", "hugo-fakes", "fakes":
		return true
	}
	return strings.HasSuffix(host, ".localtest.me") || strings.HasSuffix(host, ".localhost")
}

func splitProviderRef(ref ports.Ref) (app, machineID string, err error) {
	if ref.Provider != "" && ref.Provider != ProviderID {
		return "", "", fmt.Errorf("fly: unexpected provider %q: %w", ref.Provider, ports.ErrInvalidInput)
	}
	raw := strings.TrimSpace(ref.ProviderRef)
	parts := strings.Split(raw, "/")
	if len(parts) != 2 {
		return "", "", fmt.Errorf("fly: invalid provider_ref %q (expected <app>/<machine_id>): %w", raw, ports.ErrInvalidInput)
	}
	app = strings.TrimSpace(parts[0])
	machineID = strings.TrimSpace(parts[1])
	if app == "" || machineID == "" || app == "." || app == ".." || machineID == "." || machineID == ".." {
		return "", "", fmt.Errorf("fly: invalid provider_ref %q: %w", raw, ports.ErrInvalidInput)
	}
	return app, machineID, nil
}

func guestFor(size ports.ComputerSize) (flyMachineGuest, error) {
	switch size {
	case "", ports.ComputerSizeStandard:
		return flyMachineGuest{CPUKind: "shared", CPUs: 4, MemoryMB: 8192}, nil
	case ports.ComputerSizeSmall:
		return flyMachineGuest{CPUKind: "shared", CPUs: 2, MemoryMB: 4096}, nil
	case ports.ComputerSizeLarge:
		return flyMachineGuest{CPUKind: "shared", CPUs: 8, MemoryMB: 16384}, nil
	default:
		return flyMachineGuest{}, fmt.Errorf("fly: unsupported computer size %q: %w", size, ports.ErrInvalidInput)
	}
}

func mapFlyState(state string) ports.State {
	switch strings.ToLower(strings.TrimSpace(state)) {
	case "started", "running":
		return ports.StateRunning
	case "created", "starting", "replacing":
		return ports.StateCreating
	case "stopped", "stopping":
		return ports.StateStopped
	case "suspended", "suspending":
		return ports.StatePaused
	case "destroyed", "destroying":
		return ports.StateGone
	default:
		return ports.StateError
	}
}

func buildMetadata(spec ports.Spec, account string) map[string]string {
	meta := make(map[string]string, len(spec.Labels)+4)
	for k, v := range spec.Labels {
		meta[k] = v
	}
	if _, ok := meta["hugo.managed"]; !ok {
		meta["hugo.managed"] = "true"
	}
	if _, ok := meta["computer_id"]; !ok && strings.TrimSpace(spec.ComputerID) != "" {
		meta["computer_id"] = strings.TrimSpace(spec.ComputerID)
	}
	if _, ok := meta["account_id"]; !ok && account != "" {
		meta["account_id"] = account
	}
	if _, ok := meta["bot_id"]; !ok && strings.TrimSpace(spec.BotID) != "" {
		meta["bot_id"] = strings.TrimSpace(spec.BotID)
	}
	return meta
}

func accountFromCtx(ctx context.Context) string {
	acct, _ := ports.AccountFromContext(ctx)
	return strings.TrimSpace(acct)
}

func accountFromSpec(ctx context.Context, labels map[string]string) string {
	if labels != nil {
		if a := strings.TrimSpace(labels["account"]); a != "" {
			return a
		}
		if a := strings.TrimSpace(labels["account_id"]); a != "" {
			return a
		}
	}
	if a := strings.TrimSpace(accountFromCtx(ctx)); a != "" {
		return a
	}
	return "default"
}

func machineNameFor(computerID string) string {
	raw := strings.TrimSpace(computerID)
	clean := sanitizeDNSLabel(raw)
	if clean == raw && clean != "" && len("hugo-")+len(clean) <= maxFlyMachineNameLen {
		return "hugo-" + clean
	}
	hash := shortSHA256(raw)
	budget := maxFlyMachineNameLen - len("hugo-") - len(hash) - 1
	if clean == "" || budget <= 0 {
		return "hugo-" + hash
	}
	if len(clean) > budget {
		clean = strings.TrimRight(clean[:budget], "-")
	}
	if clean == "" {
		return "hugo-" + hash
	}
	return "hugo-" + clean + "-" + hash
}

func volumeNameFor(computerID string) string {
	raw := strings.TrimSpace(computerID)
	clean := sanitizeVolumeSegment(raw)
	if clean == raw && clean != "" && len("hugo_")+len(clean) <= maxFlyVolumeNameLen {
		return "hugo_" + clean
	}
	hash := shortSHA256(raw)
	budget := maxFlyVolumeNameLen - len("hugo_") - len(hash) - 1
	if clean == "" || budget <= 0 {
		return "hugo_" + hash
	}
	if len(clean) > budget {
		clean = strings.TrimRight(clean[:budget], "_")
	}
	if clean == "" {
		return "hugo_" + hash
	}
	return "hugo_" + clean + "_" + hash
}

func sanitizeDNSLabel(raw string) string {
	var b strings.Builder
	b.Grow(len(raw))
	lastDash := false
	for _, r := range strings.ToLower(strings.TrimSpace(raw)) {
		if (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') {
			b.WriteRune(r)
			lastDash = false
		} else if b.Len() > 0 && !lastDash {
			b.WriteByte('-')
			lastDash = true
		}
	}
	return strings.Trim(b.String(), "-")
}

func sanitizeVolumeSegment(raw string) string {
	var b strings.Builder
	b.Grow(len(raw))
	lastUnderscore := false
	for _, r := range strings.ToLower(strings.TrimSpace(raw)) {
		if (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') {
			b.WriteRune(r)
			lastUnderscore = false
		} else if b.Len() > 0 && !lastUnderscore {
			b.WriteByte('_')
			lastUnderscore = true
		}
	}
	return strings.Trim(b.String(), "_")
}

func shortSHA256(s string) string {
	sum := sha256.Sum256([]byte(s))
	return hex.EncodeToString(sum[:4])
}

func labelsMatch(have, want map[string]string) bool {
	for k, v := range want {
		if have[k] != v {
			return false
		}
	}
	return true
}

func parseFlyTimestamp(raw string) time.Time {
	s := strings.TrimSpace(raw)
	if s == "" {
		return time.Time{}
	}
	if ts, err := time.Parse(time.RFC3339Nano, s); err == nil {
		return ts.UTC()
	}
	if ts, err := time.Parse(time.RFC3339, s); err == nil {
		return ts.UTC()
	}
	return time.Time{}
}

// Fly Machines v1 REST wire structs (internal vendor client payloads).

type flyCreateAppRequest struct {
	AppName string `json:"app_name"`
	OrgSlug string `json:"org_slug,omitempty"`
}

type flyCreateVolumeRequest struct {
	Name   string `json:"name"`
	Region string `json:"region,omitempty"`
	SizeGB int    `json:"size_gb,omitempty"`
}

type flyVolume struct {
	ID     string `json:"id"`
	Name   string `json:"name"`
	App    string `json:"app,omitempty"`
	Region string `json:"region,omitempty"`
	SizeGB int    `json:"size_gb,omitempty"`
	State  string `json:"state,omitempty"`
}

type flyMachineGuest struct {
	CPUKind  string `json:"cpu_kind"`
	CPUs     int    `json:"cpus"`
	MemoryMB int    `json:"memory_mb"`
}

type flyMachineMount struct {
	Volume string `json:"volume"`
	Path   string `json:"path"`
}

type flyServicePort struct {
	Port     int      `json:"port"`
	Handlers []string `json:"handlers,omitempty"`
}

type flyMachineService struct {
	Protocol     string           `json:"protocol"`
	InternalPort int              `json:"internal_port"`
	Ports        []flyServicePort `json:"ports,omitempty"`
}

type flyRestartPolicy struct {
	Policy string `json:"policy"`
}

type flyMachineConfig struct {
	Image    string              `json:"image,omitempty"`
	Guest    flyMachineGuest     `json:"guest"`
	Env      map[string]string   `json:"env,omitempty"`
	Mounts   []flyMachineMount   `json:"mounts,omitempty"`
	Metadata map[string]string   `json:"metadata,omitempty"`
	Services []flyMachineService `json:"services,omitempty"`
	Restart  *flyRestartPolicy   `json:"restart,omitempty"`
}

type flyCreateMachineRequest struct {
	Name   string           `json:"name,omitempty"`
	Region string           `json:"region,omitempty"`
	Config flyMachineConfig `json:"config"`
}

type flyMachine struct {
	ID         string           `json:"id"`
	Name       string           `json:"name"`
	State      string           `json:"state"`
	Region     string           `json:"region"`
	InstanceID string           `json:"instance_id,omitempty"`
	CreatedAt  string           `json:"created_at,omitempty"`
	UpdatedAt  string           `json:"updated_at,omitempty"`
	Config     flyMachineConfig `json:"config"`
}
