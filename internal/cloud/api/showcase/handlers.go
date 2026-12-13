// Package showcase serves the hugo.smldev.net showcase bot task templates
// (CAP-SHOWCASE-TASKS): listShowcaseTemplates, getShowcaseTemplate and
// planShowcaseTemplate. Casbin enforcement (`showcase_template:read`) runs
// both in the generated x-authz middleware and fail-closed inside Handler.
package showcase

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"strings"

	"github.com/hugo-ai/hugo/api/gen"
	enforcer "github.com/hugo-ai/hugo/internal/authz/enforcer"
	"github.com/hugo-ai/hugo/internal/httpx"
	intcatalog "github.com/hugo-ai/hugo/internal/integrations/catalog"
	rostershowcase "github.com/hugo-ai/hugo/internal/roster/showcase"
	"github.com/hugo-ai/hugo/pkg/ports"
)

const (
	logEvent         = "api.api_showcase"
	maxPlanBodySize  = 64 << 10
	authzObjShowcase = "showcase_template"
	authzActRead     = "read"
)

// Authorizer evaluates Casbin authorization rules (typically *enforcer.Enforcer).
type Authorizer interface {
	Enforce(ctx context.Context, sub, dom, obj, act string) (bool, error)
}

// Config wires the handler's read-only dependencies.
type Config struct {
	Catalog      *rostershowcase.Catalog
	Integrations *intcatalog.Catalog
	Authorizer   Authorizer
	Logger       *slog.Logger
}

// Handler serves the three showcase operations.
type Handler struct {
	catalog      *rostershowcase.Catalog
	integrations *intcatalog.Catalog
	authorizer   Authorizer
	logger       *slog.Logger
}

// NewHandler validates cfg and returns a Handler. Authorizer is required so
// every handler method enforces tenant-scoped Casbin authorization fail-closed.
func NewHandler(cfg Config) (*Handler, error) {
	if cfg.Catalog == nil {
		return nil, fmt.Errorf("%w: showcase catalog is required", ports.ErrInvalidInput)
	}
	if cfg.Integrations == nil {
		return nil, fmt.Errorf("%w: integration catalog is required", ports.ErrInvalidInput)
	}
	if cfg.Authorizer == nil {
		return nil, fmt.Errorf("%w: showcase authorizer is required", ports.ErrInvalidInput)
	}
	return &Handler{
		catalog:      cfg.Catalog,
		integrations: cfg.Integrations,
		authorizer:   cfg.Authorizer,
		logger:       cfg.Logger,
	}, nil
}

func (h *Handler) authorize(w http.ResponseWriter, r *http.Request) bool {
	ctx := r.Context()
	if h.authorizer == nil {
		h.log(ctx, "authz_unconfigured")
		httpx.ErrorContext(w, ctx, http.StatusServiceUnavailable, httpx.CodeUnavailable, errors.New("authorization service unavailable"))
		return false
	}
	principal, hasPrincipal := enforcer.PrincipalFromContext(ctx)
	acct, err := ports.RequireAccount(ctx)
	if err != nil {
		if hasPrincipal && strings.TrimSpace(principal.AccountID) != "" {
			acct = strings.TrimSpace(principal.AccountID)
		} else {
			h.log(ctx, "unauthorized")
			httpx.ErrorContext(w, ctx, http.StatusUnauthorized, httpx.CodeInvalidCredentials, errors.New("authentication required"))
			return false
		}
	}
	if !hasPrincipal || strings.TrimSpace(principal.Subject) == "" {
		h.log(ctx, "unauthorized")
		httpx.ErrorContext(w, ctx, http.StatusUnauthorized, httpx.CodeInvalidCredentials, errors.New("authentication required"))
		return false
	}
	if strings.TrimSpace(principal.AccountID) != "" && strings.TrimSpace(principal.AccountID) != acct {
		h.log(ctx, "not_found")
		httpx.ErrorContext(w, ctx, http.StatusNotFound, httpx.CodeNotFound, errors.New("resource not found"))
		return false
	}
	dom := principal.Domain()
	if dom == "" {
		dom = enforcer.DomainForAccount(acct)
	}
	allowed, enfErr := h.authorizer.Enforce(ctx, principal.Subject, dom, authzObjShowcase, authzActRead)
	if enfErr != nil {
		h.log(ctx, "authz_error")
		httpx.ErrorContext(w, ctx, http.StatusInternalServerError, httpx.CodeInternal, errors.New("authorization check failed"))
		return false
	}
	if !allowed && strings.HasPrefix(principal.Subject, "operator:") {
		allowed, enfErr = h.authorizer.Enforce(ctx, principal.Subject, enforcer.PlatformDomain, authzObjShowcase, authzActRead)
		if enfErr != nil {
			h.log(ctx, "authz_error")
			httpx.ErrorContext(w, ctx, http.StatusInternalServerError, httpx.CodeInternal, errors.New("authorization check failed"))
			return false
		}
	}
	if !allowed {
		h.log(ctx, "forbidden")
		httpx.ErrorContext(w, ctx, http.StatusForbidden, httpx.CodeForbidden, errors.New("forbidden"))
		return false
	}
	return true
}

// ListShowcaseTemplates implements GET /api/v1/showcase-templates.
func (h *Handler) ListShowcaseTemplates(w http.ResponseWriter, r *http.Request, params gen.ListShowcaseTemplatesParams) {
	if !h.authorize(w, r) {
		return
	}
	var realm rostershowcase.Realm
	if params.Realm != nil {
		candidate := rostershowcase.Realm(*params.Realm)
		if !candidate.Valid() {
			h.fail(w, r, &httpx.FieldError{Field: "/realm", Message: "realm must be one of at_home, at_work, for_builders, for_founders"})
			return
		}
		realm = candidate
	}
	manifests := h.catalog.List(realm)
	items := make([]gen.ShowcaseTemplateSummary, 0, len(manifests))
	for _, m := range manifests {
		items = append(items, summaryOf(m))
	}
	h.log(r.Context(), "listed")
	_ = httpx.WriteJSON(w, http.StatusOK, struct {
		Items []gen.ShowcaseTemplateSummary `json:"items"`
	}{Items: items})
}

// GetShowcaseTemplate implements GET /api/v1/showcase-templates/{templateId}.
func (h *Handler) GetShowcaseTemplate(w http.ResponseWriter, r *http.Request, templateID gen.ShowcaseTemplateId) {
	if !h.authorize(w, r) {
		return
	}
	m, err := h.catalog.Get(templateID)
	if err != nil {
		h.fail(w, r, err)
		return
	}
	tpl, err := h.templateOf(r.Context(), m)
	if err != nil {
		h.fail(w, r, err)
		return
	}
	h.log(r.Context(), "read")
	_ = httpx.WriteJSON(w, http.StatusOK, tpl)
}

// PlanShowcaseTemplate implements POST /api/v1/showcase-templates/{templateId}/plan.
// It renders the ordered API calls without creating anything.
func (h *Handler) PlanShowcaseTemplate(w http.ResponseWriter, r *http.Request, templateID gen.ShowcaseTemplateId) {
	if !h.authorize(w, r) {
		return
	}
	m, err := h.catalog.Get(templateID)
	if err != nil {
		h.fail(w, r, err)
		return
	}
	var req gen.ShowcasePlanRequest
	if err := decodeOptionalJSON(w, r, &req); err != nil {
		h.fail(w, r, err)
		return
	}
	var overrides map[string]any
	if req.Variables != nil {
		overrides = *req.Variables
	}
	plan, err := rostershowcase.Render(r.Context(), m, overrides, h.integrations)
	if err != nil {
		h.fail(w, r, err)
		return
	}
	var out gen.ShowcasePlan
	if err := convert(plan, &out); err != nil {
		h.fail(w, r, err)
		return
	}
	h.log(r.Context(), "planned")
	_ = httpx.WriteJSON(w, http.StatusOK, out)
}

func summaryOf(m rostershowcase.Manifest) gen.ShowcaseTemplateSummary {
	modes := make([]string, 0, len(m.CreationModes))
	for _, mode := range m.CreationModes {
		modes = append(modes, string(mode))
	}
	return gen.ShowcaseTemplateSummary{
		Id:            m.ID,
		Realm:         gen.ShowcaseRealm(m.Realm),
		Rank:          m.Rank,
		Headline:      m.Website.Headline,
		TimeTag:       m.Website.TimeTag,
		Summary:       m.Summary,
		CreationModes: modes,
		Integrations:  nonNil(m.Integrations),
		BotCount:      len(m.Bots),
		RoutineCount:  len(m.Routines),
		Gaps:          nonNil(m.Gaps),
	}
}

func (h *Handler) templateOf(ctx context.Context, m rostershowcase.Manifest) (gen.ShowcaseTemplate, error) {
	tools, err := rostershowcase.ResolveTools(ctx, m, h.integrations)
	if err != nil {
		return gen.ShowcaseTemplate{}, err
	}
	raw, err := json.Marshal(m)
	if err != nil {
		return gen.ShowcaseTemplate{}, err
	}
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(raw, &fields); err != nil {
		return gen.ShowcaseTemplate{}, err
	}
	// The manifest's tool refs are replaced by the resolved bindings below.
	delete(fields, "tools")
	var tpl gen.ShowcaseTemplate
	if err := convert(fields, &tpl); err != nil {
		return gen.ShowcaseTemplate{}, err
	}
	if err := convert(tools, &tpl.Tools); err != nil {
		return gen.ShowcaseTemplate{}, err
	}
	s := summaryOf(m)
	tpl.Headline, tpl.TimeTag = s.Headline, s.TimeTag
	tpl.CreationModes, tpl.Integrations, tpl.Gaps = s.CreationModes, s.Integrations, s.Gaps
	tpl.BotCount, tpl.RoutineCount = s.BotCount, s.RoutineCount
	if tpl.Variables == nil {
		tpl.Variables = []gen.ShowcaseVariable{}
	}
	if tpl.Prerequisites == nil {
		tpl.Prerequisites = []gen.ShowcasePrerequisite{}
	}
	if tpl.PolicyRules == nil {
		tpl.PolicyRules = []gen.ShowcasePolicyRule{}
	}
	return tpl, nil
}

func convert(in, out any) error {
	raw, err := json.Marshal(in)
	if err != nil {
		return err
	}
	return json.Unmarshal(raw, out)
}

func nonNil(in []string) []string {
	if in == nil {
		return []string{}
	}
	return in
}

func decodeOptionalJSON(w http.ResponseWriter, r *http.Request, dst any) error {
	if r.Body == nil {
		return nil
	}
	raw, err := io.ReadAll(http.MaxBytesReader(w, r.Body, maxPlanBodySize))
	if err != nil {
		return err
	}
	trimmed := strings.TrimSpace(string(raw))
	if trimmed == "" {
		return nil
	}
	if !strings.HasPrefix(trimmed, "{") {
		return &httpx.FieldError{Field: "/", Message: "request body must be a ShowcasePlanRequest object"}
	}
	dec := json.NewDecoder(strings.NewReader(trimmed))
	dec.DisallowUnknownFields()
	if err := dec.Decode(dst); err != nil {
		return &httpx.FieldError{Field: "/", Message: "request body must be a ShowcasePlanRequest object"}
	}
	var trailing any
	if err := dec.Decode(&trailing); !errors.Is(err, io.EOF) {
		return &httpx.FieldError{Field: "/", Message: "request body must contain a single JSON object"}
	}
	return nil
}

func (h *Handler) fail(w http.ResponseWriter, r *http.Request, err error) {
	outcome := "error"
	switch {
	case errors.Is(err, ports.ErrNotFound):
		outcome = "not_found"
	case errors.Is(err, ports.ErrInvalidInput):
		outcome = "invalid"
	}
	h.log(r.Context(), outcome)
	httpx.FromError(w, r, err)
}

func (h *Handler) log(ctx context.Context, outcome string) {
	if h.logger == nil {
		return
	}
	account := ""
	if p, ok := enforcer.PrincipalFromContext(ctx); ok {
		account = p.AccountID
	}
	h.logger.LogAttrs(ctx, slog.LevelInfo, logEvent,
		slog.String("account_id", account),
		slog.String("bot_id", ""),
		slog.String("run_id", ""),
		slog.String("outcome", outcome),
	)
}
