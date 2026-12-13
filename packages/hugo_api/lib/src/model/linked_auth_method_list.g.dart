// GENERATED CODE - DO NOT MODIFY BY HAND

part of 'linked_auth_method_list.dart';

// **************************************************************************
// CopyWithGenerator
// **************************************************************************

abstract class _$LinkedAuthMethodListCWProxy {
  LinkedAuthMethodList items(List<LinkedAuthMethod> items);

  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `LinkedAuthMethodList(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// LinkedAuthMethodList(...).copyWith(id: 12, name: "My name")
  /// ````
  LinkedAuthMethodList call({List<LinkedAuthMethod> items});
}

/// Proxy class for `copyWith` functionality. This is a callable class and can be used as follows: `instanceOfLinkedAuthMethodList.copyWith(...)`. Additionally contains functions for specific fields e.g. `instanceOfLinkedAuthMethodList.copyWith.fieldName(...)`
class _$LinkedAuthMethodListCWProxyImpl
    implements _$LinkedAuthMethodListCWProxy {
  const _$LinkedAuthMethodListCWProxyImpl(this._value);

  final LinkedAuthMethodList _value;

  @override
  LinkedAuthMethodList items(List<LinkedAuthMethod> items) =>
      this(items: items);

  @override
  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `LinkedAuthMethodList(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// LinkedAuthMethodList(...).copyWith(id: 12, name: "My name")
  /// ````
  LinkedAuthMethodList call({Object? items = const $CopyWithPlaceholder()}) {
    return LinkedAuthMethodList(
      items: items == const $CopyWithPlaceholder()
          ? _value.items
          // ignore: cast_nullable_to_non_nullable
          : items as List<LinkedAuthMethod>,
    );
  }
}

extension $LinkedAuthMethodListCopyWith on LinkedAuthMethodList {
  /// Returns a callable class that can be used as follows: `instanceOfLinkedAuthMethodList.copyWith(...)` or like so:`instanceOfLinkedAuthMethodList.copyWith.fieldName(...)`.
  // ignore: library_private_types_in_public_api
  _$LinkedAuthMethodListCWProxy get copyWith =>
      _$LinkedAuthMethodListCWProxyImpl(this);
}

// **************************************************************************
// JsonSerializableGenerator
// **************************************************************************

LinkedAuthMethodList _$LinkedAuthMethodListFromJson(
  Map<String, dynamic> json,
) => $checkedCreate('LinkedAuthMethodList', json, ($checkedConvert) {
  $checkKeys(json, requiredKeys: const ['items']);
  final val = LinkedAuthMethodList(
    items: $checkedConvert(
      'items',
      (v) => (v as List<dynamic>)
          .map((e) => LinkedAuthMethod.fromJson(e as Map<String, dynamic>))
          .toList(),
    ),
  );
  return val;
});

Map<String, dynamic> _$LinkedAuthMethodListToJson(
  LinkedAuthMethodList instance,
) => <String, dynamic>{'items': instance.items.map((e) => e.toJson()).toList()};
