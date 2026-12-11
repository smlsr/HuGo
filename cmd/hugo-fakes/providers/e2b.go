package providers

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
)

const (
	defaultE2BTemplateID = "hugo-computer"
	defaultE2BTimeoutSec = 3600
	e2bRetryAfterSec     = 1
)

// E2BHandler implements the non-production E2B Sandboxes REST API double
// mounted at /fake/providers/e2b (/sandboxes and /sandboxes/{id}/...).
type E2BHandler struct {
	rt  ContainerRuntime
	mux *http.ServeMux

	mu             sync.Mutex
	sandboxes      map[string]*e2bSandboxRecord
	byIdempKey     map[string]string
	rateLimitCount map[int]int64
}

// E2BCreateSandboxRequest is the request body for POST /sandboxes.
type E2BCreateSandboxRequest struct {
	TemplateID    string            `json:"templateID"`
	TemplateIDAlt string            `json:"template_id,omitempty"`
	Timeout       int               `json:"timeout,omitempty"`
	Metadata      map[string]string `json:"metadata,omitempty"`
	EnvVars       map[string]string `json:"envVars,omitempty"`
	EnvVarsAlt    map[string]string `json:"env_vars,omitempty"`
	Image         string            `json:"image,omitempty"`
	Cmd           []string          `json:"cmd,omitempty"`
}

// E2BSandbox is the JSON representation of a sandbox returned by the E2B double.
// This defines the canonical tested API shape referenced by GAP-REPORT G-013.
type E2BSandbox struct {
	SandboxID      string            `json:"sandboxID"`
	TemplateID     string            `json:"templateID"`
	ClientID       string            `json:"clientID"`
	Alias          string            `json:"alias,omitempty"`
	State          string            `json:"state"` // "running" | "paused"
	Metadata       map[string]string `json:"metadata,omitempty"`
	StartedAt      string            `json:"startedAt"`
	EndAt          string            `json:"endAt"`
	Domain         string            `json:"domain"`
	PortHostFormat string            `json:"portHostFormat"`
	ContainerID    string            `json:"containerID,omitempty"`
	HostPort       int               `json:"hostPort,omitempty"`
}

// E2BErrorBody is the provider error envelope returned on 4xx/5xx responses.
type E2BErrorBody struct {
	Code       int    `json:"code"`
	Message    string `json:"message"`
	Error      string `json:"error,omitempty"`
	RetryAfter int    `json:"retryAfter,omitempty"`
}

type e2bSandboxRecord struct {
	sandbox        E2BSandbox
	containerID    string
	volumeName     string
	idempotencyKey string
}

// NewE2BHandler returns an http.Handler serving E2B Sandboxes REST endpoints
// backed by rt.
func NewE2BHandler(rt ContainerRuntime) *E2BHandler {
	if rt == nil {
		rt = NewMemoryRuntime()
	}
	h := &E2BHandler{
		rt:             rt,
		mux:            http.NewServeMux(),
		sandboxes:      make(map[string]*e2bSandboxRecord),
		byIdempKey:     make(map[string]string),
		rateLimitCount: make(map[int]int64),
	}

	h.mux.HandleFunc("POST /sandboxes", h.handleCreateSandbox)
	h.mux.HandleFunc("GET /sandboxes", h.handleListSandboxes)
	h.mux.HandleFunc("GET /sandboxes/{id}", h.handleGetSandbox)
	h.mux.HandleFunc("POST /sandboxes/{id}/pause", h.handlePauseSandbox)
	h.mux.HandleFunc("POST /sandboxes/{id}/resume", h.handleResumeSandbox)
	h.mux.HandleFunc("POST /sandboxes/{id}/connect", h.handleResumeSandbox)
	h.mux.HandleFunc("POST /sandboxes/{id}/timeout", h.handleRefreshTimeout)
	h.mux.HandleFunc("DELETE /sandboxes/{id}", h.handleKillSandbox)

	return h
}

func (h *E2BHandler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if rawRL := strings.TrimSpace(r.URL.Query().Get("ratelimit")); rawRL != "" {
		n, err := strconv.Atoi(rawRL)
		if err != nil || n <= 0 {
			writeE2BError(w, http.StatusBadRequest, "invalid ratelimit parameter: must be a positive integer")
			return
		}
		h.mu.Lock()
		h.rateLimitCount[n]++
		count := h.rateLimitCount[n]
		h.mu.Unlock()

		if count%int64(n) == 0 {
			w.Header().Set("Retry-After", strconv.Itoa(e2bRetryAfterSec))
			writeJSON(w, http.StatusTooManyRequests, E2BErrorBody{
				Code:       http.StatusTooManyRequests,
				Message:    "rate limit exceeded: too many requests to E2B API",
				Error:      "rate_limit_exceeded",
				RetryAfter: e2bRetryAfterSec,
			})
			return
		}
	}
	h.mux.ServeHTTP(w, r)
}

func (h *E2BHandler) handleCreateSandbox(w http.ResponseWriter, r *http.Request) {
	var req E2BCreateSandboxRequest
	if err := decodeOptionalJSON(r, &req); err != nil {
		writeE2BError(w, http.StatusBadRequest, "invalid request body: "+err.Error())
		return
	}

	idempKey := strings.TrimSpace(r.Header.Get("Idempotency-Key"))
	if idempKey != "" {
		h.mu.Lock()
		if existingID, ok := h.byIdempKey[idempKey]; ok {
			if rec, exists := h.sandboxes[existingID]; exists {
				out := rec.sandbox
				h.mu.Unlock()
				writeJSON(w, http.StatusCreated, out)
				return
			}
		}
		h.mu.Unlock()
	}

	templateID := strings.TrimSpace(req.TemplateID)
	if templateID == "" {
		templateID = strings.TrimSpace(req.TemplateIDAlt)
	}
	if templateID == "" {
		templateID = defaultE2BTemplateID
	}

	timeoutSec := req.Timeout
	if timeoutSec <= 0 {
		timeoutSec = defaultE2BTimeoutSec
	}

	sandboxID := "sbx_" + randomHex(8)

	env := make(map[string]string, len(req.EnvVars)+len(req.EnvVarsAlt)+3)
	for k, v := range req.EnvVarsAlt {
		env[k] = v
	}
	for k, v := range req.EnvVars {
		env[k] = v
	}
	if strings.TrimSpace(env[EnvBoxToken]) == "" {
		env[EnvBoxToken] = "hugo-fake-box-" + randomHex(16)
	}
	env["HUGO_FAKE_PROVIDER"] = "e2b"
	env["HUGO_FAKE_SANDBOX_ID"] = sandboxID

	labels := make(map[string]string, len(req.Metadata)+4)
	for k, v := range req.Metadata {
		if strings.HasPrefix(k, "hugo.fake") {
			continue
		}
		labels[k] = v
	}
	labels[LabelFake] = "e2b"
	labels[LabelProvider] = "e2b"
	labels["hugo.fake.sandbox_id"] = sandboxID
	labels["hugo.fake.template_id"] = templateID

	volName := sanitizeDockerName("hugo-fake-e2b-vol-" + sandboxID)
	createdVol, err := h.rt.CreateVolume(r.Context(), volName, map[string]string{
		LabelFake:              "e2b",
		LabelProvider:          "e2b",
		"hugo.fake.sandbox_id": sandboxID,
	})
	if err != nil {
		writeRuntimeError(w, "e2b", err)
		return
	}

	info, err := h.rt.CreateAndStart(r.Context(), ContainerSpec{
		Name:   "hugo-fake-e2b-" + sandboxID,
		Image:  req.Image,
		Env:    env,
		Labels: labels,
		Mounts: []ContainerMount{{Volume: createdVol, Target: "/home/hugo"}},
		Cmd:    req.Cmd,
	})
	if err != nil {
		_ = h.rt.RemoveVolume(context.Background(), createdVol)
		writeRuntimeError(w, "e2b", err)
		return
	}

	now := time.Now().UTC()
	domain := "e2b.localtest.me"
	if info.HostPort > 0 {
		domain = fmt.Sprintf("127.0.0.1:%d", info.HostPort)
	}

	sbx := E2BSandbox{
		SandboxID:      sandboxID,
		TemplateID:     templateID,
		ClientID:       "hugo-fakes",
		Alias:          templateID,
		State:          "running",
		Metadata:       cloneStringMap(req.Metadata),
		StartedAt:      now.Format(time.RFC3339),
		EndAt:          now.Add(time.Duration(timeoutSec) * time.Second).Format(time.RFC3339),
		Domain:         domain,
		PortHostFormat: "{port}-{sandboxID}.e2b.localtest.me",
		ContainerID:    info.ID,
		HostPort:       info.HostPort,
	}
	rec := &e2bSandboxRecord{
		sandbox:        sbx,
		containerID:    info.ID,
		volumeName:     createdVol,
		idempotencyKey: idempKey,
	}

	h.mu.Lock()
	if idempKey != "" {
		if existingID, ok := h.byIdempKey[idempKey]; ok {
			if existing, exists := h.sandboxes[existingID]; exists {
				out := existing.sandbox
				h.mu.Unlock()
				_ = h.rt.Remove(context.Background(), info.ID)
				_ = h.rt.RemoveVolume(context.Background(), createdVol)
				writeJSON(w, http.StatusCreated, out)
				return
			}
		}
		h.byIdempKey[idempKey] = sandboxID
	}
	h.sandboxes[sandboxID] = rec
	h.mu.Unlock()

	writeJSON(w, http.StatusCreated, sbx)
}

func (h *E2BHandler) handleListSandboxes(w http.ResponseWriter, r *http.Request) {
	h.mu.Lock()
	recs := make([]*e2bSandboxRecord, 0, len(h.sandboxes))
	for _, rec := range h.sandboxes {
		recs = append(recs, rec)
	}
	h.mu.Unlock()

	out := make([]E2BSandbox, 0, len(recs))
	for _, rec := range recs {
		if !matchesMetadataQuery(rec.sandbox.Metadata, r.URL.Query()) {
			continue
		}
		sbx, exists := h.inspectAndSyncSandbox(r.Context(), rec)
		if !exists {
			continue
		}
		out = append(out, sbx)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].SandboxID < out[j].SandboxID })
	writeJSON(w, http.StatusOK, out)
}

func (h *E2BHandler) handleGetSandbox(w http.ResponseWriter, r *http.Request) {
	id := strings.TrimSpace(r.PathValue("id"))
	rec, ok := h.getSandboxRecord(id)
	if !ok {
		writeE2BError(w, http.StatusNotFound, "sandbox not found")
		return
	}
	sbx, exists := h.inspectAndSyncSandbox(r.Context(), rec)
	if !exists {
		writeE2BError(w, http.StatusNotFound, "sandbox not found")
		return
	}
	writeJSON(w, http.StatusOK, sbx)
}

func (h *E2BHandler) handlePauseSandbox(w http.ResponseWriter, r *http.Request) {
	id := strings.TrimSpace(r.PathValue("id"))
	rec, ok := h.getSandboxRecord(id)
	if !ok {
		writeE2BError(w, http.StatusNotFound, "sandbox not found")
		return
	}
	if err := h.rt.Pause(r.Context(), rec.containerID); err != nil {
		writeRuntimeError(w, "e2b", err)
		return
	}
	h.mu.Lock()
	rec.sandbox.State = "paused"
	out := rec.sandbox
	h.mu.Unlock()

	writeJSON(w, http.StatusOK, out)
}

func (h *E2BHandler) handleResumeSandbox(w http.ResponseWriter, r *http.Request) {
	id := strings.TrimSpace(r.PathValue("id"))
	rec, ok := h.getSandboxRecord(id)
	if !ok {
		writeE2BError(w, http.StatusNotFound, "sandbox not found")
		return
	}
	var req struct {
		Timeout int `json:"timeout,omitempty"`
	}
	if err := decodeOptionalJSON(r, &req); err != nil {
		writeE2BError(w, http.StatusBadRequest, "invalid request body: "+err.Error())
		return
	}
	if err := h.rt.Unpause(r.Context(), rec.containerID); err != nil {
		writeRuntimeError(w, "e2b", err)
		return
	}
	h.mu.Lock()
	rec.sandbox.State = "running"
	if req.Timeout > 0 {
		rec.sandbox.EndAt = time.Now().UTC().Add(time.Duration(req.Timeout) * time.Second).Format(time.RFC3339)
	}
	out := rec.sandbox
	h.mu.Unlock()

	writeJSON(w, http.StatusOK, out)
}

func (h *E2BHandler) handleRefreshTimeout(w http.ResponseWriter, r *http.Request) {
	id := strings.TrimSpace(r.PathValue("id"))
	rec, ok := h.getSandboxRecord(id)
	if !ok {
		writeE2BError(w, http.StatusNotFound, "sandbox not found")
		return
	}
	var req struct {
		Timeout int `json:"timeout"`
	}
	if err := decodeOptionalJSON(r, &req); err != nil {
		writeE2BError(w, http.StatusBadRequest, "invalid request body: "+err.Error())
		return
	}
	if req.Timeout <= 0 {
		req.Timeout = defaultE2BTimeoutSec
	}
	h.mu.Lock()
	rec.sandbox.EndAt = time.Now().UTC().Add(time.Duration(req.Timeout) * time.Second).Format(time.RFC3339)
	h.mu.Unlock()

	w.WriteHeader(http.StatusNoContent)
}

func (h *E2BHandler) handleKillSandbox(w http.ResponseWriter, r *http.Request) {
	id := strings.TrimSpace(r.PathValue("id"))

	rec, ok := h.getSandboxRecord(id)
	if !ok {
		writeE2BError(w, http.StatusNotFound, "sandbox not found")
		return
	}
	if err := h.rt.Remove(r.Context(), rec.containerID); err != nil && !errors.Is(err, ErrNotFound) {
		writeRuntimeError(w, "e2b", err)
		return
	}
	if rec.volumeName != "" {
		if err := h.rt.RemoveVolume(r.Context(), rec.volumeName); err != nil && !errors.Is(err, ErrNotFound) {
			writeRuntimeError(w, "e2b", err)
			return
		}
	}

	h.mu.Lock()
	if cur, exists := h.sandboxes[id]; exists && cur == rec {
		delete(h.sandboxes, id)
		if rec.idempotencyKey != "" && h.byIdempKey[rec.idempotencyKey] == id {
			delete(h.byIdempKey, rec.idempotencyKey)
		}
	}
	h.mu.Unlock()

	w.WriteHeader(http.StatusNoContent)
}

func (h *E2BHandler) getSandboxRecord(id string) (*e2bSandboxRecord, bool) {
	h.mu.Lock()
	defer h.mu.Unlock()
	rec, ok := h.sandboxes[id]
	return rec, ok
}

func (h *E2BHandler) inspectAndSyncSandbox(ctx context.Context, rec *e2bSandboxRecord) (E2BSandbox, bool) {
	info, err := h.rt.Inspect(ctx, rec.containerID)
	if err != nil {
		if errors.Is(err, ErrNotFound) {
			return E2BSandbox{}, false
		}
		h.mu.Lock()
		out := rec.sandbox
		h.mu.Unlock()
		return out, true
	}
	e2bState := "running"
	if info.State == "paused" {
		e2bState = "paused"
	} else if info.State == "stopped" {
		e2bState = "paused"
	}
	h.mu.Lock()
	rec.sandbox.State = e2bState
	if info.HostPort > 0 {
		rec.sandbox.HostPort = info.HostPort
		rec.sandbox.Domain = fmt.Sprintf("127.0.0.1:%d", info.HostPort)
	}
	out := rec.sandbox
	h.mu.Unlock()
	return out, true
}

func writeE2BError(w http.ResponseWriter, status int, msg string) {
	writeJSON(w, status, E2BErrorBody{
		Code:    status,
		Message: msg,
	})
}
