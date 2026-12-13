import { useCallback, useMemo, useState } from 'react';
import { useQuery, useQueryClient } from '@tanstack/react-query';
import { useNavigate, useParams, useRouterState } from '@tanstack/react-router';
import { useApiClient } from '../../app/api';
import { PermissionGate, useOnlineStatus, usePermissions } from '../../app/auth';
import {
  ApprovalCard,
  QuestionCard,
  extractActionErrorFromResult,
  extractActionErrorFromThrown,
  type QuestionAnswerPayload,
} from '../../components/chat';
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
  type ScreenLifecycleState,
} from '../../components/ui';
import {
  ApiQueryError,
  answerApprovalRequest,
  approvalCardsQueryKeys,
  decideDiscoveredIntegrationRequest,
  extractDiscoveredIntegrations,
  extractQuestionsFromApprovals,
  extractRoutineBatchName,
  fetchBotSignInRequests,
  fetchConversationApprovals,
  isQuestionApproval,
  isRoutineBatchApproval,
  submitMfaCodeRequest,
  takeOverSignInRequest,
  toApprovalRequestedData,
  type ApprovalAnswer,
  type DiscoveredIntegrationRecord,
  type IntegrationDecisionRequest,
  type SignInMFACodeResult,
  type SignInRequestRecord,
} from './queries';

export interface ApprovalCardsScreenProps {
  botId: string;
  conversationId: string;
  approvalId?: string;
  /** Optional discovered integration candidates surfaced directly in the card stream. */
  discoveredIntegrations?: readonly DiscoveredIntegrationRecord[];
  /** Optional active sign-in / MFA requests when already known by parent chat view. */
  initialSignInRequests?: readonly SignInRequestRecord[];
  onNavigate?: (to: string) => void;
}

function outcomeSummaryText(answer: ApprovalAnswer, queued: boolean): string {
  if (queued) {
    return 'Decision queued — will apply when the bot reconnects.';
  }
  switch (answer) {
    case 'allow_once':
      return 'Allowed once — run continues.';
    case 'allow_conversation':
      return 'Allowed for this conversation — run continues.';
    case 'allow_always':
      return 'Always allowed — policy rule saved and run continues.';
    case 'deny':
      return 'Denied — bot was told no.';
    default: {
      const _exhaustive: never = answer;
      return _exhaustive;
    }
  }
}

function discoveryOutcomeLabel(decision: IntegrationDecisionRequest['decision']): string {
  switch (decision) {
    case 'approve':
      return 'Digital MCP approved for this domain.';
    case 'deny_and_force_browser':
      return 'Denied — domain pinned to Browser MCP (force_browser).';
    case 'deny':
      return 'Using Browser MCP for this run only.';
    default: {
      const _exhaustive: never = decision;
      return _exhaustive;
    }
  }
}

function parseApprovalIdFromLocation(hash: string, searchStr: string): string | undefined {
  const cleanHash = hash.replace(/^#/, '');
  if (cleanHash.startsWith('card=')) {
    const val = decodeURIComponent(cleanHash.slice('card='.length)).trim();
    if (val !== '') return val;
  }
  if (cleanHash.startsWith('card:')) {
    const val = decodeURIComponent(cleanHash.slice('card:'.length)).trim();
    if (val !== '') return val;
  }
  if (searchStr) {
    const params = new URLSearchParams(searchStr);
    const val = params.get('approvalId')?.trim();
    if (val) return val;
  }
  return undefined;
}

interface MfaQuickEntryCardProps {
  request: SignInRequestRecord;
  canSubmitMfa: boolean;
  canTakeOver: boolean;
  onNavigate?: (to: string) => void;
}

function MfaQuickEntryCard({
  request,
  canSubmitMfa,
  canTakeOver,
  onNavigate,
}: MfaQuickEntryCardProps) {
  const api = useApiClient();
  const [code, setCode] = useState('');
  const [submitting, setSubmitting] = useState(false);
  const [escalating, setEscalating] = useState(false);
  const [result, setResult] = useState<SignInMFACodeResult | null>(null);
  const [escalatedMessage, setEscalatedMessage] = useState<string | null>(null);
  const [errorMessage, setErrorMessage] = useState<string | null>(null);

  const requestId = request.id ?? '';
  const sanitizedDigits = code.replace(/\s+/g, '');

  const handleSubmit = async () => {
    if (!canSubmitMfa || submitting || requestId === '' || sanitizedDigits === '') {
      return;
    }
    const payloadCode = sanitizedDigits;
    // Clear the ephemeral verification code from component state immediately.
    setCode('');
    setSubmitting(true);
    setErrorMessage(null);
    try {
      const res = await submitMfaCodeRequest(api, requestId, {
        code: payloadCode,
      });
      if (res.status >= 400 || !res.data) {
        const errInfo = extractActionErrorFromResult({
          response: { status: res.status },
          error: res.error,
        });
        setErrorMessage(errInfo?.message ?? `MFA code rejected (HTTP ${res.status}).`);
      } else {
        setResult(res.data);
      }
    } catch (err: unknown) {
      setErrorMessage(extractActionErrorFromThrown(err).message);
    } finally {
      setSubmitting(false);
    }
  };

  const handleTakeoverFallback = async () => {
    if (!canTakeOver || escalating || requestId === '') {
      return;
    }
    setEscalating(true);
    setErrorMessage(null);
    try {
      const res = await takeOverSignInRequest(api, requestId);
      if (res.status >= 400) {
        const errInfo = extractActionErrorFromResult({
          response: { status: res.status },
          error: res.error,
        });
        setErrorMessage(errInfo?.message ?? `Unable to start browser takeover (HTTP ${res.status}).`);
      } else {
        setEscalatedMessage('Escalated to live browser takeover.');
        if (request.computer_id && onNavigate) {
          onNavigate(`/computers/${request.computer_id}/live`);
        }
      }
    } catch (err: unknown) {
      setErrorMessage(extractActionErrorFromThrown(err).message);
    } finally {
      setEscalating(false);
    }
  };

  return (
    <Card data-testid="mfa-quick-entry-card" data-signin-id={requestId}>
      <CardHeader>
        <div>
          <CardTitle>Verification code for {request.site ?? 'sign-in'}</CardTitle>
          <CardDescription>
            {request.reason ??
              'Enter your 6-digit one-time verification code. Codes are streamed directly and never logged or stored.'}
          </CardDescription>
        </div>
        <StatusPill
          tone={result?.accepted ? 'ok' : escalatedMessage ? 'info' : 'warn'}
          label={
            result?.accepted
              ? 'Code accepted'
              : escalatedMessage
                ? 'Browser takeover active'
                : 'MFA code required'
          }
        />
      </CardHeader>

      <CardContent>
        <div className="space-y-3">
          <Input
            data-testid="mfa-code-input"
            type="password"
            inputMode="numeric"
            autoComplete="one-time-code"
            aria-label="6-digit MFA verification code"
            placeholder="Enter 6-digit code"
            maxLength={8}
            value={code}
            disabled={!canSubmitMfa || submitting || Boolean(result?.accepted)}
            onChange={(e) => setCode(e.target.value)}
            onKeyDown={(e) => {
              if (e.key === 'Enter') {
                e.preventDefault();
                void handleSubmit();
              }
            }}
          />

          {result && (
            <div
              data-testid="mfa-code-result"
              role="status"
              className="border px-3 py-2 text-xs"
              style={{
                backgroundColor: 'var(--hugo-status-ok-surface)',
                borderColor: 'var(--hugo-status-ok)',
                color: 'var(--hugo-status-ok)',
                borderRadius: 'var(--hugo-radius-sm)',
              }}
            >
              Verification code submitted via {result.strategy}. Attempts remaining:{' '}
              {result.attempts_remaining}.
            </div>
          )}

          {escalatedMessage && (
            <div
              data-testid="mfa-takeover-status"
              role="status"
              className="border px-3 py-2 text-xs"
              style={{
                backgroundColor: 'var(--hugo-status-info-surface)',
                borderColor: 'var(--hugo-status-info)',
                color: 'var(--hugo-status-info)',
                borderRadius: 'var(--hugo-radius-sm)',
              }}
            >
              {escalatedMessage}
            </div>
          )}

          {errorMessage && (
            <div
              data-testid="mfa-error"
              role="alert"
              className="border px-3 py-2 text-xs"
              style={{
                backgroundColor: 'var(--hugo-status-error-surface)',
                borderColor: 'var(--hugo-status-error)',
                color: 'var(--hugo-status-error)',
                borderRadius: 'var(--hugo-radius-sm)',
              }}
            >
              {errorMessage}
            </div>
          )}
        </div>
      </CardContent>

      <CardFooter>
        <Button
          data-testid="mfa-code-submit"
          variant="primary"
          disabled={!canSubmitMfa || submitting || sanitizedDigits.length === 0 || Boolean(result?.accepted)}
          onClick={() => void handleSubmit()}
        >
          {submitting ? 'Submitting…' : 'Submit code'}
        </Button>
        <Button
          data-testid="mfa-takeover-fallback"
          variant="outline"
          disabled={!canTakeOver || escalating}
          onClick={() => void handleTakeoverFallback()}
        >
          {escalating ? 'Opening browser…' : 'Take over browser'}
        </Button>
      </CardFooter>
    </Card>
  );
}

interface DiscoveryConsentCardProps {
  integration: DiscoveredIntegrationRecord;
  botId: string;
  canDecide: boolean;
}

function DiscoveryConsentCard({ integration, botId, canDecide }: DiscoveryConsentCardProps) {
  const api = useApiClient();
  const [submitting, setSubmitting] = useState(false);
  const [decision, setDecision] = useState<IntegrationDecisionRequest['decision'] | null>(null);
  const [policyMode, setPolicyMode] = useState<string | null>(null);
  const [errorMessage, setErrorMessage] = useState<string | null>(null);

  const handleDecision = async (nextDecision: IntegrationDecisionRequest['decision']) => {
    if (!canDecide || submitting || decision !== null) {
      return;
    }
    setSubmitting(true);
    setErrorMessage(null);
    try {
      const res = await decideDiscoveredIntegrationRequest(api, integration.id, {
        decision: nextDecision,
        bot_id: integration.bot_id ?? botId,
      });
      if (res.status >= 400 || !res.data) {
        const errInfo = extractActionErrorFromResult({
          response: { status: res.status },
          error: res.error,
        });
        setErrorMessage(errInfo?.message ?? `Decision failed (HTTP ${res.status}).`);
      } else {
        setDecision(nextDecision);
        setPolicyMode(res.data.policy?.routing_mode ?? null);
      }
    } catch (err: unknown) {
      setErrorMessage(extractActionErrorFromThrown(err).message);
    } finally {
      setSubmitting(false);
    }
  };

  const disabled = !canDecide || submitting || decision !== null;

  return (
    <Card data-testid="discovery-consent-card" data-integration-id={integration.id}>
      <CardHeader>
        <div>
          <CardTitle>Digital integration discovered for {integration.domain}</CardTitle>
          <CardDescription>
            Connector: {integration.connector_kind} · Source:{' '}
            {integration.discovery_source ?? 'directory'} · Trust tier: {integration.trust_tier}
          </CardDescription>
        </div>
        <StatusPill
          tone={
            decision === 'approve'
              ? 'ok'
              : decision === 'deny_and_force_browser'
                ? 'info'
                : decision === 'deny'
                  ? 'idle'
                  : 'warn'
          }
          label={
            decision === null
              ? 'Consent required'
              : policyMode
                ? `Policy: ${policyMode}`
                : 'Decision recorded'
          }
        />
      </CardHeader>

      <CardContent>
        {integration.endpoint_url && (
          <p className="m-0 font-mono text-xs" style={{ color: 'var(--hugo-ink-secondary)' }}>
            Endpoint: {integration.endpoint_url}
          </p>
        )}

        {decision !== null && (
          <div
            data-testid="discovery-decision-result"
            role="status"
            className="mt-2 border px-3 py-2 text-xs"
            style={{
              backgroundColor: 'var(--hugo-status-ok-surface)',
              borderColor: 'var(--hugo-status-ok)',
              color: 'var(--hugo-status-ok)',
              borderRadius: 'var(--hugo-radius-sm)',
            }}
          >
            {discoveryOutcomeLabel(decision)}
          </div>
        )}

        {errorMessage && (
          <div
            data-testid="discovery-error"
            role="alert"
            className="mt-2 border px-3 py-2 text-xs"
            style={{
              backgroundColor: 'var(--hugo-status-error-surface)',
              borderColor: 'var(--hugo-status-error)',
              color: 'var(--hugo-status-error)',
              borderRadius: 'var(--hugo-radius-sm)',
            }}
          >
            {errorMessage}
          </div>
        )}
      </CardContent>

      <CardFooter>
        <Button
          data-testid="discovery-use-mcp"
          variant="primary"
          disabled={disabled}
          onClick={() => void handleDecision('approve')}
        >
          Use Digital MCP
        </Button>
        <Button
          data-testid="discovery-deny-browser"
          variant="danger"
          disabled={disabled}
          onClick={() => void handleDecision('deny_and_force_browser')}
        >
          Deny &amp; always use browser
        </Button>
        <Button
          data-testid="discovery-browser-once"
          variant="outline"
          disabled={disabled}
          onClick={() => void handleDecision('deny')}
        >
          Use browser once
        </Button>
      </CardFooter>
    </Card>
  );
}

export function ApprovalCardsScreen({
  botId,
  conversationId,
  approvalId,
  discoveredIntegrations,
  initialSignInRequests,
  onNavigate,
}: ApprovalCardsScreenProps) {
  const api = useApiClient();
  const queryClient = useQueryClient();
  const online = useOnlineStatus();
  const { permissionsLoaded, hasPermission } = usePermissions();

  const canRead = hasPermission('approval', 'read');
  const canAnswer = hasPermission('approval', 'answer');
  const canReadSignIn = hasPermission('sign_in', 'read');
  const canSubmitMfa = hasPermission('signin', 'write');
  const canTakeOverSignIn =
    hasPermission('sign_in', 'write') && hasPermission('computer', 'read');
  const canDecideDiscovery = hasPermission('integration_policy', 'write');

  const [outcomesById, setOutcomesById] = useState<
    Record<string, { answer: ApprovalAnswer; queued: boolean }>
  >({});
  const [answeredQuestionsById, setAnsweredQuestionsById] = useState<
    Record<string, { questionId: string; kind: QuestionAnswerPayload['kind']; answer: string }>
  >({});
  const [batchSubmitting, setBatchSubmitting] = useState(false);
  const [batchResult, setBatchResult] = useState<string | null>(null);
  const [batchError, setBatchError] = useState<string | null>(null);
  const [questionNote, setQuestionNote] = useState<string | null>(null);

  const approvalsQuery = useQuery({
    queryKey: approvalCardsQueryKeys.conversation(botId, conversationId, approvalId),
    queryFn: ({ signal }) =>
      fetchConversationApprovals(api, { botId, conversationId, approvalId, signal }),
    enabled: permissionsLoaded && canRead,
    retry: false,
  });

  const signInQuery = useQuery({
    queryKey: approvalCardsQueryKeys.signInRequests(botId),
    queryFn: ({ signal }) => fetchBotSignInRequests(api, botId, signal),
    enabled:
      permissionsLoaded && canRead && canReadSignIn && initialSignInRequests === undefined,
    retry: false,
  });

  const approvals = approvalsQuery.data ?? [];
  const signInRequests = initialSignInRequests ?? signInQuery.data ?? [];

  const nonQuestionApprovals = useMemo(
    () => approvals.filter((item) => !isQuestionApproval(item)),
    [approvals],
  );
  const openApprovals = useMemo(
    () => approvals.filter((item) => (item.status ?? 'open') === 'open'),
    [approvals],
  );
  const routineBatchApprovals = useMemo(
    () =>
      nonQuestionApprovals.filter(
        (item) => (item.status ?? 'open') === 'open' && isRoutineBatchApproval(item),
      ),
    [nonQuestionApprovals],
  );
  const integrations = useMemo(() => {
    const fromApprovals = extractDiscoveredIntegrations(approvals);
    if (!discoveredIntegrations || discoveredIntegrations.length === 0) {
      return fromApprovals;
    }
    const seen = new Set(fromApprovals.map((i) => i.id));
    return [...fromApprovals, ...discoveredIntegrations.filter((i) => !seen.has(i.id))];
  }, [approvals, discoveredIntegrations]);
  const questions = useMemo(() => extractQuestionsFromApprovals(approvals), [approvals]);

  const handleAnswer = useCallback(
    async (cardId: string, answer: ApprovalAnswer) => {
      const res = await answerApprovalRequest(api, cardId, answer);
      if (res.response.status < 400) {
        setOutcomesById((prev) => ({
          ...prev,
          [cardId]: { answer, queued: res.queued },
        }));
        void queryClient.invalidateQueries({ queryKey: ['approvals-inbox'] });
      }
      return res;
    },
    [api, queryClient],
  );

  const handleBatchApprove = async () => {
    if (!canAnswer || batchSubmitting || routineBatchApprovals.length === 0) {
      return;
    }
    setBatchSubmitting(true);
    setBatchError(null);
    let approvedCount = 0;
    let queuedCount = 0;
    let firstError: string | null = null;
    for (const card of routineBatchApprovals) {
      const id = card.id ?? '';
      if (!id) continue;
      try {
        const res = await answerApprovalRequest(api, id, 'allow_once', 'Batched routine wave approval');
        if (res.response.status >= 400) {
          const errInfo = extractActionErrorFromResult(res);
          firstError = firstError ?? errInfo?.message ?? `Failed on ${id} (HTTP ${res.response.status}).`;
        } else {
          approvedCount += 1;
          if (res.queued) queuedCount += 1;
          setOutcomesById((prev) => ({
            ...prev,
            [id]: { answer: 'allow_once', queued: res.queued },
          }));
        }
      } catch (err: unknown) {
        firstError = firstError ?? extractActionErrorFromThrown(err).message;
      }
    }
    if (firstError) {
      setBatchError(firstError);
    }
    if (approvedCount > 0) {
      setBatchResult(
        queuedCount > 0
          ? `Queued ${approvedCount} routine approval(s) for bot reconnect.`
          : `Approved ${approvedCount} batched routine action(s).`,
      );
      void queryClient.invalidateQueries({ queryKey: ['approvals-inbox'] });
    }
    setBatchSubmitting(false);
  };

  const handleQuestionAnswer = async (
    targetApprovalId: string,
    payload: QuestionAnswerPayload,
  ) => {
    if (payload.kind === 'request_secret') {
      return {
        response: { status: 400 },
        error: {
          detail: 'Protected secrets must be entered in the HUGO desktop app.',
        },
      };
    }

    const res = await answerApprovalRequest(api, targetApprovalId, 'allow_once', payload.selected);
    if (res.response.status < 400) {
      setAnsweredQuestionsById((prev) => ({
        ...prev,
        [targetApprovalId]: {
          questionId: payload.id,
          kind: payload.kind,
          answer: 'allow_once',
        },
      }));
      setQuestionNote(`Answer recorded for question ${payload.id}.`);
      void queryClient.invalidateQueries({ queryKey: ['approvals-inbox'] });
    }
    return res;
  };

  const queryError = approvalsQuery.error;
  const isApiOffline = queryError instanceof ApiQueryError && queryError.offline;
  const hasAnyCards =
    approvals.length > 0 ||
    signInRequests.length > 0 ||
    integrations.length > 0 ||
    questions.length > 0;

  let lifecycle: ScreenLifecycleState = 'ready';
  if (!permissionsLoaded || approvalsQuery.isPending) {
    lifecycle = 'loading';
  } else if (!canRead) {
    lifecycle = 'error';
  } else if ((!online || isApiOffline) && !hasAnyCards) {
    lifecycle = 'offline';
  } else if (queryError && !hasAnyCards) {
    lifecycle = 'error';
  } else if (!hasAnyCards) {
    lifecycle = 'empty';
  }

  const errorMessage = !canRead
    ? 'You do not have permission to view approval cards.'
    : queryError instanceof Error
      ? queryError.message
      : 'Unable to load approval cards.';

  return (
    <section
      data-testid="screen-approval-cards"
      className="mx-auto w-full max-w-4xl space-y-4"
    >
      <header className="flex flex-wrap items-start justify-between gap-3">
        <div>
          <h1 className="m-0 text-xl font-semibold">Approval &amp; question cards</h1>
          <p className="mt-1 text-sm" style={{ color: 'var(--hugo-ink-secondary)' }}>
            Bot <EntityLabel id={botId} fallbackLabel="Bot" /> · Conversation{' '}
            <EntityLabel id={conversationId} fallbackLabel="Conversation" />
          </p>
        </div>
        <div className="flex flex-wrap items-center gap-2">
          <StatusPill
            tone={!online || isApiOffline ? 'warn' : openApprovals.length > 0 ? 'warn' : 'ok'}
            label={
              !online || isApiOffline
                ? 'Offline'
                : openApprovals.length > 0
                  ? `${openApprovals.length} open approval${openApprovals.length === 1 ? '' : 's'}`
                  : 'All caught up'
            }
          />
          {permissionsLoaded && !canAnswer && (
            <StatusPill
              data-testid="approval-readonly-pill"
              tone="idle"
              label="View-only (approval:answer required)"
            />
          )}
        </div>
      </header>

      {(!online || isApiOffline) && hasAnyCards && (
        <div
          data-testid="approval-cards-offline-banner"
          role="status"
          className="flex items-center justify-between gap-2 border px-3 py-2 text-xs"
          style={{
            backgroundColor: 'var(--hugo-status-warn-surface)',
            borderColor: 'var(--hugo-status-warn)',
            color: 'var(--hugo-status-warn)',
            borderRadius: 'var(--hugo-radius-md)',
          }}
        >
          <span>Bot or network offline — decisions will queue until reconnect.</span>
          <StatusPill tone="warn" label="Offline" />
        </div>
      )}

      <ScreenState
        state={lifecycle}
        emptyTitle="No pending approval or question cards"
        emptyDescription="This conversation has no open cards awaiting a decision."
        errorMessage={errorMessage}
        onRetry={canRead ? () => void approvalsQuery.refetch() : undefined}
        retryTestId="approval-cards-retry"
      >
        <div className="space-y-4">
          {routineBatchApprovals.length > 0 && (
            <Card data-testid="routine-batch-card">
              <CardHeader>
                <div>
                  <CardTitle>
                    Batched routine approvals · {extractRoutineBatchName(routineBatchApprovals)}
                  </CardTitle>
                  <CardDescription>
                    {routineBatchApprovals.length} action
                    {routineBatchApprovals.length === 1 ? '' : 's'} queued in this routine wave.
                    Every side effect is evaluated and audited individually before dispatch.
                  </CardDescription>
                </div>
                <StatusPill
                  tone={batchResult ? 'ok' : 'warn'}
                  label={
                    batchResult
                      ? 'Wave approved'
                      : `${routineBatchApprovals.length} pending in wave`
                  }
                />
              </CardHeader>
              <CardContent>
                <ul className="m-0 list-disc space-y-1 pl-5 text-sm">
                  {routineBatchApprovals.map((item) => (
                    <li key={item.id ?? item.summary}>
                      <span className="font-medium">{item.summary ?? 'Action'}</span>{' '}
                      <span className="font-mono text-xs" style={{ color: 'var(--hugo-ink-muted)' }}>
                        ({item.kind ?? 'change'})
                      </span>
                    </li>
                  ))}
                </ul>
                {batchResult && (
                  <div
                    data-testid="routine-batch-result"
                    role="status"
                    className="mt-3 border px-3 py-2 text-xs"
                    style={{
                      backgroundColor: 'var(--hugo-status-ok-surface)',
                      borderColor: 'var(--hugo-status-ok)',
                      color: 'var(--hugo-status-ok)',
                      borderRadius: 'var(--hugo-radius-sm)',
                    }}
                  >
                    {batchResult}
                  </div>
                )}
                {batchError && (
                  <div
                    data-testid="routine-batch-error"
                    role="alert"
                    className="mt-3 border px-3 py-2 text-xs"
                    style={{
                      backgroundColor: 'var(--hugo-status-error-surface)',
                      borderColor: 'var(--hugo-status-error)',
                      color: 'var(--hugo-status-error)',
                      borderRadius: 'var(--hugo-radius-sm)',
                    }}
                  >
                    {batchError}
                  </div>
                )}
              </CardContent>
              <CardFooter>
                <PermissionGate
                  require={{ obj: 'approval', act: 'answer' }}
                  mode="disable"
                >
                  <Button
                    data-testid="routine-batch-approve"
                    variant="primary"
                    disabled={!canAnswer || batchSubmitting || batchResult !== null}
                    onClick={() => void handleBatchApprove()}
                  >
                    {batchSubmitting
                      ? 'Approving wave…'
                      : `Approve routine bundle (${routineBatchApprovals.length})`}
                  </Button>
                </PermissionGate>
              </CardFooter>
            </Card>
          )}

          {nonQuestionApprovals.map((approval) => {
            const cardId = approval.id ?? '';
            const recordedOutcome = outcomesById[cardId];
            const alreadyAnswered =
              (approval.status ?? 'open') !== 'open' && recordedOutcome === undefined;
            return (
              <div key={cardId || approval.summary} className="space-y-2">
                {alreadyAnswered ? (
                  <Card data-testid="approval-card-answered" data-approval-id={cardId}>
                    <CardHeader>
                      <div>
                        <CardTitle>{approval.summary ?? 'Approval'}</CardTitle>
                        <CardDescription>
                          Answered: {approval.answer ?? approval.status}
                          {approval.answered_by ? ` · by ${approval.answered_by}` : ''}
                        </CardDescription>
                      </div>
                      <StatusPill
                        tone={approval.answer === 'deny' ? 'error' : 'ok'}
                        label={`Status: ${approval.status ?? 'answered'}`}
                      />
                    </CardHeader>
                  </Card>
                ) : (
                  <ApprovalCard
                    approval={toApprovalRequestedData(approval)}
                    canAnswer={canAnswer}
                    canAllowAlways={canAnswer}
                    onAnswer={(answer) => handleAnswer(cardId, answer)}
                  />
                )}
                {recordedOutcome && (
                  <div
                    data-testid="approval-outcome-banner"
                    role="status"
                    className="border px-3 py-2 text-xs"
                    style={{
                      backgroundColor:
                        recordedOutcome.answer === 'deny'
                          ? 'var(--hugo-status-error-surface)'
                          : 'var(--hugo-status-ok-surface)',
                      borderColor:
                        recordedOutcome.answer === 'deny'
                          ? 'var(--hugo-status-error)'
                          : 'var(--hugo-status-ok)',
                      color:
                        recordedOutcome.answer === 'deny'
                          ? 'var(--hugo-status-error)'
                          : 'var(--hugo-status-ok)',
                      borderRadius: 'var(--hugo-radius-sm)',
                    }}
                  >
                    {outcomeSummaryText(recordedOutcome.answer, recordedOutcome.queued)}
                  </div>
                )}
              </div>
            );
          })}

          {questions.map((item) => {
            const answeredRecord = answeredQuestionsById[item.approvalId];
            const isAnswered = item.status !== 'open' || answeredRecord !== undefined;

            if (isAnswered) {
              const displayAnswer = answeredRecord?.answer ?? item.answer ?? item.status;
              return (
                <Card
                  key={item.approvalId}
                  data-testid="question-card-answered"
                  data-approval-id={item.approvalId}
                  data-question-id={item.question.id}
                >
                  <CardHeader>
                    <div>
                      <CardTitle>
                        {item.question.kind === 'request_secret'
                          ? 'Protected secret required'
                          : item.question.prompt ?? 'Question answered'}
                      </CardTitle>
                      <CardDescription>
                        Answered: {displayAnswer}
                        {item.answeredBy ? ` · by ${item.answeredBy}` : ''}
                      </CardDescription>
                    </div>
                    <StatusPill tone="ok" label="Answered" />
                  </CardHeader>
                </Card>
              );
            }

            if (item.question.kind === 'request_secret') {
              return (
                <Card
                  key={item.approvalId}
                  data-testid="question-secret-readonly"
                  data-approval-id={item.approvalId}
                  data-question-id={item.question.id}
                >
                  <CardHeader>
                    <div>
                      <CardTitle>Protected secret required</CardTitle>
                      {item.question.prompt && (
                        <CardDescription>{item.question.prompt}</CardDescription>
                      )}
                    </div>
                    <StatusPill tone="warn" label="Desktop app required" />
                  </CardHeader>
                  <CardContent>
                    <p
                      className="m-0 text-xs"
                      style={{ color: 'var(--hugo-ink-secondary)' }}
                    >
                      Enter this secret in the HUGO desktop app. Secrets are written directly to
                      the bot-local keychain and are never sent over the web approval API.
                    </p>
                  </CardContent>
                </Card>
              );
            }

            return (
              <QuestionCard
                key={item.approvalId}
                question={item.question}
                canAnswer={canAnswer}
                onAnswer={(payload) => handleQuestionAnswer(item.approvalId, payload)}
              />
            );
          })}

          {questionNote && (
            <div data-testid="question-outcome-banner" role="status" className="text-xs">
              {questionNote}
            </div>
          )}

          {signInRequests.map((req) => (
            <MfaQuickEntryCard
              key={req.id ?? req.site}
              request={req}
              canSubmitMfa={canSubmitMfa}
              canTakeOver={canTakeOverSignIn}
              onNavigate={onNavigate}
            />
          ))}

          {integrations.map((integration) => (
            <DiscoveryConsentCard
              key={integration.id}
              integration={integration}
              botId={botId}
              canDecide={canDecideDiscovery}
            />
          ))}
        </div>
      </ScreenState>
    </section>
  );
}

export function ApprovalCardsRoute() {
  const params = useParams({ strict: false }) as {
    botId?: string;
    conversationId?: string;
  };
  const location = useRouterState({
    select: (s) => ({
      hash: s.location.hash ?? '',
      searchStr: s.location.searchStr ?? '',
    }),
  });
  const navigate = useNavigate();

  const botId = params.botId ?? 'atlas';
  const conversationId = params.conversationId ?? 'default';
  const approvalId = parseApprovalIdFromLocation(location.hash, location.searchStr);

  return (
    <ApprovalCardsScreen
      key={`${botId}:${conversationId}:${approvalId ?? ''}`}
      botId={botId}
      conversationId={conversationId}
      approvalId={approvalId}
      onNavigate={(to) => {
        void navigate({ to });
      }}
    />
  );
}
