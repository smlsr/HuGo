// GENERATED CODE - DO NOT MODIFY BY HAND

part of 'list_routines200_response.dart';

// **************************************************************************
// CopyWithGenerator
// **************************************************************************

abstract class _$ListRoutines200ResponseCWProxy {
  ListRoutines200Response items(List<Routine> items);

  ListRoutines200Response nextCursor(String? nextCursor);

  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `ListRoutines200Response(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// ListRoutines200Response(...).copyWith(id: 12, name: "My name")
  /// ````
  ListRoutines200Response call({List<Routine> items, String? nextCursor});
}

/// Proxy class for `copyWith` functionality. This is a callable class and can be used as follows: `instanceOfListRoutines200Response.copyWith(...)`. Additionally contains functions for specific fields e.g. `instanceOfListRoutines200Response.copyWith.fieldName(...)`
class _$ListRoutines200ResponseCWProxyImpl
    implements _$ListRoutines200ResponseCWProxy {
  const _$ListRoutines200ResponseCWProxyImpl(this._value);

  final ListRoutines200Response _value;

  @override
  ListRoutines200Response items(List<Routine> items) => this(items: items);

  @override
  ListRoutines200Response nextCursor(String? nextCursor) =>
      this(nextCursor: nextCursor);

  @override
  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `ListRoutines200Response(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// ListRoutines200Response(...).copyWith(id: 12, name: "My name")
  /// ````
  ListRoutines200Response call({
    Object? items = const $CopyWithPlaceholder(),
    Object? nextCursor = const $CopyWithPlaceholder(),
  }) {
    return ListRoutines200Response(
      items: items == const $CopyWithPlaceholder()
          ? _value.items
          // ignore: cast_nullable_to_non_nullable
          : items as List<Routine>,
      nextCursor: nextCursor == const $CopyWithPlaceholder()
          ? _value.nextCursor
          // ignore: cast_nullable_to_non_nullable
          : nextCursor as String?,
    );
  }
}

extension $ListRoutines200ResponseCopyWith on ListRoutines200Response {
  /// Returns a callable class that can be used as follows: `instanceOfListRoutines200Response.copyWith(...)` or like so:`instanceOfListRoutines200Response.copyWith.fieldName(...)`.
  // ignore: library_private_types_in_public_api
  _$ListRoutines200ResponseCWProxy get copyWith =>
      _$ListRoutines200ResponseCWProxyImpl(this);
}

// **************************************************************************
// JsonSerializableGenerator
// **************************************************************************

ListRoutines200Response _$ListRoutines200ResponseFromJson(
  Map<String, dynamic> json,
) => $checkedCreate('ListRoutines200Response', json, ($checkedConvert) {
  $checkKeys(json, requiredKeys: const ['items']);
  final val = ListRoutines200Response(
    items: $checkedConvert(
      'items',
      (v) => (v as List<dynamic>)
          .map((e) => Routine.fromJson(e as Map<String, dynamic>))
          .toList(),
    ),
    nextCursor: $checkedConvert('next_cursor', (v) => v as String?),
  );
  return val;
}, fieldKeyMap: const {'nextCursor': 'next_cursor'});

Map<String, dynamic> _$ListRoutines200ResponseToJson(
  ListRoutines200Response instance,
) => <String, dynamic>{
  'items': instance.items.map((e) => e.toJson()).toList(),
  'next_cursor': ?instance.nextCursor,
};
