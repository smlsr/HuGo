//
// AUTO-GENERATED FILE, DO NOT MODIFY!
//

// ignore_for_file: unused_element
import 'package:hugo_api/src/model/prompt_merge_mode.dart';
import 'package:copy_with_extension/copy_with_extension.dart';
import 'package:json_annotation/json_annotation.dart';

part 'prompt_override_update_request.g.dart';


@CopyWith()
@JsonSerializable(
  checked: true,
  createToJson: true,
  disallowUnrecognizedKeys: false,
  explicitToJson: true,
)
class PromptOverrideUpdateRequest {
  /// Returns a new [PromptOverrideUpdateRequest] instance.
  PromptOverrideUpdateRequest({

     this.mode,

    required  this.template,

     this.varsDefault,

     this.note,

     this.expectedVersion,
  });

  @JsonKey(
    
    name: r'mode',
    required: false,
    includeIfNull: false,
  )


  final PromptMergeMode? mode;



  @JsonKey(
    
    name: r'template',
    required: true,
    includeIfNull: false,
  )


  final String template;



  @JsonKey(
    
    name: r'vars_default',
    required: false,
    includeIfNull: false,
  )


  final Map<String, Object?>? varsDefault;



  @JsonKey(
    
    name: r'note',
    required: false,
    includeIfNull: false,
  )


  final String? note;



  @JsonKey(
    
    name: r'expected_version',
    required: false,
    includeIfNull: false,
  )


  final int? expectedVersion;





    @override
    bool operator ==(Object other) => identical(this, other) || other is PromptOverrideUpdateRequest &&
      other.mode == mode &&
      other.template == template &&
      other.varsDefault == varsDefault &&
      other.note == note &&
      other.expectedVersion == expectedVersion;

    @override
    int get hashCode =>
        mode.hashCode +
        template.hashCode +
        varsDefault.hashCode +
        note.hashCode +
        expectedVersion.hashCode;

  factory PromptOverrideUpdateRequest.fromJson(Map<String, dynamic> json) => _$PromptOverrideUpdateRequestFromJson(json);

  Map<String, dynamic> toJson() => _$PromptOverrideUpdateRequestToJson(this);

  @override
  String toString() {
    return toJson().toString();
  }

}

