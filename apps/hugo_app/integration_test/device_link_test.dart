// Ticket: FL-DEVICE-LINK
import 'dart:io';

import 'package:flutter_riverpod/flutter_riverpod.dart';
import 'package:flutter_test/flutter_test.dart';
import 'package:hugo_api/hugo_api.dart';
import 'package:hugo_app/app/app.dart';
import 'package:hugo_app/app/auth_state.dart';
import 'package:hugo_app/app/router.dart';
import 'package:hugo_app/app/version_footer.dart';
import 'package:hugo_app/data/data.dart';
import 'package:hugo_app/features/device_link/controller.dart';
import 'package:hugo_app/platform/build_info.dart';
import 'package:material_ui/material_ui.dart';

import 'live_harness.dart';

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

class _FakeIntegrationDeviceLinkDataSource implements DeviceLinkDataSource {
  String? approvedCode;

  @override
  Future<DeviceLinkApproveResponse> approveDeviceLink(
    DeviceLinkApproveRequest request, {
    String? idempotencyKey,
  }) async {
    approvedCode = request.userCode;
    return DeviceLinkApproveResponse(
      status: DeviceLinkApproveResponseStatusEnum.approved,
      userCode: request.userCode ?? '',
      accountId: 'acct_acme',
      approvedBy: 'owner@acme.test',
      expiresAt: DateTime.utc(2026, 12, 12, 15),
    );
  }
}

void main() {
  ensureIntegrationBinding();

  testWidgets(
    'FL-DEVICE-LINK integration: deep-link /link?code=QR77-8899 prefills code and approves inside HugoAppShell',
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
      final tokenStore = _isLiveStack
          ? createIntegrationTokenStore()
          : InMemoryAuthTokenStore(
              AuthSessionTokens(
                accessToken: Platform.environment['HUGO_ACCESS_TOKEN'] ?? 'tok_owner',
                accountId: Platform.environment['HUGO_ACCOUNT_ID'] ?? 'acct_acme',
              ),
            );
      addTearDown(tokenStore.dispose);
      final ds = _FakeIntegrationDeviceLinkDataSource();

      await tester.pumpWidget(
        ProviderScope(
          overrides: [
            buildInfoProvider.overrideWithValue(_buildInfo),
            authTokenStoreProvider.overrideWithValue(tokenStore),
            initialRouteLocationProvider.overrideWithValue(
              '${HugoRoutes.link}?code=qr77-8899',
            ),
            if (_isLiveStack)
              hugoEndpointProvider.overrideWith(
                () => _LiveEndpointController(Uri.parse(baseUrl)),
              )
            else ...[
              deviceLinkDataSourceProvider.overrideWithValue(ds),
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
                    'permissions': <String>['device:read', 'device:write'],
                  },
                ),
              ),
            ],
          ],
          child: const HugoApp(),
        ),
      );
      await tester.pumpAndSettle();
      await pumpUntilFound(
        tester,
        find.byKey(const Key('link-device-page')),
      );

      expect(find.byKey(const Key('link-device-page')), findsOneWidget);
      expect(find.text('QR77-8899'), findsOneWidget);

      if (!_isLiveStack) {
        await tester.tap(find.byKey(const Key('link-code-submit')));
        await tester.pumpAndSettle();

        expect(ds.approvedCode, equals('QR77-8899'));
        expect(find.byKey(const Key('link-success-banner')), findsOneWidget);
      }
    },
  );
}
