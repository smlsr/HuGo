//
// AUTO-GENERATED FILE, DO NOT MODIFY!
//

// ignore_for_file: unused_element
import 'package:hugo_api/src/model/skill.dart';
import 'package:copy_with_extension/copy_with_extension.dart';
import 'package:json_annotation/json_annotation.dart';

part 'skill_import_response.g.dart';


@CopyWith()
@JsonSerializable(
  checked: true,
  createToJson: true,
  disallowUnrecognizedKeys: false,
  explicitToJson: true,
)
class SkillImportResponse {
  /// Returns a new [SkillImportResponse] instance.
  SkillImportResponse({

     this.id,

     this.botId,

     this.name,

     this.description,

     this.source_,

     this.revision,

     this.digest,

     this.contentRef,

     this.enabled,

     this.commitSha,

     this.owner,

     this.repo,

     this.folderPath,

     this.preview,

     this.scriptsUnapproved,

     this.imported,

     this.skipped,
  });

  @JsonKey(
    
    name: r'id',
    required: false,
    includeIfNull: false,
  )


  final String? id;



  @JsonKey(
    
    name: r'bot_id',
    required: false,
    includeIfNull: false,
  )


  final String? botId;



  @JsonKey(
    
    name: r'name',
    required: false,
    includeIfNull: false,
  )


  final String? name;



  @JsonKey(
    
    name: r'description',
    required: false,
    includeIfNull: false,
  )


  final String? description;



  @JsonKey(
    
    name: r'source',
    required: false,
    includeIfNull: false,
  )


  final String? source_;



  @JsonKey(
    
    name: r'revision',
    required: false,
    includeIfNull: false,
  )


  final int? revision;



  @JsonKey(
    
    name: r'digest',
    required: false,
    includeIfNull: false,
  )


  final String? digest;



  @JsonKey(
    
    name: r'content_ref',
    required: false,
    includeIfNull: false,
  )


  final String? contentRef;



  @JsonKey(
    
    name: r'enabled',
    required: false,
    includeIfNull: false,
  )


  final bool? enabled;



  @JsonKey(
    
    name: r'commit_sha',
    required: false,
    includeIfNull: false,
  )


  final String? commitSha;



  @JsonKey(
    
    name: r'owner',
    required: false,
    includeIfNull: false,
  )


  final String? owner;



  @JsonKey(
    
    name: r'repo',
    required: false,
    includeIfNull: false,
  )


  final String? repo;



  @JsonKey(
    
    name: r'folder_path',
    required: false,
    includeIfNull: false,
  )


  final String? folderPath;



  @JsonKey(
    
    name: r'preview',
    required: false,
    includeIfNull: false,
  )


  final bool? preview;



  @JsonKey(
    
    name: r'scripts_unapproved',
    required: false,
    includeIfNull: false,
  )


  final bool? scriptsUnapproved;



  @JsonKey(
    
    name: r'imported',
    required: false,
    includeIfNull: false,
  )


  final List<Skill>? imported;



  @JsonKey(
    
    name: r'skipped',
    required: false,
    includeIfNull: false,
  )


  final List<String>? skipped;





    @override
    bool operator ==(Object other) => identical(this, other) || other is SkillImportResponse &&
      other.id == id &&
      other.botId == botId &&
      other.name == name &&
      other.description == description &&
      other.source_ == source_ &&
      other.revision == revision &&
      other.digest == digest &&
      other.contentRef == contentRef &&
      other.enabled == enabled &&
      other.commitSha == commitSha &&
      other.owner == owner &&
      other.repo == repo &&
      other.folderPath == folderPath &&
      other.preview == preview &&
      other.scriptsUnapproved == scriptsUnapproved &&
      other.imported == imported &&
      other.skipped == skipped;

    @override
    int get hashCode =>
        id.hashCode +
        botId.hashCode +
        name.hashCode +
        description.hashCode +
        source_.hashCode +
        revision.hashCode +
        digest.hashCode +
        contentRef.hashCode +
        enabled.hashCode +
        commitSha.hashCode +
        owner.hashCode +
        repo.hashCode +
        folderPath.hashCode +
        preview.hashCode +
        scriptsUnapproved.hashCode +
        imported.hashCode +
        skipped.hashCode;

  factory SkillImportResponse.fromJson(Map<String, dynamic> json) => _$SkillImportResponseFromJson(json);

  Map<String, dynamic> toJson() => _$SkillImportResponseToJson(this);

  @override
  String toString() {
    return toJson().toString();
  }

}

