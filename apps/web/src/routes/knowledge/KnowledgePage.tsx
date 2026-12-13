import { useMemo, useState } from 'react';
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
  type ScreenLifecycleState,
  type StatusTone,
} from '../../components/ui';

type KnowledgeEntry = components['schemas']['KnowledgeEntry'];
type KnowledgeEntryList = components['schemas']['KnowledgeEntryList'];
type KnowledgeLayer = components['schemas']['KnowledgeLayer'];
type KnowledgeRevisionList = components['schemas']['KnowledgeRevisionList'];
type KnowledgeStatus = components['schemas']['KnowledgeStatus'];

type LayerFilter = 'all' | KnowledgeLayer;

export interface KnowledgePageProps {
  mode?: 'workspace' | 'portal';
}

const KNOWLEDGE_QUERY_KEY = ['knowledge', 'list'] as const;

const LAYER_OPTIONS: readonly LayerFilter[] = [
  'all',
  'agent_knowledge',
  'task_knowledge',
  'global_knowledge',
] as const;

function layerLabel(layer: KnowledgeLayer): string {
  switch (layer) {
    case 'agent_knowledge':
      return 'Agent knowledge';
    case 'task_knowledge':
      return 'Task knowledge';
    case 'global_knowledge':
      return 'Global knowledge';
    default: {
      const _exhaustive: never = layer;
      return _exhaustive;
    }
  }
}

function knowledgeStatusTone(status: KnowledgeStatus): StatusTone {
  switch (status) {
    case 'active':
      return 'ok';
    case 'proposed':
      return 'warn';
    case 'rejected':
      return 'error';
    case 'archived':
      return 'idle';
    default: {
      const _exhaustive: never = status;
      return _exhaustive;
    }
  }
}

function knowledgeStatusLabel(status: KnowledgeStatus): string {
  switch (status) {
    case 'active':
      return 'Active';
    case 'proposed':
      return 'Proposed';
    case 'rejected':
      return 'Rejected';
    case 'archived':
      return 'Archived';
    default: {
      const _exhaustive: never = status;
      return _exhaustive;
    }
  }
}

class ApiStatusError extends Error {
  readonly status: number;
  readonly pointer?: string;

  constructor(status: number, message: string, pointer?: string) {
    super(message);
    this.status = status;
    this.pointer = pointer;
  }
}

function extractProblemPointer(error: unknown): string | undefined {
  if (!error || typeof error !== 'object') {
    return undefined;
  }
  const rec = error as Record<string, unknown>;
  if (typeof rec.pointer === 'string' && rec.pointer.trim()) {
    return rec.pointer.trim();
  }
  if (Array.isArray(rec.errors)) {
    for (const item of rec.errors) {
      if (item && typeof item === 'object') {
        const ptr = (item as Record<string, unknown>).pointer;
        if (typeof ptr === 'string' && ptr.trim()) {
          return ptr.trim();
        }
      }
    }
  }
  return undefined;
}

function extractProblemMessage(error: unknown, fallback: string): string {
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

export function KnowledgePage({ mode = 'workspace' }: KnowledgePageProps) {
  const api = useApiClient();
  const perms = usePermissions();
  const online = useOnlineStatus();
  const queryClient = useQueryClient();

  const permissionsLoaded = perms.permissionsLoaded;
  const canRead = permissionsLoaded && perms.hasPermission('knowledge', 'read');
  const canWrite = permissionsLoaded && perms.hasPermission('knowledge', 'write');
  const canAdmin = permissionsLoaded && perms.hasPermission('knowledge', 'admin');

  const [layerFilter, setLayerFilter] = useState<LayerFilter>(
    mode === 'portal' ? 'global_knowledge' : 'all',
  );
  const [selectedId, setSelectedId] = useState<string | null>(null);
  const [draftTitle, setDraftTitle] = useState('');
  const [draftContent, setDraftContent] = useState('');
  const [draftSummary, setDraftSummary] = useState('');
  const [draftBaseRev, setDraftBaseRev] = useState<number>(0);
  const [rejectReason, setRejectReason] = useState('');
  const [selectedTargetRev, setSelectedTargetRev] = useState<number | null>(null);
  const [conflictBanner, setConflictBanner] = useState<string | null>(null);
  const [banner, setBanner] = useState<{ tone: StatusTone; text: string } | null>(null);

  const listQuery = useQuery({
    queryKey: [...KNOWLEDGE_QUERY_KEY, layerFilter],
    enabled: canRead && online,
    queryFn: async (): Promise<KnowledgeEntryList> => {
      const { data, error } = await api.GET('/api/v1/knowledge', {
        params: {
          query: layerFilter === 'all' ? {} : { layer: layerFilter },
        },
      });
      if (error || !data) {
        throw new Error(extractProblemMessage(error, 'Unable to load knowledge entries.'));
      }
      return data;
    },
  });

  const items = listQuery.data?.items ?? [];
  const visibleItems = useMemo(() => {
    if (layerFilter === 'all') {
      return items;
    }
    return items.filter((entry) => entry.layer === layerFilter);
  }, [items, layerFilter]);

  const activeEntry = useMemo(
    () => items.find((entry) => entry.id === selectedId) ?? visibleItems[0] ?? null,
    [items, visibleItems, selectedId],
  );

  const revisionsQuery = useQuery({
    queryKey: ['knowledge', 'revisions', activeEntry?.id],
    enabled: canRead && online && activeEntry !== null,
    queryFn: async (): Promise<KnowledgeRevisionList> => {
      const { data, error } = await api.GET('/api/v1/knowledge/{entryId}/revisions', {
        params: { path: { entryId: activeEntry!.id } },
      });
      if (error || !data) {
        throw new Error(extractProblemMessage(error, 'Unable to load revision history.'));
      }
      return data;
    },
  });

  const selectEntry = (entry: KnowledgeEntry) => {
    setSelectedId(entry.id);
    setDraftTitle(entry.title);
    setDraftContent(entry.content);
    setDraftSummary('');
    setDraftBaseRev(entry.rev);
    setConflictBanner(null);
    setSelectedTargetRev(entry.rev > 1 ? entry.rev - 1 : null);
  };

  const effectiveTitle = selectedId === activeEntry?.id ? draftTitle : (activeEntry?.title ?? '');
  const effectiveContent =
    selectedId === activeEntry?.id ? draftContent : (activeEntry?.content ?? '');
  const effectiveBaseRev =
    selectedId === activeEntry?.id ? draftBaseRev : (activeEntry?.rev ?? 0);

  const saveMutation = useMutation({
    mutationFn: async (input: {
      entry: KnowledgeEntry;
      title: string;
      content: string;
      summary: string;
      baseRev: number;
    }): Promise<KnowledgeEntry> => {
      const { data, error, response } = await api.PUT('/api/v1/knowledge', {
        params: {
          header: { 'Idempotency-Key': createIdempotencyKey('knowledge-save') },
        },
        body: {
          entry_id: input.entry.id,
          layer: input.entry.layer,
          scope_id: input.entry.scope_id,
          key: input.entry.key,
          title: input.title,
          content: input.content,
          summary: input.summary || 'Updated via Knowledge Hub',
          base_rev: input.baseRev,
        },
      });
      if (error || !data) {
        throw new ApiStatusError(
          response.status,
          extractProblemMessage(error, 'Failed to save knowledge entry.'),
        );
      }
      return data;
    },
    onSuccess: (updated) => {
      setConflictBanner(null);
      setDraftBaseRev(updated.rev);
      setDraftTitle(updated.title);
      setDraftContent(updated.content);
      setDraftSummary('');
      setBanner({
        tone: 'ok',
        text: `Saved "${updated.title}" at rev ${updated.rev}.`,
      });
      void queryClient.invalidateQueries({ queryKey: KNOWLEDGE_QUERY_KEY });
      void queryClient.invalidateQueries({ queryKey: ['knowledge', 'revisions', updated.id] });
    },
    onError: (err) => {
      if (err instanceof ApiStatusError && err.status === 409) {
        setConflictBanner(
          `Revision conflict (409): ${err.message}. Reload latest revision before saving again.`,
        );
        return;
      }
      setBanner({
        tone: 'error',
        text: extractProblemMessage(err, 'Failed to save knowledge entry.'),
      });
    },
  });

  const reloadActiveEntry = async (entryId: string) => {
    try {
      const { data, error, response } = await api.GET('/api/v1/knowledge/{entryId}', {
        params: { path: { entryId } },
      });
      if (!error && response.ok && data) {
        setSelectedId(data.id);
        setDraftTitle(data.title);
        setDraftContent(data.content);
        setDraftBaseRev(data.rev);
      }
    } finally {
      await listQuery.refetch();
      void queryClient.invalidateQueries({ queryKey: ['knowledge', 'revisions', entryId] });
    }
  };

  const approveMutation = useMutation({
    mutationFn: async (entry: KnowledgeEntry): Promise<KnowledgeEntry> => {
      const { data, error, response } = await api.POST('/api/v1/knowledge/{entryId}/approve', {
        params: {
          path: { entryId: entry.id },
          header: { 'Idempotency-Key': createIdempotencyKey('knowledge-approve') },
        },
        body: { expected_rev: entry.rev },
      });
      if (error || !response.ok || !data) {
        throw new ApiStatusError(
          response.status,
          extractProblemMessage(error, 'Failed to approve proposal.'),
          extractProblemPointer(error),
        );
      }
      return data;
    },
    onSuccess: (updated) => {
      if (activeEntry?.id === updated.id) {
        setDraftTitle(updated.title);
        setDraftContent(updated.content);
        setDraftBaseRev(updated.rev);
      }
      setConflictBanner(null);
      setBanner({
        tone: 'ok',
        text: `Approved proposal "${updated.title}" (now active at rev ${updated.rev}).`,
      });
      void queryClient.invalidateQueries({ queryKey: KNOWLEDGE_QUERY_KEY });
      void queryClient.invalidateQueries({ queryKey: ['knowledge', 'revisions', updated.id] });
    },
    onError: (err) => {
      if (err instanceof ApiStatusError && err.status === 409) {
        const isStatusConflict = err.pointer === '/status';
        setConflictBanner(
          isStatusConflict
            ? `Status conflict (409): ${err.message}. Reload latest entry status.`
            : `Revision conflict (409): ${err.message}. Reload latest revision before approving again.`,
        );
        return;
      }
      setBanner({
        tone: 'error',
        text: extractProblemMessage(err, 'Failed to approve proposal.'),
      });
    },
  });

  const rejectMutation = useMutation({
    mutationFn: async (input: {
      entry: KnowledgeEntry;
      reason: string;
    }): Promise<KnowledgeEntry> => {
      const { data, error, response } = await api.POST('/api/v1/knowledge/{entryId}/reject', {
        params: {
          path: { entryId: input.entry.id },
          header: { 'Idempotency-Key': createIdempotencyKey('knowledge-reject') },
        },
        body: {
          expected_rev: input.entry.rev,
          reason: input.reason.trim() || 'Rejected by knowledge administrator',
        },
      });
      if (error || !response.ok || !data) {
        throw new ApiStatusError(
          response.status,
          extractProblemMessage(error, 'Failed to reject proposal.'),
          extractProblemPointer(error),
        );
      }
      return data;
    },
    onSuccess: (updated) => {
      if (activeEntry?.id === updated.id) {
        setDraftTitle(updated.title);
        setDraftContent(updated.content);
        setDraftBaseRev(updated.rev);
      }
      setConflictBanner(null);
      setRejectReason('');
      setBanner({
        tone: 'ok',
        text: `Rejected proposal "${updated.title}".`,
      });
      void queryClient.invalidateQueries({ queryKey: KNOWLEDGE_QUERY_KEY });
    },
    onError: (err) => {
      if (err instanceof ApiStatusError && err.status === 409) {
        const isStatusConflict = err.pointer === '/status';
        setConflictBanner(
          isStatusConflict
            ? `Status conflict (409): ${err.message}. Reload latest entry status.`
            : `Revision conflict (409): ${err.message}. Reload latest revision before rejecting again.`,
        );
        return;
      }
      setBanner({
        tone: 'error',
        text: extractProblemMessage(err, 'Failed to reject proposal.'),
      });
    },
  });

  const promoteMutation = useMutation({
    mutationFn: async (entry: KnowledgeEntry): Promise<KnowledgeEntry> => {
      const { data, error, response } = await api.POST('/api/v1/knowledge/{entryId}/promote', {
        params: {
          path: { entryId: entry.id },
          header: { 'Idempotency-Key': createIdempotencyKey('knowledge-promote') },
        },
        body: { target_layer: 'global_knowledge' },
      });
      if (error || !response.ok || !data) {
        throw new Error(extractProblemMessage(error, 'Failed to promote knowledge entry.'));
      }
      return data;
    },
    onSuccess: (promoted) => {
      if (activeEntry?.id === promoted.id) {
        setDraftTitle(promoted.title);
        setDraftContent(promoted.content);
        setDraftBaseRev(promoted.rev);
      }
      setConflictBanner(null);
      setBanner({
        tone: 'ok',
        text: `Promoted "${promoted.title}" into ${layerLabel(promoted.layer)}.`,
      });
      void queryClient.invalidateQueries({ queryKey: KNOWLEDGE_QUERY_KEY });
    },
    onError: (err) => {
      setBanner({
        tone: 'error',
        text: extractProblemMessage(err, 'Failed to promote knowledge entry.'),
      });
    },
  });

  const undoMutation = useMutation({
    mutationFn: async (input: {
      entry: KnowledgeEntry;
      targetRev: number;
    }): Promise<KnowledgeEntry> => {
      const { data, error } = await api.POST('/api/v1/knowledge/{entryId}/undo', {
        params: {
          path: { entryId: input.entry.id },
          header: { 'Idempotency-Key': createIdempotencyKey('knowledge-undo') },
        },
        body: {
          target_rev: input.targetRev,
          expected_rev: input.entry.rev,
        },
      });
      if (error || !data) {
        throw new Error(extractProblemMessage(error, 'Failed to restore prior revision.'));
      }
      return data;
    },
    onSuccess: (restored) => {
      setDraftTitle(restored.title);
      setDraftContent(restored.content);
      setDraftBaseRev(restored.rev);
      setBanner({
        tone: 'ok',
        text: `Restored "${restored.title}" (now rev ${restored.rev}).`,
      });
      void queryClient.invalidateQueries({ queryKey: KNOWLEDGE_QUERY_KEY });
      void queryClient.invalidateQueries({ queryKey: ['knowledge', 'revisions', restored.id] });
    },
    onError: (err) => {
      setBanner({
        tone: 'error',
        text: extractProblemMessage(err, 'Failed to restore prior revision.'),
      });
    },
  });

  const lifecycle: ScreenLifecycleState = useMemo(() => {
    if (!permissionsLoaded) {
      return 'loading';
    }
    if (!canRead) {
      return 'error';
    }
    if (!online) {
      return 'offline';
    }
    if (listQuery.isLoading) {
      return 'loading';
    }
    if (listQuery.isError) {
      return 'error';
    }
    if (visibleItems.length === 0) {
      return 'empty';
    }
    return 'ready';
  }, [permissionsLoaded, canRead, online, listQuery.isLoading, listQuery.isError, visibleItems.length]);

  if (!permissionsLoaded) {
    return (
      <section
        data-testid={mode === 'portal' ? 'screen-portal-knowledge' : 'screen-knowledge'}
        className="space-y-4"
      >
        <ScreenState state="loading" />
      </section>
    );
  }

  if (!canRead) {
    return (
      <section
        data-testid={mode === 'portal' ? 'screen-portal-knowledge' : 'screen-knowledge'}
        className="space-y-4"
      >
        <div data-testid="shell-forbidden">
          <ScreenState
            state="error"
            errorMessage="You do not have permission to view knowledge entries."
          />
        </div>
      </section>
    );
  }

  const errorMessage = extractProblemMessage(listQuery.error, 'Unable to load knowledge entries.');

  const revisions = revisionsQuery.data?.items ?? [];
  const canEditSelected =
    activeEntry !== null &&
    (activeEntry.layer === 'global_knowledge' ? canAdmin : canWrite);

  return (
    <section
      data-testid={mode === 'portal' ? 'screen-portal-knowledge' : 'screen-knowledge'}
      className="space-y-4"
    >
      <header className="flex flex-wrap items-start justify-between gap-3">
        <div>
          <h1 className="m-0 text-xl font-semibold">
            {mode === 'portal'
              ? 'Knowledge Governance & Learning Proposals'
              : 'Knowledge Hub & Learning Proposals'}
          </h1>
          <p className="m-0 mt-1 text-sm" style={{ color: 'var(--hugo-ink-secondary)' }}>
            Browse layered knowledge (`agent_knowledge`, `task_knowledge`, `global_knowledge`),
            review self-learning proposals, promote validated learnings, and roll back revisions.
          </p>
        </div>

        <label className="inline-flex items-center gap-2 text-sm">
          <span style={{ color: 'var(--hugo-ink-secondary)' }}>Layer</span>
          <select
            aria-label="Filter knowledge by layer"
            data-testid="knowledge-layer-filter"
            value={layerFilter}
            disabled={!canRead || !online}
            onChange={(event) => setLayerFilter(event.target.value as LayerFilter)}
            className="hugo-focus-ring border px-3.5 py-1.5 text-sm"
            style={{
              backgroundColor: 'var(--hugo-surface-panel)',
              borderColor: 'var(--hugo-fill-border-strong)',
              borderRadius: 'var(--hugo-radius-sm)',
              color: 'var(--hugo-ink-primary)',
            }}
          >
            {LAYER_OPTIONS.map((opt) => (
              <option key={opt} value={opt}>
                {opt === 'all' ? 'All layers' : layerLabel(opt)}
              </option>
            ))}
          </select>
        </label>
      </header>

      {banner && (
        <div
          role="status"
          data-testid="knowledge-action-banner"
          className="flex items-center gap-2 border px-3 py-2 text-sm"
          style={{
            borderColor: 'var(--hugo-fill-border)',
            backgroundColor: 'var(--hugo-surface-panel)',
            borderRadius: 'var(--hugo-radius-sm)',
          }}
        >
          <StatusPill tone={banner.tone} label={banner.tone === 'ok' ? 'Updated' : 'Error'} />
          <span>{banner.text}</span>
        </div>
      )}

      {conflictBanner && (
        <div
          role="alert"
          data-testid="knowledge-conflict-banner"
          className="flex flex-wrap items-center justify-between gap-2 border px-3 py-2 text-sm"
          style={{
            borderColor: 'var(--hugo-status-warn)',
            backgroundColor: 'var(--hugo-status-warn-surface)',
            borderRadius: 'var(--hugo-radius-sm)',
          }}
        >
          <div className="flex items-center gap-2">
            <StatusPill tone="warn" label="Conflict 409" />
            <span>{conflictBanner}</span>
          </div>
          <Button
            size="sm"
            variant="outline"
            data-testid="knowledge-conflict-reload"
            onClick={() => {
              setConflictBanner(null);
              if (activeEntry) {
                void reloadActiveEntry(activeEntry.id);
              } else {
                void listQuery.refetch();
              }
            }}
          >
            Reload latest
          </Button>
        </div>
      )}

      <ScreenState
        state={lifecycle}
        emptyTitle="No knowledge entries in this layer"
        emptyDescription="Self-learning proposals and curated playbooks appear here once bots or team members record them."
        errorMessage={errorMessage}
        onRetry={canRead ? () => void listQuery.refetch() : undefined}
        retryTestId="knowledge-retry"
      >
        <div className="grid gap-4 lg:grid-cols-[minmax(0,1.15fr)_minmax(0,1.5fr)]">
          <div className="space-y-2" data-testid="knowledge-entry-list">
            {visibleItems.map((entry) => {
              const isSelected = activeEntry?.id === entry.id;
              return (
                <button
                  key={entry.id}
                  type="button"
                  data-testid={`knowledge-row-${entry.id}`}
                  aria-pressed={isSelected}
                  onClick={() => selectEntry(entry)}
                  className="hugo-focus-ring block w-full cursor-pointer border p-3 text-left"
                  style={{
                    borderColor: isSelected
                      ? 'var(--hugo-status-info)'
                      : 'var(--hugo-fill-border)',
                    backgroundColor: 'var(--hugo-surface-panel)',
                    borderRadius: 'var(--hugo-radius-sm)',
                  }}
                >
                  <div className="flex flex-wrap items-center justify-between gap-2">
                    <span className="text-sm font-semibold">{entry.title}</span>
                    <StatusPill
                      tone={knowledgeStatusTone(entry.status)}
                      label={knowledgeStatusLabel(entry.status)}
                    />
                  </div>
                  <div
                    className="mt-1 flex flex-wrap gap-2 text-xs"
                    style={{ color: 'var(--hugo-ink-secondary)' }}
                  >
                    <span>{layerLabel(entry.layer)}</span>
                    <span className="font-mono">{entry.key}</span>
                    <span>rev {entry.rev}</span>
                  </div>
                </button>
              );
            })}
          </div>

          {activeEntry && (
            <Card data-testid="knowledge-editor-panel">
              <CardHeader className="flex flex-wrap flex-row items-center justify-between gap-2">
                <div>
                  <CardTitle>{activeEntry.title}</CardTitle>
                  <CardDescription>
                    {layerLabel(activeEntry.layer)} · {activeEntry.key} · rev {activeEntry.rev} ·
                    Updated by <EntityLabel id={activeEntry.updated_by} />
                  </CardDescription>
                </div>
                <StatusPill
                  tone={knowledgeStatusTone(activeEntry.status)}
                  label={knowledgeStatusLabel(activeEntry.status)}
                />
              </CardHeader>
              <CardContent className="space-y-4">
                <form
                  className="space-y-3"
                  onSubmit={(event) => {
                    event.preventDefault();
                    saveMutation.mutate({
                      entry: activeEntry,
                      title: effectiveTitle,
                      content: effectiveContent,
                      summary: draftSummary,
                      baseRev: effectiveBaseRev,
                    });
                  }}
                >
                  <label className="flex flex-col gap-1 text-sm">
                    <span className="font-medium">Title</span>
                    <Input
                      data-testid="knowledge-title-input"
                      disabled={!canEditSelected}
                      value={effectiveTitle}
                      onChange={(event) => {
                        if (selectedId !== activeEntry.id) {
                          setSelectedId(activeEntry.id);
                          setDraftContent(activeEntry.content);
                          setDraftBaseRev(activeEntry.rev);
                        }
                        setDraftTitle(event.target.value);
                      }}
                    />
                  </label>

                  <label className="flex flex-col gap-1 text-sm">
                    <span className="font-medium">Content (Markdown)</span>
                    <textarea
                      rows={5}
                      data-testid="knowledge-content-input"
                      disabled={!canEditSelected}
                      value={effectiveContent}
                      onChange={(event) => {
                        if (selectedId !== activeEntry.id) {
                          setSelectedId(activeEntry.id);
                          setDraftTitle(activeEntry.title);
                          setDraftBaseRev(activeEntry.rev);
                        }
                        setDraftContent(event.target.value);
                      }}
                      className="hugo-focus-ring border p-2.5 text-sm font-mono"
                      style={{
                        backgroundColor: 'var(--hugo-surface-panel)',
                        borderColor: 'var(--hugo-fill-border-strong)',
                        borderRadius: 'var(--hugo-radius-sm)',
                        color: 'var(--hugo-ink-primary)',
                      }}
                    />
                  </label>

                  <label className="flex flex-col gap-1 text-sm">
                    <span className="font-medium">Change summary</span>
                    <Input
                      data-testid="knowledge-summary-input"
                      placeholder="Explain what changed"
                      disabled={!canEditSelected}
                      value={draftSummary}
                      onChange={(event) => setDraftSummary(event.target.value)}
                    />
                  </label>

                  <div className="flex flex-wrap items-center gap-2">
                    {canEditSelected && (
                      <Button
                        type="submit"
                        variant="primary"
                        data-testid="knowledge-save"
                        disabled={saveMutation.isPending}
                      >
                        Save revision (base rev {effectiveBaseRev})
                      </Button>
                    )}

                    {activeEntry.layer !== 'global_knowledge' && (
                      <PermissionGate require={{ obj: 'knowledge', act: 'admin' }}>
                        <Button
                          type="button"
                          variant="outline"
                          data-testid="knowledge-promote"
                          disabled={promoteMutation.isPending}
                          onClick={() => promoteMutation.mutate(activeEntry)}
                        >
                          Promote to Global Knowledge
                        </Button>
                      </PermissionGate>
                    )}
                  </div>
                </form>

                {activeEntry.status === 'proposed' && (
                  <PermissionGate require={{ obj: 'knowledge', act: 'admin' }}>
                    <div
                      data-testid="knowledge-proposal-actions"
                      className="space-y-2 border-t pt-3"
                      style={{ borderColor: 'var(--hugo-fill-border)' }}
                    >
                      <div className="text-xs font-semibold uppercase tracking-wide">
                        Proposal Review Queue
                      </div>
                      <label className="flex flex-col gap-1 text-sm">
                        <span className="font-medium">Rejection reason (optional)</span>
                        <Input
                          data-testid="knowledge-reject-reason-input"
                          placeholder="Outdated SOP or needs verification"
                          value={rejectReason}
                          onChange={(event) => setRejectReason(event.target.value)}
                        />
                      </label>
                      <div className="flex flex-wrap items-center gap-2">
                        <Button
                          type="button"
                          variant="primary"
                          data-testid="knowledge-proposal-approve"
                          disabled={approveMutation.isPending}
                          onClick={() => approveMutation.mutate(activeEntry)}
                        >
                          Approve proposal
                        </Button>
                        <Button
                          type="button"
                          variant="danger"
                          data-testid="knowledge-proposal-reject"
                          disabled={rejectMutation.isPending}
                          onClick={() =>
                            rejectMutation.mutate({ entry: activeEntry, reason: rejectReason })
                          }
                        >
                          Reject proposal
                        </Button>
                      </div>
                    </div>
                  </PermissionGate>
                )}

                <div
                  className="space-y-2 border-t pt-3"
                  style={{ borderColor: 'var(--hugo-fill-border)' }}
                >
                  <div className="flex items-center justify-between gap-2">
                    <h2 className="m-0 text-xs font-semibold uppercase tracking-wide">
                      Revision History &amp; Undo
                    </h2>
                    {canEditSelected && activeEntry.rev > 1 && (
                      <Button
                        type="button"
                        size="sm"
                        variant="outline"
                        data-testid="knowledge-undo"
                        disabled={undoMutation.isPending}
                        onClick={() =>
                          undoMutation.mutate({
                            entry: activeEntry,
                            targetRev: selectedTargetRev ?? activeEntry.rev - 1,
                          })
                        }
                      >
                        Restore rev {selectedTargetRev ?? activeEntry.rev - 1}
                      </Button>
                    )}
                  </div>

                  {revisions.length === 0 ? (
                    <p className="m-0 text-xs" style={{ color: 'var(--hugo-ink-muted)' }}>
                      No prior revisions loaded.
                    </p>
                  ) : (
                    <ul
                      data-testid="knowledge-revision-list"
                      className="m-0 list-none space-y-1.5 p-0 text-xs"
                    >
                      {revisions.map((rev) => (
                        <li
                          key={rev.id}
                          className="flex flex-wrap items-center justify-between gap-2 border px-2.5 py-1.5"
                          style={{
                            borderColor: 'var(--hugo-fill-border)',
                            borderRadius: 'var(--hugo-radius-sm)',
                          }}
                        >
                          <span>
                            <strong>rev {rev.rev}</strong> · {rev.summary} ({rev.actor})
                          </span>
                          {rev.rev < activeEntry.rev && canEditSelected && (
                            <Button
                              type="button"
                              size="sm"
                              variant="ghost"
                              onClick={() => setSelectedTargetRev(rev.rev)}
                            >
                              {selectedTargetRev === rev.rev ? 'Selected' : `Select rev ${rev.rev}`}
                            </Button>
                          )}
                        </li>
                      ))}
                    </ul>
                  )}
                </div>
              </CardContent>
            </Card>
          )}
        </div>
      </ScreenState>
    </section>
  );
}
