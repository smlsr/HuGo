// GENERATED CODE - DO NOT MODIFY BY HAND

part of 'list_api_keys200_response.dart';

// **************************************************************************
// CopyWithGenerator
// **************************************************************************

abstract class _$ListApiKeys200ResponseCWProxy {
  ListApiKeys200Response items(List<ApiKey> items);

  ListApiKeys200Response nextCursor(String? nextCursor);

  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `ListApiKeys200Response(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// ListApiKeys200Response(...).copyWith(id: 12, name: "My name")
  /// ````
  ListApiKeys200Response call({List<ApiKey> items, String? nextCursor});
}

/// Proxy class for `copyWith` functionality. This is a callable class and can be used as follows: `instanceOfListApiKeys200Response.copyWith(...)`. Additionally contains functions for specific fields e.g. `instanceOfListApiKeys200Response.copyWith.fieldName(...)`
class _$ListApiKeys200ResponseCWProxyImpl
    implements _$ListApiKeys200ResponseCWProxy {
  const _$ListApiKeys200ResponseCWProxyImpl(this._value);

  final ListApiKeys200Response _value;

  @override
  ListApiKeys200Response items(List<ApiKey> items) => this(items: items);

  @override
  ListApiKeys200Response nextCursor(String? nextCursor) =>
      this(nextCursor: nextCursor);

  @override
  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `ListApiKeys200Response(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// ListApiKeys200Response(...).copyWith(id: 12, name: "My name")
  /// ````
  ListApiKeys200Response call({
    Object? items = const $CopyWithPlaceholder(),
    Object? nextCursor = const $CopyWithPlaceholder(),
  }) {
    return ListApiKeys200Response(
      items: items == const $CopyWithPlaceholder()
          ? _value.items
          // ignore: cast_nullable_to_non_nullable
          : items as List<ApiKey>,
      nextCursor: nextCursor == const $CopyWithPlaceholder()
          ? _value.nextCursor
          // ignore: cast_nullable_to_non_nullable
          : nextCursor as String?,
    );
  }
}

extension $ListApiKeys200ResponseCopyWith on ListApiKeys200Response {
  /// Returns a callable class that can be used as follows: `instanceOfListApiKeys200Response.copyWith(...)` or like so:`instanceOfListApiKeys200Response.copyWith.fieldName(...)`.
  // ignore: library_private_types_in_public_api
  _$ListApiKeys200ResponseCWProxy get copyWith =>
      _$ListApiKeys200ResponseCWProxyImpl(this);
}

// **************************************************************************
// JsonSerializableGenerator
// **************************************************************************

ListApiKeys200Response _$ListApiKeys200ResponseFromJson(
  Map<String, dynamic> json,
) => $checkedCreate('ListApiKeys200Response', json, ($checkedConvert) {
  $checkKeys(json, requiredKeys: const ['items']);
  final val = ListApiKeys200Response(
    items: $checkedConvert(
      'items',
      (v) => (v as List<dynamic>)
          .map((e) => ApiKey.fromJson(e as Map<String, dynamic>))
          .toList(),
    ),
    nextCursor: $checkedConvert('next_cursor', (v) => v as String?),
  );
  return val;
}, fieldKeyMap: const {'nextCursor': 'next_cursor'});

Map<String, dynamic> _$ListApiKeys200ResponseToJson(
  ListApiKeys200Response instance,
) => <String, dynamic>{
  'items': instance.items.map((e) => e.toJson()).toList(),
  'next_cursor': ?instance.nextCursor,
};
