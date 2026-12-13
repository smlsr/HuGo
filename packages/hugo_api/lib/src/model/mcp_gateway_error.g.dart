// GENERATED CODE - DO NOT MODIFY BY HAND

part of 'mcp_gateway_error.dart';

// **************************************************************************
// CopyWithGenerator
// **************************************************************************

abstract class _$McpGatewayErrorCWProxy {
  McpGatewayError code(int code);

  McpGatewayError message(String message);

  McpGatewayError data(Object? data);

  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `McpGatewayError(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// McpGatewayError(...).copyWith(id: 12, name: "My name")
  /// ````
  McpGatewayError call({int code, String message, Object? data});
}

/// Proxy class for `copyWith` functionality. This is a callable class and can be used as follows: `instanceOfMcpGatewayError.copyWith(...)`. Additionally contains functions for specific fields e.g. `instanceOfMcpGatewayError.copyWith.fieldName(...)`
class _$McpGatewayErrorCWProxyImpl implements _$McpGatewayErrorCWProxy {
  const _$McpGatewayErrorCWProxyImpl(this._value);

  final McpGatewayError _value;

  @override
  McpGatewayError code(int code) => this(code: code);

  @override
  McpGatewayError message(String message) => this(message: message);

  @override
  McpGatewayError data(Object? data) => this(data: data);

  @override
  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `McpGatewayError(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// McpGatewayError(...).copyWith(id: 12, name: "My name")
  /// ````
  McpGatewayError call({
    Object? code = const $CopyWithPlaceholder(),
    Object? message = const $CopyWithPlaceholder(),
    Object? data = const $CopyWithPlaceholder(),
  }) {
    return McpGatewayError(
      code: code == const $CopyWithPlaceholder()
          ? _value.code
          // ignore: cast_nullable_to_non_nullable
          : code as int,
      message: message == const $CopyWithPlaceholder()
          ? _value.message
          // ignore: cast_nullable_to_non_nullable
          : message as String,
      data: data == const $CopyWithPlaceholder()
          ? _value.data
          // ignore: cast_nullable_to_non_nullable
          : data as Object?,
    );
  }
}

extension $McpGatewayErrorCopyWith on McpGatewayError {
  /// Returns a callable class that can be used as follows: `instanceOfMcpGatewayError.copyWith(...)` or like so:`instanceOfMcpGatewayError.copyWith.fieldName(...)`.
  // ignore: library_private_types_in_public_api
  _$McpGatewayErrorCWProxy get copyWith => _$McpGatewayErrorCWProxyImpl(this);
}

// **************************************************************************
// JsonSerializableGenerator
// **************************************************************************

McpGatewayError _$McpGatewayErrorFromJson(Map<String, dynamic> json) =>
    $checkedCreate('McpGatewayError', json, ($checkedConvert) {
      $checkKeys(json, requiredKeys: const ['code', 'message']);
      final val = McpGatewayError(
        code: $checkedConvert('code', (v) => (v as num).toInt()),
        message: $checkedConvert('message', (v) => v as String),
        data: $checkedConvert('data', (v) => v),
      );
      return val;
    });

Map<String, dynamic> _$McpGatewayErrorToJson(McpGatewayError instance) =>
    <String, dynamic>{
      'code': instance.code,
      'message': instance.message,
      'data': ?instance.data,
    };
