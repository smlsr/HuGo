// GENERATED CODE - DO NOT MODIFY BY HAND

part of 'storage_summary.dart';

// **************************************************************************
// CopyWithGenerator
// **************************************************************************

abstract class _$StorageSummaryCWProxy {
  StorageSummary deviceId(String deviceId);

  StorageSummary defaultTier(StorageTier defaultTier);

  StorageSummary cacheCapBytes(int cacheCapBytes);

  StorageSummary totalBytes(int totalBytes);

  StorageSummary localCacheBytes(int localCacheBytes);

  StorageSummary pinnedBytes(int pinnedBytes);

  StorageSummary evictableBytes(int evictableBytes);

  StorageSummary protectAuthProfiles(bool protectAuthProfiles);

  StorageSummary categories(List<StorageCategoryUsage> categories);

  StorageSummary updatedAt(DateTime updatedAt);

  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `StorageSummary(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// StorageSummary(...).copyWith(id: 12, name: "My name")
  /// ````
  StorageSummary call({
    String deviceId,
    StorageTier defaultTier,
    int cacheCapBytes,
    int totalBytes,
    int localCacheBytes,
    int pinnedBytes,
    int evictableBytes,
    bool protectAuthProfiles,
    List<StorageCategoryUsage> categories,
    DateTime updatedAt,
  });
}

/// Proxy class for `copyWith` functionality. This is a callable class and can be used as follows: `instanceOfStorageSummary.copyWith(...)`. Additionally contains functions for specific fields e.g. `instanceOfStorageSummary.copyWith.fieldName(...)`
class _$StorageSummaryCWProxyImpl implements _$StorageSummaryCWProxy {
  const _$StorageSummaryCWProxyImpl(this._value);

  final StorageSummary _value;

  @override
  StorageSummary deviceId(String deviceId) => this(deviceId: deviceId);

  @override
  StorageSummary defaultTier(StorageTier defaultTier) =>
      this(defaultTier: defaultTier);

  @override
  StorageSummary cacheCapBytes(int cacheCapBytes) =>
      this(cacheCapBytes: cacheCapBytes);

  @override
  StorageSummary totalBytes(int totalBytes) => this(totalBytes: totalBytes);

  @override
  StorageSummary localCacheBytes(int localCacheBytes) =>
      this(localCacheBytes: localCacheBytes);

  @override
  StorageSummary pinnedBytes(int pinnedBytes) => this(pinnedBytes: pinnedBytes);

  @override
  StorageSummary evictableBytes(int evictableBytes) =>
      this(evictableBytes: evictableBytes);

  @override
  StorageSummary protectAuthProfiles(bool protectAuthProfiles) =>
      this(protectAuthProfiles: protectAuthProfiles);

  @override
  StorageSummary categories(List<StorageCategoryUsage> categories) =>
      this(categories: categories);

  @override
  StorageSummary updatedAt(DateTime updatedAt) => this(updatedAt: updatedAt);

  @override
  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `StorageSummary(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// StorageSummary(...).copyWith(id: 12, name: "My name")
  /// ````
  StorageSummary call({
    Object? deviceId = const $CopyWithPlaceholder(),
    Object? defaultTier = const $CopyWithPlaceholder(),
    Object? cacheCapBytes = const $CopyWithPlaceholder(),
    Object? totalBytes = const $CopyWithPlaceholder(),
    Object? localCacheBytes = const $CopyWithPlaceholder(),
    Object? pinnedBytes = const $CopyWithPlaceholder(),
    Object? evictableBytes = const $CopyWithPlaceholder(),
    Object? protectAuthProfiles = const $CopyWithPlaceholder(),
    Object? categories = const $CopyWithPlaceholder(),
    Object? updatedAt = const $CopyWithPlaceholder(),
  }) {
    return StorageSummary(
      deviceId: deviceId == const $CopyWithPlaceholder()
          ? _value.deviceId
          // ignore: cast_nullable_to_non_nullable
          : deviceId as String,
      defaultTier: defaultTier == const $CopyWithPlaceholder()
          ? _value.defaultTier
          // ignore: cast_nullable_to_non_nullable
          : defaultTier as StorageTier,
      cacheCapBytes: cacheCapBytes == const $CopyWithPlaceholder()
          ? _value.cacheCapBytes
          // ignore: cast_nullable_to_non_nullable
          : cacheCapBytes as int,
      totalBytes: totalBytes == const $CopyWithPlaceholder()
          ? _value.totalBytes
          // ignore: cast_nullable_to_non_nullable
          : totalBytes as int,
      localCacheBytes: localCacheBytes == const $CopyWithPlaceholder()
          ? _value.localCacheBytes
          // ignore: cast_nullable_to_non_nullable
          : localCacheBytes as int,
      pinnedBytes: pinnedBytes == const $CopyWithPlaceholder()
          ? _value.pinnedBytes
          // ignore: cast_nullable_to_non_nullable
          : pinnedBytes as int,
      evictableBytes: evictableBytes == const $CopyWithPlaceholder()
          ? _value.evictableBytes
          // ignore: cast_nullable_to_non_nullable
          : evictableBytes as int,
      protectAuthProfiles: protectAuthProfiles == const $CopyWithPlaceholder()
          ? _value.protectAuthProfiles
          // ignore: cast_nullable_to_non_nullable
          : protectAuthProfiles as bool,
      categories: categories == const $CopyWithPlaceholder()
          ? _value.categories
          // ignore: cast_nullable_to_non_nullable
          : categories as List<StorageCategoryUsage>,
      updatedAt: updatedAt == const $CopyWithPlaceholder()
          ? _value.updatedAt
          // ignore: cast_nullable_to_non_nullable
          : updatedAt as DateTime,
    );
  }
}

extension $StorageSummaryCopyWith on StorageSummary {
  /// Returns a callable class that can be used as follows: `instanceOfStorageSummary.copyWith(...)` or like so:`instanceOfStorageSummary.copyWith.fieldName(...)`.
  // ignore: library_private_types_in_public_api
  _$StorageSummaryCWProxy get copyWith => _$StorageSummaryCWProxyImpl(this);
}

// **************************************************************************
// JsonSerializableGenerator
// **************************************************************************

StorageSummary _$StorageSummaryFromJson(Map<String, dynamic> json) =>
    $checkedCreate(
      'StorageSummary',
      json,
      ($checkedConvert) {
        $checkKeys(
          json,
          requiredKeys: const [
            'device_id',
            'default_tier',
            'cache_cap_bytes',
            'total_bytes',
            'local_cache_bytes',
            'pinned_bytes',
            'evictable_bytes',
            'protect_auth_profiles',
            'categories',
            'updated_at',
          ],
        );
        final val = StorageSummary(
          deviceId: $checkedConvert('device_id', (v) => v as String),
          defaultTier: $checkedConvert(
            'default_tier',
            (v) => $enumDecode(_$StorageTierEnumMap, v),
          ),
          cacheCapBytes: $checkedConvert(
            'cache_cap_bytes',
            (v) => (v as num).toInt(),
          ),
          totalBytes: $checkedConvert('total_bytes', (v) => (v as num).toInt()),
          localCacheBytes: $checkedConvert(
            'local_cache_bytes',
            (v) => (v as num).toInt(),
          ),
          pinnedBytes: $checkedConvert(
            'pinned_bytes',
            (v) => (v as num).toInt(),
          ),
          evictableBytes: $checkedConvert(
            'evictable_bytes',
            (v) => (v as num).toInt(),
          ),
          protectAuthProfiles: $checkedConvert(
            'protect_auth_profiles',
            (v) => v as bool,
          ),
          categories: $checkedConvert(
            'categories',
            (v) => (v as List<dynamic>)
                .map(
                  (e) =>
                      StorageCategoryUsage.fromJson(e as Map<String, dynamic>),
                )
                .toList(),
          ),
          updatedAt: $checkedConvert(
            'updated_at',
            (v) => DateTime.parse(v as String),
          ),
        );
        return val;
      },
      fieldKeyMap: const {
        'deviceId': 'device_id',
        'defaultTier': 'default_tier',
        'cacheCapBytes': 'cache_cap_bytes',
        'totalBytes': 'total_bytes',
        'localCacheBytes': 'local_cache_bytes',
        'pinnedBytes': 'pinned_bytes',
        'evictableBytes': 'evictable_bytes',
        'protectAuthProfiles': 'protect_auth_profiles',
        'updatedAt': 'updated_at',
      },
    );

Map<String, dynamic> _$StorageSummaryToJson(StorageSummary instance) =>
    <String, dynamic>{
      'device_id': instance.deviceId,
      'default_tier': _$StorageTierEnumMap[instance.defaultTier]!,
      'cache_cap_bytes': instance.cacheCapBytes,
      'total_bytes': instance.totalBytes,
      'local_cache_bytes': instance.localCacheBytes,
      'pinned_bytes': instance.pinnedBytes,
      'evictable_bytes': instance.evictableBytes,
      'protect_auth_profiles': instance.protectAuthProfiles,
      'categories': instance.categories.map((e) => e.toJson()).toList(),
      'updated_at': instance.updatedAt.toIso8601String(),
    };

const _$StorageTierEnumMap = {
  StorageTier.cloud: 'cloud',
  StorageTier.host: 'host',
  StorageTier.localCache: 'local_cache',
};
