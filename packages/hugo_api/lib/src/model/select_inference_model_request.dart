//
// AUTO-GENERATED FILE, DO NOT MODIFY!
//

// ignore_for_file: unused_element
import 'package:hugo_api/src/model/model_selection.dart';
import 'package:hugo_api/src/model/prompt_hints.dart';
import 'package:hugo_api/src/model/selection_candidate.dart';
import 'package:copy_with_extension/copy_with_extension.dart';
import 'package:json_annotation/json_annotation.dart';

part 'select_inference_model_request.g.dart';


@CopyWith()
@JsonSerializable(
  checked: true,
  createToJson: true,
  disallowUnrecognizedKeys: false,
  explicitToJson: true,
)
class SelectInferenceModelRequest {
  /// Returns a new [SelectInferenceModelRequest] instance.
  SelectInferenceModelRequest({

     this.botId,

     this.conversationId,

     this.selection,

     this.promptPayload,

     this.taskExcerpt,

     this.hints,

     this.localCandidates,

     this.stagePrompt,

     this.stageTtlSeconds,
  });

  @JsonKey(
    
    name: r'bot_id',
    required: false,
    includeIfNull: false,
  )


  final String? botId;



  @JsonKey(
    
    name: r'conversation_id',
    required: false,
    includeIfNull: false,
  )


  final String? conversationId;



  @JsonKey(
    
    name: r'selection',
    required: false,
    includeIfNull: false,
  )


  final ModelSelection? selection;



      /// Optional full prompt payload staged encrypted in short-lived Redis so Step 2A avoids re-uploading it.
  @JsonKey(
    
    name: r'prompt_payload',
    required: false,
    includeIfNull: false,
  )


  final Map<String, Object?>? promptPayload;



  @JsonKey(
    
    name: r'task_excerpt',
    required: false,
    includeIfNull: false,
  )


  final String? taskExcerpt;



  @JsonKey(
    
    name: r'hints',
    required: false,
    includeIfNull: false,
  )


  final PromptHints? hints;



  @JsonKey(
    
    name: r'local_candidates',
    required: false,
    includeIfNull: false,
  )


  final List<SelectionCandidate>? localCandidates;



  @JsonKey(
    
    name: r'stage_prompt',
    required: false,
    includeIfNull: false,
  )


  final bool? stagePrompt;



          // minimum: 10
          // maximum: 300
  @JsonKey(
    
    name: r'stage_ttl_seconds',
    required: false,
    includeIfNull: false,
  )


  final int? stageTtlSeconds;





    @override
    bool operator ==(Object other) => identical(this, other) || other is SelectInferenceModelRequest &&
      other.botId == botId &&
      other.conversationId == conversationId &&
      other.selection == selection &&
      other.promptPayload == promptPayload &&
      other.taskExcerpt == taskExcerpt &&
      other.hints == hints &&
      other.localCandidates == localCandidates &&
      other.stagePrompt == stagePrompt &&
      other.stageTtlSeconds == stageTtlSeconds;

    @override
    int get hashCode =>
        botId.hashCode +
        conversationId.hashCode +
        selection.hashCode +
        promptPayload.hashCode +
        taskExcerpt.hashCode +
        hints.hashCode +
        localCandidates.hashCode +
        stagePrompt.hashCode +
        stageTtlSeconds.hashCode;

  factory SelectInferenceModelRequest.fromJson(Map<String, dynamic> json) => _$SelectInferenceModelRequestFromJson(json);

  Map<String, dynamic> toJson() => _$SelectInferenceModelRequestToJson(this);

  @override
  String toString() {
    return toJson().toString();
  }

}

