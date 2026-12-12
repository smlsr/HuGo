//
// AUTO-GENERATED FILE, DO NOT MODIFY!
//

// ignore_for_file: unused_element
import 'package:copy_with_extension/copy_with_extension.dart';
import 'package:json_annotation/json_annotation.dart';

part 'skill_script_approval_request.g.dart';


@CopyWith()
@JsonSerializable(
  checked: true,
  createToJson: true,
  disallowUnrecognizedKeys: false,
  explicitToJson: true,
)
class SkillScriptApprovalRequest {
  /// Returns a new [SkillScriptApprovalRequest] instance.
  SkillScriptApprovalRequest({

    required  this.scriptPath,

    required  this.scriptSha256,

    required  this.runtime,

     this.revision,

     this.deviceId,
  });

  @JsonKey(
    
    name: r'script_path',
    required: true,
    includeIfNull: false,
  )


  final String scriptPath;



      /// Required 64-character lowercase hex SHA-256 digest of the inspected script bytes.
  @JsonKey(
    
    name: r'script_sha256',
    required: true,
    includeIfNull: false,
  )


  final String scriptSha256;



      /// Target script runtime (`python3` or `bash`).
  @JsonKey(
    
    name: r'runtime',
    required: true,
    includeIfNull: false,
  )


  final String runtime;



  @JsonKey(
    
    name: r'revision',
    required: false,
    includeIfNull: false,
  )


  final int? revision;



  @JsonKey(
    
    name: r'device_id',
    required: false,
    includeIfNull: false,
  )


  final String? deviceId;





    @override
    bool operator ==(Object other) => identical(this, other) || other is SkillScriptApprovalRequest &&
      other.scriptPath == scriptPath &&
      other.scriptSha256 == scriptSha256 &&
      other.runtime == runtime &&
      other.revision == revision &&
      other.deviceId == deviceId;

    @override
    int get hashCode =>
        scriptPath.hashCode +
        scriptSha256.hashCode +
        runtime.hashCode +
        revision.hashCode +
        deviceId.hashCode;

  factory SkillScriptApprovalRequest.fromJson(Map<String, dynamic> json) => _$SkillScriptApprovalRequestFromJson(json);

  Map<String, dynamic> toJson() => _$SkillScriptApprovalRequestToJson(this);

  @override
  String toString() {
    return toJson().toString();
  }

}

