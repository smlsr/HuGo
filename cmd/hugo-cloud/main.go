// Command hugo-cloud is the HUGO cloud control-plane binary.
//
// This bootstrap entrypoint exposes `--version` / `version` and an optional
// `--listen` /healthz server using internal/buildinfo until INF-MIGRATE and
// INF-CLOUD-SKELETON wire roles, migrations, and the full HTTP gateway.
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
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
	os.Exit(run(os.Args[1:]))
}

func run(args []string) int {
	if len(args) > 0 && args[0] == "version" {
		fmt.Println(buildinfo.FullVersion())
		return 0
	}

	fs := flag.NewFlagSet(serviceName, flag.ContinueOnError)
	fs.SetOutput(os.Stderr)
	showVersion := fs.Bool("version", false, "print build version and exit")
	listenAddr := fs.String("listen", "", "HTTP listen address to serve /healthz (e.g. 127.0.0.1:8080)")
	fs.Usage = func() {
		fmt.Fprintf(os.Stderr, "Usage: %s [--version | version | --listen <addr>]\n", serviceName)
		fs.PrintDefaults()
	}

	if err := fs.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return 0
		}
		return 2
	}
	if *showVersion {
		fmt.Println(buildinfo.FullVersion())
		return 0
	}
	if fs.NArg() > 0 {
		fmt.Fprintf(os.Stderr, "%s: unexpected arguments: %v\n", serviceName, fs.Args())
		fs.Usage()
		return 2
	}
	if *listenAddr == "" {
		fs.Usage()
		return 0
	}

	return serveHealthz(*listenAddr)
}

func serveHealthz(addr string) int {
	ln, err := net.Listen("tcp", addr)
	if err != nil {
		fmt.Fprintf(os.Stderr, "%s: listen %s: %v\n", serviceName, addr, err)
		return 1
	}
	defer ln.Close()

	mux := http.NewServeMux()
	mux.Handle("/healthz", buildinfo.Handler(serviceName))

	srv := &http.Server{
		Handler:           mux,
		ReadHeaderTimeout: 5 * time.Second,
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	fmt.Fprintf(os.Stderr, "%s: listening on http://%s\n", serviceName, ln.Addr().String())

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
			fmt.Fprintf(os.Stderr, "%s: serve: %v\n", serviceName, serveErr)
			return 1
		}
		return 0
	case <-ctx.Done():
		shutdownCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		if err := srv.Shutdown(shutdownCtx); err != nil {
			fmt.Fprintf(os.Stderr, "%s: shutdown: %v\n", serviceName, err)
			return 1
		}
		return 0
	}
}
