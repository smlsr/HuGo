package main

import (
	"context"
	"fmt"
	"net/url"
	"regexp"
	"sort"
	"strings"

	"github.com/getkin/kin-openapi/openapi3"

	apigen "github.com/hugo-ai/hugo/api/gen"
)

var pathParamRe = regexp.MustCompile(`\{[^}]+\}`)

type colonActionKey struct {
	prefix        string
	pos           int
	totalSegments int
}

type routePattern struct {
	method             string
	template           string
	re                 *regexp.Regexp
	staticSegments     int
	semiStaticSegments int
	totalSegments      int
	literalChars       int
	op                 apigen.PlannedOperation
}

type specIndex struct {
	all          []apigen.PlannedOperation
	byOpID       map[string]apigen.PlannedOperation
	byMethodPath map[apigen.OperationKey]apigen.PlannedOperation
	routes       []routePattern
}

func newSpecIndex(doc *openapi3.T) *specIndex {
	opsMap := apigen.OperationsFromSpec(doc)
	colonActionPos := collectColonActionPositions(opsMap)
	idx := &specIndex{
		all:          make([]apigen.PlannedOperation, 0, len(opsMap)),
		byOpID:       make(map[string]apigen.PlannedOperation, len(opsMap)),
		byMethodPath: make(map[apigen.OperationKey]apigen.PlannedOperation, len(opsMap)),
		routes:       make([]routePattern, 0, len(opsMap)),
	}
	for k, op := range opsMap {
		idx.all = append(idx.all, op)
		idx.byMethodPath[k] = op
		if id := strings.ToLower(strings.TrimSpace(op.OperationID)); id != "" {
			idx.byOpID[id] = op
		}
		if rp, ok := compileRoutePattern(op, colonActionPos); ok {
			idx.routes = append(idx.routes, rp)
		}
	}
	sort.Slice(idx.all, func(i, j int) bool {
		if idx.all[i].Ticket != idx.all[j].Ticket {
			return idx.all[i].Ticket < idx.all[j].Ticket
		}
		if idx.all[i].OperationID != idx.all[j].OperationID {
			return idx.all[i].OperationID < idx.all[j].OperationID
		}
		if idx.all[i].Method != idx.all[j].Method {
			return idx.all[i].Method < idx.all[j].Method
		}
		return idx.all[i].Path < idx.all[j].Path
	})
	sort.Slice(idx.routes, func(i, j int) bool {
		if idx.routes[i].staticSegments != idx.routes[j].staticSegments {
			return idx.routes[i].staticSegments > idx.routes[j].staticSegments
		}
		if idx.routes[i].semiStaticSegments != idx.routes[j].semiStaticSegments {
			return idx.routes[i].semiStaticSegments > idx.routes[j].semiStaticSegments
		}
		if idx.routes[i].totalSegments != idx.routes[j].totalSegments {
			return idx.routes[i].totalSegments > idx.routes[j].totalSegments
		}
		if idx.routes[i].literalChars != idx.routes[j].literalChars {
			return idx.routes[i].literalChars > idx.routes[j].literalChars
		}
		return idx.routes[i].template < idx.routes[j].template
	})
	return idx
}

func splitTemplateSegments(tmpl string) []string {
	trimmed := strings.Trim(strings.TrimSpace(tmpl), "/")
	if trimmed == "" {
		return nil
	}
	return strings.Split(trimmed, "/")
}

func normalizedSegmentPrefix(segs []string) string {
	if len(segs) == 0 {
		return ""
	}
	parts := make([]string, len(segs))
	for i, seg := range segs {
		parts[i] = pathParamRe.ReplaceAllString(seg, "{}")
	}
	return strings.Join(parts, "/")
}

// collectColonActionPositions records every (normalized static prefix, segment index)
// where a registered OpenAPI template has a {param}:action suffix, so only {param}
// segments that share that prefix/position exclude ':' from matching.
func collectColonActionPositions(ops map[apigen.OperationKey]apigen.PlannedOperation) map[colonActionKey]bool {
	out := make(map[colonActionKey]bool)
	for _, op := range ops {
		segs := splitTemplateSegments(op.Path)
		for i, seg := range segs {
			if !strings.Contains(seg, "{") {
				continue
			}
			if stripped := pathParamRe.ReplaceAllString(seg, ""); strings.Contains(stripped, ":") {
				out[colonActionKey{
					prefix:        normalizedSegmentPrefix(segs[:i]),
					pos:           i,
					totalSegments: len(segs),
				}] = true
			}
		}
	}
	return out
}

func compileRoutePattern(op apigen.PlannedOperation, colonActionPos map[colonActionKey]bool) (routePattern, bool) {
	tmpl := strings.TrimSpace(op.Path)
	if tmpl == "" {
		return routePattern{}, false
	}
	segs := splitTemplateSegments(tmpl)
	var b strings.Builder
	b.WriteString("^")
	literalChars := 0
	staticCount := 0
	semiStaticCount := 0

	if strings.HasPrefix(tmpl, "/") {
		b.WriteByte('/')
		literalChars++
	}
	for i, seg := range segs {
		if i > 0 {
			b.WriteByte('/')
			literalChars++
		}
		if !strings.Contains(seg, "{") {
			staticCount++
			literalChars += len(seg)
			b.WriteString(regexp.QuoteMeta(seg))
			continue
		}
		if stripped := pathParamRe.ReplaceAllString(seg, ""); stripped != "" {
			semiStaticCount++
		}
		// Only restrict {param} to [^/:]+ when a registered sibling template shares
		// this prefix and defines a :action suffix at this exact segment position.
		paramExpr := `[^/]+`
		if colonActionPos[colonActionKey{prefix: normalizedSegmentPrefix(segs[:i]), pos: i, totalSegments: len(segs)}] {
			paramExpr = `[^/:]+`
		}
		last := 0
		for _, loc := range pathParamRe.FindAllStringIndex(seg, -1) {
			lit := seg[last:loc[0]]
			literalChars += len(lit)
			b.WriteString(regexp.QuoteMeta(lit))
			b.WriteString(paramExpr)
			last = loc[1]
		}
		tail := seg[last:]
		literalChars += len(tail)
		b.WriteString(regexp.QuoteMeta(tail))
	}
	if len(tmpl) > 1 && strings.HasSuffix(tmpl, "/") {
		b.WriteByte('/')
		literalChars++
	}
	b.WriteString("$")

	re, err := regexp.Compile(b.String())
	if err != nil {
		return routePattern{}, false
	}
	return routePattern{
		method:             strings.ToUpper(strings.TrimSpace(op.Method)),
		template:           tmpl,
		re:                 re,
		staticSegments:     staticCount,
		semiStaticSegments: semiStaticCount,
		totalSegments:      len(segs),
		literalChars:       literalChars,
		op:                 op,
	}, true
}

func (idx *specIndex) lookup(opID, method, pathTemplate, rawURL string) (apigen.PlannedOperation, bool) {
	if idx == nil {
		return apigen.PlannedOperation{}, false
	}
	if key := strings.ToLower(strings.TrimSpace(opID)); key != "" {
		if op, ok := idx.byOpID[key]; ok {
			return op, true
		}
	}
	upperMethod := strings.ToUpper(strings.TrimSpace(method))
	if pt := strings.TrimSpace(pathTemplate); pt != "" {
		if op, ok := idx.byMethodPath[apigen.OperationKey{Method: upperMethod, Path: pt}]; ok {
			return op, true
		}
	}
	urlPath := extractURLPath(rawURL)
	if urlPath != "" {
		if op, ok := idx.byMethodPath[apigen.OperationKey{Method: upperMethod, Path: urlPath}]; ok {
			return op, true
		}
		for _, rp := range idx.routes {
			if rp.method == upperMethod && rp.re.MatchString(urlPath) {
				return rp.op, true
			}
		}
	}
	return apigen.PlannedOperation{}, false
}

func extractURLPath(raw string) string {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return ""
	}
	if strings.HasPrefix(trimmed, "/") {
		if p, _, ok := strings.Cut(trimmed, "?"); ok {
			return p
		}
		return trimmed
	}
	u, err := url.Parse(trimmed)
	if err != nil {
		return ""
	}
	if ep := u.EscapedPath(); ep != "" {
		return ep
	}
	return u.Path
}

// LoadOpenAPISpec loads and validates an OpenAPI 3.x spec from disk, resolving
// external $ref files relative to path.
func LoadOpenAPISpec(path string) (*openapi3.T, error) {
	loader := openapi3.NewLoader()
	loader.IsExternalRefsAllowed = true
	doc, err := loader.LoadFromFile(path)
	if err != nil {
		return nil, fmt.Errorf("load openapi spec %q: %w", path, err)
	}
	if err := doc.Validate(context.Background(), openapi3.DisableExamplesValidation()); err != nil {
		return nil, fmt.Errorf("validate openapi spec %q: %w", path, err)
	}
	return doc, nil
}
