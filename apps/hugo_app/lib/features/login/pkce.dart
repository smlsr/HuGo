import 'dart:async';
import 'dart:convert';
import 'dart:io';
import 'dart:math';

import 'package:crypto/crypto.dart';
import 'package:meta/meta.dart';

/// Fixed callback path accepted on ephemeral loopback listeners (`F30`).
const String kLoopbackCallbackPath = '/auth/callback';

/// Fixed deep-link callback URL accepted for mobile clients (`F30`).
const String kDeepLinkCallbackUrl = 'hugo://auth/callback';

/// Generated RFC 7636 PKCE S256 verifier and challenge pair.
@immutable
class LoginPkcePair {
  const LoginPkcePair({
    required this.verifier,
    required this.challenge,
  });

  final String verifier;
  final String challenge;
}

/// Generates a 256-bit cryptographically random PKCE S256 verifier/challenge.
LoginPkcePair generateLoginPkcePair([Random? rng]) {
  final random = rng ?? Random.secure();
  final bytes = List<int>.generate(32, (_) => random.nextInt(256));
  final verifier = base64UrlEncode(bytes).replaceAll('=', '');
  final challenge = computeLoginS256Challenge(verifier);
  return LoginPkcePair(verifier: verifier, challenge: challenge);
}

/// Computes `BASE64URL-NOPAD(SHA256(ASCII(verifier)))`.
String computeLoginS256Challenge(String verifier) {
  final digest = sha256.convert(ascii.encode(verifier));
  return base64UrlEncode(digest.bytes).replaceAll('=', '');
}

/// Generates a cryptographically random non-secret correlation `state`.
String generateLoginState([Random? rng]) {
  final random = rng ?? Random.secure();
  final bytes = List<int>.generate(24, (_) => random.nextInt(256));
  return 'st_${base64UrlEncode(bytes).replaceAll('=', '')}';
}

/// Generates a 256-bit secret `handoff_key` passed strictly in the client-side
/// URL fragment `#handoff_key=<key>` and verified via `sha256(handoff_key)`.
String generateHandoffKey([Random? rng]) {
  final random = rng ?? Random.secure();
  final bytes = List<int>.generate(32, (_) => random.nextInt(256));
  return base64UrlEncode(bytes).replaceAll('=', '');
}

/// Computes lowercase hex SHA-256 of [handoffKey] for `handoff_key_hash`.
String computeHandoffKeyHash(String handoffKey) {
  return sha256.convert(utf8.encode(handoffKey)).toString();
}

/// Returns canonical `scheme://host[:port]` origin (omitting default 80/443).
String canonicalOrigin(Uri uri) {
  final scheme = uri.scheme.toLowerCase();
  final host = uri.host.toLowerCase();
  final includePort = uri.hasPort &&
      !((scheme == 'https' && uri.port == 443) ||
          (scheme == 'http' && uri.port == 80));
  return includePort ? '$scheme://$host:${uri.port}' : '$scheme://$host';
}

/// Constructs `/api/v1/auth/sso/start` preserving `idp`, `return_to`, and
/// `login_hint` for external browser launch (`GET /api/v1/auth/sso/start`).
Uri buildSsoStartUri(
  Uri baseUri, {
  required String idp,
  String? returnTo,
  String? loginHint,
}) {
  final resolved = baseUri.resolve('/api/v1/auth/sso/start');
  final query = <String, String>{
    'idp': idp.trim(),
    if (returnTo != null && returnTo.trim().isNotEmpty)
      'return_to': returnTo.trim(),
    if (loginHint != null && loginHint.trim().isNotEmpty)
      'login_hint': loginHint.trim(),
  };
  return resolved.replace(queryParameters: query);
}

/// Builds the browser launch URI appending `#handoff_key=<handoffKey>` strictly
/// as a client-side fragment (never transmitted to the server) and optionally
/// preserving the chosen [idp] as a query parameter.
Uri buildAuthorizeUriWithFragment(
  String authorizeUrl,
  String handoffKey, {
  String? idp,
}) {
  var base = Uri.parse(authorizeUrl);
  final trimmedIdp = idp?.trim();
  if (trimmedIdp != null &&
      trimmedIdp.isNotEmpty &&
      !base.queryParameters.containsKey('idp')) {
    final nextQuery = Map<String, String>.from(base.queryParameters)
      ..['idp'] = trimmedIdp;
    base = base.replace(queryParameters: nextQuery);
  }
  final existingFragment = base.fragment;
  final nextFragment = existingFragment.isEmpty
      ? 'handoff_key=${Uri.encodeComponent(handoffKey)}'
      : '$existingFragment&handoff_key=${Uri.encodeComponent(handoffKey)}';
  return base.replace(fragment: nextFragment);
}

/// Constant-time comparison for state nonces and handoff keys.
bool constantTimeEquals(String a, String b) {
  if (a.isEmpty || a.length != b.length) return false;
  var diff = 0;
  for (var i = 0; i < a.length; i++) {
    diff |= a.codeUnitAt(i) ^ b.codeUnitAt(i);
  }
  return diff == 0;
}

/// Validates that [uri] is strictly `http://127.0.0.1:<port>/auth/callback` or
/// `http://[::1]:<port>/auth/callback` with no credentials, query, or fragment.
bool isValidLoopbackCallbackUri(Uri uri) {
  if (uri.scheme != 'http') return false;
  if (uri.userInfo.isNotEmpty || uri.hasQuery || uri.hasFragment) return false;
  final host = uri.host.toLowerCase();
  if (host != '127.0.0.1' && host != '::1' && host != '[::1]') return false;
  if (!uri.hasPort || uri.port < 1024 || uri.port > 65535) return false;
  return uri.path == kLoopbackCallbackPath;
}

/// Validated payload delivered via `POST http://127.0.0.1:<port>/auth/callback`.
@immutable
class LoopbackCallbackPayload {
  const LoopbackCallbackPayload({
    required this.handoffId,
    required this.exchangeCode,
    required this.state,
  });

  final String handoffId;
  final String exchangeCode;
  final String state;
}

/// Ephemeral single-use `127.0.0.1:<port>/auth/callback` loopback receiver
/// (`CR-017` `F30`) enforcing exact-origin CORS (never `*`), `POST`-only
/// delivery, and constant-time `state_key`/`state` & `handoff_id` verification.
class LoopbackHandoffServer {
  LoopbackHandoffServer._(
    this._server,
    this._allowedOrigin,
    this._expectedState,
  ) {
    _subscription = _server.listen(_handleRequest);
  }

  final HttpServer _server;
  final String _allowedOrigin;
  final String _expectedState;
  late final StreamSubscription<HttpRequest> _subscription;
  final Completer<LoopbackCallbackPayload?> _completer =
      Completer<LoopbackCallbackPayload?>();

  String? _expectedHandoffId;
  bool _accepted = false;
  bool _closed = false;

  /// Binds an ephemeral local TCP port on `127.0.0.1` (`port == 0`).
  static Future<LoopbackHandoffServer> bind({
    required Uri cloudBaseUri,
    required String expectedState,
  }) async {
    if (expectedState.trim().isEmpty) {
      throw ArgumentError.value(
        expectedState,
        'expectedState',
        'state_key is required',
      );
    }
    final server = await HttpServer.bind(InternetAddress.loopbackIPv4, 0);
    return LoopbackHandoffServer._(
      server,
      canonicalOrigin(cloudBaseUri),
      expectedState,
    );
  }

  int get port => _server.port;

  Uri get callbackUri => Uri(
        scheme: 'http',
        host: '127.0.0.1',
        port: _server.port,
        path: kLoopbackCallbackPath,
      );

  void setExpectedHandoffId(String handoffId) {
    _expectedHandoffId = handoffId.trim();
  }

  Future<LoopbackCallbackPayload?> get onCallback => _completer.future;

  Future<void> close() async {
    if (_closed) return;
    _closed = true;
    await _subscription.cancel();
    await _server.close(force: true);
    if (!_completer.isCompleted) {
      _completer.complete(null);
    }
  }

  Future<void> _handleRequest(HttpRequest request) async {
    final response = request.response;
    response.headers.set(HttpHeaders.cacheControlHeader, 'no-store');
    response.headers.set(HttpHeaders.varyHeader, 'Origin');

    if (request.uri.path != kLoopbackCallbackPath) {
      response.statusCode = HttpStatus.notFound;
      await response.close();
      return;
    }

    final origin = request.headers.value('origin')?.trim();
    if (origin != null && origin.isNotEmpty) {
      if (!constantTimeEquals(origin, _allowedOrigin)) {
        response.statusCode = HttpStatus.forbidden;
        response.write('origin not allowed');
        await response.close();
        return;
      }
      response.headers.set('Access-Control-Allow-Origin', _allowedOrigin);
      response.headers.set('Access-Control-Allow-Methods', 'POST, OPTIONS');
      response.headers.set('Access-Control-Allow-Headers', 'Content-Type');
      response.headers.set('Access-Control-Max-Age', '60');
    }

    if (request.method == 'OPTIONS') {
      if (origin == null || origin.isEmpty) {
        response.statusCode = HttpStatus.forbidden;
        await response.close();
        return;
      }
      response.statusCode = HttpStatus.noContent;
      await response.close();
      return;
    }

    if (request.method != 'POST') {
      response.headers.set(HttpHeaders.allowHeader, 'POST, OPTIONS');
      response.statusCode = HttpStatus.methodNotAllowed;
      await response.close();
      return;
    }

    String rawBody;
    try {
      rawBody = await utf8.decoder.bind(request).join();
    } catch (_) {
      response.statusCode = HttpStatus.badRequest;
      await response.close();
      return;
    }

    Map<String, dynamic> decoded;
    try {
      final dynamic parsed = jsonDecode(rawBody);
      if (parsed is! Map<String, dynamic>) {
        response.statusCode = HttpStatus.badRequest;
        await response.close();
        return;
      }
      decoded = parsed;
    } catch (_) {
      response.statusCode = HttpStatus.badRequest;
      await response.close();
      return;
    }

    final exchangeCode = (decoded['exchange_code'] as String?)?.trim() ?? '';
    final stateParam = ((decoded['state'] as String?) ??
            (decoded['state_key'] as String?) ??
            '')
        .trim();
    var handoffId = (decoded['handoff_id'] as String?)?.trim() ?? '';

    if (exchangeCode.isEmpty) {
      response.statusCode = HttpStatus.badRequest;
      await response.close();
      return;
    }
    if (!constantTimeEquals(stateParam, _expectedState)) {
      response.statusCode = HttpStatus.forbidden;
      await response.close();
      return;
    }

    final expectedId = _expectedHandoffId;
    if (expectedId != null &&
        expectedId.isNotEmpty &&
        handoffId.isNotEmpty &&
        !constantTimeEquals(handoffId, expectedId)) {
      response.statusCode = HttpStatus.forbidden;
      await response.close();
      return;
    }
    if (handoffId.isEmpty && expectedId != null) {
      handoffId = expectedId;
    }

    if (_accepted) {
      response.statusCode = HttpStatus.conflict;
      await response.close();
      return;
    }
    _accepted = true;

    final payload = LoopbackCallbackPayload(
      handoffId: handoffId,
      exchangeCode: exchangeCode,
      state: stateParam,
    );

    response.statusCode = HttpStatus.ok;
    response.headers.contentType = ContentType.json;
    response.write('{"status":"received"}');
    await response.close();

    if (!_completer.isCompleted) {
      _completer.complete(payload);
    }
  }
}
