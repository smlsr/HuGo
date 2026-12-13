// GENERATED CODE - DO NOT MODIFY BY HAND

part of 'kv_entry_list.dart';

// **************************************************************************
// CopyWithGenerator
// **************************************************************************

abstract class _$KVEntryListCWProxy {
  KVEntryList items(List<KVEntry> items);

  KVEntryList nextCursor(String? nextCursor);

  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `KVEntryList(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// KVEntryList(...).copyWith(id: 12, name: "My name")
  /// ````
  KVEntryList call({List<KVEntry> items, String? nextCursor});
}

/// Proxy class for `copyWith` functionality. This is a callable class and can be used as follows: `instanceOfKVEntryList.copyWith(...)`. Additionally contains functions for specific fields e.g. `instanceOfKVEntryList.copyWith.fieldName(...)`
class _$KVEntryListCWProxyImpl implements _$KVEntryListCWProxy {
  const _$KVEntryListCWProxyImpl(this._value);

  final KVEntryList _value;

  @override
  KVEntryList items(List<KVEntry> items) => this(items: items);

  @override
  KVEntryList nextCursor(String? nextCursor) => this(nextCursor: nextCursor);

  @override
  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `KVEntryList(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// KVEntryList(...).copyWith(id: 12, name: "My name")
  /// ````
  KVEntryList call({
    Object? items = const $CopyWithPlaceholder(),
    Object? nextCursor = const $CopyWithPlaceholder(),
  }) {
    return KVEntryList(
      items: items == const $CopyWithPlaceholder()
          ? _value.items
          // ignore: cast_nullable_to_non_nullable
          : items as List<KVEntry>,
      nextCursor: nextCursor == const $CopyWithPlaceholder()
          ? _value.nextCursor
          // ignore: cast_nullable_to_non_nullable
          : nextCursor as String?,
    );
  }
}

extension $KVEntryListCopyWith on KVEntryList {
  /// Returns a callable class that can be used as follows: `instanceOfKVEntryList.copyWith(...)` or like so:`instanceOfKVEntryList.copyWith.fieldName(...)`.
  // ignore: library_private_types_in_public_api
  _$KVEntryListCWProxy get copyWith => _$KVEntryListCWProxyImpl(this);
}

// **************************************************************************
// JsonSerializableGenerator
// **************************************************************************

KVEntryList _$KVEntryListFromJson(Map<String, dynamic> json) =>
    $checkedCreate('KVEntryList', json, ($checkedConvert) {
      $checkKeys(json, requiredKeys: const ['items']);
      final val = KVEntryList(
        items: $checkedConvert(
          'items',
          (v) => (v as List<dynamic>)
              .map((e) => KVEntry.fromJson(e as Map<String, dynamic>))
              .toList(),
        ),
        nextCursor: $checkedConvert('next_cursor', (v) => v as String?),
      );
      return val;
    }, fieldKeyMap: const {'nextCursor': 'next_cursor'});

Map<String, dynamic> _$KVEntryListToJson(KVEntryList instance) =>
    <String, dynamic>{
      'items': instance.items.map((e) => e.toJson()).toList(),
      'next_cursor': ?instance.nextCursor,
    };
