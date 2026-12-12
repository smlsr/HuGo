import 'package:dio/dio.dart';
import 'package:drift/drift.dart';
import 'package:flutter_riverpod/flutter_riverpod.dart';
import 'package:hugo_api/events.gen.dart';
import 'package:hugo_api/hugo_api.dart';

import '../api_provider.dart';
import '../cache/db.dart';
import '../logging.dart';
import '../reducers/run_reducer.dart';
import 'repo_result.dart';

/// Cache-first-then-network repository for conversations, messages, and runs
/// backed by generated [ConversationsApi], [RunsApi], and [HugoCacheDb].
class ConversationRepository {
  ConversationRepository({
    required HugoApi api,
    required this.cacheDb,
    required this.readAccountId,
    this.onConnectivityChanged,
    this.eventEmitter,
    DateTime Function()? clock,
  })  : _conversationsApi = api.getConversationsApi(),
        _runsApi = api.getRunsApi(),
        _clock = clock ?? DateTime.now;

  final ConversationsApi _conversationsApi;
  final RunsApi _runsApi;
  final HugoCacheDb cacheDb;
  final String Function() readAccountId;
  final void Function(ConnectivityStatus status)? onConnectivityChanged;
  final HugoDataEventEmitter? eventEmitter;
  final DateTime Function() _clock;

  Stream<CachedSnapshot<List<Conversation>>> watchConversations(
    String botId, {
    String? cursor,
    int? limit,
  }) {
    final accountId = readAccountId();
    final scopeKey = 'conversations:bot:$botId';
    return cacheThenNetworkStream<List<Conversation>>(
      readCache: () =>
          cacheDb.listConversations(accountId: accountId, botId: botId),
      readLastSynced: () async => (await cacheDb.getSyncMeta(
        accountId: accountId,
        scopeKey: scopeKey,
      ))
          ?.lastSyncedAt,
      fetchNetwork: () async {
        final resp = await _conversationsApi.listConversations(
          botId: botId,
          cursor: cursor,
          limit: limit,
        );
        final items = resp.data?.items ?? const <Conversation>[];
        return NetworkPage<List<Conversation>>(
          List<Conversation>.unmodifiable(items),
          nextCursor: resp.data?.nextCursor,
        );
      },
      writeCache: (fresh, syncedAt, nextCursor) async {
        await cacheDb.upsertConversations(
          fresh,
          accountId: accountId,
          fallbackBotId: botId,
          cachedAt: syncedAt,
        );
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

  Stream<CachedSnapshot<Conversation?>> watchConversation(
    String conversationId,
  ) {
    final accountId = readAccountId();
    final scopeKey = 'conversations:item:$conversationId';
    return cacheThenNetworkStream<Conversation?>(
      readCache: () =>
          cacheDb.getConversation(conversationId, accountId: accountId),
      readLastSynced: () async => (await cacheDb.getSyncMeta(
        accountId: accountId,
        scopeKey: scopeKey,
      ))
          ?.lastSyncedAt,
      fetchNetwork: () async {
        final resp = await _conversationsApi.getConversation(
          conversationId: conversationId,
        );
        return NetworkPage<Conversation?>(resp.data);
      },
      writeCache: (fresh, syncedAt, nextCursor) async {
        if (fresh != null) {
          await cacheDb.upsertConversation(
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
      clock: _clock,
    );
  }

  Future<Conversation> createConversation(
    String botId,
    Map<String, Object?> requestBody, {
    String? idempotencyKey,
  }) async {
    try {
      final resp = await _conversationsApi.createConversation(
        botId: botId,
        requestBody: requestBody,
        idempotencyKey: resolveIdempotencyKey(idempotencyKey),
      );
      final conv = resp.data!;
      await cacheDb.upsertConversation(
        conv,
        accountId: readAccountId(),
        fallbackBotId: botId,
        cachedAt: _clock().toUtc(),
      );
      return conv;
    } on DioException catch (err) {
      throw HugoApiException.fromDio(err);
    }
  }

  /// Returns cached messages immediately, then refreshes from
  /// `ConversationsApi.listMessages` and updates [HugoCacheDb].
  ///
  /// When the network is unreachable, yields the cached messages with
  /// `isOffline: true` so the chat view renders offline history + banner.
  Stream<CachedSnapshot<List<ChatMessageItem>>> watchMessages(
    String conversationId, {
    String? cursor,
    int? limit,
  }) {
    final accountId = readAccountId();
    final scopeKey = 'messages:$conversationId';
    return cacheThenNetworkStream<List<ChatMessageItem>>(
      readCache: () async {
        final rows = await cacheDb.listMessages(
          accountId: accountId,
          conversationId: conversationId,
        );
        return rows.map(ChatMessageItem.fromCacheRow).toList(growable: false);
      },
      readLastSynced: () async => (await cacheDb.getSyncMeta(
        accountId: accountId,
        scopeKey: scopeKey,
      ))
          ?.lastSyncedAt,
      fetchNetwork: () async {
        final resp = await _conversationsApi.listMessages(
          conversationId: conversationId,
          cursor: cursor,
          limit: limit,
        );
        final mapped = _decodeListMessagesResponse(
          resp,
          conversationId: conversationId,
          fallbackTime: _clock().toUtc(),
        );
        return NetworkPage<List<ChatMessageItem>>(
          mapped,
          nextCursor: resp.data?.nextCursor,
        );
      },
      writeCache: (fresh, syncedAt, nextCursor) async {
        final companions = fresh
            .map(
              (m) => CachedMessagesCompanion(
                id: Value(m.id),
                accountId: Value(accountId),
                conversationId: Value(m.conversationId),
                role: Value(m.role),
                blocksJson: Value(HugoCacheDb.encodeMessageBlocks(m.blocks)),
                runId: Value(m.runId),
                seq: Value(m.seq),
                createdAt: Value(m.createdAt.toUtc()),
                cachedAt: Value(syncedAt),
              ),
            )
            .toList(growable: false);
        if (companions.isNotEmpty) {
          await cacheDb.upsertMessages(companions);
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
      clock: _clock,
    );
  }

  Future<Conversation> sendMessage(
    String conversationId,
    Map<String, Object?> requestBody, {
    String? idempotencyKey,
  }) async {
    try {
      final resp = await _conversationsApi.sendMessage(
        conversationId: conversationId,
        requestBody: requestBody,
        idempotencyKey: resolveIdempotencyKey(idempotencyKey),
      );
      final data = resp.data ?? Conversation(id: conversationId);
      final rawText = requestBody['text'];
      final rawBlocks = requestBody['blocks'];
      final blocks = _extractBlocks(rawBlocks, rawText);
      if (data.id != null && data.id!.isNotEmpty && blocks.isNotEmpty) {
        await cacheDb.upsertMessage(
          id: data.id!,
          accountId: readAccountId(),
          conversationId: conversationId,
          role: (requestBody['role'] as String?) ?? 'user',
          blocks: blocks,
          createdAt: data.createdAt ?? _clock().toUtc(),
          cachedAt: _clock().toUtc(),
        );
      }
      return data;
    } on DioException catch (err) {
      throw HugoApiException.fromDio(err);
    }
  }

  Future<Run> getRun(String runId) async {
    try {
      final resp = await _runsApi.getRun(runId: runId);
      return resp.data!;
    } on DioException catch (err) {
      throw HugoApiException.fromDio(err);
    }
  }

  Future<Run> cancelRun(
    String runId, {
    Map<String, Object?> requestBody = const <String, Object?>{},
    String? idempotencyKey,
  }) async {
    try {
      final resp = await _runsApi.cancelRun(
        runId: runId,
        requestBody: requestBody,
        idempotencyKey: resolveIdempotencyKey(idempotencyKey),
      );
      return resp.data!;
    } on DioException catch (err) {
      throw HugoApiException.fromDio(err);
    }
  }

  Future<void> applyMessageEvent(MessageCreatedEvent event) async {
    final convId = event.conversationId ?? event.data.conversationId;
    if (convId == null || convId.isEmpty) return;
    final createdAt = event.data.createdAt != null
        ? DateTime.tryParse(event.data.createdAt!)?.toUtc()
        : null;
    await cacheDb.upsertMessage(
      id: event.data.id,
      accountId: event.accountId,
      conversationId: convId,
      role: event.data.role,
      blocks: event.data.blocks,
      runId: event.runId ?? event.data.runId,
      seq: event.seq,
      createdAt: createdAt ?? event.at.toUtc(),
      cachedAt: _clock().toUtc(),
    );
  }

  static List<ChatMessageItem> _decodeListMessagesResponse(
    Response<ListConversations200Response> resp, {
    required String conversationId,
    required DateTime fallbackTime,
  }) {
    final rawExtra = resp.extra[kRawMessageItemsExtraKey];
    if (rawExtra is List && rawExtra.isNotEmpty) {
      final parsed = <ChatMessageItem>[];
      for (final raw in rawExtra) {
        if (raw is! Map) continue;
        final map = Map<String, Object?>.from(raw);
        final id = map['id'] as String?;
        if (id == null || id.isEmpty) continue;
        final role = (map['role'] as String?) ??
            (map['kind'] as String?) ??
            'assistant';
        final blocks = _extractBlocks(map['blocks'], map['text'] ?? map['title']);
        final createdAt = map['created_at'] is String
            ? DateTime.tryParse(map['created_at'] as String)?.toUtc()
            : null;
        final seq = map['seq'] is int ? map['seq'] as int : null;
        parsed.add(
          ChatMessageItem(
            id: id,
            conversationId:
                (map['conversation_id'] as String?) ?? conversationId,
            role: role,
            blocks: blocks,
            runId: map['run_id'] as String?,
            seq: seq,
            createdAt: createdAt ?? fallbackTime,
          ),
        );
      }
      if (parsed.isNotEmpty) {
        return List<ChatMessageItem>.unmodifiable(parsed);
      }
    }

    final items = resp.data?.items ?? const <Conversation>[];
    return items
        .where((c) => c.id != null && c.id!.isNotEmpty)
        .map(
          (c) => ChatMessageItem(
            id: c.id!,
            conversationId: conversationId,
            role: c.kind ?? 'assistant',
            blocks: (c.title != null && c.title!.isNotEmpty)
                ? <EventMessageBlock>[
                    EventMessageBlock(kind: 'text', text: c.title),
                  ]
                : const <EventMessageBlock>[],
            createdAt: (c.createdAt ?? fallbackTime).toUtc(),
          ),
        )
        .toList(growable: false);
  }

  static List<EventMessageBlock> _extractBlocks(
    Object? rawBlocks,
    Object? fallbackText,
  ) {
    if (rawBlocks is List) {
      final result = <EventMessageBlock>[];
      for (final item in rawBlocks) {
        if (item is Map) {
          result.add(EventMessageBlock.fromJson(Map<String, dynamic>.from(item)));
        }
      }
      if (result.isNotEmpty) {
        return List<EventMessageBlock>.unmodifiable(result);
      }
    }
    if (fallbackText is String && fallbackText.isNotEmpty) {
      return List<EventMessageBlock>.unmodifiable(<EventMessageBlock>[
        EventMessageBlock(kind: 'text', text: fallbackText),
      ]);
    }
    return const <EventMessageBlock>[];
  }
}

final conversationRepositoryProvider = Provider<ConversationRepository>((ref) {
  return ConversationRepository(
    api: ref.watch(hugoApiProvider),
    cacheDb: ref.watch(hugoCacheDbProvider),
    readAccountId: () => ref.read(activeAccountIdProvider),
    onConnectivityChanged: (status) {
      ref.read(connectivityStatusProvider.notifier).setStatus(status);
    },
    eventEmitter: ref.watch(hugoDataEventEmitterProvider),
  );
});

final conversationsSnapshotProvider =
    StreamProvider.family<CachedSnapshot<List<Conversation>>, String>(
  (ref, botId) {
    return ref.watch(conversationRepositoryProvider).watchConversations(botId);
  },
);

final messagesSnapshotProvider =
    StreamProvider.family<CachedSnapshot<List<ChatMessageItem>>, String>(
  (ref, conversationId) {
    return ref
        .watch(conversationRepositoryProvider)
        .watchMessages(conversationId);
  },
);
