import 'package:material_ui/material_ui.dart';
import 'package:flutter_test/flutter_test.dart';
import 'package:hugo_api/hugo_api.dart';
import 'package:hugo_attention/hugo_attention.dart';
import 'package:hugo_app/data/repos/repo_result.dart';
import 'package:hugo_app/platform/native/native.dart';

void main() {
  group('PKG-NATIVE Desktop Native Integrations', () {
    // AC1: Given an OS approval notification, when the user clicks Allow,
    // then POST /api/v1/approvals/{id}/answer is called with allow_once.
    test('AC1: OS approval notification Allow calls answerApproval with allow_once and Idempotency-Key', () async {
      final adapter = FakeHugoDesktopNotificationAdapter();
      final calls = <(String, String, String, String?)>[];
      final navigated = <String>[];

      final ctrl = HugoDesktopNotificationsController(
        adapter: adapter,
        deviceId: '01JDESK0000000000000000001',
        onNavigate: navigated.add,
        answerApprovalFn: (id, decision, {required idempotencyKey, answeringDeviceId}) async {
          calls.add((id, decision, idempotencyKey, answeringDeviceId));
        },
      );

      await ctrl.presentApprovalRequest(
        approvalId: '01JAPP00000000000000000042',
        botName: 'Atlas',
        summary: 'Deploy release artifact to staging',
        iconUrl: 'https://cdn.hugo.ai/icons/atlas.png',
        imageUrl: 'https://cdn.hugo.ai/previews/staging.png',
        metadata: const <String, String>{'bot_slug': 'atlas'},
      );
      expect(adapter.shown, hasLength(1));
      expect(adapter.shown.single.actions.map((a) => a.id), <String>['allow_once', 'deny']);
      expect(adapter.shown.single.iconUrl, 'https://cdn.hugo.ai/icons/atlas.png');

      final handled = await ctrl.handleAction(
        notificationId: 'approval:01JAPP00000000000000000042',
        actionId: 'allow_once',
      );
      expect(handled, isTrue);
      expect(calls, hasLength(1));
      expect(calls.single.$1, '01JAPP00000000000000000042');
      expect(calls.single.$2, 'allow_once');
      expect(calls.single.$3, 'desktop-notif:01JAPP00000000000000000042:allow_once');
      expect(calls.single.$4, '01JDESK0000000000000000001');
      expect(adapter.dismissed, contains('approval:01JAPP00000000000000000042'));
    });

    // AC2: Given a hugo:// link for a bot in another account, when opened,
    // then the app shows Not Found (404) without leaking tenant existence.
    testWidgets('AC2: cross-account hugo:// bot link resolves to Not Found view', (tester) async {
      final resolver = HugoDeepLinkResolver(
        lookupBot: (botId) async {
          if (botId == '01JBOTATLAS_ACME') {
            return Bot(id: botId, name: 'Atlas');
          }
          // Cross-tenant 404 from cloud API.
          throw const HugoApiException(message: 'Not found', statusCode: 404);
        },
      );

      final owned = await resolver.resolve('hugo://bots/01JBOTATLAS_ACME/c/01JCONV1');
      expect(owned.isNotFound, isFalse);
      expect(owned.route, '/bots/01JBOTATLAS_ACME/c/01JCONV1');

      final crossAccount = await resolver.resolve('hugo://bots/01JBOT_GLOBEX_SECRET');
      expect(crossAccount.isNotFound, isTrue);
      expect(crossAccount.route, '/not-found');

      // Traversal / malicious schemes are rejected safely.
      final traversal = await resolver.resolve('hugo://bots/../../etc/passwd');
      expect(traversal.isNotFound, isTrue);
      final badScheme = await resolver.resolve('javascript:alert(1)');
      expect(badScheme.isNotFound, isTrue);

      var returnedHome = false;
      await tester.pumpWidget(
        MaterialApp(
          home: HugoDeepLinkNotFoundView(
            onReturnHome: () => returnedHome = true,
          ),
        ),
      );
      expect(find.byKey(const Key('deeplink-not-found-view')), findsOneWidget);
      expect(find.text('Not found'), findsOneWidget);

      await tester.tap(find.byKey(const Key('deeplink-not-found-home-btn')));
      await tester.pump();
      expect(returnedHome, isTrue);
    });

    // AC3: Global summon shortcut & file drag-and-drop into chat attachments.
    test('AC3: global hotkey summon and drag-and-drop file validation', () async {
      final hotkeyAdapter = FakeHugoHotkeyAdapter();
      var summoned = false;
      final hotkeyCtrl = HugoGlobalHotkeyController(
        adapter: hotkeyAdapter,
        onSummonComposer: () => summoned = true,
      );

      await hotkeyCtrl.register(HugoHotkeyChord.defaultMacOS);
      expect(hotkeyCtrl.isRegistered, isTrue);
      expect(hotkeyAdapter.registered[HugoGlobalHotkeyController.summonShortcutId]?.displayLabel, 'Cmd+Shift+H');

      await hotkeyCtrl.handleTriggered(HugoGlobalHotkeyController.summonShortcutId);
      expect(hotkeyAdapter.summonCount, 1);
      expect(summoned, isTrue);

      await hotkeyCtrl.unregister();
      expect(hotkeyCtrl.isRegistered, isFalse);

      // File drag-and-drop validation.
      const dropCtrl = HugoFileDropController(maxFileBytes: 1024 * 1024);
      final result = dropCtrl.validateDrop(const <HugoDroppedFile>[
        HugoDroppedFile(name: 'report.pdf', path: '/tmp/report.pdf', sizeBytes: 4096, mimeType: 'application/pdf'),
        HugoDroppedFile(name: 'huge.bin', path: '/tmp/huge.bin', sizeBytes: 2 * 1024 * 1024, mimeType: 'application/octet-stream'),
        HugoDroppedFile(name: '', path: '/tmp/empty', sizeBytes: 10, mimeType: 'text/plain'),
      ]);
      expect(result.accepted, hasLength(1));
      expect(result.accepted.single.name, 'report.pdf');
      expect(result.rejectedReasons, hasLength(2));
    });

    // AC_CR009_1: Tray/menu-bar icon transitions deterministically across all
    // 5 AttentionState values with PNG+SVG assets, text labels (never color-alone),
    // and click-to-jump directly to the pending attention item.
    test('AC_CR009_1: 5-state desktop tray attention transitions, badges, text labels, and click-to-jump', () async {
      final adapter = FakeHugoTrayAdapter();
      final navigated = <String>[];
      final tray = HugoDesktopTrayController(
        adapter: adapter,
        platform: TrayPlatform.macos,
        onNavigate: navigated.add,
      );

      // 1. Idle (Ready)
      final idle = await tray.updateFromSignals(const AttentionSignals(online: true));
      expect(idle.snapshot.state, AttentionState.idle);
      expect(idle.statusLabel, 'Ready');
      expect(idle.iconPngBytes.sublist(0, 8), <int>[137, 80, 78, 71, 13, 10, 26, 10]);
      expect(idle.iconSvg, contains('aria-label="Ready"'));

      // 2. Working (run.started)
      final working = await tray.applyStreamEvent(
        const AttentionStreamEvent(type: 'run.started', runId: 'r1', botId: 'atlas'),
      );
      expect(working.snapshot.state, AttentionState.working);
      expect(working.statusLabel, 'Working (1)');

      // 3. Attention Needed (approval.requested)
      final attention = await tray.applyStreamEvent(
        const AttentionStreamEvent(
          type: 'approval.requested',
          botId: 'atlas',
          conversationId: 'c1',
          data: <String, Object?>{'approval_id': 'app-1'},
        ),
      );
      expect(attention.snapshot.state, AttentionState.attentionNeeded);
      expect(attention.statusLabel, 'Needs input (1)');
      expect(attention.menuItems.any((m) => m.id == 'jump_attention' && m.route == '/approvals'), isTrue);

      final clickedRoute = await tray.handleTrayClick();
      expect(clickedRoute, '/approvals');
      expect(adapter.showWindowCalls, 1);
      expect(navigated.last, '/approvals');

      // 4. Urgent (run.failed outranks attention_needed!)
      final urgent = await tray.applyStreamEvent(
        const AttentionStreamEvent(
          type: 'run.failed',
          runId: 'r1',
          botId: 'atlas',
          conversationId: 'c1',
        ),
      );
      expect(urgent.snapshot.state, AttentionState.urgent);
      expect(urgent.statusLabel, 'Urgent (1)');
      final urgentClick = await tray.handleTrayClick();
      expect(urgentClick, '/bots/atlas/c/c1');

      // 5. Offline (disconnected with no active/pending items)
      final offline = await tray.updateFromSignals(const AttentionSignals(online: false));
      expect(offline.snapshot.state, AttentionState.offline);
      expect(offline.statusLabel, 'Offline');
      expect(offline.tooltip, contains('Offline'));
    });

    test('Bugbot R1 (#26, #27, #35, #36): strict deep links, HugoRoutes mapping, tray tracker sync, and hotkey reset on failure', () async {
      // #26 & #27: routes match HugoRoutes, reject encoded traversal & bots/new collision, allow share & voice.
      expect(parseHugoDeepLink('hugo://bots/atlas').route, '/bots/atlas/panel');
      expect(parseHugoDeepLink('hugo://approvals/app_1').route, '/approvals?approval_id=app_1');
      expect(parseHugoDeepLink('hugo://settings/devices').route, '/devices');
      expect(parseHugoDeepLink('hugo://share').kind, HugoDeepLinkKind.share);
      expect(parseHugoDeepLink('hugo://voice/atlas').route, '/bots/atlas/panel');
      expect(parseHugoDeepLink('hugo://bots/new').kind, HugoDeepLinkKind.notFound);
      expect(parseHugoDeepLink('hugo://bots/atlas%2F..%2Fadmin').kind, HugoDeepLinkKind.notFound);
      expect(parseHugoDeepLink('hugo://bots/atlas%5cadmin').kind, HugoDeepLinkKind.notFound);
      expect(parseHugoDeepLink('hugo://bots/%2e%2e').kind, HugoDeepLinkKind.notFound);

      // #35: updateFromSignals synchronizes internal tracker so subsequent setOnline preserves counts.
      final trayAdapter = FakeHugoTrayAdapter();
      final tray = HugoDesktopTrayController(
        adapter: trayAdapter,
        onNavigate: (_) {},
      );
      await tray.updateFromSignals(const AttentionSignals(online: false, pendingApprovals: 2));
      expect(tray.snapshot.state, AttentionState.attentionNeeded);
      expect(tray.snapshot.badgeCount, 2);
      final afterOnline = await tray.setOnline(true);
      expect(afterOnline.snapshot.state, AttentionState.attentionNeeded);
      expect(afterOnline.snapshot.badgeCount, 2);

      // #36: failed re-registration leaves controller marked unregistered with null activeChord.
      final hkAdapter = FakeHugoHotkeyAdapter();
      final hkCtrl = HugoGlobalHotkeyController(
        adapter: hkAdapter,
        onSummonComposer: () {},
      );
      await hkCtrl.register(HugoHotkeyChord.defaultMacOS);
      expect(hkCtrl.isRegistered, isTrue);
      hkAdapter.failNextRegister = true;
      await expectLater(
        hkCtrl.register(HugoHotkeyChord.defaultWindowsLinux),
        throwsStateError,
      );
      expect(hkCtrl.isRegistered, isFalse);
      expect(hkCtrl.activeChord, isNull);
    });

    test('AC13a: seeded approval cleared by approval.answered', () async {
      final tray = HugoDesktopTrayController(
        adapter: FakeHugoTrayAdapter(),
        onNavigate: (_) {},
      );
      await tray.updateFromSignals(
        const AttentionSignals(
          pendingApprovals: 1,
          targets: <AttentionTarget>[
            AttentionTarget(
              kind: AttentionTargetKind.approval,
              id: 'app-seeded-1',
              route: '/approvals',
            ),
          ],
        ),
      );
      expect(tray.snapshot.state, AttentionState.attentionNeeded);
      expect(tray.snapshot.badgeCount, 1);

      final next = await tray.applyStreamEvent(
        const AttentionStreamEvent(
          type: 'approval.answered',
          data: <String, Object?>{'approval_id': 'app-seeded-1'},
        ),
      );
      expect(next.snapshot.state, AttentionState.idle);
      expect(next.snapshot.badgeCount, 0);
      expect(next.snapshot.primaryTarget, isNull);
    });

    test('AC13b: placeholder replaced (not double-counted) by approval.requested for unseen id', () async {
      final tray = HugoDesktopTrayController(
        adapter: FakeHugoTrayAdapter(),
        onNavigate: (_) {},
      );
      await tray.updateFromSignals(
        const AttentionSignals(pendingApprovals: 1),
      );
      expect(tray.snapshot.badgeCount, 1);

      final next = await tray.applyStreamEvent(
        const AttentionStreamEvent(
          type: 'approval.requested',
          data: <String, Object?>{'approval_id': 'app-live-2'},
        ),
      );
      expect(next.snapshot.state, AttentionState.attentionNeeded);
      expect(next.snapshot.badgeCount, 1);
      expect(next.snapshot.primaryTarget?.id, 'app-live-2');
    });

    test('AC13c: placeholder dropped by approval.answered for unseen id', () async {
      final tray = HugoDesktopTrayController(
        adapter: FakeHugoTrayAdapter(),
        onNavigate: (_) {},
      );
      await tray.updateFromSignals(
        const AttentionSignals(pendingApprovals: 1),
      );
      expect(tray.snapshot.badgeCount, 1);

      final next = await tray.applyStreamEvent(
        const AttentionStreamEvent(
          type: 'approval.answered',
          data: <String, Object?>{'approval_id': 'app-unknown'},
        ),
      );
      expect(next.snapshot.state, AttentionState.idle);
      expect(next.snapshot.badgeCount, 0);
    });

    test('AC13d: run.started clears seeded failed_run target', () async {
      final tray = HugoDesktopTrayController(
        adapter: FakeHugoTrayAdapter(),
        onNavigate: (_) {},
      );
      await tray.updateFromSignals(
        const AttentionSignals(
          failedRuns: 1,
          targets: <AttentionTarget>[
            AttentionTarget(
              kind: AttentionTargetKind.failedRun,
              id: 'run-fail-1',
              route: '/bots/atlas/c/c1',
            ),
          ],
        ),
      );
      expect(tray.snapshot.state, AttentionState.urgent);
      expect(tray.snapshot.primaryTarget?.id, 'run-fail-1');

      final next = await tray.applyStreamEvent(
        const AttentionStreamEvent(
          type: 'run.started',
          runId: 'run-fail-1',
        ),
      );
      expect(next.snapshot.state, AttentionState.working);
      expect(next.snapshot.badgeCount, 1);
      expect(next.snapshot.primaryTarget, isNull);
    });

    test('AC13e: seeded run target never becomes stale primary', () async {
      final tray = HugoDesktopTrayController(
        adapter: FakeHugoTrayAdapter(),
        onNavigate: (_) {},
      );
      await tray.updateFromSignals(
        const AttentionSignals(
          activeRuns: 2,
          targets: <AttentionTarget>[
            AttentionTarget(
              kind: AttentionTargetKind.run,
              id: 'run-active-1',
              route: '/bots/atlas/c/c1',
            ),
          ],
        ),
      );
      expect(tray.snapshot.state, AttentionState.working);
      expect(tray.snapshot.badgeCount, 2);
      expect(tray.snapshot.primaryTarget, isNull);

      final next = await tray.applyStreamEvent(
        const AttentionStreamEvent(
          type: 'run.finished',
          runId: 'run-active-1',
        ),
      );
      expect(next.snapshot.state, AttentionState.working);
      expect(next.snapshot.badgeCount, 1);
      expect(next.snapshot.primaryTarget, isNull);
    });

    test('AC13f: active run transitioning to run.failed preserves pre-existing seeded failedRuns placeholder', () async {
      final tray = HugoDesktopTrayController(
        adapter: FakeHugoTrayAdapter(),
        onNavigate: (_) {},
      );
      await tray.updateFromSignals(
        const AttentionSignals(activeRuns: 1, failedRuns: 1),
      );
      expect(tray.snapshot.state, AttentionState.urgent);
      expect(tray.snapshot.badgeCount, 1);

      await tray.applyStreamEvent(
        const AttentionStreamEvent(type: 'run.started', runId: 'r1'),
      );
      expect(tray.snapshot.totals.working, 1);
      expect(tray.snapshot.totals.urgent, 1);

      final afterFail = await tray.applyStreamEvent(
        const AttentionStreamEvent(
          type: 'run.failed',
          runId: 'r1',
          botId: 'atlas',
          conversationId: 'c1',
        ),
      );
      expect(afterFail.snapshot.state, AttentionState.urgent);
      expect(afterFail.snapshot.totals.working, 0);
      expect(afterFail.snapshot.totals.urgent, 2);
      expect(afterFail.snapshot.badgeCount, 2);
      expect(afterFail.snapshot.primaryTarget?.id, 'r1');
    });

    test('AC14: sanitizeInternalAppRoute accepts every registered HugoRoutes path and rejects invalid/excluded routes', () {
      const allowedCases = <(String, String)>[
        ('/', '/'),
        ('/roster', '/'),
        ('/approvals', '/approvals'),
        ('/approvals?approval_id=app_1', '/approvals?approval_id=app_1'),
        ('/approvals/app_2#card', '/approvals?approval_id=app_2#card'),
        ('/routines', '/routines'),
        ('/skills', '/skills'),
        ('/plugins', '/plugins'),
        ('/mcp', '/mcp'),
        ('/companions', '/companions'),
        ('/devices', '/devices'),
        ('/models', '/models'),
        ('/audit', '/audit'),
        ('/health', '/health'),
        ('/settings', '/settings'),
        ('/settings/devices', '/devices'),
        ('/settings/profile', '/settings/profile'),
        ('/link', '/link'),
        ('/channels/ch_123', '/channels/ch_123'),
        ('/computers/comp_1/live', '/computers/comp_1/live'),
        ('/computers/comp_1/tools', '/computers/comp_1/tools'),
        ('/bots/atlas/panel', '/bots/atlas/panel'),
        ('/bots/atlas/teach', '/bots/atlas/teach'),
        ('/bots/atlas/memory', '/bots/atlas/memory'),
        ('/bots/atlas/c/conv_1#card', '/bots/atlas/c/conv_1#card'),
        ('/skills?ignored=1#top', '/skills#top'),
        ('hugo://mcp#top', '/mcp#top'),
        ('hugo://settings/profile', '/settings/profile'),
        ('hugo://channels/ch_123', '/channels/ch_123'),
        ('hugo://computers/comp_1/live', '/computers/comp_1/live'),
        ('hugo://computers/comp_1/tools', '/computers/comp_1/tools'),
      ];
      for (final (input, expected) in allowedCases) {
        expect(sanitizeInternalAppRoute(input), expected, reason: 'input=$input');
      }

      const rejectedCases = <String>[
        '/bots/new',
        '/login',
        '/assignments',
        '/credentials',
        '/channels/..%2fadmin',
        '/computers/comp_1/unknown',
        'hugo://login',
        'hugo://assignments',
      ];
      for (final bad in rejectedCases) {
        expect(sanitizeInternalAppRoute(bad), isNull, reason: 'bad=$bad');
      }
    });
  });
}
