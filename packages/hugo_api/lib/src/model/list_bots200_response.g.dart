// GENERATED CODE - DO NOT MODIFY BY HAND

part of 'list_bots200_response.dart';

// **************************************************************************
// CopyWithGenerator
// **************************************************************************

abstract class _$ListBots200ResponseCWProxy {
  ListBots200Response items(List<Bot> items);

  ListBots200Response nextCursor(String? nextCursor);

  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `ListBots200Response(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// ListBots200Response(...).copyWith(id: 12, name: "My name")
  /// ````
  ListBots200Response call({List<Bot> items, String? nextCursor});
}

/// Proxy class for `copyWith` functionality. This is a callable class and can be used as follows: `instanceOfListBots200Response.copyWith(...)`. Additionally contains functions for specific fields e.g. `instanceOfListBots200Response.copyWith.fieldName(...)`
class _$ListBots200ResponseCWProxyImpl implements _$ListBots200ResponseCWProxy {
  const _$ListBots200ResponseCWProxyImpl(this._value);

  final ListBots200Response _value;

  @override
  ListBots200Response items(List<Bot> items) => this(items: items);

  @override
  ListBots200Response nextCursor(String? nextCursor) =>
      this(nextCursor: nextCursor);

  @override
  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `ListBots200Response(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// ListBots200Response(...).copyWith(id: 12, name: "My name")
  /// ````
  ListBots200Response call({
    Object? items = const $CopyWithPlaceholder(),
    Object? nextCursor = const $CopyWithPlaceholder(),
  }) {
    return ListBots200Response(
      items: items == const $CopyWithPlaceholder()
          ? _value.items
          // ignore: cast_nullable_to_non_nullable
          : items as List<Bot>,
      nextCursor: nextCursor == const $CopyWithPlaceholder()
          ? _value.nextCursor
          // ignore: cast_nullable_to_non_nullable
          : nextCursor as String?,
    );
  }
}

extension $ListBots200ResponseCopyWith on ListBots200Response {
  /// Returns a callable class that can be used as follows: `instanceOfListBots200Response.copyWith(...)` or like so:`instanceOfListBots200Response.copyWith.fieldName(...)`.
  // ignore: library_private_types_in_public_api
  _$ListBots200ResponseCWProxy get copyWith =>
      _$ListBots200ResponseCWProxyImpl(this);
}

// **************************************************************************
// JsonSerializableGenerator
// **************************************************************************

ListBots200Response _$ListBots200ResponseFromJson(Map<String, dynamic> json) =>
    $checkedCreate('ListBots200Response', json, ($checkedConvert) {
      $checkKeys(json, requiredKeys: const ['items']);
      final val = ListBots200Response(
        items: $checkedConvert(
          'items',
          (v) => (v as List<dynamic>)
              .map((e) => Bot.fromJson(e as Map<String, dynamic>))
              .toList(),
        ),
        nextCursor: $checkedConvert('next_cursor', (v) => v as String?),
      );
      return val;
    }, fieldKeyMap: const {'nextCursor': 'next_cursor'});

Map<String, dynamic> _$ListBots200ResponseToJson(
  ListBots200Response instance,
) => <String, dynamic>{
  'items': instance.items.map((e) => e.toJson()).toList(),
  'next_cursor': ?instance.nextCursor,
};
