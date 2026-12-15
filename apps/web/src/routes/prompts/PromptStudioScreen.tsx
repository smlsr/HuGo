import { useMemo, useState } from 'react';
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
import { isUlid } from '../../lib/ids';
import { PromptPackInspector } from './PromptPackInspector';

type Bot = components['schemas']['Bot'];
type PromptSlot = components['schemas']['PromptSlot'];
type PromptPlacement = components['schemas']['PromptPlacement'];
type PromptScopeKind = components['schemas']['PromptScopeKind'];
type PromptMergeMode = components['schemas']['PromptMergeMode'];
type PromptScenario = components['schemas']['PromptScenario'];
type PromptOverride = components['schemas']['PromptOverride'];
type PromptOverrideRevision = components['schemas']['PromptOverrideRevision'];
type PromptEffectiveSlot = components['schemas']['PromptEffectiveSlot'];
type PromptPreviewResponse = components['schemas']['PromptPreviewResponse'];

const PLACEMENT_ORDER: readonly PromptPlacement[] = [
  'system_stable',
  'system_volatile',
  'user_prefix',
  'user_suffix',
  'side_system',
  'side_user',
];

export const GENERIC_PREVIEW_BOT_ID = 'generic';

const SCOPE_OPTIONS: readonly PromptScopeKind[] = [
  'account',
  'bot',
  'channel',
  'board',
  'routine',
  'task',
];

const SCENARIO_OPTIONS: readonly PromptScenario[] = [
  'chat',
  'channel',
  'board',
  'direct_message',
  'routine',
  'check_back',
  'webhook',
  'assignment',
];

const ALL_MERGE_MODES: readonly PromptMergeMode[] = ['replace', 'append', 'prepend', 'disable'];

function placementLabel(placement: PromptPlacement): string {
  switch (placement) {
    case 'system_stable':
      return 'System Stable';
    case 'system_volatile':
      return 'System Volatile';
    case 'user_prefix':
      return 'User Prefix';
    case 'user_suffix':
      return 'User Suffix';
    case 'side_system':
      return 'Side System';
    case 'side_user':
      return 'Side User';
    default: {
      const _exhaustive: never = placement;
      return _exhaustive;
    }
  }
}

function extractProblemMessage(error: unknown, fallback: string): string {
  if (!error || typeof error !== 'object') {
    return fallback;
  }
  const rec = error as Record<string, unknown>;
  const detail = typeof rec.detail === 'string' && rec.detail.trim() !== '' ? rec.detail : undefined;
  const title = typeof rec.title === 'string' && rec.title.trim() !== '' ? rec.title : undefined;
  const line = typeof rec.line === 'number' ? rec.line : undefined;
  const col =
    typeof rec.column === 'number'
      ? rec.column
      : typeof rec.col === 'number'
        ? rec.col
        : undefined;
  const base = detail ?? title ?? fallback;
  if (line !== undefined && col !== undefined) {
    return `${base} (line ${line}, column ${col})`;
  }
  if (line !== undefined) {
    return `${base} (line ${line})`;
  }
  return base;
}

export interface PromptStudioScreenProps {
  initialBotId?: string;
  initialRunId?: string;
  initialScope?: PromptScopeKind;
}

export function PromptStudioScreen({
  initialBotId,
  initialRunId,
  initialScope,
}: PromptStudioScreenProps) {
  const api = useApiClient();
  const queryClient = useQueryClient();
  const online = useOnlineStatus();
  const { permissionsLoaded, hasPermission } = usePermissions();

  const canRead = hasPermission('prompt', 'read');
  const canWrite = hasPermission('prompt', 'write');
  const canAdmin = hasPermission('prompt', 'admin');
  const canPlatformAdmin = hasPermission('platform', 'admin');
  const canReadBot = hasPermission('bot', 'read');
  const canReadRun = hasPermission('run', 'read');

  const [scopeKind, setScopeKind] = useState<PromptScopeKind>(
    initialScope ?? (initialBotId ? 'bot' : 'account'),
  );
  const [scopeId, setScopeId] = useState<string>(initialBotId ?? '');
  const [selectedSlotId, setSelectedSlotId] = useState<string | null>(null);
  const [editorOpen, setEditorOpen] = useState<boolean>(false);
  const [editingOverrideId, setEditingOverrideId] = useState<string | null>(null);
  const [draftMode, setDraftMode] = useState<PromptMergeMode>('replace');
  const [draftTemplate, setDraftTemplate] = useState<string>('');
  const [draftNote, setDraftNote] = useState<string>('');
  const [validationError, setValidationError] = useState<string | null>(null);
  const [statusMessage, setStatusMessage] = useState<string | null>(null);

  const [previewScenario, setPreviewScenario] = useState<PromptScenario>('chat');
  const [previewBotId, setPreviewBotId] = useState<string>(
    initialBotId && isUlid(initialBotId) ? initialBotId : GENERIC_PREVIEW_BOT_ID,
  );
  const [previewResult, setPreviewResult] = useState<PromptPreviewResponse | null>(null);

  const [archiveConfirmOpen, setArchiveConfirmOpen] = useState<boolean>(false);
  const [archiveTargetId, setArchiveTargetId] = useState<string | null>(null);

  const [runIdInput, setRunIdInput] = useState<string>(initialRunId ?? '');
  const [inspectingRunId, setInspectingRunId] = useState<string | null>(
    initialRunId && isUlid(initialRunId) ? initialRunId : null,
  );

  const [platformEditorOpen, setPlatformEditorOpen] = useState<boolean>(false);
  const [platformTemplate, setPlatformTemplate] = useState<string>('');
  const [platformNote, setPlatformNote] = useState<string>('');

  const botsQuery = useQuery<Bot[]>({
    queryKey: ['bots-list'],
    enabled: permissionsLoaded && canRead && canReadBot,
    queryFn: async ({ signal }) => {
      const { data, response } = await api.GET('/api/v1/bots', { signal });
      if (!response.ok || !data) return [];
      return data.items;
    },
  });

  const slotsQuery = useQuery<PromptSlot[]>({
    queryKey: ['prompt-slots'],
    enabled: permissionsLoaded && canRead,
    queryFn: async ({ signal }) => {
      const { data, error, response } = await api.GET('/api/v1/prompt-slots', { signal });
      if (!response.ok || !data) {
        throw new Error(extractProblemMessage(error, `Failed to load prompt slots (HTTP ${response.status}).`));
      }
      return data.items;
    },
  });

  const bots = botsQuery.data ?? [];
  const slots = slotsQuery.data ?? [];
  const activeSlot: PromptSlot | undefined = useMemo(() => {
    if (selectedSlotId) {
      return slots.find((s) => s.id === selectedSlotId) ?? slots[0];
    }
    return slots[0];
  }, [slots, selectedSlotId]);

  const effectiveScopeParams = useMemo(() => {
    const trimmed = scopeId.trim();
    return {
      bot_id: scopeKind === 'bot' && trimmed ? trimmed : undefined,
      channel_id: scopeKind === 'channel' && trimmed ? trimmed : undefined,
      board_id: scopeKind === 'board' && trimmed ? trimmed : undefined,
      routine_id: scopeKind === 'routine' && trimmed ? trimmed : undefined,
      task_slug: scopeKind === 'task' && trimmed ? trimmed : undefined,
    };
  }, [scopeKind, scopeId]);

  const effectiveQuery = useQuery<PromptEffectiveSlot>({
    queryKey: ['prompt-effective', activeSlot?.id, scopeKind, scopeId],
    enabled: permissionsLoaded && canRead && Boolean(activeSlot?.id),
    queryFn: async ({ signal }) => {
      const { data, error, response } = await api.GET('/api/v1/prompt-slots/{slotId}/effective', {
        params: {
          path: { slotId: activeSlot!.id },
          query: effectiveScopeParams,
        },
        signal,
      });
      if (!response.ok || !data) {
        throw new Error(
          extractProblemMessage(error, `Failed to load effective slot (HTTP ${response.status}).`),
        );
      }
      return data;
    },
  });

  const overridesQuery = useQuery<PromptOverride[]>({
    queryKey: ['prompt-overrides', activeSlot?.id, scopeKind, scopeId],
    enabled: permissionsLoaded && canRead && Boolean(activeSlot?.id),
    queryFn: async ({ signal }) => {
      const { data, error, response } = await api.GET('/api/v1/prompt-overrides', {
        params: {
          query: {
            slot_id: activeSlot!.id,
            scope_kind: scopeKind,
            scope_id: scopeKind === 'account' ? undefined : scopeId.trim() || undefined,
          },
        },
        signal,
      });
      if (!response.ok || !data) {
        throw new Error(
          extractProblemMessage(error, `Failed to load prompt overrides (HTTP ${response.status}).`),
        );
      }
      return data.items;
    },
  });

  const platformOverridesQuery = useQuery<PromptOverride[]>({
    queryKey: ['platform-prompt-overrides'],
    enabled: permissionsLoaded && canRead && canPlatformAdmin,
    queryFn: async ({ signal }) => {
      const { data, error, response } = await api.GET('/api/v1/platform/prompt-overrides', {
        signal,
      });
      if (!response.ok || !data) {
        throw new Error(
          extractProblemMessage(error, `Failed to load platform overrides (HTTP ${response.status}).`),
        );
      }
      return data.items;
    },
  });

  const currentOverride = useMemo<PromptOverride | undefined>(() => {
    const items = overridesQuery.data ?? [];
    if (editingOverrideId) {
      return items.find((o) => o.id === editingOverrideId) ?? items[0];
    }
    return items.find((o) => o.status === 'draft') ?? items.find((o) => o.status === 'active') ?? items[0];
  }, [overridesQuery.data, editingOverrideId]);

  const editingOverride = useMemo<PromptOverride | undefined>(() => {
    if (!editingOverrideId) return undefined;
    return (overridesQuery.data ?? []).find((o) => o.id === editingOverrideId);
  }, [overridesQuery.data, editingOverrideId]);

  const revisionsQuery = useQuery<PromptOverrideRevision[]>({
    queryKey: ['prompt-override-revisions', currentOverride?.id],
    enabled: permissionsLoaded && canRead && Boolean(currentOverride?.id),
    queryFn: async ({ signal }) => {
      const { data, error, response } = await api.GET(
        '/api/v1/prompt-overrides/{overrideId}/revisions',
        {
          params: { path: { overrideId: currentOverride!.id } },
          signal,
        },
      );
      if (!response.ok || !data) {
        throw new Error(
          extractProblemMessage(error, `Failed to load revisions (HTTP ${response.status}).`),
        );
      }
      return data.items;
    },
  });

  const canCreateOrEditSlot = useMemo(() => {
    if (!canWrite || !activeSlot) return false;
    if (activeSlot.levels && !activeSlot.levels.includes(scopeKind)) {
      return false;
    }
    if (scopeKind === 'account' || activeSlot.locked) {
      return canAdmin;
    }
    return true;
  }, [canWrite, canAdmin, scopeKind, activeSlot]);

  const allowedModes: readonly PromptMergeMode[] = useMemo(() => {
    if (activeSlot?.locked) {
      return ['append'];
    }
    return ALL_MERGE_MODES;
  }, [activeSlot]);

  const invalidateSlotQueries = async () => {
    await Promise.all([
      queryClient.invalidateQueries({ queryKey: ['prompt-effective'] }),
      queryClient.invalidateQueries({ queryKey: ['prompt-overrides'] }),
      queryClient.invalidateQueries({ queryKey: ['prompt-override-revisions'] }),
      queryClient.invalidateQueries({ queryKey: ['platform-prompt-overrides'] }),
    ]);
  };

  const saveDraftMutation = useMutation({
    mutationFn: async () => {
      if (!activeSlot) throw new Error('Select a slot first.');
      setValidationError(null);
      setStatusMessage(null);
      const effectiveMode: PromptMergeMode = activeSlot.locked ? 'append' : draftMode;
      const isEditingExistingDraft =
        Boolean(editingOverrideId) &&
        (editingOverride ? editingOverride.status === 'draft' : true);

      if (isEditingExistingDraft && editingOverrideId) {
        const { data, error, response } = await api.PATCH('/api/v1/prompt-overrides/{overrideId}', {
          params: {
            path: { overrideId: editingOverrideId },
            header: { 'Idempotency-Key': createIdempotencyKey('prompt-save') },
          },
          body: {
            mode: effectiveMode,
            template: draftTemplate,
            note: draftNote || undefined,
            expected_version: editingOverride?.version ?? currentOverride?.version,
          },
        });
        if (!response.ok || !data) {
          throw new Error(
            extractProblemMessage(error, `Failed to save draft (HTTP ${response.status}).`),
          );
        }
        return data;
      }

      const { data, error, response } = await api.POST('/api/v1/prompt-overrides', {
        params: {
          header: { 'Idempotency-Key': createIdempotencyKey('prompt-create') },
        },
        body: {
          scope_kind: scopeKind,
          scope_id: scopeKind === 'account' ? '' : scopeId.trim(),
          slot_id: activeSlot.id,
          mode: effectiveMode,
          template: draftTemplate,
          note: draftNote || undefined,
        },
      });
      if (!response.ok || !data) {
        throw new Error(
          extractProblemMessage(error, `Failed to create draft (HTTP ${response.status}).`),
        );
      }
      return data;
    },
    onSuccess: async (saved) => {
      setEditingOverrideId(saved.id);
      setStatusMessage(`Saved draft v${saved.version} for ${saved.slot_id}.`);
      await invalidateSlotQueries();
    },
    onError: (err) => {
      setValidationError(err instanceof Error ? err.message : 'Validation failed.');
    },
  });

  const activateMutation = useMutation({
    mutationFn: async (overrideId: string) => {
      setValidationError(null);
      const { data, error, response } = await api.POST(
        '/api/v1/prompt-overrides/{overrideId}/activate',
        {
          params: {
            path: { overrideId },
            header: { 'Idempotency-Key': createIdempotencyKey('prompt-activate') },
          },
        },
      );
      if (!response.ok || !data) {
        throw new Error(
          extractProblemMessage(error, `Failed to activate override (HTTP ${response.status}).`),
        );
      }
      return data;
    },
    onSuccess: async (activated) => {
      setEditingOverrideId(null);
      setEditorOpen(false);
      setStatusMessage(`Activated version ${activated.version} for ${activated.slot_id}.`);
      await invalidateSlotQueries();
    },
    onError: (err) => {
      setValidationError(err instanceof Error ? err.message : 'Activation failed.');
    },
  });

  const revertMutation = useMutation({
    mutationFn: async ({ overrideId, version }: { overrideId: string; version: number }) => {
      setValidationError(null);
      const { data, error, response } = await api.POST(
        '/api/v1/prompt-overrides/{overrideId}/revert',
        {
          params: {
            path: { overrideId },
            header: { 'Idempotency-Key': createIdempotencyKey('prompt-revert') },
          },
          body: { version },
        },
      );
      if (!response.ok || !data) {
        throw new Error(
          extractProblemMessage(error, `Failed to revert override (HTTP ${response.status}).`),
        );
      }
      return data;
    },
    onSuccess: async (reverted) => {
      setStatusMessage(`Reverted ${reverted.slot_id} to active version ${reverted.version}.`);
      await invalidateSlotQueries();
    },
    onError: (err) => {
      setValidationError(err instanceof Error ? err.message : 'Revert failed.');
    },
  });

  const archiveMutation = useMutation({
    mutationFn: async (overrideId: string) => {
      setValidationError(null);
      const { error, response } = await api.DELETE('/api/v1/prompt-overrides/{overrideId}', {
        params: {
          path: { overrideId },
          header: { 'Idempotency-Key': createIdempotencyKey('prompt-archive') },
        },
      });
      if (!response.ok) {
        throw new Error(
          extractProblemMessage(error, `Failed to archive override (HTTP ${response.status}).`),
        );
      }
    },
    onSuccess: async () => {
      setArchiveConfirmOpen(false);
      setArchiveTargetId(null);
      setEditingOverrideId(null);
      setEditorOpen(false);
      setStatusMessage('Archived prompt override.');
      await invalidateSlotQueries();
    },
    onError: (err) => {
      setValidationError(err instanceof Error ? err.message : 'Archive failed.');
    },
  });

  const previewMutation = useMutation({
    mutationFn: async () => {
      setValidationError(null);
      const trimmedBotId = previewBotId.trim();
      const useGeneric = trimmedBotId === '' || trimmedBotId === GENERIC_PREVIEW_BOT_ID;
      if (!useGeneric && !isUlid(trimmedBotId)) {
        throw new Error('Select Generic (Default) or a valid workspace bot to preview.');
      }
      const draftIds = currentOverride?.status === 'draft' ? [currentOverride.id] : undefined;
      const { data, error, response } = await api.POST('/api/v1/prompt-preview', {
        body: {
          bot_id: useGeneric ? GENERIC_PREVIEW_BOT_ID : trimmedBotId,
          scenario: previewScenario,
          channel_id: effectiveScopeParams.channel_id,
          board_id: effectiveScopeParams.board_id,
          routine_id: effectiveScopeParams.routine_id,
          task_slug: effectiveScopeParams.task_slug,
          draft_override_ids: draftIds,
        },
      });
      if (!response.ok || !data) {
        throw new Error(
          extractProblemMessage(error, `Failed to preview prompt assembly (HTTP ${response.status}).`),
        );
      }
      return data;
    },
    onSuccess: (data) => {
      setPreviewResult(data);
    },
    onError: (err) => {
      setValidationError(err instanceof Error ? err.message : 'Preview failed.');
    },
  });

  const platformSaveMutation = useMutation({
    mutationFn: async () => {
      if (!activeSlot) throw new Error('Select a slot first.');
      setValidationError(null);
      const { data, error, response } = await api.PUT('/api/v1/platform/prompt-overrides/{slotId}', {
        params: {
          path: { slotId: activeSlot.id },
          header: { 'Idempotency-Key': createIdempotencyKey('prompt-platform') },
        },
        body: {
          mode: 'replace',
          template: platformTemplate,
          note: platformNote || undefined,
        },
      });
      if (!response.ok || !data) {
        throw new Error(
          extractProblemMessage(error, `Failed to save platform default (HTTP ${response.status}).`),
        );
      }
      return data;
    },
    onSuccess: async (saved) => {
      setPlatformEditorOpen(false);
      setStatusMessage(`Updated platform default for ${saved.slot_id} (v${saved.version}).`);
      await invalidateSlotQueries();
    },
    onError: (err) => {
      setValidationError(err instanceof Error ? err.message : 'Platform update failed.');
    },
  });

  const groupedSlots = useMemo(() => {
    const map = new Map<PromptPlacement, PromptSlot[]>();
    for (const placement of PLACEMENT_ORDER) {
      map.set(placement, []);
    }
    for (const slot of slots) {
      const list = map.get(slot.placement) ?? [];
      list.push(slot);
      map.set(slot.placement, list);
    }
    return PLACEMENT_ORDER.map((placement) => ({
      placement,
      items: (map.get(placement) ?? []).sort((a, b) => (a.order ?? 0) - (b.order ?? 0)),
    })).filter((group) => group.items.length > 0);
  }, [slots]);

  const handleSelectSlot = (slot: PromptSlot) => {
    setSelectedSlotId(slot.id);
    setEditorOpen(false);
    setEditingOverrideId(null);
    setValidationError(null);
    setStatusMessage(null);
    setDraftMode(slot.locked ? 'append' : 'replace');
    setDraftTemplate(slot.default_template ?? '');
    setPlatformEditorOpen(false);
  };

  const handleOpenNewDraft = () => {
    if (!activeSlot) return;
    setValidationError(null);
    setStatusMessage(null);
    const existingDraft = (overridesQuery.data ?? []).find((o) => o.status === 'draft');
    if (existingDraft) {
      setEditingOverrideId(existingDraft.id);
      setDraftMode(activeSlot.locked ? 'append' : existingDraft.mode);
      setDraftTemplate(existingDraft.template ?? activeSlot.default_template ?? '');
      setDraftNote(existingDraft.note ?? '');
    } else {
      setEditingOverrideId(null);
      setDraftMode(activeSlot.locked ? 'append' : 'replace');
      setDraftTemplate(effectiveQuery.data?.template ?? activeSlot.default_template ?? '');
      setDraftNote('');
    }
    setEditorOpen(true);
  };

  if (!permissionsLoaded) {
    return (
      <section data-testid="screen-prompts" className="space-y-4">
        <ScreenState state="loading" />
      </section>
    );
  }

  if (!canRead) {
    return (
      <section data-testid="screen-prompts" className="space-y-4">
        <div data-testid="shell-forbidden">
          <ScreenState
            state="error"
            errorMessage="You do not have permission to view Prompt Studio."
          />
        </div>
      </section>
    );
  }

  let lifecycle: ScreenLifecycleState = 'ready';
  if (!online && slots.length === 0) {
    lifecycle = 'offline';
  } else if (slotsQuery.isPending) {
    lifecycle = 'loading';
  } else if (slotsQuery.isError) {
    lifecycle = !online ? 'offline' : 'error';
  } else if (slots.length === 0) {
    lifecycle = 'empty';
  }

  const isGenericPreview = previewBotId === GENERIC_PREVIEW_BOT_ID;
  const canRunPreview = isGenericPreview || isUlid(previewBotId);
  const previewBotInList = isGenericPreview || bots.some((b) => b.id === previewBotId);

  return (
    <section data-testid="screen-prompts" className="space-y-4">
      <header className="flex flex-wrap items-start justify-between gap-3">
        <div>
          <h1 className="m-0 text-xl font-semibold">Prompt Studio &amp; Prompt Pack Inspector</h1>
          <p className="mt-1 text-sm" style={{ color: 'var(--hugo-ink-secondary)' }}>
            Browse slots by placement, resolve effective layers, draft and activate overrides, preview packs, and inspect past runs.
          </p>
        </div>
        <div className="flex flex-wrap items-center gap-2">
          <StatusPill tone={online ? 'ok' : 'warn'} label={online ? 'Ready' : 'Offline'} />
          <label className="flex items-center gap-1.5 text-xs">
            <span>Scope</span>
            <select
              data-testid="prompt-scope-select"
              aria-label="Prompt scope"
              value={scopeKind}
              onChange={(e) => {
                setScopeKind(e.target.value as PromptScopeKind);
                setScopeId('');
                setEditingOverrideId(null);
                setEditorOpen(false);
              }}
              className="border px-2 py-1 text-xs"
              style={{
                borderColor: 'var(--hugo-fill-border-strong)',
                backgroundColor: 'var(--hugo-fill-control)',
                color: 'var(--hugo-ink-primary)',
                borderRadius: 'var(--hugo-radius-sm)',
              }}
            >
              {SCOPE_OPTIONS.map((scope) => (
                <option key={scope} value={scope}>
                  {scope}
                </option>
              ))}
            </select>
          </label>
          {scopeKind !== 'account' && (
            <Input
              data-testid="prompt-scope-id-input"
              aria-label="Scope ID"
              placeholder={scopeKind === 'task' ? 'task slug' : `${scopeKind} ULID`}
              value={scopeId}
              onChange={(e) => setScopeId(e.target.value)}
              className="w-56"
            />
          )}
        </div>
      </header>

      {canReadRun && (
        <Card>
          <CardContent className="flex flex-wrap items-center gap-2 py-3">
            <Input
              data-testid="prompt-pack-run-id"
              aria-label="Run ID for prompt pack"
              placeholder="Run ULID (26 chars)"
              value={runIdInput}
              onChange={(e) => setRunIdInput(e.target.value)}
              className="w-64"
            />
            <Button
              data-testid="prompt-pack-open"
              variant="outline"
              size="sm"
              disabled={!isUlid(runIdInput)}
              onClick={() => {
                if (isUlid(runIdInput)) {
                  setInspectingRunId(runIdInput.trim());
                }
              }}
            >
              Inspect Run Prompt Pack
            </Button>
          </CardContent>
        </Card>
      )}

      {inspectingRunId && (
        <PromptPackInspector
          runId={inspectingRunId}
          onClose={() => setInspectingRunId(null)}
        />
      )}

      {statusMessage && (
        <div
          role="status"
          data-testid="prompt-status-banner"
          className="border px-3 py-2 text-sm"
          style={{
            borderColor: 'var(--hugo-status-ok)',
            backgroundColor: 'var(--hugo-status-ok-surface)',
            borderRadius: 'var(--hugo-radius-md)',
          }}
        >
          {statusMessage}
        </div>
      )}

      {validationError && (
        <div
          role="alert"
          data-testid="prompt-validation-error"
          className="border px-3 py-2 text-sm"
          style={{
            borderColor: 'var(--hugo-status-error)',
            backgroundColor: 'var(--hugo-status-error-surface)',
            color: 'var(--hugo-status-error)',
            borderRadius: 'var(--hugo-radius-md)',
          }}
        >
          {validationError}
        </div>
      )}

      <ScreenState
        state={lifecycle}
        emptyTitle="No prompt slots available"
        emptyDescription="The prompt slot catalog returned no entries."
        errorMessage={slotsQuery.error instanceof Error ? slotsQuery.error.message : 'Unable to load prompt slots.'}
        onRetry={() => void slotsQuery.refetch()}
      >
        <div className="grid grid-cols-1 gap-4 lg:grid-cols-3">
          {/* Slot catalog grouped by placement */}
          <Card className="lg:col-span-1">
            <CardHeader>
              <CardTitle>Slot Catalog</CardTitle>
              <CardDescription>Grouped by prompt placement</CardDescription>
            </CardHeader>
            <CardContent className="space-y-4">
              {groupedSlots.map((group) => (
                <div key={group.placement} className="space-y-1.5">
                  <div
                    className="text-xs font-semibold uppercase tracking-wide"
                    style={{ color: 'var(--hugo-ink-muted)' }}
                  >
                    {placementLabel(group.placement)}
                  </div>
                  <ul className="m-0 list-none space-y-1 p-0">
                    {group.items.map((slot) => {
                      const selected = activeSlot?.id === slot.id;
                      return (
                        <li key={slot.id}>
                          <button
                            type="button"
                            data-testid="prompt-slot-row"
                            data-slot-id={slot.id}
                            onClick={() => handleSelectSlot(slot)}
                            className="hugo-focus-ring hugo-transition flex w-full cursor-pointer items-center justify-between gap-2 border px-2.5 py-2 text-left text-sm"
                            style={{
                              borderColor: selected
                                ? 'var(--hugo-identity-teal)'
                                : 'var(--hugo-fill-border)',
                              backgroundColor: selected
                                ? 'var(--hugo-fill-control)'
                                : 'transparent',
                              borderRadius: 'var(--hugo-radius-sm)',
                            }}
                          >
                            <span className="font-mono text-xs">{slot.id}</span>
                            {slot.locked && (
                              <StatusPill tone="warn" label="Locked by platform" />
                            )}
                          </button>
                        </li>
                      );
                    })}
                  </ul>
                </div>
              ))}
            </CardContent>
          </Card>

          {/* Slot detail, effective chain, editor, revisions, and preview */}
          <div className="space-y-4 lg:col-span-2">
            {activeSlot && (
              <Card data-testid="prompt-slot-detail">
                <CardHeader>
                  <div className="flex flex-wrap items-center justify-between gap-2">
                    <div>
                      <CardTitle className="font-mono">{activeSlot.id}</CardTitle>
                      <CardDescription>
                        Stage: {activeSlot.stage} · Placement: {activeSlot.placement}
                        {activeSlot.max_bytes !== undefined ? ` · Max ${activeSlot.max_bytes} B` : ''}
                      </CardDescription>
                    </div>
                    <div className="flex flex-wrap items-center gap-2">
                      {activeSlot.locked && (
                        <StatusPill
                          data-testid="prompt-slot-locked-badge"
                          tone="warn"
                          label="Locked by platform"
                        />
                      )}
                      {canCreateOrEditSlot && (
                        <Button
                          data-testid="prompt-override-new"
                          variant="primary"
                          size="sm"
                          onClick={handleOpenNewDraft}
                        >
                          {activeSlot.locked ? 'Append override' : 'New draft override'}
                        </Button>
                      )}
                      {canPlatformAdmin && (
                        <Button
                          data-testid="prompt-platform-edit"
                          variant="outline"
                          size="sm"
                          onClick={() => {
                            const existingPlatform = (platformOverridesQuery.data ?? []).find(
                              (o) => o.slot_id === activeSlot.id,
                            );
                            setPlatformTemplate(
                              existingPlatform?.template ?? activeSlot.default_template ?? '',
                            );
                            setPlatformNote(existingPlatform?.note ?? '');
                            setPlatformEditorOpen((prev) => !prev);
                          }}
                        >
                          Edit platform default
                        </Button>
                      )}
                    </div>
                  </div>
                </CardHeader>

                <CardContent className="space-y-4">
                  {/* Whitelisted variables */}
                  {activeSlot.vars && activeSlot.vars.length > 0 && (
                    <div className="space-y-1.5">
                      <div className="text-xs font-semibold">Allowed Variables</div>
                      <div className="flex flex-wrap gap-1.5">
                        {activeSlot.vars.map((v) => (
                          <button
                            key={v.name}
                            type="button"
                            disabled={!editorOpen}
                            onClick={() => {
                              const cleanName = v.name.replace(/^\./, '');
                              const expr =
                                v.trust === 'untrusted'
                                  ? `{{ fence .${cleanName} "${cleanName}" }}`
                                  : `{{ .${cleanName} }}`;
                              setDraftTemplate((prev) => `${prev}${expr}`);
                            }}
                            className="border px-2 py-0.5 font-mono text-xs"
                            style={{
                              borderColor: 'var(--hugo-fill-border-strong)',
                              borderRadius: 'var(--hugo-radius-sm)',
                            }}
                          >
                            {v.name} ({v.type}, {v.trust})
                          </button>
                        ))}
                      </div>
                    </div>
                  )}

                  {/* Default / Effective template */}
                  <div className="space-y-1.5">
                    <div className="flex items-center justify-between">
                      <span className="text-xs font-semibold">Effective Layer Chain</span>
                      {effectiveQuery.data?.checksum && (
                        <span className="font-mono text-xs" style={{ color: 'var(--hugo-ink-muted)' }}>
                          sha: {effectiveQuery.data.checksum.slice(0, 12)}
                        </span>
                      )}
                    </div>
                    {effectiveQuery.data?.layers && effectiveQuery.data.layers.length > 0 ? (
                      <ul className="m-0 list-none space-y-1 p-0" data-testid="prompt-effective-layers">
                        {effectiveQuery.data.layers.map((layer, idx) => (
                          <li
                            key={`${layer.override_id}-${idx}`}
                            className="flex flex-wrap items-center justify-between gap-2 border px-2.5 py-1.5 text-xs"
                            style={{
                              borderColor: 'var(--hugo-fill-border)',
                              borderRadius: 'var(--hugo-radius-sm)',
                            }}
                          >
                            <span className="font-mono">
                              {layer.level} · {layer.override_id}
                            </span>
                            <div className="flex items-center gap-1.5">
                              <StatusPill tone="info" label={layer.mode} />
                              {layer.version !== undefined && (
                                <StatusPill tone="idle" label={`v${layer.version}`} />
                              )}
                            </div>
                          </li>
                        ))}
                      </ul>
                    ) : (
                      <p className="m-0 text-xs" style={{ color: 'var(--hugo-ink-secondary)' }}>
                        Using shipped built-in default template.
                      </p>
                    )}

                    <textarea
                      aria-label="Effective slot template"
                      data-testid="prompt-effective-template"
                      readOnly
                      rows={4}
                      value={effectiveQuery.data?.template ?? activeSlot.default_template ?? ''}
                      className="w-full border p-2 font-mono text-xs"
                      style={{
                        borderColor: 'var(--hugo-fill-border)',
                        backgroundColor: 'var(--hugo-fill-subtle)',
                        color: 'var(--hugo-ink-primary)',
                        borderRadius: 'var(--hugo-radius-sm)',
                      }}
                    />
                  </div>

                  {/* Platform override editor (platform:admin only) */}
                  {canPlatformAdmin && platformEditorOpen && (
                    <div
                      data-testid="prompt-platform-editor"
                      className="space-y-2 border p-3"
                      style={{
                        borderColor: 'var(--hugo-status-warn)',
                        borderRadius: 'var(--hugo-radius-md)',
                      }}
                    >
                      <div className="text-xs font-semibold">Platform Default Override</div>
                      <textarea
                        aria-label="Platform override template"
                        data-testid="prompt-platform-template"
                        rows={4}
                        value={platformTemplate}
                        onChange={(e) => setPlatformTemplate(e.target.value)}
                        className="w-full border p-2 font-mono text-xs"
                        style={{
                          borderColor: 'var(--hugo-fill-border-strong)',
                          backgroundColor: 'var(--hugo-fill-control)',
                          color: 'var(--hugo-ink-primary)',
                          borderRadius: 'var(--hugo-radius-sm)',
                        }}
                      />
                      <Input
                        placeholder="Change note"
                        value={platformNote}
                        onChange={(e) => setPlatformNote(e.target.value)}
                      />
                      <div className="flex gap-2">
                        <Button
                          data-testid="prompt-platform-save"
                          variant="primary"
                          size="sm"
                          disabled={platformSaveMutation.isPending}
                          onClick={() => platformSaveMutation.mutate()}
                        >
                          Save platform default
                        </Button>
                        <Button
                          variant="ghost"
                          size="sm"
                          onClick={() => setPlatformEditorOpen(false)}
                        >
                          Cancel
                        </Button>
                      </div>
                    </div>
                  )}

                  {/* Draft editor */}
                  {canCreateOrEditSlot && editorOpen && (
                    <div
                      data-testid="prompt-override-editor"
                      className="space-y-3 border p-3"
                      style={{
                        borderColor: 'var(--hugo-fill-border-strong)',
                        borderRadius: 'var(--hugo-radius-md)',
                      }}
                    >
                      <div className="flex flex-wrap items-center justify-between gap-2">
                        <span className="text-sm font-medium">
                          {editingOverrideId ? 'Edit Draft Override' : 'New Draft Override'} ({scopeKind}
                          {scopeId ? `:${scopeId}` : ''})
                        </span>
                        <label className="flex items-center gap-1.5 text-xs">
                          <span>Mode</span>
                          <select
                            data-testid="prompt-override-mode"
                            aria-label="Override merge mode"
                            value={activeSlot.locked ? 'append' : draftMode}
                            onChange={(e) => setDraftMode(e.target.value as PromptMergeMode)}
                            className="border px-2 py-1 text-xs"
                            style={{
                              borderColor: 'var(--hugo-fill-border-strong)',
                              backgroundColor: 'var(--hugo-fill-control)',
                              color: 'var(--hugo-ink-primary)',
                              borderRadius: 'var(--hugo-radius-sm)',
                            }}
                          >
                            {allowedModes.map((mode) => (
                              <option key={mode} value={mode}>
                                {mode}
                              </option>
                            ))}
                          </select>
                        </label>
                      </div>

                      <textarea
                        aria-label="Draft override template"
                        data-testid="prompt-override-template"
                        rows={5}
                        value={draftTemplate}
                        onChange={(e) => setDraftTemplate(e.target.value)}
                        className="w-full border p-2 font-mono text-xs"
                        style={{
                          borderColor: 'var(--hugo-fill-border-strong)',
                          backgroundColor: 'var(--hugo-fill-control)',
                          color: 'var(--hugo-ink-primary)',
                          borderRadius: 'var(--hugo-radius-sm)',
                        }}
                      />

                      <Input
                        data-testid="prompt-override-note"
                        aria-label="Override note"
                        placeholder="Optional change note"
                        value={draftNote}
                        onChange={(e) => setDraftNote(e.target.value)}
                      />

                      <div className="flex flex-wrap items-center gap-2">
                        <Button
                          data-testid="prompt-override-save"
                          variant="primary"
                          size="sm"
                          disabled={
                            saveDraftMutation.isPending ||
                            (scopeKind !== 'account' && !scopeId.trim())
                          }
                          onClick={() => saveDraftMutation.mutate()}
                        >
                          {saveDraftMutation.isPending ? 'Saving…' : 'Save draft'}
                        </Button>
                        {editingOverrideId && (
                          <Button
                            data-testid="prompt-override-activate"
                            variant="outline"
                            size="sm"
                            disabled={activateMutation.isPending}
                            onClick={() => activateMutation.mutate(editingOverrideId)}
                          >
                            Activate
                          </Button>
                        )}
                        {editingOverrideId && (
                          <Button
                            data-testid="prompt-override-archive"
                            variant="danger"
                            size="sm"
                            onClick={() => {
                              setArchiveTargetId(editingOverrideId);
                              setArchiveConfirmOpen(true);
                            }}
                          >
                            Archive
                          </Button>
                        )}
                      </div>
                    </div>
                  )}

                  {/* Existing overrides & quick actions when editor closed */}
                  {canCreateOrEditSlot && !editorOpen && currentOverride && (
                    <div className="flex flex-wrap items-center gap-2">
                      <StatusPill
                        tone={currentOverride.status === 'active' ? 'ok' : 'info'}
                        label={`${currentOverride.status} v${currentOverride.version}`}
                      />
                      {currentOverride.status === 'draft' && (
                        <Button
                          data-testid="prompt-override-activate"
                          variant="primary"
                          size="sm"
                          disabled={activateMutation.isPending}
                          onClick={() => activateMutation.mutate(currentOverride.id)}
                        >
                          Activate draft
                        </Button>
                      )}
                      <Button
                        data-testid="prompt-override-archive"
                        variant="danger"
                        size="sm"
                        onClick={() => {
                          setArchiveTargetId(currentOverride.id);
                          setArchiveConfirmOpen(true);
                        }}
                      >
                        Archive override
                      </Button>
                    </div>
                  )}

                  {/* Revision history */}
                  <div className="space-y-2">
                    <div className="text-xs font-semibold">Revisions</div>
                    {revisionsQuery.data && revisionsQuery.data.length > 0 ? (
                      <ul className="m-0 list-none space-y-1.5 p-0" data-testid="prompt-revisions-list">
                        {revisionsQuery.data.map((rev) => (
                          <li
                            key={rev.id}
                            className="flex flex-wrap items-center justify-between gap-2 border px-2.5 py-1.5 text-xs"
                            style={{
                              borderColor: 'var(--hugo-fill-border)',
                              borderRadius: 'var(--hugo-radius-sm)',
                            }}
                          >
                            <div>
                              <span className="font-mono font-medium">v{rev.version}</span>
                              {rev.mode ? ` · ${rev.mode}` : ''}
                              {rev.status ? ` · ${rev.status}` : ''}
                              {rev.actor ? ` · by ${rev.actor}` : ''}
                            </div>
                            {canCreateOrEditSlot && currentOverride && (
                              <Button
                                data-testid="prompt-override-revert"
                                variant="ghost"
                                size="sm"
                                disabled={revertMutation.isPending}
                                onClick={() =>
                                  revertMutation.mutate({
                                    overrideId: currentOverride.id,
                                    version: rev.version,
                                  })
                                }
                              >
                                Revert to v{rev.version}
                              </Button>
                            )}
                          </li>
                        ))}
                      </ul>
                    ) : (
                      <p className="m-0 text-xs" style={{ color: 'var(--hugo-ink-secondary)' }}>
                        No saved revisions yet.
                      </p>
                    )}
                  </div>
                </CardContent>
              </Card>
            )}

            {/* Preview assembly pane */}
            <Card>
              <CardHeader>
                <div className="flex flex-wrap items-center justify-between gap-2">
                  <div>
                    <CardTitle>Prompt Assembly Preview</CardTitle>
                    <CardDescription>Dry-run render across all enabled slots</CardDescription>
                  </div>
                  <div className="flex flex-wrap items-center gap-2">
                    <select
                      aria-label="Preview bot ID"
                      data-testid="prompt-preview-bot-select"
                      value={previewBotId}
                      onChange={(e) => setPreviewBotId(e.target.value)}
                      className="border px-2 py-1 text-xs"
                      style={{
                        borderColor: 'var(--hugo-fill-border-strong)',
                        backgroundColor: 'var(--hugo-fill-control)',
                        color: 'var(--hugo-ink-primary)',
                        borderRadius: 'var(--hugo-radius-sm)',
                      }}
                    >
                      <option value={GENERIC_PREVIEW_BOT_ID}>Generic (Default)</option>
                      {previewBotId && !previewBotInList && (
                        <option value={previewBotId}>{previewBotId}</option>
                      )}
                      {bots.map((bot) => (
                        <option key={bot.id} value={bot.id}>
                          {bot.name} ({bot.address ?? bot.handle ?? bot.id})
                        </option>
                      ))}
                    </select>
                    <select
                      aria-label="Preview scenario"
                      value={previewScenario}
                      onChange={(e) => setPreviewScenario(e.target.value as PromptScenario)}
                      className="border px-2 py-1 text-xs"
                      style={{
                        borderColor: 'var(--hugo-fill-border-strong)',
                        backgroundColor: 'var(--hugo-fill-control)',
                        color: 'var(--hugo-ink-primary)',
                        borderRadius: 'var(--hugo-radius-sm)',
                      }}
                    >
                      {SCENARIO_OPTIONS.map((scenario) => (
                        <option key={scenario} value={scenario}>
                          {scenario}
                        </option>
                      ))}
                    </select>
                    <Button
                      data-testid="prompt-preview-run"
                      variant="primary"
                      size="sm"
                      disabled={!canRunPreview || previewMutation.isPending}
                      onClick={() => previewMutation.mutate()}
                    >
                      {previewMutation.isPending ? 'Rendering…' : 'Preview assembly'}
                    </Button>
                  </div>
                </div>
              </CardHeader>
              <CardContent>
                {previewResult ? (
                  <div data-testid="prompt-preview-output" className="space-y-3">
                    <div className="flex flex-wrap items-center gap-2 text-xs">
                      <StatusPill tone="info" label={`Pack SHA ${previewResult.pack_sha.slice(0, 12)}`} />
                      {previewResult.total_estimated_tokens !== undefined && (
                        <StatusPill tone="idle" label={`~${previewResult.total_estimated_tokens} tokens`} />
                      )}
                      {previewResult.timezone && (
                        <StatusPill tone="idle" label={previewResult.timezone} />
                      )}
                    </div>
                    {previewResult.blocks.map((block) => (
                      <div
                        key={block.slot_id}
                        className="space-y-1 border p-2.5 text-xs"
                        style={{
                          borderColor: 'var(--hugo-fill-border)',
                          borderRadius: 'var(--hugo-radius-sm)',
                        }}
                      >
                        <div className="flex flex-wrap items-center justify-between gap-2">
                          <span className="font-mono font-medium">{block.slot_id}</span>
                          <div className="flex items-center gap-1.5">
                            <StatusPill tone="info" label={block.placement} />
                            {block.bytes !== undefined && <span>{block.bytes} B</span>}
                            {block.estimated_tokens !== undefined && (
                              <span>~{block.estimated_tokens} tok</span>
                            )}
                          </div>
                        </div>
                        {block.text !== undefined && (
                          <pre
                            className="m-0 overflow-x-auto whitespace-pre-wrap p-2 font-mono text-xs"
                            style={{ backgroundColor: 'var(--hugo-fill-subtle)' }}
                          >
                            {block.text}
                          </pre>
                        )}
                      </div>
                    ))}
                  </div>
                ) : (
                  <p className="m-0 text-xs" style={{ color: 'var(--hugo-ink-secondary)' }}>
                    Run preview assembly to inspect rendered blocks, token estimates, and pack SHA.
                  </p>
                )}
              </CardContent>
            </Card>
          </div>
        </div>
      </ScreenState>

      {/* Archive confirmation dialog */}
      <DialogRoot open={archiveConfirmOpen} onOpenChange={setArchiveConfirmOpen}>
        <DialogContent
          title="Archive prompt override?"
          description="Archiving falls back to the higher layers in the resolution chain."
          data-testid="prompt-archive-dialog"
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
              data-testid="prompt-archive-confirm"
              variant="danger"
              size="sm"
              disabled={archiveMutation.isPending}
              onClick={() => {
                if (archiveTargetId) archiveMutation.mutate(archiveTargetId);
              }}
            >
              Confirm archive
            </Button>
          </div>
        </DialogContent>
      </DialogRoot>
    </section>
  );
}
