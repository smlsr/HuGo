// GENERATED CODE - DO NOT MODIFY BY HAND

part of 'search_registry200_response.dart';

// **************************************************************************
// CopyWithGenerator
// **************************************************************************

abstract class _$SearchRegistry200ResponseCWProxy {
  SearchRegistry200Response items(List<RegistryPlugin> items);

  SearchRegistry200Response nextCursor(String? nextCursor);

  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `SearchRegistry200Response(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// SearchRegistry200Response(...).copyWith(id: 12, name: "My name")
  /// ````
  SearchRegistry200Response call({
    List<RegistryPlugin> items,
    String? nextCursor,
  });
}

/// Proxy class for `copyWith` functionality. This is a callable class and can be used as follows: `instanceOfSearchRegistry200Response.copyWith(...)`. Additionally contains functions for specific fields e.g. `instanceOfSearchRegistry200Response.copyWith.fieldName(...)`
class _$SearchRegistry200ResponseCWProxyImpl
    implements _$SearchRegistry200ResponseCWProxy {
  const _$SearchRegistry200ResponseCWProxyImpl(this._value);

  final SearchRegistry200Response _value;

  @override
  SearchRegistry200Response items(List<RegistryPlugin> items) =>
      this(items: items);

  @override
  SearchRegistry200Response nextCursor(String? nextCursor) =>
      this(nextCursor: nextCursor);

  @override
  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `SearchRegistry200Response(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// SearchRegistry200Response(...).copyWith(id: 12, name: "My name")
  /// ````
  SearchRegistry200Response call({
    Object? items = const $CopyWithPlaceholder(),
    Object? nextCursor = const $CopyWithPlaceholder(),
  }) {
    return SearchRegistry200Response(
      items: items == const $CopyWithPlaceholder()
          ? _value.items
          // ignore: cast_nullable_to_non_nullable
          : items as List<RegistryPlugin>,
      nextCursor: nextCursor == const $CopyWithPlaceholder()
          ? _value.nextCursor
          // ignore: cast_nullable_to_non_nullable
          : nextCursor as String?,
    );
  }
}

extension $SearchRegistry200ResponseCopyWith on SearchRegistry200Response {
  /// Returns a callable class that can be used as follows: `instanceOfSearchRegistry200Response.copyWith(...)` or like so:`instanceOfSearchRegistry200Response.copyWith.fieldName(...)`.
  // ignore: library_private_types_in_public_api
  _$SearchRegistry200ResponseCWProxy get copyWith =>
      _$SearchRegistry200ResponseCWProxyImpl(this);
}

// **************************************************************************
// JsonSerializableGenerator
// **************************************************************************

SearchRegistry200Response _$SearchRegistry200ResponseFromJson(
  Map<String, dynamic> json,
) => $checkedCreate('SearchRegistry200Response', json, ($checkedConvert) {
  $checkKeys(json, requiredKeys: const ['items']);
  final val = SearchRegistry200Response(
    items: $checkedConvert(
      'items',
      (v) => (v as List<dynamic>)
          .map((e) => RegistryPlugin.fromJson(e as Map<String, dynamic>))
          .toList(),
    ),
    nextCursor: $checkedConvert('next_cursor', (v) => v as String?),
  );
  return val;
}, fieldKeyMap: const {'nextCursor': 'next_cursor'});

Map<String, dynamic> _$SearchRegistry200ResponseToJson(
  SearchRegistry200Response instance,
) => <String, dynamic>{
  'items': instance.items.map((e) => e.toJson()).toList(),
  'next_cursor': ?instance.nextCursor,
};
