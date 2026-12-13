//
// AUTO-GENERATED FILE, DO NOT MODIFY!
//

// ignore_for_file: unused_element
import 'package:copy_with_extension/copy_with_extension.dart';
import 'package:json_annotation/json_annotation.dart';

part 'inference_model.g.dart';


@CopyWith()
@JsonSerializable(
  checked: true,
  createToJson: true,
  disallowUnrecognizedKeys: false,
  explicitToJson: true,
)
class InferenceModel {
  /// Returns a new [InferenceModel] instance.
  InferenceModel({

    required  this.id,

    required  this.displayName,

    required  this.provider,

     this.upstreamModel,

     this.contextWindow,

     this.vision,

     this.toolCalls,

     this.structuredOutputs,

     this.reasoningEffort,

     this.supportsReasoningEffort,

     this.inputPerMtokMicros,

     this.outputPerMtokMicros,

     this.cacheReadPerMtokMicros,

     this.cacheWritePerMtokMicros,

     this.reasoningPerMtokMicros,

     this.embeddingPerMtokMicros,

     this.inputPerMtok,

     this.outputPerMtok,

     this.aliases,

     this.costTier,

     this.routerEligible,

     this.skuKind,

     this.rateCardVersion,

     this.enabled,
  });

      /// Logical HUGO model ID (`hugo/fast`, `hugo/smart`) or pinned `<provider>/<model>` ID.
  @JsonKey(
    
    name: r'id',
    required: true,
    includeIfNull: false,
  )


  final String id;



      /// Human-readable display name shown in clients and pickers.
  @JsonKey(
    
    name: r'display_name',
    required: true,
    includeIfNull: false,
  )


  final String displayName;



      /// Logical namespace (`hugo`) or upstream inference provider (including `xai` per CR-008).
  @JsonKey(
    
    name: r'provider',
    required: true,
    includeIfNull: false,
  )


  final InferenceModelProviderEnum provider;



      /// Canonical upstream `<provider>/<model>` routed via Bifrost.
  @JsonKey(
    
    name: r'upstream_model',
    required: false,
    includeIfNull: false,
  )


  final String? upstreamModel;



      /// Maximum context window size in tokens.
          // minimum: 1
  @JsonKey(
    
    name: r'context_window',
    required: false,
    includeIfNull: false,
  )


  final int? contextWindow;



      /// Whether the model supports image inputs.
  @JsonKey(
    
    name: r'vision',
    required: false,
    includeIfNull: false,
  )


  final bool? vision;



      /// Whether the model supports function/tool calls.
  @JsonKey(
    
    name: r'tool_calls',
    required: false,
    includeIfNull: false,
  )


  final bool? toolCalls;



      /// Whether the model supports JSON schema structured outputs.
  @JsonKey(
    
    name: r'structured_outputs',
    required: false,
    includeIfNull: false,
  )


  final bool? structuredOutputs;



      /// Whether the model accepts the `reasoning_effort` parameter (CR-008).
  @JsonKey(
    
    name: r'reasoning_effort',
    required: false,
    includeIfNull: false,
  )


  final bool? reasoningEffort;



      /// CR-010 mirror of `reasoning_effort` from `price_list.supports_reasoning_effort`.
  @JsonKey(
    
    name: r'supports_reasoning_effort',
    required: false,
    includeIfNull: false,
  )


  final bool? supportsReasoningEffort;



      /// Input token price in micro-dollars per 1M tokens (`1,000,000 = $1.00 USD`).
          // minimum: 0
  @JsonKey(
    
    name: r'input_per_mtok_micros',
    required: false,
    includeIfNull: false,
  )


  final int? inputPerMtokMicros;



      /// Output token price in micro-dollars per 1M tokens (`1,000,000 = $1.00 USD`).
          // minimum: 0
  @JsonKey(
    
    name: r'output_per_mtok_micros',
    required: false,
    includeIfNull: false,
  )


  final int? outputPerMtokMicros;



      /// Cache-read input price in micro-dollars per 1M tokens (CR-012).
          // minimum: 0
  @JsonKey(
    
    name: r'cache_read_per_mtok_micros',
    required: false,
    includeIfNull: false,
  )


  final int? cacheReadPerMtokMicros;



      /// Cache-write input price in micro-dollars per 1M tokens (CR-012).
          // minimum: 0
  @JsonKey(
    
    name: r'cache_write_per_mtok_micros',
    required: false,
    includeIfNull: false,
  )


  final int? cacheWritePerMtokMicros;



      /// Reasoning output token price in micro-dollars per 1M tokens (CR-012).
          // minimum: 0
  @JsonKey(
    
    name: r'reasoning_per_mtok_micros',
    required: false,
    includeIfNull: false,
  )


  final int? reasoningPerMtokMicros;



      /// Embedding token price in micro-dollars per 1M tokens (CR-012).
          // minimum: 0
  @JsonKey(
    
    name: r'embedding_per_mtok_micros',
    required: false,
    includeIfNull: false,
  )


  final int? embeddingPerMtokMicros;



      /// Input token price in USD per 1M tokens (`input_per_mtok_micros / 1_000_000`).
          // minimum: 0
  @JsonKey(
    
    name: r'input_per_mtok',
    required: false,
    includeIfNull: false,
  )


  final num? inputPerMtok;



      /// Output token price in USD per 1M tokens (`output_per_mtok_micros / 1_000_000`).
          // minimum: 0
  @JsonKey(
    
    name: r'output_per_mtok',
    required: false,
    includeIfNull: false,
  )


  final num? outputPerMtok;



      /// CR-010 logical aliases resolving to this model.
  @JsonKey(
    
    name: r'aliases',
    required: false,
    includeIfNull: false,
  )


  final List<String>? aliases;



      /// CR-010 catalog cost tier for routing and policy evaluation.
  @JsonKey(
    
    name: r'cost_tier',
    required: false,
    includeIfNull: false,
  )


  final InferenceModelCostTierEnum? costTier;



      /// CR-010 flag indicating whether the model router may select this model.
  @JsonKey(
    
    name: r'router_eligible',
    required: false,
    includeIfNull: false,
  )


  final bool? routerEligible;



      /// CR-012 rate-card SKU kind.
  @JsonKey(
    
    name: r'sku_kind',
    required: false,
    includeIfNull: false,
  )


  final InferenceModelSkuKindEnum? skuKind;



      /// CR-012 rate-card version identifier.
  @JsonKey(
    
    name: r'rate_card_version',
    required: false,
    includeIfNull: false,
  )


  final String? rateCardVersion;



      /// Whether this catalog entry is currently enabled.
  @JsonKey(
    
    name: r'enabled',
    required: false,
    includeIfNull: false,
  )


  final bool? enabled;





    @override
    bool operator ==(Object other) => identical(this, other) || other is InferenceModel &&
      other.id == id &&
      other.displayName == displayName &&
      other.provider == provider &&
      other.upstreamModel == upstreamModel &&
      other.contextWindow == contextWindow &&
      other.vision == vision &&
      other.toolCalls == toolCalls &&
      other.structuredOutputs == structuredOutputs &&
      other.reasoningEffort == reasoningEffort &&
      other.supportsReasoningEffort == supportsReasoningEffort &&
      other.inputPerMtokMicros == inputPerMtokMicros &&
      other.outputPerMtokMicros == outputPerMtokMicros &&
      other.cacheReadPerMtokMicros == cacheReadPerMtokMicros &&
      other.cacheWritePerMtokMicros == cacheWritePerMtokMicros &&
      other.reasoningPerMtokMicros == reasoningPerMtokMicros &&
      other.embeddingPerMtokMicros == embeddingPerMtokMicros &&
      other.inputPerMtok == inputPerMtok &&
      other.outputPerMtok == outputPerMtok &&
      other.aliases == aliases &&
      other.costTier == costTier &&
      other.routerEligible == routerEligible &&
      other.skuKind == skuKind &&
      other.rateCardVersion == rateCardVersion &&
      other.enabled == enabled;

    @override
    int get hashCode =>
        id.hashCode +
        displayName.hashCode +
        provider.hashCode +
        upstreamModel.hashCode +
        contextWindow.hashCode +
        vision.hashCode +
        toolCalls.hashCode +
        structuredOutputs.hashCode +
        reasoningEffort.hashCode +
        supportsReasoningEffort.hashCode +
        inputPerMtokMicros.hashCode +
        outputPerMtokMicros.hashCode +
        cacheReadPerMtokMicros.hashCode +
        cacheWritePerMtokMicros.hashCode +
        reasoningPerMtokMicros.hashCode +
        embeddingPerMtokMicros.hashCode +
        inputPerMtok.hashCode +
        outputPerMtok.hashCode +
        aliases.hashCode +
        costTier.hashCode +
        routerEligible.hashCode +
        skuKind.hashCode +
        rateCardVersion.hashCode +
        enabled.hashCode;

  factory InferenceModel.fromJson(Map<String, dynamic> json) => _$InferenceModelFromJson(json);

  Map<String, dynamic> toJson() => _$InferenceModelToJson(this);

  @override
  String toString() {
    return toJson().toString();
  }

}

/// Logical namespace (`hugo`) or upstream inference provider (including `xai` per CR-008).
enum InferenceModelProviderEnum {
@JsonValue(r'hugo')
hugo(r'hugo'),
@JsonValue(r'openai')
openai(r'openai'),
@JsonValue(r'anthropic')
anthropic(r'anthropic'),
@JsonValue(r'google')
google(r'google'),
@JsonValue(r'vertex')
vertex(r'vertex'),
@JsonValue(r'xai')
xai(r'xai'),
@JsonValue(r'compat')
compat(r'compat');

const InferenceModelProviderEnum(this.value);

final String value;

@override
String toString() => value;
}


/// CR-010 catalog cost tier for routing and policy evaluation.
enum InferenceModelCostTierEnum {
@JsonValue(r'economy')
economy(r'economy'),
@JsonValue(r'standard')
standard(r'standard'),
@JsonValue(r'flagship')
flagship(r'flagship'),
@JsonValue(r'unlimited')
unlimited(r'unlimited');

const InferenceModelCostTierEnum(this.value);

final String value;

@override
String toString() => value;
}


/// CR-012 rate-card SKU kind.
enum InferenceModelSkuKindEnum {
@JsonValue(r'llm')
llm(r'llm'),
@JsonValue(r'router')
router(r'router'),
@JsonValue(r'embedding')
embedding(r'embedding'),
@JsonValue(r'multimodal')
multimodal(r'multimodal');

const InferenceModelSkuKindEnum(this.value);

final String value;

@override
String toString() => value;
}


