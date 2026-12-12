// GENERATED CODE - DO NOT MODIFY BY HAND

part of 'list_computer_files200_response.dart';

// **************************************************************************
// CopyWithGenerator
// **************************************************************************

abstract class _$ListComputerFiles200ResponseCWProxy {
  ListComputerFiles200Response items(List<ComputerFileEntry> items);

  ListComputerFiles200Response path(String? path);

  ListComputerFiles200Response nextCursor(String? nextCursor);

  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `ListComputerFiles200Response(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// ListComputerFiles200Response(...).copyWith(id: 12, name: "My name")
  /// ````
  ListComputerFiles200Response call({
    List<ComputerFileEntry> items,
    String? path,
    String? nextCursor,
  });
}

/// Proxy class for `copyWith` functionality. This is a callable class and can be used as follows: `instanceOfListComputerFiles200Response.copyWith(...)`. Additionally contains functions for specific fields e.g. `instanceOfListComputerFiles200Response.copyWith.fieldName(...)`
class _$ListComputerFiles200ResponseCWProxyImpl
    implements _$ListComputerFiles200ResponseCWProxy {
  const _$ListComputerFiles200ResponseCWProxyImpl(this._value);

  final ListComputerFiles200Response _value;

  @override
  ListComputerFiles200Response items(List<ComputerFileEntry> items) =>
      this(items: items);

  @override
  ListComputerFiles200Response path(String? path) => this(path: path);

  @override
  ListComputerFiles200Response nextCursor(String? nextCursor) =>
      this(nextCursor: nextCursor);

  @override
  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `ListComputerFiles200Response(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// ListComputerFiles200Response(...).copyWith(id: 12, name: "My name")
  /// ````
  ListComputerFiles200Response call({
    Object? items = const $CopyWithPlaceholder(),
    Object? path = const $CopyWithPlaceholder(),
    Object? nextCursor = const $CopyWithPlaceholder(),
  }) {
    return ListComputerFiles200Response(
      items: items == const $CopyWithPlaceholder()
          ? _value.items
          // ignore: cast_nullable_to_non_nullable
          : items as List<ComputerFileEntry>,
      path: path == const $CopyWithPlaceholder()
          ? _value.path
          // ignore: cast_nullable_to_non_nullable
          : path as String?,
      nextCursor: nextCursor == const $CopyWithPlaceholder()
          ? _value.nextCursor
          // ignore: cast_nullable_to_non_nullable
          : nextCursor as String?,
    );
  }
}

extension $ListComputerFiles200ResponseCopyWith
    on ListComputerFiles200Response {
  /// Returns a callable class that can be used as follows: `instanceOfListComputerFiles200Response.copyWith(...)` or like so:`instanceOfListComputerFiles200Response.copyWith.fieldName(...)`.
  // ignore: library_private_types_in_public_api
  _$ListComputerFiles200ResponseCWProxy get copyWith =>
      _$ListComputerFiles200ResponseCWProxyImpl(this);
}

// **************************************************************************
// JsonSerializableGenerator
// **************************************************************************

ListComputerFiles200Response _$ListComputerFiles200ResponseFromJson(
  Map<String, dynamic> json,
) => $checkedCreate(
  'ListComputerFiles200Response',
  json,
  ($checkedConvert) {
    $checkKeys(json, requiredKeys: const ['items']);
    final val = ListComputerFiles200Response(
      items: $checkedConvert(
        'items',
        (v) => (v as List<dynamic>)
            .map((e) => ComputerFileEntry.fromJson(e as Map<String, dynamic>))
            .toList(),
      ),
      path: $checkedConvert('path', (v) => v as String?),
      nextCursor: $checkedConvert('next_cursor', (v) => v as String?),
    );
    return val;
  },
  fieldKeyMap: const {'nextCursor': 'next_cursor'},
);

Map<String, dynamic> _$ListComputerFiles200ResponseToJson(
  ListComputerFiles200Response instance,
) => <String, dynamic>{
  'items': instance.items.map((e) => e.toJson()).toList(),
  'path': ?instance.path,
  'next_cursor': ?instance.nextCursor,
};
