// GENERATED CODE - DO NOT MODIFY BY HAND

part of 'list_audit_events200_response.dart';

// **************************************************************************
// CopyWithGenerator
// **************************************************************************

abstract class _$ListAuditEvents200ResponseCWProxy {
  ListAuditEvents200Response items(List<AuditEvent> items);

  ListAuditEvents200Response nextCursor(String? nextCursor);

  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `ListAuditEvents200Response(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// ListAuditEvents200Response(...).copyWith(id: 12, name: "My name")
  /// ````
  ListAuditEvents200Response call({List<AuditEvent> items, String? nextCursor});
}

/// Proxy class for `copyWith` functionality. This is a callable class and can be used as follows: `instanceOfListAuditEvents200Response.copyWith(...)`. Additionally contains functions for specific fields e.g. `instanceOfListAuditEvents200Response.copyWith.fieldName(...)`
class _$ListAuditEvents200ResponseCWProxyImpl
    implements _$ListAuditEvents200ResponseCWProxy {
  const _$ListAuditEvents200ResponseCWProxyImpl(this._value);

  final ListAuditEvents200Response _value;

  @override
  ListAuditEvents200Response items(List<AuditEvent> items) =>
      this(items: items);

  @override
  ListAuditEvents200Response nextCursor(String? nextCursor) =>
      this(nextCursor: nextCursor);

  @override
  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `ListAuditEvents200Response(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// ListAuditEvents200Response(...).copyWith(id: 12, name: "My name")
  /// ````
  ListAuditEvents200Response call({
    Object? items = const $CopyWithPlaceholder(),
    Object? nextCursor = const $CopyWithPlaceholder(),
  }) {
    return ListAuditEvents200Response(
      items: items == const $CopyWithPlaceholder()
          ? _value.items
          // ignore: cast_nullable_to_non_nullable
          : items as List<AuditEvent>,
      nextCursor: nextCursor == const $CopyWithPlaceholder()
          ? _value.nextCursor
          // ignore: cast_nullable_to_non_nullable
          : nextCursor as String?,
    );
  }
}

extension $ListAuditEvents200ResponseCopyWith on ListAuditEvents200Response {
  /// Returns a callable class that can be used as follows: `instanceOfListAuditEvents200Response.copyWith(...)` or like so:`instanceOfListAuditEvents200Response.copyWith.fieldName(...)`.
  // ignore: library_private_types_in_public_api
  _$ListAuditEvents200ResponseCWProxy get copyWith =>
      _$ListAuditEvents200ResponseCWProxyImpl(this);
}

// **************************************************************************
// JsonSerializableGenerator
// **************************************************************************

ListAuditEvents200Response _$ListAuditEvents200ResponseFromJson(
  Map<String, dynamic> json,
) => $checkedCreate(
  'ListAuditEvents200Response',
  json,
  ($checkedConvert) {
    $checkKeys(json, requiredKeys: const ['items']);
    final val = ListAuditEvents200Response(
      items: $checkedConvert(
        'items',
        (v) => (v as List<dynamic>)
            .map((e) => AuditEvent.fromJson(e as Map<String, dynamic>))
            .toList(),
      ),
      nextCursor: $checkedConvert('next_cursor', (v) => v as String?),
    );
    return val;
  },
  fieldKeyMap: const {'nextCursor': 'next_cursor'},
);

Map<String, dynamic> _$ListAuditEvents200ResponseToJson(
  ListAuditEvents200Response instance,
) => <String, dynamic>{
  'items': instance.items.map((e) => e.toJson()).toList(),
  'next_cursor': ?instance.nextCursor,
};
