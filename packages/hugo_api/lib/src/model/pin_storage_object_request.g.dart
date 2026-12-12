// GENERATED CODE - DO NOT MODIFY BY HAND

part of 'pin_storage_object_request.dart';

// **************************************************************************
// CopyWithGenerator
// **************************************************************************

abstract class _$PinStorageObjectRequestCWProxy {
  PinStorageObjectRequest deviceId(String? deviceId);

  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `PinStorageObjectRequest(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// PinStorageObjectRequest(...).copyWith(id: 12, name: "My name")
  /// ````
  PinStorageObjectRequest call({String? deviceId});
}

/// Proxy class for `copyWith` functionality. This is a callable class and can be used as follows: `instanceOfPinStorageObjectRequest.copyWith(...)`. Additionally contains functions for specific fields e.g. `instanceOfPinStorageObjectRequest.copyWith.fieldName(...)`
class _$PinStorageObjectRequestCWProxyImpl
    implements _$PinStorageObjectRequestCWProxy {
  const _$PinStorageObjectRequestCWProxyImpl(this._value);

  final PinStorageObjectRequest _value;

  @override
  PinStorageObjectRequest deviceId(String? deviceId) =>
      this(deviceId: deviceId);

  @override
  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `PinStorageObjectRequest(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// PinStorageObjectRequest(...).copyWith(id: 12, name: "My name")
  /// ````
  PinStorageObjectRequest call({
    Object? deviceId = const $CopyWithPlaceholder(),
  }) {
    return PinStorageObjectRequest(
      deviceId: deviceId == const $CopyWithPlaceholder()
          ? _value.deviceId
          // ignore: cast_nullable_to_non_nullable
          : deviceId as String?,
    );
  }
}

extension $PinStorageObjectRequestCopyWith on PinStorageObjectRequest {
  /// Returns a callable class that can be used as follows: `instanceOfPinStorageObjectRequest.copyWith(...)` or like so:`instanceOfPinStorageObjectRequest.copyWith.fieldName(...)`.
  // ignore: library_private_types_in_public_api
  _$PinStorageObjectRequestCWProxy get copyWith =>
      _$PinStorageObjectRequestCWProxyImpl(this);
}

// **************************************************************************
// JsonSerializableGenerator
// **************************************************************************

PinStorageObjectRequest _$PinStorageObjectRequestFromJson(
  Map<String, dynamic> json,
) => $checkedCreate('PinStorageObjectRequest', json, ($checkedConvert) {
  final val = PinStorageObjectRequest(
    deviceId: $checkedConvert('device_id', (v) => v as String?),
  );
  return val;
}, fieldKeyMap: const {'deviceId': 'device_id'});

Map<String, dynamic> _$PinStorageObjectRequestToJson(
  PinStorageObjectRequest instance,
) => <String, dynamic>{'device_id': ?instance.deviceId};
