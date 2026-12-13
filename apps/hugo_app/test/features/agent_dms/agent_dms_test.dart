// Ticket: CAP-COLLAB-UI-04
import 'dart:async';

import 'package:flutter_riverpod/flutter_riverpod.dart';
import 'package:flutter_test/flutter_test.dart';
import 'package:hugo_api/hugo_api.dart';
import 'package:hugo_app/app/auth_state.dart';
import 'package:hugo_app/data/repos/bot_repository.dart';
import 'package:hugo_app/data/repos/collab_repositories.dart';
import 'package:hugo_app/data/repos/repo_result.dart';
import 'package:hugo_app/features/agent_dms/agent_dms.dart';
import 'package:hugo_ui/hugo_ui.dart';
import 'package:material_ui/material_ui.dart';

import '../collab_ids.dart';

class _FakeDmsRepository implements DmsRepository {
  _FakeDmsRepository({
    List<DirectMessage>? dms,
    List<DirectMessageEntry>? messages,
    BotPeerPolicy? policy,
    List<PeerRequest>? requests,
    this.failLoad = false,
  })  : dms = dms ?? <DirectMessage>[],
        messages = messages ?? <DirectMessageEntry>[],
        policy = policy ??
            BotPeerPolicy(
              botId: CollabIds.botAtlas,
              inboundMode: PeerInboundMode.approveRequests,
              maxInboundPerHour: 20,
              grants: <PeerGrant>[
                PeerGrant(
                  id: CollabIds.grant1,
                  targetBotId: CollabIds.botAtlas,
                  peerAddress: '@scout',
                  status: PeerGrantStatus.approved,
                  scope: PeerGrantScopeEnum.always,
                ),
              ],
              version: 1,
            ),
        requests = requests ?? <PeerRequest>[];

  final List<DirectMessage> dms;
  final List<DirectMessageEntry> messages;
  BotPeerPolicy policy;
  final List<PeerRequest> requests;
  final List<DirectMessageOpenRequest> openedRequests =
      <DirectMessageOpenRequest>[];
  bool failLoad;
  int listCalls = 0;

  @override
  Future<List<DirectMessage>> listBotDirectMessages(String botId) async {
    listCalls += 1;
    if (failLoad) throw const CollabApiException('DMs unavailable');
    return List<DirectMessage>.from(dms);
  }

  @override
  Future<List<DirectMessageEntry>> listDirectMessageMessages(String dmId) async {
    return messages.where((m) => m.dmId == dmId).toList(growable: false);
  }

  @override
  Future<DirectMessageOpenResponse> openDirectMessage(
    DirectMessageOpenRequest request,
  ) async {
    openedRequests.add(request);
    final dm = DirectMessage(
      id: '01J0SEED000000000000DMC002',
      initiator: AgentEndpoint(
        botId: CollabIds.botAtlas,
        address: request.fromAddress,
      ),
      recipient: AgentEndpoint(
        botId: CollabIds.botScout,
        address: request.toAddress,
      ),
      status: DirectMessageStatus.open,
      hop: 0,
    );
    dms.add(dm);
    final entry = DirectMessageEntry(
      id: '01J0SEED000000000000MSG009',
      dmId: dm.id,
      fromAddress: request.fromAddress,
      intent: request.intent,
      text: request.text,
      delivery: PeerDelivery.pendingApproval,
    );
    messages.add(entry);
    return DirectMessageOpenResponse(
      dm: dm,
      message: entry,
      delivery: PeerDelivery.pendingApproval,
    );
  }

  @override
  Future<DirectMessageSendResponse> sendDirectMessage(
    String dmId,
    DirectMessageSendRequest request,
  ) async {
    final entry = DirectMessageEntry(
      id: '01J0SEED000000000000MSG01${messages.length + 1}',
      dmId: dmId,
      fromAddress: '@atlas',
      intent: request.intent,
      text: request.text,
      delivery: PeerDelivery.delivered,
    );
    messages.add(entry);
    return DirectMessageSendResponse(
      message: entry,
      delivery: PeerDelivery.delivered,
    );
  }

  @override
  Future<DirectMessage> closeDirectMessage(String dmId, {String? reason}) async {
    final idx = dms.indexWhere((d) => d.id == dmId);
    final closed = dms[idx].copyWith(status: DirectMessageStatus.closed);
    dms[idx] = closed;
    return closed;
  }

  @override
  Future<BotPeerPolicy> getBotPeerPolicy(String botId) async {
    if (failLoad) throw const CollabApiException('Policy load error');
    return policy;
  }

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
  Future<void> revokePeerGrant(String botId, String grantId) async {
    final remaining = (policy.grants ?? const <PeerGrant>[])
        .where((g) => g.id != grantId)
        .toList(growable: false);
    policy = policy.copyWith(grants: remaining);
  }

  @override
  Future<List<PeerRequest>> listPeerRequests(
    String botId, {
    PeerRequestStatus? status,
  }) async {
    return requests
        .where((r) => status == null || r.status == status)
        .toList(growable: false);
  }

  @override
  Future<PeerRequest> decidePeerRequest(
    String requestId,
    PeerRequestDecision decision, {
    String? note,
  }) async {
    final idx = requests.indexWhere((r) => r.id == requestId);
    final req = requests[idx];
    final decided = req.copyWith(
      status: decision == PeerRequestDecision.deny ||
              decision == PeerRequestDecision.block
          ? PeerRequestStatus.denied
          : PeerRequestStatus.approved,
      decision: decision,
    );
    requests[idx] = decided;

    if (decision == PeerRequestDecision.allowOnce ||
        decision == PeerRequestDecision.alwaysAllow) {
      final dmId = req.dmId ?? CollabIds.dm1;
      if (!dms.any((d) => d.id == dmId)) {
        dms.add(
          DirectMessage(
            id: dmId,
            initiator: AgentEndpoint(
              botId: CollabIds.botScout,
              address: req.fromAddress,
            ),
            recipient: AgentEndpoint(
              botId: CollabIds.botAtlas,
              address: req.toAddress ?? '@atlas',
            ),
            status: DirectMessageStatus.open,
            hop: 1,
          ),
        );
      }
      messages.add(
        DirectMessageEntry(
          id: '01J0SEED000000000000MSG001',
          dmId: dmId,
          fromAddress: req.fromAddress,
          intent: DirectMessageIntent.question,
          text: req.preview ?? 'Delivered message',
          delivery: PeerDelivery.delivered,
          tainted: true,
        ),
      );
    }
    return decided;
  }
}

ShellPermissions _perms(List<String> list) => ShellPermissions.fromPayload(
      <String, Object?>{'permissions': list},
    );

Widget _wrapScreen({
  required Widget child,
  required DmsRepository repo,
  required Future<ShellPermissions> Function() permissionsFuture,
  Bot? bot,
  bool online = true,
  Stream<CollabPushEvent>? pushStream,
}) {
  final resolvedBot = bot ??
      Bot(
        id: CollabIds.botAtlas,
        name: 'Atlas',
        handle: 'atlas',
        address: '@atlas',
      );
  return ProviderScope(
    key: UniqueKey(),
    overrides: [
      dmsRepositoryProvider.overrideWithValue(repo),
      botSnapshotProvider(CollabIds.botAtlas).overrideWith(
        (ref) => Stream<CachedSnapshot<Bot?>>.value(
          CachedSnapshot<Bot?>(data: resolvedBot, source: DataSource.network),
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
  group('CAP-COLLAB-UI-04 — Flutter Agent DMs & Peer Policy (S49)', () {
    testWidgets(
      'CAP-COLLAB-UI-04 AC1 (A9, A11, X13): Resolves @atlas from botSnapshotProvider (never @<ULID>), gates decisions on approval:answer, and Allow once delivers message',
      (WidgetTester tester) async {
        tester.view.physicalSize = const Size(1000, 1500);
        tester.view.devicePixelRatio = 1.0;
        addTearDown(() {
          tester.view.resetPhysicalSize();
          tester.view.resetDevicePixelRatio();
        });

        final repo = _FakeDmsRepository(
          dms: <DirectMessage>[
            DirectMessage(
              id: CollabIds.dm1,
              initiator: AgentEndpoint(
                botId: CollabIds.botAtlas,
                address: '@atlas',
              ),
              recipient: AgentEndpoint(
                botId: CollabIds.botScout,
                address: '@scout',
              ),
              status: DirectMessageStatus.open,
              hop: 0,
            ),
          ],
          requests: <PeerRequest>[
            PeerRequest(
              id: CollabIds.peerRequest1,
              dmId: CollabIds.dm1,
              fromAddress: '@scout',
              toAddress: '@atlas',
              toBotId: CollabIds.botAtlas,
              channel: PeerRequestChannel.directMessage,
              preview: 'Can you share Q4 status?',
              status: PeerRequestStatus.pending,
            ),
          ],
        );

        // A11: bot:admin WITHOUT approval:answer hides peer request decision buttons
        await tester.pumpWidget(
          _wrapScreen(
            child: const AgentDmsScreen(botId: CollabIds.botAtlas),
            repo: repo,
            permissionsFuture: () async => _perms(
              const <String>['dm:read', 'dm:write', 'bot:read', 'bot:admin'],
            ),
          ),
        );
        await tester.pumpAndSettle();
        expect(find.byKey(const Key('peer-mode-select')), findsOneWidget);
        expect(find.byKey(const Key('peer-request-allow-once')), findsNothing);

        // A9/X13: Header shows @atlas (never @<ULID>) and outgoing DM says "Messaged @scout"
        expect(find.text('Agent DMs · @atlas'), findsOneWidget);
        expect(find.textContaining('@${CollabIds.botAtlas}'), findsNothing);
        expect(find.text('Messaged @scout'), findsOneWidget);

        // With approval:answer, Allow once works and New DM sends fromAddress: '@atlas'
        await tester.pumpWidget(
          _wrapScreen(
            child: const AgentDmsScreen(botId: CollabIds.botAtlas),
            repo: repo,
            permissionsFuture: () async => _perms(
              const <String>[
                'dm:read',
                'dm:write',
                'bot:read',
                'bot:admin',
                'approval:answer',
              ],
            ),
          ),
        );
        await tester.pumpAndSettle();

        expect(find.byKey(const Key('peer-request-allow-once')), findsOneWidget);
        await tester.tap(find.byKey(const Key('peer-request-allow-once')));
        await tester.pumpAndSettle();

        expect(find.byKey(const Key('peer-request-allow-once')), findsNothing);
        expect(find.text('No pending peer requests'), findsOneWidget);
        expect(find.text('Can you share Q4 status?'), findsOneWidget);

        // A9: New DM sends canonical @atlas as fromAddress
        await tester.tap(find.byKey(const Key('dm-new')));
        await tester.pumpAndSettle();
        await tester.enterText(
          find.byKey(const Key('dm-to-address')),
          '@scout',
        );
        await tester.enterText(
          find.byKey(const Key('dm-new-text')),
          'Checking in',
        );
        await tester.tap(find.byKey(const Key('dm-new-submit')));
        await tester.pumpAndSettle();
        expect(repo.openedRequests, hasLength(1));
        expect(repo.openedRequests.first.fromAddress, equals('@atlas'));
      },
    );

    testWidgets(
      'CAP-COLLAB-UI-04 AC2 (A12, A21, X8): Inbound mode text, background push refresh, Casbin gating, loading-aware perms, and zero calls when denied',
      (WidgetTester tester) async {
        tester.view.physicalSize = const Size(1000, 1400);
        tester.view.devicePixelRatio = 1.0;
        addTearDown(() {
          tester.view.resetPhysicalSize();
          tester.view.resetDevicePixelRatio();
        });

        // A21/X8: Loading while permissions pending; 0 API calls when denied
        final pendingPerm = Completer<ShellPermissions>();
        final deniedRepo = _FakeDmsRepository();
        await tester.pumpWidget(
          _wrapScreen(
            child: const AgentDmsScreen(botId: CollabIds.botAtlas),
            repo: deniedRepo,
            permissionsFuture: () => pendingPerm.future,
          ),
        );
        await tester.pump();
        expect(find.byKey(const Key('screen-state-loading')), findsOneWidget);
        pendingPerm.complete(_perms(const <String>['self:read']));
        await tester.pumpAndSettle();
        expect(find.byKey(const Key('screen-state-error')), findsOneWidget);
        expect(deniedRepo.listCalls, equals(0));

        final pushCtrl = StreamController<CollabPushEvent>.broadcast();
        addTearDown(pushCtrl.close);
        final repo = _FakeDmsRepository();

        await tester.pumpWidget(
          _wrapScreen(
            child: const AgentDmsScreen(botId: CollabIds.botAtlas),
            repo: repo,
            permissionsFuture: () async => _perms(
              const <String>['dm:read', 'dm:write', 'bot:read', 'bot:admin'],
            ),
            pushStream: pushCtrl.stream,
          ),
        );
        await tester.pumpAndSettle();

        expect(find.byKey(const Key('peer-mode-pill')), findsOneWidget);
        expect(find.text('Approve requests'), findsWidgets);
        expect(find.byKey(const Key('peer-grant-revoke')), findsOneWidget);

        await tester.tap(find.byKey(const Key('peer-grant-revoke')));
        await tester.pumpAndSettle();
        expect(find.byKey(const Key('peer-grant-revoke')), findsNothing);

        // A12 & R2-1 & optional sibling: Background push refreshes without flashing loading or clobbering edited maxInboundPerHour
        await tester.enterText(
          find.byKey(const Key('peer-max-inbound')),
          '42',
        );
        final before = repo.listCalls;
        pushCtrl.add(const CollabPushEvent(1, 'dm.message.created'));
        await tester.pump();
        expect(find.byKey(const Key('screen-state-loading')), findsNothing);
        await tester.pumpAndSettle();
        expect(repo.listCalls, equals(before + 1));
        expect(
          tester
              .widget<HugoTextField>(find.byKey(const Key('peer-max-inbound')))
              .controller
              ?.text,
          equals('42'),
        );
        pushCtrl.add(const CollabPushEvent(2, 'dm.message.created'));
        await tester.pumpAndSettle();
        expect(repo.listCalls, equals(before + 2));

        // Offline & error states
        await tester.pumpWidget(
          _wrapScreen(
            child: const AgentDmsScreen(botId: CollabIds.botAtlas),
            repo: repo,
            permissionsFuture: () async => _perms(const <String>['dm:read']),
            online: false,
          ),
        );
        await tester.pumpAndSettle();
        expect(find.byKey(const Key('screen-state-offline')), findsOneWidget);

        await tester.pumpWidget(
          _wrapScreen(
            child: const AgentDmsScreen(botId: CollabIds.botAtlas),
            repo: _FakeDmsRepository(failLoad: true),
            permissionsFuture: () async => _perms(const <String>['dm:read']),
          ),
        );
        await tester.pumpAndSettle();
        expect(find.byKey(const Key('screen-state-error')), findsOneWidget);
      },
    );
  });
}
