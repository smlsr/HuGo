import { useCallback, useEffect, useMemo, useState } from 'react';
import { useNavigate, useParams } from '@tanstack/react-router';
import {
  Button,
  Card,
  CardContent,
  CardDescription,
  CardHeader,
  CardTitle,
  ScreenState,
  StatusPill,
  Switch,
  TabsList,
  TabsPanel,
  TabsRoot,
  TabsTab,
  type ScreenLifecycleState,
} from '../../components/ui';
import { useAuth, useOnlineStatus, usePermissions } from '../../app/auth';
import { useMyAvailableModelsQuery } from '../byok/queries';
import { formatDipPer1kUsd, useMyJevRoutingConfigQuery } from '../jev-routing';
import {
  formatCanonicalModelRef,
  isBotPanelModelProfileSelectable,
  isNotFoundError,
  resolveRoleModelEntry,
  useBotDetailQuery,
  useBotGrantsQuery,
  useBotPanelComputersQuery,
  useBotPanelModelProfilesQuery,
  useBotPanelModelsQuery,
  useExportBotMutation,
  usePutGrantsMutation,
  usePutInstructionsMutation,
  useSetPlacementMutation,
  useUpdateBotMutation,
  type Bot,
  type BotGrantItem,
  type InferenceModel,
  type ModelSelection,
} from './queries';

export type BotPanelLockMode =
  | 'unrestricted'
  | 'curated'
  | 'profile_locked'
  | 'cloud_auto_only';

export type BrowserRoutingMode =
  | 'auto'
  | 'local_only'
  | 'cloud_stateless'
  | 'cloud_stealth';

export interface BotPanelRouteProps {
  botId?: string;
  /** Optional org model lock policy override (`CR-010`). */
  modelLockMode?: BotPanelLockMode;
  /** Optional active browser routing mode for this bot (`CR-007`). */
  browserRoutingMode?: BrowserRoutingMode;
  /** Optional callback triggered with the exported JSON bundle (avoids jsdom download warnings). */
  onExportDownloaded?: (filename: string, payload: Record<string, unknown>) => void;
}

type ModelRoleKey = 'main' | 'computer' | 'approval' | 'upkeep';

const MODEL_ROLES: readonly {
  key: ModelRoleKey;
  label: string;
  description: string;
  visionOnly?: boolean;
}[] = [
  {
    key: 'main',
    label: 'Main',
    description: 'Primary chat reasoning and tool orchestration',
  },
  {
    key: 'computer',
    label: 'Computer',
    description: 'Browser & screen automation (vision-capable models only)',
    visionOnly: true,
  },
  {
    key: 'approval',
    label: 'Approval',
    description: 'Risk classification and approval summary drafting',
  },
  {
    key: 'upkeep',
    label: 'Upkeep',
    description: 'Background memory compaction and routine checks',
  },
];

const STANDARD_CAPABILITY_GRANTS: readonly {
  kind: string;
  ref: string;
  label: string;
  description: string;
}[] = [
  {
    kind: 'tool',
    ref: 'browser',
    label: 'Browser automation',
    description: 'Allow navigating pages and interacting with web apps',
  },
  {
    kind: 'tool',
    ref: 'files',
    label: 'Workspace files',
    description: 'Allow reading and writing files in the bot workspace',
  },
  {
    kind: 'tool',
    ref: 'mcp',
    label: 'MCP integrations',
    description: 'Allow invoking granted MCP servers',
  },
  {
    kind: 'tool',
    ref: 'memory',
    label: 'Long-term memory',
    description: 'Allow reading and writing scoped memory notes',
  },
];

function readBotRole(
  bot: Bot,
  role: ModelRoleKey,
): { engine?: string; model?: string } | undefined {
  const models = bot.models as Record<string, unknown> | undefined;
  if (!models || typeof models !== 'object') return undefined;
  const entry = models[role];
  if (!entry || typeof entry !== 'object') return undefined;
  const rec = entry as Record<string, unknown>;
  return {
    engine: typeof rec.engine === 'string' ? rec.engine : undefined,
    model: typeof rec.model === 'string' ? rec.model : undefined,
  };
}

function providerBadgeLabel(provider: InferenceModel['provider'] | string): string {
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
    case 'fake':
      return 'Local';
    default:
      return provider;
  }
}

export type CanonicalApprovalMode = 'ask' | 'auto' | 'full';

/**
 * Maps legacy server `approval_mode` strings (`safe`, `ask_all`, `normal`, `full_auto`)
 * onto the canonical UI choices (`ask`, `auto`, `full`) matching `resolvePolicyMode`.
 */
export function normalizeApprovalMode(raw: string | undefined): CanonicalApprovalMode {
  switch ((raw ?? '').trim().toLowerCase()) {
    case 'auto':
    case 'normal':
      return 'auto';
    case 'full':
    case 'full_auto':
      return 'full';
    case 'ask':
    case 'safe':
    case 'ask_all':
    default:
      return 'ask';
  }
}

function browserRoutingLabel(mode: BrowserRoutingMode): string {
  switch (mode) {
    case 'auto':
      return 'Auto routing';
    case 'local_only':
      return 'Local only';
    case 'cloud_stateless':
      return 'Cloud stateless';
    case 'cloud_stealth':
      return 'Cloud stealth';
    default: {
      const _exhaustive: never = mode;
      return _exhaustive;
    }
  }
}

function deriveBrowserRoutingFromGrants(
  grants: readonly BotGrantItem[],
  override?: BrowserRoutingMode,
): BrowserRoutingMode {
  if (override) return override;
  const grant = grants.find((g) => g.kind === 'browser_routing');
  if (
    grant &&
    (grant.ref === 'auto' ||
      grant.ref === 'local_only' ||
      grant.ref === 'cloud_stateless' ||
      grant.ref === 'cloud_stealth')
  ) {
    return grant.ref;
  }
  return 'auto';
}

function triggerJsonDownload(filename: string, payload: Record<string, unknown>): void {
  if (
    typeof document === 'undefined' ||
    typeof URL === 'undefined' ||
    typeof URL.createObjectURL !== 'function'
  ) {
    return;
  }
  const blob = new Blob([JSON.stringify(payload, null, 2)], {
    type: 'application/json',
  });
  const url = URL.createObjectURL(blob);
  const link = document.createElement('a');
  link.href = url;
  link.download = filename;
  link.click();
  URL.revokeObjectURL(url);
}

export function BotPanelRoute({
  botId: propBotId,
  modelLockMode = 'unrestricted',
  browserRoutingMode: propBrowserRoutingMode,
  onExportDownloaded,
}: BotPanelRouteProps = {}) {
  const online = useOnlineStatus();
  const navigate = useNavigate();
  const { user } = useAuth();
  const { hasPermission } = usePermissions();

  const routeParams = useParams({ strict: false }) as { botId?: string };
  const botId = propBotId ?? routeParams.botId ?? '';

  const canWriteBot = hasPermission('bot', 'write');
  const canReadComputers = hasPermission('computer', 'read');
  const canReadProfiles =
    hasPermission('model_profile', 'read') || hasPermission('model_profile', 'write');
  const canReadJev = hasPermission('user_jev', 'read');
  const canReadAvailableModels = hasPermission('user_byok', 'read');

  const botQuery = useBotDetailQuery(botId, online);
  const bot: Bot | undefined = botQuery.data;
  const canonicalBotId = bot?.id ?? '';
  const resolvedBotId = canonicalBotId || botId;
  const grantsQuery = useBotGrantsQuery(botId, online);
  const modelsQuery = useBotPanelModelsQuery(online);
  const modelProfilesQuery = useBotPanelModelProfilesQuery(
    canonicalBotId,
    online && canReadProfiles && Boolean(canonicalBotId),
  );
  const jevRoutingQuery = useMyJevRoutingConfigQuery(online && canReadJev);
  const availableModelsQuery = useMyAvailableModelsQuery(online && canReadAvailableModels);
  const computersQuery = useBotPanelComputersQuery(online && canReadComputers);

  const putInstructions = usePutInstructionsMutation(botId);
  const updateBot = useUpdateBotMutation(botId);
  const putGrants = usePutGrantsMutation(botId);
  const setPlacement = useSetPlacementMutation(botId);
  const exportBot = useExportBotMutation(botId);

  const [activeTab, setActiveTab] = useState<string>('instructions');
  const [instructionsDraft, setInstructionsDraft] = useState('');
  const [feedback, setFeedback] = useState<{ tone: 'ok' | 'error'; message: string } | null>(
    null,
  );
  const [exportedSummary, setExportedSummary] = useState<string | null>(null);

  useEffect(() => {
    if (bot) {
      setInstructionsDraft(bot.instructions ?? '');
    }
  }, [bot?.id, bot?.instructions]);

  const selectionLocked =
    modelLockMode === 'cloud_auto_only' || modelLockMode === 'profile_locked';
  const defaultSelection: ModelSelection = bot?.default_selection ?? { mode: 'cloud' };

  const activeGrants = useMemo(() => grantsQuery.data ?? [], [grantsQuery.data]);
  const activeBrowserRouting = useMemo(
    () => deriveBrowserRoutingFromGrants(activeGrants, propBrowserRoutingMode),
    [activeGrants, propBrowserRoutingMode],
  );

  // Build selectable model options per role (filtering `computer` role strictly to vision-capable models).
  const roleModelOptions = useMemo(() => {
    const cloudModels = modelsQuery.data ?? [];
    const buildOptions = (visionOnly: boolean) => {
      const filteredCloud = cloudModels
        .filter((m) => (!visionOnly ? true : m.vision === true))
        .map((m) => {
          const entry = resolveRoleModelEntry(m);
          return {
            value: entry.value,
            engine: entry.engine,
            model: entry.model,
            label: `${m.display_name} [${providerBadgeLabel(m.provider)}]${m.vision ? ' · Vision' : ''}`,
            provider: m.provider,
            vision: m.vision,
          };
        });
      const localFallback = {
        value: 'fake/fake-smart',
        engine: 'fake',
        model: 'fake-smart',
        label: 'fake-smart [Local]',
        provider: 'fake',
        vision: true,
      };
      return [...filteredCloud, localFallback];
    };

    return {
      main: buildOptions(false),
      computer: buildOptions(true),
      approval: buildOptions(false),
      upkeep: buildOptions(false),
    };
  }, [modelsQuery.data]);

  const handleSaveInstructions = useCallback(async () => {
    if (!bot || !canWriteBot || !online || putInstructions.isPending) return;
    setFeedback(null);
    try {
      await putInstructions.mutateAsync({
        instructions: instructionsDraft,
        baseVersion: bot.version,
      });
      setFeedback({ tone: 'ok', message: 'Instructions saved.' });
    } catch (err: unknown) {
      setFeedback({
        tone: 'error',
        message: err instanceof Error ? err.message : 'Unable to save instructions.',
      });
    }
  }, [bot, canWriteBot, online, putInstructions, instructionsDraft]);

  const handleApprovalModeChange = useCallback(
    async (mode: NonNullable<Bot['approval_mode']>) => {
      if (!bot || !canWriteBot || !online || updateBot.isPending) return;
      setFeedback(null);
      try {
        await updateBot.mutateAsync({
          approval_mode: mode,
          base_version: bot.version,
        });
        setFeedback({ tone: 'ok', message: `Approval mode saved (${mode}).` });
      } catch (err: unknown) {
        setFeedback({
          tone: 'error',
          message: err instanceof Error ? err.message : 'Unable to save approval mode.',
        });
      }
    },
    [bot, canWriteBot, online, updateBot],
  );

  const handleMemoryToggle = useCallback(
    async (checked: boolean) => {
      if (!bot || !canWriteBot || !online || updateBot.isPending) return;
      setFeedback(null);
      try {
        await updateBot.mutateAsync({
          memory_on: checked,
          base_version: bot.version,
        });
        setFeedback({
          tone: 'ok',
          message: checked ? 'Memory enabled.' : 'Memory disabled.',
        });
      } catch (err: unknown) {
        setFeedback({
          tone: 'error',
          message: err instanceof Error ? err.message : 'Unable to update memory setting.',
        });
      }
    },
    [bot, canWriteBot, online, updateBot],
  );

  const availableProfiles = useMemo(() => {
    const legacy = (modelProfilesQuery.data ?? [])
      .filter((profile) =>
        isBotPanelModelProfileSelectable(profile, {
          currentUserId: user?.id,
          botId: resolvedBotId,
        }),
      )
      .map((profile) => ({ id: profile.id, name: profile.name }));
    const seen = new Set(legacy.map((p) => p.id));
    const jevData = jevRoutingQuery.data;
    if (!jevData) {
      return legacy;
    }
    const merged = [...legacy];
    const appendJev = (
      list: readonly { id: string; slug: string; display_name: string; enabled: boolean }[],
      scopeTag: string,
    ) => {
      for (const p of list) {
        if (!p.enabled || p.slug === 'auto' || seen.has(p.id)) continue;
        seen.add(p.id);
        merged.push({
          id: p.id,
          name: `${p.display_name} (${scopeTag} · JEV Dip)`,
        });
      }
    };
    appendJev(jevData.platform_profiles ?? [], 'Platform');
    appendJev(jevData.team_profiles ?? [], 'Team');
    if (jevData.can_manage_personal_profiles) {
      appendJev(jevData.personal_profiles ?? [], 'Personal');
    }
    return merged;
  }, [modelProfilesQuery.data, jevRoutingQuery.data, user?.id, resolvedBotId]);

  const directModelOptions = useMemo(() => {
    const out: { value: string; label: string }[] = [];
    const seen = new Set<string>();
    const add = (value: string, label: string) => {
      if (!value || seen.has(value)) return;
      seen.add(value);
      out.push({ value, label });
    };
    const tiers = availableModelsQuery.data;
    if (tiers) {
      for (const m of tiers.hugo_inference ?? []) {
        add(m.model_ref, `${m.display_name} (HuGo Cloud · Direct · No JEV dip)`);
      }
      for (const m of tiers.team_org ?? []) {
        add(m.model_ref, `${m.display_name} (Team BYOK · Direct · No JEV dip)`);
      }
      for (const m of tiers.personal_byok ?? []) {
        add(m.model_ref, `${m.display_name} (Personal BYOK · Direct · No JEV dip)`);
      }
    } else {
      for (const m of modelsQuery.data ?? []) {
        const ref = formatCanonicalModelRef(m);
        add(ref, `${m.display_name} (${providerBadgeLabel(m.provider)} · Direct · No JEV dip)`);
      }
    }
    if (defaultSelection.model_ref && !seen.has(defaultSelection.model_ref)) {
      add(defaultSelection.model_ref, `${defaultSelection.model_ref} (Direct · No JEV dip)`);
    }
    return out;
  }, [availableModelsQuery.data, modelsQuery.data, defaultSelection.model_ref]);
  const savedProfileMissing = Boolean(
    defaultSelection.profile_id &&
      !availableProfiles.some((profile) => profile.id === defaultSelection.profile_id),
  );
  const hasSelectableProfile =
    availableProfiles.length > 0 || defaultSelection.mode === 'profile';

  const handleDefaultSelectionChange = useCallback(
    async (nextMode: ModelSelection['mode']) => {
      if (!bot || !canWriteBot || !online || selectionLocked || updateBot.isPending) return;
      setFeedback(null);
      let nextSelection: ModelSelection;
      if (nextMode === 'manual') {
        const resolvedModelRef =
          defaultSelection.model_ref ?? directModelOptions[0]?.value;
        if (!resolvedModelRef) {
          setFeedback({
            tone: 'error',
            message:
              'No eligible direct models are available under your current inference policy.',
          });
          return;
        }
        nextSelection = {
          mode: 'manual',
          model_ref: resolvedModelRef,
        };
      } else if (nextMode === 'profile') {
        const currentSavedVisible =
          defaultSelection.profile_id &&
          availableProfiles.some((profile) => profile.id === defaultSelection.profile_id)
            ? defaultSelection.profile_id
            : undefined;
        const resolvedProfileId = currentSavedVisible ?? availableProfiles[0]?.id;
        if (!resolvedProfileId) {
          setFeedback({
            tone: 'error',
            message:
              'No saved model profiles are available yet. Create a profile before selecting PROFILE mode.',
          });
          return;
        }
        nextSelection = {
          mode: 'profile',
          profile_id: resolvedProfileId,
        };
      } else {
        nextSelection = { mode: 'cloud' };
      }
      try {
        await updateBot.mutateAsync({
          default_selection: nextSelection,
          base_version: bot.version,
        });
        setFeedback({
          tone: 'ok',
          message: `Default model selection saved (${nextMode.toUpperCase()}).`,
        });
      } catch (err: unknown) {
        setFeedback({
          tone: 'error',
          message:
            err instanceof Error
              ? err.message
              : 'Unable to save default model selection.',
        });
      }
    },
    [
      bot,
      canWriteBot,
      online,
      selectionLocked,
      updateBot,
      defaultSelection.model_ref,
      defaultSelection.profile_id,
      directModelOptions,
      availableProfiles,
    ],
  );

  const handleDefaultProfilePick = useCallback(
    async (profileId: string) => {
      if (!bot || !canWriteBot || !online || selectionLocked || updateBot.isPending) return;
      if (!profileId) return;
      setFeedback(null);
      try {
        await updateBot.mutateAsync({
          default_selection: { mode: 'profile', profile_id: profileId },
          base_version: bot.version,
        });
        setFeedback({
          tone: 'ok',
          message: 'Default model profile saved.',
        });
      } catch (err: unknown) {
        setFeedback({
          tone: 'error',
          message:
            err instanceof Error
              ? err.message
              : 'Unable to save default model profile.',
        });
      }
    },
    [bot, canWriteBot, online, selectionLocked, updateBot],
  );

  const handleDirectModelPick = useCallback(
    async (modelRef: string) => {
      if (!bot || !canWriteBot || !online || selectionLocked || updateBot.isPending) return;
      if (!modelRef) return;
      setFeedback(null);
      try {
        await updateBot.mutateAsync({
          default_selection: { mode: 'manual', model_ref: modelRef },
          base_version: bot.version,
        });
        setFeedback({
          tone: 'ok',
          message: 'Direct model saved (No JEV dip).',
        });
      } catch (err: unknown) {
        setFeedback({
          tone: 'error',
          message:
            err instanceof Error
              ? err.message
              : 'Unable to save direct model selection.',
        });
      }
    },
    [bot, canWriteBot, online, selectionLocked, updateBot],
  );

  const handleModelRoleChange = useCallback(
    async (role: ModelRoleKey, encoded: string) => {
      if (!bot || !canWriteBot || !online || updateBot.isPending) return;
      const slashIndex = encoded.indexOf('/');
      if (slashIndex === -1) return;
      const engine = encoded.slice(0, slashIndex);
      const model = encoded.slice(slashIndex + 1);

      setFeedback(null);
      try {
        await updateBot.mutateAsync({
          models: {
            ...(bot.models ?? {}),
            [role]: { engine, model },
          },
          base_version: bot.version,
        });
        setFeedback({
          tone: 'ok',
          message: `Saved ${role} model (${engine}/${model}).`,
        });
      } catch (err: unknown) {
        setFeedback({
          tone: 'error',
          message: err instanceof Error ? err.message : 'Unable to save model role.',
        });
      }
    },
    [bot, canWriteBot, online, updateBot],
  );

  const grantsUnavailable = grantsQuery.isPending || grantsQuery.isError;

  const handleGrantToggle = useCallback(
    async (kind: string, ref: string, enabled: boolean) => {
      if (!canWriteBot || !online || putGrants.isPending || grantsUnavailable) return;
      setFeedback(null);
      const filtered = activeGrants.filter(
        (g) => !(g.kind === kind && g.ref === ref),
      );
      const next = enabled ? [...filtered, { kind, ref }] : filtered;
      try {
        await putGrants.mutateAsync(next);
        setFeedback({
          tone: 'ok',
          message: enabled ? `Granted ${ref}.` : `Revoked ${ref}.`,
        });
      } catch (err: unknown) {
        setFeedback({
          tone: 'error',
          message: err instanceof Error ? err.message : 'Unable to update grants.',
        });
      }
    },
    [canWriteBot, online, putGrants, activeGrants, grantsUnavailable],
  );

  const handlePlacementChange = useCallback(
    async (placement: string, computerId?: string | null) => {
      if (!bot || !canWriteBot || !online || setPlacement.isPending) return;
      setFeedback(null);
      try {
        await setPlacement.mutateAsync({ placement, computerId });
        setFeedback({ tone: 'ok', message: `Placement saved (${placement}).` });
      } catch (err: unknown) {
        setFeedback({
          tone: 'error',
          message: err instanceof Error ? err.message : 'Unable to save placement.',
        });
      }
    },
    [bot, canWriteBot, online, setPlacement],
  );

  const handleExport = useCallback(async () => {
    if (!bot || !online || exportBot.isPending) return;
    setFeedback(null);
    try {
      const payload = await exportBot.mutateAsync();
      const filename = `${bot.name || bot.id}.hugo-bot.json`;
      if (onExportDownloaded) {
        onExportDownloaded(filename, payload);
      } else {
        triggerJsonDownload(filename, payload);
      }
      setExportedSummary(`Exported ${filename} (credentials excluded).`);
      setFeedback({ tone: 'ok', message: `Exported ${filename}.` });
    } catch (err: unknown) {
      setFeedback({
        tone: 'error',
        message: err instanceof Error ? err.message : 'Unable to export bot.',
      });
    }
  }, [bot, online, exportBot, onExportDownloaded]);

  const handleRetry = useCallback(() => {
    setFeedback(null);
    void botQuery.refetch();
    void grantsQuery.refetch();
    void modelsQuery.refetch();
  }, [botQuery, grantsQuery, modelsQuery]);

  let lifecycle: ScreenLifecycleState = 'ready';
  if (!online) {
    lifecycle = 'offline';
  } else if (botQuery.isPending) {
    lifecycle = 'loading';
  } else if (botQuery.isError) {
    lifecycle = isNotFoundError(botQuery.error) ? 'empty' : 'error';
  } else if (!bot) {
    lifecycle = 'empty';
  }

  return (
    <section
      data-testid="screen-bot-panel"
      data-bot-id={botId}
      className="mx-auto w-full max-w-5xl space-y-4"
    >
      <header className="flex flex-wrap items-center justify-between gap-3">
        <div>
          <h1 className="m-0 text-xl font-semibold">
            {bot ? `${bot.name} — Bot panel` : 'Bot panel'}
          </h1>
          <p className="mt-1 text-sm" style={{ color: 'var(--hugo-ink-secondary)' }}>
            Configure standing instructions, model routing, capability grants, and placement.
          </p>
        </div>

        <div className="flex flex-wrap items-center gap-2">
          {!canWriteBot && <StatusPill tone="idle" label="Read-only" />}
          <StatusPill
            data-testid="bot-panel-status-pill"
            tone={
              !online
                ? 'warn'
                : botQuery.isError
                  ? 'error'
                  : 'ok'
            }
            label={
              !online
                ? 'Offline'
                : botQuery.isPending
                  ? 'Loading'
                  : botQuery.isError
                    ? 'Error'
                    : `v${bot?.version ?? 1} Ready`
            }
          />
        </div>
      </header>

      {feedback && (
        <div
          data-testid="bot-panel-feedback"
          role={feedback.tone === 'error' ? 'alert' : 'status'}
          className="border px-3 py-2 text-xs"
          style={{
            backgroundColor:
              feedback.tone === 'error'
                ? 'var(--hugo-status-error-surface)'
                : 'var(--hugo-status-ok-surface)',
            borderColor:
              feedback.tone === 'error'
                ? 'var(--hugo-status-error)'
                : 'var(--hugo-status-ok)',
            color:
              feedback.tone === 'error'
                ? 'var(--hugo-status-error)'
                : 'var(--hugo-status-ok)',
            borderRadius: 'var(--hugo-radius-sm)',
          }}
        >
          {feedback.message}
        </div>
      )}

      <ScreenState
        state={lifecycle}
        emptyTitle="Bot not found"
        emptyDescription="This bot does not exist or is not visible in your current workspace."
        errorMessage={
          botQuery.error instanceof Error
            ? botQuery.error.message
            : 'Unable to load bot settings.'
        }
        onRetry={handleRetry}
        retryTestId="bot-panel-error-retry"
      >
        {bot && (
          <TabsRoot value={activeTab} onValueChange={setActiveTab} className="space-y-4">
            <TabsList aria-label="Bot configuration sections">
              <TabsTab
                value="instructions"
                data-testid="panel-tab"
                data-tab="instructions"
              >
                Instructions
              </TabsTab>
              <TabsTab value="models" data-testid="panel-tab" data-tab="models">
                Models
              </TabsTab>
              <TabsTab
                value="permissions"
                data-testid="panel-tab"
                data-tab="permissions"
              >
                Permissions
              </TabsTab>
              <TabsTab value="placement" data-testid="panel-tab" data-tab="placement">
                Placement
              </TabsTab>
            </TabsList>

            <TabsPanel value="instructions" className="space-y-4">
              <Card>
                <CardHeader>
                  <CardTitle>Standing instructions (SOUL.md)</CardTitle>
                  <CardDescription>
                    Guides how {bot.name} acts, communicates, and enforces workspace rules.
                  </CardDescription>
                </CardHeader>
                <CardContent className="space-y-4">
                  <textarea
                    data-testid="bot-instructions"
                    rows={6}
                    value={instructionsDraft}
                    disabled={!canWriteBot || !online || putInstructions.isPending}
                    onChange={(e) => setInstructionsDraft(e.target.value)}
                    className="hugo-focus-ring w-full resize-y border p-3 text-sm"
                    style={{
                      backgroundColor: 'var(--hugo-fill-subtle)',
                      borderColor: 'var(--hugo-fill-border-strong)',
                      color: 'var(--hugo-ink-primary)',
                      borderRadius: 'var(--hugo-radius-md)',
                    }}
                  />

                  <div className="flex flex-wrap items-center justify-between gap-3">
                    <div className="flex flex-wrap items-center gap-4">
                      <label className="inline-flex items-center gap-2 text-xs">
                        <span style={{ color: 'var(--hugo-ink-secondary)' }}>
                          Approval mode
                        </span>
                        <select
                          data-testid="bot-mode-pick"
                          aria-label="Approval mode"
                          value={normalizeApprovalMode(bot.approval_mode)}
                          disabled={!canWriteBot || !online || updateBot.isPending}
                          onChange={(e) =>
                            void handleApprovalModeChange(
                              e.target.value as NonNullable<Bot['approval_mode']>,
                            )
                          }
                          className="hugo-focus-ring border px-2.5 py-1.5 text-sm"
                          style={{
                            backgroundColor: 'var(--hugo-fill-control)',
                            borderColor: 'var(--hugo-fill-border-strong)',
                            color: 'var(--hugo-ink-primary)',
                            borderRadius: 'var(--hugo-radius-md)',
                          }}
                        >
                          <option value="ask">Ask before changes</option>
                          <option value="auto">Auto-review</option>
                          <option value="full">Full auto</option>
                        </select>
                      </label>

                      <Switch
                        data-testid="bot-memory-toggle"
                        label="Memory enabled"
                        checked={bot.memory_on ?? true}
                        disabled={!canWriteBot || !online || updateBot.isPending}
                        onCheckedChange={(checked) => void handleMemoryToggle(checked)}
                      />
                    </div>

                    {canWriteBot && (
                      <Button
                        data-testid="bot-instructions-save"
                        variant="primary"
                        disabled={!online || putInstructions.isPending}
                        onClick={() => void handleSaveInstructions()}
                      >
                        {putInstructions.isPending ? 'Saving…' : 'Save instructions'}
                      </Button>
                    )}
                  </div>
                </CardContent>
              </Card>
            </TabsPanel>

            <TabsPanel value="models" className="space-y-4">
              <Card>
                <CardHeader>
                  <div className="flex flex-wrap items-center justify-between gap-2">
                    <div>
                      <CardTitle>Default model selection</CardTitle>
                      <CardDescription>
                        Sets the starting routing mode (CLOUD, PROFILE, or MANUAL) for new chats with {bot.name}.
                      </CardDescription>
                    </div>
                    {selectionLocked && (
                      <StatusPill
                        data-testid="bot-selection-lock-pill"
                        tone="warn"
                        label={
                          modelLockMode === 'cloud_auto_only'
                            ? 'CLOUD (Managed) — Locked by org policy'
                            : 'Locked to org profile policy'
                        }
                      />
                    )}
                  </div>
                </CardHeader>
                <CardContent className="space-y-3">
                  <div className="flex flex-wrap items-center gap-3">
                    <label className="inline-flex items-center gap-3 text-sm">
                      <span style={{ color: 'var(--hugo-ink-secondary)' }}>
                        Default routing
                      </span>
                      <select
                        data-testid="bot-selection-default"
                        aria-label="Default model selection"
                        value={selectionLocked ? 'cloud' : defaultSelection.mode}
                        disabled={
                          !canWriteBot ||
                          !online ||
                          selectionLocked ||
                          updateBot.isPending
                        }
                        onChange={(e) =>
                          void handleDefaultSelectionChange(
                            e.target.value as ModelSelection['mode'],
                          )
                        }
                        className="hugo-focus-ring border px-3.5 py-1.5 text-sm disabled:opacity-50"
                        style={{
                          backgroundColor: 'var(--hugo-fill-control)',
                          borderColor: 'var(--hugo-fill-border-strong)',
                          color: 'var(--hugo-ink-primary)',
                          borderRadius: 'var(--hugo-radius-md)',
                        }}
                      >
                        <option value="cloud">Auto (JEV · Dip billed)</option>
                        <option value="profile" disabled={!hasSelectableProfile}>
                          {hasSelectableProfile
                            ? 'Custom Routing Profile (JEV · Dip billed)'
                            : 'PROFILE (no saved profiles)'}
                        </option>
                        <option value="manual">Direct Model (No JEV dip)</option>
                      </select>
                    </label>
                    <StatusPill
                      data-testid="bot-selection-dip-badge"
                      tone={!selectionLocked && defaultSelection.mode === 'manual' ? 'ok' : 'warn'}
                      className="px-3.5 py-0.5"
                      label={
                        !selectionLocked && defaultSelection.mode === 'manual'
                          ? 'Direct · No JEV dip'
                          : jevRoutingQuery.data
                            ? `JEV Dip · ${formatDipPer1kUsd(jevRoutingQuery.data.dip_fee_micros)}`
                            : 'JEV Dip billed'
                      }
                    />
                  </div>
                  {defaultSelection.mode === 'profile' &&
                    (availableProfiles.length > 0 || Boolean(defaultSelection.profile_id)) && (
                      <label className="inline-flex items-center gap-3 text-sm">
                        <span style={{ color: 'var(--hugo-ink-secondary)' }}>
                          Model profile
                        </span>
                        <select
                          data-testid="bot-selection-profile-pick"
                          aria-label="Default model profile"
                          value={defaultSelection.profile_id ?? ''}
                          disabled={
                            !canWriteBot ||
                            !online ||
                            selectionLocked ||
                            updateBot.isPending
                          }
                          onChange={(e) => void handleDefaultProfilePick(e.target.value)}
                          className="hugo-focus-ring border px-3.5 py-1.5 text-sm disabled:opacity-50"
                          style={{
                            backgroundColor: 'var(--hugo-fill-control)',
                            borderColor: 'var(--hugo-fill-border-strong)',
                            color: 'var(--hugo-ink-primary)',
                            borderRadius: 'var(--hugo-radius-md)',
                          }}
                        >
                          {(!defaultSelection.profile_id || savedProfileMissing) && (
                            <option value={defaultSelection.profile_id ?? ''} disabled>
                              {defaultSelection.profile_id
                                ? `Saved profile (${defaultSelection.profile_id} — unavailable)`
                                : 'Select a model profile…'}
                            </option>
                          )}
                          {availableProfiles.map((profile) => (
                            <option key={profile.id} value={profile.id}>
                              {profile.name}
                            </option>
                          ))}
                        </select>
                      </label>
                    )}
                  {defaultSelection.mode === 'manual' && directModelOptions.length > 0 && (
                    <label className="inline-flex items-center gap-3 text-sm">
                      <span style={{ color: 'var(--hugo-ink-secondary)' }}>
                        Direct model
                      </span>
                      <select
                        data-testid="bot-selection-direct-model-pick"
                        aria-label="Direct model"
                        value={defaultSelection.model_ref ?? directModelOptions[0]?.value ?? ''}
                        disabled={
                          !canWriteBot ||
                          !online ||
                          selectionLocked ||
                          updateBot.isPending
                        }
                        onChange={(e) => void handleDirectModelPick(e.target.value)}
                        className="hugo-focus-ring border px-3.5 py-1.5 text-sm disabled:opacity-50"
                        style={{
                          backgroundColor: 'var(--hugo-fill-control)',
                          borderColor: 'var(--hugo-fill-border-strong)',
                          color: 'var(--hugo-ink-primary)',
                          borderRadius: 'var(--hugo-radius-md)',
                        }}
                      >
                        {directModelOptions.map((opt) => (
                          <option key={opt.value} value={opt.value}>
                            {opt.label}
                          </option>
                        ))}
                      </select>
                    </label>
                  )}
                </CardContent>
              </Card>

              <Card>
                <CardHeader>
                  <CardTitle>Model roles</CardTitle>
                  <CardDescription>
                    Assign models per capability role. Provider badges include xAI (Grok); the computer role only offers vision-capable models.
                  </CardDescription>
                </CardHeader>
                <CardContent className="space-y-3">
                  {MODEL_ROLES.map((roleDef) => {
                    const currentRole = readBotRole(bot, roleDef.key);
                    const currentValue =
                      currentRole?.engine && currentRole?.model
                        ? `${currentRole.engine}/${currentRole.model}`
                        : 'fake/fake-smart';
                    const options = roleModelOptions[roleDef.key];
                    const hasCurrent = options.some((o) => o.value === currentValue);
                    const currentProvider = currentRole?.engine ?? 'fake';

                    return (
                      <div
                        key={roleDef.key}
                        className="flex flex-wrap items-center justify-between gap-3 border p-3"
                        style={{
                          borderColor: 'var(--hugo-fill-border)',
                          borderRadius: 'var(--hugo-radius-md)',
                        }}
                      >
                        <div>
                          <div className="flex items-center gap-2 font-medium text-sm">
                            <span>{roleDef.label}</span>
                            <StatusPill
                              tone="info"
                              label={providerBadgeLabel(currentProvider)}
                            />
                            {roleDef.visionOnly && (
                              <StatusPill tone="ok" label="Vision only" />
                            )}
                          </div>
                          <div
                            className="text-xs"
                            style={{ color: 'var(--hugo-ink-secondary)' }}
                          >
                            {roleDef.description}
                          </div>
                        </div>

                        <select
                          data-testid="bot-model-pick"
                          data-role={roleDef.key}
                          aria-label={`${roleDef.label} model`}
                          value={currentValue}
                          disabled={!canWriteBot || !online || updateBot.isPending}
                          onChange={(e) =>
                            void handleModelRoleChange(roleDef.key, e.target.value)
                          }
                          className="hugo-focus-ring border px-3 py-1.5 text-sm disabled:opacity-50"
                          style={{
                            backgroundColor: 'var(--hugo-fill-control)',
                            borderColor: 'var(--hugo-fill-border-strong)',
                            color: 'var(--hugo-ink-primary)',
                            borderRadius: 'var(--hugo-radius-md)',
                          }}
                        >
                          {!hasCurrent && (
                            <option value={currentValue}>
                              {currentValue} [{providerBadgeLabel(currentProvider)}]
                            </option>
                          )}
                          {options.map((opt) => (
                            <option key={opt.value} value={opt.value}>
                              {opt.label}
                            </option>
                          ))}
                        </select>
                      </div>
                    );
                  })}
                </CardContent>
              </Card>
            </TabsPanel>

            <TabsPanel value="permissions" className="space-y-4">
              <Card>
                <CardHeader>
                  <div className="flex flex-wrap items-center justify-between gap-2">
                    <div>
                      <CardTitle>Browser backend &amp; routing</CardTitle>
                      <CardDescription>
                        Active browser execution routing policy for {bot.name}.
                      </CardDescription>
                    </div>
                    <StatusPill
                      data-testid="bot-browser-routing-badge"
                      tone="info"
                      label={browserRoutingLabel(activeBrowserRouting)}
                    />
                  </div>
                </CardHeader>
                <CardContent>
                  <Button
                    data-testid="bot-browser-routing"
                    variant="outline"
                    onClick={() =>
                      void navigate({
                        to: `/browser-backends?bot=${encodeURIComponent(bot.id ?? botId)}`,
                      })
                    }
                  >
                    Configure browser routing
                  </Button>
                </CardContent>
              </Card>

              <Card>
                <CardHeader>
                  <CardTitle>Capability grants</CardTitle>
                  <CardDescription>
                    Control which non-secret capabilities and tools are granted to {bot.name}.
                  </CardDescription>
                </CardHeader>
                <CardContent className="space-y-3">
                  {grantsQuery.isError && (
                    <div
                      data-testid="bot-grants-error"
                      role="alert"
                      className="flex flex-wrap items-center justify-between gap-2 border px-3 py-2 text-xs"
                      style={{
                        backgroundColor: 'var(--hugo-status-error-surface)',
                        borderColor: 'var(--hugo-status-error)',
                        color: 'var(--hugo-status-error)',
                        borderRadius: 'var(--hugo-radius-sm)',
                      }}
                    >
                      <span>
                        {grantsQuery.error instanceof Error
                          ? grantsQuery.error.message
                          : 'Unable to load capability grants.'}
                      </span>
                      <Button
                        data-testid="bot-grants-retry"
                        size="sm"
                        variant="outline"
                        onClick={() => void grantsQuery.refetch()}
                      >
                        Retry
                      </Button>
                    </div>
                  )}
                  {STANDARD_CAPABILITY_GRANTS.map((grant) => {
                    const granted = activeGrants.some(
                      (g) => g.kind === grant.kind && g.ref === grant.ref,
                    );
                    return (
                      <div
                        key={`${grant.kind}:${grant.ref}`}
                        className="flex flex-wrap items-center justify-between gap-3 border p-3"
                        style={{
                          borderColor: 'var(--hugo-fill-border)',
                          borderRadius: 'var(--hugo-radius-md)',
                        }}
                      >
                        <div>
                          <div className="font-medium text-sm">{grant.label}</div>
                          <div
                            className="text-xs"
                            style={{ color: 'var(--hugo-ink-secondary)' }}
                          >
                            {grant.description}
                          </div>
                        </div>
                        <Switch
                          data-testid="perm-toggle"
                          data-grant-ref={grant.ref}
                          checked={granted}
                          disabled={
                            !canWriteBot ||
                            !online ||
                            putGrants.isPending ||
                            grantsUnavailable
                          }
                          onCheckedChange={(checked) =>
                            void handleGrantToggle(grant.kind, grant.ref, checked)
                          }
                          aria-label={grant.label}
                        />
                      </div>
                    );
                  })}
                </CardContent>
              </Card>
            </TabsPanel>

            <TabsPanel value="placement" className="space-y-4">
              <Card>
                <CardHeader>
                  <CardTitle>Execution placement</CardTitle>
                  <CardDescription>
                    Choose where {bot.name} runs its tools and companion browser sessions.
                  </CardDescription>
                </CardHeader>
                <CardContent className="space-y-4">
                  <div className="flex flex-wrap items-center gap-4">
                    <label className="inline-flex items-center gap-2 text-sm">
                      <span style={{ color: 'var(--hugo-ink-secondary)' }}>
                        Placement mode
                      </span>
                      <select
                        data-testid="bot-placement-pick"
                        aria-label="Bot placement"
                        value={bot.placement ?? 'local'}
                        disabled={!canWriteBot || !online || setPlacement.isPending}
                        onChange={(e) =>
                          void handlePlacementChange(
                            e.target.value,
                            bot.computer_id ?? null,
                          )
                        }
                        className="hugo-focus-ring border px-3 py-1.5 text-sm disabled:opacity-50"
                        style={{
                          backgroundColor: 'var(--hugo-fill-control)',
                          borderColor: 'var(--hugo-fill-border-strong)',
                          color: 'var(--hugo-ink-primary)',
                          borderRadius: 'var(--hugo-radius-md)',
                        }}
                      >
                        <option value="local">Local host</option>
                        <option value="cloud">Managed cloud</option>
                        <option value="companion">Companion computer</option>
                        <option value="host_with_failover">Host with cloud failover</option>
                      </select>
                    </label>

                    {canReadComputers && (computersQuery.data ?? []).length > 0 && (
                      <label className="inline-flex items-center gap-2 text-sm">
                        <span style={{ color: 'var(--hugo-ink-secondary)' }}>
                          Companion computer
                        </span>
                        <select
                          data-testid="bot-computer-pick"
                          aria-label="Companion computer"
                          value={bot.computer_id ?? ''}
                          disabled={!canWriteBot || !online || setPlacement.isPending}
                          onChange={(e) =>
                            void handlePlacementChange(
                              bot.placement ?? 'companion',
                              e.target.value || null,
                            )
                          }
                          className="hugo-focus-ring border px-3 py-1.5 text-sm disabled:opacity-50"
                          style={{
                            backgroundColor: 'var(--hugo-fill-control)',
                            borderColor: 'var(--hugo-fill-border-strong)',
                            color: 'var(--hugo-ink-primary)',
                            borderRadius: 'var(--hugo-radius-md)',
                          }}
                        >
                          <option value="">None</option>
                          {(computersQuery.data ?? []).map((comp) => (
                            <option key={comp.id} value={comp.id}>
                              {comp.name} ({comp.state})
                            </option>
                          ))}
                        </select>
                      </label>
                    )}
                  </div>
                </CardContent>
              </Card>

              <Card>
                <CardHeader>
                  <CardTitle>Portable export</CardTitle>
                  <CardDescription>
                    Download a secret-free JSON bundle of {bot.name}&apos;s instructions, model roles, and non-secret grants.
                  </CardDescription>
                </CardHeader>
                <CardContent className="space-y-3">
                  <Button
                    data-testid="bot-export"
                    variant="outline"
                    disabled={!online || exportBot.isPending}
                    onClick={() => void handleExport()}
                  >
                    {exportBot.isPending ? 'Exporting…' : 'Export bot JSON'}
                  </Button>

                  {exportedSummary && (
                    <div
                      data-testid="bot-export-ready"
                      role="status"
                      className="text-xs font-mono"
                      style={{ color: 'var(--hugo-status-ok)' }}
                    >
                      {exportedSummary}
                    </div>
                  )}
                </CardContent>
              </Card>
            </TabsPanel>
          </TabsRoot>
        )}
      </ScreenState>
    </section>
  );
}
