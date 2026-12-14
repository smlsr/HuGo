// GENERATED CODE - DO NOT MODIFY BY HAND

part of 'oidc_provider_create_request.dart';

// **************************************************************************
// CopyWithGenerator
// **************************************************************************

abstract class _$OidcProviderCreateRequestCWProxy {
  OidcProviderCreateRequest idp(String? idp);

  OidcProviderCreateRequest issuer(String? issuer);

  OidcProviderCreateRequest clientId(String? clientId);

  OidcProviderCreateRequest redirectUris(List<String>? redirectUris);

  OidcProviderCreateRequest secretRef(String? secretRef);

  OidcProviderCreateRequest enabled(bool? enabled);

  OidcProviderCreateRequest providerPreset(OidcProviderPreset? providerPreset);

  OidcProviderCreateRequest jitProvision(bool? jitProvision);

  OidcProviderCreateRequest jitDefaultPlanId(String? jitDefaultPlanId);

  OidcProviderCreateRequest allowedDomains(List<String>? allowedDomains);

  OidcProviderCreateRequest switchActive(bool? switchActive);

  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `OidcProviderCreateRequest(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// OidcProviderCreateRequest(...).copyWith(id: 12, name: "My name")
  /// ````
  OidcProviderCreateRequest call({
    String? idp,
    String? issuer,
    String? clientId,
    List<String>? redirectUris,
    String? secretRef,
    bool? enabled,
    OidcProviderPreset? providerPreset,
    bool? jitProvision,
    String? jitDefaultPlanId,
    List<String>? allowedDomains,
    bool? switchActive,
  });
}

/// Proxy class for `copyWith` functionality. This is a callable class and can be used as follows: `instanceOfOidcProviderCreateRequest.copyWith(...)`. Additionally contains functions for specific fields e.g. `instanceOfOidcProviderCreateRequest.copyWith.fieldName(...)`
class _$OidcProviderCreateRequestCWProxyImpl
    implements _$OidcProviderCreateRequestCWProxy {
  const _$OidcProviderCreateRequestCWProxyImpl(this._value);

  final OidcProviderCreateRequest _value;

  @override
  OidcProviderCreateRequest idp(String? idp) => this(idp: idp);

  @override
  OidcProviderCreateRequest issuer(String? issuer) => this(issuer: issuer);

  @override
  OidcProviderCreateRequest clientId(String? clientId) =>
      this(clientId: clientId);

  @override
  OidcProviderCreateRequest redirectUris(List<String>? redirectUris) =>
      this(redirectUris: redirectUris);

  @override
  OidcProviderCreateRequest secretRef(String? secretRef) =>
      this(secretRef: secretRef);

  @override
  OidcProviderCreateRequest enabled(bool? enabled) => this(enabled: enabled);

  @override
  OidcProviderCreateRequest providerPreset(
    OidcProviderPreset? providerPreset,
  ) => this(providerPreset: providerPreset);

  @override
  OidcProviderCreateRequest jitProvision(bool? jitProvision) =>
      this(jitProvision: jitProvision);

  @override
  OidcProviderCreateRequest jitDefaultPlanId(String? jitDefaultPlanId) =>
      this(jitDefaultPlanId: jitDefaultPlanId);

  @override
  OidcProviderCreateRequest allowedDomains(List<String>? allowedDomains) =>
      this(allowedDomains: allowedDomains);

  @override
  OidcProviderCreateRequest switchActive(bool? switchActive) =>
      this(switchActive: switchActive);

  @override
  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `OidcProviderCreateRequest(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// OidcProviderCreateRequest(...).copyWith(id: 12, name: "My name")
  /// ````
  OidcProviderCreateRequest call({
    Object? idp = const $CopyWithPlaceholder(),
    Object? issuer = const $CopyWithPlaceholder(),
    Object? clientId = const $CopyWithPlaceholder(),
    Object? redirectUris = const $CopyWithPlaceholder(),
    Object? secretRef = const $CopyWithPlaceholder(),
    Object? enabled = const $CopyWithPlaceholder(),
    Object? providerPreset = const $CopyWithPlaceholder(),
    Object? jitProvision = const $CopyWithPlaceholder(),
    Object? jitDefaultPlanId = const $CopyWithPlaceholder(),
    Object? allowedDomains = const $CopyWithPlaceholder(),
    Object? switchActive = const $CopyWithPlaceholder(),
  }) {
    return OidcProviderCreateRequest(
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
      providerPreset: providerPreset == const $CopyWithPlaceholder()
          ? _value.providerPreset
          // ignore: cast_nullable_to_non_nullable
          : providerPreset as OidcProviderPreset?,
      jitProvision: jitProvision == const $CopyWithPlaceholder()
          ? _value.jitProvision
          // ignore: cast_nullable_to_non_nullable
          : jitProvision as bool?,
      jitDefaultPlanId: jitDefaultPlanId == const $CopyWithPlaceholder()
          ? _value.jitDefaultPlanId
          // ignore: cast_nullable_to_non_nullable
          : jitDefaultPlanId as String?,
      allowedDomains: allowedDomains == const $CopyWithPlaceholder()
          ? _value.allowedDomains
          // ignore: cast_nullable_to_non_nullable
          : allowedDomains as List<String>?,
      switchActive: switchActive == const $CopyWithPlaceholder()
          ? _value.switchActive
          // ignore: cast_nullable_to_non_nullable
          : switchActive as bool?,
    );
  }
}

extension $OidcProviderCreateRequestCopyWith on OidcProviderCreateRequest {
  /// Returns a callable class that can be used as follows: `instanceOfOidcProviderCreateRequest.copyWith(...)` or like so:`instanceOfOidcProviderCreateRequest.copyWith.fieldName(...)`.
  // ignore: library_private_types_in_public_api
  _$OidcProviderCreateRequestCWProxy get copyWith =>
      _$OidcProviderCreateRequestCWProxyImpl(this);
}

// **************************************************************************
// JsonSerializableGenerator
// **************************************************************************

OidcProviderCreateRequest _$OidcProviderCreateRequestFromJson(
  Map<String, dynamic> json,
) => $checkedCreate(
  'OidcProviderCreateRequest',
  json,
  ($checkedConvert) {
    final val = OidcProviderCreateRequest(
      idp: $checkedConvert('idp', (v) => v as String?),
      issuer: $checkedConvert('issuer', (v) => v as String?),
      clientId: $checkedConvert('client_id', (v) => v as String?),
      redirectUris: $checkedConvert(
        'redirect_uris',
        (v) => (v as List<dynamic>?)?.map((e) => e as String).toList(),
      ),
      secretRef: $checkedConvert('secret_ref', (v) => v as String?),
      enabled: $checkedConvert('enabled', (v) => v as bool?),
      providerPreset: $checkedConvert(
        'provider_preset',
        (v) => $enumDecodeNullable(_$OidcProviderPresetEnumMap, v),
      ),
      jitProvision: $checkedConvert('jit_provision', (v) => v as bool?),
      jitDefaultPlanId: $checkedConvert(
        'jit_default_plan_id',
        (v) => v as String?,
      ),
      allowedDomains: $checkedConvert(
        'allowed_domains',
        (v) => (v as List<dynamic>?)?.map((e) => e as String).toList(),
      ),
      switchActive: $checkedConvert('switch_active', (v) => v as bool?),
    );
    return val;
  },
  fieldKeyMap: const {
    'clientId': 'client_id',
    'redirectUris': 'redirect_uris',
    'secretRef': 'secret_ref',
    'providerPreset': 'provider_preset',
    'jitProvision': 'jit_provision',
    'jitDefaultPlanId': 'jit_default_plan_id',
    'allowedDomains': 'allowed_domains',
    'switchActive': 'switch_active',
  },
);

Map<String, dynamic> _$OidcProviderCreateRequestToJson(
  OidcProviderCreateRequest instance,
) => <String, dynamic>{
  'idp': ?instance.idp,
  'issuer': ?instance.issuer,
  'client_id': ?instance.clientId,
  'redirect_uris': ?instance.redirectUris,
  'secret_ref': ?instance.secretRef,
  'enabled': ?instance.enabled,
  'provider_preset': ?_$OidcProviderPresetEnumMap[instance.providerPreset],
  'jit_provision': ?instance.jitProvision,
  'jit_default_plan_id': ?instance.jitDefaultPlanId,
  'allowed_domains': ?instance.allowedDomains,
  'switch_active': ?instance.switchActive,
};

const _$OidcProviderPresetEnumMap = {
  OidcProviderPreset.OidcProviderPresetCustom: 'custom',
  OidcProviderPreset.OidcProviderPresetGoogle: 'google',
  OidcProviderPreset.OidcProviderPresetOkta: 'okta',
  OidcProviderPreset.OidcProviderPresetEntra: 'entra',
  OidcProviderPreset.OidcProviderPresetFake: 'fake',
};
