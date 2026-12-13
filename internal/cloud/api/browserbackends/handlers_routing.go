package browserbackends

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"sort"
	"strings"
	"time"

	"github.com/hugo-ai/hugo/api/gen"
	"github.com/hugo-ai/hugo/internal/httpx"
	"github.com/hugo-ai/hugo/pkg/ports"
)

func (s *Server) defaultOrgPolicy(accountID string) ports.BrowserRoutingPolicy {
	return ports.BrowserRoutingPolicy{
		ID:              "",
		AccountID:       accountID,
		Mode:            ports.BrowserRoutingModeAuto,
		OfflineFallback: ports.BrowserOfflineQueueAndNotify,
		SnapshotFirst:   true,
		ScreenshotMode:  ports.BrowserScreenshotOnDemand,
		Version:         0,
		UpdatedAt:       s.clock.Now().UTC(),
	}
}

// GetOrgBrowserRouting handles GET /api/v1/browser/routing.
func (s *Server) GetOrgBrowserRouting(w http.ResponseWriter, r *http.Request) {
	accountID, _, ok := s.requireAccountAndAuthz(w, r, "browser_routing", "read")
	if !ok {
		return
	}

	ctx := ports.WithAccount(r.Context(), accountID)
	policy, err := s.routing.GetOrgPolicy(ctx)
	if errors.Is(err, ports.ErrNotFound) {
		def := s.defaultOrgPolicy(accountID)
		s.logOutcome(ctx, accountID, "", "get_org_browser_routing_default")
		s.writeJSON(w, http.StatusOK, toGenPolicy(def, nil, gen.BrowserRoutingPolicyScopeOrg, "", false))
		return
	}
	if err != nil {
		s.writeStoreError(w, r, accountID, "", "get_org_browser_routing", err)
		return
	}

	rules, err := s.routing.ListRules(ctx, policy.ID)
	if err != nil {
		s.writeStoreError(w, r, accountID, policy.ID, "get_org_browser_routing_rules", err)
		return
	}

	s.logOutcome(ctx, accountID, policy.ID, "get_org_browser_routing_ok")
	s.writeJSON(w, http.StatusOK, toGenPolicy(policy, rules, gen.BrowserRoutingPolicyScopeOrg, "", false))
}

// PutOrgBrowserRouting handles PUT /api/v1/browser/routing.
func (s *Server) PutOrgBrowserRouting(w http.ResponseWriter, r *http.Request, _ gen.PutOrgBrowserRoutingParams) {
	accountID, principal, ok := s.requireAccountAndAuthz(w, r, "browser_routing", "admin")
	if !ok {
		return
	}

	s.withIdempotency(w, r, func(rw http.ResponseWriter, req *http.Request) {
		var body gen.PutBrowserRoutingRequest
		if !s.decodeJSON(rw, req, &body) {
			return
		}

		policy, rules, err := validatePutRoutingRequest(body, false)
		if err != nil {
			s.writeValidationError(rw, req, err)
			return
		}

		ctx := ports.WithAccount(req.Context(), accountID)
		now := s.clock.Now().UTC()
		policy.AccountID = accountID
		policy.UpdatedAt = now

		var (
			persisted      ports.BrowserRoutingPolicy
			persistedRules []ports.BrowserRoutingRule
		)
		err = s.mutateAndAudit(ctx,
			func(preCtx context.Context) (AuditEntry, error) {
				existing, gerr := s.routing.GetOrgPolicy(preCtx)
				switch {
				case gerr == nil:
					if existing.Version != body.Version {
						return AuditEntry{}, ports.ErrConflict
					}
					policy.ID = existing.ID
				case errors.Is(gerr, ports.ErrNotFound):
					if body.Version != 0 {
						return AuditEntry{}, ports.ErrConflict
					}
					policy.ID = newULID()
				default:
					return AuditEntry{}, gerr
				}
				return s.buildAuditEntry(accountID, principal, "", "browser_routing.org.put", "org", policy.ID, "ok"), nil
			},
			func(txCtx context.Context) (AuditEntry, error) {
				existing, gerr := s.routing.GetOrgPolicy(txCtx)
				switch {
				case gerr == nil:
					if existing.Version != body.Version {
						return AuditEntry{}, ports.ErrConflict
					}
					policy.ID = existing.ID
				case errors.Is(gerr, ports.ErrNotFound):
					if body.Version != 0 {
						return AuditEntry{}, ports.ErrConflict
					}
					if policy.ID == "" {
						policy.ID = newULID()
					}
				default:
					return AuditEntry{}, gerr
				}

				if err := s.routing.PutOrgPolicy(txCtx, policy, body.Version); err != nil {
					return AuditEntry{}, err
				}

				// Re-fetch to guarantee canonical policy ID and version.
				got, gerr := s.routing.GetOrgPolicy(txCtx)
				if gerr != nil {
					return AuditEntry{}, gerr
				}

				prepared := prepareRulesForSave(accountID, got.ID, rules, now)
				if err := s.routing.ReplaceRules(txCtx, got.ID, prepared); err != nil {
					return AuditEntry{}, err
				}
				savedRules, rerr := s.routing.ListRules(txCtx, got.ID)
				if rerr != nil {
					return AuditEntry{}, rerr
				}
				persisted = got
				persistedRules = savedRules
				return s.buildAuditEntry(accountID, principal, "", "browser_routing.org.put", "org", persisted.ID, "ok"), nil
			},
		)
		if err != nil {
			s.writeStoreError(rw, req, accountID, policy.ID, "put_org_browser_routing", err)
			return
		}

		s.logOutcome(ctx, accountID, persisted.ID, "put_org_browser_routing_ok")
		s.writeJSON(rw, http.StatusOK, toGenPolicy(persisted, persistedRules, gen.BrowserRoutingPolicyScopeOrg, "", false))
	})
}

// GetBotBrowserRouting handles GET /api/v1/bots/{botId}/browser-routing.
func (s *Server) GetBotBrowserRouting(w http.ResponseWriter, r *http.Request, botID string) {
	accountID, _, ok := s.requireAccountAndAuthz(w, r, "browser_routing", "read")
	if !ok {
		return
	}
	if !s.ensureBotOwned(w, r, accountID, botID) {
		return
	}

	ctx := ports.WithAccount(r.Context(), accountID)
	policy, err := s.routing.GetBotPolicy(ctx, botID)
	if errors.Is(err, ports.ErrNotFound) {
		// Fall back to the org default marked with inherits_org_default: true and version: 0.
		orgPol, oerr := s.routing.GetOrgPolicy(ctx)
		if errors.Is(oerr, ports.ErrNotFound) {
			def := s.defaultOrgPolicy(accountID)
			def.BotID = botID
			s.logOutcome(ctx, accountID, botID, "get_bot_browser_routing_inherits_default")
			s.writeJSON(w, http.StatusOK, toGenPolicy(def, nil, gen.BrowserRoutingPolicyScopeBot, botID, true))
			return
		}
		if oerr != nil {
			s.writeStoreError(w, r, accountID, botID, "get_bot_browser_routing_org_fallback", oerr)
			return
		}
		orgRules, rerr := s.routing.ListRules(ctx, orgPol.ID)
		if rerr != nil {
			s.writeStoreError(w, r, accountID, botID, "get_bot_browser_routing_org_rules", rerr)
			return
		}
		inherited := orgPol
		inherited.ID = ""
		inherited.BotID = botID
		inherited.Version = 0
		s.logOutcome(ctx, accountID, botID, "get_bot_browser_routing_inherits_org")
		s.writeJSON(w, http.StatusOK, toGenPolicy(inherited, orgRules, gen.BrowserRoutingPolicyScopeBot, botID, true))
		return
	}
	if err != nil {
		s.writeStoreError(w, r, accountID, botID, "get_bot_browser_routing", err)
		return
	}

	rules, err := s.routing.ListRules(ctx, policy.ID)
	if err != nil {
		s.writeStoreError(w, r, accountID, policy.ID, "get_bot_browser_routing_rules", err)
		return
	}

	s.logOutcome(ctx, accountID, policy.ID, "get_bot_browser_routing_ok")
	s.writeJSON(w, http.StatusOK, toGenPolicy(policy, rules, gen.BrowserRoutingPolicyScopeBot, botID, false))
}

// PutBotBrowserRouting handles PUT /api/v1/bots/{botId}/browser-routing.
func (s *Server) PutBotBrowserRouting(w http.ResponseWriter, r *http.Request, botID string, _ gen.PutBotBrowserRoutingParams) {
	accountID, principal, ok := s.requireAccountAndAuthz(w, r, "browser_routing", "write")
	if !ok {
		return
	}

	s.withIdempotency(w, r, func(rw http.ResponseWriter, req *http.Request) {
		if !s.ensureBotOwned(rw, req, accountID, botID) {
			return
		}

		var body gen.PutBrowserRoutingRequest
		if !s.decodeJSON(rw, req, &body) {
			return
		}

		policy, rules, err := validatePutRoutingRequest(body, true)
		if err != nil {
			s.writeValidationError(rw, req, err)
			return
		}

		ctx := ports.WithAccount(req.Context(), accountID)
		now := s.clock.Now().UTC()
		policy.AccountID = accountID
		policy.BotID = botID
		policy.UpdatedAt = now

		var (
			persisted      ports.BrowserRoutingPolicy
			persistedRules []ports.BrowserRoutingRule
		)
		err = s.mutateAndAudit(ctx,
			func(preCtx context.Context) (AuditEntry, error) {
				orgPol, oerr := s.routing.GetOrgPolicy(preCtx)
				if oerr == nil {
					orgRules, rerr := s.routing.ListRules(preCtx, orgPol.ID)
					if rerr != nil {
						return AuditEntry{}, rerr
					}
					if verr := validateBotDoesNotWeakenOrgLockedRules(policy, rules, orgRules); verr != nil {
						return AuditEntry{}, verr
					}
				} else if !errors.Is(oerr, ports.ErrNotFound) {
					return AuditEntry{}, oerr
				}

				existing, gerr := s.routing.GetBotPolicy(preCtx, botID)
				switch {
				case gerr == nil:
					if existing.Version != body.Version {
						return AuditEntry{}, ports.ErrConflict
					}
					policy.ID = existing.ID
				case errors.Is(gerr, ports.ErrNotFound):
					if body.Version != 0 {
						return AuditEntry{}, ports.ErrConflict
					}
					policy.ID = newULID()
				default:
					return AuditEntry{}, gerr
				}
				return s.buildAuditEntry(accountID, principal, botID, "browser_routing.bot.put", "bot", policy.ID, "ok"), nil
			},
			func(txCtx context.Context) (AuditEntry, error) {
				// Re-enforce AC3 / D-046 inside the mutation transaction so a concurrent
				// org PUT + bot PUT cannot race around locked org rules.
				orgPol, oerr := s.routing.GetOrgPolicy(txCtx)
				if oerr == nil {
					orgRules, rerr := s.routing.ListRules(txCtx, orgPol.ID)
					if rerr != nil {
						return AuditEntry{}, rerr
					}
					if verr := validateBotDoesNotWeakenOrgLockedRules(policy, rules, orgRules); verr != nil {
						return AuditEntry{}, verr
					}
				} else if !errors.Is(oerr, ports.ErrNotFound) {
					return AuditEntry{}, oerr
				}

				existing, gerr := s.routing.GetBotPolicy(txCtx, botID)
				switch {
				case gerr == nil:
					if existing.Version != body.Version {
						return AuditEntry{}, ports.ErrConflict
					}
					policy.ID = existing.ID
				case errors.Is(gerr, ports.ErrNotFound):
					if body.Version != 0 {
						return AuditEntry{}, ports.ErrConflict
					}
					if policy.ID == "" {
						policy.ID = newULID()
					}
				default:
					return AuditEntry{}, gerr
				}

				if err := s.routing.PutBotPolicy(txCtx, policy, body.Version); err != nil {
					return AuditEntry{}, err
				}

				got, gerr := s.routing.GetBotPolicy(txCtx, botID)
				if gerr != nil {
					return AuditEntry{}, gerr
				}

				prepared := prepareRulesForSave(accountID, got.ID, rules, now)
				if err := s.routing.ReplaceRules(txCtx, got.ID, prepared); err != nil {
					return AuditEntry{}, err
				}
				savedRules, rerr := s.routing.ListRules(txCtx, got.ID)
				if rerr != nil {
					return AuditEntry{}, rerr
				}
				persisted = got
				persistedRules = savedRules
				return s.buildAuditEntry(accountID, principal, botID, "browser_routing.bot.put", "bot", persisted.ID, "ok"), nil
			},
		)
		if err != nil {
			s.writeStoreError(rw, req, accountID, botID, "put_bot_browser_routing", err)
			return
		}

		s.logOutcome(ctx, accountID, persisted.ID, "put_bot_browser_routing_ok")
		s.writeJSON(rw, http.StatusOK, toGenPolicy(persisted, persistedRules, gen.BrowserRoutingPolicyScopeBot, botID, false))
	})
}

// DeleteBotBrowserRouting handles DELETE /api/v1/bots/{botId}/browser-routing.
func (s *Server) DeleteBotBrowserRouting(w http.ResponseWriter, r *http.Request, botID string, _ gen.DeleteBotBrowserRoutingParams) {
	accountID, principal, ok := s.requireAccountAndAuthz(w, r, "browser_routing", "write")
	if !ok {
		return
	}

	s.withIdempotency(w, r, func(rw http.ResponseWriter, req *http.Request) {
		if !s.ensureBotOwned(rw, req, accountID, botID) {
			return
		}

		ctx := ports.WithAccount(req.Context(), accountID)
		err := s.mutateAndAudit(ctx,
			func(preCtx context.Context) (AuditEntry, error) {
				if _, gerr := s.routing.GetBotPolicy(preCtx, botID); gerr != nil {
					return AuditEntry{}, gerr
				}
				return s.buildAuditEntry(accountID, principal, botID, "browser_routing.bot.delete", "bot", botID, "ok"), nil
			},
			func(txCtx context.Context) (AuditEntry, error) {
				if err := s.routing.DeleteBotPolicy(txCtx, botID); err != nil {
					return AuditEntry{}, err
				}
				return s.buildAuditEntry(accountID, principal, botID, "browser_routing.bot.delete", "bot", botID, "ok"), nil
			},
		)
		if err != nil {
			s.writeStoreError(rw, req, accountID, botID, "delete_bot_browser_routing", err)
			return
		}

		s.logOutcome(ctx, accountID, botID, "delete_bot_browser_routing_ok")
		rw.WriteHeader(http.StatusNoContent)
	})
}

// PreviewBrowserRouting handles POST /api/v1/browser/routing/preview.
func (s *Server) PreviewBrowserRouting(w http.ResponseWriter, r *http.Request) {
	accountID, _, ok := s.requireAccountAndAuthz(w, r, "browser_routing", "read")
	if !ok {
		return
	}

	var body gen.BrowserRoutingPreviewRequest
	if !s.decodeJSON(w, r, &body) {
		return
	}

	cleanURL, err := validatePreviewURL(body.Url)
	if err != nil {
		s.writeValidationError(w, r, err)
		return
	}

	var botID string
	if body.BotId != nil && strings.TrimSpace(*body.BotId) != "" {
		botID = strings.TrimSpace(*body.BotId)
		if !s.ensureBotOwned(w, r, accountID, botID) {
			return
		}
	}

	var preferred ports.BrowserBackendKind
	if body.PreferredBackend != nil && strings.TrimSpace(string(*body.PreferredBackend)) != "" {
		preferred = ports.BrowserBackendKind(strings.TrimSpace(string(*body.PreferredBackend)))
		if !preferred.Valid() {
			s.writeValidationError(w, r, fieldErr("/preferred_backend", fmt.Sprintf("unsupported browser backend kind %q", *body.PreferredBackend)))
			return
		}
	}

	hostOnline := true
	if body.HostOnline != nil {
		hostOnline = *body.HostOnline
	}

	var placement, runOrigin string
	if body.Placement != nil {
		placement = strings.TrimSpace(*body.Placement)
	}
	if body.RunOrigin != nil {
		runOrigin = strings.TrimSpace(*body.RunOrigin)
	}

	ctx := ports.WithAccount(r.Context(), accountID)
	router := s.resolveRouter()
	if router == nil {
		httpx.ErrorContext(w, r.Context(), http.StatusServiceUnavailable, httpx.CodeUnavailable, errors.New("browser router unavailable"))
		return
	}

	dec, err := router.Preview(ctx, ports.RouteRequest{
		AccountID:        accountID,
		BotID:            botID,
		URL:              cleanURL,
		RunOrigin:        runOrigin,
		Placement:        placement,
		HostOnline:       hostOnline,
		PreferredBackend: preferred,
	})
	if err != nil {
		s.writeStoreError(w, r, accountID, botID, "preview_browser_routing", err)
		return
	}

	s.logOutcome(ctx, accountID, botID, "preview_browser_routing_ok")
	s.writeJSON(w, http.StatusOK, toGenPreview(dec))
}

func prepareRulesForSave(accountID, policyID string, rules []ports.BrowserRoutingRule, now time.Time) []ports.BrowserRoutingRule {
	out := make([]ports.BrowserRoutingRule, len(rules))
	for i, r := range rules {
		cp := r
		if strings.TrimSpace(cp.ID) == "" {
			cp.ID = newULID()
		}
		cp.AccountID = accountID
		cp.PolicyID = policyID
		if cp.CreatedAt.IsZero() {
			cp.CreatedAt = now
		}
		if len(r.BackendOrder) > 0 {
			cp.BackendOrder = append([]ports.BrowserBackendKind(nil), r.BackendOrder...)
		}
		out[i] = cp
	}
	sort.SliceStable(out, func(i, j int) bool {
		if out[i].Priority != out[j].Priority {
			return out[i].Priority < out[j].Priority
		}
		return out[i].ID < out[j].ID
	})
	return out
}
