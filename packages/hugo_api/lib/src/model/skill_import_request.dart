//
// AUTO-GENERATED FILE, DO NOT MODIFY!
//

// ignore_for_file: unused_element
import 'package:copy_with_extension/copy_with_extension.dart';
import 'package:json_annotation/json_annotation.dart';

part 'skill_import_request.g.dart';


@CopyWith()
@JsonSerializable(
  checked: true,
  createToJson: true,
  disallowUnrecognizedKeys: false,
  explicitToJson: true,
)
class SkillImportRequest {
  /// Returns a new [SkillImportRequest] instance.
  SkillImportRequest({

     this.url,

     this.ref,

     this.commitSha,

     this.subpath,

     this.selected,

     this.preview,

     this.botId,

     this.scope,

     this.deviceId,
  });

  @JsonKey(
    
    name: r'url',
    required: false,
    includeIfNull: false,
  )


  final String? url;



  @JsonKey(
    
    name: r'ref',
    required: false,
    includeIfNull: false,
  )


  final String? ref;



  @JsonKey(
    
    name: r'commit_sha',
    required: false,
    includeIfNull: false,
  )


  final String? commitSha;



  @JsonKey(
    
    name: r'subpath',
    required: false,
    includeIfNull: false,
  )


  final String? subpath;



  @JsonKey(
    
    name: r'selected',
    required: false,
    includeIfNull: false,
  )


  final List<String>? selected;



  @JsonKey(
    
    name: r'preview',
    required: false,
    includeIfNull: false,
  )


  final bool? preview;



  @JsonKey(
    
    name: r'bot_id',
    required: false,
    includeIfNull: false,
  )


  final String? botId;



  @JsonKey(
    
    name: r'scope',
    required: false,
    includeIfNull: false,
  )


  final String? scope;



  @JsonKey(
    
    name: r'device_id',
    required: false,
    includeIfNull: false,
  )


  final String? deviceId;





    @override
    bool operator ==(Object other) => identical(this, other) || other is SkillImportRequest &&
      other.url == url &&
      other.ref == ref &&
      other.commitSha == commitSha &&
      other.subpath == subpath &&
      other.selected == selected &&
      other.preview == preview &&
      other.botId == botId &&
      other.scope == scope &&
      other.deviceId == deviceId;

    @override
    int get hashCode =>
        url.hashCode +
        ref.hashCode +
        commitSha.hashCode +
        subpath.hashCode +
        selected.hashCode +
        preview.hashCode +
        botId.hashCode +
        scope.hashCode +
        deviceId.hashCode;

  factory SkillImportRequest.fromJson(Map<String, dynamic> json) => _$SkillImportRequestFromJson(json);

  Map<String, dynamic> toJson() => _$SkillImportRequestToJson(this);

  @override
  String toString() {
    return toJson().toString();
  }

}

