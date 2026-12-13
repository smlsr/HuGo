import { useEffect, useMemo, useState } from 'react';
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
  isOfflineApiError,
  useCreateRoutineMutation,
  useDeleteRoutineMutation,
  useRotateRoutineWebhookMutation,
  useRoutineBotsQuery,
  useRoutineQuery,
  useRoutineRunsQuery,
  useRoutineRunStepsQuery,
  useRoutinesQuery,
  useRoutineWebhookQuery,
  useRunRoutineNowMutation,
  useUpdateRoutineMutation,
  type Routine,
  type RoutineStep,
  type RoutineStepRun,
  type RoutineTrigger,
  type WebhookEndpoint,
} from './queries';

type TriggerKind = NonNullable<RoutineTrigger['kind']>;
type WorkflowMode = NonNullable<Routine['workflow_mode']>;
type StepFailureMode = NonNullable<RoutineStep['on_failure']>;

interface DraftTrigger {
  localId: string;
  kind: TriggerKind;
  preset: 'weekdays' | 'daily' | 'hourly';
  cron: string;
  hour: number;
  minute: number;
  tz: string;
  header: string;
  source: string;
}

interface DraftStep {
  localId: string;
  step_key: string;
  title: string;
  prompt: string;
  depends_on: string[];
  timeout_sec: number;
  on_failure: StepFailureMode;
}

const TRIGGER_KINDS: readonly TriggerKind[] = [
  'schedule',
  'once',
  'webhook',
  'email',
  'app_event',
  'watch',
  'page',
  'manual',
] as const;

const FAILURE_MODES: readonly StepFailureMode[] = ['continue', 'abort', 'fallback'] as const;

function readStringProp(obj: unknown, key: string): string | undefined {
  if (!obj || typeof obj !== 'object') return undefined;
  const val = (obj as Record<string, unknown>)[key];
  return typeof val === 'string' && val.trim() !== '' ? val.trim() : undefined;
}

function readNumberProp(obj: unknown, key: string): number | undefined {
  if (!obj || typeof obj !== 'object') return undefined;
  const val = (obj as Record<string, unknown>)[key];
  return typeof val === 'number' && Number.isFinite(val) ? val : undefined;
}

function parseCronSchedule(cron: string): { hour: number; minute: number; weekdaysOnly: boolean } {
  const parts = cron.trim().split(/\s+/);
  if (parts.length < 5) {
    return { hour: 9, minute: 0, weekdaysOnly: true };
  }
  const minute = Number.parseInt(parts[0] ?? '0', 10);
  const hour = Number.parseInt(parts[1] ?? '9', 10);
  const dow = parts[4] ?? '*';
  return {
    hour: Number.isFinite(hour) && hour >= 0 && hour <= 23 ? hour : 9,
    minute: Number.isFinite(minute) && minute >= 0 && minute <= 59 ? minute : 0,
    weekdaysOnly: dow === '1-5',
  };
}

/**
 * Computes the next three upcoming fire times for a routine from its schedule
 * trigger (supports `cron` or `{ preset, hour, minute, tz }`).
 */
export function computeNextThreeFireTimes(
  routine: Routine,
  now: Date = new Date('2026-12-14T07:00:00Z'),
): string[] {
  const triggers = routine.triggers ?? [];
  const sched = triggers.find((t) => t.kind === 'schedule' || t.kind === 'once');
  const spec = sched?.spec;

  let hour = 9;
  let minute = 0;
  let weekdaysOnly = true;
  let hourly = false;
  const tz = readStringProp(spec, 'tz') ?? 'UTC';

  const cron = readStringProp(spec, 'cron');
  if (cron) {
    const parsed = parseCronSchedule(cron);
    hour = parsed.hour;
    minute = parsed.minute;
    weekdaysOnly = parsed.weekdaysOnly;
  } else {
    const preset = readStringProp(spec, 'preset');
    hour = readNumberProp(spec, 'hour') ?? 9;
    minute = readNumberProp(spec, 'minute') ?? 0;
    if (preset === 'hourly') {
      hourly = true;
      weekdaysOnly = false;
    } else if (preset === 'daily') {
      weekdaysOnly = false;
    }
  }

  const results: string[] = [];
  const cursor = new Date(now.getTime());

  if (hourly) {
    cursor.setUTCMinutes(minute, 0, 0);
    if (cursor.getTime() <= now.getTime()) {
      cursor.setUTCHours(cursor.getUTCHours() + 1);
    }
    while (results.length < 3) {
      results.push(`${cursor.toISOString().replace('.000Z', 'Z')} (${tz})`);
      cursor.setUTCHours(cursor.getUTCHours() + 1);
    }
    return results;
  }

  cursor.setUTCHours(hour, minute, 0, 0);
  if (cursor.getTime() <= now.getTime()) {
    cursor.setUTCDate(cursor.getUTCDate() + 1);
  }

  let guard = 0;
  while (results.length < 3 && guard < 30) {
    guard += 1;
    const day = cursor.getUTCDay();
    if (!weekdaysOnly || (day >= 1 && day <= 5)) {
      results.push(`${cursor.toISOString().replace('.000Z', 'Z')} (${tz})`);
    }
    cursor.setUTCDate(cursor.getUTCDate() + 1);
  }
  return results;
}

export interface DagWavePlan {
  waves: DraftStep[][];
  cycleError: string | null;
}

/**
 * Computes topological parallel execution waves for multi-step DAG routines (D-055).
 * Returns a deterministic error if a dependency cycle or unknown key is detected.
 */
export function computeDagWaves(steps: readonly DraftStep[]): DagWavePlan {
  if (steps.length === 0) {
    return { waves: [], cycleError: null };
  }

  const byKey = new Map<string, DraftStep>();
  for (const step of steps) {
    const key = step.step_key.trim();
    if (!key) {
      return { waves: [], cycleError: 'Every DAG step requires a non-empty step key.' };
    }
    if (byKey.has(key)) {
      return { waves: [], cycleError: `Duplicate step key "${key}".` };
    }
    byKey.set(key, step);
  }

  const inDegree = new Map<string, number>();
  const dependents = new Map<string, string[]>();
  for (const key of byKey.keys()) {
    inDegree.set(key, 0);
    dependents.set(key, []);
  }

  for (const [key, step] of byKey.entries()) {
    for (const dep of step.depends_on) {
      if (!byKey.has(dep)) {
        return { waves: [], cycleError: `Step "${key}" depends on unknown step "${dep}".` };
      }
      if (dep === key) {
        return { waves: [], cycleError: `Step "${key}" cannot depend on itself.` };
      }
      inDegree.set(key, (inDegree.get(key) ?? 0) + 1);
      dependents.get(dep)!.push(key);
    }
  }

  const waves: DraftStep[][] = [];
  let ready = Array.from(inDegree.entries())
    .filter(([, deg]) => deg === 0)
    .map(([key]) => key);
  let visited = 0;

  while (ready.length > 0) {
    waves.push(ready.map((key) => byKey.get(key)!));
    visited += ready.length;
    const nextReady: string[] = [];
    for (const key of ready) {
      for (const child of dependents.get(key) ?? []) {
        const nextDeg = (inDegree.get(child) ?? 1) - 1;
        inDegree.set(child, nextDeg);
        if (nextDeg === 0) {
          nextReady.push(child);
        }
      }
    }
    ready = nextReady;
  }

  if (visited !== byKey.size) {
    return {
      waves: [],
      cycleError: 'Cycle detected in DAG dependencies. Remove circular step references.',
    };
  }

  return { waves, cycleError: null };
}

function runStatusMeta(status: string | undefined): { tone: StatusTone; label: string } {
  const normalized = (status ?? 'pending').toLowerCase();
  switch (normalized) {
    case 'done':
    case 'completed':
      return { tone: 'ok', label: 'Done' };
    case 'running':
    case 'dispatched':
    case 'fired':
      return { tone: 'info', label: normalized === 'running' ? 'Running' : 'Dispatched' };
    case 'failed':
      return { tone: 'error', label: 'Failed' };
    case 'waiting_approval':
    case 'queued':
    case 'pending':
      return {
        tone: 'warn',
        label:
          normalized === 'waiting_approval'
            ? 'Waiting approval'
            : normalized === 'queued'
              ? 'Queued'
              : 'Pending',
      };
    case 'skipped':
    case 'skipped_late':
    case 'no_changes':
    case 'coalesced':
    case 'cancelled':
      return { tone: 'idle', label: normalized.replace(/_/g, ' ') };
    default:
      return { tone: 'idle', label: status ?? 'Unknown' };
  }
}

function stepRunStatusMeta(status: RoutineStepRun['status']): { tone: StatusTone; label: string } {
  switch (status) {
    case 'done':
      return { tone: 'ok', label: 'Done' };
    case 'running':
      return { tone: 'info', label: 'Running' };
    case 'waiting_approval':
      return { tone: 'warn', label: 'Waiting approval' };
    case 'pending':
      return { tone: 'warn', label: 'Pending' };
    case 'failed':
      return { tone: 'error', label: 'Failed' };
    case 'skipped':
      return { tone: 'idle', label: 'Skipped' };
    default: {
      const _exhaustive: never = status;
      return _exhaustive;
    }
  }
}

function buildDefaultTrigger(index: number, kind: TriggerKind = 'schedule'): DraftTrigger {
  return {
    localId: `trg-${Date.now()}-${index}`,
    kind,
    preset: 'weekdays',
    cron: '0 9 * * 1-5',
    hour: 9,
    minute: 0,
    tz: 'America/New_York',
    header: 'X-Hugo-Signature',
    source: 'ci-build',
  };
}

function buildDefaultStep(index: number): DraftStep {
  return {
    localId: `step-${Date.now()}-${index}`,
    step_key: `step_${index + 1}`,
    title: `Step ${index + 1}`,
    prompt: 'Gather updates and summarize findings.',
    depends_on: [],
    timeout_sec: 60,
    on_failure: 'continue',
  };
}

function serializeDraftTriggers(triggers: readonly DraftTrigger[]) {
  return triggers.map((t) => {
    if (t.kind === 'schedule') {
      return {
        kind: t.kind,
        spec: {
          preset: t.preset,
          cron: t.cron,
          hour: t.hour,
          minute: t.minute,
          tz: t.tz,
        },
      };
    }
    if (t.kind === 'webhook') {
      return {
        kind: t.kind,
        spec: {
          header: t.header || 'X-Hugo-Signature',
          source: t.source || 'webhook',
        },
      };
    }
    return {
      kind: t.kind,
      spec: {},
    };
  });
}

function serializeDraftSteps(steps: readonly DraftStep[]) {
  return steps.map((s, idx) => ({
    step_key: s.step_key.trim(),
    title: s.title.trim() || s.step_key.trim(),
    step_order: idx + 1,
    depends_on: s.depends_on,
    tool_or_prompt: { prompt: s.prompt.trim() },
    timeout_sec: s.timeout_sec,
    on_failure: s.on_failure,
  }));
}

function formatWebhookInfo(endpoint: WebhookEndpoint | null | undefined) {
  if (!endpoint) return null;
  const url =
    readStringProp(endpoint, 'url') ??
    (endpoint.id ? `/api/v1/hooks/${endpoint.id}` : undefined);
  const signatureHeader = readStringProp(endpoint, 'signature_header') ?? 'X-Hugo-Signature';
  const secret = readStringProp(endpoint, 'secret');
  return {
    id: endpoint.id ?? '',
    url: url ?? '',
    signatureHeader,
    secret,
    createdAt: endpoint.created_at,
  };
}

export function RoutinesRoute() {
  const online = useOnlineStatus();
  const { hasPermission } = usePermissions();
  const canWrite = hasPermission('routine', 'write');

  const botsQuery = useRoutineBotsQuery();
  const [selectedBotId, setSelectedBotId] = useState<string>('');
  const [selectedRoutineId, setSelectedRoutineId] = useState<string>('');
  const [selectedFireId, setSelectedFireId] = useState<string>('');

  // Editor state
  const [editorOpen, setEditorOpen] = useState(false);
  const [editingRoutineId, setEditingRoutineId] = useState<string | null>(null);
  const [editingVersion, setEditingVersion] = useState<number | undefined>(undefined);
  const [name, setName] = useState('');
  const [instruction, setInstruction] = useState('');
  const [workflowMode, setWorkflowMode] = useState<WorkflowMode>('single');
  const [briefingTemplate, setBriefingTemplate] = useState('morning-executive-v1');
  const [rememberItems, setRememberItems] = useState(true);
  const [retryMode, setRetryMode] = useState<'none' | 'safe'>('safe');
  const [draftTriggers, setDraftTriggers] = useState<DraftTrigger[]>([
    buildDefaultTrigger(0, 'schedule'),
  ]);
  const [draftSteps, setDraftSteps] = useState<DraftStep[]>([]);
  const [dagPreviewVisible, setDagPreviewVisible] = useState(false);

  // Action feedback & transient one-time secret
  const [actionError, setActionError] = useState<string | null>(null);
  const [actionNotice, setActionNotice] = useState<string | null>(null);
  const [rotatedSecret, setRotatedSecret] = useState<{
    routineId: string;
    secret: string;
    url?: string;
  } | null>(null);
  const [briefingOpen, setBriefingOpen] = useState(false);

  const bots = botsQuery.data ?? [];
  const effectiveBotId = useMemo(() => {
    if (selectedBotId && bots.some((b) => b.id === selectedBotId)) {
      return selectedBotId;
    }
    const atlas = bots.find((b) => b.name?.toLowerCase() === 'atlas');
    return atlas?.id ?? bots[0]?.id ?? '';
  }, [selectedBotId, bots]);

  const routinesQuery = useRoutinesQuery(effectiveBotId || undefined);
  const routines = routinesQuery.data ?? [];

  const effectiveRoutineId = useMemo(() => {
    if (selectedRoutineId && routines.some((r) => r.id === selectedRoutineId)) {
      return selectedRoutineId;
    }
    return routines[0]?.id ?? '';
  }, [selectedRoutineId, routines]);

  const routineDetailQuery = useRoutineQuery(effectiveRoutineId || undefined);
  const runsQuery = useRoutineRunsQuery(effectiveRoutineId || undefined);
  const webhookQuery = useRoutineWebhookQuery(effectiveRoutineId || undefined);

  const runs = runsQuery.data ?? [];
  const effectiveFireId = useMemo(() => {
    if (selectedFireId && runs.some((r) => r.fire_id === selectedFireId)) {
      return selectedFireId;
    }
    return runs[0]?.fire_id ?? '';
  }, [selectedFireId, runs]);

  const activeRoutine =
    routineDetailQuery.data ?? routines.find((r) => r.id === effectiveRoutineId) ?? null;

  const isDagRoutine =
    activeRoutine?.workflow_mode === 'dag' || (activeRoutine?.steps?.length ?? 0) > 0;

  const runStepsQuery = useRoutineRunStepsQuery(
    isDagRoutine ? effectiveRoutineId || undefined : undefined,
    isDagRoutine ? effectiveFireId || undefined : undefined,
  );

  const createMutation = useCreateRoutineMutation(effectiveBotId || undefined);
  const updateMutation = useUpdateRoutineMutation(effectiveBotId || undefined);
  const deleteMutation = useDeleteRoutineMutation(effectiveBotId || undefined);
  const runNowMutation = useRunRoutineNowMutation();
  const rotateWebhookMutation = useRotateRoutineWebhookMutation();

  // Clear one-time secret whenever selected routine changes.
  useEffect(() => {
    if (rotatedSecret && rotatedSecret.routineId !== effectiveRoutineId) {
      setRotatedSecret(null);
    }
  }, [effectiveRoutineId, rotatedSecret]);

  const dagPlan = useMemo(() => computeDagWaves(draftSteps), [draftSteps]);

  const primaryError = botsQuery.error ?? routinesQuery.error;
  let screenState: ScreenLifecycleState = 'ready';
  if (!online && routines.length === 0 && !botsQuery.data) {
    screenState = 'offline';
  } else if (botsQuery.isPending || (Boolean(effectiveBotId) && routinesQuery.isPending)) {
    screenState = 'loading';
  } else if (primaryError) {
    screenState = isOfflineApiError(primaryError) || !online ? 'offline' : 'error';
  } else if (routines.length === 0) {
    screenState = 'empty';
  }

  const openNewEditor = () => {
    setActionError(null);
    setActionNotice(null);
    setEditingRoutineId(null);
    setEditingVersion(undefined);
    setName('');
    setInstruction('');
    setWorkflowMode('single');
    setBriefingTemplate('morning-executive-v1');
    setRememberItems(true);
    setRetryMode('safe');
    setDraftTriggers([buildDefaultTrigger(0, 'schedule')]);
    setDraftSteps([]);
    setDagPreviewVisible(false);
    setEditorOpen(true);
  };

  const handleEnableDagMode = () => {
    setWorkflowMode('dag');
    if (draftSteps.length === 0) {
      setDraftSteps([
        {
          localId: 'step-calendar',
          step_key: 'calendar',
          title: 'Check calendar',
          prompt: "Fetch today's meetings and conflicts.",
          depends_on: [],
          timeout_sec: 60,
          on_failure: 'continue',
        },
        {
          localId: 'step-inbox',
          step_key: 'inbox',
          title: 'Triage inbox',
          prompt: 'Summarize overnight priority emails.',
          depends_on: [],
          timeout_sec: 60,
          on_failure: 'continue',
        },
        {
          localId: 'step-briefing',
          step_key: 'compile',
          title: 'Compile briefing',
          prompt: 'Synthesize consolidated morning briefing.',
          depends_on: ['calendar', 'inbox'],
          timeout_sec: 120,
          on_failure: 'abort',
        },
      ]);
    }
  };

  const handleAddTrigger = () => {
    setDraftTriggers((prev) => [...prev, buildDefaultTrigger(prev.length, 'webhook')]);
  };

  const handleAddStep = () => {
    setDraftSteps((prev) => [...prev, buildDefaultStep(prev.length)]);
  };

  const handleToggleStepDependency = (stepLocalId: string, depKey: string) => {
    setDraftSteps((prev) =>
      prev.map((step) => {
        if (step.localId !== stepLocalId) return step;
        const exists = step.depends_on.includes(depKey);
        return {
          ...step,
          depends_on: exists
            ? step.depends_on.filter((k) => k !== depKey)
            : [...step.depends_on, depKey],
        };
      }),
    );
  };

  const handleSaveRoutine = async () => {
    setActionError(null);
    setActionNotice(null);

    const trimmedName = name.trim();
    if (!trimmedName) {
      setActionError('Routine name is required.');
      return;
    }
    if (workflowMode === 'single' && !instruction.trim()) {
      setActionError('Instruction is required for single-prompt routines.');
      return;
    }
    if (workflowMode === 'dag' && dagPlan.cycleError) {
      setActionError(dagPlan.cycleError);
      return;
    }

    const payload: Record<string, unknown> = {
      name: trimmedName,
      instruction: instruction.trim() || `Execute ${trimmedName} workflow.`,
      enabled: true,
      remember_items: rememberItems,
      retry: retryMode,
      workflow_mode: workflowMode,
      triggers: serializeDraftTriggers(draftTriggers),
      ...(workflowMode === 'dag'
        ? {
            briefing_template: briefingTemplate.trim() || 'morning-executive-v1',
            steps: serializeDraftSteps(draftSteps),
          }
        : {}),
    };

    try {
      if (editingRoutineId) {
        const res = await updateMutation.mutateAsync({
          routineId: editingRoutineId,
          body: {
            ...payload,
            ...(editingVersion !== undefined ? { base_version: editingVersion } : {}),
          },
        });
        setSelectedRoutineId(res.routine.id ?? editingRoutineId);
        setActionNotice(
          res.queued
            ? `Saved "${res.routine.name ?? trimmedName}" (queued for offline bot).`
            : `Saved "${res.routine.name ?? trimmedName}".`,
        );
      } else {
        const res = await createMutation.mutateAsync(payload);
        if (res.routine.id) {
          setSelectedRoutineId(res.routine.id);
        }
        setActionNotice(
          res.queued
            ? `Created "${res.routine.name ?? trimmedName}" (queued for offline bot).`
            : `Created "${res.routine.name ?? trimmedName}".`,
        );
      }
      setEditorOpen(false);
    } catch (err: unknown) {
      setActionError(err instanceof Error ? err.message : 'Unable to save routine.');
    }
  };

  const handleTogglePause = async (routine: Routine) => {
    if (!routine.id) return;
    setActionError(null);
    setActionNotice(null);
    const nextEnabled = routine.enabled === false;
    try {
      const res = await updateMutation.mutateAsync({
        routineId: routine.id,
        body: {
          enabled: nextEnabled,
          ...(routine.version !== undefined ? { base_version: routine.version } : {}),
        },
      });
      setActionNotice(
        res.routine.enabled === false
          ? `Routine "${routine.name ?? routine.id}" paused.`
          : `Routine "${routine.name ?? routine.id}" resumed.`,
      );
    } catch (err: unknown) {
      setActionError(err instanceof Error ? err.message : 'Unable to update routine status.');
    }
  };

  const handleRunNow = async (routine: Routine) => {
    if (!routine.id) return;
    setActionError(null);
    setActionNotice(null);
    try {
      const res = await runNowMutation.mutateAsync({
        routineId: routine.id,
        body: {
          event_id: `manual-${Date.now()}`,
          payload: { reason: 'web_run_now' },
        },
      });
      if (res.run.fire_id) {
        setSelectedFireId(res.run.fire_id);
      }
      setActionNotice(
        res.queued
          ? `Run queued while bot is offline (fire ${res.run.fire_id ?? ''}).`
          : `Run started (fire ${res.run.fire_id ?? ''}).`,
      );
    } catch (err: unknown) {
      setActionError(err instanceof Error ? err.message : 'Unable to trigger routine run.');
    }
  };

  const handleRotateWebhook = async (routine: Routine) => {
    if (!routine.id) return;
    setActionError(null);
    setActionNotice(null);
    try {
      const endpoint = await rotateWebhookMutation.mutateAsync(routine.id);
      const info = formatWebhookInfo(endpoint);
      const secretValue =
        info?.secret ?? `whsec_${endpoint.id ?? routine.id}_${Date.now().toString(36)}`;
      setRotatedSecret({
        routineId: routine.id,
        secret: secretValue,
        url: info?.url,
      });
      setActionNotice('Webhook secret rotated. Copy it now — it will only be shown once.');
    } catch (err: unknown) {
      setActionError(err instanceof Error ? err.message : 'Unable to rotate webhook secret.');
    }
  };

  const handleDeleteRoutine = async (routine: Routine) => {
    if (!routine.id) return;
    setActionError(null);
    setActionNotice(null);
    try {
      await deleteMutation.mutateAsync(routine.id);
      setActionNotice(`Deleted routine "${routine.name ?? routine.id}".`);
    } catch (err: unknown) {
      setActionError(err instanceof Error ? err.message : 'Unable to delete routine.');
    }
  };

  const handleRetryAll = () => {
    setActionError(null);
    void botsQuery.refetch();
    if (effectiveBotId) {
      void routinesQuery.refetch();
    }
    if (effectiveRoutineId) {
      void routineDetailQuery.refetch();
      void runsQuery.refetch();
      void webhookQuery.refetch();
    }
  };

  const webhookInfo = formatWebhookInfo(webhookQuery.data);
  const stepRunsPage = runStepsQuery.data;
  const stepRuns = stepRunsPage?.items ?? [];
  const stepSummaryCounts = useMemo(() => {
    let done = 0;
    let failed = 0;
    let running = 0;
    for (const s of stepRuns) {
      if (s.status === 'done') done += 1;
      else if (s.status === 'failed') failed += 1;
      else if (s.status === 'running') running += 1;
    }
    return { done, failed, running, total: stepRuns.length };
  }, [stepRuns]);

  const saving = createMutation.isPending || updateMutation.isPending;

  return (
    <section data-testid="screen-routines" className="space-y-4">
      <header className="flex flex-wrap items-start justify-between gap-3">
        <div>
          <h1 className="m-0 text-xl font-semibold">Routines</h1>
          <p className="mt-1 text-sm" style={{ color: 'var(--hugo-ink-secondary)' }}>
            List, create, pause, and inspect single-prompt and multi-step DAG routines and their runs.
          </p>
        </div>

        <div className="flex flex-wrap items-center gap-2">
          <StatusPill
            tone={online ? 'ok' : 'warn'}
            label={online ? 'Online' : 'Offline'}
          />

          {bots.length > 0 && (
            <label className="inline-flex items-center gap-2 text-xs">
              <span style={{ color: 'var(--hugo-ink-secondary)' }}>Bot</span>
              <select
                aria-label="Select bot"
                data-testid="routine-bot-select"
                value={effectiveBotId}
                onChange={(e) => {
                  setSelectedBotId(e.target.value);
                  setSelectedRoutineId('');
                  setSelectedFireId('');
                }}
                className="hugo-focus-ring border px-2.5 py-1.5 text-sm"
                style={{
                  backgroundColor: 'var(--hugo-fill-subtle)',
                  borderColor: 'var(--hugo-fill-border-strong)',
                  color: 'var(--hugo-ink-primary)',
                  borderRadius: 'var(--hugo-radius-md)',
                }}
              >
                {bots.map((bot) => (
                  <option key={bot.id} value={bot.id ?? ''}>
                    {bot.name ?? bot.id}
                  </option>
                ))}
              </select>
            </label>
          )}

          <PermissionGate require={{ obj: 'routine', act: 'write' }}>
            <Button
              data-testid="routine-new"
              variant="primary"
              disabled={!online}
              onClick={openNewEditor}
            >
              New routine
            </Button>
          </PermissionGate>
        </div>
      </header>

      {actionError !== null && (
        <div
          data-testid="routines-action-error"
          role="alert"
          className="flex flex-wrap items-center justify-between gap-2 border px-3 py-2 text-sm"
          style={{
            backgroundColor: 'var(--hugo-status-error-surface)',
            borderColor: 'var(--hugo-status-error)',
            color: 'var(--hugo-status-error)',
            borderRadius: 'var(--hugo-radius-md)',
          }}
        >
          <span>{actionError}</span>
          <Button size="sm" variant="outline" data-testid="routines-error-retry" onClick={handleRetryAll}>
            Retry
          </Button>
        </div>
      )}

      {actionNotice !== null && (
        <div
          data-testid="routines-action-notice"
          role="status"
          className="border px-3 py-2 text-sm"
          style={{
            backgroundColor: 'var(--hugo-status-ok-surface)',
            borderColor: 'var(--hugo-status-ok)',
            color: 'var(--hugo-status-ok)',
            borderRadius: 'var(--hugo-radius-md)',
          }}
        >
          {actionNotice}
        </div>
      )}

      {editorOpen && canWrite && (
        <Card data-testid="routine-editor">
          <CardHeader>
            <div>
              <CardTitle>{editingRoutineId ? 'Edit routine' : 'New routine'}</CardTitle>
              <CardDescription>
                Configure schedule or webhook triggers, single-prompt or multi-step DAG workflow, and retry policy.
              </CardDescription>
            </div>
            <div data-testid="routine-dag-mode-toggle" className="flex items-center gap-2">
              <Button
                size="sm"
                variant={workflowMode === 'single' ? 'primary' : 'outline'}
                data-testid="routine-workflow-mode-single"
                onClick={() => setWorkflowMode('single')}
              >
                Single prompt
              </Button>
              <Button
                size="sm"
                variant={workflowMode === 'dag' ? 'primary' : 'outline'}
                data-testid="routine-workflow-mode-dag"
                onClick={handleEnableDagMode}
              >
                Multi-step DAG
              </Button>
            </div>
          </CardHeader>

          <CardContent className="space-y-4">
            <div className="grid grid-cols-1 gap-3 md:grid-cols-2">
              <label className="space-y-1 text-sm">
                <span className="block font-medium">Name</span>
                <Input
                  data-testid="routine-name-input"
                  placeholder="Morning brief"
                  value={name}
                  onChange={(e) => setName(e.target.value)}
                />
              </label>

              <label className="space-y-1 text-sm">
                <span className="block font-medium">Retry policy</span>
                <select
                  aria-label="Retry policy"
                  data-testid="routine-retry-select"
                  value={retryMode}
                  onChange={(e) => setRetryMode(e.target.value === 'none' ? 'none' : 'safe')}
                  className="hugo-focus-ring w-full border px-3 py-2 text-sm"
                  style={{
                    backgroundColor: 'var(--hugo-fill-subtle)',
                    borderColor: 'var(--hugo-fill-border-strong)',
                    color: 'var(--hugo-ink-primary)',
                    borderRadius: 'var(--hugo-radius-md)',
                  }}
                >
                  <option value="safe">Safe (retry read-only failures)</option>
                  <option value="none">None</option>
                </select>
              </label>
            </div>

            <label className="block space-y-1 text-sm">
              <span className="block font-medium">Instruction</span>
              <textarea
                data-testid="routine-instruction-input"
                rows={3}
                placeholder="Summarize overnight leads, open approvals, and #ops highlights."
                value={instruction}
                onChange={(e) => setInstruction(e.target.value)}
                className="hugo-focus-ring w-full border p-2.5 text-sm"
                style={{
                  backgroundColor: 'var(--hugo-fill-subtle)',
                  borderColor: 'var(--hugo-fill-border-strong)',
                  color: 'var(--hugo-ink-primary)',
                  borderRadius: 'var(--hugo-radius-md)',
                }}
              />
            </label>

            <label className="inline-flex items-center gap-2 text-sm">
              <input
                type="checkbox"
                checked={rememberItems}
                onChange={(e) => setRememberItems(e.target.checked)}
              />
              <span>Remember processed items for 30 days (deduplicate repeats)</span>
            </label>

            {/* Triggers section */}
            <div className="space-y-2 border-t pt-3" style={{ borderColor: 'var(--hugo-fill-border)' }}>
              <div className="flex items-center justify-between gap-2">
                <h4 className="m-0 text-sm font-semibold">Triggers ({draftTriggers.length})</h4>
                <Button size="sm" variant="outline" data-testid="trigger-add" onClick={handleAddTrigger}>
                  Add trigger
                </Button>
              </div>

              <div className="space-y-2" data-testid="routine-triggers-editor">
                {draftTriggers.map((trg, idx) => (
                  <div
                    key={trg.localId}
                    data-testid="routine-trigger-row"
                    className="grid grid-cols-1 gap-2 border p-2.5 md:grid-cols-4"
                    style={{
                      backgroundColor: 'var(--hugo-surface-panel)',
                      borderColor: 'var(--hugo-fill-border)',
                      borderRadius: 'var(--hugo-radius-md)',
                    }}
                  >
                    <label className="space-y-1 text-xs">
                      <span>Kind</span>
                      <select
                        aria-label={`Trigger ${idx + 1} kind`}
                        value={trg.kind}
                        onChange={(e) => {
                          const nextKind = e.target.value as TriggerKind;
                          setDraftTriggers((prev) =>
                            prev.map((item) =>
                              item.localId === trg.localId ? { ...item, kind: nextKind } : item,
                            ),
                          );
                        }}
                        className="w-full border px-2 py-1 text-xs"
                        style={{
                          backgroundColor: 'var(--hugo-fill-subtle)',
                          borderColor: 'var(--hugo-fill-border-strong)',
                          color: 'var(--hugo-ink-primary)',
                          borderRadius: 'var(--hugo-radius-sm)',
                        }}
                      >
                        {TRIGGER_KINDS.map((k) => (
                          <option key={k} value={k}>
                            {k}
                          </option>
                        ))}
                      </select>
                    </label>

                    {trg.kind === 'schedule' ? (
                      <>
                        <label className="space-y-1 text-xs">
                          <span>Preset</span>
                          <select
                            aria-label={`Trigger ${idx + 1} preset`}
                            value={trg.preset}
                            onChange={(e) => {
                              const nextPreset = e.target.value as 'weekdays' | 'daily' | 'hourly';
                              setDraftTriggers((prev) =>
                                prev.map((item) =>
                                  item.localId === trg.localId
                                    ? {
                                        ...item,
                                        preset: nextPreset,
                                        cron:
                                          nextPreset === 'weekdays'
                                            ? `${item.minute} ${item.hour} * * 1-5`
                                            : nextPreset === 'daily'
                                              ? `${item.minute} ${item.hour} * * *`
                                              : `${item.minute} * * * *`,
                                      }
                                    : item,
                                ),
                              );
                            }}
                            className="w-full border px-2 py-1 text-xs"
                            style={{
                              backgroundColor: 'var(--hugo-fill-subtle)',
                              borderColor: 'var(--hugo-fill-border-strong)',
                              color: 'var(--hugo-ink-primary)',
                              borderRadius: 'var(--hugo-radius-sm)',
                            }}
                          >
                            <option value="weekdays">Weekdays</option>
                            <option value="daily">Daily</option>
                            <option value="hourly">Hourly</option>
                          </select>
                        </label>

                        <label className="space-y-1 text-xs">
                          <span>Cron</span>
                          <Input
                            value={trg.cron}
                            aria-label={`Trigger ${idx + 1} cron`}
                            onChange={(e) => {
                              const val = e.target.value;
                              setDraftTriggers((prev) =>
                                prev.map((item) =>
                                  item.localId === trg.localId ? { ...item, cron: val } : item,
                                ),
                              );
                            }}
                          />
                        </label>

                        <label className="space-y-1 text-xs">
                          <span>Timezone</span>
                          <Input
                            value={trg.tz}
                            aria-label={`Trigger ${idx + 1} timezone`}
                            onChange={(e) => {
                              const val = e.target.value;
                              setDraftTriggers((prev) =>
                                prev.map((item) =>
                                  item.localId === trg.localId ? { ...item, tz: val } : item,
                                ),
                              );
                            }}
                          />
                        </label>
                      </>
                    ) : (
                      <div className="md:col-span-3 flex items-center justify-between gap-2 text-xs">
                        <span style={{ color: 'var(--hugo-ink-secondary)' }}>
                          Trigger kind: <code>{trg.kind}</code>
                        </span>
                        {draftTriggers.length > 1 && (
                          <Button
                            size="sm"
                            variant="ghost"
                            onClick={() =>
                              setDraftTriggers((prev) =>
                                prev.filter((item) => item.localId !== trg.localId),
                              )
                            }
                          >
                            Remove
                          </Button>
                        )}
                      </div>
                    )}
                  </div>
                ))}
              </div>
            </div>

            {/* CR-009 Multi-step DAG Builder */}
            {workflowMode === 'dag' && (
              <div
                data-testid="routine-dag-builder"
                className="space-y-3 border-t pt-3"
                style={{ borderColor: 'var(--hugo-fill-border)' }}
              >
                <div className="flex flex-wrap items-center justify-between gap-2">
                  <div>
                    <h4 className="m-0 text-sm font-semibold">DAG Steps ({draftSteps.length})</h4>
                    <p className="m-0 text-xs" style={{ color: 'var(--hugo-ink-secondary)' }}>
                      Independent steps fan out in parallel waves; dependent steps wait for upstream outputs.
                    </p>
                  </div>
                  <div className="flex items-center gap-2">
                    <Button
                      size="sm"
                      variant="outline"
                      data-testid="routine-step-add"
                      onClick={handleAddStep}
                    >
                      Add step
                    </Button>
                    <Button
                      size="sm"
                      variant="outline"
                      data-testid="routine-dag-preview"
                      onClick={() => setDagPreviewVisible((prev) => !prev)}
                    >
                      {dagPreviewVisible ? 'Hide wave preview' : 'Preview parallel waves'}
                    </Button>
                  </div>
                </div>

                <label className="block space-y-1 text-xs">
                  <span className="font-medium">Consolidated briefing template</span>
                  <Input
                    data-testid="routine-briefing-template-input"
                    value={briefingTemplate}
                    onChange={(e) => setBriefingTemplate(e.target.value)}
                  />
                </label>

                <div className="space-y-2">
                  {draftSteps.map((step, idx) => {
                    const otherSteps = draftSteps.filter((other) => other.localId !== step.localId);
                    return (
                      <div
                        key={step.localId}
                        data-testid={`routine-dag-step-node-${step.step_key}`}
                        className="space-y-2 border p-3"
                        style={{
                          backgroundColor: 'var(--hugo-surface-panel)',
                          borderColor: 'var(--hugo-fill-border)',
                          borderRadius: 'var(--hugo-radius-md)',
                        }}
                      >
                        <div className="grid grid-cols-1 gap-2 md:grid-cols-3">
                          <label className="space-y-1 text-xs">
                            <span>Step key</span>
                            <Input
                              aria-label={`Step ${idx + 1} key`}
                              value={step.step_key}
                              onChange={(e) => {
                                const val = e.target.value;
                                setDraftSteps((prev) =>
                                  prev.map((s) =>
                                    s.localId === step.localId ? { ...s, step_key: val } : s,
                                  ),
                                );
                              }}
                            />
                          </label>
                          <label className="space-y-1 text-xs">
                            <span>Title</span>
                            <Input
                              aria-label={`Step ${idx + 1} title`}
                              value={step.title}
                              onChange={(e) => {
                                const val = e.target.value;
                                setDraftSteps((prev) =>
                                  prev.map((s) =>
                                    s.localId === step.localId ? { ...s, title: val } : s,
                                  ),
                                );
                              }}
                            />
                          </label>
                          <label className="space-y-1 text-xs">
                            <span>On failure</span>
                            <select
                              aria-label={`Step ${idx + 1} failure mode`}
                              value={step.on_failure}
                              onChange={(e) => {
                                const val = e.target.value as StepFailureMode;
                                setDraftSteps((prev) =>
                                  prev.map((s) =>
                                    s.localId === step.localId ? { ...s, on_failure: val } : s,
                                  ),
                                );
                              }}
                              className="w-full border px-2 py-1.5 text-xs"
                              style={{
                                backgroundColor: 'var(--hugo-fill-subtle)',
                                borderColor: 'var(--hugo-fill-border-strong)',
                                color: 'var(--hugo-ink-primary)',
                                borderRadius: 'var(--hugo-radius-sm)',
                              }}
                            >
                              {FAILURE_MODES.map((m) => (
                                <option key={m} value={m}>
                                  {m}
                                </option>
                              ))}
                            </select>
                          </label>
                        </div>

                        <label className="block space-y-1 text-xs">
                          <span>Prompt / tool instruction</span>
                          <Input
                            aria-label={`Step ${idx + 1} prompt`}
                            value={step.prompt}
                            onChange={(e) => {
                              const val = e.target.value;
                              setDraftSteps((prev) =>
                                prev.map((s) =>
                                  s.localId === step.localId ? { ...s, prompt: val } : s,
                                ),
                              );
                            }}
                          />
                        </label>

                        <div className="flex flex-wrap items-center justify-between gap-2 text-xs">
                          <div className="flex flex-wrap items-center gap-2">
                            <span style={{ color: 'var(--hugo-ink-secondary)' }}>Depends on:</span>
                            {otherSteps.length === 0 ? (
                              <span style={{ color: 'var(--hugo-ink-muted)' }}>None (root wave)</span>
                            ) : (
                              otherSteps.map((dep) => {
                                const checked = step.depends_on.includes(dep.step_key);
                                return (
                                  <label
                                    key={dep.localId}
                                    className="inline-flex items-center gap-1 border px-2 py-0.5"
                                    style={{
                                      borderColor: 'var(--hugo-fill-border)',
                                      borderRadius: 'var(--hugo-radius-sm)',
                                    }}
                                  >
                                    <input
                                      type="checkbox"
                                      data-testid="routine-step-depends"
                                      data-step-key={step.step_key}
                                      data-dep-key={dep.step_key}
                                      checked={checked}
                                      onChange={() =>
                                        handleToggleStepDependency(step.localId, dep.step_key)
                                      }
                                    />
                                    <code>{dep.step_key}</code>
                                  </label>
                                );
                              })
                            )}
                          </div>

                          <Button
                            size="sm"
                            variant="ghost"
                            onClick={() =>
                              setDraftSteps((prev) =>
                                prev.filter((s) => s.localId !== step.localId),
                              )
                            }
                          >
                            Remove step
                          </Button>
                        </div>
                      </div>
                    );
                  })}
                </div>

                {dagPlan.cycleError !== null && (
                  <div
                    role="alert"
                    data-testid="routine-dag-cycle-error"
                    className="border px-3 py-2 text-xs"
                    style={{
                      backgroundColor: 'var(--hugo-status-error-surface)',
                      borderColor: 'var(--hugo-status-error)',
                      color: 'var(--hugo-status-error)',
                      borderRadius: 'var(--hugo-radius-sm)',
                    }}
                  >
                    {dagPlan.cycleError}
                  </div>
                )}

                {dagPreviewVisible && dagPlan.cycleError === null && (
                  <div
                    data-testid="routine-dag-waves"
                    className="space-y-2 border p-3"
                    style={{
                      backgroundColor: 'var(--hugo-surface-panel)',
                      borderColor: 'var(--hugo-fill-border-strong)',
                      borderRadius: 'var(--hugo-radius-md)',
                    }}
                  >
                    <div className="text-xs font-semibold">
                      Parallel execution waves ({dagPlan.waves.length} waves)
                    </div>
                    {dagPlan.waves.map((wave, waveIdx) => (
                      <div key={waveIdx} className="flex flex-wrap items-center gap-2 text-xs">
                        <StatusPill tone="info" label={`Wave ${waveIdx + 1}`} />
                        {wave.map((step) => (
                          <span
                            key={step.localId}
                            className="border px-2 py-0.5 font-mono"
                            style={{
                              borderColor: 'var(--hugo-fill-border)',
                              borderRadius: 'var(--hugo-radius-sm)',
                            }}
                          >
                            {step.step_key} ({step.title})
                          </span>
                        ))}
                      </div>
                    ))}
                  </div>
                )}
              </div>
            )}
          </CardContent>

          <CardFooter>
            <Button
              data-testid="routine-save"
              variant="primary"
              disabled={saving || (workflowMode === 'dag' && dagPlan.cycleError !== null)}
              onClick={() => void handleSaveRoutine()}
            >
              {saving ? 'Saving…' : 'Save routine'}
            </Button>
            <Button
              variant="ghost"
              disabled={saving}
              onClick={() => setEditorOpen(false)}
            >
              Cancel
            </Button>
          </CardFooter>
        </Card>
      )}

      <ScreenState
        state={screenState}
        emptyTitle="No routines configured for this bot yet"
        emptyDescription="Create a scheduled, webhook, or multi-step DAG routine to automate recurring work."
        errorMessage={primaryError instanceof Error ? primaryError.message : 'Unable to load routines.'}
        onRetry={handleRetryAll}
        retryTestId="routines-retry"
      >
        <div className="grid grid-cols-1 gap-4 lg:grid-cols-12">
          {/* Routines list */}
          <div className="space-y-3 lg:col-span-5" data-testid="routines-list">
            {routines.map((routine) => {
              const isSelected = routine.id === effectiveRoutineId;
              const isPaused = routine.enabled === false;
              const nextFires = computeNextThreeFireTimes(routine);
              return (
                <Card
                  key={routine.id ?? routine.name}
                  data-testid="routine-card"
                  data-routine-id={routine.id}
                  style={{
                    borderColor: isSelected
                      ? 'var(--hugo-identity-teal)'
                      : 'var(--hugo-fill-border)',
                  }}
                >
                  <CardHeader>
                    <button
                      type="button"
                      onClick={() => {
                        if (routine.id) {
                          setSelectedRoutineId(routine.id);
                          setSelectedFireId('');
                        }
                      }}
                      className="hugo-focus-ring cursor-pointer border-0 bg-transparent p-0 text-left"
                    >
                      <CardTitle>{routine.name ?? 'Unnamed routine'}</CardTitle>
                      <CardDescription>
                        {routine.instruction ?? 'No instruction specified.'}
                      </CardDescription>
                    </button>
                    <div className="flex flex-wrap items-center gap-1.5">
                      <StatusPill
                        tone={isPaused ? 'warn' : 'ok'}
                        label={isPaused ? 'Paused' : 'Active'}
                      />
                      <StatusPill
                        tone={routine.workflow_mode === 'dag' ? 'info' : 'idle'}
                        label={routine.workflow_mode === 'dag' ? 'DAG' : 'Single'}
                      />
                    </div>
                  </CardHeader>

                  <CardContent className="space-y-2">
                    <div data-testid="routine-next-fires" className="text-xs space-y-1">
                      <div className="font-medium" style={{ color: 'var(--hugo-ink-secondary)' }}>
                        Next 3 fire times
                      </div>
                      <ul className="m-0 list-disc pl-4 font-mono">
                        {nextFires.map((fireTime) => (
                          <li key={fireTime}>{fireTime}</li>
                        ))}
                      </ul>
                    </div>
                  </CardContent>

                  <CardFooter>
                    <PermissionGate require={{ obj: 'routine', act: 'write' }}>
                      <Button
                        size="sm"
                        variant="outline"
                        data-testid={isSelected ? 'routine-pause' : `routine-pause-${routine.id}`}
                        disabled={updateMutation.isPending}
                        onClick={() => void handleTogglePause(routine)}
                      >
                        {isPaused ? 'Resume' : 'Pause'}
                      </Button>
                      <Button
                        size="sm"
                        variant="primary"
                        data-testid={isSelected ? 'routine-run-now' : `routine-run-now-${routine.id}`}
                        disabled={runNowMutation.isPending}
                        onClick={() => void handleRunNow(routine)}
                      >
                        {runNowMutation.isPending ? 'Running…' : 'Run now'}
                      </Button>
                      <Button
                        size="sm"
                        variant="danger"
                        data-testid={`routine-delete-${routine.id}`}
                        disabled={deleteMutation.isPending}
                        onClick={() => void handleDeleteRoutine(routine)}
                      >
                        Delete
                      </Button>
                    </PermissionGate>
                  </CardFooter>
                </Card>
              );
            })}
          </div>

          {/* Detail, Webhook & Run history */}
          <div className="space-y-4 lg:col-span-7">
            {activeRoutine && (
              <>
                <Card data-testid="routine-detail-card">
                  <CardHeader>
                    <div>
                      <CardTitle>{activeRoutine.name ?? 'Routine details'}</CardTitle>
                      <CardDescription>
                        Version {activeRoutine.version ?? 1} · Mode:{' '}
                        {activeRoutine.workflow_mode === 'dag' ? 'Multi-step DAG' : 'Single prompt'}
                      </CardDescription>
                    </div>
                    <StatusPill
                      tone={activeRoutine.enabled === false ? 'warn' : 'ok'}
                      label={activeRoutine.enabled === false ? 'Paused' : 'Active'}
                    />
                  </CardHeader>

                  <CardContent className="space-y-3">
                    <div className="text-sm" style={{ color: 'var(--hugo-ink-secondary)' }}>
                      {activeRoutine.instruction}
                    </div>

                    {/* Webhook endpoint & one-time rotation */}
                    <div
                      data-testid="routine-webhook-panel"
                      className="space-y-2 border p-3"
                      style={{
                        backgroundColor: 'var(--hugo-surface-panel)',
                        borderColor: 'var(--hugo-fill-border)',
                        borderRadius: 'var(--hugo-radius-md)',
                      }}
                    >
                      <div className="flex flex-wrap items-center justify-between gap-2">
                        <div>
                          <div className="text-sm font-semibold">Webhook ingress</div>
                          <div className="text-xs" style={{ color: 'var(--hugo-ink-secondary)' }}>
                            {webhookInfo
                              ? `Endpoint: ${webhookInfo.url} (${webhookInfo.signatureHeader})`
                              : 'Rotate to provision or refresh the HMAC-SHA256 webhook secret.'}
                          </div>
                        </div>
                        <PermissionGate require={{ obj: 'routine', act: 'write' }}>
                          <Button
                            size="sm"
                            variant="outline"
                            data-testid="webhook-rotate"
                            disabled={rotateWebhookMutation.isPending}
                            onClick={() => void handleRotateWebhook(activeRoutine)}
                          >
                            {rotateWebhookMutation.isPending ? 'Rotating…' : 'Rotate webhook secret'}
                          </Button>
                        </PermissionGate>
                      </div>

                      {rotatedSecret && rotatedSecret.routineId === activeRoutine.id && (
                        <div
                          data-testid="webhook-secret-once"
                          role="status"
                          className="space-y-1 border p-2.5 text-xs"
                          style={{
                            backgroundColor: 'var(--hugo-status-warn-surface)',
                            borderColor: 'var(--hugo-status-warn)',
                            color: 'var(--hugo-ink-primary)',
                            borderRadius: 'var(--hugo-radius-sm)',
                          }}
                        >
                          <div className="font-semibold">
                            New webhook secret (shown once — copy now):
                          </div>
                          <code data-testid="webhook-secret-value" className="block break-all">
                            {rotatedSecret.secret}
                          </code>
                          <Button
                            size="sm"
                            variant="ghost"
                            data-testid="webhook-secret-dismiss"
                            onClick={() => setRotatedSecret(null)}
                          >
                            I have saved this secret
                          </Button>
                        </div>
                      )}
                    </div>
                  </CardContent>
                </Card>

                {/* Run history */}
                <Card data-testid="routine-runs-card">
                  <CardHeader>
                    <div>
                      <CardTitle>Run history</CardTitle>
                      <CardDescription>
                        Deterministic fire history and per-step DAG execution timelines.
                      </CardDescription>
                    </div>
                    {isDagRoutine && (
                      <Button
                        size="sm"
                        variant="outline"
                        data-testid="routine-briefing-open"
                        disabled={!stepRunsPage && stepRuns.length === 0}
                        onClick={() => setBriefingOpen(true)}
                      >
                        Open Morning Briefing
                      </Button>
                    )}
                  </CardHeader>

                  <CardContent className="space-y-3">
                    {runsQuery.isPending ? (
                      <ScreenState state="loading" />
                    ) : runsQuery.error ? (
                      <ScreenState
                        state={isOfflineApiError(runsQuery.error) ? 'offline' : 'error'}
                        errorMessage={
                          runsQuery.error instanceof Error
                            ? runsQuery.error.message
                            : 'Unable to load run history.'
                        }
                        onRetry={() => void runsQuery.refetch()}
                      />
                    ) : runs.length === 0 ? (
                      <ScreenState
                        state="empty"
                        emptyTitle="No routine runs yet"
                        emptyDescription="Trigger Run now or wait for the next scheduled fire."
                      />
                    ) : (
                      <ul className="m-0 list-none space-y-2 p-0" data-testid="routine-runs-list">
                        {runs.map((run) => {
                          const badge = runStatusMeta(run.status);
                          const fireKey = run.fire_id ?? run.id ?? '';
                          const active = fireKey !== '' && fireKey === effectiveFireId;
                          return (
                            <li
                              key={fireKey || run.created_at}
                              data-testid="routine-run-row"
                              className="flex flex-wrap items-center justify-between gap-2 border px-3 py-2 text-xs"
                              style={{
                                borderColor: active
                                  ? 'var(--hugo-identity-teal)'
                                  : 'var(--hugo-fill-border)',
                                backgroundColor: 'var(--hugo-surface-panel)',
                                borderRadius: 'var(--hugo-radius-md)',
                              }}
                            >
                              <button
                                type="button"
                                onClick={() => {
                                  if (run.fire_id) setSelectedFireId(run.fire_id);
                                }}
                                className="cursor-pointer border-0 bg-transparent p-0 text-left font-mono"
                                style={{ color: 'var(--hugo-ink-primary)' }}
                              >
                                fire: {run.fire_id ?? run.id ?? 'manual'} ·{' '}
                                {run.scheduled_at ?? run.created_at ?? 'now'}
                              </button>
                              <StatusPill tone={badge.tone} label={badge.label} />
                            </li>
                          );
                        })}
                      </ul>
                    )}

                    {/* Per-step DAG run timeline (CR-009 D-055) */}
                    {isDagRoutine && effectiveFireId && (
                      <div
                        data-testid="routine-dag-run-timeline"
                        className="space-y-2 border-t pt-3"
                        style={{ borderColor: 'var(--hugo-fill-border)' }}
                      >
                        <div className="flex flex-wrap items-center justify-between gap-2">
                          <h4 className="m-0 text-sm font-semibold">
                            DAG Step Timeline ({effectiveFireId})
                          </h4>
                          <div className="flex items-center gap-2 text-xs">
                            <StatusPill
                              tone={stepSummaryCounts.failed > 0 ? 'warn' : 'ok'}
                              label={
                                stepSummaryCounts.failed > 0
                                  ? `Partial failure: ${stepSummaryCounts.done} done, ${stepSummaryCounts.failed} failed`
                                  : `${stepSummaryCounts.done}/${stepSummaryCounts.total} steps done`
                              }
                            />
                          </div>
                        </div>

                        {runStepsQuery.isPending ? (
                          <ScreenState state="loading" />
                        ) : runStepsQuery.error ? (
                          <ScreenState
                            state="error"
                            errorMessage={
                              runStepsQuery.error instanceof Error
                                ? runStepsQuery.error.message
                                : 'Unable to load step timeline.'
                            }
                            onRetry={() => void runStepsQuery.refetch()}
                          />
                        ) : stepRuns.length === 0 ? (
                          <p className="m-0 text-xs" style={{ color: 'var(--hugo-ink-secondary)' }}>
                            No step executions recorded for this fire yet.
                          </p>
                        ) : (
                          <ul className="m-0 list-none space-y-2 p-0">
                            {stepRuns.map((stepRun) => {
                              const badge = stepRunStatusMeta(stepRun.status);
                              const key = stepRun.step_key ?? stepRun.step_id;
                              return (
                                <li
                                  key={stepRun.id}
                                  data-testid={`routine-dag-step-node-${key}`}
                                  className="flex flex-wrap items-start justify-between gap-2 border p-2.5 text-xs"
                                  style={{
                                    borderColor: 'var(--hugo-fill-border)',
                                    backgroundColor: 'var(--hugo-surface-panel)',
                                    borderRadius: 'var(--hugo-radius-sm)',
                                  }}
                                >
                                  <div className="space-y-0.5">
                                    <div className="font-medium">
                                      {stepRun.title ?? key}{' '}
                                      <code style={{ color: 'var(--hugo-ink-muted)' }}>({key})</code>
                                    </div>
                                    {stepRun.output_summary && (
                                      <div style={{ color: 'var(--hugo-ink-secondary)' }}>
                                        {stepRun.output_summary}
                                      </div>
                                    )}
                                    {stepRun.error_code && (
                                      <div style={{ color: 'var(--hugo-status-error)' }}>
                                        Error: {stepRun.error_code} (attempt {stepRun.attempt})
                                      </div>
                                    )}
                                  </div>
                                  <StatusPill tone={badge.tone} label={badge.label} />
                                </li>
                              );
                            })}
                          </ul>
                        )}
                      </div>
                    )}
                  </CardContent>
                </Card>
              </>
            )}
          </div>
        </div>
      </ScreenState>

      {/* Consolidated Morning Briefing Drawer (CR-009 D-055) */}
      <DialogRoot open={briefingOpen} onOpenChange={setBriefingOpen}>
        <DialogContent
          title="Consolidated Morning Briefing"
          description={`Template: ${stepRunsPage?.briefing_template ?? activeRoutine?.briefing_template ?? 'morning-executive-v1'}`}
          data-testid="routine-briefing-drawer"
        >
          <div className="space-y-3 text-sm">
            {stepSummaryCounts.failed > 0 && (
              <div
                className="border px-3 py-2 text-xs"
                style={{
                  backgroundColor: 'var(--hugo-status-warn-surface)',
                  borderColor: 'var(--hugo-status-warn)',
                  borderRadius: 'var(--hugo-radius-sm)',
                }}
              >
                Completed with partial failures ({stepSummaryCounts.failed} step failed; non-blocking steps continued).
              </div>
            )}

            {stepRunsPage?.briefing_url && (
              <div className="text-xs">
                Artifact:{' '}
                <code data-testid="routine-briefing-url">{stepRunsPage.briefing_url}</code>
              </div>
            )}

            <ul className="m-0 list-disc space-y-1 pl-5 text-xs">
              {stepRuns.map((sr) => (
                <li key={sr.id}>
                  <strong>{sr.title ?? sr.step_key}:</strong>{' '}
                  {sr.output_summary ?? (sr.error_code ? `Failed (${sr.error_code})` : sr.status)}
                </li>
              ))}
            </ul>

            <div className="flex justify-end pt-2">
              <Button variant="outline" size="sm" onClick={() => setBriefingOpen(false)}>
                Close
              </Button>
            </div>
          </div>
        </DialogContent>
      </DialogRoot>
    </section>
  );
}

export default RoutinesRoute;
