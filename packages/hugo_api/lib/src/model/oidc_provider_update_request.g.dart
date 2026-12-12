// GENERATED CODE - DO NOT MODIFY BY HAND

part of 'oidc_provider_update_request.dart';

// **************************************************************************
// CopyWithGenerator
// **************************************************************************

abstract class _$OidcProviderUpdateRequestCWProxy {
  OidcProviderUpdateRequest idp(String? idp);

  OidcProviderUpdateRequest issuer(String? issuer);

  OidcProviderUpdateRequest clientId(String? clientId);

  OidcProviderUpdateRequest redirectUris(List<String>? redirectUris);

  OidcProviderUpdateRequest secretRef(String? secretRef);

  OidcProviderUpdateRequest enabled(bool? enabled);

  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `OidcProviderUpdateRequest(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// OidcProviderUpdateRequest(...).copyWith(id: 12, name: "My name")
  /// ````
  OidcProviderUpdateRequest call({
    String? idp,
    String? issuer,
    String? clientId,
    List<String>? redirectUris,
    String? secretRef,
    bool? enabled,
  });
}

/// Proxy class for `copyWith` functionality. This is a callable class and can be used as follows: `instanceOfOidcProviderUpdateRequest.copyWith(...)`. Additionally contains functions for specific fields e.g. `instanceOfOidcProviderUpdateRequest.copyWith.fieldName(...)`
class _$OidcProviderUpdateRequestCWProxyImpl
    implements _$OidcProviderUpdateRequestCWProxy {
  const _$OidcProviderUpdateRequestCWProxyImpl(this._value);

  final OidcProviderUpdateRequest _value;

  @override
  OidcProviderUpdateRequest idp(String? idp) => this(idp: idp);

  @override
  OidcProviderUpdateRequest issuer(String? issuer) => this(issuer: issuer);

  @override
  OidcProviderUpdateRequest clientId(String? clientId) =>
      this(clientId: clientId);

  @override
  OidcProviderUpdateRequest redirectUris(List<String>? redirectUris) =>
      this(redirectUris: redirectUris);

  @override
  OidcProviderUpdateRequest secretRef(String? secretRef) =>
      this(secretRef: secretRef);

  @override
  OidcProviderUpdateRequest enabled(bool? enabled) => this(enabled: enabled);

  @override
  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `OidcProviderUpdateRequest(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// OidcProviderUpdateRequest(...).copyWith(id: 12, name: "My name")
  /// ````
  OidcProviderUpdateRequest call({
    Object? idp = const $CopyWithPlaceholder(),
    Object? issuer = const $CopyWithPlaceholder(),
    Object? clientId = const $CopyWithPlaceholder(),
    Object? redirectUris = const $CopyWithPlaceholder(),
    Object? secretRef = const $CopyWithPlaceholder(),
    Object? enabled = const $CopyWithPlaceholder(),
  }) {
    return OidcProviderUpdateRequest(
      idp: idp == const $CopyWithPlaceholder()
          ? _value.idp
          // ignore: cast_nullable_to_non_nullable
          : idp as String?,
      issuer: issuer == const $CopyWithPlaceholder()
          ? _value.issuer
          // ignore: cast_nullable_to_non_nullable
          : issuer as String?,
      clientId: clientId == const $CopyWithPlaceholder()
          ? _value.clientId
          // ignore: cast_nullable_to_non_nullable
          : clientId as String?,
      redirectUris: redirectUris == const $CopyWithPlaceholder()
          ? _value.redirectUris
          // ignore: cast_nullable_to_non_nullable
          : redirectUris as List<String>?,
      secretRef: secretRef == const $CopyWithPlaceholder()
          ? _value.secretRef
          // ignore: cast_nullable_to_non_nullable
          : secretRef as String?,
      enabled: enabled == const $CopyWithPlaceholder()
          ? _value.enabled
          // ignore: cast_nullable_to_non_nullable
          : enabled as bool?,
    );
  }
}

extension $OidcProviderUpdateRequestCopyWith on OidcProviderUpdateRequest {
  /// Returns a callable class that can be used as follows: `instanceOfOidcProviderUpdateRequest.copyWith(...)` or like so:`instanceOfOidcProviderUpdateRequest.copyWith.fieldName(...)`.
  // ignore: library_private_types_in_public_api
  _$OidcProviderUpdateRequestCWProxy get copyWith =>
      _$OidcProviderUpdateRequestCWProxyImpl(this);
}

// **************************************************************************
// JsonSerializableGenerator
// **************************************************************************

OidcProviderUpdateRequest _$OidcProviderUpdateRequestFromJson(
  Map<String, dynamic> json,
) => $checkedCreate(
  'OidcProviderUpdateRequest',
  json,
  ($checkedConvert) {
    final val = OidcProviderUpdateRequest(
      idp: $checkedConvert('idp', (v) => v as String?),
      issuer: $checkedConvert('issuer', (v) => v as String?),
      clientId: $checkedConvert('client_id', (v) => v as String?),
      redirectUris: $checkedConvert(
        'redirect_uris',
        (v) => (v as List<dynamic>?)?.map((e) => e as String).toList(),
      ),
      secretRef: $checkedConvert('secret_ref', (v) => v as String?),
      enabled: $checkedConvert('enabled', (v) => v as bool?),
    );
    return val;
  },
  fieldKeyMap: const {
    'clientId': 'client_id',
    'redirectUris': 'redirect_uris',
    'secretRef': 'secret_ref',
  },
);

Map<String, dynamic> _$OidcProviderUpdateRequestToJson(
  OidcProviderUpdateRequest instance,
) => <String, dynamic>{
  'idp': ?instance.idp,
  'issuer': ?instance.issuer,
  'client_id': ?instance.clientId,
  'redirect_uris': ?instance.redirectUris,
  'secret_ref': ?instance.secretRef,
  'enabled': ?instance.enabled,
};
