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

part 'platform_plan.g.dart';


@CopyWith()
@JsonSerializable(
  checked: true,
  createToJson: true,
  disallowUnrecognizedKeys: false,
  explicitToJson: true,
)
class PlatformPlan {
  /// Returns a new [PlatformPlan] instance.
  PlatformPlan({

    required  this.id,

    required  this.slug,

    required  this.displayName,

     this.description,

    required  this.kind,

    required  this.tier,

    required  this.priceCents,

     this.priceMonthlyCents,

    required  this.currency,

    required  this.billingInterval,

    required  this.status,

    required  this.isDefault,

    required  this.isPublic,

     this.systemProtected,

    required  this.accountCount,

    required  this.quotas,

     this.perMemberLimits,

     this.aggregateTeamLimits,

     this.createdAt,

     this.updatedAt,

     this.auditId,
  });

      /// Stable canonical plan identifier / slug (e.g. `free`, `pro`, `team`, `enterprise`).
  @JsonKey(
    
    name: r'id',
    required: true,
    includeIfNull: false,
  )


  final String id;



      /// Lowercase URL-safe plan code matching `^[a-z0-9][a-z0-9_-]*$`.
  @JsonKey(
    
    name: r'slug',
    required: true,
    includeIfNull: false,
  )


  final String slug;



      /// Human-readable plan title displayed in UI (never a raw UUID).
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
    required: true,
    includeIfNull: false,
  )


  final String tier;



          // minimum: 0
  @JsonKey(
    
    name: r'price_cents',
    required: true,
    includeIfNull: false,
  )


  final int priceCents;



      /// Monthly subscription price in cents ($$/mo; synchronized with price_cents for monthly plans, CR-035).
          // minimum: 0
  @JsonKey(
    
    name: r'price_monthly_cents',
    required: false,
    includeIfNull: false,
  )


  final int? priceMonthlyCents;



  @JsonKey(
    
    name: r'currency',
    required: true,
    includeIfNull: false,
  )


  final String currency;



  @JsonKey(
    
    name: r'billing_interval',
    required: true,
    includeIfNull: false,
  )


  final PlatformPlanBillingInterval billingInterval;



  @JsonKey(
    
    name: r'status',
    required: true,
    includeIfNull: false,
  )


  final PlatformPlanStatus status;



  @JsonKey(
    
    name: r'is_default',
    required: true,
    includeIfNull: false,
  )


  final bool isDefault;



  @JsonKey(
    
    name: r'is_public',
    required: true,
    includeIfNull: false,
  )


  final bool isPublic;



      /// True for immutable system plans (such as `blocked`) that cannot be archived or deleted (`CR-049`).
  @JsonKey(
    
    name: r'system_protected',
    required: false,
    includeIfNull: false,
  )


  final bool? systemProtected;



      /// Live count of accounts currently assigned to this plan.
          // minimum: 0
  @JsonKey(
    
    name: r'account_count',
    required: true,
    includeIfNull: false,
  )


  final int accountCount;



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
    
    name: r'created_at',
    required: false,
    includeIfNull: false,
  )


  final DateTime? createdAt;



  @JsonKey(
    
    name: r'updated_at',
    required: false,
    includeIfNull: false,
  )


  final DateTime? updatedAt;



      /// Tamper-evident audit event ID recorded for create/edit mutations.
  @JsonKey(
    
    name: r'audit_id',
    required: false,
    includeIfNull: false,
  )


  final String? auditId;





    @override
    bool operator ==(Object other) => identical(this, other) || other is PlatformPlan &&
      other.id == id &&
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
      other.systemProtected == systemProtected &&
      other.accountCount == accountCount &&
      other.quotas == quotas &&
      other.perMemberLimits == perMemberLimits &&
      other.aggregateTeamLimits == aggregateTeamLimits &&
      other.createdAt == createdAt &&
      other.updatedAt == updatedAt &&
      other.auditId == auditId;

    @override
    int get hashCode =>
        id.hashCode +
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
        systemProtected.hashCode +
        accountCount.hashCode +
        quotas.hashCode +
        perMemberLimits.hashCode +
        aggregateTeamLimits.hashCode +
        createdAt.hashCode +
        updatedAt.hashCode +
        auditId.hashCode;

  factory PlatformPlan.fromJson(Map<String, dynamic> json) => _$PlatformPlanFromJson(json);

  Map<String, dynamic> toJson() => _$PlatformPlanToJson(this);

  @override
  String toString() {
    return toJson().toString();
  }

}

