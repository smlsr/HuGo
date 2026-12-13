// Ticket: FL-LOGIN
import 'package:flutter/widgets.dart';
import 'package:flutter_riverpod/flutter_riverpod.dart';
import 'package:flutter_test/flutter_test.dart';
import 'package:hugo_api/hugo_api.dart';
import 'package:hugo_app/app/app.dart';
import 'package:hugo_app/app/auth_state.dart';
import 'package:hugo_app/app/version_footer.dart';
import 'package:hugo_app/data/data.dart';
import 'package:hugo_app/features/login/controller.dart';
import 'package:hugo_app/features/roster/controller.dart';
import 'package:hugo_app/platform/build_info.dart';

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
        accountId: 'acct_acme',
      ),
    );
    return LoginSessionOutcome(
      Session(
        sessionId: 'sess_owner',
        accessToken: 'tok_owner_acme',
        refreshToken: 'ref_owner_acme',
        accountId: 'acct_acme',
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
        accountId: 'acct_acme',
        acct: 'acct_acme',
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
        accountId: 'acct_acme',
      );
}

void main() {
  testWidgets(
    'FL-LOGIN integration: owner@acme.test signs in via SSO on /login and lands on / roster',
    (WidgetTester tester) async {
      tester.view.physicalSize = const Size(1280, 900);
      tester.view.devicePixelRatio = 1.0;
      addTearDown(() {
        tester.view.resetPhysicalSize();
        tester.view.resetDevicePixelRatio();
      });

      final tokenStore = InMemoryAuthTokenStore();
      addTearDown(tokenStore.dispose);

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
            loginAuthGatewayProvider.overrideWithValue(
              _SeedOwnerLoginGateway(tokenStore),
            ),
            loginAutoLoadProvidersProvider.overrideWithValue(false),
            rosterAutoLoadProvider.overrideWithValue(false),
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
                  'permissions': <String>['bot:read', 'bot:write', 'self:read'],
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
      expect(find.byKey(const Key('roster-new-bot')), findsOneWidget);
    },
  );
}
