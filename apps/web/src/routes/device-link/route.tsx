import { useEffect, useState, type FormEvent } from 'react';
import { Link, useRouterState } from '@tanstack/react-router';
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
import { PermissionGate, useOnlineStatus, usePermissions } from '../../app/auth';
import {
  useApproveLinkCodeMutation,
  type DeviceLinkApproveResponse,
} from './queries';

function normalizeUserCode(raw: string): string {
  const cleaned = raw.trim().toUpperCase().replace(/[^A-Z0-9]/g, '');
  if (cleaned.length === 8) {
    return `${cleaned.slice(0, 4)}-${cleaned.slice(4)}`;
  }
  return raw.trim().toUpperCase();
}

function readCodeFromSearch(searchStr: string): string {
  try {
    const params = new URLSearchParams(searchStr.startsWith('?') ? searchStr.slice(1) : searchStr);
    const value = params.get('code');
    return value ? normalizeUserCode(value) : '';
  } catch {
    return '';
  }
}

export interface DeviceLinkRouteProps {
  /** Optional initial code override for standalone tests. */
  initialCode?: string;
}

export function DeviceLinkRoute({ initialCode }: DeviceLinkRouteProps = {}) {
  const online = useOnlineStatus();
  const { permissionsLoaded, hasPermission } = usePermissions();
  const searchStr = useRouterState({ select: (s) => s.location.searchStr ?? '' });

  const canWrite = hasPermission('device', 'write');
  const approveMutation = useApproveLinkCodeMutation();

  const [code, setCode] = useState<string>(() => initialCode ?? readCodeFromSearch(searchStr));
  const [name, setName] = useState('');
  const [kind, setKind] = useState<'' | 'desktop' | 'server' | 'companion'>('');
  const [approved, setApproved] = useState<DeviceLinkApproveResponse | null>(null);
  const [submitError, setSubmitError] = useState<string | null>(null);

  useEffect(() => {
    if (initialCode !== undefined) return;
    const fromQuery = readCodeFromSearch(searchStr);
    if (fromQuery) {
      setCode(fromQuery);
    }
  }, [initialCode, searchStr]);

  if (permissionsLoaded && !canWrite) {
    return (
      <section data-testid="screen-link" className="mx-auto max-w-xl space-y-4">
        <header>
          <h1 className="m-0 text-xl font-semibold">Link a device</h1>
        </header>
        <div data-testid="shell-forbidden">
          <ScreenState
            state="error"
            errorMessage="You do not have permission to approve device links."
          />
        </div>
      </section>
    );
  }

  let lifecycle: ScreenLifecycleState = 'ready';
  if (!permissionsLoaded) {
    lifecycle = 'loading';
  } else if (!online) {
    lifecycle = 'offline';
  } else if (submitError !== null) {
    lifecycle = 'error';
  }

  const runApprove = async () => {
    setSubmitError(null);
    const normalized = normalizeUserCode(code);
    if (!normalized) {
      setSubmitError('Enter the 8-character code displayed on the device you want to link.');
      return;
    }

    try {
      const trimmedName = name.trim();
      const result = await approveMutation.mutateAsync({
        user_code: normalized,
        ...(trimmedName ? { name: trimmedName } : {}),
        ...(kind ? { kind } : {}),
      });
      setApproved(result);
    } catch (err) {
      setSubmitError(err instanceof Error ? err.message : 'Unable to link device.');
    }
  };

  const handleSubmit = (event: FormEvent) => {
    event.preventDefault();
    void runApprove();
  };

  const handleReset = () => {
    setApproved(null);
    setSubmitError(null);
    setCode('');
    setName('');
    setKind('');
  };

  return (
    <section data-testid="screen-link" className="mx-auto max-w-xl space-y-4">
      <header className="flex flex-wrap items-start justify-between gap-3">
        <div>
          <h1 className="m-0 text-xl font-semibold">Link a device</h1>
          <p className="mt-1 text-sm" style={{ color: 'var(--hugo-ink-secondary)' }}>
            Confirm the one-time code shown by your HUGO desktop app, CLI, or browser extension.
          </p>
        </div>
        <StatusPill
          tone={approved ? 'ok' : online ? 'info' : 'warn'}
          label={approved ? 'Device linked' : online ? 'Ready to link' : 'Offline'}
        />
      </header>

      <ScreenState
        state={lifecycle}
        errorMessage={submitError ?? 'Unable to approve device link.'}
        onRetry={() => {
          setSubmitError(null);
        }}
        retryTestId="link-retry"
      >
        {approved ? (
          <Card data-testid="link-success" role="status">
            <CardHeader>
              <div>
                <CardTitle>Device linked</CardTitle>
                <CardDescription>
                  Code <span className="font-mono">{approved.user_code}</span> has been approved.
                  Your device will finish connecting automatically.
                </CardDescription>
              </div>
              <StatusPill tone="ok" label="Linked" />
            </CardHeader>
            <CardContent className="space-y-3">
              <div className="text-xs" style={{ color: 'var(--hugo-ink-secondary)' }}>
                Approval expires: {approved.expires_at}
              </div>
              <div className="flex flex-wrap items-center gap-2">
                <Link
                  to="/devices"
                  data-testid="link-view-devices"
                  className="hugo-focus-ring hugo-transition inline-flex items-center border px-3 py-1.5 text-sm font-medium"
                  style={{
                    borderColor: 'var(--hugo-identity-teal)',
                    backgroundColor: 'var(--hugo-identity-teal)',
                    color: 'var(--hugo-ink-inverse)',
                    borderRadius: 'var(--hugo-radius-md)',
                  }}
                >
                  View linked devices
                </Link>
                <Button variant="outline" data-testid="link-another" onClick={handleReset}>
                  Link another device
                </Button>
              </div>
            </CardContent>
          </Card>
        ) : (
          <div className="space-y-4">
            {code.trim() === '' && (
              <div data-testid="link-empty-hint">
                <ScreenState
                  state="empty"
                  emptyTitle="No code pre-filled"
                  emptyDescription="Scan a QR code from HUGO or enter the 8-character pairing code below."
                />
              </div>
            )}

            <Card>
              <CardHeader>
                <div>
                  <CardTitle>Approve link code</CardTitle>
                  <CardDescription>
                    Only approve codes that you just generated on a device you control.
                  </CardDescription>
                </div>
              </CardHeader>
              <CardContent>
                <PermissionGate require={{ obj: 'device', act: 'write' }}>
                  <form onSubmit={handleSubmit} className="space-y-4">
                    <div className="space-y-1">
                      <label htmlFor="link-code" className="block text-sm font-medium">
                        Device code
                      </label>
                      <Input
                        id="link-code"
                        data-testid="link-code-input"
                        placeholder="ABCD-EFGH"
                        autoComplete="off"
                        value={code}
                        onChange={(e) => setCode(e.target.value)}
                        disabled={!online || approveMutation.isPending}
                      />
                    </div>

                    <div className="grid grid-cols-1 gap-3 sm:grid-cols-2">
                      <div className="space-y-1">
                        <label htmlFor="link-name" className="block text-sm font-medium">
                          Friendly name (optional)
                        </label>
                        <Input
                          id="link-name"
                          data-testid="link-device-name"
                          placeholder="e.g. MacBook Pro"
                          value={name}
                          onChange={(e) => setName(e.target.value)}
                          disabled={!online || approveMutation.isPending}
                        />
                      </div>

                      <div className="space-y-1">
                        <label htmlFor="link-kind" className="block text-sm font-medium">
                          Device type
                        </label>
                        <select
                          id="link-kind"
                          data-testid="link-device-kind"
                          value={kind}
                          onChange={(e) =>
                            setKind(e.target.value as '' | 'desktop' | 'server' | 'companion')
                          }
                          disabled={!online || approveMutation.isPending}
                          className="hugo-focus-ring w-full border px-2.5 py-2 text-sm"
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
                      </div>
                    </div>

                    <div className="flex items-center justify-end gap-2">
                      <Button
                        type="submit"
                        variant="primary"
                        data-testid="link-code-submit"
                        disabled={!online || approveMutation.isPending}
                      >
                        {approveMutation.isPending ? 'Linking…' : 'Approve & link device'}
                      </Button>
                    </div>
                  </form>
                </PermissionGate>
              </CardContent>
            </Card>
          </div>
        )}
      </ScreenState>
    </section>
  );
}

export default DeviceLinkRoute;
