//
// AUTO-GENERATED FILE, DO NOT MODIFY!
//

// ignore_for_file: unused_element
import 'package:hugo_api/src/model/model_reasoning_effort.dart';
import 'package:hugo_api/src/model/model_profile_scope.dart';
import 'package:copy_with_extension/copy_with_extension.dart';
import 'package:json_annotation/json_annotation.dart';

part 'model_profile.g.dart';


@CopyWith()
@JsonSerializable(
  checked: true,
  createToJson: true,
  disallowUnrecognizedKeys: false,
  explicitToJson: true,
)
class ModelProfile {
  /// Returns a new [ModelProfile] instance.
  ModelProfile({

    required  this.id,

    required  this.scope,

     this.ownerUserId,

     this.botId,

    required  this.slug,

    required  this.name,

     this.description,

    required  this.instructions,

    required  this.fallbackModelRef,

    required  this.defaultReasoningEffort,

    required  this.isDefault,

    required  this.lockedByOrg,

    required  this.version,

    required  this.createdAt,

    required  this.updatedAt,
  });

  @JsonKey(
    
    name: r'id',
    required: true,
    includeIfNull: false,
  )


  final String id;



  @JsonKey(
    
    name: r'scope',
    required: true,
    includeIfNull: false,
  )


  final ModelProfileScope scope;



  @JsonKey(
    
    name: r'owner_user_id',
    required: false,
    includeIfNull: false,
  )


  final String? ownerUserId;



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
    required: true,
    includeIfNull: false,
  )


  final ModelReasoningEffort defaultReasoningEffort;



  @JsonKey(
    
    name: r'is_default',
    required: true,
    includeIfNull: false,
  )


  final bool isDefault;



  @JsonKey(
    
    name: r'locked_by_org',
    required: true,
    includeIfNull: false,
  )


  final bool lockedByOrg;



  @JsonKey(
    
    name: r'version',
    required: true,
    includeIfNull: false,
  )


  final int version;



  @JsonKey(
    
    name: r'created_at',
    required: true,
    includeIfNull: false,
  )


  final DateTime createdAt;



  @JsonKey(
    
    name: r'updated_at',
    required: true,
    includeIfNull: false,
  )


  final DateTime updatedAt;





    @override
    bool operator ==(Object other) => identical(this, other) || other is ModelProfile &&
      other.id == id &&
      other.scope == scope &&
      other.ownerUserId == ownerUserId &&
      other.botId == botId &&
      other.slug == slug &&
      other.name == name &&
      other.description == description &&
      other.instructions == instructions &&
      other.fallbackModelRef == fallbackModelRef &&
      other.defaultReasoningEffort == defaultReasoningEffort &&
      other.isDefault == isDefault &&
      other.lockedByOrg == lockedByOrg &&
      other.version == version &&
      other.createdAt == createdAt &&
      other.updatedAt == updatedAt;

    @override
    int get hashCode =>
        id.hashCode +
        scope.hashCode +
        ownerUserId.hashCode +
        botId.hashCode +
        slug.hashCode +
        name.hashCode +
        description.hashCode +
        instructions.hashCode +
        fallbackModelRef.hashCode +
        defaultReasoningEffort.hashCode +
        isDefault.hashCode +
        lockedByOrg.hashCode +
        version.hashCode +
        createdAt.hashCode +
        updatedAt.hashCode;

  factory ModelProfile.fromJson(Map<String, dynamic> json) => _$ModelProfileFromJson(json);

  Map<String, dynamic> toJson() => _$ModelProfileToJson(this);

  @override
  String toString() {
    return toJson().toString();
  }

}

