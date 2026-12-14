//
// AUTO-GENERATED FILE, DO NOT MODIFY!
//

// ignore_for_file: unused_element
import 'package:copy_with_extension/copy_with_extension.dart';
import 'package:json_annotation/json_annotation.dart';

part 'pipeline_config.g.dart';


@CopyWith()
@JsonSerializable(
  checked: true,
  createToJson: true,
  disallowUnrecognizedKeys: false,
  explicitToJson: true,
)
class PipelineConfig {
  /// Returns a new [PipelineConfig] instance.
  PipelineConfig({

    required  this.preAiSafetyEnabled,

    required  this.contextAssemblyMaxTokens,

    required  this.toolPolicyStrict,

    required  this.compactionTriggerTokens,

    required  this.reflectionEnabled,

    required  this.syncIntervalSeconds,
  });

  @JsonKey(
    
    name: r'pre_ai_safety_enabled',
    required: true,
    includeIfNull: false,
  )


  final bool preAiSafetyEnabled;



          // minimum: 1024
          // maximum: 500000
  @JsonKey(
    
    name: r'context_assembly_max_tokens',
    required: true,
    includeIfNull: false,
  )


  final int contextAssemblyMaxTokens;



  @JsonKey(
    
    name: r'tool_policy_strict',
    required: true,
    includeIfNull: false,
  )


  final bool toolPolicyStrict;



          // minimum: 1024
          // maximum: 500000
  @JsonKey(
    
    name: r'compaction_trigger_tokens',
    required: true,
    includeIfNull: false,
  )


  final int compactionTriggerTokens;



  @JsonKey(
    
    name: r'reflection_enabled',
    required: true,
    includeIfNull: false,
  )


  final bool reflectionEnabled;



          // minimum: 15
          // maximum: 3600
  @JsonKey(
    
    name: r'sync_interval_seconds',
    required: true,
    includeIfNull: false,
  )


  final int syncIntervalSeconds;





    @override
    bool operator ==(Object other) => identical(this, other) || other is PipelineConfig &&
      other.preAiSafetyEnabled == preAiSafetyEnabled &&
      other.contextAssemblyMaxTokens == contextAssemblyMaxTokens &&
      other.toolPolicyStrict == toolPolicyStrict &&
      other.compactionTriggerTokens == compactionTriggerTokens &&
      other.reflectionEnabled == reflectionEnabled &&
      other.syncIntervalSeconds == syncIntervalSeconds;

    @override
    int get hashCode =>
        preAiSafetyEnabled.hashCode +
        contextAssemblyMaxTokens.hashCode +
        toolPolicyStrict.hashCode +
        compactionTriggerTokens.hashCode +
        reflectionEnabled.hashCode +
        syncIntervalSeconds.hashCode;

  factory PipelineConfig.fromJson(Map<String, dynamic> json) => _$PipelineConfigFromJson(json);

  Map<String, dynamic> toJson() => _$PipelineConfigToJson(this);

  @override
  String toString() {
    return toJson().toString();
  }

}

