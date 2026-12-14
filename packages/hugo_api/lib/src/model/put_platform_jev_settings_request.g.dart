// GENERATED CODE - DO NOT MODIFY BY HAND

part of 'put_platform_jev_settings_request.dart';

// **************************************************************************
// CopyWithGenerator
// **************************************************************************

abstract class _$PutPlatformJevSettingsRequestCWProxy {
  PutPlatformJevSettingsRequest enabled(bool enabled);

  PutPlatformJevSettingsRequest classifierModel(String classifierModel);

  PutPlatformJevSettingsRequest dipFeeMicros(int dipFeeMicros);

  PutPlatformJevSettingsRequest includeClassifierTokens(
    bool? includeClassifierTokens,
  );

  PutPlatformJevSettingsRequest expectedVersion(int? expectedVersion);

  PutPlatformJevSettingsRequest reason(String? reason);

  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `PutPlatformJevSettingsRequest(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// PutPlatformJevSettingsRequest(...).copyWith(id: 12, name: "My name")
  /// ````
  PutPlatformJevSettingsRequest call({
    bool enabled,
    String classifierModel,
    int dipFeeMicros,
    bool? includeClassifierTokens,
    int? expectedVersion,
    String? reason,
  });
}

/// Proxy class for `copyWith` functionality. This is a callable class and can be used as follows: `instanceOfPutPlatformJevSettingsRequest.copyWith(...)`. Additionally contains functions for specific fields e.g. `instanceOfPutPlatformJevSettingsRequest.copyWith.fieldName(...)`
class _$PutPlatformJevSettingsRequestCWProxyImpl
    implements _$PutPlatformJevSettingsRequestCWProxy {
  const _$PutPlatformJevSettingsRequestCWProxyImpl(this._value);

  final PutPlatformJevSettingsRequest _value;

  @override
  PutPlatformJevSettingsRequest enabled(bool enabled) => this(enabled: enabled);

  @override
  PutPlatformJevSettingsRequest classifierModel(String classifierModel) =>
      this(classifierModel: classifierModel);

  @override
  PutPlatformJevSettingsRequest dipFeeMicros(int dipFeeMicros) =>
      this(dipFeeMicros: dipFeeMicros);

  @override
  PutPlatformJevSettingsRequest includeClassifierTokens(
    bool? includeClassifierTokens,
  ) => this(includeClassifierTokens: includeClassifierTokens);

  @override
  PutPlatformJevSettingsRequest expectedVersion(int? expectedVersion) =>
      this(expectedVersion: expectedVersion);

  @override
  PutPlatformJevSettingsRequest reason(String? reason) => this(reason: reason);

  @override
  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `PutPlatformJevSettingsRequest(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// PutPlatformJevSettingsRequest(...).copyWith(id: 12, name: "My name")
  /// ````
  PutPlatformJevSettingsRequest call({
    Object? enabled = const $CopyWithPlaceholder(),
    Object? classifierModel = const $CopyWithPlaceholder(),
    Object? dipFeeMicros = const $CopyWithPlaceholder(),
    Object? includeClassifierTokens = const $CopyWithPlaceholder(),
    Object? expectedVersion = const $CopyWithPlaceholder(),
    Object? reason = const $CopyWithPlaceholder(),
  }) {
    return PutPlatformJevSettingsRequest(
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
      includeClassifierTokens:
          includeClassifierTokens == const $CopyWithPlaceholder()
          ? _value.includeClassifierTokens
          // ignore: cast_nullable_to_non_nullable
          : includeClassifierTokens as bool?,
      expectedVersion: expectedVersion == const $CopyWithPlaceholder()
          ? _value.expectedVersion
          // ignore: cast_nullable_to_non_nullable
          : expectedVersion as int?,
      reason: reason == const $CopyWithPlaceholder()
          ? _value.reason
          // ignore: cast_nullable_to_non_nullable
          : reason as String?,
    );
  }
}

extension $PutPlatformJevSettingsRequestCopyWith
    on PutPlatformJevSettingsRequest {
  /// Returns a callable class that can be used as follows: `instanceOfPutPlatformJevSettingsRequest.copyWith(...)` or like so:`instanceOfPutPlatformJevSettingsRequest.copyWith.fieldName(...)`.
  // ignore: library_private_types_in_public_api
  _$PutPlatformJevSettingsRequestCWProxy get copyWith =>
      _$PutPlatformJevSettingsRequestCWProxyImpl(this);
}

// **************************************************************************
// JsonSerializableGenerator
// **************************************************************************

PutPlatformJevSettingsRequest _$PutPlatformJevSettingsRequestFromJson(
  Map<String, dynamic> json,
) => $checkedCreate(
  'PutPlatformJevSettingsRequest',
  json,
  ($checkedConvert) {
    $checkKeys(
      json,
      requiredKeys: const ['enabled', 'classifier_model', 'dip_fee_micros'],
    );
    final val = PutPlatformJevSettingsRequest(
      enabled: $checkedConvert('enabled', (v) => v as bool),
      classifierModel: $checkedConvert('classifier_model', (v) => v as String),
      dipFeeMicros: $checkedConvert(
        'dip_fee_micros',
        (v) => (v as num).toInt(),
      ),
      includeClassifierTokens: $checkedConvert(
        'include_classifier_tokens',
        (v) => v as bool?,
      ),
      expectedVersion: $checkedConvert(
        'expected_version',
        (v) => (v as num?)?.toInt(),
      ),
      reason: $checkedConvert('reason', (v) => v as String?),
    );
    return val;
  },
  fieldKeyMap: const {
    'classifierModel': 'classifier_model',
    'dipFeeMicros': 'dip_fee_micros',
    'includeClassifierTokens': 'include_classifier_tokens',
    'expectedVersion': 'expected_version',
  },
);

Map<String, dynamic> _$PutPlatformJevSettingsRequestToJson(
  PutPlatformJevSettingsRequest instance,
) => <String, dynamic>{
  'enabled': instance.enabled,
  'classifier_model': instance.classifierModel,
  'dip_fee_micros': instance.dipFeeMicros,
  'include_classifier_tokens': ?instance.includeClassifierTokens,
  'expected_version': ?instance.expectedVersion,
  'reason': ?instance.reason,
};
