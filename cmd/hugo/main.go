// Command hugo is the HUGO CLI and developer helper.
package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/signal"
	"syscall"

	"github.com/spf13/cobra"

	"github.com/hugo-ai/hugo/cmd/hugo/core"
	"github.com/hugo-ai/hugo/cmd/hugo/dev"
	"github.com/hugo-ai/hugo/internal/buildinfo"
	"github.com/hugo-ai/hugo/internal/telemetry"
)

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()

	os.Exit(run(ctx, os.Args[1:], os.Stdout, os.Stderr, dev.EnvMapFromEnviron(os.Environ())))
}

func run(ctx context.Context, args []string, stdout, stderr io.Writer, env map[string]string) int {
	return runWithDeps(ctx, args, &core.Deps{
		Stdout:  stdout,
		Stderr:  stderr,
		Env:     env,
		Options: &core.Options{},
	})
}

func runWithDeps(ctx context.Context, args []string, deps *core.Deps) int {
	if ctx == nil {
		ctx = context.Background()
	}
	if deps == nil {
		deps = &core.Deps{}
	}
	if deps.Stdout == nil {
		deps.Stdout = os.Stdout
	}
	if deps.Stderr == nil {
		deps.Stderr = os.Stderr
	}
	if deps.Options == nil {
		deps.Options = &core.Options{}
	}

	if len(args) == 0 {
		root := newRootCommand(deps)
		_ = root.Usage()
		return 2
	}

	normalized := normalizeArgs(args)
	root := newRootCommand(deps)
	root.SetArgs(normalized)

	err := root.ExecuteContext(ctx)
	if err == nil {
		return 0
	}

	var exitErr *core.ExitError
	if errors.As(err, &exitErr) {
		if exitErr.Msg != "" {
			_, _ = fmt.Fprintf(deps.Stderr, "hugo: %s\n", telemetry.ScrubString(exitErr.Msg, false))
		}
		return exitErr.Code
	}

	var usageErr *core.UsageError
	if errors.As(err, &usageErr) {
		_, _ = fmt.Fprintf(deps.Stderr, "hugo: %s\n", usageErr.Msg)
		return 2
	}

	_, _ = fmt.Fprintf(deps.Stderr, "hugo: %s\n", telemetry.ScrubString(err.Error(), false))
	return 1
}

// normalizeArgs maps the legacy single-dash -version flag to --version before
// Cobra parses flags, without touching arguments after `dev`.
func normalizeArgs(args []string) []string {
	out := make([]string, len(args))
	copy(out, args)
	for i, a := range out {
		if a == "--" || a == "dev" {
			break
		}
		if a == "-version" {
			out[i] = "--version"
		}
	}
	return out
}

func newRootCommand(deps *core.Deps) *cobra.Command {
	var showVersion bool
	opts := deps.Options

	root := &cobra.Command{
		Use:                "hugo",
		Short:              "HUGO command-line client and developer helper",
		SilenceErrors:      true,
		SilenceUsage:       true,
		DisableSuggestions: true,
		CompletionOptions:  cobra.CompletionOptions{DisableDefaultCmd: true},
		Args: func(_ *cobra.Command, args []string) error {
			if len(args) > 0 {
				return &core.UsageError{Msg: "unknown command (run hugo --help)"}
			}
			return nil
		},
		RunE: func(cmd *cobra.Command, _ []string) error {
			if showVersion {
				if opts.JSON {
					return core.WriteJSON(deps.Stdout, map[string]any{
						"version":   buildinfo.FullVersion(),
						"shortHash": buildinfo.ShortHash(),
					})
				}
				_, err := fmt.Fprintln(deps.Stdout, buildinfo.FullVersion())
				return err
			}
			return &core.UsageError{Msg: "missing command (run hugo --help)"}
		},
	}

	root.SetOut(deps.Stdout)
	root.SetErr(deps.Stderr)
	root.SetFlagErrorFunc(func(_ *cobra.Command, _ error) error {
		return &core.UsageError{Msg: "invalid flag (run hugo --help)"}
	})

	root.Flags().BoolVar(&showVersion, "version", false, "Print full 5-part build version and exit")
	root.PersistentFlags().StringVar(&opts.Socket, "socket", "", "Local hugod Unix socket or Windows named pipe path")
	root.PersistentFlags().StringVar(&opts.Cloud, "cloud", "", "HUGO cloud base URL (e.g. https://hugo.localtest.me)")
	root.PersistentFlags().BoolVar(&opts.JSON, "json", false, "Output machine-readable JSON")
	root.PersistentFlags().StringVar(&opts.Token, "token", "", "Bearer token override (never logged)")
	root.PersistentFlags().StringVar(&opts.DataDir, "data-dir", "", "Override HUGO data directory (default ~/.hugo)")
	root.PersistentFlags().BoolVar(&opts.Insecure, "insecure", false, "Allow self-signed TLS for local/dev targets")

	root.AddCommand(
		core.NewVersionCommand(deps),
		core.NewLoginCommand(deps),
		core.NewLinkCommand(deps),
		core.NewLogoutCommand(deps),
		core.NewBotsCommand(deps),
		core.NewChatCommand(deps),
		core.NewRunsCommand(deps),
		newDevCommand(deps),
	)
	for _, fn := range registeredCommands() {
		if c := fn(deps); c != nil {
			root.AddCommand(c)
		}
	}
	root.SetHelpCommand(newSafeHelpCommand(root, deps.Stdout, deps.Stderr))
	return root
}

func newSafeHelpCommand(root *cobra.Command, stdout, stderr io.Writer) *cobra.Command {
	helpCmd := &cobra.Command{
		Use:                "help [command]",
		Short:              "Help about any command",
		SilenceErrors:      true,
		SilenceUsage:       true,
		DisableSuggestions: true,
		RunE: func(_ *cobra.Command, args []string) error {
			if len(args) == 0 {
				return root.Help()
			}
			target, rest, err := root.Find(args)
			if err != nil || target == nil || len(rest) > 0 {
				return &core.UsageError{Msg: "unknown help topic (run hugo --help)"}
			}
			return target.Help()
		},
	}
	helpCmd.SetOut(stdout)
	helpCmd.SetErr(stderr)
	helpCmd.SetFlagErrorFunc(func(_ *cobra.Command, _ error) error {
		return &core.UsageError{Msg: "invalid help flag (run hugo --help)"}
	})
	return helpCmd
}

func newDevCommand(deps *core.Deps) *cobra.Command {
	return &cobra.Command{
		Use:                "dev <token|fakes> [args]",
		Short:              "Developer helpers for local/CI token minting and fake providers",
		SilenceErrors:      true,
		SilenceUsage:       true,
		DisableSuggestions: true,
		DisableFlagParsing: true,
		RunE: func(cmd *cobra.Command, args []string) error {
			code := runDev(cmd.Context(), args, deps.Stdout, deps.Stderr, deps.Env)
			if code == 0 {
				return nil
			}
			return &core.ExitError{Code: code}
		},
	}
}

func runDev(ctx context.Context, args []string, stdout, stderr io.Writer, env map[string]string) int {
	if len(args) == 0 || args[0] == "-h" || args[0] == "--help" || args[0] == "help" {
		printDevUsage(stdout)
		return 0
	}
	switch args[0] {
	case "token":
		return dev.RunToken(ctx, args[1:], stdout, stderr, env)
	case "fakes":
		return dev.RunFakes(ctx, args[1:], stdout, stderr, env)
	default:
		_, _ = fmt.Fprintln(stderr, "hugo dev: unknown subcommand")
		printDevUsage(stderr)
		return 2
	}
}

func printDevUsage(w io.Writer) {
	_, _ = fmt.Fprintln(w, "usage: hugo dev <token|fakes> [args]")
	_, _ = fmt.Fprintln(w, "  token  --user <email> [--account acme] [--ttl 15m]")
	_, _ = fmt.Fprintln(w, "  fakes  fly <create|list|start|stop|suspend|delete|cleanup> --app <app> [flags]")
}
