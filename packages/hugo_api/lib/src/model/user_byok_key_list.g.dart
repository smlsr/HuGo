// GENERATED CODE - DO NOT MODIFY BY HAND

part of 'user_byok_key_list.dart';

// **************************************************************************
// CopyWithGenerator
// **************************************************************************

abstract class _$UserByokKeyListCWProxy {
  UserByokKeyList items(List<UserByokKey> items);

  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `UserByokKeyList(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// UserByokKeyList(...).copyWith(id: 12, name: "My name")
  /// ````
  UserByokKeyList call({List<UserByokKey> items});
}

/// Proxy class for `copyWith` functionality. This is a callable class and can be used as follows: `instanceOfUserByokKeyList.copyWith(...)`. Additionally contains functions for specific fields e.g. `instanceOfUserByokKeyList.copyWith.fieldName(...)`
class _$UserByokKeyListCWProxyImpl implements _$UserByokKeyListCWProxy {
  const _$UserByokKeyListCWProxyImpl(this._value);

  final UserByokKeyList _value;

  @override
  UserByokKeyList items(List<UserByokKey> items) => this(items: items);

  @override
  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `UserByokKeyList(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// UserByokKeyList(...).copyWith(id: 12, name: "My name")
  /// ````
  UserByokKeyList call({Object? items = const $CopyWithPlaceholder()}) {
    return UserByokKeyList(
      items: items == const $CopyWithPlaceholder()
          ? _value.items
          // ignore: cast_nullable_to_non_nullable
          : items as List<UserByokKey>,
    );
  }
}

extension $UserByokKeyListCopyWith on UserByokKeyList {
  /// Returns a callable class that can be used as follows: `instanceOfUserByokKeyList.copyWith(...)` or like so:`instanceOfUserByokKeyList.copyWith.fieldName(...)`.
  // ignore: library_private_types_in_public_api
  _$UserByokKeyListCWProxy get copyWith => _$UserByokKeyListCWProxyImpl(this);
}

// **************************************************************************
// JsonSerializableGenerator
// **************************************************************************

UserByokKeyList _$UserByokKeyListFromJson(Map<String, dynamic> json) =>
    $checkedCreate('UserByokKeyList', json, ($checkedConvert) {
      $checkKeys(json, requiredKeys: const ['items']);
      final val = UserByokKeyList(
        items: $checkedConvert(
          'items',
          (v) => (v as List<dynamic>)
              .map((e) => UserByokKey.fromJson(e as Map<String, dynamic>))
              .toList(),
        ),
      );
      return val;
    });

Map<String, dynamic> _$UserByokKeyListToJson(UserByokKeyList instance) =>
    <String, dynamic>{'items': instance.items.map((e) => e.toJson()).toList()};
