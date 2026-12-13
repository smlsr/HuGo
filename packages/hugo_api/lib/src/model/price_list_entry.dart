//
// AUTO-GENERATED FILE, DO NOT MODIFY!
//

// ignore_for_file: unused_element
import 'package:copy_with_extension/copy_with_extension.dart';
import 'package:json_annotation/json_annotation.dart';

part 'price_list_entry.g.dart';


@CopyWith()
@JsonSerializable(
  checked: true,
  createToJson: true,
  disallowUnrecognizedKeys: false,
  explicitToJson: true,
)
class PriceListEntry {
  /// Returns a new [PriceListEntry] instance.
  PriceListEntry({

    required  this.model,

    required  this.skuKind,

    required  this.provider,

    required  this.upstreamModel,

    required  this.unitKind,

    required  this.unitPriceMicros,

    required  this.inputPerMtokMicros,

    required  this.outputPerMtokMicros,

    required  this.cacheReadPerMtokMicros,

    required  this.cacheWritePerMtokMicros,

    required  this.reasoningPerMtokMicros,

    required  this.embeddingPerMtokMicros,

    required  this.audioInPerMinMicros,

    required  this.audioOutPerMinMicros,

    required  this.imagePerUnitMicros,

    required  this.markupBps,

    required  this.rateCardVersion,

    required  this.effectiveFrom,

     this.effectiveTo,

    required  this.enabled,

     this.previousRateCardVersion,

     this.previousEffectiveTo,

     this.archivedModelKey,
  });

  @JsonKey(
    
    name: r'model',
    required: true,
    includeIfNull: false,
  )


  final String model;



  @JsonKey(
    
    name: r'sku_kind',
    required: true,
    includeIfNull: false,
  )


  final PriceListEntrySkuKindEnum skuKind;



  @JsonKey(
    
    name: r'provider',
    required: true,
    includeIfNull: false,
  )


  final String provider;



  @JsonKey(
    
    name: r'upstream_model',
    required: true,
    includeIfNull: false,
  )


  final String upstreamModel;



  @JsonKey(
    
    name: r'unit_kind',
    required: true,
    includeIfNull: false,
  )


  final PriceListEntryUnitKindEnum unitKind;



  @JsonKey(
    
    name: r'unit_price_micros',
    required: true,
    includeIfNull: false,
  )


  final int unitPriceMicros;



  @JsonKey(
    
    name: r'input_per_mtok_micros',
    required: true,
    includeIfNull: false,
  )


  final int inputPerMtokMicros;



  @JsonKey(
    
    name: r'output_per_mtok_micros',
    required: true,
    includeIfNull: false,
  )


  final int outputPerMtokMicros;



  @JsonKey(
    
    name: r'cache_read_per_mtok_micros',
    required: true,
    includeIfNull: false,
  )


  final int cacheReadPerMtokMicros;



  @JsonKey(
    
    name: r'cache_write_per_mtok_micros',
    required: true,
    includeIfNull: false,
  )


  final int cacheWritePerMtokMicros;



  @JsonKey(
    
    name: r'reasoning_per_mtok_micros',
    required: true,
    includeIfNull: false,
  )


  final int reasoningPerMtokMicros;



  @JsonKey(
    
    name: r'embedding_per_mtok_micros',
    required: true,
    includeIfNull: false,
  )


  final int embeddingPerMtokMicros;



  @JsonKey(
    
    name: r'audio_in_per_min_micros',
    required: true,
    includeIfNull: false,
  )


  final int audioInPerMinMicros;



  @JsonKey(
    
    name: r'audio_out_per_min_micros',
    required: true,
    includeIfNull: false,
  )


  final int audioOutPerMinMicros;



  @JsonKey(
    
    name: r'image_per_unit_micros',
    required: true,
    includeIfNull: false,
  )


  final int imagePerUnitMicros;



  @JsonKey(
    
    name: r'markup_bps',
    required: true,
    includeIfNull: false,
  )


  final int markupBps;



  @JsonKey(
    
    name: r'rate_card_version',
    required: true,
    includeIfNull: false,
  )


  final String rateCardVersion;



  @JsonKey(
    
    name: r'effective_from',
    required: true,
    includeIfNull: false,
  )


  final DateTime effectiveFrom;



  @JsonKey(
    
    name: r'effective_to',
    required: false,
    includeIfNull: false,
  )


  final DateTime? effectiveTo;



  @JsonKey(
    
    name: r'enabled',
    required: true,
    includeIfNull: false,
  )


  final bool enabled;



  @JsonKey(
    
    name: r'previous_rate_card_version',
    required: false,
    includeIfNull: false,
  )


  final String? previousRateCardVersion;



  @JsonKey(
    
    name: r'previous_effective_to',
    required: false,
    includeIfNull: false,
  )


  final DateTime? previousEffectiveTo;



  @JsonKey(
    
    name: r'archived_model_key',
    required: false,
    includeIfNull: false,
  )


  final String? archivedModelKey;





    @override
    bool operator ==(Object other) => identical(this, other) || other is PriceListEntry &&
      other.model == model &&
      other.skuKind == skuKind &&
      other.provider == provider &&
      other.upstreamModel == upstreamModel &&
      other.unitKind == unitKind &&
      other.unitPriceMicros == unitPriceMicros &&
      other.inputPerMtokMicros == inputPerMtokMicros &&
      other.outputPerMtokMicros == outputPerMtokMicros &&
      other.cacheReadPerMtokMicros == cacheReadPerMtokMicros &&
      other.cacheWritePerMtokMicros == cacheWritePerMtokMicros &&
      other.reasoningPerMtokMicros == reasoningPerMtokMicros &&
      other.embeddingPerMtokMicros == embeddingPerMtokMicros &&
      other.audioInPerMinMicros == audioInPerMinMicros &&
      other.audioOutPerMinMicros == audioOutPerMinMicros &&
      other.imagePerUnitMicros == imagePerUnitMicros &&
      other.markupBps == markupBps &&
      other.rateCardVersion == rateCardVersion &&
      other.effectiveFrom == effectiveFrom &&
      other.effectiveTo == effectiveTo &&
      other.enabled == enabled &&
      other.previousRateCardVersion == previousRateCardVersion &&
      other.previousEffectiveTo == previousEffectiveTo &&
      other.archivedModelKey == archivedModelKey;

    @override
    int get hashCode =>
        model.hashCode +
        skuKind.hashCode +
        provider.hashCode +
        upstreamModel.hashCode +
        unitKind.hashCode +
        unitPriceMicros.hashCode +
        inputPerMtokMicros.hashCode +
        outputPerMtokMicros.hashCode +
        cacheReadPerMtokMicros.hashCode +
        cacheWritePerMtokMicros.hashCode +
        reasoningPerMtokMicros.hashCode +
        embeddingPerMtokMicros.hashCode +
        audioInPerMinMicros.hashCode +
        audioOutPerMinMicros.hashCode +
        imagePerUnitMicros.hashCode +
        markupBps.hashCode +
        rateCardVersion.hashCode +
        effectiveFrom.hashCode +
        effectiveTo.hashCode +
        enabled.hashCode +
        previousRateCardVersion.hashCode +
        previousEffectiveTo.hashCode +
        archivedModelKey.hashCode;

  factory PriceListEntry.fromJson(Map<String, dynamic> json) => _$PriceListEntryFromJson(json);

  Map<String, dynamic> toJson() => _$PriceListEntryToJson(this);

  @override
  String toString() {
    return toJson().toString();
  }

}

enum PriceListEntrySkuKindEnum {
@JsonValue(r'llm')
PriceListEntrySkuKindLlm(r'llm'),
@JsonValue(r'router')
PriceListEntrySkuKindRouter(r'router'),
@JsonValue(r'embedding')
PriceListEntrySkuKindEmbedding(r'embedding'),
@JsonValue(r'multimodal')
PriceListEntrySkuKindMultimodal(r'multimodal'),
@JsonValue(r'computer')
PriceListEntrySkuKindComputer(r'computer'),
@JsonValue(r'browser')
PriceListEntrySkuKindBrowser(r'browser'),
@JsonValue(r'mcp')
PriceListEntrySkuKindMcp(r'mcp'),
@JsonValue(r'routine')
PriceListEntrySkuKindRoutine(r'routine'),
@JsonValue(r'storage')
PriceListEntrySkuKindStorage(r'storage');

const PriceListEntrySkuKindEnum(this.value);

final String value;

@override
String toString() => value;
}


enum PriceListEntryUnitKindEnum {
@JsonValue(r'token')
token(r'token'),
@JsonValue(r'second')
second(r'second'),
@JsonValue(r'minute')
minute(r'minute'),
@JsonValue(r'execution')
execution(r'execution'),
@JsonValue(r'gb_month')
gbMonth(r'gb_month'),
@JsonValue(r'gb_egress')
gbEgress(r'gb_egress'),
@JsonValue(r'image')
image(r'image');

const PriceListEntryUnitKindEnum(this.value);

final String value;

@override
String toString() => value;
}


