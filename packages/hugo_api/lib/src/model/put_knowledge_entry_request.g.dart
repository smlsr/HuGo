// GENERATED CODE - DO NOT MODIFY BY HAND

part of 'put_knowledge_entry_request.dart';

// **************************************************************************
// CopyWithGenerator
// **************************************************************************

abstract class _$PutKnowledgeEntryRequestCWProxy {
  PutKnowledgeEntryRequest entryId(String? entryId);

  PutKnowledgeEntryRequest layer(KnowledgeLayer layer);

  PutKnowledgeEntryRequest scopeId(String? scopeId);

  PutKnowledgeEntryRequest key(String key);

  PutKnowledgeEntryRequest title(String? title);

  PutKnowledgeEntryRequest content(String content);

  PutKnowledgeEntryRequest summary(String? summary);

  PutKnowledgeEntryRequest baseRev(int baseRev);

  PutKnowledgeEntryRequest status(KnowledgeStatus? status);

  PutKnowledgeEntryRequest runId(String? runId);

  PutKnowledgeEntryRequest botId(String? botId);

  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `PutKnowledgeEntryRequest(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// PutKnowledgeEntryRequest(...).copyWith(id: 12, name: "My name")
  /// ````
  PutKnowledgeEntryRequest call({
    String? entryId,
    KnowledgeLayer layer,
    String? scopeId,
    String key,
    String? title,
    String content,
    String? summary,
    int baseRev,
    KnowledgeStatus? status,
    String? runId,
    String? botId,
  });
}

/// Proxy class for `copyWith` functionality. This is a callable class and can be used as follows: `instanceOfPutKnowledgeEntryRequest.copyWith(...)`. Additionally contains functions for specific fields e.g. `instanceOfPutKnowledgeEntryRequest.copyWith.fieldName(...)`
class _$PutKnowledgeEntryRequestCWProxyImpl
    implements _$PutKnowledgeEntryRequestCWProxy {
  const _$PutKnowledgeEntryRequestCWProxyImpl(this._value);

  final PutKnowledgeEntryRequest _value;

  @override
  PutKnowledgeEntryRequest entryId(String? entryId) => this(entryId: entryId);

  @override
  PutKnowledgeEntryRequest layer(KnowledgeLayer layer) => this(layer: layer);

  @override
  PutKnowledgeEntryRequest scopeId(String? scopeId) => this(scopeId: scopeId);

  @override
  PutKnowledgeEntryRequest key(String key) => this(key: key);

  @override
  PutKnowledgeEntryRequest title(String? title) => this(title: title);

  @override
  PutKnowledgeEntryRequest content(String content) => this(content: content);

  @override
  PutKnowledgeEntryRequest summary(String? summary) => this(summary: summary);

  @override
  PutKnowledgeEntryRequest baseRev(int baseRev) => this(baseRev: baseRev);

  @override
  PutKnowledgeEntryRequest status(KnowledgeStatus? status) =>
      this(status: status);

  @override
  PutKnowledgeEntryRequest runId(String? runId) => this(runId: runId);

  @override
  PutKnowledgeEntryRequest botId(String? botId) => this(botId: botId);

  @override
  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `PutKnowledgeEntryRequest(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// PutKnowledgeEntryRequest(...).copyWith(id: 12, name: "My name")
  /// ````
  PutKnowledgeEntryRequest call({
    Object? entryId = const $CopyWithPlaceholder(),
    Object? layer = const $CopyWithPlaceholder(),
    Object? scopeId = const $CopyWithPlaceholder(),
    Object? key = const $CopyWithPlaceholder(),
    Object? title = const $CopyWithPlaceholder(),
    Object? content = const $CopyWithPlaceholder(),
    Object? summary = const $CopyWithPlaceholder(),
    Object? baseRev = const $CopyWithPlaceholder(),
    Object? status = const $CopyWithPlaceholder(),
    Object? runId = const $CopyWithPlaceholder(),
    Object? botId = const $CopyWithPlaceholder(),
  }) {
    return PutKnowledgeEntryRequest(
      entryId: entryId == const $CopyWithPlaceholder()
          ? _value.entryId
          // ignore: cast_nullable_to_non_nullable
          : entryId as String?,
      layer: layer == const $CopyWithPlaceholder()
          ? _value.layer
          // ignore: cast_nullable_to_non_nullable
          : layer as KnowledgeLayer,
      scopeId: scopeId == const $CopyWithPlaceholder()
          ? _value.scopeId
          // ignore: cast_nullable_to_non_nullable
          : scopeId as String?,
      key: key == const $CopyWithPlaceholder()
          ? _value.key
          // ignore: cast_nullable_to_non_nullable
          : key as String,
      title: title == const $CopyWithPlaceholder()
          ? _value.title
          // ignore: cast_nullable_to_non_nullable
          : title as String?,
      content: content == const $CopyWithPlaceholder()
          ? _value.content
          // ignore: cast_nullable_to_non_nullable
          : content as String,
      summary: summary == const $CopyWithPlaceholder()
          ? _value.summary
          // ignore: cast_nullable_to_non_nullable
          : summary as String?,
      baseRev: baseRev == const $CopyWithPlaceholder()
          ? _value.baseRev
          // ignore: cast_nullable_to_non_nullable
          : baseRev as int,
      status: status == const $CopyWithPlaceholder()
          ? _value.status
          // ignore: cast_nullable_to_non_nullable
          : status as KnowledgeStatus?,
      runId: runId == const $CopyWithPlaceholder()
          ? _value.runId
          // ignore: cast_nullable_to_non_nullable
          : runId as String?,
      botId: botId == const $CopyWithPlaceholder()
          ? _value.botId
          // ignore: cast_nullable_to_non_nullable
          : botId as String?,
    );
  }
}

extension $PutKnowledgeEntryRequestCopyWith on PutKnowledgeEntryRequest {
  /// Returns a callable class that can be used as follows: `instanceOfPutKnowledgeEntryRequest.copyWith(...)` or like so:`instanceOfPutKnowledgeEntryRequest.copyWith.fieldName(...)`.
  // ignore: library_private_types_in_public_api
  _$PutKnowledgeEntryRequestCWProxy get copyWith =>
      _$PutKnowledgeEntryRequestCWProxyImpl(this);
}

// **************************************************************************
// JsonSerializableGenerator
// **************************************************************************

PutKnowledgeEntryRequest _$PutKnowledgeEntryRequestFromJson(
  Map<String, dynamic> json,
) => $checkedCreate(
  'PutKnowledgeEntryRequest',
  json,
  ($checkedConvert) {
    $checkKeys(
      json,
      requiredKeys: const ['layer', 'key', 'content', 'base_rev'],
    );
    final val = PutKnowledgeEntryRequest(
      entryId: $checkedConvert('entry_id', (v) => v as String?),
      layer: $checkedConvert(
        'layer',
        (v) => $enumDecode(_$KnowledgeLayerEnumMap, v),
      ),
      scopeId: $checkedConvert('scope_id', (v) => v as String?),
      key: $checkedConvert('key', (v) => v as String),
      title: $checkedConvert('title', (v) => v as String?),
      content: $checkedConvert('content', (v) => v as String),
      summary: $checkedConvert('summary', (v) => v as String?),
      baseRev: $checkedConvert('base_rev', (v) => (v as num).toInt()),
      status: $checkedConvert(
        'status',
        (v) => $enumDecodeNullable(_$KnowledgeStatusEnumMap, v),
      ),
      runId: $checkedConvert('run_id', (v) => v as String?),
      botId: $checkedConvert('bot_id', (v) => v as String?),
    );
    return val;
  },
  fieldKeyMap: const {
    'entryId': 'entry_id',
    'scopeId': 'scope_id',
    'baseRev': 'base_rev',
    'runId': 'run_id',
    'botId': 'bot_id',
  },
);

Map<String, dynamic> _$PutKnowledgeEntryRequestToJson(
  PutKnowledgeEntryRequest instance,
) => <String, dynamic>{
  'entry_id': ?instance.entryId,
  'layer': _$KnowledgeLayerEnumMap[instance.layer]!,
  'scope_id': ?instance.scopeId,
  'key': instance.key,
  'title': ?instance.title,
  'content': instance.content,
  'summary': ?instance.summary,
  'base_rev': instance.baseRev,
  'status': ?_$KnowledgeStatusEnumMap[instance.status],
  'run_id': ?instance.runId,
  'bot_id': ?instance.botId,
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
