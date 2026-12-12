//
// AUTO-GENERATED FILE, DO NOT MODIFY!
//

// ignore_for_file: unused_element
import 'package:hugo_api/src/model/assignment_party.dart';
import 'package:hugo_api/src/model/artifact_ref.dart';
import 'package:copy_with_extension/copy_with_extension.dart';
import 'package:json_annotation/json_annotation.dart';

part 'assignment.g.dart';


@CopyWith()
@JsonSerializable(
  checked: true,
  createToJson: true,
  disallowUnrecognizedKeys: false,
  explicitToJson: true,
)
class Assignment {
  /// Returns a new [Assignment] instance.
  Assignment({

    required  this.id,

    required  this.rootId,

     this.parentId,

     this.rootRunId,

    required  this.depth,

    required  this.origin,

     this.policyMode,

     this.tainted,

    required  this.requester,

    required  this.assignee,

    required  this.brief,

    required  this.mode,

    required  this.status,

     this.payload,

     this.artifactRefs,

     this.result,

     this.resultData,

     this.resultArtifacts,

     this.delegatedByUserId,

     this.routedDeviceId,

     this.routedCommandId,

     this.deadline,
  });

  @JsonKey(
    
    name: r'id',
    required: true,
    includeIfNull: false,
  )


  final String id;



  @JsonKey(
    
    name: r'root_id',
    required: true,
    includeIfNull: false,
  )


  final String rootId;



  @JsonKey(
    
    name: r'parent_id',
    required: false,
    includeIfNull: false,
  )


  final String? parentId;



  @JsonKey(
    
    name: r'root_run_id',
    required: false,
    includeIfNull: false,
  )


  final String? rootRunId;



          // minimum: 1
          // maximum: 3
  @JsonKey(
    
    name: r'depth',
    required: true,
    includeIfNull: false,
  )


  final int depth;



  @JsonKey(
    
    name: r'origin',
    required: true,
    includeIfNull: false,
  )


  final AssignmentOriginEnum origin;



  @JsonKey(
    
    name: r'policy_mode',
    required: false,
    includeIfNull: false,
  )


  final AssignmentPolicyModeEnum? policyMode;



  @JsonKey(
    
    name: r'tainted',
    required: false,
    includeIfNull: false,
  )


  final bool? tainted;



  @JsonKey(
    
    name: r'requester',
    required: true,
    includeIfNull: false,
  )


  final AssignmentParty requester;



  @JsonKey(
    
    name: r'assignee',
    required: true,
    includeIfNull: false,
  )


  final AssignmentParty assignee;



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


  final AssignmentModeEnum mode;



  @JsonKey(
    
    name: r'status',
    required: true,
    includeIfNull: false,
  )


  final AssignmentStatusEnum status;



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
    
    name: r'result',
    required: false,
    includeIfNull: false,
  )


  final String? result;



  @JsonKey(
    
    name: r'result_data',
    required: false,
    includeIfNull: false,
  )


  final Map<String, Object?>? resultData;



  @JsonKey(
    
    name: r'result_artifacts',
    required: false,
    includeIfNull: false,
  )


  final List<ArtifactRef>? resultArtifacts;



  @JsonKey(
    
    name: r'delegated_by_user_id',
    required: false,
    includeIfNull: false,
  )


  final String? delegatedByUserId;



  @JsonKey(
    
    name: r'routed_device_id',
    required: false,
    includeIfNull: false,
  )


  final String? routedDeviceId;



  @JsonKey(
    
    name: r'routed_command_id',
    required: false,
    includeIfNull: false,
  )


  final String? routedCommandId;



  @JsonKey(
    
    name: r'deadline',
    required: false,
    includeIfNull: false,
  )


  final DateTime? deadline;





    @override
    bool operator ==(Object other) => identical(this, other) || other is Assignment &&
      other.id == id &&
      other.rootId == rootId &&
      other.parentId == parentId &&
      other.rootRunId == rootRunId &&
      other.depth == depth &&
      other.origin == origin &&
      other.policyMode == policyMode &&
      other.tainted == tainted &&
      other.requester == requester &&
      other.assignee == assignee &&
      other.brief == brief &&
      other.mode == mode &&
      other.status == status &&
      other.payload == payload &&
      other.artifactRefs == artifactRefs &&
      other.result == result &&
      other.resultData == resultData &&
      other.resultArtifacts == resultArtifacts &&
      other.delegatedByUserId == delegatedByUserId &&
      other.routedDeviceId == routedDeviceId &&
      other.routedCommandId == routedCommandId &&
      other.deadline == deadline;

    @override
    int get hashCode =>
        id.hashCode +
        rootId.hashCode +
        parentId.hashCode +
        rootRunId.hashCode +
        depth.hashCode +
        origin.hashCode +
        policyMode.hashCode +
        tainted.hashCode +
        requester.hashCode +
        assignee.hashCode +
        brief.hashCode +
        mode.hashCode +
        status.hashCode +
        payload.hashCode +
        artifactRefs.hashCode +
        result.hashCode +
        resultData.hashCode +
        resultArtifacts.hashCode +
        delegatedByUserId.hashCode +
        routedDeviceId.hashCode +
        routedCommandId.hashCode +
        deadline.hashCode;

  factory Assignment.fromJson(Map<String, dynamic> json) => _$AssignmentFromJson(json);

  Map<String, dynamic> toJson() => _$AssignmentToJson(this);

  @override
  String toString() {
    return toJson().toString();
  }

}

enum AssignmentOriginEnum {
@JsonValue(r'person')
person(r'person'),
@JsonValue(r'routine')
routine(r'routine'),
@JsonValue(r'outside')
outside(r'outside');

const AssignmentOriginEnum(this.value);

final String value;

@override
String toString() => value;
}


enum AssignmentPolicyModeEnum {
@JsonValue(r'ask')
ask(r'ask'),
@JsonValue(r'auto')
auto(r'auto'),
@JsonValue(r'full')
full(r'full');

const AssignmentPolicyModeEnum(this.value);

final String value;

@override
String toString() => value;
}


enum AssignmentModeEnum {
@JsonValue(r'work')
work(r'work'),
@JsonValue(r'consult')
consult(r'consult'),
@JsonValue(r'notify')
notify(r'notify');

const AssignmentModeEnum(this.value);

final String value;

@override
String toString() => value;
}


enum AssignmentStatusEnum {
@JsonValue(r'open')
open(r'open'),
@JsonValue(r'working')
working(r'working'),
@JsonValue(r'waiting')
waiting(r'waiting'),
@JsonValue(r'done')
done(r'done'),
@JsonValue(r'failed')
failed(r'failed'),
@JsonValue(r'cancelled')
cancelled(r'cancelled');

const AssignmentStatusEnum(this.value);

final String value;

@override
String toString() => value;
}


