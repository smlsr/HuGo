//
// AUTO-GENERATED FILE, DO NOT MODIFY!
//

// ignore_for_file: unused_element
import 'package:copy_with_extension/copy_with_extension.dart';
import 'package:json_annotation/json_annotation.dart';

part 'entitlement_member_usage_summary.g.dart';


@CopyWith()
@JsonSerializable(
  checked: true,
  createToJson: true,
  disallowUnrecognizedKeys: false,
  explicitToJson: true,
)
class EntitlementMemberUsageSummary {
  /// Returns a new [EntitlementMemberUsageSummary] instance.
  EntitlementMemberUsageSummary({

    required  this.userId,

    required  this.displayName,

    required  this.email,

    required  this.role,

    required  this.tokens,

    required  this.costCents,

    required  this.runs,

    required  this.bots,

    required  this.companions,

    required  this.tokenUtilizationPct,

    required  this.spendUtilizationPct,
  });

  @JsonKey(
    
    name: r'user_id',
    required: true,
    includeIfNull: false,
  )


  final String userId;



  @JsonKey(
    
    name: r'display_name',
    required: true,
    includeIfNull: false,
  )


  final String displayName;



  @JsonKey(
    
    name: r'email',
    required: true,
    includeIfNull: false,
  )


  final String email;



  @JsonKey(
    
    name: r'role',
    required: true,
    includeIfNull: false,
  )


  final String role;



          // minimum: 0
  @JsonKey(
    
    name: r'tokens',
    required: true,
    includeIfNull: false,
  )


  final int tokens;



          // minimum: 0
  @JsonKey(
    
    name: r'cost_cents',
    required: true,
    includeIfNull: false,
  )


  final int costCents;



          // minimum: 0
  @JsonKey(
    
    name: r'runs',
    required: true,
    includeIfNull: false,
  )


  final int runs;



          // minimum: 0
  @JsonKey(
    
    name: r'bots',
    required: true,
    includeIfNull: false,
  )


  final int bots;



          // minimum: 0
  @JsonKey(
    
    name: r'companions',
    required: true,
    includeIfNull: false,
  )


  final int companions;



          // minimum: 0
  @JsonKey(
    
    name: r'token_utilization_pct',
    required: true,
    includeIfNull: false,
  )


  final int tokenUtilizationPct;



          // minimum: 0
  @JsonKey(
    
    name: r'spend_utilization_pct',
    required: true,
    includeIfNull: false,
  )


  final int spendUtilizationPct;





    @override
    bool operator ==(Object other) => identical(this, other) || other is EntitlementMemberUsageSummary &&
      other.userId == userId &&
      other.displayName == displayName &&
      other.email == email &&
      other.role == role &&
      other.tokens == tokens &&
      other.costCents == costCents &&
      other.runs == runs &&
      other.bots == bots &&
      other.companions == companions &&
      other.tokenUtilizationPct == tokenUtilizationPct &&
      other.spendUtilizationPct == spendUtilizationPct;

    @override
    int get hashCode =>
        userId.hashCode +
        displayName.hashCode +
        email.hashCode +
        role.hashCode +
        tokens.hashCode +
        costCents.hashCode +
        runs.hashCode +
        bots.hashCode +
        companions.hashCode +
        tokenUtilizationPct.hashCode +
        spendUtilizationPct.hashCode;

  factory EntitlementMemberUsageSummary.fromJson(Map<String, dynamic> json) => _$EntitlementMemberUsageSummaryFromJson(json);

  Map<String, dynamic> toJson() => _$EntitlementMemberUsageSummaryToJson(this);

  @override
  String toString() {
    return toJson().toString();
  }

}

