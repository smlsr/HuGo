import { useEffect, useMemo, useState } from 'react';
import { useParams } from '@tanstack/react-router';
import {
  Button,
  Card,
  CardContent,
  CardDescription,
  CardFooter,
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
import { PermissionGate, useOnlineStatus, usePermissions } from '../../app/auth';
import {
  isSharedMemoryPath,
  MemoryApiError,
  useBotQuery,
  useKnowledgeEntriesQuery,
  useKnowledgeRevisionsQuery,
  useMemoryFileQuery,
  useMemoryFilesQuery,
  useMemoryJournalQuery,
  usePutKnowledgeEntryMutation,
  useSaveMemoryFileMutation,
  useToggleBotMemoryMutation,
  useUndoKnowledgeEntryMutation,
  useUndoMemoryMutation,
  type KnowledgeEntry,
  type KnowledgeLayer,
} from './queries';

const STANDARD_MEMORY_PATHS = ['MEMORY.md', 'SOUL.md', 'shared/MEMORY.md'] as const;

const KNOWLEDGE_LAYERS: readonly {
  readonly id: KnowledgeLayer;
  readonly label: string;
  readonly description: string;
}[] = [
  {
    id: 'agent_knowledge',
    label: 'Agent knowledge',
    description: 'Bot-specific learned instructions and durable context for this bot.',
  },
  {
    id: 'task_knowledge',
    label: 'Task knowledge',
    description: 'Reusable playbooks and lessons scoped to recurring tasks, routines, and skills.',
  },
  {
    id: 'global_knowledge',
    label: 'Global knowledge',
    description: 'Organization-wide approved facts shared across all bots (admin-governed).',
  },
];

function knowledgeStatusTone(status: KnowledgeEntry['status']): { tone: StatusTone; label: string } {
  switch (status) {
    case 'active':
      return { tone: 'ok', label: 'Active' };
    case 'proposed':
      return { tone: 'warn', label: 'Proposed' };
    case 'rejected':
      return { tone: 'error', label: 'Rejected' };
    case 'archived':
      return { tone: 'idle', label: 'Archived' };
    default: {
      const _exhaustive: never = status;
      return _exhaustive;
    }
  }
}

export interface MemoryRouteProps {
  /** Optional explicit botId override for standalone unit tests. */
  botId?: string;
}

export function MemoryRoute({ botId: botIdProp }: MemoryRouteProps = {}) {
  const params = useParams({ strict: false }) as { botId?: string };
  const botId = botIdProp ?? params.botId ?? 'atlas';

  const online = useOnlineStatus();
  const { permissionsLoaded, hasPermission } = usePermissions();

  const canReadMemory = hasPermission('memory', 'read');
  const canWriteMemory = hasPermission('memory', 'write');
  const canReadKnowledge = hasPermission('knowledge', 'read');
  const canWriteKnowledge = hasPermission('knowledge', 'write');
  const canAdminKnowledge = hasPermission('knowledge', 'admin');

  const canReadAny = canReadMemory || canReadKnowledge;

  const [selectedPath, setSelectedPath] = useState<string>('MEMORY.md');
  const [draftContent, setDraftContent] = useState<string>('');
  const [draftRev, setDraftRev] = useState<number>(0);
  const [saveNotice, setSaveNotice] = useState<string | null>(null);
  const [conflictNotice, setConflictNotice] = useState<string | null>(null);
  const [actionError, setActionError] = useState<string | null>(null);
  const [toggleNotice, setToggleNotice] = useState<string | null>(null);
  const [journalOpen, setJournalOpen] = useState<boolean>(false);

  const [activeLayer, setActiveLayer] = useState<KnowledgeLayer>('agent_knowledge');
  const [selectedKnowledgeId, setSelectedKnowledgeId] = useState<string | null>(null);
  const [knowledgeTitle, setKnowledgeTitle] = useState('');
  const [knowledgeKey, setKnowledgeKey] = useState('');
  const [knowledgeScopeId, setKnowledgeScopeId] = useState('');
  const [knowledgeContent, setKnowledgeContent] = useState('');
  const [knowledgeBaseRev, setKnowledgeBaseRev] = useState(0);
  const [knowledgeNotice, setKnowledgeNotice] = useState<string | null>(null);

  const scopeForLayer = activeLayer === 'agent_knowledge' ? botId : undefined;
  const isSharedPath = isSharedMemoryPath(selectedPath);

  const botQuery = useBotQuery(botId, permissionsLoaded && canReadAny);
  const filesQuery = useMemoryFilesQuery(botId, permissionsLoaded && canReadMemory);
  const fileQueryEnabled =
    permissionsLoaded &&
    canReadMemory &&
    (selectedPath === 'MEMORY.md' || isSharedPath || filesQuery.isSuccess);
  const fileQuery = useMemoryFileQuery(
    botId,
    selectedPath,
    fileQueryEnabled,
    filesQuery.isSuccess,
  );
  const journalQuery = useMemoryJournalQuery(
    botId,
    selectedPath,
    permissionsLoaded && canReadKnowledge && !isSharedPath,
  );
  const knowledgeQuery = useKnowledgeEntriesQuery(
    activeLayer,
    scopeForLayer,
    permissionsLoaded && canReadKnowledge,
  );
  const knowledgeRevisionsQuery = useKnowledgeRevisionsQuery(
    selectedKnowledgeId,
    permissionsLoaded && canReadKnowledge && journalOpen,
  );

  const saveMemoryMutation = useSaveMemoryFileMutation(botId);
  const undoMemoryMutation = useUndoMemoryMutation(botId);
  const toggleMemoryMutation = useToggleBotMemoryMutation(botId);
  const putKnowledgeMutation = usePutKnowledgeEntryMutation(activeLayer, scopeForLayer);
  const undoKnowledgeMutation = useUndoKnowledgeEntryMutation(activeLayer, scopeForLayer);

  useEffect(() => {
    if (fileQuery.data) {
      setDraftContent(fileQuery.data.content);
      setDraftRev(fileQuery.data.rev);
    }
  }, [fileQuery.data]);

  const availablePaths = useMemo(() => {
    const set = new Set<string>(STANDARD_MEMORY_PATHS);
    for (const file of filesQuery.data ?? []) {
      if (file.path) {
        set.add(file.path);
      }
    }
    return Array.from(set);
  }, [filesQuery.data]);

  const journalEntries = useMemo(() => {
    if (isSharedPath) return [];
    const raw = journalQuery.data ?? [];
    return [...raw].reverse();
  }, [isSharedPath, journalQuery.data]);

  const latestJournalEntry = journalEntries[0] ?? null;
  const knowledgeEntries = knowledgeQuery.data ?? [];

  const canEditActiveLayer =
    activeLayer === 'global_knowledge' ? canAdminKnowledge : canWriteKnowledge;

  const memoryEnabled = botQuery.data?.memory_on ?? true;

  if (permissionsLoaded && !canReadAny) {
    return (
      <section data-testid="screen-memory" className="space-y-4">
        <div data-testid="shell-forbidden">
          <ScreenState
            state="error"
            errorMessage="You do not have permission to view bot memory."
          />
        </div>
      </section>
    );
  }

  let lifecycle: ScreenLifecycleState = 'ready';
  if (
    !permissionsLoaded ||
    (canReadMemory && (filesQuery.isPending || (fileQueryEnabled && fileQuery.isPending)))
  ) {
    lifecycle = 'loading';
  } else if (!online) {
    lifecycle = 'offline';
  } else if (filesQuery.isError || fileQuery.isError) {
    lifecycle = 'error';
  }

  const isEmptyMemory =
    lifecycle === 'ready' &&
    (filesQuery.data?.length ?? 0) === 0 &&
    (fileQuery.data?.rev ?? 0) === 0 &&
    (fileQuery.data?.content ?? '') === '';

  const handleSaveMemory = async () => {
    setActionError(null);
    setSaveNotice(null);
    setConflictNotice(null);

    try {
      const saved = await saveMemoryMutation.mutateAsync({
        path: selectedPath,
        content: draftContent,
        base_rev: draftRev,
      });
      setDraftRev(saved.rev);
      setDraftContent(saved.content);
      setSaveNotice(`Saved ${saved.path} · rev ${saved.rev}`);
    } catch (err) {
      if (err instanceof MemoryApiError && err.status === 409) {
        const isMemoryDisabled =
          !err.pointer &&
          Boolean(err.detail && err.detail.toLowerCase().includes('memory is disabled'));
        if (isMemoryDisabled) {
          setActionError(
            `${err.detail ?? 'Memory is disabled for this bot.'} Enable the Memory toggle above before saving.`,
          );
        } else {
          setConflictNotice(
            err.detail ??
              'Conflict detected: the bot or another session wrote a newer revision meanwhile. Reload latest before saving again.',
          );
        }
      } else {
        setActionError(err instanceof Error ? err.message : 'Unable to save memory file.');
      }
    }
  };

  const handleReloadLatest = async () => {
    setConflictNotice(null);
    setActionError(null);
    if (!fileQueryEnabled) return;
    const refreshed = await fileQuery.refetch();
    if (refreshed.data) {
      setDraftContent(refreshed.data.content);
      setDraftRev(refreshed.data.rev);
    }
  };

  const handleUndoMemory = async (journalId?: string) => {
    if (isSharedPath) {
      setActionError('Undo is only available for bot-scoped memory files.');
      return;
    }
    const targetId = journalId ?? latestJournalEntry?.id;
    if (!targetId) {
      setActionError('No recorded memory revision is available to undo.');
      return;
    }
    setActionError(null);
    setSaveNotice(null);
    setConflictNotice(null);

    try {
      const restored = await undoMemoryMutation.mutateAsync({
        journal_id: targetId,
        path: selectedPath,
      });
      setDraftContent(restored.content);
      setDraftRev(restored.rev);
      setSaveNotice(`Previous content restored · rev ${restored.rev}`);
    } catch (err) {
      setActionError(err instanceof Error ? err.message : 'Unable to undo memory revision.');
    }
  };

  const handleToggleMemory = async (nextChecked: boolean) => {
    setActionError(null);
    setToggleNotice(null);
    try {
      const updated = await toggleMemoryMutation.mutateAsync(nextChecked);
      setToggleNotice(
        updated.memory_on === false ? 'Memory paused for this bot.' : 'Memory enabled for this bot.',
      );
    } catch (err) {
      setActionError(err instanceof Error ? err.message : 'Unable to save memory switch.');
    }
  };

  const handleResetKnowledgeForm = () => {
    setSelectedKnowledgeId(null);
    setKnowledgeKey('');
    setKnowledgeTitle('');
    setKnowledgeScopeId('');
    setKnowledgeContent('');
    setKnowledgeBaseRev(0);
    setKnowledgeNotice(null);
  };

  const handleSelectKnowledgeEntry = (entry: KnowledgeEntry) => {
    setSelectedKnowledgeId(entry.id);
    setKnowledgeKey(entry.key);
    setKnowledgeTitle(entry.title);
    setKnowledgeScopeId(entry.scope_id);
    setKnowledgeContent(entry.content);
    setKnowledgeBaseRev(entry.rev);
    setKnowledgeNotice(null);
  };

  const handleSaveKnowledge = async () => {
    if (!canEditActiveLayer) return;
    setActionError(null);
    setKnowledgeNotice(null);
    const trimmedKey = knowledgeKey.trim();
    if (!trimmedKey) {
      setActionError('Enter a logical key for the knowledge entry.');
      return;
    }
    const trimmedScope = knowledgeScopeId.trim();
    const resolvedScopeId =
      activeLayer === 'agent_knowledge'
        ? trimmedScope || botId
        : activeLayer === 'task_knowledge'
          ? trimmedScope || 'default'
          : trimmedScope || undefined;
    try {
      const saved = await putKnowledgeMutation.mutateAsync({
        entry_id: selectedKnowledgeId ?? undefined,
        layer: activeLayer,
        scope_id: resolvedScopeId,
        key: trimmedKey,
        title: knowledgeTitle.trim() || trimmedKey,
        content: knowledgeContent,
        base_rev: knowledgeBaseRev,
      });
      setSelectedKnowledgeId(saved.id);
      setKnowledgeScopeId(saved.scope_id);
      setKnowledgeBaseRev(saved.rev);
      setKnowledgeNotice(`Saved ${saved.layer} entry "${saved.key}" · rev ${saved.rev}`);
    } catch (err) {
      if (err instanceof MemoryApiError && err.status === 409) {
        setConflictNotice(
          err.detail ?? 'Knowledge entry was updated elsewhere. Reload before saving again.',
        );
      } else {
        setActionError(err instanceof Error ? err.message : 'Unable to save knowledge entry.');
      }
    }
  };

  const handleUndoKnowledge = async (entryId: string, revisionId: string) => {
    if (!canEditActiveLayer) return;
    setActionError(null);
    setKnowledgeNotice(null);
    try {
      const restored = await undoKnowledgeMutation.mutateAsync({
        entryId,
        body: { revision_id: revisionId },
      });
      setKnowledgeContent(restored.content);
      setKnowledgeBaseRev(restored.rev);
      setKnowledgeNotice(`Restored "${restored.key}" · rev ${restored.rev}`);
    } catch (err) {
      setActionError(err instanceof Error ? err.message : 'Unable to undo knowledge revision.');
    }
  };

  const primaryErrorMessage =
    filesQuery.error?.message ?? fileQuery.error?.message ?? 'Unable to load memory.';

  return (
    <section data-testid="screen-memory" className="space-y-4">
      <header className="flex flex-wrap items-start justify-between gap-3">
        <div>
          <h1 className="m-0 text-xl font-semibold">
            Memory · {botQuery.data?.name || botId}
          </h1>
          <p className="mt-1 text-sm" style={{ color: 'var(--hugo-ink-secondary)' }}>
            Inspect and edit Markdown memory files, explore multi-layer knowledge, and review or
            undo learning revisions.
          </p>
        </div>

        <div className="flex flex-wrap items-center gap-3">
          <StatusPill
            data-testid="memory-enabled-pill"
            tone={memoryEnabled ? 'ok' : 'idle'}
            label={memoryEnabled ? 'Memory on' : 'Memory off'}
          />

          <PermissionGate require={{ obj: 'bot', act: 'write' }}>
            <Switch
              data-testid="memory-toggle"
              checked={memoryEnabled}
              disabled={!online || toggleMemoryMutation.isPending}
              onCheckedChange={(checked) => void handleToggleMemory(checked)}
              label={memoryEnabled ? 'Memory enabled' : 'Memory paused'}
            />
          </PermissionGate>

          <Button
            variant="outline"
            size="sm"
            data-testid="memory-journal-open"
            onClick={() => setJournalOpen((prev) => !prev)}
          >
            {journalOpen ? 'Hide revision journal' : 'Revision journal & diff'}
          </Button>
        </div>
      </header>

      {toggleNotice && (
        <div data-testid="memory-toggle-notice" role="status" className="flex items-center gap-2 text-sm">
          <StatusPill tone="ok" label="Saved" />
          <span>{toggleNotice}</span>
        </div>
      )}

      {conflictNotice && (
        <Card
          data-testid="memory-conflict-notice"
          role="alert"
          style={{ borderColor: 'var(--hugo-status-warn)' }}
        >
          <CardHeader>
            <div>
              <CardTitle>Revision conflict detected</CardTitle>
              <CardDescription>{conflictNotice}</CardDescription>
            </div>
            <div className="flex items-center gap-2">
              <StatusPill tone="warn" label="Conflict (409)" />
              <Button
                variant="outline"
                size="sm"
                data-testid="memory-conflict-reload"
                onClick={() => void handleReloadLatest()}
              >
                Reload latest
              </Button>
            </div>
          </CardHeader>
        </Card>
      )}

      {actionError && (
        <Card data-testid="memory-action-error" role="alert">
          <CardHeader>
            <div className="flex items-center gap-2">
              <StatusPill tone="error" label="Action failed" />
              <span className="text-sm">{actionError}</span>
            </div>
            <Button
              variant="outline"
              size="sm"
              data-testid="memory-error-retry"
              onClick={() => {
                setActionError(null);
                void filesQuery.refetch();
                if (fileQueryEnabled) {
                  void fileQuery.refetch();
                }
              }}
            >
              Retry
            </Button>
          </CardHeader>
        </Card>
      )}

      <ScreenState
        state={lifecycle}
        errorMessage={primaryErrorMessage}
        onRetry={() => {
          void filesQuery.refetch();
          if (fileQueryEnabled) {
            void fileQuery.refetch();
          }
        }}
        retryTestId="memory-retry"
      >
        <div className="space-y-4">
          {isEmptyMemory && (
            <div data-testid="memory-empty-state">
              <ScreenState
                state="empty"
                emptyTitle="No memory written yet"
                emptyDescription="Add notes below to create MEMORY.md for this bot."
              />
            </div>
          )}

          {canReadMemory && (
            <Card data-testid="memory-editor-card">
              <CardHeader>
                <div>
                  <CardTitle>Markdown memory files</CardTitle>
                  <CardDescription>
                    Active file: <span className="font-mono">{selectedPath}</span> · rev {draftRev}
                  </CardDescription>
                </div>
                <div className="flex flex-wrap items-center gap-1.5">
                  {availablePaths.map((path) => {
                    const active = path === selectedPath;
                    return (
                      <Button
                        key={path}
                        size="sm"
                        variant={active ? 'primary' : 'outline'}
                        data-testid={`memory-file-tab-${path.replace(/[^a-zA-Z0-9]/g, '-')}`}
                        onClick={() => {
                          setSelectedPath(path);
                          setSaveNotice(null);
                          setConflictNotice(null);
                        }}
                      >
                        {path}
                      </Button>
                    );
                  })}
                </div>
              </CardHeader>
              <CardContent className="space-y-3">
                <textarea
                  data-testid="memory-editor"
                  aria-label="Memory Markdown content"
                  rows={10}
                  value={draftContent}
                  readOnly={!canWriteMemory || !online}
                  onChange={(e) => setDraftContent(e.target.value)}
                  className="hugo-focus-ring w-full border p-3 font-mono text-sm"
                  style={{
                    borderRadius: 'var(--hugo-radius-md)',
                    backgroundColor: 'var(--hugo-fill-subtle)',
                    borderColor: 'var(--hugo-fill-border-strong)',
                    color: 'var(--hugo-ink-primary)',
                  }}
                />
                {saveNotice && (
                  <div
                    data-testid="memory-save-notice"
                    role="status"
                    className="flex items-center gap-2 text-sm"
                  >
                    <StatusPill tone="ok" label="Saved" />
                    <span>{saveNotice}</span>
                  </div>
                )}
              </CardContent>
              <CardFooter className="justify-between">
                <div className="text-xs" style={{ color: 'var(--hugo-ink-secondary)' }}>
                  {fileQuery.data?.updated_at
                    ? `Last updated: ${fileQuery.data.updated_at}`
                    : 'Not yet saved'}
                </div>
                <div className="flex flex-wrap items-center gap-2">
                  <PermissionGate require={{ obj: 'memory', act: 'write' }}>
                    <Button
                      variant="outline"
                      data-testid="memory-undo"
                      disabled={
                        !online ||
                        isSharedPath ||
                        undoMemoryMutation.isPending ||
                        latestJournalEntry === null
                      }
                      onClick={() => void handleUndoMemory()}
                    >
                      {undoMemoryMutation.isPending ? 'Restoring…' : 'Undo last change'}
                    </Button>
                    <Button
                      variant="primary"
                      data-testid="memory-save"
                      disabled={!online || saveMemoryMutation.isPending}
                      onClick={() => void handleSaveMemory()}
                    >
                      {saveMemoryMutation.isPending ? 'Saving…' : 'Save memory'}
                    </Button>
                  </PermissionGate>
                </div>
              </CardFooter>
            </Card>
          )}

          {canReadKnowledge && (
            <Card data-testid="memory-knowledge-card">
              <CardHeader>
                <div>
                  <CardTitle>Multi-layer knowledge</CardTitle>
                  <CardDescription>
                    Inspect learned entries across agent, task, and global layers.
                  </CardDescription>
                </div>
                <div
                  role="tablist"
                  aria-label="Knowledge layers"
                  className="flex flex-wrap items-center gap-1.5"
                >
                  {KNOWLEDGE_LAYERS.map((layer) => {
                    const active = activeLayer === layer.id;
                    return (
                      <Button
                        key={layer.id}
                        role="tab"
                        aria-selected={active}
                        size="sm"
                        variant={active ? 'primary' : 'outline'}
                        data-testid="memory-layer-tab"
                        data-layer={layer.id}
                        onClick={() => {
                          setActiveLayer(layer.id);
                          handleResetKnowledgeForm();
                        }}
                      >
                        {layer.label}
                      </Button>
                    );
                  })}
                </div>
              </CardHeader>
              <CardContent className="space-y-3">
                <p className="m-0 text-xs" style={{ color: 'var(--hugo-ink-secondary)' }}>
                  {KNOWLEDGE_LAYERS.find((l) => l.id === activeLayer)?.description}
                </p>

                {activeLayer === 'global_knowledge' && !canAdminKnowledge && (
                  <div
                    data-testid="global-knowledge-readonly-notice"
                    role="status"
                    className="flex items-center gap-2 text-xs"
                  >
                    <StatusPill tone="info" label="Read-only" />
                    <span>
                      Global knowledge requires admin permission (knowledge:admin) to edit directly.
                    </span>
                  </div>
                )}

                {knowledgeEntries.length === 0 ? (
                  <div
                    data-testid="knowledge-layer-empty"
                    className="border p-3 text-sm"
                    style={{
                      borderColor: 'var(--hugo-fill-border)',
                      borderRadius: 'var(--hugo-radius-md)',
                      color: 'var(--hugo-ink-secondary)',
                    }}
                  >
                    No entries recorded in {activeLayer.replace('_', ' ')} yet.
                  </div>
                ) : (
                  <div className="space-y-2" data-testid="knowledge-entries-list">
                    {knowledgeEntries.map((entry) => {
                      const badge = knowledgeStatusTone(entry.status);
                      const selected = entry.id === selectedKnowledgeId;
                      return (
                        <div
                          key={entry.id}
                          data-testid="knowledge-entry-row"
                          data-layer={entry.layer}
                          className="flex flex-wrap items-center justify-between gap-2 border p-3"
                          style={{
                            borderColor: selected
                              ? 'var(--hugo-identity-teal)'
                              : 'var(--hugo-fill-border)',
                            borderRadius: 'var(--hugo-radius-md)',
                          }}
                        >
                          <div className="space-y-0.5">
                            <div className="flex flex-wrap items-center gap-2">
                              <span className="font-medium text-sm">{entry.title}</span>
                              <span
                                className="font-mono text-xs"
                                style={{ color: 'var(--hugo-ink-muted)' }}
                              >
                                {entry.key}
                              </span>
                              <StatusPill tone={badge.tone} label={badge.label} />
                            </div>
                            <div
                              className="text-xs"
                              style={{ color: 'var(--hugo-ink-secondary)' }}
                            >
                              rev {entry.rev} · updated by {entry.updated_by}
                              {entry.source_run_id ? ` · run ${entry.source_run_id}` : ''}
                            </div>
                          </div>
                          <Button
                            variant="outline"
                            size="sm"
                            data-testid="knowledge-entry-inspect"
                            onClick={() => handleSelectKnowledgeEntry(entry)}
                          >
                            {canEditActiveLayer ? 'Edit / history' : 'Inspect'}
                          </Button>
                        </div>
                      );
                    })}
                  </div>
                )}

                {canEditActiveLayer && (
                  <div
                    data-testid="knowledge-editor-form"
                    className="space-y-3 border-t pt-3"
                    style={{ borderColor: 'var(--hugo-fill-border)' }}
                  >
                    <div className="grid grid-cols-1 gap-2 sm:grid-cols-2">
                      <Input
                        data-testid="knowledge-key-input"
                        aria-label="Knowledge entry key"
                        placeholder="e.g. prefs/tone"
                        value={knowledgeKey}
                        onChange={(e) => setKnowledgeKey(e.target.value)}
                        disabled={!online}
                      />
                      <Input
                        data-testid="knowledge-title-input"
                        aria-label="Knowledge entry title"
                        placeholder="Entry title"
                        value={knowledgeTitle}
                        onChange={(e) => setKnowledgeTitle(e.target.value)}
                        disabled={!online}
                      />
                    </div>
                    {activeLayer === 'task_knowledge' && (
                      <Input
                        data-testid="knowledge-scope-input"
                        aria-label="Task knowledge scope"
                        placeholder="Task scope ID (e.g. triage or routine:morning-brief)"
                        value={knowledgeScopeId}
                        onChange={(e) => setKnowledgeScopeId(e.target.value)}
                        disabled={!online}
                      />
                    )}
                    <textarea
                      data-testid="knowledge-content-input"
                      aria-label="Knowledge entry content"
                      rows={4}
                      placeholder="Write knowledge entry content…"
                      value={knowledgeContent}
                      onChange={(e) => setKnowledgeContent(e.target.value)}
                      disabled={!online}
                      className="hugo-focus-ring w-full border p-2.5 font-mono text-sm"
                      style={{
                        borderRadius: 'var(--hugo-radius-md)',
                        backgroundColor: 'var(--hugo-fill-subtle)',
                        borderColor: 'var(--hugo-fill-border-strong)',
                        color: 'var(--hugo-ink-primary)',
                      }}
                    />
                    <div className="flex flex-wrap items-center justify-between gap-2">
                      {knowledgeNotice ? (
                        <div
                          data-testid="knowledge-save-notice"
                          role="status"
                          className="flex items-center gap-2 text-xs"
                        >
                          <StatusPill tone="ok" label="Saved" />
                          <span>{knowledgeNotice}</span>
                        </div>
                      ) : (
                        <span className="text-xs" style={{ color: 'var(--hugo-ink-muted)' }}>
                          Layer: {activeLayer}
                          {knowledgeScopeId.trim() ? ` · scope ${knowledgeScopeId.trim()}` : ''} · base_rev{' '}
                          {knowledgeBaseRev}
                        </span>
                      )}
                      <div className="flex items-center gap-2">
                        <Button
                          variant="outline"
                          size="sm"
                          data-testid="knowledge-new-entry"
                          disabled={!online || putKnowledgeMutation.isPending}
                          onClick={handleResetKnowledgeForm}
                        >
                          New entry
                        </Button>
                        <Button
                          variant="primary"
                          size="sm"
                          data-testid="knowledge-save"
                          disabled={!online || putKnowledgeMutation.isPending}
                          onClick={() => void handleSaveKnowledge()}
                        >
                          {putKnowledgeMutation.isPending ? 'Saving…' : 'Save knowledge entry'}
                        </Button>
                      </div>
                    </div>
                  </div>
                )}
              </CardContent>
            </Card>
          )}

          {journalOpen && (
            <Card data-testid="memory-journal-panel">
              <CardHeader>
                <div>
                  <CardTitle>Learning revision changelog &amp; diff</CardTitle>
                  <CardDescription>
                    Chronological memory and knowledge revisions with run provenance and one-click
                    undo.
                  </CardDescription>
                </div>
                <StatusPill tone="info" label={`${journalEntries.length} memory revisions`} />
              </CardHeader>
              <CardContent className="space-y-3">
                {isSharedPath ? (
                  <p
                    data-testid="memory-journal-shared-notice"
                    className="m-0 text-sm"
                    style={{ color: 'var(--hugo-ink-secondary)' }}
                  >
                    Revision journal and undo are only available for bot-scoped memory files;{' '}
                    <span className="font-mono">{selectedPath}</span> is shared across the account.
                  </p>
                ) : journalEntries.length === 0 ? (
                  <p className="m-0 text-sm" style={{ color: 'var(--hugo-ink-secondary)' }}>
                    No memory revisions recorded yet for {selectedPath}.
                  </p>
                ) : (
                  <div className="space-y-2" data-testid="memory-journal-list">
                    {journalEntries.map((entry) => (
                      <div
                        key={entry.id}
                        data-testid="memory-journal-entry"
                        className="space-y-2 border p-3"
                        style={{
                          borderColor: 'var(--hugo-fill-border)',
                          borderRadius: 'var(--hugo-radius-md)',
                        }}
                      >
                        <div className="flex flex-wrap items-center justify-between gap-2">
                          <div className="space-y-0.5 text-xs">
                            <div className="font-mono font-medium">
                              {entry.path} · {entry.actor}
                            </div>
                            <div style={{ color: 'var(--hugo-ink-secondary)' }}>
                              {entry.created_at}
                              {entry.run_id ? (
                                <>
                                  {' '}
                                  · Run provenance: <EntityLabel id={entry.run_id} />
                                </>
                              ) : null}
                            </div>
                          </div>
                          <PermissionGate require={{ obj: 'memory', act: 'write' }}>
                            <Button
                              variant="outline"
                              size="sm"
                              data-testid="memory-journal-undo-entry"
                              disabled={!online || undoMemoryMutation.isPending}
                              onClick={() => void handleUndoMemory(entry.id)}
                            >
                              Undo revision
                            </Button>
                          </PermissionGate>
                        </div>
                        <div className="grid grid-cols-1 gap-2 md:grid-cols-2 font-mono text-xs">
                          <div
                            className="border p-2"
                            style={{
                              borderColor: 'var(--hugo-fill-border)',
                              backgroundColor: 'var(--hugo-fill-subtle)',
                              borderRadius: 'var(--hugo-radius-sm)',
                            }}
                          >
                            <div
                              className="mb-1 font-semibold"
                              style={{ color: 'var(--hugo-status-error)' }}
                            >
                              Before
                            </div>
                            <pre className="m-0 whitespace-pre-wrap break-words">
                              {entry.before ?? '(file created)'}
                            </pre>
                          </div>
                          <div
                            className="border p-2"
                            style={{
                              borderColor: 'var(--hugo-fill-border)',
                              backgroundColor: 'var(--hugo-fill-subtle)',
                              borderRadius: 'var(--hugo-radius-sm)',
                            }}
                          >
                            <div
                              className="mb-1 font-semibold"
                              style={{ color: 'var(--hugo-status-ok)' }}
                            >
                              After
                            </div>
                            <pre className="m-0 whitespace-pre-wrap break-words">
                              {entry.after ?? '(removed)'}
                            </pre>
                          </div>
                        </div>
                      </div>
                    ))}
                  </div>
                )}

                {selectedKnowledgeId && (knowledgeRevisionsQuery.data?.length ?? 0) > 0 && (
                  <div
                    className="space-y-2 border-t pt-3"
                    style={{ borderColor: 'var(--hugo-fill-border)' }}
                    data-testid="knowledge-revisions-list"
                  >
                    <div className="text-sm font-medium">Selected knowledge entry revisions</div>
                    {(knowledgeRevisionsQuery.data ?? []).map((rev) => (
                      <div
                        key={rev.id}
                        data-testid="knowledge-revision-row"
                        className="flex flex-wrap items-center justify-between gap-2 border p-2.5 text-xs"
                        style={{
                          borderColor: 'var(--hugo-fill-border)',
                          borderRadius: 'var(--hugo-radius-sm)',
                        }}
                      >
                        <div>
                          <div className="font-mono font-medium">
                            rev {rev.rev} · {rev.actor}
                            {rev.run_id ? (
                              <>
                                {' '}
                                · run <EntityLabel id={rev.run_id} />
                              </>
                            ) : null}
                          </div>
                          <div style={{ color: 'var(--hugo-ink-secondary)' }}>
                            {rev.summary} ({rev.created_at})
                          </div>
                        </div>
                        {canEditActiveLayer && (
                          <Button
                            variant="outline"
                            size="sm"
                            data-testid="knowledge-revision-undo"
                            disabled={!online || undoKnowledgeMutation.isPending}
                            onClick={() => void handleUndoKnowledge(rev.entry_id, rev.id)}
                          >
                            Undo to prior
                          </Button>
                        )}
                      </div>
                    ))}
                  </div>
                )}
              </CardContent>
            </Card>
          )}
        </div>
      </ScreenState>
    </section>
  );
}

export default MemoryRoute;
