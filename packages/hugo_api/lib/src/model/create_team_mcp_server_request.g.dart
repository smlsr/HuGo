// GENERATED CODE - DO NOT MODIFY BY HAND

part of 'create_team_mcp_server_request.dart';

// **************************************************************************
// CopyWithGenerator
// **************************************************************************

abstract class _$CreateTeamMcpServerRequestCWProxy {
  CreateTeamMcpServerRequest name(String name);

  CreateTeamMcpServerRequest displayName(String displayName);

  CreateTeamMcpServerRequest description(String? description);

  CreateTeamMcpServerRequest serverUrl(String serverUrl);

  CreateTeamMcpServerRequest transport(
    CreateTeamMcpServerRequestTransportEnum transport,
  );

  CreateTeamMcpServerRequest authType(
    CreateTeamMcpServerRequestAuthTypeEnum authType,
  );

  CreateTeamMcpServerRequest requiredScopes(List<String>? requiredScopes);

  CreateTeamMcpServerRequest enabled(bool? enabled);

  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `CreateTeamMcpServerRequest(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// CreateTeamMcpServerRequest(...).copyWith(id: 12, name: "My name")
  /// ````
  CreateTeamMcpServerRequest call({
    String name,
    String displayName,
    String? description,
    String serverUrl,
    CreateTeamMcpServerRequestTransportEnum transport,
    CreateTeamMcpServerRequestAuthTypeEnum authType,
    List<String>? requiredScopes,
    bool? enabled,
  });
}

/// Proxy class for `copyWith` functionality. This is a callable class and can be used as follows: `instanceOfCreateTeamMcpServerRequest.copyWith(...)`. Additionally contains functions for specific fields e.g. `instanceOfCreateTeamMcpServerRequest.copyWith.fieldName(...)`
class _$CreateTeamMcpServerRequestCWProxyImpl
    implements _$CreateTeamMcpServerRequestCWProxy {
  const _$CreateTeamMcpServerRequestCWProxyImpl(this._value);

  final CreateTeamMcpServerRequest _value;

  @override
  CreateTeamMcpServerRequest name(String name) => this(name: name);

  @override
  CreateTeamMcpServerRequest displayName(String displayName) =>
      this(displayName: displayName);

  @override
  CreateTeamMcpServerRequest description(String? description) =>
      this(description: description);

  @override
  CreateTeamMcpServerRequest serverUrl(String serverUrl) =>
      this(serverUrl: serverUrl);

  @override
  CreateTeamMcpServerRequest transport(
    CreateTeamMcpServerRequestTransportEnum transport,
  ) => this(transport: transport);

  @override
  CreateTeamMcpServerRequest authType(
    CreateTeamMcpServerRequestAuthTypeEnum authType,
  ) => this(authType: authType);

  @override
  CreateTeamMcpServerRequest requiredScopes(List<String>? requiredScopes) =>
      this(requiredScopes: requiredScopes);

  @override
  CreateTeamMcpServerRequest enabled(bool? enabled) => this(enabled: enabled);

  @override
  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `CreateTeamMcpServerRequest(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// CreateTeamMcpServerRequest(...).copyWith(id: 12, name: "My name")
  /// ````
  CreateTeamMcpServerRequest call({
    Object? name = const $CopyWithPlaceholder(),
    Object? displayName = const $CopyWithPlaceholder(),
    Object? description = const $CopyWithPlaceholder(),
    Object? serverUrl = const $CopyWithPlaceholder(),
    Object? transport = const $CopyWithPlaceholder(),
    Object? authType = const $CopyWithPlaceholder(),
    Object? requiredScopes = const $CopyWithPlaceholder(),
    Object? enabled = const $CopyWithPlaceholder(),
  }) {
    return CreateTeamMcpServerRequest(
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
          : description as String?,
      serverUrl: serverUrl == const $CopyWithPlaceholder()
          ? _value.serverUrl
          // ignore: cast_nullable_to_non_nullable
          : serverUrl as String,
      transport: transport == const $CopyWithPlaceholder()
          ? _value.transport
          // ignore: cast_nullable_to_non_nullable
          : transport as CreateTeamMcpServerRequestTransportEnum,
      authType: authType == const $CopyWithPlaceholder()
          ? _value.authType
          // ignore: cast_nullable_to_non_nullable
          : authType as CreateTeamMcpServerRequestAuthTypeEnum,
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

extension $CreateTeamMcpServerRequestCopyWith on CreateTeamMcpServerRequest {
  /// Returns a callable class that can be used as follows: `instanceOfCreateTeamMcpServerRequest.copyWith(...)` or like so:`instanceOfCreateTeamMcpServerRequest.copyWith.fieldName(...)`.
  // ignore: library_private_types_in_public_api
  _$CreateTeamMcpServerRequestCWProxy get copyWith =>
      _$CreateTeamMcpServerRequestCWProxyImpl(this);
}

// **************************************************************************
// JsonSerializableGenerator
// **************************************************************************

CreateTeamMcpServerRequest _$CreateTeamMcpServerRequestFromJson(
  Map<String, dynamic> json,
) => $checkedCreate(
  'CreateTeamMcpServerRequest',
  json,
  ($checkedConvert) {
    $checkKeys(
      json,
      requiredKeys: const [
        'name',
        'display_name',
        'server_url',
        'transport',
        'auth_type',
      ],
    );
    final val = CreateTeamMcpServerRequest(
      name: $checkedConvert('name', (v) => v as String),
      displayName: $checkedConvert('display_name', (v) => v as String),
      description: $checkedConvert('description', (v) => v as String?),
      serverUrl: $checkedConvert('server_url', (v) => v as String),
      transport: $checkedConvert(
        'transport',
        (v) => $enumDecode(_$CreateTeamMcpServerRequestTransportEnumEnumMap, v),
      ),
      authType: $checkedConvert(
        'auth_type',
        (v) => $enumDecode(_$CreateTeamMcpServerRequestAuthTypeEnumEnumMap, v),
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

Map<String, dynamic> _$CreateTeamMcpServerRequestToJson(
  CreateTeamMcpServerRequest instance,
) => <String, dynamic>{
  'name': instance.name,
  'display_name': instance.displayName,
  'description': ?instance.description,
  'server_url': instance.serverUrl,
  'transport':
      _$CreateTeamMcpServerRequestTransportEnumEnumMap[instance.transport]!,
  'auth_type':
      _$CreateTeamMcpServerRequestAuthTypeEnumEnumMap[instance.authType]!,
  'required_scopes': ?instance.requiredScopes,
  'enabled': ?instance.enabled,
};

const _$CreateTeamMcpServerRequestTransportEnumEnumMap = {
  CreateTeamMcpServerRequestTransportEnum.streamableHttp: 'streamable_http',
  CreateTeamMcpServerRequestTransportEnum.sse: 'sse',
  CreateTeamMcpServerRequestTransportEnum.stdio: 'stdio',
};

const _$CreateTeamMcpServerRequestAuthTypeEnumEnumMap = {
  CreateTeamMcpServerRequestAuthTypeEnum.oauth: 'oauth',
  CreateTeamMcpServerRequestAuthTypeEnum.bearer: 'bearer',
  CreateTeamMcpServerRequestAuthTypeEnum.header: 'header',
};
