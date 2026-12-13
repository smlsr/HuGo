import 'dart:async';
import 'dart:convert';
import 'dart:io';

import 'package:dio/dio.dart';
import 'package:flutter/foundation.dart' show kReleaseMode;
import 'package:flutter_riverpod/flutter_riverpod.dart';
import 'package:hugo_api/hugo_api.dart';
import 'package:meta/meta.dart';

import '../../app/auth_state.dart';
import '../../app/screen_state.dart';
import '../../data/data.dart';
import '../../platform/build_info.dart';
import 'pkce.dart';

/// Outcome of an authentication step: an active [Session], a HTTP 202
/// multi-account [ChooserChallenge] (`AUTH-LOGIN-CHOOSER`), or an external
/// browser redirect (`302` from `/api/v1/auth/sso/start`).
sealed class LoginAuthOutcome {
  const LoginAuthOutcome();
}

@immutable
final class LoginSessionOutcome extends LoginAuthOutcome {
  const LoginSessionOutcome(this.session);

  final Session session;
}

@immutable
final class LoginChooserOutcome extends LoginAuthOutcome {
  const LoginChooserOutcome(this.challenge);

  final ChooserChallenge challenge;
}

@immutable
final class LoginRedirectOutcome extends LoginAuthOutcome {
  const LoginRedirectOutcome(this.redirectUri);

  final Uri redirectUri;
}

/// Active web-login PKCE handoff state (`CR-017`, `F30`).
@immutable
class LoginHandoffSession {
  const LoginHandoffSession({
    required this.handoffId,
    required this.authorizeUri,
    required this.callbackMode,
    required this.codeVerifier,
    required this.state,
    required this.handoffKey,
    required this.expiresAt,
    this.manualCode,
    this.loopbackPort,
    this.callbackUrl,
    this.loopbackFailed = false,
  });

  final String handoffId;
  final Uri authorizeUri;
  final AppAuthCallbackMode callbackMode;
  final String codeVerifier;
  final String state;
  final String handoffKey;
  final DateTime expiresAt;
  final String? manualCode;
  final int? loopbackPort;
  final String? callbackUrl;
  final bool loopbackFailed;

  LoginHandoffSession copyWith({
    String? manualCode,
    int? loopbackPort,
    String? callbackUrl,
    bool? loopbackFailed,
  }) {
    return LoginHandoffSession(
      handoffId: handoffId,
      authorizeUri: authorizeUri,
      callbackMode: callbackMode,
      codeVerifier: codeVerifier,
      state: state,
      handoffKey: handoffKey,
      expiresAt: expiresAt,
      manualCode: manualCode ?? this.manualCode,
      loopbackPort: loopbackPort ?? this.loopbackPort,
      callbackUrl: callbackUrl ?? this.callbackUrl,
      loopbackFailed: loopbackFailed ?? this.loopbackFailed,
    );
  }
}

/// Callback that launches an external browser URL for SSO / web-login handoff.
typedef LoginBrowserLauncher = Future<bool> Function(Uri uri);

/// Callback that retries delivering the loopback POST callback to `127.0.0.1`.
typedef LoginLoopbackRetry = Future<bool> Function(LoginHandoffSession session);

/// Gateway abstracting all generated `AuthApi` / `AuthRepository` calls for
/// `FL-LOGIN` so screens and controllers remain testable with fakes.
abstract interface class LoginAuthGateway {
  Future<List<PublicAuthProvider>> listPublicAuthProviders({
    String? accountSlug,
  });

  Future<LoginAuthOutcome> ssoStart({
    required String idp,
    String? returnTo,
    String? loginHint,
  });

  Future<LoginAuthOutcome> ssoCallback({
    String? code,
    String? state,
    String? error,
    String? errorDescription,
  });

  Future<LoginAuthOutcome> loginWithToken(Map<String, Object?> requestBody);

  Future<Session> chooseAccount({
    required String chooserTicket,
    required String accountId,
  });

  Future<Me> getMe();

  Future<AppAuthHandoffStartResponse> startAppAuthHandoff(
    AppAuthHandoffStartRequest request,
  );

  Future<AppAuthHandoffCompleteResponse> completeAppAuthHandoff(
    String handoffId,
    AppAuthHandoffCompleteRequest request,
  );

  Future<Session> exchangeAppAuthHandoff(
    AppAuthHandoffExchangeRequest request,
  );
}

/// Callback that binds an ephemeral loopback callback server on `127.0.0.1:0`.
typedef LoginLoopbackServerBinder = Future<LoopbackHandoffServer> Function({
  required Uri cloudBaseUri,
  required String expectedState,
});

/// Production gateway wired strictly to generated [HugoApi] and
/// [AuthRepository].
class ApiLoginAuthGateway implements LoginAuthGateway {
  ApiLoginAuthGateway({
    required HugoApi api,
    required this.authRepository,
    required this.tokenStore,
    DateTime Function()? clock,
  })  : _dio = api.dio,
        _authApi = api.getAuthApi(),
        _meApi = api.getMeApi(),
        _clock = clock ?? DateTime.now;

  final Dio _dio;
  final AuthApi _authApi;
  final MeApi _meApi;
  final AuthRepository authRepository;
  final AuthTokenStore tokenStore;
  final DateTime Function() _clock;

  static bool _acceptNonChooser2xx(int? status) =>
      status != null && status >= 200 && status < 300 && status != 202;

  @override
  Future<List<PublicAuthProvider>> listPublicAuthProviders({
    String? accountSlug,
  }) async {
    try {
      final resp = await _authApi.listPublicAuthProviders(
        accountSlug: accountSlug,
      );
      return List<PublicAuthProvider>.unmodifiable(
        resp.data?.items ?? const <PublicAuthProvider>[],
      );
    } on DioException catch (err) {
      throw HugoApiException.fromDio(err);
    }
  }

  @override
  Future<LoginAuthOutcome> ssoStart({
    required String idp,
    String? returnTo,
    String? loginHint,
  }) async {
    // Launch `/api/v1/auth/sso/start` directly in the system browser so the
    // `hugo_sso_return` cookie is set in the browser jar rather than trapped in
    // Dio, preserving `idp`, `return_to`, and `login_hint` without following
    // the 302 into IdP HTML inside Dio.
    final baseUri = Uri.tryParse(_dio.options.baseUrl) ??
        Uri.parse(HugoApi.basePath);
    final startUri = buildSsoStartUri(
      baseUri,
      idp: idp,
      returnTo: returnTo,
      loginHint: loginHint,
    );
    return LoginRedirectOutcome(startUri);
  }

  @override
  Future<LoginAuthOutcome> ssoCallback({
    String? code,
    String? state,
    String? error,
    String? errorDescription,
  }) async {
    try {
      final resp = await _authApi.ssoCallback(
        code: code,
        state: state,
        error: error,
        errorDescription: errorDescription,
        validateStatus: _acceptNonChooser2xx,
      );
      return await _decodeSessionOrChooser(resp.statusCode, resp.data);
    } on DioException catch (err) {
      final chooser = _tryDecodeChooserFromDio(err);
      if (chooser != null) return LoginChooserOutcome(chooser);
      throw HugoApiException.fromDio(err);
    }
  }

  @override
  Future<LoginAuthOutcome> loginWithToken(
    Map<String, Object?> requestBody,
  ) async {
    try {
      final resp = await _authApi.login(
        requestBody: requestBody,
        idempotencyKey: resolveIdempotencyKey(null),
        validateStatus: _acceptNonChooser2xx,
      );
      return await _decodeSessionOrChooser(resp.statusCode, resp.data);
    } on DioException catch (err) {
      final chooser = _tryDecodeChooserFromDio(err);
      if (chooser != null) return LoginChooserOutcome(chooser);
      throw HugoApiException.fromDio(err);
    }
  }

  @override
  Future<Session> chooseAccount({
    required String chooserTicket,
    required String accountId,
  }) async {
    final map = await authRepository.chooseAccount(<String, Object?>{
      'chooser_ticket': chooserTicket,
      'account_id': accountId,
    });
    return Session.fromJson(Map<String, dynamic>.from(map));
  }

  @override
  Future<Me> getMe() async {
    try {
      final resp = await _meApi.getMe();
      final me = resp.data;
      if (me == null) {
        throw const HugoApiException(
          message: 'Empty profile returned from /api/v1/me',
          statusCode: 500,
        );
      }
      return me;
    } on DioException catch (err) {
      throw HugoApiException.fromDio(err);
    }
  }

  @override
  Future<AppAuthHandoffStartResponse> startAppAuthHandoff(
    AppAuthHandoffStartRequest request,
  ) async {
    try {
      final resp = await _authApi.startAppAuthHandoff(
        appAuthHandoffStartRequest: request,
        idempotencyKey: resolveIdempotencyKey(null),
      );
      return resp.data!;
    } on DioException catch (err) {
      throw HugoApiException.fromDio(err);
    }
  }

  @override
  Future<AppAuthHandoffCompleteResponse> completeAppAuthHandoff(
    String handoffId,
    AppAuthHandoffCompleteRequest request,
  ) async {
    try {
      final resp = await _authApi.completeAppAuthHandoff(
        handoffId: handoffId,
        appAuthHandoffCompleteRequest: request,
        idempotencyKey: resolveIdempotencyKey(null),
      );
      return resp.data!;
    } on DioException catch (err) {
      throw HugoApiException.fromDio(err);
    }
  }

  @override
  Future<Session> exchangeAppAuthHandoff(
    AppAuthHandoffExchangeRequest request,
  ) async {
    try {
      final resp = await _authApi.exchangeAppAuthHandoff(
        appAuthHandoffExchangeRequest: request,
        idempotencyKey: resolveIdempotencyKey(null),
      );
      final session = resp.data!;
      await _persistSession(session);
      return session;
    } on DioException catch (err) {
      throw HugoApiException.fromDio(err);
    }
  }

  Future<LoginAuthOutcome> _decodeSessionOrChooser(
    int? statusCode,
    Session? session, {
    Object? rawData,
  }) async {
    if (statusCode == 202) {
      final chooser = _tryDecodeChooserPayload(rawData);
      if (chooser != null) {
        return LoginChooserOutcome(chooser);
      }
      throw const HugoApiException(
        message: 'Select an account to finish signing in.',
        statusCode: 202,
      );
    }
    if (session != null &&
        session.accessToken != null &&
        session.accessToken!.isNotEmpty) {
      await _persistSession(session);
      return LoginSessionOutcome(session);
    }
    throw HugoApiException(
      message: 'Sign-in did not return an active session.',
      statusCode: statusCode,
    );
  }

  ChooserChallenge? _tryDecodeChooserFromDio(DioException err) {
    if (err.response?.statusCode == 202) {
      return _tryDecodeChooserPayload(err.response?.data);
    }
    return null;
  }

  ChooserChallenge? _tryDecodeChooserPayload(Object? raw) {
    final map = _coerceJsonMap(raw);
    if (map == null) return null;
    try {
      return ChooserChallenge.fromJson(map);
    } catch (_) {
      return null;
    }
  }

  Map<String, dynamic>? _coerceJsonMap(Object? raw) {
    if (raw is Map) {
      return Map<String, dynamic>.from(raw);
    }
    if (raw is String && raw.trim().isNotEmpty) {
      try {
        final decoded = jsonDecode(raw);
        if (decoded is Map) {
          return Map<String, dynamic>.from(decoded);
        }
      } catch (_) {
        return null;
      }
    }
    return null;
  }

  Future<void> _persistSession(Session session) async {
    final parsed = HugoAuthInterceptor.parseRefreshedTokens(
      Map<String, Object?>.from(session.toJson()),
      previous: const AuthSessionTokens(accessToken: ''),
      now: _clock(),
    );
    if (parsed != null) {
      await tokenStore.write(parsed);
    }
  }
}

/// Default providers surfaced before network discovery settles or when running
/// in hermetic shell tests without an auth backend.
List<PublicAuthProvider> defaultFallbackAuthProviders() =>
    List<PublicAuthProvider>.unmodifiable(<PublicAuthProvider>[
      PublicAuthProvider(
        idp: 'sso',
        displayName: 'Continue with SSO',
        providerPreset: OidcProviderPreset.OidcProviderPresetOkta,
        jitProvision: false,
        startUrl: '/api/v1/auth/sso/start?idp=sso',
      ),
      PublicAuthProvider(
        idp: 'google',
        displayName: 'Sign in with Google',
        providerPreset: OidcProviderPreset.OidcProviderPresetGoogle,
        jitProvision: true,
        startUrl: '/api/v1/auth/sso/start?idp=google',
      ),
    ]);

/// Immutable state for `S01` Sign in (`FL-LOGIN`).
@immutable
class LoginState {
  const LoginState({
    required this.status,
    this.providers = const <PublicAuthProvider>[],
    this.chooserChallenge,
    this.handoff,
    this.signedInMe,
    this.busy = false,
    this.errorMessage,
    this.noticeMessage,
    this.lastRedirectUri,
  });

  factory LoginState.initial() => LoginState(
        status: HugoScreenStatus.ready,
        providers: defaultFallbackAuthProviders(),
      );

  final HugoScreenStatus status;
  final List<PublicAuthProvider> providers;
  final ChooserChallenge? chooserChallenge;
  final LoginHandoffSession? handoff;
  final Me? signedInMe;
  final bool busy;
  final String? errorMessage;
  final String? noticeMessage;
  final Uri? lastRedirectUri;

  PublicAuthProvider? get googleProvider {
    for (final provider in providers) {
      if (provider.providerPreset ==
              OidcProviderPreset.OidcProviderPresetGoogle ||
          provider.idp.toLowerCase() == 'google') {
        return provider;
      }
    }
    return null;
  }

  List<PublicAuthProvider> get enterpriseProviders => providers
      .where(
        (PublicAuthProvider p) =>
            p.providerPreset != OidcProviderPreset.OidcProviderPresetGoogle &&
            p.idp.toLowerCase() != 'google',
      )
      .toList(growable: false);

  LoginState copyWith({
    HugoScreenStatus? status,
    List<PublicAuthProvider>? providers,
    ChooserChallenge? chooserChallenge,
    bool clearChooser = false,
    LoginHandoffSession? handoff,
    bool clearHandoff = false,
    Me? signedInMe,
    bool clearSignedInMe = false,
    bool? busy,
    String? errorMessage,
    bool clearError = false,
    String? noticeMessage,
    bool clearNotice = false,
    Uri? lastRedirectUri,
  }) {
    return LoginState(
      status: status ?? this.status,
      providers: providers ?? this.providers,
      chooserChallenge:
          clearChooser ? null : (chooserChallenge ?? this.chooserChallenge),
      handoff: clearHandoff ? null : (handoff ?? this.handoff),
      signedInMe: clearSignedInMe ? null : (signedInMe ?? this.signedInMe),
      busy: busy ?? this.busy,
      errorMessage: clearError ? null : (errorMessage ?? this.errorMessage),
      noticeMessage: clearNotice ? null : (noticeMessage ?? this.noticeMessage),
      lastRedirectUri: lastRedirectUri ?? this.lastRedirectUri,
    );
  }
}

final loginAuthGatewayProvider = Provider<LoginAuthGateway>((ref) {
  return ApiLoginAuthGateway(
    api: ref.watch(hugoApiProvider),
    authRepository: ref.watch(authRepositoryProvider),
    tokenStore: ref.watch(authTokenStoreProvider),
  );
});

Future<bool> defaultSystemBrowserLauncher(Uri uri) async {
  // Never spawn an external OS browser inside headless flutter_test runs.
  if (HttpOverrides.current != null) return true;
  final scheme = uri.scheme.toLowerCase();
  if (scheme != 'https' && scheme != 'http') return false;
  try {
    if (Platform.isMacOS) {
      await Process.start('open', <String>[uri.toString()]);
      return true;
    }
    if (Platform.isLinux) {
      await Process.start('xdg-open', <String>[uri.toString()]);
      return true;
    }
    if (Platform.isWindows) {
      await Process.start(
        'cmd',
        <String>['/c', 'start', '', uri.toString()],
      );
      return true;
    }
  } catch (_) {
    return false;
  }
  return false;
}

final loginBrowserLauncherProvider = Provider<LoginBrowserLauncher>(
  (ref) => defaultSystemBrowserLauncher,
);

final loginLoopbackServerBinderProvider = Provider<LoginLoopbackServerBinder>(
  (ref) => LoopbackHandoffServer.bind,
);

/// Feature gate for CR-017 browser loopback handoff (`CAP-AUTH-WEB-LOOPBACK`).
/// Even when enabled, `501 not_implemented` from a backend where the capability
/// has not yet landed degrades gracefully to standard SSO / fallback guidance.
final loginLoopbackHandoffEnabledProvider = Provider<bool>((ref) => true);

final loginLoopbackRetryProvider = Provider<LoginLoopbackRetry>(
  (ref) => (LoginHandoffSession _) async => true,
);

final loginAutoLoadProvidersProvider = Provider<bool>((ref) => true);

final loginNonProdTokenEnabledProvider = Provider<bool>(
  (ref) => !kReleaseMode,
);

/// Riverpod controller powering `S01` Sign in (`FL-LOGIN`).
class LoginController extends Notifier<LoginState> {
  LoopbackHandoffServer? _loopbackServer;
  int _handoffGeneration = 0;

  @override
  LoginState build() {
    ref.onDispose(() {
      _handoffGeneration++;
      unawaited(_closeLoopbackServer());
    });
    if (ref.watch(loginAutoLoadProvidersProvider)) {
      Future<void>.microtask(() {
        if (!ref.mounted) return;
        unawaited(loadProviders(silentFallback: true));
      });
    }
    final connectivity = ref.watch(connectivityStatusProvider);
    if (connectivity == ConnectivityStatus.offline) {
      return LoginState.initial().copyWith(status: HugoScreenStatus.offline);
    }
    return LoginState.initial();
  }

  Future<void> _closeLoopbackServer() async {
    final active = _loopbackServer;
    _loopbackServer = null;
    if (active != null) {
      await active.close();
    }
  }

  Future<void> loadProviders({
    String? accountSlug,
    bool silentFallback = false,
  }) async {
    if (!silentFallback) {
      state = state.copyWith(
        status: HugoScreenStatus.loading,
        clearError: true,
        clearNotice: true,
      );
    }
    final gateway = ref.read(loginAuthGatewayProvider);
    try {
      final providers = await gateway.listPublicAuthProviders(
        accountSlug: accountSlug,
      );
      if (!ref.mounted) return;
      if (providers.isEmpty) {
        state = state.copyWith(
          status: HugoScreenStatus.empty,
          providers: const <PublicAuthProvider>[],
          clearError: true,
        );
        return;
      }
      state = state.copyWith(
        status: HugoScreenStatus.ready,
        providers: providers,
        clearError: true,
      );
    } on HugoApiException catch (err) {
      if (!ref.mounted) return;
      if (err.isOffline) {
        state = state.copyWith(
          status: HugoScreenStatus.offline,
          errorMessage: err.message,
        );
        return;
      }
      // Keep default provider buttons usable during unmocked hermetic boots
      // when no RFC 9457 Problem body was returned by a backend.
      if (silentFallback && err.problem == null) {
        state = state.copyWith(
          status: HugoScreenStatus.ready,
          providers: state.providers.isEmpty
              ? defaultFallbackAuthProviders()
              : state.providers,
        );
        return;
      }
      state = state.copyWith(
        status: HugoScreenStatus.error,
        errorMessage: _formatError(err),
      );
    } catch (err) {
      if (!ref.mounted) return;
      if (silentFallback) return;
      state = state.copyWith(
        status: HugoScreenStatus.error,
        errorMessage: 'Unable to load sign-in providers.',
      );
    }
  }

  /// Starts enterprise OIDC SSO (`login-sso`) or Google OIDC (`login-google`).
  Future<bool> startProviderSignIn({
    required String idp,
    String? returnTo,
    String? loginHint,
    bool preferLoopbackHandoff = false,
  }) async {
    if (state.busy) return false;
    state = state.copyWith(
      busy: true,
      clearError: true,
      clearNotice: true,
    );

    if (preferLoopbackHandoff) {
      return startLoopbackHandoff(idp: idp);
    }

    final gateway = ref.read(loginAuthGatewayProvider);
    final launcher = ref.read(loginBrowserLauncherProvider);
    final endpoint = ref.read(hugoEndpointProvider);

    try {
      final outcome = await gateway.ssoStart(
        idp: idp,
        returnTo: returnTo,
        loginHint: loginHint,
      );
      if (!ref.mounted) return false;
      final completed = await _handleAuthOutcome(outcome);
      return completed;
    } on HugoApiException catch (err) {
      if (!ref.mounted) return false;
      // HTTP 302/303/307 redirect fallback opens `/api/v1/auth/sso/start` in
      // the system browser preserving `return_to` and `login_hint`.
      if (err.statusCode == 302 ||
          err.statusCode == 303 ||
          err.statusCode == 307) {
        final startUri = buildSsoStartUri(
          endpoint.baseUri,
          idp: idp,
          returnTo: returnTo,
          loginHint: loginHint,
        );
        await launcher(startUri);
        state = state.copyWith(
          busy: false,
          status: HugoScreenStatus.ready,
          lastRedirectUri: startUri,
          noticeMessage: 'Redirecting to identity provider...',
        );
        return false;
      }
      _recordFailure(err, outcome: 'login_sso_failed');
      return false;
    } catch (_) {
      if (!ref.mounted) return false;
      state = state.copyWith(
        busy: false,
        status: HugoScreenStatus.error,
        errorMessage: 'Sign-in could not be started. Retry or pick another provider.',
      );
      return false;
    }
  }

  /// Initiates a CR-017 PKCE S256 web-login app handoff (`startAppAuthHandoff`),
  /// binding an ephemeral `127.0.0.1:0` loopback HTTP receiver when
  /// [callbackMode] is `loopback_post`, validating `state_key`/`state` and
  /// `handoff_id`, and passing [idp] to the browser login URL.
  Future<bool> startLoopbackHandoff({
    String? idp,
    AppAuthClientKind clientKind = AppAuthClientKind.AppAuthClientKindDesktop,
    AppAuthCallbackMode callbackMode =
        AppAuthCallbackMode.AppAuthCallbackModeLoopbackPost,
  }) async {
    if (!ref.read(loginLoopbackHandoffEnabledProvider)) {
      state = state.copyWith(
        busy: false,
        status: HugoScreenStatus.ready,
        noticeMessage:
            'Browser loopback sign-in is disabled. Use SSO sign-in instead.',
      );
      return false;
    }

    final generation = ++_handoffGeneration;
    await _closeLoopbackServer();
    if (!ref.mounted || generation != _handoffGeneration) return false;

    final gateway = ref.read(loginAuthGatewayProvider);
    final launcher = ref.read(loginBrowserLauncherProvider);
    final endpoint = ref.read(hugoEndpointProvider);
    final buildInfo = ref.read(buildInfoProvider);
    final pkce = generateLoginPkcePair();
    final correlationState = generateLoginState();
    final handoffKey = generateHandoffKey();
    final handoffKeyHash = computeHandoffKeyHash(handoffKey);

    LoopbackHandoffServer? server;
    int? boundPort;
    String? callbackUrl;
    var effectiveMode = callbackMode;

    if (callbackMode == AppAuthCallbackMode.AppAuthCallbackModeLoopbackPost) {
      try {
        final binder = ref.read(loginLoopbackServerBinderProvider);
        server = await binder(
          cloudBaseUri: endpoint.baseUri,
          expectedState: correlationState,
        );
        if (!ref.mounted || generation != _handoffGeneration) {
          await server.close();
          return false;
        }
        _loopbackServer = server;
        boundPort = server.port;
        callbackUrl = server.callbackUri.toString();
      } catch (_) {
        effectiveMode = AppAuthCallbackMode.AppAuthCallbackModeManualCode;
      }
    } else if (callbackMode == AppAuthCallbackMode.AppAuthCallbackModeDeepLink) {
      callbackUrl = kDeepLinkCallbackUrl;
    }

    try {
      final resp = await gateway.startAppAuthHandoff(
        AppAuthHandoffStartRequest(
          clientKind: clientKind,
          callbackMode: effectiveMode,
          loopbackPort: effectiveMode ==
                  AppAuthCallbackMode.AppAuthCallbackModeLoopbackPost
              ? boundPort
              : null,
          callbackUrl: callbackUrl,
          codeChallenge: pkce.challenge,
          codeChallengeMethod:
              AppAuthHandoffStartRequestCodeChallengeMethodEnum.S256,
          state: correlationState,
          handoffKeyHash: handoffKeyHash,
          appVersion: buildInfo.version,
        ),
      );
      if (!ref.mounted || generation != _handoffGeneration) {
        await _closeLoopbackServer();
        return false;
      }
      server?.setExpectedHandoffId(resp.handoffId);

      final authorizeUri = buildAuthorizeUriWithFragment(
        resp.authorizeUrl,
        handoffKey,
        idp: idp,
      );
      final launched = await launcher(authorizeUri);
      if (!ref.mounted || generation != _handoffGeneration) {
        await _closeLoopbackServer();
        return false;
      }
      final session = LoginHandoffSession(
        handoffId: resp.handoffId,
        authorizeUri: authorizeUri,
        callbackMode: resp.callbackMode,
        codeVerifier: pkce.verifier,
        state: correlationState,
        handoffKey: handoffKey,
        expiresAt: resp.expiresAt,
        loopbackPort: boundPort,
        callbackUrl: callbackUrl,
        loopbackFailed: !launched,
      );
      state = state.copyWith(
        busy: false,
        status: HugoScreenStatus.ready,
        handoff: session,
        lastRedirectUri: authorizeUri,
        noticeMessage: launched
            ? 'Finish signing in in your browser, or use the one-time code fallback.'
            : 'Browser could not open automatically. Copy the fallback code or retry loopback.',
      );
      if (server != null) {
        unawaited(_awaitLoopbackCallback(server, generation));
      }
      return true;
    } on HugoApiException catch (err) {
      await _closeLoopbackServer();
      if (!ref.mounted) return false;
      if (err.statusCode == 501) {
        state = state.copyWith(
          busy: false,
          status: HugoScreenStatus.ready,
          clearError: true,
          noticeMessage:
              'Browser loopback handoff is not enabled on this server yet (501). Use direct SSO sign-in.',
        );
        return false;
      }
      _recordFailure(err, outcome: 'login_handoff_start_failed');
      return false;
    }
  }

  Future<void> _awaitLoopbackCallback(
    LoopbackHandoffServer server,
    int generation,
  ) async {
    final payload = await server.onCallback;
    if (payload == null || !ref.mounted || generation != _handoffGeneration) {
      return;
    }
    await _closeLoopbackServer();
    if (!ref.mounted || generation != _handoffGeneration) return;
    await exchangeHandoffCode(payload.exchangeCode);
  }

  /// Records a completed handoff payload (for `/auth/app-complete` manual
  /// fallback display or testing loopback retries).
  void attachCompletedHandoff(AppAuthHandoffCompleteResponse response) {
    final active = state.handoff;
    if (active == null) {
      state = state.copyWith(
        handoff: LoginHandoffSession(
          handoffId: response.handoffId,
          authorizeUri: Uri.parse('/auth/app-complete'),
          callbackMode: response.callbackMode,
          codeVerifier: '',
          state: response.state,
          handoffKey: '',
          expiresAt: response.expiresAt,
          manualCode: response.manualCode,
          loopbackPort: response.loopbackPort,
          callbackUrl: response.callbackUrl,
          loopbackFailed: true,
        ),
      );
      return;
    }
    state = state.copyWith(
      handoff: active.copyWith(
        manualCode: response.manualCode,
        loopbackPort: response.loopbackPort,
        callbackUrl: response.callbackUrl,
      ),
    );
  }

  /// Retries delivering the `127.0.0.1` loopback POST callback
  /// (`app-complete-retry-loopback`).
  Future<bool> retryLoopbackDelivery() async {
    final handoff = state.handoff;
    if (handoff == null || state.busy) return false;
    state = state.copyWith(busy: true, clearError: true, clearNotice: true);
    final retryFn = ref.read(loginLoopbackRetryProvider);
    try {
      final delivered = await retryFn(handoff);
      if (!ref.mounted) return false;
      state = state.copyWith(
        busy: false,
        handoff: handoff.copyWith(loopbackFailed: !delivered),
        noticeMessage: delivered
            ? 'Loopback sign-in handoff delivered to desktop app.'
            : 'Loopback delivery was blocked. Copy the one-time fallback code instead.',
      );
      return delivered;
    } catch (_) {
      if (!ref.mounted) return false;
      state = state.copyWith(
        busy: false,
        handoff: handoff.copyWith(loopbackFailed: true),
        noticeMessage:
            'Loopback delivery failed. Copy the one-time fallback code instead.',
      );
      return false;
    }
  }

  /// Marks the manual fallback code as copied (`app-complete-manual-copy`).
  void markManualCodeCopied() {
    state = state.copyWith(
      noticeMessage: 'One-time fallback code copied.',
    );
  }

  /// Exchanges a one-time manual code or loopback `exchange_code` for a
  /// [Session] (`exchangeAppAuthHandoff`).
  Future<bool> exchangeHandoffCode(String code) async {
    final trimmed = code.trim();
    final handoff = state.handoff;
    if (trimmed.isEmpty || handoff == null || state.busy) return false;
    state = state.copyWith(busy: true, clearError: true, clearNotice: true);

    final gateway = ref.read(loginAuthGatewayProvider);
    try {
      final session = await gateway.exchangeAppAuthHandoff(
        AppAuthHandoffExchangeRequest(
          handoffId: handoff.handoffId,
          exchangeCode: trimmed,
          codeVerifier: handoff.codeVerifier,
          state: handoff.state,
          handoffKey: handoff.handoffKey,
        ),
      );
      if (!ref.mounted) return false;
      return await _finalizeSession(session);
    } on HugoApiException catch (err) {
      if (!ref.mounted) return false;
      _recordFailure(err, outcome: 'login_handoff_exchange_failed');
      return false;
    }
  }

  /// Completes an OIDC callback (`ssoCallback`).
  Future<bool> completeSsoCallback({
    String? code,
    String? stateParam,
    String? error,
    String? errorDescription,
  }) async {
    if (state.busy) return false;
    state = state.copyWith(busy: true, clearError: true, clearNotice: true);
    final gateway = ref.read(loginAuthGatewayProvider);
    try {
      final outcome = await gateway.ssoCallback(
        code: code,
        state: stateParam,
        error: error,
        errorDescription: errorDescription,
      );
      if (!ref.mounted) return false;
      return await _handleAuthOutcome(outcome);
    } on HugoApiException catch (err) {
      if (!ref.mounted) return false;
      _recordFailure(err, outcome: 'login_sso_callback_failed');
      return false;
    }
  }

  /// Signs in using a non-prod test token (`POST /api/v1/auth/login`).
  Future<bool> loginWithTestToken(String token, {String? accountSlug}) async {
    final trimmed = token.trim();
    if (trimmed.isEmpty || state.busy) return false;
    state = state.copyWith(busy: true, clearError: true, clearNotice: true);
    final gateway = ref.read(loginAuthGatewayProvider);
    try {
      final outcome = await gateway.loginWithToken(<String, Object?>{
        'token': trimmed,
        if (accountSlug != null && accountSlug.trim().isNotEmpty)
          'account_slug': accountSlug.trim(),
      });
      if (!ref.mounted) return false;
      return await _handleAuthOutcome(outcome);
    } on HugoApiException catch (err) {
      if (!ref.mounted) return false;
      _recordFailure(err, outcome: 'login_token_failed');
      return false;
    }
  }

  /// Selects an account from a multi-account [ChooserChallenge]
  /// (`login-account-pick`).
  Future<bool> pickAccount(ChooserAccount account) async {
    final challenge = state.chooserChallenge;
    if (challenge == null || state.busy) return false;
    state = state.copyWith(busy: true, clearError: true, clearNotice: true);
    final gateway = ref.read(loginAuthGatewayProvider);
    try {
      final session = await gateway.chooseAccount(
        chooserTicket: challenge.chooserTicket,
        accountId: account.accountId,
      );
      if (!ref.mounted) return false;
      return await _finalizeSession(session);
    } on HugoApiException catch (err) {
      if (!ref.mounted) return false;
      _recordFailure(err, outcome: 'login_choose_account_failed');
      return false;
    }
  }

  /// Resets an error state back to the provider list (`login-error-retry`).
  void retryFromError() {
    state = state.copyWith(
      status: state.providers.isEmpty
          ? HugoScreenStatus.empty
          : HugoScreenStatus.ready,
      clearError: true,
      clearNotice: true,
      clearChooser: true,
      busy: false,
    );
  }

  /// Directly sets a chooser challenge (e.g. from redirect handoff or tests).
  void presentChooser(ChooserChallenge challenge) {
    state = state.copyWith(
      status: HugoScreenStatus.ready,
      chooserChallenge: challenge,
      busy: false,
      clearError: true,
    );
  }

  /// Sets screen status explicitly for deterministic state transitions.
  void setStatus(HugoScreenStatus status, {String? errorMessage}) {
    state = state.copyWith(
      status: status,
      errorMessage: errorMessage,
      clearError: errorMessage == null,
      busy: false,
    );
  }

  Future<bool> _handleAuthOutcome(LoginAuthOutcome outcome) async {
    switch (outcome) {
      case LoginSessionOutcome(:final session):
        return _finalizeSession(session);
      case LoginChooserOutcome(:final challenge):
        state = state.copyWith(
          busy: false,
          status: HugoScreenStatus.ready,
          chooserChallenge: challenge,
          clearError: true,
          noticeMessage: 'Select a workspace account to continue.',
        );
        return false;
      case LoginRedirectOutcome(:final redirectUri):
        final launcher = ref.read(loginBrowserLauncherProvider);
        await launcher(redirectUri);
        if (!ref.mounted) return false;
        state = state.copyWith(
          busy: false,
          status: HugoScreenStatus.ready,
          lastRedirectUri: redirectUri,
          noticeMessage: 'Redirecting to identity provider...',
        );
        return false;
    }
  }

  Future<bool> _finalizeSession(Session session) async {
    final gateway = ref.read(loginAuthGatewayProvider);
    Me? me;
    try {
      me = await gateway.getMe();
    } catch (_) {
      me = null;
    }
    if (!ref.mounted) return false;
    final accountId = me?.accountId ?? session.accountId ?? '';
    final userId = me?.userId ?? session.userId;
    final displayName =
        me?.displayName ?? me?.name ?? session.displayName;

    ref.read(authStateProvider.notifier).signIn(
          accountId: accountId,
          userId: userId,
          displayName: displayName,
        );
    ref.read(hugoDataEventEmitterProvider).info(
          msg: 'sign-in completed',
          outcome: 'login_succeeded',
          accountId: accountId,
        );
    state = state.copyWith(
      busy: false,
      status: HugoScreenStatus.ready,
      signedInMe: me,
      clearChooser: true,
      clearHandoff: true,
      clearError: true,
      noticeMessage: 'Signed in.',
    );
    return true;
  }

  void _recordFailure(HugoApiException err, {required String outcome}) {
    // Never log tokens, secrets, passwords, or e-mail on auth refusal.
    ref.read(hugoDataEventEmitterProvider).warn(
          msg: 'sign-in refused or unreachable',
          outcome: outcome,
        );
    state = state.copyWith(
      busy: false,
      status: err.isOffline ? HugoScreenStatus.offline : HugoScreenStatus.error,
      errorMessage: _formatError(err),
    );
  }

  String _formatError(HugoApiException err) {
    if (err.statusCode == 401) {
      return 'Sign-in could not be verified. Check your identity provider or retry.';
    }
    if (err.statusCode == 403) {
      return 'Access denied (403). Your account does not have permission to sign in here.';
    }
    if (err.isOffline) {
      return 'Offline — unable to reach the authentication server.';
    }
    return err.message;
  }
}

final loginControllerProvider =
    NotifierProvider<LoginController, LoginState>(LoginController.new);
