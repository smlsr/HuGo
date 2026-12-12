// GENERATED CODE - DO NOT MODIFY BY HAND

part of 'platform_secret_metadata.dart';

// **************************************************************************
// CopyWithGenerator
// **************************************************************************

abstract class _$PlatformSecretMetadataCWProxy {
  PlatformSecretMetadata id(String? id);

  PlatformSecretMetadata name(String? name);

  PlatformSecretMetadata plane(String? plane);

  PlatformSecretMetadata provider(String? provider);

  PlatformSecretMetadata fingerprint(String? fingerprint);

  PlatformSecretMetadata version(String? version);

  PlatformSecretMetadata rotatedAt(DateTime? rotatedAt);

  PlatformSecretMetadata health(String? health);

  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `PlatformSecretMetadata(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// PlatformSecretMetadata(...).copyWith(id: 12, name: "My name")
  /// ````
  PlatformSecretMetadata call({
    String? id,
    String? name,
    String? plane,
    String? provider,
    String? fingerprint,
    String? version,
    DateTime? rotatedAt,
    String? health,
  });
}

/// Proxy class for `copyWith` functionality. This is a callable class and can be used as follows: `instanceOfPlatformSecretMetadata.copyWith(...)`. Additionally contains functions for specific fields e.g. `instanceOfPlatformSecretMetadata.copyWith.fieldName(...)`
class _$PlatformSecretMetadataCWProxyImpl
    implements _$PlatformSecretMetadataCWProxy {
  const _$PlatformSecretMetadataCWProxyImpl(this._value);

  final PlatformSecretMetadata _value;

  @override
  PlatformSecretMetadata id(String? id) => this(id: id);

  @override
  PlatformSecretMetadata name(String? name) => this(name: name);

  @override
  PlatformSecretMetadata plane(String? plane) => this(plane: plane);

  @override
  PlatformSecretMetadata provider(String? provider) => this(provider: provider);

  @override
  PlatformSecretMetadata fingerprint(String? fingerprint) =>
      this(fingerprint: fingerprint);

  @override
  PlatformSecretMetadata version(String? version) => this(version: version);

  @override
  PlatformSecretMetadata rotatedAt(DateTime? rotatedAt) =>
      this(rotatedAt: rotatedAt);

  @override
  PlatformSecretMetadata health(String? health) => this(health: health);

  @override
  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `PlatformSecretMetadata(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// PlatformSecretMetadata(...).copyWith(id: 12, name: "My name")
  /// ````
  PlatformSecretMetadata call({
    Object? id = const $CopyWithPlaceholder(),
    Object? name = const $CopyWithPlaceholder(),
    Object? plane = const $CopyWithPlaceholder(),
    Object? provider = const $CopyWithPlaceholder(),
    Object? fingerprint = const $CopyWithPlaceholder(),
    Object? version = const $CopyWithPlaceholder(),
    Object? rotatedAt = const $CopyWithPlaceholder(),
    Object? health = const $CopyWithPlaceholder(),
  }) {
    return PlatformSecretMetadata(
      id: id == const $CopyWithPlaceholder()
          ? _value.id
          // ignore: cast_nullable_to_non_nullable
          : id as String?,
      name: name == const $CopyWithPlaceholder()
          ? _value.name
          // ignore: cast_nullable_to_non_nullable
          : name as String?,
      plane: plane == const $CopyWithPlaceholder()
          ? _value.plane
          // ignore: cast_nullable_to_non_nullable
          : plane as String?,
      provider: provider == const $CopyWithPlaceholder()
          ? _value.provider
          // ignore: cast_nullable_to_non_nullable
          : provider as String?,
      fingerprint: fingerprint == const $CopyWithPlaceholder()
          ? _value.fingerprint
          // ignore: cast_nullable_to_non_nullable
          : fingerprint as String?,
      version: version == const $CopyWithPlaceholder()
          ? _value.version
          // ignore: cast_nullable_to_non_nullable
          : version as String?,
      rotatedAt: rotatedAt == const $CopyWithPlaceholder()
          ? _value.rotatedAt
          // ignore: cast_nullable_to_non_nullable
          : rotatedAt as DateTime?,
      health: health == const $CopyWithPlaceholder()
          ? _value.health
          // ignore: cast_nullable_to_non_nullable
          : health as String?,
    );
  }
}

extension $PlatformSecretMetadataCopyWith on PlatformSecretMetadata {
  /// Returns a callable class that can be used as follows: `instanceOfPlatformSecretMetadata.copyWith(...)` or like so:`instanceOfPlatformSecretMetadata.copyWith.fieldName(...)`.
  // ignore: library_private_types_in_public_api
  _$PlatformSecretMetadataCWProxy get copyWith =>
      _$PlatformSecretMetadataCWProxyImpl(this);
}

// **************************************************************************
// JsonSerializableGenerator
// **************************************************************************

PlatformSecretMetadata _$PlatformSecretMetadataFromJson(
  Map<String, dynamic> json,
) => $checkedCreate('PlatformSecretMetadata', json, ($checkedConvert) {
  final val = PlatformSecretMetadata(
    id: $checkedConvert('id', (v) => v as String?),
    name: $checkedConvert('name', (v) => v as String?),
    plane: $checkedConvert('plane', (v) => v as String?),
    provider: $checkedConvert('provider', (v) => v as String?),
    fingerprint: $checkedConvert('fingerprint', (v) => v as String?),
    version: $checkedConvert('version', (v) => v as String?),
    rotatedAt: $checkedConvert(
      'rotated_at',
      (v) => v == null ? null : DateTime.parse(v as String),
    ),
    health: $checkedConvert('health', (v) => v as String?),
  );
  return val;
}, fieldKeyMap: const {'rotatedAt': 'rotated_at'});

Map<String, dynamic> _$PlatformSecretMetadataToJson(
  PlatformSecretMetadata instance,
) => <String, dynamic>{
  'id': ?instance.id,
  'name': ?instance.name,
  'plane': ?instance.plane,
  'provider': ?instance.provider,
  'fingerprint': ?instance.fingerprint,
  'version': ?instance.version,
  'rotated_at': ?instance.rotatedAt?.toIso8601String(),
  'health': ?instance.health,
};
