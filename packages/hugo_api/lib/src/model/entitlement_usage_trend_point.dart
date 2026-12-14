//
// AUTO-GENERATED FILE, DO NOT MODIFY!
//

// ignore_for_file: unused_element
import 'package:copy_with_extension/copy_with_extension.dart';
import 'package:json_annotation/json_annotation.dart';

part 'entitlement_usage_trend_point.g.dart';


@CopyWith()
@JsonSerializable(
  checked: true,
  createToJson: true,
  disallowUnrecognizedKeys: false,
  explicitToJson: true,
)
class EntitlementUsageTrendPoint {
  /// Returns a new [EntitlementUsageTrendPoint] instance.
  EntitlementUsageTrendPoint({

    required  this.date,

    required  this.tokens,

    required  this.costCents,

    required  this.runs,

    required  this.activeMembers,
  });

  @JsonKey(
    
    name: r'date',
    required: true,
    includeIfNull: false,
  )


  final String date;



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
    
    name: r'active_members',
    required: true,
    includeIfNull: false,
  )


  final int activeMembers;





    @override
    bool operator ==(Object other) => identical(this, other) || other is EntitlementUsageTrendPoint &&
      other.date == date &&
      other.tokens == tokens &&
      other.costCents == costCents &&
      other.runs == runs &&
      other.activeMembers == activeMembers;

    @override
    int get hashCode =>
        date.hashCode +
        tokens.hashCode +
        costCents.hashCode +
        runs.hashCode +
        activeMembers.hashCode;

  factory EntitlementUsageTrendPoint.fromJson(Map<String, dynamic> json) => _$EntitlementUsageTrendPointFromJson(json);

  Map<String, dynamic> toJson() => _$EntitlementUsageTrendPointToJson(this);

  @override
  String toString() {
    return toJson().toString();
  }

}

