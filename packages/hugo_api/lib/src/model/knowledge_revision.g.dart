// GENERATED CODE - DO NOT MODIFY BY HAND

part of 'knowledge_revision.dart';

// **************************************************************************
// CopyWithGenerator
// **************************************************************************

abstract class _$KnowledgeRevisionCWProxy {
  KnowledgeRevision id(String id);

  KnowledgeRevision entryId(String entryId);

  KnowledgeRevision layer(KnowledgeLayer layer);

  KnowledgeRevision scopeId(String scopeId);

  KnowledgeRevision key(String key);

  KnowledgeRevision rev(int rev);

  KnowledgeRevision before(String? before);

  KnowledgeRevision after(String after);

  KnowledgeRevision summary(String summary);

  KnowledgeRevision runId(String? runId);

  KnowledgeRevision actor(String actor);

  KnowledgeRevision createdAt(DateTime createdAt);

  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `KnowledgeRevision(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// KnowledgeRevision(...).copyWith(id: 12, name: "My name")
  /// ````
  KnowledgeRevision call({
    String id,
    String entryId,
    KnowledgeLayer layer,
    String scopeId,
    String key,
    int rev,
    String? before,
    String after,
    String summary,
    String? runId,
    String actor,
    DateTime createdAt,
  });
}

/// Proxy class for `copyWith` functionality. This is a callable class and can be used as follows: `instanceOfKnowledgeRevision.copyWith(...)`. Additionally contains functions for specific fields e.g. `instanceOfKnowledgeRevision.copyWith.fieldName(...)`
class _$KnowledgeRevisionCWProxyImpl implements _$KnowledgeRevisionCWProxy {
  const _$KnowledgeRevisionCWProxyImpl(this._value);

  final KnowledgeRevision _value;

  @override
  KnowledgeRevision id(String id) => this(id: id);

  @override
  KnowledgeRevision entryId(String entryId) => this(entryId: entryId);

  @override
  KnowledgeRevision layer(KnowledgeLayer layer) => this(layer: layer);

  @override
  KnowledgeRevision scopeId(String scopeId) => this(scopeId: scopeId);

  @override
  KnowledgeRevision key(String key) => this(key: key);

  @override
  KnowledgeRevision rev(int rev) => this(rev: rev);

  @override
  KnowledgeRevision before(String? before) => this(before: before);

  @override
  KnowledgeRevision after(String after) => this(after: after);

  @override
  KnowledgeRevision summary(String summary) => this(summary: summary);

  @override
  KnowledgeRevision runId(String? runId) => this(runId: runId);

  @override
  KnowledgeRevision actor(String actor) => this(actor: actor);

  @override
  KnowledgeRevision createdAt(DateTime createdAt) => this(createdAt: createdAt);

  @override
  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `KnowledgeRevision(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// KnowledgeRevision(...).copyWith(id: 12, name: "My name")
  /// ````
  KnowledgeRevision call({
    Object? id = const $CopyWithPlaceholder(),
    Object? entryId = const $CopyWithPlaceholder(),
    Object? layer = const $CopyWithPlaceholder(),
    Object? scopeId = const $CopyWithPlaceholder(),
    Object? key = const $CopyWithPlaceholder(),
    Object? rev = const $CopyWithPlaceholder(),
    Object? before = const $CopyWithPlaceholder(),
    Object? after = const $CopyWithPlaceholder(),
    Object? summary = const $CopyWithPlaceholder(),
    Object? runId = const $CopyWithPlaceholder(),
    Object? actor = const $CopyWithPlaceholder(),
    Object? createdAt = const $CopyWithPlaceholder(),
  }) {
    return KnowledgeRevision(
      id: id == const $CopyWithPlaceholder()
          ? _value.id
          // ignore: cast_nullable_to_non_nullable
          : id as String,
      entryId: entryId == const $CopyWithPlaceholder()
          ? _value.entryId
          // ignore: cast_nullable_to_non_nullable
          : entryId as String,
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
      rev: rev == const $CopyWithPlaceholder()
          ? _value.rev
          // ignore: cast_nullable_to_non_nullable
          : rev as int,
      before: before == const $CopyWithPlaceholder()
          ? _value.before
          // ignore: cast_nullable_to_non_nullable
          : before as String?,
      after: after == const $CopyWithPlaceholder()
          ? _value.after
          // ignore: cast_nullable_to_non_nullable
          : after as String,
      summary: summary == const $CopyWithPlaceholder()
          ? _value.summary
          // ignore: cast_nullable_to_non_nullable
          : summary as String,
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

extension $KnowledgeRevisionCopyWith on KnowledgeRevision {
  /// Returns a callable class that can be used as follows: `instanceOfKnowledgeRevision.copyWith(...)` or like so:`instanceOfKnowledgeRevision.copyWith.fieldName(...)`.
  // ignore: library_private_types_in_public_api
  _$KnowledgeRevisionCWProxy get copyWith =>
      _$KnowledgeRevisionCWProxyImpl(this);
}

// **************************************************************************
// JsonSerializableGenerator
// **************************************************************************

KnowledgeRevision _$KnowledgeRevisionFromJson(Map<String, dynamic> json) =>
    $checkedCreate(
      'KnowledgeRevision',
      json,
      ($checkedConvert) {
        $checkKeys(
          json,
          requiredKeys: const [
            'id',
            'entry_id',
            'layer',
            'scope_id',
            'key',
            'rev',
            'after',
            'summary',
            'actor',
            'created_at',
          ],
        );
        final val = KnowledgeRevision(
          id: $checkedConvert('id', (v) => v as String),
          entryId: $checkedConvert('entry_id', (v) => v as String),
          layer: $checkedConvert(
            'layer',
            (v) => $enumDecode(_$KnowledgeLayerEnumMap, v),
          ),
          scopeId: $checkedConvert('scope_id', (v) => v as String),
          key: $checkedConvert('key', (v) => v as String),
          rev: $checkedConvert('rev', (v) => (v as num).toInt()),
          before: $checkedConvert('before', (v) => v as String?),
          after: $checkedConvert('after', (v) => v as String),
          summary: $checkedConvert('summary', (v) => v as String),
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
        'entryId': 'entry_id',
        'scopeId': 'scope_id',
        'runId': 'run_id',
        'createdAt': 'created_at',
      },
    );

Map<String, dynamic> _$KnowledgeRevisionToJson(KnowledgeRevision instance) =>
    <String, dynamic>{
      'id': instance.id,
      'entry_id': instance.entryId,
      'layer': _$KnowledgeLayerEnumMap[instance.layer]!,
      'scope_id': instance.scopeId,
      'key': instance.key,
      'rev': instance.rev,
      'before': ?instance.before,
      'after': instance.after,
      'summary': instance.summary,
      'run_id': ?instance.runId,
      'actor': instance.actor,
      'created_at': instance.createdAt.toIso8601String(),
    };

const _$KnowledgeLayerEnumMap = {
  KnowledgeLayer.agentKnowledge: 'agent_knowledge',
  KnowledgeLayer.taskKnowledge: 'task_knowledge',
  KnowledgeLayer.globalKnowledge: 'global_knowledge',
};
