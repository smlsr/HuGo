package main

import (
	"net/http"

	"github.com/hugo-ai/hugo/cmd/hugo-fakes/browsermcp"
	"github.com/hugo-ai/hugo/cmd/hugo-fakes/discovery"
	"github.com/hugo-ai/hugo/cmd/hugo-fakes/idp"
	"github.com/hugo-ai/hugo/cmd/hugo-fakes/idpgoogle"
	"github.com/hugo-ai/hugo/cmd/hugo-fakes/integrations"
	"github.com/hugo-ai/hugo/cmd/hugo-fakes/llm"
	"github.com/hugo-ai/hugo/cmd/hugo-fakes/mcp"
	"github.com/hugo-ai/hugo/cmd/hugo-fakes/modelrouter"
	"github.com/hugo-ai/hugo/cmd/hugo-fakes/providers"
	"github.com/hugo-ai/hugo/cmd/hugo-fakes/sink"
	"github.com/hugo-ai/hugo/cmd/hugo-fakes/xai"
)

// registerFakes mounts every enabled test double under /fake/<name>.
// Append-only: downstream tickets (INF-FAKES-IDP, INF-FAKES-MCP,
// INF-FAKES-PROVIDERS) append their mount calls below without reordering or
// removing existing registrations.
func registerFakes(mux *http.ServeMux, fixturesDir string) error {
	llmHandler, err := llm.NewHandlerFromDir(fixturesDir)
	if err != nil {
		return err
	}
	routerHandler, err := modelrouter.NewHandlerFromDir(fixturesDir)
	if err != nil {
		return err
	}
	mountFake(mux, "llm", routerHandler.WrapLLM(llmHandler))

	idpHandler, err := idp.NewHandlerFromDir(fixturesDir)
	if err != nil {
		return err
	}
	mountFake(mux, "idp", idpHandler)

	googleIDPHandler, err := idpgoogle.NewHandlerFromDir(fixturesDir)
	if err != nil {
		return err
	}
	mountFake(mux, "idp/google", googleIDPHandler)

	mountFake(mux, "providers", providers.NewDefaultHandler())

	mcpHandler := mcp.NewHandlerWithConfig(mcp.Config{MountPrefix: "/fake/mcp"})
	mountFake(mux, "mcp", mcpHandler)
	mountFakeWellKnown(mux, "mcp", mcpHandler)
	mountFake(mux, "sink", sink.NewHandler())
	mountFake(mux, "browser-mcp", browsermcp.NewHandlerWithConfig(browsermcp.Config{MountPrefix: "/fake/browser-mcp"}))
	mountFake(mux, "router", routerHandler)
	mountFake(mux, "xai", xai.NewHandler())

	integrationsHandler, err := integrations.NewHandlerFromDir(fixturesDir)
	if err != nil {
		return err
	}
	mountFake(mux, "integrations", integrationsHandler)

	discoveryHandler, err := discovery.NewHandlerFromDir(fixturesDir)
	if err != nil {
		return err
	}
	mountFake(mux, "discovery", discoveryHandler)
	return nil
}
