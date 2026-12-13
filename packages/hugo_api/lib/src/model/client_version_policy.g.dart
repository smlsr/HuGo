// GENERATED CODE - DO NOT MODIFY BY HAND

part of 'client_version_policy.dart';

// **************************************************************************
// CopyWithGenerator
// **************************************************************************

abstract class _$ClientVersionPolicyCWProxy {
  ClientVersionPolicy platform(ClientPlatform platform);

  ClientVersionPolicy minSupportedVersion(String minSupportedVersion);

  ClientVersionPolicy recommendedVersion(String recommendedVersion);

  ClientVersionPolicy forceUpdate(bool forceUpdate);

  ClientVersionPolicy updateUrl(String updateUrl);

  ClientVersionPolicy releaseNotesUrl(String? releaseNotesUrl);

  ClientVersionPolicy message(String? message);

  ClientVersionPolicy updatedBy(String? updatedBy);

  ClientVersionPolicy updatedAt(DateTime updatedAt);

  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `ClientVersionPolicy(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// ClientVersionPolicy(...).copyWith(id: 12, name: "My name")
  /// ````
  ClientVersionPolicy call({
    ClientPlatform platform,
    String minSupportedVersion,
    String recommendedVersion,
    bool forceUpdate,
    String updateUrl,
    String? releaseNotesUrl,
    String? message,
    String? updatedBy,
    DateTime updatedAt,
  });
}

/// Proxy class for `copyWith` functionality. This is a callable class and can be used as follows: `instanceOfClientVersionPolicy.copyWith(...)`. Additionally contains functions for specific fields e.g. `instanceOfClientVersionPolicy.copyWith.fieldName(...)`
class _$ClientVersionPolicyCWProxyImpl implements _$ClientVersionPolicyCWProxy {
  const _$ClientVersionPolicyCWProxyImpl(this._value);

  final ClientVersionPolicy _value;

  @override
  ClientVersionPolicy platform(ClientPlatform platform) =>
      this(platform: platform);

  @override
  ClientVersionPolicy minSupportedVersion(String minSupportedVersion) =>
      this(minSupportedVersion: minSupportedVersion);

  @override
  ClientVersionPolicy recommendedVersion(String recommendedVersion) =>
      this(recommendedVersion: recommendedVersion);

  @override
  ClientVersionPolicy forceUpdate(bool forceUpdate) =>
      this(forceUpdate: forceUpdate);

  @override
  ClientVersionPolicy updateUrl(String updateUrl) => this(updateUrl: updateUrl);

  @override
  ClientVersionPolicy releaseNotesUrl(String? releaseNotesUrl) =>
      this(releaseNotesUrl: releaseNotesUrl);

  @override
  ClientVersionPolicy message(String? message) => this(message: message);

  @override
  ClientVersionPolicy updatedBy(String? updatedBy) =>
      this(updatedBy: updatedBy);

  @override
  ClientVersionPolicy updatedAt(DateTime updatedAt) =>
      this(updatedAt: updatedAt);

  @override
  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `ClientVersionPolicy(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// ClientVersionPolicy(...).copyWith(id: 12, name: "My name")
  /// ````
  ClientVersionPolicy call({
    Object? platform = const $CopyWithPlaceholder(),
    Object? minSupportedVersion = const $CopyWithPlaceholder(),
    Object? recommendedVersion = const $CopyWithPlaceholder(),
    Object? forceUpdate = const $CopyWithPlaceholder(),
    Object? updateUrl = const $CopyWithPlaceholder(),
    Object? releaseNotesUrl = const $CopyWithPlaceholder(),
    Object? message = const $CopyWithPlaceholder(),
    Object? updatedBy = const $CopyWithPlaceholder(),
    Object? updatedAt = const $CopyWithPlaceholder(),
  }) {
    return ClientVersionPolicy(
      platform: platform == const $CopyWithPlaceholder()
          ? _value.platform
          // ignore: cast_nullable_to_non_nullable
          : platform as ClientPlatform,
      minSupportedVersion: minSupportedVersion == const $CopyWithPlaceholder()
          ? _value.minSupportedVersion
          // ignore: cast_nullable_to_non_nullable
          : minSupportedVersion as String,
      recommendedVersion: recommendedVersion == const $CopyWithPlaceholder()
          ? _value.recommendedVersion
          // ignore: cast_nullable_to_non_nullable
          : recommendedVersion as String,
      forceUpdate: forceUpdate == const $CopyWithPlaceholder()
          ? _value.forceUpdate
          // ignore: cast_nullable_to_non_nullable
          : forceUpdate as bool,
      updateUrl: updateUrl == const $CopyWithPlaceholder()
          ? _value.updateUrl
          // ignore: cast_nullable_to_non_nullable
          : updateUrl as String,
      releaseNotesUrl: releaseNotesUrl == const $CopyWithPlaceholder()
          ? _value.releaseNotesUrl
          // ignore: cast_nullable_to_non_nullable
          : releaseNotesUrl as String?,
      message: message == const $CopyWithPlaceholder()
          ? _value.message
          // ignore: cast_nullable_to_non_nullable
          : message as String?,
      updatedBy: updatedBy == const $CopyWithPlaceholder()
          ? _value.updatedBy
          // ignore: cast_nullable_to_non_nullable
          : updatedBy as String?,
      updatedAt: updatedAt == const $CopyWithPlaceholder()
          ? _value.updatedAt
          // ignore: cast_nullable_to_non_nullable
          : updatedAt as DateTime,
    );
  }
}

extension $ClientVersionPolicyCopyWith on ClientVersionPolicy {
  /// Returns a callable class that can be used as follows: `instanceOfClientVersionPolicy.copyWith(...)` or like so:`instanceOfClientVersionPolicy.copyWith.fieldName(...)`.
  // ignore: library_private_types_in_public_api
  _$ClientVersionPolicyCWProxy get copyWith =>
      _$ClientVersionPolicyCWProxyImpl(this);
}

// **************************************************************************
// JsonSerializableGenerator
// **************************************************************************

ClientVersionPolicy _$ClientVersionPolicyFromJson(Map<String, dynamic> json) =>
    $checkedCreate(
      'ClientVersionPolicy',
      json,
      ($checkedConvert) {
        $checkKeys(
          json,
          requiredKeys: const [
            'platform',
            'min_supported_version',
            'recommended_version',
            'force_update',
            'update_url',
            'updated_at',
          ],
        );
        final val = ClientVersionPolicy(
          platform: $checkedConvert(
            'platform',
            (v) => $enumDecode(_$ClientPlatformEnumMap, v),
          ),
          minSupportedVersion: $checkedConvert(
            'min_supported_version',
            (v) => v as String,
          ),
          recommendedVersion: $checkedConvert(
            'recommended_version',
            (v) => v as String,
          ),
          forceUpdate: $checkedConvert('force_update', (v) => v as bool),
          updateUrl: $checkedConvert('update_url', (v) => v as String),
          releaseNotesUrl: $checkedConvert(
            'release_notes_url',
            (v) => v as String?,
          ),
          message: $checkedConvert('message', (v) => v as String?),
          updatedBy: $checkedConvert('updated_by', (v) => v as String?),
          updatedAt: $checkedConvert(
            'updated_at',
            (v) => DateTime.parse(v as String),
          ),
        );
        return val;
      },
      fieldKeyMap: const {
        'minSupportedVersion': 'min_supported_version',
        'recommendedVersion': 'recommended_version',
        'forceUpdate': 'force_update',
        'updateUrl': 'update_url',
        'releaseNotesUrl': 'release_notes_url',
        'updatedBy': 'updated_by',
        'updatedAt': 'updated_at',
      },
    );

Map<String, dynamic> _$ClientVersionPolicyToJson(
  ClientVersionPolicy instance,
) => <String, dynamic>{
  'platform': _$ClientPlatformEnumMap[instance.platform]!,
  'min_supported_version': instance.minSupportedVersion,
  'recommended_version': instance.recommendedVersion,
  'force_update': instance.forceUpdate,
  'update_url': instance.updateUrl,
  'release_notes_url': ?instance.releaseNotesUrl,
  'message': ?instance.message,
  'updated_by': ?instance.updatedBy,
  'updated_at': instance.updatedAt.toIso8601String(),
};

const _$ClientPlatformEnumMap = {
  ClientPlatform.macos: 'macos',
  ClientPlatform.windows: 'windows',
  ClientPlatform.linux: 'linux',
  ClientPlatform.ios: 'ios',
  ClientPlatform.android: 'android',
  ClientPlatform.web: 'web',
  ClientPlatform.hugod: 'hugod',
};
