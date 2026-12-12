//
// AUTO-GENERATED FILE, DO NOT MODIFY!
//

// ignore_for_file: unused_element
import 'package:hugo_api/src/model/skill_test_script_status.dart';
import 'package:copy_with_extension/copy_with_extension.dart';
import 'package:json_annotation/json_annotation.dart';

part 'skill_test_response.g.dart';


@CopyWith()
@JsonSerializable(
  checked: true,
  createToJson: true,
  disallowUnrecognizedKeys: false,
  explicitToJson: true,
)
class SkillTestResponse {
  /// Returns a new [SkillTestResponse] instance.
  SkillTestResponse({

     this.id,

     this.botId,

     this.name,

     this.description,

     this.source_,

     this.revision,

     this.digest,

     this.contentRef,

     this.enabled,

     this.ok,

     this.valid,

     this.mode,

     this.output,

     this.fileCount,

     this.totalBytes,

     this.errors,

     this.warnings,

     this.scripts,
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
    
    name: r'ok',
    required: false,
    includeIfNull: false,
  )


  final bool? ok;



  @JsonKey(
    
    name: r'valid',
    required: false,
    includeIfNull: false,
  )


  final bool? valid;



  @JsonKey(
    
    name: r'mode',
    required: false,
    includeIfNull: false,
  )


  final String? mode;



  @JsonKey(
    
    name: r'output',
    required: false,
    includeIfNull: false,
  )


  final String? output;



  @JsonKey(
    
    name: r'file_count',
    required: false,
    includeIfNull: false,
  )


  final int? fileCount;



  @JsonKey(
    
    name: r'total_bytes',
    required: false,
    includeIfNull: false,
  )


  final int? totalBytes;



  @JsonKey(
    
    name: r'errors',
    required: false,
    includeIfNull: false,
  )


  final List<String>? errors;



  @JsonKey(
    
    name: r'warnings',
    required: false,
    includeIfNull: false,
  )


  final List<String>? warnings;



  @JsonKey(
    
    name: r'scripts',
    required: false,
    includeIfNull: false,
  )


  final List<SkillTestScriptStatus>? scripts;





    @override
    bool operator ==(Object other) => identical(this, other) || other is SkillTestResponse &&
      other.id == id &&
      other.botId == botId &&
      other.name == name &&
      other.description == description &&
      other.source_ == source_ &&
      other.revision == revision &&
      other.digest == digest &&
      other.contentRef == contentRef &&
      other.enabled == enabled &&
      other.ok == ok &&
      other.valid == valid &&
      other.mode == mode &&
      other.output == output &&
      other.fileCount == fileCount &&
      other.totalBytes == totalBytes &&
      other.errors == errors &&
      other.warnings == warnings &&
      other.scripts == scripts;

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
        ok.hashCode +
        valid.hashCode +
        mode.hashCode +
        output.hashCode +
        fileCount.hashCode +
        totalBytes.hashCode +
        errors.hashCode +
        warnings.hashCode +
        scripts.hashCode;

  factory SkillTestResponse.fromJson(Map<String, dynamic> json) => _$SkillTestResponseFromJson(json);

  Map<String, dynamic> toJson() => _$SkillTestResponseToJson(this);

  @override
  String toString() {
    return toJson().toString();
  }

}

