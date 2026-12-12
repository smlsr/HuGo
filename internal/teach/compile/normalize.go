// Package compile implements the two-pass Teach compiler (TCH-COMPILE, DESIGN §10.2):
//
//  1. Deterministic pass (normalize.go): redacts secrets/sensitive fields, merges
//     consecutive keystrokes and incremental inputs, collapses drag/pointer and
//     scroll bursts, drops no-op/focus/bounce clicks, and emits a SKL-LOADER-valid
//     replay.yaml with best-first element finders (role+name, test_id, label,
//     text, css). Recordings with zero actionable events fail closed with
//     ErrEmptyRecording ("empty_recording").
//  2. Model pass (draft.go + prompt.md): invokes the off-turn upkeep model
//     (ports.Driver, zero callable tools, untrusted-wrapped recording context,
//     optional bounded pre-action key frames) to draft SKILL.md with all seven
//     required sections (when to use, inputs, steps, how to check, what to
//     return, approval boundaries, failure handling), validates the bundle
//     through SKL-LOADER, and enforces zero secret leakage.
package compile

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/url"
	"regexp"
	"slices"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"go.yaml.in/yaml/v4"

	"github.com/hugo-ai/hugo/internal/skills/loader"
	"github.com/hugo-ai/hugo/internal/teach/recorder"
	"github.com/hugo-ai/hugo/internal/telemetry"
	"github.com/hugo-ai/hugo/pkg/ports"
)

const (
	// ReplaySchemaVersion is the emitted replay.yaml schema version.
	ReplaySchemaVersion = 1

	// DefaultDuplicateClickWindow collapses accidental bounce clicks on the same
	// target within this window when no intervening action occurred.
	DefaultDuplicateClickWindow = 400 * time.Millisecond

	// DefaultExpectWithinMS is the default timeout on navigation expectations
	// inferred between replay steps.
	DefaultExpectWithinMS = 5000

	// DefaultMaxKeyFrames caps the number of non-sensitive key frames surfaced
	// for the upkeep model pass.
	DefaultMaxKeyFrames = 4

	maxStepIDRunes             = 48
	maxFinderTextRunes         = 120
	smallPointerJitterSqPx     = 16 // <= 4px pointer down/up jitter
	minAutoRegisterSecretRunes = 4
)

// ErrEmptyRecording is returned when a teach recording contains zero actionable
// user events after normalization and redaction (TCH-COMPILE AC-2).
var ErrEmptyRecording = fmt.Errorf("%w: %s", ports.ErrInvalidInput, OutcomeEmptyRecording)

// Outcome constants emitted in CompileResult.Outcome and tch.tch_compile logs.
const (
	OutcomeCompiled       = "compiled"
	OutcomeEmptyRecording = "empty_recording"
)

// NormalizeOptions tunes the deterministic Teach compilation pass.
type NormalizeOptions struct {
	// Redactor overrides the default recorder.Redactor used for defense-in-depth scrubbing.
	Redactor *recorder.Redactor

	// Scrubber attaches an optional live ports.SecretScrubber to the Redactor.
	Scrubber ports.SecretScrubber

	// KnownSecrets registers additional raw secret strings that must be scrubbed
	// before emitting replay.yaml or cleaned events.
	KnownSecrets []string

	// StartURL optionally supplies a fallback start_url when events omit URLs.
	StartURL string

	// DuplicateClickWindow overrides DefaultDuplicateClickWindow when > 0.
	DuplicateClickWindow time.Duration

	// ExpectWithinMS overrides DefaultExpectWithinMS when > 0.
	ExpectWithinMS int

	// MaxKeyFrames overrides DefaultMaxKeyFrames when > 0.
	MaxKeyFrames int
}

// NormalizeStats reports deterministic compression and redaction counts.
type NormalizeStats struct {
	RawEvents         int `json:"raw_events"`
	CleanedEvents     int `json:"cleaned_events"`
	ReplaySteps       int `json:"replay_steps"`
	MergedKeystrokes  int `json:"merged_keystrokes"`
	CollapsedDrags    int `json:"collapsed_drags"`
	CollapsedScrolls  int `json:"collapsed_scrolls"`
	DroppedNoOpClicks int `json:"dropped_noop_clicks"`
	SensitiveRedacted int `json:"sensitive_redacted"`
	NotesCount        int `json:"notes_count"`
}

// NoteItem preserves a scrubbed narration note anchored to the nearest prior step.
type NoteItem struct {
	AfterStepID string    `json:"after_step_id,omitempty"`
	URL         string    `json:"url,omitempty"`
	Text        string    `json:"text"`
	At          time.Time `json:"at,omitempty"`
}

// KeyFrameRef references a non-sensitive pre-action screenshot selected for Pass 2.
type KeyFrameRef struct {
	StepID    string    `json:"step_id,omitempty"`
	EventKind string    `json:"event_kind"`
	Frame     string    `json:"frame"`
	At        time.Time `json:"at,omitempty"`
}

// NormalizeResult holds the deterministic outputs of Pass 1.
type NormalizeResult struct {
	StartURL          string           `json:"start_url"`
	Replay            *loader.Replay   `json:"replay"`
	ReplayYAML        string           `json:"replay_yaml"`
	CleanedEvents     []recorder.Event `json:"cleaned_events"`
	Notes             []NoteItem       `json:"notes,omitempty"`
	KeyFrames         []KeyFrameRef    `json:"key_frames,omitempty"`
	HadSensitiveInput bool             `json:"had_sensitive_input,omitempty"`
	Stats             NormalizeStats   `json:"stats"`
}

var (
	reCookieChain     = regexp.MustCompile(`(?i)\b(set-cookie|cookie)\b(\s*:\s*)(?:[a-z0-9_.-]+=[^\s;,"'}\]]+(?:\s*;\s*[a-z0-9_.-]+=[^\s;,"'}\]]+)*)`)
	reHeaderSecret    = regexp.MustCompile(`(?i)\b(cookie|set-cookie|proxy-authorization|x-bf-vk|x-api-key|x-hugo-token|x-auth-token)\b(\s*[:=]\s*)(?:("(?:\\.|[^"\\])*")|('(?:\\.|[^'\\])*')|((?:\[REDACTED\]|\[secret:[A-Za-z0-9._-]+\])[^\s;,"'}\]]*|[^\s;,"'}\]]+))`)
	reInlineCheck     = regexp.MustCompile(`(?i)(["']?)\b((?:[a-z0-9_-]*[_-])?(?:password|passwd|passphrase|pwd|secret|api[_-]?key|apikey|private[_-]?key|signing[_-]?key|credential|credentials|authorization|token))\b(["']?)(\s*[:=]\s*)(?:("(?:\\.|[^"\\])*")|('(?:\\.|[^'\\])*')|((?:\[REDACTED\]|\[secret:[A-Za-z0-9._-]+\])[^\s,&;"'}\]]*|[^\s,&;"'}\]]+))`)
	reBulletSecret    = regexp.MustCompile("(?im)^\\s*[-*]\\s*(?:\\*{1,2}|`)?(?:[a-z0-9 _-]*[\\s_-])?(?:password|passwd|passphrase|passcode|pwd|pin|otp|totp|secret|api[_ -]?key|apikey|private[_ -]?key|signing[_ -]?key|client[_ -]?secret|credential|credentials|authorization|token)(?:\\*{1,2}|`)?\\s*\\((?:required|optional)\\)\\s*(?::\\s*(.*)|(\\(\\s*example\\s*:.*))$")
	reBulletExample   = regexp.MustCompile("(?i)\\(\\s*example\\s*:\\s*(?:`([^`]*)`|\"([^\"]*)\"|'([^']*)'|([^)]*))\\s*\\)")
	reSafeRedactedURL = regexp.MustCompile(`([a-zA-Z][a-zA-Z0-9+.-]*://)([^/\s?#@]+)@`)
	reSafeBearer      = regexp.MustCompile(`(?i)\b(?:Bearer|Basic)\s+(\[REDACTED\][^\s,"';}]*)`)
	reSecretHolder    = regexp.MustCompile(`^\[secret:[A-Za-z0-9._-]+\]$`)
	reMultiSpace      = regexp.MustCompile(`\s+`)
)

var sensitiveQueryKeySet = map[string]struct{}{
	"token":         {},
	"access_token":  {},
	"refresh_token": {},
	"id_token":      {},
	"auth_token":    {},
	"api_key":       {},
	"apikey":        {},
	"key":           {},
	"secret":        {},
	"client_secret": {},
	"password":      {},
	"passwd":        {},
	"passphrase":    {},
	"pwd":           {},
	"auth":          {},
	"authorization": {},
	"code":          {},
	"otp":           {},
	"totp":          {},
	"session":       {},
	"session_id":    {},
	"sid":           {},
	"sig":           {},
	"signature":     {},
	"jwt":           {},
	"bearer":        {},
	"x-api-key":     {},
	"x_api_key":     {},
	"credential":    {},
}

var modifierOnlyKeys = map[string]struct{}{
	"shift":        {},
	"control":      {},
	"ctrl":         {},
	"alt":          {},
	"altgraph":     {},
	"meta":         {},
	"os":           {},
	"capslock":     {},
	"numlock":      {},
	"scrolllock":   {},
	"fn":           {},
	"fnlock":       {},
	"dead":         {},
	"unidentified": {},
	"process":      {},
}

var interactiveRoles = map[string]struct{}{
	"button":           {},
	"link":             {},
	"a":                {},
	"checkbox":         {},
	"radio":            {},
	"switch":           {},
	"tab":              {},
	"menuitem":         {},
	"menuitemcheckbox": {},
	"menuitemradio":    {},
	"option":           {},
	"treeitem":         {},
	"combobox":         {},
	"listbox":          {},
	"textbox":          {},
	"searchbox":        {},
	"spinbutton":       {},
	"slider":           {},
	"summary":          {},
	"input":            {},
	"select":           {},
	"textarea":         {},
	"label":            {},
}

var editableRoles = map[string]struct{}{
	"textbox":    {},
	"searchbox":  {},
	"combobox":   {},
	"spinbutton": {},
	"input":      {},
	"textarea":   {},
	"select":     {},
}

var rootContainerRoles = map[string]struct{}{
	"body":     {},
	"html":     {},
	"document": {},
}

// NormalizeFile reads events.jsonl from path and runs the deterministic pass.
func NormalizeFile(path string, opts NormalizeOptions) (*NormalizeResult, error) {
	events, err := recorder.ReadEventsFile(path)
	if err != nil {
		return nil, err
	}
	return Normalize(events, opts)
}

// NormalizeJSONL decodes events.jsonl from r and runs the deterministic pass.
func NormalizeJSONL(r io.Reader, opts NormalizeOptions) (*NormalizeResult, error) {
	events, err := recorder.ReadEventsJSONL(r)
	if err != nil {
		return nil, err
	}
	return Normalize(events, opts)
}

// Normalize executes Pass 1 of Teach compilation without calling any model:
// redact secrets/sensitive fields, merge consecutive keystrokes and inputs,
// collapse drags and scroll bursts, drop no-op clicks, and emit replay.yaml.
func Normalize(events []recorder.Event, opts NormalizeOptions) (*NormalizeResult, error) {
	redactor := buildRedactor(opts.Redactor, opts.Scrubber, opts.KnownSecrets)

	dupWindow := opts.DuplicateClickWindow
	if dupWindow <= 0 {
		dupWindow = DefaultDuplicateClickWindow
	}
	expectMS := opts.ExpectWithinMS
	if expectMS <= 0 {
		expectMS = DefaultExpectWithinMS
	}
	maxFrames := opts.MaxKeyFrames
	if maxFrames <= 0 {
		maxFrames = DefaultMaxKeyFrames
	}

	stats := NormalizeStats{RawEvents: len(events)}
	if len(events) == 0 {
		return nil, ErrEmptyRecording
	}

	// Stage 1: Defense-in-depth redaction across every raw event.
	redacted := make([]recorder.Event, 0, len(events))
	var hadSensitive bool
	for _, raw := range events {
		ev := redactEventDeep(raw, redactor, opts.KnownSecrets)
		ev.Kind = strings.ToLower(strings.TrimSpace(ev.Kind))
		if ev.Kind == "" {
			continue
		}
		if ev.Sensitive {
			hadSensitive = true
			stats.SensitiveRedacted++
		}
		redacted = append(redacted, ev)
	}
	if len(redacted) == 0 {
		return nil, ErrEmptyRecording
	}

	// Stage 2: Collapse pointer/drag sequences and scroll bursts.
	collapsed := collapseDragsAndScrolls(redacted, &stats)

	// Stage 3: Merge printable keystrokes and consecutive inputs/selects per target.
	merged, mergedSensitive := mergeKeystrokesAndInputs(collapsed, redactor, opts.KnownSecrets, &stats)
	if mergedSensitive {
		hadSensitive = true
	}

	// Stage 4: Drop no-op, focus, and rapid bounce clicks while deduplicating navigates.
	cleaned := dropNoOpClicks(merged, dupWindow, &stats)

	// Stage 4b: Coalesce consecutive inputs/selects exposed after focus/no-op click removal.
	cleaned = coalesceConsecutiveInputs(cleaned, &stats)

	// Stage 5: Build replay.yaml steps, notes, and non-sensitive key frames.
	startURL := resolveStartURL(cleaned, opts.StartURL, redactor, opts.KnownSecrets)
	steps := make([]loader.ReplayStep, 0, len(cleaned))
	stepFrames := make([]KeyFrameRef, 0, len(cleaned))
	notes := make([]NoteItem, 0)
	seenStepIDs := make(map[string]int, len(cleaned))

	var lastStepURL string
	var lastStepID string
	for _, ev := range cleaned {
		switch ev.Kind {
		case recorder.KindNavigate:
			if ev.URL != "" && len(steps) > 0 && lastStepURL != "" && !sameURLPath(lastStepURL, ev.URL) {
				last := &steps[len(steps)-1]
				if last.Expect == nil {
					if pathExpect := safePathExpect(ev.URL); pathExpect != "" {
						last.Expect = &loader.ReplayStepExpect{
							URLContains: pathExpect,
							WithinMS:    expectMS,
						}
					}
				}
			}
			if ev.URL != "" {
				lastStepURL = ev.URL
			}

		case recorder.KindNote:
			noteText := strings.TrimSpace(ev.Note)
			if noteText == "" {
				noteText = strings.TrimSpace(ev.Value)
			}
			if noteText != "" {
				notes = append(notes, NoteItem{
					AfterStepID: lastStepID,
					URL:         ev.URL,
					Text:        noteText,
					At:          ev.At,
				})
				stats.NotesCount++
			}

		case recorder.KindClick, recorder.KindInput, recorder.KindSelect, recorder.KindUpload:
			if ev.Sensitive {
				continue
			}
			action, ok := replayActionForEvent(ev.Kind)
			if !ok {
				continue
			}
			finders := buildFinders(ev.Target)
			if len(finders) == 0 {
				// Without any DOM locator, drop clicks/inputs as non-actionable for semantic replay.
				if ev.Kind == recorder.KindClick {
					stats.DroppedNoOpClicks++
				}
				continue
			}
			id := nextStepID(action, ev.Target, seenStepIDs)
			step := loader.ReplayStep{
				ID:   id,
				Do:   action,
				Find: finders,
			}
			if action == loader.ReplayType || action == loader.ReplaySelect || action == loader.ReplayUpload {
				step.Value = ev.Value
			}
			steps = append(steps, step)
			lastStepID = id
			if ev.URL != "" {
				lastStepURL = ev.URL
			}
			if ev.Frame != "" && !ev.Sensitive {
				stepFrames = append(stepFrames, KeyFrameRef{
					StepID:    id,
					EventKind: ev.Kind,
					Frame:     ev.Frame,
					At:        ev.At,
				})
			}
		}
	}

	if len(steps) == 0 {
		return nil, ErrEmptyRecording
	}

	if startURL == "" {
		startURL = "about:blank"
	}

	replay := &loader.Replay{
		Version:  ReplaySchemaVersion,
		StartURL: startURL,
		Steps:    steps,
	}

	replayYAML, err := MarshalReplayYAML(replay)
	if err != nil {
		return nil, err
	}
	if containsSecret(replayYAML, redactor, opts.KnownSecrets) {
		return nil, ErrSecretInSkill
	}

	// Verify generated replay.yaml parses cleanly under SKL-LOADER's strict validator.
	if err := validateReplayWithLoader(replayYAML); err != nil {
		return nil, err
	}

	stats.CleanedEvents = len(cleaned)
	stats.ReplaySteps = len(steps)

	return &NormalizeResult{
		StartURL:          startURL,
		Replay:            replay,
		ReplayYAML:        replayYAML,
		CleanedEvents:     cleaned,
		Notes:             notes,
		KeyFrames:         selectKeyFrames(stepFrames, maxFrames),
		HadSensitiveInput: hadSensitive,
		Stats:             stats,
	}, nil
}

// MarshalReplayYAML deterministically serializes replay with 2-space indentation.
func MarshalReplayYAML(replay *loader.Replay) (string, error) {
	if replay == nil {
		return "", fmt.Errorf("%w: replay is nil", ports.ErrInvalidInput)
	}
	var buf bytes.Buffer
	enc := yaml.NewEncoder(&buf)
	enc.SetIndent(2)
	if err := enc.Encode(replay); err != nil {
		_ = enc.Close()
		return "", fmt.Errorf("teach compile: encode replay.yaml: %w", err)
	}
	if err := enc.Close(); err != nil {
		return "", fmt.Errorf("teach compile: close replay.yaml encoder: %w", err)
	}
	return buf.String(), nil
}

func validateReplayWithLoader(replayYAML string) error {
	probeFiles := []loader.InputFile{
		{
			Path:    "SKILL.md",
			Content: []byte("---\nname: replay-probe\ndescription: Validation probe for compiled replay.\n---\n"),
			Mode:    0o644,
		},
		{
			Path:    "replay.yaml",
			Content: []byte(replayYAML),
			Mode:    0o644,
		},
	}
	if _, err := loader.LoadFiles("teach-compile-replay", probeFiles); err != nil {
		return fmt.Errorf("teach compile: generated replay.yaml failed loader validation: %w", err)
	}
	return nil
}

func buildRedactor(existing *recorder.Redactor, scrubber ports.SecretScrubber, knownSecrets []string) *recorder.Redactor {
	r := existing
	if r == nil {
		r = recorder.NewRedactor(scrubber)
	}
	for _, sec := range knownSecrets {
		if sec != "" {
			r.RegisterSecret(sec)
		}
	}
	return r
}

func redactEventDeep(ev recorder.Event, redactor *recorder.Redactor, knownSecrets []string) recorder.Event {
	rawURL := ev.URL
	rawValue := ev.Value
	out := redactor.RedactEvent(ev, nil)
	if rawURL != "" {
		out.URL = sanitizeReplayURL(rawURL, redactor, knownSecrets)
	} else {
		out.URL = sanitizeReplayURL(out.URL, redactor, knownSecrets)
	}
	if out.Target != nil {
		cp := *out.Target
		cp.Name = scrubText(cp.Name, redactor, knownSecrets)
		cp.Text = scrubText(cp.Text, redactor, knownSecrets)
		cp.TestID = scrubText(cp.TestID, redactor, knownSecrets)
		cp.CSS = scrubText(cp.CSS, redactor, knownSecrets)
		cp.Label = scrubText(cp.Label, redactor, knownSecrets)
		if len(cp.Ancestors) > 0 {
			anc := make([]string, 0, len(cp.Ancestors))
			for _, a := range cp.Ancestors {
				if cleaned := scrubText(a, redactor, knownSecrets); cleaned != "" {
					anc = append(anc, cleaned)
				}
			}
			cp.Ancestors = anc
		}
		out.Target = &cp
	}
	if !out.Sensitive && rawValue != "" &&
		(redactor.ScrubText(rawValue) != rawValue || containsSecret(rawValue, redactor, knownSecrets)) {
		out.Sensitive = true
	}
	if out.Sensitive {
		registerSensitiveSecret(redactor, rawValue)
		out.Value = ""
		out.Frame = ""
		if strings.EqualFold(out.Kind, recorder.KindKey) && !isNavKey(out.Key) {
			out.Key = ""
		}
	} else {
		out.Value = scrubText(out.Value, redactor, knownSecrets)
	}
	if out.Note != "" {
		out.Note = scrubText(out.Note, redactor, knownSecrets)
	}
	return out
}

func registerSensitiveSecret(redactor *recorder.Redactor, rawValue string) {
	if redactor == nil || rawValue == "" {
		return
	}
	trimmed := strings.TrimSpace(rawValue)
	if utf8.RuneCountInString(trimmed) < minAutoRegisterSecretRunes || isSafeRedactedLiteral(trimmed) {
		return
	}
	redactor.RegisterSecret(rawValue)
}

func sanitizeReplayURL(rawURL string, redactor *recorder.Redactor, knownSecrets []string) string {
	trimmed := strings.TrimSpace(rawURL)
	if trimmed == "" {
		return ""
	}
	// Strip any authority userinfo (including already-redacted `[REDACTED]@`
	// written by TCH-RECORDER) before url.Parse so square brackets in userinfo
	// never break parsing and credentials never survive into replay.yaml.
	stripped := reSafeRedactedURL.ReplaceAllString(trimmed, "$1")
	u, err := url.Parse(stripped)
	if err != nil {
		return scrubText(redactor.RedactURL(stripped), redactor, knownSecrets)
	}
	u.User = nil
	if u.RawQuery != "" {
		u.RawQuery = filterSensitiveQuery(u.RawQuery, redactor, knownSecrets)
	}
	if u.Fragment != "" {
		if strings.Contains(u.Fragment, "=") {
			u.Fragment = filterSensitiveQuery(u.Fragment, redactor, knownSecrets)
		} else if redactor.LooksLikeSecretValue(u.Fragment) || containsSecret(u.Fragment, redactor, knownSecrets) {
			u.Fragment = ""
		}
	}
	out := u.String()
	// If any registered secret survived in path or host, scrub it defensively.
	if containsSecret(out, redactor, knownSecrets) {
		out = scrubText(out, redactor, knownSecrets)
	}
	return out
}

func filterSensitiveQuery(raw string, redactor *recorder.Redactor, knownSecrets []string) string {
	parts := strings.Split(raw, "&")
	kept := make([]string, 0, len(parts))
	for _, part := range parts {
		if part == "" {
			continue
		}
		k, v, hasEq := strings.Cut(part, "=")
		decodedKey, err := url.QueryUnescape(k)
		if err != nil {
			decodedKey = k
		}
		normKey := strings.ToLower(strings.TrimSpace(decodedKey))
		if isSensitiveQueryKey(normKey) {
			continue
		}
		if hasEq && v != "" {
			decodedVal, decErr := url.QueryUnescape(v)
			if decErr != nil {
				decodedVal = v
			}
			if decodedVal == telemetry.RedactedPlaceholder ||
				redactor.LooksLikeSecretValue(decodedVal) ||
				containsSecret(decodedVal, redactor, knownSecrets) {
				continue
			}
		}
		kept = append(kept, part)
	}
	return strings.Join(kept, "&")
}

func isSensitiveQueryKey(normKey string) bool {
	if _, ok := sensitiveQueryKeySet[normKey]; ok {
		return true
	}
	for _, sfx := range []string{"_token", "_secret", "_password", "_passwd", "_key", "_apikey", "_auth", "_sig"} {
		if strings.HasSuffix(normKey, sfx) {
			return true
		}
	}
	return false
}

func isDragStartKind(k string) bool {
	return k == "pointerdown" || k == "mousedown" || k == "dragstart"
}

func isDragMoveKind(k string) bool {
	return k == "pointermove" || k == "mousemove" || k == "drag" || k == "dragover"
}

func isDragEndKind(k string) bool {
	return k == "pointerup" || k == "mouseup" || k == "drop" || k == "dragend"
}

func collapseDragsAndScrolls(events []recorder.Event, stats *NormalizeStats) []recorder.Event {
	out := make([]recorder.Event, 0, len(events))
	n := len(events)
	for i := 0; i < n; {
		ev := events[i]

		// Collapse consecutive scroll events on the same URL into one scroll summary.
		if ev.Kind == recorder.KindScroll {
			j := i + 1
			for j < n && events[j].Kind == recorder.KindScroll && events[j].URL == ev.URL {
				j++
			}
			collapsedEv := events[j-1]
			collapsedEv.At = ev.At
			if collapsedEv.Frame == "" {
				collapsedEv.Frame = ev.Frame
			}
			if j-i > 1 {
				stats.CollapsedScrolls += j - i - 1
			}
			out = append(out, collapsedEv)
			i = j
			continue
		}

		// Collapse pointer/mouse/drag sequences into a single drag event (or drop tiny down/up jitter).
		if isDragStartKind(ev.Kind) {
			startX, startY := ev.X, ev.Y
			j := i + 1
			moves := 0
			for j < n && isDragMoveKind(events[j].Kind) {
				moves++
				j++
			}
			hasEnd := false
			if j < n && isDragEndKind(events[j].Kind) {
				hasEnd = true
				j++
			}
			endEv := events[j-1]
			dx := endEv.X - startX
			dy := endEv.Y - startY
			distSq := dx*dx + dy*dy

			// Tiny down/up jitter without meaningful travel before a click is noise.
			if moves == 0 && distSq <= smallPointerJitterSqPx {
				stats.CollapsedDrags += j - i
				i = j
				continue
			}

			collapsedEv := recorder.Event{
				At:     ev.At,
				Kind:   "drag",
				URL:    endEv.URL,
				Target: cloneTarget(ev.Target),
				X:      endEv.X,
				Y:      endEv.Y,
				Frame:  ev.Frame,
			}
			if collapsedEv.URL == "" {
				collapsedEv.URL = ev.URL
			}
			if collapsedEv.Target == nil {
				collapsedEv.Target = cloneTarget(endEv.Target)
			}
			if j-i > 1 || hasEnd {
				stats.CollapsedDrags += j - i - 1
				if j-i == 1 {
					stats.CollapsedDrags++
				}
			}
			out = append(out, collapsedEv)
			i = j
			continue
		}

		// Collapse consecutive standalone drag/move events.
		if isDragMoveKind(ev.Kind) {
			j := i + 1
			for j < n && (isDragMoveKind(events[j].Kind) || isDragEndKind(events[j].Kind)) {
				end := isDragEndKind(events[j].Kind)
				j++
				if end {
					break
				}
			}
			endEv := events[j-1]
			collapsedEv := recorder.Event{
				At:     ev.At,
				Kind:   "drag",
				URL:    endEv.URL,
				Target: cloneTarget(ev.Target),
				X:      endEv.X,
				Y:      endEv.Y,
				Frame:  ev.Frame,
			}
			if collapsedEv.URL == "" {
				collapsedEv.URL = ev.URL
			}
			if collapsedEv.Target == nil {
				collapsedEv.Target = cloneTarget(endEv.Target)
			}
			if j-i > 1 {
				stats.CollapsedDrags += j - i - 1
			}
			out = append(out, collapsedEv)
			i = j
			continue
		}

		// Orphan drag-end event without start.
		if isDragEndKind(ev.Kind) {
			stats.CollapsedDrags++
			i++
			continue
		}

		out = append(out, ev)
		i++
	}
	return out
}

type pendingKeystrokes struct {
	active  bool
	at      time.Time
	url     string
	target  *recorder.Target
	frame   string
	runes   []rune
	keyHits int
}

func (p *pendingKeystrokes) reset() {
	*p = pendingKeystrokes{}
}

func mergeKeystrokesAndInputs(
	events []recorder.Event,
	redactor *recorder.Redactor,
	knownSecrets []string,
	stats *NormalizeStats,
) ([]recorder.Event, bool) {
	out := make([]recorder.Event, 0, len(events))
	var pending pendingKeystrokes
	var activeEditable *recorder.Target
	var activeEditableURL string
	var hadSensitive bool

	flushPending := func() {
		if !pending.active {
			return
		}
		text := string(pending.runes)
		ev := recorder.Event{
			At:     pending.at,
			Kind:   recorder.KindInput,
			URL:    pending.url,
			Target: cloneTarget(pending.target),
			Value:  text,
			Frame:  pending.frame,
		}
		// Critical security invariant: re-check the assembled text AFTER merging
		// single-character keystrokes so a secret typed char-by-char is redacted.
		if redactor.IsSensitiveField(ev.Target, nil) ||
			redactor.LooksLikeSecretValue(text) ||
			redactor.ScrubText(text) != text ||
			containsSecret(text, redactor, knownSecrets) {
			registerSensitiveSecret(redactor, text)
			ev.Sensitive = true
			ev.Value = ""
			ev.Frame = ""
			hadSensitive = true
			stats.SensitiveRedacted++
			activeEditable = nil
			activeEditableURL = ""
		}
		if pending.keyHits > 1 {
			stats.MergedKeystrokes += pending.keyHits - 1
		}
		if ev.Sensitive || text != "" {
			out = append(out, ev)
		}
		pending.reset()
	}

	for _, ev := range events {
		switch ev.Kind {
		case recorder.KindKey:
			// Check Sensitive BEFORE dropping empty redacted keys so a sensitive
			// keystroke always flushes pending text and clears activeEditable.
			if ev.Sensitive {
				flushPending()
				activeEditable = nil
				activeEditableURL = ""
				out = append(out, ev)
				continue
			}
			lowerKey := strings.ToLower(strings.TrimSpace(ev.Key))
			if _, isMod := modifierOnlyKeys[lowerKey]; isMod || lowerKey == "" {
				continue
			}
			if lowerKey == "tab" {
				flushPending()
				activeEditable = nil
				activeEditableURL = ""
				continue
			}
			if lowerKey == "enter" || lowerKey == "escape" {
				flushPending()
				activeEditable = nil
				activeEditableURL = ""
				out = append(out, ev)
				continue
			}

			tgt := ev.Target
			if tgt == nil && activeEditable != nil && (ev.URL == "" || activeEditableURL == "" || ev.URL == activeEditableURL) {
				tgt = cloneTarget(activeEditable)
			}
			if tgt == nil {
				flushPending()
				continue
			}

			if lowerKey == "backspace" {
				if pending.active && sameTarget(pending.target, tgt) {
					if len(pending.runes) > 0 {
						pending.runes = pending.runes[:len(pending.runes)-1]
					}
					pending.keyHits++
				}
				continue
			}

			ch, printable := printableKeyRune(ev.Key)
			if !printable {
				continue
			}

			if pending.active && (!sameTarget(pending.target, tgt) || (pending.url != "" && ev.URL != "" && pending.url != ev.URL)) {
				flushPending()
			}
			if !pending.active {
				pending = pendingKeystrokes{
					active: true,
					at:     ev.At,
					url:    ev.URL,
					target: cloneTarget(tgt),
					frame:  ev.Frame,
				}
			} else if pending.frame == "" && ev.Frame != "" {
				pending.frame = ev.Frame
			}
			pending.runes = append(pending.runes, ch)
			pending.keyHits++
			activeEditable = cloneTarget(tgt)
			activeEditableURL = ev.URL

		case recorder.KindInput:
			// If keystrokes were buffered for this exact target right before an
			// authoritative DOM input/change event, absorb them into this input.
			if pending.active && sameTarget(pending.target, ev.Target) {
				if ev.Sensitive {
					registerSensitiveSecret(redactor, string(pending.runes))
				} else if ev.Frame == "" {
					ev.Frame = pending.frame
				}
				stats.MergedKeystrokes += pending.keyHits
				pending.reset()
			} else {
				flushPending()
			}

			if ev.Sensitive {
				activeEditable = nil
				activeEditableURL = ""
			} else if ev.Target != nil {
				activeEditable = cloneTarget(ev.Target)
				activeEditableURL = ev.URL
			}

			// Merge consecutive non-sensitive inputs on the same target (keep final value).
			if !ev.Sensitive && len(out) > 0 {
				prev := &out[len(out)-1]
				if prev.Kind == recorder.KindInput && !prev.Sensitive &&
					prev.URL == ev.URL && sameTarget(prev.Target, ev.Target) {
					prev.Value = ev.Value
					prev.Target = mergeTargets(prev.Target, ev.Target)
					if prev.Frame == "" {
						prev.Frame = ev.Frame
					}
					stats.MergedKeystrokes++
					continue
				}
			}
			out = append(out, ev)

		case recorder.KindSelect:
			flushPending()
			activeEditable = nil
			activeEditableURL = ""
			if !ev.Sensitive && len(out) > 0 {
				prev := &out[len(out)-1]
				if prev.Kind == recorder.KindSelect && !prev.Sensitive &&
					prev.URL == ev.URL && sameTarget(prev.Target, ev.Target) {
					prev.Value = ev.Value
					prev.Target = mergeTargets(prev.Target, ev.Target)
					if prev.Frame == "" {
						prev.Frame = ev.Frame
					}
					stats.MergedKeystrokes++
					continue
				}
			}
			out = append(out, ev)

		case recorder.KindClick:
			// Ignore a focus click on the same target while mid-typing keystrokes.
			if pending.active && sameTarget(pending.target, ev.Target) && isEditableTarget(ev.Target) && !ev.Sensitive {
				stats.DroppedNoOpClicks++
				continue
			}
			flushPending()
			if isEditableTarget(ev.Target) && !ev.Sensitive && !redactor.IsSensitiveField(ev.Target, nil) {
				activeEditable = cloneTarget(ev.Target)
				activeEditableURL = ev.URL
			} else {
				activeEditable = nil
				activeEditableURL = ""
			}
			out = append(out, ev)

		case recorder.KindNavigate:
			flushPending()
			activeEditable = nil
			activeEditableURL = ""
			out = append(out, ev)

		default:
			if ev.Kind != recorder.KindScroll && ev.Kind != recorder.KindSnapshot && ev.Kind != recorder.KindNote {
				flushPending()
			}
			out = append(out, ev)
		}
	}

	flushPending()
	return out, hadSensitive
}

func dropNoOpClicks(events []recorder.Event, dupWindow time.Duration, stats *NormalizeStats) []recorder.Event {
	out := make([]recorder.Event, 0, len(events))
	n := len(events)

	for i := 0; i < n; i++ {
		ev := events[i]

		// Deduplicate consecutive identical navigate events.
		if ev.Kind == recorder.KindNavigate {
			if len(out) > 0 && out[len(out)-1].Kind == recorder.KindNavigate && out[len(out)-1].URL == ev.URL {
				continue
			}
			out = append(out, ev)
			continue
		}

		if ev.Kind != recorder.KindClick {
			out = append(out, ev)
			continue
		}

		if ev.Sensitive {
			stats.DroppedNoOpClicks++
			continue
		}

		// 1. Focus click immediately preceding input/select/upload on the same editable target.
		if isEditableTarget(ev.Target) && followedByInputOnSameTarget(events, i) {
			stats.DroppedNoOpClicks++
			continue
		}

		// 2. Empty/non-interactive background click that caused no navigation, download, or tab switch.
		if isBlankBackgroundClick(ev) && !followedByEffect(events, i) {
			stats.DroppedNoOpClicks++
			continue
		}

		// 3. Rapid duplicate bounce click on the exact same target within dupWindow.
		if isRapidDuplicateClick(out, ev, dupWindow) {
			stats.DroppedNoOpClicks++
			continue
		}

		out = append(out, ev)
	}
	return out
}

func coalesceConsecutiveInputs(events []recorder.Event, stats *NormalizeStats) []recorder.Event {
	out := make([]recorder.Event, 0, len(events))
	for _, ev := range events {
		if !ev.Sensitive && (ev.Kind == recorder.KindInput || ev.Kind == recorder.KindSelect) && len(out) > 0 {
			prev := &out[len(out)-1]
			if prev.Kind == ev.Kind && !prev.Sensitive && prev.URL == ev.URL && sameTarget(prev.Target, ev.Target) {
				prev.Value = ev.Value
				prev.Target = mergeTargets(prev.Target, ev.Target)
				if prev.Frame == "" {
					prev.Frame = ev.Frame
				}
				stats.MergedKeystrokes++
				continue
			}
		}
		out = append(out, ev)
	}
	return out
}

func followedByInputOnSameTarget(events []recorder.Event, idx int) bool {
	click := events[idx]
	for j := idx + 1; j < len(events); j++ {
		next := events[j]
		switch next.Kind {
		case recorder.KindScroll, recorder.KindSnapshot, recorder.KindNote, "drag":
			continue
		case recorder.KindInput, recorder.KindSelect, recorder.KindUpload:
			if next.URL != "" && click.URL != "" && next.URL != click.URL {
				return false
			}
			return sameTarget(click.Target, next.Target)
		default:
			return false
		}
	}
	return false
}

func followedByEffect(events []recorder.Event, idx int) bool {
	click := events[idx]
	for j := idx + 1; j < len(events); j++ {
		next := events[j]
		switch next.Kind {
		case recorder.KindScroll, recorder.KindSnapshot, recorder.KindNote:
			continue
		case recorder.KindNavigate:
			return next.URL != "" && next.URL != click.URL
		case recorder.KindDownload, recorder.KindTab:
			return true
		default:
			return false
		}
	}
	return false
}

func isBlankBackgroundClick(ev recorder.Event) bool {
	if ev.Target == nil {
		return true
	}
	role := normalizeRole(ev.Target.Role)
	if _, isRoot := rootContainerRoles[role]; isRoot && strings.TrimSpace(ev.Target.TestID) == "" {
		return true
	}
	if _, interactive := interactiveRoles[role]; interactive {
		return false
	}
	hasName := strings.TrimSpace(ev.Target.Name) != ""
	hasLabel := strings.TrimSpace(ev.Target.Label) != ""
	hasTestID := strings.TrimSpace(ev.Target.TestID) != ""
	return !hasName && !hasLabel && !hasTestID
}

func isRapidDuplicateClick(kept []recorder.Event, cur recorder.Event, dupWindow time.Duration) bool {
	for j := len(kept) - 1; j >= 0; j-- {
		prev := kept[j]
		switch prev.Kind {
		case recorder.KindScroll, recorder.KindSnapshot, recorder.KindNote:
			continue
		case recorder.KindClick:
			if prev.URL != cur.URL || !sameTarget(prev.Target, cur.Target) {
				return false
			}
			if !prev.At.IsZero() && !cur.At.IsZero() {
				delta := cur.At.Sub(prev.At)
				return delta >= 0 && delta <= dupWindow
			}
			return false
		default:
			return false
		}
	}
	return false
}

func isEditableTarget(t *recorder.Target) bool {
	if t == nil {
		return false
	}
	_, ok := editableRoles[normalizeRole(t.Role)]
	return ok
}

func normalizeRole(role string) string {
	r := strings.ToLower(strings.TrimSpace(role))
	switch r {
	case "a":
		return "link"
	case "textarea":
		return "textbox"
	default:
		return r
	}
}

func targetDisplayName(t *recorder.Target) string {
	if t == nil {
		return ""
	}
	for _, cand := range []string{t.Name, t.Label, t.Text} {
		if s := strings.TrimSpace(cand); s != "" {
			return s
		}
	}
	return ""
}

func sameTarget(a, b *recorder.Target) bool {
	if a == nil || b == nil {
		return false
	}
	if a.TestID != "" && b.TestID != "" {
		return a.TestID == b.TestID
	}
	if a.CSS != "" && b.CSS != "" {
		return a.CSS == b.CSS
	}
	roleA, roleB := normalizeRole(a.Role), normalizeRole(b.Role)
	nameA, nameB := targetDisplayName(a), targetDisplayName(b)
	if roleA == "" || roleA != roleB || nameA == "" || !strings.EqualFold(nameA, nameB) {
		return false
	}
	if len(a.Ancestors) > 0 && len(b.Ancestors) > 0 {
		return slices.Equal(a.Ancestors, b.Ancestors)
	}
	return true
}

func mergeTargets(a, b *recorder.Target) *recorder.Target {
	if a == nil {
		return cloneTarget(b)
	}
	if b == nil {
		return cloneTarget(a)
	}
	cp := cloneTarget(b)
	if cp.Role == "" {
		cp.Role = a.Role
	}
	if cp.Name == "" {
		cp.Name = a.Name
	}
	if cp.Text == "" {
		cp.Text = a.Text
	}
	if cp.TestID == "" {
		cp.TestID = a.TestID
	}
	if cp.CSS == "" {
		cp.CSS = a.CSS
	}
	if cp.Label == "" {
		cp.Label = a.Label
	}
	if len(cp.Ancestors) == 0 && len(a.Ancestors) > 0 {
		cp.Ancestors = slices.Clone(a.Ancestors)
	}
	return cp
}

func cloneTarget(t *recorder.Target) *recorder.Target {
	if t == nil {
		return nil
	}
	cp := *t
	if len(t.Ancestors) > 0 {
		cp.Ancestors = slices.Clone(t.Ancestors)
	}
	return &cp
}

func buildFinders(t *recorder.Target) []loader.ReplayLocator {
	if t == nil {
		return nil
	}
	role := normalizeRole(t.Role)
	name := strings.TrimSpace(t.Name)
	if name == "" {
		name = strings.TrimSpace(t.Label)
	}
	if name == "" {
		name = clampRunes(strings.TrimSpace(t.Text), maxFinderTextRunes)
	}
	testID := strings.TrimSpace(t.TestID)
	label := strings.TrimSpace(t.Label)
	text := clampRunes(strings.TrimSpace(t.Text), maxFinderTextRunes)
	css := strings.TrimSpace(t.CSS)

	finders := make([]loader.ReplayLocator, 0, 5)
	if role != "" && name != "" {
		finders = append(finders, loader.ReplayLocator{
			Role: role,
			Name: name,
		})
	}
	if testID != "" {
		finders = append(finders, loader.ReplayLocator{TestID: testID})
	}
	if label != "" && !strings.EqualFold(label, name) {
		finders = append(finders, loader.ReplayLocator{Label: label})
	}
	if text != "" && !strings.EqualFold(text, name) && !strings.EqualFold(text, label) {
		finders = append(finders, loader.ReplayLocator{Text: text})
	}
	if css != "" {
		finders = append(finders, loader.ReplayLocator{CSS: css})
	}
	return finders
}

func replayActionForEvent(kind string) (loader.ReplayAction, bool) {
	switch kind {
	case recorder.KindClick:
		return loader.ReplayClick, true
	case recorder.KindInput:
		return loader.ReplayType, true
	case recorder.KindSelect:
		return loader.ReplaySelect, true
	case recorder.KindUpload:
		return loader.ReplayUpload, true
	default:
		return "", false
	}
}

func nextStepID(action loader.ReplayAction, t *recorder.Target, seen map[string]int) string {
	var hint string
	if t != nil {
		for _, cand := range []string{t.Name, t.Label, t.TestID, t.Text, t.Role} {
			if s := slugify(cand); s != "" {
				hint = s
				break
			}
		}
	}
	if hint == "" {
		hint = "step"
	}
	base := clampRunes(string(action)+"-"+hint, maxStepIDRunes)
	base = strings.TrimRight(base, "-")
	count := seen[base] + 1
	seen[base] = count
	if count == 1 {
		return base
	}
	return fmt.Sprintf("%s-%d", base, count)
}

func slugify(s string) string {
	var b strings.Builder
	prevDash := false
	for _, r := range strings.ToLower(strings.TrimSpace(s)) {
		if (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') {
			b.WriteRune(r)
			prevDash = false
		} else if !prevDash && b.Len() > 0 {
			b.WriteByte('-')
			prevDash = true
		}
	}
	return strings.Trim(b.String(), "-")
}

func resolveStartURL(events []recorder.Event, fallback string, redactor *recorder.Redactor, knownSecrets []string) string {
	// Prefer the first HTTP/HTTPS navigate URL.
	for _, ev := range events {
		if ev.Kind == recorder.KindNavigate && isHTTPURL(ev.URL) {
			return ev.URL
		}
	}
	// Otherwise the first HTTP/HTTPS URL on any event.
	for _, ev := range events {
		if isHTTPURL(ev.URL) {
			return ev.URL
		}
	}
	if fb := sanitizeReplayURL(fallback, redactor, knownSecrets); isHTTPURL(fb) {
		return fb
	}
	// Final non-empty safe fallback (excluding javascript:/data:).
	for _, ev := range events {
		if u := strings.TrimSpace(ev.URL); u != "" && isSafeNonScriptURL(u) {
			return u
		}
	}
	return ""
}

func isHTTPURL(raw string) bool {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil {
		return false
	}
	scheme := strings.ToLower(u.Scheme)
	return (scheme == "http" || scheme == "https") && u.Host != ""
}

func isSafeNonScriptURL(raw string) bool {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil {
		return false
	}
	scheme := strings.ToLower(u.Scheme)
	return scheme != "javascript" && scheme != "data" && scheme != "vbscript"
}

func sameURLPath(a, b string) bool {
	ua, errA := url.Parse(a)
	ub, errB := url.Parse(b)
	if errA != nil || errB != nil {
		return a == b
	}
	return strings.EqualFold(ua.Host, ub.Host) && ua.Path == ub.Path
}

func safePathExpect(rawURL string) string {
	u, err := url.Parse(strings.TrimSpace(rawURL))
	if err != nil {
		return ""
	}
	p := strings.TrimSpace(u.Path)
	if p == "" || p == "/" {
		return ""
	}
	return p
}

func selectKeyFrames(frames []KeyFrameRef, maxCount int) []KeyFrameRef {
	if len(frames) == 0 || maxCount <= 0 {
		return nil
	}
	// Deduplicate by frame key while preserving order.
	dedup := make([]KeyFrameRef, 0, len(frames))
	seen := make(map[string]struct{}, len(frames))
	for _, f := range frames {
		if f.Frame == "" {
			continue
		}
		if _, dup := seen[f.Frame]; dup {
			continue
		}
		seen[f.Frame] = struct{}{}
		dedup = append(dedup, f)
	}
	if len(dedup) <= maxCount {
		return dedup
	}
	if maxCount == 1 {
		return []KeyFrameRef{dedup[0]}
	}
	// Pick evenly spaced frames always including first and last.
	picked := make([]KeyFrameRef, 0, maxCount)
	lastIdx := len(dedup) - 1
	for i := 0; i < maxCount; i++ {
		idx := i * lastIdx / (maxCount - 1)
		picked = append(picked, dedup[idx])
	}
	return picked
}

func printableKeyRune(key string) (rune, bool) {
	if key == "Space" || key == "Spacebar" {
		return ' ', true
	}
	if utf8.RuneCountInString(key) != 1 {
		return 0, false
	}
	r, _ := utf8.DecodeRuneInString(key)
	if unicode.IsControl(r) {
		return 0, false
	}
	return r, true
}

func isNavKey(key string) bool {
	switch strings.ToLower(strings.TrimSpace(key)) {
	case "enter", "escape", "tab":
		return true
	default:
		return false
	}
}

func scrubText(text string, redactor *recorder.Redactor, knownSecrets []string) string {
	if text == "" {
		return ""
	}
	out := redactor.ScrubText(text)
	out = reCookieChain.ReplaceAllString(out, `$1$2`+telemetry.RedactedPlaceholder)
	out = reHeaderSecret.ReplaceAllString(out, `$1$2`+telemetry.RedactedPlaceholder)
	for _, sec := range knownSecrets {
		if sec == "" {
			continue
		}
		for _, v := range secretVariants(sec) {
			if v != "" {
				out = strings.ReplaceAll(out, v, telemetry.RedactedPlaceholder)
			}
		}
	}
	return out
}

func containsSecret(text string, redactor *recorder.Redactor, knownSecrets []string) bool {
	if text == "" {
		return false
	}
	for _, sec := range knownSecrets {
		if sec == "" {
			continue
		}
		for _, v := range secretVariants(sec) {
			if v != "" && strings.Contains(text, v) {
				return true
			}
		}
	}
	// First catch any unredacted inline/header secret assignments and rendered
	// credential input bullets directly (ignoring only exact `[REDACTED]` or
	// `[secret:<name>]` placeholders).
	if hasUnredactedHeaderSecret(text) || hasUnredactedInlineSecret(text) || hasUnredactedInputBulletSecret(text) {
		return true
	}
	// Neutralize exact safe redacted tokens/assignments before running generic
	// scrubbers so already-redacted placeholders do not false-positive while any
	// unredacted secret (JWT, sk-, ghp_, PEM, URL userinfo, Luhn, SSN, or any
	// secret registered via CompilerConfig.Scrubber / sensitive events) still hits.
	cleaned := stripSafeRedactedAssignments(text)
	if redactor != nil && (redactor.LooksLikeSecretValue(cleaned) || redactor.ScrubText(cleaned) != cleaned) {
		return true
	}
	if telemetry.ScrubString(cleaned, false) != cleaned {
		return true
	}
	return false
}

func hasUnredactedInputBulletSecret(text string) bool {
	for _, m := range reBulletSecret.FindAllStringSubmatch(text, -1) {
		tail := strings.TrimSpace(firstNonEmpty(m[1], m[2]))
		if tail == "" {
			continue
		}
		if exMatches := reBulletExample.FindAllStringSubmatch(tail, -1); len(exMatches) > 0 {
			for _, ex := range exMatches {
				val := firstNonEmpty(ex[1], ex[2], ex[3], ex[4])
				if val != "" && !isSafeRedactedLiteral(val) {
					return true
				}
			}
			continue
		}
		// A single non-whitespace literal right after `- password (required): <val>`
		// (e.g. `hunter2`) is treated as an unredacted secret unless it is a safe placeholder.
		if !strings.ContainsAny(tail, " \t") && !isSafeRedactedLiteral(tail) {
			return true
		}
	}
	return false
}

func stripSafeRedactedAssignments(text string) string {
	out := reSafeRedactedURL.ReplaceAllStringFunc(text, func(match string) string {
		sub := reSafeRedactedURL.FindStringSubmatch(match)
		if len(sub) >= 3 && isSafeRedactedLiteral(sub[2]) {
			return sub[1]
		}
		return match
	})
	out = reSafeBearer.ReplaceAllStringFunc(out, func(match string) string {
		sub := reSafeBearer.FindStringSubmatch(match)
		if len(sub) >= 2 && isSafeRedactedLiteral(sub[1]) {
			return ""
		}
		return match
	})
	out = reHeaderSecret.ReplaceAllStringFunc(out, func(match string) string {
		sub := reHeaderSecret.FindStringSubmatch(match)
		if len(sub) >= 6 && isSafeRedactedLiteral(firstNonEmpty(sub[3], sub[4], sub[5])) {
			return ""
		}
		return match
	})
	out = reInlineCheck.ReplaceAllStringFunc(out, func(match string) string {
		sub := reInlineCheck.FindStringSubmatch(match)
		if len(sub) >= 8 && isSafeRedactedLiteral(firstNonEmpty(sub[5], sub[6], sub[7])) {
			return ""
		}
		return match
	})
	return out
}

func hasUnredactedHeaderSecret(text string) bool {
	if reCookieChain.MatchString(text) {
		return true
	}
	for _, m := range reHeaderSecret.FindAllStringSubmatch(text, -1) {
		val := firstNonEmpty(m[3], m[4], m[5])
		if !isSafeRedactedLiteral(val) {
			return true
		}
	}
	return false
}

func hasUnredactedInlineSecret(text string) bool {
	for _, m := range reInlineCheck.FindAllStringSubmatch(text, -1) {
		val := firstNonEmpty(m[5], m[6], m[7])
		if !isSafeRedactedLiteral(val) {
			return true
		}
	}
	return false
}

func isSafeRedactedLiteral(raw string) bool {
	val := strings.TrimSpace(raw)
	if len(val) >= 2 && ((val[0] == '"' && val[len(val)-1] == '"') || (val[0] == '\'' && val[len(val)-1] == '\'')) {
		val = val[1 : len(val)-1]
	}
	// Allow trailing sentence punctuation after an exact placeholder in prose
	// (e.g. "Cookie: [REDACTED]."), while still rejecting any attached token
	// characters (e.g. "token=[REDACTED]real_secret_tail.").
	val = strings.TrimRight(val, ".,;:!?)")
	if val == "" || val == telemetry.RedactedPlaceholder || val == "__HUGO_SAFE_PLACEHOLDER__" {
		return true
	}
	return reSecretHolder.MatchString(val)
}

func firstNonEmpty(vals ...string) string {
	for _, v := range vals {
		if v != "" {
			return v
		}
	}
	return ""
}

func secretVariants(secret string) []string {
	variants := []string{
		secret,
		url.QueryEscape(secret),
		url.PathEscape(secret),
		base64.StdEncoding.EncodeToString([]byte(secret)),
		base64.RawStdEncoding.EncodeToString([]byte(secret)),
		base64.URLEncoding.EncodeToString([]byte(secret)),
		base64.RawURLEncoding.EncodeToString([]byte(secret)),
	}
	if jb, err := json.Marshal(secret); err == nil && len(jb) >= 2 {
		if esc := string(jb[1 : len(jb)-1]); esc != "" && esc != secret {
			variants = append(variants, esc)
		}
	}
	return variants
}

func clampRunes(s string, maxRunes int) string {
	if maxRunes <= 0 || utf8.RuneCountInString(s) <= maxRunes {
		return s
	}
	var b strings.Builder
	count := 0
	for _, r := range s {
		if count >= maxRunes {
			break
		}
		b.WriteRune(r)
		count++
	}
	return b.String()
}

// ErrorCode maps compiler errors to stable machine-readable outcome codes.
func ErrorCode(err error) string {
	switch {
	case err == nil:
		return OutcomeCompiled
	case errors.Is(err, ErrEmptyRecording):
		return OutcomeEmptyRecording
	case errors.Is(err, ErrSecretInSkill):
		return "secret_rejected"
	case errors.Is(err, ErrInvalidDraft):
		return "invalid_draft"
	case errors.Is(err, ErrAlreadyClaimed):
		return "already_claimed"
	case errors.Is(err, ports.ErrNotFound):
		return "not_found"
	case errors.Is(err, ports.ErrConflict):
		return "conflict"
	case errors.Is(err, ports.ErrMissingAccount):
		return "missing_account"
	case errors.Is(err, ports.ErrInvalidInput):
		return "invalid_input"
	default:
		return "error"
	}
}
