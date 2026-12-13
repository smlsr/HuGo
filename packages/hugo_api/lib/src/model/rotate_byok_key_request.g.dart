// GENERATED CODE - DO NOT MODIFY BY HAND

part of 'rotate_byok_key_request.dart';

// **************************************************************************
// CopyWithGenerator
// **************************************************************************

abstract class _$RotateByokKeyRequestCWProxy {
  RotateByokKeyRequest apiKey(String apiKey);

  RotateByokKeyRequest label(String? label);

  RotateByokKeyRequest baseUrl(String? baseUrl);

  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `RotateByokKeyRequest(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// RotateByokKeyRequest(...).copyWith(id: 12, name: "My name")
  /// ````
  RotateByokKeyRequest call({String apiKey, String? label, String? baseUrl});
}

/// Proxy class for `copyWith` functionality. This is a callable class and can be used as follows: `instanceOfRotateByokKeyRequest.copyWith(...)`. Additionally contains functions for specific fields e.g. `instanceOfRotateByokKeyRequest.copyWith.fieldName(...)`
class _$RotateByokKeyRequestCWProxyImpl
    implements _$RotateByokKeyRequestCWProxy {
  const _$RotateByokKeyRequestCWProxyImpl(this._value);

  final RotateByokKeyRequest _value;

  @override
  RotateByokKeyRequest apiKey(String apiKey) => this(apiKey: apiKey);

  @override
  RotateByokKeyRequest label(String? label) => this(label: label);

  @override
  RotateByokKeyRequest baseUrl(String? baseUrl) => this(baseUrl: baseUrl);

  @override
  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `RotateByokKeyRequest(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// RotateByokKeyRequest(...).copyWith(id: 12, name: "My name")
  /// ````
  RotateByokKeyRequest call({
    Object? apiKey = const $CopyWithPlaceholder(),
    Object? label = const $CopyWithPlaceholder(),
    Object? baseUrl = const $CopyWithPlaceholder(),
  }) {
    return RotateByokKeyRequest(
      apiKey: apiKey == const $CopyWithPlaceholder()
          ? _value.apiKey
          // ignore: cast_nullable_to_non_nullable
          : apiKey as String,
      label: label == const $CopyWithPlaceholder()
          ? _value.label
          // ignore: cast_nullable_to_non_nullable
          : label as String?,
      baseUrl: baseUrl == const $CopyWithPlaceholder()
          ? _value.baseUrl
          // ignore: cast_nullable_to_non_nullable
          : baseUrl as String?,
    );
  }
}

extension $RotateByokKeyRequestCopyWith on RotateByokKeyRequest {
  /// Returns a callable class that can be used as follows: `instanceOfRotateByokKeyRequest.copyWith(...)` or like so:`instanceOfRotateByokKeyRequest.copyWith.fieldName(...)`.
  // ignore: library_private_types_in_public_api
  _$RotateByokKeyRequestCWProxy get copyWith =>
      _$RotateByokKeyRequestCWProxyImpl(this);
}

// **************************************************************************
// JsonSerializableGenerator
// **************************************************************************

RotateByokKeyRequest _$RotateByokKeyRequestFromJson(
  Map<String, dynamic> json,
) => $checkedCreate(
  'RotateByokKeyRequest',
  json,
  ($checkedConvert) {
    $checkKeys(json, requiredKeys: const ['api_key']);
    final val = RotateByokKeyRequest(
      apiKey: $checkedConvert('api_key', (v) => v as String),
      label: $checkedConvert('label', (v) => v as String?),
      baseUrl: $checkedConvert('base_url', (v) => v as String?),
    );
    return val;
  },
  fieldKeyMap: const {'apiKey': 'api_key', 'baseUrl': 'base_url'},
);

Map<String, dynamic> _$RotateByokKeyRequestToJson(
  RotateByokKeyRequest instance,
) => <String, dynamic>{
  'api_key': instance.apiKey,
  'label': ?instance.label,
  'base_url': ?instance.baseUrl,
};
