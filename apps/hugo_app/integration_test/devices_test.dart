// Ticket: FL-DEVICES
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
import 'package:hugo_app/features/devices/controller.dart';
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

class _FakeIntegrationDevicesDataSource implements DevicesDataSource {
  final List<Device> _devices = <Device>[
    Device(
      id: 'dev_int_1',
      name: 'Acme Workstation',
      kind: 'desktop',
      tokenClass: TokenClass.TokenClassInteractiveApp,
      lastSeenAt: DateTime.now().toUtc(),
      createdAt: DateTime.utc(2026, 12, 1),
    ),
  ];

  @override
  Future<List<Device>> listDevices() async =>
      List<Device>.unmodifiable(_devices);

  @override
  Future<Device> getDevice(String deviceId) async =>
      _devices.firstWhere((d) => d.id == deviceId);

  @override
  Future<List<ReauthRequest>> listReauthRequests() async =>
      const <ReauthRequest>[];

  @override
  Future<DeviceLinkApproveResponse> approveDeviceLink(
    DeviceLinkApproveRequest request, {
    String? idempotencyKey,
  }) async {
    final code = request.userCode ?? '';
    _devices.insert(
      0,
      Device(
        id: 'dev_int_2',
        name: 'Linked ($code)',
        kind: 'desktop',
        lastSeenAt: DateTime.now().toUtc(),
        createdAt: DateTime.utc(2026, 12, 12),
      ),
    );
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
    final i = _devices.indexWhere((d) => d.id == deviceId);
    _devices[i] = _devices[i].copyWith(revokedAt: DateTime.utc(2026, 12, 12));
    return _devices[i];
  }

  @override
  Future<ReauthRequestApproveResponse> approveReauthRequest(
    String requestId, {
    required ReauthDecision decision,
    String? idempotencyKey,
  }) async =>
      ReauthRequestApproveResponse(
        id: requestId,
        status: ReauthStatus.ReauthStatusApproved,
        tokenClass: TokenClass.TokenClassCompanionDaemon,
        expiresAt: DateTime.utc(2027, 1, 1),
      );
}

void main() {
  IntegrationTestWidgetsFlutterBinding.ensureInitialized();

  testWidgets(
    'FL-DEVICES integration: signed-in owner loads /devices, approves a link code, and revokes a device inside HugoAppShell',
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
            initialRouteLocationProvider.overrideWithValue(HugoRoutes.devices),
            if (_isLiveStack)
              hugoEndpointProvider.overrideWith(
                () => _LiveEndpointController(Uri.parse(baseUrl)),
              )
            else ...[
              devicesDataSourceProvider.overrideWithValue(
                _FakeIntegrationDevicesDataSource(),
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
                      'device:read',
                      'device:write',
                      'device:admin',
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

      expect(find.byKey(const Key('devices-page')), findsOneWidget);

      if (!_isLiveStack) {
        expect(find.text('Acme Workstation'), findsWidgets);

        await tester.enterText(
          find.byKey(const Key('device-approve-code')),
          'ACME-1234',
        );
        await tester.tap(find.byKey(const Key('device-approve')));
        await tester.pumpAndSettle();
        expect(find.text('Linked'), findsWidgets);

        await tester.tap(find.byKey(const Key('device-revoke')));
        await tester.pumpAndSettle();
        await tester.tap(find.byKey(const Key('device-revoke-confirm')));
        await tester.pumpAndSettle();
        expect(find.text('Revoked'), findsWidgets);
      }
    },
  );
}
