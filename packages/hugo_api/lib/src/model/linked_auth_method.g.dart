// GENERATED CODE - DO NOT MODIFY BY HAND

part of 'linked_auth_method.dart';

// **************************************************************************
// CopyWithGenerator
// **************************************************************************

abstract class _$LinkedAuthMethodCWProxy {
  LinkedAuthMethod id(String id);

  LinkedAuthMethod idp(String idp);

  LinkedAuthMethod providerPreset(OidcProviderPreset providerPreset);

  LinkedAuthMethod email(String email);

  LinkedAuthMethod verified(bool verified);

  LinkedAuthMethod linkedAt(DateTime linkedAt);

  LinkedAuthMethod lastUsedAt(DateTime? lastUsedAt);

  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `LinkedAuthMethod(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// LinkedAuthMethod(...).copyWith(id: 12, name: "My name")
  /// ````
  LinkedAuthMethod call({
    String id,
    String idp,
    OidcProviderPreset providerPreset,
    String email,
    bool verified,
    DateTime linkedAt,
    DateTime? lastUsedAt,
  });
}

/// Proxy class for `copyWith` functionality. This is a callable class and can be used as follows: `instanceOfLinkedAuthMethod.copyWith(...)`. Additionally contains functions for specific fields e.g. `instanceOfLinkedAuthMethod.copyWith.fieldName(...)`
class _$LinkedAuthMethodCWProxyImpl implements _$LinkedAuthMethodCWProxy {
  const _$LinkedAuthMethodCWProxyImpl(this._value);

  final LinkedAuthMethod _value;

  @override
  LinkedAuthMethod id(String id) => this(id: id);

  @override
  LinkedAuthMethod idp(String idp) => this(idp: idp);

  @override
  LinkedAuthMethod providerPreset(OidcProviderPreset providerPreset) =>
      this(providerPreset: providerPreset);

  @override
  LinkedAuthMethod email(String email) => this(email: email);

  @override
  LinkedAuthMethod verified(bool verified) => this(verified: verified);

  @override
  LinkedAuthMethod linkedAt(DateTime linkedAt) => this(linkedAt: linkedAt);

  @override
  LinkedAuthMethod lastUsedAt(DateTime? lastUsedAt) =>
      this(lastUsedAt: lastUsedAt);

  @override
  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `LinkedAuthMethod(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// LinkedAuthMethod(...).copyWith(id: 12, name: "My name")
  /// ````
  LinkedAuthMethod call({
    Object? id = const $CopyWithPlaceholder(),
    Object? idp = const $CopyWithPlaceholder(),
    Object? providerPreset = const $CopyWithPlaceholder(),
    Object? email = const $CopyWithPlaceholder(),
    Object? verified = const $CopyWithPlaceholder(),
    Object? linkedAt = const $CopyWithPlaceholder(),
    Object? lastUsedAt = const $CopyWithPlaceholder(),
  }) {
    return LinkedAuthMethod(
      id: id == const $CopyWithPlaceholder()
          ? _value.id
          // ignore: cast_nullable_to_non_nullable
          : id as String,
      idp: idp == const $CopyWithPlaceholder()
          ? _value.idp
          // ignore: cast_nullable_to_non_nullable
          : idp as String,
      providerPreset: providerPreset == const $CopyWithPlaceholder()
          ? _value.providerPreset
          // ignore: cast_nullable_to_non_nullable
          : providerPreset as OidcProviderPreset,
      email: email == const $CopyWithPlaceholder()
          ? _value.email
          // ignore: cast_nullable_to_non_nullable
          : email as String,
      verified: verified == const $CopyWithPlaceholder()
          ? _value.verified
          // ignore: cast_nullable_to_non_nullable
          : verified as bool,
      linkedAt: linkedAt == const $CopyWithPlaceholder()
          ? _value.linkedAt
          // ignore: cast_nullable_to_non_nullable
          : linkedAt as DateTime,
      lastUsedAt: lastUsedAt == const $CopyWithPlaceholder()
          ? _value.lastUsedAt
          // ignore: cast_nullable_to_non_nullable
          : lastUsedAt as DateTime?,
    );
  }
}

extension $LinkedAuthMethodCopyWith on LinkedAuthMethod {
  /// Returns a callable class that can be used as follows: `instanceOfLinkedAuthMethod.copyWith(...)` or like so:`instanceOfLinkedAuthMethod.copyWith.fieldName(...)`.
  // ignore: library_private_types_in_public_api
  _$LinkedAuthMethodCWProxy get copyWith => _$LinkedAuthMethodCWProxyImpl(this);
}

// **************************************************************************
// JsonSerializableGenerator
// **************************************************************************

LinkedAuthMethod _$LinkedAuthMethodFromJson(Map<String, dynamic> json) =>
    $checkedCreate(
      'LinkedAuthMethod',
      json,
      ($checkedConvert) {
        $checkKeys(
          json,
          requiredKeys: const [
            'id',
            'idp',
            'provider_preset',
            'email',
            'verified',
            'linked_at',
          ],
        );
        final val = LinkedAuthMethod(
          id: $checkedConvert('id', (v) => v as String),
          idp: $checkedConvert('idp', (v) => v as String),
          providerPreset: $checkedConvert(
            'provider_preset',
            (v) => $enumDecode(_$OidcProviderPresetEnumMap, v),
          ),
          email: $checkedConvert('email', (v) => v as String),
          verified: $checkedConvert('verified', (v) => v as bool),
          linkedAt: $checkedConvert(
            'linked_at',
            (v) => DateTime.parse(v as String),
          ),
          lastUsedAt: $checkedConvert(
            'last_used_at',
            (v) => v == null ? null : DateTime.parse(v as String),
          ),
        );
        return val;
      },
      fieldKeyMap: const {
        'providerPreset': 'provider_preset',
        'linkedAt': 'linked_at',
        'lastUsedAt': 'last_used_at',
      },
    );

Map<String, dynamic> _$LinkedAuthMethodToJson(LinkedAuthMethod instance) =>
    <String, dynamic>{
      'id': instance.id,
      'idp': instance.idp,
      'provider_preset': _$OidcProviderPresetEnumMap[instance.providerPreset]!,
      'email': instance.email,
      'verified': instance.verified,
      'linked_at': instance.linkedAt.toIso8601String(),
      'last_used_at': ?instance.lastUsedAt?.toIso8601String(),
    };

const _$OidcProviderPresetEnumMap = {
  OidcProviderPreset.OidcProviderPresetGeneric: 'generic',
  OidcProviderPreset.OidcProviderPresetGoogle: 'google',
  OidcProviderPreset.OidcProviderPresetOkta: 'okta',
  OidcProviderPreset.OidcProviderPresetEntra: 'entra',
  OidcProviderPreset.OidcProviderPresetFake: 'fake',
};
