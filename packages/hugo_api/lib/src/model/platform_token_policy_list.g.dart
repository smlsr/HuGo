// GENERATED CODE - DO NOT MODIFY BY HAND

part of 'platform_token_policy_list.dart';

// **************************************************************************
// CopyWithGenerator
// **************************************************************************

abstract class _$PlatformTokenPolicyListCWProxy {
  PlatformTokenPolicyList items(List<PlatformTokenPolicy> items);

  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `PlatformTokenPolicyList(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// PlatformTokenPolicyList(...).copyWith(id: 12, name: "My name")
  /// ````
  PlatformTokenPolicyList call({List<PlatformTokenPolicy> items});
}

/// Proxy class for `copyWith` functionality. This is a callable class and can be used as follows: `instanceOfPlatformTokenPolicyList.copyWith(...)`. Additionally contains functions for specific fields e.g. `instanceOfPlatformTokenPolicyList.copyWith.fieldName(...)`
class _$PlatformTokenPolicyListCWProxyImpl
    implements _$PlatformTokenPolicyListCWProxy {
  const _$PlatformTokenPolicyListCWProxyImpl(this._value);

  final PlatformTokenPolicyList _value;

  @override
  PlatformTokenPolicyList items(List<PlatformTokenPolicy> items) =>
      this(items: items);

  @override
  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `PlatformTokenPolicyList(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// PlatformTokenPolicyList(...).copyWith(id: 12, name: "My name")
  /// ````
  PlatformTokenPolicyList call({Object? items = const $CopyWithPlaceholder()}) {
    return PlatformTokenPolicyList(
      items: items == const $CopyWithPlaceholder()
          ? _value.items
          // ignore: cast_nullable_to_non_nullable
          : items as List<PlatformTokenPolicy>,
    );
  }
}

extension $PlatformTokenPolicyListCopyWith on PlatformTokenPolicyList {
  /// Returns a callable class that can be used as follows: `instanceOfPlatformTokenPolicyList.copyWith(...)` or like so:`instanceOfPlatformTokenPolicyList.copyWith.fieldName(...)`.
  // ignore: library_private_types_in_public_api
  _$PlatformTokenPolicyListCWProxy get copyWith =>
      _$PlatformTokenPolicyListCWProxyImpl(this);
}

// **************************************************************************
// JsonSerializableGenerator
// **************************************************************************

PlatformTokenPolicyList _$PlatformTokenPolicyListFromJson(
  Map<String, dynamic> json,
) => $checkedCreate('PlatformTokenPolicyList', json, ($checkedConvert) {
  $checkKeys(json, requiredKeys: const ['items']);
  final val = PlatformTokenPolicyList(
    items: $checkedConvert(
      'items',
      (v) => (v as List<dynamic>)
          .map((e) => PlatformTokenPolicy.fromJson(e as Map<String, dynamic>))
          .toList(),
    ),
  );
  return val;
});

Map<String, dynamic> _$PlatformTokenPolicyListToJson(
  PlatformTokenPolicyList instance,
) => <String, dynamic>{'items': instance.items.map((e) => e.toJson()).toList()};
