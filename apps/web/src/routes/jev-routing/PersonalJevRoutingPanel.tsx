import { useState } from 'react';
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
  useCreateMyJevProfileMutation,
  useDeleteMyJevProfileMutation,
  useMyJevRoutingConfigQuery,
  useUpdateMyJevProfileMutation,
  type CreateJevRoutingProfileRequest,
  type JevRoutingProfile,
  type UpdateJevRoutingProfileRequest,
} from './queries';

export interface PersonalJevRoutingPanelProps {
  readonly compact?: boolean;
}

/**
 * Level 3 — Individual / User Custom JEV Routing Profiles panel.
 * Embedded on S55 (`/settings/models`) and the User Settings Drawer.
 *   - Standalone `individual` accounts can always create & maintain personal JEV profiles.
 *   - Org members can create & maintain personal JEV profiles ONLY when their Team/Org
 *     Admin enables `allow_personal_routing_profiles`; otherwise displays a clear Team
 *     Policy notice and disables creation controls (enforced server-side with 403).
 */
export function PersonalJevRoutingPanel({ compact = false }: PersonalJevRoutingPanelProps) {
  const online = useOnlineStatus();
  const { hasPermission } = usePermissions();
  const canRead = hasPermission('user_jev', 'read');
  const canWrite = hasPermission('user_jev', 'write');

  const query = useMyJevRoutingConfigQuery(online && canRead);
  const createProfile = useCreateMyJevProfileMutation();
  const updateProfile = useUpdateMyJevProfileMutation();
  const deleteProfile = useDeleteMyJevProfileMutation();

  const [modalOpen, setModalOpen] = useState(false);
  const [editingProfile, setEditingProfile] = useState<JevRoutingProfile | null>(null);
  const [modalError, setModalError] = useState<string | null>(null);
  const [feedback, setFeedback] = useState<string | null>(null);
  const [errorBanner, setErrorBanner] = useState<string | null>(null);

  if (!canRead) {
    return null;
  }

  if (!online) {
    return (
      <div data-testid="my-jev-routing-panel">
        <ScreenState state="offline" />
      </div>
    );
  }

  if (query.isPending) {
    return (
      <div data-testid="my-jev-routing-panel">
        <ScreenState state="loading" />
      </div>
    );
  }

  if (query.isError) {
    return (
      <div data-testid="my-jev-routing-panel">
        <ScreenState
          state="error"
          errorMessage={query.error.message}
          onRetry={() => void query.refetch()}
        />
      </div>
    );
  }

  const data = query.data;
  if (!data) {
    return null;
  }

  const canManage = canWrite && data.can_manage_personal_profiles;

  const handleCreateSubmit = async (payload: CreateJevRoutingProfileRequest) => {
    setModalError(null);
    try {
      const created = await createProfile.mutateAsync(payload);
      setModalOpen(false);
      setFeedback(`Created personal JEV profile ${created.display_name}.`);
    } catch (err) {
      setModalError(err instanceof Error ? err.message : 'Unable to create personal profile.');
    }
  };

  const handleUpdateSubmit = async (profileId: string, payload: UpdateJevRoutingProfileRequest) => {
    setModalError(null);
    try {
      const updated = await updateProfile.mutateAsync({ profileId, body: payload });
      setModalOpen(false);
      setFeedback(`Updated personal JEV profile ${updated.display_name}.`);
    } catch (err) {
      setModalError(err instanceof Error ? err.message : 'Unable to update personal profile.');
    }
  };

  const handleDelete = async (profile: JevRoutingProfile) => {
    setFeedback(null);
    setErrorBanner(null);
    try {
      await deleteProfile.mutateAsync(profile.id);
      setFeedback(`Deleted personal JEV profile ${profile.display_name}.`);
    } catch (err) {
      setErrorBanner(err instanceof Error ? err.message : 'Unable to delete personal profile.');
    }
  };

  return (
    <div data-testid="my-jev-routing-panel" className="space-y-4">
      <Card>
        <CardHeader>
          <div className="flex flex-wrap items-center justify-between gap-3">
            <div>
              <div className="flex flex-wrap items-center gap-2">
                <CardTitle>Personal JEV Routing Profiles</CardTitle>
                <StatusPill
                  tone="warn"
                  label={`JEV Dip · ${formatDipPer1kUsd(data.dip_fee_micros)}`}
                  className="px-3.5 py-0.5"
                />
              </div>
              <CardDescription>
                Create custom JEV prompt-decisioning profiles targeting your eligible Cloud, Team
                BYOK, and Personal BYOK models. Choosing a concrete model directly avoids JEV and
                incurs zero dip charge.
              </CardDescription>
            </div>

            <Button
              type="button"
              size="sm"
              variant="primary"
              className="px-4 py-1.5"
              data-testid="my-jev-profile-create"
              disabled={!canManage}
              onClick={() => {
                setEditingProfile(null);
                setModalError(null);
                setModalOpen(true);
              }}
            >
              New Personal Profile
            </Button>
          </div>
        </CardHeader>

        <CardContent className="space-y-4">
          <div
            data-testid="my-jev-policy-notice"
            className="rounded-md border px-4 py-2.5 text-xs"
            style={{
              borderColor: data.can_manage_personal_profiles
                ? 'var(--hugo-fill-border-strong)'
                : 'var(--hugo-status-warn)',
              backgroundColor: data.can_manage_personal_profiles
                ? 'var(--hugo-surface-subtle)'
                : 'var(--hugo-status-warn-surface)',
              color: data.can_manage_personal_profiles
                ? 'var(--hugo-ink-secondary)'
                : 'var(--hugo-status-warn)',
            }}
          >
            {data.personal_profiles_policy_notice}
          </div>

          {feedback && (
            <div
              role="status"
              data-testid="my-jev-feedback"
              className="rounded-md border px-4 py-2 text-xs"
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
              className="rounded-md border px-4 py-2 text-xs"
              style={{
                borderColor: 'var(--hugo-status-error)',
                backgroundColor: 'var(--hugo-status-error-surface)',
                color: 'var(--hugo-status-error)',
              }}
            >
              {errorBanner}
            </div>
          )}

          {data.personal_profiles.length === 0 ? (
            <p className="m-0 text-xs" style={{ color: 'var(--hugo-ink-secondary)' }}>
              {data.can_manage_personal_profiles
                ? 'You have not created any personal JEV routing profiles yet.'
                : 'Personal routing profiles are disabled by your Team/Org Admin.'}
            </p>
          ) : (
            <div className="space-y-2.5">
              {data.personal_profiles.map((profile) => (
                <div
                  key={profile.id}
                  data-testid="my-jev-profile-row"
                  data-profile-slug={profile.slug}
                  className="flex flex-wrap items-start justify-between gap-3 rounded-lg border p-3.5"
                  style={{
                    borderColor: 'var(--hugo-fill-border)',
                    backgroundColor: 'var(--hugo-surface-subtle)',
                  }}
                >
                  <div className="min-w-0 flex-1 space-y-1">
                    <div className="flex flex-wrap items-center gap-2">
                      <EntityLabel
                        id={profile.id}
                        displayName={profile.display_name}
                        className="text-sm font-semibold"
                        testId={`my-jev-profile-label-${profile.slug}`}
                      />
                      <StatusPill
                        tone="info"
                        label={`Max Tier: ${profile.max_cost_tier}`}
                        className="px-3 py-0.5"
                      />
                      <StatusPill tone="warn" label="JEV Dip" className="px-3 py-0.5" />
                    </div>
                    {profile.description && (
                      <p className="m-0 text-xs" style={{ color: 'var(--hugo-ink-secondary)' }}>
                        {profile.description}
                      </p>
                    )}
                    <div className="text-xs" style={{ color: 'var(--hugo-ink-secondary)' }}>
                      Weights: Cost {profile.cost_weight} · Quality {profile.quality_weight} ·
                      Latency {profile.latency_weight}
                    </div>
                  </div>

                  {canManage && (
                    <div className="flex flex-wrap items-center gap-2">
                      <Button
                        type="button"
                        size="sm"
                        variant="outline"
                        className="px-4 py-1.5"
                        data-testid={`my-jev-profile-edit-${profile.id}`}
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
                        data-testid={`my-jev-profile-delete-${profile.id}`}
                        disabled={deleteProfile.isPending}
                        onClick={() => void handleDelete(profile)}
                      >
                        Delete
                      </Button>
                    </div>
                  )}
                </div>
              ))}
            </div>
          )}

          {!compact && (
            <div className="space-y-2 border-t pt-3" style={{ borderColor: 'var(--hugo-fill-border)' }}>
              <h3 className="m-0 text-xs font-semibold uppercase tracking-wide" style={{ color: 'var(--hugo-ink-secondary)' }}>
                Available Platform &amp; Team JEV Profiles ({data.platform_profiles.length + data.team_profiles.length})
              </h3>
              <div className="flex flex-wrap gap-2">
                {data.platform_profiles.map((p) => (
                  <span
                    key={p.id}
                    className="inline-flex items-center gap-1.5 rounded-full border px-3.5 py-1 text-xs"
                    style={{
                      borderColor: 'var(--hugo-fill-border-strong)',
                      backgroundColor: 'var(--hugo-fill-control)',
                    }}
                  >
                    <EntityLabel id={p.id} displayName={p.display_name} nested />
                    <span style={{ color: 'var(--hugo-ink-secondary)' }}>· Platform · JEV Dip</span>
                  </span>
                ))}
                {data.team_profiles.map((p) => (
                  <span
                    key={p.id}
                    className="inline-flex items-center gap-1.5 rounded-full border px-3.5 py-1 text-xs"
                    style={{
                      borderColor: 'var(--hugo-fill-border-strong)',
                      backgroundColor: 'var(--hugo-fill-control)',
                    }}
                  >
                    <EntityLabel id={p.id} displayName={p.display_name} nested />
                    <span style={{ color: 'var(--hugo-ink-secondary)' }}>· Team · JEV Dip</span>
                  </span>
                ))}
              </div>
            </div>
          )}
        </CardContent>
      </Card>

      <JevProfileFormModal
        open={modalOpen}
        onOpenChange={setModalOpen}
        scopeLabel="Personal"
        initialProfile={editingProfile}
        saving={createProfile.isPending || updateProfile.isPending}
        errorMessage={modalError}
        testIdPrefix="my-jev-profile"
        onSubmitCreate={handleCreateSubmit}
        onSubmitUpdate={handleUpdateSubmit}
      />
    </div>
  );
}
