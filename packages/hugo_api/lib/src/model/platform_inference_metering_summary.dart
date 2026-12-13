//
// AUTO-GENERATED FILE, DO NOT MODIFY!
//

// ignore_for_file: unused_element
import 'package:copy_with_extension/copy_with_extension.dart';
import 'package:json_annotation/json_annotation.dart';

part 'platform_inference_metering_summary.g.dart';


@CopyWith()
@JsonSerializable(
  checked: true,
  createToJson: true,
  disallowUnrecognizedKeys: false,
  explicitToJson: true,
)
class PlatformInferenceMeteringSummary {
  /// Returns a new [PlatformInferenceMeteringSummary] instance.
  PlatformInferenceMeteringSummary({

    required  this.periodDays,

    required  this.totalRequests,

    required  this.totalInputTokens,

    required  this.totalOutputTokens,

    required  this.totalCostMicros,

    required  this.activeOrgAccounts,
  });

  @JsonKey(
    
    name: r'period_days',
    required: true,
    includeIfNull: false,
  )


  final int periodDays;



  @JsonKey(
    
    name: r'total_requests',
    required: true,
    includeIfNull: false,
  )


  final int totalRequests;



  @JsonKey(
    
    name: r'total_input_tokens',
    required: true,
    includeIfNull: false,
  )


  final int totalInputTokens;



  @JsonKey(
    
    name: r'total_output_tokens',
    required: true,
    includeIfNull: false,
  )


  final int totalOutputTokens;



  @JsonKey(
    
    name: r'total_cost_micros',
    required: true,
    includeIfNull: false,
  )


  final int totalCostMicros;



  @JsonKey(
    
    name: r'active_org_accounts',
    required: true,
    includeIfNull: false,
  )


  final int activeOrgAccounts;





    @override
    bool operator ==(Object other) => identical(this, other) || other is PlatformInferenceMeteringSummary &&
      other.periodDays == periodDays &&
      other.totalRequests == totalRequests &&
      other.totalInputTokens == totalInputTokens &&
      other.totalOutputTokens == totalOutputTokens &&
      other.totalCostMicros == totalCostMicros &&
      other.activeOrgAccounts == activeOrgAccounts;

    @override
    int get hashCode =>
        periodDays.hashCode +
        totalRequests.hashCode +
        totalInputTokens.hashCode +
        totalOutputTokens.hashCode +
        totalCostMicros.hashCode +
        activeOrgAccounts.hashCode;

  factory PlatformInferenceMeteringSummary.fromJson(Map<String, dynamic> json) => _$PlatformInferenceMeteringSummaryFromJson(json);

  Map<String, dynamic> toJson() => _$PlatformInferenceMeteringSummaryToJson(this);

  @override
  String toString() {
    return toJson().toString();
  }

}

