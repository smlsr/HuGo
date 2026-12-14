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
import {
  OVAL_INPUT_STYLE,
  PILL_PADDING_STYLE,
  RevealableIdLabel,
} from '../byok/RevealableIdLabel';

type PlatformBifrostConfig = components['schemas']['PlatformBifrostConfig'];
type PlatformBifrostModel = components['schemas']['PlatformBifrostModel'];
type PlatformBifrostModelList = components['schemas']['PlatformBifrostModelList'];
type PlatformBifrostOverview = components['schemas']['PlatformBifrostOverview'];
type PlatformBifrostStatus = components['schemas']['PlatformBifrostStatus'];
type PlatformConfigValidationResult = components['schemas']['PlatformConfigValidationResult'];

const BIFROST_STATUS_KEY = ['platform', 'bifrost', 'status'] as const;
const BIFROST_CONFIG_KEY = ['platform', 'bifrost', 'config'] as const;
const BIFROST_MODELS_KEY = ['platform', 'bifrost', 'models'] as const;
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

function isEmptyBifrostState(
  status: PlatformBifrostStatus | undefined,
  cfg: PlatformBifrostConfig | undefined,
  models: readonly PlatformBifrostModel[],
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
  return configEmpty && statusEmpty && models.length === 0;
}

/**
 * S43 — Platform Admin Bifrost Manager (`/admin/platform/bifrost`, `CR-034`).
 *
 * Dedicated surface for Cloud Bifrost Router management:
 * - Router health, active pools, hot reload, and supervised restart
 * - 30-day Cloud Inference metering overview
 * - Interactive toggle list of upstream models enabled on the Cloud Bifrost Router
 *   (Layer 1 of the Cloud Inference model funnel: Bifrost -> Plan -> Org -> Bot)
 * - Bifrost routing & fallback YAML config editor and validator
 *
 * Upstream provider API keys and Google Gemini backend mode live on Models & Keys (`S58`).
 */
export function PlatformBifrostPage() {
  const api = useApiClient();
  const perms = usePermissions();
  const online = useOnlineStatus();
  const queryClient = useQueryClient();

  const permissionsLoaded = perms.permissionsLoaded;
  const canRead = permissionsLoaded && perms.hasPermission('platform_bifrost', 'read');
  const canWrite = permissionsLoaded && perms.hasPermission('platform_bifrost', 'write');
  const canAdmin = permissionsLoaded && perms.hasPermission('platform_bifrost', 'admin');

  const [draftConfigText, setDraftConfigText] = useState<string | null>(null);
  const [modelSearch, setModelSearch] = useState('');
  const [draftEnabledModelIds, setDraftEnabledModelIds] = useState<string[] | null>(null);
  const [validationResult, setValidationResult] = useState<PlatformConfigValidationResult | null>(
    null,
  );
  const [banner, setBanner] = useState<{ tone: StatusTone; text: string } | null>(null);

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
  const modelsList = canRead ? (modelsQuery.data ?? null) : null;
  const routerModels = useMemo(() => modelsList?.items ?? [], [modelsList]);

  const persistedEnabledIds = useMemo(
    () => routerModels.filter((m) => m.enabled_in_router).map((m) => m.model_id),
    [routerModels],
  );
  const effectiveEnabledSet = useMemo(
    () => new Set(draftEnabledModelIds ?? persistedEnabledIds),
    [draftEnabledModelIds, persistedEnabledIds],
  );
  const hasUnsavedModelChanges = draftEnabledModelIds !== null;

  const filteredRouterModels = useMemo(() => {
    const q = modelSearch.trim().toLowerCase();
    if (!q) return routerModels;
    return routerModels.filter(
      (m) =>
        m.model_id.toLowerCase().includes(q) ||
        m.display_name.toLowerCase().includes(q) ||
        m.provider.toLowerCase().includes(q) ||
        (m.upstream_model ?? '').toLowerCase().includes(q),
    );
  }, [routerModels, modelSearch]);

  const persistedGoogleMode =
    cfg?.google_backend_mode === 'google_ai_studio' ? 'google_ai_studio' : 'google_vertex';
  const effectiveConfigText = draftConfigText ?? cfg?.config_text ?? '';

  const buildConfigBody = (): PlatformBifrostConfig => ({
    revision: cfg?.revision,
    config_text: effectiveConfigText,
    google_backend_mode: persistedGoogleMode,
    default_vertex_project_id: cfg?.default_vertex_project_id,
    default_vertex_region: cfg?.default_vertex_region,
  });

  const validateMutation = useMutation({
    mutationFn: async (): Promise<PlatformConfigValidationResult> => {
      const { data, error, response } = await api.POST('/api/v1/platform/bifrost/validate', {
        body: buildConfigBody(),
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
    mutationFn: async (): Promise<PlatformBifrostConfig> => {
      const { data, error, response } = await api.PUT('/api/v1/platform/bifrost/config', {
        body: buildConfigBody(),
      });
      if (error || !response.ok || !data) {
        throw new Error(extractError(error, 'Failed to save Bifrost config.'));
      }
      return data;
    },
    onSuccess: (saved) => {
      setDraftConfigText(null);
      queryClient.setQueryData(BIFROST_CONFIG_KEY, saved);
      setBanner({
        tone: 'ok',
        text: `Saved Bifrost router config (rev ${saved.revision ?? 'new'}).`,
      });
      void queryClient.invalidateQueries({ queryKey: BIFROST_STATUS_KEY });
      void queryClient.invalidateQueries({ queryKey: BIFROST_OVERVIEW_KEY });
    },
    onError: (err) => {
      setBanner({ tone: 'error', text: extractError(err, 'Failed to save Bifrost config.') });
    },
  });

  const saveModelsMutation = useMutation({
    mutationFn: async (enabledModelIds: string[]): Promise<PlatformBifrostModelList> => {
      const { data, error, response } = await api.PUT('/api/v1/platform/bifrost/models', {
        body: { enabled_models: enabledModelIds },
      });
      if (error || !response.ok || !data) {
        throw new Error(extractError(error, 'Failed to update enabled Bifrost models.'));
      }
      return data;
    },
    onSuccess: (updated) => {
      setDraftEnabledModelIds(null);
      queryClient.setQueryData(BIFROST_MODELS_KEY, updated);
      setBanner({
        tone: 'ok',
        text: `Updated Cloud Bifrost Router models (${updated.enabled_models.length} of ${updated.items.length} enabled · rev ${updated.revision}).`,
      });
      void queryClient.invalidateQueries({ queryKey: BIFROST_CONFIG_KEY });
      void queryClient.invalidateQueries({ queryKey: BIFROST_OVERVIEW_KEY });
    },
    onError: (err) => {
      setBanner({
        tone: 'error',
        text: extractError(err, 'Failed to update enabled Bifrost models.'),
      });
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

  function toggleRouterModel(modelId: string) {
    setDraftEnabledModelIds((prev) => {
      const current = new Set(prev ?? persistedEnabledIds);
      if (current.has(modelId)) {
        current.delete(modelId);
      } else {
        current.add(modelId);
      }
      return routerModels.filter((m) => current.has(m.model_id)).map((m) => m.model_id);
    });
  }

  const lifecycle: ScreenLifecycleState = useMemo(() => {
    if (!permissionsLoaded) return 'loading';
    if (!canRead) return 'error';
    if (!online) return 'offline';
    if (statusQuery.isLoading || configQuery.isLoading) return 'loading';
    if (statusQuery.isError || configQuery.isError) return 'error';
    if (isEmptyBifrostState(status, cfg, routerModels)) return 'empty';
    return 'ready';
  }, [
    permissionsLoaded,
    canRead,
    online,
    statusQuery.isLoading,
    configQuery.isLoading,
    statusQuery.isError,
    configQuery.isError,
    status,
    cfg,
    routerModels,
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
          <h1 className="m-0 text-xl font-semibold">Bifrost Manager</h1>
          <p className="m-0 mt-1 text-sm" style={{ color: 'var(--hugo-ink-secondary)' }}>
            Manage the Cloud Bifrost Router, toggle which upstream models are enabled for Cloud
            Inference, validate routing/fallback configuration, and trigger reloads or restarts.
            Manage upstream provider keys and Gemini backend mode under Models &amp; Keys.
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
        emptyTitle="No Bifrost router status available"
        emptyDescription="Bifrost gateway telemetry and model routing configuration will appear here once registered."
        errorMessage={extractError(
          statusQuery.error ?? configQuery.error,
          'Unable to load Bifrost Manager.',
        )}
        onRetry={() => {
          void statusQuery.refetch();
          void configQuery.refetch();
          void modelsQuery.refetch();
          void overviewQuery.refetch();
        }}
        retryTestId="bifrost-retry"
      >
        <div className="space-y-4">
          {/* Router Status & Metering */}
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
                  data-testid="bifrost-plane-pill"
                  tone="info"
                  label="Cloud Bifrost (HuGo Inference)"
                  className="whitespace-nowrap shrink-0"
                  style={PILL_PADDING_STYLE}
                />
                <StatusPill
                  data-testid="bifrost-health-pill"
                  tone={status?.health === 'ok' ? 'ok' : 'warn'}
                  label={`Health: ${status?.health ?? 'unknown'}`}
                  className="whitespace-nowrap shrink-0"
                  style={PILL_PADDING_STYLE}
                />
                <StatusPill
                  data-testid="bifrost-google-mode-pill"
                  tone="info"
                  label={googleModeLabel(persistedGoogleMode)}
                  className="whitespace-nowrap shrink-0"
                  style={PILL_PADDING_STYLE}
                />
              </div>
            </CardHeader>
            {overview && (
              <CardContent data-testid="bifrost-overview-card">
                <div className="flex flex-wrap items-center justify-between gap-2 text-xs">
                  <span style={{ color: 'var(--hugo-ink-secondary)' }}>
                    <strong>30-Day Cloud Metering:</strong>{' '}
                    {overview.metering.total_requests.toLocaleString()} requests ·{' '}
                    {overview.metering.active_org_accounts} active orgs · $
                    {(overview.metering.total_cost_micros / 1_000_000).toFixed(2)} metered ·{' '}
                    {overview.offered_models.length} models currently served
                  </span>
                  <StatusPill
                    tone="ok"
                    label={`Plane: ${overview.routing_plane}`}
                    className="whitespace-nowrap shrink-0"
                    style={PILL_PADDING_STYLE}
                  />
                </div>
              </CardContent>
            )}
          </Card>

          {/* Interactive Cloud Bifrost Router Models Toggle Table */}
          <Card data-testid="bifrost-models-card">
            <CardHeader className="flex flex-wrap flex-row items-center justify-between gap-3">
              <div>
                <CardTitle>
                  Available Cloud Bifrost Router Models ({effectiveEnabledSet.size} /{' '}
                  {routerModels.length} enabled)
                </CardTitle>
                <CardDescription>
                  Layer 1 governance: select which upstream models the Cloud Bifrost Router serves
                  for HuGo Cloud Inference. Disabled models cannot be enabled on Plans or invoked
                  by Organizations.
                </CardDescription>
              </div>
              <div className="flex flex-wrap items-center gap-2">
                <Input
                  aria-label="Filter Bifrost router models"
                  data-testid="bifrost-models-search"
                  placeholder="Filter models…"
                  value={modelSearch}
                  onChange={(event) => setModelSearch(event.target.value)}
                  style={OVAL_INPUT_STYLE}
                />
                <PermissionGate require={{ obj: 'platform_bifrost', act: 'write' }}>
                  <Button
                    size="sm"
                    variant="outline"
                    data-testid="bifrost-models-select-all"
                    disabled={!online || routerModels.length === 0 || saveModelsMutation.isPending}
                    onClick={() => setDraftEnabledModelIds(routerModels.map((m) => m.model_id))}
                  >
                    Enable all
                  </Button>
                  <Button
                    size="sm"
                    variant="outline"
                    data-testid="bifrost-models-disable-all"
                    disabled={!online || routerModels.length === 0 || saveModelsMutation.isPending}
                    onClick={() => setDraftEnabledModelIds([])}
                  >
                    Disable all
                  </Button>
                  <Button
                    size="sm"
                    variant="primary"
                    data-testid="bifrost-models-save"
                    disabled={!online || !hasUnsavedModelChanges || saveModelsMutation.isPending}
                    onClick={() => saveModelsMutation.mutate(Array.from(effectiveEnabledSet))}
                  >
                    {saveModelsMutation.isPending ? 'Saving…' : 'Save enabled models'}
                  </Button>
                </PermissionGate>
              </div>
            </CardHeader>
            <CardContent>
              {filteredRouterModels.length === 0 ? (
                <p className="m-0 text-xs" style={{ color: 'var(--hugo-ink-secondary)' }}>
                  No catalog models available for Cloud Bifrost routing.
                </p>
              ) : (
                <ul className="m-0 grid list-none gap-2 p-0 sm:grid-cols-2">
                  {filteredRouterModels.map((m) => {
                    const checked = effectiveEnabledSet.has(m.model_id);
                    return (
                      <li
                        key={m.model_id}
                        data-testid={`bifrost-offered-model-${m.model_id}`}
                        className="flex items-center justify-between gap-2 rounded-md border px-3 py-2 text-sm"
                        style={{ borderColor: 'var(--hugo-fill-border)' }}
                      >
                        <label className="flex flex-1 cursor-pointer items-center gap-2.5">
                          <input
                            type="checkbox"
                            data-testid={`bifrost-model-toggle-${m.model_id}`}
                            aria-label={`Enable ${m.display_name} in Bifrost`}
                            checked={checked}
                            disabled={!canWrite || !online || saveModelsMutation.isPending}
                            onChange={() => toggleRouterModel(m.model_id)}
                          />
                          <div className="min-w-0">
                            <div className="flex flex-wrap items-center gap-1.5 font-medium">
                              <RevealableIdLabel
                                label={m.display_name}
                                id={m.model_id}
                                testId={`bifrost-model-label-${m.model_id}`}
                              />
                              <span
                                className="text-xs font-normal"
                                style={{ color: 'var(--hugo-ink-secondary)' }}
                              >
                                ({providerDisplayName(m.provider)})
                              </span>
                            </div>
                            <div
                              className="font-mono text-xs"
                              style={{ color: 'var(--hugo-ink-muted)' }}
                            >
                              {m.upstream_model ?? m.model_id}
                            </div>
                          </div>
                        </label>
                        <StatusPill
                          tone={checked ? 'ok' : 'idle'}
                          label={checked ? 'Enabled' : 'Disabled'}
                          className="whitespace-nowrap shrink-0"
                          style={PILL_PADDING_STYLE}
                        />
                      </li>
                    );
                  })}
                </ul>
              )}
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
                    className="whitespace-nowrap shrink-0"
                    style={PILL_PADDING_STYLE}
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
                    onClick={() => saveConfigMutation.mutate()}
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
