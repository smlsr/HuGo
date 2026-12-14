import { useEffect, useMemo, useState } from 'react';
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
import {
  OVAL_INPUT_STYLE,
  PILL_PADDING_STYLE,
  RevealableIdLabel,
} from '../byok/RevealableIdLabel';

type PlatformBifrostConfig = components['schemas']['PlatformBifrostConfig'];
type PlatformBifrostModelList = components['schemas']['PlatformBifrostModelList'];
type PlatformBifrostProvider = components['schemas']['PlatformBifrostProvider'];
type PlatformConfigValidationResult = components['schemas']['PlatformConfigValidationResult'];

type GoogleBackendMode = 'google_vertex' | 'google_ai_studio';

const BIFROST_CONFIG_KEY = ['platform', 'bifrost', 'config'] as const;
const BIFROST_PROVIDERS_KEY = ['platform', 'bifrost', 'providers'] as const;
const BIFROST_MODELS_KEY = ['platform', 'bifrost', 'models'] as const;
const BIFROST_STATUS_KEY = ['platform', 'bifrost', 'status'] as const;
const BIFROST_OVERVIEW_KEY = ['platform', 'bifrost', 'overview'] as const;

function providerDisplayName(raw: string): string {
  switch (raw.trim().toLowerCase()) {
    case 'openai':
      return 'OpenAI';
    case 'anthropic':
      return 'Anthropic';
    case 'google':
    case 'vertex':
    case 'gemini':
      return 'Google Gemini';
    case 'xai':
      return 'xAI (Grok)';
    case 'hugo':
      return 'HuGo Inference';
    case 'compat':
      return 'OpenAI-Compatible';
    default:
      return raw;
  }
}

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

function isGoogleProvider(prov: PlatformBifrostProvider): boolean {
  const token = `${prov.provider_id ?? ''} ${prov.provider ?? ''}`.toLowerCase();
  return token.includes('google') || token.includes('gemini') || token.includes('vertex');
}

/**
 * S58 — Platform Admin Models & Keys (`/admin/platform/models`, `CR-034`).
 *
 * Dedicated surface for managing platform-owned upstream LLM provider keys,
 * switching the Google Gemini backend mode (`google_vertex` vs `google_ai_studio`),
 * probing upstream provider credentials, and viewing the upstream Model Catalog.
 * Router model enablement and routing/fallback YAML live separately on Bifrost Manager (`S43`).
 */
export function PlatformModelsKeysPage() {
  const api = useApiClient();
  const perms = usePermissions();
  const online = useOnlineStatus();
  const queryClient = useQueryClient();

  const permissionsLoaded = perms.permissionsLoaded;
  const canRead = permissionsLoaded && perms.hasPermission('platform_bifrost', 'read');
  const canWrite = permissionsLoaded && perms.hasPermission('platform_bifrost', 'write');

  const [providerFilter, setProviderFilter] = useState('');
  const [catalogSearch, setCatalogSearch] = useState('');
  const [draftGoogleMode, setDraftGoogleMode] = useState<GoogleBackendMode | null>(null);
  const [rotatingProviderId, setRotatingProviderId] = useState<string | null>(null);
  // Write-only masked provider API key; wiped immediately on submit/close/filter/offline/unmount.
  const [providerSecretInput, setProviderSecretInput] = useState('');
  const [probeResults, setProbeResults] = useState<
    Record<string, PlatformConfigValidationResult>
  >({});
  const [banner, setBanner] = useState<{ tone: StatusTone; text: string } | null>(null);

  useEffect(() => {
    return () => {
      setProviderSecretInput('');
    };
  }, []);

  const configQuery = useQuery({
    queryKey: BIFROST_CONFIG_KEY,
    enabled: canRead && online,
    queryFn: async (): Promise<PlatformBifrostConfig> => {
      const { data, error, response } = await api.GET('/api/v1/platform/bifrost/config');
      if (error || !response.ok || !data) {
        throw new Error(extractError(error, 'Unable to load platform provider config.'));
      }
      return data;
    },
  });

  const providersQuery = useQuery({
    queryKey: BIFROST_PROVIDERS_KEY,
    enabled: canRead && online,
    queryFn: async (): Promise<PlatformBifrostProvider[]> => {
      const { data, error, response } = await api.GET('/api/v1/platform/bifrost/providers');
      if (error || !response.ok || !data) {
        throw new Error(extractError(error, 'Unable to load upstream provider pools.'));
      }
      return data.items ?? [];
    },
  });

  const modelsQuery = useQuery({
    queryKey: BIFROST_MODELS_KEY,
    enabled: canRead && online,
    retry: false,
    queryFn: async (): Promise<PlatformBifrostModelList | null> => {
      try {
        const { data, response } = await api.GET('/api/v1/platform/bifrost/models');
        if (!response.ok || !data || !Array.isArray(data.items)) {
          return null;
        }
        return data;
      } catch {
        return null;
      }
    },
  });

  const cfg = canRead ? configQuery.data : undefined;
  const providers = useMemo(
    () => (canRead ? (providersQuery.data ?? []) : []),
    [canRead, providersQuery.data],
  );
  const models = useMemo(
    () => (canRead && Array.isArray(modelsQuery.data?.items) ? modelsQuery.data.items : []),
    [canRead, modelsQuery.data],
  );

  const persistedGoogleMode: GoogleBackendMode =
    cfg?.google_backend_mode === 'google_ai_studio' ? 'google_ai_studio' : 'google_vertex';
  const effectiveGoogleMode: GoogleBackendMode = draftGoogleMode ?? persistedGoogleMode;

  const saveGoogleModeMutation = useMutation({
    mutationFn: async (
      nextMode: GoogleBackendMode,
    ): Promise<{ requestedMode: GoogleBackendMode; saved: PlatformBifrostConfig }> => {
      const { data, error, response } = await api.PUT('/api/v1/platform/bifrost/config', {
        body: {
          revision: cfg?.revision,
          config_text: cfg?.config_text ?? '',
          google_backend_mode: nextMode,
          default_vertex_project_id: cfg?.default_vertex_project_id,
          default_vertex_region: cfg?.default_vertex_region,
        },
      });
      if (error || !response.ok || !data) {
        throw new Error(extractError(error, 'Failed to update Google Gemini backend mode.'));
      }
      return { requestedMode: nextMode, saved: data };
    },
    onSuccess: ({ requestedMode, saved }) => {
      setDraftGoogleMode(null);
      const resolvedMode = saved.google_backend_mode ?? requestedMode ?? persistedGoogleMode;
      queryClient.setQueryData(BIFROST_CONFIG_KEY, {
        ...saved,
        google_backend_mode: resolvedMode,
      });
      setBanner({
        tone: 'ok',
        text: `Updated platform Google Gemini backend mode to ${googleModeLabel(resolvedMode)}.`,
      });
      void queryClient.invalidateQueries({ queryKey: BIFROST_STATUS_KEY });
      void queryClient.invalidateQueries({ queryKey: BIFROST_PROVIDERS_KEY });
      void queryClient.invalidateQueries({ queryKey: BIFROST_OVERVIEW_KEY });
    },
    onError: (err) => {
      setDraftGoogleMode(null);
      setBanner({
        tone: 'error',
        text: extractError(err, 'Failed to update Google Gemini backend mode.'),
      });
    },
  });

  const rotateProviderMutation = useMutation({
    mutationFn: async (input: {
      providerId: string;
      secretValue: string;
    }): Promise<PlatformBifrostProvider> => {
      const { data, error, response } = await api.PUT(
        '/api/v1/platform/bifrost/providers/{providerId}/secret',
        {
          params: { path: { providerId: input.providerId } },
          body: {
            google_backend_mode: persistedGoogleMode,
            secret_value: input.secretValue,
          },
        },
      );
      if (error || !response.ok || !data) {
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
      void queryClient.invalidateQueries({ queryKey: BIFROST_CONFIG_KEY });
      void queryClient.invalidateQueries({ queryKey: BIFROST_STATUS_KEY });
      void queryClient.invalidateQueries({ queryKey: BIFROST_PROVIDERS_KEY });
      void queryClient.invalidateQueries({ queryKey: BIFROST_OVERVIEW_KEY });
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
      const { data, error, response } = await api.POST(
        '/api/v1/platform/bifrost/providers/{providerId}/test',
        {
          params: { path: { providerId } },
        },
      );
      if (error || !response.ok || !data) {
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
    if (!q) return providers;
    return providers.filter(
      (p) =>
        (p.provider ?? '').toLowerCase().includes(q) ||
        (p.provider_id ?? '').toLowerCase().includes(q) ||
        (p.health ?? '').toLowerCase().includes(q) ||
        (p.credential_source ?? '').toLowerCase().includes(q),
    );
  }, [providers, providerFilter]);

  const filteredModels = useMemo(() => {
    const q = catalogSearch.trim().toLowerCase();
    if (!q) return models;
    return models.filter(
      (m) =>
        m.model_id.toLowerCase().includes(q) ||
        m.display_name.toLowerCase().includes(q) ||
        m.provider.toLowerCase().includes(q) ||
        (m.upstream_model ?? '').toLowerCase().includes(q),
    );
  }, [models, catalogSearch]);

  // Wipe provider secret input whenever rotation form closes, is filtered out, switches to Vertex ADC, or goes offline.
  useEffect(() => {
    if (!rotatingProviderId || !canWrite || !online) {
      setProviderSecretInput('');
      if (!canWrite || !online) {
        setRotatingProviderId(null);
      }
      return;
    }
    const matchingProvider = filteredProviders.find(
      (p) => (p.provider_id ?? p.provider ?? 'provider') === rotatingProviderId,
    );
    const blockedByVertexAdc =
      matchingProvider !== undefined &&
      persistedGoogleMode === 'google_vertex' &&
      isGoogleProvider(matchingProvider);
    if (!matchingProvider || blockedByVertexAdc) {
      setProviderSecretInput('');
      setRotatingProviderId(null);
    }
  }, [rotatingProviderId, filteredProviders, persistedGoogleMode, canWrite, online]);

  const lifecycle: ScreenLifecycleState = useMemo(() => {
    if (!permissionsLoaded) return 'loading';
    if (!canRead) return 'error';
    if (!online) return 'offline';
    if (configQuery.isLoading || providersQuery.isLoading) return 'loading';
    if (configQuery.isError || providersQuery.isError) return 'error';
    if (providers.length === 0 && models.length === 0) return 'empty';
    return 'ready';
  }, [
    permissionsLoaded,
    canRead,
    online,
    configQuery.isLoading,
    providersQuery.isLoading,
    configQuery.isError,
    providersQuery.isError,
    providers.length,
    models.length,
  ]);

  if (!permissionsLoaded) {
    return (
      <section data-testid="screen-platform-models" className="space-y-4">
        <ScreenState state="loading" />
      </section>
    );
  }

  if (!canRead) {
    return (
      <section data-testid="screen-platform-models" className="space-y-4">
        <div data-testid="shell-forbidden">
          <ScreenState
            state="error"
            errorMessage="Forbidden: platform_bifrost:read capability is required."
          />
        </div>
      </section>
    );
  }

  return (
    <section data-testid="screen-platform-models" className="space-y-4">
      <header className="flex flex-wrap items-start justify-between gap-3">
        <div>
          <h1 className="m-0 text-xl font-semibold">Models &amp; Keys</h1>
          <p className="m-0 mt-1 text-sm" style={{ color: 'var(--hugo-ink-secondary)' }}>
            Manage platform-owned upstream LLM provider API keys, Google Gemini backend mode
            (Vertex AI vs AI Studio), and the upstream Model Catalog. Enable or disable router
            models on Bifrost Manager.
          </p>
        </div>
        <StatusPill
          data-testid="models-google-mode-pill"
          tone="info"
          label={googleModeLabel(effectiveGoogleMode)}
          className="whitespace-nowrap shrink-0"
          style={PILL_PADDING_STYLE}
        />
      </header>

      <div
        data-testid="models-boundary-banner"
        className="rounded-lg border px-3.5 py-2.5 text-xs"
        style={{
          borderColor: 'var(--hugo-fill-border)',
          backgroundColor: 'var(--hugo-surface-panel)',
        }}
      >
        <strong>Platform Upstream Credentials (Tier 1 &mdash; HuGo Inference Only):</strong> These
        keys are strictly owned by the platform for Cloud Bifrost inference. Organization BYOK
        and Personal BYOK keys are managed separately inside each workspace and never enter Cloud
        Bifrost.
      </div>

      {banner && (
        <div
          role={banner.tone === 'error' ? 'alert' : 'status'}
          data-testid="models-action-banner"
          className="flex items-center gap-2 border px-3 py-2 text-sm"
          style={{
            borderColor: 'var(--hugo-fill-border)',
            backgroundColor: 'var(--hugo-surface-panel)',
            borderRadius: 'var(--hugo-radius-sm)',
          }}
        >
          <StatusPill
            tone={banner.tone}
            label={banner.tone === 'ok' ? 'OK' : 'Error'}
            className="whitespace-nowrap shrink-0"
            style={PILL_PADDING_STYLE}
          />
          <span>{banner.text}</span>
        </div>
      )}

      <ScreenState
        state={lifecycle}
        emptyTitle="No upstream providers or models registered"
        emptyDescription="Configure upstream LLM provider pools to serve models through HuGo Inference."
        errorMessage={extractError(
          configQuery.error ?? providersQuery.error,
          'Unable to load Models & Keys.',
        )}
        onRetry={() => {
          void configQuery.refetch();
          void providersQuery.refetch();
          void modelsQuery.refetch();
        }}
        retryTestId="models-retry"
      >
        <div className="space-y-4">
          {/* Google Gemini Backend Mode */}
          <Card data-testid="models-google-mode-card">
            <CardHeader>
              <CardTitle>Platform Gemini Backend Mode</CardTitle>
              <CardDescription>
                Choose whether Google Gemini requests authenticate via Vertex AI Workload Identity
                (ADC, no static API key) or an AI Studio API key.
              </CardDescription>
            </CardHeader>
            <CardContent className="flex flex-wrap items-end gap-3">
              <label className="flex flex-col gap-1 text-sm">
                <span className="font-medium">Google backend mode</span>
                <select
                  aria-label="Platform Gemini backend mode"
                  data-testid="models-google-mode-pick"
                  value={effectiveGoogleMode}
                  disabled={!online || !canWrite || saveGoogleModeMutation.isPending}
                  onChange={(event) => {
                    const nextMode = event.target.value as GoogleBackendMode;
                    setDraftGoogleMode(nextMode);
                    saveGoogleModeMutation.mutate(nextMode);
                  }}
                  className="hugo-focus-ring border px-3.5 py-2 text-sm"
                  style={{
                    ...OVAL_INPUT_STYLE,
                    backgroundColor: 'var(--hugo-surface-panel)',
                    borderColor: 'var(--hugo-fill-border-strong)',
                    color: 'var(--hugo-ink-primary)',
                  }}
                >
                  <option value="google_vertex">google_vertex (Vertex AI / ADC)</option>
                  <option value="google_ai_studio">google_ai_studio (AI Studio API key)</option>
                </select>
              </label>
            </CardContent>
          </Card>

          {/* Platform-Managed Upstream Provider Pools */}
          <Card data-testid="models-providers-card">
            <CardHeader className="flex flex-wrap flex-row items-center justify-between gap-2">
              <div>
                <CardTitle>Platform-Managed Upstream Provider Keys</CardTitle>
                <CardDescription>
                  Fingerprints and rotation metadata only; plaintext API keys are write-only and
                  never returned or displayed.
                </CardDescription>
              </div>
              <Input
                aria-label="Filter upstream providers"
                data-testid="models-provider-filter"
                placeholder="Filter by provider or health"
                value={providerFilter}
                onChange={(event) => setProviderFilter(event.target.value)}
                style={OVAL_INPUT_STYLE}
              />
            </CardHeader>
            <CardContent className="space-y-3">
              {filteredProviders.map((prov) => {
                const pid = prov.provider_id ?? prov.provider ?? 'provider';
                const probe = probeResults[pid];
                const usesVertexAdc =
                  persistedGoogleMode === 'google_vertex' && isGoogleProvider(prov);
                return (
                  <div
                    key={pid}
                    data-testid={`models-provider-row-${pid}`}
                    className="space-y-2 border p-3"
                    style={{
                      borderColor: 'var(--hugo-fill-border)',
                      borderRadius: 'var(--hugo-radius-sm)',
                    }}
                  >
                    <div className="flex flex-wrap items-center justify-between gap-2">
                      <div>
                        <div className="text-sm font-semibold">
                          <RevealableIdLabel
                            label={providerDisplayName(prov.provider ?? pid)}
                            id={pid}
                            testId={`models-provider-label-${pid}`}
                          />
                        </div>
                        <div className="text-xs" style={{ color: 'var(--hugo-ink-secondary)' }}>
                          Source: {prov.credential_source ?? 'platform_managed'} · Fingerprint:{' '}
                          <span className="font-mono">{prov.fingerprint ?? 'masked'}</span> ·
                          Rotated: {prov.rotated_at ?? '—'}
                        </div>
                      </div>
                      <StatusPill
                        tone={prov.health === 'ok' ? 'ok' : 'warn'}
                        label={prov.health ?? 'unknown'}
                        className="whitespace-nowrap shrink-0"
                        style={PILL_PADDING_STYLE}
                      />
                    </div>

                    {probe && (
                      <div
                        data-testid={`models-probe-${pid}`}
                        className="flex items-center gap-2 text-xs"
                      >
                        <StatusPill
                          tone={probe.ok ? 'ok' : 'error'}
                          label={probe.ok ? 'Probe healthy' : 'Probe failed'}
                          className="whitespace-nowrap shrink-0"
                          style={PILL_PADDING_STYLE}
                        />
                        <span>{(probe.messages ?? []).join(' · ')}</span>
                      </div>
                    )}

                    <div className="flex flex-wrap items-center gap-2">
                      <Button
                        size="sm"
                        variant="outline"
                        data-testid="models-provider-test"
                        disabled={!online || testProviderMutation.isPending}
                        onClick={() => testProviderMutation.mutate(pid)}
                      >
                        Test provider
                      </Button>
                      <PermissionGate require={{ obj: 'platform_bifrost', act: 'write' }}>
                        {usesVertexAdc ? (
                          <StatusPill
                            data-testid={`models-provider-adc-${pid}`}
                            tone="info"
                            label="Uses Vertex AI ADC (no API key)"
                            className="whitespace-nowrap shrink-0"
                            style={PILL_PADDING_STYLE}
                          />
                        ) : (
                          <Button
                            size="sm"
                            variant="primary"
                            data-testid="models-provider-secret-rotate"
                            disabled={!online}
                            onClick={() => {
                              setProviderSecretInput('');
                              setRotatingProviderId(rotatingProviderId === pid ? null : pid);
                            }}
                          >
                            Rotate key
                          </Button>
                        )}
                      </PermissionGate>
                    </div>

                    {rotatingProviderId === pid && !usesVertexAdc && canWrite && online && (
                      <form
                        data-testid="models-provider-rotate-form"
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
                            data-testid="models-provider-secret-input"
                            value={providerSecretInput}
                            onChange={(event) => setProviderSecretInput(event.target.value)}
                          />
                        </label>
                        <Button
                          type="submit"
                          size="sm"
                          variant="primary"
                          data-testid="models-provider-secret-submit"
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

          {/* Upstream Model Catalog */}
          <Card data-testid="models-catalog-card">
            <CardHeader className="flex flex-wrap flex-row items-center justify-between gap-2">
              <div>
                <CardTitle>Upstream Model Catalog ({models.length})</CardTitle>
                <CardDescription>
                  Complete catalog of upstream models registered with HuGo Cloud Inference and
                  their live Cloud Bifrost Router availability. Toggle enabled models in Bifrost
                  Manager.
                </CardDescription>
              </div>
              <Input
                aria-label="Filter upstream model catalog"
                data-testid="models-catalog-search"
                placeholder="Search models or providers…"
                value={catalogSearch}
                onChange={(event) => setCatalogSearch(event.target.value)}
                style={OVAL_INPUT_STYLE}
              />
            </CardHeader>
            <CardContent>
              {filteredModels.length === 0 ? (
                <p className="m-0 text-xs" style={{ color: 'var(--hugo-ink-secondary)' }}>
                  No upstream models match the current filter.
                </p>
              ) : (
                <div className="overflow-x-auto">
                  <table className="w-full border-collapse text-left text-sm">
                    <thead>
                      <tr
                        className="border-b text-xs uppercase tracking-wide"
                        style={{
                          borderColor: 'var(--hugo-fill-border)',
                          color: 'var(--hugo-ink-muted)',
                        }}
                      >
                        <th className="py-2 pr-4">Model</th>
                        <th className="py-2 pr-4">Provider</th>
                        <th className="py-2 pr-4">Upstream ID</th>
                        <th className="py-2 pr-4">Capabilities</th>
                        <th className="py-2 text-right">Bifrost Status</th>
                      </tr>
                    </thead>
                    <tbody>
                      {filteredModels.map((m) => (
                        <tr
                          key={m.model_id}
                          data-testid={`models-catalog-row-${m.model_id}`}
                          className="border-b"
                          style={{ borderColor: 'var(--hugo-fill-border)' }}
                        >
                          <td className="py-2.5 pr-4 font-medium">
                            <RevealableIdLabel
                              label={m.display_name}
                              id={m.model_id}
                              testId={`models-catalog-label-${m.model_id}`}
                            />
                          </td>
                          <td className="py-2.5 pr-4 text-xs">
                            {providerDisplayName(m.provider)}
                          </td>
                          <td
                            className="py-2.5 pr-4 font-mono text-xs"
                            style={{ color: 'var(--hugo-ink-secondary)' }}
                          >
                            {m.upstream_model ?? m.model_id}
                          </td>
                          <td className="py-2.5 pr-4 text-xs">
                            <span style={{ color: 'var(--hugo-ink-secondary)' }}>
                              {typeof m.context_window === 'number' && m.context_window > 0
                                ? `${Math.round(m.context_window / 1000)}k ctx`
                                : 'standard ctx'}
                              {m.supports_tools ? ' · tools' : ''}
                              {m.supports_vision ? ' · vision' : ''}
                            </span>
                          </td>
                          <td className="py-2.5 text-right">
                            <StatusPill
                              tone={m.enabled_in_router ? 'ok' : 'idle'}
                              label={m.enabled_in_router ? 'Enabled in Bifrost' : 'Disabled in Bifrost'}
                              className="whitespace-nowrap shrink-0"
                              style={PILL_PADDING_STYLE}
                            />
                          </td>
                        </tr>
                      ))}
                    </tbody>
                  </table>
                </div>
              )}
            </CardContent>
          </Card>
        </div>
      </ScreenState>
    </section>
  );
}
