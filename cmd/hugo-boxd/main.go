// Command hugo-boxd is the HUGO companion computer sandbox daemon.
//
// It serves /healthz (stamped with X-Hugo-Version and X-Hugo-Commit via
// internal/buildinfo) and /box (authenticated WebSocket + Ed25519 identity
// challenge-response + yamux + JSON-RPC 2.0 via internal/boxproto).
package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"github.com/hugo-ai/hugo/internal/boxproto"
	"github.com/hugo-ai/hugo/internal/buildinfo"
	"github.com/hugo-ai/hugo/internal/telemetry"
	"github.com/hugo-ai/hugo/pkg/ports"
)

const (
	serviceName       = "hugo-boxd"
	defaultListenAddr = "0.0.0.0:7718"
)

type runConfig struct {
	stdout io.Writer
	stderr io.Writer
	getenv func(string) string
}

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	os.Exit(run(ctx, os.Args[1:], runConfig{
		stdout: os.Stdout,
		stderr: os.Stderr,
		getenv: os.Getenv,
	}))
}

func run(ctx context.Context, args []string, cfg runConfig) int {
	if cfg.stdout == nil {
		cfg.stdout = os.Stdout
	}
	if cfg.stderr == nil {
		cfg.stderr = os.Stderr
	}
	if cfg.getenv == nil {
		cfg.getenv = os.Getenv
	}

	if len(args) > 0 && args[0] == "version" {
		if len(args) > 1 {
			_, _ = fmt.Fprintf(cfg.stderr, "%s: unexpected arguments\n", serviceName)
			return 2
		}
		_, _ = fmt.Fprintln(cfg.stdout, buildinfo.FullVersion())
		return 0
	}

	if len(args) > 0 && args[0] == "serve" {
		args = args[1:]
	}

	fs := flag.NewFlagSet(serviceName, flag.ContinueOnError)
	fs.SetOutput(io.Discard)

	showVersion := fs.Bool("version", false, "print build version and exit")
	healthcheck := fs.Bool("healthcheck", false, "probe local /healthz and exit")
	expectedVersion := fs.String("expected-version", "", "optional version required by --healthcheck")
	listenAddr := fs.String("listen", "", "HTTP listen address for /healthz and /box (e.g. 0.0.0.0:7718)")
	keyFile := fs.String("key-file", "", "path to persisted Ed25519 identity private key PEM (0600)")
	homeDir := fs.String("home", "", "home directory probed for health stats (default /home/hugo)")
	printPubKey := fs.Bool("print-public-key", false, "ensure Ed25519 identity key exists, print base64 public key, and exit")

	if err := fs.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			printUsage(cfg.stderr)
			return 0
		}
		// Never echo raw flag text so mistyped secret arguments cannot leak.
		_, _ = fmt.Fprintf(cfg.stderr, "%s: invalid flag (run %s --help)\n", serviceName, serviceName)
		return 2
	}

	if *showVersion {
		_, _ = fmt.Fprintln(cfg.stdout, buildinfo.FullVersion())
		return 0
	}
	if fs.NArg() > 0 {
		_, _ = fmt.Fprintf(cfg.stderr, "%s: unexpected arguments (run %s --help)\n", serviceName, serviceName)
		return 2
	}

	addr := strings.TrimSpace(*listenAddr)
	if *healthcheck {
		if addr == "" {
			addr = strings.TrimSpace(cfg.getenv("HUGO_BOXD_LISTEN"))
		}
		if addr == "" {
			addr = defaultListenAddr
		}
		return runHealthcheck(ctx, addr, strings.TrimSpace(*expectedVersion), cfg.stderr)
	}

	resolvedKeyFile := resolveKeyFile(*keyFile, cfg.getenv)
	if *printPubKey {
		pub, _, err := boxproto.LoadOrGenerateIdentity(resolvedKeyFile)
		if err != nil {
			_, _ = fmt.Fprintf(cfg.stderr, "%s: identity key error: %s\n", serviceName, telemetry.ScrubString(err.Error(), false))
			return 1
		}
		_, _ = fmt.Fprintln(cfg.stdout, boxproto.EncodePublicKey(pub))
		return 0
	}

	if addr == "" {
		addr = strings.TrimSpace(cfg.getenv("HUGO_BOXD_LISTEN"))
	}
	if addr == "" {
		printUsage(cfg.stderr)
		return 0
	}

	token := strings.TrimSpace(cfg.getenv("HUGO_BOX_TOKEN"))
	if token == "" {
		_, _ = fmt.Fprintf(cfg.stderr, "%s: HUGO_BOX_TOKEN required\n", serviceName)
		return 1
	}

	resolvedHome := strings.TrimSpace(*homeDir)
	if resolvedHome == "" {
		resolvedHome = strings.TrimSpace(cfg.getenv("HUGO_BOX_HOME"))
	}
	if resolvedHome == "" {
		resolvedHome = strings.TrimSpace(cfg.getenv("HOME"))
	}
	if resolvedHome == "" {
		resolvedHome = ports.BoxHomeDir
	}

	return serveBoxd(ctx, addr, token, resolvedKeyFile, resolvedHome, cfg)
}

func printUsage(w io.Writer) {
	_, _ = fmt.Fprintf(w, "Usage: %s [--version | version | --healthcheck | --print-public-key | [serve] --listen <addr> [--key-file <path>] [--home <dir>]]\n", serviceName)
}

func resolveKeyFile(flagVal string, getenv func(string) string) string {
	if v := strings.TrimSpace(flagVal); v != "" {
		return v
	}
	if v := strings.TrimSpace(getenv("HUGO_BOX_KEY_FILE")); v != "" {
		return v
	}
	if dataDir := strings.TrimSpace(getenv("HUGO_DATA_DIR")); dataDir != "" {
		return filepath.Join(dataDir, "box-identity.pem")
	}
	if home := strings.TrimSpace(getenv("HOME")); home != "" {
		return filepath.Join(home, ".hugo", "box-identity.pem")
	}
	return ""
}

func resolveProbeURL(listenAddr string) string {
	host, port, err := net.SplitHostPort(listenAddr)
	if err != nil {
		return "http://127.0.0.1:7718/healthz"
	}
	switch host {
	case "", "0.0.0.0":
		host = "127.0.0.1"
	case "::":
		host = "::1"
	}
	return "http://" + net.JoinHostPort(host, port) + "/healthz"
}

func runHealthcheck(ctx context.Context, listenAddr, expectedVersion string, stderr io.Writer) int {
	probeCtx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()

	req, err := http.NewRequestWithContext(probeCtx, http.MethodGet, resolveProbeURL(listenAddr), nil)
	if err != nil {
		_, _ = fmt.Fprintf(stderr, "%s: healthcheck request error\n", serviceName)
		return 1
	}
	resp, err := (&http.Client{Timeout: 3 * time.Second}).Do(req)
	if err != nil {
		_, _ = fmt.Fprintf(stderr, "%s: healthcheck failed\n", serviceName)
		return 1
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		_, _ = fmt.Fprintf(stderr, "%s: healthcheck HTTP %d\n", serviceName, resp.StatusCode)
		return 1
	}
	var payload struct {
		Status  string `json:"status"`
		Version string `json:"version"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(&payload); err != nil {
		_, _ = fmt.Fprintf(stderr, "%s: healthcheck invalid JSON\n", serviceName)
		return 1
	}
	gotVersion := strings.TrimSpace(resp.Header.Get(buildinfo.HeaderVersion))
	if gotVersion == "" {
		_, _ = fmt.Fprintf(stderr, "%s: healthcheck missing %s header\n", serviceName, buildinfo.HeaderVersion)
		return 1
	}
	if expectedVersion != "" && gotVersion != expectedVersion {
		_, _ = fmt.Fprintf(stderr, "%s: healthcheck version drift (got %s, want %s)\n", serviceName, gotVersion, expectedVersion)
		return 1
	}
	return 0
}

func serveBoxd(ctx context.Context, addr, token, keyFile, homeDir string, cfg runConfig) int {
	logger := telemetry.NewLogger(
		serviceName,
		telemetry.WithLogOutput(cfg.stderr),
		telemetry.WithDisableOTelLogBridge(),
	)

	var telShutdown func(context.Context) error
	if ep := strings.TrimSpace(cfg.getenv("OTEL_EXPORTER_OTLP_ENDPOINT")); ep != "" {
		tel, err := telemetry.Setup(
			ctx,
			serviceName,
			telemetry.WithEndpoint(ep),
			telemetry.WithEnvironment(cfg.getenv("HUGO_ENV")),
			telemetry.WithLogWriter(cfg.stderr),
		)
		if err != nil {
			logger.Warn("telemetry setup degraded; continuing without OTLP export",
				slog.String("error", telemetry.ScrubString(err.Error(), false)),
			)
		} else {
			logger = tel.Logger
			telShutdown = tel.Shutdown
		}
	}
	defer func() {
		if telShutdown != nil {
			sdCtx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
			defer cancel()
			_ = telShutdown(sdCtx)
		}
	}()

	boxSrv, err := boxproto.NewServer(boxproto.ServerConfig{
		Token:   token,
		KeyFile: keyFile,
		HomeDir: homeDir,
		Logger:  logger,
	})
	if err != nil {
		_, _ = fmt.Fprintf(cfg.stderr, "%s\n", telemetry.ScrubString(err.Error(), false))
		return 1
	}
	defer func() { _ = boxSrv.Close() }()

	if err := applyServerRegistrars(boxSrv); err != nil {
		_, _ = fmt.Fprintf(cfg.stderr, "%s: wire error: %s\n", serviceName, telemetry.ScrubString(err.Error(), false))
		return 1
	}

	ln, err := net.Listen("tcp", addr)
	if err != nil {
		_, _ = fmt.Fprintf(cfg.stderr, "%s: listen %s: %v\n", serviceName, addr, err)
		return 1
	}
	defer ln.Close()

	httpSrv := &http.Server{
		Handler:           boxSrv.Handler(),
		ReadHeaderTimeout: 10 * time.Second,
	}

	logger.Info("hugo-boxd listening",
		slog.String("addr", ln.Addr().String()),
		slog.String("version", buildinfo.FullVersion()),
		slog.String("key_fp", boxproto.KeyFingerprint(boxSrv.PublicKey())),
	)

	errCh := make(chan error, 1)
	go func() {
		if serveErr := httpSrv.Serve(ln); serveErr != nil && !errors.Is(serveErr, http.ErrServerClosed) {
			errCh <- serveErr
		}
		close(errCh)
	}()

	select {
	case serveErr := <-errCh:
		if serveErr != nil {
			logger.Error("hugo-boxd serve failed", slog.String("error", telemetry.ScrubString(serveErr.Error(), false)))
			return 1
		}
		return 0
	case <-ctx.Done():
		shutdownCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_ = boxSrv.Close()
		if err := httpSrv.Shutdown(shutdownCtx); err != nil {
			logger.Error("hugo-boxd shutdown failed", slog.String("error", telemetry.ScrubString(err.Error(), false)))
			return 1
		}
		return 0
	}
}
