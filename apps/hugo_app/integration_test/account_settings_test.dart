// Ticket: FL-ACCOUNT-SETTINGS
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
import 'package:hugo_app/features/account_settings/account_settings.dart';
import 'package:hugo_app/platform/build_info.dart';
import 'package:hugo_ui/hugo_ui.dart';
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

class _SettingsWireAdapter implements HttpClientAdapter {
  _SettingsWireAdapter({this.endpointsReturn501 = false});

  final bool endpointsReturn501;
  bool pushRegistered = false;
  bool loggedOut = false;
  final List<String> registeredTokens = <String>[];

  @override
  Future<ResponseBody> fetch(
    RequestOptions options,
    Stream<Uint8List>? requestStream,
    Future<void>? cancelFuture,
  ) async {
    final path = options.uri.path;
    final method = options.method.toUpperCase();

    if (method == 'GET' && path == '/api/v1/me') {
      final me = Me(
        id: 'usr_owner',
        userId: 'usr_owner',
        sub: 'user:usr_owner',
        email: 'owner@acme.test',
        displayName: 'Acme Owner',
        accountId: 'acct_acme',
        accountSlug: 'acme',
        acct: 'acct_acme',
        domain: 'acct:acct_acme',
      );
      return _json(200, me.toJson());
    }

    if (method == 'GET' && path == '/api/v1/accounts/acct_acme') {
      final acct = Account(
        id: 'acct_acme',
        name: 'Acme Corp',
        slug: 'acme',
        planId: 'plan_team',
        status: AccountStatusEnum.active,
      );
      return _json(200, acct.toJson());
    }

    if (method == 'GET' && path == '/api/v1/me/profile') {
      final profile = UserProfile(
        userId: 'usr_owner',
        email: 'owner@acme.test',
        displayName: 'Acme Owner',
        locale: 'en-US',
        timezone: 'America/New_York',
        updatedAt: DateTime.utc(2026, 12, 12, 10, 0),
      );
      return _json(200, profile.toJson());
    }

    if (method == 'GET' && path == '/api/v1/notifications/endpoints') {
      if (endpointsReturn501) {
        return _json(501, <String, Object?>{
          'title': 'Not Implemented',
          'status': 501,
          'detail': 'CAP-NOTIFY-UNIVERSAL planned',
        });
      }
      final list = NotificationEndpointList(
        items: <NotificationEndpoint>[
          NotificationEndpoint(
            deviceId: 'dev_web_01',
            endpointKind: resolveEndpointKind(),
            deviceName: 'Owner Workstation',
            appVersion: _buildInfo.version,
            eligibleForNotifications: true,
            pushRegistered: pushRegistered,
            pushTokenId: pushRegistered ? 'ptok_01' : null,
          ),
        ],
      );
      return _json(200, list.toJson());
    }

    if (method == 'POST' && path == '/api/v1/push/tokens') {
      final raw = options.data;
      final body = raw is String && raw.isNotEmpty
          ? jsonDecode(raw) as Map<String, dynamic>
          : (raw is Map<String, dynamic> ? raw : <String, dynamic>{});
      if (body['token'] is String) {
        registeredTokens.add(body['token'] as String);
      }
      pushRegistered = true;
      final token = PushToken(
        id: 'ptok_01',
        userId: 'usr_owner',
        platform: PushTokenPlatformEnum.web,
        endpointKind: resolveEndpointKind(),
        deviceName: 'Owner Workstation',
        createdAt: DateTime.utc(2026, 12, 12, 12, 0),
      );
      return _json(201, token.toJson());
    }

    if (method == 'DELETE' && path.startsWith('/api/v1/push/tokens/')) {
      pushRegistered = false;
      return ResponseBody.fromString('', 204);
    }

    if (method == 'POST' && path == '/api/v1/auth/logout') {
      loggedOut = true;
      return ResponseBody.fromString('', 204);
    }

    return ResponseBody.fromString('{}', 404);
  }

  ResponseBody _json(int status, Map<String, Object?> payload) =>
      ResponseBody.fromString(
        jsonEncode(payload),
        status,
        headers: const <String, List<String>>{
          Headers.contentTypeHeader: <String>[Headers.jsonContentType],
        },
      );

  @override
  void close({bool force = false}) {}
}

void registerAccountSettingsIntegrationTests({Uri? liveBaseUrl}) {
  testWidgets(
    'FL-ACCOUNT-SETTINGS integration: /settings toggles theme, registers push (including 501 endpoints fallback), opens About dialog, and signs out to /login',
    (WidgetTester tester) async {
      tester.view.physicalSize = const Size(1280, 800);
      tester.view.devicePixelRatio = 1.0;
      addTearDown(tester.view.resetPhysicalSize);
      addTearDown(tester.view.resetDevicePixelRatio);

      final resolvedLive = _resolveLiveBaseUrl(liveBaseUrl);
      if (resolvedLive != null) {
        final accessToken = Platform.environment['HUGO_ACCESS_TOKEN'] ?? '';
        final refreshToken = Platform.environment['HUGO_REFRESH_TOKEN'] ?? '';
        final accountId = Platform.environment['HUGO_ACCOUNT_ID'] ?? 'acct_acme';
        final tokenStore = InMemoryAuthTokenStore(
          accessToken.isNotEmpty
              ? AuthSessionTokens(
                  accessToken: accessToken,
                  refreshToken: refreshToken,
                  accountId: accountId,
                )
              : null,
        );
        addTearDown(tokenStore.dispose);
        final dio = Dio(
          BaseOptions(
            baseUrl: resolvedLive.toString(),
            headers: <String, Object?>{
              if (accessToken.isNotEmpty) 'Authorization': 'Bearer $accessToken',
              if (accountId.isNotEmpty) 'X-Hugo-Account': accountId,
            },
          ),
        );
        final api = HugoApi(dio: dio);

        await tester.pumpWidget(
          ProviderScope(
            overrides: [
              authTokenStoreProvider.overrideWithValue(tokenStore),
              hugoApiProvider.overrideWithValue(api),
              initialRouteLocationProvider
                  .overrideWithValue(HugoRoutes.settings),
            ],
            child: const HugoApp(),
          ),
        );
        await tester.pumpAndSettle();
        expect(find.byKey(const Key('settings-page')), findsOneWidget);
        return;
      }

      final wire = _SettingsWireAdapter(endpointsReturn501: true);
      final dio = Dio(BaseOptions(baseUrl: 'https://hugo.localtest.me'))
        ..httpClientAdapter = wire;
      final api = HugoApi(dio: dio);

      final tokenStore = InMemoryAuthTokenStore(
        const AuthSessionTokens(
          accessToken: 'tok_int_settings',
          refreshToken: 'ref_int_settings',
          accountId: 'acct_acme',
        ),
      );
      addTearDown(tokenStore.dispose);

      await tester.pumpWidget(
        ProviderScope(
          overrides: [
            buildInfoProvider.overrideWithValue(_buildInfo),
            authTokenStoreProvider.overrideWithValue(tokenStore),
            hugoApiProvider.overrideWithValue(api),
            initialRouteLocationProvider.overrideWithValue(HugoRoutes.settings),
            fleetVersionCheckIntervalProvider.overrideWithValue(Duration.zero),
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
              (ref) async => ShellPermissions.fromPairs(
                const <PermissionRequirement>[
                  PermissionRequirement('self', 'read'),
                  PermissionRequirement('self', 'write'),
                  PermissionRequirement('account', 'read'),
                ],
              ),
            ),
          ],
          child: const HugoApp(),
        ),
      );
      await tester.pumpAndSettle();

      expect(find.byKey(const Key('settings-page')), findsOneWidget);
      expect(find.text('owner@acme.test'), findsOneWidget);

      final container = ProviderScope.containerOf(
        tester.element(find.byType(HugoApp)),
      );
      expect(container.read(appThemeModeProvider), HugoThemeMode.dark);
      await tester.tap(find.byKey(const Key('settings-theme')));
      await tester.pumpAndSettle();
      expect(container.read(appThemeModeProvider), HugoThemeMode.light);

      // Register push when /notifications/endpoints returns 501; reload must
      // preserve enabled state via localPushTokenIdStoreProvider.
      await tester.ensureVisible(find.byKey(const Key('settings-push-toggle')));
      await tester.tap(find.byKey(const Key('settings-push-toggle')));
      await tester.pumpAndSettle();
      expect(wire.pushRegistered, isTrue);
      final reloadFuture =
          container.read(accountSettingsControllerProvider.notifier).load();
      await tester.pumpAndSettle();
      await reloadFuture;
      expect(
        container.read(accountSettingsControllerProvider).pushEnabled,
        isTrue,
      );

      await tester.ensureVisible(find.byKey(const Key('settings-about-open')));
      await tester.tap(find.byKey(const Key('settings-about-open')));
      await tester.pumpAndSettle();
      expect(find.byKey(const Key('about-dialog')), findsOneWidget);
      await tester.tap(find.byKey(const Key('about-dialog-close')));
      await tester.pumpAndSettle();

      await tester.ensureVisible(find.byKey(const Key('settings-logout')));
      await tester.tap(find.byKey(const Key('settings-logout')));
      await tester.pumpAndSettle();
      expect(wire.loggedOut, isTrue);
      expect(find.byKey(const Key('login-page')), findsOneWidget);
      expect(container.read(accountSettingsControllerProvider).me, isNull);
    },
  );
}

void main() {
  IntegrationTestWidgetsFlutterBinding.ensureInitialized();
  registerAccountSettingsIntegrationTests();
}
