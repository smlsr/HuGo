package main

import (
	"github.com/spf13/cobra"

	"github.com/hugo-ai/hugo/cmd/hugo/core"
	"github.com/hugo-ai/hugo/internal/bot/service"
)

// CommandRegistrar constructs an optional top-level subcommand wired into the
// hugo CLI root (used by downstream feature tickets such as RUN-SERVICE,
// MCP-SERVE, and PLG-CLI).
type CommandRegistrar func(deps *core.Deps) *cobra.Command

var extraCommands []CommandRegistrar

func registerCommand(fn CommandRegistrar) {
	if fn != nil {
		extraCommands = append(extraCommands, fn)
	}
}

func registeredCommands() []CommandRegistrar {
	out := make([]CommandRegistrar, len(extraCommands))
	copy(out, extraCommands)
	return out
}

func init() {
	registerCommand(service.NewCommand)
}
