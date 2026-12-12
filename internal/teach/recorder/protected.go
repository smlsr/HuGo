package recorder

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"time"
	"unicode"

	"github.com/chromedp/cdproto/input"
	"github.com/chromedp/cdproto/runtime"
	"github.com/chromedp/chromedp"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/codes"
	"go.opentelemetry.io/otel/trace"

	"github.com/hugo-ai/hugo/internal/telemetry"
	"github.com/hugo-ai/hugo/pkg/ports"
)

// ProtectedKeyEvent describes a keystroke or text chunk routed directly to the
// active browser page during Protected Input mode without being recorded in
// events.jsonl, logs, or traces (DESIGN §10.2).
type ProtectedKeyEvent struct {
	// Text is UTF-8 text inserted directly into the focused page element via
	// Input.insertText (or key events when Modifiers != 0). Never logged or recorded.
	Text string

	// Key is an optional DOM key name (e.g. "Enter", "Tab", "Backspace",
	// "Escape", "Delete", "ArrowLeft", "ArrowRight", "ArrowUp", "ArrowDown").
	Key string

	// Modifiers is an optional CDP modifier bitmask (Alt=1, Ctrl=2, Meta=4, Shift=8).
	Modifiers int64
}

// LogValue implements slog.LogValuer so ProtectedKeyEvent never leaks typed
// text or key names into structured logs.
func (ProtectedKeyEvent) LogValue() slog.Value {
	return slog.StringValue("[protected-input]")
}

type specialKeySpec struct {
	code   string
	key    string
	text   string
	vkCode int64
}

var protectedSpecialKeys = map[string]specialKeySpec{
	"Enter":      {code: "Enter", key: "Enter", text: "\r", vkCode: 13},
	"Tab":        {code: "Tab", key: "Tab", vkCode: 9},
	"Backspace":  {code: "Backspace", key: "Backspace", vkCode: 8},
	"Escape":     {code: "Escape", key: "Escape", vkCode: 27},
	"Delete":     {code: "Delete", key: "Delete", vkCode: 46},
	"ArrowLeft":  {code: "ArrowLeft", key: "ArrowLeft", vkCode: 37},
	"ArrowUp":    {code: "ArrowUp", key: "ArrowUp", vkCode: 38},
	"ArrowRight": {code: "ArrowRight", key: "ArrowRight", vkCode: 39},
	"ArrowDown":  {code: "ArrowDown", key: "ArrowDown", vkCode: 40},
	"Home":       {code: "Home", key: "Home", vkCode: 36},
	"End":        {code: "End", key: "End", vkCode: 35},
	"Space":      {code: "Space", key: " ", text: " ", vkCode: 32},
	" ":          {code: "Space", key: " ", text: " ", vkCode: 32},
}

// ProtectedInputActive reports whether Protected Input mode is currently
// suppressing event capture.
func (r *Recorder) ProtectedInputActive() bool {
	if r == nil {
		return false
	}
	return r.protected.Load()
}

// EnableProtectedInput enters Protected Input mode so subsequent keystrokes
// are routed directly to the page without recording them.
func (r *Recorder) EnableProtectedInput(ctx context.Context) error {
	return r.SetProtectedInput(ctx, true)
}

// DisableProtectedInput exits Protected Input mode and resumes normal event
// capture while keeping elements touched during protected mode marked sensitive.
func (r *Recorder) DisableProtectedInput(ctx context.Context) error {
	return r.SetProtectedInput(ctx, false)
}

// SetProtectedInput enables or disables Protected Input mode on both the Go
// recorder and the injected page script.
//
// When enabling, any cached pre-action screenshot frame is invalidated and the
// currently focused DOM element is permanently added to the page script's
// protected WeakSet so a later blur/change event cannot leak the typed secret.
// When disabling, the page script updates synchronously before the Go
// suppression flag clears so in-flight CDP notifications generated during
// protected typing are always dropped.
func (r *Recorder) SetProtectedInput(ctx context.Context, enabled bool) error {
	if r == nil {
		return fmt.Errorf("recorder: receiver is nil: %w", ports.ErrInvalidInput)
	}
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return err
	}

	r.protectedOpMu.Lock()
	defer r.protectedOpMu.Unlock()

	r.mu.Lock()
	if !r.started || r.stopped {
		r.mu.Unlock()
		return ErrNotRecording
	}
	tabCtx := r.tabCtx
	controlToken := r.controlToken
	acctID := r.accountID
	botID := r.botID
	sessionID := r.sessionID
	r.mu.Unlock()

	acctCtx := ports.WithAccount(ctx, acctID)
	acctCtx, span := r.tracer.Start(acctCtx, "teach.recorder.protected_input",
		trace.WithAttributes(
			attribute.String("account_id", acctID),
			attribute.String("bot_id", botID),
			attribute.String("session_id", sessionID),
			attribute.Bool("enabled", enabled),
		),
	)
	defer span.End()

	if enabled {
		// Synchronize with the page FIRST so any pre-protected inputs are
		// flushed and drained cleanly while the page immediately stops
		// capturing subsequent events and marks the focused element protected.
		if tabCtx != nil {
			if err := callPageControl(acctCtx, tabCtx, controlToken, "set_protected", true); err != nil {
				sanitized := sanitizeRecorderError(err, r.redactor)
				span.RecordError(sanitized)
				span.SetStatus(codes.Error, "protected_enable_failed")
				return fmt.Errorf("recorder: enable protected input on page: %w", sanitized)
			}
		}
		r.drainIngestBarrier(acctCtx)
		r.protected.Store(true)
		r.clearCachedFrame()
		r.logEvent(acctCtx, "protected_input_enabled")
		span.SetStatus(codes.Ok, "protected_input_enabled")
		return nil
	}

	// Synchronize with the page BEFORE clearing r.protected: CDP orders
	// Runtime.bindingCalled notifications ahead of the Runtime.evaluate reply,
	// so draining the ingest barrier guarantees all events emitted during
	// protected mode are discarded before capture resumes.
	if tabCtx != nil {
		if err := callPageControl(acctCtx, tabCtx, controlToken, "set_protected", false); err != nil &&
			!errors.Is(err, context.Canceled) && !errors.Is(err, ports.ErrBrowserSessionClosed) {
			sanitized := sanitizeRecorderError(err, r.redactor)
			span.RecordError(sanitized)
			span.SetStatus(codes.Error, "protected_disable_failed")
			return fmt.Errorf("recorder: disable protected input on page: %w", sanitized)
		}
	}
	r.drainIngestBarrier(acctCtx)
	r.clearCachedFrame()
	r.protected.Store(false)

	r.logEvent(acctCtx, "protected_input_disabled")
	span.SetStatus(codes.Ok, "protected_input_disabled")
	return nil
}

// SendProtectedText routes text directly to the focused element on the active
// browser page while Protected Input mode is enabled without recording any
// event, screenshot, or log containing text.
func (r *Recorder) SendProtectedText(ctx context.Context, text string) error {
	return r.SendProtectedInput(ctx, ProtectedKeyEvent{Text: text})
}

// SendProtectedKey routes a single special or modified keystroke directly to
// the active browser page while Protected Input mode is enabled without
// recording it.
func (r *Recorder) SendProtectedKey(ctx context.Context, key string, modifiers int64) error {
	return r.SendProtectedInput(ctx, ProtectedKeyEvent{Key: key, Modifiers: modifiers})
}

// SendProtectedInput dispatches ev directly to the active browser tab via CDP
// Input commands while Protected Input mode is active.
//
// Invariants:
//   - Fails closed with ErrNotRecording if recording is not active.
//   - Fails closed with ErrProtectedInputInactive if Protected Input mode has
//     not been enabled via SetProtectedInput / EnableProtectedInput.
//   - Registers non-empty text with the recording's live Redactor BEFORE
//     dispatching so the secret cannot leak even if the page copies it into
//     another DOM node or URL.
//   - Never writes any event to events.jsonl and never logs keystrokes.
func (r *Recorder) SendProtectedInput(ctx context.Context, ev ProtectedKeyEvent) error {
	if r == nil {
		return fmt.Errorf("recorder: receiver is nil: %w", ports.ErrInvalidInput)
	}
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if ev.Text == "" && strings.TrimSpace(ev.Key) == "" {
		return fmt.Errorf("recorder: protected input requires text or key: %w", ports.ErrInvalidInput)
	}

	r.protectedOpMu.Lock()
	defer r.protectedOpMu.Unlock()

	r.mu.Lock()
	if !r.started || r.stopped {
		r.mu.Unlock()
		return ErrNotRecording
	}
	if !r.protected.Load() {
		r.mu.Unlock()
		return ErrProtectedInputInactive
	}
	tabCtx := r.tabCtx
	controlToken := r.controlToken
	acctID := r.accountID
	r.mu.Unlock()

	if tabCtx == nil {
		return fmt.Errorf("recorder: browser tab context unavailable: %w", ports.ErrBrowserSessionClosed)
	}

	// Register the secret value in the live redactor BEFORE sending it to the
	// page so any downstream DOM echo, URL redirect, or error string is scrubbed.
	if ev.Text != "" {
		r.redactor.RegisterSecret(ev.Text)
	}

	// Re-affirm focused element protection in the page right before typing in
	// case focus moved since Protected Input mode was enabled.
	callCtx, cancel := deriveCallCtx(tabCtx, ctx, 5*time.Second)
	defer cancel()
	_ = callPageControl(callCtx, tabCtx, controlToken, "set_protected", true)

	if ev.Key != "" {
		if err := dispatchProtectedKey(callCtx, ev.Key, ev.Modifiers); err != nil {
			return fmt.Errorf("recorder: dispatch protected key: %w", sanitizeRecorderError(err, r.redactor))
		}
	}
	if ev.Text != "" {
		if err := dispatchProtectedText(callCtx, ev.Text, ev.Modifiers); err != nil {
			return fmt.Errorf("recorder: dispatch protected text: %w", sanitizeRecorderError(err, r.redactor))
		}
	}

	r.clearCachedFrame()
	r.protectedKeysSent.Add(1)
	r.logEvent(ports.WithAccount(ctx, acctID), "protected_input_dispatched")
	return nil
}

// WithProtectedInput enables Protected Input mode, invokes fn, and always
// disables Protected Input mode before returning.
func (r *Recorder) WithProtectedInput(ctx context.Context, fn func(ctx context.Context) error) error {
	if fn == nil {
		return fmt.Errorf("recorder: protected input callback is nil: %w", ports.ErrInvalidInput)
	}
	if err := r.EnableProtectedInput(ctx); err != nil {
		return err
	}
	runErr := fn(ctx)
	disableCtx := ctx
	if disableCtx == nil || disableCtx.Err() != nil {
		var cancel context.CancelFunc
		disableCtx, cancel = context.WithTimeout(context.Background(), 3*time.Second)
		defer cancel()
	}
	disableErr := r.DisableProtectedInput(disableCtx)
	if runErr != nil {
		return runErr
	}
	return disableErr
}

func dispatchProtectedText(ctx context.Context, text string, modifiers int64) error {
	if modifiers == 0 {
		_, err := chromedp.Call(ctx, input.InsertText, input.InsertTextParams{
			Text: text,
		})
		return err
	}
	for _, ch := range text {
		if err := dispatchSingleRuneKey(ctx, ch, modifiers); err != nil {
			return err
		}
	}
	return nil
}

func dispatchProtectedKey(ctx context.Context, key string, modifiers int64) error {
	if spec, ok := protectedSpecialKeys[key]; ok {
		down := input.DispatchKeyEventParams{
			Type:                  input.DispatchKeyEventTypeKeyDown,
			Modifiers:             modifiers,
			Key:                   spec.key,
			Code:                  spec.code,
			Text:                  spec.text,
			UnmodifiedText:        spec.text,
			WindowsVirtualKeyCode: spec.vkCode,
			NativeVirtualKeyCode:  spec.vkCode,
		}
		if _, err := chromedp.Call(ctx, input.DispatchKeyEvent, down); err != nil {
			return err
		}
		up := input.DispatchKeyEventParams{
			Type:                  input.DispatchKeyEventTypeKeyUp,
			Modifiers:             modifiers,
			Key:                   spec.key,
			Code:                  spec.code,
			WindowsVirtualKeyCode: spec.vkCode,
			NativeVirtualKeyCode:  spec.vkCode,
		}
		_, err := chromedp.Call(ctx, input.DispatchKeyEvent, up)
		return err
	}

	runes := []rune(key)
	if len(runes) == 1 {
		return dispatchSingleRuneKey(ctx, runes[0], modifiers)
	}

	down := input.DispatchKeyEventParams{
		Type:      input.DispatchKeyEventTypeKeyDown,
		Modifiers: modifiers,
		Key:       key,
	}
	if _, err := chromedp.Call(ctx, input.DispatchKeyEvent, down); err != nil {
		return err
	}
	up := input.DispatchKeyEventParams{
		Type:      input.DispatchKeyEventTypeKeyUp,
		Modifiers: modifiers,
		Key:       key,
	}
	_, err := chromedp.Call(ctx, input.DispatchKeyEvent, up)
	return err
}

func dispatchSingleRuneKey(ctx context.Context, r rune, modifiers int64) error {
	s := string(r)
	vk := int64(unicode.ToUpper(r))
	down := input.DispatchKeyEventParams{
		Type:                  input.DispatchKeyEventTypeKeyDown,
		Modifiers:             modifiers,
		Key:                   s,
		Text:                  s,
		UnmodifiedText:        s,
		WindowsVirtualKeyCode: vk,
		NativeVirtualKeyCode:  vk,
	}
	if _, err := chromedp.Call(ctx, input.DispatchKeyEvent, down); err != nil {
		return err
	}
	up := input.DispatchKeyEventParams{
		Type:                  input.DispatchKeyEventTypeKeyUp,
		Modifiers:             modifiers,
		Key:                   s,
		WindowsVirtualKeyCode: vk,
		NativeVirtualKeyCode:  vk,
	}
	_, err := chromedp.Call(ctx, input.DispatchKeyEvent, up)
	return err
}

func callPageControl(ctx, tabCtx context.Context, controlToken, cmd string, arg any) error {
	if tabCtx == nil || controlToken == "" {
		return nil
	}
	tokenJSON, err := json.Marshal(controlToken)
	if err != nil {
		return err
	}
	cmdJSON, err := json.Marshal(cmd)
	if err != nil {
		return err
	}
	argJSON, err := json.Marshal(arg)
	if err != nil {
		return err
	}
	expr := fmt.Sprintf(
		`typeof window.__hugoTeachControl === "function" ? window.__hugoTeachControl(%s, %s, %s) : false`,
		string(tokenJSON),
		string(cmdJSON),
		string(argJSON),
	)
	callCtx, cancel := deriveCallCtx(tabCtx, ctx, 2*time.Second)
	defer cancel()
	_, err = chromedp.Call(callCtx, runtime.Evaluate, runtime.EvaluateParams{
		Expression: expr,
	})
	return err
}

func sanitizeRecorderError(err error, redactor *Redactor) error {
	if err == nil {
		return nil
	}
	msg := err.Error()
	if redactor != nil {
		msg = redactor.ScrubText(msg)
	} else {
		msg = telemetry.ScrubString(msg, false)
	}
	if msg == err.Error() {
		return err
	}
	return errors.New(msg)
}
