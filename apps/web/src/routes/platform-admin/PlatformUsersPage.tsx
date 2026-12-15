import { useMemo, useState, type FormEvent } from 'react';
import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query';
import type { components } from '@hugo/api-client-ts';
import { createIdempotencyKey, useApiClient } from '../../app/api';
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

type PlatformOrg = components['schemas']['PlatformOrg'];
type PlatformPlan = components['schemas']['PlatformPlan'];
type PlatformUser = components['schemas']['PlatformUser'];
type PlatformUserCreateRequest = components['schemas']['PlatformUserCreateRequest'];
type PlatformUserUpdateRequest = components['schemas']['PlatformUserUpdateRequest'];
type PlatformUserInviteCreateRequest = components['schemas']['PlatformUserInviteCreateRequest'];
type PlatformUserInviteUpdateRequest = components['schemas']['PlatformUserInviteUpdateRequest'];
type PlatformUserInvite = components['schemas']['PlatformUserInvite'];
type PlatformUserMembershipAssignRequest =
  components['schemas']['PlatformUserMembershipAssignRequest'];
type TenantRole = NonNullable<PlatformUserMembershipAssignRequest['role']>;
type UserStatus = NonNullable<PlatformUserUpdateRequest['status']>;

const ORGS_QUERY_KEY = ['platform', 'orgs'] as const;
const USERS_QUERY_KEY = ['platform', 'users'] as const;
const PLANS_QUERY_KEY = ['platform', 'plans', 'users-picker'] as const;

const FALLBACK_PLANS: readonly { id: string; slug: string; display_name: string }[] = [
  { id: 'free', slug: 'free', display_name: 'Free' },
  { id: 'pro', slug: 'pro', display_name: 'Pro' },
  { id: 'team', slug: 'team', display_name: 'Team' },
  { id: 'blocked', slug: 'blocked', display_name: 'Blocked / Deactivated' },
];

const TENANT_ROLES: readonly TenantRole[] = [
  'owner',
  'admin',
  'member',
  'viewer',
  'approver',
] as const;

const USER_STATUSES: readonly UserStatus[] = [
  'active',
  'invited',
  'blocked',
  'suspended',
  'disabled',
] as const;

const OVAL_SELECT_STYLE = {
  padding: '0 14px',
  minHeight: 'var(--hugo-control-height-md, 38px)',
  borderRadius: 'var(--hugo-radius-md)',
  borderColor: 'var(--hugo-fill-border-strong)',
  backgroundColor: 'var(--hugo-fill-subtle)',
  color: 'var(--hugo-ink-primary)',
} as const;

class PlatformUsersApiError extends Error {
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

function roleDisplayLabel(role: string | undefined): string {
  switch ((role ?? '').toLowerCase()) {
    case 'owner':
      return 'Owner';
    case 'admin':
      return 'Admin (Team Manager)';
    case 'member':
      return 'Member';
    case 'viewer':
      return 'Viewer';
    case 'approver':
      return 'Approver';
    default:
      return role || 'Member';
  }
}

function statusTone(status: string | undefined): StatusTone {
  switch ((status ?? 'active').toLowerCase()) {
    case 'active':
      return 'ok';
    case 'invited':
      return 'warn';
    case 'blocked':
      return 'error';
    case 'suspended':
      return 'warn';
    case 'disabled':
      return 'error';
    default:
      return 'idle';
  }
}

function statusDisplayLabel(status: string | undefined): string {
  switch ((status ?? 'active').toLowerCase()) {
    case 'invited':
      return 'INVITED';
    case 'blocked':
      return 'Blocked / Deactivated';
    default:
      return status || 'active';
  }
}

/**
 * S57 — Platform Admin Manage Users (`/admin/platform/users`, `CR-034`).
 *
 * Dedicated Platform Admin directory for Individual and Organization users:
 * filter by tenancy type (All / Individual / Org Users) and by specific Organization,
 * create users, edit user profile/status, assign/move organization membership,
 * and revert Org members back to standalone Individual accounts.
 */
export function PlatformUsersPage({
  forcedState,
}: {
  forcedState?: ScreenLifecycleState;
} = {}) {
  const api = useApiClient();
  const perms = usePermissions();
  const online = useOnlineStatus();
  const queryClient = useQueryClient();

  const permissionsLoaded = perms.permissionsLoaded;
  const canRead = permissionsLoaded && perms.hasPermission('platform_org', 'read');
  const canWrite = permissionsLoaded && perms.hasPermission('platform_org', 'write');
  const canAdmin = permissionsLoaded && perms.hasPermission('platform_org', 'admin');

  const [userFilter, setUserFilter] = useState<'all' | 'individual' | 'member' | 'invited'>('all');
  const [orgFilterId, setOrgFilterId] = useState('');
  const [userSearch, setUserSearch] = useState('');

  // Invite User form state (CR-049)
  const [showInviteForm, setShowInviteForm] = useState(false);
  const [inviteEmail, setInviteEmail] = useState('');
  const [inviteDisplayName, setInviteDisplayName] = useState('');
  const [invitePlanId, setInvitePlanId] = useState('pro');
  const [inviteNote, setInviteNote] = useState('');

  // Create User form state
  const [showCreateForm, setShowCreateForm] = useState(false);
  const [createEmail, setCreateEmail] = useState('');
  const [createDisplayName, setCreateDisplayName] = useState('');
  const [createMembershipType, setCreateMembershipType] = useState<'individual' | 'member'>(
    'individual',
  );
  const [createOrgId, setCreateOrgId] = useState('');
  const [createRole, setCreateRole] = useState<TenantRole>('member');
  const [createPlanId, setCreatePlanId] = useState('');

  // Edit User form state
  const [editingUserId, setEditingUserId] = useState<string | null>(null);
  const [editDisplayName, setEditDisplayName] = useState('');
  const [editStatus, setEditStatus] = useState<UserStatus>('active');
  const [editInitialStatus, setEditInitialStatus] = useState<UserStatus>('active');
  const [editPlanId, setEditPlanId] = useState('');
  const [editInitialPlanId, setEditInitialPlanId] = useState('');

  // Org membership assignment state
  const [assignOrgByUser, setAssignOrgByUser] = useState<Record<string, string>>({});
  const [assignRoleByUser, setAssignRoleByUser] = useState<Record<string, TenantRole>>({});
  const [busyUserId, setBusyUserId] = useState<string | null>(null);

  const [banner, setBanner] = useState<{
    tone: StatusTone;
    statusLabel: string;
    text: string;
  } | null>(null);

  const orgsQuery = useQuery({
    queryKey: ORGS_QUERY_KEY,
    enabled: forcedState === undefined && canRead && online,
    queryFn: async (): Promise<PlatformOrg[]> => {
      const { data, error, response } = await api.GET('/api/v1/platform/orgs');
      if (error || !response.ok || !data) {
        throw new PlatformUsersApiError(
          response.status,
          extractError(error, 'Unable to load Organizations.'),
        );
      }
      return data.items ?? [];
    },
  });

  const usersQuery = useQuery({
    queryKey: USERS_QUERY_KEY,
    enabled: forcedState === undefined && canRead && online,
    queryFn: async (): Promise<PlatformUser[]> => {
      const { data, error, response } = await api.GET('/api/v1/platform/users');
      if (error || !response.ok || !data) {
        throw new PlatformUsersApiError(
          response.status,
          extractError(error, 'Unable to load platform user directory.'),
        );
      }
      return data.items ?? [];
    },
  });

  const plansQuery = useQuery({
    queryKey: PLANS_QUERY_KEY,
    enabled: forcedState === undefined && canRead && online,
    retry: false,
    queryFn: async (): Promise<PlatformPlan[]> => {
      try {
        const { data, response } = await api.GET('/api/v1/platform/plans', {
          params: { query: { status: 'active', limit: 200 } },
        });
        if (!response.ok || !data || !Array.isArray(data.items)) {
          return [];
        }
        return data.items;
      } catch {
        return [];
      }
    },
  });

  const planOptions = useMemo(() => {
    const live = (plansQuery.data ?? []).filter((p) => p.status === 'active');
    if (live.length > 0) {
      return live.map((p) => ({ id: p.id, slug: p.slug, display_name: p.display_name }));
    }
    return [...FALLBACK_PLANS];
  }, [plansQuery.data]);

  const createInviteMutation = useMutation({
    mutationFn: async (body: PlatformUserInviteCreateRequest): Promise<PlatformUserInvite> => {
      const { data, error, response } = await api.POST('/api/v1/platform/invites', {
        params: { header: { 'Idempotency-Key': createIdempotencyKey('plat-user-invite') } },
        body,
      });
      if (error || !response.ok || !data) {
        throw new PlatformUsersApiError(
          response.status,
          extractError(error, 'Unable to create user invite.'),
        );
      }
      return data;
    },
    onSuccess: async (created) => {
      setShowInviteForm(false);
      setInviteEmail('');
      setInviteDisplayName('');
      setInviteNote('');
      setBanner({
        tone: 'ok',
        statusLabel: 'Invited',
        text: `Invited ${created.email} in INVITED status with plan "${created.plan_name ?? created.plan_id}".`,
      });
      await queryClient.invalidateQueries({ queryKey: USERS_QUERY_KEY });
    },
    onError: (err) => {
      setBanner({
        tone: 'error',
        statusLabel:
          err instanceof PlatformUsersApiError && err.status === 409
            ? 'Conflict (409)'
            : 'Invite failed',
        text: err instanceof Error ? err.message : 'Unable to invite user.',
      });
    },
  });

  const updateInviteMutation = useMutation({
    mutationFn: async ({
      inviteId,
      body,
    }: {
      inviteId: string;
      body: PlatformUserInviteUpdateRequest;
    }): Promise<PlatformUserInvite> => {
      const { data, error, response } = await api.PATCH('/api/v1/platform/invites/{inviteId}', {
        params: { path: { inviteId } },
        body,
      });
      if (error || !response.ok || !data) {
        throw new PlatformUsersApiError(
          response.status,
          extractError(error, 'Unable to update user invite.'),
        );
      }
      return data;
    },
    onSuccess: async (updated) => {
      setBanner({
        tone: 'ok',
        statusLabel: 'Invite updated',
        text: `Updated invite for ${updated.email} (plan: ${updated.plan_name ?? updated.plan_id}).`,
      });
      await queryClient.invalidateQueries({ queryKey: USERS_QUERY_KEY });
    },
    onError: (err) => {
      setBanner({
        tone: 'error',
        statusLabel: 'Invite update failed',
        text: err instanceof Error ? err.message : 'Unable to update user invite.',
      });
    },
  });

  const revokeInviteMutation = useMutation({
    mutationFn: async (inviteId: string): Promise<PlatformUserInvite> => {
      const { data, error, response } = await api.DELETE('/api/v1/platform/invites/{inviteId}', {
        params: { path: { inviteId } },
      });
      if (error || !response.ok || !data) {
        throw new PlatformUsersApiError(
          response.status,
          extractError(error, 'Unable to revoke user invite.'),
        );
      }
      return data;
    },
    onSuccess: async (revoked) => {
      setBanner({
        tone: 'ok',
        statusLabel: 'Invite revoked',
        text: `Revoked invite for ${revoked.email}. Account disabled.`,
      });
      await queryClient.invalidateQueries({ queryKey: USERS_QUERY_KEY });
    },
    onError: (err) => {
      setBanner({
        tone: 'error',
        statusLabel: 'Revoke failed',
        text: err instanceof Error ? err.message : 'Unable to revoke user invite.',
      });
    },
  });

  const createUserMutation = useMutation({
    mutationFn: async (body: PlatformUserCreateRequest): Promise<PlatformUser> => {
      const { data, error, response } = await api.POST('/api/v1/platform/users', {
        params: { header: { 'Idempotency-Key': createIdempotencyKey('plat-user-create') } },
        body,
      });
      if (error || !response.ok || !data) {
        throw new PlatformUsersApiError(
          response.status,
          extractError(error, 'Unable to create user.'),
        );
      }
      return data;
    },
    onSuccess: async (created) => {
      setShowCreateForm(false);
      setCreateEmail('');
      setCreateDisplayName('');
      setCreateMembershipType('individual');
      setCreateOrgId('');
      setCreateRole('member');
      setBanner({
        tone: 'ok',
        statusLabel: 'Created',
        text: `Created user ${created.display_name || created.email} (${created.email}).`,
      });
      await Promise.all([
        queryClient.invalidateQueries({ queryKey: USERS_QUERY_KEY }),
        queryClient.invalidateQueries({ queryKey: ORGS_QUERY_KEY }),
      ]);
    },
    onError: (err) => {
      setBanner({
        tone: 'error',
        statusLabel:
          err instanceof PlatformUsersApiError && err.status === 409
            ? 'Conflict (409)'
            : 'Create failed',
        text: err instanceof Error ? err.message : 'Unable to create user.',
      });
    },
  });

  const updateUserMutation = useMutation({
    mutationFn: async ({
      userId,
      body,
    }: {
      userId: string;
      body: PlatformUserUpdateRequest;
    }): Promise<PlatformUser> => {
      const { data, error, response } = await api.PATCH('/api/v1/platform/users/{userId}', {
        params: { path: { userId } },
        body,
      });
      if (error || !response.ok || !data) {
        throw new PlatformUsersApiError(
          response.status,
          extractError(error, 'Unable to update user.'),
        );
      }
      return data;
    },
    onSuccess: async (updated) => {
      setEditingUserId(null);
      const updatedUserBlocked =
        (updated.status ?? '').toLowerCase() === 'blocked' ||
        Boolean(updated.personal_plan_blocked);
      const updatedOrgBlocked =
        updated.primary_account_kind === 'org' &&
        (updated.primary_plan_id ?? '').toLowerCase() === 'blocked';
      const planLabel = updatedUserBlocked
        ? 'Blocked / Deactivated'
        : updatedOrgBlocked
          ? 'Org Blocked / Deactivated'
          : updated.account_blocked
            ? 'Blocked / Deactivated'
            : updated.primary_plan_name ?? updated.primary_plan_id;
      setBanner({
        tone: 'ok',
        statusLabel: 'Updated',
        text: `Updated ${updated.display_name || updated.email} (status: ${updated.status}${planLabel ? `, plan: ${planLabel}` : ''}).`,
      });
      await queryClient.invalidateQueries({ queryKey: USERS_QUERY_KEY });
    },
    onError: (err) => {
      setBanner({
        tone: 'error',
        statusLabel: 'Update failed',
        text: err instanceof Error ? err.message : 'Unable to update user.',
      });
    },
  });

  const assignMembershipMutation = useMutation({
    mutationFn: async ({
      userId,
      body,
    }: {
      userId: string;
      body: PlatformUserMembershipAssignRequest;
    }): Promise<PlatformUser> => {
      setBusyUserId(userId);
      const { data, error, response } = await api.PUT(
        '/api/v1/platform/users/{userId}/membership',
        {
          params: {
            path: { userId },
            header: { 'Idempotency-Key': createIdempotencyKey('plat-user-assign') },
          },
          body,
        },
      );
      if (error || !response.ok || !data) {
        throw new PlatformUsersApiError(
          response.status,
          extractError(error, 'Unable to update user membership.'),
        );
      }
      return data;
    },
    onSuccess: async (updated) => {
      setBanner({
        tone: 'ok',
        statusLabel: 'Membership updated',
        text:
          updated.membership_type === 'member'
            ? `${updated.display_name || updated.email} is now an Org Member (${updated.primary_account_name || updated.primary_account_slug || 'org'} · ${updated.primary_role || 'member'}).`
            : `${updated.display_name || updated.email} is now an Individual user.`,
      });
      await Promise.all([
        queryClient.invalidateQueries({ queryKey: USERS_QUERY_KEY }),
        queryClient.invalidateQueries({ queryKey: ORGS_QUERY_KEY }),
      ]);
    },
    onError: (err) => {
      setBanner({
        tone: 'error',
        statusLabel:
          err instanceof PlatformUsersApiError && err.status === 409
            ? 'Conflict (409)'
            : 'Assignment failed',
        text: err instanceof Error ? err.message : 'Unable to update user membership.',
      });
    },
    onSettled: () => {
      setBusyUserId(null);
    },
  });

  const allOrgs = orgsQuery.data ?? [];
  const allUsers = usersQuery.data ?? [];

  const selectableOrgs = useMemo(
    () => allOrgs.filter((org) => org.kind === 'org'),
    [allOrgs],
  );

  const filteredUsers = useMemo(() => {
    const q = userSearch.trim().toLowerCase();
    return allUsers.filter((u) => {
      if (userFilter === 'invited') {
        if ((u.status ?? '').toLowerCase() !== 'invited') {
          return false;
        }
      } else if (userFilter !== 'all' && u.membership_type !== userFilter) {
        return false;
      }
      if (orgFilterId !== '') {
        const matchesPrimary = u.primary_account_id === orgFilterId;
        const matchesMemberships = (u.memberships ?? []).some(
          (m) => m.account_id === orgFilterId,
        );
        if (!matchesPrimary && !matchesMemberships) {
          return false;
        }
      }
      if (!q) return true;
      return (
        u.display_name.toLowerCase().includes(q) ||
        u.email.toLowerCase().includes(q) ||
        (u.primary_account_name ?? '').toLowerCase().includes(q) ||
        (u.primary_account_slug ?? '').toLowerCase().includes(q) ||
        (u.primary_plan_name ?? '').toLowerCase().includes(q) ||
        (u.invited_plan_name ?? '').toLowerCase().includes(q)
      );
    });
  }, [allUsers, userFilter, orgFilterId, userSearch]);

  if (forcedState === undefined && permissionsLoaded && !canRead) {
    return (
      <section data-testid="screen-platform-users" className="space-y-4">
        <div data-testid="shell-forbidden">
          <ScreenState
            state="error"
            errorMessage="You do not have permission to manage platform users (missing platform_org:read)."
          />
        </div>
      </section>
    );
  }

  const resolvedState: ScreenLifecycleState = (() => {
    if (forcedState !== undefined) return forcedState;
    if (!online && !usersQuery.data) return 'offline';
    if (!permissionsLoaded || usersQuery.isPending || orgsQuery.isPending) return 'loading';
    if (usersQuery.isError || orgsQuery.isError) return 'error';
    if (allUsers.length === 0) return 'empty';
    return 'ready';
  })();

  const individualCount = allUsers.filter((u) => u.membership_type === 'individual').length;
  const memberCount = allUsers.filter((u) => u.membership_type === 'member').length;
  const invitedCount = allUsers.filter((u) => (u.status ?? '').toLowerCase() === 'invited').length;

  function startEditUser(u: PlatformUser) {
    setEditingUserId(u.id);
    setEditDisplayName(u.display_name || '');
    const normalized = (u.status || 'active').toLowerCase() as UserStatus;
    const resolvedStatus: UserStatus = USER_STATUSES.includes(normalized) ? normalized : 'active';
    setEditStatus(resolvedStatus);
    setEditInitialStatus(resolvedStatus);
    // Only pre-fill plan_id from a user's personal workspace or pending invite.
    // For organization members (`primary_account_kind === 'org'`), `primary_plan_id`
    // reflects the shared organization's plan rather than a personal workspace plan,
    // so leave the personal plan selector unset unless explicitly changed.
    const initialPlan =
      resolvedStatus === 'invited'
        ? u.invited_plan_id ?? ''
        : u.primary_account_kind === 'personal'
          ? u.primary_plan_id ?? ''
          : '';
    setEditPlanId(initialPlan);
    setEditInitialPlanId(initialPlan);
  }

  function handleInviteUserSubmit(event: FormEvent<HTMLFormElement>) {
    event.preventDefault();
    setBanner(null);
    const trimmedEmail = inviteEmail.trim().toLowerCase();
    if (!trimmedEmail || !trimmedEmail.includes('@')) {
      setBanner({
        tone: 'error',
        statusLabel: 'Validation',
        text: 'A valid invitee email address is required.',
      });
      return;
    }
    const chosenPlan = invitePlanId || planOptions[0]?.id || 'free';
    createInviteMutation.mutate({
      email: trimmedEmail,
      ...(inviteDisplayName.trim() ? { display_name: inviteDisplayName.trim() } : {}),
      plan_id: chosenPlan,
      ...(inviteNote.trim() ? { note: inviteNote.trim() } : {}),
    });
  }

  function handleCreateUserSubmit(event: FormEvent<HTMLFormElement>) {
    event.preventDefault();
    setBanner(null);
    const trimmedEmail = createEmail.trim().toLowerCase();
    if (!trimmedEmail || !trimmedEmail.includes('@')) {
      setBanner({
        tone: 'error',
        statusLabel: 'Validation',
        text: 'A valid user email address is required.',
      });
      return;
    }
    const targetOrgId = createOrgId || selectableOrgs[0]?.id || '';
    if (createMembershipType === 'member' && !targetOrgId) {
      setBanner({
        tone: 'error',
        statusLabel: 'Validation',
        text: 'Select an organization when creating an Org Member user.',
      });
      return;
    }
    const fallbackName = trimmedEmail.split('@')[0] || trimmedEmail;
    createUserMutation.mutate({
      email: trimmedEmail,
      display_name: createDisplayName.trim() || fallbackName,
      membership_type: createMembershipType,
      ...(createMembershipType === 'member'
        ? { account_id: targetOrgId, role: createRole }
        : createPlanId
          ? { plan_id: createPlanId }
          : {}),
    });
  }

  function handleEditUserSubmit(event: FormEvent<HTMLFormElement>) {
    event.preventDefault();
    if (!editingUserId) return;
    setBanner(null);
    const body: PlatformUserUpdateRequest = {
      display_name: editDisplayName.trim(),
      ...(editStatus !== editInitialStatus ? { status: editStatus } : {}),
      ...(editPlanId && editPlanId !== editInitialPlanId ? { plan_id: editPlanId } : {}),
    };
    updateUserMutation.mutate({
      userId: editingUserId,
      body,
    });
  }

  function handleAssignToOrg(user: PlatformUser) {
    setBanner(null);
    const fallbackOrgId =
      user.primary_account_kind === 'org' && user.primary_account_id
        ? user.primary_account_id
        : selectableOrgs[0]?.id ?? '';
    const targetOrgId = assignOrgByUser[user.id] ?? fallbackOrgId;
    const targetRole: TenantRole =
      assignRoleByUser[user.id] ??
      (user.primary_account_kind === 'org' &&
      TENANT_ROLES.includes(user.primary_role as TenantRole)
        ? (user.primary_role as TenantRole)
        : 'member');

    if (!targetOrgId) {
      setBanner({
        tone: 'error',
        statusLabel: 'No org selected',
        text: 'Create or choose an organization before assigning a user.',
      });
      return;
    }

    assignMembershipMutation.mutate({
      userId: user.id,
      body: {
        membership_type: 'member',
        account_id: targetOrgId,
        role: targetRole,
      },
    });
  }

  function handleRevertToIndividual(user: PlatformUser) {
    setBanner(null);
    assignMembershipMutation.mutate({
      userId: user.id,
      body: {
        membership_type: 'individual',
      },
    });
  }

  return (
    <section data-testid="screen-platform-users" className="space-y-4">
      <header className="flex flex-wrap items-start justify-between gap-3">
        <div>
          <h1 className="m-0 text-xl font-semibold">Manage Users</h1>
          <p className="mt-1 text-sm" style={{ color: 'var(--hugo-ink-secondary)' }}>
            Create and edit platform users, filter between standalone Individual users and Org
            Members by Organization, and manage Organization memberships.
          </p>
        </div>
        <div className="flex flex-wrap items-center gap-2">
          <StatusPill
            tone={online ? 'ok' : 'warn'}
            label={
              online
                ? `${allUsers.length} users · ${individualCount} individual · ${memberCount} org members${invitedCount > 0 ? ` · ${invitedCount} invited` : ''}`
                : 'Offline'
            }
            data-testid="platform-users-status-pill"
            className="whitespace-nowrap shrink-0"
            style={PILL_PADDING_STYLE}
          />
          <PermissionGate require={{ obj: 'platform_org', act: 'write' }}>
            <Button
              type="button"
              variant="outline"
              size="sm"
              data-testid="platform-users-invite-toggle"
              disabled={!online}
              onClick={() => setShowInviteForm((prev) => !prev)}
            >
              {showInviteForm ? 'Close invite' : 'Invite User'}
            </Button>
            <Button
              type="button"
              variant="primary"
              size="sm"
              data-testid="platform-user-create-open"
              disabled={!online}
              onClick={() => setShowCreateForm((prev) => !prev)}
            >
              {showCreateForm ? 'Close form' : 'New User'}
            </Button>
          </PermissionGate>
        </div>
      </header>

      {banner && (
        <div
          role={banner.tone === 'error' ? 'alert' : 'status'}
          data-testid="platform-users-banner"
          className="flex flex-wrap items-center gap-2 border px-3 py-2 text-sm"
          style={{
            borderRadius: 'var(--hugo-radius-md)',
            borderColor:
              banner.tone === 'error' ? 'var(--hugo-status-error)' : 'var(--hugo-fill-border)',
            backgroundColor:
              banner.tone === 'error'
                ? 'var(--hugo-status-error-surface)'
                : 'var(--hugo-surface-card)',
          }}
        >
          <StatusPill
            tone={banner.tone}
            label={banner.statusLabel}
            className="whitespace-nowrap shrink-0"
            style={PILL_PADDING_STYLE}
          />
          <span>{banner.text}</span>
        </div>
      )}

      {showInviteForm && canWrite && (
        <Card data-testid="platform-invite-card">
          <CardHeader>
            <CardTitle>Invite User by Email</CardTitle>
            <CardDescription>
              Pre-register a user by e-mail in locked <strong>INVITED</strong> status with an
              explicit subscription plan. When they sign up or sign in via Google/OIDC JIT with the
              matching e-mail, their account activates onto the assigned plan (overriding global
              onboarding defaults).
            </CardDescription>
          </CardHeader>
          <CardContent>
            <form
              onSubmit={handleInviteUserSubmit}
              className="grid grid-cols-1 gap-3 md:grid-cols-6 md:items-end"
            >
              <label className="space-y-1 text-xs font-medium md:col-span-2">
                <span>Email *</span>
                <Input
                  type="email"
                  required
                  placeholder="invitee@acme.test"
                  data-testid="platform-invite-email"
                  style={OVAL_INPUT_STYLE}
                  value={inviteEmail}
                  onChange={(e) => setInviteEmail(e.target.value)}
                />
              </label>
              <label className="space-y-1 text-xs font-medium">
                <span>Display name</span>
                <Input
                  type="text"
                  placeholder="Alex Invited"
                  data-testid="platform-invite-display-name"
                  style={OVAL_INPUT_STYLE}
                  value={inviteDisplayName}
                  onChange={(e) => setInviteDisplayName(e.target.value)}
                />
              </label>
              <label className="space-y-1 text-xs font-medium">
                <span>Assigned Plan *</span>
                <select
                  aria-label="Invited user assigned plan"
                  data-testid="platform-invite-plan"
                  value={invitePlanId}
                  onChange={(e) => setInvitePlanId(e.target.value)}
                  className="hugo-focus-ring w-full border text-sm"
                  style={OVAL_SELECT_STYLE}
                >
                  {planOptions.map((p) => (
                    <option key={p.id} value={p.id}>
                      {p.display_name} ({p.slug})
                    </option>
                  ))}
                </select>
              </label>
              <label className="space-y-1 text-xs font-medium">
                <span>Note (optional)</span>
                <Input
                  type="text"
                  placeholder="Early access Pro seat"
                  data-testid="platform-invite-note"
                  style={OVAL_INPUT_STYLE}
                  value={inviteNote}
                  onChange={(e) => setInviteNote(e.target.value)}
                />
              </label>
              <div>
                <Button
                  type="submit"
                  variant="primary"
                  data-testid="platform-invite-submit"
                  disabled={!online || createInviteMutation.isPending}
                >
                  {createInviteMutation.isPending ? 'Inviting…' : 'Send Invite'}
                </Button>
              </div>
            </form>
          </CardContent>
        </Card>
      )}

      {showCreateForm && canWrite && (
        <Card data-testid="platform-user-create-card">
          <CardHeader>
            <CardTitle>Create Platform User</CardTitle>
            <CardDescription>
              Provision a standalone Individual user (with personal workspace) or directly enroll
              a user into an Organization.
            </CardDescription>
          </CardHeader>
          <CardContent>
            <form
              onSubmit={handleCreateUserSubmit}
              className="grid grid-cols-1 gap-3 md:grid-cols-6 md:items-end"
            >
              <label className="space-y-1 text-xs font-medium md:col-span-2">
                <span>Email *</span>
                <Input
                  type="email"
                  required
                  placeholder="jane@acme.test"
                  data-testid="platform-user-create-email"
                  style={OVAL_INPUT_STYLE}
                  value={createEmail}
                  onChange={(e) => setCreateEmail(e.target.value)}
                />
              </label>
              <label className="space-y-1 text-xs font-medium">
                <span>Display name</span>
                <Input
                  type="text"
                  placeholder="Jane Doe"
                  data-testid="platform-user-create-name"
                  style={OVAL_INPUT_STYLE}
                  value={createDisplayName}
                  onChange={(e) => setCreateDisplayName(e.target.value)}
                />
              </label>
              <label className="space-y-1 text-xs font-medium">
                <span>Account type</span>
                <select
                  aria-label="New user account type"
                  data-testid="platform-user-create-type"
                  value={createMembershipType}
                  onChange={(e) =>
                    setCreateMembershipType(e.target.value as 'individual' | 'member')
                  }
                  className="hugo-focus-ring w-full border text-sm"
                  style={OVAL_SELECT_STYLE}
                >
                  <option value="individual">Individual</option>
                  <option value="member">Org Member</option>
                </select>
              </label>
              {createMembershipType === 'individual' && (
                <label className="space-y-1 text-xs font-medium">
                  <span>Plan (optional)</span>
                  <select
                    aria-label="New user plan"
                    data-testid="platform-user-create-plan"
                    value={createPlanId}
                    onChange={(e) => setCreatePlanId(e.target.value)}
                    className="hugo-focus-ring w-full border text-sm"
                    style={OVAL_SELECT_STYLE}
                  >
                    <option value="">Use default signup plan</option>
                    {planOptions.map((p) => (
                      <option key={p.id} value={p.id}>
                        {p.display_name} ({p.slug})
                      </option>
                    ))}
                  </select>
                </label>
              )}
              {createMembershipType === 'member' && (
                <>
                  <label className="space-y-1 text-xs font-medium">
                    <span>Organization</span>
                    <select
                      aria-label="New user organization"
                      data-testid="platform-user-create-org"
                      value={createOrgId || selectableOrgs[0]?.id || ''}
                      onChange={(e) => setCreateOrgId(e.target.value)}
                      className="hugo-focus-ring w-full border text-sm"
                      style={OVAL_SELECT_STYLE}
                    >
                      {selectableOrgs.map((org) => (
                        <option key={org.id} value={org.id}>
                          {org.name} ({org.slug})
                        </option>
                      ))}
                    </select>
                  </label>
                  <label className="space-y-1 text-xs font-medium">
                    <span>Role</span>
                    <select
                      aria-label="New user role"
                      data-testid="platform-user-create-role"
                      value={createRole}
                      onChange={(e) => setCreateRole(e.target.value as TenantRole)}
                      className="hugo-focus-ring w-full border text-sm"
                      style={OVAL_SELECT_STYLE}
                    >
                      {TENANT_ROLES.map((r) => (
                        <option key={r} value={r}>
                          {roleDisplayLabel(r)}
                        </option>
                      ))}
                    </select>
                  </label>
                </>
              )}
              <div className={createMembershipType === 'member' ? 'md:col-span-6' : ''}>
                <Button
                  type="submit"
                  variant="primary"
                  data-testid="platform-user-create-submit"
                  disabled={!online || createUserMutation.isPending}
                >
                  {createUserMutation.isPending ? 'Creating…' : 'Create user'}
                </Button>
              </div>
            </form>
          </CardContent>
        </Card>
      )}

      <ScreenState
        state={resolvedState}
        emptyTitle="No users yet"
        emptyDescription="Create a user above or wait for users to sign in."
        errorMessage={
          usersQuery.error instanceof Error
            ? usersQuery.error.message
            : orgsQuery.error instanceof Error
              ? orgsQuery.error.message
              : 'Unable to load platform user directory.'
        }
        onRetry={() => {
          void usersQuery.refetch();
          void orgsQuery.refetch();
        }}
        retryTestId="platform-users-retry"
      >
        <Card>
          <CardHeader>
            <div className="flex flex-wrap items-center justify-between gap-3">
              <div>
                <CardTitle>Users Directory · Individual &amp; Organization Members</CardTitle>
                <CardDescription>
                  Filter by Individual vs Org Users, narrow by a specific Organization, edit user
                  profile or status, and assign or revert Organization membership.
                </CardDescription>
              </div>
              <div className="flex flex-wrap items-center gap-2">
                <Input
                  type="text"
                  placeholder="Search user name, email, or org…"
                  data-testid="platform-users-search"
                  style={OVAL_INPUT_STYLE}
                  value={userSearch}
                  onChange={(e) => setUserSearch(e.target.value)}
                />
                <Button
                  type="button"
                  size="sm"
                  variant={userFilter === 'all' ? 'primary' : 'outline'}
                  data-testid="platform-users-filter-all"
                  onClick={() => setUserFilter('all')}
                >
                  All ({allUsers.length})
                </Button>
                <Button
                  type="button"
                  size="sm"
                  variant={userFilter === 'individual' ? 'primary' : 'outline'}
                  data-testid="platform-users-filter-individual"
                  onClick={() => {
                    setUserFilter('individual');
                    setOrgFilterId('');
                  }}
                >
                  Individual ({individualCount})
                </Button>
                <Button
                  type="button"
                  size="sm"
                  variant={userFilter === 'member' ? 'primary' : 'outline'}
                  data-testid="platform-users-filter-member"
                  onClick={() => setUserFilter('member')}
                >
                  Org Users ({memberCount})
                </Button>
                <Button
                  type="button"
                  size="sm"
                  variant={userFilter === 'invited' ? 'primary' : 'outline'}
                  data-testid="platform-users-filter-invited"
                  onClick={() => {
                    setUserFilter('invited');
                    setOrgFilterId('');
                  }}
                >
                  Invited ({invitedCount})
                </Button>
                <select
                  aria-label="Filter users by organization"
                  data-testid="platform-users-org-filter"
                  value={orgFilterId}
                  onChange={(e) => {
                    const nextOrgId = e.target.value;
                    setOrgFilterId(nextOrgId);
                    if (nextOrgId !== '' && userFilter === 'individual') {
                      setUserFilter('member');
                    }
                  }}
                  className="hugo-focus-ring border text-sm"
                  style={OVAL_SELECT_STYLE}
                >
                  <option value="">All organizations</option>
                  {selectableOrgs.map((org) => (
                    <option key={org.id} value={org.id}>
                      {org.name} ({org.slug})
                    </option>
                  ))}
                </select>
              </div>
            </div>
          </CardHeader>
          <CardContent className="space-y-3">
            {editingUserId && canWrite && (
              <form
                onSubmit={handleEditUserSubmit}
                data-testid="platform-user-edit-form"
                className="grid grid-cols-1 gap-3 rounded border p-3 md:grid-cols-5 md:items-end"
                style={{ borderColor: 'var(--hugo-fill-border)' }}
              >
                <label className="space-y-1 text-xs font-medium md:col-span-2">
                  <span>Display Name</span>
                  <Input
                    type="text"
                    required
                    data-testid="platform-user-edit-name"
                    style={OVAL_INPUT_STYLE}
                    value={editDisplayName}
                    onChange={(e) => setEditDisplayName(e.target.value)}
                  />
                </label>
                <label className="space-y-1 text-xs font-medium">
                  <span>Status</span>
                  <select
                    aria-label="User status"
                    data-testid="platform-user-edit-status"
                    value={editStatus}
                    onChange={(e) => setEditStatus(e.target.value as UserStatus)}
                    className="hugo-focus-ring w-full border text-sm"
                    style={OVAL_SELECT_STYLE}
                  >
                    <option value="active">Active</option>
                    <option value="invited">Invited</option>
                    <option value="blocked">Blocked / Deactivated</option>
                    <option value="suspended">Suspended</option>
                    <option value="disabled">Disabled</option>
                  </select>
                </label>
                <label className="space-y-1 text-xs font-medium">
                  <span>Personal Plan</span>
                  <select
                    aria-label="User personal plan"
                    data-testid="platform-user-edit-plan"
                    value={editPlanId}
                    onChange={(e) => setEditPlanId(e.target.value)}
                    className="hugo-focus-ring w-full border text-sm"
                    style={OVAL_SELECT_STYLE}
                  >
                    <option value="">Keep current plan</option>
                    {planOptions.map((p) => (
                      <option key={p.id} value={p.id}>
                        {p.display_name} ({p.slug})
                      </option>
                    ))}
                  </select>
                </label>
                <div className="flex items-center gap-2">
                  <Button
                    type="submit"
                    variant="primary"
                    size="sm"
                    data-testid="platform-user-edit-save"
                    disabled={!online || updateUserMutation.isPending}
                  >
                    {updateUserMutation.isPending ? 'Saving…' : 'Save user'}
                  </Button>
                  <Button
                    type="button"
                    variant="ghost"
                    size="sm"
                    onClick={() => setEditingUserId(null)}
                  >
                    Cancel
                  </Button>
                </div>
              </form>
            )}

            <div className="overflow-x-auto">
              <table
                data-testid="platform-users-table"
                className="w-full border-collapse text-left text-sm"
              >
                <thead>
                  <tr
                    className="border-b text-xs uppercase tracking-wide"
                    style={{
                      borderColor: 'var(--hugo-fill-border)',
                      color: 'var(--hugo-ink-muted)',
                    }}
                  >
                    <th className="py-2 pr-4">User</th>
                    <th className="py-2 pr-4">Account Type</th>
                    <th className="py-2 pr-4">Status</th>
                    <th className="py-2 pr-4">Plan</th>
                    <th className="py-2 pr-4">Organization &amp; Role</th>
                    {(canWrite || canAdmin) && <th className="py-2 text-right">Actions</th>}
                  </tr>
                </thead>
                <tbody>
                  {filteredUsers.map((u) => {
                    const isIndividual = u.membership_type === 'individual';
                    const userStatus = (u.status ?? '').toLowerCase();
                    const isInvited = userStatus === 'invited';
                    const isRestorableNonActive =
                      userStatus === 'blocked' ||
                      userStatus === 'suspended' ||
                      userStatus === 'disabled';
                    const primaryPlanIsBlocked =
                      (u.primary_plan_id ?? '').toLowerCase() === 'blocked';
                    const isOrgPlanBlocked =
                      u.primary_account_kind === 'org' && primaryPlanIsBlocked;
                    const personalPlanIsBlocked =
                      typeof u.personal_plan_blocked === 'boolean'
                        ? u.personal_plan_blocked
                        : u.primary_account_kind === 'personal' && primaryPlanIsBlocked;
                    const isUserLevelBlocked =
                      !isInvited && (userStatus === 'blocked' || personalPlanIsBlocked);
                    const isBlocked =
                      !isInvited &&
                      (Boolean(u.account_blocked) ||
                        isUserLevelBlocked ||
                        primaryPlanIsBlocked);
                    const canRestoreUser =
                      !isInvited && (isRestorableNonActive || personalPlanIsBlocked) && isBlocked;
                    const canBlockUser =
                      !isInvited && userStatus === 'active' && !personalPlanIsBlocked;
                    const displayPlanName = isInvited
                      ? u.invited_plan_name ?? u.invited_plan_id ?? u.primary_plan_name ?? 'Default'
                      : isUserLevelBlocked
                        ? 'Blocked / Deactivated'
                        : isOrgPlanBlocked
                          ? 'Org Blocked / Deactivated'
                          : isBlocked
                            ? 'Blocked / Deactivated'
                            : u.primary_plan_name ?? u.primary_plan_id ?? '—';
                    const defaultOrgId =
                      u.primary_account_kind === 'org' && u.primary_account_id
                        ? u.primary_account_id
                        : selectableOrgs[0]?.id ?? '';
                    const selectedOrgId = assignOrgByUser[u.id] ?? defaultOrgId;
                    const selectedRole: TenantRole =
                      assignRoleByUser[u.id] ??
                      (u.primary_account_kind === 'org' &&
                      TENANT_ROLES.includes(u.primary_role as TenantRole)
                        ? (u.primary_role as TenantRole)
                        : 'member');
                    const isRowBusy =
                      busyUserId === u.id && assignMembershipMutation.isPending;

                    return (
                      <tr
                        key={u.id}
                        data-testid={`platform-user-row-${u.id}`}
                        className="border-b"
                        style={{ borderColor: 'var(--hugo-fill-border)' }}
                      >
                        <td className="py-3 pr-4">
                          <div className="font-medium">
                            <RevealableIdLabel
                              label={u.display_name || u.email}
                              id={u.id}
                              testId={`platform-user-name-${u.id}`}
                            />
                          </div>
                          <div
                            className="text-xs"
                            style={{ color: 'var(--hugo-ink-secondary)' }}
                          >
                            {u.email}
                          </div>
                        </td>
                        <td className="py-3 pr-4">
                          <StatusPill
                            tone={isIndividual ? 'idle' : 'ok'}
                            label={isIndividual ? 'Individual' : 'Org Member'}
                            data-testid={`platform-user-type-${u.id}`}
                            className="whitespace-nowrap shrink-0"
                            style={PILL_PADDING_STYLE}
                          />
                        </td>
                        <td className="py-3 pr-4">
                          <StatusPill
                            tone={statusTone(u.status)}
                            label={statusDisplayLabel(u.status)}
                            data-testid={`platform-user-status-${u.id}`}
                            className="whitespace-nowrap shrink-0"
                            style={PILL_PADDING_STYLE}
                          />
                        </td>
                        <td className="py-3 pr-4" data-testid={`platform-user-plan-${u.id}`}>
                          <div className="flex flex-wrap items-center gap-1.5">
                            <StatusPill
                              tone={isBlocked ? 'error' : isInvited ? 'info' : 'idle'}
                              label={displayPlanName}
                              className="whitespace-nowrap shrink-0"
                              style={PILL_PADDING_STYLE}
                            />
                          </div>
                        </td>
                        <td className="py-3 pr-4">
                          {isIndividual ? (
                            <span
                              className="text-xs"
                              style={{ color: 'var(--hugo-ink-secondary)' }}
                            >
                              Personal workspace only
                            </span>
                          ) : (
                            <div className="flex flex-wrap items-center gap-1.5">
                              <span className="font-medium">
                                <RevealableIdLabel
                                  label={
                                    u.primary_account_name ||
                                    u.primary_account_slug ||
                                    'Organization'
                                  }
                                  id={u.primary_account_id ?? ''}
                                />
                              </span>
                              <StatusPill
                                tone="info"
                                label={roleDisplayLabel(u.primary_role)}
                                className="whitespace-nowrap shrink-0"
                                style={PILL_PADDING_STYLE}
                              />
                            </div>
                          )}
                        </td>
                        {(canWrite || canAdmin) && (
                          <td className="py-3 text-right">
                            <div className="inline-flex flex-wrap items-center justify-end gap-2">
                              {canWrite && isInvited && u.invite_id && (
                                <>
                                  <select
                                    aria-label={`Invited plan for ${u.email}`}
                                    data-testid={`platform-invite-plan-select-${u.invite_id}`}
                                    value={u.invited_plan_id ?? 'free'}
                                    disabled={!online || updateInviteMutation.isPending}
                                    onChange={(e) =>
                                      updateInviteMutation.mutate({
                                        inviteId: u.invite_id!,
                                        body: { plan_id: e.target.value },
                                      })
                                    }
                                    className="hugo-focus-ring border text-xs"
                                    style={OVAL_SELECT_STYLE}
                                  >
                                    {planOptions.map((p) => (
                                      <option key={p.id} value={p.id}>
                                        {p.display_name}
                                      </option>
                                    ))}
                                  </select>
                                  <Button
                                    type="button"
                                    variant="outline"
                                    size="sm"
                                    data-testid={`platform-invite-resend-${u.invite_id}`}
                                    disabled={!online || updateInviteMutation.isPending}
                                    onClick={() =>
                                      updateInviteMutation.mutate({
                                        inviteId: u.invite_id!,
                                        body: { resend: true },
                                      })
                                    }
                                  >
                                    Resend
                                  </Button>
                                  <Button
                                    type="button"
                                    variant="danger"
                                    size="sm"
                                    data-testid={`platform-invite-revoke-${u.invite_id}`}
                                    disabled={!online || revokeInviteMutation.isPending}
                                    onClick={() => revokeInviteMutation.mutate(u.invite_id!)}
                                  >
                                    Revoke
                                  </Button>
                                </>
                              )}
                              {canWrite && canBlockUser && (
                                <Button
                                  type="button"
                                  variant="danger"
                                  size="sm"
                                  data-testid={`platform-user-block-${u.id}`}
                                  disabled={!online || updateUserMutation.isPending}
                                  onClick={() =>
                                    updateUserMutation.mutate({
                                      userId: u.id,
                                      body: { plan_id: 'blocked' },
                                    })
                                  }
                                >
                                  Block
                                </Button>
                              )}
                              {canWrite && canRestoreUser && (
                                <Button
                                  type="button"
                                  variant="outline"
                                  size="sm"
                                  data-testid={`platform-user-restore-${u.id}`}
                                  disabled={!online || updateUserMutation.isPending}
                                  onClick={() =>
                                    updateUserMutation.mutate({
                                      userId: u.id,
                                      body: {
                                        status: 'active',
                                        ...(personalPlanIsBlocked ? { plan_id: 'free' } : {}),
                                      },
                                    })
                                  }
                                >
                                  Restore
                                </Button>
                              )}
                              {canWrite && (
                                <Button
                                  type="button"
                                  variant="outline"
                                  size="sm"
                                  data-testid={`platform-user-edit-${u.id}`}
                                  disabled={!online}
                                  onClick={() => startEditUser(u)}
                                >
                                  Edit
                                </Button>
                              )}
                              {canAdmin && (
                                <>
                                  <select
                                    aria-label={`Target organization for ${u.email}`}
                                    data-testid={`platform-user-org-select-${u.id}`}
                                    value={selectedOrgId}
                                    disabled={!online || isRowBusy || selectableOrgs.length === 0}
                                    onChange={(e) =>
                                      setAssignOrgByUser((prev) => ({
                                        ...prev,
                                        [u.id]: e.target.value,
                                      }))
                                    }
                                    className="hugo-focus-ring border text-xs"
                                    style={OVAL_SELECT_STYLE}
                                  >
                                    {selectableOrgs.map((org) => (
                                      <option key={org.id} value={org.id}>
                                        {org.name} ({org.slug})
                                      </option>
                                    ))}
                                  </select>
                                  <select
                                    aria-label={`Org role for ${u.email}`}
                                    data-testid={`platform-user-role-select-${u.id}`}
                                    value={selectedRole}
                                    disabled={!online || isRowBusy}
                                    onChange={(e) =>
                                      setAssignRoleByUser((prev) => ({
                                        ...prev,
                                        [u.id]: e.target.value as TenantRole,
                                      }))
                                    }
                                    className="hugo-focus-ring border text-xs"
                                    style={OVAL_SELECT_STYLE}
                                  >
                                    {TENANT_ROLES.map((r) => (
                                      <option key={r} value={r}>
                                        {roleDisplayLabel(r)}
                                      </option>
                                    ))}
                                  </select>
                                  <Button
                                    type="button"
                                    variant="outline"
                                    size="sm"
                                    data-testid={`platform-user-assign-save-${u.id}`}
                                    disabled={!online || isRowBusy || selectableOrgs.length === 0}
                                    onClick={() => handleAssignToOrg(u)}
                                  >
                                    {isRowBusy ? 'Saving…' : 'Assign to org'}
                                  </Button>
                                  {!isIndividual && (
                                    <Button
                                      type="button"
                                      variant="ghost"
                                      size="sm"
                                      data-testid={`platform-user-set-individual-${u.id}`}
                                      disabled={!online || isRowBusy}
                                      onClick={() => handleRevertToIndividual(u)}
                                    >
                                      Set Individual
                                    </Button>
                                  )}
                                </>
                              )}
                            </div>
                          </td>
                        )}
                      </tr>
                    );
                  })}
                </tbody>
              </table>
            </div>
          </CardContent>
        </Card>
      </ScreenState>
    </section>
  );
}
