// GENERATED CODE - DO NOT MODIFY BY HAND

part of 'mcp_o_auth_callback_result.dart';

// **************************************************************************
// CopyWithGenerator
// **************************************************************************

abstract class _$McpOAuthCallbackResultCWProxy {
  McpOAuthCallbackResult status(String status);

  McpOAuthCallbackResult serverId(String serverId);

  McpOAuthCallbackResult clientId(String? clientId);

  McpOAuthCallbackResult scopes(List<String>? scopes);

  McpOAuthCallbackResult expiresAt(DateTime? expiresAt);

  McpOAuthCallbackResult hasRefresh(bool? hasRefresh);

  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `McpOAuthCallbackResult(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// McpOAuthCallbackResult(...).copyWith(id: 12, name: "My name")
  /// ````
  McpOAuthCallbackResult call({
    String status,
    String serverId,
    String? clientId,
    List<String>? scopes,
    DateTime? expiresAt,
    bool? hasRefresh,
  });
}

/// Proxy class for `copyWith` functionality. This is a callable class and can be used as follows: `instanceOfMcpOAuthCallbackResult.copyWith(...)`. Additionally contains functions for specific fields e.g. `instanceOfMcpOAuthCallbackResult.copyWith.fieldName(...)`
class _$McpOAuthCallbackResultCWProxyImpl
    implements _$McpOAuthCallbackResultCWProxy {
  const _$McpOAuthCallbackResultCWProxyImpl(this._value);

  final McpOAuthCallbackResult _value;

  @override
  McpOAuthCallbackResult status(String status) => this(status: status);

  @override
  McpOAuthCallbackResult serverId(String serverId) => this(serverId: serverId);

  @override
  McpOAuthCallbackResult clientId(String? clientId) => this(clientId: clientId);

  @override
  McpOAuthCallbackResult scopes(List<String>? scopes) => this(scopes: scopes);

  @override
  McpOAuthCallbackResult expiresAt(DateTime? expiresAt) =>
      this(expiresAt: expiresAt);

  @override
  McpOAuthCallbackResult hasRefresh(bool? hasRefresh) =>
      this(hasRefresh: hasRefresh);

  @override
  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `McpOAuthCallbackResult(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// McpOAuthCallbackResult(...).copyWith(id: 12, name: "My name")
  /// ````
  McpOAuthCallbackResult call({
    Object? status = const $CopyWithPlaceholder(),
    Object? serverId = const $CopyWithPlaceholder(),
    Object? clientId = const $CopyWithPlaceholder(),
    Object? scopes = const $CopyWithPlaceholder(),
    Object? expiresAt = const $CopyWithPlaceholder(),
    Object? hasRefresh = const $CopyWithPlaceholder(),
  }) {
    return McpOAuthCallbackResult(
      status: status == const $CopyWithPlaceholder()
          ? _value.status
          // ignore: cast_nullable_to_non_nullable
          : status as String,
      serverId: serverId == const $CopyWithPlaceholder()
          ? _value.serverId
          // ignore: cast_nullable_to_non_nullable
          : serverId as String,
      clientId: clientId == const $CopyWithPlaceholder()
          ? _value.clientId
          // ignore: cast_nullable_to_non_nullable
          : clientId as String?,
      scopes: scopes == const $CopyWithPlaceholder()
          ? _value.scopes
          // ignore: cast_nullable_to_non_nullable
          : scopes as List<String>?,
      expiresAt: expiresAt == const $CopyWithPlaceholder()
          ? _value.expiresAt
          // ignore: cast_nullable_to_non_nullable
          : expiresAt as DateTime?,
      hasRefresh: hasRefresh == const $CopyWithPlaceholder()
          ? _value.hasRefresh
          // ignore: cast_nullable_to_non_nullable
          : hasRefresh as bool?,
    );
  }
}

extension $McpOAuthCallbackResultCopyWith on McpOAuthCallbackResult {
  /// Returns a callable class that can be used as follows: `instanceOfMcpOAuthCallbackResult.copyWith(...)` or like so:`instanceOfMcpOAuthCallbackResult.copyWith.fieldName(...)`.
  // ignore: library_private_types_in_public_api
  _$McpOAuthCallbackResultCWProxy get copyWith =>
      _$McpOAuthCallbackResultCWProxyImpl(this);
}

// **************************************************************************
// JsonSerializableGenerator
// **************************************************************************

McpOAuthCallbackResult _$McpOAuthCallbackResultFromJson(
  Map<String, dynamic> json,
) => $checkedCreate(
  'McpOAuthCallbackResult',
  json,
  ($checkedConvert) {
    $checkKeys(json, requiredKeys: const ['status', 'server_id']);
    final val = McpOAuthCallbackResult(
      status: $checkedConvert('status', (v) => v as String),
      serverId: $checkedConvert('server_id', (v) => v as String),
      clientId: $checkedConvert('client_id', (v) => v as String?),
      scopes: $checkedConvert(
        'scopes',
        (v) => (v as List<dynamic>?)?.map((e) => e as String).toList(),
      ),
      expiresAt: $checkedConvert(
        'expires_at',
        (v) => v == null ? null : DateTime.parse(v as String),
      ),
      hasRefresh: $checkedConvert('has_refresh', (v) => v as bool?),
    );
    return val;
  },
  fieldKeyMap: const {
    'serverId': 'server_id',
    'clientId': 'client_id',
    'expiresAt': 'expires_at',
    'hasRefresh': 'has_refresh',
  },
);

Map<String, dynamic> _$McpOAuthCallbackResultToJson(
  McpOAuthCallbackResult instance,
) => <String, dynamic>{
  'status': instance.status,
  'server_id': instance.serverId,
  'client_id': ?instance.clientId,
  'scopes': ?instance.scopes,
  'expires_at': ?instance.expiresAt?.toIso8601String(),
  'has_refresh': ?instance.hasRefresh,
};
