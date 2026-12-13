//
// AUTO-GENERATED FILE, DO NOT MODIFY!
//

// ignore_for_file: unused_element
import 'package:copy_with_extension/copy_with_extension.dart';
import 'package:json_annotation/json_annotation.dart';

part 'skill_file_input.g.dart';


@CopyWith()
@JsonSerializable(
  checked: true,
  createToJson: true,
  disallowUnrecognizedKeys: false,
  explicitToJson: true,
)
class SkillFileInput {
  /// Returns a new [SkillFileInput] instance.
  SkillFileInput({

     this.path,

     this.content,

     this.encoding,

     this.contentType,

     this.executable,
  });

      /// Bundle-relative path (e.g. `SKILL.md`, `scripts/summarize.py`, `references/schema.md`).
  @JsonKey(
    
    name: r'path',
    required: false,
    includeIfNull: false,
  )


  final String? path;



      /// UTF-8 text or standard base64-encoded bytes depending on `encoding`.
  @JsonKey(
    
    name: r'content',
    required: false,
    includeIfNull: false,
  )


  final String? content;



      /// Content encoding (`utf8` default, or `base64` for binary assets).
  @JsonKey(
    
    name: r'encoding',
    required: false,
    includeIfNull: false,
  )


  final String? encoding;



      /// Optional MIME content type; auto-detected when omitted.
  @JsonKey(
    
    name: r'content_type',
    required: false,
    includeIfNull: false,
  )


  final String? contentType;



      /// Optional POSIX executable flag for scripts under `scripts/`.
  @JsonKey(
    
    name: r'executable',
    required: false,
    includeIfNull: false,
  )


  final bool? executable;





    @override
    bool operator ==(Object other) => identical(this, other) || other is SkillFileInput &&
      other.path == path &&
      other.content == content &&
      other.encoding == encoding &&
      other.contentType == contentType &&
      other.executable == executable;

    @override
    int get hashCode =>
        path.hashCode +
        content.hashCode +
        encoding.hashCode +
        contentType.hashCode +
        executable.hashCode;

  factory SkillFileInput.fromJson(Map<String, dynamic> json) => _$SkillFileInputFromJson(json);

  Map<String, dynamic> toJson() => _$SkillFileInputToJson(this);

  @override
  String toString() {
    return toJson().toString();
  }

}

