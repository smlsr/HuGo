import { useMemo, useState } from 'react';
import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query';
import type { components } from '@hugo/api-client-ts';
import { useApiClient } from '../../app/api';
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
  type ScreenLifecycleState,
  type StatusTone,
} from '../../components/ui';

type PlatformBifrostConfig = components['schemas']['PlatformBifrostConfig'];
type PlatformBifrostProvider = components['schemas']['PlatformBifrostProvider'];
type PlatformBifrostStatus = components['schemas']['PlatformBifrostStatus'];
type PlatformConfigValidationResult = components['schemas']['PlatformConfigValidationResult'];

type GoogleBackendMode = 'google_vertex' | 'google_ai_studio';

const BIFROST_STATUS_KEY = ['platform', 'bifrost', 'status'] as const;
const BIFROST_CONFIG_KEY = ['platform', 'bifrost', 'config'] as const;
const BIFROST_PROVIDERS_KEY = ['platform', 'bifrost', 'providers'] as const;

function googleModeLabel(mode: string): string {
  switch (mode) {
    case 'google_vertex':
      return 'Google Vertex AI (ADC)';
    case 'google_ai_studio':
      return 'Google AI Studio (API key)';
    default:
      return mode;
  }
}

function extractError(error: unknown, fallback: string): string {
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

export function PlatformBifrostPage() {
  const api = useApiClient();
  const perms = usePermissions();
  const online = useOnlineStatus();
  const queryClient = useQueryClient();

  const canRead = perms.hasPermission('platform_bifrost', 'read');
  const canWrite = perms.hasPermission('platform_bifrost', 'write');
  const canAdmin = perms.hasPermission('platform_bifrost', 'admin');

  const [providerFilter, setProviderFilter] = useState('');
  const [draftGoogleMode, setDraftGoogleMode] = useState<GoogleBackendMode | null>(null);
  const [draftConfigText, setDraftConfigText] = useState<string | null>(null);
  const [rotatingProviderId, setRotatingProviderId] = useState<string | null>(null);
  // Write-only masked provider API key; wiped immediately after submit.
  const [providerSecretInput, setProviderSecretInput] = useState('');
  const [validationResult, setValidationResult] = useState<PlatformConfigValidationResult | null>(
    null,
  );
  const [probeResults, setProbeResults] = useState<
    Record<string, PlatformConfigValidationResult>
  >({});
  const [banner, setBanner] = useState<{ tone: StatusTone; text: string } | null>(null);

  const statusQuery = useQuery({
    queryKey: BIFROST_STATUS_KEY,
    enabled: canRead && online,
    queryFn: async (): Promise<PlatformBifrostStatus> => {
      const { data, error } = await api.GET('/api/v1/platform/bifrost/status');
      if (error || !data) {
        throw new Error(extractError(error, 'Unable to load Bifrost status.'));
      }
      return data;
    },
  });

  const configQuery = useQuery({
    queryKey: BIFROST_CONFIG_KEY,
    enabled: canRead && online,
    queryFn: async (): Promise<PlatformBifrostConfig> => {
      const { data, error } = await api.GET('/api/v1/platform/bifrost/config');
      if (error || !data) {
        throw new Error(extractError(error, 'Unable to load Bifrost config.'));
      }
      return data;
    },
  });

  const providersQuery = useQuery({
    queryKey: BIFROST_PROVIDERS_KEY,
    enabled: canRead && online,
    queryFn: async (): Promise<PlatformBifrostProvider[]> => {
      const { data, error } = await api.GET('/api/v1/platform/bifrost/providers');
      if (error || !data) {
        throw new Error(extractError(error, 'Unable to load Bifrost provider pools.'));
      }
      return data.items ?? [];
    },
  });

  const status = statusQuery.data;
  const cfg = configQuery.data;
  const providers = providersQuery.data ?? [];

  const effectiveGoogleMode: GoogleBackendMode =
    draftGoogleMode ??
    (cfg?.google_backend_mode === 'google_ai_studio' ? 'google_ai_studio' : 'google_vertex');
  const effectiveConfigText = draftConfigText ?? cfg?.config_text ?? '';

  const buildConfigBody = (overrideMode?: GoogleBackendMode): PlatformBifrostConfig => ({
    revision: cfg?.revision,
    config_text: effectiveConfigText,
    google_backend_mode: overrideMode ?? effectiveGoogleMode,
    default_vertex_project_id: cfg?.default_vertex_project_id,
    default_vertex_region: cfg?.default_vertex_region,
  });

  const validateMutation = useMutation({
    mutationFn: async (): Promise<PlatformConfigValidationResult> => {
      const { data, error } = await api.POST('/api/v1/platform/bifrost/validate', {
        body: buildConfigBody(),
      });
      if (error || !data) {
        throw new Error(extractError(error, 'Bifrost config validation failed.'));
      }
      return data;
    },
    onSuccess: (res) => {
      setValidationResult(res);
      setBanner({
        tone: res.ok ? 'ok' : 'error',
        text: res.ok
          ? `Bifrost config valid: ${(res.messages ?? ['ok']).join('; ')}`
          : `Bifrost config invalid: ${(res.messages ?? ['check syntax']).join('; ')}`,
      });
    },
    onError: (err) => {
      setBanner({ tone: 'error', text: extractError(err, 'Bifrost config validation failed.') });
    },
  });

  const saveConfigMutation = useMutation({
    mutationFn: async (overrideMode?: GoogleBackendMode): Promise<PlatformBifrostConfig> => {
      const { data, error } = await api.PUT('/api/v1/platform/bifrost/config', {
        body: buildConfigBody(overrideMode),
      });
      if (error || !data) {
        throw new Error(extractError(error, 'Failed to save Bifrost config.'));
      }
      return data;
    },
    onSuccess: (saved) => {
      setDraftConfigText(null);
      setDraftGoogleMode(null);
      queryClient.setQueryData(BIFROST_CONFIG_KEY, saved);
      setBanner({
        tone: 'ok',
        text: `Saved Bifrost config (${googleModeLabel(saved.google_backend_mode ?? effectiveGoogleMode)}, rev ${saved.revision ?? 'new'}).`,
      });
      void queryClient.invalidateQueries({ queryKey: BIFROST_STATUS_KEY });
    },
    onError: (err) => {
      setBanner({ tone: 'error', text: extractError(err, 'Failed to save Bifrost config.') });
    },
  });

  const reloadMutation = useMutation({
    mutationFn: async (): Promise<PlatformBifrostStatus> => {
      const { data, error } = await api.POST('/api/v1/platform/bifrost/reload');
      if (error || !data) {
        throw new Error(extractError(error, 'Failed to reload Bifrost.'));
      }
      return data;
    },
    onSuccess: (next) => {
      queryClient.setQueryData(BIFROST_STATUS_KEY, next);
      setBanner({
        tone: 'ok',
        text: `Bifrost reloaded (${next.reload_mode ?? 'reload'}) · Health: ${next.health ?? 'ok'}`,
      });
    },
    onError: (err) => {
      setBanner({ tone: 'error', text: extractError(err, 'Failed to reload Bifrost.') });
    },
  });

  const restartMutation = useMutation({
    mutationFn: async (): Promise<PlatformBifrostStatus> => {
      const { data, error } = await api.POST('/api/v1/platform/bifrost/restart');
      if (error || !data) {
        throw new Error(extractError(error, 'Failed to restart Bifrost.'));
      }
      return data;
    },
    onSuccess: (next) => {
      queryClient.setQueryData(BIFROST_STATUS_KEY, next);
      setBanner({
        tone: 'ok',
        text: `Bifrost supervised restart completed · Health: ${next.health ?? 'ok'}`,
      });
    },
    onError: (err) => {
      setBanner({ tone: 'error', text: extractError(err, 'Failed to restart Bifrost.') });
    },
  });

  const rotateProviderMutation = useMutation({
    mutationFn: async (input: {
      providerId: string;
      secretValue: string;
    }): Promise<PlatformBifrostProvider> => {
      const { data, error } = await api.PUT(
        '/api/v1/platform/bifrost/providers/{providerId}/secret',
        {
          params: { path: { providerId: input.providerId } },
          body: {
            google_backend_mode: effectiveGoogleMode,
            secret_value: input.secretValue,
          },
        },
      );
      if (error || !data) {
        throw new Error(extractError(error, 'Failed to rotate provider key.'));
      }
      return data;
    },
    onSuccess: (updated) => {
      setProviderSecretInput('');
      setRotatingProviderId(null);
      setBanner({
        tone: 'ok',
        text: `Rotated platform provider key for ${updated.provider ?? updated.provider_id} (${updated.fingerprint ?? 'sealed'}).`,
      });
      void queryClient.invalidateQueries({ queryKey: BIFROST_PROVIDERS_KEY });
    },
    onError: (err) => {
      setProviderSecretInput('');
      setBanner({ tone: 'error', text: extractError(err, 'Failed to rotate provider key.') });
    },
  });

  const testProviderMutation = useMutation({
    mutationFn: async (
      providerId: string,
    ): Promise<{ providerId: string; result: PlatformConfigValidationResult }> => {
      const { data, error } = await api.POST(
        '/api/v1/platform/bifrost/providers/{providerId}/test',
        {
          params: { path: { providerId } },
        },
      );
      if (error || !data) {
        throw new Error(extractError(error, 'Provider health probe failed.'));
      }
      return { providerId, result: data };
    },
    onSuccess: ({ providerId, result }) => {
      setProbeResults((prev) => ({ ...prev, [providerId]: result }));
      setBanner({
        tone: result.ok ? 'ok' : 'error',
        text: `Provider ${providerId} test: ${result.ok ? 'Healthy' : 'Failed'} (${(result.messages ?? []).join('; ')})`,
      });
    },
    onError: (err) => {
      setBanner({ tone: 'error', text: extractError(err, 'Provider health probe failed.') });
    },
  });

  const filteredProviders = useMemo(() => {
    const q = providerFilter.trim().toLowerCase();
    if (!q) {
      return providers;
    }
    return providers.filter(
      (p) =>
        (p.provider ?? '').toLowerCase().includes(q) ||
        (p.provider_id ?? '').toLowerCase().includes(q) ||
        (p.health ?? '').toLowerCase().includes(q) ||
        (p.credential_source ?? '').toLowerCase().includes(q),
    );
  }, [providers, providerFilter]);

  const lifecycle: ScreenLifecycleState = useMemo(() => {
    if (!online) {
      return 'offline';
    }
    if (!canRead) {
      return 'error';
    }
    if (statusQuery.isPending || configQuery.isPending || providersQuery.isPending) {
      return 'loading';
    }
    if (statusQuery.isError || configQuery.isError || providersQuery.isError) {
      return 'error';
    }
    if (!status && providers.length === 0) {
      return 'empty';
    }
    return 'ready';
  }, [
    online,
    canRead,
    statusQuery.isPending,
    configQuery.isPending,
    providersQuery.isPending,
    statusQuery.isError,
    configQuery.isError,
    providersQuery.isError,
    status,
    providers.length,
  ]);

  return (
    <section data-testid="screen-platform-bifrost" className="space-y-4">
      <header className="flex flex-wrap items-start justify-between gap-3">
        <div>
          <h1 className="m-0 text-xl font-semibold">
            Bifrost Router &amp; Vertex / AI Studio Keys
          </h1>
          <p className="m-0 mt-1 text-sm" style={{ color: 'var(--hugo-ink-secondary)' }}>
            Manage platform-owned upstream provider pools, switch Gemini backend mode between Vertex
            AI and AI Studio, and reload or restart Bifrost with post-action health checks.
          </p>
        </div>

        <PermissionGate require={{ obj: 'platform_bifrost', act: 'admin' }}>
          <div className="flex flex-wrap items-center gap-2">
            <Button
              size="sm"
              variant="outline"
              data-testid="bifrost-reload"
              disabled={!online || !canAdmin || reloadMutation.isPending}
              onClick={() => reloadMutation.mutate()}
            >
              Hot reload
            </Button>
            <Button
              size="sm"
              variant="danger"
              data-testid="bifrost-restart"
              disabled={!online || !canAdmin || restartMutation.isPending}
              onClick={() => restartMutation.mutate()}
            >
              Supervised restart
            </Button>
          </div>
        </PermissionGate>
      </header>

      {banner && (
        <div
          role="status"
          data-testid="bifrost-action-banner"
          className="flex items-center gap-2 border px-3 py-2 text-sm"
          style={{
            borderColor: 'var(--hugo-fill-border)',
            backgroundColor: 'var(--hugo-surface-panel)',
            borderRadius: 'var(--hugo-radius-sm)',
          }}
        >
          <StatusPill tone={banner.tone} label={banner.tone === 'ok' ? 'OK' : 'Error'} />
          <span>{banner.text}</span>
        </div>
      )}

      <ScreenState
        state={lifecycle}
        emptyTitle="No Bifrost router status available"
        emptyDescription="Bifrost gateway telemetry and provider pools will appear here once registered."
        errorMessage={
          !canRead
            ? 'Forbidden: platform_bifrost:read capability is required.'
            : extractError(
                statusQuery.error ?? configQuery.error ?? providersQuery.error,
                'Unable to load Bifrost admin.',
              )
        }
        onRetry={
          canRead
            ? () => {
                void statusQuery.refetch();
                void configQuery.refetch();
                void providersQuery.refetch();
              }
            : undefined
        }
        retryTestId="bifrost-retry"
      >
        <div className="space-y-4">
          {/* Status + Google Backend Mode Switch */}
          <Card data-testid="bifrost-status-card">
            <CardHeader className="flex flex-wrap flex-row items-center justify-between gap-2">
              <div>
                <CardTitle>{status?.service ?? 'hugo-bifrost'}</CardTitle>
                <CardDescription>
                  Pools: {(status?.active_provider_pools ?? []).join(', ') || 'none'} · Reload
                  mode: {status?.reload_mode ?? '—'}
                </CardDescription>
              </div>
              <div className="flex flex-wrap items-center gap-1.5">
                <StatusPill
                  data-testid="bifrost-health-pill"
                  tone={status?.health === 'ok' ? 'ok' : 'warn'}
                  label={`Health: ${status?.health ?? 'unknown'}`}
                />
                <StatusPill
                  data-testid="bifrost-google-mode-pill"
                  tone="info"
                  label={googleModeLabel(effectiveGoogleMode)}
                />
              </div>
            </CardHeader>
            <CardContent className="flex flex-wrap items-end gap-3">
              <label className="flex flex-col gap-1 text-sm">
                <span className="font-medium">Platform Gemini Backend Mode</span>
                <select
                  aria-label="Platform Gemini backend mode"
                  data-testid="bifrost-google-mode-pick"
                  value={effectiveGoogleMode}
                  disabled={!canWrite}
                  onChange={(event) => {
                    const nextMode = event.target.value as GoogleBackendMode;
                    setDraftGoogleMode(nextMode);
                    saveConfigMutation.mutate(nextMode);
                  }}
                  className="hugo-focus-ring border px-2.5 py-2 text-sm"
                  style={{
                    backgroundColor: 'var(--hugo-surface-panel)',
                    borderColor: 'var(--hugo-fill-border-strong)',
                    borderRadius: 'var(--hugo-radius-sm)',
                    color: 'var(--hugo-ink-primary)',
                  }}
                >
                  <option value="google_vertex">google_vertex (Vertex AI / ADC)</option>
                  <option value="google_ai_studio">google_ai_studio (AI Studio API key)</option>
                </select>
              </label>
            </CardContent>
          </Card>

          {/* Provider Pools */}
          <Card>
            <CardHeader className="flex flex-wrap flex-row items-center justify-between gap-2">
              <div>
                <CardTitle>Platform-Managed Provider Pools</CardTitle>
                <CardDescription>
                  Fingerprints and rotation metadata only; plaintext API keys are never returned or
                  displayed.
                </CardDescription>
              </div>
              <Input
                aria-label="Filter Bifrost providers"
                data-testid="bifrost-provider-filter"
                placeholder="Filter by provider or health"
                value={providerFilter}
                onChange={(event) => setProviderFilter(event.target.value)}
              />
            </CardHeader>
            <CardContent className="space-y-3">
              {filteredProviders.map((prov) => {
                const pid = prov.provider_id ?? prov.provider ?? 'provider';
                const probe = probeResults[pid];
                return (
                  <div
                    key={pid}
                    data-testid={`bifrost-provider-row-${pid}`}
                    className="space-y-2 border p-3"
                    style={{
                      borderColor: 'var(--hugo-fill-border)',
                      borderRadius: 'var(--hugo-radius-sm)',
                    }}
                  >
                    <div className="flex flex-wrap items-center justify-between gap-2">
                      <div>
                        <div className="text-sm font-semibold">{prov.provider ?? pid}</div>
                        <div className="text-xs" style={{ color: 'var(--hugo-ink-secondary)' }}>
                          Source: {prov.credential_source ?? 'platform_managed'} · Fingerprint:{' '}
                          <span className="font-mono">{prov.fingerprint ?? 'masked'}</span> ·
                          Rotated: {prov.rotated_at ?? '—'}
                        </div>
                      </div>
                      <StatusPill
                        tone={prov.health === 'ok' ? 'ok' : 'warn'}
                        label={prov.health ?? 'unknown'}
                      />
                    </div>

                    {probe && (
                      <div
                        data-testid={`bifrost-probe-${pid}`}
                        className="flex items-center gap-2 text-xs"
                      >
                        <StatusPill
                          tone={probe.ok ? 'ok' : 'error'}
                          label={probe.ok ? 'Probe healthy' : 'Probe failed'}
                        />
                        <span>{(probe.messages ?? []).join(' · ')}</span>
                      </div>
                    )}

                    <div className="flex flex-wrap items-center gap-2">
                      <Button
                        size="sm"
                        variant="outline"
                        data-testid="bifrost-provider-test"
                        disabled={testProviderMutation.isPending}
                        onClick={() => testProviderMutation.mutate(pid)}
                      >
                        Test provider
                      </Button>
                      <PermissionGate require={{ obj: 'platform_bifrost', act: 'write' }}>
                        <Button
                          size="sm"
                          variant="primary"
                          data-testid="bifrost-provider-secret-rotate"
                          onClick={() => {
                            setRotatingProviderId(rotatingProviderId === pid ? null : pid);
                            setProviderSecretInput('');
                          }}
                        >
                          Rotate key
                        </Button>
                      </PermissionGate>
                    </div>

                    {rotatingProviderId === pid && canWrite && (
                      <form
                        data-testid="bifrost-provider-rotate-form"
                        className="flex flex-wrap items-end gap-2 border-t pt-2"
                        style={{ borderColor: 'var(--hugo-fill-border)' }}
                        onSubmit={(event) => {
                          event.preventDefault();
                          if (!providerSecretInput) {
                            return;
                          }
                          const payload = providerSecretInput;
                          setProviderSecretInput('');
                          rotateProviderMutation.mutate({ providerId: pid, secretValue: payload });
                        }}
                      >
                        <label className="flex min-w-[240px] flex-1 flex-col gap-1 text-sm">
                          <span className="font-medium">
                            New provider API key (write-only, masked)
                          </span>
                          <Input
                            type="password"
                            autoComplete="new-password"
                            data-testid="bifrost-provider-secret-input"
                            value={providerSecretInput}
                            onChange={(event) => setProviderSecretInput(event.target.value)}
                          />
                        </label>
                        <Button
                          type="submit"
                          size="sm"
                          variant="primary"
                          data-testid="bifrost-provider-secret-submit"
                          disabled={rotateProviderMutation.isPending}
                        >
                          Apply key rotation
                        </Button>
                      </form>
                    )}
                  </div>
                );
              })}
            </CardContent>
          </Card>

          {/* Bifrost Routing / Fallback Config */}
          <Card>
            <CardHeader>
              <CardTitle>Bifrost Routing &amp; Fallback Config</CardTitle>
              <CardDescription>Revision: {cfg?.revision ?? '—'}</CardDescription>
            </CardHeader>
            <CardContent className="space-y-3">
              <label className="flex flex-col gap-1 text-sm">
                <span className="font-medium">Router configuration</span>
                <textarea
                  rows={6}
                  data-testid="bifrost-config-textarea"
                  disabled={!canWrite}
                  value={effectiveConfigText}
                  onChange={(event) => setDraftConfigText(event.target.value)}
                  className="hugo-focus-ring border p-2.5 font-mono text-xs"
                  style={{
                    backgroundColor: 'var(--hugo-surface-panel)',
                    borderColor: 'var(--hugo-fill-border-strong)',
                    borderRadius: 'var(--hugo-radius-sm)',
                    color: 'var(--hugo-ink-primary)',
                  }}
                />
              </label>

              {validationResult && (
                <div
                  data-testid="bifrost-validation-result"
                  className="flex flex-wrap items-center gap-2 text-xs"
                >
                  <StatusPill
                    tone={validationResult.ok ? 'ok' : 'error'}
                    label={validationResult.ok ? 'Config valid' : 'Config invalid'}
                  />
                  <span>{(validationResult.messages ?? []).join(' · ')}</span>
                </div>
              )}

              <PermissionGate require={{ obj: 'platform_bifrost', act: 'write' }}>
                <div className="flex flex-wrap items-center gap-2">
                  <Button
                    size="sm"
                    variant="outline"
                    data-testid="bifrost-config-validate"
                    disabled={validateMutation.isPending}
                    onClick={() => validateMutation.mutate()}
                  >
                    Validate config
                  </Button>
                  <Button
                    size="sm"
                    variant="primary"
                    data-testid="bifrost-config-save"
                    disabled={saveConfigMutation.isPending}
                    onClick={() => saveConfigMutation.mutate(undefined)}
                  >
                    Save config
                  </Button>
                </div>
              </PermissionGate>
            </CardContent>
          </Card>
        </div>
      </ScreenState>
    </section>
  );
}
