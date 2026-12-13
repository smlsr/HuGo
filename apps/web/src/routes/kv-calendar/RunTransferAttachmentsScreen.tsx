import { useState } from 'react';
import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query';
import type { components } from '@hugo/api-client-ts';
import {
  Button,
  Card,
  CardContent,
  CardDescription,
  CardHeader,
  CardTitle,
  DialogClose,
  DialogContent,
  DialogRoot,
  Input,
  ScreenState,
  StatusPill,
  type ScreenLifecycleState,
} from '../../components/ui';
import { createIdempotencyKey, useApiClient } from '../../app/api';
import { useOnlineStatus, usePermissions } from '../../app/auth';

type RunTransfer = components['schemas']['RunTransfer'];
type RunTransferStatus = components['schemas']['RunTransferStatus'];
type RunTransferMode = components['schemas']['RunTransferMode'];
type RunTransferPlacement = components['schemas']['RunTransferPlacement'];
type Attachment = components['schemas']['Attachment'];
type RoutineRunOutput = components['schemas']['RoutineRunOutput'];
type ReplySentinel = components['schemas']['ReplySentinel'];

function transferStatusLabel(status: RunTransferStatus): string {
  switch (status) {
    case 'requested':
      return 'Requested';
    case 'parked':
      return 'Parked';
    case 'granted':
      return 'Granted';
    case 'resumed':
      return 'Completed';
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

function transferStatusTone(status: RunTransferStatus): 'ok' | 'warn' | 'error' | 'info' | 'idle' {
  switch (status) {
    case 'requested':
    case 'parked':
    case 'granted':
      return 'info';
    case 'resumed':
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

function sentinelLabel(sentinel: ReplySentinel): string {
  switch (sentinel) {
    case 'none':
      return 'Normal output';
    case 'silent':
      return 'Silent (no delivery)';
    case 'needs_input':
      return 'Needs input';
    case 'failure':
      return 'Failure';
    default: {
      const _exhaustive: never = sentinel;
      return _exhaustive;
    }
  }
}

function problemMessage(error: unknown, fallback: string): string {
  if (error && typeof error === 'object') {
    const rec = error as Record<string, unknown>;
    if (typeof rec.detail === 'string' && rec.detail.trim() !== '') return rec.detail;
    if (typeof rec.title === 'string' && rec.title.trim() !== '') return rec.title;
  }
  return fallback;
}

export interface RunTransferAttachmentsScreenProps {
  runId?: string;
  botId?: string;
  routineId?: string;
  fireId?: string;
}

export function RunTransferAttachmentsScreen({
  runId = 'run_01',
  botId = 'atlas',
  routineId,
  fireId,
}: RunTransferAttachmentsScreenProps) {
  const api = useApiClient();
  const queryClient = useQueryClient();
  const online = useOnlineStatus();
  const { permissionsLoaded, hasPermission } = usePermissions();

  const canReadRun = hasPermission('run', 'read');
  const canWriteRun = hasPermission('run', 'write');
  const canTransfer = hasPermission('run', 'transfer');
  const canReadAttachment = hasPermission('attachment', 'read');
  const canWriteAttachment = hasPermission('attachment', 'write');

  const [transferDialogOpen, setTransferDialogOpen] = useState<boolean>(false);
  const [targetPlacement, setTargetPlacement] = useState<RunTransferPlacement>('companion');
  const [targetDeviceId, setTargetDeviceId] = useState<string>('dev_macbook');
  const [transferMode, setTransferMode] = useState<RunTransferMode>('checkpoint');
  const [includeWorkspace, setIncludeWorkspace] = useState<boolean>(true);
  const [includeKv, setIncludeKv] = useState<boolean>(true);

  const [taskNameInput, setTaskNameInput] = useState<string>('');
  const [newAttachmentFilename, setNewAttachmentFilename] = useState<string>('report.csv');
  const [deleteAttachmentTarget, setDeleteAttachmentTarget] = useState<Attachment | null>(null);

  const [routineIdInput, setRoutineIdInput] = useState<string>(routineId ?? 'rt_01');
  const [fireIdInput, setFireIdInput] = useState<string>(fireId ?? 'fire_01');
  const [showRoutineOutput, setShowRoutineOutput] = useState<boolean>(Boolean(routineId && fireId));
  const [standingFilename, setStandingFilename] = useState<string>('standing-input.pdf');

  const [statusBanner, setStatusBanner] = useState<string | null>(null);
  const [errorBanner, setErrorBanner] = useState<string | null>(null);

  const transfersQuery = useQuery<RunTransfer[]>({
    queryKey: ['run-transfers', runId],
    enabled: canReadRun,
    queryFn: async ({ signal }) => {
      const { data, error, response } = await api.GET('/api/v1/runs/{runId}/transfers', {
        params: { path: { runId } },
        signal,
      });
      if (!response.ok || !data) {
        throw new Error(problemMessage(error, `Failed to load transfers (HTTP ${response.status}).`));
      }
      return data.items;
    },
  });

  const attachmentsQuery = useQuery<Attachment[]>({
    queryKey: ['run-attachments', runId],
    enabled: canReadAttachment,
    queryFn: async ({ signal }) => {
      const { data, error, response } = await api.GET('/api/v1/runs/{runId}/attachments', {
        params: { path: { runId } },
        signal,
      });
      if (!response.ok || !data) {
        throw new Error(problemMessage(error, `Failed to load attachments (HTTP ${response.status}).`));
      }
      return data.items;
    },
  });

  const routineOutputQuery = useQuery<RoutineRunOutput>({
    queryKey: ['routine-run-output', routineIdInput, fireIdInput],
    enabled: showRoutineOutput && Boolean(routineIdInput.trim() && fireIdInput.trim()),
    queryFn: async ({ signal }) => {
      const { data, error, response } = await api.GET(
        '/api/v1/routines/{routineId}/runs/{fireId}/output',
        {
          params: { path: { routineId: routineIdInput.trim(), fireId: fireIdInput.trim() } },
          signal,
        },
      );
      if (!response.ok || !data) {
        throw new Error(
          problemMessage(error, `Failed to load routine output (HTTP ${response.status}).`),
        );
      }
      return data;
    },
  });

  const createTransferMutation = useMutation({
    mutationFn: async () => {
      setErrorBanner(null);
      const { data, error, response } = await api.POST('/api/v1/runs/{runId}/transfers', {
        params: {
          path: { runId },
          header: { 'Idempotency-Key': createIdempotencyKey('run-transfer') },
        },
        body: {
          target_placement: targetPlacement,
          target_device_id: targetPlacement === 'companion' ? targetDeviceId.trim() || undefined : undefined,
          mode: transferMode,
          include_workspace: includeWorkspace,
          include_kv: includeKv,
        },
      });
      if (!response.ok || !data) {
        throw new Error(problemMessage(error, `Failed to start transfer (HTTP ${response.status}).`));
      }
      return data;
    },
    onSuccess: async (transfer) => {
      setTransferDialogOpen(false);
      setStatusBanner(
        `Transfer ${transfer.id}: ${transferStatusLabel(transfer.status)}${
          transfer.prompt_pack_sha ? ` (pack ${transfer.prompt_pack_sha.slice(0, 10)})` : ''
        }.`,
      );
      await queryClient.invalidateQueries({ queryKey: ['run-transfers', runId] });
    },
    onError: (err) => setErrorBanner(err instanceof Error ? err.message : 'Transfer failed.'),
  });

  const cancelTransferMutation = useMutation({
    mutationFn: async (transferId: string) => {
      setErrorBanner(null);
      const { data, error, response } = await api.POST('/api/v1/transfers/{transferId}/cancel', {
        params: {
          path: { transferId },
          header: { 'Idempotency-Key': createIdempotencyKey('transfer-cancel') },
        },
      });
      if (!response.ok || !data) {
        throw new Error(problemMessage(error, `Cancel transfer failed (HTTP ${response.status}).`));
      }
      return data;
    },
    onSuccess: async (res) => {
      setStatusBanner(`Transfer ${res.id} cancelled.`);
      await queryClient.invalidateQueries({ queryKey: ['run-transfers', runId] });
    },
    onError: (err) => setErrorBanner(err instanceof Error ? err.message : 'Cancel failed.'),
  });

  const transferAllMutation = useMutation({
    mutationFn: async () => {
      setErrorBanner(null);
      const { data, error, response } = await api.POST('/api/v1/bots/{botId}/transfers', {
        params: {
          path: { botId },
          header: { 'Idempotency-Key': createIdempotencyKey('bot-transfer-all') },
        },
        body: {
          target_placement: targetPlacement,
          target_device_id: targetPlacement === 'companion' ? targetDeviceId.trim() || undefined : undefined,
          mode: transferMode,
        },
      });
      if (!response.ok || !data) {
        throw new Error(problemMessage(error, `Batch transfer failed (HTTP ${response.status}).`));
      }
      return data;
    },
    onSuccess: async (batch) => {
      setStatusBanner(`Started batch transfer ${batch.batch_id} (${batch.items.length} runs).`);
      await queryClient.invalidateQueries({ queryKey: ['run-transfers', runId] });
    },
    onError: (err) => setErrorBanner(err instanceof Error ? err.message : 'Batch transfer failed.'),
  });

  const addAttachmentMutation = useMutation({
    mutationFn: async () => {
      setErrorBanner(null);
      const filename = newAttachmentFilename.trim() || 'input.txt';
      const { data, error, response } = await api.POST('/api/v1/runs/{runId}/attachments', {
        params: {
          path: { runId },
          header: { 'Idempotency-Key': createIdempotencyKey('run-attach') },
        },
        body: {
          sha256: 'a'.repeat(64),
          filename,
          mime_type: 'text/plain',
          size_bytes: 256,
          role: 'input',
        },
      });
      if (!response.ok || !data) {
        throw new Error(problemMessage(error, `Add attachment failed (HTTP ${response.status}).`));
      }
      return data;
    },
    onSuccess: async (att) => {
      setStatusBanner(`Added attachment ${att.filename}.`);
      await queryClient.invalidateQueries({ queryKey: ['run-attachments', runId] });
    },
    onError: (err) => setErrorBanner(err instanceof Error ? err.message : 'Attach failed.'),
  });

  const downloadAttachmentMutation = useMutation({
    mutationFn: async (attachmentId: string) => {
      setErrorBanner(null);
      const { error, response } = await api.GET('/api/v1/attachments/{attachmentId}/content', {
        params: { path: { attachmentId } },
      });
      if (!response.ok) {
        throw new Error(problemMessage(error, `Download failed (HTTP ${response.status}).`));
      }
      return attachmentId;
    },
    onSuccess: (id) => setStatusBanner(`Downloaded attachment ${id}.`),
    onError: (err) => setErrorBanner(err instanceof Error ? err.message : 'Download failed.'),
  });

  const deleteAttachmentMutation = useMutation({
    mutationFn: async (att: Attachment) => {
      setErrorBanner(null);
      const { error, response } = await api.DELETE('/api/v1/attachments/{attachmentId}', {
        params: {
          path: { attachmentId: att.id },
          header: { 'Idempotency-Key': createIdempotencyKey('att-del') },
        },
      });
      if (!response.ok) {
        throw new Error(problemMessage(error, `Delete attachment failed (HTTP ${response.status}).`));
      }
    },
    onSuccess: async () => {
      setDeleteAttachmentTarget(null);
      setStatusBanner('Deleted attachment.');
      await queryClient.invalidateQueries({ queryKey: ['run-attachments', runId] });
    },
    onError: (err) => setErrorBanner(err instanceof Error ? err.message : 'Delete failed.'),
  });

  const saveRoutineAttachmentsMutation = useMutation({
    mutationFn: async () => {
      setErrorBanner(null);
      const { data, error, response } = await api.PUT('/api/v1/routines/{routineId}/attachments', {
        params: {
          path: { routineId: routineIdInput.trim() || 'rt_01' },
          header: { 'Idempotency-Key': createIdempotencyKey('rt-attach') },
        },
        body: {
          items: [
            {
              sha256: 'b'.repeat(64),
              filename: standingFilename.trim() || 'standing.pdf',
              mime_type: 'application/pdf',
              size_bytes: 1024,
              role: 'input',
            },
          ],
        },
      });
      if (!response.ok || !data) {
        throw new Error(
          problemMessage(error, `Failed to save routine attachments (HTTP ${response.status}).`),
        );
      }
      return data;
    },
    onSuccess: (res) => {
      setStatusBanner(`Saved ${res.items.length} standing routine attachment(s).`);
    },
    onError: (err) => setErrorBanner(err instanceof Error ? err.message : 'Save failed.'),
  });

  const taskNameMutation = useMutation({
    mutationFn: async () => {
      setErrorBanner(null);
      const { data, error, response } = await api.PUT('/api/v1/runs/{runId}/task-name', {
        params: {
          path: { runId },
          header: { 'Idempotency-Key': createIdempotencyKey('task-name') },
        },
        body: {
          task_name: taskNameInput.trim(),
        },
      });
      if (!response.ok || !data) {
        throw new Error(problemMessage(error, `Failed to set task name (HTTP ${response.status}).`));
      }
      return data;
    },
    onSuccess: (task) => {
      setStatusBanner(`Named run task "${task.task_name ?? task.task_slug}" (${task.address}).`);
    },
    onError: (err) => setErrorBanner(err instanceof Error ? err.message : 'Task naming failed.'),
  });

  if (permissionsLoaded && !canReadRun && !canReadAttachment) {
    return (
      <section data-testid="screen-run-transfer" className="space-y-4">
        <div data-testid="shell-forbidden">
          <ScreenState
            state="error"
            errorMessage="You do not have permission to view run transfers or attachments."
          />
        </div>
      </section>
    );
  }

  const transfers = transfersQuery.data ?? [];
  const attachments = attachmentsQuery.data ?? [];

  let lifecycle: ScreenLifecycleState = 'ready';
  if (!online && transfers.length === 0 && attachments.length === 0 && !routineOutputQuery.data) {
    lifecycle = 'offline';
  } else if (
    !permissionsLoaded ||
    (canReadRun && transfersQuery.isPending && canReadAttachment && attachmentsQuery.isPending)
  ) {
    lifecycle = 'loading';
  } else if (canReadRun && transfersQuery.isError && (!canReadAttachment || attachmentsQuery.isError)) {
    lifecycle = !online ? 'offline' : 'error';
  }

  return (
    <section data-testid="screen-run-transfer" className="space-y-4">
      <header className="flex flex-wrap items-start justify-between gap-3">
        <div>
          <h1 className="m-0 text-xl font-semibold">Run Transfer, Attachments &amp; Routine Output</h1>
          <p className="mt-1 text-sm" style={{ color: 'var(--hugo-ink-secondary)' }}>
            Run <code className="font-mono">{runId}</code> — transfer between host and companion, manage attachments, and inspect routine outputs.
          </p>
        </div>
        <div className="flex flex-wrap items-center gap-2">
          <StatusPill tone={online ? 'ok' : 'warn'} label={online ? 'Ready' : 'Offline'} />
          {canTransfer && (
            <>
              <Button
                data-testid="run-transfer-open"
                variant="primary"
                size="sm"
                onClick={() => setTransferDialogOpen(true)}
              >
                Transfer run
              </Button>
              <Button
                data-testid="bot-transfer-all"
                variant="outline"
                size="sm"
                disabled={transferAllMutation.isPending}
                onClick={() => transferAllMutation.mutate()}
              >
                Transfer all tasks
              </Button>
            </>
          )}
        </div>
      </header>

      {statusBanner && (
        <div role="status" data-testid="run-transfer-status-banner" className="border px-3 py-2 text-sm">
          {statusBanner}
        </div>
      )}
      {errorBanner && (
        <div role="alert" className="border px-3 py-2 text-sm" style={{ color: 'var(--hugo-status-error)' }}>
          {errorBanner}
        </div>
      )}

      <ScreenState
        state={lifecycle}
        errorMessage="Unable to load run transfer or attachments."
        onRetry={() => {
          void transfersQuery.refetch();
          void attachmentsQuery.refetch();
          if (showRoutineOutput) void routineOutputQuery.refetch();
        }}
      >
        <div className="grid grid-cols-1 gap-4 lg:grid-cols-2">
          {/* Transfers & Task Name */}
          <Card>
            <CardHeader>
              <CardTitle>Run Transfers &amp; Task Identity</CardTitle>
              <CardDescription>
                Move between host and companion preserving fences, prompt pack SHA, and attachments.
              </CardDescription>
            </CardHeader>
            <CardContent className="space-y-4">
              {canWriteRun && (
                <div className="flex flex-wrap items-center gap-2">
                  <Input
                    aria-label="Task name"
                    placeholder="Name this run's task (e.g. Weekly Report)"
                    value={taskNameInput}
                    onChange={(e) => setTaskNameInput(e.target.value)}
                    className="flex-1"
                  />
                  <Button
                    data-testid="run-task-name"
                    variant="outline"
                    size="sm"
                    disabled={!taskNameInput.trim() || taskNameMutation.isPending}
                    onClick={() => taskNameMutation.mutate()}
                  >
                    Set task name
                  </Button>
                </div>
              )}

              {transfers.length === 0 ? (
                <ScreenState
                  state="empty"
                  emptyTitle="No transfers yet"
                  emptyDescription="Transfer this run to a companion device or back to the host."
                />
              ) : (
                <ul className="m-0 list-none space-y-2 p-0" data-testid="run-transfers-list">
                  {transfers.map((tr) => (
                    <li
                      key={tr.id}
                      className="space-y-1.5 border p-3 text-sm"
                      style={{
                        borderColor: 'var(--hugo-fill-border)',
                        borderRadius: 'var(--hugo-radius-md)',
                      }}
                    >
                      <div className="flex flex-wrap items-center justify-between gap-2">
                        <span className="font-mono text-xs">{tr.id}</span>
                        <div className="flex items-center gap-1.5">
                          <StatusPill tone="idle" label={tr.mode} />
                          <StatusPill
                            data-testid="run-transfer-state"
                            tone={transferStatusTone(tr.status)}
                            label={transferStatusLabel(tr.status)}
                          />
                        </div>
                      </div>
                      <div className="text-xs" style={{ color: 'var(--hugo-ink-secondary)' }}>
                        {tr.source_device_id ?? 'host'} → {tr.target_device_id ?? 'host'}
                        {tr.from_fence !== undefined && tr.to_fence !== undefined
                          ? ` · fence ${tr.from_fence} → ${tr.to_fence}`
                          : ''}
                        {tr.prompt_pack_sha ? ` · pack ${tr.prompt_pack_sha.slice(0, 10)}` : ''}
                      </div>
                      {canTransfer && (tr.status === 'requested' || tr.status === 'parked') && (
                        <Button
                          data-testid="run-transfer-cancel"
                          variant="danger"
                          size="sm"
                          disabled={cancelTransferMutation.isPending}
                          onClick={() => cancelTransferMutation.mutate(tr.id)}
                        >
                          Cancel transfer
                        </Button>
                      )}
                    </li>
                  ))}
                </ul>
              )}
            </CardContent>
          </Card>

          {/* Attachments */}
          <Card>
            <CardHeader>
              <CardTitle>Run Attachments ({attachments.length})</CardTitle>
              <CardDescription>Content-addressed input and output files for this run</CardDescription>
            </CardHeader>
            <CardContent className="space-y-3">
              {canWriteAttachment && (
                <div className="flex flex-wrap items-center gap-2">
                  <Input
                    aria-label="New attachment filename"
                    value={newAttachmentFilename}
                    onChange={(e) => setNewAttachmentFilename(e.target.value)}
                    className="flex-1"
                  />
                  <Button
                    data-testid="run-attachment-add"
                    variant="primary"
                    size="sm"
                    disabled={addAttachmentMutation.isPending}
                    onClick={() => addAttachmentMutation.mutate()}
                  >
                    Add attachment
                  </Button>
                </div>
              )}

              {attachments.length === 0 ? (
                <ScreenState
                  state="empty"
                  emptyTitle="No attachments on this run"
                  emptyDescription="Add an input file or run a tool that emits outputs."
                />
              ) : (
                <ul className="m-0 list-none space-y-2 p-0">
                  {attachments.map((att) => (
                    <li
                      key={att.id}
                      className="flex flex-wrap items-center justify-between gap-2 border p-2.5 text-sm"
                      style={{
                        borderColor: 'var(--hugo-fill-border)',
                        borderRadius: 'var(--hugo-radius-sm)',
                      }}
                    >
                      <div>
                        <div className="font-medium">{att.filename}</div>
                        <div className="flex flex-wrap items-center gap-1.5 text-xs">
                          <StatusPill tone="info" label={att.role} />
                          <StatusPill
                            tone={att.tainted ? 'warn' : 'ok'}
                            label={att.tainted ? 'Untrusted' : 'Trusted'}
                          />
                          <span style={{ color: 'var(--hugo-ink-muted)' }}>
                            {att.size_bytes} B
                          </span>
                        </div>
                      </div>
                      <div className="flex items-center gap-1.5">
                        <Button
                          data-testid="run-attachment-open"
                          variant="outline"
                          size="sm"
                          onClick={() => downloadAttachmentMutation.mutate(att.id)}
                        >
                          Download
                        </Button>
                        {canWriteAttachment && (
                          <Button
                            data-testid="run-attachment-delete"
                            variant="danger"
                            size="sm"
                            onClick={() => setDeleteAttachmentTarget(att)}
                          >
                            Delete
                          </Button>
                        )}
                      </div>
                    </li>
                  ))}
                </ul>
              )}
            </CardContent>
          </Card>

          {/* Routine Run Output & Standing Attachments */}
          <Card className="lg:col-span-2">
            <CardHeader>
              <div className="flex flex-wrap items-center justify-between gap-2">
                <div>
                  <CardTitle>Routine Run Output &amp; Standing Attachments</CardTitle>
                  <CardDescription>
                    Inspect sentinel, summary, delivery targets, and output files for a routine fire.
                  </CardDescription>
                </div>
                <div className="flex flex-wrap items-center gap-2">
                  <Input
                    aria-label="Routine ID"
                    value={routineIdInput}
                    onChange={(e) => setRoutineIdInput(e.target.value)}
                    className="w-32"
                  />
                  <Input
                    aria-label="Fire ID"
                    value={fireIdInput}
                    onChange={(e) => setFireIdInput(e.target.value)}
                    className="w-32"
                  />
                  <Button
                    data-testid="routine-output-open"
                    variant="primary"
                    size="sm"
                    onClick={() => {
                      setShowRoutineOutput(true);
                      void routineOutputQuery.refetch();
                    }}
                  >
                    Open routine output
                  </Button>
                </div>
              </div>
            </CardHeader>
            <CardContent className="space-y-4">
              {showRoutineOutput && routineOutputQuery.data && (
                <div
                  data-testid="routine-output-detail"
                  className="space-y-3 border p-3"
                  style={{
                    borderColor: 'var(--hugo-fill-border)',
                    borderRadius: 'var(--hugo-radius-md)',
                  }}
                >
                  <div className="flex flex-wrap items-center gap-2">
                    <StatusPill
                      tone={routineOutputQuery.data.sentinel === 'failure' ? 'error' : 'info'}
                      label={sentinelLabel(routineOutputQuery.data.sentinel)}
                    />
                    {routineOutputQuery.data.delivered_to &&
                      routineOutputQuery.data.delivered_to.length > 0 && (
                        <StatusPill
                          tone="ok"
                          label={`Delivered to: ${routineOutputQuery.data.delivered_to
                            .map((t) => (t.id ? `${t.kind}:${t.id}` : t.kind))
                            .join(', ')}`}
                        />
                      )}
                  </div>
                  {routineOutputQuery.data.summary && (
                    <p className="m-0 text-sm">{routineOutputQuery.data.summary}</p>
                  )}
                  {routineOutputQuery.data.attachments &&
                    routineOutputQuery.data.attachments.length > 0 && (
                      <div className="space-y-1.5">
                        <div className="text-xs font-semibold">Output Attachments</div>
                        <div className="flex flex-wrap gap-2">
                          {routineOutputQuery.data.attachments.map((att) => (
                            <Button
                              key={att.id}
                              data-testid="run-attachment-open"
                              variant="outline"
                              size="sm"
                              onClick={() => downloadAttachmentMutation.mutate(att.id)}
                            >
                              Download {att.filename}
                            </Button>
                          ))}
                        </div>
                      </div>
                    )}
                </div>
              )}

              {canWriteAttachment && (
                <div className="flex flex-wrap items-center gap-2 border-t pt-3">
                  <Input
                    aria-label="Standing attachment filename"
                    value={standingFilename}
                    onChange={(e) => setStandingFilename(e.target.value)}
                    className="w-56"
                  />
                  <Button
                    data-testid="routine-attachments-save"
                    variant="outline"
                    size="sm"
                    disabled={saveRoutineAttachmentsMutation.isPending}
                    onClick={() => saveRoutineAttachmentsMutation.mutate()}
                  >
                    Save standing attachments
                  </Button>
                </div>
              )}
            </CardContent>
          </Card>
        </div>
      </ScreenState>

      {/* Transfer modal */}
      <DialogRoot open={transferDialogOpen} onOpenChange={setTransferDialogOpen}>
        <DialogContent
          title="Transfer Run"
          description="Choose target placement (host or companion) and transfer mode."
          data-testid="run-transfer-dialog"
        >
          <div className="space-y-3">
            <label className="block space-y-1 text-xs">
              <span>Target placement</span>
              <select
                aria-label="Target placement"
                value={targetPlacement}
                onChange={(e) => setTargetPlacement(e.target.value as RunTransferPlacement)}
                className="w-full border px-2 py-1.5 text-sm"
              >
                <option value="companion">Companion device</option>
                <option value="host">Host server</option>
              </select>
            </label>
            {targetPlacement === 'companion' && (
              <Input
                aria-label="Target device ID"
                placeholder="Target device ID"
                value={targetDeviceId}
                onChange={(e) => setTargetDeviceId(e.target.value)}
              />
            )}
            <label className="block space-y-1 text-xs">
              <span>Mode</span>
              <select
                aria-label="Transfer mode"
                value={transferMode}
                onChange={(e) => setTransferMode(e.target.value as RunTransferMode)}
                className="w-full border px-2 py-1.5 text-sm"
              >
                <option value="checkpoint">Checkpoint</option>
                <option value="live">Live</option>
              </select>
            </label>
            <div className="flex items-center gap-4 text-xs">
              <label className="flex items-center gap-1.5">
                <input
                  type="checkbox"
                  checked={includeWorkspace}
                  onChange={(e) => setIncludeWorkspace(e.target.checked)}
                />
                Include workspace
              </label>
              <label className="flex items-center gap-1.5">
                <input
                  type="checkbox"
                  checked={includeKv}
                  onChange={(e) => setIncludeKv(e.target.checked)}
                />
                Include KV snapshot
              </label>
            </div>
            <div className="flex justify-end gap-2">
              <DialogClose
                render={
                  <Button variant="outline" size="sm">
                    Cancel
                  </Button>
                }
              />
              <Button
                data-testid="run-transfer-confirm"
                variant="primary"
                size="sm"
                disabled={createTransferMutation.isPending}
                onClick={() => createTransferMutation.mutate()}
              >
                Confirm transfer
              </Button>
            </div>
          </div>
        </DialogContent>
      </DialogRoot>

      {/* Delete attachment confirm */}
      <DialogRoot
        open={deleteAttachmentTarget !== null}
        onOpenChange={(open) => !open && setDeleteAttachmentTarget(null)}
      >
        <DialogContent
          title="Delete attachment?"
          description={
            deleteAttachmentTarget ? `Remove "${deleteAttachmentTarget.filename}"?` : undefined
          }
          data-testid="run-attachment-delete-dialog"
        >
          <div className="flex justify-end gap-2">
            <DialogClose
              render={
                <Button variant="outline" size="sm">
                  Cancel
                </Button>
              }
            />
            <Button
              data-testid="run-attachment-delete-confirm"
              variant="danger"
              size="sm"
              disabled={deleteAttachmentMutation.isPending}
              onClick={() => {
                if (deleteAttachmentTarget) deleteAttachmentMutation.mutate(deleteAttachmentTarget);
              }}
            >
              Confirm delete
            </Button>
          </div>
        </DialogContent>
      </DialogRoot>
    </section>
  );
}
