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
	helpers := collectHelperSchemas(&doc, payloadSchemas)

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
		src := generateDart(specPath, helpers, events)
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
		s := doc.Components.Schemas[schemaName]
		if s == nil {
			return nil, nil, fmt.Errorf("message %q (%s) references unknown schema %q", key, msg.Name, schemaName)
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

func collectHelperSchemas(doc *asyncAPIDoc, payloadSchemas map[string]bool) []helperSchemaSpec {
	var helpers []helperSchemaSpec
	for name, s := range doc.Components.Schemas {
		if name == "EventEnvelope" || payloadSchemas[name] || s == nil {
			continue
		}
		helpers = append(helpers, helperSchemaSpec{Name: name, Schema: s})
	}
	sort.Slice(helpers, func(i, j int) bool {
		return helpers[i].Name < helpers[j].Name
	})
	return helpers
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

func dartFromJSONExpr(p propSpec) string {
	key := fmt.Sprintf("'%s'", p.JSONName)
	s := p.Schema
	nullable := !p.Required || s.Nullable

	if s.Ref != "" {
		name, _ := resolveLocalRef(s.Ref)
		if nullable {
			return fmt.Sprintf("json[%s] == null ? null : %s.fromJson(_reqMap(json, %s))", key, name, key)
		}
		return fmt.Sprintf("%s.fromJson(_reqMap(json, %s))", name, key)
	}

	switch s.Type {
	case "string":
		if nullable {
			return fmt.Sprintf("_optString(json, %s)", key)
		}
		return fmt.Sprintf("_reqString(json, %s)", key)
	case "integer":
		if nullable {
			return fmt.Sprintf("_optInt(json, %s)", key)
		}
		return fmt.Sprintf("_reqInt(json, %s)", key)
	case "number":
		if nullable {
			return fmt.Sprintf("_optDouble(json, %s)", key)
		}
		return fmt.Sprintf("_reqDouble(json, %s)", key)
	case "boolean":
		if nullable {
			return fmt.Sprintf("_optBool(json, %s)", key)
		}
		return fmt.Sprintf("_reqBool(json, %s)", key)
	case "array":
		if s.Items != nil && s.Items.Ref != "" {
			refName, _ := resolveLocalRef(s.Items.Ref)
			if nullable {
				return fmt.Sprintf("_optObjList(json, %s, %s.fromJson)", key, refName)
			}
			return fmt.Sprintf("_reqObjList(json, %s, %s.fromJson)", key, refName)
		}
		if s.Items != nil && !s.Items.Nullable {
			switch s.Items.Type {
			case "string":
				if nullable {
					return fmt.Sprintf("_optStringList(json, %s)", key)
				}
				return fmt.Sprintf("_reqStringList(json, %s)", key)
			case "integer":
				if nullable {
					return fmt.Sprintf("_optIntList(json, %s)", key)
				}
				return fmt.Sprintf("_reqIntList(json, %s)", key)
			case "number":
				if nullable {
					return fmt.Sprintf("_optDoubleList(json, %s)", key)
				}
				return fmt.Sprintf("_reqDoubleList(json, %s)", key)
			case "boolean":
				if nullable {
					return fmt.Sprintf("_optBoolList(json, %s)", key)
				}
				return fmt.Sprintf("_reqBoolList(json, %s)", key)
			case "object":
				if apType, ok := additionalPropsType(s.Items); ok && apType == "string" {
					if nullable {
						return fmt.Sprintf("_optStringMapList(json, %s)", key)
					}
					return fmt.Sprintf("_reqStringMapList(json, %s)", key)
				}
				if nullable {
					return fmt.Sprintf("_optObjMapList(json, %s)", key)
				}
				return fmt.Sprintf("_reqObjMapList(json, %s)", key)
			}
		}
		if nullable {
			return fmt.Sprintf("_optList(json, %s)", key)
		}
		return fmt.Sprintf("_reqList(json, %s)", key)
	case "object":
		if apType, ok := additionalPropsType(s); ok && apType == "string" {
			if nullable {
				return fmt.Sprintf("_optStringMap(json, %s)", key)
			}
			return fmt.Sprintf("_reqStringMap(json, %s)", key)
		}
		if nullable {
			return fmt.Sprintf("_optObjMap(json, %s)", key)
		}
		return fmt.Sprintf("_reqObjMap(json, %s)", key)
	default:
		return fmt.Sprintf("json[%s]", key)
	}
}

func dartToJSONExpr(p propSpec) string {
	s := p.Schema
	nullable := !p.Required || s.Nullable
	if s.Ref != "" {
		if nullable {
			return p.DartName + "?.toJson()"
		}
		return p.DartName + ".toJson()"
	}
	if s.Type == "array" && s.Items != nil && s.Items.Ref != "" {
		if nullable {
			return p.DartName + "?.map((e) => e.toJson()).toList()"
		}
		return p.DartName + ".map((e) => e.toJson()).toList()"
	}
	return p.DartName
}

func writeDartDataClass(buf *bytes.Buffer, className string, s *schema) {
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
		fmt.Fprintf(buf, "        %s: %s,\n", p.DartName, dartFromJSONExpr(p))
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
}

func generateDart(specPath string, helpers []helperSchemaSpec, events []eventSpec) []byte {
	var buf bytes.Buffer
	fmt.Fprintf(&buf, "// Code generated by scripts/events/gen.go from %s. DO NOT EDIT.\n\n", filepath.ToSlash(specPath))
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
		writeDartDataClass(&buf, h.Name, h.Schema)
	}

	for _, ev := range events {
		writeDartDataClass(&buf, ev.DartData, ev.Schema)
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

	buf.WriteString(`String _reqString(Map<String, dynamic> json, String key) {
  final v = json[key];
  if (v is String) return v;
  throw FormatException('Expected string for "$key"');
}

String? _optString(Map<String, dynamic> json, String key) {
  final v = json[key];
  if (v == null) return null;
  if (v is String) return v;
  throw FormatException('Expected nullable string for "$key"');
}

int _reqInt(Map<String, dynamic> json, String key) {
  final v = json[key];
  if (v is int) return v;
  if (v is num && v.isFinite && v.truncateToDouble() == v) return v.toInt();
  throw FormatException('Expected int for "$key"');
}

int? _optInt(Map<String, dynamic> json, String key) {
  final v = json[key];
  if (v == null) return null;
  if (v is int) return v;
  if (v is num && v.isFinite && v.truncateToDouble() == v) return v.toInt();
  throw FormatException('Expected nullable int for "$key"');
}

double _reqDouble(Map<String, dynamic> json, String key) {
  final v = json[key];
  if (v is num && v.isFinite) return v.toDouble();
  throw FormatException('Expected double for "$key"');
}

double? _optDouble(Map<String, dynamic> json, String key) {
  final v = json[key];
  if (v == null) return null;
  if (v is num && v.isFinite) return v.toDouble();
  throw FormatException('Expected nullable double for "$key"');
}

bool _reqBool(Map<String, dynamic> json, String key) {
  final v = json[key];
  if (v is bool) return v;
  throw FormatException('Expected bool for "$key"');
}

bool? _optBool(Map<String, dynamic> json, String key) {
  final v = json[key];
  if (v == null) return null;
  if (v is bool) return v;
  throw FormatException('Expected nullable bool for "$key"');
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
  final m = _reqMap(json, key);
  return m.map((k, v) {
    if (v is! String) {
      throw FormatException('Expected string value for "$key.$k"');
    }
    return MapEntry(k, v);
  });
}

Map<String, String>? _optStringMap(Map<String, dynamic> json, String key) {
  final v = json[key];
  if (v == null) return null;
  return _reqStringMap(json, key);
}

List<Object?> _reqList(Map<String, dynamic> json, String key) {
  final v = json[key];
  if (v is! List) {
    throw FormatException('Expected list for "$key"');
  }
  return List<Object?>.from(v);
}

List<Object?>? _optList(Map<String, dynamic> json, String key) {
  final v = json[key];
  if (v == null) return null;
  return _reqList(json, key);
}

List<String> _reqStringList(Map<String, dynamic> json, String key) {
  final v = json[key];
  if (v is! List) {
    throw FormatException('Expected string list for "$key"');
  }
  return v.map((e) {
    if (e is! String) {
      throw FormatException('Expected string item in "$key"');
    }
    return e;
  }).toList();
}

List<String>? _optStringList(Map<String, dynamic> json, String key) {
  final v = json[key];
  if (v == null) return null;
  return _reqStringList(json, key);
}

List<int> _reqIntList(Map<String, dynamic> json, String key) {
  final v = json[key];
  if (v is! List) {
    throw FormatException('Expected int list for "$key"');
  }
  return v.map((e) {
    if (e is int) return e;
    if (e is num && e.isFinite && e.truncateToDouble() == e) return e.toInt();
    throw FormatException('Expected int item in "$key"');
  }).toList();
}

List<int>? _optIntList(Map<String, dynamic> json, String key) {
  final v = json[key];
  if (v == null) return null;
  return _reqIntList(json, key);
}

List<double> _reqDoubleList(Map<String, dynamic> json, String key) {
  final v = json[key];
  if (v is! List) {
    throw FormatException('Expected double list for "$key"');
  }
  return v.map((e) {
    if (e is num && e.isFinite) return e.toDouble();
    throw FormatException('Expected double item in "$key"');
  }).toList();
}

List<double>? _optDoubleList(Map<String, dynamic> json, String key) {
  final v = json[key];
  if (v == null) return null;
  return _reqDoubleList(json, key);
}

List<bool> _reqBoolList(Map<String, dynamic> json, String key) {
  final v = json[key];
  if (v is! List) {
    throw FormatException('Expected bool list for "$key"');
  }
  return v.map((e) {
    if (e is! bool) {
      throw FormatException('Expected bool item in "$key"');
    }
    return e;
  }).toList();
}

List<bool>? _optBoolList(Map<String, dynamic> json, String key) {
  final v = json[key];
  if (v == null) return null;
  return _reqBoolList(json, key);
}

List<Map<String, Object?>> _reqObjMapList(Map<String, dynamic> json, String key) {
  final v = json[key];
  if (v is! List) {
    throw FormatException('Expected object list for "$key"');
  }
  return v.map((e) => Map<String, Object?>.from(_asStringKeyMap(e, '$key[]'))).toList();
}

List<Map<String, Object?>>? _optObjMapList(Map<String, dynamic> json, String key) {
  final v = json[key];
  if (v == null) return null;
  return _reqObjMapList(json, key);
}

List<Map<String, String>> _reqStringMapList(Map<String, dynamic> json, String key) {
  final v = json[key];
  if (v is! List) {
    throw FormatException('Expected string-map list for "$key"');
  }
  return v.map((e) {
    final m = _asStringKeyMap(e, '$key[]');
    return m.map((k, val) {
      if (val is! String) {
        throw FormatException('Expected string value for "$key[].$k"');
      }
      return MapEntry(k, val);
    });
  }).toList();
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
  final v = json[key];
  if (v is! List) {
    throw FormatException('Expected list for "$key"');
  }
  return v.map((e) => fromJson(_asStringKeyMap(e, '$key[]'))).toList();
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

	return buf.Bytes()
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
