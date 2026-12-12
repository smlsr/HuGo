// GENERATED CODE - DO NOT MODIFY BY HAND

part of 'list_known_directory200_response.dart';

// **************************************************************************
// CopyWithGenerator
// **************************************************************************

abstract class _$ListKnownDirectory200ResponseCWProxy {
  ListKnownDirectory200Response items(List<KnownConnectorDirectoryEntry> items);

  ListKnownDirectory200Response nextCursor(String? nextCursor);

  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `ListKnownDirectory200Response(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// ListKnownDirectory200Response(...).copyWith(id: 12, name: "My name")
  /// ````
  ListKnownDirectory200Response call({
    List<KnownConnectorDirectoryEntry> items,
    String? nextCursor,
  });
}

/// Proxy class for `copyWith` functionality. This is a callable class and can be used as follows: `instanceOfListKnownDirectory200Response.copyWith(...)`. Additionally contains functions for specific fields e.g. `instanceOfListKnownDirectory200Response.copyWith.fieldName(...)`
class _$ListKnownDirectory200ResponseCWProxyImpl
    implements _$ListKnownDirectory200ResponseCWProxy {
  const _$ListKnownDirectory200ResponseCWProxyImpl(this._value);

  final ListKnownDirectory200Response _value;

  @override
  ListKnownDirectory200Response items(
    List<KnownConnectorDirectoryEntry> items,
  ) => this(items: items);

  @override
  ListKnownDirectory200Response nextCursor(String? nextCursor) =>
      this(nextCursor: nextCursor);

  @override
  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `ListKnownDirectory200Response(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// ListKnownDirectory200Response(...).copyWith(id: 12, name: "My name")
  /// ````
  ListKnownDirectory200Response call({
    Object? items = const $CopyWithPlaceholder(),
    Object? nextCursor = const $CopyWithPlaceholder(),
  }) {
    return ListKnownDirectory200Response(
      items: items == const $CopyWithPlaceholder()
          ? _value.items
          // ignore: cast_nullable_to_non_nullable
          : items as List<KnownConnectorDirectoryEntry>,
      nextCursor: nextCursor == const $CopyWithPlaceholder()
          ? _value.nextCursor
          // ignore: cast_nullable_to_non_nullable
          : nextCursor as String?,
    );
  }
}

extension $ListKnownDirectory200ResponseCopyWith
    on ListKnownDirectory200Response {
  /// Returns a callable class that can be used as follows: `instanceOfListKnownDirectory200Response.copyWith(...)` or like so:`instanceOfListKnownDirectory200Response.copyWith.fieldName(...)`.
  // ignore: library_private_types_in_public_api
  _$ListKnownDirectory200ResponseCWProxy get copyWith =>
      _$ListKnownDirectory200ResponseCWProxyImpl(this);
}

// **************************************************************************
// JsonSerializableGenerator
// **************************************************************************

ListKnownDirectory200Response _$ListKnownDirectory200ResponseFromJson(
  Map<String, dynamic> json,
) => $checkedCreate(
  'ListKnownDirectory200Response',
  json,
  ($checkedConvert) {
    $checkKeys(json, requiredKeys: const ['items']);
    final val = ListKnownDirectory200Response(
      items: $checkedConvert(
        'items',
        (v) => (v as List<dynamic>)
            .map(
              (e) => KnownConnectorDirectoryEntry.fromJson(
                e as Map<String, dynamic>,
              ),
            )
            .toList(),
      ),
      nextCursor: $checkedConvert('next_cursor', (v) => v as String?),
    );
    return val;
  },
  fieldKeyMap: const {'nextCursor': 'next_cursor'},
);

Map<String, dynamic> _$ListKnownDirectory200ResponseToJson(
  ListKnownDirectory200Response instance,
) => <String, dynamic>{
  'items': instance.items.map((e) => e.toJson()).toList(),
  'next_cursor': ?instance.nextCursor,
};
