import { useState, type FormEvent } from 'react';
import {
  Button,
  Card,
  CardContent,
  CardDescription,
  CardHeader,
  CardTitle,
  EntityLabel,
  Input,
  ScreenState,
  StatusPill,
  Switch,
  type ScreenLifecycleState,
  type StatusTone,
} from '../../components/ui';
import { PermissionGate, useOnlineStatus, usePermissions } from '../../app/auth';
import {
  POLICY_ACTION_KINDS,
  POLICY_OUTCOMES,
  POLICY_SCOPES,
  POLICY_TEST_MODES,
  usePolicyRulesQuery,
  usePutPolicyRulesMutation,
  useTestPolicyRulesMutation,
  type PolicyOutcome,
  type PolicyRule,
  type PolicyRulesPutInput,
  type PolicyRulesPutResult,
  type PolicyScope,
  type PolicyTestInput,
  type PolicyTestMode,
  type PolicyTestResult,
} from './queries';

function outcomeTone(outcome: string | undefined): { tone: StatusTone; label: string } {
  switch ((outcome ?? '').toLowerCase()) {
    case 'allow':
      return { tone: 'ok', label: 'Allow' };
    case 'ask':
      return { tone: 'warn', label: 'Ask' };
    case 'block':
    case 'deny':
      return { tone: 'error', label: 'Deny' };
    default:
      return { tone: 'idle', label: outcome || 'Unknown' };
  }
}

export function PoliciesRoute() {
  const online = useOnlineStatus();
  const { permissionsLoaded, hasPermission } = usePermissions();

  const canRead = hasPermission('policy', 'read');
  const canAdmin = hasPermission('policy', 'admin');

  const rulesQuery = usePolicyRulesQuery(permissionsLoaded && canRead);
  const putMutation = usePutPolicyRulesMutation();
  const testMutation = useTestPolicyRulesMutation();

  // Rule editor draft
  const [editingId, setEditingId] = useState<string | undefined>(undefined);
  const [baseVersion, setBaseVersion] = useState<number | undefined>(undefined);
  const [scope, setScope] = useState<PolicyScope>('org');
  const [ruleId, setRuleId] = useState('');
  const [whenCel, setWhenCel] = useState('action.kind == "send"');
  const [thenOutcome, setThenOutcome] = useState<PolicyOutcome>('ask');
  const [reason, setReason] = useState('');
  const [grantedOnKindCard, setGrantedOnKindCard] = useState(false);

  // Sample action dry-run tester
  const [testKind, setTestKind] = useState<string>('send');
  const [testTool, setTestTool] = useState('email_send');
  const [testSite, setTestSite] = useState('crm.acme.test');
  const [testOrigin, setTestOrigin] = useState('person');
  const [testAmountUsd, setTestAmountUsd] = useState('');
  const [testMode, setTestMode] = useState<PolicyTestMode>('ask');
  const [testTainted, setTestTainted] = useState(false);
  const [includeStored, setIncludeStored] = useState(true);

  const [saveResult, setSaveResult] = useState<PolicyRulesPutResult | null>(null);
  const [saveError, setSaveError] = useState<string | null>(null);
  const [testResult, setTestResult] = useState<PolicyTestResult | null>(null);
  const [testError, setTestError] = useState<string | null>(null);

  if (permissionsLoaded && !canRead) {
    return (
      <section data-testid="screen-portal-policies" className="space-y-4">
        <div data-testid="shell-forbidden">
          <ScreenState
            state="error"
            errorMessage="You do not have permission to view approval policies."
          />
        </div>
      </section>
    );
  }

  const rules = rulesQuery.data?.items ?? [];

  let lifecycle: ScreenLifecycleState = 'ready';
  if (!online && !rulesQuery.data) {
    lifecycle = 'offline';
  } else if (!permissionsLoaded || (rulesQuery.isPending && !rulesQuery.data)) {
    lifecycle = 'loading';
  } else if (rulesQuery.isError && !rulesQuery.data) {
    lifecycle = 'error';
  } else if (!online) {
    lifecycle = 'offline';
  } else if (rules.length === 0) {
    lifecycle = 'empty';
  }

  function loadRuleIntoEditor(rule: PolicyRule) {
    setSaveError(null);
    setEditingId(rule.id);
    setBaseVersion(rule.version);
    const nextScope = POLICY_SCOPES.find((s) => s === rule.scope) ?? 'org';
    setScope(nextScope);
    setRuleId(rule.rule_id ?? '');
    setWhenCel(rule.when_cel ?? '');
    const nextOutcome = POLICY_OUTCOMES.find((o) => o === rule.then) ?? 'ask';
    setThenOutcome(nextOutcome);
    setReason(rule.reason ?? '');
    setGrantedOnKindCard(Boolean(rule.granted_on_kind_card));
  }

  function resetEditor() {
    setSaveError(null);
    setEditingId(undefined);
    setBaseVersion(undefined);
    setScope('org');
    setRuleId('');
    setWhenCel('action.kind == "send"');
    setThenOutcome('ask');
    setReason('');
    setGrantedOnKindCard(false);
  }

  async function handleSaveRule(event: FormEvent<HTMLFormElement>) {
    event.preventDefault();
    setSaveError(null);
    setSaveResult(null);

    const trimmedRuleId = ruleId.trim();
    const trimmedCel = whenCel.trim();
    if (!trimmedRuleId || !trimmedCel) {
      setSaveError('Rule ID and CEL expression are required.');
      return;
    }

    const body: PolicyRulesPutInput = {
      ...(editingId ? { id: editingId } : {}),
      scope,
      rule_id: trimmedRuleId,
      when_cel: trimmedCel,
      then: thenOutcome,
      ...(reason.trim() ? { reason: reason.trim() } : {}),
      granted_on_kind_card: grantedOnKindCard,
      ...(baseVersion !== undefined ? { base_version: baseVersion } : {}),
    };

    try {
      const saved = await putMutation.mutateAsync(body);
      setSaveResult(saved);
      if (saved.id) {
        setEditingId(saved.id);
      }
      if (saved.version !== undefined) {
        setBaseVersion(saved.version);
      }
    } catch (err) {
      setSaveError(err instanceof Error ? err.message : 'Could not save policy rules.');
    }
  }

  async function handleTestAction(event: FormEvent<HTMLFormElement>) {
    event.preventDefault();
    setTestError(null);
    setTestResult(null);

    const parsedAmount = testAmountUsd.trim() ? Number(testAmountUsd.trim()) : undefined;
    if (parsedAmount !== undefined && Number.isNaN(parsedAmount)) {
      setTestError('Amount USD must be a valid number.');
      return;
    }

    const body: PolicyTestInput = {
      action: {
        kind: testKind,
        ...(testTool.trim() ? { tool: testTool.trim() } : {}),
        ...(testSite.trim() ? { site: testSite.trim() } : {}),
        ...(testOrigin.trim() ? { origin: testOrigin.trim() } : {}),
        ...(parsedAmount !== undefined ? { amount_usd: parsedAmount } : {}),
        tainted: testTainted,
      },
      mode: testMode,
      include_stored: includeStored,
      ...(ruleId.trim() && whenCel.trim()
        ? {
            rules: [
              {
                ...(editingId ? { id: editingId } : {}),
                scope,
                rule_id: ruleId.trim(),
                when_cel: whenCel.trim(),
                then: thenOutcome,
                ...(reason.trim() ? { reason: reason.trim() } : {}),
                granted_on_kind_card: grantedOnKindCard,
              },
            ],
          }
        : {}),
    };

    try {
      const result = await testMutation.mutateAsync(body);
      setTestResult(result);
    } catch (err) {
      setTestError(err instanceof Error ? err.message : 'Could not test policy rules.');
    }
  }

  const rulesListCard = (
    <Card>
      <CardHeader>
        <div>
          <CardTitle>Active policy rules</CardTitle>
          <CardDescription>
            Evaluated in scope order (`org` &gt; `user` &gt; `conversation` &gt; `plugin` &gt; `default`) after hard-block checks.
          </CardDescription>
        </div>
      </CardHeader>
      <CardContent>
        <div className="overflow-x-auto">
          <table className="w-full border-collapse text-left text-sm" data-testid="policy-rules-table">
            <thead>
              <tr
                className="border-b text-xs uppercase tracking-wide"
                style={{
                  borderColor: 'var(--hugo-fill-border)',
                  color: 'var(--hugo-ink-muted)',
                }}
              >
                <th className="py-2 pr-4 font-medium">Rule ID</th>
                <th className="py-2 pr-4 font-medium">Scope</th>
                <th className="py-2 pr-4 font-medium">CEL Condition</th>
                <th className="py-2 pr-4 font-medium">Outcome</th>
                <th className="py-2 pr-4 font-medium">Version</th>
                {canAdmin && <th className="py-2 text-right font-medium">Edit</th>}
              </tr>
            </thead>
            <tbody>
              {rules.map((rule) => {
                const badge = outcomeTone(rule.then);
                return (
                  <tr
                    key={rule.id ?? `${rule.scope}-${rule.rule_id}`}
                    data-testid="policy-rule-row"
                    className="border-b align-top"
                    style={{ borderColor: 'var(--hugo-fill-border)' }}
                  >
                    <td className="py-3 pr-4">
                      <div className="font-medium">
                        <EntityLabel
                          id={rule.id ?? rule.rule_id ?? ''}
                          displayName={rule.rule_id ?? rule.id}
                          fallbackLabel="Policy rule"
                        />
                      </div>
                      {rule.reason && (
                        <div className="text-xs" style={{ color: 'var(--hugo-ink-secondary)' }}>
                          {rule.reason}
                        </div>
                      )}
                    </td>
                    <td className="py-3 pr-4 font-mono text-xs">{rule.scope ?? 'org'}</td>
                    <td className="py-3 pr-4 font-mono text-xs">{rule.when_cel ?? '—'}</td>
                    <td className="py-3 pr-4">
                      <StatusPill tone={badge.tone} label={badge.label} />
                    </td>
                    <td className="py-3 pr-4 font-mono text-xs">v{rule.version ?? 1}</td>
                    {canAdmin && (
                      <td className="py-3 text-right">
                        <Button
                          variant="ghost"
                          size="sm"
                          data-testid="policy-rule-edit"
                          onClick={() => loadRuleIntoEditor(rule)}
                        >
                          Load
                        </Button>
                      </td>
                    )}
                  </tr>
                );
              })}
            </tbody>
          </table>
        </div>
      </CardContent>
    </Card>
  );

  return (
    <section data-testid="screen-portal-policies" className="space-y-4">
      <header className="flex flex-wrap items-start justify-between gap-3">
        <div>
          <h1 className="m-0 text-xl font-semibold">Approval policies</h1>
          <p className="mt-1 text-sm" style={{ color: 'var(--hugo-ink-secondary)' }}>
            Author CEL approval policy rules and dry-run sample actions against the five-step safety pipeline.
          </p>
        </div>
        <div className="flex items-center gap-2">
          <StatusPill
            tone={online ? 'ok' : 'warn'}
            label={online ? 'Connected' : 'Offline'}
          />
          {!canAdmin && permissionsLoaded && (
            <StatusPill tone="info" label="Read-only" />
          )}
        </div>
      </header>

      {saveResult && (
        <div
          role="status"
          data-testid="policy-save-banner"
          className="flex flex-wrap items-center gap-2 border px-3 py-2 text-sm"
          style={{
            borderRadius: 'var(--hugo-radius-md)',
            borderColor: 'var(--hugo-fill-border)',
            backgroundColor: 'var(--hugo-surface-card)',
          }}
        >
          <StatusPill tone="ok" label={`Saved v${saveResult.version ?? 1}`} />
          <span>
            Saved rule <span className="font-mono">{saveResult.rule_id ?? ruleId}</span> at version{' '}
            <span className="font-mono">v{saveResult.version ?? 1}</span>
            {saveResult.queued ? ' · device sync queued' : ''}.
          </span>
        </div>
      )}

      <PermissionGate require={{ obj: 'policy', act: 'admin' }}>
        <div className="grid grid-cols-1 gap-4 lg:grid-cols-2">
          <Card>
            <CardHeader>
              <div>
                <CardTitle>{editingId ? 'Edit policy rule' : 'Create policy rule'}</CardTitle>
                <CardDescription>
                  Rules are compiled and type-checked against `action` before persisting.
                </CardDescription>
              </div>
              {editingId && (
                <Button variant="ghost" size="sm" onClick={resetEditor}>
                  New rule
                </Button>
              )}
            </CardHeader>
            <CardContent>
              {saveError && (
                <div
                  role="alert"
                  data-testid="policy-save-error"
                  className="mb-3 flex items-center gap-2 border px-3 py-2 text-sm"
                  style={{
                    borderRadius: 'var(--hugo-radius-md)',
                    borderColor: 'var(--hugo-status-error)',
                    backgroundColor: 'var(--hugo-status-error-surface)',
                    color: 'var(--hugo-status-error)',
                  }}
                >
                  <StatusPill tone="error" label="Save failed" />
                  <span>{saveError}</span>
                </div>
              )}

              <form onSubmit={(e) => void handleSaveRule(e)} className="space-y-3">
                <div className="grid grid-cols-1 gap-3 sm:grid-cols-2">
                  <label className="space-y-1 text-xs font-medium">
                    <span>Rule ID</span>
                    <Input
                      required
                      placeholder="org.pay.over500.deny"
                      data-testid="policy-rule-id"
                      value={ruleId}
                      disabled={!online || putMutation.isPending}
                      onChange={(e) => setRuleId(e.target.value)}
                    />
                  </label>
                  <label className="space-y-1 text-xs font-medium">
                    <span>Scope</span>
                    <select
                      data-testid="policy-scope"
                      value={scope}
                      disabled={!online || putMutation.isPending}
                      onChange={(e) => setScope(e.target.value as PolicyScope)}
                      className="hugo-focus-ring w-full border px-3 py-2 text-sm"
                      style={{
                        minHeight: 'var(--hugo-control-height-md)',
                        borderRadius: 'var(--hugo-radius-md)',
                        borderColor: 'var(--hugo-fill-border-strong)',
                        backgroundColor: 'var(--hugo-fill-subtle)',
                        color: 'var(--hugo-ink-primary)',
                      }}
                    >
                      {POLICY_SCOPES.map((s) => (
                        <option key={s} value={s}>
                          {s}
                        </option>
                      ))}
                    </select>
                  </label>
                </div>

                <label className="block space-y-1 text-xs font-medium">
                  <span>CEL expression (`when_cel`)</span>
                  <textarea
                    required
                    rows={3}
                    data-testid="policy-when-cel"
                    value={whenCel}
                    disabled={!online || putMutation.isPending}
                    onChange={(e) => setWhenCel(e.target.value)}
                    placeholder='action.kind == "pay" && action.amount_usd > 500.0'
                    className="hugo-focus-ring w-full border p-2 font-mono text-xs"
                    style={{
                      borderRadius: 'var(--hugo-radius-md)',
                      borderColor: 'var(--hugo-fill-border-strong)',
                      backgroundColor: 'var(--hugo-fill-subtle)',
                      color: 'var(--hugo-ink-primary)',
                    }}
                  />
                </label>

                <div className="grid grid-cols-1 gap-3 sm:grid-cols-2">
                  <label className="space-y-1 text-xs font-medium">
                    <span>Decision (`then`)</span>
                    <select
                      data-testid="policy-then"
                      value={thenOutcome}
                      disabled={!online || putMutation.isPending}
                      onChange={(e) => setThenOutcome(e.target.value as PolicyOutcome)}
                      className="hugo-focus-ring w-full border px-3 py-2 text-sm"
                      style={{
                        minHeight: 'var(--hugo-control-height-md)',
                        borderRadius: 'var(--hugo-radius-md)',
                        borderColor: 'var(--hugo-fill-border-strong)',
                        backgroundColor: 'var(--hugo-fill-subtle)',
                        color: 'var(--hugo-ink-primary)',
                      }}
                    >
                      {POLICY_OUTCOMES.map((o) => (
                        <option key={o} value={o}>
                          {o}
                        </option>
                      ))}
                    </select>
                  </label>

                  <label className="space-y-1 text-xs font-medium">
                    <span>Reason (optional)</span>
                    <Input
                      placeholder="Require human approval above $500"
                      data-testid="policy-reason"
                      value={reason}
                      disabled={!online || putMutation.isPending}
                      onChange={(e) => setReason(e.target.value)}
                    />
                  </label>
                </div>

                <div className="flex flex-wrap items-center justify-between gap-2 pt-1">
                  <Switch
                    data-testid="policy-kind-card-toggle"
                    label="Granted on kind card"
                    checked={grantedOnKindCard}
                    disabled={!online || putMutation.isPending}
                    onCheckedChange={setGrantedOnKindCard}
                  />
                  <Button
                    type="submit"
                    variant="primary"
                    data-testid="policy-save"
                    disabled={!online || putMutation.isPending}
                  >
                    {putMutation.isPending ? 'Saving…' : 'Save policy'}
                  </Button>
                </div>
              </form>
            </CardContent>
          </Card>

          <Card>
            <CardHeader>
              <div>
                <CardTitle>Dry-run policy tester</CardTitle>
                <CardDescription>
                  Simulate a tool action to inspect the resulting decision, pipeline step, and matching rule.
                </CardDescription>
              </div>
            </CardHeader>
            <CardContent>
              {testError && (
                <div
                  role="alert"
                  data-testid="policy-test-error"
                  className="mb-3 flex items-center gap-2 border px-3 py-2 text-sm"
                  style={{
                    borderRadius: 'var(--hugo-radius-md)',
                    borderColor: 'var(--hugo-status-error)',
                    backgroundColor: 'var(--hugo-status-error-surface)',
                    color: 'var(--hugo-status-error)',
                  }}
                >
                  <StatusPill tone="error" label="Test failed" />
                  <span>{testError}</span>
                </div>
              )}

              <form onSubmit={(e) => void handleTestAction(e)} className="space-y-3">
                <div className="grid grid-cols-1 gap-3 sm:grid-cols-2">
                  <label className="space-y-1 text-xs font-medium">
                    <span>Action kind</span>
                    <select
                      data-testid="policy-test-kind"
                      value={testKind}
                      disabled={!online || testMutation.isPending}
                      onChange={(e) => setTestKind(e.target.value)}
                      className="hugo-focus-ring w-full border px-3 py-2 text-sm"
                      style={{
                        minHeight: 'var(--hugo-control-height-md)',
                        borderRadius: 'var(--hugo-radius-md)',
                        borderColor: 'var(--hugo-fill-border-strong)',
                        backgroundColor: 'var(--hugo-fill-subtle)',
                        color: 'var(--hugo-ink-primary)',
                      }}
                    >
                      {POLICY_ACTION_KINDS.map((kind) => (
                        <option key={kind} value={kind}>
                          {kind}
                        </option>
                      ))}
                    </select>
                  </label>

                  <label className="space-y-1 text-xs font-medium">
                    <span>Approval mode</span>
                    <select
                      data-testid="policy-test-mode"
                      value={testMode}
                      disabled={!online || testMutation.isPending}
                      onChange={(e) => setTestMode(e.target.value as PolicyTestMode)}
                      className="hugo-focus-ring w-full border px-3 py-2 text-sm"
                      style={{
                        minHeight: 'var(--hugo-control-height-md)',
                        borderRadius: 'var(--hugo-radius-md)',
                        borderColor: 'var(--hugo-fill-border-strong)',
                        backgroundColor: 'var(--hugo-fill-subtle)',
                        color: 'var(--hugo-ink-primary)',
                      }}
                    >
                      {POLICY_TEST_MODES.map((m) => (
                        <option key={m} value={m}>
                          {m}
                        </option>
                      ))}
                    </select>
                  </label>

                  <label className="space-y-1 text-xs font-medium">
                    <span>Tool</span>
                    <Input
                      placeholder="email_send"
                      data-testid="policy-test-tool"
                      value={testTool}
                      disabled={!online || testMutation.isPending}
                      onChange={(e) => setTestTool(e.target.value)}
                    />
                  </label>

                  <label className="space-y-1 text-xs font-medium">
                    <span>Site</span>
                    <Input
                      placeholder="crm.acme.test"
                      data-testid="policy-test-site"
                      value={testSite}
                      disabled={!online || testMutation.isPending}
                      onChange={(e) => setTestSite(e.target.value)}
                    />
                  </label>

                  <label className="space-y-1 text-xs font-medium">
                    <span>Origin</span>
                    <Input
                      placeholder="person"
                      data-testid="policy-test-origin"
                      value={testOrigin}
                      disabled={!online || testMutation.isPending}
                      onChange={(e) => setTestOrigin(e.target.value)}
                    />
                  </label>

                  <label className="space-y-1 text-xs font-medium">
                    <span>Amount USD (optional)</span>
                    <Input
                      type="number"
                      step="0.01"
                      placeholder="0.00"
                      data-testid="policy-test-amount"
                      value={testAmountUsd}
                      disabled={!online || testMutation.isPending}
                      onChange={(e) => setTestAmountUsd(e.target.value)}
                    />
                  </label>
                </div>

                <div className="flex flex-wrap items-center gap-4">
                  <Switch
                    data-testid="policy-test-tainted"
                    label="Untrusted input (tainted)"
                    checked={testTainted}
                    disabled={!online || testMutation.isPending}
                    onCheckedChange={setTestTainted}
                  />
                  <Switch
                    data-testid="policy-test-include-stored"
                    label="Include stored rules"
                    checked={includeStored}
                    disabled={!online || testMutation.isPending}
                    onCheckedChange={setIncludeStored}
                  />
                </div>

                <div className="flex justify-end">
                  <Button
                    type="submit"
                    variant="outline"
                    data-testid="policy-test"
                    disabled={!online || testMutation.isPending}
                  >
                    {testMutation.isPending ? 'Evaluating…' : 'Test policy'}
                  </Button>
                </div>
              </form>

              {testResult && (
                <div
                  role="status"
                  data-testid="policy-test-result"
                  className="mt-4 space-y-2 border p-3 text-sm"
                  style={{
                    borderRadius: 'var(--hugo-radius-md)',
                    borderColor: 'var(--hugo-fill-border)',
                    backgroundColor: 'var(--hugo-fill-subtle)',
                  }}
                >
                  <div className="flex flex-wrap items-center gap-2">
                    <StatusPill
                      tone={outcomeTone(testResult.outcome).tone}
                      label={`Decision: ${outcomeTone(testResult.outcome).label}`}
                    />
                    {testResult.step && (
                      <StatusPill tone="info" label={`Step: ${testResult.step}`} />
                    )}
                    {testResult.tainted && (
                      <StatusPill tone="warn" label="Taint escalated" />
                    )}
                  </div>
                  <div className="text-xs">
                    Matching rule:{' '}
                    <span className="font-mono font-medium" data-testid="policy-test-matched-rule">
                      {testResult.matched_rule_id ?? testResult.matched_rule?.rule_id ?? 'none'}
                    </span>
                    {testResult.evaluated_rules !== undefined
                      ? ` · ${testResult.evaluated_rules} evaluated`
                      : ''}
                  </div>
                  {testResult.reason && (
                    <p className="m-0 text-xs" style={{ color: 'var(--hugo-ink-secondary)' }}>
                      {testResult.reason}
                    </p>
                  )}
                </div>
              )}
            </CardContent>
          </Card>
        </div>
      </PermissionGate>

      <ScreenState
        state={lifecycle}
        emptyTitle="No policy rules configured"
        emptyDescription="Create a CEL rule above to customize approval behavior for your organization."
        errorMessage={
          rulesQuery.error instanceof Error
            ? rulesQuery.error.message
            : 'Could not load approval policy rules.'
        }
        onRetry={() => void rulesQuery.refetch()}
        retryTestId="policies-retry"
      >
        {rules.length > 0 ? rulesListCard : null}
      </ScreenState>
    </section>
  );
}
