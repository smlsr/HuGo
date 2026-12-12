// GENERATED CODE - DO NOT MODIFY BY HAND

part of 'promote_knowledge_entry_request.dart';

// **************************************************************************
// CopyWithGenerator
// **************************************************************************

abstract class _$PromoteKnowledgeEntryRequestCWProxy {
  PromoteKnowledgeEntryRequest targetLayer(KnowledgeLayer? targetLayer);

  PromoteKnowledgeEntryRequest targetScopeId(String? targetScopeId);

  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `PromoteKnowledgeEntryRequest(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// PromoteKnowledgeEntryRequest(...).copyWith(id: 12, name: "My name")
  /// ````
  PromoteKnowledgeEntryRequest call({
    KnowledgeLayer? targetLayer,
    String? targetScopeId,
  });
}

/// Proxy class for `copyWith` functionality. This is a callable class and can be used as follows: `instanceOfPromoteKnowledgeEntryRequest.copyWith(...)`. Additionally contains functions for specific fields e.g. `instanceOfPromoteKnowledgeEntryRequest.copyWith.fieldName(...)`
class _$PromoteKnowledgeEntryRequestCWProxyImpl
    implements _$PromoteKnowledgeEntryRequestCWProxy {
  const _$PromoteKnowledgeEntryRequestCWProxyImpl(this._value);

  final PromoteKnowledgeEntryRequest _value;

  @override
  PromoteKnowledgeEntryRequest targetLayer(KnowledgeLayer? targetLayer) =>
      this(targetLayer: targetLayer);

  @override
  PromoteKnowledgeEntryRequest targetScopeId(String? targetScopeId) =>
      this(targetScopeId: targetScopeId);

  @override
  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `PromoteKnowledgeEntryRequest(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// PromoteKnowledgeEntryRequest(...).copyWith(id: 12, name: "My name")
  /// ````
  PromoteKnowledgeEntryRequest call({
    Object? targetLayer = const $CopyWithPlaceholder(),
    Object? targetScopeId = const $CopyWithPlaceholder(),
  }) {
    return PromoteKnowledgeEntryRequest(
      targetLayer: targetLayer == const $CopyWithPlaceholder()
          ? _value.targetLayer
          // ignore: cast_nullable_to_non_nullable
          : targetLayer as KnowledgeLayer?,
      targetScopeId: targetScopeId == const $CopyWithPlaceholder()
          ? _value.targetScopeId
          // ignore: cast_nullable_to_non_nullable
          : targetScopeId as String?,
    );
  }
}

extension $PromoteKnowledgeEntryRequestCopyWith
    on PromoteKnowledgeEntryRequest {
  /// Returns a callable class that can be used as follows: `instanceOfPromoteKnowledgeEntryRequest.copyWith(...)` or like so:`instanceOfPromoteKnowledgeEntryRequest.copyWith.fieldName(...)`.
  // ignore: library_private_types_in_public_api
  _$PromoteKnowledgeEntryRequestCWProxy get copyWith =>
      _$PromoteKnowledgeEntryRequestCWProxyImpl(this);
}

// **************************************************************************
// JsonSerializableGenerator
// **************************************************************************

PromoteKnowledgeEntryRequest _$PromoteKnowledgeEntryRequestFromJson(
  Map<String, dynamic> json,
) => $checkedCreate(
  'PromoteKnowledgeEntryRequest',
  json,
  ($checkedConvert) {
    final val = PromoteKnowledgeEntryRequest(
      targetLayer: $checkedConvert(
        'target_layer',
        (v) => $enumDecodeNullable(_$KnowledgeLayerEnumMap, v),
      ),
      targetScopeId: $checkedConvert('target_scope_id', (v) => v as String?),
    );
    return val;
  },
  fieldKeyMap: const {
    'targetLayer': 'target_layer',
    'targetScopeId': 'target_scope_id',
  },
);

Map<String, dynamic> _$PromoteKnowledgeEntryRequestToJson(
  PromoteKnowledgeEntryRequest instance,
) => <String, dynamic>{
  'target_layer': ?_$KnowledgeLayerEnumMap[instance.targetLayer],
  'target_scope_id': ?instance.targetScopeId,
};

const _$KnowledgeLayerEnumMap = {
  KnowledgeLayer.agentKnowledge: 'agent_knowledge',
  KnowledgeLayer.taskKnowledge: 'task_knowledge',
  KnowledgeLayer.globalKnowledge: 'global_knowledge',
};
