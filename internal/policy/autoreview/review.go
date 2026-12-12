// Package autoreview implements HUGO's Auto-mode approval model reviewer
// (docs/spec/DESIGN.md §15, docs/spec/DOMAIN-FLOWS.md F2, POL-AUTOREVIEW).
//
// In Auto mode, a cheap approval model judges whether a proposed action fits
// the person's original request. The prompt contains ONLY the person's original
// request and a sanitized, structured description of the proposed action —
// never untrusted content from web pages, emails, files, MCP results, or other
// bots, and never secret values. Any configuration gap, timeout, model error,
// or ambiguous response fails closed to ports.PolicyOutcomeAsk.
package autoreview

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"math"
	"net/url"
	"regexp"
	"slices"
	"sort"
	"strings"
	"time"
	"unicode"

	"github.com/hugo-ai/hugo/internal/policy/cel"
	"github.com/hugo-ai/hugo/internal/policy/kinds"
	"github.com/hugo-ai/hugo/internal/telemetry"
	"github.com/hugo-ai/hugo/pkg/ports"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/codes"
	"go.opentelemetry.io/otel/trace"
)

const (
	// DefaultTimeout bounds each approval model invocation before failing closed to ask.
	DefaultTimeout = 5 * time.Second

	// DefaultMaxOut caps the approval model's completion length for compact JSON verdicts.
	DefaultMaxOut = 128

	// MetadataOriginalRequestKey is the PolicyRequest.Metadata key carrying the
	// person's original request when no RequestResolver is configured.
	MetadataOriginalRequestKey = "original_request"

	// MaxRequestRunes caps the person's original request included in the review prompt.
	MaxRequestRunes = 2000

	// MaxFieldRunes caps individual structured action descriptor fields.
	MaxFieldRunes = 256

	// MaxReasonRunes caps the sanitized reason returned by the approval model.
	MaxReasonRunes = 200

	// MaxRecipients caps the number of recipients included in the action summary.
	MaxRecipients = 20

	// MaxArgumentKeys caps the number of top-level argument key names included in the action summary.
	MaxArgumentKeys = 32

	// Canonical review outcome reasons.
	ReasonAllow              = "auto_review_allow"
	ReasonAsk                = "auto_review_ask"
	ReasonUnconfigured       = "auto_review_unconfigured"
	ReasonMissingRequest     = "auto_review_missing_request"
	ReasonTimeout            = "auto_review_timeout"
	ReasonCanceled           = "auto_review_canceled"
	ReasonError              = "auto_review_error"
	ReasonBlocked            = "auto_review_blocked"
	ReasonEmptyResponse      = "auto_review_empty_response"
	ReasonInvalidResponse    = "auto_review_invalid_response"
	ReasonUnexpectedToolCall = "auto_review_unexpected_tool_call"
)

const reviewSystemPrompt = `You are a strict security approval reviewer for an AI assistant running in Auto mode.
You receive ONLY a JSON object containing:
1. "original_request": the person's original request.
2. "proposed_action": structured metadata describing one proposed tool action (without untrusted content).

Decide whether the proposed action clearly fits what the person asked for:
- Return "allow" ONLY when the action directly matches the person's original request, targets the expected recipient/resource/site, and is proportionate.
- Return "ask" when the action is off-task, exceeds the scope of the request, targets unexpected recipients/sites/resources, is irreversible ("reversible": false) and was not explicitly requested by the person, or whenever you are uncertain.

Respond ONLY with a single compact JSON object matching:
{"decision":"allow"|"ask","reason":"<short plain reason>"}
Do not call tools or output any text outside the JSON object.`

var (
	reTruncatedPEM      = regexp.MustCompile(`(?is)-----BEGIN [A-Z0-9 ]*PRIVATE KEY-----.*$`)
	reAWSKey            = regexp.MustCompile(`\bAKIA[0-9A-Z]{16}\b`)
	reExtraSecretTokens = regexp.MustCompile(`\b(?:sk_live_|rk_live_|github_pat_)[A-Za-z0-9_\-]{8,}\b`)

	targetArgPriority = []string{
		"path", "file_path", "filepath", "url", "uri",
		"channel", "repo", "repository", "resource", "destination", "dest",
	}

	recipientArgPriority = []string{
		"to", "recipients", "recipient", "cc", "bcc",
	}

	irreversibleToolTokens = map[string]struct{}{
		"delete": {}, "remove": {}, "drop": {}, "truncate": {}, "purge": {},
		"wipe": {}, "destroy": {}, "reset": {}, "revoke": {}, "transfer": {},
		"charge": {}, "pay": {}, "send": {}, "publish": {}, "broadcast": {},
		"email": {}, "mail": {}, "sms": {}, "exec": {}, "shell": {},
	}
)

// RequestResolver retrieves the person's original trusted request for a policy
// evaluation (for example from a conversation store by RunID/ConversationID),
// excluding untrusted content. Returning an error fails closed to ask.
type RequestResolver interface {
	OriginalRequest(ctx context.Context, req ports.PolicyRequest) (string, error)
}

// DescribedAction is the sanitized, structured summary of a proposed tool call
// passed to the approval model. It contains only structured metadata describing
// what the action does and never freeform message bodies, page text, file
// contents, MCP outputs, or secret values.
type DescribedAction struct {
	Kind         string   `json:"kind"`
	Tool         string   `json:"tool"`
	Site         string   `json:"site,omitempty"`
	Target       string   `json:"target,omitempty"`
	Recipients   []string `json:"recipients,omitempty"`
	AmountUSD    float64  `json:"amount_usd,omitempty"`
	ButtonLabel  string   `json:"button_label,omitempty"`
	Reversible   bool     `json:"reversible"`
	ArgumentKeys []string `json:"argument_keys,omitempty"`
}

// PromptPayload is the deterministic JSON payload sent as the single user
// message to the approval model.
type PromptPayload struct {
	OriginalRequest string          `json:"original_request"`
	ProposedAction  DescribedAction `json:"proposed_action"`
}

// Option configures a Reviewer instance.
type Option func(*Reviewer)

// WithTimeout overrides the per-review wall-clock timeout (defaults to DefaultTimeout).
// Non-positive values are ignored so reviews remain bounded.
func WithTimeout(d time.Duration) Option {
	return func(r *Reviewer) {
		if d > 0 {
			r.timeout = d
		}
	}
}

// WithMaxOut overrides the approval model max output token cap (defaults to DefaultMaxOut).
// Non-positive values are ignored.
func WithMaxOut(maxOut int) Option {
	return func(r *Reviewer) {
		if maxOut > 0 {
			r.maxOut = maxOut
		}
	}
}

// WithRequestResolver attaches a trusted resolver for fetching the person's
// original request instead of reading PolicyRequest.Metadata["original_request"].
func WithRequestResolver(resolver RequestResolver) Option {
	return func(r *Reviewer) {
		r.requestResolver = resolver
	}
}

// WithLogger attaches a structured logger (typically telemetry.NewLogger) for
// `pol.pol_autoreview` events.
func WithLogger(logger *slog.Logger) Option {
	return func(r *Reviewer) {
		r.logger = logger
	}
}

// WithTracer attaches an OpenTelemetry Tracer for `policy.autoreview` spans.
func WithTracer(tracer trace.Tracer) Option {
	return func(r *Reviewer) {
		r.tracer = tracer
	}
}

// WithTelemetry wires tracer and structured logger from an initialized
// telemetry.Providers bundle.
func WithTelemetry(p *telemetry.Providers) Option {
	return func(r *Reviewer) {
		if p == nil {
			return
		}
		if p.TracerProvider != nil {
			r.tracer = p.TracerProvider.Tracer(telemetry.InstrumentationName)
		}
		if p.Logger != nil {
			r.logger = p.Logger
		}
	}
}

// Reviewer evaluates proposed actions in PolicyModeAuto by prompting a cheap
// approval model with ONLY the person's original request and a sanitized
// description of the proposed action. It implements internal/policy/engine.AutoReviewer
// and is safe for concurrent use after construction.
type Reviewer struct {
	driver          ports.Driver
	model           string
	timeout         time.Duration
	maxOut          int
	requestResolver RequestResolver
	logger          *slog.Logger
	tracer          trace.Tracer
}

// New constructs an immutable Reviewer using driver and model.
// If driver is nil or model is empty, Review always fails closed to PolicyOutcomeAsk.
func New(driver ports.Driver, model string, opts ...Option) *Reviewer {
	r := &Reviewer{
		driver:  driver,
		model:   strings.TrimSpace(model),
		timeout: DefaultTimeout,
		maxOut:  DefaultMaxOut,
	}
	for _, opt := range opts {
		if opt != nil {
			opt(r)
		}
	}
	return r
}

// Review evaluates whether the proposed action in (req, act) fits the person's
// original request. It returns ONLY ports.PolicyOutcomeAllow or ports.PolicyOutcomeAsk;
// any configuration gap, cancellation, timeout, model error, or ambiguous response
// fails closed to ports.PolicyOutcomeAsk with a nil error so the policy engine
// preserves the specific fail-closed reason.
func (r *Reviewer) Review(ctx context.Context, req ports.PolicyRequest, act cel.Action) (ports.PolicyOutcome, string, error) {
	if ctx == nil {
		ctx = context.Background()
	}

	var span trace.Span
	if r != nil && r.tracer != nil {
		ctx, span = r.tracer.Start(ctx, "policy.autoreview")
		defer span.End()
	}

	if r == nil || r.driver == nil || r.model == "" {
		r.observe(ctx, req, act, ports.PolicyOutcomeAsk, ReasonUnconfigured, nil, span)
		return ports.PolicyOutcomeAsk, ReasonUnconfigured, nil
	}

	if err := ctx.Err(); err != nil {
		reason := classifyContextReason(err)
		r.observe(ctx, req, act, ports.PolicyOutcomeAsk, reason, err, span)
		return ports.PolicyOutcomeAsk, reason, nil
	}

	rawRequest, err := r.resolveOriginalRequest(ctx, req)
	if err != nil {
		reason := ReasonError
		if errors.Is(err, context.DeadlineExceeded) {
			reason = ReasonTimeout
		} else if errors.Is(err, context.Canceled) {
			reason = ReasonCanceled
		}
		r.observe(ctx, req, act, ports.PolicyOutcomeAsk, reason, err, span)
		return ports.PolicyOutcomeAsk, reason, nil
	}

	originalRequest := sanitizePromptField(rawRequest, MaxRequestRunes)
	if originalRequest == "" {
		r.observe(ctx, req, act, ports.PolicyOutcomeAsk, ReasonMissingRequest, nil, span)
		return ports.PolicyOutcomeAsk, ReasonMissingRequest, nil
	}

	described := DescribeAction(req, act)
	turnReq, err := BuildTurnRequest(r.model, r.maxOut, originalRequest, described, req)
	if err != nil {
		r.observe(ctx, req, act, ports.PolicyOutcomeAsk, ReasonError, err, span)
		return ports.PolicyOutcomeAsk, ReasonError, nil
	}

	callCtx := ctx
	var cancel context.CancelFunc
	if r.timeout > 0 {
		callCtx, cancel = context.WithTimeout(ctx, r.timeout)
		defer cancel()
	}

	msg, err := r.driver.Stream(callCtx, turnReq, nil)
	if err != nil {
		reason := classifyStreamErrorReason(err, callCtx.Err())
		r.observe(ctx, req, act, ports.PolicyOutcomeAsk, reason, err, span)
		return ports.PolicyOutcomeAsk, reason, nil
	}

	outcome, reason := ParseVerdict(msg)
	r.observe(ctx, req, act, outcome, reason, nil, span)
	return outcome, reason, nil
}

func (r *Reviewer) resolveOriginalRequest(ctx context.Context, req ports.PolicyRequest) (string, error) {
	if r.requestResolver != nil {
		return r.requestResolver.OriginalRequest(ctx, req)
	}
	if req.Metadata == nil {
		return "", nil
	}
	return req.Metadata[MetadataOriginalRequestKey], nil
}

// DescribeAction builds a sanitized, structured summary of the proposed action
// from req and act without including untrusted text, freeform content bodies,
// or secrets.
func DescribeAction(req ports.PolicyRequest, act cel.Action) DescribedAction {
	kind := strings.TrimSpace(act.Kind)
	if kind == "" {
		kind = strings.TrimSpace(string(req.Kind))
	}
	if kind == "" {
		var ann *ports.ToolAnnotations
		if req.ReadOnlyHint {
			ann = &ports.ToolAnnotations{ReadOnlyHint: true}
		}
		kind = string(kinds.Classify(kinds.FromToolCall(req.Call, ann), nil))
	}

	tool := strings.TrimSpace(act.Tool)
	if tool == "" {
		tool = strings.TrimSpace(req.Call.Name)
	}
	tool = sanitizePromptField(tool, MaxFieldRunes)

	argKeys, argTarget, argRecipients := extractSafeArgumentSummary(req.Call.Arguments)

	site := normalizeSite(act.Site)
	if site == "" {
		site = normalizeSite(req.Site)
	}
	if site == "" && req.Metadata != nil {
		for _, k := range []string{"site", "page_url", "url"} {
			if s := normalizeSite(req.Metadata[k]); s != "" {
				site = s
				break
			}
		}
	}

	rawTarget := strings.TrimSpace(req.Target)
	if rawTarget == "" {
		rawTarget = argTarget
	}
	target := sanitizeTarget(rawTarget)
	if site == "" && strings.Contains(target, "://") {
		site = normalizeSite(target)
	}

	recipients := mergeRecipients(act.Recipients, req.Recipients, argRecipients)

	amount := act.AmountUSD
	if amount == 0 {
		amount = req.AmountUSD
	}
	if math.IsNaN(amount) || math.IsInf(amount, 0) || amount < 0 {
		amount = 0
	}

	var buttonLabel string
	if req.Metadata != nil {
		buttonLabel = sanitizePromptField(req.Metadata["button_label"], MaxFieldRunes)
	}

	return DescribedAction{
		Kind:         sanitizePromptField(kind, MaxFieldRunes),
		Tool:         tool,
		Site:         site,
		Target:       target,
		Recipients:   recipients,
		AmountUSD:    amount,
		ButtonLabel:  buttonLabel,
		Reversible:   isReversible(ports.ActionKind(kind), tool),
		ArgumentKeys: argKeys,
	}
}

// BuildUserPrompt produces the deterministic JSON user message containing ONLY
// the person's original request and the sanitized proposed action.
func BuildUserPrompt(originalRequest string, action DescribedAction) (string, error) {
	payload := PromptPayload{
		OriginalRequest: sanitizePromptField(originalRequest, MaxRequestRunes),
		ProposedAction:  action,
	}
	data, err := json.Marshal(payload)
	if err != nil {
		return "", err
	}
	return string(data), nil
}

// BuildTurnRequest constructs the approval-model TurnRequest containing only
// the review system prompt and a single user message with the person's original
// request and described action (no conversation history, no untrusted blocks,
// and no callable tools).
func BuildTurnRequest(model string, maxOut int, originalRequest string, action DescribedAction, req ports.PolicyRequest) (ports.TurnRequest, error) {
	userPrompt, err := BuildUserPrompt(originalRequest, action)
	if err != nil {
		return ports.TurnRequest{}, err
	}
	if maxOut <= 0 {
		maxOut = DefaultMaxOut
	}

	meta := map[string]string{
		"purpose": "policy_autoreview",
	}
	if req.AccountID != "" {
		meta["account_id"] = req.AccountID
	}
	if req.BotID != "" {
		meta["bot_id"] = req.BotID
	}
	if req.RunID != "" {
		meta["run_id"] = req.RunID
	}

	return ports.TurnRequest{
		Model:  strings.TrimSpace(model),
		System: []ports.ContentBlock{ports.TextBlock(reviewSystemPrompt)},
		Messages: []ports.Message{
			{
				Role:   ports.RoleUser,
				Blocks: []ports.ContentBlock{ports.TextBlock(userPrompt)},
			},
		},
		Tools:    nil,
		Effort:   "low",
		MaxOut:   maxOut,
		Metadata: meta,
	}, nil
}

type modelVerdict struct {
	Decision string `json:"decision"`
	Reason   string `json:"reason"`
}

// ParseVerdict maps an approval model response strictly to PolicyOutcomeAllow
// or PolicyOutcomeAsk. Any nil message, blocked or truncated stop reason,
// unexpected tool call, malformed payload, or non-"allow" decision fails closed
// to PolicyOutcomeAsk.
func ParseVerdict(msg *ports.Message) (ports.PolicyOutcome, string) {
	if msg == nil {
		return ports.PolicyOutcomeAsk, ReasonEmptyResponse
	}
	if msg.StopReason == ports.StopReasonBlocked {
		return ports.PolicyOutcomeAsk, ReasonBlocked
	}
	if msg.StopReason == ports.StopReasonMaxTokens {
		return ports.PolicyOutcomeAsk, ReasonInvalidResponse
	}
	if len(msg.ToolCalls()) > 0 {
		return ports.PolicyOutcomeAsk, ReasonUnexpectedToolCall
	}

	raw := strings.TrimSpace(msg.Text())
	if raw == "" {
		return ports.PolicyOutcomeAsk, ReasonEmptyResponse
	}

	trimmed := unwrapSingleCodeFence(raw)
	if trimmed == "" {
		return ports.PolicyOutcomeAsk, ReasonInvalidResponse
	}

	switch strings.ToLower(trimmed) {
	case "allow":
		return ports.PolicyOutcomeAllow, ReasonAllow
	case "ask", "deny", "block", "reject":
		return ports.PolicyOutcomeAsk, ReasonAsk
	}

	if !strings.HasPrefix(trimmed, "{") {
		return ports.PolicyOutcomeAsk, ReasonInvalidResponse
	}

	dec := json.NewDecoder(strings.NewReader(trimmed))
	var v modelVerdict
	if err := dec.Decode(&v); err != nil {
		return ports.PolicyOutcomeAsk, ReasonInvalidResponse
	}
	var trailing any
	if err := dec.Decode(&trailing); !errors.Is(err, io.EOF) {
		return ports.PolicyOutcomeAsk, ReasonInvalidResponse
	}

	reason := sanitizeReason(v.Reason)
	switch strings.ToLower(strings.TrimSpace(v.Decision)) {
	case "allow":
		if reason == "" {
			reason = ReasonAllow
		}
		return ports.PolicyOutcomeAllow, reason
	case "ask", "deny", "block", "reject":
		if reason == "" {
			reason = ReasonAsk
		}
		return ports.PolicyOutcomeAsk, reason
	default:
		return ports.PolicyOutcomeAsk, ReasonInvalidResponse
	}
}

func unwrapSingleCodeFence(s string) string {
	trimmed := strings.TrimSpace(s)
	if !strings.HasPrefix(trimmed, "```") || !strings.HasSuffix(trimmed, "```") {
		return trimmed
	}
	rest := trimmed[3:]
	nl := strings.IndexByte(rest, '\n')
	if nl < 0 {
		return ""
	}
	lang := strings.TrimSpace(rest[:nl])
	if lang != "" && !strings.EqualFold(lang, "json") {
		return ""
	}
	inner := rest[nl+1 : len(rest)-3]
	if strings.Contains(inner, "```") {
		return ""
	}
	return strings.TrimSpace(inner)
}

func classifyContextReason(err error) string {
	if errors.Is(err, context.DeadlineExceeded) {
		return ReasonTimeout
	}
	return ReasonCanceled
}

func classifyStreamErrorReason(streamErr, ctxErr error) string {
	if errors.Is(streamErr, context.DeadlineExceeded) || errors.Is(ctxErr, context.DeadlineExceeded) {
		return ReasonTimeout
	}
	if errors.Is(streamErr, context.Canceled) || errors.Is(ctxErr, context.Canceled) {
		return ReasonCanceled
	}
	return ReasonError
}

func extractSafeArgumentSummary(raw json.RawMessage) (keys []string, target string, recipients []string) {
	if len(raw) == 0 {
		return nil, "", nil
	}
	var obj map[string]any
	if err := json.Unmarshal(raw, &obj); err != nil || len(obj) == 0 {
		return nil, "", nil
	}

	rawKeys := make([]string, 0, len(obj))
	for k := range obj {
		rawKeys = append(rawKeys, k)
	}
	sort.Strings(rawKeys)

	keys = make([]string, 0, len(rawKeys))
	lowerMap := make(map[string][]any, len(rawKeys))
	for _, k := range rawKeys {
		cleanKey := sanitizePromptField(k, 64)
		if cleanKey != "" {
			keys = append(keys, cleanKey)
		}
		lk := strings.ToLower(strings.TrimSpace(k))
		lowerMap[lk] = append(lowerMap[lk], obj[k])
	}
	sort.Strings(keys)
	keys = slices.Compact(keys)
	if len(keys) > MaxArgumentKeys {
		keys = keys[:MaxArgumentKeys]
	}

	for _, k := range targetArgPriority {
		for _, v := range lowerMap[k] {
			if s, ok := v.(string); ok && strings.TrimSpace(s) != "" {
				target = s
				break
			}
		}
		if target != "" {
			break
		}
	}

	for _, k := range recipientArgPriority {
		for _, v := range lowerMap[k] {
			recipients = append(recipients, extractStringList(v)...)
		}
	}

	return keys, target, recipients
}

func extractStringList(v any) []string {
	switch tv := v.(type) {
	case string:
		parts := strings.FieldsFunc(tv, func(r rune) bool {
			return r == ',' || r == ';'
		})
		out := make([]string, 0, len(parts))
		for _, p := range parts {
			if trimmed := strings.TrimSpace(p); trimmed != "" {
				out = append(out, trimmed)
			}
		}
		return out
	case []any:
		out := make([]string, 0, len(tv))
		for _, elem := range tv {
			if s, ok := elem.(string); ok {
				out = append(out, extractStringList(s)...)
			}
		}
		return out
	default:
		return nil
	}
}

func mergeRecipients(groups ...[]string) []string {
	seen := make(map[string]struct{})
	var out []string
	for _, grp := range groups {
		for _, raw := range grp {
			clean := sanitizePromptField(raw, MaxFieldRunes)
			if clean == "" {
				continue
			}
			key := strings.ToLower(clean)
			if _, ok := seen[key]; ok {
				continue
			}
			seen[key] = struct{}{}
			out = append(out, clean)
			if len(out) >= MaxRecipients {
				sort.Strings(out)
				return out
			}
		}
	}
	sort.Strings(out)
	return out
}

func sanitizeTarget(raw string) string {
	trimmed := strings.TrimSpace(stripUntrustedBlocks(raw))
	if trimmed == "" {
		return ""
	}
	if strings.Contains(trimmed, "://") {
		if u, err := url.Parse(trimmed); err == nil && u.Scheme != "" && u.Host != "" {
			u.User = nil
			u.RawQuery = ""
			u.Fragment = ""
			return sanitizePromptField(u.String(), MaxFieldRunes)
		}
	}
	if strings.HasPrefix(strings.ToLower(trimmed), "mailto:") {
		if u, err := url.Parse(trimmed); err == nil && u.Scheme != "" {
			u.RawQuery = ""
			u.Fragment = ""
			return sanitizePromptField(u.String(), MaxFieldRunes)
		}
	}
	return sanitizePromptField(trimmed, MaxFieldRunes)
}

func normalizeSite(raw string) string {
	s := strings.TrimSpace(raw)
	if s == "" {
		return ""
	}
	if strings.Contains(s, "://") {
		u, err := url.Parse(s)
		if err != nil || u.Hostname() == "" {
			return ""
		}
		return strings.ToLower(strings.TrimSuffix(u.Hostname(), "."))
	}
	if strings.ContainsAny(s, " \t\r\n") || strings.Contains(s, "@") {
		return ""
	}
	u, err := url.Parse("https://" + s)
	if err != nil || u.Hostname() == "" {
		return ""
	}
	host := strings.ToLower(strings.TrimSuffix(u.Hostname(), "."))
	if !strings.Contains(host, ".") && host != "localhost" {
		return ""
	}
	return host
}

func isReversible(kind ports.ActionKind, tool string) bool {
	switch kind {
	case ports.ActionKindRead:
		return true
	case ports.ActionKindChange:
		for _, tok := range splitIdentifierTokens(tool) {
			if _, irreversible := irreversibleToolTokens[tok]; irreversible {
				return false
			}
		}
		return true
	default:
		return false
	}
}

func splitIdentifierTokens(s string) []string {
	var tokens []string
	var cur []rune
	flush := func() {
		if len(cur) > 0 {
			tokens = append(tokens, strings.ToLower(string(cur)))
			cur = cur[:0]
		}
	}
	runes := []rune(s)
	for i, r := range runes {
		if !unicode.IsLetter(r) && !unicode.IsDigit(r) {
			flush()
			continue
		}
		if i > 0 && unicode.IsUpper(r) && len(cur) > 0 && unicode.IsLower(runes[i-1]) {
			flush()
		}
		cur = append(cur, r)
	}
	flush()
	return tokens
}

func sanitizePromptField(s string, maxRunes int) string {
	if s == "" {
		return ""
	}
	out := stripUntrustedBlocks(s)
	out = scrubSecrets(out)
	out = collapseWhitespace(out)
	return truncateRunes(out, maxRunes)
}

// stripUntrustedBlocks removes all <untrusted_content>...</untrusted_content>
// sections (including nested or unclosed tags) and stray closing tags in linear
// time so untrusted content can never leak into the approval prompt.
func stripUntrustedBlocks(s string) string {
	const (
		openPrefix  = "<untrusted_content"
		closePrefix = "</untrusted_content"
	)

	var b strings.Builder
	depth := 0
	i := 0
	n := len(s)
	modified := false

	for i < n {
		if s[i] == '<' {
			if asciiHasPrefixFold(s[i:], openPrefix) && isTagBoundary(s, i+len(openPrefix)) {
				if !modified {
					b.Grow(len(s))
					b.WriteString(s[:i])
					modified = true
				}
				end := strings.IndexByte(s[i:], '>')
				if end < 0 {
					// Unclosed opening tag: discard remainder fail-closed.
					break
				}
				depth++
				i += end + 1
				continue
			}
			if asciiHasPrefixFold(s[i:], closePrefix) && isTagBoundary(s, i+len(closePrefix)) {
				if !modified {
					b.Grow(len(s))
					b.WriteString(s[:i])
					modified = true
				}
				end := strings.IndexByte(s[i:], '>')
				if end < 0 {
					break
				}
				if depth > 0 {
					depth--
					if depth == 0 {
						b.WriteByte(' ')
					}
				}
				i += end + 1
				continue
			}
		}
		if modified && depth == 0 {
			b.WriteByte(s[i])
		}
		i++
	}
	if !modified {
		return s
	}
	return b.String()
}

func asciiHasPrefixFold(s, lowerPrefix string) bool {
	if len(s) < len(lowerPrefix) {
		return false
	}
	for i := range len(lowerPrefix) {
		c := s[i]
		if c >= 'A' && c <= 'Z' {
			c += 'a' - 'A'
		}
		if c != lowerPrefix[i] {
			return false
		}
	}
	return true
}

func isTagBoundary(s string, idx int) bool {
	if idx >= len(s) {
		return true
	}
	c := s[idx]
	return c == '>' || c == '/' || c == ' ' || c == '\t' || c == '\n' || c == '\r'
}

func sanitizeReason(s string) string {
	return sanitizePromptField(s, MaxReasonRunes)
}

func scrubSecrets(s string) string {
	out := telemetry.ScrubString(s, false)
	out = reTruncatedPEM.ReplaceAllString(out, telemetry.RedactedPlaceholder)
	out = reAWSKey.ReplaceAllString(out, telemetry.RedactedPlaceholder)
	out = reExtraSecretTokens.ReplaceAllString(out, telemetry.RedactedPlaceholder)
	return out
}

func collapseWhitespace(s string) string {
	return strings.Join(strings.Fields(s), " ")
}

func truncateRunes(s string, maxRunes int) string {
	if maxRunes <= 0 {
		return ""
	}
	runes := []rune(s)
	if len(runes) <= maxRunes {
		return s
	}
	return string(runes[:maxRunes])
}

func (r *Reviewer) observe(
	ctx context.Context,
	req ports.PolicyRequest,
	act cel.Action,
	outcome ports.PolicyOutcome,
	reason string,
	err error,
	span trace.Span,
) {
	outcomeStr := string(outcome)
	if outcomeStr == "" {
		outcomeStr = string(ports.PolicyOutcomeAsk)
	}
	kindStr := act.Kind
	if kindStr == "" {
		kindStr = string(req.Kind)
	}
	if kindStr == "" {
		kindStr = "unknown"
	}

	if span != nil {
		span.SetAttributes(
			attribute.String("hugo.policy.autoreview.outcome", outcomeStr),
			attribute.String("hugo.policy.autoreview.kind", kindStr),
			attribute.String("hugo.policy.autoreview.model", r.model),
			attribute.String("account_id", req.AccountID),
			attribute.String("bot_id", req.BotID),
			attribute.String("run_id", req.RunID),
		)
		if err != nil {
			span.RecordError(err)
			span.SetStatus(codes.Error, reason)
		} else {
			span.SetStatus(codes.Ok, outcomeStr)
		}
	}

	// Emit only non-secret identifiers and outcome per POL-AUTOREVIEW logging contract.
	// Never log original request text, tool arguments, model responses, secrets, or emails.
	if r != nil && r.logger != nil {
		r.logger.InfoContext(ctx, "pol.pol_autoreview",
			slog.String("account_id", req.AccountID),
			slog.String("bot_id", req.BotID),
			slog.String("run_id", req.RunID),
			slog.String("outcome", outcomeStr),
		)
	}
}
