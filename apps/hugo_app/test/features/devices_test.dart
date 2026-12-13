// Ticket: FL-DEVICES
import 'dart:async';
import 'dart:io';

import 'package:flutter_riverpod/flutter_riverpod.dart';
import 'package:flutter_test/flutter_test.dart';
import 'package:hugo_api/events.gen.dart';
import 'package:hugo_api/hugo_api.dart';
import 'package:hugo_app/app/auth_state.dart';
import 'package:hugo_app/data/data.dart';
import 'package:hugo_app/features/devices/controller.dart';
import 'package:hugo_app/features/devices/screen.dart';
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
          'device:read',
          'device:write',
          'device:admin',
          'self:write',
        ],
      },
    );

ShellPermissions _viewerPermissions() => ShellPermissions.fromPayload(
      const <String, Object?>{
        'permissions': <String>['device:read'],
      },
    );

Device _sampleDevice({
  String id = 'dev_mac_1',
  String name = 'MacBook Pro — Alice',
  String kind = 'desktop',
  DateTime? lastSeenAt,
  DateTime? revokedAt,
  bool reauthRequired = false,
}) {
  return Device(
    id: id,
    name: name,
    kind: kind,
    version: '0.1.0.80.abcdef123',
    lastSeenAt: lastSeenAt ?? DateTime.now().toUtc(),
    revokedAt: revokedAt,
    createdAt: DateTime.utc(2026, 12, 1),
    endpointKind: NotificationEndpointKind.NotificationEndpointKindMacos,
    tokenClass: TokenClass.TokenClassCompanionDaemon,
    expiresAt: DateTime.utc(2027, 1, 15),
    reauthRequired: reauthRequired,
  );
}

class _FakeDevicesDataSource implements DevicesDataSource {
  _FakeDevicesDataSource({
    List<Device>? initial,
    List<ReauthRequest>? reauthRequests,
    this.loadError,
    this.loadCompleter,
    this.autoPollAfterApprove = true,
  })  : _devices = List<Device>.from(initial ?? <Device>[]),
        _reauthRequests =
            List<ReauthRequest>.from(reauthRequests ?? <ReauthRequest>[]);

  final List<Device> _devices;
  final List<ReauthRequest> _reauthRequests;
  Object? loadError;
  Object? approveError;
  Completer<List<Device>>? loadCompleter;
  bool autoPollAfterApprove;

  int listCalls = 0;
  int approveCalls = 0;
  int revokeCalls = 0;
  int reauthApproveCalls = 0;
  String? lastApprovedCode;

  @override
  Future<List<Device>> listDevices() async {
    listCalls++;
    if (loadCompleter != null) return loadCompleter!.future;
    if (loadError != null) throw loadError!;
    return List<Device>.unmodifiable(_devices);
  }

  @override
  Future<Device> getDevice(String deviceId) async =>
      _devices.firstWhere((d) => d.id == deviceId);

  @override
  Future<List<ReauthRequest>> listReauthRequests() async =>
      List<ReauthRequest>.unmodifiable(_reauthRequests);

  @override
  Future<DeviceLinkApproveResponse> approveDeviceLink(
    DeviceLinkApproveRequest request, {
    String? idempotencyKey,
  }) async {
    approveCalls++;
    if (approveError != null) throw approveError!;
    final code = request.userCode ?? '';
    lastApprovedCode = code;
    if (autoPollAfterApprove) {
      final linked = Device(
        id: 'dev_linked_$approveCalls',
        kind: request.kind ?? 'desktop',
        name: request.name ?? 'Linked Device ($code)',
        lastSeenAt: DateTime.now().toUtc(),
        createdAt: DateTime.utc(2026, 12, 12, 13),
        tokenClass: TokenClass.TokenClassCompanionDaemon,
      );
      _devices.insert(0, linked);
    }
    return DeviceLinkApproveResponse(
      status: DeviceLinkApproveResponseStatusEnum.approved,
      userCode: code,
      accountId: 'acct_acme',
      approvedBy: 'owner@acme.test',
      expiresAt: DateTime.utc(2026, 12, 12, 15),
    );
  }

  @override
  Future<Device> revokeDevice(
    String deviceId, {
    String? reason,
    String? idempotencyKey,
  }) async {
    revokeCalls++;
    final idx = _devices.indexWhere((d) => d.id == deviceId);
    final updated = _devices[idx].copyWith(
      revokedAt: DateTime.utc(2026, 12, 12, 14),
    );
    _devices[idx] = updated;
    return updated;
  }

  @override
  Future<ReauthRequestApproveResponse> approveReauthRequest(
    String requestId, {
    required ReauthDecision decision,
    String? idempotencyKey,
  }) async {
    reauthApproveCalls++;
    final idx = _reauthRequests.indexWhere((r) => r.id == requestId);
    final nextStatus = decision == ReauthDecision.ReauthDecisionApprove
        ? ReauthStatus.ReauthStatusApproved
        : ReauthStatus.ReauthStatusDenied;
    _reauthRequests[idx] = _reauthRequests[idx].copyWith(status: nextStatus);
    return ReauthRequestApproveResponse(
      id: requestId,
      status: nextStatus,
      tokenClass: _reauthRequests[idx].tokenClass,
      approvedAt: DateTime.utc(2026, 12, 12, 14),
      expiresAt: DateTime.utc(2027, 1, 15),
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
  required _FakeDevicesDataSource dataSource,
  required ShellPermissions permissions,
  Stream<HugoEvent>? events,
  MemoryHugoDataLogger? logger,
  ConnectivityStatus initialConnectivity = ConnectivityStatus.online,
}) {
  return ProviderScope(
    key: UniqueKey(),
    overrides: [
      buildInfoProvider.overrideWithValue(_testBuildInfo),
      devicesDataSourceProvider.overrideWithValue(dataSource),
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
      home: const Scaffold(
        body: DevicesScreen(animateSkeleton: false),
      ),
    ),
  );
}

void main() {
  group('FL-DEVICES (S16 Devices)', () {
    testWidgets(
      'FL-DEVICES AC1 activating device-approve reloads real linked devices and never synthesizes fake linked-<code_id> rows before pollDeviceLink',
      (WidgetTester tester) async {
        tester.view.physicalSize = const Size(1280, 900);
        tester.view.devicePixelRatio = 1.0;
        addTearDown(() {
          tester.view.resetPhysicalSize();
          tester.view.resetDevicePixelRatio();
        });

        // Case 1: Remote device has not polled yet -> confirmation banner only, no synthetic row.
        final pendingDs = _FakeDevicesDataSource(
          initial: <Device>[_sampleDevice()],
          autoPollAfterApprove: false,
        );
        await tester.pumpWidget(
          _wrap(dataSource: pendingDs, permissions: _ownerPermissions()),
        );
        await tester.pumpAndSettle();

        await tester.enterText(
          find.byKey(const Key('device-approve-code')),
          'WAIT-1234',
        );
        await tester.tap(find.byKey(const Key('device-approve')));
        await tester.pumpAndSettle();

        expect(pendingDs.approveCalls, equals(1));
        expect(find.byKey(const Key('device-row-linked-WAIT-1234')), findsNothing);
        expect(find.byKey(const Key('devices-feedback-banner')), findsOneWidget);
        expect(find.textContaining('waiting for the device'), findsOneWidget);

        // Case 2: Expired code (410 link_expired) renders helpful inline error.
        pendingDs.approveError = HugoApiException(
          statusCode: 410,
          message: 'Expired',
          problem: Problem(
            type: 'about:blank',
            title: 'Link Expired',
            status: 410,
            code: 'link_expired',
            detail: 'Expired',
          ),
        );
        await tester.enterText(
          find.byKey(const Key('device-approve-code')),
          'EXPD-9999',
        );
        await tester.tap(find.byKey(const Key('device-approve')));
        await tester.pumpAndSettle();
        expect(find.textContaining('Link code expired'), findsOneWidget);

        // Case 3: Remote device completed poll -> real device appears as Linked.
        final polledDs = _FakeDevicesDataSource(
          initial: <Device>[_sampleDevice()],
          autoPollAfterApprove: true,
        );
        await tester.pumpWidget(
          _wrap(dataSource: polledDs, permissions: _ownerPermissions()),
        );
        await tester.pumpAndSettle();

        await tester.enterText(
          find.byKey(const Key('device-approve-code')),
          'HUGO-7788',
        );
        await tester.tap(find.byKey(const Key('device-approve')));
        await tester.pumpAndSettle();

        expect(polledDs.approveCalls, equals(1));
        expect(polledDs.lastApprovedCode, equals('HUGO-7788'));
        expect(find.byKey(const Key('device-row-dev_linked_1')), findsOneWidget);
        expect(find.text('Linked'), findsWidgets);
      },
    );

    testWidgets(
      'FL-DEVICES AC2 activating device-revoke revokes device after confirmation and shows Revoked status',
      (WidgetTester tester) async {
        tester.view.physicalSize = const Size(1280, 900);
        tester.view.devicePixelRatio = 1.0;
        addTearDown(() {
          tester.view.resetPhysicalSize();
          tester.view.resetDevicePixelRatio();
        });

        final ds = _FakeDevicesDataSource(
          initial: <Device>[_sampleDevice()],
        );
        await tester.pumpWidget(
          _wrap(dataSource: ds, permissions: _ownerPermissions()),
        );
        await tester.pumpAndSettle();

        await tester.tap(find.byKey(const Key('device-revoke')));
        await tester.pumpAndSettle();
        await tester.tap(find.byKey(const Key('device-revoke-confirm')));
        await tester.pumpAndSettle();

        expect(ds.revokeCalls, equals(1));
        expect(find.text('Revoked'), findsWidgets);
      },
    );

    testWidgets(
      'FL-DEVICES AC3 renders error with retry recovery and offline fallback with online auto-reload',
      (WidgetTester tester) async {
        tester.view.physicalSize = const Size(1280, 900);
        tester.view.devicePixelRatio = 1.0;
        addTearDown(() {
          tester.view.resetPhysicalSize();
          tester.view.resetDevicePixelRatio();
        });

        final errorDs = _FakeDevicesDataSource(
          initial: <Device>[_sampleDevice()],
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

        errorDs.loadError = null;
        await tester.tap(find.byKey(const Key('screen-error-retry')));
        await tester.pumpAndSettle();
        expect(find.byKey(const Key('screen-state-ready')), findsOneWidget);
        expect(find.textContaining('companion_daemon'), findsWidgets);

        final offlineDs = _FakeDevicesDataSource(
          initial: <Device>[_sampleDevice()],
        );
        final container = ProviderContainer(
          overrides: [
            buildInfoProvider.overrideWithValue(_testBuildInfo),
            devicesDataSourceProvider.overrideWithValue(offlineDs),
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
                body: DevicesScreen(animateSkeleton: false),
              ),
            ),
          ),
        );
        await tester.pumpAndSettle();
        expect(find.byKey(const Key('screen-state-offline')), findsOneWidget);
        expect(offlineDs.listCalls, equals(0));

        container
            .read(connectivityStatusProvider.notifier)
            .setStatus(ConnectivityStatus.online);
        await tester.pumpAndSettle();
        expect(offlineDs.listCalls, greaterThanOrEqualTo(1));
        expect(find.byKey(const Key('screen-state-ready')), findsOneWidget);
      },
    );

    testWidgets(
      'FL-DEVICES AC4 hides actions viewer@acme.test lacks in getMyPermissions',
      (WidgetTester tester) async {
        tester.view.physicalSize = const Size(390, 844);
        tester.view.devicePixelRatio = 1.0;
        addTearDown(() {
          tester.view.resetPhysicalSize();
          tester.view.resetDevicePixelRatio();
        });

        final ds = _FakeDevicesDataSource(
          initial: <Device>[_sampleDevice()],
        );
        await tester.pumpWidget(
          _wrap(dataSource: ds, permissions: _viewerPermissions()),
        );
        await tester.pumpAndSettle();

        expect(find.byKey(const Key('screen-state-ready')), findsOneWidget);
        expect(find.byKey(const Key('device-approve')), findsNothing);
        expect(find.byKey(const Key('device-revoke')), findsNothing);
      },
    );

    testWidgets(
      'FL-DEVICES AC5 approves CR-017 re-auth requests, handles live DeviceRevokedEvent, and emits fl.fl_devices logs',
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

        final ds = _FakeDevicesDataSource(
          initial: <Device>[
            _sampleDevice(id: 'dev_host_1', name: 'Build Runner'),
            _sampleDevice(
              id: 'dev_host_2',
              name: 'Laptop Two',
              reauthRequired: true,
            ),
          ],
          reauthRequests: <ReauthRequest>[
            ReauthRequest(
              id: 'reauth_42',
              tokenClass: TokenClass.TokenClassCompanionDaemon,
              deviceId: 'dev_host_2',
              deviceName: 'Laptop Two',
              status: ReauthStatus.ReauthStatusPending,
              reason: 'Headless daemon token expired',
              createdAt: DateTime.utc(2026, 12, 12, 11),
              expiresAt: DateTime.utc(2026, 12, 12, 15),
            ),
          ],
        );

        await tester.pumpWidget(
          _wrap(
            dataSource: ds,
            permissions: _ownerPermissions(),
            events: eventsController.stream,
            logger: logger,
          ),
        );
        await tester.pumpAndSettle();

        await tester.tap(find.byKey(const Key('device-reauth-approve-reauth_42')));
        await tester.pumpAndSettle();
        expect(ds.reauthApproveCalls, equals(1));

        eventsController.add(
          DeviceRevokedEvent(
            accountId: 'acct_acme',
            deviceId: 'dev_host_1',
            seq: 2,
            fence: 1,
            at: DateTime.utc(2026, 12, 12, 14, 1),
            data: const DeviceRevokedData(deviceId: 'dev_host_1'),
          ),
        );
        await tester.pumpAndSettle();
        expect(find.text('Revoked'), findsWidgets);

        expect(
          logger.records.any((r) => r.event == kDevicesLogEvent),
          isTrue,
        );
      },
    );

    testWidgets(
      'FL-DEVICES AC6 renders loading and empty states cleanly and satisfies full static NFR-1 invariants',
      (WidgetTester tester) async {
        final completer = Completer<List<Device>>();
        final loadingDs = _FakeDevicesDataSource(
          loadCompleter: completer,
          autoPollAfterApprove: false,
        );
        await tester.pumpWidget(
          _wrap(dataSource: loadingDs, permissions: _ownerPermissions()),
        );
        await tester.pump();
        expect(find.byKey(const Key('devices-page')), findsOneWidget);
        expect(find.byKey(const Key('screen-state-loading')), findsOneWidget);

        completer.complete(const <Device>[]);
        await tester.pumpAndSettle();
        expect(find.byKey(const Key('screen-state-empty')), findsOneWidget);
        expect(find.byKey(const Key('device-approve')), findsOneWidget);

        // Approving while empty before remote poll surfaces confirmation banner cleanly.
        await tester.enterText(
          find.byKey(const Key('device-approve-code')),
          'INIT-4455',
        );
        await tester.tap(find.byKey(const Key('device-approve')));
        await tester.pumpAndSettle();
        expect(find.byKey(const Key('devices-feedback-banner')), findsOneWidget);
        expect(find.byKey(const Key('device-row-linked-INIT-4455')), findsNothing);

        final appDir = _locateAppDir();
        final dir = Directory('${appDir.path}/lib/features/devices');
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
          expect(src.contains('../companions/'), isFalse);
          expect(src.contains('../models/'), isFalse);
          expect(src.contains('../memory/'), isFalse);
        }
      },
    );

    testWidgets(
      'FL-DEVICES manual Refresh recovers from transient offline error and restores connectivityStatusProvider to online',
      (WidgetTester tester) async {
        tester.view.physicalSize = const Size(1280, 900);
        tester.view.devicePixelRatio = 1.0;
        addTearDown(() {
          tester.view.resetPhysicalSize();
          tester.view.resetDevicePixelRatio();
        });

        final ds = _FakeDevicesDataSource(
          initial: <Device>[_sampleDevice()],
          loadError: const HugoApiException(
            message: 'network unreachable',
            isOffline: true,
          ),
        );
        final container = ProviderContainer(
          overrides: [
            buildInfoProvider.overrideWithValue(_testBuildInfo),
            devicesDataSourceProvider.overrideWithValue(ds),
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
                body: DevicesScreen(animateSkeleton: false),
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
