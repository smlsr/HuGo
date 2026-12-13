package platform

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
	"github.com/hugo-ai/hugo/internal/httpx"
	"github.com/hugo-ai/hugo/internal/store/approvals"
	"github.com/hugo-ai/hugo/internal/store/computers"
	prodcapstore "github.com/hugo-ai/hugo/internal/store/prodcap"
	"github.com/hugo-ai/hugo/pkg/ports"
	portprodcap "github.com/hugo-ai/hugo/pkg/ports/prodcap"
)

// Cloud-to-bot command types registered by RegisterAppliers on hugod.
const (
	CommandPutPlan           = "platform.plan.put"
	CommandPutVersionPolicy  = "platform.version_policy.put"
	CommandPutDirectoryEntry = "platform.directory_entry.put"
	CommandPutPriceListEntry = "platform.price_list.put"
)

// PutPlanCommand is the JSON payload for CommandPutPlan.
type PutPlanCommand struct {
	PlanID  string             `json:"plan_id"`
	Request gen.PutPlanRequest `json:"request"`
}

// PutVersionPolicyCommand is the JSON payload for CommandPutVersionPolicy.
type PutVersionPolicyCommand struct {
	Platform  gen.ClientPlatform                `json:"platform"`
	UpdatedBy string                            `json:"updated_by,omitempty"`
	Request   gen.PutClientVersionPolicyRequest `json:"request"`
}

// PutDirectoryEntryCommand is the JSON payload for CommandPutDirectoryEntry.
type PutDirectoryEntryCommand struct {
	EntryID string                            `json:"entry_id"`
	Request gen.PutKnownDirectoryEntryRequest `json:"request"`
}

// PutPriceListEntryCommand is the JSON payload for CommandPutPriceListEntry.
type PutPriceListEntryCommand struct {
	Request gen.PutPriceListEntryRequest `json:"request"`
}

// ApplierConfig configures bot-side command appliers backed by local stores.
type ApplierConfig struct {
	Plans             ports.PlanRepo[computers.Plan]
	VersionPolicies   portprodcap.VersionPolicyStore
	Directory         ports.Repo[prodcapstore.KnownConnectorEntry]
	Prices            ports.PriceCatalog
	Auditor           AuditAppender
	Tx                ports.Tx
	AllowLoopbackHTTP bool
	Clock             ports.Clock
	Logger            *slog.Logger
}

// RegisterAppliers registers all four bot-side platform command appliers onto
// reg so hugod can apply queued cloud-to-bot platform mutations locally.
func RegisterAppliers(reg ports.Appliers, cfg ApplierConfig) error {
	if reg == nil {
		return fmt.Errorf("platform: appliers registry is required: %w", ports.ErrInvalidInput)
	}
	if cfg.Clock == nil {
		cfg.Clock = ports.RealClock{}
	}
	if cfg.Logger == nil {
		cfg.Logger = slog.New(slog.DiscardHandler)
	}

	appliers := []struct {
		cmdType string
		fn      ports.CommandApplier
	}{
		{CommandPutPlan, makePutPlanApplier(cfg)},
		{CommandPutVersionPolicy, makePutVersionPolicyApplier(cfg)},
		{CommandPutDirectoryEntry, makePutDirectoryEntryApplier(cfg)},
		{CommandPutPriceListEntry, makePutPriceListApplier(cfg)},
	}

	for _, item := range appliers {
		if err := reg.Register(item.cmdType, item.fn); err != nil {
			return fmt.Errorf("platform: register applier %q: %w", item.cmdType, err)
		}
	}
	return nil
}

// NewLocalHandler constructs a local hugod-ready Handler serving the seven
// platform operations directly against local bot stores without tunnel
// forwarding or cloud command queuing. Callers must still supply cfg.Enforcer
// and cfg.Auditor so protected routes fail closed on authorization and audit.
func NewLocalHandler(cfg Config) *Handler {
	localCfg := cfg
	localCfg.Forwarder = nil
	localCfg.Commands = nil
	return NewHandler(localCfg)
}

// MountLocalRoutes registers the seven platform API routes on a local hugod Chi
// router using the generated OpenAPI ServerInterfaceWrapper. Public
// GET /api/v1/client/version-policy is served without authentication, while all
// six protected routes apply any supplied authMWs and enforce Casbin
// `platform:read` / `platform:admin` fail-closed.
func MountLocalRoutes(r chi.Router, h *Handler, authMWs ...func(http.Handler) http.Handler) {
	if r == nil || h == nil {
		return
	}
	wrapper := &gen.ServerInterfaceWrapper{
		Handler: WrapServer(gen.Unimplemented{}, h),
		ErrorHandlerFunc: func(w http.ResponseWriter, req *http.Request, err error) {
			httpx.ErrorContext(w, req.Context(), http.StatusBadRequest, httpx.CodeInvalidRequest, err)
		},
	}

	// Intentionally public (`security: []`, CR-009 D-051).
	r.Get("/api/v1/client/version-policy", wrapper.GetClientVersionPolicy)

	// Protected platform operations: apply caller middlewares and enforce Casbin
	// fail-closed on every route.
	r.Group(func(pr chi.Router) {
		for _, mw := range authMWs {
			if mw != nil {
				pr.Use(mw)
			}
		}
		pr.With(h.requireAuthzMiddleware("platform", "read")).Get("/api/v1/admin/fleet", wrapper.GetFleetDetail)
		pr.With(h.requireAuthzMiddleware("platform", "read")).Get("/api/v1/admin/plans", wrapper.ListPlans)
		pr.With(h.requireAuthzMiddleware("platform", "admin")).Put("/api/v1/admin/plans/{planId}", wrapper.PutPlan)
		pr.With(h.requireAuthzMiddleware("platform", "admin")).Put("/api/v1/admin/client-version-policies/{platform}", wrapper.PutClientVersionPolicy)
		pr.With(h.requireAuthzMiddleware("platform", "admin")).Put("/api/v1/admin/integrations/directory/{entryId}", wrapper.PutKnownDirectoryEntry)
		pr.With(h.requireAuthzMiddleware("platform", "admin")).Put("/api/v1/operator/price-list", wrapper.PutPriceListEntry)
	})
}

func makePutPlanApplier(cfg ApplierConfig) ports.CommandApplier {
	return func(ctx context.Context, cmd ports.Command) (ports.CommandResult, error) {
		var payload PutPlanCommand
		if err := decodeStrictJSON(cmd.Payload, &payload); err != nil {
			return rejectedResult("malformed putPlan command payload: " + err.Error()), nil
		}
		if len(payload.Request.AdditionalProperties) > 0 {
			return rejectedResult("unknown fields in putPlan command request"), nil
		}
		id, err := validatePlanID(payload.PlanID)
		if err != nil {
			return rejectedResult(err.Error()), nil
		}
		plan, err := validatePutPlanRequest(id, payload.Request)
		if err != nil {
			return rejectedResult(err.Error()), nil
		}
		if cfg.Plans == nil {
			return ports.CommandResult{}, errors.New("platform: local plan store unavailable")
		}
		if cfg.Tx != nil {
			err = cfg.Tx.InTx(ctx, func(txCtx context.Context) error {
				if err := recordApplierAudit(txCtx, cfg.Auditor, cfg.Clock, cmd.AccountID, "platform.plan.put", "plan:"+id); err != nil {
					return err
				}
				return cfg.Plans.Put(txCtx, plan)
			})
			if err != nil {
				if errors.Is(err, ports.ErrInvalidInput) {
					return rejectedResult(err.Error()), nil
				}
				return ports.CommandResult{}, err
			}
		} else {
			prior, priorErr := cfg.Plans.Get(ctx, id)
			existed := priorErr == nil
			if priorErr != nil && !errors.Is(priorErr, ports.ErrNotFound) {
				return ports.CommandResult{}, priorErr
			}
			if err := cfg.Plans.Put(ctx, plan); err != nil {
				if errors.Is(err, ports.ErrInvalidInput) {
					return rejectedResult(err.Error()), nil
				}
				return ports.CommandResult{}, err
			}
			if err := recordApplierAudit(ctx, cfg.Auditor, cfg.Clock, cmd.AccountID, "platform.plan.put", "plan:"+id); err != nil {
				if existed {
					_ = cfg.Plans.Put(ctx, prior)
				} else {
					_ = cfg.Plans.Delete(ctx, id)
				}
				if errors.Is(err, ports.ErrInvalidInput) {
					return rejectedResult(err.Error()), nil
				}
				return ports.CommandResult{}, err
			}
		}
		data, err := json.Marshal(planToGen(plan))
		if err != nil {
			return ports.CommandResult{}, err
		}
		logApplierOutcome(ctx, cfg.Logger, cmd.AccountID, "applied")
		return ports.CommandResult{Data: data}, nil
	}
}

func makePutVersionPolicyApplier(cfg ApplierConfig) ports.CommandApplier {
	return func(ctx context.Context, cmd ports.Command) (ports.CommandResult, error) {
		var payload PutVersionPolicyCommand
		if err := decodeStrictJSON(cmd.Payload, &payload); err != nil {
			return rejectedResult("malformed putClientVersionPolicy command payload: " + err.Error()), nil
		}
		plat := portprodcap.Platform(strings.ToLower(strings.TrimSpace(string(payload.Platform))))
		if !plat.Valid() {
			return rejectedResult(fmt.Sprintf("invalid platform %q", payload.Platform)), nil
		}
		updatedBy := strings.TrimSpace(payload.UpdatedBy)
		if updatedBy == "" {
			return rejectedResult("updated_by actor is required in putClientVersionPolicy command"), nil
		}
		pol, err := validatePutVersionPolicyRequest(plat, payload.Request, updatedBy, cfg.Clock.Now().UTC(), cfg.AllowLoopbackHTTP)
		if err != nil {
			return rejectedResult(err.Error()), nil
		}
		if cfg.VersionPolicies == nil {
			return ports.CommandResult{}, errors.New("platform: local version policy store unavailable")
		}
		if cfg.Tx != nil {
			err = cfg.Tx.InTx(ctx, func(txCtx context.Context) error {
				if err := recordApplierAudit(txCtx, cfg.Auditor, cfg.Clock, cmd.AccountID, "platform.version_policy.put", "client_version_policy:"+string(plat)); err != nil {
					return err
				}
				return cfg.VersionPolicies.UpsertPolicy(txCtx, pol)
			})
			if err != nil {
				if errors.Is(err, ports.ErrInvalidInput) {
					return rejectedResult(err.Error()), nil
				}
				return ports.CommandResult{}, err
			}
		} else {
			prior, priorErr := cfg.VersionPolicies.GetPolicy(ctx, plat)
			existed := priorErr == nil
			if priorErr != nil && !errors.Is(priorErr, ports.ErrNotFound) {
				return ports.CommandResult{}, priorErr
			}
			if existed {
				if err := cfg.VersionPolicies.UpsertPolicy(ctx, pol); err != nil {
					if errors.Is(err, ports.ErrInvalidInput) {
						return rejectedResult(err.Error()), nil
					}
					return ports.CommandResult{}, err
				}
				if err := recordApplierAudit(ctx, cfg.Auditor, cfg.Clock, cmd.AccountID, "platform.version_policy.put", "client_version_policy:"+string(plat)); err != nil {
					_ = cfg.VersionPolicies.UpsertPolicy(ctx, prior)
					if errors.Is(err, ports.ErrInvalidInput) {
						return rejectedResult(err.Error()), nil
					}
					return ports.CommandResult{}, err
				}
			} else {
				if err := recordApplierAudit(ctx, cfg.Auditor, cfg.Clock, cmd.AccountID, "platform.version_policy.put", "client_version_policy:"+string(plat)); err != nil {
					if errors.Is(err, ports.ErrInvalidInput) {
						return rejectedResult(err.Error()), nil
					}
					return ports.CommandResult{}, err
				}
				if err := cfg.VersionPolicies.UpsertPolicy(ctx, pol); err != nil {
					if errors.Is(err, ports.ErrInvalidInput) {
						return rejectedResult(err.Error()), nil
					}
					return ports.CommandResult{}, err
				}
			}
		}
		data, err := json.Marshal(versionPolicyToGen(pol))
		if err != nil {
			return ports.CommandResult{}, err
		}
		logApplierOutcome(ctx, cfg.Logger, cmd.AccountID, "applied")
		return ports.CommandResult{Data: data}, nil
	}
}

func makePutDirectoryEntryApplier(cfg ApplierConfig) ports.CommandApplier {
	return func(ctx context.Context, cmd ports.Command) (ports.CommandResult, error) {
		var payload PutDirectoryEntryCommand
		if err := decodeStrictJSON(cmd.Payload, &payload); err != nil {
			return rejectedResult("malformed putKnownDirectoryEntry command payload: " + err.Error()), nil
		}
		id := strings.TrimSpace(payload.EntryID)
		if id == "" || len(id) > maxDirectoryIDLen {
			return rejectedResult("entry_id must be 1 to 128 characters"), nil
		}
		entry, caps, err := validatePutDirectoryEntryRequest(id, payload.Request, cfg.Clock.Now().UTC(), cfg.AllowLoopbackHTTP)
		if err != nil {
			return rejectedResult(err.Error()), nil
		}
		if cfg.Directory == nil {
			return ports.CommandResult{}, errors.New("platform: local directory store unavailable")
		}
		if cfg.Tx != nil {
			err = cfg.Tx.InTx(ctx, func(txCtx context.Context) error {
				if err := recordApplierAudit(txCtx, cfg.Auditor, cfg.Clock, cmd.AccountID, "platform.directory_entry.put", "directory_entry:"+id); err != nil {
					return err
				}
				return cfg.Directory.Put(txCtx, entry)
			})
			if err != nil {
				if errors.Is(err, ports.ErrInvalidInput) {
					return rejectedResult(err.Error()), nil
				}
				return ports.CommandResult{}, err
			}
		} else {
			prior, priorErr := cfg.Directory.Get(ctx, id)
			existed := priorErr == nil
			if priorErr != nil && !errors.Is(priorErr, ports.ErrNotFound) {
				return ports.CommandResult{}, priorErr
			}
			if err := cfg.Directory.Put(ctx, entry); err != nil {
				if errors.Is(err, ports.ErrInvalidInput) {
					return rejectedResult(err.Error()), nil
				}
				return ports.CommandResult{}, err
			}
			if err := recordApplierAudit(ctx, cfg.Auditor, cfg.Clock, cmd.AccountID, "platform.directory_entry.put", "directory_entry:"+id); err != nil {
				if existed {
					_ = cfg.Directory.Put(ctx, prior)
				} else {
					_ = cfg.Directory.Delete(ctx, id)
				}
				if errors.Is(err, ports.ErrInvalidInput) {
					return rejectedResult(err.Error()), nil
				}
				return ports.CommandResult{}, err
			}
		}
		data, err := json.Marshal(directoryEntryToGen(entry, caps))
		if err != nil {
			return ports.CommandResult{}, err
		}
		logApplierOutcome(ctx, cfg.Logger, cmd.AccountID, "applied")
		return ports.CommandResult{Data: data}, nil
	}
}

func makePutPriceListApplier(cfg ApplierConfig) ports.CommandApplier {
	return func(ctx context.Context, cmd ports.Command) (ports.CommandResult, error) {
		var payload PutPriceListEntryCommand
		if err := decodeStrictJSON(cmd.Payload, &payload); err != nil {
			return rejectedResult("malformed putPriceListEntry command payload: " + err.Error()), nil
		}
		now := cfg.Clock.Now().UTC()
		candidate, explicitFrom, err := validatePutPriceListRequest(payload.Request, now)
		if err != nil {
			return rejectedResult(err.Error()), nil
		}
		if cfg.Prices == nil {
			return ports.CommandResult{}, errors.New("platform: local price catalog unavailable")
		}

		var resp gen.PriceListEntry
		applyLocked := func(txCtx context.Context, txCatalog ports.PriceCatalog, txAuditor AuditAppender, deleteModel func(string) error) error {
			aud := txAuditor
			if aud == nil {
				aud = cfg.Auditor
			}
			var applyErr error
			resp, applyErr = applyVersionedPriceUpdateLocked(txCtx, txCatalog, candidate, explicitFrom, now, deleteModel, func(resolved ports.PriceEntry) error {
				return recordApplierAudit(txCtx, aud, cfg.Clock, cmd.AccountID, "platform.price_list.put", "price_list:"+resolved.Model+"@"+resolved.RateCardVersion)
			})
			return applyErr
		}
		if _, hasTxCatalog := cfg.Prices.(priceUpdateTxCatalog); !hasTxCatalog && cfg.Tx != nil {
			unlock := lockPriceModel(candidate.Model)
			err = cfg.Tx.InTx(ctx, func(txCtx context.Context) error {
				return applyLocked(txCtx, rawPriceCatalog(cfg.Prices), nil, nil)
			})
			unlock()
		} else {
			err = runSerializedPriceUpdate(ctx, cfg.Prices, candidate.Model, applyLocked)
		}
		if err != nil {
			var fe *httpx.FieldError
			if errors.Is(err, ports.ErrInvalidInput) || errors.As(err, &fe) {
				return rejectedResult(err.Error()), nil
			}
			return ports.CommandResult{}, err
		}

		data, err := json.Marshal(resp)
		if err != nil {
			return ports.CommandResult{}, err
		}
		logApplierOutcome(ctx, cfg.Logger, cmd.AccountID, "applied")
		return ports.CommandResult{Data: data}, nil
	}
}

func rejectedResult(reason string) ports.CommandResult {
	return ports.CommandResult{
		Rejected: true,
		Reason:   reason,
	}
}

func recordApplierAudit(ctx context.Context, auditor AuditAppender, clk ports.Clock, accountID, action, target string) error {
	if auditor == nil {
		return nil
	}
	acctID := strings.TrimSpace(accountID)
	if acctID == "" {
		if a, err := ports.RequireAccount(ctx); err == nil && strings.TrimSpace(a) != "" {
			acctID = strings.TrimSpace(a)
		}
	}
	if acctID == "" {
		return fmt.Errorf("platform: command account_id is required for audit: %w", ports.ErrInvalidInput)
	}
	kind := string(ports.ActionKindAccountSetting)
	tgt := target
	_, err := auditor.Append(ports.WithAccount(ctx, acctID), approvals.AuditEvent{
		AccountID: acctID,
		At:        clk.Now().UTC(),
		Actor:     "command-applier",
		Action:    action,
		Kind:      &kind,
		Target:    &tgt,
		Outcome:   "applied",
	})
	return err
}

func logApplierOutcome(ctx context.Context, logger *slog.Logger, accountID, outcome string) {
	if logger == nil {
		return
	}
	logger.LogAttrs(ctx, slog.LevelInfo, LogEvent,
		slog.String("account_id", accountID),
		slog.String("bot_id", ""),
		slog.String("run_id", ""),
		slog.String("outcome", outcome),
	)
}
