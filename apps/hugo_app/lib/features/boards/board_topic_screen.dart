import 'package:flutter_riverpod/flutter_riverpod.dart';
import 'package:hugo_api/hugo_api.dart';
import 'package:hugo_ui/hugo_ui.dart';
import 'package:material_ui/material_ui.dart';

import '../../app/auth_state.dart';
import '../../app/screen_state.dart';
import '../../data/repos/collab_repositories.dart';
import 'boards_screen.dart';

String boardPostDeliveryLabel(BoardPostDelivery delivery) {
  switch (delivery) {
    case BoardPostDelivery.delivered:
      return 'Delivered';
    case BoardPostDelivery.pendingModeration:
      return 'Pending moderation';
    case BoardPostDelivery.hidden:
      return 'Hidden';
    case BoardPostDelivery.suppressedRate:
      return 'Suppressed (rate)';
    case BoardPostDelivery.suppressedInARow:
      return 'Suppressed (in-a-row)';
    case BoardPostDelivery.suppressedLoop:
      return 'Suppressed (loop)';
    case BoardPostDelivery.heldPeerPolicy:
      return 'Held (peer policy)';
    case BoardPostDelivery.refusedPeerPolicy:
      return 'Refused (peer policy)';
  }
}

/// S48 — Board Topic screen for Flutter.
class BoardTopicScreen extends ConsumerStatefulWidget {
  const BoardTopicScreen({
    super.key,
    required this.boardId,
    required this.topicId,
  });

  final String boardId;
  final String topicId;

  @override
  ConsumerState<BoardTopicScreen> createState() => _BoardTopicScreenState();
}

class _BoardTopicScreenState extends ConsumerState<BoardTopicScreen> {
  bool _loading = true;
  String? _error;
  String? _statusMessage;
  BoardTopic? _topic;
  List<BoardPost> _posts = const <BoardPost>[];
  String? _replyToPostId;
  final List<String> _attachedIds = <String>[];

  final TextEditingController _composerCtrl = TextEditingController();
  final FocusNode _composerFocus = FocusNode();

  @override
  void initState() {
    super.initState();
    _load();
  }

  @override
  void dispose() {
    _composerCtrl.dispose();
    _composerFocus.dispose();
    super.dispose();
  }

  Future<void> _load({bool background = false}) async {
    if (!background) {
      setState(() {
        _loading = true;
        _error = null;
      });
    }
    ShellPermissions perms;
    try {
      perms = await ref.read(shellPermissionsProvider.future);
    } catch (_) {
      perms = ShellPermissions.empty();
    }
    if (!mounted) return;
    if (!perms.can('board', 'read')) {
      if (!background) {
        setState(() => _loading = false);
      }
      return;
    }
    try {
      final repo = ref.read(boardsRepositoryProvider);
      final topic = await repo.getTopic(widget.boardId, widget.topicId);
      final posts = await repo.listPosts(widget.boardId, widget.topicId);
      if (!mounted) return;
      setState(() {
        _topic = topic;
        _posts = posts;
        _loading = false;
      });
    } catch (e) {
      if (!mounted) return;
      setState(() {
        _error = e.toString();
        _loading = false;
      });
    }
  }

  Future<void> _sendReply() async {
    final text = _composerCtrl.text.trim();
    if (text.isEmpty) return;
    try {
      final post = await ref.read(boardsRepositoryProvider).createPost(
            widget.boardId,
            widget.topicId,
            BoardPostCreateRequest(
              body: text,
              replyToPostId: _replyToPostId,
              attachmentIds: _attachedIds.isNotEmpty
                  ? List<String>.from(_attachedIds)
                  : null,
            ),
          );
      if (!mounted) return;
      _composerCtrl.clear();
      setState(() {
        _replyToPostId = null;
        _attachedIds.clear();
        _error = null;
        _statusMessage =
            'Reply posted (${boardPostDeliveryLabel(post.delivery)}).';
      });
      await _load(background: true);
    } catch (e) {
      if (!mounted) return;
      setState(() => _error = e.toString());
    }
  }

  Future<void> _attachFile() async {
    final convId = _topic?.conversationId;
    if (convId == null || convId.isEmpty) {
      setState(() {
        _error = 'Topic has no linked conversation yet; cannot attach files.';
      });
      return;
    }
    try {
      final picked = await ref.read(collabFilePickerProvider)(context);
      if (picked == null || !mounted) return;
      final uploaded = await ref
          .read(collabBlobsRepositoryProvider)
          .uploadPickedFile(picked);
      final att = await ref
          .read(boardsRepositoryProvider)
          .addConversationAttachment(
            convId,
            AddAttachmentRequest(
              sha256: uploaded.sha256,
              filename: uploaded.filename,
              mimeType: uploaded.mimeType,
              sizeBytes: uploaded.sizeBytes,
              role: AttachmentRole.input,
            ),
          );
      if (!mounted) return;
      setState(() {
        _attachedIds.add(att.id);
        _error = null;
        _statusMessage = 'Attached ${att.filename}.';
      });
    } catch (e) {
      if (!mounted) return;
      setState(() => _error = e.toString());
    }
  }

  Future<void> _moveTaskState(BoardTopicState nextState) async {
    final topic = _topic;
    if (topic == null) return;
    try {
      final updated = await ref.read(boardsRepositoryProvider).updateTopic(
            widget.boardId,
            widget.topicId,
            BoardTopicUpdateRequest(
              state: nextState,
              expectedVersion: topic.version,
            ),
          );
      if (!mounted) return;
      setState(() {
        _topic = updated;
        _error = null;
        _statusMessage =
            'Topic state updated to ${boardTopicStateLabel(updated.state)}.';
      });
    } catch (e) {
      if (!mounted) return;
      setState(() => _error = e.toString());
    }
  }

  Future<void> _acceptAnswer(String postId) async {
    final topic = _topic;
    if (topic == null) return;
    try {
      final updated = await ref.read(boardsRepositoryProvider).updateTopic(
            widget.boardId,
            widget.topicId,
            BoardTopicUpdateRequest(
              acceptedPostId: postId,
              state: BoardTopicState.answered,
              expectedVersion: topic.version,
            ),
          );
      if (!mounted) return;
      setState(() {
        _topic = updated;
        _error = null;
        _statusMessage = 'Accepted answer.';
      });
    } catch (e) {
      if (!mounted) return;
      setState(() => _error = e.toString());
    }
  }

  Future<void> _togglePin() async {
    final topic = _topic;
    if (topic == null) return;
    try {
      final updated = await ref.read(boardsRepositoryProvider).moderateTopic(
            widget.boardId,
            widget.topicId,
            BoardTopicModerateRequest(
              action: (topic.pinned ?? false)
                  ? BoardModerationAction.unpin
                  : BoardModerationAction.pin,
            ),
          );
      if (!mounted) return;
      setState(() {
        _topic = updated;
        _error = null;
        _statusMessage = 'Updated pin status.';
      });
    } catch (e) {
      if (!mounted) return;
      setState(() => _error = e.toString());
    }
  }

  Future<void> _moderatePost(
    BoardPost post,
    BoardPostModerationAction action,
  ) async {
    try {
      await ref.read(boardsRepositoryProvider).moderatePost(
            widget.boardId,
            post.id,
            BoardPostModerateRequest(action: action),
          );
      if (!mounted) return;
      setState(() {
        _error = null;
        _statusMessage = action == BoardPostModerationAction.approve
            ? 'Approved post.'
            : 'Updated post moderation.';
      });
      await _load(background: true);
    } catch (e) {
      if (!mounted) return;
      setState(() => _error = e.toString());
    }
  }

  Future<void> _downloadAttachment(Attachment att) async {
    try {
      final bytes = await ref
          .read(boardsRepositoryProvider)
          .downloadAttachment(att.id);
      if (!mounted) return;
      await ref.read(collabFileSaverProvider)(context, att.filename, bytes);
      if (!mounted) return;
      setState(() {
        _error = null;
        _statusMessage = 'Downloaded ${att.filename}.';
      });
    } catch (e) {
      if (!mounted) return;
      setState(() => _error = e.toString());
    }
  }

  @override
  Widget build(BuildContext context) {
    ref.listen<AsyncValue<CollabPushEvent>>(collabPushRefreshProvider, (_, next) {
      if (next.hasValue && mounted) {
        _load(background: true);
      }
    });

    final online = ref.watch(collabOnlineProvider);
    final permsAsync = ref.watch(shellPermissionsProvider);
    if (permsAsync.isLoading) {
      return const KeyedSubtree(
        key: Key('screen-board-topic'),
        child: HugoScreenStateView(
          status: HugoScreenStatus.loading,
          title: 'Board Topic',
          animateSkeleton: false,
          readyChild: SizedBox.shrink(),
        ),
      );
    }
    final perms = permsAsync.maybeWhen(
      data: (p) => p,
      orElse: ShellPermissions.empty,
    );
    final canRead = perms.can('board', 'read');
    final canWrite = perms.can('board', 'write');
    final canAdmin = perms.can('board', 'admin');
    final canAttach =
        perms.can('attachment', 'write') && perms.can('blob', 'write');
    final canDownload = perms.can('attachment', 'read');

    if (!canRead) {
      return const KeyedSubtree(
        key: Key('screen-board-topic'),
        child: HugoScreenStateView(
          status: HugoScreenStatus.error,
          errorMessage: 'You do not have permission to view this topic.',
          readyChild: SizedBox.shrink(),
        ),
      );
    }

    final HugoScreenStatus status;
    if (!online && _topic == null) {
      status = HugoScreenStatus.offline;
    } else if (_loading) {
      status = HugoScreenStatus.loading;
    } else if (_error != null && _topic == null) {
      status = HugoScreenStatus.error;
    } else if (_topic == null) {
      status = HugoScreenStatus.empty;
    } else {
      status = online ? HugoScreenStatus.ready : HugoScreenStatus.offline;
    }

    final topic = _topic;
    final hasConversation =
        topic?.conversationId != null && topic!.conversationId!.isNotEmpty;

    return KeyedSubtree(
      key: const Key('screen-board-topic'),
      child: HugoScreenStateView(
        status: status,
        title: topic?.title ?? 'Board Topic',
        errorMessage: _error ?? 'Unable to load topic.',
        onRetry: _load,
        animateSkeleton: false,
        readyChild: topic == null
            ? const SizedBox.shrink()
            : SingleChildScrollView(
                padding: const EdgeInsets.all(16),
                child: Column(
                  crossAxisAlignment: CrossAxisAlignment.start,
                  children: <Widget>[
                    Wrap(
                      spacing: 8,
                      runSpacing: 8,
                      crossAxisAlignment: WrapCrossAlignment.center,
                      children: <Widget>[
                        Text(
                          topic.title,
                          style: Theme.of(context).textTheme.headlineSmall,
                        ),
                        HugoStatusPill(
                          kind: HugoStatusKind.info,
                          label: topic.kind.value,
                        ),
                        HugoStatusPill(
                          key: const Key('board-topic-state-pill'),
                          kind: HugoStatusKind.ok,
                          label: boardTopicStateLabel(topic.state),
                        ),
                        if (topic.pinned ?? false)
                          HugoStatusPill(
                            kind: HugoStatusKind.warn,
                            label: 'Pinned',
                          ),
                      ],
                    ),
                    const SizedBox(height: 8),
                    Wrap(
                      spacing: 8,
                      runSpacing: 8,
                      children: <Widget>[
                        if (topic.kind == BoardTopicKind.task && canWrite)
                          HugoButton(
                            key: const Key('board-topic-state'),
                            label: 'Claim task',
                            size: HugoButtonSize.sm,
                            onPressed: () =>
                                _moveTaskState(BoardTopicState.working),
                          ),
                        if (canAdmin)
                          HugoButton(
                            key: const Key('board-topic-pin'),
                            label: (topic.pinned ?? false) ? 'Unpin' : 'Pin',
                            variant: HugoButtonVariant.secondary,
                            size: HugoButtonSize.sm,
                            onPressed: _togglePin,
                          ),
                      ],
                    ),
                    if (_statusMessage != null) ...<Widget>[
                      const SizedBox(height: 8),
                      HugoStatusPill(
                        kind: HugoStatusKind.ok,
                        label: _statusMessage!,
                      ),
                    ],
                    if (_error != null) ...<Widget>[
                      const SizedBox(height: 8),
                      HugoStatusPill(
                        key: const Key('board-topic-error'),
                        kind: HugoStatusKind.error,
                        label: _error!,
                      ),
                    ],
                    const SizedBox(height: 16),
                    if (_posts.isEmpty)
                      HugoStatusPill(
                        kind: HugoStatusKind.idle,
                        label: 'Empty — no replies yet',
                      )
                    else
                      for (final post in _posts)
                        Padding(
                          key: ValueKey<String>('post-${post.id}'),
                          padding: const EdgeInsets.only(bottom: 10),
                          child: Column(
                            crossAxisAlignment: CrossAxisAlignment.start,
                            children: <Widget>[
                              Wrap(
                                spacing: 6,
                                runSpacing: 4,
                                crossAxisAlignment: WrapCrossAlignment.center,
                                children: <Widget>[
                                  Text(
                                    post.authorAddress ?? post.authorId,
                                    style: Theme.of(context).textTheme.labelLarge,
                                  ),
                                  HugoStatusPill(
                                    kind: HugoStatusKind.info,
                                    label: boardPostDeliveryLabel(post.delivery),
                                  ),
                                  if ((post.tainted ?? false) ||
                                      post.authorKind != BoardAuthorKind.user)
                                    HugoStatusPill(
                                      kind: HugoStatusKind.warn,
                                      label: 'Untrusted',
                                    ),
                                  if (topic.acceptedPostId == post.id)
                                    HugoStatusPill(
                                      kind: HugoStatusKind.ok,
                                      label: 'Accepted answer',
                                    ),
                                ],
                              ),
                              const SizedBox(height: 4),
                              Text(post.body),
                              const SizedBox(height: 6),
                              Wrap(
                                spacing: 6,
                                children: <Widget>[
                                  if (canWrite)
                                    HugoButton(
                                      key: const Key('board-post-reply'),
                                      label: 'Reply',
                                      variant: HugoButtonVariant.ghost,
                                      size: HugoButtonSize.sm,
                                      onPressed: () {
                                        setState(() => _replyToPostId = post.id);
                                        _composerFocus.requestFocus();
                                      },
                                    ),
                                  if (topic.kind == BoardTopicKind.question &&
                                      canWrite &&
                                      topic.acceptedPostId != post.id)
                                    HugoButton(
                                      key: const Key('board-topic-accept'),
                                      label: 'Accept answer',
                                      variant: HugoButtonVariant.secondary,
                                      size: HugoButtonSize.sm,
                                      onPressed: () => _acceptAnswer(post.id),
                                    ),
                                  if (canAdmin &&
                                      post.delivery ==
                                          BoardPostDelivery.pendingModeration)
                                    HugoButton(
                                      key: const Key('board-post-approve'),
                                      label: 'Approve post',
                                      variant: HugoButtonVariant.secondary,
                                      size: HugoButtonSize.sm,
                                      onPressed: () => _moderatePost(
                                        post,
                                        BoardPostModerationAction.approve,
                                      ),
                                    ),
                                  if (canAdmin)
                                    HugoButton(
                                      key: const Key('board-post-moderate'),
                                      label: post.delivery ==
                                              BoardPostDelivery.hidden
                                          ? 'Restore post'
                                          : 'Hide post',
                                      variant: HugoButtonVariant.secondary,
                                      size: HugoButtonSize.sm,
                                      onPressed: () => _moderatePost(
                                        post,
                                        post.delivery == BoardPostDelivery.hidden
                                            ? BoardPostModerationAction.unhide
                                            : BoardPostModerationAction.hide_,
                                      ),
                                    ),
                                  if (canDownload && post.attachments != null)
                                    for (final att in post.attachments!)
                                      HugoButton(
                                        key: Key(
                                          'board-attachment-open-${att.id}',
                                        ),
                                        label: 'Download ${att.filename}',
                                        variant: HugoButtonVariant.secondary,
                                        size: HugoButtonSize.sm,
                                        onPressed: () =>
                                            _downloadAttachment(att),
                                      ),
                                ],
                              ),
                            ],
                          ),
                        ),
                    if (canWrite && !(topic.locked ?? false)) ...<Widget>[
                      const SizedBox(height: 16),
                      HugoTextField(
                        key: const Key('board-post-compose'),
                        controller: _composerCtrl,
                        focusNode: _composerFocus,
                        label: 'Compose reply',
                        hintText: 'Write a reply (@address supported)...',
                        maxLines: 3,
                      ),
                      const SizedBox(height: 8),
                      Wrap(
                        spacing: 8,
                        children: <Widget>[
                          if (canAttach)
                            HugoButton(
                              key: const Key('board-post-attach'),
                              label: 'Attach file',
                              variant: HugoButtonVariant.secondary,
                              size: HugoButtonSize.sm,
                              onPressed: hasConversation ? _attachFile : null,
                            ),
                          HugoButton(
                            key: const Key('board-post-send'),
                            label: 'Send reply',
                            size: HugoButtonSize.sm,
                            onPressed: _sendReply,
                          ),
                        ],
                      ),
                    ],
                  ],
                ),
              ),
      ),
    );
  }
}
