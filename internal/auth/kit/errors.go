package kit

import (
	"encoding/json"
	"errors"
	"net/http"
	"strconv"
	"strings"

	"github.com/hugo-ai/hugo/internal/buildinfo"
	"github.com/hugo-ai/hugo/internal/httpx"
	"github.com/ttec-digital-humanify/ssokit/link"
	ssooidc "github.com/ttec-digital-humanify/ssokit/oidc"
	"github.com/ttec-digital-humanify/ssokit/provider"
	"github.com/ttec-digital-humanify/ssokit/scim"
)

const (
	// CodeInvalidState is the problem code for missing, expired, or replayed
	// OIDC browser state (docs/spec/AUTH-TENANCY.md §4).
	CodeInvalidState = "invalid_state"

	// ContentTypeSCIMJSON is the RFC 7644 media type for SCIM 2.0 responses.
	ContentTypeSCIMJSON = "application/scim+json"

	invalidCredentialsDetail = "invalid credentials"
)

// SCIMErrorBody is the RFC 7644 §3.12 error payload written for *scim.Error.
type SCIMErrorBody struct {
	Schemas  []string `json:"schemas"`
	Status   string   `json:"status"`
	SCIMType string   `json:"scimType,omitempty"`
	Detail   string   `json:"detail,omitempty"`
}

// MapSCIMError converts a *scim.Error into its HTTP status and RFC 7644 §3.12
// SCIM error body. ok is false when err does not unwrap to *scim.Error.
func MapSCIMError(err error) (status int, body SCIMErrorBody, ok bool) {
	if err == nil {
		return 0, SCIMErrorBody{}, false
	}
	var se *scim.Error
	if !errors.As(err, &se) || se == nil {
		return 0, SCIMErrorBody{}, false
	}
	status = se.Status
	if status < 100 || status > 599 {
		status = http.StatusInternalServerError
	}
	return status, SCIMErrorBody{
		Schemas:  []string{scim.SchemaError},
		Status:   strconv.Itoa(status),
		SCIMType: se.Type,
		Detail:   se.Detail,
	}, true
}

// MapError maps ssokit errors to RFC 9457 Problem responses per
// docs/spec/AUTH-TENANCY.md §4.
//
// Security invariant: ErrInvalidToken, ErrUnknownUser, ErrNoActiveAccount, and
// ErrBindRace all map to the exact same 401 invalid_credentials Problem body so
// callers cannot enumerate accounts or distinguish link refusal causes.
func MapError(err error) httpx.Problem {
	if err == nil {
		return httpx.Problem{
			Type:   httpx.DefaultProblemType,
			Title:  http.StatusText(http.StatusInternalServerError),
			Status: http.StatusInternalServerError,
			Code:   httpx.CodeInternal,
			Detail: "an internal error occurred",
		}
	}

	switch {
	case errors.Is(err, ssooidc.ErrInvalidToken),
		errors.Is(err, link.ErrUnknownUser),
		errors.Is(err, link.ErrNoActiveAccount),
		errors.Is(err, link.ErrBindRace):
		return httpx.Problem{
			Type:   httpx.DefaultProblemType,
			Title:  http.StatusText(http.StatusUnauthorized),
			Status: http.StatusUnauthorized,
			Code:   httpx.CodeInvalidCredentials,
			Detail: invalidCredentialsDetail,
		}

	case errors.Is(err, ssooidc.ErrBrowserState):
		return httpx.Problem{
			Type:   httpx.DefaultProblemType,
			Title:  http.StatusText(http.StatusUnauthorized),
			Status: http.StatusUnauthorized,
			Code:   CodeInvalidState,
			Detail: "invalid or expired authentication state",
		}

	case errors.Is(err, ssooidc.ErrReturnTo):
		return httpx.Problem{
			Type:    httpx.DefaultProblemType,
			Title:   http.StatusText(http.StatusUnprocessableEntity),
			Status:  http.StatusUnprocessableEntity,
			Code:    httpx.CodeValidationFailed,
			Detail:  "return_to is not in the provider redirect allowlist",
			Pointer: "/return_to",
		}

	case errors.Is(err, ssooidc.ErrProviderUnavailable):
		return httpx.Problem{
			Type:   httpx.DefaultProblemType,
			Title:  http.StatusText(http.StatusServiceUnavailable),
			Status: http.StatusServiceUnavailable,
			Code:   httpx.CodeUpstreamUnavailable,
			Detail: "identity provider unavailable",
		}
	}

	var fe *provider.FieldError
	if errors.As(err, &fe) && fe != nil {
		pointer := ""
		if field := strings.TrimSpace(fe.Field); field != "" {
			if strings.HasPrefix(field, "/") {
				pointer = field
			} else {
				pointer = "/" + field
			}
		}
		detail := strings.TrimSpace(fe.Message)
		if detail == "" {
			detail = "validation failed"
		}
		return httpx.Problem{
			Type:    httpx.DefaultProblemType,
			Title:   http.StatusText(http.StatusUnprocessableEntity),
			Status:  http.StatusUnprocessableEntity,
			Code:    httpx.CodeValidationFailed,
			Detail:  detail,
			Pointer: pointer,
		}
	}

	return httpx.Problem{
		Type:   httpx.DefaultProblemType,
		Title:  http.StatusText(http.StatusInternalServerError),
		Status: http.StatusInternalServerError,
		Code:   httpx.CodeInternal,
		Detail: "an internal error occurred",
	}
}

// WriteError writes err using the canonical AUTH-TENANCY.md §4 error format:
// *scim.Error as application/scim+json and all other errors as RFC 9457
// application/problem+json with trace_id propagation.
func WriteError(w http.ResponseWriter, r *http.Request, err error) {
	if w == nil {
		return
	}
	if status, scimBody, ok := MapSCIMError(err); ok {
		buildinfo.WriteHealthHeader(w)
		h := w.Header()
		h.Set("Content-Type", ContentTypeSCIMJSON)
		h.Set("X-Content-Type-Options", "nosniff")
		payload, mErr := json.Marshal(scimBody)
		if mErr != nil {
			const fallback = `{"schemas":["urn:ietf:params:scim:api:messages:2.0:Error"],"status":"500","detail":"internal server error"}` + "\n"
			w.WriteHeader(http.StatusInternalServerError)
			_, _ = w.Write([]byte(fallback))
			return
		}
		w.WriteHeader(status)
		_, _ = w.Write(append(payload, '\n'))
		return
	}

	p := MapError(err)
	if r != nil {
		if tid := httpx.TraceIDFromContext(r.Context()); tid != "" {
			p.TraceID = tid
		}
	}
	httpx.WriteProblem(w, p)
}
