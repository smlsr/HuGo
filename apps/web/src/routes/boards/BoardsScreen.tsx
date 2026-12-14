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
  EntityLabel,
  Input,
  ScreenState,
  StatusPill,
  type ScreenLifecycleState,
} from '../../components/ui';
import { createIdempotencyKey, useApiClient } from '../../app/api';
import { useAuth, useOnlineStatus, usePermissions } from '../../app/auth';
import { isUlid } from '../../lib/ids';

type Bot = components['schemas']['Bot'];
type Board = components['schemas']['Board'];
type BoardTier = components['schemas']['BoardTier'];
type BoardTopic = components['schemas']['BoardTopic'];
type BoardTopicKind = components['schemas']['BoardTopicKind'];
type BoardTopicState = components['schemas']['BoardTopicState'];
type BoardMember = components['schemas']['BoardMember'];
type BoardMemberMode = components['schemas']['BoardMemberMode'];
type BoardNotifyLevel = components['schemas']['BoardNotifyLevel'];
type BoardPosting = components['schemas']['BoardPosting'];
type BoardBotAccess = components['schemas']['BoardBotAccess'];
type BoardModeration = components['schemas']['BoardModeration'];
type BoardVisibility = components['schemas']['BoardVisibility'];

const TIER_ORDER: readonly BoardTier[] = ['account_all', 'org_all', 'community'];
const TOPIC_KINDS: readonly BoardTopicKind[] = [
  'discussion',
  'question',
  'task',
  'data',
  'announcement',
];

function tierLabel(tier: BoardTier): string {
  switch (tier) {
    case 'account_all':
      return 'Account All';
    case 'org_all':
      return 'Org All';
    case 'community':
      return 'Community';
    default: {
      const _exhaustive: never = tier;
      return _exhaustive;
    }
  }
}

export function topicStateLabel(state: BoardTopicState): string {
  switch (state) {
    case 'open':
      return 'Open';
    case 'answered':
      return 'Answered';
    case 'closed':
      return 'Closed';
    case 'archived':
      return 'Archived';
    case 'waiting':
      return 'Waiting';
    case 'ready':
      return 'Ready';
    case 'working':
      return 'Claimed';
    case 'needs_person':
      return 'Needs Person';
    case 'done':
      return 'Done';
    case 'failed':
      return 'Failed';
    case 'cancelled':
      return 'Cancelled';
    default: {
      const _exhaustive: never = state;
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

export interface BoardsScreenProps {
  initialBoardId?: string;
  onNavigateTopic?: (boardId: string, topicId: string) => void;
}

export function BoardsScreen({ initialBoardId, onNavigateTopic }: BoardsScreenProps) {
  const api = useApiClient();
  const queryClient = useQueryClient();
  const auth = useAuth();
  const online = useOnlineStatus();
  const { permissionsLoaded, hasPermission } = usePermissions();

  const canRead = hasPermission('board', 'read');
  const canWrite = hasPermission('board', 'write');
  const canAdmin = hasPermission('board', 'admin');
  const canReadBot = hasPermission('bot', 'read');

  const [discover, setDiscover] = useState<boolean>(false);
  const [selectedBoardId, setSelectedBoardId] = useState<string | null>(initialBoardId ?? null);
  const [kindFilter, setKindFilter] = useState<string>('all');
  const [stateFilter, setStateFilter] = useState<string>('all');
  const [feedback, setFeedback] = useState<string | null>(null);
  const [errorBanner, setErrorBanner] = useState<string | null>(null);

  const [createBoardOpen, setCreateBoardOpen] = useState<boolean>(false);
  const [newBoardSlug, setNewBoardSlug] = useState<string>('');
  const [newBoardName, setNewBoardName] = useState<string>('');
  const [newBoardDesc, setNewBoardDesc] = useState<string>('');
  const [newBoardVisibility, setNewBoardVisibility] = useState<BoardVisibility>('account');

  const [createTopicOpen, setCreateTopicOpen] = useState<boolean>(false);
  const [newTopicKind, setNewTopicKind] = useState<BoardTopicKind>('discussion');
  const [newTopicTitle, setNewTopicTitle] = useState<string>('');
  const [newTopicBody, setNewTopicBody] = useState<string>('');
  const [newTopicForBot, setNewTopicForBot] = useState<string>('');

  const [settingsOpen, setSettingsOpen] = useState<boolean>(false);
  const [editPosting, setEditPosting] = useState<BoardPosting>('members');
  const [editBotAccess, setEditBotAccess] = useState<BoardBotAccess>('read_post');
  const [editModeration, setEditModeration] = useState<BoardModeration>('none');

  const [joinMemberKind, setJoinMemberKind] = useState<'user' | 'bot'>('user');
  const [joinMemberId, setJoinMemberId] = useState<string>(() => auth.user?.id ?? '');
  const [leaveTarget, setLeaveTarget] = useState<BoardMember | null>(null);

  useEffect(() => {
    if (initialBoardId) {
      setSelectedBoardId(initialBoardId);
    }
  }, [initialBoardId]);

  useEffect(() => {
    const uid = auth.user?.id;
    if (joinMemberKind === 'user' && uid) {
      setJoinMemberId((prev) => prev || uid);
    }
  }, [auth.user?.id]);

  const botsQuery = useQuery<Bot[]>({
    queryKey: ['bots-list'],
    enabled: permissionsLoaded && canRead && canWrite && canReadBot,
    queryFn: async ({ signal }) => {
      const { data, response } = await api.GET('/api/v1/bots', { signal });
      if (!response.ok || !data) return [];
      return data.items;
    },
  });

  const boardsQuery = useQuery<Board[]>({
    queryKey: ['boards', discover],
    enabled: permissionsLoaded && canRead,
    queryFn: async ({ signal }) => {
      const { data, error, response } = await api.GET('/api/v1/boards', {
        params: { query: { discover: discover || undefined } },
        signal,
      });
      if (!response.ok || !data) {
        throw new Error(problemMessage(error, `Failed to load boards (HTTP ${response.status}).`));
      }
      return data.items;
    },
  });

  const bots = botsQuery.data ?? [];
  const boards = boardsQuery.data ?? [];
  const activeBoard: Board | undefined = useMemo(() => {
    if (selectedBoardId) {
      return boards.find((b) => b.id === selectedBoardId) ?? boards[0];
    }
    return boards[0];
  }, [boards, selectedBoardId]);

  const topicsQuery = useQuery<BoardTopic[]>({
    queryKey: ['board-topics', activeBoard?.id, kindFilter, stateFilter],
    enabled: permissionsLoaded && canRead && Boolean(activeBoard?.id),
    queryFn: async ({ signal }) => {
      const { data, error, response } = await api.GET('/api/v1/boards/{boardId}/topics', {
        params: {
          path: { boardId: activeBoard!.id },
          query: {
            kind: kindFilter !== 'all' ? (kindFilter as BoardTopicKind) : undefined,
            state: stateFilter !== 'all' ? (stateFilter as BoardTopicState) : undefined,
          },
        },
        signal,
      });
      if (!response.ok || !data) {
        throw new Error(problemMessage(error, `Failed to load topics (HTTP ${response.status}).`));
      }
      return data.items;
    },
  });

  const membersQuery = useQuery<BoardMember[]>({
    queryKey: ['board-members', activeBoard?.id],
    enabled: permissionsLoaded && canRead && Boolean(activeBoard?.id),
    queryFn: async ({ signal }) => {
      const { data, error, response } = await api.GET('/api/v1/boards/{boardId}/members', {
        params: { path: { boardId: activeBoard!.id } },
        signal,
      });
      if (!response.ok || !data) {
        throw new Error(problemMessage(error, `Failed to load board members (HTTP ${response.status}).`));
      }
      return data.items;
    },
  });

  const createBoardMutation = useMutation({
    mutationFn: async () => {
      setErrorBanner(null);
      const slug = newBoardSlug.trim() || newBoardName.trim().toLowerCase().replace(/\s+/g, '-');
      const { data, error, response } = await api.POST('/api/v1/boards', {
        params: { header: { 'Idempotency-Key': createIdempotencyKey('board-create') } },
        body: {
          slug,
          name: newBoardName.trim(),
          description: newBoardDesc.trim() || undefined,
          visibility: newBoardVisibility,
        },
      });
      if (!response.ok || !data) {
        throw new Error(problemMessage(error, `Failed to create board (HTTP ${response.status}).`));
      }
      return data;
    },
    onSuccess: async (created) => {
      setCreateBoardOpen(false);
      setNewBoardSlug('');
      setNewBoardName('');
      setNewBoardDesc('');
      setSelectedBoardId(created.id);
      setFeedback(`Created board ${created.name}.`);
      await queryClient.invalidateQueries({ queryKey: ['boards'] });
    },
    onError: (err) => setErrorBanner(err instanceof Error ? err.message : 'Unable to create board.'),
  });

  const saveSettingsMutation = useMutation({
    mutationFn: async () => {
      if (!activeBoard) throw new Error('No board selected.');
      setErrorBanner(null);
      const { data, error, response } = await api.PATCH('/api/v1/boards/{boardId}', {
        params: {
          path: { boardId: activeBoard.id },
          header: { 'Idempotency-Key': createIdempotencyKey('board-settings') },
        },
        body: {
          posting: editPosting,
          bot_access: editBotAccess,
          moderation: editModeration,
          expected_version: activeBoard.version,
        },
      });
      if (response.status === 409) {
        await queryClient.invalidateQueries({ queryKey: ['boards'] });
        throw new Error(
          problemMessage(
            error,
            'Board settings conflict (409). Reloaded latest board version — retry your change.',
          ),
        );
      }
      if (!response.ok || !data) {
        throw new Error(problemMessage(error, `Failed to update settings (HTTP ${response.status}).`));
      }
      return data;
    },
    onSuccess: async () => {
      setSettingsOpen(false);
      setFeedback('Saved board settings.');
      await queryClient.invalidateQueries({ queryKey: ['boards'] });
    },
    onError: (err) => setErrorBanner(err instanceof Error ? err.message : 'Unable to update board.'),
  });

  const createTopicMutation = useMutation({
    mutationFn: async () => {
      if (!activeBoard) throw new Error('No board selected.');
      setErrorBanner(null);
      const { data, error, response } = await api.POST('/api/v1/boards/{boardId}/topics', {
        params: {
          path: { boardId: activeBoard.id },
          header: { 'Idempotency-Key': createIdempotencyKey('topic-create') },
        },
        body: {
          kind: newTopicKind,
          title: newTopicTitle.trim(),
          body: newTopicBody.trim(),
          for_bot_id:
            newTopicKind === 'task' && isUlid(newTopicForBot)
              ? newTopicForBot.trim()
              : undefined,
        },
      });
      if (!response.ok || !data) {
        throw new Error(problemMessage(error, `Failed to create topic (HTTP ${response.status}).`));
      }
      return data;
    },
    onSuccess: async (created) => {
      setCreateTopicOpen(false);
      setNewTopicTitle('');
      setNewTopicBody('');
      setNewTopicForBot('');
      setFeedback(`Created topic "${created.title}".`);
      await queryClient.invalidateQueries({ queryKey: ['board-topics', activeBoard?.id] });
    },
    onError: (err) => setErrorBanner(err instanceof Error ? err.message : 'Unable to create topic.'),
  });

  const joinMutation = useMutation({
    mutationFn: async () => {
      if (!activeBoard) throw new Error('No board selected.');
      if (!isUlid(joinMemberId)) {
        throw new Error('Member ID must be a valid 26-character ULID.');
      }
      setErrorBanner(null);
      const { data, error, response } = await api.POST('/api/v1/boards/{boardId}/members', {
        params: {
          path: { boardId: activeBoard.id },
          header: { 'Idempotency-Key': createIdempotencyKey('board-join') },
        },
        body: {
          member_kind: joinMemberKind,
          member_id: joinMemberId.trim(),
          mode: 'subscribed',
          notify: 'mentions',
        },
      });
      if (!response.ok || !data) {
        throw new Error(problemMessage(error, `Failed to join board (HTTP ${response.status}).`));
      }
      return { pending: response.status === 202, data };
    },
    onSuccess: async (result) => {
      setFeedback(
        result.pending ? 'Join request sent for approval.' : 'Updated board membership.',
      );
      await queryClient.invalidateQueries({ queryKey: ['board-members', activeBoard?.id] });
    },
    onError: (err) => setErrorBanner(err instanceof Error ? err.message : 'Unable to join board.'),
  });

  const leaveMutation = useMutation({
    mutationFn: async (member: BoardMember) => {
      if (!activeBoard) throw new Error('No board selected.');
      setErrorBanner(null);
      const { error, response } = await api.DELETE(
        '/api/v1/boards/{boardId}/members/{memberKind}/{memberId}',
        {
          params: {
            path: {
              boardId: activeBoard.id,
              memberKind: member.member_kind,
              memberId: member.member_id,
            },
            header: { 'Idempotency-Key': createIdempotencyKey('board-leave') },
          },
        },
      );
      if (!response.ok) {
        throw new Error(problemMessage(error, `Failed to leave board (HTTP ${response.status}).`));
      }
    },
    onSuccess: async () => {
      setLeaveTarget(null);
      setFeedback('Removed board member.');
      await queryClient.invalidateQueries({ queryKey: ['board-members', activeBoard?.id] });
    },
    onError: (err) => setErrorBanner(err instanceof Error ? err.message : 'Unable to leave board.'),
  });

  const subscriptionMutation = useMutation({
    mutationFn: async ({
      member,
      mode,
      notify,
    }: {
      member: BoardMember;
      mode: BoardMemberMode;
      notify: BoardNotifyLevel;
    }) => {
      if (!activeBoard) throw new Error('No board selected.');
      setErrorBanner(null);
      const { data, error, response } = await api.PUT(
        '/api/v1/boards/{boardId}/members/{memberKind}/{memberId}/subscription',
        {
          params: {
            path: {
              boardId: activeBoard.id,
              memberKind: member.member_kind,
              memberId: member.member_id,
            },
            header: { 'Idempotency-Key': createIdempotencyKey('board-sub') },
          },
          body: { mode, notify },
        },
      );
      if (!response.ok || !data) {
        throw new Error(
          problemMessage(error, `Failed to update subscription (HTTP ${response.status}).`),
        );
      }
      return data;
    },
    onSuccess: async () => {
      setFeedback('Updated subscription preference.');
      await queryClient.invalidateQueries({ queryKey: ['board-members', activeBoard?.id] });
    },
    onError: (err) =>
      setErrorBanner(err instanceof Error ? err.message : 'Unable to update subscription.'),
  });

  const groupedBoards = useMemo(() => {
    const groups = new Map<BoardTier, Board[]>();
    for (const tier of TIER_ORDER) {
      groups.set(tier, []);
    }
    for (const board of boards) {
      const list = groups.get(board.tier) ?? [];
      list.push(board);
      groups.set(board.tier, list);
    }
    return TIER_ORDER.map((tier) => ({ tier, items: groups.get(tier) ?? [] })).filter(
      (g) => g.items.length > 0,
    );
  }, [boards]);

  if (!permissionsLoaded) {
    return (
      <section data-testid="screen-boards" className="space-y-4">
        <ScreenState state="loading" />
      </section>
    );
  }

  if (!canRead) {
    return (
      <section data-testid="screen-boards" className="space-y-4">
        <div data-testid="shell-forbidden">
          <ScreenState state="error" errorMessage="You do not have permission to view boards." />
        </div>
      </section>
    );
  }

  let lifecycle: ScreenLifecycleState = 'ready';
  if (!online && boards.length === 0) {
    lifecycle = 'offline';
  } else if (boardsQuery.isPending) {
    lifecycle = 'loading';
  } else if (boardsQuery.isError) {
    lifecycle = !online ? 'offline' : 'error';
  } else if (boards.length === 0) {
    lifecycle = 'empty';
  }

  const topics = topicsQuery.data ?? [];
  const members = membersQuery.data ?? [];

  return (
    <section data-testid="screen-boards" className="space-y-4">
      <header className="flex flex-wrap items-start justify-between gap-3">
        <div>
          <h1 className="m-0 text-xl font-semibold">Message Boards</h1>
          <p className="mt-1 text-sm" style={{ color: 'var(--hugo-ink-secondary)' }}>
            Account-wide, org-wide, and community boards for people and bots.
          </p>
        </div>
        <div className="flex flex-wrap items-center gap-2">
          <StatusPill tone={online ? 'ok' : 'warn'} label={online ? 'Ready' : 'Offline'} />
          <Button
            data-testid="board-discover-toggle"
            variant={discover ? 'primary' : 'outline'}
            size="sm"
            onClick={() => setDiscover((prev) => !prev)}
          >
            {discover ? 'Showing discoverable boards' : 'Discover boards'}
          </Button>
          {canAdmin && (
            <Button
              data-testid="board-create"
              variant="primary"
              size="sm"
              onClick={() => setCreateBoardOpen((prev) => !prev)}
            >
              Create community board
            </Button>
          )}
        </div>
      </header>

      {feedback && (
        <div
          role="status"
          className="border px-3 py-2 text-sm"
          style={{
            borderColor: 'var(--hugo-status-ok)',
            backgroundColor: 'var(--hugo-status-ok-surface)',
            borderRadius: 'var(--hugo-radius-md)',
          }}
        >
          {feedback}
        </div>
      )}

      {errorBanner && (
        <div
          role="alert"
          data-testid="boards-error-banner"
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

      {canAdmin && createBoardOpen && (
        <Card data-testid="board-create-form">
          <CardHeader>
            <CardTitle>Create Community Board</CardTitle>
          </CardHeader>
          <CardContent className="space-y-3">
            <div className="grid grid-cols-1 gap-3 sm:grid-cols-2">
              <Input
                aria-label="Board name"
                placeholder="Board name (e.g. Ops)"
                value={newBoardName}
                onChange={(e) => setNewBoardName(e.target.value)}
              />
              <Input
                aria-label="Board slug"
                placeholder="Slug (e.g. ops)"
                value={newBoardSlug}
                onChange={(e) => setNewBoardSlug(e.target.value)}
              />
            </div>
            <Input
              aria-label="Board description"
              placeholder="Description"
              value={newBoardDesc}
              onChange={(e) => setNewBoardDesc(e.target.value)}
            />
            <div className="flex flex-wrap items-center gap-2">
              <select
                data-testid="board-create-visibility"
                aria-label="Board visibility"
                value={newBoardVisibility}
                onChange={(e) => setNewBoardVisibility(e.target.value as BoardVisibility)}
                className="border px-3.5 py-1.5 text-xs"
                style={{
                  borderColor: 'var(--hugo-fill-border-strong)',
                  backgroundColor: 'var(--hugo-fill-control)',
                  color: 'var(--hugo-ink-primary)',
                  borderRadius: 'var(--hugo-radius-sm)',
                }}
              >
                <option value="account">Account</option>
                <option value="public">Public</option>
                <option value="invite">Invite only</option>
              </select>
              <Button
                data-testid="board-create-submit"
                variant="primary"
                size="sm"
                disabled={!newBoardName.trim() || createBoardMutation.isPending}
                onClick={() => createBoardMutation.mutate()}
              >
                Save board
              </Button>
              <Button variant="ghost" size="sm" onClick={() => setCreateBoardOpen(false)}>
                Cancel
              </Button>
            </div>
          </CardContent>
        </Card>
      )}

      <ScreenState
        state={lifecycle}
        emptyTitle="No message boards yet"
        emptyDescription="Create a community board or switch on Discover boards."
        errorMessage={boardsQuery.error instanceof Error ? boardsQuery.error.message : 'Unable to load boards.'}
        onRetry={() => void boardsQuery.refetch()}
      >
        <div className="grid grid-cols-1 gap-4 lg:grid-cols-3">
          {/* Boards list grouped by tier */}
          <Card className="lg:col-span-1">
            <CardHeader>
              <CardTitle>Boards</CardTitle>
              <CardDescription>Grouped by tier</CardDescription>
            </CardHeader>
            <CardContent className="space-y-4">
              {groupedBoards.map((group) => (
                <div key={group.tier} className="space-y-1.5">
                  <div className="flex items-center justify-between">
                    <StatusPill tone="info" label={tierLabel(group.tier)} />
                    <span className="text-xs" style={{ color: 'var(--hugo-ink-muted)' }}>
                      {group.items.length}
                    </span>
                  </div>
                  <ul className="m-0 list-none space-y-1 p-0">
                    {group.items.map((board) => {
                      const isSelected = activeBoard?.id === board.id;
                      return (
                        <li key={board.id}>
                          <button
                            type="button"
                            data-testid="board-row"
                            data-board-id={board.id}
                            aria-current={isSelected ? 'true' : undefined}
                            onClick={() => {
                              setSelectedBoardId(board.id);
                              setEditPosting(board.posting ?? 'members');
                              setEditBotAccess(board.bot_access ?? 'read_post');
                              setEditModeration(board.moderation ?? 'none');
                              setSettingsOpen(false);
                            }}
                            className="hugo-focus-ring hugo-transition flex w-full cursor-pointer items-center justify-between gap-2 border px-3 py-2 text-left text-sm"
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
                            <span className="font-medium">{board.name}</span>
                            <StatusPill tone="idle" label={board.visibility ?? 'account'} />
                          </button>
                        </li>
                      );
                    })}
                  </ul>
                </div>
              ))}
            </CardContent>
          </Card>

          {/* Selected board topics & membership */}
          <div className="space-y-4 lg:col-span-2">
            {activeBoard && (
              <>
                <Card>
                  <CardHeader>
                    <div className="flex flex-wrap items-start justify-between gap-2">
                      <div>
                        <CardTitle>{activeBoard.name}</CardTitle>
                        <CardDescription>
                          {activeBoard.description || `Tier: ${tierLabel(activeBoard.tier)}`}
                        </CardDescription>
                      </div>
                      <div className="flex flex-wrap items-center gap-2">
                        <StatusPill tone="info" label={tierLabel(activeBoard.tier)} />
                        {canWrite && (
                          <Button
                            data-testid="board-topic-new"
                            variant="primary"
                            size="sm"
                            onClick={() => setCreateTopicOpen((prev) => !prev)}
                          >
                            New topic
                          </Button>
                        )}
                        {canAdmin && (
                          <Button
                            variant="outline"
                            size="sm"
                            onClick={() => {
                              setEditPosting(activeBoard.posting ?? 'members');
                              setEditBotAccess(activeBoard.bot_access ?? 'read_post');
                              setEditModeration(activeBoard.moderation ?? 'none');
                              setSettingsOpen((prev) => !prev);
                            }}
                          >
                            Settings
                          </Button>
                        )}
                      </div>
                    </div>
                  </CardHeader>

                  <CardContent className="space-y-4">
                    {canAdmin && settingsOpen && (
                      <div
                        data-testid="board-settings-panel"
                        className="space-y-3 border p-3"
                        style={{
                          borderColor: 'var(--hugo-fill-border-strong)',
                          borderRadius: 'var(--hugo-radius-md)',
                        }}
                      >
                        <div className="grid grid-cols-1 gap-2 sm:grid-cols-3">
                          <label className="space-y-1 text-xs">
                            <span>Posting</span>
                            <select
                              data-testid="board-settings-posting"
                              aria-label="Posting policy"
                              value={editPosting}
                              onChange={(e) => setEditPosting(e.target.value as BoardPosting)}
                              className="w-full border px-3.5 py-1.5 text-xs"
                            >
                              <option value="members">Members</option>
                              <option value="bots_and_members">Bots and members</option>
                              <option value="moderators">Moderators only</option>
                            </select>
                          </label>
                          <label className="space-y-1 text-xs">
                            <span>Bot access</span>
                            <select
                              data-testid="board-settings-bot-access"
                              aria-label="Bot access policy"
                              value={editBotAccess}
                              onChange={(e) => setEditBotAccess(e.target.value as BoardBotAccess)}
                              className="w-full border px-3.5 py-1.5 text-xs"
                            >
                              <option value="read_post">Read &amp; post</option>
                              <option value="read_post_with_approval">Read &amp; post with approval</option>
                              <option value="read">Read only</option>
                              <option value="none">None</option>
                            </select>
                          </label>
                          <label className="space-y-1 text-xs">
                            <span>Moderation</span>
                            <select
                              data-testid="board-settings-moderation"
                              aria-label="Moderation policy"
                              value={editModeration}
                              onChange={(e) =>
                                setEditModeration(e.target.value as BoardModeration)
                              }
                              className="w-full border px-3.5 py-1.5 text-xs"
                            >
                              <option value="none">None</option>
                              <option value="pre">Pre-moderate</option>
                              <option value="post">Post-moderate</option>
                            </select>
                          </label>
                        </div>
                        <Button
                          data-testid="board-settings-save"
                          variant="primary"
                          size="sm"
                          disabled={saveSettingsMutation.isPending}
                          onClick={() => saveSettingsMutation.mutate()}
                        >
                          Save settings
                        </Button>
                      </div>
                    )}

                    {canWrite && createTopicOpen && (
                      <div
                        data-testid="board-topic-form"
                        className="space-y-2 border p-3"
                        style={{
                          borderColor: 'var(--hugo-fill-border-strong)',
                          borderRadius: 'var(--hugo-radius-md)',
                        }}
                      >
                        <div className="flex flex-wrap gap-2">
                          <select
                            aria-label="Topic kind"
                            value={newTopicKind}
                            onChange={(e) => setNewTopicKind(e.target.value as BoardTopicKind)}
                            className="border px-3.5 py-1.5 text-xs"
                          >
                            {TOPIC_KINDS.map((kind) => (
                              <option key={kind} value={kind}>
                                {kind}
                              </option>
                            ))}
                          </select>
                          <Input
                            aria-label="Topic title"
                            placeholder="Topic title"
                            value={newTopicTitle}
                            onChange={(e) => setNewTopicTitle(e.target.value)}
                            className="flex-1"
                          />
                        </div>
                        {newTopicKind === 'task' && (
                          <select
                            aria-label="Assign to bot"
                            value={newTopicForBot}
                            onChange={(e) => setNewTopicForBot(e.target.value)}
                            className="w-full border px-3.5 py-1.5 text-xs"
                          >
                            <option value="">Unassigned (any eligible bot)</option>
                            {bots.map((bot) => (
                              <option key={bot.id} value={bot.id}>
                                {bot.name} ({bot.address ?? bot.handle ?? bot.id})
                              </option>
                            ))}
                          </select>
                        )}
                        <textarea
                          aria-label="Topic body"
                          rows={3}
                          placeholder="Write your topic body..."
                          value={newTopicBody}
                          onChange={(e) => setNewTopicBody(e.target.value)}
                          className="w-full border p-2 text-sm"
                          style={{
                            borderColor: 'var(--hugo-fill-border-strong)',
                            backgroundColor: 'var(--hugo-fill-control)',
                            color: 'var(--hugo-ink-primary)',
                            borderRadius: 'var(--hugo-radius-sm)',
                          }}
                        />
                        <div className="flex gap-2">
                          <Button
                            data-testid="board-topic-submit"
                            variant="primary"
                            size="sm"
                            disabled={
                              !newTopicTitle.trim() ||
                              !newTopicBody.trim() ||
                              createTopicMutation.isPending
                            }
                            onClick={() => createTopicMutation.mutate()}
                          >
                            Post topic
                          </Button>
                          <Button variant="ghost" size="sm" onClick={() => setCreateTopicOpen(false)}>
                            Cancel
                          </Button>
                        </div>
                      </div>
                    )}

                    {/* Filter bar */}
                    <div
                      data-testid="board-topic-filter"
                      className="flex flex-wrap items-center gap-2 text-xs"
                    >
                      <label className="flex items-center gap-1.5">
                        <span>Kind</span>
                        <select
                          aria-label="Filter by topic kind"
                          value={kindFilter}
                          onChange={(e) => setKindFilter(e.target.value)}
                          className="border px-3.5 py-1.5 text-xs"
                        >
                          <option value="all">All kinds</option>
                          {TOPIC_KINDS.map((kind) => (
                            <option key={kind} value={kind}>
                              {kind}
                            </option>
                          ))}
                        </select>
                      </label>
                      <label className="flex items-center gap-1.5">
                        <span>State</span>
                        <select
                          aria-label="Filter by topic state"
                          value={stateFilter}
                          onChange={(e) => setStateFilter(e.target.value)}
                          className="border px-3.5 py-1.5 text-xs"
                        >
                          <option value="all">All states</option>
                          <option value="open">Open</option>
                          <option value="answered">Answered</option>
                          <option value="waiting">Waiting</option>
                          <option value="ready">Ready</option>
                          <option value="working">Claimed</option>
                          <option value="needs_person">Needs Person</option>
                          <option value="done">Done</option>
                          <option value="closed">Closed</option>
                        </select>
                      </label>
                    </div>

                    {/* Topics list with explicit empty state including create-topic action */}
                    {topicsQuery.isPending ? (
                      <ScreenState state="loading" />
                    ) : topicsQuery.isError ? (
                      <ScreenState
                        state="error"
                        errorMessage={
                          topicsQuery.error instanceof Error
                            ? topicsQuery.error.message
                            : 'Failed to load topics.'
                        }
                        onRetry={() => void topicsQuery.refetch()}
                      />
                    ) : topics.length === 0 ? (
                      <div data-testid="board-topics-empty" className="space-y-3">
                        <ScreenState
                          state="empty"
                          emptyTitle="No topics on this board yet"
                          emptyDescription="Start a discussion, ask a question, or post a task."
                        />
                        {canWrite && (
                          <Button
                            data-testid="board-empty-topic-new"
                            variant="primary"
                            size="sm"
                            onClick={() => setCreateTopicOpen(true)}
                          >
                            Create first topic
                          </Button>
                        )}
                      </div>
                    ) : (
                      <ul className="m-0 list-none space-y-2 p-0">
                        {topics.map((topic) => (
                          <li key={topic.id}>
                            <button
                              type="button"
                              data-testid="board-topic-row"
                              data-topic-id={topic.id}
                              onClick={() => {
                                if (onNavigateTopic) {
                                  onNavigateTopic(activeBoard.id, topic.id);
                                } else if (typeof window !== 'undefined') {
                                  window.history.pushState(
                                    {},
                                    '',
                                    `/boards/${activeBoard.id}/topics/${topic.id}`,
                                  );
                                  window.dispatchEvent(new PopStateEvent('popstate'));
                                }
                              }}
                              className="hugo-focus-ring hugo-transition flex w-full cursor-pointer flex-wrap items-center justify-between gap-2 border p-3 text-left"
                              style={{
                                borderColor: 'var(--hugo-fill-border)',
                                borderRadius: 'var(--hugo-radius-md)',
                              }}
                            >
                              <div className="space-y-1">
                                <div className="flex flex-wrap items-center gap-2">
                                  <StatusPill tone="info" label={topic.kind} />
                                  <StatusPill tone="ok" label={topicStateLabel(topic.state)} />
                                  {topic.pinned && <StatusPill tone="warn" label="Pinned" />}
                                  {topic.locked && <StatusPill tone="warn" label="Locked" />}
                                </div>
                                <div className="font-medium">{topic.title}</div>
                              </div>
                              <div className="text-xs" style={{ color: 'var(--hugo-ink-secondary)' }}>
                                {topic.author_address ?? topic.author_id ?? 'member'} ·{' '}
                                {topic.reply_count ?? 0} replies
                              </div>
                            </button>
                          </li>
                        ))}
                      </ul>
                    )}
                  </CardContent>
                </Card>

                {/* Membership & subscriptions */}
                <Card>
                  <CardHeader>
                    <CardTitle>Members &amp; Subscriptions</CardTitle>
                    <CardDescription>Join, leave, or tune notification modes</CardDescription>
                  </CardHeader>
                  <CardContent className="space-y-3">
                    {canWrite && (
                      <div className="flex flex-wrap items-center gap-2">
                        <select
                          aria-label="Member kind"
                          value={joinMemberKind}
                          onChange={(e) => {
                            const nextKind = e.target.value as 'user' | 'bot';
                            setJoinMemberKind(nextKind);
                            if (nextKind === 'user') {
                              setJoinMemberId(auth.user?.id ?? '');
                            } else {
                              setJoinMemberId(bots[0]?.id ?? '');
                            }
                          }}
                          className="border px-3.5 py-1.5 text-xs"
                        >
                          <option value="user">User</option>
                          <option value="bot">Bot</option>
                        </select>
                        {joinMemberKind === 'bot' ? (
                          <select
                            aria-label="Member ID"
                            data-testid="board-join-bot-select"
                            value={joinMemberId}
                            onChange={(e) => setJoinMemberId(e.target.value)}
                            className="border px-3.5 py-1.5 text-xs"
                          >
                            <option value="">Select bot…</option>
                            {bots.map((bot) => (
                              <option key={bot.id} value={bot.id}>
                                {bot.name} ({bot.address ?? bot.handle ?? bot.id})
                              </option>
                            ))}
                          </select>
                        ) : (
                          <Input
                            aria-label="Member ID"
                            placeholder="User ULID"
                            value={joinMemberId}
                            onChange={(e) => setJoinMemberId(e.target.value)}
                            className="w-60"
                          />
                        )}
                        <Button
                          data-testid="board-join"
                          variant="outline"
                          size="sm"
                          disabled={!isUlid(joinMemberId) || joinMutation.isPending}
                          onClick={() => joinMutation.mutate()}
                        >
                          Join / Add member
                        </Button>
                      </div>
                    )}

                    <ul className="m-0 list-none space-y-2 p-0">
                      {members.map((member) => {
                        const matchedBot =
                          member.member_kind === 'bot'
                            ? bots.find((b) => b.id === member.member_id)
                            : undefined;
                        const memberDisplayName = matchedBot
                          ? matchedBot.name
                          : member.member_kind === 'user' && member.member_id === auth.user?.id
                            ? auth.user?.name || auth.user?.email
                            : undefined;
                        return (
                          <li
                            key={`${member.member_kind}-${member.member_id}`}
                            className="flex flex-wrap items-center justify-between gap-2 border p-2.5 text-sm"
                            style={{
                              borderColor: 'var(--hugo-fill-border)',
                              borderRadius: 'var(--hugo-radius-sm)',
                            }}
                          >
                            <div className="flex items-center gap-2">
                              <StatusPill tone="idle" label={member.member_kind} />
                              <EntityLabel
                                id={member.member_id}
                                displayName={memberDisplayName}
                                fallbackLabel={
                                  member.member_kind === 'bot' ? 'Bot member' : 'Workspace member'
                                }
                                testId={`board-member-label-${member.member_id}`}
                              />
                            </div>
                            <div className="flex flex-wrap items-center gap-2">
                              <select
                                data-testid="board-member-subscription"
                                aria-label={`Subscription for ${memberDisplayName ?? member.member_id}`}
                                disabled={!canWrite}
                                value={member.mode}
                                onChange={(e) =>
                                  subscriptionMutation.mutate({
                                    member,
                                    mode: e.target.value as BoardMemberMode,
                                    notify: member.notify ?? 'mentions',
                                  })
                                }
                                className="border px-3 py-1.5 text-xs"
                              >
                                <option value="subscribed">Subscribed</option>
                                <option value="digest">Digest</option>
                                <option value="muted">Muted</option>
                              </select>
                              {canWrite && (
                                <Button
                                  data-testid="board-leave"
                                  variant="danger"
                                  size="sm"
                                  onClick={() => setLeaveTarget(member)}
                                >
                                  Leave
                                </Button>
                              )}
                            </div>
                          </li>
                        );
                      })}
                    </ul>
                  </CardContent>
                </Card>
              </>
            )}
          </div>
        </div>
      </ScreenState>

      <DialogRoot open={leaveTarget !== null} onOpenChange={(open) => !open && setLeaveTarget(null)}>
        <DialogContent
          title="Leave board?"
          description={
            leaveTarget
              ? `Remove ${leaveTarget.member_kind} ${leaveTarget.member_id} from ${activeBoard?.name ?? 'this board'}?`
              : undefined
          }
          data-testid="board-leave-dialog"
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
              data-testid="board-leave-confirm"
              variant="danger"
              size="sm"
              disabled={leaveMutation.isPending}
              onClick={() => {
                if (leaveTarget) leaveMutation.mutate(leaveTarget);
              }}
            >
              Confirm leave
            </Button>
          </div>
        </DialogContent>
      </DialogRoot>
    </section>
  );
}
