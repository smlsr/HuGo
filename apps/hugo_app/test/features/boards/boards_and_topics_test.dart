// Ticket: CAP-COLLAB-UI-04
import 'dart:async';
import 'dart:convert';
import 'dart:typed_data';

import 'package:dio/dio.dart';
import 'package:flutter_riverpod/flutter_riverpod.dart';
import 'package:flutter_test/flutter_test.dart';
import 'package:hugo_api/hugo_api.dart';
import 'package:hugo_app/app/auth_state.dart';
import 'package:hugo_app/data/api_provider.dart';
import 'package:hugo_app/data/repos/bot_repository.dart';
import 'package:hugo_app/data/repos/collab_repositories.dart';
import 'package:hugo_app/data/repos/repo_result.dart';
import 'package:hugo_app/features/boards/boards.dart';
import 'package:hugo_ui/hugo_ui.dart';
import 'package:material_ui/material_ui.dart';

import '../collab_ids.dart';

class _FakeBoardsRepository implements BoardsRepository {
  _FakeBoardsRepository({
    List<Board>? boards,
    List<BoardTopic>? topics,
    List<BoardPost>? posts,
    List<BoardMember>? members,
    this.conflictSettingsOnce = false,
    this.pendingJoin = false,
  })  : boards = boards ?? <Board>[],
        topics = topics ?? <BoardTopic>[],
        posts = posts ?? <BoardPost>[],
        members = members ?? <BoardMember>[];

  final List<Board> boards;
  final List<BoardTopic> topics;
  final List<BoardPost> posts;
  final List<BoardMember> members;
  bool failList = false;
  bool conflictSettingsOnce;
  bool pendingJoin;
  int listBoardsCalls = 0;
  int downloadCalls = 0;
  final List<BoardCreateRequest> createdBoards = <BoardCreateRequest>[];
  final List<BoardUpdateRequest> updatedBoards = <BoardUpdateRequest>[];
  final List<BoardJoinRequest> joinRequests = <BoardJoinRequest>[];
  final List<BoardPostModerationAction> moderatedPostActions =
      <BoardPostModerationAction>[];
  final List<(String, AddAttachmentRequest)> attachedConversations =
      <(String, AddAttachmentRequest)>[];

  @override
  Future<List<Board>> listBoards({bool? discover}) async {
    listBoardsCalls += 1;
    if (failList) throw const CollabApiException('Boards unavailable');
    return List<Board>.from(boards);
  }

  @override
  Future<Board> createBoard(BoardCreateRequest request) async {
    createdBoards.add(request);
    final created = Board(
      id: '01J0SEED000000000000BRD099',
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
    updatedBoards.add(request);
    if (conflictSettingsOnce) {
      conflictSettingsOnce = false;
      throw const BoardConflictException('stale board version');
    }
    final idx = boards.indexWhere((b) => b.id == boardId);
    final cur = boards[idx];
    final updated = cur.copyWith(
      posting: request.posting ?? cur.posting,
      botAccess: request.botAccess ?? cur.botAccess,
      moderation: request.moderation ?? cur.moderation,
      version: (cur.version ?? 1) + 1,
    );
    boards[idx] = updated;
    return updated;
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
      id: '01J0SEED000000000000BTP099',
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
      id: '01J0SEED000000000000PST09${posts.length + 1}',
      topicId: topicId,
      boardId: boardId,
      authorKind: BoardAuthorKind.user,
      authorId: CollabIds.ownerUser,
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
    moderatedPostActions.add(request.action);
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
  Future<BoardJoinOutcome> joinBoard(
    String boardId,
    BoardJoinRequest request,
  ) async {
    joinRequests.add(request);
    if (pendingJoin) {
      return BoardJoinOutcome.pending(
        BoardJoinPending(
          status: BoardJoinPendingStatusEnum.pendingApproval,
          boardId: boardId,
          memberKind: request.memberKind,
          memberId: request.memberId,
          peerRequestId: '01J0SEED000000000000PRQ001',
        ),
      );
    }
    final m = BoardMember(
      boardId: boardId,
      memberKind: request.memberKind,
      memberId: request.memberId,
      mode: request.mode ?? BoardMemberMode.subscribed,
      notify: request.notify ?? BoardNotifyLevel.mentions,
    );
    members.add(m);
    return BoardJoinOutcome.joined(m);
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
    attachedConversations.add((conversationId, request));
    return Attachment(
      id: CollabIds.attachment2,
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

class _FakeBlobsRepository implements CollabBlobsRepository {
  final List<CollabPickedFile> uploaded = <CollabPickedFile>[];

  @override
  Future<UploadedBlobDescriptor> uploadPickedFile(CollabPickedFile file) async {
    uploaded.add(file);
    return UploadedBlobDescriptor(
      sha256:
          'b94d27b9934d3e08a52e52d7da7dabfac484efe37a5380ee9088f7ace2efcde9',
      filename: file.filename,
      mimeType: file.mimeType,
      sizeBytes: file.bytes.length,
    );
  }

  @override
  void close() {}
}

class _FixedAuthController extends AuthStateController {
  _FixedAuthController(this._state);
  final AuthState _state;

  @override
  AuthState build() => _state;
}

ShellPermissions _perms(List<String> list) => ShellPermissions.fromPayload(
      <String, Object?>{'permissions': list},
    );

Widget _wrapScreen({
  required Widget child,
  required BoardsRepository repo,
  required Future<ShellPermissions> Function() permissionsFuture,
  CollabBlobsRepository? blobsRepo,
  CollabFilePicker? filePicker,
  CollabFileSaver? fileSaver,
  bool online = true,
  Stream<CollabPushEvent>? pushStream,
  List<Bot> bots = const <Bot>[],
  AuthState? authState,
  Future<String?> Function()? currentUserIdOverride,
}) {
  return ProviderScope(
    key: UniqueKey(),
    overrides: [
      authStateProvider.overrideWith(
        () => _FixedAuthController(
          authState ??
              const AuthState.signedIn(
                accountId: CollabIds.accountAcme,
                userId: CollabIds.ownerUser,
                displayName: 'Owner',
              ),
        ),
      ),
      if (currentUserIdOverride != null)
        collabCurrentUserIdProvider.overrideWith(
          (ref) => currentUserIdOverride(),
        ),
      boardsRepositoryProvider.overrideWithValue(repo),
      if (blobsRepo != null)
        collabBlobsRepositoryProvider.overrideWithValue(blobsRepo),
      if (filePicker != null)
        collabFilePickerProvider.overrideWithValue(filePicker),
      if (fileSaver != null)
        collabFileSaverProvider.overrideWithValue(fileSaver),
      botsSnapshotProvider.overrideWith(
        (ref) => Stream<CachedSnapshot<List<Bot>>>.value(
          CachedSnapshot<List<Bot>>(data: bots, source: DataSource.network),
        ),
      ),
      shellPermissionsProvider.overrideWith((ref) => permissionsFuture()),
      collabOnlineProvider.overrideWithValue(online),
      collabPushRefreshProvider.overrideWith(
        (ref) => pushStream ?? const Stream<CollabPushEvent>.empty(),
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
              id: CollabIds.boardAccountAll,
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
            permissionsFuture: () async => _perms(const <String>['board:read']),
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
      'CAP-COLLAB-UI-04 AC-A4/A5/A6/A10/A12/A21/X10/X11 S47 toolbar stays usable when empty, visibility defaults account, settings send expected_version & handle 409, join uses user ULID, push refreshes in background, denied makes 0 calls',
      (WidgetTester tester) async {
        tester.view.physicalSize = const Size(1000, 1600);
        tester.view.devicePixelRatio = 1.0;
        addTearDown(() {
          tester.view.resetPhysicalSize();
          tester.view.resetDevicePixelRatio();
        });

        // A21/X8: While permissions are pending, renders loading (never error); when denied, fires 0 API calls.
        final pendingPerm = Completer<ShellPermissions>();
        final deniedRepo = _FakeBoardsRepository();
        await tester.pumpWidget(
          _wrapScreen(
            child: const BoardsScreen(),
            repo: deniedRepo,
            permissionsFuture: () => pendingPerm.future,
          ),
        );
        await tester.pump();
        expect(find.byKey(const Key('screen-state-loading')), findsOneWidget);
        pendingPerm.complete(_perms(const <String>['self:read']));
        await tester.pumpAndSettle();
        expect(find.byKey(const Key('screen-state-error')), findsOneWidget);
        expect(deniedRepo.listBoardsCalls, equals(0));

        // A5/X10 & A10: Empty boards still exposes board-discover-toggle & board-create form with account visibility default.
        final emptyRepo = _FakeBoardsRepository();
        await tester.pumpWidget(
          _wrapScreen(
            child: const BoardsScreen(),
            repo: emptyRepo,
            permissionsFuture: () async => _perms(
              const <String>['board:read', 'board:write', 'board:admin'],
            ),
          ),
        );
        await tester.pumpAndSettle();
        expect(find.byKey(const Key('screen-state-empty')), findsOneWidget);
        expect(find.byKey(const Key('board-discover-toggle')), findsOneWidget);
        await tester.tap(find.byKey(const Key('board-create')));
        await tester.pumpAndSettle();
        expect(find.byKey(const Key('board-create-visibility')), findsOneWidget);
        await tester.enterText(
          find.byKey(const Key('board-create-name')),
          'Release Desk',
        );
        await tester.tap(find.byKey(const Key('board-create-submit')));
        await tester.pumpAndSettle();
        expect(emptyRepo.createdBoards, hasLength(1));
        expect(
          emptyRepo.createdBoards.first.visibility,
          equals(BoardVisibility.account),
        );

        // Full board interactions: A4 user ULID join, A6/X11 settings + 409, A12 background push refresh.
        final pushCtrl = StreamController<CollabPushEvent>.broadcast();
        addTearDown(pushCtrl.close);
        final repo = _FakeBoardsRepository(
          boards: <Board>[
            Board(
              id: CollabIds.boardGoAgents,
              tier: BoardTier.community,
              slug: 'ops',
              name: 'Ops Community',
              posting: BoardPosting.members,
              botAccess: BoardBotAccess.readPost,
              moderation: BoardModeration.none,
              version: 3,
            ),
          ],
          topics: <BoardTopic>[
            BoardTopic(
              id: CollabIds.topic1,
              boardId: CollabIds.boardGoAgents,
              kind: BoardTopicKind.task,
              title: 'Verify nightly backups',
              state: BoardTopicState.ready,
              version: 1,
            ),
          ],
          members: <BoardMember>[
            BoardMember(
              boardId: CollabIds.boardGoAgents,
              memberKind: BoardMemberKind.bot,
              memberId: CollabIds.botAtlas,
              mode: BoardMemberMode.subscribed,
              notify: BoardNotifyLevel.all,
            ),
          ],
          conflictSettingsOnce: true,
        );

        String? openedTopic;
        await tester.pumpWidget(
          _wrapScreen(
            child: BoardsScreen(
              onOpenTopic: (b, t) => openedTopic = '$b/$t',
            ),
            repo: repo,
            bots: <Bot>[
              Bot(id: CollabIds.botAtlas, name: 'Atlas', address: '@atlas'),
              Bot(id: CollabIds.botScout, name: 'Scout', address: '@scout'),
            ],
            permissionsFuture: () async => _perms(
              const <String>['board:read', 'board:write', 'board:admin'],
            ),
            pushStream: pushCtrl.stream,
          ),
        );
        await tester.pumpAndSettle();

        // A12 & R2-1: Consecutive same-type pushes both trigger background reloads without flashing loading skeleton
        final beforePush = repo.listBoardsCalls;
        pushCtrl.add(const CollabPushEvent(1, 'board.topic.updated'));
        await tester.pump();
        expect(find.byKey(const Key('screen-state-loading')), findsNothing);
        await tester.pumpAndSettle();
        expect(repo.listBoardsCalls, equals(beforePush + 1));
        pushCtrl.add(const CollabPushEvent(2, 'board.topic.updated'));
        await tester.pumpAndSettle();
        expect(repo.listBoardsCalls, equals(beforePush + 2));

        // A6/X11: Settings dropdowns present, sends expectedVersion: 3, surfaces 409 conflict
        await tester.tap(find.text('Settings'));
        await tester.pumpAndSettle();
        expect(find.byKey(const Key('board-settings-posting')), findsOneWidget);
        expect(find.byKey(const Key('board-settings-bot-access')), findsOneWidget);
        expect(find.byKey(const Key('board-settings-moderation')), findsOneWidget);
        await tester.tap(find.byKey(const Key('board-settings-save')));
        await tester.pumpAndSettle();
        expect(repo.updatedBoards.first.expectedVersion, equals(3));
        expect(find.textContaining('conflict (409)'), findsOneWidget);

        // A4: Join uses authenticated user ULID (never email)
        await tester.ensureVisible(find.byKey(const Key('board-join')));
        await tester.tap(find.byKey(const Key('board-join')));
        await tester.pumpAndSettle();
        expect(repo.joinRequests.first.memberKind, equals(BoardMemberKind.user));
        expect(repo.joinRequests.first.memberId, equals(CollabIds.ownerUser));

        // Tap topic row navigates to S48
        await tester.tap(find.byKey(const Key('board-topic-row')));
        await tester.pumpAndSettle();
        expect(
          openedTopic,
          equals('${CollabIds.boardGoAgents}/${CollabIds.topic1}'),
        );
      },
    );

    testWidgets(
      'CAP-COLLAB-UI-04 AC-A7/A8/B10 S48 uses real 3-step blob upload on conversationId, unique attachment key, approve on pending_moderation, and disables attach when conversationId is null',
      (WidgetTester tester) async {
        tester.view.physicalSize = const Size(1000, 1500);
        tester.view.devicePixelRatio = 1.0;
        addTearDown(() {
          tester.view.resetPhysicalSize();
          tester.view.resetDevicePixelRatio();
        });

        final blobsRepo = _FakeBlobsRepository();
        final savedDownloads = <String>[];
        final repo = _FakeBoardsRepository(
          topics: <BoardTopic>[
            BoardTopic(
              id: CollabIds.topic1,
              boardId: CollabIds.boardGoAgents,
              conversationId: CollabIds.conversation1,
              kind: BoardTopicKind.task,
              title: 'Rotate staging certificates',
              state: BoardTopicState.ready,
              version: 1,
            ),
          ],
          posts: <BoardPost>[
            BoardPost(
              id: CollabIds.post1,
              topicId: CollabIds.topic1,
              boardId: CollabIds.boardGoAgents,
              authorKind: BoardAuthorKind.bot,
              authorId: CollabIds.botAtlas,
              authorAddress: '@atlas',
              body: 'Checklist uploaded.',
              tainted: true,
              delivery: BoardPostDelivery.pendingModeration,
              attachments: <Attachment>[
                Attachment(
                  id: CollabIds.attachment1,
                  direction: AttachmentDirection.output,
                  role: AttachmentRole.report,
                  source_: AttachmentSource.board,
                  filename: 'cert-audit.pdf',
                  mimeType: 'application/pdf',
                  sizeBytes: 2048,
                  sha256:
                      'e3b0c44298fc1c149afbf4c8996fb92427ae41e4649b934ca495991b7852b855',
                ),
              ],
            ),
          ],
        );

        await tester.pumpWidget(
          _wrapScreen(
            child: const BoardTopicScreen(
              boardId: CollabIds.boardGoAgents,
              topicId: CollabIds.topic1,
            ),
            repo: repo,
            blobsRepo: blobsRepo,
            filePicker: (_) async => CollabPickedFile(
              filename: 'notes.txt',
              mimeType: 'text/plain',
              bytes: Uint8List.fromList(utf8.encode('hello world')),
            ),
            fileSaver: (_, filename, bytes) async {
              savedDownloads.add('$filename:${bytes.length}');
            },
            permissionsFuture: () async => _perms(
              const <String>[
                'board:read',
                'board:write',
                'board:admin',
                'attachment:read',
                'attachment:write',
                'blob:write',
              ],
            ),
          ),
        );
        await tester.pumpAndSettle();

        expect(find.byKey(const Key('screen-board-topic')), findsOneWidget);
        expect(find.text('Untrusted'), findsOneWidget);

        // B10: Approve button visible for pendingModeration post
        await tester.tap(find.byKey(const Key('board-post-approve')));
        await tester.pumpAndSettle();
        expect(
          repo.moderatedPostActions,
          contains(BoardPostModerationAction.approve),
        );

        // Claim task -> Claimed
        await tester.tap(find.byKey(const Key('board-topic-state')));
        await tester.pumpAndSettle();
        expect(find.text('Claimed'), findsOneWidget);

        // A8: Unique per-attachment key downloads and calls collabFileSaverProvider
        await tester.tap(
          find.byKey(const Key('board-attachment-open-${CollabIds.attachment1}')),
        );
        await tester.pumpAndSettle();
        expect(repo.downloadCalls, equals(1));
        expect(savedDownloads, equals(<String>['cert-audit.pdf:3']));

        // A7: Real blob upload attaches to topic.conversationId with computed SHA-256
        await tester.tap(find.byKey(const Key('board-post-attach')));
        await tester.pumpAndSettle();
        expect(blobsRepo.uploaded, hasLength(1));
        expect(repo.attachedConversations, hasLength(1));
        expect(
          repo.attachedConversations.first.$1,
          equals(CollabIds.conversation1),
        );
        expect(
          repo.attachedConversations.first.$2.sha256,
          equals(
            'b94d27b9934d3e08a52e52d7da7dabfac484efe37a5380ee9088f7ace2efcde9',
          ),
        );

        await tester.enterText(
          find.byKey(const Key('board-post-compose')),
          'Done rotating certificates.',
        );
        await tester.tap(find.byKey(const Key('board-post-send')));
        await tester.pumpAndSettle();
        expect(find.text('Done rotating certificates.'), findsOneWidget);

        // A7: Topic without conversationId disables board-post-attach
        final noConvRepo = _FakeBoardsRepository(
          topics: <BoardTopic>[
            BoardTopic(
              id: CollabIds.topic1,
              boardId: CollabIds.boardGoAgents,
              kind: BoardTopicKind.discussion,
              title: 'No conversation topic',
              state: BoardTopicState.open,
              version: 1,
            ),
          ],
        );
        await tester.pumpWidget(
          _wrapScreen(
            child: const BoardTopicScreen(
              boardId: CollabIds.boardGoAgents,
              topicId: CollabIds.topic1,
            ),
            repo: noConvRepo,
            blobsRepo: blobsRepo,
            permissionsFuture: () async => _perms(
              const <String>[
                'board:read',
                'board:write',
                'attachment:write',
                'blob:write',
              ],
            ),
          ),
        );
        await tester.pumpAndSettle();
        final attachBtn = tester.widget<HugoButton>(
          find.byKey(const Key('board-post-attach')),
        );
        expect(attachBtn.onPressed, isNull);
      },
    );

    test(
      'CAP-COLLAB-UI-04 R2-2b: collabCurrentUserIdProvider falls back to GET /api/v1/me when authState.userId is null',
      () async {
        final dio = Dio(BaseOptions(baseUrl: 'https://hugo.localtest.me'));
        dio.httpClientAdapter = _StaticMeHttpAdapter(CollabIds.ownerUser);
        final container = ProviderContainer(
          overrides: [
            authStateProvider.overrideWith(
              () => _FixedAuthController(
                const AuthState.signedIn(
                  accountId: CollabIds.accountAcme,
                  userId: null,
                  displayName: 'Owner',
                ),
              ),
            ),
            hugoApiProvider.overrideWithValue(HugoApi(dio: dio)),
          ],
        );
        addTearDown(container.dispose);
        final resolvedId =
            await container.read(collabCurrentUserIdProvider.future);
        expect(resolvedId, equals(CollabIds.ownerUser));
      },
    );

    testWidgets(
      'CAP-COLLAB-UI-04 R2-2/R2-4/R2-5/R2-6 & 202: getMe fallback resolves userId & handles 202 join pending, CollabFilePathDialog disposes safely, settings preserve dirty edits across push, and compact viewport scrolls cleanly',
      (WidgetTester tester) async {
        // R2-2a & 202: BoardsScreen with authState.userId == null uses collabCurrentUserIdProvider and handles HTTP 202 BoardJoinPending
        tester.view.physicalSize = const Size(1000, 1500);
        tester.view.devicePixelRatio = 1.0;
        addTearDown(() {
          tester.view.resetPhysicalSize();
          tester.view.resetDevicePixelRatio();
        });

        final pushCtrl = StreamController<CollabPushEvent>.broadcast();
        addTearDown(pushCtrl.close);
        final repo = _FakeBoardsRepository(
          boards: <Board>[
            Board(
              id: CollabIds.boardGoAgents,
              tier: BoardTier.community,
              slug: 'ops',
              name: 'Ops Community',
              posting: BoardPosting.members,
              botAccess: BoardBotAccess.readPost,
              moderation: BoardModeration.none,
              version: 3,
            ),
          ],
          pendingJoin: true,
        );

        await tester.pumpWidget(
          _wrapScreen(
            child: const BoardsScreen(),
            repo: repo,
            authState: const AuthState.signedIn(
              accountId: CollabIds.accountAcme,
              userId: null,
              displayName: 'Owner',
            ),
            currentUserIdOverride: () async => CollabIds.ownerUser,
            permissionsFuture: () async => _perms(
              const <String>['board:read', 'board:write', 'board:admin'],
            ),
            pushStream: pushCtrl.stream,
          ),
        );
        await tester.pumpAndSettle();

        final joinBtn = tester.widget<HugoButton>(
          find.byKey(const Key('board-join')),
        );
        expect(joinBtn.onPressed, isNotNull);
        await tester.tap(find.byKey(const Key('board-join')));
        await tester.pumpAndSettle();
        expect(repo.joinRequests.first.memberId, equals(CollabIds.ownerUser));
        expect(find.text('Join request sent for approval.'), findsOneWidget);

        // R2-5: Dirty board settings dropdown survives background push refresh, and re-syncs after save
        await tester.tap(find.text('Settings'));
        await tester.pumpAndSettle();
        await tester.tap(find.byKey(const Key('board-settings-posting')));
        await tester.pumpAndSettle();
        await tester.tap(find.text('moderators').last);
        await tester.pumpAndSettle();
        pushCtrl.add(const CollabPushEvent(10, 'board.topic.updated'));
        await tester.pumpAndSettle();
        expect(find.text('moderators'), findsOneWidget);
        await tester.tap(find.byKey(const Key('board-settings-save')));
        await tester.pumpAndSettle();
        expect(repo.updatedBoards.first.posting, equals(BoardPosting.moderators));

        // R2-4: CollabFilePathDialog disposes its TextEditingController cleanly on Cancel and Confirm
        String? dialogResult = 'unset';
        await tester.pumpWidget(
          MaterialApp(
            theme: HugoTheme.build(mode: HugoThemeMode.light),
            home: Builder(
              builder: (context) => Scaffold(
                body: ElevatedButton(
                  key: const Key('open-file-dialog'),
                  onPressed: () async {
                    dialogResult = await showDialog<String>(
                      context: context,
                      builder: (_) => const CollabFilePathDialog(),
                    );
                  },
                  child: const Text('Open'),
                ),
              ),
            ),
          ),
        );
        await tester.tap(find.byKey(const Key('open-file-dialog')));
        await tester.pumpAndSettle();
        await tester.tap(find.text('Cancel'));
        await tester.pumpAndSettle();
        expect(dialogResult, isNull);
        expect(tester.takeException(), isNull);

        await tester.tap(find.byKey(const Key('open-file-dialog')));
        await tester.pumpAndSettle();
        await tester.enterText(find.byType(TextField), '/tmp/report.txt');
        await tester.tap(find.text('Attach'));
        await tester.pumpAndSettle();
        expect(dialogResult, equals('/tmp/report.txt'));
        expect(tester.takeException(), isNull);

        // R2-6: Compact viewport (360x640) allows opening Create board header and submitting without overflow
        tester.view.physicalSize = const Size(360, 640);
        tester.view.devicePixelRatio = 1.0;
        final compactRepo = _FakeBoardsRepository();
        await tester.pumpWidget(
          _wrapScreen(
            child: const BoardsScreen(),
            repo: compactRepo,
            permissionsFuture: () async => _perms(
              const <String>['board:read', 'board:write', 'board:admin'],
            ),
          ),
        );
        await tester.pumpAndSettle();
        await tester.tap(find.byKey(const Key('board-create')));
        await tester.pumpAndSettle();
        await tester.enterText(
          find.byKey(const Key('board-create-name')),
          'Compact Board',
        );
        await tester.ensureVisible(
          find.byKey(const Key('board-create-submit')),
        );
        await tester.tap(find.byKey(const Key('board-create-submit')));
        await tester.pumpAndSettle();
        expect(tester.takeException(), isNull);
        expect(compactRepo.createdBoards, hasLength(1));
      },
    );
  });
}

class _StaticMeHttpAdapter implements HttpClientAdapter {
  _StaticMeHttpAdapter(this.userId);
  final String userId;

  @override
  Future<ResponseBody> fetch(
    RequestOptions options,
    Stream<Uint8List>? requestStream,
    Future<void>? cancelFuture,
  ) async {
    return ResponseBody.fromString(
      jsonEncode(<String, Object?>{
        'id': userId,
        'user_id': userId,
        'sub': 'user:$userId',
        'email': 'owner@acme.test',
        'display_name': 'Owner',
        'account_id': CollabIds.accountAcme,
        'acct': CollabIds.accountAcme,
        'domain': 'acct:${CollabIds.accountAcme}',
      }),
      200,
      headers: <String, List<String>>{
        Headers.contentTypeHeader: <String>[Headers.jsonContentType],
      },
    );
  }

  @override
  void close({bool force = false}) {}
}
