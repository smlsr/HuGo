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

type PlatformConfigValidationResult = components['schemas']['PlatformConfigValidationResult'];
type PlatformOtelConfig = components['schemas']['PlatformOtelConfig'];
type PlatformOtelStatus = components['schemas']['PlatformOtelStatus'];

const OTEL_STATUS_KEY = ['platform', 'otel', 'status'] as const;
const OTEL_CONFIG_KEY = ['platform', 'otel', 'config'] as const;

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

function isEmptyOtelState(
  status: PlatformOtelStatus | undefined,
  cfg: PlatformOtelConfig | undefined,
): boolean {
  if (!status && !cfg) {
    return true;
  }
  const cfgRec = cfg as Record<string, unknown> | undefined;
  if (cfgRec && (cfgRec.audit_id === null || cfgRec.version === 0)) {
    return true;
  }
  const configEmpty = !cfg || (!cfg.revision && !(cfg.config_text && cfg.config_text.trim()));
  const statusEmpty =
    !status ||
    (!status.service &&
      !status.health &&
      !status.exporter_mode &&
      !status.project_id &&
      !status.reload_mode);
  return configEmpty && (statusEmpty || !cfg?.revision);
}

export function PlatformOtelPage() {
  const api = useApiClient();
  const perms = usePermissions();
  const online = useOnlineStatus();
  const queryClient = useQueryClient();

  const permissionsLoaded = perms.permissionsLoaded;
  const canRead = permissionsLoaded && perms.hasPermission('platform_otel', 'read');
  const canWrite = permissionsLoaded && perms.hasPermission('platform_otel', 'write');
  const canAdmin = permissionsLoaded && perms.hasPermission('platform_otel', 'admin');

  const [draftConfigText, setDraftConfigText] = useState<string | null>(null);
  const [draftProjectId, setDraftProjectId] = useState<string | null>(null);
  const [draftExporterMode, setDraftExporterMode] = useState<string | null>(null);
  const [validationResult, setValidationResult] = useState<PlatformConfigValidationResult | null>(
    null,
  );
  const [banner, setBanner] = useState<{ tone: StatusTone; text: string } | null>(null);

  const statusQuery = useQuery({
    queryKey: OTEL_STATUS_KEY,
    enabled: canRead && online,
    queryFn: async (): Promise<PlatformOtelStatus> => {
      const { data, error, response } = await api.GET('/api/v1/platform/otel/status');
      if (error || !response.ok || !data) {
        throw new Error(extractError(error, 'Unable to load OTel Collector status.'));
      }
      return data;
    },
  });

  const configQuery = useQuery({
    queryKey: OTEL_CONFIG_KEY,
    enabled: canRead && online,
    queryFn: async (): Promise<PlatformOtelConfig> => {
      const { data, error, response } = await api.GET('/api/v1/platform/otel/config');
      if (error || !response.ok || !data) {
        throw new Error(extractError(error, 'Unable to load OTel Collector config.'));
      }
      return data;
    },
  });

  const cfg = canRead ? configQuery.data : undefined;
  const status = canRead ? statusQuery.data : undefined;

  const effectiveConfigText = draftConfigText ?? cfg?.config_text ?? '';
  const effectiveProjectId = draftProjectId ?? cfg?.project_id ?? '';
  const effectiveExporterMode = draftExporterMode ?? cfg?.exporter_mode ?? 'googlecloud';

  const currentPayload = (): PlatformOtelConfig => ({
    revision: cfg?.revision,
    config_text: effectiveConfigText,
    exporter_mode: effectiveExporterMode,
    project_id: effectiveProjectId,
  });

  const validateMutation = useMutation({
    mutationFn: async (): Promise<PlatformConfigValidationResult> => {
      const { data, error, response } = await api.POST('/api/v1/platform/otel/validate', {
        body: currentPayload(),
      });
      if (error || !response.ok || !data) {
        throw new Error(extractError(error, 'Validation request failed.'));
      }
      return data;
    },
    onSuccess: (res) => {
      setValidationResult(res);
      setBanner({
        tone: res.ok ? 'ok' : 'error',
        text: res.ok
          ? `OTel config valid: ${(res.messages ?? ['ok']).join('; ')}`
          : `OTel config invalid: ${(res.messages ?? ['check syntax']).join('; ')}`,
      });
    },
    onError: (err) => {
      setBanner({ tone: 'error', text: extractError(err, 'Validation request failed.') });
    },
  });

  const saveMutation = useMutation({
    mutationFn: async (): Promise<PlatformOtelConfig> => {
      const { data, error, response } = await api.PUT('/api/v1/platform/otel/config', {
        body: currentPayload(),
      });
      if (error || !response.ok || !data) {
        throw new Error(extractError(error, 'Failed to save OTel config.'));
      }
      return data;
    },
    onSuccess: (saved) => {
      setDraftConfigText(null);
      setDraftProjectId(null);
      setDraftExporterMode(null);
      queryClient.setQueryData(OTEL_CONFIG_KEY, saved);
      setBanner({
        tone: 'ok',
        text: `Saved OTel Collector config revision ${saved.revision ?? 'new'}.`,
      });
    },
    onError: (err) => {
      setBanner({ tone: 'error', text: extractError(err, 'Failed to save OTel config.') });
    },
  });

  const reloadMutation = useMutation({
    mutationFn: async (): Promise<PlatformOtelStatus> => {
      const { data, error, response } = await api.POST('/api/v1/platform/otel/reload');
      if (error || !response.ok || !data) {
        throw new Error(extractError(error, 'Failed to reload OTel Collector.'));
      }
      return data;
    },
    onSuccess: (next) => {
      queryClient.setQueryData(OTEL_STATUS_KEY, next);
      setBanner({
        tone: 'ok',
        text: `OTel Collector reloaded (${next.reload_mode ?? 'sighup'}) · Health: ${next.health ?? 'ok'}`,
      });
    },
    onError: (err) => {
      setBanner({ tone: 'error', text: extractError(err, 'Failed to reload OTel Collector.') });
    },
  });

  const restartMutation = useMutation({
    mutationFn: async (): Promise<PlatformOtelStatus> => {
      const { data, error, response } = await api.POST('/api/v1/platform/otel/restart');
      if (error || !response.ok || !data) {
        throw new Error(extractError(error, 'Failed to restart OTel Collector.'));
      }
      return data;
    },
    onSuccess: (next) => {
      queryClient.setQueryData(OTEL_STATUS_KEY, next);
      setBanner({
        tone: 'ok',
        text: `OTel Collector supervised restart completed · Health: ${next.health ?? 'ok'}`,
      });
    },
    onError: (err) => {
      setBanner({ tone: 'error', text: extractError(err, 'Failed to restart OTel Collector.') });
    },
  });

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
    if (statusQuery.isLoading || configQuery.isLoading) {
      return 'loading';
    }
    if (statusQuery.isError || configQuery.isError) {
      return 'error';
    }
    if (isEmptyOtelState(status, cfg)) {
      return 'empty';
    }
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
  ]);

  if (!permissionsLoaded) {
    return (
      <section data-testid="screen-platform-otel" className="space-y-4">
        <ScreenState state="loading" />
      </section>
    );
  }

  if (!canRead) {
    return (
      <section data-testid="screen-platform-otel" className="space-y-4">
        <div data-testid="shell-forbidden">
          <ScreenState
            state="error"
            errorMessage="Forbidden: platform_otel:read capability is required."
          />
        </div>
      </section>
    );
  }

  return (
    <section data-testid="screen-platform-otel" className="space-y-4">
      <header className="flex flex-wrap items-start justify-between gap-3">
        <div>
          <h1 className="m-0 text-xl font-semibold">OTel Collector Admin</h1>
          <p className="m-0 mt-1 text-sm" style={{ color: 'var(--hugo-ink-secondary)' }}>
            Inspect live OpenTelemetry Collector health and GCP exporter status, validate and save
            pipeline configuration, and execute hot reload or supervised restart.
          </p>
        </div>

        <PermissionGate require={{ obj: 'platform_otel', act: 'admin' }}>
          <div className="flex flex-wrap items-center gap-2">
            <Button
              size="sm"
              variant="outline"
              data-testid="otel-reload"
              disabled={!online || !canAdmin || reloadMutation.isPending}
              onClick={() => reloadMutation.mutate()}
            >
              Hot reload (SIGHUP)
            </Button>
            <Button
              size="sm"
              variant="danger"
              data-testid="otel-restart"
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
          role={banner.tone === 'error' ? 'alert' : 'status'}
          data-testid="otel-action-banner"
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
        emptyTitle="No OTel Collector telemetry available"
        emptyDescription="Check collector registration in the platform control plane."
        errorMessage={extractError(statusQuery.error ?? configQuery.error, 'Unable to load OTel admin.')}
        onRetry={() => {
          void statusQuery.refetch();
          void configQuery.refetch();
        }}
        retryTestId="otel-retry"
      >
        <div className="space-y-4">
          {status && (
            <Card data-testid="otel-status-card">
              <CardHeader className="flex flex-wrap flex-row items-center justify-between gap-2">
                <div>
                  <CardTitle>{status.service ?? 'hugo-otel-collector'}</CardTitle>
                  <CardDescription>
                    Exporter: {status.exporter_mode ?? '—'} · GCP Project:{' '}
                    {status.project_id ?? '—'} · Reload mode: {status.reload_mode ?? '—'}
                  </CardDescription>
                </div>
                <StatusPill
                  data-testid="otel-health-pill"
                  tone={status.health === 'ok' ? 'ok' : 'warn'}
                  label={`Health: ${status.health ?? 'unknown'}`}
                />
              </CardHeader>
            </Card>
          )}

          <Card>
            <CardHeader>
              <CardTitle>Pipeline &amp; Exporter Configuration</CardTitle>
              <CardDescription>Active revision: {cfg?.revision ?? '—'}</CardDescription>
            </CardHeader>
            <CardContent className="space-y-3">
              <div className="grid gap-3 md:grid-cols-2">
                <label className="flex flex-col gap-1 text-sm">
                  <span className="font-medium">Exporter mode</span>
                  <Input
                    data-testid="otel-exporter-mode-input"
                    disabled={!canWrite || !online}
                    value={effectiveExporterMode}
                    onChange={(event) => setDraftExporterMode(event.target.value)}
                  />
                </label>
                <label className="flex flex-col gap-1 text-sm">
                  <span className="font-medium">GCP Project ID</span>
                  <Input
                    data-testid="otel-project-id-input"
                    disabled={!canWrite || !online}
                    value={effectiveProjectId}
                    onChange={(event) => setDraftProjectId(event.target.value)}
                  />
                </label>
              </div>

              <label className="flex flex-col gap-1 text-sm">
                <span className="font-medium">Collector YAML</span>
                <textarea
                  rows={7}
                  data-testid="otel-config-textarea"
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
                  data-testid="otel-validation-result"
                  className="flex flex-wrap items-center gap-2 text-xs"
                >
                  <StatusPill
                    tone={validationResult.ok ? 'ok' : 'error'}
                    label={validationResult.ok ? 'Validation passed' : 'Validation failed'}
                  />
                  <span>{(validationResult.messages ?? []).join(' · ')}</span>
                </div>
              )}

              <PermissionGate require={{ obj: 'platform_otel', act: 'write' }}>
                <div className="flex flex-wrap items-center gap-2">
                  <Button
                    size="sm"
                    variant="outline"
                    data-testid="otel-config-validate"
                    disabled={!online || validateMutation.isPending}
                    onClick={() => validateMutation.mutate()}
                  >
                    Validate config
                  </Button>
                  <Button
                    size="sm"
                    variant="primary"
                    data-testid="otel-config-save"
                    disabled={!online || saveMutation.isPending}
                    onClick={() => saveMutation.mutate()}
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
