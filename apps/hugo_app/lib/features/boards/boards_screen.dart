import 'package:flutter_riverpod/flutter_riverpod.dart';
import 'package:go_router/go_router.dart';
import 'package:hugo_api/hugo_api.dart';
import 'package:hugo_ui/hugo_ui.dart';
import 'package:material_ui/material_ui.dart';

import '../../app/auth_state.dart';
import '../../app/screen_state.dart';
import '../../data/repos/bot_repository.dart';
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

  BoardVisibility _newBoardVisibility = BoardVisibility.account;
  BoardPosting _settingsPosting = BoardPosting.members;
  BoardBotAccess _settingsBotAccess = BoardBotAccess.readPost;
  BoardModeration _settingsModeration = BoardModeration.none;
  bool _settingsDirty = false;
  String? _settingsBoardId;
  BoardMemberKind _joinKind = BoardMemberKind.user;
  String? _joinBotId;

  final TextEditingController _boardNameCtrl = TextEditingController();
  final TextEditingController _boardSlugCtrl = TextEditingController();
  final TextEditingController _topicTitleCtrl = TextEditingController();
  final TextEditingController _topicBodyCtrl = TextEditingController();
  BoardTopicKind _newTopicKind = BoardTopicKind.discussion;

  @override
  void initState() {
    super.initState();
    _selectedBoardId = widget.initialBoardId;
    _loadBoards(refreshSelf: false);
  }

  @override
  void didUpdateWidget(covariant BoardsScreen oldWidget) {
    super.didUpdateWidget(oldWidget);
    if (widget.initialBoardId != null &&
        widget.initialBoardId != oldWidget.initialBoardId &&
        widget.initialBoardId != _selectedBoardId) {
      _selectedBoardId = widget.initialBoardId;
      _loadBoards();
    }
  }

  @override
  void dispose() {
    _boardNameCtrl.dispose();
    _boardSlugCtrl.dispose();
    _topicTitleCtrl.dispose();
    _topicBodyCtrl.dispose();
    super.dispose();
  }

  void _syncSettingsFromBoard(Board? board, {bool force = false}) {
    if (board == null) return;
    if (!force && _settingsDirty && board.id == _settingsBoardId) return;
    _settingsBoardId = board.id;
    _settingsDirty = false;
    _settingsPosting = board.posting ?? BoardPosting.members;
    _settingsBotAccess = board.botAccess ?? BoardBotAccess.readPost;
    _settingsModeration = board.moderation ?? BoardModeration.none;
  }

  Future<void> _loadBoards({
    bool background = false,
    bool refreshSelf = true,
  }) async {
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
    if (refreshSelf) {
      final authState = ref.read(authStateProvider);
      if (authState.isSignedIn && !isUlid(authState.userId)) {
        final meState = ref.read(collabCurrentUserIdProvider);
        if (!meState.isLoading &&
            (meState.hasError || (meState.hasValue && meState.value == null))) {
          ref.invalidate(collabCurrentUserIdProvider);
        }
      }
    }
    try {
      final repo = ref.read(boardsRepositoryProvider);
      final boards = await repo.listBoards(discover: _discover ? true : null);
      String? activeId = _selectedBoardId;
      if (boards.isNotEmpty &&
          (activeId == null || !boards.any((b) => b.id == activeId))) {
        activeId = boards.first.id;
      } else if (boards.isEmpty) {
        activeId = null;
      }
      List<BoardTopic> topics = const <BoardTopic>[];
      List<BoardMember> members = const <BoardMember>[];
      if (activeId != null) {
        topics = await repo.listTopics(activeId, kind: _kindFilter);
        members = await repo.listMembers(activeId);
      }
      if (!mounted) return;
      final activeBoard = boards.cast<Board?>().firstWhere(
            (b) => b?.id == activeId,
            orElse: () => null,
          );
      setState(() {
        _boards = boards;
        _selectedBoardId = activeId;
        _topics = topics;
        _members = members;
        _syncSettingsFromBoard(activeBoard);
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
      final activeBoard = _boards.cast<Board?>().firstWhere(
            (b) => b?.id == boardId,
            orElse: () => null,
          );
      setState(() {
        _selectedBoardId = boardId;
        _topics = topics;
        _members = members;
        _syncSettingsFromBoard(activeBoard);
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
              visibility: _newBoardVisibility,
            ),
          );
      if (!mounted) return;
      _boardNameCtrl.clear();
      _boardSlugCtrl.clear();
      setState(() {
        _showCreateBoard = false;
        _newBoardVisibility = BoardVisibility.account;
        _selectedBoardId = created.id;
        _statusMessage = 'Created board ${created.name}.';
        _error = null;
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
        _error = null;
      });
      await _loadActiveBoardData(boardId);
    } catch (e) {
      if (!mounted) return;
      setState(() => _error = e.toString());
    }
  }

  Future<void> _saveBoardSettings(Board activeBoard) async {
    try {
      await ref.read(boardsRepositoryProvider).updateBoard(
            activeBoard.id,
            BoardUpdateRequest(
              posting: _settingsPosting,
              botAccess: _settingsBotAccess,
              moderation: _settingsModeration,
              expectedVersion: activeBoard.version,
            ),
          );
      if (!mounted) return;
      setState(() {
        _settingsDirty = false;
        _showSettings = false;
        _statusMessage = 'Saved board settings.';
        _error = null;
      });
      await _loadBoards(background: true);
    } on BoardConflictException catch (e) {
      if (!mounted) return;
      setState(() {
        _settingsDirty = false;
        _error =
            'Board settings conflict (409): ${e.message}. Reloaded latest board.';
      });
      await _loadBoards(background: true);
    } catch (e) {
      if (!mounted) return;
      setState(() => _error = e.toString());
    }
  }

  Future<void> _joinActiveBoard({
    required String? currentUserId,
    required List<Bot> availableBots,
  }) async {
    final boardId = _selectedBoardId;
    if (boardId == null) return;
    final memberId = _joinKind == BoardMemberKind.user
        ? (currentUserId ?? '')
        : (_joinBotId ?? (availableBots.isNotEmpty ? (availableBots.first.id ?? '') : ''));
    if (!isUlid(memberId)) {
      setState(() {
        _error = _joinKind == BoardMemberKind.user
            ? 'Signed-in user ID is unavailable or invalid.'
            : 'Select a bot with a valid ULID before joining.';
      });
      return;
    }
    try {
      final outcome = await ref.read(boardsRepositoryProvider).joinBoard(
            boardId,
            BoardJoinRequest(
              memberKind: _joinKind,
              memberId: memberId,
              mode: BoardMemberMode.subscribed,
              notify: BoardNotifyLevel.mentions,
            ),
          );
      if (!mounted) return;
      setState(() {
        _statusMessage = outcome.isPending
            ? 'Join request sent for approval.'
            : 'Joined board.';
        _error = null;
      });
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
    ref.listen<AsyncValue<CollabPushEvent>>(collabPushRefreshProvider, (_, next) {
      if (next.hasValue && mounted) {
        _loadBoards(background: true);
      }
    });

    final online = ref.watch(collabOnlineProvider);
    final permsAsync = ref.watch(shellPermissionsProvider);
    if (permsAsync.isLoading) {
      return const KeyedSubtree(
        key: Key('screen-boards'),
        child: HugoScreenStateView(
          status: HugoScreenStatus.loading,
          title: 'Message Boards',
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

    final selfUserId = ref.watch(collabCurrentUserIdProvider).asData?.value;
    final bots = ref.watch(botsSnapshotProvider).asData?.value.data ?? const <Bot>[];
    final validBots = bots.where((b) => isUlid(b.id)).toList(growable: false);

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

    final selectedBotId = _joinBotId != null &&
            validBots.any((b) => b.id == _joinBotId)
        ? _joinBotId
        : (validBots.isNotEmpty ? validBots.first.id : null);
    final canJoin = _joinKind == BoardMemberKind.user
        ? isUlid(selfUserId)
        : isUlid(selectedBotId);

    return KeyedSubtree(
      key: const Key('screen-boards'),
      child: LayoutBuilder(
        builder: (BuildContext context, BoxConstraints constraints) {
          final headerMax = constraints.maxHeight.isFinite
              ? constraints.maxHeight * 0.5
              : double.infinity;
          return Column(
            crossAxisAlignment: CrossAxisAlignment.stretch,
            children: <Widget>[
              ConstrainedBox(
                constraints: BoxConstraints(maxHeight: headerMax),
                child: SingleChildScrollView(
                  padding: const EdgeInsets.fromLTRB(16, 16, 16, 0),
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
                        label: 'New board',
                        size: HugoButtonSize.sm,
                        onPressed: () =>
                            setState(() => _showCreateBoard = !_showCreateBoard),
                      ),
                  ],
                ),
                if (_statusMessage != null) ...<Widget>[
                  const SizedBox(height: 8),
                  Row(
                    crossAxisAlignment: CrossAxisAlignment.center,
                    children: <Widget>[
                      HugoStatusPill(kind: HugoStatusKind.ok, label: 'OK'),
                      const SizedBox(width: 8),
                      Expanded(child: Text(_statusMessage!)),
                    ],
                  ),
                ],
                if (_error != null) ...<Widget>[
                  const SizedBox(height: 8),
                  Row(
                    crossAxisAlignment: CrossAxisAlignment.center,
                    children: <Widget>[
                      HugoStatusPill(
                        kind: HugoStatusKind.error,
                        label: 'Error',
                      ),
                      const SizedBox(width: 8),
                      Expanded(child: Text(_error!)),
                    ],
                  ),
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
                  Row(
                    children: <Widget>[
                      const Text('Visibility: '),
                      const SizedBox(width: 8),
                      DropdownButton<BoardVisibility>(
                        key: const Key('board-create-visibility'),
                        value: _newBoardVisibility,
                        items: <DropdownMenuItem<BoardVisibility>>[
                          for (final v in BoardVisibility.values)
                            DropdownMenuItem<BoardVisibility>(
                              value: v,
                              child: Text(v.value),
                            ),
                        ],
                        onChanged: (v) {
                          if (v != null) {
                            setState(() => _newBoardVisibility = v);
                          }
                        },
                      ),
                    ],
                  ),
                  const SizedBox(height: 8),
                  HugoButton(
                    key: const Key('board-create-submit'),
                    label: 'Save board',
                    size: HugoButtonSize.sm,
                    onPressed: _createBoard,
                  ),
                ],
              ],
            ),
                ),
              ),
          Expanded(
            child: HugoScreenStateView(
              status: screenStatus,
              title: 'Message Boards',
              emptyMessage: _discover
                  ? 'No discoverable boards found.'
                  : 'No message boards yet.',
              errorMessage: _error ?? 'Unable to load boards.',
              onRetry: _loadBoards,
              animateSkeleton: false,
              readyChild: SingleChildScrollView(
                padding: const EdgeInsets.all(16),
                child: Column(
                  crossAxisAlignment: CrossAxisAlignment.start,
                  children: <Widget>[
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
                              onPressed: () => setState(
                                () => _showCreateTopic = !_showCreateTopic,
                              ),
                            ),
                          if (canAdmin)
                            HugoButton(
                              label: 'Settings',
                              variant: HugoButtonVariant.secondary,
                              size: HugoButtonSize.sm,
                              onPressed: () => setState(() {
                                _showSettings = !_showSettings;
                                if (_showSettings) {
                                  _syncSettingsFromBoard(
                                    activeBoard,
                                    force: true,
                                  );
                                }
                              }),
                            ),
                        ],
                      ),
                      if (canAdmin && _showSettings) ...<Widget>[
                        const SizedBox(height: 8),
                        Wrap(
                          spacing: 12,
                          runSpacing: 8,
                          crossAxisAlignment: WrapCrossAlignment.center,
                          children: <Widget>[
                            Row(
                              mainAxisSize: MainAxisSize.min,
                              children: <Widget>[
                                const Text('Posting: '),
                                DropdownButton<BoardPosting>(
                                  key: const Key('board-settings-posting'),
                                  value: _settingsPosting,
                                  items: <DropdownMenuItem<BoardPosting>>[
                                    for (final p in BoardPosting.values)
                                      DropdownMenuItem<BoardPosting>(
                                        value: p,
                                        child: Text(p.value),
                                      ),
                                  ],
                                  onChanged: (v) {
                                    if (v != null) {
                                      setState(() {
                                        _settingsPosting = v;
                                        _settingsDirty = true;
                                      });
                                    }
                                  },
                                ),
                              ],
                            ),
                            Row(
                              mainAxisSize: MainAxisSize.min,
                              children: <Widget>[
                                const Text('Bot access: '),
                                DropdownButton<BoardBotAccess>(
                                  key: const Key('board-settings-bot-access'),
                                  value: _settingsBotAccess,
                                  items: <DropdownMenuItem<BoardBotAccess>>[
                                    for (final a in BoardBotAccess.values)
                                      DropdownMenuItem<BoardBotAccess>(
                                        value: a,
                                        child: Text(a.value),
                                      ),
                                  ],
                                  onChanged: (v) {
                                    if (v != null) {
                                      setState(() {
                                        _settingsBotAccess = v;
                                        _settingsDirty = true;
                                      });
                                    }
                                  },
                                ),
                              ],
                            ),
                            Row(
                              mainAxisSize: MainAxisSize.min,
                              children: <Widget>[
                                const Text('Moderation: '),
                                DropdownButton<BoardModeration>(
                                  key: const Key('board-settings-moderation'),
                                  value: _settingsModeration,
                                  items: <DropdownMenuItem<BoardModeration>>[
                                    for (final m in BoardModeration.values)
                                      DropdownMenuItem<BoardModeration>(
                                        value: m,
                                        child: Text(m.value),
                                      ),
                                  ],
                                  onChanged: (v) {
                                    if (v != null) {
                                      setState(() {
                                        _settingsModeration = v;
                                        _settingsDirty = true;
                                      });
                                    }
                                  },
                                ),
                              ],
                            ),
                          ],
                        ),
                        const SizedBox(height: 8),
                        HugoButton(
                          key: const Key('board-settings-save'),
                          label: 'Save settings',
                          size: HugoButtonSize.sm,
                          onPressed: () => _saveBoardSettings(activeBoard),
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
                      Wrap(
                        spacing: 8,
                        runSpacing: 8,
                        crossAxisAlignment: WrapCrossAlignment.center,
                        children: <Widget>[
                          Text(
                            'Members (${_members.length})',
                            style: Theme.of(context).textTheme.titleSmall,
                          ),
                          if (canWrite) ...<Widget>[
                            DropdownButton<BoardMemberKind>(
                              key: const Key('board-join-kind'),
                              value: _joinKind,
                              items: const <DropdownMenuItem<BoardMemberKind>>[
                                DropdownMenuItem<BoardMemberKind>(
                                  value: BoardMemberKind.user,
                                  child: Text('Join as me'),
                                ),
                                DropdownMenuItem<BoardMemberKind>(
                                  value: BoardMemberKind.bot,
                                  child: Text('Add bot'),
                                ),
                              ],
                              onChanged: (v) {
                                if (v != null) {
                                  setState(() => _joinKind = v);
                                }
                              },
                            ),
                            if (_joinKind == BoardMemberKind.bot &&
                                validBots.isNotEmpty)
                              DropdownButton<String>(
                                key: const Key('board-join-bot'),
                                value: selectedBotId,
                                items: <DropdownMenuItem<String>>[
                                  for (final b in validBots)
                                    DropdownMenuItem<String>(
                                      value: b.id!,
                                      child: Text(
                                        b.address ?? b.name ?? b.id!,
                                      ),
                                    ),
                                ],
                                onChanged: (v) => setState(() => _joinBotId = v),
                              ),
                            HugoButton(
                              key: const Key('board-join'),
                              label: 'Join board',
                              variant: HugoButtonVariant.secondary,
                              size: HugoButtonSize.sm,
                              onPressed: canJoin
                                  ? () => _joinActiveBoard(
                                        currentUserId: selfUserId,
                                        availableBots: validBots,
                                      )
                                  : null,
                            ),
                          ],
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
          ),
        ],
      );
        },
      ),
    );
  }
}
