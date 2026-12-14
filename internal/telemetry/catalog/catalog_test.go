package catalog_test

import (
	"bufio"
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/hugo-ai/hugo/internal/telemetry"
)

type specRow struct {
	Name       string
	Kind       telemetry.InstrumentKind
	Unit       string
	Attributes []string
	Feeds      string
}

var parenValuesRe = regexp.MustCompile(`\([^)]*\)`)

func repoRoot(t *testing.T) string {
	t.Helper()
	wd, err := os.Getwd()
	if err != nil {
		t.Fatalf("getwd: %v", err)
	}
	root := filepath.Clean(filepath.Join(wd, "..", "..", ".."))
	required := []string{
		"VERSION",
		filepath.Join("docs", "spec", "OBSERVABILITY.md"),
		filepath.Join("internal", "telemetry", "instruments.go"),
		filepath.Join("deploy", "terraform", "modules", "observability", "main.tf"),
		filepath.Join("deploy", "terraform", "modules", "observability", "dashboards.tf"),
		filepath.Join("scripts", "lint", "telemetry.sh"),
	}
	for _, rel := range required {
		if _, err := os.Stat(filepath.Join(root, rel)); err != nil {
			t.Fatalf("expected %s at repo root %s: %v", rel, root, err)
		}
	}
	return root
}

func parseObservabilityCatalog(mdContent string) ([]specRow, error) {
	var rows []specRow
	seen := make(map[string]struct{})
	inCatalog := false

	scanner := bufio.NewScanner(strings.NewReader(mdContent))
	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if strings.HasPrefix(line, "## ") {
			if inCatalog {
				break
			}
			if strings.EqualFold(line, "## instrument catalog") {
				inCatalog = true
			}
			continue
		}
		if !inCatalog || !strings.HasPrefix(line, "|") {
			continue
		}
		trimmed := strings.Trim(line, "|")
		cells := strings.Split(trimmed, "|")
		if len(cells) < 5 {
			continue
		}
		nameCell := strings.TrimSpace(cells[0])
		kindCell := strings.TrimSpace(cells[1])
		unitCell := strings.TrimSpace(cells[2])
		attrsCell := strings.TrimSpace(cells[3])
		feedsCell := strings.TrimSpace(cells[4])

		if strings.EqualFold(nameCell, "name") || strings.Trim(nameCell, "-: ") == "" {
			continue
		}

		name := strings.TrimSpace(strings.Trim(nameCell, "`"))
		kind := telemetry.InstrumentKind(strings.ToLower(strings.TrimSpace(strings.Trim(kindCell, "`"))))
		unit := strings.TrimSpace(strings.Trim(unitCell, "`"))

		if name == "" {
			return nil, fmt.Errorf("empty instrument name in row %q", line)
		}
		switch kind {
		case telemetry.KindCounter, telemetry.KindUpDownCounter, telemetry.KindHistogram, telemetry.KindGauge:
		default:
			return nil, fmt.Errorf("invalid instrument kind %q for %q", kind, name)
		}
		if unit == "" {
			return nil, fmt.Errorf("empty unit for %q", name)
		}
		if _, dup := seen[name]; dup {
			return nil, fmt.Errorf("duplicate instrument %q in OBSERVABILITY.md", name)
		}
		seen[name] = struct{}{}

		var attrs []string
		if attrsCell != "" && attrsCell != "—" && attrsCell != "-" && !strings.EqualFold(attrsCell, "none") {
			cleaned := parenValuesRe.ReplaceAllString(attrsCell, "")
			for _, tok := range strings.Split(cleaned, ",") {
				key := strings.TrimSpace(strings.Trim(tok, "`"))
				if key != "" && key != "—" && key != "-" {
					attrs = append(attrs, key)
				}
			}
		}

		rows = append(rows, specRow{
			Name:       name,
			Kind:       kind,
			Unit:       unit,
			Attributes: attrs,
			Feeds:      feedsCell,
		})
	}
	if err := scanner.Err(); err != nil {
		return nil, err
	}
	if len(rows) == 0 {
		return nil, fmt.Errorf("no instruments parsed from ## Instrument catalog")
	}
	return rows, nil
}

func compareCatalog(spec []specRow, code []telemetry.InstrumentSpec) []string {
	var diffs []string
	specByName := make(map[string]specRow, len(spec))
	for _, r := range spec {
		specByName[r.Name] = r
	}
	codeByName := make(map[string]telemetry.InstrumentSpec, len(code))
	for _, c := range code {
		if _, dup := codeByName[c.Name]; dup {
			diffs = append(diffs, fmt.Sprintf("duplicate instrument %q in instruments.go", c.Name))
			continue
		}
		codeByName[c.Name] = c
	}

	for _, r := range spec {
		c, ok := codeByName[r.Name]
		if !ok {
			diffs = append(diffs, fmt.Sprintf("instrument %q defined in OBSERVABILITY.md is missing from instruments.go", r.Name))
			continue
		}
		if c.Kind != r.Kind {
			diffs = append(diffs, fmt.Sprintf("instrument %q kind mismatch: instruments.go=%q OBSERVABILITY.md=%q", r.Name, c.Kind, r.Kind))
		}
		if c.Unit != r.Unit {
			diffs = append(diffs, fmt.Sprintf("instrument %q unit mismatch: instruments.go=%q OBSERVABILITY.md=%q", r.Name, c.Unit, r.Unit))
		}
		specAttrs := append([]string(nil), r.Attributes...)
		codeAttrs := append([]string(nil), c.Attributes...)
		slices.Sort(specAttrs)
		slices.Sort(codeAttrs)
		if !slices.Equal(specAttrs, codeAttrs) {
			diffs = append(diffs, fmt.Sprintf("instrument %q attributes mismatch: instruments.go=%v OBSERVABILITY.md=%v", r.Name, codeAttrs, specAttrs))
		}
		for _, attr := range c.Attributes {
			if telemetry.IsForbiddenMetricAttrKey(attr) {
				diffs = append(diffs, fmt.Sprintf("instrument %q declares forbidden ID attribute %q", r.Name, attr))
			}
		}
	}

	for _, c := range code {
		if _, ok := specByName[c.Name]; !ok {
			diffs = append(diffs, fmt.Sprintf("instrument %q defined in instruments.go is missing from OBSERVABILITY.md", c.Name))
		}
	}

	return diffs
}

func extractMetricConstsFromInstrumentsGo(path string) (map[string]string, error) {
	fset := token.NewFileSet()
	file, err := parser.ParseFile(fset, path, nil, 0)
	if err != nil {
		return nil, err
	}
	consts := make(map[string]string)
	for _, decl := range file.Decls {
		gd, ok := decl.(*ast.GenDecl)
		if !ok || gd.Tok != token.CONST {
			continue
		}
		for _, spec := range gd.Specs {
			vs, ok := spec.(*ast.ValueSpec)
			if !ok {
				continue
			}
			for i, name := range vs.Names {
				if !strings.HasPrefix(name.Name, "Metric") || i >= len(vs.Values) {
					continue
				}
				lit, ok := vs.Values[i].(*ast.BasicLit)
				if !ok || lit.Kind != token.STRING {
					continue
				}
				val, err := strconv.Unquote(lit.Value)
				if err != nil {
					return nil, err
				}
				consts[name.Name] = val
			}
		}
	}
	return consts, nil
}

func expectedGMPPromQLName(r specRow) string {
	base := strings.ReplaceAll(r.Name, ".", "_")
	switch r.Kind {
	case telemetry.KindCounter:
		if r.Unit == "s" && !strings.HasSuffix(base, "_seconds") {
			return base + "_seconds_total"
		}
		return base + "_total"
	case telemetry.KindUpDownCounter:
		return base
	case telemetry.KindGauge:
		if r.Unit == "s" && !strings.HasSuffix(base, "_seconds") {
			return base + "_seconds"
		}
		return base
	case telemetry.KindHistogram:
		switch r.Unit {
		case "ms":
			if !strings.HasSuffix(base, "_milliseconds") {
				return base + "_milliseconds_bucket"
			}
			return base + "_bucket"
		case "s":
			if !strings.HasSuffix(base, "_seconds") {
				return base + "_seconds_bucket"
			}
			return base + "_bucket"
		default:
			return base + "_bucket"
		}
	default:
		return base
	}
}

func TestAC1_CatalogMatchesObservabilitySpecAndDashboards(t *testing.T) {
	root := repoRoot(t)
	specBytes, err := os.ReadFile(filepath.Join(root, "docs", "spec", "OBSERVABILITY.md"))
	if err != nil {
		t.Fatalf("read OBSERVABILITY.md: %v", err)
	}
	specRows, err := parseObservabilityCatalog(string(specBytes))
	if err != nil {
		t.Fatalf("parse OBSERVABILITY.md catalog: %v", err)
	}
	if len(specRows) < 25 {
		t.Fatalf("expected at least 25 instruments in OBSERVABILITY.md, got %d", len(specRows))
	}

	codeCatalog := telemetry.Catalog()
	if diffs := compareCatalog(specRows, codeCatalog); len(diffs) > 0 {
		t.Fatalf("catalog drift between docs/spec/OBSERVABILITY.md and internal/telemetry/instruments.go:\n- %s", strings.Join(diffs, "\n- "))
	}

	// Verify Metric* constants in instruments.go match OBSERVABILITY.md 1:1.
	consts, err := extractMetricConstsFromInstrumentsGo(filepath.Join(root, "internal", "telemetry", "instruments.go"))
	if err != nil {
		t.Fatalf("parse instruments.go constants: %v", err)
	}
	specSet := make(map[string]specRow, len(specRows))
	for _, r := range specRows {
		specSet[r.Name] = r
	}
	constValues := make(map[string]string, len(consts))
	for cname, val := range consts {
		if _, ok := specSet[val]; !ok {
			t.Errorf("instruments.go constant %s=%q is not defined in OBSERVABILITY.md", cname, val)
		}
		constValues[val] = cname
	}
	for _, r := range specRows {
		if _, ok := constValues[r.Name]; !ok {
			t.Errorf("OBSERVABILITY.md instrument %q has no Metric* constant in instruments.go", r.Name)
		}
	}

	t.Run("detects_name_kind_unit_and_attribute_mismatches", func(t *testing.T) {
		// Mutated name
		mutName := telemetry.Catalog()
		mutName[0].Name = "hugo.http.server.latency"
		if diffs := compareCatalog(specRows, mutName); len(diffs) < 2 {
			t.Errorf("expected missing+extra diffs on name mismatch, got: %v", diffs)
		}

		// Mutated kind
		mutKind := telemetry.Catalog()
		mutKind[0].Kind = telemetry.KindCounter
		if diffs := compareCatalog(specRows, mutKind); len(diffs) == 0 || !strings.Contains(diffs[0], "kind mismatch") {
			t.Errorf("expected kind mismatch error, got: %v", diffs)
		}

		// Mutated unit
		mutUnit := telemetry.Catalog()
		mutUnit[0].Unit = "s"
		if diffs := compareCatalog(specRows, mutUnit); len(diffs) == 0 || !strings.Contains(diffs[0], "unit mismatch") {
			t.Errorf("expected unit mismatch error, got: %v", diffs)
		}

		// Missing entry
		if diffs := compareCatalog(specRows, codeCatalog[1:]); len(diffs) == 0 || !strings.Contains(diffs[0], "missing from instruments.go") {
			t.Errorf("expected missing instrument error, got: %v", diffs)
		}
	})

	t.Run("dashboards_built_from_catalog", func(t *testing.T) {
		mainTFBytes, err := os.ReadFile(filepath.Join(root, "deploy", "terraform", "modules", "observability", "main.tf"))
		if err != nil {
			t.Fatalf("read observability/main.tf: %v", err)
		}
		dashTFBytes, err := os.ReadFile(filepath.Join(root, "deploy", "terraform", "modules", "observability", "dashboards.tf"))
		if err != nil {
			t.Fatalf("read observability/dashboards.tf: %v", err)
		}
		mainTF := string(mainTFBytes)
		dashTF := string(dashTFBytes)

		if !strings.Contains(mainTF, `resource "google_monitoring_dashboard" "hugo_overview"`) {
			t.Errorf("observability/main.tf missing google_monitoring_dashboard.hugo_overview")
		}
		for _, res := range []string{
			`resource "google_monitoring_dashboard" "hugo_tunnel"`,
			`resource "google_monitoring_dashboard" "hugo_inference"`,
		} {
			if !strings.Contains(dashTF, res) {
				t.Errorf("observability/dashboards.tf missing %s", res)
			}
		}

		// Verify strict Dashboard v1 schema markers (timeSeriesQuery.prometheusQuery, no threshold direction).
		if !strings.Contains(dashTF, "timeSeriesQuery = {") {
			t.Errorf("observability/dashboards.tf must wrap PromQL inside timeSeriesQuery = { prometheusQuery = ... }")
		}
		if strings.Contains(dashTF, `direction = "BELOW"`) || strings.Contains(dashTF, `direction = "ABOVE"`) {
			t.Errorf("observability/dashboards.tf must not set Scorecard-only threshold direction on XyChart")
		}

		// Verify every catalog instrument for overview, tunnel, and inference appears with its exact GMP PromQL name.
		dashboardMetrics := map[string]struct {
			tfText  string
			tfLabel string
			metrics []string
		}{
			"hugo-overview": {
				tfText:  mainTF,
				tfLabel: "main.tf",
				metrics: []string{
					"hugo.fleet.version_match",
					"hugo.http.server.duration",
					"hugo.runs",
					"hugo.run.duration",
					"hugo.tool.calls",
					"hugo.events.connections",
				},
			},
			"hugo-tunnel": {
				tfText:  dashTF,
				tfLabel: "dashboards.tf",
				metrics: []string{
					"hugo.tunnel.sessions",
					"hugo.tunnel.reconnects",
					"hugo.tunnel.forward.latency",
				},
			},
			"hugo-inference": {
				tfText:  dashTF,
				tfLabel: "dashboards.tf",
				metrics: []string{
					"hugo.inference.tokens",
					"hugo.inference.cost_micros",
				},
			},
		}

		for dashName, cfg := range dashboardMetrics {
			if !strings.Contains(cfg.tfText, dashName) {
				t.Errorf("%s missing dashboard display name %q", cfg.tfLabel, dashName)
			}
			for _, metricName := range cfg.metrics {
				row, ok := specSet[metricName]
				if !ok {
					t.Fatalf("expected catalog instrument %q not found in OBSERVABILITY.md", metricName)
				}
				gmpName := expectedGMPPromQLName(row)
				if !strings.Contains(cfg.tfText, gmpName) {
					t.Errorf("dashboard %q (%s) missing catalog GMP PromQL metric %q (from %s %s/%s)",
						dashName, cfg.tfLabel, gmpName, row.Name, row.Kind, row.Unit)
				}
			}
		}
	})
}

func TestAC2_TelemetryLintRejectsVendorImportsAndMetricsHandler(t *testing.T) {
	root := repoRoot(t)
	lintScript := filepath.Join(root, "scripts", "lint", "telemetry.sh")

	runLint := func(dir string) (int, string) {
		cmd := exec.Command("bash", lintScript, "--root", dir)
		out, err := cmd.CombinedOutput()
		if err == nil {
			return 0, string(out)
		}
		if exitErr, ok := err.(*exec.ExitError); ok {
			return exitErr.ExitCode(), string(out)
		}
		t.Fatalf("failed to run telemetry.sh: %v\n%s", err, out)
		return -1, string(out)
	}

	cases := []struct {
		name        string
		files       map[string]string
		wantExit    int
		wantContain []string
	}{
		{
			name: "datadog_dd_trace_import_fails_naming_file_and_import",
			files: map[string]string{
				"internal/bad/tracer.go": `package bad

import (
	"context"
	dd "gopkg.in/DataDog/dd-trace-go.v1/ddtrace/tracer"
)

func f(ctx context.Context) { _ = ctx; _ = dd.StartSpan }
`,
			},
			wantExit: 1,
			wantContain: []string{
				"internal/bad/tracer.go",
				"gopkg.in/DataDog/dd-trace-go.v1/ddtrace/tracer",
			},
		},
		{
			name: "prometheus_client_and_promhttp_imports_fail_naming_file_and_imports",
			files: map[string]string{
				"cmd/bad/main.go": `package main

import (
	"net/http"
	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/promhttp"
)

func main() {
	_ = prometheus.NewRegistry()
	http.Handle("/metrics", promhttp.Handler())
}
`,
			},
			wantExit: 1,
			wantContain: []string{
				"cmd/bad/main.go",
				"github.com/prometheus/client_golang/prometheus",
				"github.com/prometheus/client_golang/prometheus/promhttp",
				"/metrics",
			},
		},
		{
			name: "statsd_single_line_import_fails",
			files: map[string]string{
				"pkg/metric/statsd.go": `package metric

import "github.com/cactus/go-statsd-client/v5/statsd"

var _ = statsd.NewClient
`,
			},
			wantExit: 1,
			wantContain: []string{
				"pkg/metric/statsd.go",
				"github.com/cactus/go-statsd-client/v5/statsd",
			},
		},
		{
			name: "metrics_http_handler_without_vendor_import_fails",
			files: map[string]string{
				"internal/api/router.go": `package api

import "net/http"

func register(mux *http.ServeMux) {
	mux.HandleFunc("/metrics", func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
	})
}
`,
			},
			wantExit: 1,
			wantContain: []string{
				"internal/api/router.go",
				"/metrics",
			},
		},
		{
			name: "go_mod_vendor_telemetry_dependency_fails",
			files: map[string]string{
				"go.mod": `module example.com/bad

go 1.26.12

require (
	github.com/prometheus/client_golang v1.20.0
)
`,
			},
			wantExit: 1,
			wantContain: []string{
				"go.mod",
				"github.com/prometheus/client_golang",
			},
		},
		{
			name: "clean_otel_only_repo_with_test_string_literals_passes",
			files: map[string]string{
				"go.mod": `module example.com/good

go 1.26.12

require (
	go.opentelemetry.io/otel v1.35.0
)
`,
				"internal/good/otel.go": `package good

import "go.opentelemetry.io/otel"

// Mentioning datadog or /metrics in comments is not a violation.
func Tracer() any { return otel.Tracer("good") }
`,
				"internal/good/otel_test.go": `package good

import "testing"

func TestStrings(t *testing.T) {
	_ = []string{"datadog", "promhttp", "statsd", "/metrics"}
}
`,
			},
			wantExit: 0,
			wantContain: []string{
				"[lint/telemetry] OK",
			},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			tmp := t.TempDir()
			for rel, content := range tc.files {
				full := filepath.Join(tmp, rel)
				if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
					t.Fatalf("mkdir %s: %v", full, err)
				}
				if err := os.WriteFile(full, []byte(content), 0o644); err != nil {
					t.Fatalf("write %s: %v", full, err)
				}
			}

			code, out := runLint(tmp)
			if code != tc.wantExit {
				t.Fatalf("telemetry.sh exit code = %d, want %d\noutput:\n%s", code, tc.wantExit, out)
			}
			for _, needle := range tc.wantContain {
				if !strings.Contains(out, needle) {
					t.Errorf("telemetry.sh output missing %q:\n%s", needle, out)
				}
			}
		})
	}
}

func TestAC3_TelemetryLintPassesCleanRepoCheckout(t *testing.T) {
	root := repoRoot(t)
	cmd := exec.Command("bash", filepath.Join(root, "scripts", "lint", "telemetry.sh"))
	cmd.Dir = root
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("scripts/lint/telemetry.sh failed on clean repo checkout: %v\n%s", err, out)
	}
	if !strings.Contains(string(out), "[lint/telemetry] OK") {
		t.Errorf("unexpected telemetry.sh output:\n%s", out)
	}
}
