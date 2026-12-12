//
// AUTO-GENERATED FILE, DO NOT MODIFY!
//

// ignore_for_file: unused_element
import 'package:copy_with_extension/copy_with_extension.dart';
import 'package:json_annotation/json_annotation.dart';

part 'skill_file_content.g.dart';


@CopyWith()
@JsonSerializable(
  checked: true,
  createToJson: true,
  disallowUnrecognizedKeys: false,
  explicitToJson: true,
)
class SkillFileContent {
  /// Returns a new [SkillFileContent] instance.
  SkillFileContent({

     this.skillId,

     this.revision,

     this.path,

     this.contentType,

     this.sizeBytes,

     this.sha256,

     this.executable,

     this.encoding,

     this.content,

     this.createdAt,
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
    
    name: r'encoding',
    required: false,
    includeIfNull: false,
  )


  final SkillFileContentEncodingEnum? encoding;



  @JsonKey(
    
    name: r'content',
    required: false,
    includeIfNull: false,
  )


  final String? content;



  @JsonKey(
    
    name: r'created_at',
    required: false,
    includeIfNull: false,
  )


  final DateTime? createdAt;





    @override
    bool operator ==(Object other) => identical(this, other) || other is SkillFileContent &&
      other.skillId == skillId &&
      other.revision == revision &&
      other.path == path &&
      other.contentType == contentType &&
      other.sizeBytes == sizeBytes &&
      other.sha256 == sha256 &&
      other.executable == executable &&
      other.encoding == encoding &&
      other.content == content &&
      other.createdAt == createdAt;

    @override
    int get hashCode =>
        skillId.hashCode +
        revision.hashCode +
        path.hashCode +
        contentType.hashCode +
        sizeBytes.hashCode +
        sha256.hashCode +
        executable.hashCode +
        encoding.hashCode +
        content.hashCode +
        createdAt.hashCode;

  factory SkillFileContent.fromJson(Map<String, dynamic> json) => _$SkillFileContentFromJson(json);

  Map<String, dynamic> toJson() => _$SkillFileContentToJson(this);

  @override
  String toString() {
    return toJson().toString();
  }

}

enum SkillFileContentEncodingEnum {
@JsonValue(r'utf8')
utf8(r'utf8'),
@JsonValue(r'base64')
base64(r'base64');

const SkillFileContentEncodingEnum(this.value);

final String value;

@override
String toString() => value;
}


