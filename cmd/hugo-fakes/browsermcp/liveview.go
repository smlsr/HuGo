package browsermcp

import (
	"bytes"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"html/template"
	"net/http"
	"strings"
	"time"
)

const liveViewTokenPrefix = "lv_"

type liveViewClaims struct {
	TokenID     string `json:"tid"`
	Provider    string `json:"prov"`
	BackendKind string `json:"bk"`
	SessionID   string `json:"sid"`
	ContextID   string `json:"cid"`
	ExpiresUnix int64  `json:"exp"`
}

type liveViewRecord struct {
	Token         string
	Claims        liveViewClaims
	ExpiresAt     time.Time
	Authenticated bool
	CompletedAt   string
}

var liveViewPageTemplate = template.Must(template.New("liveview").Parse(`<!doctype html>
<html lang="en">
<head>
  <meta charset="utf-8" />
  <title>HuGo Fake Live View — {{.ProviderTitle}}</title>
  <style>
    body { font-family: system-ui, -apple-system, sans-serif; margin: 24px; background: #0f172a; color: #f8fafc; }
    .card { max-width: 480px; margin: 0 auto; padding: 24px; border-radius: 12px; background: #1e293b; border: 1px solid #334155; }
    .badge { display: inline-block; padding: 4px 10px; border-radius: 999px; font-size: 12px; font-weight: 600; background: #334155; color: #e2e8f0; }
    .badge-ok { background: #166534; color: #dcfce7; }
    label { display: block; margin-top: 12px; font-size: 14px; }
    input { width: 100%; box-sizing: border-box; margin-top: 4px; padding: 8px 10px; border-radius: 6px; border: 1px solid #475569; background: #0f172a; color: #f8fafc; }
    button { margin-top: 16px; width: 100%; padding: 10px 14px; border: 0; border-radius: 8px; background: #2563eb; color: #ffffff; font-weight: 600; cursor: pointer; }
    .meta { margin-top: 12px; font-size: 12px; color: #94a3b8; }
  </style>
</head>
<body>
  <main class="card" data-testid="live-view-container">
    <h1>{{.ProviderTitle}} Live View</h1>
    {{if .Authenticated}}
    <p><span class="badge badge-ok" data-testid="live-view-authenticated">Sign-in complete</span></p>
    <p>Remote context <code>{{.ContextID}}</code> is now authenticated. You can click <strong>Finish sign-in</strong> to resume the bot.</p>
    {{else}}
    <p><span class="badge" data-testid="live-view-pending">Pending human verification</span></p>
    <p>Complete sign-in or MFA below to mark the remote browser context authenticated.</p>
    <form method="POST" action="{{.FormAction}}" data-testid="live-view-form">
      <label for="username">Account email
        <input id="username" name="username" type="email" value="owner@acme.test" data-testid="live-view-username" />
      </label>
      <label for="otp">Verification code (optional)
        <input id="otp" name="otp" type="password" autocomplete="one-time-code" data-testid="live-view-otp" />
      </label>
      <button type="submit" data-testid="live-view-submit">Complete sign-in</button>
    </form>
    {{end}}
    <div class="meta">
      Backend: <code>{{.BackendKind}}</code> · Session: <code>{{.SessionID}}</code> · Context: <code>{{.ContextID}}</code> · Expires: <code>{{.ExpiresAt}}</code>
    </div>
  </main>
</body>
</html>
`))

func (h *Handler) mintLiveViewLocked(r *http.Request, provider, backendKind, sessionID, contextID string) (liveViewURL, expiresAt string) {
	exp := h.now().Add(h.cfg.LiveViewTTL).UTC()
	tid := h.nextIDLocked("lv")
	claims := liveViewClaims{
		TokenID:     tid,
		Provider:    provider,
		BackendKind: backendKind,
		SessionID:   sessionID,
		ContextID:   contextID,
		ExpiresUnix: exp.Unix(),
	}
	token := h.signLiveViewToken(claims)
	h.liveViewTokens[token] = &liveViewRecord{
		Token:     token,
		Claims:    claims,
		ExpiresAt: exp,
	}
	liveViewURL = fmt.Sprintf("%s/live-view/%s", h.externalBaseURL(r), token)
	expiresAt = exp.Format(time.RFC3339)
	return liveViewURL, expiresAt
}

func (h *Handler) signLiveViewToken(claims liveViewClaims) string {
	payload, _ := json.Marshal(claims)
	encPayload := base64.RawURLEncoding.EncodeToString(payload)
	mac := hmac.New(sha256.New, h.signingSecret)
	_, _ = mac.Write([]byte(encPayload))
	sig := base64.RawURLEncoding.EncodeToString(mac.Sum(nil))
	return liveViewTokenPrefix + encPayload + "." + sig
}

var (
	errLiveViewMalformed = errors.New("malformed live view token")
	errLiveViewSignature = errors.New("invalid live view token signature")
	errLiveViewExpired   = errors.New("live view token expired")
	errLiveViewNotFound  = errors.New("unknown live view token")
)

func (h *Handler) verifyLiveViewToken(token string) (*liveViewClaims, error) {
	if !strings.HasPrefix(token, liveViewTokenPrefix) {
		return nil, errLiveViewMalformed
	}
	body := strings.TrimPrefix(token, liveViewTokenPrefix)
	encPayload, encSig, ok := strings.Cut(body, ".")
	if !ok || encPayload == "" || encSig == "" {
		return nil, errLiveViewMalformed
	}

	gotSig, err := base64.RawURLEncoding.DecodeString(encSig)
	if err != nil {
		return nil, errLiveViewMalformed
	}
	mac := hmac.New(sha256.New, h.signingSecret)
	_, _ = mac.Write([]byte(encPayload))
	expectedSig := mac.Sum(nil)
	if !hmac.Equal(gotSig, expectedSig) {
		return nil, errLiveViewSignature
	}

	rawPayload, err := base64.RawURLEncoding.DecodeString(encPayload)
	if err != nil {
		return nil, errLiveViewMalformed
	}
	var claims liveViewClaims
	if err := json.Unmarshal(rawPayload, &claims); err != nil {
		return nil, errLiveViewMalformed
	}
	if h.now().Unix() > claims.ExpiresUnix {
		return nil, errLiveViewExpired
	}
	return &claims, nil
}

func (h *Handler) serveLiveView(w http.ResponseWriter, r *http.Request, subPath string) {
	if h.handleTransportFault(w, r, "live-view") {
		return
	}

	trimmed := strings.TrimPrefix(subPath, "/")
	if trimmed == "" {
		writeJSON(w, http.StatusNotFound, map[string]any{
			"error":   "not_found",
			"message": "live-view token required",
		})
		return
	}

	token, action, hasAction := strings.Cut(trimmed, "/")
	claims, err := h.verifyLiveViewToken(token)
	if err != nil {
		code := "invalid_token"
		if errors.Is(err, errLiveViewExpired) {
			code = "token_expired"
		}
		writeJSON(w, http.StatusUnauthorized, map[string]any{
			"error":   code,
			"message": err.Error(),
		})
		return
	}

	h.mu.RLock()
	rec, exists := h.liveViewTokens[token]
	var authenticated bool
	var completedAt string
	if exists {
		authenticated = rec.Authenticated
		completedAt = rec.CompletedAt
	}
	h.mu.RUnlock()

	if !exists {
		writeJSON(w, http.StatusNotFound, map[string]any{
			"error":   "not_found",
			"message": errLiveViewNotFound.Error(),
		})
		return
	}

	if hasAction {
		switch action {
		case "status":
			if r.Method != http.MethodGet {
				w.Header().Set("Allow", "GET")
				writeJSON(w, http.StatusMethodNotAllowed, map[string]any{"error": "method_not_allowed"})
				return
			}
			writeJSON(w, http.StatusOK, map[string]any{
				"valid":         true,
				"authenticated": authenticated,
				"provider":      claims.Provider,
				"backend_kind":  claims.BackendKind,
				"session_id":    claims.SessionID,
				"context_id":    claims.ContextID,
				"expires_at":    time.Unix(claims.ExpiresUnix, 0).UTC().Format(time.RFC3339),
				"completed_at":  completedAt,
			})
			return

		case "complete":
			if r.Method != http.MethodPost {
				w.Header().Set("Allow", "POST")
				writeJSON(w, http.StatusMethodNotAllowed, map[string]any{"error": "method_not_allowed"})
				return
			}
			h.completeLiveViewSignIn(w, r, token, claims)
			return

		default:
			writeJSON(w, http.StatusNotFound, map[string]any{"error": "not_found", "message": "unknown live-view action"})
			return
		}
	}

	switch r.Method {
	case http.MethodGet:
		h.renderLiveViewHTML(w, r, token, claims, authenticated)
	case http.MethodPost:
		h.completeLiveViewSignIn(w, r, token, claims)
	default:
		w.Header().Set("Allow", "GET, POST")
		writeJSON(w, http.StatusMethodNotAllowed, map[string]any{"error": "method_not_allowed"})
	}
}

func (h *Handler) completeLiveViewSignIn(w http.ResponseWriter, r *http.Request, token string, claims *liveViewClaims) {
	// Limit and discard request body cleanly without echoing submitted credentials.
	r.Body = http.MaxBytesReader(w, r.Body, maxRequestBodyBytes)
	_ = r.ParseForm()
	nowStr := h.now().Format(time.RFC3339)

	h.mu.Lock()
	if rec, ok := h.liveViewTokens[token]; ok {
		rec.Authenticated = true
		rec.CompletedAt = nowStr
	}
	if ctxObj, ok := h.cloudContexts[claims.ContextID]; ok {
		ctxObj.Authenticated = true
	}
	if sess, ok := h.cloudSessions[claims.SessionID]; ok {
		sess.Authenticated = true
		if sess.Status == "challenge_required" {
			sess.Status = "running"
		}
	}
	if strings.HasPrefix(claims.ContextID, "pw_profile:") {
		profID := strings.TrimPrefix(claims.ContextID, "pw_profile:")
		if prof, ok := h.playwrightProfiles[profID]; ok {
			prof.Authenticated = true
		}
	}
	if pwSess, ok := h.playwrightSessions[claims.SessionID]; ok {
		pwSess.Authenticated = true
	}
	h.mu.Unlock()

	if wantsJSONResponse(r) {
		writeJSON(w, http.StatusOK, map[string]any{
			"ok":            true,
			"authenticated": true,
			"provider":      claims.Provider,
			"backend_kind":  claims.BackendKind,
			"session_id":    claims.SessionID,
			"context_id":    claims.ContextID,
			"completed_at":  nowStr,
		})
		return
	}

	h.renderLiveViewHTML(w, r, token, claims, true)
}

func (h *Handler) renderLiveViewHTML(w http.ResponseWriter, _ *http.Request, token string, claims *liveViewClaims, authenticated bool) {
	var buf bytes.Buffer
	data := map[string]any{
		"ProviderTitle": titleCaseProvider(claims.Provider),
		"BackendKind":   claims.BackendKind,
		"SessionID":     claims.SessionID,
		"ContextID":     claims.ContextID,
		"ExpiresAt":     time.Unix(claims.ExpiresUnix, 0).UTC().Format(time.RFC3339),
		"Authenticated": authenticated,
		"FormAction":    h.cfg.MountPrefix + "/live-view/" + token,
	}
	if err := liveViewPageTemplate.Execute(&buf, data); err != nil {
		http.Error(w, "failed to render live view page", http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Content-Security-Policy", "default-src 'none'; style-src 'unsafe-inline'; form-action 'self'; frame-ancestors 'self' https://hugo.localtest.me http://127.0.0.1:* http://localhost:*")
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(buf.Bytes())
}

func wantsJSONResponse(r *http.Request) bool {
	accept := strings.ToLower(r.Header.Get("Accept"))
	ct := strings.ToLower(r.Header.Get("Content-Type"))
	return strings.Contains(accept, "application/json") || strings.Contains(ct, "application/json")
}

func titleCaseProvider(p string) string {
	switch strings.ToLower(strings.TrimSpace(p)) {
	case "browserbase":
		return "Browserbase"
	case "kernel":
		return "Kernel"
	case "playwright":
		return "Playwright"
	case "devtools":
		return "Chrome DevTools"
	default:
		return "Browser"
	}
}
