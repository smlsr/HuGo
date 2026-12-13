import { useEffect, useRef, useState } from 'react';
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
import { isUlid } from '../../lib/ids';
import { useBot } from '../../lib/useBot';
import { peerModeLabel } from './AgentDmsScreen';

type BotPeerPolicy = components['schemas']['BotPeerPolicy'];
type BotTask = components['schemas']['BotTask'];

export interface BotIdentityPanelProps {
  botId: string;
  onNavigatePeer?: (botId: string) => void;
  embedded?: boolean;
}

export function BotIdentityPanel({
  botId,
  onNavigatePeer,
  embedded = false,
}: BotIdentityPanelProps) {
  const sectionTestId = embedded ? 'bot-identity-panel' : 'screen-bot-panel';
  const api = useApiClient();
  const queryClient = useQueryClient();
  const online = useOnlineStatus();
  const { permissionsLoaded, hasPermission } = usePermissions();

  const canReadBot = hasPermission('bot', 'read');
  const canWriteBot = hasPermission('bot', 'write');
  const canAdminBot = hasPermission('bot', 'admin');

  const botQuery = useBot(botId);

  const [handle, setHandle] = useState<string>('');
  const [peerCard, setPeerCard] = useState<string>('');
  const [timezone, setTimezone] = useState<string>('');
  const [ownerUserId, setOwnerUserId] = useState<string>('');
  const [identityDirty, setIdentityDirty] = useState<boolean>(false);
  const [ownerDirty, setOwnerDirty] = useState<boolean>(false);
  const syncedBotIdRef = useRef<string | null>(null);
  const [resolvedAddress, setResolvedAddress] = useState<string>('');
  const [tasksOpen, setTasksOpen] = useState<boolean>(false);
  const [statusMessage, setStatusMessage] = useState<string | null>(null);
  const [errorMessage, setErrorMessage] = useState<string | null>(null);

  useEffect(() => {
    const bot = botQuery.data;
    if (!bot) return;
    const switched = syncedBotIdRef.current !== botId;
    syncedBotIdRef.current = botId;
    if (switched || !identityDirty) {
      setHandle(bot.handle ?? '');
      setPeerCard(bot.peer_card ?? '');
      setTimezone(bot.timezone ?? '');
      setIdentityDirty(false);
    }
    if (switched || !ownerDirty) {
      setOwnerUserId(bot.owner_user_id ?? '');
      setOwnerDirty(false);
    }
    setResolvedAddress(bot.address ?? (bot.handle ? `@${bot.handle}` : ''));
  }, [botId, botQuery.data]);

  const policyQuery = useQuery<BotPeerPolicy>({
    queryKey: ['bot-peer-policy', botId],
    enabled: permissionsLoaded && canReadBot,
    queryFn: async ({ signal }) => {
      const { data, response } = await api.GET('/api/v1/bots/{botId}/peer-policy', {
        params: { path: { botId } },
        signal,
      });
      if (!response.ok || !data) {
        throw new Error(`Failed to load peer policy (HTTP ${response.status}).`);
      }
      return data;
    },
  });

  const tasksQuery = useQuery<BotTask[]>({
    queryKey: ['bot-tasks', botId],
    enabled: permissionsLoaded && canReadBot && tasksOpen,
    queryFn: async ({ signal }) => {
      const { data, response } = await api.GET('/api/v1/bots/{botId}/tasks', {
        params: { path: { botId } },
        signal,
      });
      if (!response.ok || !data) {
        throw new Error(`Failed to load named tasks (HTTP ${response.status}).`);
      }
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
    onSuccess: async (identity) => {
      const nextAddr = identity.address ?? `@${identity.handle}`;
      setIdentityDirty(false);
      setResolvedAddress(nextAddr);
      setStatusMessage(`Updated handle to ${nextAddr}.`);
      await queryClient.invalidateQueries({ queryKey: ['bot', botId] });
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
      setOwnerDirty(false);
      setStatusMessage(`Owner updated to ${identity.owner_user_id ?? ownerUserId}.`);
      await Promise.all([
        queryClient.invalidateQueries({ queryKey: ['bot', botId] }),
        queryClient.invalidateQueries({ queryKey: ['bot-peer-policy', botId] }),
      ]);
    },
    onError: (err) => setErrorMessage(err instanceof Error ? err.message : 'Owner update failed.'),
  });

  if (!permissionsLoaded) {
    return (
      <section data-testid={sectionTestId} className="space-y-4">
        <ScreenState state="loading" />
      </section>
    );
  }

  if (!canReadBot) {
    return (
      <section data-testid={sectionTestId} className="space-y-4">
        <div data-testid="shell-forbidden">
          <ScreenState state="error" errorMessage="You do not have permission to view this bot." />
        </div>
      </section>
    );
  }

  if (botQuery.isPending) {
    return (
      <section data-testid={sectionTestId} className="space-y-4">
        <ScreenState state="loading" />
      </section>
    );
  }

  if (botQuery.isError) {
    return (
      <section data-testid={sectionTestId} className="space-y-4">
        <ScreenState
          state={online ? 'error' : 'offline'}
          errorMessage={botQuery.error instanceof Error ? botQuery.error.message : 'Failed to load bot.'}
          onRetry={() => void botQuery.refetch()}
        />
      </section>
    );
  }

  const displayAddress = resolvedAddress || botQuery.data?.name || 'Bot';
  const mode = policyQuery.data?.inbound_mode;

  return (
    <section data-testid={sectionTestId} className="space-y-4">
      <header className="flex flex-wrap items-center justify-between gap-2">
        <div>
          <h1 className="m-0 text-xl font-semibold">Bot Panel — {displayAddress}</h1>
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
            Peer mode: {mode ? peerModeLabel(mode) : 'Unavailable'}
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
          <CardDescription>Address: {resolvedAddress || 'Not assigned'}</CardDescription>
        </CardHeader>
        <CardContent className="space-y-3">
          <div className="grid grid-cols-1 gap-2 sm:grid-cols-3">
            <Input
              aria-label="Bot handle"
              placeholder="handle"
              value={handle}
              onChange={(e) => {
                setHandle(e.target.value);
                setIdentityDirty(true);
              }}
              disabled={!canWriteBot}
            />
            <Input
              aria-label="Peer card"
              placeholder="Peer card bio"
              value={peerCard}
              onChange={(e) => {
                setPeerCard(e.target.value);
                setIdentityDirty(true);
              }}
              disabled={!canWriteBot}
            />
            <Input
              aria-label="Bot timezone"
              placeholder="IANA zone"
              value={timezone}
              onChange={(e) => {
                setTimezone(e.target.value);
                setIdentityDirty(true);
              }}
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
                placeholder="owner user ULID"
                value={ownerUserId}
                onChange={(e) => {
                  setOwnerUserId(e.target.value);
                  setOwnerDirty(true);
                }}
                className="w-60"
              />
              <Button
                variant="outline"
                size="sm"
                disabled={!isUlid(ownerUserId) || ownerMutation.isPending}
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
            ) : tasksQuery.isError ? (
              <ScreenState
                state="error"
                errorMessage={
                  tasksQuery.error instanceof Error
                    ? tasksQuery.error.message
                    : 'Failed to load named tasks.'
                }
                onRetry={() => void tasksQuery.refetch()}
              />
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
                      <div className="font-mono text-xs">
                        {task.address ?? (resolvedAddress ? `${resolvedAddress}/${task.task_slug}` : task.task_slug)}
                      </div>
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
