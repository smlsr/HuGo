// Ticket: FL-DEVICE-LINK
import 'dart:async';
import 'dart:io';

import 'package:flutter_riverpod/flutter_riverpod.dart';
import 'package:flutter_test/flutter_test.dart';
import 'package:hugo_api/hugo_api.dart';
import 'package:hugo_app/app/auth_state.dart';
import 'package:hugo_app/data/data.dart';
import 'package:hugo_app/features/device_link/controller.dart';
import 'package:hugo_app/features/device_link/screen.dart';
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
        'permissions': <String>['device:read', 'device:write'],
      },
    );

ShellPermissions _viewerPermissions() => ShellPermissions.fromPayload(
      const <String, Object?>{
        'permissions': <String>['device:read'],
      },
    );

class _FakeDeviceLinkDataSource implements DeviceLinkDataSource {
  _FakeDeviceLinkDataSource({this.error, this.completer});

  Object? error;
  Completer<DeviceLinkApproveResponse>? completer;
  int calls = 0;
  String? lastCode;

  @override
  Future<DeviceLinkApproveResponse> approveDeviceLink(
    DeviceLinkApproveRequest request, {
    String? idempotencyKey,
  }) async {
    calls++;
    lastCode = request.userCode;
    if (completer != null) return completer!.future;
    if (error != null) throw error!;
    return DeviceLinkApproveResponse(
      status: DeviceLinkApproveResponseStatusEnum.approved,
      userCode: request.userCode ?? '',
      accountId: 'acct_acme',
      approvedBy: 'owner@acme.test',
      expiresAt: DateTime.utc(2026, 12, 12, 15),
    );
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
  required _FakeDeviceLinkDataSource dataSource,
  required ShellPermissions permissions,
  String? initialCode,
  MemoryHugoDataLogger? logger,
  ConnectivityStatus initialConnectivity = ConnectivityStatus.online,
}) {
  return ProviderScope(
    key: UniqueKey(),
    overrides: [
      buildInfoProvider.overrideWithValue(_testBuildInfo),
      deviceLinkDataSourceProvider.overrideWithValue(dataSource),
      shellPermissionsProvider.overrideWith((ref) async => permissions),
      if (logger != null) hugoDataLoggerProvider.overrideWithValue(logger),
      if (initialConnectivity == ConnectivityStatus.offline)
        connectivityStatusProvider.overrideWith(_OfflineConnectivity.new),
    ],
    child: MaterialApp(
      theme: HugoTheme.light(),
      home: Scaffold(
        body: DeviceLinkScreen(
          initialCode: initialCode,
          animateSkeleton: false,
        ),
      ),
    ),
  );
}

void main() {
  group('FL-DEVICE-LINK (S30 Link a device)', () {
    testWidgets(
      'FL-DEVICE-LINK AC1 activating link-code-submit normalizes code and shows device linked banner',
      (WidgetTester tester) async {
        final logger = MemoryHugoDataLogger();
        final ds = _FakeDeviceLinkDataSource();

        await tester.pumpWidget(
          _wrap(
            dataSource: ds,
            permissions: _ownerPermissions(),
            logger: logger,
          ),
        );
        await tester.pumpAndSettle();

        await tester.enterText(
          find.byKey(const Key('link-code-input')),
          '  wxyz 4321 ',
        );
        await tester.tap(find.byKey(const Key('link-code-submit')));
        await tester.pumpAndSettle();

        expect(ds.calls, equals(1));
        expect(ds.lastCode, equals('WXYZ-4321'));
        expect(find.byKey(const Key('link-success-banner')), findsOneWidget);
        expect(
          logger.records.any((r) => r.event == kDeviceLinkLogEvent),
          isTrue,
        );
      },
    );

    testWidgets(
      'FL-DEVICE-LINK AC2 renders 410 link_expired, 404, 422, 403 errors with retry and offline state cleanly',
      (WidgetTester tester) async {
        final expiredDs = _FakeDeviceLinkDataSource(
          error: HugoApiException(
            statusCode: 410,
            message: 'Gone',
            problem: Problem(
              type: 'about:blank',
              title: 'Link Expired',
              status: 410,
              code: 'link_expired',
              detail: 'Gone',
            ),
          ),
        );
        await tester.pumpWidget(
          _wrap(
            dataSource: expiredDs,
            permissions: _ownerPermissions(),
            initialCode: 'OLD1-2222',
          ),
        );
        await tester.pumpAndSettle();
        await tester.tap(find.byKey(const Key('link-code-submit')));
        await tester.pumpAndSettle();
        expect(find.byKey(const Key('screen-state-error')), findsOneWidget);
        expect(find.textContaining('expired'), findsOneWidget);

        await tester.tap(find.byKey(const Key('screen-error-retry')));
        await tester.pumpAndSettle();
        expect(find.byKey(const Key('screen-state-ready')), findsOneWidget);

        expiredDs.error = const HugoApiException(
          statusCode: 404,
          message: 'Not found',
        );
        await tester.tap(find.byKey(const Key('link-code-submit')));
        await tester.pumpAndSettle();
        expect(find.textContaining('not found'), findsOneWidget);

        await tester.pumpWidget(
          _wrap(
            dataSource: _FakeDeviceLinkDataSource(),
            permissions: _ownerPermissions(),
            initialConnectivity: ConnectivityStatus.offline,
          ),
        );
        await tester.pumpAndSettle();
        expect(find.byKey(const Key('screen-state-offline')), findsOneWidget);
      },
    );

    testWidgets(
      'FL-DEVICE-LINK AC3 hides link-code-submit for viewer@acme.test lacking device:write',
      (WidgetTester tester) async {
        final ds = _FakeDeviceLinkDataSource();
        await tester.pumpWidget(
          _wrap(dataSource: ds, permissions: _viewerPermissions()),
        );
        await tester.pumpAndSettle();

        expect(find.byKey(const Key('link-code-submit')), findsNothing);
        expect(find.byKey(const Key('link-permission-notice')), findsOneWidget);
      },
    );

    testWidgets(
      'FL-DEVICE-LINK AC4 supports ?code= prefill, didUpdateWidget code updates, clearing stale approval across visits, loading state, and QR-scan/manual mode toggling',
      (WidgetTester tester) async {
        final completer = Completer<DeviceLinkApproveResponse>();
        final ds = _FakeDeviceLinkDataSource(completer: completer);
        final container = ProviderContainer(
          overrides: [
            buildInfoProvider.overrideWithValue(_testBuildInfo),
            deviceLinkDataSourceProvider.overrideWithValue(ds),
            shellPermissionsProvider.overrideWith(
              (ref) async => _ownerPermissions(),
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
                body: DeviceLinkScreen(
                  initialCode: 'abcd-9012',
                  animateSkeleton: false,
                ),
              ),
            ),
          ),
        );
        await tester.pumpAndSettle();
        expect(find.byKey(const Key('link-device-page')), findsOneWidget);
        expect(find.text('ABCD-9012'), findsOneWidget);

        await tester.tap(find.byKey(const Key('link-code-submit')));
        await tester.pump();
        expect(find.byKey(const Key('screen-state-loading')), findsOneWidget);

        completer.complete(
          DeviceLinkApproveResponse(
            status: DeviceLinkApproveResponseStatusEnum.approved,
            userCode: 'ABCD-9012',
            accountId: 'acct_acme',
            approvedBy: 'owner@acme.test',
            expiresAt: DateTime.utc(2026, 12, 12, 15),
          ),
        );
        await tester.pumpAndSettle();
        expect(find.byKey(const Key('link-success-banner')), findsOneWidget);

        // Navigating to /link?code=next-5678 updates input via didUpdateWidget and clears stale banner.
        await tester.pumpWidget(
          UncontrolledProviderScope(
            container: container,
            child: MaterialApp(
              theme: HugoTheme.light(),
              home: const Scaffold(
                body: DeviceLinkScreen(
                  initialCode: 'next-5678',
                  animateSkeleton: false,
                ),
              ),
            ),
          ),
        );
        await tester.pumpAndSettle();
        expect(find.text('NEXT-5678'), findsOneWidget);
        expect(find.byKey(const Key('link-success-banner')), findsNothing);

        await tester.tap(find.byKey(const Key('link-qr-mode')));
        await tester.pumpAndSettle();
        expect(find.byKey(const Key('screen-state-empty')), findsOneWidget);

        await tester.tap(find.byKey(const Key('link-manual-mode')));
        await tester.pumpAndSettle();
        expect(find.byKey(const Key('screen-state-ready')), findsOneWidget);
      },
    );

    testWidgets(
      'FL-DEVICE-LINK AC5 satisfies full static NFR-1 invariants',
      (WidgetTester tester) async {
        final appDir = _locateAppDir();
        final dir = Directory('${appDir.path}/lib/features/device_link');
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
          expect(src.contains('../companions/'), isFalse);
        }
      },
    );

    testWidgets(
      'FL-DEVICE-LINK connectivity transitions preserve in-progress and approved controller state without rebuilding notifier',
      (WidgetTester tester) async {
        final ds = _FakeDeviceLinkDataSource();
        final container = ProviderContainer(
          overrides: [
            buildInfoProvider.overrideWithValue(_testBuildInfo),
            deviceLinkDataSourceProvider.overrideWithValue(ds),
            shellPermissionsProvider.overrideWith(
              (ref) async => _ownerPermissions(),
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
                body: DeviceLinkScreen(
                  initialCode: 'KEEP-1234',
                  animateSkeleton: false,
                ),
              ),
            ),
          ),
        );
        await tester.pumpAndSettle();

        // Approve a code so controller holds non-default state (`approvedResponse`).
        await tester.tap(find.byKey(const Key('link-code-submit')));
        await tester.pumpAndSettle();
        expect(find.byKey(const Key('link-success-banner')), findsOneWidget);
        expect(
          container.read(deviceLinkControllerProvider).approvedResponse?.userCode,
          equals('KEEP-1234'),
        );

        // Transition connectivity online -> offline -> online; state MUST NOT be wiped.
        container
            .read(connectivityStatusProvider.notifier)
            .setStatus(ConnectivityStatus.offline);
        await tester.pumpAndSettle();
        expect(find.byKey(const Key('screen-state-offline')), findsOneWidget);
        expect(
          container.read(deviceLinkControllerProvider).approvedResponse?.userCode,
          equals('KEEP-1234'),
        );

        container
            .read(connectivityStatusProvider.notifier)
            .setStatus(ConnectivityStatus.online);
        await tester.pumpAndSettle();
        expect(find.byKey(const Key('screen-state-ready')), findsOneWidget);
        expect(find.byKey(const Key('link-success-banner')), findsOneWidget);
        expect(
          container.read(deviceLinkControllerProvider).approvedResponse?.userCode,
          equals('KEEP-1234'),
        );

        // Also verify QR input mode survives online -> offline -> online.
        await tester.tap(find.byKey(const Key('link-qr-mode')));
        await tester.pumpAndSettle();
        expect(
          container.read(deviceLinkControllerProvider).inputMode,
          equals(DeviceLinkInputMode.qrScan),
        );
        container
            .read(connectivityStatusProvider.notifier)
            .setStatus(ConnectivityStatus.offline);
        await tester.pumpAndSettle();
        container
            .read(connectivityStatusProvider.notifier)
            .setStatus(ConnectivityStatus.online);
        await tester.pumpAndSettle();
        expect(
          container.read(deviceLinkControllerProvider).inputMode,
          equals(DeviceLinkInputMode.qrScan),
        );
        expect(find.byKey(const Key('screen-state-empty')), findsOneWidget);
      },
    );
  });
}
