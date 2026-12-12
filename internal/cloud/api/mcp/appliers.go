package mcp

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"github.com/hugo-ai/hugo/api/gen"
	"github.com/hugo-ai/hugo/internal/mcp/registry"
	"github.com/hugo-ai/hugo/internal/store/prodcap"
	"github.com/hugo-ai/hugo/pkg/ports"
	portprodcap "github.com/hugo-ai/hugo/pkg/ports/prodcap"
)

// PutDomainPolicyCommand is the JSON payload for CmdIntegrationDomainPolicyPut.
type PutDomainPolicyCommand struct {
	IdempotencyKey string                          `json:"idempotency_key,omitempty"`
	Policy         prodcap.IntegrationDomainPolicy `json:"policy"`
}

// ApplierDeps holds the bot-side dependencies required to apply cloud-queued
// MCP server and integration domain-policy commands.
type ApplierDeps struct {
	RegistryManager *registry.Manager
	DomainPolicies  ports.Repo[prodcap.IntegrationDomainPolicy]
	PolicyRouter    *registry.DomainPolicyRouter
}

// RegisterAppliers registers the bot-side CommandAppliers for MCP servers
// (`mcp.server.create`, `mcp.server.update`, `mcp.server.delete`,
// `mcp.server.enable`) and integration domain policies
// (`integration.domain_policy.put`) onto appliers.
func RegisterAppliers(appliers ports.Appliers, deps ApplierDeps) error {
	if appliers == nil {
		return fmt.Errorf("%w: appliers registry must not be nil", ports.ErrInvalidInput)
	}
	if deps.RegistryManager != nil {
		capture := &applierCapture{handlers: make(map[string]ports.CommandApplier)}
		if err := registry.RegisterAppliers(capture, deps.RegistryManager); err != nil {
			return err
		}
		for _, cmdType := range capture.order {
			inner := capture.handlers[cmdType]
			wrapped := wrapRegistryServerApplier(cmdType, inner)
			if err := appliers.Register(cmdType, wrapped); err != nil {
				return fmt.Errorf("api mcp: register applier %q: %w", cmdType, err)
			}
		}
	}
	if deps.DomainPolicies != nil || deps.PolicyRouter != nil {
		applier := &domainPolicyApplier{
			repo:   deps.DomainPolicies,
			router: deps.PolicyRouter,
		}
		if err := appliers.Register(CmdIntegrationDomainPolicyPut, applier.Apply); err != nil {
			return fmt.Errorf("api mcp: register applier %q: %w", CmdIntegrationDomainPolicyPut, err)
		}
	}
	return nil
}

type applierCapture struct {
	order    []string
	handlers map[string]ports.CommandApplier
}

func (c *applierCapture) Register(cmdType string, applier ports.CommandApplier) error {
	if _, exists := c.handlers[cmdType]; !exists {
		c.order = append(c.order, cmdType)
	}
	c.handlers[cmdType] = applier
	return nil
}

func wrapRegistryServerApplier(cmdType string, inner ports.CommandApplier) ports.CommandApplier {
	return func(ctx context.Context, cmd ports.Command) (ports.CommandResult, error) {
		ctxAcct, _ := ports.AccountFromContext(ctx)
		ctxAcct = strings.TrimSpace(ctxAcct)
		cmdAcct := strings.TrimSpace(cmd.AccountID)
		if ctxAcct != "" && cmdAcct != "" && ctxAcct != cmdAcct {
			return ports.CommandResult{Rejected: true, Reason: "account_mismatch"}, nil
		}
		acct := ctxAcct
		if acct == "" {
			acct = cmdAcct
		}
		if acct == "" {
			return ports.CommandResult{Rejected: true, Reason: "missing_account"}, nil
		}
		ctx = ports.WithAccount(ctx, acct)
		cmd.AccountID = acct

		switch cmdType {
		case registry.CmdServerCreate:
			var payload registry.CreateServerCommand
			if err := json.Unmarshal(cmd.Payload, &payload); err != nil {
				return ports.CommandResult{Rejected: true, Reason: "invalid_payload"}, nil
			}
			if srvAcct := strings.TrimSpace(payload.Server.AccountID); srvAcct != "" && srvAcct != acct {
				return ports.CommandResult{Rejected: true, Reason: "account_mismatch"}, nil
			}
			payload.Server.AccountID = acct
			translated, err := translateServerConfigRefsForRegistry(acct, payload.Server, isBotHostedPlacement(payload.Server.RunsOn))
			if err != nil {
				return ports.CommandResult{Rejected: true, Reason: "invalid_input"}, nil
			}
			payload.Server = translated
			rewritten, err := json.Marshal(payload)
			if err != nil {
				return ports.CommandResult{Rejected: true, Reason: "invalid_payload"}, nil
			}
			cmd.Payload = rewritten

		case registry.CmdServerUpdate:
			var payload registry.UpdateServerCommand
			if err := json.Unmarshal(cmd.Payload, &payload); err != nil {
				return ports.CommandResult{Rejected: true, Reason: "invalid_payload"}, nil
			}
			if srvAcct := strings.TrimSpace(payload.Server.AccountID); srvAcct != "" && srvAcct != acct {
				return ports.CommandResult{Rejected: true, Reason: "account_mismatch"}, nil
			}
			payload.Server.AccountID = acct
			translated, err := translateServerConfigRefsForRegistry(acct, payload.Server, isBotHostedPlacement(payload.Server.RunsOn))
			if err != nil {
				return ports.CommandResult{Rejected: true, Reason: "invalid_input"}, nil
			}
			payload.Server = translated
			rewritten, err := json.Marshal(payload)
			if err != nil {
				return ports.CommandResult{Rejected: true, Reason: "invalid_payload"}, nil
			}
			cmd.Payload = rewritten
		}

		return inner(ctx, cmd)
	}
}

// WrapLocalServer composes a local-mode Handler onto base so hugod can serve
// the exact same OpenAPI MCP and integration operations locally. Local mode
// trusts X-Hugo-* identity headers ONLY over verified botapp.TransportTunnel
// streams and requires Casbin authorization for non-owner loopback callers.
func WrapLocalServer(base gen.ServerInterface, cfg Config) gen.ServerInterface {
	cfg.LocalMode = true
	return WrapServer(base, NewHandler(cfg))
}

type domainPolicyApplier struct {
	repo   ports.Repo[prodcap.IntegrationDomainPolicy]
	router *registry.DomainPolicyRouter
}

func (a *domainPolicyApplier) Apply(ctx context.Context, cmd ports.Command) (ports.CommandResult, error) {
	ctxAcct, _ := ports.AccountFromContext(ctx)
	ctxAcct = strings.TrimSpace(ctxAcct)
	cmdAcct := strings.TrimSpace(cmd.AccountID)

	if ctxAcct != "" && cmdAcct != "" && ctxAcct != cmdAcct {
		return ports.CommandResult{Rejected: true, Reason: "account_mismatch"}, nil
	}
	acct := ctxAcct
	if acct == "" {
		acct = cmdAcct
	}
	if acct == "" {
		return ports.CommandResult{Rejected: true, Reason: "missing_account"}, nil
	}
	ctx = ports.WithAccount(ctx, acct)

	var payload PutDomainPolicyCommand
	if err := json.Unmarshal(cmd.Payload, &payload); err != nil {
		return ports.CommandResult{Rejected: true, Reason: "invalid_payload"}, nil
	}
	pol := payload.Policy
	if payloadAcct := strings.TrimSpace(pol.AccountID); payloadAcct != "" && payloadAcct != acct {
		return ports.CommandResult{Rejected: true, Reason: "policy_account_mismatch"}, nil
	}
	pol.AccountID = acct
	pol.Domain = normalizeDomain(pol.Domain)
	if !isValidDomain(pol.Domain) {
		return ports.CommandResult{Rejected: true, Reason: "invalid_domain"}, nil
	}
	if !portprodcap.RoutingMode(strings.TrimSpace(pol.RoutingMode)).Valid() {
		return ports.CommandResult{Rejected: true, Reason: "invalid_routing_mode"}, nil
	}
	approved := stringSliceFromJSON(pol.ApprovedConnectors)
	denied := stringSliceFromJSON(pol.DeniedConnectors)
	if err := validateConnectorPolicyLists(pol.RoutingMode, approved, denied); err != nil {
		return ports.CommandResult{Rejected: true, Reason: "contradictory_connector_policy"}, nil
	}

	if a.repo != nil {
		if err := a.repo.Put(ctx, pol); err != nil {
			if errors.Is(err, ports.ErrInvalidInput) {
				return ports.CommandResult{Rejected: true, Reason: "invalid_input"}, nil
			}
			if errors.Is(err, ports.ErrConflict) {
				return ports.CommandResult{Rejected: true, Reason: "conflict"}, nil
			}
			return ports.CommandResult{}, err
		}
	}

	if a.router != nil {
		a.router.SetDomainPolicy(acct, registry.DomainPolicy{
			Domain:           pol.Domain,
			Mode:             registry.DomainPolicyMode(pol.RoutingMode),
			DeniedConnectors: denied,
		})
	}

	ack, _ := json.Marshal(map[string]any{
		"policy_id":    pol.ID,
		"domain":       pol.Domain,
		"routing_mode": pol.RoutingMode,
	})
	return ports.CommandResult{
		Rejected: false,
		Data:     ack,
	}, nil
}
