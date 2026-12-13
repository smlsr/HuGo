package main

import (
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"github.com/spf13/cobra"

	"github.com/hugo-ai/hugo/cmd/hugo/core"
	plugincli "github.com/hugo-ai/hugo/internal/plugins/cli"
	"github.com/hugo-ai/hugo/pkg/ports"
)

func init() {
	registerCommand(newPluginCommand)
}

func newPluginCommand(deps *core.Deps) *cobra.Command {
	pluginCmd := &cobra.Command{
		Use:                "plugin",
		Short:              "Author, validate, pack, publish, and install HUGO plugins",
		SilenceErrors:      true,
		SilenceUsage:       true,
		DisableSuggestions: true,
		Args: func(_ *cobra.Command, args []string) error {
			if len(args) > 0 {
				return &core.UsageError{Msg: "hugo plugin: unknown subcommand (valid: init, validate, pack, publish, install, key)"}
			}
			return nil
		},
		RunE: func(cmd *cobra.Command, _ []string) error {
			return cmd.Help()
		},
	}
	pluginCmd.SetFlagErrorFunc(func(_ *cobra.Command, _ error) error {
		return &core.UsageError{Msg: "hugo plugin: invalid flag"}
	})

	pluginCmd.AddCommand(
		newPluginInitCommand(deps),
		newPluginValidateCommand(deps),
		newPluginPackCommand(deps),
		newPluginPublishCommand(deps),
		newPluginInstallCommand(deps),
		newPluginKeyCommand(deps),
	)
	return pluginCmd
}

func newPluginInitCommand(deps *core.Deps) *cobra.Command {
	var (
		version     string
		description string
		author      string
		license     string
		mcpURL      string
		skillName   string
		force       bool
	)

	cmd := &cobra.Command{
		Use:                "init <name> [dir]",
		Short:              "Scaffold a minimal HUGO plugin with one MCP server and one skill",
		SilenceErrors:      true,
		SilenceUsage:       true,
		DisableSuggestions: true,
		Args: func(_ *cobra.Command, args []string) error {
			if len(args) < 1 || len(args) > 2 {
				return &core.UsageError{Msg: "hugo plugin init: expected <name> [dir]"}
			}
			return nil
		},
		RunE: func(cmd *cobra.Command, args []string) error {
			dir := ""
			if len(args) == 2 {
				dir = args[1]
			}
			svc := newPluginService(deps)
			res, err := svc.Init(cmd.Context(), plugincli.ScaffoldOptions{
				Name:        args[0],
				Dir:         dir,
				Version:     version,
				Description: description,
				Author:      author,
				License:     license,
				MCPURL:      mcpURL,
				SkillName:   skillName,
				Force:       force,
			})
			if err != nil {
				return mapPluginErr(err)
			}
			if deps.Options != nil && deps.Options.JSON {
				return core.WriteJSON(stdoutOf(deps), res)
			}
			_, err = fmt.Fprintf(stdoutOf(deps), "Created plugin %s (%s) in %s (%d files)\n", res.Name, res.Version, res.Dir, len(res.Files))
			return err
		},
	}
	cmd.SetFlagErrorFunc(func(_ *cobra.Command, _ error) error {
		return &core.UsageError{Msg: "hugo plugin init: invalid flag"}
	})
	cmd.Flags().StringVar(&version, "version", plugincli.DefaultPluginVersion, "Initial plugin SemVer")
	cmd.Flags().StringVar(&description, "description", "", "Short plugin description")
	cmd.Flags().StringVar(&author, "author", plugincli.DefaultPluginAuthor, "Plugin author name")
	cmd.Flags().StringVar(&license, "license", plugincli.DefaultPluginLicense, "SPDX license identifier")
	cmd.Flags().StringVar(&mcpURL, "mcp-url", "", "Optional remote HTTPS MCP server URL")
	cmd.Flags().StringVar(&skillName, "skill", "", "Optional scaffolded skill name (defaults to plugin name)")
	cmd.Flags().BoolVar(&force, "force", false, "Overwrite existing files in target directory")
	return cmd
}

func newPluginValidateCommand(deps *core.Deps) *cobra.Command {
	var (
		sigPath          string
		publicKeyPath    string
		allowedHosts     []string
		requireSignature bool
	)

	cmd := &cobra.Command{
		Use:                "validate [path]",
		Short:              "Validate a plugin folder or .hugoplugin archive",
		SilenceErrors:      true,
		SilenceUsage:       true,
		DisableSuggestions: true,
		Args: func(_ *cobra.Command, args []string) error {
			if len(args) > 1 {
				return &core.UsageError{Msg: "hugo plugin validate: expected at most one [path] argument"}
			}
			return nil
		},
		RunE: func(cmd *cobra.Command, args []string) error {
			targetPath := ""
			if len(args) == 1 {
				targetPath = args[0]
			}
			svc := newPluginService(deps)
			res, err := svc.Validate(cmd.Context(), plugincli.ValidateOptions{
				Path:             targetPath,
				SigPath:          sigPath,
				PublicKeyPath:    publicKeyPath,
				AllowedHosts:     allowedHosts,
				RequireSignature: requireSignature,
			})
			if err != nil {
				return mapPluginErr(err)
			}
			if deps.Options != nil && deps.Options.JSON {
				return core.WriteJSON(stdoutOf(deps), res)
			}
			sigStatus := "unsigned"
			if res.SignaturePresent {
				if res.SignatureVerified {
					sigStatus = "signature verified"
				} else {
					sigStatus = "signature present (unverified)"
				}
			}
			_, err = fmt.Fprintf(
				stdoutOf(deps),
				"OK %s@%s (%s) — %d remote MCP, %d stdio MCP, %d skill(s), %d skipped, %s\n",
				res.Report.Name,
				res.Report.Version,
				res.Report.Digest,
				len(res.Report.MCPServers),
				len(res.Report.StdioServers),
				len(res.Report.Skills),
				len(res.Report.Skipped),
				sigStatus,
			)
			return err
		},
	}
	cmd.SetFlagErrorFunc(func(_ *cobra.Command, _ error) error {
		return &core.UsageError{Msg: "hugo plugin validate: invalid flag"}
	})
	cmd.Flags().StringVar(&sigPath, "sig", "", "Path to .sig sidecar file")
	cmd.Flags().StringVar(&publicKeyPath, "public-key", "", "Path to Ed25519 public key file for signature verification")
	cmd.Flags().StringSliceVar(&allowedHosts, "allow-host", nil, "Allow specific remote HTTPS MCP hostnames (local dev opt-in)")
	cmd.Flags().BoolVar(&requireSignature, "require-signature", false, "Fail if archive signature is absent or cannot be verified")
	return cmd
}

func newPluginPackCommand(deps *core.Deps) *cobra.Command {
	var (
		outDir       string
		keyPath      string
		publisher    string
		allowedHosts []string
	)

	cmd := &cobra.Command{
		Use:                "pack [path]",
		Short:              "Validate, pack (<name>-<version>.hugoplugin), and sign (.sig) a plugin",
		SilenceErrors:      true,
		SilenceUsage:       true,
		DisableSuggestions: true,
		Args: func(_ *cobra.Command, args []string) error {
			if len(args) > 1 {
				return &core.UsageError{Msg: "hugo plugin pack: expected at most one [path] argument"}
			}
			return nil
		},
		RunE: func(cmd *cobra.Command, args []string) error {
			targetPath := ""
			if len(args) == 1 {
				targetPath = args[0]
			}
			svc := newPluginService(deps)
			res, err := svc.Pack(cmd.Context(), plugincli.PackOptions{
				Path:         targetPath,
				OutDir:       outDir,
				KeyPath:      keyPath,
				Publisher:    publisher,
				AllowedHosts: allowedHosts,
			})
			if err != nil {
				return mapPluginErr(err)
			}
			if deps.Options != nil && deps.Options.JSON {
				return core.WriteJSON(stdoutOf(deps), res)
			}
			_, err = fmt.Fprintf(
				stdoutOf(deps),
				"Packed %s (%d bytes) and %s (%s)\n",
				res.ArchivePath,
				res.SizeBytes,
				res.SignaturePath,
				res.Digest,
			)
			return err
		},
	}
	cmd.SetFlagErrorFunc(func(_ *cobra.Command, _ error) error {
		return &core.UsageError{Msg: "hugo plugin pack: invalid flag"}
	})
	cmd.Flags().StringVarP(&outDir, "out", "o", "", "Output directory for .hugoplugin and .sig (defaults to current directory)")
	cmd.Flags().StringVar(&keyPath, "key", "", "Path to Ed25519 private key file (defaults to configured signing key)")
	cmd.Flags().StringVar(&publisher, "publisher", "", "Optional publisher namespace recorded in .sig metadata")
	cmd.Flags().StringSliceVar(&allowedHosts, "allow-host", nil, "Allow specific remote HTTPS MCP hostnames (local dev opt-in)")
	return cmd
}

func newPluginPublishCommand(deps *core.Deps) *cobra.Command {
	var (
		keyPath      string
		sigPath      string
		publisher    string
		listing      string
		allowedHosts []string
	)

	cmd := &cobra.Command{
		Use:                "publish [path]",
		Short:              "Publish a signed plugin bundle to the HUGO registry",
		SilenceErrors:      true,
		SilenceUsage:       true,
		DisableSuggestions: true,
		Args: func(_ *cobra.Command, args []string) error {
			if len(args) > 1 {
				return &core.UsageError{Msg: "hugo plugin publish: expected at most one [path] argument"}
			}
			return nil
		},
		RunE: func(cmd *cobra.Command, args []string) error {
			targetPath := ""
			if len(args) == 1 {
				targetPath = args[0]
			}
			svc := newPluginService(deps)

			// Fail closed with exit code 2 before resolving network targets when no
			// publisher signing key is configured (AC-2).
			if _, err := plugincli.ResolvePublisherKey(cmd.Context(), svc.Secrets, keyPath, deps.EnvGet); err != nil {
				if errors.Is(err, plugincli.ErrNoPublisherKey) {
					_, pubErr := svc.Publish(cmd.Context(), nil, plugincli.PublishOptions{
						Path:         targetPath,
						KeyPath:      keyPath,
						SigPath:      sigPath,
						Publisher:    publisher,
						Listing:      listing,
						AllowedHosts: allowedHosts,
					})
					return mapPluginErr(pubErr)
				}
				return mapPluginErr(err)
			}

			target, err := deps.ResolveTarget(true, true)
			if err != nil {
				return err
			}
			client, _, err := deps.NewAPIClient(cmd.Context(), target, false)
			if err != nil {
				return err
			}

			res, err := svc.Publish(cmd.Context(), client, plugincli.PublishOptions{
				Path:         targetPath,
				KeyPath:      keyPath,
				SigPath:      sigPath,
				Publisher:    publisher,
				Listing:      listing,
				AllowedHosts: allowedHosts,
			})
			if err != nil {
				return mapPluginErr(err)
			}
			if deps.Options != nil && deps.Options.JSON {
				return core.WriteJSON(stdoutOf(deps), res)
			}
			_, err = fmt.Fprintf(
				stdoutOf(deps),
				"Published %s@%s (%s, listing=%s)\n",
				res.Name,
				res.Version,
				res.Digest,
				res.Listing,
			)
			return err
		},
	}
	cmd.SetFlagErrorFunc(func(_ *cobra.Command, _ error) error {
		return &core.UsageError{Msg: "hugo plugin publish: invalid flag"}
	})
	cmd.Flags().StringVar(&keyPath, "key", "", "Path to Ed25519 publisher private key file")
	cmd.Flags().StringVar(&sigPath, "sig", "", "Path to existing .sig file")
	cmd.Flags().StringVar(&publisher, "publisher", "", "Publisher namespace override")
	cmd.Flags().StringVar(&listing, "listing", "public", "Registry listing visibility (public or unlisted)")
	cmd.Flags().StringSliceVar(&allowedHosts, "allow-host", nil, "Allow specific remote HTTPS MCP hostnames (local dev opt-in)")
	return cmd
}

func newPluginInstallCommand(deps *core.Deps) *cobra.Command {
	var (
		version        string
		yes            bool
		approveScripts bool
		sigPath        string
		publicKeyPath  string
		allowedHosts   []string
	)

	cmd := &cobra.Command{
		Use:                "install <name|path|github-url>",
		Short:              "Install a plugin from the registry, a local folder/.hugoplugin, or a GitHub URL",
		SilenceErrors:      true,
		SilenceUsage:       true,
		DisableSuggestions: true,
		Args: func(_ *cobra.Command, args []string) error {
			if len(args) != 1 {
				return &core.UsageError{Msg: "hugo plugin install: expected <name|path|github-url>"}
			}
			return nil
		},
		RunE: func(cmd *cobra.Command, args []string) error {
			target, err := deps.ResolveTarget(true, false)
			if err != nil {
				return err
			}
			client, _, err := deps.NewAPIClient(cmd.Context(), target, false)
			if err != nil {
				return err
			}
			svc := newPluginService(deps)
			res, err := svc.Install(cmd.Context(), client, plugincli.InstallOptions{
				Source:         args[0],
				Version:        version,
				Yes:            yes,
				ApproveScripts: approveScripts,
				SigPath:        sigPath,
				PublicKeyPath:  publicKeyPath,
				AllowedHosts:   allowedHosts,
				ConfirmIn:      cmd.InOrStdin(),
				ConfirmOut:     stderrOf(deps),
			})
			if err != nil {
				return mapPluginErr(err)
			}
			if deps.Options != nil && deps.Options.JSON {
				return core.WriteJSON(stdoutOf(deps), res)
			}
			_, err = fmt.Fprintf(
				stdoutOf(deps),
				"Installed %s@%s (source=%s, signature_ok=%t)\n",
				res.Name,
				res.Version,
				res.Source,
				res.SignatureOK,
			)
			return err
		},
	}
	cmd.SetFlagErrorFunc(func(_ *cobra.Command, _ error) error {
		return &core.UsageError{Msg: "hugo plugin install: invalid flag"}
	})
	cmd.Flags().StringVar(&version, "version", "", "Optional SemVer version pin when installing from the registry")
	cmd.Flags().BoolVarP(&yes, "yes", "y", false, "Grant explicit consent for core permissions on the install card")
	cmd.Flags().BoolVar(&approveScripts, "approve-scripts", false, "Also consent to declared skillScripts SHA-256 digests")
	cmd.Flags().StringVar(&sigPath, "sig", "", "Path to .sig file when installing a local .hugoplugin archive")
	cmd.Flags().StringVar(&publicKeyPath, "public-key", "", "Path to Ed25519 public key for local archive verification")
	cmd.Flags().StringSliceVar(&allowedHosts, "allow-host", nil, "Allow specific remote HTTPS MCP or GitHub hostnames")
	return cmd
}

func newPluginKeyCommand(deps *core.Deps) *cobra.Command {
	keyCmd := &cobra.Command{
		Use:                "key",
		Short:              "Manage Ed25519 publisher signing keys",
		SilenceErrors:      true,
		SilenceUsage:       true,
		DisableSuggestions: true,
		Args: func(_ *cobra.Command, args []string) error {
			if len(args) > 0 {
				return &core.UsageError{Msg: "hugo plugin key: unknown subcommand (valid: add)"}
			}
			return nil
		},
		RunE: func(cmd *cobra.Command, _ []string) error {
			return cmd.Help()
		},
	}
	keyCmd.SetFlagErrorFunc(func(_ *cobra.Command, _ error) error {
		return &core.UsageError{Msg: "hugo plugin key: invalid flag"}
	})
	keyCmd.AddCommand(newPluginKeyAddCommand(deps))
	return keyCmd
}

func newPluginKeyAddCommand(deps *core.Deps) *cobra.Command {
	var (
		keyPath     string
		publisherID string
		localOnly   bool
	)

	cmd := &cobra.Command{
		Use:                "add",
		Short:              "Generate or import an Ed25519 publisher signing key and register its public key",
		SilenceErrors:      true,
		SilenceUsage:       true,
		DisableSuggestions: true,
		Args: func(_ *cobra.Command, args []string) error {
			if len(args) > 0 {
				return &core.UsageError{Msg: "hugo plugin key add: unexpected argument"}
			}
			return nil
		},
		RunE: func(cmd *cobra.Command, _ []string) error {
			svc := newPluginService(deps)
			var client plugincli.APIClient
			if !localOnly {
				target, err := deps.ResolveTarget(true, true)
				if err != nil {
					return err
				}
				c, _, err := deps.NewAPIClient(cmd.Context(), target, false)
				if err != nil {
					return err
				}
				client = c
			}
			res, err := svc.AddPublisherKey(cmd.Context(), client, plugincli.AddPublisherKeyOptions{
				KeyPath:     keyPath,
				PublisherID: publisherID,
				LocalOnly:   localOnly,
			})
			if err != nil {
				return mapPluginErr(err)
			}
			if deps.Options != nil && deps.Options.JSON {
				return core.WriteJSON(stdoutOf(deps), res)
			}
			_, err = fmt.Fprintf(
				stdoutOf(deps),
				"Configured publisher signing key %s (registered=%t)\n%s",
				res.KeyID,
				res.Registered,
				res.PublicKey,
			)
			return err
		},
	}
	cmd.SetFlagErrorFunc(func(_ *cobra.Command, _ error) error {
		return &core.UsageError{Msg: "hugo plugin key add: invalid flag"}
	})
	cmd.Flags().StringVar(&keyPath, "key", "", "Import an existing Ed25519 private key file instead of generating a new one")
	cmd.Flags().StringVar(&publisherID, "publisher", "", "Publisher ID or namespace on the registry")
	cmd.Flags().BoolVar(&localOnly, "local", false, "Store publisher signing key locally without calling the registry API")
	return cmd
}

func newPluginService(deps *core.Deps) *plugincli.Service {
	var secrets ports.Secrets
	if deps != nil && deps.Secrets != nil {
		secrets = deps.Secrets
	} else {
		secrets = &plugincli.LocalKeychainStore{
			Dir: filepath.Join(resolvePluginDataDir(deps), "keychain"),
		}
	}
	var envFn func(string) string
	if deps != nil {
		envFn = deps.EnvGet
	}
	var idemFn func() string
	if deps != nil {
		idemFn = deps.IdempotencyKeyFn
	}
	svc := &plugincli.Service{
		Secrets:          secrets,
		EnvGet:           envFn,
		IdempotencyKeyFn: idemFn,
	}
	if deps != nil && deps.Logger != nil {
		svc.Logger = deps.Logger
	}
	return svc
}

func resolvePluginDataDir(deps *core.Deps) string {
	if deps != nil && deps.Options != nil {
		if dir := strings.TrimSpace(deps.Options.DataDir); dir != "" {
			return dir
		}
	}
	if deps != nil {
		if dir := deps.EnvGet("HUGO_DATA_DIR"); dir != "" {
			return dir
		}
	} else if dir := strings.TrimSpace(os.Getenv("HUGO_DATA_DIR")); dir != "" {
		return dir
	}
	home, err := os.UserHomeDir()
	if err != nil || strings.TrimSpace(home) == "" {
		return filepath.Join(os.TempDir(), ".hugo")
	}
	return filepath.Join(home, ".hugo")
}

func stdoutOf(deps *core.Deps) io.Writer {
	if deps != nil && deps.Stdout != nil {
		return deps.Stdout
	}
	return os.Stdout
}

func stderrOf(deps *core.Deps) io.Writer {
	if deps != nil && deps.Stderr != nil {
		return deps.Stderr
	}
	return os.Stderr
}

func mapPluginErr(err error) error {
	var exitErr *plugincli.ExitCodeError
	if errors.As(err, &exitErr) && exitErr != nil {
		return &core.ExitError{Code: exitErr.Code, Msg: exitErr.Msg}
	}
	return err
}
