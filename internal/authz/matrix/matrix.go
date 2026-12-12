//go:generate go run gen.go

// Package matrix parses the canonical Role x Object x Action authorization
// matrix in docs/spec/AUTH-TENANCY.md, generates an executable Casbin policy
// matrix test suite (matrix_gen_test.go), and evaluates every cell against the
// real config/casbin/model.conf and config/casbin/policy.csv assets.
package matrix

import (
	"bufio"
	"bytes"
	"cmp"
	"context"
	"errors"
	"fmt"
	"go/format"
	"io"
	"log/slog"
	"os"
	"regexp"
	"slices"
	"strings"
	"sync"

	authzload "github.com/hugo-ai/hugo/internal/authz/load"
	"github.com/hugo-ai/hugo/pkg/ports"
)

const (
	rolePrefix  = "role:"
	maxSpecLine = 1 << 20
)

var (
	// ErrInvalidSpec is returned when docs/spec/AUTH-TENANCY.md has missing,
	// malformed, or incomplete Role x Object x Action matrix tables.
	ErrInvalidSpec = errors.New("authz/matrix: invalid policy matrix spec")

	// ErrConflictingCell is returned when two matrix rows define the same
	// (role, obj, act) cell with conflicting allow/deny decisions.
	ErrConflictingCell = errors.New("authz/matrix: conflicting matrix cell")

	// ErrPolicyDrift is returned when config/casbin/policy.csv drifts from the
	// matrix in docs/spec/AUTH-TENANCY.md (for example, an extra p row without
	// a matching matrix allow cell, a disallowed effect/domain, or a missing
	// allow row).
	ErrPolicyDrift = errors.New("authz/matrix: policy.csv drift from matrix")
)

var (
	validIdentRe = regexp.MustCompile(`^[A-Za-z0-9_:/*.-]+$`)
	sepCellRe    = regexp.MustCompile(`^:?-{3,}:?$`)

	// roleHeaderAliases maps alternative column headers used in overlay tables
	// (such as §8 CR-009's platform_operator) to canonical HUGO role names.
	roleHeaderAliases = map[string]string{
		"platform_operator": "operator",
	}

	// roleTestDomains maps each canonical HUGO role to its test enforcement
	// domain per docs/spec/AUTH-TENANCY.md §1–§2.
	roleTestDomains = map[string]string{
		"owner":    "acct:acme",
		"admin":    "acct:acme",
		"member":   "acct:acme",
		"viewer":   "acct:acme",
		"approver": "acct:acme",
		"operator": "*",
	}
)

// Pair identifies one (obj, act) authorization target in the policy matrix.
type Pair struct {
	Obj string
	Act string
}

// Cell is one expected authorization outcome for a canonical role on (obj, act).
type Cell struct {
	Role  string
	Obj   string
	Act   string
	Allow bool
}

type cellKey struct {
	role string
	obj  string
	act  string
}

// Matrix is the normalized, deterministically ordered Role x Object x Action
// policy matrix parsed from docs/spec/AUTH-TENANCY.md.
type Matrix struct {
	Roles []string
	Pairs []Pair
	Cells []Cell
}

// DomainForRole returns the canonical Casbin enforcement domain for role.
func DomainForRole(role string) (string, error) {
	dom, ok := roleTestDomains[role]
	if !ok {
		return "", fmt.Errorf("%w: unknown role %q", ErrInvalidSpec, role)
	}
	return dom, nil
}

// ParseSpecFile parses all Role x Object x Action matrix tables in path.
func ParseSpecFile(path string) (*Matrix, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, fmt.Errorf("authz/matrix: open spec %q: %w", path, err)
	}
	defer func() { _ = f.Close() }()
	return ParseSpec(f)
}

// ParseSpec parses every Role x Object x Action markdown table in r
// (main matrix, CR-003 extensions, and CR-009 §8 extensions), honoring each
// table's column order and normalizing header aliases.
func ParseSpec(r io.Reader) (*Matrix, error) {
	if r == nil {
		return nil, fmt.Errorf("%w: reader must not be nil", ErrInvalidSpec)
	}

	scanner := bufio.NewScanner(r)
	scanner.Buffer(make([]byte, 0, 64*1024), maxSpecLine)
	var lines []string
	for scanner.Scan() {
		line := scanner.Text()
		if len(lines) == 0 {
			line = strings.TrimPrefix(line, "\uFEFF")
		}
		lines = append(lines, line)
	}
	if err := scanner.Err(); err != nil {
		return nil, fmt.Errorf("%w: read spec: %v", ErrInvalidSpec, err)
	}

	canonicalRoles := authzload.CanonicalRoles()
	roleOrder := make(map[string]int, len(canonicalRoles))
	for i, role := range canonicalRoles {
		roleOrder[role] = i
	}

	cellMap := make(map[cellKey]bool)
	cellLine := make(map[cellKey]int)
	pairSet := make(map[Pair]struct{})
	tablesFound := 0
	inFence := false

	for i := 0; i < len(lines); i++ {
		trimmed := strings.TrimSpace(lines[i])
		if strings.HasPrefix(trimmed, "```") || strings.HasPrefix(trimmed, "~~~") {
			inFence = !inFence
			continue
		}
		if inFence {
			continue
		}
		if !isMarkdownTableRow(trimmed) {
			continue
		}
		header := splitMarkdownRow(trimmed)
		if !isMatrixHeaderCandidate(header) {
			continue
		}
		if i+1 >= len(lines) || !isMarkdownSeparatorRow(strings.TrimSpace(lines[i+1])) {
			continue
		}

		roleCols, err := extractMatrixRoleColumns(header, canonicalRoles, i+1)
		if err != nil {
			return nil, err
		}
		tablesFound++

		rowCount := 0
		j := i + 2
		for ; j < len(lines); j++ {
			rowTrimmed := strings.TrimSpace(lines[j])
			if !isMarkdownTableRow(rowTrimmed) {
				break
			}
			lineNo := j + 1
			cols := splitMarkdownRow(rowTrimmed)
			if len(cols) < 2 {
				return nil, fmt.Errorf("%w: line %d (%q): expected at least obj and act columns", ErrInvalidSpec, lineNo, rowTrimmed)
			}

			obj := strings.Trim(cols[0], "` \t")
			act := strings.Trim(cols[1], "` \t")
			if obj == "" || !validIdentRe.MatchString(obj) {
				return nil, fmt.Errorf("%w: line %d (%q): invalid obj %q", ErrInvalidSpec, lineNo, rowTrimmed, obj)
			}
			if act == "" || !validIdentRe.MatchString(act) {
				return nil, fmt.Errorf("%w: line %d (%q): invalid act %q", ErrInvalidSpec, lineNo, rowTrimmed, act)
			}
			pairSet[Pair{Obj: obj, Act: act}] = struct{}{}
			rowCount++

			for _, role := range canonicalRoles {
				colIdx := roleCols[role]
				if colIdx >= len(cols) {
					return nil, fmt.Errorf("%w: line %d (%q): missing column %d for role %q", ErrInvalidSpec, lineNo, rowTrimmed, colIdx, role)
				}
				val := strings.ToLower(strings.Trim(cols[colIdx], "` \t"))
				var allow bool
				switch val {
				case "allow":
					allow = true
				case "deny":
					allow = false
				default:
					return nil, fmt.Errorf("%w: line %d (%q): role %q has invalid cell %q (want allow or deny)", ErrInvalidSpec, lineNo, rowTrimmed, role, val)
				}

				k := cellKey{role: role, obj: obj, act: act}
				if prev, exists := cellMap[k]; exists {
					if prev != allow {
						return nil, fmt.Errorf("%w: line %d conflicts with line %d for (%s, %s, %s): got allow=%v, prev allow=%v",
							ErrConflictingCell, lineNo, cellLine[k], role, obj, act, allow, prev)
					}
				} else {
					cellMap[k] = allow
					cellLine[k] = lineNo
				}
			}
		}
		if rowCount == 0 {
			return nil, fmt.Errorf("%w: line %d: matrix table has no data rows", ErrInvalidSpec, i+1)
		}
		i = j - 1
	}

	if tablesFound == 0 || len(pairSet) == 0 {
		return nil, fmt.Errorf("%w: no Role x Object x Action matrix tables found", ErrInvalidSpec)
	}

	pairs := make([]Pair, 0, len(pairSet))
	for p := range pairSet {
		pairs = append(pairs, p)
	}
	slices.SortFunc(pairs, func(a, b Pair) int {
		if c := cmp.Compare(a.Obj, b.Obj); c != 0 {
			return c
		}
		return cmp.Compare(a.Act, b.Act)
	})

	cells := make([]Cell, 0, len(canonicalRoles)*len(pairs))
	for _, role := range canonicalRoles {
		for _, pair := range pairs {
			allow := cellMap[cellKey{role: role, obj: pair.Obj, act: pair.Act}]
			cells = append(cells, Cell{
				Role:  role,
				Obj:   pair.Obj,
				Act:   pair.Act,
				Allow: allow,
			})
		}
	}
	// Guarantee canonical deterministic ordering (role order, obj, act).
	slices.SortFunc(cells, func(a, b Cell) int {
		if c := cmp.Compare(roleOrder[a.Role], roleOrder[b.Role]); c != 0 {
			return c
		}
		if c := cmp.Compare(a.Obj, b.Obj); c != 0 {
			return c
		}
		return cmp.Compare(a.Act, b.Act)
	})

	return &Matrix{
		Roles: canonicalRoles,
		Pairs: pairs,
		Cells: cells,
	}, nil
}

func isMarkdownTableRow(line string) bool {
	return strings.HasPrefix(line, "|") && strings.HasSuffix(line, "|") && len(line) >= 3
}

func splitMarkdownRow(line string) []string {
	trimmed := strings.TrimSpace(line)
	trimmed = strings.TrimPrefix(trimmed, "|")
	trimmed = strings.TrimSuffix(trimmed, "|")
	raw := strings.Split(trimmed, "|")
	out := make([]string, len(raw))
	for i, c := range raw {
		out[i] = strings.TrimSpace(c)
	}
	return out
}

func isMarkdownSeparatorRow(line string) bool {
	if !isMarkdownTableRow(line) {
		return false
	}
	cols := splitMarkdownRow(line)
	if len(cols) < 2 {
		return false
	}
	for _, c := range cols {
		if !sepCellRe.MatchString(c) {
			return false
		}
	}
	return true
}

func isMatrixHeaderCandidate(header []string) bool {
	if len(header) < 3 {
		return false
	}
	h0 := strings.ToLower(header[0])
	h1 := strings.ToLower(header[1])
	return strings.Contains(h0, "obj") && strings.Contains(h1, "act")
}

func extractMatrixRoleColumns(header, canonicalRoles []string, lineNo int) (map[string]int, error) {
	roleCols := make(map[string]int, len(canonicalRoles))
	for idx := 2; idx < len(header); idx++ {
		col := strings.ToLower(strings.Trim(header[idx], "` \t"))
		if alias, ok := roleHeaderAliases[col]; ok {
			col = alias
		}
		if !authzload.IsValidRole(col) {
			continue
		}
		if prevIdx, dup := roleCols[col]; dup {
			return nil, fmt.Errorf("%w: line %d: duplicate role column %q (columns %d and %d)", ErrInvalidSpec, lineNo, col, prevIdx, idx)
		}
		roleCols[col] = idx
	}

	var missing []string
	for _, role := range canonicalRoles {
		if _, ok := roleCols[role]; !ok {
			missing = append(missing, role)
		}
	}
	if len(missing) > 0 {
		return nil, fmt.Errorf("%w: line %d: matrix table missing canonical role column(s): %s", ErrInvalidSpec, lineNo, strings.Join(missing, ", "))
	}
	return roleCols, nil
}

type compiledPolicyRow struct {
	row        authzload.PolicyRow
	exactObj   bool
	objPattern *regexp.Regexp
}

type groupingEdge struct {
	sub  string
	role string
	dom  string
}

// Evaluator evaluates Casbin RBAC-with-domains authorization queries directly
// against a validated model.conf and policy.csv:
//
//	r = sub, dom, obj, act
//	p = sub, dom, obj, act, eft
//	g = _, _, _
//	e = some(where (p.eft == allow)) && !some(where (p.eft == deny))
//	m = g(r.sub, p.sub, r.dom) && (p.dom == "*" || p.dom == r.dom) && keyMatch2(r.obj, p.obj) && r.act == p.act
type Evaluator struct {
	mu    sync.RWMutex
	pRows []compiledPolicyRow
	gRows []groupingEdge
}

// NewEvaluator validates modelConf and parses policyCSV into a ready Evaluator.
func NewEvaluator(modelConf, policyCSV string) (*Evaluator, error) {
	if err := authzload.ValidateModel(strings.NewReader(modelConf)); err != nil {
		return nil, err
	}
	rows, err := authzload.ParsePolicy(strings.NewReader(policyCSV))
	if err != nil {
		return nil, err
	}
	compiled := make([]compiledPolicyRow, 0, len(rows))
	for _, row := range rows {
		cr, err := compilePolicyRow(row)
		if err != nil {
			return nil, err
		}
		compiled = append(compiled, cr)
	}
	return &Evaluator{pRows: compiled}, nil
}

// NewEvaluatorFromFiles reads modelPath and policyPath from disk and constructs
// a validated Evaluator.
func NewEvaluatorFromFiles(modelPath, policyPath string) (*Evaluator, error) {
	modelBytes, err := os.ReadFile(modelPath)
	if err != nil {
		return nil, fmt.Errorf("authz/matrix: read model %q: %w", modelPath, err)
	}
	policyBytes, err := os.ReadFile(policyPath)
	if err != nil {
		return nil, fmt.Errorf("authz/matrix: read policy %q: %w", policyPath, err)
	}
	return NewEvaluator(string(modelBytes), string(policyBytes))
}

// NewSeededRoleEvaluator builds an Evaluator pre-seeded with one canonical
// grouping row (`g, user:<role>, role:<role>, <domain>`) per HUGO role.
func NewSeededRoleEvaluator(modelConf, policyCSV string) (*Evaluator, error) {
	ev, err := NewEvaluator(modelConf, policyCSV)
	if err != nil {
		return nil, err
	}
	for _, role := range authzload.CanonicalRoles() {
		dom, err := DomainForRole(role)
		if err != nil {
			return nil, err
		}
		ev.AddGrouping("user:"+role, rolePrefix+role, dom)
	}
	return ev, nil
}

// AddGrouping registers one Casbin grouping row `g, sub, role, dom`.
func (e *Evaluator) AddGrouping(sub, role, dom string) {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.gRows = append(e.gRows, groupingEdge{sub: sub, role: role, dom: dom})
}

// PolicyRows returns a copy of the validated `p` rows loaded into e.
func (e *Evaluator) PolicyRows() []authzload.PolicyRow {
	e.mu.RLock()
	defer e.mu.RUnlock()
	out := make([]authzload.PolicyRow, len(e.pRows))
	for i, cr := range e.pRows {
		out[i] = cr.row
	}
	return out
}

// Enforce evaluates (sub, dom, obj, act) under HUGO's Casbin model and loaded rules.
func (e *Evaluator) Enforce(sub, dom, obj, act string) bool {
	e.mu.RLock()
	defer e.mu.RUnlock()

	hasAllow := false
	hasDeny := false
	for _, cr := range e.pRows {
		p := cr.row
		if p.Act != act {
			continue
		}
		if p.Dom != "*" && p.Dom != dom {
			continue
		}
		if !cr.matchesObj(obj) {
			continue
		}
		if !e.hasGroupingLocked(sub, p.Sub, dom) {
			continue
		}
		switch p.Eft {
		case "allow":
			hasAllow = true
		case "deny":
			hasDeny = true
		}
	}
	return hasAllow && !hasDeny
}

// hasGroupingLocked evaluates transitive `g(sub, targetRole, dom)` with cycle protection.
func (e *Evaluator) hasGroupingLocked(sub, targetRole, dom string) bool {
	if sub == targetRole {
		return true
	}
	visited := map[string]struct{}{sub: {}}
	queue := []string{sub}
	for len(queue) > 0 {
		curr := queue[0]
		queue = queue[1:]
		for _, g := range e.gRows {
			if g.sub != curr || g.dom != dom {
				continue
			}
			if g.role == targetRole {
				return true
			}
			if _, seen := visited[g.role]; !seen {
				visited[g.role] = struct{}{}
				queue = append(queue, g.role)
			}
		}
	}
	return false
}

func compilePolicyRow(row authzload.PolicyRow) (compiledPolicyRow, error) {
	if !strings.ContainsAny(row.Obj, ":*") {
		return compiledPolicyRow{row: row, exactObj: true}, nil
	}
	re, err := compileKeyMatch2(row.Obj)
	if err != nil {
		return compiledPolicyRow{}, fmt.Errorf("authz/matrix: compile keyMatch2 pattern %q (line %d): %w", row.Obj, row.Line, err)
	}
	return compiledPolicyRow{row: row, objPattern: re}, nil
}

func (cr compiledPolicyRow) matchesObj(obj string) bool {
	if cr.exactObj {
		return obj == cr.row.Obj
	}
	return cr.objPattern.MatchString(obj)
}

// compileKeyMatch2 compiles a Casbin keyMatch2 object pattern:
//   - `/*` matches `/` followed by any characters (`/.*`)
//   - `:param` matches any single non-slash segment (`[^/]+`)
//   - all other characters match literally
func compileKeyMatch2(pattern string) (*regexp.Regexp, error) {
	var b strings.Builder
	b.WriteByte('^')
	for i := 0; i < len(pattern); {
		if i+1 < len(pattern) && pattern[i] == '/' && pattern[i+1] == '*' {
			b.WriteString("/.*")
			i += 2
			continue
		}
		if pattern[i] == ':' {
			j := i + 1
			for j < len(pattern) && pattern[j] != '/' {
				j++
			}
			if j > i+1 {
				b.WriteString("[^/]+")
				i = j
				continue
			}
		}
		b.WriteString(regexp.QuoteMeta(pattern[i : i+1]))
		i++
	}
	b.WriteByte('$')
	return regexp.Compile(b.String())
}

// VerifyPolicyCoverage verifies strict 1-to-1 bijection between every `p` row
// in policyCSV and the allow cells in cells. Any extra, unmapped, disallowed,
// non-wildcard-domain, or non-allow `p` row fails with ErrPolicyDrift naming
// its 1-based line number and exact row text.
func VerifyPolicyCoverage(policyCSV string, cells []Cell) error {
	rawLines := splitLines(policyCSV)
	rows, err := authzload.ParsePolicy(strings.NewReader(policyCSV))
	if err != nil {
		return fmt.Errorf("%w: %w", ErrPolicyDrift, err)
	}

	cellMap := make(map[cellKey]bool, len(cells))
	for _, c := range cells {
		cellMap[cellKey{role: c.Role, obj: c.Obj, act: c.Act}] = c.Allow
	}

	seenAllowed := make(map[cellKey]int, len(rows))
	var problems []string

	for _, row := range rows {
		rawText := formatPolicyRow(row)
		if row.Line >= 1 && row.Line <= len(rawLines) {
			rawLine := rawLines[row.Line-1]
			if row.Line == 1 {
				rawLine = strings.TrimPrefix(rawLine, "\uFEFF")
			}
			if trimmed := strings.TrimSpace(rawLine); trimmed != "" {
				rawText = trimmed
			}
		}

		role := strings.TrimPrefix(row.Sub, rolePrefix)
		k := cellKey{role: role, obj: row.Obj, act: row.Act}

		allow, exists := cellMap[k]
		if !exists {
			problems = append(problems, fmt.Sprintf("line %d (%s): p row has no matching matrix cell in docs/spec/AUTH-TENANCY.md", row.Line, rawText))
			continue
		}
		if row.Dom != "*" {
			problems = append(problems, fmt.Sprintf("line %d (%s): policy.csv matrix p row must use domain *, got %q", row.Line, rawText, row.Dom))
			continue
		}
		if row.Eft != "allow" {
			problems = append(problems, fmt.Sprintf("line %d (%s): policy.csv matrix p row must have effect allow, got %q", row.Line, rawText, row.Eft))
			continue
		}
		if !allow {
			problems = append(problems, fmt.Sprintf("line %d (%s): p row grants allow where matrix cell (%s, %s, %s) is deny", row.Line, rawText, role, row.Obj, row.Act))
			continue
		}
		seenAllowed[k]++
	}

	for _, c := range cells {
		if !c.Allow {
			continue
		}
		k := cellKey{role: c.Role, obj: c.Obj, act: c.Act}
		if seenAllowed[k] == 0 {
			problems = append(problems, fmt.Sprintf("missing p row in policy.csv for matrix allow cell (%s, %s, %s): expected %q",
				c.Role, c.Obj, c.Act, fmt.Sprintf("p, role:%s, *, %s, %s, allow", c.Role, c.Obj, c.Act)))
		}
	}

	if len(problems) > 0 {
		return fmt.Errorf("%w:\n  - %s", ErrPolicyDrift, strings.Join(problems, "\n  - "))
	}
	return nil
}

func splitLines(s string) []string {
	normalized := strings.ReplaceAll(s, "\r\n", "\n")
	return strings.Split(normalized, "\n")
}

func formatPolicyRow(r authzload.PolicyRow) string {
	return fmt.Sprintf("%s, %s, %s, %s, %s, %s", r.PType, r.Sub, r.Dom, r.Obj, r.Act, r.Eft)
}

// GenerateTestSource renders a gofmt-formatted matrix_gen_test.go source file
// containing every Role x Object x Action cell parsed from AUTH-TENANCY.md.
func GenerateTestSource(m *Matrix) ([]byte, error) {
	if m == nil || len(m.Cells) == 0 {
		return nil, fmt.Errorf("%w: matrix must contain at least one cell", ErrInvalidSpec)
	}

	var buf bytes.Buffer
	buf.WriteString("// Code generated by internal/authz/matrix/gen.go from docs/spec/AUTH-TENANCY.md; DO NOT EDIT.\n\n")
	buf.WriteString("package matrix\n\n")
	buf.WriteString("import (\n")
	buf.WriteString("\t\"context\"\n")
	buf.WriteString("\t\"fmt\"\n")
	buf.WriteString("\t\"log/slog\"\n")
	buf.WriteString("\t\"os\"\n")
	buf.WriteString("\t\"path/filepath\"\n")
	buf.WriteString("\t\"runtime\"\n")
	buf.WriteString("\t\"testing\"\n\n")
	buf.WriteString("\tcasbinconfig \"github.com/hugo-ai/hugo/config/casbin\"\n")
	buf.WriteString("\tauthzload \"github.com/hugo-ai/hugo/internal/authz/load\"\n")
	buf.WriteString(")\n\n")

	fmt.Fprintf(&buf, "const (\n\tgeneratedMatrixPairCount = %d\n\tgeneratedMatrixRoleCount = %d\n)\n\n", len(m.Pairs), len(m.Roles))

	buf.WriteString("var generatedMatrixCells = []Cell{\n")
	for _, c := range m.Cells {
		fmt.Fprintf(&buf, "\t{Role: %q, Obj: %q, Act: %q, Allow: %t},\n", c.Role, c.Obj, c.Act, c.Allow)
	}
	buf.WriteString("}\n\n")

	buf.WriteString(`// TestAC1_PolicyMatrixEveryRoleAndCell covers AC-1:
// Given the matrix in docs/spec/AUTH-TENANCY.md and config/casbin/policy.csv
// agree, every role x obj x act cell passes against the real Casbin model and
// policy.csv for all six canonical roles, with zero unmapped p rows and full
// cross-tenant domain isolation.
func TestAC1_PolicyMatrixEveryRoleAndCell(t *testing.T) {
	_, file, _, ok := runtime.Caller(0)
	if !ok {
		t.Fatal("runtime.Caller failed")
	}
	root := filepath.Clean(filepath.Join(filepath.Dir(file), "..", "..", ".."))

	modelPath := filepath.Join(root, "config", "casbin", "model.conf")
	policyPath := filepath.Join(root, "config", "casbin", "policy.csv")

	modelBytes, err := os.ReadFile(modelPath)
	if err != nil {
		t.Fatalf("read %s: %v", modelPath, err)
	}
	policyBytes, err := os.ReadFile(policyPath)
	if err != nil {
		t.Fatalf("read %s: %v", policyPath, err)
	}
	if string(modelBytes) != casbinconfig.ModelConf {
		t.Fatal("embedded config/casbin/model.conf differs from on-disk file")
	}
	if string(policyBytes) != casbinconfig.PolicyCSV {
		t.Fatal("embedded config/casbin/policy.csv differs from on-disk file")
	}

	ev, err := NewSeededRoleEvaluator(string(modelBytes), string(policyBytes))
	if err != nil {
		t.Fatalf("NewSeededRoleEvaluator: %v", err)
	}
	if gotRoles := len(authzload.CanonicalRoles()); gotRoles != generatedMatrixRoleCount {
		t.Fatalf("canonical role count = %d, generatedMatrixRoleCount = %d (run go generate)", gotRoles, generatedMatrixRoleCount)
	}
	if wantCells := generatedMatrixPairCount * generatedMatrixRoleCount; len(generatedMatrixCells) != wantCells {
		t.Fatalf("generatedMatrixCells len = %d, want %d (run go generate)", len(generatedMatrixCells), wantCells)
	}

	for _, cell := range generatedMatrixCells {
		cell := cell
		name := fmt.Sprintf("%s/%s/%s", cell.Role, cell.Obj, cell.Act)
		t.Run(name, func(t *testing.T) {
			dom, err := DomainForRole(cell.Role)
			if err != nil {
				t.Fatalf("DomainForRole(%q): %v", cell.Role, err)
			}
			got := ev.Enforce("user:"+cell.Role, dom, cell.Obj, cell.Act)
			if got != cell.Allow {
				t.Fatalf("role=%s dom=%s obj=%s act=%s: got allow=%v, want allow=%v",
					cell.Role, dom, cell.Obj, cell.Act, got, cell.Allow)
			}
		})
	}

	t.Run("policy_csv_has_no_unmapped_p_rows", func(t *testing.T) {
		if err := VerifyPolicyCoverage(string(policyBytes), generatedMatrixCells); err != nil {
			t.Fatalf("policy.csv drift detected: %v", err)
		}
	})

	t.Run("cross_tenant_domain_isolation", func(t *testing.T) {
		for _, cell := range generatedMatrixCells {
			dom, err := DomainForRole(cell.Role)
			if err != nil {
				t.Fatalf("DomainForRole(%q): %v", cell.Role, err)
			}
			if dom == "*" {
				continue
			}
			if ev.Enforce("user:"+cell.Role, "acct:globex", cell.Obj, cell.Act) {
				t.Fatalf("cross-tenant leak: role=%s granted in %s was allowed (%s, %s) in acct:globex",
					cell.Role, dom, cell.Obj, cell.Act)
			}
		}
	})

	LogOutcome(context.Background(), slog.New(slog.DiscardHandler), slog.LevelInfo, "passed", len(generatedMatrixCells), generatedMatrixPairCount, len(authzload.CanonicalRoles()))
}
`)

	formatted, err := format.Source(buf.Bytes())
	if err != nil {
		return nil, fmt.Errorf("authz/matrix: gofmt generated test source: %w", err)
	}
	return formatted, nil
}

// LogOutcome emits a structured auth.auth_matrix_test telemetry log event.
func LogOutcome(ctx context.Context, logger *slog.Logger, level slog.Level, outcome string, cells, pairs, roles int) {
	if logger == nil {
		return
	}
	if ctx == nil {
		ctx = context.Background()
	}
	acct, _ := ports.AccountFromContext(ctx)
	logger.LogAttrs(ctx, level, "auth.auth_matrix_test",
		slog.String("account_id", acct),
		slog.String("bot_id", ""),
		slog.String("run_id", ""),
		slog.String("outcome", outcome),
		slog.Int("cells", cells),
		slog.Int("pairs", pairs),
		slog.Int("roles", roles),
	)
}
