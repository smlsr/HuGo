// Ticket: UIF-FL-SHELL
import 'package:flutter/widgets.dart';
import 'package:flutter_riverpod/flutter_riverpod.dart';
import 'package:flutter_test/flutter_test.dart';
import 'package:hugo_api/hugo_api.dart';
import 'package:hugo_app/app/app.dart';
import 'package:hugo_app/app/auth_state.dart';
import 'package:hugo_app/app/logging.dart';
import 'package:hugo_app/app/router.dart';
import 'package:hugo_app/app/version_footer.dart';
import 'package:hugo_app/data/api_provider.dart';
import 'package:hugo_app/platform/build_info.dart';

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

ShellPermissions _fullPermissions() => ShellPermissions.fromPayload(
      const <String, Object?>{
        'permissions': <String>[
          'bot:read',
          'bot:write',
          'channel:read',
          'approval:read',
          'approval:answer',
          'routine:read',
          'skill:read',
          'plugin:read',
          'registry:read',
          'mcp_server:read',
          'computer:read',
          'device:read',
          'device:write',
          'inference:use',
          'api_key:admin',
          'audit:read',
          'self:read',
        ],
      },
    );

void main() {
  group('Router auth redirect guard and SCREENS.md routes', () {
    testWidgets(
      'UIF-FL-SHELL AC1 signed-out user opening any route redirects to /login',
      (WidgetTester tester) async {
        const protectedRoutes = <String>[
          HugoRoutes.roster,
          HugoRoutes.newBot,
          '/bots/bot_atlas/c/conv_1',
          '/bots/bot_atlas/panel',
          '/bots/bot_atlas/teach',
          '/bots/bot_atlas/memory',
          '/computers/comp_1/live',
          '/computers/comp_1/tools',
          HugoRoutes.approvals,
          HugoRoutes.routines,
          HugoRoutes.skills,
          HugoRoutes.plugins,
          HugoRoutes.mcp,
          HugoRoutes.companions,
          HugoRoutes.devices,
          HugoRoutes.models,
          '/channels/ch_ops',
          HugoRoutes.audit,
          HugoRoutes.settings,
          HugoRoutes.link,
          '/portal/billing',
        ];

        for (final route in protectedRoutes) {
          final logger = MemoryHugoShellLogger();
          await tester.pumpWidget(
            ProviderScope(
              overrides: [
                buildInfoProvider.overrideWithValue(_testBuildInfo),
                initialRouteLocationProvider.overrideWithValue(route),
                fleetVersionFetcherProvider.overrideWithValue(
                  () async => _matchingFleetReport(),
                ),
                hugoShellLoggerProvider.overrideWithValue(logger),
              ],
              child: const HugoApp(),
            ),
          );
          await tester.pumpAndSettle();

          expect(
            find.byKey(const Key('login-page')),
            findsOneWidget,
            reason: 'Signed-out user opening $route must redirect to /login',
          );
          expect(find.byKey(const Key('login-sso')), findsOneWidget);
          expect(find.byKey(const Key('ui-version')), findsOneWidget);
          expect(
            tester.widget<Text>(find.byKey(const Key('ui-version'))).data,
            equals('v${_testBuildInfo.version}'),
          );
          expect(
            logger.records.any(
              (r) =>
                  r.event == HugoShellLogRecord.eventName &&
                  r.outcome == 'route_guard_redirect_login' &&
                  r.version == _testBuildInfo.version,
            ),
            isTrue,
            reason: 'Redirect from $route should emit uif.uif_fl_shell event',
          );

          // Unmount cleanly before the next route case.
          await tester.pumpWidget(const SizedBox.shrink());
        }

        // Open-redirect guard on return_to query parameter.
        expect(sanitizeReturnTo('/approvals'), equals('/approvals'));
        expect(
          sanitizeReturnTo('/bots/bot_1/c/conv_1?tab=files#card'),
          equals('/bots/bot_1/c/conv_1?tab=files#card'),
        );
        expect(sanitizeReturnTo('https://evil.example/phish'), isNull);
        expect(sanitizeReturnTo('//evil.example/phish'), isNull);
        expect(sanitizeReturnTo('/login'), isNull);
        expect(sanitizeReturnTo(''), isNull);
      },
    );

    testWidgets(
      '/health remains public when signed out and opens from ui-version footer',
      (WidgetTester tester) async {
        await tester.pumpWidget(
          ProviderScope(
            overrides: [
              buildInfoProvider.overrideWithValue(_testBuildInfo),
              initialRouteLocationProvider.overrideWithValue(HugoRoutes.roster),
              fleetVersionFetcherProvider.overrideWithValue(
                () async => _matchingFleetReport(),
              ),
            ],
            child: const HugoApp(),
          ),
        );
        await tester.pumpAndSettle();

        expect(find.byKey(const Key('login-page')), findsOneWidget);
        await tester.tap(find.byKey(const Key('ui-version')));
        await tester.pumpAndSettle();

        expect(find.byKey(const Key('system-health-page')), findsOneWidget);
        expect(find.byKey(const Key('system-health-refresh')), findsOneWidget);
        expect(find.byKey(const Key('ui-version')), findsOneWidget);
      },
    );

    testWidgets(
      'signed-in user can open every SCREENS.md Flutter route and session expiry returns to /login',
      (WidgetTester tester) async {
        tester.view.physicalSize = const Size(1280, 900);
        tester.view.devicePixelRatio = 1.0;
        addTearDown(() {
          tester.view.resetPhysicalSize();
          tester.view.resetDevicePixelRatio();
        });

        final tokenStore = InMemoryAuthTokenStore();
        addTearDown(tokenStore.dispose);

        await tester.pumpWidget(
          ProviderScope(
            overrides: [
              buildInfoProvider.overrideWithValue(_testBuildInfo),
              authTokenStoreProvider.overrideWithValue(tokenStore),
              fleetVersionFetcherProvider.overrideWithValue(
                () async => _matchingFleetReport(),
              ),
              shellPermissionsProvider.overrideWith(
                (ref) async => _fullPermissions(),
              ),
            ],
            child: const HugoApp(),
          ),
        );
        await tester.pumpAndSettle();

        // Starts signed out at /login.
        expect(find.byKey(const Key('login-page')), findsOneWidget);

        // Writing valid session tokens transitions authStateProvider to signedIn.
        await tokenStore.write(
          const AuthSessionTokens(
            accessToken: 'tok_live_session',
            refreshToken: 'ref_live_session',
            accountId: 'acct_acme',
          ),
        );
        await tester.pumpAndSettle();

        expect(find.byKey(const Key('roster-page')), findsOneWidget);

        final element = tester.element(find.byType(HugoApp));
        final container = ProviderScope.containerOf(element);
        final router = container.read(hugoRouterProvider);

        final routeExpectations = <String, Key>{
          HugoRoutes.roster: const Key('roster-page'),
          HugoRoutes.newBot: const Key('new-bot-page'),
          HugoRoutes.chatPath('bot_atlas', 'conv_1', fragment: 'card'):
              const Key('chat-page'),
          HugoRoutes.botPanelPath('bot_atlas'): const Key('bot-panel-page'),
          HugoRoutes.liveComputerPath('comp_1'):
              const Key('live-computer-page'),
          HugoRoutes.computerToolsPath('comp_1'):
              const Key('computer-tools-page'),
          HugoRoutes.teachPath('bot_atlas'): const Key('teach-page'),
          HugoRoutes.approvals: const Key('approvals-page'),
          HugoRoutes.routines: const Key('routines-page'),
          HugoRoutes.skills: const Key('skills-page'),
          HugoRoutes.plugins: const Key('plugins-page'),
          HugoRoutes.mcp: const Key('mcp-page'),
          HugoRoutes.companions: const Key('companions-page'),
          HugoRoutes.devices: const Key('devices-page'),
          HugoRoutes.models: const Key('models-page'),
          HugoRoutes.botMemoryPath('bot_atlas'): const Key('bot-memory-page'),
          HugoRoutes.channelPath('ch_ops'): const Key('channel-page'),
          HugoRoutes.audit: const Key('audit-page'),
          HugoRoutes.health: const Key('system-health-page'),
          HugoRoutes.settings: const Key('settings-page'),
          HugoRoutes.link: const Key('link-device-page'),
        };

        for (final entry in routeExpectations.entries) {
          router.go(entry.key);
          await tester.pumpAndSettle();
          expect(
            find.byKey(entry.value),
            findsOneWidget,
            reason: 'Expected route ${entry.key} to mount ${entry.value}',
          );
          expect(
            find.byKey(const Key('ui-version')),
            findsOneWidget,
            reason: 'Expected ui-version footer on ${entry.key}',
          );
        }

        // Session expiry signal forces immediate redirect back to /login.
        container.read(sessionExpiredCounterProvider.notifier).notifyExpired();
        await tester.pumpAndSettle();
        expect(find.byKey(const Key('login-page')), findsOneWidget);
      },
    );
  });
}
