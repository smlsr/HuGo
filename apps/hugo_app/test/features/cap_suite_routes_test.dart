// Wave 17 Squad W17-FL-06 integration route verification for S33..S38.
import 'package:flutter/widgets.dart';
import 'package:flutter_riverpod/flutter_riverpod.dart';
import 'package:flutter_test/flutter_test.dart';
import 'package:hugo_api/hugo_api.dart';
import 'package:hugo_app/app/app.dart';
import 'package:hugo_app/app/auth_state.dart';
import 'package:hugo_app/app/router.dart';
import 'package:hugo_app/app/version_footer.dart';
import 'package:hugo_app/data/api_provider.dart';
import 'package:hugo_app/platform/build_info.dart';

const UiBuildInfo _buildInfo = UiBuildInfo(
  version: '0.1.0.99.abcdef123',
  baseVersion: '0.1.0',
  build: '99',
  commit: 'abcdef1234567890abcdef1234567890abcdef12',
  shortHash: 'abcdef123',
  buildDate: '2026-12-12T22:00:00Z',
);

FleetReport _fleetReport() => FleetReport(
      status: 'ok',
      service: 'hugo-cloud-api',
      mode: 'live',
      checkedAt: '2026-12-12T22:00:00Z',
      version: _buildInfo.version,
      allUp: true,
      allVersionMatch: true,
      totalServices: 1,
      upServices: 1,
      matchedServices: 1,
      services: const <FleetServiceRow>[],
      runnerd: const <FleetServiceRow>[],
    );

void main() {
  testWidgets(
    'W17-FL-06 routes S33..S38 enforce signed-out /login redirect and mount under HugoAppShell when signed in',
    (WidgetTester tester) async {
      const routes = <String>[
        HugoRoutes.knowledge,
        HugoRoutes.portalKnowledge,
        HugoRoutes.browserBackends,
        HugoRoutes.portalBrowserBackends,
        HugoRoutes.research,
        HugoRoutes.storage,
        HugoRoutes.integrations,
        HugoRoutes.modelProfiles,
        HugoRoutes.portalModelGovernance,
      ];

      // 1. Signed-out access redirects to /login.
      for (final route in routes) {
        await tester.pumpWidget(
          ProviderScope(
            key: UniqueKey(),
            overrides: [
              buildInfoProvider.overrideWithValue(_buildInfo),
              initialRouteLocationProvider.overrideWithValue(route),
              fleetVersionFetcherProvider.overrideWithValue(
                () async => _fleetReport(),
              ),
            ],
            child: const HugoApp(),
          ),
        );
        await tester.pumpAndSettle();
        expect(find.byKey(const Key('login-page')), findsOneWidget);
        await tester.pumpWidget(const SizedBox.shrink());
      }

      // 2. Signed-in access mounts each screen through HugoAppShell.
      tester.view.physicalSize = const Size(1280, 900);
      tester.view.devicePixelRatio = 1.0;
      addTearDown(() {
        tester.view.resetPhysicalSize();
        tester.view.resetDevicePixelRatio();
      });

      final tokenStore = InMemoryAuthTokenStore(
        const AuthSessionTokens(
          accessToken: 'tok_suite',
          refreshToken: 'ref_suite',
          accountId: 'acct_acme',
        ),
      );
      addTearDown(tokenStore.dispose);

      final customRegistry = HugoScreenRegistry(
        knowledgeBuilder: (_, _) => const SizedBox(key: Key('mounted-s33')),
        browserBackendsBuilder: (_, _) =>
            const SizedBox(key: Key('mounted-s34')),
        researchBuilder: (_, _) => const SizedBox(key: Key('mounted-s35')),
        storageBuilder: (_, _) => const SizedBox(key: Key('mounted-s36')),
        integrationsBuilder: (_, _) => const SizedBox(key: Key('mounted-s37')),
        modelProfilesBuilder: (_, _) => const SizedBox(key: Key('mounted-s38')),
      );

      await tester.pumpWidget(
        ProviderScope(
          key: UniqueKey(),
          overrides: [
            buildInfoProvider.overrideWithValue(_buildInfo),
            authTokenStoreProvider.overrideWithValue(tokenStore),
            hugoScreenRegistryProvider.overrideWithValue(customRegistry),
            fleetVersionFetcherProvider.overrideWithValue(
              () async => _fleetReport(),
            ),
            shellPermissionsProvider.overrideWith(
              (ref) async => ShellPermissions.fromPayload(
                const <String, Object?>{'permissions': <String>['*:*']},
              ),
            ),
          ],
          child: const HugoApp(),
        ),
      );
      await tester.pumpAndSettle();

      final container =
          ProviderScope.containerOf(tester.element(find.byType(HugoApp)));
      final router = container.read(hugoRouterProvider);

      const expected = <String, Key>{
        HugoRoutes.knowledge: Key('mounted-s33'),
        HugoRoutes.portalKnowledge: Key('mounted-s33'),
        HugoRoutes.browserBackends: Key('mounted-s34'),
        HugoRoutes.portalBrowserBackends: Key('mounted-s34'),
        HugoRoutes.research: Key('mounted-s35'),
        HugoRoutes.storage: Key('mounted-s36'),
        HugoRoutes.integrations: Key('mounted-s37'),
        HugoRoutes.modelProfiles: Key('mounted-s38'),
        HugoRoutes.portalModelGovernance: Key('mounted-s38'),
      };

      for (final entry in expected.entries) {
        router.go(entry.key);
        await tester.pumpAndSettle();
        expect(find.byKey(entry.value), findsOneWidget);
        expect(find.byKey(const Key('ui-version')), findsOneWidget);
      }
    },
  );
}
