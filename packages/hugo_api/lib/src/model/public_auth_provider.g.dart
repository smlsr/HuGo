// GENERATED CODE - DO NOT MODIFY BY HAND

part of 'public_auth_provider.dart';

// **************************************************************************
// CopyWithGenerator
// **************************************************************************

abstract class _$PublicAuthProviderCWProxy {
  PublicAuthProvider idp(String idp);

  PublicAuthProvider displayName(String displayName);

  PublicAuthProvider providerPreset(OidcProviderPreset providerPreset);

  PublicAuthProvider jitProvision(bool jitProvision);

  PublicAuthProvider startUrl(String startUrl);

  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `PublicAuthProvider(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// PublicAuthProvider(...).copyWith(id: 12, name: "My name")
  /// ````
  PublicAuthProvider call({
    String idp,
    String displayName,
    OidcProviderPreset providerPreset,
    bool jitProvision,
    String startUrl,
  });
}

/// Proxy class for `copyWith` functionality. This is a callable class and can be used as follows: `instanceOfPublicAuthProvider.copyWith(...)`. Additionally contains functions for specific fields e.g. `instanceOfPublicAuthProvider.copyWith.fieldName(...)`
class _$PublicAuthProviderCWProxyImpl implements _$PublicAuthProviderCWProxy {
  const _$PublicAuthProviderCWProxyImpl(this._value);

  final PublicAuthProvider _value;

  @override
  PublicAuthProvider idp(String idp) => this(idp: idp);

  @override
  PublicAuthProvider displayName(String displayName) =>
      this(displayName: displayName);

  @override
  PublicAuthProvider providerPreset(OidcProviderPreset providerPreset) =>
      this(providerPreset: providerPreset);

  @override
  PublicAuthProvider jitProvision(bool jitProvision) =>
      this(jitProvision: jitProvision);

  @override
  PublicAuthProvider startUrl(String startUrl) => this(startUrl: startUrl);

  @override
  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `PublicAuthProvider(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// PublicAuthProvider(...).copyWith(id: 12, name: "My name")
  /// ````
  PublicAuthProvider call({
    Object? idp = const $CopyWithPlaceholder(),
    Object? displayName = const $CopyWithPlaceholder(),
    Object? providerPreset = const $CopyWithPlaceholder(),
    Object? jitProvision = const $CopyWithPlaceholder(),
    Object? startUrl = const $CopyWithPlaceholder(),
  }) {
    return PublicAuthProvider(
      idp: idp == const $CopyWithPlaceholder()
          ? _value.idp
          // ignore: cast_nullable_to_non_nullable
          : idp as String,
      displayName: displayName == const $CopyWithPlaceholder()
          ? _value.displayName
          // ignore: cast_nullable_to_non_nullable
          : displayName as String,
      providerPreset: providerPreset == const $CopyWithPlaceholder()
          ? _value.providerPreset
          // ignore: cast_nullable_to_non_nullable
          : providerPreset as OidcProviderPreset,
      jitProvision: jitProvision == const $CopyWithPlaceholder()
          ? _value.jitProvision
          // ignore: cast_nullable_to_non_nullable
          : jitProvision as bool,
      startUrl: startUrl == const $CopyWithPlaceholder()
          ? _value.startUrl
          // ignore: cast_nullable_to_non_nullable
          : startUrl as String,
    );
  }
}

extension $PublicAuthProviderCopyWith on PublicAuthProvider {
  /// Returns a callable class that can be used as follows: `instanceOfPublicAuthProvider.copyWith(...)` or like so:`instanceOfPublicAuthProvider.copyWith.fieldName(...)`.
  // ignore: library_private_types_in_public_api
  _$PublicAuthProviderCWProxy get copyWith =>
      _$PublicAuthProviderCWProxyImpl(this);
}

// **************************************************************************
// JsonSerializableGenerator
// **************************************************************************

PublicAuthProvider _$PublicAuthProviderFromJson(Map<String, dynamic> json) =>
    $checkedCreate(
      'PublicAuthProvider',
      json,
      ($checkedConvert) {
        $checkKeys(
          json,
          requiredKeys: const [
            'idp',
            'display_name',
            'provider_preset',
            'jit_provision',
            'start_url',
          ],
        );
        final val = PublicAuthProvider(
          idp: $checkedConvert('idp', (v) => v as String),
          displayName: $checkedConvert('display_name', (v) => v as String),
          providerPreset: $checkedConvert(
            'provider_preset',
            (v) => $enumDecode(_$OidcProviderPresetEnumMap, v),
          ),
          jitProvision: $checkedConvert('jit_provision', (v) => v as bool),
          startUrl: $checkedConvert('start_url', (v) => v as String),
        );
        return val;
      },
      fieldKeyMap: const {
        'displayName': 'display_name',
        'providerPreset': 'provider_preset',
        'jitProvision': 'jit_provision',
        'startUrl': 'start_url',
      },
    );

Map<String, dynamic> _$PublicAuthProviderToJson(PublicAuthProvider instance) =>
    <String, dynamic>{
      'idp': instance.idp,
      'display_name': instance.displayName,
      'provider_preset': _$OidcProviderPresetEnumMap[instance.providerPreset]!,
      'jit_provision': instance.jitProvision,
      'start_url': instance.startUrl,
    };

const _$OidcProviderPresetEnumMap = {
  OidcProviderPreset.OidcProviderPresetGeneric: 'generic',
  OidcProviderPreset.OidcProviderPresetGoogle: 'google',
  OidcProviderPreset.OidcProviderPresetOkta: 'okta',
  OidcProviderPreset.OidcProviderPresetEntra: 'entra',
  OidcProviderPreset.OidcProviderPresetFake: 'fake',
};
