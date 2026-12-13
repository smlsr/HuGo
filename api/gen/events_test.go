package gen_test

import (
	"bytes"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/hugo-ai/hugo/api/gen"
	"github.com/hugo-ai/hugo/pkg/ports"
	"go.yaml.in/yaml/v4"
)

type asyncAPITestDoc struct {
	AsyncAPI   string `yaml:"asyncapi"`
	Components struct {
		Schemas  map[string]map[string]any `yaml:"schemas"`
		Messages map[string]struct {
			Name    string `yaml:"name"`
			Summary string `yaml:"summary"`
			Payload struct {
				Ref string `yaml:"$ref"`
			} `yaml:"payload"`
			Examples []struct {
				Name    string         `yaml:"name"`
				Summary string         `yaml:"summary"`
				Payload map[string]any `yaml:"payload"`
			} `yaml:"examples"`
		} `yaml:"messages"`
	} `yaml:"components"`
}

func loadAsyncAPIDoc(t *testing.T) asyncAPITestDoc {
	t.Helper()
	specPath := filepath.Join(repoRoot(t), "api", "asyncapi", "events.v1.yaml")
	raw, err := os.ReadFile(specPath)
	if err != nil {
		t.Fatalf("read %s: %v", specPath, err)
	}
	var doc asyncAPITestDoc
	if err := yaml.Unmarshal(raw, &doc); err != nil {
		t.Fatalf("parse %s: %v", specPath, err)
	}
	return doc
}

func parseEventsFromSpecMarkdown(t *testing.T) []string {
	t.Helper()
	mdPath := filepath.Join(repoRoot(t), "docs", "spec", "EVENTS.md")
	raw, err := os.ReadFile(mdPath)
	if err != nil {
		t.Fatalf("read %s: %v", mdPath, err)
	}
	re := regexp.MustCompile("`([a-z][a-z0-9_]*\\.[a-z0-9_.-]+)`")
	seen := make(map[string]bool)
	for _, line := range strings.Split(string(raw), "\n") {
		trimmed := strings.TrimSpace(line)
		if !strings.HasPrefix(trimmed, "|") {
			continue
		}
		cols := strings.Split(trimmed, "|")
		if len(cols) < 3 {
			continue
		}
		firstCol := strings.TrimSpace(cols[1])
		if firstCol == "" || firstCol == "Event" || strings.HasPrefix(firstCol, "---") {
			continue
		}
		for _, m := range re.FindAllStringSubmatch(firstCol, -1) {
			seen[m[1]] = true
		}
	}
	out := make([]string, 0, len(seen))
	for k := range seen {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

func canonicalizeJSON(t *testing.T, raw []byte) any {
	t.Helper()
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()
	var v any
	if err := dec.Decode(&v); err != nil {
		t.Fatalf("decode canonical json: %v\n%s", err, string(raw))
	}
	return v
}

// AC-1: Given the AsyncAPI document, when `make gen` runs, then one Go struct
// per event exists and round-trips its example.
func TestAC1_AsyncAPIEventsGenerateAndRoundTripAllExamples(t *testing.T) {
	doc := loadAsyncAPIDoc(t)
	if !strings.HasPrefix(doc.AsyncAPI, "3.") {
		t.Fatalf("expected AsyncAPI 3.x document, got %q", doc.AsyncAPI)
	}

	specEvents := parseEventsFromSpecMarkdown(t)
	if len(specEvents) == 0 {
		t.Fatal("failed to parse any events from docs/spec/EVENTS.md")
	}

	gotTypes := gen.EventTypes()
	if !reflect.DeepEqual(gotTypes, specEvents) {
		t.Fatalf("registered event types mismatch docs/spec/EVENTS.md:\ngot (%d):  %v\nwant (%d): %v",
			len(gotTypes), gotTypes, len(specEvents), specEvents)
	}

	msgByType := make(map[string]string, len(doc.Components.Messages))
	examplesByType := make(map[string][]map[string]any, len(doc.Components.Messages))
	for key, msg := range doc.Components.Messages {
		if msg.Name == "" {
			t.Fatalf("message %q has empty name", key)
		}
		if prev, dup := msgByType[msg.Name]; dup {
			t.Fatalf("duplicate message type %q in %q and %q", msg.Name, prev, key)
		}
		msgByType[msg.Name] = key
		if len(msg.Examples) == 0 {
			t.Fatalf("message %q (%s) must have at least one example", key, msg.Name)
		}
		for _, ex := range msg.Examples {
			examplesByType[msg.Name] = append(examplesByType[msg.Name], ex.Payload)
		}
	}

	if len(msgByType) != len(gotTypes) {
		t.Fatalf("AsyncAPI message count = %d, registered Go structs = %d", len(msgByType), len(gotTypes))
	}

	seenStructTypes := make(map[reflect.Type]string, len(gotTypes))
	fixedAt := time.Date(2026, 12, 10, 15, 0, 0, 0, time.UTC)

	for i, evType := range gotTypes {
		if !gen.IsKnownEventType(evType) {
			t.Errorf("IsKnownEventType(%q) = false, want true", evType)
		}

		zeroEv, err := gen.NewEvent(evType)
		if err != nil {
			t.Fatalf("NewEvent(%q) failed: %v", evType, err)
		}
		if zeroEv.Type() != evType {
			t.Fatalf("NewEvent(%q).Type() = %q, want %q", evType, zeroEv.Type(), evType)
		}

		rv := reflect.TypeOf(zeroEv)
		if rv.Kind() != reflect.Ptr || rv.Elem().Kind() != reflect.Struct {
			t.Fatalf("event %q expected pointer to struct, got %v", evType, rv)
		}
		if prev, dup := seenStructTypes[rv.Elem()]; dup {
			t.Fatalf("event %q shares Go struct %v with %q; expected one Go struct per event", evType, rv.Elem(), prev)
		}
		seenStructTypes[rv.Elem()] = evType

		examples := examplesByType[evType]
		if len(examples) == 0 {
			t.Fatalf("no AsyncAPI examples found for event %q", evType)
		}

		for exIdx, exPayload := range examples {
			rawEx, err := json.Marshal(exPayload)
			if err != nil {
				t.Fatalf("marshal example[%d] for %q: %v", exIdx, evType, err)
			}

			// 1. Round-trip payload directly via DecodeEventData.
			decoded, err := gen.DecodeEventData(evType, rawEx)
			if err != nil {
				t.Fatalf("DecodeEventData(%q) example[%d] failed: %v", evType, exIdx, err)
			}
			if decoded.Type() != evType {
				t.Fatalf("decoded %q Type() = %q", evType, decoded.Type())
			}

			reEncoded, err := json.Marshal(decoded)
			if err != nil {
				t.Fatalf("re-marshal decoded %q: %v", evType, err)
			}
			wantJSON := canonicalizeJSON(t, rawEx)
			gotJSON := canonicalizeJSON(t, reEncoded)
			if !reflect.DeepEqual(gotJSON, wantJSON) {
				t.Errorf("event %q example[%d] JSON round-trip mismatch:\ngot:  %s\nwant: %s",
					evType, exIdx, string(reEncoded), string(rawEx))
			}

			reDecoded, err := gen.DecodeEventData(evType, reEncoded)
			if err != nil {
				t.Fatalf("re-decode %q: %v", evType, err)
			}
			if !reflect.DeepEqual(reDecoded, decoded) {
				t.Errorf("event %q example[%d] Go struct round-trip mismatch:\ngot:  %#v\nwant: %#v",
					evType, exIdx, reDecoded, decoded)
			}

			// 2. Round-trip full EventEnvelope via EncodeEventEnvelope -> DecodeEventEnvelope.
			envIn := gen.EventEnvelope{
				AccountID:      "01J000000000000000000000AA",
				DeviceID:       "01J000000000000000000000BB",
				Seq:            int64(i + 1),
				Fence:          4,
				At:             fixedAt,
				BotID:          "01J000000000000000000000CC",
				ConversationID: "01J000000000000000000000DD",
				RunID:          "01J000000000000000000000EE",
			}
			wire, err := gen.EncodeEventEnvelope(envIn, decoded)
			if err != nil {
				t.Fatalf("EncodeEventEnvelope(%q) failed: %v", evType, err)
			}

			envOut, evOut, err := gen.DecodeEventEnvelope(wire)
			if err != nil {
				t.Fatalf("DecodeEventEnvelope(%q) failed: %v", evType, err)
			}
			if envOut.Type != evType || envOut.AccountID != envIn.AccountID || envOut.DeviceID != envIn.DeviceID ||
				envOut.Seq != envIn.Seq || envOut.Fence != envIn.Fence || !envOut.At.Equal(envIn.At) ||
				envOut.BotID != envIn.BotID || envOut.ConversationID != envIn.ConversationID || envOut.RunID != envIn.RunID {
				t.Errorf("envelope metadata mismatch for %q:\ngot:  %+v\nwant: %+v", evType, envOut, envIn)
			}
			if !reflect.DeepEqual(evOut, decoded) {
				t.Errorf("envelope payload mismatch for %q:\ngot:  %#v\nwant: %#v", evType, evOut, decoded)
			}

			fromMethod, err := envOut.DecodeData()
			if err != nil {
				t.Fatalf("EventEnvelope.DecodeData(%q) failed: %v", evType, err)
			}
			if !reflect.DeepEqual(fromMethod, decoded) {
				t.Errorf("EventEnvelope.DecodeData(%q) mismatch", evType)
			}
		}
	}
}

type unregisteredEvent struct{}

func (unregisteredEvent) Type() string { return "custom.unregistered" }

// AC-2: Given an event whose type is not in the registry, when decoded, then
// the decoder returns ErrUnknownEvent.
func TestAC2_UnknownEventTypeReturnsErrUnknownEvent(t *testing.T) {
	unknownTypes := []string{
		"bogus.unknown",
		"",
		"message.created.v2",
		"MESSAGE.CREATED",
		"run.unknown",
	}

	for _, badType := range unknownTypes {
		if gen.IsKnownEventType(badType) {
			t.Errorf("IsKnownEventType(%q) = true, want false", badType)
		}

		if _, err := gen.NewEvent(badType); !errors.Is(err, gen.ErrUnknownEvent) {
			t.Errorf("NewEvent(%q) err = %v, want errors.Is(_, ErrUnknownEvent)", badType, err)
		}

		if _, err := gen.DecodeEventData(badType, []byte(`{"id":"1"}`)); !errors.Is(err, gen.ErrUnknownEvent) {
			t.Errorf("DecodeEventData(%q) err = %v, want errors.Is(_, ErrUnknownEvent)", badType, err)
		}

		env := gen.EventEnvelope{
			Type:      badType,
			AccountID: "01J000000000000000000000AA",
			DeviceID:  "01J000000000000000000000BB",
			Seq:       1,
			Fence:     1,
			At:        time.Date(2026, 12, 10, 15, 0, 0, 0, time.UTC),
			Data:      json.RawMessage(`{"id":"1"}`),
		}
		if _, err := env.DecodeData(); !errors.Is(err, gen.ErrUnknownEvent) {
			t.Errorf("EventEnvelope.DecodeData(%q) err = %v, want errors.Is(_, ErrUnknownEvent)", badType, err)
		}

		wire, err := json.Marshal(env)
		if err != nil {
			t.Fatalf("marshal unknown envelope %q: %v", badType, err)
		}
		if _, _, err := gen.DecodeEventEnvelope(wire); !errors.Is(err, gen.ErrUnknownEvent) {
			t.Errorf("DecodeEventEnvelope(%q) err = %v, want errors.Is(_, ErrUnknownEvent)", badType, err)
		}
	}

	if _, err := gen.EncodeEventEnvelope(gen.EventEnvelope{}, unregisteredEvent{}); !errors.Is(err, gen.ErrUnknownEvent) {
		t.Errorf("EncodeEventEnvelope(unregisteredEvent) err = %v, want ErrUnknownEvent", err)
	}

	// Both untyped nil and typed-nil HugoEvent pointers must return an error without panicking.
	var nilMsg *gen.MessageCreatedEvent
	var nilRun *gen.RunStartedEvent
	for _, tc := range []struct {
		name string
		ev   gen.HugoEvent
	}{
		{"untyped_nil", nil},
		{"typed_nil_message_created", nilMsg},
		{"typed_nil_run_started", nilRun},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if _, err := gen.EncodeEventEnvelope(gen.EventEnvelope{}, tc.ev); err == nil {
				t.Errorf("EncodeEventEnvelope(%s) = nil error, want non-nil error", tc.name)
			}
		})
	}

	// Null or empty data payload on a known event type returns a non-nil decode error.
	for _, badRaw := range [][]byte{nil, []byte(""), []byte("   "), []byte("null")} {
		if _, err := gen.DecodeEventData(string(gen.EventTypeBotPresence), badRaw); err == nil {
			t.Errorf("DecodeEventData(bot.presence, %q) = nil error, want non-nil error", string(badRaw))
		}
	}
}

func schemaPropEnum(t *testing.T, doc asyncAPITestDoc, schemaName, propName string) []string {
	t.Helper()
	sch, ok := doc.Components.Schemas[schemaName]
	if !ok {
		t.Fatalf("schema %q not found in api/asyncapi/events.v1.yaml", schemaName)
	}
	props, ok := sch["properties"].(map[string]any)
	if !ok {
		t.Fatalf("schema %q missing properties map", schemaName)
	}
	prop, ok := props[propName].(map[string]any)
	if !ok {
		t.Fatalf("schema %q missing property %q", schemaName, propName)
	}
	rawEnum, ok := prop["enum"].([]any)
	if !ok {
		t.Fatalf("schema %q property %q missing enum list", schemaName, propName)
	}
	out := make([]string, 0, len(rawEnum))
	for _, v := range rawEnum {
		s, ok := v.(string)
		if !ok {
			t.Fatalf("schema %q.%s enum entry %v is not string", schemaName, propName, v)
		}
		out = append(out, s)
	}
	sort.Strings(out)
	return out
}

// Verify 1:1 cross-contract enum alignment between api/asyncapi/events.v1.yaml,
// pkg/ports, and docs/spec/DESIGN.md routine statuses.
func TestAC1_AsyncAPIEnumsAlignWithPorts(t *testing.T) {
	doc := loadAsyncAPIDoc(t)

	actionKinds := []string{
		string(ports.ActionKindRead),
		string(ports.ActionKindChange),
		string(ports.ActionKindSend),
		string(ports.ActionKindPublish),
		string(ports.ActionKindDelete),
		string(ports.ActionKindShare),
		string(ports.ActionKindPay),
		string(ports.ActionKindCredentialChange),
		string(ports.ActionKindAccountSetting),
		string(ports.ActionKindExec),
	}
	sort.Strings(actionKinds)

	policyOutcomes := []string{
		string(ports.PolicyOutcomeAllow),
		string(ports.PolicyOutcomeAsk),
		string(ports.PolicyOutcomeDeny),
	}
	sort.Strings(policyOutcomes)

	approvalAnswers := []string{
		string(ports.ApprovalAllowOnce),
		string(ports.ApprovalAllowConversation),
		string(ports.ApprovalAllowAlways),
		string(ports.ApprovalDeny),
	}
	sort.Strings(approvalAnswers)

	blockKinds := []string{
		string(ports.BlockKindText),
		string(ports.BlockKindThinking),
		string(ports.BlockKindImage),
		string(ports.BlockKindToolCall),
		string(ports.BlockKindToolResult),
	}
	sort.Strings(blockKinds)

	deltaKinds := []string{
		string(ports.DeltaText),
		string(ports.DeltaThinking),
		string(ports.DeltaToolCallStart),
		string(ports.DeltaToolCallArgs),
		string(ports.DeltaToolCallEnd),
		string(ports.DeltaUsage),
	}
	sort.Strings(deltaKinds)

	messageRoles := []string{
		string(ports.RoleSystem),
		string(ports.RoleUser),
		string(ports.RoleAssistant),
		string(ports.RoleTool),
	}
	sort.Strings(messageRoles)

	computerStates := []string{
		string(ports.StateCreating),
		string(ports.StateRunning),
		string(ports.StateStopped),
		string(ports.StatePaused),
		string(ports.StateGone),
		string(ports.StateError),
	}
	sort.Strings(computerStates)

	routineFiredStatuses := []string{"dispatched", "fired", "pending", "queued", "running"}
	routineFinishedStatuses := []string{"cancelled", "coalesced", "done", "failed", "no_changes", "skipped", "skipped_late"}

	checks := []struct {
		schema string
		prop   string
		want   []string
	}{
		{"ApprovalRequestedData", "kind", actionKinds},
		{"ApprovalAnsweredData", "kind", actionKinds},
		{"ToolStartedData", "kind", actionKinds},
		{"ToolFinishedData", "kind", actionKinds},
		{"ToolStartedData", "decision", policyOutcomes},
		{"ToolFinishedData", "decision", policyOutcomes},
		{"ApprovalAnsweredData", "answer", approvalAnswers},
		{"EventMessageBlock", "kind", blockKinds},
		{"RunDeltaData", "kind", deltaKinds},
		{"MessageCreatedData", "role", messageRoles},
		{"ComputerStateData", "state", computerStates},
		{"ComputerStateData", "previous_state", computerStates},
		{"RoutineFiredData", "status", routineFiredStatuses},
		{"RoutineRunFinishedData", "status", routineFinishedStatuses},
	}

	for _, c := range checks {
		got := schemaPropEnum(t, doc, c.schema, c.prop)
		if !reflect.DeepEqual(got, c.want) {
			t.Errorf("%s.%s enum drift:\ngot:  %v\nwant: %v", c.schema, c.prop, got, c.want)
		}
	}

	// Verify RunDeltaEvent round-trips text, tool_call_args (without text), and usage (without text) frames.
	blockIdx := int32(1)
	costMicros := int64(14250)
	deltaCases := []struct {
		name string
		ev   *gen.RunDeltaEvent
	}{
		{
			name: "text",
			ev: &gen.RunDeltaEvent{
				RunID:  "01J00000000000000000000003",
				Status: "running",
				Kind:   string(ports.DeltaText),
				Text:   "Opening CRM",
			},
		},
		{
			name: "tool_call_args",
			ev: &gen.RunDeltaEvent{
				RunID:          "01J00000000000000000000003",
				Status:         "running",
				Kind:           string(ports.DeltaToolCallArgs),
				BlockIndex:     &blockIdx,
				ToolCallID:     "call_01",
				ToolName:       "browser_click",
				ArgumentsDelta: `{"selector":"button.export"}`,
			},
		},
		{
			name: "usage",
			ev: &gen.RunDeltaEvent{
				RunID:  "01J00000000000000000000003",
				Status: "running",
				Kind:   string(ports.DeltaUsage),
				Usage: &gen.EventRunUsage{
					Model:        "claude-sonnet-4-5",
					InputTokens:  1840,
					OutputTokens: 412,
					CostMicros:   &costMicros,
				},
			},
		},
	}
	fixedAt := time.Date(2026, 12, 10, 15, 0, 0, 0, time.UTC)
	for i, tc := range deltaCases {
		t.Run("run_delta_"+tc.name, func(t *testing.T) {
			wire, err := gen.EncodeEventEnvelope(gen.EventEnvelope{
				AccountID: "01J000000000000000000000AA",
				DeviceID:  "01J000000000000000000000BB",
				Seq:       int64(i + 1),
				Fence:     4,
				At:        fixedAt,
			}, tc.ev)
			if err != nil {
				t.Fatalf("EncodeEventEnvelope(%s): %v", tc.name, err)
			}
			_, decoded, err := gen.DecodeEventEnvelope(wire)
			if err != nil {
				t.Fatalf("DecodeEventEnvelope(%s): %v", tc.name, err)
			}
			if !reflect.DeepEqual(decoded, tc.ev) {
				t.Fatalf("RunDeltaEvent(%s) round-trip mismatch:\ngot:  %#v\nwant: %#v", tc.name, decoded, tc.ev)
			}
		})
	}
}

// AC-3: Verify deterministic event generation across Go, TypeScript, and Dart
// matches committed files byte-for-byte and passes clean-checkout checks.
func TestAC3_EventsGeneratorDeterministicAndMatchesCommittedOutputs(t *testing.T) {
	t.Parallel()
	defer acquireGenSlot()()
	root := repoRoot(t)
	tmpOut := t.TempDir()

	goTmp := filepath.Join(tmpOut, "events.gen.go")
	tsTmp := filepath.Join(tmpOut, "events.gen.ts")
	dartTmp := filepath.Join(tmpOut, "events.gen.dart")

	runCmd(t, root, "go", "run", "./scripts/events/gen.go",
		"--spec", "api/asyncapi/events.v1.yaml",
		"--go-out", goTmp,
		"--ts-out", tsTmp,
		"--dart-out", dartTmp,
	)

	pairs := []struct {
		name      string
		committed string
		generated string
	}{
		{"Go", filepath.Join(root, "api", "gen", "events.gen.go"), goTmp},
		{"TypeScript", filepath.Join(root, "packages", "api-client-ts", "src", "events.gen.ts"), tsTmp},
		{"Dart", filepath.Join(root, "packages", "hugo_api", "lib", "events.gen.dart"), dartTmp},
	}

	for _, p := range pairs {
		want, err := os.ReadFile(p.committed)
		if err != nil {
			t.Fatalf("read committed %s output %s: %v", p.name, p.committed, err)
		}
		got, err := os.ReadFile(p.generated)
		if err != nil {
			t.Fatalf("read generated %s output %s: %v", p.name, p.generated, err)
		}
		if !bytes.Equal(got, want) {
			t.Errorf("%s generated event output differs from committed %s (run 'make gen')", p.name, p.committed)
		}
	}

	// Verify TypeScript (@hugo/api-client-ts) and Dart (hugo_api) compile, analyze,
	// and pass their event tests from a clean checkout without mutating the repo tree.
	tmpRoot := stageCleanCheckout(t)
	runCmd(t, tmpRoot, "pnpm", "install", "--frozen-lockfile", "--filter", "@hugo/api-client-ts...")
	runCmd(t, tmpRoot, "pnpm", "--filter", "@hugo/api-client-ts", "typecheck")
	runCmd(t, tmpRoot, "pnpm", "--filter", "@hugo/api-client-ts", "test")

	dartDir := filepath.Join(tmpRoot, "packages", "hugo_api")
	runCmd(t, dartDir, "dart", "pub", "get", "--enforce-lockfile")
	runCmd(t, dartDir, "dart", "analyze", "--fatal-infos")
	runCmd(t, dartDir, "dart", "test", "test/events_test.dart")
}
