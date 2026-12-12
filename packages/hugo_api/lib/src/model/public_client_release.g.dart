// GENERATED CODE - DO NOT MODIFY BY HAND

part of 'public_client_release.dart';

// **************************************************************************
// CopyWithGenerator
// **************************************************************************

abstract class _$PublicClientReleaseCWProxy {
  PublicClientRelease platform(String platform);

  PublicClientRelease channel(PublicClientChannel channel);

  PublicClientRelease version(String version);

  PublicClientRelease baseVersion(String baseVersion);

  PublicClientRelease releasedAt(String releasedAt);

  PublicClientRelease buildNumber(String? buildNumber);

  PublicClientRelease minSupportedVersion(String? minSupportedVersion);

  PublicClientRelease forceUpdateBelow(String? forceUpdateBelow);

  PublicClientRelease requirements(String? requirements);

  PublicClientRelease signing(String? signing);

  PublicClientRelease appcastUrl(String? appcastUrl);

  PublicClientRelease installCommand(String? installCommand);

  PublicClientRelease downloads(List<PublicClientDownload> downloads);

  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `PublicClientRelease(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// PublicClientRelease(...).copyWith(id: 12, name: "My name")
  /// ````
  PublicClientRelease call({
    String platform,
    PublicClientChannel channel,
    String version,
    String baseVersion,
    String releasedAt,
    String? buildNumber,
    String? minSupportedVersion,
    String? forceUpdateBelow,
    String? requirements,
    String? signing,
    String? appcastUrl,
    String? installCommand,
    List<PublicClientDownload> downloads,
  });
}

/// Proxy class for `copyWith` functionality. This is a callable class and can be used as follows: `instanceOfPublicClientRelease.copyWith(...)`. Additionally contains functions for specific fields e.g. `instanceOfPublicClientRelease.copyWith.fieldName(...)`
class _$PublicClientReleaseCWProxyImpl implements _$PublicClientReleaseCWProxy {
  const _$PublicClientReleaseCWProxyImpl(this._value);

  final PublicClientRelease _value;

  @override
  PublicClientRelease platform(String platform) => this(platform: platform);

  @override
  PublicClientRelease channel(PublicClientChannel channel) =>
      this(channel: channel);

  @override
  PublicClientRelease version(String version) => this(version: version);

  @override
  PublicClientRelease baseVersion(String baseVersion) =>
      this(baseVersion: baseVersion);

  @override
  PublicClientRelease releasedAt(String releasedAt) =>
      this(releasedAt: releasedAt);

  @override
  PublicClientRelease buildNumber(String? buildNumber) =>
      this(buildNumber: buildNumber);

  @override
  PublicClientRelease minSupportedVersion(String? minSupportedVersion) =>
      this(minSupportedVersion: minSupportedVersion);

  @override
  PublicClientRelease forceUpdateBelow(String? forceUpdateBelow) =>
      this(forceUpdateBelow: forceUpdateBelow);

  @override
  PublicClientRelease requirements(String? requirements) =>
      this(requirements: requirements);

  @override
  PublicClientRelease signing(String? signing) => this(signing: signing);

  @override
  PublicClientRelease appcastUrl(String? appcastUrl) =>
      this(appcastUrl: appcastUrl);

  @override
  PublicClientRelease installCommand(String? installCommand) =>
      this(installCommand: installCommand);

  @override
  PublicClientRelease downloads(List<PublicClientDownload> downloads) =>
      this(downloads: downloads);

  @override
  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `PublicClientRelease(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// PublicClientRelease(...).copyWith(id: 12, name: "My name")
  /// ````
  PublicClientRelease call({
    Object? platform = const $CopyWithPlaceholder(),
    Object? channel = const $CopyWithPlaceholder(),
    Object? version = const $CopyWithPlaceholder(),
    Object? baseVersion = const $CopyWithPlaceholder(),
    Object? releasedAt = const $CopyWithPlaceholder(),
    Object? buildNumber = const $CopyWithPlaceholder(),
    Object? minSupportedVersion = const $CopyWithPlaceholder(),
    Object? forceUpdateBelow = const $CopyWithPlaceholder(),
    Object? requirements = const $CopyWithPlaceholder(),
    Object? signing = const $CopyWithPlaceholder(),
    Object? appcastUrl = const $CopyWithPlaceholder(),
    Object? installCommand = const $CopyWithPlaceholder(),
    Object? downloads = const $CopyWithPlaceholder(),
  }) {
    return PublicClientRelease(
      platform: platform == const $CopyWithPlaceholder()
          ? _value.platform
          // ignore: cast_nullable_to_non_nullable
          : platform as String,
      channel: channel == const $CopyWithPlaceholder()
          ? _value.channel
          // ignore: cast_nullable_to_non_nullable
          : channel as PublicClientChannel,
      version: version == const $CopyWithPlaceholder()
          ? _value.version
          // ignore: cast_nullable_to_non_nullable
          : version as String,
      baseVersion: baseVersion == const $CopyWithPlaceholder()
          ? _value.baseVersion
          // ignore: cast_nullable_to_non_nullable
          : baseVersion as String,
      releasedAt: releasedAt == const $CopyWithPlaceholder()
          ? _value.releasedAt
          // ignore: cast_nullable_to_non_nullable
          : releasedAt as String,
      buildNumber: buildNumber == const $CopyWithPlaceholder()
          ? _value.buildNumber
          // ignore: cast_nullable_to_non_nullable
          : buildNumber as String?,
      minSupportedVersion: minSupportedVersion == const $CopyWithPlaceholder()
          ? _value.minSupportedVersion
          // ignore: cast_nullable_to_non_nullable
          : minSupportedVersion as String?,
      forceUpdateBelow: forceUpdateBelow == const $CopyWithPlaceholder()
          ? _value.forceUpdateBelow
          // ignore: cast_nullable_to_non_nullable
          : forceUpdateBelow as String?,
      requirements: requirements == const $CopyWithPlaceholder()
          ? _value.requirements
          // ignore: cast_nullable_to_non_nullable
          : requirements as String?,
      signing: signing == const $CopyWithPlaceholder()
          ? _value.signing
          // ignore: cast_nullable_to_non_nullable
          : signing as String?,
      appcastUrl: appcastUrl == const $CopyWithPlaceholder()
          ? _value.appcastUrl
          // ignore: cast_nullable_to_non_nullable
          : appcastUrl as String?,
      installCommand: installCommand == const $CopyWithPlaceholder()
          ? _value.installCommand
          // ignore: cast_nullable_to_non_nullable
          : installCommand as String?,
      downloads: downloads == const $CopyWithPlaceholder()
          ? _value.downloads
          // ignore: cast_nullable_to_non_nullable
          : downloads as List<PublicClientDownload>,
    );
  }
}

extension $PublicClientReleaseCopyWith on PublicClientRelease {
  /// Returns a callable class that can be used as follows: `instanceOfPublicClientRelease.copyWith(...)` or like so:`instanceOfPublicClientRelease.copyWith.fieldName(...)`.
  // ignore: library_private_types_in_public_api
  _$PublicClientReleaseCWProxy get copyWith =>
      _$PublicClientReleaseCWProxyImpl(this);
}

// **************************************************************************
// JsonSerializableGenerator
// **************************************************************************

PublicClientRelease _$PublicClientReleaseFromJson(
  Map<String, dynamic> json,
) => $checkedCreate('PublicClientRelease', json, ($checkedConvert) {
  $checkKeys(
    json,
    requiredKeys: const [
      'platform',
      'channel',
      'version',
      'baseVersion',
      'releasedAt',
      'downloads',
    ],
  );
  final val = PublicClientRelease(
    platform: $checkedConvert('platform', (v) => v as String),
    channel: $checkedConvert(
      'channel',
      (v) => $enumDecode(_$PublicClientChannelEnumMap, v),
    ),
    version: $checkedConvert('version', (v) => v as String),
    baseVersion: $checkedConvert('baseVersion', (v) => v as String),
    releasedAt: $checkedConvert('releasedAt', (v) => v as String),
    buildNumber: $checkedConvert('buildNumber', (v) => v as String?),
    minSupportedVersion: $checkedConvert(
      'minSupportedVersion',
      (v) => v as String?,
    ),
    forceUpdateBelow: $checkedConvert('forceUpdateBelow', (v) => v as String?),
    requirements: $checkedConvert('requirements', (v) => v as String?),
    signing: $checkedConvert('signing', (v) => v as String?),
    appcastUrl: $checkedConvert('appcastUrl', (v) => v as String?),
    installCommand: $checkedConvert('installCommand', (v) => v as String?),
    downloads: $checkedConvert(
      'downloads',
      (v) => (v as List<dynamic>)
          .map((e) => PublicClientDownload.fromJson(e as Map<String, dynamic>))
          .toList(),
    ),
  );
  return val;
});

Map<String, dynamic> _$PublicClientReleaseToJson(
  PublicClientRelease instance,
) => <String, dynamic>{
  'platform': instance.platform,
  'channel': _$PublicClientChannelEnumMap[instance.channel]!,
  'version': instance.version,
  'baseVersion': instance.baseVersion,
  'releasedAt': instance.releasedAt,
  'buildNumber': ?instance.buildNumber,
  'minSupportedVersion': ?instance.minSupportedVersion,
  'forceUpdateBelow': ?instance.forceUpdateBelow,
  'requirements': ?instance.requirements,
  'signing': ?instance.signing,
  'appcastUrl': ?instance.appcastUrl,
  'installCommand': ?instance.installCommand,
  'downloads': instance.downloads.map((e) => e.toJson()).toList(),
};

const _$PublicClientChannelEnumMap = {
  PublicClientChannel.stable: 'stable',
  PublicClientChannel.testflight: 'testflight',
  PublicClientChannel.beta: 'beta',
  PublicClientChannel.earlyAccess: 'early_access',
};
