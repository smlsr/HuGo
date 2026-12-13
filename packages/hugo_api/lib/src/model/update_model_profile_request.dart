//
// AUTO-GENERATED FILE, DO NOT MODIFY!
//

// ignore_for_file: unused_element
import 'package:hugo_api/src/model/model_reasoning_effort.dart';
import 'package:copy_with_extension/copy_with_extension.dart';
import 'package:json_annotation/json_annotation.dart';

part 'update_model_profile_request.g.dart';


@CopyWith()
@JsonSerializable(
  checked: true,
  createToJson: true,
  disallowUnrecognizedKeys: false,
  explicitToJson: true,
)
class UpdateModelProfileRequest {
  /// Returns a new [UpdateModelProfileRequest] instance.
  UpdateModelProfileRequest({

    required  this.version,

     this.slug,

     this.name,

     this.description,

     this.instructions,

     this.fallbackModelRef,

     this.defaultReasoningEffort,

     this.isDefault,

     this.lockedByOrg,
  });

  @JsonKey(
    
    name: r'version',
    required: true,
    includeIfNull: false,
  )


  final int version;



  @JsonKey(
    
    name: r'slug',
    required: false,
    includeIfNull: false,
  )


  final String? slug;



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
    
    name: r'instructions',
    required: false,
    includeIfNull: false,
  )


  final String? instructions;



  @JsonKey(
    
    name: r'fallback_model_ref',
    required: false,
    includeIfNull: false,
  )


  final String? fallbackModelRef;



  @JsonKey(
    
    name: r'default_reasoning_effort',
    required: false,
    includeIfNull: false,
  )


  final ModelReasoningEffort? defaultReasoningEffort;



  @JsonKey(
    
    name: r'is_default',
    required: false,
    includeIfNull: false,
  )


  final bool? isDefault;



  @JsonKey(
    
    name: r'locked_by_org',
    required: false,
    includeIfNull: false,
  )


  final bool? lockedByOrg;





    @override
    bool operator ==(Object other) => identical(this, other) || other is UpdateModelProfileRequest &&
      other.version == version &&
      other.slug == slug &&
      other.name == name &&
      other.description == description &&
      other.instructions == instructions &&
      other.fallbackModelRef == fallbackModelRef &&
      other.defaultReasoningEffort == defaultReasoningEffort &&
      other.isDefault == isDefault &&
      other.lockedByOrg == lockedByOrg;

    @override
    int get hashCode =>
        version.hashCode +
        slug.hashCode +
        name.hashCode +
        description.hashCode +
        instructions.hashCode +
        fallbackModelRef.hashCode +
        defaultReasoningEffort.hashCode +
        isDefault.hashCode +
        lockedByOrg.hashCode;

  factory UpdateModelProfileRequest.fromJson(Map<String, dynamic> json) => _$UpdateModelProfileRequestFromJson(json);

  Map<String, dynamic> toJson() => _$UpdateModelProfileRequestToJson(this);

  @override
  String toString() {
    return toJson().toString();
  }

}

