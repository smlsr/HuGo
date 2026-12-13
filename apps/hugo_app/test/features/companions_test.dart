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

ShellPermissions _memberPermissions() => ShellPermissions.fromPayload(
      const <String, Object?>{
        'permissions': <String>[
          'computer:read',
          'computer:write',
        ],
      },
    );

ShellPermissions _viewerPermissions() => ShellPermissions.fromPayload(
      const <String, Object?>{
        'permissions': <String>['computer:read'],
      },
    );

Entitlements _sampleEntitlements({
  int maxCompanions = 5,
  int used = 1,
  List<EntitlementLimitsAllowedProvidersEnum>? allowedProviders,
  List<EntitlementLimitsAllowedSizesEnum>? allowedSizes,
}) {
  final limits = EntitlementLimits(
    maxBots: 10,
    maxCompanions: maxCompanions,
    maxAlwaysOn: 2,
    allowedSizes: allowedSizes ??
        const <EntitlementLimitsAllowedSizesEnum>[
          EntitlementLimitsAllowedSizesEnum.small,
          EntitlementLimitsAllowedSizesEnum.standard,
          EntitlementLimitsAllowedSizesEnum.large,
        ],
    allowedProviders: allowedProviders ??
        const <EntitlementLimitsAllowedProvidersEnum>[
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
  String state = 'stopped',
  String size = 'standard',
  String region = 'us-east-1',
  String provider = 'fly',
  String role = 'primary',
}) {
  return Computer(
    id: id,
    name: name,
    provider: provider,
    state: state,
    size: size,
    region: region,
    role: role,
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
    this.createCompleter,
  }) : _items = List<Computer>.from(initial ?? <Computer>[]);

  final List<Computer> _items;
  Entitlements? entitlements;
  Object? loadError;
  Object? createError;
  Object? updateError;
  Completer<List<Computer>>? loadCompleter;
  Completer<Computer>? createCompleter;

  int listCalls = 0;
  int createCalls = 0;
  int wakeCalls = 0;
  int sleepCalls = 0;
  int destroyCalls = 0;
  String? lastCreatedProvider;
  String? lastCreatedSize;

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
    lastCreatedProvider = provider;
    lastCreatedSize = size;
    if (createCompleter != null) {
      final created = await createCompleter!.future;
      _items.insert(0, created);
      return created;
    }
    if (createError != null) throw createError!;
    final created = Computer(
      id: 'comp_created_$createCalls',
      name: name,
      provider: provider,
      state: 'running',
      size: size,
      region: region,
      role: 'primary',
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
    final updated = _items[idx].copyWith(state: 'stopped');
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
    if (updateError != null) throw updateError!;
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

Directory _locateAppDir() {
  final current = Directory.current;
  if (File('${current.path}/pubspec.yaml').existsSync() &&
      Directory('${current.path}/lib/features').existsSync()) {
    return current;
  }
  final nested = Directory('${current.path}/apps/hugo_app');
  if (nested.existsSync() &&
      Directory('${nested.path}/lib/features').existsSync()) {
    return nested;
  }
  throw StateError('Could not locate apps/hugo_app from ${current.path}');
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
      'FL-COMPANIONS AC1 activating companion-new opens create form with allowed provider, size, and region controls',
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
        expect(find.byKey(const Key('companion-provider-docker')), findsOneWidget);
        expect(find.byKey(const Key('companion-provider-fly')), findsOneWidget);
        expect(find.byKey(const Key('companion-size-small')), findsOneWidget);
        expect(find.byKey(const Key('companion-size-standard')), findsOneWidget);
        expect(find.byKey(const Key('companion-size-large')), findsOneWidget);
        expect(find.byKey(const Key('companion-region-input')), findsOneWidget);
        expect(find.byKey(const Key('companion-create')), findsOneWidget);

        await tester.tap(find.byKey(const Key('companion-provider-docker')));
        await tester.tap(find.byKey(const Key('companion-size-large')));
        await tester.pumpAndSettle();
      },
    );

    testWidgets(
      'FL-COMPANIONS AC2 activating companion-create lists companion transiently as Creating then Running with reconciled allowed provider',
      (WidgetTester tester) async {
        tester.view.physicalSize = const Size(1280, 900);
        tester.view.devicePixelRatio = 1.0;
        addTearDown(() {
          tester.view.resetPhysicalSize();
          tester.view.resetDevicePixelRatio();
        });

        final createCompleter = Completer<Computer>();
        final ds = _FakeCompanionsDataSource(
          initial: <Computer>[_sampleComputer(state: 'stopped')],
          entitlements: _sampleEntitlements(maxCompanions: 5, used: 1),
          createCompleter: createCompleter,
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
        await tester.pump();

        expect(find.text('QA Sandbox'), findsWidgets);
        expect(find.text('Creating'), findsWidgets);
        // Reconciled against allowedProviders [docker, fly] (never disallowed e2b).
        expect(ds.lastCreatedProvider, equals('fly'));
        expect(ds.lastCreatedSize, equals('standard'));

        createCompleter.complete(
          _sampleComputer(
            id: 'comp_created_1',
            name: 'QA Sandbox',
            provider: 'fly',
            size: 'standard',
            state: 'running',
          ),
        );
        await tester.pumpAndSettle();

        expect(ds.createCalls, equals(1));
        expect(find.text('QA Sandbox'), findsWidgets);
        expect(find.text('Running'), findsWidgets);
        expect(find.text('Creating'), findsNothing);
      },
    );

    testWidgets(
      'FL-COMPANIONS AC3 renders 403 error with retry recovery and offline fallback with online auto-reload',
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

        final offlineDs = _FakeCompanionsDataSource(
          initial: <Computer>[_sampleComputer()],
        );
        final container = ProviderContainer(
          overrides: [
            buildInfoProvider.overrideWithValue(_testBuildInfo),
            companionsDataSourceProvider.overrideWithValue(offlineDs),
            shellPermissionsProvider.overrideWith(
              (ref) async => _ownerPermissions(),
            ),
            allEventsProvider.overrideWith(
              (ref) => const Stream<HugoEvent>.empty(),
            ),
            connectivityStatusProvider.overrideWith(_OfflineConnectivity.new),
          ],
        );
        addTearDown(container.dispose);

        await tester.pumpWidget(
          UncontrolledProviderScope(
            container: container,
            child: MaterialApp(
              theme: HugoTheme.light(),
              home: const Scaffold(
                body: CompanionsScreen(animateSkeleton: false),
              ),
            ),
          ),
        );
        await tester.pumpAndSettle();
        expect(find.byKey(const Key('screen-state-offline')), findsOneWidget);
        expect(offlineDs.listCalls, equals(0));

        // Transitioning offline -> online triggers an automatic reload.
        container
            .read(connectivityStatusProvider.notifier)
            .setStatus(ConnectivityStatus.online);
        await tester.pumpAndSettle();
        expect(offlineDs.listCalls, greaterThanOrEqualTo(1));
        expect(find.byKey(const Key('screen-state-ready')), findsOneWidget);
      },
    );

    testWidgets(
      'FL-COMPANIONS AC4 hides actions viewer@acme.test and member@acme.test lack in getMyPermissions',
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

        // Member has computer:write (can create/wake/sleep) but not computer:admin (no destroy).
        await tester.pumpWidget(
          _wrap(dataSource: ds, permissions: _memberPermissions()),
        );
        await tester.pumpAndSettle();
        expect(find.byKey(const Key('companion-new')), findsOneWidget);
        expect(find.byKey(const Key('companion-wake')), findsOneWidget);
        expect(find.byKey(const Key('companion-destroy')), findsNothing);
      },
    );

    testWidgets(
      'FL-COMPANIONS AC5 exercises companion-wake, companion-sleep (Stopped), companion-destroy (row removed), companion-limit, docker exemption, and non-cap errors',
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
          initial: <Computer>[_sampleComputer(state: 'stopped')],
          entitlements: _sampleEntitlements(
            maxCompanions: 2,
            used: 1,
            allowedSizes: const <EntitlementLimitsAllowedSizesEnum>[
              EntitlementLimitsAllowedSizesEnum.small,
              EntitlementLimitsAllowedSizesEnum.standard,
            ],
          ),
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

        // Resize chips respect allowedSizes (large is hidden).
        expect(find.byKey(const Key('companion-resize-small')), findsOneWidget);
        expect(
          find.byKey(const Key('companion-resize-standard')),
          findsOneWidget,
        );
        expect(find.byKey(const Key('companion-resize-large')), findsNothing);

        // Non-companion-limit entitlement refusal (size_not_allowed) must not trip limitReached.
        ds.updateError = HugoApiException(
          statusCode: 403,
          message: 'size small is not allowed on plan',
          problem: Problem(
            type: 'about:blank',
            title: 'Size Not Allowed',
            status: 403,
            code: 'size_not_allowed',
            detail: 'size small is not allowed on plan',
          ),
        );
        await tester.tap(find.byKey(const Key('companion-resize-small')));
        await tester.pumpAndSettle();
        expect(find.byKey(const Key('companion-limit')), findsNothing);
        ds.updateError = null;

        // Member-scope companion_limit error must suppress the Upgrade plan button!
        ds.createError = HugoApiException(
          statusCode: 403,
          message: 'member companion allocation (1/1) reached',
          problem: Problem(
            type: 'about:blank',
            title: 'Member Allocation Reached',
            status: 403,
            code: 'companion_limit',
            detail: 'member companion allocation (1/1) reached',
          ),
        );
        await tester.tap(find.byKey(const Key('companion-new')));
        await tester.pumpAndSettle();
        await tester.enterText(
          find.byKey(const Key('companion-name-input')),
          'Member Cap Test',
        );
        await tester.tap(find.byKey(const Key('companion-create')));
        await tester.pumpAndSettle();
        expect(find.byKey(const Key('companion-limit')), findsNothing);
        expect(
          find.textContaining('member companion allocation'),
          findsOneWidget,
        );
        ds.createError = null;

        await tester.tap(find.byKey(const Key('companion-wake')));
        await tester.pumpAndSettle();
        expect(ds.wakeCalls, equals(1));
        expect(find.text('Running'), findsWidgets);

        await tester.tap(find.byKey(const Key('companion-sleep')));
        await tester.pumpAndSettle();
        expect(ds.sleepCalls, equals(1));
        expect(find.text('Stopped'), findsWidgets);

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

        // Creating a cloud companion brings usage to 2/2 and triggers companion-limit.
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

        // Local Docker companion remains exempt from maxCompanions cap!
        await tester.tap(find.byKey(const Key('companion-new')));
        await tester.pumpAndSettle();
        await tester.tap(find.byKey(const Key('companion-provider-docker')));
        await tester.enterText(
          find.byKey(const Key('companion-name-input')),
          'Local Docker Box',
        );
        await tester.tap(find.byKey(const Key('companion-create')));
        await tester.pumpAndSettle();
        expect(find.text('Local Docker Box'), findsWidgets);

        // Destroying selected companion removes its row from the list cleanly.
        expect(find.byKey(const Key('companion-row-comp_created_3')), findsOneWidget);
        await tester.tap(find.byKey(const Key('companion-destroy')));
        await tester.pumpAndSettle();
        await tester.tap(find.byKey(const Key('companion-destroy-confirm')));
        await tester.pumpAndSettle();
        expect(ds.destroyCalls, equals(1));
        expect(find.byKey(const Key('companion-row-comp_created_3')), findsNothing);
        expect(find.text('Local Docker Box'), findsNothing);

        expect(
          logger.records.any((r) => r.event == kCompanionsLogEvent),
          isTrue,
        );
      },
    );

    testWidgets(
      'FL-COMPANIONS AC6 renders loading and empty states cleanly and satisfies full static NFR-1 invariants',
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

        final appDir = _locateAppDir();
        final dir = Directory('${appDir.path}/lib/features/companions');
        expect(dir.existsSync(), isTrue);
        final files = dir
            .listSync(recursive: true)
            .whereType<File>()
            .where((f) => f.path.endsWith('.dart'))
            .toList(growable: false);
        expect(files, isNotEmpty);

        final forbiddenTelemetry = RegExp(
          r'\b(datadog|dd_trace|statsd|prometheus|firebase_analytics|sentry_flutter|mixpanel)\b',
          caseSensitive: false,
        );
        final forbiddenRoleCheck = RegExp(
          r'''(\brole\s*(?:==|!=)\s*['"](?:owner|admin|member|viewer|auditor|operator)['"]|\b(?:isAdmin|isOwner|isOperator|isViewer|isMember)\b)''',
          caseSensitive: false,
        );
        final forbiddenHandwrittenDto = RegExp(r'factory\s+\w+\.fromJson\s*\(');
        final forbiddenHardcodedVersion = RegExp(
          r'''['"]v?\d+\.\d+\.\d+\.\d+\.[0-9a-f]{7,}['"]''',
        );
        final forbiddenDirectHttp = RegExp(
          r'\b(package:http/|HttpClient\s*\(|Dio\s*\()',
        );

        for (final file in files) {
          final src = file.readAsStringSync();
          expect(forbiddenTelemetry.hasMatch(src), isFalse);
          expect(forbiddenRoleCheck.hasMatch(src), isFalse);
          expect(forbiddenHandwrittenDto.hasMatch(src), isFalse);
          expect(forbiddenHardcodedVersion.hasMatch(src), isFalse);
          expect(forbiddenDirectHttp.hasMatch(src), isFalse);
          expect(src.contains('../devices/'), isFalse);
          expect(src.contains('../models/'), isFalse);
          expect(src.contains('../memory/'), isFalse);
        }
      },
    );

    testWidgets(
      'FL-COMPANIONS manual Refresh recovers from transient offline error and restores connectivityStatusProvider to online',
      (WidgetTester tester) async {
        tester.view.physicalSize = const Size(1280, 900);
        tester.view.devicePixelRatio = 1.0;
        addTearDown(() {
          tester.view.resetPhysicalSize();
          tester.view.resetDevicePixelRatio();
        });

        final ds = _FakeCompanionsDataSource(
          initial: <Computer>[_sampleComputer()],
          entitlements: _sampleEntitlements(),
          loadError: const HugoApiException(
            message: 'network unreachable',
            isOffline: true,
          ),
        );
        final container = ProviderContainer(
          overrides: [
            buildInfoProvider.overrideWithValue(_testBuildInfo),
            companionsDataSourceProvider.overrideWithValue(ds),
            shellPermissionsProvider.overrideWith(
              (ref) async => _ownerPermissions(),
            ),
            allEventsProvider.overrideWith(
              (ref) => const Stream<HugoEvent>.empty(),
            ),
          ],
        );
        addTearDown(container.dispose);

        await tester.pumpWidget(
          UncontrolledProviderScope(
            container: container,
            child: MaterialApp(
              theme: HugoTheme.light(),
              home: const Scaffold(
                body: CompanionsScreen(animateSkeleton: false),
              ),
            ),
          ),
        );
        await tester.pumpAndSettle();

        expect(find.byKey(const Key('screen-state-offline')), findsOneWidget);
        expect(
          container.read(connectivityStatusProvider),
          equals(ConnectivityStatus.offline),
        );
        final callsBeforeRefresh = ds.listCalls;

        // Network comes back; manual Refresh bypasses offline short-circuit via load(force: true).
        ds.loadError = null;
        await tester.tap(find.text('Refresh'));
        await tester.pumpAndSettle();

        expect(ds.listCalls, equals(callsBeforeRefresh + 1));
        expect(
          container.read(connectivityStatusProvider),
          equals(ConnectivityStatus.online),
        );
        expect(find.byKey(const Key('screen-state-ready')), findsOneWidget);
      },
    );
  });
}
