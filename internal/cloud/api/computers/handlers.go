// Package computers implements HUGO's Cloud API and local handlers plus
// bot-side command appliers for the 7 computer operations defined in
// api/openapi/paths/computers.yaml (ticket API-COMPUTERS):
//
//   - listComputers    GET    /api/v1/computers
//   - createComputer   POST   /api/v1/computers
//   - getComputer      GET    /api/v1/computers/{computerId}
//   - updateComputer   PATCH  /api/v1/computers/{computerId}
//   - deleteComputer   DELETE /api/v1/computers/{computerId}
//   - wakeComputer     POST   /api/v1/computers/{computerId}/wake
//   - sleepComputer    POST   /api/v1/computers/{computerId}/sleep
//
// Reads come directly from the tenant-scoped computers repository so they work
// while paired bot devices are offline. Writes enforce Casbin authorization
// (cross-tenant 404 before 403/422), plan entitlements, canonical Idempotency-Key
// deduplication (httpx.HashRequest, excluding 5xx/408/429), provider/lifecycle
// transitions or live tunnel forwarding with offline command queueing, hash-chained
// audit logging, and computer.state event emission.
package computers

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"math"
	"net/http"
	"net/http/httptest"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode"
	"unicode/utf8"

	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/codes"
	"go.opentelemetry.io/otel/trace"
	"gorm.io/gorm"

	"github.com/hugo-ai/hugo/api/gen"
	authzenforcer "github.com/hugo-ai/hugo/internal/authz/enforcer"
	"github.com/hugo-ai/hugo/internal/buildinfo"
	"github.com/hugo-ai/hugo/internal/cloud/app"
	"github.com/hugo-ai/hugo/internal/cloud/entitlements"
	"github.com/hugo-ai/hugo/internal/httpx"
	"github.com/hugo-ai/hugo/internal/store/approvals"
	compstore "github.com/hugo-ai/hugo/internal/store/computers"
	corestore "github.com/hugo-ai/hugo/internal/store/core"
	devstore "github.com/hugo-ai/hugo/internal/store/devices"
	"github.com/hugo-ai/hugo/pkg/ports"
	corefakes "github.com/hugo-ai/hugo/pkg/ports/core/fakes"
)

const (
	// LogEventName is the canonical structured telemetry log event for API-COMPUTERS.
	LogEventName = "api.api_computers"

	tracerName = "hugo/internal/cloud/api/computers"

	authzObjComputer = "computer"
	authzActRead     = "read"
	authzActWrite    = "write"
	authzActAdmin    = "admin"

	// Cloud-to-bot ordered command types applied by hugod (appliers.go).
	CommandTypeComputerCreate = "computer.create"
	CommandTypeComputerUpdate = "computer.update"
	CommandTypeComputerDelete = "computer.delete"
	CommandTypeComputerWake   = "computer.wake"
	CommandTypeComputerSleep  = "computer.sleep"

	// Offline command queue response headers (matching runs API).
	HeaderQueued    = "X-Hugo-Queued"
	HeaderCommandID = "X-Hugo-Command-Id"

	// Internal tunnel forwarding identity headers (matching approvals API).
	headerActor    = "X-Hugo-Actor"
	headerScopes   = "X-Hugo-Scopes"
	maxForwardBody = 1 << 20

	maxNameRunes        = 128
	maxRegionRunes      = 64
	maxProviderRefRunes = 256
	maxImageRunes       = 256
	maxReasonRunes      = 512
	maxBodyBytes        = 1 << 20 // 1 MiB
	defaultListLimit    = 50
	maxListLimit        = 100
)

var (
	validProviders = []string{"docker", "e2b", "fly", "host"}
	validSizes     = []string{
		string(ports.ComputerSizeSmall),
		string(ports.ComputerSizeStandard),
		string(ports.ComputerSizeLarge),
	}
	validStates = []string{
		string(ports.StateCreating),
		string(ports.StateRunning),
		string(ports.StateStopped),
		string(ports.StatePaused),
		string(ports.StateGone),
		string(ports.StateError),
	}
	validRoles = []string{"primary", "additional", "host", "own_provider", "byok_companion"}
)

// Authorizer evaluates Casbin (sub, dom, obj, act) permissions.
// Satisfied by *authzenforcer.Enforcer.
type Authorizer interface {
	Enforce(ctx context.Context, sub, dom, obj, act string) (bool, error)
}

// EntitlementsChecker enforces plan and override limits for computers.
// Satisfied by *entitlements.Service.
type EntitlementsChecker interface {
	CheckCreateCompanion(ctx context.Context, accountID string, req entitlements.CreateCompanionRequest) error
	CheckAlwaysOn(ctx context.Context, accountID string, opts ...entitlements.CheckAlwaysOnRequest) error
	CheckComputerHours(ctx context.Context, accountID string, req entitlements.CheckComputerHoursRequest) error
}

// LifecycleController coordinates lazy wake, sleep, and always-on timers.
// Satisfied by *lifecycle.Manager.
type LifecycleController interface {
	Wake(ctx context.Context, computerID string) (ports.Endpoint, error)
	StopNow(ctx context.Context, computerID, reason string) (ports.State, error)
	SetAlwaysOn(ctx context.Context, computerID string, alwaysOn bool) error
}

// DeviceLister lists paired bot device IDs for an account so config/lifecycle
// commands can be fanned out when a computer is not pinned to one device_id.
type DeviceLister interface {
	ListDeviceIDs(ctx context.Context, accountID string) ([]string, error)
}

// AuditEntry is a secret-free hash-chained audit record emitted on computer mutations.
type AuditEntry struct {
	Actor       string
	Kind        string
	Tool        string
	Target      string
	Decision    string
	RuleID      string
	Params      map[string]any
	Result      map[string]any
	Tainted     bool
	TriggeredBy string
}

// AuditRecorder appends hash-chained audit entries outside any computers DB transaction.
type AuditRecorder interface {
	Append(ctx context.Context, entry AuditEntry) error
}

// Config configures the computers HTTP Handler.
type Config struct {
	// Computers is the tenant-scoped computers repository (required).
	Computers ports.ComputerRepo[compstore.Computer]

	// Tx optionally wraps single-store computer mutations in a transaction.
	// External stores (Auditor, Devices, Entitlements, Commands, Bus, Providers)
	// are NEVER invoked inside Tx.InTx to prevent SQLite single-connection deadlocks.
	Tx ports.Tx

	// Enforcer evaluates Casbin permissions (defense-in-depth).
	Enforcer Authorizer

	// RequireEnforcer causes Handler to fail closed with 503 if Enforcer is nil.
	// Automatically enabled by WireApp on hugo-cloud.
	RequireEnforcer bool

	// DeviceLocal marks the handler as running locally on hugod rather than in
	// hugo-cloud. When true, device-bound wake/sleep execute directly against
	// the local provider/lifecycle/store instead of re-forwarding over a tunnel.
	DeviceLocal bool

	// Entitlements optionally enforces companion, size, provider, always_on,
	// and monthly included compute hour limits.
	Entitlements EntitlementsChecker

	// Providers optionally maps provider IDs ("docker", "e2b", "fly", "host")
	// to ports.Provider implementations for create/start/stop/destroy.
	Providers map[string]ports.Provider

	// Lifecycle optionally delegates wake/sleep/always_on transitions to
	// lifecycle.Manager.
	Lifecycle LifecycleController

	// Commands optionally enqueues ordered cloud-to-bot commands on mutations
	// and offline wake/sleep requests.
	Commands ports.Commands

	// Forwarder optionally relays live wake/sleep requests over the device tunnel.
	Forwarder ports.Forwarder

	// Devices optionally lists account paired device IDs for command fan-out.
	Devices DeviceLister

	// Bus optionally publishes computer.state AsyncAPI EventEnvelopes.
	Bus ports.Bus

	// Auditor optionally writes hash-chained audit entries on mutations.
	Auditor AuditRecorder

	// AuthzAuditor optionally records cross-tenant refusal audit entries.
	AuthzAuditor authzenforcer.AuditRecorder

	// IdempotencyRepo stores tenant-scoped Idempotency-Key records. When nil,
	// a bounded in-memory repository is used so Idempotency-Key always works.
	IdempotencyRepo ports.Repo[httpx.IdempotencyRecord]

	// Clock supplies UTC timestamps (defaults to ports.RealClock{}).
	Clock ports.Clock

	// Logger receives structured api.api_computers logs (defaults to discard).
	Logger *slog.Logger

	// Tracer supplies OTel spans (defaults to otel.Tracer(tracerName)).
	Tracer trace.Tracer
}

// Handler serves the 7 OpenAPI computer operations using generated api/gen types.
type Handler struct {
	computers       ports.ComputerRepo[compstore.Computer]
	tx              ports.Tx
	enforcer        Authorizer
	requireEnforcer bool
	deviceLocal     bool
	entitlements    EntitlementsChecker
	providers       map[string]ports.Provider
	lifecycle       LifecycleController
	commands        ports.Commands
	forwarder       ports.Forwarder
	devices         DeviceLister
	bus             ports.Bus
	auditor         AuditRecorder
	authzAuditor    authzenforcer.AuditRecorder
	idempotencyMW   *httpx.IdempotencyMiddleware
	clock           ports.Clock
	logger          *slog.Logger
	tracer          trace.Tracer
}

// NewHandler constructs a computers API Handler from cfg.
func NewHandler(cfg Config) (*Handler, error) {
	if cfg.Computers == nil {
		return nil, fmt.Errorf("computers api: computers repository is required: %w", ports.ErrInvalidInput)
	}
	clk := cfg.Clock
	if clk == nil {
		clk = ports.RealClock{}
	}
	logger := cfg.Logger
	if logger == nil {
		logger = slog.New(slog.DiscardHandler)
	}
	tracer := cfg.Tracer
	if tracer == nil {
		tracer = otel.Tracer(tracerName)
	}

	provs := make(map[string]ports.Provider, len(cfg.Providers))
	for k, p := range cfg.Providers {
		if p == nil {
			continue
		}
		key := strings.ToLower(strings.TrimSpace(k))
		if key == "" {
			key = strings.ToLower(strings.TrimSpace(p.ID()))
		}
		if key != "" {
			provs[key] = p
		}
	}

	idempRepo := cfg.IdempotencyRepo
	if idempRepo == nil {
		idempRepo = corefakes.NewMemoryRepo[httpx.IdempotencyRecord](
			httpx.IdempotencyRecordID,
			corefakes.WithClone(httpx.CloneIdempotencyRecord),
		)
	}
	idempMW := httpx.NewIdempotencyMiddleware(httpx.IdempotencyConfig{
		Repo:         idempRepo,
		Clock:        clk,
		MaxBodyBytes: maxBodyBytes,
	})

	return &Handler{
		computers:       cfg.Computers,
		tx:              cfg.Tx,
		enforcer:        cfg.Enforcer,
		requireEnforcer: cfg.RequireEnforcer,
		deviceLocal:     cfg.DeviceLocal,
		entitlements:    cfg.Entitlements,
		providers:       provs,
		lifecycle:       cfg.Lifecycle,
		commands:        cfg.Commands,
		forwarder:       cfg.Forwarder,
		devices:         cfg.Devices,
		bus:             cfg.Bus,
		auditor:         cfg.Auditor,
		authzAuditor:    cfg.AuthzAuditor,
		idempotencyMW:   idempMW,
		clock:           clk,
		logger:          logger,
		tracer:          tracer,
	}, nil
}

// ComputersServer defines the 7 gen.ServerInterface methods implemented by Handler.
type ComputersServer interface {
	ListComputers(w http.ResponseWriter, r *http.Request, params gen.ListComputersParams)
	CreateComputer(w http.ResponseWriter, r *http.Request, params gen.CreateComputerParams)
	GetComputer(w http.ResponseWriter, r *http.Request, computerId string)
	UpdateComputer(w http.ResponseWriter, r *http.Request, computerId string, params gen.UpdateComputerParams)
	DeleteComputer(w http.ResponseWriter, r *http.Request, computerId string, params gen.DeleteComputerParams)
	WakeComputer(w http.ResponseWriter, r *http.Request, computerId string, params gen.WakeComputerParams)
	SleepComputer(w http.ResponseWriter, r *http.Request, computerId string, params gen.SleepComputerParams)
}

var _ ComputersServer = (*Handler)(nil)

type serverWrapper struct {
	gen.ServerInterface
	computers ComputersServer
}

// WrapServer composes the 7 computers handlers onto base (defaulting to
// gen.Unimplemented{} when base is nil).
func WrapServer(base gen.ServerInterface, c ComputersServer) gen.ServerInterface {
	if base == nil {
		base = gen.Unimplemented{}
	}
	if c == nil {
		return base
	}
	return &serverWrapper{
		ServerInterface: base,
		computers:       c,
	}
}

func (s *serverWrapper) ListComputers(w http.ResponseWriter, r *http.Request, params gen.ListComputersParams) {
	s.computers.ListComputers(w, r, params)
}

func (s *serverWrapper) CreateComputer(w http.ResponseWriter, r *http.Request, params gen.CreateComputerParams) {
	s.computers.CreateComputer(w, r, params)
}

func (s *serverWrapper) GetComputer(w http.ResponseWriter, r *http.Request, computerId string) {
	s.computers.GetComputer(w, r, computerId)
}

func (s *serverWrapper) UpdateComputer(w http.ResponseWriter, r *http.Request, computerId string, params gen.UpdateComputerParams) {
	s.computers.UpdateComputer(w, r, computerId, params)
}

func (s *serverWrapper) DeleteComputer(w http.ResponseWriter, r *http.Request, computerId string, params gen.DeleteComputerParams) {
	s.computers.DeleteComputer(w, r, computerId, params)
}

func (s *serverWrapper) WakeComputer(w http.ResponseWriter, r *http.Request, computerId string, params gen.WakeComputerParams) {
	s.computers.WakeComputer(w, r, computerId, params)
}

func (s *serverWrapper) SleepComputer(w http.ResponseWriter, r *http.Request, computerId string, params gen.SleepComputerParams) {
	s.computers.SleepComputer(w, r, computerId, params)
}

// -----------------------------------------------------------------------------
// Operation 1: GET /api/v1/computers (listComputers)
// -----------------------------------------------------------------------------

// ListComputers serves GET /api/v1/computers.
func (h *Handler) ListComputers(w http.ResponseWriter, r *http.Request, params gen.ListComputersParams) {
	ctx, span := h.tracer.Start(r.Context(), "api.computers.list")
	defer span.End()

	principal, acctCtx, ok := h.authorize(w, r.WithContext(ctx), authzActRead, "listComputers")
	if !ok {
		return
	}
	span.SetAttributes(attribute.String("account_id", principal.AccountID))

	opts := ports.ListOpts{
		Limit:  defaultListLimit,
		Filter: map[string]string{},
	}
	if params.Cursor != nil {
		opts.Cursor = strings.TrimSpace(*params.Cursor)
	}
	if params.Limit != nil {
		if *params.Limit < 1 || *params.Limit > maxListLimit {
			h.log(ctx, slog.LevelInfo, principal.AccountID, "", "", "list_validation_failed")
			writeValidationError(w, ctx, "/limit", fmt.Sprintf("limit must be between 1 and %d", maxListLimit))
			return
		}
		opts.Limit = *params.Limit
	}
	if params.Name != nil {
		name := strings.TrimSpace(*params.Name)
		if name != "" {
			if utf8.RuneCountInString(name) > maxNameRunes {
				h.log(ctx, slog.LevelInfo, principal.AccountID, "", "", "list_validation_failed")
				writeValidationError(w, ctx, "/name", fmt.Sprintf("name must be at most %d characters", maxNameRunes))
				return
			}
			opts.Filter["name"] = name
		}
	}
	if params.Provider != nil {
		p := strings.ToLower(strings.TrimSpace(*params.Provider))
		if p != "" {
			if !slices.Contains(validProviders, p) {
				h.log(ctx, slog.LevelInfo, principal.AccountID, "", "", "list_validation_failed")
				writeValidationError(w, ctx, "/provider", "provider must be one of docker, e2b, fly, host")
				return
			}
			opts.Filter["provider"] = p
		}
	}
	if params.State != nil {
		st := strings.ToLower(strings.TrimSpace(*params.State))
		if st != "" {
			if !slices.Contains(validStates, st) {
				h.log(ctx, slog.LevelInfo, principal.AccountID, "", "", "list_validation_failed")
				writeValidationError(w, ctx, "/state", "state must be one of creating, running, stopped, paused, gone, error")
				return
			}
			opts.Filter["state"] = st
		}
	}
	if params.Role != nil {
		role := strings.ToLower(strings.TrimSpace(*params.Role))
		if role != "" {
			if !slices.Contains(validRoles, role) {
				h.log(ctx, slog.LevelInfo, principal.AccountID, "", "", "list_validation_failed")
				writeValidationError(w, ctx, "/role", "role must be one of primary, additional, host, own_provider, byok_companion")
				return
			}
			opts.Filter["role"] = role
		}
	}
	if params.Region != nil {
		reg := strings.TrimSpace(*params.Region)
		if reg != "" {
			if utf8.RuneCountInString(reg) > maxRegionRunes {
				h.log(ctx, slog.LevelInfo, principal.AccountID, "", "", "list_validation_failed")
				writeValidationError(w, ctx, "/region", fmt.Sprintf("region must be at most %d characters", maxRegionRunes))
				return
			}
			opts.Filter["region"] = reg
		}
	}
	if params.DeviceId != nil {
		devID := strings.TrimSpace(*params.DeviceId)
		if devID != "" {
			if !compstore.IsValidULID(devID) {
				h.log(ctx, slog.LevelInfo, principal.AccountID, "", "", "list_validation_failed")
				writeValidationError(w, ctx, "/device_id", "device_id must be a valid 26-character ULID")
				return
			}
			opts.Filter["device_id"] = devID
		}
	}
	if params.AlwaysOn != nil {
		opts.Filter["always_on"] = strconv.FormatBool(*params.AlwaysOn)
	}

	page, err := h.computers.List(acctCtx, opts)
	if err != nil {
		if errors.Is(err, ports.ErrInvalidInput) {
			h.log(ctx, slog.LevelInfo, principal.AccountID, "", "", "list_validation_failed")
			writeValidationError(w, ctx, "/cursor", "invalid cursor or filter parameter")
			return
		}
		span.RecordError(err)
		span.SetStatus(codes.Error, "list_computers_failed")
		h.log(ctx, slog.LevelError, principal.AccountID, "", "", "list_error")
		httpx.ErrorContext(w, ctx, http.StatusInternalServerError, httpx.CodeInternal, errors.New("failed to list computers"))
		return
	}

	items := make([]gen.Computer, 0, len(page.Items))
	for _, rec := range page.Items {
		items = append(items, toGenComputer(rec))
	}

	resp := gen.ListComputers200JSONResponse{
		Headers: gen.ListComputers200ResponseHeaders{
			XHugoVersion: strPtr(buildinfo.FullVersion()),
			XHugoCommit:  strPtr(buildinfo.ShortHash()),
		},
	}
	resp.Body.Items = items
	if page.NextCursor != "" {
		next := page.NextCursor
		resp.Body.NextCursor = &next
		if link := buildNextLinkHeader(r.URL, next); link != "" {
			w.Header().Set("Link", link)
		}
	}

	h.log(ctx, slog.LevelInfo, principal.AccountID, "", "", "list_ok")
	_ = resp.VisitListComputersResponse(w)
}

// -----------------------------------------------------------------------------
// Operation 2: POST /api/v1/computers (createComputer)
// -----------------------------------------------------------------------------

// CreateComputer serves POST /api/v1/computers.
func (h *Handler) CreateComputer(w http.ResponseWriter, r *http.Request, params gen.CreateComputerParams) {
	ctx, span := h.tracer.Start(r.Context(), "api.computers.create")
	defer span.End()

	principal, acctCtx, ok := h.authorize(w, r.WithContext(ctx), authzActWrite, "createComputer")
	if !ok {
		return
	}
	span.SetAttributes(attribute.String("account_id", principal.AccountID))

	h.withIdempotency(w, r.WithContext(acctCtx), func(rw http.ResponseWriter, req *http.Request) {
		h.createComputer(rw, req, principal, params)
	})
}

func (h *Handler) createComputer(
	w http.ResponseWriter,
	r *http.Request,
	principal authzenforcer.Principal,
	params gen.CreateComputerParams,
) {
	ctx := r.Context()
	rawBody, bodyMap, ok := readJSONObjectBody(w, r, false)
	if !ok {
		h.log(ctx, slog.LevelInfo, principal.AccountID, "", "", "create_validation_failed")
		return
	}

	// Reject explicit cross-tenant account_id in body with 404 before 422.
	if rawAcct, hasAcct := bodyMap["account_id"]; hasAcct && rawAcct != nil {
		if acctStr, isStr := rawAcct.(string); isStr && strings.TrimSpace(acctStr) != "" &&
			!sameTenant(principal, acctStr) {
			h.rejectCrossTenant(w, r, principal, authzActWrite)
			return
		}
	}

	input, fieldErr := parseCreateInput(bodyMap)
	if fieldErr != nil {
		h.log(ctx, slog.LevelInfo, principal.AccountID, "", "", "create_validation_failed")
		writeValidationError(w, ctx, fieldErr.Field, fieldErr.Message)
		return
	}

	if input.DeviceID != "" {
		if devErr := h.verifyDevice(ctx, principal.AccountID, input.DeviceID); devErr != nil {
			h.log(ctx, slog.LevelInfo, principal.AccountID, "", "", "create_device_invalid")
			writeValidationError(w, ctx, devErr.Field, devErr.Message)
			return
		}
	}

	// Duplicate name check within account -> 409 conflict.
	if _, err := findComputerByName(ctx, h.computers, input.Name); err == nil {
		h.log(ctx, slog.LevelInfo, principal.AccountID, "", "", "create_conflict")
		httpx.ErrorContext(w, ctx, http.StatusConflict, httpx.CodeConflict,
			fmt.Errorf("computer named %q already exists in this account", input.Name))
		return
	} else if !errors.Is(err, ports.ErrNotFound) {
		h.log(ctx, slog.LevelError, principal.AccountID, "", "", "create_lookup_error")
		httpx.ErrorContext(w, ctx, http.StatusInternalServerError, httpx.CodeInternal, errors.New("failed to verify computer name uniqueness"))
		return
	}

	// Enforce account entitlements for companion providers before invoking any
	// provider API call. "host" represents the user's own machine running hugod
	// rather than a cloud-allocated companion VM.
	if h.entitlements != nil && input.Provider != "host" {
		entErr := h.entitlements.CheckCreateCompanion(ctx, principal.AccountID, entitlements.CreateCompanionRequest{
			Size:         input.Size,
			Provider:     input.Provider,
			Role:         input.Role,
			ProviderRef:  input.ProviderRef,
			AlwaysOn:     input.AlwaysOn,
			OwnProvider:  input.OwnProvider,
			MemberUserID: principal.UserID,
		})
		if entErr != nil {
			h.writeEntitlementError(w, r, principal.AccountID, "create_entitlement_denied", entErr)
			return
		}
	}

	now := h.clock.Now().UTC()
	compID := compstore.NewULID()
	rec := compstore.Computer{
		ID:        compID,
		AccountID: principal.AccountID,
		Name:      input.Name,
		Provider:  input.Provider,
		Size:      input.Size,
		State:     string(ports.StateStopped),
		Role:      input.Role,
		AlwaysOn:  input.AlwaysOn,
		CreatedAt: now,
	}
	if input.Region != "" {
		reg := input.Region
		rec.Region = &reg
	}
	if input.DeviceID != "" {
		dev := input.DeviceID
		rec.DeviceID = &dev
	}
	if input.ProviderRef != "" {
		ref := input.ProviderRef
		rec.ProviderRef = &ref
	}

	// Provision via configured provider OUTSIDE any DB transaction.
	var createdRef *ports.Ref
	prov := h.providerFor(input.Provider)
	if prov != nil && input.ProviderRef == "" {
		boxToken, tokErr := generateBoxToken()
		if tokErr != nil {
			h.log(ctx, slog.LevelError, principal.AccountID, "", "", "create_token_error")
			httpx.ErrorContext(w, ctx, http.StatusInternalServerError, httpx.CodeInternal, errors.New("failed to generate computer token"))
			return
		}
		ref, provErr := prov.Create(ctx, ports.Spec{
			ComputerID: compID,
			Size:       ports.ComputerSize(input.Size),
			Region:     input.Region,
			Image:      input.Image,
			BoxToken:   boxToken,
			Labels: map[string]string{
				"hugo.account_id":  principal.AccountID,
				"hugo.computer_id": compID,
				"hugo.name":        input.Name,
			},
		})
		if provErr != nil {
			h.writeProviderError(w, r, principal.AccountID, "create_provider_error", provErr)
			return
		}
		if ref != nil {
			createdRef = ref
			if strings.TrimSpace(ref.ProviderRef) != "" {
				pr := strings.TrimSpace(ref.ProviderRef)
				rec.ProviderRef = &pr
			}
			if strings.TrimSpace(ref.Region) != "" && rec.Region == nil {
				rg := strings.TrimSpace(ref.Region)
				rec.Region = &rg
			}
		}
		rec.State = string(ports.StateRunning)
		t := now
		rec.LastActiveAt = &t
	} else if input.Provider == "host" {
		rec.State = string(ports.StateRunning)
		t := now
		rec.LastActiveAt = &t
	}

	// Persist computer row in its own transaction (never calling external stores inside Tx).
	if err := h.inComputersTx(ctx, func(txCtx context.Context) error {
		return h.computers.Put(txCtx, rec)
	}); err != nil {
		// Best-effort cleanup of provisioned cloud machine if persistence failed.
		if prov != nil && createdRef != nil {
			_ = prov.Destroy(context.WithoutCancel(ctx), *createdRef)
		}
		if errors.Is(err, ports.ErrConflict) {
			h.log(ctx, slog.LevelInfo, principal.AccountID, "", "", "create_conflict")
			httpx.ErrorContext(w, ctx, http.StatusConflict, httpx.CodeConflict, errors.New("computer conflict"))
			return
		}
		h.log(ctx, slog.LevelError, principal.AccountID, "", "", "create_store_error")
		httpx.ErrorContext(w, ctx, http.StatusInternalServerError, httpx.CodeInternal, errors.New("failed to persist computer"))
		return
	}

	// Post-commit side effects strictly outside Tx (SQLite single-connection deadlock safety).
	h.recordAudit(ctx, principal, "computer.create", rec.ID, "allow", map[string]any{
		"name":      rec.Name,
		"provider":  rec.Provider,
		"size":      rec.Size,
		"role":      rec.Role,
		"always_on": rec.AlwaysOn,
	}, map[string]any{
		"computer_id": rec.ID,
		"state":       rec.State,
	})
	h.publishComputerState(ctx, principal.AccountID, rec, "created")

	idemKey := extractIdempotencyKey(params.IdempotencyKey, r)
	h.enqueueComputerCommand(ctx, principal.AccountID, rec.DeviceID, CommandTypeComputerCreate, ComputerCommandPayload{
		Computer:       rec,
		IdempotencyKey: idemKey,
		Actor:          forwardActor(principal),
	})

	_ = rawBody
	h.log(ctx, slog.LevelInfo, principal.AccountID, "", "", "create_ok")
	resp := gen.CreateComputer200JSONResponse{
		Body: toGenComputer(rec),
		Headers: gen.CreateComputer200ResponseHeaders{
			XHugoVersion: strPtr(buildinfo.FullVersion()),
			XHugoCommit:  strPtr(buildinfo.ShortHash()),
		},
	}
	_ = resp.VisitCreateComputerResponse(w)
}

// -----------------------------------------------------------------------------
// Operation 3: GET /api/v1/computers/{computerId} (getComputer)
// -----------------------------------------------------------------------------

// GetComputer serves GET /api/v1/computers/{computerId}.
func (h *Handler) GetComputer(w http.ResponseWriter, r *http.Request, computerId string) {
	ctx, span := h.tracer.Start(r.Context(), "api.computers.get")
	defer span.End()

	principal, acctCtx, ok := h.authorizeForResource(w, r.WithContext(ctx), computerId, authzActRead, "getComputer")
	if !ok {
		return
	}
	span.SetAttributes(attribute.String("account_id", principal.AccountID))

	id := strings.TrimSpace(computerId)
	if id == "" || len(id) > 26 || strings.ContainsAny(id, " \t\r\n") {
		h.log(ctx, slog.LevelInfo, principal.AccountID, "", "", "get_not_found")
		httpx.ErrorContext(w, ctx, http.StatusNotFound, httpx.CodeNotFound, ports.ErrNotFound)
		return
	}

	rec, err := h.computers.Get(acctCtx, id)
	if err != nil {
		if errors.Is(err, ports.ErrNotFound) {
			h.log(ctx, slog.LevelInfo, principal.AccountID, "", "", "get_not_found")
			httpx.ErrorContext(w, ctx, http.StatusNotFound, httpx.CodeNotFound, ports.ErrNotFound)
			return
		}
		span.RecordError(err)
		span.SetStatus(codes.Error, "get_computer_failed")
		h.log(ctx, slog.LevelError, principal.AccountID, "", "", "get_error")
		httpx.ErrorContext(w, ctx, http.StatusInternalServerError, httpx.CodeInternal, errors.New("failed to get computer"))
		return
	}

	h.log(ctx, slog.LevelInfo, principal.AccountID, "", "", "get_ok")
	resp := gen.GetComputer200JSONResponse{
		Body: toGenComputer(rec),
		Headers: gen.GetComputer200ResponseHeaders{
			XHugoVersion: strPtr(buildinfo.FullVersion()),
			XHugoCommit:  strPtr(buildinfo.ShortHash()),
		},
	}
	_ = resp.VisitGetComputerResponse(w)
}

// -----------------------------------------------------------------------------
// Operation 4: PATCH /api/v1/computers/{computerId} (updateComputer)
// -----------------------------------------------------------------------------

// UpdateComputer serves PATCH /api/v1/computers/{computerId}.
func (h *Handler) UpdateComputer(w http.ResponseWriter, r *http.Request, computerId string, params gen.UpdateComputerParams) {
	ctx, span := h.tracer.Start(r.Context(), "api.computers.update")
	defer span.End()

	principal, acctCtx, ok := h.authorizeForResource(w, r.WithContext(ctx), computerId, authzActWrite, "updateComputer")
	if !ok {
		return
	}
	span.SetAttributes(attribute.String("account_id", principal.AccountID))

	h.withIdempotency(w, r.WithContext(acctCtx), func(rw http.ResponseWriter, req *http.Request) {
		h.updateComputer(rw, req, principal, computerId, params)
	})
}

func (h *Handler) updateComputer(
	w http.ResponseWriter,
	r *http.Request,
	principal authzenforcer.Principal,
	computerId string,
	params gen.UpdateComputerParams,
) {
	ctx := r.Context()

	// Look up tenant-owned computer FIRST so cross-tenant or unknown IDs always
	// return 404 not_found before body validation (422).
	id := strings.TrimSpace(computerId)
	if id == "" || len(id) > 26 || strings.ContainsAny(id, " \t\r\n") {
		h.log(ctx, slog.LevelInfo, principal.AccountID, "", "", "update_not_found")
		httpx.ErrorContext(w, ctx, http.StatusNotFound, httpx.CodeNotFound, ports.ErrNotFound)
		return
	}
	existing, err := h.computers.Get(ctx, id)
	if err != nil {
		if errors.Is(err, ports.ErrNotFound) {
			h.log(ctx, slog.LevelInfo, principal.AccountID, "", "", "update_not_found")
			httpx.ErrorContext(w, ctx, http.StatusNotFound, httpx.CodeNotFound, ports.ErrNotFound)
			return
		}
		h.log(ctx, slog.LevelError, principal.AccountID, "", "", "update_lookup_error")
		httpx.ErrorContext(w, ctx, http.StatusInternalServerError, httpx.CodeInternal, errors.New("failed to load computer"))
		return
	}

	_, bodyMap, ok := readJSONObjectBody(w, r, false)
	if !ok {
		h.log(ctx, slog.LevelInfo, principal.AccountID, "", "", "update_validation_failed")
		return
	}

	patch, fieldErr := parseUpdateInput(bodyMap)
	if fieldErr != nil {
		h.log(ctx, slog.LevelInfo, principal.AccountID, "", "", "update_validation_failed")
		writeValidationError(w, ctx, fieldErr.Field, fieldErr.Message)
		return
	}

	if patch.DeviceIDSet && patch.DeviceID != nil {
		if devErr := h.verifyDevice(ctx, principal.AccountID, *patch.DeviceID); devErr != nil {
			h.log(ctx, slog.LevelInfo, principal.AccountID, "", "", "update_device_invalid")
			writeValidationError(w, ctx, devErr.Field, devErr.Message)
			return
		}
	}

	updated := existing
	if patch.Name != nil {
		if *patch.Name != existing.Name {
			if other, err := findComputerByName(ctx, h.computers, *patch.Name); err == nil && other.ID != existing.ID {
				h.log(ctx, slog.LevelInfo, principal.AccountID, "", "", "update_conflict")
				httpx.ErrorContext(w, ctx, http.StatusConflict, httpx.CodeConflict,
					fmt.Errorf("computer named %q already exists in this account", *patch.Name))
				return
			} else if err != nil && !errors.Is(err, ports.ErrNotFound) {
				h.log(ctx, slog.LevelError, principal.AccountID, "", "", "update_lookup_error")
				httpx.ErrorContext(w, ctx, http.StatusInternalServerError, httpx.CodeInternal, errors.New("failed to verify computer name"))
				return
			}
		}
		updated.Name = *patch.Name
	}
	if patch.Size != nil {
		updated.Size = *patch.Size
	}
	if patch.RegionSet {
		updated.Region = patch.Region
	}
	if patch.Role != nil {
		updated.Role = *patch.Role
	}
	if patch.AlwaysOn != nil {
		updated.AlwaysOn = *patch.AlwaysOn
	}
	if patch.DeviceIDSet {
		updated.DeviceID = patch.DeviceID
	}

	if patch.Role != nil {
		if roleErr := validateRoleProvider(existing.Provider, updated.Role); roleErr != nil {
			h.log(ctx, slog.LevelInfo, principal.AccountID, "", "", "update_validation_failed")
			writeValidationError(w, ctx, roleErr.Field, roleErr.Message)
			return
		}
	}

	// Enforce companion entitlements if a PATCH promotes a local computer into a
	// cloud companion role.
	if h.entitlements != nil && entitlements.IsLocalDockerComputer(existing) && !entitlements.IsLocalDockerComputer(updated) {
		if entErr := h.entitlements.CheckCreateCompanion(ctx, principal.AccountID, entitlements.CreateCompanionRequest{
			Size:         updated.Size,
			Provider:     updated.Provider,
			Role:         updated.Role,
			ProviderRef:  derefString(updated.ProviderRef),
			AlwaysOn:     updated.AlwaysOn,
			OwnProvider:  entitlements.IsOwnProviderComputer(updated),
			MemberUserID: principal.UserID,
		}); entErr != nil {
			h.writeEntitlementError(w, r, principal.AccountID, "update_entitlement_denied", entErr)
			return
		}
	}

	// Enforce entitlements when flipping always_on false -> true or changing size
	// for cloud companion computers (local Docker / host machines are excluded).
	if h.entitlements != nil && !entitlements.IsLocalDockerComputer(updated) {
		if !existing.AlwaysOn && updated.AlwaysOn {
			if entErr := h.entitlements.CheckAlwaysOn(ctx, principal.AccountID, entitlements.CheckAlwaysOnRequest{
				Provider:     updated.Provider,
				Role:         updated.Role,
				MemberUserID: principal.UserID,
			}); entErr != nil {
				h.writeEntitlementError(w, r, principal.AccountID, "update_entitlement_denied", entErr)
				return
			}
		}
		if patch.Size != nil && *patch.Size != existing.Size {
			// Verify size is permitted on account's plan without re-checking companion count
			// by checking only when size changed.
			if entErr := h.checkSizeAllowed(ctx, principal.AccountID, updated); entErr != nil {
				h.writeEntitlementError(w, r, principal.AccountID, "update_entitlement_denied", entErr)
				return
			}
		}
	}

	if err := h.inComputersTx(ctx, func(txCtx context.Context) error {
		return h.computers.Put(txCtx, updated)
	}); err != nil {
		if errors.Is(err, ports.ErrConflict) {
			h.log(ctx, slog.LevelInfo, principal.AccountID, "", "", "update_conflict")
			httpx.ErrorContext(w, ctx, http.StatusConflict, httpx.CodeConflict, errors.New("computer conflict"))
			return
		}
		h.log(ctx, slog.LevelError, principal.AccountID, "", "", "update_store_error")
		httpx.ErrorContext(w, ctx, http.StatusInternalServerError, httpx.CodeInternal, errors.New("failed to update computer"))
		return
	}

	// Notify lifecycle manager outside Tx if always_on changed.
	if h.lifecycle != nil && existing.AlwaysOn != updated.AlwaysOn {
		_ = h.lifecycle.SetAlwaysOn(ctx, updated.ID, updated.AlwaysOn)
	}

	h.recordAudit(ctx, principal, "computer.update", updated.ID, "allow", map[string]any{
		"name":      updated.Name,
		"size":      updated.Size,
		"role":      updated.Role,
		"always_on": updated.AlwaysOn,
	}, map[string]any{
		"computer_id": updated.ID,
		"state":       updated.State,
	})

	idemKey := extractIdempotencyKey(params.IdempotencyKey, r)
	h.enqueueComputerCommand(ctx, principal.AccountID, updated.DeviceID, CommandTypeComputerUpdate, ComputerCommandPayload{
		Computer:       updated,
		IdempotencyKey: idemKey,
		Actor:          forwardActor(principal),
	})

	h.log(ctx, slog.LevelInfo, principal.AccountID, "", "", "update_ok")
	resp := gen.UpdateComputer200JSONResponse{
		Body: toGenComputer(updated),
		Headers: gen.UpdateComputer200ResponseHeaders{
			XHugoVersion: strPtr(buildinfo.FullVersion()),
			XHugoCommit:  strPtr(buildinfo.ShortHash()),
		},
	}
	_ = resp.VisitUpdateComputerResponse(w)
}

// -----------------------------------------------------------------------------
// Operation 5: DELETE /api/v1/computers/{computerId} (deleteComputer)
// -----------------------------------------------------------------------------

// DeleteComputer serves DELETE /api/v1/computers/{computerId}.
func (h *Handler) DeleteComputer(w http.ResponseWriter, r *http.Request, computerId string, params gen.DeleteComputerParams) {
	ctx, span := h.tracer.Start(r.Context(), "api.computers.delete")
	defer span.End()

	principal, acctCtx, ok := h.authorizeForResource(w, r.WithContext(ctx), computerId, authzActAdmin, "deleteComputer")
	if !ok {
		return
	}
	span.SetAttributes(attribute.String("account_id", principal.AccountID))

	h.withIdempotency(w, r.WithContext(acctCtx), func(rw http.ResponseWriter, req *http.Request) {
		h.deleteComputer(rw, req, principal, computerId, params)
	})
}

func (h *Handler) deleteComputer(
	w http.ResponseWriter,
	r *http.Request,
	principal authzenforcer.Principal,
	computerId string,
	params gen.DeleteComputerParams,
) {
	ctx := r.Context()
	id := strings.TrimSpace(computerId)
	if id == "" || len(id) > 26 || strings.ContainsAny(id, " \t\r\n") {
		h.log(ctx, slog.LevelInfo, principal.AccountID, "", "", "delete_not_found")
		httpx.ErrorContext(w, ctx, http.StatusNotFound, httpx.CodeNotFound, ports.ErrNotFound)
		return
	}

	existing, err := h.computers.Get(ctx, id)
	if err != nil {
		if errors.Is(err, ports.ErrNotFound) {
			h.log(ctx, slog.LevelInfo, principal.AccountID, "", "", "delete_not_found")
			httpx.ErrorContext(w, ctx, http.StatusNotFound, httpx.CodeNotFound, ports.ErrNotFound)
			return
		}
		h.log(ctx, slog.LevelError, principal.AccountID, "", "", "delete_lookup_error")
		httpx.ErrorContext(w, ctx, http.StatusInternalServerError, httpx.CodeInternal, errors.New("failed to load computer"))
		return
	}

	// Destroy provisioned provider machine OUTSIDE any DB transaction.
	if prov := h.providerFor(existing.Provider); prov != nil && existing.ProviderRef != nil && strings.TrimSpace(*existing.ProviderRef) != "" {
		ref := ports.Ref{
			Provider:    existing.Provider,
			ProviderRef: strings.TrimSpace(*existing.ProviderRef),
			Region:      derefString(existing.Region),
		}
		if err := prov.Destroy(ctx, ref); err != nil && !errors.Is(err, ports.ErrComputerNotFound) && !errors.Is(err, ports.ErrNotFound) {
			h.writeProviderError(w, r, principal.AccountID, "delete_provider_error", err)
			return
		}
	}

	if err := h.inComputersTx(ctx, func(txCtx context.Context) error {
		return h.computers.Delete(txCtx, existing.ID)
	}); err != nil {
		if errors.Is(err, ports.ErrNotFound) {
			h.log(ctx, slog.LevelInfo, principal.AccountID, "", "", "delete_not_found")
			httpx.ErrorContext(w, ctx, http.StatusNotFound, httpx.CodeNotFound, ports.ErrNotFound)
			return
		}
		h.log(ctx, slog.LevelError, principal.AccountID, "", "", "delete_store_error")
		httpx.ErrorContext(w, ctx, http.StatusInternalServerError, httpx.CodeInternal, errors.New("failed to delete computer"))
		return
	}

	gone := existing
	gone.State = string(ports.StateGone)
	h.recordAudit(ctx, principal, "computer.delete", existing.ID, "allow", map[string]any{
		"name":     existing.Name,
		"provider": existing.Provider,
	}, map[string]any{
		"computer_id": existing.ID,
		"state":       gone.State,
	})
	h.publishComputerState(ctx, principal.AccountID, gone, "deleted")

	idemKey := extractIdempotencyKey(params.IdempotencyKey, r)
	h.enqueueComputerCommand(ctx, principal.AccountID, existing.DeviceID, CommandTypeComputerDelete, ComputerCommandPayload{
		ComputerID:     existing.ID,
		Computer:       gone,
		IdempotencyKey: idemKey,
		Actor:          forwardActor(principal),
	})

	h.log(ctx, slog.LevelInfo, principal.AccountID, "", "", "delete_ok")
	resp := gen.DeleteComputer204Response{
		Headers: gen.DeleteComputer204ResponseHeaders{
			XHugoVersion: strPtr(buildinfo.FullVersion()),
			XHugoCommit:  strPtr(buildinfo.ShortHash()),
		},
	}
	_ = resp.VisitDeleteComputerResponse(w)
}

// -----------------------------------------------------------------------------
// Operation 6: POST /api/v1/computers/{computerId}/wake (wakeComputer)
// -----------------------------------------------------------------------------

// WakeComputer serves POST /api/v1/computers/{computerId}/wake.
func (h *Handler) WakeComputer(w http.ResponseWriter, r *http.Request, computerId string, params gen.WakeComputerParams) {
	ctx, span := h.tracer.Start(r.Context(), "api.computers.wake")
	defer span.End()

	principal, acctCtx, ok := h.authorizeForResource(w, r.WithContext(ctx), computerId, authzActWrite, "wakeComputer")
	if !ok {
		return
	}
	span.SetAttributes(attribute.String("account_id", principal.AccountID))

	h.withIdempotency(w, r.WithContext(acctCtx), func(rw http.ResponseWriter, req *http.Request) {
		h.wakeComputer(rw, req, principal, computerId, params)
	})
}

func (h *Handler) wakeComputer(
	w http.ResponseWriter,
	r *http.Request,
	principal authzenforcer.Principal,
	computerId string,
	params gen.WakeComputerParams,
) {
	ctx := r.Context()

	// Lookup tenant-owned computer FIRST (cross-tenant 404 before 422).
	id := strings.TrimSpace(computerId)
	if id == "" || len(id) > 26 || strings.ContainsAny(id, " \t\r\n") {
		h.log(ctx, slog.LevelInfo, principal.AccountID, "", "", "wake_not_found")
		httpx.ErrorContext(w, ctx, http.StatusNotFound, httpx.CodeNotFound, ports.ErrNotFound)
		return
	}
	existing, err := h.computers.Get(ctx, id)
	if err != nil {
		if errors.Is(err, ports.ErrNotFound) {
			h.log(ctx, slog.LevelInfo, principal.AccountID, "", "", "wake_not_found")
			httpx.ErrorContext(w, ctx, http.StatusNotFound, httpx.CodeNotFound, ports.ErrNotFound)
			return
		}
		h.log(ctx, slog.LevelError, principal.AccountID, "", "", "wake_lookup_error")
		httpx.ErrorContext(w, ctx, http.StatusInternalServerError, httpx.CodeInternal, errors.New("failed to load computer"))
		return
	}

	rawBody, bodyMap, ok := readJSONObjectBody(w, r, true)
	if !ok {
		h.log(ctx, slog.LevelInfo, principal.AccountID, "", "", "wake_validation_failed")
		return
	}
	ctrl, fieldErr := parsePowerInput(bodyMap)
	if fieldErr != nil {
		h.log(ctx, slog.LevelInfo, principal.AccountID, "", "", "wake_validation_failed")
		writeValidationError(w, ctx, fieldErr.Field, fieldErr.Message)
		return
	}

	if existing.State == string(ports.StateGone) {
		h.log(ctx, slog.LevelInfo, principal.AccountID, "", "", "wake_conflict")
		httpx.ErrorContext(w, ctx, http.StatusConflict, httpx.CodeConflict, errors.New("computer has been destroyed and cannot be woken"))
		return
	}

	// Idempotent fast path when already running.
	if existing.State == string(ports.StateRunning) && !ctrl.Forward {
		now := h.clock.Now().UTC()
		existing.LastActiveAt = &now
		_ = h.inComputersTx(ctx, func(txCtx context.Context) error {
			return updateComputerState(txCtx, h.computers, existing)
		})
		h.log(ctx, slog.LevelInfo, principal.AccountID, "", "", "wake_already_running")
		resp := gen.WakeComputer200JSONResponse{
			Body: toGenComputer(existing),
			Headers: gen.WakeComputer200ResponseHeaders{
				XHugoVersion: strPtr(buildinfo.FullVersion()),
				XHugoCommit:  strPtr(buildinfo.ShortHash()),
			},
		}
		_ = resp.VisitWakeComputerResponse(w)
		return
	}

	// Enforce monthly included cloud compute hours when waking a cloud-hosted companion
	// ("host" represents the user's own machine and is never metered on cloud hours).
	if h.entitlements != nil && existing.Provider != "host" {
		if entErr := h.entitlements.CheckComputerHours(ctx, principal.AccountID, entitlements.CheckComputerHoursRequest{
			Provider:       existing.Provider,
			Role:           existing.Role,
			ProviderRef:    derefString(existing.ProviderRef),
			EstimatedHours: ctrl.EstimatedHours,
			OwnProvider:    entitlements.IsOwnProviderComputer(existing),
			MemberUserID:   principal.UserID,
		}); entErr != nil {
			h.writeEntitlementError(w, r, principal.AccountID, "wake_entitlement_denied", entErr)
			return
		}
	}

	idemKey := extractIdempotencyKey(params.IdempotencyKey, r)

	// Device-managed path (tunnel forward or offline queue / fail-closed 503 bot_offline):
	// used on hugo-cloud (!h.deviceLocal) when a computer is pinned to a paired device_id
	// AND either explicit forward is requested or no local/cloud provider or lifecycle owns it.
	deviceID := strings.TrimSpace(derefString(existing.DeviceID))
	prov := h.providerFor(existing.Provider)
	if !h.deviceLocal && deviceID != "" && (ctrl.Forward || (h.lifecycle == nil && prov == nil)) {
		if h.forwarder != nil {
			updatedRec, handled, fwdErr := h.forwardPower(ctx, w, r, principal, existing, deviceID, "wake", rawBody, idemKey, ctrl.Reason, map[string]any{
				"reason":  ctrl.Reason,
				"forward": true,
			})
			if handled {
				return
			}
			if fwdErr == nil {
				h.log(ctx, slog.LevelInfo, principal.AccountID, "", "", "wake_forwarded")
				resp := gen.WakeComputer200JSONResponse{
					Body: toGenComputer(updatedRec),
					Headers: gen.WakeComputer200ResponseHeaders{
						XHugoVersion: strPtr(buildinfo.FullVersion()),
						XHugoCommit:  strPtr(buildinfo.ShortHash()),
					},
				}
				_ = resp.VisitWakeComputerResponse(w)
				return
			}
			// fwdErr is ports.ErrBotOffline — fall through to queue unless ctrl.Forward.
		}
		if ctrl.Forward {
			h.log(ctx, slog.LevelInfo, principal.AccountID, "", "", "wake_bot_offline")
			httpx.ErrorContext(w, ctx, http.StatusServiceUnavailable, httpx.CodeBotOffline, ports.ErrBotOffline)
			return
		}
		if h.commands != nil {
			payload, err := marshalCommandPayload(ComputerCommandPayload{
				ComputerID:     existing.ID,
				Reason:         ctrl.Reason,
				IdempotencyKey: idemKey,
				Actor:          forwardActor(principal),
			})
			if err != nil {
				h.log(ctx, slog.LevelError, principal.AccountID, "", "", "wake_marshal_error")
				httpx.ErrorContext(w, ctx, http.StatusInternalServerError, httpx.CodeInternal, errors.New("failed to enqueue wake command"))
				return
			}
			cmd, err := h.commands.Enqueue(ctx, deviceID, CommandTypeComputerWake, payload)
			if err != nil {
				h.log(ctx, slog.LevelError, principal.AccountID, "", "", "wake_enqueue_error")
				httpx.ErrorContext(w, ctx, http.StatusServiceUnavailable, httpx.CodeUnavailable, errors.New("failed to enqueue wake command"))
				return
			}
			cmdID := commandIDOf(cmd)
			h.recordAudit(ctx, principal, "computer.wake", existing.ID, "allow", map[string]any{
				"reason": ctrl.Reason,
				"queued": true,
			}, map[string]any{
				"computer_id": existing.ID,
				"state":       existing.State,
				"queued":      true,
				"command_id":  cmdID,
			})
			h.log(ctx, slog.LevelInfo, principal.AccountID, "", "", "wake_queued")
			resp := gen.WakeComputer202JSONResponse{
				Body: toGenComputer(existing),
				Headers: gen.WakeComputer202ResponseHeaders{
					XHugoVersion:   strPtr(buildinfo.FullVersion()),
					XHugoCommit:    strPtr(buildinfo.ShortHash()),
					XHugoQueued:    strPtr("true"),
					XHugoCommandId: strPtr(cmdID),
				},
			}
			_ = resp.VisitWakeComputerResponse(w)
			return
		}
		// Fail closed: never fall through to local/provider wake when device-bound
		// has neither an active tunnel nor a durable command queue.
		h.log(ctx, slog.LevelInfo, principal.AccountID, "", "", "wake_bot_offline")
		httpx.ErrorContext(w, ctx, http.StatusServiceUnavailable, httpx.CodeBotOffline, ports.ErrBotOffline)
		return
	}

	// Cloud/local lifecycle or direct provider wake path.
	now := h.clock.Now().UTC()
	if h.lifecycle != nil {
		if _, err := h.lifecycle.Wake(ctx, existing.ID); err != nil {
			h.writeProviderError(w, r, principal.AccountID, "wake_lifecycle_error", err)
			return
		}
		if refreshed, err := h.computers.Get(ctx, existing.ID); err == nil {
			existing = refreshed
		} else {
			existing.State = string(ports.StateRunning)
			existing.LastActiveAt = &now
		}
	} else {
		if prov != nil && existing.ProviderRef != nil && strings.TrimSpace(*existing.ProviderRef) != "" {
			ref := ports.Ref{
				Provider:    existing.Provider,
				ProviderRef: strings.TrimSpace(*existing.ProviderRef),
				Region:      derefString(existing.Region),
			}
			if err := prov.Start(ctx, ref); err != nil {
				h.writeProviderError(w, r, principal.AccountID, "wake_provider_error", err)
				return
			}
		}
		existing.State = string(ports.StateRunning)
		existing.LastActiveAt = &now
		if err := h.inComputersTx(ctx, func(txCtx context.Context) error {
			return updateComputerState(txCtx, h.computers, existing)
		}); err != nil {
			h.log(ctx, slog.LevelError, principal.AccountID, "", "", "wake_store_error")
			httpx.ErrorContext(w, ctx, http.StatusInternalServerError, httpx.CodeInternal, errors.New("failed to persist computer wake state"))
			return
		}
		h.publishComputerState(ctx, principal.AccountID, existing, nonEmpty(ctrl.Reason, "wake"))
	}

	h.recordAudit(ctx, principal, "computer.wake", existing.ID, "allow", map[string]any{
		"reason": ctrl.Reason,
	}, map[string]any{
		"computer_id": existing.ID,
		"state":       existing.State,
	})

	h.log(ctx, slog.LevelInfo, principal.AccountID, "", "", "wake_ok")
	resp := gen.WakeComputer200JSONResponse{
		Body: toGenComputer(existing),
		Headers: gen.WakeComputer200ResponseHeaders{
			XHugoVersion: strPtr(buildinfo.FullVersion()),
			XHugoCommit:  strPtr(buildinfo.ShortHash()),
		},
	}
	_ = resp.VisitWakeComputerResponse(w)
}

// -----------------------------------------------------------------------------
// Operation 7: POST /api/v1/computers/{computerId}/sleep (sleepComputer)
// -----------------------------------------------------------------------------

// SleepComputer serves POST /api/v1/computers/{computerId}/sleep.
func (h *Handler) SleepComputer(w http.ResponseWriter, r *http.Request, computerId string, params gen.SleepComputerParams) {
	ctx, span := h.tracer.Start(r.Context(), "api.computers.sleep")
	defer span.End()

	principal, acctCtx, ok := h.authorizeForResource(w, r.WithContext(ctx), computerId, authzActWrite, "sleepComputer")
	if !ok {
		return
	}
	span.SetAttributes(attribute.String("account_id", principal.AccountID))

	h.withIdempotency(w, r.WithContext(acctCtx), func(rw http.ResponseWriter, req *http.Request) {
		h.sleepComputer(rw, req, principal, computerId, params)
	})
}

func (h *Handler) sleepComputer(
	w http.ResponseWriter,
	r *http.Request,
	principal authzenforcer.Principal,
	computerId string,
	params gen.SleepComputerParams,
) {
	ctx := r.Context()

	// Lookup tenant-owned computer FIRST (cross-tenant 404 before 422).
	id := strings.TrimSpace(computerId)
	if id == "" || len(id) > 26 || strings.ContainsAny(id, " \t\r\n") {
		h.log(ctx, slog.LevelInfo, principal.AccountID, "", "", "sleep_not_found")
		httpx.ErrorContext(w, ctx, http.StatusNotFound, httpx.CodeNotFound, ports.ErrNotFound)
		return
	}
	existing, err := h.computers.Get(ctx, id)
	if err != nil {
		if errors.Is(err, ports.ErrNotFound) {
			h.log(ctx, slog.LevelInfo, principal.AccountID, "", "", "sleep_not_found")
			httpx.ErrorContext(w, ctx, http.StatusNotFound, httpx.CodeNotFound, ports.ErrNotFound)
			return
		}
		h.log(ctx, slog.LevelError, principal.AccountID, "", "", "sleep_lookup_error")
		httpx.ErrorContext(w, ctx, http.StatusInternalServerError, httpx.CodeInternal, errors.New("failed to load computer"))
		return
	}

	rawBody, bodyMap, ok := readJSONObjectBody(w, r, true)
	if !ok {
		h.log(ctx, slog.LevelInfo, principal.AccountID, "", "", "sleep_validation_failed")
		return
	}
	ctrl, fieldErr := parsePowerInput(bodyMap)
	if fieldErr != nil {
		h.log(ctx, slog.LevelInfo, principal.AccountID, "", "", "sleep_validation_failed")
		writeValidationError(w, ctx, fieldErr.Field, fieldErr.Message)
		return
	}

	if existing.State == string(ports.StateGone) {
		h.log(ctx, slog.LevelInfo, principal.AccountID, "", "", "sleep_conflict")
		httpx.ErrorContext(w, ctx, http.StatusConflict, httpx.CodeConflict, errors.New("computer has been destroyed"))
		return
	}

	// Idempotent fast path when already stopped or paused.
	if (existing.State == string(ports.StateStopped) || existing.State == string(ports.StatePaused)) && !ctrl.Forward {
		h.log(ctx, slog.LevelInfo, principal.AccountID, "", "", "sleep_already_stopped")
		resp := gen.SleepComputer200JSONResponse{
			Body: toGenComputer(existing),
			Headers: gen.SleepComputer200ResponseHeaders{
				XHugoVersion: strPtr(buildinfo.FullVersion()),
				XHugoCommit:  strPtr(buildinfo.ShortHash()),
			},
		}
		_ = resp.VisitSleepComputerResponse(w)
		return
	}

	idemKey := extractIdempotencyKey(params.IdempotencyKey, r)

	// Device-managed path (tunnel forward or offline queue / fail-closed 503 bot_offline).
	deviceID := strings.TrimSpace(derefString(existing.DeviceID))
	prov := h.providerFor(existing.Provider)
	if !h.deviceLocal && deviceID != "" && (ctrl.Forward || (h.lifecycle == nil && prov == nil)) {
		if h.forwarder != nil {
			updatedRec, handled, fwdErr := h.forwardPower(ctx, w, r, principal, existing, deviceID, "sleep", rawBody, idemKey, ctrl.Reason, map[string]any{
				"reason":  ctrl.Reason,
				"force":   ctrl.Force,
				"forward": true,
			})
			if handled {
				return
			}
			if fwdErr == nil {
				h.log(ctx, slog.LevelInfo, principal.AccountID, "", "", "sleep_forwarded")
				resp := gen.SleepComputer200JSONResponse{
					Body: toGenComputer(updatedRec),
					Headers: gen.SleepComputer200ResponseHeaders{
						XHugoVersion: strPtr(buildinfo.FullVersion()),
						XHugoCommit:  strPtr(buildinfo.ShortHash()),
					},
				}
				_ = resp.VisitSleepComputerResponse(w)
				return
			}
			// fwdErr is ports.ErrBotOffline — fall through to queue unless ctrl.Forward.
		}
		if ctrl.Forward {
			h.log(ctx, slog.LevelInfo, principal.AccountID, "", "", "sleep_bot_offline")
			httpx.ErrorContext(w, ctx, http.StatusServiceUnavailable, httpx.CodeBotOffline, ports.ErrBotOffline)
			return
		}
		if h.commands != nil {
			payload, err := marshalCommandPayload(ComputerCommandPayload{
				ComputerID:     existing.ID,
				Reason:         ctrl.Reason,
				Force:          ctrl.Force,
				IdempotencyKey: idemKey,
				Actor:          forwardActor(principal),
			})
			if err != nil {
				h.log(ctx, slog.LevelError, principal.AccountID, "", "", "sleep_marshal_error")
				httpx.ErrorContext(w, ctx, http.StatusInternalServerError, httpx.CodeInternal, errors.New("failed to enqueue sleep command"))
				return
			}
			cmd, err := h.commands.Enqueue(ctx, deviceID, CommandTypeComputerSleep, payload)
			if err != nil {
				h.log(ctx, slog.LevelError, principal.AccountID, "", "", "sleep_enqueue_error")
				httpx.ErrorContext(w, ctx, http.StatusServiceUnavailable, httpx.CodeUnavailable, errors.New("failed to enqueue sleep command"))
				return
			}
			cmdID := commandIDOf(cmd)
			h.recordAudit(ctx, principal, "computer.sleep", existing.ID, "allow", map[string]any{
				"reason": ctrl.Reason,
				"force":  ctrl.Force,
				"queued": true,
			}, map[string]any{
				"computer_id": existing.ID,
				"state":       existing.State,
				"queued":      true,
				"command_id":  cmdID,
			})
			h.log(ctx, slog.LevelInfo, principal.AccountID, "", "", "sleep_queued")
			resp := gen.SleepComputer202JSONResponse{
				Body: toGenComputer(existing),
				Headers: gen.SleepComputer202ResponseHeaders{
					XHugoVersion:   strPtr(buildinfo.FullVersion()),
					XHugoCommit:    strPtr(buildinfo.ShortHash()),
					XHugoQueued:    strPtr("true"),
					XHugoCommandId: strPtr(cmdID),
				},
			}
			_ = resp.VisitSleepComputerResponse(w)
			return
		}
		// Fail closed: never fall through to local/provider sleep when device-bound
		// has neither an active tunnel nor a durable command queue.
		h.log(ctx, slog.LevelInfo, principal.AccountID, "", "", "sleep_bot_offline")
		httpx.ErrorContext(w, ctx, http.StatusServiceUnavailable, httpx.CodeBotOffline, ports.ErrBotOffline)
		return
	}

	// Cloud/local lifecycle or direct provider sleep path.
	reason := nonEmpty(ctrl.Reason, "user_requested")
	if h.lifecycle != nil {
		newState, err := h.lifecycle.StopNow(ctx, existing.ID, reason)
		if err != nil {
			h.writeProviderError(w, r, principal.AccountID, "sleep_lifecycle_error", err)
			return
		}
		if refreshed, err := h.computers.Get(ctx, existing.ID); err == nil {
			existing = refreshed
		} else {
			existing.State = string(newState)
		}
	} else {
		targetState := ports.StateStopped
		if prov != nil {
			if prov.Describe().Capabilities.Pause {
				targetState = ports.StatePaused
			}
			if existing.ProviderRef != nil && strings.TrimSpace(*existing.ProviderRef) != "" {
				ref := ports.Ref{
					Provider:    existing.Provider,
					ProviderRef: strings.TrimSpace(*existing.ProviderRef),
					Region:      derefString(existing.Region),
				}
				if err := prov.Stop(ctx, ref); err != nil {
					h.writeProviderError(w, r, principal.AccountID, "sleep_provider_error", err)
					return
				}
			}
		}
		existing.State = string(targetState)
		if err := h.inComputersTx(ctx, func(txCtx context.Context) error {
			return updateComputerState(txCtx, h.computers, existing)
		}); err != nil {
			h.log(ctx, slog.LevelError, principal.AccountID, "", "", "sleep_store_error")
			httpx.ErrorContext(w, ctx, http.StatusInternalServerError, httpx.CodeInternal, errors.New("failed to persist computer sleep state"))
			return
		}
		h.publishComputerState(ctx, principal.AccountID, existing, reason)
	}

	h.recordAudit(ctx, principal, "computer.sleep", existing.ID, "allow", map[string]any{
		"reason": reason,
		"force":  ctrl.Force,
	}, map[string]any{
		"computer_id": existing.ID,
		"state":       existing.State,
	})

	h.log(ctx, slog.LevelInfo, principal.AccountID, "", "", "sleep_ok")
	resp := gen.SleepComputer200JSONResponse{
		Body: toGenComputer(existing),
		Headers: gen.SleepComputer200ResponseHeaders{
			XHugoVersion: strPtr(buildinfo.FullVersion()),
			XHugoCommit:  strPtr(buildinfo.ShortHash()),
		},
	}
	_ = resp.VisitSleepComputerResponse(w)
}

func (h *Handler) forwardPower(
	ctx context.Context,
	w http.ResponseWriter,
	r *http.Request,
	p authzenforcer.Principal,
	rec compstore.Computer,
	deviceID, op string,
	body []byte,
	idemKey, reason string,
	auditParams map[string]any,
) (compstore.Computer, bool, error) {
	fwdURL := "/api/v1/computers/" + url.PathEscape(rec.ID) + "/" + op
	fwdReq, err := http.NewRequestWithContext(ctx, http.MethodPost, fwdURL, bytes.NewReader(body))
	if err != nil {
		h.log(ctx, slog.LevelError, p.AccountID, "", "", op+"_forward_build_error")
		httpx.ErrorContext(w, ctx, http.StatusInternalServerError, httpx.CodeInternal, errors.New("failed to build forwarded request"))
		return rec, true, nil
	}
	fwdReq.Header.Set("Content-Type", "application/json")
	fwdReq.Header.Set(headerActor, forwardActor(p))
	fwdReq.Header.Set(authzenforcer.HeaderTargetAccount, p.AccountID)
	fwdReq.Header.Set(headerScopes, "computer:write")
	if idemKey != "" {
		fwdReq.Header.Set(httpx.HeaderIdempotencyKey, idemKey)
	}

	recW := httptest.NewRecorder()
	if fwdErr := h.forwarder.Forward(recW, fwdReq, deviceID); fwdErr != nil {
		if errors.Is(fwdErr, ports.ErrBotOffline) {
			return rec, false, ports.ErrBotOffline
		}
		h.log(ctx, slog.LevelError, p.AccountID, "", "", op+"_forward_error")
		httpx.FromError(w, r, fwdErr)
		return rec, true, nil
	}

	respStatus := recW.Code
	if respStatus == 0 {
		respStatus = http.StatusOK
	}
	rawResp := recW.Body.Bytes()
	if respStatus < 200 || respStatus >= 300 {
		if len(rawResp) > maxForwardBody {
			rawResp = rawResp[:maxForwardBody]
		}
		if ct := strings.TrimSpace(recW.Header().Get("Content-Type")); ct != "" {
			w.Header().Set("Content-Type", ct)
		} else {
			w.Header().Set("Content-Type", "application/json")
		}
		w.WriteHeader(respStatus)
		_, _ = w.Write(rawResp)
		return rec, true, nil
	}

	if len(rawResp) > maxForwardBody {
		h.log(ctx, slog.LevelError, p.AccountID, "", "", op+"_forward_invalid_response")
		httpx.ErrorContext(w, ctx, http.StatusInternalServerError, httpx.CodeInternal, errors.New("invalid forwarded response"))
		return rec, true, nil
	}

	var remote gen.Computer
	if err := json.Unmarshal(rawResp, &remote); err != nil || remote.State == nil {
		h.log(ctx, slog.LevelError, p.AccountID, "", "", op+"_forward_invalid_response")
		httpx.ErrorContext(w, ctx, http.StatusInternalServerError, httpx.CodeInternal, errors.New("invalid forwarded response"))
		return rec, true, nil
	}
	state := strings.ToLower(strings.TrimSpace(*remote.State))
	switch state {
	case string(ports.StateRunning), string(ports.StateStopped), string(ports.StatePaused), string(ports.StateCreating):
	default:
		h.log(ctx, slog.LevelError, p.AccountID, "", "", op+"_forward_invalid_response")
		httpx.ErrorContext(w, ctx, http.StatusInternalServerError, httpx.CodeInternal, errors.New("invalid forwarded response"))
		return rec, true, nil
	}

	prevState := rec.State
	rec.State = state
	if op == "wake" {
		now := h.clock.Now().UTC()
		rec.LastActiveAt = &now
	}
	if err := h.inComputersTx(ctx, func(txCtx context.Context) error {
		return updateComputerState(txCtx, h.computers, rec)
	}); err != nil {
		h.log(ctx, slog.LevelError, p.AccountID, "", "", op+"_forward_store_error")
		httpx.ErrorContext(w, ctx, http.StatusInternalServerError, httpx.CodeInternal, errors.New("failed to persist forwarded computer state"))
		return rec, true, nil
	}

	publishComputerStateEvent(ctx, h.bus, h.clock, p.AccountID, rec, prevState, nonEmpty(reason, op))
	h.recordAudit(ctx, p, "computer."+op, rec.ID, "allow", auditParams, map[string]any{
		"computer_id": rec.ID,
		"state":       rec.State,
		"forwarded":   true,
	})
	return rec, false, nil
}

func (h *Handler) verifyDevice(ctx context.Context, accountID, deviceID string) *httpx.FieldError {
	if h.devices == nil {
		return &httpx.FieldError{Field: "/device_id", Message: "device_id cannot be verified"}
	}
	ids, err := h.devices.ListDeviceIDs(ctx, accountID)
	if err != nil || !slices.Contains(ids, deviceID) {
		return &httpx.FieldError{Field: "/device_id", Message: "device_id is not an active paired device of this account"}
	}
	return nil
}

func sameTenant(p authzenforcer.Principal, raw string) bool {
	t := strings.TrimSpace(raw)
	if t == "" {
		return true
	}
	t = strings.TrimSpace(strings.TrimPrefix(t, authzenforcer.AccountDomainPrefix))
	return (p.AccountID != "" && strings.EqualFold(t, p.AccountID)) ||
		(p.AccountSlug != "" && strings.EqualFold(t, p.AccountSlug))
}

func commandIDOf(c ports.Command) string {
	return fmt.Sprintf("%s:%d", c.DeviceID, c.CSeq)
}

func forwardActor(p authzenforcer.Principal) string {
	if uid := strings.TrimSpace(p.UserID); compstore.IsValidULID(uid) {
		return "user:" + uid
	}
	if sub := strings.TrimSpace(p.Subject); sub != "" && !strings.Contains(sub, "@") {
		return sub
	}
	if uid := strings.TrimSpace(p.UserID); uid != "" && !strings.Contains(uid, "@") {
		return "user:" + uid
	}
	if strings.Contains(p.Subject, "@") || strings.Contains(p.UserID, "@") {
		return "user:redacted"
	}
	return "unknown"
}

func validateRoleProvider(provider, role string) *httpx.FieldError {
	p := strings.ToLower(strings.TrimSpace(provider))
	r := strings.ToLower(strings.TrimSpace(role))
	if r == "host" && p != "host" {
		return &httpx.FieldError{
			Field:   "/role",
			Message: "role host is only valid with provider host",
		}
	}
	if p == "host" && r != "host" {
		return &httpx.FieldError{
			Field:   "/role",
			Message: "provider host requires role host",
		}
	}
	return nil
}

// -----------------------------------------------------------------------------
// Authorization, Idempotency & Validation Helpers
// -----------------------------------------------------------------------------

func (h *Handler) checkTargetAccount(
	w http.ResponseWriter,
	r *http.Request,
	principal authzenforcer.Principal,
	act, op string,
) bool {
	ctx := r.Context()
	targetAcct, hasTarget := explicitTargetAccount(r)
	if !hasTarget || sameTenant(principal, targetAcct) {
		return true
	}
	platformAllowed := false
	if h.enforcer != nil {
		var err error
		platformAllowed, err = h.enforcer.Enforce(ctx, principal.Subject, authzenforcer.PlatformDomain, authzObjComputer, act)
		if err != nil {
			h.log(ctx, slog.LevelError, principal.AccountID, "", "", op+"_authz_error")
			httpx.ErrorContext(w, ctx, http.StatusInternalServerError, httpx.CodeInternal, errors.New("authorization error"))
			return false
		}
	}
	if !platformAllowed {
		h.rejectCrossTenant(w, r, principal, act)
		return false
	}
	return true
}

func (h *Handler) authorize(
	w http.ResponseWriter,
	r *http.Request,
	act string,
	op string,
) (authzenforcer.Principal, context.Context, bool) {
	ctx := r.Context()
	principal, ok := authzenforcer.PrincipalFromContext(ctx)
	if !ok {
		h.log(ctx, slog.LevelInfo, "", "", "", op+"_unauthenticated")
		httpx.ErrorContext(w, ctx, http.StatusUnauthorized, httpx.CodeInvalidCredentials, authzenforcer.ErrUnauthenticated)
		return authzenforcer.Principal{}, nil, false
	}

	if h.enforcer == nil && h.requireEnforcer {
		h.log(ctx, slog.LevelError, principal.AccountID, "", "", op+"_enforcer_unavailable")
		httpx.ErrorContext(w, ctx, http.StatusServiceUnavailable, httpx.CodeUnavailable, errors.New("authorization service unavailable"))
		return authzenforcer.Principal{}, nil, false
	}

	// Cross-tenant refusal BEFORE Casbin 403 / validation 422.
	if !h.checkTargetAccount(w, r, principal, act, op) {
		return authzenforcer.Principal{}, nil, false
	}

	if h.enforcer != nil {
		allowed, err := h.enforcer.Enforce(ctx, principal.Subject, principal.Domain(), authzObjComputer, act)
		if err != nil {
			h.log(ctx, slog.LevelError, principal.AccountID, "", "", op+"_authz_error")
			httpx.ErrorContext(w, ctx, http.StatusInternalServerError, httpx.CodeInternal, errors.New("authorization error"))
			return authzenforcer.Principal{}, nil, false
		}
		if !allowed {
			h.log(ctx, slog.LevelInfo, principal.AccountID, "", "", op+"_forbidden")
			httpx.ErrorContext(w, ctx, http.StatusForbidden, httpx.CodeForbidden, errors.New("forbidden"))
			return authzenforcer.Principal{}, nil, false
		}
	}

	return principal, ports.WithAccount(ctx, principal.AccountID), true
}

// authorizeForResource enforces authentication and cross-tenant 404 before Casbin
// 403 on resource-addressed operations, ensuring a caller from another tenant
// receives 404 without leaking resource existence or role.
func (h *Handler) authorizeForResource(
	w http.ResponseWriter,
	r *http.Request,
	computerID string,
	act string,
	op string,
) (authzenforcer.Principal, context.Context, bool) {
	ctx := r.Context()
	principal, ok := authzenforcer.PrincipalFromContext(ctx)
	if !ok {
		h.log(ctx, slog.LevelInfo, "", "", "", op+"_unauthenticated")
		httpx.ErrorContext(w, ctx, http.StatusUnauthorized, httpx.CodeInvalidCredentials, authzenforcer.ErrUnauthenticated)
		return authzenforcer.Principal{}, nil, false
	}
	if h.enforcer == nil && h.requireEnforcer {
		h.log(ctx, slog.LevelError, principal.AccountID, "", "", op+"_enforcer_unavailable")
		httpx.ErrorContext(w, ctx, http.StatusServiceUnavailable, httpx.CodeUnavailable, errors.New("authorization service unavailable"))
		return authzenforcer.Principal{}, nil, false
	}

	if !h.checkTargetAccount(w, r, principal, act, op) {
		return authzenforcer.Principal{}, nil, false
	}

	acctCtx := ports.WithAccount(ctx, principal.AccountID)

	if h.enforcer != nil {
		allowed, err := h.enforcer.Enforce(ctx, principal.Subject, principal.Domain(), authzObjComputer, act)
		if err != nil {
			h.log(ctx, slog.LevelError, principal.AccountID, "", "", op+"_authz_error")
			httpx.ErrorContext(w, ctx, http.StatusInternalServerError, httpx.CodeInternal, errors.New("authorization error"))
			return authzenforcer.Principal{}, nil, false
		}
		if !allowed {
			// If the resource does not belong to the caller's tenant, return 404
			// rather than 403 so cross-tenant or unknown resource IDs never leak existence.
			id := strings.TrimSpace(computerID)
			if id == "" || len(id) > 26 || strings.ContainsAny(id, " \t\r\n") {
				h.log(ctx, slog.LevelInfo, principal.AccountID, "", "", op+"_not_found")
				httpx.ErrorContext(w, ctx, http.StatusNotFound, httpx.CodeNotFound, ports.ErrNotFound)
				return authzenforcer.Principal{}, nil, false
			}
			if _, getErr := h.computers.Get(acctCtx, id); errors.Is(getErr, ports.ErrNotFound) {
				h.log(ctx, slog.LevelInfo, principal.AccountID, "", "", op+"_not_found")
				httpx.ErrorContext(w, ctx, http.StatusNotFound, httpx.CodeNotFound, ports.ErrNotFound)
				return authzenforcer.Principal{}, nil, false
			}
			h.log(ctx, slog.LevelInfo, principal.AccountID, "", "", op+"_forbidden")
			httpx.ErrorContext(w, ctx, http.StatusForbidden, httpx.CodeForbidden, errors.New("forbidden"))
			return authzenforcer.Principal{}, nil, false
		}
	}

	return principal, acctCtx, true
}

func (h *Handler) rejectCrossTenant(w http.ResponseWriter, r *http.Request, principal authzenforcer.Principal, act string) {
	h.log(r.Context(), slog.LevelInfo, principal.AccountID, "", "", "cross_tenant_refused")
	if enf, ok := h.enforcer.(*authzenforcer.Enforcer); ok && enf != nil {
		authzenforcer.RejectCrossTenant(w, r, principal, authzObjComputer, act, h.authzAuditor, enf, h.logger)
		return
	}
	httpx.ErrorContext(w, r.Context(), http.StatusNotFound, httpx.CodeNotFound, ports.ErrNotFound)
}

func explicitTargetAccount(r *http.Request) (string, bool) {
	if r == nil {
		return "", false
	}
	for _, hdr := range []string{"X-Hugo-Account-ID", "X-Hugo-Account"} {
		if v := strings.TrimSpace(r.Header.Get(hdr)); v != "" {
			return v, true
		}
	}
	if r.URL != nil {
		if v := strings.TrimSpace(r.URL.Query().Get("account_id")); v != "" {
			return v, true
		}
	}
	return "", false
}

func (h *Handler) withIdempotency(w http.ResponseWriter, r *http.Request, fn http.HandlerFunc) {
	if h.idempotencyMW != nil {
		h.idempotencyMW.Middleware(fn).ServeHTTP(w, r)
		return
	}
	fn(w, r)
}

type createInput struct {
	Name        string
	Provider    string
	Size        string
	Region      string
	Role        string
	AlwaysOn    bool
	DeviceID    string
	ProviderRef string
	OwnProvider bool
	Image       string
}

func parseCreateInput(m map[string]any) (createInput, *httpx.FieldError) {
	var out createInput

	name, ok, fErr := extractStringField(m, "name", "/name", true, maxNameRunes)
	if fErr != nil {
		return out, fErr
	}
	if !ok || name == "" {
		return out, &httpx.FieldError{Field: "/name", Message: "name is required"}
	}
	if hasControlChars(name) {
		return out, &httpx.FieldError{Field: "/name", Message: "name must not contain control characters"}
	}
	out.Name = name

	provider, ok, fErr := extractStringField(m, "provider", "/provider", true, 32)
	if fErr != nil {
		return out, fErr
	}
	provider = strings.ToLower(provider)
	if !ok || !slices.Contains(validProviders, provider) {
		return out, &httpx.FieldError{Field: "/provider", Message: "provider must be one of docker, e2b, fly, host"}
	}
	out.Provider = provider

	size, hasSize, fErr := extractStringField(m, "size", "/size", false, 32)
	if fErr != nil {
		return out, fErr
	}
	if !hasSize || size == "" {
		out.Size = string(ports.ComputerSizeStandard)
	} else {
		size = strings.ToLower(size)
		if !slices.Contains(validSizes, size) {
			return out, &httpx.FieldError{Field: "/size", Message: "size must be one of small, standard, large"}
		}
		out.Size = size
	}

	ownProv, _, fErr := extractBoolField(m, "own_provider", "/own_provider")
	if fErr != nil {
		return out, fErr
	}

	role, hasRole, fErr := extractStringField(m, "role", "/role", false, 32)
	if fErr != nil {
		return out, fErr
	}
	if !hasRole || role == "" {
		if ownProv {
			if out.Provider == "host" {
				return out, &httpx.FieldError{Field: "/own_provider", Message: "own_provider requires role own_provider or byok_companion"}
			}
			out.Role = "own_provider"
		} else if out.Provider == "host" {
			out.Role = "host"
		} else {
			out.Role = "primary"
		}
	} else {
		role = strings.ToLower(role)
		if !slices.Contains(validRoles, role) {
			return out, &httpx.FieldError{Field: "/role", Message: "role must be one of primary, additional, host, own_provider, byok_companion"}
		}
		out.Role = role
	}

	if roleErr := validateRoleProvider(out.Provider, out.Role); roleErr != nil {
		return out, roleErr
	}

	if ownProv {
		if out.Provider == "host" || (out.Role != "own_provider" && out.Role != "byok_companion") {
			return out, &httpx.FieldError{Field: "/own_provider", Message: "own_provider requires role own_provider or byok_companion"}
		}
		out.OwnProvider = true
	} else if out.Role == "own_provider" || out.Role == "byok_companion" {
		out.OwnProvider = true
	}

	region, _, fErr := extractStringField(m, "region", "/region", false, maxRegionRunes)
	if fErr != nil {
		return out, fErr
	}
	if hasControlChars(region) {
		return out, &httpx.FieldError{Field: "/region", Message: "region must not contain control characters"}
	}
	out.Region = region

	devID, hasDev, fErr := extractStringField(m, "device_id", "/device_id", false, 26)
	if fErr != nil {
		return out, fErr
	}
	if hasDev && devID != "" {
		if !compstore.IsValidULID(devID) {
			return out, &httpx.FieldError{Field: "/device_id", Message: "device_id must be a valid 26-character ULID"}
		}
		out.DeviceID = devID
	}

	provRef, _, fErr := extractStringField(m, "provider_ref", "/provider_ref", false, maxProviderRefRunes)
	if fErr != nil {
		return out, fErr
	}
	if hasControlChars(provRef) {
		return out, &httpx.FieldError{Field: "/provider_ref", Message: "provider_ref must not contain control characters"}
	}
	out.ProviderRef = provRef

	img, _, fErr := extractStringField(m, "image", "/image", false, maxImageRunes)
	if fErr != nil {
		return out, fErr
	}
	if hasControlChars(img) {
		return out, &httpx.FieldError{Field: "/image", Message: "image must not contain control characters"}
	}
	out.Image = img

	alwaysOn, _, fErr := extractBoolField(m, "always_on", "/always_on")
	if fErr != nil {
		return out, fErr
	}
	out.AlwaysOn = alwaysOn

	return out, nil
}

type updateInput struct {
	Name        *string
	Size        *string
	RegionSet   bool
	Region      *string
	Role        *string
	AlwaysOn    *bool
	DeviceIDSet bool
	DeviceID    *string
}

func parseUpdateInput(m map[string]any) (updateInput, *httpx.FieldError) {
	var out updateInput
	if len(m) == 0 {
		return out, &httpx.FieldError{Field: "/", Message: "at least one mutable field (name, size, region, role, always_on, device_id) is required"}
	}

	// Reject immutable fields explicitly with clear pointers.
	for _, immutable := range []string{"id", "account_id", "provider", "provider_ref", "state", "created_at"} {
		if _, exists := m[immutable]; exists {
			return out, &httpx.FieldError{
				Field:   "/" + immutable,
				Message: fmt.Sprintf("%s is immutable and cannot be modified via PATCH", immutable),
			}
		}
	}

	anyField := false

	if _, exists := m["name"]; exists {
		name, _, fErr := extractStringField(m, "name", "/name", true, maxNameRunes)
		if fErr != nil {
			return out, fErr
		}
		if name == "" {
			return out, &httpx.FieldError{Field: "/name", Message: "name must not be empty"}
		}
		if hasControlChars(name) {
			return out, &httpx.FieldError{Field: "/name", Message: "name must not contain control characters"}
		}
		out.Name = &name
		anyField = true
	}

	if _, exists := m["size"]; exists {
		size, _, fErr := extractStringField(m, "size", "/size", true, 32)
		if fErr != nil {
			return out, fErr
		}
		size = strings.ToLower(size)
		if !slices.Contains(validSizes, size) {
			return out, &httpx.FieldError{Field: "/size", Message: "size must be one of small, standard, large"}
		}
		out.Size = &size
		anyField = true
	}

	if raw, exists := m["region"]; exists {
		out.RegionSet = true
		if raw == nil {
			out.Region = nil
		} else {
			reg, _, fErr := extractStringField(m, "region", "/region", false, maxRegionRunes)
			if fErr != nil {
				return out, fErr
			}
			if hasControlChars(reg) {
				return out, &httpx.FieldError{Field: "/region", Message: "region must not contain control characters"}
			}
			if reg == "" {
				out.Region = nil
			} else {
				out.Region = &reg
			}
		}
		anyField = true
	}

	if _, exists := m["role"]; exists {
		role, _, fErr := extractStringField(m, "role", "/role", true, 32)
		if fErr != nil {
			return out, fErr
		}
		role = strings.ToLower(role)
		if !slices.Contains(validRoles, role) {
			return out, &httpx.FieldError{Field: "/role", Message: "role must be one of primary, additional, host, own_provider, byok_companion"}
		}
		out.Role = &role
		anyField = true
	}

	if _, exists := m["always_on"]; exists {
		v, _, fErr := extractBoolField(m, "always_on", "/always_on")
		if fErr != nil {
			return out, fErr
		}
		out.AlwaysOn = &v
		anyField = true
	}

	if raw, exists := m["device_id"]; exists {
		out.DeviceIDSet = true
		if raw == nil {
			out.DeviceID = nil
		} else {
			devID, _, fErr := extractStringField(m, "device_id", "/device_id", false, 26)
			if fErr != nil {
				return out, fErr
			}
			if devID == "" {
				out.DeviceID = nil
			} else {
				if !compstore.IsValidULID(devID) {
					return out, &httpx.FieldError{Field: "/device_id", Message: "device_id must be a valid 26-character ULID"}
				}
				out.DeviceID = &devID
			}
		}
		anyField = true
	}

	if !anyField {
		return out, &httpx.FieldError{Field: "/", Message: "at least one mutable field (name, size, region, role, always_on, device_id) is required"}
	}
	return out, nil
}

type powerInput struct {
	Reason         string
	Force          bool
	Forward        bool
	EstimatedHours float64
}

func parsePowerInput(m map[string]any) (powerInput, *httpx.FieldError) {
	var out powerInput
	if len(m) == 0 {
		return out, nil
	}

	reason, _, fErr := extractStringField(m, "reason", "/reason", false, maxReasonRunes)
	if fErr != nil {
		return out, fErr
	}
	if hasControlChars(reason) {
		return out, &httpx.FieldError{Field: "/reason", Message: "reason must not contain control characters"}
	}
	out.Reason = reason

	force, _, fErr := extractBoolField(m, "force", "/force")
	if fErr != nil {
		return out, fErr
	}
	out.Force = force

	forward, _, fErr := extractBoolField(m, "forward", "/forward")
	if fErr != nil {
		return out, fErr
	}
	out.Forward = forward

	if raw, exists := m["estimated_hours"]; exists && raw != nil {
		var hrs float64
		switch v := raw.(type) {
		case json.Number:
			n, err := v.Float64()
			if err != nil {
				return out, &httpx.FieldError{Field: "/estimated_hours", Message: "estimated_hours must be a non-negative finite number"}
			}
			hrs = n
		case float64:
			hrs = v
		default:
			return out, &httpx.FieldError{Field: "/estimated_hours", Message: "estimated_hours must be a number"}
		}
		if math.IsNaN(hrs) || math.IsInf(hrs, 0) || hrs < 0 {
			return out, &httpx.FieldError{Field: "/estimated_hours", Message: "estimated_hours must be a non-negative finite number"}
		}
		out.EstimatedHours = hrs
	}

	return out, nil
}

func readJSONObjectBody(w http.ResponseWriter, r *http.Request, allowEmpty bool) ([]byte, map[string]any, bool) {
	ctx := r.Context()
	if r.Body == nil {
		if allowEmpty {
			return []byte("{}"), map[string]any{}, true
		}
		writeValidationError(w, ctx, "/", "request body must be a JSON object")
		return nil, nil, false
	}

	limited := http.MaxBytesReader(w, r.Body, maxBodyBytes)
	raw, err := io.ReadAll(limited)
	if err != nil {
		var maxErr *http.MaxBytesError
		if errors.As(err, &maxErr) {
			httpx.ErrorContext(w, ctx, http.StatusRequestEntityTooLarge, httpx.CodePayloadTooLarge, err)
			return nil, nil, false
		}
		writeValidationError(w, ctx, "/", "failed to read request body")
		return nil, nil, false
	}

	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 {
		if allowEmpty {
			return []byte("{}"), map[string]any{}, true
		}
		writeValidationError(w, ctx, "/", "request body must be a non-empty JSON object")
		return nil, nil, false
	}

	dec := json.NewDecoder(bytes.NewReader(trimmed))
	dec.UseNumber()
	var parsed any
	if err := dec.Decode(&parsed); err != nil {
		writeValidationError(w, ctx, "/", "request body must be valid JSON")
		return nil, nil, false
	}
	var extra any
	if err := dec.Decode(&extra); !errors.Is(err, io.EOF) {
		writeValidationError(w, ctx, "/", "request body must contain a single JSON object")
		return nil, nil, false
	}
	obj, ok := parsed.(map[string]any)
	if !ok || obj == nil {
		writeValidationError(w, ctx, "/", "request body must be a JSON object")
		return nil, nil, false
	}
	return trimmed, obj, true
}

func extractStringField(m map[string]any, key, pointer string, required bool, maxRunes int) (string, bool, *httpx.FieldError) {
	raw, exists := m[key]
	if !exists || raw == nil {
		if required {
			return "", false, &httpx.FieldError{Field: pointer, Message: fmt.Sprintf("%s is required", key)}
		}
		return "", false, nil
	}
	s, ok := raw.(string)
	if !ok {
		return "", false, &httpx.FieldError{Field: pointer, Message: fmt.Sprintf("%s must be a string", key)}
	}
	s = strings.TrimSpace(s)
	if required && s == "" {
		return "", false, &httpx.FieldError{Field: pointer, Message: fmt.Sprintf("%s must not be empty", key)}
	}
	if maxRunes > 0 && utf8.RuneCountInString(s) > maxRunes {
		return "", false, &httpx.FieldError{Field: pointer, Message: fmt.Sprintf("%s must be at most %d characters", key, maxRunes)}
	}
	return s, true, nil
}

func extractBoolField(m map[string]any, key, pointer string) (bool, bool, *httpx.FieldError) {
	raw, exists := m[key]
	if !exists || raw == nil {
		return false, false, nil
	}
	b, ok := raw.(bool)
	if !ok {
		return false, false, &httpx.FieldError{Field: pointer, Message: fmt.Sprintf("%s must be a boolean", key)}
	}
	return b, true, nil
}

func hasControlChars(s string) bool {
	for _, r := range s {
		if unicode.IsControl(r) {
			return true
		}
	}
	return false
}

func writeValidationError(w http.ResponseWriter, ctx context.Context, pointer, message string) {
	httpx.ErrorContext(w, ctx, http.StatusUnprocessableEntity, httpx.CodeValidationFailed, httpx.Problem{
		Status:  http.StatusUnprocessableEntity,
		Code:    httpx.CodeValidationFailed,
		Detail:  message,
		Pointer: pointer,
	})
}

func (h *Handler) checkSizeAllowed(ctx context.Context, accountID string, comp compstore.Computer) error {
	// If the entitlements checker exposes ResolveDetailed (as *entitlements.Service does),
	// verify allowed_sizes directly without failing when MaxCompanions is already at capacity.
	type detailedResolver interface {
		ResolveDetailed(ctx context.Context, accountID string) (entitlements.ResolvedEntitlements, error)
	}
	if dr, ok := h.entitlements.(detailedResolver); ok {
		resolved, err := dr.ResolveDetailed(ctx, accountID)
		if err != nil {
			return err
		}
		if !slices.Contains(resolved.Effective.AllowedSizes, comp.Size) {
			return &entitlements.LimitError{
				Code:   entitlements.CodeSizeNotAllowed,
				Scope:  entitlements.ScopeAccount,
				Detail: fmt.Sprintf("size %q is not allowed on plan %q", comp.Size, resolved.PlanID),
			}
		}
		return nil
	}
	return nil
}

func (h *Handler) writeEntitlementError(w http.ResponseWriter, r *http.Request, accountID, outcome string, err error) {
	ctx := r.Context()
	var limitErr *entitlements.LimitError
	if errors.As(err, &limitErr) {
		h.log(ctx, slog.LevelInfo, accountID, "", "", outcome)
		prob := limitErr.ToProblem()
		httpx.ErrorContext(w, ctx, limitErr.HTTPStatus(), limitErr.Code, prob)
		return
	}
	h.log(ctx, slog.LevelError, accountID, "", "", outcome+"_error")
	httpx.ErrorContext(w, ctx, http.StatusInternalServerError, httpx.CodeInternal, errors.New("entitlements check failed"))
}

func (h *Handler) writeProviderError(w http.ResponseWriter, r *http.Request, accountID, outcome string, err error) {
	ctx := r.Context()
	switch {
	case errors.Is(err, context.DeadlineExceeded):
		h.log(ctx, slog.LevelWarn, accountID, "", "", outcome+"_timeout")
		httpx.ErrorContext(w, ctx, http.StatusRequestTimeout, "request_timeout", errors.New("computer provider request timed out"))
	case errors.Is(err, ports.ErrProviderRateLimited):
		h.log(ctx, slog.LevelWarn, accountID, "", "", outcome+"_rate_limited")
		httpx.ErrorContext(w, ctx, http.StatusTooManyRequests, httpx.CodeRateLimited, errors.New("computer provider rate limited"))
	case errors.Is(err, ports.ErrProviderUnavailable), errors.Is(err, ports.ErrBotOffline):
		h.log(ctx, slog.LevelWarn, accountID, "", "", outcome+"_unavailable")
		httpx.ErrorContext(w, ctx, http.StatusServiceUnavailable, httpx.CodeUnavailable, errors.New("computer provider unavailable"))
	case errors.Is(err, ports.ErrComputerNotFound), errors.Is(err, ports.ErrNotFound):
		h.log(ctx, slog.LevelInfo, accountID, "", "", outcome+"_not_found")
		httpx.ErrorContext(w, ctx, http.StatusNotFound, httpx.CodeNotFound, ports.ErrNotFound)
	default:
		h.log(ctx, slog.LevelError, accountID, "", "", outcome)
		httpx.ErrorContext(w, ctx, http.StatusInternalServerError, httpx.CodeInternal, errors.New("computer provider operation failed"))
	}
}

func (h *Handler) providerFor(name string) ports.Provider {
	if h == nil || len(h.providers) == 0 {
		return nil
	}
	return h.providers[strings.ToLower(strings.TrimSpace(name))]
}

func (h *Handler) inComputersTx(ctx context.Context, fn func(context.Context) error) error {
	if h.tx != nil {
		return h.tx.InTx(ctx, fn)
	}
	return fn(ctx)
}

func (h *Handler) recordAudit(
	ctx context.Context,
	principal authzenforcer.Principal,
	kind, target, decision string,
	params, result map[string]any,
) {
	if h == nil || h.auditor == nil {
		return
	}
	acctCtx := ports.WithAccount(ctx, principal.AccountID)
	_ = h.auditor.Append(acctCtx, AuditEntry{
		Actor:       principal.Subject,
		Kind:        kind,
		Tool:        "api.computers",
		Target:      target,
		Decision:    decision,
		Params:      params,
		Result:      result,
		TriggeredBy: "human",
	})
}

func (h *Handler) publishComputerState(ctx context.Context, accountID string, rec compstore.Computer, reason string) {
	publishComputerStateEvent(ctx, h.bus, h.clock, accountID, rec, "", reason)
}

func publishComputerStateEvent(
	ctx context.Context,
	bus ports.Bus,
	clk ports.Clock,
	accountID string,
	rec compstore.Computer,
	prevState, reason string,
) {
	if bus == nil {
		return
	}
	now := clk.Now().UTC()
	devID := rec.ID
	if rec.DeviceID != nil && strings.TrimSpace(*rec.DeviceID) != "" {
		devID = strings.TrimSpace(*rec.DeviceID)
	}
	env := gen.EventEnvelope{
		Type:      string(gen.EventTypeComputerState),
		AccountID: accountID,
		DeviceID:  devID,
		Seq:       now.UnixNano(),
		Fence:     0,
		At:        now,
	}
	ev := gen.ComputerStateEvent{
		ComputerID:    rec.ID,
		State:         rec.State,
		PreviousState: prevState,
		Provider:      rec.Provider,
		Reason:        reason,
	}
	payload, err := gen.EncodeEventEnvelope(env, ev)
	if err != nil {
		return
	}
	_ = bus.Publish(ports.WithAccount(ctx, accountID), string(gen.EventTypeComputerState), payload)
}

func findComputerByName(ctx context.Context, repo ports.ComputerRepo[compstore.Computer], name string) (compstore.Computer, error) {
	type nameLookup interface {
		GetByName(ctx context.Context, name string) (compstore.Computer, error)
	}
	if nl, ok := repo.(nameLookup); ok {
		return nl.GetByName(ctx, name)
	}
	page, err := repo.List(ctx, ports.ListOpts{
		Limit:  1,
		Filter: map[string]string{"name": name},
	})
	if err != nil {
		return compstore.Computer{}, err
	}
	if len(page.Items) == 0 {
		return compstore.Computer{}, ports.ErrNotFound
	}
	return page.Items[0], nil
}

func updateComputerState(ctx context.Context, repo ports.ComputerRepo[compstore.Computer], rec compstore.Computer) error {
	type stateUpdater interface {
		UpdateState(ctx context.Context, id, state string, lastActiveAt *time.Time) error
	}
	if su, ok := repo.(stateUpdater); ok {
		return su.UpdateState(ctx, rec.ID, rec.State, rec.LastActiveAt)
	}
	return repo.Put(ctx, rec)
}

func (h *Handler) enqueueComputerCommand(
	ctx context.Context,
	accountID string,
	pinnedDeviceID *string,
	cmdType string,
	payload ComputerCommandPayload,
) {
	if h == nil || h.commands == nil {
		return
	}
	raw, err := marshalCommandPayload(payload)
	if err != nil {
		return
	}

	var targets []string
	if pinnedDeviceID != nil && strings.TrimSpace(*pinnedDeviceID) != "" {
		targets = []string{strings.TrimSpace(*pinnedDeviceID)}
	} else if h.devices != nil {
		ids, err := h.devices.ListDeviceIDs(ctx, accountID)
		if err == nil {
			targets = ids
		}
	}
	acctCtx := ports.WithAccount(ctx, accountID)
	for _, devID := range targets {
		if strings.TrimSpace(devID) == "" {
			continue
		}
		_, _ = h.commands.Enqueue(acctCtx, devID, cmdType, raw)
	}
}

func (h *Handler) log(ctx context.Context, level slog.Level, accountID, botID, runID, outcome string) {
	if h == nil || h.logger == nil {
		return
	}
	h.logger.LogAttrs(ctx, level, LogEventName,
		slog.String("account_id", accountID),
		slog.String("bot_id", botID),
		slog.String("run_id", runID),
		slog.String("outcome", outcome),
	)
}

func toGenComputer(rec compstore.Computer) gen.Computer {
	id := rec.ID
	name := rec.Name
	provider := rec.Provider
	size := rec.Size
	state := rec.State
	role := rec.Role
	alwaysOn := rec.AlwaysOn
	createdAt := rec.CreatedAt.UTC()

	out := gen.Computer{
		Id:        &id,
		Name:      &name,
		Provider:  &provider,
		Size:      &size,
		State:     &state,
		Role:      &role,
		AlwaysOn:  &alwaysOn,
		CreatedAt: &createdAt,
	}
	if rec.ProviderRef != nil && strings.TrimSpace(*rec.ProviderRef) != "" {
		v := strings.TrimSpace(*rec.ProviderRef)
		out.ProviderRef = &v
	}
	if rec.Region != nil && strings.TrimSpace(*rec.Region) != "" {
		v := strings.TrimSpace(*rec.Region)
		out.Region = &v
	}
	if rec.DeviceID != nil && strings.TrimSpace(*rec.DeviceID) != "" {
		v := strings.TrimSpace(*rec.DeviceID)
		out.DeviceId = &v
	}
	if rec.LastActiveAt != nil && !rec.LastActiveAt.IsZero() {
		t := rec.LastActiveAt.UTC()
		out.LastActiveAt = &t
	}
	return out
}

func buildNextLinkHeader(u *url.URL, nextCursor string) string {
	if u == nil || strings.TrimSpace(nextCursor) == "" {
		return ""
	}
	cp := *u
	q := cp.Query()
	q.Set("cursor", nextCursor)
	cp.RawQuery = q.Encode()
	return fmt.Sprintf("<%s>; rel=\"next\"", cp.RequestURI())
}

func extractIdempotencyKey(param *gen.IdempotencyKey, r *http.Request) string {
	if param != nil && strings.TrimSpace(string(*param)) != "" {
		return strings.TrimSpace(string(*param))
	}
	if r != nil {
		return strings.TrimSpace(r.Header.Get(httpx.HeaderIdempotencyKey))
	}
	return ""
}

func generateBoxToken() (string, error) {
	var buf [24]byte
	if _, err := rand.Read(buf[:]); err != nil {
		return "", err
	}
	return "hbt_" + hex.EncodeToString(buf[:]), nil
}

func strPtr(s string) *string { return &s }

func derefString(p *string) string {
	if p == nil {
		return ""
	}
	return *p
}

func nonEmpty(v, fallback string) string {
	if strings.TrimSpace(v) != "" {
		return strings.TrimSpace(v)
	}
	return fallback
}

// -----------------------------------------------------------------------------
// Adapters & Cloud Composition Root Wiring (cmd/hugo-cloud/wire.go)
// -----------------------------------------------------------------------------

type auditChainAdapter struct {
	chain *approvals.AuditChain
}

func (a *auditChainAdapter) Append(ctx context.Context, entry AuditEntry) error {
	if a == nil || a.chain == nil {
		return nil
	}
	kind := strings.TrimSpace(entry.Kind)
	target := strings.TrimSpace(entry.Target)
	ruleID := strings.TrimSpace(entry.RuleID)
	ev := approvals.AuditEvent{
		Actor:   entry.Actor,
		Action:  nonEmpty(entry.Tool, "api.computers"),
		Outcome: nonEmpty(entry.Decision, "allow"),
	}
	if kind != "" {
		ev.Kind = &kind
	}
	if target != "" {
		ev.Target = &target
	}
	if ruleID != "" {
		ev.RuleID = &ruleID
	}
	_, err := a.chain.Append(ctx, ev)
	return err
}

type gormDeviceLister struct {
	db *gorm.DB
}

func (l *gormDeviceLister) ListDeviceIDs(ctx context.Context, accountID string) ([]string, error) {
	if l == nil || l.db == nil {
		return nil, nil
	}
	var rawIDs []string
	err := l.db.WithContext(ctx).
		Table("devices").
		Where("account_id = ? AND revoked_at IS NULL", accountID).
		Order("id ASC").
		Pluck("id", &rawIDs).Error
	if err != nil {
		return nil, err
	}
	out := make([]string, 0, len(rawIDs))
	for _, id := range rawIDs {
		if trimmed := strings.TrimSpace(id); trimmed != "" {
			out = append(out, trimmed)
		}
	}
	return out, nil
}

type deviceCommandsAdapter struct {
	repo *devstore.CommandRepo
}

func (a deviceCommandsAdapter) Enqueue(ctx context.Context, deviceID, cmdType string, payload json.RawMessage) (ports.Command, error) {
	if a.repo == nil {
		return ports.Command{}, ports.ErrBotOffline
	}
	cmd, err := a.repo.Enqueue(ctx, deviceID, cmdType, devstore.JSONB(payload))
	if err != nil {
		return ports.Command{}, err
	}
	return cmd.ToPortCommand(), nil
}

type computersServer struct {
	gen.ServerInterface
	handler *Handler
	app     *app.App
	once    sync.Once
}

func newComputersServer(base gen.ServerInterface, h *Handler, a *app.App) *computersServer {
	return &computersServer{
		ServerInterface: base,
		handler:         h,
		app:             a,
	}
}

func (s *computersServer) resolve() {
	s.once.Do(func() {
		if s.ServerInterface != nil {
			return
		}
		if s.app != nil && s.app.StrictServer != nil {
			s.ServerInterface = gen.NewStrictHandler(s.app.StrictServer, s.app.StrictMiddlewares)
			return
		}
		s.ServerInterface = gen.Unimplemented{}
	})
}

func (s *computersServer) resolveMiddleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		s.resolve()
		next.ServeHTTP(w, r)
	})
}

func (s *computersServer) ListComputers(w http.ResponseWriter, r *http.Request, params gen.ListComputersParams) {
	s.handler.ListComputers(w, r, params)
}

func (s *computersServer) CreateComputer(w http.ResponseWriter, r *http.Request, params gen.CreateComputerParams) {
	s.handler.CreateComputer(w, r, params)
}

func (s *computersServer) GetComputer(w http.ResponseWriter, r *http.Request, computerId string) {
	s.handler.GetComputer(w, r, computerId)
}

func (s *computersServer) UpdateComputer(w http.ResponseWriter, r *http.Request, computerId string, params gen.UpdateComputerParams) {
	s.handler.UpdateComputer(w, r, computerId, params)
}

func (s *computersServer) DeleteComputer(w http.ResponseWriter, r *http.Request, computerId string, params gen.DeleteComputerParams) {
	s.handler.DeleteComputer(w, r, computerId, params)
}

func (s *computersServer) WakeComputer(w http.ResponseWriter, r *http.Request, computerId string, params gen.WakeComputerParams) {
	s.handler.WakeComputer(w, r, computerId, params)
}

func (s *computersServer) SleepComputer(w http.ResponseWriter, r *http.Request, computerId string, params gen.SleepComputerParams) {
	s.handler.SleepComputer(w, r, computerId, params)
}

// WireApp wires the 7 computers Cloud API handlers into hugo-cloud's App
// container from cmd/hugo-cloud/wire.go. Reuses computers.store and
// entitlements.service registered by entitlements.WireApp with zero startup DB ping.
func WireApp(a *app.App) {
	if a == nil || a.Config.Role != app.RoleAPI || a.Repos == nil {
		return
	}

	var compStore *compstore.Store
	if raw, ok := a.Repos.Lookup("computers.store"); ok {
		compStore, _ = raw.(*compstore.Store)
	}

	var (
		coreStore   *corestore.Store
		coreDB      *gorm.DB
		compDialect = compstore.DialectPostgres
		devDialect  = devstore.DialectPostgres
	)
	if rawCore, ok := a.Repos.Lookup("core.store"); ok {
		if cs, ok := rawCore.(*corestore.Store); ok && cs != nil {
			coreStore = cs
			coreDB = cs.DB()
			if cs.Dialect() == corestore.DialectSQLite {
				compDialect = compstore.DialectSQLite
				devDialect = devstore.DialectSQLite
			}
		}
	}

	if compStore == nil && coreDB != nil {
		if s, err := compstore.NewStore(coreDB, compDialect, compstore.WithLogger(a.Logger)); err == nil {
			compStore = s
			a.Repos.Register("computers.store", compStore)
			a.Repos.Register("computers.computers", compStore.Computers())
		}
	}
	if compStore == nil {
		return
	}
	if coreStore == nil && compStore.Dialect() == compstore.DialectSQLite {
		devDialect = devstore.DialectSQLite
	}

	var enf Authorizer
	if rawEnf, ok := a.Repos.Lookup("authz.enforcer"); ok {
		enf, _ = rawEnf.(Authorizer)
	}
	if enf == nil && a.Enforcer != nil {
		enf = a.Enforcer
	}

	var entChecker EntitlementsChecker
	if rawEnt, ok := a.Repos.Lookup("entitlements.service"); ok {
		entChecker, _ = rawEnt.(EntitlementsChecker)
	}

	var (
		auditor      AuditRecorder
		authzAuditor authzenforcer.AuditRecorder
	)
	if coreDB != nil {
		if appStore, err := approvals.OpenGORM(coreDB, approvals.WithLogger(a.Logger), approvals.WithClock(a.Clock)); err == nil {
			auditor = &auditChainAdapter{chain: appStore.AuditChain()}
			authzAuditor = authzenforcer.NewAuditChainAdapter(appStore.AuditChain())
		}
	}

	dbForDevices := coreDB
	if dbForDevices == nil {
		dbForDevices = compStore.DB()
	}

	var devices DeviceLister
	if rawDevs, ok := a.Repos.Lookup("computers.devices"); ok {
		devices, _ = rawDevs.(DeviceLister)
	}
	if devices == nil && dbForDevices != nil {
		devices = &gormDeviceLister{db: dbForDevices}
	}

	cmds := a.Commands
	if cmds == nil {
		if rawDevStore, ok := a.Repos.Lookup("devices.store"); ok {
			if ds, ok := rawDevStore.(*devstore.Store); ok && ds != nil && ds.Commands != nil {
				cmds = deviceCommandsAdapter{repo: ds.Commands}
			}
		}
	}
	if cmds == nil && dbForDevices != nil {
		if ds, err := devstore.NewStore(dbForDevices, devDialect, devstore.WithLogger(a.Logger), devstore.WithClock(a.Clock)); err == nil {
			cmds = deviceCommandsAdapter{repo: ds.Commands}
		}
	}

	var lc LifecycleController
	if rawLC, ok := a.Repos.Lookup("computers.lifecycle"); ok {
		lc, _ = rawLC.(LifecycleController)
	}

	var providers map[string]ports.Provider
	if rawProvs, ok := a.Repos.Lookup("computers.providers"); ok {
		providers, _ = rawProvs.(map[string]ports.Provider)
	}

	var tracer trace.Tracer
	if a.Telemetry != nil && a.Telemetry.TracerProvider != nil {
		tracer = a.Telemetry.TracerProvider.Tracer(tracerName)
	}

	h, err := NewHandler(Config{
		Computers:       compStore.Computers(),
		Tx:              compStore,
		Enforcer:        enf,
		RequireEnforcer: true,
		Entitlements:    entChecker,
		Providers:       providers,
		Lifecycle:       lc,
		Commands:        cmds,
		Forwarder:       a.Forwarder,
		Devices:         devices,
		Bus:             a.Bus,
		Auditor:         auditor,
		AuthzAuditor:    authzAuditor,
		IdempotencyRepo: a.Repos.Idempotency,
		Clock:           a.Clock,
		Logger:          a.Logger,
		Tracer:          tracer,
	})
	if err != nil {
		if a.Logger != nil {
			a.Logger.LogAttrs(context.Background(), slog.LevelError, LogEventName,
				slog.String("account_id", ""),
				slog.String("bot_id", ""),
				slog.String("run_id", ""),
				slog.String("outcome", "wire_handler_failed"),
			)
		}
		return
	}

	srv := newComputersServer(a.Server, h, a)
	if a.Server != nil {
		srv.resolve()
	} else {
		a.APIMiddlewares = append(a.APIMiddlewares, srv.resolveMiddleware)
	}
	a.Server = srv
	a.Repos.Register("api.computers", h)
}
