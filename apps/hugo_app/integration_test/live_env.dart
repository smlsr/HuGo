import 'dart:io';

/// Canonical seeded Acme tenant ULID from `seed/manifests/020-accounts.yaml`.
const String kSeedAcmeAccountId = '01J0000000000000000000ACME';

/// Resolved live-stack environment configuration for Flutter integration tests.
///
/// Always prefers `--dart-define` (`String.fromEnvironment`) before falling back
/// to host `Platform.environment` so both `flutter test --dart-define=...` and
/// shell-exported environment variables work identically.
class LiveEnv {
  const LiveEnv({
    required this.baseUrl,
    required this.accessToken,
    required this.refreshToken,
    required this.accountId,
    required this.explicitAccount,
  });

  final Uri baseUrl;
  final String accessToken;
  final String refreshToken;
  final String accountId;
  final bool explicitAccount;

  /// HTTP headers for live requests. `X-Hugo-Account` is emitted only when
  /// explicitly configured so default runs inherit the bearer token's account.
  Map<String, Object?> get headers => <String, Object?>{
        if (accessToken.isNotEmpty) 'Authorization': 'Bearer $accessToken',
        if (explicitAccount && accountId.isNotEmpty)
          'X-Hugo-Account': accountId,
      };

  static String _readSetting(String compileTime, String envKey) {
    final trimmedCompile = compileTime.trim();
    if (trimmedCompile.isNotEmpty) return trimmedCompile;
    return Platform.environment[envKey]?.trim() ?? '';
  }

  static LiveEnv? resolve(Uri? override) {
    final Uri? baseUrl = _resolveBaseUrl(override);
    if (baseUrl == null) return null;

    final accessToken = _readSetting(
      const String.fromEnvironment('HUGO_ACCESS_TOKEN'),
      'HUGO_ACCESS_TOKEN',
    );
    final refreshToken = _readSetting(
      const String.fromEnvironment('HUGO_REFRESH_TOKEN'),
      'HUGO_REFRESH_TOKEN',
    );
    final rawAccount = _readSetting(
      const String.fromEnvironment('HUGO_ACCOUNT_ID'),
      'HUGO_ACCOUNT_ID',
    );
    final explicitAccount = rawAccount.isNotEmpty;

    return LiveEnv(
      baseUrl: baseUrl,
      accessToken: accessToken,
      refreshToken: refreshToken,
      accountId: explicitAccount ? rawAccount : kSeedAcmeAccountId,
      explicitAccount: explicitAccount,
    );
  }

  static Uri? _resolveBaseUrl(Uri? override) {
    if (override != null) return override;
    final configured = _readSetting(
      const String.fromEnvironment('HUGO_BASE_URL'),
      'HUGO_BASE_URL',
    );
    if (configured.isNotEmpty) return Uri.parse(configured);

    final liveFlag = _readSetting(
      const String.fromEnvironment('INTEGRATION_LIVE'),
      'INTEGRATION_LIVE',
    );
    if (liveFlag == '1' || liveFlag.toLowerCase() == 'true') {
      return Uri.parse('https://hugo.localtest.me');
    }
    return null;
  }
}
