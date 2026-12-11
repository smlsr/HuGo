// GENERATED CODE - DO NOT MODIFY BY HAND

part of 'list_oidc_providers200_response.dart';

// **************************************************************************
// CopyWithGenerator
// **************************************************************************

abstract class _$ListOidcProviders200ResponseCWProxy {
  ListOidcProviders200Response items(List<OidcProvider> items);

  ListOidcProviders200Response nextCursor(String? nextCursor);

  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `ListOidcProviders200Response(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// ListOidcProviders200Response(...).copyWith(id: 12, name: "My name")
  /// ````
  ListOidcProviders200Response call({
    List<OidcProvider> items,
    String? nextCursor,
  });
}

/// Proxy class for `copyWith` functionality. This is a callable class and can be used as follows: `instanceOfListOidcProviders200Response.copyWith(...)`. Additionally contains functions for specific fields e.g. `instanceOfListOidcProviders200Response.copyWith.fieldName(...)`
class _$ListOidcProviders200ResponseCWProxyImpl
    implements _$ListOidcProviders200ResponseCWProxy {
  const _$ListOidcProviders200ResponseCWProxyImpl(this._value);

  final ListOidcProviders200Response _value;

  @override
  ListOidcProviders200Response items(List<OidcProvider> items) =>
      this(items: items);

  @override
  ListOidcProviders200Response nextCursor(String? nextCursor) =>
      this(nextCursor: nextCursor);

  @override
  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `ListOidcProviders200Response(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// ListOidcProviders200Response(...).copyWith(id: 12, name: "My name")
  /// ````
  ListOidcProviders200Response call({
    Object? items = const $CopyWithPlaceholder(),
    Object? nextCursor = const $CopyWithPlaceholder(),
  }) {
    return ListOidcProviders200Response(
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

extension $ListOidcProviders200ResponseCopyWith
    on ListOidcProviders200Response {
  /// Returns a callable class that can be used as follows: `instanceOfListOidcProviders200Response.copyWith(...)` or like so:`instanceOfListOidcProviders200Response.copyWith.fieldName(...)`.
  // ignore: library_private_types_in_public_api
  _$ListOidcProviders200ResponseCWProxy get copyWith =>
      _$ListOidcProviders200ResponseCWProxyImpl(this);
}

// **************************************************************************
// JsonSerializableGenerator
// **************************************************************************

ListOidcProviders200Response _$ListOidcProviders200ResponseFromJson(
  Map<String, dynamic> json,
) => $checkedCreate(
  'ListOidcProviders200Response',
  json,
  ($checkedConvert) {
    $checkKeys(json, requiredKeys: const ['items']);
    final val = ListOidcProviders200Response(
      items: $checkedConvert(
        'items',
        (v) => (v as List<dynamic>)
            .map((e) => OidcProvider.fromJson(e as Map<String, dynamic>))
            .toList(),
      ),
      nextCursor: $checkedConvert('next_cursor', (v) => v as String?),
    );
    return val;
  },
  fieldKeyMap: const {'nextCursor': 'next_cursor'},
);

Map<String, dynamic> _$ListOidcProviders200ResponseToJson(
  ListOidcProviders200Response instance,
) => <String, dynamic>{
  'items': instance.items.map((e) => e.toJson()).toList(),
  'next_cursor': ?instance.nextCursor,
};
