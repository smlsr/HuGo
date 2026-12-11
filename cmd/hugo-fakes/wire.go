package main

import (
	"net/http"

	"github.com/hugo-ai/hugo/cmd/hugo-fakes/idp"
	"github.com/hugo-ai/hugo/cmd/hugo-fakes/llm"
	"github.com/hugo-ai/hugo/cmd/hugo-fakes/providers"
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
	mountFake(mux, "llm", llmHandler)

	idpHandler, err := idp.NewHandlerFromDir(fixturesDir)
	if err != nil {
		return err
	}
	mountFake(mux, "idp", idpHandler)

	mountFake(mux, "providers", providers.NewDefaultHandler())
	return nil
}
