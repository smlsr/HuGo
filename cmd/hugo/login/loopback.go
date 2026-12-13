// Package login implements the web-login-first CLI authentication flow with an
// ephemeral `127.0.0.1:<port>/auth/callback` loopback POST receiver, strict
// exact-origin CORS, PKCE S256, and manual fallback code entry (CAP-AUTH-WEB-LOOPBACK).
package login

import (
	"bufio"
	"bytes"
	"context"
	"crypto/subtle"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"

	"github.com/hugo-ai/hugo/api/gen"
	"github.com/hugo-ai/hugo/internal/auth/loopback"
	"github.com/hugo-ai/hugo/pkg/ports"
)

const (
	// DefaultTimeout is the default maximum wait for browser completion.
	DefaultTimeout = 5 * time.Minute

	// CallbackPath is the fixed loopback callback endpoint path.
	CallbackPath = "/auth/callback"

	// HandoffKeyHeader carries the client's 256-bit `handoff_key` from browser sessionStorage.
	HandoffKeyHeader = "X-Hugo-Handoff-Key"

	// DefaultSessionTokenRef matches cmd/hugo/core.SessionTokenSecretRef.
	DefaultSessionTokenRef = "keychain:hugo/session_token"

	// DefaultRefreshTokenRef matches cmd/hugo/core.RefreshTokenSecretRef.
	DefaultRefreshTokenRef = "keychain:hugo/refresh_token"

	maxCallbackBodyBytes = 16 * 1024
)

// CallbackPayload is the JSON body POSTed by `/auth/app-complete` to the
// ephemeral `127.0.0.1:<port>/auth/callback` listener.
type CallbackPayload struct {
	HandoffID    string `json:"handoff_id"`
	ExchangeCode string `json:"exchange_code"`
	State        string `json:"state"`
}

// Listener serves a single-use ephemeral `127.0.0.1:<port>/auth/callback`
// receiver with strict exact-origin CORS (never `*`) and POST-only enforcement.
type Listener struct {
	ln            net.Listener
	srv           *http.Server
	allowedOrigin string
	state         string
	handoffKey    string

	mu         sync.RWMutex
	handoffID  string
	delivered  bool
	resultChan chan CallbackPayload
	closeOnce  sync.Once
}

// NewListener starts an ephemeral `127.0.0.1:0` HTTP listener that accepts
// ONLY `POST /auth/callback` from allowedOrigin with matching state and handoffKey.
func NewListener(allowedOrigin, state, handoffKey string) (*Listener, error) {
	origin, err := canonicalOrigin(allowedOrigin)
	if err != nil {
		return nil, err
	}
	if strings.TrimSpace(state) == "" {
		return nil, fmt.Errorf("%w: state is required", ports.ErrInvalidInput)
	}
	if strings.TrimSpace(handoffKey) == "" {
		return nil, fmt.Errorf("%w: handoff_key is required", ports.ErrInvalidInput)
	}
	ln, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		return nil, fmt.Errorf("listen loopback: %w", err)
	}
	l := &Listener{
		ln:            ln,
		allowedOrigin: origin,
		state:         state,
		handoffKey:    handoffKey,
		resultChan:    make(chan CallbackPayload, 1),
	}
	mux := http.NewServeMux()
	mux.HandleFunc(CallbackPath, l.handleCallback)
	l.srv = &http.Server{
		Handler:           mux,
		ReadHeaderTimeout: 5 * time.Second,
		ReadTimeout:       10 * time.Second,
		WriteTimeout:      10 * time.Second,
	}
	go func() {
		_ = l.srv.Serve(ln)
	}()
	return l, nil
}

// SetExpectedHandoffID binds the listener to a specific handoff_id returned by
// `startAppAuthHandoff`.
func (l *Listener) SetExpectedHandoffID(handoffID string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.handoffID = strings.TrimSpace(handoffID)
}

// CallbackURL returns the full `http://127.0.0.1:<port>/auth/callback` URL.
func (l *Listener) CallbackURL() string {
	return "http://" + l.ln.Addr().String() + CallbackPath
}

// Wait blocks until a valid callback payload is received or ctx finishes.
func (l *Listener) Wait(ctx context.Context) (CallbackPayload, error) {
	select {
	case payload := <-l.resultChan:
		return payload, nil
	case <-ctx.Done():
		return CallbackPayload{}, ctx.Err()
	}
}

// Close stops the ephemeral listener cleanly.
func (l *Listener) Close() error {
	var closeErr error
	l.closeOnce.Do(func() {
		shutCtx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		closeErr = l.srv.Shutdown(shutCtx)
		if closeErr != nil {
			_ = l.ln.Close()
		}
	})
	return closeErr
}

func (l *Listener) handleCallback(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Vary", "Origin")

	origin := strings.TrimSpace(r.Header.Get("Origin"))
	if origin != "" {
		if !constantTimeEqual(origin, l.allowedOrigin) {
			http.Error(w, "origin not allowed", http.StatusForbidden)
			return
		}
		w.Header().Set("Access-Control-Allow-Origin", l.allowedOrigin)
		w.Header().Set("Access-Control-Allow-Methods", "POST, OPTIONS")
		w.Header().Set("Access-Control-Allow-Headers", "Content-Type, "+HandoffKeyHeader)
		w.Header().Set("Access-Control-Max-Age", "60")
	}

	if r.Method == http.MethodOptions {
		if origin == "" {
			http.Error(w, "origin required for preflight", http.StatusForbidden)
			return
		}
		w.WriteHeader(http.StatusNoContent)
		return
	}

	if r.Method != http.MethodPost {
		w.Header().Set("Allow", "POST, OPTIONS")
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}

	hdrKey := strings.TrimSpace(r.Header.Get(HandoffKeyHeader))
	if hdrKey == "" || !constantTimeEqual(hdrKey, l.handoffKey) {
		http.Error(w, "invalid handoff key", http.StatusForbidden)
		return
	}

	bodyBytes, err := io.ReadAll(http.MaxBytesReader(w, r.Body, maxCallbackBodyBytes))
	if err != nil {
		http.Error(w, "invalid request body", http.StatusBadRequest)
		return
	}
	var payload CallbackPayload
	if err := json.Unmarshal(bodyBytes, &payload); err != nil {
		http.Error(w, "invalid JSON payload", http.StatusBadRequest)
		return
	}

	payload.HandoffID = strings.TrimSpace(payload.HandoffID)
	payload.ExchangeCode = strings.TrimSpace(payload.ExchangeCode)
	payload.State = strings.TrimSpace(payload.State)

	if payload.ExchangeCode == "" || !constantTimeEqual(payload.State, l.state) {
		http.Error(w, "invalid handoff payload", http.StatusForbidden)
		return
	}

	l.mu.Lock()
	expectedID := l.handoffID
	if expectedID != "" && payload.HandoffID != "" && !constantTimeEqual(payload.HandoffID, expectedID) {
		l.mu.Unlock()
		http.Error(w, "handoff mismatch", http.StatusForbidden)
		return
	}
	if payload.HandoffID == "" {
		payload.HandoffID = expectedID
	}
	if l.delivered {
		l.mu.Unlock()
		http.Error(w, "handoff already received", http.StatusConflict)
		return
	}
	l.delivered = true
	l.mu.Unlock()

	select {
	case l.resultChan <- payload:
	default:
	}

	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write([]byte(`{"status":"received"}`))
}

// Config configures the CLI web-login-first loopback runner.
type Config struct {
	// BaseURL is the HuGo cloud base URL (e.g. `https://hugo.localtest.me`).
	BaseURL string

	// HTTPClient performs the start and exchange calls (defaults to a 15s client).
	HTTPClient *http.Client

	// Secrets stores the resulting session credentials without writing tokens to stdout.
	Secrets ports.Secrets

	// SessionTokenRef is the ports.Secrets ref for the access token (default: DefaultSessionTokenRef).
	SessionTokenRef string

	// RefreshTokenRef is the ports.Secrets ref for the refresh token (default: DefaultRefreshTokenRef).
	RefreshTokenRef string

	// DeviceName is an optional human label passed to `startAppAuthHandoff`.
	DeviceName string

	// OpenBrowser opens the returned `login_url` in the system browser. If nil or
	// NoBrowser is true, only the URL and fallback instructions are written to Out.
	OpenBrowser func(loginURL string) error
	NoBrowser   bool

	// ManualOnly skips starting the ephemeral loopback listener and reads the
	// manual fallback code directly from ManualInput.
	ManualOnly bool

	// ManualInput optionally supplies a manual fallback code (`HUGO-XXXX-XXXX`)
	// when the loopback POST cannot reach this CLI process.
	ManualInput io.Reader

	// Out receives user-facing status lines (never secrets or tokens).
	Out io.Writer

	// Timeout bounds the entire login wait (default: 5m).
	Timeout time.Duration
}

// Result summarizes a completed CLI web-login-first handoff (with tokens
// omitted from string formatting to prevent accidental logging).
type Result struct {
	HandoffID  string
	AccountID  string
	UserID     string
	TokenClass string
	UsedManual bool
	Session    gen.Session
}

// Run executes `startAppAuthHandoff` -> browser login -> loopback POST (or
// manual fallback code) -> `exchangeAppAuthHandoff` -> `ports.Secrets` persist.
func Run(ctx context.Context, cfg Config) (*Result, error) {
	baseURL := strings.TrimRight(strings.TrimSpace(cfg.BaseURL), "/")
	if baseURL == "" {
		return nil, fmt.Errorf("%w: BaseURL is required", ports.ErrInvalidInput)
	}
	origin, err := canonicalOrigin(baseURL)
	if err != nil {
		return nil, err
	}
	if cfg.Secrets == nil {
		return nil, fmt.Errorf("%w: ports.Secrets is required", ports.ErrInvalidInput)
	}
	client := cfg.HTTPClient
	if client == nil {
		client = &http.Client{Timeout: 15 * time.Second}
	}
	timeout := cfg.Timeout
	if timeout <= 0 {
		timeout = DefaultTimeout
	}
	out := cfg.Out
	if out == nil {
		out = io.Discard
	}

	runCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	verifier, challenge, err := loopback.GeneratePKCE()
	if err != nil {
		return nil, err
	}
	state, err := loopback.GenerateStateKey()
	if err != nil {
		return nil, err
	}
	handoffKey, handoffKeyHash, err := loopback.GenerateHandoffKey()
	if err != nil {
		return nil, err
	}

	var (
		listener     *Listener
		callbackMode = gen.AppAuthCallbackModeLoopbackPost
		callbackURL  *string
		loopbackPort *int32
	)
	if cfg.ManualOnly {
		callbackMode = gen.AppAuthCallbackModeManualCode
	} else {
		listener, err = NewListener(origin, state, handoffKey)
		if err != nil {
			callbackMode = gen.AppAuthCallbackModeManualCode
		} else {
			defer func() { _ = listener.Close() }()
			u := listener.CallbackURL()
			callbackURL = &u
			if tcpAddr, ok := listener.ln.Addr().(*net.TCPAddr); ok && tcpAddr.Port > 0 {
				p := int32(tcpAddr.Port)
				loopbackPort = &p
			}
		}
	}

	tokenClass := gen.TokenClassInteractiveApp
	var deviceName *string
	if dn := strings.TrimSpace(cfg.DeviceName); dn != "" {
		deviceName = &dn
	}

	startResp, err := postStart(runCtx, client, baseURL, gen.AppAuthHandoffStartRequest{
		ClientKind:          gen.AppAuthClientKindCli,
		CallbackMode:        callbackMode,
		CallbackUrl:         callbackURL,
		LoopbackPort:        loopbackPort,
		CodeChallenge:       challenge,
		CodeChallengeMethod: gen.S256,
		State:               state,
		HandoffKeyHash:      handoffKeyHash,
		TokenClass:          &tokenClass,
		DeviceName:          deviceName,
	})
	if err != nil {
		return nil, err
	}

	if listener != nil {
		listener.SetExpectedHandoffID(startResp.HandoffId)
	}

	browserURL := startResp.AuthorizeUrl + "#handoff_key=" + url.QueryEscape(handoffKey)
	_, _ = fmt.Fprintf(out, "Open this URL to sign in to HuGo:\n  %s\n", startResp.AuthorizeUrl)
	if !cfg.NoBrowser && cfg.OpenBrowser != nil {
		if openErr := cfg.OpenBrowser(browserURL); openErr != nil {
			_, _ = fmt.Fprintf(out, "Could not launch browser automatically; open the URL above manually.\n")
		}
	}

	code, usedManual, err := waitForCode(runCtx, listener, cfg.ManualInput)
	if err != nil {
		return nil, err
	}

	if listener != nil {
		_ = listener.Close()
	}

	sess, err := postExchange(runCtx, client, baseURL, gen.AppAuthHandoffExchangeRequest{
		HandoffId:    startResp.HandoffId,
		ExchangeCode: code,
		CodeVerifier: verifier,
		State:        state,
		HandoffKey:   handoffKey,
	})
	if err != nil {
		return nil, err
	}

	if err := persistSession(runCtx, cfg.Secrets, cfg.SessionTokenRef, cfg.RefreshTokenRef, sess); err != nil {
		return nil, err
	}

	res := &Result{
		HandoffID:  startResp.HandoffId,
		UsedManual: usedManual,
		Session:    sess,
	}
	if sess.AccountId != nil {
		res.AccountID = *sess.AccountId
	}
	if sess.UserId != nil {
		res.UserID = *sess.UserId
	}
	if sess.TokenClass != nil {
		res.TokenClass = string(*sess.TokenClass)
	}
	return res, nil
}

func waitForCode(ctx context.Context, listener *Listener, manualInput io.Reader) (string, bool, error) {
	type outcome struct {
		code       string
		usedManual bool
		err        error
	}
	ch := make(chan outcome, 2)

	if listener != nil {
		go func() {
			payload, err := listener.Wait(ctx)
			if err != nil {
				ch <- outcome{err: err}
				return
			}
			ch <- outcome{code: payload.ExchangeCode, usedManual: false}
		}()
	}

	if manualInput != nil {
		go func() {
			scanner := bufio.NewScanner(manualInput)
			for scanner.Scan() {
				line := strings.TrimSpace(scanner.Text())
				if line != "" {
					ch <- outcome{code: line, usedManual: true}
					return
				}
			}
			if err := scanner.Err(); err != nil {
				ch <- outcome{err: err}
			} else if listener == nil {
				ch <- outcome{err: errors.New("no manual verification code provided")}
			}
		}()
	}

	if listener == nil && manualInput == nil {
		return "", false, fmt.Errorf("%w: neither loopback listener nor manual input is available", ports.ErrInvalidInput)
	}

	for {
		select {
		case res := <-ch:
			if res.err != nil {
				if listener != nil && manualInput != nil && !errors.Is(res.err, context.Canceled) && !errors.Is(res.err, context.DeadlineExceeded) {
					continue
				}
				return "", false, res.err
			}
			return res.code, res.usedManual, nil
		case <-ctx.Done():
			return "", false, ctx.Err()
		}
	}
}

func postStart(ctx context.Context, client *http.Client, baseURL string, body gen.AppAuthHandoffStartRequest) (gen.AppAuthHandoffStartResponse, error) {
	var out gen.AppAuthHandoffStartResponse
	if err := postJSON(ctx, client, baseURL+"/api/v1/auth/app/handoffs", body, http.StatusCreated, &out); err != nil {
		return gen.AppAuthHandoffStartResponse{}, err
	}
	return out, nil
}

func postExchange(ctx context.Context, client *http.Client, baseURL string, body gen.AppAuthHandoffExchangeRequest) (gen.Session, error) {
	var out gen.Session
	if err := postJSON(ctx, client, baseURL+"/api/v1/auth/app/handoffs/exchange", body, http.StatusOK, &out); err != nil {
		return gen.Session{}, err
	}
	return out, nil
}

func postJSON(ctx context.Context, client *http.Client, endpoint string, body any, wantStatus int, dst any) error {
	raw, err := json.Marshal(body)
	if err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(raw))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json")
	resp, err := client.Do(req)
	if err != nil {
		return err
	}
	defer func() { _ = resp.Body.Close() }()
	respBody, err := io.ReadAll(io.LimitReader(resp.Body, 128*1024))
	if err != nil {
		return err
	}
	if resp.StatusCode != wantStatus {
		return fmt.Errorf("auth handoff HTTP %d", resp.StatusCode)
	}
	return json.Unmarshal(respBody, dst)
}

func persistSession(ctx context.Context, secrets ports.Secrets, sessionRef, refreshRef string, sess gen.Session) error {
	sRef := strings.TrimSpace(sessionRef)
	if sRef == "" {
		sRef = DefaultSessionTokenRef
	}
	rRef := strings.TrimSpace(refreshRef)
	if rRef == "" {
		rRef = DefaultRefreshTokenRef
	}
	if sess.AccessToken != nil && *sess.AccessToken != "" {
		if err := secrets.Put(ctx, sRef, *sess.AccessToken); err != nil {
			return err
		}
	}
	if sess.RefreshToken != nil && *sess.RefreshToken != "" {
		if err := secrets.Put(ctx, rRef, *sess.RefreshToken); err != nil {
			return err
		}
	}
	return nil
}

func canonicalOrigin(rawURL string) (string, error) {
	u, err := url.Parse(strings.TrimSpace(rawURL))
	if err != nil || u.Scheme == "" || u.Host == "" {
		return "", fmt.Errorf("%w: invalid cloud origin URL", ports.ErrInvalidInput)
	}
	scheme := strings.ToLower(u.Scheme)
	if scheme != "http" && scheme != "https" {
		return "", fmt.Errorf("%w: cloud origin scheme must be http or https", ports.ErrInvalidInput)
	}
	if u.User != nil {
		return "", fmt.Errorf("%w: cloud origin must not include userinfo", ports.ErrInvalidInput)
	}
	if u.Path != "" && u.Path != "/" {
		return "", fmt.Errorf("%w: cloud origin must not include a path", ports.ErrInvalidInput)
	}
	if u.RawQuery != "" || u.Fragment != "" {
		return "", fmt.Errorf("%w: cloud origin must not include query or fragment", ports.ErrInvalidInput)
	}
	host := strings.ToLower(u.Hostname())
	if host == "" {
		return "", fmt.Errorf("%w: invalid cloud origin host", ports.ErrInvalidInput)
	}
	port := u.Port()
	if (scheme == "https" && port == "443") || (scheme == "http" && port == "80") {
		port = ""
	}
	if strings.Contains(host, ":") {
		host = "[" + host + "]"
	}
	if port != "" {
		host += ":" + port
	}
	return scheme + "://" + host, nil
}

func constantTimeEqual(a, b string) bool {
	if len(a) == 0 || len(a) != len(b) {
		return false
	}
	return subtle.ConstantTimeCompare([]byte(a), []byte(b)) == 1
}
