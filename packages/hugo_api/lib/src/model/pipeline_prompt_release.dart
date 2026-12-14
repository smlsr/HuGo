//
// AUTO-GENERATED FILE, DO NOT MODIFY!
//

// ignore_for_file: unused_element
import 'package:hugo_api/src/model/pipeline_config.dart';
import 'package:hugo_api/src/model/pipeline_prompt_stage.dart';
import 'package:copy_with_extension/copy_with_extension.dart';
import 'package:json_annotation/json_annotation.dart';

part 'pipeline_prompt_release.g.dart';


@CopyWith()
@JsonSerializable(
  checked: true,
  createToJson: true,
  disallowUnrecognizedKeys: false,
  explicitToJson: true,
)
class PipelinePromptRelease {
  /// Returns a new [PipelinePromptRelease] instance.
  PipelinePromptRelease({

    required  this.version,

    required  this.sha256,

    required  this.pipelineConfig,

    required  this.stages,

    required  this.releaseNotes,

    required  this.publishedBy,

     this.publishedByEmail,

     this.publishedByName,

     this.restoredFromVersion,

    required  this.publishedAt,
  });

          // minimum: 1
  @JsonKey(
    
    name: r'version',
    required: true,
    includeIfNull: false,
  )


  final int version;



      /// Canonical lowercase hex SHA-256 content digest of `pipeline_config` + `stages`.
  @JsonKey(
    
    name: r'sha256',
    required: true,
    includeIfNull: false,
  )


  final String sha256;



  @JsonKey(
    
    name: r'pipeline_config',
    required: true,
    includeIfNull: false,
  )


  final PipelineConfig pipelineConfig;



  @JsonKey(
    
    name: r'stages',
    required: true,
    includeIfNull: false,
  )


  final List<PipelinePromptStage> stages;



  @JsonKey(
    
    name: r'release_notes',
    required: true,
    includeIfNull: false,
  )


  final String releaseNotes;



  @JsonKey(
    
    name: r'published_by',
    required: true,
    includeIfNull: false,
  )


  final String publishedBy;



  @JsonKey(
    
    name: r'published_by_email',
    required: false,
    includeIfNull: false,
  )


  final String? publishedByEmail;



  @JsonKey(
    
    name: r'published_by_name',
    required: false,
    includeIfNull: false,
  )


  final String? publishedByName;



          // minimum: 1
  @JsonKey(
    
    name: r'restored_from_version',
    required: false,
    includeIfNull: false,
  )


  final int? restoredFromVersion;



  @JsonKey(
    
    name: r'published_at',
    required: true,
    includeIfNull: false,
  )


  final DateTime publishedAt;





    @override
    bool operator ==(Object other) => identical(this, other) || other is PipelinePromptRelease &&
      other.version == version &&
      other.sha256 == sha256 &&
      other.pipelineConfig == pipelineConfig &&
      other.stages == stages &&
      other.releaseNotes == releaseNotes &&
      other.publishedBy == publishedBy &&
      other.publishedByEmail == publishedByEmail &&
      other.publishedByName == publishedByName &&
      other.restoredFromVersion == restoredFromVersion &&
      other.publishedAt == publishedAt;

    @override
    int get hashCode =>
        version.hashCode +
        sha256.hashCode +
        pipelineConfig.hashCode +
        stages.hashCode +
        releaseNotes.hashCode +
        publishedBy.hashCode +
        publishedByEmail.hashCode +
        publishedByName.hashCode +
        restoredFromVersion.hashCode +
        publishedAt.hashCode;

  factory PipelinePromptRelease.fromJson(Map<String, dynamic> json) => _$PipelinePromptReleaseFromJson(json);

  Map<String, dynamic> toJson() => _$PipelinePromptReleaseToJson(this);

  @override
  String toString() {
    return toJson().toString();
  }

}

