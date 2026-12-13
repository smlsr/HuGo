// GENERATED CODE - DO NOT MODIFY BY HAND

part of 'knowledge_entry.dart';

// **************************************************************************
// CopyWithGenerator
// **************************************************************************

abstract class _$KnowledgeEntryCWProxy {
  KnowledgeEntry id(String id);

  KnowledgeEntry layer(KnowledgeLayer layer);

  KnowledgeEntry scopeId(String scopeId);

  KnowledgeEntry key(String key);

  KnowledgeEntry title(String title);

  KnowledgeEntry content(String content);

  KnowledgeEntry status(KnowledgeStatus status);

  KnowledgeEntry rev(int rev);

  KnowledgeEntry sourceRunId(String? sourceRunId);

  KnowledgeEntry sourceBotId(String? sourceBotId);

  KnowledgeEntry updatedBy(String updatedBy);

  KnowledgeEntry approvedBy(String? approvedBy);

  KnowledgeEntry updatedAt(DateTime updatedAt);

  KnowledgeEntry createdAt(DateTime createdAt);

  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `KnowledgeEntry(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// KnowledgeEntry(...).copyWith(id: 12, name: "My name")
  /// ````
  KnowledgeEntry call({
    String id,
    KnowledgeLayer layer,
    String scopeId,
    String key,
    String title,
    String content,
    KnowledgeStatus status,
    int rev,
    String? sourceRunId,
    String? sourceBotId,
    String updatedBy,
    String? approvedBy,
    DateTime updatedAt,
    DateTime createdAt,
  });
}

/// Proxy class for `copyWith` functionality. This is a callable class and can be used as follows: `instanceOfKnowledgeEntry.copyWith(...)`. Additionally contains functions for specific fields e.g. `instanceOfKnowledgeEntry.copyWith.fieldName(...)`
class _$KnowledgeEntryCWProxyImpl implements _$KnowledgeEntryCWProxy {
  const _$KnowledgeEntryCWProxyImpl(this._value);

  final KnowledgeEntry _value;

  @override
  KnowledgeEntry id(String id) => this(id: id);

  @override
  KnowledgeEntry layer(KnowledgeLayer layer) => this(layer: layer);

  @override
  KnowledgeEntry scopeId(String scopeId) => this(scopeId: scopeId);

  @override
  KnowledgeEntry key(String key) => this(key: key);

  @override
  KnowledgeEntry title(String title) => this(title: title);

  @override
  KnowledgeEntry content(String content) => this(content: content);

  @override
  KnowledgeEntry status(KnowledgeStatus status) => this(status: status);

  @override
  KnowledgeEntry rev(int rev) => this(rev: rev);

  @override
  KnowledgeEntry sourceRunId(String? sourceRunId) =>
      this(sourceRunId: sourceRunId);

  @override
  KnowledgeEntry sourceBotId(String? sourceBotId) =>
      this(sourceBotId: sourceBotId);

  @override
  KnowledgeEntry updatedBy(String updatedBy) => this(updatedBy: updatedBy);

  @override
  KnowledgeEntry approvedBy(String? approvedBy) => this(approvedBy: approvedBy);

  @override
  KnowledgeEntry updatedAt(DateTime updatedAt) => this(updatedAt: updatedAt);

  @override
  KnowledgeEntry createdAt(DateTime createdAt) => this(createdAt: createdAt);

  @override
  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `KnowledgeEntry(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// KnowledgeEntry(...).copyWith(id: 12, name: "My name")
  /// ````
  KnowledgeEntry call({
    Object? id = const $CopyWithPlaceholder(),
    Object? layer = const $CopyWithPlaceholder(),
    Object? scopeId = const $CopyWithPlaceholder(),
    Object? key = const $CopyWithPlaceholder(),
    Object? title = const $CopyWithPlaceholder(),
    Object? content = const $CopyWithPlaceholder(),
    Object? status = const $CopyWithPlaceholder(),
    Object? rev = const $CopyWithPlaceholder(),
    Object? sourceRunId = const $CopyWithPlaceholder(),
    Object? sourceBotId = const $CopyWithPlaceholder(),
    Object? updatedBy = const $CopyWithPlaceholder(),
    Object? approvedBy = const $CopyWithPlaceholder(),
    Object? updatedAt = const $CopyWithPlaceholder(),
    Object? createdAt = const $CopyWithPlaceholder(),
  }) {
    return KnowledgeEntry(
      id: id == const $CopyWithPlaceholder()
          ? _value.id
          // ignore: cast_nullable_to_non_nullable
          : id as String,
      layer: layer == const $CopyWithPlaceholder()
          ? _value.layer
          // ignore: cast_nullable_to_non_nullable
          : layer as KnowledgeLayer,
      scopeId: scopeId == const $CopyWithPlaceholder()
          ? _value.scopeId
          // ignore: cast_nullable_to_non_nullable
          : scopeId as String,
      key: key == const $CopyWithPlaceholder()
          ? _value.key
          // ignore: cast_nullable_to_non_nullable
          : key as String,
      title: title == const $CopyWithPlaceholder()
          ? _value.title
          // ignore: cast_nullable_to_non_nullable
          : title as String,
      content: content == const $CopyWithPlaceholder()
          ? _value.content
          // ignore: cast_nullable_to_non_nullable
          : content as String,
      status: status == const $CopyWithPlaceholder()
          ? _value.status
          // ignore: cast_nullable_to_non_nullable
          : status as KnowledgeStatus,
      rev: rev == const $CopyWithPlaceholder()
          ? _value.rev
          // ignore: cast_nullable_to_non_nullable
          : rev as int,
      sourceRunId: sourceRunId == const $CopyWithPlaceholder()
          ? _value.sourceRunId
          // ignore: cast_nullable_to_non_nullable
          : sourceRunId as String?,
      sourceBotId: sourceBotId == const $CopyWithPlaceholder()
          ? _value.sourceBotId
          // ignore: cast_nullable_to_non_nullable
          : sourceBotId as String?,
      updatedBy: updatedBy == const $CopyWithPlaceholder()
          ? _value.updatedBy
          // ignore: cast_nullable_to_non_nullable
          : updatedBy as String,
      approvedBy: approvedBy == const $CopyWithPlaceholder()
          ? _value.approvedBy
          // ignore: cast_nullable_to_non_nullable
          : approvedBy as String?,
      updatedAt: updatedAt == const $CopyWithPlaceholder()
          ? _value.updatedAt
          // ignore: cast_nullable_to_non_nullable
          : updatedAt as DateTime,
      createdAt: createdAt == const $CopyWithPlaceholder()
          ? _value.createdAt
          // ignore: cast_nullable_to_non_nullable
          : createdAt as DateTime,
    );
  }
}

extension $KnowledgeEntryCopyWith on KnowledgeEntry {
  /// Returns a callable class that can be used as follows: `instanceOfKnowledgeEntry.copyWith(...)` or like so:`instanceOfKnowledgeEntry.copyWith.fieldName(...)`.
  // ignore: library_private_types_in_public_api
  _$KnowledgeEntryCWProxy get copyWith => _$KnowledgeEntryCWProxyImpl(this);
}

// **************************************************************************
// JsonSerializableGenerator
// **************************************************************************

KnowledgeEntry _$KnowledgeEntryFromJson(Map<String, dynamic> json) =>
    $checkedCreate(
      'KnowledgeEntry',
      json,
      ($checkedConvert) {
        $checkKeys(
          json,
          requiredKeys: const [
            'id',
            'layer',
            'scope_id',
            'key',
            'title',
            'content',
            'status',
            'rev',
            'updated_by',
            'updated_at',
            'created_at',
          ],
        );
        final val = KnowledgeEntry(
          id: $checkedConvert('id', (v) => v as String),
          layer: $checkedConvert(
            'layer',
            (v) => $enumDecode(_$KnowledgeLayerEnumMap, v),
          ),
          scopeId: $checkedConvert('scope_id', (v) => v as String),
          key: $checkedConvert('key', (v) => v as String),
          title: $checkedConvert('title', (v) => v as String),
          content: $checkedConvert('content', (v) => v as String),
          status: $checkedConvert(
            'status',
            (v) => $enumDecode(_$KnowledgeStatusEnumMap, v),
          ),
          rev: $checkedConvert('rev', (v) => (v as num).toInt()),
          sourceRunId: $checkedConvert('source_run_id', (v) => v as String?),
          sourceBotId: $checkedConvert('source_bot_id', (v) => v as String?),
          updatedBy: $checkedConvert('updated_by', (v) => v as String),
          approvedBy: $checkedConvert('approved_by', (v) => v as String?),
          updatedAt: $checkedConvert(
            'updated_at',
            (v) => DateTime.parse(v as String),
          ),
          createdAt: $checkedConvert(
            'created_at',
            (v) => DateTime.parse(v as String),
          ),
        );
        return val;
      },
      fieldKeyMap: const {
        'scopeId': 'scope_id',
        'sourceRunId': 'source_run_id',
        'sourceBotId': 'source_bot_id',
        'updatedBy': 'updated_by',
        'approvedBy': 'approved_by',
        'updatedAt': 'updated_at',
        'createdAt': 'created_at',
      },
    );

Map<String, dynamic> _$KnowledgeEntryToJson(KnowledgeEntry instance) =>
    <String, dynamic>{
      'id': instance.id,
      'layer': _$KnowledgeLayerEnumMap[instance.layer]!,
      'scope_id': instance.scopeId,
      'key': instance.key,
      'title': instance.title,
      'content': instance.content,
      'status': _$KnowledgeStatusEnumMap[instance.status]!,
      'rev': instance.rev,
      'source_run_id': ?instance.sourceRunId,
      'source_bot_id': ?instance.sourceBotId,
      'updated_by': instance.updatedBy,
      'approved_by': ?instance.approvedBy,
      'updated_at': instance.updatedAt.toIso8601String(),
      'created_at': instance.createdAt.toIso8601String(),
    };

const _$KnowledgeLayerEnumMap = {
  KnowledgeLayer.agentKnowledge: 'agent_knowledge',
  KnowledgeLayer.taskKnowledge: 'task_knowledge',
  KnowledgeLayer.globalKnowledge: 'global_knowledge',
};

const _$KnowledgeStatusEnumMap = {
  KnowledgeStatus.active: 'active',
  KnowledgeStatus.proposed: 'proposed',
  KnowledgeStatus.rejected: 'rejected',
  KnowledgeStatus.archived: 'archived',
};
