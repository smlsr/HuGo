// GENERATED CODE - DO NOT MODIFY BY HAND

part of 'public_platform_status.dart';

// **************************************************************************
// CopyWithGenerator
// **************************************************************************

abstract class _$PublicPlatformStatusCWProxy {
  PublicPlatformStatus schemaVersion(int schemaVersion);

  PublicPlatformStatus generatedAt(DateTime generatedAt);

  PublicPlatformStatus links(PublicPlatformLinks links);

  PublicPlatformStatus cloud(PublicCloudStatus cloud);

  PublicPlatformStatus clients(PublicClientsCatalog clients);

  PublicPlatformStatus changelog(List<PublicChangelogEntry> changelog);

  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `PublicPlatformStatus(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// PublicPlatformStatus(...).copyWith(id: 12, name: "My name")
  /// ````
  PublicPlatformStatus call({
    int schemaVersion,
    DateTime generatedAt,
    PublicPlatformLinks links,
    PublicCloudStatus cloud,
    PublicClientsCatalog clients,
    List<PublicChangelogEntry> changelog,
  });
}

/// Proxy class for `copyWith` functionality. This is a callable class and can be used as follows: `instanceOfPublicPlatformStatus.copyWith(...)`. Additionally contains functions for specific fields e.g. `instanceOfPublicPlatformStatus.copyWith.fieldName(...)`
class _$PublicPlatformStatusCWProxyImpl
    implements _$PublicPlatformStatusCWProxy {
  const _$PublicPlatformStatusCWProxyImpl(this._value);

  final PublicPlatformStatus _value;

  @override
  PublicPlatformStatus schemaVersion(int schemaVersion) =>
      this(schemaVersion: schemaVersion);

  @override
  PublicPlatformStatus generatedAt(DateTime generatedAt) =>
      this(generatedAt: generatedAt);

  @override
  PublicPlatformStatus links(PublicPlatformLinks links) => this(links: links);

  @override
  PublicPlatformStatus cloud(PublicCloudStatus cloud) => this(cloud: cloud);

  @override
  PublicPlatformStatus clients(PublicClientsCatalog clients) =>
      this(clients: clients);

  @override
  PublicPlatformStatus changelog(List<PublicChangelogEntry> changelog) =>
      this(changelog: changelog);

  @override
  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `PublicPlatformStatus(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// PublicPlatformStatus(...).copyWith(id: 12, name: "My name")
  /// ````
  PublicPlatformStatus call({
    Object? schemaVersion = const $CopyWithPlaceholder(),
    Object? generatedAt = const $CopyWithPlaceholder(),
    Object? links = const $CopyWithPlaceholder(),
    Object? cloud = const $CopyWithPlaceholder(),
    Object? clients = const $CopyWithPlaceholder(),
    Object? changelog = const $CopyWithPlaceholder(),
  }) {
    return PublicPlatformStatus(
      schemaVersion: schemaVersion == const $CopyWithPlaceholder()
          ? _value.schemaVersion
          // ignore: cast_nullable_to_non_nullable
          : schemaVersion as int,
      generatedAt: generatedAt == const $CopyWithPlaceholder()
          ? _value.generatedAt
          // ignore: cast_nullable_to_non_nullable
          : generatedAt as DateTime,
      links: links == const $CopyWithPlaceholder()
          ? _value.links
          // ignore: cast_nullable_to_non_nullable
          : links as PublicPlatformLinks,
      cloud: cloud == const $CopyWithPlaceholder()
          ? _value.cloud
          // ignore: cast_nullable_to_non_nullable
          : cloud as PublicCloudStatus,
      clients: clients == const $CopyWithPlaceholder()
          ? _value.clients
          // ignore: cast_nullable_to_non_nullable
          : clients as PublicClientsCatalog,
      changelog: changelog == const $CopyWithPlaceholder()
          ? _value.changelog
          // ignore: cast_nullable_to_non_nullable
          : changelog as List<PublicChangelogEntry>,
    );
  }
}

extension $PublicPlatformStatusCopyWith on PublicPlatformStatus {
  /// Returns a callable class that can be used as follows: `instanceOfPublicPlatformStatus.copyWith(...)` or like so:`instanceOfPublicPlatformStatus.copyWith.fieldName(...)`.
  // ignore: library_private_types_in_public_api
  _$PublicPlatformStatusCWProxy get copyWith =>
      _$PublicPlatformStatusCWProxyImpl(this);
}

// **************************************************************************
// JsonSerializableGenerator
// **************************************************************************

PublicPlatformStatus _$PublicPlatformStatusFromJson(
  Map<String, dynamic> json,
) => $checkedCreate('PublicPlatformStatus', json, ($checkedConvert) {
  $checkKeys(
    json,
    requiredKeys: const [
      'schemaVersion',
      'generatedAt',
      'links',
      'cloud',
      'clients',
      'changelog',
    ],
  );
  final val = PublicPlatformStatus(
    schemaVersion: $checkedConvert('schemaVersion', (v) => (v as num).toInt()),
    generatedAt: $checkedConvert(
      'generatedAt',
      (v) => DateTime.parse(v as String),
    ),
    links: $checkedConvert(
      'links',
      (v) => PublicPlatformLinks.fromJson(v as Map<String, dynamic>),
    ),
    cloud: $checkedConvert(
      'cloud',
      (v) => PublicCloudStatus.fromJson(v as Map<String, dynamic>),
    ),
    clients: $checkedConvert(
      'clients',
      (v) => PublicClientsCatalog.fromJson(v as Map<String, dynamic>),
    ),
    changelog: $checkedConvert(
      'changelog',
      (v) => (v as List<dynamic>)
          .map((e) => PublicChangelogEntry.fromJson(e as Map<String, dynamic>))
          .toList(),
    ),
  );
  return val;
});

Map<String, dynamic> _$PublicPlatformStatusToJson(
  PublicPlatformStatus instance,
) => <String, dynamic>{
  'schemaVersion': instance.schemaVersion,
  'generatedAt': instance.generatedAt.toIso8601String(),
  'links': instance.links.toJson(),
  'cloud': instance.cloud.toJson(),
  'clients': instance.clients.toJson(),
  'changelog': instance.changelog.map((e) => e.toJson()).toList(),
};
