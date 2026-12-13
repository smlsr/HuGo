import 'dart:convert';
import 'dart:math';

import 'package:crypto/crypto.dart';
import 'package:meta/meta.dart';

/// Fixed callback path accepted on ephemeral loopback listeners (`F30`).
const String kLoopbackCallbackPath = '/auth/callback';

/// Fixed deep-link callback URL accepted for mobile clients (`F30`).
const String kDeepLinkCallbackUrl = 'hugo://auth/callback';

/// Header carrying the handoff secret key alongside the loopback JSON body.
const String kHandoffKeyHeader = 'X-Hugo-Handoff-Key';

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

/// Builds the browser launch URI appending `#handoff_key=<handoffKey>` strictly
/// as a client-side fragment (never transmitted to the server).
Uri buildAuthorizeUriWithFragment(String authorizeUrl, String handoffKey) {
  final base = Uri.parse(authorizeUrl);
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
