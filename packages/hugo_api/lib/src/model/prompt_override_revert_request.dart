//
// AUTO-GENERATED FILE, DO NOT MODIFY!
//

// ignore_for_file: unused_element
import 'package:copy_with_extension/copy_with_extension.dart';
import 'package:json_annotation/json_annotation.dart';

part 'prompt_override_revert_request.g.dart';


@CopyWith()
@JsonSerializable(
  checked: true,
  createToJson: true,
  disallowUnrecognizedKeys: false,
  explicitToJson: true,
)
class PromptOverrideRevertRequest {
  /// Returns a new [PromptOverrideRevertRequest] instance.
  PromptOverrideRevertRequest({

    required  this.version,

     this.note,
  });

  @JsonKey(
    
    name: r'version',
    required: true,
    includeIfNull: false,
  )


  final int version;



  @JsonKey(
    
    name: r'note',
    required: false,
    includeIfNull: false,
  )


  final String? note;





    @override
    bool operator ==(Object other) => identical(this, other) || other is PromptOverrideRevertRequest &&
      other.version == version &&
      other.note == note;

    @override
    int get hashCode =>
        version.hashCode +
        note.hashCode;

  factory PromptOverrideRevertRequest.fromJson(Map<String, dynamic> json) => _$PromptOverrideRevertRequestFromJson(json);

  Map<String, dynamic> toJson() => _$PromptOverrideRevertRequestToJson(this);

  @override
  String toString() {
    return toJson().toString();
  }

}

