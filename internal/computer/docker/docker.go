// Package docker implements ports.Provider and ports.ProviderLister against the
// local Docker Engine REST API. Each companion computer runs in a dedicated
// container backed by a persistent named volume mounted at /home/hugo, exposes
// hugo-boxd (7718/tcp) exclusively on loopback, and carries cleanup labels for
// the lifecycle orphan sweeper.
package docker

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/url"
	"os"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/hugo-ai/hugo/internal/buildinfo"
	"github.com/hugo-ai/hugo/internal/telemetry"
	"github.com/hugo-ai/hugo/pkg/ports"
	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/codes"
	"go.opentelemetry.io/otel/trace"
)

const (
	// ProviderID is the stable ports.Provider identifier for local Docker computers.
	ProviderID = "docker"

	// DefaultSocketPath is the standard local Docker Engine Unix domain socket.
	DefaultSocketPath = "/var/run/docker.sock"

	// DefaultRegion is the region identifier reported for local Docker computers.
	DefaultRegion = "local"

	// DefaultLoopbackHost is the host IP bound for container hugo-boxd endpoints.
	DefaultLoopbackHost = "127.0.0.1"

	// BoxPort is the internal TCP port served by hugo-boxd inside the computer image.
	BoxPort = 7718

	// DefaultStopTimeout bounds graceful container stop before SIGKILL.
	DefaultStopTimeout = 10 * time.Second

	// LabelManaged marks Docker containers and volumes owned by HUGO for orphan cleanup sweeps.
	LabelManaged = "hugo.managed"
	// LabelProvider identifies the HUGO computer provider ("docker").
	LabelProvider = "hugo.provider"
	// LabelComputerID records the HUGO computer ULID on containers and volumes.
	LabelComputerID = "computer_id"
	// LabelAccountID records the owning tenant account ID when supplied in Spec.Labels.
	LabelAccountID = "account_id"
	// LabelBotID records the primary bot ID assigned to the computer.
	LabelBotID = "bot_id"
	// LabelVolume records the named Docker volume mounted at /home/hugo so Destroy cleans it up.
	LabelVolume = "hugo.volume"

	boxPortSpec     = "7718/tcp"
	boxListenAddr   = "0.0.0.0:7718"
	logEventName    = "box.prov_docker"
	tracerName      = "hugo.computer.docker"
	envDockerSocket = "HUGO_DOCKER_SOCKET"
	envDockerHost   = "DOCKER_HOST"
	maxDockerName   = 63
	maxErrorBody    = 256
	maxResponseBody = 4 << 20
)

// Config configures a local Docker ports.Provider.
type Config struct {
	// Host is the Docker Engine endpoint (e.g. "unix:///var/run/docker.sock",
	// "/var/run/docker.sock", "http://127.0.0.1:2375", or "tcp://127.0.0.1:2375").
	// When empty, resolved from HUGO_DOCKER_SOCKET, DOCKER_HOST, or DefaultSocketPath.
	Host string

	// APIVersion optionally prefixes Docker Engine API paths (e.g. "v1.45").
	// When empty, unversioned Engine API paths are used.
	APIVersion string

	// DefaultImage is used when Spec.Image is empty.
	// Defaults to "hugo-computer:" + buildinfo.FullVersion().
	DefaultImage string

	// LoopbackHost is the host loopback IP bound for 7718/tcp port mappings.
	// Defaults to DefaultLoopbackHost ("127.0.0.1") and must be a loopback IP.
	LoopbackHost string

	// StopTimeout overrides DefaultStopTimeout when positive.
	StopTimeout time.Duration

	// DisablePull prevents automatic POST /images/create pulls when an image is
	// not found locally.
	DisablePull bool

	// HTTPClient optionally overrides the HTTP client used to talk to Docker.
	// When nil, a dedicated client targeting Host is constructed.
	HTTPClient *http.Client

	// Clock overrides time.Now (defaults to ports.RealClock{}).
	Clock ports.Clock

	// Logger receives structured box.prov_docker logs (defaults to slog.Default()).
	Logger *slog.Logger

	// Getenv overrides os.Getenv when resolving HUGO_DOCKER_SOCKET / DOCKER_HOST.
	Getenv func(string) string
}

// Provider implements ports.Provider and ports.ProviderLister against the local
// Docker Engine API.
type Provider struct {
	baseURL      string
	safeEndpoint string
	apiPrefix    string
	defaultImage string
	loopbackHost string
	stopTimeout  time.Duration
	disablePull  bool

	client    *http.Client
	transport *http.Transport
	clock     ports.Clock
	logger    *slog.Logger
	tracer    trace.Tracer

	pullMu       sync.Mutex
	volMu        sync.Mutex
	knownVolumes map[string]string
}

var (
	_ ports.Provider       = (*Provider)(nil)
	_ ports.ProviderLister = (*Provider)(nil)
)

// New constructs a local Docker computer Provider from cfg.
func New(cfg Config) (*Provider, error) {
	getenv := cfg.Getenv
	if getenv == nil {
		getenv = os.Getenv
	}

	rawHost := strings.TrimSpace(cfg.Host)
	if rawHost == "" {
		rawHost = strings.TrimSpace(getenv(envDockerSocket))
	}
	if rawHost == "" {
		rawHost = strings.TrimSpace(getenv(envDockerHost))
	}
	if rawHost == "" {
		rawHost = DefaultSocketPath
	}

	baseURL, safeEndpoint, ownedTransport, err := resolveDockerEndpoint(rawHost)
	if err != nil {
		return nil, err
	}

	loopbackHost := strings.TrimSpace(cfg.LoopbackHost)
	if loopbackHost == "" {
		loopbackHost = DefaultLoopbackHost
	}
	if !isLoopbackIP(loopbackHost) {
		return nil, fmt.Errorf("docker: loopback_host %q must be a loopback IP address: %w", loopbackHost, ports.ErrInvalidInput)
	}

	defaultImage := strings.TrimSpace(cfg.DefaultImage)
	if defaultImage == "" {
		defaultImage = "hugo-computer:" + buildinfo.FullVersion()
	}

	stopTimeout := cfg.StopTimeout
	if stopTimeout <= 0 {
		stopTimeout = DefaultStopTimeout
	}

	apiPrefix := ""
	if v := strings.Trim(strings.TrimSpace(cfg.APIVersion), "/"); v != "" {
		apiPrefix = "/" + v
	}

	client := cfg.HTTPClient
	var closeableTransport *http.Transport
	if client == nil {
		closeableTransport = ownedTransport
		client = &http.Client{
			Transport: ownedTransport,
			Timeout:   120 * time.Second,
		}
	}

	clock := cfg.Clock
	if clock == nil {
		clock = ports.RealClock{}
	}

	logger := cfg.Logger
	if logger == nil {
		logger = slog.Default()
	}

	return &Provider{
		baseURL:      baseURL,
		safeEndpoint: safeEndpoint,
		apiPrefix:    apiPrefix,
		defaultImage: defaultImage,
		loopbackHost: loopbackHost,
		stopTimeout:  stopTimeout,
		disablePull:  cfg.DisablePull,
		client:       client,
		transport:    closeableTransport,
		clock:        clock,
		logger:       logger,
		tracer:       otel.Tracer(tracerName),
		knownVolumes: make(map[string]string),
	}, nil
}

// NewFromEnv constructs a local Docker Provider using environment variables.
func NewFromEnv(getenv func(string) string) (*Provider, error) {
	return New(Config{Getenv: getenv})
}

// Close releases idle HTTP connections on the Provider's owned transport, if any.
func (p *Provider) Close() error {
	if p.transport != nil {
		p.transport.CloseIdleConnections()
	}
	return nil
}

// ID returns "docker".
func (p *Provider) ID() string {
	return ProviderID
}

// Describe returns static metadata, hardware tiers, regions, and capabilities
// for the local Docker computer provider.
func (p *Provider) Describe() ports.ProviderDescriptor {
	return ports.ProviderDescriptor{
		ID:    ProviderID,
		Label: "Local Docker",
		Credentials: []ports.ProviderCredentialField{
			{
				Key:         "docker_host",
				Label:       "Docker Host",
				Secret:      false,
				Required:    false,
				Placeholder: "unix://" + DefaultSocketPath,
			},
		},
		Sizes: []ports.ComputerSize{
			ports.ComputerSizeSmall,
			ports.ComputerSizeStandard,
			ports.ComputerSizeLarge,
		},
		Regions: []string{DefaultRegion},
		Capabilities: ports.Capabilities{
			Pause:             false,
			PersistentDisk:    true,
			BillsWhileRunning: false,
			Desktop:           true,
		},
	}
}

// Ping verifies that the configured Docker daemon is running and reachable.
func (p *Provider) Ping(ctx context.Context) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	resp, err := p.doRaw(ctx, http.MethodGet, "/_ping", nil)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 4096))
	if resp.StatusCode != http.StatusOK {
		return p.daemonUnavailableError(fmt.Errorf("ping HTTP %d", resp.StatusCode))
	}
	return nil
}

// Create provisions a persistent named volume for /home/hugo, creates and starts
// a local Docker container bound on loopback for hugo-boxd (7718/tcp), and returns its Ref.
// Retrying Create with the same Spec.ComputerID is idempotent.
func (p *Provider) Create(ctx context.Context, spec ports.Spec) (*ports.Ref, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}

	ctx, span := p.tracer.Start(ctx, "docker.create",
		trace.WithAttributes(attribute.String("provider", ProviderID)),
	)
	defer span.End()

	res, err := resourcesForSize(spec.Size)
	if err != nil {
		span.RecordError(err)
		span.SetStatus(codes.Error, err.Error())
		return nil, err
	}

	region := strings.TrimSpace(spec.Region)
	if region == "" {
		region = DefaultRegion
	}
	if region != DefaultRegion {
		err = fmt.Errorf("docker: unsupported region %q (only %q is supported): %w", region, DefaultRegion, ports.ErrInvalidInput)
		span.RecordError(err)
		span.SetStatus(codes.Error, err.Error())
		return nil, err
	}

	accountID := extractAccountID(spec.Labels)
	botID := extractBotID(spec.BotID, spec.Labels)

	if err := p.Ping(ctx); err != nil {
		span.RecordError(err)
		span.SetStatus(codes.Error, "daemon_unavailable")
		p.logOutcome(ctx, accountID, botID, "create_unavailable", slog.String("computer_id", spec.ComputerID))
		return nil, err
	}

	image := strings.TrimSpace(spec.Image)
	if image == "" {
		image = p.defaultImage
	}
	if err := p.ensureImage(ctx, image); err != nil {
		span.RecordError(err)
		span.SetStatus(codes.Error, "image_error")
		p.logOutcome(ctx, accountID, botID, "create_image_failed", slog.String("computer_id", spec.ComputerID))
		return nil, err
	}

	computerID := strings.TrimSpace(spec.ComputerID)
	nameKey := computerID
	if nameKey == "" {
		nameKey = randomHex(8)
	}
	containerName := dockerResourceName("hugo-comp", nameKey)
	volumeName := dockerResourceName("hugo-home", nameKey)

	labels := buildLabels(spec, computerID, volumeName)
	volLabels := buildVolumeLabels(spec, computerID)

	volumePreExisted, err := p.volumeExists(ctx, volumeName)
	if err != nil {
		span.RecordError(err)
		span.SetStatus(codes.Error, "volume_check_failed")
		return nil, err
	}
	if err := p.ensureVolume(ctx, volumeName, volLabels); err != nil {
		span.RecordError(err)
		span.SetStatus(codes.Error, "volume_create_failed")
		return nil, err
	}

	envList := buildContainerEnv(spec, computerID)
	stopSecs := max(int(p.stopTimeout.Seconds()), 1)

	createPayload := map[string]any{
		"Image":       image,
		"Env":         envList,
		"Labels":      labels,
		"StopTimeout": stopSecs,
		"ExposedPorts": map[string]any{
			boxPortSpec: map[string]any{},
		},
		"HostConfig": map[string]any{
			"Mounts": []map[string]any{
				{
					"Type":   "volume",
					"Source": volumeName,
					"Target": ports.BoxHomeDir,
				},
			},
			"PortBindings": map[string]any{
				boxPortSpec: []map[string]string{
					{"HostIp": p.loopbackHost, "HostPort": ""},
				},
			},
			"NanoCpus": res.nanoCPUs,
			"Memory":   res.memoryBytes,
			"RestartPolicy": map[string]any{
				"Name": "no",
			},
		},
	}

	status, body, err := p.doJSON(ctx, http.MethodPost, "/containers/create?name="+url.QueryEscape(containerName), createPayload)
	if err != nil {
		if !volumePreExisted {
			_ = p.removeVolume(context.WithoutCancel(ctx), volumeName)
		}
		span.RecordError(err)
		span.SetStatus(codes.Error, "container_create_failed")
		return nil, err
	}

	if status == http.StatusConflict {
		existing, adoptErr := p.adoptExistingContainer(ctx, containerName, computerID)
		if adoptErr != nil {
			if !volumePreExisted {
				_ = p.removeVolume(context.WithoutCancel(ctx), volumeName)
			}
			span.RecordError(adoptErr)
			span.SetStatus(codes.Error, "container_conflict")
			return nil, adoptErr
		}
		vol := volumeFromInspect(existing)
		if vol == "" {
			vol = volumeName
		}
		p.rememberVolume(existing.ID, vol)
		p.logOutcome(ctx, accountID, botID, "created_idempotent",
			slog.String("computer_id", computerID),
			slog.String("provider_ref", existing.ID),
		)
		return &ports.Ref{
			Provider:    ProviderID,
			ProviderRef: existing.ID,
			Region:      region,
		}, nil
	}

	if status != http.StatusCreated && status != http.StatusOK {
		if !volumePreExisted {
			_ = p.removeVolume(context.WithoutCancel(ctx), volumeName)
		}
		apiErr := p.apiError("create container", status, body)
		span.RecordError(apiErr)
		span.SetStatus(codes.Error, "container_create_status")
		return nil, apiErr
	}

	var createResp struct {
		ID string `json:"Id"`
	}
	if err := json.Unmarshal(body, &createResp); err != nil || strings.TrimSpace(createResp.ID) == "" {
		if !volumePreExisted {
			_ = p.removeVolume(context.WithoutCancel(ctx), volumeName)
		}
		decErr := fmt.Errorf("docker: decode create container response: invalid id")
		span.RecordError(decErr)
		span.SetStatus(codes.Error, "decode_failed")
		return nil, decErr
	}

	if err := p.startContainerRaw(ctx, createResp.ID); err != nil {
		cleanupCtx := context.WithoutCancel(ctx)
		_ = p.removeContainerRaw(cleanupCtx, createResp.ID)
		if !volumePreExisted {
			_ = p.removeVolume(cleanupCtx, volumeName)
		}
		span.RecordError(err)
		span.SetStatus(codes.Error, "container_start_failed")
		return nil, err
	}

	p.rememberVolume(createResp.ID, volumeName)
	p.logOutcome(ctx, accountID, botID, "created",
		slog.String("computer_id", computerID),
		slog.String("provider_ref", createResp.ID),
	)

	return &ports.Ref{
		Provider:    ProviderID,
		ProviderRef: createResp.ID,
		Region:      region,
	}, nil
}

// Start resumes a stopped (or paused) Docker container while preserving its
// /home/hugo named volume. Calling Start on an already-running container is a no-op.
func (p *Provider) Start(ctx context.Context, ref ports.Ref) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if err := validateRef(ref); err != nil {
		return err
	}

	ctx, span := p.tracer.Start(ctx, "docker.start",
		trace.WithAttributes(attribute.String("provider", ProviderID)),
	)
	defer span.End()

	info, err := p.inspectContainer(ctx, ref.ProviderRef)
	if err != nil {
		span.RecordError(err)
		span.SetStatus(codes.Error, "inspect_failed")
		return err
	}

	state := mapInspectState(info.State)
	switch state {
	case ports.StateRunning:
		return nil
	case ports.StatePaused:
		if err := p.unpauseContainerRaw(ctx, ref.ProviderRef); err != nil {
			span.RecordError(err)
			span.SetStatus(codes.Error, "unpause_failed")
			return err
		}
	default:
		if err := p.startContainerRaw(ctx, ref.ProviderRef); err != nil {
			span.RecordError(err)
			span.SetStatus(codes.Error, "start_failed")
			return err
		}
	}

	p.logOutcome(ctx, extractAccountID(info.Config.Labels), info.Config.Labels[LabelBotID], "started",
		slog.String("computer_id", info.Config.Labels[LabelComputerID]),
		slog.String("provider_ref", ref.ProviderRef),
	)
	return nil
}

// Stop halts a running Docker container while leaving its persistent /home/hugo
// named volume intact. Calling Stop on an already-stopped container is a no-op.
func (p *Provider) Stop(ctx context.Context, ref ports.Ref) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if err := validateRef(ref); err != nil {
		return err
	}

	ctx, span := p.tracer.Start(ctx, "docker.stop",
		trace.WithAttributes(attribute.String("provider", ProviderID)),
	)
	defer span.End()

	info, err := p.inspectContainer(ctx, ref.ProviderRef)
	if err != nil {
		span.RecordError(err)
		span.SetStatus(codes.Error, "inspect_failed")
		return err
	}

	state := mapInspectState(info.State)
	if state == ports.StateStopped {
		return nil
	}
	if state == ports.StatePaused {
		if err := p.unpauseContainerRaw(ctx, ref.ProviderRef); err != nil {
			span.RecordError(err)
			span.SetStatus(codes.Error, "unpause_before_stop_failed")
			return err
		}
	}

	stopSecs := max(int(p.stopTimeout.Seconds()), 1)
	path := fmt.Sprintf("/containers/%s/stop?t=%d", url.PathEscape(ref.ProviderRef), stopSecs)
	status, body, err := p.doJSON(ctx, http.MethodPost, path, nil)
	if err != nil {
		span.RecordError(err)
		span.SetStatus(codes.Error, "stop_failed")
		return err
	}
	if status == http.StatusNotFound {
		return ports.ErrComputerNotFound
	}
	if status != http.StatusNoContent && status != http.StatusNotModified && status != http.StatusOK {
		apiErr := p.apiError("stop container", status, body)
		span.RecordError(apiErr)
		span.SetStatus(codes.Error, "stop_status")
		return apiErr
	}

	p.logOutcome(ctx, extractAccountID(info.Config.Labels), info.Config.Labels[LabelBotID], "stopped",
		slog.String("computer_id", info.Config.Labels[LabelComputerID]),
		slog.String("provider_ref", ref.ProviderRef),
	)
	return nil
}

// Destroy permanently deletes the container and its persistent /home/hugo named volume.
// Calling Destroy on an already-destroyed container is idempotent.
func (p *Provider) Destroy(ctx context.Context, ref ports.Ref) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if err := validateRef(ref); err != nil {
		return err
	}

	ctx, span := p.tracer.Start(ctx, "docker.destroy",
		trace.WithAttributes(attribute.String("provider", ProviderID)),
	)
	defer span.End()

	var (
		volName    string
		accountID  string
		botID      string
		computerID string
	)

	info, err := p.inspectContainer(ctx, ref.ProviderRef)
	if err == nil {
		volName = volumeFromInspect(info)
		accountID = extractAccountID(info.Config.Labels)
		botID = info.Config.Labels[LabelBotID]
		computerID = info.Config.Labels[LabelComputerID]
		if volName != "" {
			p.rememberVolume(ref.ProviderRef, volName)
		}
	} else if !errors.Is(err, ports.ErrComputerNotFound) {
		span.RecordError(err)
		span.SetStatus(codes.Error, "inspect_failed")
		return err
	}

	if volName == "" {
		volName = p.lookupKnownVolume(ref.ProviderRef)
	}

	if err := p.removeContainerRaw(ctx, ref.ProviderRef); err != nil {
		span.RecordError(err)
		span.SetStatus(codes.Error, "remove_container_failed")
		return err
	}

	if volName != "" {
		if err := p.removeVolume(ctx, volName); err != nil {
			span.RecordError(err)
			span.SetStatus(codes.Error, "remove_volume_failed")
			return err
		}
	}
	p.forgetVolume(ref.ProviderRef)

	p.logOutcome(ctx, accountID, botID, "destroyed",
		slog.String("computer_id", computerID),
		slog.String("provider_ref", ref.ProviderRef),
	)
	return nil
}

// State reports the container's current lifecycle state without mutating it.
// A destroyed or non-existent container reports ports.StateGone with a nil error.
func (p *Provider) State(ctx context.Context, ref ports.Ref) (ports.State, error) {
	if err := ctx.Err(); err != nil {
		return "", err
	}
	if err := validateRef(ref); err != nil {
		return "", err
	}

	ctx, span := p.tracer.Start(ctx, "docker.state",
		trace.WithAttributes(attribute.String("provider", ProviderID)),
	)
	defer span.End()

	info, err := p.inspectContainer(ctx, ref.ProviderRef)
	if err != nil {
		if errors.Is(err, ports.ErrComputerNotFound) {
			return ports.StateGone, nil
		}
		span.RecordError(err)
		span.SetStatus(codes.Error, "state_failed")
		return "", err
	}

	return mapInspectState(info.State), nil
}

// Endpoint returns the loopback WebSocket URL (ws://127.0.0.1:<port>/box) for
// reaching hugo-boxd on a running container.
func (p *Provider) Endpoint(ctx context.Context, ref ports.Ref) (ports.Endpoint, error) {
	if err := ctx.Err(); err != nil {
		return ports.Endpoint{}, err
	}
	if err := validateRef(ref); err != nil {
		return ports.Endpoint{}, err
	}

	ctx, span := p.tracer.Start(ctx, "docker.endpoint",
		trace.WithAttributes(attribute.String("provider", ProviderID)),
	)
	defer span.End()

	info, err := p.inspectContainer(ctx, ref.ProviderRef)
	if err != nil {
		span.RecordError(err)
		span.SetStatus(codes.Error, "inspect_failed")
		return ports.Endpoint{}, err
	}

	if mapInspectState(info.State) != ports.StateRunning {
		return ports.Endpoint{}, ports.ErrComputerNotRunning
	}

	bindings := info.NetworkSettings.Ports[boxPortSpec]
	if len(bindings) == 0 {
		return ports.Endpoint{}, fmt.Errorf("docker: container %s has no port mapping for %s", shortID(ref.ProviderRef), boxPortSpec)
	}

	var chosenHostIP, chosenPort string
	for _, b := range bindings {
		portStr := strings.TrimSpace(b.HostPort)
		if portStr == "" {
			continue
		}
		portNum, convErr := strconv.Atoi(portStr)
		if convErr != nil || portNum <= 0 || portNum > 65535 {
			continue
		}
		hostIP := strings.TrimSpace(b.HostIP)
		if hostIP == "" {
			hostIP = p.loopbackHost
		}
		if !isLoopbackIP(hostIP) {
			return ports.Endpoint{}, fmt.Errorf("docker: container %s exposes %s on non-loopback address %q", shortID(ref.ProviderRef), boxPortSpec, hostIP)
		}
		chosenHostIP = hostIP
		chosenPort = strconv.Itoa(portNum)
		break
	}
	if chosenPort == "" {
		return ports.Endpoint{}, fmt.Errorf("docker: container %s has no valid host port mapping for %s", shortID(ref.ProviderRef), boxPortSpec)
	}

	return ports.Endpoint{
		URL: "ws://" + net.JoinHostPort(chosenHostIP, chosenPort) + "/box",
	}, nil
}

// List implements ports.ProviderLister for orphan cleanup sweeps, returning all
// HUGO Docker provider containers matching every key/value pair in labels.
func (p *Provider) List(ctx context.Context, labels map[string]string) ([]ports.MachineInfo, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}

	ctx, span := p.tracer.Start(ctx, "docker.list",
		trace.WithAttributes(attribute.String("provider", ProviderID)),
	)
	defer span.End()

	required := make(map[string]string, len(labels)+1)
	for k, v := range labels {
		required[k] = v
	}
	required[LabelProvider] = ProviderID

	labelFilters := make([]string, 0, len(required))
	for k, v := range required {
		labelFilters = append(labelFilters, k+"="+v)
	}
	sort.Strings(labelFilters)

	filterJSON, err := json.Marshal(map[string][]string{"label": labelFilters})
	if err != nil {
		return nil, err
	}

	q := url.Values{}
	q.Set("all", "true")
	q.Set("filters", string(filterJSON))

	status, body, err := p.doJSON(ctx, http.MethodGet, "/containers/json?"+q.Encode(), nil)
	if err != nil {
		span.RecordError(err)
		span.SetStatus(codes.Error, "list_failed")
		return nil, err
	}
	if status != http.StatusOK {
		apiErr := p.apiError("list containers", status, body)
		span.RecordError(apiErr)
		span.SetStatus(codes.Error, "list_status")
		return nil, apiErr
	}

	var raw []dockerContainerSummary
	if err := json.Unmarshal(body, &raw); err != nil {
		return nil, fmt.Errorf("docker: decode container list: %w", err)
	}

	out := make([]ports.MachineInfo, 0, len(raw))
	for _, c := range raw {
		if !labelsMatch(c.Labels, required) {
			continue
		}
		var createdAt time.Time
		if c.Created > 0 {
			createdAt = time.Unix(c.Created, 0).UTC()
		}
		out = append(out, ports.MachineInfo{
			Ref: ports.Ref{
				Provider:    ProviderID,
				ProviderRef: c.ID,
				Region:      DefaultRegion,
			},
			State:     mapSummaryState(c.State),
			Labels:    cloneStringMap(c.Labels),
			CreatedAt: createdAt,
		})
	}

	sort.Slice(out, func(i, j int) bool {
		return out[i].Ref.ProviderRef < out[j].Ref.ProviderRef
	})
	return out, nil
}

type dockerContainerState struct {
	Status     string `json:"Status"`
	Running    bool   `json:"Running"`
	Paused     bool   `json:"Paused"`
	Restarting bool   `json:"Restarting"`
	OOMKilled  bool   `json:"OOMKilled"`
	Dead       bool   `json:"Dead"`
	ExitCode   int    `json:"ExitCode"`
	Error      string `json:"Error"`
}

type dockerMount struct {
	Type        string `json:"Type"`
	Name        string `json:"Name"`
	Source      string `json:"Source"`
	Destination string `json:"Destination"`
}

type dockerPortBinding struct {
	HostIP   string `json:"HostIp"`
	HostPort string `json:"HostPort"`
}

type dockerContainerInspect struct {
	ID      string               `json:"Id"`
	Name    string               `json:"Name"`
	Created string               `json:"Created"`
	State   dockerContainerState `json:"State"`
	Config  struct {
		Image  string            `json:"Image"`
		Labels map[string]string `json:"Labels"`
	} `json:"Config"`
	Mounts          []dockerMount `json:"Mounts"`
	NetworkSettings struct {
		Ports map[string][]dockerPortBinding `json:"Ports"`
	} `json:"NetworkSettings"`
}

type dockerContainerSummary struct {
	ID      string            `json:"Id"`
	Names   []string          `json:"Names"`
	Image   string            `json:"Image"`
	State   string            `json:"State"`
	Created int64             `json:"Created"`
	Labels  map[string]string `json:"Labels"`
}

type sizeResources struct {
	nanoCPUs    int64
	memoryBytes int64
}

func resourcesForSize(size ports.ComputerSize) (sizeResources, error) {
	const (
		cpuUnit = int64(1_000_000_000)
		gib     = int64(1024 * 1024 * 1024)
	)
	switch size {
	case ports.ComputerSizeSmall:
		return sizeResources{nanoCPUs: 2 * cpuUnit, memoryBytes: 4 * gib}, nil
	case "", ports.ComputerSizeStandard:
		return sizeResources{nanoCPUs: 4 * cpuUnit, memoryBytes: 8 * gib}, nil
	case ports.ComputerSizeLarge:
		return sizeResources{nanoCPUs: 8 * cpuUnit, memoryBytes: 16 * gib}, nil
	default:
		return sizeResources{}, fmt.Errorf("docker: unsupported computer size %q: %w", size, ports.ErrInvalidInput)
	}
}

func (p *Provider) inspectContainer(ctx context.Context, idOrName string) (*dockerContainerInspect, error) {
	status, body, err := p.doJSON(ctx, http.MethodGet, "/containers/"+url.PathEscape(idOrName)+"/json", nil)
	if err != nil {
		return nil, err
	}
	if status == http.StatusNotFound {
		return nil, ports.ErrComputerNotFound
	}
	if status != http.StatusOK {
		return nil, p.apiError("inspect container", status, body)
	}
	var info dockerContainerInspect
	if err := json.Unmarshal(body, &info); err != nil {
		return nil, fmt.Errorf("docker: decode inspect container response: %w", err)
	}
	return &info, nil
}

func (p *Provider) adoptExistingContainer(ctx context.Context, containerName, computerID string) (*dockerContainerInspect, error) {
	info, err := p.inspectContainer(ctx, containerName)
	if err != nil {
		return nil, err
	}
	if info.Config.Labels[LabelManaged] != "true" || info.Config.Labels[LabelProvider] != ProviderID {
		return nil, fmt.Errorf("docker: container name %q conflicts with unmanaged container: %w", containerName, ports.ErrConflict)
	}
	if computerID != "" && info.Config.Labels[LabelComputerID] != computerID {
		return nil, fmt.Errorf("docker: container name %q belongs to another computer: %w", containerName, ports.ErrConflict)
	}

	state := mapInspectState(info.State)
	if state == ports.StatePaused {
		if err := p.unpauseContainerRaw(ctx, info.ID); err != nil {
			return nil, err
		}
	} else if state != ports.StateRunning {
		if err := p.startContainerRaw(ctx, info.ID); err != nil {
			return nil, err
		}
	}
	return info, nil
}

func (p *Provider) startContainerRaw(ctx context.Context, id string) error {
	status, body, err := p.doJSON(ctx, http.MethodPost, "/containers/"+url.PathEscape(id)+"/start", nil)
	if err != nil {
		return err
	}
	if status == http.StatusNotFound {
		return ports.ErrComputerNotFound
	}
	if status != http.StatusNoContent && status != http.StatusNotModified && status != http.StatusOK {
		return p.apiError("start container", status, body)
	}
	return nil
}

func (p *Provider) unpauseContainerRaw(ctx context.Context, id string) error {
	status, body, err := p.doJSON(ctx, http.MethodPost, "/containers/"+url.PathEscape(id)+"/unpause", nil)
	if err != nil {
		return err
	}
	if status == http.StatusNotFound {
		return ports.ErrComputerNotFound
	}
	if status != http.StatusNoContent && status != http.StatusOK {
		return p.apiError("unpause container", status, body)
	}
	return nil
}

func (p *Provider) removeContainerRaw(ctx context.Context, id string) error {
	status, body, err := p.doJSON(ctx, http.MethodDelete, "/containers/"+url.PathEscape(id)+"?force=true&v=true", nil)
	if err != nil {
		return err
	}
	if status == http.StatusNotFound || status == http.StatusNoContent || status == http.StatusOK {
		return nil
	}
	return p.apiError("remove container", status, body)
}

func (p *Provider) volumeExists(ctx context.Context, name string) (bool, error) {
	status, body, err := p.doJSON(ctx, http.MethodGet, "/volumes/"+url.PathEscape(name), nil)
	if err != nil {
		return false, err
	}
	if status == http.StatusOK {
		return true, nil
	}
	if status == http.StatusNotFound {
		return false, nil
	}
	return false, p.apiError("inspect volume", status, body)
}

func (p *Provider) ensureVolume(ctx context.Context, name string, labels map[string]string) error {
	payload := map[string]any{
		"Name":   name,
		"Labels": labels,
	}
	status, body, err := p.doJSON(ctx, http.MethodPost, "/volumes/create", payload)
	if err != nil {
		return err
	}
	if status != http.StatusCreated && status != http.StatusOK {
		return p.apiError("create volume", status, body)
	}
	return nil
}

func (p *Provider) removeVolume(ctx context.Context, name string) error {
	status, body, err := p.doJSON(ctx, http.MethodDelete, "/volumes/"+url.PathEscape(name)+"?force=true", nil)
	if err != nil {
		return err
	}
	if status == http.StatusNotFound || status == http.StatusNoContent || status == http.StatusOK {
		return nil
	}
	return p.apiError("remove volume", status, body)
}

func (p *Provider) ensureImage(ctx context.Context, img string) error {
	exists, err := p.imageExists(ctx, img)
	if err != nil {
		return err
	}
	if exists {
		return nil
	}
	if p.disablePull {
		return fmt.Errorf("docker: image %q not found locally and image pull is disabled", img)
	}

	p.pullMu.Lock()
	defer p.pullMu.Unlock()

	exists, err = p.imageExists(ctx, img)
	if err != nil {
		return err
	}
	if exists {
		return nil
	}

	fromImage, tag := splitImageRef(img)
	q := url.Values{}
	q.Set("fromImage", fromImage)
	if tag != "" {
		q.Set("tag", tag)
	}

	resp, err := p.doRaw(ctx, http.MethodPost, "/images/create?"+q.Encode(), nil)
	if err != nil {
		return err
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		body, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
		return p.apiError("pull image "+img, resp.StatusCode, body)
	}

	dec := json.NewDecoder(resp.Body)
	for {
		var frame struct {
			Error       string `json:"error"`
			ErrorDetail struct {
				Message string `json:"message"`
			} `json:"errorDetail"`
		}
		if err := dec.Decode(&frame); err != nil {
			if errors.Is(err, io.EOF) {
				return nil
			}
			return fmt.Errorf("docker: pull image %q stream decode failed: %w", img, err)
		}
		errMsg := strings.TrimSpace(frame.Error)
		if errMsg == "" {
			errMsg = strings.TrimSpace(frame.ErrorDetail.Message)
		}
		if errMsg != "" {
			errMsg = telemetry.ScrubString(errMsg, false)
			if len(errMsg) > maxErrorBody {
				errMsg = errMsg[:maxErrorBody]
			}
			return fmt.Errorf("docker: pull image %q failed: %s", img, errMsg)
		}
	}
}

func (p *Provider) imageExists(ctx context.Context, img string) (bool, error) {
	status, body, err := p.doJSON(ctx, http.MethodGet, "/images/"+url.PathEscape(img)+"/json", nil)
	if err != nil {
		return false, err
	}
	if status == http.StatusOK {
		return true, nil
	}
	if status == http.StatusNotFound {
		return false, nil
	}
	return false, p.apiError("inspect image", status, body)
}

func (p *Provider) doRaw(ctx context.Context, method, path string, payload any) (*http.Response, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	var bodyReader io.Reader
	if payload != nil {
		b, err := json.Marshal(payload)
		if err != nil {
			return nil, fmt.Errorf("docker: marshal request: %w", err)
		}
		bodyReader = bytes.NewReader(b)
	}
	fullURL := p.baseURL + p.apiPrefix + path
	req, err := http.NewRequestWithContext(ctx, method, fullURL, bodyReader)
	if err != nil {
		return nil, fmt.Errorf("docker: build request: %w", err)
	}
	if payload != nil {
		req.Header.Set("Content-Type", "application/json")
	}

	resp, err := p.client.Do(req)
	if err != nil {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		return nil, p.daemonUnavailableError(err)
	}
	return resp, nil
}

func (p *Provider) doJSON(ctx context.Context, method, path string, payload any) (int, []byte, error) {
	resp, err := p.doRaw(ctx, method, path, payload)
	if err != nil {
		return 0, nil, err
	}
	defer resp.Body.Close()

	body, err := io.ReadAll(io.LimitReader(resp.Body, maxResponseBody))
	if err != nil {
		if ctx.Err() != nil {
			return resp.StatusCode, nil, ctx.Err()
		}
		return resp.StatusCode, nil, p.daemonUnavailableError(err)
	}
	return resp.StatusCode, body, nil
}

func (p *Provider) daemonUnavailableError(cause error) error {
	detail := ""
	if cause != nil {
		detail = telemetry.ScrubString(cause.Error(), false)
		if len(detail) > maxErrorBody {
			detail = detail[:maxErrorBody]
		}
	}
	if detail != "" {
		return fmt.Errorf(
			"%w: Docker daemon is not running or unreachable at %s (%s); start Docker Desktop or the dockerd daemon (e.g. 'systemctl start docker') and verify DOCKER_HOST",
			ports.ErrProviderUnavailable,
			p.safeEndpoint,
			detail,
		)
	}
	return fmt.Errorf(
		"%w: Docker daemon is not running or unreachable at %s; start Docker Desktop or the dockerd daemon (e.g. 'systemctl start docker') and verify DOCKER_HOST",
		ports.ErrProviderUnavailable,
		p.safeEndpoint,
	)
}

func (p *Provider) apiError(op string, status int, body []byte) error {
	if status == http.StatusBadGateway || status == http.StatusServiceUnavailable || status == http.StatusGatewayTimeout {
		return p.daemonUnavailableError(fmt.Errorf("%s HTTP %d", op, status))
	}
	var payload struct {
		Message string `json:"message"`
	}
	msg := ""
	if err := json.Unmarshal(body, &payload); err == nil && strings.TrimSpace(payload.Message) != "" {
		msg = strings.TrimSpace(payload.Message)
	} else {
		msg = strings.TrimSpace(string(body))
	}
	msg = telemetry.ScrubString(msg, false)
	if len(msg) > maxErrorBody {
		msg = msg[:maxErrorBody]
	}
	if msg == "" {
		return fmt.Errorf("docker: %s failed (HTTP %d)", op, status)
	}
	return fmt.Errorf("docker: %s failed (HTTP %d): %s", op, status, msg)
}

func (p *Provider) rememberVolume(containerID, volumeName string) {
	if containerID == "" || volumeName == "" {
		return
	}
	p.volMu.Lock()
	p.knownVolumes[containerID] = volumeName
	p.volMu.Unlock()
}

func (p *Provider) lookupKnownVolume(containerID string) string {
	p.volMu.Lock()
	defer p.volMu.Unlock()
	return p.knownVolumes[containerID]
}

func (p *Provider) forgetVolume(containerID string) {
	p.volMu.Lock()
	delete(p.knownVolumes, containerID)
	p.volMu.Unlock()
}

func (p *Provider) logOutcome(ctx context.Context, accountID, botID, outcome string, extra ...slog.Attr) {
	attrs := make([]any, 0, 4+len(extra))
	attrs = append(attrs,
		slog.String("account_id", accountID),
		slog.String("bot_id", botID),
		slog.String("run_id", ""),
		slog.String("outcome", outcome),
	)
	for _, a := range extra {
		attrs = append(attrs, a)
	}
	p.logger.InfoContext(ctx, logEventName, attrs...)
}

func resolveDockerEndpoint(raw string) (baseURL, safeEndpoint string, tr *http.Transport, err error) {
	raw = strings.TrimSpace(raw)
	dialer := &net.Dialer{Timeout: 5 * time.Second}

	if strings.HasPrefix(raw, "/") {
		socketPath := raw
		return "http://docker", "unix://" + socketPath, newUnixTransport(socketPath, dialer), nil
	}

	u, parseErr := url.Parse(raw)
	if parseErr != nil || u.Scheme == "" {
		return "", "", nil, fmt.Errorf("docker: invalid host %q: %w", telemetry.ScrubString(raw, false), ports.ErrInvalidInput)
	}

	switch strings.ToLower(u.Scheme) {
	case "unix":
		if u.Host != "" {
			return "", "", nil, fmt.Errorf("docker: unix host must be an absolute socket path (unix:///path/to/docker.sock): %w", ports.ErrInvalidInput)
		}
		socketPath := u.Path
		if socketPath == "" {
			socketPath = DefaultSocketPath
		}
		return "http://docker", "unix://" + socketPath, newUnixTransport(socketPath, dialer), nil
	case "tcp":
		if u.Host == "" {
			return "", "", nil, fmt.Errorf("docker: tcp host requires host:port: %w", ports.ErrInvalidInput)
		}
		u.Scheme = "http"
		return strings.TrimRight(u.String(), "/"), redactURL(u), newTCPTransport(dialer), nil
	case "http", "https":
		if u.Host == "" {
			return "", "", nil, fmt.Errorf("docker: %s host requires host:port: %w", u.Scheme, ports.ErrInvalidInput)
		}
		return strings.TrimRight(u.String(), "/"), redactURL(u), newTCPTransport(dialer), nil
	default:
		return "", "", nil, fmt.Errorf("docker: unsupported host scheme %q: %w", u.Scheme, ports.ErrInvalidInput)
	}
}

func newUnixTransport(socketPath string, dialer *net.Dialer) *http.Transport {
	return &http.Transport{
		DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
			return dialer.DialContext(ctx, "unix", socketPath)
		},
		MaxIdleConns:          16,
		IdleConnTimeout:       30 * time.Second,
		DisableCompression:    true,
		ForceAttemptHTTP2:     false,
		ResponseHeaderTimeout: 60 * time.Second,
	}
}

func newTCPTransport(dialer *net.Dialer) *http.Transport {
	return &http.Transport{
		DialContext:           dialer.DialContext,
		MaxIdleConns:          16,
		IdleConnTimeout:       30 * time.Second,
		ResponseHeaderTimeout: 60 * time.Second,
	}
}

func redactURL(u *url.URL) string {
	cp := *u
	cp.User = nil
	cp.RawQuery = ""
	cp.Fragment = ""
	return strings.TrimRight(cp.String(), "/")
}

func validateRef(ref ports.Ref) error {
	if ref.Provider != "" && ref.Provider != ProviderID {
		return fmt.Errorf("docker: ref belongs to provider %q, want %q: %w", ref.Provider, ProviderID, ports.ErrInvalidInput)
	}
	if strings.TrimSpace(ref.ProviderRef) == "" {
		return fmt.Errorf("docker: ref provider_ref is required: %w", ports.ErrInvalidInput)
	}
	return nil
}

func mapInspectState(st dockerContainerState) ports.State {
	switch strings.ToLower(strings.TrimSpace(st.Status)) {
	case "created", "restarting":
		return ports.StateCreating
	case "paused":
		return ports.StatePaused
	case "running":
		if st.Paused {
			return ports.StatePaused
		}
		return ports.StateRunning
	case "removing":
		return ports.StateGone
	case "dead":
		return ports.StateError
	case "exited":
		if st.OOMKilled || st.Dead || strings.TrimSpace(st.Error) != "" {
			return ports.StateError
		}
		return ports.StateStopped
	}

	// Fallback to boolean flags when Status is omitted by a minimal Engine double.
	if st.Paused {
		return ports.StatePaused
	}
	if st.Running {
		return ports.StateRunning
	}
	if st.Restarting {
		return ports.StateCreating
	}
	if st.Dead || st.OOMKilled || strings.TrimSpace(st.Error) != "" {
		return ports.StateError
	}
	return ports.StateStopped
}

func mapSummaryState(status string) ports.State {
	switch strings.ToLower(strings.TrimSpace(status)) {
	case "created", "restarting":
		return ports.StateCreating
	case "running":
		return ports.StateRunning
	case "paused":
		return ports.StatePaused
	case "exited", "stopped":
		return ports.StateStopped
	case "removing":
		return ports.StateGone
	case "dead":
		return ports.StateError
	default:
		return ports.StateStopped
	}
}

func volumeFromInspect(info *dockerContainerInspect) string {
	if info == nil {
		return ""
	}
	if v := strings.TrimSpace(info.Config.Labels[LabelVolume]); v != "" {
		return v
	}
	for _, m := range info.Mounts {
		if strings.EqualFold(m.Type, "volume") && m.Destination == ports.BoxHomeDir {
			if strings.TrimSpace(m.Name) != "" {
				return strings.TrimSpace(m.Name)
			}
			if strings.TrimSpace(m.Source) != "" {
				return strings.TrimSpace(m.Source)
			}
		}
	}
	return ""
}

func buildContainerEnv(spec ports.Spec, computerID string) []string {
	env := map[string]string{
		"HUGO_HOME":        ports.BoxHomeDir,
		"HUGO_BOXD_LISTEN": boxListenAddr,
	}
	if computerID != "" {
		env["HUGO_COMPUTER_ID"] = computerID
	}
	if spec.BoxToken != "" {
		env["HUGO_BOX_TOKEN"] = spec.BoxToken
	}
	if tz := strings.TrimSpace(spec.Timezone); tz != "" {
		env["TZ"] = tz
	}
	if locale := strings.TrimSpace(spec.Locale); locale != "" {
		env["LANG"] = locale
		env["LC_ALL"] = locale
	}
	keys := make([]string, 0, len(env))
	for k := range env {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	out := make([]string, 0, len(keys))
	for _, k := range keys {
		out = append(out, k+"="+env[k])
	}
	return out
}

func buildLabels(spec ports.Spec, computerID, volumeName string) map[string]string {
	labels := make(map[string]string, len(spec.Labels)+5)
	for k, v := range spec.Labels {
		if strings.TrimSpace(k) == "" {
			continue
		}
		labels[k] = v
	}
	labels[LabelManaged] = "true"
	labels[LabelProvider] = ProviderID
	labels[LabelVolume] = volumeName
	if computerID != "" {
		labels[LabelComputerID] = computerID
	}
	if botID := strings.TrimSpace(spec.BotID); botID != "" {
		labels[LabelBotID] = botID
	}
	return labels
}

func buildVolumeLabels(spec ports.Spec, computerID string) map[string]string {
	labels := make(map[string]string, 5)
	if acct := extractAccountID(spec.Labels); acct != "" {
		labels[LabelAccountID] = acct
	}
	if acctShort := strings.TrimSpace(spec.Labels["account"]); acctShort != "" {
		labels["account"] = acctShort
	}
	if botID := extractBotID(spec.BotID, spec.Labels); botID != "" {
		labels[LabelBotID] = botID
	}
	labels[LabelManaged] = "true"
	labels[LabelProvider] = ProviderID
	if computerID != "" {
		labels[LabelComputerID] = computerID
	}
	return labels
}

func extractAccountID(labels map[string]string) string {
	if v := strings.TrimSpace(labels[LabelAccountID]); v != "" {
		return v
	}
	return strings.TrimSpace(labels["account"])
}

func extractBotID(specBotID string, labels map[string]string) string {
	if v := strings.TrimSpace(specBotID); v != "" {
		return v
	}
	if v := strings.TrimSpace(labels[LabelBotID]); v != "" {
		return v
	}
	return strings.TrimSpace(labels["bot"])
}

// dockerResourceName builds a valid Docker container or volume name (<= 63 chars).
// When key contains disallowed characters or exceeds the budget, a deterministic
// 8-hex SHA-256 suffix is appended so distinct keys never collide.
func dockerResourceName(prefix, key string) string {
	sanitized := sanitizeSegment(key)
	candidate := prefix + "-" + sanitized
	if sanitized != "" && sanitized == key && len(candidate) <= maxDockerName {
		return candidate
	}
	sum := sha256.Sum256([]byte(key))
	hashSuffix := hex.EncodeToString(sum[:4])
	if sanitized == "" {
		return prefix + "-" + hashSuffix
	}
	budget := maxDockerName - len(prefix) - 1 - 1 - len(hashSuffix)
	if budget <= 0 {
		return prefix + "-" + hashSuffix
	}
	if len(sanitized) > budget {
		sanitized = strings.TrimRight(sanitized[:budget], "-._")
	}
	if sanitized == "" {
		return prefix + "-" + hashSuffix
	}
	return prefix + "-" + sanitized + "-" + hashSuffix
}

func sanitizeSegment(raw string) string {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return ""
	}
	var sb strings.Builder
	sb.Grow(len(raw))
	for i, r := range raw {
		isAlphaNum := (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9')
		isAllowedPunct := i > 0 && (r == '_' || r == '.' || r == '-')
		if isAlphaNum || isAllowedPunct {
			sb.WriteRune(r)
		} else if i > 0 {
			sb.WriteByte('-')
		}
	}
	return strings.Trim(sb.String(), "-._")
}

// splitImageRef splits an image reference into Docker's POST /images/create
// fromImage and tag query parameters, preserving registry ports and digests.
func splitImageRef(img string) (fromImage, tag string) {
	img = strings.TrimSpace(img)
	if strings.Contains(img, "@") {
		return img, ""
	}
	lastSlash := strings.LastIndex(img, "/")
	lastColon := strings.LastIndex(img, ":")
	if lastColon > lastSlash {
		return img[:lastColon], img[lastColon+1:]
	}
	return img, "latest"
}

func isLoopbackIP(host string) bool {
	ip := net.ParseIP(strings.TrimSpace(host))
	return ip != nil && ip.IsLoopback()
}

func shortID(id string) string {
	if len(id) > 12 {
		return id[:12]
	}
	return id
}

func labelsMatch(have, want map[string]string) bool {
	for k, v := range want {
		got, ok := have[k]
		if !ok || got != v {
			return false
		}
	}
	return true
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

func randomHex(nBytes int) string {
	b := make([]byte, nBytes)
	if _, err := rand.Read(b); err != nil {
		return fmt.Sprintf("%016x", time.Now().UnixNano())
	}
	return hex.EncodeToString(b)
}
