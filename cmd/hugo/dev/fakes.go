package dev

import (
	"bytes"
	"context"
	"crypto/tls"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"strings"
	"time"
)

// RunFakes executes the `hugo dev fakes` subcommand (currently `fly`) against
// the local/ci/dev hugo-fakes provider doubles and returns the process exit code.
func RunFakes(ctx context.Context, args []string, stdout, stderr io.Writer, env map[string]string) int {
	return RunFakesWithClient(ctx, args, stdout, stderr, env, nil)
}

// RunFakesWithClient executes `hugo dev fakes` using an optional custom HTTP
// client (nil builds a client honoring local self-signed TLS on *.localtest.me).
func RunFakesWithClient(ctx context.Context, args []string, stdout, stderr io.Writer, env map[string]string, client *http.Client) int {
	if err := ctx.Err(); err != nil {
		fmt.Fprintf(stderr, "hugo dev fakes: %v\n", err)
		return 1
	}

	hugoEnv := ResolveEnv(env)
	if !IsAllowedEnv(hugoEnv) {
		fmt.Fprintf(stderr, "hugo dev fakes: refused in HUGO_ENV=%s (allowed: local, ci, dev)\n", hugoEnv)
		return 1
	}

	if len(args) == 0 || args[0] == "-h" || args[0] == "--help" || args[0] == "help" {
		printFakesUsage(stdout)
		return 0
	}

	switch args[0] {
	case "fly":
		return runFakesFly(ctx, args[1:], stdout, stderr, env, hugoEnv, client)
	default:
		fmt.Fprintf(stderr, "hugo dev fakes: unknown provider %q\n", args[0])
		printFakesUsage(stderr)
		return 2
	}
}

func printFakesUsage(w io.Writer) {
	fmt.Fprintln(w, "usage: hugo dev fakes fly <create|list|start|stop|suspend|delete|cleanup> --app <app> [flags]")
}

func runFakesFly(ctx context.Context, args []string, stdout, stderr io.Writer, env map[string]string, hugoEnv string, client *http.Client) int {
	if len(args) == 0 || args[0] == "-h" || args[0] == "--help" || args[0] == "help" {
		printFakesUsage(stdout)
		return 0
	}

	action := args[0]
	fs := flag.NewFlagSet("hugo dev fakes fly "+action, flag.ContinueOnError)
	fs.SetOutput(stderr)

	var (
		app      string
		id       string
		name     string
		region   string
		image    string
		boxToken string
		baseURL  string
		insecure bool
	)
	fs.StringVar(&app, "app", "", "Fly app name (required)")
	fs.StringVar(&baseURL, "base-url", "", "HUGO base URL (default HUGO_BASE_URL or https://hugo.localtest.me)")
	fs.BoolVar(&insecure, "insecure", false, "skip TLS certificate verification for local stacks")

	switch action {
	case "create":
		fs.StringVar(&name, "name", "", "optional machine name")
		fs.StringVar(&region, "region", "iad", "machine region")
		fs.StringVar(&image, "image", "", "optional container image override")
		fs.StringVar(&boxToken, "box-token", "", "optional HUGO_BOX_TOKEN value")
	case "start", "stop", "suspend", "delete":
		fs.StringVar(&id, "id", "", "machine ID (required)")
	case "list", "cleanup":
		// only --app, --base-url, --insecure
	default:
		fmt.Fprintf(stderr, "hugo dev fakes fly: unknown action %q\n", action)
		printFakesUsage(stderr)
		return 2
	}

	if err := fs.Parse(args[1:]); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return 0
		}
		return 2
	}
	if fs.NArg() > 0 {
		fmt.Fprintln(stderr, "hugo dev fakes fly: unexpected positional arguments")
		return 2
	}
	app = strings.TrimSpace(app)
	if app == "" {
		fmt.Fprintln(stderr, "hugo dev fakes fly: --app is required")
		return 2
	}

	resolvedBase := resolveFakesBaseURL(baseURL, hugoEnv, env)
	httpClient := client
	if httpClient == nil {
		httpClient = newFakesHTTPClient(resolvedBase, hugoEnv, insecure)
	}

	flyBase := strings.TrimRight(resolvedBase, "/") + "/fake/providers/fly/v1/apps/" + url.PathEscape(app) + "/machines"

	switch action {
	case "create":
		envVars := map[string]string{}
		if strings.TrimSpace(boxToken) != "" {
			envVars["HUGO_BOX_TOKEN"] = strings.TrimSpace(boxToken)
		}
		payload := map[string]any{
			"name":   strings.TrimSpace(name),
			"region": strings.TrimSpace(region),
			"config": map[string]any{
				"image": strings.TrimSpace(image),
				"env":   envVars,
			},
		}
		status, body, err := doFakesJSON(ctx, httpClient, http.MethodPost, flyBase, payload)
		if err != nil {
			fmt.Fprintf(stderr, "hugo dev fakes fly create: %v\n", err)
			return 1
		}
		if status < 200 || status >= 300 {
			fmt.Fprintf(stderr, "hugo dev fakes fly create: HTTP %d: %s\n", status, compactErrorBody(body))
			return 1
		}
		var out struct {
			ID string `json:"id"`
		}
		if err := json.Unmarshal(body, &out); err != nil || strings.TrimSpace(out.ID) == "" {
			fmt.Fprintln(stderr, "hugo dev fakes fly create: response missing machine id")
			return 1
		}
		fmt.Fprintln(stdout, out.ID)
		return 0

	case "list":
		status, body, err := doFakesJSON(ctx, httpClient, http.MethodGet, flyBase, nil)
		if err != nil {
			fmt.Fprintf(stderr, "hugo dev fakes fly list: %v\n", err)
			return 1
		}
		if status < 200 || status >= 300 {
			fmt.Fprintf(stderr, "hugo dev fakes fly list: HTTP %d: %s\n", status, compactErrorBody(body))
			return 1
		}
		fmt.Fprintln(stdout, strings.TrimSpace(string(body)))
		return 0

	case "start", "stop", "suspend":
		id = strings.TrimSpace(id)
		if id == "" {
			fmt.Fprintf(stderr, "hugo dev fakes fly %s: --id is required\n", action)
			return 2
		}
		endpoint := flyBase + "/" + url.PathEscape(id) + "/" + action
		status, body, err := doFakesJSON(ctx, httpClient, http.MethodPost, endpoint, nil)
		if err != nil {
			fmt.Fprintf(stderr, "hugo dev fakes fly %s: %v\n", action, err)
			return 1
		}
		if status < 200 || status >= 300 {
			fmt.Fprintf(stderr, "hugo dev fakes fly %s: HTTP %d: %s\n", action, status, compactErrorBody(body))
			return 1
		}
		fmt.Fprintln(stdout, strings.TrimSpace(string(body)))
		return 0

	case "delete":
		id = strings.TrimSpace(id)
		if id == "" {
			fmt.Fprintln(stderr, "hugo dev fakes fly delete: --id is required")
			return 2
		}
		endpoint := flyBase + "/" + url.PathEscape(id)
		status, body, err := doFakesJSON(ctx, httpClient, http.MethodDelete, endpoint, nil)
		if err != nil {
			fmt.Fprintf(stderr, "hugo dev fakes fly delete: %v\n", err)
			return 1
		}
		if status < 200 || status >= 300 {
			fmt.Fprintf(stderr, "hugo dev fakes fly delete: HTTP %d: %s\n", status, compactErrorBody(body))
			return 1
		}
		fmt.Fprintln(stdout, id)
		return 0

	case "cleanup":
		status, body, err := doFakesJSON(ctx, httpClient, http.MethodGet, flyBase, nil)
		if err != nil {
			fmt.Fprintf(stderr, "hugo dev fakes fly cleanup: %v\n", err)
			return 1
		}
		if status < 200 || status >= 300 {
			fmt.Fprintf(stderr, "hugo dev fakes fly cleanup: HTTP %d: %s\n", status, compactErrorBody(body))
			return 1
		}
		var machines []struct {
			ID string `json:"id"`
		}
		if err := json.Unmarshal(body, &machines); err != nil {
			fmt.Fprintf(stderr, "hugo dev fakes fly cleanup: decode list: %v\n", err)
			return 1
		}
		for _, m := range machines {
			delURL := flyBase + "/" + url.PathEscape(m.ID)
			dStatus, dBody, dErr := doFakesJSON(ctx, httpClient, http.MethodDelete, delURL, nil)
			if dErr != nil {
				fmt.Fprintf(stderr, "hugo dev fakes fly cleanup: delete %s: %v\n", m.ID, dErr)
				return 1
			}
			if dStatus < 200 || dStatus >= 300 {
				fmt.Fprintf(stderr, "hugo dev fakes fly cleanup: delete %s: HTTP %d: %s\n", m.ID, dStatus, compactErrorBody(dBody))
				return 1
			}
			fmt.Fprintln(stdout, m.ID)
		}
		return 0
	}

	return 2
}

func resolveFakesBaseURL(explicit, hugoEnv string, env map[string]string) string {
	if s := strings.TrimSpace(explicit); s != "" {
		return strings.TrimRight(s, "/")
	}
	if env != nil {
		if s := strings.TrimSpace(env[envHugoBaseURL]); s != "" {
			return strings.TrimRight(s, "/")
		}
	}
	if s := strings.TrimSpace(readEnvFileKey("", hugoEnv, envHugoBaseURL)); s != "" {
		return strings.TrimRight(s, "/")
	}
	return DefaultIssuer
}

func newFakesHTTPClient(baseURL, hugoEnv string, insecureFlag bool) *http.Client {
	skipVerify := insecureFlag
	if !skipVerify && IsAllowedEnv(hugoEnv) {
		if u, err := url.Parse(baseURL); err == nil {
			host := strings.ToLower(u.Hostname())
			if host == "hugo.localtest.me" || strings.HasSuffix(host, ".localtest.me") || host == "localhost" || host == "127.0.0.1" {
				skipVerify = true
			}
		}
	}

	dialer := &net.Dialer{Timeout: 10 * time.Second}
	tr := &http.Transport{
		TLSClientConfig: &tls.Config{
			MinVersion:         tls.VersionTLS12,
			InsecureSkipVerify: skipVerify, //nolint:gosec // local self-signed Caddy CA on *.localtest.me only
		},
		DialContext: func(ctx context.Context, network, addr string) (net.Conn, error) {
			host, port, err := net.SplitHostPort(addr)
			if err == nil {
				lowerHost := strings.ToLower(host)
				if lowerHost == "hugo.localtest.me" || strings.HasSuffix(lowerHost, ".localtest.me") {
					return dialer.DialContext(ctx, network, net.JoinHostPort("127.0.0.1", port))
				}
			}
			return dialer.DialContext(ctx, network, addr)
		},
	}

	return &http.Client{
		Transport: tr,
		Timeout:   60 * time.Second,
	}
}

func doFakesJSON(ctx context.Context, client *http.Client, method, endpoint string, payload any) (int, []byte, error) {
	var bodyReader io.Reader
	if payload != nil {
		b, err := json.Marshal(payload)
		if err != nil {
			return 0, nil, err
		}
		bodyReader = bytes.NewReader(b)
	}
	req, err := http.NewRequestWithContext(ctx, method, endpoint, bodyReader)
	if err != nil {
		return 0, nil, err
	}
	if payload != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := client.Do(req)
	if err != nil {
		return 0, nil, err
	}
	defer resp.Body.Close()
	data, err := io.ReadAll(io.LimitReader(resp.Body, 2<<20))
	if err != nil {
		return resp.StatusCode, nil, err
	}
	return resp.StatusCode, data, nil
}

func compactErrorBody(body []byte) string {
	s := strings.TrimSpace(string(body))
	if len(s) > 256 {
		s = s[:256]
	}
	return s
}
