package showcase

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"maps"
	"net/http"
	"strings"

	"github.com/hugo-ai/hugo/api/gen"
	"github.com/hugo-ai/hugo/internal/httpx"
	"github.com/hugo-ai/hugo/pkg/ports"
)

// Client performs one plan step against the HuGo API.
type Client interface {
	Do(ctx context.Context, step PlanStep, body []byte, idempotencyKey string) (status int, response []byte, err error)
}

// PolicyPreflighter optionally verifies that the caller holds `policy:admin`
// via a non-mutating check before Apply creates any bots, channels or routines.
type PolicyPreflighter interface {
	PreflightPolicyAdmin(ctx context.Context, idempotencyKey string) (status int, response []byte, err error)
}

// BotUpdater optionally upgrades a bot's approval_mode after policy rules are
// in place so a failed putPolicyRules never leaves auto/full bots active
// without their guardrails.
type BotUpdater interface {
	UpdateBot(ctx context.Context, botID string, body []byte, idempotencyKey string) (status int, response []byte, err error)
}

// StoredPolicyRule describes an org policy rule returned by listPolicyRules
// for idempotent resume verification after idempotency cache expiry.
type StoredPolicyRule struct {
	Scope             string
	RuleID            string
	WhenCEL           string
	Then              string
	Reason            string
	GrantedOnKindCard bool
}

// PolicyRuleLister optionally fetches existing org policy rules so Apply can
// treat a 409 conflict on putPolicyRules resume as success when every planned
// rule already exists with identical content.
type PolicyRuleLister interface {
	ListOrgPolicyRules(ctx context.Context) ([]StoredPolicyRule, error)
}

// APIError is a non-2xx response from a plan step.
type APIError struct {
	Step   string
	Status int
	Body   string
}

func (e *APIError) Error() string {
	return fmt.Sprintf("showcase: step %s failed with HTTP %d: %s", e.Step, e.Status, e.Body)
}

// StepResult records the outcome of one applied step.
type StepResult struct {
	Key    string `json:"key"`
	Status int    `json:"status"`
	ID     string `json:"id,omitempty"`
}

// Result is what Apply created.
type Result struct {
	TemplateID  string            `json:"template_id"`
	Bots        map[string]string `json:"bots"`
	ChannelID   string            `json:"channel_id,omitempty"`
	Routines    map[string]string `json:"routines"`
	PolicyRules []string          `json:"policy_rules"`
	Steps       []StepResult      `json:"steps"`
}

// ValidateIdempotencyKey enforces the exact Idempotency-Key HTTP contract:
// 1..128 bytes of printable non-whitespace ASCII (0x21..0x7e).
func ValidateIdempotencyKey(key string) error {
	if len(key) == 0 || len(key) > httpx.MaxIdempotencyKeyLength {
		return fmt.Errorf("%w: idempotency key length %d must be 1..%d", ports.ErrInvalidInput, len(key), httpx.MaxIdempotencyKeyLength)
	}
	for i := 0; i < len(key); i++ {
		c := key[i]
		if c < 0x21 || c > 0x7e {
			return fmt.Errorf("%w: idempotency key must contain only printable non-whitespace ASCII", ports.ErrInvalidInput)
		}
	}
	return nil
}

// ValidateScope validates scope and every Idempotency-Key Apply would compose
// for plan (including preflight and deferred bot activation keys) upfront.
func ValidateScope(scope string, plan Plan) error {
	if err := ValidateIdempotencyKey(scope); err != nil {
		return fmt.Errorf("idempotency scope: %w", err)
	}
	hasPolicy := planHasPolicyRules(plan)
	if hasPolicy {
		if err := ValidateIdempotencyKey(scope + ":" + plan.TemplateID + ":preflight"); err != nil {
			return fmt.Errorf("idempotency scope too long for preflight key: %w", err)
		}
	}
	for _, step := range plan.Steps {
		composed := scope + ":" + plan.TemplateID + ":" + step.Key
		if err := ValidateIdempotencyKey(composed); err != nil {
			return fmt.Errorf("idempotency scope invalid for step %s: %w", step.Key, err)
		}
		if hasPolicy && step.Operation == OpImportBot && deferredBotMode(step.Body) != "" {
			if err := ValidateIdempotencyKey(composed + ":activate"); err != nil {
				return fmt.Errorf("idempotency scope too long for step %s activation key: %w", step.Key, err)
			}
		}
	}
	return nil
}

func planHasPolicyRules(plan Plan) bool {
	for _, s := range plan.Steps {
		if s.Operation == OpPutPolicyRules {
			return true
		}
	}
	return false
}

func deferredBotMode(body map[string]any) string {
	bot, ok := body["bot"].(map[string]any)
	if !ok {
		return ""
	}
	mode, _ := bot["approval_mode"].(string)
	if mode != "" && mode != "ask" {
		return mode
	}
	return ""
}

// Executor applies a Plan step by step, binding created ids into later steps.
type Executor struct {
	client    Client
	idemScope string
}

// NewExecutor returns an Executor. idempotencyScope (for example a ULID per
// "create" click) makes every step's Idempotency-Key stable across retries of
// the same instantiation and distinct across instantiations.
func NewExecutor(client Client, idempotencyScope string) (*Executor, error) {
	if client == nil {
		return nil, fmt.Errorf("%w: showcase client is required", ports.ErrInvalidInput)
	}
	if err := ValidateIdempotencyKey(idempotencyScope); err != nil {
		return nil, fmt.Errorf("%w: invalid idempotency scope: %v", ports.ErrInvalidInput, err)
	}
	return &Executor{client: client, idemScope: idempotencyScope}, nil
}

type deferredActivation struct {
	stepKey    string
	botID      string
	targetMode string
}

// Apply runs every step of plan in order. On failure it returns the partial
// Result alongside the error so callers can report what was created.
func (e *Executor) Apply(ctx context.Context, plan Plan) (Result, error) {
	res := Result{
		TemplateID:  plan.TemplateID,
		Bots:        map[string]string{},
		Routines:    map[string]string{},
		PolicyRules: []string{},
	}
	if err := ValidateScope(e.idemScope, plan); err != nil {
		return res, err
	}

	hasPolicy := planHasPolicyRules(plan)
	if hasPolicy {
		if preflighter, ok := e.client.(PolicyPreflighter); ok {
			if err := ctx.Err(); err != nil {
				return res, err
			}
			preflightKey := e.idemScope + ":" + plan.TemplateID + ":preflight"
			status, resp, err := preflighter.PreflightPolicyAdmin(ctx, preflightKey)
			if err != nil {
				return res, fmt.Errorf("showcase: step policy_preflight: %w", err)
			}
			if status < 200 || status > 299 {
				return res, &APIError{Step: "policy_preflight", Status: status, Body: truncate(string(resp), 512)}
			}
		}
	}

	updater, canUpdateBot := e.client.(BotUpdater)
	var deferred []deferredActivation

	bindings := map[string]string{}
	for _, step := range plan.Steps {
		if err := ctx.Err(); err != nil {
			return res, err
		}
		body, err := bindValue(step.Body, bindings)
		if err != nil {
			return res, fmt.Errorf("showcase: step %s: %w", step.Key, err)
		}
		bodyMap, _ := body.(map[string]any)

		// When policy rules will follow and the client supports UpdateBot, import
		// auto/full bots initially in ask mode so a failed putPolicyRules never
		// leaves un-gated auto/full bots live without their guardrails (D-079).
		targetMode := ""
		if hasPolicy && canUpdateBot && step.Operation == OpImportBot && bodyMap != nil {
			if mode := deferredBotMode(bodyMap); mode != "" {
				targetMode = mode
				clonedBody := maps.Clone(bodyMap)
				clonedBot := maps.Clone(bodyMap["bot"].(map[string]any))
				clonedBot["approval_mode"] = "ask"
				clonedBody["bot"] = clonedBot
				bodyMap = clonedBody
				body = clonedBody
			}
		}

		bound := step
		bound.PathParams = make(map[string]string, len(step.PathParams))
		for k, v := range step.PathParams {
			bv, err := bindValue(v, bindings)
			if err != nil {
				return res, fmt.Errorf("showcase: step %s: %w", step.Key, err)
			}
			bound.PathParams[k] = bv.(string)
		}
		encoded, err := json.Marshal(body)
		if err != nil {
			return res, fmt.Errorf("showcase: step %s: encode body: %w", step.Key, err)
		}
		idemKey := e.idemScope + ":" + plan.TemplateID + ":" + step.Key
		status, resp, err := e.client.Do(ctx, bound, encoded, idemKey)
		if err != nil {
			return res, fmt.Errorf("showcase: step %s: %w", step.Key, err)
		}

		// Resume tolerance (D-079): after idempotency cache expiry, base_version: 0
		// returns 409 when rules already exist; verify every planned rule matches
		// identically before treating as idempotent success.
		var resumedRuleIDs []string
		if step.Operation == OpPutPolicyRules && status == http.StatusConflict {
			if lister, ok := e.client.(PolicyRuleLister); ok {
				if matched, okMatch := verifyPolicyRulesAlreadyApplied(ctx, lister, bodyMap); okMatch {
					status = http.StatusOK
					resumedRuleIDs = matched
				}
			}
		}

		if status < 200 || status > 299 {
			return res, &APIError{Step: step.Key, Status: status, Body: truncate(string(resp), 512)}
		}
		sr := StepResult{Key: step.Key, Status: status}
		switch step.Operation {
		case OpImportBot, OpCreateChannel, OpCreateRoutine:
			id, err := responseID(resp)
			if err != nil {
				return res, fmt.Errorf("showcase: step %s: %w", step.Key, err)
			}
			sr.ID = id
			if step.Binds != "" {
				bindings[step.Binds] = id
			}
			switch step.Operation {
			case OpImportBot:
				res.Bots[strings.TrimPrefix(step.Binds, "bots.")] = id
				if targetMode != "" {
					deferred = append(deferred, deferredActivation{
						stepKey:    step.Key,
						botID:      id,
						targetMode: targetMode,
					})
				}
			case OpCreateChannel:
				res.ChannelID = id
			case OpCreateRoutine:
				res.Routines[strings.TrimPrefix(step.Key, "routine:")] = id
			}
		case OpPutPolicyRules:
			if len(resumedRuleIDs) > 0 {
				res.PolicyRules = append(res.PolicyRules, resumedRuleIDs...)
			} else {
				res.PolicyRules = append(res.PolicyRules, ruleIDs(resp)...)
			}
			// Now that org policy rules are persisted, activate deferred auto/full bots.
			for _, act := range deferred {
				if err := ctx.Err(); err != nil {
					return res, err
				}
				patchBody, err := json.Marshal(map[string]any{"approval_mode": act.targetMode})
				if err != nil {
					return res, fmt.Errorf("showcase: step %s:activate: encode body: %w", act.stepKey, err)
				}
				actKey := e.idemScope + ":" + plan.TemplateID + ":" + act.stepKey + ":activate"
				actStatus, actResp, err := updater.UpdateBot(ctx, act.botID, patchBody, actKey)
				if err != nil {
					return res, fmt.Errorf("showcase: step %s:activate: %w", act.stepKey, err)
				}
				if actStatus < 200 || actStatus > 299 {
					return res, &APIError{Step: act.stepKey + ":activate", Status: actStatus, Body: truncate(string(actResp), 512)}
				}
			}
			deferred = nil
		}
		res.Steps = append(res.Steps, sr)
	}
	return res, nil
}

func verifyPolicyRulesAlreadyApplied(ctx context.Context, lister PolicyRuleLister, body map[string]any) ([]string, bool) {
	if body == nil {
		return nil, false
	}
	rawRules, ok := body["rules"].([]any)
	if !ok || len(rawRules) == 0 {
		return nil, false
	}
	existing, err := lister.ListOrgPolicyRules(ctx)
	if err != nil {
		return nil, false
	}
	byID := make(map[string]StoredPolicyRule, len(existing))
	for _, r := range existing {
		byID[r.RuleID] = r
	}
	matched := make([]string, 0, len(rawRules))
	for _, raw := range rawRules {
		m, ok := raw.(map[string]any)
		if !ok {
			return nil, false
		}
		ruleID, _ := m["rule_id"].(string)
		scope, _ := m["scope"].(string)
		whenCEL, _ := m["when_cel"].(string)
		then, _ := m["then"].(string)
		reason, _ := m["reason"].(string)
		granted, _ := m["granted_on_kind_card"].(bool)
		cur, found := byID[ruleID]
		if !found {
			return nil, false
		}
		if cur.Scope != scope || cur.WhenCEL != whenCEL || cur.Then != then || cur.Reason != reason || cur.GrantedOnKindCard != granted {
			return nil, false
		}
		matched = append(matched, ruleID)
	}
	return matched, true
}

func bindValue(v any, bindings map[string]string) (any, error) {
	switch t := v.(type) {
	case string:
		var firstErr error
		out := tokenPattern.ReplaceAllStringFunc(t, func(tok string) string {
			name := tokenPattern.FindStringSubmatch(tok)[1]
			id, ok := bindings[refBinding(name)]
			if !ok || !bindingRefFormat.MatchString(name) {
				if firstErr == nil {
					firstErr = fmt.Errorf("%w: unresolved reference %q", ports.ErrInvalidInput, tok)
				}
				return tok
			}
			return id
		})
		return out, firstErr
	case map[string]any:
		out := make(map[string]any, len(t))
		for k, val := range t {
			bv, err := bindValue(val, bindings)
			if err != nil {
				return nil, err
			}
			out[k] = bv
		}
		return out, nil
	case []any:
		out := make([]any, len(t))
		for i, val := range t {
			bv, err := bindValue(val, bindings)
			if err != nil {
				return nil, err
			}
			out[i] = bv
		}
		return out, nil
	default:
		return v, nil
	}
}

func responseID(resp []byte) (string, error) {
	var obj struct {
		ID string `json:"id"`
	}
	if err := json.Unmarshal(resp, &obj); err != nil || strings.TrimSpace(obj.ID) == "" {
		return "", fmt.Errorf("%w: response has no id", ports.ErrInvalidInput)
	}
	return obj.ID, nil
}

func ruleIDs(resp []byte) []string {
	var envelope struct {
		RuleID string `json:"rule_id"`
		Items  []struct {
			RuleID string `json:"rule_id"`
		} `json:"items"`
		Rules []struct {
			RuleID string `json:"rule_id"`
		} `json:"rules"`
	}
	if err := json.Unmarshal(resp, &envelope); err != nil {
		return nil
	}
	seen := make(map[string]struct{}, len(envelope.Items)+len(envelope.Rules)+1)
	var out []string
	add := func(id string) {
		id = strings.TrimSpace(id)
		if id == "" {
			return
		}
		if _, dup := seen[id]; dup {
			return
		}
		seen[id] = struct{}{}
		out = append(out, id)
	}
	for _, r := range envelope.Items {
		add(r.RuleID)
	}
	for _, r := range envelope.Rules {
		add(r.RuleID)
	}
	add(envelope.RuleID)
	return out
}

func truncate(s string, n int) string {
	if len(s) <= n {
		return s
	}
	return s[:n] + "…"
}

// GenClient adapts the generated OpenAPI client to Client so the CLI, tests and
// any Go caller apply plans through the same typed operations.
type GenClient struct {
	c gen.ClientInterface
}

// NewGenClient wraps c.
func NewGenClient(c gen.ClientInterface) *GenClient {
	return &GenClient{c: c}
}

// Do dispatches step to its generated operation.
func (g *GenClient) Do(ctx context.Context, step PlanStep, body []byte, idempotencyKey string) (int, []byte, error) {
	key := gen.IdempotencyKey(idempotencyKey)
	reader := bytes.NewReader(body)
	const ct = "application/json"
	var (
		resp *http.Response
		err  error
	)
	switch step.Operation {
	case OpImportBot:
		resp, err = g.c.ImportBotWithBody(ctx, &gen.ImportBotParams{IdempotencyKey: &key}, ct, reader)
	case OpCreateChannel:
		resp, err = g.c.CreateChannelWithBody(ctx, &gen.CreateChannelParams{IdempotencyKey: &key}, ct, reader)
	case OpCreateRoutine:
		botID := step.PathParams["botId"]
		if botID == "" {
			return 0, nil, fmt.Errorf("%w: createRoutine needs path param botId", ports.ErrInvalidInput)
		}
		resp, err = g.c.CreateRoutineWithBody(ctx, botID, &gen.CreateRoutineParams{IdempotencyKey: &key}, ct, reader)
	case OpPutPolicyRules:
		resp, err = g.c.PutPolicyRulesWithBody(ctx, &gen.PutPolicyRulesParams{IdempotencyKey: &key}, ct, reader)
	default:
		return 0, nil, fmt.Errorf("%w: unsupported operation %q", ports.ErrInvalidInput, step.Operation)
	}
	return readResponse(resp, err)
}

// PreflightPolicyAdmin verifies policy:admin via a non-mutating testPolicyRules
// dry-run before any mutation step executes.
func (g *GenClient) PreflightPolicyAdmin(ctx context.Context, idempotencyKey string) (int, []byte, error) {
	key := gen.IdempotencyKey(idempotencyKey)
	payload := []byte(`{"action":{"kind":"read","tool":"showcase.preflight","origin":"person"},"include_stored":false,"rules":[]}`)
	resp, err := g.c.TestPolicyRulesWithBody(ctx, &gen.TestPolicyRulesParams{IdempotencyKey: &key}, "application/json", bytes.NewReader(payload))
	return readResponse(resp, err)
}

// UpdateBot patches a bot (used to activate auto/full approval_mode only after
// putPolicyRules has succeeded).
func (g *GenClient) UpdateBot(ctx context.Context, botID string, body []byte, idempotencyKey string) (int, []byte, error) {
	key := gen.IdempotencyKey(idempotencyKey)
	resp, err := g.c.UpdateBotWithBody(ctx, botID, &gen.UpdateBotParams{IdempotencyKey: &key}, "application/json", bytes.NewReader(body))
	return readResponse(resp, err)
}

// ListOrgPolicyRules lists org-scoped policy rules for idempotent 409 resume.
func (g *GenClient) ListOrgPolicyRules(ctx context.Context) ([]StoredPolicyRule, error) {
	scope := "org"
	limit := gen.Limit(100)
	var (
		cursor *gen.Cursor
		out    []StoredPolicyRule
	)
	for page := 0; page < 20; page++ {
		resp, err := g.c.ListPolicyRules(ctx, &gen.ListPolicyRulesParams{
			Scope:  &scope,
			Limit:  &limit,
			Cursor: cursor,
		})
		status, data, err := readResponse(resp, err)
		if err != nil {
			return nil, err
		}
		if status != http.StatusOK {
			return nil, fmt.Errorf("listPolicyRules: HTTP %d", status)
		}
		var parsed struct {
			Items []struct {
				Scope             string `json:"scope"`
				RuleID            string `json:"rule_id"`
				WhenCEL           string `json:"when_cel"`
				Then              string `json:"then"`
				Reason            string `json:"reason"`
				GrantedOnKindCard bool   `json:"granted_on_kind_card"`
			} `json:"items"`
			NextCursor string `json:"next_cursor"`
		}
		if err := json.Unmarshal(data, &parsed); err != nil {
			return nil, err
		}
		for _, it := range parsed.Items {
			out = append(out, StoredPolicyRule{
				Scope:             it.Scope,
				RuleID:            it.RuleID,
				WhenCEL:           it.WhenCEL,
				Then:              it.Then,
				Reason:            it.Reason,
				GrantedOnKindCard: it.GrantedOnKindCard,
			})
		}
		next := strings.TrimSpace(parsed.NextCursor)
		if next == "" {
			break
		}
		c := gen.Cursor(next)
		cursor = &c
	}
	return out, nil
}

func readResponse(resp *http.Response, err error) (int, []byte, error) {
	if err != nil {
		return 0, nil, err
	}
	defer resp.Body.Close()
	data, readErr := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if readErr != nil {
		return resp.StatusCode, nil, readErr
	}
	return resp.StatusCode, data, nil
}
