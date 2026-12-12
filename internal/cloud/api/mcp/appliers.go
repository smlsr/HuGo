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
		if err := registry.RegisterAppliers(appliers, deps.RegistryManager); err != nil {
			return err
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

// WrapLocalServer composes a local-mode Handler onto base so hugod can serve
// the exact same OpenAPI MCP and integration operations locally.
func WrapLocalServer(base gen.ServerInterface, cfg Config) gen.ServerInterface {
	return WrapServer(base, NewHandler(cfg))
}

type domainPolicyApplier struct {
	repo   ports.Repo[prodcap.IntegrationDomainPolicy]
	router *registry.DomainPolicyRouter
}

func (a *domainPolicyApplier) Apply(ctx context.Context, cmd ports.Command) (ports.CommandResult, error) {
	acct := strings.TrimSpace(cmd.AccountID)
	if acct == "" {
		if ctxAcct, ok := ports.AccountFromContext(ctx); ok {
			acct = strings.TrimSpace(ctxAcct)
		}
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
	pol.AccountID = acct
	pol.Domain = normalizeDomain(pol.Domain)
	if pol.Domain == "" {
		return ports.CommandResult{Rejected: true, Reason: "invalid_domain"}, nil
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
			DeniedConnectors: stringSliceFromJSON(pol.DeniedConnectors),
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
