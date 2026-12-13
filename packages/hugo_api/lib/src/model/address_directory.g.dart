// GENERATED CODE - DO NOT MODIFY BY HAND

part of 'address_directory.dart';

// **************************************************************************
// CopyWithGenerator
// **************************************************************************

abstract class _$AddressDirectoryCWProxy {
  AddressDirectory items(List<AddressDirectoryEntry> items);

  AddressDirectory nextCursor(String? nextCursor);

  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `AddressDirectory(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// AddressDirectory(...).copyWith(id: 12, name: "My name")
  /// ````
  AddressDirectory call({
    List<AddressDirectoryEntry> items,
    String? nextCursor,
  });
}

/// Proxy class for `copyWith` functionality. This is a callable class and can be used as follows: `instanceOfAddressDirectory.copyWith(...)`. Additionally contains functions for specific fields e.g. `instanceOfAddressDirectory.copyWith.fieldName(...)`
class _$AddressDirectoryCWProxyImpl implements _$AddressDirectoryCWProxy {
  const _$AddressDirectoryCWProxyImpl(this._value);

  final AddressDirectory _value;

  @override
  AddressDirectory items(List<AddressDirectoryEntry> items) =>
      this(items: items);

  @override
  AddressDirectory nextCursor(String? nextCursor) =>
      this(nextCursor: nextCursor);

  @override
  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `AddressDirectory(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// AddressDirectory(...).copyWith(id: 12, name: "My name")
  /// ````
  AddressDirectory call({
    Object? items = const $CopyWithPlaceholder(),
    Object? nextCursor = const $CopyWithPlaceholder(),
  }) {
    return AddressDirectory(
      items: items == const $CopyWithPlaceholder()
          ? _value.items
          // ignore: cast_nullable_to_non_nullable
          : items as List<AddressDirectoryEntry>,
      nextCursor: nextCursor == const $CopyWithPlaceholder()
          ? _value.nextCursor
          // ignore: cast_nullable_to_non_nullable
          : nextCursor as String?,
    );
  }
}

extension $AddressDirectoryCopyWith on AddressDirectory {
  /// Returns a callable class that can be used as follows: `instanceOfAddressDirectory.copyWith(...)` or like so:`instanceOfAddressDirectory.copyWith.fieldName(...)`.
  // ignore: library_private_types_in_public_api
  _$AddressDirectoryCWProxy get copyWith => _$AddressDirectoryCWProxyImpl(this);
}

// **************************************************************************
// JsonSerializableGenerator
// **************************************************************************

AddressDirectory _$AddressDirectoryFromJson(Map<String, dynamic> json) =>
    $checkedCreate('AddressDirectory', json, ($checkedConvert) {
      $checkKeys(json, requiredKeys: const ['items']);
      final val = AddressDirectory(
        items: $checkedConvert(
          'items',
          (v) => (v as List<dynamic>)
              .map(
                (e) =>
                    AddressDirectoryEntry.fromJson(e as Map<String, dynamic>),
              )
              .toList(),
        ),
        nextCursor: $checkedConvert('next_cursor', (v) => v as String?),
      );
      return val;
    }, fieldKeyMap: const {'nextCursor': 'next_cursor'});

Map<String, dynamic> _$AddressDirectoryToJson(AddressDirectory instance) =>
    <String, dynamic>{
      'items': instance.items.map((e) => e.toJson()).toList(),
      'next_cursor': ?instance.nextCursor,
    };
