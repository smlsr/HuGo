// GENERATED CODE - DO NOT MODIFY BY HAND

part of 'list_memory_files200_response.dart';

// **************************************************************************
// CopyWithGenerator
// **************************************************************************

abstract class _$ListMemoryFiles200ResponseCWProxy {
  ListMemoryFiles200Response items(List<MemoryFile> items);

  ListMemoryFiles200Response nextCursor(String? nextCursor);

  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `ListMemoryFiles200Response(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// ListMemoryFiles200Response(...).copyWith(id: 12, name: "My name")
  /// ````
  ListMemoryFiles200Response call({List<MemoryFile> items, String? nextCursor});
}

/// Proxy class for `copyWith` functionality. This is a callable class and can be used as follows: `instanceOfListMemoryFiles200Response.copyWith(...)`. Additionally contains functions for specific fields e.g. `instanceOfListMemoryFiles200Response.copyWith.fieldName(...)`
class _$ListMemoryFiles200ResponseCWProxyImpl
    implements _$ListMemoryFiles200ResponseCWProxy {
  const _$ListMemoryFiles200ResponseCWProxyImpl(this._value);

  final ListMemoryFiles200Response _value;

  @override
  ListMemoryFiles200Response items(List<MemoryFile> items) =>
      this(items: items);

  @override
  ListMemoryFiles200Response nextCursor(String? nextCursor) =>
      this(nextCursor: nextCursor);

  @override
  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `ListMemoryFiles200Response(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// ListMemoryFiles200Response(...).copyWith(id: 12, name: "My name")
  /// ````
  ListMemoryFiles200Response call({
    Object? items = const $CopyWithPlaceholder(),
    Object? nextCursor = const $CopyWithPlaceholder(),
  }) {
    return ListMemoryFiles200Response(
      items: items == const $CopyWithPlaceholder()
          ? _value.items
          // ignore: cast_nullable_to_non_nullable
          : items as List<MemoryFile>,
      nextCursor: nextCursor == const $CopyWithPlaceholder()
          ? _value.nextCursor
          // ignore: cast_nullable_to_non_nullable
          : nextCursor as String?,
    );
  }
}

extension $ListMemoryFiles200ResponseCopyWith on ListMemoryFiles200Response {
  /// Returns a callable class that can be used as follows: `instanceOfListMemoryFiles200Response.copyWith(...)` or like so:`instanceOfListMemoryFiles200Response.copyWith.fieldName(...)`.
  // ignore: library_private_types_in_public_api
  _$ListMemoryFiles200ResponseCWProxy get copyWith =>
      _$ListMemoryFiles200ResponseCWProxyImpl(this);
}

// **************************************************************************
// JsonSerializableGenerator
// **************************************************************************

ListMemoryFiles200Response _$ListMemoryFiles200ResponseFromJson(
  Map<String, dynamic> json,
) => $checkedCreate(
  'ListMemoryFiles200Response',
  json,
  ($checkedConvert) {
    $checkKeys(json, requiredKeys: const ['items']);
    final val = ListMemoryFiles200Response(
      items: $checkedConvert(
        'items',
        (v) => (v as List<dynamic>)
            .map((e) => MemoryFile.fromJson(e as Map<String, dynamic>))
            .toList(),
      ),
      nextCursor: $checkedConvert('next_cursor', (v) => v as String?),
    );
    return val;
  },
  fieldKeyMap: const {'nextCursor': 'next_cursor'},
);

Map<String, dynamic> _$ListMemoryFiles200ResponseToJson(
  ListMemoryFiles200Response instance,
) => <String, dynamic>{
  'items': instance.items.map((e) => e.toJson()).toList(),
  'next_cursor': ?instance.nextCursor,
};
