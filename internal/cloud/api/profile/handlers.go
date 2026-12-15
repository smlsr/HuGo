// Package profile implements HUGO's Cloud API and hugod local handlers for the
// 5 self-service user profile, linked auth methods, and active token operations
// defined in api/openapi/paths/me.yaml (ticket CAP-USER-PROFILE / CR-017):
//
//   - getMyProfile       GET    /api/v1/me/profile
//   - updateMyProfile    PATCH  /api/v1/me/profile
//   - listMyAuthMethods  GET    /api/v1/me/auth-methods
//   - listMyTokens       GET    /api/v1/me/tokens
//   - revokeMyToken      DELETE /api/v1/me/tokens/{tokenId}
//
// Security invariants:
//   - Canonical login `email` is read-only; attempting to modify `email` returns
//     422 validation_failed with JSON pointer `/email`.
//   - Every operation authorizes via Casbin (`self:read` / `self:write`), with
//     zero role checks in code.
//   - Cross-user and cross-tenant token revocations return 404 not_found.
//   - Raw token secrets, refresh hashes, OIDC client secrets, and e-mails on
//     auth refusal are never returned or logged.
package profile

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	openapi_types "github.com/oapi-codegen/runtime/types"
	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/trace"

	"github.com/hugo-ai/hugo/api/gen"
	authzenforcer "github.com/hugo-ai/hugo/internal/authz/enforcer"
	"github.com/hugo-ai/hugo/internal/buildinfo"
	"github.com/hugo-ai/hugo/internal/cloud/app"
	"github.com/hugo-ai/hugo/internal/httpx"
	corestore "github.com/hugo-ai/hugo/internal/store/core"
	profilestore "github.com/hugo-ai/hugo/internal/store/profile"
	"github.com/hugo-ai/hugo/pkg/ports"
)

const (
	// AuthzObj is the Casbin object for self-profile and session operations.
	AuthzObj = "self"
	// AuthzActRead is the Casbin read action for self operations.
	AuthzActRead = "read"
	// AuthzActWrite is the Casbin write action for self operations.
	AuthzActWrite = "write"

	logEventName = "api.cap_user_profile"
	tracerName   = "hugo/internal/cloud/api/profile"

	maxProfilePatchBytes = 64 * 1024
	maxDisplayNameLen    = 120
	maxAvatarURLLen      = 2048
	maxLocaleLen         = 32
	maxTimezoneLen       = 64
	maxBioLen            = 500
	maxJobTitleLen       = 120
)

var (
	localePattern     = regexp.MustCompile(`^[A-Za-z]{2,3}(-[A-Za-z0-9]{2,8})*$`)
	quietHoursPattern = regexp.MustCompile(`^([01][0-9]|2[0-3]):[0-5][0-9]$`)
)

// Store is the persistence contract required by Handler.
// Satisfied by *profilestore.Store and by in-memory test fakes.
type Store interface {
	GetProfile(ctx context.Context, accountID, userID string) (profilestore.ProfileRecord, error)
	UpdateProfile(ctx context.Context, accountID, userID string, patch profilestore.ProfilePatch) (profilestore.ProfileRecord, error)
	ListAuthMethods(ctx context.Context, accountID, userID string) ([]profilestore.AuthMethodRecord, error)
	ListTokens(ctx context.Context, accountID, userID string, opts profilestore.TokenListOpts) (profilestore.TokenPage, error)
	RevokeToken(ctx context.Context, accountID, userID, tokenID string) error
}

// Authorizer evaluates Casbin (sub, dom, obj, act) authorization decisions.
// Satisfied by *authzenforcer.Enforcer.
type Authorizer interface {
	Enforce(ctx context.Context, sub, dom, obj, act string) (bool, error)
}

// Config configures NewHandler.
type Config struct {
	Store           Store
	Authorizer      Authorizer
	IdempotencyRepo ports.Repo[httpx.IdempotencyRecord]
	Clock           ports.Clock
	Logger          *slog.Logger
	Tracer          trace.Tracer
	ServiceName     string
}

// Handler serves the 5 CAP-USER-PROFILE operations.
type Handler struct {
	store           Store
	authorizer      Authorizer
	idempotencyRepo ports.Repo[httpx.IdempotencyRecord]
	idempotency     *httpx.IdempotencyMiddleware
	clock           ports.Clock
	logger          *slog.Logger
	tracer          trace.Tracer
	serviceName     string
}

// NewHandler constructs a validated CAP-USER-PROFILE Handler.
func NewHandler(cfg Config) (*Handler, error) {
	if cfg.Store == nil {
		return nil, fmt.Errorf("%w: profile store is required", ports.ErrInvalidInput)
	}
	logger := cfg.Logger
	if logger == nil {
		logger = slog.New(slog.NewJSONHandler(io.Discard, nil))
	}
	tracer := cfg.Tracer
	if tracer == nil {
		tracer = otel.Tracer(tracerName)
	}
	clk := cfg.Clock
	if clk == nil {
		clk = ports.RealClock{}
	}
	svc := strings.TrimSpace(cfg.ServiceName)
	if svc == "" {
		svc = "hugo-cloud"
	}
	idemRepo := cfg.IdempotencyRepo
	if idemRepo == nil {
		idemRepo = newBoundedIdempotencyRepo(defaultIdempotencyMaxEntries, httpx.DefaultIdempotencyTTL, clk)
	}
	idemMW := httpx.NewIdempotencyMiddleware(httpx.IdempotencyConfig{
		Repo:  idemRepo,
		Clock: clk,
	})
	return &Handler{
		store:           cfg.Store,
		authorizer:      cfg.Authorizer,
		idempotencyRepo: idemRepo,
		idempotency:     idemMW,
		clock:           clk,
		logger:          logger,
		tracer:          tracer,
		serviceName:     svc,
	}, nil
}

// GetMyProfile serves GET /api/v1/me/profile.
func (h *Handler) GetMyProfile(w http.ResponseWriter, r *http.Request) {
	ctx, span := h.tracer.Start(r.Context(), "profile.GetMyProfile")
	defer span.End()
	setProfileResponseHeaders(w)

	principal, userID, ok := h.authorize(w, r.WithContext(ctx), "getMyProfile", AuthzActRead)
	if !ok {
		return
	}

	rec, err := h.store.GetProfile(ctx, principal.AccountID, userID)
	if err != nil {
		h.logOutcome(ctx, principal.AccountID, "getMyProfile", "error")
		httpx.FromError(w, r.WithContext(ctx), err)
		return
	}

	resp := toUserProfile(rec)
	span.SetAttributes(attribute.String("hugo.operation", "getMyProfile"), attribute.String("hugo.outcome", "ok"))
	h.logOutcome(ctx, principal.AccountID, "getMyProfile", "ok")
	_ = httpx.WriteJSON(w, http.StatusOK, resp)
}

// UpdateMyProfile serves PATCH /api/v1/me/profile.
func (h *Handler) UpdateMyProfile(w http.ResponseWriter, r *http.Request, _ gen.UpdateMyProfileParams) {
	ctx, span := h.tracer.Start(r.Context(), "profile.UpdateMyProfile")
	defer span.End()
	setProfileResponseHeaders(w)

	principal, userID, ok := h.authorize(w, r.WithContext(ctx), "updateMyProfile", AuthzActWrite)
	if !ok {
		return
	}

	h.withScopedIdempotency(w, r.WithContext(ctx), principal, userID, func(w http.ResponseWriter, r *http.Request) {
		setProfileResponseHeaders(w)
		reqCtx := r.Context()

		patch, fieldErr, decodeErr := parseAndValidateProfilePatch(r.Body)
		if decodeErr != nil {
			h.logOutcome(reqCtx, principal.AccountID, "updateMyProfile", "invalid_request")
			httpx.ErrorContext(w, reqCtx, http.StatusBadRequest, httpx.CodeInvalidRequest, decodeErr)
			return
		}
		if fieldErr != nil {
			h.logOutcome(reqCtx, principal.AccountID, "updateMyProfile", "validation_failed")
			httpx.ErrorContext(w, reqCtx, http.StatusUnprocessableEntity, httpx.CodeValidationFailed, fieldErr)
			return
		}

		current, curErr := h.store.GetProfile(reqCtx, principal.AccountID, userID)
		if curErr != nil {
			h.logOutcome(reqCtx, principal.AccountID, "updateMyProfile", "error")
			httpx.FromError(w, r, curErr)
			return
		}
		if minFieldErr := validateRequiredProfileMinimums(current, patch); minFieldErr != nil {
			h.logOutcome(reqCtx, principal.AccountID, "updateMyProfile", "validation_failed")
			httpx.ErrorContext(w, reqCtx, http.StatusUnprocessableEntity, httpx.CodeValidationFailed, minFieldErr)
			return
		}

		updated, err := h.store.UpdateProfile(reqCtx, principal.AccountID, userID, patch)
		if err != nil {
			h.logOutcome(reqCtx, principal.AccountID, "updateMyProfile", "error")
			httpx.FromError(w, r, err)
			return
		}

		resp := toUserProfile(updated)
		span.SetAttributes(attribute.String("hugo.operation", "updateMyProfile"), attribute.String("hugo.outcome", "ok"))
		h.logOutcome(reqCtx, principal.AccountID, "updateMyProfile", "ok")
		_ = httpx.WriteJSON(w, http.StatusOK, resp)
	})
}

// ListMyAuthMethods serves GET /api/v1/me/auth-methods.
func (h *Handler) ListMyAuthMethods(w http.ResponseWriter, r *http.Request) {
	ctx, span := h.tracer.Start(r.Context(), "profile.ListMyAuthMethods")
	defer span.End()
	setProfileResponseHeaders(w)

	principal, userID, ok := h.authorize(w, r.WithContext(ctx), "listMyAuthMethods", AuthzActRead)
	if !ok {
		return
	}

	records, err := h.store.ListAuthMethods(ctx, principal.AccountID, userID)
	if err != nil {
		h.logOutcome(ctx, principal.AccountID, "listMyAuthMethods", "error")
		httpx.FromError(w, r.WithContext(ctx), err)
		return
	}

	items := make([]gen.LinkedAuthMethod, 0, len(records))
	for _, rec := range records {
		items = append(items, toLinkedAuthMethod(rec))
	}

	span.SetAttributes(attribute.String("hugo.operation", "listMyAuthMethods"), attribute.String("hugo.outcome", "ok"))
	h.logOutcome(ctx, principal.AccountID, "listMyAuthMethods", "ok")
	_ = httpx.WriteJSON(w, http.StatusOK, gen.LinkedAuthMethodList{Items: items})
}

// ListMyTokens serves GET /api/v1/me/tokens.
func (h *Handler) ListMyTokens(w http.ResponseWriter, r *http.Request, _ gen.ListMyTokensParams) {
	ctx, span := h.tracer.Start(r.Context(), "profile.ListMyTokens")
	defer span.End()
	setProfileResponseHeaders(w)

	principal, userID, ok := h.authorize(w, r.WithContext(ctx), "listMyTokens", AuthzActRead)
	if !ok {
		return
	}

	pageParams, err := httpx.ParsePageParams(r)
	if err != nil {
		h.logOutcome(ctx, principal.AccountID, "listMyTokens", "invalid_page_params")
		httpx.FromError(w, r.WithContext(ctx), err)
		return
	}

	afterID := ""
	if pageParams.Cursor != "" {
		decoded, decErr := httpx.DecodeCursor(pageParams.Cursor)
		if decErr != nil {
			h.logOutcome(ctx, principal.AccountID, "listMyTokens", "invalid_cursor")
			httpx.FromError(w, r.WithContext(ctx), decErr)
			return
		}
		afterID = decoded
	}

	page, err := h.store.ListTokens(ctx, principal.AccountID, userID, profilestore.TokenListOpts{
		AfterID: afterID,
		Limit:   pageParams.Limit,
	})
	if err != nil {
		h.logOutcome(ctx, principal.AccountID, "listMyTokens", "error")
		httpx.FromError(w, r.WithContext(ctx), err)
		return
	}

	items := make([]gen.UserTokenSummary, 0, len(page.Items))
	for _, rec := range page.Items {
		items = append(items, toUserTokenSummary(rec, principal.SessionID))
	}

	var nextCursor *string
	if page.NextAfterID != "" {
		encoded := httpx.EncodeCursor(page.NextAfterID)
		nextCursor = &encoded
		httpx.WriteNextLink(w, r, encoded)
	}

	span.SetAttributes(attribute.String("hugo.operation", "listMyTokens"), attribute.String("hugo.outcome", "ok"))
	h.logOutcome(ctx, principal.AccountID, "listMyTokens", "ok")
	_ = httpx.WriteJSON(w, http.StatusOK, gen.UserTokenList{
		Items:      items,
		NextCursor: nextCursor,
	})
}

// RevokeMyToken serves DELETE /api/v1/me/tokens/{tokenId}.
func (h *Handler) RevokeMyToken(w http.ResponseWriter, r *http.Request, tokenId string, _ gen.RevokeMyTokenParams) {
	ctx, span := h.tracer.Start(r.Context(), "profile.RevokeMyToken")
	defer span.End()
	setProfileResponseHeaders(w)

	principal, userID, ok := h.authorize(w, r.WithContext(ctx), "revokeMyToken", AuthzActWrite)
	if !ok {
		return
	}

	h.withScopedIdempotency(w, r.WithContext(ctx), principal, userID, func(w http.ResponseWriter, r *http.Request) {
		setProfileResponseHeaders(w)
		reqCtx := r.Context()

		tid := strings.TrimSpace(tokenId)
		if tid == "" {
			h.logOutcome(reqCtx, principal.AccountID, "revokeMyToken", "not_found")
			httpx.ErrorContext(w, reqCtx, http.StatusNotFound, httpx.CodeNotFound, ports.ErrNotFound)
			return
		}

		if err := h.store.RevokeToken(reqCtx, principal.AccountID, userID, tid); err != nil {
			if errors.Is(err, ports.ErrNotFound) {
				h.logOutcome(reqCtx, principal.AccountID, "revokeMyToken", "not_found")
			} else {
				h.logOutcome(reqCtx, principal.AccountID, "revokeMyToken", "error")
			}
			httpx.FromError(w, r, err)
			return
		}

		span.SetAttributes(attribute.String("hugo.operation", "revokeMyToken"), attribute.String("hugo.outcome", "ok"))
		h.logOutcome(reqCtx, principal.AccountID, "revokeMyToken", "ok")
		w.WriteHeader(http.StatusNoContent)
	})
}

func (h *Handler) withScopedIdempotency(
	w http.ResponseWriter,
	r *http.Request,
	principal authzenforcer.Principal,
	userID string,
	fn http.HandlerFunc,
) {
	if h.idempotency == nil {
		fn(w, r)
		return
	}
	rawKey := r.Header.Get(httpx.HeaderIdempotencyKey)
	if rawKey == "" {
		fn(w, r)
		return
	}

	ctx := ports.WithAccount(r.Context(), principal.AccountID)
	cloned := r.Clone(ctx)
	cloned.Header = r.Header.Clone()
	if normKey, ok := normalizeIdempotencyKey(rawKey); ok {
		subject := strings.TrimSpace(principal.Subject)
		if subject == "" {
			subject = strings.TrimSpace(userID)
		}
		scopedRaw := strings.TrimSpace(principal.AccountID) + "|" + subject + "|" + strings.ToUpper(strings.TrimSpace(r.Method)) + "|" + r.URL.Path + "|" + normKey
		sum := sha256.Sum256([]byte(scopedRaw))
		cloned.Header.Set(httpx.HeaderIdempotencyKey, hex.EncodeToString(sum[:]))
	}
	h.idempotency.Middleware(fn).ServeHTTP(w, cloned)
}

func normalizeIdempotencyKey(raw string) (string, bool) {
	key := strings.TrimSpace(raw)
	if key == "" || len(key) > httpx.MaxIdempotencyKeyLength {
		return "", false
	}
	for i := 0; i < len(key); i++ {
		c := key[i]
		if c < 0x21 || c > 0x7e {
			return "", false
		}
	}
	return key, true
}

func (h *Handler) authorize(w http.ResponseWriter, r *http.Request, op, act string) (authzenforcer.Principal, string, bool) {
	ctx := r.Context()
	var (
		errUnauthenticated = errors.New("authentication required")
		errForbidden       = errors.New("forbidden")
	)

	principal, ok := authzenforcer.PrincipalFromContext(ctx)
	if !ok {
		h.logOutcome(ctx, "", op, "unauthenticated")
		httpx.ErrorContext(w, ctx, http.StatusUnauthorized, httpx.CodeInvalidCredentials, errUnauthenticated)
		return authzenforcer.Principal{}, "", false
	}

	accountID := strings.TrimSpace(principal.AccountID)
	if accountID == "" {
		if ctxAcct, ok := ports.AccountFromContext(ctx); ok {
			accountID = strings.TrimSpace(ctxAcct)
			principal.AccountID = accountID
		}
	}
	userID := resolveUserID(principal)
	if accountID == "" || userID == "" {
		h.logOutcome(ctx, accountID, op, "unauthenticated")
		httpx.ErrorContext(w, ctx, http.StatusUnauthorized, httpx.CodeInvalidCredentials, errUnauthenticated)
		return authzenforcer.Principal{}, "", false
	}

	if h.authorizer != nil {
		allowed, err := h.authorizer.Enforce(ctx, principal.Subject, principal.Domain(), AuthzObj, act)
		if err != nil {
			h.logOutcome(ctx, accountID, op, "authz_error")
			httpx.ErrorContext(w, ctx, http.StatusForbidden, httpx.CodeForbidden, errForbidden)
			return authzenforcer.Principal{}, "", false
		}
		if !allowed {
			h.logOutcome(ctx, accountID, op, "forbidden")
			httpx.ErrorContext(w, ctx, http.StatusForbidden, httpx.CodeForbidden, errForbidden)
			return authzenforcer.Principal{}, "", false
		}
	}

	return principal, userID, true
}

func resolveUserID(p authzenforcer.Principal) string {
	if uid := strings.TrimSpace(p.UserID); uid != "" {
		return uid
	}
	sub := strings.TrimSpace(p.Subject)
	if strings.HasPrefix(sub, "user:") {
		return strings.TrimSpace(strings.TrimPrefix(sub, "user:"))
	}
	return sub
}

func setProfileResponseHeaders(w http.ResponseWriter) {
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("X-Hugo-Version", buildinfo.Version)
}

func (h *Handler) logOutcome(ctx context.Context, accountID, operation, outcome string) {
	if h == nil || h.logger == nil {
		return
	}
	// Never log emails, tokens, refresh hashes, secrets, or profile content.
	h.logger.LogAttrs(ctx, slog.LevelInfo, logEventName,
		slog.String("account_id", accountID),
		slog.String("bot_id", ""),
		slog.String("run_id", ""),
		slog.String("operation", operation),
		slog.String("outcome", outcome),
	)
}

func parseAndValidateProfilePatch(body io.Reader) (profilestore.ProfilePatch, *httpx.FieldError, error) {
	var zero profilestore.ProfilePatch
	if body == nil {
		return zero, nil, errors.New("request body is required")
	}
	limited := io.LimitReader(body, maxProfilePatchBytes+1)
	raw, err := io.ReadAll(limited)
	if err != nil {
		return zero, nil, errors.New("failed to read request body")
	}
	if len(raw) > maxProfilePatchBytes {
		return zero, nil, errors.New("request body exceeds maximum size")
	}
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 {
		return zero, nil, errors.New("request body must be a JSON object")
	}

	var top map[string]json.RawMessage
	if err := json.Unmarshal(trimmed, &top); err != nil || top == nil {
		return zero, nil, errors.New("request body must be a valid JSON object")
	}

	// Canonical login email is strictly read-only and controlled by verified IdP claims.
	if _, hasEmail := top["email"]; hasEmail {
		return zero, &httpx.FieldError{
			Field:   "/email",
			Message: "canonical login email is read-only and controlled by verified IdP claims",
		}, nil
	}

	var patch profilestore.ProfilePatch
	for key, val := range top {
		switch key {
		case "display_name":
			pf, fe := parseOptionalBoundedString(val, "/display_name", maxDisplayNameLen)
			if fe != nil {
				return zero, fe, nil
			}
			patch.DisplayName = pf
		case "first_name":
			pf, fe := parseRequiredMinimumString(val, "/first_name", 80, "first_name")
			if fe != nil {
				return zero, fe, nil
			}
			patch.FirstName = pf
		case "last_name":
			pf, fe := parseRequiredMinimumString(val, "/last_name", 80, "last_name")
			if fe != nil {
				return zero, fe, nil
			}
			patch.LastName = pf
		case "age":
			pf, fe := parseRequiredProfileAge(val)
			if fe != nil {
				return zero, fe, nil
			}
			patch.Age = pf
		case "phone_number":
			pf, fe := parseRequiredPhoneNumber(val)
			if fe != nil {
				return zero, fe, nil
			}
			patch.PhoneNumber = pf
		case "avatar_url":
			pf, fe := parseOptionalBoundedString(val, "/avatar_url", maxAvatarURLLen)
			if fe != nil {
				return zero, fe, nil
			}
			if pf.Value != nil && *pf.Value != "" {
				if fe := validateAvatarURL(*pf.Value); fe != nil {
					return zero, fe, nil
				}
			}
			patch.AvatarURL = pf
		case "locale":
			pf, fe := parseOptionalBoundedString(val, "/locale", maxLocaleLen)
			if fe != nil {
				return zero, fe, nil
			}
			if pf.Value != nil && *pf.Value != "" {
				if !localePattern.MatchString(*pf.Value) {
					return zero, &httpx.FieldError{
						Field:   "/locale",
						Message: "locale must be a valid BCP-47 language tag (for example en-US)",
					}, nil
				}
			}
			patch.Locale = pf
		case "timezone":
			pf, fe := parseOptionalBoundedString(val, "/timezone", maxTimezoneLen)
			if fe != nil {
				return zero, fe, nil
			}
			if pf.Value != nil && *pf.Value != "" {
				if _, tzErr := time.LoadLocation(*pf.Value); tzErr != nil {
					return zero, &httpx.FieldError{
						Field:   "/timezone",
						Message: "timezone must be a valid IANA timezone name (for example America/New_York)",
					}, nil
				}
			}
			patch.Timezone = pf
		case "bio":
			pf, fe := parseOptionalBoundedString(val, "/bio", maxBioLen)
			if fe != nil {
				return zero, fe, nil
			}
			patch.Bio = pf
		case "job_title":
			pf, fe := parseOptionalBoundedString(val, "/job_title", maxJobTitleLen)
			if fe != nil {
				return zero, fe, nil
			}
			patch.JobTitle = pf
		case "notification_preferences":
			prefs, fe := parseNotificationPreferences(val)
			if fe != nil {
				return zero, fe, nil
			}
			patch.HasNotificationPrefs = true
			patch.NotificationPreferences = prefs
		default:
			return zero, &httpx.FieldError{
				Field:   "/" + key,
				Message: fmt.Sprintf("field %q is not writable on user profile", key),
			}, nil
		}
	}

	return patch, nil, nil
}

func parseOptionalBoundedString(raw json.RawMessage, pointer string, maxLen int) (profilestore.PatchField[string], *httpx.FieldError) {
	if bytes.Equal(bytes.TrimSpace(raw), []byte("null")) {
		return profilestore.PatchField[string]{Set: true, Value: nil}, nil
	}
	var s string
	if err := json.Unmarshal(raw, &s); err != nil {
		return profilestore.PatchField[string]{}, &httpx.FieldError{
			Field:   pointer,
			Message: "must be a string",
		}
	}
	s = strings.TrimSpace(s)
	if utf8.RuneCountInString(s) > maxLen {
		return profilestore.PatchField[string]{}, &httpx.FieldError{
			Field:   pointer,
			Message: fmt.Sprintf("must be at most %d characters", maxLen),
		}
	}
	if s == "" {
		return profilestore.PatchField[string]{Set: true, Value: nil}, nil
	}
	return profilestore.PatchField[string]{Set: true, Value: &s}, nil
}

func validateAvatarURL(raw string) *httpx.FieldError {
	u, err := url.Parse(raw)
	if err != nil || u == nil || u.Host == "" {
		return &httpx.FieldError{
			Field:   "/avatar_url",
			Message: "avatar_url must be a valid absolute http(s) URL",
		}
	}
	scheme := strings.ToLower(u.Scheme)
	if scheme != "https" && scheme != "http" {
		return &httpx.FieldError{
			Field:   "/avatar_url",
			Message: "avatar_url scheme must be https or http",
		}
	}
	return nil
}

func parseNotificationPreferences(raw json.RawMessage) (*profilestore.NotificationPreferencesRecord, *httpx.FieldError) {
	trimmed := bytes.TrimSpace(raw)
	if bytes.Equal(trimmed, []byte("null")) {
		return &profilestore.NotificationPreferencesRecord{}, nil
	}
	var obj map[string]json.RawMessage
	if err := json.Unmarshal(trimmed, &obj); err != nil || obj == nil {
		return nil, &httpx.FieldError{
			Field:   "/notification_preferences",
			Message: "notification_preferences must be a JSON object",
		}
	}
	prefs := &profilestore.NotificationPreferencesRecord{}
	for k, v := range obj {
		switch k {
		case "reauth_alerts":
			var b bool
			if err := json.Unmarshal(v, &b); err != nil {
				return nil, &httpx.FieldError{Field: "/notification_preferences/reauth_alerts", Message: "must be a boolean"}
			}
			prefs.ReauthAlerts = &b
		case "approval_alerts":
			var b bool
			if err := json.Unmarshal(v, &b); err != nil {
				return nil, &httpx.FieldError{Field: "/notification_preferences/approval_alerts", Message: "must be a boolean"}
			}
			prefs.ApprovalAlerts = &b
		case "system_alerts":
			var b bool
			if err := json.Unmarshal(v, &b); err != nil {
				return nil, &httpx.FieldError{Field: "/notification_preferences/system_alerts", Message: "must be a boolean"}
			}
			prefs.SystemAlerts = &b
		case "quiet_hours_start":
			val, fe := parseQuietHoursField(v, "/notification_preferences/quiet_hours_start")
			if fe != nil {
				return nil, fe
			}
			prefs.QuietHoursStart = val
		case "quiet_hours_end":
			val, fe := parseQuietHoursField(v, "/notification_preferences/quiet_hours_end")
			if fe != nil {
				return nil, fe
			}
			prefs.QuietHoursEnd = val
		default:
			return nil, &httpx.FieldError{
				Field:   "/notification_preferences/" + k,
				Message: fmt.Sprintf("unknown notification preference %q", k),
			}
		}
	}
	return prefs, nil
}

func parseQuietHoursField(raw json.RawMessage, pointer string) (*string, *httpx.FieldError) {
	if bytes.Equal(bytes.TrimSpace(raw), []byte("null")) {
		empty := ""
		return &empty, nil
	}
	var s string
	if err := json.Unmarshal(raw, &s); err != nil {
		return nil, &httpx.FieldError{Field: pointer, Message: "must be an HH:MM string"}
	}
	s = strings.TrimSpace(s)
	if s == "" {
		return &s, nil
	}
	if !quietHoursPattern.MatchString(s) {
		return nil, &httpx.FieldError{Field: pointer, Message: "must match 24-hour HH:MM format"}
	}
	return &s, nil
}

func toUserProfile(rec profilestore.ProfileRecord) gen.UserProfile {
	var email *openapi_types.Email
	if strings.TrimSpace(rec.Email) != "" {
		e := openapi_types.Email(rec.Email)
		email = &e
	}
	var prefs *gen.NotificationPreferences
	if rec.NotificationPreferences != nil {
		prefs = &gen.NotificationPreferences{
			ReauthAlerts:    rec.NotificationPreferences.ReauthAlerts,
			ApprovalAlerts:  rec.NotificationPreferences.ApprovalAlerts,
			SystemAlerts:    rec.NotificationPreferences.SystemAlerts,
			QuietHoursStart: rec.NotificationPreferences.QuietHoursStart,
			QuietHoursEnd:   rec.NotificationPreferences.QuietHoursEnd,
		}
	}
	hasPassword := rec.HasPassword
	return gen.UserProfile{
		UserId:                  rec.UserID,
		Email:                   email,
		DisplayName:             rec.DisplayName,
		FirstName:               rec.FirstName,
		LastName:                rec.LastName,
		Age:                     rec.Age,
		PhoneNumber:             rec.PhoneNumber,
		HasPassword:             &hasPassword,
		AvatarUrl:               rec.AvatarURL,
		Locale:                  rec.Locale,
		Timezone:                rec.Timezone,
		Bio:                     rec.Bio,
		JobTitle:                rec.JobTitle,
		NotificationPreferences: prefs,
		UpdatedAt:               rec.UpdatedAt.UTC(),
	}
}

func parseRequiredMinimumString(raw json.RawMessage, pointer string, maxLen int, label string) (profilestore.PatchField[string], *httpx.FieldError) {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) {
		return profilestore.PatchField[string]{}, &httpx.FieldError{
			Field:   pointer,
			Message: fmt.Sprintf("%s is required (minimum profile detail)", label),
		}
	}
	var s string
	if err := json.Unmarshal(trimmed, &s); err != nil {
		return profilestore.PatchField[string]{}, &httpx.FieldError{
			Field:   pointer,
			Message: "must be a string",
		}
	}
	s = strings.TrimSpace(s)
	if s == "" {
		return profilestore.PatchField[string]{}, &httpx.FieldError{
			Field:   pointer,
			Message: fmt.Sprintf("%s is required (minimum profile detail)", label),
		}
	}
	if !utf8.ValidString(s) || utf8.RuneCountInString(s) > maxLen {
		return profilestore.PatchField[string]{}, &httpx.FieldError{
			Field:   pointer,
			Message: fmt.Sprintf("must be valid UTF-8 of at most %d characters", maxLen),
		}
	}
	return profilestore.PatchField[string]{Set: true, Value: &s}, nil
}

func parseRequiredProfileAge(raw json.RawMessage) (profilestore.PatchField[int], *httpx.FieldError) {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) {
		return profilestore.PatchField[int]{}, &httpx.FieldError{
			Field:   "/age",
			Message: fmt.Sprintf("age is required and must be between %d and %d", corestore.MinProfileAge, corestore.MaxProfileAge),
		}
	}
	var age int
	if err := json.Unmarshal(trimmed, &age); err != nil {
		return profilestore.PatchField[int]{}, &httpx.FieldError{
			Field:   "/age",
			Message: fmt.Sprintf("age must be an integer between %d and %d", corestore.MinProfileAge, corestore.MaxProfileAge),
		}
	}
	if err := corestore.ValidateProfileAge(age); err != nil {
		return profilestore.PatchField[int]{}, &httpx.FieldError{
			Field:   "/age",
			Message: err.Error(),
		}
	}
	return profilestore.PatchField[int]{Set: true, Value: &age}, nil
}

func parseRequiredPhoneNumber(raw json.RawMessage) (profilestore.PatchField[string], *httpx.FieldError) {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) {
		return profilestore.PatchField[string]{}, &httpx.FieldError{
			Field:   "/phone_number",
			Message: "phone_number is required (minimum profile detail)",
		}
	}
	var s string
	if err := json.Unmarshal(trimmed, &s); err != nil {
		return profilestore.PatchField[string]{}, &httpx.FieldError{
			Field:   "/phone_number",
			Message: "phone_number must be a string",
		}
	}
	norm, err := corestore.NormalizePhoneNumber(s)
	if err != nil {
		return profilestore.PatchField[string]{}, &httpx.FieldError{
			Field:   "/phone_number",
			Message: err.Error(),
		}
	}
	return profilestore.PatchField[string]{Set: true, Value: &norm}, nil
}

func validateRequiredProfileMinimums(current profilestore.ProfileRecord, patch profilestore.ProfilePatch) *httpx.FieldError {
	touchesMinimums := patch.FirstName.Set || patch.LastName.Set || patch.Age.Set || patch.PhoneNumber.Set
	hasExistingMinimums := (current.FirstName != nil && strings.TrimSpace(*current.FirstName) != "") ||
		(current.LastName != nil && strings.TrimSpace(*current.LastName) != "") ||
		current.Age != nil ||
		(current.PhoneNumber != nil && strings.TrimSpace(*current.PhoneNumber) != "")
	if !touchesMinimums && !hasExistingMinimums {
		// Permit partial PATCH payloads (e.g., Flutter timezone/locale/
		// notification_preferences updates) for legacy or Google-JIT profiles
		// that have not yet submitted minimum personal details.
		return nil
	}

	firstName := current.FirstName
	if patch.FirstName.Set {
		firstName = patch.FirstName.Value
	}
	if firstName == nil || strings.TrimSpace(*firstName) == "" {
		return &httpx.FieldError{
			Field:   "/first_name",
			Message: "first_name is required (minimum profile detail)",
		}
	}

	lastName := current.LastName
	if patch.LastName.Set {
		lastName = patch.LastName.Value
	}
	if lastName == nil || strings.TrimSpace(*lastName) == "" {
		return &httpx.FieldError{
			Field:   "/last_name",
			Message: "last_name is required (minimum profile detail)",
		}
	}

	age := current.Age
	if patch.Age.Set {
		age = patch.Age.Value
	}
	if age == nil || corestore.ValidateProfileAge(*age) != nil {
		return &httpx.FieldError{
			Field:   "/age",
			Message: fmt.Sprintf("age is required and must be between %d and %d", corestore.MinProfileAge, corestore.MaxProfileAge),
		}
	}

	phone := current.PhoneNumber
	if patch.PhoneNumber.Set {
		phone = patch.PhoneNumber.Value
	}
	if phone == nil {
		return &httpx.FieldError{
			Field:   "/phone_number",
			Message: "phone_number is required (minimum profile detail)",
		}
	}
	if _, err := corestore.NormalizePhoneNumber(*phone); err != nil {
		return &httpx.FieldError{
			Field:   "/phone_number",
			Message: err.Error(),
		}
	}
	return nil
}

func toLinkedAuthMethod(rec profilestore.AuthMethodRecord) gen.LinkedAuthMethod {
	preset := gen.OidcProviderPreset(rec.ProviderPreset)
	if !preset.Valid() {
		preset = gen.OidcProviderPresetCustom
	}
	return gen.LinkedAuthMethod{
		Id:             rec.ID,
		Idp:            rec.IDP,
		ProviderPreset: preset,
		Email:          openapi_types.Email(rec.Email),
		Verified:       rec.Verified,
		LinkedAt:       rec.LinkedAt.UTC(),
		LastUsedAt:     rec.LastUsedAt,
	}
}

func toUserTokenSummary(rec profilestore.TokenSummaryRecord, currentSessionID string) gen.UserTokenSummary {
	tc := gen.TokenClass(rec.TokenClass)
	if !tc.Valid() {
		tc = gen.TokenClassWebSession
	}
	var endpointKind *gen.NotificationEndpointKind
	if rec.EndpointKind != nil {
		ek := gen.NotificationEndpointKind(*rec.EndpointKind)
		if ek.Valid() {
			endpointKind = &ek
		}
	}
	return gen.UserTokenSummary{
		Id:             rec.ID,
		TokenClass:     tc,
		Label:          rec.Label,
		EndpointKind:   endpointKind,
		DeviceId:       rec.DeviceID,
		CreatedAt:      rec.CreatedAt.UTC(),
		LastUsedAt:     rec.LastUsedAt,
		ExpiresAt:      rec.ExpiresAt.UTC(),
		IdleExpiresAt:  rec.IdleExpiresAt,
		MaxExpiresAt:   rec.MaxExpiresAt,
		ReauthRequired: rec.ReauthRequired,
		Current:        currentSessionID != "" && rec.ID == currentSessionID,
	}
}

type profileServer struct {
	gen.ServerInterface
	handler *Handler

	base gen.ServerInterface
	app  *app.App
	once sync.Once
}

// WrapServer composes h onto base so all 5 CAP-USER-PROFILE operations are
// served by h while every other OpenAPI operation delegates to base.
func WrapServer(base gen.ServerInterface, h *Handler) gen.ServerInterface {
	s := newProfileServer(base, h, nil)
	s.resolve()
	return s
}

func newProfileServer(base gen.ServerInterface, h *Handler, a *app.App) *profileServer {
	if prev, ok := base.(*profileServer); ok {
		base = prev.base
		if a == nil {
			a = prev.app
		}
	}
	return &profileServer{
		ServerInterface: base,
		handler:         h,
		base:            base,
		app:             a,
	}
}

func (s *profileServer) resolve() {
	s.once.Do(func() {
		if s.base == nil && s.app != nil && s.app.Server != nil && s.app.Server != s {
			s.base = s.app.Server
		}
		if s.base == nil {
			s.base = gen.Unimplemented{}
		}
		s.ServerInterface = s.base
	})
}

func (s *profileServer) resolveMiddleware(next http.Handler) http.Handler {
	s.resolve()
	return next
}

func (s *profileServer) GetMyProfile(w http.ResponseWriter, r *http.Request) {
	s.resolve()
	s.handler.GetMyProfile(w, r)
}

func (s *profileServer) UpdateMyProfile(w http.ResponseWriter, r *http.Request, params gen.UpdateMyProfileParams) {
	s.resolve()
	s.handler.UpdateMyProfile(w, r, params)
}

func (s *profileServer) ListMyAuthMethods(w http.ResponseWriter, r *http.Request) {
	s.resolve()
	s.handler.ListMyAuthMethods(w, r)
}

func (s *profileServer) ListMyTokens(w http.ResponseWriter, r *http.Request, params gen.ListMyTokensParams) {
	s.resolve()
	s.handler.ListMyTokens(w, r, params)
}

func (s *profileServer) RevokeMyToken(w http.ResponseWriter, r *http.Request, tokenId string, params gen.RevokeMyTokenParams) {
	s.resolve()
	s.handler.RevokeMyToken(w, r, tokenId, params)
}

// WireApp wires the 5 CAP-USER-PROFILE handlers onto hugo-cloud's API App from
// cmd/hugo-cloud/wire.go whenever core.store is registered.
func WireApp(a *app.App) {
	if a == nil || a.Config.Role != app.RoleAPI || a.Repos == nil {
		return
	}
	rawStore, ok := a.Repos.Lookup("core.store")
	if !ok {
		return
	}
	core, ok := rawStore.(*corestore.Store)
	if !ok || core == nil || core.DB() == nil {
		return
	}

	pStore, err := profilestore.NewFromGORM(
		core.DB(),
		core.Dialect(),
		profilestore.WithLogger(a.Logger),
		profilestore.WithClock(a.Clock),
	)
	if err != nil {
		if a.Logger != nil {
			a.Logger.LogAttrs(context.Background(), slog.LevelError, logEventName,
				slog.String("account_id", ""),
				slog.String("bot_id", ""),
				slog.String("run_id", ""),
				slog.String("outcome", "wire_store_failed"),
			)
		}
		return
	}

	var authorizer Authorizer
	if rawEnf, found := a.Repos.Lookup("authz.enforcer"); found {
		if az, ok := rawEnf.(Authorizer); ok {
			authorizer = az
		}
	}

	var tracer trace.Tracer
	if a.Telemetry != nil && a.Telemetry.TracerProvider != nil {
		tracer = a.Telemetry.TracerProvider.Tracer(tracerName)
	}

	h, err := NewHandler(Config{
		Store:           pStore,
		Authorizer:      authorizer,
		IdempotencyRepo: a.Repos.Idempotency,
		Clock:           a.Clock,
		Logger:          a.Logger,
		Tracer:          tracer,
		ServiceName:     a.Config.ServiceName,
	})
	if err != nil {
		if a.Logger != nil {
			a.Logger.LogAttrs(context.Background(), slog.LevelError, logEventName,
				slog.String("account_id", ""),
				slog.String("bot_id", ""),
				slog.String("run_id", ""),
				slog.String("outcome", "wire_handler_failed"),
			)
		}
		return
	}

	srv := newProfileServer(a.Server, h, a)
	if a.Server != nil {
		srv.resolve()
	} else {
		a.APIMiddlewares = append(a.APIMiddlewares, srv.resolveMiddleware)
	}
	a.Server = srv
	a.Repos.Register("api.profile", h)
}
