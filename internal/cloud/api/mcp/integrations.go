package mcp

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/netip"
	"net/url"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/hugo-ai/hugo/api/gen"
	"github.com/hugo-ai/hugo/internal/httpx"
	"github.com/hugo-ai/hugo/internal/mcp/registry"
	"github.com/hugo-ai/hugo/internal/store/prodcap"
	permstore "github.com/hugo-ai/hugo/internal/store/teampermissions"
	"github.com/hugo-ai/hugo/pkg/ports"
	portprodcap "github.com/hugo-ai/hugo/pkg/ports/prodcap"
)

const (
	defaultDiscoveryTTL = 15 * time.Minute

	// CmdIntegrationDomainPolicyPut is the bot-side command type emitted when
	// an integration domain routing policy is updated in the cloud.
	CmdIntegrationDomainPolicyPut = "integration.domain_policy.put"
)

// ListTop20Integrations handles GET /api/v1/integrations/top20.
func (h *Handler) ListTop20Integrations(w http.ResponseWriter, r *http.Request, params gen.ListTop20IntegrationsParams) {
	acct, _, r, ok := h.authorize(w, r, "integration_policy", "read", "listTop20Integrations")
	if !ok {
		return
	}

	catFilter := strings.ToLower(strings.TrimSpace(derefString(params.Category)))
	kindFilter := strings.ToLower(strings.TrimSpace(derefString(params.ConnectorKind)))

	templates := h.catalog.ListTop20()
	items := make([]gen.IntegrationTemplate, 0, len(templates))
	for _, tpl := range templates {
		if catFilter != "" && strings.ToLower(tpl.Category) != catFilter {
			continue
		}
		if kindFilter != "" && kindFilter != "mcp" {
			continue
		}
		items = append(items, projectIntegrationTemplate(tpl))
	}

	resp := struct {
		Items []gen.IntegrationTemplate `json:"items"`
	}{
		Items: items,
	}
	h.logOutcome(r.Context(), acct, "", "ok", "listTop20Integrations")
	_ = httpx.WriteJSON(w, http.StatusOK, resp)
}

// ListKnownDirectory handles GET /api/v1/integrations/directory.
func (h *Handler) ListKnownDirectory(w http.ResponseWriter, r *http.Request, params gen.ListKnownDirectoryParams) {
	acct, _, r, ok := h.authorize(w, r, "integration_policy", "read", "listKnownDirectory")
	if !ok {
		return
	}
	if h.directory == nil {
		httpx.ErrorContext(w, r.Context(), http.StatusServiceUnavailable, httpx.CodeUnavailable, errors.New("known connector directory unavailable"))
		return
	}

	pageParams, err := httpx.ParsePageParams(r)
	if err != nil {
		h.logOutcome(r.Context(), acct, "", "invalid_page_params", "listKnownDirectory")
		httpx.FromError(w, r, err)
		return
	}

	domainFilter := normalizeDomain(derefString(params.Domain))
	if domainFilter != "" && !isValidDomain(domainFilter) {
		httpx.FromError(w, r, &httpx.FieldError{Field: "/domain", Message: "domain must be a valid DNS hostname"})
		return
	}
	kindFilter := strings.ToLower(strings.TrimSpace(derefString(params.ConnectorKind)))
	tierFilter := strings.ToLower(strings.TrimSpace(derefString(params.TrustTier)))
	vendorFilter := strings.ToLower(strings.TrimSpace(derefString(params.VendorName)))

	var items []gen.KnownConnectorDirectoryEntry
	var nextCursor string

	if domainFilter != "" {
		matched, err := h.directory.FindByDomain(r.Context(), domainFilter)
		if err != nil {
			h.logOutcome(r.Context(), acct, "", "directory_error", "listKnownDirectory")
			httpx.FromError(w, r, err)
			return
		}
		filtered := make([]gen.KnownConnectorDirectoryEntry, 0, len(matched))
		for _, entry := range matched {
			if kindFilter != "" && strings.ToLower(entry.ConnectorKind) != kindFilter {
				continue
			}
			if tierFilter != "" && strings.ToLower(entry.TrustTier) != tierFilter {
				continue
			}
			if vendorFilter != "" && strings.ToLower(entry.VendorName) != vendorFilter {
				continue
			}
			filtered = append(filtered, projectDirectoryEntry(entry))
		}
		items, nextCursor, err = paginateByKey(filtered, func(e gen.KnownConnectorDirectoryEntry) string { return e.Id }, pageParams)
		if err != nil {
			httpx.FromError(w, r, err)
			return
		}
	} else {
		filter := make(map[string]string)
		if kindFilter != "" {
			filter["connector_kind"] = kindFilter
		}
		if tierFilter != "" {
			filter["trust_tier"] = tierFilter
		}
		if params.VendorName != nil && strings.TrimSpace(*params.VendorName) != "" {
			filter["vendor_name"] = strings.TrimSpace(*params.VendorName)
		}
		page, err := h.directory.List(r.Context(), pageParams.ListOpts(filter))
		if err != nil {
			h.logOutcome(r.Context(), acct, "", "directory_error", "listKnownDirectory")
			httpx.FromError(w, r, err)
			return
		}
		items = make([]gen.KnownConnectorDirectoryEntry, 0, len(page.Items))
		for _, entry := range page.Items {
			items = append(items, projectDirectoryEntry(entry))
		}
		nextCursor = page.NextCursor
	}

	httpx.WriteNextLink(w, r, nextCursor)
	resp := struct {
		Items      []gen.KnownConnectorDirectoryEntry `json:"items"`
		NextCursor *string                            `json:"next_cursor,omitempty"`
	}{
		Items: items,
	}
	if nextCursor != "" {
		nc := nextCursor
		resp.NextCursor = &nc
	}
	h.logOutcome(r.Context(), acct, "", "ok", "listKnownDirectory")
	_ = httpx.WriteJSON(w, http.StatusOK, resp)
}

// DiscoverDomainIntegrations handles POST /api/v1/integrations/discover.
// Discovery surfaces candidates and persists tenant-scoped `discovered` rows,
// but NEVER auto-installs an integration, NEVER probes a `force_browser`
// domain, and NEVER fails open on policy lookup errors.
func (h *Handler) DiscoverDomainIntegrations(w http.ResponseWriter, r *http.Request, _ gen.DiscoverDomainIntegrationsParams) {
	acct, principal, r, ok := h.authorize(w, r, "integration_policy", "write", "discoverDomainIntegrations")
	if !ok {
		return
	}
	h.withIdempotency(w, r, acct, principal, func(w http.ResponseWriter, r *http.Request) {
		rawBody, err := decodeJSONObject(r)
		if err != nil {
			h.logOutcome(r.Context(), acct, "", "invalid_body", "discoverDomainIntegrations")
			httpx.FromError(w, r, err)
			return
		}

		domainRaw, err := optionalStringField(rawBody, "domain")
		if err != nil {
			httpx.FromError(w, r, err)
			return
		}
		urlRaw, err := optionalStringField(rawBody, "url")
		if err != nil {
			httpx.FromError(w, r, err)
			return
		}
		botID, err := optionalStringField(rawBody, "bot_id")
		if err != nil {
			httpx.FromError(w, r, err)
			return
		}
		if botID != "" {
			if !h.validateTargetBot(w, r, acct, principal, botID, "/bot_id", "integration_policy", "write", "discoverDomainIntegrations") {
				return
			}
		}

		domain := normalizeDomain(domainRaw)
		if domain == "" && urlRaw != "" {
			domain = normalizeDomainFromURL(urlRaw)
		}
		if domain == "" || !isValidDomain(domain) {
			httpx.FromError(w, r, &httpx.FieldError{Field: "/domain", Message: "valid DNS hostname is required"})
			return
		}

		routingMode := gen.IntegrationDiscoverResponseRoutingModeAskOnDiscover
		var policyReason string
		var deniedSet map[string]struct{}

		if h.domainPolicies != nil {
			pol, pErr := h.lookupDomainPolicy(r.Context(), botID, domain)
			if pErr != nil && !errors.Is(pErr, ports.ErrNotFound) {
				h.logOutcome(r.Context(), acct, botID, "policy_lookup_error", "discoverDomainIntegrations")
				httpx.FromError(w, r, pErr)
				return
			}
			if pErr == nil {
				routingMode = gen.IntegrationDiscoverResponseRoutingMode(pol.RoutingMode)
				if pol.Reason != nil {
					policyReason = *pol.Reason
				}
				deniedSet = stringSetFromJSON(pol.DeniedConnectors)
			}
		}

		now := h.clock.Now().UTC()
		discovered := make([]prodcap.DiscoveredIntegration, 0)
		seenEndpoints := make(map[string]struct{})

		addCandidate := func(row prodcap.DiscoveredIntegration) {
			key := row.Protocol + "|" + row.EndpointURL
			if _, dup := seenEndpoints[key]; dup {
				return
			}
			seenEndpoints[key] = struct{}{}
			discovered = append(discovered, row)
		}

		// Skip all directory, catalog, and live detector probes when the
		// domain policy mandates force_browser.
		if routingMode != gen.IntegrationDiscoverResponseRoutingModeForceBrowser {
			// 1. Signed global directory matches.
			if h.directory != nil {
				if entries, dErr := h.directory.FindByDomain(r.Context(), domain); dErr == nil {
					for _, entry := range entries {
						if isConnectorDenied(deniedSet, entry.ID, entry.ConnectorKind, entry.VendorName) {
							continue
						}
						metaJSON, _ := json.Marshal(map[string]any{
							"vendor_name":    entry.VendorName,
							"connector_kind": entry.ConnectorKind,
							"directory_id":   entry.ID,
							"auth_method":    entry.AuthMethod,
							"transport":      entry.Transport,
						})
						addCandidate(prodcap.DiscoveredIntegration{
							ID:             prodcap.NewULID(),
							AccountID:      acct,
							Domain:         domain,
							Protocol:       string(portprodcap.ProtocolCloudDirectory),
							EndpointURL:    entry.EndpointURL,
							OriginVerified: true,
							TrustTier:      entry.TrustTier,
							Status:         string(portprodcap.DiscoveryStatusDiscovered),
							Metadata:       prodcap.JSONText(metaJSON),
							DiscoveredAt:   now,
							ExpiresAt:      now.Add(defaultDiscoveryTTL),
						})
					}
				}
			}

			// 2. Top-20 built-in catalog matches for this domain.
			for _, tpl := range h.catalog.ListTop20() {
				if !templateMatchesDomain(tpl, domain) {
					continue
				}
				if isConnectorDenied(deniedSet, tpl.ID, "mcp", tpl.DisplayName) {
					continue
				}
				metaJSON, _ := json.Marshal(map[string]any{
					"vendor_name":    tpl.DisplayName,
					"connector_kind": "mcp",
					"template_id":    tpl.ID,
					"auth_method":    tpl.AuthMode,
					"transport":      string(tpl.Transport),
				})
				addCandidate(prodcap.DiscoveredIntegration{
					ID:             prodcap.NewULID(),
					AccountID:      acct,
					Domain:         domain,
					Protocol:       string(portprodcap.ProtocolCloudDirectory),
					EndpointURL:    tpl.DefaultURL,
					OriginVerified: true,
					TrustTier:      "official",
					Status:         string(portprodcap.DiscoveryStatusDiscovered),
					Metadata:       prodcap.JSONText(metaJSON),
					DiscoveredAt:   now,
					ExpiresAt:      now.Add(defaultDiscoveryTTL),
				})
			}

			// 3. Injected live/fake discovery detectors (DNS TXT/SRV, well-known, etc.).
			for _, det := range h.detectors {
				if det == nil {
					continue
				}
				cands, dErr := det.Detect(r.Context(), domain)
				if dErr != nil {
					continue
				}
				for _, c := range cands {
					if !c.Protocol.Valid() || strings.TrimSpace(c.EndpointURL) == "" {
						continue
					}
					if isConnectorDenied(deniedSet, c.VendorName, "mcp") {
						continue
					}
					tier := strings.TrimSpace(c.TrustTier)
					if tier == "" {
						tier = "unverified"
					}
					ttl := c.TTL
					if ttl <= 0 {
						ttl = defaultDiscoveryTTL
					}
					metaMap := map[string]any{
						"detector":       det.Name(),
						"connector_kind": "mcp",
					}
					if c.VendorName != "" {
						metaMap["vendor_name"] = c.VendorName
					}
					for k, v := range c.Metadata {
						metaMap[k] = v
					}
					metaJSON, _ := json.Marshal(metaMap)
					addCandidate(prodcap.DiscoveredIntegration{
						ID:             prodcap.NewULID(),
						AccountID:      acct,
						Domain:         domain,
						Protocol:       string(c.Protocol),
						EndpointURL:    strings.TrimSpace(c.EndpointURL),
						OriginVerified: c.OriginVerified,
						DNSSECValid:    c.DNSSECValid,
						TrustTier:      tier,
						Status:         string(portprodcap.DiscoveryStatusDiscovered),
						Metadata:       prodcap.JSONText(metaJSON),
						DiscoveredAt:   now,
						ExpiresAt:      now.Add(ttl),
					})
				}
			}
		}

		// Persist tenant-scoped discovery records and audit atomically.
		items := make([]gen.DiscoveredIntegration, 0, len(discovered))
		if err := h.runInIntegrationsTx(r.Context(), func(txCtx context.Context) error {
			for _, row := range discovered {
				if h.discoveries != nil {
					if err := h.discoveries.Put(txCtx, row); err != nil {
						return err
					}
				}
			}
			return h.appendAudit(txCtx, acct, "integration.discover", "integration_domain", domain, "allow")
		}); err != nil {
			h.logOutcome(r.Context(), acct, botID, "discovery_put_error", "discoverDomainIntegrations")
			httpx.FromError(w, r, err)
			return
		}
		for _, row := range discovered {
			items = append(items, projectDiscoveredIntegration(row, botID))
		}

		resp := gen.IntegrationDiscoverResponse{
			Domain:      domain,
			RoutingMode: routingMode,
			AutoInstall: false,
			Items:       items,
		}
		if policyReason != "" {
			resp.PolicyReason = &policyReason
		}

		h.logOutcome(r.Context(), acct, botID, "ok", "discoverDomainIntegrations")
		_ = httpx.WriteJSON(w, http.StatusOK, resp)
	})
}

// DecideDiscoveredIntegration handles POST /api/v1/integrations/discover/{id}:decide.
func (h *Handler) DecideDiscoveredIntegration(w http.ResponseWriter, r *http.Request, id string, params gen.DecideDiscoveredIntegrationParams) {
	acct, principal, r, ok := h.authorize(w, r, "integration_policy", "write", "decideDiscoveredIntegration")
	if !ok {
		return
	}
	h.withIdempotency(w, r, acct, principal, func(w http.ResponseWriter, r *http.Request) {
		if h.discoveries == nil {
			httpx.ErrorContext(w, r.Context(), http.StatusServiceUnavailable, httpx.CodeUnavailable, errors.New("discovered integrations store unavailable"))
			return
		}

		recID := strings.TrimSpace(id)
		row, err := h.discoveries.Get(r.Context(), recID)
		if err != nil {
			if errors.Is(err, ports.ErrNotFound) {
				h.rejectCrossTenant(w, r, principal, "integration_policy", "write", "decideDiscoveredIntegration")
				return
			}
			h.logOutcome(r.Context(), acct, "", "get_error", "decideDiscoveredIntegration")
			httpx.FromError(w, r, err)
			return
		}
		if row.AccountID != acct {
			h.rejectCrossTenant(w, r, principal, "integration_policy", "write", "decideDiscoveredIntegration")
			return
		}

		rawBody, err := decodeJSONObject(r)
		if err != nil {
			h.logOutcome(r.Context(), acct, "", "invalid_body", "decideDiscoveredIntegration")
			httpx.FromError(w, r, err)
			return
		}

		decisionRaw, err := optionalStringField(rawBody, "decision")
		if err != nil {
			httpx.FromError(w, r, err)
			return
		}
		if decisionRaw == "" {
			httpx.FromError(w, r, &httpx.FieldError{Field: "/decision", Message: "decision is required (approve, deny, or deny_and_force_browser)"})
			return
		}
		decision := strings.ToLower(decisionRaw)
		var nextStatus portprodcap.DiscoveryStatus
		switch decision {
		case "approve":
			if st := h.resolveTeamPermissions(); st != nil {
				eff, pErr := st.EffectivePolicy(r.Context(), acct)
				if pErr != nil {
					h.logOutcome(r.Context(), acct, "", "team_permissions_error", "decideDiscoveredIntegration")
					httpx.ErrorContext(w, r.Context(), http.StatusInternalServerError, httpx.CodeInternal, errors.New("failed to evaluate team permissions policy"))
					return
				}
				if eff.Enforced && !eff.AllowPersonalIntegrations {
					h.logOutcome(r.Context(), acct, "", permstore.CodePersonalIntegrationsDisabled, "decideDiscoveredIntegration")
					httpx.ErrorContext(w, r.Context(), http.StatusForbidden, permstore.CodePersonalIntegrationsDisabled, errors.New("personal integrations are disabled by Team Permissions"))
					return
				}
			}
			nextStatus = portprodcap.DiscoveryStatusApproved
		case "deny", "deny_and_force_browser":
			nextStatus = portprodcap.DiscoveryStatusDenied
		default:
			httpx.FromError(w, r, &httpx.FieldError{
				Field:   "/decision",
				Message: fmt.Sprintf("invalid decision %q; expected approve, deny, or deny_and_force_browser", decisionRaw),
			})
			return
		}

		reason, err := optionalStringField(rawBody, "reason")
		if err != nil {
			httpx.FromError(w, r, err)
			return
		}
		botID, err := optionalStringField(rawBody, "bot_id")
		if err != nil {
			httpx.FromError(w, r, err)
			return
		}
		if botID != "" {
			if !h.validateTargetBot(w, r, acct, principal, botID, "/bot_id", "integration_policy", "write", "decideDiscoveredIntegration") {
				return
			}
		}

		if decision == "deny_and_force_browser" && h.domainPolicies == nil {
			httpx.ErrorContext(w, r.Context(), http.StatusServiceUnavailable, httpx.CodeUnavailable, errors.New("integration domain policy store unavailable"))
			return
		}
		var targets []string
		if decision == "deny_and_force_browser" {
			targets = h.resolveActiveDevicesForAccount(r.Context(), acct, botID)
		}

		priorDiscovery := row
		row.Status = string(nextStatus)
		var updatedPolicy *gen.IntegrationDomainPolicy
		var polRow prodcap.IntegrationDomainPolicy
		var priorPolicy prodcap.IntegrationDomainPolicy
		var hadPriorPolicy bool

		var unlock func()
		if decision == "deny_and_force_browser" {
			unlock = h.lockDomainPolicy(acct, normalizeDomain(row.Domain))
			defer unlock()
		}

		if err := h.runInIntegrationsTx(r.Context(), func(txCtx context.Context) error {
			if err := h.discoveries.Put(txCtx, row); err != nil {
				return err
			}
			if decision == "deny_and_force_browser" {
				domain := normalizeDomain(row.Domain)
				connectorID := connectorKeyFromDiscovery(row)
				denied := nonEmptySlice(connectorID)
				mergedReason := reason

				// Merge and preserve existing denied_connectors on the same
				// exact scope instead of clobbering prior connector denials.
				existing, found, fErr := h.findExactPolicy(txCtx, acct, botID, domain)
				if fErr != nil {
					return fErr
				}
				var existingID string
				if found {
					existingID = existing.ID
					merged := append(stringSliceFromJSON(existing.DeniedConnectors), denied...)
					denied = normalizeStringList(merged)
					if mergedReason == "" && existing.Reason != nil {
						mergedReason = strings.TrimSpace(*existing.Reason)
					}
				}

				var pErr error
				polRow, priorPolicy, hadPriorPolicy, pErr = h.upsertDomainPolicyLocked(txCtx, acct, domainPolicyInput{
					id:                 existingID,
					botID:              botID,
					domain:             domain,
					routingMode:        string(portprodcap.RoutingModeForceBrowser),
					deniedConnectors:   denied,
					approvedConnectors: nil,
					reason:             mergedReason,
				})
				if pErr != nil {
					return pErr
				}
				projected := projectDomainPolicy(polRow)
				updatedPolicy = &projected
			}
			return h.appendAudit(txCtx, acct, "integration.discover.decide", "discovered_integration", row.ID, decision)
		}); err != nil {
			h.logOutcome(r.Context(), acct, botID, "put_error", "decideDiscoveredIntegration")
			httpx.FromError(w, r, err)
			return
		}

		if decision == "deny_and_force_browser" && len(targets) > 0 && h.commands != nil {
			payload, mErr := json.Marshal(PutDomainPolicyCommand{
				IdempotencyKey: idemKeyString(params.IdempotencyKey),
				Policy:         polRow,
			})
			var qErr error
			if mErr != nil {
				qErr = mErr
			} else {
				_, qErr = h.enqueueCommandsToDevices(r.Context(), targets, CmdIntegrationDomainPolicyPut, payload)
			}
			if qErr != nil {
				cleanupCtx, cancel := context.WithTimeout(ports.WithAccount(context.WithoutCancel(r.Context()), acct), 5*time.Second)
				defer cancel()
				_ = h.runInIntegrationsTx(cleanupCtx, func(txCtx context.Context) error {
					if err := h.discoveries.Put(txCtx, priorDiscovery); err != nil {
						return err
					}
					if hadPriorPolicy {
						return h.domainPolicies.Put(txCtx, priorPolicy)
					}
					if polRow.ID != "" {
						return h.domainPolicies.Delete(txCtx, polRow.ID)
					}
					return nil
				})
				h.logOutcome(r.Context(), acct, botID, "enqueue_error", "decideDiscoveredIntegration")
				httpx.FromError(w, r, qErr)
				return
			}
		}

		resp := gen.IntegrationDecisionResponse{
			Integration: projectDiscoveredIntegration(row, botID),
			Policy:      updatedPolicy,
		}
		h.logOutcome(r.Context(), acct, botID, "ok", "decideDiscoveredIntegration")
		_ = httpx.WriteJSON(w, http.StatusOK, resp)
	})
}

// ListDomainPolicies handles GET /api/v1/integrations/domain-policies.
func (h *Handler) ListDomainPolicies(w http.ResponseWriter, r *http.Request, params gen.ListDomainPoliciesParams) {
	acct, principal, r, ok := h.authorize(w, r, "integration_policy", "read", "listDomainPolicies")
	if !ok {
		return
	}
	if h.domainPolicies == nil {
		httpx.ErrorContext(w, r.Context(), http.StatusServiceUnavailable, httpx.CodeUnavailable, errors.New("integration domain policy store unavailable"))
		return
	}

	pageParams, err := httpx.ParsePageParams(r)
	if err != nil {
		h.logOutcome(r.Context(), acct, "", "invalid_page_params", "listDomainPolicies")
		httpx.FromError(w, r, err)
		return
	}

	filter := make(map[string]string)
	if params.Domain != nil && strings.TrimSpace(*params.Domain) != "" {
		dom := normalizeDomain(*params.Domain)
		if !isValidDomain(dom) {
			httpx.FromError(w, r, &httpx.FieldError{Field: "/domain", Message: "domain must be a valid DNS hostname"})
			return
		}
		filter["domain"] = dom
	}
	if params.BotId != nil && strings.TrimSpace(*params.BotId) != "" {
		botID := strings.TrimSpace(*params.BotId)
		if !h.validateTargetBot(w, r, acct, principal, botID, "/bot_id", "integration_policy", "read", "listDomainPolicies") {
			return
		}
		filter["bot_id"] = botID
	}
	if params.RoutingMode != nil && strings.TrimSpace(string(*params.RoutingMode)) != "" {
		rm := portprodcap.RoutingMode(strings.TrimSpace(string(*params.RoutingMode)))
		if !rm.Valid() {
			httpx.FromError(w, r, &httpx.FieldError{
				Field:   "/routing_mode",
				Message: fmt.Sprintf("invalid routing_mode %q", *params.RoutingMode),
			})
			return
		}
		filter["routing_mode"] = string(rm)
	}

	page, err := h.domainPolicies.List(r.Context(), pageParams.ListOpts(filter))
	if err != nil {
		h.logOutcome(r.Context(), acct, "", "list_error", "listDomainPolicies")
		httpx.FromError(w, r, err)
		return
	}

	items := make([]gen.IntegrationDomainPolicy, 0, len(page.Items))
	for _, row := range page.Items {
		if row.AccountID != acct {
			continue
		}
		items = append(items, projectDomainPolicy(row))
	}

	httpx.WriteNextLink(w, r, page.NextCursor)
	resp := struct {
		Items      []gen.IntegrationDomainPolicy `json:"items"`
		NextCursor *string                       `json:"next_cursor,omitempty"`
	}{
		Items: items,
	}
	if page.NextCursor != "" {
		nc := page.NextCursor
		resp.NextCursor = &nc
	}
	h.logOutcome(r.Context(), acct, "", "ok", "listDomainPolicies")
	_ = httpx.WriteJSON(w, http.StatusOK, resp)
}

// PutDomainRoutingPolicy handles PUT /api/v1/integrations/domain-policies.
func (h *Handler) PutDomainRoutingPolicy(w http.ResponseWriter, r *http.Request, params gen.PutDomainRoutingPolicyParams) {
	acct, principal, r, ok := h.authorize(w, r, "integration_policy", "admin", "putDomainRoutingPolicy")
	if !ok {
		return
	}
	h.withIdempotency(w, r, acct, principal, func(w http.ResponseWriter, r *http.Request) {
		if h.domainPolicies == nil {
			httpx.ErrorContext(w, r.Context(), http.StatusServiceUnavailable, httpx.CodeUnavailable, errors.New("integration domain policy store unavailable"))
			return
		}

		rawBody, err := decodeJSONObject(r)
		if err != nil {
			h.logOutcome(r.Context(), acct, "", "invalid_body", "putDomainRoutingPolicy")
			httpx.FromError(w, r, err)
			return
		}

		in, err := parsePutDomainPolicyInput(rawBody)
		if err != nil {
			h.logOutcome(r.Context(), acct, "", "validation_failed", "putDomainRoutingPolicy")
			httpx.FromError(w, r, err)
			return
		}

		// CR-036 fail-closed Team Permissions enforcement for personal integrations.
		if in.routingMode != string(portprodcap.RoutingModeForceBrowser) || len(in.approvedConnectors) > 0 {
			if st := h.resolveTeamPermissions(); st != nil {
				eff, pErr := st.EffectivePolicy(r.Context(), acct)
				if pErr != nil {
					h.logOutcome(r.Context(), acct, in.botID, "team_permissions_error", "putDomainRoutingPolicy")
					httpx.ErrorContext(w, r.Context(), http.StatusInternalServerError, httpx.CodeInternal, errors.New("failed to evaluate team permissions policy"))
					return
				}
				if eff.Enforced && !eff.AllowPersonalIntegrations {
					h.logOutcome(r.Context(), acct, in.botID, permstore.CodePersonalIntegrationsDisabled, "putDomainRoutingPolicy")
					httpx.ErrorContext(w, r.Context(), http.StatusForbidden, permstore.CodePersonalIntegrationsDisabled, errors.New("personal integrations are disabled by Team Permissions"))
					return
				}
			}
		}

		if in.botID != "" {
			if !h.validateTargetBot(w, r, acct, principal, in.botID, "/bot_id", "integration_policy", "admin", "putDomainRoutingPolicy") {
				return
			}
		}
		targets := h.resolveActiveDevicesForAccount(r.Context(), acct, in.botID)

		unlock := h.lockDomainPolicy(acct, in.domain)
		defer unlock()

		var row prodcap.IntegrationDomainPolicy
		var priorPolicy prodcap.IntegrationDomainPolicy
		var hadPrior bool
		if err := h.runInIntegrationsTx(r.Context(), func(txCtx context.Context) error {
			var uErr error
			row, priorPolicy, hadPrior, uErr = h.upsertDomainPolicyLocked(txCtx, acct, in)
			if uErr != nil {
				return uErr
			}
			return h.appendAudit(txCtx, acct, "integration.domain_policy.put", "integration_domain_policy", row.ID, row.RoutingMode)
		}); err != nil {
			if errors.Is(err, errCrossTenantAccess) {
				h.rejectCrossTenant(w, r, principal, "integration_policy", "admin", "putDomainRoutingPolicy")
				return
			}
			h.logOutcome(r.Context(), acct, in.botID, "put_error", "putDomainRoutingPolicy")
			httpx.FromError(w, r, err)
			return
		}

		if len(targets) > 0 && h.commands != nil {
			payload, mErr := json.Marshal(PutDomainPolicyCommand{
				IdempotencyKey: idemKeyString(params.IdempotencyKey),
				Policy:         row,
			})
			var qErr error
			if mErr != nil {
				qErr = mErr
			} else {
				_, qErr = h.enqueueCommandsToDevices(r.Context(), targets, CmdIntegrationDomainPolicyPut, payload)
			}
			if qErr != nil {
				cleanupCtx, cancel := context.WithTimeout(ports.WithAccount(context.WithoutCancel(r.Context()), acct), 5*time.Second)
				defer cancel()
				_ = h.runInIntegrationsTx(cleanupCtx, func(txCtx context.Context) error {
					if hadPrior {
						return h.domainPolicies.Put(txCtx, priorPolicy)
					}
					return h.domainPolicies.Delete(txCtx, row.ID)
				})
				h.logOutcome(r.Context(), acct, in.botID, "enqueue_error", "putDomainRoutingPolicy")
				httpx.FromError(w, r, qErr)
				return
			}
		}

		h.logOutcome(r.Context(), acct, in.botID, "ok", "putDomainRoutingPolicy")
		_ = httpx.WriteJSON(w, http.StatusOK, projectDomainPolicy(row))
	})
}

type domainPolicyInput struct {
	id                 string
	botID              string
	domain             string
	routingMode        string
	deniedConnectors   []string
	approvedConnectors []string
	reason             string
}

func parsePutDomainPolicyInput(body map[string]any) (domainPolicyInput, error) {
	var in domainPolicyInput

	if raw, exists := body["id"]; exists && raw != nil {
		s, ok := raw.(string)
		if !ok || !isValidULID(strings.TrimSpace(s)) {
			return in, &httpx.FieldError{Field: "/id", Message: "id must be a 26-character Crockford Base32 ULID"}
		}
		in.id = strings.TrimSpace(s)
	}
	if raw, exists := body["bot_id"]; exists && raw != nil {
		s, ok := raw.(string)
		if !ok {
			return in, &httpx.FieldError{Field: "/bot_id", Message: "bot_id must be a string"}
		}
		s = strings.TrimSpace(s)
		if s != "" && !isValidULID(s) {
			return in, &httpx.FieldError{Field: "/bot_id", Message: "bot_id must be a 26-character Crockford Base32 ULID"}
		}
		in.botID = s
	}

	domainRaw, err := optionalStringField(body, "domain")
	if err != nil {
		return in, err
	}
	if domainRaw == "" {
		return in, &httpx.FieldError{Field: "/domain", Message: "domain is required"}
	}
	in.domain = normalizeDomain(domainRaw)
	if !isValidDomain(in.domain) {
		return in, &httpx.FieldError{Field: "/domain", Message: "domain must be a valid DNS hostname"}
	}

	modeRaw, err := optionalStringField(body, "routing_mode")
	if err != nil {
		return in, err
	}
	if modeRaw == "" {
		return in, &httpx.FieldError{Field: "/routing_mode", Message: "routing_mode is required"}
	}
	rm := portprodcap.RoutingMode(modeRaw)
	if !rm.Valid() {
		return in, &httpx.FieldError{
			Field:   "/routing_mode",
			Message: fmt.Sprintf("invalid routing_mode %q; expected digital_preferred, ask_on_discover, force_browser, or digital_only", modeRaw),
		}
	}
	in.routingMode = string(rm)

	if raw, exists := body["denied_connectors"]; exists && raw != nil {
		arr, err := parseStringSliceField("/denied_connectors", raw)
		if err != nil {
			return in, err
		}
		in.deniedConnectors = normalizeStringList(arr)
	}
	if raw, exists := body["approved_connectors"]; exists && raw != nil {
		arr, err := parseStringSliceField("/approved_connectors", raw)
		if err != nil {
			return in, err
		}
		in.approvedConnectors = normalizeStringList(arr)
	}
	if err := validateConnectorPolicyLists(in.routingMode, in.approvedConnectors, in.deniedConnectors); err != nil {
		return in, err
	}
	if raw, exists := body["reason"]; exists && raw != nil {
		s, ok := raw.(string)
		if !ok {
			return in, &httpx.FieldError{Field: "/reason", Message: "reason must be a string"}
		}
		in.reason = strings.TrimSpace(s)
	}
	return in, nil
}

func validateConnectorPolicyLists(routingMode string, approved, denied []string) error {
	if routingMode == string(portprodcap.RoutingModeForceBrowser) && len(approved) > 0 {
		return &httpx.FieldError{
			Field:   "/approved_connectors",
			Message: "approved_connectors cannot be set when routing_mode is force_browser",
		}
	}
	if len(approved) == 0 || len(denied) == 0 {
		return nil
	}
	deniedSet := make(map[string]struct{}, len(denied))
	for _, d := range denied {
		deniedSet[strings.ToLower(strings.TrimSpace(d))] = struct{}{}
	}
	for _, a := range approved {
		norm := strings.ToLower(strings.TrimSpace(a))
		if _, overlap := deniedSet[norm]; overlap {
			return &httpx.FieldError{
				Field:   "/approved_connectors",
				Message: fmt.Sprintf("connector %q cannot appear in both approved_connectors and denied_connectors", norm),
			}
		}
	}
	return nil
}

func (h *Handler) lockDomainPolicy(acct, domain string) func() {
	key := acct + "\x00" + normalizeDomain(domain)
	h.domainLocksMu.Lock()
	if h.domainPolicyMu == nil {
		h.domainPolicyMu = make(map[string]*sync.Mutex)
	}
	mu, ok := h.domainPolicyMu[key]
	if !ok {
		mu = &sync.Mutex{}
		h.domainPolicyMu[key] = mu
	}
	h.domainLocksMu.Unlock()
	mu.Lock()
	return mu.Unlock
}

func (h *Handler) lookupDomainPolicy(ctx context.Context, botID, domain string) (prodcap.IntegrationDomainPolicy, error) {
	if h.domainPolicies == nil {
		return prodcap.IntegrationDomainPolicy{}, ports.ErrNotFound
	}
	cur := normalizeDomain(domain)
	for cur != "" && strings.Contains(cur, ".") {
		pol, err := h.domainPolicies.LookupByDomain(ctx, botID, cur)
		if err == nil {
			return pol, nil
		}
		if !errors.Is(err, ports.ErrNotFound) {
			return prodcap.IntegrationDomainPolicy{}, err
		}
		idx := strings.IndexByte(cur, '.')
		if idx < 0 || idx+1 >= len(cur) {
			break
		}
		cur = cur[idx+1:]
	}
	return prodcap.IntegrationDomainPolicy{}, ports.ErrNotFound
}

func (h *Handler) upsertDomainPolicyLocked(ctx context.Context, acct string, in domainPolicyInput) (prodcap.IntegrationDomainPolicy, prodcap.IntegrationDomainPolicy, bool, error) {
	id := in.id
	var prior prodcap.IntegrationDomainPolicy
	var hadPrior bool
	if id != "" {
		// Explicit ID update must target a row owned by this tenant; never leak
		// another tenant's policy ID.
		existing, err := h.domainPolicies.Get(ctx, id)
		if err != nil {
			if errors.Is(err, ports.ErrNotFound) {
				return prodcap.IntegrationDomainPolicy{}, prior, false, errCrossTenantAccess
			}
			return prodcap.IntegrationDomainPolicy{}, prior, false, err
		}
		if existing.AccountID != acct {
			return prodcap.IntegrationDomainPolicy{}, prior, false, errCrossTenantAccess
		}
		prior = existing
		hadPrior = true
	} else {
		// Reuse existing ID for the exact (account_id, bot_id, domain) scope so
		// repeated PUTs upsert cleanly against uq_integration_domain_policies_scope.
		existing, found, err := h.findExactPolicy(ctx, acct, in.botID, in.domain)
		if err != nil {
			return prodcap.IntegrationDomainPolicy{}, prior, false, err
		}
		if found {
			id = existing.ID
			prior = existing
			hadPrior = true
		} else {
			id = prodcap.NewULID()
		}
	}

	deniedJSON, err := json.Marshal(nonNilSlice(in.deniedConnectors))
	if err != nil {
		return prodcap.IntegrationDomainPolicy{}, prior, hadPrior, err
	}
	approvedJSON, err := json.Marshal(nonNilSlice(in.approvedConnectors))
	if err != nil {
		return prodcap.IntegrationDomainPolicy{}, prior, hadPrior, err
	}

	row := prodcap.IntegrationDomainPolicy{
		ID:                 id,
		AccountID:          acct,
		Domain:             in.domain,
		RoutingMode:        in.routingMode,
		DeniedConnectors:   prodcap.JSONText(deniedJSON),
		ApprovedConnectors: prodcap.JSONText(approvedJSON),
		UpdatedBy:          h.actorSubject(ctx, acct),
		UpdatedAt:          h.clock.Now().UTC(),
	}
	if in.botID != "" {
		b := in.botID
		row.BotID = &b
	}
	if in.reason != "" {
		rs := in.reason
		row.Reason = &rs
	}

	// Preserve same-tenant ports.ErrConflict (409 Conflict) — cross-tenant
	// explicit IDs were already rejected above with errCrossTenantAccess (404).
	if err := h.domainPolicies.Put(ctx, row); err != nil {
		return prodcap.IntegrationDomainPolicy{}, prior, hadPrior, err
	}
	return row, prior, hadPrior, nil
}

// findExactPolicy paginates through all pages matching domain/botID so exact
// scope lookup never silently truncates at 100 policies.
func (h *Handler) findExactPolicy(ctx context.Context, acct, botID, domain string) (prodcap.IntegrationDomainPolicy, bool, error) {
	filter := map[string]string{"domain": domain}
	if botID != "" {
		filter["bot_id"] = botID
	}
	var cursor string
	seenCursors := make(map[string]struct{})
	for {
		page, err := h.domainPolicies.List(ctx, ports.ListOpts{
			Limit:  100,
			Cursor: cursor,
			Filter: filter,
		})
		if err != nil {
			return prodcap.IntegrationDomainPolicy{}, false, err
		}
		for _, row := range page.Items {
			if row.AccountID != acct || normalizeDomain(row.Domain) != domain {
				continue
			}
			rowBot := ""
			if row.BotID != nil {
				rowBot = strings.TrimSpace(*row.BotID)
			}
			if rowBot == botID {
				return row, true, nil
			}
		}
		if page.NextCursor == "" {
			return prodcap.IntegrationDomainPolicy{}, false, nil
		}
		if _, dup := seenCursors[page.NextCursor]; dup {
			return prodcap.IntegrationDomainPolicy{}, false, nil
		}
		seenCursors[page.NextCursor] = struct{}{}
		cursor = page.NextCursor
	}
}

// --- Projection & domain helpers ---

func projectIntegrationTemplate(tpl registry.ConnectorTemplate) gen.IntegrationTemplate {
	tr := string(tpl.Transport)
	ro := string(tpl.DefaultRunsOn)
	u := tpl.DefaultURL
	summary := tpl.Description
	out := gen.IntegrationTemplate{
		Id:               tpl.ID,
		VendorName:       tpl.DisplayName,
		Category:         tpl.Category,
		ConnectorKind:    "mcp",
		Domains:          slices.Clone(tpl.Domains),
		DefaultTransport: &tr,
		DefaultRunsOn:    &ro,
		AuthMethod:       tpl.AuthMode,
		TrustTier:        "official",
		Summary:          &summary,
	}
	if u != "" {
		out.DefaultUrl = &u
	}
	if len(tpl.RequiredSecrets) > 0 {
		keys := make([]string, 0, len(tpl.RequiredSecrets))
		for _, req := range tpl.RequiredSecrets {
			if strings.TrimSpace(req.Name) != "" {
				keys = append(keys, req.Name)
			}
		}
		if len(keys) > 0 {
			if tpl.Transport == registry.TransportStdio {
				out.RequiredEnvKeys = &keys
			} else {
				out.RequiredHeaderKeys = &keys
			}
		}
	}
	return out
}

func projectDirectoryEntry(entry prodcap.KnownConnectorEntry) gen.KnownConnectorDirectoryEntry {
	out := gen.KnownConnectorDirectoryEntry{
		Id:            entry.ID,
		Domain:        entry.DomainPattern,
		VendorName:    entry.VendorName,
		ConnectorKind: entry.ConnectorKind,
		TrustTier:     entry.TrustTier,
	}
	if entry.EndpointURL != "" {
		u := redactURLForDisplay(entry.EndpointURL)
		out.EndpointUrl = &u
	}
	if entry.AuthMethod != "" {
		am := []string{entry.AuthMethod}
		out.AuthMethods = &am
	}
	if caps := stringSliceFromJSON(entry.Capabilities); len(caps) > 0 {
		out.Capabilities = &caps
	}
	if !entry.UpdatedAt.IsZero() {
		ts := entry.UpdatedAt.UTC()
		out.UpdatedAt = &ts
	}
	return out
}

func projectDiscoveredIntegration(row prodcap.DiscoveredIntegration, botID string) gen.DiscoveredIntegration {
	meta := mapFromJSON(row.Metadata)
	kind := "mcp"
	if k, ok := meta["connector_kind"].(string); ok && strings.TrimSpace(k) != "" {
		kind = strings.TrimSpace(k)
	}
	source := row.Protocol
	out := gen.DiscoveredIntegration{
		Id:              row.ID,
		Domain:          row.Domain,
		ConnectorKind:   kind,
		TrustTier:       row.TrustTier,
		DiscoverySource: &source,
		Status:          gen.DiscoveredIntegrationStatus(row.Status),
	}
	if botID != "" {
		b := botID
		out.BotId = &b
	}
	if row.EndpointURL != "" {
		u := redactURLForDisplay(row.EndpointURL)
		out.EndpointUrl = &u
	}
	if len(meta) > 0 {
		out.Metadata = &meta
	}
	if !row.DiscoveredAt.IsZero() {
		ts := row.DiscoveredAt.UTC()
		out.DiscoveredAt = &ts
	}
	if !row.ExpiresAt.IsZero() {
		ts := row.ExpiresAt.UTC()
		out.ExpiresAt = &ts
	}
	return out
}

func projectDomainPolicy(row prodcap.IntegrationDomainPolicy) gen.IntegrationDomainPolicy {
	out := gen.IntegrationDomainPolicy{
		Id:          row.ID,
		Domain:      row.Domain,
		RoutingMode: gen.IntegrationDomainPolicyRoutingMode(row.RoutingMode),
	}
	if row.BotID != nil && strings.TrimSpace(*row.BotID) != "" {
		b := strings.TrimSpace(*row.BotID)
		out.BotId = &b
	}
	if denied := stringSliceFromJSON(row.DeniedConnectors); len(denied) > 0 {
		out.DeniedConnectors = &denied
	}
	if approved := stringSliceFromJSON(row.ApprovedConnectors); len(approved) > 0 {
		out.ApprovedConnectors = &approved
	}
	if row.Reason != nil && strings.TrimSpace(*row.Reason) != "" {
		rs := strings.TrimSpace(*row.Reason)
		out.Reason = &rs
	}
	if strings.TrimSpace(row.UpdatedBy) != "" {
		ub := strings.TrimSpace(row.UpdatedBy)
		out.UpdatedBy = &ub
	}
	if !row.UpdatedAt.IsZero() {
		ts := row.UpdatedAt.UTC()
		out.UpdatedAt = &ts
	}
	return out
}

func isServerBlockedByDomainPolicy(cfg registry.ServerConfig, pol prodcap.IntegrationDomainPolicy) (bool, string) {
	if pol.RoutingMode == string(portprodcap.RoutingModeForceBrowser) {
		if pol.Reason != nil && strings.TrimSpace(*pol.Reason) != "" {
			return true, strings.TrimSpace(*pol.Reason)
		}
		return true, "domain routing policy enforces force_browser"
	}
	denied := stringSetFromJSON(pol.DeniedConnectors)
	if isConnectorDenied(denied, "mcp", cfg.ConnectorID, cfg.Name, string(cfg.Transport)) {
		if pol.Reason != nil && strings.TrimSpace(*pol.Reason) != "" {
			return true, strings.TrimSpace(*pol.Reason)
		}
		return true, "connector denied by domain routing policy"
	}
	approved := stringSetFromJSON(pol.ApprovedConnectors)
	if len(approved) > 0 || pol.RoutingMode == string(portprodcap.RoutingModeDigitalOnly) {
		if !isConnectorDenied(approved, "mcp", cfg.ConnectorID, cfg.Name, string(cfg.Transport)) {
			if pol.Reason != nil && strings.TrimSpace(*pol.Reason) != "" {
				return true, strings.TrimSpace(*pol.Reason)
			}
			return true, "connector is not approved by domain routing policy"
		}
	}
	return false, ""
}

func normalizeDomain(raw string) string {
	s := strings.ToLower(strings.TrimSpace(raw))
	s = strings.TrimSuffix(s, ".")
	return s
}

func normalizeDomainFromURL(raw string) string {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil {
		return ""
	}
	if u.Scheme != "http" && u.Scheme != "https" {
		return ""
	}
	return normalizeDomain(u.Hostname())
}

// isValidDomain strictly validates canonical lowercase RFC-1123 DNS hostnames:
//   - total length 1..253
//   - at least two labels separated by '.'
//   - no wildcards '*', query '?', fragment '#', ports, paths, whitespace, or raw IPv4/IPv6 literals
//   - every label 1..63 chars matching [a-z0-9] or interior '-' (no leading/trailing '-')
//   - TLD label must not be all-numeric
func isValidDomain(d string) bool {
	if d == "" || len(d) > 253 {
		return false
	}
	if _, err := netip.ParseAddr(d); err == nil {
		return false
	}
	if strings.HasPrefix(d, ".") || strings.HasSuffix(d, ".") {
		return false
	}
	labels := strings.Split(d, ".")
	if len(labels) < 2 {
		return false
	}
	for _, lbl := range labels {
		if len(lbl) == 0 || len(lbl) > 63 {
			return false
		}
		if lbl[0] == '-' || lbl[len(lbl)-1] == '-' {
			return false
		}
		for i := 0; i < len(lbl); i++ {
			c := lbl[i]
			isLower := c >= 'a' && c <= 'z'
			isDigit := c >= '0' && c <= '9'
			if !isLower && !isDigit && c != '-' {
				return false
			}
		}
	}
	tld := labels[len(labels)-1]
	allDigits := true
	for i := 0; i < len(tld); i++ {
		if tld[i] < '0' || tld[i] > '9' {
			allDigits = false
			break
		}
	}
	return !allDigits
}

func templateMatchesDomain(tpl registry.ConnectorTemplate, domain string) bool {
	for _, pat := range tpl.Domains {
		p := normalizeDomain(pat)
		if p == domain {
			return true
		}
		if strings.HasPrefix(p, "*.") {
			suffix := p[1:]
			if strings.HasSuffix(domain, suffix) && len(domain) > len(suffix) {
				return true
			}
		}
		if strings.HasSuffix(domain, "."+p) {
			return true
		}
	}
	return false
}

func connectorKeyFromDiscovery(row prodcap.DiscoveredIntegration) string {
	meta := mapFromJSON(row.Metadata)
	for _, k := range []string{"template_id", "directory_id", "connector_kind"} {
		if v, ok := meta[k].(string); ok && strings.TrimSpace(v) != "" {
			return strings.ToLower(strings.TrimSpace(v))
		}
	}
	return "mcp"
}

func stringSliceFromJSON(raw prodcap.JSONText) []string {
	if strings.TrimSpace(string(raw)) == "" {
		return nil
	}
	var out []string
	if err := json.Unmarshal([]byte(raw), &out); err != nil {
		return nil
	}
	return out
}

func stringSetFromJSON(raw prodcap.JSONText) map[string]struct{} {
	list := stringSliceFromJSON(raw)
	if len(list) == 0 {
		return nil
	}
	set := make(map[string]struct{}, len(list))
	for _, s := range list {
		if norm := strings.ToLower(strings.TrimSpace(s)); norm != "" {
			set[norm] = struct{}{}
		}
	}
	return set
}

func mapFromJSON(raw prodcap.JSONText) map[string]any {
	if strings.TrimSpace(string(raw)) == "" {
		return nil
	}
	var out map[string]any
	if err := json.Unmarshal([]byte(raw), &out); err != nil {
		return nil
	}
	return out
}

func isConnectorDenied(denied map[string]struct{}, candidates ...string) bool {
	if len(denied) == 0 {
		return false
	}
	if _, all := denied["*"]; all {
		return true
	}
	for _, c := range candidates {
		norm := strings.ToLower(strings.TrimSpace(c))
		if norm == "" {
			continue
		}
		if _, ok := denied[norm]; ok {
			return true
		}
	}
	return false
}

func normalizeStringList(in []string) []string {
	out := make([]string, 0, len(in))
	seen := make(map[string]struct{}, len(in))
	for _, s := range in {
		norm := strings.ToLower(strings.TrimSpace(s))
		if norm == "" {
			continue
		}
		if _, dup := seen[norm]; dup {
			continue
		}
		seen[norm] = struct{}{}
		out = append(out, norm)
	}
	return out
}

func nonNilSlice(in []string) []string {
	if in == nil {
		return []string{}
	}
	return in
}

func nonEmptySlice(s string) []string {
	if strings.TrimSpace(s) == "" {
		return nil
	}
	return []string{strings.ToLower(strings.TrimSpace(s))}
}
