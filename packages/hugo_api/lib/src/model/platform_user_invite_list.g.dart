// GENERATED CODE - DO NOT MODIFY BY HAND

part of 'platform_user_invite_list.dart';

// **************************************************************************
// CopyWithGenerator
// **************************************************************************

abstract class _$PlatformUserInviteListCWProxy {
  PlatformUserInviteList items(List<PlatformUserInvite> items);

  PlatformUserInviteList total(int total);

  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `PlatformUserInviteList(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// PlatformUserInviteList(...).copyWith(id: 12, name: "My name")
  /// ````
  PlatformUserInviteList call({List<PlatformUserInvite> items, int total});
}

/// Proxy class for `copyWith` functionality. This is a callable class and can be used as follows: `instanceOfPlatformUserInviteList.copyWith(...)`. Additionally contains functions for specific fields e.g. `instanceOfPlatformUserInviteList.copyWith.fieldName(...)`
class _$PlatformUserInviteListCWProxyImpl
    implements _$PlatformUserInviteListCWProxy {
  const _$PlatformUserInviteListCWProxyImpl(this._value);

  final PlatformUserInviteList _value;

  @override
  PlatformUserInviteList items(List<PlatformUserInvite> items) =>
      this(items: items);

  @override
  PlatformUserInviteList total(int total) => this(total: total);

  @override
  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `PlatformUserInviteList(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// PlatformUserInviteList(...).copyWith(id: 12, name: "My name")
  /// ````
  PlatformUserInviteList call({
    Object? items = const $CopyWithPlaceholder(),
    Object? total = const $CopyWithPlaceholder(),
  }) {
    return PlatformUserInviteList(
      items: items == const $CopyWithPlaceholder()
          ? _value.items
          // ignore: cast_nullable_to_non_nullable
          : items as List<PlatformUserInvite>,
      total: total == const $CopyWithPlaceholder()
          ? _value.total
          // ignore: cast_nullable_to_non_nullable
          : total as int,
    );
  }
}

extension $PlatformUserInviteListCopyWith on PlatformUserInviteList {
  /// Returns a callable class that can be used as follows: `instanceOfPlatformUserInviteList.copyWith(...)` or like so:`instanceOfPlatformUserInviteList.copyWith.fieldName(...)`.
  // ignore: library_private_types_in_public_api
  _$PlatformUserInviteListCWProxy get copyWith =>
      _$PlatformUserInviteListCWProxyImpl(this);
}

// **************************************************************************
// JsonSerializableGenerator
// **************************************************************************

PlatformUserInviteList _$PlatformUserInviteListFromJson(
  Map<String, dynamic> json,
) => $checkedCreate('PlatformUserInviteList', json, ($checkedConvert) {
  $checkKeys(json, requiredKeys: const ['items', 'total']);
  final val = PlatformUserInviteList(
    items: $checkedConvert(
      'items',
      (v) => (v as List<dynamic>)
          .map((e) => PlatformUserInvite.fromJson(e as Map<String, dynamic>))
          .toList(),
    ),
    total: $checkedConvert('total', (v) => (v as num).toInt()),
  );
  return val;
});

Map<String, dynamic> _$PlatformUserInviteListToJson(
  PlatformUserInviteList instance,
) => <String, dynamic>{
  'items': instance.items.map((e) => e.toJson()).toList(),
  'total': instance.total,
};
