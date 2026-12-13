import 'package:flutter_riverpod/flutter_riverpod.dart';
import 'package:go_router/go_router.dart';
import 'package:hugo_api/hugo_api.dart';
import 'package:hugo_ui/hugo_ui.dart';
import 'package:material_ui/material_ui.dart';

import '../../app/auth_state.dart';
import '../../app/screen_state.dart';
import '../../data/repos/collab_repositories.dart';

String boardTierLabel(BoardTier tier) {
  switch (tier) {
    case BoardTier.accountAll:
      return 'Account All';
    case BoardTier.orgAll:
      return 'Org All';
    case BoardTier.community:
      return 'Community';
  }
}

String boardTopicStateLabel(BoardTopicState state) {
  switch (state) {
    case BoardTopicState.open:
      return 'Open';
    case BoardTopicState.answered:
      return 'Answered';
    case BoardTopicState.closed:
      return 'Closed';
    case BoardTopicState.archived:
      return 'Archived';
    case BoardTopicState.waiting:
      return 'Waiting';
    case BoardTopicState.ready:
      return 'Ready';
    case BoardTopicState.working:
      return 'Claimed';
    case BoardTopicState.needsPerson:
      return 'Needs Person';
    case BoardTopicState.done:
      return 'Done';
    case BoardTopicState.failed:
      return 'Failed';
    case BoardTopicState.cancelled:
      return 'Cancelled';
  }
}

/// S47 — Message Boards screen for Flutter (mobile & desktop).
class BoardsScreen extends ConsumerStatefulWidget {
  const BoardsScreen({
    super.key,
    this.initialBoardId,
    this.onOpenTopic,
  });

  final String? initialBoardId;
  final void Function(String boardId, String topicId)? onOpenTopic;

  @override
  ConsumerState<BoardsScreen> createState() => _BoardsScreenState();
}

class _BoardsScreenState extends ConsumerState<BoardsScreen> {
  bool _loading = true;
  String? _error;
  String? _statusMessage;
  bool _discover = false;
  List<Board> _boards = const <Board>[];
  String? _selectedBoardId;
  List<BoardTopic> _topics = const <BoardTopic>[];
  List<BoardMember> _members = const <BoardMember>[];
  BoardTopicKind? _kindFilter;
  bool _showCreateBoard = false;
  bool _showCreateTopic = false;
  bool _showSettings = false;

  final TextEditingController _boardNameCtrl = TextEditingController();
  final TextEditingController _boardSlugCtrl = TextEditingController();
  final TextEditingController _topicTitleCtrl = TextEditingController();
  final TextEditingController _topicBodyCtrl = TextEditingController();
  BoardTopicKind _newTopicKind = BoardTopicKind.discussion;

  @override
  void initState() {
    super.initState();
    _selectedBoardId = widget.initialBoardId;
    _loadBoards();
  }

  @override
  void dispose() {
    _boardNameCtrl.dispose();
    _boardSlugCtrl.dispose();
    _topicTitleCtrl.dispose();
    _topicBodyCtrl.dispose();
    super.dispose();
  }

  Future<void> _loadBoards() async {
    setState(() {
      _loading = true;
      _error = null;
    });
    try {
      final repo = ref.read(boardsRepositoryProvider);
      final boards = await repo.listBoards(discover: _discover ? true : null);
      String? activeId = _selectedBoardId;
      if (boards.isNotEmpty &&
          (activeId == null || !boards.any((b) => b.id == activeId))) {
        activeId = boards.first.id;
      }
      List<BoardTopic> topics = const <BoardTopic>[];
      List<BoardMember> members = const <BoardMember>[];
      if (activeId != null) {
        topics = await repo.listTopics(activeId, kind: _kindFilter);
        members = await repo.listMembers(activeId);
      }
      if (!mounted) return;
      setState(() {
        _boards = boards;
        _selectedBoardId = activeId;
        _topics = topics;
        _members = members;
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

  Future<void> _loadActiveBoardData(String boardId) async {
    try {
      final repo = ref.read(boardsRepositoryProvider);
      final topics = await repo.listTopics(boardId, kind: _kindFilter);
      final members = await repo.listMembers(boardId);
      if (!mounted) return;
      setState(() {
        _selectedBoardId = boardId;
        _topics = topics;
        _members = members;
        _error = null;
      });
    } catch (e) {
      if (!mounted) return;
      setState(() => _error = e.toString());
    }
  }

  Future<void> _createBoard() async {
    final name = _boardNameCtrl.text.trim();
    if (name.isEmpty) return;
    final slug = _boardSlugCtrl.text.trim().isNotEmpty
        ? _boardSlugCtrl.text.trim()
        : name.toLowerCase().replaceAll(RegExp(r'\s+'), '-');
    try {
      final created = await ref.read(boardsRepositoryProvider).createBoard(
            BoardCreateRequest(
              slug: slug,
              name: name,
              visibility: BoardVisibility.public,
            ),
          );
      if (!mounted) return;
      _boardNameCtrl.clear();
      _boardSlugCtrl.clear();
      setState(() {
        _showCreateBoard = false;
        _selectedBoardId = created.id;
        _statusMessage = 'Created board ${created.name}.';
      });
      await _loadBoards();
    } catch (e) {
      if (!mounted) return;
      setState(() => _error = e.toString());
    }
  }

  Future<void> _createTopic() async {
    final boardId = _selectedBoardId;
    final title = _topicTitleCtrl.text.trim();
    final body = _topicBodyCtrl.text.trim();
    if (boardId == null || title.isEmpty || body.isEmpty) return;
    try {
      final created = await ref.read(boardsRepositoryProvider).createTopic(
            boardId,
            BoardTopicCreateRequest(
              kind: _newTopicKind,
              title: title,
              body: body,
            ),
          );
      if (!mounted) return;
      _topicTitleCtrl.clear();
      _topicBodyCtrl.clear();
      setState(() {
        _showCreateTopic = false;
        _statusMessage = 'Created topic "${created.title}".';
      });
      await _loadActiveBoardData(boardId);
    } catch (e) {
      if (!mounted) return;
      setState(() => _error = e.toString());
    }
  }

  Future<void> _saveBoardSettings() async {
    final boardId = _selectedBoardId;
    if (boardId == null) return;
    try {
      await ref.read(boardsRepositoryProvider).updateBoard(
            boardId,
            BoardUpdateRequest(
              posting: BoardPosting.members,
              botAccess: BoardBotAccess.readPost,
              moderation: BoardModeration.none,
            ),
          );
      if (!mounted) return;
      setState(() {
        _showSettings = false;
        _statusMessage = 'Saved board settings.';
      });
      await _loadBoards();
    } catch (e) {
      if (!mounted) return;
      setState(() => _error = e.toString());
    }
  }

  Future<void> _joinActiveBoard() async {
    final boardId = _selectedBoardId;
    if (boardId == null) return;
    try {
      await ref.read(boardsRepositoryProvider).joinBoard(
            boardId,
            BoardJoinRequest(
              memberKind: BoardMemberKind.user,
              memberId: 'owner@acme.test',
              mode: BoardMemberMode.subscribed,
              notify: BoardNotifyLevel.mentions,
            ),
          );
      if (!mounted) return;
      setState(() => _statusMessage = 'Joined board.');
      await _loadActiveBoardData(boardId);
    } catch (e) {
      if (!mounted) return;
      setState(() => _error = e.toString());
    }
  }

  Future<void> _leaveBoard(BoardMember member) async {
    final boardId = _selectedBoardId;
    if (boardId == null) return;
    try {
      await ref.read(boardsRepositoryProvider).leaveBoard(
            boardId,
            member.memberKind,
            member.memberId,
          );
      if (!mounted) return;
      setState(() => _statusMessage = 'Removed ${member.memberId} from board.');
      await _loadActiveBoardData(boardId);
    } catch (e) {
      if (!mounted) return;
      setState(() => _error = e.toString());
    }
  }

  Future<void> _cycleSubscription(BoardMember member) async {
    final boardId = _selectedBoardId;
    if (boardId == null) return;
    final nextMode = switch (member.mode) {
      BoardMemberMode.subscribed => BoardMemberMode.digest,
      BoardMemberMode.digest => BoardMemberMode.muted,
      BoardMemberMode.muted => BoardMemberMode.subscribed,
    };
    try {
      await ref.read(boardsRepositoryProvider).putSubscription(
            boardId,
            member.memberKind,
            member.memberId,
            BoardSubscriptionPutRequest(
              mode: nextMode,
              notify: member.notify ?? BoardNotifyLevel.mentions,
            ),
          );
      if (!mounted) return;
      setState(() => _statusMessage = 'Subscription set to ${nextMode.value}.');
      await _loadActiveBoardData(boardId);
    } catch (e) {
      if (!mounted) return;
      setState(() => _error = e.toString());
    }
  }

  @override
  Widget build(BuildContext context) {
    ref.listen<AsyncValue<String>>(collabPushRefreshProvider, (_, next) {
      if (next.hasValue && mounted) {
        _loadBoards();
      }
    });

    final online = ref.watch(collabOnlineProvider);
    final perms = ref.watch(shellPermissionsProvider).maybeWhen(
          data: (p) => p,
          orElse: ShellPermissions.empty,
        );
    final canRead = perms.can('board', 'read');
    final canWrite = perms.can('board', 'write');
    final canAdmin = perms.can('board', 'admin');

    if (!canRead) {
      return const KeyedSubtree(
        key: Key('screen-boards'),
        child: HugoScreenStateView(
          status: HugoScreenStatus.error,
          errorMessage: 'You do not have permission to view boards.',
          readyChild: SizedBox.shrink(),
        ),
      );
    }

    final HugoScreenStatus screenStatus;
    if (!online) {
      screenStatus = HugoScreenStatus.offline;
    } else if (_loading) {
      screenStatus = HugoScreenStatus.loading;
    } else if (_error != null && _boards.isEmpty) {
      screenStatus = HugoScreenStatus.error;
    } else if (_boards.isEmpty) {
      screenStatus = HugoScreenStatus.empty;
    } else {
      screenStatus = HugoScreenStatus.ready;
    }

    final activeBoard = _boards.cast<Board?>().firstWhere(
          (b) => b?.id == _selectedBoardId,
          orElse: () => _boards.isNotEmpty ? _boards.first : null,
        );

    return KeyedSubtree(
      key: const Key('screen-boards'),
      child: HugoScreenStateView(
        status: screenStatus,
        title: 'Message Boards',
        emptyMessage: 'No message boards yet.',
        errorMessage: _error ?? 'Unable to load boards.',
        onRetry: _loadBoards,
        animateSkeleton: false,
        emptyAction: canAdmin
            ? HugoButton(
                key: const Key('board-create'),
                label: 'Create community board',
                onPressed: () => setState(() => _showCreateBoard = true),
              )
            : null,
        readyChild: SingleChildScrollView(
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
                    'Message Boards',
                    style: Theme.of(context).textTheme.headlineSmall,
                  ),
                  HugoButton(
                    key: const Key('board-discover-toggle'),
                    label: _discover ? 'Showing discoverable' : 'Discover boards',
                    variant: HugoButtonVariant.secondary,
                    size: HugoButtonSize.sm,
                    onPressed: () {
                      setState(() => _discover = !_discover);
                      _loadBoards();
                    },
                  ),
                  if (canAdmin)
                    HugoButton(
                      key: const Key('board-create'),
                      label: 'Create community board',
                      size: HugoButtonSize.sm,
                      onPressed: () =>
                          setState(() => _showCreateBoard = !_showCreateBoard),
                    ),
                ],
              ),
              if (_statusMessage != null) ...<Widget>[
                const SizedBox(height: 8),
                HugoStatusPill(kind: HugoStatusKind.ok, label: _statusMessage!),
              ],
              if (_error != null) ...<Widget>[
                const SizedBox(height: 8),
                HugoStatusPill(kind: HugoStatusKind.error, label: _error!),
              ],
              if (canAdmin && _showCreateBoard) ...<Widget>[
                const SizedBox(height: 12),
                HugoTextField(
                  key: const Key('board-create-name'),
                  controller: _boardNameCtrl,
                  label: 'Board name',
                ),
                const SizedBox(height: 8),
                HugoTextField(
                  controller: _boardSlugCtrl,
                  label: 'Slug',
                ),
                const SizedBox(height: 8),
                HugoButton(
                  key: const Key('board-create-submit'),
                  label: 'Save board',
                  size: HugoButtonSize.sm,
                  onPressed: _createBoard,
                ),
              ],
              const SizedBox(height: 12),
              for (final board in _boards)
                Padding(
                  key: ValueKey<String>('board-wrap-${board.id}'),
                  padding: const EdgeInsets.only(bottom: 8),
                  child: HugoListRow(
                    key: const Key('board-row'),
                    title: board.name,
                    subtitle: board.description ?? board.slug,
                    selected: activeBoard?.id == board.id,
                    trailing: HugoStatusPill(
                      kind: HugoStatusKind.info,
                      label: boardTierLabel(board.tier),
                    ),
                    onTap: () => _loadActiveBoardData(board.id),
                  ),
                ),
              if (activeBoard != null) ...<Widget>[
                const SizedBox(height: 16),
                Wrap(
                  spacing: 8,
                  runSpacing: 8,
                  crossAxisAlignment: WrapCrossAlignment.center,
                  children: <Widget>[
                    Text(
                      activeBoard.name,
                      style: Theme.of(context).textTheme.titleMedium,
                    ),
                    if (canWrite)
                      HugoButton(
                        key: const Key('board-topic-new'),
                        label: 'New topic',
                        size: HugoButtonSize.sm,
                        onPressed: () =>
                            setState(() => _showCreateTopic = !_showCreateTopic),
                      ),
                    if (canAdmin)
                      HugoButton(
                        label: 'Settings',
                        variant: HugoButtonVariant.secondary,
                        size: HugoButtonSize.sm,
                        onPressed: () =>
                            setState(() => _showSettings = !_showSettings),
                      ),
                  ],
                ),
                if (canAdmin && _showSettings) ...<Widget>[
                  const SizedBox(height: 8),
                  HugoButton(
                    key: const Key('board-settings-save'),
                    label: 'Save settings',
                    size: HugoButtonSize.sm,
                    onPressed: _saveBoardSettings,
                  ),
                ],
                if (canWrite && _showCreateTopic) ...<Widget>[
                  const SizedBox(height: 12),
                  Wrap(
                    spacing: 6,
                    children: <Widget>[
                      for (final kind in BoardTopicKind.values)
                        HugoChip(
                          label: kind.value,
                          selected: _newTopicKind == kind,
                          onTap: () => setState(() => _newTopicKind = kind),
                        ),
                    ],
                  ),
                  const SizedBox(height: 8),
                  HugoTextField(
                    key: const Key('board-topic-title-input'),
                    controller: _topicTitleCtrl,
                    label: 'Topic title',
                  ),
                  const SizedBox(height: 8),
                  HugoTextField(
                    key: const Key('board-topic-body-input'),
                    controller: _topicBodyCtrl,
                    label: 'Topic body',
                    maxLines: 3,
                  ),
                  const SizedBox(height: 8),
                  HugoButton(
                    key: const Key('board-topic-submit'),
                    label: 'Post topic',
                    size: HugoButtonSize.sm,
                    onPressed: _createTopic,
                  ),
                ],
                const SizedBox(height: 12),
                Wrap(
                  key: const Key('board-topic-filter'),
                  spacing: 6,
                  runSpacing: 6,
                  children: <Widget>[
                    HugoChip(
                      label: 'All kinds',
                      selected: _kindFilter == null,
                      onTap: () {
                        setState(() => _kindFilter = null);
                        _loadActiveBoardData(activeBoard.id);
                      },
                    ),
                    for (final kind in BoardTopicKind.values)
                      HugoChip(
                        label: kind.value,
                        selected: _kindFilter == kind,
                        onTap: () {
                          setState(() => _kindFilter = kind);
                          _loadActiveBoardData(activeBoard.id);
                        },
                      ),
                  ],
                ),
                const SizedBox(height: 12),
                if (_topics.isEmpty)
                  Column(
                    crossAxisAlignment: CrossAxisAlignment.start,
                    children: <Widget>[
                      HugoStatusPill(
                        kind: HugoStatusKind.idle,
                        label: 'Empty — no topics yet',
                      ),
                    ],
                  )
                else
                  for (final topic in _topics)
                    Padding(
                      key: ValueKey<String>('topic-wrap-${topic.id}'),
                      padding: const EdgeInsets.only(bottom: 8),
                      child: HugoListRow(
                        key: const Key('board-topic-row'),
                        title: topic.title,
                        subtitle:
                            '${topic.kind.value} · ${topic.replyCount ?? 0} replies',
                        trailing: HugoStatusPill(
                          kind: HugoStatusKind.ok,
                          label: boardTopicStateLabel(topic.state),
                        ),
                        onTap: () {
                          if (widget.onOpenTopic != null) {
                            widget.onOpenTopic!(activeBoard.id, topic.id);
                          } else {
                            GoRouter.maybeOf(context)?.go(
                              '/boards/${activeBoard.id}/topics/${topic.id}',
                            );
                          }
                        },
                      ),
                    ),
                const SizedBox(height: 16),
                Row(
                  children: <Widget>[
                    Text(
                      'Members (${_members.length})',
                      style: Theme.of(context).textTheme.titleSmall,
                    ),
                    const SizedBox(width: 8),
                    if (canWrite)
                      HugoButton(
                        key: const Key('board-join'),
                        label: 'Join board',
                        variant: HugoButtonVariant.secondary,
                        size: HugoButtonSize.sm,
                        onPressed: _joinActiveBoard,
                      ),
                  ],
                ),
                const SizedBox(height: 8),
                for (final member in _members)
                  Padding(
                    key: ValueKey<String>(
                      'member-${member.memberKind.value}-${member.memberId}',
                    ),
                    padding: const EdgeInsets.only(bottom: 6),
                    child: Wrap(
                      spacing: 8,
                      crossAxisAlignment: WrapCrossAlignment.center,
                      children: <Widget>[
                        Text(
                          '${member.memberKind.value}: ${member.memberId}',
                        ),
                        HugoButton(
                          key: const Key('board-member-subscription'),
                          label: member.mode.value,
                          variant: HugoButtonVariant.secondary,
                          size: HugoButtonSize.sm,
                          onPressed:
                              canWrite ? () => _cycleSubscription(member) : null,
                        ),
                        if (canWrite)
                          HugoButton(
                            key: const Key('board-leave'),
                            label: 'Leave',
                            variant: HugoButtonVariant.danger,
                            size: HugoButtonSize.sm,
                            onPressed: () => _leaveBoard(member),
                          ),
                      ],
                    ),
                  ),
              ],
            ],
          ),
        ),
      ),
    );
  }
}
