// GENERATED CODE - DO NOT MODIFY BY HAND

part of 'team_shared_integration.dart';

// **************************************************************************
// CopyWithGenerator
// **************************************************************************

abstract class _$TeamSharedIntegrationCWProxy {
  TeamSharedIntegration id(String id);

  TeamSharedIntegration accountId(String accountId);

  TeamSharedIntegration integrationKey(String integrationKey);

  TeamSharedIntegration displayName(String displayName);

  TeamSharedIntegration category(String category);

  TeamSharedIntegration description(String description);

  TeamSharedIntegration authMode(TeamSharedIntegrationAuthModeEnum authMode);

  TeamSharedIntegration enabled(bool enabled);

  TeamSharedIntegration updatedBy(String updatedBy);

  TeamSharedIntegration createdAt(DateTime createdAt);

  TeamSharedIntegration updatedAt(DateTime updatedAt);

  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `TeamSharedIntegration(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// TeamSharedIntegration(...).copyWith(id: 12, name: "My name")
  /// ````
  TeamSharedIntegration call({
    String id,
    String accountId,
    String integrationKey,
    String displayName,
    String category,
    String description,
    TeamSharedIntegrationAuthModeEnum authMode,
    bool enabled,
    String updatedBy,
    DateTime createdAt,
    DateTime updatedAt,
  });
}

/// Proxy class for `copyWith` functionality. This is a callable class and can be used as follows: `instanceOfTeamSharedIntegration.copyWith(...)`. Additionally contains functions for specific fields e.g. `instanceOfTeamSharedIntegration.copyWith.fieldName(...)`
class _$TeamSharedIntegrationCWProxyImpl
    implements _$TeamSharedIntegrationCWProxy {
  const _$TeamSharedIntegrationCWProxyImpl(this._value);

  final TeamSharedIntegration _value;

  @override
  TeamSharedIntegration id(String id) => this(id: id);

  @override
  TeamSharedIntegration accountId(String accountId) =>
      this(accountId: accountId);

  @override
  TeamSharedIntegration integrationKey(String integrationKey) =>
      this(integrationKey: integrationKey);

  @override
  TeamSharedIntegration displayName(String displayName) =>
      this(displayName: displayName);

  @override
  TeamSharedIntegration category(String category) => this(category: category);

  @override
  TeamSharedIntegration description(String description) =>
      this(description: description);

  @override
  TeamSharedIntegration authMode(TeamSharedIntegrationAuthModeEnum authMode) =>
      this(authMode: authMode);

  @override
  TeamSharedIntegration enabled(bool enabled) => this(enabled: enabled);

  @override
  TeamSharedIntegration updatedBy(String updatedBy) =>
      this(updatedBy: updatedBy);

  @override
  TeamSharedIntegration createdAt(DateTime createdAt) =>
      this(createdAt: createdAt);

  @override
  TeamSharedIntegration updatedAt(DateTime updatedAt) =>
      this(updatedAt: updatedAt);

  @override
  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `TeamSharedIntegration(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// TeamSharedIntegration(...).copyWith(id: 12, name: "My name")
  /// ````
  TeamSharedIntegration call({
    Object? id = const $CopyWithPlaceholder(),
    Object? accountId = const $CopyWithPlaceholder(),
    Object? integrationKey = const $CopyWithPlaceholder(),
    Object? displayName = const $CopyWithPlaceholder(),
    Object? category = const $CopyWithPlaceholder(),
    Object? description = const $CopyWithPlaceholder(),
    Object? authMode = const $CopyWithPlaceholder(),
    Object? enabled = const $CopyWithPlaceholder(),
    Object? updatedBy = const $CopyWithPlaceholder(),
    Object? createdAt = const $CopyWithPlaceholder(),
    Object? updatedAt = const $CopyWithPlaceholder(),
  }) {
    return TeamSharedIntegration(
      id: id == const $CopyWithPlaceholder()
          ? _value.id
          // ignore: cast_nullable_to_non_nullable
          : id as String,
      accountId: accountId == const $CopyWithPlaceholder()
          ? _value.accountId
          // ignore: cast_nullable_to_non_nullable
          : accountId as String,
      integrationKey: integrationKey == const $CopyWithPlaceholder()
          ? _value.integrationKey
          // ignore: cast_nullable_to_non_nullable
          : integrationKey as String,
      displayName: displayName == const $CopyWithPlaceholder()
          ? _value.displayName
          // ignore: cast_nullable_to_non_nullable
          : displayName as String,
      category: category == const $CopyWithPlaceholder()
          ? _value.category
          // ignore: cast_nullable_to_non_nullable
          : category as String,
      description: description == const $CopyWithPlaceholder()
          ? _value.description
          // ignore: cast_nullable_to_non_nullable
          : description as String,
      authMode: authMode == const $CopyWithPlaceholder()
          ? _value.authMode
          // ignore: cast_nullable_to_non_nullable
          : authMode as TeamSharedIntegrationAuthModeEnum,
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

extension $TeamSharedIntegrationCopyWith on TeamSharedIntegration {
  /// Returns a callable class that can be used as follows: `instanceOfTeamSharedIntegration.copyWith(...)` or like so:`instanceOfTeamSharedIntegration.copyWith.fieldName(...)`.
  // ignore: library_private_types_in_public_api
  _$TeamSharedIntegrationCWProxy get copyWith =>
      _$TeamSharedIntegrationCWProxyImpl(this);
}

// **************************************************************************
// JsonSerializableGenerator
// **************************************************************************

TeamSharedIntegration _$TeamSharedIntegrationFromJson(
  Map<String, dynamic> json,
) => $checkedCreate(
  'TeamSharedIntegration',
  json,
  ($checkedConvert) {
    $checkKeys(
      json,
      requiredKeys: const [
        'id',
        'account_id',
        'integration_key',
        'display_name',
        'category',
        'description',
        'auth_mode',
        'enabled',
        'updated_by',
        'created_at',
        'updated_at',
      ],
    );
    final val = TeamSharedIntegration(
      id: $checkedConvert('id', (v) => v as String),
      accountId: $checkedConvert('account_id', (v) => v as String),
      integrationKey: $checkedConvert('integration_key', (v) => v as String),
      displayName: $checkedConvert('display_name', (v) => v as String),
      category: $checkedConvert('category', (v) => v as String),
      description: $checkedConvert('description', (v) => v as String),
      authMode: $checkedConvert(
        'auth_mode',
        (v) => $enumDecode(_$TeamSharedIntegrationAuthModeEnumEnumMap, v),
      ),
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
    'integrationKey': 'integration_key',
    'displayName': 'display_name',
    'authMode': 'auth_mode',
    'updatedBy': 'updated_by',
    'createdAt': 'created_at',
    'updatedAt': 'updated_at',
  },
);

Map<String, dynamic> _$TeamSharedIntegrationToJson(
  TeamSharedIntegration instance,
) => <String, dynamic>{
  'id': instance.id,
  'account_id': instance.accountId,
  'integration_key': instance.integrationKey,
  'display_name': instance.displayName,
  'category': instance.category,
  'description': instance.description,
  'auth_mode': _$TeamSharedIntegrationAuthModeEnumEnumMap[instance.authMode]!,
  'enabled': instance.enabled,
  'updated_by': instance.updatedBy,
  'created_at': instance.createdAt.toIso8601String(),
  'updated_at': instance.updatedAt.toIso8601String(),
};

const _$TeamSharedIntegrationAuthModeEnumEnumMap = {
  TeamSharedIntegrationAuthModeEnum.perMemberOauth: 'per_member_oauth',
  TeamSharedIntegrationAuthModeEnum.orgApp: 'org_app',
  TeamSharedIntegrationAuthModeEnum.webhook: 'webhook',
};
