// Command hugod is the HUGO local bot daemon.
//
// It binds loopback TCP (127.0.0.1:7717 by default) and a local Unix socket
// (or named pipe on Windows), manages its per-install keychain token and SQLite
// bot store under ~/.hugo/, and serves the shared OpenAPI contract alongside
// unauthenticated /healthz, /readyz, and /version endpoints.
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
	"runtime"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/hugo-ai/hugo/api/gen"
	"github.com/hugo-ai/hugo/internal/bot/app"
	"github.com/hugo-ai/hugo/internal/buildinfo"
	"github.com/hugo-ai/hugo/internal/httpx"
)

const (
	serviceName     = app.ServiceName
	probeTimeout    = 3 * time.Second
	shutdownTimeout = 5 * time.Second
)

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	os.Exit(run(ctx, os.Args[1:], os.Stdout, os.Stderr))
}

func run(ctx context.Context, args []string, stdout, stderr io.Writer) int {
	if len(args) > 0 {
		switch args[0] {
		case "version":
			if len(args) > 1 {
				fmt.Fprintf(stderr, "%s version: unexpected positional arguments\n", serviceName)
				return 2
			}
			fmt.Fprintln(stdout, buildinfo.FullVersion())
			return 0
		case "serve":
			return runServe(ctx, args[1:], stderr)
		case "probe":
			return runProbe(ctx, args[1:], stdout, stderr)
		case "native-host":
			return runNativeHost(ctx, args[1:], os.Stdin, stdout, stderr)
		case "-h", "--help", "help":
			printUsage(stdout)
			return 0
		}
		if strings.HasPrefix(args[0], "chrome-extension://") {
			return runNativeHost(ctx, args, os.Stdin, stdout, stderr)
		}
	}

	fs := flag.NewFlagSet(serviceName, flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	showVersion := fs.Bool("version", false, "print build version and exit")
	healthcheck := fs.Bool("healthcheck", false, "probe running hugod /healthz over socket and loopback")
	listenAddr := fs.String("listen", "", "HTTP listen address to serve /healthz (bootstrap mode) or probe for --healthcheck")
	socketPath := fs.String("socket", "", "Unix socket or named pipe path for --healthcheck")
	dataDir := fs.String("data-dir", "", "data directory for --healthcheck default socket resolution")

	if err := fs.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			printUsage(stdout)
			return 0
		}
		fmt.Fprintf(stderr, "%s: invalid flags\n", serviceName)
		printUsage(stderr)
		return 2
	}
	if fs.NArg() > 0 {
		fmt.Fprintf(stderr, "%s: unexpected positional arguments\n", serviceName)
		printUsage(stderr)
		return 2
	}
	if *showVersion {
		fmt.Fprintln(stdout, buildinfo.FullVersion())
		return 0
	}
	if *healthcheck {
		return runHealthcheck(ctx, *listenAddr, *socketPath, *dataDir, stderr)
	}
	if strings.TrimSpace(*listenAddr) != "" {
		return serveHealthzOnly(ctx, strings.TrimSpace(*listenAddr), stderr)
	}

	printUsage(stderr)
	return 0
}

func printUsage(w io.Writer) {
	fmt.Fprintf(w, "Usage: %s <serve|probe|native-host|version> [flags]\n", serviceName)
	fmt.Fprintf(w, "       %s [--version | --healthcheck | --listen <addr>]\n", serviceName)
}

func runServe(ctx context.Context, args []string, stderr io.Writer) int {
	fs := flag.NewFlagSet("hugod serve", flag.ContinueOnError)
	fs.SetOutput(io.Discard)

	listenFlag := fs.String("listen", envOrDefault("HUGOD_LISTEN_ADDR", app.DefaultListenAddr), "loopback TCP listen address (default 127.0.0.1:7717)")
	socketFlag := fs.String("socket", os.Getenv("HUGOD_SOCKET"), "Unix socket (or Windows named pipe) path; 'none' disables IPC socket")
	dataDirFlag := fs.String("data-dir", os.Getenv("HUGO_DATA_DIR"), "data directory (default ~/.hugo)")
	dbFlag := fs.String("db", os.Getenv("HUGOD_SQLITE_DSN"), "SQLite DSN or file path (default <data-dir>/hugod.db)")
	envFlag := fs.String("env", envOrDefault("HUGO_ENV", "local"), "deployment environment name")
	otlpFlag := fs.String("otlp-endpoint", os.Getenv("OTEL_EXPORTER_OTLP_ENDPOINT"), "OTLP gRPC collector endpoint")

	if err := fs.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			printUsage(stderr)
			return 0
		}
		fmt.Fprintf(stderr, "%s serve: invalid flags\n", serviceName)
		return 2
	}
	if fs.NArg() > 0 {
		fmt.Fprintf(stderr, "%s serve: unexpected positional arguments\n", serviceName)
		return 2
	}

	listenAddr := strings.TrimSpace(*listenFlag)
	if err := app.ValidateLoopbackAddr(listenAddr); err != nil {
		fmt.Fprintf(stderr, "%s serve: %v\n", serviceName, err)
		return 2
	}

	dataDir := strings.TrimSpace(*dataDirFlag)
	if dataDir == "" {
		resolved, err := app.DefaultDataDir()
		if err != nil {
			fmt.Fprintf(stderr, "%s serve: %v\n", serviceName, err)
			return 1
		}
		dataDir = resolved
	}

	socketPath := strings.TrimSpace(*socketFlag)
	if socketPath == "" {
		socketPath = app.DefaultSocketPath(dataDir)
	}
	disableSocket := strings.EqualFold(socketPath, "none")

	cfg := app.Config{
		DataDir:      dataDir,
		SQLiteDSN:    strings.TrimSpace(*dbFlag),
		ListenAddr:   listenAddr,
		SocketPath:   socketPath,
		Env:          strings.TrimSpace(*envFlag),
		OTLPEndpoint: strings.TrimSpace(*otlpFlag),
		Registrars:   wireRegistrars(),
	}

	application, err := app.New(ctx, cfg)
	if err != nil {
		fmt.Fprintf(stderr, "%s serve: %v\n", serviceName, err)
		return 1
	}
	defer func() {
		shutCtx, cancel := context.WithTimeout(context.Background(), shutdownTimeout)
		defer cancel()
		_ = application.Close(shutCtx)
	}()

	tcpLn, err := net.Listen("tcp", listenAddr)
	if err != nil {
		fmt.Fprintf(stderr, "%s serve: listen %s: %v\n", serviceName, listenAddr, err)
		return 1
	}
	defer func() { _ = tcpLn.Close() }()

	var (
		ipcLn      net.Listener
		ipcCleanup func()
	)
	if !disableSocket {
		ipcLn, ipcCleanup, err = app.ListenIPC(socketPath)
		if err != nil {
			fmt.Fprintf(stderr, "%s serve: %v\n", serviceName, err)
			return 1
		}
		defer ipcCleanup()
	}

	tcpServer := &http.Server{
		Handler:           application.Router(),
		ReadHeaderTimeout: 10 * time.Second,
		ConnContext: func(base context.Context, _ net.Conn) context.Context {
			return app.WithTransport(base, app.TransportLoopback)
		},
	}

	var ipcServer *http.Server
	if ipcLn != nil {
		ipcServer = &http.Server{
			Handler:           application.Router(),
			ReadHeaderTimeout: 10 * time.Second,
			ConnContext: func(base context.Context, _ net.Conn) context.Context {
				return app.WithTransport(base, app.TransportSocket)
			},
		}
	}

	fmt.Fprintf(stderr, "%s: listening on http://%s\n", serviceName, tcpLn.Addr().String())
	if ipcLn != nil {
		scheme := "unix://"
		if runtime.GOOS == "windows" {
			scheme = "pipe://"
		}
		fmt.Fprintf(stderr, "%s: listening on %s%s\n", serviceName, scheme, ipcLn.Addr().String())
	}

	application.Logger.InfoContext(
		ctx,
		"inf.inf_hugod_skeleton",
		slog.String("account_id", ""),
		slog.String("bot_id", ""),
		slog.String("run_id", ""),
		slog.String("outcome", "serving"),
		slog.String("listen_addr", tcpLn.Addr().String()),
		slog.String("socket_path", socketLabel(ipcLn)),
	)

	errCh := make(chan error, 2)
	var wg sync.WaitGroup

	wg.Add(1)
	go func() {
		defer wg.Done()
		if serveErr := tcpServer.Serve(tcpLn); serveErr != nil && !errors.Is(serveErr, http.ErrServerClosed) {
			errCh <- fmt.Errorf("loopback server: %w", serveErr)
		}
	}()

	if ipcServer != nil && ipcLn != nil {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if serveErr := ipcServer.Serve(ipcLn); serveErr != nil && !errors.Is(serveErr, http.ErrServerClosed) {
				errCh <- fmt.Errorf("socket server: %w", serveErr)
			}
		}()
	}

	exitCode := 0
	select {
	case serveErr := <-errCh:
		fmt.Fprintf(stderr, "%s serve: %v\n", serviceName, serveErr)
		exitCode = 1
	case <-ctx.Done():
	}

	shutCtx, cancel := context.WithTimeout(context.Background(), shutdownTimeout)
	defer cancel()

	if err := tcpServer.Shutdown(shutCtx); err != nil {
		fmt.Fprintf(stderr, "%s serve: shutdown loopback: %v\n", serviceName, err)
		exitCode = 1
	}
	if ipcServer != nil {
		if err := ipcServer.Shutdown(shutCtx); err != nil {
			fmt.Fprintf(stderr, "%s serve: shutdown socket: %v\n", serviceName, err)
			exitCode = 1
		}
	}
	wg.Wait()
	return exitCode
}

// serveHealthzOnly preserves the lightweight `hugod --listen <addr>` bootstrap
// mode exercised by INF-MAKE-BUILD (`tests/infra/build_test.sh`).
func serveHealthzOnly(ctx context.Context, addr string, stderr io.Writer) int {
	ln, err := net.Listen("tcp", addr)
	if err != nil {
		fmt.Fprintf(stderr, "%s: listen %s: %v\n", serviceName, addr, err)
		return 1
	}
	defer func() { _ = ln.Close() }()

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
		shutCtx, cancel := context.WithTimeout(context.Background(), shutdownTimeout)
		defer cancel()
		if err := srv.Shutdown(shutCtx); err != nil {
			fmt.Fprintf(stderr, "%s: shutdown: %v\n", serviceName, err)
			return 1
		}
		return 0
	}
}

func runHealthcheck(ctx context.Context, listenFlag, socketFlag, dataDirFlag string, stderr io.Writer) int {
	listenAddr := strings.TrimSpace(listenFlag)
	if listenAddr == "" {
		listenAddr = envOrDefault("HUGOD_LISTEN_ADDR", app.DefaultListenAddr)
	}
	socketPath := resolveProbeSocket(socketFlag, dataDirFlag)
	expectedVersion := buildinfo.FullVersion()

	tcpClient := &http.Client{Timeout: probeTimeout}
	if err := checkHealthz(ctx, tcpClient, "http://"+listenAddr+"/healthz", expectedVersion); err != nil {
		fmt.Fprintf(stderr, "%s healthcheck (loopback %s): %v\n", serviceName, listenAddr, err)
		return 1
	}

	if socketPath != "" && !strings.EqualFold(socketPath, "none") {
		sockClient := newIPCClient(socketPath, probeTimeout)
		if err := checkHealthz(ctx, sockClient, "http://hugod/healthz", expectedVersion); err != nil {
			fmt.Fprintf(stderr, "%s healthcheck (socket %s): %v\n", serviceName, socketPath, err)
			return 1
		}
	}
	return 0
}

// runProbe verifies hugod's full local readiness contract over both socket and
// loopback: /healthz version headers, /readyz schema, 401 invalid_credentials
// without/wrong token, 200 on local /api/v1/bots with the keychain install token,
// and 501 not_implemented on a still-planned route.
// Secret token material is never written to stdout or stderr.
func runProbe(ctx context.Context, args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("hugod probe", flag.ContinueOnError)
	fs.SetOutput(io.Discard)

	listenFlag := fs.String("listen", envOrDefault("HUGOD_LISTEN_ADDR", app.DefaultListenAddr), "loopback TCP address to probe")
	socketFlag := fs.String("socket", os.Getenv("HUGOD_SOCKET"), "Unix socket or named pipe path to probe")
	dataDirFlag := fs.String("data-dir", os.Getenv("HUGO_DATA_DIR"), "data directory containing keychain install token")
	expectedVerFlag := fs.String("expected-version", buildinfo.FullVersion(), "expected 5-part X-Hugo-Version")

	if err := fs.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			printUsage(stdout)
			return 0
		}
		fmt.Fprintf(stderr, "%s probe: invalid flags\n", serviceName)
		return 2
	}
	if fs.NArg() > 0 {
		fmt.Fprintf(stderr, "%s probe: unexpected positional arguments\n", serviceName)
		return 2
	}

	listenAddr := strings.TrimSpace(*listenFlag)
	dataDir := resolveProbeDataDir(*dataDirFlag)
	socketPath := resolveProbeSocket(*socketFlag, dataDir)
	expectedVersion := strings.TrimSpace(*expectedVerFlag)

	tcpClient := &http.Client{Timeout: probeTimeout}
	sockClient := newIPCClient(socketPath, probeTimeout)

	if err := checkHealthz(ctx, sockClient, "http://hugod/healthz", expectedVersion); err != nil {
		fmt.Fprintf(stderr, "probe socket /healthz failed: %v\n", err)
		return 1
	}
	if err := checkHealthz(ctx, tcpClient, "http://"+listenAddr+"/healthz", expectedVersion); err != nil {
		fmt.Fprintf(stderr, "probe loopback /healthz failed: %v\n", err)
		return 1
	}
	if err := checkReadyz(ctx, sockClient, "http://hugod/readyz"); err != nil {
		fmt.Fprintf(stderr, "probe socket /readyz failed: %v\n", err)
		return 1
	}

	noTokLoopback, err := checkUnauthorized(ctx, tcpClient, "http://"+listenAddr+"/api/v1/bots", "")
	if err != nil {
		fmt.Fprintf(stderr, "probe loopback no-token /api/v1/bots failed: %v\n", err)
		return 1
	}
	wrongTokLoopback, err := checkUnauthorized(ctx, tcpClient, "http://"+listenAddr+"/api/v1/bots", "hugo_invalid_probe_token")
	if err != nil {
		fmt.Fprintf(stderr, "probe loopback wrong-token /api/v1/bots failed: %v\n", err)
		return 1
	}
	if noTokLoopback.Code != wrongTokLoopback.Code || noTokLoopback.Detail != wrongTokLoopback.Detail || noTokLoopback.Title != wrongTokLoopback.Title {
		fmt.Fprintf(stderr, "probe loopback 401 bodies differed between missing and wrong token\n")
		return 1
	}
	if _, err := checkUnauthorized(ctx, sockClient, "http://hugod/api/v1/bots", ""); err != nil {
		fmt.Fprintf(stderr, "probe socket no-token /api/v1/bots failed: %v\n", err)
		return 1
	}

	secrets := app.NewKeychainStore(dataDir)
	token, err := secrets.Get(ctx, app.InstallTokenSecretRef)
	if err != nil {
		fmt.Fprintf(stderr, "probe load install token from keychain failed: %v\n", err)
		return 1
	}

	if err := checkBotsOK(ctx, sockClient, "http://hugod/api/v1/bots", token, expectedVersion); err != nil {
		fmt.Fprintf(stderr, "probe socket authorized /api/v1/bots failed: %v\n", err)
		return 1
	}
	if err := checkBotsOK(ctx, tcpClient, "http://"+listenAddr+"/api/v1/bots", token, expectedVersion); err != nil {
		fmt.Fprintf(stderr, "probe loopback authorized /api/v1/bots failed: %v\n", err)
		return 1
	}
	if err := checkPlanned(ctx, sockClient, "http://hugod/api/v1/platform/otel/status", token); err != nil {
		fmt.Fprintf(stderr, "probe socket authorized planned /api/v1/platform/otel/status failed: %v\n", err)
		return 1
	}

	summary := map[string]any{
		"ok":       true,
		"service":  serviceName,
		"version":  expectedVersion,
		"socket":   socketPath,
		"loopback": listenAddr,
	}
	_ = json.NewEncoder(stdout).Encode(summary)
	return 0
}

func checkHealthz(ctx context.Context, client *http.Client, url, expectedVersion string) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return err
	}
	resp, err := client.Do(req)
	if err != nil {
		return err
	}
	defer func() { _ = resp.Body.Close() }()

	body, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if err != nil {
		return err
	}
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("status=%d want 200", resp.StatusCode)
	}
	if got := resp.Header.Get(buildinfo.HeaderVersion); expectedVersion != "" && got != expectedVersion {
		return fmt.Errorf("%s=%q want %q", buildinfo.HeaderVersion, got, expectedVersion)
	}
	if strings.TrimSpace(resp.Header.Get(buildinfo.HeaderCommit)) == "" {
		return fmt.Errorf("missing %s header", buildinfo.HeaderCommit)
	}
	if !strings.Contains(strings.ToLower(resp.Header.Get("Cache-Control")), "no-store") {
		return fmt.Errorf("Cache-Control=%q want no-store", resp.Header.Get("Cache-Control"))
	}

	var payload struct {
		Status  string `json:"status"`
		Service string `json:"service"`
		Version string `json:"version"`
	}
	if err := json.Unmarshal(body, &payload); err != nil {
		return fmt.Errorf("invalid JSON: %w", err)
	}
	if payload.Status != "ok" || payload.Service != serviceName {
		return fmt.Errorf("unexpected health payload status=%q service=%q", payload.Status, payload.Service)
	}
	if expectedVersion != "" && payload.Version != expectedVersion {
		return fmt.Errorf("body version=%q want %q", payload.Version, expectedVersion)
	}
	return nil
}

func checkReadyz(ctx context.Context, client *http.Client, url string) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return err
	}
	resp, err := client.Do(req)
	if err != nil {
		return err
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("status=%d want 200", resp.StatusCode)
	}
	var payload struct {
		Status        string `json:"status"`
		SchemaVersion int64  `json:"schemaVersion"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(&payload); err != nil {
		return fmt.Errorf("invalid JSON: %w", err)
	}
	if payload.Status != "ok" || payload.SchemaVersion < 1 {
		return fmt.Errorf("unexpected readyz status=%q schemaVersion=%d", payload.Status, payload.SchemaVersion)
	}
	return nil
}

func checkUnauthorized(ctx context.Context, client *http.Client, url, bearer string) (httpx.Problem, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return httpx.Problem{}, err
	}
	if bearer != "" {
		req.Header.Set("Authorization", "Bearer "+bearer)
	}
	resp, err := client.Do(req)
	if err != nil {
		return httpx.Problem{}, err
	}
	defer func() { _ = resp.Body.Close() }()

	if resp.StatusCode != http.StatusUnauthorized {
		return httpx.Problem{}, fmt.Errorf("status=%d want 401", resp.StatusCode)
	}
	if !strings.HasPrefix(resp.Header.Get("Content-Type"), httpx.ContentTypeProblemJSON) {
		return httpx.Problem{}, fmt.Errorf("Content-Type=%q want %s", resp.Header.Get("Content-Type"), httpx.ContentTypeProblemJSON)
	}
	var prob httpx.Problem
	if err := json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(&prob); err != nil {
		return httpx.Problem{}, fmt.Errorf("decode problem: %w", err)
	}
	if prob.Code != httpx.CodeInvalidCredentials {
		return httpx.Problem{}, fmt.Errorf("problem.code=%q want %q", prob.Code, httpx.CodeInvalidCredentials)
	}
	return prob, nil
}

func checkBotsOK(ctx context.Context, client *http.Client, url, bearer, expectedVersion string) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", "Bearer "+bearer)
	resp, err := client.Do(req)
	if err != nil {
		return err
	}
	defer func() { _ = resp.Body.Close() }()

	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("status=%d want 200", resp.StatusCode)
	}
	if got := resp.Header.Get(buildinfo.HeaderVersion); expectedVersion != "" && got != expectedVersion {
		return fmt.Errorf("%s=%q want %q", buildinfo.HeaderVersion, got, expectedVersion)
	}
	if strings.TrimSpace(resp.Header.Get(buildinfo.HeaderCommit)) == "" {
		return fmt.Errorf("missing %s header", buildinfo.HeaderCommit)
	}
	if !strings.HasPrefix(resp.Header.Get("Content-Type"), "application/json") {
		return fmt.Errorf("Content-Type=%q want application/json", resp.Header.Get("Content-Type"))
	}
	var payload struct {
		Items []json.RawMessage `json:"items"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(&payload); err != nil {
		return fmt.Errorf("decode bots response: %w", err)
	}
	if payload.Items == nil {
		return errors.New("bots response missing items array")
	}
	return nil
}

func checkPlanned(ctx context.Context, client *http.Client, url, bearer string) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", "Bearer "+bearer)
	resp, err := client.Do(req)
	if err != nil {
		return err
	}
	defer func() { _ = resp.Body.Close() }()

	if resp.StatusCode != http.StatusNotImplemented {
		return fmt.Errorf("status=%d want 501", resp.StatusCode)
	}
	if strings.TrimSpace(resp.Header.Get(buildinfo.HeaderVersion)) == "" {
		return fmt.Errorf("missing %s header", buildinfo.HeaderVersion)
	}
	if strings.TrimSpace(resp.Header.Get(buildinfo.HeaderCommit)) == "" {
		return fmt.Errorf("missing %s header", buildinfo.HeaderCommit)
	}
	// If the operation is marked x-status: planned it returns RFC 9457 problem+json;
	// cloud-only operations implemented in hugo-cloud return bare 501 from gen.Unimplemented on hugod.
	if ct := resp.Header.Get("Content-Type"); strings.HasPrefix(ct, gen.ProblemContentType) {
		var prob struct {
			Code   string `json:"code"`
			Ticket string `json:"x-ticket"`
		}
		if err := json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(&prob); err != nil {
			return fmt.Errorf("decode planned problem: %w", err)
		}
		if prob.Code != gen.CodeNotImplemented {
			return fmt.Errorf("problem.code=%q want %q", prob.Code, gen.CodeNotImplemented)
		}
		if prob.Ticket == "" {
			return errors.New("planned problem missing x-ticket")
		}
	}
	return nil
}

func newIPCClient(socketPath string, timeout time.Duration) *http.Client {
	return &http.Client{
		Timeout: timeout,
		Transport: &http.Transport{
			DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
				return app.DialIPC(ctx, socketPath)
			},
		},
	}
}

func resolveProbeDataDir(flagVal string) string {
	if v := strings.TrimSpace(flagVal); v != "" {
		return v
	}
	if dir, err := app.DefaultDataDir(); err == nil {
		return dir
	}
	return ""
}

func resolveProbeSocket(flagVal, dataDir string) string {
	if v := strings.TrimSpace(flagVal); v != "" {
		return v
	}
	if v := strings.TrimSpace(os.Getenv("HUGOD_SOCKET")); v != "" {
		return v
	}
	if d := resolveProbeDataDir(dataDir); d != "" {
		return app.DefaultSocketPath(d)
	}
	return ""
}

func socketLabel(ln net.Listener) string {
	if ln == nil {
		return "disabled"
	}
	return ln.Addr().String()
}

func envOrDefault(key, fallback string) string {
	if v := strings.TrimSpace(os.Getenv(key)); v != "" {
		return v
	}
	return fallback
}
