import 'dart:convert';
import 'dart:io';

import 'package:dio/dio.dart';
import 'package:material_ui/material_ui.dart';
import 'package:flutter_test/flutter_test.dart';
import 'package:hugo_api/hugo_api.dart';
import 'package:hugo_app/data/api_provider.dart';
import 'package:hugo_app/features/auth_loopback/auth_loopback.dart';

class _FakeAuthApi extends AuthApi {
  _FakeAuthApi() : super(Dio());

  AppAuthHandoffStartRequest? lastStartRequest;
  AppAuthHandoffExchangeRequest? lastExchangeRequest;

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
        loginUrl: 'https://hugo.localtest.me/login?handoff=$handoffId',
        callbackMode: appAuthHandoffStartRequest.callbackMode,
        expiresIn: 300,
        expiresAt: DateTime.utc(2026, 12, 12, 12, 5),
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
    lastExchangeRequest = appAuthHandoffExchangeRequest;
    final expectedChallenge = computeS256Challenge(
      appAuthHandoffExchangeRequest.codeVerifier,
    );
    if (lastStartRequest == null ||
        expectedChallenge != lastStartRequest!.codeChallenge ||
        appAuthHandoffExchangeRequest.stateKey != lastStartRequest!.stateKey) {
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
  test('AC1: loopback POST delivers exchange_code, enforces exact-origin CORS, and persists session', () async {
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

      final httpClient = HttpClient();
      addTearDown(httpClient.close);

      final req = await httpClient.postUrl(callbackUri);
      req.headers.contentType = ContentType.json;
      req.headers.set('Origin', 'https://hugo.localtest.me');
      req.headers.set(kHandoffKeyHeader, startReq.stateKey);
      req.write(jsonEncode(<String, String>{
        'handoff_id': controller.state.handoffId!,
        'exchange_code': 'exc_loopback_dart_code',
        'state_key': startReq.stateKey,
      }));
      final resp = await req.close();
      await resp.drain<void>();

      expect(resp.statusCode, HttpStatus.ok);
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

  test('AC3: loopback listener refuses GET, wrong Origin, and external callback URIs', () async {
    await HttpOverrides.runWithHttpOverrides(() async {
      final stateKey = generateStateKey();
      final server = await LoopbackAuthServer.bind(
        cloudBaseUri: Uri.parse('https://hugo.localtest.me'),
        stateKey: stateKey,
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
      badOriginReq.write(jsonEncode(<String, String>{
        'exchange_code': 'exc_any',
        'state_key': stateKey,
      }));
      final badOriginResp = await badOriginReq.close();
      await badOriginResp.drain<void>();
      expect(badOriginResp.statusCode, HttpStatus.forbidden);
      expect(badOriginResp.headers.value('access-control-allow-origin'), isNull);

      // URI validator strictly allows 127.0.0.1 / [::1] and rejects localhost / external hosts.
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
      expect(
        validateDeepLinkCallbackUri(Uri.parse('hugo://auth/callback')),
        isTrue,
      );
      expect(
        validateDeepLinkCallbackUri(Uri.parse('hugo://auth/callback?token=leak')),
        isFalse,
      );
    }, _RealLoopbackHttpOverrides());
  });
}
