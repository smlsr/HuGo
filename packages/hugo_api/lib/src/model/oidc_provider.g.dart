// GENERATED CODE - DO NOT MODIFY BY HAND

part of 'oidc_provider.dart';

// **************************************************************************
// CopyWithGenerator
// **************************************************************************

abstract class _$OidcProviderCWProxy {
  OidcProvider id(String? id);

  OidcProvider idp(String? idp);

  OidcProvider issuer(String? issuer);

  OidcProvider clientId(String? clientId);

  OidcProvider redirectUris(Object? redirectUris);

  OidcProvider enabled(bool? enabled);

  OidcProvider providerPreset(OidcProviderPreset? providerPreset);

  OidcProvider jitProvision(bool? jitProvision);

  OidcProvider jitDefaultPlanId(String? jitDefaultPlanId);

  OidcProvider allowedEmailDomains(List<String>? allowedEmailDomains);

  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `OidcProvider(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// OidcProvider(...).copyWith(id: 12, name: "My name")
  /// ````
  OidcProvider call({
    String? id,
    String? idp,
    String? issuer,
    String? clientId,
    Object? redirectUris,
    bool? enabled,
    OidcProviderPreset? providerPreset,
    bool? jitProvision,
    String? jitDefaultPlanId,
    List<String>? allowedEmailDomains,
  });
}

/// Proxy class for `copyWith` functionality. This is a callable class and can be used as follows: `instanceOfOidcProvider.copyWith(...)`. Additionally contains functions for specific fields e.g. `instanceOfOidcProvider.copyWith.fieldName(...)`
class _$OidcProviderCWProxyImpl implements _$OidcProviderCWProxy {
  const _$OidcProviderCWProxyImpl(this._value);

  final OidcProvider _value;

  @override
  OidcProvider id(String? id) => this(id: id);

  @override
  OidcProvider idp(String? idp) => this(idp: idp);

  @override
  OidcProvider issuer(String? issuer) => this(issuer: issuer);

  @override
  OidcProvider clientId(String? clientId) => this(clientId: clientId);

  @override
  OidcProvider redirectUris(Object? redirectUris) =>
      this(redirectUris: redirectUris);

  @override
  OidcProvider enabled(bool? enabled) => this(enabled: enabled);

  @override
  OidcProvider providerPreset(OidcProviderPreset? providerPreset) =>
      this(providerPreset: providerPreset);

  @override
  OidcProvider jitProvision(bool? jitProvision) =>
      this(jitProvision: jitProvision);

  @override
  OidcProvider jitDefaultPlanId(String? jitDefaultPlanId) =>
      this(jitDefaultPlanId: jitDefaultPlanId);

  @override
  OidcProvider allowedEmailDomains(List<String>? allowedEmailDomains) =>
      this(allowedEmailDomains: allowedEmailDomains);

  @override
  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `OidcProvider(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// OidcProvider(...).copyWith(id: 12, name: "My name")
  /// ````
  OidcProvider call({
    Object? id = const $CopyWithPlaceholder(),
    Object? idp = const $CopyWithPlaceholder(),
    Object? issuer = const $CopyWithPlaceholder(),
    Object? clientId = const $CopyWithPlaceholder(),
    Object? redirectUris = const $CopyWithPlaceholder(),
    Object? enabled = const $CopyWithPlaceholder(),
    Object? providerPreset = const $CopyWithPlaceholder(),
    Object? jitProvision = const $CopyWithPlaceholder(),
    Object? jitDefaultPlanId = const $CopyWithPlaceholder(),
    Object? allowedEmailDomains = const $CopyWithPlaceholder(),
  }) {
    return OidcProvider(
      id: id == const $CopyWithPlaceholder()
          ? _value.id
          // ignore: cast_nullable_to_non_nullable
          : id as String?,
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
          : redirectUris as Object?,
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
      allowedEmailDomains: allowedEmailDomains == const $CopyWithPlaceholder()
          ? _value.allowedEmailDomains
          // ignore: cast_nullable_to_non_nullable
          : allowedEmailDomains as List<String>?,
    );
  }
}

extension $OidcProviderCopyWith on OidcProvider {
  /// Returns a callable class that can be used as follows: `instanceOfOidcProvider.copyWith(...)` or like so:`instanceOfOidcProvider.copyWith.fieldName(...)`.
  // ignore: library_private_types_in_public_api
  _$OidcProviderCWProxy get copyWith => _$OidcProviderCWProxyImpl(this);
}

// **************************************************************************
// JsonSerializableGenerator
// **************************************************************************

OidcProvider _$OidcProviderFromJson(Map<String, dynamic> json) =>
    $checkedCreate(
      'OidcProvider',
      json,
      ($checkedConvert) {
        final val = OidcProvider(
          id: $checkedConvert('id', (v) => v as String?),
          idp: $checkedConvert('idp', (v) => v as String?),
          issuer: $checkedConvert('issuer', (v) => v as String?),
          clientId: $checkedConvert('client_id', (v) => v as String?),
          redirectUris: $checkedConvert('redirect_uris', (v) => v),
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
          allowedEmailDomains: $checkedConvert(
            'allowed_email_domains',
            (v) => (v as List<dynamic>?)?.map((e) => e as String).toList(),
          ),
        );
        return val;
      },
      fieldKeyMap: const {
        'clientId': 'client_id',
        'redirectUris': 'redirect_uris',
        'providerPreset': 'provider_preset',
        'jitProvision': 'jit_provision',
        'jitDefaultPlanId': 'jit_default_plan_id',
        'allowedEmailDomains': 'allowed_email_domains',
      },
    );

Map<String, dynamic> _$OidcProviderToJson(OidcProvider instance) =>
    <String, dynamic>{
      'id': ?instance.id,
      'idp': ?instance.idp,
      'issuer': ?instance.issuer,
      'client_id': ?instance.clientId,
      'redirect_uris': ?instance.redirectUris,
      'enabled': ?instance.enabled,
      'provider_preset': ?_$OidcProviderPresetEnumMap[instance.providerPreset],
      'jit_provision': ?instance.jitProvision,
      'jit_default_plan_id': ?instance.jitDefaultPlanId,
      'allowed_email_domains': ?instance.allowedEmailDomains,
    };

const _$OidcProviderPresetEnumMap = {
  OidcProviderPreset.OidcProviderPresetGeneric: 'generic',
  OidcProviderPreset.OidcProviderPresetGoogle: 'google',
  OidcProviderPreset.OidcProviderPresetOkta: 'okta',
  OidcProviderPreset.OidcProviderPresetEntra: 'entra',
  OidcProviderPreset.OidcProviderPresetFake: 'fake',
};
