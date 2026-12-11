// Command hugo-cloud is the HUGO cloud control-plane binary.
//
// Exposes `--version` / `version`, an optional `--listen` /healthz server
// (INF-MAKE-BUILD), and `migrate <up|status|check>` (INF-MIGRATE) until
// INF-CLOUD-SKELETON wires roles and the full HTTP gateway.
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/hugo-ai/hugo/internal/buildinfo"
)

const serviceName = "hugo-cloud"

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	os.Exit(runCLI(ctx, os.Args[1:], os.Stdout, os.Stderr, os.LookupEnv))
}

func runCLI(ctx context.Context, args []string, stdout, stderr io.Writer, lookupEnv func(string) (string, bool)) int {
	if len(args) > 0 {
		switch args[0] {
		case "migrate":
			return runMigrateIO(ctx, args[1:], stdout, stderr, lookupEnv)
		case "version":
			fmt.Fprintln(stdout, buildinfo.FullVersion())
			return 0
		case "help":
			printRootUsage(stdout)
			return 0
		}
	}

	fs := flag.NewFlagSet(serviceName, flag.ContinueOnError)
	fs.SetOutput(stderr)
	showVersion := fs.Bool("version", false, "print build version and exit")
	listenAddr := fs.String("listen", "", "HTTP listen address to serve /healthz (e.g. 127.0.0.1:8080)")
	fs.Usage = func() {
		printRootUsage(stderr)
		fs.PrintDefaults()
	}

	if err := fs.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return 0
		}
		return 2
	}
	if *showVersion {
		fmt.Fprintln(stdout, buildinfo.FullVersion())
		return 0
	}
	if fs.NArg() > 0 {
		fmt.Fprintf(stderr, "%s: unexpected arguments: %v\n", serviceName, fs.Args())
		fs.Usage()
		return 2
	}
	if *listenAddr == "" {
		fs.Usage()
		return 0
	}

	return serveHealthz(ctx, *listenAddr, stderr)
}

func printRootUsage(w io.Writer) {
	fmt.Fprintf(w, "Usage: %s [migrate <up|status|check> [flags] | --version | version | --listen <addr>]\n", serviceName)
}

func serveHealthz(ctx context.Context, addr string, stderr io.Writer) int {
	ln, err := net.Listen("tcp", addr)
	if err != nil {
		fmt.Fprintf(stderr, "%s: listen %s: %v\n", serviceName, addr, err)
		return 1
	}
	defer ln.Close()

	mux := http.NewServeMux()
	mux.Handle("/healthz", buildinfo.Handler(serviceName))

	srv := &http.Server{
		Handler:           mux,
		ReadHeaderTimeout: 5 * time.Second,
	}

	fmt.Fprintf(stderr, "%s: listening on http://%s\n", serviceName, ln.Addr().String())

	errCh := make(chan error, 1)
	go func() {
		if serveErr := srv.Serve(ln); serveErr != nil && !errors.Is(serveErr, http.ErrServerClosed) {
			errCh <- serveErr
		}
		close(errCh)
	}()

	select {
	case serveErr := <-errCh:
		if serveErr != nil {
			fmt.Fprintf(stderr, "%s: serve: %v\n", serviceName, serveErr)
			return 1
		}
		return 0
	case <-ctx.Done():
		shutdownCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		if err := srv.Shutdown(shutdownCtx); err != nil {
			fmt.Fprintf(stderr, "%s: shutdown: %v\n", serviceName, err)
			return 1
		}
		return 0
	}
}
