// GENERATED CODE - DO NOT MODIFY BY HAND

part of 'storage_policy.dart';

// **************************************************************************
// CopyWithGenerator
// **************************************************************************

abstract class _$StoragePolicyCWProxy {
  StoragePolicy id(String id);

  StoragePolicy deviceId(String deviceId);

  StoragePolicy defaultTier(StorageTier defaultTier);

  StoragePolicy cacheCapBytes(int cacheCapBytes);

  StoragePolicy evictionPolicy(StoragePolicyEvictionPolicyEnum evictionPolicy);

  StoragePolicy protectAuthProfiles(bool protectAuthProfiles);

  StoragePolicy updatedAt(DateTime updatedAt);

  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `StoragePolicy(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// StoragePolicy(...).copyWith(id: 12, name: "My name")
  /// ````
  StoragePolicy call({
    String id,
    String deviceId,
    StorageTier defaultTier,
    int cacheCapBytes,
    StoragePolicyEvictionPolicyEnum evictionPolicy,
    bool protectAuthProfiles,
    DateTime updatedAt,
  });
}

/// Proxy class for `copyWith` functionality. This is a callable class and can be used as follows: `instanceOfStoragePolicy.copyWith(...)`. Additionally contains functions for specific fields e.g. `instanceOfStoragePolicy.copyWith.fieldName(...)`
class _$StoragePolicyCWProxyImpl implements _$StoragePolicyCWProxy {
  const _$StoragePolicyCWProxyImpl(this._value);

  final StoragePolicy _value;

  @override
  StoragePolicy id(String id) => this(id: id);

  @override
  StoragePolicy deviceId(String deviceId) => this(deviceId: deviceId);

  @override
  StoragePolicy defaultTier(StorageTier defaultTier) =>
      this(defaultTier: defaultTier);

  @override
  StoragePolicy cacheCapBytes(int cacheCapBytes) =>
      this(cacheCapBytes: cacheCapBytes);

  @override
  StoragePolicy evictionPolicy(
    StoragePolicyEvictionPolicyEnum evictionPolicy,
  ) => this(evictionPolicy: evictionPolicy);

  @override
  StoragePolicy protectAuthProfiles(bool protectAuthProfiles) =>
      this(protectAuthProfiles: protectAuthProfiles);

  @override
  StoragePolicy updatedAt(DateTime updatedAt) => this(updatedAt: updatedAt);

  @override
  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `StoragePolicy(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// StoragePolicy(...).copyWith(id: 12, name: "My name")
  /// ````
  StoragePolicy call({
    Object? id = const $CopyWithPlaceholder(),
    Object? deviceId = const $CopyWithPlaceholder(),
    Object? defaultTier = const $CopyWithPlaceholder(),
    Object? cacheCapBytes = const $CopyWithPlaceholder(),
    Object? evictionPolicy = const $CopyWithPlaceholder(),
    Object? protectAuthProfiles = const $CopyWithPlaceholder(),
    Object? updatedAt = const $CopyWithPlaceholder(),
  }) {
    return StoragePolicy(
      id: id == const $CopyWithPlaceholder()
          ? _value.id
          // ignore: cast_nullable_to_non_nullable
          : id as String,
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
      evictionPolicy: evictionPolicy == const $CopyWithPlaceholder()
          ? _value.evictionPolicy
          // ignore: cast_nullable_to_non_nullable
          : evictionPolicy as StoragePolicyEvictionPolicyEnum,
      protectAuthProfiles: protectAuthProfiles == const $CopyWithPlaceholder()
          ? _value.protectAuthProfiles
          // ignore: cast_nullable_to_non_nullable
          : protectAuthProfiles as bool,
      updatedAt: updatedAt == const $CopyWithPlaceholder()
          ? _value.updatedAt
          // ignore: cast_nullable_to_non_nullable
          : updatedAt as DateTime,
    );
  }
}

extension $StoragePolicyCopyWith on StoragePolicy {
  /// Returns a callable class that can be used as follows: `instanceOfStoragePolicy.copyWith(...)` or like so:`instanceOfStoragePolicy.copyWith.fieldName(...)`.
  // ignore: library_private_types_in_public_api
  _$StoragePolicyCWProxy get copyWith => _$StoragePolicyCWProxyImpl(this);
}

// **************************************************************************
// JsonSerializableGenerator
// **************************************************************************

StoragePolicy _$StoragePolicyFromJson(Map<String, dynamic> json) =>
    $checkedCreate(
      'StoragePolicy',
      json,
      ($checkedConvert) {
        $checkKeys(
          json,
          requiredKeys: const [
            'id',
            'device_id',
            'default_tier',
            'cache_cap_bytes',
            'eviction_policy',
            'protect_auth_profiles',
            'updated_at',
          ],
        );
        final val = StoragePolicy(
          id: $checkedConvert('id', (v) => v as String),
          deviceId: $checkedConvert('device_id', (v) => v as String),
          defaultTier: $checkedConvert(
            'default_tier',
            (v) => $enumDecode(_$StorageTierEnumMap, v),
          ),
          cacheCapBytes: $checkedConvert(
            'cache_cap_bytes',
            (v) => (v as num).toInt(),
          ),
          evictionPolicy: $checkedConvert(
            'eviction_policy',
            (v) => $enumDecode(_$StoragePolicyEvictionPolicyEnumEnumMap, v),
          ),
          protectAuthProfiles: $checkedConvert(
            'protect_auth_profiles',
            (v) => v as bool,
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
        'evictionPolicy': 'eviction_policy',
        'protectAuthProfiles': 'protect_auth_profiles',
        'updatedAt': 'updated_at',
      },
    );

Map<String, dynamic> _$StoragePolicyToJson(StoragePolicy instance) =>
    <String, dynamic>{
      'id': instance.id,
      'device_id': instance.deviceId,
      'default_tier': _$StorageTierEnumMap[instance.defaultTier]!,
      'cache_cap_bytes': instance.cacheCapBytes,
      'eviction_policy':
          _$StoragePolicyEvictionPolicyEnumEnumMap[instance.evictionPolicy]!,
      'protect_auth_profiles': instance.protectAuthProfiles,
      'updated_at': instance.updatedAt.toIso8601String(),
    };

const _$StorageTierEnumMap = {
  StorageTier.cloud: 'cloud',
  StorageTier.host: 'host',
  StorageTier.localCache: 'local_cache',
};

const _$StoragePolicyEvictionPolicyEnumEnumMap = {
  StoragePolicyEvictionPolicyEnum.lruUnpinned: 'lru_unpinned',
};
