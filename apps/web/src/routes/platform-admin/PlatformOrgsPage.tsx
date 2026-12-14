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
type PlatformPlan = components['schemas']['PlatformPlan'];
type PlatformOrgCreateRequest = components['schemas']['PlatformOrgCreateRequest'];
type PlatformOrgUpdateRequest = components['schemas']['PlatformOrgUpdateRequest'];
type OrgKind = PlatformOrg['kind'];

const ORGS_QUERY_KEY = ['platform', 'orgs'] as const;
const PLANS_QUERY_KEY = ['platform', 'plans', 'orgs-picker'] as const;

const FALLBACK_PLAN_OPTIONS: ReadonlyArray<{ slug: string; label: string }> = [
  { slug: 'free', label: 'Free' },
  { slug: 'pro', label: 'Pro' },
  { slug: 'team', label: 'Team' },
];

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
 * S52 — Platform Admin Manage Organizations (`/admin/platform/orgs`, `CR-034`).
 *
 * Dedicated surface for managing Organizations: create and edit Teams/Orgs, assign
 * subscription plans, inspect members/bots/policy counts, and toggle Org-level
 * Cloud Inference (Bifrost) and Personal BYOK token allowances. User directory and
 * membership assignments live separately on Manage Users (`S57`).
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
  const canReadPlans = permissionsLoaded && perms.hasPermission('platform_plan', 'read');

  const [orgSearch, setOrgSearch] = useState('');
  const [orgKindFilter, setOrgKindFilter] = useState<'all' | 'org' | 'personal'>('all');
  const [showCreateForm, setShowCreateForm] = useState(false);
  const [createName, setCreateName] = useState('');
  const [createSlug, setCreateSlug] = useState('');
  const [createPlan, setCreatePlan] = useState('pro');
  const [createKind, setCreateKind] = useState<OrgKind>('org');
  const [createOwnerEmail, setCreateOwnerEmail] = useState('');
  const [createCloudInference, setCreateCloudInference] = useState(true);
  const [createAllowPersonalByok, setCreateAllowPersonalByok] = useState(true);

  const [editingOrgId, setEditingOrgId] = useState<string | null>(null);
  const [editOrgName, setEditOrgName] = useState('');
  const [editOrgSlug, setEditOrgSlug] = useState('');
  const [editOrgPlan, setEditOrgPlan] = useState('pro');
  const [editOrgKind, setEditOrgKind] = useState<OrgKind>('org');
  const [editCloudInference, setEditCloudInference] = useState(true);
  const [editAllowPersonalByok, setEditAllowPersonalByok] = useState(true);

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
          extractError(error, 'Unable to load Organizations.'),
        );
      }
      return data.items ?? [];
    },
  });

  const plansQuery = useQuery({
    queryKey: PLANS_QUERY_KEY,
    enabled: forcedState === undefined && canReadPlans && online,
    retry: false,
    queryFn: async (): Promise<PlatformPlan[]> => {
      try {
        const { data, response } = await api.GET('/api/v1/platform/plans');
        if (!response.ok || !data) {
          return [];
        }
        return (data.items ?? []).filter((p) => p.status === 'active');
      } catch {
        return [];
      }
    },
  });

  const planOptions = useMemo(() => {
    const live = plansQuery.data ?? [];
    if (live.length === 0) {
      return FALLBACK_PLAN_OPTIONS;
    }
    return live.map((p) => ({
      slug: p.slug,
      label: `${p.display_name} (${p.slug})`,
    }));
  }, [plansQuery.data]);

  const effectiveCreatePlan = useMemo(() => {
    if (planOptions.some((opt) => opt.slug === createPlan)) {
      return createPlan;
    }
    return planOptions[0]?.slug ?? createPlan;
  }, [planOptions, createPlan]);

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
      setCreateCloudInference(true);
      setCreateAllowPersonalByok(true);
      setBanner({
        tone: 'ok',
        statusLabel: 'Created',
        text: `Created organization "${created.name}" (${created.slug}).`,
      });
      await queryClient.invalidateQueries({ queryKey: ORGS_QUERY_KEY });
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
      await queryClient.invalidateQueries({ queryKey: ORGS_QUERY_KEY });
    },
    onError: (err) => {
      setBanner({
        tone: 'error',
        statusLabel: 'Update failed',
        text: err instanceof Error ? err.message : 'Unable to update organization.',
      });
    },
  });

  const allOrgs = orgsQuery.data ?? [];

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
        org.plan_id.toLowerCase().includes(q) ||
        (org.plan_name ?? '').toLowerCase().includes(q)
      );
    });
  }, [allOrgs, orgSearch, orgKindFilter]);

  if (forcedState === undefined && permissionsLoaded && !canRead) {
    return (
      <section data-testid="screen-platform-orgs" className="space-y-4">
        <div data-testid="shell-forbidden">
          <ScreenState
            state="error"
            errorMessage="You do not have permission to manage Organizations (missing platform_org:read)."
          />
        </div>
      </section>
    );
  }

  const resolvedState: ScreenLifecycleState = (() => {
    if (forcedState !== undefined) return forcedState;
    if (!online && !orgsQuery.data) return 'offline';
    if (!permissionsLoaded || orgsQuery.isPending) return 'loading';
    if (orgsQuery.isError) return 'error';
    if (allOrgs.length === 0) return 'empty';
    return 'ready';
  })();

  const orgCount = allOrgs.filter((org) => org.kind === 'org').length;
  const personalCount = allOrgs.filter((org) => org.kind === 'personal').length;

  function startEditOrg(org: PlatformOrg) {
    setEditingOrgId(org.id);
    setEditOrgName(org.name);
    setEditOrgSlug(org.slug);
    setEditOrgPlan(org.plan_id);
    setEditOrgKind(org.kind);
    setEditCloudInference(org.cloud_inference_enabled !== false);
    setEditAllowPersonalByok(org.allow_personal_byok !== false);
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
      plan_id: effectiveCreatePlan,
      kind: createKind,
      cloud_inference_enabled: createCloudInference,
      allow_personal_byok: createAllowPersonalByok,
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
        cloud_inference_enabled: editCloudInference,
        allow_personal_byok: editAllowPersonalByok,
      },
    });
  }

  return (
    <section data-testid="screen-platform-orgs" className="space-y-4">
      <header className="flex flex-wrap items-start justify-between gap-3">
        <div>
          <h1 className="m-0 text-xl font-semibold">Manage Organizations</h1>
          <p className="mt-1 text-sm" style={{ color: 'var(--hugo-ink-secondary)' }}>
            Create and manage shared Organizations, assign subscription plans, and control
            Org-level Cloud Inference (Bifrost) and Personal BYOK token allowances. Manage
            individual users and org memberships under Manage Users.
          </p>
        </div>
        <div className="flex flex-wrap items-center gap-2">
          <StatusPill
            tone={online ? 'ok' : 'warn'}
            label={online ? `${orgCount} orgs · ${personalCount} personal` : 'Offline'}
            data-testid="platform-orgs-status-pill"
            className="whitespace-nowrap shrink-0"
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
              Provision a new shared organization with assigned plan, optional initial owner, and
              inference governance defaults.
            </CardDescription>
          </CardHeader>
          <CardContent>
            <form onSubmit={handleCreateOrgSubmit} className="space-y-3">
              <div className="grid grid-cols-1 gap-3 md:grid-cols-5 md:items-end">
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
                    value={effectiveCreatePlan}
                    onChange={(e) => setCreatePlan(e.target.value)}
                    className="hugo-focus-ring w-full border text-sm"
                    style={OVAL_SELECT_STYLE}
                  >
                    {planOptions.map((p) => (
                      <option key={p.slug} value={p.slug}>
                        {p.label}
                      </option>
                    ))}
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
              </div>
              <div
                className="flex flex-wrap items-center gap-5 border-t pt-3 text-xs"
                style={{ borderColor: 'var(--hugo-fill-border)' }}
              >
                <label className="inline-flex items-center gap-2 font-medium">
                  <input
                    type="checkbox"
                    data-testid="platform-org-create-cloud-inference"
                    checked={createCloudInference}
                    onChange={(e) => setCreateCloudInference(e.target.checked)}
                  />
                  <span>Enable Cloud Inference (Bifrost)</span>
                </label>
                <label className="inline-flex items-center gap-2 font-medium">
                  <input
                    type="checkbox"
                    data-testid="platform-org-create-personal-byok"
                    checked={createAllowPersonalByok}
                    onChange={(e) => setCreateAllowPersonalByok(e.target.checked)}
                  />
                  <span>Allow Personal BYOK Tokens for Org Members</span>
                </label>
              </div>
            </form>
          </CardContent>
        </Card>
      )}

      <ScreenState
        state={resolvedState}
        emptyTitle="No organizations yet"
        emptyDescription="Create a Team / Org above to start managing workspace plans and inference governance."
        errorMessage={
          orgsQuery.error instanceof Error
            ? orgsQuery.error.message
            : 'Unable to load Organizations.'
        }
        onRetry={() => {
          void orgsQuery.refetch();
        }}
        retryTestId="platform-orgs-retry"
      >
        <Card>
          <CardHeader>
            <div className="flex flex-wrap items-center justify-between gap-3">
              <div>
                <CardTitle>Teams &amp; Organizations</CardTitle>
                <CardDescription>
                  Every tenant account, its tenancy classification (`Organization` vs `Personal`),
                  assigned plan, inference governance toggles, member count, shared bots, and
                  active policy rules.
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
                className="space-y-3 rounded border p-3"
                style={{ borderColor: 'var(--hugo-fill-border)' }}
              >
                <div className="grid grid-cols-1 gap-3 md:grid-cols-5 md:items-end">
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
                      {!planOptions.some((p) => p.slug === editOrgPlan) && (
                        <option value={editOrgPlan}>{editOrgPlan}</option>
                      )}
                      {planOptions.map((p) => (
                        <option key={p.slug} value={p.slug}>
                          {p.label}
                        </option>
                      ))}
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
                </div>
                <div
                  className="flex flex-wrap items-center gap-5 border-t pt-3 text-xs"
                  style={{ borderColor: 'var(--hugo-fill-border)' }}
                >
                  <label className="inline-flex items-center gap-2 font-medium">
                    <input
                      type="checkbox"
                      data-testid="platform-org-edit-cloud-inference"
                      checked={editCloudInference}
                      onChange={(e) => setEditCloudInference(e.target.checked)}
                    />
                    <span>Enable Cloud Inference (Bifrost)</span>
                  </label>
                  <label className="inline-flex items-center gap-2 font-medium">
                    <input
                      type="checkbox"
                      data-testid="platform-org-edit-personal-byok"
                      checked={editAllowPersonalByok}
                      onChange={(e) => setEditAllowPersonalByok(e.target.checked)}
                    />
                    <span>Allow Personal BYOK Tokens for Org Members</span>
                  </label>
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
                    <th className="py-2 pr-4">Inference Policies</th>
                    <th className="py-2 pr-4">Members</th>
                    <th className="py-2 pr-4">Bots</th>
                    <th className="py-2 pr-4">Rules</th>
                    {canWrite && <th className="py-2 text-right">Actions</th>}
                  </tr>
                </thead>
                <tbody>
                  {filteredOrgs.map((org) => {
                    const cloudOn = org.cloud_inference_enabled !== false;
                    const personalOn = org.allow_personal_byok !== false;
                    return (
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
                            className="whitespace-nowrap shrink-0"
                            style={PILL_PAD_STYLE}
                          />
                        </td>
                        <td className="py-2.5 pr-4">
                          <span className="font-medium">{org.plan_name || org.plan_id.toUpperCase()}</span>
                          {org.plan_name && (
                            <span
                              className="ml-1.5 font-mono text-xs uppercase"
                              style={{ color: 'var(--hugo-ink-muted)' }}
                            >
                              {org.plan_id}
                            </span>
                          )}
                        </td>
                        <td className="py-2.5 pr-4">
                          <div className="flex flex-wrap items-center gap-1.5">
                            <StatusPill
                              tone={cloudOn ? 'ok' : 'warn'}
                              label={cloudOn ? 'Cloud Inference On' : 'Cloud Inference Off'}
                              data-testid={`platform-org-cloud-inference-${org.id}`}
                              className="whitespace-nowrap shrink-0"
                              style={PILL_PAD_STYLE}
                            />
                            <StatusPill
                              tone={personalOn ? 'info' : 'warn'}
                              label={personalOn ? 'Personal Tokens On' : 'Personal Tokens Off'}
                              data-testid={`platform-org-personal-byok-${org.id}`}
                              className="whitespace-nowrap shrink-0"
                              style={PILL_PAD_STYLE}
                            />
                          </div>
                        </td>
                        <td className="py-2.5 pr-4 font-medium">
                          {org.member_count}
                          {typeof org.max_seats === 'number' && org.max_seats > 0 ? (
                            <span
                              className="text-xs font-normal"
                              style={{ color: 'var(--hugo-ink-muted)' }}
                            >
                              /{org.max_seats}
                            </span>
                          ) : null}
                        </td>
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
