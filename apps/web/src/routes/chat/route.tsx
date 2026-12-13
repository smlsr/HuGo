import { useCallback, useEffect, useMemo, useRef, useState } from 'react';
import { Link, useNavigate, useParams } from '@tanstack/react-router';
import type {
  ApprovalRequestedData,
  HugoEvent,
  MessageCreatedData,
  PluginInstalledData,
  QuestionAskedData,
  SigninRequestedData,
  SkillProposedData,
  ToolFinishedData,
  ToolStartedData,
} from '@hugo/api-client-ts';
import {
  ApprovalCard,
  Composer,
  DraftSkillCard,
  InstallCard,
  MessageList,
  QuestionCard,
  SignInCard,
  type ActivityItem,
  type ChatTimelineEntry,
} from '../../components/chat';
import {
  Button,
  Card,
  CardContent,
  CardHeader,
  CardTitle,
  Input,
  ScreenState,
  StatusPill,
  type ScreenLifecycleState,
  type StatusTone,
} from '../../components/ui';
import {
  PermissionGate,
  useAuth,
  useOnlineStatus,
  usePermissions,
} from '../../app/auth';
import { createIdempotencyKey, useApiClient } from '../../app/api';
import {
  consumeRunEventStream,
  fetchConversationDetail,
  fetchRunConversationId,
  formatCanonicalModelRef,
  formatMicrosUsd,
  isAutoCreatedPlaceholderTitle,
  isChatModelProfileSelectable,
  matchTaskConversationId,
  pickFallbackPopulatedConversation,
  useCancelRunMutation,
  useChatBotQuery,
  useChatBotTasksQuery,
  useChatConversationsQuery,
  useChatMessagesQuery,
  useChatModelProfilesQuery,
  useCreateConversationMutation,
  useCreateModelProfileMutation,
  useInferenceModelsQuery,
  useRunUsageQuery,
  useSendMessageMutation,
  useUploadAttachmentMutation,
  type BotTask,
  type Conversation,
  type InferenceModel,
  type ModelSelection,
  type SavedModelProfile,
} from './queries';

export type ModelLockMode =
  | 'unrestricted'
  | 'curated'
  | 'profile_locked'
  | 'cloud_auto_only';

export type ReasoningEffortLevel = NonNullable<ModelSelection['reasoning_effort']>;

export interface SavedModelProfileOption {
  id: string;
  name: string;
  description: string;
  scope?: string;
  owner_user_id?: string;
  bot_id?: string;
}

export interface ChatModelPolicyView {
  lockMode: ModelLockMode;
  allowProfile?: boolean;
  allowManual?: boolean;
  allowCustomProfileText?: boolean;
  maxReasoningEffort?: ReasoningEffortLevel;
}

export type RunEventSubscriber = (
  runId: string,
  onEvent: (event: HugoEvent) => void,
) => () => void;

export interface ChatRouteProps {
  botId?: string;
  conversationId?: string;
  /** Optional policy override for deterministic CR-010 governance tests (e.g. `cloud_auto_only`). */
  modelPolicy?: ChatModelPolicyView;
  /** Optional saved profiles for the `PROFILE` tab in the inline model selector. */
  savedProfiles?: readonly SavedModelProfileOption[];
  /** Optional callback when saving an inline custom profile (`model-profile-save-inline`). */
  onSaveInlineProfile?: (profileText: string) => Promise<SavedModelProfileOption> | SavedModelProfileOption;
  /** Optional custom SSE event subscriber (tests inject deterministic run event streams). */
  subscribeRunEvents?: RunEventSubscriber;
}

const EFFORT_LEVELS: readonly ReasoningEffortLevel[] = [
  'low',
  'medium',
  'high',
  'max',
] as const;

const EFFORT_ORDER: Readonly<Record<ReasoningEffortLevel, number>> = {
  none: 0,
  auto: 0,
  low: 1,
  medium: 2,
  high: 3,
  max: 4,
};

function readBotMainModel(
  models: Record<string, unknown> | undefined,
): { engine?: string; model?: string } {
  if (!models || typeof models !== 'object') return {};
  const main = models.main;
  if (!main || typeof main !== 'object') return {};
  const rec = main as Record<string, unknown>;
  return {
    engine: typeof rec.engine === 'string' ? rec.engine : undefined,
    model: typeof rec.model === 'string' ? rec.model : undefined,
  };
}

const RESEARCH_STAGES = [
  'Searching',
  'Fetching',
  'Verifying',
  'Synthesizing',
] as const;

function providerDisplayName(provider: InferenceModel['provider']): string {
  switch (provider) {
    case 'xai':
      return 'xAI';
    case 'anthropic':
      return 'Anthropic';
    case 'openai':
      return 'OpenAI';
    case 'google':
      return 'Google';
    case 'hugo':
      return 'HUGO';
    default:
      return provider;
  }
}

function formatSelectionPillLabel(
  selection: ModelSelection,
  profiles: readonly SavedModelProfileOption[],
  lockedAuto: boolean,
): string {
  if (lockedAuto) {
    return 'CLOUD (Managed)';
  }
  switch (selection.mode) {
    case 'cloud':
      return selection.reasoning_effort
        ? `CLOUD · ${selection.reasoning_effort}`
        : 'CLOUD';
    case 'profile': {
      const matched = profiles.find((p) => p.id === selection.profile_id);
      if (matched) return `PROFILE · ${matched.name}`;
      if (selection.profile_text) return `PROFILE · Custom`;
      return 'PROFILE';
    }
    case 'manual': {
      const ref = selection.model_ref ?? 'Select model';
      return selection.reasoning_effort
        ? `MANUAL · ${ref} (${selection.reasoning_effort})`
        : `MANUAL · ${ref}`;
    }
    default: {
      const _exhaustive: never = selection.mode;
      return _exhaustive;
    }
  }
}

function taskStatusMeta(status?: string): { tone: StatusTone; label: string } {
  const normalized = (status ?? '').trim().toLowerCase();
  switch (normalized) {
    case 'done':
    case 'completed':
      return { tone: 'ok', label: 'Done' };
    case 'running':
    case 'in_progress':
      return { tone: 'info', label: 'Running' };
    case 'failed':
    case 'error':
      return { tone: 'error', label: 'Failed' };
    case 'cancelled':
    case 'interrupted':
      return { tone: 'warn', label: 'Cancelled' };
    default:
      return {
        tone: 'idle',
        label: normalized ? `${normalized[0]!.toUpperCase()}${normalized.slice(1)}` : 'Recorded',
      };
  }
}

interface LiveRunTimelineState {
  streamingEntryId: string | null;
  streamingText: string;
  resolvedModel: string | null;
  activities: ActivityItem[];
  approvals: ApprovalRequestedData[];
  questions: QuestionAskedData[];
  draftSkills: SkillProposedData[];
  installs: Array<PluginInstalledData & { permissions: string[]; description?: string }>;
  signIns: SigninRequestedData[];
}

function emptyLiveState(): LiveRunTimelineState {
  return {
    streamingEntryId: null,
    streamingText: '',
    resolvedModel: null,
    activities: [],
    approvals: [],
    questions: [],
    draftSkills: [],
    installs: [],
    signIns: [],
  };
}

export function ChatRoute({
  botId: propBotId,
  conversationId: propConversationId,
  modelPolicy,
  savedProfiles: initialSavedProfiles,
  onSaveInlineProfile,
  subscribeRunEvents,
}: ChatRouteProps = {}) {
  const api = useApiClient();
  const online = useOnlineStatus();
  const navigate = useNavigate();
  const { user } = useAuth();
  const { hasPermission } = usePermissions();

  const routeParams = useParams({ strict: false }) as {
    botId?: string;
    conversationId?: string;
  };
  const botId = propBotId ?? routeParams.botId ?? '';
  const conversationId = propConversationId ?? routeParams.conversationId ?? '';

  const canWriteConversation = hasPermission('conversation', 'write');
  const canReadRuns = hasPermission('run', 'read');
  const canCancelRun =
    hasPermission('run', 'write') || hasPermission('conversation', 'write');
  const canAnswerApproval = hasPermission('approval', 'answer');
  const canWriteProfile = hasPermission('model_profile', 'write');
  const canReadProfile = hasPermission('model_profile', 'read') || canWriteProfile;
  const canStartResearch =
    hasPermission('research', 'write') || hasPermission('conversation', 'write');

  const botQuery = useChatBotQuery(botId, online);
  const canonicalBotId = botQuery.data?.id ?? '';
  const resolvedBotId = canonicalBotId || botId;
  const conversationsQuery = useChatConversationsQuery(botId, online);
  const botTasksQuery = useChatBotTasksQuery(resolvedBotId, canReadRuns && online);
  const messagesQuery = useChatMessagesQuery(conversationId, online);
  const modelsQuery = useInferenceModelsQuery(online);
  const modelProfilesQuery = useChatModelProfilesQuery(
    canonicalBotId,
    initialSavedProfiles === undefined &&
      canReadProfile &&
      online &&
      Boolean(canonicalBotId),
  );

  const sendMessageMutation = useSendMessageMutation();
  const createConversationMutation = useCreateConversationMutation();
  const cancelRunMutation = useCancelRunMutation();
  const uploadAttachmentMutation = useUploadAttachmentMutation();
  const createModelProfileMutation = useCreateModelProfileMutation(resolvedBotId, user?.id);

  const [optimisticMessages, setOptimisticMessages] = useState<
    Array<{ id: string; message: MessageCreatedData; resolvedModel?: string }>
  >([]);
  const [liveState, setLiveState] = useState<LiveRunTimelineState>(emptyLiveState);
  const [activeRunId, setActiveRunId] = useState<string | null>(null);
  const [lastCompletedRunId, setLastCompletedRunId] = useState<string | null>(null);
  const [usageOpen, setUsageOpen] = useState(false);
  const [queuedNotice, setQueuedNotice] = useState(false);
  const [actionError, setActionError] = useState<string | null>(null);
  const [pendingAttachments, setPendingAttachments] = useState<
    Array<{ ref: string; name: string; mimeType: string }>
  >([]);
  const attachmentUploadsRef = useRef<
    Map<File, Promise<{ ref: string; name: string; mimeType: string; sha256: string }>>
  >(new Map());
  const uploadGenerationRef = useRef(0);
  const explicitlyOpenedConvIdsRef = useRef<Set<string>>(new Set());
  const autoRedirectedFromRef = useRef<Set<string>>(new Set());
  const taskLookupSeqRef = useRef(0);
  const taskLookupAbortRef = useRef<AbortController | null>(null);
  const [openingTaskSlug, setOpeningTaskSlug] = useState<string | null>(null);

  const cancelPendingTaskLookup = useCallback(() => {
    taskLookupSeqRef.current += 1;
    taskLookupAbortRef.current?.abort();
    taskLookupAbortRef.current = null;
    setOpeningTaskSlug(null);
  }, []);

  useEffect(() => {
    return () => {
      cancelPendingTaskLookup();
    };
  }, [botId, conversationId, cancelPendingTaskLookup]);

  // CR-009 Research Mode state
  const [researchMode, setResearchMode] = useState(false);
  const [researchStageIndex, setResearchStageIndex] = useState<number | null>(null);

  // CR-010 Inline Model Selector state
  const effectiveLockMode: ModelLockMode = modelPolicy?.lockMode ?? 'unrestricted';
  const lockedAuto = effectiveLockMode === 'cloud_auto_only';
  const allowProfile = !lockedAuto && (modelPolicy?.allowProfile ?? true);
  const allowManual =
    !lockedAuto &&
    effectiveLockMode !== 'profile_locked' &&
    (modelPolicy?.allowManual ?? true);
  const allowCustomProfileText =
    allowProfile && (modelPolicy?.allowCustomProfileText ?? true);
  const maxEffort: ReasoningEffortLevel = modelPolicy?.maxReasoningEffort ?? 'max';

  const [extraProfiles, setExtraProfiles] = useState<SavedModelProfileOption[]>([]);
  const profiles = useMemo<SavedModelProfileOption[]>(() => {
    const rawBase: readonly SavedModelProfile[] =
      initialSavedProfiles ?? modelProfilesQuery.data ?? [];
    const base = rawBase.filter((profile) =>
      isChatModelProfileSelectable(profile, {
        currentUserId: user?.id,
        botId: resolvedBotId,
      }),
    );
    if (extraProfiles.length === 0) {
      return [...base];
    }
    const merged: SavedModelProfileOption[] = [...base];
    for (const item of extraProfiles) {
      if (!merged.some((p) => p.id === item.id)) {
        merged.push(item);
      }
    }
    return merged;
  }, [initialSavedProfiles, modelProfilesQuery.data, extraProfiles, user?.id, resolvedBotId]);
  const [selection, setSelection] = useState<ModelSelection>({ mode: 'cloud' });
  const [selectorOpen, setSelectorOpen] = useState(false);
  const [manualSearch, setManualSearch] = useState('');
  const [customProfileText, setCustomProfileText] = useState('');
  const [savingProfile, setSavingProfile] = useState(false);

  const updateSelection = useCallback(
    (updater: ModelSelection | ((prev: ModelSelection) => ModelSelection)) => {
      setSelection(updater);
    },
    [],
  );

  const prevConvKeyRef = useRef(`${botId}:${conversationId}`);

  // Reset per-conversation ephemeral state only when switching conversations or bots.
  useEffect(() => {
    const nextKey = `${botId}:${conversationId}`;
    if (prevConvKeyRef.current === nextKey) {
      return;
    }
    prevConvKeyRef.current = nextKey;
    uploadGenerationRef.current += 1;
    attachmentUploadsRef.current.clear();
    setOptimisticMessages([]);
    setLiveState(emptyLiveState());
    setActiveRunId(null);
    setLastCompletedRunId(null);
    setPendingAttachments([]);
    setUsageOpen(false);
    setQueuedNotice(false);
    setActionError(null);
    setResearchStageIndex(null);
  }, [conversationId, botId]);

  // Seed default selection from bot configuration when loaded.
  useEffect(() => {
    if (lockedAuto) {
      setSelection({ mode: 'cloud' });
      return;
    }
    const botDefault = botQuery.data?.default_selection;
    if (botDefault) {
      setSelection(botDefault);
    }
  }, [botQuery.data?.default_selection, lockedAuto]);

  // Track latest run ID from loaded messages for usage receipt inspection.
  useEffect(() => {
    const msgs = messagesQuery.data ?? [];
    let latestRunId: string | null = null;
    for (let i = msgs.length - 1; i >= 0; i -= 1) {
      if (msgs[i]?.runId) {
        latestRunId = msgs[i]!.runId!;
        break;
      }
    }
    setLastCompletedRunId(latestRunId);
  }, [messagesQuery.data]);

  const usageRunId = activeRunId ?? lastCompletedRunId;
  const runUsageQuery = useRunUsageQuery(usageRunId, usageOpen && online);

  const finalizeRunStream = useCallback((finishedId?: string | null) => {
    setLiveState((prev) => {
      if (prev.streamingText.trim() !== '') {
        const finalId = prev.streamingEntryId ?? `reply-${finishedId ?? Date.now()}`;
        setOptimisticMessages((existing) =>
          existing.some((m) => m.id === finalId)
            ? existing
            : [
                ...existing,
                {
                  id: finalId,
                  message: {
                    id: finalId,
                    role: 'assistant',
                    blocks: [{ kind: 'text', text: prev.streamingText }],
                  },
                  resolvedModel: prev.resolvedModel ?? undefined,
                },
              ],
        );
      }
      return {
        ...prev,
        streamingEntryId: null,
        streamingText: '',
      };
    });
    if (finishedId) {
      setLastCompletedRunId(finishedId);
    }
    setActiveRunId((prev) => (!finishedId || prev === finishedId ? null : prev));
    setResearchStageIndex((prev) => (prev !== null ? RESEARCH_STAGES.length - 1 : null));
  }, []);

  const handleStreamEvent = useCallback(
    (event: HugoEvent) => {
      const eventType = event.type as string;
      if (eventType === 'run.metadata') {
        const data = event.data as unknown as Record<string, unknown> | undefined;
        const resolved =
          typeof data?.resolved_model === 'string' ? data.resolved_model : null;
        if (resolved) {
          setLiveState((prev) => ({ ...prev, resolvedModel: resolved }));
        }
        // Do NOT clear `activeRunId` on initial `run.metadata`: terminal-run replay
        // emits `run.metadata` first, followed by replayed frames and stream EOF.
        return;
      }
      if (eventType === 'run.completed' || eventType === 'run.done') {
        finalizeRunStream(event.run_id ?? activeRunId);
        return;
      }
      switch (event.type) {
        case 'run.started': {
          const data = event.data as unknown as Record<string, unknown> | undefined;
          const resolved =
            typeof data?.resolved_model === 'string' ? data.resolved_model : null;
          if (resolved) {
            setLiveState((prev) => ({ ...prev, resolvedModel: resolved }));
          }
          break;
        }
        case 'run.delta': {
          const delta = event.data.text ?? '';
          setLiveState((prev) => ({
            ...prev,
            streamingEntryId: prev.streamingEntryId ?? `stream-${event.run_id ?? 'run'}`,
            streamingText: `${prev.streamingText}${delta}`,
          }));
          break;
        }
        case 'message.created': {
          const data = event.data as MessageCreatedData;
          setLiveState((prev) => ({
            ...prev,
            streamingEntryId: null,
            streamingText: '',
          }));
          setOptimisticMessages((prev) => {
            if (prev.some((m) => m.id === data.id)) return prev;
            return [
              ...prev,
              {
                id: data.id,
                message: data,
              },
            ];
          });
          break;
        }
        case 'tool.started': {
          const data = event.data as ToolStartedData;
          setLiveState((prev) => ({
            ...prev,
            activities: [...prev.activities, { state: 'running', data }],
          }));
          break;
        }
        case 'tool.finished': {
          const raw = event.data as ToolFinishedData;
          const data: ToolFinishedData = {
            ...raw,
            outcome: raw.outcome ?? 'ok',
          };
          setLiveState((prev) => {
            const idx = prev.activities.findIndex((a) => a.data.call_id === data.call_id);
            if (idx === -1) {
              return {
                ...prev,
                activities: [...prev.activities, { state: 'finished', data }],
              };
            }
            const next = [...prev.activities];
            next[idx] = { state: 'finished', data };
            return { ...prev, activities: next };
          });
          break;
        }
        case 'approval.requested': {
          const data = event.data as ApprovalRequestedData;
          setLiveState((prev) =>
            prev.approvals.some((a) => a.id === data.id)
              ? prev
              : { ...prev, approvals: [...prev.approvals, data] },
          );
          break;
        }
        case 'question.asked': {
          const data = event.data as QuestionAskedData;
          setLiveState((prev) =>
            prev.questions.some((q) => q.id === data.id)
              ? prev
              : { ...prev, questions: [...prev.questions, data] },
          );
          break;
        }
        case 'skill.proposed': {
          const data = event.data as SkillProposedData;
          setLiveState((prev) =>
            prev.draftSkills.some((s) => s.id === data.id)
              ? prev
              : { ...prev, draftSkills: [...prev.draftSkills, data] },
          );
          break;
        }
        case 'plugin.installed': {
          const data = event.data as PluginInstalledData & {
            permissions?: string[];
            description?: string;
          };
          setLiveState((prev) =>
            prev.installs.some((p) => p.name === data.name && p.version === data.version)
              ? prev
              : {
                  ...prev,
                  installs: [
                    ...prev.installs,
                    {
                      ...data,
                      permissions: Array.isArray(data.permissions) ? data.permissions : [],
                      description: data.description,
                    },
                  ],
                },
          );
          break;
        }
        case 'signin.requested': {
          const data = event.data as SigninRequestedData;
          setLiveState((prev) =>
            prev.signIns.some((s) => s.request_id === data.request_id)
              ? prev
              : { ...prev, signIns: [...prev.signIns, data] },
          );
          break;
        }
        case 'run.finished':
        case 'run.cancelled':
        case 'run.failed':
        case 'run.interrupted': {
          finalizeRunStream(event.run_id ?? activeRunId);
          break;
        }
        default:
          break;
      }
    },
    [activeRunId, finalizeRunStream],
  );

  const streamAbortRef = useRef<AbortController | null>(null);

  // Connect to SSE stream whenever a live run is active.
  useEffect(() => {
    if (!activeRunId || !online) {
      return;
    }
    if (subscribeRunEvents) {
      return subscribeRunEvents(activeRunId, handleStreamEvent);
    }
    const currentRunId = activeRunId;
    const controller = new AbortController();
    streamAbortRef.current = controller;
    void consumeRunEventStream(api, currentRunId, handleStreamEvent, controller.signal)
      .then(() => {
        if (!controller.signal.aborted) {
          finalizeRunStream(currentRunId);
        }
      })
      .catch(() => {
        if (!controller.signal.aborted) {
          finalizeRunStream(currentRunId);
        }
      });
    return () => {
      controller.abort();
      if (streamAbortRef.current === controller) {
        streamAbortRef.current = null;
      }
    };
  }, [activeRunId, online, subscribeRunEvents, api, handleStreamEvent, finalizeRunStream]);

  const ensureFileUploaded = useCallback(
    (file: File) => {
      const existing = attachmentUploadsRef.current.get(file);
      if (existing) {
        return existing;
      }
      const promise = uploadAttachmentMutation
        .mutateAsync({ file, botId: botId || undefined })
        .catch((err: unknown) => {
          attachmentUploadsRef.current.delete(file);
          throw err;
        });
      attachmentUploadsRef.current.set(file, promise);
      return promise;
    },
    [uploadAttachmentMutation, botId],
  );

  const handleAttachFiles = useCallback(
    async (files: File[]) => {
      if (!online || files.length === 0) return;
      setActionError(null);
      const gen = uploadGenerationRef.current;
      try {
        const uploaded = await Promise.all(files.map((file) => ensureFileUploaded(file)));
        if (uploadGenerationRef.current !== gen) {
          return;
        }
        setPendingAttachments((prev) => {
          const next = [...prev];
          for (const item of uploaded) {
            if (!next.some((existing) => existing.ref === item.ref && existing.name === item.name)) {
              next.push(item);
            }
          }
          return next;
        });
      } catch (err: unknown) {
        if (uploadGenerationRef.current === gen) {
          setActionError(
            err instanceof Error ? err.message : 'Unable to upload attachment.',
          );
        }
      }
    },
    [online, ensureFileUploaded],
  );

  const handleSend = useCallback(
    async (text: string, files: File[]) => {
      if (!canWriteConversation || !online || !conversationId) {
        return;
      }
      explicitlyOpenedConvIdsRef.current.add(conversationId);
      setActionError(null);
      setQueuedNotice(false);

      let attachmentsToSend: Array<{ ref: string; name: string; mimeType: string }> = [];
      if (files.length > 0) {
        try {
          attachmentsToSend = await Promise.all(
            files.map((file) => ensureFileUploaded(file)),
          );
        } catch (err: unknown) {
          uploadGenerationRef.current += 1;
          setPendingAttachments([]);
          for (const file of files) {
            attachmentUploadsRef.current.delete(file);
          }
          setActionError(
            err instanceof Error ? err.message : 'Unable to upload attachment.',
          );
          return;
        }
        for (const file of files) {
          attachmentUploadsRef.current.delete(file);
        }
      } else {
        attachmentsToSend = [...pendingAttachments];
      }

      uploadGenerationRef.current += 1;
      setPendingAttachments([]);

      const optimisticId = `local-${Date.now()}`;
      const userBlocks: MessageCreatedData['blocks'] = [];
      if (text.trim() !== '') {
        userBlocks.push({ kind: 'text', text: text.trim() });
      }
      for (const att of attachmentsToSend) {
        userBlocks.push({ kind: 'image', ref: att.ref, mime_type: att.mimeType });
      }
      setOptimisticMessages((prev) => [
        ...prev,
        {
          id: optimisticId,
          message: { id: optimisticId, role: 'user', blocks: userBlocks },
        },
      ]);
      if (researchMode) {
        setResearchStageIndex(0);
      }

      const effectiveSelection: ModelSelection = lockedAuto
        ? { mode: 'cloud' }
        : selection;

      try {
        const outcome = await sendMessageMutation.mutateAsync({
          conversationId,
          text,
          attachmentRefs: attachmentsToSend,
          selection: effectiveSelection,
          researchMode,
        });

        if (outcome.queued) {
          setQueuedNotice(true);
        } else if (outcome.runId) {
          setLiveState((prev) => ({
            ...emptyLiveState(),
            resolvedModel: outcome.resolvedModel ?? prev.resolvedModel,
          }));
          setActiveRunId(outcome.runId);
          setLastCompletedRunId(outcome.runId);
        }
      } catch (err: unknown) {
        setOptimisticMessages((prev) => prev.filter((m) => m.id !== optimisticId));
        setResearchStageIndex(null);
        setActionError(
          err instanceof Error ? err.message : 'Unable to send message.',
        );
      }
    },
    [
      canWriteConversation,
      online,
      conversationId,
      pendingAttachments,
      ensureFileUploaded,
      researchMode,
      lockedAuto,
      selection,
      sendMessageMutation,
    ],
  );

  const handleCancelRun = useCallback(async () => {
    if (!activeRunId || !canCancelRun || cancelRunMutation.isPending) {
      return;
    }
    setActionError(null);
    try {
      await cancelRunMutation.mutateAsync(activeRunId);
      setLastCompletedRunId(activeRunId);
      setActiveRunId(null);
    } catch (err: unknown) {
      setActionError(
        err instanceof Error ? err.message : 'Unable to stop the running turn.',
      );
    }
  }, [activeRunId, canCancelRun, cancelRunMutation]);

  const handleNewConversation = useCallback(async () => {
    if (!canWriteConversation || !online || createConversationMutation.isPending) {
      return;
    }
    cancelPendingTaskLookup();
    setActionError(null);
    try {
      const created = await createConversationMutation.mutateAsync({
        botId,
        selection: lockedAuto ? { mode: 'cloud' } : selection,
      });
      if (created.id) {
        explicitlyOpenedConvIdsRef.current.add(created.id);
        await navigate({
          to: `/bots/${encodeURIComponent(botId)}/c/${encodeURIComponent(created.id)}`,
        });
      }
    } catch (err: unknown) {
      setActionError(
        err instanceof Error ? err.message : 'Unable to start a new conversation.',
      );
    }
  }, [
    canWriteConversation,
    online,
    createConversationMutation,
    cancelPendingTaskLookup,
    botId,
    lockedAuto,
    selection,
    navigate,
  ]);

  const handleSaveInlineProfile = useCallback(async () => {
    const trimmed = customProfileText.trim();
    const awaitingCanonicalBotId =
      !onSaveInlineProfile && initialSavedProfiles === undefined && !canonicalBotId;
    if (!trimmed || !canWriteProfile || savingProfile || !online || awaitingCanonicalBotId) {
      return;
    }
    setActionError(null);
    setSavingProfile(true);
    try {
      const fallbackModelRef = modelsQuery.data?.[0]
        ? formatCanonicalModelRef(modelsQuery.data[0])
        : 'cloud:hugo/smart';
      const saved = onSaveInlineProfile
        ? await onSaveInlineProfile(trimmed)
        : await createModelProfileMutation.mutateAsync({
            name: trimmed.slice(0, 48),
            instructions: trimmed,
            fallbackModelRef,
            defaultReasoningEffort: selection.reasoning_effort ?? 'auto',
          });
      if (onSaveInlineProfile) {
        setExtraProfiles((prev) =>
          prev.some((p) => p.id === saved.id) ? prev : [...prev, saved],
        );
      }
      updateSelection((prev) => ({
        mode: 'profile',
        profile_id: saved.id,
        reasoning_effort: prev.reasoning_effort,
      }));
      setCustomProfileText('');
    } catch (err: unknown) {
      setActionError(
        err instanceof Error ? err.message : 'Unable to save model profile.',
      );
    } finally {
      setSavingProfile(false);
    }
  }, [
    customProfileText,
    canWriteProfile,
    savingProfile,
    online,
    initialSavedProfiles,
    canonicalBotId,
    modelsQuery.data,
    onSaveInlineProfile,
    createModelProfileMutation,
    selection.reasoning_effort,
    updateSelection,
  ]);

  // Build unified timeline entries combining server messages, optimistic messages, streaming turn, tool rows, and inline cards.
  const timelineEntries = useMemo<ChatTimelineEntry[]>(() => {
    const entries: ChatTimelineEntry[] = [];
    const seen = new Set<string>();

    for (const msg of messagesQuery.data ?? []) {
      seen.add(msg.id);
      entries.push({
        id: msg.id,
        message: msg.message,
        card: msg.resolvedModel ? (
          <span
            data-testid="resolved-model-badge"
            className="inline-block font-mono text-xs"
            style={{ color: 'var(--hugo-ink-muted)' }}
          >
            Resolved model: {msg.resolvedModel}
          </span>
        ) : undefined,
      });
    }

    for (const opt of optimisticMessages) {
      if (seen.has(opt.id)) continue;
      seen.add(opt.id);
      entries.push({
        id: opt.id,
        message: opt.message,
        card: opt.resolvedModel ? (
          <span
            data-testid="resolved-model-badge"
            className="inline-block font-mono text-xs"
            style={{ color: 'var(--hugo-ink-muted)' }}
          >
            Resolved model: {opt.resolvedModel}
          </span>
        ) : undefined,
      });
    }

    if (liveState.activities.length > 0) {
      entries.push({
        id: 'live-activities',
        activities: liveState.activities,
      });
    }

    if (liveState.streamingEntryId !== null || liveState.streamingText !== '') {
      entries.push({
        id: liveState.streamingEntryId ?? 'streaming',
        streaming: true,
        message: {
          id: liveState.streamingEntryId ?? 'streaming',
          role: 'assistant',
          blocks: [{ kind: 'text', text: liveState.streamingText }],
        },
        card: liveState.resolvedModel ? (
          <span
            data-testid="resolved-model-badge"
            className="inline-block font-mono text-xs"
            style={{ color: 'var(--hugo-ink-muted)' }}
          >
            Resolved model: {liveState.resolvedModel}
          </span>
        ) : undefined,
      });
    }

    for (const approval of liveState.approvals) {
      entries.push({
        id: `approval-${approval.id}`,
        card: (
          <ApprovalCard
            approval={approval}
            canAnswer={canAnswerApproval}
            onAnswer={(answer) =>
              api.POST('/api/v1/approvals/{approvalId}/answer', {
                params: { path: { approvalId: approval.id } },
                body: { answer },
                headers: { 'Idempotency-Key': createIdempotencyKey('approval-ans') },
              })
            }
          />
        ),
      });
    }

    for (const question of liveState.questions) {
      const isSecretRequest = question.kind === 'request_secret';
      const canAnswerQuestion = isSecretRequest
        ? canWriteConversation && hasPermission('credential', 'write')
        : canWriteConversation;
      entries.push({
        id: `question-${question.id}`,
        card: (
          <QuestionCard
            question={question}
            canAnswer={canAnswerQuestion}
            onAnswer={async (payload) => {
              if (payload.kind === 'request_secret') {
                const secretValue = payload.selected?.trim() ?? '';
                if (!secretValue) {
                  return { error: new Error('Secret value is required.') };
                }
                const ulidPattern = /^[0-9A-HJKMNP-TV-Z]{26}$/;
                const sanitizedId = payload.id.replace(/[^a-zA-Z0-9_.:-]/g, '-').slice(0, 110);
                const credentialName = `question:${sanitizedId || 'secret'}`;
                const credRes = await api.POST('/api/v1/credentials', {
                  body: {
                    name: credentialName,
                    scope: 'user',
                    kind: 'api_token',
                    ...(ulidPattern.test(botId) ? { allowed_bot_ids: [botId] } : {}),
                    payload: { token: secretValue },
                  },
                  headers: { 'Idempotency-Key': createIdempotencyKey('cred-store') },
                });
                if (credRes.response.status === 409) {
                  return {
                    error: new Error(
                      `A Vault credential named "${credentialName}" already exists.`,
                    ),
                    response: credRes.response,
                  };
                }
                const credentialId = credRes.data?.id;
                if (!credRes.response.ok || !credentialId) {
                  return credRes;
                }
                // Immediately unmount the secret card so the input value is purged from React state/DOM.
                setLiveState((prev) => ({
                  ...prev,
                  questions: prev.questions.filter((q) => q.id !== payload.id),
                }));
                const noticeText = `Saved as credential ${credentialName}`;
                const confirmId = `secret-stored-${payload.id}`;
                setOptimisticMessages((prev) =>
                  prev.some((m) => m.id === confirmId)
                    ? prev
                    : [
                        ...prev,
                        {
                          id: confirmId,
                          message: {
                            id: confirmId,
                            role: 'user',
                            blocks: [{ kind: 'text', text: noticeText }],
                          },
                        },
                      ],
                );
                // Plain-text non-secret confirmation only (no secret plaintext, no invented block kinds; see G-052).
                return api.POST('/api/v1/conversations/{conversationId}/messages', {
                  params: { path: { conversationId } },
                  body: {
                    blocks: [{ kind: 'text', text: noticeText }],
                  },
                  headers: { 'Idempotency-Key': createIdempotencyKey('question-ans') },
                });
              }
              return api.POST('/api/v1/conversations/{conversationId}/messages', {
                params: { path: { conversationId } },
                body: {
                  blocks: [{ kind: 'text', text: payload.selected ?? '' }],
                },
                headers: { 'Idempotency-Key': createIdempotencyKey('question-ans') },
              });
            }}
          />
        ),
      });
    }

    for (const draft of liveState.draftSkills) {
      entries.push({
        id: `draft-skill-${draft.id}`,
        card: (
          <DraftSkillCard
            draft={draft}
            canSave={hasPermission('skill', 'write')}
            canTest={canWriteConversation}
            onSave={async (d) => {
              // Fetch the actual drafted SKILL.md bundle file instead of synthesizing a stub (G-053).
              const fileRes = await api.GET('/api/v1/skills/{skillId}/files/content', {
                params: {
                  path: { skillId: d.id },
                  query: { path: 'SKILL.md', encoding: 'utf8' },
                },
              });
              const skillMd = fileRes.data?.content;
              if (!fileRes.response.ok || typeof skillMd !== 'string' || skillMd.trim() === '') {
                return {
                  error: new Error(
                    'Unable to save draft skill: drafted SKILL.md content is not available on the server yet (G-053).',
                  ),
                  response: fileRes.response,
                };
              }
              return api.POST('/api/v1/skills', {
                body: {
                  bot_id: botId,
                  source: 'authored',
                  skill_md: skillMd,
                  ...(d.digest ? { expected_digest: d.digest } : {}),
                },
                headers: { 'Idempotency-Key': createIdempotencyKey('skill-save') },
              });
            }}
            onTest={(d) =>
              api.POST('/api/v1/skills/{skillId}/test', {
                params: { path: { skillId: d.id } },
                body: { bot_id: botId },
                headers: { 'Idempotency-Key': createIdempotencyKey('skill-test') },
              })
            }
          />
        ),
      });
    }

    for (const plugin of liveState.installs) {
      entries.push({
        id: `install-${plugin.name}-${plugin.version}`,
        card: (
          <InstallCard
            plugin={plugin}
            canInstall={hasPermission('plugin', 'admin')}
            onConsent={(answer) =>
              api.POST('/api/v1/plugins/install', {
                body: {
                  name: answer.name,
                  version: answer.version,
                  digest: answer.digest,
                  signature_ok: plugin.signature_ok === true,
                  consent: { granted: true, digest: answer.digest },
                },
                headers: { 'Idempotency-Key': createIdempotencyKey('plugin-install') },
              })
            }
          />
        ),
      });
    }

    for (const signIn of liveState.signIns) {
      entries.push({
        id: `signin-${signIn.request_id}`,
        card: (
          <SignInCard
            request={signIn}
            canControl={hasPermission('computer', 'control')}
            onTakeOver={(req) =>
              api.POST('/api/v1/sign-in-requests/{requestId}/take-over', {
                params: { path: { requestId: req.request_id } },
                body: {},
                headers: { 'Idempotency-Key': createIdempotencyKey('signin-takeover') },
              })
            }
            onFinish={(req) =>
              api.POST('/api/v1/sign-in-requests/{requestId}/finish', {
                params: { path: { requestId: req.request_id } },
                body: {},
                headers: { 'Idempotency-Key': createIdempotencyKey('signin-finish') },
              })
            }
          />
        ),
      });
    }

    return entries;
  }, [
    messagesQuery.data,
    optimisticMessages,
    liveState,
    canAnswerApproval,
    canWriteConversation,
    hasPermission,
    api,
    botId,
    conversationId,
  ]);

  // Build searchable manual model catalog combining cloud InferenceModels + bot local engine.
  const manualModelOptions = useMemo(() => {
    const cloudEntries = (modelsQuery.data ?? []).map((model) => ({
      ref: formatCanonicalModelRef(model),
      label: model.display_name,
      providerBadge: providerDisplayName(model.provider),
      vision: model.vision,
      tools: model.tool_calls,
      reasoning: model.reasoning_effort,
      source: 'cloud' as const,
    }));

    const mainRole = readBotMainModel(
      botQuery.data?.models as Record<string, unknown> | undefined,
    );
    const localEngine = mainRole.engine ?? 'fake';
    const localModel = mainRole.model ?? 'fake-smart';
    const localEntry = {
      ref: `local:${localEngine}/${localModel}`,
      label: `${localModel} (${localEngine})`,
      providerBadge: 'Local',
      vision: false,
      tools: true,
      reasoning: false,
      source: 'local' as const,
    };

    const all = [...cloudEntries, localEntry];
    const q = manualSearch.trim().toLowerCase();
    if (!q) return all;
    return all.filter(
      (entry) =>
        entry.ref.toLowerCase().includes(q) ||
        entry.label.toLowerCase().includes(q) ||
        entry.providerBadge.toLowerCase().includes(q),
    );
  }, [modelsQuery.data, botQuery.data?.models, manualSearch]);

  const permittedEfforts = useMemo(
    () =>
      EFFORT_LEVELS.filter(
        (level) => EFFORT_ORDER[level] <= EFFORT_ORDER[maxEffort],
      ),
    [maxEffort],
  );

  const botName = botQuery.data?.name ?? (botId || 'Bot');
  const allConversations = conversationsQuery.data ?? [];
  const activeConversation = allConversations.find((c) => c.id === conversationId);

  const directConversations = useMemo(
    () =>
      allConversations.filter((conv) => {
        const id = conv.id?.trim() ?? '';
        if (!id) return false;
        const kind = (conv.kind ?? 'direct').trim();
        return kind === 'direct';
      }),
    [allConversations],
  );

  const visibleTranscripts = useMemo(() => {
    const named: Conversation[] = [];
    const placeholders: Conversation[] = [];
    for (const conv of [...directConversations].reverse()) {
      if (isAutoCreatedPlaceholderTitle(conv.title)) {
        placeholders.push(conv);
      } else {
        named.push(conv);
      }
    }
    return [...named, ...placeholders];
  }, [directConversations]);

  const namedRunTasks = useMemo(
    () => (botTasksQuery.data ?? []).filter((task) => task.kind === 'run'),
    [botTasksQuery.data],
  );

  const activeTask = useMemo(() => {
    if (!activeConversation) return undefined;
    return namedRunTasks.find(
      (task) => matchTaskConversationId(task, [activeConversation]) === activeConversation.id,
    );
  }, [activeConversation, namedRunTasks]);

  // If a bot click landed on an empty auto-created "Chat with <bot>" placeholder while
  // populated transcripts exist, automatically switch to the newest populated transcript.
  useEffect(() => {
    if (
      !online ||
      !botId ||
      !conversationId ||
      !messagesQuery.isSuccess ||
      messagesQuery.isFetching ||
      messagesQuery.isStale ||
      !conversationsQuery.isSuccess ||
      conversationsQuery.isFetching
    ) {
      return;
    }
    if (
      (messagesQuery.data?.length ?? 0) > 0 ||
      optimisticMessages.length > 0 ||
      activeRunId !== null ||
      openingTaskSlug !== null ||
      queuedNotice ||
      sendMessageMutation.isPending ||
      liveState.streamingText !== '' ||
      liveState.activities.length > 0
    ) {
      return;
    }
    if (
      explicitlyOpenedConvIdsRef.current.has(conversationId) ||
      autoRedirectedFromRef.current.has(conversationId)
    ) {
      return;
    }
    if (!activeConversation || !isAutoCreatedPlaceholderTitle(activeConversation.title)) {
      return;
    }
    const activeKind = (activeConversation.kind ?? 'direct').trim();
    if (activeKind !== 'direct') {
      return;
    }
    const fallback = pickFallbackPopulatedConversation(allConversations, conversationId);
    if (!fallback?.id) {
      return;
    }
    autoRedirectedFromRef.current.add(conversationId);
    void navigate({
      to: `/bots/${encodeURIComponent(botId)}/c/${encodeURIComponent(fallback.id)}`,
      replace: true,
    });
  }, [
    online,
    botId,
    conversationId,
    messagesQuery.isSuccess,
    messagesQuery.isFetching,
    messagesQuery.isStale,
    messagesQuery.data,
    optimisticMessages.length,
    activeRunId,
    openingTaskSlug,
    queuedNotice,
    sendMessageMutation.isPending,
    liveState.streamingText,
    liveState.activities.length,
    conversationsQuery.isSuccess,
    conversationsQuery.isFetching,
    activeConversation,
    allConversations,
    navigate,
  ]);

  const handleSelectConversation = useCallback(
    async (targetConversationId: string) => {
      cancelPendingTaskLookup();
      const trimmed = targetConversationId.trim();
      if (!trimmed || trimmed === conversationId) {
        return;
      }
      setActionError(null);
      explicitlyOpenedConvIdsRef.current.add(trimmed);
      await navigate({
        to: `/bots/${encodeURIComponent(botId)}/c/${encodeURIComponent(trimmed)}`,
      });
    },
    [botId, cancelPendingTaskLookup, conversationId, navigate],
  );

  const handleSelectNamedTask = useCallback(
    async (task: BotTask) => {
      cancelPendingTaskLookup();
      setActionError(null);
      const navigateToTarget = async (
        targetConvId: string,
        signal?: AbortSignal,
        seq?: number,
      ) => {
        let targetConv = allConversations.find((c) => c.id === targetConvId);
        if (!targetConv) {
          targetConv = await fetchConversationDetail(api, targetConvId, signal);
          if (signal?.aborted || (seq !== undefined && taskLookupSeqRef.current !== seq)) {
            return;
          }
        }
        const targetKind = (targetConv?.kind ?? '').trim();
        if (targetKind === 'direct_message') {
          await navigate({
            to: `/bots/${encodeURIComponent(botId)}/dms/${encodeURIComponent(targetConvId)}`,
          });
          return;
        }
        if (targetKind === 'channel' && targetConv?.channel_id?.trim()) {
          await navigate({
            to: `/channels/${encodeURIComponent(targetConv.channel_id.trim())}`,
          });
          return;
        }
        await handleSelectConversation(targetConvId);
      };

      if (task.latest_run_id) {
        const seq = taskLookupSeqRef.current;
        const controller = new AbortController();
        taskLookupAbortRef.current = controller;
        setOpeningTaskSlug(task.task_slug);
        try {
          const resolvedConvId = await fetchRunConversationId(
            api,
            task.latest_run_id,
            controller.signal,
          );
          if (controller.signal.aborted || taskLookupSeqRef.current !== seq) {
            return;
          }
          if (resolvedConvId) {
            await navigateToTarget(resolvedConvId, controller.signal, seq);
            return;
          }
          const fallbackMatch = matchTaskConversationId(task, directConversations);
          if (fallbackMatch) {
            await navigateToTarget(fallbackMatch, controller.signal, seq);
            return;
          }
          setActionError(`Unable to locate transcript for ${task.address}.`);
          return;
        } catch (err: unknown) {
          if (controller.signal.aborted || taskLookupSeqRef.current !== seq) {
            return;
          }
          const fallbackMatch = matchTaskConversationId(task, directConversations);
          if (fallbackMatch) {
            await navigateToTarget(fallbackMatch, controller.signal, seq);
            return;
          }
          setActionError(
            err instanceof Error
              ? err.message
              : `Unable to open transcript for ${task.address}.`,
          );
          return;
        } finally {
          if (taskLookupAbortRef.current === controller) {
            taskLookupAbortRef.current = null;
          }
          if (taskLookupSeqRef.current === seq) {
            setOpeningTaskSlug(null);
          }
        }
      }

      const fallbackMatch = matchTaskConversationId(task, directConversations);
      if (fallbackMatch) {
        await navigateToTarget(fallbackMatch);
        return;
      }
      setActionError(`No transcript recorded yet for ${task.address}.`);
    },
    [allConversations, api, botId, cancelPendingTaskLookup, directConversations, handleSelectConversation, navigate],
  );

  let lifecycle: ScreenLifecycleState = 'ready';
  if (!online) {
    lifecycle = 'offline';
  } else if (messagesQuery.isPending && timelineEntries.length === 0) {
    lifecycle = 'loading';
  } else if (messagesQuery.isError && timelineEntries.length === 0) {
    lifecycle = 'error';
  }

  const handleRetry = useCallback(() => {
    setActionError(null);
    void botQuery.refetch();
    void conversationsQuery.refetch();
    void botTasksQuery.refetch();
    void messagesQuery.refetch();
  }, [botQuery, conversationsQuery, botTasksQuery, messagesQuery]);

  const modelPillLabel = formatSelectionPillLabel(selection, profiles, lockedAuto);

  return (
    <section
      data-testid="screen-chat"
      data-bot-id={botId}
      data-conversation-id={conversationId}
      className="mx-auto flex w-full max-w-5xl flex-1 flex-col gap-4"
    >
      <header className="flex flex-wrap items-center justify-between gap-3">
        <div>
          <h1 className="m-0 text-xl font-semibold">{botName}</h1>
          <p className="mt-0.5 text-xs" style={{ color: 'var(--hugo-ink-secondary)' }}>
            {activeConversation?.title ?? `Conversation ${conversationId}`}
            {activeTask ? ` · ${activeTask.address}` : ''}
          </p>
        </div>

        <div className="flex flex-wrap items-center gap-2">
          <StatusPill
            data-testid="chat-status-pill"
            tone={
              !online
                ? 'warn'
                : activeRunId
                  ? 'info'
                  : messagesQuery.isError
                    ? 'error'
                    : 'ok'
            }
            label={
              !online
                ? 'Offline'
                : activeRunId
                  ? 'Running'
                  : messagesQuery.isError
                    ? 'Error'
                    : 'Ready'
            }
          />
          <Link
            to={`/bots/${encodeURIComponent(botId)}/panel`}
            data-testid="bot-panel-open"
            className="hugo-focus-ring hugo-transition inline-flex items-center border px-3 py-1.5 text-sm font-medium"
            style={{
              borderColor: 'var(--hugo-fill-border-strong)',
              backgroundColor: 'var(--hugo-fill-control)',
              color: 'var(--hugo-ink-primary)',
              borderRadius: 'var(--hugo-radius-md)',
            }}
          >
            Bot panel
          </Link>
        </div>
      </header>

      {(namedRunTasks.length > 0 || visibleTranscripts.length > 0) && (
        <Card data-testid="chat-history-panel">
          <CardHeader className="pb-2">
            <div className="flex flex-wrap items-center justify-between gap-2">
              <CardTitle className="text-sm">Tasks &amp; Transcripts</CardTitle>
              <span
                data-testid="chat-history-count"
                className="font-mono text-xs"
                style={{ color: 'var(--hugo-ink-muted)' }}
              >
                {namedRunTasks.length > 0
                  ? `${namedRunTasks.length} named ${namedRunTasks.length === 1 ? 'task' : 'tasks'} · `
                  : ''}
                {visibleTranscripts.length}{' '}
                {visibleTranscripts.length === 1 ? 'transcript' : 'transcripts'}
              </span>
            </div>
          </CardHeader>
          <CardContent className="space-y-3 pt-0">
            {namedRunTasks.length > 0 && (
              <div className="space-y-1.5">
                <div
                  className="text-xs font-medium"
                  style={{ color: 'var(--hugo-ink-secondary)' }}
                >
                  Named tasks
                </div>
                <div
                  data-testid="chat-named-tasks"
                  className="flex flex-wrap gap-2"
                >
                  {namedRunTasks.map((task) => {
                    const matchedConvId = matchTaskConversationId(task, allConversations);
                    const isActive =
                      matchedConvId !== undefined && matchedConvId === conversationId;
                    const meta = taskStatusMeta(task.status);
                    const isOpening = openingTaskSlug === task.task_slug;
                    return (
                      <button
                        key={task.task_slug}
                        type="button"
                        data-testid={`chat-task-${task.task_slug}`}
                        aria-current={isActive ? 'true' : undefined}
                        disabled={isOpening}
                        onClick={() => void handleSelectNamedTask(task)}
                        className="hugo-focus-ring hugo-transition flex items-center gap-2 border px-2.5 py-1.5 text-left text-xs"
                        style={{
                          borderColor: isActive
                            ? 'var(--hugo-identity-teal)'
                            : 'var(--hugo-fill-border-strong)',
                          backgroundColor: isActive
                            ? 'var(--hugo-fill-control)'
                            : 'var(--hugo-surface-card)',
                          color: 'var(--hugo-ink-primary)',
                          borderRadius: 'var(--hugo-radius-md)',
                        }}
                      >
                        <span className="flex flex-col">
                          <span className="font-medium">
                            {task.task_name ?? task.task_slug}
                          </span>
                          <span
                            className="font-mono text-[11px]"
                            style={{ color: 'var(--hugo-ink-muted)' }}
                          >
                            {task.address}
                          </span>
                        </span>
                        <StatusPill
                          tone={meta.tone}
                          label={isOpening ? 'Opening' : meta.label}
                        />
                      </button>
                    );
                  })}
                </div>
              </div>
            )}

            {visibleTranscripts.length > 0 && (
              <div className="space-y-1.5">
                <div
                  className="text-xs font-medium"
                  style={{ color: 'var(--hugo-ink-secondary)' }}
                >
                  Transcripts
                </div>
                <div
                  data-testid="chat-transcript-list"
                  className="flex flex-wrap gap-2"
                >
                  {visibleTranscripts.map((conv) => {
                    const convId = conv.id ?? '';
                    const isActive = convId === conversationId;
                    return (
                      <button
                        key={convId}
                        type="button"
                        data-testid={`chat-transcript-${convId}`}
                        aria-current={isActive ? 'true' : undefined}
                        onClick={() => void handleSelectConversation(convId)}
                        className="hugo-focus-ring hugo-transition inline-flex items-center gap-1.5 border px-2.5 py-1 text-xs font-medium"
                        style={{
                          borderColor: isActive
                            ? 'var(--hugo-identity-teal)'
                            : 'var(--hugo-fill-border)',
                          backgroundColor: isActive
                            ? 'var(--hugo-fill-control)'
                            : 'var(--hugo-surface-card)',
                          color: 'var(--hugo-ink-primary)',
                          borderRadius: 'var(--hugo-radius-sm)',
                        }}
                      >
                        <span>{conv.title || `Conversation ${convId}`}</span>
                        {conv.kind === 'direct_message' && (
                          <StatusPill tone="info" label="DM" />
                        )}
                      </button>
                    );
                  })}
                </div>
              </div>
            )}
          </CardContent>
        </Card>
      )}

      <ScreenState
        state={lifecycle}
        errorMessage={
          messagesQuery.error instanceof Error
            ? messagesQuery.error.message
            : 'Unable to load conversation.'
        }
        onRetry={handleRetry}
        retryTestId="chat-error-retry"
      >
        <div className="flex flex-1 flex-col gap-4">
          {timelineEntries.length === 0 && (
            <div data-state="empty">
              <MessageList
                entries={[]}
                botName={botName}
                onNewConversation={
                  canWriteConversation ? () => void handleNewConversation() : undefined
                }
              />
            </div>
          )}

          {timelineEntries.length > 0 && (
            <MessageList
              entries={timelineEntries}
              botName={botName}
              onNewConversation={
                canWriteConversation ? () => void handleNewConversation() : undefined
              }
            />
          )}

          {queuedNotice && (
            <div
              data-testid="chat-queued-banner"
              role="status"
              className="flex items-center justify-between border px-3 py-2 text-xs"
              style={{
                backgroundColor: 'var(--hugo-status-warn-surface)',
                borderColor: 'var(--hugo-status-warn)',
                color: 'var(--hugo-status-warn)',
                borderRadius: 'var(--hugo-radius-sm)',
              }}
            >
              <span>Message queued for delivery when {botName} reconnects.</span>
              <StatusPill tone="warn" label="Queued" />
            </div>
          )}

          {researchStageIndex !== null && (
            <Card data-testid="research-progress-card">
              <CardHeader>
                <div className="flex items-center justify-between gap-2">
                  <CardTitle>Special Research Mode</CardTitle>
                  <StatusPill
                    tone="info"
                    label={RESEARCH_STAGES[researchStageIndex] ?? 'Synthesizing'}
                  />
                </div>
              </CardHeader>
              <CardContent className="flex flex-wrap items-center justify-between gap-2 text-xs">
                <span style={{ color: 'var(--hugo-ink-secondary)' }}>
                  Gatherer pipeline: {RESEARCH_STAGES.join(' → ')}
                </span>
                <Link
                  to="/research"
                  data-testid="research-open-workspace"
                  className="font-medium underline"
                  style={{ color: 'var(--hugo-identity-teal)' }}
                >
                  Open Research workspace
                </Link>
              </CardContent>
            </Card>
          )}

          {usageRunId && (
            <div className="space-y-2">
              <Button
                data-testid="run-usage-receipt"
                variant="ghost"
                size="sm"
                aria-expanded={usageOpen}
                onClick={() => setUsageOpen((prev) => !prev)}
              >
                {usageOpen ? 'Hide run usage receipt' : 'Run usage receipt'}
              </Button>

              {usageOpen && (
                <Card data-testid="run-usage-receipt-drawer">
                  <CardContent className="space-y-2 text-xs">
                    {runUsageQuery.isPending && (
                      <StatusPill tone="info" label="Loading usage receipt" />
                    )}
                    {runUsageQuery.isError && (
                      <StatusPill tone="error" label="Usage receipt unavailable" />
                    )}
                    {runUsageQuery.data && (
                      <div className="grid grid-cols-1 gap-2 sm:grid-cols-4">
                        <div data-testid="usage-bucket-cloud">
                          <div style={{ color: 'var(--hugo-ink-muted)' }}>Cloud billed</div>
                          <div className="font-mono font-medium">
                            {formatMicrosUsd(runUsageQuery.data.cloud_billed.billed_cost_micros)}
                          </div>
                        </div>
                        <div data-testid="usage-bucket-byok">
                          <div style={{ color: 'var(--hugo-ink-muted)' }}>BYOK</div>
                          <div className="font-mono font-medium">
                            {formatMicrosUsd(runUsageQuery.data.byok.billed_cost_micros)} cloud charge
                          </div>
                        </div>
                        <div data-testid="usage-bucket-local">
                          <div style={{ color: 'var(--hugo-ink-muted)' }}>Local</div>
                          <div className="font-mono font-medium">
                            {formatMicrosUsd(runUsageQuery.data.local.billed_cost_micros)} cloud charge
                          </div>
                        </div>
                        <div data-testid="usage-totals">
                          <div style={{ color: 'var(--hugo-ink-muted)' }}>Total tokens</div>
                          <div className="font-mono font-medium">
                            {runUsageQuery.data.total_tokens.total_tokens} tokens ·{' '}
                            {formatMicrosUsd(runUsageQuery.data.total_billed_micros)}
                          </div>
                        </div>
                      </div>
                    )}
                  </CardContent>
                </Card>
              )}
            </div>
          )}

          {actionError && (
            <div
              data-testid="chat-action-error"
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

          {/* Composer toolbar: CR-010 inline model selector + CR-009 research toggle */}
          <div className="space-y-2">
            <div className="flex flex-wrap items-center justify-between gap-2">
              <div className="flex flex-wrap items-center gap-2">
                <Button
                  data-testid="model-selector-pill"
                  variant="outline"
                  size="sm"
                  disabled={lockedAuto}
                  aria-expanded={selectorOpen}
                  title={
                    lockedAuto
                      ? 'Managed by organization Auto Lockdown policy'
                      : 'Choose model routing mode'
                  }
                  onClick={() => {
                    if (!lockedAuto) {
                      setSelectorOpen((prev) => !prev);
                    }
                  }}
                >
                  {modelPillLabel}
                </Button>

                {canStartResearch && (
                  <Button
                    data-testid="composer-mode-research"
                    variant={researchMode ? 'primary' : 'outline'}
                    size="sm"
                    aria-pressed={researchMode}
                    disabled={!canWriteConversation || !online}
                    onClick={() => setResearchMode((prev) => !prev)}
                  >
                    {researchMode ? 'Research Mode: On' : 'Research Mode'}
                  </Button>
                )}
              </div>

              {!canWriteConversation && (
                <StatusPill tone="idle" label="Read-only conversation" />
              )}
            </div>

            {selectorOpen && !lockedAuto && (
              <Card data-testid="model-selector-popover">
                <CardContent className="space-y-3">
                  <div className="flex flex-wrap items-center gap-2">
                    <Button
                      data-testid="model-mode-cloud"
                      variant={selection.mode === 'cloud' ? 'primary' : 'outline'}
                      size="sm"
                      onClick={() =>
                        updateSelection((prev) => ({
                          mode: 'cloud',
                          reasoning_effort: prev.reasoning_effort,
                        }))
                      }
                    >
                      CLOUD Auto
                    </Button>
                    {allowProfile && (
                      <Button
                        data-testid="model-mode-profile"
                        variant={selection.mode === 'profile' ? 'primary' : 'outline'}
                        size="sm"
                        onClick={() =>
                          updateSelection((prev) => ({
                            mode: 'profile',
                            profile_id: prev.profile_id ?? profiles[0]?.id,
                            reasoning_effort: prev.reasoning_effort,
                          }))
                        }
                      >
                        PROFILE
                      </Button>
                    )}
                    {allowManual && (
                      <Button
                        data-testid="model-mode-manual"
                        variant={selection.mode === 'manual' ? 'primary' : 'outline'}
                        size="sm"
                        onClick={() =>
                          updateSelection((prev) => ({
                            mode: 'manual',
                            model_ref:
                              prev.model_ref ?? manualModelOptions[0]?.ref,
                            reasoning_effort: prev.reasoning_effort,
                          }))
                        }
                      >
                        MANUAL
                      </Button>
                    )}
                  </div>

                  {selection.mode === 'profile' && allowProfile && (
                    <div className="space-y-2">
                      {profiles.length > 0 ? (
                        <div className="flex flex-wrap gap-2">
                          {profiles.map((profile) => (
                            <Button
                              key={profile.id}
                              data-testid="model-profile-pick"
                              data-profile-id={profile.id}
                              variant={
                                selection.profile_id === profile.id
                                  ? 'primary'
                                  : 'default'
                              }
                              size="sm"
                              onClick={() =>
                                updateSelection((prev) => ({
                                  mode: 'profile',
                                  profile_id: profile.id,
                                  reasoning_effort: prev.reasoning_effort,
                                }))
                              }
                            >
                              {profile.name}
                            </Button>
                          ))}
                        </div>
                      ) : (
                        <p
                          data-testid="model-profiles-empty"
                          className="m-0 text-xs"
                          style={{ color: 'var(--hugo-ink-secondary)' }}
                        >
                          {(botQuery.isLoading &&
                            initialSavedProfiles === undefined &&
                            canReadProfile &&
                            online) ||
                          modelProfilesQuery.isLoading
                            ? 'Loading saved model profiles…'
                            : 'No saved model profiles yet. Enter routing instructions below or open Manage profiles.'}
                        </p>
                      )}

                      {allowCustomProfileText && (
                        <div className="flex flex-wrap items-center gap-2">
                          <div className="min-w-52 flex-1">
                            <Input
                              data-testid="model-profile-custom-input"
                              placeholder="Ad-hoc routing profile (e.g. prioritize code accuracy)…"
                              value={customProfileText}
                              onChange={(e) => {
                                const val = e.target.value;
                                setCustomProfileText(val);
                                updateSelection((prev) => ({
                                  mode: 'profile',
                                  profile_text: val.trim() || undefined,
                                  reasoning_effort: prev.reasoning_effort,
                                }));
                              }}
                            />
                          </div>
                          <PermissionGate require={{ obj: 'model_profile', act: 'write' }}>
                            <Button
                              data-testid="model-profile-save-inline"
                              size="sm"
                              disabled={
                                savingProfile ||
                                customProfileText.trim() === '' ||
                                (!onSaveInlineProfile &&
                                  initialSavedProfiles === undefined &&
                                  !canonicalBotId)
                              }
                              onClick={() => void handleSaveInlineProfile()}
                            >
                              {savingProfile ? 'Saving…' : 'Save profile'}
                            </Button>
                          </PermissionGate>
                        </div>
                      )}
                    </div>
                  )}

                  {selection.mode === 'manual' && allowManual && (
                    <div className="space-y-2">
                      <Input
                        data-testid="model-manual-search"
                        placeholder="Filter cloud:* and local:* models…"
                        value={manualSearch}
                        onChange={(e) => setManualSearch(e.target.value)}
                      />
                      <div className="max-h-44 space-y-1.5 overflow-y-auto">
                        {manualModelOptions.map((option) => (
                          <button
                            key={option.ref}
                            type="button"
                            data-testid="model-manual-pick"
                            data-model-ref={option.ref}
                            onClick={() =>
                              updateSelection((prev) => ({
                                mode: 'manual',
                                model_ref: option.ref,
                                reasoning_effort: prev.reasoning_effort,
                              }))
                            }
                            className="hugo-focus-ring flex w-full cursor-pointer items-center justify-between gap-2 border px-2.5 py-1.5 text-left text-xs"
                            style={{
                              backgroundColor:
                                selection.model_ref === option.ref
                                  ? 'var(--hugo-fill-control-active)'
                                  : 'var(--hugo-fill-subtle)',
                              borderColor: 'var(--hugo-fill-border)',
                              color: 'var(--hugo-ink-primary)',
                              borderRadius: 'var(--hugo-radius-sm)',
                            }}
                          >
                            <span className="truncate font-mono">{option.ref}</span>
                            <span className="flex shrink-0 items-center gap-1.5">
                              <StatusPill tone="info" label={option.providerBadge} />
                              {option.vision && (
                                <StatusPill tone="ok" label="Vision" />
                              )}
                            </span>
                          </button>
                        ))}
                      </div>
                    </div>
                  )}

                  <div className="flex flex-wrap items-center justify-between gap-2 border-t pt-2" style={{ borderColor: 'var(--hugo-fill-border)' }}>
                    <label className="inline-flex items-center gap-2 text-xs">
                      <span style={{ color: 'var(--hugo-ink-secondary)' }}>
                        Reasoning effort
                      </span>
                      <select
                        data-testid="model-effort-pick"
                        aria-label="Reasoning effort"
                        value={selection.reasoning_effort ?? ''}
                        onChange={(e) => {
                          const val = e.target.value as ReasoningEffortLevel | '';
                          updateSelection((prev) => ({
                            ...prev,
                            reasoning_effort: val === '' ? undefined : val,
                          }));
                        }}
                        className="hugo-focus-ring border px-2 py-1 text-xs"
                        style={{
                          backgroundColor: 'var(--hugo-fill-control)',
                          borderColor: 'var(--hugo-fill-border-strong)',
                          color: 'var(--hugo-ink-primary)',
                          borderRadius: 'var(--hugo-radius-sm)',
                        }}
                      >
                        <option value="">Default</option>
                        {permittedEfforts.map((effort) => (
                          <option key={effort} value={effort}>
                            {effort}
                          </option>
                        ))}
                      </select>
                    </label>

                    <Button
                      data-testid="model-manage-profiles"
                      variant="ghost"
                      size="sm"
                      onClick={() => void navigate({ to: '/models/profiles' })}
                    >
                      Manage profiles
                    </Button>
                  </div>
                </CardContent>
              </Card>
            )}

            <Composer
              onSend={handleSend}
              onAttachFiles={handleAttachFiles}
              onCancelRun={canCancelRun ? handleCancelRun : undefined}
              running={activeRunId !== null}
              disabled={!canWriteConversation || !online}
              placeholder={
                researchMode
                  ? `Ask ${botName} to run deep research…`
                  : `Message ${botName}…`
              }
            />
          </div>
        </div>
      </ScreenState>
    </section>
  );
}
