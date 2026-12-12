import 'dart:convert';
import 'dart:math';

import 'package:crypto/crypto.dart';
import 'package:meta/meta.dart';

/// Fixed callback path accepted on ephemeral loopback listeners.
const String kLoopbackCallbackPath = '/auth/callback';

/// Fixed deep-link callback URL accepted for mobile clients.
const String kDeepLinkCallbackUrl = 'hugo://auth/callback';

/// Header carrying the handoff state key alongside the JSON body.
const String kHandoffKeyHeader = 'X-Hugo-Handoff-Key';

/// Generated RFC 7636 PKCE S256 verifier and challenge pair.
@immutable
class PkcePair {
  const PkcePair({
    required this.verifier,
    required this.challenge,
  });

  final String verifier;
  final String challenge;
}

/// Generates a 256-bit cryptographically random PKCE S256 verifier/challenge pair.
PkcePair generatePkcePair([Random? rng]) {
  final random = rng ?? Random.secure();
  final bytes = List<int>.generate(32, (_) => random.nextInt(256));
  final verifier = base64UrlEncode(bytes).replaceAll('=', '');
  final challenge = computeS256Challenge(verifier);
  return PkcePair(verifier: verifier, challenge: challenge);
}

/// Computes `BASE64URL-NOPAD(SHA256(ASCII(verifier)))`.
String computeS256Challenge(String verifier) {
  final digest = sha256.convert(ascii.encode(verifier));
  return base64UrlEncode(digest.bytes).replaceAll('=', '');
}

/// Generates a cryptographically random one-time `state_key` (`st_<base64url>`).
String generateStateKey([Random? rng]) {
  final random = rng ?? Random.secure();
  final bytes = List<int>.generate(24, (_) => random.nextInt(256));
  return 'st_${base64UrlEncode(bytes).replaceAll('=', '')}';
}

/// Constant-time string comparison for state keys and handoff identifiers.
bool constantTimeStringEquals(String a, String b) {
  if (a.isEmpty || a.length != b.length) {
    return false;
  }
  var diff = 0;
  for (var i = 0; i < a.length; i++) {
    diff |= a.codeUnitAt(i) ^ b.codeUnitAt(i);
  }
  return diff == 0;
}

/// Validates that [uri] is strictly `http://127.0.0.1:<port>/auth/callback` or
/// `http://[::1]:<port>/auth/callback` with no credentials, query, or fragment.
bool validateLoopbackCallbackUri(Uri uri) {
  if (uri.scheme != 'http') {
    return false;
  }
  if (uri.userInfo.isNotEmpty || uri.hasQuery || uri.hasFragment) {
    return false;
  }
  final host = uri.host.toLowerCase();
  if (host != '127.0.0.1' && host != '::1' && host != '[::1]') {
    return false;
  }
  if (!uri.hasPort || uri.port < 1 || uri.port > 65535) {
    return false;
  }
  return uri.path == kLoopbackCallbackPath;
}

/// Validates that [uri] is strictly `hugo://auth/callback` with no query or fragment.
bool validateDeepLinkCallbackUri(Uri uri) {
  return uri.toString() == kDeepLinkCallbackUrl &&
      uri.scheme == 'hugo' &&
      uri.host.toLowerCase() == 'auth' &&
      uri.path == '/callback' &&
      uri.userInfo.isEmpty &&
      !uri.hasQuery &&
      !uri.hasFragment;
}

/// Returns canonical `<scheme>://<host>[:<port>]` origin for strict CORS matching.
String canonicalOrigin(Uri baseUri) {
  final scheme = baseUri.scheme.toLowerCase();
  if (scheme != 'http' && scheme != 'https') {
    throw ArgumentError.value(baseUri, 'baseUri', 'Origin scheme must be http or https');
  }
  final host = baseUri.host.toLowerCase();
  if (host.isEmpty) {
    throw ArgumentError.value(baseUri, 'baseUri', 'Origin host is required');
  }
  final isDefaultPort =
      (scheme == 'http' && baseUri.port == 80) || (scheme == 'https' && baseUri.port == 443);
  final portPart = baseUri.hasPort && !isDefaultPort ? ':${baseUri.port}' : '';
  return '$scheme://$host$portPart';
}
