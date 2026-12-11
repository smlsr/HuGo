// Package report merges verification results from Playwright, the Go API
// contract runner, and data checks into deterministic JSON and HTML reports
// with screenshots (docs/spec/VERIFICATION.md).
package report

import (
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"html/template"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"time"

	"github.com/hugo-ai/hugo/internal/buildinfo"
)

const (
	// SchemaVersion identifies the report.json wire schema version.
	SchemaVersion = "1.0"

	// SourcePlaywright identifies results produced by the Playwright browser suite.
	SourcePlaywright = "playwright"
	// SourceAPI identifies results produced by the Go API contract runner.
	SourceAPI = "api"
	// SourceData identifies results produced by data-integrity checks.
	SourceData = "data"
)

// Status represents the outcome of a single verification case.
type Status string

const (
	// StatusPass indicates the verification case satisfied all assertions.
	StatusPass Status = "pass"
	// StatusFail indicates the verification case failed one or more assertions.
	StatusFail Status = "fail"
	// StatusSkip indicates the verification case was intentionally skipped.
	StatusSkip Status = "skip"
)

// CaseResult records the normalized outcome of one verification check across
// Playwright, API contract tests, or data checks.
type CaseResult struct {
	ID             string `json:"id"`
	Name           string `json:"name"`
	Source         string `json:"source"`
	Area           string `json:"area,omitempty"`
	Project        string `json:"project,omitempty"`
	Persona        string `json:"persona,omitempty"`
	Method         string `json:"method,omitempty"`
	URL            string `json:"url,omitempty"`
	Status         Status `json:"status"`
	DurationMS     int64  `json:"duration_ms"`
	ScreenshotPath string `json:"screenshot_path,omitempty"`
	Error          string `json:"error,omitempty"`
}

// Summary holds aggregate counts for a merged verification report.
type Summary struct {
	Total      int `json:"total"`
	Passed     int `json:"passed"`
	Failed     int `json:"failed"`
	Skipped    int `json:"skipped"`
	Playwright int `json:"playwright"`
	API        int `json:"api"`
	Data       int `json:"data"`
}

// Metadata describes run-level context stamped into the merged report.
type Metadata struct {
	Env         string
	BaseURL     string
	Area        string
	Shard       string
	Version     string
	Commit      string
	GeneratedAt time.Time
}

// Report is the canonical structure written to verification/report.json and
// rendered to verification/report.html.
type Report struct {
	SchemaVersion string       `json:"schema_version"`
	GeneratedAt   string       `json:"generated_at"`
	Env           string       `json:"env"`
	BaseURL       string       `json:"base_url"`
	Area          string       `json:"area,omitempty"`
	Shard         string       `json:"shard,omitempty"`
	Version       string       `json:"version"`
	Commit        string       `json:"commit"`
	Passed        bool         `json:"passed"`
	Summary       Summary      `json:"summary"`
	Cases         []CaseResult `json:"cases"`
}

// PlaywrightParseOptions configures how Playwright JSON results and screenshot
// attachments are normalized.
type PlaywrightParseOptions struct {
	// DefaultBaseURL is used as the case URL when a Playwright test did not
	// emit a `url` annotation.
	DefaultBaseURL string
	// ScreenshotDir is the destination directory (e.g. verification/screenshots)
	// where attached screenshot files are copied so the report directory is self-contained.
	ScreenshotDir string
	// ScreenshotRelPrefix is the relative path prefix written to CaseResult.ScreenshotPath
	// when screenshots are copied into ScreenshotDir (defaults to "screenshots").
	ScreenshotRelPrefix string
}

var (
	ansiPattern   = regexp.MustCompile(`\x1b\[[0-9;]*[a-zA-Z]`)
	bearerPattern = regexp.MustCompile(`(?i)\bBearer\s+[A-Za-z0-9._~+/=-]+`)
	jwtPattern    = regexp.MustCompile(`\beyJ[A-Za-z0-9_-]{8,}\.[A-Za-z0-9_-]{8,}\.[A-Za-z0-9_-]{8,}\b`)
	emailPattern  = regexp.MustCompile(`[a-zA-Z0-9._%+-]+@[a-zA-Z0-9.-]+\.[a-zA-Z]{2,}`)
	nonSlugChars  = regexp.MustCompile(`[^a-z0-9._-]+`)
)

// SanitizeError strips ANSI escape sequences and redacts bearer tokens / JWTs
// so secrets never reach verification reports.
func SanitizeError(raw string) string {
	s := ansiPattern.ReplaceAllString(raw, "")
	s = bearerPattern.ReplaceAllString(s, "Bearer [REDACTED]")
	s = jwtPattern.ReplaceAllString(s, "[REDACTED_JWT]")
	return strings.TrimSpace(s)
}

// Merge combines case slices from Playwright, API, and data checks into one
// deterministic Report stamped with buildinfo metadata.
func Merge(meta Metadata, inputs ...[]CaseResult) Report {
	generatedAt := meta.GeneratedAt
	if generatedAt.IsZero() {
		generatedAt = time.Now().UTC()
	}
	version := strings.TrimSpace(meta.Version)
	if version == "" {
		version = buildinfo.FullVersion()
	}
	commit := strings.TrimSpace(meta.Commit)
	if commit == "" {
		commit = buildinfo.ShortHash()
	}
	env := strings.TrimSpace(meta.Env)
	if env == "" {
		env = "local"
	}

	var all []CaseResult
	for _, slice := range inputs {
		for _, c := range slice {
			normalized := c
			if normalized.Error != "" {
				normalized.Error = SanitizeError(normalized.Error)
			}
			all = append(all, normalized)
		}
	}

	sort.SliceStable(all, func(i, j int) bool {
		if all[i].Source != all[j].Source {
			return sourceRank(all[i].Source) < sourceRank(all[j].Source)
		}
		if all[i].Project != all[j].Project {
			return all[i].Project < all[j].Project
		}
		if all[i].ID != all[j].ID {
			return all[i].ID < all[j].ID
		}
		return all[i].Name < all[j].Name
	})

	var summary Summary
	for _, c := range all {
		summary.Total++
		switch c.Status {
		case StatusPass:
			summary.Passed++
		case StatusFail:
			summary.Failed++
		case StatusSkip:
			summary.Skipped++
		}
		switch c.Source {
		case SourcePlaywright:
			summary.Playwright++
		case SourceAPI:
			summary.API++
		case SourceData:
			summary.Data++
		}
	}

	if all == nil {
		all = []CaseResult{}
	}

	return Report{
		SchemaVersion: SchemaVersion,
		GeneratedAt:   generatedAt.UTC().Format(time.RFC3339),
		Env:           env,
		BaseURL:       strings.TrimRight(strings.TrimSpace(meta.BaseURL), "/"),
		Area:          strings.TrimSpace(meta.Area),
		Shard:         strings.TrimSpace(meta.Shard),
		Version:       version,
		Commit:        commit,
		Passed:        summary.Failed == 0,
		Summary:       summary,
		Cases:         all,
	}
}

func sourceRank(source string) int {
	switch source {
	case SourcePlaywright:
		return 0
	case SourceAPI:
		return 1
	case SourceData:
		return 2
	default:
		return 3
	}
}

// --- Playwright JSON ingestion ---

type pwReport struct {
	Suites []pwSuite `json:"suites"`
	Errors []pwError `json:"errors"`
}

type pwSuite struct {
	Title  string    `json:"title"`
	File   string    `json:"file"`
	Suites []pwSuite `json:"suites"`
	Specs  []pwSpec  `json:"specs"`
}

type pwSpec struct {
	Title       string         `json:"title"`
	File        string         `json:"file"`
	OK          bool           `json:"ok"`
	Annotations []pwAnnotation `json:"annotations"`
	Tests       []pwTest       `json:"tests"`
}

type pwTest struct {
	ProjectName string         `json:"projectName"`
	Status      string         `json:"status"`
	Annotations []pwAnnotation `json:"annotations"`
	Results     []pwTestResult `json:"results"`
}

type pwAnnotation struct {
	Type        string `json:"type"`
	Description string `json:"description"`
}

type pwTestResult struct {
	Status      string         `json:"status"`
	Duration    int64          `json:"duration"`
	Error       *pwError       `json:"error"`
	Errors      []pwError      `json:"errors"`
	Annotations []pwAnnotation `json:"annotations"`
	Attachments []pwAttachment `json:"attachments"`
}

type pwError struct {
	Message string `json:"message"`
	Value   string `json:"value"`
}

type pwAttachment struct {
	Name        string `json:"name"`
	ContentType string `json:"contentType"`
	Path        string `json:"path"`
	Body        string `json:"body"`
}

// ParsePlaywrightJSON reads a Playwright JSON reporter file and converts every
// executed spec test (plus top-level global errors) into CaseResult entries.
func ParsePlaywrightJSON(jsonPath string, opts PlaywrightParseOptions) ([]CaseResult, error) {
	raw, err := os.ReadFile(jsonPath)
	if err != nil {
		return nil, fmt.Errorf("read playwright json %q: %w", jsonPath, err)
	}
	return ParsePlaywrightJSONBytes(raw, opts)
}

// ParsePlaywrightJSONBytes parses raw Playwright JSON reporter bytes.
func ParsePlaywrightJSONBytes(raw []byte, opts PlaywrightParseOptions) ([]CaseResult, error) {
	var parsed pwReport
	if err := json.Unmarshal(raw, &parsed); err != nil {
		return nil, fmt.Errorf("unmarshal playwright json: %w", err)
	}

	if opts.ScreenshotRelPrefix == "" {
		opts.ScreenshotRelPrefix = "screenshots"
	}

	var out []CaseResult
	for idx, topErr := range parsed.Errors {
		msg := strings.TrimSpace(topErr.Message)
		if msg == "" {
			msg = strings.TrimSpace(topErr.Value)
		}
		if msg == "" {
			msg = "playwright global error"
		}
		out = append(out, CaseResult{
			ID:     fmt.Sprintf("playwright-error-%d", idx+1),
			Name:   "Playwright global error",
			Source: SourcePlaywright,
			Area:   "web",
			URL:    strings.TrimRight(opts.DefaultBaseURL, "/"),
			Status: StatusFail,
			Error:  SanitizeError(msg),
		})
	}

	for _, suite := range parsed.Suites {
		walkPlaywrightSuite(suite, nil, opts, &out)
	}
	return out, nil
}

func walkPlaywrightSuite(suite pwSuite, titles []string, opts PlaywrightParseOptions, out *[]CaseResult) {
	nextTitles := titles
	if t := strings.TrimSpace(suite.Title); t != "" && t != suite.File {
		nextTitles = append(append([]string(nil), titles...), t)
	}

	for _, spec := range suite.Specs {
		specTitle := strings.TrimSpace(spec.Title)
		fullTitleParts := append(append([]string(nil), nextTitles...), specTitle)
		fullTitle := strings.Join(fullTitleParts, " > ")
		specFile := spec.File
		if specFile == "" {
			specFile = suite.File
		}

		for _, t := range spec.Tests {
			var finalRes *pwTestResult
			var totalDuration int64
			for i := range t.Results {
				totalDuration += t.Results[i].Duration
				finalRes = &t.Results[i]
			}

			ann := mergeAnnotations(spec.Annotations, t.Annotations, finalResultAnnotations(finalRes))
			caseID := ann["case_id"]
			if caseID == "" {
				caseID = fmt.Sprintf("%s::%s", filepath.Base(specFile), fullTitle)
			}
			if t.ProjectName != "" && !strings.HasPrefix(caseID, t.ProjectName+":") {
				caseID = t.ProjectName + ":" + caseID
			}

			persona := ann["persona"]
			if persona == "" {
				if m := emailPattern.FindString(fullTitle); m != "" {
					persona = strings.ToLower(m)
				}
			}
			caseURL := ann["url"]
			if caseURL == "" {
				caseURL = strings.TrimRight(opts.DefaultBaseURL, "/")
			}
			area := ann["area"]
			if area == "" {
				area = "web"
			}

			status := mapPlaywrightStatus(t.Status, finalRes)
			errMsg := extractPlaywrightError(t.Results)
			shotPath := extractScreenshot(t.Results, caseID, opts)

			*out = append(*out, CaseResult{
				ID:             caseID,
				Name:           fullTitle,
				Source:         SourcePlaywright,
				Area:           area,
				Project:        t.ProjectName,
				Persona:        persona,
				URL:            caseURL,
				Status:         status,
				DurationMS:     totalDuration,
				ScreenshotPath: shotPath,
				Error:          SanitizeError(errMsg),
			})
		}
	}

	for _, child := range suite.Suites {
		walkPlaywrightSuite(child, nextTitles, opts, out)
	}
}

func finalResultAnnotations(res *pwTestResult) []pwAnnotation {
	if res == nil {
		return nil
	}
	return res.Annotations
}

func mergeAnnotations(groups ...[]pwAnnotation) map[string]string {
	merged := make(map[string]string)
	for _, g := range groups {
		for _, a := range g {
			key := strings.ToLower(strings.TrimSpace(a.Type))
			val := strings.TrimSpace(a.Description)
			if key != "" && val != "" {
				merged[key] = val
			}
		}
	}
	return merged
}

func mapPlaywrightStatus(testStatus string, finalRes *pwTestResult) Status {
	if finalRes != nil {
		switch strings.ToLower(finalRes.Status) {
		case "passed":
			return StatusPass
		case "skipped":
			return StatusSkip
		case "failed", "timedout", "interrupted":
			return StatusFail
		}
	}
	switch strings.ToLower(testStatus) {
	case "expected", "passed":
		return StatusPass
	case "skipped":
		return StatusSkip
	default:
		return StatusFail
	}
}

func extractPlaywrightError(results []pwTestResult) string {
	for i := len(results) - 1; i >= 0; i-- {
		res := results[i]
		var msgs []string
		if res.Error != nil {
			if m := strings.TrimSpace(res.Error.Message); m != "" {
				msgs = append(msgs, m)
			} else if v := strings.TrimSpace(res.Error.Value); v != "" {
				msgs = append(msgs, v)
			}
		}
		for _, e := range res.Errors {
			if m := strings.TrimSpace(e.Message); m != "" {
				msgs = append(msgs, m)
			} else if v := strings.TrimSpace(e.Value); v != "" {
				msgs = append(msgs, v)
			}
		}
		if len(msgs) > 0 {
			return strings.Join(dedupeStrings(msgs), "\n")
		}
	}
	return ""
}

func dedupeStrings(in []string) []string {
	seen := make(map[string]struct{}, len(in))
	out := make([]string, 0, len(in))
	for _, s := range in {
		if _, ok := seen[s]; ok {
			continue
		}
		seen[s] = struct{}{}
		out = append(out, s)
	}
	return out
}

func extractScreenshot(results []pwTestResult, caseID string, opts PlaywrightParseOptions) string {
	for i := len(results) - 1; i >= 0; i-- {
		atts := results[i].Attachments
		for j := len(atts) - 1; j >= 0; j-- {
			att := atts[j]
			ct := strings.ToLower(strings.TrimSpace(att.ContentType))
			name := strings.ToLower(strings.TrimSpace(att.Name))
			if !strings.HasPrefix(ct, "image/") && !strings.Contains(name, "screenshot") {
				continue
			}
			ext := ".png"
			switch {
			case strings.Contains(ct, "jpeg") || strings.Contains(ct, "jpg"):
				ext = ".jpg"
			case strings.Contains(ct, "webp"):
				ext = ".webp"
			case att.Path != "" && filepath.Ext(att.Path) != "":
				ext = filepath.Ext(att.Path)
			}

			if opts.ScreenshotDir == "" {
				return att.Path
			}

			destName := screenshotFileName(caseID, ext)
			destAbs := filepath.Join(opts.ScreenshotDir, destName)
			rel := filepath.ToSlash(filepath.Join(opts.ScreenshotRelPrefix, destName))

			if att.Path != "" {
				if info, err := os.Stat(att.Path); err == nil && !info.IsDir() {
					if err := copyFile(att.Path, destAbs); err == nil {
						return rel
					}
				}
				return att.Path
			}

			if att.Body != "" {
				if decoded, err := base64.StdEncoding.DecodeString(att.Body); err == nil {
					if err := os.MkdirAll(opts.ScreenshotDir, 0o755); err == nil {
						if err := os.WriteFile(destAbs, decoded, 0o644); err == nil {
							return rel
						}
					}
				}
			}
		}
	}
	return ""
}

func screenshotFileName(caseID, ext string) string {
	sum := sha256.Sum256([]byte(caseID))
	slug := strings.ToLower(caseID)
	slug = nonSlugChars.ReplaceAllString(slug, "-")
	slug = strings.Trim(slug, "-.")
	if len(slug) > 64 {
		slug = strings.TrimRight(slug[:64], "-.")
	}
	if slug == "" {
		slug = "screenshot"
	}
	return fmt.Sprintf("%s-%s%s", slug, hex.EncodeToString(sum[:4]), ext)
}

func copyFile(src, dst string) error {
	if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
		return err
	}
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()

	out, err := os.Create(dst)
	if err != nil {
		return err
	}
	if _, err := io.Copy(out, in); err != nil {
		_ = out.Close()
		return err
	}
	return out.Close()
}

// --- Data-check JSON ingestion ---

type dataChecksEnvelope struct {
	Cases  []CaseResult `json:"cases"`
	Checks []CaseResult `json:"checks"`
}

// ParseDataChecksJSON parses an optional JSON file containing data-check results.
// Accepts either a bare JSON array of CaseResult or an object with `cases` or `checks`.
func ParseDataChecksJSON(path string) ([]CaseResult, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("read data checks json %q: %w", path, err)
	}
	trimmed := strings.TrimSpace(string(raw))
	if trimmed == "" {
		return nil, nil
	}

	var list []CaseResult
	if strings.HasPrefix(trimmed, "[") {
		if err := json.Unmarshal(raw, &list); err != nil {
			return nil, fmt.Errorf("unmarshal data checks array: %w", err)
		}
	} else {
		var env dataChecksEnvelope
		if err := json.Unmarshal(raw, &env); err != nil {
			return nil, fmt.Errorf("unmarshal data checks object: %w", err)
		}
		list = append(list, env.Cases...)
		list = append(list, env.Checks...)
	}

	for i := range list {
		if list[i].Source == "" {
			list[i].Source = SourceData
		}
		if list[i].Area == "" {
			list[i].Area = SourceData
		}
		if list[i].Project == "" {
			list[i].Project = SourceData
		}
		if list[i].Status == "" {
			list[i].Status = StatusFail
		}
	}
	return list, nil
}

// --- Report writers ---

// WriteJSON serializes rep as indented JSON to path.
func WriteJSON(path string, rep Report) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return fmt.Errorf("mkdir for report json: %w", err)
	}
	data, err := json.MarshalIndent(rep, "", "  ")
	if err != nil {
		return fmt.Errorf("marshal report json: %w", err)
	}
	data = append(data, '\n')
	return os.WriteFile(path, data, 0o644)
}

// WriteHTML renders rep as a self-contained HTML document with inline screenshot links.
func WriteHTML(path string, rep Report) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return fmt.Errorf("mkdir for report html: %w", err)
	}

	var failures []CaseResult
	for _, c := range rep.Cases {
		if c.Status == StatusFail {
			failures = append(failures, c)
		}
	}

	view := struct {
		Report
		StatusLabel string
		Failures    []CaseResult
	}{
		Report:      rep,
		StatusLabel: "PASS",
		Failures:    failures,
	}
	if !rep.Passed {
		view.StatusLabel = "FAIL"
	}

	f, err := os.Create(path)
	if err != nil {
		return fmt.Errorf("create report html: %w", err)
	}
	if err := htmlReportTemplate.Execute(f, view); err != nil {
		_ = f.Close()
		return fmt.Errorf("render report html: %w", err)
	}
	return f.Close()
}

// WriteAll writes both report.json and report.html into outDir.
func WriteAll(outDir string, rep Report) (string, string, error) {
	jsonPath := filepath.Join(outDir, "report.json")
	htmlPath := filepath.Join(outDir, "report.html")
	if err := WriteJSON(jsonPath, rep); err != nil {
		return "", "", err
	}
	if err := WriteHTML(htmlPath, rep); err != nil {
		return "", "", err
	}
	return jsonPath, htmlPath, nil
}

var htmlReportTemplate = template.Must(template.New("verification-report").Funcs(template.FuncMap{
	"upper": strings.ToUpper,
}).Parse(`<!DOCTYPE html>
<html lang="en">
<head>
<meta charset="utf-8">
<meta name="viewport" content="width=device-width, initial-scale=1">
<title>HUGO Verification Report — {{.StatusLabel}} ({{.Version}})</title>
<style>
  :root { color-scheme: dark; }
  body { font-family: ui-sans-serif, system-ui, -apple-system, sans-serif; margin: 0; padding: 24px; background: #0f172a; color: #e2e8f0; }
  h1, h2 { margin: 0 0 12px 0; }
  .header { display: flex; flex-wrap: wrap; align-items: center; justify-content: space-between; gap: 16px; border-bottom: 1px solid #334155; padding-bottom: 16px; margin-bottom: 20px; }
  .badge { display: inline-block; padding: 4px 10px; border-radius: 6px; font-weight: 700; font-size: 0.85rem; letter-spacing: 0.04em; }
  .badge-pass { background: #14532d; color: #bbf7d0; border: 1px solid #22c55e; }
  .badge-fail { background: #7f1d1d; color: #fecaca; border: 1px solid #ef4444; }
  .badge-skip { background: #334155; color: #cbd5e1; border: 1px solid #64748b; }
  .meta { color: #94a3b8; font-size: 0.9rem; display: flex; flex-wrap: wrap; gap: 16px; }
  .cards { display: grid; grid-template-columns: repeat(auto-fit, minmax(140px, 1fr)); gap: 12px; margin-bottom: 24px; }
  .card { background: #1e293b; border: 1px solid #334155; border-radius: 8px; padding: 12px 16px; }
  .card .label { color: #94a3b8; font-size: 0.8rem; text-transform: uppercase; }
  .card .value { font-size: 1.5rem; font-weight: 700; margin-top: 4px; }
  .section { margin-bottom: 28px; }
  table { width: 100%; border-collapse: collapse; background: #1e293b; border: 1px solid #334155; border-radius: 8px; overflow: hidden; font-size: 0.9rem; }
  th, td { text-align: left; padding: 10px 12px; border-bottom: 1px solid #334155; vertical-align: top; }
  th { background: #0f172a; color: #94a3b8; font-weight: 600; }
  code { font-family: ui-monospace, SFMono-Regular, Menlo, monospace; font-size: 0.85em; background: #0f172a; padding: 2px 5px; border-radius: 4px; }
  .error-box { color: #fecaca; white-space: pre-wrap; word-break: break-word; font-family: ui-monospace, monospace; font-size: 0.82rem; margin-top: 6px; }
  .shot-thumb { display: block; max-width: 240px; max-height: 150px; border: 1px solid #475569; border-radius: 4px; margin-top: 6px; }
  a { color: #38bdf8; }
</style>
</head>
<body>
  <div class="header">
    <div>
      <h1>HUGO Verification Report</h1>
      <div class="meta">
        <span>Version: <code>{{.Version}}</code></span>
        <span>Commit: <code>{{.Commit}}</code></span>
        <span>Env: <code>{{.Env}}</code></span>
        <span>Base URL: <code>{{.BaseURL}}</code></span>
        {{if .Area}}<span>Area: <code>{{.Area}}</code></span>{{end}}
        {{if .Shard}}<span>Shard: <code>{{.Shard}}</code></span>{{end}}
        <span>Generated: <code>{{.GeneratedAt}}</code></span>
      </div>
    </div>
    <span class="badge {{if .Passed}}badge-pass{{else}}badge-fail{{end}}">STATUS: {{.StatusLabel}}</span>
  </div>

  <div class="cards">
    <div class="card"><div class="label">Total</div><div class="value">{{.Summary.Total}}</div></div>
    <div class="card"><div class="label">Passed</div><div class="value">{{.Summary.Passed}}</div></div>
    <div class="card"><div class="label">Failed</div><div class="value">{{.Summary.Failed}}</div></div>
    <div class="card"><div class="label">Skipped</div><div class="value">{{.Summary.Skipped}}</div></div>
    <div class="card"><div class="label">Playwright</div><div class="value">{{.Summary.Playwright}}</div></div>
    <div class="card"><div class="label">API</div><div class="value">{{.Summary.API}}</div></div>
    <div class="card"><div class="label">Data</div><div class="value">{{.Summary.Data}}</div></div>
  </div>

  {{if .Failures}}
  <div class="section" id="failures">
    <h2>Failures ({{len .Failures}})</h2>
    <table>
      <thead>
        <tr>
          <th>Case</th>
          <th>Source</th>
          <th>Persona</th>
          <th>URL</th>
          <th>Screenshot</th>
          <th>Error</th>
        </tr>
      </thead>
      <tbody>
        {{range .Failures}}
        <tr>
          <td><strong>{{.Name}}</strong><br><code>{{.ID}}</code></td>
          <td>{{.Source}}{{if .Project}} / {{.Project}}{{end}}</td>
          <td><code>{{if .Persona}}{{.Persona}}{{else}}anonymous{{end}}</code></td>
          <td><code>{{.URL}}</code></td>
          <td>
            {{if .ScreenshotPath}}
              <a href="{{.ScreenshotPath}}"><code>{{.ScreenshotPath}}</code></a>
              <img class="shot-thumb" src="{{.ScreenshotPath}}" alt="Failure screenshot for {{.ID}}">
            {{else}}
              —
            {{end}}
          </td>
          <td><div class="error-box">{{.Error}}</div></td>
        </tr>
        {{end}}
      </tbody>
    </table>
  </div>
  {{end}}

  <div class="section" id="cases">
    <h2>All Cases ({{len .Cases}})</h2>
    <table>
      <thead>
        <tr>
          <th>Status</th>
          <th>Case</th>
          <th>Source / Project</th>
          <th>Persona</th>
          <th>URL</th>
          <th>Duration</th>
          <th>Screenshot</th>
        </tr>
      </thead>
      <tbody>
        {{range .Cases}}
        <tr>
          <td>
            <span class="badge {{if eq .Status "pass"}}badge-pass{{else if eq .Status "fail"}}badge-fail{{else}}badge-skip{{end}}">{{upper (printf "%s" .Status)}}</span>
          </td>
          <td>
            <strong>{{.Name}}</strong><br>
            <code>{{.ID}}</code>
            {{if .Error}}<div class="error-box">{{.Error}}</div>{{end}}
          </td>
          <td>{{.Source}}{{if .Project}} / {{.Project}}{{end}}</td>
          <td><code>{{if .Persona}}{{.Persona}}{{else}}anonymous{{end}}</code></td>
          <td>{{if .Method}}<code>{{.Method}}</code> {{end}}<code>{{.URL}}</code></td>
          <td>{{.DurationMS}} ms</td>
          <td>
            {{if .ScreenshotPath}}
              <a href="{{.ScreenshotPath}}"><code>{{.ScreenshotPath}}</code></a>
              <img class="shot-thumb" src="{{.ScreenshotPath}}" alt="Screenshot for {{.ID}}">
            {{else}}
              —
            {{end}}
          </td>
        </tr>
        {{end}}
      </tbody>
    </table>
  </div>
</body>
</html>
`))
