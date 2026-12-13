import 'dart:async';
import 'dart:convert';
import 'dart:io';

import 'package:dio/dio.dart';
import 'package:flutter_test/flutter_test.dart';
import 'package:hugo_api/hugo_api.dart';
import 'package:hugo_app/data/api_provider.dart';
import 'package:hugo_app/features/auth_loopback/auth_loopback.dart';
import 'package:material_ui/material_ui.dart';

class _FakeAuthApi extends AuthApi {
  _FakeAuthApi({this.exchangeGate}) : super(Dio());

  final Completer<void>? exchangeGate;
  AppAuthHandoffStartRequest? lastStartRequest;
  AppAuthHandoffExchangeRequest? lastExchangeRequest;
  int exchangeCalls = 0;

  @override
  Future<Response<AppAuthHandoffStartResponse>> startAppAuthHandoff({
    required AppAuthHandoffStartRequest appAuthHandoffStartRequest,
    String? idempotencyKey,
    CancelToken? cancelToken,
    Map<String, dynamic>? headers,
    Map<String, dynamic>? extra,
    ValidateStatus? validateStatus,
    ProgressCallback? onSendProgress,
    ProgressCallback? onReceiveProgress,
  }) async {
    lastStartRequest = appAuthHandoffStartRequest;
    const handoffId = '01J00000000000000000000901';
    return Response<AppAuthHandoffStartResponse>(
      requestOptions: RequestOptions(path: '/api/v1/auth/app/handoffs'),
      statusCode: 201,
      data: AppAuthHandoffStartResponse(
        handoffId: handoffId,
        authorizeUrl: 'https://hugo.localtest.me/login?handoff=$handoffId',
        callbackMode: appAuthHandoffStartRequest.callbackMode,
        expiresIn: 600,
        expiresAt: DateTime.utc(2026, 12, 12, 12, 10),
      ),
    );
  }

  @override
  Future<Response<Session>> exchangeAppAuthHandoff({
    required AppAuthHandoffExchangeRequest appAuthHandoffExchangeRequest,
    String? idempotencyKey,
    CancelToken? cancelToken,
    Map<String, dynamic>? headers,
    Map<String, dynamic>? extra,
    ValidateStatus? validateStatus,
    ProgressCallback? onSendProgress,
    ProgressCallback? onReceiveProgress,
  }) async {
    exchangeCalls++;
    lastExchangeRequest = appAuthHandoffExchangeRequest;
    if (exchangeGate != null) {
      await exchangeGate!.future;
    }
    final expectedChallenge = computeS256Challenge(
      appAuthHandoffExchangeRequest.codeVerifier,
    );
    if (lastStartRequest == null ||
        expectedChallenge != lastStartRequest!.codeChallenge ||
        appAuthHandoffExchangeRequest.state != lastStartRequest!.state ||
        sha256Hex(appAuthHandoffExchangeRequest.handoffKey) !=
            lastStartRequest!.handoffKeyHash) {
      throw DioException(
        requestOptions:
            RequestOptions(path: '/api/v1/auth/app/handoffs/exchange'),
        response: Response<dynamic>(
          requestOptions:
              RequestOptions(path: '/api/v1/auth/app/handoffs/exchange'),
          statusCode: 401,
          data: <String, dynamic>{'code': 'invalid_credentials'},
        ),
      );
    }
    return Response<Session>(
      requestOptions:
          RequestOptions(path: '/api/v1/auth/app/handoffs/exchange'),
      statusCode: 200,
      data: Session(
        sessionId: '01J00000000000000000000999',
        accessToken: 'eyJ.fake.interactive.app.token',
        refreshToken: 'rt_fake_refresh_token',
        tokenType: 'Bearer',
        accountId: '01J00000000000000000000010',
        userId: '01J00000000000000000000001',
        tokenClass: TokenClass.TokenClassInteractiveApp,
        expiresAt: DateTime.utc(2026, 12, 12, 13, 0),
      ),
    );
  }
}

class _RealLoopbackHttpOverrides extends HttpOverrides {}

void main() {
  test('AC1: loopback POST flushes 200 response cleanly before shutdown, enforces exact-origin CORS, and persists session', () async {
    await HttpOverrides.runWithHttpOverrides(() async {
      final authApi = _FakeAuthApi();
      final tokenStore = InMemoryAuthTokenStore();
      Uri? launchedUri;

      final controller = AuthLoopbackController(
        authApi: authApi,
        tokenStore: tokenStore,
        cloudBaseUri: Uri.parse('https://hugo.localtest.me'),
        launchBrowser: (uri) async {
          launchedUri = uri;
          return true;
        },
      );
      addTearDown(controller.dispose);

      await controller.startSignIn();

      expect(launchedUri?.toString(), contains('/login?handoff='));
      expect(controller.state.phase, AuthLoopbackPhase.waitingBrowser);
      final callbackUri = controller.state.callbackUri!;
      expect(validateLoopbackCallbackUri(callbackUri), isTrue);

      final startReq = authApi.lastStartRequest!;
      expect(
        startReq.codeChallengeMethod,
        AppAuthHandoffStartRequestCodeChallengeMethodEnum.S256,
      );

      final fragParams = Uri.splitQueryString(launchedUri!.fragment);
      final handoffKey = fragParams['handoff_key']!;
      expect(sha256Hex(handoffKey), startReq.handoffKeyHash);

      final httpClient = HttpClient();
      addTearDown(httpClient.close);

      final req = await httpClient.postUrl(callbackUri);
      req.headers.contentType = ContentType.json;
      req.headers.set('Origin', 'https://hugo.localtest.me');
      req.headers.set(kHandoffKeyHeader, handoffKey);
      req.write(jsonEncode(<String, String>{
        'handoff_id': controller.state.handoffId!,
        'exchange_code': 'exc_loopback_dart_code',
        'state': startReq.state,
      }));
      final resp = await req.close();
      final bodyText = await utf8.decoder.bind(resp).join();

      expect(resp.statusCode, HttpStatus.ok);
      expect(bodyText, '{"status":"received"}');
      expect(
        resp.headers.value('access-control-allow-origin'),
        'https://hugo.localtest.me',
      );

      for (var i = 0; i < 40 && controller.state.phase != AuthLoopbackPhase.signedIn; i++) {
        await Future<void>.delayed(const Duration(milliseconds: 25));
      }

      expect(controller.state.phase, AuthLoopbackPhase.signedIn);
      final saved = await tokenStore.read();
      expect(saved?.accessToken, 'eyJ.fake.interactive.app.token');
      expect(saved?.accountId, '01J00000000000000000000010');
    }, _RealLoopbackHttpOverrides());
  });

  testWidgets('AC2: manual fallback code completes sign-in from Flutter screen', (tester) async {
    final authApi = _FakeAuthApi();
    final tokenStore = InMemoryAuthTokenStore();
    final controller = AuthLoopbackController(
      authApi: authApi,
      tokenStore: tokenStore,
      cloudBaseUri: Uri.parse('https://hugo.localtest.me'),
      launchBrowser: (_) async => true,
    );
    addTearDown(controller.dispose);

    await tester.pumpWidget(
      MaterialApp(home: AuthLoopbackScreen(controller: controller)),
    );

    expect(find.byKey(const Key('auth_loopback_status')), findsOneWidget);
    await tester.runAsync(() async {
      await controller.startSignIn(
        callbackMode: AppAuthCallbackMode.AppAuthCallbackModeManualCode,
      );
    });
    await tester.pumpAndSettle();

    expect(
      find.byKey(const Key('auth_loopback_manual_code_input')),
      findsOneWidget,
    );
    await tester.enterText(
      find.byKey(const Key('auth_loopback_manual_code_input')),
      'HUGO-9X4K-2M8Q',
    );
    await tester.tap(find.byKey(const Key('auth_loopback_manual_submit_button')));
    await tester.pumpAndSettle();

    expect(find.text('Signed in to HuGo'), findsOneWidget);
    expect(authApi.lastExchangeRequest?.exchangeCode, 'HUGO-9X4K-2M8Q');
    final saved = await tokenStore.read();
    expect(saved?.accessToken, 'eyJ.fake.interactive.app.token');
  });

  test('AC2 (deep_link): parseDeepLinkCallback accepts valid OS callback and rejects malformed URIs', () async {
    final authApi = _FakeAuthApi();
    final tokenStore = InMemoryAuthTokenStore();
    final controller = AuthLoopbackController(
      authApi: authApi,
      tokenStore: tokenStore,
      cloudBaseUri: Uri.parse('https://hugo.localtest.me'),
      launchBrowser: (_) async => true,
    );
    addTearDown(controller.dispose);

    await controller.startSignIn(
      clientKind: AppAuthClientKind.AppAuthClientKindIos,
      callbackMode: AppAuthCallbackMode.AppAuthCallbackModeDeepLink,
    );
    final stateKey = authApi.lastStartRequest!.state;

    await controller.handleDeepLinkUri(
      Uri.parse('hugo://auth/callback?code=exc_mobile_ok&state=$stateKey'),
    );
    expect(controller.state.phase, AuthLoopbackPhase.signedIn);
    expect(authApi.lastExchangeRequest?.exchangeCode, 'exc_mobile_ok');

    // Deep-link base URI vs callback query parser edge cases.
    expect(validateDeepLinkBaseUri(Uri.parse('hugo://auth/callback')), isTrue);
    expect(validateDeepLinkBaseUri(Uri.parse('hugo://auth/callback?code=a&state=b')), isFalse);

    final valid = parseDeepLinkCallback(Uri.parse('hugo://auth/callback?code=abc&state=xyz'));
    expect(valid?.code, 'abc');
    expect(valid?.state, 'xyz');

    expect(parseDeepLinkCallback(Uri.parse('hugo://auth/callback?code=abc&state=xyz#frag')), isNull);
    expect(parseDeepLinkCallback(Uri.parse('hugo://other/callback?code=abc&state=xyz')), isNull);
    expect(parseDeepLinkCallback(Uri.parse('hugo://auth/wrong?code=abc&state=xyz')), isNull);
    expect(parseDeepLinkCallback(Uri.parse('hugo://auth/callback?code=abc&state=xyz&extra=1')), isNull);
    expect(parseDeepLinkCallback(Uri.parse('hugo://auth/callback?code=a&code=b&state=xyz')), isNull);
    expect(parseDeepLinkCallback(Uri.parse('hugo://auth/callback?code=abc')), isNull);
    expect(parseDeepLinkCallback(Uri.parse('hugo://auth/callback?state=xyz')), isNull);
    // Malformed percent-encoding and invalid UTF-8 sequences must return null, never throw.
    expect(parseDeepLinkCallback(Uri.parse('hugo://auth/callback?code=%FF&state=xyz')), isNull);
    expect(parseDeepLinkCallback(Uri.parse('hugo://auth/callback?code=abc&state=%E0%A4%A')), isNull);
    expect(parseDeepLinkCallback(Uri.parse('hugo://auth/callback?code=abc&state=%C0%AF')), isNull);
  });

  test('AC2 (deep_link idempotency & guards): duplicate/late/malformed deep links never clobber signedIn, cancelled, offline, or in-flight exchange', () async {
    // 1. Duplicate delivery after signedIn and concurrent delivery during exchange.
    final gate = Completer<void>();
    final authApi = _FakeAuthApi(exchangeGate: gate);
    final tokenStore = InMemoryAuthTokenStore();
    final controller = AuthLoopbackController(
      authApi: authApi,
      tokenStore: tokenStore,
      cloudBaseUri: Uri.parse('https://hugo.localtest.me'),
      launchBrowser: (_) async => true,
    );
    addTearDown(controller.dispose);

    await controller.startSignIn(
      clientKind: AppAuthClientKind.AppAuthClientKindIos,
      callbackMode: AppAuthCallbackMode.AppAuthCallbackModeDeepLink,
    );
    final stateKey = authApi.lastStartRequest!.state;
    final callbackUri = Uri.parse('hugo://auth/callback?code=exc_once&state=$stateKey');

    // Fire two concurrent OS deliveries while exchange is in flight.
    final first = controller.handleDeepLinkUri(callbackUri);
    final second = controller.handleDeepLinkUri(callbackUri);
    gate.complete();
    await Future.wait(<Future<void>>[first, second]);

    expect(controller.state.phase, AuthLoopbackPhase.signedIn);
    expect(authApi.exchangeCalls, 1);

    // Re-delivering the exact same deep link (e.g. tapping Open HuGo again) after signedIn is a no-op.
    await controller.handleDeepLinkUri(callbackUri);
    expect(controller.state.phase, AuthLoopbackPhase.signedIn);
    expect(controller.state.errorMessage, isNull);
    expect(authApi.exchangeCalls, 1);

    // 2. Late deep link after cancel() preserves cancelled phase.
    final authApi2 = _FakeAuthApi();
    final cancelledController = AuthLoopbackController(
      authApi: authApi2,
      tokenStore: InMemoryAuthTokenStore(),
      cloudBaseUri: Uri.parse('https://hugo.localtest.me'),
      launchBrowser: (_) async => true,
    );
    addTearDown(cancelledController.dispose);

    await cancelledController.startSignIn(
      clientKind: AppAuthClientKind.AppAuthClientKindIos,
      callbackMode: AppAuthCallbackMode.AppAuthCallbackModeDeepLink,
    );
    final sk2 = authApi2.lastStartRequest!.state;
    await cancelledController.cancel();
    expect(cancelledController.state.phase, AuthLoopbackPhase.cancelled);

    await cancelledController.handleDeepLinkUri(
      Uri.parse('hugo://auth/callback?code=exc_late&state=$sk2'),
    );
    expect(cancelledController.state.phase, AuthLoopbackPhase.cancelled);
    expect(authApi2.exchangeCalls, 0);

    // 3. Late deep link while offline preserves offline phase.
    final authApi3 = _FakeAuthApi();
    final offlineController = AuthLoopbackController(
      authApi: authApi3,
      tokenStore: InMemoryAuthTokenStore(),
      cloudBaseUri: Uri.parse('https://hugo.localtest.me'),
      launchBrowser: (_) async => true,
    );
    addTearDown(offlineController.dispose);

    await offlineController.startSignIn(
      clientKind: AppAuthClientKind.AppAuthClientKindIos,
      callbackMode: AppAuthCallbackMode.AppAuthCallbackModeDeepLink,
    );
    final sk3 = authApi3.lastStartRequest!.state;
    offlineController.setOnline(false);
    expect(offlineController.state.phase, AuthLoopbackPhase.offline);

    await offlineController.handleDeepLinkUri(
      Uri.parse('hugo://auth/callback?code=exc_offline&state=$sk3'),
    );
    expect(offlineController.state.phase, AuthLoopbackPhase.offline);
    expect(authApi3.exchangeCalls, 0);

    // 4. Malformed %FF / %ZZ deep links during waitingBrowser set error cleanly without throwing.
    final authApi4 = _FakeAuthApi();
    final badEncodingController = AuthLoopbackController(
      authApi: authApi4,
      tokenStore: InMemoryAuthTokenStore(),
      cloudBaseUri: Uri.parse('https://hugo.localtest.me'),
      launchBrowser: (_) async => true,
    );
    addTearDown(badEncodingController.dispose);

    await badEncodingController.startSignIn(
      clientKind: AppAuthClientKind.AppAuthClientKindIos,
      callbackMode: AppAuthCallbackMode.AppAuthCallbackModeDeepLink,
    );
    await badEncodingController.handleDeepLinkUri(
      Uri.parse('hugo://auth/callback?code=%FF&state=%E0%A4%A'),
    );
    expect(badEncodingController.state.phase, AuthLoopbackPhase.error);
    expect(badEncodingController.state.errorMessage, 'Invalid sign-in callback.');
    expect(authApi4.exchangeCalls, 0);

    await badEncodingController.startSignIn(
      clientKind: AppAuthClientKind.AppAuthClientKindIos,
      callbackMode: AppAuthCallbackMode.AppAuthCallbackModeDeepLink,
    );
    await badEncodingController.handleDeepLinkUri(
      Uri.parse('hugo://auth/callback?code=%ZZ&state=abc'),
    );
    expect(badEncodingController.state.phase, AuthLoopbackPhase.error);
    expect(badEncodingController.state.errorMessage, 'Invalid sign-in callback.');
    expect(authApi4.exchangeCalls, 0);
  });

  test('AC2 (initial manual submit): submitManualCode before startSignIn transitions to error instead of being ignored', () async {
    final authApi = _FakeAuthApi();
    final controller = AuthLoopbackController(
      authApi: authApi,
      tokenStore: InMemoryAuthTokenStore(),
      cloudBaseUri: Uri.parse('https://hugo.localtest.me'),
      launchBrowser: (_) async => true,
    );
    addTearDown(controller.dispose);

    await controller.submitManualCode('   ');
    expect(controller.state.phase, AuthLoopbackPhase.error);
    expect(
      controller.state.errorMessage,
      'Enter the verification code shown in your browser.',
    );

    await controller.submitManualCode('HUGO-1234-5678');
    expect(controller.state.phase, AuthLoopbackPhase.error);
    expect(controller.state.errorMessage, 'No active sign-in request.');
    expect(authApi.exchangeCalls, 0);
  });

  testWidgets('AC2 (browser launch failure): throw or false keeps waitingBrowser, loopback server open, and exposes link copy + manual input', (tester) async {
    String? copiedLink;
    final authApi = _FakeAuthApi();
    final tokenStore = InMemoryAuthTokenStore();
    final controller = AuthLoopbackController(
      authApi: authApi,
      tokenStore: tokenStore,
      cloudBaseUri: Uri.parse('https://hugo.localtest.me'),
      launchBrowser: (_) async => throw Exception('xdg-open failed'),
    );
    addTearDown(controller.dispose);

    await tester.pumpWidget(
      MaterialApp(
        home: AuthLoopbackScreen(
          controller: controller,
          onCopyLoginUrl: (u) async {
            copiedLink = u;
          },
        ),
      ),
    );

    await tester.runAsync(() async {
      await controller.startSignIn();
    });
    await tester.pumpAndSettle();

    expect(controller.state.phase, AuthLoopbackPhase.waitingBrowser);
    expect(controller.state.browserLaunchFailed, isTrue);
    expect(controller.state.callbackUri, isNotNull);
    expect(find.byKey(const Key('auth_loopback_login_url')), findsOneWidget);
    expect(find.byKey(const Key('auth_loopback_manual_code_input')), findsOneWidget);

    await tester.tap(find.byKey(const Key('auth_loopback_copy_login_url')));
    await tester.pumpAndSettle();
    expect(copiedLink, contains('/login?handoff='));

    // Also verify launchBrowser returning false (not throwing) preserves waitingBrowser + fallback link.
    final falseController = AuthLoopbackController(
      authApi: _FakeAuthApi(),
      tokenStore: InMemoryAuthTokenStore(),
      cloudBaseUri: Uri.parse('https://hugo.localtest.me'),
      launchBrowser: (_) async => false,
    );
    addTearDown(falseController.dispose);
    await tester.runAsync(() async {
      await falseController.startSignIn();
    });
    expect(falseController.state.phase, AuthLoopbackPhase.waitingBrowser);
    expect(falseController.state.browserLaunchFailed, isTrue);
    expect(falseController.state.callbackUri, isNotNull);
  });

  test('AC3 (lifecycle): dispose during in-flight exchange does not throw; cancel transitions to cancelled and ignores late POST', () async {
    await HttpOverrides.runWithHttpOverrides(() async {
      final gate = Completer<void>();
      final authApi = _FakeAuthApi(exchangeGate: gate);
      final tokenStore = InMemoryAuthTokenStore();

      // 1. Dispose during in-flight exchange: zero throw and zero notifications after dispose.
      final c1 = AuthLoopbackController(
        authApi: authApi,
        tokenStore: tokenStore,
        cloudBaseUri: Uri.parse('https://hugo.localtest.me'),
        launchBrowser: (_) async => true,
      );
      await c1.startSignIn(
        callbackMode: AppAuthCallbackMode.AppAuthCallbackModeManualCode,
      );
      var notificationsAfterDispose = 0;
      var disposed = false;
      c1.addListener(() {
        if (disposed) {
          notificationsAfterDispose++;
        }
      });

      final inflight = c1.submitManualCode('HUGO-DISP-0001');
      disposed = true;
      c1.dispose();
      gate.complete();
      await inflight;
      expect(notificationsAfterDispose, 0);

      // 2. Cancel closes loopback server, sets phase = cancelled, and prevents exchange.
      final authApi2 = _FakeAuthApi();
      final c2 = AuthLoopbackController(
        authApi: authApi2,
        tokenStore: tokenStore,
        cloudBaseUri: Uri.parse('https://hugo.localtest.me'),
        launchBrowser: (_) async => true,
      );
      addTearDown(c2.dispose);

      await c2.startSignIn();
      final cbUri = c2.state.callbackUri!;
      await c2.cancel();
      expect(c2.state.phase, AuthLoopbackPhase.cancelled);

      final client = HttpClient();
      addTearDown(client.close);
      await expectLater(client.postUrl(cbUri), throwsA(isA<SocketException>()));
      expect(authApi2.exchangeCalls, 0);
    }, _RealLoopbackHttpOverrides());
  });

  test('AC3: loopback listener refuses GET, wrong Origin, external callback URIs, and canonicalOrigin strips default ports', () async {
    await HttpOverrides.runWithHttpOverrides(() async {
      final state = generateStateKey();
      final hk = generateHandoffKeyPair();
      final server = await LoopbackAuthServer.bind(
        cloudBaseUri: Uri.parse('https://hugo.localtest.me:443'),
        state: state,
        handoffKey: hk.key,
      );
      addTearDown(server.close);

      final client = HttpClient();
      addTearDown(client.close);

      // GET must return 405 Method Not Allowed.
      final getReq = await client.getUrl(server.callbackUri);
      final getResp = await getReq.close();
      await getResp.drain<void>();
      expect(getResp.statusCode, HttpStatus.methodNotAllowed);

      // Wrong Origin must return 403 and no ACAO header.
      final badOriginReq = await client.postUrl(server.callbackUri);
      badOriginReq.headers.set('Origin', 'https://attacker.example');
      badOriginReq.headers.set(kHandoffKeyHeader, hk.key);
      badOriginReq.write(jsonEncode(<String, String>{
        'exchange_code': 'exc_any',
        'state': state,
      }));
      final badOriginResp = await badOriginReq.close();
      await badOriginResp.drain<void>();
      expect(badOriginResp.statusCode, HttpStatus.forbidden);
      expect(badOriginResp.headers.value('access-control-allow-origin'), isNull);

      // URI & origin validators.
      expect(canonicalOrigin(Uri.parse('https://hugo.localtest.me:443')), 'https://hugo.localtest.me');
      expect(canonicalOrigin(Uri.parse('http://hugo.localtest.me:80')), 'http://hugo.localtest.me');
      expect(canonicalOrigin(Uri.parse('https://hugo.localtest.me:8443')), 'https://hugo.localtest.me:8443');

      expect(
        validateLoopbackCallbackUri(Uri.parse('http://127.0.0.1:49215/auth/callback')),
        isTrue,
      );
      expect(
        validateLoopbackCallbackUri(Uri.parse('http://[::1]:49215/auth/callback')),
        isTrue,
      );
      expect(
        validateLoopbackCallbackUri(Uri.parse('http://localhost:49215/auth/callback')),
        isFalse,
      );
      expect(
        validateLoopbackCallbackUri(Uri.parse('https://evil.example/auth/callback')),
        isFalse,
      );
    }, _RealLoopbackHttpOverrides());
  });
}
