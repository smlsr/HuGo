// GENERATED CODE - DO NOT MODIFY BY HAND

part of 'platform_audit_event_list.dart';

// **************************************************************************
// CopyWithGenerator
// **************************************************************************

abstract class _$PlatformAuditEventListCWProxy {
  PlatformAuditEventList items(List<PlatformAuditEvent> items);

  PlatformAuditEventList nextCursor(String? nextCursor);

  PlatformAuditEventList chainValid(bool? chainValid);

  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `PlatformAuditEventList(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// PlatformAuditEventList(...).copyWith(id: 12, name: "My name")
  /// ````
  PlatformAuditEventList call({
    List<PlatformAuditEvent> items,
    String? nextCursor,
    bool? chainValid,
  });
}

/// Proxy class for `copyWith` functionality. This is a callable class and can be used as follows: `instanceOfPlatformAuditEventList.copyWith(...)`. Additionally contains functions for specific fields e.g. `instanceOfPlatformAuditEventList.copyWith.fieldName(...)`
class _$PlatformAuditEventListCWProxyImpl
    implements _$PlatformAuditEventListCWProxy {
  const _$PlatformAuditEventListCWProxyImpl(this._value);

  final PlatformAuditEventList _value;

  @override
  PlatformAuditEventList items(List<PlatformAuditEvent> items) =>
      this(items: items);

  @override
  PlatformAuditEventList nextCursor(String? nextCursor) =>
      this(nextCursor: nextCursor);

  @override
  PlatformAuditEventList chainValid(bool? chainValid) =>
      this(chainValid: chainValid);

  @override
  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `PlatformAuditEventList(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// PlatformAuditEventList(...).copyWith(id: 12, name: "My name")
  /// ````
  PlatformAuditEventList call({
    Object? items = const $CopyWithPlaceholder(),
    Object? nextCursor = const $CopyWithPlaceholder(),
    Object? chainValid = const $CopyWithPlaceholder(),
  }) {
    return PlatformAuditEventList(
      items: items == const $CopyWithPlaceholder()
          ? _value.items
          // ignore: cast_nullable_to_non_nullable
          : items as List<PlatformAuditEvent>,
      nextCursor: nextCursor == const $CopyWithPlaceholder()
          ? _value.nextCursor
          // ignore: cast_nullable_to_non_nullable
          : nextCursor as String?,
      chainValid: chainValid == const $CopyWithPlaceholder()
          ? _value.chainValid
          // ignore: cast_nullable_to_non_nullable
          : chainValid as bool?,
    );
  }
}

extension $PlatformAuditEventListCopyWith on PlatformAuditEventList {
  /// Returns a callable class that can be used as follows: `instanceOfPlatformAuditEventList.copyWith(...)` or like so:`instanceOfPlatformAuditEventList.copyWith.fieldName(...)`.
  // ignore: library_private_types_in_public_api
  _$PlatformAuditEventListCWProxy get copyWith =>
      _$PlatformAuditEventListCWProxyImpl(this);
}

// **************************************************************************
// JsonSerializableGenerator
// **************************************************************************

PlatformAuditEventList _$PlatformAuditEventListFromJson(
  Map<String, dynamic> json,
) => $checkedCreate(
  'PlatformAuditEventList',
  json,
  ($checkedConvert) {
    $checkKeys(json, requiredKeys: const ['items']);
    final val = PlatformAuditEventList(
      items: $checkedConvert(
        'items',
        (v) => (v as List<dynamic>)
            .map((e) => PlatformAuditEvent.fromJson(e as Map<String, dynamic>))
            .toList(),
      ),
      nextCursor: $checkedConvert('next_cursor', (v) => v as String?),
      chainValid: $checkedConvert('chain_valid', (v) => v as bool?),
    );
    return val;
  },
  fieldKeyMap: const {'nextCursor': 'next_cursor', 'chainValid': 'chain_valid'},
);

Map<String, dynamic> _$PlatformAuditEventListToJson(
  PlatformAuditEventList instance,
) => <String, dynamic>{
  'items': instance.items.map((e) => e.toJson()).toList(),
  'next_cursor': ?instance.nextCursor,
  'chain_valid': ?instance.chainValid,
};
