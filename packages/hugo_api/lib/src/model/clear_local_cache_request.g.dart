// GENERATED CODE - DO NOT MODIFY BY HAND

part of 'clear_local_cache_request.dart';

// **************************************************************************
// CopyWithGenerator
// **************************************************************************

abstract class _$ClearLocalCacheRequestCWProxy {
  ClearLocalCacheRequest deviceId(String? deviceId);

  ClearLocalCacheRequest categories(List<String>? categories);

  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `ClearLocalCacheRequest(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// ClearLocalCacheRequest(...).copyWith(id: 12, name: "My name")
  /// ````
  ClearLocalCacheRequest call({String? deviceId, List<String>? categories});
}

/// Proxy class for `copyWith` functionality. This is a callable class and can be used as follows: `instanceOfClearLocalCacheRequest.copyWith(...)`. Additionally contains functions for specific fields e.g. `instanceOfClearLocalCacheRequest.copyWith.fieldName(...)`
class _$ClearLocalCacheRequestCWProxyImpl
    implements _$ClearLocalCacheRequestCWProxy {
  const _$ClearLocalCacheRequestCWProxyImpl(this._value);

  final ClearLocalCacheRequest _value;

  @override
  ClearLocalCacheRequest deviceId(String? deviceId) => this(deviceId: deviceId);

  @override
  ClearLocalCacheRequest categories(List<String>? categories) =>
      this(categories: categories);

  @override
  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `ClearLocalCacheRequest(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// ClearLocalCacheRequest(...).copyWith(id: 12, name: "My name")
  /// ````
  ClearLocalCacheRequest call({
    Object? deviceId = const $CopyWithPlaceholder(),
    Object? categories = const $CopyWithPlaceholder(),
  }) {
    return ClearLocalCacheRequest(
      deviceId: deviceId == const $CopyWithPlaceholder()
          ? _value.deviceId
          // ignore: cast_nullable_to_non_nullable
          : deviceId as String?,
      categories: categories == const $CopyWithPlaceholder()
          ? _value.categories
          // ignore: cast_nullable_to_non_nullable
          : categories as List<String>?,
    );
  }
}

extension $ClearLocalCacheRequestCopyWith on ClearLocalCacheRequest {
  /// Returns a callable class that can be used as follows: `instanceOfClearLocalCacheRequest.copyWith(...)` or like so:`instanceOfClearLocalCacheRequest.copyWith.fieldName(...)`.
  // ignore: library_private_types_in_public_api
  _$ClearLocalCacheRequestCWProxy get copyWith =>
      _$ClearLocalCacheRequestCWProxyImpl(this);
}

// **************************************************************************
// JsonSerializableGenerator
// **************************************************************************

ClearLocalCacheRequest _$ClearLocalCacheRequestFromJson(
  Map<String, dynamic> json,
) => $checkedCreate('ClearLocalCacheRequest', json, ($checkedConvert) {
  final val = ClearLocalCacheRequest(
    deviceId: $checkedConvert('device_id', (v) => v as String?),
    categories: $checkedConvert(
      'categories',
      (v) => (v as List<dynamic>?)?.map((e) => e as String).toList(),
    ),
  );
  return val;
}, fieldKeyMap: const {'deviceId': 'device_id'});

Map<String, dynamic> _$ClearLocalCacheRequestToJson(
  ClearLocalCacheRequest instance,
) => <String, dynamic>{
  'device_id': ?instance.deviceId,
  'categories': ?instance.categories,
};
