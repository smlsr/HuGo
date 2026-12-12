// Package policies implements the Cloud API and bot-local handlers and command
// appliers for the three policy operations defined in
// api/openapi/paths/policies.yaml: listPolicyRules, putPolicyRules, and
// testPolicyRules (API-POLICIES).
package policies

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"math"
	"net/http"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	celgo "github.com/google/cel-go/cel"

	"github.com/hugo-ai/hugo/api/gen"
	authzenforcer "github.com/hugo-ai/hugo/internal/authz/enforcer"
	"github.com/hugo-ai/hugo/internal/buildinfo"
	cloudapp "github.com/hugo-ai/hugo/internal/cloud/app"
	"github.com/hugo-ai/hugo/internal/httpx"
	"github.com/hugo-ai/hugo/internal/policy/cel"
	"github.com/hugo-ai/hugo/internal/policy/engine"
	"github.com/hugo-ai/hugo/internal/store/approvals"
	corestore "github.com/hugo-ai/hugo/internal/store/core"
	"github.com/hugo-ai/hugo/internal/store/devices"
	"github.com/hugo-ai/hugo/pkg/ports"
)

const (
	// LogEvent is the canonical structured log event name for API-POLICIES.
	LogEvent = "api.api_policies"

	// CommandTypePolicyPut is the ordered cloud-to-bot command type enqueued when
	// policy rules are created, updated, or deleted via PUT /api/v1/policies.
	CommandTypePolicyPut = "policy.put"

	// CommandTypePolicyDelete is the ordered cloud-to-bot command type for
	// standalone rule deletions.
	CommandTypePolicyDelete = "policy.delete"

	// AuthzObjPolicy is the Casbin object for policy operations.
	AuthzObjPolicy = "policy"

	// AuthzActRead is the Casbin action for listPolicyRules.
	AuthzActRead = "read"

	// AuthzActAdmin is the Casbin action for putPolicyRules and testPolicyRules.
	AuthzActAdmin = "admin"

	maxRuleIDLen   = 128
	maxReasonLen   = 512
	maxWhenCELLen  = 4096
	maxBatchRules  = 500
	maxDeleteIDs   = 500
	maxTestBodyLen = 1 << 20
)

var ulidPattern = regexp.MustCompile(`^[0-9A-HJKMNP-TV-Z]{26}$`)

// RuleRepo defines the tenant-scoped repository operations required by the
// policies handlers and appliers. *approvals.PolicyRuleRepo satisfies this
// interface directly.
type RuleRepo interface {
	ports.VersionedRepo[approvals.PolicyRule]
}

// Authorizer evaluates a Casbin `(sub, dom, obj, act)` decision without any
// hardcoded role checks in code. *authzenforcer.Enforcer satisfies this
// interface directly.
type Authorizer interface {
	Enforce(ctx context.Context, sub, dom, obj, act string) (bool, error)
}

// AuditAppender records hash-chained audit events in the tenant's audit log.
// *approvals.AuditChain satisfies this interface directly.
type AuditAppender interface {
	Append(ctx context.Context, ev approvals.AuditEvent) (approvals.AuditEvent, error)
}

// Config configures a policies Handler.
type Config struct {
	// Rules is the tenant-scoped policy_rules repository (required).
	Rules RuleRepo

	// Tx optionally wraps multi-rule writes, audit rows, and command enqueues
	// in a single database transaction.
	Tx ports.Tx

	// Commands enqueues ordered cloud-to-bot policy sync commands (DOMAIN-FLOWS F4).
	Commands ports.Commands

	// Devices optionally looks up paired tenant devices for ownership verification
	// and fan-out command enqueueing.
	Devices ports.DeviceRepo[devices.Device]

	// Forwarder optionally proxies live testPolicyRules calls when `forward: true`.
	Forwarder ports.Forwarder

	// Authorizer enforces Casbin `(sub, dom, obj, act)` checks when SkipAuthzCheck
	// is false.
	Authorizer Authorizer

	// Auditor appends hash-chained audit rows for policy mutations.
	Auditor AuditAppender

	// RefusalAuditor optionally records authorization/cross-tenant refusal rows
	// omitting target names.
	RefusalAuditor authzenforcer.AuditRecorder

	// Bus optionally publishes gen.ConfigChangedEvent after committed policy writes.
	Bus ports.Bus

	// IdempotencyRepo optionally enables Idempotency-Key deduplication on HTTP
	// mutation routes.
	IdempotencyRepo ports.Repo[httpx.IdempotencyRecord]

	// Clock provides deterministic UTC timestamps (defaults to ports.RealClock{}).
	Clock ports.Clock

	// Logger emits structured api.api_policies logs (defaults to discard).
	Logger *slog.Logger

	// SkipAuthzCheck avoids redundant Casbin evaluation when the HTTP router
	// already mounts authzenforcer.Middleware upstream.
	SkipAuthzCheck bool
}

// Handler implements the OpenAPI strict-server methods for listPolicyRules,
// putPolicyRules, and testPolicyRules.
type Handler struct {
	rules          RuleRepo
	tx             ports.Tx
	commands       ports.Commands
	devices        ports.DeviceRepo[devices.Device]
	forwarder      ports.Forwarder
	authorizer     Authorizer
	auditor        AuditAppender
	refusalAuditor authzenforcer.AuditRecorder
	bus            ports.Bus
	idempotency    *httpx.IdempotencyMiddleware
	clock          ports.Clock
	logger         *slog.Logger
	skipAuthzCheck bool
}

// NewHandler constructs a Handler from cfg.
func NewHandler(cfg Config) (*Handler, error) {
	if cfg.Rules == nil {
		return nil, errors.New("policies: policy rule repository is required")
	}
	clk := cfg.Clock
	if clk == nil {
		clk = ports.RealClock{}
	}
	logger := cfg.Logger
	if logger == nil {
		logger = slog.New(slog.DiscardHandler)
	}
	var idem *httpx.IdempotencyMiddleware
	if cfg.IdempotencyRepo != nil {
		idem = httpx.NewIdempotencyMiddleware(httpx.IdempotencyConfig{
			Repo:  cfg.IdempotencyRepo,
			Clock: clk,
		})
	}
	return &Handler{
		rules:          cfg.Rules,
		tx:             cfg.Tx,
		commands:       cfg.Commands,
		devices:        cfg.Devices,
		forwarder:      cfg.Forwarder,
		authorizer:     cfg.Authorizer,
		auditor:        cfg.Auditor,
		refusalAuditor: cfg.RefusalAuditor,
		bus:            cfg.Bus,
		idempotency:    idem,
		clock:          clk,
		logger:         logger,
		skipAuthzCheck: cfg.SkipAuthzCheck,
	}, nil
}

// ListPolicyRules implements GET /api/v1/policies (`listPolicyRules`).
// Reads come from the tenant-scoped cloud database copy so listing works while
// paired bots are offline (DOMAIN-FLOWS.md F4).
func (h *Handler) ListPolicyRules(ctx context.Context, req gen.ListPolicyRulesRequestObject) (gen.ListPolicyRulesResponseObject, error) {
	acct, principal, authErr := h.authenticateAndAuthorize(ctx, AuthzObjPolicy, AuthzActRead)
	if authErr != nil {
		return listProblemResponse(authErr), nil
	}

	opts := ports.ListOpts{
		Filter: make(map[string]string),
	}
	if req.Params.Cursor != nil {
		opts.Cursor = strings.TrimSpace(string(*req.Params.Cursor))
	}
	if req.Params.Limit != nil {
		limit := int(*req.Params.Limit)
		if limit < 1 || limit > ports.MaxPageLimit {
			p := validationProblem(ctx, "/limit", fmt.Sprintf("limit must be between 1 and %d", ports.MaxPageLimit))
			return listProblemResponse(p), nil
		}
		opts.Limit = limit
	}
	if req.Params.Scope != nil && strings.TrimSpace(*req.Params.Scope) != "" {
		canonical, err := cel.CanonicalizeScope(*req.Params.Scope)
		if err != nil {
			p := validationProblem(ctx, "/scope", "scope must be one of org, user, conversation, plugin, or default")
			return listProblemResponse(p), nil
		}
		opts.Filter["scope"] = string(canonical)
	}
	if req.Params.RuleId != nil && strings.TrimSpace(*req.Params.RuleId) != "" {
		opts.Filter["rule_id"] = strings.TrimSpace(*req.Params.RuleId)
	}
	if req.Params.Then != nil && strings.TrimSpace(*req.Params.Then) != "" {
		rawThen := strings.ToLower(strings.TrimSpace(*req.Params.Then))
		if _, err := cel.ParseOutcome(rawThen); err != nil {
			p := validationProblem(ctx, "/then", "then must be one of allow, ask, block, or deny")
			return listProblemResponse(p), nil
		}
		opts.Filter["then"] = rawThen
	}
	if req.Params.GrantedOnKindCard != nil {
		opts.Filter["granted_on_kind_card"] = strconv.FormatBool(*req.Params.GrantedOnKindCard)
	}

	acctCtx := ports.WithAccount(ctx, acct)
	page, err := h.rules.List(acctCtx, opts)
	if err != nil {
		if errors.Is(err, ports.ErrInvalidInput) {
			p := problemObj(ctx, http.StatusBadRequest, httpx.CodeInvalidCursor, "Bad Request", "invalid cursor or filter parameter", "")
			return listProblemResponse(p), nil
		}
		h.logOutcome(ctx, acct, "list_error")
		p := problemObj(ctx, http.StatusInternalServerError, httpx.CodeInternal, "Internal Server Error", "failed to list policy rules", "")
		return listProblemResponse(p), nil
	}

	items := make([]gen.PolicyRule, 0, len(page.Items))
	for _, item := range page.Items {
		items = append(items, toGenPolicyRule(item))
	}

	var nextCursor *string
	if page.NextCursor != "" {
		nc := page.NextCursor
		nextCursor = &nc
	}

	_ = principal
	h.logOutcome(ctx, acct, "list_ok")

	resp := gen.ListPolicyRules200JSONResponse{
		Headers: gen.ListPolicyRules200ResponseHeaders{
			XHugoVersion: strPtr(buildinfo.FullVersion()),
			XHugoCommit:  strPtr(buildinfo.ShortHash()),
		},
	}
	resp.Body.Items = items
	resp.Body.NextCursor = nextCursor
	return resp, nil
}

type validatedRuleInput struct {
	id                string
	scope             cel.Scope
	ruleID            string
	whenCEL           string
	then              string
	reason            *string
	grantedOnKindCard bool
	hasBaseVersion    bool
	baseVersion       int64
	pointerPrefix     string
}

// PutPolicyRules implements PUT /api/v1/policies (`putPolicyRules`).
// Validates every CEL rule expression, persists changes in the tenant-scoped
// cloud copy with optimistic version control, writes a hash-chained audit row,
// and enqueues ordered `policy.put` commands to paired devices (queued when
// devices are offline per DOMAIN-FLOWS.md F4).
func (h *Handler) PutPolicyRules(ctx context.Context, req gen.PutPolicyRulesRequestObject) (gen.PutPolicyRulesResponseObject, error) {
	acct, principal, authErr := h.authenticateAndAuthorize(ctx, AuthzObjPolicy, AuthzActAdmin)
	if authErr != nil {
		return putProblemResponse(authErr), nil
	}

	if req.Body == nil {
		return putProblemResponse(validationProblem(ctx, "", "request body is required")), nil
	}

	env, err := cel.NewEnv()
	if err != nil {
		h.logOutcome(ctx, acct, "put_env_error")
		return putProblemResponse(problemObj(ctx, http.StatusInternalServerError, httpx.CodeInternal, "Internal Server Error", "failed to initialize CEL environment", "")), nil
	}

	validated, deleteIDs, targetDeviceID, prob := validatePutRequest(ctx, env, req.Body)
	if prob != nil {
		h.logOutcome(ctx, acct, "put_validation_failed")
		return putProblemResponse(prob), nil
	}

	acctCtx := ports.WithAccount(ctx, acct)
	targetDevices, devProb := h.resolveTargetDevices(acctCtx, principal, targetDeviceID, AuthzActAdmin)
	if devProb != nil {
		h.logOutcome(ctx, acct, "put_device_rejected")
		return putProblemResponse(devProb), nil
	}

	now := h.clock.Now().UTC()
	actor := actorLabel(principal)

	var (
		saved      []approvals.PolicyRule
		commandIDs []string
		txProblem  *httpx.Problem
		events     []gen.ConfigChangedEvent
	)

	runWrite := func(txCtx context.Context) error {
		saved = make([]approvals.PolicyRule, 0, len(validated))
		events = make([]gen.ConfigChangedEvent, 0, len(validated)+len(deleteIDs))

		for _, in := range validated {
			model, baseVer, writeProb, err := h.upsertRule(txCtx, acct, principal, in, now)
			if writeProb != nil {
				txProblem = writeProb
				return errRollbackSentinel
			}
			if err != nil {
				return err
			}
			saved = append(saved, model)
			events = append(events, gen.ConfigChangedEvent{
				ObjectType:  "policy_rule",
				ID:          model.ID,
				Version:     model.Version,
				BaseVersion: baseVer,
				ChangedBy:   actor,
				Operation:   "put",
			})
		}

		for _, delID := range deleteIDs {
			if err := h.rules.Delete(txCtx, delID); err != nil {
				if errors.Is(err, ports.ErrNotFound) {
					h.recordCrossTenantRefusal(txCtx, principal, AuthzObjPolicy, AuthzActAdmin)
					txProblem = problemObj(txCtx, http.StatusNotFound, httpx.CodeNotFound, "Not Found", "resource not found", "")
					return errRollbackSentinel
				}
				return err
			}
			events = append(events, gen.ConfigChangedEvent{
				ObjectType:  "policy_rule",
				ID:          delID,
				Version:     0,
				BaseVersion: 0,
				ChangedBy:   actor,
				Operation:   "delete",
			})
		}

		if h.auditor != nil {
			kind := string(ports.ActionKindAccountSetting)
			target := AuthzObjPolicy
			var ruleRef *string
			if len(saved) > 0 {
				r := saved[0].RuleID
				ruleRef = &r
			}
			if _, err := h.auditor.Append(txCtx, approvals.AuditEvent{
				AccountID: acct,
				At:        now,
				Actor:     actor,
				Action:    CommandTypePolicyPut,
				Kind:      &kind,
				Target:    &target,
				RuleID:    ruleRef,
				Outcome:   "allow",
			}); err != nil {
				return fmt.Errorf("policies: append audit event: %w", err)
			}
		}

		if h.commands != nil && len(targetDevices) > 0 {
			payload, err := marshalPolicyPutCommand(saved, deleteIDs)
			if err != nil {
				return fmt.Errorf("policies: encode sync command: %w", err)
			}
			commandIDs = make([]string, 0, len(targetDevices))
			for _, devID := range targetDevices {
				cmd, err := h.commands.Enqueue(txCtx, devID, CommandTypePolicyPut, payload)
				if err != nil {
					return fmt.Errorf("policies: enqueue command: %w", err)
				}
				commandIDs = append(commandIDs, formatCommandID(cmd))
			}
		}
		return nil
	}

	if h.tx != nil {
		err = h.tx.InTx(acctCtx, runWrite)
	} else {
		err = runWrite(acctCtx)
	}
	if txProblem != nil {
		h.logOutcome(ctx, acct, "put_rejected")
		return putProblemResponse(txProblem), nil
	}
	if err != nil {
		h.logOutcome(ctx, acct, "put_error")
		return putProblemResponse(problemObj(ctx, http.StatusInternalServerError, httpx.CodeInternal, "Internal Server Error", "failed to save policy rules", "")), nil
	}

	if h.bus != nil {
		for _, ev := range events {
			if raw, mErr := json.Marshal(ev); mErr == nil {
				_ = h.bus.Publish(acctCtx, string(gen.EventTypeConfigChanged), raw)
			}
		}
	}

	genItems := make([]gen.PolicyRule, 0, len(saved))
	for _, s := range saved {
		genItems = append(genItems, toGenPolicyRule(s))
	}

	result := gen.PolicyRulesPutResult{
		Items: &genItems,
	}
	if len(genItems) > 0 {
		first := genItems[0]
		result.Id = first.Id
		result.Scope = first.Scope
		result.RuleId = first.RuleId
		result.WhenCel = first.WhenCel
		result.Then = first.Then
		result.Reason = first.Reason
		result.GrantedOnKindCard = first.GrantedOnKindCard
		result.Version = first.Version
	}
	if len(commandIDs) > 0 {
		idsCopy := slices.Clone(commandIDs)
		result.CommandIds = &idsCopy
		queued := true
		result.Queued = &queued
	} else {
		queued := false
		result.Queued = &queued
	}

	h.logOutcome(ctx, acct, "put_ok")
	return gen.PutPolicyRules200JSONResponse{
		Body: result,
		Headers: gen.PutPolicyRules200ResponseHeaders{
			XHugoVersion: strPtr(buildinfo.FullVersion()),
			XHugoCommit:  strPtr(buildinfo.ShortHash()),
		},
	}, nil
}

// TestPolicyRules implements POST /api/v1/policies/test (`testPolicyRules`).
// Evaluates a sample action against stored and/or candidate CEL rules using the
// five-step policy engine without mutating persisted policy rules.
func (h *Handler) TestPolicyRules(ctx context.Context, req gen.TestPolicyRulesRequestObject) (gen.TestPolicyRulesResponseObject, error) {
	acct, principal, authErr := h.authenticateAndAuthorize(ctx, AuthzObjPolicy, AuthzActAdmin)
	if authErr != nil {
		return testProblemResponse(authErr), nil
	}

	if req.Body == nil {
		return testProblemResponse(validationProblem(ctx, "", "request body is required")), nil
	}

	env, err := cel.NewEnv()
	if err != nil {
		h.logOutcome(ctx, acct, "test_env_error")
		return testProblemResponse(problemObj(ctx, http.StatusInternalServerError, httpx.CodeInternal, "Internal Server Error", "failed to initialize CEL environment", "")), nil
	}

	actionReq, mode, candidateSpecs, candidateByRuleID, prob := validateTestRequest(ctx, env, acct, req.Body)
	if prob != nil {
		h.logOutcome(ctx, acct, "test_validation_failed")
		return testProblemResponse(prob), nil
	}

	acctCtx := ports.WithAccount(ctx, acct)

	// When forward: true is invoked directly via strict server without an HTTP
	// forwarder intercepting, verify device tenant ownership and fail cleanly
	// with 503 bot_offline (live tunnel unavailable).
	if req.Body.Forward != nil && *req.Body.Forward {
		devID := ""
		if req.Body.DeviceId != nil {
			devID = strings.TrimSpace(*req.Body.DeviceId)
		}
		if devID == "" {
			return testProblemResponse(validationProblem(ctx, "/device_id", "device_id is required when forward is true")), nil
		}
		if devProb := h.verifyDeviceOwnership(acctCtx, principal, devID, AuthzActAdmin); devProb != nil {
			return testProblemResponse(devProb), nil
		}
		h.logOutcome(ctx, acct, "test_bot_offline")
		return testProblemResponse(problemObj(ctx, http.StatusServiceUnavailable, httpx.CodeBotOffline, "Service Unavailable", "target bot device is offline", "")), nil
	}

	includeStored := true
	if req.Body.IncludeStored != nil {
		includeStored = *req.Body.IncludeStored
	} else if req.Body.Rules != nil {
		includeStored = false
	}

	specs := make([]cel.RuleSpec, 0, len(candidateSpecs))
	byRuleID := make(map[string][]gen.PolicyRule, len(candidateByRuleID))

	if includeStored {
		stored, err := h.listAllAccountRules(acctCtx)
		if err != nil {
			h.logOutcome(ctx, acct, "test_list_error")
			return testProblemResponse(problemObj(ctx, http.StatusInternalServerError, httpx.CodeInternal, "Internal Server Error", "failed to load stored policy rules", "")), nil
		}
		for _, r := range stored {
			sc, err := cel.CanonicalizeScope(r.Scope)
			if err != nil {
				continue
			}
			out, err := cel.ParseOutcome(r.Then)
			if err != nil {
				continue
			}
			reason := ""
			if r.Reason != nil {
				reason = *r.Reason
			}
			specs = append(specs, cel.RuleSpec{
				ID:                r.RuleID,
				RecordID:          r.ID,
				Scope:             sc,
				RawScope:          r.Scope,
				When:              r.WhenCEL,
				Then:              out,
				RawThen:           r.Then,
				Reason:            reason,
				GrantedOnKindCard: r.GrantedOnKindCard,
				Version:           r.Version,
				Source:            "policy_rules",
			})
			byRuleID[r.RuleID] = append(byRuleID[r.RuleID], toGenPolicyRule(r))
		}
	}

	// Candidate rules override stored rules with the same (scope, rule_id) during dry-run.
	if len(candidateSpecs) > 0 {
		candidateKeys := make(map[string]struct{}, len(candidateSpecs))
		for _, cs := range candidateSpecs {
			candidateKeys[string(cs.Scope)+"\x00"+cs.ID] = struct{}{}
		}
		filtered := specs[:0]
		for _, s := range specs {
			if _, replaced := candidateKeys[string(s.Scope)+"\x00"+s.ID]; !replaced {
				filtered = append(filtered, s)
			}
		}
		specs = append(filtered, candidateSpecs...)
		for ruleID, cRules := range candidateByRuleID {
			kept := make([]gen.PolicyRule, 0, len(byRuleID[ruleID])+len(cRules))
			for _, existing := range byRuleID[ruleID] {
				exScope := ""
				if existing.Scope != nil {
					exScope = *existing.Scope
				}
				if _, replaced := candidateKeys[exScope+"\x00"+ruleID]; !replaced {
					kept = append(kept, existing)
				}
			}
			byRuleID[ruleID] = append(kept, cRules...)
		}
	}

	rs, err := cel.Compile(specs, cel.WithEnv(env))
	if err != nil {
		return testProblemResponse(validationProblem(ctx, "/rules", sanitizeCELError(err))), nil
	}

	actionReq.Mode = mode
	eng := engine.New(engine.WithRuleSet(rs))
	decision, err := eng.Decide(acctCtx, actionReq)
	if err != nil {
		h.logOutcome(ctx, acct, "test_eval_error")
		return testProblemResponse(problemObj(ctx, http.StatusInternalServerError, httpx.CodeInternal, "Internal Server Error", "failed to evaluate policy rules", "")), nil
	}

	outcomeStr := string(decision.Outcome)
	stepStr := decision.Step
	evalCount := int32(len(specs))
	tainted := actionReq.Tainted || decision.Step == "taint"

	result := gen.PolicyTestResult{
		Outcome:        &outcomeStr,
		Step:           &stepStr,
		EvaluatedRules: &evalCount,
		Tainted:        &tainted,
	}
	if decision.Reason != "" {
		reason := decision.Reason
		result.Reason = &reason
	}
	if decision.RuleID != "" {
		mid := decision.RuleID
		result.MatchedRuleId = &mid
		if matched, ok := selectMatchedRule(byRuleID[decision.RuleID], decision.Outcome, decision.Reason); ok {
			mc := matched
			result.MatchedRule = &mc
			result.Id = matched.Id
			result.Scope = matched.Scope
			result.RuleId = matched.RuleId
			result.WhenCel = matched.WhenCel
			result.Then = matched.Then
			result.GrantedOnKindCard = matched.GrantedOnKindCard
			result.Version = matched.Version
			if result.Reason == nil && matched.Reason != nil {
				result.Reason = matched.Reason
			}
		}
	}

	h.logOutcome(ctx, acct, "test_"+outcomeStr)
	return gen.TestPolicyRules200JSONResponse{
		Body: result,
		Headers: gen.TestPolicyRules200ResponseHeaders{
			XHugoVersion: strPtr(buildinfo.FullVersion()),
			XHugoCommit:  strPtr(buildinfo.ShortHash()),
		},
	}, nil
}

// --- Server composition & hugo-cloud wiring ---

type policiesServer struct {
	gen.ServerInterface
	handler *Handler
	strict  gen.ServerInterface

	base gen.ServerInterface
	app  *cloudapp.App
	once sync.Once
}

// WrapServer composes h onto base so listPolicyRules, putPolicyRules, and
// testPolicyRules are served by h (including optional Idempotency-Key
// deduplication and live tunnel forwarding for testPolicyRules) while every
// other OpenAPI operation delegates to base (defaulting to gen.Unimplemented{}).
func WrapServer(base gen.ServerInterface, h *Handler) gen.ServerInterface {
	s := newPoliciesServer(base, h, nil)
	s.resolve()
	return s
}

func newPoliciesServer(base gen.ServerInterface, h *Handler, a *cloudapp.App) *policiesServer {
	strict := gen.NewStrictHandlerWithOptions(&strictPolicyAdapter{h: h}, nil, gen.StrictHTTPServerOptions{
		RequestErrorHandlerFunc: func(w http.ResponseWriter, r *http.Request, err error) {
			httpx.ErrorContext(w, r.Context(), http.StatusBadRequest, httpx.CodeInvalidRequest, err)
		},
		ResponseErrorHandlerFunc: func(w http.ResponseWriter, r *http.Request, err error) {
			httpx.FromError(w, r, err)
		},
	})
	return &policiesServer{
		handler: h,
		strict:  strict,
		base:    base,
		app:     a,
	}
}

func (s *policiesServer) resolve() {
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

func (s *policiesServer) resolveMiddleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		s.resolve()
		next.ServeHTTP(w, r)
	})
}

func (s *policiesServer) ListPolicyRules(w http.ResponseWriter, r *http.Request, params gen.ListPolicyRulesParams) {
	s.strict.ListPolicyRules(w, r, params)
}

func (s *policiesServer) PutPolicyRules(w http.ResponseWriter, r *http.Request, params gen.PutPolicyRulesParams) {
	exec := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		s.strict.PutPolicyRules(w, r, params)
	})
	if s.handler != nil && s.handler.idempotency != nil {
		s.handler.idempotency.Middleware(exec).ServeHTTP(w, r)
		return
	}
	exec.ServeHTTP(w, r)
}

func (s *policiesServer) TestPolicyRules(w http.ResponseWriter, r *http.Request, params gen.TestPolicyRulesParams) {
	exec := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if s.handler != nil && s.handler.forwarder != nil {
			if handled := s.tryForwardTest(w, r); handled {
				return
			}
		}
		s.strict.TestPolicyRules(w, r, params)
	})
	if s.handler != nil && s.handler.idempotency != nil {
		s.handler.idempotency.Middleware(exec).ServeHTTP(w, r)
		return
	}
	exec.ServeHTTP(w, r)
}

func (s *policiesServer) tryForwardTest(w http.ResponseWriter, r *http.Request) bool {
	if r.Body == nil {
		return false
	}
	raw, err := io.ReadAll(io.LimitReader(r.Body, maxTestBodyLen+1))
	if err != nil {
		return false
	}
	r.Body = io.NopCloser(bytes.NewReader(raw))
	if int64(len(raw)) > maxTestBodyLen {
		return false
	}
	var peek gen.PolicyTestInput
	if err := json.Unmarshal(raw, &peek); err != nil {
		return false
	}
	if peek.Forward == nil || !*peek.Forward {
		return false
	}

	acct, principal, authErr := s.handler.authenticateAndAuthorize(r.Context(), AuthzObjPolicy, AuthzActAdmin)
	if authErr != nil {
		httpx.WriteProblem(w, *authErr)
		return true
	}
	devID := ""
	if peek.DeviceId != nil {
		devID = strings.TrimSpace(*peek.DeviceId)
	}
	if devID == "" {
		httpx.WriteProblem(w, *validationProblem(r.Context(), "/device_id", "device_id is required when forward is true"))
		return true
	}
	if len(devID) > 64 {
		httpx.WriteProblem(w, *validationProblem(r.Context(), "/device_id", "device_id exceeds maximum length"))
		return true
	}

	env, err := cel.NewEnv()
	if err != nil {
		s.handler.logOutcome(r.Context(), acct, "test_env_error")
		httpx.WriteProblem(w, *problemObj(r.Context(), http.StatusInternalServerError, httpx.CodeInternal, "Internal Server Error", "failed to initialize CEL environment", ""))
		return true
	}
	if _, _, _, _, prob := validateTestRequest(r.Context(), env, acct, &peek); prob != nil {
		s.handler.logOutcome(r.Context(), acct, "test_validation_failed")
		httpx.WriteProblem(w, *prob)
		return true
	}

	acctCtx := ports.WithAccount(r.Context(), acct)
	if devProb := s.handler.verifyDeviceOwnership(acctCtx, principal, devID, AuthzActAdmin); devProb != nil {
		httpx.WriteProblem(w, *devProb)
		return true
	}

	// Clear forward=true on the forwarded body so the receiving bot evaluates
	// locally rather than attempting a recursive forward.
	fwdBody := raw
	var bodyMap map[string]any
	if err := json.Unmarshal(raw, &bodyMap); err == nil && bodyMap != nil {
		delete(bodyMap, "forward")
		if rewritten, mErr := json.Marshal(bodyMap); mErr == nil {
			fwdBody = rewritten
		}
	}

	fwdReq := r.Clone(acctCtx)
	fwdReq.Body = io.NopCloser(bytes.NewReader(fwdBody))
	fwdReq.ContentLength = int64(len(fwdBody))
	if err := s.handler.forwarder.Forward(w, fwdReq, devID); err != nil {
		if errors.Is(err, ports.ErrBotOffline) {
			s.handler.logOutcome(r.Context(), acct, "test_bot_offline")
			httpx.ErrorContext(w, r.Context(), http.StatusServiceUnavailable, httpx.CodeBotOffline, errors.New("target bot device is offline"))
			return true
		}
		s.handler.logOutcome(r.Context(), acct, "test_forward_error")
		httpx.FromError(w, r, err)
		return true
	}
	s.handler.logOutcome(r.Context(), acct, "test_forwarded")
	return true
}

// strictPolicyAdapter embeds gen.StrictServerInterface so only the three
// policies methods are bound onto gen.NewStrictHandlerWithOptions.
type strictPolicyAdapter struct {
	gen.StrictServerInterface
	h *Handler
}

func (a *strictPolicyAdapter) ListPolicyRules(ctx context.Context, req gen.ListPolicyRulesRequestObject) (gen.ListPolicyRulesResponseObject, error) {
	return a.h.ListPolicyRules(ctx, req)
}

func (a *strictPolicyAdapter) PutPolicyRules(ctx context.Context, req gen.PutPolicyRulesRequestObject) (gen.PutPolicyRulesResponseObject, error) {
	return a.h.PutPolicyRules(ctx, req)
}

func (a *strictPolicyAdapter) TestPolicyRules(ctx context.Context, req gen.TestPolicyRulesRequestObject) (gen.TestPolicyRulesResponseObject, error) {
	return a.h.TestPolicyRules(ctx, req)
}

// WireApp registers the policies Cloud API handlers on hugo-cloud's API App
// from cmd/hugo-cloud/wire.go whenever core.store is registered.
func WireApp(a *cloudapp.App) {
	if a == nil || a.Config.Role != cloudapp.RoleAPI || a.Repos == nil {
		return
	}
	rawStore, ok := a.Repos.Lookup("core.store")
	if !ok {
		return
	}
	store, ok := rawStore.(*corestore.Store)
	if !ok || store == nil || store.DB() == nil {
		return
	}

	appStore, err := approvals.OpenGORM(store.DB(), approvals.WithLogger(a.Logger), approvals.WithClock(a.Clock))
	if err != nil {
		if a.Logger != nil {
			a.Logger.LogAttrs(context.Background(), slog.LevelError, LogEvent,
				slog.String("account_id", ""),
				slog.String("bot_id", ""),
				slog.String("run_id", ""),
				slog.String("outcome", "wire_approvals_store_failed"),
			)
		}
		return
	}

	var (
		devRepo  ports.DeviceRepo[devices.Device]
		commands = a.Commands
	)
	devDialect := devices.DialectPostgres
	if store.Dialect() == corestore.DialectSQLite {
		devDialect = devices.DialectSQLite
	}
	if devStore, devErr := devices.NewStore(store.DB(), devDialect, devices.WithLogger(a.Logger), devices.WithClock(a.Clock)); devErr == nil {
		devRepo = devStore.Devices
		if commands == nil {
			commands = &deviceCommandAdapter{repo: devStore.Commands}
		}
	}

	var authz Authorizer
	skipAuthz := false
	if rawEnf, ok := a.Repos.Lookup("authz.enforcer"); ok {
		if enf, ok := rawEnf.(*authzenforcer.Enforcer); ok && enf != nil {
			authz = enf
			// authzenforcer.WireApp installed authzenforcer.Middleware upstream on
			// a.APIMiddlewares, so HTTP requests are already Casbin-enforced.
			skipAuthz = true
		}
	} else if a.Enforcer != nil {
		authz = a.Enforcer
	}

	h, err := NewHandler(Config{
		Rules:           appStore.PolicyRules(),
		Tx:              appStore,
		Commands:        commands,
		Devices:         devRepo,
		Forwarder:       a.Forwarder,
		Authorizer:      authz,
		Auditor:         appStore.AuditChain(),
		RefusalAuditor:  authzenforcer.NewAuditChainAdapter(appStore.AuditChain()),
		Bus:             a.Bus,
		IdempotencyRepo: a.Repos.Idempotency,
		Clock:           a.Clock,
		Logger:          a.Logger,
		SkipAuthzCheck:  skipAuthz,
	})
	if err != nil {
		if a.Logger != nil {
			a.Logger.LogAttrs(context.Background(), slog.LevelError, LogEvent,
				slog.String("account_id", ""),
				slog.String("bot_id", ""),
				slog.String("run_id", ""),
				slog.String("outcome", "wire_handler_failed"),
			)
		}
		return
	}

	a.Repos.Register("policy_rules", appStore.PolicyRules())
	srv := newPoliciesServer(a.Server, h, a)
	if a.Server != nil {
		srv.resolve()
	} else {
		a.APIMiddlewares = append(a.APIMiddlewares, srv.resolveMiddleware)
	}
	a.Server = srv
}

type deviceCommandAdapter struct {
	repo *devices.CommandRepo
}

func (a *deviceCommandAdapter) Enqueue(ctx context.Context, deviceID, cmdType string, payload json.RawMessage) (ports.Command, error) {
	if a == nil || a.repo == nil {
		return ports.Command{}, fmt.Errorf("%w: command repository unavailable", ports.ErrInvalidInput)
	}
	cmd, err := a.repo.Enqueue(ctx, deviceID, cmdType, devices.JSONB(payload))
	if err != nil {
		return ports.Command{}, err
	}
	var result json.RawMessage
	if cmd.Result != nil {
		result = json.RawMessage(*cmd.Result)
	}
	return ports.Command{
		DeviceID:  cmd.DeviceID,
		CSeq:      cmd.CSeq,
		AccountID: cmd.AccountID,
		Type:      cmd.Type,
		Payload:   json.RawMessage(cmd.Payload),
		Status:    ports.CommandStatus(cmd.Status),
		Result:    result,
		CreatedAt: cmd.CreatedAt,
	}, nil
}

// --- Internal helpers ---

var errRollbackSentinel = errors.New("policies: rollback transaction")

func (h *Handler) authenticateAndAuthorize(ctx context.Context, obj, act string) (string, authzenforcer.Principal, *httpx.Problem) {
	principal, hasPrincipal := authzenforcer.PrincipalFromContext(ctx)
	acct, err := ports.RequireAccount(ctx)
	if err != nil {
		if hasPrincipal && strings.TrimSpace(principal.AccountID) != "" {
			acct = strings.TrimSpace(principal.AccountID)
		} else {
			return "", authzenforcer.Principal{}, problemObj(ctx, http.StatusUnauthorized, httpx.CodeInvalidCredentials, "Unauthorized", "authentication required", "")
		}
	}

	if hasPrincipal && strings.TrimSpace(principal.AccountID) != "" && strings.TrimSpace(principal.AccountID) != acct {
		h.recordCrossTenantRefusal(ctx, principal, obj, act)
		return "", principal, problemObj(ctx, http.StatusNotFound, httpx.CodeNotFound, "Not Found", "resource not found", "")
	}

	if h.authorizer != nil && !h.skipAuthzCheck {
		if !hasPrincipal {
			return "", authzenforcer.Principal{}, problemObj(ctx, http.StatusUnauthorized, httpx.CodeInvalidCredentials, "Unauthorized", "authentication required", "")
		}
		dom := principal.Domain()
		if dom == "" {
			dom = "acct:" + acct
		}
		allowed, err := h.authorizer.Enforce(ctx, principal.Subject, dom, obj, act)
		if err != nil {
			h.logOutcome(ctx, acct, "authz_error")
			return "", principal, problemObj(ctx, http.StatusInternalServerError, httpx.CodeInternal, "Internal Server Error", "authorization check failed", "")
		}
		if !allowed {
			h.recordForbiddenRefusal(ctx, principal, obj, act)
			h.logOutcome(ctx, acct, "forbidden")
			return "", principal, problemObj(ctx, http.StatusForbidden, httpx.CodeForbidden, "Forbidden", "forbidden", "")
		}
	}

	return acct, principal, nil
}

func (h *Handler) upsertRule(
	ctx context.Context,
	acct string,
	principal authzenforcer.Principal,
	in validatedRuleInput,
	now time.Time,
) (approvals.PolicyRule, int64, *httpx.Problem, error) {
	model := approvals.PolicyRule{
		ID:                in.id,
		AccountID:         acct,
		Scope:             string(in.scope),
		RuleID:            in.ruleID,
		WhenCEL:           in.whenCEL,
		Then:              in.then,
		Reason:            in.reason,
		GrantedOnKindCard: in.grantedOnKindCard,
	}

	if model.ID == "" {
		if in.hasBaseVersion && in.baseVersion > 0 {
			return approvals.PolicyRule{}, 0, validationProblem(ctx, in.pointerPrefix+"/id", "id is required when base_version > 0"), nil
		}
		newID, err := approvals.NewULID(now)
		if err != nil {
			return approvals.PolicyRule{}, 0, nil, err
		}
		model.ID = newID
		model.Version = 1
		if err := h.rules.PutIfVersion(ctx, model, 0); err != nil {
			if errors.Is(err, ports.ErrConflict) {
				return approvals.PolicyRule{}, 0, problemObj(ctx, http.StatusConflict, httpx.CodeConflict, "Conflict", "policy rule version conflict", in.pointerPrefix+"/base_version"), nil
			}
			return approvals.PolicyRule{}, 0, nil, err
		}
		return model, 0, nil, nil
	}

	existing, err := h.rules.Get(ctx, model.ID)
	if err != nil && !errors.Is(err, ports.ErrNotFound) {
		return approvals.PolicyRule{}, 0, nil, err
	}

	if errors.Is(err, ports.ErrNotFound) {
		// If caller expected an existing row (base_version > 0) and it is missing
		// in their account (including when owned by another tenant), return 404
		// with zero existence leak.
		if in.hasBaseVersion && in.baseVersion > 0 {
			h.recordCrossTenantRefusal(ctx, principal, AuthzObjPolicy, AuthzActAdmin)
			return approvals.PolicyRule{}, 0, problemObj(ctx, http.StatusNotFound, httpx.CodeNotFound, "Not Found", "resource not found", ""), nil
		}
		model.Version = 1
		if putErr := h.rules.PutIfVersion(ctx, model, 0); putErr != nil {
			if errors.Is(putErr, ports.ErrConflict) {
				// Re-check whether the row is visible in our tenant. If still not
				// found, another tenant owns this ULID -> return 404 (never leak 409).
				if _, reErr := h.rules.Get(ctx, model.ID); errors.Is(reErr, ports.ErrNotFound) {
					h.recordCrossTenantRefusal(ctx, principal, AuthzObjPolicy, AuthzActAdmin)
					return approvals.PolicyRule{}, 0, problemObj(ctx, http.StatusNotFound, httpx.CodeNotFound, "Not Found", "resource not found", ""), nil
				}
				return approvals.PolicyRule{}, 0, problemObj(ctx, http.StatusConflict, httpx.CodeConflict, "Conflict", "policy rule already exists", in.pointerPrefix+"/base_version"), nil
			}
			return approvals.PolicyRule{}, 0, nil, putErr
		}
		return model, 0, nil, nil
	}

	// Row exists in caller's own tenant account.
	baseVer := existing.Version
	if in.hasBaseVersion {
		baseVer = in.baseVersion
	}
	model.Version = baseVer + 1
	if putErr := h.rules.PutIfVersion(ctx, model, baseVer); putErr != nil {
		if errors.Is(putErr, ports.ErrConflict) {
			return approvals.PolicyRule{}, 0, problemObj(ctx, http.StatusConflict, httpx.CodeConflict, "Conflict", "policy rule version conflict", in.pointerPrefix+"/base_version"), nil
		}
		return approvals.PolicyRule{}, 0, nil, putErr
	}
	return model, baseVer, nil, nil
}

func (h *Handler) resolveTargetDevices(
	ctx context.Context,
	principal authzenforcer.Principal,
	explicitDeviceID string,
	act string,
) ([]string, *httpx.Problem) {
	if explicitDeviceID != "" {
		if prob := h.verifyDeviceOwnership(ctx, principal, explicitDeviceID, act); prob != nil {
			return nil, prob
		}
		return []string{explicitDeviceID}, nil
	}
	if h.devices == nil || h.commands == nil {
		return nil, nil
	}

	var out []string
	cursor := ""
	for range 100 {
		page, err := h.devices.List(ctx, ports.ListOpts{Cursor: cursor, Limit: ports.MaxPageLimit})
		if err != nil {
			return nil, problemObj(ctx, http.StatusInternalServerError, httpx.CodeInternal, "Internal Server Error", "failed to resolve paired devices", "")
		}
		for _, d := range page.Items {
			if d.RevokedAt != nil {
				continue
			}
			if id := strings.TrimSpace(d.ID); id != "" {
				out = append(out, id)
			}
		}
		if page.NextCursor == "" || page.NextCursor == cursor {
			break
		}
		cursor = page.NextCursor
	}
	return out, nil
}

func (h *Handler) verifyDeviceOwnership(
	ctx context.Context,
	principal authzenforcer.Principal,
	deviceID string,
	act string,
) *httpx.Problem {
	if h.devices == nil {
		return nil
	}
	dev, err := h.devices.Get(ctx, deviceID)
	if err != nil {
		if errors.Is(err, ports.ErrNotFound) {
			h.recordCrossTenantRefusal(ctx, principal, AuthzObjPolicy, act)
			return problemObj(ctx, http.StatusNotFound, httpx.CodeNotFound, "Not Found", "resource not found", "")
		}
		return problemObj(ctx, http.StatusInternalServerError, httpx.CodeInternal, "Internal Server Error", "failed to verify target device", "")
	}
	if dev.RevokedAt != nil {
		return problemObj(ctx, http.StatusConflict, httpx.CodeConflict, "Conflict", "target device is revoked", "/device_id")
	}
	return nil
}

func (h *Handler) listAllAccountRules(ctx context.Context) ([]approvals.PolicyRule, error) {
	var all []approvals.PolicyRule
	cursor := ""
	for range cel.MaxRepoPages {
		page, err := h.rules.List(ctx, ports.ListOpts{Cursor: cursor, Limit: ports.MaxPageLimit})
		if err != nil {
			return nil, err
		}
		all = append(all, page.Items...)
		if page.NextCursor == "" || page.NextCursor == cursor {
			break
		}
		cursor = page.NextCursor
	}
	return all, nil
}

func (h *Handler) recordCrossTenantRefusal(ctx context.Context, principal authzenforcer.Principal, obj, act string) {
	if h.refusalAuditor == nil || strings.TrimSpace(principal.AccountID) == "" {
		return
	}
	_ = h.refusalAuditor.RecordAuthzRefusal(ctx, authzenforcer.RefusalAuditEvent{
		At:        h.clock.Now().UTC(),
		AccountID: principal.AccountID,
		Actor:     actorLabel(principal),
		Obj:       obj,
		Act:       act,
		Target:    obj,
		Outcome:   "deny",
		Reason:    "cross_tenant",
		Status:    http.StatusNotFound,
	})
}

func (h *Handler) recordForbiddenRefusal(ctx context.Context, principal authzenforcer.Principal, obj, act string) {
	if h.refusalAuditor == nil || strings.TrimSpace(principal.AccountID) == "" {
		return
	}
	_ = h.refusalAuditor.RecordAuthzRefusal(ctx, authzenforcer.RefusalAuditEvent{
		At:        h.clock.Now().UTC(),
		AccountID: principal.AccountID,
		Actor:     actorLabel(principal),
		Obj:       obj,
		Act:       act,
		Target:    obj,
		Outcome:   "deny",
		Reason:    "forbidden",
		Status:    http.StatusForbidden,
	})
}

func (h *Handler) logOutcome(ctx context.Context, accountID, outcome string) {
	if h == nil || h.logger == nil {
		return
	}
	h.logger.LogAttrs(ctx, slog.LevelInfo, LogEvent,
		slog.String("account_id", accountID),
		slog.String("bot_id", ""),
		slog.String("run_id", ""),
		slog.String("outcome", outcome),
	)
}

func validatePutRequest(
	ctx context.Context,
	celEnv *celgo.Env,
	body *gen.PolicyRulesPutInput,
) ([]validatedRuleInput, []string, string, *httpx.Problem) {
	if celEnv == nil {
		var err error
		celEnv, err = cel.NewEnv()
		if err != nil {
			return nil, nil, "", problemObj(ctx, http.StatusInternalServerError, httpx.CodeInternal, "Internal Server Error", "failed to initialize CEL environment", "")
		}
	}

	targetDeviceID := ""
	if body.DeviceId != nil {
		targetDeviceID = strings.TrimSpace(*body.DeviceId)
		if targetDeviceID != "" && len(targetDeviceID) > 64 {
			return nil, nil, "", validationProblem(ctx, "/device_id", "device_id exceeds maximum length")
		}
	}

	var deleteIDs []string
	if body.DeleteIds != nil {
		if len(*body.DeleteIds) > maxDeleteIDs {
			return nil, nil, "", validationProblem(ctx, "/delete_ids", fmt.Sprintf("delete_ids exceeds maximum of %d entries", maxDeleteIDs))
		}
		seenDel := make(map[string]struct{}, len(*body.DeleteIds))
		for i, rawID := range *body.DeleteIds {
			id := strings.TrimSpace(rawID)
			if !ulidPattern.MatchString(id) {
				return nil, nil, "", validationProblem(ctx, fmt.Sprintf("/delete_ids/%d", i), "delete id must be a 26-character Crockford Base32 ULID")
			}
			if _, dup := seenDel[id]; !dup {
				seenDel[id] = struct{}{}
				deleteIDs = append(deleteIDs, id)
			}
		}
	}

	hasSingleFields := body.Id != nil || body.Scope != nil || body.RuleId != nil ||
		body.WhenCel != nil || body.Then != nil || body.Reason != nil ||
		body.GrantedOnKindCard != nil || body.BaseVersion != nil || body.Version != nil

	if body.Rules != nil {
		if hasSingleFields {
			return nil, nil, "", validationProblem(ctx, "/rules", "cannot specify both rules array and top-level rule fields")
		}
		if len(*body.Rules) > maxBatchRules {
			return nil, nil, "", validationProblem(ctx, "/rules", fmt.Sprintf("rules exceeds maximum of %d entries", maxBatchRules))
		}
		if len(*body.Rules) == 0 && len(deleteIDs) == 0 {
			return nil, nil, "", validationProblem(ctx, "/rules", "rules must contain at least one policy rule")
		}
		validated := make([]validatedRuleInput, 0, len(*body.Rules))
		seenKey := make(map[string]struct{}, len(*body.Rules))
		upsertedIDs := make(map[string]struct{}, len(*body.Rules))
		for i, r := range *body.Rules {
			prefix := fmt.Sprintf("/rules/%d", i)
			v, prob := validateRuleInput(ctx, celEnv, r, prefix)
			if prob != nil {
				return nil, nil, "", prob
			}
			key := string(v.scope) + "\x00" + v.ruleID
			if _, dup := seenKey[key]; dup {
				return nil, nil, "", validationProblem(ctx, prefix+"/rule_id", "duplicate rule_id within the same scope")
			}
			seenKey[key] = struct{}{}
			if v.id != "" {
				upsertedIDs[v.id] = struct{}{}
			}
			validated = append(validated, v)
		}
		for i, delID := range deleteIDs {
			if _, clash := upsertedIDs[delID]; clash {
				return nil, nil, "", validationProblem(ctx, fmt.Sprintf("/delete_ids/%d", i), "id cannot appear in both rules and delete_ids")
			}
		}
		return validated, deleteIDs, targetDeviceID, nil
	}

	if hasSingleFields {
		single := gen.PolicyRuleInput{
			Id:                body.Id,
			Scope:             body.Scope,
			RuleId:            body.RuleId,
			WhenCel:           body.WhenCel,
			Then:              body.Then,
			Reason:            body.Reason,
			GrantedOnKindCard: body.GrantedOnKindCard,
			BaseVersion:       body.BaseVersion,
			Version:           body.Version,
		}
		v, prob := validateRuleInput(ctx, celEnv, single, "")
		if prob != nil {
			return nil, nil, "", prob
		}
		if v.id != "" {
			for i, delID := range deleteIDs {
				if delID == v.id {
					return nil, nil, "", validationProblem(ctx, fmt.Sprintf("/delete_ids/%d", i), "id cannot be both upserted and deleted in the same request")
				}
			}
		}
		return []validatedRuleInput{v}, deleteIDs, targetDeviceID, nil
	}

	if len(deleteIDs) > 0 {
		return nil, deleteIDs, targetDeviceID, nil
	}

	return nil, nil, "", validationProblem(ctx, "/rules", "at least one policy rule or delete_ids entry is required")
}

func validateRuleInput(
	ctx context.Context,
	env *celgo.Env,
	in gen.PolicyRuleInput,
	prefix string,
) (validatedRuleInput, *httpx.Problem) {
	if env == nil {
		var err error
		env, err = cel.NewEnv()
		if err != nil {
			return validatedRuleInput{}, problemObj(ctx, http.StatusInternalServerError, httpx.CodeInternal, "Internal Server Error", "failed to initialize CEL environment", "")
		}
	}

	var out validatedRuleInput
	out.pointerPrefix = prefix

	if in.Id != nil && strings.TrimSpace(*in.Id) != "" {
		id := strings.TrimSpace(*in.Id)
		if !ulidPattern.MatchString(id) {
			return validatedRuleInput{}, validationProblem(ctx, prefix+"/id", "id must be a 26-character Crockford Base32 ULID")
		}
		out.id = id
	}

	if in.Scope == nil || strings.TrimSpace(*in.Scope) == "" {
		return validatedRuleInput{}, validationProblem(ctx, prefix+"/scope", "scope is required")
	}
	sc, err := cel.CanonicalizeScope(*in.Scope)
	if err != nil {
		return validatedRuleInput{}, validationProblem(ctx, prefix+"/scope", "scope must be one of org, user, conversation, plugin, or default")
	}
	out.scope = sc

	if in.RuleId == nil || strings.TrimSpace(*in.RuleId) == "" {
		return validatedRuleInput{}, validationProblem(ctx, prefix+"/rule_id", "rule_id is required")
	}
	ruleID := strings.TrimSpace(*in.RuleId)
	if len(ruleID) > maxRuleIDLen {
		return validatedRuleInput{}, validationProblem(ctx, prefix+"/rule_id", fmt.Sprintf("rule_id must not exceed %d characters", maxRuleIDLen))
	}
	if strings.ContainsAny(ruleID, " \t\r\n") {
		return validatedRuleInput{}, validationProblem(ctx, prefix+"/rule_id", "rule_id must not contain whitespace")
	}
	out.ruleID = ruleID

	if in.WhenCel == nil || strings.TrimSpace(*in.WhenCel) == "" {
		return validatedRuleInput{}, validationProblem(ctx, prefix+"/when_cel", "when_cel expression is required")
	}
	whenCEL := strings.TrimSpace(*in.WhenCel)
	if len(whenCEL) > maxWhenCELLen {
		return validatedRuleInput{}, validationProblem(ctx, prefix+"/when_cel", fmt.Sprintf("when_cel exceeds maximum length of %d bytes", maxWhenCELLen))
	}
	if _, err := cel.CompileExpression(env, whenCEL); err != nil {
		return validatedRuleInput{}, validationProblem(ctx, prefix+"/when_cel", sanitizeCELError(err))
	}
	out.whenCEL = whenCEL

	if in.Then == nil || strings.TrimSpace(*in.Then) == "" {
		return validatedRuleInput{}, validationProblem(ctx, prefix+"/then", "then outcome is required")
	}
	rawThen := strings.ToLower(strings.TrimSpace(*in.Then))
	if _, err := cel.ParseOutcome(rawThen); err != nil {
		return validatedRuleInput{}, validationProblem(ctx, prefix+"/then", "then must be one of allow, ask, block, or deny")
	}
	out.then = rawThen

	if in.Reason != nil {
		reason := strings.TrimSpace(*in.Reason)
		if len(reason) > maxReasonLen {
			return validatedRuleInput{}, validationProblem(ctx, prefix+"/reason", fmt.Sprintf("reason must not exceed %d characters", maxReasonLen))
		}
		if reason != "" {
			out.reason = &reason
		}
	}

	if in.GrantedOnKindCard != nil {
		out.grantedOnKindCard = *in.GrantedOnKindCard
	}
	if out.scope == cel.ScopePlugin && out.grantedOnKindCard {
		return validatedRuleInput{}, validationProblem(ctx, prefix+"/granted_on_kind_card", "plugin-scoped rules cannot set granted_on_kind_card")
	}

	if in.BaseVersion != nil {
		if *in.BaseVersion < 0 {
			return validatedRuleInput{}, validationProblem(ctx, prefix+"/base_version", "base_version must be >= 0")
		}
		out.hasBaseVersion = true
		out.baseVersion = *in.BaseVersion
	} else if in.Version != nil {
		if *in.Version < 0 {
			return validatedRuleInput{}, validationProblem(ctx, prefix+"/version", "version must be >= 0")
		}
		out.hasBaseVersion = true
		out.baseVersion = *in.Version
	}

	return out, nil
}

func validateTestRequest(
	ctx context.Context,
	celEnv *celgo.Env,
	acct string,
	body *gen.PolicyTestInput,
) (ports.PolicyRequest, ports.PolicyMode, []cel.RuleSpec, map[string][]gen.PolicyRule, *httpx.Problem) {
	if body.Action == nil {
		return ports.PolicyRequest{}, "", nil, nil, validationProblem(ctx, "/action", "action is required")
	}
	act := body.Action

	var kind ports.ActionKind
	if act.Kind != nil && strings.TrimSpace(*act.Kind) != "" {
		parsed, ok := parseActionKind(*act.Kind)
		if !ok {
			return ports.PolicyRequest{}, "", nil, nil, validationProblem(ctx, "/action/kind", "unsupported action kind")
		}
		kind = parsed
	}

	toolName := ""
	if act.Tool != nil {
		toolName = strings.TrimSpace(*act.Tool)
	}
	if toolName == "" && kind == "" {
		return ports.PolicyRequest{}, "", nil, nil, validationProblem(ctx, "/action/tool", "at least one of action.tool or action.kind is required")
	}

	origin := "person"
	if act.Origin != nil && strings.TrimSpace(*act.Origin) != "" {
		o := strings.ToLower(strings.TrimSpace(*act.Origin))
		switch o {
		case "person", "routine", "delegation", "webhook", "email", "bot", "api", "other":
			origin = o
		default:
			return ports.PolicyRequest{}, "", nil, nil, validationProblem(ctx, "/action/origin", "unsupported action origin")
		}
	}

	var amountUSD float64
	if act.AmountUsd != nil {
		if math.IsNaN(*act.AmountUsd) || math.IsInf(*act.AmountUsd, 0) || *act.AmountUsd < 0 {
			return ports.PolicyRequest{}, "", nil, nil, validationProblem(ctx, "/action/amount_usd", "amount_usd must be a non-negative finite number")
		}
		amountUSD = *act.AmountUsd
	}

	mode := ports.PolicyModeAsk
	if body.Mode != nil && strings.TrimSpace(*body.Mode) != "" {
		switch strings.ToLower(strings.TrimSpace(*body.Mode)) {
		case string(ports.PolicyModeAsk):
			mode = ports.PolicyModeAsk
		case string(ports.PolicyModeAuto):
			mode = ports.PolicyModeAuto
		case string(ports.PolicyModeFull):
			mode = ports.PolicyModeFull
		default:
			return ports.PolicyRequest{}, "", nil, nil, validationProblem(ctx, "/mode", "mode must be one of ask, auto, or full")
		}
	}

	var rawArgs json.RawMessage
	if act.Args != nil {
		b, err := json.Marshal(*act.Args)
		if err != nil {
			return ports.PolicyRequest{}, "", nil, nil, validationProblem(ctx, "/action/args", "invalid action arguments")
		}
		rawArgs = b
	}

	meta := make(map[string]string)
	if act.BrowserBackend != nil && strings.TrimSpace(*act.BrowserBackend) != "" {
		meta["browser_backend"] = strings.TrimSpace(*act.BrowserBackend)
	}
	if act.BrowserTier != nil && strings.TrimSpace(*act.BrowserTier) != "" {
		meta["browser_tier"] = strings.TrimSpace(*act.BrowserTier)
	}
	if act.RoutingMode != nil && strings.TrimSpace(*act.RoutingMode) != "" {
		meta["routing_mode"] = strings.TrimSpace(*act.RoutingMode)
	}

	policyReq := ports.PolicyRequest{
		AccountID: acct,
		Origin:    origin,
		Mode:      mode,
		Kind:      kind,
		AmountUSD: amountUSD,
		Call: ports.ToolCall{
			Name:      toolName,
			Arguments: rawArgs,
		},
		Metadata: meta,
	}
	if act.Bot != nil {
		policyReq.BotID = strings.TrimSpace(*act.Bot)
	}
	if act.Site != nil {
		policyReq.Site = strings.TrimSpace(*act.Site)
	}
	if act.Target != nil {
		policyReq.Target = strings.TrimSpace(*act.Target)
	}
	if act.Recipients != nil {
		policyReq.Recipients = slices.Clone(*act.Recipients)
	}
	if act.Tainted != nil {
		policyReq.Tainted = *act.Tainted
	}

	var (
		candidateSpecs []cel.RuleSpec
		byRuleID       = make(map[string][]gen.PolicyRule)
	)
	if body.Rules != nil {
		if len(*body.Rules) > maxBatchRules {
			return ports.PolicyRequest{}, "", nil, nil, validationProblem(ctx, "/rules", fmt.Sprintf("rules exceeds maximum of %d entries", maxBatchRules))
		}
		seenKey := make(map[string]struct{}, len(*body.Rules))
		candidateSpecs = make([]cel.RuleSpec, 0, len(*body.Rules))
		for i, r := range *body.Rules {
			prefix := fmt.Sprintf("/rules/%d", i)
			v, prob := validateRuleInput(ctx, celEnv, r, prefix)
			if prob != nil {
				return ports.PolicyRequest{}, "", nil, nil, prob
			}
			key := string(v.scope) + "\x00" + v.ruleID
			if _, dup := seenKey[key]; dup {
				return ports.PolicyRequest{}, "", nil, nil, validationProblem(ctx, prefix+"/rule_id", "duplicate rule_id within the same scope")
			}
			seenKey[key] = struct{}{}
			outcome, _ := cel.ParseOutcome(v.then)
			reason := ""
			if v.reason != nil {
				reason = *v.reason
			}
			candidateSpecs = append(candidateSpecs, cel.RuleSpec{
				ID:                v.ruleID,
				RecordID:          v.id,
				Scope:             v.scope,
				RawScope:          string(v.scope),
				When:              v.whenCEL,
				Then:              outcome,
				RawThen:           v.then,
				Reason:            reason,
				GrantedOnKindCard: v.grantedOnKindCard,
				Version:           v.baseVersion,
				Source:            "candidate",
			})
			gr := gen.PolicyRule{
				Scope:             strPtr(string(v.scope)),
				RuleId:            strPtr(v.ruleID),
				WhenCel:           strPtr(v.whenCEL),
				Then:              strPtr(v.then),
				GrantedOnKindCard: boolPtr(v.grantedOnKindCard),
			}
			if v.id != "" {
				gr.Id = strPtr(v.id)
			}
			if v.reason != nil {
				gr.Reason = strPtr(*v.reason)
			}
			if v.hasBaseVersion {
				ver := v.baseVersion
				gr.Version = &ver
			}
			byRuleID[v.ruleID] = append(byRuleID[v.ruleID], gr)
		}
	}

	return policyReq, mode, candidateSpecs, byRuleID, nil
}

func selectMatchedRule(candidates []gen.PolicyRule, outcome ports.PolicyOutcome, reason string) (gen.PolicyRule, bool) {
	if len(candidates) == 0 {
		return gen.PolicyRule{}, false
	}
	if len(candidates) == 1 {
		return candidates[0], true
	}
	scopeRank := func(s *string) int {
		if s == nil {
			return 99
		}
		switch *s {
		case string(cel.ScopeOrg):
			return 0
		case string(cel.ScopeUser):
			return 1
		case string(cel.ScopeConversation):
			return 2
		case string(cel.ScopePlugin):
			return 3
		case string(cel.ScopeDefault):
			return 4
		default:
			return 99
		}
	}
	bestIdx := -1
	bestScore := -1
	bestRank := 100
	for i, c := range candidates {
		score := 0
		if c.Then != nil {
			if parsed, err := cel.ParseOutcome(*c.Then); err == nil && parsed == outcome {
				score += 2
			}
		}
		if reason != "" && c.Reason != nil && *c.Reason == reason {
			score += 1
		}
		rank := scopeRank(c.Scope)
		if score > bestScore || (score == bestScore && rank < bestRank) {
			bestIdx = i
			bestScore = score
			bestRank = rank
		}
	}
	if bestIdx >= 0 {
		return candidates[bestIdx], true
	}
	return candidates[0], true
}

func parseActionKind(raw string) (ports.ActionKind, bool) {
	switch ports.ActionKind(strings.ToLower(strings.TrimSpace(raw))) {
	case ports.ActionKindRead,
		ports.ActionKindChange,
		ports.ActionKindSend,
		ports.ActionKindPublish,
		ports.ActionKindDelete,
		ports.ActionKindShare,
		ports.ActionKindPay,
		ports.ActionKindCredentialChange,
		ports.ActionKindAccountSetting,
		ports.ActionKindExec:
		return ports.ActionKind(strings.ToLower(strings.TrimSpace(raw))), true
	default:
		return "", false
	}
}

func sanitizeCELError(err error) string {
	if err == nil {
		return "invalid CEL expression"
	}
	msg := strings.TrimSpace(err.Error())
	if len(msg) > 256 {
		msg = msg[:256]
	}
	return "invalid CEL expression: " + msg
}

func toGenPolicyRule(r approvals.PolicyRule) gen.PolicyRule {
	id := r.ID
	scope := r.Scope
	ruleID := r.RuleID
	whenCEL := r.WhenCEL
	then := r.Then
	granted := r.GrantedOnKindCard
	ver := r.Version
	out := gen.PolicyRule{
		Id:                &id,
		Scope:             &scope,
		RuleId:            &ruleID,
		WhenCel:           &whenCEL,
		Then:              &then,
		GrantedOnKindCard: &granted,
		Version:           &ver,
	}
	if r.Reason != nil && *r.Reason != "" {
		reason := *r.Reason
		out.Reason = &reason
	}
	return out
}

func formatCommandID(cmd ports.Command) string {
	if cmd.DeviceID == "" {
		return strconv.FormatInt(cmd.CSeq, 10)
	}
	return fmt.Sprintf("%s:%d", cmd.DeviceID, cmd.CSeq)
}

func actorLabel(principal authzenforcer.Principal) string {
	if sub := strings.TrimSpace(principal.Subject); sub != "" {
		return sub
	}
	if uid := strings.TrimSpace(principal.UserID); uid != "" {
		return "user:" + uid
	}
	return "system"
}

func problemObj(ctx context.Context, status int, code, title, detail, pointer string) *httpx.Problem {
	return &httpx.Problem{
		Type:    httpx.DefaultProblemType,
		Title:   title,
		Status:  status,
		Code:    code,
		Detail:  detail,
		Pointer: pointer,
		TraceID: httpx.TraceIDFromContext(ctx),
	}
}

func validationProblem(ctx context.Context, pointer, detail string) *httpx.Problem {
	return problemObj(ctx, http.StatusUnprocessableEntity, httpx.CodeValidationFailed, "Unprocessable Entity", detail, pointer)
}

func toGenProblem(p *httpx.Problem) gen.Problem {
	out := gen.Problem{
		Type:   p.Type,
		Title:  p.Title,
		Status: p.Status,
		Code:   p.Code,
	}
	if out.Type == "" {
		out.Type = httpx.DefaultProblemType
	}
	if p.Detail != "" {
		d := p.Detail
		out.Detail = &d
	}
	if p.Pointer != "" {
		ptr := p.Pointer
		out.Pointer = &ptr
	}
	if p.TraceID != "" {
		tid := p.TraceID
		out.TraceId = &tid
	}
	return out
}

func listProblemResponse(p *httpx.Problem) gen.ListPolicyRulesResponseObject {
	gp := toGenProblem(p)
	switch p.Status {
	case http.StatusBadRequest:
		return gen.ListPolicyRules400ApplicationProblemPlusJSONResponse{BadRequestApplicationProblemPlusJSONResponse: gen.BadRequestApplicationProblemPlusJSONResponse(gp)}
	case http.StatusUnauthorized:
		return gen.ListPolicyRules401ApplicationProblemPlusJSONResponse{UnauthorizedApplicationProblemPlusJSONResponse: gen.UnauthorizedApplicationProblemPlusJSONResponse(gp)}
	case http.StatusForbidden:
		return gen.ListPolicyRules403ApplicationProblemPlusJSONResponse{ForbiddenApplicationProblemPlusJSONResponse: gen.ForbiddenApplicationProblemPlusJSONResponse(gp)}
	case http.StatusNotFound:
		return gen.ListPolicyRules404ApplicationProblemPlusJSONResponse{NotFoundApplicationProblemPlusJSONResponse: gen.NotFoundApplicationProblemPlusJSONResponse(gp)}
	case http.StatusConflict:
		return gen.ListPolicyRules409ApplicationProblemPlusJSONResponse{ConflictApplicationProblemPlusJSONResponse: gen.ConflictApplicationProblemPlusJSONResponse(gp)}
	case http.StatusUnprocessableEntity:
		return gen.ListPolicyRules422ApplicationProblemPlusJSONResponse{ValidationApplicationProblemPlusJSONResponse: gen.ValidationApplicationProblemPlusJSONResponse(gp)}
	case http.StatusServiceUnavailable:
		return gen.ListPolicyRules503ApplicationProblemPlusJSONResponse{UnavailableApplicationProblemPlusJSONResponse: gen.UnavailableApplicationProblemPlusJSONResponse(gp)}
	default:
		return gen.ListPolicyRules500ApplicationProblemPlusJSONResponse{InternalApplicationProblemPlusJSONResponse: gen.InternalApplicationProblemPlusJSONResponse(gp)}
	}
}

func putProblemResponse(p *httpx.Problem) gen.PutPolicyRulesResponseObject {
	gp := toGenProblem(p)
	switch p.Status {
	case http.StatusBadRequest:
		return gen.PutPolicyRules400ApplicationProblemPlusJSONResponse{BadRequestApplicationProblemPlusJSONResponse: gen.BadRequestApplicationProblemPlusJSONResponse(gp)}
	case http.StatusUnauthorized:
		return gen.PutPolicyRules401ApplicationProblemPlusJSONResponse{UnauthorizedApplicationProblemPlusJSONResponse: gen.UnauthorizedApplicationProblemPlusJSONResponse(gp)}
	case http.StatusForbidden:
		return gen.PutPolicyRules403ApplicationProblemPlusJSONResponse{ForbiddenApplicationProblemPlusJSONResponse: gen.ForbiddenApplicationProblemPlusJSONResponse(gp)}
	case http.StatusNotFound:
		return gen.PutPolicyRules404ApplicationProblemPlusJSONResponse{NotFoundApplicationProblemPlusJSONResponse: gen.NotFoundApplicationProblemPlusJSONResponse(gp)}
	case http.StatusConflict:
		return gen.PutPolicyRules409ApplicationProblemPlusJSONResponse{ConflictApplicationProblemPlusJSONResponse: gen.ConflictApplicationProblemPlusJSONResponse(gp)}
	case http.StatusUnprocessableEntity:
		return gen.PutPolicyRules422ApplicationProblemPlusJSONResponse{ValidationApplicationProblemPlusJSONResponse: gen.ValidationApplicationProblemPlusJSONResponse(gp)}
	case http.StatusServiceUnavailable:
		return gen.PutPolicyRules503ApplicationProblemPlusJSONResponse{UnavailableApplicationProblemPlusJSONResponse: gen.UnavailableApplicationProblemPlusJSONResponse(gp)}
	default:
		return gen.PutPolicyRules500ApplicationProblemPlusJSONResponse{InternalApplicationProblemPlusJSONResponse: gen.InternalApplicationProblemPlusJSONResponse(gp)}
	}
}

func testProblemResponse(p *httpx.Problem) gen.TestPolicyRulesResponseObject {
	gp := toGenProblem(p)
	switch p.Status {
	case http.StatusBadRequest:
		return gen.TestPolicyRules400ApplicationProblemPlusJSONResponse{BadRequestApplicationProblemPlusJSONResponse: gen.BadRequestApplicationProblemPlusJSONResponse(gp)}
	case http.StatusUnauthorized:
		return gen.TestPolicyRules401ApplicationProblemPlusJSONResponse{UnauthorizedApplicationProblemPlusJSONResponse: gen.UnauthorizedApplicationProblemPlusJSONResponse(gp)}
	case http.StatusForbidden:
		return gen.TestPolicyRules403ApplicationProblemPlusJSONResponse{ForbiddenApplicationProblemPlusJSONResponse: gen.ForbiddenApplicationProblemPlusJSONResponse(gp)}
	case http.StatusNotFound:
		return gen.TestPolicyRules404ApplicationProblemPlusJSONResponse{NotFoundApplicationProblemPlusJSONResponse: gen.NotFoundApplicationProblemPlusJSONResponse(gp)}
	case http.StatusConflict:
		return gen.TestPolicyRules409ApplicationProblemPlusJSONResponse{ConflictApplicationProblemPlusJSONResponse: gen.ConflictApplicationProblemPlusJSONResponse(gp)}
	case http.StatusUnprocessableEntity:
		return gen.TestPolicyRules422ApplicationProblemPlusJSONResponse{ValidationApplicationProblemPlusJSONResponse: gen.ValidationApplicationProblemPlusJSONResponse(gp)}
	case http.StatusServiceUnavailable:
		return gen.TestPolicyRules503ApplicationProblemPlusJSONResponse{UnavailableApplicationProblemPlusJSONResponse: gen.UnavailableApplicationProblemPlusJSONResponse(gp)}
	default:
		return gen.TestPolicyRules500ApplicationProblemPlusJSONResponse{InternalApplicationProblemPlusJSONResponse: gen.InternalApplicationProblemPlusJSONResponse(gp)}
	}
}

func strPtr(s string) *string { return &s }
func boolPtr(b bool) *bool    { return &b }
