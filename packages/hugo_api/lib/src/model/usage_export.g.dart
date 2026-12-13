// GENERATED CODE - DO NOT MODIFY BY HAND

part of 'usage_export.dart';

// **************************************************************************
// CopyWithGenerator
// **************************************************************************

abstract class _$UsageExportCWProxy {
  UsageExport exportedAt(DateTime exportedAt);

  UsageExport format(UsageExportFormatEnum format);

  UsageExport count(int count);

  UsageExport items(List<RunUsageItem> items);

  UsageExport nextCursor(String? nextCursor);

  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `UsageExport(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// UsageExport(...).copyWith(id: 12, name: "My name")
  /// ````
  UsageExport call({
    DateTime exportedAt,
    UsageExportFormatEnum format,
    int count,
    List<RunUsageItem> items,
    String? nextCursor,
  });
}

/// Proxy class for `copyWith` functionality. This is a callable class and can be used as follows: `instanceOfUsageExport.copyWith(...)`. Additionally contains functions for specific fields e.g. `instanceOfUsageExport.copyWith.fieldName(...)`
class _$UsageExportCWProxyImpl implements _$UsageExportCWProxy {
  const _$UsageExportCWProxyImpl(this._value);

  final UsageExport _value;

  @override
  UsageExport exportedAt(DateTime exportedAt) => this(exportedAt: exportedAt);

  @override
  UsageExport format(UsageExportFormatEnum format) => this(format: format);

  @override
  UsageExport count(int count) => this(count: count);

  @override
  UsageExport items(List<RunUsageItem> items) => this(items: items);

  @override
  UsageExport nextCursor(String? nextCursor) => this(nextCursor: nextCursor);

  @override
  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `UsageExport(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// UsageExport(...).copyWith(id: 12, name: "My name")
  /// ````
  UsageExport call({
    Object? exportedAt = const $CopyWithPlaceholder(),
    Object? format = const $CopyWithPlaceholder(),
    Object? count = const $CopyWithPlaceholder(),
    Object? items = const $CopyWithPlaceholder(),
    Object? nextCursor = const $CopyWithPlaceholder(),
  }) {
    return UsageExport(
      exportedAt: exportedAt == const $CopyWithPlaceholder()
          ? _value.exportedAt
          // ignore: cast_nullable_to_non_nullable
          : exportedAt as DateTime,
      format: format == const $CopyWithPlaceholder()
          ? _value.format
          // ignore: cast_nullable_to_non_nullable
          : format as UsageExportFormatEnum,
      count: count == const $CopyWithPlaceholder()
          ? _value.count
          // ignore: cast_nullable_to_non_nullable
          : count as int,
      items: items == const $CopyWithPlaceholder()
          ? _value.items
          // ignore: cast_nullable_to_non_nullable
          : items as List<RunUsageItem>,
      nextCursor: nextCursor == const $CopyWithPlaceholder()
          ? _value.nextCursor
          // ignore: cast_nullable_to_non_nullable
          : nextCursor as String?,
    );
  }
}

extension $UsageExportCopyWith on UsageExport {
  /// Returns a callable class that can be used as follows: `instanceOfUsageExport.copyWith(...)` or like so:`instanceOfUsageExport.copyWith.fieldName(...)`.
  // ignore: library_private_types_in_public_api
  _$UsageExportCWProxy get copyWith => _$UsageExportCWProxyImpl(this);
}

// **************************************************************************
// JsonSerializableGenerator
// **************************************************************************

UsageExport _$UsageExportFromJson(Map<String, dynamic> json) => $checkedCreate(
  'UsageExport',
  json,
  ($checkedConvert) {
    $checkKeys(
      json,
      requiredKeys: const ['exported_at', 'format', 'count', 'items'],
    );
    final val = UsageExport(
      exportedAt: $checkedConvert(
        'exported_at',
        (v) => DateTime.parse(v as String),
      ),
      format: $checkedConvert(
        'format',
        (v) => $enumDecode(_$UsageExportFormatEnumEnumMap, v),
      ),
      count: $checkedConvert('count', (v) => (v as num).toInt()),
      items: $checkedConvert(
        'items',
        (v) => (v as List<dynamic>)
            .map((e) => RunUsageItem.fromJson(e as Map<String, dynamic>))
            .toList(),
      ),
      nextCursor: $checkedConvert('next_cursor', (v) => v as String?),
    );
    return val;
  },
  fieldKeyMap: const {'exportedAt': 'exported_at', 'nextCursor': 'next_cursor'},
);

Map<String, dynamic> _$UsageExportToJson(UsageExport instance) =>
    <String, dynamic>{
      'exported_at': instance.exportedAt.toIso8601String(),
      'format': _$UsageExportFormatEnumEnumMap[instance.format]!,
      'count': instance.count,
      'items': instance.items.map((e) => e.toJson()).toList(),
      'next_cursor': ?instance.nextCursor,
    };

const _$UsageExportFormatEnumEnumMap = {
  UsageExportFormatEnum.json: 'json',
  UsageExportFormatEnum.csv: 'csv',
};
