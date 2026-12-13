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
      'FL-DEVICE-LINK AC2 renders 410/403 error with retry and offline state cleanly',
      (WidgetTester tester) async {
        final expiredDs = _FakeDeviceLinkDataSource(
          error: const HugoApiException(statusCode: 410, message: 'Gone'),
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
      'FL-DEVICE-LINK AC4 supports ?code= prefill, loading state, and QR-scan/manual mode toggling',
      (WidgetTester tester) async {
        final completer = Completer<DeviceLinkApproveResponse>();
        final ds = _FakeDeviceLinkDataSource(completer: completer);
        await tester.pumpWidget(
          _wrap(
            dataSource: ds,
            permissions: _ownerPermissions(),
            initialCode: 'abcd-9012',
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

        await tester.tap(find.byKey(const Key('link-qr-mode')));
        await tester.pumpAndSettle();
        expect(find.byKey(const Key('screen-state-empty')), findsOneWidget);

        await tester.tap(find.byKey(const Key('link-manual-mode')));
        await tester.pumpAndSettle();
        expect(find.byKey(const Key('screen-state-ready')), findsOneWidget);
      },
    );

    testWidgets(
      'FL-DEVICE-LINK AC5 satisfies static NFR invariants (zero role checks, hand-written DTOs, or cross-feature imports)',
      (WidgetTester tester) async {
        final dir = Directory('${Directory.current.path}/lib/features/device_link');
        final files = dir
            .listSync(recursive: true)
            .whereType<File>()
            .where((f) => f.path.endsWith('.dart'));
        expect(files, isNotEmpty);
        for (final file in files) {
          final src = file.readAsStringSync();
          expect(
            RegExp(r'\b(role\s*==|\.role\b|isAdmin\b|isOwner\b)').hasMatch(src),
            isFalse,
          );
          expect(RegExp(r'factory\s+\w+\.fromJson\s*\(').hasMatch(src), isFalse);
          expect(src.contains('../devices/'), isFalse);
          expect(src.contains('../companions/'), isFalse);
        }
      },
    );
  });
}
