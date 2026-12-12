// GENERATED CODE - DO NOT MODIFY BY HAND

part of 'register_push_token_request.dart';

// **************************************************************************
// CopyWithGenerator
// **************************************************************************

abstract class _$RegisterPushTokenRequestCWProxy {
  RegisterPushTokenRequest platform(String? platform);

  RegisterPushTokenRequest token(String? token);

  RegisterPushTokenRequest deviceId(String? deviceId);

  RegisterPushTokenRequest endpointKind(NotificationEndpointKind? endpointKind);

  RegisterPushTokenRequest deviceName(String? deviceName);

  RegisterPushTokenRequest appVersion(String? appVersion);

  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `RegisterPushTokenRequest(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// RegisterPushTokenRequest(...).copyWith(id: 12, name: "My name")
  /// ````
  RegisterPushTokenRequest call({
    String? platform,
    String? token,
    String? deviceId,
    NotificationEndpointKind? endpointKind,
    String? deviceName,
    String? appVersion,
  });
}

/// Proxy class for `copyWith` functionality. This is a callable class and can be used as follows: `instanceOfRegisterPushTokenRequest.copyWith(...)`. Additionally contains functions for specific fields e.g. `instanceOfRegisterPushTokenRequest.copyWith.fieldName(...)`
class _$RegisterPushTokenRequestCWProxyImpl
    implements _$RegisterPushTokenRequestCWProxy {
  const _$RegisterPushTokenRequestCWProxyImpl(this._value);

  final RegisterPushTokenRequest _value;

  @override
  RegisterPushTokenRequest platform(String? platform) =>
      this(platform: platform);

  @override
  RegisterPushTokenRequest token(String? token) => this(token: token);

  @override
  RegisterPushTokenRequest deviceId(String? deviceId) =>
      this(deviceId: deviceId);

  @override
  RegisterPushTokenRequest endpointKind(
    NotificationEndpointKind? endpointKind,
  ) => this(endpointKind: endpointKind);

  @override
  RegisterPushTokenRequest deviceName(String? deviceName) =>
      this(deviceName: deviceName);

  @override
  RegisterPushTokenRequest appVersion(String? appVersion) =>
      this(appVersion: appVersion);

  @override
  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `RegisterPushTokenRequest(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// RegisterPushTokenRequest(...).copyWith(id: 12, name: "My name")
  /// ````
  RegisterPushTokenRequest call({
    Object? platform = const $CopyWithPlaceholder(),
    Object? token = const $CopyWithPlaceholder(),
    Object? deviceId = const $CopyWithPlaceholder(),
    Object? endpointKind = const $CopyWithPlaceholder(),
    Object? deviceName = const $CopyWithPlaceholder(),
    Object? appVersion = const $CopyWithPlaceholder(),
  }) {
    return RegisterPushTokenRequest(
      platform: platform == const $CopyWithPlaceholder()
          ? _value.platform
          // ignore: cast_nullable_to_non_nullable
          : platform as String?,
      token: token == const $CopyWithPlaceholder()
          ? _value.token
          // ignore: cast_nullable_to_non_nullable
          : token as String?,
      deviceId: deviceId == const $CopyWithPlaceholder()
          ? _value.deviceId
          // ignore: cast_nullable_to_non_nullable
          : deviceId as String?,
      endpointKind: endpointKind == const $CopyWithPlaceholder()
          ? _value.endpointKind
          // ignore: cast_nullable_to_non_nullable
          : endpointKind as NotificationEndpointKind?,
      deviceName: deviceName == const $CopyWithPlaceholder()
          ? _value.deviceName
          // ignore: cast_nullable_to_non_nullable
          : deviceName as String?,
      appVersion: appVersion == const $CopyWithPlaceholder()
          ? _value.appVersion
          // ignore: cast_nullable_to_non_nullable
          : appVersion as String?,
    );
  }
}

extension $RegisterPushTokenRequestCopyWith on RegisterPushTokenRequest {
  /// Returns a callable class that can be used as follows: `instanceOfRegisterPushTokenRequest.copyWith(...)` or like so:`instanceOfRegisterPushTokenRequest.copyWith.fieldName(...)`.
  // ignore: library_private_types_in_public_api
  _$RegisterPushTokenRequestCWProxy get copyWith =>
      _$RegisterPushTokenRequestCWProxyImpl(this);
}

// **************************************************************************
// JsonSerializableGenerator
// **************************************************************************

RegisterPushTokenRequest _$RegisterPushTokenRequestFromJson(
  Map<String, dynamic> json,
) => $checkedCreate(
  'RegisterPushTokenRequest',
  json,
  ($checkedConvert) {
    final val = RegisterPushTokenRequest(
      platform: $checkedConvert('platform', (v) => v as String?),
      token: $checkedConvert('token', (v) => v as String?),
      deviceId: $checkedConvert('device_id', (v) => v as String?),
      endpointKind: $checkedConvert(
        'endpoint_kind',
        (v) => $enumDecodeNullable(_$NotificationEndpointKindEnumMap, v),
      ),
      deviceName: $checkedConvert('device_name', (v) => v as String?),
      appVersion: $checkedConvert('app_version', (v) => v as String?),
    );
    return val;
  },
  fieldKeyMap: const {
    'deviceId': 'device_id',
    'endpointKind': 'endpoint_kind',
    'deviceName': 'device_name',
    'appVersion': 'app_version',
  },
);

Map<String, dynamic> _$RegisterPushTokenRequestToJson(
  RegisterPushTokenRequest instance,
) => <String, dynamic>{
  'platform': ?instance.platform,
  'token': ?instance.token,
  'device_id': ?instance.deviceId,
  'endpoint_kind': ?_$NotificationEndpointKindEnumMap[instance.endpointKind],
  'device_name': ?instance.deviceName,
  'app_version': ?instance.appVersion,
};

const _$NotificationEndpointKindEnumMap = {
  NotificationEndpointKind.NotificationEndpointKindIos: 'ios',
  NotificationEndpointKind.NotificationEndpointKindMacos: 'macos',
  NotificationEndpointKind.NotificationEndpointKindWindows: 'windows',
  NotificationEndpointKind.NotificationEndpointKindAndroid: 'android',
  NotificationEndpointKind.NotificationEndpointKindWeb: 'web',
  NotificationEndpointKind.NotificationEndpointKindCompanion: 'companion',
};
