import { useMemo, useState } from 'react';
import { useQuery, useQueryClient } from '@tanstack/react-query';
import { useNavigate } from '@tanstack/react-router';
import { useApiClient } from '../../app/api';
import { PermissionGate, useOnlineStatus, usePermissions } from '../../app/auth';
import {
  ApprovalCard,
  extractActionErrorFromResult,
  extractActionErrorFromThrown,
} from '../../components/chat';
import {
  Button,
  Card,
  CardContent,
  CardDescription,
  CardHeader,
  CardTitle,
  EntityLabel,
  ScreenState,
  StatusPill,
  type ScreenLifecycleState,
} from '../../components/ui';
import {
  InboxApiError,
  answerInboxApproval,
  approvalActionSignature,
  approvalsInboxQueryKeys,
  extractApprovalBotId,
  extractApprovalConversationId,
  extractApprovalTool,
  fetchApprovalsInbox,
  fetchInboxBots,
  toApprovalCardData,
  type ApprovalAnswer,
  type ApprovalRecord,
  type ApprovalStatusFilter,
} from './queries';

export interface ApprovalsInboxScreenProps {
  initialStatus?: ApprovalStatusFilter;
  onNavigate?: (to: string) => void;
}

export function ApprovalsInboxScreen({
  initialStatus = 'open',
  onNavigate,
}: ApprovalsInboxScreenProps) {
  const api = useApiClient();
  const queryClient = useQueryClient();
  const online = useOnlineStatus();
  const { permissionsLoaded, hasPermission } = usePermissions();

  const canRead = hasPermission('approval', 'read');
  const canAnswer = hasPermission('approval', 'answer');

  const [statusFilter, setStatusFilter] = useState<ApprovalStatusFilter>(initialStatus);
  const [selectedBotId, setSelectedBotId] = useState<string>('all');
  const [selectedApprovalId, setSelectedApprovalId] = useState<string | null>(null);
  const [answeredIds, setAnsweredIds] = useState<Record<string, { answer: ApprovalAnswer; queued: boolean }>>({});
  const [bulkPending, setBulkPending] = useState(false);
  const [bulkMessage, setBulkMessage] = useState<string | null>(null);
  const [bulkError, setBulkError] = useState<string | null>(null);

  const approvalsQuery = useQuery({
    queryKey: approvalsInboxQueryKeys.list(statusFilter),
    queryFn: ({ signal }) => fetchApprovalsInbox(api, statusFilter, signal),
    enabled: permissionsLoaded && canRead,
    retry: false,
  });

  const botsQuery = useQuery({
    queryKey: approvalsInboxQueryKeys.bots,
    queryFn: ({ signal }) => fetchInboxBots(api, signal),
    enabled: permissionsLoaded && canRead,
    retry: false,
  });

  const approvals = approvalsQuery.data ?? [];
  const bots = botsQuery.data ?? [];

  const botNameById = useMemo(() => {
    const map = new Map<string, string>();
    for (const bot of bots) {
      if (bot.id) {
        map.set(bot.id, bot.name ?? bot.id);
      }
    }
    return map;
  }, [bots]);

  const botOptions = useMemo(() => {
    const seen = new Map<string, string>();
    for (const bot of bots) {
      if (bot.id) {
        seen.set(bot.id, bot.name ?? bot.id);
      }
    }
    for (const item of approvals) {
      const id = extractApprovalBotId(item);
      if (id !== 'unassigned' && !seen.has(id)) {
        seen.set(id, botNameById.get(id) ?? id);
      }
    }
    return Array.from(seen.entries()).map(([id, name]) => ({ id, name }));
  }, [approvals, bots, botNameById]);

  const filteredApprovals = useMemo(() => {
    return approvals.filter((item) => {
      if (selectedBotId === 'all') return true;
      return extractApprovalBotId(item) === selectedBotId;
    });
  }, [approvals, selectedBotId]);

  const openFilteredApprovals = useMemo(
    () =>
      filteredApprovals.filter((item) => {
        const id = item.id ?? '';
        return (item.status ?? 'open') === 'open' && !(id in answeredIds);
      }),
    [filteredApprovals, answeredIds],
  );

  const selectedApproval: ApprovalRecord | null = useMemo(() => {
    if (!selectedApprovalId) return null;
    return filteredApprovals.find((item) => item.id === selectedApprovalId) ?? null;
  }, [filteredApprovals, selectedApprovalId]);

  // Identify the target identical-action group for bulk allow:
  // 1) If the currently selected open approval has identical siblings, use its signature.
  // 2) Otherwise prefer the largest group with >= 2 identical open actions.
  // 3) Otherwise use the selected open approval (or first open approval) signature.
  const bulkTargetApprovals = useMemo(() => {
    if (openFilteredApprovals.length === 0) return [];
    const groups = new Map<string, ApprovalRecord[]>();
    for (const item of openFilteredApprovals) {
      const sig = approvalActionSignature(item);
      const list = groups.get(sig) ?? [];
      list.push(item);
      groups.set(sig, list);
    }

    if (selectedApproval && (selectedApproval.status ?? 'open') === 'open') {
      const sig = approvalActionSignature(selectedApproval);
      const group = groups.get(sig);
      if (group && group.length > 0) {
        return group;
      }
    }

    let bestMulti: ApprovalRecord[] = [];
    for (const list of groups.values()) {
      if (list.length >= 2 && list.length > bestMulti.length) {
        bestMulti = list;
      }
    }
    if (bestMulti.length >= 2) {
      return bestMulti;
    }

    const first = openFilteredApprovals[0];
    return first ? (groups.get(approvalActionSignature(first)) ?? [first]) : [];
  }, [openFilteredApprovals, selectedApproval]);

  const handleAnswerOne = async (approvalId: string, answer: ApprovalAnswer) => {
    const res = await answerInboxApproval(api, approvalId, answer);
    if (res.response.status < 400) {
      setAnsweredIds((prev) => ({
        ...prev,
        [approvalId]: { answer, queued: res.queued },
      }));
      void queryClient.invalidateQueries({ queryKey: approvalsInboxQueryKeys.all });
    }
    return res;
  };

  const handleBulkAllow = async () => {
    if (!canAnswer || bulkPending || bulkTargetApprovals.length === 0) {
      return;
    }
    setBulkPending(true);
    setBulkError(null);
    setBulkMessage(null);

    let succeeded = 0;
    let queuedCount = 0;
    let firstError: string | null = null;

    for (const item of bulkTargetApprovals) {
      const id = item.id ?? '';
      if (!id) continue;
      try {
        const res = await answerInboxApproval(api, id, 'allow_once', 'Bulk allowed identical actions');
        if (res.response.status >= 400) {
          const errInfo = extractActionErrorFromResult(res);
          firstError = firstError ?? errInfo?.message ?? `Bulk allow failed (HTTP ${res.response.status}).`;
        } else {
          succeeded += 1;
          if (res.queued) queuedCount += 1;
          setAnsweredIds((prev) => ({
            ...prev,
            [id]: { answer: 'allow_once', queued: res.queued },
          }));
        }
      } catch (err: unknown) {
        firstError = firstError ?? extractActionErrorFromThrown(err).message;
      }
    }

    if (firstError) {
      setBulkError(firstError);
    }
    if (succeeded > 0) {
      setBulkMessage(
        queuedCount > 0
          ? `Queued ${succeeded} identical approval${succeeded === 1 ? '' : 's'} for reconnect.`
          : `Allowed ${succeeded} identical action${succeeded === 1 ? '' : 's'}.`,
      );
      void queryClient.invalidateQueries({ queryKey: approvalsInboxQueryKeys.all });
    }
    setBulkPending(false);
  };

  const queryError = approvalsQuery.error;
  const isApiOffline = queryError instanceof InboxApiError && queryError.offline;

  let lifecycle: ScreenLifecycleState = 'ready';
  if (!permissionsLoaded || approvalsQuery.isPending) {
    lifecycle = 'loading';
  } else if (!canRead) {
    lifecycle = 'error';
  } else if ((!online || isApiOffline) && approvals.length === 0) {
    lifecycle = 'offline';
  } else if (queryError && approvals.length === 0) {
    lifecycle = 'error';
  } else if (filteredApprovals.length === 0) {
    lifecycle = 'empty';
  }

  const errorMessage = !canRead
    ? 'You do not have permission to view the approvals inbox.'
    : queryError instanceof Error
      ? queryError.message
      : 'Unable to load approvals inbox.';

  return (
    <section data-testid="screen-approvals" className="mx-auto w-full max-w-5xl space-y-4">
      <div data-testid="screen-approvals-inbox" className="space-y-4">
        <header className="flex flex-wrap items-start justify-between gap-3">
          <div>
            <h1 className="m-0 text-xl font-semibold">Approvals inbox</h1>
            <p className="mt-1 text-sm" style={{ color: 'var(--hugo-ink-secondary)' }}>
              Review and answer open approvals across all bots in one place.
            </p>
          </div>
          <div className="flex flex-wrap items-center gap-2">
            <StatusPill
              tone={!online || isApiOffline ? 'warn' : openFilteredApprovals.length > 0 ? 'warn' : 'ok'}
              label={
                !online || isApiOffline
                  ? 'Offline'
                  : `${openFilteredApprovals.length} open approval${openFilteredApprovals.length === 1 ? '' : 's'}`
              }
            />
            {permissionsLoaded && !canAnswer && (
              <StatusPill
                data-testid="inbox-readonly-pill"
                tone="idle"
                label="View-only (approval:answer required)"
              />
            )}
          </div>
        </header>

        {(!online || isApiOffline) && approvals.length > 0 && (
          <div
            data-testid="inbox-offline-banner"
            role="status"
            className="flex items-center justify-between gap-2 border px-3 py-2 text-xs"
            style={{
              backgroundColor: 'var(--hugo-status-warn-surface)',
              borderColor: 'var(--hugo-status-warn)',
              color: 'var(--hugo-status-warn)',
              borderRadius: 'var(--hugo-radius-md)',
            }}
          >
            <span>Offline — showing cached approvals. Decisions will queue on reconnect.</span>
            <StatusPill tone="warn" label="Offline" />
          </div>
        )}

        <div
          className="flex flex-wrap items-center justify-between gap-3 border p-3"
          style={{
            backgroundColor: 'var(--hugo-surface-panel)',
            borderColor: 'var(--hugo-fill-border)',
            borderRadius: 'var(--hugo-radius-md)',
          }}
        >
          <div className="flex flex-wrap items-center gap-3">
            <label className="flex items-center gap-2 text-xs font-medium">
              <span>Bot</span>
              <select
                data-testid="inbox-filter-bot"
                aria-label="Filter approvals by bot"
                value={selectedBotId}
                onChange={(e) => {
                  setSelectedBotId(e.target.value);
                  setSelectedApprovalId(null);
                }}
                className="hugo-focus-ring border px-3.5 py-1.5 text-sm"
                style={{
                  backgroundColor: 'var(--hugo-fill-control)',
                  borderColor: 'var(--hugo-fill-border-strong)',
                  color: 'var(--hugo-ink-primary)',
                  borderRadius: 'var(--hugo-radius-sm)',
                }}
              >
                <option value="all">All bots</option>
                {botOptions.map((bot) => (
                  <option key={bot.id} value={bot.id}>
                    {bot.name}
                  </option>
                ))}
              </select>
            </label>

            <label className="flex items-center gap-2 text-xs font-medium">
              <span>Status</span>
              <select
                data-testid="inbox-filter-status"
                aria-label="Filter approvals by status"
                value={statusFilter}
                onChange={(e) => {
                  const val = e.target.value;
                  if (val === 'open' || val === 'answered' || val === 'all') {
                    setStatusFilter(val);
                    setSelectedApprovalId(null);
                  }
                }}
                className="hugo-focus-ring border px-3.5 py-1.5 text-sm"
                style={{
                  backgroundColor: 'var(--hugo-fill-control)',
                  borderColor: 'var(--hugo-fill-border-strong)',
                  color: 'var(--hugo-ink-primary)',
                  borderRadius: 'var(--hugo-radius-sm)',
                }}
              >
                <option value="open">Open</option>
                <option value="answered">Answered</option>
                <option value="all">All</option>
              </select>
            </label>
          </div>

          <PermissionGate require={{ obj: 'approval', act: 'answer' }} mode="disable">
            <Button
              data-testid="inbox-bulk-allow"
              variant="primary"
              size="sm"
              disabled={!canAnswer || bulkPending || bulkTargetApprovals.length === 0}
              onClick={() => void handleBulkAllow()}
            >
              {bulkPending
                ? 'Allowing…'
                : bulkTargetApprovals.length > 0
                  ? `Bulk allow identical (${bulkTargetApprovals.length})`
                  : 'Bulk allow identical'}
            </Button>
          </PermissionGate>
        </div>

        {bulkMessage && (
          <div
            data-testid="inbox-bulk-result"
            role="status"
            className="border px-3 py-2 text-xs"
            style={{
              backgroundColor: 'var(--hugo-status-ok-surface)',
              borderColor: 'var(--hugo-status-ok)',
              color: 'var(--hugo-status-ok)',
              borderRadius: 'var(--hugo-radius-sm)',
            }}
          >
            {bulkMessage}
          </div>
        )}

        {bulkError && (
          <div
            data-testid="inbox-bulk-error"
            role="alert"
            className="border px-3 py-2 text-xs"
            style={{
              backgroundColor: 'var(--hugo-status-error-surface)',
              borderColor: 'var(--hugo-status-error)',
              color: 'var(--hugo-status-error)',
              borderRadius: 'var(--hugo-radius-sm)',
            }}
          >
            {bulkError}
          </div>
        )}

        <ScreenState
          state={lifecycle}
          emptyTitle="No approvals match this filter"
          emptyDescription="When bots request confirmation for side effects, they appear here."
          errorMessage={errorMessage}
          onRetry={canRead ? () => void approvalsQuery.refetch() : undefined}
          retryTestId="inbox-retry"
        >
          <div className="grid grid-cols-1 gap-4 lg:grid-cols-5">
            <ul
              data-testid="inbox-list"
              className="m-0 list-none space-y-2 p-0 lg:col-span-2"
            >
              {filteredApprovals.map((approval) => {
                const id = approval.id ?? '';
                const botId = extractApprovalBotId(approval);
                const localOutcome = answeredIds[id];
                const effectiveStatus = localOutcome
                  ? localOutcome.queued
                    ? 'queued'
                    : localOutcome.answer
                  : (approval.status ?? 'open');
                const isSelected = selectedApprovalId === id;

                return (
                  <li key={id || approval.summary}>
                    <button
                      type="button"
                      data-testid="inbox-row"
                      data-approval-id={id}
                      data-bot-id={botId}
                      aria-pressed={isSelected}
                      onClick={() => setSelectedApprovalId(id)}
                      className="hugo-focus-ring hugo-transition flex w-full cursor-pointer flex-col gap-1.5 border p-3 text-left"
                      style={{
                        backgroundColor: isSelected
                          ? 'var(--hugo-fill-control)'
                          : 'var(--hugo-surface-card)',
                        borderColor: isSelected
                          ? 'var(--hugo-identity-teal)'
                          : 'var(--hugo-fill-border)',
                        borderRadius: 'var(--hugo-radius-md)',
                        color: 'var(--hugo-ink-primary)',
                      }}
                    >
                      <div className="flex items-start justify-between gap-2">
                        <span className="text-sm font-medium">
                          {approval.summary ?? 'Action requires approval'}
                        </span>
                        <StatusPill
                          tone={
                            effectiveStatus === 'open'
                              ? 'warn'
                              : effectiveStatus === 'deny'
                                ? 'error'
                                : 'ok'
                          }
                          label={effectiveStatus === 'open' ? 'Open' : effectiveStatus}
                        />
                      </div>
                      <div className="flex flex-wrap items-center gap-2 text-xs">
                        <span style={{ color: 'var(--hugo-ink-secondary)' }}>
                          Bot:{' '}
                          <EntityLabel
                            id={botId}
                            displayName={
                              botNameById.get(botId) ??
                              (botId === 'unassigned' ? 'Unassigned' : undefined)
                            }
                            nested
                          />
                        </span>
                        <StatusPill tone="info" label={`Kind: ${approval.kind ?? 'change'}`} />
                        <span
                          className="font-mono"
                          style={{ color: 'var(--hugo-ink-muted)' }}
                        >
                          {extractApprovalTool(approval)}
                        </span>
                      </div>
                    </button>
                  </li>
                );
              })}
            </ul>

            <div className="lg:col-span-3" data-testid="inbox-detail">
              {selectedApproval ? (
                <div className="space-y-3">
                  {(selectedApproval.status ?? 'open') === 'open' &&
                  !(selectedApproval.id && selectedApproval.id in answeredIds) ? (
                    <ApprovalCard
                      key={selectedApproval.id}
                      approval={toApprovalCardData(selectedApproval)}
                      canAnswer={canAnswer}
                      canAllowAlways={canAnswer}
                      onAnswer={(answer) => handleAnswerOne(selectedApproval.id ?? '', answer)}
                    />
                  ) : (
                    <Card data-testid="inbox-detail-answered">
                      <CardHeader>
                        <div>
                          <CardTitle>{selectedApproval.summary ?? 'Approval'}</CardTitle>
                          <CardDescription>
                            Status:{' '}
                            {selectedApproval.id && answeredIds[selectedApproval.id]
                              ? answeredIds[selectedApproval.id].queued
                                ? 'Queued for reconnect'
                                : answeredIds[selectedApproval.id].answer
                              : (selectedApproval.answer ?? selectedApproval.status)}
                          </CardDescription>
                        </div>
                        <StatusPill
                          tone={selectedApproval.answer === 'deny' ? 'error' : 'ok'}
                          label={selectedApproval.status ?? 'Answered'}
                        />
                      </CardHeader>
                    </Card>
                  )}

                  {extractApprovalConversationId(selectedApproval) && onNavigate && (
                    <Button
                      data-testid="inbox-open-conversation"
                      variant="ghost"
                      size="sm"
                      onClick={() => {
                        const botId = extractApprovalBotId(selectedApproval);
                        const convId = extractApprovalConversationId(selectedApproval);
                        const cardId = selectedApproval.id;
                        if (convId) {
                          onNavigate(
                            `/bots/${encodeURIComponent(botId)}/c/${encodeURIComponent(convId)}#card=${encodeURIComponent(cardId ?? '')}`,
                          );
                        }
                      }}
                    >
                      Open in conversation
                    </Button>
                  )}
                </div>
              ) : (
                <Card data-testid="inbox-detail-placeholder">
                  <CardContent>
                    <p className="m-0 text-sm" style={{ color: 'var(--hugo-ink-secondary)' }}>
                      Select an approval row to inspect details and answer it.
                    </p>
                  </CardContent>
                </Card>
              )}
            </div>
          </div>
        </ScreenState>
      </div>
    </section>
  );
}

export function ApprovalsInboxRoute() {
  const navigate = useNavigate();
  return (
    <ApprovalsInboxScreen
      onNavigate={(to) => {
        void navigate({ to });
      }}
    />
  );
}
