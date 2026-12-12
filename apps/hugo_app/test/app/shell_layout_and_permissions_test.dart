// Ticket: UIF-FL-SHELL
import 'package:flutter/services.dart';
import 'package:flutter_riverpod/flutter_riverpod.dart';
import 'package:flutter_test/flutter_test.dart';
import 'package:hugo_api/hugo_api.dart';
import 'package:hugo_app/app/app.dart';
import 'package:hugo_app/app/auth_state.dart';
import 'package:hugo_app/app/screen_state.dart';
import 'package:hugo_app/app/version_footer.dart';
import 'package:hugo_app/data/api_provider.dart';
import 'package:hugo_app/data/repos/repo_result.dart';
import 'package:hugo_app/platform/build_info.dart';
import 'package:hugo_ui/hugo_ui.dart';
import 'package:material_ui/material_ui.dart';

const UiBuildInfo _testBuildInfo = UiBuildInfo(
  version: '0.1.0.80.123456789',
  baseVersion: '0.1.0',
  build: '80',
  commit: '1234567890abcdef1234567890abcdef12345678',
  shortHash: '123456789',
  buildDate: '2026-12-12T12:00:00Z',
);

FleetReport _matchingFleetReport() => FleetReport(
      status: 'ok',
      service: 'hugo-cloud-api',
      mode: 'live',
      checkedAt: '2026-12-12T12:00:00Z',
      version: _testBuildInfo.version,
      allUp: true,
      allVersionMatch: true,
      totalServices: 1,
      upServices: 1,
      matchedServices: 1,
      services: const <FleetServiceRow>[],
      runnerd: const <FleetServiceRow>[],
    );

ShellPermissions _ownerPermissions() => ShellPermissions.fromPayload(
      const <String, Object?>{
        'permissions': <Map<String, Object?>>[
          <String, Object?>{'obj': 'bot', 'act': 'read', 'allow': true},
          <String, Object?>{'obj': 'bot', 'act': 'write', 'allow': true},
          <String, Object?>{'obj': 'channel', 'act': 'read', 'allow': true},
          <String, Object?>{'obj': 'approval', 'act': 'read', 'allow': true},
          <String, Object?>{'obj': 'routine', 'act': 'read', 'allow': true},
          <String, Object?>{'obj': 'skill', 'act': 'read', 'allow': true},
          <String, Object?>{'obj': 'plugin', 'act': 'read', 'allow': true},
          <String, Object?>{'obj': 'mcp_server', 'act': 'read', 'allow': true},
          <String, Object?>{'obj': 'computer', 'act': 'read', 'allow': true},
          <String, Object?>{'obj': 'device', 'act': 'read', 'allow': true},
          <String, Object?>{'obj': 'device', 'act': 'write', 'allow': true},
          <String, Object?>{'obj': 'inference', 'act': 'use', 'allow': true},
          <String, Object?>{'obj': 'audit', 'act': 'read', 'allow': true},
          <String, Object?>{'obj': 'self', 'act': 'read', 'allow': true},
        ],
      },
    );

Future<ProviderContainer> _pumpSignedInShell(
  WidgetTester tester, {
  required Size viewportSize,
  required ShellPermissions permissions,
}) async {
  tester.view.physicalSize = viewportSize;
  tester.view.devicePixelRatio = 1.0;
  addTearDown(() {
    tester.view.resetPhysicalSize();
    tester.view.resetDevicePixelRatio();
  });

  final tokenStore = InMemoryAuthTokenStore(
    const AuthSessionTokens(
      accessToken: 'tok_shell_test',
      refreshToken: 'ref_shell_test',
      accountId: 'acct_acme',
    ),
  );
  addTearDown(tokenStore.dispose);

  await tester.pumpWidget(
    ProviderScope(
      overrides: [
        buildInfoProvider.overrideWithValue(_testBuildInfo),
        authTokenStoreProvider.overrideWithValue(tokenStore),
        fleetVersionFetcherProvider.overrideWithValue(
          () async => _matchingFleetReport(),
        ),
        shellPermissionsProvider.overrideWith((ref) async => permissions),
      ],
      child: const HugoApp(),
    ),
  );
  await tester.pumpAndSettle();

  return ProviderScope.containerOf(tester.element(find.byType(HugoApp)));
}

void main() {
  group('ShellPermissions parsing', () {
    test('parses object lists, string lists, boolean maps, and deny overrides', () {
      final fromObjects = ShellPermissions.fromPayload(const <String, Object?>{
        'permissions': <Map<String, Object?>>[
          <String, Object?>{'obj': 'bot', 'act': 'read', 'allow': true},
          <String, Object?>{'obj': 'bot', 'act': 'write', 'allow': true},
          <String, Object?>{'obj': 'bot', 'act': 'write', 'allow': false},
          <String, Object?>{'obj': 'audit', 'act': 'read', 'effect': 'deny'},
        ],
      });
      expect(fromObjects.can('bot', 'read'), isTrue);
      expect(fromObjects.can('bot', 'write'), isFalse);
      expect(fromObjects.can('audit', 'read'), isFalse);

      final fromBoolMap = ShellPermissions.fromPayload(const <String, Object?>{
        'permissions': <String, Object?>{
          'approval:read': true,
          'approval:answer': true,
          'audit:read': false,
        },
      });
      expect(fromBoolMap.can('approval', 'read'), isTrue);
      expect(fromBoolMap.can('approval', 'answer'), isTrue);
      expect(fromBoolMap.can('audit', 'read'), isFalse);

      final fromActionLists = ShellPermissions.fromPayload(const <String, Object?>{
        'grants': <String, Object?>{
          'routine': <String>['read', 'write'],
          'skill': <String>['*'],
        },
      });
      expect(fromActionLists.can('routine', 'read'), isTrue);
      expect(fromActionLists.can('routine', 'write'), isTrue);
      expect(fromActionLists.can('routine', 'admin'), isFalse);
      expect(fromActionLists.can('skill', 'delete'), isTrue);
    });
  });

  group('Adaptive shell layout, permissions, command palette, and 5 states', () {
    testWidgets(
      'renders sidebar on wide viewports and navigates between shell screens',
      (WidgetTester tester) async {
        await _pumpSignedInShell(
          tester,
          viewportSize: const Size(1280, 900),
          permissions: _ownerPermissions(),
        );

        expect(find.byKey(const Key('shell-sidebar')), findsOneWidget);
        expect(find.byKey(const Key('shell-tabs')), findsNothing);
        expect(find.byKey(const Key('nav-roster')), findsOneWidget);
        expect(find.byKey(const Key('nav-approvals')), findsOneWidget);
        expect(find.byKey(const Key('nav-audit')), findsOneWidget);
        expect(find.byKey(const Key('nav-settings')), findsOneWidget);
        expect(find.byKey(const Key('roster-new-bot')), findsOneWidget);

        await tester.tap(find.byKey(const Key('nav-approvals')));
        await tester.pumpAndSettle();
        expect(find.byKey(const Key('approvals-page')), findsOneWidget);

        await tester.tap(find.byKey(const Key('nav-audit')));
        await tester.pumpAndSettle();
        expect(find.byKey(const Key('audit-page')), findsOneWidget);
      },
    );

    testWidgets(
      'renders bottom tabs and overflow sheet on narrow viewports',
      (WidgetTester tester) async {
        await _pumpSignedInShell(
          tester,
          viewportSize: const Size(430, 844),
          permissions: _ownerPermissions(),
        );

        expect(find.byKey(const Key('shell-tabs')), findsOneWidget);
        expect(find.byKey(const Key('shell-sidebar')), findsNothing);
        expect(find.byKey(const Key('tab-roster')), findsOneWidget);
        expect(find.byKey(const Key('tab-approvals')), findsOneWidget);
        expect(find.byKey(const Key('tab-settings')), findsOneWidget);

        await tester.tap(find.byKey(const Key('tab-approvals')));
        await tester.pumpAndSettle();
        expect(find.byKey(const Key('approvals-page')), findsOneWidget);

        // Secondary destinations open in tokenized bottom sheet.
        expect(find.byKey(const Key('shell-more-nav')), findsOneWidget);
        await tester.tap(find.byKey(const Key('shell-more-nav')));
        await tester.pumpAndSettle();
        expect(find.byKey(const Key('nav-sheet-skills')), findsOneWidget);

        await tester.tap(find.byKey(const Key('nav-sheet-skills')));
        await tester.pumpAndSettle();
        expect(find.byKey(const Key('skills-page')), findsOneWidget);
      },
    );

    testWidgets(
      'hides disallowed navigation items, screen actions, and command palette entries from getMyPermissions',
      (WidgetTester tester) async {
        final restricted = ShellPermissions.fromPayload(const <String, Object?>{
          'permissions': <String>[
            'bot:read',
            'approval:read',
            'approval:answer',
            'self:read',
          ],
        });

        await _pumpSignedInShell(
          tester,
          viewportSize: const Size(1280, 900),
          permissions: restricted,
        );

        // Permitted destinations remain visible.
        expect(find.byKey(const Key('nav-roster')), findsOneWidget);
        expect(find.byKey(const Key('nav-approvals')), findsOneWidget);
        expect(find.byKey(const Key('nav-settings')), findsOneWidget);

        // Disallowed destinations & write actions are hidden.
        expect(find.byKey(const Key('nav-audit')), findsNothing);
        expect(find.byKey(const Key('nav-routines')), findsNothing);
        expect(find.byKey(const Key('nav-skills')), findsNothing);
        expect(find.byKey(const Key('nav-plugins')), findsNothing);
        expect(find.byKey(const Key('nav-mcp')), findsNothing);
        expect(find.byKey(const Key('nav-companions')), findsNothing);
        expect(find.byKey(const Key('nav-devices')), findsNothing);
        expect(find.byKey(const Key('nav-models')), findsNothing);
        expect(find.byKey(const Key('roster-new-bot')), findsNothing);

        // Open command palette via cmdk-open and verify permission filtering.
        await tester.tap(find.byKey(const Key('cmdk-open')));
        await tester.pumpAndSettle();

        expect(find.byKey(const Key('cmdk-input')), findsOneWidget);
        expect(find.byKey(const Key('cmdk-item-nav-roster')), findsOneWidget);
        expect(
          find.byKey(const Key('cmdk-item-nav-approvals')),
          findsOneWidget,
        );
        expect(
          find.byKey(const Key('cmdk-item-system-health')),
          findsOneWidget,
        );

        expect(find.byKey(const Key('cmdk-item-nav-audit')), findsNothing);
        expect(find.byKey(const Key('cmdk-item-new-bot')), findsNothing);
        expect(find.byKey(const Key('cmdk-item-link-device')), findsNothing);
      },
    );

    testWidgets(
      'handles single permitted narrow tab safely without layout or assertion errors',
      (WidgetTester tester) async {
        final singleTabPerms = ShellPermissions.fromPayload(
          const <String, Object?>{
            'permissions': <String>['bot:read'],
          },
        );

        await _pumpSignedInShell(
          tester,
          viewportSize: const Size(400, 800),
          permissions: singleTabPerms,
        );

        expect(find.byKey(const Key('shell-tabs')), findsOneWidget);
        expect(find.byKey(const Key('tab-roster')), findsOneWidget);
        expect(find.byKey(const Key('shell-more-nav')), findsNothing);
      },
    );

    testWidgets(
      'command palette opens via button and Ctrl+K shortcut and navigates',
      (WidgetTester tester) async {
        await _pumpSignedInShell(
          tester,
          viewportSize: const Size(1280, 900),
          permissions: _ownerPermissions(),
        );

        await tester.tap(find.byKey(const Key('cmdk-open')));
        await tester.pumpAndSettle();
        expect(find.byKey(const Key('cmdk-input')), findsOneWidget);

        await tester.enterText(find.byKey(const Key('cmdk-input')), 'Routines');
        await tester.pumpAndSettle();
        await tester.tap(find.byKey(const Key('cmdk-item-nav-routines')));
        await tester.pumpAndSettle();

        expect(find.byKey(const Key('routines-page')), findsOneWidget);

        // Open again via keyboard shortcut Ctrl+K.
        await tester.sendKeyDownEvent(LogicalKeyboardKey.controlLeft);
        await tester.sendKeyEvent(LogicalKeyboardKey.keyK);
        await tester.sendKeyUpEvent(LogicalKeyboardKey.controlLeft);
        await tester.pumpAndSettle();

        expect(find.byKey(const Key('cmdk-input')), findsOneWidget);
      },
    );

    testWidgets(
      'shows offline-banner in shell when offline and supports all five screen states',
      (WidgetTester tester) async {
        final container = await _pumpSignedInShell(
          tester,
          viewportSize: const Size(1280, 900),
          permissions: _ownerPermissions(),
        );

        expect(find.byKey(const Key('offline-banner')), findsNothing);
        container
            .read(connectivityStatusProvider.notifier)
            .setStatus(ConnectivityStatus.offline);
        await tester.pumpAndSettle();

        expect(find.byKey(const Key('offline-banner')), findsOneWidget);
        expect(find.text('Offline'), findsOneWidget);

        // Verify all 5 HugoScreenStateView states independently.
        var retried = false;
        for (final status in HugoScreenStatus.values) {
          await tester.pumpWidget(
            MaterialApp(
              theme: HugoTheme.dark(),
              home: Scaffold(
                body: HugoScreenStateView(
                  status: status,
                  animateSkeleton: false,
                  onRetry: () => retried = true,
                  readyChild: const Text('Ready content'),
                ),
              ),
            ),
          );
          await tester.pumpAndSettle();

          switch (status) {
            case HugoScreenStatus.loading:
              expect(
                find.byKey(const Key('screen-state-loading')),
                findsOneWidget,
              );
              expect(find.text('Loading'), findsOneWidget);
            case HugoScreenStatus.empty:
              expect(
                find.byKey(const Key('screen-state-empty')),
                findsOneWidget,
              );
              expect(find.text('Empty'), findsOneWidget);
            case HugoScreenStatus.error:
              expect(
                find.byKey(const Key('screen-state-error')),
                findsOneWidget,
              );
              expect(find.text('Error'), findsOneWidget);
              await tester.tap(find.byKey(const Key('screen-error-retry')));
              expect(retried, isTrue);
            case HugoScreenStatus.offline:
              expect(
                find.byKey(const Key('screen-state-offline')),
                findsOneWidget,
              );
              expect(find.byKey(const Key('offline-banner')), findsOneWidget);
              expect(find.text('Ready content'), findsOneWidget);
            case HugoScreenStatus.ready:
              expect(
                find.byKey(const Key('screen-state-ready')),
                findsOneWidget,
              );
              expect(find.text('Ready content'), findsOneWidget);
          }
        }
      },
    );
  });
}
