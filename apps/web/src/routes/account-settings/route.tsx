import { useEffect, useState, type FormEvent } from 'react';
import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query';
import { Link, useNavigate } from '@tanstack/react-router';
import { useApiClient } from '../../app/api';
import { PermissionGate, useAuth, useOnlineStatus, usePermissions } from '../../app/auth';
import type { ShellTheme } from '../../app/routes';
import { AboutHugoDialog } from '../../components/version-footer';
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
  Switch,
  type ScreenLifecycleState,
  type StatusTone,
} from '../../components/ui';
import { UI_BUILD_INFO, type UiBuildInfo } from '../../lib/buildinfo';
import {
  SETTINGS_ENDPOINTS_KEY,
  SETTINGS_MFA_POLICIES_KEY,
  SETTINGS_PROFILE_KEY,
  SETTINGS_STORAGE_KEY,
  deleteWebPushEndpoint,
  fetchMfaSitePoliciesOptional,
  fetchNotificationEndpoints,
  fetchSettingsAccount,
  fetchSettingsProfile,
  fetchStorageSummaryOptional,
  formatBytes,
  registerWebPushEndpoint,
  settingsAccountKey,
  upsertMfaSitePolicy,
  type MFASitePolicy,
} from './queries';

const THEME_CYCLE: readonly ShellTheme[] = ['dark', 'light', 'high-contrast'];

function themeLabel(theme: ShellTheme): string {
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

function readDocumentTheme(): ShellTheme {
  if (typeof document === 'undefined') return 'dark';
  const current = document.documentElement.dataset.theme;
  if (current === 'light' || current === 'high-contrast' || current === 'dark') {
    return current;
  }
  return 'dark';
}

export interface AccountSettingsRouteProps {
  buildInfo?: UiBuildInfo;
  /** Optional lifecycle override for deterministic unit tests. */
  forcedState?: ScreenLifecycleState;
  /** Optional clipboard copy callback passed into AboutHugoDialog. */
  onCopyDiagnostics?: (text: string) => Promise<void> | void;
}

/**
 * S22 — Account and settings (`/settings`, `WEB-ACCOUNT-SETTINGS`).
 *
 * Binds to `getMe`, `getMyPermissions`, `getMyProfile`, `logout`, `registerPushToken`,
 * `deletePushToken`, `listNotificationEndpoints`, `getAccount`, `getStorageSummary`,
 * and `listMFASitePolicies`/`putMFASitePolicy`.
 *
 * Enforces Casbin capability gating from `getMyPermissions`, all 5 lifecycle states,
 * and visible text status labels on every indicator.
 */
export function AccountSettingsRoute({
  buildInfo = UI_BUILD_INFO,
  forcedState,
  onCopyDiagnostics,
}: AccountSettingsRouteProps = {}) {
  const api = useApiClient();
  const auth = useAuth();
  const online = useOnlineStatus();
  const navigate = useNavigate();
  const queryClient = useQueryClient();
  const { permissionsLoaded, hasPermission } = usePermissions();

  const canReadSelf = hasPermission('self', 'read');
  const canReadStorage = hasPermission('storage', 'read');
  const canReadMfa = hasPermission('mfa_policy', 'read');
  const canAdminMfa = hasPermission('mfa_policy', 'admin');
  const canReadTokenPolicy = hasPermission('token_policy', 'read');

  const [theme, setTheme] = useState<ShellTheme>(() => readDocumentTheme());
  const [aboutOpen, setAboutOpen] = useState(false);
  const [activeWebPushTokenId, setActiveWebPushTokenId] = useState<string | null>(null);
  const [feedback, setFeedback] = useState<{
    tone: StatusTone;
    label: string;
    message: string;
  } | null>(null);

  // CR-009 MFA site policy editor state
  const [mfaDomain, setMfaDomain] = useState('apple.com');
  const [preferLocalHostProfile, setPreferLocalHostProfile] = useState(true);
  const [allowMailOtp, setAllowMailOtp] = useState(false);
  const [allowSmsOtp, setAllowSmsOtp] = useState(false);

  useEffect(() => {
    if (typeof document !== 'undefined') {
      document.documentElement.dataset.theme = theme;
    }
  }, [theme]);

  const primaryQueriesEnabled =
    forcedState === undefined && permissionsLoaded && canReadSelf && online;

  const profileQuery = useQuery({
    queryKey: SETTINGS_PROFILE_KEY,
    enabled: primaryQueriesEnabled,
    queryFn: ({ signal }) => fetchSettingsProfile(api, signal),
  });

  const endpointsQuery = useQuery({
    queryKey: SETTINGS_ENDPOINTS_KEY,
    enabled: primaryQueriesEnabled,
    queryFn: ({ signal }) => fetchNotificationEndpoints(api, signal),
  });

  const accountId = auth.user?.accountId ?? '';
  const accountQuery = useQuery({
    queryKey: settingsAccountKey(accountId),
    enabled: primaryQueriesEnabled && accountId !== '',
    queryFn: ({ signal }) => fetchSettingsAccount(api, accountId, signal),
  });

  const storageQuery = useQuery({
    queryKey: SETTINGS_STORAGE_KEY,
    enabled: primaryQueriesEnabled && canReadStorage,
    queryFn: ({ signal }) => fetchStorageSummaryOptional(api, signal),
  });

  const mfaPoliciesQuery = useQuery({
    queryKey: SETTINGS_MFA_POLICIES_KEY,
    enabled: primaryQueriesEnabled && canReadMfa,
    queryFn: ({ signal }) => fetchMfaSitePoliciesOptional(api, signal),
  });

  const endpoints = endpointsQuery.data ?? [];
  const webEndpoint = endpoints.find(
    (ep) => ep.endpoint_kind === 'web' && ep.push_registered && Boolean(ep.push_token_id),
  );
  const currentPushTokenId = activeWebPushTokenId ?? webEndpoint?.push_token_id ?? null;
  const webPushEnabled = currentPushTokenId !== null;

  const pushMutation = useMutation({
    mutationFn: async (currentlyEnabled: boolean) => {
      if (currentlyEnabled && currentPushTokenId) {
        await deleteWebPushEndpoint(api, currentPushTokenId);
        return { enabled: false, tokenId: null as string | null };
      }
      const created = await registerWebPushEndpoint(api, {
        token: `web-push-${Date.now().toString(36)}`,
        deviceName: 'Web Browser',
        appVersion: buildInfo.version,
      });
      return { enabled: true, tokenId: created.id };
    },
    onSuccess: (res) => {
      setActiveWebPushTokenId(res.tokenId);
      void queryClient.invalidateQueries({ queryKey: SETTINGS_ENDPOINTS_KEY });
      setFeedback({
        tone: 'ok',
        label: res.enabled ? 'Push enabled' : 'Push disabled',
        message: res.enabled
          ? 'Web Push notifications registered for this browser endpoint.'
          : 'Web Push registration removed for this browser endpoint.',
      });
    },
    onError: (err) => {
      setFeedback({
        tone: 'error',
        label: 'Push update failed',
        message: err instanceof Error ? err.message : 'Unable to update web push registration.',
      });
    },
  });

  const logoutMutation = useMutation({
    mutationFn: async () => {
      await auth.logout();
    },
    onSuccess: () => {
      void navigate({ to: '/login', search: {} });
    },
    onError: (err) => {
      setFeedback({
        tone: 'error',
        label: 'Sign out failed',
        message: err instanceof Error ? err.message : 'Unable to sign out.',
      });
    },
  });

  const mfaPolicyMutation = useMutation({
    mutationFn: async () =>
      upsertMfaSitePolicy(api, {
        domain: mfaDomain.trim().toLowerCase(),
        prefer_local_host_profile: preferLocalHostProfile,
        allow_mail_otp_match: allowMailOtp,
        allow_sms_otp_match: allowSmsOtp,
      }),
    onSuccess: (saved: MFASitePolicy) => {
      void queryClient.invalidateQueries({ queryKey: SETTINGS_MFA_POLICIES_KEY });
      setFeedback({
        tone: 'ok',
        label: 'MFA policy saved',
        message: `Saved MFA defaults for ${saved.domain} (prefer local host profile: ${saved.prefer_local_host_profile ? 'on' : 'off'}).`,
      });
    },
    onError: (err) => {
      setFeedback({
        tone: 'error',
        label: 'MFA save failed',
        message: err instanceof Error ? err.message : 'Unable to save MFA site policy.',
      });
    },
  });

  const handleCycleTheme = () => {
    const next = THEME_CYCLE[(THEME_CYCLE.indexOf(theme) + 1) % THEME_CYCLE.length] ?? 'dark';
    setTheme(next);
    setFeedback({
      tone: 'ok',
      label: 'Theme updated',
      message: `Appearance switched to ${themeLabel(next)}.`,
    });
  };

  const handleSaveMfaPolicy = (event: FormEvent) => {
    event.preventDefault();
    if (!mfaDomain.trim()) {
      setFeedback({
        tone: 'error',
        label: 'Invalid domain',
        message: 'Enter a domain such as apple.com or facebook.com.',
      });
      return;
    }
    mfaPolicyMutation.mutate();
  };

  const handleRetry = () => {
    void Promise.all([
      profileQuery.refetch(),
      endpointsQuery.refetch(),
      accountId ? accountQuery.refetch() : Promise.resolve(),
    ]);
  };

  if (forcedState === undefined && permissionsLoaded && !canReadSelf) {
    return (
      <section data-testid="screen-settings" className="space-y-4">
        <div data-testid="shell-forbidden">
          <ScreenState
            state="error"
            errorMessage="You do not have permission to view account settings (missing self:read)."
          />
        </div>
      </section>
    );
  }

  const profile = profileQuery.data;
  const primaryError = profileQuery.error ?? endpointsQuery.error;

  const resolvedState: ScreenLifecycleState = (() => {
    if (forcedState !== undefined) return forcedState;
    if (!online) return 'offline';
    if (!permissionsLoaded || profileQuery.isPending || endpointsQuery.isPending) return 'loading';
    if (profileQuery.isError || endpointsQuery.isError) return 'error';
    if (!profile && !auth.user) return 'empty';
    return 'ready';
  })();

  const headerTone: StatusTone =
    resolvedState === 'ready'
      ? 'ok'
      : resolvedState === 'offline'
        ? 'warn'
        : resolvedState === 'error'
          ? 'error'
          : resolvedState === 'loading'
            ? 'info'
            : 'idle';

  const headerLabel =
    resolvedState === 'ready'
      ? 'Ready'
      : resolvedState === 'offline'
        ? 'Offline'
        : resolvedState === 'error'
          ? 'Error'
          : resolvedState === 'loading'
            ? 'Loading'
            : 'Empty';

  return (
    <section data-testid="screen-settings" className="space-y-4">
      <header className="flex flex-wrap items-start justify-between gap-3">
        <div>
          <h1 className="m-0 text-xl font-semibold">Account and settings</h1>
          <p className="mt-1 text-sm" style={{ color: 'var(--hugo-ink-secondary)' }}>
            Profile shortcut, human notification endpoints, appearance theme, storage, MFA defaults, build info, and sign out.
          </p>
        </div>
        <div className="flex flex-wrap items-center gap-2">
          <StatusPill tone={headerTone} label={headerLabel} data-testid="settings-status-pill" />
          <Link
            to="/settings/profile"
            data-testid="settings-open-profile"
            className="hugo-focus-ring hugo-transition inline-flex items-center border px-3 py-1.5 text-sm font-medium"
            style={{
              borderColor: 'var(--hugo-fill-border-strong)',
              backgroundColor: 'var(--hugo-fill-control)',
              color: 'var(--hugo-ink-primary)',
              borderRadius: 'var(--hugo-radius-md)',
            }}
          >
            Profile &amp; active tokens
          </Link>
        </div>
      </header>

      {feedback && (
        <Card data-testid="settings-feedback" role="status">
          <div className="flex flex-wrap items-center gap-2 text-sm">
            <StatusPill tone={feedback.tone} label={feedback.label} />
            <span>{feedback.message}</span>
          </div>
        </Card>
      )}

      <ScreenState
        state={resolvedState}
        emptyTitle="Account settings unavailable"
        emptyDescription="No active user profile was returned for the current session."
        errorMessage={
          primaryError instanceof Error ? primaryError.message : 'Unable to load account settings.'
        }
        onRetry={handleRetry}
        retryTestId="settings-retry"
      >
        {resolvedState === 'offline' ? (
          <div className="pt-2">
            <Button type="button" size="sm" data-testid="settings-retry" onClick={handleRetry}>
              Retry connection
            </Button>
          </div>
        ) : (
          <div className="grid grid-cols-1 gap-4 lg:grid-cols-2">
            {/* Account & Profile Summary */}
            <Card data-testid="settings-account-card">
              <CardHeader>
                <CardTitle>Signed-in identity</CardTitle>
                <CardDescription>
                  Canonical workspace account and profile metadata.
                </CardDescription>
              </CardHeader>
              <CardContent className="space-y-3 text-sm">
                <dl className="m-0 space-y-2">
                  <div className="flex justify-between gap-4">
                    <dt style={{ color: 'var(--hugo-ink-secondary)' }}>Display name</dt>
                    <dd className="m-0 font-medium">
                      {profile?.display_name ?? auth.user?.name ?? '—'}
                    </dd>
                  </div>
                  <div className="flex justify-between gap-4">
                    <dt style={{ color: 'var(--hugo-ink-secondary)' }}>Email</dt>
                    <dd className="m-0 font-mono text-xs">
                      {profile?.email ?? auth.user?.email ?? '—'}
                    </dd>
                  </div>
                  <div className="flex justify-between gap-4">
                    <dt style={{ color: 'var(--hugo-ink-secondary)' }}>Account</dt>
                    <dd className="m-0">
                      {accountQuery.data?.name ?? accountQuery.data?.slug ?? accountId ?? '—'}
                    </dd>
                  </div>
                  <div className="flex justify-between gap-4">
                    <dt style={{ color: 'var(--hugo-ink-secondary)' }}>Plan</dt>
                    <dd className="m-0 font-mono text-xs">{accountQuery.data?.plan_id ?? '—'}</dd>
                  </div>
                </dl>
                <div className="flex flex-wrap items-center gap-2 pt-2">
                  {canReadTokenPolicy && (
                    <Link
                      to="/portal/token-policies"
                      data-testid="settings-open-token-policies"
                      className="hugo-focus-ring hugo-transition inline-flex items-center border px-3 py-1.5 text-xs font-medium"
                      style={{
                        borderColor: 'var(--hugo-fill-border-strong)',
                        backgroundColor: 'var(--hugo-fill-control)',
                        color: 'var(--hugo-ink-primary)',
                        borderRadius: 'var(--hugo-radius-md)',
                      }}
                    >
                      Token lifetime policies
                    </Link>
                  )}
                  <PermissionGate require={{ obj: 'self', act: 'write' }}>
                    <Button
                      type="button"
                      variant="danger"
                      size="sm"
                      data-testid="settings-logout"
                      disabled={logoutMutation.isPending}
                      onClick={() => logoutMutation.mutate()}
                    >
                      {logoutMutation.isPending ? 'Signing out…' : 'Sign out'}
                    </Button>
                  </PermissionGate>
                </div>
              </CardContent>
            </Card>

            {/* Appearance & About HuGo */}
            <Card data-testid="settings-appearance-card">
              <CardHeader>
                <CardTitle>Appearance &amp; build info</CardTitle>
                <CardDescription>
                  Switch design tokens theme or inspect stamped 5-part build metadata.
                </CardDescription>
              </CardHeader>
              <CardContent className="space-y-4">
                <div className="flex flex-wrap items-center justify-between gap-3">
                  <div>
                    <div className="text-sm font-medium">Color theme</div>
                    <div className="text-xs" style={{ color: 'var(--hugo-ink-secondary)' }}>
                      Current theme: <span data-testid="settings-theme-value">{themeLabel(theme)}</span>
                    </div>
                  </div>
                  <Button
                    type="button"
                    variant="default"
                    data-testid="settings-theme"
                    onClick={handleCycleTheme}
                  >
                    Theme: {themeLabel(theme)}
                  </Button>
                </div>

                <div
                  className="flex flex-wrap items-center justify-between gap-3 border-t pt-3"
                  style={{ borderColor: 'var(--hugo-fill-border)' }}
                >
                  <div>
                    <div className="text-sm font-medium">About HuGo</div>
                    <div className="font-mono text-xs" style={{ color: 'var(--hugo-ink-secondary)' }}>
                      v{buildInfo.version} · Build #{buildInfo.build}
                    </div>
                  </div>
                  <Button
                    type="button"
                    variant="default"
                    size="sm"
                    data-testid="settings-about-open"
                    onClick={() => setAboutOpen(true)}
                  >
                    About HuGo
                  </Button>
                </div>
              </CardContent>
            </Card>

            {/* Push & Human Notification Endpoints */}
            <Card data-testid="settings-push-card">
              <CardHeader>
                <div className="flex items-center justify-between gap-2">
                  <CardTitle>Human notification endpoints</CardTitle>
                  <StatusPill
                    tone={webPushEnabled ? 'ok' : 'idle'}
                    label={webPushEnabled ? 'Push enabled' : 'Push off'}
                    data-testid="settings-push-status"
                  />
                </div>
                <CardDescription>
                  Urgent approvals and re-auth notifications route only to human-attended endpoints (web, iOS, macOS, Windows, Android).
                </CardDescription>
              </CardHeader>
              <CardContent className="space-y-3">
                <PermissionGate
                  require={{ obj: 'self', act: 'write' }}
                  fallback={
                    <p className="m-0 text-xs" style={{ color: 'var(--hugo-ink-secondary)' }}>
                      Read-only session: push registration requires self:write.
                    </p>
                  }
                >
                  <Button
                    type="button"
                    variant={webPushEnabled ? 'default' : 'primary'}
                    data-testid="settings-push-toggle"
                    disabled={!online || pushMutation.isPending}
                    onClick={() => pushMutation.mutate(webPushEnabled)}
                  >
                    {pushMutation.isPending
                      ? 'Updating push…'
                      : webPushEnabled
                        ? 'Disable web push'
                        : 'Enable web push'}
                  </Button>
                </PermissionGate>

                {endpoints.length > 0 && (
                  <ul className="m-0 list-none space-y-1.5 p-0 text-xs">
                    {endpoints.map((ep, idx) => (
                      <li
                        key={ep.push_token_id ?? ep.device_id ?? `ep-${idx}`}
                        className="flex flex-wrap items-center justify-between gap-2 border-t pt-1.5"
                        style={{ borderColor: 'var(--hugo-fill-border)' }}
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
              </CardContent>
            </Card>

            {/* CR-009: Storage & Cache Summary + MFA Site Policies */}
            <Card data-testid="settings-storage-mfa-card">
              <CardHeader>
                <CardTitle>Storage &amp; MFA site-policy defaults</CardTitle>
                <CardDescription>
                  Protected local browser auth profiles and per-site MFA broker preferences (CR-009).
                </CardDescription>
              </CardHeader>
              <CardContent className="space-y-4">
                {canReadStorage && (
                  <div
                    className="flex flex-wrap items-center justify-between gap-3 border-b pb-3"
                    style={{ borderColor: 'var(--hugo-fill-border)' }}
                  >
                    <div className="text-xs">
                      <div className="text-sm font-medium">Storage &amp; Local Cache</div>
                      <div style={{ color: 'var(--hugo-ink-secondary)' }}>
                        {storageQuery.data
                          ? `${formatBytes(storageQuery.data.local_cache_bytes)} cached / ${formatBytes(storageQuery.data.cache_cap_bytes)} cap · Auth profiles protected`
                          : 'Manage cloud vs host storage tiers and local cache caps.'}
                      </div>
                    </div>
                    <Button
                      type="button"
                      variant="default"
                      size="sm"
                      data-testid="settings-open-storage"
                      onClick={() => void navigate({ to: '/storage' as never })}
                    >
                      Open storage
                    </Button>
                  </div>
                )}

                <PermissionGate
                  require={{ obj: 'mfa_policy', act: 'admin' }}
                  fallback={
                    <p className="m-0 text-xs" style={{ color: 'var(--hugo-ink-secondary)' }}>
                      {mfaPoliciesQuery.data && mfaPoliciesQuery.data.length > 0
                        ? `${mfaPoliciesQuery.data.length} MFA site policies configured (read-only).`
                        : 'MFA site-policy editing requires mfa_policy:admin.'}
                    </p>
                  }
                >
                  <form onSubmit={handleSaveMfaPolicy} className="space-y-3">
                    <div className="flex flex-col gap-1">
                      <label
                        htmlFor="settings-mfa-domain"
                        style={{
                          color: 'var(--hugo-ink-secondary)',
                          fontSize: 'var(--hugo-type-caption-size)',
                        }}
                      >
                        Site domain
                      </label>
                      <Input
                        id="settings-mfa-domain"
                        placeholder="apple.com or facebook.com"
                        data-testid="settings-mfa-domain"
                        value={mfaDomain}
                        onChange={(e) => setMfaDomain(e.target.value)}
                      />
                    </div>
                    <div className="flex flex-col gap-2">
                      <Switch
                        label="Prefer local host browser profile"
                        data-testid="settings-mfa-prefer-local"
                        checked={preferLocalHostProfile}
                        onCheckedChange={setPreferLocalHostProfile}
                      />
                      <Switch
                        label="Allow mail OTP match"
                        data-testid="settings-mfa-mail-otp"
                        checked={allowMailOtp}
                        onCheckedChange={setAllowMailOtp}
                      />
                      <Switch
                        label="Allow SMS OTP match"
                        data-testid="settings-mfa-sms-otp"
                        checked={allowSmsOtp}
                        onCheckedChange={setAllowSmsOtp}
                      />
                    </div>
                    <Button
                      type="submit"
                      size="sm"
                      data-testid="settings-mfa-policy-save"
                      disabled={!online || !canAdminMfa || mfaPolicyMutation.isPending}
                    >
                      {mfaPolicyMutation.isPending ? 'Saving MFA policy…' : 'Save MFA policy'}
                    </Button>
                  </form>
                </PermissionGate>
              </CardContent>
            </Card>
          </div>
        )}
      </ScreenState>

      <AboutHugoDialog
        open={aboutOpen}
        onOpenChange={setAboutOpen}
        buildInfo={buildInfo}
        onCopy={onCopyDiagnostics}
      />
    </section>
  );
}
