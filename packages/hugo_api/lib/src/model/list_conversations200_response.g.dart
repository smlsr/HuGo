// GENERATED CODE - DO NOT MODIFY BY HAND

part of 'list_conversations200_response.dart';

// **************************************************************************
// CopyWithGenerator
// **************************************************************************

abstract class _$ListConversations200ResponseCWProxy {
  ListConversations200Response items(List<Conversation> items);

  ListConversations200Response nextCursor(String? nextCursor);

  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `ListConversations200Response(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// ListConversations200Response(...).copyWith(id: 12, name: "My name")
  /// ````
  ListConversations200Response call({
    List<Conversation> items,
    String? nextCursor,
  });
}

/// Proxy class for `copyWith` functionality. This is a callable class and can be used as follows: `instanceOfListConversations200Response.copyWith(...)`. Additionally contains functions for specific fields e.g. `instanceOfListConversations200Response.copyWith.fieldName(...)`
class _$ListConversations200ResponseCWProxyImpl
    implements _$ListConversations200ResponseCWProxy {
  const _$ListConversations200ResponseCWProxyImpl(this._value);

  final ListConversations200Response _value;

  @override
  ListConversations200Response items(List<Conversation> items) =>
      this(items: items);

  @override
  ListConversations200Response nextCursor(String? nextCursor) =>
      this(nextCursor: nextCursor);

  @override
  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `ListConversations200Response(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// ListConversations200Response(...).copyWith(id: 12, name: "My name")
  /// ````
  ListConversations200Response call({
    Object? items = const $CopyWithPlaceholder(),
    Object? nextCursor = const $CopyWithPlaceholder(),
  }) {
    return ListConversations200Response(
      items: items == const $CopyWithPlaceholder()
          ? _value.items
          // ignore: cast_nullable_to_non_nullable
          : items as List<Conversation>,
      nextCursor: nextCursor == const $CopyWithPlaceholder()
          ? _value.nextCursor
          // ignore: cast_nullable_to_non_nullable
          : nextCursor as String?,
    );
  }
}

extension $ListConversations200ResponseCopyWith
    on ListConversations200Response {
  /// Returns a callable class that can be used as follows: `instanceOfListConversations200Response.copyWith(...)` or like so:`instanceOfListConversations200Response.copyWith.fieldName(...)`.
  // ignore: library_private_types_in_public_api
  _$ListConversations200ResponseCWProxy get copyWith =>
      _$ListConversations200ResponseCWProxyImpl(this);
}

// **************************************************************************
// JsonSerializableGenerator
// **************************************************************************

ListConversations200Response _$ListConversations200ResponseFromJson(
  Map<String, dynamic> json,
) => $checkedCreate(
  'ListConversations200Response',
  json,
  ($checkedConvert) {
    $checkKeys(json, requiredKeys: const ['items']);
    final val = ListConversations200Response(
      items: $checkedConvert(
        'items',
        (v) => (v as List<dynamic>)
            .map((e) => Conversation.fromJson(e as Map<String, dynamic>))
            .toList(),
      ),
      nextCursor: $checkedConvert('next_cursor', (v) => v as String?),
    );
    return val;
  },
  fieldKeyMap: const {'nextCursor': 'next_cursor'},
);

Map<String, dynamic> _$ListConversations200ResponseToJson(
  ListConversations200Response instance,
) => <String, dynamic>{
  'items': instance.items.map((e) => e.toJson()).toList(),
  'next_cursor': ?instance.nextCursor,
};
