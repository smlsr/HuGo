import { useEffect, useState } from 'react';
import { useQuery } from '@tanstack/react-query';
import { useParams } from '@tanstack/react-router';
import { useApiClient } from '../../app/api';
import { PermissionGate, useOnlineStatus, usePermissions } from '../../app/auth';
import {
  extractActionErrorFromResult,
  extractActionErrorFromThrown,
} from '../../components/chat';
import {
  Button,
  Card,
  CardContent,
  CardDescription,
  CardFooter,
  CardHeader,
  CardTitle,
  Input,
  ScreenState,
  StatusPill,
  type ScreenLifecycleState,
} from '../../components/ui';
import {
  TeachApiError,
  fetchTeachBot,
  fetchTeachDraftAction,
  saveTeachDraftAction,
  startTeachSessionAction,
  stopTeachSessionAction,
  teachQueryKeys,
  testTaughtSkillAction,
  type SkillTestResponse,
  type TeachDraftRecord,
  type TeachSessionRecord,
} from './queries';

export interface TeachScreenProps {
  botId: string;
  /** Optional initial session state (useful when resuming a drafted teach session). */
  initialSession?: TeachSessionRecord | null;
}

interface RecordedNarrationEvent {
  kind: 'note';
  text_hint: string;
}

function formatSeconds(totalSeconds: number): string {
  const clamped = Math.max(0, Math.floor(totalSeconds));
  const mins = Math.floor(clamped / 60);
  const secs = clamped % 60;
  return `${mins.toString().padStart(2, '0')}:${secs.toString().padStart(2, '0')}`;
}

export function TeachScreen({ botId, initialSession = null }: TeachScreenProps) {
  const api = useApiClient();
  const online = useOnlineStatus();
  const { permissionsLoaded, hasPermission } = usePermissions();

  const canRead = hasPermission('teach', 'read');
  const canWriteTeach = hasPermission('teach', 'write');
  const canWriteSkill = hasPermission('skill', 'write');

  const [goal, setGoal] = useState('Export weekly leads CSV');
  const [startUrl, setStartUrl] = useState('');
  const [targetMode, setTargetMode] = useState<'bot_browser' | 'extension'>('bot_browser');

  const [session, setSession] = useState<TeachSessionRecord | null>(initialSession);
  const [draft, setDraft] = useState<TeachDraftRecord | null>(initialSession?.draft ?? null);
  const [elapsedSec, setElapsedSec] = useState(0);
  const [protectedInput, setProtectedInput] = useState(false);
  const [protectedFieldValue, setProtectedFieldValue] = useState('');
  const [noteInput, setNoteInput] = useState('');
  const [recordedNotes, setRecordedNotes] = useState<RecordedNarrationEvent[]>([]);

  const [draftName, setDraftName] = useState(initialSession?.draft?.name ?? '');
  const [draftNameEdited, setDraftNameEdited] = useState(false);
  const [draftDescription, setDraftDescription] = useState(initialSession?.draft?.description ?? '');
  const [draftSkillMd, setDraftSkillMd] = useState(initialSession?.draft?.skill_md ?? '');
  const [draftReplayYaml, setDraftReplayYaml] = useState(initialSession?.draft?.replay_yaml ?? '');

  const [starting, setStarting] = useState(false);
  const [stopping, setStopping] = useState(false);
  const [saving, setSaving] = useState(false);
  const [testing, setTesting] = useState(false);

  const [savedSkillId, setSavedSkillId] = useState<string | null>(initialSession?.skill_id ?? null);
  const [saveMessage, setSaveMessage] = useState<string | null>(null);
  const [testResult, setTestResult] = useState<SkillTestResponse | null>(null);
  const [actionError, setActionError] = useState<string | null>(null);
  const [offlineNotice, setOfflineNotice] = useState<string | null>(null);

  const canTestSkill = savedSkillId !== null ? canWriteSkill : canWriteSkill && canWriteTeach;

  const botQuery = useQuery({
    queryKey: teachQueryKeys.bot(botId),
    queryFn: ({ signal }) => fetchTeachBot(api, botId, signal),
    enabled: permissionsLoaded && canRead,
    retry: false,
  });

  const isRecording = session?.status === 'recording';
  const maxDurationSec = session?.max_duration_seconds ?? 600;

  useEffect(() => {
    if (!isRecording) return;
    const timer = window.setInterval(() => {
      setElapsedSec((prev) => Math.min(maxDurationSec, prev + 1));
    }, 1000);
    return () => {
      window.clearInterval(timer);
    };
  }, [isRecording, maxDurationSec]);

  const hydrateDraft = (nextSession: TeachSessionRecord) => {
    setSession(nextSession);
    if (nextSession.skill_id) {
      setSavedSkillId(nextSession.skill_id);
    }
    const nextDraft = nextSession.draft;
    if (nextDraft) {
      setDraft(nextDraft);
      setDraftName(nextDraft.name ?? 'taught-skill');
      setDraftNameEdited(false);
      setDraftDescription(nextDraft.description ?? nextSession.goal ?? '');
      setDraftSkillMd(nextDraft.skill_md ?? '');
      setDraftReplayYaml(nextDraft.replay_yaml ?? '');
    }
  };

  const shouldResumeDraft =
    permissionsLoaded &&
    canRead &&
    Boolean(session?.id) &&
    (session?.status === 'drafted' || session?.status === 'saved') &&
    draft === null;

  const draftResumeQuery = useQuery({
    queryKey: teachQueryKeys.draft(session?.id ?? ''),
    queryFn: async ({ signal }) => {
      if (!session?.id) return null;
      const res = await fetchTeachDraftAction(api, session.id, signal);
      if (res.status >= 400 || !res.data) {
        return null;
      }
      return res.data;
    },
    enabled: shouldResumeDraft,
    retry: false,
  });

  useEffect(() => {
    if (draftResumeQuery.data && draft === null) {
      hydrateDraft(draftResumeQuery.data);
    }
  }, [draftResumeQuery.data, draft]);

  const handleStart = async () => {
    if (!canWriteTeach || starting || isRecording) return;
    const trimmedGoal = goal.trim();
    if (!trimmedGoal) {
      setActionError('Enter a goal describing what you are teaching the bot.');
      return;
    }
    setStarting(true);
    setActionError(null);
    setOfflineNotice(null);
    setSaveMessage(null);
    setTestResult(null);
    setSavedSkillId(null);
    setDraft(null);
    setDraftName('');
    setDraftNameEdited(false);
    setDraftDescription('');
    setDraftSkillMd('');
    setDraftReplayYaml('');
    setRecordedNotes([]);
    setProtectedInput(false);
    setProtectedFieldValue('');
    setElapsedSec(0);

    try {
      const res = await startTeachSessionAction(api, botId, {
        goal: trimmedGoal,
        target_mode: targetMode,
        start_url: startUrl,
        max_duration_seconds: 600,
      });
      if (res.status === 503) {
        const errInfo = extractActionErrorFromResult({
          response: { status: res.status },
          error: res.error,
        });
        setOfflineNotice(
          errInfo?.message ?? 'Bot is offline — live teach recording requires a connected bot.',
        );
      } else if (res.status >= 400 || !res.data) {
        const errInfo = extractActionErrorFromResult({
          response: { status: res.status },
          error: res.error,
        });
        setActionError(errInfo?.message ?? `Failed to start teach session (HTTP ${res.status}).`);
      } else {
        setSession(res.data);
      }
    } catch (err: unknown) {
      setActionError(extractActionErrorFromThrown(err).message);
    } finally {
      setStarting(false);
    }
  };

  const handleToggleProtectedInput = () => {
    if (!canWriteTeach || stopping || !isRecording) return;
    setProtectedInput((prev) => {
      const next = !prev;
      // Clear any ephemeral text entered in protected mode whenever toggling.
      setProtectedFieldValue('');
      return next;
    });
  };

  const handleAddNote = () => {
    if (!canWriteTeach || stopping || !isRecording || protectedInput) return;
    const trimmed = noteInput.trim();
    if (!trimmed) return;
    setRecordedNotes((prev) => [...prev, { kind: 'note', text_hint: trimmed }]);
    setNoteInput('');
  };

  const handleStop = async () => {
    if (!canWriteTeach || stopping || !session?.id) return;
    setStopping(true);
    setActionError(null);
    setOfflineNotice(null);

    try {
      const res = await stopTeachSessionAction(api, session.id, {
        reason: 'completed',
        compile: true,
        events: recordedNotes.map((ev) => ({ kind: ev.kind, text_hint: ev.text_hint })),
      });
      if (res.status === 503) {
        const errInfo = extractActionErrorFromResult({
          response: { status: res.status },
          error: res.error,
        });
        setOfflineNotice(errInfo?.message ?? 'Bot went offline while stopping teach session.');
      } else if (res.status >= 400 || !res.data) {
        const errInfo = extractActionErrorFromResult({
          response: { status: res.status },
          error: res.error,
        });
        setActionError(errInfo?.message ?? `Failed to stop teach session (HTTP ${res.status}).`);
      } else {
        // Only leave Protected Input mode once stop actually succeeded so failures keep keystrokes suppressed.
        setProtectedInput(false);
        setProtectedFieldValue('');
        if (res.data.draft) {
          hydrateDraft(res.data);
        } else {
          const draftRes = await fetchTeachDraftAction(api, session.id);
          if (draftRes.status < 400 && draftRes.data) {
            hydrateDraft(draftRes.data);
          } else {
            hydrateDraft(res.data);
          }
        }
      }
    } catch (err: unknown) {
      setActionError(extractActionErrorFromThrown(err).message);
    } finally {
      setStopping(false);
    }
  };

  const handleSaveDraft = async (): Promise<string | null> => {
    if (!canWriteTeach || saving || !session?.id) return null;
    const rawName = draftNameEdited ? draftName : draftName || draft?.name || 'taught-skill';
    const name = rawName.trim();
    if (!name) {
      setActionError('Provide a skill name before saving.');
      return null;
    }
    setSaving(true);
    setActionError(null);
    setSaveMessage(null);

    try {
      const res = await saveTeachDraftAction(api, session.id, {
        name,
        description: draftDescription,
        skill_md: draftSkillMd,
        replay_yaml: draftReplayYaml,
        enabled: true,
      });
      if (res.status >= 400 || !res.data) {
        const errInfo = extractActionErrorFromResult({
          response: { status: res.status },
          error: res.error,
        });
        setActionError(errInfo?.message ?? `Failed to save skill (HTTP ${res.status}).`);
        return null;
      }
      setSession(res.data);
      const nextSkillId = res.data.skill_id ?? savedSkillId;
      if (nextSkillId) {
        setSavedSkillId(nextSkillId);
      }
      setSaveMessage(
        res.queued
          ? `Skill "${name}" saved and queued for bot synchronization.`
          : `Skill "${name}" saved.`,
      );
      return nextSkillId ?? null;
    } catch (err: unknown) {
      setActionError(extractActionErrorFromThrown(err).message);
      return null;
    } finally {
      setSaving(false);
    }
  };

  const handleTestDraft = async () => {
    if (!canWriteSkill || testing || saving) return;
    setActionError(null);
    setTestResult(null);

    let skillId = savedSkillId;
    if (!skillId) {
      if (!canWriteTeach) return;
      skillId = await handleSaveDraft();
    }
    if (!skillId) {
      return;
    }

    setTesting(true);
    try {
      const res = await testTaughtSkillAction(api, skillId, {
        mode: 'validate',
        bot_id: botId,
      });
      if (res.status >= 400 || !res.data) {
        const errInfo = extractActionErrorFromResult({
          response: { status: res.status },
          error: res.error,
        });
        setActionError(errInfo?.message ?? `Skill test failed (HTTP ${res.status}).`);
      } else {
        setTestResult(res.data);
      }
    } catch (err: unknown) {
      setActionError(extractActionErrorFromThrown(err).message);
    } finally {
      setTesting(false);
    }
  };

  const bot = botQuery.data;
  const queryError = botQuery.error;
  const isApiOffline = queryError instanceof TeachApiError && queryError.offline;

  let lifecycle: ScreenLifecycleState = 'ready';
  if (!permissionsLoaded || botQuery.isPending) {
    lifecycle = 'loading';
  } else if (!canRead) {
    lifecycle = 'error';
  } else if ((!online || isApiOffline) && !bot) {
    lifecycle = 'offline';
  } else if (queryError && !bot) {
    lifecycle = 'error';
  } else if (!bot) {
    lifecycle = 'empty';
  }

  const errorMessage = !canRead
    ? 'You do not have permission to view teach sessions.'
    : queryError instanceof Error
      ? queryError.message
      : 'Unable to load bot for teaching.';

  const hasDraft = draft !== null || session?.status === 'drafted' || session?.status === 'saved';

  return (
    <section data-testid="screen-teach" className="mx-auto w-full max-w-4xl space-y-4">
      <header className="flex flex-wrap items-start justify-between gap-3">
        <div>
          <h1 className="m-0 text-xl font-semibold">
            {bot?.name ? `Teach a task · ${bot.name}` : 'Teach a task'}
          </h1>
          <p className="mt-1 text-sm" style={{ color: 'var(--hugo-ink-secondary)' }}>
            Demonstrate a browser workflow once (up to 10 minutes), review the compiled skill draft,
            save it, and run a test check.
          </p>
        </div>

        <div className="flex flex-wrap items-center gap-2">
          <StatusPill
            tone={
              !online || offlineNotice
                ? 'warn'
                : isRecording
                  ? 'warn'
                  : savedSkillId
                    ? 'ok'
                    : hasDraft
                      ? 'info'
                      : 'idle'
            }
            label={
              !online || offlineNotice
                ? 'Offline'
                : isRecording
                  ? 'Recording'
                  : savedSkillId
                    ? 'Skill saved'
                    : hasDraft
                      ? 'Draft ready'
                      : 'Idle'
            }
          />
          {permissionsLoaded && !canWriteTeach && (
            <StatusPill
              data-testid="teach-readonly-pill"
              tone="idle"
              label="View-only (teach:write required)"
            />
          )}
        </div>
      </header>

      {(!online || offlineNotice) && bot && (
        <div
          data-testid="teach-offline-banner"
          role="status"
          className="flex items-center justify-between gap-2 border px-3 py-2 text-xs"
          style={{
            backgroundColor: 'var(--hugo-status-warn-surface)',
            borderColor: 'var(--hugo-status-warn)',
            color: 'var(--hugo-status-warn)',
            borderRadius: 'var(--hugo-radius-md)',
          }}
        >
          <span>
            {offlineNotice ?? 'Offline — live recording requires a connected bot, while saving drafts queues safely.'}
          </span>
          <StatusPill tone="warn" label="Offline" />
        </div>
      )}

      {actionError && (
        <div
          data-testid="teach-error"
          role="alert"
          className="border px-3 py-2 text-xs"
          style={{
            backgroundColor: 'var(--hugo-status-error-surface)',
            borderColor: 'var(--hugo-status-error)',
            color: 'var(--hugo-status-error)',
            borderRadius: 'var(--hugo-radius-sm)',
          }}
        >
          {actionError}
        </div>
      )}

      <ScreenState
        state={lifecycle}
        emptyTitle="Bot not found"
        emptyDescription="Select an active bot to record and compile a reusable skill."
        errorMessage={errorMessage}
        onRetry={canRead ? () => void botQuery.refetch() : undefined}
        retryTestId="teach-retry"
      >
        {lifecycle === 'offline' ? (
          <div className="flex flex-wrap items-center justify-between gap-2">
            <span className="text-xs" style={{ color: 'var(--hugo-ink-secondary)' }}>
              Bot is offline or unreachable. Reconnect and retry to load teach controls.
            </span>
            {canRead && (
              <Button
                data-testid="teach-retry"
                size="sm"
                variant="outline"
                onClick={() => void botQuery.refetch()}
              >
                Retry
              </Button>
            )}
          </div>
        ) : (
        <div className="space-y-4">
          <Card data-testid="teach-setup-card">
            <CardHeader>
              <div>
                <CardTitle>Recording setup</CardTitle>
                <CardDescription>
                  Describe the task so the compiler builds a seven-section SKILL.md and replay.yaml.
                </CardDescription>
              </div>
              <StatusPill tone="info" label="10 min max cap" />
            </CardHeader>

            <CardContent>
              <div className="grid grid-cols-1 gap-3 md:grid-cols-2">
                <label className="space-y-1 text-xs font-medium">
                  <span>Task goal</span>
                  <Input
                    data-testid="teach-goal-input"
                    aria-label="Task goal"
                    placeholder="Export weekly leads CSV"
                    value={goal}
                    disabled={!canWriteTeach || isRecording || starting}
                    onChange={(e) => setGoal(e.target.value)}
                  />
                </label>

                <label className="space-y-1 text-xs font-medium">
                  <span>Start URL (optional)</span>
                  <Input
                    data-testid="teach-start-url-input"
                    aria-label="Start URL"
                    placeholder="https://crm.example.test/leads"
                    value={startUrl}
                    disabled={!canWriteTeach || isRecording || starting}
                    onChange={(e) => setStartUrl(e.target.value)}
                  />
                </label>

                <label className="space-y-1 text-xs font-medium">
                  <span>Capture target</span>
                  <select
                    data-testid="teach-target-mode"
                    aria-label="Capture target"
                    value={targetMode}
                    disabled={!canWriteTeach || isRecording || starting}
                    onChange={(e) => {
                      const val = e.target.value;
                      if (val === 'bot_browser' || val === 'extension') {
                        setTargetMode(val);
                      }
                    }}
                    className="hugo-focus-ring block w-full border px-2.5 py-1.5 text-sm"
                    style={{
                      backgroundColor: 'var(--hugo-fill-control)',
                      borderColor: 'var(--hugo-fill-border-strong)',
                      color: 'var(--hugo-ink-primary)',
                      borderRadius: 'var(--hugo-radius-sm)',
                    }}
                  >
                    <option value="bot_browser">Bot browser</option>
                    <option value="extension">Browser extension</option>
                  </select>
                </label>
              </div>
            </CardContent>

            <CardFooter>
              <PermissionGate require={{ obj: 'teach', act: 'write' }} mode="disable">
                <Button
                  data-testid="teach-start"
                  variant="primary"
                  disabled={!canWriteTeach || starting || isRecording}
                  onClick={() => void handleStart()}
                >
                  {starting ? 'Starting recording…' : 'Start teaching'}
                </Button>
              </PermissionGate>
            </CardFooter>
          </Card>

          {isRecording && session && (
            <Card data-testid="teach-recording-chrome" data-session-id={session.id ?? ''}>
              <CardHeader>
                <div>
                  <CardTitle>Recording in progress</CardTitle>
                  <CardDescription>
                    Goal: {session.goal ?? goal} · Bot control lease held by human until you stop.
                  </CardDescription>
                </div>
                <div className="flex flex-wrap items-center gap-2">
                  <StatusPill tone="warn" label="Recording" />
                  <StatusPill
                    data-testid="teach-timer"
                    tone={elapsedSec >= maxDurationSec - 60 ? 'error' : 'info'}
                    label={`${formatSeconds(elapsedSec)} / ${formatSeconds(maxDurationSec)}`}
                  />
                </div>
              </CardHeader>

              <CardContent>
                <div className="space-y-3">
                  <div className="flex flex-wrap items-center justify-between gap-2">
                    <PermissionGate require={{ obj: 'teach', act: 'write' }} mode="disable">
                      <Button
                        data-testid="teach-protected-input"
                        variant={protectedInput ? 'primary' : 'outline'}
                        aria-pressed={protectedInput}
                        disabled={!canWriteTeach || stopping}
                        onClick={handleToggleProtectedInput}
                      >
                        {protectedInput ? 'Exit protected input' : 'Protected input'}
                      </Button>
                    </PermissionGate>

                    <StatusPill
                      data-testid="teach-protected-status"
                      tone={protectedInput ? 'warn' : 'ok'}
                      label={
                        protectedInput
                          ? 'Protected input active — web narration paused (local-only; desktop recorder suppresses browser keystrokes)'
                          : 'Capture active — non-sensitive steps recorded'
                      }
                    />
                  </div>

                  {protectedInput ? (
                    <div
                      className="space-y-2 border p-3"
                      style={{
                        backgroundColor: 'var(--hugo-status-warn-surface)',
                        borderColor: 'var(--hugo-status-warn)',
                        borderRadius: 'var(--hugo-radius-sm)',
                      }}
                    >
                      <p className="m-0 text-xs font-medium" style={{ color: 'var(--hugo-status-warn)' }}>
                        Web narration capture is paused locally while Protected Input is active.
                        Full browser keystroke suppression requires toggling Protected Input in the
                        HUGO desktop recorder; entries below stay strictly local and are never
                        submitted to the server.
                      </p>
                      <Input
                        data-testid="teach-protected-field"
                        type="password"
                        autoComplete="off"
                        aria-label="Protected input entry"
                        placeholder="Local scratchpad (never sent to server or browser)…"
                        value={protectedFieldValue}
                        disabled={!canWriteTeach || stopping}
                        onChange={(e) => setProtectedFieldValue(e.target.value)}
                      />
                    </div>
                  ) : (
                    <div className="flex items-center gap-2">
                      <Input
                        data-testid="teach-note-input"
                        aria-label="Add narration note"
                        placeholder="Add a narration note for the skill compiler…"
                        value={noteInput}
                        disabled={!canWriteTeach || stopping}
                        onChange={(e) => setNoteInput(e.target.value)}
                        onKeyDown={(e) => {
                          if (e.key === 'Enter') {
                            e.preventDefault();
                            handleAddNote();
                          }
                        }}
                      />
                      <PermissionGate require={{ obj: 'teach', act: 'write' }} mode="disable">
                        <Button
                          data-testid="teach-note-add"
                          size="sm"
                          variant="outline"
                          disabled={!canWriteTeach || stopping || noteInput.trim() === ''}
                          onClick={handleAddNote}
                        >
                          Add note
                        </Button>
                      </PermissionGate>
                    </div>
                  )}

                  {recordedNotes.length > 0 && (
                    <ul
                      data-testid="teach-recorded-notes"
                      className="m-0 list-disc space-y-1 pl-5 text-xs"
                    >
                      {recordedNotes.map((note, idx) => (
                        <li key={`${idx}-${note.text_hint}`}>{note.text_hint}</li>
                      ))}
                    </ul>
                  )}
                </div>
              </CardContent>

              <CardFooter>
                <PermissionGate require={{ obj: 'teach', act: 'write' }} mode="disable">
                  <Button
                    data-testid="teach-stop"
                    variant="danger"
                    disabled={!canWriteTeach || stopping}
                    onClick={() => void handleStop()}
                  >
                    {stopping ? 'Compiling draft…' : 'Stop recording'}
                  </Button>
                </PermissionGate>
              </CardFooter>
            </Card>
          )}

          {hasDraft && (
            <Card data-testid="draft-skill-card" data-session-id={session?.id ?? ''}>
              <CardHeader>
                <div>
                  <CardTitle>Draft skill ready for review</CardTitle>
                  <CardDescription>
                    Review the compiled instructions and deterministic replay plan before saving.
                  </CardDescription>
                </div>
                <div className="flex flex-wrap items-center gap-2">
                  {draft?.steps_count !== undefined && (
                    <StatusPill tone="info" label={`${draft.steps_count} steps`} />
                  )}
                  <StatusPill
                    tone={savedSkillId ? 'ok' : 'info'}
                    label={savedSkillId ? 'Saved' : 'Draft'}
                  />
                </div>
              </CardHeader>

              <CardContent>
                <div className="space-y-3">
                  <div className="grid grid-cols-1 gap-3 md:grid-cols-2">
                    <label className="space-y-1 text-xs font-medium">
                      <span>Skill name</span>
                      <Input
                        data-testid="draft-name-input"
                        aria-label="Skill name"
                        value={draftName}
                        disabled={!canWriteTeach || saving}
                        onChange={(e) => {
                          setDraftNameEdited(true);
                          setDraftName(e.target.value);
                        }}
                      />
                    </label>
                    <label className="space-y-1 text-xs font-medium">
                      <span>Description</span>
                      <Input
                        data-testid="draft-description-input"
                        aria-label="Skill description"
                        value={draftDescription}
                        disabled={!canWriteTeach || saving}
                        onChange={(e) => setDraftDescription(e.target.value)}
                      />
                    </label>
                  </div>

                  {draftSkillMd && (
                    <div className="space-y-1">
                      <span className="text-xs font-medium">SKILL.md</span>
                      <pre
                        data-testid="draft-skill-md"
                        className="m-0 max-h-48 overflow-auto whitespace-pre-wrap border p-3 text-xs"
                        style={{
                          backgroundColor: 'var(--hugo-surface-canvas)',
                          borderColor: 'var(--hugo-fill-border)',
                          borderRadius: 'var(--hugo-radius-sm)',
                          fontFamily: 'var(--hugo-type-font-mono)',
                          color: 'var(--hugo-ink-code)',
                        }}
                      >
                        {draftSkillMd}
                      </pre>
                    </div>
                  )}

                  {draftReplayYaml && (
                    <div className="space-y-1">
                      <span className="text-xs font-medium">replay.yaml</span>
                      <pre
                        data-testid="draft-replay-yaml"
                        className="m-0 max-h-48 overflow-auto whitespace-pre-wrap border p-3 text-xs"
                        style={{
                          backgroundColor: 'var(--hugo-surface-canvas)',
                          borderColor: 'var(--hugo-fill-border)',
                          borderRadius: 'var(--hugo-radius-sm)',
                          fontFamily: 'var(--hugo-type-font-mono)',
                          color: 'var(--hugo-ink-code)',
                        }}
                      >
                        {draftReplayYaml}
                      </pre>
                    </div>
                  )}

                  {saveMessage && (
                    <div
                      data-testid="draft-save-status"
                      role="status"
                      className="border px-3 py-2 text-xs"
                      style={{
                        backgroundColor: 'var(--hugo-status-ok-surface)',
                        borderColor: 'var(--hugo-status-ok)',
                        color: 'var(--hugo-status-ok)',
                        borderRadius: 'var(--hugo-radius-sm)',
                      }}
                    >
                      {saveMessage}
                    </div>
                  )}

                  {testResult && (
                    <div
                      data-testid="draft-test-status"
                      role="status"
                      className="space-y-1 border px-3 py-2 text-xs"
                      style={{
                        backgroundColor:
                          testResult.ok === false
                            ? 'var(--hugo-status-error-surface)'
                            : 'var(--hugo-status-ok-surface)',
                        borderColor:
                          testResult.ok === false
                            ? 'var(--hugo-status-error)'
                            : 'var(--hugo-status-ok)',
                        color:
                          testResult.ok === false
                            ? 'var(--hugo-status-error)'
                            : 'var(--hugo-status-ok)',
                        borderRadius: 'var(--hugo-radius-sm)',
                      }}
                    >
                      <div className="font-medium">
                        {testResult.ok === false
                          ? 'Test run reported validation errors.'
                          : 'Test run started — skill passed validation.'}
                      </div>
                      {testResult.output && <div className="font-mono">{testResult.output}</div>}
                    </div>
                  )}
                </div>
              </CardContent>

              <CardFooter>
                <PermissionGate require={{ obj: 'teach', act: 'write' }} mode="disable">
                  <Button
                    data-testid="draft-save"
                    variant="primary"
                    disabled={!canWriteTeach || saving}
                    onClick={() => void handleSaveDraft()}
                  >
                    {saving ? 'Saving skill…' : 'Save skill'}
                  </Button>
                </PermissionGate>
                <PermissionGate
                  require={
                    savedSkillId !== null
                      ? { obj: 'skill', act: 'write' }
                      : [
                          { obj: 'skill', act: 'write' },
                          { obj: 'teach', act: 'write' },
                        ]
                  }
                  match="all"
                  mode="disable"
                >
                  <Button
                    data-testid="draft-test"
                    variant="outline"
                    disabled={!canTestSkill || testing || saving}
                    onClick={() => void handleTestDraft()}
                  >
                    {testing ? 'Running test…' : 'Test skill'}
                  </Button>
                </PermissionGate>
              </CardFooter>
            </Card>
          )}
        </div>
        )}
      </ScreenState>
    </section>
  );
}

export function TeachRoute() {
  const params = useParams({ strict: false }) as { botId?: string };
  const botId = params.botId ?? '01J0SEED0000000000000B0T01';
  return <TeachScreen key={botId} botId={botId} />;
}
