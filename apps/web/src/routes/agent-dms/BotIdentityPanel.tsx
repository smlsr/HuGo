import { useState } from 'react';
import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query';
import type { components } from '@hugo/api-client-ts';
import {
  Button,
  Card,
  CardContent,
  CardDescription,
  CardHeader,
  CardTitle,
  Input,
  ScreenState,
  StatusPill,
} from '../../components/ui';
import { createIdempotencyKey, useApiClient } from '../../app/api';
import { useOnlineStatus, usePermissions } from '../../app/auth';
import { peerModeLabel } from './AgentDmsScreen';

type BotPeerPolicy = components['schemas']['BotPeerPolicy'];
type BotTask = components['schemas']['BotTask'];

export interface BotIdentityPanelProps {
  botId: string;
  onNavigatePeer?: (botId: string) => void;
}

export function BotIdentityPanel({ botId, onNavigatePeer }: BotIdentityPanelProps) {
  const api = useApiClient();
  const queryClient = useQueryClient();
  const online = useOnlineStatus();
  const { hasPermission } = usePermissions();

  const canWriteBot = hasPermission('bot', 'write');
  const canAdminBot = hasPermission('bot', 'admin');

  const [handle, setHandle] = useState<string>(botId);
  const [peerCard, setPeerCard] = useState<string>('');
  const [timezone, setTimezone] = useState<string>('America/New_York');
  const [ownerUserId, setOwnerUserId] = useState<string>('');
  const [resolvedAddress, setResolvedAddress] = useState<string>(`@${botId}`);
  const [tasksOpen, setTasksOpen] = useState<boolean>(false);
  const [statusMessage, setStatusMessage] = useState<string | null>(null);
  const [errorMessage, setErrorMessage] = useState<string | null>(null);

  const policyQuery = useQuery<BotPeerPolicy>({
    queryKey: ['bot-peer-policy', botId],
    queryFn: async ({ signal }) => {
      const { data, response } = await api.GET('/api/v1/bots/{botId}/peer-policy', {
        params: { path: { botId } },
        signal,
      });
      if (!response.ok || !data) {
        return { bot_id: botId, inbound_mode: 'approve_requests' };
      }
      return data;
    },
  });

  const tasksQuery = useQuery<BotTask[]>({
    queryKey: ['bot-tasks', botId],
    enabled: tasksOpen,
    queryFn: async ({ signal }) => {
      const { data, response } = await api.GET('/api/v1/bots/{botId}/tasks', {
        params: { path: { botId } },
        signal,
      });
      if (!response.ok || !data) return [];
      return data.items;
    },
  });

  const identityMutation = useMutation({
    mutationFn: async () => {
      setErrorMessage(null);
      const { data, response } = await api.PUT('/api/v1/bots/{botId}/identity', {
        params: {
          path: { botId },
          header: { 'Idempotency-Key': createIdempotencyKey('bot-identity') },
        },
        body: {
          handle: handle.trim(),
          peer_card: peerCard.trim() || undefined,
          timezone: timezone.trim() || undefined,
        },
      });
      if (!response.ok || !data) {
        throw new Error(`Failed to save bot identity (HTTP ${response.status}).`);
      }
      return data;
    },
    onSuccess: (identity) => {
      setResolvedAddress(identity.address ?? `@${identity.handle}`);
      setStatusMessage(`Updated handle to ${identity.address ?? `@${identity.handle}`}.`);
    },
    onError: (err) => setErrorMessage(err instanceof Error ? err.message : 'Identity save failed.'),
  });

  const ownerMutation = useMutation({
    mutationFn: async (nextOwnerId: string) => {
      setErrorMessage(null);
      const { data, response } = await api.PUT('/api/v1/bots/{botId}/owner', {
        params: {
          path: { botId },
          header: { 'Idempotency-Key': createIdempotencyKey('bot-owner') },
        },
        body: { owner_user_id: nextOwnerId },
      });
      if (!response.ok || !data) {
        throw new Error(`Failed to change bot owner (HTTP ${response.status}).`);
      }
      return data;
    },
    onSuccess: async (identity) => {
      setStatusMessage(`Owner updated to ${identity.owner_user_id ?? ownerUserId}.`);
      await queryClient.invalidateQueries({ queryKey: ['bot-peer-policy', botId] });
    },
    onError: (err) => setErrorMessage(err instanceof Error ? err.message : 'Owner update failed.'),
  });

  const mode = policyQuery.data?.inbound_mode ?? 'approve_requests';

  return (
    <section data-testid="screen-bot-panel" className="space-y-4">
      <header className="flex flex-wrap items-center justify-between gap-2">
        <div>
          <h1 className="m-0 text-xl font-semibold">Bot Panel — {resolvedAddress}</h1>
          <p className="mt-1 text-sm" style={{ color: 'var(--hugo-ink-secondary)' }}>
            Manage bot identity, peer handle, timezone, owner, and named tasks.
          </p>
        </div>
        <div className="flex items-center gap-2">
          <StatusPill tone={online ? 'ok' : 'warn'} label={online ? 'Ready' : 'Offline'} />
          <Button
            data-testid="bot-peer-mode"
            variant="outline"
            size="sm"
            onClick={() => {
              if (onNavigatePeer) {
                onNavigatePeer(botId);
              } else if (typeof window !== 'undefined') {
                window.history.pushState({}, '', `/bots/${botId}/peer`);
                window.dispatchEvent(new PopStateEvent('popstate'));
              }
            }}
          >
            Peer mode: {peerModeLabel(mode)}
          </Button>
          <Button
            data-testid="bot-tasks-open"
            variant="outline"
            size="sm"
            onClick={() => setTasksOpen((prev) => !prev)}
          >
            Named tasks
          </Button>
        </div>
      </header>

      {statusMessage && (
        <div role="status" className="border px-3 py-2 text-sm">
          {statusMessage}
        </div>
      )}
      {errorMessage && (
        <div role="alert" className="border px-3 py-2 text-sm" style={{ color: 'var(--hugo-status-error)' }}>
          {errorMessage}
        </div>
      )}

      <Card>
        <CardHeader>
          <CardTitle>Identity &amp; Handle</CardTitle>
          <CardDescription>Address: {resolvedAddress}</CardDescription>
        </CardHeader>
        <CardContent className="space-y-3">
          <div className="grid grid-cols-1 gap-2 sm:grid-cols-3">
            <Input
              aria-label="Bot handle"
              value={handle}
              onChange={(e) => setHandle(e.target.value)}
              disabled={!canWriteBot}
            />
            <Input
              aria-label="Peer card"
              placeholder="Peer card bio"
              value={peerCard}
              onChange={(e) => setPeerCard(e.target.value)}
              disabled={!canWriteBot}
            />
            <Input
              aria-label="Bot timezone"
              placeholder="America/New_York"
              value={timezone}
              onChange={(e) => setTimezone(e.target.value)}
              disabled={!canWriteBot}
            />
          </div>
          {canWriteBot && (
            <Button
              data-testid="bot-handle-edit"
              variant="primary"
              size="sm"
              disabled={!handle.trim() || identityMutation.isPending}
              onClick={() => identityMutation.mutate()}
            >
              Save identity
            </Button>
          )}

          {canAdminBot && (
            <div className="flex flex-wrap items-center gap-2 border-t pt-3">
              <label className="text-xs font-medium" htmlFor="bot-owner-select">
                Bot owner
              </label>
              <Input
                id="bot-owner-select"
                data-testid="bot-owner-select"
                placeholder="owner user ID"
                value={ownerUserId}
                onChange={(e) => setOwnerUserId(e.target.value)}
                className="w-56"
              />
              <Button
                variant="outline"
                size="sm"
                disabled={!ownerUserId.trim() || ownerMutation.isPending}
                onClick={() => ownerMutation.mutate(ownerUserId.trim())}
              >
                Assign owner
              </Button>
            </div>
          )}
        </CardContent>
      </Card>

      {tasksOpen && (
        <Card data-testid="bot-tasks-list">
          <CardHeader>
            <CardTitle>Named Tasks</CardTitle>
          </CardHeader>
          <CardContent>
            {tasksQuery.isPending ? (
              <ScreenState state="loading" />
            ) : (tasksQuery.data ?? []).length === 0 ? (
              <ScreenState state="empty" emptyTitle="No named tasks yet" />
            ) : (
              <ul className="m-0 list-none space-y-2 p-0">
                {(tasksQuery.data ?? []).map((task) => (
                  <li
                    key={task.task_slug}
                    className="flex flex-wrap items-center justify-between gap-2 border p-2 text-sm"
                  >
                    <div>
                      <div className="font-medium">{task.task_name ?? task.task_slug}</div>
                      <div className="font-mono text-xs">{task.address ?? `@${botId}/${task.task_slug}`}</div>
                    </div>
                    <StatusPill tone="info" label={task.status ?? 'active'} />
                  </li>
                ))}
              </ul>
            )}
          </CardContent>
        </Card>
      )}
    </section>
  );
}
