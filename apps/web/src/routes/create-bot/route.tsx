import { useCallback, useMemo, useRef, useState } from 'react';
import { Link, useNavigate } from '@tanstack/react-router';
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
import { QuestionCard } from '../../components/chat';
import { useApiClient } from '../../app/api';
import { PermissionGate, useOnlineStatus, usePermissions } from '../../app/auth';
import {
  isPlanLimitError,
  resolveCreatedBotDestination,
  useBotTemplatesQuery,
  useCreateBotMutation,
  useImportBotMutation,
  type Bot,
  type CreateBotRequest,
} from './queries';

export interface BotTemplateOption {
  id: string;
  name: string;
  summary: string;
  avatar: string;
  instructions: string;
  approvalMode: NonNullable<CreateBotRequest['approval_mode']>;
  placement: NonNullable<CreateBotRequest['placement']>;
}

const BUILTIN_TEMPLATES: readonly BotTemplateOption[] = [
  {
    id: 'tpl-ops',
    name: 'ops-helper',
    summary: 'Coordinates CRM exports, daily standup digests, and approval-gated handoffs.',
    avatar: 'teal',
    instructions:
      'Coordinate workspace operations, draft weekly status digests, and always ask for human approval before external send or publish actions.',
    approvalMode: 'ask',
    placement: 'local',
  },
  {
    id: 'tpl-research',
    name: 'research-scout',
    summary: 'Gathers primary sources, synthesizes briefs, and flags contradictions.',
    avatar: 'sky',
    instructions:
      'Investigate assigned topics using primary sources, cite every claim, and deliver structured briefs.',
    approvalMode: 'ask',
    placement: 'cloud',
  },
  {
    id: 'tpl-finance',
    name: 'finance-digest',
    summary: 'Reconciles pipeline metrics and prepares weekly revenue summaries.',
    avatar: 'emerald',
    instructions:
      'Compile weekly pipeline and revenue digests. Never execute payments or external financial changes without explicit human sign-off.',
    approvalMode: 'ask',
    placement: 'local',
  },
];

const AVATAR_OPTIONS = ['teal', 'indigo', 'emerald', 'sky', 'violet', 'amber'] as const;

function proposeBotFromDescription(description: string): {
  name: string;
  instructions: string;
  approvalMode: NonNullable<CreateBotRequest['approval_mode']>;
  placement: NonNullable<CreateBotRequest['placement']>;
} {
  const words = description
    .toLowerCase()
    .replace(/[^a-z0-9\s]+/g, ' ')
    .trim()
    .split(/\s+/)
    .filter((w) => w.length > 2)
    .slice(0, 2);
  const name = words.length > 0 ? words.join('-') : 'new-assistant';
  return {
    name,
    instructions: `You are ${name}. Job: ${description.trim()}. Always ask before irreversible external actions.`,
    approvalMode: 'ask',
    placement: 'local',
  };
}

export function CreateBotRoute() {
  const api = useApiClient();
  const online = useOnlineStatus();
  const navigate = useNavigate();
  const { hasPermission, permissionsLoaded } = usePermissions();

  const canWriteBot = permissionsLoaded && hasPermission('bot', 'write');
  const canReadRegistry = permissionsLoaded && hasPermission('registry', 'read');
  const canWriteConversations = permissionsLoaded && hasPermission('conversation', 'write');

  const templatesQuery = useBotTemplatesQuery(online && canReadRegistry);
  const createBotMutation = useCreateBotMutation();
  const importBotMutation = useImportBotMutation();

  const [jobDescription, setJobDescription] = useState('');
  const [proposalActive, setProposalActive] = useState(false);
  const [proposalRevision, setProposalRevision] = useState(0);
  const [name, setName] = useState('');
  const [avatar, setAvatar] = useState<string>('teal');
  const [instructions, setInstructions] = useState('');
  const [approvalMode, setApprovalMode] =
    useState<NonNullable<CreateBotRequest['approval_mode']>>('ask');
  const [placement, setPlacement] =
    useState<NonNullable<CreateBotRequest['placement']>>('local');

  const [validationError, setValidationError] = useState<string | null>(null);
  const [planLimitDetail, setPlanLimitDetail] = useState<string | null>(null);
  const [submitError, setSubmitError] = useState<string | null>(null);
  const [submittingFlow, setSubmittingFlow] = useState(false);
  const fileInputRef = useRef<HTMLInputElement | null>(null);
  const createdBotRef = useRef<Bot | null>(null);

  const templates = useMemo<BotTemplateOption[]>(() => {
    const fromRegistry: BotTemplateOption[] = (templatesQuery.data ?? []).map(
      (item, idx) => {
        const pluginName = item.name ?? `template-${idx + 1}`;
        return {
          id: `reg-${pluginName}`,
          name: pluginName,
          summary:
            item.description ||
            `Registry template (${item.latest_version ?? 'latest'})`,
          avatar: 'indigo',
          instructions: `You are ${pluginName}. ${item.description ?? ''}`.trim(),
          approvalMode: 'ask',
          placement: 'local',
        };
      },
    );
    return [...fromRegistry, ...BUILTIN_TEMPLATES];
  }, [templatesQuery.data]);

  const handleDescribeSubmit = useCallback(() => {
    const trimmed = jobDescription.trim();
    if (!trimmed) {
      setValidationError('Describe the job this bot should handle first.');
      return;
    }
    setValidationError(null);
    const proposal = proposeBotFromDescription(trimmed);
    setName(proposal.name);
    setInstructions(proposal.instructions);
    setApprovalMode(proposal.approvalMode);
    setPlacement(proposal.placement);
    setProposalActive(true);
    setProposalRevision((rev) => rev + 1);
  }, [jobDescription]);

  const handleApplyTemplate = useCallback((tpl: BotTemplateOption) => {
    setValidationError(null);
    setPlanLimitDetail(null);
    setSubmitError(null);
    setName(tpl.name);
    setAvatar(tpl.avatar);
    setInstructions(tpl.instructions);
    setApprovalMode(tpl.approvalMode);
    setPlacement(tpl.placement);
  }, []);

  const handleAcceptCreate = useCallback(async () => {
    if (!canWriteBot || !online || submittingFlow || createBotMutation.isPending) return;
    const trimmedName = name.trim();
    if (!trimmedName) {
      setValidationError('Bot name is required.');
      return;
    }

    setValidationError(null);
    setPlanLimitDetail(null);
    setSubmitError(null);
    setSubmittingFlow(true);

    try {
      const created =
        createdBotRef.current ??
        (await createBotMutation.mutateAsync({
          name: trimmedName,
          avatar,
          instructions:
            instructions.trim() ||
            `You are ${trimmedName}, a helpful HUGO workspace assistant.`,
          approval_mode: approvalMode,
          placement,
          memory_on: true,
        }));
      createdBotRef.current = created;
      const destination = await resolveCreatedBotDestination(
        api,
        created,
        canWriteConversations,
      );
      await navigate({ to: destination });
    } catch (err: unknown) {
      if (isPlanLimitError(err)) {
        setPlanLimitDetail(err.message);
      } else {
        setSubmitError(
          err instanceof Error ? err.message : 'Unable to create bot.',
        );
      }
    } finally {
      setSubmittingFlow(false);
    }
  }, [
    canWriteBot,
    online,
    submittingFlow,
    createBotMutation,
    name,
    avatar,
    instructions,
    approvalMode,
    placement,
    api,
    canWriteConversations,
    navigate,
  ]);

  const handleImportFileChange = useCallback(
    async (e: React.ChangeEvent<HTMLInputElement>) => {
      const file = e.target.files?.[0];
      e.target.value = '';
      if (
        !file ||
        !canWriteBot ||
        !online ||
        submittingFlow ||
        importBotMutation.isPending
      ) {
        return;
      }
      setValidationError(null);
      setPlanLimitDetail(null);
      setSubmitError(null);

      let parsed: unknown;
      try {
        const text = await file.text();
        parsed = JSON.parse(text);
      } catch {
        setSubmitError('Selected file is not valid JSON.');
        return;
      }
      if (!parsed || typeof parsed !== 'object' || Array.isArray(parsed)) {
        setSubmitError('Bot import file must contain a JSON object.');
        return;
      }

      setSubmittingFlow(true);
      try {
        const imported = await importBotMutation.mutateAsync(
          parsed as Record<string, unknown>,
        );
        createdBotRef.current = imported;
        const destination = await resolveCreatedBotDestination(
          api,
          imported,
          canWriteConversations,
        );
        await navigate({ to: destination });
      } catch (err: unknown) {
        if (isPlanLimitError(err)) {
          setPlanLimitDetail(err.message);
        } else {
          setSubmitError(
            err instanceof Error ? err.message : 'Unable to import bot.',
          );
        }
      } finally {
        setSubmittingFlow(false);
      }
    },
    [
      canWriteBot,
      online,
      submittingFlow,
      importBotMutation,
      api,
      canWriteConversations,
      navigate,
    ],
  );

  if (permissionsLoaded && !canWriteBot) {
    return (
      <section data-testid="screen-create-bot" className="mx-auto w-full max-w-4xl space-y-4">
        <div data-testid="create-bot-forbidden">
          <ScreenState
            state="error"
            errorMessage="You do not have permission to create bots in this workspace."
          />
        </div>
      </section>
    );
  }

  let lifecycle: ScreenLifecycleState = 'ready';
  if (!online) {
    lifecycle = 'offline';
  } else if (!permissionsLoaded || (templatesQuery.isPending && canReadRegistry)) {
    lifecycle = 'loading';
  } else if (templatesQuery.isError) {
    lifecycle = 'error';
  }

  const busy = submittingFlow || createBotMutation.isPending || importBotMutation.isPending;

  return (
    <section
      data-testid="screen-create-bot"
      className="mx-auto w-full max-w-4xl space-y-5"
    >
      <header className="flex flex-wrap items-center justify-between gap-3">
        <div>
          <h1 className="m-0 text-xl font-semibold">Create a bot</h1>
          <p className="mt-1 text-sm" style={{ color: 'var(--hugo-ink-secondary)' }}>
            Describe a job, pick a template, or import a portable bot definition.
          </p>
        </div>

        <div className="flex items-center gap-2">
          <StatusPill
            data-testid="create-bot-status-pill"
            tone={!online ? 'warn' : submitError || planLimitDetail ? 'error' : 'ok'}
            label={!online ? 'Offline' : busy ? 'Creating' : 'Ready'}
          />
          <input
            ref={fileInputRef}
            data-testid="newbot-import-input"
            type="file"
            accept=".json,application/json"
            className="hidden"
            onChange={(e) => void handleImportFileChange(e)}
          />
          <Button
            data-testid="newbot-import"
            variant="outline"
            disabled={!online || !permissionsLoaded || busy}
            onClick={() => fileInputRef.current?.click()}
          >
            {importBotMutation.isPending ? 'Importing…' : 'Import bot JSON'}
          </Button>
        </div>
      </header>

      <ScreenState
        state={lifecycle}
        errorMessage={
          templatesQuery.error instanceof Error
            ? templatesQuery.error.message
            : 'Unable to load templates.'
        }
        onRetry={() => void templatesQuery.refetch()}
        retryTestId="create-bot-error-retry"
      >
        <div className="space-y-5">
          {planLimitDetail && (
            <Card data-testid="plan-limit-banner" role="alert">
              <CardHeader>
                <div className="flex flex-wrap items-center justify-between gap-2">
                  <CardTitle>Plan limit reached</CardTitle>
                  <StatusPill tone="warn" label="Upgrade required" />
                </div>
                <CardDescription>{planLimitDetail}</CardDescription>
              </CardHeader>
              <CardFooter>
                <PermissionGate require={{ obj: 'entitlement', act: 'read' }}>
                  <Link
                    to="/portal/plan"
                    data-testid="plan-limit-upgrade-link"
                    className="hugo-focus-ring inline-flex items-center border px-3 py-1.5 text-sm font-medium"
                    style={{
                      borderColor: 'var(--hugo-identity-teal)',
                      backgroundColor: 'var(--hugo-identity-teal)',
                      color: 'var(--hugo-ink-inverse)',
                      borderRadius: 'var(--hugo-radius-md)',
                    }}
                  >
                    View workspace plan
                  </Link>
                </PermissionGate>
              </CardFooter>
            </Card>
          )}

          {submitError && (
            <div
              data-testid="create-bot-error"
              role="alert"
              className="border px-3 py-2 text-xs"
              style={{
                backgroundColor: 'var(--hugo-status-error-surface)',
                borderColor: 'var(--hugo-status-error)',
                color: 'var(--hugo-status-error)',
                borderRadius: 'var(--hugo-radius-sm)',
              }}
            >
              {submitError}
            </div>
          )}

          {/* 1. Describe a job -> interactive proposal + question cards */}
          <Card>
            <CardHeader>
              <CardTitle>Describe the job</CardTitle>
              <CardDescription>
                Tell HUGO what you want this bot to automate and answer a quick clarifying question.
              </CardDescription>
            </CardHeader>
            <CardContent className="space-y-3">
              <textarea
                data-testid="newbot-describe-input"
                rows={3}
                placeholder="Example: Export weekly CRM leads, summarize pipeline deltas, and ask me before emailing reports…"
                value={jobDescription}
                disabled={!online || busy}
                onChange={(e) => setJobDescription(e.target.value)}
                className="hugo-focus-ring w-full resize-y border p-2.5 text-sm"
                style={{
                  backgroundColor: 'var(--hugo-fill-subtle)',
                  borderColor: 'var(--hugo-fill-border-strong)',
                  color: 'var(--hugo-ink-primary)',
                  borderRadius: 'var(--hugo-radius-md)',
                }}
              />
              <div>
                <Button
                  data-testid="newbot-describe-send"
                  variant="default"
                  disabled={!online || busy}
                  onClick={handleDescribeSubmit}
                >
                  Propose bot
                </Button>
              </div>

              {proposalActive && (
                <div className="space-y-3 pt-2" data-testid="newbot-proposal-questions">
                  <QuestionCard
                    key={`newbot-q-approval-${proposalRevision}`}
                    question={{
                      id: `newbot-q-approval-${proposalRevision}`,
                      kind: 'ask_user',
                      prompt: 'How should this bot handle external actions?',
                      choices: [
                        'Ask before changes',
                        'Auto-review',
                        'Full auto',
                      ],
                    }}
                    onAnswer={(ans) => {
                      const chosen = ans.selected ?? '';
                      if (chosen.startsWith('Auto')) {
                        setApprovalMode('auto');
                      } else if (chosen.startsWith('Full')) {
                        setApprovalMode('full');
                      } else {
                        setApprovalMode('ask');
                      }
                    }}
                  />
                </div>
              )}
            </CardContent>
          </Card>

          {/* 2. Starter templates */}
          <Card>
            <CardHeader>
              <CardTitle>Or start from a template</CardTitle>
              <CardDescription>
                Prefills name, instructions, and defaults from workspace and registry templates.
              </CardDescription>
            </CardHeader>
            <CardContent>
              {templates.length === 0 ? (
                <ScreenState
                  state="empty"
                  emptyTitle="No templates available"
                  emptyDescription="Configure your bot directly below."
                />
              ) : (
                <div className="grid grid-cols-1 gap-3 sm:grid-cols-3">
                  {templates.map((tpl) => (
                    <button
                      key={tpl.id}
                      type="button"
                      data-testid="newbot-template"
                      data-template-id={tpl.id}
                      disabled={!online || busy}
                      onClick={() => handleApplyTemplate(tpl)}
                      className="hugo-focus-ring hugo-transition flex cursor-pointer flex-col gap-1 border p-3 text-left"
                      style={{
                        backgroundColor: 'var(--hugo-fill-subtle)',
                        borderColor: 'var(--hugo-fill-border)',
                        color: 'var(--hugo-ink-primary)',
                        borderRadius: 'var(--hugo-radius-md)',
                      }}
                    >
                      <span className="font-medium text-sm">{tpl.name}</span>
                      <span
                        className="text-xs"
                        style={{ color: 'var(--hugo-ink-secondary)' }}
                      >
                        {tpl.summary}
                      </span>
                    </button>
                  ))}
                </div>
              )}
            </CardContent>
          </Card>

          {/* 3. Bot details & confirm */}
          <Card>
            <CardHeader>
              <CardTitle>Bot details</CardTitle>
              <CardDescription>
                Review or customize the name, avatar identity, and instructions before creating.
              </CardDescription>
            </CardHeader>
            <CardContent className="space-y-4">
              <div className="space-y-1.5">
                <label
                  htmlFor="create-bot-name"
                  className="block text-xs font-medium"
                  style={{ color: 'var(--hugo-ink-secondary)' }}
                >
                  Bot name
                </label>
                <Input
                  id="create-bot-name"
                  data-testid="bot-name"
                  placeholder="e.g. atlas-ops"
                  value={name}
                  disabled={!online || busy}
                  onChange={(e) => {
                    setName(e.target.value);
                    if (validationError) setValidationError(null);
                  }}
                />
                {validationError && (
                  <p
                    data-testid="bot-name-error"
                    role="alert"
                    className="m-0 text-xs"
                    style={{ color: 'var(--hugo-status-error)' }}
                  >
                    {validationError}
                  </p>
                )}
              </div>

              <div className="space-y-1.5">
                <div
                  className="text-xs font-medium"
                  style={{ color: 'var(--hugo-ink-secondary)' }}
                >
                  Avatar color
                </div>
                <div className="flex flex-wrap gap-2">
                  {AVATAR_OPTIONS.map((option) => (
                    <Button
                      key={option}
                      data-testid="bot-avatar-pick"
                      data-avatar={option}
                      size="sm"
                      variant={avatar === option ? 'primary' : 'outline'}
                      aria-pressed={avatar === option}
                      disabled={!online || busy}
                      onClick={() => setAvatar(option)}
                    >
                      {option}
                    </Button>
                  ))}
                </div>
              </div>

              <label className="block space-y-1.5">
                <span
                  className="text-xs font-medium"
                  style={{ color: 'var(--hugo-ink-secondary)' }}
                >
                  Instructions
                </span>
                <textarea
                  data-testid="newbot-instructions"
                  rows={4}
                  placeholder="Standing instructions for this bot…"
                  value={instructions}
                  disabled={!online || busy}
                  onChange={(e) => setInstructions(e.target.value)}
                  className="hugo-focus-ring w-full resize-y border p-2.5 text-sm"
                  style={{
                    backgroundColor: 'var(--hugo-fill-subtle)',
                    borderColor: 'var(--hugo-fill-border-strong)',
                    color: 'var(--hugo-ink-primary)',
                    borderRadius: 'var(--hugo-radius-md)',
                  }}
                />
              </label>
            </CardContent>

            <CardFooter className="justify-between">
              <div className="flex items-center gap-2 text-xs">
                <StatusPill tone="info" label={`Approval: ${approvalMode}`} />
                <StatusPill tone="idle" label={`Placement: ${placement}`} />
              </div>

              <Button
                data-testid="newbot-accept"
                variant="primary"
                disabled={!online || busy}
                onClick={() => void handleAcceptCreate()}
              >
                {createBotMutation.isPending ? 'Creating bot…' : 'Create bot'}
              </Button>
            </CardFooter>
          </Card>
        </div>
      </ScreenState>
    </section>
  );
}
