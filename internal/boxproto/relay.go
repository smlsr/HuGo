package boxproto

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"

	"github.com/coder/websocket"

	"github.com/hugo-ai/hugo/internal/httpx"
	"github.com/hugo-ai/hugo/internal/telemetry"
	"github.com/hugo-ai/hugo/pkg/ports"
)

const relayPathPrefix = "/v1/tunnel/box/"

// RelayConfig configures fallback transport through the cloud tunnel hub when
// a companion computer is not directly reachable over LAN/host networking.
type RelayConfig struct {
	// HubURL is the cloud tunnel hub base URL (e.g. "https://cloud.hugo.example"
	// or "wss://cloud.hugo.example") or a full relay WebSocket URL.
	HubURL string

	// RelayToken is an optional hub authentication token sent via X-Hugo-Relay-Token.
	// The companion computer's Authorization: Bearer <HUGO_BOX_TOKEN> header is
	// preserved end-to-end so the relay cannot bypass box authentication.
	RelayToken string

	// ComputerID identifies the companion computer routed through the hub.
	ComputerID string

	// HTTPClient optionally overrides the HTTP client used to dial the relay.
	HTTPClient *http.Client

	// Timeout bounds dialing and handshaking through the relay (defaults to DefaultRelayTimeout).
	Timeout time.Duration
}

// NormalizeBoxWSURL converts an HTTP(S) or WS(S) box base URL into a WebSocket
// URL targeting the /box endpoint.
func NormalizeBoxWSURL(rawURL string) (string, error) {
	trimmed := strings.TrimSpace(rawURL)
	if trimmed == "" {
		return "", fmt.Errorf("boxproto: empty box endpoint URL")
	}
	u, err := url.Parse(trimmed)
	if err != nil {
		return "", fmt.Errorf("boxproto: parse box URL: %w", err)
	}
	switch strings.ToLower(u.Scheme) {
	case "http":
		u.Scheme = "ws"
	case "https":
		u.Scheme = "wss"
	case "ws", "wss":
	default:
		return "", fmt.Errorf("boxproto: unsupported box URL scheme %q", u.Scheme)
	}
	if u.Host == "" {
		return "", fmt.Errorf("boxproto: box URL missing host")
	}
	p := strings.TrimRight(u.Path, "/")
	if p == "" {
		u.Path = "/box"
	} else if !strings.HasSuffix(p, "/box") {
		u.Path = p + "/box"
	}
	return u.String(), nil
}

// NormalizeBoxHTTPURL converts an HTTP(S) or WS(S) box endpoint URL into an
// HTTP(S) base URL suitable for probing /healthz.
func NormalizeBoxHTTPURL(rawURL string) (string, error) {
	trimmed := strings.TrimSpace(rawURL)
	if trimmed == "" {
		return "", fmt.Errorf("boxproto: empty box endpoint URL")
	}
	u, err := url.Parse(trimmed)
	if err != nil {
		return "", fmt.Errorf("boxproto: parse box URL: %w", err)
	}
	switch strings.ToLower(u.Scheme) {
	case "ws":
		u.Scheme = "http"
	case "wss":
		u.Scheme = "https"
	case "http", "https":
	default:
		return "", fmt.Errorf("boxproto: unsupported box URL scheme %q", u.Scheme)
	}
	if u.Host == "" {
		return "", fmt.Errorf("boxproto: box URL missing host")
	}
	p := strings.TrimRight(u.Path, "/")
	p = strings.TrimSuffix(p, "/box")
	p = strings.TrimSuffix(p, "/healthz")
	u.Path = p
	u.RawQuery = ""
	u.Fragment = ""
	return u.String(), nil
}

// BuildRelayURL builds the cloud tunnel hub WebSocket URL for a computer ID.
func BuildRelayURL(cfg RelayConfig) (string, error) {
	trimmed := strings.TrimSpace(cfg.HubURL)
	if trimmed == "" {
		return "", fmt.Errorf("boxproto: empty relay hub URL")
	}
	u, err := url.Parse(trimmed)
	if err != nil {
		return "", fmt.Errorf("boxproto: parse relay hub URL: %w", err)
	}
	switch strings.ToLower(u.Scheme) {
	case "http":
		u.Scheme = "ws"
	case "https":
		u.Scheme = "wss"
	case "ws", "wss":
	default:
		return "", fmt.Errorf("boxproto: unsupported relay URL scheme %q", u.Scheme)
	}
	if u.Host == "" {
		return "", fmt.Errorf("boxproto: relay hub URL missing host")
	}
	if !strings.Contains(u.Path, relayPathPrefix) {
		id := strings.TrimSpace(cfg.ComputerID)
		if id == "" {
			return "", fmt.Errorf("boxproto: relay computer ID required")
		}
		basePath := strings.TrimRight(u.Path, "/")
		u.Path = basePath + relayPathPrefix + url.PathEscape(id)
	}
	return u.String(), nil
}

// shouldFallbackToRelay determines whether a direct connection failure should
// fall back to the cloud tunnel hub relay. Authentication failures, key-pin
// mismatches, signature failures, and caller cancellations NEVER fall back.
func shouldFallbackToRelay(err error) bool {
	if err == nil {
		return false
	}
	var authErr *AuthError
	if errors.As(err, &authErr) {
		return false
	}
	var keyErr *KeyChangedError
	if errors.As(err, &keyErr) || errors.Is(err, ports.ErrBoxKeyChanged) {
		return false
	}
	if errors.Is(err, ports.ErrBadSignature) {
		return false
	}
	if errors.Is(err, context.Canceled) {
		return false
	}
	return true
}

// RelayHandlerConfig configures the cloud-side WebSocket tunnel hub relay handler.
type RelayHandlerConfig struct {
	// RelayToken optionally requires clients to present a matching X-Hugo-Relay-Token.
	RelayToken string

	// ResolveUpstream maps a computer ID to its upstream hugo-boxd WebSocket URL.
	ResolveUpstream func(ctx context.Context, computerID string) (string, error)

	// HTTPClient optionally overrides the HTTP client used to dial upstream hugo-boxd.
	HTTPClient *http.Client

	// DialTimeout bounds upstream WebSocket dialing (defaults to DefaultRelayTimeout).
	DialTimeout time.Duration

	// Logger overrides structured relay logging.
	Logger *slog.Logger
}

// NewRelayHandler returns an http.Handler that splices /v1/tunnel/box/{computer_id}
// WebSocket connections from hugod to the target hugo-boxd while preserving end-to-end
// bearer authentication and Ed25519 challenge-response framing.
func NewRelayHandler(cfg RelayHandlerConfig) http.Handler {
	logger := cfg.Logger
	if logger == nil {
		logger = telemetry.NewLogger(
			"hugo-tunnel-relay",
			telemetry.WithLogOutput(io.Discard),
			telemetry.WithDisableOTelLogBridge(),
		)
	}
	dialTimeout := cfg.DialTimeout
	if dialTimeout <= 0 {
		dialTimeout = DefaultRelayTimeout
	}
	expectedRelayToken := strings.TrimSpace(cfg.RelayToken)

	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet {
			w.Header().Set("Allow", http.MethodGet)
			httpx.ErrorContext(w, r.Context(), http.StatusMethodNotAllowed, httpx.CodeMethodNotAllowed, nil)
			return
		}

		if expectedRelayToken != "" {
			got := strings.TrimSpace(r.Header.Get(HeaderRelayToken))
			if !constantTimeTokenEqual(got, expectedRelayToken) {
				logger.WarnContext(r.Context(), "box.box_transport",
					slog.String("outcome", "relay_auth_failed"),
					slog.Int("status", http.StatusUnauthorized),
				)
				httpx.ErrorContext(w, r.Context(), http.StatusUnauthorized, httpx.CodeInvalidCredentials, nil)
				return
			}
		}

		computerID := extractRelayComputerID(r)
		if computerID == "" || cfg.ResolveUpstream == nil {
			httpx.ErrorContext(w, r.Context(), http.StatusNotFound, httpx.CodeNotFound, nil)
			return
		}

		upstreamRawURL, err := cfg.ResolveUpstream(r.Context(), computerID)
		if err != nil || strings.TrimSpace(upstreamRawURL) == "" {
			httpx.ErrorContext(w, r.Context(), http.StatusBadGateway, httpx.CodeUnavailable, nil)
			return
		}
		upstreamURL, err := NormalizeBoxWSURL(upstreamRawURL)
		if err != nil {
			httpx.ErrorContext(w, r.Context(), http.StatusBadGateway, httpx.CodeUnavailable, nil)
			return
		}

		dialHeaders := make(http.Header)
		if auth := r.Header.Get("Authorization"); auth != "" {
			dialHeaders.Set("Authorization", auth)
		}

		dialCtx, cancelDial := context.WithTimeout(r.Context(), dialTimeout)
		defer cancelDial()

		upstreamWS, resp, err := websocket.Dial(dialCtx, upstreamURL, &websocket.DialOptions{
			HTTPClient:   cfg.HTTPClient,
			HTTPHeader:   dialHeaders,
			Subprotocols: []string{Subprotocol},
		})
		if err != nil {
			status := http.StatusBadGateway
			code := httpx.CodeUnavailable
			if resp != nil {
				switch resp.StatusCode {
				case http.StatusUnauthorized:
					status = http.StatusUnauthorized
					code = httpx.CodeInvalidCredentials
				case http.StatusForbidden:
					status = http.StatusForbidden
					code = httpx.CodeForbidden
				}
			}
			httpx.ErrorContext(w, r.Context(), status, code, nil)
			return
		}
		defer upstreamWS.CloseNow()

		clientWS, err := websocket.Accept(w, r, &websocket.AcceptOptions{
			Subprotocols:       []string{Subprotocol},
			InsecureSkipVerify: true,
		})
		if err != nil {
			return
		}
		defer clientWS.CloseNow()

		// Disable read limits during yamux binary frame relay; yamux + boxproto enforce
		// frame limits end-to-end.
		clientWS.SetReadLimit(-1)
		upstreamWS.SetReadLimit(-1)

		spliceCtx, cancelSplice := context.WithCancel(r.Context())
		defer cancelSplice()

		var wg sync.WaitGroup
		wg.Add(2)
		go func() {
			defer wg.Done()
			pumpWS(spliceCtx, cancelSplice, clientWS, upstreamWS)
		}()
		go func() {
			defer wg.Done()
			pumpWS(spliceCtx, cancelSplice, upstreamWS, clientWS)
		}()
		wg.Wait()
	})
}

func extractRelayComputerID(r *http.Request) string {
	if idx := strings.Index(r.URL.Path, relayPathPrefix); idx >= 0 {
		rest := strings.Trim(r.URL.Path[idx+len(relayPathPrefix):], "/")
		if rest != "" {
			if unescaped, err := url.PathUnescape(rest); err == nil {
				return strings.TrimSpace(unescaped)
			}
			return strings.TrimSpace(rest)
		}
	}
	return strings.TrimSpace(r.Header.Get(HeaderComputerID))
}

func pumpWS(ctx context.Context, cancel context.CancelFunc, src, dst *websocket.Conn) {
	defer cancel()
	for {
		msgType, data, err := src.Read(ctx)
		if err != nil {
			status := websocket.CloseStatus(err)
			if status != -1 {
				_ = dst.Close(status, "")
			} else {
				_ = dst.Close(websocket.StatusNormalClosure, "")
			}
			return
		}
		if err := dst.Write(ctx, msgType, data); err != nil {
			return
		}
	}
}
