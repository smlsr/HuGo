//
// AUTO-GENERATED FILE, DO NOT MODIFY!
//

// ignore_for_file: unused_element
import 'package:copy_with_extension/copy_with_extension.dart';
import 'package:json_annotation/json_annotation.dart';

part 'aggregate_team_limits.g.dart';


@CopyWith()
@JsonSerializable(
  checked: true,
  createToJson: true,
  disallowUnrecognizedKeys: false,
  explicitToJson: true,
)
class AggregateTeamLimits {
  /// Returns a new [AggregateTeamLimits] instance.
  AggregateTeamLimits({

    required  this.enabled,

    required  this.monthlyTokensLimit,

    required  this.maxSeats,

    required  this.maxBots,

    required  this.maxCompanions,

    required  this.maxConcurrentRuns,

    required  this.monthlySpendCentsLimit,
  });

  @JsonKey(
    
    name: r'enabled',
    required: true,
    includeIfNull: false,
  )


  final bool enabled;



      /// Aggregate monthly token allowance across the whole organization (0 means unlimited while enabled).
          // minimum: 0
  @JsonKey(
    
    name: r'monthly_tokens_limit',
    required: true,
    includeIfNull: false,
  )


  final int monthlyTokensLimit;



      /// Aggregate organization member seat cap (0 means unlimited while enabled).
          // minimum: 0
  @JsonKey(
    
    name: r'max_seats',
    required: true,
    includeIfNull: false,
  )


  final int maxSeats;



      /// Aggregate organization bot cap (0 means unlimited while enabled).
          // minimum: 0
  @JsonKey(
    
    name: r'max_bots',
    required: true,
    includeIfNull: false,
  )


  final int maxBots;



      /// Aggregate organization companion / bot server cap (0 means unlimited while enabled).
          // minimum: 0
  @JsonKey(
    
    name: r'max_companions',
    required: true,
    includeIfNull: false,
  )


  final int maxCompanions;



      /// Aggregate concurrent active runs cap across the organization (0 means unlimited while enabled).
          // minimum: 0
  @JsonKey(
    
    name: r'max_concurrent_runs',
    required: true,
    includeIfNull: false,
  )


  final int maxConcurrentRuns;



      /// Aggregate monthly cloud spend cap in cents across the organization (0 means unlimited while enabled).
          // minimum: 0
  @JsonKey(
    
    name: r'monthly_spend_cents_limit',
    required: true,
    includeIfNull: false,
  )


  final int monthlySpendCentsLimit;





    @override
    bool operator ==(Object other) => identical(this, other) || other is AggregateTeamLimits &&
      other.enabled == enabled &&
      other.monthlyTokensLimit == monthlyTokensLimit &&
      other.maxSeats == maxSeats &&
      other.maxBots == maxBots &&
      other.maxCompanions == maxCompanions &&
      other.maxConcurrentRuns == maxConcurrentRuns &&
      other.monthlySpendCentsLimit == monthlySpendCentsLimit;

    @override
    int get hashCode =>
        enabled.hashCode +
        monthlyTokensLimit.hashCode +
        maxSeats.hashCode +
        maxBots.hashCode +
        maxCompanions.hashCode +
        maxConcurrentRuns.hashCode +
        monthlySpendCentsLimit.hashCode;

  factory AggregateTeamLimits.fromJson(Map<String, dynamic> json) => _$AggregateTeamLimitsFromJson(json);

  Map<String, dynamic> toJson() => _$AggregateTeamLimitsToJson(this);

  @override
  String toString() {
    return toJson().toString();
  }

}

