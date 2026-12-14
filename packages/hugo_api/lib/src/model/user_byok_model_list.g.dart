// GENERATED CODE - DO NOT MODIFY BY HAND

part of 'user_byok_model_list.dart';

// **************************************************************************
// CopyWithGenerator
// **************************************************************************

abstract class _$UserByokModelListCWProxy {
  UserByokModelList items(List<UserByokModel> items);

  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `UserByokModelList(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// UserByokModelList(...).copyWith(id: 12, name: "My name")
  /// ````
  UserByokModelList call({List<UserByokModel> items});
}

/// Proxy class for `copyWith` functionality. This is a callable class and can be used as follows: `instanceOfUserByokModelList.copyWith(...)`. Additionally contains functions for specific fields e.g. `instanceOfUserByokModelList.copyWith.fieldName(...)`
class _$UserByokModelListCWProxyImpl implements _$UserByokModelListCWProxy {
  const _$UserByokModelListCWProxyImpl(this._value);

  final UserByokModelList _value;

  @override
  UserByokModelList items(List<UserByokModel> items) => this(items: items);

  @override
  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `UserByokModelList(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// UserByokModelList(...).copyWith(id: 12, name: "My name")
  /// ````
  UserByokModelList call({Object? items = const $CopyWithPlaceholder()}) {
    return UserByokModelList(
      items: items == const $CopyWithPlaceholder()
          ? _value.items
          // ignore: cast_nullable_to_non_nullable
          : items as List<UserByokModel>,
    );
  }
}

extension $UserByokModelListCopyWith on UserByokModelList {
  /// Returns a callable class that can be used as follows: `instanceOfUserByokModelList.copyWith(...)` or like so:`instanceOfUserByokModelList.copyWith.fieldName(...)`.
  // ignore: library_private_types_in_public_api
  _$UserByokModelListCWProxy get copyWith =>
      _$UserByokModelListCWProxyImpl(this);
}

// **************************************************************************
// JsonSerializableGenerator
// **************************************************************************

UserByokModelList _$UserByokModelListFromJson(Map<String, dynamic> json) =>
    $checkedCreate('UserByokModelList', json, ($checkedConvert) {
      $checkKeys(json, requiredKeys: const ['items']);
      final val = UserByokModelList(
        items: $checkedConvert(
          'items',
          (v) => (v as List<dynamic>)
              .map((e) => UserByokModel.fromJson(e as Map<String, dynamic>))
              .toList(),
        ),
      );
      return val;
    });

Map<String, dynamic> _$UserByokModelListToJson(UserByokModelList instance) =>
    <String, dynamic>{'items': instance.items.map((e) => e.toJson()).toList()};
