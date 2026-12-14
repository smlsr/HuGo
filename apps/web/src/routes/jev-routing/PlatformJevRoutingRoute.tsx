import { useEffect, useState, type FormEvent } from 'react';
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
  formatDipPer1kUsd,
  formatMicrosUsd,
  useCreatePlatformJevProfileMutation,
  useDeletePlatformJevProfileMutation,
  usePlatformJevConfigQuery,
  usePutPlatformJevSettingsMutation,
  useUpdatePlatformJevProfileMutation,
  type CreateJevRoutingProfileRequest,
  type JevRoutingProfile,
  type UpdateJevRoutingProfileRequest,
} from './queries';

/**
 * S62 — Platform Admin: Auto & Routing Profiles (JEV) (`/admin/platform/model-routing`).
 * Level 1 maintenance for the JEV Prompt Decisioning Engine, mandatory dip fee
 * pricing (`jev-decision-dip` synced to `price_list`), dip revenue metrics across
 * Cloud / Team BYOK / Personal BYOK, and Platform Default profiles (`Auto`,
 * `Cost Savings`, `Balanced`, `Deep Reasoning`, `Fast Triage`, etc.).
 */
export function PlatformJevRoutingRoute() {
  const online = useOnlineStatus();
  const { hasPermission } = usePermissions();
  const canRead = hasPermission('platform_jev', 'read');
  const canWrite = hasPermission('platform_jev', 'write');

  const query = usePlatformJevConfigQuery(online && canRead);
  const saveSettings = usePutPlatformJevSettingsMutation();
  const createProfile = useCreatePlatformJevProfileMutation();
  const updateProfile = useUpdatePlatformJevProfileMutation();
  const deleteProfile = useDeletePlatformJevProfileMutation();

  const [engineEnabled, setEngineEnabled] = useState(true);
  const [classifierModel, setClassifierModel] = useState('gemini-2.5-flash');
  const [dipFeeMicros, setDipFeeMicros] = useState(500);
  const [includeTokens, setIncludeTokens] = useState(true);
  const [settingsReason, setSettingsReason] = useState('');
  const [settingsDirty, setSettingsDirty] = useState(false);
  const [feedback, setFeedback] = useState<string | null>(null);
  const [errorBanner, setErrorBanner] = useState<string | null>(null);

  const [modalOpen, setModalOpen] = useState(false);
  const [editingProfile, setEditingProfile] = useState<JevRoutingProfile | null>(null);
  const [modalError, setModalError] = useState<string | null>(null);

  useEffect(() => {
    if (!query.data || settingsDirty) return;
    setEngineEnabled(query.data.settings.enabled);
    setClassifierModel(query.data.settings.classifier_model);
    setDipFeeMicros(query.data.settings.dip_fee_micros);
    setIncludeTokens(query.data.settings.include_classifier_tokens);
  }, [query.data, settingsDirty]);

  if (!online) {
    return (
      <section data-testid="screen-platform-jev-routing" className="space-y-4">
        <ScreenState state="offline" />
      </section>
    );
  }

  if (query.isPending) {
    return (
      <section data-testid="screen-platform-jev-routing" className="space-y-4">
        <ScreenState state="loading" />
      </section>
    );
  }

  if (query.isError) {
    return (
      <section data-testid="screen-platform-jev-routing" className="space-y-4">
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
      <section data-testid="screen-platform-jev-routing" className="space-y-4">
        <ScreenState
          state="empty"
          emptyTitle="No JEV routing configuration found"
          emptyDescription="Initialize Platform JEV settings to configure Auto and custom routing profiles."
        />
      </section>
    );
  }

  const handleSaveSettings = async (e: FormEvent) => {
    e.preventDefault();
    setFeedback(null);
    setErrorBanner(null);
    try {
      await saveSettings.mutateAsync({
        enabled: engineEnabled,
        classifier_model: classifierModel,
        dip_fee_micros: Number(dipFeeMicros),
        include_classifier_tokens: includeTokens,
        expected_version: data.settings.version,
        ...(settingsReason.trim() ? { reason: settingsReason.trim() } : {}),
      });
      setSettingsReason('');
      setSettingsDirty(false);
      setFeedback('Platform JEV decisioning settings & dip pricing saved and synced to price_list.');
    } catch (err) {
      setErrorBanner(err instanceof Error ? err.message : 'Unable to save Platform JEV settings.');
    }
  };

  const handleToggleProfile = async (profile: JevRoutingProfile) => {
    setFeedback(null);
    setErrorBanner(null);
    try {
      await updateProfile.mutateAsync({
        profileId: profile.id,
        body: {
          enabled: !profile.enabled,
          expected_version: profile.version,
        },
      });
      setFeedback(
        `${profile.display_name} ${!profile.enabled ? 'enabled' : 'disabled'} at Platform level.`,
      );
    } catch (err) {
      setErrorBanner(err instanceof Error ? err.message : 'Unable to toggle profile.');
    }
  };

  const handleDeleteProfile = async (profile: JevRoutingProfile) => {
    setFeedback(null);
    setErrorBanner(null);
    try {
      await deleteProfile.mutateAsync(profile.id);
      setFeedback(`Deleted Platform profile ${profile.display_name}.`);
    } catch (err) {
      setErrorBanner(err instanceof Error ? err.message : 'Unable to delete profile.');
    }
  };

  const handleCreateSubmit = async (payload: CreateJevRoutingProfileRequest) => {
    setModalError(null);
    try {
      const created = await createProfile.mutateAsync(payload);
      setModalOpen(false);
      setFeedback(`Created Platform JEV profile ${created.display_name}.`);
    } catch (err) {
      setModalError(err instanceof Error ? err.message : 'Unable to create Platform profile.');
    }
  };

  const handleUpdateSubmit = async (profileId: string, payload: UpdateJevRoutingProfileRequest) => {
    setModalError(null);
    try {
      const updated = await updateProfile.mutateAsync({ profileId, body: payload });
      setModalOpen(false);
      setFeedback(`Updated Platform JEV profile ${updated.display_name}.`);
    } catch (err) {
      setModalError(err instanceof Error ? err.message : 'Unable to update Platform profile.');
    }
  };

  const classifierOptions = Array.from(
    new Set([classifierModel, ...(data.classifier_candidates ?? [])]),
  ).filter(Boolean);

  return (
    <section data-testid="screen-platform-jev-routing" className="space-y-6">
      <header className="flex flex-wrap items-start justify-between gap-4">
        <div className="space-y-1">
          <div className="flex flex-wrap items-center gap-2.5">
            <h1 className="m-0 text-xl font-semibold">Auto &amp; Routing Profiles (JEV)</h1>
            <StatusPill
              tone={data.settings.enabled ? 'ok' : 'warn'}
              label={data.settings.enabled ? 'JEV Engine Active' : 'JEV Engine Paused'}
              className="px-4 py-1"
            />
            <StatusPill
              tone="info"
              label={`Mandatory Dip · ${formatDipPer1kUsd(data.settings.dip_fee_micros)}`}
              className="px-4 py-1"
            />
          </div>
          <p className="m-0 text-sm" style={{ color: 'var(--hugo-ink-secondary)' }}>
            Configure the Platform JEV prompt decisioning model, per-dip fee (billed on every{' '}
            <strong>Auto</strong> or <strong>Custom Profile</strong> decision—even when JEV selects
            customer Team BYOK or Personal BYOK), and Platform Default routing profiles. Direct
            model selections bypass JEV with zero dip charge.
          </p>
        </div>
      </header>

      {feedback && (
        <div
          role="status"
          data-testid="platform-jev-feedback"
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
          data-testid="platform-jev-error"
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

      {/* Dip Billing Metrics Summary */}
      <div className="grid grid-cols-1 gap-4 sm:grid-cols-2 lg:grid-cols-4">
        <Card>
          <CardHeader className="pb-2">
            <CardDescription>Total JEV Dips Metered</CardDescription>
            <CardTitle data-testid="platform-jev-metric-total-dips" className="text-2xl">
              {data.metrics.total_dips.toLocaleString()}
            </CardTitle>
          </CardHeader>
          <CardContent className="text-xs" style={{ color: 'var(--hugo-ink-secondary)' }}>
            SKU: <code>{data.settings.dip_sku}</code>
          </CardContent>
        </Card>

        <Card>
          <CardHeader className="pb-2">
            <CardDescription>BYOK Dips Billed (Team + Personal)</CardDescription>
            <CardTitle data-testid="platform-jev-metric-byok-dips" className="text-2xl">
              {data.metrics.byok_dips_billed.toLocaleString()}
            </CardTitle>
          </CardHeader>
          <CardContent className="text-xs" style={{ color: 'var(--hugo-ink-secondary)' }}>
            Team BYOK: {data.metrics.team_byok_dips_billed.toLocaleString()} · Personal BYOK:{' '}
            {data.metrics.personal_byok_dips_billed.toLocaleString()}
          </CardContent>
        </Card>

        <Card>
          <CardHeader className="pb-2">
            <CardDescription>HuGo Cloud Dips Billed</CardDescription>
            <CardTitle data-testid="platform-jev-metric-cloud-dips" className="text-2xl">
              {data.metrics.cloud_dips_billed.toLocaleString()}
            </CardTitle>
          </CardHeader>
          <CardContent className="text-xs" style={{ color: 'var(--hugo-ink-secondary)' }}>
            Routed to HuGo Cloud Bifrost completions
          </CardContent>
        </Card>

        <Card>
          <CardHeader className="pb-2">
            <CardDescription>Total JEV Dip Revenue</CardDescription>
            <CardTitle data-testid="platform-jev-metric-revenue" className="text-2xl">
              {formatMicrosUsd(data.metrics.total_dip_revenue_micros)}
            </CardTitle>
          </CardHeader>
          <CardContent className="text-xs" style={{ color: 'var(--hugo-ink-secondary)' }}>
            Billed exclusively to HuGo Cloud ledger
          </CardContent>
        </Card>
      </div>

      {/* Engine Settings Card */}
      <Card>
        <CardHeader>
          <CardTitle>JEV Prompt Decisioning Engine &amp; Dip Pricing</CardTitle>
          <CardDescription>
            Updates synchronize the <code>{data.settings.dip_sku}</code> SKU in{' '}
            <code>price_list</code> immediately and record an immutable platform audit row.
          </CardDescription>
        </CardHeader>
        <CardContent>
          <form onSubmit={(e) => void handleSaveSettings(e)} className="space-y-4">
            <div className="grid grid-cols-1 gap-4 md:grid-cols-3">
              <label className="space-y-1 text-sm">
                <span className="font-medium">Decisioning Classifier Model</span>
                <select
                  data-testid="platform-jev-classifier-select"
                  value={classifierModel}
                  disabled={!canWrite || saveSettings.isPending}
                  onChange={(e) => {
                    setClassifierModel(e.target.value);
                    setSettingsDirty(true);
                  }}
                  className="hugo-focus-ring w-full rounded-md border px-3.5 py-2 text-sm disabled:opacity-60"
                  style={{
                    backgroundColor: 'var(--hugo-fill-control)',
                    borderColor: 'var(--hugo-fill-border-strong)',
                    color: 'var(--hugo-ink-primary)',
                  }}
                >
                  {classifierOptions.map((model) => (
                    <option key={model} value={model}>
                      {model}
                    </option>
                  ))}
                </select>
              </label>

              <label className="space-y-1 text-sm">
                <span className="font-medium">Per-Dip Fee (micro-dollars)</span>
                <input
                  type="number"
                  min={0}
                  max={10000000}
                  data-testid="platform-jev-dip-fee-input"
                  value={dipFeeMicros}
                  disabled={!canWrite || saveSettings.isPending}
                  onChange={(e) => {
                    setDipFeeMicros(Number(e.target.value));
                    setSettingsDirty(true);
                  }}
                  className="hugo-focus-ring w-full rounded-md border px-3.5 py-2 text-sm disabled:opacity-60"
                  style={{
                    backgroundColor: 'var(--hugo-fill-control)',
                    borderColor: 'var(--hugo-fill-border-strong)',
                    color: 'var(--hugo-ink-primary)',
                  }}
                />
                <span className="block text-xs" style={{ color: 'var(--hugo-ink-secondary)' }}>
                  Effective rate: <strong>{formatDipPer1kUsd(dipFeeMicros)}</strong> (
                  {formatMicrosUsd(dipFeeMicros)} / dip)
                </span>
              </label>

              <label className="space-y-1 text-sm">
                <span className="font-medium">Audit Reason (optional)</span>
                <input
                  type="text"
                  value={settingsReason}
                  disabled={!canWrite || saveSettings.isPending}
                  onChange={(e) => setSettingsReason(e.target.value)}
                  placeholder="e.g. Updated dip pricing for Q1"
                  className="hugo-focus-ring w-full rounded-md border px-3.5 py-2 text-sm disabled:opacity-60"
                  style={{
                    backgroundColor: 'var(--hugo-fill-control)',
                    borderColor: 'var(--hugo-fill-border-strong)',
                    color: 'var(--hugo-ink-primary)',
                  }}
                />
              </label>
            </div>

            <div className="flex flex-wrap items-center justify-between gap-4 pt-1">
              <div className="flex flex-wrap items-center gap-5 text-sm">
                <label className="inline-flex items-center gap-2">
                  <input
                    type="checkbox"
                    data-testid="platform-jev-enabled-toggle"
                    checked={engineEnabled}
                    disabled={!canWrite || saveSettings.isPending}
                    onChange={(e) => {
                      setEngineEnabled(e.target.checked);
                      setSettingsDirty(true);
                    }}
                  />
                  <span>Enable JEV Auto &amp; Custom Profile Decisioning</span>
                </label>

                <label className="inline-flex items-center gap-2">
                  <input
                    type="checkbox"
                    data-testid="platform-jev-include-tokens-toggle"
                    checked={includeTokens}
                    disabled={!canWrite || saveSettings.isPending}
                    onChange={(e) => {
                      setIncludeTokens(e.target.checked);
                      setSettingsDirty(true);
                    }}
                  />
                  <span>Include JEV classifier token usage in dip billing</span>
                </label>
              </div>

              {canWrite && (
                <Button
                  type="submit"
                  variant="primary"
                  className="px-5 py-2"
                  disabled={saveSettings.isPending}
                  data-testid="platform-jev-settings-save"
                >
                  {saveSettings.isPending ? 'Saving…' : 'Save JEV Engine Settings'}
                </Button>
              )}
            </div>
          </form>
        </CardContent>
      </Card>

      {/* Platform Default Profiles */}
      <Card>
        <CardHeader>
          <div className="flex flex-wrap items-center justify-between gap-3">
            <div>
              <CardTitle>Platform Default Routing Profiles</CardTitle>
              <CardDescription>
                Baseline profiles available across all Teams and Individual accounts unless disabled
                by a Team Admin. Hover or click any profile name to inspect its ULID.
              </CardDescription>
            </div>
            {canWrite && (
              <Button
                type="button"
                variant="primary"
                className="px-5 py-2"
                data-testid="platform-jev-profile-create"
                onClick={() => {
                  setEditingProfile(null);
                  setModalError(null);
                  setModalOpen(true);
                }}
              >
                New Platform Profile
              </Button>
            )}
          </div>
        </CardHeader>
        <CardContent>
          {data.profiles.length === 0 ? (
            <ScreenState
              state="empty"
              emptyTitle="No Platform routing profiles yet"
              emptyDescription="Create a Platform Default profile such as Auto or Cost Savings."
            />
          ) : (
            <div className="space-y-3">
              {data.profiles.map((profile) => (
                <div
                  key={profile.id}
                  data-testid="platform-jev-profile-row"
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
                        testId={`platform-jev-profile-label-${profile.slug}`}
                      />
                      <StatusPill
                        tone={profile.enabled ? 'ok' : 'idle'}
                        label={profile.enabled ? 'Enabled' : 'Disabled'}
                        className="px-3.5 py-0.5"
                      />
                      {profile.is_system && (
                        <StatusPill tone="info" label="System Default" className="px-3.5 py-0.5" />
                      )}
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
                    <div
                      className="flex flex-wrap gap-3 text-xs"
                      style={{ color: 'var(--hugo-ink-secondary)' }}
                    >
                      <span>
                        Weights: Cost <strong>{profile.cost_weight}</strong> · Quality{' '}
                        <strong>{profile.quality_weight}</strong> · Latency{' '}
                        <strong>{profile.latency_weight}</strong>
                      </span>
                      <span>
                        Thresholds: Simple ≤ {profile.simple_max_chars} chars · Complex ≥{' '}
                        {profile.complex_min_chars} chars
                      </span>
                      {profile.routing_rules?.prefer_byok && <span>· Prefers BYOK on ties</span>}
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

                  {canWrite && (
                    <div className="flex flex-wrap items-center gap-2">
                      <Button
                        type="button"
                        size="sm"
                        variant="outline"
                        className="px-4 py-1.5"
                        data-testid={`platform-jev-profile-toggle-${profile.id}`}
                        disabled={updateProfile.isPending}
                        onClick={() => void handleToggleProfile(profile)}
                      >
                        {profile.enabled ? 'Disable' : 'Enable'}
                      </Button>
                      <Button
                        type="button"
                        size="sm"
                        variant="outline"
                        className="px-4 py-1.5"
                        data-testid={`platform-jev-profile-edit-${profile.id}`}
                        onClick={() => {
                          setEditingProfile(profile);
                          setModalError(null);
                          setModalOpen(true);
                        }}
                      >
                        Edit
                      </Button>
                      {!profile.is_system && (
                        <Button
                          type="button"
                          size="sm"
                          variant="outline"
                          className="px-4 py-1.5"
                          data-testid={`platform-jev-profile-delete-${profile.id}`}
                          disabled={deleteProfile.isPending}
                          onClick={() => void handleDeleteProfile(profile)}
                        >
                          Delete
                        </Button>
                      )}
                    </div>
                  )}
                </div>
              ))}
            </div>
          )}
        </CardContent>
      </Card>

      <JevProfileFormModal
        open={modalOpen}
        onOpenChange={setModalOpen}
        scopeLabel="Platform"
        initialProfile={editingProfile}
        saving={createProfile.isPending || updateProfile.isPending}
        errorMessage={modalError}
        testIdPrefix="platform-jev-profile"
        onSubmitCreate={handleCreateSubmit}
        onSubmitUpdate={handleUpdateSubmit}
      />
    </section>
  );
}
