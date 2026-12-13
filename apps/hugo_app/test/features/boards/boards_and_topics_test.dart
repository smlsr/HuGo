// Ticket: CAP-COLLAB-UI-04
import 'dart:async';
import 'dart:typed_data';

import 'package:flutter_riverpod/flutter_riverpod.dart';
import 'package:flutter_test/flutter_test.dart';
import 'package:hugo_api/hugo_api.dart';
import 'package:hugo_app/app/auth_state.dart';
import 'package:hugo_app/data/repos/collab_repositories.dart';
import 'package:hugo_app/features/boards/boards.dart';
import 'package:hugo_ui/hugo_ui.dart';
import 'package:material_ui/material_ui.dart';

class _FakeBoardsRepository implements BoardsRepository {
  _FakeBoardsRepository({
    List<Board>? boards,
    List<BoardTopic>? topics,
    List<BoardPost>? posts,
    List<BoardMember>? members,
    this.failList = false,
  })  : boards = boards ?? <Board>[],
        topics = topics ?? <BoardTopic>[],
        posts = posts ?? <BoardPost>[],
        members = members ?? <BoardMember>[];

  final List<Board> boards;
  final List<BoardTopic> topics;
  final List<BoardPost> posts;
  final List<BoardMember> members;
  bool failList;
  int listBoardsCalls = 0;
  int downloadCalls = 0;
  bool settingsSaved = false;

  @override
  Future<List<Board>> listBoards({bool? discover}) async {
    listBoardsCalls += 1;
    if (failList) throw const CollabApiException('Boards unavailable');
    return List<Board>.from(boards);
  }

  @override
  Future<Board> createBoard(BoardCreateRequest request) async {
    final created = Board(
      id: 'brd-new',
      tier: BoardTier.community,
      slug: request.slug,
      name: request.name,
      visibility: request.visibility,
      version: 1,
    );
    boards.add(created);
    return created;
  }

  @override
  Future<Board> updateBoard(String boardId, BoardUpdateRequest request) async {
    settingsSaved = true;
    return boards.firstWhere((b) => b.id == boardId);
  }

  @override
  Future<List<BoardTopic>> listTopics(
    String boardId, {
    BoardTopicKind? kind,
    BoardTopicState? state,
  }) async {
    return topics
        .where(
          (t) =>
              t.boardId == boardId &&
              (kind == null || t.kind == kind) &&
              (state == null || t.state == state),
        )
        .toList(growable: false);
  }

  @override
  Future<BoardTopic> createTopic(
    String boardId,
    BoardTopicCreateRequest request,
  ) async {
    final created = BoardTopic(
      id: 'top-new',
      boardId: boardId,
      kind: request.kind,
      title: request.title,
      state: request.kind == BoardTopicKind.task
          ? BoardTopicState.ready
          : BoardTopicState.open,
      version: 1,
    );
    topics.add(created);
    return created;
  }

  @override
  Future<BoardTopic> getTopic(String boardId, String topicId) async {
    if (failList) throw const CollabApiException('Topic load error');
    return topics.firstWhere((t) => t.id == topicId);
  }

  @override
  Future<BoardTopic> updateTopic(
    String boardId,
    String topicId,
    BoardTopicUpdateRequest request,
  ) async {
    final idx = topics.indexWhere((t) => t.id == topicId);
    final cur = topics[idx];
    final updated = cur.copyWith(
      state: request.state ?? cur.state,
      acceptedPostId: request.acceptedPostId ?? cur.acceptedPostId,
      version: (cur.version ?? 1) + 1,
    );
    topics[idx] = updated;
    return updated;
  }

  @override
  Future<BoardTopic> moderateTopic(
    String boardId,
    String topicId,
    BoardTopicModerateRequest request,
  ) async {
    final idx = topics.indexWhere((t) => t.id == topicId);
    final cur = topics[idx];
    final updated = cur.copyWith(
      pinned: request.action == BoardModerationAction.pin,
    );
    topics[idx] = updated;
    return updated;
  }

  @override
  Future<List<BoardPost>> listPosts(String boardId, String topicId) async {
    return posts.where((p) => p.topicId == topicId).toList(growable: false);
  }

  @override
  Future<BoardPost> createPost(
    String boardId,
    String topicId,
    BoardPostCreateRequest request,
  ) async {
    final created = BoardPost(
      id: 'post-${posts.length + 1}',
      topicId: topicId,
      boardId: boardId,
      authorKind: BoardAuthorKind.user,
      authorId: 'owner@acme.test',
      authorAddress: '@owner',
      body: request.body,
      delivery: BoardPostDelivery.delivered,
    );
    posts.add(created);
    return created;
  }

  @override
  Future<BoardPost> moderatePost(
    String boardId,
    String postId,
    BoardPostModerateRequest request,
  ) async {
    final idx = posts.indexWhere((p) => p.id == postId);
    final cur = posts[idx];
    final updated = cur.copyWith(
      delivery: request.action == BoardPostModerationAction.hide_
          ? BoardPostDelivery.hidden
          : BoardPostDelivery.delivered,
    );
    posts[idx] = updated;
    return updated;
  }

  @override
  Future<List<BoardMember>> listMembers(String boardId) async {
    return List<BoardMember>.from(members);
  }

  @override
  Future<BoardMember> joinBoard(
    String boardId,
    BoardJoinRequest request,
  ) async {
    final m = BoardMember(
      boardId: boardId,
      memberKind: request.memberKind,
      memberId: request.memberId,
      mode: request.mode ?? BoardMemberMode.subscribed,
      notify: request.notify ?? BoardNotifyLevel.mentions,
    );
    members.add(m);
    return m;
  }

  @override
  Future<void> leaveBoard(
    String boardId,
    BoardMemberKind memberKind,
    String memberId,
  ) async {
    members.removeWhere(
      (m) => m.memberKind == memberKind && m.memberId == memberId,
    );
  }

  @override
  Future<BoardMember> putSubscription(
    String boardId,
    BoardMemberKind memberKind,
    String memberId,
    BoardSubscriptionPutRequest request,
  ) async {
    final idx = members.indexWhere(
      (m) => m.memberKind == memberKind && m.memberId == memberId,
    );
    final updated = members[idx].copyWith(mode: request.mode);
    members[idx] = updated;
    return updated;
  }

  @override
  Future<List<AddressDirectoryEntry>> listAddresses() async =>
      const <AddressDirectoryEntry>[];

  @override
  Future<Attachment> addConversationAttachment(
    String conversationId,
    AddAttachmentRequest request,
  ) async {
    return Attachment(
      id: 'att-conv-1',
      direction: AttachmentDirection.input,
      role: request.role ?? AttachmentRole.input,
      source_: AttachmentSource.user,
      filename: request.filename,
      mimeType: request.mimeType,
      sizeBytes: request.sizeBytes,
      sha256: request.sha256,
    );
  }

  @override
  Future<Uint8List> downloadAttachment(String attachmentId) async {
    downloadCalls += 1;
    return Uint8List.fromList(<int>[1, 2, 3]);
  }
}

ShellPermissions _perms(List<String> list) => ShellPermissions.fromPayload(
      <String, Object?>{'permissions': list},
    );

Widget _wrapScreen({
  required Widget child,
  required BoardsRepository repo,
  required ShellPermissions permissions,
  bool online = true,
  Stream<String>? pushStream,
}) {
  return ProviderScope(
    key: UniqueKey(),
    overrides: [
      boardsRepositoryProvider.overrideWithValue(repo),
      shellPermissionsProvider.overrideWith((ref) async => permissions),
      collabOnlineProvider.overrideWithValue(online),
      collabPushRefreshProvider.overrideWith(
        (ref) => pushStream ?? const Stream<String>.empty(),
      ),
    ],
    child: MaterialApp(
      theme: HugoTheme.build(mode: HugoThemeMode.light),
      home: Scaffold(body: child),
    ),
  );
}

void main() {
  group('CAP-COLLAB-UI-04 — Flutter Boards (S47) and Board Topics (S48)', () {
    testWidgets(
      'CAP-COLLAB-UI-04 AC3 offline device opening S47 renders offline state without crash',
      (WidgetTester tester) async {
        final repo = _FakeBoardsRepository(
          boards: <Board>[
            Board(
              id: 'brd-1',
              tier: BoardTier.accountAll,
              slug: 'all',
              name: 'All Hands',
              version: 1,
            ),
          ],
        );

        await tester.pumpWidget(
          _wrapScreen(
            child: const BoardsScreen(),
            repo: repo,
            permissions: _perms(const <String>['board:read']),
            online: false,
          ),
        );
        await tester.pumpAndSettle();

        expect(find.byKey(const Key('screen-boards')), findsOneWidget);
        expect(find.byKey(const Key('screen-state-offline')), findsOneWidget);
        expect(find.byKey(const Key('offline-banner')), findsOneWidget);
        expect(find.text('Offline'), findsOneWidget);
      },
    );

    testWidgets(
      'CAP-COLLAB-UI-04 S47 covers ready, empty, error, Casbin gating, push refresh, and all clickables',
      (WidgetTester tester) async {
        tester.view.physicalSize = const Size(1000, 1400);
        tester.view.devicePixelRatio = 1.0;
        addTearDown(() {
          tester.view.resetPhysicalSize();
          tester.view.resetDevicePixelRatio();
        });

        final pushCtrl = StreamController<String>.broadcast();
        addTearDown(pushCtrl.close);

        final repo = _FakeBoardsRepository(
          boards: <Board>[
            Board(
              id: 'brd-ops',
              tier: BoardTier.community,
              slug: 'ops',
              name: 'Ops Community',
              version: 1,
            ),
          ],
          topics: <BoardTopic>[
            BoardTopic(
              id: 'top-1',
              boardId: 'brd-ops',
              kind: BoardTopicKind.task,
              title: 'Verify nightly backups',
              state: BoardTopicState.ready,
              version: 1,
            ),
          ],
          members: <BoardMember>[
            BoardMember(
              boardId: 'brd-ops',
              memberKind: BoardMemberKind.bot,
              memberId: 'atlas',
              mode: BoardMemberMode.subscribed,
              notify: BoardNotifyLevel.all,
            ),
          ],
        );

        String? openedTopic;
        await tester.pumpWidget(
          _wrapScreen(
            child: BoardsScreen(
              onOpenTopic: (b, t) => openedTopic = '$b/$t',
            ),
            repo: repo,
            permissions: _perms(
              const <String>['board:read', 'board:write', 'board:admin'],
            ),
            pushStream: pushCtrl.stream,
          ),
        );
        await tester.pumpAndSettle();

        expect(find.byKey(const Key('screen-state-ready')), findsOneWidget);
        expect(find.text('Ops Community'), findsWidgets);
        expect(find.text('Community'), findsOneWidget);
        expect(find.byKey(const Key('board-row')), findsOneWidget);
        expect(find.byKey(const Key('board-discover-toggle')), findsOneWidget);
        expect(find.byKey(const Key('board-create')), findsOneWidget);
        expect(find.byKey(const Key('board-topic-new')), findsOneWidget);
        expect(find.byKey(const Key('board-topic-filter')), findsOneWidget);
        expect(find.byKey(const Key('board-join')), findsOneWidget);
        expect(find.byKey(const Key('board-member-subscription')), findsOneWidget);
        expect(find.byKey(const Key('board-leave')), findsOneWidget);

        // Push-driven refresh triggers reload without user tap.
        final beforePush = repo.listBoardsCalls;
        pushCtrl.add('board.topic.created');
        await tester.pumpAndSettle();
        expect(repo.listBoardsCalls, greaterThan(beforePush));

        // Tap topic row navigates to S48.
        await tester.tap(find.byKey(const Key('board-topic-row')));
        await tester.pumpAndSettle();
        expect(openedTopic, equals('brd-ops/top-1'));

        // Cycle member subscription.
        await tester.ensureVisible(
          find.byKey(const Key('board-member-subscription')),
        );
        await tester.tap(find.byKey(const Key('board-member-subscription')));
        await tester.pumpAndSettle();
        expect(find.text('digest'), findsOneWidget);

        // Read-only viewer hides board:admin and board:write actions.
        await tester.pumpWidget(
          _wrapScreen(
            child: const BoardsScreen(),
            repo: repo,
            permissions: _perms(const <String>['board:read']),
          ),
        );
        await tester.pumpAndSettle();
        expect(find.byKey(const Key('board-create')), findsNothing);
        expect(find.byKey(const Key('board-topic-new')), findsNothing);
        expect(find.byKey(const Key('board-join')), findsNothing);

        // Empty state when no boards exist.
        await tester.pumpWidget(
          _wrapScreen(
            child: const BoardsScreen(),
            repo: _FakeBoardsRepository(),
            permissions: _perms(const <String>['board:read']),
          ),
        );
        await tester.pumpAndSettle();
        expect(find.byKey(const Key('screen-state-empty')), findsOneWidget);

        // Error state when repository throws.
        await tester.pumpWidget(
          _wrapScreen(
            child: const BoardsScreen(),
            repo: _FakeBoardsRepository(failList: true),
            permissions: _perms(const <String>['board:read']),
          ),
        );
        await tester.pumpAndSettle();
        expect(find.byKey(const Key('screen-state-error')), findsOneWidget);
      },
    );

    testWidgets(
      'CAP-COLLAB-UI-04 S48 BoardTopicScreen claims task, posts reply, attaches, moderates, and downloads',
      (WidgetTester tester) async {
        tester.view.physicalSize = const Size(1000, 1400);
        tester.view.devicePixelRatio = 1.0;
        addTearDown(() {
          tester.view.resetPhysicalSize();
          tester.view.resetDevicePixelRatio();
        });

        final repo = _FakeBoardsRepository(
          topics: <BoardTopic>[
            BoardTopic(
              id: 'top-task',
              boardId: 'brd-ops',
              conversationId: 'conv-top-task',
              kind: BoardTopicKind.task,
              title: 'Rotate staging certificates',
              state: BoardTopicState.ready,
              version: 1,
            ),
          ],
          posts: <BoardPost>[
            BoardPost(
              id: 'post-1',
              topicId: 'top-task',
              boardId: 'brd-ops',
              authorKind: BoardAuthorKind.bot,
              authorId: 'atlas',
              authorAddress: '@atlas',
              body: 'Checklist uploaded.',
              tainted: true,
              delivery: BoardPostDelivery.delivered,
              attachments: <Attachment>[
                Attachment(
                  id: 'att-1',
                  direction: AttachmentDirection.output,
                  role: AttachmentRole.report,
                  source_: AttachmentSource.board,
                  filename: 'cert-audit.pdf',
                  mimeType: 'application/pdf',
                  sizeBytes: 2048,
                  sha256: 'c' * 64,
                ),
              ],
            ),
          ],
        );

        await tester.pumpWidget(
          _wrapScreen(
            child: const BoardTopicScreen(
              boardId: 'brd-ops',
              topicId: 'top-task',
            ),
            repo: repo,
            permissions: _perms(
              const <String>['board:read', 'board:write', 'board:admin'],
            ),
          ),
        );
        await tester.pumpAndSettle();

        expect(find.byKey(const Key('screen-board-topic')), findsOneWidget);
        expect(find.text('Untrusted'), findsOneWidget);

        // Claim task moves state to working -> rendered as "Claimed".
        await tester.tap(find.byKey(const Key('board-topic-state')));
        await tester.pumpAndSettle();
        expect(find.text('Claimed'), findsOneWidget);

        // Pin topic + download attachment + moderate post.
        await tester.tap(find.byKey(const Key('board-topic-pin')));
        await tester.pumpAndSettle();
        expect(find.text('Pinned'), findsOneWidget);

        await tester.tap(find.byKey(const Key('board-attachment-open')));
        await tester.pumpAndSettle();
        expect(repo.downloadCalls, equals(1));

        await tester.tap(find.byKey(const Key('board-post-moderate')));
        await tester.pumpAndSettle();
        expect(find.text('Hidden'), findsOneWidget);

        // Attach + compose + send reply.
        await tester.tap(find.byKey(const Key('board-post-attach')));
        await tester.pumpAndSettle();
        await tester.enterText(
          find.byKey(const Key('board-post-compose')),
          'Done rotating certificates.',
        );
        await tester.tap(find.byKey(const Key('board-post-send')));
        await tester.pumpAndSettle();
        expect(find.text('Done rotating certificates.'), findsOneWidget);
      },
    );
  });
}
