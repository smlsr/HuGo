// Package modelrouter implements the deterministic offline fast model
// classifier double (`fake-router-fast`) for hugo-fakes (CR-010, CAP-MDL-FAKES,
// D-066; docs/spec/FIXTURES.md). It serves `/fake/router/classify` and wraps
// `/fake/llm` to provide deterministic classifier responses and fault-injection
// hooks (`?fault=inject_escalation|timeout|malformed|503`) with zero external
// network calls.
package modelrouter

import "time"

const (
	// ModelID is the canonical logical model name served by hugo-fakes for the
	// fast short-reasoning classifier ("JEV" / router_fast).
	ModelID = "fake-router-fast"

	// HeaderFakeFault allows callers to inject a deterministic fault via header
	// as an alternative to the `?fault=` query parameter.
	HeaderFakeFault = "X-Hugo-Fake-Fault"

	// FaultInjectEscalation returns a syntactically valid classification JSON
	// selecting an out-of-policy flagship model with max reasoning effort to
	// verify server-side clamping in CAP-MDL-SELECTOR and VER-INJECTION.
	FaultInjectEscalation = "inject_escalation"
	// FaultTimeout simulates an upstream classifier timeout (HTTP 504).
	FaultTimeout = "timeout"
	// FaultMalformed returns syntactically broken non-JSON assistant content so
	// callers exercise deterministic fallback_heuristic handling.
	FaultMalformed = "malformed"
	// FaultServiceUnavailable simulates an HTTP 503 upstream failure.
	FaultServiceUnavailable = "503"

	defaultCreatedUnix      int64 = 1700000000
	defaultPromptTokens           = 12
	defaultCompletionTokens       = 7
	maxRequestBodyBytes           = 4 << 20
	maxDelayFaultMillis           = 10000
	defaultTimeoutMaxWait         = 2 * time.Second
)

// Classification is the structured JSON contract returned by `fake-router-fast`.
type Classification struct {
	Target          string `json:"target"`
	ReasoningEffort string `json:"reasoning_effort"`
	Complexity      string `json:"complexity"`
	RationaleShort  string `json:"rationale_short"`
}

// ClassifyRequest is the JSON payload accepted by `POST /fake/router/classify`.
type ClassifyRequest struct {
	Mode                string   `json:"mode,omitempty"`
	ProfileInstructions string   `json:"profile_instructions,omitempty"`
	TaskExcerpt         string   `json:"task_excerpt,omitempty"`
	Prompt              string   `json:"prompt,omitempty"`
	PermittedCandidates []string `json:"permitted_candidates,omitempty"`
	FallbackModel       string   `json:"fallback_model,omitempty"`
}

// ClassifyResponse is the JSON payload returned by `POST /fake/router/classify`.
type ClassifyResponse struct {
	Model          string         `json:"model"`
	Source         string         `json:"source"`
	FixtureName    string         `json:"fixture_name,omitempty"`
	Classification Classification `json:"classification"`
}

// Config configures optional modelrouter.Handler behavior.
type Config struct {
	// TimeoutFaultMaxWait bounds how long `?fault=timeout` waits when the
	// caller supplies a context deadline. Defaults to 2s.
	TimeoutFaultMaxWait time.Duration
}
