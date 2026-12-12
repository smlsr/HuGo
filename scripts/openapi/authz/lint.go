// Command authz lints OpenAPI operations for x-authz / public-route declarations
// against config/casbin/policy.csv and generates api/gen/authz.gen.go
// (AUTH-XAUTHZ-LINT, docs/spec/AUTH-TENANCY.md §5).
package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"sort"
	"strings"

	"github.com/getkin/kin-openapi/openapi3"

	authzload "github.com/hugo-ai/hugo/internal/authz/load"
)

// PolicyPair represents one Casbin (obj, act) pair present in policy.csv.
type PolicyPair struct {
	Obj string
	Act string
}

// PolicyMatrix holds the set of valid Casbin objects and (obj, act) pairs
// loaded from config/casbin/policy.csv.
type PolicyMatrix struct {
	Pairs   map[PolicyPair]bool
	Objects map[string]bool
}

// HasObject reports whether obj appears in at least one policy row.
func (m *PolicyMatrix) HasObject(obj string) bool {
	if m == nil {
		return false
	}
	return m.Objects[obj]
}

// HasPair reports whether (obj, act) appears in the policy matrix.
func (m *PolicyMatrix) HasPair(obj, act string) bool {
	if m == nil {
		return false
	}
	return m.Pairs[PolicyPair{Obj: obj, Act: act}]
}

// OperationAuthz records a validated protected OpenAPI operation's Casbin pair.
type OperationAuthz struct {
	OperationID string
	Method      string
	Path        string
	Obj         string
	Act         string
}

// PublicOperation records a validated public OpenAPI operation (`security: []`).
type PublicOperation struct {
	OperationID string
	Method      string
	Path        string
	Reason      string
}

// Violation describes one x-authz lint failure on a specific OpenAPI operation.
type Violation struct {
	Spec        string
	OperationID string
	Method      string
	Path        string
	Message     string
}

func (v Violation) String() string {
	label := v.OperationID
	if strings.TrimSpace(label) == "" {
		label = "<missing operationId>"
	}
	if v.Spec != "" {
		return fmt.Sprintf("%s: operation %s (%s %s): %s", v.Spec, label, v.Method, v.Path, v.Message)
	}
	return fmt.Sprintf("operation %s (%s %s): %s", label, v.Method, v.Path, v.Message)
}

// NamedSpec pairs a human-readable source name with a parsed OpenAPI document.
type NamedSpec struct {
	Name string
	Doc  *openapi3.T
}

// LintResult aggregates validated protected/public operations and any lint violations.
type LintResult struct {
	Protected  []OperationAuthz
	Public     []PublicOperation
	Violations []Violation
}

// OK reports whether lint produced zero violations.
func (r *LintResult) OK() bool {
	return r != nil && len(r.Violations) == 0
}

func main() {
	os.Exit(runCLI(os.Args[1:], os.Stdout, os.Stderr))
}

func runCLI(args []string, stdout, stderr io.Writer) int {
	subcmd := "lint"
	if len(args) > 0 && !strings.HasPrefix(args[0], "-") {
		subcmd = args[0]
		args = args[1:]
	}

	switch subcmd {
	case "lint", "gen":
	default:
		fmt.Fprintf(stderr, "openapi x-authz: unknown subcommand %q (expected lint or gen)\n", subcmd)
		return 2
	}

	fs := flag.NewFlagSet("authz "+subcmd, flag.ContinueOnError)
	fs.SetOutput(stderr)
	specPath := fs.String("spec", "api/openapi/hugo.v1.yaml", "path to primary OpenAPI specification")
	internalSpecPath := fs.String("internal-spec", "api/openapi/internal.yaml", "path to internal OpenAPI specification (empty to skip)")
	policyPath := fs.String("policy", "config/casbin/policy.csv", "path to Casbin policy CSV")
	outPath := fs.String("out", "api/gen/authz.gen.go", "output path for generated Go table (gen only)")
	pkgName := fs.String("package", "gen", "Go package name for generated table (gen only)")
	verbose := fs.Bool("verbose", false, "print summary counts")
	if err := fs.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return 0
		}
		return 2
	}

	matrix, err := LoadMatrix(*policyPath)
	if err != nil {
		fmt.Fprintf(stderr, "openapi x-authz: load policy %s: %v\n", *policyPath, err)
		return 1
	}

	primaryDoc, err := LoadOpenAPISpec(*specPath)
	if err != nil {
		fmt.Fprintf(stderr, "openapi x-authz: load primary spec %s: %v\n", *specPath, err)
		return 1
	}

	primaryRes, err := LintSpec(primaryDoc, matrix)
	if err != nil {
		fmt.Fprintf(stderr, "openapi x-authz: lint %s: %v\n", *specPath, err)
		return 1
	}

	specs := []NamedSpec{{Name: *specPath, Doc: primaryDoc}}
	if strings.TrimSpace(*internalSpecPath) != "" {
		internalDoc, err := LoadOpenAPISpec(*internalSpecPath)
		if err != nil {
			fmt.Fprintf(stderr, "openapi x-authz: load internal spec %s: %v\n", *internalSpecPath, err)
			return 1
		}
		specs = append(specs, NamedSpec{Name: *internalSpecPath, Doc: internalDoc})
	}

	allRes, err := LintDocuments(specs, matrix)
	if err != nil {
		fmt.Fprintf(stderr, "openapi x-authz: lint failed: %v\n", err)
		return 1
	}

	if !allRes.OK() {
		fmt.Fprintf(stderr, "openapi x-authz %s FAILED (%d violation(s)):\n", subcmd, len(allRes.Violations))
		for _, v := range allRes.Violations {
			fmt.Fprintf(stderr, "  - %s\n", v.String())
		}
		return 1
	}

	if subcmd == "gen" {
		if err := WriteAuthzGo(*outPath, primaryRes, *pkgName, *specPath, *policyPath); err != nil {
			fmt.Fprintf(stderr, "openapi x-authz gen: %v\n", err)
			return 1
		}
		if *verbose {
			fmt.Fprintf(stdout, "openapi x-authz gen: wrote %s (protected=%d, public=%d, matrix_pairs=%d)\n",
				*outPath, len(primaryRes.Protected), len(primaryRes.Public), len(matrix.Pairs))
		} else {
			fmt.Fprintf(stdout, "openapi x-authz gen: wrote %s (protected=%d, public=%d)\n",
				*outPath, len(primaryRes.Protected), len(primaryRes.Public))
		}
		return 0
	}

	fmt.Fprintf(stdout, "openapi x-authz lint: OK (protected=%d, public=%d, matrix_pairs=%d)\n",
		len(allRes.Protected), len(allRes.Public), len(matrix.Pairs))
	return 0
}

// LoadMatrix parses policyPath using internal/authz/load.ParsePolicy and builds
// the PolicyMatrix of valid Casbin objects and (obj, act) pairs.
func LoadMatrix(policyPath string) (*PolicyMatrix, error) {
	f, err := os.Open(policyPath)
	if err != nil {
		return nil, fmt.Errorf("open policy file: %w", err)
	}
	defer func() { _ = f.Close() }()
	return ParseMatrix(f)
}

// ParseMatrix parses a Casbin policy CSV stream into a PolicyMatrix.
func ParseMatrix(r io.Reader) (*PolicyMatrix, error) {
	rows, err := authzload.ParsePolicy(r)
	if err != nil {
		return nil, err
	}
	m := &PolicyMatrix{
		Pairs:   make(map[PolicyPair]bool),
		Objects: make(map[string]bool),
	}
	for _, row := range rows {
		m.Objects[row.Obj] = true
		m.Pairs[PolicyPair{Obj: row.Obj, Act: row.Act}] = true
	}
	return m, nil
}

// LoadOpenAPISpec loads and validates an OpenAPI 3.x document from disk,
// resolving external $refs.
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

// LoadOpenAPISpecData loads and validates an OpenAPI 3.x document from bytes.
func LoadOpenAPISpecData(data []byte) (*openapi3.T, error) {
	loader := openapi3.NewLoader()
	doc, err := loader.LoadFromData(data)
	if err != nil {
		return nil, err
	}
	if err := doc.Validate(context.Background(), openapi3.DisableExamplesValidation()); err != nil {
		return nil, err
	}
	return doc, nil
}

// LintSpec validates every operation in doc against matrix.
func LintSpec(doc *openapi3.T, matrix *PolicyMatrix) (*LintResult, error) {
	return LintDocuments([]NamedSpec{{Doc: doc}}, matrix)
}

// LintDocuments validates every operation across specs against matrix, including
// cross-document duplicate operationId detection.
func LintDocuments(specs []NamedSpec, matrix *PolicyMatrix) (*LintResult, error) {
	if matrix == nil {
		return nil, errors.New("policy matrix must not be nil")
	}

	res := &LintResult{}
	seenOps := make(map[string]string)

	for _, ns := range specs {
		if ns.Doc == nil {
			return nil, fmt.Errorf("openapi document %q must not be nil", ns.Name)
		}
		if ns.Doc.Paths == nil {
			continue
		}

		pathMap := ns.Doc.Paths.Map()
		paths := make([]string, 0, len(pathMap))
		for p := range pathMap {
			paths = append(paths, p)
		}
		sort.Strings(paths)

		for _, path := range paths {
			pathItem := pathMap[path]
			if pathItem == nil {
				continue
			}

			opMap := pathItem.Operations()
			methods := make([]string, 0, len(opMap))
			for m := range opMap {
				methods = append(methods, m)
			}
			sort.Strings(methods)

			for _, method := range methods {
				op := opMap[method]
				if op == nil {
					continue
				}
				upperMethod := strings.ToUpper(strings.TrimSpace(method))
				opID := strings.TrimSpace(op.OperationID)

				addViolation := func(msg string) {
					res.Violations = append(res.Violations, Violation{
						Spec:        ns.Name,
						OperationID: opID,
						Method:      upperMethod,
						Path:        path,
						Message:     msg,
					})
				}

				if opID == "" {
					addViolation("missing operationId")
				} else if prev, dup := seenOps[opID]; dup {
					addViolation(fmt.Sprintf("duplicate operationId (first seen at %s)", prev))
				} else {
					seenOps[opID] = fmt.Sprintf("%s %s", upperMethod, path)
				}

				if op.Security == nil {
					addViolation("missing security declaration (must declare non-empty security with x-authz, or security: [] with x-public-reason)")
					continue
				}

				_, hasAuthz := op.Extensions["x-authz"]
				pubReason, hasPubReason, pubReasonErr := extractStringExtension(op.Extensions, "x-public-reason")

				if len(*op.Security) == 0 {
					if !hasPubReason || pubReasonErr != nil || strings.TrimSpace(pubReason) == "" {
						if pubReasonErr != nil {
							addViolation(fmt.Sprintf("public operation (security: []) has invalid x-public-reason: %v", pubReasonErr))
						} else {
							addViolation("public operation (security: []) must declare a non-empty x-public-reason")
						}
					}
					if hasAuthz {
						addViolation("public operation (security: []) must not declare x-authz")
					}
					if opID != "" && hasPubReason && pubReasonErr == nil && strings.TrimSpace(pubReason) != "" && !hasAuthz {
						res.Public = append(res.Public, PublicOperation{
							OperationID: opID,
							Method:      upperMethod,
							Path:        path,
							Reason:      strings.TrimSpace(pubReason),
						})
					}
					continue
				}

				// Protected operation: verify no anonymous `{}` requirement exists.
				hasEmptyReq := false
				for _, req := range *op.Security {
					if len(req) == 0 {
						hasEmptyReq = true
						break
					}
				}
				if hasEmptyReq {
					addViolation("security must not contain empty requirement {}; use security: [] with x-public-reason for public operations")
				}

				if hasPubReason {
					addViolation("protected operation must not declare x-public-reason")
				}

				if !hasAuthz {
					addViolation("protected operation missing x-authz {obj, act}")
					continue
				}

				obj, act, authzErr := extractAuthzExtension(op.Extensions["x-authz"])
				if authzErr != nil {
					addViolation(fmt.Sprintf("invalid x-authz: %v", authzErr))
					continue
				}

				if !matrix.HasObject(obj) {
					addViolation(fmt.Sprintf("x-authz obj %q is not in policy matrix", obj))
					continue
				}
				if !matrix.HasPair(obj, act) {
					addViolation(fmt.Sprintf("x-authz pair (%q, %q) is not in policy matrix", obj, act))
					continue
				}

				if opID != "" && !hasEmptyReq && !hasPubReason {
					res.Protected = append(res.Protected, OperationAuthz{
						OperationID: opID,
						Method:      upperMethod,
						Path:        path,
						Obj:         obj,
						Act:         act,
					})
				}
			}
		}
	}

	sort.Slice(res.Protected, func(i, j int) bool {
		return res.Protected[i].OperationID < res.Protected[j].OperationID
	})
	sort.Slice(res.Public, func(i, j int) bool {
		return res.Public[i].OperationID < res.Public[j].OperationID
	})

	return res, nil
}

func extractStringExtension(ext map[string]any, key string) (string, bool, error) {
	if ext == nil {
		return "", false, nil
	}
	raw, ok := ext[key]
	if !ok {
		return "", false, nil
	}
	if raw == nil {
		return "", true, errors.New("value must be a non-empty string, got null")
	}
	switch v := raw.(type) {
	case string:
		return v, true, nil
	case json.RawMessage:
		var s string
		if err := json.Unmarshal(v, &s); err != nil {
			return "", true, fmt.Errorf("expected string: %w", err)
		}
		return s, true, nil
	default:
		return "", true, fmt.Errorf("expected string, got %T", raw)
	}
}

func extractAuthzExtension(raw any) (string, string, error) {
	if raw == nil {
		return "", "", errors.New("expected object {obj, act}, got null")
	}

	var m map[string]any
	switch v := raw.(type) {
	case map[string]any:
		m = v
	case json.RawMessage:
		if err := json.Unmarshal(v, &m); err != nil {
			return "", "", fmt.Errorf("expected object {obj, act}: %w", err)
		}
	default:
		return "", "", fmt.Errorf("expected object {obj, act}, got %T", raw)
	}

	for k := range m {
		if k != "obj" && k != "act" {
			return "", "", fmt.Errorf("unexpected key %q (only obj and act are allowed)", k)
		}
	}

	objRaw, ok := m["obj"]
	if !ok {
		return "", "", errors.New("missing obj")
	}
	obj, ok := objRaw.(string)
	if !ok {
		return "", "", fmt.Errorf("obj must be a string, got %T", objRaw)
	}
	if strings.TrimSpace(obj) == "" {
		return "", "", errors.New("obj must be non-empty")
	}
	if obj != strings.TrimSpace(obj) {
		return "", "", fmt.Errorf("obj %q must not have leading or trailing whitespace", obj)
	}

	actRaw, ok := m["act"]
	if !ok {
		return "", "", errors.New("missing act")
	}
	act, ok := actRaw.(string)
	if !ok {
		return "", "", fmt.Errorf("act must be a string, got %T", actRaw)
	}
	if strings.TrimSpace(act) == "" {
		return "", "", errors.New("act must be non-empty")
	}
	if act != strings.TrimSpace(act) {
		return "", "", fmt.Errorf("act %q must not have leading or trailing whitespace", act)
	}

	return obj, act, nil
}
