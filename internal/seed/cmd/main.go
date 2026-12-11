// Command seed runs HUGO's idempotent demo seed runner for `make seed`.
// It delegates directly to seed.RunCLI (the same cobra command mounted on
// `hugo-cloud seed`).
package main

import (
	"context"
	"os"
	"os/signal"
	"syscall"

	"github.com/hugo-ai/hugo/internal/seed"
)

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	os.Exit(seed.RunCLI(ctx, os.Args[1:], os.Stdout, os.Stderr, seed.CommandDeps{}))
}
