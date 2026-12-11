// Command routes_diff boots each HUGO HTTP server router wired with in-memory
// fakes, walks every registered Chi route, and compares registered routes
// against the OpenAPI document in both directions (CON-OPENAPI-SYNC).
package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"net/http"
	"os"
	"sort"
	"strings"
	"time"

	"github.com/getkin/kin-openapi/openapi3"
	"github.com/go-chi/chi/v5"

	"github.com/hugo-ai/hugo/api/gen"
	"github.com/hugo-ai/hugo/internal/buildinfo"
	"github.com/hugo-ai/hugo/internal/httpx"
	"github.com/hugo-ai/hugo/pkg/ports"
	"github.com/hugo-ai/hugo/pkg/ports/core/fakes"
)

// RouteKey uniquely identifies an HTTP route by uppercase method and normalized path template.
type RouteKey struct {
	Method string
	Path   string
}

func (k RouteKey) String() string {
	return k.Method + " " + k.Path
}

// SpecOperation captures OpenAPI metadata needed for bidirectional route comparison.
type SpecOperation struct {
	OperationID string
	Method      string
	Path        string
	Status      string
	HasStatus   bool
	Ticket      string
	HasTicket   bool
	Process     string
}

// ServerTarget pairs a named booted Chi router with the OpenAPI operations it must satisfy.
type ServerTarget struct {
	Name               string
	Router             chi.Router
	PrimarySpec        *openapi3.T
	AllowedExtra       map[RouteKey]SpecOperation
	RequireExtraTicket bool
}

// DiffResult summarizes route comparison counts and violations for one server target.
type DiffResult struct {
	Server              string
	WalkedRoutes        int
	PrimaryOps          int
	ImplementedOps      int
	PlannedOps          int
	InternalOps         int
	InternalImplemented int
	InternalPlanned     int
	InternalMatched     int
	Violations          []string
}

// FakeServerDeps holds deterministic in-memory port fakes used when booting servers
// for route inspection without live databases, brokers, or external providers.
type FakeServerDeps struct {
	Clock    ports.Clock
	Tx       *fakes.MemoryTx
	Secrets  ports.Secrets
	Blobs    ports.Blobs
	Bus      ports.Bus
	Commands ports.Commands
	Appliers ports.Appliers
}

// NewFakeServerDeps constructs a deterministic set of in-memory core port fakes.
func NewFakeServerDeps() *FakeServerDeps {
	clk := fakes.NewFakeClock(time.Date(2026, 12, 10, 0, 0, 0, 0, time.UTC))
	return &FakeServerDeps{
		Clock:    clk,
		Tx:       fakes.NewMemoryTx(),
		Secrets:  fakes.NewMemorySecrets(),
		Blobs:    fakes.NewMemoryBlobs(clk),
		Bus:      fakes.NewMemoryBus(clk),
		Commands: fakes.NewMemoryCommands(clk),
		Appliers: fakes.NewMemoryAppliers(),
	}
}

func main() {
	os.Exit(runCLI(os.Args[1:], os.Stdout, os.Stderr))
}

func runCLI(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("routes_diff", flag.ContinueOnError)
	fs.SetOutput(stderr)
	specPath := fs.String("spec", "api/openapi/hugo.v1.yaml", "path to primary OpenAPI specification")
	internalSpecPath := fs.String("internal-spec", "api/openapi/internal.yaml", "path to internal OpenAPI specification (optional)")
	verbose := fs.Bool("verbose", false, "print per-server route counts")
	if err := fs.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return 0
		}
		return 2
	}

	primaryDoc, err := LoadOpenAPISpec(*specPath)
	if err != nil {
		fmt.Fprintf(stderr, "routes-diff: load primary spec %s: %v\n", *specPath, err)
		return 1
	}

	var internalDoc *openapi3.T
	if strings.TrimSpace(*internalSpecPath) != "" {
		internalDoc, err = LoadOpenAPISpec(*internalSpecPath)
		if err != nil {
			fmt.Fprintf(stderr, "routes-diff: load internal spec %s: %v\n", *internalSpecPath, err)
			return 1
		}
	}

	deps := NewFakeServerDeps()
	targets := DefaultServerTargets(primaryDoc, internalDoc, deps)
	results, violations := CompareAllServers(targets)
	violations = append(violations, ValidateInternalSpecStatuses(internalDoc)...)

	if len(violations) > 0 {
		fmt.Fprintf(stderr, "openapi routes-diff FAILED (%d violation(s)):\n", len(violations))
		for _, v := range violations {
			fmt.Fprintf(stderr, "  - %s\n", v)
		}
		return 1
	}

	var parts []string
	for _, res := range results {
		if *verbose {
			fmt.Fprintf(
				stdout,
				"  %-12s walked=%d primary=%d implemented=%d planned=%d internal=%d (impl=%d planned=%d matched=%d)\n",
				res.Server, res.WalkedRoutes, res.PrimaryOps, res.ImplementedOps, res.PlannedOps,
				res.InternalOps, res.InternalImplemented, res.InternalPlanned, res.InternalMatched,
			)
		}
		parts = append(parts, fmt.Sprintf("%s=%d", res.Server, res.WalkedRoutes))
	}
	fmt.Fprintf(stdout, "openapi routes-diff: OK (%s)\n", strings.Join(parts, ", "))
	return 0
}

// LoadOpenAPISpec loads and structurally validates an OpenAPI 3.x document (resolving external $refs).
func LoadOpenAPISpec(path string) (*openapi3.T, error) {
	loader := openapi3.NewLoader()
	loader.IsExternalRefsAllowed = true
	doc, err := loader.LoadFromFile(path)
	if err != nil {
		return nil, err
	}
	if err := doc.Validate(context.Background(), openapi3.DisableExamplesValidation()); err != nil {
		return nil, err
	}
	return doc, nil
}

// ValidateInternalSpecStatuses checks every operation in internal.yaml (including
// processes not backed by a Chi server target, such as hugo-fakes) for valid
// x-status enum values and non-empty x-ticket when x-ticket is declared.
func ValidateInternalSpecStatuses(internalDoc *openapi3.T) []string {
	if internalDoc == nil {
		return nil
	}
	ops := ExtractSpecOperations(internalDoc)
	var violations []string
	for _, key := range sortedSpecKeys(ops) {
		op := ops[key]
		status := strings.TrimSpace(op.Status)
		switch status {
		case gen.StatusPlanned:
			if op.HasTicket && strings.TrimSpace(op.Ticket) == "" {
				violations = append(
					violations,
					fmt.Sprintf("internal spec empty x-ticket: %s %s (%s) declares empty x-ticket",
						op.Method, op.Path, opLabel(op.OperationID)),
				)
			}
		case "", "implemented", "deprecated":
			if op.HasStatus && status == "" {
				violations = append(
					violations,
					fmt.Sprintf("invalid x-status in internal spec: %s %s (%s) has empty x-status (expected planned, implemented, or deprecated)",
						op.Method, op.Path, opLabel(op.OperationID)),
				)
			}
		default:
			violations = append(
				violations,
				fmt.Sprintf("invalid x-status in internal spec: %s %s (%s) has unsupported x-status %q (expected planned, implemented, or deprecated)",
					op.Method, op.Path, opLabel(op.OperationID), op.Status),
			)
		}
	}
	return violations
}

// DefaultServerTargets boots each HUGO HTTP server router using in-memory fakes.
// Before INF-CLOUD-SKELETON and INF-HUGOD-SKELETON wire concrete handlers, hugo-cloud
// and hugod mount the generated planned router (api/gen.MountPlanned) with httpx
// middleware and /healthz so every route is walked against api/openapi/.
func DefaultServerTargets(primary *openapi3.T, internal *openapi3.T, deps *FakeServerDeps) []ServerTarget {
	if deps == nil {
		deps = NewFakeServerDeps()
	}
	mountInternal := internal != nil
	cloudExtra := internalOpsForProcess(internal, "hugo-cloud")
	hugodExtra := internalOpsForProcess(internal, "hugod")
	boxdExtra := internalOpsForProcess(internal, "hugo-boxd")

	targets := []ServerTarget{
		{
			Name:         "hugo-cloud",
			Router:       bootAPIServerRouter("hugo-cloud", primary, mountInternal, deps),
			PrimarySpec:  primary,
			AllowedExtra: cloudExtra,
		},
		{
			Name:         "hugod",
			Router:       bootAPIServerRouter("hugod", primary, mountInternal, deps),
			PrimarySpec:  primary,
			AllowedExtra: hugodExtra,
		},
	}

	if mountInternal {
		targets = append(targets, ServerTarget{
			Name:         "hugo-boxd",
			Router:       bootInternalOnlyRouter("hugo-boxd", deps),
			AllowedExtra: boxdExtra,
		})
	}

	return targets
}

func bootAPIServerRouter(serviceName string, spec *openapi3.T, withHealthz bool, deps *FakeServerDeps) chi.Router {
	r := chi.NewRouter()
	r.Use(httpx.RequestID)
	r.Use(httpx.VersionHeaders)
	r.Use(httpx.Recover)
	r.Use(httpx.RateLimit(httpx.RateLimitConfig{
		Requests: 1000,
		Window:   time.Minute,
		Clock:    deps.Clock,
	}))
	if withHealthz {
		r.Method(http.MethodGet, "/healthz", buildinfo.Handler(serviceName))
	}
	gen.MountPlanned(r, nil, gen.WithPlannedSpec(spec))
	return r
}

func bootInternalOnlyRouter(serviceName string, deps *FakeServerDeps) chi.Router {
	r := chi.NewRouter()
	r.Use(httpx.RequestID)
	r.Use(httpx.VersionHeaders)
	r.Use(httpx.Recover)
	r.Use(httpx.RateLimit(httpx.RateLimitConfig{
		Requests: 1000,
		Window:   time.Minute,
		Clock:    deps.Clock,
	}))
	r.Method(http.MethodGet, "/healthz", buildinfo.Handler(serviceName))
	return r
}

// CompareAllServers compares every target in order and aggregates all violations.
func CompareAllServers(targets []ServerTarget) ([]DiffResult, []string) {
	results := make([]DiffResult, 0, len(targets))
	var allViolations []string
	for _, target := range targets {
		res := CompareRouter(target)
		results = append(results, res)
		allViolations = append(allViolations, res.Violations...)
	}
	return results, allViolations
}

// CompareRouter walks target.Router and validates it in both directions against
// target.PrimarySpec and target.AllowedExtra (process-scoped internal.yaml operations).
func CompareRouter(target ServerTarget) DiffResult {
	res := DiffResult{Server: target.Name}

	walked, err := WalkChiRouter(target.Router)
	if err != nil {
		res.Violations = append(res.Violations, fmt.Sprintf("walk %s Chi router: %v", target.Name, err))
		return res
	}
	res.WalkedRoutes = len(walked)

	primaryOps := ExtractSpecOperations(target.PrimarySpec)
	res.PrimaryOps = len(primaryOps)

	if len(walked) == 0 && len(primaryOps) == 0 && len(target.AllowedExtra) > 0 {
		res.Violations = append(
			res.Violations,
			fmt.Sprintf("empty router on %s: no routes registered on Chi router", target.Name),
		)
	}

	// Direction 1: every route registered on Chi must exist in the OpenAPI document.
	walkedKeys := sortedRouteKeys(walked)
	for _, key := range walkedKeys {
		if _, ok := primaryOps[key]; ok {
			continue
		}
		if _, ok := target.AllowedExtra[key]; ok {
			res.InternalMatched++
			continue
		}
		res.Violations = append(
			res.Violations,
			fmt.Sprintf("undocumented route on %s: %s %s is registered on Chi router but missing from OpenAPI document",
				target.Name, key.Method, key.Path),
		)
	}

	// Direction 2a: every operation in PrimarySpec must either be registered as implemented
	// or marked x-status: planned with a non-empty x-ticket.
	primaryKeys := sortedSpecKeys(primaryOps)
	for _, key := range primaryKeys {
		op := primaryOps[key]
		status := strings.TrimSpace(op.Status)
		switch status {
		case gen.StatusPlanned:
			res.PlannedOps++
			if strings.TrimSpace(op.Ticket) == "" {
				res.Violations = append(
					res.Violations,
					fmt.Sprintf("planned operation without x-ticket on %s: %s %s (%s) declares x-status: planned without a non-empty x-ticket",
						target.Name, op.Method, op.Path, opLabel(op.OperationID)),
				)
			}
		case "", "implemented", "deprecated":
			if op.HasStatus && status == "" {
				res.Violations = append(
					res.Violations,
					fmt.Sprintf("invalid x-status on %s: %s %s (%s) has empty x-status (expected planned, implemented, or deprecated)",
						target.Name, op.Method, op.Path, opLabel(op.OperationID)),
				)
				continue
			}
			res.ImplementedOps++
			if !walked[key] {
				res.Violations = append(
					res.Violations,
					fmt.Sprintf("missing route on %s: %s %s (%s) is declared in OpenAPI (x-status: %q) but not registered on Chi router",
						target.Name, op.Method, op.Path, opLabel(op.OperationID), status),
				)
			}
		default:
			res.Violations = append(
				res.Violations,
				fmt.Sprintf("invalid x-status on %s: %s %s (%s) has unsupported x-status %q (expected planned, implemented, or deprecated)",
					target.Name, op.Method, op.Path, opLabel(op.OperationID), status),
			)
		}
	}

	// Direction 2b: every process-scoped internal operation in AllowedExtra must also
	// declare a valid x-status and, when not planned, be registered on target.Router.
	extraKeys := sortedSpecKeys(target.AllowedExtra)
	for _, key := range extraKeys {
		if _, inPrimary := primaryOps[key]; inPrimary {
			continue
		}
		res.InternalOps++
		op := target.AllowedExtra[key]
		status := strings.TrimSpace(op.Status)
		switch status {
		case gen.StatusPlanned:
			res.InternalPlanned++
			if (target.RequireExtraTicket || op.HasTicket) && strings.TrimSpace(op.Ticket) == "" {
				res.Violations = append(
					res.Violations,
					fmt.Sprintf("planned internal operation without x-ticket on %s: %s %s (%s) declares x-status: planned without a non-empty x-ticket",
						target.Name, op.Method, op.Path, opLabel(op.OperationID)),
				)
			}
		case "", "implemented", "deprecated":
			if op.HasStatus && status == "" {
				res.Violations = append(
					res.Violations,
					fmt.Sprintf("invalid x-status on %s: %s %s (%s) has empty x-status in internal spec (expected planned, implemented, or deprecated)",
						target.Name, op.Method, op.Path, opLabel(op.OperationID)),
				)
				continue
			}
			res.InternalImplemented++
			if !walked[key] {
				res.Violations = append(
					res.Violations,
					fmt.Sprintf("missing internal route on %s: %s %s (%s) is declared in internal OpenAPI (x-status: %q) but not registered on Chi router",
						target.Name, op.Method, op.Path, opLabel(op.OperationID), status),
				)
			}
		default:
			res.Violations = append(
				res.Violations,
				fmt.Sprintf("invalid x-status on %s: %s %s (%s) has unsupported x-status %q in internal spec (expected planned, implemented, or deprecated)",
					target.Name, op.Method, op.Path, opLabel(op.OperationID), status),
			)
		}
	}

	return res
}

// WalkChiRouter returns the normalized set of (method, path) routes registered on r.
func WalkChiRouter(r chi.Router) (map[RouteKey]bool, error) {
	if r == nil {
		return nil, errors.New("router is nil")
	}
	routes := make(map[RouteKey]bool)
	err := chi.Walk(r, func(method, route string, _ http.Handler, _ ...func(http.Handler) http.Handler) error {
		m := strings.ToUpper(strings.TrimSpace(method))
		p := NormalizePath(route)
		if m == "" || p == "" {
			return nil
		}
		routes[RouteKey{Method: m, Path: p}] = true
		return nil
	})
	if err != nil {
		return nil, err
	}
	return routes, nil
}

// ExtractSpecOperations extracts all HTTP operations keyed by normalized (method, path).
func ExtractSpecOperations(doc *openapi3.T) map[RouteKey]SpecOperation {
	ops := make(map[RouteKey]SpecOperation)
	if doc == nil || doc.Paths == nil {
		return ops
	}
	for rawPath, pathItem := range doc.Paths.Map() {
		if pathItem == nil {
			continue
		}
		normPath := NormalizePath(rawPath)
		for method, op := range pathItem.Operations() {
			if op == nil {
				continue
			}
			m := strings.ToUpper(strings.TrimSpace(method))
			status, hasStatus := extensionStringWithPresence(op.Extensions, "x-status")
			ticket, hasTicket := extensionStringWithPresence(op.Extensions, "x-ticket")
			process, _ := extensionStringWithPresence(op.Extensions, "x-process")
			ops[RouteKey{Method: m, Path: normPath}] = SpecOperation{
				OperationID: op.OperationID,
				Method:      m,
				Path:        normPath,
				Status:      status,
				HasStatus:   hasStatus,
				Ticket:      ticket,
				HasTicket:   hasTicket,
				Process:     process,
			}
		}
	}
	return ops
}

func internalOpsForProcess(doc *openapi3.T, process string) map[RouteKey]SpecOperation {
	all := ExtractSpecOperations(doc)
	if len(all) == 0 {
		return nil
	}
	filtered := make(map[RouteKey]SpecOperation)
	for k, op := range all {
		if op.Process == "every-process" || op.Process == process {
			filtered[k] = op
		}
	}
	return filtered
}

// NormalizePath canonicalizes Chi and OpenAPI path templates: collapses duplicate
// slashes, trims trailing slashes (preserving "/"), and strips Chi inline parameter
// regex constraints (e.g. "{id:[0-9]+}" -> "{id}") without altering colon-action
// suffixes outside braces (e.g. "{providerId}:test").
func NormalizePath(raw string) string {
	p := strings.TrimSpace(raw)
	if p == "" {
		return ""
	}
	if !strings.HasPrefix(p, "/") {
		p = "/" + p
	}
	for strings.Contains(p, "//") {
		p = strings.ReplaceAll(p, "//", "/")
	}
	if len(p) > 1 {
		p = strings.TrimRight(p, "/")
	}
	return stripChiParamRegexes(p)
}

func stripChiParamRegexes(p string) string {
	if !strings.Contains(p, "{") {
		return p
	}
	var b strings.Builder
	b.Grow(len(p))
	for i := 0; i < len(p); {
		if p[i] != '{' {
			b.WriteByte(p[i])
			i++
			continue
		}
		// Scan matching closing brace supporting nested quantifier braces like {id:[a-z]{2,4}}.
		depth := 0
		end := -1
		for j := i; j < len(p); j++ {
			if p[j] == '{' {
				depth++
			} else if p[j] == '}' {
				depth--
				if depth == 0 {
					end = j
					break
				}
			}
		}
		if end == -1 {
			b.WriteString(p[i:])
			break
		}
		inner := p[i+1 : end]
		if name, _, hasColon := strings.Cut(inner, ":"); hasColon && strings.TrimSpace(name) != "" {
			b.WriteByte('{')
			b.WriteString(strings.TrimSpace(name))
			b.WriteByte('}')
		} else {
			b.WriteString(p[i : end+1])
		}
		i = end + 1
	}
	return b.String()
}

func extensionStringWithPresence(ext map[string]any, key string) (string, bool) {
	if ext == nil {
		return "", false
	}
	v, ok := ext[key]
	if !ok {
		return "", false
	}
	if v == nil {
		return "", true
	}
	switch s := v.(type) {
	case string:
		return s, true
	case json.RawMessage:
		var out string
		if err := json.Unmarshal(s, &out); err == nil {
			return out, true
		}
		return strings.Trim(string(s), `"`), true
	default:
		return fmt.Sprint(s), true
	}
}

func sortedRouteKeys(m map[RouteKey]bool) []RouteKey {
	keys := make([]RouteKey, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Slice(keys, func(i, j int) bool {
		if keys[i].Path != keys[j].Path {
			return keys[i].Path < keys[j].Path
		}
		return keys[i].Method < keys[j].Method
	})
	return keys
}

func sortedSpecKeys(m map[RouteKey]SpecOperation) []RouteKey {
	keys := make([]RouteKey, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Slice(keys, func(i, j int) bool {
		if keys[i].Path != keys[j].Path {
			return keys[i].Path < keys[j].Path
		}
		return keys[i].Method < keys[j].Method
	})
	return keys
}

func opLabel(id string) string {
	if strings.TrimSpace(id) == "" {
		return "<unnamed>"
	}
	return id
}
