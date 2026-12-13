// GENERATED CODE - DO NOT MODIFY BY HAND

part of 'direct_message_entry_list.dart';

// **************************************************************************
// CopyWithGenerator
// **************************************************************************

abstract class _$DirectMessageEntryListCWProxy {
  DirectMessageEntryList items(List<DirectMessageEntry> items);

  DirectMessageEntryList nextCursor(String? nextCursor);

  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `DirectMessageEntryList(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// DirectMessageEntryList(...).copyWith(id: 12, name: "My name")
  /// ````
  DirectMessageEntryList call({
    List<DirectMessageEntry> items,
    String? nextCursor,
  });
}

/// Proxy class for `copyWith` functionality. This is a callable class and can be used as follows: `instanceOfDirectMessageEntryList.copyWith(...)`. Additionally contains functions for specific fields e.g. `instanceOfDirectMessageEntryList.copyWith.fieldName(...)`
class _$DirectMessageEntryListCWProxyImpl
    implements _$DirectMessageEntryListCWProxy {
  const _$DirectMessageEntryListCWProxyImpl(this._value);

  final DirectMessageEntryList _value;

  @override
  DirectMessageEntryList items(List<DirectMessageEntry> items) =>
      this(items: items);

  @override
  DirectMessageEntryList nextCursor(String? nextCursor) =>
      this(nextCursor: nextCursor);

  @override
  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `DirectMessageEntryList(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// DirectMessageEntryList(...).copyWith(id: 12, name: "My name")
  /// ````
  DirectMessageEntryList call({
    Object? items = const $CopyWithPlaceholder(),
    Object? nextCursor = const $CopyWithPlaceholder(),
  }) {
    return DirectMessageEntryList(
      items: items == const $CopyWithPlaceholder()
          ? _value.items
          // ignore: cast_nullable_to_non_nullable
          : items as List<DirectMessageEntry>,
      nextCursor: nextCursor == const $CopyWithPlaceholder()
          ? _value.nextCursor
          // ignore: cast_nullable_to_non_nullable
          : nextCursor as String?,
    );
  }
}

extension $DirectMessageEntryListCopyWith on DirectMessageEntryList {
  /// Returns a callable class that can be used as follows: `instanceOfDirectMessageEntryList.copyWith(...)` or like so:`instanceOfDirectMessageEntryList.copyWith.fieldName(...)`.
  // ignore: library_private_types_in_public_api
  _$DirectMessageEntryListCWProxy get copyWith =>
      _$DirectMessageEntryListCWProxyImpl(this);
}

// **************************************************************************
// JsonSerializableGenerator
// **************************************************************************

DirectMessageEntryList _$DirectMessageEntryListFromJson(
  Map<String, dynamic> json,
) => $checkedCreate('DirectMessageEntryList', json, ($checkedConvert) {
  $checkKeys(json, requiredKeys: const ['items']);
  final val = DirectMessageEntryList(
    items: $checkedConvert(
      'items',
      (v) => (v as List<dynamic>)
          .map((e) => DirectMessageEntry.fromJson(e as Map<String, dynamic>))
          .toList(),
    ),
    nextCursor: $checkedConvert('next_cursor', (v) => v as String?),
  );
  return val;
}, fieldKeyMap: const {'nextCursor': 'next_cursor'});

Map<String, dynamic> _$DirectMessageEntryListToJson(
  DirectMessageEntryList instance,
) => <String, dynamic>{
  'items': instance.items.map((e) => e.toJson()).toList(),
  'next_cursor': ?instance.nextCursor,
};
