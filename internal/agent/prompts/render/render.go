package render

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"regexp"
	"strconv"
	"strings"
	"text/template"
	"text/template/parse"
	"time"
	"unicode/utf8"

	"github.com/hugo-ai/hugo/internal/agent/prompts/catalog"
	"github.com/hugo-ai/hugo/internal/agent/prompts/interpolate"
	"github.com/hugo-ai/hugo/pkg/ports"
	"github.com/hugo-ai/hugo/pkg/ports/collab"
)

var (
	// ErrInvalidTemplate indicates a Go text/template parse or execution error.
	ErrInvalidTemplate = fmt.Errorf("%w: invalid prompt template", ports.ErrInvalidInput)
	// ErrUnknownVariable indicates a template referenced a variable not declared in the slot catalog.
	ErrUnknownVariable = fmt.Errorf("%w: unknown prompt variable", ports.ErrInvalidInput)
	// ErrUntrustedUnfenced indicates an untrusted variable was rendered outside {{fence ...}}.
	ErrUntrustedUnfenced = fmt.Errorf("%w: untrusted variable rendered without fence", ports.ErrInvalidInput)
	// ErrMaxBytesExceeded indicates rendered output exceeded the slot's MaxBytes cap.
	ErrMaxBytesExceeded = fmt.Errorf("%w: rendered prompt exceeds max_bytes", ports.ErrInvalidInput)
	// ErrSecretDetected indicates a template contains a literal secret pattern.
	ErrSecretDetected = fmt.Errorf("%w: template contains secret material", ports.ErrInvalidInput)
)

// ValidationError carries structured location and variable context for 422 responses.
type ValidationError struct {
	SlotID   string
	Variable string
	Line     int
	Column   int
	Kind     string
	Message  string
	Err      error
}

// Error formats the validation failure naming slot, variable, line, and column.
func (e *ValidationError) Error() string {
	var parts []string
	if e.SlotID != "" {
		parts = append(parts, "slot "+e.SlotID)
	}
	if e.Variable != "" {
		parts = append(parts, "variable "+e.Variable)
	}
	if e.Line > 0 {
		if e.Column > 0 {
			parts = append(parts, fmt.Sprintf("line %d col %d", e.Line, e.Column))
		} else {
			parts = append(parts, fmt.Sprintf("line %d", e.Line))
		}
	}
	prefix := strings.Join(parts, ", ")
	if prefix != "" {
		return prefix + ": " + e.Message
	}
	return e.Message
}

// Unwrap returns the sentinel error so errors.Is matches ErrUnknownVariable,
// ErrUntrustedUnfenced, ErrMaxBytesExceeded, ErrSecretDetected, or ports.ErrInvalidInput.
func (e *ValidationError) Unwrap() error {
	return e.Err
}

func untrustedParts(v any) (string, *Untrusted) {
	if v == nil {
		return "", nil
	}
	if rv := reflect.ValueOf(v); rv.Kind() == reflect.Ptr && rv.IsNil() {
		return "", nil
	}
	switch u := v.(type) {
	case Untrusted:
		cp := u
		return u.Value, &cp
	case *Untrusted:
		cp := *u
		return u.Value, &cp
	case string:
		return u, nil
	default:
		return fmt.Sprint(v), nil
	}
}

func rewrap(u *Untrusted, s string) any {
	if u == nil {
		return s
	}
	cp := *u
	cp.Value = s
	return cp
}

// AllowlistFuncMap returns the exact allowlisted template FuncMap specified in
// docs/spec/PROMPTS.md §5: fence, truncate, join, date, bytes, default, upper, lower, list.
func AllowlistFuncMap() template.FuncMap {
	return template.FuncMap{
		"fence": func(val any, source any) string {
			src, _ := untrustedParts(source)
			return Fence(val, src)
		},
		"truncate": func(val any, maxRunes int) any {
			s, wrap := untrustedParts(val)
			if maxRunes <= 0 || utf8.RuneCountInString(s) <= maxRunes {
				return rewrap(wrap, s)
			}
			runes := []rune(s)
			return rewrap(wrap, string(runes[:maxRunes]))
		},
		"join": func(items any, sep string) any {
			if items == nil {
				return ""
			}
			switch v := items.(type) {
			case []string:
				return strings.Join(v, sep)
			case []any:
				parts := make([]string, 0, len(v))
				var firstWrap *Untrusted
				for _, item := range v {
					s, w := untrustedParts(item)
					if firstWrap == nil && w != nil {
						firstWrap = w
					}
					parts = append(parts, s)
				}
				return rewrap(firstWrap, strings.Join(parts, sep))
			default:
				rv := reflect.ValueOf(items)
				if rv.Kind() == reflect.Slice || rv.Kind() == reflect.Array {
					parts := make([]string, 0, rv.Len())
					var firstWrap *Untrusted
					for i := 0; i < rv.Len(); i++ {
						s, w := untrustedParts(rv.Index(i).Interface())
						if firstWrap == nil && w != nil {
							firstWrap = w
						}
						parts = append(parts, s)
					}
					return rewrap(firstWrap, strings.Join(parts, sep))
				}
				s, w := untrustedParts(items)
				return rewrap(w, s)
			}
		},
		"date": func(layout string, val any) any {
			if layout == "" {
				layout = time.RFC3339
			}
			switch v := val.(type) {
			case time.Time:
				return v.Format(layout)
			case *time.Time:
				if v == nil {
					return ""
				}
				return v.Format(layout)
			default:
				s, wrap := untrustedParts(val)
				if t, err := time.Parse(time.RFC3339Nano, strings.TrimSpace(s)); err == nil {
					return rewrap(wrap, t.Format(layout))
				}
				return rewrap(wrap, s)
			}
		},
		"bytes": formatBytes,
		"default": func(def any, val any) any {
			if isEmptyValue(val) {
				return def
			}
			return val
		},
		"upper": func(val any) any {
			s, wrap := untrustedParts(val)
			return rewrap(wrap, strings.ToUpper(s))
		},
		"lower": func(val any) any {
			s, wrap := untrustedParts(val)
			return rewrap(wrap, strings.ToLower(s))
		},
		"list": func(items ...any) []any { return items },
	}
}

func formatBytes(v any) string {
	var n int64
	switch t := v.(type) {
	case int:
		n = int64(t)
	case int64:
		n = t
	case float64:
		n = int64(t)
	case string:
		parsed, _ := strconv.ParseInt(strings.TrimSpace(t), 10, 64)
		n = parsed
	default:
		parsed, _ := strconv.ParseInt(strings.TrimSpace(fmt.Sprint(v)), 10, 64)
		n = parsed
	}
	switch {
	case n < 1024:
		return fmt.Sprintf("%d B", n)
	case n < 1024*1024:
		return fmt.Sprintf("%.1f KiB", float64(n)/1024.0)
	default:
		return fmt.Sprintf("%.1f MiB", float64(n)/(1024.0*1024.0))
	}
}

func isEmptyValue(v any) bool {
	if v == nil {
		return true
	}
	switch t := v.(type) {
	case Untrusted:
		return strings.TrimSpace(t.Value) == ""
	case *Untrusted:
		return t == nil || strings.TrimSpace(t.Value) == ""
	case string:
		return strings.TrimSpace(t) == ""
	case bool:
		return !t
	case int:
		return t == 0
	case int64:
		return t == 0
	case float64:
		return t == 0
	default:
		rv := reflect.ValueOf(v)
		switch rv.Kind() {
		case reflect.Slice, reflect.Map, reflect.Array:
			return rv.Len() == 0
		}
	}
	return false
}

// ValidateTemplate parses tmplStr with missingkey=error and the allowlisted
// FuncMap, walks the parse tree to reject unknown variables and untrusted
// variables rendered outside fence, and verifies the catalog example render
// fits within slot.MaxBytes.
func ValidateTemplate(slot catalog.Slot, tmplStr string) error {
	normalized := NormalizeTemplateAliases(slot, tmplStr)
	tmpl, err := parseStrict(slot.ID, normalized)
	if err != nil {
		return err
	}
	if err := validateAST(slot, normalized, tmpl.Tree); err != nil {
		return err
	}
	exampleData := BuildExampleVars(slot)
	rendered, err := executeParsed(slot, tmpl, exampleData)
	if err != nil {
		return err
	}
	if slot.MaxBytes > 0 && len(rendered) > slot.MaxBytes {
		return &ValidationError{
			SlotID:  slot.ID,
			Line:    1,
			Column:  1,
			Kind:    "max_bytes_exceeded",
			Message: fmt.Sprintf("example render is %d bytes, exceeding max_bytes %d", len(rendered), slot.MaxBytes),
			Err:     ErrMaxBytesExceeded,
		}
	}
	return nil
}

// ValidateForSave runs ValidateTemplate plus secret scanning before saving an override.
func ValidateForSave(slot catalog.Slot, tmplStr string) error {
	if hasSecret, kind := ContainsSecret(tmplStr); hasSecret {
		return &ValidationError{
			SlotID:  slot.ID,
			Line:    1,
			Column:  1,
			Kind:    "secret_detected",
			Message: fmt.Sprintf("template appears to contain a %s secret; use registered secret references instead", kind),
			Err:     ErrSecretDetected,
		}
	}
	return ValidateTemplate(slot, tmplStr)
}

// Render validates and renders tmplStr for slot with vars, wrapping untrusted
// declared variables in Untrusted as second-line runtime defense, enforcing
// MaxBytes truncation when runtime input overflows, and computing the SHA-256.
func Render(slot catalog.Slot, tmplStr string, vars map[string]any, layers []collab.PromptLayer) (collab.RenderedSlot, error) {
	normalized := NormalizeTemplateAliases(slot, tmplStr)
	tmpl, err := parseStrict(slot.ID, normalized)
	if err != nil {
		return collab.RenderedSlot{}, err
	}
	if err := validateAST(slot, normalized, tmpl.Tree); err != nil {
		return collab.RenderedSlot{}, err
	}

	prepared := prepareRuntimeVars(slot, vars)
	text, err := executeParsed(slot, tmpl, prepared)
	if err != nil {
		return collab.RenderedSlot{}, err
	}
	if !strings.Contains(normalized, "<no value>") && strings.Contains(text, "<no value>") {
		text = strings.ReplaceAll(text, "<no value>", "")
	}

	truncated := false
	if slot.MaxBytes > 0 && len(text) > slot.MaxBytes {
		text = truncateRendered(text, slot.MaxBytes)
		truncated = true
	}

	sum := sha256.Sum256([]byte(text))
	outLayers := make([]collab.PromptLayer, len(layers))
	copy(outLayers, layers)

	return collab.RenderedSlot{
		SlotID:    slot.ID,
		Placement: slot.Placement,
		Text:      text,
		SHA256:    hex.EncodeToString(sum[:]),
		Bytes:     len(text),
		Layers:    outLayers,
		Truncated: truncated,
	}, nil
}

var parseErrLineRe = regexp.MustCompile(`template: [^:]+:(\d+):`)

func parseStrict(slotID, tmplStr string) (*template.Template, error) {
	tmpl, err := template.New(slotID).
		Option("missingkey=error").
		Funcs(AllowlistFuncMap()).
		Parse(tmplStr)
	if err != nil {
		line := 1
		if m := parseErrLineRe.FindStringSubmatch(err.Error()); len(m) == 2 {
			if n, convErr := strconv.Atoi(m[1]); convErr == nil && n > 0 {
				line = n
			}
		}
		return nil, &ValidationError{
			SlotID:  slotID,
			Line:    line,
			Column:  1,
			Kind:    "invalid_template",
			Message: err.Error(),
			Err:     ErrInvalidTemplate,
		}
	}
	return tmpl, nil
}

func executeParsed(slot catalog.Slot, tmpl *template.Template, data map[string]any) (string, error) {
	var buf bytes.Buffer
	if err := tmpl.Execute(&buf, data); err != nil {
		return "", &ValidationError{
			SlotID:  slot.ID,
			Line:    1,
			Column:  1,
			Kind:    "render_error",
			Message: err.Error(),
			Err:     ErrInvalidTemplate,
		}
	}
	return buf.String(), nil
}

type astValidator struct {
	slot          catalog.Slot
	src           string
	exactVars     map[string]catalog.SlotVar
	prefixVars    map[string]catalog.SlotVar
	listVars      map[string]catalog.SlotVar
	untrustedVars map[string]bool
	localTrust    map[string]bool   // $var -> untrusted
	localPath     map[string]string // $var -> resolved dotted path
	dotStack      []dotContext
}

type dotContext struct {
	rootPath  string
	inList    bool
	untrusted bool
}

func validateAST(slot catalog.Slot, src string, tree *parse.Tree) error {
	if tree == nil || tree.Root == nil {
		return nil
	}
	v := &astValidator{
		slot:          slot,
		src:           src,
		exactVars:     make(map[string]catalog.SlotVar, len(slot.Vars)),
		prefixVars:    make(map[string]catalog.SlotVar, len(slot.Vars)),
		listVars:      make(map[string]catalog.SlotVar),
		untrustedVars: make(map[string]bool),
		localTrust:    make(map[string]bool),
		localPath:     make(map[string]string),
		dotStack:      []dotContext{{rootPath: "", inList: false, untrusted: false}},
	}
	for _, sv := range slot.Vars {
		norm := normalizeVarPath(sv.Name)
		v.exactVars[norm] = sv
		if sv.Type == catalog.VarList {
			v.listVars[norm] = sv
		}
		if sv.Trust == catalog.TrustUntrusted {
			v.untrustedVars[norm] = true
		}
		// Register parent prefixes (e.g. ".Clock" for ".Clock.TZ") so conditionals
		// like {{if .Clock}} or {{with .Clock}} work without being flagged unknown.
		parts := strings.Split(strings.TrimPrefix(norm, "."), ".")
		for i := 1; i < len(parts); i++ {
			prefix := "." + strings.Join(parts[:i], ".")
			if _, exists := v.prefixVars[prefix]; !exists {
				v.prefixVars[prefix] = sv
			}
		}
	}
	return v.walkList(tree.Root)
}

func normalizeVarPath(name string) string {
	n := strings.TrimSpace(name)
	if n == "" {
		return ""
	}
	if !strings.HasPrefix(n, ".") {
		n = "." + n
	}
	return n
}

func (v *astValidator) currentDot() dotContext {
	return v.dotStack[len(v.dotStack)-1]
}

func (v *astValidator) lineCol(pos parse.Pos) (int, int) {
	offset := int(pos)
	if offset < 0 {
		return 1, 1
	}
	if offset > len(v.src) {
		offset = len(v.src)
	}
	prefix := v.src[:offset]
	line := strings.Count(prefix, "\n") + 1
	lastNL := strings.LastIndexByte(prefix, '\n')
	col := offset - lastNL
	if col < 1 {
		col = 1
	}
	return line, col
}

func (v *astValidator) walkList(list *parse.ListNode) error {
	if list == nil {
		return nil
	}
	for _, node := range list.Nodes {
		if err := v.walkNode(node); err != nil {
			return err
		}
	}
	return nil
}

func (v *astValidator) walkNode(node parse.Node) error {
	switch n := node.(type) {
	case *parse.TextNode, *parse.CommentNode:
		return nil
	case *parse.ActionNode:
		_, _, err := v.checkPipe(n.Pipe, true)
		return err
	case *parse.IfNode:
		if _, _, err := v.checkPipe(n.Pipe, false); err != nil {
			return err
		}
		if err := v.walkList(n.List); err != nil {
			return err
		}
		return v.walkList(n.ElseList)
	case *parse.RangeNode:
		tainted, path, err := v.checkPipe(n.Pipe, false)
		if err != nil {
			return err
		}
		ctx := v.deriveSubDot(n.Pipe, true, tainted, path)
		v.dotStack = append(v.dotStack, ctx)
		err = v.walkList(n.List)
		v.dotStack = v.dotStack[:len(v.dotStack)-1]
		if err != nil {
			return err
		}
		return v.walkList(n.ElseList)
	case *parse.WithNode:
		tainted, path, err := v.checkPipe(n.Pipe, false)
		if err != nil {
			return err
		}
		ctx := v.deriveSubDot(n.Pipe, false, tainted, path)
		v.dotStack = append(v.dotStack, ctx)
		err = v.walkList(n.List)
		v.dotStack = v.dotStack[:len(v.dotStack)-1]
		if err != nil {
			return err
		}
		return v.walkList(n.ElseList)
	case *parse.TemplateNode:
		line, col := v.lineCol(n.Position())
		return &ValidationError{
			SlotID:  v.slot.ID,
			Line:    line,
			Column:  col,
			Kind:    "invalid_template",
			Message: "nested template invocations are not allowed",
			Err:     ErrInvalidTemplate,
		}
	default:
		return nil
	}
}

func (v *astValidator) resolveNodePath(node parse.Node) string {
	cur := v.currentDot()
	switch n := node.(type) {
	case *parse.FieldNode:
		return v.resolveFieldPath(n.Ident)
	case *parse.DotNode:
		return cur.rootPath
	case *parse.VariableNode:
		if len(n.Ident) == 0 {
			return ""
		}
		if n.Ident[0] == "$" {
			if len(n.Ident) > 1 {
				return "." + strings.Join(n.Ident[1:], ".")
			}
			return ""
		}
		base := v.localPath[n.Ident[0]]
		if len(n.Ident) == 1 {
			return base
		}
		rel := "." + strings.Join(n.Ident[1:], ".")
		if base == "" || base == "." || base == "$" {
			return rel
		}
		return base + rel
	case *parse.ChainNode:
		base := v.resolveNodePath(n.Node)
		if len(n.Field) == 0 {
			return base
		}
		rel := "." + strings.Join(n.Field, ".")
		if base == "" || base == "." || base == "$" {
			return rel
		}
		return base + rel
	case *parse.PipeNode:
		if len(n.Cmds) == 1 && len(n.Cmds[0].Args) == 1 {
			return v.resolveNodePath(n.Cmds[0].Args[0])
		}
		return ""
	default:
		return ""
	}
}

func (v *astValidator) deriveSubDot(pipe *parse.PipeNode, isRange bool, tainted bool, path string) dotContext {
	cur := v.currentDot()
	resolved := path
	if resolved == "" && pipe != nil && len(pipe.Cmds) == 1 && len(pipe.Cmds[0].Args) == 1 {
		resolved = v.resolveNodePath(pipe.Cmds[0].Args[0])
	}
	if resolved == "." || resolved == "$" {
		resolved = ""
	}
	_, isList := v.listVars[resolved]
	return dotContext{
		rootPath:  resolved,
		inList:    isRange || isList || cur.inList,
		untrusted: tainted || cur.untrusted || v.untrustedVars[resolved],
	}
}

// checkPipe validates every variable referenced in pipe and returns whether
// the pipeline result is tainted, its resolved dotted path (when a direct
// reference), and any validation error. When outputs is true (an ActionNode
// printing into the prompt), any untrusted value MUST pass through `fence`.
func (v *astValidator) checkPipe(pipe *parse.PipeNode, outputs bool) (bool, string, error) {
	if pipe == nil {
		return false, "", nil
	}
	// Assigning to a local variable does not output directly.
	if len(pipe.Decl) > 0 {
		outputs = false
	}

	pipeUntrusted := false
	pipeUntrustedVar := ""
	pipeUntrustedPos := pipe.Position()
	pipePath := ""

	for i, cmd := range pipe.Cmds {
		cmdUntrusted, cmdVar, cmdPos, cmdPath, fenced, err := v.checkCommand(cmd, i, pipeUntrusted, pipeUntrustedVar, pipeUntrustedPos)
		if err != nil {
			return false, "", err
		}
		if i == 0 {
			pipePath = cmdPath
		} else {
			pipePath = ""
		}
		if fenced {
			pipeUntrusted = false
			pipeUntrustedVar = ""
			pipePath = ""
		} else if cmdUntrusted {
			pipeUntrusted = true
			pipeUntrustedVar = cmdVar
			pipeUntrustedPos = cmdPos
		}
	}

	if len(pipe.Decl) > 0 {
		for _, decl := range pipe.Decl {
			if len(decl.Ident) > 0 {
				v.localTrust[decl.Ident[0]] = pipeUntrusted
				if pipePath != "" {
					v.localPath[decl.Ident[0]] = pipePath
				} else {
					delete(v.localPath, decl.Ident[0])
				}
			}
		}
	}

	if outputs && pipeUntrusted {
		line, col := v.lineCol(pipeUntrustedPos)
		return true, pipePath, &ValidationError{
			SlotID:   v.slot.ID,
			Variable: pipeUntrustedVar,
			Line:     line,
			Column:   col,
			Kind:     "untrusted_unfenced",
			Message:  fmt.Sprintf("untrusted variable %s must be rendered through {{fence ...}}", pipeUntrustedVar),
			Err:      ErrUntrustedUnfenced,
		}
	}
	return pipeUntrusted, pipePath, nil
}

func (v *astValidator) checkCommand(
	cmd *parse.CommandNode,
	cmdIdx int,
	inUntrusted bool,
	inVar string,
	inPos parse.Pos,
) (outUntrusted bool, outVar string, outPos parse.Pos, outPath string, fenced bool, err error) {
	if cmd == nil || len(cmd.Args) == 0 {
		return inUntrusted, inVar, inPos, "", false, nil
	}

	isFenceCall := false
	if ident, ok := cmd.Args[0].(*parse.IdentifierNode); ok && ident.Ident == "fence" {
		isFenceCall = true
	}

	if isFenceCall {
		if cmdIdx > 0 {
			line, col := v.lineCol(cmd.Position())
			return false, "", 0, "", false, &ValidationError{
				SlotID:  v.slot.ID,
				Line:    line,
				Column:  col,
				Kind:    "invalid_fence",
				Message: `fence must be called as {{fence .x "source"}}; piped input binds to source`,
				Err:     ErrInvalidTemplate,
			}
		}
		if len(cmd.Args) != 3 {
			line, col := v.lineCol(cmd.Position())
			return false, "", 0, "", false, &ValidationError{
				SlotID:  v.slot.ID,
				Line:    line,
				Column:  col,
				Kind:    "invalid_fence",
				Message: `fence requires 2 arguments: {{fence .x "source"}}`,
				Err:     ErrInvalidTemplate,
			}
		}
	}

	foundUntrusted := inUntrusted
	foundVar := inVar
	foundPos := inPos
	resolvedPath := ""

	for idx, arg := range cmd.Args {
		u, varName, pos, argPath, argErr := v.checkArg(arg)
		if argErr != nil {
			return false, "", 0, "", false, argErr
		}
		if len(cmd.Args) == 1 && idx == 0 {
			resolvedPath = argPath
		}
		// For fence(value, source): both args are validated for known vars above;
		// value is fenced and source is sanitized to [A-Za-z0-9_.:/-]{1,64}.
		if isFenceCall && (idx == 1 || idx == 2) {
			continue
		}
		if u {
			foundUntrusted = true
			foundVar = varName
			foundPos = pos
		}
	}

	if isFenceCall {
		return false, "", 0, "", true, nil
	}
	return foundUntrusted, foundVar, foundPos, resolvedPath, false, nil
}

func (v *astValidator) isRootWholeNode(node parse.Node) bool {
	switch n := node.(type) {
	case *parse.DotNode:
		return len(v.dotStack) == 1
	case *parse.VariableNode:
		return len(n.Ident) == 1 && n.Ident[0] == "$"
	case *parse.PipeNode:
		return len(n.Cmds) == 1 && len(n.Cmds[0].Args) == 1 && v.isRootWholeNode(n.Cmds[0].Args[0])
	default:
		return false
	}
}

func (v *astValidator) checkArg(arg parse.Node) (untrusted bool, varName string, pos parse.Pos, resolvedPath string, err error) {
	switch a := arg.(type) {
	case *parse.FieldNode:
		u, vn, vp, ferr := v.checkFieldNode(a)
		return u, vn, vp, vn, ferr
	case *parse.DotNode:
		cur := v.currentDot()
		if len(v.dotStack) == 1 {
			if len(v.untrustedVars) > 0 {
				return true, ".", a.Position(), ".", nil
			}
			return false, ".", a.Position(), ".", nil
		}
		if cur.untrusted {
			return true, cur.rootPath, a.Position(), cur.rootPath, nil
		}
		return false, cur.rootPath, a.Position(), cur.rootPath, nil
	case *parse.VariableNode:
		if len(a.Ident) == 0 {
			return false, "", a.Position(), "", nil
		}
		if a.Ident[0] == "$" {
			if len(a.Ident) > 1 {
				full := "." + strings.Join(a.Ident[1:], ".")
				u, vn, vp, rerr := v.checkRootPath(full, a.Position())
				return u, vn, vp, vn, rerr
			}
			if len(v.untrustedVars) > 0 {
				return true, "$", a.Position(), "$", nil
			}
			return false, "$", a.Position(), "$", nil
		}
		baseTrust := v.localTrust[a.Ident[0]]
		basePath := v.localPath[a.Ident[0]]
		if len(a.Ident) > 1 {
			rel := "." + strings.Join(a.Ident[1:], ".")
			if basePath == "." || basePath == "$" {
				u, vn, vp, rerr := v.checkRootPath(rel, a.Position())
				return u || baseTrust, vn, vp, vn, rerr
			}
			if strings.HasPrefix(basePath, ".") {
				full := basePath + rel
				u, vn, vp, rerr := v.checkRootPath(full, a.Position())
				return u || baseTrust, vn, vp, vn, rerr
			}
			return baseTrust, a.Ident[0] + rel, a.Position(), "", nil
		}
		return baseTrust, a.Ident[0], a.Position(), basePath, nil
	case *parse.ChainNode:
		if len(a.Field) > 0 && v.isRootWholeNode(a.Node) {
			full := "." + strings.Join(a.Field, ".")
			u, vn, vp, rerr := v.checkRootPath(full, a.Position())
			return u, vn, vp, vn, rerr
		}
		baseU, baseVar, basePos, basePath, berr := v.checkArg(a.Node)
		if berr != nil {
			return false, "", 0, "", berr
		}
		if len(a.Field) == 0 {
			return baseU, baseVar, basePos, basePath, nil
		}
		rel := "." + strings.Join(a.Field, ".")
		if basePath == "." || basePath == "$" {
			u, vn, vp, rerr := v.checkRootPath(rel, a.Position())
			return u || baseU, vn, vp, vn, rerr
		}
		if strings.HasPrefix(basePath, ".") {
			full := basePath + rel
			u, vn, vp, rerr := v.checkRootPath(full, a.Position())
			return u || baseU, vn, vp, vn, rerr
		}
		return baseU, baseVar + rel, basePos, "", nil
	case *parse.PipeNode:
		pipeU, pipePath, perr := v.checkPipe(a, false)
		if perr != nil {
			return false, "", 0, "", perr
		}
		vn := pipePath
		if vn == "" {
			vn = a.String()
		}
		return pipeU, vn, a.Position(), pipePath, nil
	default:
		return false, "", arg.Position(), "", nil
	}
}

func (v *astValidator) resolveFieldPath(idents []string) string {
	cur := v.currentDot()
	rel := "." + strings.Join(idents, ".")
	if cur.rootPath == "" || cur.inList {
		return rel
	}
	return cur.rootPath + rel
}

func (v *astValidator) checkFieldNode(fn *parse.FieldNode) (bool, string, parse.Pos, error) {
	cur := v.currentDot()
	if cur.inList {
		// Inside {{range .ListVar}}: element fields are permitted; trust inherits from list var.
		rel := "." + strings.Join(fn.Ident, ".")
		return cur.untrusted, cur.rootPath + rel, fn.Position(), nil
	}
	full := v.resolveFieldPath(fn.Ident)
	return v.checkRootPath(full, fn.Position())
}

func (v *astValidator) checkRootPath(path string, pos parse.Pos) (bool, string, parse.Pos, error) {
	if sv, ok := v.exactVars[path]; ok {
		return sv.Trust == catalog.TrustUntrusted, path, pos, nil
	}
	if _, ok := v.prefixVars[path]; ok {
		return v.untrustedVars[path], path, pos, nil
	}
	// Check if path descends from an object or list variable declared in the slot.
	parts := strings.Split(strings.TrimPrefix(path, "."), ".")
	for i := len(parts) - 1; i >= 1; i-- {
		parent := "." + strings.Join(parts[:i], ".")
		if sv, ok := v.exactVars[parent]; ok && (sv.Type == catalog.VarObject || sv.Type == catalog.VarList) {
			return sv.Trust == catalog.TrustUntrusted, path, pos, nil
		}
	}

	line, col := v.lineCol(pos)
	return false, path, pos, &ValidationError{
		SlotID:   v.slot.ID,
		Variable: path,
		Line:     line,
		Column:   col,
		Kind:     "unknown_variable",
		Message:  fmt.Sprintf("unknown variable %s is not declared for slot %s", path, v.slot.ID),
		Err:      ErrUnknownVariable,
	}
}

// BuildExampleVars synthesizes valid nested template data from slot.Vars
// examples so save-time validation can render templates deterministically.
func BuildExampleVars(slot catalog.Slot) map[string]any {
	root := make(map[string]any)
	for _, sv := range slot.Vars {
		val := parseExampleValue(sv)
		if sv.Trust == catalog.TrustUntrusted {
			val = wrapUntrustedDeep(val, strings.TrimPrefix(normalizeVarPath(sv.Name), "."))
		}
		setNestedPath(root, sv.Name, val)
	}
	return root
}

func parseExampleValue(sv catalog.SlotVar) any {
	switch sv.Type {
	case catalog.VarBool:
		b, _ := strconv.ParseBool(strings.TrimSpace(sv.Example))
		return b
	case catalog.VarInt:
		n, _ := strconv.Atoi(strings.TrimSpace(sv.Example))
		return n
	case catalog.VarList:
		if strings.TrimSpace(sv.Example) != "" {
			var parsed []any
			if err := json.Unmarshal([]byte(sv.Example), &parsed); err == nil {
				return parsed
			}
		}
		return []any{}
	case catalog.VarObject:
		if strings.TrimSpace(sv.Example) != "" {
			var parsed map[string]any
			if err := json.Unmarshal([]byte(sv.Example), &parsed); err == nil {
				return parsed
			}
		}
		return map[string]any{}
	default:
		return sv.Example
	}
}

func prepareRuntimeVars(slot catalog.Slot, in map[string]any) map[string]any {
	out := make(map[string]any, len(in))
	for k, v := range in {
		out[k] = normalizeVar(v)
	}

	// Ensure non-required declared variables default to typed zero values so
	// {{if .Optional}} checks succeed under missingkey=error while required
	// missing variables and unknown variables still fail strictly.
	// Also coerce explicit nil values at declared paths to typed zero values so
	// Go text/template never renders literal "<no value>".
	for _, sv := range slot.Vars {
		if !hasNestedPath(out, sv.Name) {
			if !sv.Required {
				setNestedPath(out, sv.Name, zeroForVarType(sv.Type))
			}
			continue
		}
		if isNilAtPath(out, sv.Name) {
			setNestedPath(out, sv.Name, zeroForVarType(sv.Type))
		}
		if sv.Trust == catalog.TrustUntrusted {
			applyUntrustedDeepAtPath(out, sv.Name)
		}
	}
	return out
}

var (
	aliasDoubleBraceRe = regexp.MustCompile(`(?s)\{\{(.*?)\}\}`)
	aliasSingleBraceRe = regexp.MustCompile(`(^|[^{])\{([a-zA-Z][a-zA-Z0-9_.-]{1,48})\}([^}]|$)`)
	inlineCodeSpanRe   = regexp.MustCompile("`[^`]*`")
	templateReserved   = map[string]bool{
		"if": true, "else": true, "end": true, "range": true, "with": true,
		"define": true, "template": true, "block": true, "nil": true,
		"true": true, "false": true, "and": true, "or": true, "not": true,
		"eq": true, "ne": true, "lt": true, "le": true, "gt": true, "ge": true,
		"len": true, "index": true, "print": true, "printf": true, "println": true,
		"fence": true, "truncate": true, "join": true, "date": true, "bytes": true,
		"default": true, "upper": true, "lower": true, "list": true,
	}
)

// NormalizeTemplateAliases rewrites mustache-style ({{bot_name}}, {{ bot_name }}),
// flat Go-style ({{.BotName}}), and known single-brace ({bot_name}) tokens to
// canonical dotted Go template paths declared on slot (CR-039). Unknown
// variables and untrusted variables still pass through strict AST validation.
func NormalizeTemplateAliases(slot catalog.Slot, tmplStr string) string {
	if tmplStr == "" || len(slot.Vars) == 0 {
		return tmplStr
	}
	declared := make(map[string]bool, len(slot.Vars))
	declaredLower := make(map[string]string, len(slot.Vars))
	for _, sv := range slot.Vars {
		norm := normalizeVarPath(sv.Name)
		if norm == "" {
			continue
		}
		declared[norm] = true
		declaredLower[strings.ToLower(norm)] = norm
	}

	resolveExplicitAlias := func(token string) (string, bool) {
		t := strings.TrimSpace(token)
		if t == "" || strings.ContainsAny(t, " \t\n\r|()\"'`$") {
			return "", false
		}
		for _, cand := range interpolate.LookupAliasCandidatePaths(t) {
			dotCand := "." + strings.TrimPrefix(cand, ".")
			if declared[dotCand] {
				return dotCand, true
			}
			if canon, ok := declaredLower[strings.ToLower(dotCand)]; ok {
				return canon, true
			}
		}
		return "", false
	}

	resolveForSlot := func(token string) (string, bool) {
		t := strings.TrimSpace(token)
		if t == "" || strings.ContainsAny(t, " \t\n\r|()\"'`$") {
			return "", false
		}
		bare := strings.TrimPrefix(t, ".")
		if templateReserved[strings.ToLower(bare)] {
			return "", false
		}
		withDot := "." + bare
		if declared[withDot] {
			return withDot, true
		}
		if canon, ok := declaredLower[strings.ToLower(withDot)]; ok {
			return canon, true
		}
		return resolveExplicitAlias(t)
	}

	// Helper that rewrites explicit identity single-brace aliases ONLY inside
	// literal text outside `{{...}}` template actions/comments and inline
	// backtick code spans, respecting dot scope and leaving REST path params
	// such as `{date}`, `{model}`, and `{username}` untouched.
	rewriteLiteralSingleBraces := func(lit string, scoped bool) string {
		if !strings.Contains(lit, "{") {
			return lit
		}
		prefixRoot := ""
		if scoped {
			prefixRoot = "$"
		}
		rewriteChunk := func(chunk string) string {
			out := chunk
			for {
				next := aliasSingleBraceRe.ReplaceAllStringFunc(out, func(match string) string {
					sub := aliasSingleBraceRe.FindStringSubmatch(match)
					if len(sub) < 4 {
						return match
					}
					prefix, token, suffix := sub[1], sub[2], sub[3]
					if !interpolate.IsSingleBraceSafeAlias(token) {
						return match
					}
					if canon, ok := resolveExplicitAlias(token); ok {
						return prefix + "{{" + prefixRoot + canon + "}}" + suffix
					}
					return match
				})
				if next == out {
					break
				}
				out = next
			}
			return out
		}
		spans := inlineCodeSpanRe.FindAllStringIndex(lit, -1)
		if len(spans) == 0 {
			return rewriteChunk(lit)
		}
		var sb strings.Builder
		last := 0
		for _, sp := range spans {
			if sp[0] > last {
				sb.WriteString(rewriteChunk(lit[last:sp[0]]))
			}
			sb.WriteString(lit[sp[0]:sp[1]])
			last = sp[1]
		}
		if last < len(lit) {
			sb.WriteString(rewriteChunk(lit[last:]))
		}
		return sb.String()
	}

	// Track block nesting (`with`/`range` change dot `.` scope; `if`/`define`/`block` do not;
	// `else` on `with`/`range` restores outer dot scope; `else with` enters dot scope)
	// so relative field accesses and template actions/comments are never corrupted.
	var blockStack []bool // true => current branch changes dot scope (`with`/`range`)
	scopedDepth := 0
	var outBuf strings.Builder
	outBuf.Grow(len(tmplStr))
	lastIdx := 0
	for _, loc := range aliasDoubleBraceRe.FindAllStringSubmatchIndex(tmplStr, -1) {
		outBuf.WriteString(rewriteLiteralSingleBraces(tmplStr[lastIdx:loc[0]], scopedDepth > 0))
		match := tmplStr[loc[0]:loc[1]]
		inner := tmplStr[loc[2]:loc[3]]
		expr := strings.TrimSpace(inner)
		// Strip optional trim markers `{{-` / `-}}` only for keyword classification.
		trimExpr := strings.TrimSpace(strings.TrimSuffix(strings.TrimPrefix(expr, "-"), "-"))
		kw1, kw2 := firstTwoTemplateKeywords(trimExpr)
		switch kw1 {
		case "range", "with":
			blockStack = append(blockStack, true)
			scopedDepth++
			outBuf.WriteString(match)
		case "if", "define", "block":
			blockStack = append(blockStack, false)
			outBuf.WriteString(match)
		case "else":
			if n := len(blockStack); n > 0 {
				if kw2 == "with" {
					if !blockStack[n-1] {
						blockStack[n-1] = true
						scopedDepth++
					}
				} else {
					// Plain `{{else}}` or `{{else if ...}}` restores outer dot scope.
					if blockStack[n-1] {
						blockStack[n-1] = false
						scopedDepth--
					}
				}
			}
			outBuf.WriteString(match)
		case "end":
			if n := len(blockStack); n > 0 {
				if blockStack[n-1] {
					scopedDepth--
				}
				blockStack = blockStack[:n-1]
			}
			outBuf.WriteString(match)
		default:
			if strings.HasPrefix(expr, "/*") || strings.HasPrefix(expr, "-") || strings.HasSuffix(expr, "-") {
				outBuf.WriteString(match)
			} else if scopedDepth > 0 {
				// Inside `with`/`range`, never rewrite dot-prefixed relative accesses (`.Name`);
				// rewrite bare mustache aliases (`{{bot_name}}`) using root `$` (`{{$.Bot.DisplayName}}`).
				if !strings.HasPrefix(expr, ".") {
					if canon, ok := resolveExplicitAlias(expr); ok {
						outBuf.WriteString("{{$" + canon + "}}")
					} else {
						outBuf.WriteString(match)
					}
				} else {
					outBuf.WriteString(match)
				}
			} else if canon, ok := resolveForSlot(expr); ok {
				outBuf.WriteString("{{" + canon + "}}")
			} else {
				outBuf.WriteString(match)
			}
		}
		lastIdx = loc[1]
	}
	outBuf.WriteString(rewriteLiteralSingleBraces(tmplStr[lastIdx:], scopedDepth > 0))
	return outBuf.String()
}

func firstTwoTemplateKeywords(expr string) (string, string) {
	fields := strings.Fields(expr)
	switch len(fields) {
	case 0:
		return "", ""
	case 1:
		return fields[0], ""
	default:
		return fields[0], fields[1]
	}
}

func isNilAtPath(root map[string]any, dotted string) bool {
	parts := strings.Split(strings.TrimPrefix(normalizeVarPath(dotted), "."), ".")
	if len(parts) == 0 {
		return false
	}
	var cur any = root
	for _, p := range parts {
		m, ok := cur.(map[string]any)
		if !ok || m == nil {
			return false
		}
		next, exists := m[p]
		if !exists {
			return false
		}
		cur = next
	}
	return cur == nil
}

// normalizeVar dereferences pointer chains (returning nil for typed-nil pointers
// before any type assertion or fmt.Stringer check), preserves primitives,
// Untrusted, time.Time, json.Number, and []byte as dereferenced values,
// flattens Go structs with exported fields (including those implementing
// fmt.Stringer) into map[string]any, and converts string-keyed maps and
// non-[]byte slices/arrays recursively.
func normalizeVar(v any) any {
	if v == nil {
		return nil
	}

	rv := reflect.ValueOf(v)
	var nonNilPtrStringer fmt.Stringer
	for rv.Kind() == reflect.Ptr {
		if rv.IsNil() {
			return nil
		}
		if nonNilPtrStringer == nil {
			if s, ok := rv.Interface().(fmt.Stringer); ok {
				nonNilPtrStringer = s
			}
		}
		rv = rv.Elem()
	}
	val := rv.Interface()

	switch val.(type) {
	case Untrusted, time.Time, json.Number, []byte,
		string, bool,
		int, int8, int16, int32, int64,
		uint, uint8, uint16, uint32, uint64, uintptr,
		float32, float64:
		return val
	}

	switch rv.Kind() {
	case reflect.Struct:
		out := make(map[string]any)
		flattenStructInto(rv, out)
		if len(out) == 0 {
			if _, ok := val.(fmt.Stringer); ok {
				return val
			}
			if nonNilPtrStringer != nil {
				return nonNilPtrStringer
			}
		}
		return out
	case reflect.Map:
		if rv.IsNil() {
			return map[string]any(nil)
		}
		if rv.Type().Key().Kind() != reflect.String {
			return val
		}
		out := make(map[string]any, rv.Len())
		iter := rv.MapRange()
		for iter.Next() {
			out[iter.Key().String()] = normalizeVar(iter.Value().Interface())
		}
		return out
	case reflect.Slice:
		if rv.IsNil() {
			return []any(nil)
		}
		if rv.Type().Elem().Kind() == reflect.Uint8 {
			return val
		}
		out := make([]any, rv.Len())
		for i := 0; i < rv.Len(); i++ {
			out[i] = normalizeVar(rv.Index(i).Interface())
		}
		return out
	case reflect.Array:
		if rv.Type().Elem().Kind() == reflect.Uint8 {
			return val
		}
		out := make([]any, rv.Len())
		for i := 0; i < rv.Len(); i++ {
			out[i] = normalizeVar(rv.Index(i).Interface())
		}
		return out
	default:
		if _, ok := val.(fmt.Stringer); ok {
			return val
		}
		if nonNilPtrStringer != nil {
			return nonNilPtrStringer
		}
		return val
	}
}

func flattenStructInto(rv reflect.Value, out map[string]any) {
	rt := rv.Type()
	// First pass: explicit exported non-anonymous fields take precedence.
	for i := 0; i < rt.NumField(); i++ {
		sf := rt.Field(i)
		if sf.Anonymous || !sf.IsExported() {
			continue
		}
		out[sf.Name] = normalizeVar(rv.Field(i).Interface())
	}
	// Second pass: flatten anonymous embedded structs without overwriting outer fields.
	for i := 0; i < rt.NumField(); i++ {
		sf := rt.Field(i)
		if !sf.Anonymous {
			continue
		}
		fv := rv.Field(i)
		for fv.Kind() == reflect.Ptr {
			if fv.IsNil() {
				break
			}
			fv = fv.Elem()
		}
		if fv.Kind() == reflect.Struct {
			sub := make(map[string]any)
			flattenStructInto(fv, sub)
			for k, val := range sub {
				if _, exists := out[k]; !exists {
					out[k] = val
				}
			}
		} else if sf.IsExported() {
			if _, exists := out[sf.Name]; !exists {
				out[sf.Name] = normalizeVar(rv.Field(i).Interface())
			}
		}
	}
}

func zeroForVarType(t catalog.VarType) any {
	switch t {
	case catalog.VarBool:
		return false
	case catalog.VarInt:
		return 0
	case catalog.VarList:
		return []any(nil)
	case catalog.VarObject:
		return map[string]any{}
	default:
		return ""
	}
}

// wrapUntrustedDeep recursively wraps non-empty strings, time.Time (formatted
// as RFC3339Nano so AllowlistFuncMap["date"] continues to work while keeping
// output wrapped in Untrusted), and non-Untrusted fmt.Stringer values inside
// Untrusted, while returning nil safely for typed-nil pointers and keeping ""
// and non-string scalars unwrapped so {{if .Field}} remains falsy on empty strings.
func wrapUntrustedDeep(v any, src string) any {
	if v == nil {
		return nil
	}
	rv := reflect.ValueOf(v)
	var nonNilPtrStringer fmt.Stringer
	for rv.Kind() == reflect.Ptr {
		if rv.IsNil() {
			return nil
		}
		if nonNilPtrStringer == nil {
			if s, ok := rv.Interface().(fmt.Stringer); ok {
				nonNilPtrStringer = s
			}
		}
		rv = rv.Elem()
	}
	val := rv.Interface()

	switch t := val.(type) {
	case Untrusted:
		return t
	case time.Time:
		return Untrusted{
			Value:  t.Format(time.RFC3339Nano),
			Source: src,
			Trust:  "untrusted",
		}
	case string:
		if t == "" {
			return ""
		}
		return Untrusted{
			Value:  t,
			Source: src,
			Trust:  "untrusted",
		}
	case map[string]any:
		out := make(map[string]any, len(t))
		for k, elem := range t {
			out[k] = wrapUntrustedDeep(elem, src)
		}
		return out
	case []any:
		out := make([]any, len(t))
		for i, elem := range t {
			out[i] = wrapUntrustedDeep(elem, src)
		}
		return out
	case fmt.Stringer:
		s := t.String()
		if s == "" {
			return ""
		}
		return Untrusted{
			Value:  s,
			Source: src,
			Trust:  "untrusted",
		}
	default:
		if nonNilPtrStringer != nil {
			s := nonNilPtrStringer.String()
			if s == "" {
				return ""
			}
			return Untrusted{
				Value:  s,
				Source: src,
				Trust:  "untrusted",
			}
		}
		if rv.Kind() == reflect.String {
			s := rv.String()
			if s == "" {
				return ""
			}
			return Untrusted{
				Value:  s,
				Source: src,
				Trust:  "untrusted",
			}
		}
		return val
	}
}

func applyUntrustedDeepAtPath(root map[string]any, dotted string) {
	parts := strings.Split(strings.TrimPrefix(normalizeVarPath(dotted), "."), ".")
	if len(parts) == 0 {
		return
	}
	cur := root
	for i := 0; i < len(parts)-1; i++ {
		next, ok := cur[parts[i]].(map[string]any)
		if !ok {
			return
		}
		cur = next
	}
	leaf := parts[len(parts)-1]
	val, exists := cur[leaf]
	if !exists || val == nil {
		return
	}
	src := strings.TrimPrefix(normalizeVarPath(dotted), ".")
	cur[leaf] = wrapUntrustedDeep(val, src)
}

func setNestedPath(root map[string]any, dotted string, val any) {
	parts := strings.Split(strings.TrimPrefix(normalizeVarPath(dotted), "."), ".")
	if len(parts) == 0 {
		return
	}
	cur := root
	for i := 0; i < len(parts)-1; i++ {
		key := parts[i]
		next, ok := cur[key].(map[string]any)
		if !ok {
			next = make(map[string]any)
			cur[key] = next
		}
		cur = next
	}
	cur[parts[len(parts)-1]] = val
}

func hasNestedPath(root map[string]any, dotted string) bool {
	parts := strings.Split(strings.TrimPrefix(normalizeVarPath(dotted), "."), ".")
	if len(parts) == 0 {
		return false
	}
	var cur any = root
	for _, p := range parts {
		m, ok := cur.(map[string]any)
		if !ok {
			return false
		}
		next, exists := m[p]
		if !exists {
			return false
		}
		cur = next
	}
	return true
}

const (
	untrustedOpenPrefix = "<untrusted_content "
	untrustedCloseTag   = "</untrusted_content>"
)

// truncateRendered truncates s to at most maxBytes UTF-8 bytes while ensuring
// no <untrusted_content> fence is left unclosed and no partial HTML entity
// (&amp;, &lt;, &gt;, &#91;) is split at the cut boundary (#13).
func truncateRendered(s string, maxBytes int) string {
	if maxBytes <= 0 || len(s) <= maxBytes {
		return s
	}
	cut := truncateUTF8Bytes(s, maxBytes)
	open := strings.LastIndex(cut, untrustedOpenPrefix)
	if open < 0 {
		return cut
	}
	if strings.Contains(cut[open:], untrustedCloseTag) {
		return cut
	}
	hdrEnd := strings.IndexByte(cut[open:], '>')
	if hdrEnd < 0 {
		return cut[:open]
	}
	bodyStart := open + hdrEnd + 1
	if maxBytes < bodyStart+len(untrustedCloseBoundary) {
		return cut[:open]
	}
	limit := maxBytes - len(untrustedCloseBoundary)
	prefix := truncateUTF8Bytes(s, limit)
	if amp := strings.LastIndexByte(prefix[bodyStart:], '&'); amp >= 0 {
		tail := prefix[bodyStart+amp:]
		if !strings.ContainsAny(tail, "; \t\n") {
			prefix = prefix[:bodyStart+amp]
		}
	}
	if strings.HasSuffix(prefix, "\n") {
		return prefix + untrustedCloseTag
	}
	return prefix + untrustedCloseBoundary
}

func truncateUTF8Bytes(s string, maxBytes int) string {
	if maxBytes <= 0 || len(s) <= maxBytes {
		return s
	}
	i := maxBytes
	for i > 0 && !utf8.RuneStart(s[i]) {
		i--
	}
	return s[:i]
}

// Checksum returns the hex-encoded SHA-256 of s.
func Checksum(s string) string {
	sum := sha256.Sum256([]byte(s))
	return hex.EncodeToString(sum[:])
}

// EstimateTokens returns a fast deterministic token estimate (ceil(bytes/4)).
func EstimateTokens(s string) int {
	if len(s) == 0 {
		return 0
	}
	return (len(s) + 3) / 4
}

// IsValidationError reports whether err is a *ValidationError.
func IsValidationError(err error) (*ValidationError, bool) {
	var ve *ValidationError
	if errors.As(err, &ve) {
		return ve, true
	}
	return nil, false
}
