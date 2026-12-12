package main

import (
	"os"

	"github.com/spf13/cobra"

	"github.com/hugo-ai/hugo/cmd/hugo/core"
	"github.com/hugo-ai/hugo/internal/mcp/serve"
)

func init() {
	registerCommand(newMCPCommand)
}

func newMCPCommand(deps *core.Deps) *cobra.Command {
	mcpCmd := &cobra.Command{
		Use:                "mcp",
		Short:              "Model Context Protocol commands (serve)",
		SilenceErrors:      true,
		SilenceUsage:       true,
		DisableSuggestions: true,
		Args: func(_ *cobra.Command, args []string) error {
			if len(args) > 0 {
				return &core.UsageError{Msg: "hugo mcp: unknown subcommand (valid: serve)"}
			}
			return nil
		},
		RunE: func(cmd *cobra.Command, _ []string) error {
			return cmd.Help()
		},
	}
	mcpCmd.SetFlagErrorFunc(func(_ *cobra.Command, _ error) error {
		return &core.UsageError{Msg: "hugo mcp: invalid flag"}
	})
	mcpCmd.AddCommand(newMCPServeCommand(deps))
	return mcpCmd
}

func newMCPServeCommand(deps *core.Deps) *cobra.Command {
	cmd := &cobra.Command{
		Use:                "serve",
		Short:              "Serve HUGO as a stdio MCP server",
		SilenceErrors:      true,
		SilenceUsage:       true,
		DisableSuggestions: true,
		Args: func(_ *cobra.Command, args []string) error {
			if len(args) > 0 {
				return &core.UsageError{Msg: "hugo mcp serve: unexpected argument"}
			}
			return nil
		},
		RunE: func(cmd *cobra.Command, _ []string) error {
			target, err := deps.ResolveTarget(true, false)
			if err != nil {
				return err
			}
			client, _, err := deps.NewAPIClient(cmd.Context(), target, false)
			if err != nil {
				return err
			}
			streamClient, _, err := deps.NewAPIClient(cmd.Context(), target, true)
			if err != nil {
				return err
			}

			backend := serve.NewAPIBackend(client, streamClient, deps.IdempotencyKeyFn)
			var opts []serve.Option
			if deps.Logger != nil {
				opts = append(opts, serve.WithLogger(deps.Logger))
			}
			srv := serve.NewServer(backend, opts...)

			in := cmd.InOrStdin()
			if in == nil {
				in = os.Stdin
			}
			return srv.Serve(cmd.Context(), in, deps.Stdout)
		},
	}
	cmd.SetFlagErrorFunc(func(_ *cobra.Command, _ error) error {
		return &core.UsageError{Msg: "hugo mcp serve: invalid flag"}
	})
	return cmd
}
