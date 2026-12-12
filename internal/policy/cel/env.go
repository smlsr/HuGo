// Package cel compiles and evaluates CEL policy rules fail-closed against
// normalized tool actions (DESIGN.md section 15, DOMAIN-FLOWS.md F2).
package cel

import (
	"errors"
	"fmt"
	"reflect"
	"slices"
	"strings"

	celgo "github.com/google/cel-go/cel"
	"github.com/google/cel-go/ext"
	"github.com/hugo-ai/hugo/pkg/ports"
)

const (
	// DefaultParserRecursionLimit bounds CEL parser recursion depth to prevent stack exhaustion.
	DefaultParserRecursionLimit = 64

	// DefaultExpressionSizeLimit bounds CEL expression source length in Unicode code points.
	DefaultExpressionSizeLimit = 4096

	// DefaultExpressionNodeLimit bounds parsed and macro-expanded AST node count.
	DefaultExpressionNodeLimit = 10000

	// DefaultRegexProgramSizeLimit bounds compiled RE2 program size in matches() calls.
	DefaultRegexProgramSizeLimit = 1024

	// actionObjectTypeName is the CEL type name registered by ext.NativeTypes for Action.
	actionObjectTypeName = "cel.Action"
)

var (
	// ErrEmptyExpression is returned when a policy rule has an empty CEL expression.
	ErrEmptyExpression = errors.New("policy cel: empty expression")

	// ErrNonBooleanExpression is returned when a policy rule expression does not evaluate to bool.
	ErrNonBooleanExpression = errors.New("policy cel: expression must return bool")
)

// Action is the strongly typed `action` variable exposed to CEL policy rules
// (DESIGN.md section 15, EXTENSIONS.md).
type Action struct {
	Kind       string   `cel:"kind" json:"kind"`
	Tool       string   `cel:"tool" json:"tool"`
	Site       string   `cel:"site" json:"site"`
	Recipients []string `cel:"recipients" json:"recipients"`
	AmountUSD  float64  `cel:"amount_usd" json:"amount_usd"`
	Bot        string   `cel:"bot" json:"bot"`
	Origin     string   `cel:"origin" json:"origin"`
	Tainted    bool     `cel:"tainted" json:"tainted"`
}

// ActionFromPolicyRequest maps a ports.PolicyRequest into a CEL Action with a
// cloned, non-nil Recipients slice.
func ActionFromPolicyRequest(req ports.PolicyRequest) Action {
	recipients := make([]string, len(req.Recipients))
	copy(recipients, req.Recipients)
	return Action{
		Kind:       string(req.Kind),
		Tool:       req.Call.Name,
		Site:       req.Site,
		Recipients: recipients,
		AmountUSD:  req.AmountUSD,
		Bot:        req.BotID,
		Origin:     req.Origin,
		Tainted:    req.Tainted,
	}
}

// normalized returns a shallow copy whose Recipients slice is guaranteed non-nil
// and isolated from caller mutation during evaluation.
func (a Action) normalized() Action {
	if len(a.Recipients) == 0 {
		a.Recipients = []string{}
	} else {
		a.Recipients = slices.Clone(a.Recipients)
	}
	return a
}

// NewEnv constructs the hardened CEL environment with the statically typed
// `action` variable (kind, tool, site, recipients, amount_usd, bot, origin, tainted).
func NewEnv() (*celgo.Env, error) {
	return celgo.NewEnv(
		ext.NativeTypes(reflect.TypeFor[Action](), ext.ParseStructTags(true)),
		celgo.Variable("action", celgo.ObjectType(actionObjectTypeName)),
		celgo.CrossTypeNumericComparisons(true),
		celgo.DefaultUTCTimeZone(true),
		celgo.ParserRecursionLimit(DefaultParserRecursionLimit),
		celgo.ParserExpressionSizeLimit(DefaultExpressionSizeLimit),
		celgo.ExpressionNodeLimit(DefaultExpressionNodeLimit),
		celgo.RegexProgramSizeLimit(DefaultRegexProgramSizeLimit),
	)
}

// CompileExpression parses, type-checks, and verifies that expr evaluates to a
// CEL boolean in env.
func CompileExpression(env *celgo.Env, expr string) (*celgo.Ast, error) {
	if env == nil {
		var err error
		env, err = NewEnv()
		if err != nil {
			return nil, fmt.Errorf("policy cel: init env: %w", err)
		}
	}
	trimmed := strings.TrimSpace(expr)
	if trimmed == "" {
		return nil, ErrEmptyExpression
	}
	ast, issues := env.Compile(trimmed)
	if issues != nil && issues.Err() != nil {
		return nil, fmt.Errorf("policy cel: compile: %w", issues.Err())
	}
	if !ast.OutputType().IsExactType(celgo.BoolType) {
		return nil, fmt.Errorf("%w: got %s", ErrNonBooleanExpression, ast.OutputType().String())
	}
	return ast, nil
}
