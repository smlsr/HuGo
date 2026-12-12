// GENERATED CODE - DO NOT MODIFY BY HAND

part of 'list_price_list200_response.dart';

// **************************************************************************
// CopyWithGenerator
// **************************************************************************

abstract class _$ListPriceList200ResponseCWProxy {
  ListPriceList200Response items(List<PriceListEntry> items);

  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `ListPriceList200Response(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// ListPriceList200Response(...).copyWith(id: 12, name: "My name")
  /// ````
  ListPriceList200Response call({List<PriceListEntry> items});
}

/// Proxy class for `copyWith` functionality. This is a callable class and can be used as follows: `instanceOfListPriceList200Response.copyWith(...)`. Additionally contains functions for specific fields e.g. `instanceOfListPriceList200Response.copyWith.fieldName(...)`
class _$ListPriceList200ResponseCWProxyImpl
    implements _$ListPriceList200ResponseCWProxy {
  const _$ListPriceList200ResponseCWProxyImpl(this._value);

  final ListPriceList200Response _value;

  @override
  ListPriceList200Response items(List<PriceListEntry> items) =>
      this(items: items);

  @override
  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `ListPriceList200Response(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// ListPriceList200Response(...).copyWith(id: 12, name: "My name")
  /// ````
  ListPriceList200Response call({
    Object? items = const $CopyWithPlaceholder(),
  }) {
    return ListPriceList200Response(
      items: items == const $CopyWithPlaceholder()
          ? _value.items
          // ignore: cast_nullable_to_non_nullable
          : items as List<PriceListEntry>,
    );
  }
}

extension $ListPriceList200ResponseCopyWith on ListPriceList200Response {
  /// Returns a callable class that can be used as follows: `instanceOfListPriceList200Response.copyWith(...)` or like so:`instanceOfListPriceList200Response.copyWith.fieldName(...)`.
  // ignore: library_private_types_in_public_api
  _$ListPriceList200ResponseCWProxy get copyWith =>
      _$ListPriceList200ResponseCWProxyImpl(this);
}

// **************************************************************************
// JsonSerializableGenerator
// **************************************************************************

ListPriceList200Response _$ListPriceList200ResponseFromJson(
  Map<String, dynamic> json,
) => $checkedCreate('ListPriceList200Response', json, ($checkedConvert) {
  $checkKeys(json, requiredKeys: const ['items']);
  final val = ListPriceList200Response(
    items: $checkedConvert(
      'items',
      (v) => (v as List<dynamic>)
          .map((e) => PriceListEntry.fromJson(e as Map<String, dynamic>))
          .toList(),
    ),
  );
  return val;
});

Map<String, dynamic> _$ListPriceList200ResponseToJson(
  ListPriceList200Response instance,
) => <String, dynamic>{'items': instance.items.map((e) => e.toJson()).toList()};
