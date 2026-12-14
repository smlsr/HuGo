// GENERATED CODE - DO NOT MODIFY BY HAND

part of 'publish_pipeline_prompt_request.dart';

// **************************************************************************
// CopyWithGenerator
// **************************************************************************

abstract class _$PublishPipelinePromptRequestCWProxy {
  PublishPipelinePromptRequest pipelineConfig(PipelineConfig pipelineConfig);

  PublishPipelinePromptRequest stages(List<PipelinePromptStage> stages);

  PublishPipelinePromptRequest releaseNotes(String releaseNotes);

  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `PublishPipelinePromptRequest(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// PublishPipelinePromptRequest(...).copyWith(id: 12, name: "My name")
  /// ````
  PublishPipelinePromptRequest call({
    PipelineConfig pipelineConfig,
    List<PipelinePromptStage> stages,
    String releaseNotes,
  });
}

/// Proxy class for `copyWith` functionality. This is a callable class and can be used as follows: `instanceOfPublishPipelinePromptRequest.copyWith(...)`. Additionally contains functions for specific fields e.g. `instanceOfPublishPipelinePromptRequest.copyWith.fieldName(...)`
class _$PublishPipelinePromptRequestCWProxyImpl
    implements _$PublishPipelinePromptRequestCWProxy {
  const _$PublishPipelinePromptRequestCWProxyImpl(this._value);

  final PublishPipelinePromptRequest _value;

  @override
  PublishPipelinePromptRequest pipelineConfig(PipelineConfig pipelineConfig) =>
      this(pipelineConfig: pipelineConfig);

  @override
  PublishPipelinePromptRequest stages(List<PipelinePromptStage> stages) =>
      this(stages: stages);

  @override
  PublishPipelinePromptRequest releaseNotes(String releaseNotes) =>
      this(releaseNotes: releaseNotes);

  @override
  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `PublishPipelinePromptRequest(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// PublishPipelinePromptRequest(...).copyWith(id: 12, name: "My name")
  /// ````
  PublishPipelinePromptRequest call({
    Object? pipelineConfig = const $CopyWithPlaceholder(),
    Object? stages = const $CopyWithPlaceholder(),
    Object? releaseNotes = const $CopyWithPlaceholder(),
  }) {
    return PublishPipelinePromptRequest(
      pipelineConfig: pipelineConfig == const $CopyWithPlaceholder()
          ? _value.pipelineConfig
          // ignore: cast_nullable_to_non_nullable
          : pipelineConfig as PipelineConfig,
      stages: stages == const $CopyWithPlaceholder()
          ? _value.stages
          // ignore: cast_nullable_to_non_nullable
          : stages as List<PipelinePromptStage>,
      releaseNotes: releaseNotes == const $CopyWithPlaceholder()
          ? _value.releaseNotes
          // ignore: cast_nullable_to_non_nullable
          : releaseNotes as String,
    );
  }
}

extension $PublishPipelinePromptRequestCopyWith
    on PublishPipelinePromptRequest {
  /// Returns a callable class that can be used as follows: `instanceOfPublishPipelinePromptRequest.copyWith(...)` or like so:`instanceOfPublishPipelinePromptRequest.copyWith.fieldName(...)`.
  // ignore: library_private_types_in_public_api
  _$PublishPipelinePromptRequestCWProxy get copyWith =>
      _$PublishPipelinePromptRequestCWProxyImpl(this);
}

// **************************************************************************
// JsonSerializableGenerator
// **************************************************************************

PublishPipelinePromptRequest _$PublishPipelinePromptRequestFromJson(
  Map<String, dynamic> json,
) => $checkedCreate(
  'PublishPipelinePromptRequest',
  json,
  ($checkedConvert) {
    $checkKeys(
      json,
      requiredKeys: const ['pipeline_config', 'stages', 'release_notes'],
    );
    final val = PublishPipelinePromptRequest(
      pipelineConfig: $checkedConvert(
        'pipeline_config',
        (v) => PipelineConfig.fromJson(v as Map<String, dynamic>),
      ),
      stages: $checkedConvert(
        'stages',
        (v) => (v as List<dynamic>)
            .map((e) => PipelinePromptStage.fromJson(e as Map<String, dynamic>))
            .toList(),
      ),
      releaseNotes: $checkedConvert('release_notes', (v) => v as String),
    );
    return val;
  },
  fieldKeyMap: const {
    'pipelineConfig': 'pipeline_config',
    'releaseNotes': 'release_notes',
  },
);

Map<String, dynamic> _$PublishPipelinePromptRequestToJson(
  PublishPipelinePromptRequest instance,
) => <String, dynamic>{
  'pipeline_config': instance.pipelineConfig.toJson(),
  'stages': instance.stages.map((e) => e.toJson()).toList(),
  'release_notes': instance.releaseNotes,
};
