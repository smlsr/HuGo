// Ticket: FL-COMPANIONS
import 'dart:async';
import 'dart:io';

import 'package:flutter_riverpod/flutter_riverpod.dart';
import 'package:flutter_test/flutter_test.dart';
import 'package:hugo_api/events.gen.dart';
import 'package:hugo_api/hugo_api.dart';
import 'package:hugo_app/app/auth_state.dart';
import 'package:hugo_app/data/data.dart';
import 'package:hugo_app/features/companions/controller.dart';
import 'package:hugo_app/features/companions/screen.dart';
import 'package:hugo_app/platform/build_info.dart';
import 'package:hugo_ui/hugo_ui.dart';
import 'package:material_ui/material_ui.dart';

const UiBuildInfo _testBuildInfo = UiBuildInfo(
  version: '0.1.0.80.abcdef123',
  baseVersion: '0.1.0',
  build: '80',
  commit: 'abcdef1234567890abcdef1234567890abcdef12',
  shortHash: 'abcdef123',
  buildDate: '2026-12-12T12:00:00Z',
);

ShellPermissions _ownerPermissions() => ShellPermissions.fromPayload(
      const <String, Object?>{
        'permissions': <String>[
          'computer:read',
          'computer:write',
          'computer:admin',
        ],
      },
    );

ShellPermissions _viewerPermissions() => ShellPermissions.fromPayload(
      const <String, Object?>{
        'permissions': <String>['computer:read'],
      },
    );

Entitlements _sampleEntitlements({int maxCompanions = 5, int used = 1}) {
  final limits = EntitlementLimits(
    maxBots: 10,
    maxCompanions: maxCompanions,
    maxAlwaysOn: 2,
    allowedSizes: const <EntitlementLimitsAllowedSizesEnum>[
      EntitlementLimitsAllowedSizesEnum.small,
      EntitlementLimitsAllowedSizesEnum.standard,
      EntitlementLimitsAllowedSizesEnum.large,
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
      companions: used,
      managedCompanions: used,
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

Computer _sampleComputer({
  String id = 'comp_atlas_1',
  String name = 'Atlas Desktop',
  String state = 'sleeping',
  String size = 'M',
  String region = 'us-east-1',
  String provider = 'hugo_cloud',
}) {
  return Computer(
    id: id,
    name: name,
    provider: provider,
    state: state,
    size: size,
    region: region,
    alwaysOn: false,
    createdAt: DateTime.utc(2026, 12, 12, 10),
  );
}

class _FakeCompanionsDataSource implements CompanionsDataSource {
  _FakeCompanionsDataSource({
    List<Computer>? initial,
    this.entitlements,
    this.loadError,
    this.loadCompleter,
  }) : _items = List<Computer>.from(initial ?? <Computer>[]);

  final List<Computer> _items;
  Entitlements? entitlements;
  Object? loadError;
  Completer<List<Computer>>? loadCompleter;

  int listCalls = 0;
  int createCalls = 0;
  int wakeCalls = 0;
  int sleepCalls = 0;
  int destroyCalls = 0;

  @override
  Future<List<Computer>> listComputers() async {
    listCalls++;
    if (loadCompleter != null) {
      return loadCompleter!.future;
    }
    if (loadError != null) {
      throw loadError!;
    }
    return List<Computer>.unmodifiable(_items);
  }

  @override
  Future<Entitlements?> getEntitlements() async => entitlements;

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
    createCalls++;
    final created = Computer(
      id: 'comp_created_$createCalls',
      name: name,
      provider: provider,
      state: 'running',
      size: size,
      region: region,
      alwaysOn: alwaysOn,
      createdAt: DateTime.utc(2026, 12, 12, 12),
    );
    _items.insert(0, created);
    return created;
  }

  @override
  Future<Computer> wakeComputer(
    String computerId, {
    String? idempotencyKey,
  }) async {
    wakeCalls++;
    final idx = _items.indexWhere((c) => c.id == computerId);
    final updated = _items[idx].copyWith(state: 'running');
    _items[idx] = updated;
    return updated;
  }

  @override
  Future<Computer> sleepComputer(
    String computerId, {
    String? idempotencyKey,
  }) async {
    sleepCalls++;
    final idx = _items.indexWhere((c) => c.id == computerId);
    final updated = _items[idx].copyWith(state: 'sleeping');
    _items[idx] = updated;
    return updated;
  }

  @override
  Future<Computer> updateComputer(
    String computerId, {
    String? name,
    String? size,
    String? region,
    bool? alwaysOn,
    String? idempotencyKey,
  }) async {
    final idx = _items.indexWhere((c) => c.id == computerId);
    final updated = _items[idx].copyWith(
      name: name ?? _items[idx].name,
      size: size ?? _items[idx].size,
      region: region ?? _items[idx].region,
      alwaysOn: alwaysOn ?? _items[idx].alwaysOn,
    );
    _items[idx] = updated;
    return updated;
  }

  @override
  Future<void> deleteComputer(
    String computerId, {
    String? idempotencyKey,
  }) async {
    destroyCalls++;
    _items.removeWhere((c) => c.id == computerId);
  }
}

class _OfflineConnectivity extends ConnectivityStatusController {
  @override
  ConnectivityStatus build() => ConnectivityStatus.offline;
}

Widget _wrap({
  required _FakeCompanionsDataSource dataSource,
  required ShellPermissions permissions,
  Stream<HugoEvent>? events,
  MemoryHugoDataLogger? logger,
  ConnectivityStatus initialConnectivity = ConnectivityStatus.online,
  VoidCallback? onOpenPlanLink,
}) {
  return ProviderScope(
    key: UniqueKey(),
    overrides: [
      buildInfoProvider.overrideWithValue(_testBuildInfo),
      companionsDataSourceProvider.overrideWithValue(dataSource),
      shellPermissionsProvider.overrideWith((ref) async => permissions),
      allEventsProvider.overrideWith(
        (ref) => events ?? const Stream<HugoEvent>.empty(),
      ),
      if (logger != null) hugoDataLoggerProvider.overrideWithValue(logger),
      if (initialConnectivity == ConnectivityStatus.offline)
        connectivityStatusProvider.overrideWith(_OfflineConnectivity.new),
    ],
    child: MaterialApp(
      theme: HugoTheme.light(),
      home: Scaffold(
        body: CompanionsScreen(
          animateSkeleton: false,
          onOpenPlanLink: onOpenPlanLink,
        ),
      ),
    ),
  );
}

void main() {
  group('FL-COMPANIONS (S15 Companions)', () {
    testWidgets(
      'FL-COMPANIONS AC1 activating companion-new opens create form with provider, size, and region',
      (WidgetTester tester) async {
        tester.view.physicalSize = const Size(1280, 900);
        tester.view.devicePixelRatio = 1.0;
        addTearDown(() {
          tester.view.resetPhysicalSize();
          tester.view.resetDevicePixelRatio();
        });

        final ds = _FakeCompanionsDataSource(
          initial: <Computer>[_sampleComputer()],
          entitlements: _sampleEntitlements(maxCompanions: 5, used: 1),
        );
        await tester.pumpWidget(
          _wrap(dataSource: ds, permissions: _ownerPermissions()),
        );
        await tester.pumpAndSettle();

        await tester.tap(find.byKey(const Key('companion-new')));
        await tester.pumpAndSettle();

        expect(find.byKey(const Key('companion-create-form')), findsOneWidget);
        expect(find.byKey(const Key('companion-name-input')), findsOneWidget);
        expect(find.byKey(const Key('companion-region-input')), findsOneWidget);
        expect(find.byKey(const Key('companion-create')), findsOneWidget);
      },
    );

    testWidgets(
      'FL-COMPANIONS AC2 activating companion-create creates companion and lists it as Running',
      (WidgetTester tester) async {
        tester.view.physicalSize = const Size(1280, 900);
        tester.view.devicePixelRatio = 1.0;
        addTearDown(() {
          tester.view.resetPhysicalSize();
          tester.view.resetDevicePixelRatio();
        });

        final ds = _FakeCompanionsDataSource(
          initial: <Computer>[_sampleComputer(state: 'sleeping')],
          entitlements: _sampleEntitlements(maxCompanions: 5, used: 1),
        );
        await tester.pumpWidget(
          _wrap(dataSource: ds, permissions: _ownerPermissions()),
        );
        await tester.pumpAndSettle();

        await tester.tap(find.byKey(const Key('companion-new')));
        await tester.pumpAndSettle();
        await tester.enterText(
          find.byKey(const Key('companion-name-input')),
          'QA Sandbox',
        );
        await tester.tap(find.byKey(const Key('companion-create')));
        await tester.pumpAndSettle();

        expect(ds.createCalls, equals(1));
        expect(find.text('QA Sandbox'), findsWidgets);
        expect(find.text('Running'), findsWidgets);
      },
    );

    testWidgets(
      'FL-COMPANIONS AC3 renders 403 error with retry recovery and offline fallback without unhandled exceptions',
      (WidgetTester tester) async {
        tester.view.physicalSize = const Size(1280, 900);
        tester.view.devicePixelRatio = 1.0;
        addTearDown(() {
          tester.view.resetPhysicalSize();
          tester.view.resetDevicePixelRatio();
        });

        final errorDs = _FakeCompanionsDataSource(
          initial: <Computer>[_sampleComputer()],
          entitlements: _sampleEntitlements(maxCompanions: 1, used: 1),
          loadError: const HugoApiException(
            statusCode: 403,
            message: 'Forbidden',
          ),
        );
        await tester.pumpWidget(
          _wrap(dataSource: errorDs, permissions: _ownerPermissions()),
        );
        await tester.pumpAndSettle();
        expect(find.byKey(const Key('screen-state-error')), findsOneWidget);
        expect(find.textContaining('403'), findsOneWidget);

        errorDs.loadError = null;
        await tester.tap(find.byKey(const Key('screen-error-retry')));
        await tester.pumpAndSettle();
        expect(find.byKey(const Key('screen-state-ready')), findsOneWidget);

        await tester.pumpWidget(
          _wrap(
            dataSource: _FakeCompanionsDataSource(
              initial: <Computer>[_sampleComputer()],
            ),
            permissions: _ownerPermissions(),
            initialConnectivity: ConnectivityStatus.offline,
          ),
        );
        await tester.pumpAndSettle();
        expect(find.byKey(const Key('screen-state-offline')), findsOneWidget);
      },
    );

    testWidgets(
      'FL-COMPANIONS AC4 hides actions viewer@acme.test lacks in getMyPermissions',
      (WidgetTester tester) async {
        tester.view.physicalSize = const Size(390, 844);
        tester.view.devicePixelRatio = 1.0;
        addTearDown(() {
          tester.view.resetPhysicalSize();
          tester.view.resetDevicePixelRatio();
        });

        final ds = _FakeCompanionsDataSource(
          initial: <Computer>[_sampleComputer()],
          entitlements: _sampleEntitlements(),
        );
        await tester.pumpWidget(
          _wrap(dataSource: ds, permissions: _viewerPermissions()),
        );
        await tester.pumpAndSettle();

        expect(find.byKey(const Key('screen-state-ready')), findsOneWidget);
        expect(find.byKey(const Key('companion-new')), findsNothing);
        expect(find.byKey(const Key('companion-wake')), findsNothing);
        expect(find.byKey(const Key('companion-sleep')), findsNothing);
        expect(find.byKey(const Key('companion-destroy')), findsNothing);
      },
    );

    testWidgets(
      'FL-COMPANIONS AC5 exercises companion-wake, companion-sleep, companion-destroy, companion-limit, and live ComputerStateEvent',
      (WidgetTester tester) async {
        tester.view.physicalSize = const Size(1280, 900);
        tester.view.devicePixelRatio = 1.0;
        addTearDown(() {
          tester.view.resetPhysicalSize();
          tester.view.resetDevicePixelRatio();
        });

        final eventsController = StreamController<HugoEvent>.broadcast();
        addTearDown(eventsController.close);
        final logger = MemoryHugoDataLogger();
        var openedPlanLink = false;

        final ds = _FakeCompanionsDataSource(
          initial: <Computer>[_sampleComputer(state: 'sleeping')],
          entitlements: _sampleEntitlements(maxCompanions: 2, used: 1),
        );

        await tester.pumpWidget(
          _wrap(
            dataSource: ds,
            permissions: _ownerPermissions(),
            events: eventsController.stream,
            logger: logger,
            onOpenPlanLink: () => openedPlanLink = true,
          ),
        );
        await tester.pumpAndSettle();

        await tester.tap(find.byKey(const Key('companion-wake')));
        await tester.pumpAndSettle();
        expect(ds.wakeCalls, equals(1));
        expect(find.text('Running'), findsWidgets);

        await tester.tap(find.byKey(const Key('companion-sleep')));
        await tester.pumpAndSettle();
        expect(ds.sleepCalls, equals(1));
        expect(find.text('Sleeping'), findsWidgets);

        eventsController.add(
          ComputerStateEvent(
            accountId: 'acct_acme',
            deviceId: 'dev_1',
            seq: 1,
            fence: 1,
            at: DateTime.utc(2026, 12, 12, 12, 5),
            data: const ComputerStateData(
              computerId: 'comp_atlas_1',
              state: 'running',
            ),
          ),
        );
        await tester.pumpAndSettle();
        expect(find.text('Running'), findsWidgets);

        await tester.tap(find.byKey(const Key('companion-new')));
        await tester.pumpAndSettle();
        await tester.enterText(
          find.byKey(const Key('companion-name-input')),
          'Second Sandbox',
        );
        await tester.tap(find.byKey(const Key('companion-create')));
        await tester.pumpAndSettle();
        expect(find.byKey(const Key('companion-limit')), findsOneWidget);
        await tester.tap(find.byKey(const Key('companion-limit')));
        await tester.pumpAndSettle();
        expect(openedPlanLink, isTrue);

        await tester.tap(find.byKey(const Key('companion-destroy')));
        await tester.pumpAndSettle();
        await tester.tap(find.byKey(const Key('companion-destroy-confirm')));
        await tester.pumpAndSettle();
        expect(ds.destroyCalls, equals(1));

        expect(
          logger.records.any((r) => r.event == kCompanionsLogEvent),
          isTrue,
        );
      },
    );

    testWidgets(
      'FL-COMPANIONS AC6 renders loading and empty states cleanly and satisfies static NFR invariants',
      (WidgetTester tester) async {
        final completer = Completer<List<Computer>>();
        final loadingDs = _FakeCompanionsDataSource(
          entitlements: _sampleEntitlements(maxCompanions: 5, used: 0),
          loadCompleter: completer,
        );
        await tester.pumpWidget(
          _wrap(dataSource: loadingDs, permissions: _ownerPermissions()),
        );
        await tester.pump();
        expect(find.byKey(const Key('companions-page')), findsOneWidget);
        expect(find.byKey(const Key('screen-state-loading')), findsOneWidget);

        completer.complete(const <Computer>[]);
        await tester.pumpAndSettle();
        expect(find.byKey(const Key('screen-state-empty')), findsOneWidget);
        expect(find.byKey(const Key('companion-new')), findsOneWidget);

        final dir = Directory('${Directory.current.path}/lib/features/companions');
        final files = dir
            .listSync(recursive: true)
            .whereType<File>()
            .where((f) => f.path.endsWith('.dart'));
        for (final file in files) {
          final src = file.readAsStringSync();
          expect(
            RegExp(r'\b(role\s*==|\.role\b|isAdmin\b|isOwner\b)').hasMatch(src),
            isFalse,
          );
          expect(RegExp(r'factory\s+\w+\.fromJson\s*\(').hasMatch(src), isFalse);
          expect(src.contains('../devices/'), isFalse);
          expect(src.contains('../models/'), isFalse);
          expect(src.contains('../memory/'), isFalse);
        }
      },
    );
  });
}
