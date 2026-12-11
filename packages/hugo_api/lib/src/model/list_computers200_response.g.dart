// GENERATED CODE - DO NOT MODIFY BY HAND

part of 'list_computers200_response.dart';

// **************************************************************************
// CopyWithGenerator
// **************************************************************************

abstract class _$ListComputers200ResponseCWProxy {
  ListComputers200Response items(List<Computer> items);

  ListComputers200Response nextCursor(String? nextCursor);

  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `ListComputers200Response(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// ListComputers200Response(...).copyWith(id: 12, name: "My name")
  /// ````
  ListComputers200Response call({List<Computer> items, String? nextCursor});
}

/// Proxy class for `copyWith` functionality. This is a callable class and can be used as follows: `instanceOfListComputers200Response.copyWith(...)`. Additionally contains functions for specific fields e.g. `instanceOfListComputers200Response.copyWith.fieldName(...)`
class _$ListComputers200ResponseCWProxyImpl
    implements _$ListComputers200ResponseCWProxy {
  const _$ListComputers200ResponseCWProxyImpl(this._value);

  final ListComputers200Response _value;

  @override
  ListComputers200Response items(List<Computer> items) => this(items: items);

  @override
  ListComputers200Response nextCursor(String? nextCursor) =>
      this(nextCursor: nextCursor);

  @override
  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `ListComputers200Response(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// ListComputers200Response(...).copyWith(id: 12, name: "My name")
  /// ````
  ListComputers200Response call({
    Object? items = const $CopyWithPlaceholder(),
    Object? nextCursor = const $CopyWithPlaceholder(),
  }) {
    return ListComputers200Response(
      items: items == const $CopyWithPlaceholder()
          ? _value.items
          // ignore: cast_nullable_to_non_nullable
          : items as List<Computer>,
      nextCursor: nextCursor == const $CopyWithPlaceholder()
          ? _value.nextCursor
          // ignore: cast_nullable_to_non_nullable
          : nextCursor as String?,
    );
  }
}

extension $ListComputers200ResponseCopyWith on ListComputers200Response {
  /// Returns a callable class that can be used as follows: `instanceOfListComputers200Response.copyWith(...)` or like so:`instanceOfListComputers200Response.copyWith.fieldName(...)`.
  // ignore: library_private_types_in_public_api
  _$ListComputers200ResponseCWProxy get copyWith =>
      _$ListComputers200ResponseCWProxyImpl(this);
}

// **************************************************************************
// JsonSerializableGenerator
// **************************************************************************

ListComputers200Response _$ListComputers200ResponseFromJson(
  Map<String, dynamic> json,
) => $checkedCreate('ListComputers200Response', json, ($checkedConvert) {
  $checkKeys(json, requiredKeys: const ['items']);
  final val = ListComputers200Response(
    items: $checkedConvert(
      'items',
      (v) => (v as List<dynamic>)
          .map((e) => Computer.fromJson(e as Map<String, dynamic>))
          .toList(),
    ),
    nextCursor: $checkedConvert('next_cursor', (v) => v as String?),
  );
  return val;
}, fieldKeyMap: const {'nextCursor': 'next_cursor'});

Map<String, dynamic> _$ListComputers200ResponseToJson(
  ListComputers200Response instance,
) => <String, dynamic>{
  'items': instance.items.map((e) => e.toJson()).toList(),
  'next_cursor': ?instance.nextCursor,
};
