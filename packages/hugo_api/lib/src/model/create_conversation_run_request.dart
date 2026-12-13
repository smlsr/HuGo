//
// AUTO-GENERATED FILE, DO NOT MODIFY!
//

// ignore_for_file: unused_element
import 'package:hugo_api/src/model/model_selection.dart';
import 'package:hugo_api/src/model/prompt_hints.dart';
import 'package:hugo_api/src/model/run_message_block.dart';
import 'package:hugo_api/src/model/selection_candidate.dart';
import 'package:copy_with_extension/copy_with_extension.dart';
import 'package:json_annotation/json_annotation.dart';

part 'create_conversation_run_request.g.dart';


@CopyWith()
@JsonSerializable(
  checked: true,
  createToJson: true,
  disallowUnrecognizedKeys: false,
  explicitToJson: true,
)
class CreateConversationRunRequest {
  /// Returns a new [CreateConversationRunRequest] instance.
  CreateConversationRunRequest({

     this.selectionId,

     this.promptPayload,

     this.blocks,

     this.text,

     this.selection,

     this.origin,

     this.parentRun,

     this.hints,

     this.localCandidates,
  });

  @JsonKey(
    
    name: r'selection_id',
    required: false,
    includeIfNull: false,
  )


  final String? selectionId;



  @JsonKey(
    
    name: r'prompt_payload',
    required: false,
    includeIfNull: false,
  )


  final Map<String, Object?>? promptPayload;



  @JsonKey(
    
    name: r'blocks',
    required: false,
    includeIfNull: false,
  )


  final List<RunMessageBlock>? blocks;



  @JsonKey(
    
    name: r'text',
    required: false,
    includeIfNull: false,
  )


  final String? text;



  @JsonKey(
    
    name: r'selection',
    required: false,
    includeIfNull: false,
  )


  final ModelSelection? selection;



  @JsonKey(
    
    name: r'origin',
    required: false,
    includeIfNull: false,
  )


  final CreateConversationRunRequestOriginEnum? origin;



  @JsonKey(
    
    name: r'parent_run',
    required: false,
    includeIfNull: false,
  )


  final String? parentRun;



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





    @override
    bool operator ==(Object other) => identical(this, other) || other is CreateConversationRunRequest &&
      other.selectionId == selectionId &&
      other.promptPayload == promptPayload &&
      other.blocks == blocks &&
      other.text == text &&
      other.selection == selection &&
      other.origin == origin &&
      other.parentRun == parentRun &&
      other.hints == hints &&
      other.localCandidates == localCandidates;

    @override
    int get hashCode =>
        selectionId.hashCode +
        promptPayload.hashCode +
        blocks.hashCode +
        text.hashCode +
        selection.hashCode +
        origin.hashCode +
        parentRun.hashCode +
        hints.hashCode +
        localCandidates.hashCode;

  factory CreateConversationRunRequest.fromJson(Map<String, dynamic> json) => _$CreateConversationRunRequestFromJson(json);

  Map<String, dynamic> toJson() => _$CreateConversationRunRequestToJson(this);

  @override
  String toString() {
    return toJson().toString();
  }

}

enum CreateConversationRunRequestOriginEnum {
@JsonValue(r'person')
person(r'person'),
@JsonValue(r'routine')
routine(r'routine'),
@JsonValue(r'outside')
outside(r'outside');

const CreateConversationRunRequestOriginEnum(this.value);

final String value;

@override
String toString() => value;
}


