//
// AUTO-GENERATED FILE, DO NOT MODIFY!
//

// ignore_for_file: unused_element
import 'package:hugo_api/src/model/pipeline_outcome.dart';
import 'package:copy_with_extension/copy_with_extension.dart';
import 'package:json_annotation/json_annotation.dart';

part 'prompt_side_call_trace.g.dart';


@CopyWith()
@JsonSerializable(
  checked: true,
  createToJson: true,
  disallowUnrecognizedKeys: false,
  explicitToJson: true,
)
class PromptSideCallTrace {
  /// Returns a new [PromptSideCallTrace] instance.
  PromptSideCallTrace({

    required  this.slotId,

     this.modelRef,

    required  this.outcome,

     this.latencyMs,

     this.inputTokens,

     this.outputTokens,
  });

  @JsonKey(
    
    name: r'slot_id',
    required: true,
    includeIfNull: false,
  )


  final String slotId;



  @JsonKey(
    
    name: r'model_ref',
    required: false,
    includeIfNull: false,
  )


  final String? modelRef;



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



  @JsonKey(
    
    name: r'input_tokens',
    required: false,
    includeIfNull: false,
  )


  final int? inputTokens;



  @JsonKey(
    
    name: r'output_tokens',
    required: false,
    includeIfNull: false,
  )


  final int? outputTokens;





    @override
    bool operator ==(Object other) => identical(this, other) || other is PromptSideCallTrace &&
      other.slotId == slotId &&
      other.modelRef == modelRef &&
      other.outcome == outcome &&
      other.latencyMs == latencyMs &&
      other.inputTokens == inputTokens &&
      other.outputTokens == outputTokens;

    @override
    int get hashCode =>
        slotId.hashCode +
        modelRef.hashCode +
        outcome.hashCode +
        latencyMs.hashCode +
        inputTokens.hashCode +
        outputTokens.hashCode;

  factory PromptSideCallTrace.fromJson(Map<String, dynamic> json) => _$PromptSideCallTraceFromJson(json);

  Map<String, dynamic> toJson() => _$PromptSideCallTraceToJson(this);

  @override
  String toString() {
    return toJson().toString();
  }

}

