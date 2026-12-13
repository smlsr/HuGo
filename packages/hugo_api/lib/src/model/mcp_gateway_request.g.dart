// GENERATED CODE - DO NOT MODIFY BY HAND

part of 'mcp_gateway_request.dart';

// **************************************************************************
// CopyWithGenerator
// **************************************************************************

abstract class _$McpGatewayRequestCWProxy {
  McpGatewayRequest jsonrpc(String? jsonrpc);

  McpGatewayRequest id(Object? id);

  McpGatewayRequest method(String? method);

  McpGatewayRequest params(Map<String, Object?>? params);

  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `McpGatewayRequest(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// McpGatewayRequest(...).copyWith(id: 12, name: "My name")
  /// ````
  McpGatewayRequest call({
    String? jsonrpc,
    Object? id,
    String? method,
    Map<String, Object?>? params,
  });
}

/// Proxy class for `copyWith` functionality. This is a callable class and can be used as follows: `instanceOfMcpGatewayRequest.copyWith(...)`. Additionally contains functions for specific fields e.g. `instanceOfMcpGatewayRequest.copyWith.fieldName(...)`
class _$McpGatewayRequestCWProxyImpl implements _$McpGatewayRequestCWProxy {
  const _$McpGatewayRequestCWProxyImpl(this._value);

  final McpGatewayRequest _value;

  @override
  McpGatewayRequest jsonrpc(String? jsonrpc) => this(jsonrpc: jsonrpc);

  @override
  McpGatewayRequest id(Object? id) => this(id: id);

  @override
  McpGatewayRequest method(String? method) => this(method: method);

  @override
  McpGatewayRequest params(Map<String, Object?>? params) =>
      this(params: params);

  @override
  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `McpGatewayRequest(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// McpGatewayRequest(...).copyWith(id: 12, name: "My name")
  /// ````
  McpGatewayRequest call({
    Object? jsonrpc = const $CopyWithPlaceholder(),
    Object? id = const $CopyWithPlaceholder(),
    Object? method = const $CopyWithPlaceholder(),
    Object? params = const $CopyWithPlaceholder(),
  }) {
    return McpGatewayRequest(
      jsonrpc: jsonrpc == const $CopyWithPlaceholder()
          ? _value.jsonrpc
          // ignore: cast_nullable_to_non_nullable
          : jsonrpc as String?,
      id: id == const $CopyWithPlaceholder()
          ? _value.id
          // ignore: cast_nullable_to_non_nullable
          : id as Object?,
      method: method == const $CopyWithPlaceholder()
          ? _value.method
          // ignore: cast_nullable_to_non_nullable
          : method as String?,
      params: params == const $CopyWithPlaceholder()
          ? _value.params
          // ignore: cast_nullable_to_non_nullable
          : params as Map<String, Object?>?,
    );
  }
}

extension $McpGatewayRequestCopyWith on McpGatewayRequest {
  /// Returns a callable class that can be used as follows: `instanceOfMcpGatewayRequest.copyWith(...)` or like so:`instanceOfMcpGatewayRequest.copyWith.fieldName(...)`.
  // ignore: library_private_types_in_public_api
  _$McpGatewayRequestCWProxy get copyWith =>
      _$McpGatewayRequestCWProxyImpl(this);
}

// **************************************************************************
// JsonSerializableGenerator
// **************************************************************************

McpGatewayRequest _$McpGatewayRequestFromJson(Map<String, dynamic> json) =>
    $checkedCreate('McpGatewayRequest', json, ($checkedConvert) {
      final val = McpGatewayRequest(
        jsonrpc: $checkedConvert('jsonrpc', (v) => v as String?),
        id: $checkedConvert('id', (v) => v),
        method: $checkedConvert('method', (v) => v as String?),
        params: $checkedConvert('params', (v) => v as Map<String, dynamic>?),
      );
      return val;
    });

Map<String, dynamic> _$McpGatewayRequestToJson(McpGatewayRequest instance) =>
    <String, dynamic>{
      'jsonrpc': ?instance.jsonrpc,
      'id': ?instance.id,
      'method': ?instance.method,
      'params': ?instance.params,
    };
