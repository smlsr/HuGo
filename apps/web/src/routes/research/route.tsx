import { useEffect, useMemo, useState, type FormEvent } from 'react';
import { useQueryClient } from '@tanstack/react-query';
import {
  Button,
  Card,
  CardContent,
  CardDescription,
  CardFooter,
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
import { PermissionGate, useOnlineStatus, usePermissions } from '../../app/auth';
import {
  applyResearchBundleUpdatedEvent,
  researchKeys,
  triggerResearchDownload,
  useCancelResearchBundleMutation,
  useCreateResearchBundleMutation,
  useExportResearchArtifactMutation,
  useResearchBotsQuery,
  useResearchBundleDetailQuery,
  useResearchBundlesQuery,
  type GathererSource,
  type ResearchArtifactFormat,
  type ResearchBundleDetail,
  type ResearchBundleList,
  type ResearchBundleUpdatedEvent,
  type ResearchExportOutcome,
  type ResearchNoteConfidence,
  type ResearchSourceKind,
  type ResearchStatus,
  type StorageTier,
} from './queries';

const STATUS_FILTER_OPTIONS: readonly { value: '' | ResearchStatus; label: string }[] = [
  { value: '', label: 'All statuses' },
  { value: 'decomposing', label: 'Decomposing' },
  { value: 'gathering', label: 'Gathering' },
  { value: 'synthesizing', label: 'Synthesizing' },
  { value: 'done', label: 'Done' },
  { value: 'failed', label: 'Failed' },
] as const;

function researchStatusDisplay(status: ResearchStatus): { tone: StatusTone; label: string } {
  switch (status) {
    case 'decomposing':
      return { tone: 'info', label: 'Decomposing' };
    case 'gathering':
      return { tone: 'info', label: 'Gathering' };
    case 'synthesizing':
      return { tone: 'warn', label: 'Synthesizing' };
    case 'done':
      return { tone: 'ok', label: 'Done' };
    case 'failed':
      return { tone: 'error', label: 'Failed' };
    default: {
      const _exhaustive: never = status;
      return _exhaustive;
    }
  }
}

function isResearchActive(status: ResearchStatus): boolean {
  switch (status) {
    case 'decomposing':
    case 'gathering':
    case 'synthesizing':
      return true;
    case 'done':
    case 'failed':
      return false;
    default: {
      const _exhaustive: never = status;
      return _exhaustive;
    }
  }
}

function confidenceDisplay(confidence: ResearchNoteConfidence): { tone: StatusTone; label: string } {
  switch (confidence) {
    case 'high':
      return { tone: 'ok', label: 'High confidence' };
    case 'medium':
      return { tone: 'warn', label: 'Medium confidence' };
    case 'low':
      return { tone: 'idle', label: 'Low confidence' };
    default: {
      const _exhaustive: never = confidence;
      return _exhaustive;
    }
  }
}

function sourceKindLabel(kind: ResearchSourceKind): string {
  switch (kind) {
    case 'web':
      return 'Web';
    case 'mcp':
      return 'MCP';
    case 'mail':
      return 'Mail';
    case 'doc':
      return 'Document';
    case 'file':
      return 'File';
    default: {
      const _exhaustive: never = kind;
      return _exhaustive;
    }
  }
}

function storageTierLabel(tier: StorageTier): string {
  switch (tier) {
    case 'cloud':
      return 'Cloud storage';
    case 'host':
      return 'Host storage';
    case 'local_cache':
      return 'Local cache';
    default: {
      const _exhaustive: never = tier;
      return _exhaustive;
    }
  }
}

function formatLabel(format: ResearchArtifactFormat): string {
  switch (format) {
    case 'md':
      return 'Markdown';
    case 'html':
      return 'HTML';
    case 'pdf':
      return 'PDF';
    default: {
      const _exhaustive: never = format;
      return _exhaustive;
    }
  }
}

export interface ResearchScreenProps {
  /** Optional live AsyncAPI event listener bridge for real-time progress updates. */
  subscribeToEvents?: (listener: (event: ResearchBundleUpdatedEvent) => void) => () => void;
  /** Optional initial bot ULID for the "New Research" dialog. */
  defaultBotId?: string;
}

/**
 * S35 — Research Gatherer (`/research`).
 * Off-context Special Research Mode bundle manager with sub-question progress,
 * tainted source ledger, extracted notes, explicit contradictions, and MD/HTML/PDF export.
 */
export function ResearchScreen({
  subscribeToEvents,
  defaultBotId = '',
}: ResearchScreenProps = {}) {
  const online = useOnlineStatus();
  const queryClient = useQueryClient();
  const { permissionsLoaded, hasPermission } = usePermissions();

  const canRead = hasPermission('research', 'read');
  const canWrite = hasPermission('research', 'write');
  const canReadBots = hasPermission('bot', 'read');

  const [statusFilter, setStatusFilter] = useState<'' | ResearchStatus>('');
  const [selectedBundleId, setSelectedBundleId] = useState<string | null>(null);
  const [inspectedSource, setInspectedSource] = useState<GathererSource | null>(null);
  const [newDialogOpen, setNewDialogOpen] = useState(false);

  const [titleInput, setTitleInput] = useState('');
  const [queryInput, setQueryInput] = useState('');
  const [botIdInput, setBotIdInput] = useState(defaultBotId);
  const [subQuestionsInput, setSubQuestionsInput] = useState('');
  const [formatInput, setFormatInput] = useState<ResearchArtifactFormat>('md');
  const [tierInput, setTierInput] = useState<StorageTier>('cloud');
  const [formError, setFormError] = useState<string | null>(null);
  const [lastExport, setLastExport] = useState<ResearchExportOutcome | null>(null);
  const [actionNotice, setActionNotice] = useState<string | null>(null);

  const filters = useMemo(
    () => (statusFilter ? { status: statusFilter } : {}),
    [statusFilter],
  );

  const bundlesQuery = useResearchBundlesQuery(filters, permissionsLoaded && canRead);
  const botsQuery = useResearchBotsQuery(permissionsLoaded && canRead && canWrite && canReadBots);
  const bundles = bundlesQuery.data?.items ?? [];
  const bots = botsQuery.data ?? [];

  useEffect(() => {
    if (!botIdInput && bots.length > 0 && bots[0]?.id) {
      setBotIdInput(bots[0].id);
    }
  }, [botIdInput, bots]);

  const effectiveSelectedId = useMemo(() => {
    if (selectedBundleId && bundles.some((b) => b.id === selectedBundleId)) {
      return selectedBundleId;
    }
    return bundles[0]?.id ?? null;
  }, [bundles, selectedBundleId]);

  useEffect(() => {
    setInspectedSource((prev) =>
      prev && prev.bundle_id === effectiveSelectedId ? prev : null,
    );
  }, [effectiveSelectedId]);

  const detailQuery = useResearchBundleDetailQuery(
    effectiveSelectedId,
    permissionsLoaded && canRead && Boolean(effectiveSelectedId),
  );

  const createMutation = useCreateResearchBundleMutation();
  const cancelMutation = useCancelResearchBundleMutation();
  const exportMutation = useExportResearchArtifactMutation();

  useEffect(() => {
    if (!subscribeToEvents) {
      return undefined;
    }
    const THROTTLE_MS = 500;
    const lastInvalidatedAt = new Map<string, number>();
    const pendingTimers = new Map<string, ReturnType<typeof setTimeout>>();

    const scheduleInvalidation = (bundleId: string) => {
      const runInvalidate = () => {
        lastInvalidatedAt.set(bundleId, Date.now());
        void queryClient.invalidateQueries({
          queryKey: researchKeys.detail(bundleId),
        });
        void queryClient.invalidateQueries({
          queryKey: researchKeys.lists(),
        });
      };

      const now = Date.now();
      const prev = lastInvalidatedAt.get(bundleId) ?? 0;
      const elapsed = now - prev;
      if (elapsed >= THROTTLE_MS) {
        const existing = pendingTimers.get(bundleId);
        if (existing) {
          clearTimeout(existing);
          pendingTimers.delete(bundleId);
        }
        runInvalidate();
        return;
      }

      if (!pendingTimers.has(bundleId)) {
        const timer = setTimeout(() => {
          pendingTimers.delete(bundleId);
          runInvalidate();
        }, THROTTLE_MS - elapsed);
        pendingTimers.set(bundleId, timer);
      }
    };

    const unsubscribe = subscribeToEvents((event) => {
      queryClient.setQueryData<ResearchBundleList | undefined>(
        researchKeys.list(filters),
        (prev) => applyResearchBundleUpdatedEvent(prev, undefined, event).list,
      );
      queryClient.setQueryData<ResearchBundleDetail | undefined>(
        researchKeys.detail(event.data.bundle_id),
        (prev) => applyResearchBundleUpdatedEvent(undefined, prev, event).detail,
      );
      scheduleInvalidation(event.data.bundle_id);
    });

    return () => {
      unsubscribe();
      for (const timer of pendingTimers.values()) {
        clearTimeout(timer);
      }
      pendingTimers.clear();
    };
  }, [subscribeToEvents, queryClient, filters]);

  if (permissionsLoaded && !canRead) {
    return (
      <section data-testid="screen-research" className="space-y-4">
        <div data-testid="shell-forbidden">
          <ScreenState
            state="error"
            errorMessage="You do not have permission to view research bundles."
          />
        </div>
      </section>
    );
  }

  let lifecycle: ScreenLifecycleState = 'ready';
  if (!permissionsLoaded) {
    lifecycle = 'loading';
  } else if (!online && !bundlesQuery.data) {
    lifecycle = 'offline';
  } else if (bundlesQuery.isPending) {
    lifecycle = 'loading';
  } else if (!online) {
    lifecycle = 'offline';
  } else if (bundlesQuery.isError) {
    lifecycle = 'error';
  } else if (bundles.length === 0) {
    lifecycle = 'empty';
  }

  const activeDetail = detailQuery.data;
  const activeSummary = bundles.find((b) => b.id === effectiveSelectedId);

  const handleCreateSubmit = async (event: FormEvent<HTMLFormElement>) => {
    event.preventDefault();
    setFormError(null);
    const trimmedTitle = titleInput.trim();
    const trimmedQuery = queryInput.trim();
    const trimmedBotId = botIdInput.trim();

    if (!trimmedTitle || !trimmedQuery || !trimmedBotId) {
      setFormError('Title, research query, and bot ID are required.');
      return;
    }

    const parsedSubQuestions = subQuestionsInput
      .split('\n')
      .map((line) => line.trim())
      .filter((line) => line.length > 0);

    try {
      const created = await createMutation.mutateAsync({
        bot_id: trimmedBotId,
        title: trimmedTitle,
        query: trimmedQuery,
        ...(parsedSubQuestions.length > 0 ? { sub_questions: parsedSubQuestions } : {}),
        artifact_format: formatInput,
        storage_tier: tierInput,
      });
      setSelectedBundleId(created.id);
      setInspectedSource(null);
      setTitleInput('');
      setQueryInput('');
      setSubQuestionsInput('');
      setNewDialogOpen(false);
      setActionNotice(`Research bundle "${created.title}" started.`);
    } catch (err) {
      setFormError(err instanceof Error ? err.message : 'Unable to start research bundle.');
    }
  };

  const handleCancel = async (bundleId: string) => {
    setActionNotice(null);
    try {
      await cancelMutation.mutateAsync(bundleId);
      setActionNotice('Research bundle canceled.');
    } catch (err) {
      setActionNotice(err instanceof Error ? err.message : 'Unable to cancel research bundle.');
    }
  };

  const handleExport = async (bundleId: string, format: ResearchArtifactFormat) => {
    setActionNotice(null);
    try {
      const outcome = await exportMutation.mutateAsync({ bundleId, format });
      setLastExport(outcome);
      triggerResearchDownload(outcome);
      setActionNotice(
        `Exported ${formatLabel(format)} artifact (${outcome.filename}).`,
      );
    } catch (err) {
      setActionNotice(err instanceof Error ? err.message : 'Export failed.');
    }
  };

  return (
    <section data-testid="screen-research" className="space-y-4">
      <header className="flex flex-wrap items-start justify-between gap-4">
        <div>
          <h1 className="m-0 text-xl font-semibold">Research Gatherer</h1>
          <p className="mt-1 text-sm" style={{ color: 'var(--hugo-ink-secondary)' }}>
            Off-context Special Research Mode bundles with tainted source snapshots, extracted
            claims, contradiction checks, and cited exports.
          </p>
        </div>

        <div className="flex flex-wrap items-center gap-2">
          <StatusPill
            tone={online ? 'ok' : 'warn'}
            label={online ? 'Ready' : 'Offline'}
          />
          <label className="inline-flex items-center gap-2 text-xs">
            <span style={{ color: 'var(--hugo-ink-secondary)' }}>Status</span>
            <select
              aria-label="Filter research bundles by status"
              data-testid="research-status-filter"
              value={statusFilter}
              onChange={(e) => setStatusFilter(e.target.value as '' | ResearchStatus)}
              className="border px-2 py-1.5 text-sm"
              style={{
                borderRadius: 'var(--hugo-radius-md)',
                backgroundColor: 'var(--hugo-fill-subtle)',
                borderColor: 'var(--hugo-fill-border-strong)',
                color: 'var(--hugo-ink-primary)',
              }}
            >
              {STATUS_FILTER_OPTIONS.map((opt) => (
                <option key={opt.value || 'all'} value={opt.value}>
                  {opt.label}
                </option>
              ))}
            </select>
          </label>

          <PermissionGate require={{ obj: 'research', act: 'write' }}>
            <Button
              variant="primary"
              data-testid="research-new-btn"
              disabled={!online}
              onClick={() => {
                setFormError(null);
                setNewDialogOpen(true);
              }}
            >
              New Research
            </Button>
          </PermissionGate>
        </div>
      </header>

      {actionNotice && (
        <div
          role="status"
          data-testid="research-action-notice"
          className="border px-3 py-2 text-sm"
          style={{
            borderRadius: 'var(--hugo-radius-md)',
            borderColor: 'var(--hugo-fill-border-strong)',
            backgroundColor: 'var(--hugo-surface-card)',
          }}
        >
          {actionNotice}
        </div>
      )}

      <ScreenState
        state={lifecycle}
        emptyTitle="No research bundles yet"
        emptyDescription="Launch a Special Research Mode run to decompose a question, gather tainted sources off-context, and synthesize a cited deliverable."
        errorMessage={
          bundlesQuery.error instanceof Error
            ? bundlesQuery.error.message
            : 'Unable to load research bundles.'
        }
        onRetry={() => void bundlesQuery.refetch()}
        retryTestId="research-retry-btn"
      >
        <div className="grid grid-cols-1 gap-4 lg:grid-cols-12">
          <div className="space-y-2 lg:col-span-4" data-testid="research-bundle-list">
            {bundles.map((bundle) => {
              const badge = researchStatusDisplay(bundle.status);
              const selected = bundle.id === effectiveSelectedId;
              return (
                <button
                  key={bundle.id}
                  type="button"
                  data-testid={`research-bundle-row-${bundle.id}`}
                  data-selected={selected ? 'true' : 'false'}
                  onClick={() => {
                    setSelectedBundleId(bundle.id);
                    setInspectedSource(null);
                    setLastExport(null);
                  }}
                  className="hugo-focus-ring hugo-transition block w-full cursor-pointer border p-3 text-left"
                  style={{
                    borderRadius: 'var(--hugo-radius-lg)',
                    backgroundColor: selected
                      ? 'var(--hugo-fill-control)'
                      : 'var(--hugo-surface-card)',
                    borderColor: selected
                      ? 'var(--hugo-identity-teal)'
                      : 'var(--hugo-fill-border)',
                    color: 'var(--hugo-ink-primary)',
                  }}
                >
                  <div className="flex items-start justify-between gap-2">
                    <span className="font-medium">{bundle.title}</span>
                    <StatusPill tone={badge.tone} label={badge.label} />
                  </div>
                  <p
                    className="mt-1 mb-2 line-clamp-2 text-xs"
                    style={{ color: 'var(--hugo-ink-secondary)' }}
                  >
                    {bundle.query}
                  </p>
                  <div
                    className="flex flex-wrap items-center gap-2 font-mono text-xs"
                    style={{ color: 'var(--hugo-ink-muted)' }}
                  >
                    <span>{bundle.source_count ?? 0} sources</span>
                    <span>·</span>
                    <span>{bundle.note_count ?? 0} notes</span>
                    <span>·</span>
                    <span>{formatLabel(bundle.artifact_format)}</span>
                    <span>·</span>
                    <span>{storageTierLabel(bundle.storage_tier)}</span>
                  </div>
                </button>
              );
            })}
          </div>

          <div className="space-y-4 lg:col-span-8" data-testid="research-bundle-detail">
            {detailQuery.isPending && !activeDetail && (
              <ScreenState state="loading" />
            )}

            {detailQuery.isError && !activeDetail && (
              <ScreenState
                state="error"
                errorMessage={
                  detailQuery.error instanceof Error
                    ? detailQuery.error.message
                    : 'Unable to load research bundle details.'
                }
                onRetry={() => void detailQuery.refetch()}
              />
            )}

            {(activeDetail ?? activeSummary) && (
              <>
                <Card>
                  <CardHeader>
                    <div className="space-y-1">
                      <div className="flex flex-wrap items-center gap-2">
                        <CardTitle>{(activeDetail ?? activeSummary)!.title}</CardTitle>
                        <StatusPill
                          data-testid="research-detail-status"
                          {...researchStatusDisplay((activeDetail ?? activeSummary)!.status)}
                        />
                      </div>
                      <CardDescription>
                        {(activeDetail ?? activeSummary)!.query}
                      </CardDescription>
                    </div>

                    <div className="flex flex-wrap items-center gap-2">
                      <Button
                        variant="outline"
                        size="sm"
                        data-testid="research-export-md"
                        disabled={!online || exportMutation.isPending}
                        onClick={() =>
                          void handleExport((activeDetail ?? activeSummary)!.id, 'md')
                        }
                      >
                        Export MD
                      </Button>
                      <Button
                        variant="outline"
                        size="sm"
                        data-testid="research-export-html"
                        disabled={!online || exportMutation.isPending}
                        onClick={() =>
                          void handleExport((activeDetail ?? activeSummary)!.id, 'html')
                        }
                      >
                        Export HTML
                      </Button>
                      <Button
                        variant="outline"
                        size="sm"
                        data-testid="research-export-pdf"
                        disabled={!online || exportMutation.isPending}
                        onClick={() =>
                          void handleExport((activeDetail ?? activeSummary)!.id, 'pdf')
                        }
                      >
                        Export PDF
                      </Button>

                      {isResearchActive((activeDetail ?? activeSummary)!.status) && (
                        <PermissionGate require={{ obj: 'research', act: 'write' }}>
                          <Button
                            variant="danger"
                            size="sm"
                            data-testid="research-cancel-btn"
                            disabled={!online || cancelMutation.isPending}
                            onClick={() =>
                              void handleCancel((activeDetail ?? activeSummary)!.id)
                            }
                          >
                            {cancelMutation.isPending ? 'Canceling…' : 'Cancel research'}
                          </Button>
                        </PermissionGate>
                      )}
                    </div>
                  </CardHeader>

                  <CardContent>
                    <div className="flex flex-wrap gap-3 text-xs font-mono">
                      <span data-testid="research-tier-badge">
                        {storageTierLabel((activeDetail ?? activeSummary)!.storage_tier)}
                      </span>
                      <span>
                        Format: {formatLabel((activeDetail ?? activeSummary)!.artifact_format)}
                      </span>
                      <span>
                        Sources: {activeDetail?.sources.length ?? activeSummary?.source_count ?? 0}
                      </span>
                      <span>
                        Notes: {activeDetail?.notes.length ?? activeSummary?.note_count ?? 0}
                      </span>
                      {activeDetail?.dispatch_mode && (
                        <span>Dispatch: {activeDetail.dispatch_mode}</span>
                      )}
                    </div>

                    {lastExport && lastExport.bundleId === (activeDetail ?? activeSummary)!.id && (
                      <div
                        data-testid="research-export-result"
                        className="mt-3 border p-3 text-xs"
                        style={{
                          borderRadius: 'var(--hugo-radius-md)',
                          borderColor: 'var(--hugo-fill-border-strong)',
                          backgroundColor: 'var(--hugo-fill-subtle)',
                        }}
                      >
                        <div className="flex flex-wrap items-center justify-between gap-2">
                          <div className="font-semibold">
                            Ready: {lastExport.filename} ({formatLabel(lastExport.format)})
                          </div>
                          <Button
                            variant="outline"
                            size="sm"
                            data-testid="research-export-download"
                            onClick={() => triggerResearchDownload(lastExport)}
                          >
                            Download {formatLabel(lastExport.format)}
                          </Button>
                        </div>
                        {lastExport.sha256 && (
                          <div className="mt-1 font-mono">SHA-256: {lastExport.sha256}</div>
                        )}
                        {lastExport.previewText && (
                          <pre className="mt-2 max-h-40 overflow-auto whitespace-pre-wrap font-mono">
                            {lastExport.previewText}
                          </pre>
                        )}
                      </div>
                    )}
                  </CardContent>
                </Card>

                {/* Sub-questions progress */}
                <Card data-testid="research-subquestions-card">
                  <CardHeader>
                    <CardTitle>Decomposed Sub-Questions</CardTitle>
                    <StatusPill
                      tone="info"
                      label={`${(activeDetail ?? activeSummary)!.sub_questions.length} sub-questions`}
                    />
                  </CardHeader>
                  <CardContent>
                    {(activeDetail ?? activeSummary)!.sub_questions.length === 0 ? (
                      <p className="m-0 text-sm" style={{ color: 'var(--hugo-ink-secondary)' }}>
                        Sub-questions will appear once decomposition completes.
                      </p>
                    ) : (
                      <ol className="m-0 space-y-1.5 pl-5 text-sm">
                        {(activeDetail ?? activeSummary)!.sub_questions.map((question, idx) => {
                          const matchedNotes =
                            activeDetail?.notes.filter((n) => n.sub_question_idx === idx).length ??
                            0;
                          return (
                            <li key={`${idx}-${question}`} className="flex items-start justify-between gap-2">
                              <span>{question}</span>
                              <span
                                className="shrink-0 font-mono text-xs"
                                style={{ color: 'var(--hugo-ink-muted)' }}
                              >
                                {matchedNotes} notes
                              </span>
                            </li>
                          );
                        })}
                      </ol>
                    )}
                  </CardContent>
                </Card>

                {/* Contradictions surfaced explicitly */}
                <Card data-testid="research-contradictions-card">
                  <CardHeader>
                    <CardTitle>Detected Contradictions</CardTitle>
                    <StatusPill
                      tone={
                        (activeDetail ?? activeSummary)!.contradictions.length > 0 ? 'warn' : 'ok'
                      }
                      label={
                        (activeDetail ?? activeSummary)!.contradictions.length > 0
                          ? `${(activeDetail ?? activeSummary)!.contradictions.length} discrepancy flagged`
                          : 'No contradictions'
                      }
                    />
                  </CardHeader>
                  <CardContent>
                    {(activeDetail ?? activeSummary)!.contradictions.length === 0 ? (
                      <p className="m-0 text-sm" style={{ color: 'var(--hugo-ink-secondary)' }}>
                        No cross-source contradictions detected in this bundle.
                      </p>
                    ) : (
                      <div className="space-y-3">
                        {(activeDetail ?? activeSummary)!.contradictions.map((c, idx) => (
                          <div
                            key={`${c.topic}-${idx}`}
                            data-testid={`research-contradiction-${idx}`}
                            className="border p-3 text-sm"
                            style={{
                              borderRadius: 'var(--hugo-radius-md)',
                              borderColor: 'var(--hugo-status-warn)',
                              backgroundColor: 'var(--hugo-status-warn-surface)',
                            }}
                          >
                            <div className="font-semibold">{c.topic}</div>
                            <div className="mt-1 grid grid-cols-1 gap-2 md:grid-cols-2">
                              <div>
                                <div className="text-xs font-medium">{c.source_a}</div>
                                <p className="m-0 text-xs">{c.claim_a}</p>
                              </div>
                              <div>
                                <div className="text-xs font-medium">{c.source_b}</div>
                                <p className="m-0 text-xs">{c.claim_b}</p>
                              </div>
                            </div>
                            {c.resolution && (
                              <p
                                className="mt-2 mb-0 text-xs"
                                style={{ color: 'var(--hugo-ink-secondary)' }}
                              >
                                Resolution note: {c.resolution}
                              </p>
                            )}
                          </div>
                        ))}
                      </div>
                    )}
                  </CardContent>
                </Card>

                {/* Tainted Source Ledger */}
                <Card data-testid="research-sources-card">
                  <CardHeader>
                    <CardTitle>Tainted Sources Ledger</CardTitle>
                    <StatusPill tone="warn" label="Untrusted evidence · off-context" />
                  </CardHeader>
                  <CardContent>
                    {!activeDetail || activeDetail.sources.length === 0 ? (
                      <p className="m-0 text-sm" style={{ color: 'var(--hugo-ink-secondary)' }}>
                        No source snapshots gathered yet.
                      </p>
                    ) : (
                      <ul className="m-0 list-none space-y-2 p-0">
                        {activeDetail.sources.map((source) => (
                          <li
                            key={source.id}
                            className="flex flex-wrap items-center justify-between gap-2 border p-3"
                            style={{
                              borderRadius: 'var(--hugo-radius-md)',
                              borderColor: 'var(--hugo-fill-border)',
                            }}
                          >
                            <div className="min-w-0 flex-1 space-y-1">
                              <div className="flex flex-wrap items-center gap-2">
                                <span className="font-medium text-sm">
                                  {source.title || source.uri}
                                </span>
                                <StatusPill tone="info" label={sourceKindLabel(source.source_kind)} />
                                {source.tainted && (
                                  <StatusPill tone="warn" label="Tainted" />
                                )}
                              </div>
                              <div
                                className="truncate font-mono text-xs"
                                style={{ color: 'var(--hugo-ink-muted)' }}
                              >
                                {source.uri}
                              </div>
                            </div>
                            <Button
                              variant="outline"
                              size="sm"
                              data-testid={`research-source-inspect-${source.id}`}
                              onClick={() => setInspectedSource(source)}
                            >
                              Inspect source
                            </Button>
                          </li>
                        ))}
                      </ul>
                    )}

                    {inspectedSource &&
                      inspectedSource.bundle_id === effectiveSelectedId && (
                      <div
                        data-testid="research-source-inspect"
                        className="mt-3 border p-3 text-xs space-y-1"
                        style={{
                          borderRadius: 'var(--hugo-radius-md)',
                          borderColor: 'var(--hugo-fill-border-strong)',
                          backgroundColor: 'var(--hugo-fill-subtle)',
                        }}
                      >
                        <div className="flex items-center justify-between gap-2">
                          <strong>
                            Source snapshot: {inspectedSource.title || inspectedSource.uri}
                          </strong>
                          <Button
                            variant="ghost"
                            size="sm"
                            onClick={() => setInspectedSource(null)}
                          >
                            Close
                          </Button>
                        </div>
                        <div>URI: {inspectedSource.uri}</div>
                        <div>Kind: {sourceKindLabel(inspectedSource.source_kind)}</div>
                        <div>Tainted: {inspectedSource.tainted ? 'Yes (untrusted external evidence)' : 'No'}</div>
                        {inspectedSource.snapshot_blob_sha && (
                          <div className="font-mono">
                            Snapshot SHA: {inspectedSource.snapshot_blob_sha}
                          </div>
                        )}
                        {inspectedSource.content_hash && (
                          <div className="font-mono">
                            Content hash: {inspectedSource.content_hash}
                          </div>
                        )}
                      </div>
                    )}
                  </CardContent>
                </Card>

                {/* Structured Notes */}
                <Card data-testid="research-notes-card">
                  <CardHeader>
                    <CardTitle>Extracted Structured Notes</CardTitle>
                    <StatusPill
                      tone="info"
                      label={`${activeDetail?.notes.length ?? 0} notes`}
                    />
                  </CardHeader>
                  <CardContent>
                    {!activeDetail || activeDetail.notes.length === 0 ? (
                      <p className="m-0 text-sm" style={{ color: 'var(--hugo-ink-secondary)' }}>
                        Structured notes will populate as the off-context gatherer extracts claims.
                      </p>
                    ) : (
                      <ul className="m-0 list-none space-y-2 p-0">
                        {activeDetail.notes.map((note) => {
                          const conf = confidenceDisplay(note.confidence);
                          return (
                            <li
                              key={note.id}
                              className="border p-3 text-sm space-y-1"
                              style={{
                                borderRadius: 'var(--hugo-radius-md)',
                                borderColor: 'var(--hugo-fill-border)',
                              }}
                            >
                              <div className="flex flex-wrap items-center justify-between gap-2">
                                <span className="font-medium">{note.claim}</span>
                                <StatusPill tone={conf.tone} label={conf.label} />
                              </div>
                              <p
                                className="m-0 text-xs"
                                style={{ color: 'var(--hugo-ink-secondary)' }}
                              >
                                {note.excerpt}
                              </p>
                              <div
                                className="font-mono text-xs"
                                style={{ color: 'var(--hugo-ink-muted)' }}
                              >
                                Sub-question #{note.sub_question_idx + 1}
                                {note.source_id ? ` · Source ${note.source_id}` : ''}
                              </div>
                            </li>
                          );
                        })}
                      </ul>
                    )}
                  </CardContent>
                  {!canWrite && (
                    <CardFooter>
                      <span className="text-xs" style={{ color: 'var(--hugo-ink-muted)' }}>
                        Read-only access: launching or canceling research requires research:write.
                      </span>
                    </CardFooter>
                  )}
                </Card>
              </>
            )}
          </div>
        </div>
      </ScreenState>

      <DialogRoot open={newDialogOpen} onOpenChange={setNewDialogOpen}>
        <DialogContent
          title="Start Special Research Mode"
          description="Decompose a deep research query into sub-questions and gather read-only tainted sources off-context."
          data-testid="research-new-dialog"
        >
          <form onSubmit={(e) => void handleCreateSubmit(e)} className="space-y-3">
            <div className="space-y-1">
              <label htmlFor="research-title" className="block text-xs font-medium">
                Title
              </label>
              <Input
                id="research-title"
                data-testid="research-title-input"
                placeholder="Q4 Competitive Landscape"
                value={titleInput}
                onChange={(e) => setTitleInput(e.target.value)}
                required
              />
            </div>

            <div className="space-y-1">
              <label htmlFor="research-query" className="block text-xs font-medium">
                Research query
              </label>
              <textarea
                id="research-query"
                data-testid="research-query-input"
                rows={3}
                placeholder="Compare enterprise agent orchestration platforms on revenue, compliance, and latency."
                value={queryInput}
                onChange={(e) => setQueryInput(e.target.value)}
                required
                className="w-full border p-2 text-sm"
                style={{
                  borderRadius: 'var(--hugo-radius-md)',
                  backgroundColor: 'var(--hugo-fill-subtle)',
                  borderColor: 'var(--hugo-fill-border-strong)',
                  color: 'var(--hugo-ink-primary)',
                }}
              />
            </div>

            <div className="grid grid-cols-1 gap-3 sm:grid-cols-3">
              <div className="space-y-1">
                <label htmlFor="research-bot-id" className="block text-xs font-medium">
                  Bot
                </label>
                {bots.length > 0 ? (
                  <select
                    id="research-bot-id"
                    data-testid="research-bot-input"
                    value={botIdInput}
                    onChange={(e) => setBotIdInput(e.target.value)}
                    required
                    className="w-full border px-2 py-2 text-sm"
                    style={{
                      borderRadius: 'var(--hugo-radius-md)',
                      backgroundColor: 'var(--hugo-fill-subtle)',
                      borderColor: 'var(--hugo-fill-border-strong)',
                      color: 'var(--hugo-ink-primary)',
                    }}
                  >
                    {!bots.some((b) => b.id === botIdInput) && botIdInput && (
                      <option value={botIdInput}>{botIdInput}</option>
                    )}
                    {bots.map((bot) => (
                      <option key={bot.id} value={bot.id}>
                        {bot.name} ({bot.id})
                      </option>
                    ))}
                  </select>
                ) : (
                  <Input
                    id="research-bot-id"
                    data-testid="research-bot-input"
                    placeholder={
                      canReadBots && botsQuery.isPending ? 'Loading bots…' : 'Enter bot ULID'
                    }
                    value={botIdInput}
                    onChange={(e) => setBotIdInput(e.target.value)}
                    required
                  />
                )}
              </div>

              <div className="space-y-1">
                <label htmlFor="research-format" className="block text-xs font-medium">
                  Deliverable format
                </label>
                <select
                  id="research-format"
                  data-testid="research-format-select"
                  value={formatInput}
                  onChange={(e) => setFormatInput(e.target.value as ResearchArtifactFormat)}
                  className="w-full border px-2 py-2 text-sm"
                  style={{
                    borderRadius: 'var(--hugo-radius-md)',
                    backgroundColor: 'var(--hugo-fill-subtle)',
                    borderColor: 'var(--hugo-fill-border-strong)',
                    color: 'var(--hugo-ink-primary)',
                  }}
                >
                  <option value="md">Markdown (md)</option>
                  <option value="html">HTML (html)</option>
                  <option value="pdf">PDF (pdf)</option>
                </select>
              </div>

              <div className="space-y-1">
                <label htmlFor="research-tier" className="block text-xs font-medium">
                  Storage tier
                </label>
                <select
                  id="research-tier"
                  data-testid="research-tier-select"
                  value={tierInput}
                  onChange={(e) => setTierInput(e.target.value as StorageTier)}
                  className="w-full border px-2 py-2 text-sm"
                  style={{
                    borderRadius: 'var(--hugo-radius-md)',
                    backgroundColor: 'var(--hugo-fill-subtle)',
                    borderColor: 'var(--hugo-fill-border-strong)',
                    color: 'var(--hugo-ink-primary)',
                  }}
                >
                  <option value="cloud">Cloud</option>
                  <option value="host">Host</option>
                </select>
              </div>
            </div>

            <div className="space-y-1">
              <label htmlFor="research-subquestions" className="block text-xs font-medium">
                Optional sub-questions (one per line)
              </label>
              <textarea
                id="research-subquestions"
                data-testid="research-subquestions-input"
                rows={2}
                placeholder="Leave blank to decompose automatically"
                value={subQuestionsInput}
                onChange={(e) => setSubQuestionsInput(e.target.value)}
                className="w-full border p-2 text-sm"
                style={{
                  borderRadius: 'var(--hugo-radius-md)',
                  backgroundColor: 'var(--hugo-fill-subtle)',
                  borderColor: 'var(--hugo-fill-border-strong)',
                  color: 'var(--hugo-ink-primary)',
                }}
              />
            </div>

            {formError && (
              <p role="alert" className="m-0 text-xs" style={{ color: 'var(--hugo-status-error)' }}>
                {formError}
              </p>
            )}

            <div className="flex justify-end gap-2 pt-2">
              <Button variant="ghost" onClick={() => setNewDialogOpen(false)}>
                Close
              </Button>
              <Button
                type="submit"
                variant="primary"
                data-testid="research-new-run"
                disabled={!botIdInput.trim() || createMutation.isPending}
              >
                {createMutation.isPending ? 'Starting…' : 'Start Research'}
              </Button>
            </div>
          </form>
        </DialogContent>
      </DialogRoot>
    </section>
  );
}

export default ResearchScreen;
