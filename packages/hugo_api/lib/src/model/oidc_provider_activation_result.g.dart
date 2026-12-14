// GENERATED CODE - DO NOT MODIFY BY HAND

part of 'oidc_provider_activation_result.dart';

// **************************************************************************
// CopyWithGenerator
// **************************************************************************

abstract class _$OidcProviderActivationResultCWProxy {
  OidcProviderActivationResult provider(OidcProvider provider);

  OidcProviderActivationResult deactivatedIds(List<String> deactivatedIds);

  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `OidcProviderActivationResult(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// OidcProviderActivationResult(...).copyWith(id: 12, name: "My name")
  /// ````
  OidcProviderActivationResult call({
    OidcProvider provider,
    List<String> deactivatedIds,
  });
}

/// Proxy class for `copyWith` functionality. This is a callable class and can be used as follows: `instanceOfOidcProviderActivationResult.copyWith(...)`. Additionally contains functions for specific fields e.g. `instanceOfOidcProviderActivationResult.copyWith.fieldName(...)`
class _$OidcProviderActivationResultCWProxyImpl
    implements _$OidcProviderActivationResultCWProxy {
  const _$OidcProviderActivationResultCWProxyImpl(this._value);

  final OidcProviderActivationResult _value;

  @override
  OidcProviderActivationResult provider(OidcProvider provider) =>
      this(provider: provider);

  @override
  OidcProviderActivationResult deactivatedIds(List<String> deactivatedIds) =>
      this(deactivatedIds: deactivatedIds);

  @override
  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `OidcProviderActivationResult(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// OidcProviderActivationResult(...).copyWith(id: 12, name: "My name")
  /// ````
  OidcProviderActivationResult call({
    Object? provider = const $CopyWithPlaceholder(),
    Object? deactivatedIds = const $CopyWithPlaceholder(),
  }) {
    return OidcProviderActivationResult(
      provider: provider == const $CopyWithPlaceholder()
          ? _value.provider
          // ignore: cast_nullable_to_non_nullable
          : provider as OidcProvider,
      deactivatedIds: deactivatedIds == const $CopyWithPlaceholder()
          ? _value.deactivatedIds
          // ignore: cast_nullable_to_non_nullable
          : deactivatedIds as List<String>,
    );
  }
}

extension $OidcProviderActivationResultCopyWith
    on OidcProviderActivationResult {
  /// Returns a callable class that can be used as follows: `instanceOfOidcProviderActivationResult.copyWith(...)` or like so:`instanceOfOidcProviderActivationResult.copyWith.fieldName(...)`.
  // ignore: library_private_types_in_public_api
  _$OidcProviderActivationResultCWProxy get copyWith =>
      _$OidcProviderActivationResultCWProxyImpl(this);
}

// **************************************************************************
// JsonSerializableGenerator
// **************************************************************************

OidcProviderActivationResult _$OidcProviderActivationResultFromJson(
  Map<String, dynamic> json,
) => $checkedCreate(
  'OidcProviderActivationResult',
  json,
  ($checkedConvert) {
    $checkKeys(json, requiredKeys: const ['provider', 'deactivated_ids']);
    final val = OidcProviderActivationResult(
      provider: $checkedConvert(
        'provider',
        (v) => OidcProvider.fromJson(v as Map<String, dynamic>),
      ),
      deactivatedIds: $checkedConvert(
        'deactivated_ids',
        (v) => (v as List<dynamic>).map((e) => e as String).toList(),
      ),
    );
    return val;
  },
  fieldKeyMap: const {'deactivatedIds': 'deactivated_ids'},
);

Map<String, dynamic> _$OidcProviderActivationResultToJson(
  OidcProviderActivationResult instance,
) => <String, dynamic>{
  'provider': instance.provider.toJson(),
  'deactivated_ids': instance.deactivatedIds,
};
