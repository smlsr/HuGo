import { useEffect, useMemo, useState } from 'react';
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
import { useBot } from '../../lib/useBot';

type DirectMessage = components['schemas']['DirectMessage'];
type DirectMessageEntry = components['schemas']['DirectMessageEntry'];
type DirectMessageIntent = components['schemas']['DirectMessageIntent'];
type PeerDelivery = components['schemas']['PeerDelivery'];
type BotPeerPolicy = components['schemas']['BotPeerPolicy'];
type PeerInboundMode = components['schemas']['PeerInboundMode'];
type PeerRequest = components['schemas']['PeerRequest'];
type PeerRequestDecision = components['schemas']['PeerRequestDecision'];
type PeerGrant = components['schemas']['PeerGrant'];

export function peerModeLabel(mode: PeerInboundMode): string {
  switch (mode) {
    case 'allow_all':
      return 'Allow all';
    case 'approve_requests':
      return 'Approve requests';
    case 'deny_all':
      return 'Deny all';
    default: {
      const _exhaustive: never = mode;
      return _exhaustive;
    }
  }
}

export function peerDeliveryLabel(delivery?: PeerDelivery): string {
  switch (delivery) {
    case 'delivered':
    case undefined:
      return 'Delivered';
    case 'pending_approval':
    case 'held':
      return 'Waiting for approval';
    case 'refused':
      return 'Refused';
    default: {
      const _exhaustive: never = delivery;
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

export interface AgentDmsScreenProps {
  botId: string;
  initialDmId?: string;
  initialFocus?: 'dms' | 'peer';
}

export function AgentDmsScreen({
  botId,
  initialDmId,
  initialFocus = 'dms',
}: AgentDmsScreenProps) {
  const api = useApiClient();
  const queryClient = useQueryClient();
  const online = useOnlineStatus();
  const { permissionsLoaded, hasPermission } = usePermissions();

  const canReadDm = hasPermission('dm', 'read');
  const canWriteDm = hasPermission('dm', 'write');
  const canReadBot = hasPermission('bot', 'read');
  const canWriteBot = hasPermission('bot', 'write');
  const canAdminBot = hasPermission('bot', 'admin');
  const canManagePeerPolicy = canAdminBot || canWriteBot;
  const canDecidePeerRequest = hasPermission('approval', 'answer');

  const botQuery = useBot(botId);
  const botAddress =
    botQuery.data?.address ??
    (botQuery.data?.handle ? `@${botQuery.data.handle}` : '');

  const [activeTab, setActiveTab] = useState<'dms' | 'peer'>(initialFocus);
  const [selectedDmId, setSelectedDmId] = useState<string | null>(initialDmId ?? null);

  const [newDmOpen, setNewDmOpen] = useState<boolean>(false);
  const [fromAddress, setFromAddress] = useState<string>('');
  const [toAddress, setToAddress] = useState<string>('');
  const [newDmIntent, setNewDmIntent] = useState<DirectMessageIntent>('question');
  const [newDmText, setNewDmText] = useState<string>('');

  const [replyText, setReplyText] = useState<string>('');
  const [closeDialogOpen, setCloseDialogOpen] = useState<boolean>(false);
  const [revokeGrantTarget, setRevokeGrantTarget] = useState<PeerGrant | null>(null);
  const [maxInboundInput, setMaxInboundInput] = useState<string>('');
  const [deliveryStatus, setDeliveryStatus] = useState<string | null>(null);
  const [errorBanner, setErrorBanner] = useState<string | null>(null);

  useEffect(() => {
    if (botAddress) {
      setFromAddress((prev) => (prev ? prev : botAddress));
    }
  }, [botAddress]);

  const dmsQuery = useQuery<DirectMessage[]>({
    queryKey: ['bot-dms', botId],
    enabled: permissionsLoaded && canReadDm,
    queryFn: async ({ signal }) => {
      const { data, error, response } = await api.GET('/api/v1/bots/{botId}/dms', {
        params: { path: { botId } },
        signal,
      });
      if (!response.ok || !data) {
        throw new Error(problemMessage(error, `Failed to load direct messages (HTTP ${response.status}).`));
      }
      return data.items;
    },
  });

  const dms = dmsQuery.data ?? [];
  const activeDm: DirectMessage | undefined = useMemo(() => {
    if (selectedDmId) {
      return dms.find((d) => d.id === selectedDmId) ?? dms[0];
    }
    return dms[0];
  }, [dms, selectedDmId]);

  const dmMessagesQuery = useQuery<DirectMessageEntry[]>({
    queryKey: ['dm-messages', activeDm?.id],
    enabled: permissionsLoaded && canReadDm && Boolean(activeDm?.id),
    queryFn: async ({ signal }) => {
      const { data, error, response } = await api.GET('/api/v1/dms/{dmId}/messages', {
        params: { path: { dmId: activeDm!.id } },
        signal,
      });
      if (!response.ok || !data) {
        throw new Error(problemMessage(error, `Failed to load DM messages (HTTP ${response.status}).`));
      }
      return data.items;
    },
  });

  const policyQuery = useQuery<BotPeerPolicy>({
    queryKey: ['bot-peer-policy', botId],
    enabled: permissionsLoaded && (canReadDm || canReadBot),
    queryFn: async ({ signal }) => {
      const { data, error, response } = await api.GET('/api/v1/bots/{botId}/peer-policy', {
        params: { path: { botId } },
        signal,
      });
      if (!response.ok || !data) {
        throw new Error(problemMessage(error, `Failed to load peer policy (HTTP ${response.status}).`));
      }
      return data;
    },
  });

  const peerRequestsQuery = useQuery<PeerRequest[]>({
    queryKey: ['bot-peer-requests', botId],
    enabled: permissionsLoaded && (canReadDm || canReadBot),
    queryFn: async ({ signal }) => {
      const { data, error, response } = await api.GET('/api/v1/bots/{botId}/peer-requests', {
        params: { path: { botId }, query: { status: 'pending' } },
        signal,
      });
      if (!response.ok || !data) {
        throw new Error(problemMessage(error, `Failed to load peer requests (HTTP ${response.status}).`));
      }
      return data.items;
    },
  });

  const openDmMutation = useMutation({
    mutationFn: async () => {
      setErrorBanner(null);
      setDeliveryStatus(null);
      const sender = (fromAddress.trim() || botAddress).trim();
      if (!sender) {
        throw new Error('Bot address has not resolved yet.');
      }
      const target = toAddress.trim();
      const { response: resolveResp } = await api.GET('/api/v1/addresses/resolve', {
        params: { query: { address: target } },
      });
      if (!resolveResp.ok) {
        throw new Error(`Could not resolve address "${target}".`);
      }

      const { data, error, response } = await api.POST('/api/v1/dms', {
        params: { header: { 'Idempotency-Key': createIdempotencyKey('dm-open') } },
        body: {
          from_address: sender,
          to_address: target,
          intent: newDmIntent,
          text: newDmText.trim(),
        },
      });
      if (!response.ok || !data) {
        throw new Error(problemMessage(error, `Failed to open DM (HTTP ${response.status}).`));
      }
      return data;
    },
    onSuccess: async (res) => {
      setSelectedDmId(res.dm.id);
      setNewDmOpen(false);
      setNewDmText('');
      setToAddress('');
      setDeliveryStatus(peerDeliveryLabel(res.delivery));
      await Promise.all([
        queryClient.invalidateQueries({ queryKey: ['bot-dms', botId] }),
        queryClient.invalidateQueries({ queryKey: ['dm-messages', res.dm.id] }),
        queryClient.invalidateQueries({ queryKey: ['bot-peer-requests', botId] }),
      ]);
    },
    onError: (err) => setErrorBanner(err instanceof Error ? err.message : 'Unable to send DM.'),
  });

  const sendMessageMutation = useMutation({
    mutationFn: async () => {
      if (!activeDm) throw new Error('Select a DM first.');
      setErrorBanner(null);
      const { data, error, response } = await api.POST('/api/v1/dms/{dmId}/messages', {
        params: {
          path: { dmId: activeDm.id },
          header: { 'Idempotency-Key': createIdempotencyKey('dm-send') },
        },
        body: {
          intent: 'result',
          text: replyText.trim(),
        },
      });
      if (!response.ok || !data) {
        throw new Error(problemMessage(error, `Failed to send DM message (HTTP ${response.status}).`));
      }
      return data;
    },
    onSuccess: async (msg) => {
      setReplyText('');
      setDeliveryStatus(peerDeliveryLabel(msg.delivery));
      await Promise.all([
        queryClient.invalidateQueries({ queryKey: ['dm-messages', activeDm?.id] }),
        queryClient.invalidateQueries({ queryKey: ['bot-dms', botId] }),
      ]);
    },
    onError: (err) => setErrorBanner(err instanceof Error ? err.message : 'Unable to send message.'),
  });

  const closeDmMutation = useMutation({
    mutationFn: async () => {
      if (!activeDm) throw new Error('Select a DM first.');
      setErrorBanner(null);
      const { data, error, response } = await api.POST('/api/v1/dms/{dmId}/close', {
        params: {
          path: { dmId: activeDm.id },
          header: { 'Idempotency-Key': createIdempotencyKey('dm-close') },
        },
        body: { reason: 'Closed by user' },
      });
      if (!response.ok || !data) {
        throw new Error(problemMessage(error, `Failed to close DM (HTTP ${response.status}).`));
      }
      return data;
    },
    onSuccess: async () => {
      setCloseDialogOpen(false);
      setDeliveryStatus('Closed direct message.');
      await queryClient.invalidateQueries({ queryKey: ['bot-dms', botId] });
    },
    onError: (err) => setErrorBanner(err instanceof Error ? err.message : 'Unable to close DM.'),
  });

  const updatePolicyMutation = useMutation({
    mutationFn: async (next: { inbound_mode: PeerInboundMode; max_inbound_per_hour?: number }) => {
      setErrorBanner(null);
      const { data, error, response } = await api.PUT('/api/v1/bots/{botId}/peer-policy', {
        params: {
          path: { botId },
          header: { 'Idempotency-Key': createIdempotencyKey('peer-policy') },
        },
        body: {
          inbound_mode: next.inbound_mode,
          max_inbound_per_hour: next.max_inbound_per_hour,
          expected_version: policyQuery.data?.version,
        },
      });
      if (!response.ok || !data) {
        throw new Error(problemMessage(error, `Failed to update peer policy (HTTP ${response.status}).`));
      }
      return data;
    },
    onSuccess: async (updated) => {
      queryClient.setQueryData(['bot-peer-policy', botId], updated);
      setDeliveryStatus(`Peer inbound mode set to ${peerModeLabel(updated.inbound_mode)}.`);
      await queryClient.invalidateQueries({ queryKey: ['bot-peer-policy', botId] });
    },
    onError: (err) => setErrorBanner(err instanceof Error ? err.message : 'Policy update failed.'),
  });

  const revokeGrantMutation = useMutation({
    mutationFn: async (grant: PeerGrant) => {
      setErrorBanner(null);
      const { error, response } = await api.DELETE('/api/v1/bots/{botId}/peer-grants/{grantId}', {
        params: {
          path: { botId, grantId: grant.id },
          header: { 'Idempotency-Key': createIdempotencyKey('peer-grant-revoke') },
        },
      });
      if (!response.ok) {
        throw new Error(problemMessage(error, `Failed to revoke grant (HTTP ${response.status}).`));
      }
    },
    onSuccess: async () => {
      setRevokeGrantTarget(null);
      setDeliveryStatus('Revoked standing peer grant.');
      await queryClient.invalidateQueries({ queryKey: ['bot-peer-policy', botId] });
    },
    onError: (err) => setErrorBanner(err instanceof Error ? err.message : 'Revoke failed.'),
  });

  const decideRequestMutation = useMutation({
    mutationFn: async ({
      requestId,
      decision,
    }: {
      requestId: string;
      decision: PeerRequestDecision;
    }) => {
      setErrorBanner(null);
      const { data, error, response } = await api.POST('/api/v1/peer-requests/{requestId}/decision', {
        params: {
          path: { requestId },
          header: { 'Idempotency-Key': createIdempotencyKey('peer-decision') },
        },
        body: { decision },
      });
      if (!response.ok || !data) {
        throw new Error(problemMessage(error, `Failed to decide peer request (HTTP ${response.status}).`));
      }
      return data;
    },
    onSuccess: async (decided) => {
      setDeliveryStatus(`Peer request decided: ${decided.decision ?? decided.status}.`);
      if (decided.dm_id) {
        setSelectedDmId(decided.dm_id);
      }
      await Promise.all([
        queryClient.invalidateQueries({ queryKey: ['bot-peer-requests', botId] }),
        queryClient.invalidateQueries({ queryKey: ['bot-peer-policy', botId] }),
        queryClient.invalidateQueries({ queryKey: ['bot-dms', botId] }),
        queryClient.invalidateQueries({ queryKey: ['dm-messages'] }),
      ]);
    },
    onError: (err) => setErrorBanner(err instanceof Error ? err.message : 'Decision failed.'),
  });

  if (!permissionsLoaded) {
    return (
      <section data-testid="screen-agent-dms" className="space-y-4">
        <ScreenState state="loading" />
      </section>
    );
  }

  if (!canReadDm && !canReadBot) {
    return (
      <section data-testid="screen-agent-dms" className="space-y-4">
        <div data-testid="shell-forbidden">
          <ScreenState state="error" errorMessage="You do not have permission to view Agent DMs." />
        </div>
      </section>
    );
  }

  let lifecycle: ScreenLifecycleState = 'ready';
  if (!online && dms.length === 0 && !policyQuery.data) {
    lifecycle = 'offline';
  } else if (canReadDm && dmsQuery.isPending && policyQuery.isPending) {
    lifecycle = 'loading';
  }

  const messages = dmMessagesQuery.data ?? [];
  const policy = policyQuery.data;
  const pendingRequests = (peerRequestsQuery.data ?? []).filter((r) => r.status === 'pending');
  const displayBotLabel = botAddress || botQuery.data?.name || 'Bot';

  return (
    <section data-testid="screen-agent-dms" className="space-y-4">
      <header className="flex flex-wrap items-start justify-between gap-3">
        <div>
          <h1 className="m-0 text-xl font-semibold">Agent DMs &amp; Peer Policy</h1>
          <p className="mt-1 text-sm" style={{ color: 'var(--hugo-ink-secondary)' }}>
            Bot <code className="font-mono">{displayBotLabel}</code> — peer threads, inbound approval policy, standing grants, and pending requests.
          </p>
        </div>
        <div className="flex flex-wrap items-center gap-2">
          <StatusPill tone={online ? 'ok' : 'warn'} label={online ? 'Ready' : 'Offline'} />
          {policy && (
            <StatusPill
              data-testid="peer-mode-pill"
              tone="info"
              label={peerModeLabel(policy.inbound_mode)}
            />
          )}
          <Button
            variant={activeTab === 'dms' ? 'primary' : 'outline'}
            size="sm"
            onClick={() => setActiveTab('dms')}
          >
            Direct Messages ({dms.length})
          </Button>
          <Button
            variant={activeTab === 'peer' ? 'primary' : 'outline'}
            size="sm"
            onClick={() => setActiveTab('peer')}
          >
            Peer Policy &amp; Requests ({pendingRequests.length})
          </Button>
          {canWriteDm && (
            <Button
              data-testid="dm-new"
              variant="primary"
              size="sm"
              disabled={!botAddress}
              onClick={() => setNewDmOpen((prev) => !prev)}
            >
              New DM
            </Button>
          )}
        </div>
      </header>

      {deliveryStatus && (
        <div
          role="status"
          data-testid="dm-delivery-status"
          className="border px-3 py-2 text-sm"
          style={{
            borderColor: 'var(--hugo-status-info)',
            backgroundColor: 'var(--hugo-status-info-surface)',
            borderRadius: 'var(--hugo-radius-md)',
          }}
        >
          {deliveryStatus}
        </div>
      )}

      {errorBanner && (
        <div
          role="alert"
          data-testid="dm-error-banner"
          className="border px-3 py-2 text-sm"
          style={{
            borderColor: 'var(--hugo-status-error)',
            backgroundColor: 'var(--hugo-status-error-surface)',
            color: 'var(--hugo-status-error)',
            borderRadius: 'var(--hugo-radius-md)',
          }}
        >
          {errorBanner}
        </div>
      )}

      {canWriteDm && newDmOpen && (
        <Card data-testid="dm-new-form">
          <CardHeader>
            <CardTitle>Open Agent Direct Message</CardTitle>
          </CardHeader>
          <CardContent className="space-y-3">
            <div className="grid grid-cols-1 gap-2 sm:grid-cols-3">
              <Input
                aria-label="From address"
                placeholder="@handle"
                value={fromAddress}
                onChange={(e) => setFromAddress(e.target.value)}
              />
              <Input
                aria-label="To address"
                placeholder="@peer-handle"
                value={toAddress}
                onChange={(e) => setToAddress(e.target.value)}
              />
              <select
                aria-label="DM intent"
                value={newDmIntent}
                onChange={(e) => setNewDmIntent(e.target.value as DirectMessageIntent)}
                className="border px-2 py-1 text-xs"
              >
                <option value="question">Question</option>
                <option value="request">Request</option>
                <option value="status">Status</option>
                <option value="result">Result</option>
                <option value="fyi">FYI</option>
              </select>
            </div>
            <textarea
              aria-label="DM message text"
              rows={3}
              placeholder="Message text..."
              value={newDmText}
              onChange={(e) => setNewDmText(e.target.value)}
              className="w-full border p-2 text-sm"
            />
            <div className="flex gap-2">
              <Button
                data-testid="dm-new-submit"
                variant="primary"
                size="sm"
                disabled={
                  !(fromAddress.trim() || botAddress) ||
                  !toAddress.trim() ||
                  !newDmText.trim() ||
                  openDmMutation.isPending
                }
                onClick={() => openDmMutation.mutate()}
              >
                Send DM
              </Button>
              <Button variant="ghost" size="sm" onClick={() => setNewDmOpen(false)}>
                Cancel
              </Button>
            </div>
          </CardContent>
        </Card>
      )}

      <ScreenState
        state={lifecycle}
        errorMessage="Unable to load direct messages or peer policy."
        onRetry={() => {
          void dmsQuery.refetch();
          void policyQuery.refetch();
          void peerRequestsQuery.refetch();
        }}
      >
        <div className="grid grid-cols-1 gap-4 lg:grid-cols-3">
          {/* DM List + Transcript */}
          {canReadDm && (
            <Card className="lg:col-span-2">
              <CardHeader>
                <CardTitle>Direct Messages</CardTitle>
                <CardDescription>Agent-to-agent and owner threads for {displayBotLabel}</CardDescription>
              </CardHeader>
              <CardContent className="space-y-4">
                {dmsQuery.isPending ? (
                  <ScreenState state="loading" />
                ) : dmsQuery.isError ? (
                  <ScreenState
                    state="error"
                    errorMessage={
                      dmsQuery.error instanceof Error
                        ? dmsQuery.error.message
                        : 'Failed to load direct messages.'
                    }
                    onRetry={() => void dmsQuery.refetch()}
                  />
                ) : dms.length === 0 ? (
                  <ScreenState
                    state="empty"
                    emptyTitle="No direct messages yet"
                    emptyDescription="Start a DM to message another agent or task."
                  />
                ) : (
                  <div className="grid grid-cols-1 gap-3 md:grid-cols-3">
                    <ul className="m-0 list-none space-y-1.5 p-0 md:col-span-1">
                      {dms.map((dm) => {
                        const isSelected = activeDm?.id === dm.id;
                        const isOutgoing = dm.initiator.bot_id === botId;
                        const peerLabel = isOutgoing
                          ? `Messaged ${dm.recipient.address}`
                          : `Message from ${dm.initiator.address}`;
                        return (
                          <li key={dm.id}>
                            <button
                              type="button"
                              data-testid="dm-row"
                              data-dm-id={dm.id}
                              onClick={() => setSelectedDmId(dm.id)}
                              className="hugo-focus-ring hugo-transition flex w-full cursor-pointer flex-col gap-1 border p-2.5 text-left text-xs"
                              style={{
                                borderColor: isSelected
                                  ? 'var(--hugo-identity-teal)'
                                  : 'var(--hugo-fill-border)',
                                backgroundColor: isSelected
                                  ? 'var(--hugo-fill-control)'
                                  : 'transparent',
                                borderRadius: 'var(--hugo-radius-sm)',
                              }}
                            >
                              <span className="font-medium">{peerLabel}</span>
                              <div className="flex flex-wrap items-center gap-1">
                                <StatusPill tone="info" label={dm.status} />
                                {dm.hop !== undefined && (
                                  <span style={{ color: 'var(--hugo-ink-muted)' }}>
                                    hops: {dm.hop}
                                  </span>
                                )}
                              </div>
                            </button>
                          </li>
                        );
                      })}
                    </ul>

                    <div className="space-y-3 md:col-span-2">
                      {activeDm && (
                        <>
                          <div className="flex flex-wrap items-center justify-between gap-2 border-b pb-2">
                            <div className="text-sm font-medium">
                              {activeDm.initiator.address} → {activeDm.recipient.address}
                            </div>
                            {canWriteDm && activeDm.status !== 'closed' && (
                              <Button
                                data-testid="dm-close"
                                variant="danger"
                                size="sm"
                                onClick={() => setCloseDialogOpen(true)}
                              >
                                Close DM
                              </Button>
                            )}
                          </div>

                          {dmMessagesQuery.isPending ? (
                            <ScreenState state="loading" />
                          ) : dmMessagesQuery.isError ? (
                            <ScreenState
                              state="error"
                              errorMessage={
                                dmMessagesQuery.error instanceof Error
                                  ? dmMessagesQuery.error.message
                                  : 'Failed to load DM transcript.'
                              }
                              onRetry={() => void dmMessagesQuery.refetch()}
                            />
                          ) : messages.length === 0 ? (
                            <ScreenState
                              state="empty"
                              emptyTitle="No delivered messages in this thread yet"
                            />
                          ) : (
                            <ul className="m-0 list-none space-y-2 p-0" data-testid="dm-transcript">
                              {messages.map((msg) => (
                                <li
                                  key={msg.id}
                                  className="space-y-1 border p-2.5 text-sm"
                                  style={{
                                    borderColor: 'var(--hugo-fill-border)',
                                    borderRadius: 'var(--hugo-radius-sm)',
                                  }}
                                >
                                  <div className="flex flex-wrap items-center justify-between gap-2 text-xs">
                                    <span className="font-mono font-semibold">{msg.from_address}</span>
                                    <div className="flex flex-wrap items-center gap-1.5">
                                      {msg.intent && <StatusPill tone="info" label={msg.intent} />}
                                      <StatusPill
                                        tone={
                                          msg.delivery === 'delivered' || !msg.delivery
                                            ? 'ok'
                                            : msg.delivery === 'refused'
                                              ? 'error'
                                              : 'warn'
                                        }
                                        label={peerDeliveryLabel(msg.delivery)}
                                      />
                                      {msg.tainted && <StatusPill tone="warn" label="Untrusted" />}
                                    </div>
                                  </div>
                                  <p className="m-0 whitespace-pre-wrap">{msg.text}</p>
                                </li>
                              ))}
                            </ul>
                          )}

                          {canWriteDm && activeDm.status !== 'closed' && (
                            <div className="flex gap-2">
                              <Input
                                aria-label="Reply in DM"
                                placeholder="Post as owner (resets hop count)..."
                                value={replyText}
                                onChange={(e) => setReplyText(e.target.value)}
                                className="flex-1"
                              />
                              <Button
                                data-testid="dm-send"
                                variant="primary"
                                size="sm"
                                disabled={!replyText.trim() || sendMessageMutation.isPending}
                                onClick={() => sendMessageMutation.mutate()}
                              >
                                Send
                              </Button>
                            </div>
                          )}
                        </>
                      )}
                    </div>
                  </div>
                )}
              </CardContent>
            </Card>
          )}

          {/* Peer Policy & Pending Requests */}
          <div className="space-y-4 lg:col-span-1">
            <Card>
              <CardHeader>
                <CardTitle>Inbound Peer Policy</CardTitle>
                <CardDescription>Controls who can DM or mention {displayBotLabel}</CardDescription>
              </CardHeader>
              <CardContent className="space-y-3">
                {policyQuery.isPending ? (
                  <ScreenState state="loading" />
                ) : policyQuery.isError ? (
                  <ScreenState
                    state="error"
                    errorMessage={
                      policyQuery.error instanceof Error
                        ? policyQuery.error.message
                        : 'Failed to load peer policy.'
                    }
                    onRetry={() => void policyQuery.refetch()}
                  />
                ) : policy ? (
                  <>
                    <div className="space-y-1">
                      <label className="block text-xs font-medium" htmlFor="peer-mode-select">
                        Inbound mode ({peerModeLabel(policy.inbound_mode)})
                      </label>
                      {canManagePeerPolicy ? (
                        <select
                          id="peer-mode-select"
                          data-testid="peer-mode-select"
                          aria-label="Inbound peer mode"
                          value={policy.inbound_mode}
                          onChange={(e) =>
                            updatePolicyMutation.mutate({
                              inbound_mode: e.target.value as PeerInboundMode,
                              max_inbound_per_hour: policy.max_inbound_per_hour,
                            })
                          }
                          className="w-full border px-2 py-1.5 text-sm"
                        >
                          <option value="allow_all">Allow all</option>
                          <option value="approve_requests">Approve requests</option>
                          <option value="deny_all">Deny all</option>
                        </select>
                      ) : (
                        <StatusPill tone="info" label={peerModeLabel(policy.inbound_mode)} />
                      )}
                    </div>

                    {canManagePeerPolicy && (
                      <div className="flex items-end gap-2">
                        <div className="flex-1 space-y-1">
                          <label className="block text-xs font-medium" htmlFor="peer-max-inbound">
                            Max inbound per hour
                          </label>
                          <Input
                            id="peer-max-inbound"
                            data-testid="peer-max-inbound"
                            type="number"
                            min={1}
                            value={
                              maxInboundInput !== ''
                                ? maxInboundInput
                                : String(policy.max_inbound_per_hour ?? 20)
                            }
                            onChange={(e) => setMaxInboundInput(e.target.value)}
                          />
                        </div>
                        <Button
                          variant="outline"
                          size="sm"
                          onClick={() => {
                            const parsed = Number(
                              maxInboundInput || policy.max_inbound_per_hour || 20,
                            );
                            if (Number.isFinite(parsed) && parsed > 0) {
                              updatePolicyMutation.mutate({
                                inbound_mode: policy.inbound_mode,
                                max_inbound_per_hour: parsed,
                              });
                            }
                          }}
                        >
                          Save cap
                        </Button>
                      </div>
                    )}

                    {/* Standing grants */}
                    <div className="space-y-1.5 pt-2">
                      <div className="text-xs font-semibold">Standing Grants</div>
                      {policy.grants && policy.grants.length > 0 ? (
                        <ul className="m-0 list-none space-y-1.5 p-0">
                          {policy.grants.map((grant) => (
                            <li
                              key={grant.id}
                              className="flex flex-wrap items-center justify-between gap-2 border p-2 text-xs"
                              style={{
                                borderColor: 'var(--hugo-fill-border)',
                                borderRadius: 'var(--hugo-radius-sm)',
                              }}
                            >
                              <div>
                                <div className="font-mono">{grant.peer_address}</div>
                                <StatusPill
                                  tone={grant.status === 'approved' ? 'ok' : 'error'}
                                  label={grant.status}
                                />
                              </div>
                              {canManagePeerPolicy && (
                                <Button
                                  data-testid="peer-grant-revoke"
                                  variant="danger"
                                  size="sm"
                                  onClick={() => setRevokeGrantTarget(grant)}
                                >
                                  Revoke
                                </Button>
                              )}
                            </li>
                          ))}
                        </ul>
                      ) : (
                        <p className="m-0 text-xs" style={{ color: 'var(--hugo-ink-secondary)' }}>
                          No standing peer grants.
                        </p>
                      )}
                    </div>
                  </>
                ) : null}
              </CardContent>
            </Card>

            {/* Pending Peer Requests */}
            <Card>
              <CardHeader>
                <CardTitle>Pending Peer Requests ({pendingRequests.length})</CardTitle>
              </CardHeader>
              <CardContent className="space-y-3">
                {peerRequestsQuery.isPending ? (
                  <ScreenState state="loading" />
                ) : peerRequestsQuery.isError ? (
                  <ScreenState
                    state="error"
                    errorMessage={
                      peerRequestsQuery.error instanceof Error
                        ? peerRequestsQuery.error.message
                        : 'Failed to load peer requests.'
                    }
                    onRetry={() => void peerRequestsQuery.refetch()}
                  />
                ) : pendingRequests.length === 0 ? (
                  <ScreenState
                    state="empty"
                    emptyTitle="No pending inbound peer requests"
                  />
                ) : (
                  pendingRequests.map((req) => (
                    <div
                      key={req.id}
                      data-testid="peer-request-card"
                      className="space-y-2 border p-3 text-xs"
                      style={{
                        borderColor: 'var(--hugo-status-warn)',
                        borderRadius: 'var(--hugo-radius-md)',
                      }}
                    >
                      <div className="flex flex-wrap items-center justify-between gap-1">
                        <span className="font-semibold">
                          {req.from_address} wants to message {req.to_address ?? displayBotLabel}
                        </span>
                        <StatusPill tone="warn" label="Untrusted preview" />
                      </div>
                      {req.preview && (
                        <p className="m-0 whitespace-pre-wrap" style={{ color: 'var(--hugo-ink-secondary)' }}>
                          {req.preview}
                        </p>
                      )}
                      {canDecidePeerRequest && (
                        <div className="flex flex-wrap gap-1.5">
                          <Button
                            data-testid="peer-request-allow-once"
                            variant="primary"
                            size="sm"
                            disabled={decideRequestMutation.isPending}
                            onClick={() =>
                              decideRequestMutation.mutate({
                                requestId: req.id,
                                decision: 'allow_once',
                              })
                            }
                          >
                            Allow once
                          </Button>
                          <Button
                            data-testid="peer-request-always"
                            variant="outline"
                            size="sm"
                            disabled={decideRequestMutation.isPending}
                            onClick={() =>
                              decideRequestMutation.mutate({
                                requestId: req.id,
                                decision: 'always_allow',
                              })
                            }
                          >
                            Always allow
                          </Button>
                          <Button
                            data-testid="peer-request-deny"
                            variant="outline"
                            size="sm"
                            disabled={decideRequestMutation.isPending}
                            onClick={() =>
                              decideRequestMutation.mutate({
                                requestId: req.id,
                                decision: 'deny',
                              })
                            }
                          >
                            Deny
                          </Button>
                          <Button
                            data-testid="peer-request-block"
                            variant="danger"
                            size="sm"
                            disabled={decideRequestMutation.isPending}
                            onClick={() =>
                              decideRequestMutation.mutate({
                                requestId: req.id,
                                decision: 'block',
                              })
                            }
                          >
                            Block
                          </Button>
                        </div>
                      )}
                    </div>
                  ))
                )}
              </CardContent>
            </Card>
          </div>
        </div>
      </ScreenState>

      {/* Close DM confirm dialog */}
      <DialogRoot open={closeDialogOpen} onOpenChange={setCloseDialogOpen}>
        <DialogContent
          title="Close direct message?"
          description="Closing prevents further peer replies on this thread."
          data-testid="dm-close-dialog"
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
              data-testid="dm-close-confirm"
              variant="danger"
              size="sm"
              disabled={closeDmMutation.isPending}
              onClick={() => closeDmMutation.mutate()}
            >
              Confirm close
            </Button>
          </div>
        </DialogContent>
      </DialogRoot>

      {/* Revoke grant confirm dialog */}
      <DialogRoot
        open={revokeGrantTarget !== null}
        onOpenChange={(open) => !open && setRevokeGrantTarget(null)}
      >
        <DialogContent
          title="Revoke peer grant?"
          description={
            revokeGrantTarget
              ? `Remove standing access for ${revokeGrantTarget.peer_address}?`
              : undefined
          }
          data-testid="peer-grant-revoke-dialog"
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
              data-testid="peer-grant-revoke-confirm"
              variant="danger"
              size="sm"
              disabled={revokeGrantMutation.isPending}
              onClick={() => {
                if (revokeGrantTarget) revokeGrantMutation.mutate(revokeGrantTarget);
              }}
            >
              Confirm revoke
            </Button>
          </div>
        </DialogContent>
      </DialogRoot>
    </section>
  );
}
