//
// AUTO-GENERATED FILE, DO NOT MODIFY!
//

// ignore_for_file: unused_element
import 'package:copy_with_extension/copy_with_extension.dart';
import 'package:json_annotation/json_annotation.dart';

part 'skill_file_put_request.g.dart';


@CopyWith()
@JsonSerializable(
  checked: true,
  createToJson: true,
  disallowUnrecognizedKeys: false,
  explicitToJson: true,
)
class SkillFilePutRequest {
  /// Returns a new [SkillFilePutRequest] instance.
  SkillFilePutRequest({

     this.path,

     this.content,

     this.encoding,

     this.contentType,

     this.executable,

     this.baseRevision,

     this.deviceId,
  });

      /// Bundle-relative path (e.g. `scripts/summarize.py`, `references/schema.md`).
  @JsonKey(
    
    name: r'path',
    required: false,
    includeIfNull: false,
  )


  final String? path;



      /// File content encoded according to `encoding` (`utf8` default or `base64`).
  @JsonKey(
    
    name: r'content',
    required: false,
    includeIfNull: false,
  )


  final String? content;



  @JsonKey(
    
    name: r'encoding',
    required: false,
    includeIfNull: false,
  )


  final SkillFilePutRequestEncodingEnum? encoding;



  @JsonKey(
    
    name: r'content_type',
    required: false,
    includeIfNull: false,
  )


  final String? contentType;



  @JsonKey(
    
    name: r'executable',
    required: false,
    includeIfNull: false,
  )


  final bool? executable;



      /// Optional optimistic concurrency guard; returns 409 on mismatch.
  @JsonKey(
    
    name: r'base_revision',
    required: false,
    includeIfNull: false,
  )


  final int? baseRevision;



  @JsonKey(
    
    name: r'device_id',
    required: false,
    includeIfNull: false,
  )


  final String? deviceId;





    @override
    bool operator ==(Object other) => identical(this, other) || other is SkillFilePutRequest &&
      other.path == path &&
      other.content == content &&
      other.encoding == encoding &&
      other.contentType == contentType &&
      other.executable == executable &&
      other.baseRevision == baseRevision &&
      other.deviceId == deviceId;

    @override
    int get hashCode =>
        path.hashCode +
        content.hashCode +
        encoding.hashCode +
        contentType.hashCode +
        executable.hashCode +
        baseRevision.hashCode +
        deviceId.hashCode;

  factory SkillFilePutRequest.fromJson(Map<String, dynamic> json) => _$SkillFilePutRequestFromJson(json);

  Map<String, dynamic> toJson() => _$SkillFilePutRequestToJson(this);

  @override
  String toString() {
    return toJson().toString();
  }

}

enum SkillFilePutRequestEncodingEnum {
@JsonValue(r'utf8')
utf8(r'utf8'),
@JsonValue(r'base64')
base64(r'base64');

const SkillFilePutRequestEncodingEnum(this.value);

final String value;

@override
String toString() => value;
}


