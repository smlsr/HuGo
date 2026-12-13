//
// AUTO-GENERATED FILE, DO NOT MODIFY!
//

// ignore_for_file: unused_element
import 'package:copy_with_extension/copy_with_extension.dart';
import 'package:json_annotation/json_annotation.dart';

part 'put_price_list_entry_request.g.dart';


@CopyWith()
@JsonSerializable(
  checked: true,
  createToJson: true,
  disallowUnrecognizedKeys: false,
  explicitToJson: true,
)
class PutPriceListEntryRequest {
  /// Returns a new [PutPriceListEntryRequest] instance.
  PutPriceListEntryRequest({

     this.model,

     this.skuKind,

     this.provider,

     this.upstreamModel,

     this.unitKind,

     this.unitPriceMicros,

     this.inputPerMtokMicros,

     this.outputPerMtokMicros,

     this.cacheReadPerMtokMicros,

     this.cacheWritePerMtokMicros,

     this.reasoningPerMtokMicros,

     this.embeddingPerMtokMicros,

     this.audioInPerMinMicros,

     this.audioOutPerMinMicros,

     this.imagePerUnitMicros,

     this.markupBps,

     this.rateCardVersion,

     this.effectiveFrom,

     this.effectiveTo,

     this.enabled,
  });

  @JsonKey(
    
    name: r'model',
    required: false,
    includeIfNull: false,
  )


  final String? model;



  @JsonKey(
    
    name: r'sku_kind',
    required: false,
    includeIfNull: false,
  )


  final String? skuKind;



  @JsonKey(
    
    name: r'provider',
    required: false,
    includeIfNull: false,
  )


  final String? provider;



  @JsonKey(
    
    name: r'upstream_model',
    required: false,
    includeIfNull: false,
  )


  final String? upstreamModel;



  @JsonKey(
    
    name: r'unit_kind',
    required: false,
    includeIfNull: false,
  )


  final String? unitKind;



  @JsonKey(
    
    name: r'unit_price_micros',
    required: false,
    includeIfNull: false,
  )


  final int? unitPriceMicros;



  @JsonKey(
    
    name: r'input_per_mtok_micros',
    required: false,
    includeIfNull: false,
  )


  final int? inputPerMtokMicros;



  @JsonKey(
    
    name: r'output_per_mtok_micros',
    required: false,
    includeIfNull: false,
  )


  final int? outputPerMtokMicros;



  @JsonKey(
    
    name: r'cache_read_per_mtok_micros',
    required: false,
    includeIfNull: false,
  )


  final int? cacheReadPerMtokMicros;



  @JsonKey(
    
    name: r'cache_write_per_mtok_micros',
    required: false,
    includeIfNull: false,
  )


  final int? cacheWritePerMtokMicros;



  @JsonKey(
    
    name: r'reasoning_per_mtok_micros',
    required: false,
    includeIfNull: false,
  )


  final int? reasoningPerMtokMicros;



  @JsonKey(
    
    name: r'embedding_per_mtok_micros',
    required: false,
    includeIfNull: false,
  )


  final int? embeddingPerMtokMicros;



  @JsonKey(
    
    name: r'audio_in_per_min_micros',
    required: false,
    includeIfNull: false,
  )


  final int? audioInPerMinMicros;



  @JsonKey(
    
    name: r'audio_out_per_min_micros',
    required: false,
    includeIfNull: false,
  )


  final int? audioOutPerMinMicros;



  @JsonKey(
    
    name: r'image_per_unit_micros',
    required: false,
    includeIfNull: false,
  )


  final int? imagePerUnitMicros;



  @JsonKey(
    
    name: r'markup_bps',
    required: false,
    includeIfNull: false,
  )


  final int? markupBps;



  @JsonKey(
    
    name: r'rate_card_version',
    required: false,
    includeIfNull: false,
  )


  final String? rateCardVersion;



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
    required: false,
    includeIfNull: false,
  )


  final bool? enabled;





    @override
    bool operator ==(Object other) => identical(this, other) || other is PutPriceListEntryRequest &&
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

  factory PutPriceListEntryRequest.fromJson(Map<String, dynamic> json) => _$PutPriceListEntryRequestFromJson(json);

  Map<String, dynamic> toJson() => _$PutPriceListEntryRequestToJson(this);

  @override
  String toString() {
    return toJson().toString();
  }

}

