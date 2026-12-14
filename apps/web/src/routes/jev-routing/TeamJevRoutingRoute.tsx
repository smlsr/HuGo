import { useEffect, useMemo, useState, type FormEvent } from 'react';
import { useOnlineStatus, usePermissions } from '../../app/auth';
import { EntityLabel } from '../../components/EntityLabel';
import {
  Button,
  Card,
  CardContent,
  CardDescription,
  CardHeader,
  CardTitle,
  ScreenState,
  StatusPill,
} from '../../components/ui';
import { JevProfileFormModal } from './JevProfileFormModal';
import {
  TeamJevOrgRequiredError,
  formatDipPer1kUsd,
  formatMicrosUsd,
  useCreateTeamJevProfileMutation,
  useDecideJevModelMutation,
  useDeleteTeamJevProfileMutation,
  usePutTeamJevPolicyMutation,
  useTeamJevConfigQuery,
  useUpdateTeamJevProfileMutation,
  type CreateJevRoutingProfileRequest,
  type JevDecideResponse,
  type JevRoutingProfile,
  type JevSelectionMode,
  type UpdateJevRoutingProfileRequest,
} from './queries';

/**
 * S58 — Team / Org Admin: Team Routing Profiles (JEV) (`/portal/model-routing`).
 * Level 2 governance: toggle which Platform Default profiles are available to
 * the Org, maintain Team-Specific Custom Routing Profiles, toggle whether Org
 * members can maintain Individual custom profiles (`allow_personal_routing_profiles`),
 * and test live JEV decisioning + dip billing behavior.
 */
export function TeamJevRoutingRoute() {
  const online = useOnlineStatus();
  const { hasPermission } = usePermissions();
  const canRead = hasPermission('team_jev', 'read');
  const canAdmin = hasPermission('team_jev', 'admin');
  const canUseInference = hasPermission('inference', 'use');

  const query = useTeamJevConfigQuery(online && canRead);
  const savePolicy = usePutTeamJevPolicyMutation();
  const createProfile = useCreateTeamJevProfileMutation();
  const updateProfile = useUpdateTeamJevProfileMutation();
  const deleteProfile = useDeleteTeamJevProfileMutation();
  const decideMutation = useDecideJevModelMutation();

  const [allowPersonal, setAllowPersonal] = useState(true);
  const [enabledPlatformIds, setEnabledPlatformIds] = useState<string[]>([]);
  const [policyDirty, setPolicyDirty] = useState(false);
  const [feedback, setFeedback] = useState<string | null>(null);
  const [errorBanner, setErrorBanner] = useState<string | null>(null);

  const [modalOpen, setModalOpen] = useState(false);
  const [editingProfile, setEditingProfile] = useState<JevRoutingProfile | null>(null);
  const [modalError, setModalError] = useState<string | null>(null);

  // Interactive JEV decisioning preview state
  const [testMode, setTestMode] = useState<JevSelectionMode>('auto');
  const [testProfileId, setTestProfileId] = useState('');
  const [testDirectRef, setTestDirectRef] = useState('cloud:google/gemini-2.5-flash');
  const [testPrompt, setTestPrompt] = useState(
    'Design a multi-step distributed SQL migration plan with RLS and zero-downtime rollback.',
  );
  const [testResult, setTestResult] = useState<JevDecideResponse | null>(null);
  const [testError, setTestError] = useState<string | null>(null);

  const allTestableProfiles = useMemo(() => {
    if (!query.data) return [] as JevRoutingProfile[];
    return [
      ...query.data.team_profiles.filter((p) => p.enabled),
      ...query.data.platform_profiles
        .filter((item) => item.enabled_for_team && item.profile.enabled)
        .map((item) => item.profile),
    ];
  }, [query.data]);

  useEffect(() => {
    if (!query.data || policyDirty) return;
    setAllowPersonal(query.data.allow_personal_routing_profiles);
    const activeIds = query.data.platform_profiles
      .filter((item) => item.enabled_for_team)
      .map((item) => item.profile.id);
    setEnabledPlatformIds(activeIds);
  }, [query.data, policyDirty]);

  useEffect(() => {
    if (allTestableProfiles.length === 0) {
      if (testProfileId !== '') setTestProfileId('');
      return;
    }
    if (!allTestableProfiles.some((p) => p.id === testProfileId)) {
      const preferred =
        allTestableProfiles.find((p) => p.slug !== 'auto') ?? allTestableProfiles[0];
      setTestProfileId(preferred?.id ?? '');
    }
  }, [allTestableProfiles, testProfileId]);

  if (!online) {
    return (
      <section data-testid="screen-team-jev-routing" className="space-y-4">
        <ScreenState state="offline" />
      </section>
    );
  }

  if (query.isPending) {
    return (
      <section data-testid="screen-team-jev-routing" className="space-y-4">
        <ScreenState state="loading" />
      </section>
    );
  }

  if (query.isError) {
    if (query.error instanceof TeamJevOrgRequiredError) {
      return (
        <section data-testid="screen-team-jev-routing" className="space-y-4">
          <Card>
            <CardHeader>
              <CardTitle>Team Routing Profiles require an Organization Account</CardTitle>
              <CardDescription>{query.error.message}</CardDescription>
            </CardHeader>
            <CardContent className="text-sm" style={{ color: 'var(--hugo-ink-secondary)' }}>
              Individual accounts manage their own personal routing profiles under{' '}
              <strong>Personal BYOK &amp; Models</strong> (<code>/settings/models</code>).
            </CardContent>
          </Card>
        </section>
      );
    }
    return (
      <section data-testid="screen-team-jev-routing" className="space-y-4">
        <ScreenState
          state="error"
          errorMessage={query.error.message}
          onRetry={() => void query.refetch()}
        />
      </section>
    );
  }

  const data = query.data;
  if (!data) {
    return (
      <section data-testid="screen-team-jev-routing" className="space-y-4">
        <ScreenState
          state="empty"
          emptyTitle="No Team JEV configuration available"
          emptyDescription="Configure Team routing policies to manage Auto and custom routing profiles."
        />
      </section>
    );
  }

  const togglePlatformProfileId = (id: string) => {
    setEnabledPlatformIds((prev) =>
      prev.includes(id) ? prev.filter((item) => item !== id) : [...prev, id],
    );
    setPolicyDirty(true);
  };

  const handleSavePolicy = async (e: FormEvent) => {
    e.preventDefault();
    setFeedback(null);
    setErrorBanner(null);
    try {
      await savePolicy.mutateAsync({
        allow_personal_routing_profiles: allowPersonal,
        enabled_platform_profile_ids: enabledPlatformIds,
        expected_version: data.version,
      });
      setPolicyDirty(false);
      setFeedback('Team JEV routing policy and Platform profile availability saved.');
    } catch (err) {
      setErrorBanner(err instanceof Error ? err.message : 'Unable to save Team JEV policy.');
    }
  };

  const handleCreateSubmit = async (payload: CreateJevRoutingProfileRequest) => {
    setModalError(null);
    try {
      const created = await createProfile.mutateAsync(payload);
      setModalOpen(false);
      setFeedback(`Created Team routing profile ${created.display_name}.`);
    } catch (err) {
      setModalError(err instanceof Error ? err.message : 'Unable to create Team profile.');
    }
  };

  const handleUpdateSubmit = async (profileId: string, payload: UpdateJevRoutingProfileRequest) => {
    setModalError(null);
    try {
      const updated = await updateProfile.mutateAsync({ profileId, body: payload });
      setModalOpen(false);
      setFeedback(`Updated Team routing profile ${updated.display_name}.`);
    } catch (err) {
      setModalError(err instanceof Error ? err.message : 'Unable to update Team profile.');
    }
  };

  const handleDeleteTeamProfile = async (profile: JevRoutingProfile) => {
    setFeedback(null);
    setErrorBanner(null);
    try {
      await deleteProfile.mutateAsync(profile.id);
      setFeedback(`Deleted Team routing profile ${profile.display_name}.`);
    } catch (err) {
      setErrorBanner(err instanceof Error ? err.message : 'Unable to delete Team profile.');
    }
  };

  const handleRunPreview = async (e: FormEvent) => {
    e.preventDefault();
    setTestError(null);
    setTestResult(null);
    if (testMode === 'profile' && !testProfileId) {
      setTestError('No enabled routing profiles are available to preview.');
      return;
    }
    try {
      const res = await decideMutation.mutateAsync({
        selection_mode: testMode,
        prompt: testPrompt,
        dry_run: true,
        ...(testMode === 'profile' ? { profile_id: testProfileId } : {}),
        ...(testMode === 'direct' ? { direct_model_ref: testDirectRef } : {}),
      });
      setTestResult(res);
    } catch (err) {
      setTestError(err instanceof Error ? err.message : 'Preview decision failed.');
    }
  };

  return (
    <section data-testid="screen-team-jev-routing" className="space-y-6">
      <header className="space-y-1">
        <div className="flex flex-wrap items-center gap-2.5">
          <h1 className="m-0 text-xl font-semibold">Team Routing Profiles (JEV)</h1>
          <EntityLabel
            id={data.account_id}
            displayName={data.account_name}
            className="text-sm font-medium"
            testId="team-jev-org-label"
          />
          <StatusPill
            tone={data.jev_enabled ? 'ok' : 'warn'}
            label={data.jev_enabled ? `JEV Dip · ${formatDipPer1kUsd(data.dip_fee_micros)}` : 'JEV Paused by Platform'}
            className="px-4 py-1"
          />
        </div>
        <p className="m-0 text-sm" style={{ color: 'var(--hugo-ink-secondary)' }}>
          Control which Platform JEV profiles are enabled for your Team, maintain Team-Specific
          custom routing profiles across Cloud Inference &amp; Team BYOK, and govern whether Org
          members can create Individual routing profiles.
        </p>
      </header>

      {feedback && (
        <div
          role="status"
          data-testid="team-jev-feedback"
          className="rounded-md border px-4 py-2.5 text-sm"
          style={{
            borderColor: 'var(--hugo-status-ok)',
            backgroundColor: 'var(--hugo-status-ok-surface)',
            color: 'var(--hugo-status-ok)',
          }}
        >
          {feedback}
        </div>
      )}

      {errorBanner && (
        <div
          role="alert"
          data-testid="team-jev-error"
          className="rounded-md border px-4 py-2.5 text-sm"
          style={{
            borderColor: 'var(--hugo-status-error)',
            backgroundColor: 'var(--hugo-status-error-surface)',
            color: 'var(--hugo-status-error)',
          }}
        >
          {errorBanner}
        </div>
      )}

      {/* Governance & Platform Profile Toggles */}
      <Card>
        <CardHeader>
          <CardTitle>Team JEV Governance &amp; Platform Default Profiles</CardTitle>
          <CardDescription>
            Choose which Platform profiles appear in your members&apos; model selectors and decide
            whether members may author personal JEV profiles. Every Auto or Profile call incurs a
            HuGo Cloud JEV dip charge, even when routed to Team BYOK or Personal BYOK keys.
          </CardDescription>
        </CardHeader>
        <CardContent>
          <form onSubmit={(e) => void handleSavePolicy(e)} className="space-y-4">
            <div
              className="flex flex-wrap items-center justify-between gap-3 rounded-lg border p-4"
              style={{
                borderColor: 'var(--hugo-fill-border)',
                backgroundColor: 'var(--hugo-surface-subtle)',
              }}
            >
              <label className="inline-flex items-start gap-3 text-sm">
                <input
                  type="checkbox"
                  data-testid="team-jev-allow-personal-toggle"
                  checked={allowPersonal}
                  disabled={!canAdmin || savePolicy.isPending}
                  onChange={(e) => {
                    setAllowPersonal(e.target.checked);
                    setPolicyDirty(true);
                  }}
                  className="mt-1"
                />
                <span>
                  <strong className="block">Allow Individual Custom Routing Profiles</strong>
                  <span className="text-xs" style={{ color: 'var(--hugo-ink-secondary)' }}>
                    When disabled, Org members see a Team Policy notice and cannot create or edit
                    personal JEV routing profiles (server returns 403).
                  </span>
                </span>
              </label>
              <StatusPill
                tone={allowPersonal ? 'ok' : 'warn'}
                label={allowPersonal ? 'Personal Profiles Allowed' : 'Personal Profiles Blocked'}
                className="px-4 py-1"
              />
            </div>

            <div className="space-y-2.5">
              <h3 className="m-0 text-sm font-semibold">Platform Default Profiles</h3>
              {data.platform_profiles.map((item) => {
                const checked = enabledPlatformIds.includes(item.profile.id);
                return (
                  <label
                    key={item.profile.id}
                    className="flex flex-wrap items-center justify-between gap-3 rounded-lg border px-4 py-3 text-sm"
                    style={{
                      borderColor: 'var(--hugo-fill-border)',
                      backgroundColor: 'var(--hugo-surface-subtle)',
                    }}
                  >
                    <span className="flex items-start gap-3">
                      <input
                        type="checkbox"
                        data-testid={`team-jev-platform-toggle-${item.profile.id}`}
                        data-profile-slug={item.profile.slug}
                        checked={checked}
                        disabled={!canAdmin || !item.profile.enabled || savePolicy.isPending}
                        onChange={() => togglePlatformProfileId(item.profile.id)}
                        className="mt-1"
                      />
                      <span>
                        <span className="flex flex-wrap items-center gap-2">
                          <EntityLabel
                            id={item.profile.id}
                            displayName={item.profile.display_name}
                            nested
                            className="font-medium"
                          />
                          <StatusPill
                            tone="idle"
                            label={`Max Tier: ${item.profile.max_cost_tier}`}
                            className="px-3 py-0.5"
                          />
                        </span>
                        <span
                          className="block text-xs"
                          style={{ color: 'var(--hugo-ink-secondary)' }}
                        >
                          {item.profile.description}
                        </span>
                      </span>
                    </span>
                    <StatusPill
                      tone={checked && item.profile.enabled ? 'ok' : 'idle'}
                      label={
                        !item.profile.enabled
                          ? 'Disabled by Platform'
                          : checked
                            ? 'Available to Team'
                            : 'Hidden from Team'
                      }
                      className="px-3.5 py-0.5"
                    />
                  </label>
                );
              })}
            </div>

            {canAdmin && (
              <div className="flex justify-end">
                <Button
                  type="submit"
                  variant="primary"
                  className="px-5 py-2"
                  disabled={savePolicy.isPending}
                  data-testid="team-jev-policy-save"
                >
                  {savePolicy.isPending ? 'Saving Policy…' : 'Save Team Policy'}
                </Button>
              </div>
            )}
          </form>
        </CardContent>
      </Card>

      {/* Team-Specific Custom Profiles */}
      <Card>
        <CardHeader>
          <div className="flex flex-wrap items-center justify-between gap-3">
            <div>
              <CardTitle>Team-Specific Custom Routing Profiles</CardTitle>
              <CardDescription>
                Tailor JEV routing to your organization&apos;s Cloud Inference and Team BYOK models
                (e.g. &ldquo;Acme Cost Savings&rdquo; or &ldquo;Acme Engineering Max&rdquo;).
              </CardDescription>
            </div>
            {canAdmin && (
              <Button
                type="button"
                variant="primary"
                className="px-5 py-2"
                data-testid="team-jev-profile-create"
                onClick={() => {
                  setEditingProfile(null);
                  setModalError(null);
                  setModalOpen(true);
                }}
              >
                New Team Profile
              </Button>
            )}
          </div>
        </CardHeader>
        <CardContent>
          {data.team_profiles.length === 0 ? (
            <ScreenState
              state="empty"
              emptyTitle="No Team-Specific JEV profiles yet"
              emptyDescription="Create a Team routing profile to optimize cost, quality, and Team BYOK preference for your org."
            />
          ) : (
            <div className="space-y-3">
              {data.team_profiles.map((profile) => (
                <div
                  key={profile.id}
                  data-testid="team-jev-profile-row"
                  data-profile-slug={profile.slug}
                  className="flex flex-wrap items-start justify-between gap-4 rounded-lg border p-4"
                  style={{
                    borderColor: 'var(--hugo-fill-border)',
                    backgroundColor: 'var(--hugo-surface-subtle)',
                  }}
                >
                  <div className="min-w-0 flex-1 space-y-1.5">
                    <div className="flex flex-wrap items-center gap-2">
                      <EntityLabel
                        id={profile.id}
                        displayName={profile.display_name}
                        className="text-sm font-semibold"
                        testId={`team-jev-profile-label-${profile.slug}`}
                      />
                      <StatusPill
                        tone={profile.enabled ? 'ok' : 'idle'}
                        label={profile.enabled ? 'Enabled' : 'Disabled'}
                        className="px-3.5 py-0.5"
                      />
                      <StatusPill
                        tone="idle"
                        label={`Max Tier: ${profile.max_cost_tier}`}
                        className="px-3.5 py-0.5"
                      />
                      <StatusPill tone="warn" label="JEV Dip Billed" className="px-3.5 py-0.5" />
                    </div>
                    <p className="m-0 text-xs" style={{ color: 'var(--hugo-ink-secondary)' }}>
                      {profile.description || 'No description provided.'}
                    </p>
                    <div className="text-xs" style={{ color: 'var(--hugo-ink-secondary)' }}>
                      Weights: Cost <strong>{profile.cost_weight}</strong> · Quality{' '}
                      <strong>{profile.quality_weight}</strong> · Latency{' '}
                      <strong>{profile.latency_weight}</strong>
                      {profile.routing_rules?.prefer_byok ? ' · Prefers Team/Personal BYOK' : ''}
                    </div>
                    {profile.candidate_models.length > 0 && (
                      <div className="flex flex-wrap gap-1.5 pt-1">
                        {profile.candidate_models.map((m) => (
                          <span
                            key={m}
                            className="rounded-full border px-3 py-0.5 font-mono text-xs"
                            style={{
                              borderColor: 'var(--hugo-fill-border-strong)',
                              backgroundColor: 'var(--hugo-fill-control)',
                            }}
                          >
                            {m}
                          </span>
                        ))}
                      </div>
                    )}
                  </div>

                  {canAdmin && (
                    <div className="flex flex-wrap items-center gap-2">
                      <Button
                        type="button"
                        size="sm"
                        variant="outline"
                        className="px-4 py-1.5"
                        data-testid={`team-jev-profile-edit-${profile.id}`}
                        onClick={() => {
                          setEditingProfile(profile);
                          setModalError(null);
                          setModalOpen(true);
                        }}
                      >
                        Edit
                      </Button>
                      <Button
                        type="button"
                        size="sm"
                        variant="outline"
                        className="px-4 py-1.5"
                        data-testid={`team-jev-profile-delete-${profile.id}`}
                        disabled={deleteProfile.isPending}
                        onClick={() => void handleDeleteTeamProfile(profile)}
                      >
                        Delete
                      </Button>
                    </div>
                  )}
                </div>
              ))}
            </div>
          )}
        </CardContent>
      </Card>

      {/* Live JEV Decisioning & Dip Billing Preview */}
      {canUseInference && (
        <Card>
          <CardHeader>
            <CardTitle>JEV Decisioning &amp; Dip Billing Preview (Dry Run)</CardTitle>
            <CardDescription>
              Test how JEV selects a model for Auto vs Custom Profile vs Direct Model selection and
              verify dip cost attribution without billing a real request.
            </CardDescription>
          </CardHeader>
          <CardContent>
            <form onSubmit={(e) => void handleRunPreview(e)} className="space-y-3">
              <div className="grid grid-cols-1 gap-3 sm:grid-cols-2">
                <label className="space-y-1 text-sm">
                  <span className="font-medium">Selection Mode</span>
                  <select
                    data-testid="team-jev-test-mode"
                    value={testMode}
                    onChange={(e) => setTestMode(e.target.value as JevSelectionMode)}
                    className="hugo-focus-ring w-full rounded-md border px-3.5 py-2 text-sm"
                    style={{
                      backgroundColor: 'var(--hugo-fill-control)',
                      borderColor: 'var(--hugo-fill-border-strong)',
                      color: 'var(--hugo-ink-primary)',
                    }}
                  >
                    <option value="auto">Auto (JEV · Dip billed)</option>
                    <option value="profile">Custom Routing Profile (JEV · Dip billed)</option>
                    <option value="direct">Direct Model (No JEV · Zero dip)</option>
                  </select>
                </label>

                {testMode === 'profile' && (
                  <label className="space-y-1 text-sm">
                    <span className="font-medium">Profile</span>
                    <select
                      value={testProfileId}
                      onChange={(e) => setTestProfileId(e.target.value)}
                      className="hugo-focus-ring w-full rounded-md border px-3.5 py-2 text-sm"
                      style={{
                        backgroundColor: 'var(--hugo-fill-control)',
                        borderColor: 'var(--hugo-fill-border-strong)',
                        color: 'var(--hugo-ink-primary)',
                      }}
                    >
                      {allTestableProfiles.map((p) => (
                        <option key={p.id} value={p.id}>
                          {p.display_name} ({p.scope})
                        </option>
                      ))}
                    </select>
                  </label>
                )}

                {testMode === 'direct' && (
                  <label className="space-y-1 text-sm">
                    <span className="font-medium">Direct Model Reference</span>
                    <input
                      type="text"
                      value={testDirectRef}
                      onChange={(e) => setTestDirectRef(e.target.value)}
                      className="hugo-focus-ring w-full rounded-md border px-3.5 py-2 text-sm"
                      style={{
                        backgroundColor: 'var(--hugo-fill-control)',
                        borderColor: 'var(--hugo-fill-border-strong)',
                        color: 'var(--hugo-ink-primary)',
                      }}
                    />
                  </label>
                )}
              </div>

              <label className="block space-y-1 text-sm">
                <span className="font-medium">Sample Prompt</span>
                <textarea
                  rows={2}
                  data-testid="team-jev-test-prompt"
                  value={testPrompt}
                  onChange={(e) => setTestPrompt(e.target.value)}
                  className="hugo-focus-ring w-full rounded-md border px-3.5 py-2 text-sm"
                  style={{
                    backgroundColor: 'var(--hugo-fill-control)',
                    borderColor: 'var(--hugo-fill-border-strong)',
                    color: 'var(--hugo-ink-primary)',
                  }}
                />
              </label>

              <div className="flex items-center gap-3">
                <Button
                  type="submit"
                  variant="outline"
                  className="px-5 py-2"
                  data-testid="team-jev-test-run"
                  disabled={decideMutation.isPending}
                >
                  {decideMutation.isPending ? 'Evaluating…' : 'Preview JEV Decision'}
                </Button>
              </div>

              {testError && (
                <div role="alert" className="text-sm" style={{ color: 'var(--hugo-status-error)' }}>
                  {testError}
                </div>
              )}

              {testResult && (
                <div
                  data-testid="team-jev-test-result"
                  className="space-y-2 rounded-lg border p-4 text-sm"
                  style={{
                    borderColor: 'var(--hugo-fill-border-strong)',
                    backgroundColor: 'var(--hugo-surface-subtle)',
                  }}
                >
                  <div className="flex flex-wrap items-center gap-2">
                    <strong>{testResult.resolved_model_display_name}</strong>
                    <code className="text-xs">{testResult.resolved_model}</code>
                    <StatusPill
                      tone={testResult.jev_invoked ? 'warn' : 'ok'}
                      label={
                        testResult.jev_invoked
                          ? `JEV Dip Est. ${formatMicrosUsd(testResult.dip_cost_micros)}`
                          : 'Direct · No JEV dip ($0.00)'
                      }
                      className="px-3.5 py-0.5"
                    />
                    <StatusPill
                      tone="info"
                      label={`Key: ${testResult.key_source} · Completion: ${testResult.completion_billing_source}`}
                      className="px-3.5 py-0.5"
                    />
                  </div>
                  <p className="m-0 text-xs" style={{ color: 'var(--hugo-ink-secondary)' }}>
                    {testResult.rationale}
                  </p>
                </div>
              )}
            </form>
          </CardContent>
        </Card>
      )}

      <JevProfileFormModal
        open={modalOpen}
        onOpenChange={setModalOpen}
        scopeLabel="Team"
        initialProfile={editingProfile}
        saving={createProfile.isPending || updateProfile.isPending}
        errorMessage={modalError}
        testIdPrefix="team-jev-profile"
        onSubmitCreate={handleCreateSubmit}
        onSubmitUpdate={handleUpdateSubmit}
      />
    </section>
  );
}
