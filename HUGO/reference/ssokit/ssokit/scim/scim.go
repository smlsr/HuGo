// Package scim is the protocol layer of a SCIM 2.0 service provider (RFC 7643, RFC 7644): schema
// URNs, the error shape, `attr eq "v"` filters, PATCH evaluation over a resource map, and helpers
// that read attributes case-insensitively. Storage, matching and the HTTP routes are the host's.
package scim

import (
	"encoding/json"
	"fmt"
	"net/http"
	"regexp"
	"slices"
	"strconv"
	"strings"
)

// SCIM schema and message URNs (RFC 7643 §8.7, RFC 7644 §3).
const (
	SchemaUser       = "urn:ietf:params:scim:schemas:core:2.0:User"
	SchemaGroup      = "urn:ietf:params:scim:schemas:core:2.0:Group"
	SchemaEnterprise = "urn:ietf:params:scim:schemas:extension:enterprise:2.0:User"
	SchemaSPConfig   = "urn:ietf:params:scim:schemas:core:2.0:ServiceProviderConfig"
	SchemaList       = "urn:ietf:params:scim:api:messages:2.0:ListResponse"
	SchemaPatchOp    = "urn:ietf:params:scim:api:messages:2.0:PatchOp"
	SchemaError      = "urn:ietf:params:scim:api:messages:2.0:Error"
)

// scimType values of an Error (RFC 7644 §3.12).
const (
	InvalidFilter = "invalidFilter"
	InvalidSyntax = "invalidSyntax"
	InvalidValue  = "invalidValue"
	Uniqueness    = "uniqueness"
	NoTarget      = "noTarget"
)

// Error is a SCIM error response (RFC 7644 §3.12): the HTTP status, scimType when the status is 400 or
// 409, and a detail that names no attribute value.
type Error struct {
	Status int
	Type   string
	Detail string
}

func (e *Error) Error() string { return e.Detail }

// Err is an *Error with status, scimType typ and a formatted detail.
func Err(status int, typ, format string, a ...any) error {
	return &Error{Status: status, Type: typ, Detail: fmt.Sprintf(format, a...)}
}

// Bad is a 400 *Error.
func Bad(typ, format string, a ...any) error {
	return Err(http.StatusBadRequest, typ, format, a...)
}

// PatchOp is a SCIM PATCH request (RFC 7644 §3.5.2).
type PatchOp struct {
	Schemas    []string         `json:"schemas"`
	Operations []PatchOperation `json:"Operations"`
}

// PatchOperation is one operation of a PatchOp.
type PatchOperation struct {
	Op    string `json:"op"`
	Path  string `json:"path"`
	Value any    `json:"value"`
}

// eqFilter is the one filter form evaluated: `<attribute> eq "<value>"`.
var eqFilter = regexp.MustCompile(`^\s*([A-Za-z][A-Za-z0-9_.:$-]*)\s+(?i:eq)\s+"((?:[^"\\]|\\.)*)"\s*$`)

// ParseEq is a filter's attribute and value; "" is no filter. Any other filter form is a 400
// invalidFilter.
func ParseEq(filter string) (attr, value string, err error) {
	if strings.TrimSpace(filter) == "" {
		return "", "", nil
	}
	m := eqFilter.FindStringSubmatch(filter)
	if m == nil {
		return "", "", Bad(InvalidFilter, "only `<attribute> eq \"<value>\"` filters are supported")
	}
	v, err := strconv.Unquote(`"` + m[2] + `"`)
	if err != nil {
		return "", "", Bad(InvalidFilter, "the filter value is not a valid string")
	}
	return m[1], v, nil
}

// valuePath is `attr[sub eq "v"]` or `attr[sub eq "v"].sub2` of a PATCH path.
var valuePath = regexp.MustCompile(`^([A-Za-z][A-Za-z0-9_$-]*)\[(.+)\](?:\.([A-Za-z][A-Za-z0-9_$-]*))?$`)

// ApplyPatch applies ops to the resource res in order (RFC 7644 §3.5.2): add, replace and remove, with no
// path, a simple or sub-attribute path, an extension URN path or a value-filter path.
func ApplyPatch(res map[string]any, ops []PatchOperation) error {
	if len(ops) == 0 {
		return Bad(InvalidSyntax, "a PATCH names at least one operation")
	}
	for i, op := range ops {
		kind := strings.ToLower(strings.TrimSpace(op.Op))
		if kind != "add" && kind != "replace" && kind != "remove" {
			return Bad(InvalidSyntax, "Operations[%d]: op %q is not add, replace or remove", i, op.Op)
		}
		if err := applyOne(res, kind, strings.TrimSpace(op.Path), op.Value); err != nil {
			return err
		}
	}
	return nil
}

func applyOne(res map[string]any, kind, path string, value any) error {
	switch {
	case path == "":
		if kind == "remove" {
			return Bad(NoTarget, "a remove names its path")
		}
		obj, ok := value.(map[string]any)
		if !ok {
			return Bad(InvalidSyntax, "an operation without a path carries an object")
		}
		for k, v := range obj {
			if strings.HasPrefix(strings.ToLower(k), "urn:") && objOf(v) != nil && !strings.EqualFold(k, SchemaUser) && !strings.EqualFold(k, SchemaGroup) {
				ext := ensureObj(res, k)
				for sk, sv := range objOf(v) {
					setAttr(ext, kind, sk, sv)
				}
				continue
			}
			if objOf(v) != nil && (strings.EqualFold(k, SchemaUser) || strings.EqualFold(k, SchemaGroup)) {
				for sk, sv := range objOf(v) {
					setAttr(res, kind, sk, sv)
				}
				continue
			}
			setAttr(res, kind, k, v)
		}
		return nil
	case strings.HasPrefix(strings.ToLower(path), "urn:"):
		i := strings.LastIndex(path, ":")
		schema, attr := path[:i], path[i+1:]
		if strings.EqualFold(schema, SchemaUser) || strings.EqualFold(schema, SchemaGroup) {
			return applyOne(res, kind, attr, value)
		}
		return applyOne(ensureObj(res, schema), kind, attr, value)
	}
	if m := valuePath.FindStringSubmatch(path); m != nil {
		return applyFiltered(res, kind, m[1], m[2], m[3], value)
	}
	if head, sub, ok := strings.Cut(path, "."); ok {
		return applyOne(ensureObj(res, head), kind, sub, value)
	}
	if kind == "remove" {
		return removeAttr(res, path, value)
	}
	setAttr(res, kind, path, value)
	return nil
}

// applyFiltered is a value-filter path: the elements of the multi-valued attr that match filter.
func applyFiltered(res map[string]any, kind, attr, filter, sub string, value any) error {
	fa, fv, err := ParseEq(filter)
	if err != nil {
		return err
	}
	key := KeyOf(res, attr)
	list := listOf(res[key])
	match := func(e any) bool { return strings.EqualFold(Scalar(Lookup(objOf(e), fa)), fv) }
	var out []any
	hit := false
	for _, e := range list {
		if !match(e) {
			out = append(out, e)
			continue
		}
		hit = true
		switch {
		case kind == "remove" && sub == "":
			continue
		case kind == "remove":
			delete(objOf(e), KeyOf(objOf(e), sub))
		case sub != "":
			objOf(e)[KeyOf(objOf(e), sub)] = value
		default:
			if obj := objOf(value); obj != nil {
				for k, v := range obj {
					objOf(e)[KeyOf(objOf(e), k)] = v
				}
			}
		}
		out = append(out, e)
	}
	if !hit && kind != "remove" {
		el := map[string]any{fa: fv}
		if sub != "" {
			el[sub] = value
		} else if obj := objOf(value); obj != nil {
			for k, v := range obj {
				el[k] = v
			}
		}
		out = append(out, el)
	}
	if out == nil {
		out = []any{}
	}
	res[KeyOf(res, attr)] = out
	return nil
}

// multiValued are the multi-valued attributes of the User and Group schemas (RFC 7643 §4.1.2, §4.2): an add
// of one object to them is an add of a one-element list.
var multiValued = map[string]bool{
	"members": true, "emails": true, "phonenumbers": true, "ims": true, "photos": true, "addresses": true,
	"groups": true, "entitlements": true, "roles": true, "x509certificates": true,
}

// setAttr is add or replace of one attribute: add merges into a multi-valued attribute (RFC 7644 §3.5.2.1:
// the values already there stay, a value already there is not added twice), replace sets it.
func setAttr(res map[string]any, kind, name string, value any) {
	key := KeyOf(res, name)
	if kind == "add" {
		cur, curList := AnyList(res[key])
		more, moreList := AnyList(value)
		if !moreList && multiValued[fold(name)] && objOf(value) != nil {
			more, moreList = []any{value}, true
		}
		if moreList && (curList || res[key] == nil) {
			out := slices.Clone(cur)
			for _, v := range more {
				id := Scalar(Lookup(objOf(v), "value"))
				if id != "" && slices.ContainsFunc(out, func(e any) bool { return Scalar(Lookup(objOf(e), "value")) == id }) {
					continue
				}
				out = append(out, v)
			}
			res[key] = out
			return
		}
	}
	res[key] = value
}

// AnyList is v as a []any when it is a JSON array or a list of objects built in Go.
func AnyList(v any) ([]any, bool) {
	switch l := v.(type) {
	case []any:
		return l, true
	case []map[string]any:
		out := make([]any, len(l))
		for i, m := range l {
			out[i] = m
		}
		return out, true
	}
	return nil, false
}

// removeAttr removes an attribute; with a list value it removes those elements (by value) of a
// multi-valued attribute.
func removeAttr(res map[string]any, name string, value any) error {
	key := KeyOf(res, name)
	drop, isList := value.([]any)
	if !isList || len(drop) == 0 {
		delete(res, key)
		return nil
	}
	gone := map[string]bool{}
	for _, d := range drop {
		gone[Scalar(objOf(d)["value"])] = true
	}
	out := []any{}
	for _, e := range listOf(res[key]) {
		if !gone[Scalar(objOf(e)["value"])] {
			out = append(out, e)
		}
	}
	res[key] = out
	return nil
}

// KeyOf is the key of m that name names, case-insensitively (RFC 7643 §2.1); name itself when none does.
func KeyOf(m map[string]any, name string) string {
	if _, ok := m[name]; ok {
		return name
	}
	for k := range m {
		if strings.EqualFold(k, name) {
			return k
		}
	}
	return name
}

// Lookup is the value of attribute name of m, case-insensitively; nil for a nil m.
func Lookup(m map[string]any, name string) any {
	if m == nil {
		return nil
	}
	return m[KeyOf(m, name)]
}

func ensureObj(m map[string]any, name string) map[string]any {
	key := KeyOf(m, name)
	if o := objOf(m[key]); o != nil {
		return o
	}
	o := map[string]any{}
	m[key] = o
	return o
}

// Scalar is a JSON scalar as a string: a string, a number or a boolean; "" for anything else.
func Scalar(v any) string {
	switch x := v.(type) {
	case string:
		return x
	case bool:
		return strconv.FormatBool(x)
	case json.Number:
		return x.String()
	case float64:
		return strconv.FormatFloat(x, 'f', -1, 64)
	}
	return ""
}

// Flatten is the attributes of a SCIM resource by folded name, for a directory attribute map: every
// scalar of the core schema and of each extension, the first (or primary) e-mail as mail and email,
// employeeNumber as employeeId, the name parts and the manager's value.
func Flatten(res map[string]any) map[string]string {
	out := map[string]string{}
	put := func(k, v string) {
		if v = strings.TrimSpace(v); v != "" {
			if _, ok := out[fold(k)]; !ok {
				out[fold(k)] = v
			}
		}
	}
	walk := func(m map[string]any) {
		for k, v := range m {
			if s := Scalar(v); s != "" {
				put(k, s)
			}
		}
	}
	walk(res)
	for k, v := range res {
		if strings.HasPrefix(strings.ToLower(k), "urn:") {
			ext := objOf(v)
			walk(ext)
			if mgr := objOf(Lookup(ext, "manager")); mgr != nil {
				put("manager", Scalar(mgr["value"]))
			}
		}
	}
	if n := objOf(Lookup(res, "name")); n != nil {
		walk(n)
	}
	if mail := PrimaryValue(listOf(Lookup(res, "emails"))); mail != "" {
		put("mail", mail)
		put("email", mail)
		put("emails", mail)
	}
	if addr := primaryObj(listOf(Lookup(res, "addresses"))); addr != nil {
		put("officeLocation", Scalar(Lookup(addr, "locality")))
	}
	if v, ok := out[fold("employeeNumber")]; ok {
		put("employeeId", v)
	}
	return out
}

func primaryObj(list []any) map[string]any {
	var first map[string]any
	for _, e := range list {
		m := objOf(e)
		if m == nil {
			continue
		}
		if first == nil {
			first = m
		}
		if b, _ := Lookup(m, "primary").(bool); b {
			return m
		}
	}
	return first
}

func objOf(v any) map[string]any {
	m, _ := v.(map[string]any)
	return m
}

func listOf(v any) []any {
	l, _ := v.([]any)
	return l
}

func fold(s string) string { return strings.ToLower(strings.TrimSpace(s)) }

// PrimaryValue is the value of the primary element of a multi-valued attribute, else of the first.
func PrimaryValue(list []any) string { return Scalar(Lookup(primaryObj(list), "value")) }

// ActiveOf is the resource's active: a boolean, or "true" / "false" as some IdPs send it; ok is false when
// the resource does not name it.
func ActiveOf(res map[string]any) (active, ok bool, err error) {
	v, present := res[KeyOf(res, "active")]
	if !present || v == nil {
		return false, false, nil
	}
	switch x := v.(type) {
	case bool:
		return x, true, nil
	case string:
		b, perr := strconv.ParseBool(strings.TrimSpace(x))
		if perr != nil {
			return false, false, Bad(InvalidValue, "active is a boolean")
		}
		return b, true, nil
	}
	return false, false, Bad(InvalidValue, "active is a boolean")
}
