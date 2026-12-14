//
// AUTO-GENERATED FILE, DO NOT MODIFY!
//

// ignore_for_file: unused_element
import 'package:hugo_api/src/model/entitlement_override_entry.dart';
import 'package:hugo_api/src/model/member_allocation.dart';
import 'package:hugo_api/src/model/per_member_limits.dart';
import 'package:hugo_api/src/model/entitlement_limits.dart';
import 'package:hugo_api/src/model/entitlement_usage.dart';
import 'package:hugo_api/src/model/aggregate_team_limits.dart';
import 'package:copy_with_extension/copy_with_extension.dart';
import 'package:json_annotation/json_annotation.dart';

part 'entitlements.g.dart';


@CopyWith()
@JsonSerializable(
  checked: true,
  createToJson: true,
  disallowUnrecognizedKeys: false,
  explicitToJson: true,
)
class Entitlements {
  /// Returns a new [Entitlements] instance.
  Entitlements({

    required  this.accountId,

    required  this.planId,

    required  this.planName,

    required  this.limits,

    required  this.planDefaults,

    required  this.usage,

    required  this.overrides,

    required  this.memberAllocations,

     this.priceMonthlyCents,

     this.currency,

     this.perMemberLimits,

     this.aggregateTeamLimits,
  });

      /// Canonical tenant account ULID.
  @JsonKey(
    
    name: r'account_id',
    required: true,
    includeIfNull: false,
  )


  final String accountId;



      /// Account subscription plan identifier (e.g. `free`, `pro`, `team`).
  @JsonKey(
    
    name: r'plan_id',
    required: true,
    includeIfNull: false,
  )


  final String planId;



      /// Human-readable subscription plan name.
  @JsonKey(
    
    name: r'plan_name',
    required: true,
    includeIfNull: false,
  )


  final String planName;



  @JsonKey(
    
    name: r'limits',
    required: true,
    includeIfNull: false,
  )


  final EntitlementLimits limits;



  @JsonKey(
    
    name: r'plan_defaults',
    required: true,
    includeIfNull: false,
  )


  final EntitlementLimits planDefaults;



  @JsonKey(
    
    name: r'usage',
    required: true,
    includeIfNull: false,
  )


  final EntitlementUsage usage;



      /// Active operator entitlement overrides ordered deterministically by `key`.
  @JsonKey(
    
    name: r'overrides',
    required: true,
    includeIfNull: false,
  )


  final List<EntitlementOverrideEntry> overrides;



      /// Organization per-member sub-allocations ordered deterministically by `user_id`.
  @JsonKey(
    
    name: r'member_allocations',
    required: true,
    includeIfNull: false,
  )


  final List<MemberAllocation> memberAllocations;



      /// Monthly plan subscription price in cents ($$/mo, CR-035).
          // minimum: 0
  @JsonKey(
    
    name: r'price_monthly_cents',
    required: false,
    includeIfNull: false,
  )


  final int? priceMonthlyCents;



      /// ISO 4217 currency code for plan pricing (e.g. `usd`).
  @JsonKey(
    
    name: r'currency',
    required: false,
    includeIfNull: false,
  )


  final String? currency;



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





    @override
    bool operator ==(Object other) => identical(this, other) || other is Entitlements &&
      other.accountId == accountId &&
      other.planId == planId &&
      other.planName == planName &&
      other.limits == limits &&
      other.planDefaults == planDefaults &&
      other.usage == usage &&
      other.overrides == overrides &&
      other.memberAllocations == memberAllocations &&
      other.priceMonthlyCents == priceMonthlyCents &&
      other.currency == currency &&
      other.perMemberLimits == perMemberLimits &&
      other.aggregateTeamLimits == aggregateTeamLimits;

    @override
    int get hashCode =>
        accountId.hashCode +
        planId.hashCode +
        planName.hashCode +
        limits.hashCode +
        planDefaults.hashCode +
        usage.hashCode +
        overrides.hashCode +
        memberAllocations.hashCode +
        priceMonthlyCents.hashCode +
        currency.hashCode +
        perMemberLimits.hashCode +
        aggregateTeamLimits.hashCode;

  factory Entitlements.fromJson(Map<String, dynamic> json) => _$EntitlementsFromJson(json);

  Map<String, dynamic> toJson() => _$EntitlementsToJson(this);

  @override
  String toString() {
    return toJson().toString();
  }

}

