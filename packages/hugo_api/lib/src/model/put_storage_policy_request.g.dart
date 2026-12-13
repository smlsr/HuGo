// GENERATED CODE - DO NOT MODIFY BY HAND

part of 'put_storage_policy_request.dart';

// **************************************************************************
// CopyWithGenerator
// **************************************************************************

abstract class _$PutStoragePolicyRequestCWProxy {
  PutStoragePolicyRequest deviceId(String deviceId);

  PutStoragePolicyRequest defaultTier(StorageTier? defaultTier);

  PutStoragePolicyRequest cacheCapBytes(int cacheCapBytes);

  PutStoragePolicyRequest evictionPolicy(
    PutStoragePolicyRequestEvictionPolicyEnum? evictionPolicy,
  );

  PutStoragePolicyRequest protectAuthProfiles(bool? protectAuthProfiles);

  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `PutStoragePolicyRequest(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// PutStoragePolicyRequest(...).copyWith(id: 12, name: "My name")
  /// ````
  PutStoragePolicyRequest call({
    String deviceId,
    StorageTier? defaultTier,
    int cacheCapBytes,
    PutStoragePolicyRequestEvictionPolicyEnum? evictionPolicy,
    bool? protectAuthProfiles,
  });
}

/// Proxy class for `copyWith` functionality. This is a callable class and can be used as follows: `instanceOfPutStoragePolicyRequest.copyWith(...)`. Additionally contains functions for specific fields e.g. `instanceOfPutStoragePolicyRequest.copyWith.fieldName(...)`
class _$PutStoragePolicyRequestCWProxyImpl
    implements _$PutStoragePolicyRequestCWProxy {
  const _$PutStoragePolicyRequestCWProxyImpl(this._value);

  final PutStoragePolicyRequest _value;

  @override
  PutStoragePolicyRequest deviceId(String deviceId) => this(deviceId: deviceId);

  @override
  PutStoragePolicyRequest defaultTier(StorageTier? defaultTier) =>
      this(defaultTier: defaultTier);

  @override
  PutStoragePolicyRequest cacheCapBytes(int cacheCapBytes) =>
      this(cacheCapBytes: cacheCapBytes);

  @override
  PutStoragePolicyRequest evictionPolicy(
    PutStoragePolicyRequestEvictionPolicyEnum? evictionPolicy,
  ) => this(evictionPolicy: evictionPolicy);

  @override
  PutStoragePolicyRequest protectAuthProfiles(bool? protectAuthProfiles) =>
      this(protectAuthProfiles: protectAuthProfiles);

  @override
  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `PutStoragePolicyRequest(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// PutStoragePolicyRequest(...).copyWith(id: 12, name: "My name")
  /// ````
  PutStoragePolicyRequest call({
    Object? deviceId = const $CopyWithPlaceholder(),
    Object? defaultTier = const $CopyWithPlaceholder(),
    Object? cacheCapBytes = const $CopyWithPlaceholder(),
    Object? evictionPolicy = const $CopyWithPlaceholder(),
    Object? protectAuthProfiles = const $CopyWithPlaceholder(),
  }) {
    return PutStoragePolicyRequest(
      deviceId: deviceId == const $CopyWithPlaceholder()
          ? _value.deviceId
          // ignore: cast_nullable_to_non_nullable
          : deviceId as String,
      defaultTier: defaultTier == const $CopyWithPlaceholder()
          ? _value.defaultTier
          // ignore: cast_nullable_to_non_nullable
          : defaultTier as StorageTier?,
      cacheCapBytes: cacheCapBytes == const $CopyWithPlaceholder()
          ? _value.cacheCapBytes
          // ignore: cast_nullable_to_non_nullable
          : cacheCapBytes as int,
      evictionPolicy: evictionPolicy == const $CopyWithPlaceholder()
          ? _value.evictionPolicy
          // ignore: cast_nullable_to_non_nullable
          : evictionPolicy as PutStoragePolicyRequestEvictionPolicyEnum?,
      protectAuthProfiles: protectAuthProfiles == const $CopyWithPlaceholder()
          ? _value.protectAuthProfiles
          // ignore: cast_nullable_to_non_nullable
          : protectAuthProfiles as bool?,
    );
  }
}

extension $PutStoragePolicyRequestCopyWith on PutStoragePolicyRequest {
  /// Returns a callable class that can be used as follows: `instanceOfPutStoragePolicyRequest.copyWith(...)` or like so:`instanceOfPutStoragePolicyRequest.copyWith.fieldName(...)`.
  // ignore: library_private_types_in_public_api
  _$PutStoragePolicyRequestCWProxy get copyWith =>
      _$PutStoragePolicyRequestCWProxyImpl(this);
}

// **************************************************************************
// JsonSerializableGenerator
// **************************************************************************

PutStoragePolicyRequest _$PutStoragePolicyRequestFromJson(
  Map<String, dynamic> json,
) => $checkedCreate(
  'PutStoragePolicyRequest',
  json,
  ($checkedConvert) {
    $checkKeys(json, requiredKeys: const ['device_id', 'cache_cap_bytes']);
    final val = PutStoragePolicyRequest(
      deviceId: $checkedConvert('device_id', (v) => v as String),
      defaultTier: $checkedConvert(
        'default_tier',
        (v) => $enumDecodeNullable(_$StorageTierEnumMap, v),
      ),
      cacheCapBytes: $checkedConvert(
        'cache_cap_bytes',
        (v) => (v as num).toInt(),
      ),
      evictionPolicy: $checkedConvert(
        'eviction_policy',
        (v) => $enumDecodeNullable(
          _$PutStoragePolicyRequestEvictionPolicyEnumEnumMap,
          v,
        ),
      ),
      protectAuthProfiles: $checkedConvert(
        'protect_auth_profiles',
        (v) => v as bool?,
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
  },
);

Map<String, dynamic> _$PutStoragePolicyRequestToJson(
  PutStoragePolicyRequest instance,
) => <String, dynamic>{
  'device_id': instance.deviceId,
  'default_tier': ?_$StorageTierEnumMap[instance.defaultTier],
  'cache_cap_bytes': instance.cacheCapBytes,
  'eviction_policy':
      ?_$PutStoragePolicyRequestEvictionPolicyEnumEnumMap[instance
          .evictionPolicy],
  'protect_auth_profiles': ?instance.protectAuthProfiles,
};

const _$StorageTierEnumMap = {
  StorageTier.cloud: 'cloud',
  StorageTier.host: 'host',
  StorageTier.localCache: 'local_cache',
};

const _$PutStoragePolicyRequestEvictionPolicyEnumEnumMap = {
  PutStoragePolicyRequestEvictionPolicyEnum.lruUnpinned: 'lru_unpinned',
};
