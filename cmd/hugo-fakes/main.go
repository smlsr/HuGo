// Command hugo-fakes runs non-production test doubles under /fake/<name> and
// exposes build-stamped liveness health at /healthz. It refuses to start when
// HUGO_ENV=prod.
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"

	"github.com/hugo-ai/hugo/internal/buildinfo"
)

const (
	serviceName        = "hugo-fakes"
	defaultListenAddr  = ":8080"
	defaultFixturesDir = "fixtures/data"
)

func main() {
	os.Exit(run(os.Args[1:], os.Getenv, os.Stdout, os.Stderr))
}

func run(args []string, getenv func(string) string, stdout, stderr io.Writer) int {
	// Handle --version / version before checking HUGO_ENV or binding sockets
	// so `make build` version verification works in every environment.
	if len(args) > 0 && (args[0] == "--version" || args[0] == "-version" || args[0] == "version") {
		_, _ = fmt.Fprintln(stdout, buildinfo.FullVersion())
		return 0
	}

	if len(args) > 0 && (args[0] == "--healthcheck" || args[0] == "-healthcheck" || args[0] == "healthcheck") {
		addr := resolveListenAddr("", getenv)
		if err := probeHealthz(addr); err != nil {
			_, _ = fmt.Fprintf(stderr, "healthcheck failed: %v\n", err)
			return 1
		}
		return 0
	}

	env := strings.TrimSpace(getenv("HUGO_ENV"))
	if strings.EqualFold(env, "prod") || strings.EqualFold(env, "production") {
		_, _ = fmt.Fprintln(stderr, "fakes are disabled in prod")
		return 1
	}

	fs := flag.NewFlagSet(serviceName, flag.ContinueOnError)
	fs.SetOutput(stderr)
	addrFlag := fs.String("addr", "", "HTTP listen address (default HUGO_FAKES_ADDR or :8080)")
	fixturesFlag := fs.String("fixtures", "", "fixtures data directory (default HUGO_FIXTURES_DIR or fixtures/data)")
	if err := fs.Parse(args); err != nil {
		return 2
	}

	addr := resolveListenAddr(*addrFlag, getenv)
	fixturesDir := strings.TrimSpace(*fixturesFlag)
	if fixturesDir == "" {
		fixturesDir = strings.TrimSpace(getenv("HUGO_FIXTURES_DIR"))
	}
	if fixturesDir == "" {
		fixturesDir = defaultFixturesDir
	}

	logger := newLogger(stdout)

	mux, err := newMux(fixturesDir)
	if err != nil {
		logger.Error("failed to initialize fakes", "error", err.Error())
		return 1
	}

	srv := &http.Server{
		Addr:              addr,
		Handler:           mux,
		ReadHeaderTimeout: 10 * time.Second,
	}

	ln, err := net.Listen("tcp", addr)
	if err != nil {
		logger.Error("failed to bind listen address", "addr", addr, "error", err.Error())
		return 1
	}

	logger.Info("hugo-fakes listening",
		"addr", ln.Addr().String(),
		"env", env,
		"fixtures_dir", fixturesDir,
	)

	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()

	errCh := make(chan error, 1)
	go func() {
		errCh <- srv.Serve(ln)
	}()

	select {
	case <-ctx.Done():
		shutdownCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_ = srv.Shutdown(shutdownCtx)
		return 0
	case err := <-errCh:
		if err != nil && !errors.Is(err, http.ErrServerClosed) {
			logger.Error("server exited with error", "error", err.Error())
			return 1
		}
		return 0
	}
}

func newMux(fixturesDir string) (*http.ServeMux, error) {
	mux := http.NewServeMux()
	healthHandler := buildinfo.Handler(serviceName)
	mux.Handle("/healthz", healthHandler)
	mux.Handle("/fake/healthz", healthHandler)

	if err := registerFakes(mux, fixturesDir); err != nil {
		return nil, err
	}
	return mux, nil
}

// mountFake registers h at both /fake/<name> and /fake/<name>/, stripping the
// /fake/<name> prefix and normalizing an empty remainder to "/".
func mountFake(mux *http.ServeMux, name string, h http.Handler) {
	prefix := "/fake/" + strings.Trim(name, "/")
	wrapped := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		r2 := r.Clone(r.Context())
		trimmed := strings.TrimPrefix(r.URL.Path, prefix)
		if trimmed == "" {
			trimmed = "/"
		}
		r2.URL.Path = trimmed
		if r.URL.RawPath != "" {
			rawTrimmed := strings.TrimPrefix(r.URL.RawPath, prefix)
			if rawTrimmed == "" {
				rawTrimmed = "/"
			}
			r2.URL.RawPath = rawTrimmed
		}
		h.ServeHTTP(w, r2)
	})
	mux.Handle(prefix, wrapped)
	mux.Handle(prefix+"/", wrapped)
}

// mountFakeWellKnown registers RFC 8414 / RFC 9728 path-inserted well-known
// discovery routes (`/.well-known/<kind>/fake/<name>`) on mux for a fake
// mounted under `/fake/<name>`.
func mountFakeWellKnown(mux *http.ServeMux, name string, h http.Handler) {
	suffix := "/fake/" + strings.Trim(name, "/")
	for _, wk := range []string{
		"/.well-known/oauth-authorization-server",
		"/.well-known/openid-configuration",
		"/.well-known/oauth-protected-resource",
	} {
		mux.Handle(wk+suffix, h)
	}
}

func resolveListenAddr(flagVal string, getenv func(string) string) string {
	if v := strings.TrimSpace(flagVal); v != "" {
		return v
	}
	if v := strings.TrimSpace(getenv("HUGO_FAKES_ADDR")); v != "" {
		return v
	}
	if p := strings.TrimSpace(getenv("PORT")); p != "" {
		if strings.HasPrefix(p, ":") {
			return p
		}
		return ":" + p
	}
	return defaultListenAddr
}

func probeHealthz(listenAddr string) error {
	_, port, err := net.SplitHostPort(listenAddr)
	if err != nil || port == "" {
		port = "8080"
	}
	client := &http.Client{Timeout: 2 * time.Second}
	resp, err := client.Get("http://127.0.0.1:" + port + "/healthz")
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("unexpected status %d", resp.StatusCode)
	}
	return nil
}

func newLogger(w io.Writer) *slog.Logger {
	h := slog.NewJSONHandler(w, &slog.HandlerOptions{
		ReplaceAttr: func(_ []string, a slog.Attr) slog.Attr {
			if a.Key == slog.TimeKey {
				a.Key = "ts"
			}
			return a
		},
	})
	return slog.New(h).With(
		"service", serviceName,
		"version", buildinfo.FullVersion(),
		"commit", buildinfo.ShortHash(),
	)
}
