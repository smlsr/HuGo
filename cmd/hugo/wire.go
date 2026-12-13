package main

import (
	"fmt"
	"path/filepath"
	"strings"

	"github.com/spf13/cobra"

	cachecmd "github.com/hugo-ai/hugo/cmd/hugo/cache"
	"github.com/hugo-ai/hugo/cmd/hugo/core"
	"github.com/hugo-ai/hugo/cmd/hugo/models"
	"github.com/hugo-ai/hugo/internal/bot/service"
	"github.com/hugo-ai/hugo/internal/boxproto"
)

// CommandRegistrar constructs an optional top-level subcommand wired into the
// hugo CLI root (used by downstream feature tickets such as RUN-SERVICE,
// MCP-SERVE, PLG-CLI, and BOX-TRANSPORT).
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
	registerCommand(newComputersCommand)
	registerCommand(cachecmd.NewCommand)
	registerCommand(models.NewCommand)
}

func newComputersCommand(deps *core.Deps) *cobra.Command {
	computers := &cobra.Command{
		Use:                "computers",
		Short:              "Inspect companion computers and hugo-boxd transport health",
		SilenceErrors:      true,
		SilenceUsage:       true,
		DisableSuggestions: true,
		Args: func(_ *cobra.Command, args []string) error {
			if len(args) > 0 {
				return &core.UsageError{Msg: "unknown computers subcommand (run hugo computers --help)"}
			}
			return nil
		},
		RunE: func(_ *cobra.Command, _ []string) error {
			return &core.UsageError{Msg: "missing computers subcommand (run hugo computers --help)"}
		},
	}
	computers.SetFlagErrorFunc(func(_ *cobra.Command, _ error) error {
		return &core.UsageError{Msg: "invalid computers flag (run hugo computers --help)"}
	})

	var (
		boxURL     string
		relayURL   string
		relayToken string
		pinFile    string
	)

	healthCmd := &cobra.Command{
		Use:                "health <target>",
		Short:              "Check hugo-boxd health and 5-part version for a companion computer",
		SilenceErrors:      true,
		SilenceUsage:       true,
		DisableSuggestions: true,
		Args: func(_ *cobra.Command, args []string) error {
			if len(args) != 1 || strings.TrimSpace(args[0]) == "" {
				return &core.UsageError{Msg: "usage: hugo computers health <target>"}
			}
			return nil
		},
		RunE: func(cmd *cobra.Command, args []string) error {
			target := strings.TrimSpace(args[0])
			opts := deps.Options
			if opts == nil {
				opts = &core.Options{}
			}

			resolvedURL := strings.TrimSpace(boxURL)
			if resolvedURL == "" {
				resolvedURL = deps.EnvGet("HUGO_BOXD_URL")
			}
			if resolvedURL == "" && target == "local" {
				resolvedURL = "http://127.0.0.1:7718"
			}

			resolvedRelay := strings.TrimSpace(relayURL)
			if resolvedRelay == "" {
				resolvedRelay = deps.EnvGet("HUGO_BOX_RELAY_URL")
			}
			resolvedRelayToken := strings.TrimSpace(relayToken)
			if resolvedRelayToken == "" {
				resolvedRelayToken = deps.EnvGet("HUGO_BOX_RELAY_TOKEN")
			}

			token := strings.TrimSpace(opts.Token)
			if token == "" {
				token = deps.EnvGet("HUGO_BOX_TOKEN")
			}

			var relayCfg *boxproto.RelayConfig
			if resolvedRelay != "" {
				relayCfg = &boxproto.RelayConfig{
					HubURL:     resolvedRelay,
					RelayToken: resolvedRelayToken,
					ComputerID: target,
				}
			}

			if resolvedURL == "" && relayCfg == nil {
				return &core.ExitError{Code: 1, Msg: "box endpoint URL required (pass --url or set HUGO_BOXD_URL)"}
			}

			var pinStore boxproto.PinStore
			resolvedPinFile := strings.TrimSpace(pinFile)
			if resolvedPinFile == "" {
				resolvedPinFile = deps.EnvGet("HUGO_BOX_PIN_FILE")
			}
			if resolvedPinFile == "" && token != "" {
				if dataDir := strings.TrimSpace(opts.DataDir); dataDir != "" {
					resolvedPinFile = filepath.Join(dataDir, "box-pins.json")
				} else if home := deps.EnvGet("HOME"); home != "" {
					resolvedPinFile = filepath.Join(home, ".hugo", "box-pins.json")
				}
			}
			if resolvedPinFile != "" {
				pinStore = boxproto.NewFilePinStore(resolvedPinFile)
			} else {
				pinStore = boxproto.NewMemoryPinStore()
			}

			report, err := boxproto.CheckComputerHealth(cmd.Context(), boxproto.ComputerHealthOptions{
				Target:   target,
				URL:      resolvedURL,
				Token:    token,
				Relay:    relayCfg,
				PinStore: pinStore,
			})
			if err != nil {
				return &core.ExitError{Code: 1, Msg: err.Error()}
			}

			if opts.JSON {
				return core.WriteJSON(deps.Stdout, report)
			}
			_, err = fmt.Fprintf(deps.Stdout, "%s %s\n", report.Status, report.Version)
			return err
		},
	}
	healthCmd.SetFlagErrorFunc(func(_ *cobra.Command, _ error) error {
		return &core.UsageError{Msg: "invalid computers health flag (run hugo computers health --help)"}
	})
	healthCmd.Flags().StringVar(&boxURL, "url", "", "hugo-boxd base URL (default http://127.0.0.1:7718 for local)")
	healthCmd.Flags().StringVar(&relayURL, "relay", "", "Cloud tunnel hub relay URL fallback")
	healthCmd.Flags().StringVar(&relayToken, "relay-token", "", "Cloud tunnel hub relay token (never logged)")
	healthCmd.Flags().StringVar(&pinFile, "pin-file", "", "Path to Ed25519 box key pin store JSON file")

	computers.AddCommand(healthCmd)
	return computers
}
