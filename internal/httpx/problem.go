// Package httpx provides shared HTTP conventions for HUGO services:
// RFC 9457 application/problem+json error responses, request/trace ID
// propagation, panic recovery, version header stamping, request body size
// limits, token-bucket rate limiting, Idempotency-Key deduplication over
// ports.Repo, and opaque cursor pagination with RFC 8288 Link headers.
package httpx

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"net/http"
	"strconv"
	"strings"

	"github.com/hugo-ai/hugo/internal/buildinfo"
	"github.com/hugo-ai/hugo/pkg/ports"
	"github.com/hugo-ai/hugo/pkg/ports/engine"
)

const (
	// ContentTypeProblemJSON is the RFC 9457 media type for API error responses.
	ContentTypeProblemJSON = "application/problem+json"

	// ContentTypeJSON is the media type for JSON responses.
	ContentTypeJSON = "application/json"

	// DefaultProblemType is the default RFC 9457 problem type URI.
	DefaultProblemType = "about:blank"
)

// Stable machine-readable problem codes aligned with api/openapi/hugo.v1.yaml.
const (
	CodeInvalidRequest          = "invalid_request"
	CodeInvalidCredentials      = "invalid_credentials"
	CodeForbidden               = "forbidden"
	CodeAccountBlocked          = "account_blocked"
	CodeNotFound                = "not_found"
	CodeConflict                = "conflict"
	CodeValidationFailed        = "validation_failed"
	CodePayloadTooLarge         = "payload_too_large"
	CodeRateLimited             = "RATE_LIMITED"
	CodeInternal                = "internal"
	CodeBotOffline              = "bot_offline"
	CodeUpstreamUnavailable     = "upstream_unavailable"
	CodeInsufficientCredit      = "insufficient_credit"
	CodeIdempotencyKeyReuse     = "idempotency_key_reuse"
	CodeInvalidCursor           = "invalid_cursor"
	CodeInvalidLimit            = "invalid_limit"
	CodeBadSignature            = "bad_signature"
	CodeMethodNotAllowed        = "METHOD_NOT_ALLOWED"
	CodeGatewayTimeout          = "gateway_timeout"
	CodeRequestCanceled         = "request_canceled"
	CodeUnavailable             = "unavailable"
	CodePathEscape              = "path_escape"
	CodeComputerNotRunning      = "computer_not_running"
	CodeLeaseLost               = "lease_lost"
	CodeBoxKeyChanged           = "box_key_changed"
	CodeApprovalAlreadyAnswered = "approval_already_answered"
	CodePushTokenUnregistered   = "push_token_unregistered"
	CodeEngineAuthFailed        = "engine_auth_failed"
	CodeNoToolSupport           = "no_tool_support"
	CodeEngineDisabled          = "engine_disabled"
	CodeGone                    = "gone"
)

// Problem is the shared RFC 9457 error body matching components.schemas.Problem
// in api/openapi/hugo.v1.yaml.
type Problem struct {
	Type    string `json:"type"`
	Title   string `json:"title"`
	Status  int    `json:"status"`
	Code    string `json:"code"`
	Detail  string `json:"detail,omitempty"`
	Pointer string `json:"pointer,omitempty"`
	TraceID string `json:"trace_id,omitempty"`
}

// Error implements the error interface so Problem values can be returned from
// service/validation layers and mapped directly by FromError or Error.
func (p Problem) Error() string {
	if p.Detail != "" {
		return fmt.Sprintf("%s (%d): %s", p.Code, p.Status, p.Detail)
	}
	if p.Title != "" {
		return fmt.Sprintf("%s (%d): %s", p.Code, p.Status, p.Title)
	}
	return fmt.Sprintf("%s (%d)", p.Code, p.Status)
}

// PointerError is an optional interface implemented by field validation errors
// that identify a JSON pointer or query/header parameter location.
type PointerError interface {
	error
	Pointer() string
}

// FieldError is a validation error bound to a specific JSON pointer or
// parameter name. It wraps ports.ErrInvalidInput and implements PointerError.
type FieldError struct {
	Field   string
	Message string
}

// Error implements error.
func (e *FieldError) Error() string {
	if e == nil {
		return ports.ErrInvalidInput.Error()
	}
	if e.Message != "" {
		return e.Message
	}
	if e.Field != "" {
		return "invalid field " + e.Field
	}
	return "validation failed"
}

// Pointer returns the JSON pointer or field path associated with the error.
func (e *FieldError) Pointer() string {
	if e == nil {
		return ""
	}
	return e.Field
}

// Unwrap lets errors.Is(err, ports.ErrInvalidInput) succeed for FieldError.
func (e *FieldError) Unwrap() error {
	return ports.ErrInvalidInput
}

type traceIDProvider interface {
	TraceID() string
}

// WriteProblem writes p as an application/problem+json response to w, stamping
// X-Hugo-Version and X-Hugo-Commit headers via buildinfo.WriteHealthHeader.
func WriteProblem(w http.ResponseWriter, p Problem) {
	if w == nil {
		return
	}

	if p.Status < 100 || p.Status > 599 {
		p.Status = http.StatusInternalServerError
	}
	if p.Type == "" {
		p.Type = DefaultProblemType
	}
	if p.Code == "" {
		p.Code = defaultCodeForStatus(p.Status)
	}
	if p.Title == "" {
		p.Title = defaultTitleForStatus(p.Status)
	}
	if p.TraceID == "" {
		p.TraceID = traceIDFromWriter(w)
	}

	buildinfo.WriteHealthHeader(w)
	h := w.Header()
	h.Set("Content-Type", ContentTypeProblemJSON)
	h.Set("X-Content-Type-Options", "nosniff")

	body, err := json.Marshal(p)
	if err != nil {
		const fallback = "{\"type\":\"about:blank\",\"title\":\"Internal Server Error\",\"status\":500,\"code\":\"internal\"}\n"
		w.WriteHeader(http.StatusInternalServerError)
		_, _ = w.Write([]byte(fallback))
		return
	}
	w.WriteHeader(p.Status)
	_, _ = w.Write(append(body, '\n'))
}

// Error writes an application/problem+json response with the given status and
// code. If status is 0, status and code are inferred from err via MapError.
// If err wraps *http.MaxBytesError and status is 0 or 400, the response is
// upgraded to 413 payload_too_large. Raw internal error strings are never
// leaked in 5xx detail fields.
func Error(w http.ResponseWriter, status int, code string, err error) {
	ErrorWithTrace(w, "", status, code, err)
}

// ErrorContext writes an application/problem+json response like Error while
// propagating the trace or request ID from ctx into trace_id.
func ErrorContext(w http.ResponseWriter, ctx context.Context, status int, code string, err error) {
	ErrorWithTrace(w, TraceIDFromContext(ctx), status, code, err)
}

// ErrorWithTrace writes an application/problem+json response with an explicit
// traceID (falling back to any trace/request ID on w when traceID is empty).
func ErrorWithTrace(w http.ResponseWriter, traceID string, status int, code string, err error) {
	if w == nil {
		return
	}

	if IsBodyTooLarge(err) && (status == 0 || status == http.StatusBadRequest) {
		WriteProblem(w, Problem{
			Type:    DefaultProblemType,
			Title:   defaultTitleForStatus(http.StatusRequestEntityTooLarge),
			Status:  http.StatusRequestEntityTooLarge,
			Code:    CodePayloadTooLarge,
			Detail:  "request body exceeds maximum allowed size",
			TraceID: traceID,
		})
		return
	}

	if status == 0 {
		setRetryAfterFromError(w, err)
		p := MapError(err)
		if code != "" {
			p.Code = code
		}
		if traceID != "" {
			p.TraceID = traceID
		}
		WriteProblem(w, p)
		return
	}

	p := Problem{
		Type:    DefaultProblemType,
		Title:   defaultTitleForStatus(status),
		Status:  status,
		Code:    code,
		TraceID: traceID,
	}

	if err != nil {
		if status >= 500 {
			p.Detail = safeServerDetail(status, code)
		} else if existing, ok := extractProblem(err); ok {
			if existing.Detail != "" {
				p.Detail = existing.Detail
			}
			if existing.Pointer != "" {
				p.Pointer = existing.Pointer
			}
		} else {
			p.Detail = sanitizeClientDetail(err.Error())
			var pe PointerError
			if errors.As(err, &pe) {
				p.Pointer = pe.Pointer()
			}
		}
	}

	WriteProblem(w, p)
}

// FromError maps err to its canonical Problem via MapError, attaches trace_id
// from r (if non-nil), sets Retry-After when err carries a retry hint (such as
// *engine.RateLimitError), and writes the application/problem+json response to w.
func FromError(w http.ResponseWriter, r *http.Request, err error) {
	if w == nil {
		return
	}
	setRetryAfterFromError(w, err)
	p := MapError(err)
	if r != nil {
		if tid := TraceIDFromContext(r.Context()); tid != "" {
			p.TraceID = tid
		}
	}
	WriteProblem(w, p)
}

func setRetryAfterFromError(w http.ResponseWriter, err error) {
	if w == nil || err == nil {
		return
	}
	var rle *engine.RateLimitError
	if errors.As(err, &rle) && rle != nil && rle.RetryAfter > 0 {
		secs := int(math.Ceil(rle.RetryAfter.Seconds()))
		if secs < 1 {
			secs = 1
		}
		w.Header().Set(HeaderRetryAfter, strconv.Itoa(secs))
	}
}

// MapError translates ports sentinel errors, HTTP body limit errors, context
// errors, validation errors, and Problem errors into a canonical Problem.
// Unknown errors map to 500 internal with a generic detail message so raw
// database or system errors are never exposed to clients.
func MapError(err error) Problem {
	if err == nil {
		return Problem{
			Type:   DefaultProblemType,
			Title:  defaultTitleForStatus(http.StatusInternalServerError),
			Status: http.StatusInternalServerError,
			Code:   CodeInternal,
			Detail: safeServerDetail(http.StatusInternalServerError, CodeInternal),
		}
	}

	if p, ok := extractProblem(err); ok {
		if p.Type == "" {
			p.Type = DefaultProblemType
		}
		if p.Status < 100 || p.Status > 599 {
			p.Status = http.StatusInternalServerError
		}
		if p.Code == "" {
			p.Code = defaultCodeForStatus(p.Status)
		}
		if p.Title == "" {
			p.Title = defaultTitleForStatus(p.Status)
		}
		return p
	}

	if IsBodyTooLarge(err) {
		return Problem{
			Type:   DefaultProblemType,
			Title:  defaultTitleForStatus(http.StatusRequestEntityTooLarge),
			Status: http.StatusRequestEntityTooLarge,
			Code:   CodePayloadTooLarge,
			Detail: "request body exceeds maximum allowed size",
		}
	}

	switch {
	case errors.Is(err, ErrInvalidCursor):
		return Problem{
			Type:    DefaultProblemType,
			Title:   defaultTitleForStatus(http.StatusBadRequest),
			Status:  http.StatusBadRequest,
			Code:    CodeInvalidCursor,
			Detail:  "invalid pagination cursor",
			Pointer: "/query/cursor",
		}
	case errors.Is(err, ErrInvalidLimit):
		return Problem{
			Type:    DefaultProblemType,
			Title:   defaultTitleForStatus(http.StatusBadRequest),
			Status:  http.StatusBadRequest,
			Code:    CodeInvalidLimit,
			Detail:  "invalid pagination limit",
			Pointer: "/query/limit",
		}
	case errors.Is(err, ports.ErrNotFound):
		return Problem{
			Type:   DefaultProblemType,
			Title:  defaultTitleForStatus(http.StatusNotFound),
			Status: http.StatusNotFound,
			Code:   CodeNotFound,
			Detail: "resource not found",
		}
	case errors.Is(err, ports.ErrConflict):
		return Problem{
			Type:   DefaultProblemType,
			Title:  defaultTitleForStatus(http.StatusConflict),
			Status: http.StatusConflict,
			Code:   CodeConflict,
			Detail: "resource conflict",
		}
	case errors.Is(err, ports.ErrInsufficientBalance):
		return Problem{
			Type:   DefaultProblemType,
			Title:  defaultTitleForStatus(http.StatusPaymentRequired),
			Status: http.StatusPaymentRequired,
			Code:   CodeInsufficientCredit,
			Detail: "insufficient credit balance",
		}
	case errors.Is(err, ports.ErrInvalidInput):
		p := Problem{
			Type:   DefaultProblemType,
			Title:  defaultTitleForStatus(http.StatusUnprocessableEntity),
			Status: http.StatusUnprocessableEntity,
			Code:   CodeValidationFailed,
			Detail: sanitizeClientDetail(err.Error()),
		}
		var pe PointerError
		if errors.As(err, &pe) {
			p.Pointer = pe.Pointer()
		}
		return p
	case errors.Is(err, ports.ErrMissingAccount):
		return Problem{
			Type:   DefaultProblemType,
			Title:  defaultTitleForStatus(http.StatusUnauthorized),
			Status: http.StatusUnauthorized,
			Code:   CodeInvalidCredentials,
			Detail: "authentication required",
		}
	case errors.Is(err, ports.ErrBadSignature):
		return Problem{
			Type:   DefaultProblemType,
			Title:  defaultTitleForStatus(http.StatusUnauthorized),
			Status: http.StatusUnauthorized,
			Code:   CodeBadSignature,
			Detail: "invalid signature",
		}
	case errors.Is(err, ports.ErrBotOffline):
		return Problem{
			Type:   DefaultProblemType,
			Title:  defaultTitleForStatus(http.StatusServiceUnavailable),
			Status: http.StatusServiceUnavailable,
			Code:   CodeBotOffline,
			Detail: "bot is currently offline",
		}
	case errors.Is(err, ports.ErrUpstreamUnavailable):
		return Problem{
			Type:   DefaultProblemType,
			Title:  defaultTitleForStatus(http.StatusBadGateway),
			Status: http.StatusBadGateway,
			Code:   CodeUpstreamUnavailable,
			Detail: "upstream service unavailable",
		}
	case errors.Is(err, ports.ErrMCPSessionClosed):
		return Problem{
			Type:   DefaultProblemType,
			Title:  defaultTitleForStatus(http.StatusServiceUnavailable),
			Status: http.StatusServiceUnavailable,
			Code:   CodeUnavailable,
			Detail: "service unavailable",
		}
	case errors.Is(err, ports.ErrUnknownTool):
		return Problem{
			Type:   DefaultProblemType,
			Title:  defaultTitleForStatus(http.StatusNotFound),
			Status: http.StatusNotFound,
			Code:   CodeNotFound,
			Detail: "unknown tool",
		}
	case errors.Is(err, ports.ErrUnknownResource):
		return Problem{
			Type:   DefaultProblemType,
			Title:  defaultTitleForStatus(http.StatusNotFound),
			Status: http.StatusNotFound,
			Code:   CodeNotFound,
			Detail: "unknown resource",
		}
	case errors.Is(err, ports.ErrUnknownCommand):
		return Problem{
			Type:   DefaultProblemType,
			Title:  defaultTitleForStatus(http.StatusUnprocessableEntity),
			Status: http.StatusUnprocessableEntity,
			Code:   CodeValidationFailed,
			Detail: "unknown command",
		}
	case errors.Is(err, ports.ErrPathEscape):
		return Problem{
			Type:   DefaultProblemType,
			Title:  defaultTitleForStatus(http.StatusBadRequest),
			Status: http.StatusBadRequest,
			Code:   CodePathEscape,
			Detail: "path escapes allowed home directory",
		}
	case errors.Is(err, ports.ErrComputerNotFound):
		return Problem{
			Type:   DefaultProblemType,
			Title:  defaultTitleForStatus(http.StatusNotFound),
			Status: http.StatusNotFound,
			Code:   CodeNotFound,
			Detail: "computer not found",
		}
	case errors.Is(err, ports.ErrComputerNotRunning):
		return Problem{
			Type:   DefaultProblemType,
			Title:  defaultTitleForStatus(http.StatusConflict),
			Status: http.StatusConflict,
			Code:   CodeComputerNotRunning,
			Detail: "computer is not running",
		}
	case errors.Is(err, ports.ErrProviderUnavailable):
		return Problem{
			Type:   DefaultProblemType,
			Title:  defaultTitleForStatus(http.StatusServiceUnavailable),
			Status: http.StatusServiceUnavailable,
			Code:   CodeUpstreamUnavailable,
			Detail: "computer provider unavailable",
		}
	case errors.Is(err, ports.ErrProviderRateLimited):
		return Problem{
			Type:   DefaultProblemType,
			Title:  defaultTitleForStatus(http.StatusTooManyRequests),
			Status: http.StatusTooManyRequests,
			Code:   CodeRateLimited,
			Detail: "computer provider rate limited",
		}
	case errors.Is(err, ports.ErrBoxLeaseLost):
		return Problem{
			Type:   DefaultProblemType,
			Title:  defaultTitleForStatus(http.StatusConflict),
			Status: http.StatusConflict,
			Code:   CodeLeaseLost,
			Detail: "box control lease lost",
		}
	case errors.Is(err, ports.ErrBoxForbidden):
		return Problem{
			Type:   DefaultProblemType,
			Title:  defaultTitleForStatus(http.StatusForbidden),
			Status: http.StatusForbidden,
			Code:   CodeForbidden,
			Detail: "box capability forbidden",
		}
	case errors.Is(err, ports.ErrBoxKeyChanged):
		return Problem{
			Type:   DefaultProblemType,
			Title:  defaultTitleForStatus(http.StatusConflict),
			Status: http.StatusConflict,
			Code:   CodeBoxKeyChanged,
			Detail: "box identity key changed",
		}
	case errors.Is(err, ports.ErrBoxFileNotFound):
		return Problem{
			Type:   DefaultProblemType,
			Title:  defaultTitleForStatus(http.StatusNotFound),
			Status: http.StatusNotFound,
			Code:   CodeNotFound,
			Detail: "file not found",
		}
	case errors.Is(err, ports.ErrBoxFileTooLarge):
		return Problem{
			Type:   DefaultProblemType,
			Title:  defaultTitleForStatus(http.StatusRequestEntityTooLarge),
			Status: http.StatusRequestEntityTooLarge,
			Code:   CodePayloadTooLarge,
			Detail: "file exceeds maximum allowed size",
		}
	case errors.Is(err, ports.ErrBoxDirNotEmpty):
		return Problem{
			Type:   DefaultProblemType,
			Title:  defaultTitleForStatus(http.StatusConflict),
			Status: http.StatusConflict,
			Code:   CodeConflict,
			Detail: "directory is not empty",
		}
	case errors.Is(err, ports.ErrBoxIsDir):
		return Problem{
			Type:   DefaultProblemType,
			Title:  defaultTitleForStatus(http.StatusUnprocessableEntity),
			Status: http.StatusUnprocessableEntity,
			Code:   CodeValidationFailed,
			Detail: "path is a directory",
		}
	case errors.Is(err, ports.ErrBoxNotDir):
		return Problem{
			Type:   DefaultProblemType,
			Title:  defaultTitleForStatus(http.StatusUnprocessableEntity),
			Status: http.StatusUnprocessableEntity,
			Code:   CodeValidationFailed,
			Detail: "ancestor path is not a directory",
		}
	case errors.Is(err, ports.ErrApprovalNotFound):
		return Problem{
			Type:   DefaultProblemType,
			Title:  defaultTitleForStatus(http.StatusNotFound),
			Status: http.StatusNotFound,
			Code:   CodeNotFound,
			Detail: "approval not found",
		}
	case errors.Is(err, ports.ErrApprovalAlreadyAnswered):
		return Problem{
			Type:   DefaultProblemType,
			Title:  defaultTitleForStatus(http.StatusConflict),
			Status: http.StatusConflict,
			Code:   CodeApprovalAlreadyAnswered,
			Detail: "approval has already been answered",
		}
	case errors.Is(err, ports.ErrApprovalDuplicateID):
		return Problem{
			Type:   DefaultProblemType,
			Title:  defaultTitleForStatus(http.StatusConflict),
			Status: http.StatusConflict,
			Code:   CodeConflict,
			Detail: "approval id is already pending",
		}
	case errors.Is(err, ports.ErrPushTokenUnregistered):
		return Problem{
			Type:   DefaultProblemType,
			Title:  defaultTitleForStatus(http.StatusGone),
			Status: http.StatusGone,
			Code:   CodePushTokenUnregistered,
			Detail: "push token is unregistered",
		}
	case errors.Is(err, engine.ErrAuth):
		return Problem{
			Type:   DefaultProblemType,
			Title:  defaultTitleForStatus(http.StatusBadGateway),
			Status: http.StatusBadGateway,
			Code:   CodeEngineAuthFailed,
			Detail: "model provider authentication failed",
		}
	case errors.Is(err, engine.ErrRateLimited):
		return Problem{
			Type:   DefaultProblemType,
			Title:  defaultTitleForStatus(http.StatusTooManyRequests),
			Status: http.StatusTooManyRequests,
			Code:   CodeRateLimited,
			Detail: "model provider rate limited",
		}
	case errors.Is(err, engine.ErrNoToolSupport):
		return Problem{
			Type:   DefaultProblemType,
			Title:  defaultTitleForStatus(http.StatusUnprocessableEntity),
			Status: http.StatusUnprocessableEntity,
			Code:   CodeNoToolSupport,
			Detail: "selected model does not support tool calls",
		}
	case errors.Is(err, engine.ErrNoCredit):
		return Problem{
			Type:   DefaultProblemType,
			Title:  defaultTitleForStatus(http.StatusPaymentRequired),
			Status: http.StatusPaymentRequired,
			Code:   CodeInsufficientCredit,
			Detail: "insufficient credit balance",
		}
	case errors.Is(err, engine.ErrDisabled):
		return Problem{
			Type:   DefaultProblemType,
			Title:  defaultTitleForStatus(http.StatusServiceUnavailable),
			Status: http.StatusServiceUnavailable,
			Code:   CodeEngineDisabled,
			Detail: "model driver is disabled",
		}
	case errors.Is(err, context.DeadlineExceeded):
		return Problem{
			Type:   DefaultProblemType,
			Title:  defaultTitleForStatus(http.StatusGatewayTimeout),
			Status: http.StatusGatewayTimeout,
			Code:   CodeGatewayTimeout,
			Detail: "request timed out",
		}
	case errors.Is(err, context.Canceled):
		return Problem{
			Type:   DefaultProblemType,
			Title:  defaultTitleForStatus(http.StatusRequestTimeout),
			Status: http.StatusRequestTimeout,
			Code:   CodeRequestCanceled,
			Detail: "request canceled",
		}
	}

	var pe PointerError
	if errors.As(err, &pe) {
		return Problem{
			Type:    DefaultProblemType,
			Title:   defaultTitleForStatus(http.StatusUnprocessableEntity),
			Status:  http.StatusUnprocessableEntity,
			Code:    CodeValidationFailed,
			Detail:  sanitizeClientDetail(pe.Error()),
			Pointer: pe.Pointer(),
		}
	}

	return Problem{
		Type:   DefaultProblemType,
		Title:  defaultTitleForStatus(http.StatusInternalServerError),
		Status: http.StatusInternalServerError,
		Code:   CodeInternal,
		Detail: safeServerDetail(http.StatusInternalServerError, CodeInternal),
	}
}

// WriteJSON encodes v as JSON, stamps X-Hugo-Version and X-Hugo-Commit headers,
// and writes status and body to w.
func WriteJSON(w http.ResponseWriter, status int, v any) error {
	if w == nil {
		return nil
	}
	body, err := json.Marshal(v)
	if err != nil {
		return err
	}
	buildinfo.WriteHealthHeader(w)
	w.Header().Set("Content-Type", ContentTypeJSON)
	w.WriteHeader(status)
	_, err = w.Write(append(body, '\n'))
	return err
}

// ProblemProvider is optionally implemented by domain sentinel errors that
// declare their canonical RFC 9457 Problem response so httpx.MapError /
// httpx.FromError map them directly without per-handler boilerplate.
type ProblemProvider interface {
	ToProblem() Problem
}

func extractProblem(err error) (Problem, bool) {
	var ptr *Problem
	if errors.As(err, &ptr) && ptr != nil {
		return *ptr, true
	}
	var val Problem
	if errors.As(err, &val) {
		return val, true
	}
	var pp ProblemProvider
	if errors.As(err, &pp) && pp != nil {
		return pp.ToProblem(), true
	}
	return Problem{}, false
}

func traceIDFromWriter(w http.ResponseWriter) string {
	for cur := w; cur != nil; {
		if tp, ok := cur.(traceIDProvider); ok {
			if tid := tp.TraceID(); tid != "" {
				return tid
			}
		}
		if u, ok := cur.(interface{ Unwrap() http.ResponseWriter }); ok {
			next := u.Unwrap()
			if next == cur {
				break
			}
			cur = next
			continue
		}
		break
	}
	return strings.TrimSpace(w.Header().Get(HeaderRequestID))
}

func sanitizeClientDetail(s string) string {
	s = strings.TrimSpace(s)
	if len(s) > 512 {
		return s[:512]
	}
	return s
}

func safeServerDetail(status int, code string) string {
	switch code {
	case CodeBotOffline:
		return "bot is currently offline"
	case CodeUpstreamUnavailable:
		return "upstream service unavailable"
	case CodeGatewayTimeout:
		return "request timed out"
	}
	switch status {
	case http.StatusBadGateway:
		return "upstream service unavailable"
	case http.StatusServiceUnavailable:
		return "service unavailable"
	case http.StatusGatewayTimeout:
		return "request timed out"
	default:
		return "an internal error occurred"
	}
}

func defaultTitleForStatus(status int) string {
	if t := http.StatusText(status); t != "" {
		return t
	}
	return "Error"
}

func defaultCodeForStatus(status int) string {
	switch status {
	case http.StatusBadRequest:
		return CodeInvalidRequest
	case http.StatusUnauthorized:
		return CodeInvalidCredentials
	case http.StatusPaymentRequired:
		return CodeInsufficientCredit
	case http.StatusForbidden:
		return CodeForbidden
	case http.StatusNotFound:
		return CodeNotFound
	case http.StatusMethodNotAllowed:
		return CodeMethodNotAllowed
	case http.StatusRequestTimeout:
		return CodeRequestCanceled
	case http.StatusConflict:
		return CodeConflict
	case http.StatusGone:
		return CodeGone
	case http.StatusRequestEntityTooLarge:
		return CodePayloadTooLarge
	case http.StatusUnprocessableEntity:
		return CodeValidationFailed
	case http.StatusTooManyRequests:
		return CodeRateLimited
	case http.StatusBadGateway:
		return CodeUpstreamUnavailable
	case http.StatusServiceUnavailable:
		return CodeUnavailable
	case http.StatusGatewayTimeout:
		return CodeGatewayTimeout
	default:
		return CodeInternal
	}
}
