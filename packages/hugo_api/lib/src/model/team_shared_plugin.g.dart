// GENERATED CODE - DO NOT MODIFY BY HAND

part of 'team_shared_plugin.dart';

// **************************************************************************
// CopyWithGenerator
// **************************************************************************

abstract class _$TeamSharedPluginCWProxy {
  TeamSharedPlugin id(String id);

  TeamSharedPlugin accountId(String accountId);

  TeamSharedPlugin pluginName(String pluginName);

  TeamSharedPlugin displayName(String displayName);

  TeamSharedPlugin description(String description);

  TeamSharedPlugin pinnedVersion(String pinnedVersion);

  TeamSharedPlugin enabled(bool enabled);

  TeamSharedPlugin updatedBy(String updatedBy);

  TeamSharedPlugin createdAt(DateTime createdAt);

  TeamSharedPlugin updatedAt(DateTime updatedAt);

  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `TeamSharedPlugin(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// TeamSharedPlugin(...).copyWith(id: 12, name: "My name")
  /// ````
  TeamSharedPlugin call({
    String id,
    String accountId,
    String pluginName,
    String displayName,
    String description,
    String pinnedVersion,
    bool enabled,
    String updatedBy,
    DateTime createdAt,
    DateTime updatedAt,
  });
}

/// Proxy class for `copyWith` functionality. This is a callable class and can be used as follows: `instanceOfTeamSharedPlugin.copyWith(...)`. Additionally contains functions for specific fields e.g. `instanceOfTeamSharedPlugin.copyWith.fieldName(...)`
class _$TeamSharedPluginCWProxyImpl implements _$TeamSharedPluginCWProxy {
  const _$TeamSharedPluginCWProxyImpl(this._value);

  final TeamSharedPlugin _value;

  @override
  TeamSharedPlugin id(String id) => this(id: id);

  @override
  TeamSharedPlugin accountId(String accountId) => this(accountId: accountId);

  @override
  TeamSharedPlugin pluginName(String pluginName) =>
      this(pluginName: pluginName);

  @override
  TeamSharedPlugin displayName(String displayName) =>
      this(displayName: displayName);

  @override
  TeamSharedPlugin description(String description) =>
      this(description: description);

  @override
  TeamSharedPlugin pinnedVersion(String pinnedVersion) =>
      this(pinnedVersion: pinnedVersion);

  @override
  TeamSharedPlugin enabled(bool enabled) => this(enabled: enabled);

  @override
  TeamSharedPlugin updatedBy(String updatedBy) => this(updatedBy: updatedBy);

  @override
  TeamSharedPlugin createdAt(DateTime createdAt) => this(createdAt: createdAt);

  @override
  TeamSharedPlugin updatedAt(DateTime updatedAt) => this(updatedAt: updatedAt);

  @override
  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `TeamSharedPlugin(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// TeamSharedPlugin(...).copyWith(id: 12, name: "My name")
  /// ````
  TeamSharedPlugin call({
    Object? id = const $CopyWithPlaceholder(),
    Object? accountId = const $CopyWithPlaceholder(),
    Object? pluginName = const $CopyWithPlaceholder(),
    Object? displayName = const $CopyWithPlaceholder(),
    Object? description = const $CopyWithPlaceholder(),
    Object? pinnedVersion = const $CopyWithPlaceholder(),
    Object? enabled = const $CopyWithPlaceholder(),
    Object? updatedBy = const $CopyWithPlaceholder(),
    Object? createdAt = const $CopyWithPlaceholder(),
    Object? updatedAt = const $CopyWithPlaceholder(),
  }) {
    return TeamSharedPlugin(
      id: id == const $CopyWithPlaceholder()
          ? _value.id
          // ignore: cast_nullable_to_non_nullable
          : id as String,
      accountId: accountId == const $CopyWithPlaceholder()
          ? _value.accountId
          // ignore: cast_nullable_to_non_nullable
          : accountId as String,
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
          : description as String,
      pinnedVersion: pinnedVersion == const $CopyWithPlaceholder()
          ? _value.pinnedVersion
          // ignore: cast_nullable_to_non_nullable
          : pinnedVersion as String,
      enabled: enabled == const $CopyWithPlaceholder()
          ? _value.enabled
          // ignore: cast_nullable_to_non_nullable
          : enabled as bool,
      updatedBy: updatedBy == const $CopyWithPlaceholder()
          ? _value.updatedBy
          // ignore: cast_nullable_to_non_nullable
          : updatedBy as String,
      createdAt: createdAt == const $CopyWithPlaceholder()
          ? _value.createdAt
          // ignore: cast_nullable_to_non_nullable
          : createdAt as DateTime,
      updatedAt: updatedAt == const $CopyWithPlaceholder()
          ? _value.updatedAt
          // ignore: cast_nullable_to_non_nullable
          : updatedAt as DateTime,
    );
  }
}

extension $TeamSharedPluginCopyWith on TeamSharedPlugin {
  /// Returns a callable class that can be used as follows: `instanceOfTeamSharedPlugin.copyWith(...)` or like so:`instanceOfTeamSharedPlugin.copyWith.fieldName(...)`.
  // ignore: library_private_types_in_public_api
  _$TeamSharedPluginCWProxy get copyWith => _$TeamSharedPluginCWProxyImpl(this);
}

// **************************************************************************
// JsonSerializableGenerator
// **************************************************************************

TeamSharedPlugin _$TeamSharedPluginFromJson(Map<String, dynamic> json) =>
    $checkedCreate(
      'TeamSharedPlugin',
      json,
      ($checkedConvert) {
        $checkKeys(
          json,
          requiredKeys: const [
            'id',
            'account_id',
            'plugin_name',
            'display_name',
            'description',
            'pinned_version',
            'enabled',
            'updated_by',
            'created_at',
            'updated_at',
          ],
        );
        final val = TeamSharedPlugin(
          id: $checkedConvert('id', (v) => v as String),
          accountId: $checkedConvert('account_id', (v) => v as String),
          pluginName: $checkedConvert('plugin_name', (v) => v as String),
          displayName: $checkedConvert('display_name', (v) => v as String),
          description: $checkedConvert('description', (v) => v as String),
          pinnedVersion: $checkedConvert('pinned_version', (v) => v as String),
          enabled: $checkedConvert('enabled', (v) => v as bool),
          updatedBy: $checkedConvert('updated_by', (v) => v as String),
          createdAt: $checkedConvert(
            'created_at',
            (v) => DateTime.parse(v as String),
          ),
          updatedAt: $checkedConvert(
            'updated_at',
            (v) => DateTime.parse(v as String),
          ),
        );
        return val;
      },
      fieldKeyMap: const {
        'accountId': 'account_id',
        'pluginName': 'plugin_name',
        'displayName': 'display_name',
        'pinnedVersion': 'pinned_version',
        'updatedBy': 'updated_by',
        'createdAt': 'created_at',
        'updatedAt': 'updated_at',
      },
    );

Map<String, dynamic> _$TeamSharedPluginToJson(TeamSharedPlugin instance) =>
    <String, dynamic>{
      'id': instance.id,
      'account_id': instance.accountId,
      'plugin_name': instance.pluginName,
      'display_name': instance.displayName,
      'description': instance.description,
      'pinned_version': instance.pinnedVersion,
      'enabled': instance.enabled,
      'updated_by': instance.updatedBy,
      'created_at': instance.createdAt.toIso8601String(),
      'updated_at': instance.updatedAt.toIso8601String(),
    };
