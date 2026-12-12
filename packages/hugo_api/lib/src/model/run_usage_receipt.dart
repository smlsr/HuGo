//
// AUTO-GENERATED FILE, DO NOT MODIFY!
//

// ignore_for_file: unused_element
import 'package:hugo_api/src/model/usage_token_counts.dart';
import 'package:hugo_api/src/model/run_usage_bucket.dart';
import 'package:hugo_api/src/model/run_usage_item.dart';
import 'package:copy_with_extension/copy_with_extension.dart';
import 'package:json_annotation/json_annotation.dart';

part 'run_usage_receipt.g.dart';


@CopyWith()
@JsonSerializable(
  checked: true,
  createToJson: true,
  disallowUnrecognizedKeys: false,
  explicitToJson: true,
)
class RunUsageReceipt {
  /// Returns a new [RunUsageReceipt] instance.
  RunUsageReceipt({

    required  this.runId,

    required  this.cloudBilled,

    required  this.byok,

    required  this.local,

    required  this.platformIncluded,

    required  this.byCallKind,

    required  this.totalEvents,

    required  this.totalTokens,

    required  this.totalBilledMicros,

    required  this.totalEstimatedProviderMicros,

    required  this.items,
  });

  @JsonKey(
    
    name: r'run_id',
    required: true,
    includeIfNull: false,
  )


  final String runId;



  @JsonKey(
    
    name: r'cloud_billed',
    required: true,
    includeIfNull: false,
  )


  final RunUsageBucket cloudBilled;



  @JsonKey(
    
    name: r'byok',
    required: true,
    includeIfNull: false,
  )


  final RunUsageBucket byok;



  @JsonKey(
    
    name: r'local',
    required: true,
    includeIfNull: false,
  )


  final RunUsageBucket local;



  @JsonKey(
    
    name: r'platform_included',
    required: true,
    includeIfNull: false,
  )


  final RunUsageBucket platformIncluded;



  @JsonKey(
    
    name: r'by_call_kind',
    required: true,
    includeIfNull: false,
  )


  final Map<String, RunUsageBucket> byCallKind;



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



  @JsonKey(
    
    name: r'total_billed_micros',
    required: true,
    includeIfNull: false,
  )


  final int totalBilledMicros;



  @JsonKey(
    
    name: r'total_estimated_provider_micros',
    required: true,
    includeIfNull: false,
  )


  final int totalEstimatedProviderMicros;



  @JsonKey(
    
    name: r'items',
    required: true,
    includeIfNull: false,
  )


  final List<RunUsageItem> items;





    @override
    bool operator ==(Object other) => identical(this, other) || other is RunUsageReceipt &&
      other.runId == runId &&
      other.cloudBilled == cloudBilled &&
      other.byok == byok &&
      other.local == local &&
      other.platformIncluded == platformIncluded &&
      other.byCallKind == byCallKind &&
      other.totalEvents == totalEvents &&
      other.totalTokens == totalTokens &&
      other.totalBilledMicros == totalBilledMicros &&
      other.totalEstimatedProviderMicros == totalEstimatedProviderMicros &&
      other.items == items;

    @override
    int get hashCode =>
        runId.hashCode +
        cloudBilled.hashCode +
        byok.hashCode +
        local.hashCode +
        platformIncluded.hashCode +
        byCallKind.hashCode +
        totalEvents.hashCode +
        totalTokens.hashCode +
        totalBilledMicros.hashCode +
        totalEstimatedProviderMicros.hashCode +
        items.hashCode;

  factory RunUsageReceipt.fromJson(Map<String, dynamic> json) => _$RunUsageReceiptFromJson(json);

  Map<String, dynamic> toJson() => _$RunUsageReceiptToJson(this);

  @override
  String toString() {
    return toJson().toString();
  }

}

