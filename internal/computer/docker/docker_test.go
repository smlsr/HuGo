package docker_test

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/hugo-ai/hugo/internal/boxproto"
	"github.com/hugo-ai/hugo/internal/buildinfo"
	"github.com/hugo-ai/hugo/internal/computer/docker"
	"github.com/hugo-ai/hugo/internal/telemetry"
	"github.com/hugo-ai/hugo/pkg/ports"
	"github.com/hugo-ai/hugo/pkg/ports/computer/conformance"
	"github.com/hugo-ai/hugo/pkg/ports/computer/fake"
)

type syncBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (b *syncBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.Write(p)
}

func (b *syncBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.String()
}

type fakeVolume struct {
	name    string
	labels  map[string]string
	box     *fake.Box
	privKey ed25519.PrivateKey
}

type fakeContainer struct {
	id           string
	name         string
	image        string
	env          []string
	labels       map[string]string
	nanoCPUs     int64
	memoryBytes  int64
	volumeName   string
	mountTarget  string
	bindHostIP   string
	hostPort     int
	status       string // "created", "running", "paused", "exited"
	createdUnix  int64
	boxSrv       *boxproto.Server
	httpSrv      *http.Server
	ln           net.Listener
	overrideHost string
}

// fakeDockerDaemon is an in-memory Docker Engine REST API double with real
// loopback boxproto.Server instances backed by per-volume persistent fake.Box
// filesystems. It never opens external network connections.
type fakeDockerDaemon struct {
	mu sync.Mutex

	seq        int
	images     map[string]bool
	pulled     []string
	volumes    map[string]*fakeVolume
	containers map[string]*fakeContainer
	byName     map[string]string

	pingStatus           int
	startFailOnce        bool
	removeVolumeFailOnce bool
	pullErrMessage       string
	overrideEndpointIP   string
}

func newFakeDockerDaemon(t *testing.T, preloadedImages ...string) *fakeDockerDaemon {
	t.Helper()
	d := &fakeDockerDaemon{
		images:     make(map[string]bool),
		volumes:    make(map[string]*fakeVolume),
		containers: make(map[string]*fakeContainer),
		byName:     make(map[string]string),
		pingStatus: http.StatusOK,
	}
	for _, img := range preloadedImages {
		d.images[img] = true
	}
	t.Cleanup(d.closeAll)
	return d
}

func (d *fakeDockerDaemon) closeAll() {
	d.mu.Lock()
	var toClose []*fakeContainer
	for _, c := range d.containers {
		toClose = append(toClose, c)
	}
	d.mu.Unlock()
	for _, c := range toClose {
		d.stopBoxListener(c)
	}
}

func (d *fakeDockerDaemon) serveUnix(t *testing.T) string {
	t.Helper()
	sockPath := filepath.Join(t.TempDir(), "docker.sock")
	ln, err := net.Listen("unix", sockPath)
	if err != nil {
		t.Fatalf("listen unix %s: %v", sockPath, err)
	}
	srv := &http.Server{Handler: d}
	go func() { _ = srv.Serve(ln) }()
	t.Cleanup(func() {
		_ = srv.Close()
		_ = ln.Close()
	})
	return sockPath
}

func (d *fakeDockerDaemon) serveHTTP(t *testing.T) *httptest.Server {
	t.Helper()
	ts := httptest.NewServer(d)
	t.Cleanup(ts.Close)
	return ts
}

func (d *fakeDockerDaemon) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	path := r.URL.Path
	switch {
	case r.Method == http.MethodGet && path == "/_ping":
		d.mu.Lock()
		st := d.pingStatus
		d.mu.Unlock()
		if st != http.StatusOK {
			writeDockerErr(w, st, "daemon unavailable")
			return
		}
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte("OK"))

	case r.Method == http.MethodGet && strings.HasPrefix(path, "/images/") && strings.HasSuffix(path, "/json"):
		rawName := strings.TrimSuffix(strings.TrimPrefix(path, "/images/"), "/json")
		imgName, _ := url.PathUnescape(rawName)
		d.mu.Lock()
		exists := d.images[imgName]
		d.mu.Unlock()
		if !exists {
			writeDockerErr(w, http.StatusNotFound, "No such image: "+imgName)
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"Id": "sha256:fake", "RepoTags": []string{imgName}})

	case r.Method == http.MethodPost && path == "/images/create":
		fromImage := r.URL.Query().Get("fromImage")
		tag := r.URL.Query().Get("tag")
		fullRef := fromImage
		if tag != "" && !strings.Contains(fromImage, "@") {
			fullRef = fromImage + ":" + tag
		}
		d.mu.Lock()
		pullErr := d.pullErrMessage
		d.mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusOK)
		if pullErr != "" {
			_ = json.NewEncoder(w).Encode(map[string]any{"error": pullErr})
			return
		}
		d.mu.Lock()
		d.images[fullRef] = true
		d.images[fromImage] = true
		d.pulled = append(d.pulled, fullRef)
		d.mu.Unlock()
		_ = json.NewEncoder(w).Encode(map[string]any{"status": "Pulling from " + fromImage})
		_ = json.NewEncoder(w).Encode(map[string]any{"status": "Status: Downloaded newer image"})

	case r.Method == http.MethodPost && path == "/volumes/create":
		var req struct {
			Name   string            `json:"Name"`
			Labels map[string]string `json:"Labels"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			writeDockerErr(w, http.StatusBadRequest, err.Error())
			return
		}
		d.mu.Lock()
		v, exists := d.volumes[req.Name]
		if !exists {
			_, priv, err := ed25519.GenerateKey(rand.Reader)
			if err != nil {
				d.mu.Unlock()
				writeDockerErr(w, http.StatusInternalServerError, err.Error())
				return
			}
			v = &fakeVolume{
				name:    req.Name,
				labels:  cloneMap(req.Labels),
				box:     fake.NewBox(fake.WithBoxVersion(buildinfo.FullVersion())),
				privKey: priv,
			}
			d.volumes[req.Name] = v
		}
		d.mu.Unlock()
		writeJSON(w, http.StatusCreated, map[string]any{"Name": v.name, "Labels": v.labels})

	case r.Method == http.MethodGet && strings.HasPrefix(path, "/volumes/"):
		name, _ := url.PathUnescape(strings.TrimPrefix(path, "/volumes/"))
		d.mu.Lock()
		v, ok := d.volumes[name]
		d.mu.Unlock()
		if !ok {
			writeDockerErr(w, http.StatusNotFound, "no such volume")
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"Name": v.name, "Labels": v.labels})

	case r.Method == http.MethodDelete && strings.HasPrefix(path, "/volumes/"):
		name, _ := url.PathUnescape(strings.TrimPrefix(path, "/volumes/"))
		d.mu.Lock()
		if d.removeVolumeFailOnce {
			d.removeVolumeFailOnce = false
			d.mu.Unlock()
			writeDockerErr(w, http.StatusInternalServerError, "injected volume removal error")
			return
		}
		for _, c := range d.containers {
			if c.volumeName == name {
				d.mu.Unlock()
				writeDockerErr(w, http.StatusConflict, "volume is in use")
				return
			}
		}
		if _, ok := d.volumes[name]; !ok {
			d.mu.Unlock()
			writeDockerErr(w, http.StatusNotFound, "no such volume")
			return
		}
		delete(d.volumes, name)
		d.mu.Unlock()
		w.WriteHeader(http.StatusNoContent)

	case r.Method == http.MethodPost && path == "/containers/create":
		d.handleContainerCreate(w, r)

	case r.Method == http.MethodGet && path == "/containers/json":
		d.handleContainerList(w, r)

	case strings.HasPrefix(path, "/containers/"):
		d.handleContainerOp(w, r)

	default:
		writeDockerErr(w, http.StatusNotFound, "not found: "+path)
	}
}

func (d *fakeDockerDaemon) handleContainerCreate(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Image      string            `json:"Image"`
		Env        []string          `json:"Env"`
		Labels     map[string]string `json:"Labels"`
		HostConfig struct {
			Mounts []struct {
				Type   string `json:"Type"`
				Source string `json:"Source"`
				Target string `json:"Target"`
			} `json:"Mounts"`
			PortBindings map[string][]struct {
				HostIP   string `json:"HostIp"`
				HostPort string `json:"HostPort"`
			} `json:"PortBindings"`
			NanoCpus int64 `json:"NanoCpus"`
			Memory   int64 `json:"Memory"`
		} `json:"HostConfig"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeDockerErr(w, http.StatusBadRequest, err.Error())
		return
	}

	name := r.URL.Query().Get("name")
	d.mu.Lock()
	if name != "" {
		if _, exists := d.byName[name]; exists {
			d.mu.Unlock()
			writeDockerErr(w, http.StatusConflict, "Conflict. The container name is already in use")
			return
		}
	}
	d.seq++
	id := fmt.Sprintf("ctr%012d", d.seq)
	if name == "" {
		name = "unnamed-" + id
	}

	var volName, mountTarget string
	for _, m := range req.HostConfig.Mounts {
		if m.Type == "volume" {
			volName = m.Source
			mountTarget = m.Target
			break
		}
	}
	bindIP := "127.0.0.1"
	if bs := req.HostConfig.PortBindings["7718/tcp"]; len(bs) > 0 && bs[0].HostIP != "" {
		bindIP = bs[0].HostIP
	}

	c := &fakeContainer{
		id:           id,
		name:         name,
		image:        req.Image,
		env:          append([]string(nil), req.Env...),
		labels:       cloneMap(req.Labels),
		nanoCPUs:     req.HostConfig.NanoCpus,
		memoryBytes:  req.HostConfig.Memory,
		volumeName:   volName,
		mountTarget:  mountTarget,
		bindHostIP:   bindIP,
		status:       "created",
		createdUnix:  time.Now().UTC().Unix(),
		overrideHost: d.overrideEndpointIP,
	}
	d.containers[id] = c
	d.byName[name] = id
	d.mu.Unlock()

	writeJSON(w, http.StatusCreated, map[string]any{"Id": id})
}

func (d *fakeDockerDaemon) handleContainerList(w http.ResponseWriter, r *http.Request) {
	var wantedLabels []string
	if rawFilters := r.URL.Query().Get("filters"); rawFilters != "" {
		var parsed map[string][]string
		if err := json.Unmarshal([]byte(rawFilters), &parsed); err != nil {
			writeDockerErr(w, http.StatusBadRequest, "invalid filters")
			return
		}
		wantedLabels = parsed["label"]
	}

	d.mu.Lock()
	items := make([]map[string]any, 0, len(d.containers))
	for _, c := range d.containers {
		if !matchesDockerLabelFilters(c.labels, wantedLabels) {
			continue
		}
		items = append(items, map[string]any{
			"Id":      c.id,
			"Names":   []string{"/" + c.name},
			"Image":   c.image,
			"State":   c.status,
			"Created": c.createdUnix,
			"Labels":  cloneMap(c.labels),
		})
	}
	d.mu.Unlock()
	writeJSON(w, http.StatusOK, items)
}

func (d *fakeDockerDaemon) handleContainerOp(w http.ResponseWriter, r *http.Request) {
	rest := strings.TrimPrefix(r.URL.Path, "/containers/")
	parts := strings.SplitN(rest, "/", 2)
	idOrName, _ := url.PathUnescape(parts[0])
	op := ""
	if len(parts) == 2 {
		op = parts[1]
	}

	d.mu.Lock()
	c := d.findContainerLocked(idOrName)
	if c == nil {
		d.mu.Unlock()
		writeDockerErr(w, http.StatusNotFound, "No such container: "+idOrName)
		return
	}

	switch {
	case r.Method == http.MethodGet && op == "json":
		payload := d.inspectPayloadLocked(c)
		d.mu.Unlock()
		writeJSON(w, http.StatusOK, payload)

	case r.Method == http.MethodPost && op == "start":
		if d.startFailOnce {
			d.startFailOnce = false
			d.mu.Unlock()
			writeDockerErr(w, http.StatusInternalServerError, "injected start failure")
			return
		}
		if c.status == "running" {
			d.mu.Unlock()
			w.WriteHeader(http.StatusNotModified)
			return
		}
		vol := d.volumes[c.volumeName]
		d.mu.Unlock()
		if err := d.startBoxListener(c, vol); err != nil {
			writeDockerErr(w, http.StatusInternalServerError, err.Error())
			return
		}
		w.WriteHeader(http.StatusNoContent)

	case r.Method == http.MethodPost && op == "stop":
		if c.status == "exited" || c.status == "created" {
			d.mu.Unlock()
			w.WriteHeader(http.StatusNotModified)
			return
		}
		d.mu.Unlock()
		d.stopBoxListener(c)
		d.mu.Lock()
		c.status = "exited"
		d.mu.Unlock()
		w.WriteHeader(http.StatusNoContent)

	case r.Method == http.MethodPost && op == "unpause":
		if c.status == "paused" {
			c.status = "running"
		}
		d.mu.Unlock()
		w.WriteHeader(http.StatusNoContent)

	case r.Method == http.MethodDelete && op == "":
		delete(d.containers, c.id)
		delete(d.byName, c.name)
		d.mu.Unlock()
		d.stopBoxListener(c)
		w.WriteHeader(http.StatusNoContent)

	default:
		d.mu.Unlock()
		writeDockerErr(w, http.StatusNotFound, "unknown op: "+op)
	}
}

func (d *fakeDockerDaemon) findContainerLocked(idOrName string) *fakeContainer {
	if c, ok := d.containers[idOrName]; ok {
		return c
	}
	if id, ok := d.byName[idOrName]; ok {
		return d.containers[id]
	}
	return nil
}

func (d *fakeDockerDaemon) inspectPayloadLocked(c *fakeContainer) map[string]any {
	portsMap := map[string]any{}
	if c.status == "running" && c.hostPort > 0 {
		hostIP := c.bindHostIP
		if c.overrideHost != "" {
			hostIP = c.overrideHost
		}
		portsMap["7718/tcp"] = []map[string]string{
			{"HostIp": hostIP, "HostPort": strconv.Itoa(c.hostPort)},
		}
	}
	var mounts []map[string]any
	if c.volumeName != "" {
		mounts = append(mounts, map[string]any{
			"Type":        "volume",
			"Name":        c.volumeName,
			"Source":      "/var/lib/docker/volumes/" + c.volumeName + "/_data",
			"Destination": c.mountTarget,
		})
	}
	return map[string]any{
		"Id":      c.id,
		"Name":    "/" + c.name,
		"Created": time.Unix(c.createdUnix, 0).UTC().Format(time.RFC3339Nano),
		"State": map[string]any{
			"Status":  c.status,
			"Running": c.status == "running",
			"Paused":  c.status == "paused",
		},
		"Config": map[string]any{
			"Image":  c.image,
			"Labels": cloneMap(c.labels),
		},
		"Mounts": mounts,
		"NetworkSettings": map[string]any{
			"Ports": portsMap,
		},
	}
}

func (d *fakeDockerDaemon) startBoxListener(c *fakeContainer, vol *fakeVolume) error {
	boxToken := "fake-default-token"
	for _, kv := range c.env {
		if k, v, ok := strings.Cut(kv, "="); ok && k == "HUGO_BOX_TOKEN" && v != "" {
			boxToken = v
		}
	}

	var (
		box     *fake.Box
		privKey ed25519.PrivateKey
	)
	if vol != nil {
		box = vol.box
		privKey = vol.privKey
	} else {
		box = fake.NewBox(fake.WithBoxVersion(buildinfo.FullVersion()))
	}

	boxSrv, err := boxproto.NewServer(boxproto.ServerConfig{
		Token:      boxToken,
		PrivateKey: privKey,
		Logger:     telemetry.NewLogger("hugo-boxd", telemetry.WithLogOutput(io.Discard), telemetry.WithDisableOTelLogBridge()),
	})
	if err != nil {
		return err
	}
	registerFakeBoxHandlers(boxSrv, box)

	ln, err := net.Listen("tcp", net.JoinHostPort(c.bindHostIP, "0"))
	if err != nil {
		_ = boxSrv.Close()
		return err
	}
	httpSrv := &http.Server{Handler: boxSrv.Handler()}
	go func() { _ = httpSrv.Serve(ln) }()

	tcpAddr := ln.Addr().(*net.TCPAddr)
	d.mu.Lock()
	c.boxSrv = boxSrv
	c.httpSrv = httpSrv
	c.ln = ln
	c.hostPort = tcpAddr.Port
	c.status = "running"
	d.mu.Unlock()
	return nil
}

func (d *fakeDockerDaemon) stopBoxListener(c *fakeContainer) {
	d.mu.Lock()
	httpSrv := c.httpSrv
	boxSrv := c.boxSrv
	ln := c.ln
	c.httpSrv = nil
	c.boxSrv = nil
	c.ln = nil
	c.hostPort = 0
	d.mu.Unlock()

	if boxSrv != nil {
		_ = boxSrv.Close()
	}
	if httpSrv != nil {
		_ = httpSrv.Close()
	}
	if ln != nil {
		_ = ln.Close()
	}
}

func (d *fakeDockerDaemon) addUnmanagedContainer(name string) {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.seq++
	id := fmt.Sprintf("unmanaged%06d", d.seq)
	d.containers[id] = &fakeContainer{
		id:          id,
		name:        name,
		image:       "postgres:17",
		labels:      map[string]string{"owner": "user-manual"},
		status:      "running",
		createdUnix: time.Now().UTC().Unix(),
	}
	d.byName[name] = id
}

func (d *fakeDockerDaemon) stats() (containers, volumes int) {
	d.mu.Lock()
	defer d.mu.Unlock()
	return len(d.containers), len(d.volumes)
}

func (d *fakeDockerDaemon) getContainer(id string) *fakeContainer {
	d.mu.Lock()
	defer d.mu.Unlock()
	c := d.containers[id]
	if c == nil {
		return nil
	}
	cp := *c
	cp.env = append([]string(nil), c.env...)
	cp.labels = cloneMap(c.labels)
	return &cp
}

func (d *fakeDockerDaemon) pulledImages() []string {
	d.mu.Lock()
	defer d.mu.Unlock()
	return append([]string(nil), d.pulled...)
}

func registerFakeBoxHandlers(srv *boxproto.Server, box *fake.Box) {
	srv.RegisterStream(ports.BoxMethodExec, func(ctx context.Context, params json.RawMessage, send boxproto.StreamSender) (any, error) {
		var req ports.ExecRequest
		if err := json.Unmarshal(params, &req); err != nil {
			return nil, err
		}
		ch := make(chan ports.ExecChunk, 32)
		var sendErr error
		done := make(chan struct{})
		go func() {
			defer close(done)
			for chunk := range ch {
				if sendErr == nil {
					sendErr = send.SendNotification("exec.chunk", chunk)
				}
			}
		}()
		res, err := box.Exec(ctx, req, ch)
		<-done
		if err != nil {
			return nil, err
		}
		if sendErr != nil {
			return nil, sendErr
		}
		return res, nil
	})
	srv.RegisterUnary(ports.BoxMethodFilesRead, func(ctx context.Context, params json.RawMessage) (any, error) {
		var req ports.FileReadRequest
		if err := json.Unmarshal(params, &req); err != nil {
			return nil, err
		}
		return box.Files().Read(ctx, req)
	})
	srv.RegisterUnary(ports.BoxMethodFilesWrite, func(ctx context.Context, params json.RawMessage) (any, error) {
		var req ports.FileWriteRequest
		if err := json.Unmarshal(params, &req); err != nil {
			return nil, err
		}
		return box.Files().Write(ctx, req)
	})
	srv.RegisterUnary(ports.BoxMethodFilesList, func(ctx context.Context, params json.RawMessage) (any, error) {
		var req ports.FileListRequest
		if err := json.Unmarshal(params, &req); err != nil {
			return nil, err
		}
		return box.Files().List(ctx, req)
	})
	srv.RegisterUnary(ports.BoxMethodFilesStat, func(ctx context.Context, params json.RawMessage) (any, error) {
		var req ports.FileStatRequest
		if err := json.Unmarshal(params, &req); err != nil {
			return nil, err
		}
		return box.Files().Stat(ctx, req)
	})
	srv.RegisterUnary(ports.BoxMethodFilesDelete, func(ctx context.Context, params json.RawMessage) (any, error) {
		var req ports.FileDeleteRequest
		if err := json.Unmarshal(params, &req); err != nil {
			return nil, err
		}
		return box.Files().Delete(ctx, req)
	})
}

func matchesDockerLabelFilters(have map[string]string, filters []string) bool {
	for _, expr := range filters {
		if k, v, ok := strings.Cut(expr, "="); ok {
			got, exists := have[k]
			if !exists || got != v {
				return false
			}
		} else if _, exists := have[expr]; !exists {
			return false
		}
	}
	return true
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

func writeDockerErr(w http.ResponseWriter, status int, msg string) {
	writeJSON(w, status, map[string]string{"message": msg})
}

func cloneMap(in map[string]string) map[string]string {
	if len(in) == 0 {
		return nil
	}
	out := make(map[string]string, len(in))
	for k, v := range in {
		out[k] = v
	}
	return out
}

// TestAC1_ConformanceSuiteLocalDockerAndDouble covers AC-1:
// Given the conformance suite, when it runs against the local Docker provider
// and its double, then create, exec, stop, start, persistence and destroy all pass.
func TestAC1_ConformanceSuiteLocalDockerAndDouble(t *testing.T) {
	t.Run("local_docker_unix_socket_boxproto_conformance", func(t *testing.T) {
		const (
			testImage = "registry.hugo.example/computer:test"
			boxToken  = "super-secret-box-token-ac1"
		)
		daemon := newFakeDockerDaemon(t, testImage)
		sockPath := daemon.serveUnix(t)

		var logBuf syncBuffer
		logger := telemetry.NewLogger("hugo-boxd", telemetry.WithLogOutput(&logBuf), telemetry.WithDisableOTelLogBridge())

		prov, err := docker.New(docker.Config{
			Host:        "unix://" + sockPath,
			StopTimeout: time.Second,
			Logger:      logger,
		})
		if err != nil {
			t.Fatalf("docker.New: %v", err)
		}
		defer func() { _ = prov.Close() }()

		desc := prov.Describe()
		if desc.ID != docker.ProviderID || desc.Capabilities.Pause || !desc.Capabilities.PersistentDisk || desc.Capabilities.BillsWhileRunning || !desc.Capabilities.Desktop {
			t.Fatalf("unexpected Describe(): %+v", desc)
		}

		pins := boxproto.NewMemoryPinStore()
		var dialedEndpoints []string
		var openClients []*boxproto.Client
		t.Cleanup(func() {
			for _, c := range openClients {
				_ = c.Close()
			}
		})

		spec := ports.Spec{
			ComputerID: "comp-conformance-01",
			BotID:      "bot-atlas",
			Size:       ports.ComputerSizeStandard,
			Region:     "local",
			Image:      testImage,
			BoxToken:   boxToken,
			Timezone:   "UTC",
			Locale:     "en_US.UTF-8",
			Labels: map[string]string{
				"account_id": "acct-acme",
				"account":    "acme",
			},
		}

		conformance.Run(t, conformance.Suite{
			Provider: prov,
			Spec:     &spec,
			Dial: func(ctx context.Context, ref ports.Ref, ep ports.Endpoint) (ports.Box, error) {
				if !strings.HasPrefix(ep.URL, "ws://127.0.0.1:") || !strings.HasSuffix(ep.URL, "/box") {
					return nil, fmt.Errorf("expected loopback ws://127.0.0.1:<port>/box endpoint, got %q", ep.URL)
				}
				dialedEndpoints = append(dialedEndpoints, ep.URL)

				// Inspect container metadata on the first dial to assert volume mount, labels, env, and size limits.
				if len(dialedEndpoints) == 1 {
					c := daemon.getContainer(ref.ProviderRef)
					if c == nil {
						return nil, fmt.Errorf("container %s missing in daemon", ref.ProviderRef)
					}
					if c.mountTarget != ports.BoxHomeDir || c.volumeName != "hugo-home-comp-conformance-01" {
						return nil, fmt.Errorf("unexpected volume mount: vol=%q target=%q", c.volumeName, c.mountTarget)
					}
					if c.labels[docker.LabelManaged] != "true" || c.labels[docker.LabelProvider] != docker.ProviderID ||
						c.labels[docker.LabelComputerID] != spec.ComputerID || c.labels[docker.LabelBotID] != spec.BotID ||
						c.labels[docker.LabelAccountID] != "acct-acme" || c.labels[docker.LabelVolume] != c.volumeName {
						return nil, fmt.Errorf("unexpected container labels: %+v", c.labels)
					}
					if c.nanoCPUs != 4_000_000_000 || c.memoryBytes != 8*1024*1024*1024 {
						return nil, fmt.Errorf("unexpected standard resource limits: cpus=%d mem=%d", c.nanoCPUs, c.memoryBytes)
					}
					envJoined := strings.Join(c.env, "\n")
					for _, wantEnv := range []string{
						"HUGO_BOX_TOKEN=" + boxToken,
						"HUGO_COMPUTER_ID=comp-conformance-01",
						"HUGO_HOME=/home/hugo",
						"TZ=UTC",
						"LANG=en_US.UTF-8",
					} {
						if !strings.Contains(envJoined, wantEnv) {
							return nil, fmt.Errorf("missing expected env %q", wantEnv)
						}
					}
				}

				client, dialErr := boxproto.Dial(ctx, boxproto.ClientConfig{
					ComputerID: spec.ComputerID,
					Endpoint:   ep,
					Token:      boxToken,
					PinStore:   pins,
					Logger:     telemetry.NewLogger("hugod", telemetry.WithLogOutput(io.Discard), telemetry.WithDisableOTelLogBridge()),
				})
				if dialErr != nil {
					return nil, dialErr
				}
				openClients = append(openClients, client)
				return client, nil
			},
		})

		if len(dialedEndpoints) < 2 {
			t.Fatalf("expected at least 2 dials (before and after stop/start), got %d", len(dialedEndpoints))
		}
		if cCount, vCount := daemon.stats(); cCount != 0 || vCount != 0 {
			t.Fatalf("expected 0 leaked containers and volumes after Destroy, got containers=%d volumes=%d", cCount, vCount)
		}

		// Verify structured box.prov_docker logs and zero BoxToken leakage.
		rawLogs := logBuf.String()
		if strings.Contains(rawLogs, boxToken) {
			t.Fatalf("structured logs leaked HUGO_BOX_TOKEN")
		}
		outcomes := map[string]bool{}
		for _, line := range strings.Split(strings.TrimSpace(rawLogs), "\n") {
			if strings.TrimSpace(line) == "" {
				continue
			}
			var rec map[string]any
			if err := json.Unmarshal([]byte(line), &rec); err != nil {
				t.Fatalf("invalid JSON log line %q: %v", line, err)
			}
			if rec["msg"] == "box.prov_docker" {
				for _, f := range []string{"ts", "level", "service", "version", "commit", "account_id", "bot_id", "run_id", "outcome"} {
					if _, ok := rec[f]; !ok {
						t.Fatalf("box.prov_docker log missing field %q: %s", f, line)
					}
				}
				if out, ok := rec["outcome"].(string); ok {
					outcomes[out] = true
				}
			}
		}
		for _, want := range []string{"created", "stopped", "started", "destroyed"} {
			if !outcomes[want] {
				t.Fatalf("missing expected box.prov_docker outcome %q; saw %+v", want, outcomes)
			}
		}
	})

	t.Run("fake_provider_double_conformance", func(t *testing.T) {
		double := fake.NewProvider()
		conformance.Run(t, conformance.Suite{
			Provider: double,
			Dial:     double.Dial,
		})
	})

	t.Run("docker_tcp_host_auto_pulls_missing_image_and_applies_sizes", func(t *testing.T) {
		daemon := newFakeDockerDaemon(t) // empty image catalog forces pull
		ts := daemon.serveHTTP(t)
		tcpHost := "tcp://" + strings.TrimPrefix(ts.URL, "http://")

		prov, err := docker.New(docker.Config{
			Host:        tcpHost,
			StopTimeout: time.Second,
		})
		if err != nil {
			t.Fatalf("docker.New tcp: %v", err)
		}
		defer func() { _ = prov.Close() }()

		ctx := context.Background()
		smallRef, err := prov.Create(ctx, ports.Spec{
			ComputerID: "comp-small",
			Size:       ports.ComputerSizeSmall,
			Image:      "localhost:5000/hugo/computer",
		})
		if err != nil {
			t.Fatalf("Create small: %v", err)
		}
		defer func() { _ = prov.Destroy(ctx, *smallRef) }()

		if pulled := daemon.pulledImages(); len(pulled) != 1 || pulled[0] != "localhost:5000/hugo/computer:latest" {
			t.Fatalf("pulled images = %v, want [localhost:5000/hugo/computer:latest]", pulled)
		}
		smallCtr := daemon.getContainer(smallRef.ProviderRef)
		if smallCtr.nanoCPUs != 2_000_000_000 || smallCtr.memoryBytes != 4*1024*1024*1024 {
			t.Fatalf("small size limits = (%d, %d), want (2e9, 4GiB)", smallCtr.nanoCPUs, smallCtr.memoryBytes)
		}

		largeRef, err := prov.Create(ctx, ports.Spec{
			ComputerID: "comp-large",
			Size:       ports.ComputerSizeLarge,
			Image:      "localhost:5000/hugo/computer",
		})
		if err != nil {
			t.Fatalf("Create large: %v", err)
		}
		defer func() { _ = prov.Destroy(ctx, *largeRef) }()

		largeCtr := daemon.getContainer(largeRef.ProviderRef)
		if largeCtr.nanoCPUs != 8_000_000_000 || largeCtr.memoryBytes != 16*1024*1024*1024 {
			t.Fatalf("large size limits = (%d, %d), want (8e9, 16GiB)", largeCtr.nanoCPUs, largeCtr.memoryBytes)
		}
	})
}

// TestAC2_DockerNotRunningReturnsProviderUnavailableWithDaemonHint covers AC-2:
// Given Docker is not running, when Create is called, then the error is
// `ports.ErrProviderUnavailable` (`computer.ErrProviderUnavailable`) with the daemon hint.
func TestAC2_DockerNotRunningReturnsProviderUnavailableWithDaemonHint(t *testing.T) {
	assertUnavailableWithHint := func(t *testing.T, err error) {
		t.Helper()
		if err == nil {
			t.Fatal("expected error when Docker daemon is not running, got nil")
		}
		if !errors.Is(err, ports.ErrProviderUnavailable) {
			t.Fatalf("error = %v, want errors.Is(_, ports.ErrProviderUnavailable)", err)
		}
		lower := strings.ToLower(err.Error())
		for _, want := range []string{"docker daemon", "not running", "start"} {
			if !strings.Contains(lower, want) {
				t.Fatalf("error %q missing daemon hint substring %q", err.Error(), want)
			}
		}
	}

	t.Run("missing_unix_socket", func(t *testing.T) {
		missingSock := filepath.Join(t.TempDir(), "missing-docker.sock")
		prov, err := docker.New(docker.Config{
			Host: "unix://" + missingSock,
		})
		if err != nil {
			t.Fatalf("docker.New: %v", err)
		}
		defer func() { _ = prov.Close() }()

		_, err = prov.Create(context.Background(), ports.Spec{
			ComputerID: "comp-unavail-1",
			Size:       ports.ComputerSizeSmall,
		})
		assertUnavailableWithHint(t, err)
	})

	t.Run("closed_tcp_port_via_DOCKER_HOST_env", func(t *testing.T) {
		ln, err := net.Listen("tcp", "127.0.0.1:0")
		if err != nil {
			t.Fatalf("listen ephemeral: %v", err)
		}
		closedAddr := ln.Addr().String()
		_ = ln.Close()

		prov, err := docker.NewFromEnv(func(k string) string {
			if k == "DOCKER_HOST" {
				return "tcp://" + closedAddr
			}
			return ""
		})
		if err != nil {
			t.Fatalf("docker.NewFromEnv: %v", err)
		}
		defer func() { _ = prov.Close() }()

		_, err = prov.Create(context.Background(), ports.Spec{
			ComputerID: "comp-unavail-2",
		})
		assertUnavailableWithHint(t, err)
	})

	t.Run("daemon_ping_returns_503", func(t *testing.T) {
		daemon := newFakeDockerDaemon(t)
		daemon.pingStatus = http.StatusServiceUnavailable
		ts := daemon.serveHTTP(t)

		prov, err := docker.New(docker.Config{Host: ts.URL})
		if err != nil {
			t.Fatalf("docker.New: %v", err)
		}
		defer func() { _ = prov.Close() }()

		_, err = prov.Create(context.Background(), ports.Spec{ComputerID: "comp-503"})
		assertUnavailableWithHint(t, err)
	})

	t.Run("credentials_in_docker_host_are_scrubbed_from_errors_and_logs", func(t *testing.T) {
		ln, err := net.Listen("tcp", "127.0.0.1:0")
		if err != nil {
			t.Fatalf("listen ephemeral: %v", err)
		}
		closedAddr := ln.Addr().String()
		_ = ln.Close()

		var logBuf syncBuffer
		logger := telemetry.NewLogger("hugo-boxd", telemetry.WithLogOutput(&logBuf), telemetry.WithDisableOTelLogBridge())

		prov, err := docker.New(docker.Config{
			Host:   "http://dockeruser:top-secret-password@" + closedAddr,
			Logger: logger,
		})
		if err != nil {
			t.Fatalf("docker.New: %v", err)
		}
		defer func() { _ = prov.Close() }()

		_, err = prov.Create(context.Background(), ports.Spec{ComputerID: "comp-scrub"})
		assertUnavailableWithHint(t, err)
		if strings.Contains(err.Error(), "top-secret-password") || strings.Contains(logBuf.String(), "top-secret-password") {
			t.Fatalf("DOCKER_HOST credentials leaked in error (%q) or logs (%q)", err.Error(), logBuf.String())
		}
	})

	t.Run("canceled_context_returns_context_canceled", func(t *testing.T) {
		daemon := newFakeDockerDaemon(t)
		ts := daemon.serveHTTP(t)
		prov, err := docker.New(docker.Config{Host: ts.URL})
		if err != nil {
			t.Fatalf("docker.New: %v", err)
		}
		defer func() { _ = prov.Close() }()

		ctx, cancel := context.WithCancel(context.Background())
		cancel()
		if _, err := prov.Create(ctx, ports.Spec{ComputerID: "comp-canceled"}); !errors.Is(err, context.Canceled) {
			t.Fatalf("Create(canceled) = %v, want context.Canceled", err)
		}
	})
}

// TestAC3_CleanupLabelsIdempotencyValidationAndConcurrency covers AC-3:
// verifies label-based ProviderLister cleanup sweeps, idempotent Create/Destroy,
// rollback on start failure, non-loopback endpoint refusal, config/input
// validation, buildinfo-derived default image (no hard-coded version), and
// race-free concurrent lifecycle calls.
func TestAC3_CleanupLabelsIdempotencyValidationAndConcurrency(t *testing.T) {
	t.Run("provider_lister_filters_by_cleanup_labels_and_excludes_unmanaged", func(t *testing.T) {
		daemon := newFakeDockerDaemon(t, "hugo-computer:"+buildinfo.FullVersion())
		daemon.addUnmanagedContainer("user-postgres")
		ts := daemon.serveHTTP(t)

		prov, err := docker.New(docker.Config{Host: ts.URL})
		if err != nil {
			t.Fatalf("docker.New: %v", err)
		}
		defer func() { _ = prov.Close() }()

		ctx := context.Background()
		refA, err := prov.Create(ctx, ports.Spec{
			ComputerID: "comp-acme-1",
			BotID:      "bot-atlas",
			Labels:     map[string]string{"account_id": "acct-acme"},
		})
		if err != nil {
			t.Fatalf("Create A: %v", err)
		}
		refB, err := prov.Create(ctx, ports.Spec{
			ComputerID: "comp-globex-1",
			BotID:      "bot-nova",
			Labels:     map[string]string{"account_id": "acct-globex"},
		})
		if err != nil {
			t.Fatalf("Create B: %v", err)
		}
		if err := prov.Stop(ctx, *refB); err != nil {
			t.Fatalf("Stop B: %v", err)
		}

		// Default image must come from buildinfo.FullVersion() rather than a hard-coded version.
		ctrA := daemon.getContainer(refA.ProviderRef)
		if wantImg := "hugo-computer:" + buildinfo.FullVersion(); ctrA.image != wantImg {
			t.Fatalf("default container image = %q, want %q", ctrA.image, wantImg)
		}

		allManaged, err := prov.List(ctx, map[string]string{docker.LabelManaged: "true"})
		if err != nil {
			t.Fatalf("List managed: %v", err)
		}
		if len(allManaged) != 2 {
			t.Fatalf("List managed len = %d, want 2 (unmanaged container must be excluded): %+v", len(allManaged), allManaged)
		}

		acmeOnly, err := prov.List(ctx, map[string]string{docker.LabelAccountID: "acct-acme"})
		if err != nil {
			t.Fatalf("List acme: %v", err)
		}
		if len(acmeOnly) != 1 || acmeOnly[0].Ref.ProviderRef != refA.ProviderRef || acmeOnly[0].State != ports.StateRunning {
			t.Fatalf("List acme = %+v, want [%s running]", acmeOnly, refA.ProviderRef)
		}
		if acmeOnly[0].CreatedAt.IsZero() {
			t.Fatalf("List acme CreatedAt is zero")
		}

		globexOnly, err := prov.List(ctx, map[string]string{docker.LabelAccountID: "acct-globex"})
		if err != nil {
			t.Fatalf("List globex: %v", err)
		}
		if len(globexOnly) != 1 || globexOnly[0].Ref.ProviderRef != refB.ProviderRef || globexOnly[0].State != ports.StateStopped {
			t.Fatalf("List globex = %+v, want [%s stopped]", globexOnly, refB.ProviderRef)
		}
	})

	t.Run("idempotent_create_and_conflict_on_unmanaged_name", func(t *testing.T) {
		const img = "hugo-computer:test"
		daemon := newFakeDockerDaemon(t, img)
		ts := daemon.serveHTTP(t)

		prov, err := docker.New(docker.Config{Host: ts.URL, DefaultImage: img})
		if err != nil {
			t.Fatalf("docker.New: %v", err)
		}
		defer func() { _ = prov.Close() }()

		ctx := context.Background()
		spec := ports.Spec{ComputerID: "comp-idemp-1", Size: ports.ComputerSizeStandard}
		ref1, err := prov.Create(ctx, spec)
		if err != nil {
			t.Fatalf("Create 1: %v", err)
		}
		ref2, err := prov.Create(ctx, spec)
		if err != nil {
			t.Fatalf("Create 2 (idempotent retry): %v", err)
		}
		if ref1.ProviderRef != ref2.ProviderRef {
			t.Fatalf("idempotent Create returned %q, want %q", ref2.ProviderRef, ref1.ProviderRef)
		}
		if cCount, vCount := daemon.stats(); cCount != 1 || vCount != 1 {
			t.Fatalf("expected 1 container and 1 volume after retry, got %d / %d", cCount, vCount)
		}

		// Conflicting unmanaged container with the same deterministic name must fail with ErrConflict
		// and clean up the freshly created volume.
		daemon.addUnmanagedContainer("hugo-comp-comp-conflict")
		_, err = prov.Create(ctx, ports.Spec{ComputerID: "comp-conflict"})
		if !errors.Is(err, ports.ErrConflict) {
			t.Fatalf("Create conflicting with unmanaged container = %v, want ErrConflict", err)
		}
		if _, vCount := daemon.stats(); vCount != 1 {
			t.Fatalf("conflict leaked volume: got %d volumes, want 1", vCount)
		}
	})

	t.Run("start_failure_rolls_back_and_volume_delete_retry_succeeds", func(t *testing.T) {
		const img = "hugo-computer:test"
		daemon := newFakeDockerDaemon(t, img)
		ts := daemon.serveHTTP(t)

		prov, err := docker.New(docker.Config{Host: ts.URL, DefaultImage: img})
		if err != nil {
			t.Fatalf("docker.New: %v", err)
		}
		defer func() { _ = prov.Close() }()

		ctx := context.Background()
		daemon.startFailOnce = true
		if _, err := prov.Create(ctx, ports.Spec{ComputerID: "comp-rollback"}); err == nil {
			t.Fatal("expected Create error on start failure")
		}
		if cCount, vCount := daemon.stats(); cCount != 0 || vCount != 0 {
			t.Fatalf("start failure leaked resources: containers=%d volumes=%d", cCount, vCount)
		}

		ref, err := prov.Create(ctx, ports.Spec{ComputerID: "comp-volretry"})
		if err != nil {
			t.Fatalf("Create: %v", err)
		}
		daemon.removeVolumeFailOnce = true
		if err := prov.Destroy(ctx, *ref); err == nil {
			t.Fatal("expected Destroy error when volume deletion fails")
		}
		// Container is gone, volume remains until retry.
		if cCount, vCount := daemon.stats(); cCount != 0 || vCount != 1 {
			t.Fatalf("after failed volume delete: containers=%d volumes=%d, want 0/1", cCount, vCount)
		}
		// Retry Destroy removes the remembered volume and succeeds.
		if err := prov.Destroy(ctx, *ref); err != nil {
			t.Fatalf("Destroy retry: %v", err)
		}
		if cCount, vCount := daemon.stats(); cCount != 0 || vCount != 0 {
			t.Fatalf("after Destroy retry: containers=%d volumes=%d, want 0/0", cCount, vCount)
		}
		// Third Destroy is an idempotent no-op.
		if err := prov.Destroy(ctx, *ref); err != nil {
			t.Fatalf("idempotent third Destroy: %v", err)
		}
	})

	t.Run("endpoint_errors_and_loopback_enforcement", func(t *testing.T) {
		const img = "hugo-computer:test"
		daemon := newFakeDockerDaemon(t, img)
		ts := daemon.serveHTTP(t)

		prov, err := docker.New(docker.Config{Host: ts.URL, DefaultImage: img})
		if err != nil {
			t.Fatalf("docker.New: %v", err)
		}
		defer func() { _ = prov.Close() }()

		ctx := context.Background()
		ref, err := prov.Create(ctx, ports.Spec{ComputerID: "comp-ep-1"})
		if err != nil {
			t.Fatalf("Create: %v", err)
		}
		if err := prov.Stop(ctx, *ref); err != nil {
			t.Fatalf("Stop: %v", err)
		}
		if _, err := prov.Endpoint(ctx, *ref); !errors.Is(err, ports.ErrComputerNotRunning) {
			t.Fatalf("Endpoint while stopped = %v, want ErrComputerNotRunning", err)
		}
		if _, err := prov.Endpoint(ctx, ports.Ref{Provider: docker.ProviderID, ProviderRef: "does-not-exist"}); !errors.Is(err, ports.ErrComputerNotFound) {
			t.Fatalf("Endpoint missing container = %v, want ErrComputerNotFound", err)
		}

		// Non-loopback host binding reported by daemon must be refused.
		daemon.overrideEndpointIP = "0.0.0.0"
		refBad, err := prov.Create(ctx, ports.Spec{ComputerID: "comp-ep-bad"})
		if err != nil {
			t.Fatalf("Create bad ep: %v", err)
		}
		if _, err := prov.Endpoint(ctx, *refBad); err == nil || !strings.Contains(err.Error(), "non-loopback") {
			t.Fatalf("Endpoint with 0.0.0.0 binding = %v, want non-loopback error", err)
		}
	})

	t.Run("config_and_input_validation_and_pull_errors", func(t *testing.T) {
		if _, err := docker.New(docker.Config{LoopbackHost: "0.0.0.0"}); !errors.Is(err, ports.ErrInvalidInput) {
			t.Fatalf("non-loopback LoopbackHost = %v, want ErrInvalidInput", err)
		}
		if _, err := docker.New(docker.Config{Host: "ssh://docker@example.com"}); !errors.Is(err, ports.ErrInvalidInput) {
			t.Fatalf("unsupported Host scheme = %v, want ErrInvalidInput", err)
		}
		if _, err := docker.New(docker.Config{Host: "unix://relative.sock"}); !errors.Is(err, ports.ErrInvalidInput) {
			t.Fatalf("relative unix Host = %v, want ErrInvalidInput", err)
		}

		daemon := newFakeDockerDaemon(t)
		daemon.pullErrMessage = "pull access denied for secret/repo"
		ts := daemon.serveHTTP(t)

		prov, err := docker.New(docker.Config{Host: ts.URL})
		if err != nil {
			t.Fatalf("docker.New: %v", err)
		}
		defer func() { _ = prov.Close() }()

		ctx := context.Background()
		if _, err := prov.Create(ctx, ports.Spec{Size: ports.ComputerSize("mega")}); !errors.Is(err, ports.ErrInvalidInput) {
			t.Fatalf("invalid Size = %v, want ErrInvalidInput", err)
		}
		if _, err := prov.Create(ctx, ports.Spec{Region: "us-east"}); !errors.Is(err, ports.ErrInvalidInput) {
			t.Fatalf("invalid Region = %v, want ErrInvalidInput", err)
		}
		if _, err := prov.Create(ctx, ports.Spec{ComputerID: "comp-pull-err", Image: "secret/repo:v1"}); err == nil || !strings.Contains(err.Error(), "pull access denied") {
			t.Fatalf("mid-stream pull error = %v, want pull access denied", err)
		}
		if err := prov.Start(ctx, ports.Ref{Provider: "fly", ProviderRef: "m1"}); !errors.Is(err, ports.ErrInvalidInput) {
			t.Fatalf("wrong provider Ref = %v, want ErrInvalidInput", err)
		}
		if err := prov.Stop(ctx, ports.Ref{Provider: docker.ProviderID}); !errors.Is(err, ports.ErrInvalidInput) {
			t.Fatalf("empty ProviderRef = %v, want ErrInvalidInput", err)
		}

		// DisablePull refuses missing images without calling /images/create.
		provNoPull, err := docker.New(docker.Config{Host: ts.URL, DisablePull: true})
		if err != nil {
			t.Fatalf("docker.New DisablePull: %v", err)
		}
		defer func() { _ = provNoPull.Close() }()
		if _, err := provNoPull.Create(ctx, ports.Spec{ComputerID: "comp-nopull", Image: "absent:latest"}); err == nil || !strings.Contains(err.Error(), "pull is disabled") {
			t.Fatalf("DisablePull Create = %v, want pull is disabled error", err)
		}
	})

	t.Run("concurrent_lifecycle_operations_race_free", func(t *testing.T) {
		const img = "hugo-computer:race"
		daemon := newFakeDockerDaemon(t, img)
		ts := daemon.serveHTTP(t)

		prov, err := docker.New(docker.Config{
			Host:         ts.URL,
			DefaultImage: img,
			StopTimeout:  time.Second,
		})
		if err != nil {
			t.Fatalf("docker.New: %v", err)
		}
		defer func() { _ = prov.Close() }()

		const workers = 6
		var wg sync.WaitGroup
		errs := make(chan error, workers)
		for i := range workers {
			wg.Add(1)
			go func(idx int) {
				defer wg.Done()
				ctx := context.Background()
				spec := ports.Spec{
					ComputerID: fmt.Sprintf("comp-race-%02d-with-extra-long-suffix-%s", idx, strings.Repeat("x", 40)),
					Size:       ports.ComputerSizeSmall,
					Labels:     map[string]string{"account_id": "acct-race"},
				}
				ref, err := prov.Create(ctx, spec)
				if err != nil {
					errs <- fmt.Errorf("worker %d create: %w", idx, err)
					return
				}
				if _, err := prov.Endpoint(ctx, *ref); err != nil {
					errs <- fmt.Errorf("worker %d endpoint: %w", idx, err)
					return
				}
				if _, err := prov.List(ctx, map[string]string{"account_id": "acct-race"}); err != nil {
					errs <- fmt.Errorf("worker %d list: %w", idx, err)
					return
				}
				if err := prov.Stop(ctx, *ref); err != nil {
					errs <- fmt.Errorf("worker %d stop: %w", idx, err)
					return
				}
				if err := prov.Start(ctx, *ref); err != nil {
					errs <- fmt.Errorf("worker %d start: %w", idx, err)
					return
				}
				if err := prov.Destroy(ctx, *ref); err != nil {
					errs <- fmt.Errorf("worker %d destroy: %w", idx, err)
					return
				}
				st, err := prov.State(ctx, *ref)
				if err != nil || st != ports.StateGone {
					errs <- fmt.Errorf("worker %d state after destroy: st=%q err=%v", idx, st, err)
					return
				}
			}(i)
		}
		wg.Wait()
		close(errs)
		for err := range errs {
			if err != nil {
				t.Fatal(err)
			}
		}
		if cCount, vCount := daemon.stats(); cCount != 0 || vCount != 0 {
			t.Fatalf("concurrent test leaked resources: containers=%d volumes=%d", cCount, vCount)
		}
	})
}
