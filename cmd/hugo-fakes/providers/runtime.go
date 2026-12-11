// Package providers implements non-production Fly Machines and E2B Sandboxes
// HTTP API doubles backed by local Docker containers via the Docker Engine
// Unix-socket API.
package providers

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
)

const (
	// DefaultDockerSocket is the standard local Docker Engine Unix socket path.
	DefaultDockerSocket = "/var/run/docker.sock"
	// DefaultComputerImage is the fallback lightweight container image used by
	// provider doubles until BOX-IMAGE supplies the full companion image.
	DefaultComputerImage = "alpine:3.21"
	// LabelFake is the canonical Docker label identifying hugo-fakes provider containers.
	LabelFake = "hugo.fake"
	// LabelProvider records the provider double name ("fly" or "e2b").
	LabelProvider = "hugo.fake.provider"
	// EnvBoxToken is the per-computer bearer token environment variable.
	EnvBoxToken = "HUGO_BOX_TOKEN"

	envDockerSocket  = "HUGO_DOCKER_SOCKET"
	envDockerHost    = "DOCKER_HOST"
	envComputerImage = "HUGO_FAKE_COMPUTER_IMAGE"
	boxdPort         = "7718/tcp"
)

// Sentinel errors returned by ContainerRuntime implementations.
var (
	ErrNotFound          = errors.New("providers: container or volume not found")
	ErrInvalidState      = errors.New("providers: invalid container state for operation")
	ErrRuntimeUnavail    = errors.New("providers: local docker daemon unavailable")
	errEmptyImageCatalog = errors.New("providers: no local fallback image available")
)

// ContainerMount binds a named Docker volume into a container path.
type ContainerMount struct {
	Volume string
	Target string
}

// ContainerSpec describes a container created by a provider double.
type ContainerSpec struct {
	Name   string
	Image  string
	Env    map[string]string
	Labels map[string]string
	Mounts []ContainerMount
	Cmd    []string
}

// ContainerInfo describes the observed state of a container in the runtime.
type ContainerInfo struct {
	ID       string
	Name     string
	Image    string
	State    string // "running", "paused", "stopped"
	Env      map[string]string
	Labels   map[string]string
	HostPort int
}

// ContainerRuntime abstracts local container lifecycle operations so provider
// doubles run against local Docker in normal operation and an in-memory runtime
// in isolated unit tests.
type ContainerRuntime interface {
	CreateAndStart(ctx context.Context, spec ContainerSpec) (ContainerInfo, error)
	Inspect(ctx context.Context, id string) (ContainerInfo, error)
	Start(ctx context.Context, id string) error
	Stop(ctx context.Context, id string) error
	Pause(ctx context.Context, id string) error
	Unpause(ctx context.Context, id string) error
	Remove(ctx context.Context, id string) error
	CreateVolume(ctx context.Context, name string, labels map[string]string) (string, error)
	RemoveVolume(ctx context.Context, name string) error
}

// NewDefaultHandler returns the combined /fly and /e2b provider doubles handler
// backed by the local Docker Engine Unix socket.
func NewDefaultHandler() http.Handler {
	return NewHandler(NewDockerRuntimeFromEnv(os.Getenv))
}

// NewHandler mounts the Fly double under /fly and the E2B double under /e2b.
func NewHandler(rt ContainerRuntime) http.Handler {
	mux := http.NewServeMux()
	fly := NewFlyHandler(rt)
	e2b := NewE2BHandler(rt)
	mountSubPrefix(mux, "/fly", fly)
	mountSubPrefix(mux, "/e2b", e2b)
	return mux
}

func mountSubPrefix(mux *http.ServeMux, prefix string, h http.Handler) {
	wrapped := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		r2 := r.Clone(r.Context())
		trimmed := strings.TrimPrefix(r.URL.Path, prefix)
		if trimmed == "" {
			trimmed = "/"
		}
		r2.URL.Path = trimmed
		if r.URL.RawPath != "" {
			rawTrimmed := strings.TrimPrefix(r.URL.RawPath, prefix)
			if rawTrimmed == "" {
				rawTrimmed = "/"
			}
			r2.URL.RawPath = rawTrimmed
		}
		h.ServeHTTP(w, r2)
	})
	mux.Handle(prefix, wrapped)
	mux.Handle(prefix+"/", wrapped)
}

// DockerRuntime talks directly to the local Docker Engine REST API over a Unix
// domain socket using Go's standard net/http client (zero external SDK deps).
type DockerRuntime struct {
	socketPath   string
	defaultImage string
	client       *http.Client
	imageMu      sync.Mutex
}

// NewDockerRuntimeFromEnv constructs a DockerRuntime from environment variables
// (HUGO_DOCKER_SOCKET / DOCKER_HOST, HUGO_FAKE_COMPUTER_IMAGE).
func NewDockerRuntimeFromEnv(getenv func(string) string) *DockerRuntime {
	sock := strings.TrimSpace(getenv(envDockerSocket))
	if sock == "" {
		if dh := strings.TrimSpace(getenv(envDockerHost)); strings.HasPrefix(dh, "unix://") {
			sock = strings.TrimPrefix(dh, "unix://")
		}
	}
	if sock == "" {
		sock = DefaultDockerSocket
	}
	img := strings.TrimSpace(getenv(envComputerImage))
	if img == "" {
		img = DefaultComputerImage
	}
	return NewDockerRuntime(sock, img)
}

// NewDockerRuntime creates a DockerRuntime targeting the given Unix socket path
// and fallback computer image.
func NewDockerRuntime(socketPath, defaultImage string) *DockerRuntime {
	if strings.TrimSpace(socketPath) == "" {
		socketPath = DefaultDockerSocket
	}
	if strings.TrimSpace(defaultImage) == "" {
		defaultImage = DefaultComputerImage
	}
	dialer := &net.Dialer{Timeout: 5 * time.Second}
	tr := &http.Transport{
		DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
			return dialer.DialContext(ctx, "unix", socketPath)
		},
		MaxIdleConns:          16,
		IdleConnTimeout:       30 * time.Second,
		DisableCompression:    true,
		ForceAttemptHTTP2:     false,
		ResponseHeaderTimeout: 60 * time.Second,
	}
	return &DockerRuntime{
		socketPath:   socketPath,
		defaultImage: defaultImage,
		client: &http.Client{
			Transport: tr,
			Timeout:   120 * time.Second,
		},
	}
}

// Ping checks whether the local Docker daemon responds to GET /_ping.
func (d *DockerRuntime) Ping(ctx context.Context) error {
	resp, err := d.doRaw(ctx, http.MethodGet, "/_ping", nil)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	_, _ = io.Copy(io.Discard, resp.Body)
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("%w: ping status %d", ErrRuntimeUnavail, resp.StatusCode)
	}
	return nil
}

// CreateAndStart creates and starts a local Docker container for spec.
func (d *DockerRuntime) CreateAndStart(ctx context.Context, spec ContainerSpec) (ContainerInfo, error) {
	resolvedImage, useSleepEntrypoint, err := d.resolveImage(ctx, spec.Image)
	if err != nil {
		return ContainerInfo{}, err
	}

	envKeys := make([]string, 0, len(spec.Env))
	for k := range spec.Env {
		envKeys = append(envKeys, k)
	}
	sort.Strings(envKeys)
	envList := make([]string, 0, len(envKeys))
	for _, k := range envKeys {
		envList = append(envList, k+"="+spec.Env[k])
	}

	binds := make([]string, 0, len(spec.Mounts))
	for _, m := range spec.Mounts {
		if m.Volume == "" || m.Target == "" {
			continue
		}
		binds = append(binds, m.Volume+":"+m.Target)
	}

	stopTimeout := 1
	createPayload := map[string]any{
		"Image":       resolvedImage,
		"Env":         envList,
		"Labels":      spec.Labels,
		"StopTimeout": stopTimeout,
		"ExposedPorts": map[string]any{
			boxdPort: map[string]any{},
		},
		"HostConfig": map[string]any{
			"Binds": binds,
			"PortBindings": map[string]any{
				boxdPort: []map[string]string{
					{"HostIp": "127.0.0.1", "HostPort": ""},
				},
			},
		},
	}
	if len(spec.Cmd) > 0 {
		createPayload["Cmd"] = spec.Cmd
	} else if useSleepEntrypoint {
		// Shell trap lets `docker stop` exit immediately instead of waiting for SIGKILL.
		createPayload["Entrypoint"] = []string{"/bin/sh", "-c"}
		createPayload["Cmd"] = []string{"trap 'exit 0' TERM INT; while :; do sleep 60 & wait $!; done"}
	}

	createPath := "/containers/create"
	if safeName := sanitizeDockerName(spec.Name); safeName != "" {
		createPath += "?name=" + url.QueryEscape(safeName)
	}

	var createResp struct {
		ID string `json:"Id"`
	}
	status, body, err := d.doJSON(ctx, http.MethodPost, createPath, createPayload)
	if err != nil {
		return ContainerInfo{}, err
	}
	if status != http.StatusCreated && status != http.StatusOK {
		return ContainerInfo{}, dockerAPIError("create container", status, body)
	}
	if err := json.Unmarshal(body, &createResp); err != nil || createResp.ID == "" {
		return ContainerInfo{}, fmt.Errorf("providers: decode create container response: %w", err)
	}

	startStatus, startBody, err := d.doJSON(ctx, http.MethodPost, "/containers/"+url.PathEscape(createResp.ID)+"/start", nil)
	if err != nil {
		_ = d.Remove(context.Background(), createResp.ID)
		return ContainerInfo{}, err
	}
	if startStatus != http.StatusNoContent && startStatus != http.StatusNotModified && startStatus != http.StatusOK {
		_ = d.Remove(context.Background(), createResp.ID)
		return ContainerInfo{}, dockerAPIError("start container", startStatus, startBody)
	}

	info, err := d.Inspect(ctx, createResp.ID)
	if err != nil {
		return ContainerInfo{
			ID:     createResp.ID,
			Name:   spec.Name,
			Image:  resolvedImage,
			State:  "running",
			Env:    cloneStringMap(spec.Env),
			Labels: cloneStringMap(spec.Labels),
		}, nil
	}
	return info, nil
}

// Inspect returns current container metadata and runtime state.
func (d *DockerRuntime) Inspect(ctx context.Context, id string) (ContainerInfo, error) {
	status, body, err := d.doJSON(ctx, http.MethodGet, "/containers/"+url.PathEscape(id)+"/json", nil)
	if err != nil {
		return ContainerInfo{}, err
	}
	if status == http.StatusNotFound {
		return ContainerInfo{}, ErrNotFound
	}
	if status != http.StatusOK {
		return ContainerInfo{}, dockerAPIError("inspect container", status, body)
	}

	var raw struct {
		ID    string `json:"Id"`
		Name  string `json:"Name"`
		State struct {
			Running bool `json:"Running"`
			Paused  bool `json:"Paused"`
		} `json:"State"`
		Config struct {
			Image  string            `json:"Image"`
			Env    []string          `json:"Env"`
			Labels map[string]string `json:"Labels"`
		} `json:"Config"`
		NetworkSettings struct {
			Ports map[string][]struct {
				HostIP   string `json:"HostIp"`
				HostPort string `json:"HostPort"`
			} `json:"Ports"`
		} `json:"NetworkSettings"`
	}
	if err := json.Unmarshal(body, &raw); err != nil {
		return ContainerInfo{}, fmt.Errorf("providers: decode container inspect: %w", err)
	}

	state := "stopped"
	if raw.State.Paused {
		state = "paused"
	} else if raw.State.Running {
		state = "running"
	}

	envMap := make(map[string]string, len(raw.Config.Env))
	for _, kv := range raw.Config.Env {
		if k, v, ok := strings.Cut(kv, "="); ok {
			envMap[k] = v
		}
	}

	var hostPort int
	if bindings := raw.NetworkSettings.Ports[boxdPort]; len(bindings) > 0 {
		hostPort, _ = strconv.Atoi(bindings[0].HostPort)
	}

	return ContainerInfo{
		ID:       raw.ID,
		Name:     strings.TrimPrefix(raw.Name, "/"),
		Image:    raw.Config.Image,
		State:    state,
		Env:      envMap,
		Labels:   cloneStringMap(raw.Config.Labels),
		HostPort: hostPort,
	}, nil
}

// Start starts a stopped container or unpauses a paused container.
func (d *DockerRuntime) Start(ctx context.Context, id string) error {
	info, err := d.Inspect(ctx, id)
	if err != nil {
		return err
	}
	if info.State == "running" {
		return nil
	}
	if info.State == "paused" {
		return d.Unpause(ctx, id)
	}
	status, body, err := d.doJSON(ctx, http.MethodPost, "/containers/"+url.PathEscape(id)+"/start", nil)
	if err != nil {
		return err
	}
	if status == http.StatusNotFound {
		return ErrNotFound
	}
	if status != http.StatusNoContent && status != http.StatusNotModified && status != http.StatusOK {
		return dockerAPIError("start container", status, body)
	}
	return nil
}

// Stop halts a running or paused container while preserving its filesystem and volumes.
func (d *DockerRuntime) Stop(ctx context.Context, id string) error {
	info, err := d.Inspect(ctx, id)
	if err != nil {
		return err
	}
	if info.State == "stopped" {
		return nil
	}
	if info.State == "paused" {
		if err := d.Unpause(ctx, id); err != nil {
			return err
		}
	}
	status, body, err := d.doJSON(ctx, http.MethodPost, "/containers/"+url.PathEscape(id)+"/stop?t=1", nil)
	if err != nil {
		return err
	}
	if status == http.StatusNotFound {
		return ErrNotFound
	}
	if status != http.StatusNoContent && status != http.StatusNotModified && status != http.StatusOK {
		return dockerAPIError("stop container", status, body)
	}
	return nil
}

// Pause freezes a running container in place.
func (d *DockerRuntime) Pause(ctx context.Context, id string) error {
	info, err := d.Inspect(ctx, id)
	if err != nil {
		return err
	}
	if info.State == "paused" {
		return nil
	}
	if info.State != "running" {
		return fmt.Errorf("%w: cannot pause container in state %q", ErrInvalidState, info.State)
	}
	status, body, err := d.doJSON(ctx, http.MethodPost, "/containers/"+url.PathEscape(id)+"/pause", nil)
	if err != nil {
		return err
	}
	if status == http.StatusNotFound {
		return ErrNotFound
	}
	if status != http.StatusNoContent && status != http.StatusOK {
		return dockerAPIError("pause container", status, body)
	}
	return nil
}

// Unpause resumes a paused container (or starts a stopped container).
func (d *DockerRuntime) Unpause(ctx context.Context, id string) error {
	info, err := d.Inspect(ctx, id)
	if err != nil {
		return err
	}
	if info.State == "running" {
		return nil
	}
	if info.State == "stopped" {
		return d.Start(ctx, id)
	}
	status, body, err := d.doJSON(ctx, http.MethodPost, "/containers/"+url.PathEscape(id)+"/unpause", nil)
	if err != nil {
		return err
	}
	if status == http.StatusNotFound {
		return ErrNotFound
	}
	if status != http.StatusNoContent && status != http.StatusOK {
		return dockerAPIError("unpause container", status, body)
	}
	return nil
}

// Remove force-deletes a container and its anonymous volumes.
func (d *DockerRuntime) Remove(ctx context.Context, id string) error {
	status, body, err := d.doJSON(ctx, http.MethodDelete, "/containers/"+url.PathEscape(id)+"?force=true&v=true", nil)
	if err != nil {
		return err
	}
	if status == http.StatusNotFound || status == http.StatusNoContent || status == http.StatusOK {
		return nil
	}
	if status == http.StatusConflict {
		return fmt.Errorf("%w: %v", ErrInvalidState, dockerAPIError("remove container", status, body))
	}
	return dockerAPIError("remove container", status, body)
}

// CreateVolume creates a named Docker volume with labels.
func (d *DockerRuntime) CreateVolume(ctx context.Context, name string, labels map[string]string) (string, error) {
	payload := map[string]any{
		"Name":   sanitizeDockerName(name),
		"Labels": labels,
	}
	status, body, err := d.doJSON(ctx, http.MethodPost, "/volumes/create", payload)
	if err != nil {
		return "", err
	}
	if status != http.StatusCreated && status != http.StatusOK {
		return "", dockerAPIError("create volume", status, body)
	}
	var out struct {
		Name string `json:"Name"`
	}
	if err := json.Unmarshal(body, &out); err != nil || out.Name == "" {
		return sanitizeDockerName(name), nil
	}
	return out.Name, nil
}

// RemoveVolume deletes a named Docker volume (ignoring missing volumes).
func (d *DockerRuntime) RemoveVolume(ctx context.Context, name string) error {
	status, body, err := d.doJSON(ctx, http.MethodDelete, "/volumes/"+url.PathEscape(name)+"?force=true", nil)
	if err != nil {
		return err
	}
	if status == http.StatusNotFound || status == http.StatusNoContent || status == http.StatusOK {
		return nil
	}
	if status == http.StatusConflict {
		return fmt.Errorf("%w: %v", ErrInvalidState, dockerAPIError("remove volume", status, body))
	}
	return dockerAPIError("remove volume", status, body)
}

// resolveImage returns the Docker image to run and whether the container needs
// our SIGTERM-friendly sleep entrypoint (true for placeholder/shell images,
// false for an explicitly supplied real computer image that already exists).
func (d *DockerRuntime) resolveImage(ctx context.Context, requested string) (string, bool, error) {
	req := strings.TrimSpace(requested)
	if req != "" {
		if d.imageExists(ctx, req) {
			return req, isBareShellImage(req), nil
		}
		if err := d.pullImage(ctx, req); err == nil {
			return req, isBareShellImage(req), nil
		}
	}

	fallback := d.defaultImage
	if d.imageExists(ctx, fallback) {
		return fallback, isBareShellImage(fallback), nil
	}
	if err := d.pullImage(ctx, fallback); err == nil {
		return fallback, isBareShellImage(fallback), nil
	}

	// Offline fallback: pick an existing local shell-capable image from the stack.
	localImg, err := d.findLocalShellImage(ctx)
	if err != nil {
		return "", false, fmt.Errorf("providers: image %q unavailable and fallback %q could not be pulled: %w", req, fallback, err)
	}
	return localImg, true, nil
}

func isBareShellImage(img string) bool {
	lower := strings.ToLower(strings.TrimSpace(img))
	base := lower
	if idx := strings.LastIndex(base, "/"); idx >= 0 {
		base = base[idx+1:]
	}
	return strings.HasPrefix(base, "alpine") || strings.HasPrefix(base, "busybox")
}

func (d *DockerRuntime) imageExists(ctx context.Context, img string) bool {
	status, _, err := d.doJSON(ctx, http.MethodGet, "/images/"+url.PathEscape(img)+"/json", nil)
	return err == nil && status == http.StatusOK
}

// splitImageRef splits an image reference into Docker's POST /images/create
// fromImage and tag query parameters. When img carries neither a digest (@...)
// nor a tag after the last '/', tag defaults to "latest" so dockerd pulls only
// the latest tag instead of every tag in the repository.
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

func (d *DockerRuntime) pullImage(ctx context.Context, img string) error {
	d.imageMu.Lock()
	defer d.imageMu.Unlock()

	if d.imageExists(ctx, img) {
		return nil
	}
	fromImage, tag := splitImageRef(img)
	q := url.Values{}
	q.Set("fromImage", fromImage)
	if tag != "" {
		q.Set("tag", tag)
	}
	resp, err := d.doRaw(ctx, http.MethodPost, "/images/create?"+q.Encode(), nil)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		body, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
		return dockerAPIError("pull image "+img, resp.StatusCode, body)
	}

	// Stream the entire NDJSON pull progress body to EOF without capping total
	// bytes, inspecting every frame for mid-stream error payloads.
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
			return fmt.Errorf("providers: docker pull image %s stream decode failed: %w", img, err)
		}
		errMsg := strings.TrimSpace(frame.Error)
		if errMsg == "" {
			errMsg = strings.TrimSpace(frame.ErrorDetail.Message)
		}
		if errMsg != "" {
			if len(errMsg) > 256 {
				errMsg = errMsg[:256]
			}
			return fmt.Errorf("providers: docker pull image %s failed: %s", img, errMsg)
		}
	}
}

func (d *DockerRuntime) findLocalShellImage(ctx context.Context) (string, error) {
	status, body, err := d.doJSON(ctx, http.MethodGet, "/images/json", nil)
	if err != nil {
		return "", err
	}
	if status != http.StatusOK {
		return "", dockerAPIError("list images", status, body)
	}
	var images []struct {
		RepoTags []string `json:"RepoTags"`
	}
	if err := json.Unmarshal(body, &images); err != nil {
		return "", err
	}
	preferredPrefixes := []string{"alpine:", "busybox:", "redis:", "caddy:", "postgres:"}
	for _, pref := range preferredPrefixes {
		for _, img := range images {
			for _, tag := range img.RepoTags {
				if strings.HasPrefix(tag, pref) && (pref == "alpine:" || pref == "busybox:" || strings.Contains(tag, "alpine")) {
					return tag, nil
				}
			}
		}
	}
	return "", errEmptyImageCatalog
}

func (d *DockerRuntime) doRaw(ctx context.Context, method, path string, payload any) (*http.Response, error) {
	var bodyReader io.Reader
	if payload != nil {
		b, err := json.Marshal(payload)
		if err != nil {
			return nil, err
		}
		bodyReader = bytes.NewReader(b)
	}
	req, err := http.NewRequestWithContext(ctx, method, "http://docker"+path, bodyReader)
	if err != nil {
		return nil, err
	}
	if payload != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := d.client.Do(req)
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrRuntimeUnavail, err)
	}
	return resp, nil
}

func (d *DockerRuntime) doJSON(ctx context.Context, method, path string, payload any) (int, []byte, error) {
	resp, err := d.doRaw(ctx, method, path, payload)
	if err != nil {
		return 0, nil, err
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
	if err != nil {
		return resp.StatusCode, nil, err
	}
	return resp.StatusCode, body, nil
}

func dockerAPIError(op string, status int, body []byte) error {
	var msg struct {
		Message string `json:"message"`
	}
	if err := json.Unmarshal(body, &msg); err == nil && strings.TrimSpace(msg.Message) != "" {
		return fmt.Errorf("providers: docker %s failed (HTTP %d): %s", op, status, strings.TrimSpace(msg.Message))
	}
	trimmed := strings.TrimSpace(string(body))
	if len(trimmed) > 256 {
		trimmed = trimmed[:256]
	}
	return fmt.Errorf("providers: docker %s failed (HTTP %d): %s", op, status, trimmed)
}

// MemoryRuntime is an in-memory ContainerRuntime used by fast unit tests when
// exercising API shapes, idempotency, and rate limiting without Docker.
type MemoryRuntime struct {
	mu         sync.Mutex
	nextPort   int
	containers map[string]*ContainerInfo
	volumes    map[string]map[string]string
}

// NewMemoryRuntime creates an empty in-memory ContainerRuntime.
func NewMemoryRuntime() *MemoryRuntime {
	return &MemoryRuntime{
		nextPort:   31000,
		containers: make(map[string]*ContainerInfo),
		volumes:    make(map[string]map[string]string),
	}
}

func (m *MemoryRuntime) CreateAndStart(_ context.Context, spec ContainerSpec) (ContainerInfo, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	id := "memctr_" + randomHex(8)
	img := strings.TrimSpace(spec.Image)
	if img == "" {
		img = DefaultComputerImage
	}
	m.nextPort++
	info := &ContainerInfo{
		ID:       id,
		Name:     spec.Name,
		Image:    img,
		State:    "running",
		Env:      cloneStringMap(spec.Env),
		Labels:   cloneStringMap(spec.Labels),
		HostPort: m.nextPort,
	}
	m.containers[id] = info
	return cloneContainerInfo(*info), nil
}

func (m *MemoryRuntime) Inspect(_ context.Context, id string) (ContainerInfo, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	info, ok := m.containers[id]
	if !ok {
		return ContainerInfo{}, ErrNotFound
	}
	return cloneContainerInfo(*info), nil
}

func (m *MemoryRuntime) Start(_ context.Context, id string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	info, ok := m.containers[id]
	if !ok {
		return ErrNotFound
	}
	info.State = "running"
	return nil
}

func (m *MemoryRuntime) Stop(_ context.Context, id string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	info, ok := m.containers[id]
	if !ok {
		return ErrNotFound
	}
	info.State = "stopped"
	return nil
}

func (m *MemoryRuntime) Pause(_ context.Context, id string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	info, ok := m.containers[id]
	if !ok {
		return ErrNotFound
	}
	if info.State == "paused" {
		return nil
	}
	if info.State != "running" {
		return fmt.Errorf("%w: cannot pause container in state %q", ErrInvalidState, info.State)
	}
	info.State = "paused"
	return nil
}

func (m *MemoryRuntime) Unpause(_ context.Context, id string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	info, ok := m.containers[id]
	if !ok {
		return ErrNotFound
	}
	info.State = "running"
	return nil
}

func (m *MemoryRuntime) Remove(_ context.Context, id string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	delete(m.containers, id)
	return nil
}

func (m *MemoryRuntime) CreateVolume(_ context.Context, name string, labels map[string]string) (string, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	safe := sanitizeDockerName(name)
	if safe == "" {
		safe = "memvol_" + randomHex(6)
	}
	m.volumes[safe] = cloneStringMap(labels)
	return safe, nil
}

func (m *MemoryRuntime) RemoveVolume(_ context.Context, name string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	delete(m.volumes, name)
	return nil
}

// Count returns the number of live containers tracked in MemoryRuntime.
func (m *MemoryRuntime) Count() int {
	m.mu.Lock()
	defer m.mu.Unlock()
	return len(m.containers)
}

func cloneContainerInfo(in ContainerInfo) ContainerInfo {
	in.Env = cloneStringMap(in.Env)
	in.Labels = cloneStringMap(in.Labels)
	return in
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

// dockerResourceName builds a Docker container or volume name that never
// exceeds 63 characters while always preserving the trailing unique suffix.
func dockerResourceName(prefix, app, suffix string) string {
	safePrefix := sanitizeDockerSegment(prefix)
	safeSuffix := sanitizeDockerSegment(suffix)
	safeApp := sanitizeDockerSegment(app)

	if safeSuffix == "" {
		return sanitizeDockerName(safePrefix + "-" + safeApp)
	}
	if len(safePrefix)+1+len(safeSuffix) >= 63 {
		return sanitizeDockerName(safeSuffix)
	}

	budget := 63 - len(safePrefix) - len(safeSuffix) - 2
	if budget > 20 {
		budget = 20
	}
	if budget <= 0 || safeApp == "" {
		return safePrefix + "-" + safeSuffix
	}
	if len(safeApp) > budget {
		safeApp = strings.TrimRight(safeApp[:budget], "-._")
	}
	if safeApp == "" {
		return safePrefix + "-" + safeSuffix
	}
	return safePrefix + "-" + safeApp + "-" + safeSuffix
}

func sanitizeDockerSegment(raw string) string {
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

func sanitizeDockerName(raw string) string {
	res := sanitizeDockerSegment(raw)
	if len(res) > 63 {
		// Preserve trailing characters so unique ID suffixes survive clamping.
		head := strings.TrimRight(res[:30], "-._")
		tail := strings.TrimLeft(res[len(res)-32:], "-._")
		if head != "" && tail != "" {
			res = head + "-" + tail
		} else {
			res = res[len(res)-63:]
		}
		if len(res) > 63 {
			res = res[len(res)-63:]
		}
	}
	return res
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

func decodeOptionalJSON(r *http.Request, dst any) error {
	if r.Body == nil {
		return nil
	}
	data, err := io.ReadAll(io.LimitReader(r.Body, 1<<20))
	if err != nil {
		return err
	}
	if len(bytes.TrimSpace(data)) == 0 {
		return nil
	}
	return json.Unmarshal(data, dst)
}

func matchesMetadataQuery(meta map[string]string, q url.Values) bool {
	for k, vals := range q {
		if !strings.HasPrefix(k, "metadata.") {
			continue
		}
		metaKey := strings.TrimPrefix(k, "metadata.")
		if len(vals) == 0 {
			continue
		}
		if meta[metaKey] != vals[0] {
			return false
		}
	}
	return true
}
