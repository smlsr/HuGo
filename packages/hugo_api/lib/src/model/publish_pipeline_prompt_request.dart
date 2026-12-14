//
// AUTO-GENERATED FILE, DO NOT MODIFY!
//

// ignore_for_file: unused_element
import 'package:hugo_api/src/model/pipeline_config.dart';
import 'package:hugo_api/src/model/pipeline_prompt_stage.dart';
import 'package:copy_with_extension/copy_with_extension.dart';
import 'package:json_annotation/json_annotation.dart';

part 'publish_pipeline_prompt_request.g.dart';


@CopyWith()
@JsonSerializable(
  checked: true,
  createToJson: true,
  disallowUnrecognizedKeys: false,
  explicitToJson: true,
)
class PublishPipelinePromptRequest {
  /// Returns a new [PublishPipelinePromptRequest] instance.
  PublishPipelinePromptRequest({

    required  this.pipelineConfig,

    required  this.stages,

    required  this.releaseNotes,
  });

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





    @override
    bool operator ==(Object other) => identical(this, other) || other is PublishPipelinePromptRequest &&
      other.pipelineConfig == pipelineConfig &&
      other.stages == stages &&
      other.releaseNotes == releaseNotes;

    @override
    int get hashCode =>
        pipelineConfig.hashCode +
        stages.hashCode +
        releaseNotes.hashCode;

  factory PublishPipelinePromptRequest.fromJson(Map<String, dynamic> json) => _$PublishPipelinePromptRequestFromJson(json);

  Map<String, dynamic> toJson() => _$PublishPipelinePromptRequestToJson(this);

  @override
  String toString() {
    return toJson().toString();
  }

}

