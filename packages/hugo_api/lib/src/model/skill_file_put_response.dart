//
// AUTO-GENERATED FILE, DO NOT MODIFY!
//

// ignore_for_file: unused_element
import 'package:hugo_api/src/model/skill.dart';
import 'package:hugo_api/src/model/skill_file.dart';
import 'package:copy_with_extension/copy_with_extension.dart';
import 'package:json_annotation/json_annotation.dart';

part 'skill_file_put_response.g.dart';


@CopyWith()
@JsonSerializable(
  checked: true,
  createToJson: true,
  disallowUnrecognizedKeys: false,
  explicitToJson: true,
)
class SkillFilePutResponse {
  /// Returns a new [SkillFilePutResponse] instance.
  SkillFilePutResponse({

     this.skill,

     this.file,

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
    
    name: r'file',
    required: false,
    includeIfNull: false,
  )


  final SkillFile? file;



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
    bool operator ==(Object other) => identical(this, other) || other is SkillFilePutResponse &&
      other.skill == skill &&
      other.file == file &&
      other.revision == revision &&
      other.bundleDigest == bundleDigest;

    @override
    int get hashCode =>
        skill.hashCode +
        file.hashCode +
        revision.hashCode +
        bundleDigest.hashCode;

  factory SkillFilePutResponse.fromJson(Map<String, dynamic> json) => _$SkillFilePutResponseFromJson(json);

  Map<String, dynamic> toJson() => _$SkillFilePutResponseToJson(this);

  @override
  String toString() {
    return toJson().toString();
  }

}

