// Ticket: CAP-NOTIFY-UNIVERSAL
import 'package:flutter_test/flutter_test.dart';
import 'package:hugo_api/hugo_api.dart';
import 'package:hugo_app/app/screen_state.dart';
import 'package:hugo_app/features/notifications/notifications.dart';
import 'package:hugo_ui/hugo_ui.dart';
import 'package:material_ui/material_ui.dart';

NotificationMessage _sampleNotification() => NotificationMessage(
      id: '01J00000000000000000000501',
      scope: NotificationScope.NotificationScopeAccount,
      userId: '01J00000000000000000000001',
      title: 'Companion re-authorization required',
      body: 'Atlas Companion Box token expired. Tap to approve re-auth.',
      iconUrl: 'https://hugo.localtest.me/assets/icons/reauth.png',
      imageUrl: 'https://hugo.localtest.me/assets/cards/atlas.png',
      actionUrl: 'hugo://settings/profile?reauth=1',
      priority: NotificationPriority.NotificationPriorityUrgent,
      category: 'reauth',
      deliveredCount: 5,
      failedCount: 0,
      skippedCompanionCount: 1,
      createdAt: DateTime.utc(2026, 12, 12, 12, 0, 0),
    );

List<NotificationEndpoint> _sampleEndpoints() => <NotificationEndpoint>[
      NotificationEndpoint(
        deviceId: '01J00000000000000000000101',
        deviceName: 'Acme MacBook Pro',
        endpointKind: NotificationEndpointKind.NotificationEndpointKindMacos,
        eligibleForNotifications: true,
        pushRegistered: true,
      ),
      NotificationEndpoint(
        deviceId: '01J00000000000000000000105',
        deviceName: 'Atlas box',
        endpointKind:
            NotificationEndpointKind.NotificationEndpointKindCompanion,
        eligibleForNotifications: false,
        pushRegistered: false,
      ),
    ];

Widget _wrap(Widget child) {
  return MaterialApp(
    theme: HugoTheme.light(),
    home: Scaffold(body: child),
  );
}

void main() {
  group('Flutter universal notifications (CAP-NOTIFY-UNIVERSAL)', () {
    test('classifies human endpoints and excludes companion devices', () {
      expect(
        isHumanNotificationEndpoint(
          NotificationEndpointKind.NotificationEndpointKindIos,
        ),
        isTrue,
      );
      expect(
        isHumanNotificationEndpoint(
          NotificationEndpointKind.NotificationEndpointKindMacos,
        ),
        isTrue,
      );
      expect(
        isHumanNotificationEndpoint(
          NotificationEndpointKind.NotificationEndpointKindWindows,
        ),
        isTrue,
      );
      expect(
        isHumanNotificationEndpoint(
          NotificationEndpointKind.NotificationEndpointKindAndroid,
        ),
        isTrue,
      );
      expect(
        isHumanNotificationEndpoint(
          NotificationEndpointKind.NotificationEndpointKindWeb,
        ),
        isTrue,
      );
      expect(
        isHumanNotificationEndpoint(
          NotificationEndpointKind.NotificationEndpointKindCompanion,
        ),
        isFalse,
      );

      expect(
        detectHumanEndpointKind(
          platformOverride: TargetPlatform.iOS,
          isWebOverride: false,
        ),
        NotificationEndpointKind.NotificationEndpointKindIos,
      );
      expect(
        detectHumanEndpointKind(
          platformOverride: TargetPlatform.windows,
          isWebOverride: false,
        ),
        NotificationEndpointKind.NotificationEndpointKindWindows,
      );
      expect(
        detectHumanEndpointKind(isWebOverride: true),
        NotificationEndpointKind.NotificationEndpointKindWeb,
      );
    });

    test('sanitizes media and action URLs and rejects companion presentation',
        () async {
      expect(
        sanitizeNotificationMediaUrl('https://hugo.localtest.me/icon.png'),
        'https://hugo.localtest.me/icon.png',
      );
      expect(sanitizeNotificationMediaUrl('javascript:alert(1)'), isNull);
      expect(
        sanitizeNotificationActionUrl('hugo://settings/profile?reauth=1'),
        'hugo://settings/profile?reauth=1',
      );
      expect(sanitizeNotificationActionUrl('data:text/html,boom'), isNull);

      final presenter = RecordingNotificationPresenter();
      final payload = await presenter.present(
        _sampleNotification(),
        endpointKind: NotificationEndpointKind.NotificationEndpointKindIos,
      );
      expect(payload.title, 'Companion re-authorization required');
      expect(payload.iconUrl, 'https://hugo.localtest.me/assets/icons/reauth.png');
      expect(payload.imageUrl, 'https://hugo.localtest.me/assets/cards/atlas.png');
      expect(payload.actionUrl, 'hugo://settings/profile?reauth=1');
      expect(presenter.presented, hasLength(1));

      await expectLater(
        () => presenter.present(
          _sampleNotification(),
          endpointKind:
              NotificationEndpointKind.NotificationEndpointKindCompanion,
        ),
        throwsA(isA<CompanionNotificationUnsupportedException>()),
      );
      expect(presenter.presented, hasLength(1));
    });

    testWidgets('renders rich notifications, companion exclusion, and clicks',
        (WidgetTester tester) async {
      String? markedReadId;
      String? openedActionUrl;
      final notif = _sampleNotification();

      await tester.pumpWidget(
        _wrap(
          NotificationsView(
            status: HugoScreenStatus.ready,
            notifications: <NotificationMessage>[notif],
            endpoints: _sampleEndpoints(),
            onMarkRead: (id) => markedReadId = id,
            onOpenAction: (url, _) => openedActionUrl = url,
          ),
        ),
      );

      expect(find.text('Companion re-authorization required'), findsOneWidget);
      expect(find.text('Urgent'), findsOneWidget);
      expect(find.text('1 companion skipped'), findsOneWidget);
      expect(find.text('Eligible'), findsOneWidget);
      expect(find.text('Excluded (companion)'), findsOneWidget);

      await tester.tap(find.byKey(Key('notification-action-${notif.id}')));
      await tester.pump();
      expect(openedActionUrl, 'hugo://settings/profile?reauth=1');

      await tester.tap(find.byKey(Key('notification-mark-read-${notif.id}')));
      await tester.pump();
      expect(markedReadId, notif.id);
    });

    testWidgets('renders loading, empty, error, and offline states',
        (WidgetTester tester) async {
      var retried = false;
      for (final st in <HugoScreenStatus>[
        HugoScreenStatus.loading,
        HugoScreenStatus.empty,
        HugoScreenStatus.error,
        HugoScreenStatus.offline,
      ]) {
        await tester.pumpWidget(
          _wrap(
            NotificationsView(
              status: st,
              notifications: const <NotificationMessage>[],
              onRetry: () => retried = true,
            ),
          ),
        );
        expect(find.byKey(Key('screen-state-${st.name}')), findsOneWidget);
      }
      expect(retried, isFalse);
    });
  });
}
