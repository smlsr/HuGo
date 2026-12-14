// GENERATED CODE - DO NOT MODIFY BY HAND

part of 'update_team_mcp_server_request.dart';

// **************************************************************************
// CopyWithGenerator
// **************************************************************************

abstract class _$UpdateTeamMcpServerRequestCWProxy {
  UpdateTeamMcpServerRequest displayName(String? displayName);

  UpdateTeamMcpServerRequest description(String? description);

  UpdateTeamMcpServerRequest serverUrl(String? serverUrl);

  UpdateTeamMcpServerRequest transport(
    UpdateTeamMcpServerRequestTransportEnum? transport,
  );

  UpdateTeamMcpServerRequest authType(
    UpdateTeamMcpServerRequestAuthTypeEnum? authType,
  );

  UpdateTeamMcpServerRequest requiredScopes(List<String>? requiredScopes);

  UpdateTeamMcpServerRequest enabled(bool? enabled);

  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `UpdateTeamMcpServerRequest(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// UpdateTeamMcpServerRequest(...).copyWith(id: 12, name: "My name")
  /// ````
  UpdateTeamMcpServerRequest call({
    String? displayName,
    String? description,
    String? serverUrl,
    UpdateTeamMcpServerRequestTransportEnum? transport,
    UpdateTeamMcpServerRequestAuthTypeEnum? authType,
    List<String>? requiredScopes,
    bool? enabled,
  });
}

/// Proxy class for `copyWith` functionality. This is a callable class and can be used as follows: `instanceOfUpdateTeamMcpServerRequest.copyWith(...)`. Additionally contains functions for specific fields e.g. `instanceOfUpdateTeamMcpServerRequest.copyWith.fieldName(...)`
class _$UpdateTeamMcpServerRequestCWProxyImpl
    implements _$UpdateTeamMcpServerRequestCWProxy {
  const _$UpdateTeamMcpServerRequestCWProxyImpl(this._value);

  final UpdateTeamMcpServerRequest _value;

  @override
  UpdateTeamMcpServerRequest displayName(String? displayName) =>
      this(displayName: displayName);

  @override
  UpdateTeamMcpServerRequest description(String? description) =>
      this(description: description);

  @override
  UpdateTeamMcpServerRequest serverUrl(String? serverUrl) =>
      this(serverUrl: serverUrl);

  @override
  UpdateTeamMcpServerRequest transport(
    UpdateTeamMcpServerRequestTransportEnum? transport,
  ) => this(transport: transport);

  @override
  UpdateTeamMcpServerRequest authType(
    UpdateTeamMcpServerRequestAuthTypeEnum? authType,
  ) => this(authType: authType);

  @override
  UpdateTeamMcpServerRequest requiredScopes(List<String>? requiredScopes) =>
      this(requiredScopes: requiredScopes);

  @override
  UpdateTeamMcpServerRequest enabled(bool? enabled) => this(enabled: enabled);

  @override
  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `UpdateTeamMcpServerRequest(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// UpdateTeamMcpServerRequest(...).copyWith(id: 12, name: "My name")
  /// ````
  UpdateTeamMcpServerRequest call({
    Object? displayName = const $CopyWithPlaceholder(),
    Object? description = const $CopyWithPlaceholder(),
    Object? serverUrl = const $CopyWithPlaceholder(),
    Object? transport = const $CopyWithPlaceholder(),
    Object? authType = const $CopyWithPlaceholder(),
    Object? requiredScopes = const $CopyWithPlaceholder(),
    Object? enabled = const $CopyWithPlaceholder(),
  }) {
    return UpdateTeamMcpServerRequest(
      displayName: displayName == const $CopyWithPlaceholder()
          ? _value.displayName
          // ignore: cast_nullable_to_non_nullable
          : displayName as String?,
      description: description == const $CopyWithPlaceholder()
          ? _value.description
          // ignore: cast_nullable_to_non_nullable
          : description as String?,
      serverUrl: serverUrl == const $CopyWithPlaceholder()
          ? _value.serverUrl
          // ignore: cast_nullable_to_non_nullable
          : serverUrl as String?,
      transport: transport == const $CopyWithPlaceholder()
          ? _value.transport
          // ignore: cast_nullable_to_non_nullable
          : transport as UpdateTeamMcpServerRequestTransportEnum?,
      authType: authType == const $CopyWithPlaceholder()
          ? _value.authType
          // ignore: cast_nullable_to_non_nullable
          : authType as UpdateTeamMcpServerRequestAuthTypeEnum?,
      requiredScopes: requiredScopes == const $CopyWithPlaceholder()
          ? _value.requiredScopes
          // ignore: cast_nullable_to_non_nullable
          : requiredScopes as List<String>?,
      enabled: enabled == const $CopyWithPlaceholder()
          ? _value.enabled
          // ignore: cast_nullable_to_non_nullable
          : enabled as bool?,
    );
  }
}

extension $UpdateTeamMcpServerRequestCopyWith on UpdateTeamMcpServerRequest {
  /// Returns a callable class that can be used as follows: `instanceOfUpdateTeamMcpServerRequest.copyWith(...)` or like so:`instanceOfUpdateTeamMcpServerRequest.copyWith.fieldName(...)`.
  // ignore: library_private_types_in_public_api
  _$UpdateTeamMcpServerRequestCWProxy get copyWith =>
      _$UpdateTeamMcpServerRequestCWProxyImpl(this);
}

// **************************************************************************
// JsonSerializableGenerator
// **************************************************************************

UpdateTeamMcpServerRequest _$UpdateTeamMcpServerRequestFromJson(
  Map<String, dynamic> json,
) => $checkedCreate(
  'UpdateTeamMcpServerRequest',
  json,
  ($checkedConvert) {
    final val = UpdateTeamMcpServerRequest(
      displayName: $checkedConvert('display_name', (v) => v as String?),
      description: $checkedConvert('description', (v) => v as String?),
      serverUrl: $checkedConvert('server_url', (v) => v as String?),
      transport: $checkedConvert(
        'transport',
        (v) => $enumDecodeNullable(
          _$UpdateTeamMcpServerRequestTransportEnumEnumMap,
          v,
        ),
      ),
      authType: $checkedConvert(
        'auth_type',
        (v) => $enumDecodeNullable(
          _$UpdateTeamMcpServerRequestAuthTypeEnumEnumMap,
          v,
        ),
      ),
      requiredScopes: $checkedConvert(
        'required_scopes',
        (v) => (v as List<dynamic>?)?.map((e) => e as String).toList(),
      ),
      enabled: $checkedConvert('enabled', (v) => v as bool?),
    );
    return val;
  },
  fieldKeyMap: const {
    'displayName': 'display_name',
    'serverUrl': 'server_url',
    'authType': 'auth_type',
    'requiredScopes': 'required_scopes',
  },
);

Map<String, dynamic> _$UpdateTeamMcpServerRequestToJson(
  UpdateTeamMcpServerRequest instance,
) => <String, dynamic>{
  'display_name': ?instance.displayName,
  'description': ?instance.description,
  'server_url': ?instance.serverUrl,
  'transport':
      ?_$UpdateTeamMcpServerRequestTransportEnumEnumMap[instance.transport],
  'auth_type':
      ?_$UpdateTeamMcpServerRequestAuthTypeEnumEnumMap[instance.authType],
  'required_scopes': ?instance.requiredScopes,
  'enabled': ?instance.enabled,
};

const _$UpdateTeamMcpServerRequestTransportEnumEnumMap = {
  UpdateTeamMcpServerRequestTransportEnum.streamableHttp: 'streamable_http',
  UpdateTeamMcpServerRequestTransportEnum.sse: 'sse',
  UpdateTeamMcpServerRequestTransportEnum.stdio: 'stdio',
};

const _$UpdateTeamMcpServerRequestAuthTypeEnumEnumMap = {
  UpdateTeamMcpServerRequestAuthTypeEnum.oauth: 'oauth',
  UpdateTeamMcpServerRequestAuthTypeEnum.bearer: 'bearer',
  UpdateTeamMcpServerRequestAuthTypeEnum.header: 'header',
};
