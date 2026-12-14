// GENERATED CODE - DO NOT MODIFY BY HAND

part of 'team_mcp_server.dart';

// **************************************************************************
// CopyWithGenerator
// **************************************************************************

abstract class _$TeamMcpServerCWProxy {
  TeamMcpServer id(String id);

  TeamMcpServer accountId(String accountId);

  TeamMcpServer name(String name);

  TeamMcpServer displayName(String displayName);

  TeamMcpServer description(String description);

  TeamMcpServer serverUrl(String serverUrl);

  TeamMcpServer transport(TeamMcpServerTransportEnum transport);

  TeamMcpServer authType(TeamMcpServerAuthTypeEnum authType);

  TeamMcpServer requiredScopes(List<String> requiredScopes);

  TeamMcpServer perMemberAuth(bool perMemberAuth);

  TeamMcpServer enabled(bool enabled);

  TeamMcpServer connectedMemberCount(int connectedMemberCount);

  TeamMcpServer version(int version);

  TeamMcpServer createdAt(DateTime createdAt);

  TeamMcpServer updatedAt(DateTime updatedAt);

  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `TeamMcpServer(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// TeamMcpServer(...).copyWith(id: 12, name: "My name")
  /// ````
  TeamMcpServer call({
    String id,
    String accountId,
    String name,
    String displayName,
    String description,
    String serverUrl,
    TeamMcpServerTransportEnum transport,
    TeamMcpServerAuthTypeEnum authType,
    List<String> requiredScopes,
    bool perMemberAuth,
    bool enabled,
    int connectedMemberCount,
    int version,
    DateTime createdAt,
    DateTime updatedAt,
  });
}

/// Proxy class for `copyWith` functionality. This is a callable class and can be used as follows: `instanceOfTeamMcpServer.copyWith(...)`. Additionally contains functions for specific fields e.g. `instanceOfTeamMcpServer.copyWith.fieldName(...)`
class _$TeamMcpServerCWProxyImpl implements _$TeamMcpServerCWProxy {
  const _$TeamMcpServerCWProxyImpl(this._value);

  final TeamMcpServer _value;

  @override
  TeamMcpServer id(String id) => this(id: id);

  @override
  TeamMcpServer accountId(String accountId) => this(accountId: accountId);

  @override
  TeamMcpServer name(String name) => this(name: name);

  @override
  TeamMcpServer displayName(String displayName) =>
      this(displayName: displayName);

  @override
  TeamMcpServer description(String description) =>
      this(description: description);

  @override
  TeamMcpServer serverUrl(String serverUrl) => this(serverUrl: serverUrl);

  @override
  TeamMcpServer transport(TeamMcpServerTransportEnum transport) =>
      this(transport: transport);

  @override
  TeamMcpServer authType(TeamMcpServerAuthTypeEnum authType) =>
      this(authType: authType);

  @override
  TeamMcpServer requiredScopes(List<String> requiredScopes) =>
      this(requiredScopes: requiredScopes);

  @override
  TeamMcpServer perMemberAuth(bool perMemberAuth) =>
      this(perMemberAuth: perMemberAuth);

  @override
  TeamMcpServer enabled(bool enabled) => this(enabled: enabled);

  @override
  TeamMcpServer connectedMemberCount(int connectedMemberCount) =>
      this(connectedMemberCount: connectedMemberCount);

  @override
  TeamMcpServer version(int version) => this(version: version);

  @override
  TeamMcpServer createdAt(DateTime createdAt) => this(createdAt: createdAt);

  @override
  TeamMcpServer updatedAt(DateTime updatedAt) => this(updatedAt: updatedAt);

  @override
  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `TeamMcpServer(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// TeamMcpServer(...).copyWith(id: 12, name: "My name")
  /// ````
  TeamMcpServer call({
    Object? id = const $CopyWithPlaceholder(),
    Object? accountId = const $CopyWithPlaceholder(),
    Object? name = const $CopyWithPlaceholder(),
    Object? displayName = const $CopyWithPlaceholder(),
    Object? description = const $CopyWithPlaceholder(),
    Object? serverUrl = const $CopyWithPlaceholder(),
    Object? transport = const $CopyWithPlaceholder(),
    Object? authType = const $CopyWithPlaceholder(),
    Object? requiredScopes = const $CopyWithPlaceholder(),
    Object? perMemberAuth = const $CopyWithPlaceholder(),
    Object? enabled = const $CopyWithPlaceholder(),
    Object? connectedMemberCount = const $CopyWithPlaceholder(),
    Object? version = const $CopyWithPlaceholder(),
    Object? createdAt = const $CopyWithPlaceholder(),
    Object? updatedAt = const $CopyWithPlaceholder(),
  }) {
    return TeamMcpServer(
      id: id == const $CopyWithPlaceholder()
          ? _value.id
          // ignore: cast_nullable_to_non_nullable
          : id as String,
      accountId: accountId == const $CopyWithPlaceholder()
          ? _value.accountId
          // ignore: cast_nullable_to_non_nullable
          : accountId as String,
      name: name == const $CopyWithPlaceholder()
          ? _value.name
          // ignore: cast_nullable_to_non_nullable
          : name as String,
      displayName: displayName == const $CopyWithPlaceholder()
          ? _value.displayName
          // ignore: cast_nullable_to_non_nullable
          : displayName as String,
      description: description == const $CopyWithPlaceholder()
          ? _value.description
          // ignore: cast_nullable_to_non_nullable
          : description as String,
      serverUrl: serverUrl == const $CopyWithPlaceholder()
          ? _value.serverUrl
          // ignore: cast_nullable_to_non_nullable
          : serverUrl as String,
      transport: transport == const $CopyWithPlaceholder()
          ? _value.transport
          // ignore: cast_nullable_to_non_nullable
          : transport as TeamMcpServerTransportEnum,
      authType: authType == const $CopyWithPlaceholder()
          ? _value.authType
          // ignore: cast_nullable_to_non_nullable
          : authType as TeamMcpServerAuthTypeEnum,
      requiredScopes: requiredScopes == const $CopyWithPlaceholder()
          ? _value.requiredScopes
          // ignore: cast_nullable_to_non_nullable
          : requiredScopes as List<String>,
      perMemberAuth: perMemberAuth == const $CopyWithPlaceholder()
          ? _value.perMemberAuth
          // ignore: cast_nullable_to_non_nullable
          : perMemberAuth as bool,
      enabled: enabled == const $CopyWithPlaceholder()
          ? _value.enabled
          // ignore: cast_nullable_to_non_nullable
          : enabled as bool,
      connectedMemberCount: connectedMemberCount == const $CopyWithPlaceholder()
          ? _value.connectedMemberCount
          // ignore: cast_nullable_to_non_nullable
          : connectedMemberCount as int,
      version: version == const $CopyWithPlaceholder()
          ? _value.version
          // ignore: cast_nullable_to_non_nullable
          : version as int,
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

extension $TeamMcpServerCopyWith on TeamMcpServer {
  /// Returns a callable class that can be used as follows: `instanceOfTeamMcpServer.copyWith(...)` or like so:`instanceOfTeamMcpServer.copyWith.fieldName(...)`.
  // ignore: library_private_types_in_public_api
  _$TeamMcpServerCWProxy get copyWith => _$TeamMcpServerCWProxyImpl(this);
}

// **************************************************************************
// JsonSerializableGenerator
// **************************************************************************

TeamMcpServer _$TeamMcpServerFromJson(Map<String, dynamic> json) =>
    $checkedCreate(
      'TeamMcpServer',
      json,
      ($checkedConvert) {
        $checkKeys(
          json,
          requiredKeys: const [
            'id',
            'account_id',
            'name',
            'display_name',
            'description',
            'server_url',
            'transport',
            'auth_type',
            'required_scopes',
            'per_member_auth',
            'enabled',
            'connected_member_count',
            'version',
            'created_at',
            'updated_at',
          ],
        );
        final val = TeamMcpServer(
          id: $checkedConvert('id', (v) => v as String),
          accountId: $checkedConvert('account_id', (v) => v as String),
          name: $checkedConvert('name', (v) => v as String),
          displayName: $checkedConvert('display_name', (v) => v as String),
          description: $checkedConvert('description', (v) => v as String),
          serverUrl: $checkedConvert('server_url', (v) => v as String),
          transport: $checkedConvert(
            'transport',
            (v) => $enumDecode(_$TeamMcpServerTransportEnumEnumMap, v),
          ),
          authType: $checkedConvert(
            'auth_type',
            (v) => $enumDecode(_$TeamMcpServerAuthTypeEnumEnumMap, v),
          ),
          requiredScopes: $checkedConvert(
            'required_scopes',
            (v) => (v as List<dynamic>).map((e) => e as String).toList(),
          ),
          perMemberAuth: $checkedConvert('per_member_auth', (v) => v as bool),
          enabled: $checkedConvert('enabled', (v) => v as bool),
          connectedMemberCount: $checkedConvert(
            'connected_member_count',
            (v) => (v as num).toInt(),
          ),
          version: $checkedConvert('version', (v) => (v as num).toInt()),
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
        'displayName': 'display_name',
        'serverUrl': 'server_url',
        'authType': 'auth_type',
        'requiredScopes': 'required_scopes',
        'perMemberAuth': 'per_member_auth',
        'connectedMemberCount': 'connected_member_count',
        'createdAt': 'created_at',
        'updatedAt': 'updated_at',
      },
    );

Map<String, dynamic> _$TeamMcpServerToJson(TeamMcpServer instance) =>
    <String, dynamic>{
      'id': instance.id,
      'account_id': instance.accountId,
      'name': instance.name,
      'display_name': instance.displayName,
      'description': instance.description,
      'server_url': instance.serverUrl,
      'transport': _$TeamMcpServerTransportEnumEnumMap[instance.transport]!,
      'auth_type': _$TeamMcpServerAuthTypeEnumEnumMap[instance.authType]!,
      'required_scopes': instance.requiredScopes,
      'per_member_auth': instance.perMemberAuth,
      'enabled': instance.enabled,
      'connected_member_count': instance.connectedMemberCount,
      'version': instance.version,
      'created_at': instance.createdAt.toIso8601String(),
      'updated_at': instance.updatedAt.toIso8601String(),
    };

const _$TeamMcpServerTransportEnumEnumMap = {
  TeamMcpServerTransportEnum.streamableHttp: 'streamable_http',
  TeamMcpServerTransportEnum.sse: 'sse',
  TeamMcpServerTransportEnum.stdio: 'stdio',
};

const _$TeamMcpServerAuthTypeEnumEnumMap = {
  TeamMcpServerAuthTypeEnum.oauth: 'oauth',
  TeamMcpServerAuthTypeEnum.bearer: 'bearer',
  TeamMcpServerAuthTypeEnum.header: 'header',
};
