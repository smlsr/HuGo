//
// AUTO-GENERATED FILE, DO NOT MODIFY!
//

// ignore_for_file: unused_element
import 'package:hugo_api/src/model/skill.dart';
import 'package:copy_with_extension/copy_with_extension.dart';
import 'package:json_annotation/json_annotation.dart';

part 'skill_file_delete_response.g.dart';


@CopyWith()
@JsonSerializable(
  checked: true,
  createToJson: true,
  disallowUnrecognizedKeys: false,
  explicitToJson: true,
)
class SkillFileDeleteResponse {
  /// Returns a new [SkillFileDeleteResponse] instance.
  SkillFileDeleteResponse({

     this.skill,

     this.deletedPath,

     this.revision,

     this.bundleDigest,
  });

  @JsonKey(
    
    name: r'skill',
    required: false,
    includeIfNull: false,
  )


  final Skill? skill;



  @JsonKey(
    
    name: r'deleted_path',
    required: false,
    includeIfNull: false,
  )


  final String? deletedPath;



  @JsonKey(
    
    name: r'revision',
    required: false,
    includeIfNull: false,
  )


  final int? revision;



  @JsonKey(
    
    name: r'bundle_digest',
    required: false,
    includeIfNull: false,
  )


  final String? bundleDigest;





    @override
    bool operator ==(Object other) => identical(this, other) || other is SkillFileDeleteResponse &&
      other.skill == skill &&
      other.deletedPath == deletedPath &&
      other.revision == revision &&
      other.bundleDigest == bundleDigest;

    @override
    int get hashCode =>
        skill.hashCode +
        deletedPath.hashCode +
        revision.hashCode +
        bundleDigest.hashCode;

  factory SkillFileDeleteResponse.fromJson(Map<String, dynamic> json) => _$SkillFileDeleteResponseFromJson(json);

  Map<String, dynamic> toJson() => _$SkillFileDeleteResponseToJson(this);

  @override
  String toString() {
    return toJson().toString();
  }

}

