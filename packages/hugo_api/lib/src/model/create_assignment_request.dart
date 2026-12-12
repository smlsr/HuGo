//
// AUTO-GENERATED FILE, DO NOT MODIFY!
//

// ignore_for_file: unused_element
import 'package:hugo_api/src/model/artifact_ref.dart';
import 'package:copy_with_extension/copy_with_extension.dart';
import 'package:json_annotation/json_annotation.dart';

part 'create_assignment_request.g.dart';


@CopyWith()
@JsonSerializable(
  checked: true,
  createToJson: true,
  disallowUnrecognizedKeys: false,
  explicitToJson: true,
)
class CreateAssignmentRequest {
  /// Returns a new [CreateAssignmentRequest] instance.
  CreateAssignmentRequest({

    required  this.requesterBotId,

    required  this.assigneeBotId,

    required  this.brief,

    required  this.mode,

     this.origin,

     this.parentAssignmentId,

     this.rootId,

     this.rootRunId,

     this.conversationId,

     this.requesterRunId,

     this.startingApprovalMode,

     this.payload,

     this.artifactRefs,

     this.deadline,
  });

  @JsonKey(
    
    name: r'requester_bot_id',
    required: true,
    includeIfNull: false,
  )


  final String requesterBotId;



  @JsonKey(
    
    name: r'assignee_bot_id',
    required: true,
    includeIfNull: false,
  )


  final String assigneeBotId;



  @JsonKey(
    
    name: r'brief',
    required: true,
    includeIfNull: false,
  )


  final String brief;



  @JsonKey(
    
    name: r'mode',
    required: true,
    includeIfNull: false,
  )


  final CreateAssignmentRequestModeEnum mode;



  @JsonKey(
    
    name: r'origin',
    required: false,
    includeIfNull: false,
  )


  final CreateAssignmentRequestOriginEnum? origin;



  @JsonKey(
    
    name: r'parent_assignment_id',
    required: false,
    includeIfNull: false,
  )


  final String? parentAssignmentId;



  @JsonKey(
    
    name: r'root_id',
    required: false,
    includeIfNull: false,
  )


  final String? rootId;



  @JsonKey(
    
    name: r'root_run_id',
    required: false,
    includeIfNull: false,
  )


  final String? rootRunId;



  @JsonKey(
    
    name: r'conversation_id',
    required: false,
    includeIfNull: false,
  )


  final String? conversationId;



  @JsonKey(
    
    name: r'requester_run_id',
    required: false,
    includeIfNull: false,
  )


  final String? requesterRunId;



  @JsonKey(
    
    name: r'starting_approval_mode',
    required: false,
    includeIfNull: false,
  )


  final CreateAssignmentRequestStartingApprovalModeEnum? startingApprovalMode;



  @JsonKey(
    
    name: r'payload',
    required: false,
    includeIfNull: false,
  )


  final Map<String, Object?>? payload;



  @JsonKey(
    
    name: r'artifact_refs',
    required: false,
    includeIfNull: false,
  )


  final List<ArtifactRef>? artifactRefs;



  @JsonKey(
    
    name: r'deadline',
    required: false,
    includeIfNull: false,
  )


  final DateTime? deadline;





    @override
    bool operator ==(Object other) => identical(this, other) || other is CreateAssignmentRequest &&
      other.requesterBotId == requesterBotId &&
      other.assigneeBotId == assigneeBotId &&
      other.brief == brief &&
      other.mode == mode &&
      other.origin == origin &&
      other.parentAssignmentId == parentAssignmentId &&
      other.rootId == rootId &&
      other.rootRunId == rootRunId &&
      other.conversationId == conversationId &&
      other.requesterRunId == requesterRunId &&
      other.startingApprovalMode == startingApprovalMode &&
      other.payload == payload &&
      other.artifactRefs == artifactRefs &&
      other.deadline == deadline;

    @override
    int get hashCode =>
        requesterBotId.hashCode +
        assigneeBotId.hashCode +
        brief.hashCode +
        mode.hashCode +
        origin.hashCode +
        parentAssignmentId.hashCode +
        rootId.hashCode +
        rootRunId.hashCode +
        conversationId.hashCode +
        requesterRunId.hashCode +
        startingApprovalMode.hashCode +
        payload.hashCode +
        artifactRefs.hashCode +
        deadline.hashCode;

  factory CreateAssignmentRequest.fromJson(Map<String, dynamic> json) => _$CreateAssignmentRequestFromJson(json);

  Map<String, dynamic> toJson() => _$CreateAssignmentRequestToJson(this);

  @override
  String toString() {
    return toJson().toString();
  }

}

enum CreateAssignmentRequestModeEnum {
@JsonValue(r'work')
work(r'work'),
@JsonValue(r'consult')
consult(r'consult'),
@JsonValue(r'notify')
notify(r'notify');

const CreateAssignmentRequestModeEnum(this.value);

final String value;

@override
String toString() => value;
}


enum CreateAssignmentRequestOriginEnum {
@JsonValue(r'person')
person(r'person'),
@JsonValue(r'routine')
routine(r'routine'),
@JsonValue(r'outside')
outside(r'outside');

const CreateAssignmentRequestOriginEnum(this.value);

final String value;

@override
String toString() => value;
}


enum CreateAssignmentRequestStartingApprovalModeEnum {
@JsonValue(r'ask')
ask(r'ask'),
@JsonValue(r'auto')
auto(r'auto'),
@JsonValue(r'full')
full(r'full');

const CreateAssignmentRequestStartingApprovalModeEnum(this.value);

final String value;

@override
String toString() => value;
}


