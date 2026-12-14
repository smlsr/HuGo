// GENERATED CODE - DO NOT MODIFY BY HAND

part of 'upsert_team_shared_integration_request.dart';

// **************************************************************************
// CopyWithGenerator
// **************************************************************************

abstract class _$UpsertTeamSharedIntegrationRequestCWProxy {
  UpsertTeamSharedIntegrationRequest integrationKey(String integrationKey);

  UpsertTeamSharedIntegrationRequest displayName(String displayName);

  UpsertTeamSharedIntegrationRequest category(String? category);

  UpsertTeamSharedIntegrationRequest description(String? description);

  UpsertTeamSharedIntegrationRequest authMode(
    UpsertTeamSharedIntegrationRequestAuthModeEnum? authMode,
  );

  UpsertTeamSharedIntegrationRequest enabled(bool? enabled);

  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `UpsertTeamSharedIntegrationRequest(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// UpsertTeamSharedIntegrationRequest(...).copyWith(id: 12, name: "My name")
  /// ````
  UpsertTeamSharedIntegrationRequest call({
    String integrationKey,
    String displayName,
    String? category,
    String? description,
    UpsertTeamSharedIntegrationRequestAuthModeEnum? authMode,
    bool? enabled,
  });
}

/// Proxy class for `copyWith` functionality. This is a callable class and can be used as follows: `instanceOfUpsertTeamSharedIntegrationRequest.copyWith(...)`. Additionally contains functions for specific fields e.g. `instanceOfUpsertTeamSharedIntegrationRequest.copyWith.fieldName(...)`
class _$UpsertTeamSharedIntegrationRequestCWProxyImpl
    implements _$UpsertTeamSharedIntegrationRequestCWProxy {
  const _$UpsertTeamSharedIntegrationRequestCWProxyImpl(this._value);

  final UpsertTeamSharedIntegrationRequest _value;

  @override
  UpsertTeamSharedIntegrationRequest integrationKey(String integrationKey) =>
      this(integrationKey: integrationKey);

  @override
  UpsertTeamSharedIntegrationRequest displayName(String displayName) =>
      this(displayName: displayName);

  @override
  UpsertTeamSharedIntegrationRequest category(String? category) =>
      this(category: category);

  @override
  UpsertTeamSharedIntegrationRequest description(String? description) =>
      this(description: description);

  @override
  UpsertTeamSharedIntegrationRequest authMode(
    UpsertTeamSharedIntegrationRequestAuthModeEnum? authMode,
  ) => this(authMode: authMode);

  @override
  UpsertTeamSharedIntegrationRequest enabled(bool? enabled) =>
      this(enabled: enabled);

  @override
  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `UpsertTeamSharedIntegrationRequest(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// UpsertTeamSharedIntegrationRequest(...).copyWith(id: 12, name: "My name")
  /// ````
  UpsertTeamSharedIntegrationRequest call({
    Object? integrationKey = const $CopyWithPlaceholder(),
    Object? displayName = const $CopyWithPlaceholder(),
    Object? category = const $CopyWithPlaceholder(),
    Object? description = const $CopyWithPlaceholder(),
    Object? authMode = const $CopyWithPlaceholder(),
    Object? enabled = const $CopyWithPlaceholder(),
  }) {
    return UpsertTeamSharedIntegrationRequest(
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
          : category as String?,
      description: description == const $CopyWithPlaceholder()
          ? _value.description
          // ignore: cast_nullable_to_non_nullable
          : description as String?,
      authMode: authMode == const $CopyWithPlaceholder()
          ? _value.authMode
          // ignore: cast_nullable_to_non_nullable
          : authMode as UpsertTeamSharedIntegrationRequestAuthModeEnum?,
      enabled: enabled == const $CopyWithPlaceholder()
          ? _value.enabled
          // ignore: cast_nullable_to_non_nullable
          : enabled as bool?,
    );
  }
}

extension $UpsertTeamSharedIntegrationRequestCopyWith
    on UpsertTeamSharedIntegrationRequest {
  /// Returns a callable class that can be used as follows: `instanceOfUpsertTeamSharedIntegrationRequest.copyWith(...)` or like so:`instanceOfUpsertTeamSharedIntegrationRequest.copyWith.fieldName(...)`.
  // ignore: library_private_types_in_public_api
  _$UpsertTeamSharedIntegrationRequestCWProxy get copyWith =>
      _$UpsertTeamSharedIntegrationRequestCWProxyImpl(this);
}

// **************************************************************************
// JsonSerializableGenerator
// **************************************************************************

UpsertTeamSharedIntegrationRequest _$UpsertTeamSharedIntegrationRequestFromJson(
  Map<String, dynamic> json,
) => $checkedCreate(
  'UpsertTeamSharedIntegrationRequest',
  json,
  ($checkedConvert) {
    $checkKeys(json, requiredKeys: const ['integration_key', 'display_name']);
    final val = UpsertTeamSharedIntegrationRequest(
      integrationKey: $checkedConvert('integration_key', (v) => v as String),
      displayName: $checkedConvert('display_name', (v) => v as String),
      category: $checkedConvert('category', (v) => v as String?),
      description: $checkedConvert('description', (v) => v as String?),
      authMode: $checkedConvert(
        'auth_mode',
        (v) => $enumDecodeNullable(
          _$UpsertTeamSharedIntegrationRequestAuthModeEnumEnumMap,
          v,
        ),
      ),
      enabled: $checkedConvert('enabled', (v) => v as bool?),
    );
    return val;
  },
  fieldKeyMap: const {
    'integrationKey': 'integration_key',
    'displayName': 'display_name',
    'authMode': 'auth_mode',
  },
);

Map<String, dynamic> _$UpsertTeamSharedIntegrationRequestToJson(
  UpsertTeamSharedIntegrationRequest instance,
) => <String, dynamic>{
  'integration_key': instance.integrationKey,
  'display_name': instance.displayName,
  'category': ?instance.category,
  'description': ?instance.description,
  'auth_mode':
      ?_$UpsertTeamSharedIntegrationRequestAuthModeEnumEnumMap[instance
          .authMode],
  'enabled': ?instance.enabled,
};

const _$UpsertTeamSharedIntegrationRequestAuthModeEnumEnumMap = {
  UpsertTeamSharedIntegrationRequestAuthModeEnum.perMemberOauth:
      'per_member_oauth',
  UpsertTeamSharedIntegrationRequestAuthModeEnum.orgApp: 'org_app',
  UpsertTeamSharedIntegrationRequestAuthModeEnum.webhook: 'webhook',
};
