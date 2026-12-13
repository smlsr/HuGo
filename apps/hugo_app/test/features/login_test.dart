// Ticket: FL-LOGIN
import 'dart:async';
import 'dart:convert';
import 'dart:io';
import 'dart:typed_data';

import 'package:dio/dio.dart';
import 'package:flutter_riverpod/flutter_riverpod.dart';
import 'package:flutter_test/flutter_test.dart';
import 'package:hugo_api/hugo_api.dart';
import 'package:hugo_app/app/screen_state.dart';
import 'package:hugo_app/data/data.dart';
import 'package:hugo_app/features/auth_loopback/loopback_server.dart';
import 'package:hugo_app/features/auth_loopback/pkce.dart';
import 'package:hugo_app/features/login/browser_urls.dart';
import 'package:hugo_app/features/login/controller.dart';
import 'package:hugo_app/features/login/screen.dart';
import 'package:hugo_ui/hugo_ui.dart';
import 'package:material_ui/material_ui.dart';

class _LoginStubAdapter implements HttpClientAdapter {
  _LoginStubAdapter(this._handler);

  final ResponseBody Function(RequestOptions options) _handler;
  final List<RequestOptions> requests = <RequestOptions>[];

  @override
  Future<ResponseBody> fetch(
    RequestOptions options,
    Stream<Uint8List>? requestStream,
    Future<void>? cancelFuture,
  ) async {
    requests.add(options);
    return _handler(options);
  }

  @override
  void close({bool force = false}) {}
}

Future<String> _rawLoopbackHttp({
  required int port,
  required String method,
  required String path,
  Map<String, String> headers = const <String, String>{},
  String body = '',
}) async {
  final socket = await Socket.connect(InternetAddress.loopbackIPv4, port);
  final bodyBytes = utf8.encode(body);
  final buf = StringBuffer()
    ..write('$method $path HTTP/1.1\r\n')
    ..write('Host: 127.0.0.1:$port\r\n')
    ..write('Connection: close\r\n');
  for (final entry in headers.entries) {
    buf.write('${entry.key}: ${entry.value}\r\n');
  }
  if (bodyBytes.isNotEmpty) {
    buf.write('Content-Length: ${bodyBytes.length}\r\n');
  }
  buf.write('\r\n');
  socket.add(utf8.encode(buf.toString()));
  if (bodyBytes.isNotEmpty) {
    socket.add(bodyBytes);
  }
  await socket.flush();
  final raw = await utf8.decoder.bind(socket).join();
  await socket.close();
  return raw;
}

class _FakeLoginAuthGateway implements LoginAuthGateway {
  _FakeLoginAuthGateway(this.tokenStore);

  final InMemoryAuthTokenStore tokenStore;

  List<PublicAuthProvider> providers = <PublicAuthProvider>[
    PublicAuthProvider(
      idp: 'okta',
      displayName: 'Continue with Okta',
      providerPreset: OidcProviderPreset.OidcProviderPresetOkta,
      jitProvision: false,
      startUrl: '/api/v1/auth/sso/start?idp=okta',
    ),
    PublicAuthProvider(
      idp: 'google',
      displayName: 'Sign in with Google',
      providerPreset: OidcProviderPreset.OidcProviderPresetGoogle,
      jitProvision: true,
      startUrl: '/api/v1/auth/sso/start?idp=google',
    ),
  ];

  Object? listProvidersError;
  LoginAuthOutcome? nextSsoOutcome;
  Object? nextSsoError;
  LoginAuthOutcome? nextTokenOutcome;
  Object? nextTokenError;
  Session? nextChooseSession;
  Session? nextExchangeSession;
  AppAuthHandoffStartResponse? nextHandoffStart;
  Me nextMe = Me(
    id: 'usr_owner',
    userId: 'usr_owner',
    sub: 'sub_owner_acme',
    email: 'owner@acme.test',
    accountId: 'acct_acme',
    acct: 'acct_acme',
    domain: 'acme.test',
    displayName: 'Acme Owner',
  );

  final List<String> startedIdps = <String>[];
  final List<String> chosenAccountIds = <String>[];
  final List<AppAuthHandoffStartRequest> handoffStartRequests =
      <AppAuthHandoffStartRequest>[];
  final List<AppAuthHandoffExchangeRequest> handoffExchangeRequests =
      <AppAuthHandoffExchangeRequest>[];
  int meCalls = 0;
  Object? nextHandoffStartError;
  Future<AppAuthHandoffStartResponse> Function(
    AppAuthHandoffStartRequest request,
  )? onStartAppAuthHandoff;
  Future<Session> Function(
    AppAuthHandoffExchangeRequest request,
  )? onExchangeAppAuthHandoff;

  Future<void> _persistSession(Session s) async {
    if (s.accessToken != null && s.accessToken!.isNotEmpty) {
      await tokenStore.write(
        AuthSessionTokens(
          accessToken: s.accessToken!,
          refreshToken: s.refreshToken,
          accountId: s.accountId,
          sessionId: s.sessionId,
        ),
      );
    }
  }

  @override
  Future<List<PublicAuthProvider>> listPublicAuthProviders({
    String? accountSlug,
  }) async {
    if (listProvidersError != null) throw listProvidersError!;
    return providers;
  }

  @override
  Future<LoginAuthOutcome> ssoStart({
    required String idp,
    String? returnTo,
    String? loginHint,
  }) async {
    startedIdps.add(idp);
    if (nextSsoError != null) throw nextSsoError!;
    final outcome = nextSsoOutcome ??
        LoginSessionOutcome(
          Session(
            sessionId: 'sess_1',
            accessToken: 'tok_sso_secret_value',
            refreshToken: 'ref_sso_secret_value',
            accountId: 'acct_acme',
          ),
        );
    if (outcome is LoginSessionOutcome) {
      await _persistSession(outcome.session);
    }
    return outcome;
  }

  @override
  Future<LoginAuthOutcome> ssoCallback({
    String? code,
    String? state,
    String? error,
    String? errorDescription,
  }) async {
    if (nextSsoError != null) throw nextSsoError!;
    final outcome = nextSsoOutcome ??
        LoginSessionOutcome(
          Session(
            sessionId: 'sess_cb',
            accessToken: 'tok_cb',
            refreshToken: 'ref_cb',
            accountId: 'acct_acme',
          ),
        );
    if (outcome is LoginSessionOutcome) {
      await _persistSession(outcome.session);
    }
    return outcome;
  }

  @override
  Future<LoginAuthOutcome> loginWithToken(
    Map<String, Object?> requestBody,
  ) async {
    if (nextTokenError != null) throw nextTokenError!;
    final outcome = nextTokenOutcome ??
        LoginSessionOutcome(
          Session(
            sessionId: 'sess_tok',
            accessToken: 'tok_dev_session',
            refreshToken: 'ref_dev_session',
            accountId: 'acct_acme',
          ),
        );
    if (outcome is LoginSessionOutcome) {
      await _persistSession(outcome.session);
    }
    return outcome;
  }

  @override
  Future<Session> chooseAccount({
    required String chooserTicket,
    required String accountId,
  }) async {
    chosenAccountIds.add(accountId);
    final session = nextChooseSession ??
        Session(
          sessionId: 'sess_chosen',
          accessToken: 'tok_chosen',
          refreshToken: 'ref_chosen',
          accountId: accountId,
        );
    await _persistSession(session);
    return session;
  }

  @override
  Future<Me> getMe() async {
    meCalls++;
    return nextMe;
  }

  @override
  Future<AppAuthHandoffStartResponse> startAppAuthHandoff(
    AppAuthHandoffStartRequest request,
  ) async {
    handoffStartRequests.add(request);
    final custom = onStartAppAuthHandoff;
    if (custom != null) {
      return custom(request);
    }
    if (nextHandoffStartError != null) throw nextHandoffStartError!;
    return nextHandoffStart ??
        AppAuthHandoffStartResponse(
          handoffId: 'hoff_1',
          authorizeUrl:
              'https://hugo.localtest.me/login?handoff=hoff_1&state=${request.state}',
          callbackMode: request.callbackMode,
          expiresIn: 300,
          expiresAt: DateTime.utc(2026, 12, 12, 12, 10),
        );
  }

  @override
  Future<AppAuthHandoffCompleteResponse> completeAppAuthHandoff(
    String handoffId,
    AppAuthHandoffCompleteRequest request,
  ) async {
    return AppAuthHandoffCompleteResponse(
      handoffId: handoffId,
      callbackMode: AppAuthCallbackMode.AppAuthCallbackModeLoopbackPost,
      loopbackPort: 49210,
      callbackUrl: 'http://127.0.0.1:49210/auth/callback',
      exchangeCode: 'EXCH-9988',
      manualCode: 'EXCH-9988',
      state: 'state_1',
      expiresAt: DateTime.utc(2026, 12, 12, 12, 10),
    );
  }

  @override
  Future<Session> exchangeAppAuthHandoff(
    AppAuthHandoffExchangeRequest request,
  ) async {
    handoffExchangeRequests.add(request);
    final custom = onExchangeAppAuthHandoff;
    final session = custom != null
        ? await custom(request)
        : (nextExchangeSession ??
            Session(
              sessionId: 'sess_handoff',
              accessToken: 'tok_handoff',
              refreshToken: 'ref_handoff',
              accountId: 'acct_acme',
            ));
    await _persistSession(session);
    return session;
  }
}

Widget _wrapLogin({
  required _FakeLoginAuthGateway gateway,
  required InMemoryAuthTokenStore tokenStore,
  bool autoLoad = false,
  List<Object> extraOverrides = const <Object>[],
  VoidCallback? onSignedIn,
}) {
  return ProviderScope(
    overrides: [
      loginAuthGatewayProvider.overrideWithValue(gateway),
      authTokenStoreProvider.overrideWithValue(tokenStore),
      loginAutoLoadProvidersProvider.overrideWithValue(autoLoad),
      loginNonProdTokenEnabledProvider.overrideWithValue(true),
      ...extraOverrides.cast(),
    ],
    child: MaterialApp(
      theme: HugoTheme.dark(),
      home: Scaffold(
        body: LoginScreen(onSignedIn: onSignedIn),
      ),
    ),
  );
}

void main() {
  group('FL-LOGIN (S01 Sign in)', () {
    testWidgets(
      'FL-LOGIN AC1 signs in via enterprise SSO (login-sso) and Google OIDC (login-google), stores session, fetches /api/v1/me',
      (WidgetTester tester) async {
        final tokenStore = InMemoryAuthTokenStore();
        addTearDown(tokenStore.dispose);
        final gateway = _FakeLoginAuthGateway(tokenStore);
        var signedInCount = 0;

        await tester.pumpWidget(
          _wrapLogin(
            gateway: gateway,
            tokenStore: tokenStore,
            onSignedIn: () => signedInCount++,
          ),
        );
        await tester.pumpAndSettle();

        expect(find.byKey(const Key('login-page')), findsOneWidget);
        expect(find.byKey(const Key('login-sso')), findsOneWidget);
        expect(find.byKey(const Key('login-google')), findsOneWidget);

        await tester.tap(find.byKey(const Key('login-sso')));
        await tester.pumpAndSettle();

        expect(gateway.startedIdps, contains('sso'));
        expect(gateway.meCalls, equals(1));
        expect(signedInCount, equals(1));
        final saved = await tokenStore.read();
        expect(saved?.accessToken, equals('tok_sso_secret_value'));
        expect(saved?.accountId, equals('acct_acme'));

        await tester.tap(find.byKey(const Key('login-google')));
        await tester.pumpAndSettle();
        expect(gateway.startedIdps, contains('google'));
        expect(signedInCount, equals(2));
      },
    );

    testWidgets(
      'FL-LOGIN AC2 multi-account 202 chooser presents login-account-pick and completes session on tap',
      (WidgetTester tester) async {
        final tokenStore = InMemoryAuthTokenStore();
        addTearDown(tokenStore.dispose);
        final gateway = _FakeLoginAuthGateway(tokenStore)
          ..nextSsoOutcome = LoginChooserOutcome(
            ChooserChallenge(
              chooserTicket: 'ticket_multi_1',
              expiresIn: 300,
              expiresAt: DateTime.utc(2026, 12, 12, 12, 15),
              accounts: <ChooserAccount>[
                ChooserAccount(
                  accountId: 'acct_acme',
                  userId: 'usr_owner',
                  accountSlug: 'acme',
                  displayName: 'Acme Corp',
                  email: 'owner@acme.test',
                ),
                ChooserAccount(
                  accountId: 'acct_beta',
                  userId: 'usr_owner',
                  accountSlug: 'beta',
                  displayName: 'Beta Labs',
                  email: 'owner@beta.test',
                ),
              ],
            ),
          );
        var signedIn = false;

        await tester.pumpWidget(
          _wrapLogin(
            gateway: gateway,
            tokenStore: tokenStore,
            onSignedIn: () => signedIn = true,
          ),
        );
        await tester.pumpAndSettle();

        await tester.tap(find.byKey(const Key('login-sso')));
        await tester.pumpAndSettle();

        expect(find.byKey(const Key('login-account-chooser')), findsOneWidget);
        expect(find.byKey(const Key('login-account-pick')), findsOneWidget);
        expect(find.text('acme'), findsOneWidget);
        expect(find.text('beta'), findsOneWidget);

        await tester.tap(find.byKey(const Key('login-account-pick')));
        await tester.pumpAndSettle();

        expect(gateway.chosenAccountIds, equals(<String>['acct_acme']));
        expect(signedIn, isTrue);
      },
    );

    testWidgets(
      'FL-LOGIN AC3 PKCE S256 web-login loopback handoff keeps handoff_key in fragment only, supports manual code copy/exchange and retry, plus test-token sign-in',
      (WidgetTester tester) async {
        final tokenStore = InMemoryAuthTokenStore();
        addTearDown(tokenStore.dispose);
        final gateway = _FakeLoginAuthGateway(tokenStore);
        final launchedUris = <Uri>[];
        var retryCalls = 0;
        var signedIn = false;

        await tester.pumpWidget(
          _wrapLogin(
            gateway: gateway,
            tokenStore: tokenStore,
            extraOverrides: [
              loginBrowserLauncherProvider.overrideWithValue((Uri uri) async {
                launchedUris.add(uri);
                return true;
              }),
              loginLoopbackRetryProvider.overrideWithValue(
                (LoginHandoffSession handoff) async {
                  retryCalls++;
                  return true;
                },
              ),
            ],
            onSignedIn: () => signedIn = true,
          ),
        );
        await tester.pumpAndSettle();

        final container =
            ProviderScope.containerOf(tester.element(find.byType(LoginScreen)));
        final controller = container.read(loginControllerProvider.notifier);

        await controller.startLoopbackHandoff(
          idp: 'google',
        );
        await tester.pumpAndSettle();

        expect(gateway.handoffStartRequests, hasLength(1));
        final startReq = gateway.handoffStartRequests.first;
        expect(
          startReq.codeChallengeMethod,
          equals(AppAuthHandoffStartRequestCodeChallengeMethodEnum.S256),
        );
        expect(startReq.loopbackPort, isNotNull);
        expect(startReq.loopbackPort, greaterThan(0));
        expect(startReq.loopbackPort, isNot(43123));
        expect(launchedUris, hasLength(1));
        expect(launchedUris.first.queryParameters['idp'], equals('google'));
        expect(
          launchedUris.first.queryParameters.containsKey('handoff_key'),
          isFalse,
        );
        expect(launchedUris.first.fragment, startsWith('handoff_key='));

        // Verify PKCE and loopback URL invariants directly.
        final pair = generatePkcePair();
        expect(
          computeS256Challenge(pair.verifier),
          equals(pair.challenge),
        );
        expect(
          validateLoopbackCallbackUri(
            Uri.parse('http://127.0.0.1:${startReq.loopbackPort}/auth/callback'),
          ),
          isTrue,
        );
        expect(
          validateLoopbackCallbackUri(Uri.parse('https://evil.example/cb')),
          isFalse,
        );

        // Attach completed handoff with manual fallback code.
        controller.attachCompletedHandoff(
          AppAuthHandoffCompleteResponse(
            handoffId: 'hoff_1',
            callbackMode: AppAuthCallbackMode.AppAuthCallbackModeLoopbackPost,
            loopbackPort: startReq.loopbackPort,
            callbackUrl: startReq.callbackUrl,
            exchangeCode: 'EXCH-9988',
            manualCode: 'EXCH-9988',
            state: startReq.state,
            expiresAt: DateTime.utc(2026, 12, 12, 12, 10),
          ),
        );
        await tester.pumpAndSettle();

        expect(
          find.byKey(const Key('app-complete-manual-copy')),
          findsOneWidget,
        );
        expect(
          find.byKey(const Key('app-complete-retry-loopback')),
          findsOneWidget,
        );

        await tester.ensureVisible(
          find.byKey(const Key('app-complete-manual-copy')),
        );
        await tester.tap(find.byKey(const Key('app-complete-manual-copy')));
        await tester.pumpAndSettle();
        expect(find.textContaining('copied'), findsOneWidget);

        await tester.tap(find.byKey(const Key('app-complete-retry-loopback')));
        await tester.pumpAndSettle();
        expect(retryCalls, equals(1));

        // Exchange manual code to complete session.
        await tester.enterText(
          find.byKey(const Key('login-manual-code-input')),
          'EXCH-9988',
        );
        await tester.ensureVisible(
          find.byKey(const Key('login-manual-code-submit')),
        );
        await tester.tap(find.byKey(const Key('login-manual-code-submit')));
        await tester.pumpAndSettle();
        expect(gateway.handoffExchangeRequests, hasLength(1));
        expect(
          gateway.handoffExchangeRequests.first.exchangeCode,
          equals('EXCH-9988'),
        );
        expect(signedIn, isTrue);

        // Non-prod test-token login flow.
        await tester.ensureVisible(find.byKey(const Key('login-token-toggle')));
        await tester.tap(find.byKey(const Key('login-token-toggle')));
        await tester.pumpAndSettle();
        await tester.enterText(
          find.byKey(const Key('login-token-input')),
          'dev-owner-token',
        );
        await tester.ensureVisible(find.byKey(const Key('login-token-submit')));
        await tester.tap(find.byKey(const Key('login-token-submit')));
        await tester.pumpAndSettle();
        final saved = await tokenStore.read();
        expect(saved?.accessToken, equals('tok_dev_session'));
      },
    );

    testWidgets(
      'FL-LOGIN AC4 handles 401/error safely without leaking secrets and recovers via login-error-retry',
      (WidgetTester tester) async {
        final tokenStore = InMemoryAuthTokenStore();
        addTearDown(tokenStore.dispose);
        final gateway = _FakeLoginAuthGateway(tokenStore)
          ..nextSsoError = const HugoApiException(
            message: 'Sign-in could not be completed.',
            statusCode: 401,
          );

        await tester.pumpWidget(
          _wrapLogin(gateway: gateway, tokenStore: tokenStore),
        );
        await tester.pumpAndSettle();

        await tester.tap(find.byKey(const Key('login-sso')));
        await tester.pumpAndSettle();

        expect(find.byKey(const Key('screen-state-error')), findsOneWidget);
        expect(find.byKey(const Key('login-error-retry')), findsOneWidget);
        expect(find.textContaining('owner@acme.test'), findsNothing);

        await tester.tap(find.byKey(const Key('login-error-retry')));
        await tester.pumpAndSettle();

        expect(find.byKey(const Key('login-sso')), findsOneWidget);
      },
    );

    testWidgets(
      'FL-LOGIN AC5 supports all five states (loading, empty, error, ready, offline) with text status labels',
      (WidgetTester tester) async {
        final tokenStore = InMemoryAuthTokenStore();
        addTearDown(tokenStore.dispose);
        final gateway = _FakeLoginAuthGateway(tokenStore);

        await tester.pumpWidget(
          _wrapLogin(gateway: gateway, tokenStore: tokenStore),
        );
        await tester.pumpAndSettle();

        final container =
            ProviderScope.containerOf(tester.element(find.byType(LoginScreen)));
        final controller = container.read(loginControllerProvider.notifier);

        for (final status in HugoScreenStatus.values) {
          controller.setStatus(
            status,
            errorMessage: status == HugoScreenStatus.error
                ? 'Provider unavailable.'
                : null,
          );
          await tester.pumpAndSettle();

          expect(find.byKey(const Key('login-page')), findsOneWidget);
          switch (status) {
            case HugoScreenStatus.loading:
              expect(
                find.byKey(const Key('screen-state-loading')),
                findsOneWidget,
              );
              expect(find.text('Loading'), findsOneWidget);
            case HugoScreenStatus.empty:
              expect(
                find.byKey(const Key('screen-state-empty')),
                findsOneWidget,
              );
              expect(find.text('Empty'), findsOneWidget);
            case HugoScreenStatus.error:
              expect(
                find.byKey(const Key('screen-state-error')),
                findsOneWidget,
              );
              expect(find.text('Error'), findsOneWidget);
            case HugoScreenStatus.offline:
              expect(find.byKey(const Key('offline-banner')), findsOneWidget);
              expect(find.byKey(const Key('login-offline-retry')), findsOneWidget);
              expect(find.text('Offline'), findsWidgets);
              expect(find.text('Ready'), findsNothing);
            case HugoScreenStatus.ready:
              expect(
                find.byKey(const Key('screen-state-ready')),
                findsOneWidget,
              );
              expect(find.byKey(const Key('login-sso')), findsOneWidget);
          }
        }
      },
    );

    test(
      'FL-LOGIN AC1/AC2 ApiLoginAuthGateway decodes HTTP 202 ChooserChallenge and builds ssoStart redirect preserving return_to & login_hint',
      () async {
        final tokenStore = InMemoryAuthTokenStore();
        addTearDown(tokenStore.dispose);
        final adapter = _LoginStubAdapter((RequestOptions req) {
          if (req.path == '/api/v1/auth/sso/callback' ||
              req.path == '/api/v1/auth/login') {
            return ResponseBody.fromString(
              jsonEncode(<String, Object?>{
                'chooser_ticket': 'chk_202_real',
                'expires_in': 300,
                'expires_at': '2026-12-12T12:15:00Z',
                'accounts': <Map<String, Object?>>[
                  <String, Object?>{
                    'account_id': 'acct_acme',
                    'account_slug': 'acme',
                    'user_id': 'usr_owner',
                    'email': 'owner@acme.test',
                    'display_name': 'Acme Corp',
                  },
                ],
              }),
              202,
              headers: <String, List<String>>{
                Headers.contentTypeHeader: <String>[Headers.jsonContentType],
              },
            );
          }
          return ResponseBody.fromString('{}', 200);
        });
        final dio = Dio(BaseOptions(baseUrl: 'https://hugo.localtest.me'))
          ..httpClientAdapter = adapter;
        final cacheDb = HugoCacheDb.inMemory();
        addTearDown(cacheDb.close);
        final api = createHugoApiClient(dio);
        final gateway = ApiLoginAuthGateway(
          api: api,
          authRepository: AuthRepository(
            api: api,
            tokenStore: tokenStore,
            cacheDb: cacheDb,
            cursorStore: EventCursorStore(cacheDb),
          ),
          tokenStore: tokenStore,
        );

        final cbOutcome = await gateway.ssoCallback(code: 'c1', state: 's1');
        expect(cbOutcome, isA<LoginChooserOutcome>());
        expect(
          (cbOutcome as LoginChooserOutcome).challenge.chooserTicket,
          equals('chk_202_real'),
        );

        final tokenOutcome = await gateway.loginWithToken(
          const <String, Object?>{'token': 'multi-tenant-tok'},
        );
        expect(tokenOutcome, isA<LoginChooserOutcome>());
        expect(
          (tokenOutcome as LoginChooserOutcome).challenge.chooserTicket,
          equals('chk_202_real'),
        );

        // ssoStart returns LoginRedirectOutcome directly preserving return_to &
        // login_hint so cookies land in the system browser rather than Dio.
        final ssoOutcome = await gateway.ssoStart(
          idp: 'okta',
          returnTo: 'https://hugo.localtest.me/',
          loginHint: 'owner@acme.test',
        );
        expect(ssoOutcome, isA<LoginRedirectOutcome>());
        final uri = (ssoOutcome as LoginRedirectOutcome).redirectUri;
        expect(uri.path, equals('/api/v1/auth/sso/start'));
        expect(uri.queryParameters['idp'], equals('okta'));
        expect(
          uri.queryParameters['return_to'],
          equals('https://hugo.localtest.me/'),
        );
        expect(
          uri.queryParameters['login_hint'],
          equals('owner@acme.test'),
        );
      },
    );

    test(
      'FL-LOGIN AC3 LoginController.startLoopbackHandoff uses shared LoopbackAuthServer with exact-origin CORS, X-Hugo-Handoff-Key header, and exchanges code',
      () async {
        final tokenStore = InMemoryAuthTokenStore();
        addTearDown(tokenStore.dispose);
        final gateway = _FakeLoginAuthGateway(tokenStore);
        final launchedUris = <Uri>[];

        final container = ProviderContainer(
          overrides: [
            loginAuthGatewayProvider.overrideWithValue(gateway),
            authTokenStoreProvider.overrideWithValue(tokenStore),
            loginAutoLoadProvidersProvider.overrideWithValue(false),
            loginLoopbackHandoffEnabledProvider.overrideWithValue(true),
            loginBrowserLauncherProvider.overrideWithValue((Uri uri) async {
              launchedUris.add(uri);
              return true;
            }),
          ],
        );
        addTearDown(container.dispose);

        final ctrl = container.read(loginControllerProvider.notifier);
        final started = await ctrl.startLoopbackHandoff(idp: 'okta');
        expect(started, isTrue);

        expect(gateway.handoffStartRequests, hasLength(1));
        final startReq = gateway.handoffStartRequests.single;
        final port = startReq.loopbackPort!;
        expect(port, greaterThan(0));
        expect(port, isNot(43123));

        expect(launchedUris, hasLength(1));
        final launched = launchedUris.single;
        expect(launched.queryParameters.containsKey('handoff_key'), isFalse);
        final handoffKey = Uri.splitQueryString(launched.fragment)['handoff_key'];
        expect(handoffKey, isNotNull);
        expect(handoffKey, isNotEmpty);
        expect(sha256Hex(handoffKey!), equals(startReq.handoffKeyHash));

        // Disallowed origin rejected with 403.
        final badOrigin = await _rawLoopbackHttp(
          port: port,
          method: 'OPTIONS',
          path: kLoopbackCallbackPath,
          headers: const <String, String>{'Origin': 'https://evil.example'},
        );
        expect(badOrigin, startsWith('HTTP/1.1 403'));

        // Exact origin OPTIONS succeeds with exact ACAO (never *) and allows
        // X-Hugo-Handoff-Key.
        final preflight = await _rawLoopbackHttp(
          port: port,
          method: 'OPTIONS',
          path: kLoopbackCallbackPath,
          headers: const <String, String>{'Origin': 'https://hugo.localtest.me'},
        );
        expect(preflight, startsWith('HTTP/1.1 204'));
        expect(
          preflight.toLowerCase(),
          contains('access-control-allow-origin: https://hugo.localtest.me'),
        );
        expect(
          preflight.toLowerCase(),
          contains('x-hugo-handoff-key'),
        );

        // Missing X-Hugo-Handoff-Key header rejected with 403.
        final missingHeader = await _rawLoopbackHttp(
          port: port,
          method: 'POST',
          path: kLoopbackCallbackPath,
          headers: const <String, String>{
            'Origin': 'https://hugo.localtest.me',
            'Content-Type': 'application/json',
          },
          body: jsonEncode(<String, Object?>{
            'handoff_id': 'hoff_1',
            'exchange_code': 'EXCH-1',
            'state': startReq.state,
          }),
        );
        expect(missingHeader, startsWith('HTTP/1.1 403'));

        // Wrong X-Hugo-Handoff-Key header rejected with 403.
        final wrongHeader = await _rawLoopbackHttp(
          port: port,
          method: 'POST',
          path: kLoopbackCallbackPath,
          headers: const <String, String>{
            'Origin': 'https://hugo.localtest.me',
            'Content-Type': 'application/json',
            kHandoffKeyHeader: 'hk_wrong_key',
          },
          body: jsonEncode(<String, Object?>{
            'handoff_id': 'hoff_1',
            'exchange_code': 'EXCH-1',
            'state': startReq.state,
          }),
        );
        expect(wrongHeader, startsWith('HTTP/1.1 403'));

        // Legacy state_key-only body (missing `state`) rejected with 403.
        final stateKeyOnly = await _rawLoopbackHttp(
          port: port,
          method: 'POST',
          path: kLoopbackCallbackPath,
          headers: <String, String>{
            'Origin': 'https://hugo.localtest.me',
            'Content-Type': 'application/json',
            kHandoffKeyHeader: handoffKey,
          },
          body: jsonEncode(<String, Object?>{
            'handoff_id': 'hoff_1',
            'exchange_code': 'EXCH-1',
            'state_key': startReq.state,
          }),
        );
        expect(stateKeyOnly, startsWith('HTTP/1.1 403'));

        // Valid POST returns 200 {"status":"received"} and triggers exchange.
        final okResp = await _rawLoopbackHttp(
          port: port,
          method: 'POST',
          path: kLoopbackCallbackPath,
          headers: <String, String>{
            'Origin': 'https://hugo.localtest.me',
            'Content-Type': 'application/json',
            kHandoffKeyHeader: handoffKey,
          },
          body: jsonEncode(<String, Object?>{
            'handoff_id': 'hoff_1',
            'exchange_code': 'EXCH-OK',
            'state': startReq.state,
          }),
        );
        expect(okResp, startsWith('HTTP/1.1 200'));
        expect(okResp, contains('{"status":"received"}'));

        for (var i = 0; i < 40 && gateway.handoffExchangeRequests.isEmpty; i++) {
          await Future<void>.delayed(const Duration(milliseconds: 10));
        }
        expect(gateway.handoffExchangeRequests, hasLength(1));
        final exch = gateway.handoffExchangeRequests.single;
        expect(exch.handoffId, equals('hoff_1'));
        expect(exch.exchangeCode, equals('EXCH-OK'));
        expect(exch.state, equals(startReq.state));
        expect(exch.handoffKey, equals(handoffKey));
        expect(
          computeS256Challenge(exch.codeVerifier),
          equals(startReq.codeChallenge),
        );
        expect(container.read(loginControllerProvider).signedInMe, isNotNull);
      },
    );

    test(
      'FL-LOGIN AC3 systemBrowserCommand launches Windows URLs via rundll32 without cmd /c shell injection and replaces fragment cleanly',
      () {
        final uri = Uri.parse(
          'https://hugo.localtest.me/login?a=1&b=2#handoff_key=hk_x',
        );
        final winCmd = systemBrowserCommand(uri, os: 'windows');
        expect(
          winCmd,
          equals(<String>[
            'rundll32',
            'url.dll,FileProtocolHandler',
            'https://hugo.localtest.me/login?a=1&b=2#handoff_key=hk_x',
          ]),
        );
        expect(winCmd!.first.toLowerCase(), isNot(equals('cmd')));
        expect(winCmd.map((String s) => s.toLowerCase()), isNot(contains('/c')));

        expect(
          systemBrowserCommand(uri, os: 'macos'),
          equals(<String>['open', uri.toString()]),
        );
        expect(
          systemBrowserCommand(uri, os: 'linux'),
          equals(<String>['xdg-open', uri.toString()]),
        );

        // Rejects non-http(s), empty host, and shell metacharacters.
        expect(
          systemBrowserCommand(Uri.parse('javascript:alert(1)'), os: 'windows'),
          isNull,
        );
        expect(
          systemBrowserCommand(Uri.parse('file:///etc/passwd'), os: 'linux'),
          isNull,
        );
        expect(
          systemBrowserCommand(Uri(scheme: 'https', host: ''), os: 'windows'),
          isNull,
        );
        expect(
          systemBrowserCommand(
            _UnsafeToStringUri('https://hugo.localtest.me/login?a=1|calc'),
            os: 'windows',
          ),
          isNull,
        );

        // buildAuthorizeUriWithFragment replaces existing fragment cleanly.
        final built = buildAuthorizeUriWithFragment(
          'https://hugo.localtest.me/login?h=1#existing=keep',
          'hk_secret_1',
        );
        expect(built.fragment, equals('handoff_key=hk_secret_1'));
        expect(built.toString(), isNot(contains('&handoff_key=')));
      },
    );

    test(
      'FL-LOGIN AC3 concurrent startLoopbackHandoff attempts preserve attempt 2 server, ignore stale attempt 1 errors, and refuse attachCompletedHandoff without PKCE secrets',
      () async {
        final tokenStore = InMemoryAuthTokenStore();
        addTearDown(tokenStore.dispose);
        final gateway = _FakeLoginAuthGateway(tokenStore);
        final attempt1Gate = Completer<AppAuthHandoffStartResponse>();
        final launchedUris = <Uri>[];
        final boundServers = <LoopbackAuthServer>[];

        var callCount = 0;
        gateway.onStartAppAuthHandoff = (AppAuthHandoffStartRequest req) {
          callCount++;
          if (callCount == 1) {
            return attempt1Gate.future;
          }
          return Future<AppAuthHandoffStartResponse>.value(
            AppAuthHandoffStartResponse(
              handoffId: 'hoff_attempt_2',
              authorizeUrl:
                  'https://hugo.localtest.me/login?handoff=hoff_attempt_2&state=${req.state}',
              callbackMode: req.callbackMode,
              expiresIn: 300,
              expiresAt: DateTime.utc(2026, 12, 12, 12, 10),
            ),
          );
        };

        final container = ProviderContainer(
          overrides: [
            loginAuthGatewayProvider.overrideWithValue(gateway),
            authTokenStoreProvider.overrideWithValue(tokenStore),
            loginAutoLoadProvidersProvider.overrideWithValue(false),
            loginLoopbackHandoffEnabledProvider.overrideWithValue(true),
            loginLoopbackServerBinderProvider.overrideWithValue(
              ({
                required Uri cloudBaseUri,
                required String state,
                required String handoffKey,
              }) async {
                final s = await LoopbackAuthServer.bind(
                  cloudBaseUri: cloudBaseUri,
                  state: state,
                  handoffKey: handoffKey,
                );
                boundServers.add(s);
                return s;
              },
            ),
            loginBrowserLauncherProvider.overrideWithValue((Uri uri) async {
              launchedUris.add(uri);
              return true;
            }),
          ],
        );
        addTearDown(container.dispose);

        final ctrl = container.read(loginControllerProvider.notifier);

        // Start attempt 1 (blocks on startAppAuthHandoff) then immediately
        // start attempt 2 before attempt 1 settles.
        final attempt1Future = ctrl.startLoopbackHandoff(idp: 'okta');
        while (boundServers.isEmpty) {
          await Future<void>.delayed(const Duration(milliseconds: 5));
        }
        final attempt2Ok = await ctrl.startLoopbackHandoff(idp: 'google');
        expect(attempt2Ok, isTrue);
        expect(boundServers, hasLength(2));

        // Now fail stale attempt 1 — attempt 2's server and state MUST survive.
        attempt1Gate.completeError(
          const HugoApiException(statusCode: 500, message: 'stale attempt 1'),
        );
        expect(await attempt1Future, isFalse);
        expect(await boundServers.first.onCallback, isNull);
        expect(
          container.read(loginControllerProvider).status,
          equals(HugoScreenStatus.ready),
        );

        // Attempt 2's server MUST still be open and complete sign-in!
        final req2 = gateway.handoffStartRequests[1];
        final key2 =
            Uri.splitQueryString(launchedUris.single.fragment)['handoff_key']!;
        final resp = await _rawLoopbackHttp(
          port: req2.loopbackPort!,
          method: 'POST',
          path: kLoopbackCallbackPath,
          headers: <String, String>{
            'Origin': 'https://hugo.localtest.me',
            'Content-Type': 'application/json',
            kHandoffKeyHeader: key2,
          },
          body: jsonEncode(<String, Object?>{
            'handoff_id': 'hoff_attempt_2',
            'exchange_code': 'EXCH-2',
            'state': req2.state,
          }),
        );
        expect(resp, startsWith('HTTP/1.1 200'));
        for (var i = 0; i < 40 && gateway.handoffExchangeRequests.isEmpty; i++) {
          await Future<void>.delayed(const Duration(milliseconds: 10));
        }
        expect(gateway.handoffExchangeRequests, hasLength(1));
        expect(
          gateway.handoffExchangeRequests.single.handoffId,
          equals('hoff_attempt_2'),
        );
        expect(container.read(loginControllerProvider).signedInMe, isNotNull);

        // attachCompletedHandoff on a fresh controller without local PKCE/key
        // refuses exchange upfront instead of sending empty secrets.
        final freshContainer = ProviderContainer(
          overrides: [
            loginAuthGatewayProvider.overrideWithValue(gateway),
            authTokenStoreProvider.overrideWithValue(tokenStore),
            loginAutoLoadProvidersProvider.overrideWithValue(false),
          ],
        );
        addTearDown(freshContainer.dispose);
        final freshCtrl = freshContainer.read(loginControllerProvider.notifier);
        freshCtrl.attachCompletedHandoff(
          AppAuthHandoffCompleteResponse(
            handoffId: 'hoff_orphan',
            callbackMode: AppAuthCallbackMode.AppAuthCallbackModeLoopbackPost,
            exchangeCode: 'EXCH-ORPHAN',
            manualCode: 'EXCH-ORPHAN',
            state: 'st_orphan',
            expiresAt: DateTime.utc(2026, 12, 12, 12, 10),
          ),
        );
        final orphanOk = await freshCtrl.exchangeHandoffCode('EXCH-ORPHAN');
        expect(orphanOk, isFalse);
        expect(gateway.handoffExchangeRequests, hasLength(1));
        expect(
          freshContainer.read(loginControllerProvider).errorMessage,
          contains('Start sign-in again'),
        );
      },
    );

    test(
      'FL-LOGIN AC3 manual exchangeHandoffCode closes loopback server, prevents concurrent loopback callback double-exchange, and preserves signed-in session',
      () async {
        final tokenStore = InMemoryAuthTokenStore();
        addTearDown(tokenStore.dispose);
        final gateway = _FakeLoginAuthGateway(tokenStore);
        final launchedUris = <Uri>[];

        final container = ProviderContainer(
          overrides: [
            loginAuthGatewayProvider.overrideWithValue(gateway),
            authTokenStoreProvider.overrideWithValue(tokenStore),
            loginAutoLoadProvidersProvider.overrideWithValue(false),
            loginLoopbackHandoffEnabledProvider.overrideWithValue(true),
            loginBrowserLauncherProvider.overrideWithValue((Uri uri) async {
              launchedUris.add(uri);
              return true;
            }),
          ],
        );
        addTearDown(container.dispose);

        final ctrl = container.read(loginControllerProvider.notifier);

        // 1. Manual exchangeHandoffCode in flight: closes loopback server and
        // advances generation so no late loopback callback can double-exchange.
        expect(await ctrl.startLoopbackHandoff(idp: 'okta'), isTrue);
        final port1 = gateway.handoffStartRequests.last.loopbackPort!;
        final manualGate = Completer<Session>();
        var exchangeCalls = 0;
        gateway.onExchangeAppAuthHandoff = (AppAuthHandoffExchangeRequest req) {
          exchangeCalls++;
          if (exchangeCalls == 1) {
            return manualGate.future;
          }
          throw const HugoApiException(
            statusCode: 409,
            message: 'handoff already consumed',
          );
        };

        final manualFuture = ctrl.exchangeHandoffCode('EXCH-MANUAL-1');
        await Future<void>.delayed(const Duration(milliseconds: 10));

        // Loopback listener must already be closed while manual exchange is in flight.
        await expectLater(
          Socket.connect(InternetAddress.loopbackIPv4, port1),
          throwsA(isA<SocketException>()),
        );

        manualGate.complete(
          Session(
            sessionId: 'sess_manual_1',
            accessToken: 'tok_manual_1',
            refreshToken: 'ref_manual_1',
            accountId: 'acct_acme',
          ),
        );
        expect(await manualFuture, isTrue);
        expect(gateway.handoffExchangeRequests, hasLength(1));
        expect(
          container.read(loginControllerProvider).status,
          equals(HugoScreenStatus.ready),
        );
        expect(container.read(loginControllerProvider).errorMessage, isNull);
        expect(container.read(loginControllerProvider).signedInMe, isNotNull);
        expect(container.read(loginControllerProvider).handoff, isNull);

        // 2. Loopback callback already in flight: concurrent manual
        // exchangeHandoffCode returns false and cannot trigger a 2nd exchange
        // or overwrite the signed-in session.
        expect(await ctrl.startLoopbackHandoff(idp: 'google'), isTrue);
        final req2 = gateway.handoffStartRequests.last;
        final key2 = Uri.splitQueryString(
          launchedUris.last.fragment,
        )['handoff_key']!;
        final loopbackGate = Completer<Session>();
        gateway.onExchangeAppAuthHandoff = (AppAuthHandoffExchangeRequest req) {
          if (req.exchangeCode == 'EXCH-LOOPBACK-2') {
            return loopbackGate.future;
          }
          throw const HugoApiException(
            statusCode: 409,
            message: 'unexpected concurrent exchange',
          );
        };

        final okResp = await _rawLoopbackHttp(
          port: req2.loopbackPort!,
          method: 'POST',
          path: kLoopbackCallbackPath,
          headers: <String, String>{
            'Origin': 'https://hugo.localtest.me',
            'Content-Type': 'application/json',
            kHandoffKeyHeader: key2,
          },
          body: jsonEncode(<String, Object?>{
            'handoff_id': 'hoff_1',
            'exchange_code': 'EXCH-LOOPBACK-2',
            'state': req2.state,
          }),
        );
        expect(okResp, startsWith('HTTP/1.1 200'));

        for (var i = 0; i < 40 && gateway.handoffExchangeRequests.length < 2; i++) {
          await Future<void>.delayed(const Duration(milliseconds: 10));
        }
        expect(gateway.handoffExchangeRequests, hasLength(2));

        // Concurrent manual call while loopback exchange is in flight is rejected.
        expect(await ctrl.exchangeHandoffCode('EXCH-MANUAL-RACED'), isFalse);
        expect(gateway.handoffExchangeRequests, hasLength(2));

        loopbackGate.complete(
          Session(
            sessionId: 'sess_loopback_2',
            accessToken: 'tok_loopback_2',
            refreshToken: 'ref_loopback_2',
            accountId: 'acct_acme',
          ),
        );
        for (var i = 0;
            i < 40 && container.read(loginControllerProvider).busy;
            i++) {
          await Future<void>.delayed(const Duration(milliseconds: 10));
        }
        expect(gateway.handoffExchangeRequests, hasLength(2));
        expect(
          container.read(loginControllerProvider).status,
          equals(HugoScreenStatus.ready),
        );
        expect(container.read(loginControllerProvider).errorMessage, isNull);
        expect(container.read(loginControllerProvider).signedInMe, isNotNull);

        // 3. cancelLoopbackHandoff and loginWithTestToken tear down any open
        // loopback listener immediately.
        gateway.onExchangeAppAuthHandoff = null;
        expect(await ctrl.startLoopbackHandoff(idp: 'okta'), isTrue);
        final port3 = gateway.handoffStartRequests.last.loopbackPort!;
        await ctrl.cancelLoopbackHandoff();
        expect(container.read(loginControllerProvider).handoff, isNull);
        await expectLater(
          Socket.connect(InternetAddress.loopbackIPv4, port3),
          throwsA(isA<SocketException>()),
        );

        expect(await ctrl.startLoopbackHandoff(idp: 'okta'), isTrue);
        final port4 = gateway.handoffStartRequests.last.loopbackPort!;
        expect(await ctrl.loginWithTestToken('dev-owner-tok'), isTrue);
        await expectLater(
          Socket.connect(InternetAddress.loopbackIPv4, port4),
          throwsA(isA<SocketException>()),
        );
        expect(
          container.read(loginControllerProvider).status,
          equals(HugoScreenStatus.ready),
        );
      },
    );

    test(
      'FL-LOGIN AC3 cancelling an in-flight exchange does not block a new startLoopbackHandoff or its callback/manual exchange, and slow cancelLoopbackHandoff close does not clobber a newer sign-in',
      () async {
        final tokenStore = InMemoryAuthTokenStore();
        addTearDown(tokenStore.dispose);
        final gateway = _FakeLoginAuthGateway(tokenStore);
        final launchedUris = <Uri>[];
        final slowCloseGate = Completer<void>();
        var bindCount = 0;

        final container = ProviderContainer(
          overrides: [
            loginAuthGatewayProvider.overrideWithValue(gateway),
            authTokenStoreProvider.overrideWithValue(tokenStore),
            loginAutoLoadProvidersProvider.overrideWithValue(false),
            loginLoopbackHandoffEnabledProvider.overrideWithValue(true),
            loginLoopbackServerBinderProvider.overrideWithValue(
              ({
                required Uri cloudBaseUri,
                required String state,
                required String handoffKey,
              }) async {
                bindCount++;
                final real = await LoopbackAuthServer.bind(
                  cloudBaseUri: cloudBaseUri,
                  state: state,
                  handoffKey: handoffKey,
                );
                if (bindCount == 3) {
                  return _DelayedCloseLoopbackServer(real, slowCloseGate);
                }
                return real;
              },
            ),
            loginBrowserLauncherProvider.overrideWithValue((Uri uri) async {
              launchedUris.add(uri);
              return true;
            }),
          ],
        );
        addTearDown(container.dispose);

        final ctrl = container.read(loginControllerProvider.notifier);

        // 1. Abandon an in-flight exchange via cancelLoopbackHandoff, then
        // immediately start a new handoff and complete it via loopback POST
        // while the stale exchange is STILL unresolved.
        expect(await ctrl.startLoopbackHandoff(idp: 'okta'), isTrue);
        final staleExchangeGate = Completer<Session>();
        gateway.onExchangeAppAuthHandoff = (AppAuthHandoffExchangeRequest req) {
          if (req.exchangeCode == 'EXCH-STALE-1') {
            return staleExchangeGate.future;
          }
          return Future<Session>.value(
            Session(
              sessionId: 'sess_fresh_2',
              accessToken: 'tok_fresh_2',
              refreshToken: 'ref_fresh_2',
              accountId: 'acct_acme',
            ),
          );
        };

        final staleFuture = ctrl.exchangeHandoffCode('EXCH-STALE-1');
        await Future<void>.delayed(const Duration(milliseconds: 10));
        await ctrl.cancelLoopbackHandoff();

        // New handoff started while stale exchange is still in flight MUST
        // accept its loopback callback and complete sign-in immediately.
        expect(await ctrl.startLoopbackHandoff(idp: 'google'), isTrue);
        final req2 = gateway.handoffStartRequests.last;
        final key2 = Uri.splitQueryString(
          launchedUris.last.fragment,
        )['handoff_key']!;
        final resp2 = await _rawLoopbackHttp(
          port: req2.loopbackPort!,
          method: 'POST',
          path: kLoopbackCallbackPath,
          headers: <String, String>{
            'Origin': 'https://hugo.localtest.me',
            'Content-Type': 'application/json',
            kHandoffKeyHeader: key2,
          },
          body: jsonEncode(<String, Object?>{
            'handoff_id': 'hoff_1',
            'exchange_code': 'EXCH-FRESH-2',
            'state': req2.state,
          }),
        );
        expect(resp2, startsWith('HTTP/1.1 200'));

        for (var i = 0;
            i < 40 &&
                !gateway.handoffExchangeRequests.any(
                  (AppAuthHandoffExchangeRequest r) =>
                      r.exchangeCode == 'EXCH-FRESH-2',
                );
            i++) {
          await Future<void>.delayed(const Duration(milliseconds: 10));
        }
        for (var i = 0;
            i < 40 && container.read(loginControllerProvider).busy;
            i++) {
          await Future<void>.delayed(const Duration(milliseconds: 10));
        }
        expect(
          gateway.handoffExchangeRequests.map(
            (AppAuthHandoffExchangeRequest r) => r.exchangeCode,
          ),
          equals(<String>['EXCH-STALE-1', 'EXCH-FRESH-2']),
        );
        expect(container.read(loginControllerProvider).signedInMe, isNotNull);
        expect(
          container.read(loginControllerProvider).status,
          equals(HugoScreenStatus.ready),
        );

        // Late failure of the abandoned stale exchange MUST NOT clobber state.
        staleExchangeGate.completeError(
          const HugoApiException(statusCode: 500, message: 'stale error'),
        );
        expect(await staleFuture, isFalse);
        expect(
          container.read(loginControllerProvider).status,
          equals(HugoScreenStatus.ready),
        );
        expect(container.read(loginControllerProvider).errorMessage, isNull);
        expect(container.read(loginControllerProvider).signedInMe, isNotNull);

        // 2. Starting a new handoff while cancelLoopbackHandoff's server.close()
        // is still awaiting MUST NOT be clobbered once close() finishes.
        expect(await ctrl.startLoopbackHandoff(idp: 'okta'), isTrue);
        final cancelFuture = ctrl.cancelLoopbackHandoff();

        // Start attempt 4 immediately while attempt 3's close() is pending.
        expect(await ctrl.startLoopbackHandoff(idp: 'google'), isTrue);
        final req4 = gateway.handoffStartRequests.last;
        final handoff4 = container.read(loginControllerProvider).handoff;
        expect(handoff4, isNotNull);
        expect(handoff4!.loopbackPort, equals(req4.loopbackPort));

        // Finish the delayed close from attempt 3 -> attempt 4 state MUST remain intact!
        slowCloseGate.complete();
        await cancelFuture;

        final stateAfterClose = container.read(loginControllerProvider);
        expect(stateAfterClose.handoff, isNotNull);
        expect(stateAfterClose.handoff!.loopbackPort, equals(req4.loopbackPort));
        expect(stateAfterClose.noticeMessage, isNotNull);

        // Attempt 4's loopback server MUST still be open and exchange cleanly.
        final key4 = Uri.splitQueryString(
          launchedUris.last.fragment,
        )['handoff_key']!;
        final resp4 = await _rawLoopbackHttp(
          port: req4.loopbackPort!,
          method: 'POST',
          path: kLoopbackCallbackPath,
          headers: <String, String>{
            'Origin': 'https://hugo.localtest.me',
            'Content-Type': 'application/json',
            kHandoffKeyHeader: key4,
          },
          body: jsonEncode(<String, Object?>{
            'handoff_id': 'hoff_1',
            'exchange_code': 'EXCH-FRESH-4',
            'state': req4.state,
          }),
        );
        expect(resp4, startsWith('HTTP/1.1 200'));
        for (var i = 0;
            i < 40 &&
                !gateway.handoffExchangeRequests.any(
                  (AppAuthHandoffExchangeRequest r) =>
                      r.exchangeCode == 'EXCH-FRESH-4',
                );
            i++) {
          await Future<void>.delayed(const Duration(milliseconds: 10));
        }
        expect(
          gateway.handoffExchangeRequests.last.exchangeCode,
          equals('EXCH-FRESH-4'),
        );
      },
    );

    testWidgets(
      'FL-LOGIN AC1 Google-only providers hide fake login-sso button and 501 loopback handoff degrades gracefully',
      (WidgetTester tester) async {
        final tokenStore = InMemoryAuthTokenStore();
        addTearDown(tokenStore.dispose);
        final gateway = _FakeLoginAuthGateway(tokenStore)
          ..providers = <PublicAuthProvider>[
            PublicAuthProvider(
              idp: 'google',
              displayName: 'Sign in with Google',
              providerPreset: OidcProviderPreset.OidcProviderPresetGoogle,
              jitProvision: true,
              startUrl: '/api/v1/auth/sso/start?idp=google',
            ),
          ];

        await tester.pumpWidget(
          _wrapLogin(
            gateway: gateway,
            tokenStore: tokenStore,
            autoLoad: true,
            extraOverrides: [
              loginLoopbackHandoffEnabledProvider.overrideWithValue(true),
              loginLoopbackServerBinderProvider.overrideWithValue(
                ({
                  required Uri cloudBaseUri,
                  required String state,
                  required String handoffKey,
                }) => LoopbackAuthServer.bind(
                  cloudBaseUri: cloudBaseUri,
                  state: state,
                  handoffKey: handoffKey,
                ),
              ),
            ],
          ),
        );
        await tester.pumpAndSettle();

        expect(find.byKey(const Key('login-google')), findsOneWidget);
        expect(find.byKey(const Key('login-sso')), findsNothing);

        // Verify HTTP 501 from startAppAuthHandoff degrades gracefully without
        // leaving an unclosed loopback server or crashing the screen.
        final container = ProviderScope.containerOf(
          tester.element(find.byType(LoginScreen)),
        );
        final ctrl = container.read(loginControllerProvider.notifier);
        gateway.nextHandoffStartError = const HugoApiException(
          statusCode: 501,
          message: 'Not implemented',
        );
        await tester.runAsync(() => ctrl.startLoopbackHandoff(idp: 'google'));
        await tester.pumpAndSettle();
        final state = container.read(loginControllerProvider);
        expect(state.handoff, isNull);
        expect(state.noticeMessage, contains('not enabled on this server'));
        expect(state.status, equals(HugoScreenStatus.ready));
      },
    );

    test(
      'FL-LOGIN AC6 satisfies NFR constraints (no forbidden auth/telemetry SDKs, no hardcoded versions, no role checks, no raw HTTP clients, no cross-feature imports)',
      () {
        final dir = Directory('lib/features/login');
        final files = dir
            .listSync(recursive: true)
            .whereType<File>()
            .where((File f) => f.path.endsWith('.dart'))
            .toList();
        expect(files, isNotEmpty);
        final forbiddenSdks = RegExp(
          r'\b(auth0|okta_sdk|msal|firebase_auth|keycloak|clerk|supabase|flutter_appauth|datadog|dd_trace|statsd|prometheus|cognito)\b',
          caseSensitive: false,
        );
        final forbiddenRole = RegExp(
          r'\b(role\s*==|role\s*!=|\.role\b|isAdmin\b|isOwner\b|isOperator\b)',
        );
        final forbiddenVersion = RegExp(r'''['"]0\.1\.0(\.\d+)?['"]''');
        final forbiddenRawHttp = RegExp(
          r'''package:http/|\bHttpClient\s*\(|\bDio\s*\(''',
        );
        final forbiddenDto = RegExp(r'factory\s+\w+\.fromJson\s*\(');
        final crossFeature = RegExp(
          r'(\.\./|package:hugo_app/features/)(roster|chat|bot_panel|create_bot)/',
        );
        for (final file in files) {
          final src = file.readAsStringSync();
          expect(forbiddenSdks.hasMatch(src), isFalse, reason: file.path);
          expect(forbiddenRole.hasMatch(src), isFalse, reason: file.path);
          expect(forbiddenVersion.hasMatch(src), isFalse, reason: file.path);
          expect(forbiddenRawHttp.hasMatch(src), isFalse, reason: file.path);
          expect(forbiddenDto.hasMatch(src), isFalse, reason: file.path);
          expect(crossFeature.hasMatch(src), isFalse, reason: file.path);
        }
      },
    );
  });
}

class _UnsafeToStringUri implements Uri {
  _UnsafeToStringUri(this._raw);

  final String _raw;
  final Uri _delegate = Uri.parse('https://hugo.localtest.me/login');

  @override
  String get scheme => _delegate.scheme;

  @override
  String get host => _delegate.host;

  @override
  String toString() => _raw;

  @override
  dynamic noSuchMethod(Invocation invocation) => super.noSuchMethod(invocation);
}

class _DelayedCloseLoopbackServer implements LoopbackAuthServer {
  _DelayedCloseLoopbackServer(this._inner, this._closeGate);

  final LoopbackAuthServer _inner;
  final Completer<void> _closeGate;

  @override
  Uri get callbackUri => _inner.callbackUri;

  @override
  Future<LoopbackCallbackPayload?> get onCallback => _inner.onCallback;

  @override
  void setExpectedHandoffId(String handoffId) =>
      _inner.setExpectedHandoffId(handoffId);

  @override
  Future<void> close() async {
    await _closeGate.future;
    await _inner.close();
  }
}
