import { useRef, useState } from 'react';
import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query';
import type { components } from '@hugo/api-client-ts';
import {
  Button,
  Card,
  CardContent,
  CardDescription,
  CardHeader,
  CardTitle,
  EntityLabel,
  Input,
  ScreenState,
  StatusPill,
  type ScreenLifecycleState,
} from '../../components/ui';
import { createIdempotencyKey, useApiClient } from '../../app/api';
import { useOnlineStatus, usePermissions } from '../../app/auth';
import { downloadAttachmentBlob, uploadBlob } from '../../lib/blobs';
import { topicStateLabel } from './BoardsScreen';

type BoardTopic = components['schemas']['BoardTopic'];
type BoardTopicState = components['schemas']['BoardTopicState'];
type BoardPost = components['schemas']['BoardPost'];
type BoardPostDelivery = components['schemas']['BoardPostDelivery'];
type AddressDirectoryEntry = components['schemas']['AddressDirectoryEntry'];

function deliveryLabel(delivery?: BoardPostDelivery): string {
  switch (delivery) {
    case 'delivered':
    case undefined:
      return 'Delivered';
    case 'pending_moderation':
      return 'Pending moderation';
    case 'hidden':
      return 'Hidden';
    case 'suppressed_rate':
      return 'Suppressed (rate limit)';
    case 'suppressed_in_a_row':
      return 'Suppressed (in-a-row cap)';
    case 'suppressed_loop':
      return 'Suppressed (loop)';
    case 'held_peer_policy':
      return 'Held (peer policy)';
    case 'refused_peer_policy':
      return 'Refused (peer policy)';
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

export interface BoardTopicScreenProps {
  boardId: string;
  topicId: string;
}

export function BoardTopicScreen({ boardId, topicId }: BoardTopicScreenProps) {
  const api = useApiClient();
  const queryClient = useQueryClient();
  const online = useOnlineStatus();
  const { permissionsLoaded, hasPermission } = usePermissions();

  const canRead = hasPermission('board', 'read');
  const canWrite = hasPermission('board', 'write');
  const canAdmin = hasPermission('board', 'admin');
  const canReadAttachment = hasPermission('attachment', 'read');
  const canWriteAttachment = hasPermission('attachment', 'write');
  const canWriteBlob = hasPermission('blob', 'write');

  const composerRef = useRef<HTMLTextAreaElement | null>(null);
  const fileInputRef = useRef<HTMLInputElement | null>(null);
  const [composerBody, setComposerBody] = useState<string>('');
  const [replyToPostId, setReplyToPostId] = useState<string | null>(null);
  const [attachedIds, setAttachedIds] = useState<string[]>([]);
  const [selectedFile, setSelectedFile] = useState<File | null>(null);
  const [claimBotId, setClaimBotId] = useState<string>('');
  const [selectedTaskState, setSelectedTaskState] = useState<BoardTopicState>('working');
  const [errorBanner, setErrorBanner] = useState<string | null>(null);
  const [statusBanner, setStatusBanner] = useState<string | null>(null);

  const topicQuery = useQuery<BoardTopic>({
    queryKey: ['board-topic', boardId, topicId],
    enabled: permissionsLoaded && canRead,
    queryFn: async ({ signal }) => {
      const { data, error, response } = await api.GET('/api/v1/boards/{boardId}/topics/{topicId}', {
        params: { path: { boardId, topicId } },
        signal,
      });
      if (!response.ok || !data) {
        throw new Error(problemMessage(error, `Failed to load topic (HTTP ${response.status}).`));
      }
      return data;
    },
  });

  const postsQuery = useQuery<BoardPost[]>({
    queryKey: ['board-posts', boardId, topicId],
    enabled: permissionsLoaded && canRead,
    queryFn: async ({ signal }) => {
      const { data, error, response } = await api.GET(
        '/api/v1/boards/{boardId}/topics/{topicId}/posts',
        {
          params: { path: { boardId, topicId } },
          signal,
        },
      );
      if (!response.ok || !data) {
        throw new Error(problemMessage(error, `Failed to load posts (HTTP ${response.status}).`));
      }
      return data.items;
    },
  });

  const directoryQuery = useQuery<AddressDirectoryEntry[]>({
    queryKey: ['address-directory'],
    enabled: permissionsLoaded && canRead && canWrite,
    queryFn: async ({ signal }) => {
      const { data, response } = await api.GET('/api/v1/addresses', { signal });
      if (!response.ok || !data) return [];
      return data.items;
    },
  });

  const createPostMutation = useMutation({
    mutationFn: async () => {
      setErrorBanner(null);
      setStatusBanner(null);
      const { data, error, response } = await api.POST(
        '/api/v1/boards/{boardId}/topics/{topicId}/posts',
        {
          params: {
            path: { boardId, topicId },
            header: { 'Idempotency-Key': createIdempotencyKey('board-post') },
          },
          body: {
            body: composerBody.trim(),
            reply_to_post_id: replyToPostId ?? undefined,
            attachment_ids: attachedIds.length > 0 ? attachedIds : undefined,
          },
        },
      );
      if (!response.ok || !data) {
        throw new Error(problemMessage(error, `Failed to send post (HTTP ${response.status}).`));
      }
      return data;
    },
    onSuccess: async (post) => {
      setComposerBody('');
      setReplyToPostId(null);
      setAttachedIds([]);
      setStatusBanner(`Reply posted (${deliveryLabel(post.delivery)}).`);
      await queryClient.invalidateQueries({ queryKey: ['board-posts', boardId, topicId] });
    },
    onError: (err) => setErrorBanner(err instanceof Error ? err.message : 'Unable to send reply.'),
  });

  const attachMutation = useMutation({
    mutationFn: async () => {
      setErrorBanner(null);
      const conversationId = topicQuery.data?.conversation_id;
      if (!conversationId) {
        throw new Error('Topic has no backing conversation for attachments.');
      }
      if (!selectedFile) {
        throw new Error('Choose a file to attach first.');
      }
      const uploaded = await uploadBlob(api, selectedFile);
      const { data, error, response } = await api.POST(
        '/api/v1/conversations/{conversationId}/attachments',
        {
          params: {
            path: { conversationId },
            header: { 'Idempotency-Key': createIdempotencyKey('board-attach') },
          },
          body: {
            sha256: uploaded.sha256,
            filename: uploaded.filename,
            mime_type: uploaded.mime_type,
            size_bytes: uploaded.size_bytes,
            role: 'input',
          },
        },
      );
      if (!response.ok || !data) {
        throw new Error(problemMessage(error, `Failed to attach file (HTTP ${response.status}).`));
      }
      return data;
    },
    onSuccess: (att) => {
      setAttachedIds((prev) => [...prev, att.id]);
      setSelectedFile(null);
      if (fileInputRef.current) {
        fileInputRef.current.value = '';
      }
      setStatusBanner(`Attached ${att.filename}.`);
    },
    onError: (err) => setErrorBanner(err instanceof Error ? err.message : 'Unable to attach file.'),
  });

  const downloadAttachmentMutation = useMutation({
    mutationFn: async ({ attachmentId, filename }: { attachmentId: string; filename: string }) => {
      setErrorBanner(null);
      await downloadAttachmentBlob(api, attachmentId, filename);
      return filename;
    },
    onSuccess: (filename) => setStatusBanner(`Downloaded attachment ${filename}.`),
    onError: (err) => setErrorBanner(err instanceof Error ? err.message : 'Download failed.'),
  });

  const updateTopicMutation = useMutation({
    mutationFn: async (body: components['schemas']['BoardTopicUpdateRequest']) => {
      setErrorBanner(null);
      setStatusBanner(null);
      const { data, error, response } = await api.PATCH(
        '/api/v1/boards/{boardId}/topics/{topicId}',
        {
          params: {
            path: { boardId, topicId },
            header: { 'Idempotency-Key': createIdempotencyKey('topic-update') },
          },
          body,
        },
      );
      if (!response.ok || !data) {
        throw new Error(
          problemMessage(
            error,
            response.status === 409
              ? 'State transition refused by server (409 conflict).'
              : `Failed to update topic (HTTP ${response.status}).`,
          ),
        );
      }
      return data;
    },
    onSuccess: async (updated) => {
      queryClient.setQueryData(['board-topic', boardId, topicId], updated);
      setStatusBanner(`Topic state updated to ${topicStateLabel(updated.state)}.`);
      await queryClient.invalidateQueries({ queryKey: ['board-topic', boardId, topicId] });
    },
    onError: (err) => setErrorBanner(err instanceof Error ? err.message : 'Topic update failed.'),
  });

  const moderateTopicMutation = useMutation({
    mutationFn: async (action: 'pin' | 'unpin' | 'lock' | 'unlock') => {
      setErrorBanner(null);
      const { data, error, response } = await api.POST(
        '/api/v1/boards/{boardId}/topics/{topicId}/moderate',
        {
          params: {
            path: { boardId, topicId },
            header: { 'Idempotency-Key': createIdempotencyKey('topic-mod') },
          },
          body: { action },
        },
      );
      if (!response.ok || !data) {
        throw new Error(problemMessage(error, `Moderation failed (HTTP ${response.status}).`));
      }
      return data;
    },
    onSuccess: async (updated) => {
      queryClient.setQueryData(['board-topic', boardId, topicId], updated);
      setStatusBanner('Topic moderation applied.');
      await queryClient.invalidateQueries({ queryKey: ['board-topic', boardId, topicId] });
    },
    onError: (err) => setErrorBanner(err instanceof Error ? err.message : 'Moderation failed.'),
  });

  const moderatePostMutation = useMutation({
    mutationFn: async ({ postId, action }: { postId: string; action: 'approve' | 'hide' | 'unhide' }) => {
      setErrorBanner(null);
      const { data, error, response } = await api.POST(
        '/api/v1/boards/{boardId}/posts/{postId}/moderate',
        {
          params: {
            path: { boardId, postId },
            header: { 'Idempotency-Key': createIdempotencyKey('post-mod') },
          },
          body: { action },
        },
      );
      if (!response.ok || !data) {
        throw new Error(problemMessage(error, `Post moderation failed (HTTP ${response.status}).`));
      }
      return data;
    },
    onSuccess: async () => {
      setStatusBanner('Post moderation updated.');
      await queryClient.invalidateQueries({ queryKey: ['board-posts', boardId, topicId] });
    },
    onError: (err) => setErrorBanner(err instanceof Error ? err.message : 'Post moderation failed.'),
  });

  if (!permissionsLoaded) {
    return (
      <section data-testid="screen-board-topic" className="space-y-4">
        <ScreenState state="loading" />
      </section>
    );
  }

  if (!canRead) {
    return (
      <section data-testid="screen-board-topic" className="space-y-4">
        <div data-testid="shell-forbidden">
          <ScreenState state="error" errorMessage="You do not have permission to view this topic." />
        </div>
      </section>
    );
  }

  let lifecycle: ScreenLifecycleState = 'ready';
  if (!online && !topicQuery.data) {
    lifecycle = 'offline';
  } else if (topicQuery.isPending) {
    lifecycle = 'loading';
  } else if (topicQuery.isError) {
    lifecycle = !online ? 'offline' : 'error';
  } else if (!topicQuery.data) {
    lifecycle = 'empty';
  }

  const topic = topicQuery.data;
  const posts = postsQuery.data ?? [];
  const canUploadAttachments = canWriteAttachment && canWriteBlob;

  return (
    <section data-testid="screen-board-topic" className="space-y-4">
      <ScreenState
        state={lifecycle}
        emptyTitle="Topic not found"
        errorMessage={topicQuery.error instanceof Error ? topicQuery.error.message : 'Unable to load topic.'}
        onRetry={() => void topicQuery.refetch()}
      >
        {topic && (
          <div className="space-y-4">
            <Card>
              <CardHeader>
                <div className="flex flex-wrap items-start justify-between gap-3">
                  <div className="space-y-1.5">
                    <div className="flex flex-wrap items-center gap-2">
                      <StatusPill tone="info" label={topic.kind} />
                      <StatusPill
                        data-testid="board-topic-state-pill"
                        tone="ok"
                        label={topicStateLabel(topic.state)}
                      />
                      {topic.pinned && <StatusPill tone="warn" label="Pinned" />}
                      {topic.locked && <StatusPill tone="warn" label="Locked" />}
                    </div>
                    <CardTitle>{topic.title}</CardTitle>
                    <CardDescription>
                      Board: {boardId} · Author: {topic.author_address ?? topic.author_id ?? 'member'}
                      {topic.for_bot_id ? ` · For: ${topic.for_bot_id}` : ''}
                    </CardDescription>
                  </div>
                  <div className="flex flex-wrap items-center gap-2">
                    {canAdmin && (
                      <Button
                        data-testid="board-topic-pin"
                        variant="outline"
                        size="sm"
                        onClick={() =>
                          moderateTopicMutation.mutate(topic.pinned ? 'unpin' : 'pin')
                        }
                      >
                        {topic.pinned ? 'Unpin topic' : 'Pin topic'}
                      </Button>
                    )}
                    {canAdmin && (
                      <Button
                        data-testid="board-topic-lock"
                        variant="outline"
                        size="sm"
                        onClick={() =>
                          moderateTopicMutation.mutate(topic.locked ? 'unlock' : 'lock')
                        }
                      >
                        {topic.locked ? 'Unlock' : 'Lock'}
                      </Button>
                    )}
                  </div>
                </div>
              </CardHeader>

              {topic.kind === 'task' && canWrite && (
                <CardContent className="flex flex-wrap items-center gap-2 border-t pt-3">
                  <Input
                    aria-label="Claim for bot"
                    value={claimBotId}
                    onChange={(e) => setClaimBotId(e.target.value)}
                    placeholder="Bot handle"
                    className="w-40"
                  />
                  <select
                    aria-label="Task state"
                    value={selectedTaskState}
                    onChange={(e) => setSelectedTaskState(e.target.value as BoardTopicState)}
                    className="border px-3.5 py-1.5 text-xs"
                  >
                    <option value="working">Claimed</option>
                    <option value="ready">Ready</option>
                    <option value="waiting">Waiting</option>
                    <option value="needs_person">Needs Person</option>
                    <option value="done">Done</option>
                    <option value="failed">Failed</option>
                    <option value="cancelled">Cancelled</option>
                  </select>
                  <Button
                    data-testid="board-topic-state"
                    variant="primary"
                    size="sm"
                    disabled={updateTopicMutation.isPending}
                    onClick={() =>
                      updateTopicMutation.mutate({
                        state: selectedTaskState,
                        result:
                          selectedTaskState === 'working' && claimBotId.trim()
                            ? `claimed:${claimBotId.trim()}`
                            : undefined,
                        expected_version: topic.version,
                      })
                    }
                  >
                    {selectedTaskState === 'working'
                      ? `Claim for ${claimBotId.trim() || 'bot'}`
                      : `Move to ${topicStateLabel(selectedTaskState)}`}
                  </Button>
                </CardContent>
              )}
            </Card>

            {statusBanner && (
              <div
                role="status"
                className="border px-3 py-2 text-sm"
                style={{
                  borderColor: 'var(--hugo-status-ok)',
                  backgroundColor: 'var(--hugo-status-ok-surface)',
                  borderRadius: 'var(--hugo-radius-md)',
                }}
              >
                {statusBanner}
              </div>
            )}

            {errorBanner && (
              <div
                role="alert"
                data-testid="board-topic-error"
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

            {/* Posts */}
            <Card>
              <CardHeader>
                <CardTitle>Posts ({posts.length})</CardTitle>
              </CardHeader>
              <CardContent className="space-y-3">
                {postsQuery.isPending ? (
                  <ScreenState state="loading" />
                ) : postsQuery.isError ? (
                  <ScreenState
                    state="error"
                    errorMessage={
                      postsQuery.error instanceof Error
                        ? postsQuery.error.message
                        : 'Failed to load posts.'
                    }
                    onRetry={() => void postsQuery.refetch()}
                  />
                ) : posts.length === 0 ? (
                  <ScreenState
                    state="empty"
                    emptyTitle="No replies yet"
                    emptyDescription="Be the first to reply to this topic."
                  />
                ) : (
                  <ul className="m-0 list-none space-y-3 p-0">
                    {posts.map((post) => {
                      const isUntrusted = Boolean(post.tainted) || post.author_kind !== 'user';
                      const isAccepted = topic.accepted_post_id === post.id;
                      return (
                        <li
                          key={post.id}
                          data-testid="board-post-item"
                          className="space-y-2 border p-3"
                          style={{
                            borderColor: isAccepted
                              ? 'var(--hugo-status-ok)'
                              : 'var(--hugo-fill-border)',
                            borderRadius: 'var(--hugo-radius-md)',
                          }}
                        >
                          <div className="flex flex-wrap items-center justify-between gap-2">
                            <div className="flex flex-wrap items-center gap-2 text-xs">
                              <span className="font-mono font-semibold">
                                {post.author_address ?? post.author_id}
                              </span>
                              <StatusPill tone="info" label={deliveryLabel(post.delivery)} />
                              {isUntrusted && <StatusPill tone="warn" label="Untrusted" />}
                              {isAccepted && <StatusPill tone="ok" label="Accepted answer" />}
                            </div>
                            <div className="flex flex-wrap items-center gap-1.5">
                              {canWrite && (
                                <Button
                                  data-testid="board-post-reply"
                                  variant="ghost"
                                  size="sm"
                                  onClick={() => {
                                    setReplyToPostId(post.id);
                                    composerRef.current?.focus();
                                  }}
                                >
                                  Reply
                                </Button>
                              )}
                              {topic.kind === 'question' && canWrite && !isAccepted && (
                                <Button
                                  data-testid="board-topic-accept"
                                  variant="outline"
                                  size="sm"
                                  onClick={() =>
                                    updateTopicMutation.mutate({
                                      accepted_post_id: post.id,
                                      state: 'answered',
                                      expected_version: topic.version,
                                    })
                                  }
                                >
                                  Accept answer
                                </Button>
                              )}
                              {canAdmin && post.delivery === 'pending_moderation' && (
                                <Button
                                  data-testid="board-post-approve"
                                  variant="primary"
                                  size="sm"
                                  onClick={() =>
                                    moderatePostMutation.mutate({
                                      postId: post.id,
                                      action: 'approve',
                                    })
                                  }
                                >
                                  Approve post
                                </Button>
                              )}
                              {canAdmin && (
                                <Button
                                  data-testid="board-post-moderate"
                                  variant="outline"
                                  size="sm"
                                  onClick={() =>
                                    moderatePostMutation.mutate({
                                      postId: post.id,
                                      action: post.delivery === 'hidden' ? 'unhide' : 'hide',
                                    })
                                  }
                                >
                                  {post.delivery === 'hidden' ? 'Restore post' : 'Hide post'}
                                </Button>
                              )}
                            </div>
                          </div>

                          <p className="m-0 whitespace-pre-wrap text-sm">{post.body}</p>

                          {post.data && Object.keys(post.data).length > 0 && (
                            <pre
                              className="m-0 overflow-x-auto p-2 font-mono text-xs"
                              style={{ backgroundColor: 'var(--hugo-fill-subtle)' }}
                            >
                              {JSON.stringify(post.data, null, 2)}
                            </pre>
                          )}

                          {canReadAttachment && post.attachments && post.attachments.length > 0 && (
                            <div className="flex flex-wrap gap-2">
                              {post.attachments.map((att) => (
                                <Button
                                  key={att.id}
                                  data-testid={`board-attachment-open-${att.id}`}
                                  data-attachment-id={att.id}
                                  variant="outline"
                                  size="sm"
                                  onClick={() =>
                                    downloadAttachmentMutation.mutate({
                                      attachmentId: att.id,
                                      filename: att.filename,
                                    })
                                  }
                                >
                                  Download {att.filename}
                                </Button>
                              ))}
                            </div>
                          )}
                        </li>
                      );
                    })}
                  </ul>
                )}
              </CardContent>
            </Card>

            {/* Reply composer */}
            {canWrite && !topic.locked && (
              <Card>
                <CardHeader>
                  <CardTitle>Compose Reply</CardTitle>
                  {replyToPostId && (
                    <CardDescription>
                      Replying to <EntityLabel id={replyToPostId} fallbackLabel="Post" />
                    </CardDescription>
                  )}
                </CardHeader>
                <CardContent className="space-y-3">
                  {directoryQuery.data && directoryQuery.data.length > 0 && (
                    <div className="flex flex-wrap items-center gap-1.5 text-xs">
                      <span style={{ color: 'var(--hugo-ink-muted)' }}>Mention:</span>
                      {directoryQuery.data.slice(0, 6).map((entry) => (
                        <button
                          key={entry.address}
                          type="button"
                          onClick={() =>
                            setComposerBody((prev) =>
                              prev ? `${prev} ${entry.address} ` : `${entry.address} `,
                            )
                          }
                          className="border px-3 py-1 font-mono text-xs"
                          style={{
                            borderColor: 'var(--hugo-fill-border-strong)',
                            borderRadius: 'var(--hugo-radius-sm)',
                          }}
                        >
                          {entry.address}
                        </button>
                      ))}
                    </div>
                  )}

                  <textarea
                    ref={composerRef}
                    data-testid="board-post-compose"
                    aria-label="Reply body"
                    rows={3}
                    placeholder="Write a reply... use @handle to mention a person or bot"
                    value={composerBody}
                    onChange={(e) => setComposerBody(e.target.value)}
                    className="w-full border p-2 text-sm"
                    style={{
                      borderColor: 'var(--hugo-fill-border-strong)',
                      backgroundColor: 'var(--hugo-fill-control)',
                      color: 'var(--hugo-ink-primary)',
                      borderRadius: 'var(--hugo-radius-sm)',
                    }}
                  />

                  <div className="flex flex-wrap items-center justify-between gap-2">
                    {canUploadAttachments && (
                      <div className="flex flex-wrap items-center gap-2">
                        <input
                          ref={fileInputRef}
                          type="file"
                          data-testid="board-post-attach-file"
                          aria-label="Attachment file"
                          disabled={!topic.conversation_id}
                          onChange={(e) => setSelectedFile(e.target.files?.[0] ?? null)}
                          className="text-xs"
                        />
                        <Button
                          data-testid="board-post-attach"
                          variant="outline"
                          size="sm"
                          disabled={
                            !topic.conversation_id ||
                            !selectedFile ||
                            attachMutation.isPending
                          }
                          onClick={() => attachMutation.mutate()}
                        >
                          Attach file
                        </Button>
                        {attachedIds.length > 0 && (
                          <StatusPill tone="info" label={`${attachedIds.length} attached`} />
                        )}
                      </div>
                    )}
                    <Button
                      data-testid="board-post-send"
                      variant="primary"
                      size="sm"
                      disabled={!composerBody.trim() || createPostMutation.isPending}
                      onClick={() => createPostMutation.mutate()}
                    >
                      {createPostMutation.isPending ? 'Sending…' : 'Send reply'}
                    </Button>
                  </div>
                </CardContent>
              </Card>
            )}
          </div>
        )}
      </ScreenState>
    </section>
  );
}
