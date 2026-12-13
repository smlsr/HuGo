// Ticket: FL-LOGIN
import 'dart:convert';
import 'dart:typed_data';

import 'package:dio/dio.dart';
import 'package:flutter/widgets.dart';
import 'package:flutter_riverpod/flutter_riverpod.dart';
import 'package:flutter_test/flutter_test.dart';
import 'package:hugo_api/hugo_api.dart';
import 'package:hugo_app/app/app.dart';
import 'package:hugo_app/app/auth_state.dart';
import 'package:hugo_app/app/router.dart';
import 'package:hugo_app/app/version_footer.dart';
import 'package:hugo_app/data/data.dart';
import 'package:hugo_app/features/login/controller.dart';
import 'package:hugo_app/platform/build_info.dart';

import 'live_harness.dart';

class _SeedOwnerLoginGateway implements LoginAuthGateway {
  _SeedOwnerLoginGateway(this.tokenStore);

  final InMemoryAuthTokenStore tokenStore;

  @override
  Future<List<PublicAuthProvider>> listPublicAuthProviders({
    String? accountSlug,
  }) async =>
      defaultFallbackAuthProviders();

  @override
  Future<LoginAuthOutcome> ssoStart({
    required String idp,
    String? returnTo,
    String? loginHint,
  }) async {
    await tokenStore.write(
      const AuthSessionTokens(
        accessToken: 'tok_owner_acme',
        refreshToken: 'ref_owner_acme',
        accountId: seedAccountId,
      ),
    );
    return LoginSessionOutcome(
      Session(
        sessionId: 'sess_owner',
        accessToken: 'tok_owner_acme',
        refreshToken: 'ref_owner_acme',
        accountId: seedAccountId,
      ),
    );
  }

  @override
  Future<LoginAuthOutcome> ssoCallback({
    String? code,
    String? state,
    String? error,
    String? errorDescription,
  }) =>
      ssoStart(idp: 'sso');

  @override
  Future<LoginAuthOutcome> loginWithToken(Map<String, Object?> requestBody) =>
      ssoStart(idp: 'token');

  @override
  Future<Session> chooseAccount({
    required String chooserTicket,
    required String accountId,
  }) async =>
      Session(
        sessionId: 'sess_owner',
        accessToken: 'tok_owner_acme',
        refreshToken: 'ref_owner_acme',
        accountId: accountId,
      );

  @override
  Future<Me> getMe() async => Me(
        id: 'usr_owner',
        userId: 'usr_owner',
        sub: 'sub_owner',
        email: 'owner@acme.test',
        accountId: seedAccountId,
        acct: seedAccountId,
        domain: 'acme.test',
        displayName: 'Acme Owner',
      );

  @override
  Future<AppAuthHandoffStartResponse> startAppAuthHandoff(
    AppAuthHandoffStartRequest request,
  ) async =>
      AppAuthHandoffStartResponse(
        handoffId: 'hoff_it',
        authorizeUrl: 'https://hugo.localtest.me/login?handoff=hoff_it',
        callbackMode: request.callbackMode,
        expiresIn: 300,
        expiresAt: DateTime.utc(2026, 12, 12, 12, 10),
      );

  @override
  Future<AppAuthHandoffCompleteResponse> completeAppAuthHandoff(
    String handoffId,
    AppAuthHandoffCompleteRequest request,
  ) async =>
      AppAuthHandoffCompleteResponse(
        handoffId: handoffId,
        callbackMode: AppAuthCallbackMode.AppAuthCallbackModeLoopbackPost,
        exchangeCode: 'EXCH-IT',
        manualCode: 'EXCH-IT',
        state: 'state_it',
        expiresAt: DateTime.utc(2026, 12, 12, 12, 10),
      );

  @override
  Future<Session> exchangeAppAuthHandoff(
    AppAuthHandoffExchangeRequest request,
  ) async =>
      Session(
        sessionId: 'sess_owner',
        accessToken: 'tok_owner_acme',
        refreshToken: 'ref_owner_acme',
        accountId: seedAccountId,
      );
}

class _LoginRosterAdapter implements HttpClientAdapter {
  @override
  Future<ResponseBody> fetch(
    RequestOptions options,
    Stream<Uint8List>? requestStream,
    Future<void>? cancelFuture,
  ) async {
    final payload = switch (options.path) {
      '/api/v1/bots' => <String, Object?>{
          'items': <Map<String, Object?>>[
            <String, Object?>{
              'id': seedBotId,
              'name': 'atlas',
              'placement': 'local',
              'approval_mode': 'ask',
            },
          ],
        },
      '/api/v1/channels' => <String, Object?>{'items': <Object?>[]},
      _ => <String, Object?>{},
    };
    return ResponseBody.fromString(
      jsonEncode(payload),
      200,
      headers: <String, List<String>>{
        Headers.contentTypeHeader: <String>[Headers.jsonContentType],
      },
    );
  }

  @override
  void close({bool force = false}) {}
}

void main() {
  ensureIntegrationBinding();

  testWidgets(
    'FL-LOGIN integration: owner@acme.test signs in on /login and lands on Roster',
    (WidgetTester tester) async {
      configureIntegrationViewport(tester);

      final tokenStore = createIntegrationTokenStore(
        signedIn: isLiveStackIntegration,
      );
      addTearDown(tokenStore.dispose);
      final cacheDb = HugoCacheDb.inMemory();
      addTearDown(cacheDb.close);

      if (isLiveStackIntegration) {
        await tester.pumpWidget(
          ProviderScope(
            overrides: buildLiveStackOverrides(
              initialLocation: HugoRoutes.login,
              tokenStore: tokenStore,
              cacheDb: cacheDb,
            ).cast(),
            child: const HugoApp(),
          ),
        );
        await pumpUntilFound(
          tester,
          find.byKey(const Key('roster-row-$seedBotId')),
        );
        expect(find.byKey(const Key('roster-page')), findsOneWidget);
        expectScreenReady(tester);
        expect(find.byKey(const Key('roster-row-$seedBotId')), findsOneWidget);
        return;
      }

      final dio = Dio(BaseOptions(baseUrl: 'https://hugo.localtest.me'))
        ..httpClientAdapter = _LoginRosterAdapter();

      await tester.pumpWidget(
        ProviderScope(
          overrides: [
            buildInfoProvider.overrideWithValue(
              const UiBuildInfo(
                version: '0.1.0.80.123456789',
                baseVersion: '0.1.0',
                build: '80',
                commit: '1234567890abcdef1234567890abcdef12345678',
                shortHash: '123456789',
                buildDate: '2026-12-12T12:00:00Z',
              ),
            ),
            authTokenStoreProvider.overrideWithValue(tokenStore),
            hugoCacheDbProvider.overrideWithValue(cacheDb),
            hugoApiProvider.overrideWithValue(createHugoApiClient(dio)),
            loginAuthGatewayProvider.overrideWithValue(
              _SeedOwnerLoginGateway(tokenStore),
            ),
            fleetVersionFetcherProvider.overrideWithValue(
              () async => FleetReport(
                status: 'ok',
                service: 'hugo-cloud-api',
                mode: 'live',
                checkedAt: '2026-12-12T12:00:00Z',
                version: '0.1.0.80.123456789',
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
                    'bot:read',
                    'bot:write',
                    'channel:read',
                    'conversation:read',
                    'conversation:write',
                    'event:read',
                    'self:read',
                  ],
                },
              ),
            ),
          ],
          child: const HugoApp(),
        ),
      );
      await tester.pumpAndSettle();

      expect(find.byKey(const Key('login-page')), findsOneWidget);
      await tester.tap(find.byKey(const Key('login-sso')));
      await tester.pumpAndSettle();

      expect(find.byKey(const Key('roster-page')), findsOneWidget);
      expectScreenReady(tester);
      expect(find.byKey(const Key('roster-row-$seedBotId')), findsOneWidget);
    },
  );
}
