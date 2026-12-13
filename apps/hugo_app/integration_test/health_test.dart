// Ticket: FL-HEALTH
import 'dart:convert';
import 'dart:io';
import 'dart:typed_data';

import 'package:dio/dio.dart';
import 'package:flutter_riverpod/flutter_riverpod.dart';
import 'package:flutter_test/flutter_test.dart';
import 'package:hugo_api/hugo_api.dart';
import 'package:hugo_app/app/app.dart';
import 'package:hugo_app/app/auth_state.dart';
import 'package:hugo_app/app/router.dart';
import 'package:hugo_app/app/version_footer.dart';
import 'package:hugo_app/data/data.dart';
import 'package:hugo_app/features/health/health.dart';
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

Uri? _resolveLiveBaseUrl(Uri? override) {
  if (override != null) return override;
  const fromDefine = String.fromEnvironment('HUGO_BASE_URL');
  if (fromDefine.trim().isNotEmpty) return Uri.parse(fromDefine.trim());
  final fromEnv = Platform.environment['HUGO_BASE_URL']?.trim() ?? '';
  if (fromEnv.isNotEmpty) return Uri.parse(fromEnv);
  final liveFlag = Platform.environment['INTEGRATION_LIVE']?.trim() ?? '';
  if (liveFlag == '1' || liveFlag.toLowerCase() == 'true') {
    return Uri.parse('https://hugo.localtest.me');
  }
  return null;
}

class _HealthWireAdapter implements HttpClientAdapter {
  int fetchCount = 0;
  bool drifted = true;

  @override
  Future<ResponseBody> fetch(
    RequestOptions options,
    Stream<Uint8List>? requestStream,
    Future<void>? cancelFuture,
  ) async {
    if (options.uri.path == '/api/v1/healthz' &&
        options.uri.queryParameters['all'] == 'true') {
      fetchCount += 1;
      final report = FleetReport(
        status: drifted ? 'degraded' : 'ok',
        service: 'hugo-cloud-api',
        mode: 'live',
        checkedAt: '2026-12-12T12:00:00Z',
        version: _buildInfo.version,
        schemaVersion: '00014',
        allUp: true,
        allVersionMatch: !drifted,
        totalServices: 2,
        upServices: 2,
        matchedServices: drifted ? 1 : 2,
        services: <FleetServiceRow>[
          FleetServiceRow(
            service: 'hugo-cloud-api',
            program: 'Platform',
            module: 'API',
            kind: 'gateway',
            status: 'ok',
            version: _buildInfo.version,
            build: '80',
            shortHash: '123456789',
            go: 'go1.26.12',
            uptimeSec: '3600',
            latencyMs: 9,
            versionMatch: true,
          ),
          FleetServiceRow(
            service: 'hugo-cloud-worker',
            program: 'Platform',
            module: 'WORKER',
            kind: 'worker',
            status: 'ok',
            version: drifted ? '0.1.0.79.aaaaaaaaa' : _buildInfo.version,
            build: drifted ? '79' : '80',
            shortHash: drifted ? 'aaaaaaaaa' : '123456789',
            go: 'go1.26.12',
            uptimeSec: '7200',
            latencyMs: 14,
            versionMatch: !drifted,
          ),
        ],
        runnerd: <FleetServiceRow>[
          FleetServiceRow(
            service: 'runnerd-acme-01',
            program: 'Host',
            module: 'HUGOD',
            kind: 'agent',
            status: 'ok',
            version: _buildInfo.version,
            build: '80',
            shortHash: '123456789',
            go: 'go1.26.12',
            uptimeSec: '1800',
            versionMatch: true,
          ),
        ],
      );
      return ResponseBody.fromString(
        jsonEncode(report.toJson()),
        200,
        headers: const <String, List<String>>{
          Headers.contentTypeHeader: <String>[Headers.jsonContentType],
        },
      );
    }
    return ResponseBody.fromString('{}', 404);
  }

  @override
  void close({bool force = false}) {}
}

void registerHealthIntegrationTests({Uri? liveBaseUrl}) {
  testWidgets(
    'FL-HEALTH integration: public /health renders fleet + runnerd via real HealthApi, syncs VersionFooter without extra HTTP calls, and refreshes clean',
    (WidgetTester tester) async {
      tester.view.physicalSize = const Size(1280, 800);
      tester.view.devicePixelRatio = 1.0;
      addTearDown(tester.view.resetPhysicalSize);
      addTearDown(tester.view.resetDevicePixelRatio);

      final resolvedLive = _resolveLiveBaseUrl(liveBaseUrl);
      if (resolvedLive != null) {
        final dio = Dio(BaseOptions(baseUrl: resolvedLive.toString()));
        final api = HugoApi(dio: dio);

        await tester.pumpWidget(
          ProviderScope(
            overrides: [
              hugoApiProvider.overrideWithValue(api),
              initialRouteLocationProvider.overrideWithValue(HugoRoutes.health),
              healthAutoRefreshIntervalProvider
                  .overrideWithValue(Duration.zero),
              fleetVersionCheckIntervalProvider
                  .overrideWithValue(Duration.zero),
            ],
            child: const HugoApp(),
          ),
        );
        await tester.pumpAndSettle();
        expect(find.byKey(const Key('system-health-page')), findsOneWidget);
        expect(find.byKey(const Key('health-card-ui')), findsOneWidget);
        expect(find.byKey(const Key('health-card-fleet')), findsOneWidget);
        expect(find.byKey(const Key('health-card-corpus')), findsOneWidget);
        return;
      }

      final wire = _HealthWireAdapter();
      final dio = Dio(BaseOptions(baseUrl: 'https://hugo.localtest.me'))
        ..httpClientAdapter = wire;
      final api = HugoApi(dio: dio);

      await tester.pumpWidget(
        ProviderScope(
          overrides: [
            buildInfoProvider.overrideWithValue(_buildInfo),
            hugoApiProvider.overrideWithValue(api),
            initialRouteLocationProvider.overrideWithValue(HugoRoutes.health),
            healthAutoRefreshIntervalProvider.overrideWithValue(Duration.zero),
            fleetVersionCheckOnInitProvider.overrideWithValue(false),
            fleetVersionCheckIntervalProvider.overrideWithValue(Duration.zero),
            shellPermissionsProvider.overrideWith(
              (ref) async => ShellPermissions.fromPairs(
                const <PermissionRequirement>[
                  PermissionRequirement('platform', 'read'),
                ],
              ),
            ),
          ],
          child: const HugoApp(),
        ),
      );
      await tester.pumpAndSettle();

      expect(find.byKey(const Key('system-health-page')), findsOneWidget);
      expect(find.byKey(const Key('health-card-ui')), findsOneWidget);
      expect(find.byKey(const Key('health-card-fleet')), findsOneWidget);
      expect(find.byKey(const Key('health-card-corpus')), findsOneWidget);
      expect(find.textContaining('not reported'), findsWidgets);
      expect(find.byKey(const Key('system-health-drift-note')), findsOneWidget);
      expect(find.byKey(const Key('system-health-runnerd')), findsOneWidget);
      expect(find.byKey(const Key('health-operator-diagnostics')), findsOneWidget);
      expect(wire.fetchCount, 1);

      final container = ProviderScope.containerOf(
        tester.element(find.byType(HugoApp)),
      );
      expect(
        container.read(fleetVersionStateProvider).fleetVersion,
        _buildInfo.version,
      );

      wire.drifted = false;
      await tester.tap(find.byKey(const Key('system-health-refresh')));
      await tester.pumpAndSettle();

      expect(wire.fetchCount, 2);
      expect(find.byKey(const Key('system-health-drift-note')), findsNothing);
    },
  );
}

void main() {
  IntegrationTestWidgetsFlutterBinding.ensureInitialized();
  registerHealthIntegrationTests();
}
