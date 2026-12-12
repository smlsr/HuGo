// GENERATED CODE - DO NOT MODIFY BY HAND

part of 'list_mcp_tools200_response.dart';

// **************************************************************************
// CopyWithGenerator
// **************************************************************************

abstract class _$ListMcpTools200ResponseCWProxy {
  ListMcpTools200Response items(List<McpTool> items);

  ListMcpTools200Response nextCursor(String? nextCursor);

  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `ListMcpTools200Response(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// ListMcpTools200Response(...).copyWith(id: 12, name: "My name")
  /// ````
  ListMcpTools200Response call({List<McpTool> items, String? nextCursor});
}

/// Proxy class for `copyWith` functionality. This is a callable class and can be used as follows: `instanceOfListMcpTools200Response.copyWith(...)`. Additionally contains functions for specific fields e.g. `instanceOfListMcpTools200Response.copyWith.fieldName(...)`
class _$ListMcpTools200ResponseCWProxyImpl
    implements _$ListMcpTools200ResponseCWProxy {
  const _$ListMcpTools200ResponseCWProxyImpl(this._value);

  final ListMcpTools200Response _value;

  @override
  ListMcpTools200Response items(List<McpTool> items) => this(items: items);

  @override
  ListMcpTools200Response nextCursor(String? nextCursor) =>
      this(nextCursor: nextCursor);

  @override
  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `ListMcpTools200Response(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// ListMcpTools200Response(...).copyWith(id: 12, name: "My name")
  /// ````
  ListMcpTools200Response call({
    Object? items = const $CopyWithPlaceholder(),
    Object? nextCursor = const $CopyWithPlaceholder(),
  }) {
    return ListMcpTools200Response(
      items: items == const $CopyWithPlaceholder()
          ? _value.items
          // ignore: cast_nullable_to_non_nullable
          : items as List<McpTool>,
      nextCursor: nextCursor == const $CopyWithPlaceholder()
          ? _value.nextCursor
          // ignore: cast_nullable_to_non_nullable
          : nextCursor as String?,
    );
  }
}

extension $ListMcpTools200ResponseCopyWith on ListMcpTools200Response {
  /// Returns a callable class that can be used as follows: `instanceOfListMcpTools200Response.copyWith(...)` or like so:`instanceOfListMcpTools200Response.copyWith.fieldName(...)`.
  // ignore: library_private_types_in_public_api
  _$ListMcpTools200ResponseCWProxy get copyWith =>
      _$ListMcpTools200ResponseCWProxyImpl(this);
}

// **************************************************************************
// JsonSerializableGenerator
// **************************************************************************

ListMcpTools200Response _$ListMcpTools200ResponseFromJson(
  Map<String, dynamic> json,
) => $checkedCreate('ListMcpTools200Response', json, ($checkedConvert) {
  $checkKeys(json, requiredKeys: const ['items']);
  final val = ListMcpTools200Response(
    items: $checkedConvert(
      'items',
      (v) => (v as List<dynamic>)
          .map((e) => McpTool.fromJson(e as Map<String, dynamic>))
          .toList(),
    ),
    nextCursor: $checkedConvert('next_cursor', (v) => v as String?),
  );
  return val;
}, fieldKeyMap: const {'nextCursor': 'next_cursor'});

Map<String, dynamic> _$ListMcpTools200ResponseToJson(
  ListMcpTools200Response instance,
) => <String, dynamic>{
  'items': instance.items.map((e) => e.toJson()).toList(),
  'next_cursor': ?instance.nextCursor,
};
