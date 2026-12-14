// GENERATED CODE - DO NOT MODIFY BY HAND

part of 'pipeline_config.dart';

// **************************************************************************
// CopyWithGenerator
// **************************************************************************

abstract class _$PipelineConfigCWProxy {
  PipelineConfig preAiSafetyEnabled(bool preAiSafetyEnabled);

  PipelineConfig contextAssemblyMaxTokens(int contextAssemblyMaxTokens);

  PipelineConfig toolPolicyStrict(bool toolPolicyStrict);

  PipelineConfig compactionTriggerTokens(int compactionTriggerTokens);

  PipelineConfig reflectionEnabled(bool reflectionEnabled);

  PipelineConfig syncIntervalSeconds(int syncIntervalSeconds);

  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `PipelineConfig(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// PipelineConfig(...).copyWith(id: 12, name: "My name")
  /// ````
  PipelineConfig call({
    bool preAiSafetyEnabled,
    int contextAssemblyMaxTokens,
    bool toolPolicyStrict,
    int compactionTriggerTokens,
    bool reflectionEnabled,
    int syncIntervalSeconds,
  });
}

/// Proxy class for `copyWith` functionality. This is a callable class and can be used as follows: `instanceOfPipelineConfig.copyWith(...)`. Additionally contains functions for specific fields e.g. `instanceOfPipelineConfig.copyWith.fieldName(...)`
class _$PipelineConfigCWProxyImpl implements _$PipelineConfigCWProxy {
  const _$PipelineConfigCWProxyImpl(this._value);

  final PipelineConfig _value;

  @override
  PipelineConfig preAiSafetyEnabled(bool preAiSafetyEnabled) =>
      this(preAiSafetyEnabled: preAiSafetyEnabled);

  @override
  PipelineConfig contextAssemblyMaxTokens(int contextAssemblyMaxTokens) =>
      this(contextAssemblyMaxTokens: contextAssemblyMaxTokens);

  @override
  PipelineConfig toolPolicyStrict(bool toolPolicyStrict) =>
      this(toolPolicyStrict: toolPolicyStrict);

  @override
  PipelineConfig compactionTriggerTokens(int compactionTriggerTokens) =>
      this(compactionTriggerTokens: compactionTriggerTokens);

  @override
  PipelineConfig reflectionEnabled(bool reflectionEnabled) =>
      this(reflectionEnabled: reflectionEnabled);

  @override
  PipelineConfig syncIntervalSeconds(int syncIntervalSeconds) =>
      this(syncIntervalSeconds: syncIntervalSeconds);

  @override
  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `PipelineConfig(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// PipelineConfig(...).copyWith(id: 12, name: "My name")
  /// ````
  PipelineConfig call({
    Object? preAiSafetyEnabled = const $CopyWithPlaceholder(),
    Object? contextAssemblyMaxTokens = const $CopyWithPlaceholder(),
    Object? toolPolicyStrict = const $CopyWithPlaceholder(),
    Object? compactionTriggerTokens = const $CopyWithPlaceholder(),
    Object? reflectionEnabled = const $CopyWithPlaceholder(),
    Object? syncIntervalSeconds = const $CopyWithPlaceholder(),
  }) {
    return PipelineConfig(
      preAiSafetyEnabled: preAiSafetyEnabled == const $CopyWithPlaceholder()
          ? _value.preAiSafetyEnabled
          // ignore: cast_nullable_to_non_nullable
          : preAiSafetyEnabled as bool,
      contextAssemblyMaxTokens:
          contextAssemblyMaxTokens == const $CopyWithPlaceholder()
          ? _value.contextAssemblyMaxTokens
          // ignore: cast_nullable_to_non_nullable
          : contextAssemblyMaxTokens as int,
      toolPolicyStrict: toolPolicyStrict == const $CopyWithPlaceholder()
          ? _value.toolPolicyStrict
          // ignore: cast_nullable_to_non_nullable
          : toolPolicyStrict as bool,
      compactionTriggerTokens:
          compactionTriggerTokens == const $CopyWithPlaceholder()
          ? _value.compactionTriggerTokens
          // ignore: cast_nullable_to_non_nullable
          : compactionTriggerTokens as int,
      reflectionEnabled: reflectionEnabled == const $CopyWithPlaceholder()
          ? _value.reflectionEnabled
          // ignore: cast_nullable_to_non_nullable
          : reflectionEnabled as bool,
      syncIntervalSeconds: syncIntervalSeconds == const $CopyWithPlaceholder()
          ? _value.syncIntervalSeconds
          // ignore: cast_nullable_to_non_nullable
          : syncIntervalSeconds as int,
    );
  }
}

extension $PipelineConfigCopyWith on PipelineConfig {
  /// Returns a callable class that can be used as follows: `instanceOfPipelineConfig.copyWith(...)` or like so:`instanceOfPipelineConfig.copyWith.fieldName(...)`.
  // ignore: library_private_types_in_public_api
  _$PipelineConfigCWProxy get copyWith => _$PipelineConfigCWProxyImpl(this);
}

// **************************************************************************
// JsonSerializableGenerator
// **************************************************************************

PipelineConfig _$PipelineConfigFromJson(Map<String, dynamic> json) =>
    $checkedCreate(
      'PipelineConfig',
      json,
      ($checkedConvert) {
        $checkKeys(
          json,
          requiredKeys: const [
            'pre_ai_safety_enabled',
            'context_assembly_max_tokens',
            'tool_policy_strict',
            'compaction_trigger_tokens',
            'reflection_enabled',
            'sync_interval_seconds',
          ],
        );
        final val = PipelineConfig(
          preAiSafetyEnabled: $checkedConvert(
            'pre_ai_safety_enabled',
            (v) => v as bool,
          ),
          contextAssemblyMaxTokens: $checkedConvert(
            'context_assembly_max_tokens',
            (v) => (v as num).toInt(),
          ),
          toolPolicyStrict: $checkedConvert(
            'tool_policy_strict',
            (v) => v as bool,
          ),
          compactionTriggerTokens: $checkedConvert(
            'compaction_trigger_tokens',
            (v) => (v as num).toInt(),
          ),
          reflectionEnabled: $checkedConvert(
            'reflection_enabled',
            (v) => v as bool,
          ),
          syncIntervalSeconds: $checkedConvert(
            'sync_interval_seconds',
            (v) => (v as num).toInt(),
          ),
        );
        return val;
      },
      fieldKeyMap: const {
        'preAiSafetyEnabled': 'pre_ai_safety_enabled',
        'contextAssemblyMaxTokens': 'context_assembly_max_tokens',
        'toolPolicyStrict': 'tool_policy_strict',
        'compactionTriggerTokens': 'compaction_trigger_tokens',
        'reflectionEnabled': 'reflection_enabled',
        'syncIntervalSeconds': 'sync_interval_seconds',
      },
    );

Map<String, dynamic> _$PipelineConfigToJson(PipelineConfig instance) =>
    <String, dynamic>{
      'pre_ai_safety_enabled': instance.preAiSafetyEnabled,
      'context_assembly_max_tokens': instance.contextAssemblyMaxTokens,
      'tool_policy_strict': instance.toolPolicyStrict,
      'compaction_trigger_tokens': instance.compactionTriggerTokens,
      'reflection_enabled': instance.reflectionEnabled,
      'sync_interval_seconds': instance.syncIntervalSeconds,
    };
