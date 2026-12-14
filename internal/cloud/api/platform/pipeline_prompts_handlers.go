package platform

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"strings"

	openapi_types "github.com/oapi-codegen/runtime/types"

	"github.com/hugo-ai/hugo/api/gen"
	authzenforcer "github.com/hugo-ai/hugo/internal/authz/enforcer"
	"github.com/hugo-ai/hugo/internal/buildinfo"
	"github.com/hugo-ai/hugo/internal/httpx"
	"github.com/hugo-ai/hugo/internal/store/pipelineprompts"
	"github.com/hugo-ai/hugo/internal/store/platformadmin"
	"github.com/hugo-ai/hugo/pkg/ports"
)

// ListPlatformPipelinePrompts handles GET /api/v1/platform/pipeline-prompts
// (operationId listPlatformPipelinePrompts, x-authz: {obj: platform_pipeline, act: read}).
func (h *Handler) ListPlatformPipelinePrompts(w http.ResponseWriter, r *http.Request) {
	buildinfo.WriteHealthHeader(w)
	w.Header().Set("Cache-Control", "no-store")

	if _, ok := h.authorizeProtected(w, r, "platform_pipeline", "read"); !ok {
		return
	}
	store := h.ensurePipelinePromptsStore()
	if store == nil {
		h.logOutcome(r.Context(), "pipeline_prompts_unavailable")
		httpx.ErrorContext(w, r.Context(), http.StatusServiceUnavailable, httpx.CodeUnavailable, errors.New("pipeline prompts store unavailable"))
		return
	}

	latest, versions, err := store.List(r.Context())
	if err != nil {
		h.logOutcome(r.Context(), "list_pipeline_prompts_error")
		httpx.FromError(w, r, err)
		return
	}

	outVersions := make([]gen.PipelinePromptRelease, 0, len(versions))
	for _, rel := range versions {
		outVersions = append(outVersions, pipelinePromptReleaseToGen(rel))
	}

	h.logOutcome(r.Context(), "ok")
	_ = httpx.WriteJSON(w, http.StatusOK, gen.PipelinePromptReleaseListResponse{
		Latest:   pipelinePromptReleaseToGen(latest),
		Versions: outVersions,
	})
}

// PublishPlatformPipelinePrompts handles POST /api/v1/platform/pipeline-prompts/publish
// (operationId publishPlatformPipelinePrompts, x-authz: {obj: platform_pipeline, act: write}).
func (h *Handler) PublishPlatformPipelinePrompts(w http.ResponseWriter, r *http.Request, _ gen.PublishPlatformPipelinePromptsParams) {
	buildinfo.WriteHealthHeader(w)
	w.Header().Set("Cache-Control", "no-store")

	principal, ok := h.authorizeProtected(w, r, "platform_pipeline", "write")
	if !ok {
		return
	}
	store := h.ensurePipelinePromptsStore()
	if store == nil {
		h.logOutcome(r.Context(), "pipeline_prompts_unavailable")
		httpx.ErrorContext(w, r.Context(), http.StatusServiceUnavailable, httpx.CodeUnavailable, errors.New("pipeline prompts store unavailable"))
		return
	}

	h.withIdempotency(w, r, principal, func(w http.ResponseWriter, r *http.Request) {
		raw, err := readBodyBytes(r)
		if err != nil {
			h.logOutcome(r.Context(), "invalid_request")
			writeBodyReadError(w, r, err)
			return
		}
		var req gen.PublishPipelinePromptRequest
		if err := json.Unmarshal(raw, &req); err != nil {
			h.logOutcome(r.Context(), "invalid_request")
			httpx.ErrorContext(w, r.Context(), http.StatusBadRequest, httpx.CodeInvalidRequest, errors.New("malformed JSON body"))
			return
		}

		pubID, pubEmail, pubName := h.resolvePublisherIdentity(r.Context(), principal)
		rel, err := store.Publish(r.Context(), pipelineprompts.PublishInput{
			PipelineConfig:   pipelineConfigFromGen(req.PipelineConfig),
			Stages:           pipelineStagesFromGen(req.Stages),
			ReleaseNotes:     req.ReleaseNotes,
			PublishedBy:      pubID,
			PublishedByEmail: pubEmail,
			PublishedByName:  pubName,
		})
		if err != nil {
			h.logOutcome(r.Context(), "publish_pipeline_prompts_error")
			if errors.Is(err, ports.ErrInvalidInput) {
				httpx.FromError(w, r, &httpx.FieldError{Field: "/", Message: err.Error()})
				return
			}
			httpx.FromError(w, r, err)
			return
		}

		h.recordPipelinePromptAudit(r.Context(), principal, "platform.pipeline_prompts.published", rel.Version, rel.SHA256, rel.ReleaseNotes, nil)
		h.logOutcome(r.Context(), "ok")
		_ = httpx.WriteJSON(w, http.StatusOK, pipelinePromptReleaseToGen(rel))
	})
}

// GetPlatformPipelinePromptVersion handles GET /api/v1/platform/pipeline-prompts/versions/{version}
// (operationId getPlatformPipelinePromptVersion, x-authz: {obj: platform_pipeline, act: read}).
func (h *Handler) GetPlatformPipelinePromptVersion(w http.ResponseWriter, r *http.Request, version int64) {
	buildinfo.WriteHealthHeader(w)
	w.Header().Set("Cache-Control", "no-store")

	if _, ok := h.authorizeProtected(w, r, "platform_pipeline", "read"); !ok {
		return
	}
	store := h.ensurePipelinePromptsStore()
	if store == nil {
		h.logOutcome(r.Context(), "pipeline_prompts_unavailable")
		httpx.ErrorContext(w, r.Context(), http.StatusServiceUnavailable, httpx.CodeUnavailable, errors.New("pipeline prompts store unavailable"))
		return
	}

	rel, err := store.GetVersion(r.Context(), version)
	if err != nil {
		if errors.Is(err, ports.ErrNotFound) {
			h.logOutcome(r.Context(), "not_found")
			httpx.ErrorContext(w, r.Context(), http.StatusNotFound, httpx.CodeNotFound, errors.New("pipeline prompt version not found"))
			return
		}
		if errors.Is(err, ports.ErrInvalidInput) {
			httpx.FromError(w, r, &httpx.FieldError{Field: "/version", Message: err.Error()})
			return
		}
		httpx.FromError(w, r, err)
		return
	}

	h.logOutcome(r.Context(), "ok")
	_ = httpx.WriteJSON(w, http.StatusOK, pipelinePromptReleaseToGen(rel))
}

// RestorePlatformPipelinePromptVersion handles POST /api/v1/platform/pipeline-prompts/versions/{version}/restore
// (operationId restorePlatformPipelinePromptVersion, x-authz: {obj: platform_pipeline, act: write}).
func (h *Handler) RestorePlatformPipelinePromptVersion(w http.ResponseWriter, r *http.Request, version int64, _ gen.RestorePlatformPipelinePromptVersionParams) {
	buildinfo.WriteHealthHeader(w)
	w.Header().Set("Cache-Control", "no-store")

	principal, ok := h.authorizeProtected(w, r, "platform_pipeline", "write")
	if !ok {
		return
	}
	store := h.ensurePipelinePromptsStore()
	if store == nil {
		h.logOutcome(r.Context(), "pipeline_prompts_unavailable")
		httpx.ErrorContext(w, r.Context(), http.StatusServiceUnavailable, httpx.CodeUnavailable, errors.New("pipeline prompts store unavailable"))
		return
	}

	h.withIdempotency(w, r, principal, func(w http.ResponseWriter, r *http.Request) {
		var notes string
		if r.Body != nil {
			raw, err := readBodyBytes(r)
			if err != nil {
				h.logOutcome(r.Context(), "invalid_request")
				writeBodyReadError(w, r, err)
				return
			}
			if len(strings.TrimSpace(string(raw))) > 0 {
				var req gen.RestorePipelinePromptRequest
				if err := json.Unmarshal(raw, &req); err != nil {
					h.logOutcome(r.Context(), "invalid_request")
					httpx.ErrorContext(w, r.Context(), http.StatusBadRequest, httpx.CodeInvalidRequest, errors.New("malformed JSON body"))
					return
				}
				if req.ReleaseNotes != nil {
					notes = strings.TrimSpace(*req.ReleaseNotes)
				}
			}
		}

		pubID, pubEmail, pubName := h.resolvePublisherIdentity(r.Context(), principal)
		rel, err := store.Restore(r.Context(), version, pubID, pubEmail, pubName, notes)
		if err != nil {
			if errors.Is(err, ports.ErrNotFound) {
				h.logOutcome(r.Context(), "not_found")
				httpx.ErrorContext(w, r.Context(), http.StatusNotFound, httpx.CodeNotFound, errors.New("source pipeline prompt version not found"))
				return
			}
			if errors.Is(err, ports.ErrInvalidInput) {
				httpx.FromError(w, r, &httpx.FieldError{Field: "/version", Message: err.Error()})
				return
			}
			httpx.FromError(w, r, err)
			return
		}

		src := version
		h.recordPipelinePromptAudit(r.Context(), principal, "platform.pipeline_prompts.restored", rel.Version, rel.SHA256, rel.ReleaseNotes, &src)
		h.logOutcome(r.Context(), "ok")
		_ = httpx.WriteJSON(w, http.StatusOK, pipelinePromptReleaseToGen(rel))
	})
}

// GetLatestRuntimePipelinePrompts handles GET /api/v1/runtime/pipeline-prompts/latest
// (operationId getLatestRuntimePipelinePrompts, x-authz: {obj: self, act: read}).
// Polled by members, companions, and hugod bot servers with conditional
// `since_version` / `If-None-Match` checks returning 304 Not Modified when current.
func (h *Handler) GetLatestRuntimePipelinePrompts(w http.ResponseWriter, r *http.Request, params gen.GetLatestRuntimePipelinePromptsParams) {
	buildinfo.WriteHealthHeader(w)
	w.Header().Set("Cache-Control", "private, no-cache")

	if _, ok := h.authorizeProtected(w, r, "self", "read"); !ok {
		return
	}
	store := h.ensurePipelinePromptsStore()
	if store == nil {
		h.logOutcome(r.Context(), "pipeline_prompts_unavailable")
		httpx.ErrorContext(w, r.Context(), http.StatusServiceUnavailable, httpx.CodeUnavailable, errors.New("pipeline prompts store unavailable"))
		return
	}

	latest, err := store.Latest(r.Context())
	if err != nil {
		httpx.FromError(w, r, err)
		return
	}

	etag := pipelineprompts.ETag(latest)
	w.Header().Set("ETag", etag)
	w.Header().Set("X-Hugo-Pipeline-Version", strconv.FormatInt(latest.Version, 10))

	if params.SinceVersion != nil && *params.SinceVersion >= latest.Version {
		h.logOutcome(r.Context(), "not_modified")
		w.WriteHeader(http.StatusNotModified)
		return
	}
	ifNoneMatch := strings.TrimSpace(r.Header.Get("If-None-Match"))
	if params.IfNoneMatch != nil && strings.TrimSpace(*params.IfNoneMatch) != "" {
		ifNoneMatch = strings.TrimSpace(*params.IfNoneMatch)
	}
	if ifNoneMatch != "" && etagMatches(ifNoneMatch, etag) {
		h.logOutcome(r.Context(), "not_modified")
		w.WriteHeader(http.StatusNotModified)
		return
	}

	h.logOutcome(r.Context(), "ok")
	_ = httpx.WriteJSON(w, http.StatusOK, pipelinePromptReleaseToGen(latest))
}

func (h *Handler) ensurePipelinePromptsStore() *pipelineprompts.Store {
	if h == nil {
		return nil
	}
	h.planMutationMu.Lock()
	defer h.planMutationMu.Unlock()
	if h.pipelinePrompts == nil {
		h.pipelinePrompts = pipelineprompts.New(h.db, h.clock)
	}
	return h.pipelinePrompts
}

func (h *Handler) resolvePublisherIdentity(ctx context.Context, principal authzenforcer.Principal) (userID, email, displayName string) {
	userID = strings.TrimSpace(strings.TrimPrefix(principal.Subject, "user:"))
	if h != nil && h.coreStore != nil && userID != "" {
		if u, err := h.coreStore.Users().Get(ctx, userID); err == nil {
			email = strings.TrimSpace(u.Email)
			if u.DisplayName != nil {
				displayName = strings.TrimSpace(*u.DisplayName)
			}
		}
	}
	if displayName == "" {
		if email != "" {
			displayName = email
		} else {
			displayName = userID
		}
	}
	return userID, email, displayName
}

func (h *Handler) recordPipelinePromptAudit(ctx context.Context, principal authzenforcer.Principal, action string, version int64, digest, notes string, restoredFrom *int64) {
	if h == nil || h.platformAdminStore == nil {
		return
	}
	meta := platformadmin.JSONMap{
		"version": version,
		"sha256":  digest,
	}
	if restoredFrom != nil {
		meta["restored_from_version"] = *restoredFrom
	}
	if traceID := strings.TrimSpace(httpx.TraceIDFromContext(ctx)); traceID != "" {
		meta["request_id"] = traceID
	}
	_, _ = h.platformAdminStore.Audit().Append(ctx, platformadmin.PlatformAdminAudit{
		At:           h.clock.Now().UTC(),
		Actor:        actorFromPrincipal(principal),
		Action:       action,
		ResourceType: "pipeline_prompts",
		ResourceID:   fmt.Sprintf("v%d", version),
		Outcome:      "allow",
		Reason:       notes,
		Metadata:     meta,
	})
}

func pipelinePromptReleaseToGen(rel pipelineprompts.Release) gen.PipelinePromptRelease {
	stages := make([]gen.PipelinePromptStage, 0, len(rel.Stages))
	for _, st := range rel.Stages {
		stages = append(stages, gen.PipelinePromptStage{
			Key:          st.Key,
			Title:        st.Title,
			Description:  st.Description,
			Order:        st.Order,
			Enabled:      st.Enabled,
			ModelRole:    gen.PipelinePromptStageModelRole(st.ModelRole),
			SystemPrompt: st.SystemPrompt,
			MaxTokens:    st.MaxTokens,
		})
	}
	out := gen.PipelinePromptRelease{
		Version: rel.Version,
		Sha256:  rel.SHA256,
		PipelineConfig: gen.PipelineConfig{
			PreAiSafetyEnabled:       rel.PipelineConfig.PreAISafetyEnabled,
			ContextAssemblyMaxTokens: rel.PipelineConfig.ContextAssemblyMaxTokens,
			ToolPolicyStrict:         rel.PipelineConfig.ToolPolicyStrict,
			CompactionTriggerTokens:  rel.PipelineConfig.CompactionTriggerTokens,
			ReflectionEnabled:        rel.PipelineConfig.ReflectionEnabled,
			SyncIntervalSeconds:      rel.PipelineConfig.SyncIntervalSeconds,
		},
		Stages:       stages,
		ReleaseNotes: rel.ReleaseNotes,
		PublishedBy:  rel.PublishedBy,
		PublishedAt:  rel.PublishedAt.UTC(),
	}
	if strings.TrimSpace(rel.PublishedByEmail) != "" {
		e := openapi_types.Email(strings.TrimSpace(rel.PublishedByEmail))
		out.PublishedByEmail = &e
	}
	if strings.TrimSpace(rel.PublishedByName) != "" {
		n := strings.TrimSpace(rel.PublishedByName)
		out.PublishedByName = &n
	}
	if rel.RestoredFromVersion != nil {
		v := *rel.RestoredFromVersion
		out.RestoredFromVersion = &v
	}
	return out
}

func pipelineConfigFromGen(in gen.PipelineConfig) pipelineprompts.Config {
	return pipelineprompts.Config{
		PreAISafetyEnabled:       in.PreAiSafetyEnabled,
		ContextAssemblyMaxTokens: in.ContextAssemblyMaxTokens,
		ToolPolicyStrict:         in.ToolPolicyStrict,
		CompactionTriggerTokens:  in.CompactionTriggerTokens,
		ReflectionEnabled:        in.ReflectionEnabled,
		SyncIntervalSeconds:      in.SyncIntervalSeconds,
	}
}

func pipelineStagesFromGen(in []gen.PipelinePromptStage) []pipelineprompts.Stage {
	out := make([]pipelineprompts.Stage, 0, len(in))
	for _, st := range in {
		out = append(out, pipelineprompts.Stage{
			Key:          st.Key,
			Title:        st.Title,
			Description:  st.Description,
			Order:        st.Order,
			Enabled:      st.Enabled,
			ModelRole:    string(st.ModelRole),
			SystemPrompt: st.SystemPrompt,
			MaxTokens:    st.MaxTokens,
		})
	}
	return out
}

func etagMatches(header, current string) bool {
	if header == "*" {
		return true
	}
	for _, part := range strings.Split(header, ",") {
		cand := strings.TrimSpace(part)
		cand = strings.TrimPrefix(cand, "W/")
		if cand == current {
			return true
		}
	}
	return false
}
