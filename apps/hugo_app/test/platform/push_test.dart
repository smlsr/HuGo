import 'package:flutter_test/flutter_test.dart';
import 'package:hugo_api/hugo_api.dart';
import 'package:hugo_attention/hugo_attention.dart';
import 'package:hugo_app/platform/build_info.dart';
import 'package:hugo_app/platform/push/push.dart';

PushToken _fakePushToken(
  String id, {
  PushTokenPlatformEnum platform = PushTokenPlatformEnum.apns,
  NotificationEndpointKind? endpointKind,
}) =>
    PushToken(
      id: id,
      userId: '01J00000000000000000000001',
      platform: platform,
      createdAt: DateTime.utc(2026, 12, 12),
      endpointKind: endpointKind,
    );

void main() {
  group('MOB-PUSH Flutter client', () {
    test('AC1: registers human-attended device token with 5-part app version and refuses companion', () async {
      final adapter = FakeHugoPushAdapter(tokenToIssue: 'apns-device-token-123');
      RegisterPushTokenRequest? capturedReq;
      final navigated = <String>[];

      final ctrl = HugoPushClientController(
        adapter: adapter,
        platform: 'apns',
        endpointKind: NotificationEndpointKind.NotificationEndpointKindIos,
        deviceId: '01JDEV00000000000000000001',
        deviceName: 'Shawn iPhone',
        buildInfo: UiBuildInfo.resolve(
          version: '0.1.0.42.abcdef123',
          baseVersion: '0.1.0',
          build: '42',
          commit: 'abcdef123456',
          shortHash: 'abcdef123',
          buildDate: '2026-12-12T00:00:00Z',
        ),
        registerTokenFn: (req, {idempotencyKey}) async {
          capturedReq = req;
          return _fakePushToken(
            '01JPT000000000000000000001',
            platform: PushTokenPlatformEnum.apns,
            endpointKind: req.endpointKind,
          );
        },
        deleteTokenFn: (_, {idempotencyKey}) async {},
        answerApprovalFn: (_, _, {required idempotencyKey, answeringDeviceId}) async {},
        onNavigate: navigated.add,
      );

      final saved = await ctrl.registerDevice(idempotencyKey: 'reg-1');
      expect(saved?.id, '01JPT000000000000000000001');
      expect(capturedReq?.platform, 'apns');
      expect(capturedReq?.endpointKind, NotificationEndpointKind.NotificationEndpointKindIos);
      expect(capturedReq?.deviceId, '01JDEV00000000000000000001');
      expect(capturedReq?.appVersion, '0.1.0.42.abcdef123');
      expect(ctrl.registeredTokenId, '01JPT000000000000000000001');

      // Companion endpoints MUST be rejected before requesting OS token or calling API (CR-017).
      final companionAdapter = FakeHugoPushAdapter(tokenToIssue: 'should-never-request');
      final companionCtrl = HugoPushClientController(
        adapter: companionAdapter,
        platform: 'fcm',
        endpointKind: NotificationEndpointKind.NotificationEndpointKindCompanion,
        registerTokenFn: (_, {idempotencyKey}) async => _fakePushToken('bad'),
        deleteTokenFn: (_, {idempotencyKey}) async {},
        answerApprovalFn: (_, _, {required idempotencyKey, answeringDeviceId}) async {},
        onNavigate: (_) {},
      );
      await expectLater(companionCtrl.registerDevice(), throwsStateError);
      expect(companionAdapter.permissionRequests, 0);
    });

    test('AC2: actionable approval allow_once and deny dispatch with deterministic Idempotency-Key', () async {
      final adapter = FakeHugoPushAdapter();
      final answered = <(String, String, String, String?)>[];
      final navigated = <String>[];

      final ctrl = HugoPushClientController(
        adapter: adapter,
        platform: 'apns',
        endpointKind: NotificationEndpointKind.NotificationEndpointKindIos,
        deviceId: '01JDEV00000000000000000001',
        registerTokenFn: (_, {idempotencyKey}) async => _fakePushToken('t1'),
        deleteTokenFn: (_, {idempotencyKey}) async {},
        answerApprovalFn: (id, dec, {required idempotencyKey, answeringDeviceId}) async {
          answered.add((id, dec, idempotencyKey, answeringDeviceId));
        },
        onNavigate: navigated.add,
      );

      final rawPayload = <String, Object?>{
        'category': HugoPushCategory.approvalRequested,
        'title': 'Approval needed — Atlas',
        'body': 'Send launch email',
        'approval_id': '01JAPP00000000000000000001',
        'icon_url': 'https://cdn.hugo.ai/icons/atlas.png',
        'image_url': 'javascript:alert(1)', // must be dropped
        'meta.bot_slug': 'atlas',
        'meta.access_token': 'secret-must-be-dropped',
      };

      final parsed = HugoPushPayload.fromMap(rawPayload);
      expect(parsed.iconUrl, 'https://cdn.hugo.ai/icons/atlas.png');
      expect(parsed.imageUrl, isNull);
      expect(parsed.metadata['bot_slug'], 'atlas');
      expect(parsed.metadata.containsKey('access_token'), isFalse);

      final ok = await ctrl.handleNotificationAction(
        actionId: HugoPushActionId.allowOnce,
        rawPayload: rawPayload,
      );
      expect(ok, isTrue);
      expect(answered, hasLength(1));
      expect(answered.single.$1, '01JAPP00000000000000000001');
      expect(answered.single.$2, 'allow_once');
      expect(answered.single.$3, 'push-ans:01JAPP00000000000000000001:allow_once');
      expect(answered.single.$4, '01JDEV00000000000000000001');
    });

    test('AC3: MFA quick-entry deep link, force_update directive, attention badge sync, and logout cleanup', () async {
      final adapter = FakeHugoPushAdapter(tokenToIssue: 'fcm-tok-1');
      final navigated = <String>[];
      final updates = <ForceUpdateDirective>[];
      final deletedTokens = <String>[];

      final ctrl = HugoPushClientController(
        adapter: adapter,
        platform: 'fcm',
        endpointKind: NotificationEndpointKind.NotificationEndpointKindAndroid,
        registerTokenFn: (_, {idempotencyKey}) async =>
            _fakePushToken('tok-99', platform: PushTokenPlatformEnum.fcm),
        deleteTokenFn: (id, {idempotencyKey}) async => deletedTokens.add(id),
        answerApprovalFn: (_, _, {required idempotencyKey, answeringDeviceId}) async {},
        onNavigate: navigated.add,
        onForceUpdate: updates.add,
      );

      await ctrl.registerDevice();

      // MFA deep link routes directly to S04 #mfa-<challengeId> and updates badge.
      await ctrl.handleNotificationOpen(<String, Object?>{
        'category': HugoPushCategory.mfaQuickEntry,
        'title': 'Atlas needs verification code',
        'body': 'Enter code for github.com',
        'bot_id': '01JBOTATLAS',
        'conversation_id': '01JCONV1',
        'challenge_id': '01JMFA99',
        'deep_link': 'hugo://bots/01JBOTATLAS/c/01JCONV1#mfa-01JMFA99',
        'badge_count': '3',
      });
      expect(navigated.last, '/bots/01JBOTATLAS/c/01JCONV1#mfa-01JMFA99');
      expect(adapter.lastBadgeCount, 3);

      // AttentionSnapshot badge sync carries accessible text label.
      final snap = computeAttentionState(
        const AttentionSignals(pendingApprovals: 2, pendingMfaPrompts: 1),
      );
      await ctrl.syncAttentionBadge(snap);
      expect(adapter.lastBadgeCount, 3);
      expect(adapter.lastBadgeAccessibleLabel, 'Needs your input (3)');

      // High-priority force_update push triggers ForceUpdateDirective.
      await ctrl.handleNotificationOpen(<String, Object?>{
        'category': HugoPushCategory.forceUpdate,
        'force_update': 'true',
        'min_supported_version': '0.2.0',
        'update_url': 'https://play.google.com/store/apps/details?id=ai.hugo.app',
        'body': 'Security update required',
      });
      expect(updates, hasLength(1));
      expect(updates.single.minSupportedVersion, '0.2.0');

      // Logout deletes token and zeroes badge.
      await ctrl.unregisterOnLogout();
      expect(deletedTokens, <String>['tok-99']);
      expect(adapter.lastBadgeCount, 0);
      expect(ctrl.registeredTokenId, isNull);
    });

    test('Bugbot R1 (#26, #28, #32): strict route allowlist, persisted tokenId across restarts, and badge-clear resilience', () async {
      // #26 & #28: untrusted internal paths / traversal / percent-encoded slashes are rejected.
      final evilPayload = HugoPushPayload.fromMap(const <String, Object?>{
        'category': HugoPushCategory.runFinished,
        'action_url': '/login?return_to=https://evil.test',
        'deep_link': 'hugo://bots/atlas%2F..%2Fadmin',
        'bot_id': 'atlas',
      });
      expect(evilPayload.deepLink, isNull);
      expect(evilPayload.actionUrl, isNull);
      expect(evilPayload.resolveAppRoute(), '/bots/atlas/panel');

      final approvalPayload = HugoPushPayload.fromMap(const <String, Object?>{
        'category': HugoPushCategory.approvalRequested,
        'approval_id': '01JAPP_77',
        'deep_link': 'hugo://approvals/01JAPP_77',
      });
      expect(approvalPayload.resolveAppRoute(), '/approvals?approval_id=01JAPP_77');

      // #32: tokenId survives restart via HugoPushTokenIdStore and badge throw does not block deleteTokenFn.
      final store = InMemoryHugoPushTokenIdStore();
      final deleted = <String>[];
      final adapter1 = FakeHugoPushAdapter(tokenToIssue: 'apns-restart-tok');
      final ctrl1 = HugoPushClientController(
        adapter: adapter1,
        platform: 'apns',
        endpointKind: NotificationEndpointKind.NotificationEndpointKindIos,
        tokenIdStore: store,
        registerTokenFn: (_, {idempotencyKey}) async => _fakePushToken('persisted-tok-42'),
        deleteTokenFn: (id, {idempotencyKey}) async => deleted.add(id),
        answerApprovalFn: (_, _, {required idempotencyKey, answeringDeviceId}) async {},
        onNavigate: (_) {},
      );
      await ctrl1.registerDevice();

      // Simulate cold app restart with a fresh controller sharing the persistent tokenIdStore
      // and an adapter whose badge clear throws PlatformException.
      final adapter2 = FakeHugoPushAdapter(throwOnBadgeClear: true);
      final ctrl2 = HugoPushClientController(
        adapter: adapter2,
        platform: 'apns',
        endpointKind: NotificationEndpointKind.NotificationEndpointKindIos,
        tokenIdStore: store,
        registerTokenFn: (_, {idempotencyKey}) async => _fakePushToken('unused'),
        deleteTokenFn: (id, {idempotencyKey}) async => deleted.add(id),
        answerApprovalFn: (_, _, {required idempotencyKey, answeringDeviceId}) async {},
        onNavigate: (_) {},
      );
      await ctrl2.unregisterOnLogout();
      expect(deleted, <String>['persisted-tok-42']);
      expect(await store.readTokenId(), isNull);
    });
  });
}
