// GENERATED CODE - DO NOT MODIFY BY HAND

part of 'list_platform_bifrost_providers200_response.dart';

// **************************************************************************
// CopyWithGenerator
// **************************************************************************

abstract class _$ListPlatformBifrostProviders200ResponseCWProxy {
  ListPlatformBifrostProviders200Response items(
    List<PlatformBifrostProvider>? items,
  );

  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `ListPlatformBifrostProviders200Response(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// ListPlatformBifrostProviders200Response(...).copyWith(id: 12, name: "My name")
  /// ````
  ListPlatformBifrostProviders200Response call({
    List<PlatformBifrostProvider>? items,
  });
}

/// Proxy class for `copyWith` functionality. This is a callable class and can be used as follows: `instanceOfListPlatformBifrostProviders200Response.copyWith(...)`. Additionally contains functions for specific fields e.g. `instanceOfListPlatformBifrostProviders200Response.copyWith.fieldName(...)`
class _$ListPlatformBifrostProviders200ResponseCWProxyImpl
    implements _$ListPlatformBifrostProviders200ResponseCWProxy {
  const _$ListPlatformBifrostProviders200ResponseCWProxyImpl(this._value);

  final ListPlatformBifrostProviders200Response _value;

  @override
  ListPlatformBifrostProviders200Response items(
    List<PlatformBifrostProvider>? items,
  ) => this(items: items);

  @override
  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `ListPlatformBifrostProviders200Response(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// ListPlatformBifrostProviders200Response(...).copyWith(id: 12, name: "My name")
  /// ````
  ListPlatformBifrostProviders200Response call({
    Object? items = const $CopyWithPlaceholder(),
  }) {
    return ListPlatformBifrostProviders200Response(
      items: items == const $CopyWithPlaceholder()
          ? _value.items
          // ignore: cast_nullable_to_non_nullable
          : items as List<PlatformBifrostProvider>?,
    );
  }
}

extension $ListPlatformBifrostProviders200ResponseCopyWith
    on ListPlatformBifrostProviders200Response {
  /// Returns a callable class that can be used as follows: `instanceOfListPlatformBifrostProviders200Response.copyWith(...)` or like so:`instanceOfListPlatformBifrostProviders200Response.copyWith.fieldName(...)`.
  // ignore: library_private_types_in_public_api
  _$ListPlatformBifrostProviders200ResponseCWProxy get copyWith =>
      _$ListPlatformBifrostProviders200ResponseCWProxyImpl(this);
}

// **************************************************************************
// JsonSerializableGenerator
// **************************************************************************

ListPlatformBifrostProviders200Response
_$ListPlatformBifrostProviders200ResponseFromJson(Map<String, dynamic> json) =>
    $checkedCreate('ListPlatformBifrostProviders200Response', json, (
      $checkedConvert,
    ) {
      final val = ListPlatformBifrostProviders200Response(
        items: $checkedConvert(
          'items',
          (v) => (v as List<dynamic>?)
              ?.map(
                (e) =>
                    PlatformBifrostProvider.fromJson(e as Map<String, dynamic>),
              )
              .toList(),
        ),
      );
      return val;
    });

Map<String, dynamic> _$ListPlatformBifrostProviders200ResponseToJson(
  ListPlatformBifrostProviders200Response instance,
) => <String, dynamic>{
  'items': ?instance.items?.map((e) => e.toJson()).toList(),
};
