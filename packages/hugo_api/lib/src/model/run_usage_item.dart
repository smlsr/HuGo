//
// AUTO-GENERATED FILE, DO NOT MODIFY!
//

// ignore_for_file: unused_element
import 'package:hugo_api/src/model/usage_token_counts.dart';
import 'package:copy_with_extension/copy_with_extension.dart';
import 'package:json_annotation/json_annotation.dart';

part 'run_usage_item.g.dart';


@CopyWith()
@JsonSerializable(
  checked: true,
  createToJson: true,
  disallowUnrecognizedKeys: false,
  explicitToJson: true,
)
class RunUsageItem {
  /// Returns a new [RunUsageItem] instance.
  RunUsageItem({

    required  this.id,

    required  this.at,

    required  this.kind,

    required  this.callKind,

    required  this.hostedBy,

    required  this.billingMode,

    required  this.provider,

     this.model,

     this.modelRef,

     this.sku,

     this.unitKind,

     this.quantity,

     this.botId,

     this.conversationId,

     this.runId,

     this.rootRunId,

     this.stepIndex,

     this.selectionId,

    required  this.tokens,

     this.audioInputSeconds,

     this.audioOutputSeconds,

     this.imageCount,

     this.seconds,

     this.bytes,

    required  this.latencyMs,

    required  this.outcome,

    required  this.providerCostMicros,

    required  this.markupMicros,

    required  this.billedCostMicros,

    required  this.estimatedProviderCostMicros,

     this.rateCardVersion,
  });

  @JsonKey(
    
    name: r'id',
    required: true,
    includeIfNull: false,
  )


  final String id;



  @JsonKey(
    
    name: r'at',
    required: true,
    includeIfNull: false,
  )


  final DateTime at;



  @JsonKey(
    
    name: r'kind',
    required: true,
    includeIfNull: false,
  )


  final String kind;



  @JsonKey(
    
    name: r'call_kind',
    required: true,
    includeIfNull: false,
  )


  final String callKind;



      /// Billing attribution source (hugo_cloud, byok, local, or platform_included).
  @JsonKey(
    
    name: r'hosted_by',
    required: true,
    includeIfNull: false,
  )


  final String hostedBy;



      /// Canonical alias of hosted_by for run usage transparency.
  @JsonKey(
    
    name: r'billing_mode',
    required: true,
    includeIfNull: false,
  )


  final String billingMode;



  @JsonKey(
    
    name: r'provider',
    required: true,
    includeIfNull: false,
  )


  final String provider;



  @JsonKey(
    
    name: r'model',
    required: false,
    includeIfNull: false,
  )


  final String? model;



  @JsonKey(
    
    name: r'model_ref',
    required: false,
    includeIfNull: false,
  )


  final String? modelRef;



  @JsonKey(
    
    name: r'sku',
    required: false,
    includeIfNull: false,
  )


  final String? sku;



  @JsonKey(
    
    name: r'unit_kind',
    required: false,
    includeIfNull: false,
  )


  final String? unitKind;



  @JsonKey(
    
    name: r'quantity',
    required: false,
    includeIfNull: false,
  )


  final int? quantity;



  @JsonKey(
    
    name: r'bot_id',
    required: false,
    includeIfNull: false,
  )


  final String? botId;



  @JsonKey(
    
    name: r'conversation_id',
    required: false,
    includeIfNull: false,
  )


  final String? conversationId;



  @JsonKey(
    
    name: r'run_id',
    required: false,
    includeIfNull: false,
  )


  final String? runId;



  @JsonKey(
    
    name: r'root_run_id',
    required: false,
    includeIfNull: false,
  )


  final String? rootRunId;



  @JsonKey(
    
    name: r'step_index',
    required: false,
    includeIfNull: false,
  )


  final int? stepIndex;



  @JsonKey(
    
    name: r'selection_id',
    required: false,
    includeIfNull: false,
  )


  final String? selectionId;



  @JsonKey(
    
    name: r'tokens',
    required: true,
    includeIfNull: false,
  )


  final UsageTokenCounts tokens;



  @JsonKey(
    
    name: r'audio_input_seconds',
    required: false,
    includeIfNull: false,
  )


  final int? audioInputSeconds;



  @JsonKey(
    
    name: r'audio_output_seconds',
    required: false,
    includeIfNull: false,
  )


  final int? audioOutputSeconds;



  @JsonKey(
    
    name: r'image_count',
    required: false,
    includeIfNull: false,
  )


  final int? imageCount;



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
    
    name: r'latency_ms',
    required: true,
    includeIfNull: false,
  )


  final int latencyMs;



  @JsonKey(
    
    name: r'outcome',
    required: true,
    includeIfNull: false,
  )


  final String outcome;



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



  @JsonKey(
    
    name: r'rate_card_version',
    required: false,
    includeIfNull: false,
  )


  final String? rateCardVersion;





    @override
    bool operator ==(Object other) => identical(this, other) || other is RunUsageItem &&
      other.id == id &&
      other.at == at &&
      other.kind == kind &&
      other.callKind == callKind &&
      other.hostedBy == hostedBy &&
      other.billingMode == billingMode &&
      other.provider == provider &&
      other.model == model &&
      other.modelRef == modelRef &&
      other.sku == sku &&
      other.unitKind == unitKind &&
      other.quantity == quantity &&
      other.botId == botId &&
      other.conversationId == conversationId &&
      other.runId == runId &&
      other.rootRunId == rootRunId &&
      other.stepIndex == stepIndex &&
      other.selectionId == selectionId &&
      other.tokens == tokens &&
      other.audioInputSeconds == audioInputSeconds &&
      other.audioOutputSeconds == audioOutputSeconds &&
      other.imageCount == imageCount &&
      other.seconds == seconds &&
      other.bytes == bytes &&
      other.latencyMs == latencyMs &&
      other.outcome == outcome &&
      other.providerCostMicros == providerCostMicros &&
      other.markupMicros == markupMicros &&
      other.billedCostMicros == billedCostMicros &&
      other.estimatedProviderCostMicros == estimatedProviderCostMicros &&
      other.rateCardVersion == rateCardVersion;

    @override
    int get hashCode =>
        id.hashCode +
        at.hashCode +
        kind.hashCode +
        callKind.hashCode +
        hostedBy.hashCode +
        billingMode.hashCode +
        provider.hashCode +
        model.hashCode +
        modelRef.hashCode +
        sku.hashCode +
        unitKind.hashCode +
        quantity.hashCode +
        botId.hashCode +
        conversationId.hashCode +
        runId.hashCode +
        rootRunId.hashCode +
        stepIndex.hashCode +
        selectionId.hashCode +
        tokens.hashCode +
        audioInputSeconds.hashCode +
        audioOutputSeconds.hashCode +
        imageCount.hashCode +
        seconds.hashCode +
        bytes.hashCode +
        latencyMs.hashCode +
        outcome.hashCode +
        providerCostMicros.hashCode +
        markupMicros.hashCode +
        billedCostMicros.hashCode +
        estimatedProviderCostMicros.hashCode +
        rateCardVersion.hashCode;

  factory RunUsageItem.fromJson(Map<String, dynamic> json) => _$RunUsageItemFromJson(json);

  Map<String, dynamic> toJson() => _$RunUsageItemToJson(this);

  @override
  String toString() {
    return toJson().toString();
  }

}

