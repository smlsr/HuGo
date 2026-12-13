// Command gapi executes Release R1 Gate G-API (docs/spec/VERIFICATION.md):
// verifies zero OpenAPI operations remain x-status: planned, runs every API
// contract case under tests/plan/cases/api/ through ingress, runs the Casbin
// policy matrix test, and atomically writes gates/G-API.json.
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"strings"
	"time"
)

func main() {
	os.Exit(runCLI(os.Args[1:], os.Stdout, os.Stderr))
}

func runCLI(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("gapi", flag.ContinueOnError)
	fs.SetOutput(stderr)

	var (
		repoRoot    = fs.String("repo-root", "", "repository root directory")
		baseURL     = fs.String("base-url", envOrDefault("HUGO_BASE_URL", defaultBaseURL), "ingress base URL")
		envName     = fs.String("env", envOrDefault("HUGO_ENV", defaultEnv), "target environment name (local, ci, dev, ...)")
		specPath    = fs.String("spec", defaultSpecPath, "path to OpenAPI specification")
		casesDir    = fs.String("cases-dir", defaultCasesDir, "path to API contract cases directory")
		usersFile   = fs.String("users-file", defaultUsers, "path to seeded IdP users YAML")
		workDir     = fs.String("work-dir", "", "optional work directory for dev signing keys")
		area        = fs.String("area", "", "optional area/tag filter (empty for full gate)")
		outPath     = fs.String("out", defaultOutPath, "output path for gates/G-API.json")
		version     = fs.String("version", "", "5-part build version (from make version / scripts/buildinfo.sh)")
		commit      = fs.String("commit", "", "commit SHA (from scripts/buildinfo.sh)")
		matrixPkg   = fs.String("matrix-pkg", defaultMatrix, "Go package pattern for Casbin policy matrix test")
		goBin       = fs.String("go-bin", envOrDefault("GO", "go"), "Go binary used for policy matrix test")
		timeoutStr  = fs.String("timeout", defaultTimeout.String(), "per-request HTTP timeout")
		insecureStr = fs.String("insecure", "", "skip TLS certificate verification (true|false; auto for local/localtest.me)")
		accountID   = fs.String("account-id", defaultAccount, "account slug for api.g_api structured logs")
		botID       = fs.String("bot-id", defaultBot, "bot slug for api.g_api structured logs")
		runID       = fs.String("run-id", "", "run identifier for api.g_api structured logs")
		logJSON     = fs.Bool("log-json", os.Getenv("GAPI_LOG_JSON") == "1", "emit structured api.g_api JSON log line to stderr")
	)

	if err := fs.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return 0
		}
		return 2
	}

	timeout, err := time.ParseDuration(strings.TrimSpace(*timeoutStr))
	if err != nil || timeout <= 0 {
		fmt.Fprintf(stderr, "gapi: invalid --timeout %q\n", *timeoutStr)
		return 2
	}

	var insecurePtr *bool
	switch strings.ToLower(strings.TrimSpace(*insecureStr)) {
	case "":
	case "1", "true", "yes":
		v := true
		insecurePtr = &v
	case "0", "false", "no":
		v := false
		insecurePtr = &v
	default:
		fmt.Fprintf(stderr, "gapi: invalid --insecure %q (expected true or false)\n", *insecureStr)
		return 2
	}

	cfg := Config{
		RepoRoot:           *repoRoot,
		BaseURL:            *baseURL,
		Env:                *envName,
		SpecPath:           *specPath,
		CasesDir:           *casesDir,
		UsersFile:          *usersFile,
		WorkDir:            *workDir,
		Area:               *area,
		OutPath:            *outPath,
		Version:            *version,
		Commit:             *commit,
		Timeout:            timeout,
		InsecureSkipVerify: insecurePtr,
		MatrixPackage:      *matrixPkg,
		GoBin:              *goBin,
		AccountID:          *accountID,
		BotID:              *botID,
		RunID:              *runID,
		LogJSON:            *logJSON,
		LogWriter:          stderr,
	}

	rep, writeErr := Run(context.Background(), cfg)
	if writeErr != nil {
		fmt.Fprintf(stderr, "gapi: failed to write %s: %s\n", *outPath, Redact(writeErr.Error()))
		return 1
	}

	printSummary(stdout, stderr, rep, *outPath)
	if !rep.OK {
		return 1
	}
	return 0
}

func printSummary(stdout, stderr io.Writer, rep Report, outPath string) {
	evidence := strings.TrimSpace(outPath)
	if evidence == "" {
		evidence = "<none>"
	}
	if rep.OK {
		fmt.Fprintf(stdout,
			"G-API PASS: version=%s operations=%d planned=0 contracts=%d/%d policy_matrix=pass evidence=%s\n",
			rep.Version,
			rep.Planned.TotalOperations,
			rep.Contracts.Passed,
			rep.Contracts.Total,
			evidence,
		)
		return
	}

	fmt.Fprintf(stderr,
		"G-API FAIL: version=%s planned=%d contracts=%d/%d not_implemented=%d policy_matrix=%t evidence=%s\n",
		rep.Version,
		rep.Planned.PlannedOperations,
		rep.Contracts.Passed,
		rep.Contracts.Total,
		len(rep.Contracts.NotImplemented),
		rep.PolicyMatrix.OK,
		evidence,
	)
	for _, p := range rep.Planned.Items {
		fmt.Fprintf(stderr, "  planned: operationId=%s ticket=%s (%s %s)\n", p.OperationID, p.Ticket, p.Method, p.Path)
	}
	for _, ni := range rep.Contracts.NotImplemented {
		fmt.Fprintf(stderr, "  501 not_implemented: operationId=%s ticket=%s (%s %s, case=%s)\n", ni.OperationID, ni.Ticket, ni.Method, ni.Path, ni.CaseID)
	}
	const maxOtherFailuresOnStderr = 50
	otherPrinted := 0
	otherTotal := 0
	for _, f := range rep.Failures {
		if f.Code == "planned_operation" || f.Code == "not_implemented" {
			continue
		}
		otherTotal++
		if otherPrinted >= maxOtherFailuresOnStderr {
			continue
		}
		otherPrinted++
		if f.OperationID != "" || f.Ticket != "" {
			fmt.Fprintf(stderr, "  %s [%s] operationId=%s ticket=%s: %s\n", f.Phase, f.Code, f.OperationID, f.Ticket, f.Message)
		} else {
			fmt.Fprintf(stderr, "  %s [%s]: %s\n", f.Phase, f.Code, f.Message)
		}
	}
	if otherTotal > maxOtherFailuresOnStderr {
		fmt.Fprintf(stderr, "  ... and %d more failure(s) recorded in %s\n", otherTotal-maxOtherFailuresOnStderr, evidence)
	}
}

func envOrDefault(key, fallback string) string {
	if v := strings.TrimSpace(os.Getenv(key)); v != "" {
		return v
	}
	return fallback
}
