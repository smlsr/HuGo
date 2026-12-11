// Command hugo is the HUGO CLI and developer helper.
package main

import (
	"context"
	"fmt"
	"io"
	"os"

	"github.com/hugo-ai/hugo/cmd/hugo/dev"
	"github.com/hugo-ai/hugo/internal/buildinfo"
)

func main() {
	os.Exit(run(context.Background(), os.Args[1:], os.Stdout, os.Stderr, dev.EnvMapFromEnviron(os.Environ())))
}

func run(ctx context.Context, args []string, stdout, stderr io.Writer, env map[string]string) int {
	if len(args) == 0 {
		printUsage(stderr)
		return 2
	}

	switch args[0] {
	case "--version", "-version", "version":
		fmt.Fprintln(stdout, buildinfo.FullVersion())
		return 0
	case "-h", "--help", "help":
		printUsage(stdout)
		return 0
	case "dev":
		return runDev(ctx, args[1:], stdout, stderr, env)
	default:
		fmt.Fprintf(stderr, "hugo: unknown command %q\n", args[0])
		printUsage(stderr)
		return 2
	}
}

func runDev(ctx context.Context, args []string, stdout, stderr io.Writer, env map[string]string) int {
	if len(args) == 0 || args[0] == "-h" || args[0] == "--help" || args[0] == "help" {
		fmt.Fprintln(stdout, "usage: hugo dev token --user <email> [--account acme] [--ttl 15m]")
		return 0
	}
	switch args[0] {
	case "token":
		return dev.RunToken(ctx, args[1:], stdout, stderr, env)
	default:
		fmt.Fprintf(stderr, "hugo dev: unknown subcommand %q\n", args[0])
		fmt.Fprintln(stderr, "usage: hugo dev token --user <email> [--account acme] [--ttl 15m]")
		return 2
	}
}

func printUsage(w io.Writer) {
	fmt.Fprintln(w, "usage: hugo [--version|version|dev token --user <email> [--account acme] [--ttl 15m]]")
}
