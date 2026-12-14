// GENERATED CODE - DO NOT MODIFY BY HAND

part of 'create_byok_key_request.dart';

// **************************************************************************
// CopyWithGenerator
// **************************************************************************

abstract class _$CreateByokKeyRequestCWProxy {
  CreateByokKeyRequest provider(ByokProvider provider);

  CreateByokKeyRequest label(String label);

  CreateByokKeyRequest apiKey(String apiKey);

  CreateByokKeyRequest baseUrl(String? baseUrl);

  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `CreateByokKeyRequest(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// CreateByokKeyRequest(...).copyWith(id: 12, name: "My name")
  /// ````
  CreateByokKeyRequest call({
    ByokProvider provider,
    String label,
    String apiKey,
    String? baseUrl,
  });
}

/// Proxy class for `copyWith` functionality. This is a callable class and can be used as follows: `instanceOfCreateByokKeyRequest.copyWith(...)`. Additionally contains functions for specific fields e.g. `instanceOfCreateByokKeyRequest.copyWith.fieldName(...)`
class _$CreateByokKeyRequestCWProxyImpl
    implements _$CreateByokKeyRequestCWProxy {
  const _$CreateByokKeyRequestCWProxyImpl(this._value);

  final CreateByokKeyRequest _value;

  @override
  CreateByokKeyRequest provider(ByokProvider provider) =>
      this(provider: provider);

  @override
  CreateByokKeyRequest label(String label) => this(label: label);

  @override
  CreateByokKeyRequest apiKey(String apiKey) => this(apiKey: apiKey);

  @override
  CreateByokKeyRequest baseUrl(String? baseUrl) => this(baseUrl: baseUrl);

  @override
  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `CreateByokKeyRequest(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// CreateByokKeyRequest(...).copyWith(id: 12, name: "My name")
  /// ````
  CreateByokKeyRequest call({
    Object? provider = const $CopyWithPlaceholder(),
    Object? label = const $CopyWithPlaceholder(),
    Object? apiKey = const $CopyWithPlaceholder(),
    Object? baseUrl = const $CopyWithPlaceholder(),
  }) {
    return CreateByokKeyRequest(
      provider: provider == const $CopyWithPlaceholder()
          ? _value.provider
          // ignore: cast_nullable_to_non_nullable
          : provider as ByokProvider,
      label: label == const $CopyWithPlaceholder()
          ? _value.label
          // ignore: cast_nullable_to_non_nullable
          : label as String,
      apiKey: apiKey == const $CopyWithPlaceholder()
          ? _value.apiKey
          // ignore: cast_nullable_to_non_nullable
          : apiKey as String,
      baseUrl: baseUrl == const $CopyWithPlaceholder()
          ? _value.baseUrl
          // ignore: cast_nullable_to_non_nullable
          : baseUrl as String?,
    );
  }
}

extension $CreateByokKeyRequestCopyWith on CreateByokKeyRequest {
  /// Returns a callable class that can be used as follows: `instanceOfCreateByokKeyRequest.copyWith(...)` or like so:`instanceOfCreateByokKeyRequest.copyWith.fieldName(...)`.
  // ignore: library_private_types_in_public_api
  _$CreateByokKeyRequestCWProxy get copyWith =>
      _$CreateByokKeyRequestCWProxyImpl(this);
}

// **************************************************************************
// JsonSerializableGenerator
// **************************************************************************

CreateByokKeyRequest _$CreateByokKeyRequestFromJson(
  Map<String, dynamic> json,
) => $checkedCreate(
  'CreateByokKeyRequest',
  json,
  ($checkedConvert) {
    $checkKeys(json, requiredKeys: const ['provider', 'label', 'api_key']);
    final val = CreateByokKeyRequest(
      provider: $checkedConvert(
        'provider',
        (v) => $enumDecode(_$ByokProviderEnumMap, v),
      ),
      label: $checkedConvert('label', (v) => v as String),
      apiKey: $checkedConvert('api_key', (v) => v as String),
      baseUrl: $checkedConvert('base_url', (v) => v as String?),
    );
    return val;
  },
  fieldKeyMap: const {'apiKey': 'api_key', 'baseUrl': 'base_url'},
);

Map<String, dynamic> _$CreateByokKeyRequestToJson(
  CreateByokKeyRequest instance,
) => <String, dynamic>{
  'provider': _$ByokProviderEnumMap[instance.provider]!,
  'label': instance.label,
  'api_key': instance.apiKey,
  'base_url': ?instance.baseUrl,
};

const _$ByokProviderEnumMap = {
  ByokProvider.openai: 'openai',
  ByokProvider.anthropic: 'anthropic',
  ByokProvider.google: 'google',
  ByokProvider.xai: 'xai',
  ByokProvider.compat: 'compat',
};
