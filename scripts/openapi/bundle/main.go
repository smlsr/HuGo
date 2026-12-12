package main

import (
	"bytes"
	"encoding/json"
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"github.com/getkin/kin-openapi/openapi3"
	"go.yaml.in/yaml/v4"
)

var httpMethods = []string{"get", "put", "post", "delete", "options", "head", "patch", "trace"}

var topLevelOrder = map[string]int{
	"openapi":    1,
	"info":       2,
	"servers":    3,
	"tags":       4,
	"paths":      5,
	"components": 6,
	"security":   7,
}

func main() {
	primaryPath := flag.String("primary", "", "path to bundled primary OpenAPI 3.1 YAML (hugo.v1.yaml)")
	internalPath := flag.String("internal", "api/openapi/internal.yaml", "path to internal OpenAPI 3.1 YAML (internal.yaml)")
	outDir := flag.String("out-dir", "api/openapi/dist", "output directory for bundled external and private specs")
	flag.Parse()

	if *primaryPath == "" {
		fmt.Fprintln(os.Stderr, "error: -primary is required")
		os.Exit(2)
	}

	if err := run(*primaryPath, *internalPath, *outDir); err != nil {
		fmt.Fprintf(os.Stderr, "error: %v\n", err)
		os.Exit(1)
	}
}

func run(primaryPath, internalPath, outDir string) error {
	primaryDoc, err := loadYAMLMap(primaryPath)
	if err != nil {
		return fmt.Errorf("load primary spec %s: %w", primaryPath, err)
	}
	var internalDoc map[string]any
	if strings.TrimSpace(internalPath) != "" {
		internalDoc, err = loadYAMLMap(internalPath)
		if err != nil {
			return fmt.Errorf("load internal spec %s: %w", internalPath, err)
		}
	}

	privateDoc, err := buildPrivateDoc(primaryDoc, internalDoc)
	if err != nil {
		return fmt.Errorf("build private OpenAPI doc: %w", err)
	}
	externalDoc, err := buildExternalDoc(primaryDoc)
	if err != nil {
		return fmt.Errorf("build external OpenAPI doc: %w", err)
	}

	if err := validateBundledDoc("private", privateDoc); err != nil {
		return err
	}
	if err := validateBundledDoc("external", externalDoc); err != nil {
		return err
	}

	if err := os.MkdirAll(outDir, 0o755); err != nil {
		return fmt.Errorf("mkdir %s: %w", outDir, err)
	}

	outputs := []struct {
		name string
		doc  map[string]any
	}{
		{name: "hugo.external.v1", doc: externalDoc},
		{name: "hugo.private.v1", doc: privateDoc},
	}

	for _, out := range outputs {
		jsonBytes, err := marshalDeterministicJSON(out.doc)
		if err != nil {
			return fmt.Errorf("marshal %s.json: %w", out.name, err)
		}
		yamlBytes, err := marshalDeterministicYAML(out.doc)
		if err != nil {
			return fmt.Errorf("marshal %s.yaml: %w", out.name, err)
		}
		if err := os.WriteFile(filepath.Join(outDir, out.name+".json"), jsonBytes, 0o644); err != nil {
			return fmt.Errorf("write %s.json: %w", out.name, err)
		}
		if err := os.WriteFile(filepath.Join(outDir, out.name+".yaml"), yamlBytes, 0o644); err != nil {
			return fmt.Errorf("write %s.yaml: %w", out.name, err)
		}
	}
	return nil
}

func loadYAMLMap(path string) (map[string]any, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	var out map[string]any
	if err := yaml.Unmarshal(raw, &out); err != nil {
		return nil, err
	}
	if out == nil {
		return nil, fmt.Errorf("empty YAML document")
	}
	return normalizeAny(out).(map[string]any), nil
}

// normalizeAny recursively normalizes decoded YAML structures into plain
// JSON-compatible Go maps and slices.
func normalizeAny(v any) any {
	switch x := v.(type) {
	case map[string]any:
		res := make(map[string]any, len(x))
		for k, val := range x {
			res[k] = normalizeAny(val)
		}
		return res
	case map[any]any:
		res := make(map[string]any, len(x))
		for k, val := range x {
			res[fmt.Sprint(k)] = normalizeAny(val)
		}
		return res
	case []any:
		res := make([]any, len(x))
		for i, val := range x {
			res[i] = normalizeAny(val)
		}
		return res
	default:
		return x
	}
}

func deepCloneMap(m map[string]any) map[string]any {
	return normalizeAny(m).(map[string]any)
}

func defaultServers() []any {
	return []any{
		map[string]any{
			"url":         "https://hugoai.smldev.net",
			"description": "production cloud portal and API",
		},
		map[string]any{
			"url":         "https://hugo.localtest.me",
			"description": "local stack",
		},
	}
}

func buildPrivateDoc(primary, internal map[string]any) (map[string]any, error) {
	doc := deepCloneMap(primary)

	info, _ := doc["info"].(map[string]any)
	if info == nil {
		info = map[string]any{}
		doc["info"] = info
	}
	info["title"] = "HUGO Private & External API"
	info["description"] = "Complete bundled OpenAPI 3.1 contract covering 100% of private, internal, daemon, platform-admin, and external HUGO HTTP operations, schemas, headers, and x-authz / x-status extensions."
	info["x-hugo-contract"] = "private"

	doc["servers"] = defaultServers()

	paths, _ := doc["paths"].(map[string]any)
	if paths == nil {
		paths = map[string]any{}
		doc["paths"] = paths
	}

	tagSet := map[string]bool{}
	tags, _ := doc["tags"].([]any)
	for _, t := range tags {
		if tm, ok := t.(map[string]any); ok {
			if name, ok := tm["name"].(string); ok && name != "" {
				tagSet[name] = true
			}
		}
	}

	if internal != nil {
		if intPaths, ok := internal["paths"].(map[string]any); ok {
			keys := sortedKeys(intPaths)
			for _, p := range keys {
				if _, exists := paths[p]; exists {
					return nil, fmt.Errorf("internal path %q collides with primary spec path", p)
				}
				cloned := rewriteInternalRefs(normalizeAny(intPaths[p]))
				paths[p] = cloned

				if pm, ok := cloned.(map[string]any); ok {
					for _, m := range httpMethods {
						op, ok := pm[m].(map[string]any)
						if !ok {
							continue
						}
						if opTags, ok := op["tags"].([]any); ok {
							for _, rawTag := range opTags {
								if name, ok := rawTag.(string); ok && name != "" && !tagSet[name] {
									tagSet[name] = true
									tags = append(tags, map[string]any{"name": name})
								}
							}
						}
					}
				}
			}
		}
	}
	doc["tags"] = tags
	return doc, nil
}

func rewriteInternalRefs(v any) any {
	switch x := v.(type) {
	case map[string]any:
		res := make(map[string]any, len(x))
		for k, val := range x {
			if k == "$ref" {
				if s, ok := val.(string); ok {
					if idx := strings.Index(s, "#/"); idx > 0 {
						prefix := s[:idx]
						if strings.HasSuffix(prefix, "hugo.v1.yaml") {
							res[k] = s[idx:]
							continue
						}
					}
				}
			}
			res[k] = rewriteInternalRefs(val)
		}
		return res
	case []any:
		res := make([]any, len(x))
		for i, val := range x {
			res[i] = rewriteInternalRefs(val)
		}
		return res
	default:
		return x
	}
}

func buildExternalDoc(primary map[string]any) (map[string]any, error) {
	doc := deepCloneMap(primary)

	info, _ := doc["info"].(map[string]any)
	if info == nil {
		info = map[string]any{}
		doc["info"] = info
	}
	info["title"] = "HUGO External API"
	info["description"] = "Public and external customer OpenAPI 3.1 contract covering HUGO REST, SCIM, and public status endpoints. Internal platform-admin and daemon plumbing operations are excluded."
	info["x-hugo-contract"] = "external"

	doc["servers"] = defaultServers()

	rawPaths, _ := doc["paths"].(map[string]any)
	filteredPaths := map[string]any{}
	usedTags := map[string]bool{}
	usedSchemes := map[string]bool{}

	for _, pathKey := range sortedKeys(rawPaths) {
		pathItem, ok := rawPaths[pathKey].(map[string]any)
		if !ok {
			continue
		}
		if isInternalPath(pathKey) {
			continue
		}

		keptItem := map[string]any{}
		keptOps := 0
		for k, v := range pathItem {
			if isHTTPMethod(k) {
				op, ok := v.(map[string]any)
				if !ok {
					continue
				}
				if isInternalOperation(pathKey, op) {
					continue
				}
				sanitized := sanitizeExternalOperation(op)
				keptItem[k] = sanitized
				keptOps++

				if opTags, ok := sanitized["tags"].([]any); ok {
					for _, rawTag := range opTags {
						if name, ok := rawTag.(string); ok && name != "" {
							usedTags[name] = true
						}
					}
				}
				if secList, ok := sanitized["security"].([]any); ok {
					for _, rawSec := range secList {
						if sm, ok := rawSec.(map[string]any); ok {
							for schemeName := range sm {
								usedSchemes[schemeName] = true
							}
						}
					}
				}
			} else {
				keptItem[k] = v
			}
		}
		if keptOps > 0 {
			filteredPaths[pathKey] = keptItem
		}
	}
	doc["paths"] = filteredPaths

	// Filter tags to only tags used by remaining external operations.
	if rawTags, ok := doc["tags"].([]any); ok {
		keptTags := make([]any, 0, len(usedTags))
		for _, rawTag := range rawTags {
			if tm, ok := rawTag.(map[string]any); ok {
				if name, ok := tm["name"].(string); ok && usedTags[name] {
					keptTags = append(keptTags, tm)
				}
			}
		}
		doc["tags"] = keptTags
	}

	// Prune unreachable components so internal-only schemas/responses don't leak.
	if comps, ok := doc["components"].(map[string]any); ok {
		doc["components"] = pruneComponents(filteredPaths, comps, usedSchemes)
	}

	return doc, nil
}

func isHTTPMethod(s string) bool {
	lower := strings.ToLower(s)
	for _, m := range httpMethods {
		if lower == m {
			return true
		}
	}
	return false
}

func isInternalPath(path string) bool {
	if strings.HasPrefix(path, "/api/v1/admin/") ||
		strings.HasPrefix(path, "/api/v1/internal/") ||
		strings.HasPrefix(path, "/_shim/") ||
		strings.HasPrefix(path, "/fake/") {
		return true
	}
	switch path {
	case "/api/v1/tunnel",
		"/api/v1/openapi.json",
		"/api/v1/openapi.yaml",
		"/box",
		"/healthz",
		"/readyz",
		"/version":
		return true
	}
	return false
}

func isInternalOperation(path string, op map[string]any) bool {
	if isInternalPath(path) {
		return true
	}
	if aud, ok := op["x-audience"].(string); ok && strings.EqualFold(strings.TrimSpace(aud), "internal") {
		return true
	}
	if nonprod, ok := op["x-nonprod"].(bool); ok && nonprod {
		return true
	}
	if authz, ok := op["x-authz"].(map[string]any); ok {
		if obj, ok := authz["obj"].(string); ok && strings.EqualFold(strings.TrimSpace(obj), "platform") {
			return true
		}
	}
	return false
}

func sanitizeExternalOperation(op map[string]any) map[string]any {
	out := deepCloneMap(op)
	delete(out, "x-authz")
	delete(out, "x-ticket")
	delete(out, "x-process")
	delete(out, "x-nonprod")
	return out
}

func pruneComponents(paths map[string]any, comps map[string]any, usedSchemes map[string]bool) map[string]any {
	reachable := map[string]map[string]bool{}
	queue := [][2]string{}

	enqueueRefs := func(node any) {
		for _, ref := range collectLocalRefs(node) {
			section, name, ok := parseComponentRef(ref)
			if !ok {
				continue
			}
			if reachable[section] == nil {
				reachable[section] = map[string]bool{}
			}
			if !reachable[section][name] {
				reachable[section][name] = true
				queue = append(queue, [2]string{section, name})
			}
		}
	}

	enqueueRefs(paths)

	for len(queue) > 0 {
		item := queue[0]
		queue = queue[1:]
		sectionMap, ok := comps[item[0]].(map[string]any)
		if !ok {
			continue
		}
		target, ok := sectionMap[item[1]]
		if !ok {
			continue
		}
		enqueueRefs(target)
	}

	pruned := map[string]any{}
	for _, section := range sortedKeys(comps) {
		sectionMap, ok := comps[section].(map[string]any)
		if !ok {
			continue
		}
		if section == "securitySchemes" {
			kept := map[string]any{}
			for _, name := range sortedKeys(sectionMap) {
				if usedSchemes[name] {
					kept[name] = sectionMap[name]
				}
			}
			if len(kept) > 0 {
				pruned[section] = kept
			}
			continue
		}
		kept := map[string]any{}
		for _, name := range sortedKeys(sectionMap) {
			if reachable[section][name] {
				kept[name] = sectionMap[name]
			}
		}
		if len(kept) > 0 {
			pruned[section] = kept
		}
	}
	return pruned
}

func collectLocalRefs(node any) []string {
	var refs []string
	var walk func(v any)
	walk = func(v any) {
		switch x := v.(type) {
		case map[string]any:
			if raw, ok := x["$ref"].(string); ok {
				refs = append(refs, raw)
			}
			for _, k := range sortedKeys(x) {
				walk(x[k])
			}
		case []any:
			for _, elem := range x {
				walk(elem)
			}
		}
	}
	walk(node)
	return refs
}

func parseComponentRef(ref string) (section, name string, ok bool) {
	if !strings.HasPrefix(ref, "#/components/") {
		return "", "", false
	}
	parts := strings.Split(strings.TrimPrefix(ref, "#/components/"), "/")
	if len(parts) < 2 || parts[0] == "" || parts[1] == "" {
		return "", "", false
	}
	return parts[0], parts[1], true
}

func validateBundledDoc(label string, doc map[string]any) error {
	if v, _ := doc["openapi"].(string); !strings.HasPrefix(v, "3.1.") {
		return fmt.Errorf("%s doc: expected openapi 3.1.x, got %q", label, v)
	}
	paths, _ := doc["paths"].(map[string]any)
	if len(paths) == 0 {
		return fmt.Errorf("%s doc: paths must not be empty", label)
	}

	// Ensure every $ref is local and resolves inside #/components/...
	comps, _ := doc["components"].(map[string]any)
	for _, ref := range collectLocalRefs(doc) {
		if !strings.HasPrefix(ref, "#/") {
			return fmt.Errorf("%s doc: unbundled external $ref %q", label, ref)
		}
		section, name, ok := parseComponentRef(ref)
		if !ok {
			return fmt.Errorf("%s doc: unexpected non-component $ref %q", label, ref)
		}
		sectionMap, ok := comps[section].(map[string]any)
		if !ok {
			return fmt.Errorf("%s doc: dangling $ref %q (missing components.%s)", label, ref, section)
		}
		if _, exists := sectionMap[name]; !exists {
			return fmt.Errorf("%s doc: dangling $ref %q (missing components.%s.%s)", label, ref, section, name)
		}
	}

	// Parse with kin-openapi to confirm OpenAPI 3.1 structural soundness.
	jsonBytes, err := marshalDeterministicJSON(doc)
	if err != nil {
		return fmt.Errorf("%s doc json marshal: %w", label, err)
	}
	loader := openapi3.NewLoader()
	loader.IsExternalRefsAllowed = false
	loaded, err := loader.LoadFromData(jsonBytes)
	if err != nil {
		return fmt.Errorf("%s doc kin-openapi load failed: %w", label, err)
	}
	if loaded.Paths == nil || loaded.Paths.Len() == 0 {
		return fmt.Errorf("%s doc kin-openapi parsed 0 paths", label)
	}
	return nil
}

func marshalDeterministicJSON(doc map[string]any) ([]byte, error) {
	b, err := json.MarshalIndent(doc, "", "  ")
	if err != nil {
		return nil, err
	}
	return append(b, '\n'), nil
}

func marshalDeterministicYAML(doc map[string]any) ([]byte, error) {
	node, err := toSortedYAMLNode(doc, true)
	if err != nil {
		return nil, err
	}
	var buf bytes.Buffer
	enc := yaml.NewEncoder(&buf)
	enc.SetIndent(2)
	if err := enc.Encode(node); err != nil {
		return nil, err
	}
	if err := enc.Close(); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

func toSortedYAMLNode(v any, isTopLevel bool) (*yaml.Node, error) {
	switch x := v.(type) {
	case map[string]any:
		m := &yaml.Node{Kind: yaml.MappingNode, Tag: "!!map"}
		keys := sortedKeys(x)
		if isTopLevel {
			sort.Slice(keys, func(i, j int) bool {
				oi, okI := topLevelOrder[keys[i]]
				oj, okJ := topLevelOrder[keys[j]]
				if okI && okJ {
					return oi < oj
				}
				if okI != okJ {
					return okI
				}
				return keys[i] < keys[j]
			})
		}
		for _, k := range keys {
			kn := &yaml.Node{Kind: yaml.ScalarNode, Tag: "!!str", Value: k}
			vn, err := toSortedYAMLNode(x[k], false)
			if err != nil {
				return nil, err
			}
			m.Content = append(m.Content, kn, vn)
		}
		return m, nil
	case []any:
		seq := &yaml.Node{Kind: yaml.SequenceNode, Tag: "!!seq"}
		for _, elem := range x {
			en, err := toSortedYAMLNode(elem, false)
			if err != nil {
				return nil, err
			}
			seq.Content = append(seq.Content, en)
		}
		return seq, nil
	default:
		var n yaml.Node
		if err := n.Encode(x); err != nil {
			return nil, err
		}
		return &n, nil
	}
}

func sortedKeys(m map[string]any) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}
