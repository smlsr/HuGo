// GENERATED CODE - DO NOT MODIFY BY HAND

part of 'mcp_o_auth_start_response.dart';

// **************************************************************************
// CopyWithGenerator
// **************************************************************************

abstract class _$McpOAuthStartResponseCWProxy {
  McpOAuthStartResponse serverId(String serverId);

  McpOAuthStartResponse authorizationUrl(String authorizationUrl);

  McpOAuthStartResponse state(String state);

  McpOAuthStartResponse redirectUri(String redirectUri);

  McpOAuthStartResponse callbackMode(
    McpOAuthStartResponseCallbackModeEnum callbackMode,
  );

  McpOAuthStartResponse clientId(String? clientId);

  McpOAuthStartResponse dynamicClient(bool? dynamicClient);

  McpOAuthStartResponse scopes(List<String>? scopes);

  McpOAuthStartResponse expiresAt(DateTime expiresAt);

  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `McpOAuthStartResponse(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// McpOAuthStartResponse(...).copyWith(id: 12, name: "My name")
  /// ````
  McpOAuthStartResponse call({
    String serverId,
    String authorizationUrl,
    String state,
    String redirectUri,
    McpOAuthStartResponseCallbackModeEnum callbackMode,
    String? clientId,
    bool? dynamicClient,
    List<String>? scopes,
    DateTime expiresAt,
  });
}

/// Proxy class for `copyWith` functionality. This is a callable class and can be used as follows: `instanceOfMcpOAuthStartResponse.copyWith(...)`. Additionally contains functions for specific fields e.g. `instanceOfMcpOAuthStartResponse.copyWith.fieldName(...)`
class _$McpOAuthStartResponseCWProxyImpl
    implements _$McpOAuthStartResponseCWProxy {
  const _$McpOAuthStartResponseCWProxyImpl(this._value);

  final McpOAuthStartResponse _value;

  @override
  McpOAuthStartResponse serverId(String serverId) => this(serverId: serverId);

  @override
  McpOAuthStartResponse authorizationUrl(String authorizationUrl) =>
      this(authorizationUrl: authorizationUrl);

  @override
  McpOAuthStartResponse state(String state) => this(state: state);

  @override
  McpOAuthStartResponse redirectUri(String redirectUri) =>
      this(redirectUri: redirectUri);

  @override
  McpOAuthStartResponse callbackMode(
    McpOAuthStartResponseCallbackModeEnum callbackMode,
  ) => this(callbackMode: callbackMode);

  @override
  McpOAuthStartResponse clientId(String? clientId) => this(clientId: clientId);

  @override
  McpOAuthStartResponse dynamicClient(bool? dynamicClient) =>
      this(dynamicClient: dynamicClient);

  @override
  McpOAuthStartResponse scopes(List<String>? scopes) => this(scopes: scopes);

  @override
  McpOAuthStartResponse expiresAt(DateTime expiresAt) =>
      this(expiresAt: expiresAt);

  @override
  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `McpOAuthStartResponse(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// McpOAuthStartResponse(...).copyWith(id: 12, name: "My name")
  /// ````
  McpOAuthStartResponse call({
    Object? serverId = const $CopyWithPlaceholder(),
    Object? authorizationUrl = const $CopyWithPlaceholder(),
    Object? state = const $CopyWithPlaceholder(),
    Object? redirectUri = const $CopyWithPlaceholder(),
    Object? callbackMode = const $CopyWithPlaceholder(),
    Object? clientId = const $CopyWithPlaceholder(),
    Object? dynamicClient = const $CopyWithPlaceholder(),
    Object? scopes = const $CopyWithPlaceholder(),
    Object? expiresAt = const $CopyWithPlaceholder(),
  }) {
    return McpOAuthStartResponse(
      serverId: serverId == const $CopyWithPlaceholder()
          ? _value.serverId
          // ignore: cast_nullable_to_non_nullable
          : serverId as String,
      authorizationUrl: authorizationUrl == const $CopyWithPlaceholder()
          ? _value.authorizationUrl
          // ignore: cast_nullable_to_non_nullable
          : authorizationUrl as String,
      state: state == const $CopyWithPlaceholder()
          ? _value.state
          // ignore: cast_nullable_to_non_nullable
          : state as String,
      redirectUri: redirectUri == const $CopyWithPlaceholder()
          ? _value.redirectUri
          // ignore: cast_nullable_to_non_nullable
          : redirectUri as String,
      callbackMode: callbackMode == const $CopyWithPlaceholder()
          ? _value.callbackMode
          // ignore: cast_nullable_to_non_nullable
          : callbackMode as McpOAuthStartResponseCallbackModeEnum,
      clientId: clientId == const $CopyWithPlaceholder()
          ? _value.clientId
          // ignore: cast_nullable_to_non_nullable
          : clientId as String?,
      dynamicClient: dynamicClient == const $CopyWithPlaceholder()
          ? _value.dynamicClient
          // ignore: cast_nullable_to_non_nullable
          : dynamicClient as bool?,
      scopes: scopes == const $CopyWithPlaceholder()
          ? _value.scopes
          // ignore: cast_nullable_to_non_nullable
          : scopes as List<String>?,
      expiresAt: expiresAt == const $CopyWithPlaceholder()
          ? _value.expiresAt
          // ignore: cast_nullable_to_non_nullable
          : expiresAt as DateTime,
    );
  }
}

extension $McpOAuthStartResponseCopyWith on McpOAuthStartResponse {
  /// Returns a callable class that can be used as follows: `instanceOfMcpOAuthStartResponse.copyWith(...)` or like so:`instanceOfMcpOAuthStartResponse.copyWith.fieldName(...)`.
  // ignore: library_private_types_in_public_api
  _$McpOAuthStartResponseCWProxy get copyWith =>
      _$McpOAuthStartResponseCWProxyImpl(this);
}

// **************************************************************************
// JsonSerializableGenerator
// **************************************************************************

McpOAuthStartResponse _$McpOAuthStartResponseFromJson(
  Map<String, dynamic> json,
) => $checkedCreate(
  'McpOAuthStartResponse',
  json,
  ($checkedConvert) {
    $checkKeys(
      json,
      requiredKeys: const [
        'server_id',
        'authorization_url',
        'state',
        'redirect_uri',
        'callback_mode',
        'expires_at',
      ],
    );
    final val = McpOAuthStartResponse(
      serverId: $checkedConvert('server_id', (v) => v as String),
      authorizationUrl: $checkedConvert(
        'authorization_url',
        (v) => v as String,
      ),
      state: $checkedConvert('state', (v) => v as String),
      redirectUri: $checkedConvert('redirect_uri', (v) => v as String),
      callbackMode: $checkedConvert(
        'callback_mode',
        (v) => $enumDecode(_$McpOAuthStartResponseCallbackModeEnumEnumMap, v),
      ),
      clientId: $checkedConvert('client_id', (v) => v as String?),
      dynamicClient: $checkedConvert('dynamic_client', (v) => v as bool?),
      scopes: $checkedConvert(
        'scopes',
        (v) => (v as List<dynamic>?)?.map((e) => e as String).toList(),
      ),
      expiresAt: $checkedConvert(
        'expires_at',
        (v) => DateTime.parse(v as String),
      ),
    );
    return val;
  },
  fieldKeyMap: const {
    'serverId': 'server_id',
    'authorizationUrl': 'authorization_url',
    'redirectUri': 'redirect_uri',
    'callbackMode': 'callback_mode',
    'clientId': 'client_id',
    'dynamicClient': 'dynamic_client',
    'expiresAt': 'expires_at',
  },
);

Map<String, dynamic> _$McpOAuthStartResponseToJson(
  McpOAuthStartResponse instance,
) => <String, dynamic>{
  'server_id': instance.serverId,
  'authorization_url': instance.authorizationUrl,
  'state': instance.state,
  'redirect_uri': instance.redirectUri,
  'callback_mode':
      _$McpOAuthStartResponseCallbackModeEnumEnumMap[instance.callbackMode]!,
  'client_id': ?instance.clientId,
  'dynamic_client': ?instance.dynamicClient,
  'scopes': ?instance.scopes,
  'expires_at': instance.expiresAt.toIso8601String(),
};

const _$McpOAuthStartResponseCallbackModeEnumEnumMap = {
  McpOAuthStartResponseCallbackModeEnum.cloud: 'cloud',
  McpOAuthStartResponseCallbackModeEnum.localLoopback: 'local_loopback',
};
