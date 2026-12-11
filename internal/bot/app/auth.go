package app

import (
	"context"
	"log/slog"
	"net/http"
	"strings"

	"github.com/hugo-ai/hugo/internal/httpx"
)

// TransportKind identifies the listener transport that accepted an HTTP request.
type TransportKind string

const (
	// TransportLoopback marks a request received on 127.0.0.1 / ::1 TCP.
	TransportLoopback TransportKind = "loopback"
	// TransportSocket marks a request received on the local Unix socket or Windows named pipe.
	TransportSocket TransportKind = "socket"
	// TransportTunnel marks a request forwarded over an Ed25519-authenticated yamux tunnel stream.
	TransportTunnel TransportKind = "tunnel"
)

const (
	// HeaderInstallToken is an alternative header accepted alongside Authorization: Bearer.
	HeaderInstallToken = "X-Hugo-Token"

	uniformAuthDetail = "authentication required"
)

type (
	transportContextKey struct{}
	callerContextKey    struct{}
)

// CallerIdentity describes the authenticated principal attached to a request context.
type CallerIdentity struct {
	Transport TransportKind
	IsOwner   bool
	Actor     string
	Scopes    []string
}

// WithTransport tags ctx with the transport that accepted the request.
func WithTransport(ctx context.Context, kind TransportKind) context.Context {
	if ctx == nil {
		ctx = context.Background()
	}
	return context.WithValue(ctx, transportContextKey{}, kind)
}

// TransportFromContext returns the tagged TransportKind, defaulting to TransportLoopback.
func TransportFromContext(ctx context.Context) TransportKind {
	if ctx == nil {
		return TransportLoopback
	}
	if kind, ok := ctx.Value(transportContextKey{}).(TransportKind); ok && kind != "" {
		return kind
	}
	return TransportLoopback
}

// WithCaller attaches a CallerIdentity to ctx.
func WithCaller(ctx context.Context, caller CallerIdentity) context.Context {
	if ctx == nil {
		ctx = context.Background()
	}
	return context.WithValue(ctx, callerContextKey{}, caller)
}

// CallerFromContext retrieves the CallerIdentity attached by authentication middleware.
func CallerFromContext(ctx context.Context) (CallerIdentity, bool) {
	if ctx == nil {
		return CallerIdentity{}, false
	}
	c, ok := ctx.Value(callerContextKey{}).(CallerIdentity)
	return c, ok
}

// InstallTokenMiddleware enforces the per-install bearer token on all local
// (loopback and socket) API requests using constant-time comparison and one
// uniform 401 application/problem+json `invalid_credentials` response body.
//
// Requests arriving on an authenticated tunnel stream (TransportTunnel) bypass
// install-token verification because the tunnel handshake authenticates the
// device and supplies forwarded caller identity.
//
// Token material and caller credentials are never logged.
func InstallTokenMiddleware(expectedToken string, logger *slog.Logger) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			transport := TransportFromContext(r.Context())
			if transport == TransportTunnel {
				next.ServeHTTP(w, r)
				return
			}

			presented := extractPresentedToken(r)
			if !ConstantTimeTokenEqual(presented, expectedToken) {
				if logger != nil {
					logger.WarnContext(
						r.Context(),
						"inf.inf_hugod_skeleton",
						slog.String("account_id", ""),
						slog.String("bot_id", ""),
						slog.String("run_id", ""),
						slog.String("outcome", "auth_refused"),
						slog.Int("status", http.StatusUnauthorized),
						slog.String("code", httpx.CodeInvalidCredentials),
						slog.String("transport", string(transport)),
						slog.String("method", r.Method),
						slog.String("path", r.URL.Path),
					)
				}
				w.Header().Set("WWW-Authenticate", `Bearer realm="hugod"`)
				httpx.WriteProblem(w, httpx.Problem{
					Type:    httpx.DefaultProblemType,
					Title:   http.StatusText(http.StatusUnauthorized),
					Status:  http.StatusUnauthorized,
					Code:    httpx.CodeInvalidCredentials,
					Detail:  uniformAuthDetail,
					TraceID: httpx.TraceIDFromContext(r.Context()),
				})
				return
			}

			// Local callers authenticated by the install token act as the
			// install owner; any X-Hugo-Actor header on loopback or socket is
			// intentionally ignored.
			ctx := WithCaller(r.Context(), CallerIdentity{
				Transport: transport,
				IsOwner:   true,
				Actor:     "local-owner",
			})
			next.ServeHTTP(w, r.WithContext(ctx))
		})
	}
}

func extractPresentedToken(r *http.Request) string {
	if r == nil {
		return ""
	}
	if auth := strings.TrimSpace(r.Header.Get("Authorization")); auth != "" {
		scheme, rest, ok := strings.Cut(auth, " ")
		if ok && strings.EqualFold(strings.TrimSpace(scheme), "Bearer") {
			return strings.TrimSpace(rest)
		}
		// Malformed Authorization header fails closed without falling through.
		return ""
	}
	return strings.TrimSpace(r.Header.Get(HeaderInstallToken))
}
