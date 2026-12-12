// Package core implements the core hugo CLI commands (version, login, link,
// logout, bots, chat, runs) on top of the generated OpenAPI and AsyncAPI types.
package core

import (
	"context"
	"crypto/tls"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/spf13/cobra"

	"github.com/hugo-ai/hugo/api/gen"
	"github.com/hugo-ai/hugo/internal/bot/app/ipc"
	"github.com/hugo-ai/hugo/internal/buildinfo"
	"github.com/hugo-ai/hugo/internal/telemetry"
	"github.com/hugo-ai/hugo/pkg/ports"
)

const (
	defaultCloudURL      = "https://hugo.localtest.me"
	defaultHTTPTimeout   = 30 * time.Second
	defaultVersionTimout = 5 * time.Second
	maxResponseBodyBytes = 8 << 20

	// Secret references stored in ports.Secrets for CLI and local host auth.
	SessionTokenSecretRef     = "keychain:hugo/session_token"
	RefreshTokenSecretRef     = "keychain:hugo/refresh_token"
	DevicePrivateKeySecretRef = "keychain:hugod/device_private_key"
	DeviceCredentialSecretRef = "keychain:hugod/device_credential"
	InstallTokenSecretRef     = "keychain:hugod/install_token"

	revokedSentinel = "__HUGO_REVOKED__"
)

// UsageError signals a CLI flag or argument usage error (exit code 2).
// Its message must be static and must never echo raw user arguments (G-024).
type UsageError struct {
	Msg string
}

func (e *UsageError) Error() string { return e.Msg }

// ExitError signals a specific process exit status with an optional scrubbed
// message for stderr.
type ExitError struct {
	Code int
	Msg  string
}

func (e *ExitError) Error() string { return e.Msg }

// Options holds persistent root CLI flags shared across subcommands.
type Options struct {
	Socket   string
	Cloud    string
	JSON     bool
	Token    string
	DataDir  string
	Insecure bool
}

// TargetKind identifies whether the CLI talks to a local hugod socket or cloud.
type TargetKind int

const (
	TargetNone TargetKind = iota
	TargetSocket
	TargetCloud
)

// Target is the resolved destination for a CLI command.
type Target struct {
	Kind       TargetKind
	SocketPath string
	BaseURL    string
}

// Deps holds injectable dependencies for core CLI commands so tests can run
// hermetically with fake servers, clocks, secret stores, and browser openers.
type Deps struct {
	Stdout            io.Writer
	Stderr            io.Writer
	Env               map[string]string
	Options           *Options
	Secrets           ports.Secrets
	Clock             ports.Clock
	Logger            *slog.Logger
	BrowserOpener     func(ctx context.Context, rawURL string) error
	HTTPClientFactory func(target Target, stream bool) (*http.Client, error)
	IdempotencyKeyFn  func() string
	HostnameFn        func() string
}

// EnvGet looks up a key in Deps.Env (falling back to os.LookupEnv only when
// Deps.Env is nil).
func (d *Deps) EnvGet(key string) string {
	if d != nil && d.Env != nil {
		return strings.TrimSpace(d.Env[key])
	}
	v, _ := os.LookupEnv(key)
	return strings.TrimSpace(v)
}

func (d *Deps) out() io.Writer {
	if d != nil && d.Stdout != nil {
		return d.Stdout
	}
	return os.Stdout
}

func (d *Deps) errOut() io.Writer {
	if d != nil && d.Stderr != nil {
		return d.Stderr
	}
	return os.Stderr
}

func (d *Deps) opts() *Options {
	if d != nil && d.Options != nil {
		return d.Options
	}
	return &Options{}
}

func (d *Deps) clock() ports.Clock {
	if d != nil && d.Clock != nil {
		return d.Clock
	}
	return ports.RealClock{}
}

func (d *Deps) logger() *slog.Logger {
	if d != nil && d.Logger != nil {
		return d.Logger
	}
	return telemetry.NewLogger("hugo", telemetry.WithLogOutput(io.Discard), telemetry.WithDisableOTelLogBridge())
}

func (d *Deps) dataDir() string {
	if dir := strings.TrimSpace(d.opts().DataDir); dir != "" {
		return dir
	}
	if dir := d.EnvGet("HUGO_DATA_DIR"); dir != "" {
		return dir
	}
	home, err := os.UserHomeDir()
	if err != nil || strings.TrimSpace(home) == "" {
		return filepath.Join(os.TempDir(), ".hugo")
	}
	return filepath.Join(home, ".hugo")
}

func (d *Deps) secrets() ports.Secrets {
	if d != nil && d.Secrets != nil {
		return d.Secrets
	}
	return &localKeychainStore{dir: filepath.Join(d.dataDir(), "keychain")}
}

func (d *Deps) nextIdempotencyKey() gen.IdempotencyKey {
	if d != nil && d.IdempotencyKeyFn != nil {
		return d.IdempotencyKeyFn()
	}
	return uuid.NewString()
}

func (d *Deps) hostname() string {
	if d != nil && d.HostnameFn != nil {
		if h := strings.TrimSpace(d.HostnameFn()); h != "" {
			return h
		}
	}
	h, err := os.Hostname()
	if err != nil || strings.TrimSpace(h) == "" {
		return "hugo-cli"
	}
	return h
}

func (d *Deps) openBrowser(ctx context.Context, rawURL string) error {
	if d != nil && d.BrowserOpener != nil {
		return d.BrowserOpener(ctx, rawURL)
	}
	u, err := url.Parse(rawURL)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") {
		return errors.New("refusing to open non-http verification URL")
	}
	var cmd *exec.Cmd
	switch runtime.GOOS {
	case "darwin":
		cmd = exec.CommandContext(ctx, "open", rawURL)
	case "windows":
		cmd = exec.CommandContext(ctx, "rundll32", "url.dll,FileProtocolHandler", rawURL)
	default:
		cmd = exec.CommandContext(ctx, "xdg-open", rawURL)
	}
	return cmd.Start()
}

// EmitEvent records the ticket's structured run.run_cli log event via
// internal/telemetry without ever emitting tokens, secrets, or message content.
func (d *Deps) EmitEvent(ctx context.Context, accountID, botID, runID, outcome string) {
	d.logger().InfoContext(ctx, "run.run_cli",
		slog.String("account_id", accountID),
		slog.String("bot_id", botID),
		slog.String("run_id", runID),
		slog.String("outcome", outcome),
	)
}

// ResolveTarget determines whether to dial a local hugod socket or cloud URL.
// When requireTarget is false (used by `hugo version`), TargetNone is returned
// if no explicit or env target is configured.
func (d *Deps) ResolveTarget(requireTarget, preferCloud bool) (Target, error) {
	opts := d.opts()
	sock := strings.TrimSpace(opts.Socket)
	cloud := strings.TrimSpace(opts.Cloud)

	if sock != "" && cloud != "" {
		return Target{}, &UsageError{Msg: "cannot specify both --socket and --cloud"}
	}
	if sock != "" {
		return Target{Kind: TargetSocket, SocketPath: sock, BaseURL: "http://hugod"}, nil
	}
	if cloud != "" {
		clean, err := validateCloudURL(cloud)
		if err != nil {
			return Target{}, err
		}
		return Target{Kind: TargetCloud, BaseURL: clean}, nil
	}

	if !preferCloud {
		if envSock := d.EnvGet("HUGOD_SOCKET"); envSock != "" {
			return Target{Kind: TargetSocket, SocketPath: envSock, BaseURL: "http://hugod"}, nil
		}
	}
	if envCloud := d.EnvGet("HUGO_CLOUD_URL"); envCloud != "" {
		clean, err := validateCloudURL(envCloud)
		if err != nil {
			return Target{}, err
		}
		return Target{Kind: TargetCloud, BaseURL: clean}, nil
	}
	if preferCloud {
		if envSock := d.EnvGet("HUGOD_SOCKET"); envSock != "" && !requireTarget {
			return Target{Kind: TargetSocket, SocketPath: envSock, BaseURL: "http://hugod"}, nil
		}
	}

	if !requireTarget {
		return Target{Kind: TargetNone}, nil
	}

	if !preferCloud {
		defSock := ipc.DefaultSocketPath(d.dataDir())
		if runtime.GOOS != "windows" {
			if _, err := os.Stat(defSock); err == nil {
				return Target{Kind: TargetSocket, SocketPath: defSock, BaseURL: "http://hugod"}, nil
			}
		}
	}

	base := d.EnvGet("HUGO_BASE_URL")
	if base == "" {
		base = defaultCloudURL
	}
	clean, err := validateCloudURL(base)
	if err != nil {
		return Target{}, err
	}
	return Target{Kind: TargetCloud, BaseURL: clean}, nil
}

func validateCloudURL(raw string) (string, error) {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || strings.TrimSpace(u.Host) == "" {
		return "", &UsageError{Msg: "--cloud must be an http:// or https:// URL"}
	}
	if u.User != nil {
		return "", &UsageError{Msg: "--cloud URL must not contain embedded credentials"}
	}
	u.RawQuery = ""
	u.Fragment = ""
	return strings.TrimRight(u.String(), "/"), nil
}

// ResolveBearerToken selects the bearer token for target without logging it.
func (d *Deps) ResolveBearerToken(ctx context.Context, target Target) string {
	if tok := strings.TrimSpace(d.opts().Token); tok != "" {
		return tok
	}
	if tok := d.EnvGet("HUGO_TOKEN"); tok != "" {
		return tok
	}
	switch target.Kind {
	case TargetSocket:
		if tok, ok := d.getSecret(ctx, InstallTokenSecretRef); ok {
			return tok
		}
		if tok, ok := d.getSecret(ctx, SessionTokenSecretRef); ok {
			return tok
		}
	case TargetCloud:
		if tok, ok := d.getSecret(ctx, SessionTokenSecretRef); ok {
			return tok
		}
		if tok, ok := d.getSecret(ctx, DeviceCredentialSecretRef); ok {
			return tok
		}
	}
	return ""
}

func (d *Deps) getSecret(ctx context.Context, ref string) (string, bool) {
	v, err := d.secrets().Get(ctx, ref)
	if err != nil {
		return "", false
	}
	v = strings.TrimSpace(v)
	if v == "" || v == revokedSentinel {
		return "", false
	}
	return v, true
}

func (d *Deps) deleteSecret(ctx context.Context, ref string) error {
	type secretDeleter interface {
		Delete(ctx context.Context, ref string) error
	}
	st := d.secrets()
	if del, ok := st.(secretDeleter); ok {
		return del.Delete(ctx, ref)
	}
	// ports.Secrets has Get/Put only; write a non-empty tombstone treated as
	// absent by getSecret so in-memory fakes clear credentials cleanly.
	if err := st.Put(ctx, ref, revokedSentinel); err != nil {
		return err
	}
	return nil
}

// NewAPIClient builds a generated OpenAPI ClientWithResponses configured for
// target (Unix socket / named pipe or cloud HTTP/HTTPS) and bearer auth.
func (d *Deps) NewAPIClient(ctx context.Context, target Target, stream bool) (*gen.ClientWithResponses, *http.Client, error) {
	hc, err := d.buildHTTPClient(target, stream)
	if err != nil {
		return nil, nil, err
	}
	token := d.ResolveBearerToken(ctx, target)
	opts := []gen.ClientOption{
		gen.WithHTTPClient(hc),
		gen.WithRequestEditorFn(func(_ context.Context, req *http.Request) error {
			if token != "" && req.Header.Get("Authorization") == "" {
				req.Header.Set("Authorization", "Bearer "+token)
			}
			return nil
		}),
	}
	client, err := gen.NewClientWithResponses(target.BaseURL, opts...)
	if err != nil {
		return nil, nil, err
	}
	return client, hc, nil
}

func (d *Deps) buildHTTPClient(target Target, stream bool) (*http.Client, error) {
	if d != nil && d.HTTPClientFactory != nil {
		return d.HTTPClientFactory(target, stream)
	}
	timeout := defaultHTTPTimeout
	if stream {
		timeout = 0
	}
	switch target.Kind {
	case TargetSocket:
		sockPath := target.SocketPath
		return &http.Client{
			Timeout: timeout,
			Transport: &http.Transport{
				DialContext: func(dialCtx context.Context, _, _ string) (net.Conn, error) {
					return ipc.Dial(dialCtx, sockPath)
				},
			},
		}, nil
	case TargetCloud:
		u, err := url.Parse(target.BaseURL)
		if err != nil {
			return nil, &UsageError{Msg: "--cloud must be an http:// or https:// URL"}
		}
		isProd := isProdEnv(d.EnvGet("HUGO_ENV"))
		if d.opts().Insecure && isProd {
			return nil, &UsageError{Msg: "--insecure is disabled in production"}
		}
		host := strings.ToLower(u.Hostname())
		localHost := host == "localhost" || host == "127.0.0.1" || host == "::1" ||
			host == "localtest.me" || strings.HasSuffix(host, ".localtest.me")
		tlsCfg := &tls.Config{MinVersion: tls.VersionTLS12}
		if !isProd && (d.opts().Insecure || (localHost && u.Scheme == "https")) {
			tlsCfg.InsecureSkipVerify = true // #nosec G402 -- non-prod localtest.me/loopback self-signed TLS only
		}
		dialer := &net.Dialer{Timeout: 10 * time.Second}
		tr := &http.Transport{
			TLSClientConfig: tlsCfg,
			DialContext: func(dialCtx context.Context, network, addr string) (net.Conn, error) {
				h, p, splitErr := net.SplitHostPort(addr)
				if splitErr == nil {
					lh := strings.ToLower(h)
					if lh == "localtest.me" || strings.HasSuffix(lh, ".localtest.me") {
						return dialer.DialContext(dialCtx, network, net.JoinHostPort("127.0.0.1", p))
					}
				}
				return dialer.DialContext(dialCtx, network, addr)
			},
		}
		return &http.Client{Timeout: timeout, Transport: tr}, nil
	default:
		return nil, &UsageError{Msg: "no target configured (specify --socket or --cloud)"}
	}
}

func isProdEnv(v string) bool {
	s := strings.ToLower(strings.TrimSpace(v))
	return s == "prod" || s == "production"
}

// WriteJSON encodes v as compact JSON with HTML escaping disabled.
func WriteJSON(w io.Writer, v any) error {
	enc := json.NewEncoder(w)
	enc.SetEscapeHTML(false)
	return enc.Encode(v)
}

// FormatAPIError converts a non-2xx API response into a scrubbed error without
// ever leaking tokens, secrets, or auth-refusal email addresses.
func FormatAPIError(op string, status int, body []byte, prob *gen.Problem) error {
	redactEmails := status == http.StatusUnauthorized || status == http.StatusForbidden
	if prob == nil && len(body) > 0 {
		var parsed gen.Problem
		if err := json.Unmarshal(body, &parsed); err == nil && (parsed.Code != "" || parsed.Title != "") {
			prob = &parsed
		}
	}
	if prob != nil {
		code := strings.TrimSpace(prob.Code)
		if code == "" {
			code = strings.TrimSpace(prob.Title)
		}
		detail := ""
		if prob.Detail != nil {
			detail = telemetry.ScrubString(strings.TrimSpace(*prob.Detail), redactEmails)
		}
		if detail != "" {
			return fmt.Errorf("%s failed (HTTP %d %s): %s", op, status, code, detail)
		}
		return fmt.Errorf("%s failed (HTTP %d %s)", op, status, code)
	}
	return fmt.Errorf("%s failed (HTTP %d)", op, status)
}

// NewVersionCommand constructs `hugo version`, printing the CLI's 5-part
// version and, when connected to a local socket or cloud server, the server's
// fleet reference version with MATCH or DRIFT (exiting 0 on drift per AC-2).
func NewVersionCommand(deps *Deps) *cobra.Command {
	cmd := &cobra.Command{
		Use:                "version",
		Short:              "Print CLI version and optional server version parity",
		SilenceErrors:      true,
		SilenceUsage:       true,
		DisableSuggestions: true,
		Args: func(_ *cobra.Command, args []string) error {
			if len(args) > 0 {
				return &UsageError{Msg: "hugo version: unexpected argument"}
			}
			return nil
		},
		RunE: func(cmd *cobra.Command, _ []string) error {
			return runVersion(cmd.Context(), deps)
		},
	}
	cmd.SetFlagErrorFunc(func(_ *cobra.Command, _ error) error {
		return &UsageError{Msg: "hugo version: invalid flag"}
	})
	return cmd
}

func runVersion(ctx context.Context, deps *Deps) error {
	clientVer := buildinfo.FullVersion()
	clientShort := buildinfo.ShortHash()

	target, err := deps.ResolveTarget(false, false)
	if err != nil {
		return err
	}
	if target.Kind == TargetNone {
		deps.EmitEvent(ctx, "", "", "", "version_local")
		if deps.opts().JSON {
			return WriteJSON(deps.out(), map[string]any{
				"version":   clientVer,
				"shortHash": clientShort,
			})
		}
		_, err := fmt.Fprintln(deps.out(), clientVer)
		return err
	}

	tctx, cancel := context.WithTimeout(ctx, defaultVersionTimout)
	defer cancel()

	switch target.Kind {
	case TargetSocket:
		info, err := fetchSocketHealth(tctx, deps, target)
		if err != nil {
			deps.EmitEvent(ctx, "", "", "", "version_socket_error")
			return fmt.Errorf("hugo version: query %s: %w", target.SocketPath, err)
		}
		serverShort := derefString(info.ShortHash)
		parity := parityLabel(clientVer, clientShort, info.Version, serverShort, true)
		deps.EmitEvent(ctx, "", "", "", "version_"+strings.ToLower(parity))
		if deps.opts().JSON {
			return WriteJSON(deps.out(), map[string]any{
				"version":       clientVer,
				"shortHash":     clientShort,
				"service":       info.Service,
				"serverVersion": info.Version,
				"serverHash":    serverShort,
				"parity":        parity,
			})
		}
		_, err = fmt.Fprintf(deps.out(), "%s (server: %s, %s)\n", clientVer, info.Version, parity)
		return err

	case TargetCloud:
		report, err := fetchCloudFleetHealth(tctx, deps, target)
		if err != nil {
			deps.EmitEvent(ctx, "", "", "", "version_cloud_error")
			return fmt.Errorf("hugo version: query cloud: %w", err)
		}
		serverShort := derefString(report.ShortHash)
		fleetAligned := report.TotalServices == 0 || report.AllVersionMatch
		parity := parityLabel(clientVer, clientShort, report.Version, serverShort, fleetAligned)
		deps.EmitEvent(ctx, "", "", "", "version_"+strings.ToLower(parity))
		if deps.opts().JSON {
			return WriteJSON(deps.out(), map[string]any{
				"version":         clientVer,
				"shortHash":       clientShort,
				"service":         report.Service,
				"serverVersion":   report.Version,
				"serverHash":      serverShort,
				"parity":          parity,
				"allUp":           report.AllUp,
				"allVersionMatch": report.AllVersionMatch,
				"upServices":      report.UpServices,
				"matchedServices": report.MatchedServices,
				"totalServices":   report.TotalServices,
			})
		}
		_, err = fmt.Fprintf(deps.out(), "%s (server: %s, %s)\n", clientVer, report.Version, parity)
		return err
	default:
		return nil
	}
}

func fetchSocketHealth(ctx context.Context, deps *Deps, target Target) (gen.FleetReport, error) {
	hc, err := deps.buildHTTPClient(target, false)
	if err != nil {
		return gen.FleetReport{}, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, target.BaseURL+"/healthz", nil)
	if err != nil {
		return gen.FleetReport{}, err
	}
	req.Header.Set("Accept", "application/json")

	resp, err := hc.Do(req)
	if err != nil {
		return gen.FleetReport{}, err
	}
	defer func() { _ = resp.Body.Close() }()

	if resp.StatusCode != http.StatusOK {
		return gen.FleetReport{}, fmt.Errorf("GET /healthz returned HTTP %d", resp.StatusCode)
	}

	var report gen.FleetReport
	if err := json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(&report); err != nil {
		return gen.FleetReport{}, fmt.Errorf("decode /healthz: %w", err)
	}
	if strings.TrimSpace(report.Version) == "" {
		report.Version = strings.TrimSpace(resp.Header.Get(buildinfo.HeaderVersion))
	}
	if derefString(report.ShortHash) == "" {
		if h := strings.TrimSpace(resp.Header.Get(buildinfo.HeaderCommit)); h != "" {
			report.ShortHash = &h
		}
	}
	if len(strings.Split(report.Version, ".")) != 5 {
		return gen.FleetReport{}, fmt.Errorf("invalid server version %q", report.Version)
	}
	return report, nil
}

func fetchCloudFleetHealth(ctx context.Context, deps *Deps, target Target) (gen.FleetReport, error) {
	client, _, err := deps.NewAPIClient(ctx, target, false)
	if err != nil {
		return gen.FleetReport{}, err
	}
	all := true
	resp, err := client.GetFleetHealthWithResponse(ctx, &gen.GetFleetHealthParams{All: &all})
	if err != nil {
		return gen.FleetReport{}, err
	}
	if resp.StatusCode() != http.StatusOK || resp.JSON200 == nil {
		return gen.FleetReport{}, FormatAPIError("GET /api/v1/healthz", resp.StatusCode(), resp.Body, resp.ApplicationproblemJSON503)
	}
	report := *resp.JSON200
	if strings.TrimSpace(report.Version) == "" && resp.HTTPResponse != nil {
		report.Version = strings.TrimSpace(resp.HTTPResponse.Header.Get(buildinfo.HeaderVersion))
	}
	if derefString(report.ShortHash) == "" && resp.HTTPResponse != nil {
		if h := strings.TrimSpace(resp.HTTPResponse.Header.Get(buildinfo.HeaderCommit)); h != "" {
			report.ShortHash = &h
		}
	}
	if len(strings.Split(report.Version, ".")) != 5 {
		return gen.FleetReport{}, fmt.Errorf("invalid server version %q", report.Version)
	}
	return report, nil
}

// VersionsMatch implements docs/spec/VERSIONING.md V8.4 parity semantics.
func VersionsMatch(clientVer, clientShort, serverVer, serverShort string) bool {
	if clientVer == "" || serverVer == "" || serverVer == "unreachable" {
		return false
	}
	if clientVer == serverVer {
		return true
	}
	return clientShort != "" && clientShort != "dev" && clientShort != "—" && clientShort == serverShort
}

func parityLabel(clientVer, clientShort, serverVer, serverShort string, fleetAligned bool) string {
	if fleetAligned && VersionsMatch(clientVer, clientShort, serverVer, serverShort) {
		return "MATCH"
	}
	return "DRIFT"
}

func derefString(p *string) string {
	if p == nil {
		return ""
	}
	return strings.TrimSpace(*p)
}

func derefBool(p *bool) bool {
	return p != nil && *p
}

func derefInt64(p *int64) int64 {
	if p == nil {
		return 0
	}
	return *p
}

// localKeychainStore implements ports.Secrets (plus Delete) using owner-only
// 0600 files under <dataDir>/keychain/ matching internal/bot/app's file naming
// without pulling SQLite into the CLI binary.
type localKeychainStore struct {
	dir string
}

func (s *localKeychainStore) pathFor(ref string) (string, error) {
	parsed, err := ports.ParseSecretRef(ref)
	if err != nil {
		return "", err
	}
	if parsed.Scheme != ports.SecretSchemeKeychain {
		return "", fmt.Errorf("%w: unsupported secret scheme", ports.ErrInvalidInput)
	}
	name := base64.RawURLEncoding.EncodeToString([]byte(parsed.Key)) + ".secret"
	return filepath.Join(s.dir, name), nil
}

func (s *localKeychainStore) Get(_ context.Context, ref string) (string, error) {
	p, err := s.pathFor(ref)
	if err != nil {
		return "", err
	}
	data, err := os.ReadFile(p)
	if errors.Is(err, os.ErrNotExist) {
		return "", ports.ErrNotFound
	}
	if err != nil {
		return "", err
	}
	v := strings.TrimSpace(string(data))
	if v == "" || v == revokedSentinel {
		return "", ports.ErrNotFound
	}
	return v, nil
}

func (s *localKeychainStore) Put(_ context.Context, ref, value string) error {
	p, err := s.pathFor(ref)
	if err != nil {
		return err
	}
	if strings.TrimSpace(value) == "" {
		return fmt.Errorf("%w: empty secret value", ports.ErrInvalidInput)
	}
	if err := os.MkdirAll(s.dir, 0o700); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(s.dir, ".secret-*")
	if err != nil {
		return err
	}
	tmpName := tmp.Name()
	if err := tmp.Chmod(0o600); err != nil {
		_ = tmp.Close()
		_ = os.Remove(tmpName)
		return err
	}
	if _, err := io.WriteString(tmp, value+"\n"); err != nil {
		_ = tmp.Close()
		_ = os.Remove(tmpName)
		return err
	}
	if err := tmp.Close(); err != nil {
		_ = os.Remove(tmpName)
		return err
	}
	return os.Rename(tmpName, p)
}

func (s *localKeychainStore) Delete(_ context.Context, ref string) error {
	p, err := s.pathFor(ref)
	if err != nil {
		return err
	}
	err = os.Remove(p)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	return err
}
