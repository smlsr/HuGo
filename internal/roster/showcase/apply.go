package showcase

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"

	"github.com/hugo-ai/hugo/api/gen"
	"github.com/hugo-ai/hugo/pkg/ports"
)

// Client performs one plan step against the HuGo API.
type Client interface {
	Do(ctx context.Context, step PlanStep, body []byte, idempotencyKey string) (status int, response []byte, err error)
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
	scope := strings.TrimSpace(idempotencyScope)
	if scope == "" {
		return nil, fmt.Errorf("%w: idempotency scope is required", ports.ErrInvalidInput)
	}
	return &Executor{client: client, idemScope: scope}, nil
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
	bindings := map[string]string{}
	for _, step := range plan.Steps {
		if err := ctx.Err(); err != nil {
			return res, err
		}
		body, err := bindValue(step.Body, bindings)
		if err != nil {
			return res, fmt.Errorf("showcase: step %s: %w", step.Key, err)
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
		status, resp, err := e.client.Do(ctx, bound, encoded, e.idemScope+":"+plan.TemplateID+":"+step.Key)
		if err != nil {
			return res, fmt.Errorf("showcase: step %s: %w", step.Key, err)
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
			case OpCreateChannel:
				res.ChannelID = id
			case OpCreateRoutine:
				res.Routines[strings.TrimPrefix(step.Key, "routine:")] = id
			}
		case OpPutPolicyRules:
			res.PolicyRules = append(res.PolicyRules, ruleIDs(resp)...)
		}
		res.Steps = append(res.Steps, sr)
	}
	return res, nil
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
	var out []string
	if envelope.RuleID != "" {
		out = append(out, envelope.RuleID)
	}
	for _, r := range envelope.Items {
		out = append(out, r.RuleID)
	}
	for _, r := range envelope.Rules {
		out = append(out, r.RuleID)
	}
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
	if err != nil {
		return 0, nil, err
	}
	defer resp.Body.Close()
	data, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if err != nil {
		return resp.StatusCode, nil, err
	}
	return resp.StatusCode, data, nil
}
