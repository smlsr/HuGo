package main

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"time"

	"github.com/getkin/kin-openapi/openapi3"

	apigen "github.com/hugo-ai/hugo/api/gen"
	"github.com/hugo-ai/hugo/internal/buildinfo"
	apirunner "github.com/hugo-ai/hugo/tests/harness/api"
	"github.com/hugo-ai/hugo/tests/harness/report"
)

const (
	gateID          = "G-API"
	gateTicket      = "G-API"
	gateService     = "hugo-gate-gapi"
	logEventName    = "api.g_api"
	defaultBaseURL  = "https://hugo.localtest.me"
	defaultEnv      = "local"
	defaultSpecPath = "api/openapi/hugo.v1.yaml"
	defaultCasesDir = "tests/plan/cases/api"
	defaultUsers    = "fixtures/data/idp/users.yaml"
	defaultOutPath  = "gates/G-API.json"
	defaultMatrix   = "./internal/authz/matrix/..."
	defaultAccount  = "acme"
	defaultBot      = "atlas"
	defaultTimeout  = 15 * time.Second
	maxPeek501Bytes = 64 << 10
)

var fivePartVersionRe = regexp.MustCompile(`^[0-9]+\.[0-9]+\.[0-9]+\.[0-9]+\.([0-9a-f]{9}|dev)$`)

// Config configures one Gate G-API evaluation run.
type Config struct {
	RepoRoot           string
	BaseURL            string
	Env                string
	SpecPath           string
	CasesDir           string
	UsersFile          string
	WorkDir            string
	Area               string
	OutPath            string
	Version            string
	Commit             string
	Timeout            time.Duration
	InsecureSkipVerify *bool
	HTTPClient         *http.Client
	TokenMintFunc      apirunner.TokenMintFunc
	MatrixPackage      string
	MatrixRunner       func(ctx context.Context, cfg Config) MatrixReport
	GoBin              string
	AccountID          string
	BotID              string
	RunID              string
	TraceID            string
	SpanID             string
	LogJSON            bool
	LogWriter          io.Writer
	Now                func() time.Time
}

// Report is the release-gate evidence payload written to gates/G-API.json.
type Report struct {
	Gate         string          `json:"gate"`
	Ticket       string          `json:"ticket"`
	Version      string          `json:"version"`
	Commit       string          `json:"commit"`
	CheckedAt    string          `json:"checkedAt"`
	BaseURL      string          `json:"baseUrl"`
	Env          string          `json:"env"`
	Spec         string          `json:"spec"`
	CasesDir     string          `json:"casesDir"`
	OK           bool            `json:"ok"`
	Status       string          `json:"status"`
	Planned      PlannedReport   `json:"planned"`
	Contracts    ContractsReport `json:"contracts"`
	PolicyMatrix MatrixReport    `json:"policyMatrix"`
	Failures     []GateFailure   `json:"failures"`
}

// PlannedReport summarizes OpenAPI x-status: planned inspection.
type PlannedReport struct {
	OK                    bool                   `json:"ok"`
	TotalOperations       int                    `json:"totalOperations"`
	ImplementedOperations int                    `json:"implementedOperations"`
	PlannedOperations     int                    `json:"plannedOperations"`
	Items                 []PlannedOperationItem `json:"items"`
}

// PlannedOperationItem identifies one OpenAPI operation still marked x-status: planned.
type PlannedOperationItem struct {
	OperationID string `json:"operationId"`
	Method      string `json:"method"`
	Path        string `json:"path"`
	Status      string `json:"status"`
	Ticket      string `json:"ticket"`
}

// OperationRef identifies an OpenAPI operation and its owning ticket.
type OperationRef struct {
	OperationID string `json:"operationId"`
	Method      string `json:"method"`
	Path        string `json:"path"`
	Ticket      string `json:"ticket"`
}

// ContractsReport summarizes execution of tests/plan/cases/api/ through ingress.
type ContractsReport struct {
	OK                  bool                `json:"ok"`
	Total               int                 `json:"total"`
	Passed              int                 `json:"passed"`
	Failed              int                 `json:"failed"`
	Skipped             int                 `json:"skipped"`
	SpecOperations      int                 `json:"specOperations"`
	CoveredOperations   int                 `json:"coveredOperations"`
	UncoveredOperations []OperationRef      `json:"uncoveredOperations"`
	NotImplemented      []NotImplementedHit `json:"notImplemented"`
	Failures            []ContractFailure   `json:"failures"`
}

// NotImplementedHit attributes an HTTP 501 response to its operationId and ticket.
type NotImplementedHit struct {
	CaseID      string `json:"caseId"`
	OperationID string `json:"operationId"`
	Ticket      string `json:"ticket"`
	Method      string `json:"method"`
	Path        string `json:"path"`
	URL         string `json:"url"`
	Status      int    `json:"status"`
	Detail      string `json:"detail,omitempty"`
}

// ContractFailure captures a failing or skipped API contract case with secrets redacted.
type ContractFailure struct {
	ID               string   `json:"id"`
	Name             string   `json:"name,omitempty"`
	OperationID      string   `json:"operationId,omitempty"`
	Ticket           string   `json:"ticket,omitempty"`
	Persona          string   `json:"persona,omitempty"`
	Method           string   `json:"method"`
	URL              string   `json:"url"`
	ExpectedStatuses []int    `json:"expectedStatuses,omitempty"`
	ActualStatus     int      `json:"actualStatus,omitempty"`
	Error            string   `json:"error,omitempty"`
	SchemaErrors     []string `json:"schemaErrors,omitempty"`
}

// MatrixReport captures the Casbin policy matrix test outcome.
type MatrixReport struct {
	OK         bool   `json:"ok"`
	Package    string `json:"package"`
	Command    string `json:"command"`
	ExitCode   int    `json:"exitCode"`
	DurationMS int64  `json:"durationMs"`
	Summary    string `json:"summary,omitempty"`
	Error      string `json:"error,omitempty"`
}

// GateFailure represents one actionable failure blocking Gate G-API.
type GateFailure struct {
	Phase       string `json:"phase"`
	Code        string `json:"code"`
	OperationID string `json:"operationId,omitempty"`
	Ticket      string `json:"ticket,omitempty"`
	CaseID      string `json:"caseId,omitempty"`
	Message     string `json:"message"`
}

type structuredLogRecord struct {
	TS                string `json:"ts"`
	Level             string `json:"level"`
	Msg               string `json:"msg"`
	Service           string `json:"service"`
	Version           string `json:"version"`
	Commit            string `json:"commit"`
	TraceID           string `json:"trace_id"`
	SpanID            string `json:"span_id"`
	AccountID         string `json:"account_id"`
	BotID             string `json:"bot_id"`
	RunID             string `json:"run_id"`
	Outcome           string `json:"outcome"`
	PlannedOperations int    `json:"planned_operations"`
	ContractTotal     int    `json:"contract_total"`
	ContractPassed    int    `json:"contract_passed"`
	ContractFailed    int    `json:"contract_failed"`
	NotImplementedCnt int    `json:"not_implemented_count"`
	PolicyMatrixOK    bool   `json:"policy_matrix_ok"`
	DurationMS        int64  `json:"duration_ms"`
}

func normalizeConfig(cfg Config) Config {
	if strings.TrimSpace(cfg.BaseURL) == "" {
		cfg.BaseURL = defaultBaseURL
	}
	cfg.BaseURL = strings.TrimRight(strings.TrimSpace(cfg.BaseURL), "/")
	if strings.TrimSpace(cfg.Env) == "" {
		cfg.Env = defaultEnv
	}
	if strings.TrimSpace(cfg.SpecPath) == "" {
		cfg.SpecPath = defaultSpecPath
	}
	if strings.TrimSpace(cfg.CasesDir) == "" {
		cfg.CasesDir = defaultCasesDir
	}
	if strings.TrimSpace(cfg.UsersFile) == "" {
		cfg.UsersFile = defaultUsers
	}
	if strings.TrimSpace(cfg.OutPath) == "" {
		cfg.OutPath = defaultOutPath
	}
	if strings.TrimSpace(cfg.MatrixPackage) == "" {
		cfg.MatrixPackage = defaultMatrix
	}
	if strings.TrimSpace(cfg.GoBin) == "" {
		cfg.GoBin = "go"
	}
	if cfg.Timeout <= 0 {
		cfg.Timeout = defaultTimeout
	}
	if strings.TrimSpace(cfg.Version) == "" {
		cfg.Version = buildinfo.FullVersion()
	}
	if strings.TrimSpace(cfg.Commit) == "" {
		cfg.Commit = buildinfo.Commit()
	}
	if strings.TrimSpace(cfg.AccountID) == "" {
		cfg.AccountID = defaultAccount
	}
	if strings.TrimSpace(cfg.BotID) == "" {
		cfg.BotID = defaultBot
	}
	if strings.TrimSpace(cfg.RunID) == "" {
		cfg.RunID = "gapi-" + randomHex(6)
	}
	if strings.TrimSpace(cfg.TraceID) == "" {
		cfg.TraceID = randomHex(16)
	}
	if strings.TrimSpace(cfg.SpanID) == "" {
		cfg.SpanID = randomHex(8)
	}
	if cfg.Now == nil {
		cfg.Now = time.Now
	}
	return cfg
}

func randomHex(nBytes int) string {
	buf := make([]byte, nBytes)
	if _, err := rand.Read(buf); err != nil {
		return strings.Repeat("0", nBytes*2)
	}
	return hex.EncodeToString(buf)
}

func resolvePath(repoRoot, p string) string {
	if filepath.IsAbs(p) || strings.TrimSpace(repoRoot) == "" {
		return p
	}
	return filepath.Join(repoRoot, p)
}

func displayPath(repoRoot, p string) string {
	if strings.TrimSpace(repoRoot) == "" || !filepath.IsAbs(p) {
		return p
	}
	rel, err := filepath.Rel(repoRoot, p)
	if err != nil || strings.HasPrefix(rel, "..") {
		return p
	}
	return filepath.ToSlash(rel)
}

// Run executes all Gate G-API checks, atomically writes gates/G-API.json (when
// OutPath is non-empty), and emits the structured api.g_api log event when enabled.
func Run(ctx context.Context, cfg Config) (Report, error) {
	start := time.Now()
	cfg = normalizeConfig(cfg)

	rep := Report{
		Gate:      gateID,
		Ticket:    gateTicket,
		Version:   cfg.Version,
		Commit:    cfg.Commit,
		CheckedAt: cfg.Now().UTC().Format("2006-01-02T15:04:05Z"),
		BaseURL:   cfg.BaseURL,
		Env:       cfg.Env,
		Spec:      displayPath(cfg.RepoRoot, cfg.SpecPath),
		CasesDir:  displayPath(cfg.RepoRoot, cfg.CasesDir),
		Status:    "fail",
		Planned: PlannedReport{
			Items: []PlannedOperationItem{},
		},
		Contracts: ContractsReport{
			UncoveredOperations: []OperationRef{},
			NotImplemented:      []NotImplementedHit{},
			Failures:            []ContractFailure{},
		},
		Failures: []GateFailure{},
	}

	// Phase 1: Validate 5-part build version.
	if !fivePartVersionRe.MatchString(strings.TrimSpace(cfg.Version)) {
		rep.Failures = append(rep.Failures, GateFailure{
			Phase:   "version",
			Code:    "invalid_version",
			Message: fmt.Sprintf("version %q does not match 5-part format Major.Minor.Rel.Build.Hash", cfg.Version),
		})
	}

	// Phase 2: Load OpenAPI spec and verify zero operations are x-status: planned.
	specAbs := resolvePath(cfg.RepoRoot, cfg.SpecPath)
	doc, specErr := LoadOpenAPISpec(specAbs)
	var idx *specIndex
	if specErr != nil {
		rep.Failures = append(rep.Failures, GateFailure{
			Phase:   "planned",
			Code:    "load_error",
			Message: Redact(specErr.Error()),
		})
	} else {
		idx = newSpecIndex(doc)
		rep.Planned.TotalOperations = len(idx.all)
		rep.Contracts.SpecOperations = len(idx.all)
		for _, op := range idx.all {
			if strings.EqualFold(strings.TrimSpace(op.Status), apigen.StatusPlanned) {
				ticket := strings.TrimSpace(op.Ticket)
				if ticket == "" {
					ticket = "UNKNOWN"
				}
				opID := strings.TrimSpace(op.OperationID)
				if opID == "" {
					opID = "<missing-operationId>"
				}
				rep.Planned.Items = append(rep.Planned.Items, PlannedOperationItem{
					OperationID: opID,
					Method:      op.Method,
					Path:        op.Path,
					Status:      op.Status,
					Ticket:      ticket,
				})
				rep.Failures = append(rep.Failures, GateFailure{
					Phase:       "planned",
					Code:        "planned_operation",
					OperationID: opID,
					Ticket:      ticket,
					Message:     fmt.Sprintf("operation %s (%s %s) is still x-status: planned (ticket: %s)", opID, op.Method, op.Path, ticket),
				})
			}
		}
		rep.Planned.PlannedOperations = len(rep.Planned.Items)
		rep.Planned.ImplementedOperations = rep.Planned.TotalOperations - rep.Planned.PlannedOperations
		rep.Planned.OK = rep.Planned.TotalOperations > 0 && rep.Planned.PlannedOperations == 0
		if rep.Planned.TotalOperations == 0 {
			rep.Failures = append(rep.Failures, GateFailure{
				Phase:   "planned",
				Code:    "empty_spec",
				Message: fmt.Sprintf("OpenAPI specification %q declares zero operations", cfg.SpecPath),
			})
		}
	}

	// Phase 3: Run every contract case in tests/plan/cases/api/ through ingress.
	runContractsPhase(ctx, cfg, doc, idx, &rep)

	// Phase 4: Run the Casbin policy matrix test.
	matrixRunner := cfg.MatrixRunner
	if matrixRunner == nil {
		matrixRunner = runDefaultPolicyMatrix
	}
	rep.PolicyMatrix = matrixRunner(ctx, cfg)
	rep.PolicyMatrix.Summary = RedactDiagnostic(0, rep.PolicyMatrix.Summary)
	rep.PolicyMatrix.Error = RedactDiagnostic(0, rep.PolicyMatrix.Error)
	if !rep.PolicyMatrix.OK {
		msg := rep.PolicyMatrix.Error
		if strings.TrimSpace(msg) == "" {
			msg = fmt.Sprintf("policy matrix test %q failed (exit %d)", rep.PolicyMatrix.Package, rep.PolicyMatrix.ExitCode)
		}
		rep.Failures = append(rep.Failures, GateFailure{
			Phase:   "policy_matrix",
			Code:    "policy_matrix_failed",
			Message: RedactDiagnostic(0, msg),
		})
	}

	rep.OK = len(rep.Failures) == 0 && rep.Planned.OK && rep.Contracts.OK && rep.PolicyMatrix.OK
	if rep.OK {
		rep.Status = "pass"
	} else {
		rep.Status = "fail"
	}

	if cfg.LogJSON && cfg.LogWriter != nil {
		emitStructuredLog(cfg, rep, time.Since(start).Milliseconds())
	}

	if strings.TrimSpace(cfg.OutPath) != "" {
		outAbs := resolvePath(cfg.RepoRoot, cfg.OutPath)
		if err := WriteReportAtomic(outAbs, rep); err != nil {
			return rep, err
		}
	}

	return rep, nil
}

func runContractsPhase(ctx context.Context, cfg Config, doc *openapi3.T, idx *specIndex, rep *Report) {
	casesAbs := resolvePath(cfg.RepoRoot, cfg.CasesDir)
	usersAbs := resolvePath(cfg.RepoRoot, cfg.UsersFile)

	specs, err := apirunner.LoadCases(casesAbs)
	if err != nil {
		rep.Failures = append(rep.Failures, GateFailure{
			Phase:   "contracts",
			Code:    "load_error",
			Message: Redact(err.Error()),
		})
		return
	}

	expanded, _, err := apirunner.ExpandCasesWithSpec(specs, doc, usersAbs, cfg.Area, "")
	if err != nil {
		rep.Failures = append(rep.Failures, GateFailure{
			Phase:   "contracts",
			Code:    "load_error",
			Message: Redact(err.Error()),
		})
		return
	}
	if len(expanded) == 0 {
		rep.Failures = append(rep.Failures, GateFailure{
			Phase:   "contracts",
			Code:    "empty_cases",
			Message: fmt.Sprintf("no API contract cases found under %q", cfg.CasesDir),
		})
		return
	}

	// Gate G-API never permits silent allow_planned bypasses.
	for i := range expanded {
		expanded[i].AllowPlanned = false
	}

	// Verify 100% OpenAPI operation coverage when running the full un-filtered suite.
	if idx != nil && strings.TrimSpace(cfg.Area) == "" {
		coveredOpIDs := make(map[string]bool, len(expanded))
		coveredKeys := make(map[apigen.OperationKey]bool, len(expanded))
		for _, c := range expanded {
			if id := strings.ToLower(strings.TrimSpace(c.OperationID)); id != "" {
				coveredOpIDs[id] = true
			}
			m := strings.ToUpper(strings.TrimSpace(c.Method))
			if p := strings.TrimSpace(c.PathTemplate); p != "" {
				coveredKeys[apigen.OperationKey{Method: m, Path: p}] = true
				if op, ok := idx.lookup(c.OperationID, m, p, p); ok && op.OperationID != "" {
					coveredOpIDs[strings.ToLower(op.OperationID)] = true
				}
			}
		}
		coveredCount := 0
		for _, op := range idx.all {
			isCovered := coveredKeys[apigen.OperationKey{Method: op.Method, Path: op.Path}]
			if !isCovered && op.OperationID != "" {
				isCovered = coveredOpIDs[strings.ToLower(op.OperationID)]
			}
			if isCovered {
				coveredCount++
				continue
			}
			ticket := strings.TrimSpace(op.Ticket)
			if ticket == "" {
				ticket = "UNKNOWN"
			}
			rep.Contracts.UncoveredOperations = append(rep.Contracts.UncoveredOperations, OperationRef{
				OperationID: op.OperationID,
				Method:      op.Method,
				Path:        op.Path,
				Ticket:      ticket,
			})
			rep.Failures = append(rep.Failures, GateFailure{
				Phase:       "coverage",
				Code:        "uncovered_operation",
				OperationID: op.OperationID,
				Ticket:      ticket,
				Message:     fmt.Sprintf("operation %s (%s %s) has no contract case in %s (ticket: %s)", op.OperationID, op.Method, op.Path, cfg.CasesDir, ticket),
			})
		}
		rep.Contracts.CoveredOperations = coveredCount
	}

	client, obs := wrapHTTPClient(cfg)
	insecure := shouldSkipTLSVerify(cfg)
	runRes, runErr := apirunner.RunExpanded(ctx, expanded, apirunner.RunnerOptions{
		BaseURL:            cfg.BaseURL,
		Env:                cfg.Env,
		CasesDir:           casesAbs,
		UsersFile:          usersAbs,
		WorkDir:            cfg.WorkDir,
		Area:               cfg.Area,
		AllowPlanned:       false,
		InsecureSkipVerify: &insecure,
		Timeout:            cfg.Timeout,
		HTTPClient:         client,
		OpenAPISpec:        doc,
		TokenMintFunc:      cfg.TokenMintFunc,
	})
	if runErr != nil {
		rep.Failures = append(rep.Failures, GateFailure{
			Phase:   "contracts",
			Code:    "runner_error",
			Message: RedactDiagnostic(0, runErr.Error()),
		})
		return
	}

	rep.Contracts.Total = runRes.Total
	rep.Contracts.Passed = runRes.PassCnt
	rep.Contracts.Failed = runRes.FailCnt
	rep.Contracts.Skipped = runRes.SkipCnt

	observedByReq := make(map[string][]observed501)
	for _, h := range obs.snapshot() {
		key := h.Method + " " + h.URL
		observedByReq[key] = append(observedByReq[key], h)
	}
	consumed := make(map[string]int)
	seenNotImpl := make(map[string]bool)

	for i, c := range runRes.Cases {
		var exp apirunner.ExpandedCase
		if i < len(expanded) {
			exp = expanded[i]
		}
		reqKey := strings.ToUpper(c.Method) + " " + c.URL
		var hit501 *observed501
		if list := observedByReq[reqKey]; consumed[reqKey] < len(list) {
			h := list[consumed[reqKey]]
			consumed[reqKey]++
			hit501 = &h
		}

		if c.ActualStatus == http.StatusNotImplemented || hit501 != nil {
			ni := resolveNotImplemented(c, exp, hit501, idx)
			dedupKey := ni.CaseID + "|" + ni.OperationID + "|" + ni.Ticket + "|" + ni.Method + "|" + ni.URL
			if !seenNotImpl[dedupKey] {
				seenNotImpl[dedupKey] = true
				rep.Contracts.NotImplemented = append(rep.Contracts.NotImplemented, ni)
				rep.Failures = append(rep.Failures, GateFailure{
					Phase:       "contracts",
					Code:        "not_implemented",
					OperationID: ni.OperationID,
					Ticket:      ni.Ticket,
					CaseID:      ni.CaseID,
					Message:     fmt.Sprintf("operation %s (ticket: %s) answered HTTP 501 Not Implemented on %s %s (case %s)", ni.OperationID, ni.Ticket, ni.Method, ni.Path, ni.CaseID),
				})
			}
		}

		if c.Status == string(report.StatusPass) {
			continue
		}

		meta, _ := idx.lookup(c.OperationID, c.Method, exp.PathTemplate, c.URL)
		opID := firstNonEmpty(c.OperationID, meta.OperationID)
		ticket := strings.TrimSpace(meta.Ticket)

		errText := RedactDiagnostic(c.ActualStatus, c.Error)
		var cleanSchema []string
		for _, se := range c.SchemaErrors {
			cleanSchema = append(cleanSchema, RedactDiagnostic(c.ActualStatus, se))
		}

		authRefusal := isAuthRefusal(c.ActualStatus, c.Error)
		caseID := c.ID
		caseName := c.Name
		persona := c.Persona
		if authRefusal {
			caseID = RedactEmails(caseID)
			caseName = RedactEmails(caseName)
			persona = ""
		}

		cf := ContractFailure{
			ID:               caseID,
			Name:             caseName,
			OperationID:      opID,
			Ticket:           ticket,
			Persona:          persona,
			Method:           c.Method,
			URL:              RedactDiagnostic(c.ActualStatus, c.URL),
			ExpectedStatuses: c.ExpectedStatuses,
			ActualStatus:     c.ActualStatus,
			Error:            errText,
			SchemaErrors:     cleanSchema,
		}
		rep.Contracts.Failures = append(rep.Contracts.Failures, cf)

		if c.ActualStatus == http.StatusNotImplemented {
			continue
		}
		code := "contract_failure"
		if c.Status == string(report.StatusSkip) {
			code = "skipped_case"
		}
		detail := errText
		if len(cleanSchema) > 0 {
			if detail != "" {
				detail += "; "
			}
			detail += strings.Join(cleanSchema, "; ")
		}
		msg := fmt.Sprintf("contract case %s (%s %s) failed: %s", caseID, c.Method, cf.URL, detail)
		if opID != "" && ticket != "" {
			msg = fmt.Sprintf("contract case %s for operation %s (ticket: %s) failed: %s", caseID, opID, ticket, detail)
		}
		rep.Failures = append(rep.Failures, GateFailure{
			Phase:       "contracts",
			Code:        code,
			OperationID: opID,
			Ticket:      ticket,
			CaseID:      caseID,
			Message:     RedactDiagnostic(c.ActualStatus, msg),
		})
	}

	// Ensure any observed 501 response whose URL didn't line up with a CaseResult
	// (e.g. redirect or URL normalization) is still reported fail-closed.
	for reqKey, list := range observedByReq {
		for idxHit := consumed[reqKey]; idxHit < len(list); idxHit++ {
			h := list[idxHit]
			ni := resolveNotImplemented(
				apirunner.CaseResult{ID: "<unmatched-501>", Method: h.Method, URL: h.URL, ActualStatus: http.StatusNotImplemented},
				apirunner.ExpandedCase{},
				&h,
				idx,
			)
			dedupKey := ni.CaseID + "|" + ni.OperationID + "|" + ni.Ticket + "|" + ni.Method + "|" + ni.URL
			if !seenNotImpl[dedupKey] {
				seenNotImpl[dedupKey] = true
				rep.Contracts.NotImplemented = append(rep.Contracts.NotImplemented, ni)
				rep.Failures = append(rep.Failures, GateFailure{
					Phase:       "contracts",
					Code:        "not_implemented",
					OperationID: ni.OperationID,
					Ticket:      ni.Ticket,
					CaseID:      ni.CaseID,
					Message:     fmt.Sprintf("operation %s (ticket: %s) answered HTTP 501 Not Implemented on %s %s", ni.OperationID, ni.Ticket, ni.Method, ni.Path),
				})
			}
		}
	}

	sort.Slice(rep.Contracts.NotImplemented, func(i, j int) bool {
		if rep.Contracts.NotImplemented[i].Ticket != rep.Contracts.NotImplemented[j].Ticket {
			return rep.Contracts.NotImplemented[i].Ticket < rep.Contracts.NotImplemented[j].Ticket
		}
		if rep.Contracts.NotImplemented[i].OperationID != rep.Contracts.NotImplemented[j].OperationID {
			return rep.Contracts.NotImplemented[i].OperationID < rep.Contracts.NotImplemented[j].OperationID
		}
		return rep.Contracts.NotImplemented[i].CaseID < rep.Contracts.NotImplemented[j].CaseID
	})

	rep.Contracts.OK = runRes.Passed &&
		runRes.Total > 0 &&
		runRes.SkipCnt == 0 &&
		len(rep.Contracts.NotImplemented) == 0 &&
		len(rep.Contracts.UncoveredOperations) == 0 &&
		len(rep.Contracts.Failures) == 0
}

func resolveNotImplemented(c apirunner.CaseResult, exp apirunner.ExpandedCase, hit *observed501, idx *specIndex) NotImplementedHit {
	var bodyOpID, bodyTicket, headerTicket, bodyDetail string
	if hit != nil {
		bodyOpID = hit.BodyOpID
		bodyTicket = hit.BodyTicket
		headerTicket = hit.HeaderTicket
		bodyDetail = hit.BodyDetail
	}
	meta, _ := idx.lookup(firstNonEmpty(bodyOpID, c.OperationID, exp.OperationID), c.Method, exp.PathTemplate, c.URL)
	opID := firstNonEmpty(bodyOpID, c.OperationID, exp.OperationID, meta.OperationID, "<unknown>")
	ticket := firstNonEmpty(headerTicket, bodyTicket, meta.Ticket, "UNKNOWN")
	path := firstNonEmpty(meta.Path, exp.PathTemplate, extractURLPath(c.URL))
	detail := RedactDiagnostic(http.StatusNotImplemented, bodyDetail)
	if detail == "" {
		detail = fmt.Sprintf("operation %s returned HTTP 501 Not Implemented (ticket: %s)", opID, ticket)
	}
	return NotImplementedHit{
		CaseID:      c.ID,
		OperationID: opID,
		Ticket:      ticket,
		Method:      strings.ToUpper(c.Method),
		Path:        path,
		URL:         Redact(c.URL),
		Status:      http.StatusNotImplemented,
		Detail:      detail,
	}
}

func firstNonEmpty(vals ...string) string {
	for _, v := range vals {
		if trimmed := strings.TrimSpace(v); trimmed != "" {
			return trimmed
		}
	}
	return ""
}

func runDefaultPolicyMatrix(ctx context.Context, cfg Config) MatrixReport {
	pkg := strings.TrimSpace(cfg.MatrixPackage)
	if pkg == "" {
		pkg = defaultMatrix
	}
	goBin := strings.TrimSpace(cfg.GoBin)
	if goBin == "" {
		goBin = "go"
	}
	args := []string{"test", "-race", "-count=1", pkg}
	cmd := exec.CommandContext(ctx, goBin, args...)
	if strings.TrimSpace(cfg.RepoRoot) != "" {
		cmd.Dir = cfg.RepoRoot
	}
	cmd.Env = scrubSubprocessEnv(os.Environ())

	var out bytes.Buffer
	cmd.Stdout = &out
	cmd.Stderr = &out

	start := time.Now()
	err := cmd.Run()
	elapsed := time.Since(start).Milliseconds()

	exitCode := 0
	if err != nil {
		var ee *exec.ExitError
		if errors.As(err, &ee) {
			exitCode = ee.ExitCode()
		} else {
			exitCode = 1
		}
	}

	rawText := strings.TrimSpace(RedactDiagnostic(0, out.String()))
	summary := lastNonEmptyLine(rawText)
	rep := MatrixReport{
		OK:         err == nil && exitCode == 0,
		Package:    pkg,
		Command:    goBin + " " + strings.Join(args, " "),
		ExitCode:   exitCode,
		DurationMS: elapsed,
		Summary:    summary,
	}
	if !rep.OK {
		if rawText != "" {
			rep.Error = truncateText(rawText, 2000)
		} else if err != nil {
			rep.Error = Redact(err.Error())
		}
	}
	return rep
}

func scrubSubprocessEnv(env []string) []string {
	out := make([]string, 0, len(env))
	for _, kv := range env {
		k, _, _ := strings.Cut(kv, "=")
		switch k {
		case "MAKEFLAGS", "MAKEOVERRIDES", "MFLAGS", "GNUMAKEFLAGS":
			continue
		default:
			out = append(out, kv)
		}
	}
	return out
}

func lastNonEmptyLine(s string) string {
	lines := strings.Split(s, "\n")
	for i := len(lines) - 1; i >= 0; i-- {
		if trimmed := strings.TrimSpace(lines[i]); trimmed != "" {
			return trimmed
		}
	}
	return ""
}

func truncateText(s string, maxLen int) string {
	if len(s) <= maxLen {
		return s
	}
	return s[:maxLen] + "...(truncated)"
}

// WriteReportAtomic writes rep as pretty-printed JSON with a trailing newline
// using a temp file in the destination directory and atomic rename.
func WriteReportAtomic(outPath string, rep Report) error {
	dir := filepath.Dir(outPath)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return fmt.Errorf("create output directory %q: %w", dir, err)
	}
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	enc.SetIndent("", "  ")
	if err := enc.Encode(rep); err != nil {
		return fmt.Errorf("marshal gate report: %w", err)
	}
	data := buf.Bytes()

	tmp, err := os.CreateTemp(dir, ".G-API.*.tmp")
	if err != nil {
		return fmt.Errorf("create temp gate report: %w", err)
	}
	tmpName := tmp.Name()
	cleanup := true
	defer func() {
		if cleanup {
			_ = os.Remove(tmpName)
		}
	}()

	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		return fmt.Errorf("write temp gate report: %w", err)
	}
	if err := tmp.Chmod(0o644); err != nil {
		_ = tmp.Close()
		return fmt.Errorf("chmod temp gate report: %w", err)
	}
	if err := tmp.Close(); err != nil {
		return fmt.Errorf("close temp gate report: %w", err)
	}
	if err := os.Rename(tmpName, outPath); err != nil {
		return fmt.Errorf("rename temp gate report to %q: %w", outPath, err)
	}
	cleanup = false
	return nil
}

func emitStructuredLog(cfg Config, rep Report, durationMS int64) {
	outcome := "passed"
	if !rep.OK {
		outcome = "failed"
	}
	rec := structuredLogRecord{
		TS:                cfg.Now().UTC().Format(time.RFC3339Nano),
		Level:             "info",
		Msg:               logEventName,
		Service:           gateService,
		Version:           rep.Version,
		Commit:            rep.Commit,
		TraceID:           cfg.TraceID,
		SpanID:            cfg.SpanID,
		AccountID:         cfg.AccountID,
		BotID:             cfg.BotID,
		RunID:             cfg.RunID,
		Outcome:           outcome,
		PlannedOperations: rep.Planned.PlannedOperations,
		ContractTotal:     rep.Contracts.Total,
		ContractPassed:    rep.Contracts.Passed,
		ContractFailed:    rep.Contracts.Failed,
		NotImplementedCnt: len(rep.Contracts.NotImplemented),
		PolicyMatrixOK:    rep.PolicyMatrix.OK,
		DurationMS:        durationMS,
	}
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(rec); err != nil {
		return
	}
	_, _ = cfg.LogWriter.Write(buf.Bytes())
}
