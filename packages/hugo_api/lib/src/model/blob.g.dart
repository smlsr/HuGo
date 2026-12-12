// GENERATED CODE - DO NOT MODIFY BY HAND

part of 'blob.dart';

// **************************************************************************
// CopyWithGenerator
// **************************************************************************

abstract class _$BlobCWProxy {
  Blob sha256(String sha256);

  Blob size(int size);

  Blob contentType(String contentType);

  Blob createdAt(DateTime createdAt);

  Blob exists(bool exists);

  Blob uploadUrl(String? uploadUrl);

  Blob uploadMethod(String? uploadMethod);

  Blob uploadHeaders(Map<String, String>? uploadHeaders);

  Blob uploadExpiresAt(DateTime? uploadExpiresAt);

  Blob downloadUrl(String? downloadUrl);

  Blob downloadExpiresAt(DateTime? downloadExpiresAt);

  Blob storageTier(StorageTier? storageTier);

  Blob category(StorageCategory? category);

  Blob pinned(bool? pinned);

  Blob cloudSynced(bool? cloudSynced);

  Blob lastAccessedAt(DateTime? lastAccessedAt);

  Blob deviceId(String? deviceId);

  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `Blob(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// Blob(...).copyWith(id: 12, name: "My name")
  /// ````
  Blob call({
    String sha256,
    int size,
    String contentType,
    DateTime createdAt,
    bool exists,
    String? uploadUrl,
    String? uploadMethod,
    Map<String, String>? uploadHeaders,
    DateTime? uploadExpiresAt,
    String? downloadUrl,
    DateTime? downloadExpiresAt,
    StorageTier? storageTier,
    StorageCategory? category,
    bool? pinned,
    bool? cloudSynced,
    DateTime? lastAccessedAt,
    String? deviceId,
  });
}

/// Proxy class for `copyWith` functionality. This is a callable class and can be used as follows: `instanceOfBlob.copyWith(...)`. Additionally contains functions for specific fields e.g. `instanceOfBlob.copyWith.fieldName(...)`
class _$BlobCWProxyImpl implements _$BlobCWProxy {
  const _$BlobCWProxyImpl(this._value);

  final Blob _value;

  @override
  Blob sha256(String sha256) => this(sha256: sha256);

  @override
  Blob size(int size) => this(size: size);

  @override
  Blob contentType(String contentType) => this(contentType: contentType);

  @override
  Blob createdAt(DateTime createdAt) => this(createdAt: createdAt);

  @override
  Blob exists(bool exists) => this(exists: exists);

  @override
  Blob uploadUrl(String? uploadUrl) => this(uploadUrl: uploadUrl);

  @override
  Blob uploadMethod(String? uploadMethod) => this(uploadMethod: uploadMethod);

  @override
  Blob uploadHeaders(Map<String, String>? uploadHeaders) =>
      this(uploadHeaders: uploadHeaders);

  @override
  Blob uploadExpiresAt(DateTime? uploadExpiresAt) =>
      this(uploadExpiresAt: uploadExpiresAt);

  @override
  Blob downloadUrl(String? downloadUrl) => this(downloadUrl: downloadUrl);

  @override
  Blob downloadExpiresAt(DateTime? downloadExpiresAt) =>
      this(downloadExpiresAt: downloadExpiresAt);

  @override
  Blob storageTier(StorageTier? storageTier) => this(storageTier: storageTier);

  @override
  Blob category(StorageCategory? category) => this(category: category);

  @override
  Blob pinned(bool? pinned) => this(pinned: pinned);

  @override
  Blob cloudSynced(bool? cloudSynced) => this(cloudSynced: cloudSynced);

  @override
  Blob lastAccessedAt(DateTime? lastAccessedAt) =>
      this(lastAccessedAt: lastAccessedAt);

  @override
  Blob deviceId(String? deviceId) => this(deviceId: deviceId);

  @override
  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `Blob(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// Blob(...).copyWith(id: 12, name: "My name")
  /// ````
  Blob call({
    Object? sha256 = const $CopyWithPlaceholder(),
    Object? size = const $CopyWithPlaceholder(),
    Object? contentType = const $CopyWithPlaceholder(),
    Object? createdAt = const $CopyWithPlaceholder(),
    Object? exists = const $CopyWithPlaceholder(),
    Object? uploadUrl = const $CopyWithPlaceholder(),
    Object? uploadMethod = const $CopyWithPlaceholder(),
    Object? uploadHeaders = const $CopyWithPlaceholder(),
    Object? uploadExpiresAt = const $CopyWithPlaceholder(),
    Object? downloadUrl = const $CopyWithPlaceholder(),
    Object? downloadExpiresAt = const $CopyWithPlaceholder(),
    Object? storageTier = const $CopyWithPlaceholder(),
    Object? category = const $CopyWithPlaceholder(),
    Object? pinned = const $CopyWithPlaceholder(),
    Object? cloudSynced = const $CopyWithPlaceholder(),
    Object? lastAccessedAt = const $CopyWithPlaceholder(),
    Object? deviceId = const $CopyWithPlaceholder(),
  }) {
    return Blob(
      sha256: sha256 == const $CopyWithPlaceholder()
          ? _value.sha256
          // ignore: cast_nullable_to_non_nullable
          : sha256 as String,
      size: size == const $CopyWithPlaceholder()
          ? _value.size
          // ignore: cast_nullable_to_non_nullable
          : size as int,
      contentType: contentType == const $CopyWithPlaceholder()
          ? _value.contentType
          // ignore: cast_nullable_to_non_nullable
          : contentType as String,
      createdAt: createdAt == const $CopyWithPlaceholder()
          ? _value.createdAt
          // ignore: cast_nullable_to_non_nullable
          : createdAt as DateTime,
      exists: exists == const $CopyWithPlaceholder()
          ? _value.exists
          // ignore: cast_nullable_to_non_nullable
          : exists as bool,
      uploadUrl: uploadUrl == const $CopyWithPlaceholder()
          ? _value.uploadUrl
          // ignore: cast_nullable_to_non_nullable
          : uploadUrl as String?,
      uploadMethod: uploadMethod == const $CopyWithPlaceholder()
          ? _value.uploadMethod
          // ignore: cast_nullable_to_non_nullable
          : uploadMethod as String?,
      uploadHeaders: uploadHeaders == const $CopyWithPlaceholder()
          ? _value.uploadHeaders
          // ignore: cast_nullable_to_non_nullable
          : uploadHeaders as Map<String, String>?,
      uploadExpiresAt: uploadExpiresAt == const $CopyWithPlaceholder()
          ? _value.uploadExpiresAt
          // ignore: cast_nullable_to_non_nullable
          : uploadExpiresAt as DateTime?,
      downloadUrl: downloadUrl == const $CopyWithPlaceholder()
          ? _value.downloadUrl
          // ignore: cast_nullable_to_non_nullable
          : downloadUrl as String?,
      downloadExpiresAt: downloadExpiresAt == const $CopyWithPlaceholder()
          ? _value.downloadExpiresAt
          // ignore: cast_nullable_to_non_nullable
          : downloadExpiresAt as DateTime?,
      storageTier: storageTier == const $CopyWithPlaceholder()
          ? _value.storageTier
          // ignore: cast_nullable_to_non_nullable
          : storageTier as StorageTier?,
      category: category == const $CopyWithPlaceholder()
          ? _value.category
          // ignore: cast_nullable_to_non_nullable
          : category as StorageCategory?,
      pinned: pinned == const $CopyWithPlaceholder()
          ? _value.pinned
          // ignore: cast_nullable_to_non_nullable
          : pinned as bool?,
      cloudSynced: cloudSynced == const $CopyWithPlaceholder()
          ? _value.cloudSynced
          // ignore: cast_nullable_to_non_nullable
          : cloudSynced as bool?,
      lastAccessedAt: lastAccessedAt == const $CopyWithPlaceholder()
          ? _value.lastAccessedAt
          // ignore: cast_nullable_to_non_nullable
          : lastAccessedAt as DateTime?,
      deviceId: deviceId == const $CopyWithPlaceholder()
          ? _value.deviceId
          // ignore: cast_nullable_to_non_nullable
          : deviceId as String?,
    );
  }
}

extension $BlobCopyWith on Blob {
  /// Returns a callable class that can be used as follows: `instanceOfBlob.copyWith(...)` or like so:`instanceOfBlob.copyWith.fieldName(...)`.
  // ignore: library_private_types_in_public_api
  _$BlobCWProxy get copyWith => _$BlobCWProxyImpl(this);
}

// **************************************************************************
// JsonSerializableGenerator
// **************************************************************************

Blob _$BlobFromJson(Map<String, dynamic> json) => $checkedCreate(
  'Blob',
  json,
  ($checkedConvert) {
    $checkKeys(
      json,
      requiredKeys: const [
        'sha256',
        'size',
        'content_type',
        'created_at',
        'exists',
      ],
    );
    final val = Blob(
      sha256: $checkedConvert('sha256', (v) => v as String),
      size: $checkedConvert('size', (v) => (v as num).toInt()),
      contentType: $checkedConvert('content_type', (v) => v as String),
      createdAt: $checkedConvert(
        'created_at',
        (v) => DateTime.parse(v as String),
      ),
      exists: $checkedConvert('exists', (v) => v as bool),
      uploadUrl: $checkedConvert('upload_url', (v) => v as String?),
      uploadMethod: $checkedConvert('upload_method', (v) => v as String?),
      uploadHeaders: $checkedConvert(
        'upload_headers',
        (v) => (v as Map<String, dynamic>?)?.map(
          (k, e) => MapEntry(k, e as String),
        ),
      ),
      uploadExpiresAt: $checkedConvert(
        'upload_expires_at',
        (v) => v == null ? null : DateTime.parse(v as String),
      ),
      downloadUrl: $checkedConvert('download_url', (v) => v as String?),
      downloadExpiresAt: $checkedConvert(
        'download_expires_at',
        (v) => v == null ? null : DateTime.parse(v as String),
      ),
      storageTier: $checkedConvert(
        'storage_tier',
        (v) => $enumDecodeNullable(_$StorageTierEnumMap, v),
      ),
      category: $checkedConvert(
        'category',
        (v) => $enumDecodeNullable(_$StorageCategoryEnumMap, v),
      ),
      pinned: $checkedConvert('pinned', (v) => v as bool?),
      cloudSynced: $checkedConvert('cloud_synced', (v) => v as bool?),
      lastAccessedAt: $checkedConvert(
        'last_accessed_at',
        (v) => v == null ? null : DateTime.parse(v as String),
      ),
      deviceId: $checkedConvert('device_id', (v) => v as String?),
    );
    return val;
  },
  fieldKeyMap: const {
    'contentType': 'content_type',
    'createdAt': 'created_at',
    'uploadUrl': 'upload_url',
    'uploadMethod': 'upload_method',
    'uploadHeaders': 'upload_headers',
    'uploadExpiresAt': 'upload_expires_at',
    'downloadUrl': 'download_url',
    'downloadExpiresAt': 'download_expires_at',
    'storageTier': 'storage_tier',
    'cloudSynced': 'cloud_synced',
    'lastAccessedAt': 'last_accessed_at',
    'deviceId': 'device_id',
  },
);

Map<String, dynamic> _$BlobToJson(Blob instance) => <String, dynamic>{
  'sha256': instance.sha256,
  'size': instance.size,
  'content_type': instance.contentType,
  'created_at': instance.createdAt.toIso8601String(),
  'exists': instance.exists,
  'upload_url': ?instance.uploadUrl,
  'upload_method': ?instance.uploadMethod,
  'upload_headers': ?instance.uploadHeaders,
  'upload_expires_at': ?instance.uploadExpiresAt?.toIso8601String(),
  'download_url': ?instance.downloadUrl,
  'download_expires_at': ?instance.downloadExpiresAt?.toIso8601String(),
  'storage_tier': ?_$StorageTierEnumMap[instance.storageTier],
  'category': ?_$StorageCategoryEnumMap[instance.category],
  'pinned': ?instance.pinned,
  'cloud_synced': ?instance.cloudSynced,
  'last_accessed_at': ?instance.lastAccessedAt?.toIso8601String(),
  'device_id': ?instance.deviceId,
};

const _$StorageTierEnumMap = {
  StorageTier.cloud: 'cloud',
  StorageTier.host: 'host',
  StorageTier.localCache: 'local_cache',
};

const _$StorageCategoryEnumMap = {
  StorageCategory.artifacts: 'artifacts',
  StorageCategory.recordings: 'recordings',
  StorageCategory.browserCache: 'browser_cache',
  StorageCategory.skillVenvs: 'skill_venvs',
  StorageCategory.offlineDb: 'offline_db',
  StorageCategory.logsTemp: 'logs_temp',
};
