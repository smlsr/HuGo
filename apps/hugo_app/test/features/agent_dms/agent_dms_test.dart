// Ticket: CAP-COLLAB-UI-04
import 'dart:async';

import 'package:flutter_riverpod/flutter_riverpod.dart';
import 'package:flutter_test/flutter_test.dart';
import 'package:hugo_api/hugo_api.dart';
import 'package:hugo_app/app/auth_state.dart';
import 'package:hugo_app/data/repos/collab_repositories.dart';
import 'package:hugo_app/features/agent_dms/agent_dms.dart';
import 'package:hugo_ui/hugo_ui.dart';
import 'package:material_ui/material_ui.dart';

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
              botId: 'atlas',
              inboundMode: PeerInboundMode.approveRequests,
              maxInboundPerHour: 20,
              grants: <PeerGrant>[
                PeerGrant(
                  id: 'grant-1',
                  targetBotId: 'atlas',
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
    final dm = DirectMessage(
      id: 'dm-new',
      initiator: AgentEndpoint(botId: 'atlas', address: request.fromAddress),
      recipient: AgentEndpoint(botId: 'scout', address: request.toAddress),
      status: DirectMessageStatus.open,
      hop: 0,
    );
    dms.add(dm);
    final entry = DirectMessageEntry(
      id: 'msg-new',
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
      id: 'msg-${messages.length + 1}',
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
      final dmId = req.dmId ?? 'dm-delivered';
      if (!dms.any((d) => d.id == dmId)) {
        dms.add(
          DirectMessage(
            id: dmId,
            initiator: AgentEndpoint(botId: 'helper', address: req.fromAddress),
            recipient: AgentEndpoint(botId: 'atlas', address: req.toAddress ?? '@atlas'),
            status: DirectMessageStatus.open,
            hop: 1,
          ),
        );
      }
      messages.add(
        DirectMessageEntry(
          id: 'msg-delivered-$requestId',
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
  required ShellPermissions permissions,
  bool online = true,
  Stream<String>? pushStream,
}) {
  return ProviderScope(
    key: UniqueKey(),
    overrides: [
      dmsRepositoryProvider.overrideWithValue(repo),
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
  group('CAP-COLLAB-UI-04 — Flutter Agent DMs & Peer Policy (S49)', () {
    testWidgets(
      'CAP-COLLAB-UI-04 AC1 tapping Allow once clears pending peer request and delivers message',
      (WidgetTester tester) async {
        tester.view.physicalSize = const Size(1000, 1400);
        tester.view.devicePixelRatio = 1.0;
        addTearDown(() {
          tester.view.resetPhysicalSize();
          tester.view.resetDevicePixelRatio();
        });

        final repo = _FakeDmsRepository(
          requests: <PeerRequest>[
            PeerRequest(
              id: 'pr-1',
              dmId: 'dm-1',
              fromAddress: '@helper@partner',
              toAddress: '@atlas',
              toBotId: 'atlas',
              channel: PeerRequestChannel.directMessage,
              preview: 'Can you share Q4 status?',
              status: PeerRequestStatus.pending,
            ),
          ],
        );

        await tester.pumpWidget(
          _wrapScreen(
            child: const AgentDmsScreen(botId: 'atlas'),
            repo: repo,
            permissions: _perms(
              const <String>['dm:read', 'dm:write', 'bot:read', 'bot:admin'],
            ),
          ),
        );
        await tester.pumpAndSettle();

        expect(find.byKey(const Key('screen-agent-dms')), findsOneWidget);
        expect(find.byKey(const Key('peer-request-allow-once')), findsOneWidget);
        expect(find.byKey(const Key('peer-request-always')), findsOneWidget);
        expect(find.byKey(const Key('peer-request-deny')), findsOneWidget);
        expect(find.byKey(const Key('peer-request-block')), findsOneWidget);

        await tester.tap(find.byKey(const Key('peer-request-allow-once')));
        await tester.pumpAndSettle();

        expect(find.byKey(const Key('peer-request-allow-once')), findsNothing);
        expect(find.text('No pending peer requests'), findsOneWidget);
        expect(find.text('Can you share Q4 status?'), findsOneWidget);
        expect(find.text('Delivered'), findsWidgets);
      },
    );

    testWidgets(
      'CAP-COLLAB-UI-04 AC2 inbound mode approve_requests displays text Approve requests plus policy, push refresh, and Casbin gating',
      (WidgetTester tester) async {
        tester.view.physicalSize = const Size(1000, 1400);
        tester.view.devicePixelRatio = 1.0;
        addTearDown(() {
          tester.view.resetPhysicalSize();
          tester.view.resetDevicePixelRatio();
        });

        final pushCtrl = StreamController<String>.broadcast();
        addTearDown(pushCtrl.close);
        final repo = _FakeDmsRepository();

        await tester.pumpWidget(
          _wrapScreen(
            child: const AgentDmsScreen(botId: 'atlas'),
            repo: repo,
            permissions: _perms(
              const <String>['dm:read', 'dm:write', 'bot:read', 'bot:admin'],
            ),
            pushStream: pushCtrl.stream,
          ),
        );
        await tester.pumpAndSettle();

        expect(find.byKey(const Key('peer-mode-pill')), findsOneWidget);
        expect(find.text('Approve requests'), findsWidgets);
        expect(find.byKey(const Key('peer-mode-select')), findsOneWidget);
        expect(find.byKey(const Key('peer-max-inbound')), findsOneWidget);
        expect(find.byKey(const Key('peer-grant-revoke')), findsOneWidget);

        // Revoke standing grant.
        await tester.tap(find.byKey(const Key('peer-grant-revoke')));
        await tester.pumpAndSettle();
        expect(find.byKey(const Key('peer-grant-revoke')), findsNothing);

        // Push event triggers reload.
        final before = repo.listCalls;
        pushCtrl.add('dm.message.created');
        await tester.pumpAndSettle();
        expect(repo.listCalls, greaterThan(before));

        // Read-only user without bot:admin / dm:write sees no write controls.
        await tester.pumpWidget(
          _wrapScreen(
            child: const AgentDmsScreen(botId: 'atlas'),
            repo: repo,
            permissions: _perms(const <String>['dm:read', 'bot:read']),
          ),
        );
        await tester.pumpAndSettle();
        expect(find.byKey(const Key('dm-new')), findsNothing);
        expect(find.byKey(const Key('peer-mode-select')), findsNothing);

        // Offline state renders cleanly.
        await tester.pumpWidget(
          _wrapScreen(
            child: const AgentDmsScreen(botId: 'atlas'),
            repo: repo,
            permissions: _perms(const <String>['dm:read']),
            online: false,
          ),
        );
        await tester.pumpAndSettle();
        expect(find.byKey(const Key('screen-state-offline')), findsOneWidget);

        // Error state when repository fails.
        await tester.pumpWidget(
          _wrapScreen(
            child: const AgentDmsScreen(botId: 'atlas'),
            repo: _FakeDmsRepository(failLoad: true),
            permissions: _perms(const <String>['dm:read']),
          ),
        );
        await tester.pumpAndSettle();
        expect(find.byKey(const Key('screen-state-error')), findsOneWidget);
      },
    );
  });
}
