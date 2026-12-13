// GENERATED CODE - DO NOT MODIFY BY HAND

part of 'public_auth_provider_list.dart';

// **************************************************************************
// CopyWithGenerator
// **************************************************************************

abstract class _$PublicAuthProviderListCWProxy {
  PublicAuthProviderList items(List<PublicAuthProvider> items);

  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `PublicAuthProviderList(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// PublicAuthProviderList(...).copyWith(id: 12, name: "My name")
  /// ````
  PublicAuthProviderList call({List<PublicAuthProvider> items});
}

/// Proxy class for `copyWith` functionality. This is a callable class and can be used as follows: `instanceOfPublicAuthProviderList.copyWith(...)`. Additionally contains functions for specific fields e.g. `instanceOfPublicAuthProviderList.copyWith.fieldName(...)`
class _$PublicAuthProviderListCWProxyImpl
    implements _$PublicAuthProviderListCWProxy {
  const _$PublicAuthProviderListCWProxyImpl(this._value);

  final PublicAuthProviderList _value;

  @override
  PublicAuthProviderList items(List<PublicAuthProvider> items) =>
      this(items: items);

  @override
  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `PublicAuthProviderList(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// PublicAuthProviderList(...).copyWith(id: 12, name: "My name")
  /// ````
  PublicAuthProviderList call({Object? items = const $CopyWithPlaceholder()}) {
    return PublicAuthProviderList(
      items: items == const $CopyWithPlaceholder()
          ? _value.items
          // ignore: cast_nullable_to_non_nullable
          : items as List<PublicAuthProvider>,
    );
  }
}

extension $PublicAuthProviderListCopyWith on PublicAuthProviderList {
  /// Returns a callable class that can be used as follows: `instanceOfPublicAuthProviderList.copyWith(...)` or like so:`instanceOfPublicAuthProviderList.copyWith.fieldName(...)`.
  // ignore: library_private_types_in_public_api
  _$PublicAuthProviderListCWProxy get copyWith =>
      _$PublicAuthProviderListCWProxyImpl(this);
}

// **************************************************************************
// JsonSerializableGenerator
// **************************************************************************

PublicAuthProviderList _$PublicAuthProviderListFromJson(
  Map<String, dynamic> json,
) => $checkedCreate('PublicAuthProviderList', json, ($checkedConvert) {
  $checkKeys(json, requiredKeys: const ['items']);
  final val = PublicAuthProviderList(
    items: $checkedConvert(
      'items',
      (v) => (v as List<dynamic>)
          .map((e) => PublicAuthProvider.fromJson(e as Map<String, dynamic>))
          .toList(),
    ),
  );
  return val;
});

Map<String, dynamic> _$PublicAuthProviderListToJson(
  PublicAuthProviderList instance,
) => <String, dynamic>{'items': instance.items.map((e) => e.toJson()).toList()};
