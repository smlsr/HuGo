// GENERATED CODE - DO NOT MODIFY BY HAND

part of 'platform_audit_event_export.dart';

// **************************************************************************
// CopyWithGenerator
// **************************************************************************

abstract class _$PlatformAuditEventExportCWProxy {
  PlatformAuditEventExport items(List<PlatformAuditEvent> items);

  PlatformAuditEventExport count(int count);

  PlatformAuditEventExport exportedAt(DateTime exportedAt);

  PlatformAuditEventExport chainValid(bool chainValid);

  PlatformAuditEventExport nextCursor(String? nextCursor);

  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `PlatformAuditEventExport(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// PlatformAuditEventExport(...).copyWith(id: 12, name: "My name")
  /// ````
  PlatformAuditEventExport call({
    List<PlatformAuditEvent> items,
    int count,
    DateTime exportedAt,
    bool chainValid,
    String? nextCursor,
  });
}

/// Proxy class for `copyWith` functionality. This is a callable class and can be used as follows: `instanceOfPlatformAuditEventExport.copyWith(...)`. Additionally contains functions for specific fields e.g. `instanceOfPlatformAuditEventExport.copyWith.fieldName(...)`
class _$PlatformAuditEventExportCWProxyImpl
    implements _$PlatformAuditEventExportCWProxy {
  const _$PlatformAuditEventExportCWProxyImpl(this._value);

  final PlatformAuditEventExport _value;

  @override
  PlatformAuditEventExport items(List<PlatformAuditEvent> items) =>
      this(items: items);

  @override
  PlatformAuditEventExport count(int count) => this(count: count);

  @override
  PlatformAuditEventExport exportedAt(DateTime exportedAt) =>
      this(exportedAt: exportedAt);

  @override
  PlatformAuditEventExport chainValid(bool chainValid) =>
      this(chainValid: chainValid);

  @override
  PlatformAuditEventExport nextCursor(String? nextCursor) =>
      this(nextCursor: nextCursor);

  @override
  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `PlatformAuditEventExport(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// PlatformAuditEventExport(...).copyWith(id: 12, name: "My name")
  /// ````
  PlatformAuditEventExport call({
    Object? items = const $CopyWithPlaceholder(),
    Object? count = const $CopyWithPlaceholder(),
    Object? exportedAt = const $CopyWithPlaceholder(),
    Object? chainValid = const $CopyWithPlaceholder(),
    Object? nextCursor = const $CopyWithPlaceholder(),
  }) {
    return PlatformAuditEventExport(
      items: items == const $CopyWithPlaceholder()
          ? _value.items
          // ignore: cast_nullable_to_non_nullable
          : items as List<PlatformAuditEvent>,
      count: count == const $CopyWithPlaceholder()
          ? _value.count
          // ignore: cast_nullable_to_non_nullable
          : count as int,
      exportedAt: exportedAt == const $CopyWithPlaceholder()
          ? _value.exportedAt
          // ignore: cast_nullable_to_non_nullable
          : exportedAt as DateTime,
      chainValid: chainValid == const $CopyWithPlaceholder()
          ? _value.chainValid
          // ignore: cast_nullable_to_non_nullable
          : chainValid as bool,
      nextCursor: nextCursor == const $CopyWithPlaceholder()
          ? _value.nextCursor
          // ignore: cast_nullable_to_non_nullable
          : nextCursor as String?,
    );
  }
}

extension $PlatformAuditEventExportCopyWith on PlatformAuditEventExport {
  /// Returns a callable class that can be used as follows: `instanceOfPlatformAuditEventExport.copyWith(...)` or like so:`instanceOfPlatformAuditEventExport.copyWith.fieldName(...)`.
  // ignore: library_private_types_in_public_api
  _$PlatformAuditEventExportCWProxy get copyWith =>
      _$PlatformAuditEventExportCWProxyImpl(this);
}

// **************************************************************************
// JsonSerializableGenerator
// **************************************************************************

PlatformAuditEventExport _$PlatformAuditEventExportFromJson(
  Map<String, dynamic> json,
) => $checkedCreate(
  'PlatformAuditEventExport',
  json,
  ($checkedConvert) {
    $checkKeys(
      json,
      requiredKeys: const ['items', 'count', 'exported_at', 'chain_valid'],
    );
    final val = PlatformAuditEventExport(
      items: $checkedConvert(
        'items',
        (v) => (v as List<dynamic>)
            .map((e) => PlatformAuditEvent.fromJson(e as Map<String, dynamic>))
            .toList(),
      ),
      count: $checkedConvert('count', (v) => (v as num).toInt()),
      exportedAt: $checkedConvert(
        'exported_at',
        (v) => DateTime.parse(v as String),
      ),
      chainValid: $checkedConvert('chain_valid', (v) => v as bool),
      nextCursor: $checkedConvert('next_cursor', (v) => v as String?),
    );
    return val;
  },
  fieldKeyMap: const {
    'exportedAt': 'exported_at',
    'chainValid': 'chain_valid',
    'nextCursor': 'next_cursor',
  },
);

Map<String, dynamic> _$PlatformAuditEventExportToJson(
  PlatformAuditEventExport instance,
) => <String, dynamic>{
  'items': instance.items.map((e) => e.toJson()).toList(),
  'count': instance.count,
  'exported_at': instance.exportedAt.toIso8601String(),
  'chain_valid': instance.chainValid,
  'next_cursor': ?instance.nextCursor,
};
