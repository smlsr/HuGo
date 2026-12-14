package telemetry

import (
	"encoding/json"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"testing"
)

type observabilitySpecRow struct {
	Name string
	Kind string
	Unit string
}

func repoRootForDashboardTests(t *testing.T) string {
	t.Helper()
	_, file, _, ok := runtime.Caller(0)
	if !ok {
		t.Fatal("runtime.Caller failed")
	}
	return filepath.Clean(filepath.Join(filepath.Dir(file), "..", ".."))
}

func parseObservabilityCatalog(t *testing.T, root string) map[string]observabilitySpecRow {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join(root, "docs", "spec", "OBSERVABILITY.md"))
	if err != nil {
		t.Fatalf("read OBSERVABILITY.md: %v", err)
	}
	rowRe := regexp.MustCompile("^\\|\\s*`(hugo\\.[a-z0-9._]+)`\\s*\\|\\s*([^|]+?)\\s*\\|\\s*([^|]+?)\\s*\\|")
	out := make(map[string]observabilitySpecRow)
	for _, line := range strings.Split(string(raw), "\n") {
		m := rowRe.FindStringSubmatch(line)
		if m == nil {
			continue
		}
		name := strings.TrimSpace(m[1])
		kind := strings.ToLower(strings.TrimSpace(strings.Trim(m[2], "`")))
		unit := strings.TrimSpace(strings.Trim(m[3], "`"))
		out[name] = observabilitySpecRow{Name: name, Kind: kind, Unit: unit}
	}
	if len(out) == 0 {
		t.Fatal("parsed 0 metric rows from docs/spec/OBSERVABILITY.md")
	}
	return out
}

// expectedPrometheusNames computes the standard OTel-to-Prometheus metric names
// (with unit & type suffixes) for a cataloged instrument from OBSERVABILITY.md.
func expectedPrometheusNames(row observabilitySpecRow) []string {
	base := strings.ReplaceAll(row.Name, ".", "_")
	unitSuffix := ""
	switch row.Unit {
	case "ms":
		if !strings.HasSuffix(base, "_milliseconds") {
			unitSuffix = "_milliseconds"
		}
	case "s":
		if !strings.HasSuffix(base, "_seconds") {
			unitSuffix = "_seconds"
		}
	case "bytes":
		if !strings.HasSuffix(base, "_bytes") {
			unitSuffix = "_bytes"
		}
	}
	withUnit := base + unitSuffix
	switch row.Kind {
	case "counter":
		return []string{withUnit + "_total"}
	case "histogram":
		return []string{withUnit + "_bucket", withUnit + "_sum", withUnit + "_count"}
	default:
		// gauge, updowncounter
		return []string{withUnit}
	}
}

func TestCR038_AC6_DashboardsContractMatchesObservabilitySpec(t *testing.T) {
	root := repoRootForDashboardTests(t)
	specCatalog := parseObservabilityCatalog(t, root)

	// Verify OBSERVABILITY.md and Go telemetry.Catalog() are in lockstep.
	goCatalog := make(map[string]InstrumentSpec)
	for _, spec := range Catalog() {
		goCatalog[spec.Name] = spec
		if _, ok := specCatalog[spec.Name]; !ok {
			t.Errorf("Go catalog metric %q missing from docs/spec/OBSERVABILITY.md", spec.Name)
		}
	}
	for name := range specCatalog {
		if _, ok := goCatalog[name]; !ok {
			t.Errorf("OBSERVABILITY.md metric %q missing from internal/telemetry.Catalog()", name)
		}
	}

	// Build allowed Prometheus-normalized names from OBSERVABILITY.md.
	allowedPromNames := make(map[string]string)
	for name, row := range specCatalog {
		for _, promName := range expectedPrometheusNames(row) {
			allowedPromNames[promName] = name
		}
	}

	expectedBoards := []string{
		"hugo-api-sla-overview.json",
		"hugo-ai-models-tokens-usage.json",
		"hugo-runtime-usage-debugging.json",
	}

	// Verify dashboards/README.md exists and references all 6 boards.
	readmeBytes, err := os.ReadFile(filepath.Join(root, "dashboards", "README.md"))
	if err != nil {
		t.Fatalf("read dashboards/README.md: %v", err)
	}
	readmeText := string(readmeBytes)
	for _, b := range expectedBoards {
		if !strings.Contains(readmeText, "datadog/"+b) {
			t.Errorf("dashboards/README.md missing reference to datadog/%s", b)
		}
		if !strings.Contains(readmeText, "grafana/"+b) {
			t.Errorf("dashboards/README.md missing reference to grafana/%s", b)
		}
	}

	ddMetricRe := regexp.MustCompile(`\bhugo\.[a-z0-9_]+(?:\.[a-z0-9_]+)+\b`)
	promMetricRe := regexp.MustCompile(`\bhugo_[a-z0-9_]+\b`)
	forbiddenAttrRe := regexp.MustCompile(`\b(account_id|user_id|org_id|bot_id|run_id|task_id|device_id|key_id|email|user_email)\b`)

	// Validate Datadog dashboards.
	type ddTemplateVar struct {
		Name   string `json:"name"`
		Prefix string `json:"prefix"`
	}
	type ddWidget struct {
		ID         int64          `json:"id"`
		Definition map[string]any `json:"definition"`
	}
	type ddBoard struct {
		Title             string          `json:"title"`
		Description       string          `json:"description"`
		LayoutType        string          `json:"layout_type"`
		Tags              []string        `json:"tags"`
		TemplateVariables []ddTemplateVar `json:"template_variables"`
		Widgets           []ddWidget      `json:"widgets"`
	}

	ddValidComparator := map[string]bool{"=": true, ">": true, ">=": true, "<": true, "<=": true}
	ddTagRe := regexp.MustCompile(`^team:[a-z0-9][a-z0-9._-]*$`)
	ddMixedCommaInRe := regexp.MustCompile(`\{[^}]*,[^}]*\bIN\s*\(`)

	requiredDDVars := []string{"env", "service", "api_category", "provider", "model", "inference_tier"}
	for _, fname := range expectedBoards {
		path := filepath.Join(root, "dashboards", "datadog", fname)
		raw, err := os.ReadFile(path)
		if err != nil {
			t.Fatalf("read %s: %v", path, err)
		}
		var board ddBoard
		if err := json.Unmarshal(raw, &board); err != nil {
			t.Fatalf("parse Datadog JSON %s: %v", fname, err)
		}
		if strings.TrimSpace(board.Title) == "" || strings.TrimSpace(board.Description) == "" {
			t.Errorf("Datadog board %s missing title or description", fname)
		}
		if board.LayoutType != "ordered" && board.LayoutType != "free" {
			t.Errorf("Datadog board %s invalid layout_type=%q", fname, board.LayoutType)
		}
		for _, tag := range board.Tags {
			if !ddTagRe.MatchString(tag) {
				t.Errorf("Datadog board %s invalid tag %q (Datadog API v1 requires team:<slug>)", fname, tag)
			}
		}
		if len(board.Widgets) < 8 {
			t.Errorf("Datadog board %s has only %d widgets, want >= 8", fname, len(board.Widgets))
		}

		vars := make(map[string]bool)
		for _, tv := range board.TemplateVariables {
			vars[tv.Name] = true
			if IsForbiddenMetricAttrKey(tv.Name) || IsForbiddenMetricAttrKey(tv.Prefix) {
				t.Errorf("Datadog board %s uses forbidden template variable %q/%q", fname, tv.Name, tv.Prefix)
			}
		}
		for _, req := range requiredDDVars {
			if !vars[req] {
				t.Errorf("Datadog board %s missing template variable %q", fname, req)
			}
		}

		var ddQueryCount int
		for _, w := range board.Widgets {
			if w.ID <= 0 {
				t.Errorf("Datadog board %s widget has invalid id=%d", fname, w.ID)
			}
			wType, _ := w.Definition["type"].(string)
			if wType == "" {
				t.Errorf("Datadog board %s widget %d missing definition.type", fname, w.ID)
			}
			if wType == "note" {
				continue
			}
			reqs, ok := w.Definition["requests"].([]any)
			if !ok || len(reqs) == 0 {
				t.Errorf("Datadog board %s widget %d (%s) has no requests", fname, w.ID, wType)
				continue
			}
			reqJSON, _ := json.Marshal(reqs)
			reqStr := string(reqJSON)
			if ddMixedCommaInRe.MatchString(reqStr) {
				t.Errorf("Datadog board %s widget %d mixes comma filters with IN (...) in query", fname, w.ID)
			}
			for _, reqRaw := range reqs {
				reqMap, _ := reqRaw.(map[string]any)
				formulas, _ := reqMap["formulas"].([]any)
				for _, fRaw := range formulas {
					fMap, _ := fRaw.(map[string]any)
					cfs, _ := fMap["conditional_formats"].([]any)
					for _, cfRaw := range cfs {
						cfMap, _ := cfRaw.(map[string]any)
						comp, _ := cfMap["comparator"].(string)
						if !ddValidComparator[comp] {
							t.Errorf("Datadog board %s widget %d has invalid comparator %q", fname, w.ID, comp)
						}
					}
				}
			}
			if bad := forbiddenAttrRe.FindString(reqStr); bad != "" {
				t.Errorf("Datadog board %s widget %d references forbidden attribute %q", fname, w.ID, bad)
			}
			matches := ddMetricRe.FindAllString(reqStr, -1)
			if len(matches) == 0 {
				t.Errorf("Datadog board %s widget %d references no hugo.* metrics", fname, w.ID)
			}
			for _, mName := range matches {
				ddQueryCount++
				if _, ok := specCatalog[mName]; !ok {
					t.Errorf("Datadog board %s widget %d references uncataloged metric %q (not in OBSERVABILITY.md)", fname, w.ID, mName)
				}
			}
		}
		if ddQueryCount == 0 {
			t.Errorf("Datadog board %s had 0 metric references", fname)
		}
	}

	// Validate Grafana dashboards (v38+).
	type gfTarget struct {
		RefID string `json:"refId"`
		Expr  string `json:"expr"`
	}
	type gfGridPos struct {
		X int `json:"x"`
		Y int `json:"y"`
		W int `json:"w"`
		H int `json:"h"`
	}
	type gfPanel struct {
		ID      int        `json:"id"`
		Type    string     `json:"type"`
		Title   string     `json:"title"`
		GridPos gfGridPos  `json:"gridPos"`
		Targets []gfTarget `json:"targets"`
	}
	type gfTemplateVar struct {
		Name  string `json:"name"`
		Type  string `json:"type"`
		Query any    `json:"query"`
	}
	type gfBoard struct {
		UID           string `json:"uid"`
		Title         string `json:"title"`
		Description   string `json:"description"`
		SchemaVersion int    `json:"schemaVersion"`
		Templating    struct {
			List []gfTemplateVar `json:"list"`
		} `json:"templating"`
		Panels []gfPanel `json:"panels"`
	}

	requiredGFVars := []string{"datasource", "env", "service", "api_category", "provider", "model", "inference_tier"}
	for _, fname := range expectedBoards {
		path := filepath.Join(root, "dashboards", "grafana", fname)
		raw, err := os.ReadFile(path)
		if err != nil {
			t.Fatalf("read %s: %v", path, err)
		}
		var board gfBoard
		if err := json.Unmarshal(raw, &board); err != nil {
			t.Fatalf("parse Grafana JSON %s: %v", fname, err)
		}
		if board.SchemaVersion < 38 {
			t.Errorf("Grafana board %s schemaVersion=%d, want >= 38", fname, board.SchemaVersion)
		}
		if strings.TrimSpace(board.UID) == "" || strings.TrimSpace(board.Title) == "" {
			t.Errorf("Grafana board %s missing uid or title", fname)
		}
		if len(board.Panels) < 8 {
			t.Errorf("Grafana board %s has only %d panels, want >= 8", fname, len(board.Panels))
		}

		vars := make(map[string]bool)
		for _, tv := range board.Templating.List {
			vars[tv.Name] = true
			if IsForbiddenMetricAttrKey(tv.Name) {
				t.Errorf("Grafana board %s uses forbidden template variable %q", fname, tv.Name)
			}
			qBytes, _ := json.Marshal(tv.Query)
			qStr := string(qBytes)
			if bad := forbiddenAttrRe.FindString(qStr); bad != "" {
				t.Errorf("Grafana board %s template var %q references forbidden attribute %q", fname, tv.Name, bad)
			}
			for _, mName := range promMetricRe.FindAllString(qStr, -1) {
				if _, ok := allowedPromNames[mName]; !ok {
					t.Errorf("Grafana board %s template var %q references uncataloged metric %q", fname, tv.Name, mName)
				}
			}
		}
		for _, req := range requiredGFVars {
			if !vars[req] {
				t.Errorf("Grafana board %s missing template variable %q", fname, req)
			}
		}

		var gfQueryCount int
		for _, p := range board.Panels {
			if p.ID <= 0 || strings.TrimSpace(p.Type) == "" || strings.TrimSpace(p.Title) == "" {
				t.Errorf("Grafana board %s panel invalid metadata: %+v", fname, p)
			}
			if p.GridPos.W <= 0 || p.GridPos.H <= 0 {
				t.Errorf("Grafana board %s panel %d has invalid gridPos: %+v", fname, p.ID, p.GridPos)
			}
			if len(p.Targets) == 0 {
				t.Errorf("Grafana board %s panel %d (%s) has no targets", fname, p.ID, p.Title)
			}
			for _, tgt := range p.Targets {
				if strings.TrimSpace(tgt.Expr) == "" {
					t.Errorf("Grafana board %s panel %d target %q has empty expr", fname, p.ID, tgt.RefID)
				}
				if bad := forbiddenAttrRe.FindString(tgt.Expr); bad != "" {
					t.Errorf("Grafana board %s panel %d references forbidden attribute %q", fname, p.ID, bad)
				}
				matches := promMetricRe.FindAllString(tgt.Expr, -1)
				if len(matches) == 0 {
					t.Errorf("Grafana board %s panel %d expr references no hugo_* metrics: %s", fname, p.ID, tgt.Expr)
				}
				for _, mName := range matches {
					gfQueryCount++
					if _, ok := allowedPromNames[mName]; !ok {
						t.Errorf("Grafana board %s panel %d references uncataloged Prometheus metric %q (not in OBSERVABILITY.md)", fname, p.ID, mName)
					}
				}
			}
		}
		if gfQueryCount == 0 {
			t.Errorf("Grafana board %s had 0 metric references", fname)
		}
	}
}
