// Ticket: UIF-FL-SHELL
import 'dart:convert';
import 'dart:io';

import 'package:flutter/widgets.dart';
import 'package:flutter_riverpod/flutter_riverpod.dart';
import 'package:flutter_test/flutter_test.dart';
import 'package:hugo_api/hugo_api.dart';
import 'package:hugo_app/app/app.dart';
import 'package:hugo_app/app/logging.dart';
import 'package:hugo_app/app/version_footer.dart';
import 'package:hugo_app/data/api_provider.dart';
import 'package:hugo_app/platform/build_info.dart';

class _PassthroughHttpOverrides extends HttpOverrides {}

const UiBuildInfo _localBuildInfo = UiBuildInfo(
  version: '0.1.0.80.123456789',
  baseVersion: '0.1.0',
  build: '80',
  commit: '1234567890abcdef1234567890abcdef12345678',
  shortHash: '123456789',
  buildDate: '2026-12-12T12:00:00Z',
);

FleetReport _fleetReportAt(String version, {String status = 'ok'}) =>
    FleetReport(
      status: status,
      service: 'hugo-cloud-api',
      mode: 'live',
      checkedAt: '2026-12-12T12:05:00Z',
      version: version,
      allUp: status == 'ok',
      allVersionMatch: status == 'ok',
      totalServices: 1,
      upServices: status == 'ok' ? 1 : 0,
      matchedServices: status == 'ok' ? 1 : 0,
      services: const <FleetServiceRow>[],
      runnerd: const <FleetServiceRow>[],
    );

void main() {
  group('VersionFooter and 5-minute fleet parity drift check', () {
    testWidgets(
      'UIF-FL-SHELL AC2 fleet reference version differs when 5-minute check runs shows ui-version-update and keeps ui-version text unchanged',
      (WidgetTester tester) async {
        var currentRemoteVersion = _localBuildInfo.version;
        var fetchCount = 0;
        var reloadTapped = 0;
        final logger = MemoryHugoShellLogger();

        await tester.pumpWidget(
          ProviderScope(
            overrides: [
              buildInfoProvider.overrideWithValue(_localBuildInfo),
              hugoShellLoggerProvider.overrideWithValue(logger),
              fleetVersionFetcherProvider.overrideWithValue(() async {
                fetchCount += 1;
                return _fleetReportAt(currentRemoteVersion);
              }),
              appReloadCallbackProvider.overrideWith((ref) {
                return () {
                  reloadTapped += 1;
                  ref.read(hugoShellEventEmitterProvider).info(
                        msg: 'user triggered app reload from version footer',
                        outcome: 'version_update_reload',
                      );
                  ref.read(shellReloadCounterProvider.notifier).triggerReload();
                };
              }),
            ],
            child: const HugoApp(),
          ),
        );
        await tester.pumpAndSettle();

        // Initial check matches local build -> no update prompt.
        expect(fetchCount, equals(1));
        expect(find.byKey(const Key('ui-version')), findsOneWidget);
        expect(
          tester.widget<Text>(find.byKey(const Key('ui-version'))).data,
          equals('v${_localBuildInfo.version}'),
        );
        expect(find.byKey(const Key('ui-version-update')), findsNothing);

        // Server deploys a newer 5-part release version.
        currentRemoteVersion = '0.1.0.81.abcdef987';

        // Before 5 minutes elapse, the periodic check has not fired yet.
        await tester.pump(const Duration(minutes: 4, seconds: 59));
        expect(fetchCount, equals(1));
        expect(find.byKey(const Key('ui-version-update')), findsNothing);

        // At 5 minutes, the periodic check runs and detects drift.
        await tester.pump(const Duration(seconds: 1));
        await tester.pumpAndSettle();

        expect(fetchCount, equals(2));
        expect(find.byKey(const Key('ui-version-update')), findsOneWidget);
        expect(find.text('New version available — reload'), findsOneWidget);

        // Crucially, ui-version text itself MUST stay unchanged.
        expect(
          tester.widget<Text>(find.byKey(const Key('ui-version'))).data,
          equals('v${_localBuildInfo.version}'),
        );
        expect(
          logger.records.any((r) => r.outcome == 'version_drift_detected'),
          isTrue,
        );

        // Clicking ui-version-update reloads the app.
        await tester.tap(find.byKey(const Key('ui-version-update')));
        await tester.pumpAndSettle();
        expect(reloadTapped, equals(1));
        expect(
          logger.records.any((r) => r.outcome == 'version_update_reload'),
          isTrue,
        );

        // Clicking ui-version still opens /health.
        await tester.tap(find.byKey(const Key('ui-version')));
        await tester.pumpAndSettle();
        expect(find.byKey(const Key('system-health-page')), findsOneWidget);
      },
    );

    testWidgets(
      'does not show ui-version-update when fleet is unreachable or request throws',
      (WidgetTester tester) async {
        var throwError = false;

        await tester.pumpWidget(
          ProviderScope(
            overrides: [
              buildInfoProvider.overrideWithValue(_localBuildInfo),
              fleetVersionFetcherProvider.overrideWithValue(() async {
                if (throwError) {
                  throw const SocketException('network down');
                }
                return _fleetReportAt(
                  kUnreachableFleetVersion,
                  status: 'down',
                );
              }),
            ],
            child: const HugoApp(),
          ),
        );
        await tester.pumpAndSettle();

        expect(find.byKey(const Key('ui-version')), findsOneWidget);
        expect(find.byKey(const Key('ui-version-update')), findsNothing);

        throwError = true;
        await tester.pump(kFleetVersionCheckInterval);
        await tester.pumpAndSettle();

        expect(find.byKey(const Key('ui-version-update')), findsNothing);
        expect(
          tester.widget<Text>(find.byKey(const Key('ui-version'))).data,
          equals('v${_localBuildInfo.version}'),
        );
      },
    );

    test(
      'FleetVersionNotifier queries GET /api/v1/healthz?all=true via generated HealthRepository',
      () => HttpOverrides.runWithHttpOverrides(() async {
        final server = await HttpServer.bind(InternetAddress.loopbackIPv4, 0);
        addTearDown(() => server.close(force: true));

        var sawAllTrue = false;
        server.listen((HttpRequest req) async {
          if (req.uri.path == '/api/v1/healthz' &&
              req.uri.queryParameters['all'] == 'true') {
            sawAllTrue = true;
            req.response.statusCode = 200;
            req.response.headers.contentType = ContentType.json;
            req.response.write(
              jsonEncode(<String, Object?>{
                'status': 'ok',
                'service': 'hugo-cloud-api',
                'mode': 'live',
                'checkedAt': '2026-12-12T12:05:00Z',
                'version': '0.1.0.99.999999999',
                'allUp': true,
                'allVersionMatch': true,
                'totalServices': 1,
                'upServices': 1,
                'matchedServices': 1,
                'services': <Object?>[],
                'runnerd': <Object?>[],
              }),
            );
            await req.response.close();
            return;
          }
          req.response.statusCode = 404;
          await req.response.close();
        });

        final container = ProviderContainer(
          overrides: [
            buildInfoProvider.overrideWithValue(_localBuildInfo),
            fleetVersionCheckOnInitProvider.overrideWithValue(false),
            fleetVersionCheckIntervalProvider.overrideWithValue(Duration.zero),
          ],
        );
        addTearDown(container.dispose);

        container.read(hugoEndpointProvider.notifier).setEndpoint(
              HugoEndpoint.cloud(
                Uri.parse('http://127.0.0.1:${server.port}'),
              ),
            );

        final result = await container
            .read(fleetVersionStateProvider.notifier)
            .checkNow();

        expect(sawAllTrue, isTrue);
        expect(result.isUnreachable, isFalse);
        expect(result.fleetVersion, equals('0.1.0.99.999999999'));
        expect(result.hasUpdateFor(_localBuildInfo), isTrue);
      }, _PassthroughHttpOverrides()),
    );
  });
}
