//
// AUTO-GENERATED FILE, DO NOT MODIFY!
//

// ignore_for_file: unused_element
import 'package:hugo_api/src/model/usage_token_counts.dart';
import 'package:copy_with_extension/copy_with_extension.dart';
import 'package:json_annotation/json_annotation.dart';

part 'usage_summary_group.g.dart';


@CopyWith()
@JsonSerializable(
  checked: true,
  createToJson: true,
  disallowUnrecognizedKeys: false,
  explicitToJson: true,
)
class UsageSummaryGroup {
  /// Returns a new [UsageSummaryGroup] instance.
  UsageSummaryGroup({

    required  this.key,

     this.hostedBy,

     this.billingMode,

    required  this.eventCount,

    required  this.tokens,

     this.seconds,

     this.bytes,

    required  this.providerCostMicros,

    required  this.markupMicros,

    required  this.billedCostMicros,

    required  this.estimatedProviderCostMicros,
  });

      /// Grouping key value (model, sku, call_kind, kind, provider, hosted_by, bot_id, run_id, or YYYY-MM-DD day).
  @JsonKey(
    
    name: r'key',
    required: true,
    includeIfNull: false,
  )


  final String key;



      /// Attribution source when grouping by `hosted_by` or when uniform across the bucket.
  @JsonKey(
    
    name: r'hosted_by',
    required: false,
    includeIfNull: false,
  )


  final String? hostedBy;



      /// Canonical alias of `hosted_by`.
  @JsonKey(
    
    name: r'billing_mode',
    required: false,
    includeIfNull: false,
  )


  final String? billingMode;



          // minimum: 0
  @JsonKey(
    
    name: r'event_count',
    required: true,
    includeIfNull: false,
  )


  final int eventCount;



  @JsonKey(
    
    name: r'tokens',
    required: true,
    includeIfNull: false,
  )


  final UsageTokenCounts tokens;



          // minimum: 0
  @JsonKey(
    
    name: r'seconds',
    required: false,
    includeIfNull: false,
  )


  final int? seconds;



          // minimum: 0
  @JsonKey(
    
    name: r'bytes',
    required: false,
    includeIfNull: false,
  )


  final int? bytes;



          // minimum: 0
  @JsonKey(
    
    name: r'provider_cost_micros',
    required: true,
    includeIfNull: false,
  )


  final int providerCostMicros;



          // minimum: 0
  @JsonKey(
    
    name: r'markup_micros',
    required: true,
    includeIfNull: false,
  )


  final int markupMicros;



          // minimum: 0
  @JsonKey(
    
    name: r'billed_cost_micros',
    required: true,
    includeIfNull: false,
  )


  final int billedCostMicros;



          // minimum: 0
  @JsonKey(
    
    name: r'estimated_provider_cost_micros',
    required: true,
    includeIfNull: false,
  )


  final int estimatedProviderCostMicros;





    @override
    bool operator ==(Object other) => identical(this, other) || other is UsageSummaryGroup &&
      other.key == key &&
      other.hostedBy == hostedBy &&
      other.billingMode == billingMode &&
      other.eventCount == eventCount &&
      other.tokens == tokens &&
      other.seconds == seconds &&
      other.bytes == bytes &&
      other.providerCostMicros == providerCostMicros &&
      other.markupMicros == markupMicros &&
      other.billedCostMicros == billedCostMicros &&
      other.estimatedProviderCostMicros == estimatedProviderCostMicros;

    @override
    int get hashCode =>
        key.hashCode +
        hostedBy.hashCode +
        billingMode.hashCode +
        eventCount.hashCode +
        tokens.hashCode +
        seconds.hashCode +
        bytes.hashCode +
        providerCostMicros.hashCode +
        markupMicros.hashCode +
        billedCostMicros.hashCode +
        estimatedProviderCostMicros.hashCode;

  factory UsageSummaryGroup.fromJson(Map<String, dynamic> json) => _$UsageSummaryGroupFromJson(json);

  Map<String, dynamic> toJson() => _$UsageSummaryGroupToJson(this);

  @override
  String toString() {
    return toJson().toString();
  }

}

