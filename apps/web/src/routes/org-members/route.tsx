import { useState, type FormEvent } from 'react';
import {
  Button,
  Card,
  CardContent,
  CardDescription,
  CardHeader,
  CardTitle,
  DialogContent,
  DialogRoot,
  Input,
  ScreenState,
  StatusPill,
  type ScreenLifecycleState,
  type StatusTone,
} from '../../components/ui';
import { PermissionGate, useAuth, useOnlineStatus, usePermissions } from '../../app/auth';
import {
  MEMBER_ROLES,
  OrgMembersApiError,
  useInviteMemberMutation,
  useOrgMembersQuery,
  useRemoveMemberMutation,
  useUpdateMemberRoleMutation,
  type MemberAccount,
  type MemberRole,
  type MemberStatus,
} from './queries';

function memberStatusPill(status: MemberStatus | undefined): { tone: StatusTone; label: string } {
  switch (status) {
    case 'active':
      return { tone: 'ok', label: 'Active' };
    case 'invited':
      return { tone: 'info', label: 'Invited' };
    case 'disabled':
      return { tone: 'warn', label: 'Disabled' };
    default:
      return { tone: 'idle', label: 'Unknown' };
  }
}

function memberIdOf(member: MemberAccount): string {
  return member.user_id ?? member.id ?? '';
}

function roleLabel(role: MemberRole): string {
  switch (role) {
    case 'owner':
      return 'Owner';
    case 'admin':
      return 'Admin';
    case 'member':
      return 'Member';
    case 'viewer':
      return 'Viewer';
    case 'approver':
      return 'Approver';
    default: {
      const _exhaustive: never = role;
      return _exhaustive;
    }
  }
}

export function OrgMembersRoute() {
  const auth = useAuth();
  const online = useOnlineStatus();
  const { permissionsLoaded, hasPermission } = usePermissions();

  const canRead = hasPermission('member', 'read');
  const canAdmin = hasPermission('member', 'admin');

  const membersQuery = useOrgMembersQuery(auth.user?.accountId, permissionsLoaded && canRead);
  const inviteMutation = useInviteMemberMutation(auth.user?.accountId);
  const updateRoleMutation = useUpdateMemberRoleMutation(auth.user?.accountId);
  const removeMutation = useRemoveMemberMutation(auth.user?.accountId);

  const [inviteEmail, setInviteEmail] = useState('');
  const [inviteName, setInviteName] = useState('');
  const [inviteRole, setInviteRole] = useState<MemberRole>('member');
  const [draftRoles, setDraftRoles] = useState<Record<string, MemberRole>>({});
  const [savingUserId, setSavingUserId] = useState<string | null>(null);
  const [pendingRemoval, setPendingRemoval] = useState<MemberAccount | null>(null);
  const [notice, setNotice] = useState<{ tone: StatusTone; text: string } | null>(null);
  const [actionError, setActionError] = useState<string | null>(null);

  if (permissionsLoaded && !canRead) {
    return (
      <section data-testid="screen-portal-members" className="space-y-4">
        <div data-testid="shell-forbidden">
          <ScreenState
            state="error"
            errorMessage="You do not have permission to view organization members."
          />
        </div>
      </section>
    );
  }

  const accountId = membersQuery.data?.accountId ?? auth.user?.accountId ?? '';
  const members = membersQuery.data?.items ?? [];

  let lifecycle: ScreenLifecycleState = 'ready';
  if (!online && !membersQuery.data) {
    lifecycle = 'offline';
  } else if (!permissionsLoaded || (membersQuery.isPending && !membersQuery.data)) {
    lifecycle = 'loading';
  } else if (membersQuery.isError && !membersQuery.data) {
    lifecycle = 'error';
  } else if (!online) {
    lifecycle = 'offline';
  } else if (members.length === 0) {
    lifecycle = 'empty';
  }

  async function handleInviteSubmit(event: FormEvent<HTMLFormElement>) {
    event.preventDefault();
    setActionError(null);
    setNotice(null);

    const trimmedEmail = inviteEmail.trim();
    if (!trimmedEmail) {
      setActionError('Enter an email address to invite a member.');
      return;
    }
    if (!accountId) {
      setActionError('Organization account could not be resolved.');
      return;
    }

    try {
      const invited = await inviteMutation.mutateAsync({
        accountId,
        body: {
          email: trimmedEmail,
          role: inviteRole,
          ...(inviteName.trim() ? { display_name: inviteName.trim() } : {}),
        },
      });
      setInviteEmail('');
      setInviteName('');
      setInviteRole('member');
      setNotice({
        tone: 'ok',
        text: `Invited ${invited.email ?? trimmedEmail} as ${roleLabel(invited.role ?? inviteRole)}.`,
      });
    } catch (err) {
      setActionError(err instanceof Error ? err.message : 'Could not invite member.');
    }
  }

  async function handleRoleSave(member: MemberAccount) {
    setActionError(null);
    setNotice(null);
    const uid = memberIdOf(member);
    if (!uid || !accountId) {
      return;
    }
    const nextRole = draftRoles[uid] ?? member.role ?? 'member';
    setSavingUserId(uid);
    try {
      const updated = await updateRoleMutation.mutateAsync({
        accountId,
        userId: uid,
        body: { role: nextRole },
      });
      setDraftRoles((prev) => {
        const next = { ...prev };
        delete next[uid];
        return next;
      });
      setNotice({
        tone: 'ok',
        text: `Updated ${updated.email ?? member.email ?? uid} to ${roleLabel(updated.role ?? nextRole)}.`,
      });
    } catch (err) {
      setActionError(err instanceof Error ? err.message : 'Could not update member role.');
    } finally {
      setSavingUserId(null);
    }
  }

  async function handleConfirmRemove() {
    if (!pendingRemoval || !accountId) {
      return;
    }
    setActionError(null);
    setNotice(null);
    const target = pendingRemoval;
    const uid = memberIdOf(target);
    try {
      await removeMutation.mutateAsync({ accountId, userId: uid });
      setPendingRemoval(null);
      setNotice({
        tone: 'ok',
        text: `Removed ${target.email ?? target.display_name ?? uid} from the organization.`,
      });
      if (uid && uid === auth.user?.id) {
        void auth.refreshAuth();
      }
    } catch (err) {
      if (err instanceof OrgMembersApiError && err.status === 404) {
        setPendingRemoval(null);
        setActionError(null);
        setNotice({
          tone: 'info',
          text: `${target.email ?? target.display_name ?? uid} was already removed from the organization.`,
        });
        void membersQuery.refetch();
        return;
      }
      setActionError(err instanceof Error ? err.message : 'Could not remove member.');
    }
  }

  const membersTable = (
    <Card>
      <CardHeader>
        <div>
          <CardTitle>Organization roster</CardTitle>
          <CardDescription>
            {members.length} {members.length === 1 ? 'member' : 'members'} in this workspace.
          </CardDescription>
        </div>
      </CardHeader>
      <CardContent>
        <div className="overflow-x-auto">
          <table className="w-full border-collapse text-left text-sm" data-testid="members-table">
            <thead>
              <tr
                className="border-b text-xs uppercase tracking-wide"
                style={{
                  borderColor: 'var(--hugo-fill-border)',
                  color: 'var(--hugo-ink-muted)',
                }}
              >
                <th className="py-2 pr-4 font-medium">Person</th>
                <th className="py-2 pr-4 font-medium">Auth</th>
                <th className="py-2 pr-4 font-medium">Status</th>
                <th className="py-2 pr-4 font-medium">Role</th>
                {canAdmin && <th className="py-2 text-right font-medium">Actions</th>}
              </tr>
            </thead>
            <tbody>
              {members.map((member) => {
                const uid = memberIdOf(member);
                const currentRole: MemberRole = member.role ?? 'member';
                const selectedRole: MemberRole = draftRoles[uid] ?? currentRole;
                const pill = memberStatusPill(member.status);
                const isSavingRow = savingUserId === uid && updateRoleMutation.isPending;

                return (
                  <tr
                    key={uid || member.email}
                    data-testid="member-row"
                    data-member-id={uid}
                    className="border-b"
                    style={{ borderColor: 'var(--hugo-fill-border)' }}
                  >
                    <td className="py-3 pr-4">
                      <div className="font-medium">
                        {member.display_name || member.name || member.email || uid}
                      </div>
                      <div className="text-xs" style={{ color: 'var(--hugo-ink-secondary)' }}>
                        {member.email ?? '—'}
                      </div>
                    </td>
                    <td className="py-3 pr-4 font-mono text-xs">
                      {member.auth_type ?? 'oidc'}
                    </td>
                    <td className="py-3 pr-4">
                      <StatusPill tone={pill.tone} label={pill.label} />
                    </td>
                    <td className="py-3 pr-4">
                      {canAdmin ? (
                        <select
                          aria-label={`Role for ${member.email ?? uid}`}
                          data-testid="member-role-select"
                          value={selectedRole}
                          disabled={!online || isSavingRow}
                          onChange={(e) =>
                            setDraftRoles((prev) => ({
                              ...prev,
                              [uid]: e.target.value as MemberRole,
                            }))
                          }
                          className="hugo-focus-ring border px-2 py-1 text-sm"
                          style={{
                            borderRadius: 'var(--hugo-radius-md)',
                            borderColor: 'var(--hugo-fill-border-strong)',
                            backgroundColor: 'var(--hugo-fill-subtle)',
                            color: 'var(--hugo-ink-primary)',
                          }}
                        >
                          {MEMBER_ROLES.map((r) => (
                            <option key={r} value={r}>
                              {roleLabel(r)}
                            </option>
                          ))}
                        </select>
                      ) : (
                        <span data-testid="member-role-readonly">{roleLabel(currentRole)}</span>
                      )}
                    </td>
                    {canAdmin && (
                      <td className="py-3 text-right">
                        <div className="inline-flex items-center justify-end gap-2">
                          <Button
                            variant="outline"
                            size="sm"
                            data-testid="member-role-save"
                            disabled={!online || isSavingRow}
                            onClick={() => void handleRoleSave(member)}
                          >
                            {isSavingRow ? 'Saving…' : 'Save role'}
                          </Button>
                          <Button
                            variant="danger"
                            size="sm"
                            data-testid="member-remove"
                            disabled={!online || removeMutation.isPending}
                            onClick={() => {
                              setActionError(null);
                              setPendingRemoval(member);
                            }}
                          >
                            Remove
                          </Button>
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
  );

  return (
    <section data-testid="screen-portal-members" className="space-y-4">
      <header className="flex flex-wrap items-start justify-between gap-3">
        <div>
          <h1 className="m-0 text-xl font-semibold">Members and roles</h1>
          <p className="mt-1 text-sm" style={{ color: 'var(--hugo-ink-secondary)' }}>
            Invite people to this workspace and manage their organization roles.
          </p>
        </div>
        <div className="flex items-center gap-2">
          <StatusPill
            tone={online ? 'ok' : 'warn'}
            label={online ? 'Connected' : 'Offline'}
          />
          {!canAdmin && permissionsLoaded && (
            <StatusPill tone="info" label="Read-only" />
          )}
        </div>
      </header>

      {notice && (
        <div
          role="status"
          data-testid="member-status-banner"
          className="flex items-center gap-2 border px-3 py-2 text-sm"
          style={{
            borderRadius: 'var(--hugo-radius-md)',
            borderColor: 'var(--hugo-fill-border)',
            backgroundColor: 'var(--hugo-surface-card)',
          }}
        >
          <StatusPill tone={notice.tone} label="Updated" />
          <span>{notice.text}</span>
        </div>
      )}

      {actionError && pendingRemoval === null && (
        <div
          role="alert"
          data-testid="member-error-banner"
          className="flex items-center gap-2 border px-3 py-2 text-sm"
          style={{
            borderRadius: 'var(--hugo-radius-md)',
            borderColor: 'var(--hugo-status-error)',
            backgroundColor: 'var(--hugo-status-error-surface)',
            color: 'var(--hugo-status-error)',
          }}
        >
          <StatusPill tone="error" label="Action failed" />
          <span>{actionError}</span>
        </div>
      )}

      <PermissionGate require={{ obj: 'member', act: 'admin' }}>
        <Card>
          <CardHeader>
            <div>
              <CardTitle>Invite member</CardTitle>
              <CardDescription>
                Add a teammate by email and assign their starting Casbin workspace role.
              </CardDescription>
            </div>
          </CardHeader>
          <CardContent>
            <form
              onSubmit={(e) => void handleInviteSubmit(e)}
              className="grid grid-cols-1 gap-3 md:grid-cols-4 md:items-end"
            >
              <label className="space-y-1 text-xs font-medium">
                <span>Email</span>
                <Input
                  type="email"
                  required
                  placeholder="teammate@acme.test"
                  data-testid="member-invite-email"
                  value={inviteEmail}
                  disabled={!online || inviteMutation.isPending}
                  onChange={(e) => setInviteEmail(e.target.value)}
                />
              </label>
              <label className="space-y-1 text-xs font-medium">
                <span>Display name (optional)</span>
                <Input
                  type="text"
                  placeholder="Jordan Lee"
                  data-testid="member-invite-name"
                  value={inviteName}
                  disabled={!online || inviteMutation.isPending}
                  onChange={(e) => setInviteName(e.target.value)}
                />
              </label>
              <label className="space-y-1 text-xs font-medium">
                <span>Role</span>
                <select
                  data-testid="member-invite-role"
                  value={inviteRole}
                  disabled={!online || inviteMutation.isPending}
                  onChange={(e) => setInviteRole(e.target.value as MemberRole)}
                  className="hugo-focus-ring w-full border px-3 py-2 text-sm"
                  style={{
                    minHeight: 'var(--hugo-control-height-md)',
                    borderRadius: 'var(--hugo-radius-md)',
                    borderColor: 'var(--hugo-fill-border-strong)',
                    backgroundColor: 'var(--hugo-fill-subtle)',
                    color: 'var(--hugo-ink-primary)',
                  }}
                >
                  {MEMBER_ROLES.map((r) => (
                    <option key={r} value={r}>
                      {roleLabel(r)}
                    </option>
                  ))}
                </select>
              </label>
              <div>
                <Button
                  type="submit"
                  variant="primary"
                  data-testid="member-invite"
                  disabled={!online || inviteMutation.isPending}
                  className="w-full"
                >
                  {inviteMutation.isPending ? 'Inviting…' : 'Invite member'}
                </Button>
              </div>
            </form>
          </CardContent>
        </Card>
      </PermissionGate>

      <ScreenState
        state={lifecycle}
        emptyTitle="No members in this organization yet"
        emptyDescription="Invite a teammate above to grant access to this workspace."
        errorMessage={
          membersQuery.error instanceof Error
            ? membersQuery.error.message
            : 'Could not load organization members.'
        }
        onRetry={() => void membersQuery.refetch()}
        retryTestId="members-retry"
      >
        {members.length > 0 ? membersTable : null}
      </ScreenState>

      <DialogRoot
        open={pendingRemoval !== null}
        onOpenChange={(open) => {
          if (!open && !removeMutation.isPending) {
            setActionError(null);
            setPendingRemoval(null);
          }
        }}
      >
        <DialogContent
          title="Remove organization member"
          description={
            pendingRemoval
              ? `Remove ${pendingRemoval.email ?? pendingRemoval.display_name ?? memberIdOf(pendingRemoval)} from this organization? Their active access will end immediately.`
              : undefined
          }
          data-testid="member-remove-confirm-dialog"
        >
          {actionError && (
            <div
              role="alert"
              data-testid="member-remove-error"
              className="mt-3 flex items-center gap-2 border px-3 py-2 text-sm"
              style={{
                borderRadius: 'var(--hugo-radius-md)',
                borderColor: 'var(--hugo-status-error)',
                backgroundColor: 'var(--hugo-status-error-surface)',
                color: 'var(--hugo-status-error)',
              }}
            >
              <StatusPill tone="error" label="Action failed" />
              <span>{actionError}</span>
            </div>
          )}
          <div className="mt-4 flex justify-end gap-2">
            <Button
              variant="outline"
              data-testid="member-remove-cancel"
              disabled={removeMutation.isPending}
              onClick={() => {
                setActionError(null);
                setPendingRemoval(null);
              }}
            >
              Cancel
            </Button>
            <Button
              variant="danger"
              data-testid="member-remove-confirm"
              disabled={!online || removeMutation.isPending}
              onClick={() => void handleConfirmRemove()}
            >
              {removeMutation.isPending ? 'Removing…' : 'Confirm remove'}
            </Button>
          </div>
        </DialogContent>
      </DialogRoot>
    </section>
  );
}
