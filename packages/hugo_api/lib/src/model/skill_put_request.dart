//
// AUTO-GENERATED FILE, DO NOT MODIFY!
//

// ignore_for_file: unused_element
import 'package:hugo_api/src/model/skill_file_input.dart';
import 'package:copy_with_extension/copy_with_extension.dart';
import 'package:json_annotation/json_annotation.dart';

part 'skill_put_request.g.dart';


@CopyWith()
@JsonSerializable(
  checked: true,
  createToJson: true,
  disallowUnrecognizedKeys: false,
  explicitToJson: true,
)
class SkillPutRequest {
  /// Returns a new [SkillPutRequest] instance.
  SkillPutRequest({

     this.baseRevision,

     this.source_,

     this.enabled,

     this.skillMd,

     this.manifest,

     this.replayYaml,

     this.files,

     this.expectedDigest,

     this.deviceId,
  });

  @JsonKey(
    
    name: r'base_revision',
    required: false,
    includeIfNull: false,
  )


  final int? baseRevision;



  @JsonKey(
    
    name: r'source',
    required: false,
    includeIfNull: false,
  )


  final String? source_;



  @JsonKey(
    
    name: r'enabled',
    required: false,
    includeIfNull: false,
  )


  final bool? enabled;



  @JsonKey(
    
    name: r'skill_md',
    required: false,
    includeIfNull: false,
  )


  final String? skillMd;



  @JsonKey(
    
    name: r'manifest',
    required: false,
    includeIfNull: false,
  )


  final Map<String, Object?>? manifest;



  @JsonKey(
    
    name: r'replay_yaml',
    required: false,
    includeIfNull: false,
  )


  final String? replayYaml;



  @JsonKey(
    
    name: r'files',
    required: false,
    includeIfNull: false,
  )


  final List<SkillFileInput>? files;



  @JsonKey(
    
    name: r'expected_digest',
    required: false,
    includeIfNull: false,
  )


  final String? expectedDigest;



  @JsonKey(
    
    name: r'device_id',
    required: false,
    includeIfNull: false,
  )


  final String? deviceId;





    @override
    bool operator ==(Object other) => identical(this, other) || other is SkillPutRequest &&
      other.baseRevision == baseRevision &&
      other.source_ == source_ &&
      other.enabled == enabled &&
      other.skillMd == skillMd &&
      other.manifest == manifest &&
      other.replayYaml == replayYaml &&
      other.files == files &&
      other.expectedDigest == expectedDigest &&
      other.deviceId == deviceId;

    @override
    int get hashCode =>
        baseRevision.hashCode +
        source_.hashCode +
        enabled.hashCode +
        skillMd.hashCode +
        manifest.hashCode +
        replayYaml.hashCode +
        files.hashCode +
        expectedDigest.hashCode +
        deviceId.hashCode;

  factory SkillPutRequest.fromJson(Map<String, dynamic> json) => _$SkillPutRequestFromJson(json);

  Map<String, dynamic> toJson() => _$SkillPutRequestToJson(this);

  @override
  String toString() {
    return toJson().toString();
  }

}

