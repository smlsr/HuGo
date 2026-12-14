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

  OidcProviderUpdateRequest providerPreset(OidcProviderPreset? providerPreset);

  OidcProviderUpdateRequest jitProvision(bool? jitProvision);

  OidcProviderUpdateRequest jitDefaultPlanId(String? jitDefaultPlanId);

  OidcProviderUpdateRequest allowedDomains(List<String>? allowedDomains);

  OidcProviderUpdateRequest switchActive(bool? switchActive);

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
    OidcProviderPreset? providerPreset,
    bool? jitProvision,
    String? jitDefaultPlanId,
    List<String>? allowedDomains,
    bool? switchActive,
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
  OidcProviderUpdateRequest providerPreset(
    OidcProviderPreset? providerPreset,
  ) => this(providerPreset: providerPreset);

  @override
  OidcProviderUpdateRequest jitProvision(bool? jitProvision) =>
      this(jitProvision: jitProvision);

  @override
  OidcProviderUpdateRequest jitDefaultPlanId(String? jitDefaultPlanId) =>
      this(jitDefaultPlanId: jitDefaultPlanId);

  @override
  OidcProviderUpdateRequest allowedDomains(List<String>? allowedDomains) =>
      this(allowedDomains: allowedDomains);

  @override
  OidcProviderUpdateRequest switchActive(bool? switchActive) =>
      this(switchActive: switchActive);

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
    Object? providerPreset = const $CopyWithPlaceholder(),
    Object? jitProvision = const $CopyWithPlaceholder(),
    Object? jitDefaultPlanId = const $CopyWithPlaceholder(),
    Object? allowedDomains = const $CopyWithPlaceholder(),
    Object? switchActive = const $CopyWithPlaceholder(),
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

Map<String, dynamic> _$OidcProviderUpdateRequestToJson(
  OidcProviderUpdateRequest instance,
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
