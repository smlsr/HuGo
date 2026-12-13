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

// AllowlistFuncMap returns the exact allowlisted template FuncMap specified in
// docs/spec/PROMPTS.md §5: fence, truncate, join, date, bytes, default, upper, lower, list.
func AllowlistFuncMap() template.FuncMap {
	return template.FuncMap{
		"fence": func(val any, source string) string {
			return Fence(val, source)
		},
		"truncate": func(val any, maxRunes int) string {
			var s string
			var wrap *Untrusted
			switch v := val.(type) {
			case Untrusted:
				s = v.Value
				cp := v
				wrap = &cp
			case *Untrusted:
				if v != nil {
					s = v.Value
					cp := *v
					wrap = &cp
				}
			default:
				s = fmt.Sprint(val)
			}
			if maxRunes <= 0 || utf8.RuneCountInString(s) <= maxRunes {
				if wrap != nil {
					return wrap.String()
				}
				return s
			}
			runes := []rune(s)
			clipped := string(runes[:maxRunes])
			if wrap != nil {
				wrap.Value = clipped
				return wrap.String()
			}
			return clipped
		},
		"join": func(items any, sep string) string {
			if items == nil {
				return ""
			}
			switch v := items.(type) {
			case []string:
				return strings.Join(v, sep)
			case []any:
				parts := make([]string, 0, len(v))
				for _, item := range v {
					parts = append(parts, fmt.Sprint(item))
				}
				return strings.Join(parts, sep)
			default:
				rv := reflect.ValueOf(items)
				if rv.Kind() == reflect.Slice || rv.Kind() == reflect.Array {
					parts := make([]string, 0, rv.Len())
					for i := 0; i < rv.Len(); i++ {
						parts = append(parts, fmt.Sprint(rv.Index(i).Interface()))
					}
					return strings.Join(parts, sep)
				}
				return fmt.Sprint(items)
			}
		},
		"date": func(layout string, val any) string {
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
			case string:
				if t, err := time.Parse(time.RFC3339, strings.TrimSpace(v)); err == nil {
					return t.Format(layout)
				}
				return v
			default:
				return fmt.Sprint(val)
			}
		},
		"bytes": formatBytes,
		"default": func(def any, val any) any {
			if isEmptyValue(val) {
				return def
			}
			return val
		},
		"upper": func(val any) string { return strings.ToUpper(fmt.Sprint(val)) },
		"lower": func(val any) string { return strings.ToLower(fmt.Sprint(val)) },
		"list":  func(items ...any) []any { return items },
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
	tmpl, err := parseStrict(slot.ID, tmplStr)
	if err != nil {
		return err
	}
	if err := validateAST(slot, tmplStr, tmpl.Tree); err != nil {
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
	tmpl, err := parseStrict(slot.ID, tmplStr)
	if err != nil {
		return collab.RenderedSlot{}, err
	}
	if err := validateAST(slot, tmplStr, tmpl.Tree); err != nil {
		return collab.RenderedSlot{}, err
	}

	prepared := prepareRuntimeVars(slot, vars)
	text, err := executeParsed(slot, tmpl, prepared)
	if err != nil {
		return collab.RenderedSlot{}, err
	}

	truncated := false
	if slot.MaxBytes > 0 && len(text) > slot.MaxBytes {
		text = truncateUTF8Bytes(text, slot.MaxBytes)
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
	localTrust    map[string]bool // $var -> untrusted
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
		return v.checkPipe(n.Pipe, true)
	case *parse.IfNode:
		if err := v.checkPipe(n.Pipe, false); err != nil {
			return err
		}
		if err := v.walkList(n.List); err != nil {
			return err
		}
		return v.walkList(n.ElseList)
	case *parse.RangeNode:
		if err := v.checkPipe(n.Pipe, false); err != nil {
			return err
		}
		ctx := v.deriveSubDot(n.Pipe, true)
		v.dotStack = append(v.dotStack, ctx)
		err := v.walkList(n.List)
		v.dotStack = v.dotStack[:len(v.dotStack)-1]
		if err != nil {
			return err
		}
		return v.walkList(n.ElseList)
	case *parse.WithNode:
		if err := v.checkPipe(n.Pipe, false); err != nil {
			return err
		}
		ctx := v.deriveSubDot(n.Pipe, false)
		v.dotStack = append(v.dotStack, ctx)
		err := v.walkList(n.List)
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

func (v *astValidator) deriveSubDot(pipe *parse.PipeNode, isRange bool) dotContext {
	cur := v.currentDot()
	if pipe == nil || len(pipe.Cmds) == 0 || len(pipe.Cmds[0].Args) == 0 {
		return dotContext{rootPath: cur.rootPath, inList: isRange || cur.inList, untrusted: cur.untrusted}
	}
	if fn, ok := pipe.Cmds[0].Args[0].(*parse.FieldNode); ok {
		full := v.resolveFieldPath(fn.Ident)
		_, isList := v.listVars[full]
		return dotContext{
			rootPath:  full,
			inList:    isRange || isList || cur.inList,
			untrusted: cur.untrusted || v.untrustedVars[full],
		}
	}
	return dotContext{rootPath: cur.rootPath, inList: isRange || cur.inList, untrusted: cur.untrusted}
}

// checkPipe validates every variable referenced in pipe. When outputs is true
// (i.e. an ActionNode printing into the prompt), any untrusted value MUST pass
// through `fence` before being emitted.
func (v *astValidator) checkPipe(pipe *parse.PipeNode, outputs bool) error {
	if pipe == nil {
		return nil
	}
	// Assigning to a local variable does not output directly.
	if len(pipe.Decl) > 0 {
		outputs = false
	}

	pipeUntrusted := false
	pipeUntrustedVar := ""
	pipeUntrustedPos := pipe.Position()

	for _, cmd := range pipe.Cmds {
		cmdUntrusted, cmdVar, cmdPos, fenced, err := v.checkCommand(cmd, pipeUntrusted, pipeUntrustedVar, pipeUntrustedPos)
		if err != nil {
			return err
		}
		if fenced {
			pipeUntrusted = false
			pipeUntrustedVar = ""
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
			}
		}
	}

	if outputs && pipeUntrusted {
		line, col := v.lineCol(pipeUntrustedPos)
		return &ValidationError{
			SlotID:   v.slot.ID,
			Variable: pipeUntrustedVar,
			Line:     line,
			Column:   col,
			Kind:     "untrusted_unfenced",
			Message:  fmt.Sprintf("untrusted variable %s must be rendered through {{fence ...}}", pipeUntrustedVar),
			Err:      ErrUntrustedUnfenced,
		}
	}
	return nil
}

func (v *astValidator) checkCommand(
	cmd *parse.CommandNode,
	inUntrusted bool,
	inVar string,
	inPos parse.Pos,
) (outUntrusted bool, outVar string, outPos parse.Pos, fenced bool, err error) {
	if cmd == nil || len(cmd.Args) == 0 {
		return inUntrusted, inVar, inPos, false, nil
	}

	isFenceCall := false
	if ident, ok := cmd.Args[0].(*parse.IdentifierNode); ok && ident.Ident == "fence" {
		isFenceCall = true
	}

	foundUntrusted := inUntrusted
	foundVar := inVar
	foundPos := inPos

	for idx, arg := range cmd.Args {
		u, varName, pos, argErr := v.checkArg(arg)
		if argErr != nil {
			return false, "", 0, false, argErr
		}
		// For fence(value, source): the value arg (idx 1) is fenced by this call;
		// passing an untrusted value as the source attribute label (idx 2) is NOT fenced.
		if isFenceCall && idx == 1 {
			continue
		}
		if u {
			foundUntrusted = true
			foundVar = varName
			foundPos = pos
		}
	}

	if isFenceCall {
		return false, "", 0, true, nil
	}
	return foundUntrusted, foundVar, foundPos, false, nil
}

func (v *astValidator) checkArg(arg parse.Node) (untrusted bool, varName string, pos parse.Pos, err error) {
	switch a := arg.(type) {
	case *parse.FieldNode:
		return v.checkFieldNode(a)
	case *parse.DotNode:
		cur := v.currentDot()
		if cur.untrusted {
			return true, cur.rootPath, a.Position(), nil
		}
		return false, cur.rootPath, a.Position(), nil
	case *parse.VariableNode:
		if len(a.Ident) == 0 {
			return false, "", a.Position(), nil
		}
		if a.Ident[0] == "$" {
			if len(a.Ident) > 1 {
				return v.checkRootPath("."+strings.Join(a.Ident[1:], "."), a.Position())
			}
			return false, "$", a.Position(), nil
		}
		if v.localTrust[a.Ident[0]] {
			return true, a.Ident[0], a.Position(), nil
		}
		return false, a.Ident[0], a.Position(), nil
	case *parse.ChainNode:
		return v.checkArg(a.Node)
	case *parse.PipeNode:
		pipeU := false
		pipeVar := ""
		pipePos := a.Position()
		for _, c := range a.Cmds {
			u, vn, vp, f, cerr := v.checkCommand(c, pipeU, pipeVar, pipePos)
			if cerr != nil {
				return false, "", 0, cerr
			}
			if f {
				pipeU = false
				pipeVar = ""
			} else if u {
				pipeU = true
				pipeVar = vn
				pipePos = vp
			}
		}
		return pipeU, pipeVar, pipePos, nil
	default:
		return false, "", arg.Position(), nil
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
		if sv.Trust == catalog.TrustUntrusted && sv.Type == catalog.VarString {
			val = Untrusted{
				Value:  fmt.Sprint(val),
				Source: strings.TrimPrefix(sv.Name, "."),
				Trust:  "untrusted",
			}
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
	out := deepCopyMap(in)
	if out == nil {
		out = make(map[string]any)
	}

	// Ensure non-required declared variables default to typed zero values so
	// {{if .Optional}} checks succeed under missingkey=error while required
	// missing variables and unknown variables still fail strictly.
	for _, sv := range slot.Vars {
		if !hasNestedPath(out, sv.Name) {
			if !sv.Required {
				setNestedPath(out, sv.Name, zeroForVarType(sv.Type))
			}
			continue
		}
		if sv.Trust == catalog.TrustUntrusted {
			wrapUntrustedAtPath(out, sv.Name)
		}
	}
	return out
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

func wrapUntrustedAtPath(root map[string]any, dotted string) {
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
	switch v := val.(type) {
	case Untrusted, *Untrusted:
		return
	case string:
		cur[leaf] = Untrusted{
			Value:  v,
			Source: strings.TrimPrefix(normalizeVarPath(dotted), "."),
			Trust:  "untrusted",
		}
	}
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

func deepCopyMap(in map[string]any) map[string]any {
	if in == nil {
		return nil
	}
	out := make(map[string]any, len(in))
	for k, v := range in {
		if m, ok := v.(map[string]any); ok {
			out[k] = deepCopyMap(m)
		} else {
			out[k] = v
		}
	}
	return out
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
