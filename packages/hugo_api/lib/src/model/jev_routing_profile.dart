//
// AUTO-GENERATED FILE, DO NOT MODIFY!
//

// ignore_for_file: unused_element
import 'package:hugo_api/src/model/jev_profile_scope.dart';
import 'package:hugo_api/src/model/jev_routing_rules.dart';
import 'package:hugo_api/src/model/jev_max_cost_tier.dart';
import 'package:copy_with_extension/copy_with_extension.dart';
import 'package:json_annotation/json_annotation.dart';

part 'jev_routing_profile.g.dart';


@CopyWith()
@JsonSerializable(
  checked: true,
  createToJson: true,
  disallowUnrecognizedKeys: false,
  explicitToJson: true,
)
class JevRoutingProfile {
  /// Returns a new [JevRoutingProfile] instance.
  JevRoutingProfile({

    required  this.id,

    required  this.scope,

     this.accountId,

     this.ownerUserId,

    required  this.slug,

    required  this.displayName,

    required  this.description,

    required  this.isSystem,

    required  this.enabled,

    required  this.costWeight,

    required  this.qualityWeight,

    required  this.latencyWeight,

    required  this.simpleMaxChars,

    required  this.complexMinChars,

    required  this.maxCostTier,

    required  this.candidateModels,

    required  this.routingRules,

    required  this.version,

     this.createdBy,

     this.updatedBy,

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


  final JevProfileScope scope;



  @JsonKey(
    
    name: r'account_id',
    required: false,
    includeIfNull: false,
  )


  final String? accountId;



  @JsonKey(
    
    name: r'owner_user_id',
    required: false,
    includeIfNull: false,
  )


  final String? ownerUserId;



  @JsonKey(
    
    name: r'slug',
    required: true,
    includeIfNull: false,
  )


  final String slug;



  @JsonKey(
    
    name: r'display_name',
    required: true,
    includeIfNull: false,
  )


  final String displayName;



  @JsonKey(
    
    name: r'description',
    required: true,
    includeIfNull: false,
  )


  final String description;



  @JsonKey(
    
    name: r'is_system',
    required: true,
    includeIfNull: false,
  )


  final bool isSystem;



  @JsonKey(
    
    name: r'enabled',
    required: true,
    includeIfNull: false,
  )


  final bool enabled;



          // minimum: 0
          // maximum: 100
  @JsonKey(
    
    name: r'cost_weight',
    required: true,
    includeIfNull: false,
  )


  final int costWeight;



          // minimum: 0
          // maximum: 100
  @JsonKey(
    
    name: r'quality_weight',
    required: true,
    includeIfNull: false,
  )


  final int qualityWeight;



          // minimum: 0
          // maximum: 100
  @JsonKey(
    
    name: r'latency_weight',
    required: true,
    includeIfNull: false,
  )


  final int latencyWeight;



          // minimum: 0
          // maximum: 200000
  @JsonKey(
    
    name: r'simple_max_chars',
    required: true,
    includeIfNull: false,
  )


  final int simpleMaxChars;



          // minimum: 0
          // maximum: 200000
  @JsonKey(
    
    name: r'complex_min_chars',
    required: true,
    includeIfNull: false,
  )


  final int complexMinChars;



  @JsonKey(
    
    name: r'max_cost_tier',
    required: true,
    includeIfNull: false,
  )


  final JevMaxCostTier maxCostTier;



  @JsonKey(
    
    name: r'candidate_models',
    required: true,
    includeIfNull: false,
  )


  final List<String> candidateModels;



  @JsonKey(
    
    name: r'routing_rules',
    required: true,
    includeIfNull: false,
  )


  final JevRoutingRules routingRules;



          // minimum: 1
  @JsonKey(
    
    name: r'version',
    required: true,
    includeIfNull: false,
  )


  final int version;



  @JsonKey(
    
    name: r'created_by',
    required: false,
    includeIfNull: false,
  )


  final String? createdBy;



  @JsonKey(
    
    name: r'updated_by',
    required: false,
    includeIfNull: false,
  )


  final String? updatedBy;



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
    bool operator ==(Object other) => identical(this, other) || other is JevRoutingProfile &&
      other.id == id &&
      other.scope == scope &&
      other.accountId == accountId &&
      other.ownerUserId == ownerUserId &&
      other.slug == slug &&
      other.displayName == displayName &&
      other.description == description &&
      other.isSystem == isSystem &&
      other.enabled == enabled &&
      other.costWeight == costWeight &&
      other.qualityWeight == qualityWeight &&
      other.latencyWeight == latencyWeight &&
      other.simpleMaxChars == simpleMaxChars &&
      other.complexMinChars == complexMinChars &&
      other.maxCostTier == maxCostTier &&
      other.candidateModels == candidateModels &&
      other.routingRules == routingRules &&
      other.version == version &&
      other.createdBy == createdBy &&
      other.updatedBy == updatedBy &&
      other.createdAt == createdAt &&
      other.updatedAt == updatedAt;

    @override
    int get hashCode =>
        id.hashCode +
        scope.hashCode +
        accountId.hashCode +
        ownerUserId.hashCode +
        slug.hashCode +
        displayName.hashCode +
        description.hashCode +
        isSystem.hashCode +
        enabled.hashCode +
        costWeight.hashCode +
        qualityWeight.hashCode +
        latencyWeight.hashCode +
        simpleMaxChars.hashCode +
        complexMinChars.hashCode +
        maxCostTier.hashCode +
        candidateModels.hashCode +
        routingRules.hashCode +
        version.hashCode +
        createdBy.hashCode +
        updatedBy.hashCode +
        createdAt.hashCode +
        updatedAt.hashCode;

  factory JevRoutingProfile.fromJson(Map<String, dynamic> json) => _$JevRoutingProfileFromJson(json);

  Map<String, dynamic> toJson() => _$JevRoutingProfileToJson(this);

  @override
  String toString() {
    return toJson().toString();
  }

}

