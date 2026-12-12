// Package assignments implements the HUGO Cloud A2A assignments & delegation
// board HTTP API (`listAssignments`, `createAssignment`, `getAssignment`,
// `cancelAssignment`) using generated OpenAPI/AsyncAPI types, Casbin
// authorization, structured payload/artifact handoffs, audit-on-refusal, and
// cross-device command routing to the assignee bot's active lease holder.
package assignments

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/codes"
	"go.opentelemetry.io/otel/trace"
	tracenoop "go.opentelemetry.io/otel/trace/noop"

	"github.com/hugo-ai/hugo/api/gen"
	"github.com/hugo-ai/hugo/internal/authz/enforcer"
	"github.com/hugo-ai/hugo/internal/buildinfo"
	"github.com/hugo-ai/hugo/internal/cloud/lease"
	"github.com/hugo-ai/hugo/internal/httpx"
	"github.com/hugo-ai/hugo/internal/policy/audit"
	"github.com/hugo-ai/hugo/internal/roster/delegate"
	"github.com/hugo-ai/hugo/internal/store/capabilities"
	"github.com/hugo-ai/hugo/internal/telemetry"
	"github.com/hugo-ai/hugo/pkg/ports"
)

const (
	// LogEvent is the canonical structured log event name for CAP-A2A-API.
	LogEvent = "cap.cap_a2a_api"

	// TopicAssignmentCreated is the AsyncAPI event topic for assignment.created.
	TopicAssignmentCreated = string(gen.EventTypeAssignmentCreated)
	// TopicAssignmentUpdated is the AsyncAPI event topic for assignment.updated.
	TopicAssignmentUpdated = string(gen.EventTypeAssignmentUpdated)
	// TopicAssignmentCompleted is the AsyncAPI event topic for assignment.completed.
	TopicAssignmentCompleted = string(gen.EventTypeAssignmentCompleted)

	// CommandAssignmentCreated is the cloud-to-bot command type routed to the
	// assignee bot's active lease holder when a new assignment is created.
	CommandAssignmentCreated = "assignment.created"
	// CommandAssignmentCancelled is the cloud-to-bot command type routed to the
	// assignee bot's active lease holder when an active assignment is cancelled.
	CommandAssignmentCancelled = "assignment.cancelled"

	defaultListLimit       = 50
	maxListLimit           = 200
	maxPayloadBytes        = 256 * 1024
	maxIdempotencyCache    = 2048
	cloudDeviceIDDefault   = "cloud-api"
	rollbackCleanupTimeout = 5 * time.Second
)

// PayloadStore persists and retrieves the 5 expand-only structured A2A handoff
// columns on `assignments` (`payload`, `artifact_refs`, `result_data`,
// `result_artifacts`, `delegated_by_user_id`). Satisfied by
// `*capabilities.AssignmentPayloadRepo` and hermetic test doubles.
type PayloadStore interface {
	Get(ctx context.Context, assignmentID string) (capabilities.AssignmentPayload, error)
	Update(ctx context.Context, p capabilities.AssignmentPayload) error
}

// LeaseLookup resolves a bot's currently active, unexpired lease holder for
// cross-device command dispatch. Satisfied by `*lease.Manager` and test doubles.
type LeaseLookup interface {
	Current(ctx context.Context, botID string) (lease.Lease, bool, error)
}

// AssignmentCleaner removes a newly created assignment row when a subsequent
// persistence or routing step fails so partial rows are never left orphaned.
// Satisfied by `*bots.AssignmentRepo`.
type AssignmentCleaner interface {
	Delete(ctx context.Context, id string) error
}

// Config configures the cloud A2A assignments HTTP handler.
type Config struct {
	// Enforcer evaluates Casbin decisions (`assignment:read|write`, `bot:delegate`).
	Enforcer *enforcer.Enforcer

	// Delegate executes core A2A assignment persistence, tenant isolation,
	// delegation depth clamping, secret scrubbing, and bot_grants verification.
	Delegate *delegate.Service

	// Payloads persists and reads structured JSON payload / artifact_refs columns.
	Payloads PayloadStore

	// Cleaner deletes newly created assignment rows during compensating rollback
	// if payload persistence or active-lease command enqueueing fails.
	Cleaner AssignmentCleaner

	// Leases resolves the assignee bot's active device lease holder for routing.
	Leases LeaseLookup

	// Commands enqueues ordered cloud-to-bot delivery and cancellation commands.
	Commands ports.Commands

	// Bus publishes canonical AsyncAPI EventEnvelopes (`assignment.created`,
	// `assignment.updated`, `assignment.completed`).
	Bus ports.Bus

	// Auditor records authorization and delegation-grant refusal audit rows.
	Auditor enforcer.AuditRecorder

	// PolicyAudit optionally records structured audit rows directly into the
	// hash-chained `audit_events` table via `internal/policy/audit`.
	PolicyAudit *audit.Recorder

	// Clock supplies timestamps. Defaults to ports.RealClock{}.
	Clock ports.Clock

	// Telemetry supplies OTel tracer and logger providers.
	Telemetry *telemetry.Providers

	// Logger overrides the structured logger used for cap.cap_a2a_api events.
	Logger *slog.Logger

	// KnownSecrets optionally supplies tenant/runtime secret values scrubbed
	// before persistence, command routing, or event emission.
	KnownSecrets func() []string

	// CloudDeviceID identifies this cloud API instance on emitted EventEnvelopes.
	CloudDeviceID string
}

// Handler implements the strict-server handlers for the four A2A assignment
// OpenAPI operations (`listAssignments`, `createAssignment`, `getAssignment`,
// `cancelAssignment`).
type Handler struct {
	enforcer          *enforcer.Enforcer
	delegate          *delegate.Service
	payloads          PayloadStore
	cleaner           AssignmentCleaner
	leases            LeaseLookup
	commands          ports.Commands
	bus               ports.Bus
	auditor           enforcer.AuditRecorder
	policyAudit       *audit.Recorder
	clock             ports.Clock
	tracer            trace.Tracer
	logger            *slog.Logger
	knownSecrets      func() []string
	cloudDeviceID     string
	unavailableReason string

	eventSeq atomic.Int64

	idemMu        sync.Mutex
	idem          map[string]idemRecord
	idemRollbacks map[string]int
}

type idemRecord struct {
	hash     string
	response gen.Assignment
}

// NewHandler validates cfg and returns a configured A2A assignments Handler.
func NewHandler(cfg Config) (*Handler, error) {
	if cfg.Enforcer == nil {
		return nil, fmt.Errorf("%w: enforcer is required", ports.ErrInvalidInput)
	}
	if cfg.Delegate == nil {
		return nil, fmt.Errorf("%w: delegate service is required", ports.ErrInvalidInput)
	}
	if cfg.Cleaner == nil {
		return nil, fmt.Errorf("%w: assignment cleaner is required", ports.ErrInvalidInput)
	}
	if cfg.PolicyAudit == nil && cfg.Auditor == nil {
		return nil, fmt.Errorf("%w: audit recorder (PolicyAudit or Auditor) is required", ports.ErrInvalidInput)
	}
	clk := cfg.Clock
	if clk == nil {
		clk = ports.RealClock{}
	}
	logger := cfg.Logger
	if logger == nil {
		if cfg.Telemetry != nil && cfg.Telemetry.Logger != nil {
			logger = cfg.Telemetry.Logger
		} else {
			logger = slog.New(slog.DiscardHandler)
		}
	}
	var tracer trace.Tracer = tracenoop.NewTracerProvider().Tracer("hugo.cloud.api.assignments")
	if cfg.Telemetry != nil && cfg.Telemetry.TracerProvider != nil {
		tracer = cfg.Telemetry.TracerProvider.Tracer("hugo.cloud.api.assignments")
	}
	deviceID := strings.TrimSpace(cfg.CloudDeviceID)
	if deviceID == "" {
		deviceID = cloudDeviceIDDefault
	}
	return &Handler{
		enforcer:      cfg.Enforcer,
		delegate:      cfg.Delegate,
		payloads:      cfg.Payloads,
		cleaner:       cfg.Cleaner,
		leases:        cfg.Leases,
		commands:      cfg.Commands,
		bus:           cfg.Bus,
		auditor:       cfg.Auditor,
		policyAudit:   cfg.PolicyAudit,
		clock:         clk,
		tracer:        tracer,
		logger:        logger,
		knownSecrets:  cfg.KnownSecrets,
		cloudDeviceID: deviceID,
		idem:          make(map[string]idemRecord),
		idemRollbacks: make(map[string]int),
	}, nil
}

// newUnavailableHandler returns a fail-closed Handler that answers every
// assignment operation with 503 Service Unavailable when required security
// dependencies (Casbin enforcer, audit store, or assignment store) fail to wire.
func newUnavailableHandler(reason string, logger *slog.Logger) *Handler {
	if logger == nil {
		logger = slog.New(slog.DiscardHandler)
	}
	if strings.TrimSpace(reason) == "" {
		reason = "assignments service unavailable"
	}
	return &Handler{
		clock:             ports.RealClock{},
		tracer:            tracenoop.NewTracerProvider().Tracer("hugo.cloud.api.assignments"),
		logger:            logger,
		cloudDeviceID:     cloudDeviceIDDefault,
		unavailableReason: reason,
		idem:              make(map[string]idemRecord),
		idemRollbacks:     make(map[string]int),
	}
}

func (h *Handler) checkAvailable(ctx context.Context) *gen.Problem {
	if h == nil {
		p := newProblem(http.StatusServiceUnavailable, "Service Unavailable", httpx.CodeUnavailable, "assignments service unavailable", "")
		return &p
	}
	if h.unavailableReason != "" {
		h.logOutcome(ctx, "", "", "", "service_unavailable")
		p := newProblem(http.StatusServiceUnavailable, "Service Unavailable", httpx.CodeUnavailable, h.unavailableReason, "")
		return &p
	}
	if h.enforcer == nil || h.delegate == nil || h.cleaner == nil || (h.policyAudit == nil && h.auditor == nil) {
		h.logOutcome(ctx, "", "", "", "service_unavailable")
		p := newProblem(http.StatusServiceUnavailable, "Service Unavailable", httpx.CodeUnavailable, "required authorization or audit dependency unavailable", "")
		return &p
	}
	return nil
}

// ListAssignments handles GET /api/v1/assignments (`listAssignments`).
func (h *Handler) ListAssignments(ctx context.Context, req gen.ListAssignmentsRequestObject) (gen.ListAssignmentsResponseObject, error) {
	if errResp := h.checkAvailable(ctx); errResp != nil {
		return listErrorResponse(errResp), nil
	}
	ctx, span := h.tracer.Start(ctx, "cloud.api.assignments.list")
	defer span.End()

	principal, acctCtx, errResp := h.authenticateAndAuthorize(ctx, "listAssignments", "assignment", "read")
	if errResp != nil {
		return listErrorResponse(errResp), nil
	}

	limit := defaultListLimit
	if req.Params.Limit != nil {
		limit = *req.Params.Limit
		if limit < 1 || limit > maxListLimit {
			p := newProblem(http.StatusUnprocessableEntity, "Validation failed", httpx.CodeValidationFailed, "limit must be between 1 and 200", "/limit")
			return gen.ListAssignments422ApplicationProblemPlusJSONResponse{ValidationApplicationProblemPlusJSONResponse: gen.ValidationApplicationProblemPlusJSONResponse(p)}, nil
		}
	}

	includeClosed := true
	if req.Params.IncludeClosed != nil {
		includeClosed = *req.Params.IncludeClosed
	}

	query := delegate.BoardQuery{
		IncludeClosed: includeClosed,
		ActorSubject:  principal.Subject,
	}
	if req.Params.Status != nil && strings.TrimSpace(string(*req.Params.Status)) != "" {
		st := delegate.AssignmentStatus(strings.TrimSpace(string(*req.Params.Status)))
		if !st.Valid() {
			p := newProblem(http.StatusUnprocessableEntity, "Validation failed", httpx.CodeValidationFailed, "invalid status filter", "/status")
			return gen.ListAssignments422ApplicationProblemPlusJSONResponse{ValidationApplicationProblemPlusJSONResponse: gen.ValidationApplicationProblemPlusJSONResponse(p)}, nil
		}
		query.Statuses = []delegate.AssignmentStatus{st}
	}
	if req.Params.RootId != nil {
		query.RootID = strings.TrimSpace(*req.Params.RootId)
	}
	if req.Params.AssigneeBotId != nil {
		query.AssigneeBotID = strings.TrimSpace(*req.Params.AssigneeBotId)
	}
	if req.Params.RequesterBotId != nil {
		query.RequesterBotID = strings.TrimSpace(*req.Params.RequesterBotId)
	}
	if req.Params.Origin != nil && strings.TrimSpace(string(*req.Params.Origin)) != "" {
		orig, err := delegate.ParseOrigin(string(*req.Params.Origin))
		if err != nil {
			p := newProblem(http.StatusUnprocessableEntity, "Validation failed", httpx.CodeValidationFailed, "invalid origin filter", "/origin")
			return gen.ListAssignments422ApplicationProblemPlusJSONResponse{ValidationApplicationProblemPlusJSONResponse: gen.ValidationApplicationProblemPlusJSONResponse(p)}, nil
		}
		query.Origin = orig
	}
	if req.Params.Mode != nil && strings.TrimSpace(string(*req.Params.Mode)) != "" {
		m := delegate.AssignmentMode(strings.TrimSpace(string(*req.Params.Mode)))
		if !m.Valid() {
			p := newProblem(http.StatusUnprocessableEntity, "Validation failed", httpx.CodeValidationFailed, "invalid mode filter", "/mode")
			return gen.ListAssignments422ApplicationProblemPlusJSONResponse{ValidationApplicationProblemPlusJSONResponse: gen.ValidationApplicationProblemPlusJSONResponse(p)}, nil
		}
		query.Mode = m
	}

	board, err := h.delegate.QueryBoard(acctCtx, query)
	if err != nil {
		p := h.mapServiceError(acctCtx, principal, "listAssignments", "", err)
		return listErrorResponse(&p), nil
	}

	all := make([]gen.Assignment, 0, board.Total)
	for _, col := range board.Columns {
		for _, a := range col.Assignments {
			all = append(all, h.toAPIAssignment(acctCtx, a, "", ""))
		}
	}
	sort.Slice(all, func(i, j int) bool {
		if all[i].Depth != all[j].Depth {
			return all[i].Depth < all[j].Depth
		}
		return all[i].Id < all[j].Id
	})

	cursorRaw := ""
	if req.Params.Cursor != nil {
		cursorRaw = strings.TrimSpace(*req.Params.Cursor)
	}
	cursorDepth, cursorID, hasCursor, matchedDepth, err := h.parseAssignmentCursor(acctCtx, cursorRaw, all)
	if err != nil {
		p := newProblem(http.StatusUnprocessableEntity, "Validation failed", httpx.CodeValidationFailed, "invalid cursor", "/cursor")
		return listErrorResponse(&p), nil
	}
	filtered := make([]gen.Assignment, 0, len(all))
	for _, item := range all {
		if hasCursor && !afterAssignmentCursor(item, cursorDepth, cursorID, matchedDepth) {
			continue
		}
		filtered = append(filtered, item)
	}

	var nextCursor *string
	pageItems := filtered
	if len(filtered) > limit {
		pageItems = filtered[:limit]
		last := pageItems[len(pageItems)-1]
		nc := encodeAssignmentCursor(last.Depth, last.Id)
		nextCursor = &nc
	}
	if pageItems == nil {
		pageItems = make([]gen.Assignment, 0)
	}

	cols := gen.AssignmentBoardColumns{
		Open:      make([]gen.Assignment, 0),
		Working:   make([]gen.Assignment, 0),
		Waiting:   make([]gen.Assignment, 0),
		Done:      make([]gen.Assignment, 0),
		Failed:    make([]gen.Assignment, 0),
		Cancelled: make([]gen.Assignment, 0),
	}
	for _, item := range pageItems {
		switch item.Status {
		case gen.AssignmentStatus("open"):
			cols.Open = append(cols.Open, item)
		case gen.AssignmentStatus("working"):
			cols.Working = append(cols.Working, item)
		case gen.AssignmentStatus("waiting"):
			cols.Waiting = append(cols.Waiting, item)
		case gen.AssignmentStatus("done"):
			cols.Done = append(cols.Done, item)
		case gen.AssignmentStatus("failed"):
			cols.Failed = append(cols.Failed, item)
		case gen.AssignmentStatus("cancelled"):
			cols.Cancelled = append(cols.Cancelled, item)
		}
	}

	h.logOutcome(acctCtx, principal.AccountID, query.AssigneeBotID, query.RootID, "list_ok")
	span.SetStatus(codes.Ok, "")

	ver := buildinfo.FullVersion()
	return gen.ListAssignments200JSONResponse{
		Body: gen.AssignmentListResponse{
			Items:      pageItems,
			Columns:    cols,
			NextCursor: nextCursor,
		},
		Headers: gen.ListAssignments200ResponseHeaders{
			XHugoVersion: &ver,
		},
	}, nil
}

// CreateAssignment handles POST /api/v1/assignments (`createAssignment`).
func (h *Handler) CreateAssignment(ctx context.Context, req gen.CreateAssignmentRequestObject) (gen.CreateAssignmentResponseObject, error) {
	if errResp := h.checkAvailable(ctx); errResp != nil {
		return createErrorResponse(errResp), nil
	}
	ctx, span := h.tracer.Start(ctx, "cloud.api.assignments.create")
	defer span.End()

	principal, acctCtx, errResp := h.authenticateAndAuthorize(ctx, "createAssignment", "assignment", "write")
	if errResp != nil {
		return createErrorResponse(errResp), nil
	}

	// Also require `bot:delegate` through Casbin before idempotency lookup or delegation dispatch.
	if denyResp := h.enforceAdditional(acctCtx, principal, "createAssignment", "bot", "delegate"); denyResp != nil {
		return createErrorResponse(denyResp), nil
	}

	if req.Body == nil {
		p := newProblem(http.StatusBadRequest, "Bad Request", httpx.CodeInvalidRequest, "request body is required", "")
		return createErrorResponse(&p), nil
	}

	// Pre-validate delegated_by_user_id (char(26)) before creating any assignment row
	// so `persistPayloadColumns` cannot fail with a validation error after commit.
	delegatedByUserID := strings.TrimSpace(principal.UserID)
	if err := validateOptionalChar26("delegated_by_user_id", delegatedByUserID); err != nil {
		p := newProblem(http.StatusUnprocessableEntity, "Validation failed", httpx.CodeValidationFailed, "delegated_by_user_id must be at most 26 characters", "")
		return createErrorResponse(&p), nil
	}

	requesterBotID := strings.TrimSpace(req.Body.RequesterBotId)
	assigneeBotID := strings.TrimSpace(req.Body.AssigneeBotId)
	brief := strings.TrimSpace(req.Body.Brief)
	if requesterBotID == "" {
		p := newProblem(http.StatusUnprocessableEntity, "Validation failed", httpx.CodeValidationFailed, "requester_bot_id is required", "/requester_bot_id")
		return createErrorResponse(&p), nil
	}
	if assigneeBotID == "" {
		p := newProblem(http.StatusUnprocessableEntity, "Validation failed", httpx.CodeValidationFailed, "assignee_bot_id is required", "/assignee_bot_id")
		return createErrorResponse(&p), nil
	}
	if brief == "" {
		p := newProblem(http.StatusUnprocessableEntity, "Validation failed", httpx.CodeValidationFailed, "brief is required", "/brief")
		return createErrorResponse(&p), nil
	}

	mode := delegate.AssignmentMode(strings.TrimSpace(string(req.Body.Mode)))
	if !mode.Valid() {
		p := newProblem(http.StatusUnprocessableEntity, "Validation failed", httpx.CodeValidationFailed, "mode must be one of work, consult, notify", "/mode")
		return createErrorResponse(&p), nil
	}

	origin := delegate.OriginPerson
	if req.Body.Origin != nil && strings.TrimSpace(string(*req.Body.Origin)) != "" {
		parsedOrigin, err := delegate.ParseOrigin(string(*req.Body.Origin))
		if err != nil {
			p := newProblem(http.StatusUnprocessableEntity, "Validation failed", httpx.CodeValidationFailed, "origin must be one of person, routine, outside", "/origin")
			return createErrorResponse(&p), nil
		}
		origin = parsedOrigin
	}

	var startingMode ports.PolicyMode
	if req.Body.StartingApprovalMode != nil && strings.TrimSpace(string(*req.Body.StartingApprovalMode)) != "" {
		rawMode := strings.TrimSpace(string(*req.Body.StartingApprovalMode))
		switch ports.PolicyMode(rawMode) {
		case ports.PolicyModeAsk, ports.PolicyModeAuto, ports.PolicyModeFull:
			startingMode = ports.PolicyMode(rawMode)
		default:
			p := newProblem(http.StatusUnprocessableEntity, "Validation failed", httpx.CodeValidationFailed, "starting_approval_mode must be ask, auto, or full", "/starting_approval_mode")
			return createErrorResponse(&p), nil
		}
	}

	var rawPayload json.RawMessage
	if req.Body.Payload != nil {
		encoded, err := json.Marshal(req.Body.Payload)
		if err != nil {
			p := newProblem(http.StatusUnprocessableEntity, "Validation failed", httpx.CodeValidationFailed, "payload must be a valid JSON object", "/payload")
			return createErrorResponse(&p), nil
		}
		if len(encoded) > maxPayloadBytes {
			p := newProblem(http.StatusUnprocessableEntity, "Validation failed", httpx.CodeValidationFailed, "payload exceeds maximum allowed size", "/payload")
			return createErrorResponse(&p), nil
		}
		rawPayload = encoded
	}

	var artifactRefs []delegate.ArtifactRef
	if req.Body.ArtifactRefs != nil && len(*req.Body.ArtifactRefs) > 0 {
		artifactRefs = toDelegateArtifactRefs(*req.Body.ArtifactRefs)
		if err := delegate.ValidateArtifactRefs(artifactRefs); err != nil {
			p := newProblem(http.StatusUnprocessableEntity, "Validation failed", httpx.CodeValidationFailed, "invalid artifact_refs", "/artifact_refs")
			return createErrorResponse(&p), nil
		}
	}

	idemKey := ""
	if req.Params.IdempotencyKey != nil {
		idemKey = strings.TrimSpace(*req.Params.IdempotencyKey)
	}
	fullIdemKey, idemHash, delegateIdemKey, cached, conflict := h.checkIdempotency(principal.AccountID, principal.Subject, "create", idemKey, req.Body)
	if conflict {
		p := newProblem(http.StatusConflict, "Conflict", httpx.CodeConflict, "idempotency key reused with a different request payload", "")
		return createErrorResponse(&p), nil
	}
	if cached != nil {
		ver := buildinfo.FullVersion()
		return gen.CreateAssignment201JSONResponse{
			Body:    *cached,
			Headers: gen.CreateAssignment201ResponseHeaders{XHugoVersion: &ver},
		}, nil
	}

	secrets := h.secrets()
	cleanPayload, err := delegate.ScrubJSON(rawPayload, secrets)
	if err != nil {
		p := newProblem(http.StatusUnprocessableEntity, "Validation failed", httpx.CodeValidationFailed, "payload must be valid JSON", "/payload")
		return createErrorResponse(&p), nil
	}

	requesterParty := delegate.Party{
		Kind:            delegate.PartyKindBot,
		ID:              requesterBotID,
		BotID:           requesterBotID,
		ConversationID:  derefTrimmed(req.Body.ConversationId),
		RunID:           derefTrimmed(req.Body.RequesterRunId),
		DelegatedByUser: delegatedByUserID,
	}

	var created delegate.Assignment
	if mode == delegate.ModeNotify {
		res, err := h.delegate.MessageBot(acctCtx, delegate.MessageBotRequest{
			ParentAssignmentID:   derefTrimmed(req.Body.ParentAssignmentId),
			RootID:               derefTrimmed(req.Body.RootId),
			RootRunID:            derefTrimmed(req.Body.RootRunId),
			Origin:               origin,
			StartingApprovalMode: startingMode,
			Requester:            requesterParty,
			TargetBotID:          assigneeBotID,
			Text:                 brief,
			Payload:              cleanPayload,
			ArtifactRefs:         artifactRefs,
			ActorSubject:         principal.Subject,
			IdempotencyKey:       delegateIdemKey,
		})
		if err != nil {
			p := h.mapServiceError(acctCtx, principal, "createAssignment", requesterBotID, err)
			return createErrorResponse(&p), nil
		}
		created = res.Assignment
	} else {
		res, err := h.delegate.Delegate(acctCtx, delegate.DelegateRequest{
			ParentAssignmentID:   derefTrimmed(req.Body.ParentAssignmentId),
			RootID:               derefTrimmed(req.Body.RootId),
			RootRunID:            derefTrimmed(req.Body.RootRunId),
			Origin:               origin,
			StartingApprovalMode: startingMode,
			Requester:            requesterParty,
			AssigneeBotID:        assigneeBotID,
			Brief:                brief,
			Payload:              cleanPayload,
			ArtifactRefs:         artifactRefs,
			Mode:                 mode,
			Deadline:             req.Body.Deadline,
			ActorSubject:         principal.Subject,
			IdempotencyKey:       delegateIdemKey,
			ExecuteNow:           false,
		})
		if err != nil {
			p := h.mapServiceError(acctCtx, principal, "createAssignment", requesterBotID, err)
			return createErrorResponse(&p), nil
		}
		created = res.Assignment
	}

	// Persist expand-only structured payload & artifact handoff columns when wired.
	// On error, compensate/clean up the newly inserted assignment row and bump the
	// rollback generation ONLY when deletion succeeded so retries neither hit a
	// stale deleted row nor create duplicate rows when cleanup itself failed.
	if h.payloads != nil {
		if err := h.persistPayloadColumns(acctCtx, principal, delegatedByUserID, created, cleanPayload, artifactRefs); err != nil {
			if h.rollbackCreatedAssignment(acctCtx, principal.AccountID, assigneeBotID, created) {
				h.bumpIdempotencyRollback(fullIdemKey)
			}
			h.logOutcome(acctCtx, principal.AccountID, assigneeBotID, created.RootRunID, "payload_persist_error")
			p := newProblem(http.StatusInternalServerError, "Internal Server Error", httpx.CodeInternal, "failed to persist assignment handoff metadata", "")
			return createErrorResponse(&p), nil
		}
	}

	// Cross-device routing: resolve assignee bot's active lease holder and enqueue delivery command.
	// On enqueue error, roll back the newly created row and fail with 503 instead of caching a
	// dropped delivery or reporting a false routed_device_id.
	routedDeviceID, routedCommandID, activeFence, routeErr := h.routeCommand(acctCtx, CommandAssignmentCreated, created, cleanPayload, artifactRefs, "")
	if routeErr != nil {
		if h.rollbackCreatedAssignment(acctCtx, principal.AccountID, assigneeBotID, created) {
			h.bumpIdempotencyRollback(fullIdemKey)
		}
		h.logOutcome(acctCtx, principal.AccountID, assigneeBotID, created.RootRunID, "route_command_error")
		p := newProblem(http.StatusServiceUnavailable, "Service Unavailable", httpx.CodeUnavailable, "failed to route assignment command to active device", "")
		return createErrorResponse(&p), nil
	}

	// Emit canonical AsyncAPI assignment.created envelope (and assignment.completed if already terminal done).
	h.emitCreatedEvent(acctCtx, principal.AccountID, created, len(artifactRefs), routedDeviceID, activeFence)
	if created.Status == delegate.StatusDone {
		h.emitCompletedEvent(acctCtx, principal.AccountID, created, len(artifactRefs), 0, activeFence)
	}

	apiObj := h.toAPIAssignment(acctCtx, created, routedDeviceID, routedCommandID)
	h.storeIdempotency(fullIdemKey, idemHash, apiObj)

	span.SetAttributes(
		attribute.String("assignment.mode", string(created.Mode)),
		attribute.String("assignment.status", string(created.Status)),
		attribute.Int("assignment.depth", created.Depth),
		attribute.Bool("assignment.routed", routedDeviceID != ""),
	)
	span.SetStatus(codes.Ok, "")
	h.logOutcome(acctCtx, principal.AccountID, assigneeBotID, created.RootRunID, "created")

	ver := buildinfo.FullVersion()
	return gen.CreateAssignment201JSONResponse{
		Body:    apiObj,
		Headers: gen.CreateAssignment201ResponseHeaders{XHugoVersion: &ver},
	}, nil
}

// GetAssignment handles GET /api/v1/assignments/{id} (`getAssignment`).
func (h *Handler) GetAssignment(ctx context.Context, req gen.GetAssignmentRequestObject) (gen.GetAssignmentResponseObject, error) {
	if errResp := h.checkAvailable(ctx); errResp != nil {
		return getErrorResponse(errResp), nil
	}
	ctx, span := h.tracer.Start(ctx, "cloud.api.assignments.get")
	defer span.End()

	principal, acctCtx, errResp := h.authenticateAndAuthorize(ctx, "getAssignment", "assignment", "read")
	if errResp != nil {
		return getErrorResponse(errResp), nil
	}

	id := strings.TrimSpace(req.Id)
	if id == "" {
		p := newProblem(http.StatusNotFound, "Not Found", httpx.CodeNotFound, "assignment not found", "")
		return getErrorResponse(&p), nil
	}

	a, err := h.delegate.GetAssignment(acctCtx, id)
	if err != nil {
		p := h.mapServiceError(acctCtx, principal, "getAssignment", "", err)
		return getErrorResponse(&p), nil
	}

	h.logOutcome(acctCtx, principal.AccountID, a.Assignee.BotID, a.RootRunID, "get_ok")
	span.SetStatus(codes.Ok, "")

	ver := buildinfo.FullVersion()
	return gen.GetAssignment200JSONResponse{
		Body:    h.toAPIAssignment(acctCtx, a, "", ""),
		Headers: gen.GetAssignment200ResponseHeaders{XHugoVersion: &ver},
	}, nil
}

// CancelAssignment handles POST /api/v1/assignments/{id}/cancel (`cancelAssignment`).
func (h *Handler) CancelAssignment(ctx context.Context, req gen.CancelAssignmentRequestObject) (gen.CancelAssignmentResponseObject, error) {
	if errResp := h.checkAvailable(ctx); errResp != nil {
		return cancelErrorResponse(errResp), nil
	}
	ctx, span := h.tracer.Start(ctx, "cloud.api.assignments.cancel")
	defer span.End()

	principal, acctCtx, errResp := h.authenticateAndAuthorize(ctx, "cancelAssignment", "assignment", "write")
	if errResp != nil {
		return cancelErrorResponse(errResp), nil
	}

	id := strings.TrimSpace(req.Id)
	if id == "" {
		p := newProblem(http.StatusNotFound, "Not Found", httpx.CodeNotFound, "assignment not found", "")
		return cancelErrorResponse(&p), nil
	}

	reason := ""
	if req.Body != nil && req.Body.Reason != nil {
		reason = strings.TrimSpace(*req.Body.Reason)
	}
	if len(reason) > 500 {
		p := newProblem(http.StatusUnprocessableEntity, "Validation failed", httpx.CodeValidationFailed, "reason exceeds 500 characters", "/reason")
		return cancelErrorResponse(&p), nil
	}

	idemKey := ""
	if req.Params.IdempotencyKey != nil {
		idemKey = strings.TrimSpace(*req.Params.IdempotencyKey)
	}
	idemBody := struct {
		ID     string `json:"id"`
		Reason string `json:"reason,omitempty"`
	}{ID: id, Reason: reason}
	fullIdemKey, idemHash, _, cached, conflict := h.checkIdempotency(principal.AccountID, principal.Subject, "cancel", idemKey, idemBody)
	if conflict {
		p := newProblem(http.StatusConflict, "Conflict", httpx.CodeConflict, "idempotency key reused with a different request payload", "")
		return cancelErrorResponse(&p), nil
	}
	if cached != nil {
		ver := buildinfo.FullVersion()
		return gen.CancelAssignment200JSONResponse{
			Body:    *cached,
			Headers: gen.CancelAssignment200ResponseHeaders{XHugoVersion: &ver},
		}, nil
	}

	current, err := h.delegate.GetAssignment(acctCtx, id)
	if err != nil {
		p := h.mapServiceError(acctCtx, principal, "cancelAssignment", "", err)
		return cancelErrorResponse(&p), nil
	}
	previousStatus := current.Status
	if previousStatus != delegate.StatusCancelled && previousStatus.IsTerminal() {
		p := h.mapServiceError(acctCtx, principal, "cancelAssignment", current.Assignee.BotID, delegate.ErrInvalidTransition)
		return cancelErrorResponse(&p), nil
	}

	cleanReason := delegate.ScrubText(reason, h.secrets())
	pendingCancel := current
	pendingCancel.Status = delegate.StatusCancelled
	if cleanReason != "" {
		pendingCancel.Result = cleanReason
	}

	// Route CommandAssignmentCancelled BEFORE mutating storage so a failed
	// command enqueue never leaves storage permanently cancelled when the device
	// was never notified.
	routedDeviceID, routedCommandID, activeFence, routeErr := h.routeCommand(acctCtx, CommandAssignmentCancelled, pendingCancel, nil, nil, cleanReason)
	if routeErr != nil {
		h.logOutcome(acctCtx, principal.AccountID, current.Assignee.BotID, current.RootRunID, "cancel_route_error")
		p := newProblem(http.StatusServiceUnavailable, "Service Unavailable", httpx.CodeUnavailable, "failed to route cancellation command to active device", "")
		return cancelErrorResponse(&p), nil
	}

	cancelled, err := h.delegate.CancelAssignment(acctCtx, id, reason)
	if err != nil {
		p := h.mapServiceError(acctCtx, principal, "cancelAssignment", current.Assignee.BotID, err)
		return cancelErrorResponse(&p), nil
	}

	h.emitUpdatedEvent(acctCtx, principal.AccountID, cancelled, previousStatus, len(cancelled.Requester.ArtifactRefs), cleanReason, routedDeviceID, activeFence)

	// Cascade cancellation to non-terminal descendants in the delegation tree.
	h.cascadeCancelDescendants(acctCtx, principal.AccountID, cancelled, cleanReason)

	apiObj := h.toAPIAssignment(acctCtx, cancelled, routedDeviceID, routedCommandID)
	h.storeIdempotency(fullIdemKey, idemHash, apiObj)

	span.SetStatus(codes.Ok, "")
	h.logOutcome(acctCtx, principal.AccountID, cancelled.Assignee.BotID, cancelled.RootRunID, "cancelled")

	ver := buildinfo.FullVersion()
	return gen.CancelAssignment200JSONResponse{
		Body:    apiObj,
		Headers: gen.CancelAssignment200ResponseHeaders{XHugoVersion: &ver},
	}, nil
}

// --- authorization, tenant scoping, and refusal auditing ---

func (h *Handler) authenticateAndAuthorize(ctx context.Context, opName, obj, act string) (enforcer.Principal, context.Context, *gen.Problem) {
	principal, ok := enforcer.PrincipalFromContext(ctx)
	if !ok || strings.TrimSpace(principal.AccountID) == "" {
		h.logOutcome(ctx, "", "", "", "unauthenticated")
		p := newProblem(http.StatusUnauthorized, "Unauthorized", httpx.CodeInvalidCredentials, "authentication required", "")
		return enforcer.Principal{}, ctx, &p
	}

	// Cross-tenant context mismatch returns 404 with zero existence leakage.
	if existingAcct, hasAcct := ports.AccountFromContext(ctx); hasAcct && strings.TrimSpace(existingAcct) != "" && existingAcct != principal.AccountID {
		h.recordRefusalAudit(ctx, principal, opName, obj, act, "cross_tenant", http.StatusNotFound)
		h.logOutcome(ctx, principal.AccountID, "", "", "cross_tenant_not_found")
		p := newProblem(http.StatusNotFound, "Not Found", httpx.CodeNotFound, "resource not found", "")
		return enforcer.Principal{}, ctx, &p
	}

	acctCtx := ports.WithAccount(ctx, principal.AccountID)
	allowed, err := h.enforcer.Enforce(acctCtx, principal.Subject, principal.Domain(), obj, act)
	if err != nil {
		h.logOutcome(acctCtx, principal.AccountID, "", "", "authz_eval_error")
		p := newProblem(http.StatusInternalServerError, "Internal Server Error", httpx.CodeInternal, "authorization check failed", "")
		return enforcer.Principal{}, acctCtx, &p
	}
	if !allowed {
		h.recordRefusalAudit(acctCtx, principal, opName, obj, act, "casbin_denied", http.StatusForbidden)
		h.logOutcome(acctCtx, principal.AccountID, "", "", "authz_denied")
		p := newProblem(http.StatusForbidden, "Forbidden", httpx.CodeForbidden, "permission denied", "")
		return enforcer.Principal{}, acctCtx, &p
	}
	return principal, acctCtx, nil
}

func (h *Handler) enforceAdditional(ctx context.Context, principal enforcer.Principal, opName, obj, act string) *gen.Problem {
	allowed, err := h.enforcer.Enforce(ctx, principal.Subject, principal.Domain(), obj, act)
	if err != nil {
		h.logOutcome(ctx, principal.AccountID, "", "", "authz_eval_error")
		p := newProblem(http.StatusInternalServerError, "Internal Server Error", httpx.CodeInternal, "authorization check failed", "")
		return &p
	}
	if !allowed {
		h.recordRefusalAudit(ctx, principal, opName, obj, act, "casbin_denied", http.StatusForbidden)
		h.logOutcome(ctx, principal.AccountID, "", "", "authz_denied")
		p := newProblem(http.StatusForbidden, "Forbidden", httpx.CodeForbidden, "permission denied", "")
		return &p
	}
	return nil
}

func (h *Handler) mapServiceError(ctx context.Context, principal enforcer.Principal, opName, botID string, err error) gen.Problem {
	switch {
	case errors.Is(err, ports.ErrNotFound):
		h.logOutcome(ctx, principal.AccountID, botID, "", "not_found")
		return newProblem(http.StatusNotFound, "Not Found", httpx.CodeNotFound, "resource not found", "")
	case errors.Is(err, delegate.ErrDelegationNotGranted):
		// AC-3: unauthorized bot-pair delegation refuses with 403 AND writes an audit row.
		// Fail closed with 503 if audit persistence itself is unavailable.
		if auditErr := h.recordDelegationGrantRefusalAudit(ctx, principal, opName, botID); auditErr != nil {
			h.logOutcome(ctx, principal.AccountID, botID, "", "audit_unavailable")
			return newProblem(http.StatusServiceUnavailable, "Service Unavailable", httpx.CodeUnavailable, "audit logging unavailable", "")
		}
		h.logOutcome(ctx, principal.AccountID, botID, "", "delegation_grant_denied")
		return newProblem(http.StatusForbidden, "Forbidden", httpx.CodeForbidden, "bot delegation is not granted for this bot pair", "")
	case errors.Is(err, delegate.ErrForbidden):
		h.recordRefusalAudit(ctx, principal, opName, "assignment", "write", "casbin_denied", http.StatusForbidden)
		h.logOutcome(ctx, principal.AccountID, botID, "", "authz_denied")
		return newProblem(http.StatusForbidden, "Forbidden", httpx.CodeForbidden, "permission denied", "")
	case errors.Is(err, delegate.ErrPolicyDenied), errors.Is(err, delegate.ErrApprovalRequired):
		h.logOutcome(ctx, principal.AccountID, botID, "", "policy_denied")
		return newProblem(http.StatusForbidden, "Forbidden", httpx.CodeForbidden, "delegation refused by policy", "")
	case errors.Is(err, delegate.ErrDepthLimitExceeded):
		h.logOutcome(ctx, principal.AccountID, botID, "", "depth_limit_exceeded")
		return newProblem(http.StatusUnprocessableEntity, "Validation failed", httpx.CodeValidationFailed, "delegation depth limit exceeded", "/parent_assignment_id")
	case errors.Is(err, delegate.ErrInvalidTransition), errors.Is(err, ports.ErrConflict):
		h.logOutcome(ctx, principal.AccountID, botID, "", "conflict")
		return newProblem(http.StatusConflict, "Conflict", httpx.CodeConflict, "assignment state transition conflict", "")
	case errors.Is(err, ports.ErrInvalidInput):
		h.logOutcome(ctx, principal.AccountID, botID, "", "validation_failed")
		return newProblem(http.StatusUnprocessableEntity, "Validation failed", httpx.CodeValidationFailed, "invalid assignment request", "")
	case errors.Is(err, delegate.ErrAuditFailed):
		h.logOutcome(ctx, principal.AccountID, botID, "", "audit_unavailable")
		return newProblem(http.StatusServiceUnavailable, "Service Unavailable", httpx.CodeUnavailable, "audit logging unavailable", "")
	default:
		h.logOutcome(ctx, principal.AccountID, botID, "", "internal_error")
		return newProblem(http.StatusInternalServerError, "Internal Server Error", httpx.CodeInternal, "internal server error", "")
	}
}

func (h *Handler) recordRefusalAudit(ctx context.Context, principal enforcer.Principal, opName, obj, act, reason string, status int) {
	now := h.clock.Now().UTC()
	if h.policyAudit != nil {
		if _, err := h.policyAudit.Record(ctx, audit.Entry{
			AccountID: principal.AccountID,
			At:        now,
			Actor:     principal.Subject,
			Tool:      "authz." + obj + "." + act,
			Kind:      ports.ActionKindShare,
			Target:    obj,
			RuleID:    reason,
			Outcome:   "deny",
		}); err == nil {
			return
		}
	}
	if h.auditor != nil {
		_ = h.auditor.RecordAuthzRefusal(ctx, enforcer.RefusalAuditEvent{
			At:        now,
			AccountID: principal.AccountID,
			Actor:     principal.Subject,
			Obj:       obj,
			Act:       act,
			Operation: opName,
			Target:    obj,
			Outcome:   "deny",
			Reason:    reason,
			Status:    status,
		})
	}
}

func (h *Handler) recordDelegationGrantRefusalAudit(ctx context.Context, principal enforcer.Principal, opName, requesterBotID string) error {
	now := h.clock.Now().UTC()
	var lastErr error
	if h.policyAudit != nil {
		if _, err := h.policyAudit.Record(ctx, audit.Entry{
			AccountID: principal.AccountID,
			At:        now,
			Actor:     principal.Subject,
			BotID:     requesterBotID,
			Tool:      "assignment.delegate",
			Kind:      ports.ActionKindShare,
			Target:    "assignment",
			RuleID:    "delegation_not_granted",
			Outcome:   "deny",
		}); err == nil {
			return nil
		} else {
			lastErr = err
		}
	}
	if h.auditor != nil {
		if err := h.auditor.RecordAuthzRefusal(ctx, enforcer.RefusalAuditEvent{
			At:        now,
			AccountID: principal.AccountID,
			Actor:     principal.Subject,
			Obj:       "bot",
			Act:       "delegate",
			Operation: opName,
			Target:    "assignment",
			Outcome:   "deny",
			Reason:    "delegation_not_granted",
			Status:    http.StatusForbidden,
		}); err == nil {
			return nil
		} else {
			lastErr = err
		}
	}
	if lastErr != nil {
		return lastErr
	}
	return delegate.ErrAuditFailed
}

// --- structured payload persistence, cross-device routing, and AsyncAPI events ---

func validateOptionalChar26(field, value string) error {
	trimmed := strings.TrimSpace(value)
	if trimmed == "" {
		return nil
	}
	if len(trimmed) > 26 {
		return fmt.Errorf("%w: %s exceeds 26 bytes", ports.ErrInvalidInput, field)
	}
	return nil
}

func (h *Handler) rollbackCreatedAssignment(ctx context.Context, accountID, assigneeBotID string, created delegate.Assignment) bool {
	if strings.TrimSpace(created.ID) == "" || h.cleaner == nil {
		return false
	}
	cleanupCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), rollbackCleanupTimeout)
	defer cancel()
	if err := h.cleaner.Delete(cleanupCtx, created.ID); err != nil {
		if errors.Is(err, ports.ErrNotFound) {
			return true
		}
		h.logOutcome(cleanupCtx, accountID, assigneeBotID, created.RootRunID, "rollback_delete_error")
		return false
	}
	return true
}

func (h *Handler) persistPayloadColumns(
	ctx context.Context,
	principal enforcer.Principal,
	delegatedByUserID string,
	a delegate.Assignment,
	cleanPayload json.RawMessage,
	refs []delegate.ArtifactRef,
) error {
	var refsJSON capabilities.NullableJSONRaw
	if len(refs) > 0 {
		encoded, err := json.Marshal(refs)
		if err != nil {
			return err
		}
		refsJSON = capabilities.NullableJSONRaw(encoded)
	}
	var payloadJSON capabilities.NullableJSONRaw
	if len(cleanPayload) > 0 {
		payloadJSON = capabilities.NullableJSONRaw(cleanPayload)
	}
	var delegatedBy *string
	if uid := strings.TrimSpace(delegatedByUserID); uid != "" {
		delegatedBy = &uid
	}
	return h.payloads.Update(ctx, capabilities.AssignmentPayload{
		ID:                a.ID,
		AccountID:         principal.AccountID,
		Payload:           payloadJSON,
		ArtifactRefs:      refsJSON,
		DelegatedByUserID: delegatedBy,
	})
}

func (h *Handler) routeCommand(
	ctx context.Context,
	cmdType string,
	a delegate.Assignment,
	cleanPayload json.RawMessage,
	refs []delegate.ArtifactRef,
	reason string,
) (deviceID string, commandID string, fence int64, err error) {
	if h.leases == nil || h.commands == nil || strings.TrimSpace(a.Assignee.BotID) == "" {
		return "", "", 0, nil
	}
	activeLease, ok, err := h.leases.Current(ctx, a.Assignee.BotID)
	if err != nil {
		return "", "", 0, err
	}
	if !ok || strings.TrimSpace(activeLease.DeviceID) == "" {
		return "", "", 0, nil
	}

	clampedPolicyMode := string(delegate.ParsePolicyMode(string(a.PolicyMode)))
	wire := map[string]any{
		"assignment_id":    a.ID,
		"account_id":       a.AccountID,
		"root_id":          a.RootID,
		"depth":            a.Depth,
		"origin":           string(a.Origin),
		"mode":             string(a.Mode),
		"status":           string(a.Status),
		"policy_mode":      clampedPolicyMode,
		"requester_bot_id": a.Requester.BotID,
		"assignee_bot_id":  a.Assignee.BotID,
		"fence":            activeLease.Fence,
	}
	if a.ParentID != "" {
		wire["parent_id"] = a.ParentID
	}
	if cmdType == CommandAssignmentCreated {
		source := "inter_agent"
		if strings.TrimSpace(a.Requester.BotID) != "" {
			source = "bot:" + strings.TrimSpace(a.Requester.BotID)
		}
		wrappedBrief := delegate.WrapInterAgentText(source, a.Brief)
		wire["brief"] = wrappedBrief
		wire["wrapped_brief"] = wrappedBrief
		wire["tainted"] = true
		wire["untrusted"] = true
		wire["source"] = source
		if len(cleanPayload) > 0 {
			var decoded any
			if json.Unmarshal(cleanPayload, &decoded) == nil {
				wire["payload"] = decoded
			}
		}
		if len(refs) > 0 {
			wire["artifact_refs"] = refs
		}
		if a.Requester.DelegatedByUser != "" {
			wire["delegated_by_user_id"] = a.Requester.DelegatedByUser
		}
	} else if reason != "" {
		wire["reason"] = reason
	}

	encoded, err := json.Marshal(wire)
	if err != nil {
		return "", "", 0, err
	}
	cmd, err := h.commands.Enqueue(ctx, activeLease.DeviceID, cmdType, encoded)
	if err != nil {
		return "", "", 0, err
	}
	return activeLease.DeviceID, fmt.Sprintf("%s:%d", cmd.DeviceID, cmd.CSeq), activeLease.Fence, nil
}

func (h *Handler) cascadeCancelDescendants(ctx context.Context, accountID string, rootTarget delegate.Assignment, cleanReason string) {
	if strings.TrimSpace(rootTarget.RootID) == "" {
		return
	}
	tree, err := h.delegate.ListTree(ctx, rootTarget.RootID)
	if err != nil || len(tree) == 0 {
		return
	}
	cancelledIDs := map[string]bool{rootTarget.ID: true}
	// Tree is ordered by depth ascending, so one pass captures all nested descendants.
	for _, node := range tree {
		if node.ID == rootTarget.ID || !cancelledIDs[node.ParentID] {
			continue
		}
		cancelledIDs[node.ID] = true
		if node.Status.IsTerminal() {
			continue
		}
		prevStatus := node.Status
		pendingNode := node
		pendingNode.Status = delegate.StatusCancelled
		devID, _, fence, cascadeRouteErr := h.routeCommand(ctx, CommandAssignmentCancelled, pendingNode, nil, nil, cleanReason)
		if cascadeRouteErr != nil {
			h.logOutcome(ctx, accountID, node.Assignee.BotID, node.RootRunID, "cancel_cascade_route_error")
			continue
		}
		updated, err := h.delegate.CancelAssignment(ctx, node.ID, cleanReason)
		if err != nil {
			continue
		}
		h.emitUpdatedEvent(ctx, accountID, updated, prevStatus, len(updated.Requester.ArtifactRefs), cleanReason, devID, fence)
	}
}

func (h *Handler) emitCreatedEvent(ctx context.Context, accountID string, a delegate.Assignment, artifactCount int, routedDeviceID string, fence int64) {
	if h.bus == nil {
		return
	}
	ev := gen.AssignmentCreatedEvent{
		AssignmentID:   a.ID,
		RootID:         a.RootID,
		Depth:          int32(a.Depth),
		RequesterBotID: a.Requester.BotID,
		AssigneeBotID:  a.Assignee.BotID,
		Mode:           string(a.Mode),
		Status:         string(a.Status),
		ArtifactCount:  int32(artifactCount),
		Origin:         string(a.Origin),
		ParentID:       optionalStringPtr(a.ParentID),
		RoutedDeviceID: optionalStringPtr(routedDeviceID),
	}
	h.publishEventEnvelope(ctx, TopicAssignmentCreated, accountID, a.Assignee.BotID, a.RootRunID, fence, ev)
}

func (h *Handler) emitUpdatedEvent(ctx context.Context, accountID string, a delegate.Assignment, previousStatus delegate.AssignmentStatus, artifactCount int, reason, routedDeviceID string, fence int64) {
	if h.bus == nil {
		return
	}
	ev := gen.AssignmentUpdatedEvent{
		AssignmentID:   a.ID,
		RootID:         a.RootID,
		Depth:          int32(a.Depth),
		RequesterBotID: a.Requester.BotID,
		AssigneeBotID:  a.Assignee.BotID,
		Mode:           string(a.Mode),
		Status:         string(a.Status),
		ArtifactCount:  int32(artifactCount),
		ParentID:       optionalStringPtr(a.ParentID),
		PreviousStatus: string(previousStatus),
		Reason:         optionalStringPtr(reason),
		RoutedDeviceID: optionalStringPtr(routedDeviceID),
	}
	h.publishEventEnvelope(ctx, TopicAssignmentUpdated, accountID, a.Assignee.BotID, a.RootRunID, fence, ev)
}

func (h *Handler) emitCompletedEvent(ctx context.Context, accountID string, a delegate.Assignment, artifactCount, resultArtifactCount int, fence int64) {
	if h.bus == nil {
		return
	}
	endedAt := h.clock.Now().UTC().Format(time.RFC3339Nano)
	resCount := int32(resultArtifactCount)
	ev := gen.AssignmentCompletedEvent{
		AssignmentID:        a.ID,
		RootID:              a.RootID,
		Depth:               int32(a.Depth),
		RequesterBotID:      a.Requester.BotID,
		AssigneeBotID:       a.Assignee.BotID,
		Mode:                string(a.Mode),
		Status:              string(a.Status),
		ArtifactCount:       int32(artifactCount),
		ParentID:            optionalStringPtr(a.ParentID),
		ResultArtifactCount: &resCount,
		EndedAt:             &endedAt,
	}
	h.publishEventEnvelope(ctx, TopicAssignmentCompleted, accountID, a.Assignee.BotID, a.RootRunID, fence, ev)
}

func (h *Handler) publishEventEnvelope(ctx context.Context, topic, accountID, botID, runID string, fence int64, ev gen.HugoEvent) {
	env := gen.EventEnvelope{
		Type:      topic,
		AccountID: accountID,
		DeviceID:  h.cloudDeviceID,
		Seq:       h.eventSeq.Add(1),
		Fence:     fence,
		At:        h.clock.Now().UTC(),
		BotID:     botID,
		RunID:     runID,
	}
	raw, err := gen.EncodeEventEnvelope(env, ev)
	if err != nil {
		h.logOutcome(ctx, accountID, botID, runID, "event_encode_error")
		return
	}
	if err := h.bus.Publish(ctx, topic, raw); err != nil {
		h.logOutcome(ctx, accountID, botID, runID, "event_publish_error")
	}
}

// --- model conversion helpers (generated OpenAPI types only) ---

func (h *Handler) toAPIAssignment(ctx context.Context, a delegate.Assignment, routedDeviceID, routedCommandID string) gen.Assignment {
	policyMode := gen.AssignmentPolicyMode(a.PolicyMode)
	tainted := a.Tainted
	out := gen.Assignment{
		Id:                a.ID,
		RootId:            a.RootID,
		ParentId:          optionalStringPtr(a.ParentID),
		RootRunId:         optionalStringPtr(a.RootRunID),
		Depth:             a.Depth,
		Origin:            gen.AssignmentOrigin(a.Origin),
		PolicyMode:        &policyMode,
		Tainted:           &tainted,
		Requester:         toAPIParty(a.Requester),
		Assignee:          toAPIParty(a.Assignee),
		Brief:             a.Brief,
		Mode:              gen.AssignmentMode(a.Mode),
		Status:            gen.AssignmentStatus(a.Status),
		Result:            optionalStringPtr(a.Result),
		DelegatedByUserId: optionalStringPtr(firstNonEmpty(a.Requester.DelegatedByUser, a.Assignee.DelegatedByUser)),
		RoutedDeviceId:    optionalStringPtr(routedDeviceID),
		RoutedCommandId:   optionalStringPtr(routedCommandID),
		Deadline:          a.Deadline,
	}

	if m := unmarshalJSONObject(a.Requester.Payload); m != nil {
		out.Payload = &m
	}
	if refs := fromDelegateArtifactRefs(a.Requester.ArtifactRefs); len(refs) > 0 {
		out.ArtifactRefs = &refs
	}

	// Enrich with the 5 expand-only columns persisted in `assignments` (CAP-DB-SCHEMA).
	if h.payloads != nil {
		if stored, err := h.payloads.Get(ctx, a.ID); err == nil {
			if len(stored.Payload) > 0 {
				if m := unmarshalJSONObject(json.RawMessage(stored.Payload)); m != nil {
					out.Payload = &m
				}
			}
			if len(stored.ArtifactRefs) > 0 {
				var parsed []delegate.ArtifactRef
				if json.Unmarshal(stored.ArtifactRefs, &parsed) == nil && len(parsed) > 0 {
					refs := fromDelegateArtifactRefs(parsed)
					out.ArtifactRefs = &refs
				}
			}
			if len(stored.ResultData) > 0 {
				if m := unmarshalJSONObject(json.RawMessage(stored.ResultData)); m != nil {
					out.ResultData = &m
				}
			}
			if len(stored.ResultArtifacts) > 0 {
				var parsed []delegate.ArtifactRef
				if json.Unmarshal(stored.ResultArtifacts, &parsed) == nil && len(parsed) > 0 {
					refs := fromDelegateArtifactRefs(parsed)
					out.ResultArtifacts = &refs
				}
			}
			if stored.DelegatedByUserID != nil && strings.TrimSpace(*stored.DelegatedByUserID) != "" {
				uid := strings.TrimSpace(*stored.DelegatedByUserID)
				out.DelegatedByUserId = &uid
			}
		}
	}

	return out
}

func toAPIParty(p delegate.Party) gen.AssignmentParty {
	kind := gen.AssignmentPartyKind(p.Kind)
	if kind == "" {
		kind = gen.AssignmentPartyKind("bot")
	}
	id := p.ID
	if id == "" {
		id = p.BotID
	}
	out := gen.AssignmentParty{
		Kind:            kind,
		Id:              id,
		BotId:           optionalStringPtr(p.BotID),
		ConversationId:  optionalStringPtr(p.ConversationID),
		RunId:           optionalStringPtr(p.RunID),
		WaitId:          optionalStringPtr(p.WaitID),
		DelegatedByUser: optionalStringPtr(p.DelegatedByUser),
	}
	if p.ApprovalMode != "" {
		am := gen.AssignmentPartyApprovalMode(p.ApprovalMode)
		out.ApprovalMode = &am
	}
	return out
}

func toDelegateArtifactRefs(in []gen.ArtifactRef) []delegate.ArtifactRef {
	out := make([]delegate.ArtifactRef, 0, len(in))
	for _, r := range in {
		var sz int64
		if r.SizeBytes != nil {
			sz = *r.SizeBytes
		}
		out = append(out, delegate.ArtifactRef{
			BlobID:    strings.TrimSpace(r.BlobId),
			SHA256:    strings.TrimSpace(r.Sha256),
			Name:      derefTrimmed(r.Filename),
			MediaType: derefTrimmed(r.MimeType),
			SizeBytes: sz,
		})
	}
	return out
}

func fromDelegateArtifactRefs(in []delegate.ArtifactRef) []gen.ArtifactRef {
	if len(in) == 0 {
		return nil
	}
	out := make([]gen.ArtifactRef, 0, len(in))
	for _, r := range in {
		item := gen.ArtifactRef{
			BlobId:   r.BlobID,
			Sha256:   r.SHA256,
			Filename: optionalStringPtr(r.Name),
			MimeType: optionalStringPtr(r.MediaType),
		}
		if r.SizeBytes > 0 {
			sz := r.SizeBytes
			item.SizeBytes = &sz
		}
		out = append(out, item)
	}
	return out
}

func unmarshalJSONObject(raw json.RawMessage) map[string]any {
	if len(raw) == 0 {
		return nil
	}
	var m map[string]any
	if err := json.Unmarshal(raw, &m); err != nil || len(m) == 0 {
		return nil
	}
	return m
}

// --- cursor pagination helpers ---

func encodeAssignmentCursor(depth int, id string) string {
	return fmt.Sprintf("%d:%s", depth, strings.TrimSpace(id))
}

func (h *Handler) parseAssignmentCursor(ctx context.Context, raw string, all []gen.Assignment) (depth int, id string, hasCursor bool, matchedDepth bool, err error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return 0, "", false, false, nil
	}
	if idx := strings.IndexByte(trimmed, ':'); idx >= 0 {
		dStr := strings.TrimSpace(trimmed[:idx])
		idStr := strings.TrimSpace(trimmed[idx+1:])
		d, convErr := strconv.Atoi(dStr)
		if convErr != nil || d < 1 || idStr == "" {
			return 0, "", false, false, fmt.Errorf("%w: invalid composite cursor", ports.ErrInvalidInput)
		}
		return d, idStr, true, true, nil
	}
	// Legacy bare-ULID cursor fallback: locate the referenced assignment's depth
	// in the sorted result set (or tenant-scoped store if filtered out) so deeper
	// rows with earlier ULIDs are never skipped.
	for _, item := range all {
		if item.Id == trimmed {
			return item.Depth, trimmed, true, true, nil
		}
	}
	if h != nil && h.delegate != nil {
		if ref, getErr := h.delegate.GetAssignment(ctx, trimmed); getErr == nil && ref.Depth >= 1 {
			return ref.Depth, trimmed, true, true, nil
		}
	}
	return 0, trimmed, true, false, nil
}

func afterAssignmentCursor(item gen.Assignment, cursorDepth int, cursorID string, matchedDepth bool) bool {
	if !matchedDepth {
		return item.Id > cursorID
	}
	if item.Depth != cursorDepth {
		return item.Depth > cursorDepth
	}
	return item.Id > cursorID
}

// --- idempotency, telemetry, and Problem helpers ---

func (h *Handler) checkIdempotency(accountID, subject, op, key string, body any) (fullKey string, hash string, delegateKey string, cached *gen.Assignment, conflict bool) {
	if key == "" {
		return "", "", "", nil, false
	}
	sub := strings.TrimSpace(subject)
	hashPayload := struct {
		AccountID string `json:"account_id"`
		Subject   string `json:"subject"`
		Op        string `json:"op"`
		Body      any    `json:"body"`
	}{
		AccountID: accountID,
		Subject:   sub,
		Op:        op,
		Body:      body,
	}
	encoded, err := json.Marshal(hashPayload)
	if err != nil {
		return "", "", "", nil, false
	}
	sum := sha256.Sum256(encoded)
	hash = hex.EncodeToString(sum[:])
	fullKey = fmt.Sprintf("%d:%s|%d:%s|%d:%s|%d:%s", len(accountID), accountID, len(sub), sub, len(op), op, len(key), key)

	h.idemMu.Lock()
	defer h.idemMu.Unlock()
	if existing, ok := h.idem[fullKey]; ok {
		if existing.hash != hash {
			return fullKey, hash, "", nil, true
		}
		cp := existing.response
		return fullKey, hash, "", &cp, false
	}
	delegateKey = fullKey
	if rollbacks := h.idemRollbacks[fullKey]; rollbacks > 0 {
		delegateKey = fmt.Sprintf("%s#r%d", fullKey, rollbacks)
	}
	return fullKey, hash, delegateKey, nil, false
}

func (h *Handler) bumpIdempotencyRollback(fullKey string) {
	if fullKey == "" {
		return
	}
	h.idemMu.Lock()
	defer h.idemMu.Unlock()
	if h.idemRollbacks == nil {
		h.idemRollbacks = make(map[string]int)
	}
	h.idemRollbacks[fullKey]++
}

func (h *Handler) storeIdempotency(fullKey, hash string, resp gen.Assignment) {
	if fullKey == "" {
		return
	}
	h.idemMu.Lock()
	defer h.idemMu.Unlock()
	if len(h.idem) >= maxIdempotencyCache {
		for k := range h.idem {
			delete(h.idem, k)
			if len(h.idem) < maxIdempotencyCache/2 {
				break
			}
		}
	}
	h.idem[fullKey] = idemRecord{hash: hash, response: resp}
	delete(h.idemRollbacks, fullKey)
}

func (h *Handler) secrets() []string {
	if h.knownSecrets == nil {
		return nil
	}
	return h.knownSecrets()
}

func (h *Handler) logOutcome(ctx context.Context, accountID, botID, runID, outcome string) {
	if h.logger == nil {
		return
	}
	h.logger.InfoContext(ctx, LogEvent,
		slog.String("account_id", accountID),
		slog.String("bot_id", botID),
		slog.String("run_id", runID),
		slog.String("outcome", outcome),
	)
}

func newProblem(status int, title, code, detail, pointer string) gen.Problem {
	p := gen.Problem{
		Type:   "about:blank",
		Title:  title,
		Status: status,
		Code:   code,
	}
	if detail != "" {
		p.Detail = &detail
	}
	if pointer != "" {
		p.Pointer = &pointer
	}
	return p
}

func listErrorResponse(p *gen.Problem) gen.ListAssignmentsResponseObject {
	switch p.Status {
	case http.StatusBadRequest:
		return gen.ListAssignments400ApplicationProblemPlusJSONResponse{BadRequestApplicationProblemPlusJSONResponse: gen.BadRequestApplicationProblemPlusJSONResponse(*p)}
	case http.StatusUnauthorized:
		return gen.ListAssignments401ApplicationProblemPlusJSONResponse{UnauthorizedApplicationProblemPlusJSONResponse: gen.UnauthorizedApplicationProblemPlusJSONResponse(*p)}
	case http.StatusForbidden:
		return gen.ListAssignments403ApplicationProblemPlusJSONResponse{ForbiddenApplicationProblemPlusJSONResponse: gen.ForbiddenApplicationProblemPlusJSONResponse(*p)}
	case http.StatusNotFound:
		return gen.ListAssignments404ApplicationProblemPlusJSONResponse{NotFoundApplicationProblemPlusJSONResponse: gen.NotFoundApplicationProblemPlusJSONResponse(*p)}
	case http.StatusConflict:
		return gen.ListAssignments409ApplicationProblemPlusJSONResponse{ConflictApplicationProblemPlusJSONResponse: gen.ConflictApplicationProblemPlusJSONResponse(*p)}
	case http.StatusUnprocessableEntity:
		return gen.ListAssignments422ApplicationProblemPlusJSONResponse{ValidationApplicationProblemPlusJSONResponse: gen.ValidationApplicationProblemPlusJSONResponse(*p)}
	case http.StatusServiceUnavailable:
		return gen.ListAssignments503ApplicationProblemPlusJSONResponse{UnavailableApplicationProblemPlusJSONResponse: gen.UnavailableApplicationProblemPlusJSONResponse(*p)}
	default:
		return gen.ListAssignments500ApplicationProblemPlusJSONResponse{InternalApplicationProblemPlusJSONResponse: gen.InternalApplicationProblemPlusJSONResponse(*p)}
	}
}

func createErrorResponse(p *gen.Problem) gen.CreateAssignmentResponseObject {
	switch p.Status {
	case http.StatusBadRequest:
		return gen.CreateAssignment400ApplicationProblemPlusJSONResponse{BadRequestApplicationProblemPlusJSONResponse: gen.BadRequestApplicationProblemPlusJSONResponse(*p)}
	case http.StatusUnauthorized:
		return gen.CreateAssignment401ApplicationProblemPlusJSONResponse{UnauthorizedApplicationProblemPlusJSONResponse: gen.UnauthorizedApplicationProblemPlusJSONResponse(*p)}
	case http.StatusForbidden:
		return gen.CreateAssignment403ApplicationProblemPlusJSONResponse{ForbiddenApplicationProblemPlusJSONResponse: gen.ForbiddenApplicationProblemPlusJSONResponse(*p)}
	case http.StatusNotFound:
		return gen.CreateAssignment404ApplicationProblemPlusJSONResponse{NotFoundApplicationProblemPlusJSONResponse: gen.NotFoundApplicationProblemPlusJSONResponse(*p)}
	case http.StatusConflict:
		return gen.CreateAssignment409ApplicationProblemPlusJSONResponse{ConflictApplicationProblemPlusJSONResponse: gen.ConflictApplicationProblemPlusJSONResponse(*p)}
	case http.StatusUnprocessableEntity:
		return gen.CreateAssignment422ApplicationProblemPlusJSONResponse{ValidationApplicationProblemPlusJSONResponse: gen.ValidationApplicationProblemPlusJSONResponse(*p)}
	case http.StatusServiceUnavailable:
		return gen.CreateAssignment503ApplicationProblemPlusJSONResponse{UnavailableApplicationProblemPlusJSONResponse: gen.UnavailableApplicationProblemPlusJSONResponse(*p)}
	default:
		return gen.CreateAssignment500ApplicationProblemPlusJSONResponse{InternalApplicationProblemPlusJSONResponse: gen.InternalApplicationProblemPlusJSONResponse(*p)}
	}
}

func getErrorResponse(p *gen.Problem) gen.GetAssignmentResponseObject {
	switch p.Status {
	case http.StatusBadRequest:
		return gen.GetAssignment400ApplicationProblemPlusJSONResponse{BadRequestApplicationProblemPlusJSONResponse: gen.BadRequestApplicationProblemPlusJSONResponse(*p)}
	case http.StatusUnauthorized:
		return gen.GetAssignment401ApplicationProblemPlusJSONResponse{UnauthorizedApplicationProblemPlusJSONResponse: gen.UnauthorizedApplicationProblemPlusJSONResponse(*p)}
	case http.StatusForbidden:
		return gen.GetAssignment403ApplicationProblemPlusJSONResponse{ForbiddenApplicationProblemPlusJSONResponse: gen.ForbiddenApplicationProblemPlusJSONResponse(*p)}
	case http.StatusNotFound:
		return gen.GetAssignment404ApplicationProblemPlusJSONResponse{NotFoundApplicationProblemPlusJSONResponse: gen.NotFoundApplicationProblemPlusJSONResponse(*p)}
	case http.StatusConflict:
		return gen.GetAssignment409ApplicationProblemPlusJSONResponse{ConflictApplicationProblemPlusJSONResponse: gen.ConflictApplicationProblemPlusJSONResponse(*p)}
	case http.StatusUnprocessableEntity:
		return gen.GetAssignment422ApplicationProblemPlusJSONResponse{ValidationApplicationProblemPlusJSONResponse: gen.ValidationApplicationProblemPlusJSONResponse(*p)}
	case http.StatusServiceUnavailable:
		return gen.GetAssignment503ApplicationProblemPlusJSONResponse{UnavailableApplicationProblemPlusJSONResponse: gen.UnavailableApplicationProblemPlusJSONResponse(*p)}
	default:
		return gen.GetAssignment500ApplicationProblemPlusJSONResponse{InternalApplicationProblemPlusJSONResponse: gen.InternalApplicationProblemPlusJSONResponse(*p)}
	}
}

func cancelErrorResponse(p *gen.Problem) gen.CancelAssignmentResponseObject {
	switch p.Status {
	case http.StatusBadRequest:
		return gen.CancelAssignment400ApplicationProblemPlusJSONResponse{BadRequestApplicationProblemPlusJSONResponse: gen.BadRequestApplicationProblemPlusJSONResponse(*p)}
	case http.StatusUnauthorized:
		return gen.CancelAssignment401ApplicationProblemPlusJSONResponse{UnauthorizedApplicationProblemPlusJSONResponse: gen.UnauthorizedApplicationProblemPlusJSONResponse(*p)}
	case http.StatusForbidden:
		return gen.CancelAssignment403ApplicationProblemPlusJSONResponse{ForbiddenApplicationProblemPlusJSONResponse: gen.ForbiddenApplicationProblemPlusJSONResponse(*p)}
	case http.StatusNotFound:
		return gen.CancelAssignment404ApplicationProblemPlusJSONResponse{NotFoundApplicationProblemPlusJSONResponse: gen.NotFoundApplicationProblemPlusJSONResponse(*p)}
	case http.StatusConflict:
		return gen.CancelAssignment409ApplicationProblemPlusJSONResponse{ConflictApplicationProblemPlusJSONResponse: gen.ConflictApplicationProblemPlusJSONResponse(*p)}
	case http.StatusUnprocessableEntity:
		return gen.CancelAssignment422ApplicationProblemPlusJSONResponse{ValidationApplicationProblemPlusJSONResponse: gen.ValidationApplicationProblemPlusJSONResponse(*p)}
	case http.StatusServiceUnavailable:
		return gen.CancelAssignment503ApplicationProblemPlusJSONResponse{UnavailableApplicationProblemPlusJSONResponse: gen.UnavailableApplicationProblemPlusJSONResponse(*p)}
	default:
		return gen.CancelAssignment500ApplicationProblemPlusJSONResponse{InternalApplicationProblemPlusJSONResponse: gen.InternalApplicationProblemPlusJSONResponse(*p)}
	}
}

func optionalStringPtr(s string) *string {
	trimmed := strings.TrimSpace(s)
	if trimmed == "" {
		return nil
	}
	return &trimmed
}

func derefTrimmed(s *string) string {
	if s == nil {
		return ""
	}
	return strings.TrimSpace(*s)
}

func firstNonEmpty(vals ...string) string {
	for _, v := range vals {
		if strings.TrimSpace(v) != "" {
			return strings.TrimSpace(v)
		}
	}
	return ""
}
