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
import { OVAL_INPUT_STYLE, PILL_PADDING_STYLE, RevealableIdLabel } from '../byok/RevealableIdLabel';

type PlatformBifrostConfig = components['schemas']['PlatformBifrostConfig'];
type PlatformBifrostOverview = components['schemas']['PlatformBifrostOverview'];
type PlatformBifrostProvider = components['schemas']['PlatformBifrostProvider'];
type PlatformBifrostStatus = components['schemas']['PlatformBifrostStatus'];
type PlatformConfigValidationResult = components['schemas']['PlatformConfigValidationResult'];

type GoogleBackendMode = 'google_vertex' | 'google_ai_studio';

type SaveConfigAction =
  | { kind: 'mode'; mode: GoogleBackendMode }
  | { kind: 'config' };

const BIFROST_STATUS_KEY = ['platform', 'bifrost', 'status'] as const;
const BIFROST_CONFIG_KEY = ['platform', 'bifrost', 'config'] as const;
const BIFROST_PROVIDERS_KEY = ['platform', 'bifrost', 'providers'] as const;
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

function isEmptyBifrostState(
  status: PlatformBifrostStatus | undefined,
  cfg: PlatformBifrostConfig | undefined,
  providers: readonly PlatformBifrostProvider[],
): boolean {
  const statusEmpty =
    !status ||
    (!status.service &&
      !status.health &&
      (status.active_provider_pools ?? []).length === 0 &&
      !status.google_backend_mode &&
      !status.reload_mode);
  const cfgRec = cfg as Record<string, unknown> | undefined;
  const configEmpty =
    !cfg ||
    (cfgRec !== undefined && (cfgRec.audit_id === null || cfgRec.version === 0)) ||
    (!cfg.revision && !(cfg.config_text && cfg.config_text.trim()) && !cfg.google_backend_mode);
  return configEmpty && statusEmpty && providers.length === 0;
}

export function PlatformBifrostPage() {
  const api = useApiClient();
  const perms = usePermissions();
  const online = useOnlineStatus();
  const queryClient = useQueryClient();

  const permissionsLoaded = perms.permissionsLoaded;
  const canRead = permissionsLoaded && perms.hasPermission('platform_bifrost', 'read');
  const canWrite = permissionsLoaded && perms.hasPermission('platform_bifrost', 'write');
  const canAdmin = permissionsLoaded && perms.hasPermission('platform_bifrost', 'admin');

  const [providerFilter, setProviderFilter] = useState('');
  const [draftGoogleMode, setDraftGoogleMode] = useState<GoogleBackendMode | null>(null);
  const [draftConfigText, setDraftConfigText] = useState<string | null>(null);
  const [rotatingProviderId, setRotatingProviderId] = useState<string | null>(null);
  // Write-only masked provider API key; wiped immediately on submit/close/filter/offline/unmount.
  const [providerSecretInput, setProviderSecretInput] = useState('');
  const [validationResult, setValidationResult] = useState<PlatformConfigValidationResult | null>(
    null,
  );
  const [probeResults, setProbeResults] = useState<
    Record<string, PlatformConfigValidationResult>
  >({});
  const [banner, setBanner] = useState<{ tone: StatusTone; text: string } | null>(null);

  useEffect(() => {
    return () => {
      setProviderSecretInput('');
    };
  }, []);

  const statusQuery = useQuery({
    queryKey: BIFROST_STATUS_KEY,
    enabled: canRead && online,
    queryFn: async (): Promise<PlatformBifrostStatus> => {
      const { data, error, response } = await api.GET('/api/v1/platform/bifrost/status');
      if (error || !response.ok || !data) {
        throw new Error(extractError(error, 'Unable to load Bifrost status.'));
      }
      return data;
    },
  });

  const configQuery = useQuery({
    queryKey: BIFROST_CONFIG_KEY,
    enabled: canRead && online,
    queryFn: async (): Promise<PlatformBifrostConfig> => {
      const { data, error, response } = await api.GET('/api/v1/platform/bifrost/config');
      if (error || !response.ok || !data) {
        throw new Error(extractError(error, 'Unable to load Bifrost config.'));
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
        throw new Error(extractError(error, 'Unable to load Bifrost provider pools.'));
      }
      return data.items ?? [];
    },
  });

  const overviewQuery = useQuery({
    queryKey: BIFROST_OVERVIEW_KEY,
    enabled: canRead && online,
    retry: false,
    queryFn: async (): Promise<PlatformBifrostOverview | null> => {
      try {
        const { data, response } = await api.GET('/api/v1/platform/bifrost/overview');
        if (
          !response.ok ||
          !data ||
          !Array.isArray(data.offered_models) ||
          !data.metering ||
          typeof data.metering.total_requests !== 'number'
        ) {
          return null;
        }
        return data;
      } catch {
        return null;
      }
    },
  });

  const status = canRead ? statusQuery.data : undefined;
  const cfg = canRead ? configQuery.data : undefined;
  const overview = canRead ? (overviewQuery.data ?? null) : null;
  const providers = useMemo(() => (canRead ? (providersQuery.data ?? []) : []), [canRead, providersQuery.data]);

  const persistedGoogleMode: GoogleBackendMode =
    cfg?.google_backend_mode === 'google_ai_studio' ? 'google_ai_studio' : 'google_vertex';
  const effectiveGoogleMode: GoogleBackendMode = draftGoogleMode ?? persistedGoogleMode;
  const effectiveConfigText = draftConfigText ?? cfg?.config_text ?? '';

  const buildConfigBody = (action: SaveConfigAction): PlatformBifrostConfig => {
    if (action.kind === 'mode') {
      // Switching Gemini backend mode preserves the last persisted config_text rather than
      // accidentally committing unsaved edits from the config textarea.
      return {
        revision: cfg?.revision,
        config_text: cfg?.config_text ?? '',
        google_backend_mode: action.mode,
        default_vertex_project_id: cfg?.default_vertex_project_id,
        default_vertex_region: cfg?.default_vertex_region,
      };
    }
    return {
      revision: cfg?.revision,
      config_text: effectiveConfigText,
      google_backend_mode: effectiveGoogleMode,
      default_vertex_project_id: cfg?.default_vertex_project_id,
      default_vertex_region: cfg?.default_vertex_region,
    };
  };

  const validateMutation = useMutation({
    mutationFn: async (): Promise<PlatformConfigValidationResult> => {
      const { data, error, response } = await api.POST('/api/v1/platform/bifrost/validate', {
        body: buildConfigBody({ kind: 'config' }),
      });
      if (error || !response.ok || !data) {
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
    mutationFn: async (
      action: SaveConfigAction,
    ): Promise<{
      action: SaveConfigAction;
      requestedMode: string | undefined;
      saved: PlatformBifrostConfig;
    }> => {
      const payload = buildConfigBody(action);
      const { data, error, response } = await api.PUT('/api/v1/platform/bifrost/config', {
        body: payload,
      });
      if (error || !response.ok || !data) {
        throw new Error(extractError(error, 'Failed to save Bifrost config.'));
      }
      return { action, requestedMode: payload.google_backend_mode, saved: data };
    },
    onSuccess: ({ action, requestedMode, saved }) => {
      setDraftGoogleMode(null);
      if (action.kind === 'config') {
        setDraftConfigText(null);
      }
      const resolvedMode = saved.google_backend_mode ?? requestedMode ?? persistedGoogleMode;
      queryClient.setQueryData(BIFROST_CONFIG_KEY, {
        ...saved,
        google_backend_mode: resolvedMode,
      });
      setBanner({
        tone: 'ok',
        text: `Saved Bifrost config (${googleModeLabel(resolvedMode)}, rev ${saved.revision ?? 'new'}).`,
      });
      void queryClient.invalidateQueries({ queryKey: BIFROST_STATUS_KEY });
      void queryClient.invalidateQueries({ queryKey: BIFROST_PROVIDERS_KEY });
      void queryClient.invalidateQueries({ queryKey: BIFROST_OVERVIEW_KEY });
    },
    onError: (err) => {
      // Revert optimistic mode draft back to persisted server state on failure.
      setDraftGoogleMode(null);
      setBanner({ tone: 'error', text: extractError(err, 'Failed to save Bifrost config.') });
    },
  });

  const reloadMutation = useMutation({
    mutationFn: async (): Promise<PlatformBifrostStatus> => {
      const { data, error, response } = await api.POST('/api/v1/platform/bifrost/reload');
      if (error || !response.ok || !data) {
        throw new Error(extractError(error, 'Failed to reload Bifrost.'));
      }
      return data;
    },
    onSuccess: (next) => {
      queryClient.setQueryData(BIFROST_STATUS_KEY, next);
      void queryClient.invalidateQueries({ queryKey: BIFROST_OVERVIEW_KEY });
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
      const { data, error, response } = await api.POST('/api/v1/platform/bifrost/restart');
      if (error || !response.ok || !data) {
        throw new Error(extractError(error, 'Failed to restart Bifrost.'));
      }
      return data;
    },
    onSuccess: (next) => {
      queryClient.setQueryData(BIFROST_STATUS_KEY, next);
      void queryClient.invalidateQueries({ queryKey: BIFROST_OVERVIEW_KEY });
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
    if (!permissionsLoaded) {
      return 'loading';
    }
    if (!canRead) {
      return 'error';
    }
    if (!online) {
      return 'offline';
    }
    if (statusQuery.isLoading || configQuery.isLoading || providersQuery.isLoading) {
      return 'loading';
    }
    if (statusQuery.isError || configQuery.isError || providersQuery.isError) {
      return 'error';
    }
    if (isEmptyBifrostState(status, cfg, providers)) {
      return 'empty';
    }
    return 'ready';
  }, [
    permissionsLoaded,
    canRead,
    online,
    statusQuery.isLoading,
    configQuery.isLoading,
    providersQuery.isLoading,
    statusQuery.isError,
    configQuery.isError,
    providersQuery.isError,
    status,
    cfg,
    providers,
  ]);

  if (!permissionsLoaded) {
    return (
      <section data-testid="screen-platform-bifrost" className="space-y-4">
        <ScreenState state="loading" />
      </section>
    );
  }

  if (!canRead) {
    return (
      <section data-testid="screen-platform-bifrost" className="space-y-4">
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
    <section data-testid="screen-platform-bifrost" className="space-y-4">
      <header className="flex flex-wrap items-start justify-between gap-3">
        <div>
          <h1 className="m-0 text-xl font-semibold">
            HuGo Inference Service &mdash; Bifrost Router &amp; Platform Keys
          </h1>
          <p className="m-0 mt-1 text-sm" style={{ color: 'var(--hugo-ink-secondary)' }}>
            Manage the Cloud Bifrost router, platform-owned upstream provider keys, Gemini backend
            mode (Vertex AI vs AI Studio), and models offered by the HuGo Inference Service.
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

      <div
        data-testid="bifrost-boundary-banner"
        className="rounded-lg border px-3.5 py-2.5 text-xs"
        style={{
          borderColor: 'var(--hugo-fill-border)',
          backgroundColor: 'var(--hugo-surface-panel)',
        }}
      >
        <strong>Strict Cloud Bifrost Boundary (Tier 1 &mdash; HuGo Inference Only):</strong>{' '}
        {overview?.boundary_policy ??
          'Cloud Bifrost exclusively executes platform-managed HuGo Inference requests using platform upstream keys. Team BYOK and Personal BYOK keys are strictly prohibited on Cloud Bifrost and execute directly from the bot runtime to the configured upstream provider.'}
      </div>

      {banner && (
        <div
          role={banner.tone === 'error' ? 'alert' : 'status'}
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
        errorMessage={extractError(
          statusQuery.error ?? configQuery.error ?? providersQuery.error,
          'Unable to load Bifrost admin.',
        )}
        onRetry={() => {
          void statusQuery.refetch();
          void configQuery.refetch();
          void providersQuery.refetch();
          void overviewQuery.refetch();
        }}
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
                <span style={PILL_PADDING_STYLE}>
                  <StatusPill
                    data-testid="bifrost-plane-pill"
                    tone="info"
                    label="Cloud Bifrost (HuGo Inference)"
                  />
                </span>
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
                  disabled={!online || !canWrite || saveConfigMutation.isPending}
                  onChange={(event) => {
                    const nextMode = event.target.value as GoogleBackendMode;
                    setDraftGoogleMode(nextMode);
                    saveConfigMutation.mutate({ kind: 'mode', mode: nextMode });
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

          {overview ? (
            <Card data-testid="bifrost-overview-card">
              <CardHeader className="flex flex-wrap flex-row items-center justify-between gap-2">
                <div>
                  <CardTitle>HuGo Inference Service Catalog &amp; 30-Day Metering</CardTitle>
                  <CardDescription>
                    Models served through Cloud Bifrost ({overview.offered_models.length} offered)
                    &middot; {overview.metering.total_requests.toLocaleString()} requests &middot;{' '}
                    {overview.metering.active_org_accounts} active orgs &middot; $
                    {(overview.metering.total_cost_micros / 1_000_000).toFixed(2)} metered
                  </CardDescription>
                </div>
                <span style={PILL_PADDING_STYLE}>
                  <StatusPill tone="ok" label={`Plane: ${overview.routing_plane}`} />
                </span>
              </CardHeader>
              <CardContent>
                {overview.offered_models.length === 0 ? (
                  <p className="m-0 text-xs" style={{ color: 'var(--hugo-ink-secondary)' }}>
                    No HuGo Inference catalog models configured yet.
                  </p>
                ) : (
                  <ul className="m-0 grid list-none gap-2 p-0 sm:grid-cols-2">
                    {overview.offered_models.map((m) => (
                      <li
                        key={m.id}
                        data-testid={`bifrost-offered-model-${m.id}`}
                        className="flex items-center justify-between gap-2 rounded-md border px-3 py-2 text-sm"
                        style={{ borderColor: 'var(--hugo-fill-border)' }}
                      >
                        <div className="flex flex-wrap items-center gap-2">
                          <RevealableIdLabel
                            label={m.display_name}
                            id={m.id}
                            testId={`bifrost-model-label-${m.id}`}
                          />
                          <span className="text-xs" style={{ color: 'var(--hugo-ink-secondary)' }}>
                            ({providerDisplayName(m.provider)})
                          </span>
                        </div>
                        <span style={PILL_PADDING_STYLE}>
                          <StatusPill tone="info" label="Cloud Bifrost" />
                        </span>
                      </li>
                    ))}
                  </ul>
                )}
              </CardContent>
            </Card>
          ) : null}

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
                    data-testid={`bifrost-provider-row-${pid}`}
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
                            testId={`bifrost-provider-label-${pid}`}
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
                        disabled={!online || testProviderMutation.isPending}
                        onClick={() => testProviderMutation.mutate(pid)}
                      >
                        Test provider
                      </Button>
                      <PermissionGate require={{ obj: 'platform_bifrost', act: 'write' }}>
                        {usesVertexAdc ? (
                          <StatusPill
                            data-testid={`bifrost-provider-adc-${pid}`}
                            tone="info"
                            label="Uses Vertex AI ADC (no API key)"
                          />
                        ) : (
                          <Button
                            size="sm"
                            variant="primary"
                            data-testid="bifrost-provider-secret-rotate"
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
                  disabled={!canWrite || !online}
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
                    disabled={!online || validateMutation.isPending}
                    onClick={() => validateMutation.mutate()}
                  >
                    Validate config
                  </Button>
                  <Button
                    size="sm"
                    variant="primary"
                    data-testid="bifrost-config-save"
                    disabled={!online || saveConfigMutation.isPending}
                    onClick={() => saveConfigMutation.mutate({ kind: 'config' })}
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
