import { useEffect, useRef, useState, type FormEvent } from 'react';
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
  useOrgSummaryQuery,
  useRemoveMemberMutation,
  useUpdateAccountMutation,
  useUpdateMemberRoleMutation,
  type MemberAccount,
  type MemberRole,
  type MemberStatus,
} from './queries';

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

function ruleEffectTone(effect: string): StatusTone {
  switch (effect.toLowerCase()) {
    case 'allow':
      return 'ok';
    case 'deny':
      return 'error';
    case 'ask':
      return 'warn';
    default:
      return 'info';
  }
}

/**
 * Displays a human-readable entity name with hover `ID: <rawId>` and click-to-toggle
 * raw ID reveal, reverting on outside click or second click (CR-032).
 */
function OrgIdRevealLabel({
  displayName,
  rawId,
  testId,
  className,
}: {
  displayName: string;
  rawId?: string;
  testId?: string;
  className?: string;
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
    return (
      <span data-testid={testId} className={className}>
        {displayName}
      </span>
    );
  }

  return (
    <button
      ref={buttonRef}
      type="button"
      data-testid={testId}
      title={`ID: ${rawId}`}
      onClick={() => setRevealed((prev) => !prev)}
      className={`hugo-focus-ring cursor-pointer border-0 bg-transparent p-0 text-left font-inherit underline decoration-dotted underline-offset-2 ${className ?? ''}`}
      style={{ color: 'inherit' }}
    >
      {revealed ? <span className="font-mono text-xs">{rawId}</span> : displayName}
    </button>
  );
}

export function OrgMembersRoute() {
  const auth = useAuth();
  const online = useOnlineStatus();
  const { permissionsLoaded, hasPermission } = usePermissions();

  const canRead = hasPermission('member', 'read');
  const canAdmin = hasPermission('member', 'admin');
  const canEditAccount = hasPermission('account', 'admin');

  const membersQuery = useOrgMembersQuery(auth.user?.accountId, permissionsLoaded && canRead);
  const resolvedAccountId = membersQuery.data?.accountId ?? auth.user?.accountId ?? '';
  const summaryQuery = useOrgSummaryQuery(
    resolvedAccountId,
    permissionsLoaded && canRead && online,
  );

  const inviteMutation = useInviteMemberMutation(auth.user?.accountId);
  const updateRoleMutation = useUpdateMemberRoleMutation(auth.user?.accountId);
  const removeMutation = useRemoveMemberMutation(auth.user?.accountId);
  const updateAccountMutation = useUpdateAccountMutation(auth.user?.accountId);

  const [inviteEmail, setInviteEmail] = useState('');
  const [inviteName, setInviteName] = useState('');
  const [inviteRole, setInviteRole] = useState<MemberRole>('member');
  const [draftRoles, setDraftRoles] = useState<Record<string, MemberRole>>({});
  const [savingUserId, setSavingUserId] = useState<string | null>(null);
  const [pendingRemoval, setPendingRemoval] = useState<MemberAccount | null>(null);
  const [notice, setNotice] = useState<{ tone: StatusTone; text: string } | null>(null);
  const [actionError, setActionError] = useState<string | null>(null);

  const [editingOrg, setEditingOrg] = useState(false);
  const [orgNameDraft, setOrgNameDraft] = useState('');
  const [orgSlugDraft, setOrgSlugDraft] = useState('');

  const summary = summaryQuery.data ?? null;

  useEffect(() => {
    if (summary?.account) {
      setOrgNameDraft(summary.account.name ?? '');
      setOrgSlugDraft(summary.account.slug ?? '');
    }
  }, [summary?.account?.name, summary?.account?.slug]);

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

  const accountId = resolvedAccountId;
  const members = membersQuery.data?.items ?? [];

  const effectiveKind = summary?.account_kind ?? auth.user?.accountKind ?? 'org';
  const effectiveMembershipType =
    summary?.membership_type ??
    auth.user?.membershipType ??
    (effectiveKind === 'org' ? 'member' : 'individual');
  const orgDisplayName =
    summary?.account?.name || auth.user?.orgName || auth.user?.orgSlug || 'Workspace';
  const orgSlug = summary?.account?.slug || auth.user?.orgSlug || '';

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

  async function handleSaveOrgDetails(event: FormEvent<HTMLFormElement>) {
    event.preventDefault();
    setActionError(null);
    setNotice(null);
    if (!accountId) return;
    const trimmedName = orgNameDraft.trim();
    const trimmedSlug = orgSlugDraft.trim();
    if (!trimmedName) {
      setActionError('Organization name cannot be empty.');
      return;
    }
    try {
      const updated = await updateAccountMutation.mutateAsync({
        accountId,
        body: {
          name: trimmedName,
          ...(trimmedSlug ? { slug: trimmedSlug } : {}),
        },
      });
      setEditingOrg(false);
      setNotice({
        tone: 'ok',
        text: `Updated organization details for ${updated.name ?? trimmedName}.`,
      });
    } catch (err) {
      setActionError(err instanceof Error ? err.message : 'Could not update organization details.');
    }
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
                const personDisplay =
                  member.display_name || member.name || member.email || 'Member';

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
                        <OrgIdRevealLabel
                          displayName={personDisplay}
                          rawId={uid}
                          testId={`member-display-name-${uid}`}
                        />
                      </div>
                      <div className="text-xs" style={{ color: 'var(--hugo-ink-secondary)' }}>
                        {member.email ?? '—'}
                      </div>
                    </td>
                    <td className="py-3 pr-4 font-mono text-xs">
                      {member.auth_type ?? 'oidc'}
                    </td>
                    <td className="py-3 pr-4">
                      <StatusPill
                        tone={pill.tone}
                        label={pill.label}
                        style={PILL_PAD_STYLE}
                      />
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
                          className="hugo-focus-ring border text-sm"
                          style={OVAL_SELECT_STYLE}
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
          <h1 className="m-0 text-xl font-semibold">Team &amp; Org Manager</h1>
          <p className="mt-1 text-sm" style={{ color: 'var(--hugo-ink-secondary)' }}>
            Manage organization details, invite teammates, assign roles, and review shared bots and policy rules inherited by organization members.
          </p>
        </div>
        <div className="flex flex-wrap items-center gap-2">
          <StatusPill
            tone={effectiveKind === 'org' ? 'info' : 'idle'}
            label={
              effectiveMembershipType === 'member'
                ? 'Organization · Shared Team'
                : 'Individual · Personal Workspace'
            }
            data-testid="org-kind-badge"
            style={PILL_PAD_STYLE}
          />
          <StatusPill
            tone={online ? 'ok' : 'warn'}
            label={online ? 'Connected' : 'Offline'}
            style={PILL_PAD_STYLE}
          />
          {!canAdmin && permissionsLoaded && (
            <StatusPill tone="info" label="Read-only" style={PILL_PAD_STYLE} />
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
          <StatusPill tone={notice.tone} label="Updated" style={PILL_PAD_STYLE} />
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
          <StatusPill tone="error" label="Action failed" style={PILL_PAD_STYLE} />
          <span>{actionError}</span>
        </div>
      )}

      {summary && (
        <Card data-testid="org-details-card">
          <CardHeader>
            <div className="flex flex-wrap items-center justify-between gap-2">
              <div>
                <CardTitle>
                  <OrgIdRevealLabel
                    displayName={orgDisplayName}
                    rawId={accountId}
                    testId="org-details-display-name"
                  />
                </CardTitle>
                <CardDescription>
                  {effectiveKind === 'org'
                    ? `Shared organization (${orgSlug || 'org'}) — active members inherit shared bots, channels, connectors, and approval policy rules.`
                    : `Standalone personal workspace (${orgSlug || 'personal'}) — isolated from shared organizations unless assigned by a Platform Admin.`}
                </CardDescription>
              </div>
              {canEditAccount && !editingOrg && (
                <Button
                  type="button"
                  variant="outline"
                  size="sm"
                  data-testid="org-details-edit"
                  disabled={!online}
                  onClick={() => setEditingOrg(true)}
                >
                  Edit org details
                </Button>
              )}
            </div>
          </CardHeader>
          <CardContent className="space-y-4">
            {editingOrg && canEditAccount && (
              <form
                onSubmit={(e) => void handleSaveOrgDetails(e)}
                className="grid grid-cols-1 gap-3 md:grid-cols-3 md:items-end"
              >
                <label className="space-y-1 text-xs font-medium">
                  <span>Organization name</span>
                  <Input
                    type="text"
                    required
                    data-testid="org-details-name"
                    style={OVAL_INPUT_STYLE}
                    value={orgNameDraft}
                    disabled={!online || updateAccountMutation.isPending}
                    onChange={(e) => setOrgNameDraft(e.target.value)}
                  />
                </label>
                <label className="space-y-1 text-xs font-medium">
                  <span>Slug</span>
                  <Input
                    type="text"
                    data-testid="org-details-slug"
                    style={OVAL_INPUT_STYLE}
                    value={orgSlugDraft}
                    disabled={!online || updateAccountMutation.isPending}
                    onChange={(e) => setOrgSlugDraft(e.target.value)}
                  />
                </label>
                <div className="flex items-center gap-2">
                  <Button
                    type="submit"
                    variant="primary"
                    size="sm"
                    data-testid="org-details-save"
                    disabled={!online || updateAccountMutation.isPending}
                  >
                    {updateAccountMutation.isPending ? 'Saving…' : 'Save details'}
                  </Button>
                  <Button
                    type="button"
                    variant="ghost"
                    size="sm"
                    data-testid="org-details-cancel"
                    onClick={() => setEditingOrg(false)}
                  >
                    Cancel
                  </Button>
                </div>
              </form>
            )}

            <div className="grid grid-cols-2 gap-3 sm:grid-cols-5">
              <div
                className="rounded border p-3"
                style={{ borderColor: 'var(--hugo-fill-border)' }}
              >
                <div className="text-xs" style={{ color: 'var(--hugo-ink-secondary)' }}>
                  Members
                </div>
                <div className="mt-1 text-lg font-semibold" data-testid="org-stat-members">
                  {summary.member_count ?? 0}
                </div>
              </div>
              <div
                className="rounded border p-3"
                style={{ borderColor: 'var(--hugo-fill-border)' }}
              >
                <div className="text-xs" style={{ color: 'var(--hugo-ink-secondary)' }}>
                  Shared Bots
                </div>
                <div className="mt-1 text-lg font-semibold" data-testid="org-stat-bots">
                  {summary.bot_count ?? 0}
                </div>
              </div>
              <div
                className="rounded border p-3"
                style={{ borderColor: 'var(--hugo-fill-border)' }}
              >
                <div className="text-xs" style={{ color: 'var(--hugo-ink-secondary)' }}>
                  Channels
                </div>
                <div className="mt-1 text-lg font-semibold" data-testid="org-stat-channels">
                  {summary.channel_count ?? 0}
                </div>
              </div>
              <div
                className="rounded border p-3"
                style={{ borderColor: 'var(--hugo-fill-border)' }}
              >
                <div className="text-xs" style={{ color: 'var(--hugo-ink-secondary)' }}>
                  Connectors
                </div>
                <div className="mt-1 text-lg font-semibold" data-testid="org-stat-connectors">
                  {summary.connector_count ?? 0}
                </div>
              </div>
              <div
                className="rounded border p-3"
                style={{ borderColor: 'var(--hugo-fill-border)' }}
              >
                <div className="text-xs" style={{ color: 'var(--hugo-ink-secondary)' }}>
                  Active Rules
                </div>
                <div className="mt-1 text-lg font-semibold" data-testid="org-stat-rules">
                  {summary.rule_count ?? 0}
                </div>
              </div>
            </div>

            <div className="grid grid-cols-1 gap-4 lg:grid-cols-2">
              <div
                data-testid="org-resources-panel"
                className="space-y-2 rounded border p-3"
                style={{ borderColor: 'var(--hugo-fill-border)' }}
              >
                <div className="text-xs font-semibold uppercase tracking-wide" style={{ color: 'var(--hugo-ink-secondary)' }}>
                  Shared Organization Bots
                </div>
                {(summary.shared_bots ?? []).length === 0 ? (
                  <p className="m-0 text-xs" style={{ color: 'var(--hugo-ink-secondary)' }}>
                    No shared bots configured yet.
                  </p>
                ) : (
                  <ul className="m-0 list-none space-y-2 p-0">
                    {(summary.shared_bots ?? []).map((bot) => (
                      <li
                        key={bot.id}
                        className="flex items-center justify-between gap-2 text-sm"
                      >
                        <div>
                          <div className="font-medium">
                            <OrgIdRevealLabel
                              displayName={bot.name}
                              rawId={bot.id}
                              testId={`org-bot-label-${bot.id}`}
                            />
                          </div>
                          {bot.description && (
                            <div className="text-xs" style={{ color: 'var(--hugo-ink-secondary)' }}>
                              {bot.description}
                            </div>
                          )}
                        </div>
                        {bot.approval_mode && (
                          <StatusPill
                            tone="info"
                            label={bot.approval_mode}
                            style={PILL_PAD_STYLE}
                          />
                        )}
                      </li>
                    ))}
                  </ul>
                )}
              </div>

              <div
                data-testid="org-rules-panel"
                className="space-y-2 rounded border p-3"
                style={{ borderColor: 'var(--hugo-fill-border)' }}
              >
                <div className="flex items-center justify-between gap-2">
                  <span
                    className="text-xs font-semibold uppercase tracking-wide"
                    style={{ color: 'var(--hugo-ink-secondary)' }}
                  >
                    Inherited Policy &amp; Approval Rules
                  </span>
                  <a
                    href="/portal/policies"
                    data-testid="org-manage-policies-link"
                    className="text-xs font-medium underline"
                    style={{ color: 'var(--hugo-identity-teal)' }}
                  >
                    Manage rules
                  </a>
                </div>
                {(summary.policy_rules ?? []).length === 0 ? (
                  <p className="m-0 text-xs" style={{ color: 'var(--hugo-ink-secondary)' }}>
                    Default organization approval policy applies to all members.
                  </p>
                ) : (
                  <ul className="m-0 list-none space-y-2 p-0">
                    {(summary.policy_rules ?? []).map((rule) => (
                      <li
                        key={rule.id}
                        className="flex items-start justify-between gap-2 text-xs"
                      >
                        <div>
                          <div className="font-medium">
                            <OrgIdRevealLabel
                              displayName={rule.rule_id}
                              rawId={rule.id}
                              testId={`org-rule-label-${rule.id}`}
                            />
                          </div>
                          <div className="font-mono text-[11px]" style={{ color: 'var(--hugo-ink-secondary)' }}>
                            {rule.when_cel}
                          </div>
                          {rule.reason && (
                            <div style={{ color: 'var(--hugo-ink-secondary)' }}>{rule.reason}</div>
                          )}
                        </div>
                        <StatusPill
                          tone={ruleEffectTone(rule.then)}
                          label={rule.then.toUpperCase()}
                          style={PILL_PAD_STYLE}
                        />
                      </li>
                    ))}
                  </ul>
                )}
              </div>
            </div>
          </CardContent>
        </Card>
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
                  style={OVAL_INPUT_STYLE}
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
                  style={OVAL_INPUT_STYLE}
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
                  className="hugo-focus-ring w-full border text-sm"
                  style={OVAL_SELECT_STYLE}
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
              <StatusPill tone="error" label="Action failed" style={PILL_PAD_STYLE} />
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
