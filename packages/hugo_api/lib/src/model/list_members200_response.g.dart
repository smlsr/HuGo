// GENERATED CODE - DO NOT MODIFY BY HAND

part of 'list_members200_response.dart';

// **************************************************************************
// CopyWithGenerator
// **************************************************************************

abstract class _$ListMembers200ResponseCWProxy {
  ListMembers200Response items(List<Account> items);

  ListMembers200Response nextCursor(String? nextCursor);

  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `ListMembers200Response(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// ListMembers200Response(...).copyWith(id: 12, name: "My name")
  /// ````
  ListMembers200Response call({List<Account> items, String? nextCursor});
}

/// Proxy class for `copyWith` functionality. This is a callable class and can be used as follows: `instanceOfListMembers200Response.copyWith(...)`. Additionally contains functions for specific fields e.g. `instanceOfListMembers200Response.copyWith.fieldName(...)`
class _$ListMembers200ResponseCWProxyImpl
    implements _$ListMembers200ResponseCWProxy {
  const _$ListMembers200ResponseCWProxyImpl(this._value);

  final ListMembers200Response _value;

  @override
  ListMembers200Response items(List<Account> items) => this(items: items);

  @override
  ListMembers200Response nextCursor(String? nextCursor) =>
      this(nextCursor: nextCursor);

  @override
  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `ListMembers200Response(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// ListMembers200Response(...).copyWith(id: 12, name: "My name")
  /// ````
  ListMembers200Response call({
    Object? items = const $CopyWithPlaceholder(),
    Object? nextCursor = const $CopyWithPlaceholder(),
  }) {
    return ListMembers200Response(
      items: items == const $CopyWithPlaceholder()
          ? _value.items
          // ignore: cast_nullable_to_non_nullable
          : items as List<Account>,
      nextCursor: nextCursor == const $CopyWithPlaceholder()
          ? _value.nextCursor
          // ignore: cast_nullable_to_non_nullable
          : nextCursor as String?,
    );
  }
}

extension $ListMembers200ResponseCopyWith on ListMembers200Response {
  /// Returns a callable class that can be used as follows: `instanceOfListMembers200Response.copyWith(...)` or like so:`instanceOfListMembers200Response.copyWith.fieldName(...)`.
  // ignore: library_private_types_in_public_api
  _$ListMembers200ResponseCWProxy get copyWith =>
      _$ListMembers200ResponseCWProxyImpl(this);
}

// **************************************************************************
// JsonSerializableGenerator
// **************************************************************************

ListMembers200Response _$ListMembers200ResponseFromJson(
  Map<String, dynamic> json,
) => $checkedCreate('ListMembers200Response', json, ($checkedConvert) {
  $checkKeys(json, requiredKeys: const ['items']);
  final val = ListMembers200Response(
    items: $checkedConvert(
      'items',
      (v) => (v as List<dynamic>)
          .map((e) => Account.fromJson(e as Map<String, dynamic>))
          .toList(),
    ),
    nextCursor: $checkedConvert('next_cursor', (v) => v as String?),
  );
  return val;
}, fieldKeyMap: const {'nextCursor': 'next_cursor'});

Map<String, dynamic> _$ListMembers200ResponseToJson(
  ListMembers200Response instance,
) => <String, dynamic>{
  'items': instance.items.map((e) => e.toJson()).toList(),
  'next_cursor': ?instance.nextCursor,
};
