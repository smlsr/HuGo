//
// AUTO-GENERATED FILE, DO NOT MODIFY!
//

// ignore_for_file: unused_element
import 'package:copy_with_extension/copy_with_extension.dart';
import 'package:json_annotation/json_annotation.dart';

part 'skill_rollback_request.g.dart';


@CopyWith()
@JsonSerializable(
  checked: true,
  createToJson: true,
  disallowUnrecognizedKeys: false,
  explicitToJson: true,
)
class SkillRollbackRequest {
  /// Returns a new [SkillRollbackRequest] instance.
  SkillRollbackRequest({

     this.targetRevision,

     this.baseRevision,

     this.deviceId,
  });

  @JsonKey(
    
    name: r'target_revision',
    required: false,
    includeIfNull: false,
  )


  final int? targetRevision;



  @JsonKey(
    
    name: r'base_revision',
    required: false,
    includeIfNull: false,
  )


  final int? baseRevision;



  @JsonKey(
    
    name: r'device_id',
    required: false,
    includeIfNull: false,
  )


  final String? deviceId;





    @override
    bool operator ==(Object other) => identical(this, other) || other is SkillRollbackRequest &&
      other.targetRevision == targetRevision &&
      other.baseRevision == baseRevision &&
      other.deviceId == deviceId;

    @override
    int get hashCode =>
        targetRevision.hashCode +
        baseRevision.hashCode +
        deviceId.hashCode;

  factory SkillRollbackRequest.fromJson(Map<String, dynamic> json) => _$SkillRollbackRequestFromJson(json);

  Map<String, dynamic> toJson() => _$SkillRollbackRequestToJson(this);

  @override
  String toString() {
    return toJson().toString();
  }

}

