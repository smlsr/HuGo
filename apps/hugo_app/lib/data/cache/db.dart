import 'dart:convert';
import 'dart:io';

import 'package:drift/drift.dart';
import 'package:drift/native.dart';
import 'package:flutter_riverpod/flutter_riverpod.dart';
import 'package:hugo_api/events.gen.dart';
import 'package:hugo_api/hugo_api.dart';

part 'db.g.dart';

@DataClassName('CachedBotRow')
@TableIndex(name: 'idx_cached_bots_account', columns: {#accountId})
class CachedBots extends Table {
  TextColumn get id => text()();
  TextColumn get accountId => text().withDefault(const Constant(''))();
  TextColumn get name => text().nullable()();
  TextColumn get avatar => text().nullable()();
  TextColumn get instructions => text().nullable()();
  TextColumn get modelsJson => text().nullable()();
  TextColumn get computerId => text().nullable()();
  TextColumn get placement => text().nullable()();
  TextColumn get approvalMode => text().nullable()();
  BoolColumn get memoryOn => boolean().nullable()();
  IntColumn get version => integer().nullable()();
  BoolColumn get online => boolean().withDefault(const Constant(false))();
  TextColumn get presenceState => text().nullable()();
  DateTimeColumn get deletedAt => dateTime().nullable()();
  DateTimeColumn get createdAt => dateTime().nullable()();
  DateTimeColumn get cachedAt => dateTime()();
  TextColumn get rawJson => text()();

  @override
  Set<Column<Object>> get primaryKey => {accountId, id};
}

@DataClassName('CachedConversationRow')
@TableIndex(
  name: 'idx_cached_conversations_account_bot',
  columns: {#accountId, #botId},
)
class CachedConversations extends Table {
  TextColumn get id => text()();
  TextColumn get accountId => text().withDefault(const Constant(''))();
  TextColumn get botId => text().nullable()();
  TextColumn get channelId => text().nullable()();
  TextColumn get kind => text().nullable()();
  TextColumn get title => text().nullable()();
  TextColumn get parentId => text().nullable()();
  DateTimeColumn get createdAt => dateTime().nullable()();
  DateTimeColumn get lastActivityAt => dateTime().nullable()();
  DateTimeColumn get cachedAt => dateTime()();
  TextColumn get rawJson => text()();

  @override
  Set<Column<Object>> get primaryKey => {accountId, id};
}

@DataClassName('CachedMessageRow')
@TableIndex(
  name: 'idx_cached_messages_conv',
  columns: {#accountId, #conversationId, #createdAt},
)
class CachedMessages extends Table {
  TextColumn get id => text()();
  TextColumn get accountId => text().withDefault(const Constant(''))();
  TextColumn get conversationId => text()();
  TextColumn get role => text()();
  TextColumn get blocksJson => text()();
  TextColumn get runId => text().nullable()();
  IntColumn get seq => integer().nullable()();
  DateTimeColumn get createdAt => dateTime()();
  DateTimeColumn get cachedAt => dateTime()();

  @override
  Set<Column<Object>> get primaryKey => {accountId, id};
}

@DataClassName('CachedApprovalRow')
@TableIndex(
  name: 'idx_cached_approvals_account_status',
  columns: {#accountId, #status},
)
class CachedApprovals extends Table {
  TextColumn get id => text()();
  TextColumn get accountId => text().withDefault(const Constant(''))();
  TextColumn get runId => text().nullable()();
  TextColumn get toolCallId => text().nullable()();
  TextColumn get kind => text().nullable()();
  TextColumn get summary => text().nullable()();
  TextColumn get detailJson => text().nullable()();
  TextColumn get status => text().nullable()();
  TextColumn get answer => text().nullable()();
  TextColumn get answeredBy => text().nullable()();
  DateTimeColumn get answeredAt => dateTime().nullable()();
  DateTimeColumn get createdAt => dateTime().nullable()();
  DateTimeColumn get cachedAt => dateTime()();
  TextColumn get rawJson => text()();

  @override
  Set<Column<Object>> get primaryKey => {accountId, id};
}

@DataClassName('CachedEventCursorRow')
@TableIndex(name: 'idx_cached_event_cursors_account', columns: {#accountId})
class CachedEventCursors extends Table {
  TextColumn get streamKey => text()();
  TextColumn get deviceId => text().withDefault(const Constant(''))();
  TextColumn get accountId => text().withDefault(const Constant(''))();
  IntColumn get lastSeq => integer().withDefault(const Constant(0))();
  IntColumn get lastFence => integer().withDefault(const Constant(0))();
  DateTimeColumn get updatedAt => dateTime()();

  @override
  Set<Column<Object>> get primaryKey => {streamKey, deviceId};
}

@DataClassName('CachedSyncMetaRow')
class CachedSyncMeta extends Table {
  TextColumn get accountId => text().withDefault(const Constant(''))();
  TextColumn get scopeKey => text()();
  DateTimeColumn get lastSyncedAt => dateTime()();
  TextColumn get nextCursor => text().nullable()();

  @override
  Set<Column<Object>> get primaryKey => {accountId, scopeKey};
}

/// Offline SQLite cache for conversations, messages, bots, approvals,
/// event stream cursors, and per-scope sync metadata.
///
/// Every query is tenant-scoped by `accountId` so switching accounts never
/// leaks cached rows across tenants. Credentials and tokens are never stored
/// in this database.
@DriftDatabase(
  tables: [
    CachedBots,
    CachedConversations,
    CachedMessages,
    CachedApprovals,
    CachedEventCursors,
    CachedSyncMeta,
  ],
)
class HugoCacheDb extends _$HugoCacheDb {
  HugoCacheDb(super.e);

  factory HugoCacheDb.inMemory() => HugoCacheDb(NativeDatabase.memory());

  factory HugoCacheDb.openFile(File file) =>
      HugoCacheDb(NativeDatabase.createInBackground(file));

  @override
  int get schemaVersion => 1;

  @override
  MigrationStrategy get migration => MigrationStrategy(
        onCreate: (m) => m.createAll(),
        beforeOpen: (details) async {
          await customStatement('PRAGMA foreign_keys = ON');
        },
      );

  // ---------------------------------------------------------------------------
  // Bots
  // ---------------------------------------------------------------------------

  Future<void> upsertBots(
    Iterable<Bot> items, {
    required String accountId,
    DateTime? cachedAt,
  }) async {
    final now = (cachedAt ?? DateTime.now()).toUtc();
    await transaction(() async {
      final existingRows = await (select(cachedBots)
            ..where((t) => t.accountId.equals(accountId)))
          .get();
      final presenceById = <String, CachedBotRow>{
        for (final row in existingRows) row.id: row,
      };
      await batch((b) {
        for (final bot in items) {
          final id = bot.id;
          if (id == null || id.isEmpty) continue;
          final prev = presenceById[id];
          b.insert(
            cachedBots,
            _botToCompanion(
              bot,
              accountId: accountId,
              cachedAt: now,
              online: prev?.online ?? false,
              presenceState: prev?.presenceState,
            ),
            mode: InsertMode.insertOrReplace,
          );
        }
      });
    });
  }

  Future<void> upsertBot(
    Bot bot, {
    required String accountId,
    DateTime? cachedAt,
  }) async {
    final id = bot.id;
    if (id == null || id.isEmpty) return;
    final existing = await (select(cachedBots)
          ..where((t) => t.id.equals(id) & t.accountId.equals(accountId)))
        .getSingleOrNull();
    final companion = _botToCompanion(
      bot,
      accountId: accountId,
      cachedAt: (cachedAt ?? DateTime.now()).toUtc(),
      online: existing?.online ?? false,
      presenceState: existing?.presenceState,
    );
    await into(cachedBots).insertOnConflictUpdate(companion);
  }

  Future<List<Bot>> listBots({required String accountId}) async {
    final rows = await (select(cachedBots)
          ..where((t) => t.accountId.equals(accountId) & t.deletedAt.isNull())
          ..orderBy([
            (t) => OrderingTerm(expression: t.name),
            (t) => OrderingTerm(expression: t.id),
          ]))
        .get();
    return rows.map(rowToBot).toList(growable: false);
  }

  Stream<List<Bot>> watchBots({required String accountId}) {
    final query = select(cachedBots)
      ..where((t) => t.accountId.equals(accountId) & t.deletedAt.isNull())
      ..orderBy([
        (t) => OrderingTerm(expression: t.name),
        (t) => OrderingTerm(expression: t.id),
      ]);
    return query.watch().map(
          (rows) => rows.map(rowToBot).toList(growable: false),
        );
  }

  Future<Bot?> getBot(String botId, {required String accountId}) async {
    final row = await (select(cachedBots)
          ..where((t) => t.id.equals(botId) & t.accountId.equals(accountId)))
        .getSingleOrNull();
    return row == null ? null : rowToBot(row);
  }

  Future<CachedBotRow?> getBotRow(
    String botId, {
    required String accountId,
  }) async {
    return (select(cachedBots)
          ..where((t) => t.id.equals(botId) & t.accountId.equals(accountId)))
        .getSingleOrNull();
  }

  Future<void> updateBotPresence({
    required String botId,
    required String accountId,
    required bool online,
    String? state,
    DateTime? at,
  }) async {
    final now = (at ?? DateTime.now()).toUtc();
    final updated = await (update(cachedBots)
          ..where((t) => t.id.equals(botId) & t.accountId.equals(accountId)))
        .write(
      CachedBotsCompanion(
        online: Value(online),
        presenceState: Value(state),
        cachedAt: Value(now),
      ),
    );
    if (updated == 0) {
      await into(cachedBots).insertOnConflictUpdate(
        CachedBotsCompanion(
          id: Value(botId),
          accountId: Value(accountId),
          online: Value(online),
          presenceState: Value(state),
          cachedAt: Value(now),
          rawJson: Value(jsonEncode(<String, Object?>{'id': botId})),
        ),
      );
    }
  }

  Future<void> deleteBot(String botId, {required String accountId}) async {
    await (delete(cachedBots)
          ..where((t) => t.id.equals(botId) & t.accountId.equals(accountId)))
        .go();
  }

  // ---------------------------------------------------------------------------
  // Conversations
  // ---------------------------------------------------------------------------

  Future<void> upsertConversations(
    Iterable<Conversation> items, {
    required String accountId,
    String? fallbackBotId,
    DateTime? cachedAt,
  }) async {
    final now = (cachedAt ?? DateTime.now()).toUtc();
    await batch((b) {
      for (final conversation in items) {
        final id = conversation.id;
        if (id == null || id.isEmpty) continue;
        b.insert(
          cachedConversations,
          _conversationToCompanion(
            conversation,
            accountId: accountId,
            fallbackBotId: fallbackBotId,
            cachedAt: now,
          ),
          mode: InsertMode.insertOrReplace,
        );
      }
    });
  }

  Future<void> upsertConversation(
    Conversation conversation, {
    required String accountId,
    String? fallbackBotId,
    DateTime? cachedAt,
  }) async {
    final id = conversation.id;
    if (id == null || id.isEmpty) return;
    await into(cachedConversations).insertOnConflictUpdate(
      _conversationToCompanion(
        conversation,
        accountId: accountId,
        fallbackBotId: fallbackBotId,
        cachedAt: (cachedAt ?? DateTime.now()).toUtc(),
      ),
    );
  }

  Future<List<Conversation>> listConversations({
    required String accountId,
    String? botId,
  }) async {
    final query = select(cachedConversations)
      ..where((t) {
        final accountMatch = t.accountId.equals(accountId);
        if (botId != null && botId.isNotEmpty) {
          return accountMatch & t.botId.equals(botId);
        }
        return accountMatch;
      })
      ..orderBy([
        (t) => OrderingTerm(
              expression: t.lastActivityAt,
              mode: OrderingMode.desc,
            ),
        (t) => OrderingTerm(
              expression: t.createdAt,
              mode: OrderingMode.desc,
            ),
        (t) => OrderingTerm(expression: t.id),
      ]);
    final rows = await query.get();
    return rows.map(rowToConversation).toList(growable: false);
  }

  Stream<List<Conversation>> watchConversations({
    required String accountId,
    String? botId,
  }) {
    final query = select(cachedConversations)
      ..where((t) {
        final accountMatch = t.accountId.equals(accountId);
        if (botId != null && botId.isNotEmpty) {
          return accountMatch & t.botId.equals(botId);
        }
        return accountMatch;
      })
      ..orderBy([
        (t) => OrderingTerm(
              expression: t.lastActivityAt,
              mode: OrderingMode.desc,
            ),
        (t) => OrderingTerm(
              expression: t.createdAt,
              mode: OrderingMode.desc,
            ),
        (t) => OrderingTerm(expression: t.id),
      ]);
    return query.watch().map(
          (rows) => rows.map(rowToConversation).toList(growable: false),
        );
  }

  Future<Conversation?> getConversation(
    String conversationId, {
    required String accountId,
  }) async {
    final row = await (select(cachedConversations)
          ..where(
            (t) => t.id.equals(conversationId) & t.accountId.equals(accountId),
          ))
        .getSingleOrNull();
    return row == null ? null : rowToConversation(row);
  }

  // ---------------------------------------------------------------------------
  // Messages
  // ---------------------------------------------------------------------------

  Future<void> upsertMessages(
    Iterable<CachedMessagesCompanion> entries,
  ) async {
    await batch((b) {
      for (final entry in entries) {
        b.insert(cachedMessages, entry, mode: InsertMode.insertOrReplace);
      }
    });
  }

  Future<void> upsertMessage({
    required String id,
    required String accountId,
    required String conversationId,
    required String role,
    required List<EventMessageBlock> blocks,
    String? runId,
    int? seq,
    required DateTime createdAt,
    DateTime? cachedAt,
  }) async {
    final now = (cachedAt ?? DateTime.now()).toUtc();
    final createdUtc = createdAt.toUtc();
    await into(cachedMessages).insertOnConflictUpdate(
      CachedMessagesCompanion(
        id: Value(id),
        accountId: Value(accountId),
        conversationId: Value(conversationId),
        role: Value(role),
        blocksJson: Value(encodeMessageBlocks(blocks)),
        runId: Value(runId),
        seq: Value(seq),
        createdAt: Value(createdUtc),
        cachedAt: Value(now),
      ),
    );
    await (update(cachedConversations)
          ..where(
            (t) => t.id.equals(conversationId) & t.accountId.equals(accountId),
          ))
        .write(CachedConversationsCompanion(lastActivityAt: Value(createdUtc)));
  }

  Future<List<CachedMessageRow>> listMessages({
    required String accountId,
    required String conversationId,
  }) async {
    return (select(cachedMessages)
          ..where(
            (t) =>
                t.accountId.equals(accountId) &
                t.conversationId.equals(conversationId),
          )
          ..orderBy([
            (t) => OrderingTerm(expression: t.createdAt),
            (t) => OrderingTerm(expression: t.seq),
            (t) => OrderingTerm(expression: t.id),
          ]))
        .get();
  }

  Stream<List<CachedMessageRow>> watchMessages({
    required String accountId,
    required String conversationId,
  }) {
    return (select(cachedMessages)
          ..where(
            (t) =>
                t.accountId.equals(accountId) &
                t.conversationId.equals(conversationId),
          )
          ..orderBy([
            (t) => OrderingTerm(expression: t.createdAt),
            (t) => OrderingTerm(expression: t.seq),
            (t) => OrderingTerm(expression: t.id),
          ]))
        .watch();
  }

  // ---------------------------------------------------------------------------
  // Approvals
  // ---------------------------------------------------------------------------

  Future<void> upsertApprovals(
    Iterable<Approval> items, {
    required String accountId,
    DateTime? cachedAt,
  }) async {
    final now = (cachedAt ?? DateTime.now()).toUtc();
    await batch((b) {
      for (final approval in items) {
        final id = approval.id;
        if (id == null || id.isEmpty) continue;
        b.insert(
          cachedApprovals,
          _approvalToCompanion(approval, accountId: accountId, cachedAt: now),
          mode: InsertMode.insertOrReplace,
        );
      }
    });
  }

  Future<void> upsertApproval(
    Approval approval, {
    required String accountId,
    DateTime? cachedAt,
  }) async {
    final id = approval.id;
    if (id == null || id.isEmpty) return;
    await into(cachedApprovals).insertOnConflictUpdate(
      _approvalToCompanion(
        approval,
        accountId: accountId,
        cachedAt: (cachedAt ?? DateTime.now()).toUtc(),
      ),
    );
  }

  Future<List<Approval>> listApprovals({
    required String accountId,
    String? status,
  }) async {
    final query = select(cachedApprovals)
      ..where((t) {
        final accountMatch = t.accountId.equals(accountId);
        if (status != null && status.isNotEmpty) {
          return accountMatch & t.status.equals(status);
        }
        return accountMatch;
      })
      ..orderBy([
        (t) => OrderingTerm(
              expression: t.createdAt,
              mode: OrderingMode.desc,
            ),
        (t) => OrderingTerm(expression: t.id),
      ]);
    final rows = await query.get();
    return rows.map(rowToApproval).toList(growable: false);
  }

  Stream<List<Approval>> watchApprovals({
    required String accountId,
    String? status,
  }) {
    final query = select(cachedApprovals)
      ..where((t) {
        final accountMatch = t.accountId.equals(accountId);
        if (status != null && status.isNotEmpty) {
          return accountMatch & t.status.equals(status);
        }
        return accountMatch;
      })
      ..orderBy([
        (t) => OrderingTerm(
              expression: t.createdAt,
              mode: OrderingMode.desc,
            ),
        (t) => OrderingTerm(expression: t.id),
      ]);
    return query.watch().map(
          (rows) => rows.map(rowToApproval).toList(growable: false),
        );
  }

  Future<Approval?> getApproval(
    String approvalId, {
    required String accountId,
  }) async {
    final row = await (select(cachedApprovals)
          ..where(
            (t) => t.id.equals(approvalId) & t.accountId.equals(accountId),
          ))
        .getSingleOrNull();
    return row == null ? null : rowToApproval(row);
  }

  // ---------------------------------------------------------------------------
  // Event Cursors (monotonic per (streamKey, deviceId))
  // ---------------------------------------------------------------------------

  Future<CachedEventCursorRow?> getCursor({
    required String streamKey,
    required String deviceId,
  }) {
    return (select(cachedEventCursors)
          ..where(
            (t) => t.streamKey.equals(streamKey) & t.deviceId.equals(deviceId),
          ))
        .getSingleOrNull();
  }

  Future<List<CachedEventCursorRow>> listCursorsForStream(String streamKey) {
    return (select(cachedEventCursors)
          ..where((t) => t.streamKey.equals(streamKey)))
        .get();
  }

  Future<int> getMaxSeqForStream(String streamKey) async {
    final rows = await listCursorsForStream(streamKey);
    var maxSeq = 0;
    for (final row in rows) {
      if (row.lastSeq > maxSeq) {
        maxSeq = row.lastSeq;
      }
    }
    return maxSeq;
  }

  /// Monotonically advances the persisted cursor for `(streamKey, deviceId)`.
  ///
  /// Returns `true` when the row was inserted or moved forward; returns `false`
  /// when `seq` is lower than or equal to the already-persisted `lastSeq`.
  Future<bool> advanceCursor({
    required String streamKey,
    required String accountId,
    required String deviceId,
    required int seq,
    required int fence,
    DateTime? updatedAt,
  }) async {
    final now = (updatedAt ?? DateTime.now()).toUtc();
    return transaction(() async {
      final existing = await (select(cachedEventCursors)
            ..where(
              (t) =>
                  t.streamKey.equals(streamKey) & t.deviceId.equals(deviceId),
            ))
          .getSingleOrNull();
      if (existing != null && seq <= existing.lastSeq) {
        if (fence > existing.lastFence) {
          await (update(cachedEventCursors)
                ..where(
                  (t) =>
                      t.streamKey.equals(streamKey) &
                      t.deviceId.equals(deviceId),
                ))
              .write(
            CachedEventCursorsCompanion(
              lastFence: Value(fence),
              updatedAt: Value(now),
            ),
          );
        }
        return false;
      }
      final nextFence =
          existing != null && existing.lastFence > fence ? existing.lastFence : fence;
      await into(cachedEventCursors).insertOnConflictUpdate(
        CachedEventCursorsCompanion(
          streamKey: Value(streamKey),
          deviceId: Value(deviceId),
          accountId: Value(accountId),
          lastSeq: Value(seq),
          lastFence: Value(nextFence),
          updatedAt: Value(now),
        ),
      );
      return true;
    });
  }

  // ---------------------------------------------------------------------------
  // Sync Metadata & Tenant Cleanup
  // ---------------------------------------------------------------------------

  Future<void> setSyncMeta({
    required String accountId,
    required String scopeKey,
    required DateTime lastSyncedAt,
    String? nextCursor,
  }) async {
    await into(cachedSyncMeta).insertOnConflictUpdate(
      CachedSyncMetaCompanion(
        accountId: Value(accountId),
        scopeKey: Value(scopeKey),
        lastSyncedAt: Value(lastSyncedAt.toUtc()),
        nextCursor: Value(nextCursor),
      ),
    );
  }

  Future<CachedSyncMetaRow?> getSyncMeta({
    required String accountId,
    required String scopeKey,
  }) {
    return (select(cachedSyncMeta)
          ..where(
            (t) => t.accountId.equals(accountId) & t.scopeKey.equals(scopeKey),
          ))
        .getSingleOrNull();
  }

  Future<void> clearAccount(String accountId) async {
    await transaction(() async {
      await (delete(cachedBots)..where((t) => t.accountId.equals(accountId)))
          .go();
      await (delete(cachedConversations)
            ..where((t) => t.accountId.equals(accountId)))
          .go();
      await (delete(cachedMessages)
            ..where((t) => t.accountId.equals(accountId)))
          .go();
      await (delete(cachedApprovals)
            ..where((t) => t.accountId.equals(accountId)))
          .go();
      await (delete(cachedEventCursors)
            ..where((t) => t.accountId.equals(accountId)))
          .go();
      await (delete(cachedSyncMeta)
            ..where((t) => t.accountId.equals(accountId)))
          .go();
    });
  }

  Future<void> clearAll() async {
    await transaction(() async {
      await delete(cachedBots).go();
      await delete(cachedConversations).go();
      await delete(cachedMessages).go();
      await delete(cachedApprovals).go();
      await delete(cachedEventCursors).go();
      await delete(cachedSyncMeta).go();
    });
  }

  // ---------------------------------------------------------------------------
  // Serialization helpers using generated hugo_api models
  // ---------------------------------------------------------------------------

  static String encodeMessageBlocks(List<EventMessageBlock> blocks) {
    return jsonEncode(blocks.map((b) => b.toJson()).toList(growable: false));
  }

  static List<EventMessageBlock> decodeMessageBlocks(String blocksJson) {
    final decoded = jsonDecode(blocksJson);
    if (decoded is! List) return const <EventMessageBlock>[];
    final result = <EventMessageBlock>[];
    for (final item in decoded) {
      if (item is Map) {
        result.add(EventMessageBlock.fromJson(Map<String, dynamic>.from(item)));
      }
    }
    return List<EventMessageBlock>.unmodifiable(result);
  }

  static Bot rowToBot(CachedBotRow row) {
    final decoded = jsonDecode(row.rawJson);
    if (decoded is Map) {
      return Bot.fromJson(Map<String, dynamic>.from(decoded));
    }
    return Bot(
      id: row.id,
      name: row.name,
      avatar: row.avatar,
      instructions: row.instructions,
      computerId: row.computerId,
      placement: row.placement,
      approvalMode: row.approvalMode,
      memoryOn: row.memoryOn,
      version: row.version,
      deletedAt: row.deletedAt,
      createdAt: row.createdAt,
    );
  }

  static Conversation rowToConversation(CachedConversationRow row) {
    final decoded = jsonDecode(row.rawJson);
    if (decoded is Map) {
      return Conversation.fromJson(Map<String, dynamic>.from(decoded));
    }
    return Conversation(
      id: row.id,
      botId: row.botId,
      channelId: row.channelId,
      kind: row.kind,
      title: row.title,
      parentId: row.parentId,
      createdAt: row.createdAt,
    );
  }

  static Approval rowToApproval(CachedApprovalRow row) {
    final decoded = jsonDecode(row.rawJson);
    if (decoded is Map) {
      return Approval.fromJson(Map<String, dynamic>.from(decoded));
    }
    return Approval(
      id: row.id,
      runId: row.runId,
      toolCallId: row.toolCallId,
      kind: row.kind,
      summary: row.summary,
      status: row.status,
      answer: row.answer,
      answeredBy: row.answeredBy,
      answeredAt: row.answeredAt,
      createdAt: row.createdAt,
    );
  }

  static CachedBotsCompanion _botToCompanion(
    Bot bot, {
    required String accountId,
    required DateTime cachedAt,
    bool online = false,
    String? presenceState,
  }) {
    return CachedBotsCompanion(
      id: Value(bot.id!),
      accountId: Value(accountId),
      name: Value(bot.name),
      avatar: Value(bot.avatar),
      instructions: Value(bot.instructions),
      modelsJson: Value(bot.models == null ? null : jsonEncode(bot.models)),
      computerId: Value(bot.computerId),
      placement: Value(bot.placement),
      approvalMode: Value(bot.approvalMode),
      memoryOn: Value(bot.memoryOn),
      version: Value(bot.version),
      online: Value(online),
      presenceState: Value(presenceState),
      deletedAt: Value(bot.deletedAt?.toUtc()),
      createdAt: Value(bot.createdAt?.toUtc()),
      cachedAt: Value(cachedAt),
      rawJson: Value(jsonEncode(bot.toJson())),
    );
  }

  static CachedConversationsCompanion _conversationToCompanion(
    Conversation conversation, {
    required String accountId,
    required DateTime cachedAt,
    String? fallbackBotId,
  }) {
    final effectiveBotId =
        (conversation.botId != null && conversation.botId!.isNotEmpty)
            ? conversation.botId
            : fallbackBotId;
    final normalized = effectiveBotId != conversation.botId
        ? conversation.copyWith(botId: effectiveBotId)
        : conversation;
    return CachedConversationsCompanion(
      id: Value(normalized.id!),
      accountId: Value(accountId),
      botId: Value(normalized.botId),
      channelId: Value(normalized.channelId),
      kind: Value(normalized.kind),
      title: Value(normalized.title),
      parentId: Value(normalized.parentId),
      createdAt: Value(normalized.createdAt?.toUtc()),
      lastActivityAt: Value(normalized.createdAt?.toUtc() ?? cachedAt),
      cachedAt: Value(cachedAt),
      rawJson: Value(jsonEncode(normalized.toJson())),
    );
  }

  static CachedApprovalsCompanion _approvalToCompanion(
    Approval approval, {
    required String accountId,
    required DateTime cachedAt,
  }) {
    return CachedApprovalsCompanion(
      id: Value(approval.id!),
      accountId: Value(accountId),
      runId: Value(approval.runId),
      toolCallId: Value(approval.toolCallId),
      kind: Value(approval.kind),
      summary: Value(approval.summary),
      detailJson:
          Value(approval.detail == null ? null : jsonEncode(approval.detail)),
      status: Value(approval.status),
      answer: Value(approval.answer),
      answeredBy: Value(approval.answeredBy),
      answeredAt: Value(approval.answeredAt?.toUtc()),
      createdAt: Value(approval.createdAt?.toUtc()),
      cachedAt: Value(cachedAt),
      rawJson: Value(jsonEncode(approval.toJson())),
    );
  }
}

/// Provides the local Drift offline cache database.
///
/// Defaults to an in-memory SQLite database so tests and unconfigured launches
/// stay hermetic; desktop/mobile app bootstrap overrides this provider with
/// [HugoCacheDb.openFile].
final hugoCacheDbProvider = Provider<HugoCacheDb>((ref) {
  final db = HugoCacheDb.inMemory();
  ref.onDispose(db.close);
  return db;
});
