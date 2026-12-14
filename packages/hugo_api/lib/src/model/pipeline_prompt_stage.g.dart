// GENERATED CODE - DO NOT MODIFY BY HAND

part of 'pipeline_prompt_stage.dart';

// **************************************************************************
// CopyWithGenerator
// **************************************************************************

abstract class _$PipelinePromptStageCWProxy {
  PipelinePromptStage key(String key);

  PipelinePromptStage title(String title);

  PipelinePromptStage description(String description);

  PipelinePromptStage order(int order);

  PipelinePromptStage enabled(bool enabled);

  PipelinePromptStage modelRole(PipelinePromptStageModelRoleEnum modelRole);

  PipelinePromptStage systemPrompt(String systemPrompt);

  PipelinePromptStage maxTokens(int maxTokens);

  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `PipelinePromptStage(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// PipelinePromptStage(...).copyWith(id: 12, name: "My name")
  /// ````
  PipelinePromptStage call({
    String key,
    String title,
    String description,
    int order,
    bool enabled,
    PipelinePromptStageModelRoleEnum modelRole,
    String systemPrompt,
    int maxTokens,
  });
}

/// Proxy class for `copyWith` functionality. This is a callable class and can be used as follows: `instanceOfPipelinePromptStage.copyWith(...)`. Additionally contains functions for specific fields e.g. `instanceOfPipelinePromptStage.copyWith.fieldName(...)`
class _$PipelinePromptStageCWProxyImpl implements _$PipelinePromptStageCWProxy {
  const _$PipelinePromptStageCWProxyImpl(this._value);

  final PipelinePromptStage _value;

  @override
  PipelinePromptStage key(String key) => this(key: key);

  @override
  PipelinePromptStage title(String title) => this(title: title);

  @override
  PipelinePromptStage description(String description) =>
      this(description: description);

  @override
  PipelinePromptStage order(int order) => this(order: order);

  @override
  PipelinePromptStage enabled(bool enabled) => this(enabled: enabled);

  @override
  PipelinePromptStage modelRole(PipelinePromptStageModelRoleEnum modelRole) =>
      this(modelRole: modelRole);

  @override
  PipelinePromptStage systemPrompt(String systemPrompt) =>
      this(systemPrompt: systemPrompt);

  @override
  PipelinePromptStage maxTokens(int maxTokens) => this(maxTokens: maxTokens);

  @override
  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `PipelinePromptStage(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// PipelinePromptStage(...).copyWith(id: 12, name: "My name")
  /// ````
  PipelinePromptStage call({
    Object? key = const $CopyWithPlaceholder(),
    Object? title = const $CopyWithPlaceholder(),
    Object? description = const $CopyWithPlaceholder(),
    Object? order = const $CopyWithPlaceholder(),
    Object? enabled = const $CopyWithPlaceholder(),
    Object? modelRole = const $CopyWithPlaceholder(),
    Object? systemPrompt = const $CopyWithPlaceholder(),
    Object? maxTokens = const $CopyWithPlaceholder(),
  }) {
    return PipelinePromptStage(
      key: key == const $CopyWithPlaceholder()
          ? _value.key
          // ignore: cast_nullable_to_non_nullable
          : key as String,
      title: title == const $CopyWithPlaceholder()
          ? _value.title
          // ignore: cast_nullable_to_non_nullable
          : title as String,
      description: description == const $CopyWithPlaceholder()
          ? _value.description
          // ignore: cast_nullable_to_non_nullable
          : description as String,
      order: order == const $CopyWithPlaceholder()
          ? _value.order
          // ignore: cast_nullable_to_non_nullable
          : order as int,
      enabled: enabled == const $CopyWithPlaceholder()
          ? _value.enabled
          // ignore: cast_nullable_to_non_nullable
          : enabled as bool,
      modelRole: modelRole == const $CopyWithPlaceholder()
          ? _value.modelRole
          // ignore: cast_nullable_to_non_nullable
          : modelRole as PipelinePromptStageModelRoleEnum,
      systemPrompt: systemPrompt == const $CopyWithPlaceholder()
          ? _value.systemPrompt
          // ignore: cast_nullable_to_non_nullable
          : systemPrompt as String,
      maxTokens: maxTokens == const $CopyWithPlaceholder()
          ? _value.maxTokens
          // ignore: cast_nullable_to_non_nullable
          : maxTokens as int,
    );
  }
}

extension $PipelinePromptStageCopyWith on PipelinePromptStage {
  /// Returns a callable class that can be used as follows: `instanceOfPipelinePromptStage.copyWith(...)` or like so:`instanceOfPipelinePromptStage.copyWith.fieldName(...)`.
  // ignore: library_private_types_in_public_api
  _$PipelinePromptStageCWProxy get copyWith =>
      _$PipelinePromptStageCWProxyImpl(this);
}

// **************************************************************************
// JsonSerializableGenerator
// **************************************************************************

PipelinePromptStage _$PipelinePromptStageFromJson(Map<String, dynamic> json) =>
    $checkedCreate(
      'PipelinePromptStage',
      json,
      ($checkedConvert) {
        $checkKeys(
          json,
          requiredKeys: const [
            'key',
            'title',
            'description',
            'order',
            'enabled',
            'model_role',
            'system_prompt',
            'max_tokens',
          ],
        );
        final val = PipelinePromptStage(
          key: $checkedConvert('key', (v) => v as String),
          title: $checkedConvert('title', (v) => v as String),
          description: $checkedConvert('description', (v) => v as String),
          order: $checkedConvert('order', (v) => (v as num).toInt()),
          enabled: $checkedConvert('enabled', (v) => v as bool),
          modelRole: $checkedConvert(
            'model_role',
            (v) => $enumDecode(_$PipelinePromptStageModelRoleEnumEnumMap, v),
          ),
          systemPrompt: $checkedConvert('system_prompt', (v) => v as String),
          maxTokens: $checkedConvert('max_tokens', (v) => (v as num).toInt()),
        );
        return val;
      },
      fieldKeyMap: const {
        'modelRole': 'model_role',
        'systemPrompt': 'system_prompt',
        'maxTokens': 'max_tokens',
      },
    );

Map<String, dynamic> _$PipelinePromptStageToJson(
  PipelinePromptStage instance,
) => <String, dynamic>{
  'key': instance.key,
  'title': instance.title,
  'description': instance.description,
  'order': instance.order,
  'enabled': instance.enabled,
  'model_role': _$PipelinePromptStageModelRoleEnumEnumMap[instance.modelRole]!,
  'system_prompt': instance.systemPrompt,
  'max_tokens': instance.maxTokens,
};

const _$PipelinePromptStageModelRoleEnumEnumMap = {
  PipelinePromptStageModelRoleEnum.fast: 'fast',
  PipelinePromptStageModelRoleEnum.balanced: 'balanced',
  PipelinePromptStageModelRoleEnum.frontier: 'frontier',
  PipelinePromptStageModelRoleEnum.reasoning: 'reasoning',
};
