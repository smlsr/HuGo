package providers

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"sort"
	"strings"
	"sync"
	"time"
)

// FlyHandler implements the non-production Fly Machines v1 REST API double
// mounted at /fake/providers/fly (/v1/apps/{app}/machines and /volumes).
type FlyHandler struct {
	rt  ContainerRuntime
	mux *http.ServeMux

	mu              sync.Mutex
	apps            map[string]*flyApp
	machines        map[string]map[string]*flyMachineRecord // app -> machineID -> record
	machinesByName  map[string]map[string]string            // app -> name -> machineID
	machinesByIdemp map[string]map[string]string            // app -> idempotencyKey -> machineID
	volumes         map[string]map[string]*flyVolumeRecord  // app -> volumeID -> record
	volumesByName   map[string]map[string]string            // app -> name -> volumeID
	volumesByIdemp  map[string]map[string]string            // app -> idempotencyKey -> volumeID
}

type flyApp struct {
	Name      string `json:"name"`
	OrgSlug   string `json:"org_slug,omitempty"`
	Status    string `json:"status"`
	CreatedAt string `json:"created_at"`
}

// FlyMachineConfig matches the Fly Machines v1 machine configuration object.
type FlyMachineConfig struct {
	Image    string            `json:"image,omitempty"`
	Guest    map[string]any    `json:"guest,omitempty"`
	Env      map[string]string `json:"env,omitempty"`
	Mounts   []FlyMachineMount `json:"mounts,omitempty"`
	Metadata map[string]string `json:"metadata,omitempty"`
	Services []map[string]any  `json:"services,omitempty"`
	Restart  map[string]any    `json:"restart,omitempty"`
	Cmd      []string          `json:"cmd,omitempty"`
}

// FlyMachineMount attaches a Fly volume to a mount path inside the machine.
type FlyMachineMount struct {
	Volume string `json:"volume"`
	Path   string `json:"path"`
}

// FlyCreateMachineRequest is the request payload for POST /v1/apps/{app}/machines.
type FlyCreateMachineRequest struct {
	Name       string           `json:"name,omitempty"`
	Region     string           `json:"region,omitempty"`
	SkipLaunch bool             `json:"skip_launch,omitempty"`
	Config     FlyMachineConfig `json:"config"`
}

// FlyMachine is the JSON representation of a Fly Machine returned by the double.
type FlyMachine struct {
	ID          string           `json:"id"`
	Name        string           `json:"name"`
	State       string           `json:"state"`
	Region      string           `json:"region"`
	InstanceID  string           `json:"instance_id"`
	PrivateIP   string           `json:"private_ip"`
	CreatedAt   string           `json:"created_at"`
	UpdatedAt   string           `json:"updated_at"`
	Config      FlyMachineConfig `json:"config"`
	ContainerID string           `json:"container_id,omitempty"`
	HostPort    int              `json:"host_port,omitempty"`
}

// FlyCreateVolumeRequest is the request payload for POST /v1/apps/{app}/volumes.
type FlyCreateVolumeRequest struct {
	Name   string `json:"name"`
	Region string `json:"region,omitempty"`
	SizeGB int    `json:"size_gb,omitempty"`
}

// FlyVolume is the JSON representation of a Fly Volume returned by the double.
type FlyVolume struct {
	ID           string `json:"id"`
	Name         string `json:"name"`
	App          string `json:"app"`
	Region       string `json:"region"`
	SizeGB       int    `json:"size_gb"`
	State        string `json:"state"`
	CreatedAt    string `json:"created_at"`
	DockerVolume string `json:"docker_volume,omitempty"`
}

type flyMachineRecord struct {
	app            string
	machine        FlyMachine
	containerID    string
	idempotencyKey string
	mountedVolumes []string
	adhocVolumes   []string
}

type flyVolumeRecord struct {
	volume         FlyVolume
	dockerVolume   string
	idempotencyKey string
}

// NewFlyHandler returns an http.Handler serving Fly Machines v1 API endpoints
// backed by rt.
func NewFlyHandler(rt ContainerRuntime) *FlyHandler {
	if rt == nil {
		rt = NewMemoryRuntime()
	}
	h := &FlyHandler{
		rt:              rt,
		mux:             http.NewServeMux(),
		apps:            make(map[string]*flyApp),
		machines:        make(map[string]map[string]*flyMachineRecord),
		machinesByName:  make(map[string]map[string]string),
		machinesByIdemp: make(map[string]map[string]string),
		volumes:         make(map[string]map[string]*flyVolumeRecord),
		volumesByName:   make(map[string]map[string]string),
		volumesByIdemp:  make(map[string]map[string]string),
	}

	h.mux.HandleFunc("POST /v1/apps", h.handleCreateApp)
	h.mux.HandleFunc("GET /v1/apps/{app}", h.handleGetApp)

	h.mux.HandleFunc("POST /v1/apps/{app}/volumes", h.handleCreateVolume)
	h.mux.HandleFunc("GET /v1/apps/{app}/volumes", h.handleListVolumes)
	h.mux.HandleFunc("GET /v1/apps/{app}/volumes/{volume_id}", h.handleGetVolume)
	h.mux.HandleFunc("DELETE /v1/apps/{app}/volumes/{volume_id}", h.handleDeleteVolume)

	h.mux.HandleFunc("POST /v1/apps/{app}/machines", h.handleCreateMachine)
	h.mux.HandleFunc("GET /v1/apps/{app}/machines", h.handleListMachines)
	h.mux.HandleFunc("GET /v1/apps/{app}/machines/{id}", h.handleGetMachine)
	h.mux.HandleFunc("GET /v1/apps/{app}/machines/{id}/wait", h.handleWaitMachine)
	h.mux.HandleFunc("POST /v1/apps/{app}/machines/{id}/start", h.handleStartMachine)
	h.mux.HandleFunc("POST /v1/apps/{app}/machines/{id}/stop", h.handleStopMachine)
	h.mux.HandleFunc("POST /v1/apps/{app}/machines/{id}/suspend", h.handleSuspendMachine)
	h.mux.HandleFunc("DELETE /v1/apps/{app}/machines/{id}", h.handleDeleteMachine)

	return h
}

func (h *FlyHandler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	h.mux.ServeHTTP(w, r)
}

func (h *FlyHandler) handleCreateApp(w http.ResponseWriter, r *http.Request) {
	var req struct {
		AppName string `json:"app_name"`
		OrgSlug string `json:"org_slug"`
	}
	if err := decodeOptionalJSON(r, &req); err != nil {
		writeFlyError(w, http.StatusBadRequest, "invalid request body: "+err.Error())
		return
	}
	name := strings.TrimSpace(req.AppName)
	if name == "" {
		writeFlyError(w, http.StatusBadRequest, "app_name is required")
		return
	}

	h.mu.Lock()
	app, ok := h.apps[name]
	if !ok {
		app = &flyApp{
			Name:      name,
			OrgSlug:   strings.TrimSpace(req.OrgSlug),
			Status:    "deployed",
			CreatedAt: time.Now().UTC().Format(time.RFC3339),
		}
		h.apps[name] = app
	}
	out := *app
	h.mu.Unlock()

	writeJSON(w, http.StatusCreated, out)
}

func (h *FlyHandler) handleGetApp(w http.ResponseWriter, r *http.Request) {
	appName := strings.TrimSpace(r.PathValue("app"))
	if appName == "" {
		writeFlyError(w, http.StatusBadRequest, "app is required")
		return
	}

	h.mu.Lock()
	app, ok := h.apps[appName]
	if !ok {
		// Auto-surface implicit apps that already hold machines or volumes.
		if len(h.machines[appName]) > 0 || len(h.volumes[appName]) > 0 {
			app = &flyApp{
				Name:      appName,
				Status:    "deployed",
				CreatedAt: time.Now().UTC().Format(time.RFC3339),
			}
			h.apps[appName] = app
			ok = true
		}
	}
	var out flyApp
	if ok {
		out = *app
	}
	h.mu.Unlock()

	if !ok {
		writeFlyError(w, http.StatusNotFound, "app not found")
		return
	}
	writeJSON(w, http.StatusOK, out)
}

func (h *FlyHandler) handleCreateVolume(w http.ResponseWriter, r *http.Request) {
	appName := strings.TrimSpace(r.PathValue("app"))
	if appName == "" {
		writeFlyError(w, http.StatusBadRequest, "app is required")
		return
	}

	var req FlyCreateVolumeRequest
	if err := decodeOptionalJSON(r, &req); err != nil {
		writeFlyError(w, http.StatusBadRequest, "invalid request body: "+err.Error())
		return
	}
	volName := strings.TrimSpace(req.Name)
	if volName == "" {
		volName = "vol-" + randomHex(4)
	}
	region := strings.TrimSpace(req.Region)
	if region == "" {
		region = "iad"
	}
	sizeGB := req.SizeGB
	if sizeGB <= 0 {
		sizeGB = 20
	}
	idempKey := strings.TrimSpace(r.Header.Get("Idempotency-Key"))

	h.mu.Lock()
	if idempKey != "" {
		if existingID, ok := h.volumesByIdemp[appName][idempKey]; ok {
			if rec, exists := h.volumes[appName][existingID]; exists {
				out := rec.volume
				h.mu.Unlock()
				writeJSON(w, http.StatusOK, out)
				return
			}
		}
	}
	if existingID, ok := h.volumesByName[appName][volName]; ok {
		if rec, exists := h.volumes[appName][existingID]; exists {
			out := rec.volume
			h.mu.Unlock()
			writeJSON(w, http.StatusOK, out)
			return
		}
	}
	h.mu.Unlock()

	volID := "vol_" + randomHex(8)
	dockerVolName := dockerResourceName("hugo-fake-fly-vol", appName, volID)
	labels := map[string]string{
		LabelFake:            "fly",
		LabelProvider:        "fly",
		"hugo.fake.app":      appName,
		"hugo.fake.volume":   volID,
		"hugo.fake.vol_name": volName,
	}

	createdVol, err := h.rt.CreateVolume(r.Context(), dockerVolName, labels)
	if err != nil {
		writeRuntimeError(w, "fly", err)
		return
	}

	vol := FlyVolume{
		ID:           volID,
		Name:         volName,
		App:          appName,
		Region:       region,
		SizeGB:       sizeGB,
		State:        "created",
		CreatedAt:    time.Now().UTC().Format(time.RFC3339),
		DockerVolume: createdVol,
	}
	rec := &flyVolumeRecord{
		volume:         vol,
		dockerVolume:   createdVol,
		idempotencyKey: idempKey,
	}

	h.mu.Lock()
	if idempKey != "" {
		if existingID, ok := h.volumesByIdemp[appName][idempKey]; ok {
			if existing, exists := h.volumes[appName][existingID]; exists {
				out := existing.volume
				h.mu.Unlock()
				_ = h.rt.RemoveVolume(context.Background(), createdVol)
				writeJSON(w, http.StatusOK, out)
				return
			}
		}
	}
	if existingID, ok := h.volumesByName[appName][volName]; ok {
		if existing, exists := h.volumes[appName][existingID]; exists {
			out := existing.volume
			h.mu.Unlock()
			_ = h.rt.RemoveVolume(context.Background(), createdVol)
			writeJSON(w, http.StatusOK, out)
			return
		}
	}
	h.ensureAppMapsLocked(appName)
	h.volumes[appName][volID] = rec
	h.volumesByName[appName][volName] = volID
	if idempKey != "" {
		h.volumesByIdemp[appName][idempKey] = volID
	}
	h.mu.Unlock()

	writeJSON(w, http.StatusOK, vol)
}

func (h *FlyHandler) handleListVolumes(w http.ResponseWriter, r *http.Request) {
	appName := strings.TrimSpace(r.PathValue("app"))
	h.mu.Lock()
	out := make([]FlyVolume, 0, len(h.volumes[appName]))
	for _, rec := range h.volumes[appName] {
		out = append(out, rec.volume)
	}
	h.mu.Unlock()

	sort.Slice(out, func(i, j int) bool { return out[i].ID < out[j].ID })
	writeJSON(w, http.StatusOK, out)
}

func (h *FlyHandler) handleGetVolume(w http.ResponseWriter, r *http.Request) {
	appName := strings.TrimSpace(r.PathValue("app"))
	volID := strings.TrimSpace(r.PathValue("volume_id"))

	h.mu.Lock()
	rec, ok := h.volumes[appName][volID]
	var out FlyVolume
	if ok {
		out = rec.volume
	}
	h.mu.Unlock()

	if !ok {
		writeFlyError(w, http.StatusNotFound, "volume not found")
		return
	}
	writeJSON(w, http.StatusOK, out)
}

func (h *FlyHandler) handleDeleteVolume(w http.ResponseWriter, r *http.Request) {
	appName := strings.TrimSpace(r.PathValue("app"))
	volID := strings.TrimSpace(r.PathValue("volume_id"))

	h.mu.Lock()
	rec, ok := h.volumes[appName][volID]
	if !ok {
		h.mu.Unlock()
		writeFlyError(w, http.StatusNotFound, "volume not found")
		return
	}
	for _, mrec := range h.machines[appName] {
		for _, mv := range mrec.mountedVolumes {
			if mv == rec.dockerVolume {
				h.mu.Unlock()
				writeFlyError(w, http.StatusConflict, "volume is still attached to an active machine")
				return
			}
		}
	}
	dockerVol := rec.dockerVolume
	h.mu.Unlock()

	if err := h.rt.RemoveVolume(r.Context(), dockerVol); err != nil && !errors.Is(err, ErrNotFound) {
		writeRuntimeError(w, "fly", err)
		return
	}

	h.mu.Lock()
	if cur, exists := h.volumes[appName][volID]; exists && cur == rec {
		delete(h.volumes[appName], volID)
		if h.volumesByName[appName][rec.volume.Name] == volID {
			delete(h.volumesByName[appName], rec.volume.Name)
		}
		if rec.idempotencyKey != "" && h.volumesByIdemp[appName][rec.idempotencyKey] == volID {
			delete(h.volumesByIdemp[appName], rec.idempotencyKey)
		}
	}
	h.mu.Unlock()

	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "id": volID, "state": "destroyed"})
}

func (h *FlyHandler) handleCreateMachine(w http.ResponseWriter, r *http.Request) {
	appName := strings.TrimSpace(r.PathValue("app"))
	if appName == "" {
		writeFlyError(w, http.StatusBadRequest, "app is required")
		return
	}

	var req FlyCreateMachineRequest
	if err := decodeOptionalJSON(r, &req); err != nil {
		writeFlyError(w, http.StatusBadRequest, "invalid request body: "+err.Error())
		return
	}

	idempKey := strings.TrimSpace(r.Header.Get("Idempotency-Key"))
	machineName := strings.TrimSpace(req.Name)
	region := strings.TrimSpace(req.Region)
	if region == "" {
		region = "iad"
	}

	// Idempotent lookup by Idempotency-Key or non-empty machine name.
	h.mu.Lock()
	existing := h.lookupExistingMachineLocked(appName, idempKey, machineName)
	h.mu.Unlock()
	if existing != nil {
		if out, exists := h.inspectAndSyncMachine(r.Context(), existing); exists {
			writeJSON(w, http.StatusOK, out)
			return
		}
		h.evictMachineRecord(appName, existing)
	}

	machineID := "flym_" + randomHex(8)
	if machineName == "" {
		machineName = "hugo-" + machineID
	}

	env := make(map[string]string, len(req.Config.Env)+4)
	for k, v := range req.Config.Env {
		env[k] = v
	}
	if strings.TrimSpace(env[EnvBoxToken]) == "" {
		env[EnvBoxToken] = "hugo-fake-box-" + randomHex(16)
	}
	env["HUGO_FAKE_PROVIDER"] = "fly"
	env["HUGO_FAKE_APP"] = appName
	env["HUGO_FAKE_MACHINE_ID"] = machineID

	labels := make(map[string]string, len(req.Config.Metadata)+5)
	for k, v := range req.Config.Metadata {
		if strings.HasPrefix(k, "hugo.fake") {
			continue
		}
		labels[k] = v
	}
	labels[LabelFake] = "fly"
	labels[LabelProvider] = "fly"
	labels["hugo.fake.app"] = appName
	labels["hugo.fake.machine_id"] = machineID
	labels["hugo.fake.machine_name"] = machineName

	mounts, adhocVols, err := h.resolveMounts(r.Context(), appName, machineID, req.Config.Mounts)
	if err != nil {
		writeRuntimeError(w, "fly", err)
		return
	}

	info, err := h.rt.CreateAndStart(r.Context(), ContainerSpec{
		Name:   dockerResourceName("hugo-fake-fly", appName, machineID),
		Image:  req.Config.Image,
		Env:    env,
		Labels: labels,
		Mounts: mounts,
		Cmd:    req.Config.Cmd,
	})
	if err != nil {
		for _, v := range adhocVols {
			_ = h.rt.RemoveVolume(context.Background(), v)
		}
		writeRuntimeError(w, "fly", err)
		return
	}

	state := "started"
	if req.SkipLaunch {
		if err := h.rt.Stop(r.Context(), info.ID); err != nil {
			_ = h.rt.Remove(context.Background(), info.ID)
			for _, v := range adhocVols {
				_ = h.rt.RemoveVolume(context.Background(), v)
			}
			writeRuntimeError(w, "fly", err)
			return
		}
		state = "stopped"
	}

	now := time.Now().UTC().Format(time.RFC3339)
	respCfg := req.Config
	respCfg.Image = info.Image
	respCfg.Env = redactSecretEnvForResponse(env)

	machine := FlyMachine{
		ID:          machineID,
		Name:        machineName,
		State:       state,
		Region:      region,
		InstanceID:  "01" + randomHex(12),
		PrivateIP:   "127.0.0.1",
		CreatedAt:   now,
		UpdatedAt:   now,
		Config:      respCfg,
		ContainerID: info.ID,
		HostPort:    info.HostPort,
	}
	mountedVols := make([]string, 0, len(mounts))
	for _, m := range mounts {
		if m.Volume != "" {
			mountedVols = append(mountedVols, m.Volume)
		}
	}
	rec := &flyMachineRecord{
		app:            appName,
		machine:        machine,
		containerID:    info.ID,
		idempotencyKey: idempKey,
		mountedVolumes: mountedVols,
		adhocVolumes:   adhocVols,
	}

	h.mu.Lock()
	// Re-check under lock in case a concurrent identical request won the race.
	if existing := h.lookupExistingMachineLocked(appName, idempKey, strings.TrimSpace(req.Name)); existing != nil {
		out := existing.machine
		h.mu.Unlock()
		_ = h.rt.Remove(context.Background(), info.ID)
		for _, v := range adhocVols {
			_ = h.rt.RemoveVolume(context.Background(), v)
		}
		writeJSON(w, http.StatusOK, out)
		return
	}
	h.ensureAppMapsLocked(appName)
	h.machines[appName][machineID] = rec
	h.machinesByName[appName][machineName] = machineID
	if idempKey != "" {
		h.machinesByIdemp[appName][idempKey] = machineID
	}
	h.mu.Unlock()

	writeJSON(w, http.StatusOK, machine)
}

func (h *FlyHandler) handleListMachines(w http.ResponseWriter, r *http.Request) {
	appName := strings.TrimSpace(r.PathValue("app"))
	nameFilter := strings.TrimSpace(r.URL.Query().Get("name"))

	h.mu.Lock()
	recs := make([]*flyMachineRecord, 0, len(h.machines[appName]))
	for _, rec := range h.machines[appName] {
		recs = append(recs, rec)
	}
	h.mu.Unlock()

	out := make([]FlyMachine, 0, len(recs))
	for _, rec := range recs {
		if nameFilter != "" && rec.machine.Name != nameFilter {
			continue
		}
		if !matchesMetadataQuery(rec.machine.Config.Metadata, r.URL.Query()) {
			continue
		}
		m, exists := h.inspectAndSyncMachine(r.Context(), rec)
		if !exists {
			continue
		}
		out = append(out, m)
	}

	sort.Slice(out, func(i, j int) bool { return out[i].ID < out[j].ID })
	writeJSON(w, http.StatusOK, out)
}

func (h *FlyHandler) handleGetMachine(w http.ResponseWriter, r *http.Request) {
	appName := strings.TrimSpace(r.PathValue("app"))
	id := strings.TrimSpace(r.PathValue("id"))

	rec, ok := h.getMachineRecord(appName, id)
	if !ok {
		writeFlyError(w, http.StatusNotFound, "machine not found")
		return
	}
	m, exists := h.inspectAndSyncMachine(r.Context(), rec)
	if !exists {
		writeFlyError(w, http.StatusNotFound, "machine not found")
		return
	}
	writeJSON(w, http.StatusOK, m)
}

func (h *FlyHandler) handleWaitMachine(w http.ResponseWriter, r *http.Request) {
	appName := strings.TrimSpace(r.PathValue("app"))
	id := strings.TrimSpace(r.PathValue("id"))

	rec, ok := h.getMachineRecord(appName, id)
	if !ok {
		writeFlyError(w, http.StatusNotFound, "machine not found")
		return
	}
	m, exists := h.inspectAndSyncMachine(r.Context(), rec)
	if !exists {
		writeFlyError(w, http.StatusNotFound, "machine not found")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "id": m.ID, "state": m.State})
}

func (h *FlyHandler) handleStartMachine(w http.ResponseWriter, r *http.Request) {
	appName := strings.TrimSpace(r.PathValue("app"))
	id := strings.TrimSpace(r.PathValue("id"))

	rec, ok := h.getMachineRecord(appName, id)
	if !ok {
		writeFlyError(w, http.StatusNotFound, "machine not found")
		return
	}
	if err := h.rt.Start(r.Context(), rec.containerID); err != nil {
		writeRuntimeError(w, "fly", err)
		return
	}
	h.updateMachineState(appName, id, "started")
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "id": id, "state": "started"})
}

func (h *FlyHandler) handleStopMachine(w http.ResponseWriter, r *http.Request) {
	appName := strings.TrimSpace(r.PathValue("app"))
	id := strings.TrimSpace(r.PathValue("id"))

	rec, ok := h.getMachineRecord(appName, id)
	if !ok {
		writeFlyError(w, http.StatusNotFound, "machine not found")
		return
	}
	if err := h.rt.Stop(r.Context(), rec.containerID); err != nil {
		writeRuntimeError(w, "fly", err)
		return
	}
	h.updateMachineState(appName, id, "stopped")
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "id": id, "state": "stopped"})
}

func (h *FlyHandler) handleSuspendMachine(w http.ResponseWriter, r *http.Request) {
	appName := strings.TrimSpace(r.PathValue("app"))
	id := strings.TrimSpace(r.PathValue("id"))

	rec, ok := h.getMachineRecord(appName, id)
	if !ok {
		writeFlyError(w, http.StatusNotFound, "machine not found")
		return
	}
	if err := h.rt.Pause(r.Context(), rec.containerID); err != nil {
		writeRuntimeError(w, "fly", err)
		return
	}
	h.updateMachineState(appName, id, "suspended")
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "id": id, "state": "suspended"})
}

func (h *FlyHandler) handleDeleteMachine(w http.ResponseWriter, r *http.Request) {
	appName := strings.TrimSpace(r.PathValue("app"))
	id := strings.TrimSpace(r.PathValue("id"))

	rec, ok := h.getMachineRecord(appName, id)
	if !ok {
		writeFlyError(w, http.StatusNotFound, "machine not found")
		return
	}

	if err := h.rt.Remove(r.Context(), rec.containerID); err != nil && !errors.Is(err, ErrNotFound) {
		writeRuntimeError(w, "fly", err)
		return
	}
	for _, v := range rec.adhocVolumes {
		if err := h.rt.RemoveVolume(r.Context(), v); err != nil && !errors.Is(err, ErrNotFound) {
			writeRuntimeError(w, "fly", err)
			return
		}
	}

	h.mu.Lock()
	if cur, exists := h.machines[appName][id]; exists && cur == rec {
		delete(h.machines[appName], id)
		if h.machinesByName[appName][rec.machine.Name] == id {
			delete(h.machinesByName[appName], rec.machine.Name)
		}
		if rec.idempotencyKey != "" && h.machinesByIdemp[appName][rec.idempotencyKey] == id {
			delete(h.machinesByIdemp[appName], rec.idempotencyKey)
		}
	}
	h.mu.Unlock()

	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "id": id, "state": "destroyed"})
}

func (h *FlyHandler) ensureAppMapsLocked(appName string) {
	if _, ok := h.apps[appName]; !ok {
		h.apps[appName] = &flyApp{
			Name:      appName,
			Status:    "deployed",
			CreatedAt: time.Now().UTC().Format(time.RFC3339),
		}
	}
	if h.machines[appName] == nil {
		h.machines[appName] = make(map[string]*flyMachineRecord)
	}
	if h.machinesByName[appName] == nil {
		h.machinesByName[appName] = make(map[string]string)
	}
	if h.machinesByIdemp[appName] == nil {
		h.machinesByIdemp[appName] = make(map[string]string)
	}
	if h.volumes[appName] == nil {
		h.volumes[appName] = make(map[string]*flyVolumeRecord)
	}
	if h.volumesByName[appName] == nil {
		h.volumesByName[appName] = make(map[string]string)
	}
	if h.volumesByIdemp[appName] == nil {
		h.volumesByIdemp[appName] = make(map[string]string)
	}
}

func (h *FlyHandler) lookupExistingMachineLocked(appName, idempKey, name string) *flyMachineRecord {
	if idempKey != "" {
		if id, ok := h.machinesByIdemp[appName][idempKey]; ok {
			if rec, exists := h.machines[appName][id]; exists {
				return rec
			}
		}
	}
	if name != "" {
		if id, ok := h.machinesByName[appName][name]; ok {
			if rec, exists := h.machines[appName][id]; exists {
				return rec
			}
		}
	}
	return nil
}

func (h *FlyHandler) getMachineRecord(appName, id string) (*flyMachineRecord, bool) {
	h.mu.Lock()
	defer h.mu.Unlock()
	rec, ok := h.machines[appName][id]
	return rec, ok
}

func (h *FlyHandler) updateMachineState(appName, id, state string) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if rec, ok := h.machines[appName][id]; ok {
		rec.machine.State = state
		rec.machine.UpdatedAt = time.Now().UTC().Format(time.RFC3339)
	}
}

func (h *FlyHandler) evictMachineRecord(appName string, rec *flyMachineRecord) {
	h.mu.Lock()
	defer h.mu.Unlock()
	id := rec.machine.ID
	if h.machines[appName][id] == rec {
		delete(h.machines[appName], id)
	}
	if h.machinesByName[appName][rec.machine.Name] == id {
		delete(h.machinesByName[appName], rec.machine.Name)
	}
	if rec.idempotencyKey != "" && h.machinesByIdemp[appName][rec.idempotencyKey] == id {
		delete(h.machinesByIdemp[appName], rec.idempotencyKey)
	}
}

func (h *FlyHandler) inspectAndSyncMachine(ctx context.Context, rec *flyMachineRecord) (FlyMachine, bool) {
	info, err := h.rt.Inspect(ctx, rec.containerID)
	if err != nil {
		if errors.Is(err, ErrNotFound) {
			return FlyMachine{}, false
		}
		h.mu.Lock()
		out := rec.machine
		h.mu.Unlock()
		return out, true
	}
	flyState := dockerToFlyState(info.State)
	h.mu.Lock()
	rec.machine.State = flyState
	if info.HostPort > 0 {
		rec.machine.HostPort = info.HostPort
	}
	out := rec.machine
	h.mu.Unlock()
	return out, true
}

func (h *FlyHandler) resolveMounts(ctx context.Context, appName, machineID string, reqMounts []FlyMachineMount) ([]ContainerMount, []string, error) {
	if len(reqMounts) == 0 {
		return nil, nil, nil
	}
	mounts := make([]ContainerMount, 0, len(reqMounts))
	var adhoc []string
	for idx, m := range reqMounts {
		target := strings.TrimSpace(m.Path)
		if target == "" {
			target = "/home/hugo"
		}
		volRef := strings.TrimSpace(m.Volume)
		var dockerVol string

		h.mu.Lock()
		if rec, ok := h.volumes[appName][volRef]; ok {
			dockerVol = rec.dockerVolume
		} else if id, ok := h.volumesByName[appName][volRef]; ok {
			if rec, exists := h.volumes[appName][id]; exists {
				dockerVol = rec.dockerVolume
			}
		}
		h.mu.Unlock()

		if dockerVol == "" {
			name := dockerResourceName("hugo-fake-fly-adhoc", appName, fmt.Sprintf("%s-%d", machineID, idx))
			created, err := h.rt.CreateVolume(ctx, name, map[string]string{
				LabelFake:              "fly",
				LabelProvider:          "fly",
				"hugo.fake.app":        appName,
				"hugo.fake.machine_id": machineID,
			})
			if err != nil {
				for _, v := range adhoc {
					_ = h.rt.RemoveVolume(context.Background(), v)
				}
				return nil, nil, err
			}
			dockerVol = created
			adhoc = append(adhoc, created)
		}
		mounts = append(mounts, ContainerMount{Volume: dockerVol, Target: target})
	}
	return mounts, adhoc, nil
}

func dockerToFlyState(state string) string {
	switch state {
	case "running":
		return "started"
	case "paused":
		return "suspended"
	default:
		return "stopped"
	}
}

// redactSecretEnvForResponse masks secret env values (such as HUGO_BOX_TOKEN,
// HUGO_COMPANION_LINK, and keys containing TOKEN/SECRET/PASSWORD/PASS/KEY/
// CREDENTIAL/PRIVATE/AUTH) in echoed HTTP API responses while keeping the
// actual values injected into the local container environment.
func redactSecretEnvForResponse(env map[string]string) map[string]string {
	if len(env) == 0 {
		return nil
	}
	out := make(map[string]string, len(env))
	for k, v := range env {
		if isSecretEnvKey(k) {
			out[k] = "[REDACTED]"
			continue
		}
		out[k] = v
	}
	return out
}

func isSecretEnvKey(k string) bool {
	upper := strings.ToUpper(strings.TrimSpace(k))
	if upper == EnvBoxToken || upper == "HUGO_COMPANION_LINK" {
		return true
	}
	for _, needle := range []string{
		"TOKEN",
		"SECRET",
		"PASSWORD",
		"PASS",
		"KEY",
		"CREDENTIAL",
		"PRIVATE",
		"AUTH",
	} {
		if strings.Contains(upper, needle) {
			return true
		}
	}
	return false
}

func writeFlyError(w http.ResponseWriter, status int, msg string) {
	writeJSON(w, status, map[string]string{"error": msg})
}

func writeRuntimeError(w http.ResponseWriter, provider string, err error) {
	status := http.StatusInternalServerError
	switch {
	case errors.Is(err, ErrNotFound):
		status = http.StatusNotFound
	case errors.Is(err, ErrInvalidState):
		status = http.StatusConflict
	case errors.Is(err, ErrRuntimeUnavail):
		status = http.StatusServiceUnavailable
	}
	if provider == "e2b" {
		writeE2BError(w, status, err.Error())
		return
	}
	writeFlyError(w, status, err.Error())
}
