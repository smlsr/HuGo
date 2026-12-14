//
// AUTO-GENERATED FILE, DO NOT MODIFY!
//

// ignore_for_file: unused_element
import 'package:copy_with_extension/copy_with_extension.dart';
import 'package:json_annotation/json_annotation.dart';

part 'platform_jev_settings.g.dart';


@CopyWith()
@JsonSerializable(
  checked: true,
  createToJson: true,
  disallowUnrecognizedKeys: false,
  explicitToJson: true,
)
class PlatformJevSettings {
  /// Returns a new [PlatformJevSettings] instance.
  PlatformJevSettings({

    required  this.enabled,

    required  this.classifierModel,

    required  this.dipFeeMicros,

    required  this.dipPricePer1kUsd,

    required  this.dipSku,

    required  this.includeClassifierTokens,

    required  this.version,

    required  this.updatedBy,

    required  this.updatedAt,
  });

  @JsonKey(
    
    name: r'enabled',
    required: true,
    includeIfNull: false,
  )


  final bool enabled;



  @JsonKey(
    
    name: r'classifier_model',
    required: true,
    includeIfNull: false,
  )


  final String classifierModel;



          // minimum: 0
  @JsonKey(
    
    name: r'dip_fee_micros',
    required: true,
    includeIfNull: false,
  )


  final int dipFeeMicros;



  @JsonKey(
    
    name: r'dip_price_per_1k_usd',
    required: true,
    includeIfNull: false,
  )


  final String dipPricePer1kUsd;



  @JsonKey(
    
    name: r'dip_sku',
    required: true,
    includeIfNull: false,
  )


  final String dipSku;



  @JsonKey(
    
    name: r'include_classifier_tokens',
    required: true,
    includeIfNull: false,
  )


  final bool includeClassifierTokens;



          // minimum: 1
  @JsonKey(
    
    name: r'version',
    required: true,
    includeIfNull: false,
  )


  final int version;



  @JsonKey(
    
    name: r'updated_by',
    required: true,
    includeIfNull: false,
  )


  final String updatedBy;



  @JsonKey(
    
    name: r'updated_at',
    required: true,
    includeIfNull: false,
  )


  final DateTime updatedAt;





    @override
    bool operator ==(Object other) => identical(this, other) || other is PlatformJevSettings &&
      other.enabled == enabled &&
      other.classifierModel == classifierModel &&
      other.dipFeeMicros == dipFeeMicros &&
      other.dipPricePer1kUsd == dipPricePer1kUsd &&
      other.dipSku == dipSku &&
      other.includeClassifierTokens == includeClassifierTokens &&
      other.version == version &&
      other.updatedBy == updatedBy &&
      other.updatedAt == updatedAt;

    @override
    int get hashCode =>
        enabled.hashCode +
        classifierModel.hashCode +
        dipFeeMicros.hashCode +
        dipPricePer1kUsd.hashCode +
        dipSku.hashCode +
        includeClassifierTokens.hashCode +
        version.hashCode +
        updatedBy.hashCode +
        updatedAt.hashCode;

  factory PlatformJevSettings.fromJson(Map<String, dynamic> json) => _$PlatformJevSettingsFromJson(json);

  Map<String, dynamic> toJson() => _$PlatformJevSettingsToJson(this);

  @override
  String toString() {
    return toJson().toString();
  }

}

