// GENERATED CODE - DO NOT MODIFY BY HAND

part of 'clear_local_cache_result.dart';

// **************************************************************************
// CopyWithGenerator
// **************************************************************************

abstract class _$ClearLocalCacheResultCWProxy {
  ClearLocalCacheResult deviceId(String deviceId);

  ClearLocalCacheResult evictedCount(int evictedCount);

  ClearLocalCacheResult freedBytes(int freedBytes);

  ClearLocalCacheResult remainingBytes(int remainingBytes);

  ClearLocalCacheResult skippedPinned(int skippedPinned);

  ClearLocalCacheResult skippedUnsynced(int skippedUnsynced);

  ClearLocalCacheResult protectedAuthProfilesKept(
    bool protectedAuthProfilesKept,
  );

  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `ClearLocalCacheResult(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// ClearLocalCacheResult(...).copyWith(id: 12, name: "My name")
  /// ````
  ClearLocalCacheResult call({
    String deviceId,
    int evictedCount,
    int freedBytes,
    int remainingBytes,
    int skippedPinned,
    int skippedUnsynced,
    bool protectedAuthProfilesKept,
  });
}

/// Proxy class for `copyWith` functionality. This is a callable class and can be used as follows: `instanceOfClearLocalCacheResult.copyWith(...)`. Additionally contains functions for specific fields e.g. `instanceOfClearLocalCacheResult.copyWith.fieldName(...)`
class _$ClearLocalCacheResultCWProxyImpl
    implements _$ClearLocalCacheResultCWProxy {
  const _$ClearLocalCacheResultCWProxyImpl(this._value);

  final ClearLocalCacheResult _value;

  @override
  ClearLocalCacheResult deviceId(String deviceId) => this(deviceId: deviceId);

  @override
  ClearLocalCacheResult evictedCount(int evictedCount) =>
      this(evictedCount: evictedCount);

  @override
  ClearLocalCacheResult freedBytes(int freedBytes) =>
      this(freedBytes: freedBytes);

  @override
  ClearLocalCacheResult remainingBytes(int remainingBytes) =>
      this(remainingBytes: remainingBytes);

  @override
  ClearLocalCacheResult skippedPinned(int skippedPinned) =>
      this(skippedPinned: skippedPinned);

  @override
  ClearLocalCacheResult skippedUnsynced(int skippedUnsynced) =>
      this(skippedUnsynced: skippedUnsynced);

  @override
  ClearLocalCacheResult protectedAuthProfilesKept(
    bool protectedAuthProfilesKept,
  ) => this(protectedAuthProfilesKept: protectedAuthProfilesKept);

  @override
  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `ClearLocalCacheResult(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// ClearLocalCacheResult(...).copyWith(id: 12, name: "My name")
  /// ````
  ClearLocalCacheResult call({
    Object? deviceId = const $CopyWithPlaceholder(),
    Object? evictedCount = const $CopyWithPlaceholder(),
    Object? freedBytes = const $CopyWithPlaceholder(),
    Object? remainingBytes = const $CopyWithPlaceholder(),
    Object? skippedPinned = const $CopyWithPlaceholder(),
    Object? skippedUnsynced = const $CopyWithPlaceholder(),
    Object? protectedAuthProfilesKept = const $CopyWithPlaceholder(),
  }) {
    return ClearLocalCacheResult(
      deviceId: deviceId == const $CopyWithPlaceholder()
          ? _value.deviceId
          // ignore: cast_nullable_to_non_nullable
          : deviceId as String,
      evictedCount: evictedCount == const $CopyWithPlaceholder()
          ? _value.evictedCount
          // ignore: cast_nullable_to_non_nullable
          : evictedCount as int,
      freedBytes: freedBytes == const $CopyWithPlaceholder()
          ? _value.freedBytes
          // ignore: cast_nullable_to_non_nullable
          : freedBytes as int,
      remainingBytes: remainingBytes == const $CopyWithPlaceholder()
          ? _value.remainingBytes
          // ignore: cast_nullable_to_non_nullable
          : remainingBytes as int,
      skippedPinned: skippedPinned == const $CopyWithPlaceholder()
          ? _value.skippedPinned
          // ignore: cast_nullable_to_non_nullable
          : skippedPinned as int,
      skippedUnsynced: skippedUnsynced == const $CopyWithPlaceholder()
          ? _value.skippedUnsynced
          // ignore: cast_nullable_to_non_nullable
          : skippedUnsynced as int,
      protectedAuthProfilesKept:
          protectedAuthProfilesKept == const $CopyWithPlaceholder()
          ? _value.protectedAuthProfilesKept
          // ignore: cast_nullable_to_non_nullable
          : protectedAuthProfilesKept as bool,
    );
  }
}

extension $ClearLocalCacheResultCopyWith on ClearLocalCacheResult {
  /// Returns a callable class that can be used as follows: `instanceOfClearLocalCacheResult.copyWith(...)` or like so:`instanceOfClearLocalCacheResult.copyWith.fieldName(...)`.
  // ignore: library_private_types_in_public_api
  _$ClearLocalCacheResultCWProxy get copyWith =>
      _$ClearLocalCacheResultCWProxyImpl(this);
}

// **************************************************************************
// JsonSerializableGenerator
// **************************************************************************

ClearLocalCacheResult _$ClearLocalCacheResultFromJson(
  Map<String, dynamic> json,
) => $checkedCreate(
  'ClearLocalCacheResult',
  json,
  ($checkedConvert) {
    $checkKeys(
      json,
      requiredKeys: const [
        'device_id',
        'evicted_count',
        'freed_bytes',
        'remaining_bytes',
        'skipped_pinned',
        'skipped_unsynced',
        'protected_auth_profiles_kept',
      ],
    );
    final val = ClearLocalCacheResult(
      deviceId: $checkedConvert('device_id', (v) => v as String),
      evictedCount: $checkedConvert('evicted_count', (v) => (v as num).toInt()),
      freedBytes: $checkedConvert('freed_bytes', (v) => (v as num).toInt()),
      remainingBytes: $checkedConvert(
        'remaining_bytes',
        (v) => (v as num).toInt(),
      ),
      skippedPinned: $checkedConvert(
        'skipped_pinned',
        (v) => (v as num).toInt(),
      ),
      skippedUnsynced: $checkedConvert(
        'skipped_unsynced',
        (v) => (v as num).toInt(),
      ),
      protectedAuthProfilesKept: $checkedConvert(
        'protected_auth_profiles_kept',
        (v) => v as bool,
      ),
    );
    return val;
  },
  fieldKeyMap: const {
    'deviceId': 'device_id',
    'evictedCount': 'evicted_count',
    'freedBytes': 'freed_bytes',
    'remainingBytes': 'remaining_bytes',
    'skippedPinned': 'skipped_pinned',
    'skippedUnsynced': 'skipped_unsynced',
    'protectedAuthProfilesKept': 'protected_auth_profiles_kept',
  },
);

Map<String, dynamic> _$ClearLocalCacheResultToJson(
  ClearLocalCacheResult instance,
) => <String, dynamic>{
  'device_id': instance.deviceId,
  'evicted_count': instance.evictedCount,
  'freed_bytes': instance.freedBytes,
  'remaining_bytes': instance.remainingBytes,
  'skipped_pinned': instance.skippedPinned,
  'skipped_unsynced': instance.skippedUnsynced,
  'protected_auth_profiles_kept': instance.protectedAuthProfilesKept,
};
