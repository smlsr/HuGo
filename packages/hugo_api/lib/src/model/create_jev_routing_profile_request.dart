//
// AUTO-GENERATED FILE, DO NOT MODIFY!
//

// ignore_for_file: unused_element
import 'package:hugo_api/src/model/jev_routing_rules.dart';
import 'package:hugo_api/src/model/jev_max_cost_tier.dart';
import 'package:copy_with_extension/copy_with_extension.dart';
import 'package:json_annotation/json_annotation.dart';

part 'create_jev_routing_profile_request.g.dart';


@CopyWith()
@JsonSerializable(
  checked: true,
  createToJson: true,
  disallowUnrecognizedKeys: false,
  explicitToJson: true,
)
class CreateJevRoutingProfileRequest {
  /// Returns a new [CreateJevRoutingProfileRequest] instance.
  CreateJevRoutingProfileRequest({

    required  this.slug,

    required  this.displayName,

     this.description,

     this.enabled,

     this.costWeight,

     this.qualityWeight,

     this.latencyWeight,

     this.simpleMaxChars,

     this.complexMinChars,

     this.maxCostTier,

     this.candidateModels,

     this.routingRules,
  });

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
    required: false,
    includeIfNull: false,
  )


  final String? description;



  @JsonKey(
    
    name: r'enabled',
    required: false,
    includeIfNull: false,
  )


  final bool? enabled;



          // minimum: 0
          // maximum: 100
  @JsonKey(
    
    name: r'cost_weight',
    required: false,
    includeIfNull: false,
  )


  final int? costWeight;



          // minimum: 0
          // maximum: 100
  @JsonKey(
    
    name: r'quality_weight',
    required: false,
    includeIfNull: false,
  )


  final int? qualityWeight;



          // minimum: 0
          // maximum: 100
  @JsonKey(
    
    name: r'latency_weight',
    required: false,
    includeIfNull: false,
  )


  final int? latencyWeight;



          // minimum: 0
          // maximum: 200000
  @JsonKey(
    
    name: r'simple_max_chars',
    required: false,
    includeIfNull: false,
  )


  final int? simpleMaxChars;



          // minimum: 0
          // maximum: 200000
  @JsonKey(
    
    name: r'complex_min_chars',
    required: false,
    includeIfNull: false,
  )


  final int? complexMinChars;



  @JsonKey(
    
    name: r'max_cost_tier',
    required: false,
    includeIfNull: false,
  )


  final JevMaxCostTier? maxCostTier;



  @JsonKey(
    
    name: r'candidate_models',
    required: false,
    includeIfNull: false,
  )


  final List<String>? candidateModels;



  @JsonKey(
    
    name: r'routing_rules',
    required: false,
    includeIfNull: false,
  )


  final JevRoutingRules? routingRules;





    @override
    bool operator ==(Object other) => identical(this, other) || other is CreateJevRoutingProfileRequest &&
      other.slug == slug &&
      other.displayName == displayName &&
      other.description == description &&
      other.enabled == enabled &&
      other.costWeight == costWeight &&
      other.qualityWeight == qualityWeight &&
      other.latencyWeight == latencyWeight &&
      other.simpleMaxChars == simpleMaxChars &&
      other.complexMinChars == complexMinChars &&
      other.maxCostTier == maxCostTier &&
      other.candidateModels == candidateModels &&
      other.routingRules == routingRules;

    @override
    int get hashCode =>
        slug.hashCode +
        displayName.hashCode +
        description.hashCode +
        enabled.hashCode +
        costWeight.hashCode +
        qualityWeight.hashCode +
        latencyWeight.hashCode +
        simpleMaxChars.hashCode +
        complexMinChars.hashCode +
        maxCostTier.hashCode +
        candidateModels.hashCode +
        routingRules.hashCode;

  factory CreateJevRoutingProfileRequest.fromJson(Map<String, dynamic> json) => _$CreateJevRoutingProfileRequestFromJson(json);

  Map<String, dynamic> toJson() => _$CreateJevRoutingProfileRequestToJson(this);

  @override
  String toString() {
    return toJson().toString();
  }

}

