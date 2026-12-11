// Command verify orchestrates the HUGO verification harness: runs smoke or API
// contract checks, merges Playwright JSON results and data checks, writes
// verification/report.json and verification/report.html with screenshots, and
// exits 1 if any verification case failed (docs/spec/VERIFICATION.md).
package main

import (
	"context"
	"flag"
	"fmt"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/hugo-ai/hugo/cmd/hugo-fakes/idp"
	"github.com/hugo-ai/hugo/internal/buildinfo"
	"github.com/hugo-ai/hugo/tests/harness/api"
	"github.com/hugo-ai/hugo/tests/harness/report"
)

const serviceName = "hugo-verify"

func main() {
	os.Exit(run(context.Background(), os.Args[1:], os.Stdout, os.Stderr))
}

func run(ctx context.Context, args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet(serviceName, flag.ContinueOnError)
	fs.SetOutput(stderr)

	var (
		mode                     string
		env                      string
		baseURL                  string
		area                     string
		shard                    string
		outDir                   string
		apiCasesDir              string
		usersFile                string
		playwrightJSON           string
		playwrightExit           int
		playwrightUnshardedTotal int
		dataJSON                 string
		skipAPI                  bool
		skipData                 bool
		allowPlanned             bool
		allowEmpty               bool
	)

	fs.StringVar(&mode, "mode", "full", "verification mode: smoke, full, or merge")
	fs.StringVar(&env, "env", defaultEnv(), "target environment (local, ci, dev, staging, prod)")
	fs.StringVar(&baseURL, "base-url", defaultBaseURL(), "ingress base URL (default HUGO_BASE_URL or https://hugo.localtest.me)")
	fs.StringVar(&area, "area", "", "optional verification area filter (web, api, data, or tag)")
	fs.StringVar(&shard, "shard", "", "optional shard selector in <current>/<total> format")
	fs.StringVar(&outDir, "out-dir", "verification", "directory for report.json, report.html, and screenshots/")
	fs.StringVar(&apiCasesDir, "api-cases-dir", filepath.Join("tests", "plan", "cases", "api"), "directory containing API YAML cases")
	fs.StringVar(&usersFile, "users-file", filepath.Join("fixtures", "data", "idp", "users.yaml"), "path to fake IdP users.yaml fixture")
	fs.StringVar(&playwrightJSON, "playwright-json", "", "path to Playwright JSON reporter output")
	fs.IntVar(&playwrightExit, "playwright-exit-code", 0, "exit code returned by Playwright command")
	fs.IntVar(&playwrightUnshardedTotal, "playwright-unsharded-total", -1, "unsharded Playwright test count matching filters (-1 means infer from executed Playwright cases)")
	fs.StringVar(&dataJSON, "data-json", "", "optional path to data-check JSON results")
	fs.BoolVar(&skipAPI, "skip-api", false, "skip running API contract cases")
	fs.BoolVar(&skipData, "skip-data", false, "skip built-in data checks")
	fs.BoolVar(&allowPlanned, "allow-planned", false, "mark 501 planned API responses as skipped instead of failed")
	fs.BoolVar(&allowEmpty, "allow-empty", false, "allow 0 total cases without failing")

	if err := fs.Parse(args); err != nil {
		if err == flag.ErrHelp {
			return 0
		}
		return 2
	}

	mode = strings.ToLower(strings.TrimSpace(mode))
	if mode != "smoke" && mode != "full" && mode != "merge" {
		_, _ = fmt.Fprintf(stderr, "%s: invalid --mode %q (want smoke, full, or merge)\n", serviceName, mode)
		return 2
	}

	shard = strings.TrimSpace(shard)
	parsedShard, err := api.ParseShard(shard)
	if err != nil {
		_, _ = fmt.Fprintf(stderr, "%s: %v\n", serviceName, err)
		return 2
	}

	env = strings.ToLower(strings.TrimSpace(env))
	if env == "" {
		env = "local"
	}
	baseURL = strings.TrimRight(strings.TrimSpace(baseURL), "/")
	if baseURL == "" {
		baseURL = api.DefaultBaseURL
	}

	logger := newLogger(stderr)
	screenshotDir := filepath.Join(outDir, "screenshots")

	var (
		pwCases       []report.CaseResult
		apiCases      []report.CaseResult
		dataCases     []report.CaseResult
		apiUnsharded  int
		dataUnsharded int
	)

	// 1. Ingest Playwright JSON results (if provided and present).
	if strings.TrimSpace(playwrightJSON) != "" {
		if _, err := os.Stat(playwrightJSON); err == nil {
			parsed, err := report.ParsePlaywrightJSON(playwrightJSON, report.PlaywrightParseOptions{
				DefaultBaseURL:      baseURL,
				ScreenshotDir:       screenshotDir,
				ScreenshotRelPrefix: "screenshots",
			})
			if err != nil {
				pwCases = append(pwCases, report.CaseResult{
					ID:     "playwright-json-parse",
					Name:   "Parse Playwright JSON report",
					Source: report.SourcePlaywright,
					Area:   "web",
					URL:    baseURL,
					Status: report.StatusFail,
					Error:  err.Error(),
				})
			} else {
				pwCases = append(pwCases, parsed...)
			}
		} else if playwrightExit != 0 {
			pwCases = append(pwCases, report.CaseResult{
				ID:     "playwright-runner-exit",
				Name:   "Playwright runner failed before writing JSON output",
				Source: report.SourcePlaywright,
				Area:   "web",
				URL:    baseURL,
				Status: report.StatusFail,
				Error:  fmt.Sprintf("playwright exited with code %d and did not produce %s", playwrightExit, playwrightJSON),
			})
		}
	}

	if playwrightExit != 0 && !hasFailure(pwCases) {
		pwCases = append(pwCases, report.CaseResult{
			ID:     "playwright-runner-exit",
			Name:   "Playwright runner exited non-zero",
			Source: report.SourcePlaywright,
			Area:   "web",
			URL:    baseURL,
			Status: report.StatusFail,
			Error:  fmt.Sprintf("playwright exited with code %d", playwrightExit),
		})
	}

	// 2. Run smoke ingress/IdP probes or full API contract suite.
	switch mode {
	case "smoke":
		if !skipAPI {
			smokeCases := api.RunSmokeChecks(ctx, baseURL, env, nil, nil)
			apiUnsharded = len(smokeCases)
			apiCases = append(apiCases, smokeCases...)
		}
	case "full":
		if !skipAPI && shouldRunAPIForArea(area) {
			apiRes, err := api.Run(ctx, api.RunnerOptions{
				BaseURL:      baseURL,
				Env:          env,
				CasesDir:     apiCasesDir,
				UsersFile:    usersFile,
				Area:         area,
				Shard:        shard,
				AllowPlanned: allowPlanned,
			})
			if err != nil {
				apiCases = append(apiCases, report.CaseResult{
					ID:      "api-runner-error",
					Name:    "API contract runner initialization",
					Source:  report.SourceAPI,
					Area:    "api",
					Project: report.SourceAPI,
					URL:     baseURL,
					Status:  report.StatusFail,
					Error:   err.Error(),
				})
			} else {
				apiUnsharded = apiRes.UnshardedTotal
				apiCases = append(apiCases, apiRes.ToReportCases()...)
			}
		}
	case "merge":
		// Merge-only mode consumes pre-produced Playwright and data-check inputs.
	}

	// 3. Ingest external data-check results and run built-in fixture catalog check
	// only when AREA selects all or data (never masking unknown/mistyped AREA values).
	if strings.TrimSpace(dataJSON) != "" {
		parsedData, err := report.ParseDataChecksJSON(dataJSON)
		if err != nil {
			dataCases = append(dataCases, report.CaseResult{
				ID:      "data-checks-parse",
				Name:    "Parse data checks JSON",
				Source:  report.SourceData,
				Area:    report.SourceData,
				Project: report.SourceData,
				Status:  report.StatusFail,
				Error:   err.Error(),
			})
		} else {
			dataCases = append(dataCases, parsedData...)
		}
	}
	if !skipData && mode != "merge" && shouldRunDataForArea(area) {
		dataCases = append(dataCases, checkSeededPersonaCatalog(usersFile))
	}
	dataUnsharded = len(dataCases)
	if parsedShard.Total > 0 && len(dataCases) > 0 {
		var shardedData []report.CaseResult
		for i, c := range dataCases {
			if (i % parsedShard.Total) == (parsedShard.Current - 1) {
				shardedData = append(shardedData, c)
			}
		}
		dataCases = shardedData
	}

	// 4. Merge and evaluate empty-selection rules (distinguishing valid empty shards
	// from mistyped/empty AREA filters).
	pwUnsharded := playwrightUnshardedTotal
	if pwUnsharded < 0 {
		pwUnsharded = len(pwCases)
	}
	unshardedTotal := pwUnsharded + apiUnsharded + dataUnsharded

	rep := report.Merge(report.Metadata{
		Env:         env,
		BaseURL:     baseURL,
		Area:        area,
		Shard:       shard,
		Version:     buildinfo.FullVersion(),
		Commit:      buildinfo.ShortHash(),
		GeneratedAt: time.Now().UTC(),
	}, pwCases, apiCases, dataCases)

	emptyValidShard := rep.Summary.Total == 0 && parsedShard.Total > 0 && unshardedTotal > 0
	if rep.Summary.Total == 0 && !allowEmpty && !emptyValidShard {
		rep.Passed = false
	}

	jsonPath, htmlPath, err := report.WriteAll(outDir, rep)
	if err != nil {
		_, _ = fmt.Fprintf(stderr, "%s: failed to write verification reports: %v\n", serviceName, err)
		return 1
	}

	outcome := "pass"
	if !rep.Passed {
		outcome = "fail"
	}
	logger.Info("con.con_verify_harness",
		"outcome", outcome,
		"mode", mode,
		"env", env,
		"area", area,
		"shard", shard,
		"unsharded_total", unshardedTotal,
		"total", rep.Summary.Total,
		"passed", rep.Summary.Passed,
		"failed", rep.Summary.Failed,
		"skipped", rep.Summary.Skipped,
		"report_json", jsonPath,
		"report_html", htmlPath,
	)

	if emptyValidShard {
		_, _ = fmt.Fprintf(stdout, "Verification PASS: shard %s received 0 of %d unsharded cases (0 failed)\n", shard, unshardedTotal)
	} else {
		_, _ = fmt.Fprintf(stdout, "Verification %s: %d passed, %d failed, %d skipped (total %d)\n",
			strings.ToUpper(outcome),
			rep.Summary.Passed,
			rep.Summary.Failed,
			rep.Summary.Skipped,
			rep.Summary.Total,
		)
	}
	_, _ = fmt.Fprintf(stdout, "Reports: %s | %s\n", jsonPath, htmlPath)

	if !rep.Passed {
		if rep.Summary.Total == 0 {
			if strings.TrimSpace(area) != "" {
				_, _ = fmt.Fprintf(stderr, "FAIL: 0 verification cases matched AREA=%q\n", area)
			} else {
				_, _ = fmt.Fprintln(stderr, "FAIL: 0 verification cases executed")
			}
		}
		for _, c := range rep.Cases {
			if c.Status != report.StatusFail {
				continue
			}
			persona := c.Persona
			if persona == "" {
				persona = "anonymous"
			}
			shot := c.ScreenshotPath
			if shot == "" {
				shot = "none"
			}
			_, _ = fmt.Fprintf(stderr, "FAIL case=%s name=%q persona=%s url=%s screenshot=%s error=%s\n",
				c.ID, c.Name, persona, c.URL, shot, c.Error)
		}
		return 1
	}
	return 0
}

func checkSeededPersonaCatalog(usersFile string) report.CaseResult {
	start := time.Now()
	res := report.CaseResult{
		ID:      "data-seeded-personas-catalog",
		Name:    "Seeded IdP persona catalog (11 personas across acme, globex, platform)",
		Source:  report.SourceData,
		Area:    report.SourceData,
		Project: report.SourceData,
		URL:     usersFile,
	}

	dir, err := idp.LoadUsersFile(usersFile)
	res.DurationMS = time.Since(start).Milliseconds()
	if err != nil {
		res.Status = report.StatusFail
		res.Error = fmt.Sprintf("load %s: %v", usersFile, err)
		return res
	}

	seeded := 0
	for _, u := range dir.Users {
		if u.EmailVerified && len(u.Groups) > 0 && len(u.Accounts) <= 1 {
			seeded++
		}
	}
	if seeded < 11 {
		res.Status = report.StatusFail
		res.Error = fmt.Sprintf("expected at least 11 active seeded personas in %s, found %d", usersFile, seeded)
		return res
	}
	res.Status = report.StatusPass
	return res
}

func shouldRunAPIForArea(area string) bool {
	switch strings.ToLower(strings.TrimSpace(area)) {
	case "web", "flutter", "data":
		return false
	default:
		return true
	}
}

func shouldRunDataForArea(area string) bool {
	switch strings.ToLower(strings.TrimSpace(area)) {
	case "", "all", "data":
		return true
	default:
		return false
	}
}

func hasFailure(cases []report.CaseResult) bool {
	for _, c := range cases {
		if c.Status == report.StatusFail {
			return true
		}
	}
	return false
}

func defaultEnv() string {
	if v := strings.TrimSpace(os.Getenv("HUGO_ENV")); v != "" {
		return strings.ToLower(v)
	}
	return "local"
}

func defaultBaseURL() string {
	if v := strings.TrimSpace(os.Getenv("HUGO_BASE_URL")); v != "" {
		return strings.TrimRight(v, "/")
	}
	return api.DefaultBaseURL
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
		"trace_id", "",
		"span_id", "",
	)
}
