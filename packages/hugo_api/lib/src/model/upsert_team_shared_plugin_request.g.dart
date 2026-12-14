// GENERATED CODE - DO NOT MODIFY BY HAND

part of 'upsert_team_shared_plugin_request.dart';

// **************************************************************************
// CopyWithGenerator
// **************************************************************************

abstract class _$UpsertTeamSharedPluginRequestCWProxy {
  UpsertTeamSharedPluginRequest pluginName(String pluginName);

  UpsertTeamSharedPluginRequest displayName(String displayName);

  UpsertTeamSharedPluginRequest description(String? description);

  UpsertTeamSharedPluginRequest pinnedVersion(String? pinnedVersion);

  UpsertTeamSharedPluginRequest enabled(bool? enabled);

  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `UpsertTeamSharedPluginRequest(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// UpsertTeamSharedPluginRequest(...).copyWith(id: 12, name: "My name")
  /// ````
  UpsertTeamSharedPluginRequest call({
    String pluginName,
    String displayName,
    String? description,
    String? pinnedVersion,
    bool? enabled,
  });
}

/// Proxy class for `copyWith` functionality. This is a callable class and can be used as follows: `instanceOfUpsertTeamSharedPluginRequest.copyWith(...)`. Additionally contains functions for specific fields e.g. `instanceOfUpsertTeamSharedPluginRequest.copyWith.fieldName(...)`
class _$UpsertTeamSharedPluginRequestCWProxyImpl
    implements _$UpsertTeamSharedPluginRequestCWProxy {
  const _$UpsertTeamSharedPluginRequestCWProxyImpl(this._value);

  final UpsertTeamSharedPluginRequest _value;

  @override
  UpsertTeamSharedPluginRequest pluginName(String pluginName) =>
      this(pluginName: pluginName);

  @override
  UpsertTeamSharedPluginRequest displayName(String displayName) =>
      this(displayName: displayName);

  @override
  UpsertTeamSharedPluginRequest description(String? description) =>
      this(description: description);

  @override
  UpsertTeamSharedPluginRequest pinnedVersion(String? pinnedVersion) =>
      this(pinnedVersion: pinnedVersion);

  @override
  UpsertTeamSharedPluginRequest enabled(bool? enabled) =>
      this(enabled: enabled);

  @override
  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `UpsertTeamSharedPluginRequest(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// UpsertTeamSharedPluginRequest(...).copyWith(id: 12, name: "My name")
  /// ````
  UpsertTeamSharedPluginRequest call({
    Object? pluginName = const $CopyWithPlaceholder(),
    Object? displayName = const $CopyWithPlaceholder(),
    Object? description = const $CopyWithPlaceholder(),
    Object? pinnedVersion = const $CopyWithPlaceholder(),
    Object? enabled = const $CopyWithPlaceholder(),
  }) {
    return UpsertTeamSharedPluginRequest(
      pluginName: pluginName == const $CopyWithPlaceholder()
          ? _value.pluginName
          // ignore: cast_nullable_to_non_nullable
          : pluginName as String,
      displayName: displayName == const $CopyWithPlaceholder()
          ? _value.displayName
          // ignore: cast_nullable_to_non_nullable
          : displayName as String,
      description: description == const $CopyWithPlaceholder()
          ? _value.description
          // ignore: cast_nullable_to_non_nullable
          : description as String?,
      pinnedVersion: pinnedVersion == const $CopyWithPlaceholder()
          ? _value.pinnedVersion
          // ignore: cast_nullable_to_non_nullable
          : pinnedVersion as String?,
      enabled: enabled == const $CopyWithPlaceholder()
          ? _value.enabled
          // ignore: cast_nullable_to_non_nullable
          : enabled as bool?,
    );
  }
}

extension $UpsertTeamSharedPluginRequestCopyWith
    on UpsertTeamSharedPluginRequest {
  /// Returns a callable class that can be used as follows: `instanceOfUpsertTeamSharedPluginRequest.copyWith(...)` or like so:`instanceOfUpsertTeamSharedPluginRequest.copyWith.fieldName(...)`.
  // ignore: library_private_types_in_public_api
  _$UpsertTeamSharedPluginRequestCWProxy get copyWith =>
      _$UpsertTeamSharedPluginRequestCWProxyImpl(this);
}

// **************************************************************************
// JsonSerializableGenerator
// **************************************************************************

UpsertTeamSharedPluginRequest _$UpsertTeamSharedPluginRequestFromJson(
  Map<String, dynamic> json,
) => $checkedCreate(
  'UpsertTeamSharedPluginRequest',
  json,
  ($checkedConvert) {
    $checkKeys(json, requiredKeys: const ['plugin_name', 'display_name']);
    final val = UpsertTeamSharedPluginRequest(
      pluginName: $checkedConvert('plugin_name', (v) => v as String),
      displayName: $checkedConvert('display_name', (v) => v as String),
      description: $checkedConvert('description', (v) => v as String?),
      pinnedVersion: $checkedConvert('pinned_version', (v) => v as String?),
      enabled: $checkedConvert('enabled', (v) => v as bool?),
    );
    return val;
  },
  fieldKeyMap: const {
    'pluginName': 'plugin_name',
    'displayName': 'display_name',
    'pinnedVersion': 'pinned_version',
  },
);

Map<String, dynamic> _$UpsertTeamSharedPluginRequestToJson(
  UpsertTeamSharedPluginRequest instance,
) => <String, dynamic>{
  'plugin_name': instance.pluginName,
  'display_name': instance.displayName,
  'description': ?instance.description,
  'pinned_version': ?instance.pinnedVersion,
  'enabled': ?instance.enabled,
};
