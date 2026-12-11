// GENERATED CODE - DO NOT MODIFY BY HAND

part of 'list_plans200_response.dart';

// **************************************************************************
// CopyWithGenerator
// **************************************************************************

abstract class _$ListPlans200ResponseCWProxy {
  ListPlans200Response items(List<Plan> items);

  ListPlans200Response nextCursor(String? nextCursor);

  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `ListPlans200Response(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// ListPlans200Response(...).copyWith(id: 12, name: "My name")
  /// ````
  ListPlans200Response call({List<Plan> items, String? nextCursor});
}

/// Proxy class for `copyWith` functionality. This is a callable class and can be used as follows: `instanceOfListPlans200Response.copyWith(...)`. Additionally contains functions for specific fields e.g. `instanceOfListPlans200Response.copyWith.fieldName(...)`
class _$ListPlans200ResponseCWProxyImpl
    implements _$ListPlans200ResponseCWProxy {
  const _$ListPlans200ResponseCWProxyImpl(this._value);

  final ListPlans200Response _value;

  @override
  ListPlans200Response items(List<Plan> items) => this(items: items);

  @override
  ListPlans200Response nextCursor(String? nextCursor) =>
      this(nextCursor: nextCursor);

  @override
  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `ListPlans200Response(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// ListPlans200Response(...).copyWith(id: 12, name: "My name")
  /// ````
  ListPlans200Response call({
    Object? items = const $CopyWithPlaceholder(),
    Object? nextCursor = const $CopyWithPlaceholder(),
  }) {
    return ListPlans200Response(
      items: items == const $CopyWithPlaceholder()
          ? _value.items
          // ignore: cast_nullable_to_non_nullable
          : items as List<Plan>,
      nextCursor: nextCursor == const $CopyWithPlaceholder()
          ? _value.nextCursor
          // ignore: cast_nullable_to_non_nullable
          : nextCursor as String?,
    );
  }
}

extension $ListPlans200ResponseCopyWith on ListPlans200Response {
  /// Returns a callable class that can be used as follows: `instanceOfListPlans200Response.copyWith(...)` or like so:`instanceOfListPlans200Response.copyWith.fieldName(...)`.
  // ignore: library_private_types_in_public_api
  _$ListPlans200ResponseCWProxy get copyWith =>
      _$ListPlans200ResponseCWProxyImpl(this);
}

// **************************************************************************
// JsonSerializableGenerator
// **************************************************************************

ListPlans200Response _$ListPlans200ResponseFromJson(
  Map<String, dynamic> json,
) => $checkedCreate('ListPlans200Response', json, ($checkedConvert) {
  $checkKeys(json, requiredKeys: const ['items']);
  final val = ListPlans200Response(
    items: $checkedConvert(
      'items',
      (v) => (v as List<dynamic>)
          .map((e) => Plan.fromJson(e as Map<String, dynamic>))
          .toList(),
    ),
    nextCursor: $checkedConvert('next_cursor', (v) => v as String?),
  );
  return val;
}, fieldKeyMap: const {'nextCursor': 'next_cursor'});

Map<String, dynamic> _$ListPlans200ResponseToJson(
  ListPlans200Response instance,
) => <String, dynamic>{
  'items': instance.items.map((e) => e.toJson()).toList(),
  'next_cursor': ?instance.nextCursor,
};
