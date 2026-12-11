// GENERATED CODE - DO NOT MODIFY BY HAND

part of 'list_mcp_servers200_response.dart';

// **************************************************************************
// CopyWithGenerator
// **************************************************************************

abstract class _$ListMcpServers200ResponseCWProxy {
  ListMcpServers200Response items(List<McpServer> items);

  ListMcpServers200Response nextCursor(String? nextCursor);

  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `ListMcpServers200Response(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// ListMcpServers200Response(...).copyWith(id: 12, name: "My name")
  /// ````
  ListMcpServers200Response call({List<McpServer> items, String? nextCursor});
}

/// Proxy class for `copyWith` functionality. This is a callable class and can be used as follows: `instanceOfListMcpServers200Response.copyWith(...)`. Additionally contains functions for specific fields e.g. `instanceOfListMcpServers200Response.copyWith.fieldName(...)`
class _$ListMcpServers200ResponseCWProxyImpl
    implements _$ListMcpServers200ResponseCWProxy {
  const _$ListMcpServers200ResponseCWProxyImpl(this._value);

  final ListMcpServers200Response _value;

  @override
  ListMcpServers200Response items(List<McpServer> items) => this(items: items);

  @override
  ListMcpServers200Response nextCursor(String? nextCursor) =>
      this(nextCursor: nextCursor);

  @override
  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `ListMcpServers200Response(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// ListMcpServers200Response(...).copyWith(id: 12, name: "My name")
  /// ````
  ListMcpServers200Response call({
    Object? items = const $CopyWithPlaceholder(),
    Object? nextCursor = const $CopyWithPlaceholder(),
  }) {
    return ListMcpServers200Response(
      items: items == const $CopyWithPlaceholder()
          ? _value.items
          // ignore: cast_nullable_to_non_nullable
          : items as List<McpServer>,
      nextCursor: nextCursor == const $CopyWithPlaceholder()
          ? _value.nextCursor
          // ignore: cast_nullable_to_non_nullable
          : nextCursor as String?,
    );
  }
}

extension $ListMcpServers200ResponseCopyWith on ListMcpServers200Response {
  /// Returns a callable class that can be used as follows: `instanceOfListMcpServers200Response.copyWith(...)` or like so:`instanceOfListMcpServers200Response.copyWith.fieldName(...)`.
  // ignore: library_private_types_in_public_api
  _$ListMcpServers200ResponseCWProxy get copyWith =>
      _$ListMcpServers200ResponseCWProxyImpl(this);
}

// **************************************************************************
// JsonSerializableGenerator
// **************************************************************************

ListMcpServers200Response _$ListMcpServers200ResponseFromJson(
  Map<String, dynamic> json,
) => $checkedCreate('ListMcpServers200Response', json, ($checkedConvert) {
  $checkKeys(json, requiredKeys: const ['items']);
  final val = ListMcpServers200Response(
    items: $checkedConvert(
      'items',
      (v) => (v as List<dynamic>)
          .map((e) => McpServer.fromJson(e as Map<String, dynamic>))
          .toList(),
    ),
    nextCursor: $checkedConvert('next_cursor', (v) => v as String?),
  );
  return val;
}, fieldKeyMap: const {'nextCursor': 'next_cursor'});

Map<String, dynamic> _$ListMcpServers200ResponseToJson(
  ListMcpServers200Response instance,
) => <String, dynamic>{
  'items': instance.items.map((e) => e.toJson()).toList(),
  'next_cursor': ?instance.nextCursor,
};
