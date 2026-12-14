import { useEffect, useMemo, useState, type CSSProperties, type FormEvent } from 'react';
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
  EntityLabel,
  Input,
  ScreenState,
  StatusPill,
  Switch,
  type ScreenLifecycleState,
  type StatusTone,
} from '../../components/ui';

type PipelineConfig = components['schemas']['PipelineConfig'];
type PipelinePromptStage = components['schemas']['PipelinePromptStage'];
type PipelinePromptRelease = components['schemas']['PipelinePromptRelease'];
type PipelinePromptReleaseListResponse = components['schemas']['PipelinePromptReleaseListResponse'];
type PublishPipelinePromptRequest = components['schemas']['PublishPipelinePromptRequest'];
type StageModelRole = PipelinePromptStage['model_role'];

const PIPELINE_PROMPTS_QUERY_KEY = ['platform', 'pipeline-prompts'] as const;
const MODEL_ROLES: readonly StageModelRole[] = ['fast', 'balanced', 'frontier', 'reasoning'];
const INTERPOLATION_VARS = [
  '{{bot_display_name}}',
  '{{org_name}}',
  '{{member_display_name}}',
  '{{device_name}}',
] as const;

const BTN_STYLE: CSSProperties = {
  paddingInline: '14px',
};

const PILL_STYLE: CSSProperties = {
  paddingInline: '12px',
};

const SELECT_STYLE: CSSProperties = {
  minHeight: 'var(--hugo-control-height-md)',
  paddingInline: '14px',
  borderRadius: 'var(--hugo-radius-md)',
  backgroundColor: 'var(--hugo-fill-subtle)',
  color: 'var(--hugo-ink-primary)',
  borderColor: 'var(--hugo-fill-border-strong)',
  fontSize: 'var(--hugo-type-body-size)',
  fontFamily: 'var(--hugo-type-font-sans)',
};

function extractError(error: unknown, fallback: string): string {
  if (error && typeof error === 'object') {
    const rec = error as Record<string, unknown>;
    if (typeof rec.detail === 'string' && rec.detail.trim()) return rec.detail;
    if (typeof rec.title === 'string' && rec.title.trim()) return rec.title;
  }
  if (error instanceof Error && error.message) return error.message;
  return fallback;
}

function cloneStages(stages: readonly PipelinePromptStage[]): PipelinePromptStage[] {
  return stages.map((st) => ({ ...st }));
}

/**
 * S60 — Platform Pipeline & Prompts (`/admin/platform/pipeline-prompts`, `CR-035`).
 *
 * View, edit, version, publish, inspect, and restore the Platform-wide multi-stage
 * agent execution pipeline configuration & prompt templates distributed to members,
 * companions, and `hugod` nodes via `GET /api/v1/runtime/pipeline-prompts`.
 */
export function PlatformPipelinePromptsPage() {
  const api = useApiClient();
  const perms = usePermissions();
  const online = useOnlineStatus();
  const queryClient = useQueryClient();

  const permissionsLoaded = perms.permissionsLoaded;
  const canRead = permissionsLoaded && perms.hasPermission('platform_pipeline', 'read');
  const canWrite = permissionsLoaded && perms.hasPermission('platform_pipeline', 'write');

  const [draftConfig, setDraftConfig] = useState<PipelineConfig | null>(null);
  const [draftStages, setDraftStages] = useState<PipelinePromptStage[]>([]);
  const [selectedStageKey, setSelectedStageKey] = useState<string>('pre_ai_safety');
  const [releaseNotes, setReleaseNotes] = useState<string>('');
  const [hydratedVersion, setHydratedVersion] = useState<number | null>(null);
  const [isDirty, setIsDirty] = useState<boolean>(false);

  const [inspectedRelease, setInspectedRelease] = useState<PipelinePromptRelease | null>(null);
  const [inspectLoadingVersion, setInspectLoadingVersion] = useState<number | null>(null);
  const [restoringVersion, setRestoringVersion] = useState<number | null>(null);

  const [banner, setBanner] = useState<{
    tone: StatusTone;
    statusLabel: string;
    text: string;
  } | null>(null);

  const listQuery = useQuery({
    queryKey: PIPELINE_PROMPTS_QUERY_KEY,
    enabled: canRead && online,
    queryFn: async (): Promise<PipelinePromptReleaseListResponse> => {
      const { data, error, response } = await api.GET('/api/v1/platform/pipeline-prompts');
      if (error || !response.ok || !data) {
        throw new Error(extractError(error, 'Unable to load platform pipeline & prompt releases.'));
      }
      return data;
    },
  });

  const latest = listQuery.data?.latest ?? null;
  const versions = listQuery.data?.versions ?? [];

  useEffect(() => {
    if (!latest) return;
    if (hydratedVersion !== null && latest.version < hydratedVersion) return;
    if (isDirty && hydratedVersion === latest.version) return;
    if (hydratedVersion === latest.version) return;
    setDraftConfig({ ...latest.pipeline_config });
    const stages = cloneStages(latest.stages);
    setDraftStages(stages);
    if (stages.length > 0 && !stages.some((s) => s.key === selectedStageKey)) {
      setSelectedStageKey(stages[0]!.key);
    }
    setHydratedVersion(latest.version);
    setIsDirty(false);
  }, [latest, isDirty, hydratedVersion, selectedStageKey]);

  const publishMutation = useMutation({
    mutationFn: async (body: PublishPipelinePromptRequest): Promise<PipelinePromptRelease> => {
      const { data, error, response } = await api.POST('/api/v1/platform/pipeline-prompts/publish', {
        params: {
          header: { 'Idempotency-Key': createIdempotencyKey('pipeline-publish') },
        },
        body,
      });
      if (error || !response.ok || !data) {
        throw new Error(extractError(error, 'Unable to publish pipeline & prompts release.'));
      }
      return data;
    },
    onSuccess: (published) => {
      setReleaseNotes('');
      setIsDirty(false);
      setHydratedVersion(published.version);
      setDraftConfig({ ...published.pipeline_config });
      setDraftStages(cloneStages(published.stages));
      queryClient.setQueryData<PipelinePromptReleaseListResponse>(PIPELINE_PROMPTS_QUERY_KEY, (prev) => {
        const rest = (prev?.versions ?? []).filter((v) => v.version !== published.version);
        return {
          latest: published,
          versions: [published, ...rest],
        };
      });
      setBanner({
        tone: 'ok',
        statusLabel: `Published v${published.version}`,
        text: `Released v${published.version} (SHA-256 ${published.sha256.slice(0, 12)}…). Connected members, companions, and hugod nodes will sync automatically.`,
      });
      void queryClient.invalidateQueries({ queryKey: PIPELINE_PROMPTS_QUERY_KEY });
    },
    onError: (err) => {
      setBanner({
        tone: 'error',
        statusLabel: 'Publish failed',
        text: extractError(err, 'Unable to publish pipeline & prompts release.'),
      });
    },
  });

  const restoreMutation = useMutation({
    mutationFn: async (version: number): Promise<PipelinePromptRelease> => {
      setRestoringVersion(version);
      const { data, error, response } = await api.POST(
        '/api/v1/platform/pipeline-prompts/versions/{version}/restore',
        {
          params: {
            path: { version },
            header: { 'Idempotency-Key': createIdempotencyKey(`pipeline-restore-v${version}`) },
          },
          body: {
            release_notes: `Restored from immutable release v${version} via Platform Admin console`,
          },
        },
      );
      if (error || !response.ok || !data) {
        throw new Error(extractError(error, `Unable to restore version v${version}.`));
      }
      return data;
    },
    onSuccess: (restored) => {
      setIsDirty(false);
      setHydratedVersion(restored.version);
      setDraftConfig({ ...restored.pipeline_config });
      setDraftStages(cloneStages(restored.stages));
      queryClient.setQueryData<PipelinePromptReleaseListResponse>(PIPELINE_PROMPTS_QUERY_KEY, (prev) => {
        const rest = (prev?.versions ?? []).filter((v) => v.version !== restored.version);
        return {
          latest: restored,
          versions: [restored, ...rest],
        };
      });
      setBanner({
        tone: 'ok',
        statusLabel: `Restored as v${restored.version}`,
        text: `Created new active release v${restored.version} from v${restored.restored_from_version ?? '?'} (SHA-256 ${restored.sha256.slice(0, 12)}…).`,
      });
      void queryClient.invalidateQueries({ queryKey: PIPELINE_PROMPTS_QUERY_KEY });
    },
    onError: (err) => {
      setBanner({
        tone: 'error',
        statusLabel: 'Restore failed',
        text: extractError(err, 'Unable to restore historical pipeline release.'),
      });
    },
    onSettled: () => {
      setRestoringVersion(null);
    },
  });

  const handleInspectVersion = async (version: number) => {
    setInspectLoadingVersion(version);
    try {
      const { data, error, response } = await api.GET(
        '/api/v1/platform/pipeline-prompts/versions/{version}',
        {
          params: { path: { version } },
        },
      );
      if (error || !response.ok || !data) {
        throw new Error(extractError(error, `Unable to inspect version v${version}.`));
      }
      setInspectedRelease(data);
    } catch (err) {
      setBanner({
        tone: 'error',
        statusLabel: 'Inspect failed',
        text: extractError(err, `Unable to inspect version v${version}.`),
      });
    } finally {
      setInspectLoadingVersion(null);
    }
  };

  const selectedStage = useMemo(
    () => draftStages.find((s) => s.key === selectedStageKey) ?? draftStages[0] ?? null,
    [draftStages, selectedStageKey],
  );

  const updateSelectedStage = (patch: Partial<PipelinePromptStage>) => {
    if (!selectedStage) return;
    setDraftStages((prev) =>
      prev.map((st) => (st.key === selectedStage.key ? { ...st, ...patch } : st)),
    );
    setIsDirty(true);
  };

  const handlePublish = (event: FormEvent) => {
    event.preventDefault();
    if (!draftConfig || draftStages.length === 0) return;
    const trimmedNotes = releaseNotes.trim();
    if (!trimmedNotes) {
      setBanner({
        tone: 'error',
        statusLabel: 'Validation error',
        text: 'Enter release notes describing this pipeline & prompt update before publishing.',
      });
      return;
    }
    publishMutation.mutate({
      pipeline_config: draftConfig,
      stages: draftStages,
      release_notes: trimmedNotes,
    });
  };

  if (permissionsLoaded && !canRead) {
    return (
      <section data-testid="screen-platform-pipeline-prompts" className="space-y-4">
        <div data-testid="shell-forbidden">
          <ScreenState
            state="error"
            errorMessage="Forbidden: platform_pipeline:read capability is required to view Platform Pipeline & Prompts."
          />
        </div>
      </section>
    );
  }

  let lifecycle: ScreenLifecycleState = 'ready';
  if (!permissionsLoaded) {
    lifecycle = 'loading';
  } else if (!online && !listQuery.data) {
    lifecycle = 'offline';
  } else if (listQuery.isLoading && !listQuery.data) {
    lifecycle = 'loading';
  } else if (listQuery.isError && !listQuery.data) {
    lifecycle = 'error';
  } else if (!latest) {
    lifecycle = 'empty';
  }

  return (
    <section
      data-testid="screen-platform-pipeline-prompts"
      aria-label="Platform Pipeline and Prompts"
      className="mx-auto flex w-full max-w-6xl flex-col gap-5"
    >
      <header className="flex flex-wrap items-start justify-between gap-4">
        <div>
          <h1 className="m-0 text-xl font-semibold">Platform Pipeline &amp; Prompts</h1>
          <p className="mt-1 text-sm" style={{ color: 'var(--hugo-ink-secondary)' }}>
            Manage versioned global multi-stage agent pipeline parameters and prompt templates synchronized across members, companions, and hugod nodes.
          </p>
        </div>

        <div className="flex flex-wrap items-center gap-2">
          <StatusPill tone={online ? 'ok' : 'warn'} label={online ? 'Connected' : 'Offline'} style={PILL_STYLE} />
          {latest && (
            <StatusPill
              tone="info"
              label={`Active: v${latest.version}`}
              data-testid="pipeline-prompts-active-version"
              style={PILL_STYLE}
            />
          )}
          <Button
            variant="outline"
            size="sm"
            data-testid="pipeline-prompts-refresh"
            style={BTN_STYLE}
            disabled={!online || listQuery.isFetching}
            onClick={() => void listQuery.refetch()}
          >
            {listQuery.isFetching ? 'Refreshing…' : 'Refresh'}
          </Button>
        </div>
      </header>

      {banner && (
        <Card role="status" data-testid="pipeline-prompts-banner">
          <CardContent className="flex flex-wrap items-center gap-3 py-3 text-sm">
            <StatusPill tone={banner.tone} label={banner.statusLabel} style={PILL_STYLE} />
            <span>{banner.text}</span>
          </CardContent>
        </Card>
      )}

      <ScreenState
        state={lifecycle}
        emptyTitle="No pipeline & prompt releases published yet"
        emptyDescription="Publish an initial versioned release to distribute the multi-stage pipeline configuration."
        errorMessage={extractError(listQuery.error, 'Unable to load platform pipeline & prompts.')}
        onRetry={() => void listQuery.refetch()}
        retryTestId="pipeline-prompts-retry"
      >
        {latest && draftConfig && (
          <div className="space-y-5">
            {/* Active Sync Summary Banner */}
            <Card data-testid="pipeline-prompts-sync-summary">
              <CardHeader>
                <div>
                  <CardTitle>Live Runtime Sync Release · v{latest.version}</CardTitle>
                  <CardDescription>
                    Distributed via <code>GET /api/v1/runtime/pipeline-prompts</code> with ETag/304 conditional sync and SHA-256 verification.
                  </CardDescription>
                </div>
                <StatusPill
                  tone={isDirty ? 'warn' : 'ok'}
                  label={isDirty ? 'Unsaved draft changes' : 'In sync with latest'}
                  style={PILL_STYLE}
                />
              </CardHeader>
              <CardContent className="flex flex-wrap items-center gap-x-6 gap-y-2 text-xs">
                <div>
                  <span style={{ color: 'var(--hugo-ink-muted)' }}>SHA-256: </span>
                  <code className="font-mono" data-testid="pipeline-prompts-latest-digest">
                    {latest.sha256}
                  </code>
                </div>
                <div>
                  <span style={{ color: 'var(--hugo-ink-muted)' }}>Published by: </span>
                  <EntityLabel
                    id={latest.published_by}
                    displayName={latest.published_by_name || latest.published_by_email}
                    fallbackLabel="Platform Admin"
                  />
                </div>
                <div>
                  <span style={{ color: 'var(--hugo-ink-muted)' }}>Published at: </span>
                  <span className="font-mono">{latest.published_at}</span>
                </div>
                {latest.restored_from_version && (
                  <StatusPill
                    tone="info"
                    label={`Restored from v${latest.restored_from_version}`}
                    style={PILL_STYLE}
                  />
                )}
              </CardContent>
            </Card>

            {/* Pipeline Global Config Card */}
            <Card data-testid="pipeline-prompts-config-card">
              <CardHeader>
                <CardTitle>Pipeline Execution Parameters</CardTitle>
                <CardDescription>
                  Global runtime knobs governing pre-AI safety, context assembly, tool strictness, compaction, reflection, and node sync interval.
                </CardDescription>
              </CardHeader>
              <CardContent className="space-y-4">
                <div className="flex flex-wrap items-center gap-6">
                  <Switch
                    data-testid="pipeline-config-pre-ai-safety"
                    label="Pre-AI Safety & Routing enabled"
                    disabled={!canWrite}
                    checked={draftConfig.pre_ai_safety_enabled}
                    onCheckedChange={(checked) => {
                      setDraftConfig((prev) => (prev ? { ...prev, pre_ai_safety_enabled: checked } : prev));
                      setIsDirty(true);
                    }}
                  />
                  <Switch
                    data-testid="pipeline-config-tool-policy-strict"
                    label="Strict Tool Policy"
                    disabled={!canWrite}
                    checked={draftConfig.tool_policy_strict}
                    onCheckedChange={(checked) => {
                      setDraftConfig((prev) => (prev ? { ...prev, tool_policy_strict: checked } : prev));
                      setIsDirty(true);
                    }}
                  />
                  <Switch
                    data-testid="pipeline-config-reflection"
                    label="Post-Run Reflection enabled"
                    disabled={!canWrite}
                    checked={draftConfig.reflection_enabled}
                    onCheckedChange={(checked) => {
                      setDraftConfig((prev) => (prev ? { ...prev, reflection_enabled: checked } : prev));
                      setIsDirty(true);
                    }}
                  />
                </div>

                <div className="grid grid-cols-1 gap-3 sm:grid-cols-3">
                  <label className="flex flex-col gap-1 text-xs font-medium">
                    <span>Context Assembly Max Tokens</span>
                    <Input
                      type="number"
                      min={1024}
                      data-testid="pipeline-config-context-tokens"
                      disabled={!canWrite}
                      value={String(draftConfig.context_assembly_max_tokens)}
                      onChange={(e) => {
                        const n = Number.parseInt(e.target.value, 10);
                        setDraftConfig((prev) =>
                          prev ? { ...prev, context_assembly_max_tokens: Number.isFinite(n) ? n : 0 } : prev,
                        );
                        setIsDirty(true);
                      }}
                    />
                  </label>
                  <label className="flex flex-col gap-1 text-xs font-medium">
                    <span>Compaction Trigger Tokens</span>
                    <Input
                      type="number"
                      min={1024}
                      data-testid="pipeline-config-compaction-tokens"
                      disabled={!canWrite}
                      value={String(draftConfig.compaction_trigger_tokens)}
                      onChange={(e) => {
                        const n = Number.parseInt(e.target.value, 10);
                        setDraftConfig((prev) =>
                          prev ? { ...prev, compaction_trigger_tokens: Number.isFinite(n) ? n : 0 } : prev,
                        );
                        setIsDirty(true);
                      }}
                    />
                  </label>
                  <label className="flex flex-col gap-1 text-xs font-medium">
                    <span>Sync Interval (seconds)</span>
                    <Input
                      type="number"
                      min={15}
                      max={3600}
                      data-testid="pipeline-config-sync-interval"
                      disabled={!canWrite}
                      value={String(draftConfig.sync_interval_seconds)}
                      onChange={(e) => {
                        const n = Number.parseInt(e.target.value, 10);
                        setDraftConfig((prev) =>
                          prev ? { ...prev, sync_interval_seconds: Number.isFinite(n) ? n : 60 } : prev,
                        );
                        setIsDirty(true);
                      }}
                    />
                  </label>
                </div>
              </CardContent>
            </Card>

            {/* Six-Stage Prompt Editor */}
            <Card data-testid="pipeline-prompts-editor-card">
              <CardHeader>
                <div>
                  <CardTitle>Multi-Stage Agent Prompt Templates</CardTitle>
                  <CardDescription>
                    Edit each pipeline stage&apos;s prompt template, enabled toggle, model role, and token budget. Variable interpolation resolves human-readable display names cleanly at runtime with zero raw IDs or unresolved placeholders.
                  </CardDescription>
                </div>
              </CardHeader>
              <CardContent className="space-y-4">
                <div className="flex flex-wrap gap-2" role="tablist" aria-label="Pipeline stages">
                  {draftStages.map((stage) => {
                    const active = selectedStage?.key === stage.key;
                    return (
                      <Button
                        key={stage.key}
                        type="button"
                        role="tab"
                        aria-selected={active}
                        size="sm"
                        variant={active ? 'primary' : 'outline'}
                        data-testid={`pipeline-prompts-stage-tab-${stage.key}`}
                        style={BTN_STYLE}
                        onClick={() => setSelectedStageKey(stage.key)}
                      >
                        {stage.order}. {stage.title}
                        {!stage.enabled ? ' (Off)' : ''}
                      </Button>
                    );
                  })}
                </div>

                {selectedStage && (
                  <div
                    className="space-y-4 rounded-lg border p-4"
                    style={{
                      borderColor: 'var(--hugo-fill-border)',
                      backgroundColor: 'var(--hugo-surface-elevated)',
                    }}
                  >
                    <div className="flex flex-wrap items-start justify-between gap-3">
                      <div>
                        <h3 className="m-0 text-base font-semibold">
                          Stage {selectedStage.order}: {selectedStage.title}
                        </h3>
                        <p className="m-0 mt-0.5 text-xs" style={{ color: 'var(--hugo-ink-secondary)' }}>
                          {selectedStage.description}
                        </p>
                      </div>
                      <Switch
                        data-testid="pipeline-prompts-stage-enabled"
                        label={selectedStage.enabled ? 'Stage enabled' : 'Stage disabled'}
                        disabled={!canWrite}
                        checked={selectedStage.enabled}
                        onCheckedChange={(checked) => updateSelectedStage({ enabled: checked })}
                      />
                    </div>

                    <div className="grid grid-cols-1 gap-3 sm:grid-cols-2">
                      <label className="flex flex-col gap-1 text-xs font-medium">
                        <span>Model Role</span>
                        <select
                          data-testid="pipeline-prompts-stage-model-role"
                          disabled={!canWrite}
                          value={selectedStage.model_role}
                          onChange={(e) =>
                            updateSelectedStage({ model_role: e.target.value as StageModelRole })
                          }
                          className="hugo-focus-ring border"
                          style={SELECT_STYLE}
                        >
                          {MODEL_ROLES.map((role) => (
                            <option key={role} value={role}>
                              {role}
                            </option>
                          ))}
                        </select>
                      </label>

                      <label className="flex flex-col gap-1 text-xs font-medium">
                        <span>Stage Max Tokens</span>
                        <Input
                          type="number"
                          min={128}
                          data-testid="pipeline-prompts-stage-max-tokens"
                          disabled={!canWrite}
                          value={String(selectedStage.max_tokens)}
                          onChange={(e) => {
                            const n = Number.parseInt(e.target.value, 10);
                            updateSelectedStage({ max_tokens: Number.isFinite(n) ? n : 0 });
                          }}
                        />
                      </label>
                    </div>

                    <div className="space-y-1.5">
                      <div className="flex flex-wrap items-center justify-between gap-2 text-xs">
                        <label htmlFor="pipeline-stage-prompt-textarea" className="font-medium">
                          System Prompt Template
                        </label>
                        <div className="flex flex-wrap items-center gap-1.5" style={{ color: 'var(--hugo-ink-muted)' }}>
                          <span>Safe variables:</span>
                          {INTERPOLATION_VARS.map((v) => (
                            <code
                              key={v}
                              className="rounded border px-1.5 py-0.5 font-mono text-[11px]"
                              style={{
                                borderColor: 'var(--hugo-fill-border)',
                                backgroundColor: 'var(--hugo-fill-subtle)',
                              }}
                            >
                              {v}
                            </code>
                          ))}
                        </div>
                      </div>
                      <textarea
                        id="pipeline-stage-prompt-textarea"
                        data-testid="pipeline-prompts-stage-prompt"
                        rows={8}
                        disabled={!canWrite}
                        value={selectedStage.system_prompt}
                        onChange={(e) => updateSelectedStage({ system_prompt: e.target.value })}
                        className="hugo-focus-ring w-full border p-3 font-mono text-xs leading-relaxed"
                        style={{
                          borderRadius: 'var(--hugo-radius-md)',
                          borderColor: 'var(--hugo-fill-border-strong)',
                          backgroundColor: 'var(--hugo-fill-subtle)',
                          color: 'var(--hugo-ink-primary)',
                        }}
                      />
                    </div>
                  </div>
                )}

                <PermissionGate
                  require={{ obj: 'platform_pipeline', act: 'write' }}
                  fallback={
                    <p
                      className="m-0 text-xs"
                      data-testid="pipeline-prompts-readonly"
                      style={{ color: 'var(--hugo-ink-secondary)' }}
                    >
                      Read-only view: publishing or restoring pipeline prompt releases requires <code>platform_pipeline:write</code>.
                    </p>
                  }
                >
                  <form
                    onSubmit={handlePublish}
                    className="flex flex-col gap-3 border-t pt-4 sm:flex-row sm:items-end"
                    style={{ borderColor: 'var(--hugo-fill-border)' }}
                  >
                    <label className="flex flex-1 flex-col gap-1 text-xs font-medium">
                      <span>Release Notes (required for new immutable version)</span>
                      <Input
                        data-testid="pipeline-prompts-release-notes"
                        placeholder="Describe pipeline or prompt template changes in this release…"
                        value={releaseNotes}
                        onChange={(e) => setReleaseNotes(e.target.value)}
                      />
                    </label>
                    <Button
                      type="submit"
                      variant="primary"
                      data-testid="pipeline-prompts-publish"
                      style={BTN_STYLE}
                      disabled={!online || publishMutation.isPending}
                    >
                      {publishMutation.isPending ? 'Publishing…' : `Publish v${latest.version + 1}`}
                    </Button>
                  </form>
                </PermissionGate>
              </CardContent>
            </Card>

            {/* Immutable Version History */}
            <Card data-testid="pipeline-prompts-history-card">
              <CardHeader>
                <CardTitle>Immutable Release History ({versions.length})</CardTitle>
                <CardDescription>
                  Every published release is immutable with a canonical SHA-256 digest and hash-chained audit record. Restoring creates a new monotonically increasing version.
                </CardDescription>
              </CardHeader>
              <CardContent>
                <div className="space-y-2.5" data-testid="pipeline-prompts-history-list">
                  {versions.map((rel) => {
                    const isLatest = rel.version === latest.version;
                    return (
                      <div
                        key={rel.version}
                        data-testid={`pipeline-prompts-version-row-${rel.version}`}
                        className="flex flex-wrap items-center justify-between gap-3 rounded-lg border p-3 text-xs"
                        style={{
                          borderColor: isLatest
                            ? 'var(--hugo-identity-amber)'
                            : 'var(--hugo-fill-border)',
                        }}
                      >
                        <div className="space-y-1">
                          <div className="flex flex-wrap items-center gap-2">
                            <strong className="text-sm">v{rel.version}</strong>
                            {isLatest && <StatusPill tone="ok" label="Active Latest" style={PILL_STYLE} />}
                            {rel.restored_from_version && (
                              <StatusPill
                                tone="info"
                                label={`Restored from v${rel.restored_from_version}`}
                                style={PILL_STYLE}
                              />
                            )}
                            <code className="font-mono" style={{ color: 'var(--hugo-ink-muted)' }}>
                              {rel.sha256.slice(0, 16)}…
                            </code>
                          </div>
                          <p className="m-0 text-sm" style={{ color: 'var(--hugo-ink-primary)' }}>
                            {rel.release_notes || 'No release notes'}
                          </p>
                          <div style={{ color: 'var(--hugo-ink-secondary)' }}>
                            Published by{' '}
                            <EntityLabel
                              id={rel.published_by}
                              displayName={rel.published_by_name || rel.published_by_email}
                              fallbackLabel="Platform Admin"
                            />{' '}
                            · <span className="font-mono">{rel.published_at}</span>
                          </div>
                        </div>

                        <div className="flex flex-wrap items-center gap-2">
                          <Button
                            type="button"
                            size="sm"
                            variant="outline"
                            data-testid={`pipeline-prompts-inspect-${rel.version}`}
                            style={BTN_STYLE}
                            disabled={!online || inspectLoadingVersion === rel.version}
                            onClick={() => void handleInspectVersion(rel.version)}
                          >
                            {inspectLoadingVersion === rel.version ? 'Loading…' : 'Inspect'}
                          </Button>
                          {!isLatest && (
                            <PermissionGate require={{ obj: 'platform_pipeline', act: 'write' }}>
                              <Button
                                type="button"
                                size="sm"
                                variant="default"
                                data-testid={`pipeline-prompts-restore-${rel.version}`}
                                style={BTN_STYLE}
                                disabled={!online || restoringVersion !== null}
                                onClick={() => restoreMutation.mutate(rel.version)}
                              >
                                {restoringVersion === rel.version ? 'Restoring…' : `Restore v${rel.version}`}
                              </Button>
                            </PermissionGate>
                          )}
                        </div>
                      </div>
                    );
                  })}
                </div>
              </CardContent>
            </Card>
          </div>
        )}
      </ScreenState>

      {/* Immutable Version Snapshot Inspector Modal */}
      {inspectedRelease && (
        <div
          role="dialog"
          aria-modal="true"
          aria-labelledby="pipeline-inspect-title"
          data-testid="pipeline-prompts-inspect-modal"
          className="fixed inset-0 z-50 flex items-center justify-center p-4"
          style={{ backgroundColor: 'var(--hugo-surface-overlay, rgba(0, 0, 0, 0.55))' }}
          onMouseDown={(e) => {
            if (e.target === e.currentTarget) setInspectedRelease(null);
          }}
        >
          <div
            className="max-h-[85vh] w-full max-w-3xl overflow-y-auto rounded-xl border p-6 shadow-xl"
            style={{
              backgroundColor: 'var(--hugo-surface-elevated)',
              borderColor: 'var(--hugo-fill-border-strong)',
              color: 'var(--hugo-ink-primary)',
            }}
          >
            <div className="mb-4 flex items-start justify-between gap-4">
              <div>
                <h2 id="pipeline-inspect-title" className="m-0 text-lg font-semibold">
                  Release Snapshot · v{inspectedRelease.version}
                </h2>
                <p className="m-0 mt-1 font-mono text-xs" style={{ color: 'var(--hugo-ink-secondary)' }}>
                  SHA-256: {inspectedRelease.sha256}
                </p>
              </div>
              <Button
                type="button"
                variant="outline"
                size="sm"
                data-testid="pipeline-prompts-inspect-close"
                style={BTN_STYLE}
                onClick={() => setInspectedRelease(null)}
              >
                Close
              </Button>
            </div>

            <p className="mb-4 text-sm">{inspectedRelease.release_notes}</p>

            <div className="space-y-3">
              {inspectedRelease.stages.map((st) => (
                <div
                  key={st.key}
                  className="rounded-md border p-3 text-xs"
                  style={{ borderColor: 'var(--hugo-fill-border)' }}
                >
                  <div className="mb-1.5 flex flex-wrap items-center justify-between gap-2">
                    <strong>
                      {st.order}. {st.title} ({st.key})
                    </strong>
                    <div className="flex items-center gap-2">
                      <StatusPill
                        tone={st.enabled ? 'ok' : 'idle'}
                        label={st.enabled ? 'Enabled' : 'Disabled'}
                        style={PILL_STYLE}
                      />
                      <span className="font-mono">
                        {st.model_role} · {st.max_tokens} tok
                      </span>
                    </div>
                  </div>
                  <pre
                    className="m-0 whitespace-pre-wrap rounded p-2 font-mono text-xs"
                    style={{ backgroundColor: 'var(--hugo-fill-subtle)' }}
                  >
                    {st.system_prompt}
                  </pre>
                </div>
              ))}
            </div>
          </div>
        </div>
      )}
    </section>
  );
}
