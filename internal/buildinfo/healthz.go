package buildinfo

import (
	"encoding/json"
	"net/http"
)

const (
	contentTypeJSON        = "application/json"
	contentTypeProblemJSON = "application/problem+json"
	cacheControlNoStore    = "no-store"
	allowGetHead           = "GET, HEAD"
	codeMethodNotAllowed   = "METHOD_NOT_ALLOWED"
)

// Handler returns an unauthenticated /healthz http.Handler for the named
// service. GET and HEAD return 200 with Cache-Control: no-store,
// Content-Type: application/json, and X-Hugo-Version / X-Hugo-Commit headers
// (HEAD writes no body). All other methods return 405 Method Not Allowed with
// an application/problem+json body (code METHOD_NOT_ALLOWED), Allow: GET, HEAD,
// Cache-Control: no-store, and both version headers.
func Handler(service string) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		WriteHealthHeader(w)
		h := w.Header()
		h.Set("Cache-Control", cacheControlNoStore)

		switch r.Method {
		case http.MethodGet:
			body, err := json.Marshal(HealthMap(service))
			if err != nil {
				writeProblem(w, http.StatusInternalServerError, "INTERNAL", "Internal Server Error", "failed to encode health response")
				return
			}
			h.Set("Content-Type", contentTypeJSON)
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write(append(body, '\n'))
		case http.MethodHead:
			h.Set("Content-Type", contentTypeJSON)
			w.WriteHeader(http.StatusOK)
		default:
			h.Set("Allow", allowGetHead)
			writeProblem(w, http.StatusMethodNotAllowed, codeMethodNotAllowed, "Method Not Allowed", "only GET and HEAD are allowed")
		}
	})
}

func writeProblem(w http.ResponseWriter, status int, code, title, detail string) {
	payload := map[string]any{
		"type":   "about:blank",
		"title":  title,
		"status": status,
		"code":   code,
		"detail": detail,
	}
	body, err := json.Marshal(payload)
	if err != nil {
		http.Error(w, title, status)
		return
	}
	w.Header().Set("Content-Type", contentTypeProblemJSON)
	w.WriteHeader(status)
	_, _ = w.Write(append(body, '\n'))
}
