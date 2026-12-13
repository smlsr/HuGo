import 'dart:io';

import 'package:flutter_riverpod/flutter_riverpod.dart';
import 'package:flutter_test/flutter_test.dart';
import 'package:hugo_api/hugo_api.dart';
import 'package:hugo_app/app/app.dart';
import 'package:hugo_app/app/auth_state.dart';
import 'package:hugo_app/app/screen_state.dart';
import 'package:hugo_app/app/version_footer.dart';
import 'package:hugo_app/data/data.dart';
import 'package:hugo_app/features/health/health.dart';
import 'package:hugo_app/platform/build_info.dart';
import 'package:hugo_ui/hugo_ui.dart';
import 'package:material_ui/material_ui.dart';

const UiBuildInfo _localBuild = UiBuildInfo(
  version: '0.1.0.42.9d6463c87',
  baseVersion: '0.1.0',
  build: '42',
  commit: '9d6463c87ba2689428e5228e939e458c44136826',
  shortHash: '9d6463c87',
  buildDate: '2026-12-12T10:00:00Z',
);

FleetReport _fleetReport({
  String version = '0.1.0.42.9d6463c87',
  String build = '42',
  String shortHash = '9d6463c87',
  String checkedAt = '2026-12-12T10:00:00Z',
  bool withDrift = false,
  bool includeRunnerd = true,
}) {
  final services = <FleetServiceRow>[
    FleetServiceRow(
      service: 'hugo-cloud-api',
      program: 'Platform',
      module: 'API',
      kind: 'gateway',
      status: 'ok',
      version: version,
      build: build,
      shortHash: shortHash,
      buildDate: '2026-12-12T10:00:00Z',
      go: 'go1.26.12',
      uptimeSec: '3665',
      latencyMs: 0,
      versionMatch: true,
    ),
    FleetServiceRow(
      service: 'hugo-cloud-worker',
      program: 'Platform',
      module: 'WORKER',
      kind: 'worker',
      status: 'ok',
      version: withDrift ? '0.1.0.41.1a2b3c4d5' : version,
      build: withDrift ? '41' : build,
      shortHash: withDrift ? '1a2b3c4d5' : shortHash,
      buildDate: '2026-12-12T09:00:00Z',
      go: 'go1.26.12',
      uptimeSec: '7200',
      latencyMs: 4,
      versionMatch: !withDrift,
    ),
    FleetServiceRow(
      service: 'computer-image',
      program: 'Content',
      module: 'COMPUTER',
      kind: 'corpus',
      status: 'ok',
      version: version,
      build: build,
      shortHash: shortHash,
      buildDate: '2026-12-12T10:00:00Z',
      uptimeSec: '3600',
      latencyMs: 1,
      versionMatch: true,
    ),
  ];

  final runnerd = includeRunnerd
      ? <FleetServiceRow>[
          FleetServiceRow(
            service: 'atlas-macbook',
            program: 'Host',
            module: 'HUGOD',
            kind: 'agent',
            status: 'ok',
            version: version,
            build: build,
            shortHash: shortHash,
            uptimeSec: '900',
            latencyMs: 12,
            versionMatch: true,
          ),
        ]
      : const <FleetServiceRow>[];

  return FleetReport(
    status: withDrift ? 'degraded' : 'ok',
    service: 'hugo-cloud-api',
    mode: 'live',
    checkedAt: checkedAt,
    version: version,
    baseVersion: '0.1.0',
    build: build,
    shortHash: shortHash,
    buildDate: '2026-12-12T10:00:00Z',
    schemaVersion: '00014',
    allUp: true,
    allVersionMatch: !withDrift,
    totalServices: services.length,
    upServices: services.length,
    matchedServices: withDrift ? services.length - 1 : services.length,
    services: services,
    runnerd: runnerd,
  );
}

Future<void> _pumpHealth(
  WidgetTester tester, {
  required FleetVersionFetcher fetcher,
  ShellPermissions? permissions,
  HugoScreenStatus? forcedStatus,
  Size size = const Size(1280, 800),
  Key? scopeKey,
}) async {
  tester.view.physicalSize = size;
  tester.view.devicePixelRatio = 1.0;
  addTearDown(tester.view.resetPhysicalSize);
  addTearDown(tester.view.resetDevicePixelRatio);

  await tester.pumpWidget(
    ProviderScope(
      key: scopeKey,
      overrides: [
        buildInfoProvider.overrideWithValue(_localBuild),
        fleetVersionFetcherProvider.overrideWithValue(fetcher),
        fleetVersionCheckIntervalProvider.overrideWithValue(Duration.zero),
        healthAutoRefreshIntervalProvider.overrideWithValue(Duration.zero),
        shellPermissionsProvider.overrideWith(
          (ref) async =>
              permissions ??
              ShellPermissions.fromPairs(
                const <PermissionRequirement>[
                  PermissionRequirement('platform', 'read'),
                  PermissionRequirement('self', 'read'),
                ],
              ),
        ),
      ],
      child: MaterialApp(
        theme: HugoTheme.build(mode: HugoThemeMode.dark),
        home: Scaffold(
          body: HealthScreen(forcedStatus: forcedStatus),
        ),
      ),
    ),
  );
  await tester.pumpAndSettle();
}

void main() {
  testWidgets(
    'AC1: activating system-health-refresh refetches fleet report and shows D-V6 rollups',
    (WidgetTester tester) async {
      var fetchCalls = 0;
      await _pumpHealth(
        tester,
        fetcher: () async {
          fetchCalls++;
          return _fleetReport(
            checkedAt: fetchCalls == 1
                ? '2026-12-12T10:00:00Z'
                : '2026-12-12T10:01:00Z',
          );
        },
      );

      expect(find.byKey(const Key('system-health-page')), findsOneWidget);
      expect(find.byKey(const Key('system-health-build-footer')), findsOneWidget);
      expect(find.byKey(const Key('health-card-ui')), findsOneWidget);
      expect(find.byKey(const Key('health-card-fleet')), findsOneWidget);
      expect(find.byKey(const Key('health-card-corpus')), findsOneWidget);
      // D-V6: heartbeat agent appears in second table, NOT in probed service rollup (3/3).
      expect(
        find.textContaining('3/3 services up · 3/3 version-aligned'),
        findsOneWidget,
      );
      expect(
        find.byKey(const Key('health-row-hugo-cloud-api')),
        findsOneWidget,
      );
      expect(
        find.byKey(const Key('health-row-runnerd-atlas-macbook')),
        findsOneWidget,
      );

      final beforeCount = fetchCalls;
      await tester.tap(find.byKey(const Key('system-health-refresh')));
      await tester.pumpAndSettle();

      expect(fetchCalls, greaterThan(beforeCount));
      expect(find.textContaining('2026-12-12T10:01:00Z'), findsOneWidget);
    },
  );

  testWidgets(
    'AC2: ui-version opens /health and ui-version-update reloads app on drift',
    (WidgetTester tester) async {
      tester.view.physicalSize = const Size(1280, 800);
      tester.view.devicePixelRatio = 1.0;
      addTearDown(tester.view.resetPhysicalSize);
      addTearDown(tester.view.resetDevicePixelRatio);

      var reloadInvocations = 0;

      await tester.pumpWidget(
        ProviderScope(
          overrides: [
            buildInfoProvider.overrideWithValue(_localBuild),
            fleetVersionCheckIntervalProvider.overrideWithValue(Duration.zero),
            healthAutoRefreshIntervalProvider.overrideWithValue(Duration.zero),
            fleetVersionFetcherProvider.overrideWithValue(
              () async => _fleetReport(
                version: '0.1.0.99.aaaaaaaa1',
                build: '99',
                shortHash: 'aaaaaaaa1',
              ),
            ),
            appReloadCallbackProvider.overrideWithValue(() {
              reloadInvocations++;
            }),
          ],
          child: const HugoApp(),
        ),
      );
      await tester.pumpAndSettle();

      // Signed out on /login: ui-version and ui-version-update are visible.
      expect(find.byKey(const Key('ui-version')), findsOneWidget);
      expect(find.byKey(const Key('ui-version-update')), findsOneWidget);

      await tester.tap(find.byKey(const Key('ui-version')));
      await tester.pumpAndSettle();
      expect(find.byKey(const Key('system-health-page')), findsOneWidget);

      await tester.tap(find.byKey(const Key('ui-version-update')));
      await tester.pumpAndSettle();
      expect(reloadInvocations, 1);
    },
  );

  testWidgets(
    'AC3: all five states and drift banner render cleanly at wide and narrow viewports',
    (WidgetTester tester) async {
      for (final size in <Size>[const Size(1280, 800), const Size(390, 844)]) {
        await _pumpHealth(
          tester,
          fetcher: () async => _fleetReport(withDrift: true),
          size: size,
        );
        expect(find.byKey(const Key('system-health-drift-note')), findsOneWidget);
        expect(find.text('DRIFT'), findsWidgets);
        expect(tester.takeException(), isNull);

        for (final status in HugoScreenStatus.values) {
          await _pumpHealth(
            tester,
            fetcher: () async => _fleetReport(),
            forcedStatus: status,
            size: size,
          );
          if (status == HugoScreenStatus.loading) {
            expect(find.byKey(const Key('system-health-loading')), findsOneWidget);
          } else {
            expect(
              find.byKey(Key('screen-state-${status.name}')),
              findsOneWidget,
            );
          }
          expect(tester.takeException(), isNull);
        }
      }
    },
  );

  testWidgets(
    'AC4: viewer@acme.test retains public health controls while hiding platform:read diagnostics',
    (WidgetTester tester) async {
      await _pumpHealth(
        tester,
        fetcher: () async => _fleetReport(),
        permissions: ShellPermissions.fromPairs(
          const <PermissionRequirement>[
            PermissionRequirement('self', 'read'),
          ],
        ),
      );

      expect(find.byKey(const Key('system-health-refresh')), findsOneWidget);
      expect(
        find.byKey(const Key('health-operator-diagnostics')),
        findsNothing,
      );
    },
  );

  testWidgets(
    'AC5: 403 and offline failures show retry and synthesized down rows without unhandled errors',
    (WidgetTester tester) async {
      var mode = 'error';
      await _pumpHealth(
        tester,
        fetcher: () async {
          if (mode == 'error') {
            throw const HugoApiException(statusCode: 403, message: 'forbidden');
          }
          if (mode == 'offline') {
            throw const SocketException('backend unreachable');
          }
          return _fleetReport();
        },
      );

      expect(find.byKey(const Key('screen-state-error')), findsOneWidget);

      mode = 'offline';
      await tester.tap(find.byKey(const Key('screen-error-retry')));
      await tester.pumpAndSettle();
      expect(find.byKey(const Key('screen-state-offline')), findsOneWidget);
      expect(find.byKey(const Key('system-health-unreachable')), findsOneWidget);
      expect(find.byKey(const Key('health-row-hugo-cloud-api')), findsOneWidget);

      mode = 'ok';
      await tester.tap(find.byKey(const Key('system-health-refresh')));
      await tester.pumpAndSettle();
      expect(find.byKey(const Key('screen-state-ready')), findsOneWidget);
      expect(tester.takeException(), isNull);
    },
  );

  test('AC6: NFR static checks pass for lib/features/health/ and formatUptime', () {
    expect(formatUptime('3665'), '1h 1m 5s');
    expect(formatUptime('90061'), '1d 1h 1m 1s');
    expect(formatUptime('invalid'), '—');

    final dir = Directory('lib/features/health');
    expect(dir.existsSync(), isTrue);
    final forbiddenHardcodedVersion = RegExp(
      r'''['"]v?\d+\.\d+\.\d+\.\d+\.[0-9a-f]{7,}['"]''',
    );
    final forbiddenRoleCheck = RegExp(
      r'\b(role\s*==|role\s*!=|\.role\b|isAdmin|isOwner|isOperator)\b',
    );
    for (final entity in dir.listSync(recursive: true).whereType<File>()) {
      if (!entity.path.endsWith('.dart')) continue;
      final src = entity.readAsStringSync();
      expect(
        forbiddenHardcodedVersion.hasMatch(src),
        isFalse,
        reason: entity.path,
      );
      expect(forbiddenRoleCheck.hasMatch(src), isFalse, reason: entity.path);
    }
  });

  testWidgets(
    'AC7: compact loading view never overflows, down rows render DOWN (never DRIFT), absent corpus shows NOT REPORTED, and 503/429 mark unreachable',
    (WidgetTester tester) async {
      // Compact viewport loading state must scroll without RenderFlex overflow
      // (body height < 360px skeleton stack height).
      await _pumpHealth(
        tester,
        fetcher: () async => _fleetReport(),
        forcedStatus: HugoScreenStatus.loading,
        size: const Size(390, 420),
      );
      expect(find.byKey(const Key('system-health-loading')), findsOneWidget);
      expect(tester.takeException(), isNull);

      // Down row (including stale runnerd with real version) shows DOWN, never DRIFT,
      // and absent corpus rows render NOT REPORTED (not UP).
      final downReport = FleetReport(
        status: 'degraded',
        service: 'hugo-cloud-api',
        mode: 'live',
        checkedAt: '2026-12-12T10:00:00Z',
        version: _localBuild.version,
        schemaVersion: '00014',
        allUp: false,
        allVersionMatch: false,
        totalServices: 2,
        upServices: 1,
        matchedServices: 1,
        services: <FleetServiceRow>[
          FleetServiceRow(
            service: 'hugo-cloud-api',
            program: 'Platform',
            module: 'API',
            kind: 'gateway',
            status: 'ok',
            version: _localBuild.version,
            versionMatch: true,
          ),
          FleetServiceRow(
            service: 'hugo-cloud-worker',
            program: 'Platform',
            module: 'WORKER',
            kind: 'worker',
            status: 'down',
            version: '0.1.0.41.1a2b3c4d5',
            versionMatch: false,
          ),
        ],
        runnerd: <FleetServiceRow>[
          FleetServiceRow(
            service: 'agent-1',
            program: 'Host',
            module: 'HUGOD',
            kind: 'agent',
            status: 'down',
            version: _localBuild.version,
            versionMatch: false,
          ),
        ],
      );
      await _pumpHealth(
        tester,
        fetcher: () async => downReport,
        scopeKey: const Key('health-down-scope'),
      );
      expect(
        find.descendant(
          of: find.byKey(const Key('health-row-hugo-cloud-worker')),
          matching: find.text('DRIFT'),
        ),
        findsNothing,
      );
      expect(
        find.descendant(
          of: find.byKey(const Key('health-row-hugo-cloud-worker')),
          matching: find.text('DOWN'),
        ),
        findsWidgets,
      );
      expect(
        find.descendant(
          of: find.byKey(const Key('health-card-corpus')),
          matching: find.text('NOT REPORTED'),
        ),
        findsOneWidget,
      );

      // HTTP 429 transitions to unreachable offline state.
      await _pumpHealth(
        tester,
        fetcher: () async => throw const HugoApiException(
          statusCode: 429,
          message: 'rate limited',
        ),
        scopeKey: const Key('health-429-scope'),
      );
      expect(find.byKey(const Key('screen-state-offline')), findsOneWidget);
      expect(find.byKey(const Key('system-health-unreachable')), findsOneWidget);
    },
  );

  testWidgets(
    'AC8: disposing HealthScreen before initial microtask refresh completes throws zero exceptions',
    (WidgetTester tester) async {
      await tester.pumpWidget(
        ProviderScope(
          overrides: [
            buildInfoProvider.overrideWithValue(_localBuild),
            healthAutoRefreshIntervalProvider.overrideWithValue(Duration.zero),
            fleetVersionCheckIntervalProvider.overrideWithValue(Duration.zero),
            fleetVersionFetcherProvider.overrideWithValue(
              () async => _fleetReport(),
            ),
            shellPermissionsProvider.overrideWith(
              (ref) async => ShellPermissions.fromPairs(
                const <PermissionRequirement>[
                  PermissionRequirement('platform', 'read'),
                ],
              ),
            ),
          ],
          child: MaterialApp(
            theme: HugoTheme.build(mode: HugoThemeMode.dark),
            home: const Scaffold(body: HealthScreen()),
          ),
        ),
      );
      // Immediately unmount before the scheduled microtask refresh executes.
      await tester.pumpWidget(const SizedBox.shrink());
      await tester.pumpAndSettle();
      expect(tester.takeException(), isNull);
    },
  );
}
