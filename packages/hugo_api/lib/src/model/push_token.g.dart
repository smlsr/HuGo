// GENERATED CODE - DO NOT MODIFY BY HAND

part of 'push_token.dart';

// **************************************************************************
// CopyWithGenerator
// **************************************************************************

abstract class _$PushTokenCWProxy {
  PushToken id(String id);

  PushToken userId(String userId);

  PushToken platform(PushTokenPlatformEnum platform);

  PushToken createdAt(DateTime createdAt);

  PushToken endpointKind(NotificationEndpointKind? endpointKind);

  PushToken deviceId(String? deviceId);

  PushToken deviceName(String? deviceName);

  PushToken notificationsEnabled(bool? notificationsEnabled);

  PushToken appVersion(String? appVersion);

  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `PushToken(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// PushToken(...).copyWith(id: 12, name: "My name")
  /// ````
  PushToken call({
    String id,
    String userId,
    PushTokenPlatformEnum platform,
    DateTime createdAt,
    NotificationEndpointKind? endpointKind,
    String? deviceId,
    String? deviceName,
    bool? notificationsEnabled,
    String? appVersion,
  });
}

/// Proxy class for `copyWith` functionality. This is a callable class and can be used as follows: `instanceOfPushToken.copyWith(...)`. Additionally contains functions for specific fields e.g. `instanceOfPushToken.copyWith.fieldName(...)`
class _$PushTokenCWProxyImpl implements _$PushTokenCWProxy {
  const _$PushTokenCWProxyImpl(this._value);

  final PushToken _value;

  @override
  PushToken id(String id) => this(id: id);

  @override
  PushToken userId(String userId) => this(userId: userId);

  @override
  PushToken platform(PushTokenPlatformEnum platform) =>
      this(platform: platform);

  @override
  PushToken createdAt(DateTime createdAt) => this(createdAt: createdAt);

  @override
  PushToken endpointKind(NotificationEndpointKind? endpointKind) =>
      this(endpointKind: endpointKind);

  @override
  PushToken deviceId(String? deviceId) => this(deviceId: deviceId);

  @override
  PushToken deviceName(String? deviceName) => this(deviceName: deviceName);

  @override
  PushToken notificationsEnabled(bool? notificationsEnabled) =>
      this(notificationsEnabled: notificationsEnabled);

  @override
  PushToken appVersion(String? appVersion) => this(appVersion: appVersion);

  @override
  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `PushToken(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// PushToken(...).copyWith(id: 12, name: "My name")
  /// ````
  PushToken call({
    Object? id = const $CopyWithPlaceholder(),
    Object? userId = const $CopyWithPlaceholder(),
    Object? platform = const $CopyWithPlaceholder(),
    Object? createdAt = const $CopyWithPlaceholder(),
    Object? endpointKind = const $CopyWithPlaceholder(),
    Object? deviceId = const $CopyWithPlaceholder(),
    Object? deviceName = const $CopyWithPlaceholder(),
    Object? notificationsEnabled = const $CopyWithPlaceholder(),
    Object? appVersion = const $CopyWithPlaceholder(),
  }) {
    return PushToken(
      id: id == const $CopyWithPlaceholder()
          ? _value.id
          // ignore: cast_nullable_to_non_nullable
          : id as String,
      userId: userId == const $CopyWithPlaceholder()
          ? _value.userId
          // ignore: cast_nullable_to_non_nullable
          : userId as String,
      platform: platform == const $CopyWithPlaceholder()
          ? _value.platform
          // ignore: cast_nullable_to_non_nullable
          : platform as PushTokenPlatformEnum,
      createdAt: createdAt == const $CopyWithPlaceholder()
          ? _value.createdAt
          // ignore: cast_nullable_to_non_nullable
          : createdAt as DateTime,
      endpointKind: endpointKind == const $CopyWithPlaceholder()
          ? _value.endpointKind
          // ignore: cast_nullable_to_non_nullable
          : endpointKind as NotificationEndpointKind?,
      deviceId: deviceId == const $CopyWithPlaceholder()
          ? _value.deviceId
          // ignore: cast_nullable_to_non_nullable
          : deviceId as String?,
      deviceName: deviceName == const $CopyWithPlaceholder()
          ? _value.deviceName
          // ignore: cast_nullable_to_non_nullable
          : deviceName as String?,
      notificationsEnabled: notificationsEnabled == const $CopyWithPlaceholder()
          ? _value.notificationsEnabled
          // ignore: cast_nullable_to_non_nullable
          : notificationsEnabled as bool?,
      appVersion: appVersion == const $CopyWithPlaceholder()
          ? _value.appVersion
          // ignore: cast_nullable_to_non_nullable
          : appVersion as String?,
    );
  }
}

extension $PushTokenCopyWith on PushToken {
  /// Returns a callable class that can be used as follows: `instanceOfPushToken.copyWith(...)` or like so:`instanceOfPushToken.copyWith.fieldName(...)`.
  // ignore: library_private_types_in_public_api
  _$PushTokenCWProxy get copyWith => _$PushTokenCWProxyImpl(this);
}

// **************************************************************************
// JsonSerializableGenerator
// **************************************************************************

PushToken _$PushTokenFromJson(Map<String, dynamic> json) => $checkedCreate(
  'PushToken',
  json,
  ($checkedConvert) {
    $checkKeys(
      json,
      requiredKeys: const ['id', 'user_id', 'platform', 'created_at'],
    );
    final val = PushToken(
      id: $checkedConvert('id', (v) => v as String),
      userId: $checkedConvert('user_id', (v) => v as String),
      platform: $checkedConvert(
        'platform',
        (v) => $enumDecode(_$PushTokenPlatformEnumEnumMap, v),
      ),
      createdAt: $checkedConvert(
        'created_at',
        (v) => DateTime.parse(v as String),
      ),
      endpointKind: $checkedConvert(
        'endpoint_kind',
        (v) => $enumDecodeNullable(_$NotificationEndpointKindEnumMap, v),
      ),
      deviceId: $checkedConvert('device_id', (v) => v as String?),
      deviceName: $checkedConvert('device_name', (v) => v as String?),
      notificationsEnabled: $checkedConvert(
        'notifications_enabled',
        (v) => v as bool?,
      ),
      appVersion: $checkedConvert('app_version', (v) => v as String?),
    );
    return val;
  },
  fieldKeyMap: const {
    'userId': 'user_id',
    'createdAt': 'created_at',
    'endpointKind': 'endpoint_kind',
    'deviceId': 'device_id',
    'deviceName': 'device_name',
    'notificationsEnabled': 'notifications_enabled',
    'appVersion': 'app_version',
  },
);

Map<String, dynamic> _$PushTokenToJson(PushToken instance) => <String, dynamic>{
  'id': instance.id,
  'user_id': instance.userId,
  'platform': _$PushTokenPlatformEnumEnumMap[instance.platform]!,
  'created_at': instance.createdAt.toIso8601String(),
  'endpoint_kind': ?_$NotificationEndpointKindEnumMap[instance.endpointKind],
  'device_id': ?instance.deviceId,
  'device_name': ?instance.deviceName,
  'notifications_enabled': ?instance.notificationsEnabled,
  'app_version': ?instance.appVersion,
};

const _$PushTokenPlatformEnumEnumMap = {
  PushTokenPlatformEnum.apns: 'apns',
  PushTokenPlatformEnum.fcm: 'fcm',
  PushTokenPlatformEnum.web: 'web',
};

const _$NotificationEndpointKindEnumMap = {
  NotificationEndpointKind.NotificationEndpointKindIos: 'ios',
  NotificationEndpointKind.NotificationEndpointKindMacos: 'macos',
  NotificationEndpointKind.NotificationEndpointKindWindows: 'windows',
  NotificationEndpointKind.NotificationEndpointKindAndroid: 'android',
  NotificationEndpointKind.NotificationEndpointKindWeb: 'web',
  NotificationEndpointKind.NotificationEndpointKindCompanion: 'companion',
};
