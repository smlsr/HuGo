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

/// Builds the browser launch URI setting `#handoff_key=<handoffKey>` strictly
/// as the client-side URI fragment (replacing any prior fragment so the web
/// `/login` page reads `#handoff_key=` cleanly without server exposure) and
/// optionally preserving the chosen [idp] as a query parameter.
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
  return base.replace(
    fragment: 'handoff_key=${Uri.encodeComponent(handoffKey)}',
  );
}
