// Command gen reads api/asyncapi/events.v1.yaml and generates deterministic
// event types for Go, TypeScript, and Dart.
package main

import (
	"bytes"
	"flag"
	"fmt"
	"go/format"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"go.yaml.in/yaml/v4"
)

type asyncAPIDoc struct {
	AsyncAPI   string     `yaml:"asyncapi"`
	Components components `yaml:"components"`
}

type components struct {
	Schemas  map[string]*schema  `yaml:"schemas"`
	Messages map[string]*message `yaml:"messages"`
}

type message struct {
	Name        string           `yaml:"name"`
	Title       string           `yaml:"title"`
	Summary     string           `yaml:"summary"`
	Publisher   string           `yaml:"x-publisher"`
	Subscribers []string         `yaml:"x-subscribers"`
	Payload     *schemaRef       `yaml:"payload"`
	Examples    []messageExample `yaml:"examples"`
}

type messageExample struct {
	Name    string         `yaml:"name"`
	Summary string         `yaml:"summary"`
	Payload map[string]any `yaml:"payload"`
}

type schemaRef struct {
	Ref string `yaml:"$ref"`
}

type schema struct {
	Ref                  string             `yaml:"$ref"`
	Type                 string             `yaml:"type"`
	Format               string             `yaml:"format"`
	Description          string             `yaml:"description"`
	Required             []string           `yaml:"required"`
	Properties           map[string]*schema `yaml:"properties"`
	Items                *schema            `yaml:"items"`
	Enum                 []string           `yaml:"enum"`
	Nullable             bool               `yaml:"nullable"`
	AdditionalProperties any                `yaml:"additionalProperties"`
}

type eventSpec struct {
	Key        string
	EventType  string
	GoName     string
	TSDataName string
	TSEvtName  string
	DartData   string
	DartEvt    string
	SchemaName string
	Schema     *schema
	Summary    string
}

type helperSchemaSpec struct {
	Name   string
	Schema *schema
}

type propSpec struct {
	JSONName string
	GoName   string
	DartName string
	Required bool
	Schema   *schema
}

func main() {
	specPath := flag.String("spec", "api/asyncapi/events.v1.yaml", "path to AsyncAPI YAML document")
	goOut := flag.String("go-out", "api/gen/events.gen.go", "output path for generated Go file")
	tsOut := flag.String("ts-out", "packages/api-client-ts/src/events.gen.ts", "output path for generated TypeScript file")
	dartOut := flag.String("dart-out", "packages/hugo_api/lib/events.gen.dart", "output path for generated Dart file")
	flag.Parse()

	if err := run(*specPath, *goOut, *tsOut, *dartOut); err != nil {
		fmt.Fprintf(os.Stderr, "events gen: %v\n", err)
		os.Exit(1)
	}
}

func run(specPath, goOut, tsOut, dartOut string) error {
	raw, err := os.ReadFile(specPath)
	if err != nil {
		return fmt.Errorf("read %s: %w", specPath, err)
	}

	var doc asyncAPIDoc
	if err := yaml.Unmarshal(raw, &doc); err != nil {
		return fmt.Errorf("parse %s: %w", specPath, err)
	}
	if !strings.HasPrefix(doc.AsyncAPI, "3.") {
		return fmt.Errorf("%s: expected asyncapi 3.x, got %q", specPath, doc.AsyncAPI)
	}
	if doc.Components.Schemas["EventEnvelope"] == nil {
		return fmt.Errorf("%s: missing components.schemas.EventEnvelope", specPath)
	}

	events, payloadSchemas, err := collectEvents(&doc)
	if err != nil {
		return fmt.Errorf("%s: %w", specPath, err)
	}
	helpers, err := collectHelperSchemas(&doc, payloadSchemas)
	if err != nil {
		return fmt.Errorf("%s: %w", specPath, err)
	}

	if goOut != "" {
		src, err := generateGo(specPath, helpers, events)
		if err != nil {
			return fmt.Errorf("generate Go: %w", err)
		}
		if err := writeFile(goOut, src); err != nil {
			return err
		}
	}
	if tsOut != "" {
		src := generateTS(specPath, helpers, events)
		if err := writeFile(tsOut, src); err != nil {
			return err
		}
	}
	if dartOut != "" {
		src, err := generateDart(specPath, helpers, events)
		if err != nil {
			return fmt.Errorf("generate Dart: %w", err)
		}
		if err := writeFile(dartOut, src); err != nil {
			return err
		}
	}
	return nil
}

func collectEvents(doc *asyncAPIDoc) ([]eventSpec, map[string]bool, error) {
	if len(doc.Components.Messages) == 0 {
		return nil, nil, fmt.Errorf("components.messages is empty")
	}

	seenTypes := make(map[string]string, len(doc.Components.Messages))
	payloadSchemas := make(map[string]bool, len(doc.Components.Messages))
	events := make([]eventSpec, 0, len(doc.Components.Messages))

	keys := make([]string, 0, len(doc.Components.Messages))
	for k := range doc.Components.Messages {
		keys = append(keys, k)
	}
	sort.Strings(keys)

	for _, key := range keys {
		msg := doc.Components.Messages[key]
		if msg == nil {
			return nil, nil, fmt.Errorf("message %q is nil", key)
		}
		if msg.Name == "" {
			return nil, nil, fmt.Errorf("message %q missing name", key)
		}
		if prev, dup := seenTypes[msg.Name]; dup {
			return nil, nil, fmt.Errorf("duplicate event type %q in messages %q and %q", msg.Name, prev, key)
		}
		seenTypes[msg.Name] = key

		if msg.Payload == nil || msg.Payload.Ref == "" {
			return nil, nil, fmt.Errorf("message %q (%s) missing payload $ref", key, msg.Name)
		}
		schemaName, err := resolveLocalRef(msg.Payload.Ref)
		if err != nil {
			return nil, nil, fmt.Errorf("message %q (%s): %w", key, msg.Name, err)
		}
		if schemaName == "EventEnvelope" {
			return nil, nil, fmt.Errorf("message %q (%s): payload cannot $ref EventEnvelope", key, msg.Name)
		}
		s := doc.Components.Schemas[schemaName]
		if s == nil {
			return nil, nil, fmt.Errorf("message %q (%s) references unknown schema %q", key, msg.Name, schemaName)
		}
		if err := validateObjectSchema(schemaName, s); err != nil {
			return nil, nil, fmt.Errorf("message %q (%s): %w", key, msg.Name, err)
		}
		if len(msg.Examples) == 0 {
			return nil, nil, fmt.Errorf("message %q (%s) must include at least one example", key, msg.Name)
		}
		for idx, ex := range msg.Examples {
			if ex.Payload == nil {
				return nil, nil, fmt.Errorf("message %q (%s) example[%d] has empty payload", key, msg.Name, idx)
			}
			for _, req := range s.Required {
				if _, ok := ex.Payload[req]; !ok {
					return nil, nil, fmt.Errorf("message %q (%s) example[%d] missing required field %q", key, msg.Name, idx, req)
				}
			}
		}

		payloadSchemas[schemaName] = true
		events = append(events, eventSpec{
			Key:        key,
			EventType:  msg.Name,
			GoName:     key + "Event",
			TSDataName: key + "Data",
			TSEvtName:  key + "Event",
			DartData:   key + "Data",
			DartEvt:    key + "Event",
			SchemaName: schemaName,
			Schema:     s,
			Summary:    strings.TrimSpace(msg.Summary),
		})
	}

	sort.Slice(events, func(i, j int) bool {
		return events[i].EventType < events[j].EventType
	})
	return events, payloadSchemas, nil
}

func validateObjectSchema(name string, s *schema) error {
	if s == nil {
		return fmt.Errorf("components.schemas.%s is nil", name)
	}
	if s.Ref != "" {
		return fmt.Errorf("components.schemas.%s must be a concrete object schema, not a $ref (%q)", name, s.Ref)
	}
	if s.Type != "object" {
		return fmt.Errorf("components.schemas.%s has unsupported type %q (expected object schema with explicit properties)", name, s.Type)
	}
	if s.AdditionalProperties != nil {
		if b, ok := s.AdditionalProperties.(bool); !ok || b {
			return fmt.Errorf("components.schemas.%s uses additionalProperties, which is not supported for generated struct/class helper schemas", name)
		}
	}
	if len(s.Properties) == 0 {
		return fmt.Errorf("components.schemas.%s has no properties (expected object schema with explicit properties)", name)
	}
	propNames := make([]string, 0, len(s.Properties))
	for k := range s.Properties {
		propNames = append(propNames, k)
	}
	sort.Strings(propNames)
	for _, k := range propNames {
		if s.Properties[k] == nil {
			return fmt.Errorf("components.schemas.%s.%s is nil", name, k)
		}
	}
	return nil
}

func validateAdditionalPropertiesSubschema(ap any, path string) error {
	if ap == nil {
		return nil
	}
	switch v := ap.(type) {
	case bool:
		if !v {
			return fmt.Errorf("%s: object subschema with additionalProperties: false and no properties cannot hold values", path)
		}
		return nil
	case map[string]any:
		if len(v) == 0 {
			return nil
		}
		if _, hasRef := v["$ref"]; hasRef {
			return fmt.Errorf("%s: additionalProperties $ref map values are not supported", path)
		}
		if _, hasProps := v["properties"]; hasProps {
			return fmt.Errorf("%s: additionalProperties inline object map values are not supported", path)
		}
		if _, hasItems := v["items"]; hasItems {
			return fmt.Errorf("%s: additionalProperties array map values are not supported", path)
		}
		if _, hasNestedAP := v["additionalProperties"]; hasNestedAP {
			return fmt.Errorf("%s: nested additionalProperties map values are not supported", path)
		}
		if nullable, ok := v["nullable"].(bool); ok && nullable {
			return fmt.Errorf("%s: nullable additionalProperties map values are not supported", path)
		}
		t, _ := v["type"].(string)
		if t == "string" {
			return nil
		}
		return fmt.Errorf("%s: unsupported additionalProperties value schema %v (supported: boolean true, empty {}, or {type: string})", path, v)
	default:
		return fmt.Errorf("%s: unsupported additionalProperties value %T", path, ap)
	}
}

func validateSubschema(doc *asyncAPIDoc, payloadSchemas map[string]bool, s *schema, path string) error {
	if s == nil {
		return fmt.Errorf("%s: schema is nil", path)
	}
	if s.Ref != "" {
		target, err := resolveLocalRef(s.Ref)
		if err != nil {
			return fmt.Errorf("%s: %w", path, err)
		}
		if target == "EventEnvelope" {
			return fmt.Errorf("%s: cannot $ref EventEnvelope inside payload/helper schema", path)
		}
		if payloadSchemas[target] {
			return fmt.Errorf("%s: cannot $ref message payload schema %q inside another schema; extract a shared helper schema under components.schemas", path, target)
		}
		targetSchema := doc.Components.Schemas[target]
		if err := validateObjectSchema(target, targetSchema); err != nil {
			return fmt.Errorf("%s references invalid schema %q: %w", path, target, err)
		}
		return nil
	}
	switch s.Type {
	case "string", "integer", "number", "boolean":
		return nil
	case "":
		if len(s.Properties) > 0 || s.Items != nil || s.AdditionalProperties != nil {
			return fmt.Errorf("%s: untyped schema cannot declare properties, items, or additionalProperties", path)
		}
		return nil
	case "array":
		if s.Items != nil {
			return validateSubschema(doc, payloadSchemas, s.Items, path+"[]")
		}
		return nil
	case "object":
		if len(s.Properties) > 0 {
			return fmt.Errorf("%s: inline object subschema with properties is not supported; extract a named schema under components.schemas and $ref it", path)
		}
		return validateAdditionalPropertiesSubschema(s.AdditionalProperties, path)
	default:
		return fmt.Errorf("%s: unsupported schema type %q", path, s.Type)
	}
}

func validateSchemaProperties(doc *asyncAPIDoc, payloadSchemas map[string]bool, s *schema, schemaName string) error {
	propNames := make([]string, 0, len(s.Properties))
	for k := range s.Properties {
		propNames = append(propNames, k)
	}
	sort.Strings(propNames)
	for _, k := range propNames {
		if err := validateSubschema(doc, payloadSchemas, s.Properties[k], schemaName+"."+k); err != nil {
			return err
		}
	}
	return nil
}

func collectHelperSchemas(doc *asyncAPIDoc, payloadSchemas map[string]bool) ([]helperSchemaSpec, error) {
	names := make([]string, 0, len(doc.Components.Schemas))
	for name := range doc.Components.Schemas {
		names = append(names, name)
	}
	sort.Strings(names)

	var helpers []helperSchemaSpec
	for _, name := range names {
		s := doc.Components.Schemas[name]
		if name == "EventEnvelope" {
			continue
		}
		if payloadSchemas[name] {
			if err := validateSchemaProperties(doc, payloadSchemas, s, name); err != nil {
				return nil, err
			}
			continue
		}
		if err := validateObjectSchema(name, s); err != nil {
			return nil, err
		}
		if err := validateSchemaProperties(doc, payloadSchemas, s, name); err != nil {
			return nil, err
		}
		helpers = append(helpers, helperSchemaSpec{Name: name, Schema: s})
	}
	return helpers, nil
}

func resolveLocalRef(ref string) (string, error) {
	const prefix = "#/components/schemas/"
	if !strings.HasPrefix(ref, prefix) {
		return "", fmt.Errorf("unsupported schema $ref %q", ref)
	}
	return strings.TrimPrefix(ref, prefix), nil
}

func sortedProps(s *schema) []propSpec {
	reqSet := make(map[string]bool, len(s.Required))
	for _, r := range s.Required {
		reqSet[r] = true
	}

	// Place required fields first in schema-declared order, followed by remaining
	// optional fields sorted alphabetically for deterministic, readable output.
	seen := make(map[string]bool, len(s.Properties))
	ordered := make([]string, 0, len(s.Properties))
	for _, r := range s.Required {
		if _, ok := s.Properties[r]; ok && !seen[r] {
			ordered = append(ordered, r)
			seen[r] = true
		}
	}
	var opt []string
	for name := range s.Properties {
		if !seen[name] {
			opt = append(opt, name)
		}
	}
	sort.Strings(opt)
	ordered = append(ordered, opt...)

	out := make([]propSpec, 0, len(ordered))
	for _, name := range ordered {
		out = append(out, propSpec{
			JSONName: name,
			GoName:   toGoIdent(name),
			DartName: toCamelCase(name),
			Required: reqSet[name],
			Schema:   s.Properties[name],
		})
	}
	return out
}

var goInitialisms = map[string]string{
	"id":   "ID",
	"url":  "URL",
	"uri":  "URI",
	"http": "HTTP",
	"api":  "API",
	"mcp":  "MCP",
	"mime": "MIME",
	"sha":  "SHA",
	"json": "JSON",
}

func toGoIdent(snake string) string {
	parts := strings.Split(snake, "_")
	var b strings.Builder
	for _, p := range parts {
		if p == "" {
			continue
		}
		lower := strings.ToLower(p)
		if init, ok := goInitialisms[lower]; ok {
			b.WriteString(init)
			continue
		}
		b.WriteString(strings.ToUpper(lower[:1]))
		b.WriteString(lower[1:])
	}
	return b.String()
}

func toCamelCase(snake string) string {
	parts := strings.Split(snake, "_")
	var b strings.Builder
	first := true
	for _, p := range parts {
		if p == "" {
			continue
		}
		lower := strings.ToLower(p)
		if first {
			b.WriteString(lower)
			first = false
			continue
		}
		b.WriteString(strings.ToUpper(lower[:1]))
		b.WriteString(lower[1:])
	}
	return b.String()
}

func additionalPropsType(s *schema) (string, bool) {
	if s == nil || s.AdditionalProperties == nil {
		return "", false
	}
	switch ap := s.AdditionalProperties.(type) {
	case bool:
		if ap {
			return "any", true
		}
		return "", false
	case map[string]any:
		if t, ok := ap["type"].(string); ok && t != "" {
			return t, true
		}
		return "any", true
	default:
		return "any", true
	}
}

func goTypeFor(s *schema, required bool) (string, error) {
	if s.Ref != "" {
		name, err := resolveLocalRef(s.Ref)
		if err != nil {
			return "", err
		}
		if !required || s.Nullable {
			return "*" + name, nil
		}
		return name, nil
	}

	switch s.Type {
	case "string":
		if s.Nullable {
			return "*string", nil
		}
		return "string", nil
	case "integer":
		base := "int64"
		if s.Format == "int32" {
			base = "int32"
		}
		if !required || s.Nullable {
			return "*" + base, nil
		}
		return base, nil
	case "number":
		if !required || s.Nullable {
			return "*float64", nil
		}
		return "float64", nil
	case "boolean":
		if !required || s.Nullable {
			return "*bool", nil
		}
		return "bool", nil
	case "array":
		if s.Items == nil {
			return "[]any", nil
		}
		elem, err := goTypeFor(s.Items, true)
		if err != nil {
			return "", err
		}
		return "[]" + elem, nil
	case "object":
		if apType, ok := additionalPropsType(s); ok {
			if apType == "string" {
				return "map[string]string", nil
			}
			return "map[string]any", nil
		}
		return "map[string]any", nil
	default:
		return "any", nil
	}
}

func generateGo(specPath string, helpers []helperSchemaSpec, events []eventSpec) ([]byte, error) {
	var buf bytes.Buffer
	fmt.Fprintf(&buf, "// Code generated by scripts/events/gen.go from %s. DO NOT EDIT.\n\n", filepath.ToSlash(specPath))
	buf.WriteString("package gen\n\n")
	buf.WriteString(`import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"time"
)

// ErrUnknownEvent is returned when decoding an event whose type is not in the registry.
var ErrUnknownEvent = errors.New("unknown event type")

// HugoEvent is implemented by every generated AsyncAPI event payload struct.
type HugoEvent interface {
	Type() string
}

// EventType identifies a registered HUGO AsyncAPI event type string.
type EventType string

const (
`)
	for _, ev := range events {
		fmt.Fprintf(&buf, "\tEventType%s EventType = %q\n", ev.Key, ev.EventType)
	}
	buf.WriteString(")\n\n")

	buf.WriteString(`// EventEnvelope is the canonical envelope shared by the sync log and event stream
// (docs/spec/EVENTS.md).
type EventEnvelope struct {
	Type           string          ` + "`json:\"type\"`" + `
	AccountID      string          ` + "`json:\"account_id\"`" + `
	DeviceID       string          ` + "`json:\"device_id\"`" + `
	Seq            int64           ` + "`json:\"seq\"`" + `
	Fence          int64           ` + "`json:\"fence\"`" + `
	At             time.Time       ` + "`json:\"at\"`" + `
	BotID          string          ` + "`json:\"bot_id,omitempty\"`" + `
	ConversationID string          ` + "`json:\"conversation_id,omitempty\"`" + `
	RunID          string          ` + "`json:\"run_id,omitempty\"`" + `
	Data           json.RawMessage ` + "`json:\"data\"`" + `
}

// DecodeData decodes the envelope's Data payload into its concrete generated
// HugoEvent struct, returning ErrUnknownEvent if Type is not registered.
func (e EventEnvelope) DecodeData() (HugoEvent, error) {
	return DecodeEventData(e.Type, e.Data)
}

`)

	for _, h := range helpers {
		if h.Schema.Description != "" {
			fmt.Fprintf(&buf, "// %s: %s\n", h.Name, singleLine(h.Schema.Description))
		}
		fmt.Fprintf(&buf, "type %s struct {\n", h.Name)
		for _, p := range sortedProps(h.Schema) {
			goT, err := goTypeFor(p.Schema, p.Required)
			if err != nil {
				return nil, fmt.Errorf("schema %s.%s: %w", h.Name, p.JSONName, err)
			}
			tag := p.JSONName
			if !p.Required {
				tag += ",omitempty"
			}
			fmt.Fprintf(&buf, "\t%s %s `json:%q`\n", p.GoName, goT, tag)
		}
		buf.WriteString("}\n\n")
	}

	for _, ev := range events {
		if ev.Summary != "" {
			fmt.Fprintf(&buf, "// %s represents the %q event. %s\n", ev.GoName, ev.EventType, singleLine(ev.Summary))
		}
		fmt.Fprintf(&buf, "type %s struct {\n", ev.GoName)
		for _, p := range sortedProps(ev.Schema) {
			goT, err := goTypeFor(p.Schema, p.Required)
			if err != nil {
				return nil, fmt.Errorf("event %s.%s: %w", ev.EventType, p.JSONName, err)
			}
			tag := p.JSONName
			if !p.Required {
				tag += ",omitempty"
			}
			fmt.Fprintf(&buf, "\t%s %s `json:%q`\n", p.GoName, goT, tag)
		}
		buf.WriteString("}\n\n")
		fmt.Fprintf(&buf, "// Type returns the canonical AsyncAPI event type string for %s.\n", ev.GoName)
		fmt.Fprintf(&buf, "func (%s) Type() string { return %q }\n\n", ev.GoName, ev.EventType)
	}

	buf.WriteString("var eventTypeOrder = []string{\n")
	for _, ev := range events {
		fmt.Fprintf(&buf, "\t%q,\n", ev.EventType)
	}
	buf.WriteString("}\n\n")

	buf.WriteString("var eventRegistry = map[string]func() HugoEvent{\n")
	for _, ev := range events {
		fmt.Fprintf(&buf, "\t%q: func() HugoEvent { return &%s{} },\n", ev.EventType, ev.GoName)
	}
	buf.WriteString("}\n\n")

	buf.WriteString(`// EventTypes returns a sorted copy of all registered AsyncAPI event type strings.
func EventTypes() []string {
	out := make([]string, len(eventTypeOrder))
	copy(out, eventTypeOrder)
	return out
}

// IsKnownEventType reports whether eventType is present in the event registry.
func IsKnownEventType(eventType string) bool {
	_, ok := eventRegistry[eventType]
	return ok
}

// NewEvent allocates a zero-value pointer to the generated event struct for
// eventType, or returns ErrUnknownEvent if eventType is not registered.
func NewEvent(eventType string) (HugoEvent, error) {
	ctor, ok := eventRegistry[eventType]
	if !ok {
		return nil, fmt.Errorf("%w: %q", ErrUnknownEvent, eventType)
	}
	return ctor(), nil
}

// DecodeEventData decodes a JSON payload for eventType into its registered Go
// event struct. Unknown event types return ErrUnknownEvent.
func DecodeEventData(eventType string, raw []byte) (HugoEvent, error) {
	ev, err := NewEvent(eventType)
	if err != nil {
		return nil, err
	}
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) {
		return nil, fmt.Errorf("event %q: data payload must be a JSON object", eventType)
	}
	if err := json.Unmarshal(trimmed, ev); err != nil {
		return nil, fmt.Errorf("decode event %q: %w", eventType, err)
	}
	return ev, nil
}

// DecodeEventEnvelope decodes a JSON-encoded EventEnvelope and its typed Data
// payload. If the envelope's type is not registered, it returns ErrUnknownEvent.
func DecodeEventEnvelope(raw []byte) (EventEnvelope, HugoEvent, error) {
	var env EventEnvelope
	if err := json.Unmarshal(raw, &env); err != nil {
		return EventEnvelope{}, nil, fmt.Errorf("decode event envelope: %w", err)
	}
	ev, err := DecodeEventData(env.Type, env.Data)
	if err != nil {
		return EventEnvelope{}, nil, err
	}
	return env, ev, nil
}

func isNilEvent(ev HugoEvent) bool {
	if ev == nil {
		return true
	}
	rv := reflect.ValueOf(ev)
	switch rv.Kind() {
	case reflect.Ptr, reflect.Interface, reflect.Map, reflect.Slice, reflect.Func, reflect.Chan:
		return rv.IsNil()
	default:
		return false
	}
}

// EncodeEventEnvelope marshals ev into env.Data, validates ev.Type() against the
// registry, and encodes the resulting EventEnvelope to JSON.
func EncodeEventEnvelope(env EventEnvelope, ev HugoEvent) ([]byte, error) {
	if isNilEvent(ev) {
		return nil, fmt.Errorf("encode event envelope: nil event")
	}
	evType := ev.Type()
	if !IsKnownEventType(evType) {
		return nil, fmt.Errorf("%w: %q", ErrUnknownEvent, evType)
	}
	if env.Type == "" {
		env.Type = evType
	} else if env.Type != evType {
		return nil, fmt.Errorf("encode event envelope: envelope type %q does not match payload type %q", env.Type, evType)
	}
	data, err := json.Marshal(ev)
	if err != nil {
		return nil, fmt.Errorf("marshal event %q: %w", evType, err)
	}
	env.Data = data
	out, err := json.Marshal(env)
	if err != nil {
		return nil, fmt.Errorf("marshal event envelope %q: %w", evType, err)
	}
	return out, nil
}
`)

	formatted, err := format.Source(buf.Bytes())
	if err != nil {
		return nil, fmt.Errorf("gofmt: %w\n%s", err, buf.String())
	}
	return formatted, nil
}

func tsTypeFor(s *schema) string {
	var base string
	if s.Ref != "" {
		name, _ := resolveLocalRef(s.Ref)
		base = name
	} else {
		switch s.Type {
		case "string":
			if len(s.Enum) > 0 {
				quoted := make([]string, len(s.Enum))
				for i, v := range s.Enum {
					quoted[i] = fmt.Sprintf("'%s'", strings.ReplaceAll(v, "'", "\\'"))
				}
				base = strings.Join(quoted, " | ")
			} else {
				base = "string"
			}
		case "integer", "number":
			base = "number"
		case "boolean":
			base = "boolean"
		case "array":
			if s.Items == nil {
				base = "unknown[]"
			} else {
				itemT := tsTypeFor(s.Items)
				if strings.Contains(itemT, " | ") {
					base = "(" + itemT + ")[]"
				} else {
					base = itemT + "[]"
				}
			}
		case "object":
			if apType, ok := additionalPropsType(s); ok && apType == "string" {
				base = "Record<string, string>"
			} else {
				base = "Record<string, unknown>"
			}
		default:
			base = "unknown"
		}
	}
	if s.Nullable {
		return base + " | null"
	}
	return base
}

func generateTS(specPath string, helpers []helperSchemaSpec, events []eventSpec) []byte {
	var buf bytes.Buffer
	fmt.Fprintf(&buf, "// Code generated by scripts/events/gen.go from %s. DO NOT EDIT.\n\n", filepath.ToSlash(specPath))

	buf.WriteString("export const EVENT_TYPES = [\n")
	for _, ev := range events {
		fmt.Fprintf(&buf, "  '%s',\n", ev.EventType)
	}
	buf.WriteString("] as const;\n\n")
	buf.WriteString("export type EventType = (typeof EVENT_TYPES)[number];\n\n")
	buf.WriteString("const EVENT_TYPE_SET: ReadonlySet<string> = new Set<string>(EVENT_TYPES);\n\n")
	buf.WriteString("export function isEventType(value: string): value is EventType {\n")
	buf.WriteString("  return EVENT_TYPE_SET.has(value);\n")
	buf.WriteString("}\n\n")

	buf.WriteString(`export class UnknownEventError extends Error {
  readonly eventType: string;

  constructor(eventType: string) {
    super(` + "`unknown event type: ${eventType}`" + `);
    this.name = 'UnknownEventError';
    this.eventType = eventType;
  }
}

export interface EventEnvelopeBase {
  account_id: string;
  device_id: string;
  seq: number;
  fence: number;
  at: string;
  bot_id?: string;
  conversation_id?: string;
  run_id?: string;
}

`)

	for _, h := range helpers {
		fmt.Fprintf(&buf, "export interface %s {\n", h.Name)
		for _, p := range sortedProps(h.Schema) {
			opt := ""
			if !p.Required {
				opt = "?"
			}
			fmt.Fprintf(&buf, "  %s%s: %s;\n", p.JSONName, opt, tsTypeFor(p.Schema))
		}
		buf.WriteString("}\n\n")
	}

	for _, ev := range events {
		fmt.Fprintf(&buf, "export interface %s {\n", ev.TSDataName)
		for _, p := range sortedProps(ev.Schema) {
			opt := ""
			if !p.Required {
				opt = "?"
			}
			fmt.Fprintf(&buf, "  %s%s: %s;\n", p.JSONName, opt, tsTypeFor(p.Schema))
		}
		buf.WriteString("}\n\n")
		fmt.Fprintf(&buf, "export interface %s extends EventEnvelopeBase {\n", ev.TSEvtName)
		fmt.Fprintf(&buf, "  readonly type: '%s';\n", ev.EventType)
		fmt.Fprintf(&buf, "  data: %s;\n", ev.TSDataName)
		buf.WriteString("}\n\n")
	}

	buf.WriteString("export type HugoEvent =\n")
	for i, ev := range events {
		semi := ""
		if i == len(events)-1 {
			semi = ";"
		}
		fmt.Fprintf(&buf, "  | %s%s\n", ev.TSEvtName, semi)
	}
	buf.WriteString("\n")

	buf.WriteString("export interface EventDataByType {\n")
	for _, ev := range events {
		fmt.Fprintf(&buf, "  '%s': %s;\n", ev.EventType, ev.TSDataName)
	}
	buf.WriteString("}\n\n")

	buf.WriteString(`export type HugoEventHandlers<R> = {
  [K in EventType]: (event: Extract<HugoEvent, { type: K }>) => R;
};

export function assertNeverEvent(event: never): never {
  throw new Error(` + "`Unhandled HugoEvent: ${JSON.stringify(event)}`" + `);
}

export function matchHugoEvent<R>(event: HugoEvent, handlers: HugoEventHandlers<R>): R {
  switch (event.type) {
`)
	for _, ev := range events {
		fmt.Fprintf(&buf, "    case '%s':\n", ev.EventType)
		fmt.Fprintf(&buf, "      return handlers['%s'](event);\n", ev.EventType)
	}
	buf.WriteString(`    default:
      return assertNeverEvent(event);
  }
}

export function parseHugoEvent(raw: unknown): HugoEvent {
  if (typeof raw !== 'object' || raw === null || Array.isArray(raw)) {
    throw new TypeError('Event envelope must be a JSON object');
  }
  const obj = raw as Record<string, unknown>;
  const eventType = obj['type'];
  if (typeof eventType !== 'string' || !isEventType(eventType)) {
    throw new UnknownEventError(typeof eventType === 'string' ? eventType : String(eventType ?? ''));
  }
  if (typeof obj['account_id'] !== 'string' || typeof obj['device_id'] !== 'string') {
    throw new TypeError(` + "`Event \"${eventType}\" missing required string account_id/device_id`" + `);
  }
  if (typeof obj['seq'] !== 'number' || !Number.isFinite(obj['seq']) || typeof obj['fence'] !== 'number' || !Number.isFinite(obj['fence'])) {
    throw new TypeError(` + "`Event \"${eventType}\" missing required finite numeric seq/fence`" + `);
  }
  if (typeof obj['at'] !== 'string') {
    throw new TypeError(` + "`Event \"${eventType}\" missing required string at`" + `);
  }
  for (const optKey of ['bot_id', 'conversation_id', 'run_id'] as const) {
    if (obj[optKey] !== undefined && typeof obj[optKey] !== 'string') {
      throw new TypeError(` + "`Event \"${eventType}\" optional field ${optKey} must be a string`" + `);
    }
  }
  const data = obj['data'];
  if (typeof data !== 'object' || data === null || Array.isArray(data)) {
    throw new TypeError(` + "`Event \"${eventType}\" missing object data payload`" + `);
  }
  return obj as unknown as HugoEvent;
}
`)

	return buf.Bytes()
}

func dartTypeFor(s *schema, required bool) string {
	var base string
	if s.Ref != "" {
		name, _ := resolveLocalRef(s.Ref)
		base = name
	} else {
		switch s.Type {
		case "string":
			base = "String"
		case "integer":
			base = "int"
		case "number":
			base = "double"
		case "boolean":
			base = "bool"
		case "array":
			if s.Items == nil {
				base = "List<Object?>"
			} else {
				base = "List<" + dartTypeFor(s.Items, true) + ">"
			}
		case "object":
			if apType, ok := additionalPropsType(s); ok && apType == "string" {
				base = "Map<String, String>"
			} else {
				base = "Map<String, Object?>"
			}
		default:
			base = "Object?"
		}
	}
	if (!required || s.Nullable) && !strings.HasSuffix(base, "?") {
		return base + "?"
	}
	return base
}

func dartDecodeItemExpr(item *schema, elemVar, ctxExpr string, depth int) (string, error) {
	if item == nil {
		return elemVar, nil
	}
	if item.Nullable {
		nonNull := *item
		nonNull.Nullable = false
		inner, err := dartDecodeItemExpr(&nonNull, elemVar, ctxExpr, depth)
		if err != nil {
			return "", err
		}
		return fmt.Sprintf("(%s == null ? null : %s)", elemVar, inner), nil
	}
	if item.Ref != "" {
		refName, err := resolveLocalRef(item.Ref)
		if err != nil {
			return "", err
		}
		return fmt.Sprintf("%s.fromJson(_asStringKeyMap(%s, %s))", refName, elemVar, ctxExpr), nil
	}
	switch item.Type {
	case "string":
		return fmt.Sprintf("_asString(%s, %s)", elemVar, ctxExpr), nil
	case "integer":
		return fmt.Sprintf("_asInt(%s, %s)", elemVar, ctxExpr), nil
	case "number":
		return fmt.Sprintf("_asDouble(%s, %s)", elemVar, ctxExpr), nil
	case "boolean":
		return fmt.Sprintf("_asBool(%s, %s)", elemVar, ctxExpr), nil
	case "object":
		if apType, ok := additionalPropsType(item); ok && apType == "string" {
			return fmt.Sprintf("_asStringMap(%s, %s)", elemVar, ctxExpr), nil
		}
		return fmt.Sprintf("Map<String, Object?>.from(_asStringKeyMap(%s, %s))", elemVar, ctxExpr), nil
	case "array":
		if item.Items == nil {
			return fmt.Sprintf("_asList(%s, %s)", elemVar, ctxExpr), nil
		}
		nextVar := fmt.Sprintf("e%d", depth+1)
		nextCtx := fmt.Sprintf("'%s[]'", strings.Trim(ctxExpr, "'"))
		inner, err := dartDecodeItemExpr(item.Items, nextVar, nextCtx, depth+1)
		if err != nil {
			return "", err
		}
		return fmt.Sprintf("_asMappedList(%s, %s, (%s) => %s)", elemVar, ctxExpr, nextVar, inner), nil
	case "":
		return elemVar, nil
	default:
		return "", fmt.Errorf("unsupported Dart array item schema type %q", item.Type)
	}
}

func dartFromJSONExpr(p propSpec) (string, error) {
	key := fmt.Sprintf("'%s'", p.JSONName)
	s := p.Schema
	nullable := !p.Required || s.Nullable

	if s.Ref != "" {
		name, err := resolveLocalRef(s.Ref)
		if err != nil {
			return "", err
		}
		if nullable {
			return fmt.Sprintf("json[%s] == null ? null : %s.fromJson(_reqMap(json, %s))", key, name, key), nil
		}
		return fmt.Sprintf("%s.fromJson(_reqMap(json, %s))", name, key), nil
	}

	switch s.Type {
	case "string":
		if nullable {
			return fmt.Sprintf("_optString(json, %s)", key), nil
		}
		return fmt.Sprintf("_reqString(json, %s)", key), nil
	case "integer":
		if nullable {
			return fmt.Sprintf("_optInt(json, %s)", key), nil
		}
		return fmt.Sprintf("_reqInt(json, %s)", key), nil
	case "number":
		if nullable {
			return fmt.Sprintf("_optDouble(json, %s)", key), nil
		}
		return fmt.Sprintf("_reqDouble(json, %s)", key), nil
	case "boolean":
		if nullable {
			return fmt.Sprintf("_optBool(json, %s)", key), nil
		}
		return fmt.Sprintf("_reqBool(json, %s)", key), nil
	case "array":
		if s.Items == nil {
			if nullable {
				return fmt.Sprintf("_optList(json, %s)", key), nil
			}
			return fmt.Sprintf("_reqList(json, %s)", key), nil
		}
		if !s.Items.Nullable && s.Items.Type != "array" {
			if s.Items.Ref != "" {
				refName, err := resolveLocalRef(s.Items.Ref)
				if err != nil {
					return "", err
				}
				if nullable {
					return fmt.Sprintf("_optObjList(json, %s, %s.fromJson)", key, refName), nil
				}
				return fmt.Sprintf("_reqObjList(json, %s, %s.fromJson)", key, refName), nil
			}
			switch s.Items.Type {
			case "string":
				if nullable {
					return fmt.Sprintf("_optStringList(json, %s)", key), nil
				}
				return fmt.Sprintf("_reqStringList(json, %s)", key), nil
			case "integer":
				if nullable {
					return fmt.Sprintf("_optIntList(json, %s)", key), nil
				}
				return fmt.Sprintf("_reqIntList(json, %s)", key), nil
			case "number":
				if nullable {
					return fmt.Sprintf("_optDoubleList(json, %s)", key), nil
				}
				return fmt.Sprintf("_reqDoubleList(json, %s)", key), nil
			case "boolean":
				if nullable {
					return fmt.Sprintf("_optBoolList(json, %s)", key), nil
				}
				return fmt.Sprintf("_reqBoolList(json, %s)", key), nil
			case "object":
				if apType, ok := additionalPropsType(s.Items); ok && apType == "string" {
					if nullable {
						return fmt.Sprintf("_optStringMapList(json, %s)", key), nil
					}
					return fmt.Sprintf("_reqStringMapList(json, %s)", key), nil
				}
				if nullable {
					return fmt.Sprintf("_optObjMapList(json, %s)", key), nil
				}
				return fmt.Sprintf("_reqObjMapList(json, %s)", key), nil
			}
		}
		itemExpr, err := dartDecodeItemExpr(s.Items, "e", fmt.Sprintf("'%s[]'", p.JSONName), 0)
		if err != nil {
			return "", fmt.Errorf("property %q: %w", p.JSONName, err)
		}
		if nullable {
			return fmt.Sprintf("_optMappedList(json, %s, (e) => %s)", key, itemExpr), nil
		}
		return fmt.Sprintf("_reqMappedList(json, %s, (e) => %s)", key, itemExpr), nil
	case "object":
		if apType, ok := additionalPropsType(s); ok && apType == "string" {
			if nullable {
				return fmt.Sprintf("_optStringMap(json, %s)", key), nil
			}
			return fmt.Sprintf("_reqStringMap(json, %s)", key), nil
		}
		if nullable {
			return fmt.Sprintf("_optObjMap(json, %s)", key), nil
		}
		return fmt.Sprintf("_reqObjMap(json, %s)", key), nil
	default:
		if s.Type == "" {
			return fmt.Sprintf("json[%s]", key), nil
		}
		return "", fmt.Errorf("property %q: unsupported Dart schema type %q", p.JSONName, s.Type)
	}
}

func dartNeedsItemToJson(s *schema) bool {
	if s == nil {
		return false
	}
	if s.Ref != "" {
		return true
	}
	if s.Type == "array" {
		return dartNeedsItemToJson(s.Items)
	}
	return false
}

func dartEncodeValueExpr(s *schema, expr string, nullable bool, depth int) string {
	if s.Ref != "" {
		if nullable {
			return expr + "?.toJson()"
		}
		return expr + ".toJson()"
	}
	if s.Type == "array" && s.Items != nil && dartNeedsItemToJson(s.Items) {
		elemVar := "e"
		if depth > 0 {
			elemVar = fmt.Sprintf("e%d", depth)
		}
		inner := dartEncodeValueExpr(s.Items, elemVar, s.Items.Nullable, depth+1)
		if nullable {
			return fmt.Sprintf("%s?.map((%s) => %s).toList()", expr, elemVar, inner)
		}
		return fmt.Sprintf("%s.map((%s) => %s).toList()", expr, elemVar, inner)
	}
	return expr
}

func dartToJSONExpr(p propSpec) string {
	nullable := !p.Required || p.Schema.Nullable
	return dartEncodeValueExpr(p.Schema, p.DartName, nullable, 0)
}

func writeDartDataClass(buf *bytes.Buffer, className string, s *schema) error {
	props := sortedProps(s)
	fmt.Fprintf(buf, "class %s {\n", className)
	fmt.Fprintf(buf, "  const %s({\n", className)
	for _, p := range props {
		req := ""
		if p.Required && !p.Schema.Nullable {
			req = "required "
		}
		fmt.Fprintf(buf, "    %sthis.%s,\n", req, p.DartName)
	}
	buf.WriteString("  });\n\n")

	for _, p := range props {
		fmt.Fprintf(buf, "  final %s %s;\n", dartTypeFor(p.Schema, p.Required), p.DartName)
	}
	buf.WriteString("\n")

	fmt.Fprintf(buf, "  factory %s.fromJson(Map<String, dynamic> json) => %s(\n", className, className)
	for _, p := range props {
		expr, err := dartFromJSONExpr(p)
		if err != nil {
			return fmt.Errorf("%s.%s: %w", className, p.JSONName, err)
		}
		fmt.Fprintf(buf, "        %s: %s,\n", p.DartName, expr)
	}
	buf.WriteString("      );\n\n")

	buf.WriteString("  Map<String, Object?> toJson() => <String, Object?>{\n")
	for _, p := range props {
		valExpr := dartToJSONExpr(p)
		if !p.Required {
			fmt.Fprintf(buf, "        if (%s != null) '%s': %s,\n", p.DartName, p.JSONName, valExpr)
		} else {
			fmt.Fprintf(buf, "        '%s': %s,\n", p.JSONName, valExpr)
		}
	}
	buf.WriteString("      };\n")
	buf.WriteString("}\n\n")
	return nil
}

func generateDart(specPath string, helpers []helperSchemaSpec, events []eventSpec) ([]byte, error) {
	var buf bytes.Buffer
	fmt.Fprintf(&buf, "// Code generated by scripts/events/gen.go from %s. DO NOT EDIT.\n", filepath.ToSlash(specPath))
	buf.WriteString("// ignore_for_file: unused_element\n\n")
	buf.WriteString(`/// Thrown when decoding an event whose ` + "`type`" + ` is not in [hugoEventTypes].
class UnknownEventException implements Exception {
  const UnknownEventException(this.eventType);

  final String eventType;

  @override
  String toString() => 'UnknownEventException: unknown event type "$eventType"';
}

/// Sorted list of all registered HUGO AsyncAPI event types.
const List<String> hugoEventTypes = <String>[
`)
	for _, ev := range events {
		fmt.Fprintf(&buf, "  '%s',\n", ev.EventType)
	}
	buf.WriteString("];\n\n")

	buf.WriteString("const Set<String> _hugoEventTypeSet = <String>{\n")
	for _, ev := range events {
		fmt.Fprintf(&buf, "  '%s',\n", ev.EventType)
	}
	buf.WriteString("};\n\n")

	buf.WriteString(`/// Sealed base class for all generated HUGO AsyncAPI events.
sealed class HugoEvent {
  const HugoEvent({
    required this.accountId,
    required this.deviceId,
    required this.seq,
    required this.fence,
    required this.at,
    this.botId,
    this.conversationId,
    this.runId,
  });

  String get type;
  final String accountId;
  final String deviceId;
  final int seq;
  final int fence;
  final DateTime at;
  final String? botId;
  final String? conversationId;
  final String? runId;

  Map<String, Object?> dataToJson();

  Map<String, Object?> toJson() => <String, Object?>{
        'type': type,
        'account_id': accountId,
        'device_id': deviceId,
        'seq': seq,
        'fence': fence,
        'at': at.toUtc().toIso8601String(),
        if (botId != null) 'bot_id': botId,
        if (conversationId != null) 'conversation_id': conversationId,
        if (runId != null) 'run_id': runId,
        'data': dataToJson(),
      };

  static HugoEvent fromJson(Map<String, dynamic> json) {
    final rawType = json['type'];
    if (rawType is! String || rawType.isEmpty) {
      throw const UnknownEventException('');
    }
    if (!_hugoEventTypeSet.contains(rawType)) {
      throw UnknownEventException(rawType);
    }
    final accountId = _reqString(json, 'account_id');
    final deviceId = _reqString(json, 'device_id');
    final seq = _reqInt(json, 'seq');
    final fence = _reqInt(json, 'fence');
    final at = DateTime.parse(_reqString(json, 'at')).toUtc();
    final botId = _optString(json, 'bot_id');
    final conversationId = _optString(json, 'conversation_id');
    final runId = _optString(json, 'run_id');
    final rawData = _reqMap(json, 'data');

    switch (rawType) {
`)
	for _, ev := range events {
		fmt.Fprintf(&buf, "      case '%s':\n", ev.EventType)
		fmt.Fprintf(&buf, "        return %s(\n", ev.DartEvt)
		buf.WriteString("          accountId: accountId,\n")
		buf.WriteString("          deviceId: deviceId,\n")
		buf.WriteString("          seq: seq,\n")
		buf.WriteString("          fence: fence,\n")
		buf.WriteString("          at: at,\n")
		buf.WriteString("          botId: botId,\n")
		buf.WriteString("          conversationId: conversationId,\n")
		buf.WriteString("          runId: runId,\n")
		fmt.Fprintf(&buf, "          data: %s.fromJson(rawData),\n", ev.DartData)
		buf.WriteString("        );\n")
	}
	buf.WriteString(`      default:
        throw UnknownEventException(rawType);
    }
  }
}

`)

	for _, h := range helpers {
		if err := writeDartDataClass(&buf, h.Name, h.Schema); err != nil {
			return nil, err
		}
	}

	for _, ev := range events {
		if err := writeDartDataClass(&buf, ev.DartData, ev.Schema); err != nil {
			return nil, err
		}
		fmt.Fprintf(&buf, "final class %s extends HugoEvent {\n", ev.DartEvt)
		fmt.Fprintf(&buf, "  const %s({\n", ev.DartEvt)
		buf.WriteString(`    required super.accountId,
    required super.deviceId,
    required super.seq,
    required super.fence,
    required super.at,
    super.botId,
    super.conversationId,
    super.runId,
    required this.data,
  });

`)
		fmt.Fprintf(&buf, "  static const String eventType = '%s';\n\n", ev.EventType)
		buf.WriteString("  @override\n")
		buf.WriteString("  String get type => eventType;\n\n")
		fmt.Fprintf(&buf, "  final %s data;\n\n", ev.DartData)
		buf.WriteString("  @override\n")
		buf.WriteString("  Map<String, Object?> dataToJson() => data.toJson();\n")
		buf.WriteString("}\n\n")
	}

	buf.WriteString(`String _asString(Object? v, String context) {
  if (v is String) return v;
  throw FormatException('Expected string for "$context"');
}

String _reqString(Map<String, dynamic> json, String key) {
  return _asString(json[key], key);
}

String? _optString(Map<String, dynamic> json, String key) {
  final v = json[key];
  if (v == null) return null;
  return _asString(v, key);
}

int _asInt(Object? v, String context) {
  if (v is int) return v;
  if (v is num && v.isFinite && v.truncateToDouble() == v) return v.toInt();
  throw FormatException('Expected int for "$context"');
}

int _reqInt(Map<String, dynamic> json, String key) {
  return _asInt(json[key], key);
}

int? _optInt(Map<String, dynamic> json, String key) {
  final v = json[key];
  if (v == null) return null;
  return _asInt(v, key);
}

double _asDouble(Object? v, String context) {
  if (v is num && v.isFinite) return v.toDouble();
  throw FormatException('Expected double for "$context"');
}

double _reqDouble(Map<String, dynamic> json, String key) {
  return _asDouble(json[key], key);
}

double? _optDouble(Map<String, dynamic> json, String key) {
  final v = json[key];
  if (v == null) return null;
  return _asDouble(v, key);
}

bool _asBool(Object? v, String context) {
  if (v is bool) return v;
  throw FormatException('Expected bool for "$context"');
}

bool _reqBool(Map<String, dynamic> json, String key) {
  return _asBool(json[key], key);
}

bool? _optBool(Map<String, dynamic> json, String key) {
  final v = json[key];
  if (v == null) return null;
  return _asBool(v, key);
}

Map<String, dynamic> _asStringKeyMap(Object? v, String context) {
  if (v is! Map) {
    throw FormatException('Expected object for "$context"');
  }
  final out = <String, dynamic>{};
  for (final entry in v.entries) {
    if (entry.key is! String) {
      throw FormatException('Expected string key in object "$context"');
    }
    out[entry.key as String] = entry.value;
  }
  return out;
}

Map<String, String> _asStringMap(Object? v, String context) {
  final m = _asStringKeyMap(v, context);
  return m.map((k, val) {
    if (val is! String) {
      throw FormatException('Expected string value for "$context.$k"');
    }
    return MapEntry(k, val);
  });
}

Map<String, dynamic> _reqMap(Map<String, dynamic> json, String key) {
  return _asStringKeyMap(json[key], key);
}

Map<String, Object?> _reqObjMap(Map<String, dynamic> json, String key) {
  return Map<String, Object?>.from(_reqMap(json, key));
}

Map<String, Object?>? _optObjMap(Map<String, dynamic> json, String key) {
  final v = json[key];
  if (v == null) return null;
  return Map<String, Object?>.from(_reqMap(json, key));
}

Map<String, String> _reqStringMap(Map<String, dynamic> json, String key) {
  return _asStringMap(json[key], key);
}

Map<String, String>? _optStringMap(Map<String, dynamic> json, String key) {
  final v = json[key];
  if (v == null) return null;
  return _asStringMap(v, key);
}

List<Object?> _asList(Object? v, String context) {
  if (v is! List) {
    throw FormatException('Expected list for "$context"');
  }
  return List<Object?>.from(v);
}

List<T> _asMappedList<T>(
  Object? v,
  String context,
  T Function(Object?) decodeItem,
) {
  if (v is! List) {
    throw FormatException('Expected list for "$context"');
  }
  return v.map<T>(decodeItem).toList();
}

List<T> _reqMappedList<T>(
  Map<String, dynamic> json,
  String key,
  T Function(Object?) decodeItem,
) {
  return _asMappedList<T>(json[key], key, decodeItem);
}

List<T>? _optMappedList<T>(
  Map<String, dynamic> json,
  String key,
  T Function(Object?) decodeItem,
) {
  final v = json[key];
  if (v == null) return null;
  return _asMappedList<T>(v, key, decodeItem);
}

List<Object?> _reqList(Map<String, dynamic> json, String key) {
  return _asList(json[key], key);
}

List<Object?>? _optList(Map<String, dynamic> json, String key) {
  final v = json[key];
  if (v == null) return null;
  return _asList(v, key);
}

List<String> _reqStringList(Map<String, dynamic> json, String key) {
  return _asMappedList<String>(json[key], key, (e) => _asString(e, '$key[]'));
}

List<String>? _optStringList(Map<String, dynamic> json, String key) {
  final v = json[key];
  if (v == null) return null;
  return _reqStringList(json, key);
}

List<int> _reqIntList(Map<String, dynamic> json, String key) {
  return _asMappedList<int>(json[key], key, (e) => _asInt(e, '$key[]'));
}

List<int>? _optIntList(Map<String, dynamic> json, String key) {
  final v = json[key];
  if (v == null) return null;
  return _reqIntList(json, key);
}

List<double> _reqDoubleList(Map<String, dynamic> json, String key) {
  return _asMappedList<double>(json[key], key, (e) => _asDouble(e, '$key[]'));
}

List<double>? _optDoubleList(Map<String, dynamic> json, String key) {
  final v = json[key];
  if (v == null) return null;
  return _reqDoubleList(json, key);
}

List<bool> _reqBoolList(Map<String, dynamic> json, String key) {
  return _asMappedList<bool>(json[key], key, (e) => _asBool(e, '$key[]'));
}

List<bool>? _optBoolList(Map<String, dynamic> json, String key) {
  final v = json[key];
  if (v == null) return null;
  return _reqBoolList(json, key);
}

List<Map<String, Object?>> _reqObjMapList(Map<String, dynamic> json, String key) {
  return _asMappedList<Map<String, Object?>>(
    json[key],
    key,
    (e) => Map<String, Object?>.from(_asStringKeyMap(e, '$key[]')),
  );
}

List<Map<String, Object?>>? _optObjMapList(Map<String, dynamic> json, String key) {
  final v = json[key];
  if (v == null) return null;
  return _reqObjMapList(json, key);
}

List<Map<String, String>> _reqStringMapList(Map<String, dynamic> json, String key) {
  return _asMappedList<Map<String, String>>(
    json[key],
    key,
    (e) => _asStringMap(e, '$key[]'),
  );
}

List<Map<String, String>>? _optStringMapList(Map<String, dynamic> json, String key) {
  final v = json[key];
  if (v == null) return null;
  return _reqStringMapList(json, key);
}

List<T> _reqObjList<T>(
  Map<String, dynamic> json,
  String key,
  T Function(Map<String, dynamic>) fromJson,
) {
  return _asMappedList<T>(
    json[key],
    key,
    (e) => fromJson(_asStringKeyMap(e, '$key[]')),
  );
}

List<T>? _optObjList<T>(
  Map<String, dynamic> json,
  String key,
  T Function(Map<String, dynamic>) fromJson,
) {
  final v = json[key];
  if (v == null) return null;
  return _reqObjList(json, key, fromJson);
}
`)

	return buf.Bytes(), nil
}

func singleLine(s string) string {
	return strings.Join(strings.Fields(s), " ")
}

func writeFile(path string, content []byte) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return fmt.Errorf("mkdir %s: %w", filepath.Dir(path), err)
	}
	if err := os.WriteFile(path, content, 0o644); err != nil {
		return fmt.Errorf("write %s: %w", path, err)
	}
	return nil
}
