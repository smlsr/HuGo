import { useRef, useState } from 'react';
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
  EntityLabel,
  Input,
  ScreenState,
  StatusPill,
} from '../../components/ui';
import { createIdempotencyKey, useApiClient } from '../../app/api';
import { useOnlineStatus, usePermissions } from '../../app/auth';
import { downloadAttachmentBlob, uploadBlob } from '../../lib/blobs';
import { isFireId, isUlid } from '../../lib/ids';

type Run = components['schemas']['Run'];
type RunTransfer = components['schemas']['RunTransfer'];
type RunTransferStatus = components['schemas']['RunTransferStatus'];
type RunTransferMode = components['schemas']['RunTransferMode'];
type RunTransferPlacement = components['schemas']['RunTransferPlacement'];
type Attachment = components['schemas']['Attachment'];
type AddAttachmentRequest = components['schemas']['AddAttachmentRequest'];
type RoutineRunOutput = components['schemas']['RoutineRunOutput'];
type ReplySentinel = components['schemas']['ReplySentinel'];

const MAX_STANDING_ATTACHMENTS = 20;

function transferStatusLabel(status: RunTransferStatus): string {
  switch (status) {
    case 'requested':
      return 'Requested';
    case 'parked':
      return 'Parked';
    case 'granted':
      return 'Granted';
    case 'resumed':
      return 'Resumed';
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

function toAddAttachmentRequest(att: Attachment): AddAttachmentRequest {
  return {
    sha256: att.sha256,
    filename: att.filename,
    mime_type: att.mime_type,
    size_bytes: att.size_bytes,
    role: att.role,
    label: att.label,
  };
}

export interface RunTransferAttachmentsScreenProps {
  runId?: string;
  botId?: string;
  routineId?: string;
  fireId?: string;
}

export function RunTransferAttachmentsScreen({
  runId,
  botId,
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
  const canWriteBlob = hasPermission('blob', 'write');

  const runFileInputRef = useRef<HTMLInputElement | null>(null);
  const standingFileInputRef = useRef<HTMLInputElement | null>(null);

  const [transferDialogOpen, setTransferDialogOpen] = useState<boolean>(false);
  const [transferScope, setTransferScope] = useState<'run' | 'bot'>('run');
  const [transferDialogError, setTransferDialogError] = useState<string | null>(null);
  const [targetPlacement, setTargetPlacement] = useState<RunTransferPlacement>('companion');
  const [targetDeviceId, setTargetDeviceId] = useState<string>('');
  const [transferMode, setTransferMode] = useState<RunTransferMode>('checkpoint');
  const [includeWorkspace, setIncludeWorkspace] = useState<boolean>(true);
  const [includeKv, setIncludeKv] = useState<boolean>(true);

  const [taskNameInput, setTaskNameInput] = useState<string>('');
  const [selectedRunFile, setSelectedRunFile] = useState<File | null>(null);
  const [deleteAttachmentTarget, setDeleteAttachmentTarget] = useState<Attachment | null>(null);

  const [routineIdInput, setRoutineIdInput] = useState<string>(routineId ?? '');
  const [fireIdInput, setFireIdInput] = useState<string>(fireId ?? '');
  const [activeRoutineLookup, setActiveRoutineLookup] = useState<{
    routineId: string;
    fireId: string;
  } | null>(routineId && fireId ? { routineId, fireId } : null);
  const [selectedStandingFiles, setSelectedStandingFiles] = useState<File[]>([]);

  const [statusBanner, setStatusBanner] = useState<string | null>(null);
  const [errorBanner, setErrorBanner] = useState<string | null>(null);

  const [syncedRouteProps, setSyncedRouteProps] = useState({ routineId, fireId });
  if (syncedRouteProps.routineId !== routineId || syncedRouteProps.fireId !== fireId) {
    setSyncedRouteProps({ routineId, fireId });
    setRoutineIdInput(routineId ?? '');
    setFireIdInput(fireId ?? '');
    setActiveRoutineLookup(routineId && fireId ? { routineId, fireId } : null);
    setStatusBanner(null);
    setErrorBanner(null);
  }

  const activeRoutineId = activeRoutineLookup?.routineId ?? (isUlid(routineIdInput) ? routineIdInput.trim() : undefined);

  // Routine-output query runs first when opened via `/routines/$routineId/runs/$fireId` (X2).
  const routineOutputQuery = useQuery<RoutineRunOutput>({
    queryKey: ['routine-run-output', activeRoutineLookup?.routineId, activeRoutineLookup?.fireId],
    enabled:
      permissionsLoaded &&
      canReadAttachment &&
      Boolean(activeRoutineLookup?.routineId && activeRoutineLookup?.fireId),
    queryFn: async ({ signal }) => {
      const { data, error, response } = await api.GET(
        '/api/v1/routines/{routineId}/runs/{fireId}/output',
        {
          params: {
            path: {
              routineId: activeRoutineLookup!.routineId,
              fireId: activeRoutineLookup!.fireId,
            },
          },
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

  // Standing attachments for the active routine (C11: read before PUT so we merge instead of wiping).
  const routineAttachmentsQuery = useQuery<Attachment[]>({
    queryKey: ['routine-attachments', activeRoutineId],
    enabled: permissionsLoaded && canReadAttachment && Boolean(activeRoutineId),
    queryFn: async ({ signal }) => {
      const { data, error, response } = await api.GET('/api/v1/routines/{routineId}/attachments', {
        params: { path: { routineId: activeRoutineId! } },
        signal,
      });
      if (!response.ok || !data) {
        throw new Error(
          problemMessage(error, `Failed to load standing attachments (HTTP ${response.status}).`),
        );
      }
      return data.items;
    },
  });

  // Effective runId: direct prop, OR derived from routineOutputQuery.data.run_id (never fireId!).
  const effectiveRunId = runId ?? routineOutputQuery.data?.run_id ?? undefined;
  const hasEffectiveRun = Boolean(effectiveRunId);

  // Derive botId from GET /api/v1/runs/{runId} when not passed explicitly (X4).
  const runQuery = useQuery<Run>({
    queryKey: ['run-detail', effectiveRunId],
    enabled: permissionsLoaded && canReadRun && hasEffectiveRun,
    queryFn: async ({ signal }) => {
      const { data, error, response } = await api.GET('/api/v1/runs/{runId}', {
        params: { path: { runId: effectiveRunId! } },
        signal,
      });
      if (!response.ok || !data) {
        throw new Error(problemMessage(error, `Failed to load run details (HTTP ${response.status}).`));
      }
      return data;
    },
  });

  const resolvedBotId = botId ?? runQuery.data?.bot_id ?? undefined;

  const transfersQuery = useQuery<RunTransfer[]>({
    queryKey: ['run-transfers', effectiveRunId],
    enabled: permissionsLoaded && canReadRun && hasEffectiveRun,
    queryFn: async ({ signal }) => {
      const { data, error, response } = await api.GET('/api/v1/runs/{runId}/transfers', {
        params: { path: { runId: effectiveRunId! } },
        signal,
      });
      if (!response.ok || !data) {
        throw new Error(problemMessage(error, `Failed to load transfers (HTTP ${response.status}).`));
      }
      return data.items;
    },
  });

  const attachmentsQuery = useQuery<Attachment[]>({
    queryKey: ['run-attachments', effectiveRunId],
    enabled: permissionsLoaded && canReadAttachment && hasEffectiveRun,
    queryFn: async ({ signal }) => {
      const { data, error, response } = await api.GET('/api/v1/runs/{runId}/attachments', {
        params: { path: { runId: effectiveRunId! } },
        signal,
      });
      if (!response.ok || !data) {
        throw new Error(problemMessage(error, `Failed to load attachments (HTTP ${response.status}).`));
      }
      return data.items;
    },
  });

  const companionDeviceValid =
    targetPlacement !== 'companion' || isUlid(targetDeviceId);

  const createTransferMutation = useMutation({
    mutationFn: async () => {
      if (!effectiveRunId) throw new Error('No active run to transfer.');
      if (!companionDeviceValid) {
        throw new Error('Target device ID must be a valid 26-character ULID.');
      }
      setErrorBanner(null);
      setTransferDialogError(null);
      const { data, error, response } = await api.POST('/api/v1/runs/{runId}/transfers', {
        params: {
          path: { runId: effectiveRunId },
          header: { 'Idempotency-Key': createIdempotencyKey('run-transfer') },
        },
        body: {
          target_placement: targetPlacement,
          target_device_id:
            targetPlacement === 'companion' ? targetDeviceId.trim() : undefined,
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
      setTransferDialogError(null);
      setTransferDialogOpen(false);
      setStatusBanner(
        `Transfer ${transfer.id}: ${transferStatusLabel(transfer.status)}${
          transfer.prompt_pack_sha ? ` (pack ${transfer.prompt_pack_sha.slice(0, 10)})` : ''
        }.`,
      );
      await queryClient.invalidateQueries({ queryKey: ['run-transfers', effectiveRunId] });
    },
    onError: (err) => {
      const msg = err instanceof Error ? err.message : 'Transfer failed.';
      setTransferDialogError(msg);
      setErrorBanner(msg);
    },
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
      await queryClient.invalidateQueries({ queryKey: ['run-transfers', effectiveRunId] });
    },
    onError: (err) => setErrorBanner(err instanceof Error ? err.message : 'Cancel failed.'),
  });

  const transferAllMutation = useMutation({
    mutationFn: async () => {
      if (!resolvedBotId) throw new Error('Bot ID is not resolved yet.');
      if (!companionDeviceValid) {
        throw new Error('Target device ID must be a valid 26-character ULID.');
      }
      setErrorBanner(null);
      setTransferDialogError(null);
      const { data, error, response } = await api.POST('/api/v1/bots/{botId}/transfers', {
        params: {
          path: { botId: resolvedBotId },
          header: { 'Idempotency-Key': createIdempotencyKey('bot-transfer-all') },
        },
        body: {
          target_placement: targetPlacement,
          target_device_id:
            targetPlacement === 'companion' ? targetDeviceId.trim() : undefined,
          mode: transferMode,
        },
      });
      if (!response.ok || !data) {
        throw new Error(problemMessage(error, `Batch transfer failed (HTTP ${response.status}).`));
      }
      return data;
    },
    onSuccess: async (batch) => {
      setTransferDialogError(null);
      setTransferDialogOpen(false);
      setStatusBanner(`Started batch transfer ${batch.batch_id} (${batch.items.length} runs).`);
      if (effectiveRunId) {
        await queryClient.invalidateQueries({ queryKey: ['run-transfers', effectiveRunId] });
      }
    },
    onError: (err) => {
      const msg = err instanceof Error ? err.message : 'Batch transfer failed.';
      setTransferDialogError(msg);
      setErrorBanner(msg);
    },
  });

  const addAttachmentMutation = useMutation({
    mutationFn: async () => {
      if (!effectiveRunId) throw new Error('No active run.');
      if (!selectedRunFile) throw new Error('Choose a file first.');
      setErrorBanner(null);
      const uploaded = await uploadBlob(api, selectedRunFile);
      const { data, error, response } = await api.POST('/api/v1/runs/{runId}/attachments', {
        params: {
          path: { runId: effectiveRunId },
          header: { 'Idempotency-Key': createIdempotencyKey('run-attach') },
        },
        body: {
          sha256: uploaded.sha256,
          filename: uploaded.filename,
          mime_type: uploaded.mime_type,
          size_bytes: uploaded.size_bytes,
          role: 'input',
        },
      });
      if (!response.ok || !data) {
        throw new Error(problemMessage(error, `Add attachment failed (HTTP ${response.status}).`));
      }
      return data;
    },
    onSuccess: async (att) => {
      setSelectedRunFile(null);
      if (runFileInputRef.current) {
        runFileInputRef.current.value = '';
      }
      setStatusBanner(`Added attachment ${att.filename}.`);
      await queryClient.invalidateQueries({ queryKey: ['run-attachments', effectiveRunId] });
    },
    onError: (err) => setErrorBanner(err instanceof Error ? err.message : 'Attach failed.'),
  });

  const downloadAttachmentMutation = useMutation({
    mutationFn: async ({ attachmentId, filename }: { attachmentId: string; filename: string }) => {
      setErrorBanner(null);
      await downloadAttachmentBlob(api, attachmentId, filename);
      return filename;
    },
    onSuccess: (filename) => setStatusBanner(`Downloaded attachment ${filename}.`),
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
      if (effectiveRunId) {
        await queryClient.invalidateQueries({ queryKey: ['run-attachments', effectiveRunId] });
      }
    },
    onError: (err) => setErrorBanner(err instanceof Error ? err.message : 'Delete failed.'),
  });

  const saveRoutineAttachmentsMutation = useMutation({
    mutationFn: async ({ removeAttachmentId }: { removeAttachmentId?: string } = {}) => {
      const targetRoutineId = activeRoutineId;
      if (!targetRoutineId || !isUlid(targetRoutineId)) {
        throw new Error('Enter a valid routine ULID first.');
      }
      setErrorBanner(null);

      // Always fetch current standing list first so PUT merges instead of wiping (C11).
      const currentResp = await api.GET('/api/v1/routines/{routineId}/attachments', {
        params: { path: { routineId: targetRoutineId } },
      });
      if (!currentResp.response.ok || !currentResp.data) {
        throw new Error(
          problemMessage(
            currentResp.error,
            `Failed to load existing standing attachments (HTTP ${currentResp.response.status}).`,
          ),
        );
      }

      const keptExisting: AddAttachmentRequest[] = currentResp.data.items
        .filter((att) => att.id !== removeAttachmentId)
        .map(toAddAttachmentRequest);

      const newlyUploaded: AddAttachmentRequest[] = [];
      if (!removeAttachmentId) {
        for (const file of selectedStandingFiles) {
          const uploaded = await uploadBlob(api, file);
          newlyUploaded.push({
            sha256: uploaded.sha256,
            filename: uploaded.filename,
            mime_type: uploaded.mime_type,
            size_bytes: uploaded.size_bytes,
            role: 'input',
          });
        }
      }

      const merged = [...keptExisting, ...newlyUploaded];
      if (merged.length > MAX_STANDING_ATTACHMENTS) {
        throw new Error(`Routine standing attachments cannot exceed ${MAX_STANDING_ATTACHMENTS} files.`);
      }

      const { data, error, response } = await api.PUT('/api/v1/routines/{routineId}/attachments', {
        params: {
          path: { routineId: targetRoutineId },
          header: { 'Idempotency-Key': createIdempotencyKey('rt-attach') },
        },
        body: { items: merged },
      });
      if (!response.ok || !data) {
        throw new Error(
          problemMessage(error, `Failed to save routine attachments (HTTP ${response.status}).`),
        );
      }
      return data;
    },
    onSuccess: async (res) => {
      setSelectedStandingFiles([]);
      if (standingFileInputRef.current) {
        standingFileInputRef.current.value = '';
      }
      setStatusBanner(`Saved ${res.items.length} standing routine attachment(s).`);
      if (activeRoutineId) {
        await queryClient.invalidateQueries({ queryKey: ['routine-attachments', activeRoutineId] });
      }
    },
    onError: (err) => setErrorBanner(err instanceof Error ? err.message : 'Save failed.'),
  });

  const taskNameMutation = useMutation({
    mutationFn: async () => {
      if (!effectiveRunId) throw new Error('No active run.');
      setErrorBanner(null);
      const { data, error, response } = await api.PUT('/api/v1/runs/{runId}/task-name', {
        params: {
          path: { runId: effectiveRunId },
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

  if (!permissionsLoaded) {
    return (
      <section data-testid="screen-run-transfer" className="space-y-4">
        <ScreenState state="loading" />
      </section>
    );
  }

  if (!canReadRun && !canReadAttachment) {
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
  const standingAttachments = routineAttachmentsQuery.data ?? [];
  const canUploadAttachments = canWriteAttachment && canWriteBlob;
  const routineModeHasNoRun =
    Boolean(activeRoutineLookup) &&
    !runId &&
    routineOutputQuery.isSuccess &&
    !routineOutputQuery.data?.run_id;

  return (
    <section data-testid="screen-run-transfer" className="space-y-4">
      <header className="flex flex-wrap items-start justify-between gap-3">
        <div>
          <h1 className="m-0 text-xl font-semibold">Run Transfer, Attachments &amp; Routine Output</h1>
          <p className="mt-1 text-sm" style={{ color: 'var(--hugo-ink-secondary)' }}>
            {effectiveRunId ? (
              <>
                Run{' '}
                <EntityLabel
                  id={effectiveRunId}
                  displayName={runQuery.data?.task_name}
                  fallbackLabel="Active run"
                />{' '}
                — transfer between host and companion, manage attachments, and inspect routine
                outputs.
              </>
            ) : activeRoutineLookup ? (
              <>
                Routine{' '}
                <EntityLabel
                  id={activeRoutineLookup.routineId}
                  fallbackLabel="Routine"
                />{' '}
                · Fire{' '}
                <EntityLabel
                  id={activeRoutineLookup.fireId}
                  fallbackLabel="Routine fire"
                />
              </>
            ) : (
              'Inspect routine outputs, transfers, and content-addressed attachments.'
            )}
          </p>
        </div>
        <div className="flex flex-wrap items-center gap-2">
          <StatusPill tone={online ? 'ok' : 'warn'} label={online ? 'Ready' : 'Offline'} />
          {canTransfer && hasEffectiveRun && (
            <Button
              data-testid="run-transfer-open"
              variant="primary"
              size="sm"
              onClick={() => {
                setTransferDialogError(null);
                setTransferScope('run');
                setTransferDialogOpen(true);
              }}
            >
              Transfer run
            </Button>
          )}
          {canTransfer && resolvedBotId && (
            <Button
              data-testid="bot-transfer-all"
              variant="outline"
              size="sm"
              disabled={transferAllMutation.isPending}
              onClick={() => {
                setTransferDialogError(null);
                setTransferScope('bot');
                setTransferDialogOpen(true);
              }}
            >
              Transfer all tasks
            </Button>
          )}
        </div>
      </header>

      {statusBanner && (
        <div role="status" data-testid="run-transfer-status-banner" className="border px-3 py-2 text-sm">
          {statusBanner}
        </div>
      )}
      {errorBanner && (
        <div
          role="alert"
          data-testid="run-transfer-error-banner"
          className="border px-3 py-2 text-sm"
          style={{ color: 'var(--hugo-status-error)' }}
        >
          {errorBanner}
        </div>
      )}

      {!online && transfers.length === 0 && attachments.length === 0 && !routineOutputQuery.data ? (
        <ScreenState state="offline" />
      ) : (
        <div className="grid grid-cols-1 gap-4 lg:grid-cols-2">
          {/* Transfers & Task Name — only rendered when an effective runId exists (X2) */}
          {hasEffectiveRun && canReadRun && (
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

                {transfersQuery.isPending ? (
                  <ScreenState state="loading" />
                ) : transfersQuery.isError ? (
                  <ScreenState
                    state={online ? 'error' : 'offline'}
                    errorMessage={
                      transfersQuery.error instanceof Error
                        ? transfersQuery.error.message
                        : 'Unable to load transfers.'
                    }
                    onRetry={() => void transfersQuery.refetch()}
                  />
                ) : transfers.length === 0 ? (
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
                          <EntityLabel
                            id={tr.id}
                            displayName={`Transfer (${tr.mode})`}
                            className="text-xs font-medium"
                          />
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
                          {tr.source_device_id ? (
                            <EntityLabel id={tr.source_device_id} fallbackLabel="Source device" />
                          ) : (
                            'host'
                          )}{' '}
                          →{' '}
                          {tr.target_device_id ? (
                            <EntityLabel id={tr.target_device_id} fallbackLabel="Target device" />
                          ) : (
                            'host'
                          )}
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
          )}

          {/* Run Attachments — only rendered when an effective runId exists (X2) */}
          {hasEffectiveRun && canReadAttachment && (
            <Card>
              <CardHeader>
                <CardTitle>Run Attachments ({attachments.length})</CardTitle>
                <CardDescription>Content-addressed input and output files for this run</CardDescription>
              </CardHeader>
              <CardContent className="space-y-3">
                {canUploadAttachments && (
                  <div className="flex flex-wrap items-center gap-2">
                    <input
                      ref={runFileInputRef}
                      type="file"
                      data-testid="run-attachment-add-file"
                      aria-label="Run attachment file"
                      onChange={(e) => setSelectedRunFile(e.target.files?.[0] ?? null)}
                      className="text-xs"
                    />
                    <Button
                      data-testid="run-attachment-add"
                      variant="primary"
                      size="sm"
                      disabled={!selectedRunFile || addAttachmentMutation.isPending}
                      onClick={() => addAttachmentMutation.mutate()}
                    >
                      Add attachment
                    </Button>
                  </div>
                )}

                {attachmentsQuery.isPending ? (
                  <ScreenState state="loading" />
                ) : attachmentsQuery.isError ? (
                  <ScreenState
                    state={online ? 'error' : 'offline'}
                    errorMessage={
                      attachmentsQuery.error instanceof Error
                        ? attachmentsQuery.error.message
                        : 'Unable to load attachments.'
                    }
                    onRetry={() => void attachmentsQuery.refetch()}
                  />
                ) : attachments.length === 0 ? (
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
                            onClick={() =>
                              downloadAttachmentMutation.mutate({
                                attachmentId: att.id,
                                filename: att.filename,
                              })
                            }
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
          )}

          {/* Routine Run Output & Standing Attachments (gated on attachment:read / attachment:write) */}
          {canReadAttachment && (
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
                      placeholder="Routine ULID"
                      value={routineIdInput}
                      onChange={(e) => setRoutineIdInput(e.target.value)}
                      className="w-56"
                    />
                    <Input
                      aria-label="Fire ID"
                      placeholder="Fire ID (32-hex)"
                      value={fireIdInput}
                      onChange={(e) => setFireIdInput(e.target.value)}
                      className="w-56"
                    />
                    <Button
                      data-testid="routine-output-open"
                      variant="primary"
                      size="sm"
                      disabled={!isUlid(routineIdInput) || !isFireId(fireIdInput)}
                      onClick={() => {
                        if (isUlid(routineIdInput) && isFireId(fireIdInput)) {
                          setActiveRoutineLookup({
                            routineId: routineIdInput.trim(),
                            fireId: fireIdInput.trim(),
                          });
                        }
                      }}
                    >
                      Open routine output
                    </Button>
                  </div>
                </div>
              </CardHeader>
              <CardContent className="space-y-4">
                {activeRoutineLookup && routineOutputQuery.isPending && (
                  <ScreenState state="loading" />
                )}

                {activeRoutineLookup && routineOutputQuery.isError && (
                  <ScreenState
                    state={online ? 'error' : 'offline'}
                    errorMessage={
                      routineOutputQuery.error instanceof Error
                        ? routineOutputQuery.error.message
                        : 'Failed to load routine output.'
                    }
                    onRetry={() => void routineOutputQuery.refetch()}
                  />
                )}

                {activeRoutineLookup && routineOutputQuery.data && (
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
                      {routineModeHasNoRun && (
                        <StatusPill
                          data-testid="routine-output-no-run"
                          tone="idle"
                          label="No run for this fire"
                        />
                      )}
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
                                onClick={() =>
                                  downloadAttachmentMutation.mutate({
                                    attachmentId: att.id,
                                    filename: att.filename,
                                  })
                                }
                              >
                                Download {att.filename}
                              </Button>
                            ))}
                          </div>
                        </div>
                      )}
                  </div>
                )}

                {/* Existing standing attachments list with remove controls (C11) */}
                {activeRoutineId && (
                  <div className="space-y-2 border-t pt-3">
                    <div className="text-xs font-semibold">
                      Standing Attachments ({standingAttachments.length}/{MAX_STANDING_ATTACHMENTS})
                    </div>
                    {standingAttachments.length > 0 ? (
                      <ul className="m-0 list-none space-y-1.5 p-0" data-testid="routine-standing-list">
                        {standingAttachments.map((att) => (
                          <li
                            key={att.id}
                            className="flex flex-wrap items-center justify-between gap-2 border px-2.5 py-1.5 text-xs"
                          >
                            <span className="font-mono">{att.filename}</span>
                            {canWriteAttachment && (
                              <Button
                                data-testid={`routine-attachment-remove-${att.id}`}
                                variant="danger"
                                size="sm"
                                disabled={saveRoutineAttachmentsMutation.isPending}
                                onClick={() =>
                                  saveRoutineAttachmentsMutation.mutate({
                                    removeAttachmentId: att.id,
                                  })
                                }
                              >
                                Remove
                              </Button>
                            )}
                          </li>
                        ))}
                      </ul>
                    ) : (
                      <p className="m-0 text-xs" style={{ color: 'var(--hugo-ink-secondary)' }}>
                        No standing attachments configured for this routine.
                      </p>
                    )}
                  </div>
                )}

                {canUploadAttachments && (
                  <div className="flex flex-wrap items-center gap-2 border-t pt-3">
                    <input
                      ref={standingFileInputRef}
                      type="file"
                      multiple
                      data-testid="routine-attachments-file"
                      aria-label="Standing attachment files"
                      onChange={(e) =>
                        setSelectedStandingFiles(
                          e.target.files ? Array.from(e.target.files) : [],
                        )
                      }
                      className="text-xs"
                    />
                    <Button
                      data-testid="routine-attachments-save"
                      variant="outline"
                      size="sm"
                      disabled={
                        !activeRoutineId ||
                        !isUlid(activeRoutineId) ||
                        selectedStandingFiles.length === 0 ||
                        saveRoutineAttachmentsMutation.isPending
                      }
                      onClick={() => saveRoutineAttachmentsMutation.mutate({})}
                    >
                      Save standing attachments
                    </Button>
                  </div>
                )}
              </CardContent>
            </Card>
          )}
        </div>
      )}

      {/* Transfer modal */}
      <DialogRoot
        open={transferDialogOpen}
        onOpenChange={(open) => {
          setTransferDialogOpen(open);
          if (!open) setTransferDialogError(null);
        }}
      >
        <DialogContent
          title={transferScope === 'bot' ? 'Transfer All Bot Tasks' : 'Transfer Run'}
          description={
            transferScope === 'bot'
              ? 'Move every active task of this bot to the chosen placement.'
              : 'Choose target placement (host or companion) and transfer mode.'
          }
          data-testid="run-transfer-dialog"
        >
          <div className="space-y-3">
            {transferDialogError && (
              <div
                role="alert"
                data-testid="run-transfer-dialog-error"
                className="border px-3 py-2 text-sm"
                style={{
                  borderColor: 'var(--hugo-status-error)',
                  color: 'var(--hugo-status-error)',
                  borderRadius: 'var(--hugo-radius-sm)',
                }}
              >
                {transferDialogError}
              </div>
            )}
            <label className="block space-y-1 text-xs">
              <span>Target placement</span>
              <select
                aria-label="Target placement"
                value={targetPlacement}
                onChange={(e) => setTargetPlacement(e.target.value as RunTransferPlacement)}
                className="w-full border px-3.5 py-2 text-sm"
              >
                <option value="companion">Companion device</option>
                <option value="host">Host server</option>
              </select>
            </label>
            {targetPlacement === 'companion' && (
              <Input
                aria-label="Target device ID"
                placeholder="Companion device ULID"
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
                className="w-full border px-3.5 py-2 text-sm"
              >
                <option value="checkpoint">Checkpoint</option>
                <option value="live">Live</option>
              </select>
            </label>
            {transferScope === 'run' && (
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
            )}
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
                disabled={
                  !companionDeviceValid ||
                  (transferScope === 'bot'
                    ? transferAllMutation.isPending
                    : createTransferMutation.isPending)
                }
                onClick={() =>
                  transferScope === 'bot'
                    ? transferAllMutation.mutate()
                    : createTransferMutation.mutate()
                }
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
