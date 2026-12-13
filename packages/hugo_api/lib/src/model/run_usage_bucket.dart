//
// AUTO-GENERATED FILE, DO NOT MODIFY!
//

// ignore_for_file: unused_element
import 'package:hugo_api/src/model/usage_token_counts.dart';
import 'package:copy_with_extension/copy_with_extension.dart';
import 'package:json_annotation/json_annotation.dart';

part 'run_usage_bucket.g.dart';


@CopyWith()
@JsonSerializable(
  checked: true,
  createToJson: true,
  disallowUnrecognizedKeys: false,
  explicitToJson: true,
)
class RunUsageBucket {
  /// Returns a new [RunUsageBucket] instance.
  RunUsageBucket({

    required  this.eventCount,

    required  this.tokens,

     this.seconds,

     this.bytes,

    required  this.providerCostMicros,

    required  this.markupMicros,

    required  this.billedCostMicros,

    required  this.estimatedProviderCostMicros,
  });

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



  @JsonKey(
    
    name: r'seconds',
    required: false,
    includeIfNull: false,
  )


  final int? seconds;



  @JsonKey(
    
    name: r'bytes',
    required: false,
    includeIfNull: false,
  )


  final int? bytes;



  @JsonKey(
    
    name: r'provider_cost_micros',
    required: true,
    includeIfNull: false,
  )


  final int providerCostMicros;



  @JsonKey(
    
    name: r'markup_micros',
    required: true,
    includeIfNull: false,
  )


  final int markupMicros;



  @JsonKey(
    
    name: r'billed_cost_micros',
    required: true,
    includeIfNull: false,
  )


  final int billedCostMicros;



  @JsonKey(
    
    name: r'estimated_provider_cost_micros',
    required: true,
    includeIfNull: false,
  )


  final int estimatedProviderCostMicros;





    @override
    bool operator ==(Object other) => identical(this, other) || other is RunUsageBucket &&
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
        eventCount.hashCode +
        tokens.hashCode +
        seconds.hashCode +
        bytes.hashCode +
        providerCostMicros.hashCode +
        markupMicros.hashCode +
        billedCostMicros.hashCode +
        estimatedProviderCostMicros.hashCode;

  factory RunUsageBucket.fromJson(Map<String, dynamic> json) => _$RunUsageBucketFromJson(json);

  Map<String, dynamic> toJson() => _$RunUsageBucketToJson(this);

  @override
  String toString() {
    return toJson().toString();
  }

}

