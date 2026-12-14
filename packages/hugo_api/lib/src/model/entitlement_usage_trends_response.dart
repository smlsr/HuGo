//
// AUTO-GENERATED FILE, DO NOT MODIFY!
//

// ignore_for_file: unused_element
import 'package:hugo_api/src/model/entitlement_member_usage_summary.dart';
import 'package:hugo_api/src/model/entitlement_usage_trend_point.dart';
import 'package:copy_with_extension/copy_with_extension.dart';
import 'package:json_annotation/json_annotation.dart';

part 'entitlement_usage_trends_response.g.dart';


@CopyWith()
@JsonSerializable(
  checked: true,
  createToJson: true,
  disallowUnrecognizedKeys: false,
  explicitToJson: true,
)
class EntitlementUsageTrendsResponse {
  /// Returns a new [EntitlementUsageTrendsResponse] instance.
  EntitlementUsageTrendsResponse({

    required  this.accountId,

    required  this.period,

    required  this.windowDays,

    required  this.currentTokens,

    required  this.previousTokens,

    required  this.tokensTrendPct,

    required  this.currentCostCents,

    required  this.previousCostCents,

    required  this.costTrendPct,

    required  this.currentRuns,

    required  this.previousRuns,

    required  this.runsTrendPct,

    required  this.daily,

    required  this.members,
  });

  @JsonKey(
    
    name: r'account_id',
    required: true,
    includeIfNull: false,
  )


  final String accountId;



  @JsonKey(
    
    name: r'period',
    required: true,
    includeIfNull: false,
  )


  final String period;



          // minimum: 7
          // maximum: 30
  @JsonKey(
    
    name: r'window_days',
    required: true,
    includeIfNull: false,
  )


  final int windowDays;



          // minimum: 0
  @JsonKey(
    
    name: r'current_tokens',
    required: true,
    includeIfNull: false,
  )


  final int currentTokens;



          // minimum: 0
  @JsonKey(
    
    name: r'previous_tokens',
    required: true,
    includeIfNull: false,
  )


  final int previousTokens;



  @JsonKey(
    
    name: r'tokens_trend_pct',
    required: true,
    includeIfNull: false,
  )


  final double tokensTrendPct;



          // minimum: 0
  @JsonKey(
    
    name: r'current_cost_cents',
    required: true,
    includeIfNull: false,
  )


  final int currentCostCents;



          // minimum: 0
  @JsonKey(
    
    name: r'previous_cost_cents',
    required: true,
    includeIfNull: false,
  )


  final int previousCostCents;



  @JsonKey(
    
    name: r'cost_trend_pct',
    required: true,
    includeIfNull: false,
  )


  final double costTrendPct;



          // minimum: 0
  @JsonKey(
    
    name: r'current_runs',
    required: true,
    includeIfNull: false,
  )


  final int currentRuns;



          // minimum: 0
  @JsonKey(
    
    name: r'previous_runs',
    required: true,
    includeIfNull: false,
  )


  final int previousRuns;



  @JsonKey(
    
    name: r'runs_trend_pct',
    required: true,
    includeIfNull: false,
  )


  final double runsTrendPct;



  @JsonKey(
    
    name: r'daily',
    required: true,
    includeIfNull: false,
  )


  final List<EntitlementUsageTrendPoint> daily;



  @JsonKey(
    
    name: r'members',
    required: true,
    includeIfNull: false,
  )


  final List<EntitlementMemberUsageSummary> members;





    @override
    bool operator ==(Object other) => identical(this, other) || other is EntitlementUsageTrendsResponse &&
      other.accountId == accountId &&
      other.period == period &&
      other.windowDays == windowDays &&
      other.currentTokens == currentTokens &&
      other.previousTokens == previousTokens &&
      other.tokensTrendPct == tokensTrendPct &&
      other.currentCostCents == currentCostCents &&
      other.previousCostCents == previousCostCents &&
      other.costTrendPct == costTrendPct &&
      other.currentRuns == currentRuns &&
      other.previousRuns == previousRuns &&
      other.runsTrendPct == runsTrendPct &&
      other.daily == daily &&
      other.members == members;

    @override
    int get hashCode =>
        accountId.hashCode +
        period.hashCode +
        windowDays.hashCode +
        currentTokens.hashCode +
        previousTokens.hashCode +
        tokensTrendPct.hashCode +
        currentCostCents.hashCode +
        previousCostCents.hashCode +
        costTrendPct.hashCode +
        currentRuns.hashCode +
        previousRuns.hashCode +
        runsTrendPct.hashCode +
        daily.hashCode +
        members.hashCode;

  factory EntitlementUsageTrendsResponse.fromJson(Map<String, dynamic> json) => _$EntitlementUsageTrendsResponseFromJson(json);

  Map<String, dynamic> toJson() => _$EntitlementUsageTrendsResponseToJson(this);

  @override
  String toString() {
    return toJson().toString();
  }

}

