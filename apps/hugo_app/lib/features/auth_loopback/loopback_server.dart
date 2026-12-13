import 'dart:async';
import 'dart:convert';
import 'dart:io';

import 'package:meta/meta.dart';

import 'pkce.dart';

/// Payload POSTed by `/auth/app-complete` to `http://127.0.0.1:<port>/auth/callback`.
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

/// Ephemeral single-use `127.0.0.1:<port>/auth/callback` HTTP receiver with
/// strict exact-origin CORS (never `*`) and POST-only enforcement.
class LoopbackAuthServer {
  LoopbackAuthServer._({
    required this._server,
    required this._allowedOrigin,
    required this._state,
    required this._handoffKey,
  }) {
    _subscription = _server.listen(_handleRequest);
  }

  final HttpServer _server;
  final String _allowedOrigin;
  final String _state;
  final String _handoffKey;
  late final StreamSubscription<HttpRequest> _subscription;
  final Completer<LoopbackCallbackPayload?> _completer =
      Completer<LoopbackCallbackPayload?>();

  String? _expectedHandoffId;
  bool _accepted = false;
  bool _closed = false;

  /// Binds an ephemeral local TCP port on `127.0.0.1`.
  static Future<LoopbackAuthServer> bind({
    required Uri cloudBaseUri,
    required String state,
    required String handoffKey,
  }) async {
    if (state.trim().isEmpty) {
      throw ArgumentError.value(state, 'state', 'state is required');
    }
    if (handoffKey.trim().isEmpty) {
      throw ArgumentError.value(handoffKey, 'handoffKey', 'handoff_key is required');
    }
    final origin = canonicalOrigin(cloudBaseUri);
    final server = await HttpServer.bind(InternetAddress.loopbackIPv4, 0);
    return LoopbackAuthServer._(
      server: server,
      allowedOrigin: origin,
      state: state,
      handoffKey: handoffKey,
    );
  }

  /// Ephemeral `http://127.0.0.1:<port>/auth/callback` URL.
  Uri get callbackUri => Uri(
        scheme: 'http',
        host: '127.0.0.1',
        port: _server.port,
        path: kLoopbackCallbackPath,
      );

  /// Binds the server to the `handoff_id` returned by `startAppAuthHandoff`.
  void setExpectedHandoffId(String handoffId) {
    _expectedHandoffId = handoffId.trim();
  }

  /// Future resolving when one valid callback POST arrives and its HTTP 200
  /// response has been flushed and closed, or `null` if closed first.
  Future<LoopbackCallbackPayload?> get onCallback => _completer.future;

  Future<void> close() async {
    if (_closed) {
      return;
    }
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
      if (!constantTimeStringEquals(origin, _allowedOrigin)) {
        response.statusCode = HttpStatus.forbidden;
        response.write('origin not allowed');
        await response.close();
        return;
      }
      response.headers.set('Access-Control-Allow-Origin', _allowedOrigin);
      response.headers.set('Access-Control-Allow-Methods', 'POST, OPTIONS');
      response.headers.set(
        'Access-Control-Allow-Headers',
        'Content-Type, $kHandoffKeyHeader',
      );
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

    final headerKey = request.headers.value(kHandoffKeyHeader)?.trim();
    if (headerKey == null ||
        headerKey.isEmpty ||
        !constantTimeStringEquals(headerKey, _handoffKey)) {
      response.statusCode = HttpStatus.forbidden;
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
    final state = (decoded['state'] as String?)?.trim() ?? '';
    var handoffId = (decoded['handoff_id'] as String?)?.trim() ?? '';

    if (exchangeCode.isEmpty || !constantTimeStringEquals(state, _state)) {
      response.statusCode = HttpStatus.forbidden;
      await response.close();
      return;
    }

    final expectedId = _expectedHandoffId;
    if (expectedId != null &&
        expectedId.isNotEmpty &&
        handoffId.isNotEmpty &&
        !constantTimeStringEquals(handoffId, expectedId)) {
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
      state: state,
    );

    response.statusCode = HttpStatus.ok;
    response.headers.contentType = ContentType.json;
    response.write('{"status":"received"}');
    await response.close();

    // Signal completion only after the 200 response has flushed and closed so
    // immediate server shutdown never RSTs the browser's fetch().
    if (!_completer.isCompleted) {
      _completer.complete(payload);
    }
  }
}
