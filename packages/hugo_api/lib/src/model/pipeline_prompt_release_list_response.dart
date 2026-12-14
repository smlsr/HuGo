//
// AUTO-GENERATED FILE, DO NOT MODIFY!
//

// ignore_for_file: unused_element
import 'package:hugo_api/src/model/pipeline_prompt_release.dart';
import 'package:copy_with_extension/copy_with_extension.dart';
import 'package:json_annotation/json_annotation.dart';

part 'pipeline_prompt_release_list_response.g.dart';


@CopyWith()
@JsonSerializable(
  checked: true,
  createToJson: true,
  disallowUnrecognizedKeys: false,
  explicitToJson: true,
)
class PipelinePromptReleaseListResponse {
  /// Returns a new [PipelinePromptReleaseListResponse] instance.
  PipelinePromptReleaseListResponse({

    required  this.latest,

    required  this.versions,
  });

  @JsonKey(
    
    name: r'latest',
    required: true,
    includeIfNull: false,
  )


  final PipelinePromptRelease latest;



  @JsonKey(
    
    name: r'versions',
    required: true,
    includeIfNull: false,
  )


  final List<PipelinePromptRelease> versions;





    @override
    bool operator ==(Object other) => identical(this, other) || other is PipelinePromptReleaseListResponse &&
      other.latest == latest &&
      other.versions == versions;

    @override
    int get hashCode =>
        latest.hashCode +
        versions.hashCode;

  factory PipelinePromptReleaseListResponse.fromJson(Map<String, dynamic> json) => _$PipelinePromptReleaseListResponseFromJson(json);

  Map<String, dynamic> toJson() => _$PipelinePromptReleaseListResponseToJson(this);

  @override
  String toString() {
    return toJson().toString();
  }

}

