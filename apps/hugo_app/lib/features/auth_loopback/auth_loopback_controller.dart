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
  cancelled,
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
    this.browserLaunchFailed = false,
  });

  final AuthLoopbackPhase phase;
  final String? handoffId;
  final Uri? loginUri;
  final Uri? callbackUri;
  final String? accountId;
  final String? errorMessage;
  final bool browserLaunchFailed;

  AuthLoopbackState copyWith({
    AuthLoopbackPhase? phase,
    String? handoffId,
    Uri? loginUri,
    Uri? callbackUri,
    String? accountId,
    String? errorMessage,
    bool? browserLaunchFailed,
    bool clearError = false,
  }) {
    return AuthLoopbackState(
      phase: phase ?? this.phase,
      handoffId: handoffId ?? this.handoffId,
      loginUri: loginUri ?? this.loginUri,
      callbackUri: callbackUri ?? this.callbackUri,
      accountId: accountId ?? this.accountId,
      errorMessage: clearError ? null : (errorMessage ?? this.errorMessage),
      browserLaunchFailed: browserLaunchFailed ?? this.browserLaunchFailed,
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
  String? _handoffKey;
  String? _handoffId;
  bool _disposed = false;
  int _attempt = 0;
  int _exchangingAttempt = -1;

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
    if (_disposed || _state.phase == AuthLoopbackPhase.offline) {
      return;
    }
    final attempt = ++_attempt;
    await _closeServer();
    if (_disposed || attempt != _attempt) {
      return;
    }

    _setState(
      const AuthLoopbackState(phase: AuthLoopbackPhase.starting),
    );

    final pkce = generatePkcePair();
    final state = generateStateKey();
    final handoffKeyPair = generateHandoffKeyPair();
    _pkce = pkce;
    _stateKey = state;
    _handoffKey = handoffKeyPair.key;

    Uri? callbackUri;
    var effectiveMode = callbackMode;

    if (callbackMode == AppAuthCallbackMode.AppAuthCallbackModeLoopbackPost) {
      try {
        final server = await LoopbackAuthServer.bind(
          cloudBaseUri: cloudBaseUri,
          state: state,
          handoffKey: handoffKeyPair.key,
        );
        if (_disposed || attempt != _attempt) {
          await server.close();
          return;
        }
        _server = server;
        callbackUri = server.callbackUri;
      } catch (_) {
        effectiveMode = AppAuthCallbackMode.AppAuthCallbackModeManualCode;
      }
    } else if (callbackMode == AppAuthCallbackMode.AppAuthCallbackModeDeepLink) {
      final base = Uri.parse(kDeepLinkCallbackUrl);
      if (validateDeepLinkBaseUri(base)) {
        callbackUri = base;
      } else {
        effectiveMode = AppAuthCallbackMode.AppAuthCallbackModeManualCode;
      }
    }

    try {
      final response = await authApi.startAppAuthHandoff(
        appAuthHandoffStartRequest: AppAuthHandoffStartRequest(
          clientKind: clientKind,
          callbackMode: effectiveMode,
          callbackUrl: callbackUri?.toString(),
          loopbackPort: effectiveMode == AppAuthCallbackMode.AppAuthCallbackModeLoopbackPost
              ? callbackUri?.port
              : null,
          codeChallenge: pkce.challenge,
          codeChallengeMethod:
              AppAuthHandoffStartRequestCodeChallengeMethodEnum.S256,
          state: state,
          handoffKeyHash: handoffKeyPair.hash,
          tokenClass: TokenClass.TokenClassInteractiveApp,
          deviceName: deviceName,
        ),
      );
      if (_disposed || attempt != _attempt) {
        return;
      }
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

      final authorizeUri = Uri.parse(data.authorizeUrl);
      final browserLaunchUri = authorizeUri.replace(
        fragment: 'handoff_key=${Uri.encodeQueryComponent(handoffKeyPair.key)}',
      );
      _setState(
        AuthLoopbackState(
          phase: AuthLoopbackPhase.waitingBrowser,
          handoffId: data.handoffId,
          loginUri: authorizeUri,
          callbackUri: callbackUri,
        ),
      );

      unawaited(_listenForLoopback(attempt));

      bool launched;
      try {
        launched = await launchBrowser(browserLaunchUri);
      } catch (_) {
        launched = false;
      }
      if (_disposed || attempt != _attempt) {
        return;
      }
      // Keep the loopback server open and expose the login URL + manual code
      // fallback if launching the system browser failed or threw.
      if (!launched && _state.phase == AuthLoopbackPhase.waitingBrowser) {
        _setState(_state.copyWith(browserLaunchFailed: true));
      }
    } catch (_) {
      if (_disposed || attempt != _attempt) {
        return;
      }
      await _closeServer();
      _setState(
        const AuthLoopbackState(
          phase: AuthLoopbackPhase.error,
          errorMessage: 'Could not reach HuGo to start sign-in.',
        ),
      );
    }
  }

  Future<void> _listenForLoopback(int attempt) async {
    final server = _server;
    if (server == null) {
      return;
    }
    final payload = await server.onCallback;
    if (payload == null || _disposed || attempt != _attempt) {
      return;
    }
    await _closeServer();
    if (_disposed || attempt != _attempt) {
      return;
    }
    await _exchangeCode(payload.exchangeCode, attempt);
  }

  /// Handles an OS-delivered mobile deep-link callback
  /// (`hugo://auth/callback?code=...&state=...`). Duplicate, stale, or late
  /// deliveries outside `waitingBrowser` (such as after `signedIn`, `cancelled`,
  /// `offline`, or while an exchange is already in flight) are ignored.
  Future<void> handleDeepLinkUri(Uri uri) async {
    if (_disposed ||
        _state.phase != AuthLoopbackPhase.waitingBrowser ||
        _exchangingAttempt == _attempt) {
      return;
    }
    final attempt = _attempt;
    final parsed = parseDeepLinkCallback(uri);
    final expectedState = _stateKey;
    if (parsed == null ||
        expectedState == null ||
        !constantTimeStringEquals(parsed.state, expectedState)) {
      _setState(
        _state.copyWith(
          phase: AuthLoopbackPhase.error,
          errorMessage: 'Invalid sign-in callback.',
        ),
      );
      return;
    }
    await _exchangeCode(parsed.code, attempt);
  }

  /// Exchanges a user-pasted one-time manual fallback code (`HUGO-XXXX-XXXX`).
  Future<void> submitManualCode(String rawCode) async {
    if (_disposed || _exchangingAttempt == _attempt) {
      return;
    }
    final attempt = _attempt;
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
    if (_disposed || attempt != _attempt) {
      return;
    }
    await _exchangeCode(code, attempt);
  }

  Future<void> _exchangeCode(String exchangeCode, int attempt) async {
    if (_disposed || attempt != _attempt || _exchangingAttempt == attempt) {
      return;
    }
    final handoffId = _handoffId;
    final pkce = _pkce;
    final state = _stateKey;
    final handoffKey = _handoffKey;
    if (handoffId == null || pkce == null || state == null || handoffKey == null) {
      _setState(
        const AuthLoopbackState(
          phase: AuthLoopbackPhase.error,
          errorMessage: 'No active sign-in request.',
        ),
      );
      return;
    }

    _exchangingAttempt = attempt;
    _setState(_state.copyWith(phase: AuthLoopbackPhase.exchanging, clearError: true));

    try {
      final response = await authApi.exchangeAppAuthHandoff(
        appAuthHandoffExchangeRequest: AppAuthHandoffExchangeRequest(
          handoffId: handoffId,
          exchangeCode: exchangeCode,
          codeVerifier: pkce.verifier,
          state: state,
          handoffKey: handoffKey,
        ),
      );
      if (_disposed || attempt != _attempt) {
        return;
      }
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
      if (_disposed || attempt != _attempt) {
        return;
      }

      _pkce = null;
      _stateKey = null;
      _handoffKey = null;
      _handoffId = null;
      await _closeServer();
      if (_disposed || attempt != _attempt) {
        return;
      }

      _setState(
        _state.copyWith(
          phase: AuthLoopbackPhase.signedIn,
          accountId: session.accountId,
          clearError: true,
        ),
      );
    } catch (_) {
      if (_disposed || attempt != _attempt) {
        return;
      }
      _setState(
        _state.copyWith(
          phase: AuthLoopbackPhase.error,
          errorMessage: 'Sign-in code was invalid or expired. Start sign-in again.',
        ),
      );
    } finally {
      if (_exchangingAttempt == attempt) {
        _exchangingAttempt = -1;
      }
    }
  }

  /// Cancels any active sign-in attempt, closes the ephemeral loopback server,
  /// clears in-memory handoff secrets, and transitions to [AuthLoopbackPhase.cancelled].
  Future<void> cancel() async {
    _attempt++;
    _pkce = null;
    _stateKey = null;
    _handoffKey = null;
    _handoffId = null;
    await _closeServer();
    if (_disposed) {
      return;
    }
    _setState(const AuthLoopbackState(phase: AuthLoopbackPhase.cancelled));
  }

  Future<void> _closeServer() async {
    final s = _server;
    _server = null;
    if (s != null) {
      await s.close();
    }
  }

  void _setState(AuthLoopbackState next) {
    if (_disposed) {
      return;
    }
    _state = next;
    notifyListeners();
  }

  @override
  void dispose() {
    _disposed = true;
    _attempt++;
    unawaited(_closeServer());
    super.dispose();
  }
}
