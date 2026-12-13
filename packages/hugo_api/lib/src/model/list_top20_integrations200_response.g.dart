// GENERATED CODE - DO NOT MODIFY BY HAND

part of 'list_top20_integrations200_response.dart';

// **************************************************************************
// CopyWithGenerator
// **************************************************************************

abstract class _$ListTop20Integrations200ResponseCWProxy {
  ListTop20Integrations200Response items(List<IntegrationTemplate> items);

  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `ListTop20Integrations200Response(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// ListTop20Integrations200Response(...).copyWith(id: 12, name: "My name")
  /// ````
  ListTop20Integrations200Response call({List<IntegrationTemplate> items});
}

/// Proxy class for `copyWith` functionality. This is a callable class and can be used as follows: `instanceOfListTop20Integrations200Response.copyWith(...)`. Additionally contains functions for specific fields e.g. `instanceOfListTop20Integrations200Response.copyWith.fieldName(...)`
class _$ListTop20Integrations200ResponseCWProxyImpl
    implements _$ListTop20Integrations200ResponseCWProxy {
  const _$ListTop20Integrations200ResponseCWProxyImpl(this._value);

  final ListTop20Integrations200Response _value;

  @override
  ListTop20Integrations200Response items(List<IntegrationTemplate> items) =>
      this(items: items);

  @override
  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `ListTop20Integrations200Response(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// ListTop20Integrations200Response(...).copyWith(id: 12, name: "My name")
  /// ````
  ListTop20Integrations200Response call({
    Object? items = const $CopyWithPlaceholder(),
  }) {
    return ListTop20Integrations200Response(
      items: items == const $CopyWithPlaceholder()
          ? _value.items
          // ignore: cast_nullable_to_non_nullable
          : items as List<IntegrationTemplate>,
    );
  }
}

extension $ListTop20Integrations200ResponseCopyWith
    on ListTop20Integrations200Response {
  /// Returns a callable class that can be used as follows: `instanceOfListTop20Integrations200Response.copyWith(...)` or like so:`instanceOfListTop20Integrations200Response.copyWith.fieldName(...)`.
  // ignore: library_private_types_in_public_api
  _$ListTop20Integrations200ResponseCWProxy get copyWith =>
      _$ListTop20Integrations200ResponseCWProxyImpl(this);
}

// **************************************************************************
// JsonSerializableGenerator
// **************************************************************************

ListTop20Integrations200Response _$ListTop20Integrations200ResponseFromJson(
  Map<String, dynamic> json,
) => $checkedCreate('ListTop20Integrations200Response', json, (
  $checkedConvert,
) {
  $checkKeys(json, requiredKeys: const ['items']);
  final val = ListTop20Integrations200Response(
    items: $checkedConvert(
      'items',
      (v) => (v as List<dynamic>)
          .map((e) => IntegrationTemplate.fromJson(e as Map<String, dynamic>))
          .toList(),
    ),
  );
  return val;
});

Map<String, dynamic> _$ListTop20Integrations200ResponseToJson(
  ListTop20Integrations200Response instance,
) => <String, dynamic>{'items': instance.items.map((e) => e.toJson()).toList()};
