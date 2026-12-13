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
		if rp, ok := compileRoutePattern(op); ok {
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

func compileRoutePattern(op apigen.PlannedOperation) (routePattern, bool) {
	tmpl := strings.TrimSpace(op.Path)
	if tmpl == "" {
		return routePattern{}, false
	}
	var b strings.Builder
	b.WriteString("^")
	last := 0
	literalChars := 0
	for _, loc := range pathParamRe.FindAllStringIndex(tmpl, -1) {
		lit := tmpl[last:loc[0]]
		literalChars += len(lit)
		b.WriteString(regexp.QuoteMeta(lit))
		// Exclude ':' from {param} matches so bare /{param} never shadows /{param}:action siblings.
		b.WriteString(`[^/:]+`)
		last = loc[1]
	}
	tail := tmpl[last:]
	literalChars += len(tail)
	b.WriteString(regexp.QuoteMeta(tail))
	b.WriteString("$")
	re, err := regexp.Compile(b.String())
	if err != nil {
		return routePattern{}, false
	}
	segs := strings.Split(strings.Trim(tmpl, "/"), "/")
	staticCount := 0
	semiStaticCount := 0
	for _, seg := range segs {
		if seg == "" {
			continue
		}
		if !strings.Contains(seg, "{") {
			staticCount++
		} else if stripped := pathParamRe.ReplaceAllString(seg, ""); stripped != "" {
			// Segment combines {param} with literal text such as :archive or :export.
			semiStaticCount++
		}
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
