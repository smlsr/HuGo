// Ticket: CAP-VAULT-FL
import 'dart:async';
import 'dart:convert';
import 'dart:io';
import 'dart:typed_data';

import 'package:dio/dio.dart';
import 'package:flutter_riverpod/flutter_riverpod.dart';
import 'package:flutter_test/flutter_test.dart';
import 'package:hugo_api/events.gen.dart';
import 'package:hugo_api/hugo_api.dart';
import 'package:hugo_app/app/app.dart';
import 'package:hugo_app/app/auth_state.dart';
import 'package:hugo_app/app/router.dart';
import 'package:hugo_app/app/version_footer.dart';
import 'package:hugo_app/data/data.dart';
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

class _CredentialsWireAdapter implements HttpClientAdapter {
  final List<Credential> items = <Credential>[];
  final List<String> seenPaths = <String>[];
  Map<String, dynamic>? lastRotatePayload;

  @override
  Future<ResponseBody> fetch(
    RequestOptions options,
    Stream<Uint8List>? requestStream,
    Future<void>? cancelFuture,
  ) async {
    final path = options.uri.path;
    final method = options.method.toUpperCase();
    seenPaths.add('$method $path');

    final rawBody = options.data;
    final Map<String, dynamic> bodyMap = rawBody is String && rawBody.isNotEmpty
        ? jsonDecode(rawBody) as Map<String, dynamic>
        : (rawBody is Map<String, dynamic> ? rawBody : <String, dynamic>{});

    if (method == 'GET' && path == '/api/v1/credentials') {
      return _json(200, CredentialList(items: items).toJson());
    }

    if (method == 'POST' && path == '/api/v1/credentials') {
      final created = Credential(
        id: 'cred_int_${items.length + 1}',
        scope: CredentialScope.account,
        ownerUserId: 'usr_owner',
        kind: CredentialKind.login,
        name: bodyMap['name']?.toString() ?? 'Vault Entry',
        sitePatterns: ((bodyMap['site_patterns'] as List<dynamic>?) ??
                const <dynamic>[])
            .map((e) => e.toString())
            .toList(),
        usernameHint: bodyMap['username_hint']?.toString(),
        keyVersion: 'kek-v1',
        allowedTools: const <String>['browser.fill'],
        allowedBotIds: const <String>[],
        createdBy: 'usr_owner',
        version: 1,
        createdAt: DateTime.utc(2026, 12, 12, 12, 0),
      );
      items.add(created);
      return _json(201, created.toJson());
    }

    if (method == 'POST' && path.endsWith('/rotate')) {
      lastRotatePayload = bodyMap['payload'] is Map
          ? Map<String, dynamic>.from(bodyMap['payload'] as Map)
          : null;
      final segments = path.split('/');
      final id = segments[segments.length - 2];
      final idx = items.indexWhere((c) => c.id == id);
      items[idx] = items[idx].copyWith(
        version: items[idx].version + 1,
        rotatedAt: DateTime.utc(2026, 12, 12, 12, 10),
      );
      return _json(200, items[idx].toJson());
    }

    if (method == 'PUT' && path.endsWith('/grants')) {
      final segments = path.split('/');
      final id = segments[segments.length - 2];
      final idx = items.indexWhere((c) => c.id == id);
      final botIds = ((bodyMap['allowed_bot_ids'] as List<dynamic>?) ??
              const <dynamic>[])
          .map((e) => e.toString())
          .toList();
      items[idx] = items[idx].copyWith(
        allowedBotIds: botIds,
        version: items[idx].version + 1,
      );
      return _json(200, items[idx].toJson());
    }

    if (method == 'DELETE' && path.startsWith('/api/v1/credentials/')) {
      final id = path.split('/').last;
      final idx = items.indexWhere((c) => c.id == id);
      items[idx] = items[idx].copyWith(
        revokedAt: DateTime.utc(2026, 12, 12, 12, 20),
      );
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

void registerCredentialsIntegrationTests({Uri? liveBaseUrl}) {
  testWidgets(
    'CAP-VAULT-FL integration: /credentials creates, rotates (preserving login username), grants, and revokes via real CredentialsApi with zero plaintext leak',
    (WidgetTester tester) async {
      const initialSecret = 'IntVault-Secret-ZeroLeak-001!';
      const rotatedSecret = 'IntVault-Rotated-ZeroLeak-002!';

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
                  .overrideWithValue(HugoRoutes.credentials),
            ],
            child: const HugoApp(),
          ),
        );
        await tester.pumpAndSettle();
        expect(find.byKey(const Key('credentials-page')), findsOneWidget);
        return;
      }

      final wire = _CredentialsWireAdapter();
      final dio = Dio(BaseOptions(baseUrl: 'https://hugo.localtest.me'))
        ..httpClientAdapter = wire;
      final api = HugoApi(dio: dio);

      final tokenStore = InMemoryAuthTokenStore(
        const AuthSessionTokens(
          accessToken: 'tok_int_vault',
          refreshToken: 'ref_int_vault',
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
            initialRouteLocationProvider.overrideWithValue(
              HugoRoutes.credentials,
            ),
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
                  PermissionRequirement('credential', 'read'),
                  PermissionRequirement('credential', 'write'),
                  PermissionRequirement('credential', 'admin'),
                  PermissionRequirement('self', 'read'),
                ],
              ),
            ),
            allEventsProvider.overrideWith(
              (ref) => const Stream<HugoEvent>.empty(),
            ),
          ],
          child: const HugoApp(),
        ),
      );
      await tester.pumpAndSettle();

      expect(find.byKey(const Key('credentials-page')), findsOneWidget);

      await tester.tap(find.byKey(const Key('credential-new')));
      await tester.pumpAndSettle();
      await tester.enterText(
        find.byKey(const Key('credential-name-input')),
        'Acme Billing Portal',
      );
      await tester.enterText(
        find.byKey(const Key('credential-sites-input')),
        'https://billing.acme.test/*',
      );
      await tester.enterText(
        find.byKey(const Key('credential-username-input')),
        'billing@acme.test',
      );
      await tester.enterText(
        find.byKey(const Key('credential-secret-input')),
        initialSecret,
      );
      await tester.tap(find.byKey(const Key('credential-save')));
      await tester.pumpAndSettle();

      expect(find.text('Acme Billing Portal'), findsWidgets);
      expect(find.textContaining(initialSecret), findsNothing);

      await tester.ensureVisible(
        find.byKey(const Key('credential-rotate-secret-input')),
      );
      await tester.enterText(
        find.byKey(const Key('credential-rotate-secret-input')),
        rotatedSecret,
      );
      await tester.tap(find.byKey(const Key('credential-rotate')));
      await tester.pumpAndSettle();

      expect(find.textContaining(rotatedSecret), findsNothing);
      expect(wire.lastRotatePayload?['username'], 'billing@acme.test');
      expect(wire.lastRotatePayload?['password'], rotatedSecret);
      expect(
        wire.seenPaths.any(
          (p) => p == 'POST /api/v1/credentials/cred_int_1/rotate',
        ),
        isTrue,
      );

      await tester.ensureVisible(
        find.byKey(const Key('credential-grants-input')),
      );
      await tester.enterText(
        find.byKey(const Key('credential-grants-input')),
        'bot_atlas',
      );
      await tester.tap(find.byKey(const Key('credential-grants-save')));
      await tester.pumpAndSettle();
      expect(
        wire.seenPaths.any(
          (p) => p == 'PUT /api/v1/credentials/cred_int_1/grants',
        ),
        isTrue,
      );

      await tester.ensureVisible(find.byKey(const Key('credential-revoke')));
      await tester.tap(find.byKey(const Key('credential-revoke')));
      await tester.pumpAndSettle();
      await tester.tap(find.byKey(const Key('credential-revoke-confirm')));
      await tester.pumpAndSettle();

      expect(
        wire.seenPaths.any((p) => p == 'DELETE /api/v1/credentials/cred_int_1'),
        isTrue,
      );
      expect(find.byKey(const Key('credential-revoke')), findsNothing);
    },
  );
}

void main() {
  IntegrationTestWidgetsFlutterBinding.ensureInitialized();
  registerCredentialsIntegrationTests();
}
