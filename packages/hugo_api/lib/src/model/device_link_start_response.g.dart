// GENERATED CODE - DO NOT MODIFY BY HAND

part of 'device_link_start_response.dart';

// **************************************************************************
// CopyWithGenerator
// **************************************************************************

abstract class _$DeviceLinkStartResponseCWProxy {
  DeviceLinkStartResponse deviceCode(String deviceCode);

  DeviceLinkStartResponse userCode(String userCode);

  DeviceLinkStartResponse verificationUrl(String verificationUrl);

  DeviceLinkStartResponse expiresAt(DateTime expiresAt);

  DeviceLinkStartResponse expiresIn(int expiresIn);

  DeviceLinkStartResponse intervalSeconds(int intervalSeconds);

  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `DeviceLinkStartResponse(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// DeviceLinkStartResponse(...).copyWith(id: 12, name: "My name")
  /// ````
  DeviceLinkStartResponse call({
    String deviceCode,
    String userCode,
    String verificationUrl,
    DateTime expiresAt,
    int expiresIn,
    int intervalSeconds,
  });
}

/// Proxy class for `copyWith` functionality. This is a callable class and can be used as follows: `instanceOfDeviceLinkStartResponse.copyWith(...)`. Additionally contains functions for specific fields e.g. `instanceOfDeviceLinkStartResponse.copyWith.fieldName(...)`
class _$DeviceLinkStartResponseCWProxyImpl
    implements _$DeviceLinkStartResponseCWProxy {
  const _$DeviceLinkStartResponseCWProxyImpl(this._value);

  final DeviceLinkStartResponse _value;

  @override
  DeviceLinkStartResponse deviceCode(String deviceCode) =>
      this(deviceCode: deviceCode);

  @override
  DeviceLinkStartResponse userCode(String userCode) => this(userCode: userCode);

  @override
  DeviceLinkStartResponse verificationUrl(String verificationUrl) =>
      this(verificationUrl: verificationUrl);

  @override
  DeviceLinkStartResponse expiresAt(DateTime expiresAt) =>
      this(expiresAt: expiresAt);

  @override
  DeviceLinkStartResponse expiresIn(int expiresIn) =>
      this(expiresIn: expiresIn);

  @override
  DeviceLinkStartResponse intervalSeconds(int intervalSeconds) =>
      this(intervalSeconds: intervalSeconds);

  @override
  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `DeviceLinkStartResponse(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// DeviceLinkStartResponse(...).copyWith(id: 12, name: "My name")
  /// ````
  DeviceLinkStartResponse call({
    Object? deviceCode = const $CopyWithPlaceholder(),
    Object? userCode = const $CopyWithPlaceholder(),
    Object? verificationUrl = const $CopyWithPlaceholder(),
    Object? expiresAt = const $CopyWithPlaceholder(),
    Object? expiresIn = const $CopyWithPlaceholder(),
    Object? intervalSeconds = const $CopyWithPlaceholder(),
  }) {
    return DeviceLinkStartResponse(
      deviceCode: deviceCode == const $CopyWithPlaceholder()
          ? _value.deviceCode
          // ignore: cast_nullable_to_non_nullable
          : deviceCode as String,
      userCode: userCode == const $CopyWithPlaceholder()
          ? _value.userCode
          // ignore: cast_nullable_to_non_nullable
          : userCode as String,
      verificationUrl: verificationUrl == const $CopyWithPlaceholder()
          ? _value.verificationUrl
          // ignore: cast_nullable_to_non_nullable
          : verificationUrl as String,
      expiresAt: expiresAt == const $CopyWithPlaceholder()
          ? _value.expiresAt
          // ignore: cast_nullable_to_non_nullable
          : expiresAt as DateTime,
      expiresIn: expiresIn == const $CopyWithPlaceholder()
          ? _value.expiresIn
          // ignore: cast_nullable_to_non_nullable
          : expiresIn as int,
      intervalSeconds: intervalSeconds == const $CopyWithPlaceholder()
          ? _value.intervalSeconds
          // ignore: cast_nullable_to_non_nullable
          : intervalSeconds as int,
    );
  }
}

extension $DeviceLinkStartResponseCopyWith on DeviceLinkStartResponse {
  /// Returns a callable class that can be used as follows: `instanceOfDeviceLinkStartResponse.copyWith(...)` or like so:`instanceOfDeviceLinkStartResponse.copyWith.fieldName(...)`.
  // ignore: library_private_types_in_public_api
  _$DeviceLinkStartResponseCWProxy get copyWith =>
      _$DeviceLinkStartResponseCWProxyImpl(this);
}

// **************************************************************************
// JsonSerializableGenerator
// **************************************************************************

DeviceLinkStartResponse _$DeviceLinkStartResponseFromJson(
  Map<String, dynamic> json,
) => $checkedCreate(
  'DeviceLinkStartResponse',
  json,
  ($checkedConvert) {
    $checkKeys(
      json,
      requiredKeys: const [
        'device_code',
        'user_code',
        'verification_url',
        'expires_at',
        'expires_in',
        'interval_seconds',
      ],
    );
    final val = DeviceLinkStartResponse(
      deviceCode: $checkedConvert('device_code', (v) => v as String),
      userCode: $checkedConvert('user_code', (v) => v as String),
      verificationUrl: $checkedConvert('verification_url', (v) => v as String),
      expiresAt: $checkedConvert(
        'expires_at',
        (v) => DateTime.parse(v as String),
      ),
      expiresIn: $checkedConvert('expires_in', (v) => (v as num).toInt()),
      intervalSeconds: $checkedConvert(
        'interval_seconds',
        (v) => (v as num).toInt(),
      ),
    );
    return val;
  },
  fieldKeyMap: const {
    'deviceCode': 'device_code',
    'userCode': 'user_code',
    'verificationUrl': 'verification_url',
    'expiresAt': 'expires_at',
    'expiresIn': 'expires_in',
    'intervalSeconds': 'interval_seconds',
  },
);

Map<String, dynamic> _$DeviceLinkStartResponseToJson(
  DeviceLinkStartResponse instance,
) => <String, dynamic>{
  'device_code': instance.deviceCode,
  'user_code': instance.userCode,
  'verification_url': instance.verificationUrl,
  'expires_at': instance.expiresAt.toIso8601String(),
  'expires_in': instance.expiresIn,
  'interval_seconds': instance.intervalSeconds,
};
