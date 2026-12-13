// Ticket: FL-COMPANIONS
import 'dart:io';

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
import 'package:integration_test/integration_test.dart';
import 'package:material_ui/material_ui.dart';

const UiBuildInfo _buildInfo = UiBuildInfo(
  version: '0.1.0.80.123456789',
  baseVersion: '0.1.0',
  build: '80',
  commit: '1234567890abcdef1234567890abcdef12345678',
  shortHash: '123456789',
  buildDate: '2026-12-12T12:00:00Z',
);

bool get _isLiveStack =>
    const bool.fromEnvironment('INTEGRATION_LIVE') ||
    Platform.environment['INTEGRATION_LIVE'] == '1';

class _LiveEndpointController extends HugoEndpointController {
  _LiveEndpointController(this._baseUri);
  final Uri _baseUri;

  @override
  HugoEndpoint build() => HugoEndpoint.cloud(_baseUri);
}

class _FakeIntegrationCompanionsDataSource implements CompanionsDataSource {
  final List<Computer> _items = <Computer>[
    Computer(
      id: 'comp_int_1',
      name: 'Atlas Companion',
      provider: 'fly',
      size: 'standard',
      region: 'us-east-1',
      role: 'primary',
      state: 'stopped',
      alwaysOn: false,
      createdAt: DateTime.utc(2026, 12, 12),
    ),
  ];

  int _createdCount = 0;

  @override
  Future<List<Computer>> listComputers() async =>
      List<Computer>.unmodifiable(_items);

  @override
  Future<Entitlements?> getEntitlements() async {
    final limits = EntitlementLimits(
      maxBots: 10,
      maxCompanions: 2,
      maxAlwaysOn: 1,
      allowedSizes: const <EntitlementLimitsAllowedSizesEnum>[
        EntitlementLimitsAllowedSizesEnum.small,
        EntitlementLimitsAllowedSizesEnum.standard,
      ],
      allowedProviders: const <EntitlementLimitsAllowedProvidersEnum>[
        EntitlementLimitsAllowedProvidersEnum.docker,
        EntitlementLimitsAllowedProvidersEnum.fly,
      ],
      computerHoursPerMo: 100,
      maxRoutinesPerBot: 20,
      inferenceCreditUsd: 50,
    );
    return Entitlements(
      accountId: 'acct_acme',
      planId: 'pro',
      planName: 'Pro',
      limits: limits,
      planDefaults: limits,
      usage: EntitlementUsage(
        bots: 1,
        companions: _items.length,
        managedCompanions: _items.length,
        ownProviderCompanions: 0,
        localDockerComputers: 0,
        alwaysOn: 0,
        computerHoursUsed: 4,
        routinesMaxPerBot: 2,
        inferenceCreditUsedUsd: 5,
      ),
      overrides: const <EntitlementOverrideEntry>[],
      memberAllocations: const <MemberAllocation>[],
    );
  }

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
    _createdCount++;
    final created = Computer(
      id: 'comp_int_created_$_createdCount',
      name: name,
      provider: provider,
      size: size,
      region: region,
      role: 'primary',
      state: 'running',
      alwaysOn: alwaysOn,
      createdAt: DateTime.utc(2026, 12, 12),
    );
    _items.insert(0, created);
    return created;
  }

  @override
  Future<Computer> wakeComputer(
    String computerId, {
    String? idempotencyKey,
  }) async {
    final i = _items.indexWhere((c) => c.id == computerId);
    _items[i] = _items[i].copyWith(state: 'running');
    return _items[i];
  }

  @override
  Future<Computer> sleepComputer(
    String computerId, {
    String? idempotencyKey,
  }) async {
    final i = _items.indexWhere((c) => c.id == computerId);
    _items[i] = _items[i].copyWith(state: 'stopped');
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
  Future<void> deleteComputer(
    String computerId, {
    String? idempotencyKey,
  }) async {
    _items.removeWhere((c) => c.id == computerId);
  }
}

void main() {
  IntegrationTestWidgetsFlutterBinding.ensureInitialized();

  testWidgets(
    'FL-COMPANIONS integration: signed-in owner navigates to /companions and exercises wake, sleep, create, limit, and destroy inside HugoAppShell',
    (WidgetTester tester) async {
      tester.view.physicalSize = const Size(1280, 900);
      tester.view.devicePixelRatio = 1.0;
      addTearDown(() {
        tester.view.resetPhysicalSize();
        tester.view.resetDevicePixelRatio();
      });

      final baseUrl = Platform.environment['HUGO_BASE_URL'] ??
          const String.fromEnvironment(
            'HUGO_BASE_URL',
            defaultValue: 'https://hugo.localtest.me',
          );
      final tokenStore = InMemoryAuthTokenStore(
        AuthSessionTokens(
          accessToken: Platform.environment['HUGO_ACCESS_TOKEN'] ?? 'tok_owner',
          accountId: Platform.environment['HUGO_ACCOUNT_ID'] ?? 'acct_acme',
        ),
      );
      addTearDown(tokenStore.dispose);

      await tester.pumpWidget(
        ProviderScope(
          overrides: [
            buildInfoProvider.overrideWithValue(_buildInfo),
            authTokenStoreProvider.overrideWithValue(tokenStore),
            initialRouteLocationProvider.overrideWithValue(HugoRoutes.companions),
            if (_isLiveStack)
              hugoEndpointProvider.overrideWith(
                () => _LiveEndpointController(Uri.parse(baseUrl)),
              )
            else ...[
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
          ],
          child: const HugoApp(),
        ),
      );
      await tester.pumpAndSettle();

      expect(find.byKey(const Key('companions-page')), findsOneWidget);
      expect(find.byKey(const Key('ui-version')), findsOneWidget);

      if (!_isLiveStack) {
        expect(find.text('Atlas Companion'), findsWidgets);

        await tester.tap(find.byKey(const Key('companion-wake')));
        await tester.pumpAndSettle();
        expect(find.text('Running'), findsWidgets);

        await tester.tap(find.byKey(const Key('companion-sleep')));
        await tester.pumpAndSettle();
        expect(find.text('Stopped'), findsWidgets);

        await tester.tap(find.byKey(const Key('companion-new')));
        await tester.pumpAndSettle();
        await tester.enterText(
          find.byKey(const Key('companion-name-input')),
          'Integration Sandbox',
        );
        await tester.tap(find.byKey(const Key('companion-create')));
        await tester.pumpAndSettle();
        expect(find.text('Integration Sandbox'), findsWidgets);
        expect(find.byKey(const Key('companion-limit')), findsOneWidget);

        await tester.tap(find.byKey(const Key('companion-destroy')));
        await tester.pumpAndSettle();
        await tester.tap(find.byKey(const Key('companion-destroy-confirm')));
        await tester.pumpAndSettle();
        expect(find.text('Integration Sandbox'), findsNothing);
      }
    },
  );
}
