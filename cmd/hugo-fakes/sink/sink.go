// Package sink provides an in-memory HTTP webhook/mail/push recording sink
// mounted at /fake/sink in hugo-fakes. Non-GET requests to /fake/sink/{name}
// are recorded verbatim (preserving headers and body) and returned by
// GET /fake/sink/{name} for integration test assertions.
package sink

import (
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/hugo-ai/hugo/internal/buildinfo"
)

const (
	maxBodyBytes        = 16 << 20 // 16 MiB
	maxRecordsPerSink   = 1000
	cacheControlNoStore = "no-store"
)

// RecordedRequest captures one inbound HTTP request recorded by a sink bucket.
type RecordedRequest struct {
	ID         string              `json:"id"`
	Name       string              `json:"name"`
	Method     string              `json:"method"`
	Path       string              `json:"path"`
	Query      string              `json:"query,omitempty"`
	Headers    map[string][]string `json:"headers"`
	Body       string              `json:"body"`
	BodyBase64 string              `json:"body_base64,omitempty"`
	BodyJSON   json.RawMessage     `json:"body_json,omitempty"`
	ReceivedAt string              `json:"received_at"`
}

// BucketResponse is the JSON body returned by GET /fake/sink/{name}.
type BucketResponse struct {
	Name     string            `json:"name"`
	Count    int               `json:"count"`
	Requests []RecordedRequest `json:"requests"`
}

// Handler records and serves inbound requests grouped by bucket name.
// Safe for concurrent use.
type Handler struct {
	mu      sync.RWMutex
	seq     int64
	buckets map[string][]RecordedRequest
}

// NewHandler creates an empty, thread-safe webhook sink handler.
func NewHandler() *Handler {
	return &Handler{
		buckets: make(map[string][]RecordedRequest),
	}
}

// ServeHTTP handles / (list/clear all buckets) and /{name}[/...] (record, inspect, or clear).
func (h *Handler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	buildinfo.WriteHealthHeader(w)
	w.Header().Set("Cache-Control", cacheControlNoStore)

	trimmed := strings.TrimPrefix(r.URL.Path, "/")
	if trimmed == "" {
		h.serveRoot(w, r)
		return
	}

	name, _, _ := strings.Cut(trimmed, "/")
	if !isValidBucketName(name) {
		writeJSON(w, http.StatusBadRequest, map[string]any{
			"error":   "invalid_sink_name",
			"message": "sink name must be a non-empty path segment without '..'",
		})
		return
	}

	switch r.Method {
	case http.MethodGet:
		h.serveGetBucket(w, name)
	case http.MethodPost, http.MethodPut, http.MethodPatch:
		h.serveRecord(w, r, name)
	case http.MethodDelete:
		if isClearQuery(r) {
			h.serveClearBucket(w, name)
			return
		}
		h.serveRecord(w, r, name)
	default:
		w.Header().Set("Allow", "GET, POST, PUT, PATCH, DELETE")
		writeJSON(w, http.StatusMethodNotAllowed, map[string]any{
			"error":   "method_not_allowed",
			"message": "unsupported HTTP method for sink",
		})
	}
}

func (h *Handler) serveRoot(w http.ResponseWriter, r *http.Request) {
	switch r.Method {
	case http.MethodGet:
		h.mu.RLock()
		counts := make(map[string]int, len(h.buckets))
		for k, recs := range h.buckets {
			counts[k] = len(recs)
		}
		h.mu.RUnlock()
		writeJSON(w, http.StatusOK, map[string]any{
			"sinks": counts,
		})
	case http.MethodDelete:
		h.mu.Lock()
		cleared := len(h.buckets)
		h.buckets = make(map[string][]RecordedRequest)
		h.mu.Unlock()
		writeJSON(w, http.StatusOK, map[string]any{
			"cleared_sinks": cleared,
		})
	default:
		w.Header().Set("Allow", "GET, DELETE")
		writeJSON(w, http.StatusMethodNotAllowed, map[string]any{
			"error":   "method_not_allowed",
			"message": "sink root supports GET and DELETE",
		})
	}
}

func (h *Handler) serveGetBucket(w http.ResponseWriter, name string) {
	h.mu.RLock()
	recs := h.buckets[name]
	out := make([]RecordedRequest, len(recs))
	for i, rec := range recs {
		out[i] = cloneRecord(rec)
	}
	h.mu.RUnlock()

	writeJSON(w, http.StatusOK, BucketResponse{
		Name:     name,
		Count:    len(out),
		Requests: out,
	})
}

func (h *Handler) serveRecord(w http.ResponseWriter, r *http.Request, name string) {
	rawBody, err := io.ReadAll(io.LimitReader(r.Body, maxBodyBytes+1))
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{
			"error":   "read_error",
			"message": "failed to read request body",
		})
		return
	}
	if len(rawBody) > maxBodyBytes {
		writeJSON(w, http.StatusRequestEntityTooLarge, map[string]any{
			"error":   "body_too_large",
			"message": "request body exceeds sink size limit",
		})
		return
	}

	headers := make(map[string][]string, len(r.Header))
	for k, vals := range r.Header {
		cp := make([]string, len(vals))
		copy(cp, vals)
		headers[k] = cp
	}

	rec := RecordedRequest{
		Name:       name,
		Method:     r.Method,
		Path:       r.URL.Path,
		Query:      r.URL.RawQuery,
		Headers:    headers,
		ReceivedAt: time.Now().UTC().Format(time.RFC3339Nano),
	}

	if utf8.Valid(rawBody) {
		rec.Body = string(rawBody)
		trimmedBody := strings.TrimSpace(rec.Body)
		if len(trimmedBody) > 0 && json.Valid([]byte(trimmedBody)) {
			rec.BodyJSON = json.RawMessage(append([]byte(nil), trimmedBody...))
		}
	} else {
		rec.BodyBase64 = base64.StdEncoding.EncodeToString(rawBody)
	}

	h.mu.Lock()
	h.seq++
	rec.ID = fmt.Sprintf("req-%d", h.seq)
	recs := append(h.buckets[name], rec)
	if len(recs) > maxRecordsPerSink {
		recs = recs[len(recs)-maxRecordsPerSink:]
	}
	h.buckets[name] = recs
	count := len(recs)
	h.mu.Unlock()

	writeJSON(w, http.StatusOK, map[string]any{
		"ok":    true,
		"id":    rec.ID,
		"name":  name,
		"count": count,
	})
}

func (h *Handler) serveClearBucket(w http.ResponseWriter, name string) {
	h.mu.Lock()
	cleared := len(h.buckets[name])
	delete(h.buckets, name)
	h.mu.Unlock()

	writeJSON(w, http.StatusOK, map[string]any{
		"name":    name,
		"cleared": cleared,
	})
}

func isClearQuery(r *http.Request) bool {
	q := r.URL.Query()
	for _, key := range []string{"clear", "reset"} {
		v := strings.ToLower(strings.TrimSpace(q.Get(key)))
		if v == "true" || v == "1" {
			return true
		}
	}
	return false
}

func isValidBucketName(name string) bool {
	if name == "" || name == "." || name == ".." || strings.Contains(name, "..") {
		return false
	}
	return true
}

func cloneRecord(rec RecordedRequest) RecordedRequest {
	cp := rec
	if rec.Headers != nil {
		cp.Headers = make(map[string][]string, len(rec.Headers))
		for k, vals := range rec.Headers {
			vcp := make([]string, len(vals))
			copy(vcp, vals)
			cp.Headers[k] = vcp
		}
	}
	if rec.BodyJSON != nil {
		cp.BodyJSON = append(json.RawMessage(nil), rec.BodyJSON...)
	}
	return cp
}

func writeJSON(w http.ResponseWriter, status int, payload any) {
	body, err := json.Marshal(payload)
	if err != nil {
		http.Error(w, "failed to encode JSON response", http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_, _ = w.Write(append(body, '\n'))
}
