import 'package:dio/dio.dart';
import 'package:flutter_riverpod/flutter_riverpod.dart';
import 'package:hugo_api/events.gen.dart';
import 'package:hugo_api/hugo_api.dart';

import '../api_provider.dart';
import '../cache/db.dart';
import '../logging.dart';
import 'repo_result.dart';

/// Cache-first-then-network repository for bots backed by generated [BotsApi]
/// and [HugoCacheDb].
class BotRepository {
  BotRepository({
    required HugoApi api,
    required this.cacheDb,
    required this.readAccountId,
    this.onConnectivityChanged,
    this.eventEmitter,
    DateTime Function()? clock,
  })  : _botsApi = api.getBotsApi(),
        _clock = clock ?? DateTime.now;

  final BotsApi _botsApi;
  final HugoCacheDb cacheDb;
  final String Function() readAccountId;
  final void Function(ConnectivityStatus status)? onConnectivityChanged;
  final HugoDataEventEmitter? eventEmitter;
  final DateTime Function() _clock;

  static const String _listScopeKey = 'bots:list';

  Stream<CachedSnapshot<List<Bot>>> watchBots({
    String? cursor,
    int? limit,
  }) {
    final accountId = readAccountId();
    return cacheThenNetworkStream<List<Bot>>(
      readCache: () => cacheDb.listBots(accountId: accountId),
      readLastSynced: () async => (await cacheDb.getSyncMeta(
        accountId: accountId,
        scopeKey: _listScopeKey,
      ))
          ?.lastSyncedAt,
      fetchNetwork: () async {
        final resp = await _botsApi.listBots(cursor: cursor, limit: limit);
        final items = resp.data?.items ?? const <Bot>[];
        return NetworkPage<List<Bot>>(
          List<Bot>.unmodifiable(items),
          nextCursor: resp.data?.nextCursor,
        );
      },
      writeCache: (fresh, syncedAt, nextCursor) async {
        await cacheDb.upsertBots(
          fresh,
          accountId: accountId,
          cachedAt: syncedAt,
        );
        await cacheDb.setSyncMeta(
          accountId: accountId,
          scopeKey: _listScopeKey,
          lastSyncedAt: syncedAt,
          nextCursor: nextCursor,
        );
      },
      onConnectivityChanged: onConnectivityChanged,
      eventEmitter: eventEmitter,
      accountId: accountId,
      clock: _clock,
    );
  }

  Stream<CachedSnapshot<Bot?>> watchBot(String botId) {
    final accountId = readAccountId();
    final scopeKey = 'bots:item:$botId';
    return cacheThenNetworkStream<Bot?>(
      readCache: () => cacheDb.getBot(botId, accountId: accountId),
      readLastSynced: () async => (await cacheDb.getSyncMeta(
        accountId: accountId,
        scopeKey: scopeKey,
      ))
          ?.lastSyncedAt,
      fetchNetwork: () async {
        final resp = await _botsApi.getBot(botId: botId);
        return NetworkPage<Bot?>(resp.data);
      },
      writeCache: (fresh, syncedAt, nextCursor) async {
        if (fresh != null) {
          await cacheDb.upsertBot(
            fresh,
            accountId: accountId,
            cachedAt: syncedAt,
          );
        }
        await cacheDb.setSyncMeta(
          accountId: accountId,
          scopeKey: scopeKey,
          lastSyncedAt: syncedAt,
          nextCursor: nextCursor,
        );
      },
      onConnectivityChanged: onConnectivityChanged,
      eventEmitter: eventEmitter,
      accountId: accountId,
      botId: botId,
      clock: _clock,
    );
  }

  Future<Bot> createBot(
    Map<String, Object?> requestBody, {
    String? idempotencyKey,
  }) async {
    try {
      final resp = await _botsApi.createBot(
        requestBody: requestBody,
        idempotencyKey: resolveIdempotencyKey(idempotencyKey),
      );
      final bot = resp.data!;
      await cacheDb.upsertBot(
        bot,
        accountId: readAccountId(),
        cachedAt: _clock().toUtc(),
      );
      onConnectivityChanged?.call(ConnectivityStatus.online);
      return bot;
    } on DioException catch (err) {
      throw HugoApiException.fromDio(err);
    }
  }

  Future<Bot> updateBot(
    String botId,
    Map<String, Object?> requestBody, {
    String? idempotencyKey,
  }) async {
    try {
      final resp = await _botsApi.updateBot(
        botId: botId,
        requestBody: requestBody,
        idempotencyKey: resolveIdempotencyKey(idempotencyKey),
      );
      final bot = resp.data!;
      await cacheDb.upsertBot(
        bot,
        accountId: readAccountId(),
        cachedAt: _clock().toUtc(),
      );
      return bot;
    } on DioException catch (err) {
      throw HugoApiException.fromDio(err);
    }
  }

  Future<void> deleteBot(
    String botId, {
    String? idempotencyKey,
  }) async {
    try {
      await _botsApi.deleteBot(
        botId: botId,
        idempotencyKey: resolveIdempotencyKey(idempotencyKey),
      );
      await cacheDb.deleteBot(botId, accountId: readAccountId());
    } on DioException catch (err) {
      throw HugoApiException.fromDio(err);
    }
  }

  Future<Bot> putBotInstructions(
    String botId,
    Map<String, Object?> requestBody, {
    String? idempotencyKey,
  }) async {
    try {
      final resp = await _botsApi.putBotInstructions(
        botId: botId,
        requestBody: requestBody,
        idempotencyKey: resolveIdempotencyKey(idempotencyKey),
      );
      final bot = resp.data!;
      await cacheDb.upsertBot(
        bot,
        accountId: readAccountId(),
        cachedAt: _clock().toUtc(),
      );
      return bot;
    } on DioException catch (err) {
      throw HugoApiException.fromDio(err);
    }
  }

  Future<Bot> getBotGrants(String botId) async {
    try {
      final resp = await _botsApi.getBotGrants(botId: botId);
      return resp.data!;
    } on DioException catch (err) {
      throw HugoApiException.fromDio(err);
    }
  }

  Future<Bot> putBotGrants(
    String botId,
    Map<String, Object?> requestBody, {
    String? idempotencyKey,
  }) async {
    try {
      final resp = await _botsApi.putBotGrants(
        botId: botId,
        requestBody: requestBody,
        idempotencyKey: resolveIdempotencyKey(idempotencyKey),
      );
      final bot = resp.data!;
      await cacheDb.upsertBot(
        bot,
        accountId: readAccountId(),
        cachedAt: _clock().toUtc(),
      );
      return bot;
    } on DioException catch (err) {
      throw HugoApiException.fromDio(err);
    }
  }

  Future<Bot> setBotPlacement(
    String botId,
    Map<String, Object?> requestBody, {
    String? idempotencyKey,
  }) async {
    try {
      final resp = await _botsApi.setBotPlacement(
        botId: botId,
        requestBody: requestBody,
        idempotencyKey: resolveIdempotencyKey(idempotencyKey),
      );
      final bot = resp.data!;
      await cacheDb.upsertBot(
        bot,
        accountId: readAccountId(),
        cachedAt: _clock().toUtc(),
      );
      return bot;
    } on DioException catch (err) {
      throw HugoApiException.fromDio(err);
    }
  }

  Future<Bot> importBot(
    Map<String, Object?> requestBody, {
    String? idempotencyKey,
  }) async {
    try {
      final resp = await _botsApi.importBot(
        requestBody: requestBody,
        idempotencyKey: resolveIdempotencyKey(idempotencyKey),
      );
      final bot = resp.data!;
      await cacheDb.upsertBot(
        bot,
        accountId: readAccountId(),
        cachedAt: _clock().toUtc(),
      );
      return bot;
    } on DioException catch (err) {
      throw HugoApiException.fromDio(err);
    }
  }

  Future<Bot> exportBot(
    String botId,
    Map<String, Object?> requestBody, {
    String? idempotencyKey,
  }) async {
    try {
      final resp = await _botsApi.exportBot(
        botId: botId,
        requestBody: requestBody,
        idempotencyKey: resolveIdempotencyKey(idempotencyKey),
      );
      return resp.data!;
    } on DioException catch (err) {
      throw HugoApiException.fromDio(err);
    }
  }

  Future<void> applyPresenceEvent(BotPresenceEvent event) {
    return cacheDb.updateBotPresence(
      botId: event.data.botId,
      accountId: event.accountId,
      online: event.data.online,
      state: event.data.state,
      at: event.at.toUtc(),
    );
  }
}

final botRepositoryProvider = Provider<BotRepository>((ref) {
  return BotRepository(
    api: ref.watch(hugoApiProvider),
    cacheDb: ref.watch(hugoCacheDbProvider),
    readAccountId: () => ref.read(activeAccountIdProvider),
    onConnectivityChanged: (status) {
      ref.read(connectivityStatusProvider.notifier).setStatus(status);
    },
    eventEmitter: ref.watch(hugoDataEventEmitterProvider),
  );
});

final botsSnapshotProvider = StreamProvider<CachedSnapshot<List<Bot>>>((ref) {
  return ref.watch(botRepositoryProvider).watchBots();
});

final botSnapshotProvider =
    StreamProvider.family<CachedSnapshot<Bot?>, String>((ref, botId) {
  return ref.watch(botRepositoryProvider).watchBot(botId);
});
