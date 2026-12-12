//
// AUTO-GENERATED FILE, DO NOT MODIFY!
//

// ignore_for_file: unused_element
import 'package:copy_with_extension/copy_with_extension.dart';
import 'package:json_annotation/json_annotation.dart';

part 'skill_script_approval.g.dart';


@CopyWith()
@JsonSerializable(
  checked: true,
  createToJson: true,
  disallowUnrecognizedKeys: false,
  explicitToJson: true,
)
class SkillScriptApproval {
  /// Returns a new [SkillScriptApproval] instance.
  SkillScriptApproval({

     this.id,

     this.skillId,

     this.scriptPath,

     this.scriptSha256,

     this.runtime,

     this.approvedBy,

     this.approvedAt,

     this.revokedAt,
  });

  @JsonKey(
    
    name: r'id',
    required: false,
    includeIfNull: false,
  )


  final String? id;



  @JsonKey(
    
    name: r'skill_id',
    required: false,
    includeIfNull: false,
  )


  final String? skillId;



  @JsonKey(
    
    name: r'script_path',
    required: false,
    includeIfNull: false,
  )


  final String? scriptPath;



  @JsonKey(
    
    name: r'script_sha256',
    required: false,
    includeIfNull: false,
  )


  final String? scriptSha256;



  @JsonKey(
    
    name: r'runtime',
    required: false,
    includeIfNull: false,
  )


  final SkillScriptApprovalRuntimeEnum? runtime;



  @JsonKey(
    
    name: r'approved_by',
    required: false,
    includeIfNull: false,
  )


  final String? approvedBy;



  @JsonKey(
    
    name: r'approved_at',
    required: false,
    includeIfNull: false,
  )


  final DateTime? approvedAt;



  @JsonKey(
    
    name: r'revoked_at',
    required: false,
    includeIfNull: false,
  )


  final DateTime? revokedAt;





    @override
    bool operator ==(Object other) => identical(this, other) || other is SkillScriptApproval &&
      other.id == id &&
      other.skillId == skillId &&
      other.scriptPath == scriptPath &&
      other.scriptSha256 == scriptSha256 &&
      other.runtime == runtime &&
      other.approvedBy == approvedBy &&
      other.approvedAt == approvedAt &&
      other.revokedAt == revokedAt;

    @override
    int get hashCode =>
        id.hashCode +
        skillId.hashCode +
        scriptPath.hashCode +
        scriptSha256.hashCode +
        runtime.hashCode +
        approvedBy.hashCode +
        approvedAt.hashCode +
        revokedAt.hashCode;

  factory SkillScriptApproval.fromJson(Map<String, dynamic> json) => _$SkillScriptApprovalFromJson(json);

  Map<String, dynamic> toJson() => _$SkillScriptApprovalToJson(this);

  @override
  String toString() {
    return toJson().toString();
  }

}

enum SkillScriptApprovalRuntimeEnum {
@JsonValue(r'python3')
python3(r'python3'),
@JsonValue(r'bash')
bash(r'bash');

const SkillScriptApprovalRuntimeEnum(this.value);

final String value;

@override
String toString() => value;
}


