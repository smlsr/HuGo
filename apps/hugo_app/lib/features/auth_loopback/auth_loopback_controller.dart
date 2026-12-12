import 'dart:async';

import 'package:flutter/foundation.dart';
import 'package:hugo_api/hugo_api.dart';

import '../../data/api_provider.dart';
import 'loopback_server.dart';
import 'pkce.dart';

/// Lifecycle phase for the web-login-first app auth handoff.
enum AuthLoopbackPhase {
  idle,
  starting,
  waitingBrowser,
  exchanging,
  signedIn,
  error,
  offline,
}

/// Immutable UI state exposed by [AuthLoopbackController].
@immutable
class AuthLoopbackState {
  const AuthLoopbackState({
    this.phase = AuthLoopbackPhase.idle,
    this.handoffId,
    this.loginUri,
    this.callbackUri,
    this.accountId,
    this.errorMessage,
  });

  final AuthLoopbackPhase phase;
  final String? handoffId;
  final Uri? loginUri;
  final Uri? callbackUri;
  final String? accountId;
  final String? errorMessage;

  AuthLoopbackState copyWith({
    AuthLoopbackPhase? phase,
    String? handoffId,
    Uri? loginUri,
    Uri? callbackUri,
    String? accountId,
    String? errorMessage,
    bool clearError = false,
  }) {
    return AuthLoopbackState(
      phase: phase ?? this.phase,
      handoffId: handoffId ?? this.handoffId,
      loginUri: loginUri ?? this.loginUri,
      callbackUri: callbackUri ?? this.callbackUri,
      accountId: accountId ?? this.accountId,
      errorMessage: clearError ? null : (errorMessage ?? this.errorMessage),
    );
  }
}

/// Browser launcher callback injected by the platform shell.
typedef BrowserLauncher = Future<bool> Function(Uri loginUri);

/// Coordinates `startAppAuthHandoff` -> browser login -> `127.0.0.1` loopback
/// POST (or `hugo://auth/callback` / manual code fallback) ->
/// `exchangeAppAuthHandoff` -> [AuthTokenStore].
class AuthLoopbackController extends ChangeNotifier {
  AuthLoopbackController({
    required this.authApi,
    required this.tokenStore,
    required this.cloudBaseUri,
    required this.launchBrowser,
    bool isOnline = true,
  }) : _state = AuthLoopbackState(
          phase: isOnline ? AuthLoopbackPhase.idle : AuthLoopbackPhase.offline,
        );

  final AuthApi authApi;
  final AuthTokenStore tokenStore;
  final Uri cloudBaseUri;
  final BrowserLauncher launchBrowser;

  AuthLoopbackState _state;
  AuthLoopbackState get state => _state;

  LoopbackAuthServer? _server;
  PkcePair? _pkce;
  String? _stateKey;
  String? _handoffId;

  /// Updates connectivity state (for example when the device goes offline).
  void setOnline(bool online) {
    if (!online && _state.phase != AuthLoopbackPhase.signedIn) {
      _setState(_state.copyWith(phase: AuthLoopbackPhase.offline));
    } else if (online && _state.phase == AuthLoopbackPhase.offline) {
      _setState(_state.copyWith(phase: AuthLoopbackPhase.idle, clearError: true));
    }
  }

  /// Starts a web-login-first handoff. For desktop (`loopback_post`), opens an
  /// ephemeral `127.0.0.1:<port>/auth/callback` listener; for mobile (`deep_link`),
  /// registers `hugo://auth/callback`.
  Future<void> startSignIn({
    AppAuthClientKind clientKind = AppAuthClientKind.AppAuthClientKindDesktop,
    AppAuthCallbackMode callbackMode =
        AppAuthCallbackMode.AppAuthCallbackModeLoopbackPost,
    String? deviceName,
  }) async {
    if (_state.phase == AuthLoopbackPhase.offline) {
      return;
    }
    await _closeServer();

    _setState(
      const AuthLoopbackState(phase: AuthLoopbackPhase.starting),
    );

    final pkce = generatePkcePair();
    final stateKey = generateStateKey();
    _pkce = pkce;
    _stateKey = stateKey;

    Uri? callbackUri;
    var effectiveMode = callbackMode;

    if (callbackMode == AppAuthCallbackMode.AppAuthCallbackModeLoopbackPost) {
      try {
        final server = await LoopbackAuthServer.bind(
          cloudBaseUri: cloudBaseUri,
          stateKey: stateKey,
        );
        _server = server;
        callbackUri = server.callbackUri;
      } catch (_) {
        effectiveMode = AppAuthCallbackMode.AppAuthCallbackModeManualCode;
      }
    } else if (callbackMode == AppAuthCallbackMode.AppAuthCallbackModeDeepLink) {
      callbackUri = Uri.parse(kDeepLinkCallbackUrl);
    }

    try {
      final response = await authApi.startAppAuthHandoff(
        appAuthHandoffStartRequest: AppAuthHandoffStartRequest(
          clientKind: clientKind,
          callbackMode: effectiveMode,
          callbackUrl: callbackUri?.toString(),
          codeChallenge: pkce.challenge,
          codeChallengeMethod:
              AppAuthHandoffStartRequestCodeChallengeMethodEnum.S256,
          stateKey: stateKey,
          tokenClass: TokenClass.TokenClassInteractiveApp,
          deviceName: deviceName,
        ),
      );
      final data = response.data;
      if (data == null) {
        await _closeServer();
        _setState(
          const AuthLoopbackState(
            phase: AuthLoopbackPhase.error,
            errorMessage: 'Unable to start sign-in handoff.',
          ),
        );
        return;
      }

      _handoffId = data.handoffId;
      _server?.setExpectedHandoffId(data.handoffId);

      final loginUri = Uri.parse(data.loginUrl);
      _setState(
        AuthLoopbackState(
          phase: AuthLoopbackPhase.waitingBrowser,
          handoffId: data.handoffId,
          loginUri: loginUri,
          callbackUri: callbackUri,
        ),
      );

      unawaited(_listenForLoopback());
      await launchBrowser(loginUri);
    } catch (_) {
      await _closeServer();
      _setState(
        const AuthLoopbackState(
          phase: AuthLoopbackPhase.error,
          errorMessage: 'Could not reach HuGo to start sign-in.',
        ),
      );
    }
  }

  Future<void> _listenForLoopback() async {
    final server = _server;
    if (server == null) {
      return;
    }
    final payload = await server.onCallback;
    if (payload == null) {
      return;
    }
    await _closeServer();
    await _exchangeCode(payload.exchangeCode);
  }

  /// Handles mobile `hugo://auth/callback` delivery once the OS returns control.
  Future<void> handleDeepLinkCallback({
    required Uri callbackUri,
    required String exchangeCode,
    required String stateKey,
  }) async {
    if (!validateDeepLinkCallbackUri(callbackUri) ||
        _stateKey == null ||
        !constantTimeStringEquals(stateKey, _stateKey!)) {
      _setState(
        _state.copyWith(
          phase: AuthLoopbackPhase.error,
          errorMessage: 'Invalid sign-in callback.',
        ),
      );
      return;
    }
    await _exchangeCode(exchangeCode);
  }

  /// Exchanges a user-pasted one-time manual fallback code (`HUGO-XXXX-XXXX`).
  Future<void> submitManualCode(String rawCode) async {
    final code = rawCode.trim();
    if (code.isEmpty) {
      _setState(
        _state.copyWith(
          phase: AuthLoopbackPhase.error,
          errorMessage: 'Enter the verification code shown in your browser.',
        ),
      );
      return;
    }
    await _closeServer();
    await _exchangeCode(code);
  }

  Future<void> _exchangeCode(String exchangeCode) async {
    final handoffId = _handoffId;
    final pkce = _pkce;
    final stateKey = _stateKey;
    if (handoffId == null || pkce == null || stateKey == null) {
      _setState(
        const AuthLoopbackState(
          phase: AuthLoopbackPhase.error,
          errorMessage: 'No active sign-in request.',
        ),
      );
      return;
    }

    _setState(_state.copyWith(phase: AuthLoopbackPhase.exchanging, clearError: true));

    try {
      final response = await authApi.exchangeAppAuthHandoff(
        appAuthHandoffExchangeRequest: AppAuthHandoffExchangeRequest(
          handoffId: handoffId,
          exchangeCode: exchangeCode,
          codeVerifier: pkce.verifier,
          stateKey: stateKey,
        ),
      );
      final session = response.data;
      final accessToken = session?.accessToken;
      if (session == null || accessToken == null || accessToken.isEmpty) {
        _setState(
          _state.copyWith(
            phase: AuthLoopbackPhase.error,
            errorMessage: 'Sign-in exchange was refused. Please try again.',
          ),
        );
        return;
      }

      await tokenStore.write(
        AuthSessionTokens(
          accessToken: accessToken,
          refreshToken: session.refreshToken,
          expiresAt: session.expiresAt,
          accountId: session.accountId,
          sessionId: session.sessionId,
        ),
      );

      _setState(
        _state.copyWith(
          phase: AuthLoopbackPhase.signedIn,
          accountId: session.accountId,
          clearError: true,
        ),
      );
    } catch (_) {
      _setState(
        _state.copyWith(
          phase: AuthLoopbackPhase.error,
          errorMessage: 'Sign-in code was invalid or expired. Start sign-in again.',
        ),
      );
    }
  }

  Future<void> cancel() async {
    await _closeServer();
    _setState(const AuthLoopbackState(phase: AuthLoopbackPhase.idle));
  }

  Future<void> _closeServer() async {
    final s = _server;
    _server = null;
    if (s != null) {
      await s.close();
    }
  }

  void _setState(AuthLoopbackState next) {
    _state = next;
    notifyListeners();
  }

  @override
  void dispose() {
    unawaited(_closeServer());
    super.dispose();
  }
}
