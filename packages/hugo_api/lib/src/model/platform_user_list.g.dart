// GENERATED CODE - DO NOT MODIFY BY HAND

part of 'platform_user_list.dart';

// **************************************************************************
// CopyWithGenerator
// **************************************************************************

abstract class _$PlatformUserListCWProxy {
  PlatformUserList items(List<PlatformUser> items);

  PlatformUserList total(int total);

  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `PlatformUserList(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// PlatformUserList(...).copyWith(id: 12, name: "My name")
  /// ````
  PlatformUserList call({List<PlatformUser> items, int total});
}

/// Proxy class for `copyWith` functionality. This is a callable class and can be used as follows: `instanceOfPlatformUserList.copyWith(...)`. Additionally contains functions for specific fields e.g. `instanceOfPlatformUserList.copyWith.fieldName(...)`
class _$PlatformUserListCWProxyImpl implements _$PlatformUserListCWProxy {
  const _$PlatformUserListCWProxyImpl(this._value);

  final PlatformUserList _value;

  @override
  PlatformUserList items(List<PlatformUser> items) => this(items: items);

  @override
  PlatformUserList total(int total) => this(total: total);

  @override
  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `PlatformUserList(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// PlatformUserList(...).copyWith(id: 12, name: "My name")
  /// ````
  PlatformUserList call({
    Object? items = const $CopyWithPlaceholder(),
    Object? total = const $CopyWithPlaceholder(),
  }) {
    return PlatformUserList(
      items: items == const $CopyWithPlaceholder()
          ? _value.items
          // ignore: cast_nullable_to_non_nullable
          : items as List<PlatformUser>,
      total: total == const $CopyWithPlaceholder()
          ? _value.total
          // ignore: cast_nullable_to_non_nullable
          : total as int,
    );
  }
}

extension $PlatformUserListCopyWith on PlatformUserList {
  /// Returns a callable class that can be used as follows: `instanceOfPlatformUserList.copyWith(...)` or like so:`instanceOfPlatformUserList.copyWith.fieldName(...)`.
  // ignore: library_private_types_in_public_api
  _$PlatformUserListCWProxy get copyWith => _$PlatformUserListCWProxyImpl(this);
}

// **************************************************************************
// JsonSerializableGenerator
// **************************************************************************

PlatformUserList _$PlatformUserListFromJson(Map<String, dynamic> json) =>
    $checkedCreate('PlatformUserList', json, ($checkedConvert) {
      $checkKeys(json, requiredKeys: const ['items', 'total']);
      final val = PlatformUserList(
        items: $checkedConvert(
          'items',
          (v) => (v as List<dynamic>)
              .map((e) => PlatformUser.fromJson(e as Map<String, dynamic>))
              .toList(),
        ),
        total: $checkedConvert('total', (v) => (v as num).toInt()),
      );
      return val;
    });

Map<String, dynamic> _$PlatformUserListToJson(PlatformUserList instance) =>
    <String, dynamic>{
      'items': instance.items.map((e) => e.toJson()).toList(),
      'total': instance.total,
    };
