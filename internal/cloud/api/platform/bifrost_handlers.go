package platform

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strings"

	"github.com/hugo-ai/hugo/api/gen"
	"github.com/hugo-ai/hugo/internal/buildinfo"
	"github.com/hugo-ai/hugo/internal/cloud/inference/proxy"
	"github.com/hugo-ai/hugo/internal/httpx"
	platformbifrost "github.com/hugo-ai/hugo/internal/platform/bifrost"
	storebilling "github.com/hugo-ai/hugo/internal/store/billing"
	"github.com/hugo-ai/hugo/pkg/ports"
)

// GetPlatformBifrostOverview handles GET /api/v1/platform/bifrost/overview
// (operationId getPlatformBifrostOverview, x-authz: {obj: platform_bifrost, act: read}).
// Returns the consolidated Tier-1 HuGo Inference Service control-plane overview,
// explicitly documenting the strict Cloud Bifrost boundary (CR-031).
func (h *Handler) GetPlatformBifrostOverview(w http.ResponseWriter, r *http.Request) {
	buildinfo.WriteHealthHeader(w)
	w.Header().Set("Cache-Control", "no-store")

	if _, ok := h.authorizeProtected(w, r, "platform_bifrost", "read"); !ok {
		return
	}
	if h == nil || h.platformBifrost == nil {
		h.logOutcome(r.Context(), "platform_bifrost_unavailable")
		httpx.ErrorContext(w, r.Context(), http.StatusServiceUnavailable, httpx.CodeUnavailable, errors.New("platform bifrost service unavailable"))
		return
	}

	st, err := h.platformBifrost.Status(r.Context())
	if err != nil {
		h.writePlatformBifrostError(w, r, err)
		return
	}
	pools, err := h.platformBifrost.ListProviders(r.Context())
	if err != nil {
		h.writePlatformBifrostError(w, r, err)
		return
	}

	providersOut := make([]gen.PlatformBifrostProvider, 0, len(pools))
	activePools := make([]string, 0, len(st.ActiveProviderPools)+len(pools))
	activePools = append(activePools, st.ActiveProviderPools...)
	seenPool := make(map[string]bool, len(activePools))
	for _, p := range activePools {
		seenPool[p] = true
	}
	for _, p := range pools {
		providersOut = append(providersOut, bifrostProviderToGen(p))
		isHealthy := strings.EqualFold(p.Health, "healthy") || strings.EqualFold(p.Health, "ok") || strings.EqualFold(p.Health, "ready")
		if !seenPool[p.ProviderID] && p.RevokedAt == nil && isHealthy {
			if strings.TrimSpace(p.Fingerprint) != "" || strings.EqualFold(p.AuthMode, "adc") {
				activePools = append(activePools, p.ProviderID)
				seenPool[p.ProviderID] = true
			}
		}
	}

	offered := h.buildOfferedHugoInferenceModels(r.Context())
	metering := h.queryPlatformInferenceMeteringSummary(r.Context())

	cfgDoc, cfgErr := h.platformBifrost.GetConfig(r.Context())
	var enabledModels []string
	if cfgErr == nil && cfgDoc.EnabledModelsSet {
		enabledModels = make([]string, 0, len(cfgDoc.EnabledModels))
		enabledModels = append(enabledModels, cfgDoc.EnabledModels...)
		enabledSet := make(map[string]bool, len(cfgDoc.EnabledModels))
		for _, m := range cfgDoc.EnabledModels {
			enabledSet[strings.ToLower(strings.TrimSpace(m))] = true
		}
		for i := range offered {
			isEnabled := enabledSet[strings.ToLower(strings.TrimSpace(offered[i].Id))]
			offered[i].Enabled = &isEnabled
		}
	} else {
		enabledModels = make([]string, 0, len(offered))
		for _, m := range offered {
			if m.Enabled == nil || *m.Enabled {
				enabledModels = append(enabledModels, m.Id)
			}
		}
	}

	routerHealth := strings.TrimSpace(st.Health)
	if routerHealth == "" {
		routerHealth = "degraded"
	}
	googleMode := strings.TrimSpace(st.GoogleBackendMode)
	if googleMode == "" {
		googleMode = "google_vertex"
	}

	resp := gen.PlatformBifrostOverview{
		ServiceName:         "HuGo Inference Service (Cloud Bifrost Router)",
		RoutingPlane:        gen.CloudBifrost,
		BoundaryPolicy:      "Cloud Bifrost exclusively executes platform-managed HuGo Inference requests using platform upstream keys. Team BYOK and Personal BYOK keys are strictly prohibited on Cloud Bifrost and execute directly from the bot runtime to the configured upstream provider.",
		RouterHealth:        routerHealth,
		GoogleBackendMode:   googleMode,
		ActiveProviderPools: activePools,
		UpstreamProviders:   providersOut,
		OfferedModels:       offered,
		EnabledModels:       &enabledModels,
		Metering:            metering,
	}
	h.logOutcome(r.Context(), "ok")
	_ = httpx.WriteJSON(w, http.StatusOK, resp)
}

// ListPlatformBifrostModels handles GET /api/v1/platform/bifrost/models
// (operationId listPlatformBifrostModels, x-authz: {obj: platform_bifrost, act: read}).
func (h *Handler) ListPlatformBifrostModels(w http.ResponseWriter, r *http.Request) {
	buildinfo.WriteHealthHeader(w)
	w.Header().Set("Cache-Control", "no-store")

	if _, ok := h.authorizeProtected(w, r, "platform_bifrost", "read"); !ok {
		return
	}
	if h == nil || h.platformBifrost == nil {
		h.logOutcome(r.Context(), "platform_bifrost_unavailable")
		httpx.ErrorContext(w, r.Context(), http.StatusServiceUnavailable, httpx.CodeUnavailable, errors.New("platform bifrost service unavailable"))
		return
	}

	doc, err := h.platformBifrost.GetConfig(r.Context())
	if err != nil {
		h.writePlatformBifrostError(w, r, err)
		return
	}

	resp := h.buildPlatformBifrostModelList(r.Context(), doc)
	h.logOutcome(r.Context(), "ok")
	_ = httpx.WriteJSON(w, http.StatusOK, resp)
}

// PutPlatformBifrostModels handles PUT /api/v1/platform/bifrost/models
// (operationId putPlatformBifrostModels, x-authz: {obj: platform_bifrost, act: write}).
func (h *Handler) PutPlatformBifrostModels(w http.ResponseWriter, r *http.Request, _ gen.PutPlatformBifrostModelsParams) {
	buildinfo.WriteHealthHeader(w)
	w.Header().Set("Cache-Control", "no-store")

	principal, ok := h.authorizeProtected(w, r, "platform_bifrost", "write")
	if !ok {
		return
	}
	if h == nil || h.platformBifrost == nil {
		h.logOutcome(r.Context(), "platform_bifrost_unavailable")
		httpx.ErrorContext(w, r.Context(), http.StatusServiceUnavailable, httpx.CodeUnavailable, errors.New("platform bifrost service unavailable"))
		return
	}

	h.withIdempotency(w, r, principal, func(w http.ResponseWriter, r *http.Request) {
		raw, err := readBodyBytes(r)
		if err != nil {
			h.logOutcome(r.Context(), "invalid_request")
			writeBodyReadError(w, r, err)
			return
		}
		var req gen.PutPlatformBifrostModelsRequest
		if err := json.Unmarshal(raw, &req); err != nil {
			h.logOutcome(r.Context(), "invalid_request")
			httpx.ErrorContext(w, r.Context(), http.StatusBadRequest, httpx.CodeInvalidRequest, errors.New("malformed JSON body"))
			return
		}
		if req.EnabledModels == nil {
			h.logOutcome(r.Context(), "invalid_request")
			httpx.ErrorContext(w, r.Context(), http.StatusBadRequest, httpx.CodeInvalidRequest, errors.New("enabled_models array is required"))
			return
		}
		doc, err := h.platformBifrost.PutEnabledModels(r.Context(), platformbifrost.PutEnabledModelsInput{
			Actor:         actorFromPrincipal(principal),
			EnabledModels: req.EnabledModels,
			Reason:        derefStr(req.Reason),
		})
		if err != nil {
			h.writePlatformBifrostError(w, r, err)
			return
		}
		resp := h.buildPlatformBifrostModelList(r.Context(), doc)
		h.logOutcome(r.Context(), "ok")
		_ = httpx.WriteJSON(w, http.StatusOK, resp)
	})
}

func (h *Handler) buildPlatformBifrostModelList(ctx context.Context, doc platformbifrost.ConfigDocument) gen.PlatformBifrostModelList {
	offered := h.buildOfferedHugoInferenceModels(ctx)
	enabledSet := make(map[string]bool, len(doc.EnabledModels))
	for _, m := range doc.EnabledModels {
		enabledSet[strings.ToLower(strings.TrimSpace(m))] = true
	}

	items := make([]gen.PlatformBifrostModel, 0, len(offered))
	effectiveEnabled := make([]string, 0, len(offered))
	seenCatalog := make(map[string]bool, len(offered))
	for _, m := range offered {
		key := strings.ToLower(strings.TrimSpace(m.Id))
		seenCatalog[key] = true
		catalogEnabled := m.Enabled == nil || *m.Enabled
		enabledInRouter := catalogEnabled
		if doc.EnabledModelsSet {
			enabledInRouter = enabledSet[key]
		}
		if enabledInRouter {
			effectiveEnabled = append(effectiveEnabled, m.Id)
		}
		displayName := strings.TrimSpace(m.DisplayName)
		if displayName == "" {
			displayName = humanModelName(m.Id)
		}
		provStr := strings.TrimSpace(string(m.Provider))
		item := gen.PlatformBifrostModel{
			ModelId:             m.Id,
			DisplayName:         displayName,
			Provider:            provStr,
			ProviderDisplayName: humanProviderName(provStr),
			EnabledInRouter:     enabledInRouter,
			CatalogEnabled:      catalogEnabled,
		}
		if m.UpstreamModel != nil && strings.TrimSpace(*m.UpstreamModel) != "" {
			u := strings.TrimSpace(*m.UpstreamModel)
			item.UpstreamModel = &u
		}
		if m.ContextWindow != nil && *m.ContextWindow > 0 {
			cw := int32(*m.ContextWindow)
			item.ContextWindow = &cw
		}
		if m.ToolCalls != nil {
			t := *m.ToolCalls
			item.SupportsTools = &t
		}
		if m.Vision != nil {
			v := *m.Vision
			item.SupportsVision = &v
		}
		items = append(items, item)
	}
	// Preserve any explicitly enabled router model not yet in price_list catalog.
	if doc.EnabledModelsSet {
		for _, id := range doc.EnabledModels {
			key := strings.ToLower(strings.TrimSpace(id))
			if key == "" || seenCatalog[key] {
				continue
			}
			prov := inferProviderFromModelID(id)
			items = append(items, gen.PlatformBifrostModel{
				ModelId:             id,
				DisplayName:         humanModelName(id),
				Provider:            prov,
				ProviderDisplayName: humanProviderName(prov),
				EnabledInRouter:     true,
				CatalogEnabled:      false,
			})
			effectiveEnabled = append(effectiveEnabled, id)
		}
	}

	out := gen.PlatformBifrostModelList{
		Items:         items,
		EnabledModels: effectiveEnabled,
		Revision:      doc.Revision,
	}
	if strings.TrimSpace(doc.UpdatedBy) != "" {
		ub := doc.UpdatedBy
		out.UpdatedBy = &ub
	}
	if !doc.UpdatedAt.IsZero() {
		ts := doc.UpdatedAt.UTC()
		out.UpdatedAt = &ts
	}
	if strings.TrimSpace(doc.AuditID) != "" {
		aid := doc.AuditID
		out.AuditId = &aid
	}
	return out
}

func humanProviderName(provider string) string {
	switch strings.ToLower(strings.TrimSpace(provider)) {
	case "hugo":
		return "HuGo Managed"
	case "google", "google_vertex", "google_ai_studio", "vertex":
		return "Google Gemini"
	case "anthropic":
		return "Anthropic"
	case "openai":
		return "OpenAI"
	case "xai":
		return "xAI Grok"
	case "fake":
		return "HuGo Test Double"
	default:
		if strings.TrimSpace(provider) == "" {
			return "Upstream Provider"
		}
		return titleCaseSlug(provider)
	}
}

func humanModelName(modelID string) string {
	switch strings.ToLower(strings.TrimSpace(modelID)) {
	case "hugo/fast":
		return "HuGo Fast"
	case "hugo/smart":
		return "HuGo Smart"
	case "claude-sonnet-4-6":
		return "Claude Sonnet 4.6"
	case "claude-opus-4-6":
		return "Claude Opus 4.6"
	case "claude-haiku-4-5":
		return "Claude Haiku 4.5"
	case "gemini-2.5-pro":
		return "Gemini 2.5 Pro"
	case "gemini-2.5-flash":
		return "Gemini 2.5 Flash"
	case "gemini-3-flash-preview":
		return "Gemini 3 Flash Preview"
	case "gemini-3.1-pro-preview":
		return "Gemini 3.1 Pro Preview"
	case "gpt-5":
		return "GPT-5"
	case "gpt-5-mini":
		return "GPT-5 Mini"
	case "grok-4":
		return "Grok 4"
	case "grok-4-fast":
		return "Grok 4 Fast"
	case "fake-fast":
		return "Fake Fast (CI)"
	case "fake-smart":
		return "Fake Smart (CI)"
	default:
		return titleCaseSlug(strings.ReplaceAll(modelID, "/", " "))
	}
}

func inferProviderFromModelID(modelID string) string {
	lower := strings.ToLower(strings.TrimSpace(modelID))
	switch {
	case strings.HasPrefix(lower, "hugo/"):
		return "hugo"
	case strings.Contains(lower, "gemini"):
		return "google"
	case strings.Contains(lower, "claude"):
		return "anthropic"
	case strings.Contains(lower, "gpt") || strings.HasPrefix(lower, "o1") || strings.HasPrefix(lower, "o3"):
		return "openai"
	case strings.Contains(lower, "grok"):
		return "xai"
	case strings.Contains(lower, "fake"):
		return "fake"
	default:
		return "hugo"
	}
}

func (h *Handler) buildOfferedHugoInferenceModels(ctx context.Context) []gen.InferenceModel {
	dialect := storebilling.DialectPostgres
	if h != nil && h.db != nil && h.db.Dialector != nil && strings.Contains(strings.ToLower(h.db.Dialector.Name()), "sqlite") {
		dialect = storebilling.DialectSQLite
	}
	cat := proxy.NewCatalog(h.db, dialect, h.prices)
	items, _, err := cat.List(ctx, "", 200, h.clock.Now().UTC())
	if err != nil || items == nil {
		return []gen.InferenceModel{}
	}
	return items
}

func (h *Handler) queryPlatformInferenceMeteringSummary(ctx context.Context) gen.PlatformInferenceMeteringSummary {
	summary := gen.PlatformInferenceMeteringSummary{
		PeriodDays: 30,
	}
	if h == nil || h.db == nil {
		return summary
	}
	since := h.clock.Now().UTC().AddDate(0, 0, -30)
	var agg struct {
		TotalRequests     int64
		TotalInputTokens  int64
		TotalOutputTokens int64
		TotalCostMicros   int64
	}
	if err := h.db.WithContext(ctx).
		Table("usage_ledger").
		Select("COUNT(*) AS total_requests, COALESCE(SUM(input_tokens), 0) AS total_input_tokens, COALESCE(SUM(output_tokens), 0) AS total_output_tokens, COALESCE(SUM(billed_cost_micros), 0) AS total_cost_micros").
		Where("at >= ? AND hosted_by = ?", since, "hugo_cloud").
		Scan(&agg).Error; err == nil {
		summary.TotalRequests = agg.TotalRequests
		summary.TotalInputTokens = agg.TotalInputTokens
		summary.TotalOutputTokens = agg.TotalOutputTokens
		summary.TotalCostMicros = agg.TotalCostMicros
	}
	var orgCount int64
	if err := h.db.WithContext(ctx).
		Table("accounts").
		Where("kind = ?", "org").
		Count(&orgCount).Error; err == nil {
		summary.ActiveOrgAccounts = int32(orgCount)
	}
	return summary
}

// GetPlatformBifrostStatus handles GET /api/v1/platform/bifrost/status
// (operationId getPlatformBifrostStatus, x-authz: {obj: platform_bifrost, act: read}).
func (h *Handler) GetPlatformBifrostStatus(w http.ResponseWriter, r *http.Request) {
	buildinfo.WriteHealthHeader(w)
	w.Header().Set("Cache-Control", "no-store")

	if _, ok := h.authorizeProtected(w, r, "platform_bifrost", "read"); !ok {
		return
	}
	if h == nil || h.platformBifrost == nil {
		h.logOutcome(r.Context(), "platform_bifrost_unavailable")
		httpx.ErrorContext(w, r.Context(), http.StatusServiceUnavailable, httpx.CodeUnavailable, errors.New("platform bifrost service unavailable"))
		return
	}

	st, err := h.platformBifrost.Status(r.Context())
	if err != nil {
		h.writePlatformBifrostError(w, r, err)
		return
	}
	h.logOutcome(r.Context(), "ok")
	_ = httpx.WriteJSON(w, http.StatusOK, bifrostStatusToGen(st))
}

// GetPlatformBifrostConfig handles GET /api/v1/platform/bifrost/config
// (operationId getPlatformBifrostConfig, x-authz: {obj: platform_bifrost, act: read}).
func (h *Handler) GetPlatformBifrostConfig(w http.ResponseWriter, r *http.Request) {
	buildinfo.WriteHealthHeader(w)
	w.Header().Set("Cache-Control", "no-store")

	if _, ok := h.authorizeProtected(w, r, "platform_bifrost", "read"); !ok {
		return
	}
	if h == nil || h.platformBifrost == nil {
		h.logOutcome(r.Context(), "platform_bifrost_unavailable")
		httpx.ErrorContext(w, r.Context(), http.StatusServiceUnavailable, httpx.CodeUnavailable, errors.New("platform bifrost service unavailable"))
		return
	}

	doc, err := h.platformBifrost.GetConfig(r.Context())
	if err != nil {
		h.writePlatformBifrostError(w, r, err)
		return
	}
	h.logOutcome(r.Context(), "ok")
	_ = httpx.WriteJSON(w, http.StatusOK, bifrostConfigToGen(doc))
}

// PutPlatformBifrostConfig handles PUT /api/v1/platform/bifrost/config
// (operationId putPlatformBifrostConfig, x-authz: {obj: platform_bifrost, act: write}).
func (h *Handler) PutPlatformBifrostConfig(w http.ResponseWriter, r *http.Request, _ gen.PutPlatformBifrostConfigParams) {
	buildinfo.WriteHealthHeader(w)
	w.Header().Set("Cache-Control", "no-store")

	principal, ok := h.authorizeProtected(w, r, "platform_bifrost", "write")
	if !ok {
		return
	}
	if h == nil || h.platformBifrost == nil {
		h.logOutcome(r.Context(), "platform_bifrost_unavailable")
		httpx.ErrorContext(w, r.Context(), http.StatusServiceUnavailable, httpx.CodeUnavailable, errors.New("platform bifrost service unavailable"))
		return
	}

	h.withIdempotency(w, r, principal, func(w http.ResponseWriter, r *http.Request) {
		raw, err := readBodyBytes(r)
		if err != nil {
			h.logOutcome(r.Context(), "invalid_request")
			writeBodyReadError(w, r, err)
			return
		}
		var req gen.PlatformBifrostConfig
		if err := json.Unmarshal(raw, &req); err != nil {
			h.logOutcome(r.Context(), "invalid_request")
			httpx.ErrorContext(w, r.Context(), http.StatusBadRequest, httpx.CodeInvalidRequest, errors.New("malformed JSON body"))
			return
		}
		extra := extractTopLevelObject(raw)

		doc, err := h.platformBifrost.PutConfig(r.Context(), bifrostPutConfigInput(actorFromPrincipal(principal), req, extra))
		if err != nil {
			h.writePlatformBifrostError(w, r, err)
			return
		}
		h.logOutcome(r.Context(), "ok")
		_ = httpx.WriteJSON(w, http.StatusOK, bifrostConfigToGen(doc))
	})
}

// ValidatePlatformBifrostConfig handles POST /api/v1/platform/bifrost/validate
// (operationId validatePlatformBifrostConfig, x-authz: {obj: platform_bifrost, act: write}).
func (h *Handler) ValidatePlatformBifrostConfig(w http.ResponseWriter, r *http.Request) {
	buildinfo.WriteHealthHeader(w)
	w.Header().Set("Cache-Control", "no-store")

	principal, ok := h.authorizeProtected(w, r, "platform_bifrost", "write")
	if !ok {
		return
	}
	if h == nil || h.platformBifrost == nil {
		h.logOutcome(r.Context(), "platform_bifrost_unavailable")
		httpx.ErrorContext(w, r.Context(), http.StatusServiceUnavailable, httpx.CodeUnavailable, errors.New("platform bifrost service unavailable"))
		return
	}

	raw, err := readBodyBytes(r)
	if err != nil {
		h.logOutcome(r.Context(), "invalid_request")
		writeBodyReadError(w, r, err)
		return
	}
	var req gen.PlatformBifrostConfig
	if err := json.Unmarshal(raw, &req); err != nil {
		h.logOutcome(r.Context(), "invalid_request")
		httpx.ErrorContext(w, r.Context(), http.StatusBadRequest, httpx.CodeInvalidRequest, errors.New("malformed JSON body"))
		return
	}
	extra := extractTopLevelObject(raw)

	res, err := h.platformBifrost.ValidateConfig(r.Context(), bifrostPutConfigInput(actorFromPrincipal(principal), req, extra))
	if err != nil {
		h.writePlatformBifrostError(w, r, err)
		return
	}
	h.logOutcome(r.Context(), "ok")
	_ = httpx.WriteJSON(w, http.StatusOK, bifrostValidationToGen(res))
}

// ReloadPlatformBifrostConfig handles POST /api/v1/platform/bifrost/reload
// (operationId reloadPlatformBifrostConfig, x-authz: {obj: platform_bifrost, act: admin}).
func (h *Handler) ReloadPlatformBifrostConfig(w http.ResponseWriter, r *http.Request, _ gen.ReloadPlatformBifrostConfigParams) {
	buildinfo.WriteHealthHeader(w)
	w.Header().Set("Cache-Control", "no-store")

	principal, ok := h.authorizeProtected(w, r, "platform_bifrost", "admin")
	if !ok {
		return
	}
	if h == nil || h.platformBifrost == nil {
		h.logOutcome(r.Context(), "platform_bifrost_unavailable")
		httpx.ErrorContext(w, r.Context(), http.StatusServiceUnavailable, httpx.CodeUnavailable, errors.New("platform bifrost service unavailable"))
		return
	}

	h.withIdempotency(w, r, principal, func(w http.ResponseWriter, r *http.Request) {
		st, err := h.platformBifrost.Reload(r.Context(), platformbifrost.LifecycleInput{
			Actor:  actorFromPrincipal(principal),
			Reason: "operator requested bifrost reload",
		})
		if err != nil {
			h.writePlatformBifrostError(w, r, err)
			return
		}
		h.logOutcome(r.Context(), "ok")
		_ = httpx.WriteJSON(w, http.StatusOK, bifrostStatusToGen(st))
	})
}

// RestartPlatformBifrost handles POST /api/v1/platform/bifrost/restart
// (operationId restartPlatformBifrost, x-authz: {obj: platform_bifrost, act: admin}).
func (h *Handler) RestartPlatformBifrost(w http.ResponseWriter, r *http.Request, _ gen.RestartPlatformBifrostParams) {
	buildinfo.WriteHealthHeader(w)
	w.Header().Set("Cache-Control", "no-store")

	principal, ok := h.authorizeProtected(w, r, "platform_bifrost", "admin")
	if !ok {
		return
	}
	if h == nil || h.platformBifrost == nil {
		h.logOutcome(r.Context(), "platform_bifrost_unavailable")
		httpx.ErrorContext(w, r.Context(), http.StatusServiceUnavailable, httpx.CodeUnavailable, errors.New("platform bifrost service unavailable"))
		return
	}

	h.withIdempotency(w, r, principal, func(w http.ResponseWriter, r *http.Request) {
		st, err := h.platformBifrost.Restart(r.Context(), platformbifrost.LifecycleInput{
			Actor:  actorFromPrincipal(principal),
			Reason: "operator requested bifrost supervised restart",
		})
		if err != nil {
			h.writePlatformBifrostError(w, r, err)
			return
		}
		h.logOutcome(r.Context(), "ok")
		_ = httpx.WriteJSON(w, http.StatusOK, bifrostStatusToGen(st))
	})
}

// ListPlatformBifrostProviders handles GET /api/v1/platform/bifrost/providers
// (operationId listPlatformBifrostProviders, x-authz: {obj: platform_bifrost, act: read}).
func (h *Handler) ListPlatformBifrostProviders(w http.ResponseWriter, r *http.Request) {
	buildinfo.WriteHealthHeader(w)
	w.Header().Set("Cache-Control", "no-store")

	if _, ok := h.authorizeProtected(w, r, "platform_bifrost", "read"); !ok {
		return
	}
	if h == nil || h.platformBifrost == nil {
		h.logOutcome(r.Context(), "platform_bifrost_unavailable")
		httpx.ErrorContext(w, r.Context(), http.StatusServiceUnavailable, httpx.CodeUnavailable, errors.New("platform bifrost service unavailable"))
		return
	}

	pools, err := h.platformBifrost.ListProviders(r.Context())
	if err != nil {
		h.writePlatformBifrostError(w, r, err)
		return
	}
	items := make([]gen.PlatformBifrostProvider, len(pools))
	for i, p := range pools {
		items[i] = bifrostProviderToGen(p)
	}
	h.logOutcome(r.Context(), "ok")
	_ = httpx.WriteJSON(w, http.StatusOK, gen.PlatformBifrostProviderListResponse{
		Items: &items,
	})
}

// PutPlatformBifrostProviderSecret handles PUT /api/v1/platform/bifrost/providers/{providerId}/secret
// (operationId putPlatformBifrostProviderSecret, x-authz: {obj: platform_bifrost, act: write}).
func (h *Handler) PutPlatformBifrostProviderSecret(
	w http.ResponseWriter,
	r *http.Request,
	providerId string,
	_ gen.PutPlatformBifrostProviderSecretParams,
) {
	buildinfo.WriteHealthHeader(w)
	w.Header().Set("Cache-Control", "no-store")

	principal, ok := h.authorizeProtected(w, r, "platform_bifrost", "write")
	if !ok {
		return
	}
	if h == nil || h.platformBifrost == nil {
		h.logOutcome(r.Context(), "platform_bifrost_unavailable")
		httpx.ErrorContext(w, r.Context(), http.StatusServiceUnavailable, httpx.CodeUnavailable, errors.New("platform bifrost service unavailable"))
		return
	}

	h.withIdempotency(w, r, principal, func(w http.ResponseWriter, r *http.Request) {
		raw, err := readBodyBytes(r)
		if err != nil {
			h.logOutcome(r.Context(), "invalid_request")
			writeBodyReadError(w, r, err)
			return
		}
		var req gen.PutPlatformBifrostProviderSecretRequest
		if err := json.Unmarshal(raw, &req); err != nil {
			h.logOutcome(r.Context(), "invalid_request")
			httpx.ErrorContext(w, r.Context(), http.StatusBadRequest, httpx.CodeInvalidRequest, errors.New("malformed JSON body"))
			return
		}

		pool, err := h.platformBifrost.PutProviderSecret(r.Context(), platformbifrost.PutProviderSecretInput{
			Actor:             actorFromPrincipal(principal),
			ProviderID:        strings.TrimSpace(providerId),
			Plane:             derefStr(req.Plane),
			CredentialSource:  derefStr(req.CredentialSource),
			GoogleBackendMode: derefStr(req.GoogleBackendMode),
			SecretValue:       derefStr(req.SecretValue),
			SecretRef:         derefStr(req.SecretRef),
			VertexProjectID:   derefStr(req.VertexProjectId),
			VertexRegion:      derefStr(req.VertexRegion),
			Reason:            derefStr(req.Reason),
			ExtraFields:       req.AdditionalProperties,
		})
		if err != nil {
			h.writePlatformBifrostError(w, r, err)
			return
		}
		h.logOutcome(r.Context(), "ok")
		_ = httpx.WriteJSON(w, http.StatusOK, bifrostProviderToGen(pool))
	})
}

// RevokePlatformBifrostProviderSecret handles POST /api/v1/platform/bifrost/providers/{providerId}/revoke
// (operationId revokePlatformBifrostProviderSecret, x-authz: {obj: platform_bifrost, act: admin}).
func (h *Handler) RevokePlatformBifrostProviderSecret(
	w http.ResponseWriter,
	r *http.Request,
	providerId string,
	_ gen.RevokePlatformBifrostProviderSecretParams,
) {
	buildinfo.WriteHealthHeader(w)
	w.Header().Set("Cache-Control", "no-store")

	principal, ok := h.authorizeProtected(w, r, "platform_bifrost", "admin")
	if !ok {
		return
	}
	if h == nil || h.platformBifrost == nil {
		h.logOutcome(r.Context(), "platform_bifrost_unavailable")
		httpx.ErrorContext(w, r.Context(), http.StatusServiceUnavailable, httpx.CodeUnavailable, errors.New("platform bifrost service unavailable"))
		return
	}

	h.withIdempotency(w, r, principal, func(w http.ResponseWriter, r *http.Request) {
		pool, err := h.platformBifrost.RevokeProviderSecret(r.Context(), platformbifrost.RevokeProviderSecretInput{
			Actor:      actorFromPrincipal(principal),
			ProviderID: strings.TrimSpace(providerId),
			Reason:     "operator revoked bifrost provider secret",
		})
		if err != nil {
			h.writePlatformBifrostError(w, r, err)
			return
		}
		h.logOutcome(r.Context(), "ok")
		_ = httpx.WriteJSON(w, http.StatusOK, bifrostProviderToGen(pool))
	})
}

// TestPlatformBifrostProvider handles POST /api/v1/platform/bifrost/providers/{providerId}/test
// (operationId testPlatformBifrostProvider, x-authz: {obj: platform_bifrost, act: read}).
func (h *Handler) TestPlatformBifrostProvider(w http.ResponseWriter, r *http.Request, providerId string) {
	buildinfo.WriteHealthHeader(w)
	w.Header().Set("Cache-Control", "no-store")

	if _, ok := h.authorizeProtected(w, r, "platform_bifrost", "read"); !ok {
		return
	}
	if h == nil || h.platformBifrost == nil {
		h.logOutcome(r.Context(), "platform_bifrost_unavailable")
		httpx.ErrorContext(w, r.Context(), http.StatusServiceUnavailable, httpx.CodeUnavailable, errors.New("platform bifrost service unavailable"))
		return
	}

	res, err := h.platformBifrost.TestProvider(r.Context(), strings.TrimSpace(providerId))
	if err != nil {
		h.writePlatformBifrostError(w, r, err)
		return
	}
	h.logOutcome(r.Context(), "ok")
	_ = httpx.WriteJSON(w, http.StatusOK, bifrostValidationToGen(res))
}

func (h *Handler) writePlatformBifrostError(w http.ResponseWriter, r *http.Request, err error) {
	switch {
	case errors.Is(err, platformbifrost.ErrCrossPlaneForbidden):
		h.logOutcome(r.Context(), "cross_plane_refused")
		httpx.FromError(w, r, &httpx.FieldError{
			Field:   "/plane",
			Message: err.Error(),
		})
	case errors.Is(err, platformbifrost.ErrInvalidInput):
		h.logOutcome(r.Context(), "validation_failed")
		httpx.ErrorContext(w, r.Context(), http.StatusUnprocessableEntity, httpx.CodeValidationFailed, err)
	case errors.Is(err, platformbifrost.ErrUnknownProvider), errors.Is(err, ports.ErrNotFound):
		h.logOutcome(r.Context(), "not_found")
		httpx.ErrorContext(w, r.Context(), http.StatusNotFound, httpx.CodeNotFound, err)
	case errors.Is(err, platformbifrost.ErrHealthzFailed),
		errors.Is(err, platformbifrost.ErrVertexNotReady),
		errors.Is(err, platformbifrost.ErrUnavailable),
		errors.Is(err, platformbifrost.ErrReloadUnsupported):
		h.logOutcome(r.Context(), "unavailable")
		httpx.ErrorContext(w, r.Context(), http.StatusServiceUnavailable, httpx.CodeUnavailable, err)
	default:
		h.writePlatformAdminError(w, r, err)
	}
}

func extractTopLevelObject(raw []byte) map[string]any {
	var m map[string]any
	if json.Unmarshal(raw, &m) != nil {
		return nil
	}
	return m
}

func bifrostPutConfigInput(actor string, req gen.PlatformBifrostConfig, extra map[string]any) platformbifrost.PutConfigInput {
	in := platformbifrost.PutConfigInput{
		Actor:                  actor,
		Revision:               derefStr(req.Revision),
		Plane:                  derefStr(req.Plane),
		CredentialSource:       derefStr(req.CredentialSource),
		ConfigText:             derefStr(req.ConfigText),
		GoogleBackendMode:      derefStr(req.GoogleBackendMode),
		DefaultVertexProjectID: derefStr(req.DefaultVertexProjectId),
		DefaultVertexRegion:    derefStr(req.DefaultVertexRegion),
		ReloadMode:             derefStr(req.ReloadMode),
		Reason:                 derefStr(req.Reason),
		ExtraFields:            extra,
	}
	if req.VertexRegions != nil {
		in.VertexRegions = append([]string(nil), (*req.VertexRegions)...)
	}
	if req.EnabledModels != nil {
		in.EnabledModels = append([]string(nil), (*req.EnabledModels)...)
		in.EnabledModelsSet = true
	}
	if req.Routing != nil {
		rp := &platformbifrost.RoutingPolicy{
			DefaultProvider: derefStr(req.Routing.DefaultProvider),
		}
		if req.Routing.FallbackOrder != nil {
			rp.FallbackOrder = append([]string(nil), (*req.Routing.FallbackOrder)...)
		}
		if req.Routing.CircuitBreaker != nil {
			cb := req.Routing.CircuitBreaker
			if cb.FailureThreshold != nil {
				rp.CircuitBreaker.FailureThreshold = *cb.FailureThreshold
			}
			if cb.CooldownSeconds != nil {
				rp.CircuitBreaker.CooldownSeconds = *cb.CooldownSeconds
			}
			if cb.HalfOpenMaxCalls != nil {
				rp.CircuitBreaker.HalfOpenMaxCalls = *cb.HalfOpenMaxCalls
			}
			rp.CircuitBreaker.State = derefStr(cb.State)
		}
		in.Routing = rp
	}
	return in
}

func bifrostRoutingToGen(r platformbifrost.RoutingPolicy) *gen.PlatformBifrostRoutingPolicy {
	defProv := r.DefaultProvider
	order := append([]string(nil), r.FallbackOrder...)
	ft := r.CircuitBreaker.FailureThreshold
	cd := r.CircuitBreaker.CooldownSeconds
	ho := r.CircuitBreaker.HalfOpenMaxCalls
	st := r.CircuitBreaker.State
	return &gen.PlatformBifrostRoutingPolicy{
		DefaultProvider: &defProv,
		FallbackOrder:   &order,
		CircuitBreaker: &gen.PlatformBifrostCircuitBreaker{
			FailureThreshold: &ft,
			CooldownSeconds:  &cd,
			HalfOpenMaxCalls: &ho,
			State:            &st,
		},
	}
}

func bifrostStatusToGen(st platformbifrost.Status) gen.PlatformBifrostStatus {
	svc := st.Service
	health := st.Health
	pools := append([]string(nil), st.ActiveProviderPools...)
	mode := st.GoogleBackendMode
	reloadMode := st.ReloadMode
	rev := st.Revision
	plane := st.Plane
	credSrc := st.CredentialSource
	proj := st.VertexProjectID
	region := st.VertexRegion
	regions := append([]string(nil), st.VertexRegions...)
	vAPI := st.VertexAPIEnabled
	vIAM := st.VertexIAMReady
	lastAct := st.LastAction
	lastOut := st.LastActionOutcome
	hzOK := st.HealthzVerified
	hzCode := st.HealthzStatusCode
	updatedAt := st.UpdatedAt

	out := gen.PlatformBifrostStatus{
		Service:             &svc,
		Health:              &health,
		ActiveProviderPools: &pools,
		GoogleBackendMode:   &mode,
		ReloadMode:          &reloadMode,
		Revision:            &rev,
		Plane:               &plane,
		CredentialSource:    &credSrc,
		VertexProjectId:     &proj,
		VertexRegion:        &region,
		VertexRegions:       &regions,
		VertexApiEnabled:    &vAPI,
		VertexIamReady:      &vIAM,
		Routing:             bifrostRoutingToGen(st.Routing),
		LastAction:          &lastAct,
		LastActionOutcome:   &lastOut,
		HealthzVerified:     &hzOK,
		HealthzStatusCode:   &hzCode,
		HealthzCheckedAt:    st.HealthzCheckedAt,
		UpdatedAt:           &updatedAt,
	}
	if len(st.SecretRevisions) > 0 {
		cp := make(map[string]string, len(st.SecretRevisions))
		for k, v := range st.SecretRevisions {
			cp[k] = v
		}
		out.SecretRevisions = &cp
	}
	if strings.TrimSpace(st.AuditID) != "" {
		aid := st.AuditID
		out.AuditId = &aid
	}
	return out
}

func bifrostConfigToGen(doc platformbifrost.ConfigDocument) gen.PlatformBifrostConfig {
	rev := doc.Revision
	cfgText := doc.ConfigText
	mode := doc.GoogleBackendMode
	proj := doc.DefaultVertexProjectID
	region := doc.DefaultVertexRegion
	plane := doc.Plane
	credSrc := doc.CredentialSource
	reloadMode := doc.ReloadMode
	regions := append([]string(nil), doc.VertexRegions...)
	updatedAt := doc.UpdatedAt

	out := gen.PlatformBifrostConfig{
		Revision:               &rev,
		ConfigText:             &cfgText,
		GoogleBackendMode:      &mode,
		DefaultVertexProjectId: &proj,
		DefaultVertexRegion:    &region,
		Plane:                  &plane,
		CredentialSource:       &credSrc,
		ReloadMode:             &reloadMode,
		VertexRegions:          &regions,
		Routing:                bifrostRoutingToGen(doc.Routing),
		UpdatedAt:              &updatedAt,
	}
	if len(doc.SecretRevisions) > 0 {
		cp := make(map[string]string, len(doc.SecretRevisions))
		for k, v := range doc.SecretRevisions {
			cp[k] = v
		}
		out.SecretRevisions = &cp
	}
	if doc.EnabledModelsSet {
		modelsCopy := append([]string(nil), doc.EnabledModels...)
		if modelsCopy == nil {
			modelsCopy = []string{}
		}
		out.EnabledModels = &modelsCopy
	}
	if strings.TrimSpace(doc.UpdatedBy) != "" {
		ub := doc.UpdatedBy
		out.UpdatedBy = &ub
	}
	if strings.TrimSpace(doc.AuditID) != "" {
		aid := doc.AuditID
		out.AuditId = &aid
	}
	return out
}

func bifrostProviderToGen(p platformbifrost.ProviderPool) gen.PlatformBifrostProvider {
	pid := p.ProviderID
	prov := p.Provider
	credSrc := p.CredentialSource
	plane := p.Plane
	health := p.Health
	fp := p.Fingerprint
	authMode := p.AuthMode

	out := gen.PlatformBifrostProvider{
		ProviderId:       &pid,
		Provider:         &prov,
		CredentialSource: &credSrc,
		Plane:            &plane,
		Health:           &health,
		Fingerprint:      &fp,
		AuthMode:         &authMode,
		RotatedAt:        p.RotatedAt,
		RevokedAt:        p.RevokedAt,
		UpdatedAt:        p.UpdatedAt,
	}
	if p.GoogleBackendMode != "" {
		m := p.GoogleBackendMode
		out.GoogleBackendMode = &m
	}
	if p.SecretID != "" {
		sid := p.SecretID
		out.SecretId = &sid
	}
	if p.SecretRef != "" {
		sr := p.SecretRef
		out.SecretRef = &sr
	}
	if p.Version != "" {
		v := p.Version
		out.Version = &v
	}
	if p.KMSKeyVersion != "" {
		kv := p.KMSKeyVersion
		out.KmsKeyVersion = &kv
	}
	if p.CircuitState != "" {
		cs := p.CircuitState
		out.CircuitState = &cs
	}
	if p.VertexProjectID != "" {
		vp := p.VertexProjectID
		out.VertexProjectId = &vp
	}
	if p.VertexRegion != "" {
		vr := p.VertexRegion
		out.VertexRegion = &vr
	}
	if p.AuditID != "" {
		aid := p.AuditID
		out.AuditId = &aid
	}
	return out
}

func bifrostValidationToGen(v platformbifrost.ValidationResult) gen.PlatformConfigValidationResult {
	ok := v.OK
	msgs := append([]string(nil), v.Messages...)
	checkedAt := v.CheckedAt
	out := gen.PlatformConfigValidationResult{
		Ok:        &ok,
		Messages:  &msgs,
		CheckedAt: &checkedAt,
	}
	if v.Revision != "" {
		rev := v.Revision
		out.Revision = &rev
	}
	if v.ProviderID != "" {
		pid := v.ProviderID
		out.ProviderId = &pid
	}
	if v.GoogleBackendMode != "" {
		mode := v.GoogleBackendMode
		out.GoogleBackendMode = &mode
	}
	if v.Health != "" {
		h := v.Health
		out.Health = &h
	}
	if v.LatencyMS > 0 {
		lat := v.LatencyMS
		out.LatencyMs = &lat
	}
	if v.AuditID != "" {
		aid := v.AuditID
		out.AuditId = &aid
	}
	return out
}
