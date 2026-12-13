import { useMemo, useState } from 'react';
import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query';
import type { components } from '@hugo/api-client-ts';
import { createIdempotencyKey, useApiClient } from '../../app/api';
import { PermissionGate, useOnlineStatus, usePermissions } from '../../app/auth';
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
  Switch,
  type ScreenLifecycleState,
  type StatusTone,
} from '../../components/ui';

type BrowserBackend = components['schemas']['BrowserBackend'];
type BrowserBackendHealthState = components['schemas']['BrowserBackendHealthState'];
type BrowserBackendKind = components['schemas']['BrowserBackendKind'];
type BrowserBackendTestResult = components['schemas']['BrowserBackendTestResult'];
type BrowserCredentialSource = components['schemas']['BrowserCredentialSource'];
type BrowserOfflineFallback = components['schemas']['BrowserOfflineFallback'];
type BrowserRoutingMode = components['schemas']['BrowserRoutingMode'];
type BrowserRoutingPolicy = components['schemas']['BrowserRoutingPolicy'];
type BrowserRoutingPreviewResponse = components['schemas']['BrowserRoutingPreviewResponse'];
type BrowserRoutingRule = components['schemas']['BrowserRoutingRule'];
type BrowserRunsOn = components['schemas']['BrowserRunsOn'];
type BrowserTier = components['schemas']['BrowserTier'];

export interface BrowserBackendsPageProps {
  mode?: 'workspace' | 'portal';
  initialBotId?: string;
}

const BACKENDS_QUERY_KEY = ['browser', 'backends'] as const;
const ROUTING_QUERY_KEY = ['browser', 'routing'] as const;

const BACKEND_KINDS: readonly BrowserBackendKind[] = [
  'playwright-mcp',
  'playwright-persistent-mcp',
  'chrome-devtools-mcp',
  'browserbase-mcp',
  'kernel-mcp',
  'custom-mcp-browser',
] as const;

const ROUTING_MODES: readonly BrowserRoutingMode[] = [
  'auto',
  'local_only',
  'cloud_stateless',
  'cloud_stealth',
] as const;

const OFFLINE_FALLBACKS: readonly BrowserOfflineFallback[] = [
  'queue_and_notify',
  'fail_host_offline',
  'fallback_cloud_stealth',
] as const;

function healthTone(health: BrowserBackendHealthState): StatusTone {
  switch (health) {
    case 'healthy':
      return 'ok';
    case 'degraded':
      return 'warn';
    case 'unhealthy':
      return 'error';
    case 'disabled':
      return 'idle';
    case 'unknown':
      return 'info';
    default: {
      const _exhaustive: never = health;
      return _exhaustive;
    }
  }
}

function healthLabel(health: BrowserBackendHealthState): string {
  switch (health) {
    case 'healthy':
      return 'Healthy';
    case 'degraded':
      return 'Degraded';
    case 'unhealthy':
      return 'Unhealthy';
    case 'disabled':
      return 'Disabled';
    case 'unknown':
      return 'Unknown';
    default: {
      const _exhaustive: never = health;
      return _exhaustive;
    }
  }
}

function tierLabel(tier: BrowserTier): string {
  switch (tier) {
    case 'tier1_stateless':
      return 'Tier 1 Stateless';
    case 'tier2_local_portal':
      return 'Tier 2 Local Portal';
    case 'tier3_cloud_stealth':
      return 'Tier 3 Cloud Stealth';
    default: {
      const _exhaustive: never = tier;
      return _exhaustive;
    }
  }
}

function runsOnLabel(runsOn: BrowserRunsOn): string {
  switch (runsOn) {
    case 'host':
      return 'Host laptop';
    case 'computer':
      return 'Companion VM';
    case 'cloud':
      return 'Managed cloud';
    case 'gateway':
      return 'Gateway';
    default: {
      const _exhaustive: never = runsOn;
      return _exhaustive;
    }
  }
}

function routingModeLabel(mode: BrowserRoutingMode): string {
  switch (mode) {
    case 'auto':
      return 'Auto (Tier 1 -> 2 -> 3)';
    case 'local_only':
      return 'Local only (VPN / intranet pinned)';
    case 'cloud_stateless':
      return 'Cloud stateless';
    case 'cloud_stealth':
      return 'Cloud stealth (Managed)';
    default: {
      const _exhaustive: never = mode;
      return _exhaustive;
    }
  }
}

function offlineFallbackLabel(fallback: BrowserOfflineFallback): string {
  switch (fallback) {
    case 'queue_and_notify':
      return 'Queue & notify when laptop offline';
    case 'fail_host_offline':
      return 'Fail immediately if host offline';
    case 'fallback_cloud_stealth':
      return 'Fallback to cloud stealth';
    default: {
      const _exhaustive: never = fallback;
      return _exhaustive;
    }
  }
}

function isPrivateOrVpnPattern(pattern: string): boolean {
  const lower = pattern.toLowerCase().trim();
  return (
    lower.includes('.internal') ||
    lower.includes('.corp') ||
    lower.includes('.local') ||
    lower.includes('intranet') ||
    lower.includes('10.') ||
    lower.includes('192.168.') ||
    lower.includes('127.0.0.1') ||
    lower.includes('localhost')
  );
}

function validateRule(
  mode: BrowserRoutingMode,
  domainPattern: string,
  offlineFallback: BrowserOfflineFallback,
): string | null {
  if (!domainPattern.trim()) {
    return 'Domain pattern is required.';
  }
  if (mode === 'local_only' && offlineFallback === 'fallback_cloud_stealth') {
    return 'Safety rule (D-046): local_only rules cannot use fallback_cloud_stealth. Use queue_and_notify or fail_host_offline.';
  }
  if (isPrivateOrVpnPattern(domainPattern) && offlineFallback === 'fallback_cloud_stealth') {
    return 'Safety rule (D-046): private/VPN intranet domains cannot downgrade to cloud stealth.';
  }
  return null;
}

function extractProblemMessage(error: unknown, fallback: string): string {
  if (error && typeof error === 'object') {
    const rec = error as Record<string, unknown>;
    if (typeof rec.detail === 'string' && rec.detail.trim()) {
      return rec.detail;
    }
    if (typeof rec.title === 'string' && rec.title.trim()) {
      return rec.title;
    }
  }
  if (error instanceof Error && error.message) {
    return error.message;
  }
  return fallback;
}

export function BrowserBackendsPage({
  mode = 'workspace',
  initialBotId,
}: BrowserBackendsPageProps) {
  const api = useApiClient();
  const perms = usePermissions();
  const online = useOnlineStatus();
  const queryClient = useQueryClient();

  const permissionsLoaded = perms.permissionsLoaded;
  const canReadBackends = permissionsLoaded && perms.hasPermission('browser_backend', 'read');
  const canTestBackends = permissionsLoaded && perms.hasPermission('browser_backend', 'write');
  const canAdminBackends = permissionsLoaded && perms.hasPermission('browser_backend', 'admin');
  const canReadRouting = permissionsLoaded && perms.hasPermission('browser_routing', 'read');
  const canWriteRouting = permissionsLoaded && perms.hasPermission('browser_routing', 'write');
  const canAdminRouting = permissionsLoaded && perms.hasPermission('browser_routing', 'admin');

  const [scope, setScope] = useState<'org' | 'bot'>(initialBotId ? 'bot' : 'org');
  const [botId, setBotId] = useState(initialBotId ?? 'atlas');

  // Add backend modal/panel state
  const [showAddForm, setShowAddForm] = useState(false);
  const [newName, setNewName] = useState('');
  const [newKind, setNewKind] = useState<BrowserBackendKind>('browserbase-mcp');
  const [newEndpoint, setNewEndpoint] = useState('');
  const [newCredSource, setNewCredSource] = useState<BrowserCredentialSource>('byok');
  // Write-only masked BYOK secret; wiped immediately on submit/close.
  const [newSecretInput, setNewSecretInput] = useState('');

  // Per-backend probe results
  const [testResults, setTestResults] = useState<Record<string, BrowserBackendTestResult>>({});

  // Routing policy draft state
  const [draftMode, setDraftMode] = useState<BrowserRoutingMode | null>(null);
  const [draftFallback, setDraftFallback] = useState<BrowserOfflineFallback | null>(null);
  const [draftRules, setDraftRules] = useState<BrowserRoutingRule[] | null>(null);
  const [rulePattern, setRulePattern] = useState('');
  const [ruleMode, setRuleMode] = useState<BrowserRoutingMode>('local_only');
  const [ruleFallback, setRuleFallback] = useState<BrowserOfflineFallback>('queue_and_notify');
  const [ruleError, setRuleError] = useState<string | null>(null);

  // Preview state
  const [previewUrl, setPreviewUrl] = useState('https://intranet.corp.acme.test');
  const [previewHostOnline, setPreviewHostOnline] = useState(false);
  const [previewResult, setPreviewResult] = useState<BrowserRoutingPreviewResponse | null>(null);

  const [banner, setBanner] = useState<{ tone: StatusTone; text: string } | null>(null);

  const backendsQuery = useQuery({
    queryKey: BACKENDS_QUERY_KEY,
    enabled: canReadBackends && online,
    queryFn: async (): Promise<BrowserBackend[]> => {
      const { data, error } = await api.GET('/api/v1/browser/backends');
      if (error || !data) {
        throw new Error(extractProblemMessage(error, 'Failed to load browser backends.'));
      }
      return data.items;
    },
  });

  const routingQuery = useQuery({
    queryKey: [...ROUTING_QUERY_KEY, scope, scope === 'bot' ? botId : 'org'],
    enabled: canReadRouting && online && (scope === 'org' || botId.trim().length > 0),
    queryFn: async (): Promise<BrowserRoutingPolicy> => {
      if (scope === 'bot') {
        const { data, error } = await api.GET('/api/v1/bots/{botId}/browser-routing', {
          params: { path: { botId: botId.trim() } },
        });
        if (error || !data) {
          throw new Error(extractProblemMessage(error, 'Failed to load bot browser routing.'));
        }
        return data;
      }
      const { data, error } = await api.GET('/api/v1/browser/routing');
      if (error || !data) {
        throw new Error(extractProblemMessage(error, 'Failed to load org browser routing.'));
      }
      return data;
    },
  });

  const policy = routingQuery.data ?? null;
  const effectiveMode = draftMode ?? policy?.mode ?? 'auto';
  const effectiveFallback = draftFallback ?? policy?.offline_fallback ?? 'queue_and_notify';
  const effectiveRules = draftRules ?? policy?.rules ?? [];

  const createBackendMutation = useMutation({
    mutationFn: async (input: {
      name: string;
      kind: BrowserBackendKind;
      endpointUrl?: string;
      credentialSource: BrowserCredentialSource;
      secret?: string;
    }): Promise<BrowserBackend> => {
      const { data, error } = await api.POST('/api/v1/browser/backends', {
        params: {
          header: { 'Idempotency-Key': createIdempotencyKey('brw-backend-create') },
        },
        body: {
          name: input.name,
          kind: input.kind,
          enabled: true,
          endpoint_url: input.endpointUrl || undefined,
          credential_source: input.credentialSource,
          secret: input.secret || undefined,
        },
      });
      if (error || !data) {
        throw new Error(extractProblemMessage(error, 'Failed to save browser backend.'));
      }
      return data;
    },
    onSuccess: (created) => {
      setNewSecretInput('');
      setNewName('');
      setNewEndpoint('');
      setShowAddForm(false);
      setBanner({
        tone: 'ok',
        text: `Saved browser backend "${created.name}" (${created.kind}). Secret cleared from browser memory.`,
      });
      void queryClient.invalidateQueries({ queryKey: BACKENDS_QUERY_KEY });
    },
    onError: (err) => {
      setNewSecretInput('');
      setBanner({
        tone: 'error',
        text: extractProblemMessage(err, 'Failed to save browser backend.'),
      });
    },
  });

  const toggleBackendMutation = useMutation({
    mutationFn: async (backend: BrowserBackend): Promise<BrowserBackend> => {
      const { data, error } = await api.PATCH('/api/v1/browser/backends/{backendId}', {
        params: {
          path: { backendId: backend.id },
          header: { 'Idempotency-Key': createIdempotencyKey('brw-backend-toggle') },
        },
        body: {
          version: backend.version,
          enabled: !backend.enabled,
        },
      });
      if (error || !data) {
        throw new Error(extractProblemMessage(error, 'Failed to toggle browser backend.'));
      }
      return data;
    },
    onSuccess: (updated) => {
      setBanner({
        tone: 'ok',
        text: `Backend "${updated.name}" is now ${updated.enabled ? 'enabled' : 'disabled'}.`,
      });
      void queryClient.invalidateQueries({ queryKey: BACKENDS_QUERY_KEY });
    },
    onError: (err) => {
      setBanner({
        tone: 'error',
        text: extractProblemMessage(err, 'Failed to toggle browser backend.'),
      });
    },
  });

  const testBackendMutation = useMutation({
    mutationFn: async (backendId: string): Promise<BrowserBackendTestResult> => {
      const { data, error } = await api.POST('/api/v1/browser/backends/{backendId}/test', {
        params: { path: { backendId } },
      });
      if (error || !data) {
        throw new Error(extractProblemMessage(error, 'Backend health probe failed.'));
      }
      return data;
    },
    onSuccess: (result) => {
      setTestResults((prev) => ({ ...prev, [result.backend_id]: result }));
      setBanner({
        tone: result.ok ? 'ok' : 'error',
        text: `Probe ${result.kind}: ${healthLabel(result.health)}${
          result.latency_ms !== undefined ? ` (${result.latency_ms} ms)` : ''
        }`,
      });
      void queryClient.invalidateQueries({ queryKey: BACKENDS_QUERY_KEY });
    },
    onError: (err) => {
      setBanner({
        tone: 'error',
        text: extractProblemMessage(err, 'Backend health probe failed.'),
      });
    },
  });

  const saveRoutingMutation = useMutation({
    mutationFn: async (): Promise<BrowserRoutingPolicy> => {
      const validationError =
        effectiveMode === 'local_only' && effectiveFallback === 'fallback_cloud_stealth'
          ? 'Safety rule (D-046): local_only policy cannot use fallback_cloud_stealth.'
          : null;
      if (validationError) {
        throw new Error(validationError);
      }

      const body = {
        mode: effectiveMode,
        offline_fallback: effectiveFallback,
        snapshot_first: policy?.snapshot_first ?? true,
        screenshot_mode: policy?.screenshot_mode ?? ('on_demand' as const),
        rules: effectiveRules,
        version: policy?.version ?? 0,
      };

      if (scope === 'bot') {
        const { data, error } = await api.PUT('/api/v1/bots/{botId}/browser-routing', {
          params: {
            path: { botId: botId.trim() },
            header: { 'Idempotency-Key': createIdempotencyKey('brw-bot-routing') },
          },
          body,
        });
        if (error || !data) {
          throw new Error(extractProblemMessage(error, 'Failed to save bot routing policy.'));
        }
        return data;
      }

      const { data, error } = await api.PUT('/api/v1/browser/routing', {
        params: {
          header: { 'Idempotency-Key': createIdempotencyKey('brw-org-routing') },
        },
        body,
      });
      if (error || !data) {
        throw new Error(extractProblemMessage(error, 'Failed to save org routing policy.'));
      }
      return data;
    },
    onSuccess: (saved) => {
      setDraftMode(null);
      setDraftFallback(null);
      setDraftRules(null);
      setBanner({
        tone: 'ok',
        text: `Saved ${saved.scope === 'org' ? 'organization' : `bot (${saved.bot_id})`} routing policy v${saved.version}.`,
      });
      void queryClient.invalidateQueries({ queryKey: ROUTING_QUERY_KEY });
    },
    onError: (err) => {
      setBanner({
        tone: 'error',
        text: extractProblemMessage(err, 'Failed to save browser routing policy.'),
      });
    },
  });

  const previewMutation = useMutation({
    mutationFn: async (): Promise<BrowserRoutingPreviewResponse> => {
      const { data, error, response } = await api.POST('/api/v1/browser/routing/preview', {
        body: {
          url: previewUrl.trim(),
          bot_id: scope === 'bot' ? botId.trim() : undefined,
          host_online: previewHostOnline,
        },
      });
      if (error || !response.ok || !data) {
        throw new Error(extractProblemMessage(error, 'Routing preview failed.'));
      }
      return data;
    },
    onSuccess: (res) => {
      setPreviewResult(res);
    },
    onError: (err) => {
      setBanner({
        tone: 'error',
        text: extractProblemMessage(err, 'Routing preview failed.'),
      });
    },
  });

  const backends = useMemo(
    () => (canReadBackends ? (backendsQuery.data ?? []) : []),
    [canReadBackends, backendsQuery.data],
  );
  const devToolsBackend = useMemo(
    () => backends.find((b) => b.kind === 'chrome-devtools-mcp') ?? null,
    [backends],
  );
  const devToolsOptIn = Boolean(devToolsBackend?.enabled);

  const devToolsOptInMutation = useMutation({
    mutationFn: async (enabled: boolean): Promise<BrowserBackend> => {
      if (devToolsBackend) {
        const { data, error, response } = await api.PATCH('/api/v1/browser/backends/{backendId}', {
          params: {
            path: { backendId: devToolsBackend.id },
            header: { 'Idempotency-Key': createIdempotencyKey('devtools-optin') },
          },
          body: {
            version: devToolsBackend.version,
            enabled,
          },
        });
        if (error || !response.ok || !data) {
          if (response.status === 409) {
            void queryClient.invalidateQueries({ queryKey: BACKENDS_QUERY_KEY });
            throw new Error(
              extractProblemMessage(
                error,
                'Chrome DevTools backend version conflict (409). Reloaded latest backend state.',
              ),
            );
          }
          throw new Error(
            extractProblemMessage(error, 'Failed to update Chrome DevTools MCP opt-in.'),
          );
        }
        return data;
      }

      const { data, error, response } = await api.POST('/api/v1/browser/backends', {
        params: {
          header: { 'Idempotency-Key': createIdempotencyKey('devtools-create') },
        },
        body: {
          name: 'local-chrome-devtools',
          kind: 'chrome-devtools-mcp',
          runs_on: 'host',
          enabled,
          endpoint_url: 'http://127.0.0.1:9222',
          credential_source: 'none',
        },
      });
      if (error || !response.ok || !data) {
        throw new Error(
          extractProblemMessage(error, 'Failed to configure local Chrome DevTools MCP backend.'),
        );
      }
      return data;
    },
    onSuccess: (updated) => {
      setBanner({
        tone: 'ok',
        text: updated.enabled
          ? 'Enabled local Chrome DevTools MCP backend on loopback host.'
          : 'Disabled local Chrome DevTools MCP backend.',
      });
      void queryClient.invalidateQueries({ queryKey: BACKENDS_QUERY_KEY });
    },
    onError: (err) => {
      setBanner({
        tone: 'error',
        text: extractProblemMessage(err, 'Failed to update Chrome DevTools MCP opt-in.'),
      });
    },
  });

  const canEditRouting = scope === 'org' ? canAdminRouting : canWriteRouting;

  const backendsLoading = canReadBackends && backendsQuery.isLoading;
  const routingOnlyLoading = !canReadBackends && canReadRouting && routingQuery.isLoading;
  const backendsErrored = canReadBackends && backendsQuery.isError;
  const routingOnlyErrored = !canReadBackends && canReadRouting && routingQuery.isError;

  const lifecycle: ScreenLifecycleState = useMemo(() => {
    if (!permissionsLoaded) {
      return 'loading';
    }
    if (!canReadBackends && !canReadRouting) {
      return 'error';
    }
    if (!online) {
      return 'offline';
    }
    if (backendsLoading || routingOnlyLoading) {
      return 'loading';
    }
    if (backendsErrored || routingOnlyErrored) {
      return 'error';
    }
    if (canReadBackends && backends.length === 0 && !showAddForm) {
      return 'empty';
    }
    return 'ready';
  }, [
    permissionsLoaded,
    canReadBackends,
    canReadRouting,
    online,
    backendsLoading,
    routingOnlyLoading,
    backendsErrored,
    routingOnlyErrored,
    backends.length,
    showAddForm,
  ]);

  if (!permissionsLoaded) {
    return (
      <section
        data-testid={
          mode === 'portal' ? 'screen-portal-browser-backends' : 'screen-browser-backends'
        }
        className="space-y-5"
      >
        <ScreenState state="loading" />
      </section>
    );
  }

  if (!canReadBackends && !canReadRouting) {
    return (
      <section
        data-testid={
          mode === 'portal' ? 'screen-portal-browser-backends' : 'screen-browser-backends'
        }
        className="space-y-5"
      >
        <div data-testid="shell-forbidden">
          <ScreenState
            state="error"
            errorMessage="You do not have permission to view browser backends or routing policies."
          />
        </div>
      </section>
    );
  }

  const errorMessage = extractProblemMessage(
    backendsErrored ? backendsQuery.error : routingQuery.error,
    'Unable to load browser backends.',
  );

  return (
    <section
      data-testid={
        mode === 'portal' ? 'screen-portal-browser-backends' : 'screen-browser-backends'
      }
      className="space-y-5"
    >
      <header className="flex flex-wrap items-start justify-between gap-3">
        <div>
          <h1 className="m-0 text-xl font-semibold">Browser Backends &amp; Routing</h1>
          <p className="m-0 mt-1 text-sm" style={{ color: 'var(--hugo-ink-secondary)' }}>
            Configure multi-tier Browser MCP adapters (Tier 1 Stateless, Tier 2 Local Portal, Tier 3
            Cloud Stealth), manage write-only BYOK credentials, and govern domain routing rules with
            VPN non-downgrade protection.
          </p>
        </div>

        <PermissionGate require={{ obj: 'browser_backend', act: 'admin' }}>
          <Button
            variant="primary"
            data-testid="browser-backend-add"
            disabled={!online}
            onClick={() => setShowAddForm((prev) => !prev)}
          >
            {showAddForm ? 'Close form' : 'Add browser backend'}
          </Button>
        </PermissionGate>
      </header>

      {banner && (
        <div
          role="status"
          data-testid="browser-action-banner"
          className="flex items-center gap-2 border px-3 py-2 text-sm"
          style={{
            borderColor: 'var(--hugo-fill-border)',
            backgroundColor: 'var(--hugo-surface-panel)',
            borderRadius: 'var(--hugo-radius-sm)',
          }}
        >
          <StatusPill tone={banner.tone} label={banner.tone === 'ok' ? 'Updated' : 'Error'} />
          <span>{banner.text}</span>
        </div>
      )}

      {showAddForm && canAdminBackends && online && (
        <Card data-testid="browser-backend-modal">
          <CardHeader>
            <CardTitle>Configure Browser MCP Backend</CardTitle>
            <CardDescription>
              BYOK provider secrets are encrypted via KMS on save, cleared immediately from form
              state, and never returned.
            </CardDescription>
          </CardHeader>
          <CardContent>
            <form
              className="grid gap-3 md:grid-cols-2"
              onSubmit={(event) => {
                event.preventDefault();
                if (!newName.trim()) {
                  setBanner({ tone: 'error', text: 'Backend name is required.' });
                  return;
                }
                const secretValue = newSecretInput;
                setNewSecretInput('');
                createBackendMutation.mutate({
                  name: newName.trim(),
                  kind: newKind,
                  endpointUrl: newEndpoint.trim() || undefined,
                  credentialSource: newCredSource,
                  secret: secretValue || undefined,
                });
              }}
            >
              <label className="flex flex-col gap-1 text-sm">
                <span className="font-medium">Backend name</span>
                <Input
                  data-testid="browser-backend-name-input"
                  placeholder="Browserbase Stealth Pool"
                  value={newName}
                  onChange={(event) => setNewName(event.target.value)}
                />
              </label>
              <label className="flex flex-col gap-1 text-sm">
                <span className="font-medium">Adapter kind</span>
                <select
                  aria-label="Browser backend kind"
                  data-testid="browser-backend-kind-select"
                  value={newKind}
                  onChange={(event) => setNewKind(event.target.value as BrowserBackendKind)}
                  className="hugo-focus-ring border px-2.5 py-2 text-sm"
                  style={{
                    backgroundColor: 'var(--hugo-surface-panel)',
                    borderColor: 'var(--hugo-fill-border-strong)',
                    borderRadius: 'var(--hugo-radius-sm)',
                    color: 'var(--hugo-ink-primary)',
                  }}
                >
                  {BACKEND_KINDS.map((k) => (
                    <option key={k} value={k}>
                      {k}
                    </option>
                  ))}
                </select>
              </label>

              <label className="flex flex-col gap-1 text-sm">
                <span className="font-medium">
                  Endpoint URL (optional; loopback-only for Chrome DevTools)
                </span>
                <Input
                  data-testid="browser-backend-endpoint-input"
                  placeholder="https://mcp.browserbase.example"
                  value={newEndpoint}
                  onChange={(event) => setNewEndpoint(event.target.value)}
                />
              </label>

              <label className="flex flex-col gap-1 text-sm">
                <span className="font-medium">Credential source</span>
                <select
                  aria-label="Credential source"
                  data-testid="browser-backend-cred-source-select"
                  value={newCredSource}
                  onChange={(event) =>
                    setNewCredSource(event.target.value as BrowserCredentialSource)
                  }
                  className="hugo-focus-ring border px-2.5 py-2 text-sm"
                  style={{
                    backgroundColor: 'var(--hugo-surface-panel)',
                    borderColor: 'var(--hugo-fill-border-strong)',
                    borderRadius: 'var(--hugo-radius-sm)',
                    color: 'var(--hugo-ink-primary)',
                  }}
                >
                  <option value="none">None</option>
                  <option value="platform_secret">Platform managed</option>
                  <option value="byok">Tenant BYOK (write-only)</option>
                  <option value="vault_ref">Vault reference</option>
                </select>
              </label>

              <label className="flex flex-col gap-1 text-sm md:col-span-2">
                <span className="font-medium">BYOK API Secret (write-only, masked)</span>
                <Input
                  type="password"
                  autoComplete="new-password"
                  data-testid="browser-backend-secret-input"
                  placeholder="Enter provider API key (never displayed after save)"
                  value={newSecretInput}
                  onChange={(event) => setNewSecretInput(event.target.value)}
                />
              </label>

              <div className="flex items-center gap-2 md:col-span-2">
                <Button
                  type="submit"
                  variant="primary"
                  data-testid="browser-backend-save"
                  disabled={createBackendMutation.isPending}
                >
                  Save backend
                </Button>
                <Button
                  type="button"
                  variant="ghost"
                  onClick={() => {
                    setNewSecretInput('');
                    setShowAddForm(false);
                  }}
                >
                  Cancel
                </Button>
              </div>
            </form>
          </CardContent>
        </Card>
      )}

      <ScreenState
        state={lifecycle}
        emptyTitle="No browser backends configured"
        emptyDescription="Add a Playwright, Chrome DevTools, Browserbase, or Kernel MCP adapter to enable automated browsing."
        errorMessage={errorMessage}
        onRetry={
          canReadBackends
            ? () => void backendsQuery.refetch()
            : canReadRouting
              ? () => void routingQuery.refetch()
              : undefined
        }
        retryTestId="browser-backends-retry"
      >
        {canReadBackends && (
          <div className="grid gap-3 md:grid-cols-2" data-testid="browser-backend-list">
            {backends.map((backend) => {
              const probe = testResults[backend.id];
              return (
                <Card key={backend.id} data-testid={`browser-backend-card-${backend.id}`}>
                  <CardHeader className="flex flex-wrap flex-row items-center justify-between gap-2">
                    <div>
                      <CardTitle>{backend.name}</CardTitle>
                      <CardDescription>
                        {backend.kind} · {tierLabel(backend.tier)} · {runsOnLabel(backend.runs_on)}
                      </CardDescription>
                    </div>
                    <div className="flex flex-wrap items-center gap-1.5">
                      <StatusPill
                        tone={backend.enabled ? 'ok' : 'idle'}
                        label={backend.enabled ? 'Enabled' : 'Disabled'}
                      />
                      <StatusPill
                        tone={healthTone(probe?.health ?? backend.health)}
                        label={healthLabel(probe?.health ?? backend.health)}
                      />
                    </div>
                  </CardHeader>
                  <CardContent className="space-y-3">
                    <div
                      className="grid gap-1 text-xs"
                      style={{ color: 'var(--hugo-ink-secondary)' }}
                    >
                      <div>
                        <strong>Credential:</strong> {backend.credential_source} ·{' '}
                        {backend.has_secret ? 'Secret configured (write-only)' : 'No BYOK secret'}
                      </div>
                      {backend.endpoint_url && (
                        <div>
                          <strong>Endpoint:</strong> {backend.endpoint_url}
                        </div>
                      )}
                      {probe && (
                        <div data-testid={`browser-probe-result-${backend.id}`}>
                          <strong>Last probe:</strong> {healthLabel(probe.health)}
                          {probe.latency_ms !== undefined ? ` · ${probe.latency_ms} ms` : ''}
                          {probe.message ? ` · ${probe.message}` : ''}
                        </div>
                      )}
                    </div>

                    <div className="flex flex-wrap items-center gap-2">
                      <PermissionGate require={{ obj: 'browser_backend', act: 'admin' }}>
                        <Button
                          size="sm"
                          variant="outline"
                          data-testid="browser-backend-toggle"
                          disabled={toggleBackendMutation.isPending}
                          onClick={() => toggleBackendMutation.mutate(backend)}
                        >
                          {backend.enabled ? 'Disable' : 'Enable'}
                        </Button>
                      </PermissionGate>
                      <PermissionGate require={{ obj: 'browser_backend', act: 'write' }}>
                        <Button
                          size="sm"
                          variant="primary"
                          data-testid="browser-backend-test"
                          disabled={!canTestBackends || testBackendMutation.isPending}
                          onClick={() => testBackendMutation.mutate(backend.id)}
                        >
                          Test connection
                        </Button>
                      </PermissionGate>
                    </div>
                  </CardContent>
                </Card>
              );
            })}
          </div>
        )}
      </ScreenState>

      {/* Local Chrome DevTools MCP Opt-In & Tab Revocation Panel (D-048) — remains accessible even with 0 backends */}
      {online && !backendsLoading && !backendsErrored && canReadBackends && (
        <Card data-testid="devtools-optin-panel">
          <CardHeader className="flex flex-wrap flex-row items-center justify-between gap-2">
            <div>
              <CardTitle>Local Chrome DevTools MCP (Tier 2 Opt-In)</CardTitle>
              <CardDescription>
                Loopback-only (`127.0.0.1`) explicit allowlist attachment to your existing local
                Chrome profile. Off by default.
              </CardDescription>
            </div>
            <StatusPill
              tone={devToolsOptIn ? 'warn' : 'idle'}
              label={devToolsOptIn ? 'Opted in (Loopback only)' : 'Opt-in disabled'}
            />
          </CardHeader>
          <CardContent className="space-y-3">
            <div className="flex flex-wrap items-center justify-between gap-3">
              <Switch
                data-testid="devtools-optin-toggle"
                checked={devToolsOptIn}
                disabled={!canAdminBackends || devToolsOptInMutation.isPending}
                onCheckedChange={(checked) => devToolsOptInMutation.mutate(checked)}
                label="Enable local hugod Chrome DevTools MCP consent"
              />
              <Button
                size="sm"
                variant="danger"
                data-testid="devtools-revoke-tabs"
                disabled
                title="Tab consent revocation runs locally on hugod (no cloud revoke endpoint available)."
              >
                Revoke tab consents (requires local hugod)
              </Button>
            </div>
            <p className="m-0 text-xs" style={{ color: 'var(--hugo-ink-secondary)' }}>
              Device opt-in is also gated locally by <code>BROWSER_CHROME_DEVTOOLS_ENABLED</code> on{' '}
              <code>hugod</code>. Per-tab consents live only on your local daemon and are revoked
              from <code>hugod</code> directly.
            </p>
            {devToolsOptIn && (
              <div
                role="status"
                data-testid="devtools-loopback-warning"
                className="border p-2.5 text-xs"
                style={{
                  borderColor: 'var(--hugo-status-warn)',
                  backgroundColor: 'var(--hugo-status-warn-surface)',
                  borderRadius: 'var(--hugo-radius-sm)',
                }}
              >
                Loopback (`127.0.0.1`) &amp; domain allowlist warning: Chrome DevTools MCP attaches
                only to explicitly consented tabs on your host daemon and never exposes CDP ports
                off-device.
              </div>
            )}
          </CardContent>
        </Card>
      )}

      {/* Hierarchical Routing Policy Editor & URL Preview — remains accessible even with 0 backends */}
      {online && !routingOnlyLoading && !routingOnlyErrored && !backendsLoading && !backendsErrored && canReadRouting && (
        <div className="grid gap-4 lg:grid-cols-[minmax(0,1.4fr)_minmax(0,1fr)]">
            <Card data-testid="browser-routing-editor">
              <CardHeader className="flex flex-wrap flex-row items-center justify-between gap-2">
                <div>
                  <CardTitle>Browser Routing Policy</CardTitle>
                  <CardDescription>
                    Configure org default or per-bot routing mode, offline-laptop fallback, and
                    ordered domain-pattern rules.
                  </CardDescription>
                </div>
                <StatusPill
                  tone="info"
                  label={
                    scope === 'org'
                      ? `Org Default (v${policy?.version ?? 0})`
                      : `Bot Override: ${botId} (v${policy?.version ?? 0})`
                  }
                />
              </CardHeader>
              <CardContent className="space-y-4">
                <div className="grid gap-3 md:grid-cols-2">
                  <label className="flex flex-col gap-1 text-sm">
                    <span className="font-medium">Policy scope</span>
                    <select
                      aria-label="Routing scope"
                      data-testid="routing-scope-pick"
                      value={scope}
                      onChange={(event) => {
                        setScope(event.target.value as 'org' | 'bot');
                        setDraftMode(null);
                        setDraftFallback(null);
                        setDraftRules(null);
                      }}
                      className="hugo-focus-ring border px-2.5 py-2 text-sm"
                      style={{
                        backgroundColor: 'var(--hugo-surface-panel)',
                        borderColor: 'var(--hugo-fill-border-strong)',
                        borderRadius: 'var(--hugo-radius-sm)',
                        color: 'var(--hugo-ink-primary)',
                      }}
                    >
                      <option value="org">Org Default</option>
                      <option value="bot">Per-bot override (?bot)</option>
                    </select>
                  </label>

                  {scope === 'bot' && (
                    <label className="flex flex-col gap-1 text-sm">
                      <span className="font-medium">Bot ID</span>
                      <Input
                        data-testid="routing-bot-id-input"
                        value={botId}
                        onChange={(event) => setBotId(event.target.value)}
                      />
                    </label>
                  )}

                  <label className="flex flex-col gap-1 text-sm">
                    <span className="font-medium">Default routing mode</span>
                    <select
                      aria-label="Default routing mode"
                      data-testid="routing-mode-pick"
                      value={effectiveMode}
                      disabled={!canEditRouting}
                      onChange={(event) => setDraftMode(event.target.value as BrowserRoutingMode)}
                      className="hugo-focus-ring border px-2.5 py-2 text-sm"
                      style={{
                        backgroundColor: 'var(--hugo-surface-panel)',
                        borderColor: 'var(--hugo-fill-border-strong)',
                        borderRadius: 'var(--hugo-radius-sm)',
                        color: 'var(--hugo-ink-primary)',
                      }}
                    >
                      {ROUTING_MODES.map((m) => (
                        <option key={m} value={m}>
                          {routingModeLabel(m)}
                        </option>
                      ))}
                    </select>
                  </label>

                  <label className="flex flex-col gap-1 text-sm">
                    <span className="font-medium">Default offline-laptop fallback</span>
                    <select
                      aria-label="Default offline fallback"
                      data-testid="routing-fallback-pick"
                      value={effectiveFallback}
                      disabled={!canEditRouting}
                      onChange={(event) =>
                        setDraftFallback(event.target.value as BrowserOfflineFallback)
                      }
                      className="hugo-focus-ring border px-2.5 py-2 text-sm"
                      style={{
                        backgroundColor: 'var(--hugo-surface-panel)',
                        borderColor: 'var(--hugo-fill-border-strong)',
                        borderRadius: 'var(--hugo-radius-sm)',
                        color: 'var(--hugo-ink-primary)',
                      }}
                    >
                      {OFFLINE_FALLBACKS.map((fb) => (
                        <option key={fb} value={fb}>
                          {offlineFallbackLabel(fb)}
                        </option>
                      ))}
                    </select>
                  </label>
                </div>

                {/* Ordered Domain Rules */}
                <div className="space-y-2">
                  <div className="text-xs font-semibold uppercase tracking-wide">
                    Ordered Domain-Pattern Rules
                  </div>
                  <ul className="m-0 list-none space-y-1.5 p-0 text-xs">
                    {effectiveRules.map((rule, idx) => (
                      <li
                        key={rule.id ?? `${rule.domain_pattern}-${idx}`}
                        className="flex flex-wrap items-center justify-between gap-2 border px-2.5 py-2"
                        style={{
                          borderColor: 'var(--hugo-fill-border)',
                          borderRadius: 'var(--hugo-radius-sm)',
                        }}
                      >
                        <div className="flex flex-wrap items-center gap-2">
                          <span className="font-mono font-semibold">{rule.domain_pattern}</span>
                          <StatusPill
                            tone={rule.mode === 'local_only' ? 'warn' : 'info'}
                            label={rule.mode}
                          />
                          <span>{rule.offline_fallback}</span>
                          {rule.locked && (
                            <StatusPill tone="error" label="Org locked (no VPN downgrade)" />
                          )}
                        </div>
                      </li>
                    ))}
                  </ul>

                  {canEditRouting && (
                    <div
                      className="space-y-2 border p-3"
                      style={{
                        borderColor: 'var(--hugo-fill-border)',
                        borderRadius: 'var(--hugo-radius-sm)',
                      }}
                    >
                      <div className="grid gap-2 md:grid-cols-3">
                        <label className="flex flex-col gap-1 text-sm">
                          <span className="font-medium">Domain pattern</span>
                          <Input
                            data-testid="routing-rule-pattern-input"
                            placeholder="*.corp.acme.test"
                            value={rulePattern}
                            onChange={(event) => {
                              setRulePattern(event.target.value);
                              setRuleError(null);
                            }}
                          />
                        </label>
                        <label className="flex flex-col gap-1 text-sm">
                          <span className="font-medium">Rule mode</span>
                          <select
                            aria-label="Rule mode"
                            data-testid="routing-rule-mode-select"
                            value={ruleMode}
                            onChange={(event) => {
                              setRuleMode(event.target.value as BrowserRoutingMode);
                              setRuleError(null);
                            }}
                            className="hugo-focus-ring border px-2 py-2 text-sm"
                            style={{
                              backgroundColor: 'var(--hugo-surface-panel)',
                              borderColor: 'var(--hugo-fill-border-strong)',
                              borderRadius: 'var(--hugo-radius-sm)',
                              color: 'var(--hugo-ink-primary)',
                            }}
                          >
                            {ROUTING_MODES.map((m) => (
                              <option key={m} value={m}>
                                {m}
                              </option>
                            ))}
                          </select>
                        </label>
                        <label className="flex flex-col gap-1 text-sm">
                          <span className="font-medium">Offline fallback</span>
                          <select
                            aria-label="Rule offline fallback"
                            data-testid="routing-rule-fallback-select"
                            value={ruleFallback}
                            onChange={(event) => {
                              setRuleFallback(event.target.value as BrowserOfflineFallback);
                              setRuleError(null);
                            }}
                            className="hugo-focus-ring border px-2 py-2 text-sm"
                            style={{
                              backgroundColor: 'var(--hugo-surface-panel)',
                              borderColor: 'var(--hugo-fill-border-strong)',
                              borderRadius: 'var(--hugo-radius-sm)',
                              color: 'var(--hugo-ink-primary)',
                            }}
                          >
                            {OFFLINE_FALLBACKS.map((fb) => (
                              <option key={fb} value={fb}>
                                {fb}
                              </option>
                            ))}
                          </select>
                        </label>
                      </div>

                      {ruleError && (
                        <div
                          role="alert"
                          data-testid="routing-rule-validation-error"
                          className="text-xs font-medium"
                          style={{ color: 'var(--hugo-status-error)' }}
                        >
                          {ruleError}
                        </div>
                      )}

                      <div className="flex flex-wrap items-center gap-2">
                        <Button
                          size="sm"
                          variant="outline"
                          data-testid="routing-rule-add"
                          onClick={() => {
                            const err = validateRule(ruleMode, rulePattern, ruleFallback);
                            if (err) {
                              setRuleError(err);
                              return;
                            }
                            const nextRule: BrowserRoutingRule = {
                              priority: (effectiveRules.length + 1) * 10,
                              domain_pattern: rulePattern.trim(),
                              mode: ruleMode,
                              offline_fallback: ruleFallback,
                            };
                            setDraftRules([...effectiveRules, nextRule]);
                            setRulePattern('');
                            setRuleError(null);
                          }}
                        >
                          Add rule
                        </Button>
                        <Button
                          size="sm"
                          variant="primary"
                          data-testid="routing-rule-save"
                          disabled={saveRoutingMutation.isPending}
                          onClick={() => saveRoutingMutation.mutate()}
                        >
                          Save routing policy
                        </Button>
                      </div>
                    </div>
                  )}
                </div>
              </CardContent>
            </Card>

            {/* URL Routing Preview Simulator */}
            <Card data-testid="browser-routing-preview">
              <CardHeader>
                <CardTitle>URL Routing Preview</CardTitle>
                <CardDescription>
                  Test which tier, backend, and offline action wins for any target URL.
                </CardDescription>
              </CardHeader>
              <CardContent className="space-y-3">
                <label className="flex flex-col gap-1 text-sm">
                  <span className="font-medium">Target URL</span>
                  <Input
                    data-testid="routing-preview-url-input"
                    value={previewUrl}
                    onChange={(event) => setPreviewUrl(event.target.value)}
                  />
                </label>
                <Switch
                  data-testid="routing-preview-host-online"
                  checked={previewHostOnline}
                  onCheckedChange={(checked) => setPreviewHostOnline(checked)}
                  label={previewHostOnline ? 'Host laptop online' : 'Host laptop offline'}
                />
                <Button
                  variant="primary"
                  data-testid="routing-preview-run"
                  disabled={previewMutation.isPending || !previewUrl.trim()}
                  onClick={() => previewMutation.mutate()}
                >
                  Run routing preview
                </Button>

                {previewResult && (
                  <div
                    data-testid="routing-preview-result"
                    className="space-y-2 border p-3 text-xs"
                    style={{
                      borderColor: 'var(--hugo-fill-border)',
                      borderRadius: 'var(--hugo-radius-sm)',
                    }}
                  >
                    <div className="flex flex-wrap items-center gap-1.5">
                      <StatusPill tone="info" label={tierLabel(previewResult.tier)} />
                      <StatusPill
                        tone={previewResult.mode === 'local_only' ? 'warn' : 'ok'}
                        label={previewResult.mode}
                      />
                      {previewResult.offline_action && (
                        <StatusPill tone="warn" label={previewResult.offline_action} />
                      )}
                    </div>
                    <div>
                      <strong>Backend:</strong> {previewResult.backend_kind} ({previewResult.runs_on}
                      )
                    </div>
                    {previewResult.reason && (
                      <div>
                        <strong>Reason:</strong> {previewResult.reason}
                      </div>
                    )}
                  </div>
                )}
              </CardContent>
            </Card>
          </div>
        )}
    </section>
  );
}
