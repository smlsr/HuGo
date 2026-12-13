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

type Assignment = components['schemas']['Assignment'];
type AssignmentListResponse = components['schemas']['AssignmentListResponse'];
type AssignmentStatus = Assignment['status'];
type AssignmentMode = Assignment['mode'];

type StatusFilter = 'all' | AssignmentStatus;

const ASSIGNMENTS_QUERY_KEY = ['assignments', 'list'] as const;

const STATUS_OPTIONS: readonly StatusFilter[] = [
  'all',
  'open',
  'working',
  'waiting',
  'done',
  'failed',
  'cancelled',
] as const;

const BOARD_STATUSES: readonly AssignmentStatus[] = [
  'open',
  'working',
  'waiting',
  'done',
  'failed',
  'cancelled',
] as const;

function assignmentStatusTone(status: AssignmentStatus): StatusTone {
  switch (status) {
    case 'open':
      return 'info';
    case 'working':
      return 'info';
    case 'waiting':
      return 'warn';
    case 'done':
      return 'ok';
    case 'failed':
      return 'error';
    case 'cancelled':
      return 'idle';
    default: {
      const _exhaustive: never = status;
      return _exhaustive;
    }
  }
}

function assignmentStatusLabel(status: AssignmentStatus): string {
  switch (status) {
    case 'open':
      return 'Open';
    case 'working':
      return 'Working';
    case 'waiting':
      return 'Waiting';
    case 'done':
      return 'Done';
    case 'failed':
      return 'Failed';
    case 'cancelled':
      return 'Cancelled';
    default: {
      const _exhaustive: never = status;
      return _exhaustive;
    }
  }
}

function assignmentModeLabel(mode: AssignmentMode): string {
  switch (mode) {
    case 'work':
      return 'Work';
    case 'consult':
      return 'Consult';
    case 'notify':
      return 'Notify';
    default: {
      const _exhaustive: never = mode;
      return _exhaustive;
    }
  }
}

function isCancellable(status: AssignmentStatus): boolean {
  return status === 'open' || status === 'working' || status === 'waiting';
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

export function AssignmentsPage() {
  const api = useApiClient();
  const perms = usePermissions();
  const online = useOnlineStatus();
  const queryClient = useQueryClient();

  const permissionsLoaded = perms.permissionsLoaded;
  const canRead = permissionsLoaded && perms.hasPermission('assignment', 'read');
  const canWrite = permissionsLoaded && perms.hasPermission('assignment', 'write');

  const [statusFilter, setStatusFilter] = useState<StatusFilter>('all');
  const [selectedId, setSelectedId] = useState<string | null>(null);
  const [cancelReason, setCancelReason] = useState('');
  const [pendingCancelId, setPendingCancelId] = useState<string | null>(null);
  const [banner, setBanner] = useState<{ tone: StatusTone; text: string } | null>(null);

  const listQuery = useQuery({
    queryKey: [...ASSIGNMENTS_QUERY_KEY, statusFilter],
    enabled: canRead && online,
    queryFn: async (): Promise<AssignmentListResponse> => {
      const { data, error, response } = await api.GET('/api/v1/assignments', {
        params: {
          query: {
            include_closed: true,
            ...(statusFilter === 'all' ? {} : { status: statusFilter }),
          },
        },
      });
      if (error || !response.ok || !data) {
        throw new Error(extractProblemMessage(error, 'Failed to load assignments.'));
      }
      return data;
    },
  });

  const detailQuery = useQuery({
    queryKey: ['assignments', 'detail', selectedId],
    enabled: canRead && online && selectedId !== null,
    queryFn: async (): Promise<Assignment> => {
      const { data, error, response } = await api.GET('/api/v1/assignments/{id}', {
        params: { path: { id: selectedId! } },
      });
      if (error || !response.ok || !data) {
        throw new Error(extractProblemMessage(error, 'Failed to load assignment details.'));
      }
      return data;
    },
  });

  const items = useMemo(() => (canRead ? (listQuery.data?.items ?? []) : []), [canRead, listQuery.data?.items]);
  const selectedFromList = useMemo(
    () => items.find((item) => item.id === selectedId) ?? null,
    [items, selectedId],
  );
  const activeAssignment = detailQuery.data ?? selectedFromList;
  const activeRootId = activeAssignment?.root_id ?? null;

  const treeQuery = useQuery({
    queryKey: ['assignments', 'tree', activeRootId],
    enabled: canRead && online && activeRootId !== null,
    queryFn: async (): Promise<Assignment[]> => {
      const collected: Assignment[] = [];
      const seen = new Set<string>();
      let cursor: string | undefined;
      const maxPages = 25;
      for (let page = 0; page < maxPages; page += 1) {
        const { data, error, response } = await api.GET('/api/v1/assignments', {
          params: {
            query: {
              root_id: activeRootId!,
              include_closed: true,
              limit: 200,
              ...(cursor ? { cursor } : {}),
            },
          },
        });
        if (error || !response.ok || !data) {
          throw new Error(extractProblemMessage(error, 'Failed to load delegation tree.'));
        }
        for (const entry of data.items ?? []) {
          if (!seen.has(entry.id)) {
            seen.add(entry.id);
            collected.push(entry);
          }
        }
        if (!data.next_cursor || data.next_cursor === cursor) {
          break;
        }
        cursor = data.next_cursor;
      }
      return collected;
    },
  });

  const cancelMutation = useMutation({
    mutationFn: async (input: { id: string; reason?: string }): Promise<Assignment> => {
      const { data, error, response } = await api.POST('/api/v1/assignments/{id}/cancel', {
        params: {
          path: { id: input.id },
          header: { 'Idempotency-Key': createIdempotencyKey('assignment-cancel') },
        },
        body: input.reason?.trim() ? { reason: input.reason.trim() } : {},
      });
      if (error || !response.ok || !data) {
        throw new Error(extractProblemMessage(error, 'Unable to cancel assignment.'));
      }
      return data;
    },
    onSuccess: (updated) => {
      setPendingCancelId(null);
      setCancelReason('');
      setBanner({
        tone: 'ok',
        text: `Assignment ${updated.id} cancelled.`,
      });
      void queryClient.invalidateQueries({ queryKey: ASSIGNMENTS_QUERY_KEY });
      void queryClient.invalidateQueries({ queryKey: ['assignments', 'detail', updated.id] });
      void queryClient.invalidateQueries({ queryKey: ['assignments', 'tree'] });
    },
    onError: (err) => {
      setBanner({
        tone: 'error',
        text: extractProblemMessage(err, 'Unable to cancel assignment.'),
      });
    },
  });

  const visibleItems = useMemo(() => {
    if (statusFilter === 'all') {
      return items;
    }
    return items.filter((item) => item.status === statusFilter);
  }, [items, statusFilter]);

  const delegationTree = useMemo(() => {
    if (!activeAssignment) {
      return [];
    }
    const source =
      treeQuery.data && treeQuery.data.length > 0
        ? treeQuery.data
        : items.filter((item) => item.root_id === activeAssignment.root_id);
    const byId = new Map<string, Assignment>();
    for (const node of source) {
      byId.set(node.id, node);
    }
    if (!byId.has(activeAssignment.id)) {
      byId.set(activeAssignment.id, activeAssignment);
    }
    return [...byId.values()].sort((a, b) => a.depth - b.depth || a.id.localeCompare(b.id));
  }, [activeAssignment, treeQuery.data, items]);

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
      <section data-testid="screen-assignments" className="space-y-4">
        <ScreenState state="loading" />
      </section>
    );
  }

  if (!canRead) {
    return (
      <section data-testid="screen-assignments" className="space-y-4">
        <div data-testid="shell-forbidden">
          <ScreenState
            state="error"
            errorMessage="You do not have permission to view A2A delegation assignments."
          />
        </div>
      </section>
    );
  }

  const errorMessage = extractProblemMessage(listQuery.error, 'Unable to load assignments.');

  return (
    <section data-testid="screen-assignments" className="space-y-4">
      <header className="flex flex-wrap items-start justify-between gap-3">
        <div>
          <h1 className="m-0 text-xl font-semibold">A2A Delegation Board</h1>
          <p className="m-0 mt-1 text-sm" style={{ color: 'var(--hugo-ink-secondary)' }}>
            Inspect agent-to-agent delegation trees, structured payloads, artifact handoffs, taint
            propagation, and authorization trail.
          </p>
        </div>
        <div className="flex flex-wrap items-center gap-2">
          <label className="inline-flex items-center gap-2 text-sm">
            <span style={{ color: 'var(--hugo-ink-secondary)' }}>Status</span>
            <select
              aria-label="Filter assignments by status"
              data-testid="assignment-filter-status"
              value={statusFilter}
              disabled={!canRead || !online}
              onChange={(event) => setStatusFilter(event.target.value as StatusFilter)}
              className="hugo-focus-ring border px-3.5 py-2 text-sm"
              style={{
                backgroundColor: 'var(--hugo-surface-panel)',
                borderColor: 'var(--hugo-fill-border-strong)',
                borderRadius: 'var(--hugo-radius-sm)',
                color: 'var(--hugo-ink-primary)',
              }}
            >
              {STATUS_OPTIONS.map((opt) => (
                <option key={opt} value={opt}>
                  {opt === 'all' ? 'All statuses' : assignmentStatusLabel(opt)}
                </option>
              ))}
            </select>
          </label>
        </div>
      </header>

      {banner && (
        <div
          role="status"
          data-testid="assignment-action-banner"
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

      <ScreenState
        state={lifecycle}
        emptyTitle="No assignments match this filter"
        emptyDescription="When bots delegate work, consultations, or notifications to each other, delegation trees appear here."
        errorMessage={errorMessage}
        onRetry={canRead ? () => void listQuery.refetch() : undefined}
        retryTestId="assignments-retry"
      >
        <div className="grid gap-4 lg:grid-cols-[minmax(0,2fr)_minmax(0,1.25fr)]">
          <div className="space-y-4">
            <div className="grid gap-3 md:grid-cols-3">
              {BOARD_STATUSES.map((colStatus) => {
                const colItems = visibleItems.filter((item) => item.status === colStatus);
                if (statusFilter !== 'all' && statusFilter !== colStatus) {
                  return null;
                }
                return (
                  <Card key={colStatus} data-testid={`assignment-column-${colStatus}`}>
                    <CardHeader className="flex flex-row items-center justify-between gap-2">
                      <CardTitle>{assignmentStatusLabel(colStatus)}</CardTitle>
                      <StatusPill
                        tone={assignmentStatusTone(colStatus)}
                        label={`${colItems.length} ${assignmentStatusLabel(colStatus)}`}
                      />
                    </CardHeader>
                    <CardContent className="space-y-2">
                      {colItems.length === 0 ? (
                        <p className="m-0 text-xs" style={{ color: 'var(--hugo-ink-muted)' }}>
                          No {colStatus} assignments.
                        </p>
                      ) : (
                        colItems.map((item) => {
                          const isSelected = activeAssignment?.id === item.id;
                          return (
                            <div
                              key={item.id}
                              className="space-y-2 border p-3"
                              style={{
                                borderColor: isSelected
                                  ? 'var(--hugo-status-info)'
                                  : 'var(--hugo-fill-border)',
                                borderRadius: 'var(--hugo-radius-sm)',
                                backgroundColor: 'var(--hugo-surface-panel)',
                              }}
                            >
                              <button
                                type="button"
                                data-testid="assignment-row"
                                data-assignment-id={item.id}
                                aria-pressed={isSelected}
                                onClick={() => setSelectedId(item.id)}
                                className="hugo-focus-ring block w-full cursor-pointer text-left"
                              >
                                <div className="flex flex-wrap items-center justify-between gap-1.5">
                                  <span className="text-sm font-semibold">{item.brief}</span>
                                  <StatusPill
                                    tone={assignmentStatusTone(item.status)}
                                    label={assignmentStatusLabel(item.status)}
                                  />
                                </div>
                                <div
                                  className="mt-1 flex flex-wrap gap-2 text-xs"
                                  style={{ color: 'var(--hugo-ink-secondary)' }}
                                >
                                  <span>
                                    <EntityLabel
                                      id={item.requester.bot_id ?? item.requester.id}
                                      fallbackLabel={
                                        item.requester.kind === 'bot' ? 'Requester bot' : 'Requester'
                                      }
                                      nested
                                    />{' '}
                                    →{' '}
                                    <EntityLabel
                                      id={item.assignee.bot_id ?? item.assignee.id}
                                      fallbackLabel={
                                        item.assignee.kind === 'bot' ? 'Assignee bot' : 'Assignee'
                                      }
                                      nested
                                    />
                                  </span>
                                  <span>Mode: {assignmentModeLabel(item.mode)}</span>
                                  <span>Depth: {item.depth}</span>
                                </div>
                                {item.tainted && (
                                  <div className="mt-1.5">
                                    <StatusPill tone="warn" label="Tainted input" />
                                  </div>
                                )}
                              </button>

                              {isCancellable(item.status) && (
                                <PermissionGate require={{ obj: 'assignment', act: 'write' }}>
                                  <div className="flex flex-wrap items-center gap-2 pt-1">
                                    {pendingCancelId === item.id ? (
                                      <div className="flex w-full flex-col gap-2">
                                        <Input
                                          aria-label={`Cancel reason for ${item.id}`}
                                          placeholder="Cancellation reason (optional)"
                                          value={cancelReason}
                                          onChange={(event) => setCancelReason(event.target.value)}
                                        />
                                        <div className="flex items-center gap-2">
                                          <Button
                                            size="sm"
                                            variant="danger"
                                            data-testid="assignment-cancel-confirm"
                                            disabled={cancelMutation.isPending}
                                            onClick={() =>
                                              cancelMutation.mutate({
                                                id: item.id,
                                                reason: cancelReason,
                                              })
                                            }
                                          >
                                            Confirm cancel
                                          </Button>
                                          <Button
                                            size="sm"
                                            variant="ghost"
                                            onClick={() => {
                                              setPendingCancelId(null);
                                              setCancelReason('');
                                            }}
                                          >
                                            Keep active
                                          </Button>
                                        </div>
                                      </div>
                                    ) : (
                                      <Button
                                        size="sm"
                                        variant="danger"
                                        data-testid="assignment-cancel"
                                        disabled={!canWrite || cancelMutation.isPending}
                                        onClick={() => {
                                          setSelectedId(item.id);
                                          setPendingCancelId(item.id);
                                        }}
                                      >
                                        Cancel assignment
                                      </Button>
                                    )}
                                  </div>
                                </PermissionGate>
                              )}
                            </div>
                          );
                        })
                      )}
                    </CardContent>
                  </Card>
                );
              })}
            </div>
          </div>

          <aside aria-label="Assignment detail drawer" data-testid="assignment-detail-drawer">
            <Card>
              <CardHeader>
                <CardTitle>Delegation Detail</CardTitle>
                <CardDescription>
                  {activeAssignment
                    ? `Assignment ${activeAssignment.id}`
                    : 'Select an assignment row to inspect its delegation tree, payload, artifacts, and audit trail.'}
                </CardDescription>
              </CardHeader>
              <CardContent className="space-y-4">
                {!activeAssignment ? (
                  <p className="m-0 text-sm" style={{ color: 'var(--hugo-ink-secondary)' }}>
                    No assignment selected.
                  </p>
                ) : (
                  <>
                    <div className="flex flex-wrap items-center gap-2">
                      <StatusPill
                        tone={assignmentStatusTone(activeAssignment.status)}
                        label={assignmentStatusLabel(activeAssignment.status)}
                      />
                      <StatusPill
                        tone="info"
                        label={`Mode: ${assignmentModeLabel(activeAssignment.mode)}`}
                      />
                      <StatusPill
                        tone={activeAssignment.tainted ? 'warn' : 'ok'}
                        label={activeAssignment.tainted ? 'Tainted' : 'Untainted'}
                      />
                    </div>

                    <div className="space-y-1 text-sm">
                      <div className="font-medium">{activeAssignment.brief}</div>
                      <div style={{ color: 'var(--hugo-ink-secondary)' }}>
                        Origin: {activeAssignment.origin} · Policy mode:{' '}
                        {activeAssignment.policy_mode ?? 'ask'} · Root: {activeAssignment.root_id}
                      </div>
                      {activeAssignment.delegated_by_user_id && (
                        <div style={{ color: 'var(--hugo-ink-secondary)' }}>
                          Delegated by:{' '}
                          <EntityLabel
                            id={activeAssignment.delegated_by_user_id}
                            fallbackLabel="Workspace user"
                          />
                        </div>
                      )}
                      {activeAssignment.routed_device_id && (
                        <div style={{ color: 'var(--hugo-ink-secondary)' }}>
                          Routed device:{' '}
                          <EntityLabel
                            id={activeAssignment.routed_device_id}
                            fallbackLabel="Routed device"
                          />
                        </div>
                      )}
                    </div>

                    <div>
                      <h2 className="m-0 mb-1.5 text-xs font-semibold uppercase tracking-wide">
                        Delegation Tree
                      </h2>
                      <ol
                        data-testid="assignment-delegation-tree"
                        className="m-0 list-none space-y-1 p-0 text-xs"
                      >
                        {delegationTree.map((node) => (
                          <li
                            key={node.id}
                            style={{ paddingLeft: `${node.depth * 12}px` }}
                            className="flex items-center gap-2"
                          >
                            <span className="font-mono">{node.id}</span>
                            <span>
                              ({node.requester.bot_id ?? node.requester.id} →{' '}
                              {node.assignee.bot_id ?? node.assignee.id})
                            </span>
                            <StatusPill
                              tone={assignmentStatusTone(node.status)}
                              label={assignmentStatusLabel(node.status)}
                            />
                          </li>
                        ))}
                      </ol>
                    </div>

                    <div>
                      <h2 className="m-0 mb-1.5 text-xs font-semibold uppercase tracking-wide">
                        Structured Payload
                      </h2>
                      <pre
                        data-testid="assignment-payload"
                        className="m-0 overflow-x-auto border p-2 text-xs"
                        style={{
                          borderColor: 'var(--hugo-fill-border)',
                          borderRadius: 'var(--hugo-radius-sm)',
                        }}
                      >
                        {JSON.stringify(activeAssignment.payload ?? {}, null, 2)}
                      </pre>
                    </div>

                    <div>
                      <h2 className="m-0 mb-1.5 text-xs font-semibold uppercase tracking-wide">
                        Artifact Handoffs
                      </h2>
                      <ul
                        data-testid="assignment-artifacts"
                        className="m-0 list-disc space-y-1 pl-4 text-xs"
                      >
                        {(activeAssignment.artifact_refs ?? []).length === 0 &&
                        (activeAssignment.result_artifacts ?? []).length === 0 ? (
                          <li style={{ color: 'var(--hugo-ink-muted)' }}>No artifacts attached.</li>
                        ) : (
                          <>
                            {(activeAssignment.artifact_refs ?? []).map((art) => (
                              <li key={`in-${art.blob_id}`}>
                                Input: {art.filename ?? art.blob_id} ({art.mime_type ?? 'binary'})
                              </li>
                            ))}
                            {(activeAssignment.result_artifacts ?? []).map((art) => (
                              <li key={`out-${art.blob_id}`}>
                                Result: {art.filename ?? art.blob_id} ({art.mime_type ?? 'binary'})
                              </li>
                            ))}
                          </>
                        )}
                      </ul>
                    </div>

                    <div>
                      <h2 className="m-0 mb-1.5 text-xs font-semibold uppercase tracking-wide">
                        Authorization &amp; Audit Trail
                      </h2>
                      <dl
                        data-testid="assignment-audit-trail"
                        className="m-0 grid grid-cols-2 gap-1 text-xs"
                      >
                        <dt style={{ color: 'var(--hugo-ink-muted)' }}>Requester</dt>
                        <dd className="m-0">
                          {activeAssignment.requester.kind}:{activeAssignment.requester.id}
                        </dd>
                        <dt style={{ color: 'var(--hugo-ink-muted)' }}>Assignee</dt>
                        <dd className="m-0">
                          {activeAssignment.assignee.kind}:{activeAssignment.assignee.id}
                        </dd>
                        <dt style={{ color: 'var(--hugo-ink-muted)' }}>Approval mode</dt>
                        <dd className="m-0">
                          {activeAssignment.policy_mode ??
                            activeAssignment.requester.approval_mode ??
                            'ask'}
                        </dd>
                        <dt style={{ color: 'var(--hugo-ink-muted)' }}>Root run</dt>
                        <dd className="m-0 font-mono">
                          {activeAssignment.root_run_id ?? activeAssignment.requester.run_id ?? '—'}
                        </dd>
                      </dl>
                    </div>
                  </>
                )}
              </CardContent>
            </Card>
          </aside>
        </div>
      </ScreenState>
    </section>
  );
}
