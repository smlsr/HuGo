// Package push implements the Cloud API and bot-side applier/local handlers for
// push notification token management (`registerPushToken` and `deletePushToken`,
// ticket API-PUSH).
package push

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"

	"gorm.io/gorm"

	"github.com/hugo-ai/hugo/api/gen"
	"github.com/hugo-ai/hugo/internal/authz/enforcer"
	"github.com/hugo-ai/hugo/internal/buildinfo"
	"github.com/hugo-ai/hugo/internal/cloud/app"
	"github.com/hugo-ai/hugo/internal/httpx"
	"github.com/hugo-ai/hugo/internal/store/approvals"
	corestore "github.com/hugo-ai/hugo/internal/store/core"
	"github.com/hugo-ai/hugo/pkg/ports"
	"github.com/hugo-ai/hugo/pkg/ports/core/fakes"
)

const (
	// LogEvent is the canonical structured log event name for API-PUSH.
	LogEvent = "api.api_push"

	// CommandRegisterPushToken is the durable cloud-to-bot command type emitted
	// when a push token registration targets a paired bot device.
	CommandRegisterPushToken = "push.token.register"

	// CommandDeletePushToken is the durable cloud-to-bot command type emitted
	// when a push token deletion targets a paired bot device.
	CommandDeletePushToken = "push.token.delete"

	// HeaderCommandCSeq carries the assigned per-device command sequence number
	// when a push mutation enqueues a durable command for a paired bot.
	HeaderCommandCSeq = "X-Hugo-Command-CSeq"

	// MaxPushTokenLength bounds the device registration token length accepted
	// on POST /api/v1/push/tokens.
	MaxPushTokenLength = 4096

	authzObj = "self"
	authzAct = "write"
)

// RegisterPushTokenCommandPayload is the secret-free command payload enqueued
// on ports.Commands for CommandRegisterPushToken. The raw push token is never
// placed in the command log or event log.
type RegisterPushTokenCommandPayload struct {
	ID        string    `json:"id"`
	UserID    string    `json:"user_id"`
	Platform  string    `json:"platform"`
	CreatedAt time.Time `json:"created_at"`
}

// DeletePushTokenCommandPayload is the command payload enqueued on
// ports.Commands for CommandDeletePushToken.
type DeletePushTokenCommandPayload struct {
	TokenID string `json:"token_id"`
	UserID  string `json:"user_id"`
}

// CrossTenantLookup checks whether a push token ID exists under a different
// tenant account so DELETE can audit cross-tenant probing while returning the
// canonical 404 not_found without existence leaks.
type CrossTenantLookup func(ctx context.Context, tokenID string) (ownerAccountID string, found bool, err error)

// Config configures the Cloud API push Handler.
type Config struct {
	// Repo persists tenant-scoped push_tokens rows (required for persistence).
	Repo ports.PushTokenRepo[corestore.PushToken]

	// Tx wraps multi-step repository writes in a SQL transaction when set.
	Tx ports.Tx

	// Commands enqueues durable bot-side push sync commands when a mutation
	// targets a paired bot device (device_id).
	Commands ports.Commands

	// Forwarder optionally forwards device-targeted requests over an active
	// tunnel session when Commands is nil. Returning ports.ErrBotOffline maps
	// to HTTP 503 bot_offline.
	Forwarder ports.Forwarder

	// Enforcer is the shared Casbin enforcer used for refusal telemetry.
	Enforcer *enforcer.Enforcer

	// Auditor records tamper-evident authorization refusal rows on cross-tenant
	// 404 lookups (omitting target resource/tenant names).
	Auditor enforcer.AuditRecorder

	// CrossTenantLookup detects whether a missing tokenId belongs to another
	// tenant account so a cross-tenant refusal audit row is written on 404.
	CrossTenantLookup CrossTenantLookup

	// IdempotencyRepo backs Idempotency-Key deduplication for push mutations.
	IdempotencyRepo ports.Repo[httpx.IdempotencyRecord]

	// Clock supplies UTC timestamps; defaults to ports.RealClock{}.
	Clock ports.Clock

	// NewID generates 26-char ULID identifiers; defaults to corestore.NewULID.
	NewID func() string

	// Logger receives structured `api.api_push` events (never push tokens or
	// refusal emails).
	Logger *slog.Logger
}

// Handler implements the strict-server methods for `registerPushToken` and
// `deletePushToken` backed by tenant-scoped repositories, Casbin enforcement,
// Idempotency-Key deduplication, and optional bot command enqueueing.
type Handler struct {
	repo              ports.PushTokenRepo[corestore.PushToken]
	tx                ports.Tx
	commands          ports.Commands
	forwarder         ports.Forwarder
	enforcer          *enforcer.Enforcer
	auditor           enforcer.AuditRecorder
	crossTenantLookup CrossTenantLookup
	idempotencyMW     *httpx.IdempotencyMiddleware
	clock             ports.Clock
	newID             func() string
	logger            *slog.Logger
}

// NewHandler constructs a Cloud API push Handler from cfg.
func NewHandler(cfg Config) *Handler {
	clk := cfg.Clock
	if clk == nil {
		clk = ports.RealClock{}
	}
	newID := cfg.NewID
	if newID == nil {
		newID = corestore.NewULID
	}
	logger := cfg.Logger
	if logger == nil {
		logger = slog.New(slog.DiscardHandler)
	}

	var idempMW *httpx.IdempotencyMiddleware
	if cfg.IdempotencyRepo != nil {
		idempMW = httpx.NewIdempotencyMiddleware(httpx.IdempotencyConfig{
			Repo:  cfg.IdempotencyRepo,
			Clock: clk,
		})
	}

	return &Handler{
		repo:              cfg.Repo,
		tx:                cfg.Tx,
		commands:          cfg.Commands,
		forwarder:         cfg.Forwarder,
		enforcer:          cfg.Enforcer,
		auditor:           cfg.Auditor,
		crossTenantLookup: cfg.CrossTenantLookup,
		idempotencyMW:     idempMW,
		clock:             clk,
		newID:             newID,
		logger:            logger,
	}
}

type commandCSeqContextKey struct{}

// withCommandCSeqSink attaches a pointer so strict-server handlers can report
// an enqueued command CSeq back to the HTTP adapter without polluting OpenAPI
// response bodies.
func withCommandCSeqSink(ctx context.Context, sink *int64) context.Context {
	return context.WithValue(ctx, commandCSeqContextKey{}, sink)
}

func recordCommandCSeq(ctx context.Context, cseq int64) {
	if cseq <= 0 {
		return
	}
	if sink, ok := ctx.Value(commandCSeqContextKey{}).(*int64); ok && sink != nil {
		*sink = cseq
	}
}

type deleteDeviceIDContextKey struct{}

func withDeleteDeviceID(ctx context.Context, deviceID string) context.Context {
	return context.WithValue(ctx, deleteDeviceIDContextKey{}, deviceID)
}

func deleteDeviceIDFromContext(ctx context.Context) string {
	if ctx == nil {
		return ""
	}
	v, _ := ctx.Value(deleteDeviceIDContextKey{}).(string)
	return v
}

// RegisterPushToken implements the strict-server contract for
// `POST /api/v1/push/tokens` (`registerPushToken`).
func (h *Handler) RegisterPushToken(ctx context.Context, request gen.RegisterPushTokenRequestObject) (gen.RegisterPushTokenResponseObject, error) {
	principal, ok := enforcer.PrincipalFromContext(ctx)
	if !ok || strings.TrimSpace(principal.AccountID) == "" || strings.TrimSpace(principal.UserID) == "" {
		h.logEvent(ctx, "", "unauthenticated")
		return gen.RegisterPushToken401ApplicationProblemPlusJSONResponse{
			UnauthorizedApplicationProblemPlusJSONResponse: gen.UnauthorizedApplicationProblemPlusJSONResponse(problemResponse(
				ctx, http.StatusUnauthorized, httpx.CodeInvalidCredentials, "invalid credentials", "",
			)),
		}, nil
	}

	if request.Body == nil {
		h.logEvent(ctx, principal.AccountID, "invalid_request")
		return gen.RegisterPushToken400ApplicationProblemPlusJSONResponse{
			BadRequestApplicationProblemPlusJSONResponse: gen.BadRequestApplicationProblemPlusJSONResponse(problemResponse(
				ctx, http.StatusBadRequest, httpx.CodeInvalidRequest, "request body is required", "",
			)),
		}, nil
	}

	platform, token, deviceID, fieldErr := validateRegisterRequest(request.Body)
	if fieldErr != nil {
		h.logEvent(ctx, principal.AccountID, "validation_failed")
		return gen.RegisterPushToken422ApplicationProblemPlusJSONResponse{
			ValidationApplicationProblemPlusJSONResponse: gen.ValidationApplicationProblemPlusJSONResponse(problemResponse(
				ctx, http.StatusUnprocessableEntity, httpx.CodeValidationFailed, fieldErr.Error(), fieldErr.Pointer(),
			)),
		}, nil
	}

	if h.repo == nil {
		h.logEvent(ctx, principal.AccountID, "unavailable")
		return gen.RegisterPushToken503ApplicationProblemPlusJSONResponse{
			UnavailableApplicationProblemPlusJSONResponse: gen.UnavailableApplicationProblemPlusJSONResponse(problemResponse(
				ctx, http.StatusServiceUnavailable, httpx.CodeUnavailable, "push token store unavailable", "",
			)),
		}, nil
	}

	tenantCtx := ports.WithAccount(ctx, principal.AccountID)

	var persisted corestore.PushToken
	var enqueuedCSeq int64

	runWrite := func(workCtx context.Context) error {
		existing, found, err := h.findOwnToken(workCtx, principal.UserID, token)
		if err != nil {
			return err
		}
		if found {
			if existing.Platform != platform {
				existing.Platform = platform
				if err := h.repo.Put(workCtx, existing); err != nil {
					return err
				}
			}
			persisted = existing
		} else {
			rec := corestore.PushToken{
				ID:        h.newID(),
				AccountID: principal.AccountID,
				UserID:    principal.UserID,
				Platform:  platform,
				Token:     token,
				CreatedAt: h.clock.Now().UTC(),
			}
			if err := h.repo.Put(workCtx, rec); err != nil {
				return err
			}
			persisted = rec
		}

		if deviceID != "" && h.commands != nil {
			payloadBytes, err := json.Marshal(RegisterPushTokenCommandPayload{
				ID:        persisted.ID,
				UserID:    persisted.UserID,
				Platform:  persisted.Platform,
				CreatedAt: persisted.CreatedAt.UTC(),
			})
			if err != nil {
				return err
			}
			cmd, err := h.commands.Enqueue(workCtx, deviceID, CommandRegisterPushToken, payloadBytes)
			if err != nil {
				return err
			}
			enqueuedCSeq = cmd.CSeq
		}
		return nil
	}

	var err error
	if h.tx != nil {
		err = h.tx.InTx(tenantCtx, runWrite)
	} else {
		err = runWrite(tenantCtx)
	}
	if err != nil {
		return h.mapRegisterError(ctx, principal.AccountID, err), nil
	}

	if enqueuedCSeq > 0 {
		recordCommandCSeq(ctx, enqueuedCSeq)
	}

	h.logEvent(ctx, principal.AccountID, "registered")
	return gen.RegisterPushToken200JSONResponse{
		Body:    toGenPushToken(persisted),
		Headers: registerSuccessHeaders(),
	}, nil
}

// DeletePushToken implements the strict-server contract for
// `DELETE /api/v1/push/tokens/{tokenId}` (`deletePushToken`).
func (h *Handler) DeletePushToken(ctx context.Context, request gen.DeletePushTokenRequestObject) (gen.DeletePushTokenResponseObject, error) {
	principal, ok := enforcer.PrincipalFromContext(ctx)
	if !ok || strings.TrimSpace(principal.AccountID) == "" || strings.TrimSpace(principal.UserID) == "" {
		h.logEvent(ctx, "", "unauthenticated")
		return gen.DeletePushToken401ApplicationProblemPlusJSONResponse{
			UnauthorizedApplicationProblemPlusJSONResponse: gen.UnauthorizedApplicationProblemPlusJSONResponse(problemResponse(
				ctx, http.StatusUnauthorized, httpx.CodeInvalidCredentials, "invalid credentials", "",
			)),
		}, nil
	}

	tokenID, fieldErr := validateTokenID(request.TokenId)
	if fieldErr != nil {
		h.logEvent(ctx, principal.AccountID, "validation_failed")
		return gen.DeletePushToken422ApplicationProblemPlusJSONResponse{
			ValidationApplicationProblemPlusJSONResponse: gen.ValidationApplicationProblemPlusJSONResponse(problemResponse(
				ctx, http.StatusUnprocessableEntity, httpx.CodeValidationFailed, fieldErr.Error(), fieldErr.Pointer(),
			)),
		}, nil
	}

	deviceID := strings.TrimSpace(deleteDeviceIDFromContext(ctx))
	if deviceID != "" && !corestore.IsValidULID(deviceID) {
		h.logEvent(ctx, principal.AccountID, "validation_failed")
		return gen.DeletePushToken422ApplicationProblemPlusJSONResponse{
			ValidationApplicationProblemPlusJSONResponse: gen.ValidationApplicationProblemPlusJSONResponse(problemResponse(
				ctx, http.StatusUnprocessableEntity, httpx.CodeValidationFailed, "device_id must be a valid 26-character ULID", "/device_id",
			)),
		}, nil
	}

	if h.repo == nil {
		h.logEvent(ctx, principal.AccountID, "unavailable")
		return gen.DeletePushToken503ApplicationProblemPlusJSONResponse{
			UnavailableApplicationProblemPlusJSONResponse: gen.UnavailableApplicationProblemPlusJSONResponse(problemResponse(
				ctx, http.StatusServiceUnavailable, httpx.CodeUnavailable, "push token store unavailable", "",
			)),
		}, nil
	}

	tenantCtx := ports.WithAccount(ctx, principal.AccountID)

	existing, err := h.repo.Get(tenantCtx, tokenID)
	if err != nil {
		if errors.Is(err, ports.ErrNotFound) {
			h.auditIfCrossTenant(ctx, principal, tokenID)
			h.logEvent(ctx, principal.AccountID, "not_found")
			return gen.DeletePushToken404ApplicationProblemPlusJSONResponse{
				NotFoundApplicationProblemPlusJSONResponse: gen.NotFoundApplicationProblemPlusJSONResponse(problemResponse(
					ctx, http.StatusNotFound, httpx.CodeNotFound, "resource not found", "",
				)),
			}, nil
		}
		return h.mapDeleteError(ctx, principal.AccountID, err), nil
	}

	if existing.UserID != principal.UserID {
		h.recordRefusal(ctx, principal, "owner_mismatch", http.StatusNotFound)
		h.logEvent(ctx, principal.AccountID, "owner_mismatch_not_found")
		return gen.DeletePushToken404ApplicationProblemPlusJSONResponse{
			NotFoundApplicationProblemPlusJSONResponse: gen.NotFoundApplicationProblemPlusJSONResponse(problemResponse(
				ctx, http.StatusNotFound, httpx.CodeNotFound, "resource not found", "",
			)),
		}, nil
	}

	var enqueuedCSeq int64
	runDelete := func(workCtx context.Context) error {
		if err := h.repo.Delete(workCtx, tokenID); err != nil {
			return err
		}
		if deviceID != "" && h.commands != nil {
			payloadBytes, err := json.Marshal(DeletePushTokenCommandPayload{
				TokenID: tokenID,
				UserID:  principal.UserID,
			})
			if err != nil {
				return err
			}
			cmd, err := h.commands.Enqueue(workCtx, deviceID, CommandDeletePushToken, payloadBytes)
			if err != nil {
				return err
			}
			enqueuedCSeq = cmd.CSeq
		}
		return nil
	}

	if h.tx != nil {
		err = h.tx.InTx(tenantCtx, runDelete)
	} else {
		err = runDelete(tenantCtx)
	}
	if err != nil {
		return h.mapDeleteError(ctx, principal.AccountID, err), nil
	}

	if enqueuedCSeq > 0 {
		recordCommandCSeq(ctx, enqueuedCSeq)
	}

	h.logEvent(ctx, principal.AccountID, "deleted")
	return gen.DeletePushToken204Response{
		Headers: deleteSuccessHeaders(),
	}, nil
}

// ServeRegisterPushToken adapts HTTP requests for `POST /api/v1/push/tokens`
// onto RegisterPushToken with Idempotency-Key deduplication and tunnel
// forwarding support.
func (h *Handler) ServeRegisterPushToken(w http.ResponseWriter, r *http.Request, params gen.RegisterPushTokenParams) {
	coreHandler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body gen.RegisterPushTokenJSONRequestBody
		if err := decodeStrictJSON(r.Body, &body); err != nil {
			h.logEvent(r.Context(), accountIDFromCtx(r.Context()), "invalid_request")
			httpx.ErrorContext(w, r.Context(), http.StatusBadRequest, httpx.CodeInvalidRequest, err)
			return
		}

		// When a device_id is targeted, Commands is absent, and a Forwarder is
		// configured, forward live over the tunnel (503 bot_offline if offline).
		if body.DeviceId != nil && strings.TrimSpace(*body.DeviceId) != "" && h.commands == nil && h.forwarder != nil {
			deviceID := strings.TrimSpace(*body.DeviceId)
			if !corestore.IsValidULID(deviceID) {
				h.logEvent(r.Context(), accountIDFromCtx(r.Context()), "validation_failed")
				httpx.FromError(w, r, &httpx.FieldError{Field: "/device_id", Message: "device_id must be a valid 26-character ULID"})
				return
			}
			if err := h.forwarder.Forward(w, r, deviceID); err != nil {
				h.logEvent(r.Context(), accountIDFromCtx(r.Context()), "forward_failed")
				httpx.FromError(w, r, err)
				return
			}
			return
		}

		var cseq int64
		ctx := withCommandCSeqSink(r.Context(), &cseq)
		resp, err := h.RegisterPushToken(ctx, gen.RegisterPushTokenRequestObject{
			Params: params,
			Body:   &body,
		})
		if err != nil {
			httpx.FromError(w, r, err)
			return
		}
		if cseq > 0 {
			w.Header().Set(HeaderCommandCSeq, strconv.FormatInt(cseq, 10))
		}
		if err := resp.VisitRegisterPushTokenResponse(w); err != nil {
			httpx.FromError(w, r, err)
		}
	})

	if h.idempotencyMW != nil {
		h.idempotencyMW.Middleware(coreHandler).ServeHTTP(w, r)
		return
	}
	coreHandler.ServeHTTP(w, r)
}

// ServeDeletePushToken adapts HTTP requests for
// `DELETE /api/v1/push/tokens/{tokenId}` onto DeletePushToken with
// Idempotency-Key deduplication and tunnel forwarding support.
func (h *Handler) ServeDeletePushToken(w http.ResponseWriter, r *http.Request, tokenId string, params gen.DeletePushTokenParams) {
	coreHandler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		deviceID := strings.TrimSpace(r.URL.Query().Get("device_id"))
		if deviceID != "" && h.commands == nil && h.forwarder != nil {
			if !corestore.IsValidULID(deviceID) {
				h.logEvent(r.Context(), accountIDFromCtx(r.Context()), "validation_failed")
				httpx.FromError(w, r, &httpx.FieldError{Field: "/device_id", Message: "device_id must be a valid 26-character ULID"})
				return
			}
			if err := h.forwarder.Forward(w, r, deviceID); err != nil {
				h.logEvent(r.Context(), accountIDFromCtx(r.Context()), "forward_failed")
				httpx.FromError(w, r, err)
				return
			}
			return
		}

		var cseq int64
		ctx := withCommandCSeqSink(r.Context(), &cseq)
		if deviceID != "" {
			ctx = withDeleteDeviceID(ctx, deviceID)
		}
		resp, err := h.DeletePushToken(ctx, gen.DeletePushTokenRequestObject{
			TokenId: tokenId,
			Params:  params,
		})
		if err != nil {
			httpx.FromError(w, r, err)
			return
		}
		if cseq > 0 {
			w.Header().Set(HeaderCommandCSeq, strconv.FormatInt(cseq, 10))
		}
		if err := resp.VisitDeletePushTokenResponse(w); err != nil {
			httpx.FromError(w, r, err)
		}
	})

	if h.idempotencyMW != nil {
		h.idempotencyMW.Middleware(coreHandler).ServeHTTP(w, r)
		return
	}
	coreHandler.ServeHTTP(w, r)
}

func (h *Handler) findOwnToken(ctx context.Context, userID, rawToken string) (corestore.PushToken, bool, error) {
	cursor := ""
	for {
		page, err := h.repo.List(ctx, ports.ListOpts{
			Cursor: cursor,
			Limit:  ports.MaxPageLimit,
			Filter: map[string]string{"user_id": userID},
		})
		if err != nil {
			return corestore.PushToken{}, false, err
		}
		for _, item := range page.Items {
			if item.Token == rawToken {
				return item, true, nil
			}
		}
		if page.NextCursor == "" {
			return corestore.PushToken{}, false, nil
		}
		cursor = page.NextCursor
	}
}

func (h *Handler) auditIfCrossTenant(ctx context.Context, principal enforcer.Principal, tokenID string) {
	if h.crossTenantLookup == nil {
		return
	}
	ownerAcct, found, err := h.crossTenantLookup(ctx, tokenID)
	if err != nil || !found {
		return
	}
	if strings.TrimSpace(ownerAcct) != "" && !strings.EqualFold(ownerAcct, principal.AccountID) {
		h.recordRefusal(ctx, principal, "cross_tenant", http.StatusNotFound)
	}
}

func (h *Handler) recordRefusal(ctx context.Context, principal enforcer.Principal, reason string, status int) {
	if h.auditor == nil {
		return
	}
	_ = h.auditor.RecordAuthzRefusal(ctx, enforcer.RefusalAuditEvent{
		At:        h.clock.Now().UTC(),
		AccountID: principal.AccountID,
		Actor:     principal.Subject,
		Obj:       authzObj,
		Act:       authzAct,
		Operation: "deletePushToken",
		Target:    authzObj,
		Outcome:   "deny",
		Reason:    reason,
		Status:    status,
	})
}

func (h *Handler) mapRegisterError(ctx context.Context, accountID string, err error) gen.RegisterPushTokenResponseObject {
	switch {
	case errors.Is(err, ports.ErrInvalidInput):
		h.logEvent(ctx, accountID, "validation_failed")
		return gen.RegisterPushToken422ApplicationProblemPlusJSONResponse{
			ValidationApplicationProblemPlusJSONResponse: gen.ValidationApplicationProblemPlusJSONResponse(problemResponse(
				ctx, http.StatusUnprocessableEntity, httpx.CodeValidationFailed, "validation failed", "",
			)),
		}
	case errors.Is(err, ports.ErrConflict):
		h.logEvent(ctx, accountID, "conflict")
		return gen.RegisterPushToken409ApplicationProblemPlusJSONResponse{
			ConflictApplicationProblemPlusJSONResponse: gen.ConflictApplicationProblemPlusJSONResponse(problemResponse(
				ctx, http.StatusConflict, httpx.CodeConflict, "push token already registered", "",
			)),
		}
	case errors.Is(err, ports.ErrBotOffline):
		h.logEvent(ctx, accountID, "bot_offline")
		return gen.RegisterPushToken503ApplicationProblemPlusJSONResponse{
			UnavailableApplicationProblemPlusJSONResponse: gen.UnavailableApplicationProblemPlusJSONResponse(problemResponse(
				ctx, http.StatusServiceUnavailable, httpx.CodeBotOffline, "bot offline", "",
			)),
		}
	case errors.Is(err, ports.ErrProviderUnavailable):
		h.logEvent(ctx, accountID, "unavailable")
		return gen.RegisterPushToken503ApplicationProblemPlusJSONResponse{
			UnavailableApplicationProblemPlusJSONResponse: gen.UnavailableApplicationProblemPlusJSONResponse(problemResponse(
				ctx, http.StatusServiceUnavailable, httpx.CodeUnavailable, "service unavailable", "",
			)),
		}
	case errors.Is(err, ports.ErrNotFound):
		h.logEvent(ctx, accountID, "not_found")
		return gen.RegisterPushToken404ApplicationProblemPlusJSONResponse{
			NotFoundApplicationProblemPlusJSONResponse: gen.NotFoundApplicationProblemPlusJSONResponse(problemResponse(
				ctx, http.StatusNotFound, httpx.CodeNotFound, "resource not found", "",
			)),
		}
	default:
		h.logEvent(ctx, accountID, "internal_error")
		return gen.RegisterPushToken500ApplicationProblemPlusJSONResponse{
			InternalApplicationProblemPlusJSONResponse: gen.InternalApplicationProblemPlusJSONResponse(problemResponse(
				ctx, http.StatusInternalServerError, httpx.CodeInternal, "internal server error", "",
			)),
		}
	}
}

func (h *Handler) mapDeleteError(ctx context.Context, accountID string, err error) gen.DeletePushTokenResponseObject {
	switch {
	case errors.Is(err, ports.ErrNotFound):
		h.logEvent(ctx, accountID, "not_found")
		return gen.DeletePushToken404ApplicationProblemPlusJSONResponse{
			NotFoundApplicationProblemPlusJSONResponse: gen.NotFoundApplicationProblemPlusJSONResponse(problemResponse(
				ctx, http.StatusNotFound, httpx.CodeNotFound, "resource not found", "",
			)),
		}
	case errors.Is(err, ports.ErrInvalidInput):
		h.logEvent(ctx, accountID, "validation_failed")
		return gen.DeletePushToken422ApplicationProblemPlusJSONResponse{
			ValidationApplicationProblemPlusJSONResponse: gen.ValidationApplicationProblemPlusJSONResponse(problemResponse(
				ctx, http.StatusUnprocessableEntity, httpx.CodeValidationFailed, "validation failed", "",
			)),
		}
	case errors.Is(err, ports.ErrBotOffline):
		h.logEvent(ctx, accountID, "bot_offline")
		return gen.DeletePushToken503ApplicationProblemPlusJSONResponse{
			UnavailableApplicationProblemPlusJSONResponse: gen.UnavailableApplicationProblemPlusJSONResponse(problemResponse(
				ctx, http.StatusServiceUnavailable, httpx.CodeBotOffline, "bot offline", "",
			)),
		}
	case errors.Is(err, ports.ErrProviderUnavailable):
		h.logEvent(ctx, accountID, "unavailable")
		return gen.DeletePushToken503ApplicationProblemPlusJSONResponse{
			UnavailableApplicationProblemPlusJSONResponse: gen.UnavailableApplicationProblemPlusJSONResponse(problemResponse(
				ctx, http.StatusServiceUnavailable, httpx.CodeUnavailable, "service unavailable", "",
			)),
		}
	default:
		h.logEvent(ctx, accountID, "internal_error")
		return gen.DeletePushToken500ApplicationProblemPlusJSONResponse{
			InternalApplicationProblemPlusJSONResponse: gen.InternalApplicationProblemPlusJSONResponse(problemResponse(
				ctx, http.StatusInternalServerError, httpx.CodeInternal, "internal server error", "",
			)),
		}
	}
}

func (h *Handler) logEvent(ctx context.Context, accountID, outcome string) {
	if h.logger == nil {
		return
	}
	h.logger.LogAttrs(ctx, slog.LevelInfo, LogEvent,
		slog.String("account_id", accountID),
		slog.String("bot_id", ""),
		slog.String("run_id", ""),
		slog.String("outcome", outcome),
	)
}

func validateRegisterRequest(req *gen.RegisterPushTokenJSONRequestBody) (platform, token, deviceID string, fieldErr *httpx.FieldError) {
	if req == nil {
		return "", "", "", &httpx.FieldError{Field: "/platform", Message: "platform is required (must be one of: apns, fcm, web)"}
	}
	if req.Platform == nil || strings.TrimSpace(*req.Platform) == "" {
		return "", "", "", &httpx.FieldError{Field: "/platform", Message: "platform is required (must be one of: apns, fcm, web)"}
	}
	platform = strings.ToLower(strings.TrimSpace(*req.Platform))
	if !gen.PushTokenPlatform(platform).Valid() {
		return "", "", "", &httpx.FieldError{Field: "/platform", Message: "platform must be one of: apns, fcm, web"}
	}

	if req.Token == nil || strings.TrimSpace(*req.Token) == "" {
		return "", "", "", &httpx.FieldError{Field: "/token", Message: "token is required"}
	}
	token = strings.TrimSpace(*req.Token)
	if len(token) > MaxPushTokenLength || containsControlChar(token) {
		return "", "", "", &httpx.FieldError{Field: "/token", Message: "token is invalid"}
	}

	if req.DeviceId != nil && strings.TrimSpace(*req.DeviceId) != "" {
		deviceID = strings.TrimSpace(*req.DeviceId)
		if !corestore.IsValidULID(deviceID) {
			return "", "", "", &httpx.FieldError{Field: "/device_id", Message: "device_id must be a valid 26-character ULID"}
		}
	}

	return platform, token, deviceID, nil
}

func validateTokenID(raw string) (string, *httpx.FieldError) {
	id := strings.TrimSpace(raw)
	if id == "" || len(id) > 128 || containsControlChar(id) || strings.ContainsAny(id, "/\\") {
		return "", &httpx.FieldError{Field: "/tokenId", Message: "tokenId must be a non-empty push token identifier"}
	}
	return id, nil
}

func containsControlChar(s string) bool {
	for i := 0; i < len(s); i++ {
		if s[i] < 0x20 || s[i] == 0x7f {
			return true
		}
	}
	return false
}

func decodeStrictJSON(r io.Reader, dst any) error {
	if r == nil {
		return errors.New("request body is required")
	}
	dec := json.NewDecoder(r)
	if err := dec.Decode(dst); err != nil {
		if errors.Is(err, io.EOF) {
			return errors.New("request body is required")
		}
		return fmt.Errorf("invalid JSON body: %w", err)
	}
	var trailing any
	if err := dec.Decode(&trailing); err != io.EOF {
		return errors.New("unexpected trailing data after JSON body")
	}
	return nil
}

func toGenPushToken(rec corestore.PushToken) gen.PushToken {
	return gen.PushToken{
		Id:        rec.ID,
		UserId:    rec.UserID,
		Platform:  gen.PushTokenPlatform(rec.Platform),
		CreatedAt: rec.CreatedAt.UTC(),
	}
}

func registerSuccessHeaders() gen.RegisterPushToken200ResponseHeaders {
	noStore := "no-store"
	ver := buildinfo.FullVersion()
	commit := buildinfo.ShortHash()
	return gen.RegisterPushToken200ResponseHeaders{
		CacheControl: &noStore,
		XHugoVersion: &ver,
		XHugoCommit:  &commit,
	}
}

func deleteSuccessHeaders() gen.DeletePushToken204ResponseHeaders {
	noStore := "no-store"
	ver := buildinfo.FullVersion()
	commit := buildinfo.ShortHash()
	return gen.DeletePushToken204ResponseHeaders{
		CacheControl: &noStore,
		XHugoVersion: &ver,
		XHugoCommit:  &commit,
	}
}

func problemResponse(ctx context.Context, status int, code, detail, pointer string) gen.Problem {
	title := http.StatusText(status)
	if title == "" {
		title = "Error"
	}
	p := gen.Problem{
		Type:   httpx.DefaultProblemType,
		Title:  title,
		Status: status,
		Code:   code,
	}
	if detail != "" {
		d := detail
		p.Detail = &d
	}
	if pointer != "" {
		ptr := pointer
		p.Pointer = &ptr
	}
	if tid := httpx.TraceIDFromContext(ctx); tid != "" {
		t := tid
		p.TraceId = &t
	}
	return p
}

func accountIDFromCtx(ctx context.Context) string {
	if p, ok := enforcer.PrincipalFromContext(ctx); ok && p.AccountID != "" {
		return p.AccountID
	}
	if acct, ok := ports.AccountFromContext(ctx); ok {
		return acct
	}
	return ""
}

// NewGORMCrossTenantLookup returns a CrossTenantLookup backed by db.
func NewGORMCrossTenantLookup(db *gorm.DB) CrossTenantLookup {
	if db == nil {
		return nil
	}
	return func(ctx context.Context, tokenID string) (string, bool, error) {
		var row struct {
			AccountID string `gorm:"column:account_id"`
		}
		err := db.WithContext(ctx).
			Table((corestore.PushToken{}).TableName()).
			Select("account_id").
			Where("id = ?", tokenID).
			Take(&row).Error
		if err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return "", false, nil
			}
			return "", false, err
		}
		return strings.TrimSpace(row.AccountID), true, nil
	}
}

// pushServer wraps a base gen.ServerInterface to serve RegisterPushToken and
// DeletePushToken while delegating every other OpenAPI operation to base.
type pushServer struct {
	gen.ServerInterface
	handler *Handler

	base gen.ServerInterface
	app  *app.App
	once sync.Once
}

// WrapServer composes h onto base so RegisterPushToken and DeletePushToken are
// served by h while every other operation delegates to base (defaulting to
// gen.Unimplemented{}).
func WrapServer(base gen.ServerInterface, h *Handler) gen.ServerInterface {
	s := newPushServer(base, h, nil)
	s.resolve()
	return s
}

func newPushServer(base gen.ServerInterface, h *Handler, a *app.App) *pushServer {
	if prev, ok := base.(*pushServer); ok {
		base = prev.base
		if a == nil {
			a = prev.app
		}
	}
	return &pushServer{handler: h, base: base, app: a}
}

func (s *pushServer) resolve() {
	s.once.Do(func() {
		switch {
		case s.base != nil:
			s.ServerInterface = s.base
		case s.app != nil && s.app.StrictServer != nil:
			s.ServerInterface = gen.NewStrictHandlerWithOptions(s.app.StrictServer, s.app.StrictMiddlewares, gen.StrictHTTPServerOptions{
				RequestErrorHandlerFunc: func(w http.ResponseWriter, r *http.Request, err error) {
					httpx.ErrorContext(w, r.Context(), http.StatusBadRequest, httpx.CodeInvalidRequest, err)
				},
				ResponseErrorHandlerFunc: func(w http.ResponseWriter, r *http.Request, err error) {
					httpx.FromError(w, r, err)
				},
			})
		default:
			s.ServerInterface = gen.Unimplemented{}
		}
	})
}

func (s *pushServer) resolveMiddleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		s.resolve()
		next.ServeHTTP(w, r)
	})
}

func (s *pushServer) RegisterPushToken(w http.ResponseWriter, r *http.Request, params gen.RegisterPushTokenParams) {
	s.handler.ServeRegisterPushToken(w, r, params)
}

func (s *pushServer) DeletePushToken(w http.ResponseWriter, r *http.Request, tokenId string, params gen.DeletePushTokenParams) {
	s.handler.ServeDeletePushToken(w, r, tokenId, params)
}

// WireApp wires the Cloud API push handlers (`POST /api/v1/push/tokens` and
// `DELETE /api/v1/push/tokens/{tokenId}`) onto hugo-cloud's API App from
// `cmd/hugo-cloud/wire.go` whenever `core.store` / `core.push_tokens` are
// registered.
func WireApp(a *app.App) {
	if a == nil || a.Config.Role != app.RoleAPI || a.Repos == nil {
		return
	}

	var repo ports.PushTokenRepo[corestore.PushToken]
	if rawRepo, ok := a.Repos.Lookup("core.push_tokens"); ok {
		if r, ok := rawRepo.(ports.PushTokenRepo[corestore.PushToken]); ok && r != nil {
			repo = r
		}
	}

	var store *corestore.Store
	if rawStore, ok := a.Repos.Lookup("core.store"); ok {
		if s, ok := rawStore.(*corestore.Store); ok && s != nil {
			store = s
			if repo == nil {
				repo = s.PushTokens()
			}
		}
	}
	if repo == nil {
		return
	}

	var enf *enforcer.Enforcer
	if rawEnf, ok := a.Repos.Lookup("authz.enforcer"); ok {
		if e, ok := rawEnf.(*enforcer.Enforcer); ok {
			enf = e
		}
	}

	var auditor enforcer.AuditRecorder
	var crossTenant CrossTenantLookup
	if store != nil && store.DB() != nil {
		crossTenant = NewGORMCrossTenantLookup(store.DB())
		if appStore, err := approvals.OpenGORM(store.DB(), approvals.WithLogger(a.Logger), approvals.WithClock(a.Clock)); err == nil {
			auditor = enforcer.NewAuditChainAdapter(appStore.AuditChain())
		}
	}

	idempRepo := a.Repos.Idempotency
	if idempRepo == nil {
		idempRepo = fakes.NewMemoryRepo(httpx.IdempotencyRecordID, fakes.WithClone(httpx.CloneIdempotencyRecord))
	}

	tx := a.Tx
	if tx == nil && store != nil {
		tx = store
	}

	h := NewHandler(Config{
		Repo:              repo,
		Tx:                tx,
		Commands:          a.Commands,
		Forwarder:         a.Forwarder,
		Enforcer:          enf,
		Auditor:           auditor,
		CrossTenantLookup: crossTenant,
		IdempotencyRepo:   idempRepo,
		Clock:             a.Clock,
		Logger:            a.Logger,
	})

	srv := newPushServer(a.Server, h, a)
	if a.Server != nil {
		srv.resolve()
	} else {
		a.APIMiddlewares = append(a.APIMiddlewares, srv.resolveMiddleware)
	}
	a.Server = srv
	a.Repos.Register("api.push.handler", h)
}
