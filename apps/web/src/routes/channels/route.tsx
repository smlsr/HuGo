import { useEffect, useMemo, useState, type FormEvent } from 'react';
import { useParams, useRouter } from '@tanstack/react-router';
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
import { PermissionGate, useOnlineStatus, usePermissions } from '../../app/auth';
import {
  isChannelOfflineError,
  useChannelBotsQuery,
  useChannelMessagesQuery,
  useChannelQuery,
  useChannelsQuery,
  usePutChannelMembersMutation,
  useSendChannelMessageMutation,
  useUpdateChannelMutation,
  type Bot,
  type Channel,
  type ChannelMember,
  type Conversation,
} from './queries';

export interface ChannelRouteProps {
  /** Explicit channel ID override (used by unit tests; router injects `$channelId`). */
  channelId?: string;
}

type RoutingMode = 'lead' | 'auto';

interface LocalTimelineEntry {
  id: string;
  authorLabel: string;
  role: 'user' | 'bot' | 'system';
  text: string;
  queued?: boolean;
  runId?: string;
  isFallbackId?: boolean;
}

function readMessageText(msg: Conversation): string {
  const rec = msg as Record<string, unknown>;
  if (typeof rec.text === 'string' && rec.text.trim() !== '') return rec.text;
  if (typeof msg.title === 'string' && msg.title.trim() !== '') return msg.title;
  return '(message)';
}

function resolveMentionedBot(text: string, bots: readonly Bot[], memberBotIds: ReadonlySet<string>): Bot | null {
  const match = text.match(/@([a-zA-Z0-9_-]+)/);
  if (!match) return null;
  const handle = match[1]!.toLowerCase();
  return (
    bots.find(
      (b) =>
        b.id &&
        memberBotIds.has(b.id) &&
        (b.name?.toLowerCase() === handle || b.id.toLowerCase() === handle),
    ) ?? null
  );
}

function normalizeRouting(raw: string | undefined): RoutingMode {
  return raw === 'auto' ? 'auto' : 'lead';
}

export function ChannelRoute({ channelId: propChannelId }: ChannelRouteProps = {}) {
  const router = useRouter({ warn: false });
  const online = useOnlineStatus();
  const { hasPermission } = usePermissions();
  const canWrite = hasPermission('channel', 'write');

  const channelsQuery = useChannelsQuery();
  const botsQuery = useChannelBotsQuery();

  const channels = channelsQuery.data ?? [];
  const bots = botsQuery.data ?? [];

  const [manualChannelId, setManualChannelId] = useState<string>('');
  useEffect(() => {
    setManualChannelId('');
  }, [propChannelId]);

  const effectiveChannelId = useMemo(() => {
    if (manualChannelId) return manualChannelId;
    if (propChannelId) return propChannelId;
    return channels[0]?.id ?? '';
  }, [manualChannelId, propChannelId, channels]);

  const channelDetailQuery = useChannelQuery(effectiveChannelId || undefined);
  const activeChannel: Channel | null =
    channelDetailQuery.data ??
    channels.find((c) => c.id === effectiveChannelId) ??
    null;

  const messagesQuery = useChannelMessagesQuery(activeChannel?.conversation_id);
  const serverMessages = messagesQuery.data ?? [];

  const updateChannelMutation = useUpdateChannelMutation(effectiveChannelId || undefined);
  const putMembersMutation = usePutChannelMembersMutation(effectiveChannelId || undefined);
  const sendMessageMutation = useSendChannelMessageMutation(effectiveChannelId || undefined);

  const [messageText, setMessageText] = useState('');
  const [localEntries, setLocalEntries] = useState<LocalTimelineEntry[]>([]);
  const [selectedBotIds, setSelectedBotIds] = useState<string[]>([]);
  const [selectedRouting, setSelectedRouting] = useState<RoutingMode>('lead');
  const [selectedLeadBotId, setSelectedLeadBotId] = useState<string>('');
  const [actionError, setActionError] = useState<string | null>(null);
  const [actionNotice, setActionNotice] = useState<string | null>(null);

  // Sync draft member list and routing state whenever active channel updates.
  useEffect(() => {
    if (!activeChannel) return;
    const botMembers = (activeChannel.members ?? [])
      .filter((m) => m.member_kind === 'bot')
      .map((m) => m.member_id);
    setSelectedBotIds(botMembers);
    setSelectedRouting(normalizeRouting(activeChannel.routing));
    setSelectedLeadBotId(activeChannel.lead_bot_id ?? botMembers[0] ?? '');
  }, [
    activeChannel?.id,
    activeChannel?.version,
    activeChannel?.routing,
    activeChannel?.lead_bot_id,
    activeChannel?.members,
  ]);

  // Reset optimistic local entries when switching channels.
  useEffect(() => {
    setLocalEntries([]);
  }, [effectiveChannelId]);

  const botNameById = useMemo(() => {
    const map = new Map<string, string>();
    for (const bot of bots) {
      if (bot.id) {
        map.set(bot.id, bot.name ?? bot.id);
      }
    }
    return map;
  }, [bots]);

  const memberBotIdSet = useMemo(() => new Set(selectedBotIds), [selectedBotIds]);

  const timeline = useMemo<LocalTimelineEntry[]>(() => {
    const fromServer: LocalTimelineEntry[] = serverMessages.map((msg, idx) => {
      const isBot = msg.kind === 'assistant' || msg.kind === 'bot';
      const authorLabel = isBot
        ? `@${botNameById.get(msg.bot_id ?? '') ?? msg.bot_id ?? 'bot'}`
        : 'You';
      return {
        id: msg.id ?? `srv-${idx}`,
        authorLabel,
        role: isBot ? 'bot' : 'user',
        text: readMessageText(msg),
      };
    });
    const seen = new Set<string>();
    const serverUserTextCounts = new Map<string, number>();
    const merged: LocalTimelineEntry[] = [];
    for (const entry of fromServer) {
      if (!seen.has(entry.id)) {
        seen.add(entry.id);
        merged.push(entry);
        if (entry.role === 'user') {
          const key = entry.text.trim();
          serverUserTextCounts.set(key, (serverUserTextCounts.get(key) ?? 0) + 1);
        }
      }
    }
    for (const entry of localEntries) {
      if (seen.has(entry.id)) continue;
      if (entry.role === 'user' && entry.isFallbackId) {
        const key = entry.text.trim();
        const remaining = serverUserTextCounts.get(key) ?? 0;
        if (remaining > 0) {
          serverUserTextCounts.set(key, remaining - 1);
          continue;
        }
      }
      seen.add(entry.id);
      merged.push(entry);
    }
    return merged;
  }, [serverMessages, localEntries, botNameById]);

  const primaryError = channelDetailQuery.error ?? channelsQuery.error;
  let screenState: ScreenLifecycleState = 'ready';
  if (!online && !activeChannel && channels.length === 0) {
    screenState = 'offline';
  } else if (
    (Boolean(effectiveChannelId) && channelDetailQuery.isPending) ||
    (!effectiveChannelId && channelsQuery.isPending)
  ) {
    screenState = 'loading';
  } else if (primaryError && !activeChannel) {
    screenState = isChannelOfflineError(primaryError) || !online ? 'offline' : 'error';
  } else if (!activeChannel) {
    screenState = 'empty';
  }

  const handleSendMessage = async (event: FormEvent) => {
    event.preventDefault();
    setActionError(null);
    setActionNotice(null);

    const trimmed = messageText.trim();
    if (!trimmed) {
      setActionError('Type a message before sending.');
      return;
    }

    try {
      const res = await sendMessageMutation.mutateAsync(trimmed);
      setMessageText('');

      const mentioned = resolveMentionedBot(trimmed, bots, memberBotIdSet);
      const leadBotName =
        botNameById.get(activeChannel?.lead_bot_id ?? selectedLeadBotId) ?? 'lead bot';
      const routedName = mentioned?.name ?? (selectedRouting === 'lead' ? leadBotName : 'auto-routed bot');

      const hasServerMessageId = Boolean(res.channel.message_id);
      const userMsgId = res.channel.message_id ?? `local-user-${Date.now()}`;
      const rawReplyId = res.channel.run_id ?? `local-reply-${Date.now()}`;
      const replyId = rawReplyId === userMsgId ? `${rawReplyId}-reply` : rawReplyId;

      setLocalEntries((prev) => [
        ...prev,
        {
          id: userMsgId,
          authorLabel: 'You',
          role: 'user',
          text: trimmed,
          isFallbackId: !hasServerMessageId,
        },
        {
          id: replyId,
          authorLabel: `@${routedName}`,
          role: 'bot',
          text: res.queued
            ? `Queued for @${routedName} while device is offline (command #${res.channel.command_cseq ?? 'pending'}).`
            : `Routed to @${routedName} (run ${res.channel.run_id ?? 'live'}).`,
          queued: res.queued,
          runId: res.channel.run_id,
        },
      ]);

      setActionNotice(
        res.queued
          ? `Message queued for @${routedName} while offline.`
          : `Message routed to @${routedName}.`,
      );
    } catch (err: unknown) {
      setActionError(err instanceof Error ? err.message : 'Unable to send channel message.');
    }
  };

  const handleToggleBotMember = (botId: string) => {
    const next = selectedBotIds.includes(botId)
      ? selectedBotIds.filter((id) => id !== botId)
      : [...selectedBotIds, botId];
    setSelectedBotIds(next);
    if (selectedLeadBotId && !next.includes(selectedLeadBotId)) {
      setSelectedLeadBotId(next[0] ?? '');
    } else if (!selectedLeadBotId && next.length > 0) {
      setSelectedLeadBotId(next[0] ?? '');
    }
  };

  const handleSaveMembers = async () => {
    setActionError(null);
    setActionNotice(null);
    if (selectedBotIds.length < 2 || selectedBotIds.length > 6) {
      setActionError('A channel must include between 2 and 6 bot members.');
      return;
    }

    const preservedUsers: ChannelMember[] = (activeChannel?.members ?? []).filter(
      (m) => m.member_kind === 'user',
    );
    const botMembers: ChannelMember[] = selectedBotIds.map((id) => ({
      member_kind: 'bot',
      member_id: id,
    }));

    const effectiveLeadBotId =
      selectedRouting === 'lead'
        ? selectedBotIds.includes(selectedLeadBotId)
          ? selectedLeadBotId
          : (selectedBotIds[0] ?? '')
        : undefined;

    try {
      await putMembersMutation.mutateAsync({
        members: [...botMembers, ...preservedUsers],
        ...(effectiveLeadBotId ? { lead_bot_id: effectiveLeadBotId } : {}),
        ...(activeChannel?.version !== undefined ? { version: activeChannel.version } : {}),
      });
      setActionNotice(`Members updated (${selectedBotIds.length} bots).`);
    } catch (err: unknown) {
      setActionError(err instanceof Error ? err.message : 'Unable to save channel members.');
    }
  };

  const handleRoutingChange = async (nextRouting: RoutingMode, nextLeadId?: string) => {
    setActionError(null);
    setActionNotice(null);
    const leadId = nextLeadId ?? (selectedLeadBotId || selectedBotIds[0] || '');
    setSelectedRouting(nextRouting);
    if (nextLeadId !== undefined) {
      setSelectedLeadBotId(nextLeadId);
    }

    try {
      await updateChannelMutation.mutateAsync({
        routing: nextRouting,
        ...(nextRouting === 'lead' && leadId ? { lead_bot_id: leadId } : {}),
        ...(activeChannel?.version !== undefined ? { version: activeChannel.version } : {}),
      });
      setActionNotice(
        nextRouting === 'lead'
          ? `Routing saved: Lead (${botNameById.get(leadId) ?? leadId}).`
          : 'Routing saved: Auto.',
      );
    } catch (err: unknown) {
      setActionError(err instanceof Error ? err.message : 'Unable to save channel routing.');
    }
  };

  const handleRetryAll = () => {
    setActionError(null);
    void channelsQuery.refetch();
    void botsQuery.refetch();
    if (effectiveChannelId) {
      void channelDetailQuery.refetch();
    }
    if (activeChannel?.conversation_id) {
      void messagesQuery.refetch();
    }
  };

  return (
    <section data-testid="screen-channel" className="space-y-4">
      <div data-testid="screen-channels" className="space-y-4">
        <header className="flex flex-wrap items-start justify-between gap-3">
          <div>
            <h1 className="m-0 text-xl font-semibold">
              {activeChannel?.name ? `#${activeChannel.name}` : 'Channel'}
            </h1>
            <p className="mt-1 text-sm" style={{ color: 'var(--hugo-ink-secondary)' }}>
              {activeChannel?.instructions ??
                'Multi-bot channel with lead or auto routing, @mention dispatch, and member management.'}
            </p>
          </div>

          <div className="flex flex-wrap items-center gap-2">
            <StatusPill tone={online ? 'ok' : 'warn'} label={online ? 'Online' : 'Offline'} />
            {activeChannel && (
              <>
                <StatusPill
                  tone="info"
                  label={selectedRouting === 'lead' ? 'Lead routing' : 'Auto routing'}
                />
                <StatusPill
                  tone={selectedBotIds.length >= 2 && selectedBotIds.length <= 6 ? 'ok' : 'warn'}
                  label={`${selectedBotIds.length} bots (2–6)`}
                />
              </>
            )}

            {channels.length > 1 && (
              <select
                aria-label="Switch channel"
                data-testid="channel-switcher"
                value={effectiveChannelId}
                onChange={(e) => {
                  const nextId = e.target.value;
                  if (router) {
                    setManualChannelId('');
                    void router.navigate({
                      to: '/channels/$channelId',
                      params: { channelId: nextId },
                    });
                  } else {
                    setManualChannelId(nextId);
                  }
                }}
                className="hugo-focus-ring border px-3.5 py-2 text-sm"
                style={{
                  backgroundColor: 'var(--hugo-fill-subtle)',
                  borderColor: 'var(--hugo-fill-border-strong)',
                  color: 'var(--hugo-ink-primary)',
                  borderRadius: 'var(--hugo-radius-md)',
                }}
              >
                {channels.map((ch) => (
                  <option key={ch.id} value={ch.id ?? ''}>
                    #{ch.name ?? ch.id}
                  </option>
                ))}
              </select>
            )}
          </div>
        </header>

        {actionError !== null && (
          <div
            data-testid="channel-action-error"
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
            <Button size="sm" variant="outline" onClick={handleRetryAll}>
              Retry
            </Button>
          </div>
        )}

        {actionNotice !== null && (
          <div
            data-testid="channel-action-notice"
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

        <ScreenState
          state={screenState}
          emptyTitle="No channel found"
          emptyDescription="Create or select a multi-bot channel to start collaborating."
          errorMessage={
            primaryError instanceof Error ? primaryError.message : 'Unable to load channel.'
          }
          onRetry={handleRetryAll}
          retryTestId="channel-retry"
        >
          <div className="grid grid-cols-1 gap-4 lg:grid-cols-12">
            {/* Message timeline & composer */}
            <div className="space-y-4 lg:col-span-8">
              <Card data-testid="channel-transcript-card">
                <CardHeader>
                  <div>
                    <CardTitle>Channel messages</CardTitle>
                    <CardDescription>
                      Mention a bot directly (e.g. <code>@atlas</code>, <code>@scout</code>) or let{' '}
                      {selectedRouting === 'lead' ? 'the lead bot' : 'auto routing'} respond.
                    </CardDescription>
                  </div>
                </CardHeader>

                <CardContent className="space-y-3">
                  {messagesQuery.isPending ? (
                    <ScreenState state="loading" />
                  ) : timeline.length === 0 ? (
                    <ScreenState
                      state="empty"
                      emptyTitle="No messages in this channel yet"
                      emptyDescription="Post a message below to dispatch to the channel's bots."
                    />
                  ) : (
                    <ul
                      className="m-0 list-none space-y-2 p-0"
                      data-testid="channel-messages"
                    >
                      {timeline.map((entry) => (
                        <li
                          key={entry.id}
                          data-testid="channel-message-item"
                          className="space-y-1 border p-3 text-sm"
                          style={{
                            borderColor: 'var(--hugo-fill-border)',
                            backgroundColor:
                              entry.role === 'bot'
                                ? 'var(--hugo-surface-panel)'
                                : 'var(--hugo-fill-subtle)',
                            borderRadius: 'var(--hugo-radius-md)',
                          }}
                        >
                          <div className="flex flex-wrap items-center justify-between gap-2 text-xs">
                            <strong>{entry.authorLabel}</strong>
                            {entry.queued && <StatusPill tone="warn" label="Queued" />}
                            {!entry.queued && entry.role === 'bot' && (
                              <StatusPill tone="ok" label="Routed reply" />
                            )}
                          </div>
                          <div>{entry.text}</div>
                        </li>
                      ))}
                    </ul>
                  )}
                </CardContent>

                <PermissionGate require={{ obj: 'channel', act: 'write' }}>
                  <CardFooter>
                    <form
                      onSubmit={(e) => void handleSendMessage(e)}
                      className="flex w-full flex-wrap items-center gap-2"
                    >
                      <Input
                        aria-label="Channel message"
                        data-testid="channel-message-input"
                        placeholder="Message #ops (use @bot to route directly)…"
                        value={messageText}
                        onChange={(e) => setMessageText(e.target.value)}
                        className="flex-1 min-w-[220px]"
                      />
                      <Button
                        type="submit"
                        variant="primary"
                        data-testid="channel-send"
                        disabled={!online || sendMessageMutation.isPending}
                      >
                        {sendMessageMutation.isPending ? 'Sending…' : 'Send'}
                      </Button>
                    </form>
                  </CardFooter>
                </PermissionGate>
              </Card>
            </div>

            {/* Routing & Member settings */}
            <div className="space-y-4 lg:col-span-4">
              {/* Routing card */}
              <Card data-testid="channel-routing-card">
                <CardHeader>
                  <div>
                    <CardTitle>Routing</CardTitle>
                    <CardDescription>
                      Choose whether messages without @mention go to the lead bot or auto-select.
                    </CardDescription>
                  </div>
                </CardHeader>
                <CardContent className="space-y-3 text-sm">
                  <div className="flex items-center justify-between gap-2">
                    <span>Active mode</span>
                    <StatusPill
                      tone="info"
                      label={selectedRouting === 'lead' ? 'Lead' : 'Auto'}
                    />
                  </div>

                  {canWrite && (
                    <>
                      <label className="block space-y-1 text-xs">
                        <span className="font-medium">Routing mode</span>
                        <select
                          aria-label="Channel routing mode"
                          data-testid="channel-routing-pick"
                          value={selectedRouting}
                          disabled={updateChannelMutation.isPending}
                          onChange={(e) =>
                            void handleRoutingChange(normalizeRouting(e.target.value))
                          }
                          className="hugo-focus-ring w-full border px-3.5 py-2 text-sm"
                          style={{
                            backgroundColor: 'var(--hugo-fill-subtle)',
                            borderColor: 'var(--hugo-fill-border-strong)',
                            color: 'var(--hugo-ink-primary)',
                            borderRadius: 'var(--hugo-radius-md)',
                          }}
                        >
                          <option value="lead">Lead bot</option>
                          <option value="auto">Auto routing</option>
                        </select>
                      </label>

                      {selectedRouting === 'lead' && (
                        <label className="block space-y-1 text-xs">
                          <span className="font-medium">Lead bot</span>
                          <select
                            aria-label="Lead bot"
                            data-testid="channel-lead-bot-pick"
                            value={selectedLeadBotId}
                            disabled={updateChannelMutation.isPending}
                            onChange={(e) => void handleRoutingChange('lead', e.target.value)}
                            className="hugo-focus-ring w-full border px-3.5 py-2 text-sm"
                            style={{
                              backgroundColor: 'var(--hugo-fill-subtle)',
                              borderColor: 'var(--hugo-fill-border-strong)',
                              color: 'var(--hugo-ink-primary)',
                              borderRadius: 'var(--hugo-radius-md)',
                            }}
                          >
                            {bots
                              .filter((b) => b.id && memberBotIdSet.has(b.id))
                              .map((bot) => (
                                <option key={bot.id} value={bot.id ?? ''}>
                                  {bot.name ?? bot.id}
                                </option>
                              ))}
                          </select>
                        </label>
                      )}
                    </>
                  )}
                </CardContent>
              </Card>

              {/* Members card */}
              <Card data-testid="channel-members-card">
                <CardHeader>
                  <div>
                    <CardTitle>Members ({selectedBotIds.length} bots)</CardTitle>
                    <CardDescription>
                      Channels require 2 to 6 bot members.
                    </CardDescription>
                  </div>
                </CardHeader>

                <CardContent className="space-y-2" data-testid="channel-members-list">
                  {bots.length === 0 ? (
                    <p className="m-0 text-xs" style={{ color: 'var(--hugo-ink-secondary)' }}>
                      No bots available in this workspace.
                    </p>
                  ) : (
                    bots.map((bot) => {
                      const botId = bot.id ?? '';
                      const isMember = memberBotIdSet.has(botId);
                      return (
                        <label
                          key={botId}
                          data-testid="channel-member-row"
                          className="flex items-center justify-between gap-2 border px-2.5 py-2 text-xs"
                          style={{
                            borderColor: isMember
                              ? 'var(--hugo-identity-teal)'
                              : 'var(--hugo-fill-border)',
                            backgroundColor: 'var(--hugo-surface-panel)',
                            borderRadius: 'var(--hugo-radius-sm)',
                          }}
                        >
                          <span className="inline-flex items-center gap-2">
                            <input
                              type="checkbox"
                              data-testid={`channel-member-toggle-${botId}`}
                              disabled={!canWrite}
                              checked={isMember}
                              onChange={() => handleToggleBotMember(botId)}
                            />
                            <span className="font-medium">
                              <EntityLabel
                                id={botId}
                                displayName={bot.name ? `@${bot.name}` : undefined}
                                fallbackLabel="Bot"
                                nested
                              />
                            </span>
                          </span>
                          <StatusPill
                            tone={isMember ? 'ok' : 'idle'}
                            label={isMember ? 'Member' : 'Available'}
                          />
                        </label>
                      );
                    })
                  )}
                </CardContent>

                <PermissionGate require={{ obj: 'channel', act: 'write' }}>
                  <CardFooter>
                    <Button
                      size="sm"
                      variant="primary"
                      data-testid="channel-members-save"
                      disabled={putMembersMutation.isPending}
                      onClick={() => void handleSaveMembers()}
                    >
                      {putMembersMutation.isPending ? 'Saving…' : 'Save members'}
                    </Button>
                  </CardFooter>
                </PermissionGate>
              </Card>
            </div>
          </div>
        </ScreenState>
      </div>
    </section>
  );
}

/**
 * Router-bound entry point that extracts `$channelId` from TanStack Router params.
 */
export function ChannelRouterEntry() {
  const params = useParams({ strict: false }) as { channelId?: string };
  return <ChannelRoute channelId={params.channelId} />;
}

export default ChannelRouterEntry;
