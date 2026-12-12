//
// AUTO-GENERATED FILE, DO NOT MODIFY!
//

// ignore_for_file: unused_element
import 'package:hugo_api/src/model/skill_script_approval_summary.dart';
import 'package:copy_with_extension/copy_with_extension.dart';
import 'package:json_annotation/json_annotation.dart';

part 'skill_file.g.dart';


@CopyWith()
@JsonSerializable(
  checked: true,
  createToJson: true,
  disallowUnrecognizedKeys: false,
  explicitToJson: true,
)
class SkillFile {
  /// Returns a new [SkillFile] instance.
  SkillFile({

     this.skillId,

     this.revision,

     this.path,

     this.contentType,

     this.sizeBytes,

     this.sha256,

     this.executable,

     this.createdAt,

     this.approval,
  });

  @JsonKey(
    
    name: r'skill_id',
    required: false,
    includeIfNull: false,
  )


  final String? skillId;



  @JsonKey(
    
    name: r'revision',
    required: false,
    includeIfNull: false,
  )


  final int? revision;



  @JsonKey(
    
    name: r'path',
    required: false,
    includeIfNull: false,
  )


  final String? path;



  @JsonKey(
    
    name: r'content_type',
    required: false,
    includeIfNull: false,
  )


  final String? contentType;



  @JsonKey(
    
    name: r'size_bytes',
    required: false,
    includeIfNull: false,
  )


  final int? sizeBytes;



  @JsonKey(
    
    name: r'sha256',
    required: false,
    includeIfNull: false,
  )


  final String? sha256;



  @JsonKey(
    
    name: r'executable',
    required: false,
    includeIfNull: false,
  )


  final bool? executable;



  @JsonKey(
    
    name: r'created_at',
    required: false,
    includeIfNull: false,
  )


  final DateTime? createdAt;



  @JsonKey(
    
    name: r'approval',
    required: false,
    includeIfNull: false,
  )


  final SkillScriptApprovalSummary? approval;





    @override
    bool operator ==(Object other) => identical(this, other) || other is SkillFile &&
      other.skillId == skillId &&
      other.revision == revision &&
      other.path == path &&
      other.contentType == contentType &&
      other.sizeBytes == sizeBytes &&
      other.sha256 == sha256 &&
      other.executable == executable &&
      other.createdAt == createdAt &&
      other.approval == approval;

    @override
    int get hashCode =>
        skillId.hashCode +
        revision.hashCode +
        path.hashCode +
        contentType.hashCode +
        sizeBytes.hashCode +
        sha256.hashCode +
        executable.hashCode +
        createdAt.hashCode +
        approval.hashCode;

  factory SkillFile.fromJson(Map<String, dynamic> json) => _$SkillFileFromJson(json);

  Map<String, dynamic> toJson() => _$SkillFileToJson(this);

  @override
  String toString() {
    return toJson().toString();
  }

}

