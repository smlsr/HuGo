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
  EntityLabel,
  Input,
  ScreenState,
  StatusPill,
  type ScreenLifecycleState,
  type StatusTone,
} from '../../components/ui';

type PlatformAdminRecord = components['schemas']['PlatformAdminRecord'];

const ADMINS_QUERY_KEY = ['platform', 'admins'] as const;

class AdminApiError extends Error {
  readonly status: number;

  constructor(status: number, message: string) {
    super(message);
    this.status = status;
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

export function PlatformAdminsPage() {
  const api = useApiClient();
  const perms = usePermissions();
  const online = useOnlineStatus();
  const queryClient = useQueryClient();

  const permissionsLoaded = perms.permissionsLoaded;
  const canRead = permissionsLoaded && perms.hasPermission('platform_admin', 'read');
  const canWrite = permissionsLoaded && perms.hasPermission('platform_admin', 'write');
  const canAdmin = permissionsLoaded && perms.hasPermission('platform_admin', 'admin');

  const [showAddForm, setShowAddForm] = useState(false);
  const [emailInput, setEmailInput] = useState('');
  const [selectedAuditAdmin, setSelectedAuditAdmin] = useState<PlatformAdminRecord | null>(null);
  const [banner, setBanner] = useState<{
    tone: StatusTone;
    statusLabel: string;
    text: string;
  } | null>(null);

  const listQuery = useQuery({
    queryKey: ADMINS_QUERY_KEY,
    enabled: canRead && online,
    queryFn: async (): Promise<PlatformAdminRecord[]> => {
      const { data, error, response } = await api.GET('/api/v1/platform/admins');
      if (error || !response.ok || !data) {
        throw new Error(extractError(error, 'Unable to load Platform Admins.'));
      }
      return data.items ?? [];
    },
  });

  const promoteMutation = useMutation({
    mutationFn: async (email: string): Promise<PlatformAdminRecord> => {
      const { data, error, response } = await api.POST('/api/v1/platform/admins', {
        body: { email, mode: 'promote' },
      });
      if (error || !response.ok || !data) {
        throw new AdminApiError(
          response.status,
          extractError(error, 'Unable to promote Platform Admin.'),
        );
      }
      return data;
    },
    onSuccess: (created) => {
      setEmailInput('');
      setShowAddForm(false);
      setBanner({
        tone: 'ok',
        statusLabel: 'Promoted',
        text: `Granted Platform Admin access to ${created.email ?? created.id ?? 'user'}.`,
      });
      void queryClient.invalidateQueries({ queryKey: ADMINS_QUERY_KEY });
    },
    onError: (err) => {
      setBanner({
        tone: 'error',
        statusLabel: 'Error',
        text: extractError(err, 'Unable to promote Platform Admin.'),
      });
    },
  });

  // Never optimistically remove an admin row: wait for server confirmation so 409 last-active-admin
  // refusal keeps the record intact and displays an explicit status label.
  const revokeMutation = useMutation({
    mutationFn: async (adminId: string): Promise<PlatformAdminRecord> => {
      const { data, error, response } = await api.DELETE('/api/v1/platform/admins/{adminId}', {
        params: { path: { adminId } },
      });
      if (error || !response.ok || !data) {
        throw new AdminApiError(
          response.status,
          extractError(error, 'Cannot revoke Platform Admin.'),
        );
      }
      return data;
    },
    onSuccess: (revoked) => {
      setBanner({
        tone: 'ok',
        statusLabel: 'Revoked',
        text: `Revoked Platform Admin access for ${revoked.email ?? revoked.id ?? 'admin'}.`,
      });
      void queryClient.invalidateQueries({ queryKey: ADMINS_QUERY_KEY });
    },
    onError: (err) => {
      if (err instanceof AdminApiError && err.status === 409) {
        setBanner({
          tone: 'error',
          statusLabel: 'Last Active Admin Protected (409)',
          text: `Refused: ${err.message}. At least one active Platform Admin must remain.`,
        });
        return;
      }
      setBanner({
        tone: 'error',
        statusLabel: 'Refused',
        text: extractError(err, 'Unable to revoke Platform Admin.'),
      });
    },
  });

  const admins = canRead ? (listQuery.data ?? []) : [];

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
    if (listQuery.isLoading) {
      return 'loading';
    }
    if (listQuery.isError) {
      return 'error';
    }
    if (admins.length === 0 && !showAddForm) {
      return 'empty';
    }
    return 'ready';
  }, [permissionsLoaded, canRead, online, listQuery.isLoading, listQuery.isError, admins.length, showAddForm]);

  if (!permissionsLoaded) {
    return (
      <section data-testid="screen-platform-admins" className="space-y-4">
        <ScreenState state="loading" />
      </section>
    );
  }

  if (!canRead) {
    return (
      <section data-testid="screen-platform-admins" className="space-y-4">
        <div data-testid="shell-forbidden">
          <ScreenState
            state="error"
            errorMessage="Forbidden: platform_admin:read capability is required."
          />
        </div>
      </section>
    );
  }

  return (
    <section data-testid="screen-platform-admins" className="space-y-4">
      <header className="flex flex-wrap items-start justify-between gap-3">
        <div>
          <h1 className="m-0 text-xl font-semibold">Platform Admins</h1>
          <p className="m-0 mt-1 text-sm" style={{ color: 'var(--hugo-ink-secondary)' }}>
            Manage global Platform Admin access with server-enforced last-active-admin protection
            and immutable audit visibility.
          </p>
        </div>

        <PermissionGate require={{ obj: 'platform_admin', act: 'write' }}>
          <Button
            variant="primary"
            data-testid="platform-admin-add"
            disabled={!online}
            onClick={() => setShowAddForm((prev) => !prev)}
          >
            {showAddForm ? 'Close form' : 'Add Platform Admin'}
          </Button>
        </PermissionGate>
      </header>

      {banner && (
        <div
          role={banner.tone === 'error' ? 'alert' : 'status'}
          data-testid="platform-admin-banner"
          className="flex flex-wrap items-center gap-2 border px-3 py-2 text-sm"
          style={{
            borderColor:
              banner.tone === 'error' ? 'var(--hugo-status-error)' : 'var(--hugo-fill-border)',
            backgroundColor: 'var(--hugo-surface-panel)',
            borderRadius: 'var(--hugo-radius-sm)',
          }}
        >
          <StatusPill tone={banner.tone} label={banner.statusLabel} />
          <span>{banner.text}</span>
        </div>
      )}

      {showAddForm && canWrite && online && (
        <Card data-testid="platform-admin-add-form">
          <CardHeader>
            <CardTitle>Promote Platform Admin</CardTitle>
            <CardDescription>
              Grant global Platform Admin capabilities to a verified operator account.
            </CardDescription>
          </CardHeader>
          <CardContent>
            <form
              className="flex flex-wrap items-end gap-2"
              onSubmit={(event) => {
                event.preventDefault();
                if (!emailInput.trim()) {
                  return;
                }
                promoteMutation.mutate(emailInput.trim());
              }}
            >
              <label className="flex min-w-[260px] flex-1 flex-col gap-1 text-sm">
                <span className="font-medium">Operator email</span>
                <Input
                  type="email"
                  data-testid="platform-admin-email-input"
                  placeholder="platform-admin@hugo.test"
                  value={emailInput}
                  onChange={(event) => setEmailInput(event.target.value)}
                />
              </label>
              <Button
                type="submit"
                variant="primary"
                data-testid="platform-admin-promote"
                disabled={promoteMutation.isPending}
              >
                Promote to Platform Admin
              </Button>
            </form>
          </CardContent>
        </Card>
      )}

      <ScreenState
        state={lifecycle}
        emptyTitle="No Platform Admins listed"
        emptyDescription="Add a Platform Admin to manage global control-plane operations."
        errorMessage={extractError(listQuery.error, 'Unable to load Platform Admins.')}
        onRetry={() => void listQuery.refetch()}
        retryTestId="platform-admins-retry"
      >
        <div className="space-y-3" data-testid="platform-admin-list">
          {admins.map((admin) => {
            const adminId = admin.id ?? admin.email ?? 'unknown';
            return (
              <Card key={adminId} data-testid={`platform-admin-row-${adminId}`}>
                <CardHeader className="flex flex-wrap flex-row items-center justify-between gap-2">
                  <div>
                    <CardTitle>
                      <EntityLabel
                        id={adminId}
                        displayName={admin.email}
                        fallbackLabel="Platform Admin"
                      />
                    </CardTitle>
                    <CardDescription>
                      Last active: {admin.last_active_at ?? '—'}
                    </CardDescription>
                  </div>
                  <div className="flex flex-wrap items-center gap-1.5">
                    <StatusPill tone="info" label={admin.role_label ?? 'Platform Admin'} />
                    {admin.is_last_active_admin && (
                      <StatusPill tone="warn" label="Last active admin" />
                    )}
                  </div>
                </CardHeader>
                <CardContent className="flex flex-wrap items-center gap-2">
                  <Button
                    size="sm"
                    variant="outline"
                    data-testid="platform-admin-audit-open"
                    onClick={() => setSelectedAuditAdmin(admin)}
                  >
                    View audit detail
                  </Button>
                  <PermissionGate require={{ obj: 'platform_admin', act: 'admin' }}>
                    <Button
                      size="sm"
                      variant="danger"
                      data-testid="platform-admin-revoke"
                      disabled={!online || !canAdmin || revokeMutation.isPending}
                      onClick={() => revokeMutation.mutate(adminId)}
                    >
                      Revoke Platform Admin
                    </Button>
                  </PermissionGate>
                </CardContent>
              </Card>
            );
          })}
        </div>

        {selectedAuditAdmin && (
          <Card data-testid="platform-admin-audit-detail">
            <CardHeader className="flex flex-row items-center justify-between gap-2">
              <div>
                <CardTitle>Immutable Audit Detail</CardTitle>
                <CardDescription>
                  Recorded change history for {selectedAuditAdmin.email ?? selectedAuditAdmin.id}
                </CardDescription>
              </div>
              <Button size="sm" variant="ghost" onClick={() => setSelectedAuditAdmin(null)}>
                Close
              </Button>
            </CardHeader>
            <CardContent className="text-xs space-y-1">
              <div>
                <strong>Admin:</strong>{' '}
                <EntityLabel
                  id={selectedAuditAdmin.id ?? ''}
                  displayName={selectedAuditAdmin.email}
                  fallbackLabel="Platform Admin"
                />
              </div>
              <div>
                <strong>Role label:</strong> {selectedAuditAdmin.role_label ?? 'Platform Admin'}
              </div>
              <div>
                <strong>Last active:</strong> {selectedAuditAdmin.last_active_at ?? '—'}
              </div>
              <div>
                <strong>Last active admin safeguard:</strong>{' '}
                {selectedAuditAdmin.is_last_active_admin ? 'Protected (last active)' : 'Standard'}
              </div>
            </CardContent>
          </Card>
        )}
      </ScreenState>
    </section>
  );
}
