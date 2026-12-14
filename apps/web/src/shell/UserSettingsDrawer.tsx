import { useRef, useState, type KeyboardEvent } from 'react';
import { useQuery } from '@tanstack/react-query';
import { useNavigate } from '@tanstack/react-router';
import { useApiClient } from '../app/api';
import { PermissionGate, useAuth, useOnlineStatus, usePermissions } from '../app/auth';
import type { ShellTheme } from '../app/routes';
import {
  Button,
  DialogContent,
  DialogRoot,
  ScreenState,
  StatusPill,
} from '../components/ui';
import type { UiBuildInfo } from '../lib/buildinfo';
import { PersonalByokModelsPanel } from '../routes/byok';
import { PersonalJevRoutingPanel } from '../routes/jev-routing';
import {
  formatAccountMembershipLabel,
  formatUserDisplayName,
  type AccountContextSummary,
  type WorkspaceMode,
} from './modes';
import type { RuntimeConnectivitySummary } from './runtimeStatus';

export type UserSettingsTabId =
  | 'profile'
  | 'notifications'
  | 'byok'
  | 'devices'
  | 'preferences';

export interface UserSettingsDrawerProps {
  readonly open: boolean;
  readonly onOpenChange: (open: boolean) => void;
  readonly accountContext: AccountContextSummary;
  readonly eligibleModes: readonly WorkspaceMode[];
  readonly runtimeSummary: RuntimeConnectivitySummary;
  readonly theme: ShellTheme;
  readonly onCycleTheme: () => void;
  readonly buildInfo: UiBuildInfo;
}

function themeDisplayName(theme: ShellTheme): string {
  switch (theme) {
    case 'dark':
      return 'Dark';
    case 'light':
      return 'Light';
    case 'high-contrast':
      return 'High contrast';
    default: {
      const _exhaustive: never = theme;
      return _exhaustive;
    }
  }
}

const USER_SETTINGS_TABS: readonly { id: UserSettingsTabId; label: string }[] = [
  { id: 'profile', label: 'Profile' },
  { id: 'notifications', label: 'Notifications' },
  { id: 'byok', label: 'Personal BYOK & Models' },
  { id: 'devices', label: 'Companions & Devices' },
  { id: 'preferences', label: 'Preferences' },
] as const;

/**
 * User Mode Settings panel opened from the lower-left gear button (`user-settings-gear`)
 * strictly in User Mode (`CR-028`). Surfaces user profile, notification settings,
 * personal BYOK keys & models, paired companions/devices, and workspace preferences.
 */
export function UserSettingsDrawer({
  open,
  onOpenChange,
  accountContext,
  eligibleModes,
  runtimeSummary,
  theme,
  onCycleTheme,
  buildInfo,
}: UserSettingsDrawerProps) {
  const [activeTab, setActiveTab] = useState<UserSettingsTabId>('profile');
  const tabRefs = useRef<Partial<Record<UserSettingsTabId, HTMLButtonElement | null>>>({});
  const api = useApiClient();
  const auth = useAuth();
  const online = useOnlineStatus();
  const navigate = useNavigate();
  const { hasPermission } = usePermissions();

  const canReadSelf = hasPermission('self', 'read');
  const canReadNotifications = hasPermission('notification', 'read');
  const canReadApiKeys = hasPermission('api_key', 'admin');
  const canReadUserByok = hasPermission('user_byok', 'read');
  const canReadUserJev = hasPermission('user_jev', 'read');
  const canOpenModelProfiles =
    hasPermission('model_profile', 'read') || hasPermission('model_policy', 'read');
  const canOpenModels =
    hasPermission('inference', 'use') ||
    canReadApiKeys ||
    hasPermission('billing', 'read');
  const canReadDevices = hasPermission('device', 'read');
  const canReadComputers = hasPermission('computer', 'read');
  const isAuthenticated = auth.status === 'authenticated';
  const userScope = auth.user?.id ?? 'anon';
  const accountScope = auth.user?.accountId ?? 'none';

  const profileQuery = useQuery({
    queryKey: ['shell', 'user-settings', 'profile', userScope, accountScope] as const,
    enabled: open && online && isAuthenticated && canReadSelf,
    staleTime: 30_000,
    queryFn: async ({ signal }) => {
      try {
        const { data, response } = await api.GET('/api/v1/me/profile', { signal });
        return response.ok && data ? data : null;
      } catch (err) {
        if (signal?.aborted) throw err;
        return null;
      }
    },
  });

  const endpointsQuery = useQuery({
    queryKey: ['shell', 'user-settings', 'endpoints', userScope, accountScope] as const,
    enabled:
      open && online && isAuthenticated && canReadNotifications && activeTab === 'notifications',
    staleTime: 30_000,
    queryFn: async ({ signal }) => {
      try {
        const { data, response } = await api.GET('/api/v1/notifications/endpoints', {
          signal,
        });
        return response.ok && data && Array.isArray(data.items) ? data.items : [];
      } catch (err) {
        if (signal?.aborted) throw err;
        return [];
      }
    },
  });

  const apiKeysQuery = useQuery({
    queryKey: ['shell', 'user-settings', 'api-keys', userScope, accountScope] as const,
    enabled: open && online && isAuthenticated && canReadApiKeys && activeTab === 'byok',
    staleTime: 30_000,
    queryFn: async ({ signal }) => {
      try {
        const { data, response } = await api.GET('/api/v1/api-keys', { signal });
        return response.ok && data && Array.isArray(data.items) ? data.items : [];
      } catch (err) {
        if (signal?.aborted) throw err;
        return [];
      }
    },
  });

  const displayName =
    profileQuery.data?.display_name?.trim() || formatUserDisplayName(auth.user);
  const email = profileQuery.data?.email ?? auth.user?.email ?? '—';
  const membershipLabel = formatAccountMembershipLabel(accountContext, eligibleModes);

  const navigateAndClose = (to: string) => {
    onOpenChange(false);
    void navigate({ to });
  };

  const handleTabKeyDown = (
    event: KeyboardEvent<HTMLButtonElement>,
    currentIndex: number,
  ) => {
    let nextIndex: number | null = null;
    if (event.key === 'ArrowRight') {
      nextIndex = (currentIndex + 1) % USER_SETTINGS_TABS.length;
    } else if (event.key === 'ArrowLeft') {
      nextIndex = (currentIndex - 1 + USER_SETTINGS_TABS.length) % USER_SETTINGS_TABS.length;
    } else if (event.key === 'Home') {
      nextIndex = 0;
    } else if (event.key === 'End') {
      nextIndex = USER_SETTINGS_TABS.length - 1;
    }
    if (nextIndex === null) return;
    event.preventDefault();
    const nextTab = USER_SETTINGS_TABS[nextIndex];
    if (!nextTab) return;
    setActiveTab(nextTab.id);
    tabRefs.current[nextTab.id]?.focus();
  };

  return (
    <DialogRoot open={open} onOpenChange={onOpenChange}>
      <DialogContent
        title="User Mode Settings"
        description="Manage your profile, notification endpoints, personal BYOK keys and custom models, paired companions/devices, and workspace preferences."
        data-testid="user-settings-panel"
        className="max-w-2xl"
      >
        <div className="space-y-4">
          <div
            role="tablist"
            aria-label="User settings sections"
            className="flex flex-wrap gap-1.5 border-b pb-2.5"
            style={{ borderColor: 'var(--hugo-fill-border)' }}
          >
            {USER_SETTINGS_TABS.map((tab, index) => {
              const selected = tab.id === activeTab;
              return (
                <button
                  key={tab.id}
                  ref={(el) => {
                    tabRefs.current[tab.id] = el;
                  }}
                  id={`user-settings-tab-${tab.id}`}
                  type="button"
                  role="tab"
                  aria-selected={selected}
                  aria-controls={`user-settings-panel-${tab.id}`}
                  tabIndex={selected ? 0 : -1}
                  data-testid={`user-settings-tab-${tab.id}`}
                  onClick={() => setActiveTab(tab.id)}
                  onKeyDown={(event) => handleTabKeyDown(event, index)}
                  className="hugo-focus-ring hugo-transition cursor-pointer border text-xs font-medium"
                  style={{
                    borderRadius: 'var(--hugo-radius-md)',
                    paddingInline: '14px',
                    paddingBlock: '6px',
                    borderColor: selected
                      ? 'var(--hugo-identity-teal)'
                      : 'var(--hugo-fill-border)',
                    backgroundColor: selected
                      ? 'var(--hugo-status-ok-surface)'
                      : 'var(--hugo-fill-subtle)',
                    color: 'var(--hugo-ink-primary)',
                  }}
                >
                  {tab.label}
                </button>
              );
            })}
          </div>

          {!online && <ScreenState state="offline" />}

          {online && activeTab === 'profile' && (
            <div
              id="user-settings-panel-profile"
              role="tabpanel"
              aria-labelledby="user-settings-tab-profile"
              tabIndex={0}
              data-testid="user-settings-section-profile"
              className="space-y-3 text-sm"
            >
              <dl className="m-0 space-y-2">
                <div className="flex justify-between gap-4">
                  <dt style={{ color: 'var(--hugo-ink-secondary)' }}>Name</dt>
                  <dd className="m-0 font-medium">{displayName}</dd>
                </div>
                <div className="flex justify-between gap-4">
                  <dt style={{ color: 'var(--hugo-ink-secondary)' }}>Email</dt>
                  <dd className="m-0 font-mono text-xs">{email}</dd>
                </div>
                <div className="flex justify-between gap-4">
                  <dt style={{ color: 'var(--hugo-ink-secondary)' }}>Workspace status</dt>
                  <dd className="m-0">
                    <StatusPill tone="ok" label={membershipLabel} />
                  </dd>
                </div>
                <div className="flex justify-between gap-4">
                  <dt style={{ color: 'var(--hugo-ink-secondary)' }}>Timezone</dt>
                  <dd className="m-0 font-mono text-xs">
                    {profileQuery.data?.timezone || 'System default'}
                  </dd>
                </div>
              </dl>
              {canReadSelf && (
                <div className="flex flex-wrap gap-2 pt-2">
                  <Button
                    type="button"
                    size="sm"
                    variant="primary"
                    data-testid="user-settings-open-profile"
                    onClick={() => navigateAndClose('/settings/profile')}
                  >
                    Open Profile &amp; Active Tokens
                  </Button>
                </div>
              )}
            </div>
          )}

          {online && activeTab === 'notifications' && (
            <div
              id="user-settings-panel-notifications"
              role="tabpanel"
              aria-labelledby="user-settings-tab-notifications"
              tabIndex={0}
              data-testid="user-settings-section-notifications"
              className="space-y-3 text-sm"
            >
              <p className="m-0 text-xs" style={{ color: 'var(--hugo-ink-secondary)' }}>
                Human-attended endpoints (web, iOS, macOS, Windows, Android) receive approvals and re-auth alerts; headless companions are excluded.
              </p>
              {!canReadNotifications ? (
                <p
                  data-testid="user-settings-notifications-no-perm"
                  className="m-0 text-xs"
                  style={{ color: 'var(--hugo-ink-muted)' }}
                >
                  Notification endpoint listing requires notification:read permission.
                </p>
              ) : endpointsQuery.isPending ? (
                <ScreenState state="loading" />
              ) : (endpointsQuery.data?.length ?? 0) === 0 ? (
                <p className="m-0 text-xs" style={{ color: 'var(--hugo-ink-muted)' }}>
                  No notification endpoints registered yet.
                </p>
              ) : (
                <ul className="m-0 list-none space-y-1.5 p-0 text-xs">
                  {(endpointsQuery.data ?? []).map((ep, idx) => (
                    <li
                      key={ep.push_token_id ?? ep.device_id ?? `ep-${idx}`}
                      className="flex items-center justify-between gap-2 border px-2.5 py-1.5"
                      style={{
                        borderColor: 'var(--hugo-fill-border)',
                        borderRadius: 'var(--hugo-radius-sm)',
                      }}
                    >
                      <span>
                        <strong>{ep.device_name ?? ep.endpoint_kind}</strong> ({ep.endpoint_kind})
                      </span>
                      <StatusPill
                        tone={ep.eligible_for_notifications ? 'ok' : 'idle'}
                        label={ep.eligible_for_notifications ? 'Eligible' : 'Companion only'}
                      />
                    </li>
                  ))}
                </ul>
              )}
              {canReadSelf && (
                <div className="pt-1">
                  <Button
                    type="button"
                    size="sm"
                    variant="primary"
                    data-testid="user-settings-open-notifications"
                    onClick={() => navigateAndClose('/settings')}
                  >
                    Manage Notification &amp; Account Settings
                  </Button>
                </div>
              )}
            </div>
          )}

          {online && activeTab === 'byok' && (
            <div
              id="user-settings-panel-byok"
              role="tabpanel"
              aria-labelledby="user-settings-tab-byok"
              tabIndex={0}
              data-testid="user-settings-section-byok"
              className="space-y-3 text-sm"
            >
              <p className="m-0 text-xs" style={{ color: 'var(--hugo-ink-secondary)' }}>
                Configure your personal BYOK keys and custom models for your bots; direct provider connection, separate from Cloud Bifrost.
              </p>
              {canReadApiKeys && (
                <div className="text-xs" style={{ color: 'var(--hugo-ink-secondary)' }}>
                  {apiKeysQuery.isPending
                    ? 'Loading API keys…'
                    : `${(apiKeysQuery.data ?? []).filter((k) => !k.revoked_at).length} active workspace API keys`}
                </div>
              )}
              {canOpenModelProfiles || canOpenModels || canReadUserByok || canReadUserJev ? (
                <div className="flex flex-wrap gap-2">
                  {canOpenModelProfiles && (
                    <Button
                      type="button"
                      size="sm"
                      variant="primary"
                      data-testid="user-settings-open-byok"
                      onClick={() => navigateAndClose('/model-profiles')}
                    >
                      Personal BYOK &amp; Models
                    </Button>
                  )}
                  {(canReadUserByok || canReadUserJev) && (
                    <Button
                      type="button"
                      size="sm"
                      variant={canOpenModelProfiles ? 'outline' : 'primary'}
                      data-testid="user-settings-open-personal-byok"
                      onClick={() => navigateAndClose('/settings/models')}
                    >
                      Open Personal BYOK Settings
                    </Button>
                  )}
                  {canOpenModels && (
                    <Button
                      type="button"
                      size="sm"
                      variant={canOpenModelProfiles || canReadUserByok || canReadUserJev ? 'outline' : 'primary'}
                      data-testid="user-settings-open-models"
                      onClick={() => navigateAndClose('/models')}
                    >
                      Models &amp; Providers
                    </Button>
                  )}
                </div>
              ) : (
                <p className="m-0 text-xs" style={{ color: 'var(--hugo-ink-muted)' }}>
                  Personal BYOK and model profile management requires user_byok:read, user_jev:read, model_profile:read, model_policy:read, or inference:use permissions.
                </p>
              )}
              {canReadUserByok && (
                <div className="border-t pt-3" style={{ borderColor: 'var(--hugo-fill-border)' }}>
                  <PersonalByokModelsPanel compact />
                </div>
              )}
              {canReadUserJev && (
                <div className="border-t pt-3" style={{ borderColor: 'var(--hugo-fill-border)' }}>
                  <PersonalJevRoutingPanel compact />
                </div>
              )}
            </div>
          )}

          {online && activeTab === 'devices' && (
            <div
              id="user-settings-panel-devices"
              role="tabpanel"
              aria-labelledby="user-settings-tab-devices"
              tabIndex={0}
              data-testid="user-settings-section-devices"
              className="space-y-3 text-sm"
            >
              <div className="flex flex-wrap items-center gap-2">
                <StatusPill
                  tone={runtimeSummary.connectedBotServers > 0 ? 'ok' : 'warn'}
                  label={`${runtimeSummary.connectedBotServers} Local Bot Server${runtimeSummary.connectedBotServers === 1 ? '' : 's'}`}
                />
                <StatusPill
                  tone={runtimeSummary.connectedCompanions > 0 ? 'ok' : 'idle'}
                  label={`${runtimeSummary.connectedCompanions} Companion${runtimeSummary.connectedCompanions === 1 ? '' : 's'}`}
                />
              </div>
              <p className="m-0 text-xs" style={{ color: 'var(--hugo-ink-secondary)' }}>
                Pair a local Bot Server (hugod) or manage macOS, Windows, Linux, iOS, Android, CLI, and sandbox companions.
              </p>
              <div className="flex flex-wrap gap-2">
                {canReadDevices && (
                  <Button
                    type="button"
                    size="sm"
                    variant="primary"
                    data-testid="user-settings-open-devices"
                    onClick={() => navigateAndClose('/devices')}
                  >
                    Manage Bot Servers &amp; Devices
                  </Button>
                )}
                {canReadComputers && (
                  <Button
                    type="button"
                    size="sm"
                    variant="outline"
                    data-testid="user-settings-open-companions"
                    onClick={() => navigateAndClose('/companions')}
                  >
                    Manage Companions
                  </Button>
                )}
              </div>
            </div>
          )}

          {online && activeTab === 'preferences' && (
            <div
              id="user-settings-panel-preferences"
              role="tabpanel"
              aria-labelledby="user-settings-tab-preferences"
              tabIndex={0}
              data-testid="user-settings-section-preferences"
              className="space-y-3 text-sm"
            >
              <div className="flex items-center justify-between gap-3">
                <div>
                  <div className="font-medium">Appearance theme</div>
                  <div className="text-xs" style={{ color: 'var(--hugo-ink-secondary)' }}>
                    Active theme: {themeDisplayName(theme)}
                  </div>
                </div>
                <Button
                  type="button"
                  size="sm"
                  variant="outline"
                  data-testid="user-settings-theme-cycle"
                  onClick={onCycleTheme}
                >
                  Theme: {themeDisplayName(theme)}
                </Button>
              </div>
              <div
                className="flex items-center justify-between gap-3 border-t pt-3 text-xs"
                style={{
                  borderColor: 'var(--hugo-fill-border)',
                  color: 'var(--hugo-ink-muted)',
                }}
              >
                <span>Build version</span>
                <span className="font-mono">v{buildInfo.version}</span>
              </div>
              <PermissionGate require={{ obj: 'self', act: 'write' }}>
                <div className="pt-1">
                  <Button
                    type="button"
                    size="sm"
                    variant="danger"
                    data-testid="user-settings-logout"
                    onClick={() => {
                      onOpenChange(false);
                      void auth.logout().then(() => {
                        void navigate({ to: '/login', replace: true });
                      });
                    }}
                  >
                    Sign out
                  </Button>
                </div>
              </PermissionGate>
            </div>
          )}

          <div
            className="flex justify-end border-t pt-3"
            style={{ borderColor: 'var(--hugo-fill-border)' }}
          >
            <Button
              type="button"
              size="sm"
              variant="ghost"
              data-testid="user-settings-close"
              onClick={() => onOpenChange(false)}
            >
              Done
            </Button>
          </div>
        </div>
      </DialogContent>
    </DialogRoot>
  );
}
