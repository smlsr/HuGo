// Package audit implements HUGO's pre-dispatch hash-chained audit recorder for
// every policy decision and tool action (docs/spec/DOMAIN-FLOWS.md F2,
// docs/spec/DESIGN.md §15, ticket POL-AUDIT).
//
// Every side effect MUST have its audit row durably appended to the account's
// hash chain before the tool handler runs. If the audit append fails, the
// recorder fails closed with ErrAuditUnavailable (`audit_unavailable`) and
// refuses to dispatch the tool call.
package audit

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/url"
	"regexp"
	"slices"
	"sort"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/hugo-ai/hugo/internal/store/approvals"
	"github.com/hugo-ai/hugo/internal/telemetry"
	"github.com/hugo-ai/hugo/pkg/ports"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/codes"
	"go.opentelemetry.io/otel/trace"
)

const (
	// ErrCodeAuditUnavailable is the canonical run failure code emitted when
	// pre-dispatch audit persistence fails (POL-AUDIT AC-2).
	ErrCodeAuditUnavailable = "audit_unavailable"

	// RedactedContentPlaceholder replaces redacted message content in audit fields.
	RedactedContentPlaceholder = "[REDACTED_CONTENT]"

	maxTargetRunes = 512
)

// ErrAuditUnavailable is returned whenever the audit chain cannot durably
// record a decision or action. Callers MUST treat it as fail-closed and MUST
// NOT dispatch the tool call.
var ErrAuditUnavailable = errors.New(ErrCodeAuditUnavailable)

// UnavailableError wraps an underlying audit persistence failure with
// ErrAuditUnavailable and exposes the canonical `audit_unavailable` error code.
type UnavailableError struct {
	Cause error
}

// Code returns ErrCodeAuditUnavailable (`audit_unavailable`).
func (e *UnavailableError) Code() string { return ErrCodeAuditUnavailable }

// Error returns a secret-scrubbed failure message prefixed with `audit_unavailable`.
func (e *UnavailableError) Error() string {
	if e == nil || e.Cause == nil {
		return ErrCodeAuditUnavailable
	}
	return ErrCodeAuditUnavailable + ": " + RedactString(e.Cause.Error())
}

// Unwrap returns ErrAuditUnavailable so errors.Is(err, ErrAuditUnavailable) is true.
func (e *UnavailableError) Unwrap() []error {
	if e == nil {
		return nil
	}
	if e.Cause == nil {
		return []error{ErrAuditUnavailable}
	}
	return []error{ErrAuditUnavailable, e.Cause}
}

// ErrorCode returns ErrCodeAuditUnavailable when err represents an audit
// persistence failure, or empty string otherwise.
func ErrorCode(err error) string {
	if errors.Is(err, ErrAuditUnavailable) {
		return ErrCodeAuditUnavailable
	}
	return ""
}

// Chain is the append-only hash-chained audit persistence contract satisfied by
// *approvals.AuditChain (DB-APPROVALS) and test doubles.
type Chain interface {
	Append(ctx context.Context, ev approvals.AuditEvent) (approvals.AuditEvent, error)
	Verify(ctx context.Context, accountID string) error
}

var _ Chain = (*approvals.AuditChain)(nil)

// Entry describes one policy decision or action to record in `audit_events`.
type Entry struct {
	// AccountID scopes the audit row to the owning tenant. If ctx also carries
	// an account ID, they must match.
	AccountID string
	// At overrides the event timestamp when non-zero; otherwise the recorder's
	// clock is used.
	At time.Time
	// Actor identifies who initiated or performed the decision/action
	// (e.g. "bot:<id>", "user:<id>", "person", "routine").
	Actor string
	// BotID identifies the bot involved (optional; <= 26 chars).
	BotID string
	// RunID identifies the active run (optional; <= 26 chars).
	RunID string
	// Tool is the tool or action name (persisted as audit_events.action).
	Tool string
	// Kind is the classified ActionKind (persisted as audit_events.kind).
	Kind ports.ActionKind
	// Target describes the destination/resource (persisted as audit_events.target
	// after redacting secrets and message content).
	Target string
	// RuleID identifies the policy rule that decided, if any.
	RuleID string
	// Outcome records the decision or action outcome (e.g. "allow", "ask", "deny",
	// "allowed", "denied", "approval_denied").
	Outcome string
	// Secrets supplies additional runtime secret values to scrub from all
	// recorded text fields before persistence.
	Secrets []string
}

// Option configures a Recorder.
type Option func(*Recorder)

// WithClock overrides the clock used for audit timestamps.
func WithClock(clock ports.Clock) Option {
	return func(r *Recorder) {
		if clock != nil {
			r.clock = clock
		}
	}
}

// WithLogger attaches a structured logger (typically telemetry.NewLogger) for
// `pol.pol_audit` log events.
func WithLogger(logger *slog.Logger) Option {
	return func(r *Recorder) {
		r.logger = logger
	}
}

// WithTracer attaches an OpenTelemetry Tracer for `policy.audit.record` spans.
func WithTracer(tracer trace.Tracer) Option {
	return func(r *Recorder) {
		r.tracer = tracer
	}
}

// WithTelemetry wires the structured logger and tracer from an initialized
// telemetry.Providers bundle.
func WithTelemetry(p *telemetry.Providers) Option {
	return func(r *Recorder) {
		if p == nil {
			return
		}
		if p.Logger != nil {
			r.logger = p.Logger
		}
		if p.TracerProvider != nil {
			r.tracer = p.TracerProvider.Tracer(telemetry.InstrumentationName)
		}
	}
}

// WithKnownSecrets registers static runtime secret values that MUST be scrubbed
// (raw, URL-encoded, and base64-encoded) from every recorded audit row.
func WithKnownSecrets(secrets ...string) Option {
	return func(r *Recorder) {
		for _, s := range secrets {
			if s != "" {
				r.knownSecrets = append(r.knownSecrets, s)
			}
		}
	}
}

// Recorder writes redacted, hash-chained audit rows for every policy decision
// and tool action before dispatch. It satisfies internal/policy/engine.AuditWriter
// via RecordDecision and is safe for concurrent use after construction.
type Recorder struct {
	chain        Chain
	clock        ports.Clock
	logger       *slog.Logger
	tracer       trace.Tracer
	knownSecrets []string
}

// New constructs a Recorder backed by chain. A nil chain is permitted at
// construction time but fails closed with ErrAuditUnavailable on every write.
func New(chain Chain, opts ...Option) *Recorder {
	r := &Recorder{
		chain: chain,
		clock: ports.RealClock{},
	}
	for _, opt := range opts {
		if opt != nil {
			opt(r)
		}
	}
	return r
}

// Record appends one redacted audit row to the account's hash chain.
// Any persistence or validation failure returns *UnavailableError wrapping
// ErrAuditUnavailable (`audit_unavailable`).
func (r *Recorder) Record(ctx context.Context, entry Entry) (approvals.AuditEvent, error) {
	if ctx == nil {
		ctx = context.Background()
	}

	var span trace.Span
	if r != nil && r.tracer != nil {
		ctx, span = r.tracer.Start(ctx, "policy.audit.record")
		defer span.End()
	}

	if r == nil || r.chain == nil {
		err := &UnavailableError{Cause: errors.New("audit chain is not configured")}
		r.observe(ctx, accountForLog(ctx, entry.AccountID), entry.BotID, entry.RunID, ErrCodeAuditUnavailable, span, err)
		return approvals.AuditEvent{}, err
	}

	if err := ctx.Err(); err != nil {
		uErr := &UnavailableError{Cause: err}
		r.observe(ctx, accountForLog(ctx, entry.AccountID), entry.BotID, entry.RunID, ErrCodeAuditUnavailable, span, uErr)
		return approvals.AuditEvent{}, uErr
	}

	acct, appendCtx, err := resolveAccount(ctx, entry.AccountID)
	if err != nil {
		uErr := &UnavailableError{Cause: err}
		r.observe(ctx, accountForLog(ctx, entry.AccountID), entry.BotID, entry.RunID, ErrCodeAuditUnavailable, span, uErr)
		return approvals.AuditEvent{}, uErr
	}

	secrets := r.mergeSecrets(entry.Secrets)

	actor := sanitizeSingleLine(redactWithSecrets(strings.TrimSpace(entry.Actor), secrets))
	if actor == "" {
		actor = defaultActor(entry.BotID, "")
	}

	action := sanitizeSingleLine(redactWithSecrets(strings.TrimSpace(entry.Tool), secrets))
	if action == "" {
		uErr := &UnavailableError{Cause: fmt.Errorf("%w: tool/action is required", ports.ErrInvalidInput)}
		r.observe(ctx, acct, entry.BotID, entry.RunID, ErrCodeAuditUnavailable, span, uErr)
		return approvals.AuditEvent{}, uErr
	}

	outcome := sanitizeSingleLine(redactWithSecrets(strings.TrimSpace(entry.Outcome), secrets))
	if outcome == "" {
		uErr := &UnavailableError{Cause: fmt.Errorf("%w: outcome is required", ports.ErrInvalidInput)}
		r.observe(ctx, acct, entry.BotID, entry.RunID, ErrCodeAuditUnavailable, span, uErr)
		return approvals.AuditEvent{}, uErr
	}

	at := entry.At
	if at.IsZero() {
		at = r.clock.Now().UTC()
	} else {
		at = at.UTC()
	}

	ev := approvals.AuditEvent{
		AccountID: acct,
		At:        at,
		Actor:     actor,
		BotID:     optionalString(strings.TrimSpace(entry.BotID)),
		RunID:     optionalString(strings.TrimSpace(entry.RunID)),
		Action:    action,
		Kind:      optionalString(sanitizeSingleLine(redactWithSecrets(string(entry.Kind), secrets))),
		Target:    optionalString(redactTarget(entry.Target, secrets)),
		RuleID:    optionalString(sanitizeSingleLine(redactWithSecrets(strings.TrimSpace(entry.RuleID), secrets))),
		Outcome:   outcome,
	}

	persisted, err := r.chain.Append(appendCtx, ev)
	if err != nil {
		uErr := &UnavailableError{Cause: err}
		r.observe(ctx, acct, entry.BotID, entry.RunID, ErrCodeAuditUnavailable, span, uErr)
		return approvals.AuditEvent{}, uErr
	}

	r.observe(ctx, acct, derefString(persisted.BotID), derefString(persisted.RunID), persisted.Outcome, span, nil)
	return persisted, nil
}

// RecordDecision satisfies internal/policy/engine.AuditWriter, persisting every
// policy decision through the hash-chain append before Engine.Decide returns.
func (r *Recorder) RecordDecision(ctx context.Context, req ports.PolicyRequest, decision ports.PolicyDecision) error {
	kind := decision.Kind
	if kind == "" {
		kind = req.Kind
	}
	tool := strings.TrimSpace(req.Call.Name)
	if tool == "" {
		tool = "unknown_tool"
	}
	outcome := strings.TrimSpace(string(decision.Outcome))
	if outcome == "" {
		outcome = string(ports.PolicyOutcomeDeny)
	}

	entry := Entry{
		AccountID: req.AccountID,
		Actor:     actorFromRequest(req),
		BotID:     req.BotID,
		RunID:     req.RunID,
		Tool:      tool,
		Kind:      kind,
		Target:    targetFromRequest(req),
		RuleID:    decision.RuleID,
		Outcome:   outcome,
	}
	_, err := r.Record(ctx, entry)
	return err
}

// RecordAndDispatch writes the audit row to the hash chain BEFORE invoking
// handler. If the audit append fails, handler is NEVER called and the method
// returns ErrAuditUnavailable (`audit_unavailable`). If entry.Outcome is not an
// allow outcome ("allow" or "allowed"), the audit row is still written and
// handler is NOT invoked.
func (r *Recorder) RecordAndDispatch(ctx context.Context, entry Entry, handler func(ctx context.Context) error) (approvals.AuditEvent, error) {
	ev, err := r.Record(ctx, entry)
	if err != nil {
		return approvals.AuditEvent{}, err
	}
	if !isAllowedOutcome(ev.Outcome) {
		return ev, nil
	}
	if handler == nil {
		return ev, nil
	}
	if err := handler(ctx); err != nil {
		return ev, err
	}
	return ev, nil
}

// Verify checks the full hash-chain integrity for accountID.
func (r *Recorder) Verify(ctx context.Context, accountID string) error {
	if r == nil || r.chain == nil {
		return &UnavailableError{Cause: errors.New("audit chain is not configured")}
	}
	if ctx == nil {
		ctx = context.Background()
	}
	return r.chain.Verify(ctx, accountID)
}

func (r *Recorder) observe(ctx context.Context, accountID, botID, runID, outcome string, span trace.Span, err error) {
	if span != nil {
		span.SetAttributes(
			attribute.String("hugo.policy.audit.outcome", outcome),
			attribute.String("account_id", accountID),
			attribute.String("bot_id", botID),
			attribute.String("run_id", runID),
		)
		if err != nil {
			span.SetStatus(codes.Error, ErrCodeAuditUnavailable)
		} else {
			span.SetStatus(codes.Ok, "ok")
		}
	}

	if r == nil || r.logger == nil {
		return
	}
	// Emit only non-secret identifiers and outcome per POL-AUDIT logging spec.
	// Never log tokens, secrets, passwords, message content, or email on auth refusal.
	level := slog.LevelInfo
	if err != nil {
		level = slog.LevelError
	}
	r.logger.LogAttrs(ctx, level, "pol.pol_audit",
		slog.String("account_id", accountID),
		slog.String("bot_id", botID),
		slog.String("run_id", runID),
		slog.String("outcome", outcome),
	)
}

func (r *Recorder) mergeSecrets(extra []string) []string {
	if len(r.knownSecrets) == 0 && len(extra) == 0 {
		return nil
	}
	out := make([]string, 0, len(r.knownSecrets)+len(extra))
	for _, s := range r.knownSecrets {
		if s != "" {
			out = append(out, s)
		}
	}
	for _, s := range extra {
		if s != "" {
			out = append(out, s)
		}
	}
	return out
}

func resolveAccount(ctx context.Context, entryAccountID string) (string, context.Context, error) {
	entryAcct := strings.TrimSpace(entryAccountID)
	ctxAcct, hasCtxAcct := ports.AccountFromContext(ctx)
	ctxAcct = strings.TrimSpace(ctxAcct)

	switch {
	case hasCtxAcct && ctxAcct != "":
		if entryAcct != "" && entryAcct != ctxAcct {
			return "", ctx, fmt.Errorf("%w: account mismatch", ports.ErrConflict)
		}
		return ctxAcct, ctx, nil
	case entryAcct != "":
		return entryAcct, ports.WithAccount(ctx, entryAcct), nil
	default:
		return "", ctx, ports.ErrMissingAccount
	}
}

func accountForLog(ctx context.Context, entryAccountID string) string {
	if ctxAcct, ok := ports.AccountFromContext(ctx); ok && strings.TrimSpace(ctxAcct) != "" {
		return strings.TrimSpace(ctxAcct)
	}
	return strings.TrimSpace(entryAccountID)
}

func isAllowedOutcome(outcome string) bool {
	switch strings.ToLower(strings.TrimSpace(outcome)) {
	case "allow", "allowed":
		return true
	default:
		return false
	}
}

func actorFromRequest(req ports.PolicyRequest) string {
	if req.Metadata != nil {
		if actor := strings.TrimSpace(req.Metadata["actor"]); actor != "" {
			return actor
		}
	}
	return defaultActor(req.BotID, req.Origin)
}

func defaultActor(botID, origin string) string {
	botID = strings.TrimSpace(botID)
	origin = strings.TrimSpace(origin)
	switch {
	case botID != "" && origin != "":
		return origin + ":bot:" + botID
	case botID != "":
		return "bot:" + botID
	case origin != "":
		return origin
	default:
		return "system"
	}
}

// safeTargetArgKeys enumerates the ONLY argument keys eligible for target
// extraction from PolicyRequest.Call.Arguments. Message-body and secret keys
// are intentionally excluded.
var safeTargetArgKeys = []string{
	"target",
	"url",
	"site",
	"host",
	"path",
	"file",
	"file_path",
	"filepath",
	"destination",
	"dest",
	"channel",
	"channel_id",
	"to",
	"recipient",
	"recipients",
	"repo",
	"resource",
}

func targetFromRequest(req ports.PolicyRequest) string {
	if t := strings.TrimSpace(req.Target); t != "" {
		return t
	}
	if s := strings.TrimSpace(req.Site); s != "" {
		return s
	}
	if len(req.Recipients) > 0 {
		cleaned := make([]string, 0, len(req.Recipients))
		for _, rec := range req.Recipients {
			if r := strings.TrimSpace(rec); r != "" {
				cleaned = append(cleaned, r)
			}
		}
		if len(cleaned) > 0 {
			return strings.Join(cleaned, ",")
		}
	}
	if len(req.Call.Arguments) > 0 {
		var obj map[string]any
		if err := json.Unmarshal(req.Call.Arguments, &obj); err == nil {
			for _, key := range safeTargetArgKeys {
				raw, ok := obj[key]
				if !ok || raw == nil {
					continue
				}
				switch v := raw.(type) {
				case string:
					if s := strings.TrimSpace(v); s != "" {
						return s
					}
				case []any:
					parts := make([]string, 0, len(v))
					for _, elem := range v {
						if s, ok := elem.(string); ok && strings.TrimSpace(s) != "" {
							parts = append(parts, strings.TrimSpace(s))
						}
					}
					if len(parts) > 0 {
						return strings.Join(parts, ",")
					}
				}
			}
		}
	}
	return ""
}

// --- Redaction of secrets and message content ---

var (
	reURLToken       = regexp.MustCompile(`[a-zA-Z][a-zA-Z0-9+.-]*://[^\s"'<>]+`)
	reURLAnyUserinfo = regexp.MustCompile(`([a-zA-Z][a-zA-Z0-9+.-]*://)([^/\s@]+)@`)
	reAWSKey         = regexp.MustCompile(`\b(?:AKIA|ASIA)[0-9A-Z]{16}\b`)
	reXAIKey         = regexp.MustCompile(`\bxai-[A-Za-z0-9_\-]{8,}\b`)
	reCookieHeader   = regexp.MustCompile(`(?i)\b((?:set[_-])?cookie)(\s*[:=]\s*)([^\s,;]+(?:\s*;\s*[^\s,;]+)*)`)

	// Additional secret-named inline assignments not covered by telemetry.ScrubString
	// (including cookie, set-cookie, x-bf-vk, x-api-key, x-auth-token, dsn,
	// connection_string, totp_seed, pkce_verifier, code_verifier, master_key,
	// encryption_key, kms_key, key_material) with escaped-quote and unspaced support.
	reExtraSecretAssign = regexp.MustCompile(
		`(?i)(["']?)\b((?:[a-z0-9_-]*[_-])?(?:cookie|set[_-]?cookie|x[_-]bf[_-]vk|x[_-]api[_-]key|x[_-]auth[_-]token|x[_-]hugo[_-]token|dsn|connection[_-]?string|totp[_-]?seed|pkce[_-]?verifier|code[_-]?verifier|master[_-]?key|encryption[_-]?key|kms[_-]?key|key[_-]?material|auth[_-]?header))\b(["']?)(\s*[:=]\s*)(?:("(?:\\.|[^"\\])*")|('(?:\\.|[^'\\])*')|([^\s,&;"'}\]]+))`,
	)

	// Message-content inline assignments (body, message, content, text, prompt,
	// html, markdown, stdin, transcript, subject, reply, draft, payload, etc.).
	reContentAssign = regexp.MustCompile(
		`(?i)(["']?)\b((?:[a-z0-9_-]*[_-])?(?:message[_-]?content|message[_-]?body|message[_-]?text|chat[_-]?message|user[_-]?message|assistant[_-]?message|email[_-]?body|body[_-]?text|body[_-]?html|raw[_-]?body|page[_-]?text|page[_-]?content|file[_-]?content|body|message|messages|content|text|html|markdown|plain[_-]?text|prompt|prompts|completion|stdin|transcript|subject|note|comment|reply|payload|draft))\b(["']?)(\s*[:=]\s*)(?:("(?:\\.|[^"\\])*")|('(?:\\.|[^'\\])*')|([^\s,&;"'}\]]+))`,
	)
)

var secretKeyNames = map[string]struct{}{
	"token":               {},
	"tokens":              {},
	"access_token":        {},
	"refresh_token":       {},
	"id_token":            {},
	"auth_token":          {},
	"bearer_token":        {},
	"session_token":       {},
	"csrf_token":          {},
	"oauth_token":         {},
	"authorization":       {},
	"proxy_authorization": {},
	"cookie":              {},
	"set_cookie":          {},
	"x_api_key":           {},
	"x_auth_token":        {},
	"x_bf_vk":             {},
	"x_hugo_token":        {},
	"secret":              {},
	"secrets":             {},
	"client_secret":       {},
	"webhook_secret":      {},
	"signing_key":         {},
	"private_key":         {},
	"kms_key":             {},
	"encryption_key":      {},
	"api_key":             {},
	"apikey":              {},
	"key":                 {},
	"auth":                {},
	"sig":                 {},
	"signature":           {},
	"credential":          {},
	"credentials":         {},
	"password":            {},
	"passwords":           {},
	"passwd":              {},
	"passphrase":          {},
	"pwd":                 {},
	"pin":                 {},
	"dsn":                 {},
	"connection_string":   {},
	"totp_seed":           {},
	"pkce_verifier":       {},
	"code_verifier":       {},
	"master_key":          {},
	"key_material":        {},
}

var secretKeySuffixes = []string{
	"_token",
	"_secret",
	"_password",
	"_passwd",
	"_passphrase",
	"_api_key",
	"_apikey",
	"_private_key",
	"_signing_key",
	"_credential",
	"_credentials",
	"_authorization",
	"_dsn",
}

var contentKeyNames = map[string]struct{}{
	"body":              {},
	"message":           {},
	"messages":          {},
	"message_content":   {},
	"message_body":      {},
	"message_text":      {},
	"chat_message":      {},
	"user_message":      {},
	"assistant_message": {},
	"content":           {},
	"text":              {},
	"html":              {},
	"markdown":          {},
	"plain_text":        {},
	"prompt":            {},
	"prompts":           {},
	"completion":        {},
	"completions":       {},
	"stdin":             {},
	"transcript":        {},
	"file_content":      {},
	"page_text":         {},
	"page_content":      {},
	"email_body":        {},
	"body_text":         {},
	"body_html":         {},
	"raw_body":          {},
	"subject":           {},
	"note":              {},
	"comment":           {},
	"reply":             {},
	"payload":           {},
	"draft":             {},
}

// RedactString scrubs secrets (tokens, passwords, DSNs, URL credentials, PEM
// keys, secret headers/assignments) and message-content fields from s.
func RedactString(s string) string {
	return redactWithSecrets(s, nil)
}

func redactTarget(s string, secrets []string) string {
	trimmed := strings.TrimSpace(s)
	if trimmed == "" {
		return ""
	}
	// If target looks like a JSON object or array, redact keys structurally first
	// so nested secrets and message content are replaced cleanly even when values
	// contain spaces or newlines.
	if (strings.HasPrefix(trimmed, "{") && strings.HasSuffix(trimmed, "}")) ||
		(strings.HasPrefix(trimmed, "[") && strings.HasSuffix(trimmed, "]")) {
		var parsed any
		if err := json.Unmarshal([]byte(trimmed), &parsed); err == nil {
			scrubbed := scrubJSONValue(parsed, secrets)
			if raw, err := json.Marshal(scrubbed); err == nil {
				return truncateRunes(string(raw), maxTargetRunes)
			}
		}
	}
	redacted := sanitizeSingleLine(redactWithSecrets(trimmed, secrets))
	return truncateRunes(redacted, maxTargetRunes)
}

func redactWithSecrets(s string, secrets []string) string {
	if s == "" {
		return ""
	}
	out := scrubKnownSecrets(s, secrets)
	out = scrubURLQueryAndUserinfo(out)
	out = telemetry.ScrubString(out, false)
	out = reURLAnyUserinfo.ReplaceAllString(out, "${1}"+telemetry.RedactedPlaceholder+"@")
	out = reAWSKey.ReplaceAllString(out, telemetry.RedactedPlaceholder)
	out = reXAIKey.ReplaceAllString(out, telemetry.RedactedPlaceholder)
	out = reCookieHeader.ReplaceAllString(out, "${1}${2}"+telemetry.RedactedPlaceholder)
	out = replaceInlineAssign(out, reExtraSecretAssign, telemetry.RedactedPlaceholder)
	out = replaceInlineAssign(out, reContentAssign, RedactedContentPlaceholder)
	return out
}

func scrubKnownSecrets(s string, secrets []string) string {
	if len(secrets) == 0 || s == "" {
		return s
	}
	// Expand each known secret into raw, URL-encoded, and base64 variants,
	// then replace longest-first so shorter substrings do not break longer forms.
	seen := make(map[string]struct{}, len(secrets)*4)
	variants := make([]string, 0, len(secrets)*4)
	addVariant := func(v string) {
		if len(v) < 3 {
			return
		}
		if _, ok := seen[v]; ok {
			return
		}
		seen[v] = struct{}{}
		variants = append(variants, v)
	}
	for _, raw := range secrets {
		if raw == "" {
			continue
		}
		addVariant(raw)
		addVariant(url.QueryEscape(raw))
		addVariant(url.PathEscape(raw))
		addVariant(base64.StdEncoding.EncodeToString([]byte(raw)))
		addVariant(base64.RawStdEncoding.EncodeToString([]byte(raw)))
		addVariant(base64.URLEncoding.EncodeToString([]byte(raw)))
		addVariant(base64.RawURLEncoding.EncodeToString([]byte(raw)))
	}
	sort.Slice(variants, func(i, j int) bool {
		if len(variants[i]) != len(variants[j]) {
			return len(variants[i]) > len(variants[j])
		}
		return variants[i] < variants[j]
	})
	out := s
	for _, v := range variants {
		if strings.Contains(out, v) {
			out = strings.ReplaceAll(out, v, telemetry.RedactedPlaceholder)
		}
	}
	return out
}

func scrubURLQueryAndUserinfo(s string) string {
	if !strings.Contains(s, "://") {
		return s
	}
	return reURLToken.ReplaceAllStringFunc(s, scrubSingleURL)
}

func scrubSingleURL(raw string) string {
	u, err := url.Parse(raw)
	if err != nil || u.Scheme == "" || u.Host == "" {
		return raw
	}
	changed := false
	if u.User != nil {
		u.User = url.User(telemetry.RedactedPlaceholder)
		changed = true
	}
	if u.RawQuery != "" {
		q := u.Query()
		queryChanged := false
		for k := range q {
			switch {
			case isSecretKey(k):
				q.Set(k, telemetry.RedactedPlaceholder)
				queryChanged = true
			case isContentKey(k):
				q.Set(k, RedactedContentPlaceholder)
				queryChanged = true
			}
		}
		if queryChanged {
			// Build deterministic query string with unescaped placeholders.
			keys := make([]string, 0, len(q))
			for k := range q {
				keys = append(keys, k)
			}
			slices.Sort(keys)
			parts := make([]string, 0, len(keys))
			for _, k := range keys {
				for _, v := range q[k] {
					if v == telemetry.RedactedPlaceholder || v == RedactedContentPlaceholder {
						parts = append(parts, url.QueryEscape(k)+"="+v)
					} else {
						parts = append(parts, url.QueryEscape(k)+"="+url.QueryEscape(v))
					}
				}
			}
			u.RawQuery = strings.Join(parts, "&")
			changed = true
		}
	}
	if !changed {
		return raw
	}
	// url.URL.String() percent-encodes brackets in User; restore [REDACTED] cleanly.
	out := u.String()
	out = strings.ReplaceAll(out, url.PathEscape(telemetry.RedactedPlaceholder)+"@", telemetry.RedactedPlaceholder+"@")
	return out
}

func replaceInlineAssign(s string, re *regexp.Regexp, placeholder string) string {
	return re.ReplaceAllStringFunc(s, func(match string) string {
		parts := re.FindStringSubmatch(match)
		if len(parts) < 8 {
			return placeholder
		}
		prefix := parts[1] + parts[2] + parts[3] + parts[4]
		switch {
		case parts[5] != "":
			return prefix + `"` + placeholder + `"`
		case parts[6] != "":
			return prefix + `'` + placeholder + `'`
		default:
			return prefix + placeholder
		}
	})
}

func scrubJSONValue(v any, secrets []string) any {
	switch t := v.(type) {
	case map[string]any:
		out := make(map[string]any, len(t))
		for k, mv := range t {
			switch {
			case isSecretKey(k):
				out[k] = telemetry.RedactedPlaceholder
			case isContentKey(k):
				out[k] = RedactedContentPlaceholder
			default:
				out[k] = scrubJSONValue(mv, secrets)
			}
		}
		return out
	case []any:
		out := make([]any, len(t))
		for i, elem := range t {
			out[i] = scrubJSONValue(elem, secrets)
		}
		return out
	case string:
		return redactWithSecrets(t, secrets)
	default:
		return v
	}
}

func normalizeKey(key string) string {
	trimmed := strings.TrimSpace(key)
	if trimmed == "" {
		return ""
	}
	runes := []rune(trimmed)
	var b strings.Builder
	b.Grow(len(trimmed) + 4)
	lastUnderscore := false
	for i, r := range runes {
		if r == '-' || r == '.' || r == '/' || r == ' ' || r == '_' {
			if b.Len() > 0 && !lastUnderscore {
				b.WriteByte('_')
				lastUnderscore = true
			}
			continue
		}
		if unicode.IsUpper(r) && b.Len() > 0 && !lastUnderscore {
			prev := runes[i-1]
			nextIsLower := i+1 < len(runes) && unicode.IsLower(runes[i+1])
			if unicode.IsLower(prev) || unicode.IsDigit(prev) || (unicode.IsUpper(prev) && nextIsLower) {
				b.WriteByte('_')
			}
		}
		b.WriteRune(unicode.ToLower(r))
		lastUnderscore = false
	}
	return strings.TrimRight(b.String(), "_")
}

func isSecretKey(key string) bool {
	nk := normalizeKey(key)
	if nk == "" {
		return false
	}
	if _, ok := secretKeyNames[nk]; ok {
		return true
	}
	for _, sfx := range secretKeySuffixes {
		if strings.HasSuffix(nk, sfx) {
			return true
		}
	}
	return false
}

func isContentKey(key string) bool {
	nk := normalizeKey(key)
	if nk == "" {
		return false
	}
	_, ok := contentKeyNames[nk]
	return ok
}

func sanitizeSingleLine(s string) string {
	if s == "" {
		return ""
	}
	s = strings.ReplaceAll(s, "\r\n", " ")
	s = strings.ReplaceAll(s, "\n", " ")
	s = strings.ReplaceAll(s, "\r", " ")
	return strings.TrimSpace(s)
}

func truncateRunes(s string, maxRunes int) string {
	if maxRunes <= 0 || utf8.RuneCountInString(s) <= maxRunes {
		return s
	}
	count := 0
	for i := range s {
		if count == maxRunes {
			return s[:i]
		}
		count++
	}
	return s
}

func optionalString(s string) *string {
	if s == "" {
		return nil
	}
	v := s
	return &v
}

func derefString(p *string) string {
	if p == nil {
		return ""
	}
	return *p
}
