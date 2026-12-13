//
// AUTO-GENERATED FILE, DO NOT MODIFY!
//

// ignore_for_file: unused_element
import 'package:hugo_api/src/model/pipeline_outcome.dart';
import 'package:hugo_api/src/model/prompt_stage.dart';
import 'package:copy_with_extension/copy_with_extension.dart';
import 'package:json_annotation/json_annotation.dart';

part 'pipeline_stage_trace.g.dart';


@CopyWith()
@JsonSerializable(
  checked: true,
  createToJson: true,
  disallowUnrecognizedKeys: false,
  explicitToJson: true,
)
class PipelineStageTrace {
  /// Returns a new [PipelineStageTrace] instance.
  PipelineStageTrace({

    required  this.stage,

    required  this.outcome,

     this.latencyMs,
  });

  @JsonKey(
    
    name: r'stage',
    required: true,
    includeIfNull: false,
  )


  final PromptStage stage;



  @JsonKey(
    
    name: r'outcome',
    required: true,
    includeIfNull: false,
  )


  final PipelineOutcome outcome;



  @JsonKey(
    
    name: r'latency_ms',
    required: false,
    includeIfNull: false,
  )


  final int? latencyMs;





    @override
    bool operator ==(Object other) => identical(this, other) || other is PipelineStageTrace &&
      other.stage == stage &&
      other.outcome == outcome &&
      other.latencyMs == latencyMs;

    @override
    int get hashCode =>
        stage.hashCode +
        outcome.hashCode +
        latencyMs.hashCode;

  factory PipelineStageTrace.fromJson(Map<String, dynamic> json) => _$PipelineStageTraceFromJson(json);

  Map<String, dynamic> toJson() => _$PipelineStageTraceToJson(this);

  @override
  String toString() {
    return toJson().toString();
  }

}

