// GENERATED CODE - DO NOT MODIFY BY HAND

part of 'list_domain_policies200_response.dart';

// **************************************************************************
// CopyWithGenerator
// **************************************************************************

abstract class _$ListDomainPolicies200ResponseCWProxy {
  ListDomainPolicies200Response items(List<IntegrationDomainPolicy> items);

  ListDomainPolicies200Response nextCursor(String? nextCursor);

  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `ListDomainPolicies200Response(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// ListDomainPolicies200Response(...).copyWith(id: 12, name: "My name")
  /// ````
  ListDomainPolicies200Response call({
    List<IntegrationDomainPolicy> items,
    String? nextCursor,
  });
}

/// Proxy class for `copyWith` functionality. This is a callable class and can be used as follows: `instanceOfListDomainPolicies200Response.copyWith(...)`. Additionally contains functions for specific fields e.g. `instanceOfListDomainPolicies200Response.copyWith.fieldName(...)`
class _$ListDomainPolicies200ResponseCWProxyImpl
    implements _$ListDomainPolicies200ResponseCWProxy {
  const _$ListDomainPolicies200ResponseCWProxyImpl(this._value);

  final ListDomainPolicies200Response _value;

  @override
  ListDomainPolicies200Response items(List<IntegrationDomainPolicy> items) =>
      this(items: items);

  @override
  ListDomainPolicies200Response nextCursor(String? nextCursor) =>
      this(nextCursor: nextCursor);

  @override
  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `ListDomainPolicies200Response(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// ListDomainPolicies200Response(...).copyWith(id: 12, name: "My name")
  /// ````
  ListDomainPolicies200Response call({
    Object? items = const $CopyWithPlaceholder(),
    Object? nextCursor = const $CopyWithPlaceholder(),
  }) {
    return ListDomainPolicies200Response(
      items: items == const $CopyWithPlaceholder()
          ? _value.items
          // ignore: cast_nullable_to_non_nullable
          : items as List<IntegrationDomainPolicy>,
      nextCursor: nextCursor == const $CopyWithPlaceholder()
          ? _value.nextCursor
          // ignore: cast_nullable_to_non_nullable
          : nextCursor as String?,
    );
  }
}

extension $ListDomainPolicies200ResponseCopyWith
    on ListDomainPolicies200Response {
  /// Returns a callable class that can be used as follows: `instanceOfListDomainPolicies200Response.copyWith(...)` or like so:`instanceOfListDomainPolicies200Response.copyWith.fieldName(...)`.
  // ignore: library_private_types_in_public_api
  _$ListDomainPolicies200ResponseCWProxy get copyWith =>
      _$ListDomainPolicies200ResponseCWProxyImpl(this);
}

// **************************************************************************
// JsonSerializableGenerator
// **************************************************************************

ListDomainPolicies200Response _$ListDomainPolicies200ResponseFromJson(
  Map<String, dynamic> json,
) => $checkedCreate(
  'ListDomainPolicies200Response',
  json,
  ($checkedConvert) {
    $checkKeys(json, requiredKeys: const ['items']);
    final val = ListDomainPolicies200Response(
      items: $checkedConvert(
        'items',
        (v) => (v as List<dynamic>)
            .map(
              (e) =>
                  IntegrationDomainPolicy.fromJson(e as Map<String, dynamic>),
            )
            .toList(),
      ),
      nextCursor: $checkedConvert('next_cursor', (v) => v as String?),
    );
    return val;
  },
  fieldKeyMap: const {'nextCursor': 'next_cursor'},
);

Map<String, dynamic> _$ListDomainPolicies200ResponseToJson(
  ListDomainPolicies200Response instance,
) => <String, dynamic>{
  'items': instance.items.map((e) => e.toJson()).toList(),
  'next_cursor': ?instance.nextCursor,
};
