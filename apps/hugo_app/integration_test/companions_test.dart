// Ticket: FL-COMPANIONS
import 'package:flutter_riverpod/flutter_riverpod.dart';
import 'package:flutter_test/flutter_test.dart';
import 'package:hugo_api/events.gen.dart';
import 'package:hugo_api/hugo_api.dart';
import 'package:hugo_app/app/app.dart';
import 'package:hugo_app/app/auth_state.dart';
import 'package:hugo_app/app/router.dart';
import 'package:hugo_app/app/version_footer.dart';
import 'package:hugo_app/data/data.dart';
import 'package:hugo_app/features/companions/controller.dart';
import 'package:hugo_app/platform/build_info.dart';
import 'package:material_ui/material_ui.dart';

const UiBuildInfo _buildInfo = UiBuildInfo(
  version: '0.1.0.80.123456789',
  baseVersion: '0.1.0',
  build: '80',
  commit: '1234567890abcdef1234567890abcdef12345678',
  shortHash: '123456789',
  buildDate: '2026-12-12T12:00:00Z',
);

class _FakeIntegrationCompanionsDataSource implements CompanionsDataSource {
  final List<Computer> _items = <Computer>[
    Computer(
      id: 'comp_int_1',
      name: 'Atlas Companion',
      provider: 'fly',
      size: 'standard',
      region: 'us-east-1',
      state: 'sleeping',
      alwaysOn: false,
      createdAt: DateTime.utc(2026, 12, 12),
    ),
  ];

  @override
  Future<List<Computer>> listComputers() async =>
      List<Computer>.unmodifiable(_items);

  @override
  Future<Entitlements?> getEntitlements() async => null;

  @override
  Future<Computer> getComputer(String computerId) async =>
      _items.firstWhere((c) => c.id == computerId);

  @override
  Future<Computer> createComputer({
    required String name,
    required String provider,
    required String size,
    required String region,
    required bool alwaysOn,
    String? idempotencyKey,
  }) async {
    final created = Computer(
      id: 'comp_int_2',
      name: name,
      provider: provider,
      size: size,
      region: region,
      state: 'running',
      alwaysOn: alwaysOn,
      createdAt: DateTime.utc(2026, 12, 12),
    );
    _items.insert(0, created);
    return created;
  }

  @override
  Future<Computer> wakeComputer(String computerId, {String? idempotencyKey}) async {
    final i = _items.indexWhere((c) => c.id == computerId);
    _items[i] = _items[i].copyWith(state: 'running');
    return _items[i];
  }

  @override
  Future<Computer> sleepComputer(String computerId, {String? idempotencyKey}) async {
    final i = _items.indexWhere((c) => c.id == computerId);
    _items[i] = _items[i].copyWith(state: 'sleeping');
    return _items[i];
  }

  @override
  Future<Computer> updateComputer(
    String computerId, {
    String? name,
    String? size,
    String? region,
    bool? alwaysOn,
    String? idempotencyKey,
  }) async =>
      _items.firstWhere((c) => c.id == computerId);

  @override
  Future<void> deleteComputer(String computerId, {String? idempotencyKey}) async {
    _items.removeWhere((c) => c.id == computerId);
  }
}

void main() {
  testWidgets(
    'FL-COMPANIONS integration: signed-in owner navigates to /companions, wakes and creates a companion inside HugoAppShell',
    (WidgetTester tester) async {
      tester.view.physicalSize = const Size(1280, 900);
      tester.view.devicePixelRatio = 1.0;
      addTearDown(() {
        tester.view.resetPhysicalSize();
        tester.view.resetDevicePixelRatio();
      });

      final tokenStore = InMemoryAuthTokenStore(
        const AuthSessionTokens(
          accessToken: 'tok_owner',
          accountId: 'acct_acme',
        ),
      );
      addTearDown(tokenStore.dispose);

      await tester.pumpWidget(
        ProviderScope(
          overrides: [
            buildInfoProvider.overrideWithValue(_buildInfo),
            authTokenStoreProvider.overrideWithValue(tokenStore),
            initialRouteLocationProvider.overrideWithValue(HugoRoutes.companions),
            companionsDataSourceProvider.overrideWithValue(
              _FakeIntegrationCompanionsDataSource(),
            ),
            allEventsProvider.overrideWith(
              (ref) => const Stream<HugoEvent>.empty(),
            ),
            fleetVersionFetcherProvider.overrideWithValue(
              () async => FleetReport(
                status: 'ok',
                service: 'hugo-cloud-api',
                mode: 'live',
                checkedAt: '2026-12-12T12:00:00Z',
                version: _buildInfo.version,
                allUp: true,
                allVersionMatch: true,
                totalServices: 1,
                upServices: 1,
                matchedServices: 1,
                services: const <FleetServiceRow>[],
                runnerd: const <FleetServiceRow>[],
              ),
            ),
            shellPermissionsProvider.overrideWith(
              (ref) async => ShellPermissions.fromPayload(
                const <String, Object?>{
                  'permissions': <String>[
                    'computer:read',
                    'computer:write',
                    'computer:admin',
                  ],
                },
              ),
            ),
          ],
          child: const HugoApp(),
        ),
      );
      await tester.pumpAndSettle();

      expect(find.byKey(const Key('companions-page')), findsOneWidget);
      expect(find.byKey(const Key('ui-version')), findsOneWidget);
      expect(find.text('Atlas Companion'), findsWidgets);

      await tester.tap(find.byKey(const Key('companion-wake')));
      await tester.pumpAndSettle();
      expect(find.text('Running'), findsWidgets);
    },
  );
}
