//
// AUTO-GENERATED FILE, DO NOT MODIFY!
//

// ignore_for_file: unused_element
import 'package:hugo_api/src/model/usage_token_counts.dart';
import 'package:hugo_api/src/model/usage_summary_group.dart';
import 'package:copy_with_extension/copy_with_extension.dart';
import 'package:json_annotation/json_annotation.dart';

part 'usage_summary.g.dart';


@CopyWith()
@JsonSerializable(
  checked: true,
  createToJson: true,
  disallowUnrecognizedKeys: false,
  explicitToJson: true,
)
class UsageSummary {
  /// Returns a new [UsageSummary] instance.
  UsageSummary({

    required  this.groupBy,

     this.from,

     this.to,

    required  this.totalEvents,

    required  this.totalTokens,

     this.totalSeconds,

     this.totalBytes,

    required  this.totalProviderCostMicros,

    required  this.totalMarkupMicros,

    required  this.totalBilledMicros,

    required  this.totalEstimatedProviderMicros,

    required  this.cloudBilledMicros,

    required  this.byokEstimatedMicros,

    required  this.localEvents,

    required  this.groups,
  });

  @JsonKey(
    
    name: r'group_by',
    required: true,
    includeIfNull: false,
  )


  final UsageSummaryGroupByEnum groupBy;



  @JsonKey(
    
    name: r'from',
    required: false,
    includeIfNull: false,
  )


  final DateTime? from;



  @JsonKey(
    
    name: r'to',
    required: false,
    includeIfNull: false,
  )


  final DateTime? to;



          // minimum: 0
  @JsonKey(
    
    name: r'total_events',
    required: true,
    includeIfNull: false,
  )


  final int totalEvents;



  @JsonKey(
    
    name: r'total_tokens',
    required: true,
    includeIfNull: false,
  )


  final UsageTokenCounts totalTokens;



          // minimum: 0
  @JsonKey(
    
    name: r'total_seconds',
    required: false,
    includeIfNull: false,
  )


  final int? totalSeconds;



          // minimum: 0
  @JsonKey(
    
    name: r'total_bytes',
    required: false,
    includeIfNull: false,
  )


  final int? totalBytes;



          // minimum: 0
  @JsonKey(
    
    name: r'total_provider_cost_micros',
    required: true,
    includeIfNull: false,
  )


  final int totalProviderCostMicros;



          // minimum: 0
  @JsonKey(
    
    name: r'total_markup_micros',
    required: true,
    includeIfNull: false,
  )


  final int totalMarkupMicros;



          // minimum: 0
  @JsonKey(
    
    name: r'total_billed_micros',
    required: true,
    includeIfNull: false,
  )


  final int totalBilledMicros;



          // minimum: 0
  @JsonKey(
    
    name: r'total_estimated_provider_micros',
    required: true,
    includeIfNull: false,
  )


  final int totalEstimatedProviderMicros;



      /// Total HUGO Cloud (`hosted_by=hugo_cloud`) billed cost in micro-dollars.
          // minimum: 0
  @JsonKey(
    
    name: r'cloud_billed_micros',
    required: true,
    includeIfNull: false,
  )


  final int cloudBilledMicros;



      /// Total BYOK (`hosted_by=byok`) reference estimated provider cost in micro-dollars (never billed by HUGO Cloud).
          // minimum: 0
  @JsonKey(
    
    name: r'byok_estimated_micros',
    required: true,
    includeIfNull: false,
  )


  final int byokEstimatedMicros;



      /// Total local (`hosted_by=local`) usage event count ($0 cloud charge).
          // minimum: 0
  @JsonKey(
    
    name: r'local_events',
    required: true,
    includeIfNull: false,
  )


  final int localEvents;



  @JsonKey(
    
    name: r'groups',
    required: true,
    includeIfNull: false,
  )


  final List<UsageSummaryGroup> groups;





    @override
    bool operator ==(Object other) => identical(this, other) || other is UsageSummary &&
      other.groupBy == groupBy &&
      other.from == from &&
      other.to == to &&
      other.totalEvents == totalEvents &&
      other.totalTokens == totalTokens &&
      other.totalSeconds == totalSeconds &&
      other.totalBytes == totalBytes &&
      other.totalProviderCostMicros == totalProviderCostMicros &&
      other.totalMarkupMicros == totalMarkupMicros &&
      other.totalBilledMicros == totalBilledMicros &&
      other.totalEstimatedProviderMicros == totalEstimatedProviderMicros &&
      other.cloudBilledMicros == cloudBilledMicros &&
      other.byokEstimatedMicros == byokEstimatedMicros &&
      other.localEvents == localEvents &&
      other.groups == groups;

    @override
    int get hashCode =>
        groupBy.hashCode +
        from.hashCode +
        to.hashCode +
        totalEvents.hashCode +
        totalTokens.hashCode +
        totalSeconds.hashCode +
        totalBytes.hashCode +
        totalProviderCostMicros.hashCode +
        totalMarkupMicros.hashCode +
        totalBilledMicros.hashCode +
        totalEstimatedProviderMicros.hashCode +
        cloudBilledMicros.hashCode +
        byokEstimatedMicros.hashCode +
        localEvents.hashCode +
        groups.hashCode;

  factory UsageSummary.fromJson(Map<String, dynamic> json) => _$UsageSummaryFromJson(json);

  Map<String, dynamic> toJson() => _$UsageSummaryToJson(this);

  @override
  String toString() {
    return toJson().toString();
  }

}

enum UsageSummaryGroupByEnum {
@JsonValue(r'model')
model(r'model'),
@JsonValue(r'sku')
sku(r'sku'),
@JsonValue(r'call_kind')
callKind(r'call_kind'),
@JsonValue(r'kind')
kind(r'kind'),
@JsonValue(r'provider')
provider(r'provider'),
@JsonValue(r'hosted_by')
hostedBy(r'hosted_by'),
@JsonValue(r'bot')
bot(r'bot'),
@JsonValue(r'run')
run(r'run'),
@JsonValue(r'day')
day(r'day');

const UsageSummaryGroupByEnum(this.value);

final String value;

@override
String toString() => value;
}


