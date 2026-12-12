package mcp

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"time"

	"github.com/hugo-ai/hugo/api/gen"
	"github.com/hugo-ai/hugo/internal/httpx"
	"github.com/hugo-ai/hugo/internal/mcp/registry"
	"github.com/hugo-ai/hugo/internal/store/prodcap"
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
	acct, ok := h.requireAccount(w, r, "listTop20Integrations")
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
	acct, ok := h.requireAccount(w, r, "listKnownDirectory")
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
// but NEVER auto-installs an integration or overrides a `force_browser` policy.
func (h *Handler) DiscoverDomainIntegrations(w http.ResponseWriter, r *http.Request, _ gen.DiscoverDomainIntegrationsParams) {
	acct, ok := h.requireAccount(w, r, "discoverDomainIntegrations")
	if !ok {
		return
	}
	h.withIdempotency(w, r, func(w http.ResponseWriter, r *http.Request) {
		rawBody, err := decodeJSONObject(r)
		if err != nil {
			h.logOutcome(r.Context(), acct, "", "invalid_body", "discoverDomainIntegrations")
			httpx.FromError(w, r, err)
			return
		}

		domainRaw, _ := stringField(rawBody, "domain")
		urlRaw, _ := stringField(rawBody, "url")
		botID, _ := stringField(rawBody, "bot_id")
		botID = strings.TrimSpace(botID)
		if botID != "" && !isValidULID(botID) {
			httpx.FromError(w, r, &httpx.FieldError{Field: "/bot_id", Message: "bot_id must be a 26-character Crockford Base32 ULID"})
			return
		}

		domain := normalizeDomain(domainRaw)
		if domain == "" && strings.TrimSpace(urlRaw) != "" {
			domain = normalizeDomainFromURL(urlRaw)
		}
		if domain == "" || !isValidDomain(domain) {
			httpx.FromError(w, r, &httpx.FieldError{Field: "/domain", Message: "valid domain is required"})
			return
		}

		routingMode := gen.IntegrationDiscoverResponseRoutingModeAskOnDiscover
		var policyReason string
		var deniedSet map[string]struct{}

		if h.domainPolicies != nil {
			if pol, pErr := h.lookupDomainPolicy(r.Context(), botID, domain); pErr == nil {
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

		// Persist tenant-scoped discovery records when a repository is configured.
		items := make([]gen.DiscoveredIntegration, 0, len(discovered))
		for _, row := range discovered {
			if h.discoveries != nil {
				if err := h.discoveries.Put(r.Context(), row); err != nil {
					h.logOutcome(r.Context(), acct, botID, "discovery_put_error", "discoverDomainIntegrations")
					httpx.FromError(w, r, err)
					return
				}
			}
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

		h.appendAudit(r.Context(), acct, "integration.discover", "integration_domain", domain, "allow")
		h.logOutcome(r.Context(), acct, botID, "ok", "discoverDomainIntegrations")
		_ = httpx.WriteJSON(w, http.StatusOK, resp)
	})
}

// DecideDiscoveredIntegration handles POST /api/v1/integrations/discover/{id}:decide.
func (h *Handler) DecideDiscoveredIntegration(w http.ResponseWriter, r *http.Request, id string, _ gen.DecideDiscoveredIntegrationParams) {
	acct, ok := h.requireAccount(w, r, "decideDiscoveredIntegration")
	if !ok {
		return
	}
	h.withIdempotency(w, r, func(w http.ResponseWriter, r *http.Request) {
		if h.discoveries == nil {
			httpx.ErrorContext(w, r.Context(), http.StatusServiceUnavailable, httpx.CodeUnavailable, errors.New("discovered integrations store unavailable"))
			return
		}

		recID := strings.TrimSpace(id)
		row, err := h.discoveries.Get(r.Context(), recID)
		if err != nil {
			h.logOutcome(r.Context(), acct, "", "not_found", "decideDiscoveredIntegration")
			httpx.FromError(w, r, err)
			return
		}
		if row.AccountID != acct {
			h.logOutcome(r.Context(), acct, "", "cross_tenant_denied", "decideDiscoveredIntegration")
			httpx.ErrorContext(w, r.Context(), http.StatusNotFound, httpx.CodeNotFound, ports.ErrNotFound)
			return
		}

		rawBody, err := decodeJSONObject(r)
		if err != nil {
			h.logOutcome(r.Context(), acct, "", "invalid_body", "decideDiscoveredIntegration")
			httpx.FromError(w, r, err)
			return
		}

		decisionRaw, hasDecision := stringField(rawBody, "decision")
		if !hasDecision || strings.TrimSpace(decisionRaw) == "" {
			httpx.FromError(w, r, &httpx.FieldError{Field: "/decision", Message: "decision is required (approve, deny, or deny_and_force_browser)"})
			return
		}
		decision := strings.ToLower(strings.TrimSpace(decisionRaw))
		var nextStatus portprodcap.DiscoveryStatus
		switch decision {
		case "approve":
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

		reason, _ := stringField(rawBody, "reason")
		reason = strings.TrimSpace(reason)
		botID, _ := stringField(rawBody, "bot_id")
		botID = strings.TrimSpace(botID)
		if botID != "" && !isValidULID(botID) {
			httpx.FromError(w, r, &httpx.FieldError{Field: "/bot_id", Message: "bot_id must be a 26-character Crockford Base32 ULID"})
			return
		}

		row.Status = string(nextStatus)
		if err := h.discoveries.Put(r.Context(), row); err != nil {
			h.logOutcome(r.Context(), acct, botID, "put_error", "decideDiscoveredIntegration")
			httpx.FromError(w, r, err)
			return
		}

		var updatedPolicy *gen.IntegrationDomainPolicy
		if decision == "deny_and_force_browser" && h.domainPolicies != nil {
			connectorID := connectorKeyFromDiscovery(row)
			polRow, pErr := h.upsertDomainPolicy(r.Context(), acct, domainPolicyInput{
				botID:            botID,
				domain:           row.Domain,
				routingMode:      string(portprodcap.RoutingModeForceBrowser),
				deniedConnectors: nonEmptySlice(connectorID),
				reason:           reason,
			})
			if pErr != nil {
				h.logOutcome(r.Context(), acct, botID, "policy_upsert_error", "decideDiscoveredIntegration")
				httpx.FromError(w, r, pErr)
				return
			}
			projected := projectDomainPolicy(polRow)
			updatedPolicy = &projected
		}

		resp := gen.IntegrationDecisionResponse{
			Integration: projectDiscoveredIntegration(row, botID),
			Policy:      updatedPolicy,
		}
		h.appendAudit(r.Context(), acct, "integration.discover.decide", "discovered_integration", row.ID, decision)
		h.logOutcome(r.Context(), acct, botID, "ok", "decideDiscoveredIntegration")
		_ = httpx.WriteJSON(w, http.StatusOK, resp)
	})
}

// ListDomainPolicies handles GET /api/v1/integrations/domain-policies.
func (h *Handler) ListDomainPolicies(w http.ResponseWriter, r *http.Request, params gen.ListDomainPoliciesParams) {
	acct, ok := h.requireAccount(w, r, "listDomainPolicies")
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
		filter["domain"] = normalizeDomain(*params.Domain)
	}
	if params.BotId != nil && strings.TrimSpace(*params.BotId) != "" {
		filter["bot_id"] = strings.TrimSpace(*params.BotId)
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
	acct, ok := h.requireAccount(w, r, "putDomainRoutingPolicy")
	if !ok {
		return
	}
	h.withIdempotency(w, r, func(w http.ResponseWriter, r *http.Request) {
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

		row, err := h.upsertDomainPolicy(r.Context(), acct, in)
		if err != nil {
			if errors.Is(err, ports.ErrNotFound) {
				h.logOutcome(r.Context(), acct, in.botID, "cross_tenant_denied", "putDomainRoutingPolicy")
				httpx.ErrorContext(w, r.Context(), http.StatusNotFound, httpx.CodeNotFound, ports.ErrNotFound)
				return
			}
			h.logOutcome(r.Context(), acct, in.botID, "put_error", "putDomainRoutingPolicy")
			httpx.FromError(w, r, err)
			return
		}

		if h.defaultDeviceID != "" && h.commands != nil {
			if payload, mErr := json.Marshal(PutDomainPolicyCommand{
				IdempotencyKey: idemKeyString(params.IdempotencyKey),
				Policy:         row,
			}); mErr == nil {
				_, _ = h.commands.Enqueue(r.Context(), h.defaultDeviceID, CmdIntegrationDomainPolicyPut, payload)
			}
		}

		h.appendAudit(r.Context(), acct, "integration.domain_policy.put", "integration_domain_policy", row.ID, row.RoutingMode)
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

	domainRaw, hasDomain := stringField(body, "domain")
	if !hasDomain || strings.TrimSpace(domainRaw) == "" {
		return in, &httpx.FieldError{Field: "/domain", Message: "domain is required"}
	}
	in.domain = normalizeDomain(domainRaw)
	if !isValidDomain(in.domain) {
		return in, &httpx.FieldError{Field: "/domain", Message: "domain must be a valid DNS hostname"}
	}

	modeRaw, hasMode := stringField(body, "routing_mode")
	if !hasMode || strings.TrimSpace(modeRaw) == "" {
		return in, &httpx.FieldError{Field: "/routing_mode", Message: "routing_mode is required"}
	}
	rm := portprodcap.RoutingMode(strings.TrimSpace(modeRaw))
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
	if raw, exists := body["reason"]; exists && raw != nil {
		s, ok := raw.(string)
		if !ok {
			return in, &httpx.FieldError{Field: "/reason", Message: "reason must be a string"}
		}
		in.reason = strings.TrimSpace(s)
	}
	return in, nil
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

func (h *Handler) upsertDomainPolicy(ctx context.Context, acct string, in domainPolicyInput) (prodcap.IntegrationDomainPolicy, error) {
	id := in.id
	if id != "" {
		// Explicit ID update must target a row owned by this tenant; never leak
		// another tenant's policy ID.
		existing, err := h.domainPolicies.Get(ctx, id)
		if err != nil {
			if errors.Is(err, ports.ErrNotFound) {
				return prodcap.IntegrationDomainPolicy{}, ports.ErrNotFound
			}
			return prodcap.IntegrationDomainPolicy{}, err
		}
		if existing.AccountID != acct {
			return prodcap.IntegrationDomainPolicy{}, ports.ErrNotFound
		}
	} else {
		// Reuse existing ID for the exact (account_id, bot_id, domain) scope so
		// repeated PUTs upsert cleanly against uq_integration_domain_policies_scope.
		if existingID, ok := h.findExactPolicyID(ctx, acct, in.botID, in.domain); ok {
			id = existingID
		} else {
			id = prodcap.NewULID()
		}
	}

	deniedJSON, err := json.Marshal(nonNilSlice(in.deniedConnectors))
	if err != nil {
		return prodcap.IntegrationDomainPolicy{}, err
	}
	approvedJSON, err := json.Marshal(nonNilSlice(in.approvedConnectors))
	if err != nil {
		return prodcap.IntegrationDomainPolicy{}, err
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

	if err := h.domainPolicies.Put(ctx, row); err != nil {
		if errors.Is(err, ports.ErrConflict) && in.id != "" {
			return prodcap.IntegrationDomainPolicy{}, ports.ErrNotFound
		}
		return prodcap.IntegrationDomainPolicy{}, err
	}
	return row, nil
}

func (h *Handler) findExactPolicyID(ctx context.Context, acct, botID, domain string) (string, bool) {
	filter := map[string]string{"domain": domain}
	if botID != "" {
		filter["bot_id"] = botID
	}
	page, err := h.domainPolicies.List(ctx, ports.ListOpts{Limit: 100, Filter: filter})
	if err != nil {
		return "", false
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
			return row.ID, true
		}
	}
	return "", false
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
	return false, ""
}

func normalizeDomain(raw string) string {
	s := strings.ToLower(strings.TrimSpace(raw))
	s = strings.TrimSuffix(s, ".")
	if strings.Contains(s, "://") {
		if u, err := url.Parse(s); err == nil && u.Hostname() != "" {
			s = strings.ToLower(strings.TrimSuffix(u.Hostname(), "."))
		}
	}
	return s
}

func normalizeDomainFromURL(raw string) string {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil {
		return ""
	}
	return normalizeDomain(u.Hostname())
}

func isValidDomain(d string) bool {
	if d == "" || len(d) > 253 {
		return false
	}
	if strings.ContainsAny(d, " \t\r\n/@:\\") {
		return false
	}
	if strings.HasPrefix(d, ".") || strings.HasSuffix(d, ".") || strings.Contains(d, "..") {
		return false
	}
	return strings.Contains(d, ".")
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
