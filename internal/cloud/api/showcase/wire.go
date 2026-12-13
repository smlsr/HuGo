package showcase

import (
	"context"
	"log/slog"
	"net/http"

	"github.com/hugo-ai/hugo/api/gen"
	"github.com/hugo-ai/hugo/internal/cloud/app"
	intcatalog "github.com/hugo-ai/hugo/internal/integrations/catalog"
	rostershowcase "github.com/hugo-ai/hugo/internal/roster/showcase"
)

// Server serves the showcase operations via Handler and delegates every other
// operation to the wrapped base server.
type Server struct {
	gen.ServerInterface
	handler *Handler
}

// WrapServer composes h over base (defaulting to gen.Unimplemented{} when nil).
func WrapServer(base gen.ServerInterface, h *Handler) gen.ServerInterface {
	if base == nil {
		base = gen.Unimplemented{}
	}
	if h == nil {
		return base
	}
	return &Server{ServerInterface: base, handler: h}
}

func (s *Server) ListShowcaseTemplates(w http.ResponseWriter, r *http.Request, params gen.ListShowcaseTemplatesParams) {
	s.handler.ListShowcaseTemplates(w, r, params)
}

func (s *Server) GetShowcaseTemplate(w http.ResponseWriter, r *http.Request, templateID gen.ShowcaseTemplateId) {
	s.handler.GetShowcaseTemplate(w, r, templateID)
}

func (s *Server) PlanShowcaseTemplate(w http.ResponseWriter, r *http.Request, templateID gen.ShowcaseTemplateId) {
	s.handler.PlanShowcaseTemplate(w, r, templateID)
}

// WireApp registers the showcase handlers on hugo-cloud's API role. The
// catalog is compiled in, so the only precondition is an active Casbin
// enforcer; without one the routes stay unimplemented (fail closed).
func WireApp(a *app.App) {
	if a == nil || !a.Config.Role.UsesPostgres() || a.Repos == nil {
		return
	}
	if _, ok := a.Repos.Lookup("authz.enforcer"); !ok && a.Enforcer == nil {
		warn(a, "enforcer_missing")
		return
	}
	cat, err := rostershowcase.Default()
	if err != nil {
		warn(a, "catalog_invalid")
		return
	}
	integrations, err := intcatalog.New()
	if err != nil {
		warn(a, "integrations_invalid")
		return
	}
	h, err := NewHandler(Config{Catalog: cat, Integrations: integrations, Logger: a.Logger})
	if err != nil {
		warn(a, "wire_skipped")
		return
	}
	a.Repos.Register("api.showcase", h)
	a.Server = WrapServer(a.Server, h)
}

func warn(a *app.App, outcome string) {
	if a.Logger == nil {
		return
	}
	a.Logger.LogAttrs(context.Background(), slog.LevelWarn, logEvent,
		slog.String("account_id", ""),
		slog.String("bot_id", ""),
		slog.String("run_id", ""),
		slog.String("outcome", outcome),
	)
}
