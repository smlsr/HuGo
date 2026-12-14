//
// AUTO-GENERATED FILE, DO NOT MODIFY!
//

// ignore_for_file: unused_element
import 'package:hugo_api/src/model/platform_plan_status.dart';
import 'package:hugo_api/src/model/platform_plan_billing_interval.dart';
import 'package:hugo_api/src/model/per_member_limits.dart';
import 'package:hugo_api/src/model/platform_plan_kind.dart';
import 'package:hugo_api/src/model/aggregate_team_limits.dart';
import 'package:hugo_api/src/model/platform_plan_quotas.dart';
import 'package:copy_with_extension/copy_with_extension.dart';
import 'package:json_annotation/json_annotation.dart';

part 'create_platform_plan_request.g.dart';


@CopyWith()
@JsonSerializable(
  checked: true,
  createToJson: true,
  disallowUnrecognizedKeys: false,
  explicitToJson: true,
)
class CreatePlatformPlanRequest {
  /// Returns a new [CreatePlatformPlanRequest] instance.
  CreatePlatformPlanRequest({

    required  this.slug,

    required  this.displayName,

     this.description,

    required  this.kind,

     this.tier,

     this.priceCents,

     this.priceMonthlyCents,

     this.currency,

     this.billingInterval,

     this.status,

     this.isDefault,

     this.isPublic,

    required  this.quotas,

     this.perMemberLimits,

     this.aggregateTeamLimits,

     this.reason,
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
    
    name: r'kind',
    required: true,
    includeIfNull: false,
  )


  final PlatformPlanKind kind;



  @JsonKey(
    
    name: r'tier',
    required: false,
    includeIfNull: false,
  )


  final String? tier;



          // minimum: 0
  @JsonKey(
    
    name: r'price_cents',
    required: false,
    includeIfNull: false,
  )


  final int? priceCents;



      /// Monthly subscription price in cents ($$/mo, CR-035).
          // minimum: 0
  @JsonKey(
    
    name: r'price_monthly_cents',
    required: false,
    includeIfNull: false,
  )


  final int? priceMonthlyCents;



  @JsonKey(
    
    name: r'currency',
    required: false,
    includeIfNull: false,
  )


  final String? currency;



  @JsonKey(
    
    name: r'billing_interval',
    required: false,
    includeIfNull: false,
  )


  final PlatformPlanBillingInterval? billingInterval;



  @JsonKey(
    
    name: r'status',
    required: false,
    includeIfNull: false,
  )


  final PlatformPlanStatus? status;



  @JsonKey(
    
    name: r'is_default',
    required: false,
    includeIfNull: false,
  )


  final bool? isDefault;



  @JsonKey(
    
    name: r'is_public',
    required: false,
    includeIfNull: false,
  )


  final bool? isPublic;



  @JsonKey(
    
    name: r'quotas',
    required: true,
    includeIfNull: false,
  )


  final PlatformPlanQuotas quotas;



  @JsonKey(
    
    name: r'per_member_limits',
    required: false,
    includeIfNull: false,
  )


  final PerMemberLimits? perMemberLimits;



  @JsonKey(
    
    name: r'aggregate_team_limits',
    required: false,
    includeIfNull: false,
  )


  final AggregateTeamLimits? aggregateTeamLimits;



  @JsonKey(
    
    name: r'reason',
    required: false,
    includeIfNull: false,
  )


  final String? reason;





    @override
    bool operator ==(Object other) => identical(this, other) || other is CreatePlatformPlanRequest &&
      other.slug == slug &&
      other.displayName == displayName &&
      other.description == description &&
      other.kind == kind &&
      other.tier == tier &&
      other.priceCents == priceCents &&
      other.priceMonthlyCents == priceMonthlyCents &&
      other.currency == currency &&
      other.billingInterval == billingInterval &&
      other.status == status &&
      other.isDefault == isDefault &&
      other.isPublic == isPublic &&
      other.quotas == quotas &&
      other.perMemberLimits == perMemberLimits &&
      other.aggregateTeamLimits == aggregateTeamLimits &&
      other.reason == reason;

    @override
    int get hashCode =>
        slug.hashCode +
        displayName.hashCode +
        description.hashCode +
        kind.hashCode +
        tier.hashCode +
        priceCents.hashCode +
        priceMonthlyCents.hashCode +
        currency.hashCode +
        billingInterval.hashCode +
        status.hashCode +
        isDefault.hashCode +
        isPublic.hashCode +
        quotas.hashCode +
        perMemberLimits.hashCode +
        aggregateTeamLimits.hashCode +
        reason.hashCode;

  factory CreatePlatformPlanRequest.fromJson(Map<String, dynamic> json) => _$CreatePlatformPlanRequestFromJson(json);

  Map<String, dynamic> toJson() => _$CreatePlatformPlanRequestToJson(this);

  @override
  String toString() {
    return toJson().toString();
  }

}

