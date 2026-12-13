package selection

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"os"
	"strings"
	"sync"

	celgo "github.com/google/cel-go/cel"

	"github.com/hugo-ai/hugo/internal/agent/loop"
	"github.com/hugo-ai/hugo/internal/agent/park"
	"github.com/hugo-ai/hugo/internal/bot/app"
	"github.com/hugo-ai/hugo/internal/bot/eventlog"
	"github.com/hugo-ai/hugo/internal/engine/hugoinference"
	"github.com/hugo-ai/hugo/internal/engine/registry"
	"github.com/hugo-ai/hugo/internal/engine/xai"
	policycards "github.com/hugo-ai/hugo/internal/policy/cards"
	policycel "github.com/hugo-ai/hugo/internal/policy/cel"
	policyengine "github.com/hugo-ai/hugo/internal/policy/engine"
	"github.com/hugo-ai/hugo/internal/policy/taint"
	"github.com/hugo-ai/hugo/internal/store/approvals"
	"github.com/hugo-ai/hugo/internal/store/modelprofiles"
	"github.com/hugo-ai/hugo/pkg/ports"
)

const (
	// CloudURLSecretEnv overrides the hugo-cloud origin URL for F22 calls.
	CloudURLSecretEnv = "HUGO_CLOUD_URL"

	// CloudTokenSecretRef is the ports.Secrets ref read for paired cloud bearer auth.
	CloudTokenSecretRef = "keychain:hugod/cloud_device_token"
)

type wiredBundle struct {
	orch           *Orchestrator
	parkMgr        *park.Manager
	registry       *registry.Registry
	tools          *loop.ToolRegistry
	approvalsStore *approvals.Store
	policy         ports.Policy
	taintTracker   *taint.Tracker
}

var (
	wiredMu sync.RWMutex
	wired   = make(map[*app.App]*wiredBundle)
)

// Wire constructs and attaches a hybrid F22 selection Orchestrator onto hugod's
// App composition root (cmd/hugod/wire.go), backed by the synced local SQLite
// account_model_policies store (CAP-MDL-SCHEMA), ENG-CATALOG registry,
// taint-guarded + CEL-ruled policy engine (default.cel.yaml + SQLite policy_rules),
// hash-chained approvals.AuditChain (audit_events), checkpoint-backed park.Manager,
// and hugo-cloud HTTP client.
//
// Downstream registrars may customize or replace the local runner after startup
// via FromApp(a).SetLocalRunner / SetLocalRunnerResolver, or register local tools
// onto ToolsFromApp(a).
func Wire(a *app.App) error {
	if a == nil {
		return fmt.Errorf("selection: app is nil")
	}

	mpStore, ok := modelprofiles.LookupBotStore(a)
	if !ok || mpStore == nil {
		// Lightweight bootstrap apps without a SQLite store skip orchestrator wiring.
		return nil
	}

	reg := xai.RegistryFromApp(a)
	if reg == nil {
		reg = registry.New(
			registry.WithSecrets(a.Secrets),
			registry.WithClock(a.Clock),
			registry.WithLogger(a.Logger),
		)
	}

	var (
		localRunner    LocalRunExecutor
		parkMgr        *park.Manager
		toolReg        *loop.ToolRegistry
		approvalsStore *approvals.Store
		guardedPolicy  ports.Policy
		taintTracker   *taint.Tracker
	)
	if evLog := eventlog.FromApp(a); evLog != nil {
		toolReg = loop.NewToolRegistry()

		celEnv, err := policycel.NewEnv()
		if err != nil {
			return fmt.Errorf("selection: init CEL env: %w", err)
		}
		defaultRules, err := policycel.DefaultRuleSet(policycel.WithEnv(celEnv))
		if err != nil {
			return fmt.Errorf("selection: load default CEL ruleset: %w", err)
		}

		taintTracker = taint.New(taint.WithLogger(a.Logger))

		polOpts := []policyengine.Option{
			policyengine.WithRuleSet(defaultRules),
			policyengine.WithTaintChecker(taintTracker),
			policyengine.WithLogger(a.Logger),
			policyengine.WithTelemetry(a.Telemetry),
		}

		var auditRec loop.AuditRecorder = loop.NewMemoryAuditRecorder()
		if a.Store != nil && a.Store.DB() != nil {
			apStore, err := approvals.Open(
				approvals.DialectSQLite,
				a.Store.DB(),
				approvals.WithClock(a.Clock),
				approvals.WithLogger(a.Logger),
			)
			if err != nil {
				return fmt.Errorf("selection: init approvals store: %w", err)
			}
			approvalsStore = apStore
			auditRec = &chainAuditRecorder{
				chain: apStore.AuditChain(),
				clock: a.Clock,
			}
			polOpts = append(polOpts, policyengine.WithRuleProvider(&sqliteRuleProvider{
				repo: apStore.PolicyRules(),
				env:  celEnv,
			}))
		}

		polEngine := policyengine.New(polOpts...)
		guardedPolicy = taint.NewGuard(polEngine, taintTracker, taint.WithGuardLogger(a.Logger))

		if a.Store != nil && a.Store.DB() != nil {
			cpStore, err := park.NewSQLiteStore(context.Background(), a.Store.DB(), a.Clock)
			if err != nil {
				return fmt.Errorf("selection: init checkpoint store: %w", err)
			}
			mgr, err := park.NewManager(park.ManagerConfig{
				Store:     cpStore,
				Events:    evLog,
				Tools:     toolReg,
				Policy:    guardedPolicy,
				Audit:     auditRec,
				Registry:  reg,
				Clock:     a.Clock,
				Telemetry: a.Telemetry,
			})
			if err != nil {
				return fmt.Errorf("selection: init park manager: %w", err)
			}
			parkMgr = mgr
			localRunner = NewParkManagerExecutor(mgr)
		} else {
			runner, err := loop.NewRunner(loop.RunnerConfig{
				Events:    evLog,
				Tools:     toolReg,
				Policy:    guardedPolicy,
				Audit:     auditRec,
				Registry:  reg,
				Clock:     a.Clock,
				Telemetry: a.Telemetry,
			})
			if err != nil {
				return fmt.Errorf("selection: build local run loop: %w", err)
			}
			localRunner = runner
		}
	}

	cloudURL := strings.TrimSpace(os.Getenv(CloudURLSecretEnv))
	if cloudURL == "" {
		cloudURL = hugoinference.DefaultBaseURL
	}
	cloudClient, err := NewCloudClient(CloudClientConfig{
		BaseURL: cloudURL,
		TokenProvider: func(ctx context.Context) (string, error) {
			if a.Secrets == nil {
				return "", nil
			}
			tok, getErr := a.Secrets.Get(ctx, CloudTokenSecretRef)
			if errors.Is(getErr, ports.ErrNotFound) {
				return "", nil
			}
			return tok, getErr
		},
	})
	if err != nil {
		return fmt.Errorf("selection: build cloud client: %w", err)
	}

	orch, err := NewOrchestrator(OrchestratorConfig{
		Registry:      reg,
		Policies:      mpStore.Policies(),
		CloudSelector: cloudClient,
		CloudRunner:   cloudClient,
		Evictor:       cloudClient,
		LocalRunner:   localRunner,
		Receipts:      mpStore.Receipts(),
		Clock:         a.Clock,
		Logger:        a.Logger,
	})
	if err != nil {
		return fmt.Errorf("selection: build orchestrator: %w", err)
	}

	wiredMu.Lock()
	wired[a] = &wiredBundle{
		orch:           orch,
		parkMgr:        parkMgr,
		registry:       reg,
		tools:          toolReg,
		approvalsStore: approvalsStore,
		policy:         guardedPolicy,
		taintTracker:   taintTracker,
	}
	wiredMu.Unlock()

	a.AddCloseHook(func(context.Context) error {
		wiredMu.Lock()
		delete(wired, a)
		wiredMu.Unlock()
		return nil
	})
	return nil
}

// FromApp returns the selection Orchestrator wired onto a by Wire, or nil if none.
func FromApp(a *app.App) *Orchestrator {
	if a == nil {
		return nil
	}
	wiredMu.RLock()
	defer wiredMu.RUnlock()
	if b := wired[a]; b != nil {
		return b.orch
	}
	return nil
}

// ParkManagerFromApp returns the policy-gated, audited *park.Manager wired for
// local:* selection execution on a, or nil if none.
func ParkManagerFromApp(a *app.App) *park.Manager {
	if a == nil {
		return nil
	}
	wiredMu.RLock()
	defer wiredMu.RUnlock()
	if b := wired[a]; b != nil {
		return b.parkMgr
	}
	return nil
}

// RegistryFromApp returns the ENG-CATALOG *registry.Registry bound to the
// selection Orchestrator on a, or nil if none.
func RegistryFromApp(a *app.App) *registry.Registry {
	if a == nil {
		return nil
	}
	wiredMu.RLock()
	defer wiredMu.RUnlock()
	if b := wired[a]; b != nil {
		return b.registry
	}
	return nil
}

// ToolsFromApp returns the *loop.ToolRegistry bound to the wired local runner on a, or nil.
func ToolsFromApp(a *app.App) *loop.ToolRegistry {
	if a == nil {
		return nil
	}
	wiredMu.RLock()
	defer wiredMu.RUnlock()
	if b := wired[a]; b != nil {
		return b.tools
	}
	return nil
}

// ApprovalsStoreFromApp returns the SQLite *approvals.Store backing the wired
// hash-chained AuditChain and PolicyRules repository on a, or nil if none.
func ApprovalsStoreFromApp(a *app.App) *approvals.Store {
	if a == nil {
		return nil
	}
	wiredMu.RLock()
	defer wiredMu.RUnlock()
	if b := wired[a]; b != nil {
		return b.approvalsStore
	}
	return nil
}

// PolicyFromApp returns the taint-guarded, CEL-ruled ports.Policy wired for
// local:* selection execution on a, or nil if none.
func PolicyFromApp(a *app.App) ports.Policy {
	if a == nil {
		return nil
	}
	wiredMu.RLock()
	defer wiredMu.RUnlock()
	if b := wired[a]; b != nil {
		return b.policy
	}
	return nil
}

// TaintTrackerFromApp returns the sticky *taint.Tracker bound to the wired
// local selection policy guard on a, or nil if none.
func TaintTrackerFromApp(a *app.App) *taint.Tracker {
	if a == nil {
		return nil
	}
	wiredMu.RLock()
	defer wiredMu.RUnlock()
	if b := wired[a]; b != nil {
		return b.taintTracker
	}
	return nil
}

// chainAuditRecorder persists pre-dispatch tool audit entries through
// approvals.AuditChain.Append so every audit_events row carries a strictly
// monotonic Crockford Base32 ULID and tamper-evident SHA-256 hash chain.
type chainAuditRecorder struct {
	chain *approvals.AuditChain
	clock ports.Clock
}

func (r *chainAuditRecorder) Record(ctx context.Context, entry loop.AuditEntry) (string, error) {
	if err := ctx.Err(); err != nil {
		return "", err
	}
	if r == nil || r.chain == nil {
		return "", fmt.Errorf("%w: audit chain is not configured", ErrUnavailable)
	}
	acct := strings.TrimSpace(entry.AccountID)
	if acct == "" {
		if a, ok := ports.AccountFromContext(ctx); ok {
			acct = strings.TrimSpace(a)
		}
	}
	if acct == "" {
		return "", ports.ErrMissingAccount
	}

	at := entry.At
	if at.IsZero() {
		if r.clock != nil {
			at = r.clock.Now().UTC()
		} else {
			at = ports.RealClock{}.Now().UTC()
		}
	}

	actor := strings.TrimSpace(entry.Origin)
	if actor == "" {
		actor = "system"
	}
	action := strings.TrimSpace(entry.ToolName)
	if action == "" {
		action = "tool"
	}
	outcome := strings.TrimSpace(entry.Outcome)
	if outcome == "" {
		outcome = "recorded"
	}

	ev := approvals.AuditEvent{
		// Always leave ID empty so AuditChain.Append generates a strictly
		// monotonic Crockford Base32 ULID and cannot be poisoned by non-ULID IDs.
		AccountID: acct,
		At:        at,
		Actor:     actor,
		BotID:     optionalStringPtr(entry.BotID),
		RunID:     optionalStringPtr(entry.RunID),
		Action:    action,
		Kind:      optionalStringPtr(string(entry.Kind)),
		Target:    optionalStringPtr(entry.CallID),
		RuleID:    optionalStringPtr(entry.Decision.RuleID),
		Outcome:   outcome,
	}
	persisted, err := r.chain.Append(ports.WithAccount(ctx, acct), ev)
	if err != nil {
		return "", err
	}
	return persisted.ID, nil
}

func optionalStringPtr(raw string) *string {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return nil
	}
	return &trimmed
}

// sqliteRuleProvider implements policyengine.RuleProvider backed by the local
// SQLite `policy_rules` table via approvals.PolicyRuleRepo.
type sqliteRuleProvider struct {
	repo ports.PolicyRuleRepo[approvals.PolicyRule]
	env  *celgo.Env
}

func (p *sqliteRuleProvider) RulesFor(ctx context.Context, req ports.PolicyRequest) (*policycel.RuleSet, error) {
	if p == nil || p.repo == nil {
		return nil, nil
	}
	acct := strings.TrimSpace(req.AccountID)
	if acct == "" {
		if ctxAcct, ok := ports.AccountFromContext(ctx); ok {
			acct = strings.TrimSpace(ctxAcct)
		}
	}
	if acct == "" {
		return nil, ports.ErrMissingAccount
	}

	specs, err := policycel.LoadFromRepo(
		ports.WithAccount(ctx, acct),
		p.repo,
		extractApprovalsPolicyRule,
		nil,
	)
	if err != nil {
		return nil, err
	}
	if len(specs) == 0 {
		return nil, nil
	}
	reqTarget := canonicalTargetFromPolicyRequest(req)
	filtered := specs[:0]
	for _, spec := range specs {
		if !approvalRuleTargetMatches(spec, reqTarget) {
			continue
		}
		filtered = append(filtered, spec)
	}
	if len(filtered) == 0 {
		return nil, nil
	}
	return policycel.CompileFailClosed(filtered, policycel.WithEnv(p.env))
}

// canonicalTargetFromPolicyRequest mirrors cards.Service.CreateCard target
// normalization: when req.Target is set, normalize it through
// cards.CanonicalTarget's meta target path; otherwise derive site, recipients
// (including JSON array/plural fields on to/recipient/recipients/cc and
// metadata), and pass req.Metadata into cards.CanonicalTarget.
func canonicalTargetFromPolicyRequest(req ports.PolicyRequest) string {
	if t := strings.TrimSpace(req.Target); t != "" {
		return policycards.CanonicalTarget(req.Call.Name, req.Site, req.Recipients, nil, map[string]string{"target": t})
	}
	args := decodePolicyArgsMap(req.Call.Arguments)
	meta := req.Metadata

	site := strings.TrimSpace(req.Site)
	if site == "" {
		site = firstNonEmptyString(
			metaPolicyString(meta, "site"),
			argPolicyString(args, "site", "domain", "host"),
			hostFromPolicyURL(firstNonEmptyString(
				argPolicyString(args, "url", "page_url", "href", "endpoint"),
				metaPolicyString(meta, "url"),
			)),
		)
	}
	recipients := nonEmptyTrimmedStrings(req.Recipients)
	if len(recipients) == 0 {
		recipients = extractPolicyRecipients(args, meta)
	}
	return policycards.CanonicalTarget(req.Call.Name, site, recipients, args, meta)
}

func decodePolicyArgsMap(raw json.RawMessage) map[string]any {
	if len(raw) == 0 {
		return nil
	}
	var out map[string]any
	if err := json.Unmarshal(raw, &out); err != nil {
		return nil
	}
	return out
}

func nonEmptyTrimmedStrings(in []string) []string {
	if len(in) == 0 {
		return nil
	}
	var out []string
	for _, s := range in {
		if trimmed := strings.TrimSpace(s); trimmed != "" {
			out = append(out, trimmed)
		}
	}
	return out
}

func extractPolicyRecipients(args map[string]any, meta map[string]string) []string {
	var out []string
	add := func(v string) {
		for _, part := range strings.Split(v, ",") {
			if s := strings.TrimSpace(part); s != "" {
				out = append(out, s)
			}
		}
	}
	for _, k := range []string{"recipients", "to", "recipient", "cc"} {
		val, ok := args[k]
		if !ok || val == nil {
			continue
		}
		switch typed := val.(type) {
		case string:
			add(typed)
		case []any:
			for _, elem := range typed {
				if s, ok := elem.(string); ok {
					add(s)
				}
			}
		case []string:
			for _, s := range typed {
				add(s)
			}
		}
	}
	for _, k := range []string{"recipients", "to", "recipient"} {
		if s := metaPolicyString(meta, k); s != "" {
			add(s)
		}
	}
	return out
}

func firstNonEmptyString(values ...string) string {
	for _, v := range values {
		if s := strings.TrimSpace(v); s != "" {
			return s
		}
	}
	return ""
}

func metaPolicyString(meta map[string]string, keys ...string) string {
	for _, k := range keys {
		if s := strings.TrimSpace(meta[k]); s != "" {
			return s
		}
	}
	return ""
}

func argPolicyString(args map[string]any, keys ...string) string {
	for _, k := range keys {
		val, ok := args[k]
		if !ok || val == nil {
			continue
		}
		switch v := val.(type) {
		case string:
			if s := strings.TrimSpace(v); s != "" {
				return s
			}
		case fmt.Stringer:
			if s := strings.TrimSpace(v.String()); s != "" {
				return s
			}
		}
	}
	return ""
}

func hostFromPolicyURL(raw string) string {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return ""
	}
	parsed, err := url.Parse(raw)
	if err != nil {
		return ""
	}
	return parsed.Hostname()
}

func approvalRuleTargetMatches(spec policycel.RuleSpec, reqTarget string) bool {
	if !strings.HasPrefix(spec.ID, "approval:") {
		return true
	}
	const marker = "[target="
	idx := strings.LastIndex(spec.Reason, marker)
	if idx < 0 {
		return true
	}
	rest := spec.Reason[idx+len(marker):]
	end := strings.IndexByte(rest, ']')
	if end < 0 {
		return true
	}
	expected := strings.TrimSpace(rest[:end])
	if expected == "" {
		return true
	}
	return expected == reqTarget
}

func extractApprovalsPolicyRule(rec approvals.PolicyRule) policycel.PolicyRuleRecord {
	var reason string
	if rec.Reason != nil {
		reason = *rec.Reason
	}
	return policycel.PolicyRuleRecord{
		ID:                rec.ID,
		AccountID:         rec.AccountID,
		Scope:             rec.Scope,
		RuleID:            rec.RuleID,
		WhenCEL:           rec.WhenCEL,
		Then:              rec.Then,
		Reason:            reason,
		GrantedOnKindCard: rec.GrantedOnKindCard,
		Version:           rec.Version,
	}
}
