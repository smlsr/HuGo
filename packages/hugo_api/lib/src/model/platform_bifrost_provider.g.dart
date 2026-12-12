// GENERATED CODE - DO NOT MODIFY BY HAND

part of 'platform_bifrost_provider.dart';

// **************************************************************************
// CopyWithGenerator
// **************************************************************************

abstract class _$PlatformBifrostProviderCWProxy {
  PlatformBifrostProvider providerId(String? providerId);

  PlatformBifrostProvider provider(String? provider);

  PlatformBifrostProvider credentialSource(String? credentialSource);

  PlatformBifrostProvider health(String? health);

  PlatformBifrostProvider fingerprint(String? fingerprint);

  PlatformBifrostProvider rotatedAt(DateTime? rotatedAt);

  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `PlatformBifrostProvider(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// PlatformBifrostProvider(...).copyWith(id: 12, name: "My name")
  /// ````
  PlatformBifrostProvider call({
    String? providerId,
    String? provider,
    String? credentialSource,
    String? health,
    String? fingerprint,
    DateTime? rotatedAt,
  });
}

/// Proxy class for `copyWith` functionality. This is a callable class and can be used as follows: `instanceOfPlatformBifrostProvider.copyWith(...)`. Additionally contains functions for specific fields e.g. `instanceOfPlatformBifrostProvider.copyWith.fieldName(...)`
class _$PlatformBifrostProviderCWProxyImpl
    implements _$PlatformBifrostProviderCWProxy {
  const _$PlatformBifrostProviderCWProxyImpl(this._value);

  final PlatformBifrostProvider _value;

  @override
  PlatformBifrostProvider providerId(String? providerId) =>
      this(providerId: providerId);

  @override
  PlatformBifrostProvider provider(String? provider) =>
      this(provider: provider);

  @override
  PlatformBifrostProvider credentialSource(String? credentialSource) =>
      this(credentialSource: credentialSource);

  @override
  PlatformBifrostProvider health(String? health) => this(health: health);

  @override
  PlatformBifrostProvider fingerprint(String? fingerprint) =>
      this(fingerprint: fingerprint);

  @override
  PlatformBifrostProvider rotatedAt(DateTime? rotatedAt) =>
      this(rotatedAt: rotatedAt);

  @override
  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `PlatformBifrostProvider(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// PlatformBifrostProvider(...).copyWith(id: 12, name: "My name")
  /// ````
  PlatformBifrostProvider call({
    Object? providerId = const $CopyWithPlaceholder(),
    Object? provider = const $CopyWithPlaceholder(),
    Object? credentialSource = const $CopyWithPlaceholder(),
    Object? health = const $CopyWithPlaceholder(),
    Object? fingerprint = const $CopyWithPlaceholder(),
    Object? rotatedAt = const $CopyWithPlaceholder(),
  }) {
    return PlatformBifrostProvider(
      providerId: providerId == const $CopyWithPlaceholder()
          ? _value.providerId
          // ignore: cast_nullable_to_non_nullable
          : providerId as String?,
      provider: provider == const $CopyWithPlaceholder()
          ? _value.provider
          // ignore: cast_nullable_to_non_nullable
          : provider as String?,
      credentialSource: credentialSource == const $CopyWithPlaceholder()
          ? _value.credentialSource
          // ignore: cast_nullable_to_non_nullable
          : credentialSource as String?,
      health: health == const $CopyWithPlaceholder()
          ? _value.health
          // ignore: cast_nullable_to_non_nullable
          : health as String?,
      fingerprint: fingerprint == const $CopyWithPlaceholder()
          ? _value.fingerprint
          // ignore: cast_nullable_to_non_nullable
          : fingerprint as String?,
      rotatedAt: rotatedAt == const $CopyWithPlaceholder()
          ? _value.rotatedAt
          // ignore: cast_nullable_to_non_nullable
          : rotatedAt as DateTime?,
    );
  }
}

extension $PlatformBifrostProviderCopyWith on PlatformBifrostProvider {
  /// Returns a callable class that can be used as follows: `instanceOfPlatformBifrostProvider.copyWith(...)` or like so:`instanceOfPlatformBifrostProvider.copyWith.fieldName(...)`.
  // ignore: library_private_types_in_public_api
  _$PlatformBifrostProviderCWProxy get copyWith =>
      _$PlatformBifrostProviderCWProxyImpl(this);
}

// **************************************************************************
// JsonSerializableGenerator
// **************************************************************************

PlatformBifrostProvider _$PlatformBifrostProviderFromJson(
  Map<String, dynamic> json,
) => $checkedCreate(
  'PlatformBifrostProvider',
  json,
  ($checkedConvert) {
    final val = PlatformBifrostProvider(
      providerId: $checkedConvert('provider_id', (v) => v as String?),
      provider: $checkedConvert('provider', (v) => v as String?),
      credentialSource: $checkedConvert(
        'credential_source',
        (v) => v as String?,
      ),
      health: $checkedConvert('health', (v) => v as String?),
      fingerprint: $checkedConvert('fingerprint', (v) => v as String?),
      rotatedAt: $checkedConvert(
        'rotated_at',
        (v) => v == null ? null : DateTime.parse(v as String),
      ),
    );
    return val;
  },
  fieldKeyMap: const {
    'providerId': 'provider_id',
    'credentialSource': 'credential_source',
    'rotatedAt': 'rotated_at',
  },
);

Map<String, dynamic> _$PlatformBifrostProviderToJson(
  PlatformBifrostProvider instance,
) => <String, dynamic>{
  'provider_id': ?instance.providerId,
  'provider': ?instance.provider,
  'credential_source': ?instance.credentialSource,
  'health': ?instance.health,
  'fingerprint': ?instance.fingerprint,
  'rotated_at': ?instance.rotatedAt?.toIso8601String(),
};
