// GENERATED CODE - DO NOT MODIFY BY HAND

part of 'platform_jev_settings.dart';

// **************************************************************************
// CopyWithGenerator
// **************************************************************************

abstract class _$PlatformJevSettingsCWProxy {
  PlatformJevSettings enabled(bool enabled);

  PlatformJevSettings classifierModel(String classifierModel);

  PlatformJevSettings dipFeeMicros(int dipFeeMicros);

  PlatformJevSettings dipPricePer1kUsd(String dipPricePer1kUsd);

  PlatformJevSettings dipSku(String dipSku);

  PlatformJevSettings includeClassifierTokens(bool includeClassifierTokens);

  PlatformJevSettings version(int version);

  PlatformJevSettings updatedBy(String updatedBy);

  PlatformJevSettings updatedAt(DateTime updatedAt);

  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `PlatformJevSettings(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// PlatformJevSettings(...).copyWith(id: 12, name: "My name")
  /// ````
  PlatformJevSettings call({
    bool enabled,
    String classifierModel,
    int dipFeeMicros,
    String dipPricePer1kUsd,
    String dipSku,
    bool includeClassifierTokens,
    int version,
    String updatedBy,
    DateTime updatedAt,
  });
}

/// Proxy class for `copyWith` functionality. This is a callable class and can be used as follows: `instanceOfPlatformJevSettings.copyWith(...)`. Additionally contains functions for specific fields e.g. `instanceOfPlatformJevSettings.copyWith.fieldName(...)`
class _$PlatformJevSettingsCWProxyImpl implements _$PlatformJevSettingsCWProxy {
  const _$PlatformJevSettingsCWProxyImpl(this._value);

  final PlatformJevSettings _value;

  @override
  PlatformJevSettings enabled(bool enabled) => this(enabled: enabled);

  @override
  PlatformJevSettings classifierModel(String classifierModel) =>
      this(classifierModel: classifierModel);

  @override
  PlatformJevSettings dipFeeMicros(int dipFeeMicros) =>
      this(dipFeeMicros: dipFeeMicros);

  @override
  PlatformJevSettings dipPricePer1kUsd(String dipPricePer1kUsd) =>
      this(dipPricePer1kUsd: dipPricePer1kUsd);

  @override
  PlatformJevSettings dipSku(String dipSku) => this(dipSku: dipSku);

  @override
  PlatformJevSettings includeClassifierTokens(bool includeClassifierTokens) =>
      this(includeClassifierTokens: includeClassifierTokens);

  @override
  PlatformJevSettings version(int version) => this(version: version);

  @override
  PlatformJevSettings updatedBy(String updatedBy) => this(updatedBy: updatedBy);

  @override
  PlatformJevSettings updatedAt(DateTime updatedAt) =>
      this(updatedAt: updatedAt);

  @override
  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `PlatformJevSettings(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// PlatformJevSettings(...).copyWith(id: 12, name: "My name")
  /// ````
  PlatformJevSettings call({
    Object? enabled = const $CopyWithPlaceholder(),
    Object? classifierModel = const $CopyWithPlaceholder(),
    Object? dipFeeMicros = const $CopyWithPlaceholder(),
    Object? dipPricePer1kUsd = const $CopyWithPlaceholder(),
    Object? dipSku = const $CopyWithPlaceholder(),
    Object? includeClassifierTokens = const $CopyWithPlaceholder(),
    Object? version = const $CopyWithPlaceholder(),
    Object? updatedBy = const $CopyWithPlaceholder(),
    Object? updatedAt = const $CopyWithPlaceholder(),
  }) {
    return PlatformJevSettings(
      enabled: enabled == const $CopyWithPlaceholder()
          ? _value.enabled
          // ignore: cast_nullable_to_non_nullable
          : enabled as bool,
      classifierModel: classifierModel == const $CopyWithPlaceholder()
          ? _value.classifierModel
          // ignore: cast_nullable_to_non_nullable
          : classifierModel as String,
      dipFeeMicros: dipFeeMicros == const $CopyWithPlaceholder()
          ? _value.dipFeeMicros
          // ignore: cast_nullable_to_non_nullable
          : dipFeeMicros as int,
      dipPricePer1kUsd: dipPricePer1kUsd == const $CopyWithPlaceholder()
          ? _value.dipPricePer1kUsd
          // ignore: cast_nullable_to_non_nullable
          : dipPricePer1kUsd as String,
      dipSku: dipSku == const $CopyWithPlaceholder()
          ? _value.dipSku
          // ignore: cast_nullable_to_non_nullable
          : dipSku as String,
      includeClassifierTokens:
          includeClassifierTokens == const $CopyWithPlaceholder()
          ? _value.includeClassifierTokens
          // ignore: cast_nullable_to_non_nullable
          : includeClassifierTokens as bool,
      version: version == const $CopyWithPlaceholder()
          ? _value.version
          // ignore: cast_nullable_to_non_nullable
          : version as int,
      updatedBy: updatedBy == const $CopyWithPlaceholder()
          ? _value.updatedBy
          // ignore: cast_nullable_to_non_nullable
          : updatedBy as String,
      updatedAt: updatedAt == const $CopyWithPlaceholder()
          ? _value.updatedAt
          // ignore: cast_nullable_to_non_nullable
          : updatedAt as DateTime,
    );
  }
}

extension $PlatformJevSettingsCopyWith on PlatformJevSettings {
  /// Returns a callable class that can be used as follows: `instanceOfPlatformJevSettings.copyWith(...)` or like so:`instanceOfPlatformJevSettings.copyWith.fieldName(...)`.
  // ignore: library_private_types_in_public_api
  _$PlatformJevSettingsCWProxy get copyWith =>
      _$PlatformJevSettingsCWProxyImpl(this);
}

// **************************************************************************
// JsonSerializableGenerator
// **************************************************************************

PlatformJevSettings _$PlatformJevSettingsFromJson(Map<String, dynamic> json) =>
    $checkedCreate(
      'PlatformJevSettings',
      json,
      ($checkedConvert) {
        $checkKeys(
          json,
          requiredKeys: const [
            'enabled',
            'classifier_model',
            'dip_fee_micros',
            'dip_price_per_1k_usd',
            'dip_sku',
            'include_classifier_tokens',
            'version',
            'updated_by',
            'updated_at',
          ],
        );
        final val = PlatformJevSettings(
          enabled: $checkedConvert('enabled', (v) => v as bool),
          classifierModel: $checkedConvert(
            'classifier_model',
            (v) => v as String,
          ),
          dipFeeMicros: $checkedConvert(
            'dip_fee_micros',
            (v) => (v as num).toInt(),
          ),
          dipPricePer1kUsd: $checkedConvert(
            'dip_price_per_1k_usd',
            (v) => v as String,
          ),
          dipSku: $checkedConvert('dip_sku', (v) => v as String),
          includeClassifierTokens: $checkedConvert(
            'include_classifier_tokens',
            (v) => v as bool,
          ),
          version: $checkedConvert('version', (v) => (v as num).toInt()),
          updatedBy: $checkedConvert('updated_by', (v) => v as String),
          updatedAt: $checkedConvert(
            'updated_at',
            (v) => DateTime.parse(v as String),
          ),
        );
        return val;
      },
      fieldKeyMap: const {
        'classifierModel': 'classifier_model',
        'dipFeeMicros': 'dip_fee_micros',
        'dipPricePer1kUsd': 'dip_price_per_1k_usd',
        'dipSku': 'dip_sku',
        'includeClassifierTokens': 'include_classifier_tokens',
        'updatedBy': 'updated_by',
        'updatedAt': 'updated_at',
      },
    );

Map<String, dynamic> _$PlatformJevSettingsToJson(
  PlatformJevSettings instance,
) => <String, dynamic>{
  'enabled': instance.enabled,
  'classifier_model': instance.classifierModel,
  'dip_fee_micros': instance.dipFeeMicros,
  'dip_price_per_1k_usd': instance.dipPricePer1kUsd,
  'dip_sku': instance.dipSku,
  'include_classifier_tokens': instance.includeClassifierTokens,
  'version': instance.version,
  'updated_by': instance.updatedBy,
  'updated_at': instance.updatedAt.toIso8601String(),
};
