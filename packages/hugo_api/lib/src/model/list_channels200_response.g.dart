// GENERATED CODE - DO NOT MODIFY BY HAND

part of 'list_channels200_response.dart';

// **************************************************************************
// CopyWithGenerator
// **************************************************************************

abstract class _$ListChannels200ResponseCWProxy {
  ListChannels200Response items(List<Channel> items);

  ListChannels200Response nextCursor(String? nextCursor);

  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `ListChannels200Response(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// ListChannels200Response(...).copyWith(id: 12, name: "My name")
  /// ````
  ListChannels200Response call({List<Channel> items, String? nextCursor});
}

/// Proxy class for `copyWith` functionality. This is a callable class and can be used as follows: `instanceOfListChannels200Response.copyWith(...)`. Additionally contains functions for specific fields e.g. `instanceOfListChannels200Response.copyWith.fieldName(...)`
class _$ListChannels200ResponseCWProxyImpl
    implements _$ListChannels200ResponseCWProxy {
  const _$ListChannels200ResponseCWProxyImpl(this._value);

  final ListChannels200Response _value;

  @override
  ListChannels200Response items(List<Channel> items) => this(items: items);

  @override
  ListChannels200Response nextCursor(String? nextCursor) =>
      this(nextCursor: nextCursor);

  @override
  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `ListChannels200Response(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// ListChannels200Response(...).copyWith(id: 12, name: "My name")
  /// ````
  ListChannels200Response call({
    Object? items = const $CopyWithPlaceholder(),
    Object? nextCursor = const $CopyWithPlaceholder(),
  }) {
    return ListChannels200Response(
      items: items == const $CopyWithPlaceholder()
          ? _value.items
          // ignore: cast_nullable_to_non_nullable
          : items as List<Channel>,
      nextCursor: nextCursor == const $CopyWithPlaceholder()
          ? _value.nextCursor
          // ignore: cast_nullable_to_non_nullable
          : nextCursor as String?,
    );
  }
}

extension $ListChannels200ResponseCopyWith on ListChannels200Response {
  /// Returns a callable class that can be used as follows: `instanceOfListChannels200Response.copyWith(...)` or like so:`instanceOfListChannels200Response.copyWith.fieldName(...)`.
  // ignore: library_private_types_in_public_api
  _$ListChannels200ResponseCWProxy get copyWith =>
      _$ListChannels200ResponseCWProxyImpl(this);
}

// **************************************************************************
// JsonSerializableGenerator
// **************************************************************************

ListChannels200Response _$ListChannels200ResponseFromJson(
  Map<String, dynamic> json,
) => $checkedCreate('ListChannels200Response', json, ($checkedConvert) {
  $checkKeys(json, requiredKeys: const ['items']);
  final val = ListChannels200Response(
    items: $checkedConvert(
      'items',
      (v) => (v as List<dynamic>)
          .map((e) => Channel.fromJson(e as Map<String, dynamic>))
          .toList(),
    ),
    nextCursor: $checkedConvert('next_cursor', (v) => v as String?),
  );
  return val;
}, fieldKeyMap: const {'nextCursor': 'next_cursor'});

Map<String, dynamic> _$ListChannels200ResponseToJson(
  ListChannels200Response instance,
) => <String, dynamic>{
  'items': instance.items.map((e) => e.toJson()).toList(),
  'next_cursor': ?instance.nextCursor,
};
