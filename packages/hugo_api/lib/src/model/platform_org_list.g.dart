// GENERATED CODE - DO NOT MODIFY BY HAND

part of 'platform_org_list.dart';

// **************************************************************************
// CopyWithGenerator
// **************************************************************************

abstract class _$PlatformOrgListCWProxy {
  PlatformOrgList items(List<PlatformOrg> items);

  PlatformOrgList total(int total);

  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `PlatformOrgList(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// PlatformOrgList(...).copyWith(id: 12, name: "My name")
  /// ````
  PlatformOrgList call({List<PlatformOrg> items, int total});
}

/// Proxy class for `copyWith` functionality. This is a callable class and can be used as follows: `instanceOfPlatformOrgList.copyWith(...)`. Additionally contains functions for specific fields e.g. `instanceOfPlatformOrgList.copyWith.fieldName(...)`
class _$PlatformOrgListCWProxyImpl implements _$PlatformOrgListCWProxy {
  const _$PlatformOrgListCWProxyImpl(this._value);

  final PlatformOrgList _value;

  @override
  PlatformOrgList items(List<PlatformOrg> items) => this(items: items);

  @override
  PlatformOrgList total(int total) => this(total: total);

  @override
  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `PlatformOrgList(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// PlatformOrgList(...).copyWith(id: 12, name: "My name")
  /// ````
  PlatformOrgList call({
    Object? items = const $CopyWithPlaceholder(),
    Object? total = const $CopyWithPlaceholder(),
  }) {
    return PlatformOrgList(
      items: items == const $CopyWithPlaceholder()
          ? _value.items
          // ignore: cast_nullable_to_non_nullable
          : items as List<PlatformOrg>,
      total: total == const $CopyWithPlaceholder()
          ? _value.total
          // ignore: cast_nullable_to_non_nullable
          : total as int,
    );
  }
}

extension $PlatformOrgListCopyWith on PlatformOrgList {
  /// Returns a callable class that can be used as follows: `instanceOfPlatformOrgList.copyWith(...)` or like so:`instanceOfPlatformOrgList.copyWith.fieldName(...)`.
  // ignore: library_private_types_in_public_api
  _$PlatformOrgListCWProxy get copyWith => _$PlatformOrgListCWProxyImpl(this);
}

// **************************************************************************
// JsonSerializableGenerator
// **************************************************************************

PlatformOrgList _$PlatformOrgListFromJson(Map<String, dynamic> json) =>
    $checkedCreate('PlatformOrgList', json, ($checkedConvert) {
      $checkKeys(json, requiredKeys: const ['items', 'total']);
      final val = PlatformOrgList(
        items: $checkedConvert(
          'items',
          (v) => (v as List<dynamic>)
              .map((e) => PlatformOrg.fromJson(e as Map<String, dynamic>))
              .toList(),
        ),
        total: $checkedConvert('total', (v) => (v as num).toInt()),
      );
      return val;
    });

Map<String, dynamic> _$PlatformOrgListToJson(PlatformOrgList instance) =>
    <String, dynamic>{
      'items': instance.items.map((e) => e.toJson()).toList(),
      'total': instance.total,
    };
