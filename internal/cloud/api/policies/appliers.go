package policies

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"strings"

	"github.com/go-chi/chi/v5"

	"github.com/hugo-ai/hugo/api/gen"
	authzenforcer "github.com/hugo-ai/hugo/internal/authz/enforcer"
	localapi "github.com/hugo-ai/hugo/internal/bot/api"
	botapp "github.com/hugo-ai/hugo/internal/bot/app"
	"github.com/hugo-ai/hugo/internal/httpx"
	"github.com/hugo-ai/hugo/internal/policy/cel"
	"github.com/hugo-ai/hugo/internal/store/approvals"
	"github.com/hugo-ai/hugo/pkg/ports"
)

// PolicyPutCommandPayload is the JSON payload carried by a `policy.put`
// cloud-to-bot command enqueued on PUT /api/v1/policies.
type PolicyPutCommandPayload struct {
	Rules     []approvals.PolicyRule `json:"rules,omitempty"`
	DeleteIDs []string               `json:"delete_ids,omitempty"`
}

// PolicyDeleteCommandPayload is the JSON payload carried by a `policy.delete`
// cloud-to-bot command.
type PolicyDeleteCommandPayload struct {
	DeleteIDs []string `json:"delete_ids"`
}

// ApplierConfig configures bot-side command appliers for policy sync.
type ApplierConfig struct {
	// Rules is the bot-local policy_rules repository (required).
	Rules RuleRepo

	// Tx optionally executes each command atomically in one SQLite transaction.
	Tx ports.Tx

	// Auditor optionally appends a bot-local audit row for applied policy commands.
	Auditor AuditAppender

	// Clock supplies UTC timestamps (defaults to ports.RealClock{}).
	Clock ports.Clock

	// Logger emits structured api.api_policies logs (defaults to discard).
	Logger *slog.Logger
}

func marshalPolicyPutCommand(rules []approvals.PolicyRule, deleteIDs []string) (json.RawMessage, error) {
	payload := PolicyPutCommandPayload{
		Rules:     rules,
		DeleteIDs: deleteIDs,
	}
	raw, err := json.Marshal(payload)
	if err != nil {
		return nil, err
	}
	return json.RawMessage(raw), nil
}

// RegisterAppliers registers the `policy.put` and `policy.delete` command
// appliers on appliers so hugod applies ordered cloud policy mutations locally.
func RegisterAppliers(appliers ports.Appliers, cfg ApplierConfig) error {
	if appliers == nil {
		return errors.New("policies: appliers registry is required")
	}
	if cfg.Rules == nil {
		return errors.New("policies: policy rule repository is required")
	}
	clk := cfg.Clock
	if clk == nil {
		clk = ports.RealClock{}
	}
	logger := cfg.Logger
	if logger == nil {
		logger = slog.New(slog.DiscardHandler)
	}

	applier := &policyApplier{
		rules:   cfg.Rules,
		tx:      cfg.Tx,
		auditor: cfg.Auditor,
		clock:   clk,
		logger:  logger,
	}
	if err := appliers.Register(CommandTypePolicyPut, applier.applyPut); err != nil {
		return fmt.Errorf("policies: register %s applier: %w", CommandTypePolicyPut, err)
	}
	if err := appliers.Register(CommandTypePolicyDelete, applier.applyDelete); err != nil {
		return fmt.Errorf("policies: register %s applier: %w", CommandTypePolicyDelete, err)
	}
	return nil
}

type policyApplier struct {
	rules   RuleRepo
	tx      ports.Tx
	auditor AuditAppender
	clock   ports.Clock
	logger  *slog.Logger
}

func (a *policyApplier) applyPut(ctx context.Context, cmd ports.Command) (ports.CommandResult, error) {
	acct := strings.TrimSpace(cmd.AccountID)
	if acct == "" {
		if ctxAcct, err := ports.RequireAccount(ctx); err == nil {
			acct = ctxAcct
		}
	}
	if acct == "" {
		return ports.CommandResult{Rejected: true, Reason: "missing account_id"}, nil
	}

	var payload PolicyPutCommandPayload
	if err := json.Unmarshal(cmd.Payload, &payload); err != nil {
		a.log(ctx, acct, "applier_put_rejected")
		return ports.CommandResult{Rejected: true, Reason: "malformed policy.put payload"}, nil
	}
	if len(payload.Rules) == 0 && len(payload.DeleteIDs) == 0 {
		a.log(ctx, acct, "applier_put_rejected")
		return ports.CommandResult{Rejected: true, Reason: "empty policy.put payload"}, nil
	}

	env, err := cel.NewEnv()
	if err != nil {
		return ports.CommandResult{}, fmt.Errorf("policies: cel env: %w", err)
	}

	normalized := make([]approvals.PolicyRule, 0, len(payload.Rules))
	for _, r := range payload.Rules {
		if r.AccountID != "" && strings.TrimSpace(r.AccountID) != acct {
			a.log(ctx, acct, "applier_put_cross_tenant_rejected")
			return ports.CommandResult{Rejected: true, Reason: "cross-tenant policy rule rejected"}, nil
		}
		id := strings.TrimSpace(r.ID)
		if !ulidPattern.MatchString(id) {
			a.log(ctx, acct, "applier_put_rejected")
			return ports.CommandResult{Rejected: true, Reason: "invalid policy rule id"}, nil
		}
		sc, err := cel.CanonicalizeScope(r.Scope)
		if err != nil {
			a.log(ctx, acct, "applier_put_rejected")
			return ports.CommandResult{Rejected: true, Reason: "invalid policy rule scope"}, nil
		}
		ruleID := strings.TrimSpace(r.RuleID)
		if ruleID == "" || len(ruleID) > maxRuleIDLen {
			a.log(ctx, acct, "applier_put_rejected")
			return ports.CommandResult{Rejected: true, Reason: "invalid policy rule_id"}, nil
		}
		whenCEL := strings.TrimSpace(r.WhenCEL)
		if whenCEL == "" {
			a.log(ctx, acct, "applier_put_rejected")
			return ports.CommandResult{Rejected: true, Reason: "empty when_cel"}, nil
		}
		if _, err := cel.CompileExpression(env, whenCEL); err != nil {
			a.log(ctx, acct, "applier_put_rejected")
			return ports.CommandResult{Rejected: true, Reason: "invalid when_cel expression"}, nil
		}
		rawThen := strings.ToLower(strings.TrimSpace(r.Then))
		if _, err := cel.ParseOutcome(rawThen); err != nil {
			a.log(ctx, acct, "applier_put_rejected")
			return ports.CommandResult{Rejected: true, Reason: "invalid then outcome"}, nil
		}
		if sc == cel.ScopePlugin && r.GrantedOnKindCard {
			a.log(ctx, acct, "applier_put_rejected")
			return ports.CommandResult{Rejected: true, Reason: "plugin scope cannot set granted_on_kind_card"}, nil
		}
		ver := r.Version
		if ver <= 0 {
			ver = 1
		}
		normalized = append(normalized, approvals.PolicyRule{
			ID:                id,
			AccountID:         acct,
			Scope:             string(sc),
			RuleID:            ruleID,
			WhenCEL:           whenCEL,
			Then:              rawThen,
			Reason:            r.Reason,
			GrantedOnKindCard: r.GrantedOnKindCard,
			Version:           ver,
		})
	}

	deleteIDs := make([]string, 0, len(payload.DeleteIDs))
	for _, rawID := range payload.DeleteIDs {
		id := strings.TrimSpace(rawID)
		if !ulidPattern.MatchString(id) {
			a.log(ctx, acct, "applier_put_rejected")
			return ports.CommandResult{Rejected: true, Reason: "invalid delete_id"}, nil
		}
		deleteIDs = append(deleteIDs, id)
	}

	acctCtx := ports.WithAccount(ctx, acct)
	appliedCount := 0
	deletedCount := 0
	skippedStale := 0

	applyFn := func(txCtx context.Context) error {
		for _, item := range normalized {
			existing, getErr := a.rules.Get(txCtx, item.ID)
			if getErr == nil && existing.Version >= item.Version {
				skippedStale++
				continue
			}
			if getErr != nil && !errors.Is(getErr, ports.ErrNotFound) {
				return getErr
			}
			if err := a.rules.Put(txCtx, item); err != nil {
				return err
			}
			appliedCount++
		}
		for _, delID := range deleteIDs {
			if err := a.rules.Delete(txCtx, delID); err != nil {
				if errors.Is(err, ports.ErrNotFound) {
					continue
				}
				return err
			}
			deletedCount++
		}
		if a.auditor != nil && (appliedCount > 0 || deletedCount > 0) {
			kind := string(ports.ActionKindAccountSetting)
			target := AuthzObjPolicy
			if _, err := a.auditor.Append(txCtx, approvals.AuditEvent{
				AccountID: acct,
				At:        a.clock.Now().UTC(),
				Actor:     "sync:" + strings.TrimSpace(cmd.DeviceID),
				Action:    CommandTypePolicyPut,
				Kind:      &kind,
				Target:    &target,
				Outcome:   "allow",
			}); err != nil {
				return err
			}
		}
		return nil
	}

	if a.tx != nil {
		err = a.tx.InTx(acctCtx, applyFn)
	} else {
		err = applyFn(acctCtx)
	}
	if err != nil {
		if errors.Is(err, ports.ErrConflict) {
			a.log(ctx, acct, "applier_put_conflict_rejected")
			return ports.CommandResult{Rejected: true, Reason: "policy rule ownership conflict"}, nil
		}
		a.log(ctx, acct, "applier_put_error")
		return ports.CommandResult{}, err
	}

	ack, _ := json.Marshal(map[string]int{
		"applied":       appliedCount,
		"deleted":       deletedCount,
		"skipped_stale": skippedStale,
	})
	a.log(ctx, acct, "applier_put_ok")
	return ports.CommandResult{Rejected: false, Data: ack}, nil
}

func (a *policyApplier) applyDelete(ctx context.Context, cmd ports.Command) (ports.CommandResult, error) {
	acct := strings.TrimSpace(cmd.AccountID)
	if acct == "" {
		if ctxAcct, err := ports.RequireAccount(ctx); err == nil {
			acct = ctxAcct
		}
	}
	if acct == "" {
		return ports.CommandResult{Rejected: true, Reason: "missing account_id"}, nil
	}

	var payload PolicyDeleteCommandPayload
	if err := json.Unmarshal(cmd.Payload, &payload); err != nil {
		a.log(ctx, acct, "applier_delete_rejected")
		return ports.CommandResult{Rejected: true, Reason: "malformed policy.delete payload"}, nil
	}
	if len(payload.DeleteIDs) == 0 {
		a.log(ctx, acct, "applier_delete_rejected")
		return ports.CommandResult{Rejected: true, Reason: "empty delete_ids"}, nil
	}
	ids := make([]string, 0, len(payload.DeleteIDs))
	for _, rawID := range payload.DeleteIDs {
		id := strings.TrimSpace(rawID)
		if !ulidPattern.MatchString(id) {
			a.log(ctx, acct, "applier_delete_rejected")
			return ports.CommandResult{Rejected: true, Reason: "invalid delete_id"}, nil
		}
		ids = append(ids, id)
	}

	acctCtx := ports.WithAccount(ctx, acct)
	deleted := 0
	runDel := func(txCtx context.Context) error {
		for _, id := range ids {
			if err := a.rules.Delete(txCtx, id); err != nil {
				if errors.Is(err, ports.ErrNotFound) {
					continue
				}
				return err
			}
			deleted++
		}
		return nil
	}
	var err error
	if a.tx != nil {
		err = a.tx.InTx(acctCtx, runDel)
	} else {
		err = runDel(acctCtx)
	}
	if err != nil {
		a.log(ctx, acct, "applier_delete_error")
		return ports.CommandResult{}, err
	}

	ack, _ := json.Marshal(map[string]int{"deleted": deleted})
	a.log(ctx, acct, "applier_delete_ok")
	return ports.CommandResult{Rejected: false, Data: ack}, nil
}

func (a *policyApplier) log(ctx context.Context, accountID, outcome string) {
	if a == nil || a.logger == nil {
		return
	}
	a.logger.LogAttrs(ctx, slog.LevelInfo, LogEvent,
		slog.String("account_id", accountID),
		slog.String("bot_id", ""),
		slog.String("run_id", ""),
		slog.String("outcome", outcome),
	)
}

// LocalOperationKeys returns the OpenAPI operation keys served locally by hugod
// for the policies API.
func LocalOperationKeys() map[gen.OperationKey]struct{} {
	return map[gen.OperationKey]struct{}{
		{Method: http.MethodGet, Path: "/api/v1/policies"}:       {},
		{Method: http.MethodPut, Path: "/api/v1/policies"}:       {},
		{Method: http.MethodPost, Path: "/api/v1/policies/test"}: {},
	}
}

// LocalRouter builds an http.Handler serving listPolicyRules, putPolicyRules,
// and testPolicyRules locally on hugod backed by h. It bridges hugod's
// localapi.Identity into ports.WithAccount and authzenforcer.WithPrincipal so
// the exact same Casbin-enforced strict handlers run on both hugo-cloud and
// hugod.
func LocalRouter(h *Handler) http.Handler {
	srv := WrapServer(gen.Unimplemented{}, h)
	r := chi.NewRouter()
	r.Use(bridgeBotIdentityMiddleware)
	return gen.HandlerWithOptions(srv, gen.ChiServerOptions{
		BaseRouter: r,
		ErrorHandlerFunc: func(w http.ResponseWriter, req *http.Request, err error) {
			httpx.ErrorContext(w, req.Context(), http.StatusBadRequest, httpx.CodeInvalidRequest, err)
		},
	})
}

func bridgeBotIdentityMiddleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		ctx := r.Context()
		if id, ok := localapi.IdentityFromContext(ctx); ok {
			acct := strings.TrimSpace(id.AccountID)
			if acct == "" {
				acct = localapi.DefaultAccountID
			}
			ctx = ports.WithAccount(ctx, acct)
			if _, hasPrincipal := authzenforcer.PrincipalFromContext(ctx); !hasPrincipal {
				sub := strings.TrimSpace(id.Actor)
				if sub != "" && !strings.HasPrefix(sub, "user:") && !strings.HasPrefix(sub, "role:") {
					sub = "user:" + sub
				}
				ctx = authzenforcer.WithPrincipal(ctx, authzenforcer.Principal{
					UserID:    id.Actor,
					Subject:   sub,
					AccountID: acct,
				})
			}
		}
		next.ServeHTTP(w, r.WithContext(ctx))
	})
}

// WireBot registers the policy command appliers (`policy.put`, `policy.delete`)
// and local HTTP handlers for listPolicyRules, putPolicyRules, and
// testPolicyRules onto hugod's App.
func WireBot(a *botapp.App) error {
	if a == nil || a.Store == nil || a.Store.DB() == nil {
		return nil
	}
	appStore, err := approvals.Open(
		approvals.DialectSQLite,
		a.Store.DB(),
		approvals.WithClock(a.Clock),
		approvals.WithLogger(a.Logger),
	)
	if err != nil {
		return fmt.Errorf("policies: open bot approvals store: %w", err)
	}

	if a.Appliers != nil {
		if err := RegisterAppliers(a.Appliers, ApplierConfig{
			Rules:   appStore.PolicyRules(),
			Tx:      appStore,
			Auditor: appStore.AuditChain(),
			Clock:   a.Clock,
			Logger:  a.Logger,
		}); err != nil && !errors.Is(err, ports.ErrConflict) {
			return err
		}
	}

	h, err := NewHandler(Config{
		Rules:   appStore.PolicyRules(),
		Tx:      appStore,
		Auditor: appStore.AuditChain(),
		Bus:     a.Bus,
		Clock:   a.Clock,
		Logger:  a.Logger,
	})
	if err != nil {
		return err
	}

	implemented := LocalOperationKeys()
	if a.Config.OpenAPISpec != nil {
		planned := gen.PlannedOperationsFromSpec(a.Config.OpenAPISpec)
		for k := range planned {
			delete(implemented, k)
		}
	}
	if len(implemented) == 0 {
		return nil
	}

	localHandler := LocalRouter(h)
	a.AddAPIMiddleware(func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			rctx := chi.RouteContext(r.Context())
			if rctx != nil {
				key := gen.OperationKey{
					Method: strings.ToUpper(r.Method),
					Path:   rctx.RoutePattern(),
				}
				if _, ok := implemented[key]; ok {
					localHandler.ServeHTTP(w, r)
					return
				}
			}
			next.ServeHTTP(w, r)
		})
	})

	return nil
}
