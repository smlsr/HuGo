//
// AUTO-GENERATED FILE, DO NOT MODIFY!
//

// ignore_for_file: unused_element
import 'package:copy_with_extension/copy_with_extension.dart';
import 'package:json_annotation/json_annotation.dart';

part 'pipeline_prompt_stage.g.dart';


@CopyWith()
@JsonSerializable(
  checked: true,
  createToJson: true,
  disallowUnrecognizedKeys: false,
  explicitToJson: true,
)
class PipelinePromptStage {
  /// Returns a new [PipelinePromptStage] instance.
  PipelinePromptStage({

    required  this.key,

    required  this.title,

    required  this.description,

    required  this.order,

    required  this.enabled,

    required  this.modelRole,

    required  this.systemPrompt,

    required  this.maxTokens,
  });

      /// Stable lowercase stage identifier (e.g. `pre_ai_safety`, `context_assembly`, `core_execution`, `tool_policy`, `compaction`, `reflection`).
  @JsonKey(
    
    name: r'key',
    required: true,
    includeIfNull: false,
  )


  final String key;



  @JsonKey(
    
    name: r'title',
    required: true,
    includeIfNull: false,
  )


  final String title;



  @JsonKey(
    
    name: r'description',
    required: true,
    includeIfNull: false,
  )


  final String description;



          // minimum: 1
  @JsonKey(
    
    name: r'order',
    required: true,
    includeIfNull: false,
  )


  final int order;



  @JsonKey(
    
    name: r'enabled',
    required: true,
    includeIfNull: false,
  )


  final bool enabled;



  @JsonKey(
    
    name: r'model_role',
    required: true,
    includeIfNull: false,
  )


  final PipelinePromptStageModelRoleEnum modelRole;



  @JsonKey(
    
    name: r'system_prompt',
    required: true,
    includeIfNull: false,
  )


  final String systemPrompt;



          // minimum: 128
          // maximum: 200000
  @JsonKey(
    
    name: r'max_tokens',
    required: true,
    includeIfNull: false,
  )


  final int maxTokens;





    @override
    bool operator ==(Object other) => identical(this, other) || other is PipelinePromptStage &&
      other.key == key &&
      other.title == title &&
      other.description == description &&
      other.order == order &&
      other.enabled == enabled &&
      other.modelRole == modelRole &&
      other.systemPrompt == systemPrompt &&
      other.maxTokens == maxTokens;

    @override
    int get hashCode =>
        key.hashCode +
        title.hashCode +
        description.hashCode +
        order.hashCode +
        enabled.hashCode +
        modelRole.hashCode +
        systemPrompt.hashCode +
        maxTokens.hashCode;

  factory PipelinePromptStage.fromJson(Map<String, dynamic> json) => _$PipelinePromptStageFromJson(json);

  Map<String, dynamic> toJson() => _$PipelinePromptStageToJson(this);

  @override
  String toString() {
    return toJson().toString();
  }

}

enum PipelinePromptStageModelRoleEnum {
@JsonValue(r'fast')
fast(r'fast'),
@JsonValue(r'balanced')
balanced(r'balanced'),
@JsonValue(r'frontier')
frontier(r'frontier'),
@JsonValue(r'reasoning')
reasoning(r'reasoning');

const PipelinePromptStageModelRoleEnum(this.value);

final String value;

@override
String toString() => value;
}


