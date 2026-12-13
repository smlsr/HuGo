import 'dart:convert';

import 'package:dio/dio.dart';
import 'package:flutter_riverpod/flutter_riverpod.dart';
import 'package:hugo_api/hugo_api.dart';

import '../api_provider.dart';
import '../cache/cursor_store.dart';
import '../cache/db.dart';
import '../logging.dart';
import 'repo_result.dart';

/// Repository wrapping generated [AuthApi] and [MeApi], managing token
/// storage, tenant cache cleanup on logout/account switch, and permissions
/// lookup for Casbin-gated UI controls.
class AuthRepository {
  AuthRepository({
    required HugoApi api,
    required this.tokenStore,
    required this.cacheDb,
    required this.cursorStore,
    this.eventEmitter,
    this.onAccountChanged,
    DateTime Function()? clock,
  })  : _dio = api.dio,
        _authApi = api.getAuthApi(),
        _meApi = api.getMeApi(),
        _clock = clock ?? DateTime.now;

  final Dio _dio;
  final AuthApi _authApi;
  final MeApi _meApi;
  final AuthTokenStore tokenStore;
  final HugoCacheDb cacheDb;
  final EventCursorStore cursorStore;
  final HugoDataEventEmitter? eventEmitter;
  final void Function(String accountId)? onAccountChanged;
  final DateTime Function() _clock;

  Map<String, Object?> _sessionToMap(Session? session) => session == null
      ? const <String, Object?>{}
      : Map<String, Object?>.from(session.toJson());

  Map<String, dynamic> _decodeJsonMap(Object? rawData) {
    if (rawData is Map<String, dynamic>) {
      return rawData;
    }
    if (rawData is Map) {
      return rawData.map((key, value) => MapEntry(key.toString(), value));
    }
    if (rawData is String && rawData.trim().isNotEmpty) {
      final decoded = jsonDecode(rawData);
      if (decoded is Map) {
        return decoded.map((key, value) => MapEntry(key.toString(), value));
      }
    }
    return <String, dynamic>{};
  }

  Future<Map<String, Object?>> login(
    Map<String, Object?> requestBody, {
    String? idempotencyKey,
  }) async {
    try {
      final resolvedKey = resolveIdempotencyKey(idempotencyKey);
      final encodedBody = jsonEncode(LoginRequest.fromJson(requestBody));
      final resp = await _dio.request<Object>(
        r'/api/v1/auth/login',
        data: encodedBody,
        options: Options(
          method: r'POST',
          headers: <String, dynamic>{
            r'Idempotency-Key': resolvedKey,
          },
          extra: <String, dynamic>{
            'secure': <Map<String, String>>[],
          },
          contentType: 'application/json',
        ),
      );
      final rawMap = _decodeJsonMap(resp.data);
      // POST /api/v1/auth/login returns 202 Accepted with ChooserChallenge when
      // the user has multiple active accounts; generated AuthApi.login
      // deserializes all 2xx responses as Session and would drop chooser fields.
      if (resp.statusCode == 202) {
        try {
          final challenge = ChooserChallenge.fromJson(rawMap);
          return Map<String, Object?>.from(challenge.toJson());
        } on Object {
          return Map<String, Object?>.from(rawMap);
        }
      }
      final session = rawMap.isEmpty ? null : Session.fromJson(rawMap);
      final data = _sessionToMap(session);
      await _storeTokensIfPresent(data);
      return data;
    } on DioException catch (err) {
      throw HugoApiException.fromDio(err);
    }
  }

  Future<Map<String, Object?>> chooseAccount(
    Map<String, Object?> requestBody, {
    String? idempotencyKey,
  }) async {
    try {
      final resp = await _authApi.chooseAccount(
        chooseAccountRequest: ChooseAccountRequest.fromJson(requestBody),
        idempotencyKey: resolveIdempotencyKey(idempotencyKey),
      );
      final data = _sessionToMap(resp.data);
      await _storeTokensIfPresent(data);
      return data;
    } on DioException catch (err) {
      throw HugoApiException.fromDio(err);
    }
  }

  Future<Map<String, Object?>> refreshSession({
    String? refreshToken,
    String? idempotencyKey,
  }) async {
    final current = await tokenStore.read();
    final tokenToUse = refreshToken ?? current?.refreshToken;
    if (tokenToUse == null || tokenToUse.isEmpty) {
      throw const HugoApiException(
        message: 'missing refresh token',
        statusCode: 401,
      );
    }
    try {
      final resp = await _authApi.refreshSession(
        refreshSessionRequest: RefreshSessionRequest(refreshToken: tokenToUse),
        idempotencyKey: resolveIdempotencyKey(idempotencyKey),
      );
      final data = _sessionToMap(resp.data);
      await _storeTokensIfPresent(data, previous: current);
      return data;
    } on DioException catch (err) {
      throw HugoApiException.fromDio(err);
    }
  }

  Future<void> logout({
    String? accountId,
    String? idempotencyKey,
  }) async {
    final current = await tokenStore.read();
    final effectiveAccount = accountId ?? current?.accountId ?? '';
    try {
      await _authApi.logout(
        logoutRequest: LogoutRequest(
          refreshToken: current?.refreshToken,
        ),
        idempotencyKey: resolveIdempotencyKey(idempotencyKey),
      );
    } on DioException catch (err) {
      if (!isNetworkOfflineError(err) && err.response?.statusCode != 401) {
        rethrow;
      }
    } finally {
      await tokenStore.clear();
      cursorStore.clearMemory();
      if (effectiveAccount.isNotEmpty) {
        await cacheDb.clearAccount(effectiveAccount);
      } else {
        await cacheDb.clearAll();
      }
      onAccountChanged?.call('');
      eventEmitter?.info(
        msg: 'session logged out and cache cleared',
        outcome: 'auth_logout',
        accountId: effectiveAccount,
      );
    }
  }

  Future<Map<String, Object?>> getMe() async {
    try {
      final resp = await _meApi.getMe();
      final me = resp.data;
      final data = me == null
          ? const <String, Object?>{}
          : Map<String, Object?>.from(me.toJson());
      final accountId = me?.accountId;
      if (accountId != null && accountId.isNotEmpty) {
        onAccountChanged?.call(accountId);
      }
      return data;
    } on DioException catch (err) {
      throw HugoApiException.fromDio(err);
    }
  }

  Future<Map<String, Object?>> getMyPermissions() async {
    try {
      final resp = await _meApi.getMyPermissions();
      final perms = resp.data;
      return perms == null
          ? const <String, Object?>{}
          : Map<String, Object?>.from(perms.toJson());
    } on DioException catch (err) {
      throw HugoApiException.fromDio(err);
    }
  }

  Future<Map<String, Object?>> ssoStart() async {
    try {
      final resp = await _authApi.ssoStart();
      return _sessionToMap(resp.data);
    } on DioException catch (err) {
      throw HugoApiException.fromDio(err);
    }
  }

  Future<Map<String, Object?>> ssoCallback() async {
    try {
      final resp = await _authApi.ssoCallback();
      final data = _sessionToMap(resp.data);
      await _storeTokensIfPresent(data);
      return data;
    } on DioException catch (err) {
      throw HugoApiException.fromDio(err);
    }
  }

  Future<void> _storeTokensIfPresent(
    Map<String, Object?> body, {
    AuthSessionTokens? previous,
  }) async {
    final parsed = HugoAuthInterceptor.parseRefreshedTokens(
      body,
      previous: previous ?? const AuthSessionTokens(accessToken: ''),
      now: _clock(),
    );
    if (parsed == null) return;
    await tokenStore.write(parsed);
    if (parsed.accountId != null && parsed.accountId!.isNotEmpty) {
      onAccountChanged?.call(parsed.accountId!);
    }
  }
}

final authRepositoryProvider = Provider<AuthRepository>((ref) {
  return AuthRepository(
    api: ref.watch(hugoApiProvider),
    tokenStore: ref.watch(authTokenStoreProvider),
    cacheDb: ref.watch(hugoCacheDbProvider),
    cursorStore: ref.watch(eventCursorStoreProvider),
    eventEmitter: ref.watch(hugoDataEventEmitterProvider),
    onAccountChanged: (accountId) {
      ref.read(activeAccountIdProvider.notifier).setAccountId(accountId);
    },
  );
});

final myPermissionsProvider = FutureProvider<Map<String, Object?>>((ref) {
  return ref.watch(authRepositoryProvider).getMyPermissions();
});
