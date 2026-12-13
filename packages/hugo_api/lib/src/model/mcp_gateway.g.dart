// GENERATED CODE - DO NOT MODIFY BY HAND

part of 'mcp_gateway.dart';

// **************************************************************************
// CopyWithGenerator
// **************************************************************************

abstract class _$McpGatewayCWProxy {
  McpGateway jsonrpc(String jsonrpc);

  McpGateway id(Object? id);

  McpGateway result(Map<String, Object?>? result);

  McpGateway error(McpGatewayError? error);

  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `McpGateway(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// McpGateway(...).copyWith(id: 12, name: "My name")
  /// ````
  McpGateway call({
    String jsonrpc,
    Object? id,
    Map<String, Object?>? result,
    McpGatewayError? error,
  });
}

/// Proxy class for `copyWith` functionality. This is a callable class and can be used as follows: `instanceOfMcpGateway.copyWith(...)`. Additionally contains functions for specific fields e.g. `instanceOfMcpGateway.copyWith.fieldName(...)`
class _$McpGatewayCWProxyImpl implements _$McpGatewayCWProxy {
  const _$McpGatewayCWProxyImpl(this._value);

  final McpGateway _value;

  @override
  McpGateway jsonrpc(String jsonrpc) => this(jsonrpc: jsonrpc);

  @override
  McpGateway id(Object? id) => this(id: id);

  @override
  McpGateway result(Map<String, Object?>? result) => this(result: result);

  @override
  McpGateway error(McpGatewayError? error) => this(error: error);

  @override
  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `McpGateway(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// McpGateway(...).copyWith(id: 12, name: "My name")
  /// ````
  McpGateway call({
    Object? jsonrpc = const $CopyWithPlaceholder(),
    Object? id = const $CopyWithPlaceholder(),
    Object? result = const $CopyWithPlaceholder(),
    Object? error = const $CopyWithPlaceholder(),
  }) {
    return McpGateway(
      jsonrpc: jsonrpc == const $CopyWithPlaceholder()
          ? _value.jsonrpc
          // ignore: cast_nullable_to_non_nullable
          : jsonrpc as String,
      id: id == const $CopyWithPlaceholder()
          ? _value.id
          // ignore: cast_nullable_to_non_nullable
          : id as Object?,
      result: result == const $CopyWithPlaceholder()
          ? _value.result
          // ignore: cast_nullable_to_non_nullable
          : result as Map<String, Object?>?,
      error: error == const $CopyWithPlaceholder()
          ? _value.error
          // ignore: cast_nullable_to_non_nullable
          : error as McpGatewayError?,
    );
  }
}

extension $McpGatewayCopyWith on McpGateway {
  /// Returns a callable class that can be used as follows: `instanceOfMcpGateway.copyWith(...)` or like so:`instanceOfMcpGateway.copyWith.fieldName(...)`.
  // ignore: library_private_types_in_public_api
  _$McpGatewayCWProxy get copyWith => _$McpGatewayCWProxyImpl(this);
}

// **************************************************************************
// JsonSerializableGenerator
// **************************************************************************

McpGateway _$McpGatewayFromJson(Map<String, dynamic> json) =>
    $checkedCreate('McpGateway', json, ($checkedConvert) {
      $checkKeys(json, requiredKeys: const ['jsonrpc']);
      final val = McpGateway(
        jsonrpc: $checkedConvert('jsonrpc', (v) => v as String),
        id: $checkedConvert('id', (v) => v),
        result: $checkedConvert('result', (v) => v as Map<String, dynamic>?),
        error: $checkedConvert(
          'error',
          (v) => v == null
              ? null
              : McpGatewayError.fromJson(v as Map<String, dynamic>),
        ),
      );
      return val;
    });

Map<String, dynamic> _$McpGatewayToJson(McpGateway instance) =>
    <String, dynamic>{
      'jsonrpc': instance.jsonrpc,
      'id': ?instance.id,
      'result': ?instance.result,
      'error': ?instance.error?.toJson(),
    };
