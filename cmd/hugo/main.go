// Command hugo is the HUGO CLI and developer helper.
package main

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"strings"
	"time"

	"github.com/hugo-ai/hugo/cmd/hugo/dev"
	"github.com/hugo-ai/hugo/internal/bot/app/ipc"
	"github.com/hugo-ai/hugo/internal/buildinfo"
)

const daemonVersionTimeout = 3 * time.Second

func main() {
	os.Exit(run(context.Background(), os.Args[1:], os.Stdout, os.Stderr, dev.EnvMapFromEnviron(os.Environ())))
}

func run(ctx context.Context, args []string, stdout, stderr io.Writer, env map[string]string) int {
	if len(args) == 0 {
		printUsage(stderr)
		return 2
	}

	socketPath, jsonOut, rest, err := parseGlobalFlags(args)
	if err != nil {
		fmt.Fprintf(stderr, "hugo: %v\n", err)
		printUsage(stderr)
		return 2
	}
	if len(rest) == 0 {
		printUsage(stderr)
		return 2
	}

	switch rest[0] {
	case "--version", "-version", "version":
		return runVersion(ctx, rest[1:], socketPath, jsonOut, stdout, stderr)
	case "-h", "--help", "help":
		printUsage(stdout)
		return 0
	case "dev":
		return runDev(ctx, rest[1:], stdout, stderr, env)
	default:
		fmt.Fprintf(stderr, "hugo: unknown command %q\n", rest[0])
		printUsage(stderr)
		return 2
	}
}

// parseGlobalFlags extracts leading CLI flags such as --socket <path> and
// --json before the subcommand while leaving subcommand flags intact.
func parseGlobalFlags(args []string) (socketPath string, jsonOut bool, rest []string, err error) {
	i := 0
	for i < len(args) {
		arg := args[i]
		switch {
		case arg == "--socket":
			if i+1 >= len(args) || strings.TrimSpace(args[i+1]) == "" {
				return "", false, nil, fmt.Errorf("--socket requires a path")
			}
			socketPath = strings.TrimSpace(args[i+1])
			i += 2
		case strings.HasPrefix(arg, "--socket="):
			val := strings.TrimSpace(strings.TrimPrefix(arg, "--socket="))
			if val == "" {
				return "", false, nil, fmt.Errorf("--socket requires a path")
			}
			socketPath = val
			i++
		case arg == "--json":
			jsonOut = true
			i++
		default:
			return socketPath, jsonOut, args[i:], nil
		}
	}
	return socketPath, jsonOut, nil, nil
}

func runVersion(ctx context.Context, args []string, socketPath string, jsonOut bool, stdout, stderr io.Writer) int {
	for i := 0; i < len(args); i++ {
		switch {
		case args[i] == "--socket":
			if i+1 >= len(args) || strings.TrimSpace(args[i+1]) == "" {
				fmt.Fprintln(stderr, "hugo version: --socket requires a path")
				return 2
			}
			socketPath = strings.TrimSpace(args[i+1])
			i++
		case strings.HasPrefix(args[i], "--socket="):
			val := strings.TrimSpace(strings.TrimPrefix(args[i], "--socket="))
			if val == "" {
				fmt.Fprintln(stderr, "hugo version: --socket requires a path")
				return 2
			}
			socketPath = val
		case args[i] == "--json":
			jsonOut = true
		case args[i] == "-h" || args[i] == "--help":
			fmt.Fprintln(stdout, "usage: hugo [--socket <path>] version [--json]")
			return 0
		default:
			fmt.Fprintf(stderr, "hugo version: unexpected argument %q\n", args[i])
			return 2
		}
	}

	clientVersion := buildinfo.FullVersion()
	clientShort := buildinfo.ShortHash()

	if socketPath == "" {
		if jsonOut {
			_ = json.NewEncoder(stdout).Encode(map[string]any{
				"version":   clientVersion,
				"shortHash": clientShort,
			})
			return 0
		}
		fmt.Fprintln(stdout, clientVersion)
		return 0
	}

	serverInfo, err := fetchDaemonHealth(ctx, socketPath)
	if err != nil {
		fmt.Fprintf(stderr, "hugo version: query %s: %v\n", socketPath, err)
		return 1
	}

	parity := "DRIFT"
	if versionsMatch(clientVersion, clientShort, serverInfo.Version, serverInfo.ShortHash) {
		parity = "MATCH"
	}

	if jsonOut {
		_ = json.NewEncoder(stdout).Encode(map[string]any{
			"version":       clientVersion,
			"shortHash":     clientShort,
			"service":       serverInfo.Service,
			"serverVersion": serverInfo.Version,
			"serverHash":    serverInfo.ShortHash,
			"parity":        parity,
		})
		return 0
	}

	fmt.Fprintf(stdout, "%s (server: %s, %s)\n", clientVersion, serverInfo.Version, parity)
	return 0
}

type daemonHealthInfo struct {
	Service   string `json:"service"`
	Status    string `json:"status"`
	Version   string `json:"version"`
	ShortHash string `json:"shortHash"`
}

func fetchDaemonHealth(ctx context.Context, socketPath string) (daemonHealthInfo, error) {
	tctx, cancel := context.WithTimeout(ctx, daemonVersionTimeout)
	defer cancel()

	client := &http.Client{
		Timeout: daemonVersionTimeout,
		Transport: &http.Transport{
			DialContext: func(dialCtx context.Context, _, _ string) (net.Conn, error) {
				return ipc.Dial(dialCtx, socketPath)
			},
		},
	}

	req, err := http.NewRequestWithContext(tctx, http.MethodGet, "http://hugod/healthz", nil)
	if err != nil {
		return daemonHealthInfo{}, err
	}
	req.Header.Set("Accept", "application/json")

	resp, err := client.Do(req)
	if err != nil {
		return daemonHealthInfo{}, err
	}
	defer func() { _ = resp.Body.Close() }()

	if resp.StatusCode != http.StatusOK {
		return daemonHealthInfo{}, fmt.Errorf("GET /healthz returned HTTP %d", resp.StatusCode)
	}

	var info daemonHealthInfo
	if err := json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(&info); err != nil {
		return daemonHealthInfo{}, fmt.Errorf("decode /healthz: %w", err)
	}
	if strings.TrimSpace(info.Version) == "" {
		info.Version = strings.TrimSpace(resp.Header.Get(buildinfo.HeaderVersion))
	}
	if strings.TrimSpace(info.ShortHash) == "" {
		info.ShortHash = strings.TrimSpace(resp.Header.Get(buildinfo.HeaderCommit))
	}
	if len(strings.Split(info.Version, ".")) != 5 {
		return daemonHealthInfo{}, fmt.Errorf("invalid server version %q", info.Version)
	}
	return info, nil
}

func versionsMatch(clientVer, clientShort, serverVer, serverShort string) bool {
	if clientVer != "" && serverVer != "" && clientVer == serverVer {
		return true
	}
	return clientShort != "" && clientShort != "dev" && clientShort != "—" && clientShort == serverShort
}

func runDev(ctx context.Context, args []string, stdout, stderr io.Writer, env map[string]string) int {
	if len(args) == 0 || args[0] == "-h" || args[0] == "--help" || args[0] == "help" {
		printDevUsage(stdout)
		return 0
	}
	switch args[0] {
	case "token":
		return dev.RunToken(ctx, args[1:], stdout, stderr, env)
	case "fakes":
		return dev.RunFakes(ctx, args[1:], stdout, stderr, env)
	default:
		fmt.Fprintf(stderr, "hugo dev: unknown subcommand %q\n", args[0])
		printDevUsage(stderr)
		return 2
	}
}

func printDevUsage(w io.Writer) {
	fmt.Fprintln(w, "usage: hugo dev <token|fakes> [args]")
	fmt.Fprintln(w, "  token  --user <email> [--account acme] [--ttl 15m]")
	fmt.Fprintln(w, "  fakes  fly <create|list|start|stop|suspend|delete|cleanup> --app <app> [flags]")
}

func printUsage(w io.Writer) {
	fmt.Fprintln(w, "usage: hugo [--socket <path>] [--json] [--version|version|dev <token|fakes> ...]")
}
