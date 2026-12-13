// GENERATED CODE - DO NOT MODIFY BY HAND

part of 'platform_bifrost_provider_list_response.dart';

// **************************************************************************
// CopyWithGenerator
// **************************************************************************

abstract class _$PlatformBifrostProviderListResponseCWProxy {
  PlatformBifrostProviderListResponse items(
    List<PlatformBifrostProvider>? items,
  );

  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `PlatformBifrostProviderListResponse(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// PlatformBifrostProviderListResponse(...).copyWith(id: 12, name: "My name")
  /// ````
  PlatformBifrostProviderListResponse call({
    List<PlatformBifrostProvider>? items,
  });
}

/// Proxy class for `copyWith` functionality. This is a callable class and can be used as follows: `instanceOfPlatformBifrostProviderListResponse.copyWith(...)`. Additionally contains functions for specific fields e.g. `instanceOfPlatformBifrostProviderListResponse.copyWith.fieldName(...)`
class _$PlatformBifrostProviderListResponseCWProxyImpl
    implements _$PlatformBifrostProviderListResponseCWProxy {
  const _$PlatformBifrostProviderListResponseCWProxyImpl(this._value);

  final PlatformBifrostProviderListResponse _value;

  @override
  PlatformBifrostProviderListResponse items(
    List<PlatformBifrostProvider>? items,
  ) => this(items: items);

  @override
  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `PlatformBifrostProviderListResponse(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// PlatformBifrostProviderListResponse(...).copyWith(id: 12, name: "My name")
  /// ````
  PlatformBifrostProviderListResponse call({
    Object? items = const $CopyWithPlaceholder(),
  }) {
    return PlatformBifrostProviderListResponse(
      items: items == const $CopyWithPlaceholder()
          ? _value.items
          // ignore: cast_nullable_to_non_nullable
          : items as List<PlatformBifrostProvider>?,
    );
  }
}

extension $PlatformBifrostProviderListResponseCopyWith
    on PlatformBifrostProviderListResponse {
  /// Returns a callable class that can be used as follows: `instanceOfPlatformBifrostProviderListResponse.copyWith(...)` or like so:`instanceOfPlatformBifrostProviderListResponse.copyWith.fieldName(...)`.
  // ignore: library_private_types_in_public_api
  _$PlatformBifrostProviderListResponseCWProxy get copyWith =>
      _$PlatformBifrostProviderListResponseCWProxyImpl(this);
}

// **************************************************************************
// JsonSerializableGenerator
// **************************************************************************

PlatformBifrostProviderListResponse
_$PlatformBifrostProviderListResponseFromJson(Map<String, dynamic> json) =>
    $checkedCreate('PlatformBifrostProviderListResponse', json, (
      $checkedConvert,
    ) {
      final val = PlatformBifrostProviderListResponse(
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

Map<String, dynamic> _$PlatformBifrostProviderListResponseToJson(
  PlatformBifrostProviderListResponse instance,
) => <String, dynamic>{
  'items': ?instance.items?.map((e) => e.toJson()).toList(),
};
