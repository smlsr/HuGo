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
  ScreenState,
  StatusPill,
  Switch,
  type ScreenLifecycleState,
  type StatusTone,
} from '../../components/ui';

type PlatformMaintenanceState = components['schemas']['PlatformMaintenanceState'];

const MAINTENANCE_QUERY_KEY = ['platform', 'maintenance'] as const;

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

export function PlatformMaintenancePage() {
  const api = useApiClient();
  const perms = usePermissions();
  const online = useOnlineStatus();
  const queryClient = useQueryClient();

  const canRead = perms.hasPermission('platform_maintenance', 'read');
  const canWrite = perms.hasPermission('platform_maintenance', 'write');

  const [banner, setBanner] = useState<{ tone: StatusTone; text: string } | null>(null);
  const [fleetHealthSummary, setFleetHealthSummary] = useState<string | null>(null);

  const stateQuery = useQuery({
    queryKey: MAINTENANCE_QUERY_KEY,
    enabled: canRead && online,
    queryFn: async (): Promise<PlatformMaintenanceState> => {
      const { data, error } = await api.GET('/api/v1/platform/maintenance');
      if (error || !data) {
        throw new Error(extractError(error, 'Unable to load platform maintenance state.'));
      }
      return data;
    },
  });

  const updateMutation = useMutation({
    mutationFn: async (body: Record<string, unknown>): Promise<PlatformMaintenanceState> => {
      const { data, error } = await api.PUT('/api/v1/platform/maintenance', { body });
      if (error || !data) {
        throw new Error(extractError(error, 'Failed to update maintenance state.'));
      }
      return data;
    },
    onSuccess: (updated) => {
      queryClient.setQueryData(MAINTENANCE_QUERY_KEY, updated);
      setBanner({
        tone: 'ok',
        text: `Maintenance mode: ${updated.maintenance_mode ? 'Enabled' : 'Disabled'} · Drain: ${updated.drain_state ?? 'idle'} · Cache: ${updated.cache_state ?? 'warm'}`,
      });
    },
    onError: (err) => {
      setBanner({
        tone: 'error',
        text: extractError(err, 'Failed to update maintenance state.'),
      });
    },
  });

  const refreshFleetMutation = useMutation({
    mutationFn: async (): Promise<string> => {
      const [{ data: maint }, { data: health }] = await Promise.all([
        api.GET('/api/v1/platform/maintenance'),
        api.GET('/api/v1/healthz', { params: { query: { all: true } } }),
      ]);
      if (maint) {
        queryClient.setQueryData(MAINTENANCE_QUERY_KEY, maint);
      }
      const version = maint?.fleet_version ?? health?.services?.[0]?.version ?? 'unknown';
      const status = maint?.fleet_health ?? (health?.status ?? 'unknown');
      return `Fleet health: ${status} · Version: ${version}`;
    },
    onSuccess: (summary) => {
      setFleetHealthSummary(summary);
      setBanner({ tone: 'ok', text: `Refreshed fleet health (${summary}).` });
    },
    onError: (err) => {
      setBanner({ tone: 'error', text: extractError(err, 'Unable to refresh fleet health.') });
    },
  });

  const state = stateQuery.data;

  const lifecycle: ScreenLifecycleState = useMemo(() => {
    if (!online) {
      return 'offline';
    }
    if (!canRead) {
      return 'error';
    }
    if (stateQuery.isPending) {
      return 'loading';
    }
    if (stateQuery.isError) {
      return 'error';
    }
    if (!state) {
      return 'empty';
    }
    return 'ready';
  }, [online, canRead, stateQuery.isPending, stateQuery.isError, state]);

  return (
    <section data-testid="screen-platform-maintenance" className="space-y-4">
      <header className="flex flex-wrap items-start justify-between gap-3">
        <div>
          <h1 className="m-0 text-xl font-semibold">Platform Maintenance</h1>
          <p className="m-0 mt-1 text-sm" style={{ color: 'var(--hugo-ink-secondary)' }}>
            Toggle global maintenance mode, trigger drain and cache reconciliation operations, and
            inspect platform fleet version parity.
          </p>
        </div>
        <PermissionGate require={{ obj: 'platform_maintenance', act: 'read' }}>
          <Button
            variant="outline"
            data-testid="maintenance-fleet-refresh"
            disabled={!online || refreshFleetMutation.isPending}
            onClick={() => refreshFleetMutation.mutate()}
          >
            Refresh fleet health
          </Button>
        </PermissionGate>
      </header>

      {banner && (
        <div
          role="status"
          data-testid="maintenance-action-banner"
          className="flex items-center gap-2 border px-3 py-2 text-sm"
          style={{
            borderColor: 'var(--hugo-fill-border)',
            backgroundColor: 'var(--hugo-surface-panel)',
            borderRadius: 'var(--hugo-radius-sm)',
          }}
        >
          <StatusPill tone={banner.tone} label={banner.tone === 'ok' ? 'Applied' : 'Error'} />
          <span>{banner.text}</span>
        </div>
      )}

      <ScreenState
        state={lifecycle}
        emptyTitle="No maintenance state recorded"
        emptyDescription="Platform maintenance state is unavailable."
        errorMessage={
          !canRead
            ? 'Forbidden: platform_maintenance:read capability is required.'
            : extractError(stateQuery.error, 'Unable to load platform maintenance state.')
        }
        onRetry={canRead ? () => void stateQuery.refetch() : undefined}
        retryTestId="maintenance-retry"
      >
        {state && (
          <div className="grid gap-4 md:grid-cols-2">
            <Card>
              <CardHeader className="flex flex-row items-center justify-between gap-2">
                <div>
                  <CardTitle>Maintenance Mode</CardTitle>
                  <CardDescription>
                    Controls platform-wide maintenance banner and write gating.
                  </CardDescription>
                </div>
                <StatusPill
                  data-testid="maintenance-mode-status"
                  tone={state.maintenance_mode ? 'warn' : 'ok'}
                  label={state.maintenance_mode ? 'Maintenance Active' : 'Normal Operations'}
                />
              </CardHeader>
              <CardContent className="space-y-3">
                <PermissionGate require={{ obj: 'platform_maintenance', act: 'write' }}>
                  <Switch
                    data-testid="maintenance-mode-toggle"
                    checked={Boolean(state.maintenance_mode)}
                    disabled={!canWrite || updateMutation.isPending}
                    onCheckedChange={(checked) =>
                      updateMutation.mutate({ maintenance_mode: checked })
                    }
                    label={
                      state.maintenance_mode
                        ? 'Maintenance mode enabled'
                        : 'Maintenance mode disabled'
                    }
                  />
                </PermissionGate>
                <div className="text-xs" style={{ color: 'var(--hugo-ink-secondary)' }}>
                  Last updated: {state.updated_at ?? '—'}
                </div>
              </CardContent>
            </Card>

            <Card>
              <CardHeader>
                <CardTitle>Drain, Cache &amp; Fleet Controls</CardTitle>
                <CardDescription>
                  Fleet version: {state.fleet_version ?? 'unknown'} · Health:{' '}
                  {state.fleet_health ?? 'unknown'}
                </CardDescription>
              </CardHeader>
              <CardContent className="space-y-3">
                <div className="flex flex-wrap items-center gap-2">
                  <StatusPill
                    data-testid="maintenance-drain-status"
                    tone={state.drain_state === 'draining' ? 'warn' : 'info'}
                    label={`Drain: ${state.drain_state ?? 'idle'}`}
                  />
                  <StatusPill
                    data-testid="maintenance-cache-status"
                    tone={state.cache_state === 'reconciling' ? 'warn' : 'ok'}
                    label={`Cache: ${state.cache_state ?? 'warm'}`}
                  />
                </div>
                {fleetHealthSummary && (
                  <p
                    data-testid="maintenance-fleet-summary"
                    className="m-0 text-xs"
                    style={{ color: 'var(--hugo-ink-secondary)' }}
                  >
                    {fleetHealthSummary}
                  </p>
                )}
                <PermissionGate require={{ obj: 'platform_maintenance', act: 'write' }}>
                  <div className="flex flex-wrap items-center gap-2">
                    <Button
                      size="sm"
                      variant="outline"
                      data-testid="maintenance-drain-run"
                      disabled={updateMutation.isPending}
                      onClick={() => updateMutation.mutate({ drain_action: 'start' })}
                    >
                      Run drain / quiesce
                    </Button>
                    <Button
                      size="sm"
                      variant="outline"
                      data-testid="maintenance-cache-reconcile"
                      disabled={updateMutation.isPending}
                      onClick={() => updateMutation.mutate({ cache_action: 'reconcile' })}
                    >
                      Reconcile caches
                    </Button>
                  </div>
                </PermissionGate>
              </CardContent>
            </Card>
          </div>
        )}
      </ScreenState>
    </section>
  );
}
