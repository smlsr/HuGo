// Package api implements hugod's local HTTP API for bots, conversations,
// messages, and runs over SQLite repositories, the local event log, and the
// per-conversation agent run loop (docs/spec/DESIGN.md §5-§6, RUN-LOCALAPI).
package api

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"slices"
	"strings"
	"sync"
	"unicode"

	authzload "github.com/hugo-ai/hugo/internal/authz/load"
	"github.com/hugo-ai/hugo/internal/bot/app"
	"github.com/hugo-ai/hugo/internal/httpx"
	"github.com/hugo-ai/hugo/pkg/ports"
)

const (
	// DefaultAccountID is the default local tenant account used when hugod runs
	// unlinked or serves local socket/loopback callers (docs/spec/SEED.md).
	DefaultAccountID = "acme"

	// LocalOwnerActor is the canonical actor identifier for local install-owner
	// callers arriving over Unix socket or loopback listeners.
	LocalOwnerActor = "local-owner"

	// HeaderActor carries the cloud-authenticated actor identifier forwarded by
	// hugo-cloud over an authenticated yamux tunnel stream (DESIGN.md §6).
	HeaderActor = "X-Hugo-Actor"

	// HeaderScopes carries the space-separated (or comma-separated) granted
	// scopes forwarded by hugo-cloud over an authenticated yamux tunnel stream.
	HeaderScopes = "X-Hugo-Scopes"

	// HeaderAccount carries the optional tenant account identifier forwarded by
	// hugo-cloud over an authenticated yamux tunnel stream.
	HeaderAccount = "X-Hugo-Account"

	// HeaderLastEventID is the standard SSE resume header naming the last event
	// sequence number already received by the client.
	HeaderLastEventID = "Last-Event-ID"

	// HeaderRunID carries the newly enqueued run ULID on SendMessage responses.
	HeaderRunID = "X-Hugo-Run-Id"

	// HeaderMessageID carries the persisted user message ULID on SendMessage responses.
	HeaderMessageID = "X-Hugo-Message-Id"

	// LogEvent is the canonical structured log event name for RUN-LOCALAPI.
	LogEvent = "run.run_localapi"

	// ownerSubject is the Casbin policy subject bound to the local install owner.
	ownerSubject = "role:owner"

	uniformAuthDetail = "authentication required"
	maxHeaderValueLen = 256
)

var (
	// ErrUnauthenticated indicates that a request lacks a resolved caller identity.
	ErrUnauthenticated = errors.New("localapi: unauthenticated")
	// ErrForbidden indicates that the caller lacks permission for an operation.
	ErrForbidden = errors.New("localapi: forbidden")
)

type identityContextKey struct{}

// Authorizer evaluates a Casbin-style authorization tuple (sub, dom, obj, act).
type Authorizer interface {
	Can(ctx context.Context, sub, dom, obj, act string) (bool, error)
}

// Identity describes the resolved caller principal for a local API request.
type Identity struct {
	Actor     string
	AccountID string
	Transport app.TransportKind
	IsOwner   bool
	Scopes    []string
}

// WithIdentity attaches id to ctx.
func WithIdentity(ctx context.Context, id Identity) context.Context {
	if ctx == nil {
		ctx = context.Background()
	}
	cp := id
	if id.Scopes != nil {
		cp.Scopes = slices.Clone(id.Scopes)
	}
	return context.WithValue(ctx, identityContextKey{}, cp)
}

// IdentityFromContext retrieves the resolved Identity attached by IdentityMiddleware.
func IdentityFromContext(ctx context.Context) (Identity, bool) {
	if ctx == nil {
		return Identity{}, false
	}
	id, ok := ctx.Value(identityContextKey{}).(Identity)
	if !ok {
		return Identity{}, false
	}
	if id.Scopes != nil {
		id.Scopes = slices.Clone(id.Scopes)
	}
	return id, true
}

// WithTunnelTransport wraps next so incoming requests are tagged with
// app.TransportTunnel before identity resolution. Use this exclusively on
// handlers served over an Ed25519-authenticated yamux tunnel session.
func WithTunnelTransport(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		ctx := app.WithTransport(r.Context(), app.TransportTunnel)
		next.ServeHTTP(w, r.WithContext(ctx))
	})
}

// WithSocketTransport wraps next so incoming requests are tagged with
// app.TransportSocket.
func WithSocketTransport(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		ctx := app.WithTransport(r.Context(), app.TransportSocket)
		next.ServeHTTP(w, r.WithContext(ctx))
	})
}

// WithLoopbackTransport wraps next so incoming requests are tagged with
// app.TransportLoopback.
func WithLoopbackTransport(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		ctx := app.WithTransport(r.Context(), app.TransportLoopback)
		next.ServeHTTP(w, r.WithContext(ctx))
	})
}

// ParseScopes parses a space- or comma-delimited X-Hugo-Scopes header value
// into a deduplicated slice of normalized scope tokens.
func ParseScopes(raw string) []string {
	parts := strings.FieldsFunc(raw, func(r rune) bool {
		return unicode.IsSpace(r) || r == ','
	})
	if len(parts) == 0 {
		return nil
	}
	seen := make(map[string]struct{}, len(parts))
	out := make([]string, 0, len(parts))
	for _, p := range parts {
		tok := strings.ToLower(strings.TrimSpace(p))
		if tok == "" {
			continue
		}
		if _, dup := seen[tok]; dup {
			continue
		}
		seen[tok] = struct{}{}
		out = append(out, tok)
	}
	return out
}

// IdentityMiddleware resolves the request's caller Identity and tenant account:
//   - On app.TransportTunnel streams, X-Hugo-Actor (required), X-Hugo-Scopes,
//     and optional X-Hugo-Account are trusted and bound onto the request context.
//     Missing or malformed X-Hugo-Actor fails closed with HTTP 401.
//   - On local transports (app.TransportSocket and app.TransportLoopback), any
//     X-Hugo-Actor, X-Hugo-Scopes, or X-Hugo-Account headers are ignored and the
//     caller is always resolved as the install owner.
func IdentityMiddleware(defaultAccountID string, logger *slog.Logger) func(http.Handler) http.Handler {
	acctDefault := strings.TrimSpace(defaultAccountID)
	if acctDefault == "" {
		acctDefault = DefaultAccountID
	}
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			transport := app.TransportFromContext(r.Context())

			if transport != app.TransportTunnel {
				// Local callers (socket or loopback) are ALWAYS the install owner;
				// X-Hugo-Actor, X-Hugo-Scopes, and X-Hugo-Account headers are ignored.
				acct := acctDefault
				if existing, ok := ports.AccountFromContext(r.Context()); ok && strings.TrimSpace(existing) != "" {
					acct = strings.TrimSpace(existing)
				}
				ident := Identity{
					Actor:     LocalOwnerActor,
					AccountID: acct,
					Transport: transport,
					IsOwner:   true,
				}
				ctx := WithIdentity(r.Context(), ident)
				ctx = app.WithCaller(ctx, app.CallerIdentity{
					Transport: transport,
					IsOwner:   true,
					Actor:     LocalOwnerActor,
				})
				ctx = ports.WithAccount(ctx, acct)
				next.ServeHTTP(w, r.WithContext(ctx))
				return
			}

			actor := strings.TrimSpace(r.Header.Get(HeaderActor))
			if !isSafeHeaderToken(actor) {
				if logger != nil {
					logger.WarnContext(r.Context(), LogEvent,
						slog.String("account_id", ""),
						slog.String("bot_id", ""),
						slog.String("run_id", ""),
						slog.String("outcome", "tunnel_auth_refused"),
						slog.String("transport", string(transport)),
						slog.Int("status", http.StatusUnauthorized),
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

			acct := acctDefault
			if rawAcct := strings.TrimSpace(r.Header.Get(HeaderAccount)); rawAcct != "" {
				if !isSafeHeaderToken(rawAcct) {
					httpx.WriteProblem(w, httpx.Problem{
						Type:    httpx.DefaultProblemType,
						Title:   http.StatusText(http.StatusBadRequest),
						Status:  http.StatusBadRequest,
						Code:    httpx.CodeInvalidRequest,
						Detail:  "invalid account header",
						TraceID: httpx.TraceIDFromContext(r.Context()),
					})
					return
				}
				acct = rawAcct
			} else if existing, ok := ports.AccountFromContext(r.Context()); ok && strings.TrimSpace(existing) != "" {
				acct = strings.TrimSpace(existing)
			}

			scopes := ParseScopes(r.Header.Get(HeaderScopes))
			ident := Identity{
				Actor:     actor,
				AccountID: acct,
				Transport: app.TransportTunnel,
				IsOwner:   false,
				Scopes:    scopes,
			}
			ctx := WithIdentity(r.Context(), ident)
			ctx = app.WithCaller(ctx, app.CallerIdentity{
				Transport: app.TransportTunnel,
				IsOwner:   false,
				Actor:     actor,
				Scopes:    slices.Clone(scopes),
			})
			ctx = ports.WithAccount(ctx, acct)
			next.ServeHTTP(w, r.WithContext(ctx))
		})
	}
}

func isSafeHeaderToken(s string) bool {
	if s == "" || len(s) > maxHeaderValueLen {
		return false
	}
	for _, r := range s {
		if r < 0x21 || r == 0x7f {
			return false
		}
	}
	return true
}

// casbinPolicyDecision evaluates (sub, obj, act) against the embedded Casbin
// policy rows from config/casbin/policy.csv with deny-override semantics.
type casbinPolicyTable struct {
	allow map[casbinPolicyKey]struct{}
	deny  map[casbinPolicyKey]struct{}
}

type casbinPolicyKey struct {
	sub string
	obj string
	act string
}

var (
	defaultPolicyOnce  sync.Once
	defaultPolicyTable *casbinPolicyTable
	defaultPolicyErr   error
)

func loadDefaultCasbinPolicy() (*casbinPolicyTable, error) {
	defaultPolicyOnce.Do(func() {
		rows, err := authzload.ParseDefaultPolicy()
		if err != nil {
			defaultPolicyErr = err
			return
		}
		tbl := &casbinPolicyTable{
			allow: make(map[casbinPolicyKey]struct{}, len(rows)),
			deny:  make(map[casbinPolicyKey]struct{}),
		}
		for _, row := range rows {
			if row.Dom != "*" {
				continue
			}
			key := casbinPolicyKey{sub: row.Sub, obj: row.Obj, act: row.Act}
			if row.Eft == "deny" {
				tbl.deny[key] = struct{}{}
			} else if row.Eft == "allow" {
				tbl.allow[key] = struct{}{}
			}
		}
		defaultPolicyTable = tbl
	})
	return defaultPolicyTable, defaultPolicyErr
}

func (t *casbinPolicyTable) allowed(sub, obj, act string) bool {
	if t == nil {
		return false
	}
	key := casbinPolicyKey{sub: sub, obj: obj, act: act}
	if _, denied := t.deny[key]; denied {
		return false
	}
	_, ok := t.allow[key]
	return ok
}

func hasScope(scopes []string, obj, act string) bool {
	want := strings.ToLower(obj) + ":" + strings.ToLower(act)
	objWildcard := strings.ToLower(obj) + ":*"
	for _, sc := range scopes {
		if sc == want || sc == objWildcard || sc == "*:*" || sc == "*" {
			return true
		}
	}
	return false
}

// Authorize evaluates whether the resolved request Identity is permitted to
// perform (obj, act). No hand-written role checks are used:
//   - When an explicit Casbin ports.Authorizer is configured, its decision is
//     enforced directly (combined with forwarded tunnel scopes on tunnel calls).
//   - Local install-owner callers evaluate ownerSubject against the embedded
//     Casbin policy table (config/casbin/policy.csv).
//   - Tunnel callers must possess the forwarded `<obj>:<act>` scope in
//     X-Hugo-Scopes (failing closed when omitted).
func (s *Server) Authorize(ctx context.Context, obj, act string) (Identity, error) {
	ident, ok := IdentityFromContext(ctx)
	if !ok {
		return Identity{}, ErrUnauthenticated
	}

	if s.authorizer != nil {
		sub := ident.Actor
		if ident.IsOwner {
			sub = ownerSubject
		}
		ok, err := s.authorizer.Can(ctx, sub, ident.AccountID, obj, act)
		if err != nil {
			return ident, err
		}
		if !ok {
			return ident, ErrForbidden
		}
		if !ident.IsOwner && !hasScope(ident.Scopes, obj, act) {
			return ident, ErrForbidden
		}
		return ident, nil
	}

	if ident.IsOwner {
		tbl, err := loadDefaultCasbinPolicy()
		if err != nil {
			return ident, err
		}
		if !tbl.allowed(ownerSubject, obj, act) {
			return ident, ErrForbidden
		}
		return ident, nil
	}

	if !hasScope(ident.Scopes, obj, act) {
		return ident, ErrForbidden
	}
	return ident, nil
}

func (s *Server) authorizeRequest(w http.ResponseWriter, r *http.Request, obj, act, operation string) (Identity, bool) {
	ident, err := s.Authorize(r.Context(), obj, act)
	if err == nil {
		return ident, true
	}
	switch {
	case errors.Is(err, ErrUnauthenticated):
		s.logEvent(r.Context(), slog.LevelWarn, "", "", "", "unauthenticated", operation, http.StatusUnauthorized)
		w.Header().Set("WWW-Authenticate", `Bearer realm="hugod"`)
		httpx.WriteProblem(w, httpx.Problem{
			Type:    httpx.DefaultProblemType,
			Title:   http.StatusText(http.StatusUnauthorized),
			Status:  http.StatusUnauthorized,
			Code:    httpx.CodeInvalidCredentials,
			Detail:  uniformAuthDetail,
			TraceID: httpx.TraceIDFromContext(r.Context()),
		})
	case errors.Is(err, ErrForbidden):
		s.logEvent(r.Context(), slog.LevelWarn, ident.AccountID, "", "", "forbidden", operation, http.StatusForbidden)
		httpx.WriteProblem(w, httpx.Problem{
			Type:    httpx.DefaultProblemType,
			Title:   http.StatusText(http.StatusForbidden),
			Status:  http.StatusForbidden,
			Code:    httpx.CodeForbidden,
			Detail:  "insufficient permissions",
			TraceID: httpx.TraceIDFromContext(r.Context()),
		})
	default:
		s.logEvent(r.Context(), slog.LevelError, ident.AccountID, "", "", "authz_error", operation, http.StatusInternalServerError)
		httpx.FromError(w, r, err)
	}
	return Identity{}, false
}

func (s *Server) logEvent(ctx context.Context, level slog.Level, accountID, botID, runID, outcome, operation string, status int) {
	if s == nil || s.logger == nil {
		return
	}
	transport := string(app.TransportFromContext(ctx))
	s.logger.LogAttrs(ctx, level, LogEvent,
		slog.String("account_id", accountID),
		slog.String("bot_id", botID),
		slog.String("run_id", runID),
		slog.String("outcome", outcome),
		slog.String("operation", operation),
		slog.String("transport", transport),
		slog.Int("status", status),
	)
}
