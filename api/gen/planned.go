package gen

import (
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"sync"

	"github.com/getkin/kin-openapi/openapi3"
	"github.com/go-chi/chi/v5"
)

const (
	// ProblemContentType is the RFC 9457 media type returned for API errors.
	ProblemContentType = "application/problem+json"
	// CodeNotImplemented is the stable problem+json error code for planned operations.
	CodeNotImplemented = "not_implemented"
	// CodeInvalidRequest is the stable problem+json error code for request binding/decode errors.
	CodeInvalidRequest = "invalid_request"
	// CodeInternalError is the stable problem+json error code for unexpected server errors.
	CodeInternalError = "internal_error"
	// StatusPlanned is the OpenAPI x-status value marking operations not yet implemented.
	StatusPlanned = "planned"
)

// OperationKey uniquely identifies an HTTP operation by uppercase method and OpenAPI path template.
type OperationKey struct {
	Method string
	Path   string
}

// PlannedOperation describes an OpenAPI operation's implementation status and owning ticket.
type PlannedOperation struct {
	OperationID string
	Method      string
	Path        string
	Status      string
	Ticket      string
}

// plannedProblem embeds the generated OpenAPI Problem schema with RFC 9457 extension
// fields identifying the planned operation and its owning ticket.
type plannedProblem struct {
	Problem
	OperationID string `json:"operation_id,omitempty"`
	Ticket      string `json:"x-ticket,omitempty"`
}

var (
	defaultOpsOnce sync.Once
	defaultAllOps  map[OperationKey]PlannedOperation
	defaultOpsErr  error
)

func loadDefaultOperations() (map[OperationKey]PlannedOperation, error) {
	defaultOpsOnce.Do(func() {
		spec, err := GetSpec()
		if err != nil {
			defaultOpsErr = fmt.Errorf("load embedded openapi spec: %w", err)
			return
		}
		defaultAllOps = OperationsFromSpec(spec)
	})
	return defaultAllOps, defaultOpsErr
}

// OperationsFromSpec extracts operation metadata (x-status and x-ticket) from a parsed OpenAPI document.
func OperationsFromSpec(spec *openapi3.T) map[OperationKey]PlannedOperation {
	ops := make(map[OperationKey]PlannedOperation)
	if spec == nil || spec.Paths == nil {
		return ops
	}
	for pathTemplate, pathItem := range spec.Paths.Map() {
		if pathItem == nil {
			continue
		}
		for method, op := range pathItem.Operations() {
			if op == nil {
				continue
			}
			m := strings.ToUpper(method)
			ops[OperationKey{Method: m, Path: pathTemplate}] = PlannedOperation{
				OperationID: op.OperationID,
				Method:      m,
				Path:        pathTemplate,
				Status:      extensionString(op.Extensions, "x-status"),
				Ticket:      extensionString(op.Extensions, "x-ticket"),
			}
		}
	}
	return ops
}

// PlannedOperationsFromSpec returns only operations marked x-status: planned from spec.
func PlannedOperationsFromSpec(spec *openapi3.T) map[OperationKey]PlannedOperation {
	all := OperationsFromSpec(spec)
	planned := make(map[OperationKey]PlannedOperation, len(all))
	for k, op := range all {
		if op.Status == StatusPlanned {
			planned[k] = op
		}
	}
	return planned
}

// AllOperations returns metadata for every operation defined in the embedded OpenAPI specification.
func AllOperations() (map[OperationKey]PlannedOperation, error) {
	ops, err := loadDefaultOperations()
	if err != nil {
		return nil, err
	}
	out := make(map[OperationKey]PlannedOperation, len(ops))
	for k, v := range ops {
		out[k] = v
	}
	return out, nil
}

// PlannedOperations returns every operation in the embedded OpenAPI specification marked x-status: planned.
func PlannedOperations() (map[OperationKey]PlannedOperation, error) {
	ops, err := loadDefaultOperations()
	if err != nil {
		return nil, err
	}
	out := make(map[OperationKey]PlannedOperation, len(ops))
	for k, v := range ops {
		if v.Status == StatusPlanned {
			out[k] = v
		}
	}
	return out, nil
}

type plannedConfig struct {
	baseURL              string
	middlewares          []MiddlewareFunc
	errorHandler         func(w http.ResponseWriter, r *http.Request, err error)
	responseErrorHandler func(w http.ResponseWriter, r *http.Request, err error)
	spec                 *openapi3.T
	strictServer         StrictServerInterface
	strictMW             []StrictMiddlewareFunc
}

// PlannedOption configures NewPlannedRouter and MountPlanned.
type PlannedOption func(*plannedConfig)

// WithPlannedBaseURL sets the BaseURL prefix passed to HandlerWithOptions.
func WithPlannedBaseURL(baseURL string) PlannedOption {
	return func(c *plannedConfig) {
		c.baseURL = baseURL
	}
}

// WithPlannedMiddlewares appends Chi middlewares mounted on the planned subrouter in standard
// Chi registration order before PlannedMiddleware and generated parameter binding.
func WithPlannedMiddlewares(middlewares ...MiddlewareFunc) PlannedOption {
	return func(c *plannedConfig) {
		c.middlewares = append(c.middlewares, middlewares...)
	}
}

// WithPlannedErrorHandler overrides the request binding/decode error handler on ChiServerOptions
// and StrictHTTPServerOptions.
func WithPlannedErrorHandler(fn func(w http.ResponseWriter, r *http.Request, err error)) PlannedOption {
	return func(c *plannedConfig) {
		c.errorHandler = fn
	}
}

// WithPlannedResponseErrorHandler overrides the strict server ResponseErrorHandlerFunc used when
// a StrictServerInterface handler returns an unexpected error.
func WithPlannedResponseErrorHandler(fn func(w http.ResponseWriter, r *http.Request, err error)) PlannedOption {
	return func(c *plannedConfig) {
		c.responseErrorHandler = fn
	}
}

// WithPlannedSpec supplies a custom parsed OpenAPI specification instead of the embedded spec.
func WithPlannedSpec(spec *openapi3.T) PlannedOption {
	return func(c *plannedConfig) {
		c.spec = spec
	}
}

// WithPlannedStrictServer mounts a StrictServerInterface via NewStrictHandlerWithOptions
// configured with RFC 9457 application/problem+json request and response error handlers.
func WithPlannedStrictServer(ssi StrictServerInterface, middlewares ...StrictMiddlewareFunc) PlannedOption {
	return func(c *plannedConfig) {
		c.strictServer = ssi
		c.strictMW = append(c.strictMW, middlewares...)
	}
}

// NewPlannedRouter returns a Chi router mounting the generated OpenAPI interface where
// every operation marked x-status: planned answers HTTP 501 problem+json `not_implemented`.
func NewPlannedRouter(opts ...PlannedOption) chi.Router {
	r := chi.NewRouter()
	MountPlanned(r, nil, opts...)
	return r
}

// MountPlanned mounts si onto r via HandlerWithOptions and intercepts operations marked
// x-status: planned with HTTP 501 problem+json `not_implemented` responses.
// If si is nil (and WithPlannedStrictServer is not set), it mounts the generated Unimplemented server.
func MountPlanned(r chi.Router, si ServerInterface, opts ...PlannedOption) http.Handler {
	cfg := plannedConfig{
		errorHandler:         WriteInvalidRequest,
		responseErrorHandler: WriteInternalError,
	}
	for _, opt := range opts {
		if opt != nil {
			opt(&cfg)
		}
	}

	if si == nil {
		if cfg.strictServer != nil {
			si = NewStrictHandlerWithOptions(cfg.strictServer, cfg.strictMW, StrictHTTPServerOptions{
				RequestErrorHandlerFunc:  cfg.errorHandler,
				ResponseErrorHandlerFunc: cfg.responseErrorHandler,
			})
		} else {
			si = Unimplemented{}
		}
	}

	var planned map[OperationKey]PlannedOperation
	if cfg.spec != nil {
		planned = PlannedOperationsFromSpec(cfg.spec)
	} else {
		var err error
		planned, err = PlannedOperations()
		if err != nil {
			panic(err)
		}
	}

	if r == nil {
		r = chi.NewRouter()
	}

	// Mount user middlewares and PlannedMiddleware on a Chi inline group before HandlerWithOptions
	// so middlewares run in standard Chi registration order (mw1 -> mw2 -> PlannedMiddleware ->
	// parameter binding -> handler), ensuring auth/context middlewares cannot be bypassed by
	// malformed query/header/cookie parameters.
	r.Group(func(sub chi.Router) {
		for _, mw := range cfg.middlewares {
			if mw != nil {
				sub.Use(mw)
			}
		}
		sub.Use(PlannedMiddleware(planned, cfg.baseURL))

		HandlerWithOptions(si, ChiServerOptions{
			BaseURL:          cfg.baseURL,
			BaseRouter:       sub,
			ErrorHandlerFunc: cfg.errorHandler,
		})
	})

	return r
}

// PlannedMiddleware returns a Chi handler middleware that responds with HTTP 501
// application/problem+json `not_implemented` for any matched route in planned.
func PlannedMiddleware(planned map[OperationKey]PlannedOperation, baseURL string) MiddlewareFunc {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if op, ok := lookupPlanned(planned, r, baseURL); ok {
				WriteNotImplemented(w, r, op)
				return
			}
			next.ServeHTTP(w, r)
		})
	}
}

// WriteNotImplemented writes an RFC 9457 501 problem+json response with code `not_implemented`
// and the planned operation's owning x-ticket.
func WriteNotImplemented(w http.ResponseWriter, _ *http.Request, op PlannedOperation) {
	detail := "operation is planned and not yet implemented"
	switch {
	case op.OperationID != "" && op.Ticket != "":
		detail = fmt.Sprintf("operation %s is planned (x-ticket: %s)", op.OperationID, op.Ticket)
	case op.OperationID != "":
		detail = fmt.Sprintf("operation %s is planned", op.OperationID)
	case op.Ticket != "":
		detail = fmt.Sprintf("operation is planned (x-ticket: %s)", op.Ticket)
	}

	body := plannedProblem{
		Problem: Problem{
			Type:   "about:blank",
			Title:  http.StatusText(http.StatusNotImplemented),
			Status: http.StatusNotImplemented,
			Code:   CodeNotImplemented,
			Detail: &detail,
		},
		OperationID: op.OperationID,
		Ticket:      op.Ticket,
	}

	w.Header().Set("Content-Type", ProblemContentType)
	if op.Ticket != "" {
		w.Header().Set("X-Ticket", op.Ticket)
	}
	w.WriteHeader(http.StatusNotImplemented)
	_ = json.NewEncoder(w).Encode(body)
}

// WriteInvalidRequest writes an RFC 9457 400 problem+json response for parameter-binding or decode errors.
func WriteInvalidRequest(w http.ResponseWriter, _ *http.Request, err error) {
	var detail *string
	if err != nil {
		msg := err.Error()
		detail = &msg
	}
	body := Problem{
		Type:   "about:blank",
		Title:  http.StatusText(http.StatusBadRequest),
		Status: http.StatusBadRequest,
		Code:   CodeInvalidRequest,
		Detail: detail,
	}
	w.Header().Set("Content-Type", ProblemContentType)
	w.WriteHeader(http.StatusBadRequest)
	_ = json.NewEncoder(w).Encode(body)
}

// WriteInternalError writes an RFC 9457 500 problem+json response for unexpected handler errors
// without exposing raw internal error details.
func WriteInternalError(w http.ResponseWriter, _ *http.Request, _ error) {
	detail := "an unexpected internal error occurred"
	body := Problem{
		Type:   "about:blank",
		Title:  http.StatusText(http.StatusInternalServerError),
		Status: http.StatusInternalServerError,
		Code:   CodeInternalError,
		Detail: &detail,
	}
	w.Header().Set("Content-Type", ProblemContentType)
	w.WriteHeader(http.StatusInternalServerError)
	_ = json.NewEncoder(w).Encode(body)
}

func lookupPlanned(planned map[OperationKey]PlannedOperation, r *http.Request, baseURL string) (PlannedOperation, bool) {
	method := strings.ToUpper(r.Method)
	if rctx := chi.RouteContext(r.Context()); rctx != nil {
		if pat := normalizeRoutePattern(rctx.RoutePattern(), baseURL); pat != "" {
			if op, ok := planned[OperationKey{Method: method, Path: pat}]; ok {
				return op, true
			}
		}
		for i := len(rctx.RoutePatterns) - 1; i >= 0; i-- {
			pat := normalizeRoutePattern(rctx.RoutePatterns[i], baseURL)
			if pat == "" {
				continue
			}
			if op, ok := planned[OperationKey{Method: method, Path: pat}]; ok {
				return op, true
			}
		}
	}
	if op, ok := planned[OperationKey{Method: method, Path: normalizeRoutePattern(r.URL.Path, baseURL)}]; ok {
		return op, true
	}
	return PlannedOperation{}, false
}

func normalizeRoutePattern(pat, baseURL string) string {
	if pat == "" {
		return ""
	}
	if baseURL != "" {
		prefix := strings.TrimRight(baseURL, "/")
		if strings.HasPrefix(pat, prefix+"/") {
			pat = strings.TrimPrefix(pat, prefix)
		}
	}
	return pat
}

func extensionString(ext map[string]any, key string) string {
	if ext == nil {
		return ""
	}
	v, ok := ext[key]
	if !ok || v == nil {
		return ""
	}
	switch s := v.(type) {
	case string:
		return s
	case json.RawMessage:
		var out string
		if err := json.Unmarshal(s, &out); err == nil {
			return out
		}
		return strings.Trim(string(s), `"`)
	default:
		return fmt.Sprint(s)
	}
}
