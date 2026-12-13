// End-to-end core verification suite for Ticket: VER-E2E-CORE.
// Exercises the five canonical HUGO user journeys (first slice, routines, teach,
// plugins, inference) against real in-process HUGO subsystems and hugo-fakes /
// fixtures/data doubles with zero live external vendor calls, plus optional
// live-stack probing when HUGO_STACK_URL is set.
package core

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"go.yaml.in/yaml/v3"

	"github.com/hugo-ai/hugo/internal/buildinfo"
	"github.com/hugo-ai/hugo/internal/telemetry"
)

const (
	e2eLogEvent = "ver.ver_e2e_core"

	// Canonical seeded identifiers matching docs/spec/SEED.md.
	acmeAccountID   = "01J0000000000000000000ACME"
	globexAccountID = "01J0000000000000000000GLOB"
	acmeOwnerID     = "01J00000000000000000ACME01"
	globexOwnerID   = "01J00000000000000000GLOB01"
	acmeAtlasBotID  = "01J0SEED0000000000000B0T01"
	globexNovaBotID = "01J0SEED0000000000000B0T05"
	acmeHostDevID   = "01J0SEED000000000000DEV001"
	acmeCompDevID   = "01J0SEED000000000000DEV002"
	acmeOwnerEmail  = "owner@acme.test"
	globexEmail     = "owner@globex.test"
	e2eSigningKey   = "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"
)

// ScenarioStep captures one verified step inside a core E2E scenario.
type ScenarioStep struct {
	Name   string         `json:"name"`
	Passed bool           `json:"passed"`
	Detail map[string]any `json:"detail,omitempty"`
}

// ScenarioEvidence is the version-stamped JSON evidence artifact written under
// verification/e2e/<slug>.json for each core E2E scenario (VER-E2E-CORE AC-1).
type ScenarioEvidence struct {
	Ticket     string         `json:"ticket"`
	ScenarioID string         `json:"scenario_id"`
	Slug       string         `json:"slug"`
	Name       string         `json:"name"`
	Mode       string         `json:"mode"`
	Version    string         `json:"version"`
	Commit     string         `json:"commit"`
	AccountID  string         `json:"account_id"`
	Persona    string         `json:"persona"`
	Passed     bool           `json:"passed"`
	DurationMS int64          `json:"duration_ms"`
	RecordedAt string         `json:"recorded_at"`
	Steps      []ScenarioStep `json:"steps"`
}

// SuiteSummary aggregates all five core E2E scenario evidence artifacts.
type SuiteSummary struct {
	Ticket     string             `json:"ticket"`
	Version    string             `json:"version"`
	Commit     string             `json:"commit"`
	Mode       string             `json:"mode"`
	Passed     bool               `json:"passed"`
	RecordedAt string             `json:"recorded_at"`
	Scenarios  []ScenarioEvidence `json:"scenarios"`
}

type scenarioDescriptor struct {
	ID   string
	Slug string
	File string
	Name string
	Run  func(t *testing.T) ScenarioEvidence
}

var coreScenarios = []scenarioDescriptor{
	{ID: "E2E-01", Slug: "slice", File: "slice_test.go", Name: "First slice", Run: runSliceScenario},
	{ID: "E2E-02", Slug: "routines", File: "routines_test.go", Name: "Routines schedule and webhook replay", Run: runRoutinesScenario},
	{ID: "E2E-03", Slug: "teach", File: "teach_test.go", Name: "Teach record, save, fast replay, and guided fallback", Run: runTeachScenario},
	{ID: "E2E-04", Slug: "plugins", File: "plugins_test.go", Name: "Plugins pack, sign, publish, install on globex, permission-escalation update, revoke", Run: runPluginsScenario},
	{ID: "E2E-05", Slug: "inference", File: "inference_test.go", Name: "Keyless HUGO Inference, Bifrost reconciliation <= 1%, zero-balance 402", Run: runInferenceScenario},
}

type buildStamp struct {
	Version string
	Commit  string
}

var (
	stampOnce  sync.Once
	stampValue buildStamp
	stampErr   error
)

func repoRootDir(t *testing.T) string {
	t.Helper()
	wd, err := os.Getwd()
	if err != nil {
		t.Fatalf("getwd: %v", err)
	}
	cur := wd
	for {
		if _, err := os.Stat(filepath.Join(cur, "go.mod")); err == nil {
			return cur
		}
		parent := filepath.Dir(cur)
		if parent == cur {
			t.Fatalf("cannot locate repo root from %s", wd)
		}
		cur = parent
	}
}

// resolveBuildStamp returns the canonical five-part stamped version and commit
// hash from HUGO_VERSION / scripts/buildinfo.sh (never hard-coded; rule 09).
func resolveBuildStamp(t *testing.T) buildStamp {
	t.Helper()
	root := repoRootDir(t)
	stampOnce.Do(func() {
		envVer := strings.TrimSpace(os.Getenv("HUGO_VERSION"))
		envCommit := strings.TrimSpace(os.Getenv("HUGO_COMMIT"))
		if envVer != "" && envCommit != "" {
			stampValue = buildStamp{Version: envVer, Commit: envCommit}
			return
		}
		script := filepath.Join(root, "scripts", "buildinfo.sh")
		cmd := exec.Command("bash", script, "--env")
		cmd.Dir = root
		out, err := cmd.Output()
		if err != nil {
			stampErr = fmt.Errorf("run scripts/buildinfo.sh --env: %w", err)
			return
		}
		parsed := make(map[string]string)
		for _, line := range strings.Split(string(out), "\n") {
			line = strings.TrimSpace(line)
			if k, v, ok := strings.Cut(line, "="); ok {
				parsed[strings.TrimSpace(k)] = strings.Trim(strings.TrimSpace(v), `"'`)
			}
		}
		v := envVer
		if v == "" {
			v = parsed["VERSION"]
		}
		c := envCommit
		if c == "" {
			c = parsed["COMMIT_HASH"]
		}
		if v == "" {
			v = buildinfo.FullVersion()
		}
		if c == "" {
			c = buildinfo.Commit()
		}
		if v == "" || c == "" {
			stampErr = fmt.Errorf("buildinfo resolved empty version=%q commit=%q", v, c)
			return
		}
		stampValue = buildStamp{Version: v, Commit: c}
	})
	if stampErr != nil {
		t.Fatalf("resolveBuildStamp: %v", stampErr)
	}
	return stampValue
}

func evidenceDir(t *testing.T) string {
	t.Helper()
	if raw := strings.TrimSpace(os.Getenv("HUGO_E2E_EVIDENCE_DIR")); raw != "" {
		if filepath.IsAbs(raw) {
			return raw
		}
		return filepath.Join(repoRootDir(t), raw)
	}
	return filepath.Join(repoRootDir(t), "verification", "e2e")
}

func writeScenarioEvidence(t *testing.T, ev ScenarioEvidence) string {
	t.Helper()
	stamp := resolveBuildStamp(t)
	ev.Ticket = "VER-E2E-CORE"
	ev.Version = stamp.Version
	ev.Commit = stamp.Commit
	if ev.Mode == "" {
		if strings.TrimSpace(os.Getenv("HUGO_STACK_URL")) != "" {
			ev.Mode = "live_stack_plus_hermetic"
		} else {
			ev.Mode = "hermetic"
		}
	}
	if ev.RecordedAt == "" {
		ev.RecordedAt = time.Now().UTC().Format(time.RFC3339)
	}

	dir := evidenceDir(t)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatalf("mkdir evidence dir %s: %v", dir, err)
	}
	outPath := filepath.Join(dir, ev.Slug+".json")
	raw, err := json.MarshalIndent(ev, "", "  ")
	if err != nil {
		t.Fatalf("marshal evidence %s: %v", ev.Slug, err)
	}
	raw = append(raw, '\n')
	if err := os.WriteFile(outPath, raw, 0o644); err != nil {
		t.Fatalf("write evidence %s: %v", outPath, err)
	}
	return outPath
}

func writeSuiteSummary(t *testing.T, scenarios []ScenarioEvidence) string {
	t.Helper()
	stamp := resolveBuildStamp(t)
	allPassed := len(scenarios) > 0
	for _, sc := range scenarios {
		if !sc.Passed {
			allPassed = false
		}
	}
	mode := "hermetic"
	if strings.TrimSpace(os.Getenv("HUGO_STACK_URL")) != "" {
		mode = "live_stack_plus_hermetic"
	}
	summary := SuiteSummary{
		Ticket:     "VER-E2E-CORE",
		Version:    stamp.Version,
		Commit:     stamp.Commit,
		Mode:       mode,
		Passed:     allPassed,
		RecordedAt: time.Now().UTC().Format(time.RFC3339),
		Scenarios:  scenarios,
	}
	dir := evidenceDir(t)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatalf("mkdir evidence dir %s: %v", dir, err)
	}
	outPath := filepath.Join(dir, "summary.json")
	raw, err := json.MarshalIndent(summary, "", "  ")
	if err != nil {
		t.Fatalf("marshal summary: %v", err)
	}
	raw = append(raw, '\n')
	if err := os.WriteFile(outPath, raw, 0o644); err != nil {
		t.Fatalf("write summary %s: %v", outPath, err)
	}
	return outPath
}

type syncBuf struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (b *syncBuf) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.Write(p)
}

func (b *syncBuf) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.String()
}

func newE2ELogger(out io.Writer) *slog.Logger {
	if out == nil {
		out = io.Discard
	}
	return telemetry.NewLogger(
		"hugo-e2e-core",
		telemetry.WithLogOutput(out),
		telemetry.WithLogMinLevel(slog.LevelInfo),
		telemetry.WithDisableOTelLogBridge(),
	)
}

func logE2EOutcome(logger *slog.Logger, accountID, botID, runID, outcome string) {
	if logger == nil {
		return
	}
	logger.Info(e2eLogEvent,
		slog.String("account_id", accountID),
		slog.String("bot_id", botID),
		slog.String("run_id", runID),
		slog.String("outcome", outcome),
	)
}

type staticClock struct{ now time.Time }

func (c staticClock) Now() time.Time                         { return c.now }
func (c staticClock) After(d time.Duration) <-chan time.Time { return time.After(d) }

func strPtr(s string) *string { return &s }

func scenarioByID(t *testing.T, id string) scenarioDescriptor {
	t.Helper()
	for _, sc := range coreScenarios {
		if sc.ID == id {
			return sc
		}
	}
	t.Fatalf("unknown core scenario ID %q", id)
	return scenarioDescriptor{}
}

func runAndVerifyScenario(t *testing.T, sc scenarioDescriptor, logger *slog.Logger) ScenarioEvidence {
	t.Helper()
	started := time.Now()
	ev := sc.Run(t)
	ev.ScenarioID = sc.ID
	ev.Slug = sc.Slug
	if ev.Name == "" {
		ev.Name = sc.Name
	}
	ev.DurationMS = time.Since(started).Milliseconds()
	if !ev.Passed {
		t.Fatalf("scenario %s (%s) did not pass", sc.ID, sc.Slug)
	}
	if len(ev.Steps) == 0 {
		t.Fatalf("scenario %s (%s) recorded 0 steps", sc.ID, sc.Slug)
	}
	for _, step := range ev.Steps {
		if !step.Passed {
			t.Fatalf("scenario %s step %q failed", sc.ID, step.Name)
		}
	}

	path := writeScenarioEvidence(t, ev)
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read written evidence %s: %v", path, err)
	}
	var decoded ScenarioEvidence
	if err := json.Unmarshal(raw, &decoded); err != nil {
		t.Fatalf("unmarshal evidence %s: %v", path, err)
	}
	if !decoded.Passed || decoded.ScenarioID != sc.ID || decoded.Version == "" || decoded.Commit == "" {
		t.Fatalf("invalid evidence %s: %+v", path, decoded)
	}
	if parts := strings.Split(decoded.Version, "."); len(parts) < 5 {
		t.Fatalf("evidence %s version = %q, want 5-part Major.Minor.Rel.Build.Hash", path, decoded.Version)
	}
	if logger != nil {
		logE2EOutcome(logger, decoded.AccountID, acmeAtlasBotID, decoded.ScenarioID, "passed")
	}
	return decoded
}

// TestVerE2ECore_AC1_AllFiveScenariosPassAndWriteEvidence verifies VER-E2E-CORE AC-1:
// Given the seeded stack (hermetic real subsystems + fakes, or live ingress when
// HUGO_STACK_URL is set), when all five core scenarios run, then all pass and
// each writes its version-stamped evidence JSON under verification/e2e/.
func TestVerE2ECore_AC1_AllFiveScenariosPassAndWriteEvidence(t *testing.T) {
	logBuf := &syncBuf{}
	logger := newE2ELogger(logBuf)

	results := make([]ScenarioEvidence, 0, len(coreScenarios))
	for _, sc := range coreScenarios {
		sc := sc
		t.Run(sc.ID+"_"+sc.Slug, func(t *testing.T) {
			decoded := runAndVerifyScenario(t, sc, logger)
			results = append(results, decoded)
		})
	}

	if len(results) != len(coreScenarios) {
		t.Fatalf("completed scenarios = %d, want %d", len(results), len(coreScenarios))
	}
	summaryPath := writeSuiteSummary(t, results)
	rawSum, err := os.ReadFile(summaryPath)
	if err != nil {
		t.Fatalf("read summary %s: %v", summaryPath, err)
	}
	var sum SuiteSummary
	if err := json.Unmarshal(rawSum, &sum); err != nil {
		t.Fatalf("unmarshal summary: %v", err)
	}
	if !sum.Passed || len(sum.Scenarios) != 5 {
		t.Fatalf("unexpected suite summary: passed=%v count=%d", sum.Passed, len(sum.Scenarios))
	}
	if !strings.Contains(logBuf.String(), e2eLogEvent) {
		t.Fatalf("expected structured log event %q, got:\n%s", e2eLogEvent, logBuf.String())
	}
}

// TestVerE2ECore_Routines executes acceptance query Q3 (`go test ./tests/e2e/core/... -run Routines`
// from tests/plan/cases/acceptance/queries.yaml) directly as a top-level test.
func TestVerE2ECore_Routines(t *testing.T) {
	runAndVerifyScenario(t, scenarioByID(t, "E2E-02"), newE2ELogger(io.Discard))
}

// TestVerE2ECore_Inference executes acceptance query Q6 (`go test ./tests/e2e/core/... -run Inference`
// from tests/plan/cases/acceptance/queries.yaml) directly as a top-level test.
func TestVerE2ECore_Inference(t *testing.T) {
	runAndVerifyScenario(t, scenarioByID(t, "E2E-05"), newE2ELogger(io.Discard))
}

// TestVerE2ECore_AC3_VerifyFacetE2EContract verifies VER-E2E-CORE AC-3:
// `make test FACET=e2e` maps cleanly to `go test ./tests/e2e/core/...`,
// the E2E catalog declares scenarios E2E-01..E2E-05, optional live-stack
// `/healthz` reports stamped version headers when HUGO_STACK_URL is set,
// and every scenario evidence file under verification/e2e/ is valid.
func TestVerE2ECore_AC3_VerifyFacetE2EContract(t *testing.T) {
	root := repoRootDir(t)

	// 1. Validate tests/plan/runner/matrix.yaml defines facet `e2e` owned by VER-E2E-CORE.
	matrixRaw, err := os.ReadFile(filepath.Join(root, "tests", "plan", "runner", "matrix.yaml"))
	if err != nil {
		t.Fatalf("read matrix.yaml: %v", err)
	}
	var matrix struct {
		Facets []struct {
			Name          string   `yaml:"name"`
			Command       string   `yaml:"command"`
			OwnerTicket   string   `yaml:"owner_ticket"`
			RequiresPaths []string `yaml:"requires_paths"`
		} `yaml:"facets"`
	}
	if err := yaml.Unmarshal(matrixRaw, &matrix); err != nil {
		t.Fatalf("parse matrix.yaml: %v", err)
	}
	foundFacet := false
	for _, f := range matrix.Facets {
		if f.Name == "e2e" {
			foundFacet = true
			if f.Command != "go test ./tests/e2e/core/..." {
				t.Fatalf("matrix e2e command = %q, want %q", f.Command, "go test ./tests/e2e/core/...")
			}
			if f.OwnerTicket != "VER-E2E-CORE" {
				t.Fatalf("matrix e2e owner_ticket = %q, want VER-E2E-CORE", f.OwnerTicket)
			}
		}
	}
	if !foundFacet {
		t.Fatal("matrix.yaml missing facet `e2e`")
	}

	// 2. Validate tests/plan/cases/e2e/scenarios.yaml declares E2E-01..E2E-05.
	scenRaw, err := os.ReadFile(filepath.Join(root, "tests", "plan", "cases", "e2e", "scenarios.yaml"))
	if err != nil {
		t.Fatalf("read scenarios.yaml: %v", err)
	}
	var catalog struct {
		Scenarios []struct {
			ID    string   `yaml:"id"`
			Name  string   `yaml:"name"`
			Steps []string `yaml:"steps"`
		} `yaml:"scenarios"`
	}
	if err := yaml.Unmarshal(scenRaw, &catalog); err != nil {
		t.Fatalf("parse scenarios.yaml: %v", err)
	}
	presentIDs := make(map[string]int, len(catalog.Scenarios))
	for _, s := range catalog.Scenarios {
		presentIDs[s.ID] = len(s.Steps)
	}
	for _, want := range coreScenarios {
		if n, ok := presentIDs[want.ID]; !ok || n == 0 {
			t.Fatalf("scenarios.yaml missing non-empty scenario %s", want.ID)
		}
	}

	// 3. When HUGO_STACK_URL is provided, verify live stack ingress healthz & version headers.
	if stackURL := strings.TrimRight(strings.TrimSpace(os.Getenv("HUGO_STACK_URL")), "/"); stackURL != "" {
		client := &http.Client{Timeout: 10 * time.Second}
		resp, err := client.Get(stackURL + "/healthz")
		if err != nil {
			t.Fatalf("live stack GET %s/healthz: %v", stackURL, err)
		}
		_, _ = io.Copy(io.Discard, resp.Body)
		_ = resp.Body.Close()
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("live stack /healthz status = %d, want 200", resp.StatusCode)
		}
		if gotVer := resp.Header.Get(buildinfo.HeaderVersion); gotVer == "" {
			t.Fatalf("live stack /healthz missing %s header", buildinfo.HeaderVersion)
		}
	}

	// 4. Confirm all five scenario evidence artifacts exist and pass (populating if AC3 ran standalone).
	dir := evidenceDir(t)
	for _, sc := range coreScenarios {
		path := filepath.Join(dir, sc.Slug+".json")
		if _, err := os.Stat(path); os.IsNotExist(err) {
			ev := sc.Run(t)
			ev.ScenarioID = sc.ID
			ev.Slug = sc.Slug
			ev.Name = sc.Name
			writeScenarioEvidence(t, ev)
		}
		raw, err := os.ReadFile(path)
		if err != nil {
			t.Fatalf("read evidence %s: %v", path, err)
		}
		var ev ScenarioEvidence
		if err := json.Unmarshal(raw, &ev); err != nil {
			t.Fatalf("parse evidence %s: %v", path, err)
		}
		if !ev.Passed {
			t.Fatalf("evidence %s reports passed=false", path)
		}
	}
}

// TestVerE2ECore_List_AC4_ScenariosAndACMapping verifies VER-E2E-CORE AC-4:
// Matched by `go test ./tests/e2e/core/... -run List` from a clean checkout.
// Lists the five core scenarios, verifies every deliverable file exists, and
// confirms all four acceptance criteria map to named tests (`AC1`..`AC4`).
func TestVerE2ECore_List_AC4_ScenariosAndACMapping(t *testing.T) {
	stamp := resolveBuildStamp(t)
	if parts := strings.Split(stamp.Version, "."); len(parts) < 5 {
		t.Fatalf("stamped version = %q, want 5-part Major.Minor.Rel.Build.Hash", stamp.Version)
	}
	if len(coreScenarios) != 5 {
		t.Fatalf("coreScenarios count = %d, want 5", len(coreScenarios))
	}

	pkgDir := filepath.Join(repoRootDir(t), "tests", "e2e", "core")
	for _, sc := range coreScenarios {
		if sc.Run == nil {
			t.Fatalf("scenario %s (%s) missing Run function", sc.ID, sc.Slug)
		}
		if _, err := os.Stat(filepath.Join(pkgDir, sc.File)); err != nil {
			t.Fatalf("missing deliverable file %s for %s: %v", sc.File, sc.ID, err)
		}
		t.Logf("%s\t%s\t%s\t%s", sc.ID, sc.Slug, sc.File, sc.Name)
	}

	// Verify AC1..AC4 named test coverage inside tests/e2e/core/.
	requiredACs := []string{"AC1", "AC2", "AC3", "AC4"}
	foundACs := make(map[string]bool, len(requiredACs))
	entries, err := os.ReadDir(pkgDir)
	if err != nil {
		t.Fatalf("read dir %s: %v", pkgDir, err)
	}
	for _, e := range entries {
		if e.IsDir() || !strings.HasSuffix(e.Name(), "_test.go") {
			continue
		}
		raw, err := os.ReadFile(filepath.Join(pkgDir, e.Name()))
		if err != nil {
			t.Fatalf("read %s: %v", e.Name(), err)
		}
		src := string(raw)
		for _, ac := range requiredACs {
			if strings.Contains(src, "func TestVerE2ECore_") && strings.Contains(src, "_"+ac+"_") {
				foundACs[ac] = true
			}
		}
	}
	for _, ac := range requiredACs {
		if !foundACs[ac] {
			t.Fatalf("missing named Go test for %s in tests/e2e/core/", ac)
		}
	}
}
