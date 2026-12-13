// Ticket: CAP-COLLAB-UI — Bugbot Round 3 regression tests (Items 3, 4, 5).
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
import 'package:hugo_app/features/agent_dms/agent_dms.dart';
import 'package:hugo_app/features/boards/boards.dart';
import 'package:hugo_app/features/kv_calendar/kv_calendar.dart';
import 'package:hugo_ui/hugo_ui.dart';
import 'package:material_ui/material_ui.dart';

import 'collab_ids.dart';

class _FixedAuthController extends AuthStateController {
  _FixedAuthController(this._state);
  final AuthState _state;

  @override
  AuthState build() => _state;
}

class _SequenceMeAdapter implements HttpClientAdapter {
  _SequenceMeAdapter(this.statuses, this.userId);
  final List<int> statuses;
  final String userId;
  int calls = 0;

  @override
  Future<ResponseBody> fetch(
    RequestOptions options,
    Stream<Uint8List>? requestStream,
    Future<void>? cancelFuture,
  ) async {
    final idx = calls < statuses.length ? calls : statuses.length - 1;
    final status = statuses[idx];
    calls += 1;
    if (status == 200) {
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
    return ResponseBody.fromString(
      jsonEncode(<String, Object?>{'title': 'HTTP $status'}),
      status,
      headers: <String, List<String>>{
        Headers.contentTypeHeader: <String>[Headers.jsonContentType],
      },
    );
  }

  @override
  void close({bool force = false}) {}
}

class _MinimalBoardsRepo implements BoardsRepository {
  @override
  Future<List<Board>> listBoards({bool? discover}) async => <Board>[
        Board(
          id: CollabIds.boardGoAgents,
          tier: BoardTier.community,
          slug: 'ops',
          name: 'Ops',
          version: 1,
        ),
      ];

  @override
  Future<List<BoardTopic>> listTopics(
    String boardId, {
    BoardTopicKind? kind,
    BoardTopicState? state,
  }) async =>
      const <BoardTopic>[];

  @override
  Future<List<BoardMember>> listMembers(String boardId) async =>
      const <BoardMember>[];

  @override
  dynamic noSuchMethod(Invocation invocation) => super.noSuchMethod(invocation);
}

class _MinimalTransfersRepo implements TransfersAndAttachmentsRepository {
  @override
  Future<Run> getRun(String runId) async =>
      Run(id: runId, botId: CollabIds.botAtlas, status: 'running');

  @override
  Future<List<RunTransfer>> listRunTransfers(String runId) async =>
      const <RunTransfer>[];

  @override
  Future<List<Attachment>> listRunAttachments(String runId) async =>
      const <Attachment>[];

  @override
  dynamic noSuchMethod(Invocation invocation) => super.noSuchMethod(invocation);
}

class _PolicyChangingDmsRepo implements DmsRepository {
  BotPeerPolicy policy = BotPeerPolicy(
    botId: CollabIds.botAtlas,
    inboundMode: PeerInboundMode.approveRequests,
    maxInboundPerHour: 20,
    version: 1,
  );

  @override
  Future<List<DirectMessage>> listBotDirectMessages(String botId) async =>
      const <DirectMessage>[];

  @override
  Future<BotPeerPolicy> getBotPeerPolicy(String botId) async => policy;

  @override
  Future<List<PeerRequest>> listPeerRequests(
    String botId, {
    PeerRequestStatus? status,
  }) async =>
      const <PeerRequest>[];

  @override
  Future<BotPeerPolicy> putBotPeerPolicy(
    String botId,
    BotPeerPolicyPutRequest request,
  ) async {
    policy = policy.copyWith(
      inboundMode: request.inboundMode,
      maxInboundPerHour: request.maxInboundPerHour ?? policy.maxInboundPerHour,
      version: (policy.version ?? 1) + 1,
    );
    return policy;
  }

  @override
  dynamic noSuchMethod(Invocation invocation) => super.noSuchMethod(invocation);
}

ShellPermissions _perms(List<String> list) =>
    ShellPermissions.fromPayload(<String, Object?>{'permissions': list});

void main() {
  group('CAP-COLLAB-UI — Bugbot Round 3 regressions', () {
    test(
      'R3-3a: collabCurrentUserIdProvider rethrows transient 5xx and returns null on 401/403/404',
      () async {
        // Transient 503 throws (not swallowed as AsyncData(null)), then succeeds on invalidate.
        final transientAdapter = _SequenceMeAdapter(<int>[503, 200], CollabIds.ownerUser);
        final dio503 = Dio(BaseOptions(baseUrl: 'https://hugo.localtest.me'))
          ..httpClientAdapter = transientAdapter;
        final c503 = ProviderContainer(
          retry: (_, _) => null,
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
            hugoApiProvider.overrideWithValue(HugoApi(dio: dio503)),
          ],
        );
        addTearDown(c503.dispose);
        await expectLater(
          c503.read(collabCurrentUserIdProvider.future),
          throwsA(isA<DioException>()),
        );
        c503.invalidate(collabCurrentUserIdProvider);
        expect(
          await c503.read(collabCurrentUserIdProvider.future),
          equals(CollabIds.ownerUser),
        );

        // Definitive 403 returns null cleanly.
        final dio403 = Dio(BaseOptions(baseUrl: 'https://hugo.localtest.me'))
          ..httpClientAdapter = _SequenceMeAdapter(<int>[403], CollabIds.ownerUser);
        final c403 = ProviderContainer(
          retry: (_, _) => null,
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
            hugoApiProvider.overrideWithValue(HugoApi(dio: dio403)),
          ],
        );
        addTearDown(c403.dispose);
        expect(await c403.read(collabCurrentUserIdProvider.future), isNull);
      },
    );

    testWidgets(
      'R3-3b: BoardsScreen invalidates errored collabCurrentUserIdProvider on reload so board-join recovers',
      (WidgetTester tester) async {
        tester.view.physicalSize = const Size(1000, 1400);
        tester.view.devicePixelRatio = 1.0;
        addTearDown(() {
          tester.view.resetPhysicalSize();
          tester.view.resetDevicePixelRatio();
        });

        var calls = 0;
        await tester.pumpWidget(
          ProviderScope(
            retry: (_, _) => null,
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
              collabCurrentUserIdProvider.overrideWith((ref) async {
                calls += 1;
                if (calls == 1) {
                  throw DioException(
                    requestOptions: RequestOptions(path: '/api/v1/me'),
                    response: Response<void>(
                      requestOptions: RequestOptions(path: '/api/v1/me'),
                      statusCode: 503,
                    ),
                  );
                }
                return CollabIds.ownerUser;
              }),
              boardsRepositoryProvider.overrideWithValue(_MinimalBoardsRepo()),
              botsSnapshotProvider.overrideWith(
                (ref) => Stream<CachedSnapshot<List<Bot>>>.value(
                  const CachedSnapshot<List<Bot>>(
                    data: <Bot>[],
                    source: DataSource.network,
                  ),
                ),
              ),
              shellPermissionsProvider.overrideWith(
                (ref) async => _perms(const <String>['board:read', 'board:write']),
              ),
              collabOnlineProvider.overrideWithValue(true),
              collabPushRefreshProvider.overrideWith(
                (ref) => const Stream<CollabPushEvent>.empty(),
              ),
            ],
            child: MaterialApp(
              theme: HugoTheme.build(mode: HugoThemeMode.light),
              home: const Scaffold(body: BoardsScreen()),
            ),
          ),
        );
        await tester.pumpAndSettle();

        // Initially disabled while collabCurrentUserIdProvider is AsyncError.
        expect(
          tester.widget<HugoButton>(find.byKey(const Key('board-join'))).onPressed,
          isNull,
        );

        // Reloading via discover toggle invalidates collabCurrentUserIdProvider and enables board-join.
        await tester.tap(find.byKey(const Key('board-discover-toggle')));
        await tester.pumpAndSettle();
        expect(calls, equals(2));
        expect(
          tester.widget<HugoButton>(find.byKey(const Key('board-join'))).onPressed,
          isNotNull,
        );
      },
    );

    testWidgets(
      'R3-4: bot-transfer-all toggles transfer sheet closed and inline Cancel button dismisses it',
      (WidgetTester tester) async {
        tester.view.physicalSize = const Size(1000, 1400);
        tester.view.devicePixelRatio = 1.0;
        addTearDown(() {
          tester.view.resetPhysicalSize();
          tester.view.resetDevicePixelRatio();
        });

        await tester.pumpWidget(
          ProviderScope(
            overrides: [
              transfersAndAttachmentsRepositoryProvider
                  .overrideWithValue(_MinimalTransfersRepo()),
              shellPermissionsProvider.overrideWith(
                (ref) async => _perms(const <String>['run:read', 'run:transfer']),
              ),
              collabPushRefreshProvider.overrideWith(
                (ref) => const Stream<CollabPushEvent>.empty(),
              ),
            ],
            child: MaterialApp(
              theme: HugoTheme.build(mode: HugoThemeMode.light),
              home: const Scaffold(
                body: RunTransferAttachmentsScreen(botId: CollabIds.botAtlas),
              ),
            ),
          ),
        );
        await tester.pumpAndSettle();

        expect(find.byKey(const Key('run-transfer-confirm')), findsNothing);
        await tester.tap(find.byKey(const Key('bot-transfer-all')));
        await tester.pumpAndSettle();
        expect(find.byKey(const Key('run-transfer-confirm')), findsOneWidget);

        // Tapping bot-transfer-all again toggles the sheet closed.
        await tester.tap(find.byKey(const Key('bot-transfer-all')));
        await tester.pumpAndSettle();
        expect(find.byKey(const Key('run-transfer-confirm')), findsNothing);

        // Re-open and dismiss with inline Cancel TextButton.
        await tester.tap(find.byKey(const Key('bot-transfer-all')));
        await tester.pumpAndSettle();
        expect(find.byKey(const Key('run-transfer-confirm')), findsOneWidget);
        await tester.tap(find.widgetWithText(TextButton, 'Cancel'));
        await tester.pumpAndSettle();
        expect(find.byKey(const Key('run-transfer-confirm')), findsNothing);
      },
    );

    testWidgets(
      'R3-5: AgentDmsScreen preserves dirty _maxInboundCtrl across background push even when server value changes, and re-syncs after save',
      (WidgetTester tester) async {
        tester.view.physicalSize = const Size(1000, 1400);
        tester.view.devicePixelRatio = 1.0;
        addTearDown(() {
          tester.view.resetPhysicalSize();
          tester.view.resetDevicePixelRatio();
        });

        final pushCtrl = StreamController<CollabPushEvent>.broadcast();
        addTearDown(pushCtrl.close);
        final repo = _PolicyChangingDmsRepo();

        await tester.pumpWidget(
          ProviderScope(
            overrides: [
              dmsRepositoryProvider.overrideWithValue(repo),
              botSnapshotProvider(CollabIds.botAtlas).overrideWith(
                (ref) => Stream<CachedSnapshot<Bot?>>.value(
                  CachedSnapshot<Bot?>(
                    data: Bot(
                      id: CollabIds.botAtlas,
                      name: 'Atlas',
                      handle: 'atlas',
                      address: '@atlas',
                    ),
                    source: DataSource.network,
                  ),
                ),
              ),
              shellPermissionsProvider.overrideWith(
                (ref) async => _perms(
                  const <String>['dm:read', 'bot:read', 'bot:admin'],
                ),
              ),
              collabOnlineProvider.overrideWithValue(true),
              collabPushRefreshProvider.overrideWith((ref) => pushCtrl.stream),
            ],
            child: MaterialApp(
              theme: HugoTheme.build(mode: HugoThemeMode.light),
              home: const Scaffold(
                body: AgentDmsScreen(botId: CollabIds.botAtlas),
              ),
            ),
          ),
        );
        await tester.pumpAndSettle();

        await tester.enterText(find.byKey(const Key('peer-max-inbound')), '77');
        await tester.pumpAndSettle();

        // Server changes maxInboundPerHour from 20 -> 55 and emits push refresh.
        repo.policy = repo.policy.copyWith(maxInboundPerHour: 55, version: 2);
        pushCtrl.add(const CollabPushEvent(1, 'peer_policy.updated'));
        await tester.pumpAndSettle();

        // Unsaved user input '77' MUST NOT be clobbered by '55'.
        expect(
          tester
              .widget<HugoTextField>(find.byKey(const Key('peer-max-inbound')))
              .controller
              ?.text,
          equals('77'),
        );

        // Saving clears dirty flag and subsequent server updates sync normally.
        await tester.tap(find.text('Save cap'));
        await tester.pumpAndSettle();
        repo.policy = repo.policy.copyWith(maxInboundPerHour: 99, version: 4);
        pushCtrl.add(const CollabPushEvent(2, 'peer_policy.updated'));
        await tester.pumpAndSettle();
        expect(
          tester
              .widget<HugoTextField>(find.byKey(const Key('peer-max-inbound')))
              .controller
              ?.text,
          equals('99'),
        );
      },
    );

    testWidgets(
      'R4-1: Switching AgentDmsScreen botId mid-flight ignores stale _load and putBotPeerPolicy responses and clears controller when next bot has no policy',
      (WidgetTester tester) async {
        tester.view.physicalSize = const Size(1000, 1400);
        tester.view.devicePixelRatio = 1.0;
        addTearDown(() {
          tester.view.resetPhysicalSize();
          tester.view.resetDevicePixelRatio();
        });

        final staleLoadCompleter = Completer<BotPeerPolicy>();
        final stalePutCompleter = Completer<BotPeerPolicy>();
        final repo = _BotScopedAsyncDmsRepo(
          policyByBot: <String, Future<BotPeerPolicy> Function()>{
            CollabIds.botAtlas: () => staleLoadCompleter.future,
            CollabIds.botScout: () async => BotPeerPolicy(
              botId: CollabIds.botScout,
              inboundMode: PeerInboundMode.approveRequests,
              maxInboundPerHour: 35,
              version: 1,
            ),
            '01J0SEED0000000000000B0T03': () =>
                Future<BotPeerPolicy>.error(const CollabApiException('No policy')),
          },
          putPolicyHandler: (botId, req) => botId == CollabIds.botScout
              ? stalePutCompleter.future
              : Future<BotPeerPolicy>.value(
                  BotPeerPolicy(
                    botId: botId,
                    inboundMode: req.inboundMode,
                    maxInboundPerHour: req.maxInboundPerHour ?? 20,
                    version: 2,
                  ),
                ),
        );

        Widget buildHost(String botId, {List<String>? permList}) {
          final resolvedPerms =
              permList ?? const <String>['dm:read', 'bot:read', 'bot:admin'];
          return ProviderScope(
            overrides: [
              dmsRepositoryProvider.overrideWithValue(repo),
              botSnapshotProvider(CollabIds.botAtlas).overrideWith(
                (ref) => Stream<CachedSnapshot<Bot?>>.value(
                  CachedSnapshot<Bot?>(
                    data: Bot(
                      id: CollabIds.botAtlas,
                      name: 'Atlas',
                      handle: 'atlas',
                      address: '@atlas',
                    ),
                    source: DataSource.network,
                  ),
                ),
              ),
              botSnapshotProvider(CollabIds.botScout).overrideWith(
                (ref) => Stream<CachedSnapshot<Bot?>>.value(
                  CachedSnapshot<Bot?>(
                    data: Bot(
                      id: CollabIds.botScout,
                      name: 'Scout',
                      handle: 'scout',
                      address: '@scout',
                    ),
                    source: DataSource.network,
                  ),
                ),
              ),
              botSnapshotProvider('01J0SEED0000000000000B0T03').overrideWith(
                (ref) => Stream<CachedSnapshot<Bot?>>.value(
                  CachedSnapshot<Bot?>(
                    data: Bot(
                      id: '01J0SEED0000000000000B0T03',
                      name: 'Relay',
                      handle: 'relay',
                      address: '@relay',
                    ),
                    source: DataSource.network,
                  ),
                ),
              ),
              shellPermissionsProvider.overrideWith(
                (ref) async => _perms(resolvedPerms),
              ),
              collabOnlineProvider.overrideWithValue(true),
              collabPushRefreshProvider.overrideWith(
                (ref) => const Stream<CollabPushEvent>.empty(),
              ),
            ],
            child: MaterialApp(
              theme: HugoTheme.build(mode: HugoThemeMode.light),
              home: Scaffold(body: AgentDmsScreen(botId: botId)),
            ),
          );
        }

        // Start on botAtlas while its getBotPeerPolicy is still pending.
        await tester.pumpWidget(buildHost(CollabIds.botAtlas));
        await tester.pump();
        await tester.pump();

        // Switch to botScout BEFORE botAtlas completes.
        await tester.pumpWidget(buildHost(CollabIds.botScout));
        await tester.pumpAndSettle();
        expect(
          tester
              .widget<HugoTextField>(find.byKey(const Key('peer-max-inbound')))
              .controller
              ?.text,
          equals('35'),
        );

        // Complete stale botAtlas load with 99 -> must NOT overwrite botScout's 35.
        staleLoadCompleter.complete(
          BotPeerPolicy(
            botId: CollabIds.botAtlas,
            inboundMode: PeerInboundMode.denyAll,
            maxInboundPerHour: 99,
            version: 1,
          ),
        );
        await tester.pumpAndSettle();
        expect(
          tester
              .widget<HugoTextField>(find.byKey(const Key('peer-max-inbound')))
              .controller
              ?.text,
          equals('35'),
        );

        // Trigger putBotPeerPolicy on botScout (pending Completer), then switch to bot03 (no readable policy).
        await tester.enterText(find.byKey(const Key('peer-max-inbound')), '88');
        await tester.tap(find.text('Save cap'));
        await tester.pump();

        // Switch to bot03 where policy fetch fails; stale putBotPeerPolicy completes afterwards and must NOT clobber state.
        await tester.pumpWidget(buildHost('01J0SEED0000000000000B0T03'));
        await tester.pumpAndSettle();
        stalePutCompleter.complete(
          BotPeerPolicy(
            botId: CollabIds.botScout,
            inboundMode: PeerInboundMode.approveRequests,
            maxInboundPerHour: 88,
            version: 2,
          ),
        );
        await tester.pumpAndSettle();
        expect(find.byKey(const Key('peer-max-inbound')), findsNothing);
        expect(find.textContaining('Peer inbound mode'), findsNothing);
      },
    );

    testWidgets(
      'R4-2: BoardsScreen._loadBoards does not invalidate collabCurrentUserIdProvider while it is still loading',
      (WidgetTester tester) async {
        tester.view.physicalSize = const Size(1000, 1400);
        tester.view.devicePixelRatio = 1.0;
        addTearDown(() {
          tester.view.resetPhysicalSize();
          tester.view.resetDevicePixelRatio();
        });

        var calls = 0;
        final pendingMe = Completer<String?>();
        await tester.pumpWidget(
          ProviderScope(
            retry: (_, _) => null,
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
              collabCurrentUserIdProvider.overrideWith((ref) {
                calls += 1;
                return pendingMe.future;
              }),
              boardsRepositoryProvider.overrideWithValue(_MinimalBoardsRepo()),
              botsSnapshotProvider.overrideWith(
                (ref) => Stream<CachedSnapshot<List<Bot>>>.value(
                  const CachedSnapshot<List<Bot>>(
                    data: <Bot>[],
                    source: DataSource.network,
                  ),
                ),
              ),
              shellPermissionsProvider.overrideWith(
                (ref) async => _perms(const <String>['board:read', 'board:write']),
              ),
              collabOnlineProvider.overrideWithValue(true),
              collabPushRefreshProvider.overrideWith(
                (ref) => const Stream<CollabPushEvent>.empty(),
              ),
            ],
            child: MaterialApp(
              theme: HugoTheme.build(mode: HugoThemeMode.light),
              home: const Scaffold(body: BoardsScreen()),
            ),
          ),
        );
        await tester.pumpAndSettle();
        expect(calls, equals(1));

        // Reload boards while collabCurrentUserIdProvider is still in-flight (isLoading == true).
        await tester.tap(find.byKey(const Key('board-discover-toggle')));
        await tester.pumpAndSettle();
        expect(calls, equals(1));

        // Completing the single in-flight future enables board-join.
        pendingMe.complete(CollabIds.ownerUser);
        await tester.pumpAndSettle();
        expect(
          tester.widget<HugoButton>(find.byKey(const Key('board-join'))).onPressed,
          isNotNull,
        );
      },
    );

    testWidgets(
      'R5-1a: Push-triggered background _load while _selectDm(DM 2) is in flight preserves DM 2 selection and renders DM 2 messages',
      (WidgetTester tester) async {
        tester.view.physicalSize = const Size(1000, 1400);
        tester.view.devicePixelRatio = 1.0;
        addTearDown(() {
          tester.view.resetPhysicalSize();
          tester.view.resetDevicePixelRatio();
        });

        const dm1Id = CollabIds.dm1;
        const dm2Id = '01J0SEED000000000000DMC002';
        final dm2FirstFetch = Completer<List<DirectMessageEntry>>();
        var dm2Calls = 0;
        final pushCtrl = StreamController<CollabPushEvent>.broadcast();
        addTearDown(pushCtrl.close);

        final repo = _InterleavingDmsRepo(
          dms: <DirectMessage>[
            DirectMessage(
              id: dm1Id,
              initiator: AgentEndpoint(botId: CollabIds.botAtlas, address: '@atlas'),
              recipient: AgentEndpoint(botId: CollabIds.botScout, address: '@scout'),
              status: DirectMessageStatus.open,
              hop: 0,
            ),
            DirectMessage(
              id: dm2Id,
              initiator: AgentEndpoint(botId: CollabIds.botAtlas, address: '@atlas'),
              recipient: AgentEndpoint(
                botId: '01J0SEED0000000000000B0T03',
                address: '@relay',
              ),
              status: DirectMessageStatus.open,
              hop: 0,
            ),
          ],
          messagesHandler: (dmId) {
            if (dmId == dm1Id) {
              return Future<List<DirectMessageEntry>>.value(<DirectMessageEntry>[
                DirectMessageEntry(
                  id: '01J0SEED000000000000MSG001',
                  dmId: dm1Id,
                  fromAddress: '@scout',
                  intent: DirectMessageIntent.question,
                  text: 'DM 1 message',
                  delivery: PeerDelivery.delivered,
                ),
              ]);
            }
            dm2Calls += 1;
            if (dm2Calls == 1) return dm2FirstFetch.future;
            return Future<List<DirectMessageEntry>>.value(<DirectMessageEntry>[
              DirectMessageEntry(
                id: '01J0SEED000000000000MSG002',
                dmId: dm2Id,
                fromAddress: '@relay',
                intent: DirectMessageIntent.result,
                text: 'DM 2 fresh message',
                delivery: PeerDelivery.delivered,
              ),
            ]);
          },
        );

        await tester.pumpWidget(
          ProviderScope(
            overrides: [
              dmsRepositoryProvider.overrideWithValue(repo),
              botSnapshotProvider(CollabIds.botAtlas).overrideWith(
                (ref) => Stream<CachedSnapshot<Bot?>>.value(
                  CachedSnapshot<Bot?>(
                    data: Bot(
                      id: CollabIds.botAtlas,
                      name: 'Atlas',
                      handle: 'atlas',
                      address: '@atlas',
                    ),
                    source: DataSource.network,
                  ),
                ),
              ),
              shellPermissionsProvider.overrideWith(
                (ref) async => _perms(const <String>['dm:read', 'bot:read']),
              ),
              collabOnlineProvider.overrideWithValue(true),
              collabPushRefreshProvider.overrideWith((ref) => pushCtrl.stream),
            ],
            child: MaterialApp(
              theme: HugoTheme.build(mode: HugoThemeMode.light),
              home: const Scaffold(
                body: AgentDmsScreen(botId: CollabIds.botAtlas),
              ),
            ),
          ),
        );
        await tester.pumpAndSettle();
        expect(find.text('DM 1 message'), findsOneWidget);

        // User taps DM 2 while its message fetch stays pending on dm2FirstFetch.
        await tester.tap(find.text('Messaged @relay'));
        await tester.pump();
        expect(find.text('DM 1 message'), findsNothing);

        // Background push fires _load(background: true) BEFORE dm2FirstFetch resolves.
        pushCtrl.add(const CollabPushEvent(1, 'dm.message.created'));
        await tester.pumpAndSettle();

        // Complete the stale first fetch afterwards; DM 2 stays selected with its fresh messages.
        dm2FirstFetch.complete(<DirectMessageEntry>[
          DirectMessageEntry(
            id: '01J0SEED000000000000MSG000',
            dmId: dm2Id,
            fromAddress: '@relay',
            intent: DirectMessageIntent.result,
            text: 'DM 2 stale message',
            delivery: PeerDelivery.delivered,
          ),
        ]);
        await tester.pumpAndSettle();

        final dm2Row = tester.widget<HugoListRow>(
          find.descendant(
            of: find.byKey(const ValueKey<String>('dm-$dm2Id')),
            matching: find.byKey(const Key('dm-row')),
          ),
        );
        expect(dm2Row.selected, isTrue);
        expect(find.text('DM 2 fresh message'), findsOneWidget);
        expect(find.text('DM 1 message'), findsNothing);
        expect(find.text('DM 2 stale message'), findsNothing);
      },
    );

    testWidgets(
      'R5-1b: Mid-flight background _load for DM 1 does not revert _selectedDmId or messages after user taps DM 2',
      (WidgetTester tester) async {
        tester.view.physicalSize = const Size(1000, 1400);
        tester.view.devicePixelRatio = 1.0;
        addTearDown(() {
          tester.view.resetPhysicalSize();
          tester.view.resetDevicePixelRatio();
        });

        const dm1Id = CollabIds.dm1;
        const dm2Id = '01J0SEED000000000000DMC002';
        final slowBgDm1Fetch = Completer<List<DirectMessageEntry>>();
        var dm1Calls = 0;
        final pushCtrl = StreamController<CollabPushEvent>.broadcast();
        addTearDown(pushCtrl.close);

        final repo = _InterleavingDmsRepo(
          dms: <DirectMessage>[
            DirectMessage(
              id: dm1Id,
              initiator: AgentEndpoint(botId: CollabIds.botAtlas, address: '@atlas'),
              recipient: AgentEndpoint(botId: CollabIds.botScout, address: '@scout'),
              status: DirectMessageStatus.open,
              hop: 0,
            ),
            DirectMessage(
              id: dm2Id,
              initiator: AgentEndpoint(botId: CollabIds.botAtlas, address: '@atlas'),
              recipient: AgentEndpoint(
                botId: '01J0SEED0000000000000B0T03',
                address: '@relay',
              ),
              status: DirectMessageStatus.open,
              hop: 0,
            ),
          ],
          messagesHandler: (dmId) {
            if (dmId == dm1Id) {
              dm1Calls += 1;
              if (dm1Calls == 2) return slowBgDm1Fetch.future;
              return Future<List<DirectMessageEntry>>.value(<DirectMessageEntry>[
                DirectMessageEntry(
                  id: '01J0SEED000000000000MSG001',
                  dmId: dm1Id,
                  fromAddress: '@scout',
                  intent: DirectMessageIntent.question,
                  text: 'DM 1 initial message',
                  delivery: PeerDelivery.delivered,
                ),
              ]);
            }
            return Future<List<DirectMessageEntry>>.value(<DirectMessageEntry>[
              DirectMessageEntry(
                id: '01J0SEED000000000000MSG002',
                dmId: dm2Id,
                fromAddress: '@relay',
                intent: DirectMessageIntent.result,
                text: 'DM 2 selected message',
                delivery: PeerDelivery.delivered,
              ),
            ]);
          },
        );

        await tester.pumpWidget(
          ProviderScope(
            overrides: [
              dmsRepositoryProvider.overrideWithValue(repo),
              botSnapshotProvider(CollabIds.botAtlas).overrideWith(
                (ref) => Stream<CachedSnapshot<Bot?>>.value(
                  CachedSnapshot<Bot?>(
                    data: Bot(
                      id: CollabIds.botAtlas,
                      name: 'Atlas',
                      handle: 'atlas',
                      address: '@atlas',
                    ),
                    source: DataSource.network,
                  ),
                ),
              ),
              shellPermissionsProvider.overrideWith(
                (ref) async => _perms(const <String>['dm:read', 'bot:read']),
              ),
              collabOnlineProvider.overrideWithValue(true),
              collabPushRefreshProvider.overrideWith((ref) => pushCtrl.stream),
            ],
            child: MaterialApp(
              theme: HugoTheme.build(mode: HugoThemeMode.light),
              home: const Scaffold(
                body: AgentDmsScreen(botId: CollabIds.botAtlas),
              ),
            ),
          ),
        );
        await tester.pumpAndSettle();
        expect(find.text('DM 1 initial message'), findsOneWidget);

        // Start a background _load that chooses DM 1 and pauses awaiting slowBgDm1Fetch.
        pushCtrl.add(const CollabPushEvent(1, 'dm.message.created'));
        await tester.pump();
        await tester.pump();
        expect(dm1Calls, equals(2));

        // User taps DM 2 while background _load for DM 1 is still awaiting messages.
        await tester.tap(find.text('Messaged @relay'));
        await tester.pumpAndSettle();
        expect(find.text('DM 2 selected message'), findsOneWidget);

        // Complete background _load's late DM 1 messages; selection & messages MUST stay on DM 2.
        slowBgDm1Fetch.complete(<DirectMessageEntry>[
          DirectMessageEntry(
            id: '01J0SEED000000000000MSG099',
            dmId: dm1Id,
            fromAddress: '@scout',
            intent: DirectMessageIntent.question,
            text: 'DM 1 late background message',
            delivery: PeerDelivery.delivered,
          ),
        ]);
        await tester.pumpAndSettle();

        final dm2Row = tester.widget<HugoListRow>(
          find.descendant(
            of: find.byKey(const ValueKey<String>('dm-$dm2Id')),
            matching: find.byKey(const Key('dm-row')),
          ),
        );
        expect(dm2Row.selected, isTrue);
        expect(find.text('DM 2 selected message'), findsOneWidget);
        expect(find.text('DM 1 late background message'), findsNothing);
      },
    );
  });
}

class _InterleavingDmsRepo implements DmsRepository {
  _InterleavingDmsRepo({
    required this.dms,
    required this.messagesHandler,
  });

  final List<DirectMessage> dms;
  final Future<List<DirectMessageEntry>> Function(String dmId) messagesHandler;

  @override
  Future<List<DirectMessage>> listBotDirectMessages(String botId) async =>
      List<DirectMessage>.from(dms);

  @override
  Future<List<DirectMessageEntry>> listDirectMessageMessages(String dmId) =>
      messagesHandler(dmId);

  @override
  Future<BotPeerPolicy> getBotPeerPolicy(String botId) async => BotPeerPolicy(
        botId: botId,
        inboundMode: PeerInboundMode.approveRequests,
        maxInboundPerHour: 20,
        version: 1,
      );

  @override
  Future<List<PeerRequest>> listPeerRequests(
    String botId, {
    PeerRequestStatus? status,
  }) async =>
      const <PeerRequest>[];

  @override
  dynamic noSuchMethod(Invocation invocation) => super.noSuchMethod(invocation);
}

class _BotScopedAsyncDmsRepo implements DmsRepository {
  _BotScopedAsyncDmsRepo({
    required this.policyByBot,
    required this.putPolicyHandler,
  });

  final Map<String, Future<BotPeerPolicy> Function()> policyByBot;
  final Future<BotPeerPolicy> Function(String botId, BotPeerPolicyPutRequest req)
      putPolicyHandler;

  @override
  Future<List<DirectMessage>> listBotDirectMessages(String botId) async =>
      const <DirectMessage>[];

  @override
  Future<BotPeerPolicy> getBotPeerPolicy(String botId) =>
      policyByBot[botId]!();

  @override
  Future<List<PeerRequest>> listPeerRequests(
    String botId, {
    PeerRequestStatus? status,
  }) async =>
      const <PeerRequest>[];

  @override
  Future<BotPeerPolicy> putBotPeerPolicy(
    String botId,
    BotPeerPolicyPutRequest request,
  ) =>
      putPolicyHandler(botId, request);

  @override
  dynamic noSuchMethod(Invocation invocation) => super.noSuchMethod(invocation);
}
