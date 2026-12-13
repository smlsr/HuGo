// GENERATED CODE - DO NOT MODIFY BY HAND

part of 'storage_object_list.dart';

// **************************************************************************
// CopyWithGenerator
// **************************************************************************

abstract class _$StorageObjectListCWProxy {
  StorageObjectList items(List<StorageObject> items);

  StorageObjectList nextCursor(String? nextCursor);

  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `StorageObjectList(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// StorageObjectList(...).copyWith(id: 12, name: "My name")
  /// ````
  StorageObjectList call({List<StorageObject> items, String? nextCursor});
}

/// Proxy class for `copyWith` functionality. This is a callable class and can be used as follows: `instanceOfStorageObjectList.copyWith(...)`. Additionally contains functions for specific fields e.g. `instanceOfStorageObjectList.copyWith.fieldName(...)`
class _$StorageObjectListCWProxyImpl implements _$StorageObjectListCWProxy {
  const _$StorageObjectListCWProxyImpl(this._value);

  final StorageObjectList _value;

  @override
  StorageObjectList items(List<StorageObject> items) => this(items: items);

  @override
  StorageObjectList nextCursor(String? nextCursor) =>
      this(nextCursor: nextCursor);

  @override
  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `StorageObjectList(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// StorageObjectList(...).copyWith(id: 12, name: "My name")
  /// ````
  StorageObjectList call({
    Object? items = const $CopyWithPlaceholder(),
    Object? nextCursor = const $CopyWithPlaceholder(),
  }) {
    return StorageObjectList(
      items: items == const $CopyWithPlaceholder()
          ? _value.items
          // ignore: cast_nullable_to_non_nullable
          : items as List<StorageObject>,
      nextCursor: nextCursor == const $CopyWithPlaceholder()
          ? _value.nextCursor
          // ignore: cast_nullable_to_non_nullable
          : nextCursor as String?,
    );
  }
}

extension $StorageObjectListCopyWith on StorageObjectList {
  /// Returns a callable class that can be used as follows: `instanceOfStorageObjectList.copyWith(...)` or like so:`instanceOfStorageObjectList.copyWith.fieldName(...)`.
  // ignore: library_private_types_in_public_api
  _$StorageObjectListCWProxy get copyWith =>
      _$StorageObjectListCWProxyImpl(this);
}

// **************************************************************************
// JsonSerializableGenerator
// **************************************************************************

StorageObjectList _$StorageObjectListFromJson(Map<String, dynamic> json) =>
    $checkedCreate('StorageObjectList', json, ($checkedConvert) {
      $checkKeys(json, requiredKeys: const ['items']);
      final val = StorageObjectList(
        items: $checkedConvert(
          'items',
          (v) => (v as List<dynamic>)
              .map((e) => StorageObject.fromJson(e as Map<String, dynamic>))
              .toList(),
        ),
        nextCursor: $checkedConvert('next_cursor', (v) => v as String?),
      );
      return val;
    }, fieldKeyMap: const {'nextCursor': 'next_cursor'});

Map<String, dynamic> _$StorageObjectListToJson(StorageObjectList instance) =>
    <String, dynamic>{
      'items': instance.items.map((e) => e.toJson()).toList(),
      'next_cursor': ?instance.nextCursor,
    };
