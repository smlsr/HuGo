//
// AUTO-GENERATED FILE, DO NOT MODIFY!
//

// ignore_for_file: unused_element
import 'package:copy_with_extension/copy_with_extension.dart';
import 'package:json_annotation/json_annotation.dart';

part 'skill_revision.g.dart';


@CopyWith()
@JsonSerializable(
  checked: true,
  createToJson: true,
  disallowUnrecognizedKeys: false,
  explicitToJson: true,
)
class SkillRevision {
  /// Returns a new [SkillRevision] instance.
  SkillRevision({

     this.id,

     this.skillId,

     this.botId,

     this.name,

     this.description,

     this.source_,

     this.revision,

     this.digest,

     this.contentRef,

     this.enabled,

     this.author,

     this.createdAt,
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
    
    name: r'author',
    required: false,
    includeIfNull: false,
  )


  final String? author;



  @JsonKey(
    
    name: r'created_at',
    required: false,
    includeIfNull: false,
  )


  final DateTime? createdAt;





    @override
    bool operator ==(Object other) => identical(this, other) || other is SkillRevision &&
      other.id == id &&
      other.skillId == skillId &&
      other.botId == botId &&
      other.name == name &&
      other.description == description &&
      other.source_ == source_ &&
      other.revision == revision &&
      other.digest == digest &&
      other.contentRef == contentRef &&
      other.enabled == enabled &&
      other.author == author &&
      other.createdAt == createdAt;

    @override
    int get hashCode =>
        id.hashCode +
        skillId.hashCode +
        botId.hashCode +
        name.hashCode +
        description.hashCode +
        source_.hashCode +
        revision.hashCode +
        digest.hashCode +
        contentRef.hashCode +
        enabled.hashCode +
        author.hashCode +
        createdAt.hashCode;

  factory SkillRevision.fromJson(Map<String, dynamic> json) => _$SkillRevisionFromJson(json);

  Map<String, dynamic> toJson() => _$SkillRevisionToJson(this);

  @override
  String toString() {
    return toJson().toString();
  }

}

