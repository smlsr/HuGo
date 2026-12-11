package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/http/httputil"
	"net/url"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"

	"github.com/hugo-ai/hugo/internal/buildinfo"
)

const (
	defaultListenAddr      = ":8080"
	defaultServiceName     = "hugo-healthshim"
	defaultProbeTimeout    = 2 * time.Second
	maxProbeBodyDrain      = 64 * 1024
	contentTypeJSON        = "application/json"
	contentTypeProblemJSON = "application/problem+json"
	cacheControlNoStore    = "no-store"
	allowGetHead           = "GET, HEAD"
	codeMethodNotAllowed   = "METHOD_NOT_ALLOWED"
	codeUpstreamError      = "UPSTREAM_UNAVAILABLE"
)

// Config holds runtime configuration for hugo-healthshim.
type Config struct {
	ListenAddr        string
	ServiceName       string
	UpstreamURL       string
	UpstreamHealthURL string
	ProbeTimeout      time.Duration
	ProbeClient       *http.Client
	ProxyTransport    http.RoundTripper
	Logger            *slog.Logger
}

func main() {
	os.Exit(run(os.Args[1:], os.Getenv, os.Stdout, os.Stderr))
}

func run(args []string, getenv func(string) string, stdout, stderr io.Writer) int {
	if len(args) > 0 {
		switch args[0] {
		case "--version", "-version", "version":
			_, _ = fmt.Fprintln(stdout, buildinfo.FullVersion())
			return 0
		case "--healthcheck", "-healthcheck", "healthcheck":
			return runHealthcheck(getenv, stderr)
		}
	}

	cfg, err := loadConfig(getenv, stderr)
	if err != nil {
		_, _ = fmt.Fprintf(stderr, "hugo-healthshim: %v\n", err)
		return 2
	}

	handler, err := NewHandler(cfg)
	if err != nil {
		_, _ = fmt.Fprintf(stderr, "hugo-healthshim: %v\n", err)
		return 2
	}

	srv := &http.Server{
		Addr:              cfg.ListenAddr,
		Handler:           handler,
		ReadHeaderTimeout: 10 * time.Second,
	}

	ln, err := net.Listen("tcp", cfg.ListenAddr)
	if err != nil {
		cfg.Logger.Error("listen failed", "addr", cfg.ListenAddr, "err", err.Error())
		return 1
	}

	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()

	serveErr := make(chan error, 1)
	go func() {
		cfg.Logger.Info("hugo-healthshim listening",
			"addr", ln.Addr().String(),
			"upstream_configured", cfg.UpstreamURL != "",
		)
		if err := srv.Serve(ln); err != nil && !errors.Is(err, http.ErrServerClosed) {
			serveErr <- err
		}
		close(serveErr)
	}()

	select {
	case err := <-serveErr:
		if err != nil {
			cfg.Logger.Error("server error", "err", err.Error())
			return 1
		}
		return 0
	case <-ctx.Done():
		cfg.Logger.Info("shutting down")
		shutdownCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		if err := srv.Shutdown(shutdownCtx); err != nil {
			cfg.Logger.Error("shutdown error", "err", err.Error())
			return 1
		}
		return 0
	}
}

func runHealthcheck(getenv func(string) string, stderr io.Writer) int {
	target := strings.TrimSpace(getenv("HEALTHCHECK_URL"))
	if target == "" {
		addr := resolveListenAddr(getenv)
		target = healthcheckURLFromListenAddr(addr)
	}

	client := &http.Client{
		Timeout: defaultProbeTimeout,
		CheckRedirect: func(*http.Request, []*http.Request) error {
			return http.ErrUseLastResponse
		},
	}
	resp, err := client.Get(target)
	if err != nil {
		_, _ = fmt.Fprintf(stderr, "healthcheck failed: %v\n", err)
		return 1
	}
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, maxProbeBodyDrain))
	_ = resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		_, _ = fmt.Fprintf(stderr, "healthcheck status: %d\n", resp.StatusCode)
		return 1
	}
	return 0
}

func resolveListenAddr(getenv func(string) string) string {
	if addr := strings.TrimSpace(getenv("LISTEN_ADDR")); addr != "" {
		return addr
	}
	if port := strings.TrimSpace(getenv("PORT")); port != "" {
		if strings.HasPrefix(port, ":") {
			return port
		}
		return ":" + port
	}
	return defaultListenAddr
}

func healthcheckURLFromListenAddr(addr string) string {
	host, port, err := net.SplitHostPort(addr)
	if err != nil {
		return "http://127.0.0.1:8080/healthz"
	}
	if host == "" || host == "0.0.0.0" || host == "::" {
		host = "127.0.0.1"
	}
	return "http://" + net.JoinHostPort(host, port) + "/healthz"
}

func newLogger(service string, w io.Writer) *slog.Logger {
	if w == nil {
		w = io.Discard
	}
	base := slog.New(slog.NewJSONHandler(w, &slog.HandlerOptions{
		Level: slog.LevelInfo,
	}))
	return base.With(
		"service", service,
		"version", buildinfo.FullVersion(),
		"commit", buildinfo.ShortHash(),
	)
}

func loadConfig(getenv func(string) string, stderr io.Writer) (Config, error) {
	service := strings.TrimSpace(getenv("SERVICE_NAME"))
	if service == "" {
		service = strings.TrimSpace(getenv("HUGO_SERVICE_NAME"))
	}
	if service == "" {
		service = defaultServiceName
	}

	upstreamURL := strings.TrimSpace(getenv("UPSTREAM_URL"))
	upstreamHealthURL := strings.TrimSpace(getenv("UPSTREAM_HEALTH_URL"))
	if upstreamHealthURL == "" && upstreamURL != "" {
		upstreamHealthURL = strings.TrimRight(upstreamURL, "/") + "/healthz"
	}
	if upstreamHealthURL == "" {
		return Config{}, errors.New("UPSTREAM_HEALTH_URL (or UPSTREAM_URL) is required")
	}

	probeTimeout := defaultProbeTimeout
	if raw := strings.TrimSpace(getenv("PROBE_TIMEOUT")); raw != "" {
		d, err := time.ParseDuration(raw)
		if err != nil || d <= 0 {
			return Config{}, fmt.Errorf("invalid PROBE_TIMEOUT %q", raw)
		}
		probeTimeout = d
	}

	return Config{
		ListenAddr:        resolveListenAddr(getenv),
		ServiceName:       service,
		UpstreamURL:       upstreamURL,
		UpstreamHealthURL: upstreamHealthURL,
		ProbeTimeout:      probeTimeout,
		Logger:            newLogger(service, stderr),
	}, nil
}

// NewHandler constructs the HTTP handler for hugo-healthshim.
// Exact path /healthz serves liveness backed by an upstream health probe with a 2 s default timeout.
// All other paths are reverse-proxied to UpstreamURL.
func NewHandler(cfg Config) (http.Handler, error) {
	if cfg.ServiceName == "" {
		cfg.ServiceName = defaultServiceName
	}
	if cfg.ProbeTimeout <= 0 {
		cfg.ProbeTimeout = defaultProbeTimeout
	}
	if cfg.Logger == nil {
		cfg.Logger = newLogger(cfg.ServiceName, io.Discard)
	}

	if cfg.UpstreamHealthURL != "" {
		u, err := parseHTTPURL(cfg.UpstreamHealthURL)
		if err != nil {
			return nil, fmt.Errorf("invalid UPSTREAM_HEALTH_URL: %w", err)
		}
		cfg.UpstreamHealthURL = u.String()
	}

	probeClient := cfg.ProbeClient
	if probeClient == nil {
		transport := http.DefaultTransport.(*http.Transport).Clone()
		probeClient = &http.Client{
			Timeout:   cfg.ProbeTimeout,
			Transport: transport,
			CheckRedirect: func(*http.Request, []*http.Request) error {
				return http.ErrUseLastResponse
			},
		}
	}

	var proxy http.Handler
	if cfg.UpstreamURL != "" {
		target, err := parseHTTPURL(cfg.UpstreamURL)
		if err != nil {
			return nil, fmt.Errorf("invalid UPSTREAM_URL: %w", err)
		}
		rp := &httputil.ReverseProxy{
			FlushInterval: -1,
			Rewrite: func(pr *httputil.ProxyRequest) {
				pr.SetURL(target)
				pr.Out.Header["X-Forwarded-For"] = pr.In.Header["X-Forwarded-For"]
				pr.SetXForwarded()
			},
			ModifyResponse: func(resp *http.Response) error {
				resp.Header.Set(buildinfo.HeaderVersion, buildinfo.FullVersion())
				resp.Header.Set(buildinfo.HeaderCommit, buildinfo.ShortHash())
				return nil
			},
			ErrorHandler: func(w http.ResponseWriter, r *http.Request, err error) {
				cfg.Logger.Warn("upstream proxy error", "path", r.URL.Path, "err", err.Error())
				buildinfo.WriteHealthHeader(w)
				writeProblem(w, http.StatusBadGateway, codeUpstreamError, "Bad Gateway", "upstream service unavailable")
			},
		}
		if cfg.ProxyTransport != nil {
			rp.Transport = cfg.ProxyTransport
		}
		proxy = rp
	} else {
		proxy = http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			buildinfo.WriteHealthHeader(w)
			writeProblem(w, http.StatusBadGateway, codeUpstreamError, "Bad Gateway", "upstream URL is not configured")
		})
	}

	s := &shim{
		service:           cfg.ServiceName,
		upstreamHealthURL: cfg.UpstreamHealthURL,
		probeTimeout:      cfg.ProbeTimeout,
		probeClient:       probeClient,
		proxy:             proxy,
	}

	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/healthz" {
			s.serveHealthz(w, r)
			return
		}
		s.proxy.ServeHTTP(w, r)
	}), nil
}

func parseHTTPURL(raw string) (*url.URL, error) {
	u, err := url.Parse(raw)
	if err != nil {
		return nil, err
	}
	if (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		return nil, fmt.Errorf("must be an absolute http or https URL: %q", raw)
	}
	return u, nil
}

type shim struct {
	service           string
	upstreamHealthURL string
	probeTimeout      time.Duration
	probeClient       *http.Client
	proxy             http.Handler
}

func (s *shim) serveHealthz(w http.ResponseWriter, r *http.Request) {
	buildinfo.WriteHealthHeader(w)
	h := w.Header()
	h.Set("Cache-Control", cacheControlNoStore)

	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		h.Set("Allow", allowGetHead)
		writeProblem(w, http.StatusMethodNotAllowed, codeMethodNotAllowed, "Method Not Allowed", "only GET and HEAD are allowed")
		return
	}

	up := s.probeUpstream(r.Context())
	payload := buildinfo.HealthMap(s.service)
	statusCode := http.StatusOK
	if !up {
		payload["status"] = "down"
		statusCode = http.StatusServiceUnavailable
	}

	if r.Method == http.MethodHead {
		h.Set("Content-Type", contentTypeJSON)
		w.WriteHeader(statusCode)
		return
	}

	body, err := json.Marshal(payload)
	if err != nil {
		writeProblem(w, http.StatusInternalServerError, "INTERNAL", "Internal Server Error", "failed to encode health response")
		return
	}
	h.Set("Content-Type", contentTypeJSON)
	w.WriteHeader(statusCode)
	_, _ = w.Write(append(body, '\n'))
}

func (s *shim) probeUpstream(parent context.Context) bool {
	if s.upstreamHealthURL == "" {
		return false
	}
	ctx, cancel := context.WithTimeout(parent, s.probeTimeout)
	defer cancel()

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, s.upstreamHealthURL, nil)
	if err != nil {
		return false
	}
	resp, err := s.probeClient.Do(req)
	if err != nil {
		return false
	}
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, maxProbeBodyDrain))
	_ = resp.Body.Close()

	return resp.StatusCode >= 200 && resp.StatusCode < 300
}

func writeProblem(w http.ResponseWriter, status int, code, title, detail string) {
	payload := map[string]any{
		"type":   "about:blank",
		"title":  title,
		"status": status,
		"code":   code,
		"detail": detail,
	}
	body, err := json.Marshal(payload)
	if err != nil {
		http.Error(w, title, status)
		return
	}
	w.Header().Set("Content-Type", contentTypeProblemJSON)
	w.WriteHeader(status)
	_, _ = w.Write(append(body, '\n'))
}
