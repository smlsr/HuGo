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

     this.effectiveFrom,

     this.effectiveTo,

    required  this.enabled,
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



          // minimum: 0
  @JsonKey(
    
    name: r'unit_price_micros',
    required: true,
    includeIfNull: false,
  )


  final int unitPriceMicros;



          // minimum: 0
  @JsonKey(
    
    name: r'input_per_mtok_micros',
    required: true,
    includeIfNull: false,
  )


  final int inputPerMtokMicros;



          // minimum: 0
  @JsonKey(
    
    name: r'output_per_mtok_micros',
    required: true,
    includeIfNull: false,
  )


  final int outputPerMtokMicros;



          // minimum: 0
  @JsonKey(
    
    name: r'cache_read_per_mtok_micros',
    required: true,
    includeIfNull: false,
  )


  final int cacheReadPerMtokMicros;



          // minimum: 0
  @JsonKey(
    
    name: r'cache_write_per_mtok_micros',
    required: true,
    includeIfNull: false,
  )


  final int cacheWritePerMtokMicros;



          // minimum: 0
  @JsonKey(
    
    name: r'reasoning_per_mtok_micros',
    required: true,
    includeIfNull: false,
  )


  final int reasoningPerMtokMicros;



          // minimum: 0
  @JsonKey(
    
    name: r'embedding_per_mtok_micros',
    required: true,
    includeIfNull: false,
  )


  final int embeddingPerMtokMicros;



          // minimum: 0
  @JsonKey(
    
    name: r'audio_in_per_min_micros',
    required: true,
    includeIfNull: false,
  )


  final int audioInPerMinMicros;



          // minimum: 0
  @JsonKey(
    
    name: r'audio_out_per_min_micros',
    required: true,
    includeIfNull: false,
  )


  final int audioOutPerMinMicros;



          // minimum: 0
  @JsonKey(
    
    name: r'image_per_unit_micros',
    required: true,
    includeIfNull: false,
  )


  final int imagePerUnitMicros;



          // minimum: 0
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
    required: false,
    includeIfNull: false,
  )


  final DateTime? effectiveFrom;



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
      other.enabled == enabled;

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
        enabled.hashCode;

  factory PriceListEntry.fromJson(Map<String, dynamic> json) => _$PriceListEntryFromJson(json);

  Map<String, dynamic> toJson() => _$PriceListEntryToJson(this);

  @override
  String toString() {
    return toJson().toString();
  }

}

enum PriceListEntrySkuKindEnum {
@JsonValue(r'llm')
llm(r'llm'),
@JsonValue(r'router')
router(r'router'),
@JsonValue(r'embedding')
embedding(r'embedding'),
@JsonValue(r'multimodal')
multimodal(r'multimodal'),
@JsonValue(r'computer')
computer(r'computer'),
@JsonValue(r'browser')
browser(r'browser'),
@JsonValue(r'routine')
routine(r'routine'),
@JsonValue(r'storage')
storage(r'storage'),
@JsonValue(r'mcp')
mcp(r'mcp');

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


