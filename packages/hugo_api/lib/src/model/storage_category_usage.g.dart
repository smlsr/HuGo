// GENERATED CODE - DO NOT MODIFY BY HAND

part of 'storage_category_usage.dart';

// **************************************************************************
// CopyWithGenerator
// **************************************************************************

abstract class _$StorageCategoryUsageCWProxy {
  StorageCategoryUsage category(StorageCategory category);

  StorageCategoryUsage objectCount(int objectCount);

  StorageCategoryUsage totalBytes(int totalBytes);

  StorageCategoryUsage pinnedBytes(int pinnedBytes);

  StorageCategoryUsage evictableBytes(int evictableBytes);

  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `StorageCategoryUsage(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// StorageCategoryUsage(...).copyWith(id: 12, name: "My name")
  /// ````
  StorageCategoryUsage call({
    StorageCategory category,
    int objectCount,
    int totalBytes,
    int pinnedBytes,
    int evictableBytes,
  });
}

/// Proxy class for `copyWith` functionality. This is a callable class and can be used as follows: `instanceOfStorageCategoryUsage.copyWith(...)`. Additionally contains functions for specific fields e.g. `instanceOfStorageCategoryUsage.copyWith.fieldName(...)`
class _$StorageCategoryUsageCWProxyImpl
    implements _$StorageCategoryUsageCWProxy {
  const _$StorageCategoryUsageCWProxyImpl(this._value);

  final StorageCategoryUsage _value;

  @override
  StorageCategoryUsage category(StorageCategory category) =>
      this(category: category);

  @override
  StorageCategoryUsage objectCount(int objectCount) =>
      this(objectCount: objectCount);

  @override
  StorageCategoryUsage totalBytes(int totalBytes) =>
      this(totalBytes: totalBytes);

  @override
  StorageCategoryUsage pinnedBytes(int pinnedBytes) =>
      this(pinnedBytes: pinnedBytes);

  @override
  StorageCategoryUsage evictableBytes(int evictableBytes) =>
      this(evictableBytes: evictableBytes);

  @override
  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `StorageCategoryUsage(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// StorageCategoryUsage(...).copyWith(id: 12, name: "My name")
  /// ````
  StorageCategoryUsage call({
    Object? category = const $CopyWithPlaceholder(),
    Object? objectCount = const $CopyWithPlaceholder(),
    Object? totalBytes = const $CopyWithPlaceholder(),
    Object? pinnedBytes = const $CopyWithPlaceholder(),
    Object? evictableBytes = const $CopyWithPlaceholder(),
  }) {
    return StorageCategoryUsage(
      category: category == const $CopyWithPlaceholder()
          ? _value.category
          // ignore: cast_nullable_to_non_nullable
          : category as StorageCategory,
      objectCount: objectCount == const $CopyWithPlaceholder()
          ? _value.objectCount
          // ignore: cast_nullable_to_non_nullable
          : objectCount as int,
      totalBytes: totalBytes == const $CopyWithPlaceholder()
          ? _value.totalBytes
          // ignore: cast_nullable_to_non_nullable
          : totalBytes as int,
      pinnedBytes: pinnedBytes == const $CopyWithPlaceholder()
          ? _value.pinnedBytes
          // ignore: cast_nullable_to_non_nullable
          : pinnedBytes as int,
      evictableBytes: evictableBytes == const $CopyWithPlaceholder()
          ? _value.evictableBytes
          // ignore: cast_nullable_to_non_nullable
          : evictableBytes as int,
    );
  }
}

extension $StorageCategoryUsageCopyWith on StorageCategoryUsage {
  /// Returns a callable class that can be used as follows: `instanceOfStorageCategoryUsage.copyWith(...)` or like so:`instanceOfStorageCategoryUsage.copyWith.fieldName(...)`.
  // ignore: library_private_types_in_public_api
  _$StorageCategoryUsageCWProxy get copyWith =>
      _$StorageCategoryUsageCWProxyImpl(this);
}

// **************************************************************************
// JsonSerializableGenerator
// **************************************************************************

StorageCategoryUsage _$StorageCategoryUsageFromJson(
  Map<String, dynamic> json,
) => $checkedCreate(
  'StorageCategoryUsage',
  json,
  ($checkedConvert) {
    $checkKeys(
      json,
      requiredKeys: const [
        'category',
        'object_count',
        'total_bytes',
        'pinned_bytes',
        'evictable_bytes',
      ],
    );
    final val = StorageCategoryUsage(
      category: $checkedConvert(
        'category',
        (v) => $enumDecode(_$StorageCategoryEnumMap, v),
      ),
      objectCount: $checkedConvert('object_count', (v) => (v as num).toInt()),
      totalBytes: $checkedConvert('total_bytes', (v) => (v as num).toInt()),
      pinnedBytes: $checkedConvert('pinned_bytes', (v) => (v as num).toInt()),
      evictableBytes: $checkedConvert(
        'evictable_bytes',
        (v) => (v as num).toInt(),
      ),
    );
    return val;
  },
  fieldKeyMap: const {
    'objectCount': 'object_count',
    'totalBytes': 'total_bytes',
    'pinnedBytes': 'pinned_bytes',
    'evictableBytes': 'evictable_bytes',
  },
);

Map<String, dynamic> _$StorageCategoryUsageToJson(
  StorageCategoryUsage instance,
) => <String, dynamic>{
  'category': _$StorageCategoryEnumMap[instance.category]!,
  'object_count': instance.objectCount,
  'total_bytes': instance.totalBytes,
  'pinned_bytes': instance.pinnedBytes,
  'evictable_bytes': instance.evictableBytes,
};

const _$StorageCategoryEnumMap = {
  StorageCategory.artifacts: 'artifacts',
  StorageCategory.recordings: 'recordings',
  StorageCategory.browserCache: 'browser_cache',
  StorageCategory.skillVenvs: 'skill_venvs',
  StorageCategory.offlineDb: 'offline_db',
  StorageCategory.logsTemp: 'logs_temp',
};
