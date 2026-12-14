//
// AUTO-GENERATED FILE, DO NOT MODIFY!
//

// ignore_for_file: unused_element
import 'package:copy_with_extension/copy_with_extension.dart';
import 'package:json_annotation/json_annotation.dart';

part 'restore_pipeline_prompt_request.g.dart';


@CopyWith()
@JsonSerializable(
  checked: true,
  createToJson: true,
  disallowUnrecognizedKeys: false,
  explicitToJson: true,
)
class RestorePipelinePromptRequest {
  /// Returns a new [RestorePipelinePromptRequest] instance.
  RestorePipelinePromptRequest({

     this.releaseNotes,
  });

  @JsonKey(
    
    name: r'release_notes',
    required: false,
    includeIfNull: false,
  )


  final String? releaseNotes;





    @override
    bool operator ==(Object other) => identical(this, other) || other is RestorePipelinePromptRequest &&
      other.releaseNotes == releaseNotes;

    @override
    int get hashCode =>
        releaseNotes.hashCode;

  factory RestorePipelinePromptRequest.fromJson(Map<String, dynamic> json) => _$RestorePipelinePromptRequestFromJson(json);

  Map<String, dynamic> toJson() => _$RestorePipelinePromptRequestToJson(this);

  @override
  String toString() {
    return toJson().toString();
  }

}

