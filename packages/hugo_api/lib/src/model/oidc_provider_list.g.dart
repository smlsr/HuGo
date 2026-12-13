// GENERATED CODE - DO NOT MODIFY BY HAND

part of 'oidc_provider_list.dart';

// **************************************************************************
// CopyWithGenerator
// **************************************************************************

abstract class _$OidcProviderListCWProxy {
  OidcProviderList items(List<OidcProvider> items);

  OidcProviderList nextCursor(String? nextCursor);

  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `OidcProviderList(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// OidcProviderList(...).copyWith(id: 12, name: "My name")
  /// ````
  OidcProviderList call({List<OidcProvider> items, String? nextCursor});
}

/// Proxy class for `copyWith` functionality. This is a callable class and can be used as follows: `instanceOfOidcProviderList.copyWith(...)`. Additionally contains functions for specific fields e.g. `instanceOfOidcProviderList.copyWith.fieldName(...)`
class _$OidcProviderListCWProxyImpl implements _$OidcProviderListCWProxy {
  const _$OidcProviderListCWProxyImpl(this._value);

  final OidcProviderList _value;

  @override
  OidcProviderList items(List<OidcProvider> items) => this(items: items);

  @override
  OidcProviderList nextCursor(String? nextCursor) =>
      this(nextCursor: nextCursor);

  @override
  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `OidcProviderList(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// OidcProviderList(...).copyWith(id: 12, name: "My name")
  /// ````
  OidcProviderList call({
    Object? items = const $CopyWithPlaceholder(),
    Object? nextCursor = const $CopyWithPlaceholder(),
  }) {
    return OidcProviderList(
      items: items == const $CopyWithPlaceholder()
          ? _value.items
          // ignore: cast_nullable_to_non_nullable
          : items as List<OidcProvider>,
      nextCursor: nextCursor == const $CopyWithPlaceholder()
          ? _value.nextCursor
          // ignore: cast_nullable_to_non_nullable
          : nextCursor as String?,
    );
  }
}

extension $OidcProviderListCopyWith on OidcProviderList {
  /// Returns a callable class that can be used as follows: `instanceOfOidcProviderList.copyWith(...)` or like so:`instanceOfOidcProviderList.copyWith.fieldName(...)`.
  // ignore: library_private_types_in_public_api
  _$OidcProviderListCWProxy get copyWith => _$OidcProviderListCWProxyImpl(this);
}

// **************************************************************************
// JsonSerializableGenerator
// **************************************************************************

OidcProviderList _$OidcProviderListFromJson(Map<String, dynamic> json) =>
    $checkedCreate('OidcProviderList', json, ($checkedConvert) {
      $checkKeys(json, requiredKeys: const ['items']);
      final val = OidcProviderList(
        items: $checkedConvert(
          'items',
          (v) => (v as List<dynamic>)
              .map((e) => OidcProvider.fromJson(e as Map<String, dynamic>))
              .toList(),
        ),
        nextCursor: $checkedConvert('next_cursor', (v) => v as String?),
      );
      return val;
    }, fieldKeyMap: const {'nextCursor': 'next_cursor'});

Map<String, dynamic> _$OidcProviderListToJson(OidcProviderList instance) =>
    <String, dynamic>{
      'items': instance.items.map((e) => e.toJson()).toList(),
      'next_cursor': ?instance.nextCursor,
    };
