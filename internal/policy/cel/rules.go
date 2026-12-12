package cel

import (
	"bytes"
	"context"
	_ "embed"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	celgo "github.com/google/cel-go/cel"
	"github.com/hugo-ai/hugo/pkg/ports"
	"go.yaml.in/yaml/v4"
)

//go:embed default.cel.yaml
var defaultRulesYAML []byte

const (
	// DefaultEvalBudget is the per-rule wall-clock evaluation budget (POL-CEL).
	DefaultEvalBudget = 50 * time.Millisecond

	// DefaultCostLimit caps runtime CEL evaluation cost units per rule so
	// expensive comprehensions fail closed deterministically within budget.
	DefaultCostLimit uint64 = 10_000

	// DefaultInterruptCheckFrequency controls how often CEL checks ctx.Done()
	// during comprehension iterations.
	DefaultInterruptCheckFrequency uint = 100

	// MaxPluginFileBytes caps the size of a single plugin .cel.yaml file.
	MaxPluginFileBytes int64 = 1 << 20

	// MaxRepoPages bounds pagination over PolicyRuleRepo to guard against cyclic cursors.
	MaxRepoPages = 10_000
)

var (
	// ErrInvalidRule indicates a malformed policy rule definition.
	ErrInvalidRule = errors.New("policy cel: invalid rule")

	// ErrDuplicateRule indicates two rules share the same canonical scope and ID.
	ErrDuplicateRule = errors.New("policy cel: duplicate rule id")

	// ErrInvalidScope indicates an unrecognized policy rule scope.
	ErrInvalidScope = errors.New("policy cel: invalid scope")

	// ErrInvalidOutcome indicates an unrecognized policy rule `then` value.
	ErrInvalidOutcome = errors.New("policy cel: invalid outcome")

	// ErrSymlinkNotAllowed indicates a plugin policy path is a symlink.
	ErrSymlinkNotAllowed = errors.New("policy cel: symlink not allowed")

	// ErrFileTooLarge indicates a plugin policy file exceeds MaxPluginFileBytes.
	ErrFileTooLarge = errors.New("policy cel: file exceeds size limit")

	// ErrCrossTenantRecord indicates a repository returned a rule owned by another account.
	ErrCrossTenantRecord = errors.New("policy cel: cross-tenant policy rule record")
)

// Scope identifies the precedence layer of a policy rule (DESIGN.md section 15).
type Scope string

const (
	// ScopeOrg represents organization/account-wide policy rules (highest rule scope).
	ScopeOrg Scope = "org"
	// ScopeUser represents personal/user policy rules.
	ScopeUser Scope = "user"
	// ScopeConversation represents conversation-scoped grants.
	ScopeConversation Scope = "conversation"
	// ScopePlugin represents rules recommended by installed plugins.
	ScopePlugin Scope = "plugin"
	// ScopeDefault represents built-in default rules (default.cel.yaml).
	ScopeDefault Scope = "default"
)

// CanonicalizeScope normalizes scope aliases (such as "account" -> ScopeOrg and
// "personal" -> ScopeUser) and rejects unknown scopes.
func CanonicalizeScope(raw string) (Scope, error) {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "org", "account":
		return ScopeOrg, nil
	case "user", "personal":
		return ScopeUser, nil
	case "conversation":
		return ScopeConversation, nil
	case "plugin":
		return ScopePlugin, nil
	case "default":
		return ScopeDefault, nil
	default:
		return "", fmt.Errorf("%w: %q", ErrInvalidScope, raw)
	}
}

func scopePriority(s Scope) int {
	switch s {
	case ScopeOrg:
		return 1
	case ScopeUser:
		return 2
	case ScopeConversation:
		return 3
	case ScopePlugin:
		return 4
	case ScopeDefault:
		return 5
	default:
		return 99
	}
}

// ParseOutcome maps a policy rule's `then` string ("allow", "ask", "block", or "deny")
// to a ports.PolicyOutcome.
func ParseOutcome(raw string) (ports.PolicyOutcome, error) {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "allow":
		return ports.PolicyOutcomeAllow, nil
	case "ask":
		return ports.PolicyOutcomeAsk, nil
	case "block", "deny":
		return ports.PolicyOutcomeDeny, nil
	default:
		return ports.PolicyOutcomeUnset, fmt.Errorf("%w: %q", ErrInvalidOutcome, raw)
	}
}

// PolicyRuleRecord mirrors the `policy_rules` database table (SCHEMA.md,
// db/migrations/0004_approvals_audit.sql).
type PolicyRuleRecord struct {
	ID                string `json:"id" yaml:"id"`
	AccountID         string `json:"account_id" yaml:"account_id"`
	Scope             string `json:"scope" yaml:"scope"`
	RuleID            string `json:"rule_id" yaml:"rule_id"`
	WhenCEL           string `json:"when_cel" yaml:"when_cel"`
	Then              string `json:"then" yaml:"then"`
	Reason            string `json:"reason,omitempty" yaml:"reason,omitempty"`
	GrantedOnKindCard bool   `json:"granted_on_kind_card" yaml:"granted_on_kind_card"`
	Version           int64  `json:"version" yaml:"version"`
}

// RuleSpec is a normalized policy rule ready for CEL compilation.
type RuleSpec struct {
	ID                string
	RecordID          string
	Scope             Scope
	RawScope          string
	When              string
	Then              ports.PolicyOutcome
	RawThen           string
	Reason            string
	GrantedOnKindCard bool
	Version           int64
	Source            string
}

// CompiledRule holds a compiled CEL rule program or, under CompileFailClosed,
// the compile error that forces fail-closed `ask` evaluation.
type CompiledRule struct {
	Spec       RuleSpec
	Program    celgo.Program
	CompileErr error
}

// EvalMeta carries non-secret correlation identifiers emitted on `pol.pol_cel` logs.
type EvalMeta struct {
	AccountID string
	BotID     string
	RunID     string
}

type compileConfig struct {
	env                     *celgo.Env
	costLimit               uint64
	evalBudget              time.Duration
	interruptCheckFrequency uint
	logger                  *slog.Logger
}

// Option configures compilation and evaluation limits on a RuleSet.
type Option func(*compileConfig)

// WithEnv supplies a pre-built CEL environment instead of creating a fresh one.
func WithEnv(env *celgo.Env) Option {
	return func(c *compileConfig) {
		if env != nil {
			c.env = env
		}
	}
}

// WithCostLimit overrides the per-rule runtime CEL cost limit (default DefaultCostLimit).
func WithCostLimit(limit uint64) Option {
	return func(c *compileConfig) {
		if limit > 0 {
			c.costLimit = limit
		}
	}
}

// WithEvalBudget overrides the per-rule evaluation time budget (default DefaultEvalBudget).
func WithEvalBudget(budget time.Duration) Option {
	return func(c *compileConfig) {
		if budget > 0 {
			c.evalBudget = budget
		}
	}
}

// WithInterruptCheckFrequency overrides how often comprehensions check ctx.Done().
func WithInterruptCheckFrequency(freq uint) Option {
	return func(c *compileConfig) {
		if freq > 0 {
			c.interruptCheckFrequency = freq
		}
	}
}

// WithLogger attaches a structured logger (typically telemetry.NewLogger) for
// `pol.pol_cel` evaluation events.
func WithLogger(logger *slog.Logger) Option {
	return func(c *compileConfig) {
		c.logger = logger
	}
}

func defaultCompileConfig(opts []Option) compileConfig {
	cfg := compileConfig{
		costLimit:               DefaultCostLimit,
		evalBudget:              DefaultEvalBudget,
		interruptCheckFrequency: DefaultInterruptCheckFrequency,
	}
	for _, opt := range opts {
		if opt != nil {
			opt(&cfg)
		}
	}
	return cfg
}

// RuleSet is an immutable, concurrency-safe collection of compiled CEL policy rules.
type RuleSet struct {
	rules      []CompiledRule
	costLimit  uint64
	evalBudget time.Duration
	logger     *slog.Logger
}

// Rules returns a defensive snapshot of the compiled rules in deterministic evaluation order.
func (rs *RuleSet) Rules() []CompiledRule {
	if rs == nil || len(rs.rules) == 0 {
		return nil
	}
	out := make([]CompiledRule, len(rs.rules))
	copy(out, rs.rules)
	return out
}

// DefaultRulesYAML returns a copy of the embedded default.cel.yaml policy file.
func DefaultRulesYAML() []byte {
	out := make([]byte, len(defaultRulesYAML))
	copy(out, defaultRulesYAML)
	return out
}

// DefaultRuleSpecs parses the embedded default.cel.yaml policy rules.
func DefaultRuleSpecs() ([]RuleSpec, error) {
	return ParseYAML(bytes.NewReader(defaultRulesYAML), ScopeDefault, "default.cel.yaml")
}

// DefaultRuleSet loads and compiles the embedded default.cel.yaml policy rules.
func DefaultRuleSet(opts ...Option) (*RuleSet, error) {
	specs, err := DefaultRuleSpecs()
	if err != nil {
		return nil, err
	}
	return Compile(specs, opts...)
}

type yamlRuleFile struct {
	Rules []yamlRuleEntry `yaml:"rules"`
}

// yamlRuleEntry deliberately omits granted_on_kind_card: plugin and YAML files
// can never grant kind-card exceptions (DESIGN.md section 15).
type yamlRuleEntry struct {
	ID     string `yaml:"id"`
	When   string `yaml:"when"`
	Then   string `yaml:"then"`
	Reason string `yaml:"reason"`
}

// ParseYAML decodes a `.cel.yaml` policy rule file into validated RuleSpecs.
// Unknown YAML fields (including `granted_on_kind_card`) are rejected.
func ParseYAML(r io.Reader, scope Scope, source string) ([]RuleSpec, error) {
	if r == nil {
		return nil, fmt.Errorf("%w: nil reader", ErrInvalidRule)
	}
	canonScope, err := CanonicalizeScope(string(scope))
	if err != nil {
		return nil, err
	}

	limited := io.LimitReader(r, MaxPluginFileBytes+1)
	raw, err := io.ReadAll(limited)
	if err != nil {
		return nil, fmt.Errorf("policy cel: read %s: %w", source, err)
	}
	if int64(len(raw)) > MaxPluginFileBytes {
		return nil, fmt.Errorf("%w: %s exceeds %d bytes", ErrFileTooLarge, source, MaxPluginFileBytes)
	}
	if len(bytes.TrimSpace(raw)) == 0 {
		return nil, fmt.Errorf("%w: %s is empty", ErrInvalidRule, source)
	}

	var doc yamlRuleFile
	dec := yaml.NewDecoder(bytes.NewReader(raw))
	dec.KnownFields(true)
	if err := dec.Decode(&doc); err != nil {
		return nil, fmt.Errorf("policy cel: parse %s: %w", source, err)
	}
	var extra any
	if err := dec.Decode(&extra); err != io.EOF {
		if err == nil {
			return nil, fmt.Errorf("%w: %s contains multiple YAML documents", ErrInvalidRule, source)
		}
		return nil, fmt.Errorf("policy cel: parse trailing %s: %w", source, err)
	}

	seen := make(map[string]struct{}, len(doc.Rules))
	specs := make([]RuleSpec, 0, len(doc.Rules))
	for i, entry := range doc.Rules {
		id := strings.TrimSpace(entry.ID)
		if id == "" {
			return nil, fmt.Errorf("%w: %s rule[%d] missing id", ErrInvalidRule, source, i)
		}
		if _, dup := seen[id]; dup {
			return nil, fmt.Errorf("%w: %s rule %q", ErrDuplicateRule, source, id)
		}
		seen[id] = struct{}{}

		when := strings.TrimSpace(entry.When)
		if when == "" {
			return nil, fmt.Errorf("%w: %s rule %q missing when", ErrInvalidRule, source, id)
		}
		outcome, err := ParseOutcome(entry.Then)
		if err != nil {
			return nil, fmt.Errorf("%s rule %q: %w", source, id, err)
		}
		specs = append(specs, RuleSpec{
			ID:                id,
			Scope:             canonScope,
			RawScope:          string(canonScope),
			When:              when,
			Then:              outcome,
			RawThen:           entry.Then,
			Reason:            strings.TrimSpace(entry.Reason),
			GrantedOnKindCard: false,
			Source:            source,
		})
	}
	return specs, nil
}

// LoadPluginFile reads and parses a plugin `.cel.yaml` policy file. Symlinks,
// non-regular files, and files over MaxPluginFileBytes are rejected.
func LoadPluginFile(path string) ([]RuleSpec, error) {
	trimmed := strings.TrimSpace(path)
	if trimmed == "" {
		return nil, fmt.Errorf("%w: empty plugin policy path", ErrInvalidRule)
	}
	cleanPath := filepath.Clean(trimmed)
	linfo, err := os.Lstat(cleanPath)
	if err != nil {
		return nil, fmt.Errorf("policy cel: stat %s: %w", cleanPath, err)
	}
	if linfo.Mode()&os.ModeSymlink != 0 {
		return nil, fmt.Errorf("%w: %s", ErrSymlinkNotAllowed, cleanPath)
	}
	if !linfo.Mode().IsRegular() {
		return nil, fmt.Errorf("%w: %s is not a regular file", ErrInvalidRule, cleanPath)
	}
	if linfo.Size() > MaxPluginFileBytes {
		return nil, fmt.Errorf("%w: %s exceeds %d bytes", ErrFileTooLarge, cleanPath, MaxPluginFileBytes)
	}

	f, err := os.Open(cleanPath)
	if err != nil {
		return nil, fmt.Errorf("policy cel: open %s: %w", cleanPath, err)
	}
	defer f.Close()

	finfo, err := f.Stat()
	if err != nil {
		return nil, fmt.Errorf("policy cel: fstat %s: %w", cleanPath, err)
	}
	if !finfo.Mode().IsRegular() || !os.SameFile(linfo, finfo) {
		return nil, fmt.Errorf("%w: %s changed during open", ErrSymlinkNotAllowed, cleanPath)
	}
	if finfo.Size() > MaxPluginFileBytes {
		return nil, fmt.Errorf("%w: %s exceeds %d bytes", ErrFileTooLarge, cleanPath, MaxPluginFileBytes)
	}

	return ParseYAML(f, ScopePlugin, cleanPath)
}

// LoadPluginFiles loads and concatenates rules from multiple plugin `.cel.yaml` files.
func LoadPluginFiles(paths []string) ([]RuleSpec, error) {
	var all []RuleSpec
	for _, p := range paths {
		specs, err := LoadPluginFile(p)
		if err != nil {
			return nil, err
		}
		all = append(all, specs...)
	}
	return all, nil
}

// LoadFromRepo paginates all policy rules for the context's tenant from a
// ports.PolicyRuleRepo[T] implementation. Returns ports.ErrMissingAccount when
// no account ID is attached to ctx.
func LoadFromRepo[T any](
	ctx context.Context,
	repo ports.PolicyRuleRepo[T],
	extract func(T) PolicyRuleRecord,
	filter map[string]string,
) ([]RuleSpec, error) {
	if repo == nil || extract == nil {
		return nil, fmt.Errorf("%w: repo and extractor are required", ports.ErrInvalidInput)
	}
	accountID, err := ports.RequireAccount(ctx)
	if err != nil {
		return nil, err
	}

	var specs []RuleSpec
	filterCopy := maps.Clone(filter)
	cursor := ""
	seenCursors := make(map[string]struct{})
	for pageNum := 0; pageNum < MaxRepoPages; pageNum++ {
		page, err := repo.List(ctx, ports.ListOpts{
			Cursor: cursor,
			Limit:  ports.MaxPageLimit,
			Filter: maps.Clone(filterCopy),
		})
		if err != nil {
			return nil, fmt.Errorf("policy cel: list policy_rules: %w", err)
		}
		for _, item := range page.Items {
			rec := extract(item)
			if rec.AccountID != "" && rec.AccountID != accountID {
				return nil, fmt.Errorf("%w: rule %q", ErrCrossTenantRecord, rec.RuleID)
			}
			specs = append(specs, ruleSpecFromRecord(rec))
		}
		if page.NextCursor == "" {
			break
		}
		if _, dup := seenCursors[page.NextCursor]; dup {
			return nil, fmt.Errorf("%w: cyclic pagination cursor", ErrInvalidRule)
		}
		seenCursors[page.NextCursor] = struct{}{}
		cursor = page.NextCursor
		if pageNum == MaxRepoPages-1 {
			return nil, fmt.Errorf("%w: exceeded max pagination pages (%d)", ErrInvalidRule, MaxRepoPages)
		}
	}
	return specs, nil
}

// LoadPolicyRules loads policy rules from a PolicyRuleRepo storing PolicyRuleRecord values.
func LoadPolicyRules(
	ctx context.Context,
	repo ports.PolicyRuleRepo[PolicyRuleRecord],
	filter map[string]string,
) ([]RuleSpec, error) {
	return LoadFromRepo(ctx, repo, func(r PolicyRuleRecord) PolicyRuleRecord { return r }, filter)
}

func ruleSpecFromRecord(rec PolicyRuleRecord) RuleSpec {
	id := strings.TrimSpace(rec.RuleID)
	if id == "" {
		id = strings.TrimSpace(rec.ID)
	}
	scope, _ := CanonicalizeScope(rec.Scope)
	outcome, _ := ParseOutcome(rec.Then)
	return RuleSpec{
		ID:                id,
		RecordID:          strings.TrimSpace(rec.ID),
		Scope:             scope,
		RawScope:          rec.Scope,
		When:              rec.WhenCEL,
		Then:              outcome,
		RawThen:           rec.Then,
		Reason:            strings.TrimSpace(rec.Reason),
		GrantedOnKindCard: rec.GrantedOnKindCard,
		Version:           rec.Version,
		Source:            "policy_rules",
	}
}

// Compile strictly validates and compiles all specs into an immutable RuleSet.
// Any invalid scope, outcome, duplicate (scope, id), or CEL compile/type error
// is returned immediately.
func Compile(specs []RuleSpec, opts ...Option) (*RuleSet, error) {
	return compileRuleSet(specs, false, opts...)
}

// CompileFailClosed compiles specs into a RuleSet where any rule that fails
// validation or CEL compilation is preserved as a fail-closed sentinel that
// evaluates to PolicyOutcomeAsk with reason "rule error: <id>".
func CompileFailClosed(specs []RuleSpec, opts ...Option) (*RuleSet, error) {
	return compileRuleSet(specs, true, opts...)
}

func compileRuleSet(specs []RuleSpec, failClosed bool, opts ...Option) (*RuleSet, error) {
	cfg := defaultCompileConfig(opts)
	env := cfg.env
	if env == nil {
		var err error
		env, err = NewEnv()
		if err != nil {
			return nil, fmt.Errorf("policy cel: create env: %w", err)
		}
	}

	type scopeIDKey struct {
		scope Scope
		id    string
	}
	seen := make(map[scopeIDKey]struct{}, len(specs))
	compiled := make([]CompiledRule, 0, len(specs))

	for i, raw := range specs {
		spec, err := normalizeSpec(raw, i)
		if err != nil {
			if !failClosed {
				return nil, err
			}
			compiled = append(compiled, CompiledRule{Spec: spec, CompileErr: err})
			continue
		}

		key := scopeIDKey{scope: spec.Scope, id: spec.ID}
		if _, dup := seen[key]; dup {
			dupErr := fmt.Errorf("%w: scope=%s id=%q", ErrDuplicateRule, spec.Scope, spec.ID)
			if !failClosed {
				return nil, dupErr
			}
			compiled = append(compiled, CompiledRule{Spec: spec, CompileErr: dupErr})
			continue
		}
		seen[key] = struct{}{}

		prog, err := compileProgram(env, spec.When, cfg.costLimit, cfg.interruptCheckFrequency)
		if err != nil {
			wrapped := fmt.Errorf("rule %q: %w", spec.ID, err)
			if !failClosed {
				return nil, wrapped
			}
			compiled = append(compiled, CompiledRule{Spec: spec, CompileErr: wrapped})
			continue
		}

		compiled = append(compiled, CompiledRule{
			Spec:    spec,
			Program: prog,
		})
	}

	slices.SortStableFunc(compiled, func(a, b CompiledRule) int {
		if pa, pb := scopePriority(a.Spec.Scope), scopePriority(b.Spec.Scope); pa != pb {
			return pa - pb
		}
		if a.Spec.ID != b.Spec.ID {
			return strings.Compare(a.Spec.ID, b.Spec.ID)
		}
		return strings.Compare(a.Spec.RecordID, b.Spec.RecordID)
	})

	return &RuleSet{
		rules:      compiled,
		costLimit:  cfg.costLimit,
		evalBudget: cfg.evalBudget,
		logger:     cfg.logger,
	}, nil
}

func normalizeSpec(raw RuleSpec, index int) (RuleSpec, error) {
	spec := raw
	spec.ID = strings.TrimSpace(spec.ID)
	spec.RecordID = strings.TrimSpace(spec.RecordID)
	spec.Reason = strings.TrimSpace(spec.Reason)
	spec.When = strings.TrimSpace(spec.When)

	if spec.ID == "" {
		if spec.RecordID != "" {
			spec.ID = spec.RecordID
		} else {
			spec.ID = fmt.Sprintf("rule#%d", index)
		}
		return spec, fmt.Errorf("%w: rule[%d] missing id", ErrInvalidRule, index)
	}

	scopeInput := string(spec.Scope)
	if scopeInput == "" {
		scopeInput = spec.RawScope
	}
	canonScope, err := CanonicalizeScope(scopeInput)
	if err != nil {
		return spec, fmt.Errorf("rule %q: %w", spec.ID, err)
	}
	spec.Scope = canonScope

	outcomeInput := string(spec.Then)
	if outcomeInput == "" {
		outcomeInput = spec.RawThen
	}
	outcome, err := ParseOutcome(outcomeInput)
	if err != nil {
		return spec, fmt.Errorf("rule %q: %w", spec.ID, err)
	}
	spec.Then = outcome

	if spec.Scope == ScopePlugin || spec.Scope == ScopeDefault {
		spec.GrantedOnKindCard = false
	}

	if spec.When == "" {
		return spec, fmt.Errorf("%w: rule %q missing when", ErrInvalidRule, spec.ID)
	}
	return spec, nil
}

func compileProgram(env *celgo.Env, expr string, costLimit uint64, interruptFreq uint) (celgo.Program, error) {
	ast, err := CompileExpression(env, expr)
	if err != nil {
		return nil, err
	}
	// Deliberately omit cel.OptOptimize so constant errors like division by zero
	// are not folded away at compile time and exercise fail-closed evaluation.
	prog, err := env.Program(
		ast,
		celgo.CostLimit(costLimit),
		celgo.InterruptCheckFrequency(interruptFreq),
	)
	if err != nil {
		return nil, fmt.Errorf("policy cel: program: %w", err)
	}
	return prog, nil
}

// Evaluate evaluates every rule in rs against act using cost limits and the
// per-rule time budget, returning the strictest matching decision. Any rule
// evaluation error, cost overrun, or deadline timeout fails closed to ask with
// reason `rule error: <id>` without weakening a stricter deny decision.
func (rs *RuleSet) Evaluate(ctx context.Context, act Action) ports.PolicyDecision {
	return rs.EvaluateWithMeta(ctx, act, EvalMeta{BotID: act.Bot})
}

// EvaluateWithMeta evaluates rs against act and emits structured `pol.pol_cel`
// telemetry logs carrying account_id, bot_id, run_id, and outcome (never
// logging recipient emails, secrets, or tool arguments).
func (rs *RuleSet) EvaluateWithMeta(ctx context.Context, act Action, meta EvalMeta) ports.PolicyDecision {
	if rs == nil || len(rs.rules) == 0 {
		return ports.PolicyDecision{Outcome: ports.PolicyOutcomeUnset}
	}
	if ctx == nil {
		ctx = context.Background()
	}

	norm := act.normalized()
	vars := map[string]any{"action": norm}

	strictest := ports.PolicyDecision{Outcome: ports.PolicyOutcomeUnset}
	for _, r := range rs.rules {
		matched, err := rs.evalOneRule(ctx, r, vars)
		if err != nil {
			errDecision := ports.PolicyDecision{
				Outcome: ports.PolicyOutcomeAsk,
				Kind:    ports.ActionKind(norm.Kind),
				RuleID:  r.Spec.ID,
				Reason:  "rule error: " + r.Spec.ID,
				Step:    "rule",
			}
			strictest = stricterDecision(strictest, errDecision)
			continue
		}
		if !matched {
			continue
		}
		cand := ports.PolicyDecision{
			Outcome:           r.Spec.Then,
			Kind:              ports.ActionKind(norm.Kind),
			RuleID:            r.Spec.ID,
			Reason:            r.Spec.Reason,
			Step:              "rule",
			GrantedOnKindCard: r.Spec.Then == ports.PolicyOutcomeAllow && r.Spec.GrantedOnKindCard,
		}
		strictest = stricterDecision(strictest, cand)
	}

	if rs.logger != nil {
		outcomeLabel := string(strictest.Outcome)
		if outcomeLabel == "" {
			outcomeLabel = "unset"
		}
		botID := meta.BotID
		if botID == "" {
			botID = norm.Bot
		}
		rs.logger.InfoContext(ctx, "pol.pol_cel",
			slog.String("account_id", meta.AccountID),
			slog.String("bot_id", botID),
			slog.String("run_id", meta.RunID),
			slog.String("outcome", outcomeLabel),
			slog.String("rule_id", strictest.RuleID),
		)
	}

	return strictest
}

func (rs *RuleSet) evalOneRule(ctx context.Context, r CompiledRule, vars map[string]any) (matched bool, err error) {
	if r.CompileErr != nil {
		return false, r.CompileErr
	}
	if r.Program == nil {
		return false, fmt.Errorf("policy cel: nil program for rule %q", r.Spec.ID)
	}

	budget := rs.evalBudget
	if budget <= 0 {
		budget = DefaultEvalBudget
	}
	evalCtx, cancel := context.WithTimeout(ctx, budget)
	defer cancel()

	if err := evalCtx.Err(); err != nil {
		return false, err
	}

	defer func() {
		if rec := recover(); rec != nil {
			matched = false
			err = fmt.Errorf("policy cel: panic evaluating rule %q", r.Spec.ID)
		}
	}()

	out, _, evalErr := r.Program.ContextEval(evalCtx, vars)
	if evalErr != nil {
		return false, evalErr
	}
	if ctxErr := evalCtx.Err(); ctxErr != nil {
		return false, ctxErr
	}
	if out == nil {
		return false, fmt.Errorf("policy cel: nil result for rule %q", r.Spec.ID)
	}
	val, ok := out.Value().(bool)
	if !ok {
		return false, fmt.Errorf("policy cel: non-boolean result %T for rule %q", out.Value(), r.Spec.ID)
	}
	return val, nil
}

func outcomeRank(o ports.PolicyOutcome) int {
	switch o {
	case ports.PolicyOutcomeDeny:
		return 3
	case ports.PolicyOutcomeAsk:
		return 2
	case ports.PolicyOutcomeAllow:
		return 1
	default:
		return 0
	}
}

func stricterDecision(cur, cand ports.PolicyDecision) ports.PolicyDecision {
	curRank := outcomeRank(cur.Outcome)
	candRank := outcomeRank(cand.Outcome)
	if candRank > curRank {
		return cand
	}
	if candRank == curRank && cur.Outcome == ports.PolicyOutcomeAllow {
		if !cur.GrantedOnKindCard && cand.GrantedOnKindCard {
			return cand
		}
	}
	return cur
}
