// GENERATED CODE - DO NOT MODIFY BY HAND

part of 'audit_event_export.dart';

// **************************************************************************
// CopyWithGenerator
// **************************************************************************

abstract class _$AuditEventExportCWProxy {
  AuditEventExport items(List<AuditEvent> items);

  AuditEventExport count(int count);

  AuditEventExport exportedAt(DateTime exportedAt);

  AuditEventExport chainValid(bool chainValid);

  AuditEventExport nextCursor(String? nextCursor);

  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `AuditEventExport(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// AuditEventExport(...).copyWith(id: 12, name: "My name")
  /// ````
  AuditEventExport call({
    List<AuditEvent> items,
    int count,
    DateTime exportedAt,
    bool chainValid,
    String? nextCursor,
  });
}

/// Proxy class for `copyWith` functionality. This is a callable class and can be used as follows: `instanceOfAuditEventExport.copyWith(...)`. Additionally contains functions for specific fields e.g. `instanceOfAuditEventExport.copyWith.fieldName(...)`
class _$AuditEventExportCWProxyImpl implements _$AuditEventExportCWProxy {
  const _$AuditEventExportCWProxyImpl(this._value);

  final AuditEventExport _value;

  @override
  AuditEventExport items(List<AuditEvent> items) => this(items: items);

  @override
  AuditEventExport count(int count) => this(count: count);

  @override
  AuditEventExport exportedAt(DateTime exportedAt) =>
      this(exportedAt: exportedAt);

  @override
  AuditEventExport chainValid(bool chainValid) => this(chainValid: chainValid);

  @override
  AuditEventExport nextCursor(String? nextCursor) =>
      this(nextCursor: nextCursor);

  @override
  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `AuditEventExport(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// AuditEventExport(...).copyWith(id: 12, name: "My name")
  /// ````
  AuditEventExport call({
    Object? items = const $CopyWithPlaceholder(),
    Object? count = const $CopyWithPlaceholder(),
    Object? exportedAt = const $CopyWithPlaceholder(),
    Object? chainValid = const $CopyWithPlaceholder(),
    Object? nextCursor = const $CopyWithPlaceholder(),
  }) {
    return AuditEventExport(
      items: items == const $CopyWithPlaceholder()
          ? _value.items
          // ignore: cast_nullable_to_non_nullable
          : items as List<AuditEvent>,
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

extension $AuditEventExportCopyWith on AuditEventExport {
  /// Returns a callable class that can be used as follows: `instanceOfAuditEventExport.copyWith(...)` or like so:`instanceOfAuditEventExport.copyWith.fieldName(...)`.
  // ignore: library_private_types_in_public_api
  _$AuditEventExportCWProxy get copyWith => _$AuditEventExportCWProxyImpl(this);
}

// **************************************************************************
// JsonSerializableGenerator
// **************************************************************************

AuditEventExport _$AuditEventExportFromJson(Map<String, dynamic> json) =>
    $checkedCreate(
      'AuditEventExport',
      json,
      ($checkedConvert) {
        $checkKeys(
          json,
          requiredKeys: const ['items', 'count', 'exported_at', 'chain_valid'],
        );
        final val = AuditEventExport(
          items: $checkedConvert(
            'items',
            (v) => (v as List<dynamic>)
                .map((e) => AuditEvent.fromJson(e as Map<String, dynamic>))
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

Map<String, dynamic> _$AuditEventExportToJson(AuditEventExport instance) =>
    <String, dynamic>{
      'items': instance.items.map((e) => e.toJson()).toList(),
      'count': instance.count,
      'exported_at': instance.exportedAt.toIso8601String(),
      'chain_valid': instance.chainValid,
      'next_cursor': ?instance.nextCursor,
    };
