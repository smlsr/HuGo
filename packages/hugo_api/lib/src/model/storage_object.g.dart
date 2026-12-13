// GENERATED CODE - DO NOT MODIFY BY HAND

part of 'storage_object.dart';

// **************************************************************************
// CopyWithGenerator
// **************************************************************************

abstract class _$StorageObjectCWProxy {
  StorageObject id(String id);

  StorageObject deviceId(String deviceId);

  StorageObject blobSha(String blobSha);

  StorageObject category(StorageCategory category);

  StorageObject tier(StorageTier tier);

  StorageObject sizeBytes(int sizeBytes);

  StorageObject pinned(bool pinned);

  StorageObject cloudSynced(bool cloudSynced);

  StorageObject lastAccessedAt(DateTime lastAccessedAt);

  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `StorageObject(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// StorageObject(...).copyWith(id: 12, name: "My name")
  /// ````
  StorageObject call({
    String id,
    String deviceId,
    String blobSha,
    StorageCategory category,
    StorageTier tier,
    int sizeBytes,
    bool pinned,
    bool cloudSynced,
    DateTime lastAccessedAt,
  });
}

/// Proxy class for `copyWith` functionality. This is a callable class and can be used as follows: `instanceOfStorageObject.copyWith(...)`. Additionally contains functions for specific fields e.g. `instanceOfStorageObject.copyWith.fieldName(...)`
class _$StorageObjectCWProxyImpl implements _$StorageObjectCWProxy {
  const _$StorageObjectCWProxyImpl(this._value);

  final StorageObject _value;

  @override
  StorageObject id(String id) => this(id: id);

  @override
  StorageObject deviceId(String deviceId) => this(deviceId: deviceId);

  @override
  StorageObject blobSha(String blobSha) => this(blobSha: blobSha);

  @override
  StorageObject category(StorageCategory category) => this(category: category);

  @override
  StorageObject tier(StorageTier tier) => this(tier: tier);

  @override
  StorageObject sizeBytes(int sizeBytes) => this(sizeBytes: sizeBytes);

  @override
  StorageObject pinned(bool pinned) => this(pinned: pinned);

  @override
  StorageObject cloudSynced(bool cloudSynced) => this(cloudSynced: cloudSynced);

  @override
  StorageObject lastAccessedAt(DateTime lastAccessedAt) =>
      this(lastAccessedAt: lastAccessedAt);

  @override
  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `StorageObject(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// StorageObject(...).copyWith(id: 12, name: "My name")
  /// ````
  StorageObject call({
    Object? id = const $CopyWithPlaceholder(),
    Object? deviceId = const $CopyWithPlaceholder(),
    Object? blobSha = const $CopyWithPlaceholder(),
    Object? category = const $CopyWithPlaceholder(),
    Object? tier = const $CopyWithPlaceholder(),
    Object? sizeBytes = const $CopyWithPlaceholder(),
    Object? pinned = const $CopyWithPlaceholder(),
    Object? cloudSynced = const $CopyWithPlaceholder(),
    Object? lastAccessedAt = const $CopyWithPlaceholder(),
  }) {
    return StorageObject(
      id: id == const $CopyWithPlaceholder()
          ? _value.id
          // ignore: cast_nullable_to_non_nullable
          : id as String,
      deviceId: deviceId == const $CopyWithPlaceholder()
          ? _value.deviceId
          // ignore: cast_nullable_to_non_nullable
          : deviceId as String,
      blobSha: blobSha == const $CopyWithPlaceholder()
          ? _value.blobSha
          // ignore: cast_nullable_to_non_nullable
          : blobSha as String,
      category: category == const $CopyWithPlaceholder()
          ? _value.category
          // ignore: cast_nullable_to_non_nullable
          : category as StorageCategory,
      tier: tier == const $CopyWithPlaceholder()
          ? _value.tier
          // ignore: cast_nullable_to_non_nullable
          : tier as StorageTier,
      sizeBytes: sizeBytes == const $CopyWithPlaceholder()
          ? _value.sizeBytes
          // ignore: cast_nullable_to_non_nullable
          : sizeBytes as int,
      pinned: pinned == const $CopyWithPlaceholder()
          ? _value.pinned
          // ignore: cast_nullable_to_non_nullable
          : pinned as bool,
      cloudSynced: cloudSynced == const $CopyWithPlaceholder()
          ? _value.cloudSynced
          // ignore: cast_nullable_to_non_nullable
          : cloudSynced as bool,
      lastAccessedAt: lastAccessedAt == const $CopyWithPlaceholder()
          ? _value.lastAccessedAt
          // ignore: cast_nullable_to_non_nullable
          : lastAccessedAt as DateTime,
    );
  }
}

extension $StorageObjectCopyWith on StorageObject {
  /// Returns a callable class that can be used as follows: `instanceOfStorageObject.copyWith(...)` or like so:`instanceOfStorageObject.copyWith.fieldName(...)`.
  // ignore: library_private_types_in_public_api
  _$StorageObjectCWProxy get copyWith => _$StorageObjectCWProxyImpl(this);
}

// **************************************************************************
// JsonSerializableGenerator
// **************************************************************************

StorageObject _$StorageObjectFromJson(Map<String, dynamic> json) =>
    $checkedCreate(
      'StorageObject',
      json,
      ($checkedConvert) {
        $checkKeys(
          json,
          requiredKeys: const [
            'id',
            'device_id',
            'blob_sha',
            'category',
            'tier',
            'size_bytes',
            'pinned',
            'cloud_synced',
            'last_accessed_at',
          ],
        );
        final val = StorageObject(
          id: $checkedConvert('id', (v) => v as String),
          deviceId: $checkedConvert('device_id', (v) => v as String),
          blobSha: $checkedConvert('blob_sha', (v) => v as String),
          category: $checkedConvert(
            'category',
            (v) => $enumDecode(_$StorageCategoryEnumMap, v),
          ),
          tier: $checkedConvert(
            'tier',
            (v) => $enumDecode(_$StorageTierEnumMap, v),
          ),
          sizeBytes: $checkedConvert('size_bytes', (v) => (v as num).toInt()),
          pinned: $checkedConvert('pinned', (v) => v as bool),
          cloudSynced: $checkedConvert('cloud_synced', (v) => v as bool),
          lastAccessedAt: $checkedConvert(
            'last_accessed_at',
            (v) => DateTime.parse(v as String),
          ),
        );
        return val;
      },
      fieldKeyMap: const {
        'deviceId': 'device_id',
        'blobSha': 'blob_sha',
        'sizeBytes': 'size_bytes',
        'cloudSynced': 'cloud_synced',
        'lastAccessedAt': 'last_accessed_at',
      },
    );

Map<String, dynamic> _$StorageObjectToJson(StorageObject instance) =>
    <String, dynamic>{
      'id': instance.id,
      'device_id': instance.deviceId,
      'blob_sha': instance.blobSha,
      'category': _$StorageCategoryEnumMap[instance.category]!,
      'tier': _$StorageTierEnumMap[instance.tier]!,
      'size_bytes': instance.sizeBytes,
      'pinned': instance.pinned,
      'cloud_synced': instance.cloudSynced,
      'last_accessed_at': instance.lastAccessedAt.toIso8601String(),
    };

const _$StorageCategoryEnumMap = {
  StorageCategory.artifacts: 'artifacts',
  StorageCategory.recordings: 'recordings',
  StorageCategory.browserCache: 'browser_cache',
  StorageCategory.skillVenvs: 'skill_venvs',
  StorageCategory.offlineDb: 'offline_db',
  StorageCategory.logsTemp: 'logs_temp',
};

const _$StorageTierEnumMap = {
  StorageTier.cloud: 'cloud',
  StorageTier.host: 'host',
  StorageTier.localCache: 'local_cache',
};
