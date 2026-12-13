//
// AUTO-GENERATED FILE, DO NOT MODIFY!
//

// ignore_for_file: unused_element
import 'package:hugo_api/src/model/model_reasoning_effort.dart';
import 'package:hugo_api/src/model/model_profile_scope.dart';
import 'package:copy_with_extension/copy_with_extension.dart';
import 'package:json_annotation/json_annotation.dart';

part 'create_model_profile_request.g.dart';


@CopyWith()
@JsonSerializable(
  checked: true,
  createToJson: true,
  disallowUnrecognizedKeys: false,
  explicitToJson: true,
)
class CreateModelProfileRequest {
  /// Returns a new [CreateModelProfileRequest] instance.
  CreateModelProfileRequest({

    required  this.scope,

     this.botId,

    required  this.slug,

    required  this.name,

     this.description,

    required  this.instructions,

    required  this.fallbackModelRef,

     this.defaultReasoningEffort,

     this.isDefault,

     this.lockedByOrg,
  });

  @JsonKey(
    
    name: r'scope',
    required: true,
    includeIfNull: false,
  )


  final ModelProfileScope scope;



  @JsonKey(
    
    name: r'bot_id',
    required: false,
    includeIfNull: false,
  )


  final String? botId;



  @JsonKey(
    
    name: r'slug',
    required: true,
    includeIfNull: false,
  )


  final String slug;



  @JsonKey(
    
    name: r'name',
    required: true,
    includeIfNull: false,
  )


  final String name;



  @JsonKey(
    
    name: r'description',
    required: false,
    includeIfNull: false,
  )


  final String? description;



  @JsonKey(
    
    name: r'instructions',
    required: true,
    includeIfNull: false,
  )


  final String instructions;



  @JsonKey(
    
    name: r'fallback_model_ref',
    required: true,
    includeIfNull: false,
  )


  final String fallbackModelRef;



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
    bool operator ==(Object other) => identical(this, other) || other is CreateModelProfileRequest &&
      other.scope == scope &&
      other.botId == botId &&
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
        scope.hashCode +
        botId.hashCode +
        slug.hashCode +
        name.hashCode +
        description.hashCode +
        instructions.hashCode +
        fallbackModelRef.hashCode +
        defaultReasoningEffort.hashCode +
        isDefault.hashCode +
        lockedByOrg.hashCode;

  factory CreateModelProfileRequest.fromJson(Map<String, dynamic> json) => _$CreateModelProfileRequestFromJson(json);

  Map<String, dynamic> toJson() => _$CreateModelProfileRequestToJson(this);

  @override
  String toString() {
    return toJson().toString();
  }

}

