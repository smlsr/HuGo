import { useEffect, useState, type FormEvent } from 'react';
import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query';
import {
  createIdempotencyKey,
  useApiClient,
  type components,
} from '../../app/api';
import { useOnlineStatus, usePermissions } from '../../app/auth';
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
} from '../../components/ui';

export type UserProfile = components['schemas']['UserProfile'];
export type UserProfileUpdateRequest = components['schemas']['UserProfileUpdateRequest'];
export type LinkedAuthMethod = components['schemas']['LinkedAuthMethod'];
export type UserTokenSummary = components['schemas']['UserTokenSummary'];
export type ReauthRequest = components['schemas']['ReauthRequest'];
export type TokenClass = components['schemas']['TokenClass'];
export type OidcProviderPreset = components['schemas']['OidcProviderPreset'];
export type ReauthDecision = components['schemas']['ReauthDecision'];

export const PROFILE_QUERY_KEY = ['me', 'profile'] as const;
export const AUTH_METHODS_QUERY_KEY = ['me', 'auth-methods'] as const;
export const TOKENS_QUERY_KEY = ['me', 'tokens'] as const;
export const REAUTH_REQUESTS_QUERY_KEY = ['me', 'reauth-requests'] as const;

interface ProfileFormValues {
  displayName: string;
  firstName: string;
  lastName: string;
  age: string;
  phoneNumber: string;
  avatarUrl: string;
  locale: string;
  timezone: string;
  bio: string;
  jobTitle: string;
  reauthAlerts: boolean;
  approvalAlerts: boolean;
  systemAlerts: boolean;
  quietHoursStart: string;
  quietHoursEnd: string;
}

function formValuesFromProfile(profile: UserProfile): ProfileFormValues {
  return {
    displayName: profile.display_name ?? '',
    firstName: profile.first_name ?? '',
    lastName: profile.last_name ?? '',
    age: typeof profile.age === 'number' ? String(profile.age) : '',
    phoneNumber: profile.phone_number ?? '',
    avatarUrl: profile.avatar_url ?? '',
    locale: profile.locale ?? '',
    timezone: profile.timezone ?? '',
    bio: profile.bio ?? '',
    jobTitle: profile.job_title ?? '',
    reauthAlerts: profile.notification_preferences?.reauth_alerts ?? true,
    approvalAlerts: profile.notification_preferences?.approval_alerts ?? true,
    systemAlerts: profile.notification_preferences?.system_alerts ?? true,
    quietHoursStart: profile.notification_preferences?.quiet_hours_start ?? '',
    quietHoursEnd: profile.notification_preferences?.quiet_hours_end ?? '',
  };
}

function tokenClassLabel(tokenClass: TokenClass): string {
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
    default: {
      const _exhaustive: never = tokenClass;
      return _exhaustive;
    }
  }
}

function providerPresetLabel(preset: OidcProviderPreset): string {
  switch (preset) {
    case 'google':
      return 'Google';
    case 'entra':
      return 'Microsoft Entra';
    case 'okta':
      return 'Okta';
    case 'custom':
      return 'OIDC';
    case 'fake':
      return 'Local Fake OIDC';
    default: {
      const _exhaustive: never = preset;
      return _exhaustive;
    }
  }
}

function extractProblemDetail(error: unknown, fallback: string): string {
  if (error && typeof error === 'object') {
    const rec = error as Record<string, unknown>;
    if (typeof rec.detail === 'string' && rec.detail.trim() !== '') {
      return rec.detail;
    }
    if (typeof rec.title === 'string' && rec.title.trim() !== '') {
      return rec.title;
    }
    if (typeof rec.message === 'string' && rec.message.trim() !== '') {
      return rec.message;
    }
  }
  return fallback;
}

export interface SettingsProfileScreenProps {
  /** Optional override used in tests or Storybook to force a lifecycle state. */
  forcedState?: ScreenLifecycleState;
}

/**
 * S44 — User Profile, Linked Auth & Active Tokens (`/settings/profile`).
 *
 * Enforces:
 * - Canonical login `email` is read-only (`profile-email-readonly`).
 * - Write controls are gated strictly by Casbin `self:write` from `getMyPermissions`.
 * - All five screen states (`loading`, `empty`, `error`, `ready`, `offline`) with
 *   explicit text status labels via `ScreenState` and `StatusPill`.
 */
export function SettingsProfileScreen({ forcedState }: SettingsProfileScreenProps = {}) {
  const api = useApiClient();
  const queryClient = useQueryClient();
  const online = useOnlineStatus();
  const { permissionsLoaded, hasPermission } = usePermissions();

  const canReadSelf = hasPermission('self', 'read');
  const canWriteSelf = hasPermission('self', 'write');
  const canWritePassword = hasPermission('profile', 'write');

  const [form, setForm] = useState<ProfileFormValues>({
    displayName: '',
    firstName: '',
    lastName: '',
    age: '',
    phoneNumber: '',
    avatarUrl: '',
    locale: '',
    timezone: '',
    bio: '',
    jobTitle: '',
    reauthAlerts: true,
    approvalAlerts: true,
    systemAlerts: true,
    quietHoursStart: '',
    quietHoursEnd: '',
  });
  const [currentPassword, setCurrentPassword] = useState('');
  const [newPassword, setNewPassword] = useState('');
  const [confirmPassword, setConfirmPassword] = useState('');
  const [passwordFeedback, setPasswordFeedback] = useState<{
    tone: 'ok' | 'error';
    label: string;
    message: string;
  } | null>(null);
  const [feedback, setFeedback] = useState<{
    tone: 'ok' | 'error';
    label: string;
    message: string;
  } | null>(null);

  const queriesEnabled = forcedState === undefined && permissionsLoaded && canReadSelf;

  const profileQuery = useQuery({
    queryKey: PROFILE_QUERY_KEY,
    enabled: queriesEnabled,
    queryFn: async ({ signal }) => {
      const { data, error, response } = await api.GET('/api/v1/me/profile', { signal });
      if (error || !response.ok) {
        throw new Error(extractProblemDetail(error, `Failed to load profile (${response.status}).`));
      }
      return data ?? null;
    },
  });

  const authMethodsQuery = useQuery({
    queryKey: AUTH_METHODS_QUERY_KEY,
    enabled: queriesEnabled,
    queryFn: async ({ signal }) => {
      const { data, error, response } = await api.GET('/api/v1/me/auth-methods', { signal });
      if (error || !response.ok) {
        throw new Error(
          extractProblemDetail(error, `Failed to load linked auth methods (${response.status}).`),
        );
      }
      return data?.items ?? [];
    },
  });

  const tokensQuery = useQuery({
    queryKey: TOKENS_QUERY_KEY,
    enabled: queriesEnabled,
    queryFn: async ({ signal }) => {
      const { data, error, response } = await api.GET('/api/v1/me/tokens', {
        params: { query: { limit: 50 } },
        signal,
      });
      if (error || !response.ok) {
        throw new Error(
          extractProblemDetail(error, `Failed to load active sessions (${response.status}).`),
        );
      }
      return data?.items ?? [];
    },
  });

  const reauthQuery = useQuery({
    queryKey: REAUTH_REQUESTS_QUERY_KEY,
    enabled: queriesEnabled,
    queryFn: async ({ signal }) => {
      const { data, error, response } = await api.GET('/api/v1/auth/reauth/requests', {
        params: { query: { limit: 25 } },
        signal,
      });
      // Re-auth queue is delivered by parallel ticket CAP-TOKEN-POLICIES; treat 404/501 gracefully.
      if (response.status === 404 || response.status === 501) {
        return [] as ReauthRequest[];
      }
      if (error || !response.ok) {
        throw new Error(
          extractProblemDetail(error, `Failed to load re-authorization requests (${response.status}).`),
        );
      }
      return data?.items ?? [];
    },
  });

  useEffect(() => {
    if (profileQuery.data) {
      setForm(formValuesFromProfile(profileQuery.data));
    }
  }, [profileQuery.data]);

  const saveMutation = useMutation({
    mutationFn: async (body: UserProfileUpdateRequest) => {
      const { data, error, response } = await api.PATCH('/api/v1/me/profile', {
        params: {
          header: {
            'Idempotency-Key': createIdempotencyKey('profile-save'),
          },
        },
        body,
      });
      if (error || !response.ok || !data) {
        throw new Error(extractProblemDetail(error, `Unable to save profile (${response.status}).`));
      }
      return data;
    },
    onSuccess: (updated) => {
      queryClient.setQueryData(PROFILE_QUERY_KEY, updated);
      setForm(formValuesFromProfile(updated));
      setFeedback({
        tone: 'ok',
        label: 'Saved',
        message: 'Profile changes saved.',
      });
    },
    onError: (err) => {
      setFeedback({
        tone: 'error',
        label: 'Save failed',
        message: extractProblemDetail(err, 'Unable to save profile changes.'),
      });
    },
  });

  const revokeTokenMutation = useMutation({
    mutationFn: async (tokenId: string) => {
      const { error, response } = await api.DELETE('/api/v1/me/tokens/{tokenId}', {
        params: {
          path: { tokenId },
          header: {
            'Idempotency-Key': createIdempotencyKey('token-revoke'),
          },
        },
      });
      if (error || (!response.ok && response.status !== 204)) {
        throw new Error(extractProblemDetail(error, `Unable to revoke token (${response.status}).`));
      }
      return tokenId;
    },
    onSuccess: (revokedId) => {
      queryClient.setQueryData<UserTokenSummary[]>(TOKENS_QUERY_KEY, (prev) =>
        (prev ?? []).filter((item) => item.id !== revokedId),
      );
      setFeedback({
        tone: 'ok',
        label: 'Revoked',
        message: 'Session token revoked.',
      });
    },
    onError: (err) => {
      setFeedback({
        tone: 'error',
        label: 'Revoke failed',
        message: extractProblemDetail(err, 'Unable to revoke session token.'),
      });
    },
  });

  const reauthDecisionMutation = useMutation({
    mutationFn: async ({
      requestId,
      decision,
    }: {
      requestId: string;
      decision: ReauthDecision;
    }) => {
      const { data, error, response } = await api.POST(
        '/api/v1/auth/reauth/requests/{requestId}/approve',
        {
          params: {
            path: { requestId },
            header: {
              'Idempotency-Key': createIdempotencyKey(`reauth-${decision}`),
            },
          },
          body: { decision },
        },
      );
      if (error || !response.ok) {
        throw new Error(
          extractProblemDetail(error, `Unable to ${decision} re-auth request (${response.status}).`),
        );
      }
      return { requestId, decision, data };
    },
    onSuccess: ({ requestId, decision }) => {
      queryClient.setQueryData<ReauthRequest[]>(REAUTH_REQUESTS_QUERY_KEY, (prev) =>
        (prev ?? []).filter((item) => item.id !== requestId),
      );
      setFeedback({
        tone: 'ok',
        label: decision === 'approve' ? 'Approved' : 'Denied',
        message:
          decision === 'approve'
            ? 'Re-authorization request approved.'
            : 'Re-authorization request denied.',
      });
    },
    onError: (err) => {
      setFeedback({
        tone: 'error',
        label: 'Action failed',
        message: extractProblemDetail(err, 'Unable to update re-authorization request.'),
      });
    },
  });

  const passwordMutation = useMutation({
    mutationFn: async (body: components['schemas']['ChangeMyPasswordRequest']) => {
      const { data, error, response } = await api.PUT('/api/v1/me/password', {
        body,
      });
      if (error || !response.ok || !data) {
        throw new Error(
          extractProblemDetail(error, `Unable to update password (${response.status}).`),
        );
      }
      return data;
    },
    onSuccess: () => {
      setCurrentPassword('');
      setNewPassword('');
      setConfirmPassword('');
      queryClient.setQueryData<UserProfile | null>(PROFILE_QUERY_KEY, (prev) =>
        prev ? { ...prev, has_password: true } : prev,
      );
      void queryClient.invalidateQueries({ queryKey: PROFILE_QUERY_KEY });
      setPasswordFeedback({
        tone: 'ok',
        label: 'Password saved',
        message: 'Your account password is set. You can now sign in with email and password.',
      });
    },
    onError: (err) => {
      setPasswordFeedback({
        tone: 'error',
        label: 'Password failed',
        message: extractProblemDetail(err, 'Unable to update account password.'),
      });
    },
  });

  function handleSaveSubmit(event: FormEvent<HTMLFormElement>) {
    event.preventDefault();
    if (!canWriteSelf || !online) {
      return;
    }
    setFeedback(null);
    const trimmedFirst = form.firstName.trim();
    const trimmedLast = form.lastName.trim();
    const trimmedPhone = form.phoneNumber.trim();
    const parsedAge = Number.parseInt(form.age.trim(), 10);
    if (!trimmedFirst) {
      setFeedback({
        tone: 'error',
        label: 'Validation failed',
        message: 'First name is required.',
      });
      return;
    }
    if (!trimmedLast) {
      setFeedback({
        tone: 'error',
        label: 'Validation failed',
        message: 'Last name is required.',
      });
      return;
    }
    if (!Number.isInteger(parsedAge) || parsedAge < 13 || parsedAge > 150) {
      setFeedback({
        tone: 'error',
        label: 'Validation failed',
        message: 'Age is required and must be between 13 and 150.',
      });
      return;
    }
    if (!trimmedPhone) {
      setFeedback({
        tone: 'error',
        label: 'Validation failed',
        message: 'Phone number is required.',
      });
      return;
    }
    const payload: UserProfileUpdateRequest = {
      display_name: form.displayName.trim(),
      first_name: trimmedFirst,
      last_name: trimmedLast,
      age: parsedAge,
      phone_number: trimmedPhone,
      avatar_url: form.avatarUrl.trim(),
      locale: form.locale.trim(),
      timezone: form.timezone.trim(),
      bio: form.bio.trim(),
      job_title: form.jobTitle.trim(),
      notification_preferences: {
        reauth_alerts: form.reauthAlerts,
        approval_alerts: form.approvalAlerts,
        system_alerts: form.systemAlerts,
        quiet_hours_start: form.quietHoursStart.trim() || undefined,
        quiet_hours_end: form.quietHoursEnd.trim() || undefined,
      },
    };
    saveMutation.mutate(payload);
  }

  function handlePasswordSubmit(event: FormEvent<HTMLFormElement>) {
    event.preventDefault();
    if (!canWritePassword || !online) {
      return;
    }
    setPasswordFeedback(null);
    if (newPassword.length < 12) {
      setPasswordFeedback({
        tone: 'error',
        label: 'Validation failed',
        message: 'New password must be at least 12 characters.',
      });
      return;
    }
    if (newPassword !== confirmPassword) {
      setPasswordFeedback({
        tone: 'error',
        label: 'Validation failed',
        message: 'Password confirmation does not match.',
      });
      return;
    }
    const hasExistingPassword = Boolean(profileQuery.data?.has_password);
    if (hasExistingPassword && !currentPassword) {
      setPasswordFeedback({
        tone: 'error',
        label: 'Validation failed',
        message: 'Current password is required to change an existing password.',
      });
      return;
    }
    passwordMutation.mutate({
      ...(hasExistingPassword ? { current_password: currentPassword } : {}),
      new_password: newPassword,
    });
  }

  function handleRetryAll() {
    void Promise.all([
      profileQuery.refetch(),
      authMethodsQuery.refetch(),
      tokensQuery.refetch(),
      reauthQuery.refetch(),
    ]);
  }

  if (forcedState === undefined && permissionsLoaded && !canReadSelf) {
    return (
      <section data-testid="screen-settings-profile" className="space-y-4">
        <div data-testid="shell-forbidden">
          <ScreenState
            state="error"
            errorMessage="You do not have permission to view your profile."
          />
        </div>
      </section>
    );
  }

  let lifecycle: ScreenLifecycleState = 'ready';
  let errorMessage: string | undefined;

  const corePending =
    !permissionsLoaded ||
    profileQuery.isPending ||
    authMethodsQuery.isPending ||
    tokensQuery.isPending;
  const coreError = profileQuery.isError
    ? {
        error: profileQuery.error,
        fallback: 'Unable to load profile information.',
      }
    : authMethodsQuery.isError
      ? {
          error: authMethodsQuery.error,
          fallback: 'Unable to load linked auth methods.',
        }
      : tokensQuery.isError
        ? {
            error: tokensQuery.error,
            fallback: 'Unable to load active sessions.',
          }
        : null;
  const hasAllCoreData =
    profileQuery.data !== undefined &&
    authMethodsQuery.data !== undefined &&
    tokensQuery.data !== undefined;

  if (forcedState !== undefined) {
    lifecycle = forcedState;
    if (forcedState === 'error') {
      errorMessage = 'Unable to load profile information.';
    }
  } else if (!online && !hasAllCoreData) {
    lifecycle = 'offline';
  } else if (coreError !== null) {
    lifecycle = 'error';
    errorMessage = extractProblemDetail(coreError.error, coreError.fallback);
  } else if (corePending) {
    lifecycle = 'loading';
  } else if (!profileQuery.data) {
    lifecycle = 'empty';
  } else if (!online) {
    lifecycle = 'offline';
  }

  const profile = profileQuery.data;
  const authMethods = authMethodsQuery.data ?? [];
  const tokens = tokensQuery.data ?? [];
  const reauthRequests = (reauthQuery.data ?? []).filter((r) => r.status === 'pending');

  const headerStatus =
    lifecycle === 'offline'
      ? { tone: 'warn' as const, label: 'Offline' }
      : lifecycle === 'error'
        ? { tone: 'error' as const, label: 'Error' }
        : lifecycle === 'loading'
          ? { tone: 'info' as const, label: 'Loading' }
          : lifecycle === 'empty'
            ? { tone: 'idle' as const, label: 'Empty' }
            : { tone: 'ok' as const, label: 'Ready' };

  return (
    <section
      data-testid="screen-settings-profile"
      className="mx-auto w-full max-w-4xl space-y-6"
    >
      <header className="flex flex-wrap items-start justify-between gap-3">
        <div>
          <h1 className="m-0 text-xl font-semibold">User Profile &amp; Active Tokens</h1>
          <p className="mt-1 text-sm" style={{ color: 'var(--hugo-ink-secondary)' }}>
            Manage your profile metadata, linked identity providers, active sessions, and pending
            re-authorization prompts.
          </p>
        </div>
        <StatusPill
          data-testid="profile-status-pill"
          tone={headerStatus.tone}
          label={headerStatus.label}
        />
      </header>

      {feedback !== null && (
        <div
          data-testid="profile-feedback"
          role={feedback.tone === 'error' ? 'alert' : 'status'}
          className="flex items-center gap-3 border px-4 py-3"
          style={{
            borderColor: 'var(--hugo-fill-border)',
            backgroundColor: 'var(--hugo-surface-panel)',
            borderRadius: 'var(--hugo-radius-md)',
          }}
        >
          <StatusPill tone={feedback.tone} label={feedback.label} />
          <span className="text-sm">{feedback.message}</span>
        </div>
      )}

      <ScreenState
        state={lifecycle}
        emptyTitle="No profile found"
        emptyDescription="Your user profile has not been initialized yet."
        errorMessage={errorMessage}
        onRetry={handleRetryAll}
        retryTestId="profile-retry"
      >
        {profile && (
          <div className="space-y-6">
            <Card>
              <CardHeader>
                <div className="flex flex-wrap items-center justify-between gap-2">
                  <div>
                    <CardTitle>Profile Details</CardTitle>
                    <CardDescription>
                      Canonical login e-mail is managed by your verified identity provider and
                      cannot be edited here.
                    </CardDescription>
                  </div>
                  <StatusPill
                    tone={canWriteSelf ? 'ok' : 'idle'}
                    label={canWriteSelf ? 'Editable' : 'Read only'}
                  />
                </div>
              </CardHeader>
              <CardContent>
                <form className="space-y-4" onSubmit={handleSaveSubmit}>
                  <div className="grid grid-cols-1 gap-4 md:grid-cols-2">
                    <div className="space-y-1">
                      <label htmlFor="profile-email-readonly" className="block text-xs font-medium">
                        Login e-mail (read-only)
                      </label>
                      <Input
                        id="profile-email-readonly"
                        data-testid="profile-email-readonly"
                        type="email"
                        value={profile.email ?? ''}
                        readOnly
                        aria-readonly="true"
                      />
                    </div>
                    <div className="space-y-1">
                      <label htmlFor="profile-display-name" className="block text-xs font-medium">
                        Display name
                      </label>
                      <Input
                        id="profile-display-name"
                        data-testid="profile-display-name"
                        value={form.displayName}
                        disabled={!canWriteSelf || !online}
                        onChange={(e) =>
                          setForm((prev) => ({ ...prev, displayName: e.target.value }))
                        }
                      />
                    </div>
                    <div className="space-y-1">
                      <label htmlFor="profile-first-name" className="block text-xs font-medium">
                        First name *
                      </label>
                      <Input
                        id="profile-first-name"
                        data-testid="profile-first-name"
                        required
                        value={form.firstName}
                        disabled={!canWriteSelf || !online}
                        onChange={(e) =>
                          setForm((prev) => ({ ...prev, firstName: e.target.value }))
                        }
                      />
                    </div>
                    <div className="space-y-1">
                      <label htmlFor="profile-last-name" className="block text-xs font-medium">
                        Last name *
                      </label>
                      <Input
                        id="profile-last-name"
                        data-testid="profile-last-name"
                        required
                        value={form.lastName}
                        disabled={!canWriteSelf || !online}
                        onChange={(e) =>
                          setForm((prev) => ({ ...prev, lastName: e.target.value }))
                        }
                      />
                    </div>
                    <div className="space-y-1">
                      <label htmlFor="profile-age" className="block text-xs font-medium">
                        Age *
                      </label>
                      <Input
                        id="profile-age"
                        data-testid="profile-age"
                        type="number"
                        min={13}
                        max={150}
                        required
                        value={form.age}
                        disabled={!canWriteSelf || !online}
                        onChange={(e) => setForm((prev) => ({ ...prev, age: e.target.value }))}
                      />
                    </div>
                    <div className="space-y-1">
                      <label htmlFor="profile-phone-number" className="block text-xs font-medium">
                        Phone number *
                      </label>
                      <Input
                        id="profile-phone-number"
                        data-testid="profile-phone-number"
                        type="tel"
                        required
                        placeholder="+1 415-555-0101"
                        value={form.phoneNumber}
                        disabled={!canWriteSelf || !online}
                        onChange={(e) =>
                          setForm((prev) => ({ ...prev, phoneNumber: e.target.value }))
                        }
                      />
                    </div>
                    <div className="space-y-1">
                      <label htmlFor="profile-avatar-url" className="block text-xs font-medium">
                        Avatar URL
                      </label>
                      <Input
                        id="profile-avatar-url"
                        data-testid="profile-avatar-url"
                        value={form.avatarUrl}
                        disabled={!canWriteSelf || !online}
                        onChange={(e) =>
                          setForm((prev) => ({ ...prev, avatarUrl: e.target.value }))
                        }
                      />
                    </div>
                    <div className="space-y-1">
                      <label htmlFor="profile-job-title" className="block text-xs font-medium">
                        Job title
                      </label>
                      <Input
                        id="profile-job-title"
                        data-testid="profile-job-title"
                        value={form.jobTitle}
                        disabled={!canWriteSelf || !online}
                        onChange={(e) =>
                          setForm((prev) => ({ ...prev, jobTitle: e.target.value }))
                        }
                      />
                    </div>
                    <div className="space-y-1">
                      <label htmlFor="profile-locale" className="block text-xs font-medium">
                        Locale
                      </label>
                      <Input
                        id="profile-locale"
                        data-testid="profile-locale"
                        value={form.locale}
                        disabled={!canWriteSelf || !online}
                        onChange={(e) =>
                          setForm((prev) => ({ ...prev, locale: e.target.value }))
                        }
                      />
                    </div>
                    <div className="space-y-1">
                      <label htmlFor="profile-timezone" className="block text-xs font-medium">
                        Timezone
                      </label>
                      <Input
                        id="profile-timezone"
                        data-testid="profile-timezone"
                        value={form.timezone}
                        disabled={!canWriteSelf || !online}
                        onChange={(e) =>
                          setForm((prev) => ({ ...prev, timezone: e.target.value }))
                        }
                      />
                    </div>
                  </div>

                  <div className="space-y-1">
                    <label htmlFor="profile-bio" className="block text-xs font-medium">
                      Bio
                    </label>
                    <textarea
                      id="profile-bio"
                      data-testid="profile-bio"
                      rows={3}
                      value={form.bio}
                      disabled={!canWriteSelf || !online}
                      onChange={(e) => setForm((prev) => ({ ...prev, bio: e.target.value }))}
                      className="hugo-focus-ring w-full border px-3 py-2 text-sm disabled:opacity-50"
                      style={{
                        borderColor: 'var(--hugo-fill-border-strong)',
                        backgroundColor: 'var(--hugo-fill-control)',
                        color: 'var(--hugo-ink-primary)',
                        borderRadius: 'var(--hugo-radius-md)',
                      }}
                    />
                  </div>

                  <div className="space-y-3 pt-2">
                    <h2 className="m-0 text-sm font-semibold">Notification Preferences</h2>
                    <div className="flex flex-wrap gap-6">
                      <Switch
                        data-testid="profile-notif-reauth"
                        label="Re-authorization alerts"
                        checked={form.reauthAlerts}
                        disabled={!canWriteSelf || !online}
                        onCheckedChange={(checked) =>
                          setForm((prev) => ({ ...prev, reauthAlerts: checked }))
                        }
                      />
                      <Switch
                        data-testid="profile-notif-approval"
                        label="Approval alerts"
                        checked={form.approvalAlerts}
                        disabled={!canWriteSelf || !online}
                        onCheckedChange={(checked) =>
                          setForm((prev) => ({ ...prev, approvalAlerts: checked }))
                        }
                      />
                      <Switch
                        data-testid="profile-notif-system"
                        label="System alerts"
                        checked={form.systemAlerts}
                        disabled={!canWriteSelf || !online}
                        onCheckedChange={(checked) =>
                          setForm((prev) => ({ ...prev, systemAlerts: checked }))
                        }
                      />
                    </div>
                  </div>

                  {canWriteSelf && (
                    <div className="pt-2">
                      <Button
                        type="submit"
                        data-testid="profile-save"
                        disabled={saveMutation.isPending || !online}
                      >
                        {saveMutation.isPending ? 'Saving…' : 'Save profile'}
                      </Button>
                    </div>
                  )}
                </form>
              </CardContent>
            </Card>

            <Card data-testid="profile-password-card">
              <CardHeader>
                <div className="flex flex-wrap items-center justify-between gap-2">
                  <div>
                    <CardTitle>Password &amp; Email Sign-In</CardTitle>
                    <CardDescription>
                      {profile.has_password
                        ? 'Update your email/password login credentials at any time.'
                        : 'Set a password on your account anytime so you can sign in with email and password in addition to SSO.'}
                    </CardDescription>
                  </div>
                  <StatusPill
                    data-testid="profile-password-status"
                    tone={profile.has_password ? 'ok' : 'warn'}
                    label={profile.has_password ? 'Password set' : 'No password set'}
                  />
                </div>
              </CardHeader>
              <CardContent>
                {passwordFeedback !== null && (
                  <div
                    data-testid="profile-password-feedback"
                    role={passwordFeedback.tone === 'error' ? 'alert' : 'status'}
                    className="mb-4 flex items-center gap-3 border px-4 py-3"
                    style={{
                      borderColor: 'var(--hugo-fill-border)',
                      backgroundColor: 'var(--hugo-surface-panel)',
                      borderRadius: 'var(--hugo-radius-md)',
                    }}
                  >
                    <StatusPill tone={passwordFeedback.tone} label={passwordFeedback.label} />
                    <span className="text-sm">{passwordFeedback.message}</span>
                  </div>
                )}
                {canWritePassword ? (
                  <form className="space-y-4" onSubmit={handlePasswordSubmit}>
                    <div className="grid grid-cols-1 gap-4 md:grid-cols-3">
                      {profile.has_password && (
                        <div className="space-y-1">
                          <label
                            htmlFor="profile-password-current"
                            className="block text-xs font-medium"
                          >
                            Current password *
                          </label>
                          <Input
                            id="profile-password-current"
                            data-testid="profile-password-current"
                            type="password"
                            autoComplete="current-password"
                            required
                            value={currentPassword}
                            disabled={!online || passwordMutation.isPending}
                            onChange={(e) => setCurrentPassword(e.target.value)}
                          />
                        </div>
                      )}
                      <div className="space-y-1">
                        <label htmlFor="profile-password-new" className="block text-xs font-medium">
                          New password * (min 12 chars)
                        </label>
                        <Input
                          id="profile-password-new"
                          data-testid="profile-password-new"
                          type="password"
                          autoComplete="new-password"
                          minLength={12}
                          required
                          value={newPassword}
                          disabled={!online || passwordMutation.isPending}
                          onChange={(e) => setNewPassword(e.target.value)}
                        />
                      </div>
                      <div className="space-y-1">
                        <label
                          htmlFor="profile-password-confirm"
                          className="block text-xs font-medium"
                        >
                          Confirm new password *
                        </label>
                        <Input
                          id="profile-password-confirm"
                          data-testid="profile-password-confirm"
                          type="password"
                          autoComplete="new-password"
                          minLength={12}
                          required
                          value={confirmPassword}
                          disabled={!online || passwordMutation.isPending}
                          onChange={(e) => setConfirmPassword(e.target.value)}
                        />
                      </div>
                    </div>
                    <div className="flex justify-end">
                      <Button
                        type="submit"
                        data-testid="profile-password-submit"
                        disabled={!online || passwordMutation.isPending}
                      >
                        {passwordMutation.isPending
                          ? 'Saving password…'
                          : profile.has_password
                            ? 'Change password'
                            : 'Set password'}
                      </Button>
                    </div>
                  </form>
                ) : (
                  <p className="m-0 text-sm" style={{ color: 'var(--hugo-ink-secondary)' }}>
                    You do not have permission to modify password credentials.
                  </p>
                )}
              </CardContent>
            </Card>

            <Card>
              <CardHeader>
                <CardTitle>Linked Auth Methods</CardTitle>
                <CardDescription>
                  Verified OIDC/SSO identities linked to your account.
                </CardDescription>
              </CardHeader>
              <CardContent>
                <div data-testid="profile-auth-methods">
                  {authMethodsQuery.isError ? (
                    <ScreenState
                      state="error"
                      errorMessage={extractProblemDetail(
                        authMethodsQuery.error,
                        'Unable to load linked auth methods.',
                      )}
                      onRetry={() => {
                        void authMethodsQuery.refetch();
                      }}
                      retryTestId="profile-auth-methods-retry"
                    />
                  ) : authMethodsQuery.isPending && forcedState === undefined ? (
                    <ScreenState state="loading" />
                  ) : authMethods.length === 0 ? (
                    <ScreenState
                      state="empty"
                      emptyTitle="No linked auth methods"
                      emptyDescription="No external identity providers are linked to this user."
                    />
                  ) : (
                    <ul className="m-0 list-none space-y-2 p-0">
                      {authMethods.map((method) => (
                        <li
                          key={method.id}
                          className="flex flex-wrap items-center justify-between gap-3 border px-3 py-2.5"
                          style={{
                            borderColor: 'var(--hugo-fill-border)',
                            borderRadius: 'var(--hugo-radius-md)',
                          }}
                        >
                          <div>
                            <div className="text-sm font-medium">
                              {providerPresetLabel(method.provider_preset)} ({method.idp})
                            </div>
                            <div
                              className="text-xs"
                              style={{ color: 'var(--hugo-ink-secondary)' }}
                            >
                              {method.email}
                            </div>
                          </div>
                          <StatusPill
                            tone={method.verified ? 'ok' : 'warn'}
                            label={method.verified ? 'Verified' : 'Unverified'}
                          />
                        </li>
                      ))}
                    </ul>
                  )}
                </div>
              </CardContent>
            </Card>

            <Card>
              <CardHeader>
                <CardTitle>Active Sessions &amp; Tokens</CardTitle>
                <CardDescription>
                  Inspect active credentials across web, mobile, companion, and subagent classes.
                </CardDescription>
              </CardHeader>
              <CardContent>
                <div data-testid="profile-tokens-list">
                  {tokensQuery.isError ? (
                    <ScreenState
                      state="error"
                      errorMessage={extractProblemDetail(
                        tokensQuery.error,
                        'Unable to load active sessions.',
                      )}
                      onRetry={() => {
                        void tokensQuery.refetch();
                      }}
                      retryTestId="profile-tokens-retry"
                    />
                  ) : tokensQuery.isPending && forcedState === undefined ? (
                    <ScreenState state="loading" />
                  ) : tokens.length === 0 ? (
                    <ScreenState
                      state="empty"
                      emptyTitle="No active tokens"
                      emptyDescription="There are no active sessions or class-scoped tokens."
                    />
                  ) : (
                    <ul className="m-0 list-none space-y-2 p-0">
                      {tokens.map((token) => (
                        <li
                          key={token.id}
                          className="flex flex-wrap items-center justify-between gap-3 border px-3 py-2.5"
                          style={{
                            borderColor: 'var(--hugo-fill-border)',
                            borderRadius: 'var(--hugo-radius-md)',
                          }}
                        >
                          <div className="space-y-0.5">
                            <div className="flex flex-wrap items-center gap-2 text-sm font-medium">
                              <span>{token.label}</span>
                              <StatusPill
                                tone={
                                  token.reauth_required
                                    ? 'warn'
                                    : token.current
                                      ? 'ok'
                                      : 'info'
                                }
                                label={
                                  token.reauth_required
                                    ? 'Re-auth required'
                                    : token.current
                                      ? 'Current session'
                                      : 'Active'
                                }
                              />
                            </div>
                            <div
                              className="font-mono text-xs"
                              style={{ color: 'var(--hugo-ink-secondary)' }}
                            >
                              {tokenClassLabel(token.token_class)} · Expires {token.expires_at}
                            </div>
                          </div>
                          {canWriteSelf && (
                            <Button
                              variant="outline"
                              size="sm"
                              data-testid={`profile-token-revoke-${token.id}`}
                              disabled={revokeTokenMutation.isPending || !online}
                              onClick={() => revokeTokenMutation.mutate(token.id)}
                            >
                              Revoke
                            </Button>
                          )}
                        </li>
                      ))}
                    </ul>
                  )}
                </div>
              </CardContent>
            </Card>

            <Card>
              <CardHeader>
                <CardTitle>Pending Re-Authorization Prompts</CardTitle>
                <CardDescription>
                  Approve or deny companion daemon and subagent token refresh requests.
                </CardDescription>
              </CardHeader>
              <CardContent>
                <div data-testid="profile-reauth-list">
                  {reauthRequests.length === 0 ? (
                    <ScreenState
                      state="empty"
                      emptyTitle="No pending re-authorization prompts"
                      emptyDescription="All companion and subagent credentials are up to date."
                    />
                  ) : (
                    <ul className="m-0 list-none space-y-2 p-0">
                      {reauthRequests.map((req) => (
                        <li
                          key={req.id}
                          className="flex flex-wrap items-center justify-between gap-3 border px-3 py-2.5"
                          style={{
                            borderColor: 'var(--hugo-fill-border)',
                            borderRadius: 'var(--hugo-radius-md)',
                          }}
                        >
                          <div className="space-y-0.5">
                            <div className="flex items-center gap-2 text-sm font-medium">
                              <span>{req.device_name ?? tokenClassLabel(req.token_class)}</span>
                              <StatusPill tone="warn" label="Pending re-auth" />
                            </div>
                            <div
                              className="text-xs"
                              style={{ color: 'var(--hugo-ink-secondary)' }}
                            >
                              {req.reason}
                            </div>
                          </div>
                          {canWriteSelf && (
                            <div className="flex items-center gap-2">
                              <Button
                                size="sm"
                                data-testid={`profile-reauth-approve-${req.id}`}
                                disabled={reauthDecisionMutation.isPending || !online}
                                onClick={() =>
                                  reauthDecisionMutation.mutate({
                                    requestId: req.id,
                                    decision: 'approve',
                                  })
                                }
                              >
                                Approve
                              </Button>
                              <Button
                                variant="outline"
                                size="sm"
                                data-testid={`profile-reauth-deny-${req.id}`}
                                disabled={reauthDecisionMutation.isPending || !online}
                                onClick={() =>
                                  reauthDecisionMutation.mutate({
                                    requestId: req.id,
                                    decision: 'deny',
                                  })
                                }
                              >
                                Deny
                              </Button>
                            </div>
                          )}
                        </li>
                      ))}
                    </ul>
                  )}
                </div>
              </CardContent>
            </Card>
          </div>
        )}
      </ScreenState>
    </section>
  );
}
