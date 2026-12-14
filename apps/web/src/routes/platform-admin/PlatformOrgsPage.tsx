import { useEffect, useMemo, useRef, useState, type FormEvent } from 'react';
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

type PlatformOrg = components['schemas']['PlatformOrg'];
type PlatformUser = components['schemas']['PlatformUser'];
type PlatformOrgCreateRequest = components['schemas']['PlatformOrgCreateRequest'];
type PlatformOrgUpdateRequest = components['schemas']['PlatformOrgUpdateRequest'];
type PlatformUserMembershipAssignRequest =
  components['schemas']['PlatformUserMembershipAssignRequest'];
type OrgKind = PlatformOrg['kind'];
type TenantRole = NonNullable<PlatformUserMembershipAssignRequest['role']>;

const ORGS_QUERY_KEY = ['platform', 'orgs'] as const;
const USERS_QUERY_KEY = ['platform', 'users'] as const;

const TENANT_ROLES: readonly TenantRole[] = [
  'owner',
  'admin',
  'member',
  'viewer',
  'approver',
] as const;

const OVAL_INPUT_STYLE = {
  paddingLeft: '14px',
  paddingRight: '14px',
} as const;

const OVAL_SELECT_STYLE = {
  padding: '0 14px',
  minHeight: 'var(--hugo-control-height-md, 38px)',
  borderRadius: 'var(--hugo-radius-md)',
  borderColor: 'var(--hugo-fill-border-strong)',
  backgroundColor: 'var(--hugo-fill-subtle)',
  color: 'var(--hugo-ink-primary)',
} as const;

const PILL_PAD_STYLE = {
  padding: '3px 11px',
} as const;

class PlatformOrgApiError extends Error {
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

/**
 * Displays a human-readable entity name with hover `ID: <rawId>` and click-to-toggle
 * raw ID reveal, automatically reverting on outside click or second click (CR-032).
 */
function PlatformIdRevealLabel({
  displayName,
  rawId,
  testId,
}: {
  displayName: string;
  rawId?: string;
  testId?: string;
}) {
  const [revealed, setRevealed] = useState(false);
  const buttonRef = useRef<HTMLButtonElement | null>(null);

  useEffect(() => {
    if (!revealed) return;
    const handleOutside = (event: MouseEvent) => {
      if (buttonRef.current && !buttonRef.current.contains(event.target as Node)) {
        setRevealed(false);
      }
    };
    document.addEventListener('mousedown', handleOutside);
    return () => document.removeEventListener('mousedown', handleOutside);
  }, [revealed]);

  if (!rawId || rawId === displayName) {
    return <span data-testid={testId}>{displayName}</span>;
  }

  return (
    <button
      ref={buttonRef}
      type="button"
      data-testid={testId}
      title={`ID: ${rawId}`}
      onClick={() => setRevealed((prev) => !prev)}
      className="hugo-focus-ring cursor-pointer border-0 bg-transparent p-0 text-left font-inherit underline decoration-dotted underline-offset-2"
      style={{ color: 'inherit' }}
    >
      {revealed ? <span className="font-mono text-xs">{rawId}</span> : displayName}
    </button>
  );
}

/**
 * S52 — Platform Admin Teams / Orgs & Users Manager (`/admin/platform/orgs`, `CR-030`).
 *
 * Lists all Teams/Orgs and standalone Individual vs Org Member accounts, creates
 * and edits Teams/Orgs, assigns or moves Individual users into an Org as
 * `owner` / `admin` / `member` / `viewer` / `approver`, or reverts Org members
 * back to standalone `individual` while preserving last-owner protection (409).
 */
export function PlatformOrgsPage({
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

  const [orgSearch, setOrgSearch] = useState('');
  const [orgKindFilter, setOrgKindFilter] = useState<'all' | 'org' | 'personal'>('all');
  const [showCreateForm, setShowCreateForm] = useState(false);
  const [createName, setCreateName] = useState('');
  const [createSlug, setCreateSlug] = useState('');
  const [createPlan, setCreatePlan] = useState('pro');
  const [createKind, setCreateKind] = useState<OrgKind>('org');
  const [createOwnerEmail, setCreateOwnerEmail] = useState('');

  const [editingOrgId, setEditingOrgId] = useState<string | null>(null);
  const [editOrgName, setEditOrgName] = useState('');
  const [editOrgSlug, setEditOrgSlug] = useState('');
  const [editOrgPlan, setEditOrgPlan] = useState('pro');
  const [editOrgKind, setEditOrgKind] = useState<OrgKind>('org');

  const [userFilter, setUserFilter] = useState<'all' | 'individual' | 'member'>('all');
  const [userSearch, setUserSearch] = useState('');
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
        throw new PlatformOrgApiError(
          response.status,
          extractError(error, 'Unable to load Teams & Organizations.'),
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
        throw new PlatformOrgApiError(
          response.status,
          extractError(error, 'Unable to load platform user directory.'),
        );
      }
      return data.items ?? [];
    },
  });

  const createOrgMutation = useMutation({
    mutationFn: async (body: PlatformOrgCreateRequest): Promise<PlatformOrg> => {
      const { data, error, response } = await api.POST('/api/v1/platform/orgs', {
        params: { header: { 'Idempotency-Key': createIdempotencyKey('plat-org-create') } },
        body,
      });
      if (error || !response.ok || !data) {
        throw new PlatformOrgApiError(
          response.status,
          extractError(error, 'Unable to create organization.'),
        );
      }
      return data;
    },
    onSuccess: async (created) => {
      setShowCreateForm(false);
      setCreateName('');
      setCreateSlug('');
      setCreatePlan('pro');
      setCreateKind('org');
      setCreateOwnerEmail('');
      setBanner({
        tone: 'ok',
        statusLabel: 'Created',
        text: `Created organization "${created.name}" (${created.slug}).`,
      });
      await Promise.all([
        queryClient.invalidateQueries({ queryKey: ORGS_QUERY_KEY }),
        queryClient.invalidateQueries({ queryKey: USERS_QUERY_KEY }),
      ]);
    },
    onError: (err) => {
      setBanner({
        tone: 'error',
        statusLabel: 'Create failed',
        text: err instanceof Error ? err.message : 'Unable to create organization.',
      });
    },
  });

  const updateOrgMutation = useMutation({
    mutationFn: async ({
      accountId,
      body,
    }: {
      accountId: string;
      body: PlatformOrgUpdateRequest;
    }): Promise<PlatformOrg> => {
      const { data, error, response } = await api.PATCH('/api/v1/platform/orgs/{accountId}', {
        params: {
          path: { accountId },
          header: { 'Idempotency-Key': createIdempotencyKey('plat-org-update') },
        },
        body,
      });
      if (error || !response.ok || !data) {
        throw new PlatformOrgApiError(
          response.status,
          extractError(error, 'Unable to update organization.'),
        );
      }
      return data;
    },
    onSuccess: async (updated) => {
      setEditingOrgId(null);
      setBanner({
        tone: 'ok',
        statusLabel: 'Updated',
        text: `Updated "${updated.name}" (${updated.slug}).`,
      });
      await Promise.all([
        queryClient.invalidateQueries({ queryKey: ORGS_QUERY_KEY }),
        queryClient.invalidateQueries({ queryKey: USERS_QUERY_KEY }),
      ]);
    },
    onError: (err) => {
      setBanner({
        tone: 'error',
        statusLabel: 'Update failed',
        text: err instanceof Error ? err.message : 'Unable to update organization.',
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
        throw new PlatformOrgApiError(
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
          err instanceof PlatformOrgApiError && err.status === 409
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

  const filteredOrgs = useMemo(() => {
    const q = orgSearch.trim().toLowerCase();
    return allOrgs.filter((org) => {
      if (orgKindFilter !== 'all' && org.kind !== orgKindFilter) {
        return false;
      }
      if (!q) return true;
      return (
        org.name.toLowerCase().includes(q) ||
        org.slug.toLowerCase().includes(q) ||
        org.plan_id.toLowerCase().includes(q)
      );
    });
  }, [allOrgs, orgSearch, orgKindFilter]);

  const filteredUsers = useMemo(() => {
    const q = userSearch.trim().toLowerCase();
    return allUsers.filter((u) => {
      if (userFilter !== 'all' && u.membership_type !== userFilter) {
        return false;
      }
      if (!q) return true;
      return (
        u.display_name.toLowerCase().includes(q) ||
        u.email.toLowerCase().includes(q) ||
        (u.primary_account_name ?? '').toLowerCase().includes(q) ||
        (u.primary_account_slug ?? '').toLowerCase().includes(q)
      );
    });
  }, [allUsers, userFilter, userSearch]);

  if (forcedState === undefined && permissionsLoaded && !canRead) {
    return (
      <section data-testid="screen-platform-orgs" className="space-y-4">
        <div data-testid="shell-forbidden">
          <ScreenState
            state="error"
            errorMessage="You do not have permission to manage Teams, Organizations, and Platform Users (missing platform_org:read)."
          />
        </div>
      </section>
    );
  }

  const resolvedState: ScreenLifecycleState = (() => {
    if (forcedState !== undefined) return forcedState;
    if (!online && !orgsQuery.data && !usersQuery.data) return 'offline';
    if (!permissionsLoaded || orgsQuery.isPending || usersQuery.isPending) return 'loading';
    if (orgsQuery.isError || usersQuery.isError) return 'error';
    if (allOrgs.length === 0 && allUsers.length === 0) return 'empty';
    return 'ready';
  })();

  const individualCount = allUsers.filter((u) => u.membership_type === 'individual').length;
  const memberCount = allUsers.filter((u) => u.membership_type === 'member').length;
  const orgCount = selectableOrgs.length;

  function startEditOrg(org: PlatformOrg) {
    setEditingOrgId(org.id);
    setEditOrgName(org.name);
    setEditOrgSlug(org.slug);
    setEditOrgPlan(org.plan_id);
    setEditOrgKind(org.kind);
  }

  function handleCreateOrgSubmit(event: FormEvent<HTMLFormElement>) {
    event.preventDefault();
    setBanner(null);
    const trimmedName = createName.trim();
    const trimmedSlug = createSlug.trim().toLowerCase();
    if (!trimmedName || !trimmedSlug) {
      setBanner({
        tone: 'error',
        statusLabel: 'Validation',
        text: 'Organization name and slug are required.',
      });
      return;
    }
    createOrgMutation.mutate({
      name: trimmedName,
      slug: trimmedSlug,
      plan_id: createPlan,
      kind: createKind,
      ...(createOwnerEmail.trim() ? { owner_email: createOwnerEmail.trim() } : {}),
    });
  }

  function handleSaveOrgEdit(event: FormEvent<HTMLFormElement>) {
    event.preventDefault();
    if (!editingOrgId) return;
    setBanner(null);
    updateOrgMutation.mutate({
      accountId: editingOrgId,
      body: {
        name: editOrgName.trim(),
        slug: editOrgSlug.trim().toLowerCase(),
        plan_id: editOrgPlan,
        kind: editOrgKind,
      },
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
      ((TENANT_ROLES.includes(user.primary_role as TenantRole)
        ? (user.primary_role as TenantRole)
        : 'member'));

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
    <section data-testid="screen-platform-orgs" className="space-y-4">
      <header className="flex flex-wrap items-start justify-between gap-3">
        <div>
          <h1 className="m-0 text-xl font-semibold">Teams, Organizations &amp; Users</h1>
          <p className="mt-1 text-sm" style={{ color: 'var(--hugo-ink-secondary)' }}>
            Create and manage shared Organizations, inspect active bots and policy rules, and assign Individual users into Organizations (or revert back to Individual).
          </p>
        </div>
        <div className="flex flex-wrap items-center gap-2">
          <StatusPill
            tone={online ? 'ok' : 'warn'}
            label={online ? `${orgCount} orgs · ${individualCount} individual · ${memberCount} org members` : 'Offline'}
            data-testid="platform-orgs-status-pill"
            style={PILL_PAD_STYLE}
          />
          <PermissionGate require={{ obj: 'platform_org', act: 'write' }}>
            <Button
              type="button"
              variant="primary"
              size="sm"
              data-testid="platform-org-create-open"
              disabled={!online}
              onClick={() => setShowCreateForm((prev) => !prev)}
            >
              {showCreateForm ? 'Close form' : 'New Team / Org'}
            </Button>
          </PermissionGate>
        </div>
      </header>

      {banner && (
        <div
          role={banner.tone === 'error' ? 'alert' : 'status'}
          data-testid="platform-orgs-banner"
          className="flex flex-wrap items-center gap-2 border px-3 py-2 text-sm"
          style={{
            borderRadius: 'var(--hugo-radius-md)',
            borderColor:
              banner.tone === 'error'
                ? 'var(--hugo-status-error)'
                : 'var(--hugo-fill-border)',
            backgroundColor:
              banner.tone === 'error'
                ? 'var(--hugo-status-error-surface)'
                : 'var(--hugo-surface-card)',
          }}
        >
          <StatusPill
            tone={banner.tone}
            label={banner.statusLabel}
            style={PILL_PAD_STYLE}
          />
          <span>{banner.text}</span>
        </div>
      )}

      {showCreateForm && canWrite && (
        <Card data-testid="platform-org-create-card">
          <CardHeader>
            <CardTitle>Create Team / Organization</CardTitle>
            <CardDescription>
              Provision a new shared organization with optional initial owner assignment.
            </CardDescription>
          </CardHeader>
          <CardContent>
            <form
              onSubmit={handleCreateOrgSubmit}
              className="grid grid-cols-1 gap-3 md:grid-cols-5 md:items-end"
            >
              <label className="space-y-1 text-xs font-medium">
                <span>Organization name</span>
                <Input
                  type="text"
                  required
                  placeholder="Vector Labs"
                  data-testid="platform-org-create-name"
                  style={OVAL_INPUT_STYLE}
                  value={createName}
                  onChange={(e) => setCreateName(e.target.value)}
                />
              </label>
              <label className="space-y-1 text-xs font-medium">
                <span>Slug</span>
                <Input
                  type="text"
                  required
                  placeholder="vector-labs"
                  data-testid="platform-org-create-slug"
                  style={OVAL_INPUT_STYLE}
                  value={createSlug}
                  onChange={(e) => setCreateSlug(e.target.value)}
                />
              </label>
              <label className="space-y-1 text-xs font-medium">
                <span>Plan</span>
                <select
                  data-testid="platform-org-create-plan"
                  value={createPlan}
                  onChange={(e) => setCreatePlan(e.target.value)}
                  className="hugo-focus-ring w-full border text-sm"
                  style={OVAL_SELECT_STYLE}
                >
                  <option value="free">Free</option>
                  <option value="pro">Pro</option>
                  <option value="team">Team</option>
                </select>
              </label>
              <label className="space-y-1 text-xs font-medium">
                <span>Initial owner email (optional)</span>
                <Input
                  type="email"
                  placeholder="owner@vector.io"
                  data-testid="platform-org-create-owner"
                  style={OVAL_INPUT_STYLE}
                  value={createOwnerEmail}
                  onChange={(e) => setCreateOwnerEmail(e.target.value)}
                />
              </label>
              <div>
                <Button
                  type="submit"
                  variant="primary"
                  data-testid="platform-org-create-submit"
                  disabled={!online || createOrgMutation.isPending}
                  className="w-full"
                >
                  {createOrgMutation.isPending ? 'Creating…' : 'Create org'}
                </Button>
              </div>
            </form>
          </CardContent>
        </Card>
      )}

      <ScreenState
        state={resolvedState}
        emptyTitle="No organizations or users yet"
        emptyDescription="Create a Team / Org above to start managing workspace memberships."
        errorMessage={
          orgsQuery.error instanceof Error
            ? orgsQuery.error.message
            : usersQuery.error instanceof Error
              ? usersQuery.error.message
              : 'Unable to load Teams & Organizations.'
        }
        onRetry={() => {
          void orgsQuery.refetch();
          void usersQuery.refetch();
        }}
        retryTestId="platform-orgs-retry"
      >
        <div className="space-y-4">
          <Card>
            <CardHeader>
              <div className="flex flex-wrap items-center justify-between gap-3">
                <div>
                  <CardTitle>Teams &amp; Organizations</CardTitle>
                  <CardDescription>
                    Every tenant account, its tenancy classification (`Organization` vs `Personal`), member count, shared bots, and active policy rules.
                  </CardDescription>
                </div>
                <div className="flex flex-wrap items-center gap-2">
                  <Input
                    type="text"
                    placeholder="Filter organizations…"
                    data-testid="platform-orgs-search"
                    style={OVAL_INPUT_STYLE}
                    value={orgSearch}
                    onChange={(e) => setOrgSearch(e.target.value)}
                  />
                  <select
                    aria-label="Filter account kind"
                    data-testid="platform-orgs-kind-filter"
                    value={orgKindFilter}
                    onChange={(e) =>
                      setOrgKindFilter(e.target.value as 'all' | 'org' | 'personal')
                    }
                    className="hugo-focus-ring border text-sm"
                    style={OVAL_SELECT_STYLE}
                  >
                    <option value="all">All kinds</option>
                    <option value="org">Organizations</option>
                    <option value="personal">Personal</option>
                  </select>
                </div>
              </div>
            </CardHeader>
            <CardContent className="space-y-3">
              {editingOrgId && canWrite && (
                <form
                  onSubmit={handleSaveOrgEdit}
                  data-testid="platform-org-edit-form"
                  className="grid grid-cols-1 gap-3 rounded border p-3 md:grid-cols-5 md:items-end"
                  style={{ borderColor: 'var(--hugo-fill-border)' }}
                >
                  <label className="space-y-1 text-xs font-medium">
                    <span>Name</span>
                    <Input
                      type="text"
                      required
                      data-testid="platform-org-edit-name"
                      style={OVAL_INPUT_STYLE}
                      value={editOrgName}
                      onChange={(e) => setEditOrgName(e.target.value)}
                    />
                  </label>
                  <label className="space-y-1 text-xs font-medium">
                    <span>Slug</span>
                    <Input
                      type="text"
                      required
                      data-testid="platform-org-edit-slug"
                      style={OVAL_INPUT_STYLE}
                      value={editOrgSlug}
                      onChange={(e) => setEditOrgSlug(e.target.value)}
                    />
                  </label>
                  <label className="space-y-1 text-xs font-medium">
                    <span>Plan</span>
                    <select
                      data-testid="platform-org-edit-plan"
                      value={editOrgPlan}
                      onChange={(e) => setEditOrgPlan(e.target.value)}
                      className="hugo-focus-ring w-full border text-sm"
                      style={OVAL_SELECT_STYLE}
                    >
                      <option value="free">Free</option>
                      <option value="pro">Pro</option>
                      <option value="team">Team</option>
                    </select>
                  </label>
                  <label className="space-y-1 text-xs font-medium">
                    <span>Kind</span>
                    <select
                      data-testid="platform-org-edit-kind"
                      value={editOrgKind}
                      onChange={(e) => setEditOrgKind(e.target.value as OrgKind)}
                      className="hugo-focus-ring w-full border text-sm"
                      style={OVAL_SELECT_STYLE}
                    >
                      <option value="org">Organization</option>
                      <option value="personal">Personal</option>
                    </select>
                  </label>
                  <div className="flex items-center gap-2">
                    <Button
                      type="submit"
                      variant="primary"
                      size="sm"
                      data-testid="platform-org-edit-save"
                      disabled={!online || updateOrgMutation.isPending}
                    >
                      {updateOrgMutation.isPending ? 'Saving…' : 'Save'}
                    </Button>
                    <Button
                      type="button"
                      variant="ghost"
                      size="sm"
                      onClick={() => setEditingOrgId(null)}
                    >
                      Cancel
                    </Button>
                  </div>
                </form>
              )}

              <div className="overflow-x-auto">
                <table
                  data-testid="platform-orgs-table"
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
                      <th className="py-2 pr-4">Team / Organization</th>
                      <th className="py-2 pr-4">Type</th>
                      <th className="py-2 pr-4">Plan</th>
                      <th className="py-2 pr-4">Members</th>
                      <th className="py-2 pr-4">Bots</th>
                      <th className="py-2 pr-4">Rules</th>
                      {canWrite && <th className="py-2 text-right">Actions</th>}
                    </tr>
                  </thead>
                  <tbody>
                    {filteredOrgs.map((org) => (
                      <tr
                        key={org.id}
                        data-testid={`platform-org-row-${org.id}`}
                        className="border-b"
                        style={{ borderColor: 'var(--hugo-fill-border)' }}
                      >
                        <td className="py-2.5 pr-4">
                          <div className="font-medium">
                            <PlatformIdRevealLabel
                              displayName={org.name}
                              rawId={org.id}
                              testId={`platform-org-name-${org.id}`}
                            />
                          </div>
                          <div
                            className="font-mono text-xs"
                            style={{ color: 'var(--hugo-ink-secondary)' }}
                          >
                            {org.slug}
                          </div>
                        </td>
                        <td className="py-2.5 pr-4">
                          <StatusPill
                            tone={org.kind === 'org' ? 'info' : 'idle'}
                            label={org.kind === 'org' ? 'Organization' : 'Personal'}
                            style={PILL_PAD_STYLE}
                          />
                        </td>
                        <td className="py-2.5 pr-4 font-mono text-xs uppercase">{org.plan_id}</td>
                        <td className="py-2.5 pr-4 font-medium">{org.member_count}</td>
                        <td className="py-2.5 pr-4 font-medium">{org.bot_count}</td>
                        <td className="py-2.5 pr-4 font-medium">{org.rule_count}</td>
                        {canWrite && (
                          <td className="py-2.5 text-right">
                            <Button
                              type="button"
                              variant="outline"
                              size="sm"
                              data-testid={`platform-org-edit-${org.id}`}
                              disabled={!online}
                              onClick={() => startEditOrg(org)}
                            >
                              Edit
                            </Button>
                          </td>
                        )}
                      </tr>
                    ))}
                  </tbody>
                </table>
              </div>
            </CardContent>
          </Card>

          <Card>
            <CardHeader>
              <div className="flex flex-wrap items-center justify-between gap-3">
                <div>
                  <CardTitle>Users Directory · Individual vs. Org Member</CardTitle>
                  <CardDescription>
                    Explicitly distinguishes standalone Individual accounts from Org Members. Assign an Individual into an Organization or revert an Org Member back to Individual.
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
                    onClick={() => setUserFilter('individual')}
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
                    Org Members ({memberCount})
                  </Button>
                </div>
              </div>
            </CardHeader>
            <CardContent>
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
                      <th className="py-2 pr-4">Organization &amp; Role</th>
                      {canAdmin && <th className="py-2 text-right">Org Assignment</th>}
                    </tr>
                  </thead>
                  <tbody>
                    {filteredUsers.map((u) => {
                      const isIndividual = u.membership_type === 'individual';
                      const defaultOrgId =
                        u.primary_account_kind === 'org' && u.primary_account_id
                          ? u.primary_account_id
                          : selectableOrgs[0]?.id ?? '';
                      const selectedOrgId = assignOrgByUser[u.id] ?? defaultOrgId;
                      const selectedRole: TenantRole =
                        assignRoleByUser[u.id] ??
                        (TENANT_ROLES.includes(u.primary_role as TenantRole)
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
                              <PlatformIdRevealLabel
                                displayName={u.display_name || u.email}
                                rawId={u.id}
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
                              style={PILL_PAD_STYLE}
                            />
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
                                  <PlatformIdRevealLabel
                                    displayName={
                                      u.primary_account_name ||
                                      u.primary_account_slug ||
                                      'Organization'
                                    }
                                    rawId={u.primary_account_id}
                                  />
                                </span>
                                <StatusPill
                                  tone="info"
                                  label={roleDisplayLabel(u.primary_role)}
                                  style={PILL_PAD_STYLE}
                                />
                              </div>
                            )}
                          </td>
                          {canAdmin && (
                            <td className="py-3 text-right">
                              <div className="inline-flex flex-wrap items-center justify-end gap-2">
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
        </div>
      </ScreenState>
    </section>
  );
}
