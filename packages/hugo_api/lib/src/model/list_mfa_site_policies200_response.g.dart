// GENERATED CODE - DO NOT MODIFY BY HAND

part of 'list_mfa_site_policies200_response.dart';

// **************************************************************************
// CopyWithGenerator
// **************************************************************************

abstract class _$ListMFASitePolicies200ResponseCWProxy {
  ListMFASitePolicies200Response items(List<MFASitePolicy> items);

  ListMFASitePolicies200Response nextCursor(String? nextCursor);

  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `ListMFASitePolicies200Response(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// ListMFASitePolicies200Response(...).copyWith(id: 12, name: "My name")
  /// ````
  ListMFASitePolicies200Response call({
    List<MFASitePolicy> items,
    String? nextCursor,
  });
}

/// Proxy class for `copyWith` functionality. This is a callable class and can be used as follows: `instanceOfListMFASitePolicies200Response.copyWith(...)`. Additionally contains functions for specific fields e.g. `instanceOfListMFASitePolicies200Response.copyWith.fieldName(...)`
class _$ListMFASitePolicies200ResponseCWProxyImpl
    implements _$ListMFASitePolicies200ResponseCWProxy {
  const _$ListMFASitePolicies200ResponseCWProxyImpl(this._value);

  final ListMFASitePolicies200Response _value;

  @override
  ListMFASitePolicies200Response items(List<MFASitePolicy> items) =>
      this(items: items);

  @override
  ListMFASitePolicies200Response nextCursor(String? nextCursor) =>
      this(nextCursor: nextCursor);

  @override
  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `ListMFASitePolicies200Response(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// ListMFASitePolicies200Response(...).copyWith(id: 12, name: "My name")
  /// ````
  ListMFASitePolicies200Response call({
    Object? items = const $CopyWithPlaceholder(),
    Object? nextCursor = const $CopyWithPlaceholder(),
  }) {
    return ListMFASitePolicies200Response(
      items: items == const $CopyWithPlaceholder()
          ? _value.items
          // ignore: cast_nullable_to_non_nullable
          : items as List<MFASitePolicy>,
      nextCursor: nextCursor == const $CopyWithPlaceholder()
          ? _value.nextCursor
          // ignore: cast_nullable_to_non_nullable
          : nextCursor as String?,
    );
  }
}

extension $ListMFASitePolicies200ResponseCopyWith
    on ListMFASitePolicies200Response {
  /// Returns a callable class that can be used as follows: `instanceOfListMFASitePolicies200Response.copyWith(...)` or like so:`instanceOfListMFASitePolicies200Response.copyWith.fieldName(...)`.
  // ignore: library_private_types_in_public_api
  _$ListMFASitePolicies200ResponseCWProxy get copyWith =>
      _$ListMFASitePolicies200ResponseCWProxyImpl(this);
}

// **************************************************************************
// JsonSerializableGenerator
// **************************************************************************

ListMFASitePolicies200Response _$ListMFASitePolicies200ResponseFromJson(
  Map<String, dynamic> json,
) => $checkedCreate(
  'ListMFASitePolicies200Response',
  json,
  ($checkedConvert) {
    $checkKeys(json, requiredKeys: const ['items']);
    final val = ListMFASitePolicies200Response(
      items: $checkedConvert(
        'items',
        (v) => (v as List<dynamic>)
            .map((e) => MFASitePolicy.fromJson(e as Map<String, dynamic>))
            .toList(),
      ),
      nextCursor: $checkedConvert('next_cursor', (v) => v as String?),
    );
    return val;
  },
  fieldKeyMap: const {'nextCursor': 'next_cursor'},
);

Map<String, dynamic> _$ListMFASitePolicies200ResponseToJson(
  ListMFASitePolicies200Response instance,
) => <String, dynamic>{
  'items': instance.items.map((e) => e.toJson()).toList(),
  'next_cursor': ?instance.nextCursor,
};
