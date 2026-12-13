import { useCallback, useEffect, useMemo, useState } from 'react';
import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query';
import type { components } from '@hugo/api-client-ts';
import {
  Button,
  Card,
  CardContent,
  CardDescription,
  CardHeader,
  CardTitle,
  Input,
  ScreenState,
  StatusPill,
  type ScreenLifecycleState,
} from '../../components/ui';
import { useApiClient } from '../../app/api';
import { useOnlineStatus, usePermissions } from '../../app/auth';

export type TokenClass = components['schemas']['TokenClass'];
export type TokenPolicy = components['schemas']['TokenPolicy'];
export type TokenPolicyList = components['schemas']['TokenPolicyList'];
export type TokenPolicyPutRequest = components['schemas']['TokenPolicyPutRequest'];

export const TOKEN_POLICIES_QUERY_KEY = ['portal', 'token-policies'] as const;

export const TOKEN_CLASS_ORDER: readonly TokenClass[] = [
  'web_session',
  'interactive_app',
  'companion_daemon',
  'subagent_worker',
  'api_key',
] as const;

export function tokenClassLabel(tokenClass: TokenClass): string {
  switch (tokenClass) {
    case 'web_session':
      return 'Web Session';
    case 'interactive_app':
      return 'Interactive App';
    case 'companion_daemon':
      return 'Companion Daemon';
    case 'subagent_worker':
      return 'Subagent Worker';
    case 'api_key':
      return 'API Key';
    default: {
      const _exhaustive: never = tokenClass;
      return _exhaustive;
    }
  }
}

export function tokenClassDescription(tokenClass: TokenClass): string {
  switch (tokenClass) {
    case 'web_session':
      return 'Browser sign-in sessions and rotating HttpOnly refresh cookies.';
    case 'interactive_app':
      return 'Desktop and mobile native app loopback sessions.';
    case 'companion_daemon':
      return 'Headless companion daemon credentials with deterministic owner re-auth.';
    case 'subagent_worker':
      return 'Short-lived subagent worker tokens that park and notify owners on expiry.';
    case 'api_key':
      return 'Scoped programmatic API keys rotated explicitly by admins.';
    default: {
      const _exhaustive: never = tokenClass;
      return _exhaustive;
    }
  }
}

export function formatDurationSeconds(seconds: number): string {
  if (!Number.isFinite(seconds) || seconds < 0) {
    return '0s';
  }
  if (seconds % 86400 === 0 && seconds >= 86400) {
    return `${seconds / 86400}d`;
  }
  if (seconds % 3600 === 0 && seconds >= 3600) {
    return `${seconds / 3600}h`;
  }
  if (seconds % 60 === 0 && seconds >= 60) {
    return `${seconds / 60}m`;
  }
  return `${seconds}s`;
}

function extractProblemMessage(error: unknown, fallback: string): string {
  if (error && typeof error === 'object') {
    const rec = error as Record<string, unknown>;
    if (typeof rec.detail === 'string' && rec.detail.trim() !== '') {
      return rec.detail;
    }
    if (typeof rec.title === 'string' && rec.title.trim() !== '') {
      return rec.title;
    }
    if (typeof rec.message === 'string' && rec.message.trim() !== '') {
      return rec.message;
    }
  }
  if (error instanceof Error && error.message.trim() !== '') {
    return error.message;
  }
  return fallback;
}

interface EditorFormState {
  accessTtlSeconds: string;
  maxLifetimeSeconds: string;
  idleExpirySeconds: string;
  reauthNotifyBeforeSeconds: string;
}

function formStateFromPolicy(policy: TokenPolicy): EditorFormState {
  return {
    accessTtlSeconds: String(policy.access_ttl_seconds),
    maxLifetimeSeconds: String(policy.max_lifetime_seconds),
    idleExpirySeconds: String(policy.idle_expiry_seconds),
    reauthNotifyBeforeSeconds: String(policy.reauth_notify_before_seconds),
  };
}

/**
 * S45 — Tenant Token & Expiry Policies (`/portal/token-policies`).
 * Lists effective token lifetime policies for all 5 classes with inherited
 * platform min/max bounds, enforces Casbin `token_policy:read|admin`, and
 * implements all 5 HUGO screen states (`loading`, `empty`, `error`, `ready`,
 * `offline`).
 */
export function PortalTokenPoliciesPage() {
  const api = useApiClient();
  const queryClient = useQueryClient();
  const online = useOnlineStatus();
  const { hasPermission } = usePermissions();

  const canAdmin = hasPermission('token_policy', 'admin');

  const policiesQuery = useQuery<TokenPolicyList, Error>({
    queryKey: TOKEN_POLICIES_QUERY_KEY,
    queryFn: async ({ signal }) => {
      const res = await api.GET('/api/v1/token-policies', { signal });
      if (res.error || !res.data) {
        throw new Error(extractProblemMessage(res.error, 'Failed to load token policies.'));
      }
      return res.data;
    },
  });

  const sortedItems = useMemo(() => {
    const items = policiesQuery.data?.items ?? [];
    const byClass = new Map<TokenClass, TokenPolicy>();
    for (const item of items) {
      byClass.set(item.token_class, item);
    }
    const ordered: TokenPolicy[] = [];
    for (const cls of TOKEN_CLASS_ORDER) {
      const found = byClass.get(cls);
      if (found) {
        ordered.push(found);
      }
    }
    for (const item of items) {
      if (!TOKEN_CLASS_ORDER.includes(item.token_class)) {
        ordered.push(item);
      }
    }
    return ordered;
  }, [policiesQuery.data]);

  const [selectedClass, setSelectedClass] = useState<TokenClass>('companion_daemon');
  const [form, setForm] = useState<EditorFormState>({
    accessTtlSeconds: '3600',
    maxLifetimeSeconds: '2592000',
    idleExpirySeconds: '604800',
    reauthNotifyBeforeSeconds: '300',
  });
  const [feedback, setFeedback] = useState<{
    tone: 'ok' | 'info' | 'error';
    label: string;
    message: string;
  } | null>(null);
  const [validationError, setValidationError] = useState<string | null>(null);

  const selectedPolicy = useMemo(() => {
    return (
      sortedItems.find((item) => item.token_class === selectedClass) ??
      sortedItems[0] ??
      null
    );
  }, [sortedItems, selectedClass]);

  const selectClass = useCallback(
    (cls: TokenClass) => {
      setSelectedClass(cls);
      const match = sortedItems.find((item) => item.token_class === cls);
      if (match) {
        setForm(formStateFromPolicy(match));
      }
      setValidationError(null);
      setFeedback(null);
    },
    [sortedItems],
  );

  useEffect(() => {
    if (selectedPolicy) {
      setSelectedClass(selectedPolicy.token_class);
      setForm(formStateFromPolicy(selectedPolicy));
    }
  }, [selectedPolicy]);

  const saveMutation = useMutation<
    TokenPolicy,
    Error,
    { tokenClass: TokenClass; body: TokenPolicyPutRequest }
  >({
    mutationFn: async ({ tokenClass, body }) => {
      const res = await api.PUT('/api/v1/token-policies/{tokenClass}', {
        params: { path: { tokenClass } },
        body,
      });
      if (res.error || !res.data) {
        throw new Error(extractProblemMessage(res.error, 'Unable to update token policy.'));
      }
      return res.data;
    },
    onSuccess: (updated) => {
      queryClient.setQueryData<TokenPolicyList>(TOKEN_POLICIES_QUERY_KEY, (prev) => {
        if (!prev) {
          return { items: [updated] };
        }
        return {
          items: prev.items.map((item) =>
            item.token_class === updated.token_class ? updated : item,
          ),
        };
      });
      setForm(formStateFromPolicy(updated));
      setValidationError(null);
      setFeedback({
        tone: 'ok',
        label: 'Saved',
        message: `Saved ${tokenClassLabel(updated.token_class)} policy (${formatDurationSeconds(updated.access_ttl_seconds)} access TTL).`,
      });
    },
    onError: (err) => {
      setValidationError(err.message);
      setFeedback({
        tone: 'error',
        label: 'Validation error',
        message: err.message,
      });
    },
  });

  const handleSave = useCallback(() => {
    if (!canAdmin || !selectedPolicy) {
      return;
    }
    const accessTtl = Number(form.accessTtlSeconds);
    const maxLife = Number(form.maxLifetimeSeconds);
    const idleExp = Number(form.idleExpirySeconds);
    const notifyBefore = Number(form.reauthNotifyBeforeSeconds);

    if (
      !Number.isInteger(accessTtl) ||
      !Number.isInteger(maxLife) ||
      !Number.isInteger(idleExp) ||
      !Number.isInteger(notifyBefore)
    ) {
      setValidationError('All lifetime fields must be whole numbers of seconds.');
      return;
    }

    const minAccess = selectedPolicy.platform_min_access_ttl_seconds ?? 60;
    const maxCeiling = selectedPolicy.platform_max_lifetime_seconds;

    if (accessTtl < minAccess) {
      setValidationError(
        `Access TTL (${accessTtl}s) is below platform minimum (${minAccess}s).`,
      );
      return;
    }
    if (maxCeiling !== undefined && maxLife > maxCeiling) {
      setValidationError(
        `Max lifetime (${maxLife}s) exceeds platform ceiling (${maxCeiling}s).`,
      );
      return;
    }
    if (maxLife < accessTtl) {
      setValidationError('Max lifetime must be greater than or equal to access TTL.');
      return;
    }
    if (idleExp < 60 || idleExp > maxLife) {
      setValidationError('Idle expiry must be at least 60s and no greater than max lifetime.');
      return;
    }
    if (notifyBefore < 0 || notifyBefore > accessTtl) {
      setValidationError('Re-auth lead time must be between 0s and access TTL.');
      return;
    }

    setValidationError(null);
    saveMutation.mutate({
      tokenClass: selectedPolicy.token_class,
      body: {
        access_ttl_seconds: accessTtl,
        max_lifetime_seconds: maxLife,
        idle_expiry_seconds: idleExp,
        reauth_notify_before_seconds: notifyBefore,
      },
    });
  }, [canAdmin, form, saveMutation, selectedPolicy]);

  const handleReset = useCallback(() => {
    if (!canAdmin || !selectedPolicy) {
      return;
    }
    setForm(formStateFromPolicy(selectedPolicy));
    setValidationError(null);
    setFeedback({
      tone: 'info',
      label: 'Reset',
      message: `Reset unsaved changes for ${tokenClassLabel(selectedPolicy.token_class)}.`,
    });
  }, [canAdmin, selectedPolicy]);

  let lifecycle: ScreenLifecycleState = 'ready';
  if (!online) {
    lifecycle = 'offline';
  } else if (policiesQuery.isLoading) {
    lifecycle = 'loading';
  } else if (policiesQuery.isError) {
    lifecycle = 'error';
  } else if (sortedItems.length === 0) {
    lifecycle = 'empty';
  }

  return (
    <section
      data-testid="screen-portal-token-policies"
      className="mx-auto max-w-5xl space-y-6 p-6"
    >
      <div className="flex flex-wrap items-start justify-between gap-3">
        <div>
          <h1 className="m-0 text-xl font-semibold">Token &amp; Expiry Policies</h1>
          <p className="mt-1 mb-0 text-sm" style={{ color: 'var(--hugo-ink-secondary)' }}>
            Configure access TTL, maximum lifetime ceilings, idle expiry, and companion/subagent
            re-authorization lead times within platform bounds.
          </p>
        </div>
        <StatusPill
          tone={canAdmin ? 'ok' : 'idle'}
          label={canAdmin ? 'Admin editable' : 'Read-only'}
        />
      </div>

      <ScreenState
        state={lifecycle}
        emptyTitle="No token policies available"
        emptyDescription="Token policies for this workspace have not been initialized yet."
        errorMessage={policiesQuery.error?.message ?? 'Failed to load token policies.'}
        onRetry={() => void policiesQuery.refetch()}
        retryTestId="token-policy-retry"
      >
        <div className="space-y-6">
          <Card>
            <CardHeader>
              <CardTitle>Effective Policies by Token Class</CardTitle>
              <CardDescription>
                Active tenant lifetimes clamped within platform-enforced min/max bounds.
              </CardDescription>
            </CardHeader>
            <CardContent>
              <div className="overflow-x-auto">
                <table
                  data-testid="token-policy-table"
                  className="w-full border-collapse text-left text-sm"
                >
                  <thead>
                    <tr
                      className="border-b"
                      style={{ borderColor: 'var(--hugo-border-subtle)' }}
                    >
                      <th className="py-2 pr-3 font-medium">Token Class</th>
                      <th className="py-2 px-3 font-medium">Access TTL</th>
                      <th className="py-2 px-3 font-medium">Max Lifetime</th>
                      <th className="py-2 px-3 font-medium">Idle Expiry</th>
                      <th className="py-2 px-3 font-medium">Platform Bounds</th>
                      <th className="py-2 px-3 font-medium">Status</th>
                      <th className="py-2 pl-3 text-right font-medium">Actions</th>
                    </tr>
                  </thead>
                  <tbody>
                    {sortedItems.map((policy) => {
                      const isSelected = selectedPolicy?.token_class === policy.token_class;
                      return (
                        <tr
                          key={policy.token_class}
                          data-testid={`token-policy-row-${policy.token_class}`}
                          className="border-b"
                          style={{
                            borderColor: 'var(--hugo-border-subtle)',
                            backgroundColor: isSelected
                              ? 'var(--hugo-fill-subtle)'
                              : 'transparent',
                          }}
                        >
                          <td className="py-3 pr-3 font-medium">
                            <div>{tokenClassLabel(policy.token_class)}</div>
                            <div
                              className="text-xs font-normal"
                              style={{ color: 'var(--hugo-ink-secondary)' }}
                            >
                              <code>{policy.token_class}</code>
                            </div>
                          </td>
                          <td className="py-3 px-3">
                            {formatDurationSeconds(policy.access_ttl_seconds)} ({policy.access_ttl_seconds}s)
                          </td>
                          <td className="py-3 px-3">
                            {formatDurationSeconds(policy.max_lifetime_seconds)} ({policy.max_lifetime_seconds}s)
                          </td>
                          <td className="py-3 px-3">
                            {formatDurationSeconds(policy.idle_expiry_seconds)} ({policy.idle_expiry_seconds}s)
                          </td>
                          <td className="py-3 px-3 text-xs">
                            Min TTL: {policy.platform_min_access_ttl_seconds ?? 60}s
                            <br />
                            Max Ceiling:{' '}
                            {policy.platform_max_lifetime_seconds !== undefined
                              ? `${formatDurationSeconds(policy.platform_max_lifetime_seconds)} (${policy.platform_max_lifetime_seconds}s)`
                              : 'Unbounded'}
                          </td>
                          <td className="py-3 px-3">
                            <StatusPill
                              tone={isSelected ? 'info' : 'ok'}
                              label={isSelected ? 'Selected' : 'Active'}
                            />
                          </td>
                          <td className="py-3 pl-3 text-right">
                            <Button
                              size="sm"
                              variant={isSelected ? 'primary' : 'outline'}
                              data-testid={`token-policy-edit-${policy.token_class}`}
                              onClick={() => selectClass(policy.token_class)}
                            >
                              {canAdmin ? 'Edit' : 'Inspect'}
                            </Button>
                          </td>
                        </tr>
                      );
                    })}
                  </tbody>
                </table>
              </div>
            </CardContent>
          </Card>

          {selectedPolicy && (
            <Card>
              <CardHeader>
                <div className="flex flex-wrap items-center justify-between gap-2">
                  <div>
                    <CardTitle>
                      Configure {tokenClassLabel(selectedPolicy.token_class)}
                    </CardTitle>
                    <CardDescription>
                      {tokenClassDescription(selectedPolicy.token_class)}
                    </CardDescription>
                  </div>
                  <StatusPill
                    tone="info"
                    label={`Ceiling: ${formatDurationSeconds(selectedPolicy.platform_max_lifetime_seconds ?? selectedPolicy.max_lifetime_seconds)}`}
                  />
                </div>
              </CardHeader>
              <CardContent className="space-y-4">
                <div className="grid grid-cols-1 gap-4 md:grid-cols-2">
                  <label className="block space-y-1 text-sm">
                    <span className="font-medium">Token Class</span>
                    <select
                      data-testid="token-policy-class-select"
                      value={selectedPolicy.token_class}
                      onChange={(e) => selectClass(e.target.value as TokenClass)}
                      className="w-full rounded border px-3 py-2 text-sm"
                      style={{
                        borderColor: 'var(--hugo-border-default)',
                        backgroundColor: 'var(--hugo-surface-elevated)',
                        color: 'var(--hugo-ink-primary)',
                      }}
                    >
                      {sortedItems.map((item) => (
                        <option key={item.token_class} value={item.token_class}>
                          {tokenClassLabel(item.token_class)} ({item.token_class})
                        </option>
                      ))}
                    </select>
                  </label>

                  <label className="block space-y-1 text-sm">
                    <span className="font-medium">Access TTL (seconds)</span>
                    <Input
                      type="number"
                      min={selectedPolicy.platform_min_access_ttl_seconds ?? 60}
                      disabled={!canAdmin || saveMutation.isPending}
                      data-testid="token-policy-access-ttl"
                      value={form.accessTtlSeconds}
                      onChange={(e) =>
                        setForm((prev) => ({ ...prev, accessTtlSeconds: e.target.value }))
                      }
                    />
                  </label>

                  <label className="block space-y-1 text-sm">
                    <span className="font-medium">Max Lifetime (seconds)</span>
                    <Input
                      type="number"
                      min={300}
                      max={selectedPolicy.platform_max_lifetime_seconds}
                      disabled={!canAdmin || saveMutation.isPending}
                      data-testid="token-policy-max-lifetime"
                      value={form.maxLifetimeSeconds}
                      onChange={(e) =>
                        setForm((prev) => ({ ...prev, maxLifetimeSeconds: e.target.value }))
                      }
                    />
                  </label>

                  <label className="block space-y-1 text-sm">
                    <span className="font-medium">Idle Expiry (seconds)</span>
                    <Input
                      type="number"
                      min={60}
                      disabled={!canAdmin || saveMutation.isPending}
                      data-testid="token-policy-idle-expiry"
                      value={form.idleExpirySeconds}
                      onChange={(e) =>
                        setForm((prev) => ({ ...prev, idleExpirySeconds: e.target.value }))
                      }
                    />
                  </label>

                  <label className="block space-y-1 text-sm">
                    <span className="font-medium">Re-auth Notify Lead Time (seconds)</span>
                    <Input
                      type="number"
                      min={0}
                      disabled={!canAdmin || saveMutation.isPending}
                      data-testid="token-policy-reauth-notify"
                      value={form.reauthNotifyBeforeSeconds}
                      onChange={(e) =>
                        setForm((prev) => ({
                          ...prev,
                          reauthNotifyBeforeSeconds: e.target.value,
                        }))
                      }
                    />
                  </label>
                </div>

                {validationError && (
                  <div
                    role="alert"
                    data-testid="token-policy-validation-error"
                    className="flex items-center gap-2 rounded border p-3 text-sm"
                    style={{
                      borderColor: 'var(--hugo-status-error)',
                      color: 'var(--hugo-status-error)',
                    }}
                  >
                    <StatusPill tone="error" label="Invalid" />
                    <span>{validationError}</span>
                  </div>
                )}

                {feedback && !validationError && (
                  <div
                    role="status"
                    data-testid="token-policy-feedback"
                    className="flex items-center gap-2 rounded border p-3 text-sm"
                    style={{ borderColor: 'var(--hugo-border-default)' }}
                  >
                    <StatusPill tone={feedback.tone} label={feedback.label} />
                    <span>{feedback.message}</span>
                  </div>
                )}

                {canAdmin ? (
                  <div className="flex flex-wrap items-center gap-3">
                    <Button
                      data-testid="token-policy-save"
                      disabled={saveMutation.isPending}
                      onClick={handleSave}
                    >
                      {saveMutation.isPending ? 'Saving...' : 'Save Policy'}
                    </Button>
                    <Button
                      variant="outline"
                      data-testid="token-policy-reset"
                      disabled={saveMutation.isPending}
                      onClick={handleReset}
                    >
                      Reset
                    </Button>
                  </div>
                ) : (
                  <p
                    data-testid="token-policy-readonly-notice"
                    className="m-0 text-xs"
                    style={{ color: 'var(--hugo-ink-secondary)' }}
                  >
                    Read-only view. Workspace admins with <code>token_policy:admin</code> can
                    modify lifetimes.
                  </p>
                )}
              </CardContent>
            </Card>
          )}
        </div>
      </ScreenState>
    </section>
  );
}

export default PortalTokenPoliciesPage;
