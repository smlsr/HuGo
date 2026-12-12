import 'package:flutter_riverpod/flutter_riverpod.dart';
import 'package:hugo_api/hugo_api.dart';

import '../../data/api_provider.dart';

/// Immutable snapshot returned for S44 User Profile, Linked Auth & Active Tokens.
class ProfileSnapshot {
  const ProfileSnapshot({
    required this.profile,
    required this.authMethods,
    required this.tokens,
    required this.reauthRequests,
  });

  final UserProfile? profile;
  final List<LinkedAuthMethod> authMethods;
  final List<UserTokenSummary> tokens;
  final List<ReauthRequest> reauthRequests;

  ProfileSnapshot copyWith({
    UserProfile? profile,
    List<LinkedAuthMethod>? authMethods,
    List<UserTokenSummary>? tokens,
    List<ReauthRequest>? reauthRequests,
  }) {
    return ProfileSnapshot(
      profile: profile ?? this.profile,
      authMethods: authMethods ?? this.authMethods,
      tokens: tokens ?? this.tokens,
      reauthRequests: reauthRequests ?? this.reauthRequests,
    );
  }
}

/// Abstract data source for S44 Profile screen, backed by generated `hugo_api`
/// clients in production and clean fakes in Flutter widget tests.
abstract class ProfileDataSource {
  Future<ProfileSnapshot> load();

  Future<UserProfile> updateProfile(UserProfileUpdateRequest request);

  Future<void> revokeToken(String tokenId);

  Future<void> decideReauth(String requestId, ReauthDecision decision);
}

/// Production [ProfileDataSource] delegating strictly to generated [MeApi] and
/// [AuthApi] clients from `hugo_api` (no direct HTTP or hand-written DTOs).
class ApiProfileDataSource implements ProfileDataSource {
  ApiProfileDataSource({required HugoApi api})
      : _meApi = api.getMeApi(),
        _authApi = api.getAuthApi();

  final MeApi _meApi;
  final AuthApi _authApi;

  int _idempotencyCounter = 0;

  String _nextIdempotencyKey(String prefix) {
    _idempotencyCounter += 1;
    final micros = DateTime.now().toUtc().microsecondsSinceEpoch;
    return '$prefix-$micros-$_idempotencyCounter';
  }

  @override
  Future<ProfileSnapshot> load() async {
    final profileResp = await _meApi.getMyProfile();
    final authResp = await _meApi.listMyAuthMethods();
    final tokensResp = await _meApi.listMyTokens(limit: 50);

    var reauthItems = const <ReauthRequest>[];
    try {
      final reauthResp = await _authApi.listReauthRequests(limit: 25);
      reauthItems = reauthResp.data?.items ?? const <ReauthRequest>[];
    } catch (_) {
      // Pending re-auth list is optional until CAP-TOKEN-POLICIES lands.
      reauthItems = const <ReauthRequest>[];
    }

    return ProfileSnapshot(
      profile: profileResp.data,
      authMethods: authResp.data?.items ?? const <LinkedAuthMethod>[],
      tokens: tokensResp.data?.items ?? const <UserTokenSummary>[],
      reauthRequests: reauthItems,
    );
  }

  @override
  Future<UserProfile> updateProfile(UserProfileUpdateRequest request) async {
    final resp = await _meApi.updateMyProfile(
      userProfileUpdateRequest: request,
      idempotencyKey: _nextIdempotencyKey('fl-profile-save'),
    );
    final updated = resp.data;
    if (updated == null) {
      throw StateError('updateMyProfile returned an empty payload');
    }
    return updated;
  }

  @override
  Future<void> revokeToken(String tokenId) async {
    await _meApi.revokeMyToken(
      tokenId: tokenId,
      idempotencyKey: _nextIdempotencyKey('fl-token-revoke'),
    );
  }

  @override
  Future<void> decideReauth(String requestId, ReauthDecision decision) async {
    await _authApi.approveReauthRequest(
      requestId: requestId,
      reauthRequestApproveRequest: ReauthRequestApproveRequest(
        decision: decision,
      ),
      idempotencyKey: _nextIdempotencyKey('fl-reauth-${decision.value}'),
    );
  }
}

/// Riverpod provider supplying the active [ProfileDataSource].
final profileDataSourceProvider = Provider<ProfileDataSource>((Ref ref) {
  return ApiProfileDataSource(api: ref.watch(hugoApiProvider));
});
