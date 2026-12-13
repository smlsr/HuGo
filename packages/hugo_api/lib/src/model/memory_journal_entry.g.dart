// GENERATED CODE - DO NOT MODIFY BY HAND

part of 'memory_journal_entry.dart';

// **************************************************************************
// CopyWithGenerator
// **************************************************************************

abstract class _$MemoryJournalEntryCWProxy {
  MemoryJournalEntry id(String id);

  MemoryJournalEntry botId(String botId);

  MemoryJournalEntry path(String path);

  MemoryJournalEntry before(String? before);

  MemoryJournalEntry after(String? after);

  MemoryJournalEntry runId(String? runId);

  MemoryJournalEntry actor(String actor);

  MemoryJournalEntry createdAt(DateTime createdAt);

  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `MemoryJournalEntry(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// MemoryJournalEntry(...).copyWith(id: 12, name: "My name")
  /// ````
  MemoryJournalEntry call({
    String id,
    String botId,
    String path,
    String? before,
    String? after,
    String? runId,
    String actor,
    DateTime createdAt,
  });
}

/// Proxy class for `copyWith` functionality. This is a callable class and can be used as follows: `instanceOfMemoryJournalEntry.copyWith(...)`. Additionally contains functions for specific fields e.g. `instanceOfMemoryJournalEntry.copyWith.fieldName(...)`
class _$MemoryJournalEntryCWProxyImpl implements _$MemoryJournalEntryCWProxy {
  const _$MemoryJournalEntryCWProxyImpl(this._value);

  final MemoryJournalEntry _value;

  @override
  MemoryJournalEntry id(String id) => this(id: id);

  @override
  MemoryJournalEntry botId(String botId) => this(botId: botId);

  @override
  MemoryJournalEntry path(String path) => this(path: path);

  @override
  MemoryJournalEntry before(String? before) => this(before: before);

  @override
  MemoryJournalEntry after(String? after) => this(after: after);

  @override
  MemoryJournalEntry runId(String? runId) => this(runId: runId);

  @override
  MemoryJournalEntry actor(String actor) => this(actor: actor);

  @override
  MemoryJournalEntry createdAt(DateTime createdAt) =>
      this(createdAt: createdAt);

  @override
  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `MemoryJournalEntry(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// MemoryJournalEntry(...).copyWith(id: 12, name: "My name")
  /// ````
  MemoryJournalEntry call({
    Object? id = const $CopyWithPlaceholder(),
    Object? botId = const $CopyWithPlaceholder(),
    Object? path = const $CopyWithPlaceholder(),
    Object? before = const $CopyWithPlaceholder(),
    Object? after = const $CopyWithPlaceholder(),
    Object? runId = const $CopyWithPlaceholder(),
    Object? actor = const $CopyWithPlaceholder(),
    Object? createdAt = const $CopyWithPlaceholder(),
  }) {
    return MemoryJournalEntry(
      id: id == const $CopyWithPlaceholder()
          ? _value.id
          // ignore: cast_nullable_to_non_nullable
          : id as String,
      botId: botId == const $CopyWithPlaceholder()
          ? _value.botId
          // ignore: cast_nullable_to_non_nullable
          : botId as String,
      path: path == const $CopyWithPlaceholder()
          ? _value.path
          // ignore: cast_nullable_to_non_nullable
          : path as String,
      before: before == const $CopyWithPlaceholder()
          ? _value.before
          // ignore: cast_nullable_to_non_nullable
          : before as String?,
      after: after == const $CopyWithPlaceholder()
          ? _value.after
          // ignore: cast_nullable_to_non_nullable
          : after as String?,
      runId: runId == const $CopyWithPlaceholder()
          ? _value.runId
          // ignore: cast_nullable_to_non_nullable
          : runId as String?,
      actor: actor == const $CopyWithPlaceholder()
          ? _value.actor
          // ignore: cast_nullable_to_non_nullable
          : actor as String,
      createdAt: createdAt == const $CopyWithPlaceholder()
          ? _value.createdAt
          // ignore: cast_nullable_to_non_nullable
          : createdAt as DateTime,
    );
  }
}

extension $MemoryJournalEntryCopyWith on MemoryJournalEntry {
  /// Returns a callable class that can be used as follows: `instanceOfMemoryJournalEntry.copyWith(...)` or like so:`instanceOfMemoryJournalEntry.copyWith.fieldName(...)`.
  // ignore: library_private_types_in_public_api
  _$MemoryJournalEntryCWProxy get copyWith =>
      _$MemoryJournalEntryCWProxyImpl(this);
}

// **************************************************************************
// JsonSerializableGenerator
// **************************************************************************

MemoryJournalEntry _$MemoryJournalEntryFromJson(Map<String, dynamic> json) =>
    $checkedCreate(
      'MemoryJournalEntry',
      json,
      ($checkedConvert) {
        $checkKeys(
          json,
          requiredKeys: const ['id', 'bot_id', 'path', 'actor', 'created_at'],
        );
        final val = MemoryJournalEntry(
          id: $checkedConvert('id', (v) => v as String),
          botId: $checkedConvert('bot_id', (v) => v as String),
          path: $checkedConvert('path', (v) => v as String),
          before: $checkedConvert('before', (v) => v as String?),
          after: $checkedConvert('after', (v) => v as String?),
          runId: $checkedConvert('run_id', (v) => v as String?),
          actor: $checkedConvert('actor', (v) => v as String),
          createdAt: $checkedConvert(
            'created_at',
            (v) => DateTime.parse(v as String),
          ),
        );
        return val;
      },
      fieldKeyMap: const {
        'botId': 'bot_id',
        'runId': 'run_id',
        'createdAt': 'created_at',
      },
    );

Map<String, dynamic> _$MemoryJournalEntryToJson(MemoryJournalEntry instance) =>
    <String, dynamic>{
      'id': instance.id,
      'bot_id': instance.botId,
      'path': instance.path,
      'before': ?instance.before,
      'after': ?instance.after,
      'run_id': ?instance.runId,
      'actor': instance.actor,
      'created_at': instance.createdAt.toIso8601String(),
    };
