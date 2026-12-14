import { useMemo, useState, type FormEvent } from 'react';
import { Link } from '@tanstack/react-router';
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
  type ScreenLifecycleState,
  type StatusTone,
} from '../../components/ui';
import { PermissionGate, useOnlineStatus, usePermissions } from '../../app/auth';
import {
  useApproveDeviceLinkMutation,
  useApproveReauthMutation,
  useDevicesQuery,
  useReauthRequestsQuery,
  useRevokeDeviceMutation,
  type Device,
} from './queries';

function deviceStatus(device: Device): { tone: StatusTone; label: string; revoked: boolean } {
  if (device.revoked_at) {
    return { tone: 'error', label: 'Revoked', revoked: true };
  }
  if (device.reauth_required) {
    return { tone: 'warn', label: 'Re-auth required', revoked: false };
  }
  return { tone: 'ok', label: 'Linked', revoked: false };
}

function tokenClassLabel(tokenClass: Device['token_class']): string | null {
  switch (tokenClass) {
    case 'web_session':
      return 'Web session';
    case 'interactive_app':
      return 'Interactive app';
    case 'companion_daemon':
      return 'Companion daemon';
    case 'subagent_worker':
      return 'Subagent worker';
    case 'api_key':
      return 'API key';
    case undefined:
      return null;
    default: {
      const _exhaustive: never = tokenClass;
      return _exhaustive;
    }
  }
}

function formatCentsUsd(cents: number | undefined): string {
  const dollars = (cents ?? 0) / 100;
  return new Intl.NumberFormat('en-US', {
    style: 'currency',
    currency: 'USD',
    minimumFractionDigits: 2,
    maximumFractionDigits: 2,
  }).format(dollars);
}

function normalizeUserCode(raw: string): string {
  const cleaned = raw.trim().toUpperCase().replace(/[^A-Z0-9]/g, '');
  if (cleaned.length === 8) {
    return `${cleaned.slice(0, 4)}-${cleaned.slice(4)}`;
  }
  return raw.trim().toUpperCase();
}

export function DevicesRoute() {
  const online = useOnlineStatus();
  const { permissionsLoaded, hasPermission } = usePermissions();

  const canRead = hasPermission('device', 'read');
  const canWrite = hasPermission('device', 'write');
  const canReadSelf = hasPermission('self', 'read');

  const devicesQuery = useDevicesQuery(permissionsLoaded && canRead);
  const reauthQuery = useReauthRequestsQuery(permissionsLoaded && canRead && canReadSelf);

  const approveMutation = useApproveDeviceLinkMutation();
  const revokeMutation = useRevokeDeviceMutation();
  const reauthMutation = useApproveReauthMutation();

  const [code, setCode] = useState('');
  const [deviceName, setDeviceName] = useState('');
  const [deviceKind, setDeviceKind] = useState<'' | 'desktop' | 'server' | 'companion'>('');
  const [approvedNotice, setApprovedNotice] = useState<string | null>(null);
  const [actionError, setActionError] = useState<string | null>(null);
  const [revokingId, setRevokingId] = useState<string | null>(null);
  const [reauthPendingId, setReauthPendingId] = useState<string | null>(null);

  const devices = devicesQuery.data ?? [];
  const pendingReauths = useMemo(
    () => (reauthQuery.data ?? []).filter((req) => req.status === 'pending'),
    [reauthQuery.data],
  );
  const deviceNameById = useMemo(() => {
    const map = new Map<string, string>();
    for (const d of devicesQuery.data ?? []) {
      if (d.id && d.name) {
        map.set(d.id, d.name);
      }
    }
    return map;
  }, [devicesQuery.data]);

  if (permissionsLoaded && !canRead) {
    return (
      <section data-testid="screen-devices" className="space-y-4">
        <div data-testid="shell-forbidden">
          <ScreenState
            state="error"
            errorMessage="You do not have permission to view linked devices."
          />
        </div>
      </section>
    );
  }

  let lifecycle: ScreenLifecycleState = 'ready';
  if (!permissionsLoaded || devicesQuery.isPending) {
    lifecycle = 'loading';
  } else if (!online) {
    lifecycle = 'offline';
  } else if (devicesQuery.isError) {
    lifecycle = 'error';
  } else if (devices.length === 0) {
    lifecycle = 'empty';
  }

  const handleApproveSubmit = async (event: FormEvent) => {
    event.preventDefault();
    setActionError(null);
    setApprovedNotice(null);

    const normalized = normalizeUserCode(code);
    if (!normalized) {
      setActionError('Enter a device link code to approve.');
      return;
    }

    try {
      const trimmedName = deviceName.trim();
      const result = await approveMutation.mutateAsync({
        user_code: normalized,
        ...(trimmedName ? { name: trimmedName } : {}),
        ...(deviceKind ? { kind: deviceKind } : {}),
      });
      setCode('');
      setDeviceName('');
      setDeviceKind('');
      setApprovedNotice(`Device linked (${result.user_code}).`);
    } catch (err) {
      setActionError(err instanceof Error ? err.message : 'Unable to approve device link.');
    }
  };

  const handleRevoke = async (deviceId: string) => {
    setActionError(null);
    setRevokingId(deviceId);
    try {
      await revokeMutation.mutateAsync(deviceId);
    } catch (err) {
      setActionError(err instanceof Error ? err.message : 'Unable to revoke device.');
    } finally {
      setRevokingId(null);
    }
  };

  const handleReauthDecision = async (requestId: string, decision: 'approve' | 'deny') => {
    setActionError(null);
    setReauthPendingId(requestId);
    try {
      await reauthMutation.mutateAsync({
        requestId,
        body: { decision },
      });
    } catch (err) {
      setActionError(
        err instanceof Error ? err.message : 'Unable to update re-authorization request.',
      );
    } finally {
      setReauthPendingId(null);
    }
  };

  const renderDeviceList = () => (
    <div className="space-y-3" data-testid="devices-list">
      {devices.map((device) => {
        const id = device.id ?? device.name ?? 'unknown';
        const status = deviceStatus(device);
        const tokenLabel = tokenClassLabel(device.token_class);
        const busy = revokingId === id || !online;

        return (
          <Card key={id} data-testid="device-row" data-device-id={id}>
            <CardHeader>
              <div>
                <CardTitle>
                  <EntityLabel id={id} displayName={device.name} fallbackLabel="Device" />
                </CardTitle>
                <CardDescription>
                  {(device.kind || 'device').toUpperCase()}
                  {device.version ? ` · v${device.version}` : ''}
                  {tokenLabel ? ` · ${tokenLabel}` : ''}
                  {device.endpoint_kind ? ` · ${device.endpoint_kind}` : ''}
                </CardDescription>
              </div>
              <div className="flex flex-wrap items-center gap-2">
                {typeof device.active_task_count === 'number' && (
                  <StatusPill
                    tone={device.active_task_count > 0 ? 'info' : 'idle'}
                    label={`${device.active_task_count} active ${device.active_task_count === 1 ? 'task' : 'tasks'}`}
                  />
                )}
                {typeof device.current_period_cost_cents === 'number' && (
                  <StatusPill
                    tone="idle"
                    label={`${formatCentsUsd(device.current_period_cost_cents)} this period`}
                  />
                )}
                <StatusPill
                  data-testid="device-status-pill"
                  tone={status.tone}
                  label={status.label}
                />
                {device.id && (
                  <Link
                    to="/devices/$deviceId"
                    params={{ deviceId: device.id }}
                    data-testid={`device-open-${device.id}`}
                    className="hugo-focus-ring hugo-transition inline-flex items-center border text-xs font-medium"
                    style={{
                      borderColor: 'var(--hugo-fill-border-strong)',
                      backgroundColor: 'var(--hugo-fill-control)',
                      color: 'var(--hugo-ink-primary)',
                      borderRadius: 'var(--hugo-radius-md)',
                      paddingInline: '14px',
                      paddingBlock: '6px',
                    }}
                  >
                    Inspect details
                  </Link>
                )}
                {!status.revoked && (
                  <PermissionGate require={{ obj: 'device', act: 'admin' }}>
                    <Button
                      variant="danger"
                      size="sm"
                      data-testid="device-revoke"
                      data-device-id={id}
                      disabled={busy}
                      onClick={() => void handleRevoke(id)}
                    >
                      {revokingId === id ? 'Revoking…' : 'Revoke'}
                    </Button>
                  </PermissionGate>
                )}
              </div>
            </CardHeader>
            <CardContent className="space-y-2">
              {(device.created_by_user_id ||
                device.created_by_display_name ||
                device.created_by_email ||
                device.run_by_user_id ||
                device.run_by_display_name ||
                device.run_by_email) && (
                <div
                  className="flex flex-wrap items-center gap-x-5 gap-y-1 text-xs"
                  style={{ color: 'var(--hugo-ink-secondary)' }}
                >
                  {(device.created_by_user_id ||
                    device.created_by_display_name ||
                    device.created_by_email) && (
                    <span data-testid={`device-creator-${id}`}>
                      Created by:{' '}
                      <strong style={{ color: 'var(--hugo-ink-primary)' }}>
                        <EntityLabel
                          id={device.created_by_user_id ?? device.created_by_email ?? ''}
                          displayName={
                            device.created_by_display_name || device.created_by_email
                          }
                          fallbackLabel="Member"
                        />
                      </strong>
                      {device.created_by_email &&
                        device.created_by_display_name &&
                        device.created_by_display_name !== device.created_by_email && (
                          <span> ({device.created_by_email})</span>
                        )}
                    </span>
                  )}
                  {(device.run_by_user_id ||
                    device.run_by_display_name ||
                    device.run_by_email) && (
                    <span data-testid={`device-runner-${id}`}>
                      Run by:{' '}
                      <strong style={{ color: 'var(--hugo-ink-primary)' }}>
                        <EntityLabel
                          id={device.run_by_user_id ?? device.run_by_email ?? ''}
                          displayName={device.run_by_display_name || device.run_by_email}
                          fallbackLabel="Member"
                        />
                      </strong>
                      {device.run_by_email &&
                        device.run_by_display_name &&
                        device.run_by_display_name !== device.run_by_email && (
                          <span> ({device.run_by_email})</span>
                        )}
                    </span>
                  )}
                </div>
              )}
              <div
                className="flex flex-wrap items-center gap-4 text-xs"
                style={{ color: 'var(--hugo-ink-secondary)' }}
              >
                {device.last_seen_at && <span>Last seen: {device.last_seen_at}</span>}
                {device.expires_at && <span>Credential expires: {device.expires_at}</span>}
                {device.revoked_at && <span>Revoked at: {device.revoked_at}</span>}
                {device.created_at && <span>Created: {device.created_at}</span>}
                {typeof device.latest_pipeline_prompt_version === 'number' &&
                  device.latest_pipeline_prompt_version > 0 && (
                    <span>Pipeline &amp; Prompts: v{device.latest_pipeline_prompt_version}</span>
                  )}
              </div>
            </CardContent>
          </Card>
        );
      })}
    </div>
  );

  return (
    <section data-testid="screen-devices" className="space-y-4">
      <header className="flex flex-wrap items-start justify-between gap-3">
        <div>
          <h1 className="m-0 text-xl font-semibold">Devices</h1>
          <p className="mt-1 text-sm" style={{ color: 'var(--hugo-ink-secondary)' }}>
            Approve desktop, server, and companion link codes, inspect credential expiry, and
            revoke lost or unused devices.
          </p>
        </div>

        <div className="flex flex-wrap items-center gap-2">
          <StatusPill tone={online ? 'ok' : 'warn'} label={online ? 'Online' : 'Offline'} />
          <PermissionGate require={{ obj: 'device', act: 'write' }}>
            <Link
              to="/link"
              data-testid="devices-open-link-screen"
              className="hugo-focus-ring hugo-transition inline-flex items-center border px-3 py-1.5 text-sm font-medium"
              style={{
                borderColor: 'var(--hugo-fill-border-strong)',
                backgroundColor: 'var(--hugo-fill-control)',
                color: 'var(--hugo-ink-primary)',
                borderRadius: 'var(--hugo-radius-md)',
              }}
            >
              Open link screen
            </Link>
          </PermissionGate>
        </div>
      </header>

      <PermissionGate require={{ obj: 'device', act: 'write' }}>
        <Card data-testid="device-approve-card">
          <CardHeader>
            <div>
              <CardTitle>Approve a pending device link</CardTitle>
              <CardDescription>
                Enter the 8-character code displayed on your desktop app, CLI, or browser
                extension.
              </CardDescription>
            </div>
          </CardHeader>
          <CardContent>
            <form
              onSubmit={(e) => void handleApproveSubmit(e)}
              className="grid grid-cols-1 gap-3 md:grid-cols-4"
            >
              <Input
                data-testid="device-approve-code"
                aria-label="Device link code"
                placeholder="ABCD-EFGH"
                value={code}
                onChange={(e) => setCode(e.target.value)}
                disabled={!online || approveMutation.isPending}
              />
              <Input
                data-testid="device-approve-name"
                aria-label="Friendly device name"
                placeholder="Friendly name (optional)"
                value={deviceName}
                onChange={(e) => setDeviceName(e.target.value)}
                disabled={!online || approveMutation.isPending}
              />
              <select
                data-testid="device-approve-kind"
                aria-label="Device kind"
                value={deviceKind}
                onChange={(e) =>
                  setDeviceKind(e.target.value as '' | 'desktop' | 'server' | 'companion')
                }
                disabled={!online || approveMutation.isPending}
                className="hugo-focus-ring border px-3.5 py-2 text-sm"
                style={{
                  borderRadius: 'var(--hugo-radius-md)',
                  backgroundColor: 'var(--hugo-fill-subtle)',
                  borderColor: 'var(--hugo-fill-border-strong)',
                  color: 'var(--hugo-ink-primary)',
                }}
              >
                <option value="">Use device-reported kind</option>
                <option value="desktop">Desktop</option>
                <option value="server">Server</option>
                <option value="companion">Companion</option>
              </select>
              <Button
                type="submit"
                variant="primary"
                data-testid="device-approve"
                disabled={!online || approveMutation.isPending}
              >
                {approveMutation.isPending ? 'Approving…' : 'Approve device'}
              </Button>
            </form>
            {approvedNotice && (
              <div
                data-testid="device-approved-notice"
                role="status"
                className="mt-3 flex items-center gap-2 text-sm"
              >
                <StatusPill tone="ok" label="Linked" />
                <span>{approvedNotice}</span>
              </div>
            )}
          </CardContent>
        </Card>
      </PermissionGate>

      {pendingReauths.length > 0 && (
        <Card data-testid="devices-reauth-card">
          <CardHeader>
            <div>
              <CardTitle>Pending re-authorization requests</CardTitle>
              <CardDescription>
                Parked companion or subagent sessions waiting for owner credential renewal.
              </CardDescription>
            </div>
            <StatusPill tone="warn" label={`${pendingReauths.length} pending`} />
          </CardHeader>
          <CardContent className="space-y-2">
            {pendingReauths.map((req) => (
              <div
                key={req.id}
                data-testid="reauth-request-row"
                className="flex flex-wrap items-center justify-between gap-2 border p-3"
                style={{
                  borderColor: 'var(--hugo-fill-border)',
                  borderRadius: 'var(--hugo-radius-md)',
                }}
              >
                <div className="space-y-0.5 text-sm">
                  <div className="font-medium">
                    <EntityLabel
                      id={req.device_id || req.id}
                      displayName={
                        req.device_name ||
                        (req.device_id ? deviceNameById.get(req.device_id) : undefined)
                      }
                      fallbackLabel="Linked device"
                    />
                  </div>
                  <div className="text-xs" style={{ color: 'var(--hugo-ink-secondary)' }}>
                    {req.reason} · Expires {req.expires_at}
                  </div>
                </div>
                <PermissionGate require={{ obj: 'self', act: 'write' }}>
                  <div className="flex items-center gap-2">
                    <Button
                      variant="primary"
                      size="sm"
                      data-testid="reauth-approve"
                      disabled={!online || reauthPendingId === req.id}
                      onClick={() => void handleReauthDecision(req.id, 'approve')}
                    >
                      Approve re-auth
                    </Button>
                    <Button
                      variant="outline"
                      size="sm"
                      data-testid="reauth-deny"
                      disabled={!online || reauthPendingId === req.id}
                      onClick={() => void handleReauthDecision(req.id, 'deny')}
                    >
                      Deny
                    </Button>
                  </div>
                </PermissionGate>
              </div>
            ))}
          </CardContent>
        </Card>
      )}

      {actionError && (
        <Card data-testid="devices-action-error" role="alert">
          <CardHeader>
            <div className="flex items-center gap-2">
              <StatusPill tone="error" label="Action failed" />
              <span className="text-sm">{actionError}</span>
            </div>
            <Button
              variant="outline"
              size="sm"
              data-testid="devices-error-retry"
              onClick={() => {
                setActionError(null);
                void devicesQuery.refetch();
              }}
            >
              Retry
            </Button>
          </CardHeader>
        </Card>
      )}

      <ScreenState
        state={lifecycle}
        emptyTitle="No linked devices yet"
        emptyDescription={
          canWrite
            ? 'Approve a device link code above to pair your desktop app, CLI, or browser extension.'
            : 'No devices are currently linked to this account.'
        }
        errorMessage={devicesQuery.error?.message ?? 'Unable to load linked devices.'}
        onRetry={() => void devicesQuery.refetch()}
        retryTestId="devices-retry"
      >
        {renderDeviceList()}
      </ScreenState>
    </section>
  );
}

export default DevicesRoute;
