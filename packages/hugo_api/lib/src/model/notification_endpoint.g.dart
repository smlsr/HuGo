// GENERATED CODE - DO NOT MODIFY BY HAND

part of 'notification_endpoint.dart';

// **************************************************************************
// CopyWithGenerator
// **************************************************************************

abstract class _$NotificationEndpointCWProxy {
  NotificationEndpoint deviceId(String? deviceId);

  NotificationEndpoint pushTokenId(String? pushTokenId);

  NotificationEndpoint deviceName(String? deviceName);

  NotificationEndpoint endpointKind(NotificationEndpointKind endpointKind);

  NotificationEndpoint eligibleForNotifications(bool eligibleForNotifications);

  NotificationEndpoint pushRegistered(bool pushRegistered);

  NotificationEndpoint appVersion(String? appVersion);

  NotificationEndpoint lastSeenAt(DateTime? lastSeenAt);

  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `NotificationEndpoint(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// NotificationEndpoint(...).copyWith(id: 12, name: "My name")
  /// ````
  NotificationEndpoint call({
    String? deviceId,
    String? pushTokenId,
    String? deviceName,
    NotificationEndpointKind endpointKind,
    bool eligibleForNotifications,
    bool pushRegistered,
    String? appVersion,
    DateTime? lastSeenAt,
  });
}

/// Proxy class for `copyWith` functionality. This is a callable class and can be used as follows: `instanceOfNotificationEndpoint.copyWith(...)`. Additionally contains functions for specific fields e.g. `instanceOfNotificationEndpoint.copyWith.fieldName(...)`
class _$NotificationEndpointCWProxyImpl
    implements _$NotificationEndpointCWProxy {
  const _$NotificationEndpointCWProxyImpl(this._value);

  final NotificationEndpoint _value;

  @override
  NotificationEndpoint deviceId(String? deviceId) => this(deviceId: deviceId);

  @override
  NotificationEndpoint pushTokenId(String? pushTokenId) =>
      this(pushTokenId: pushTokenId);

  @override
  NotificationEndpoint deviceName(String? deviceName) =>
      this(deviceName: deviceName);

  @override
  NotificationEndpoint endpointKind(NotificationEndpointKind endpointKind) =>
      this(endpointKind: endpointKind);

  @override
  NotificationEndpoint eligibleForNotifications(
    bool eligibleForNotifications,
  ) => this(eligibleForNotifications: eligibleForNotifications);

  @override
  NotificationEndpoint pushRegistered(bool pushRegistered) =>
      this(pushRegistered: pushRegistered);

  @override
  NotificationEndpoint appVersion(String? appVersion) =>
      this(appVersion: appVersion);

  @override
  NotificationEndpoint lastSeenAt(DateTime? lastSeenAt) =>
      this(lastSeenAt: lastSeenAt);

  @override
  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `NotificationEndpoint(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// NotificationEndpoint(...).copyWith(id: 12, name: "My name")
  /// ````
  NotificationEndpoint call({
    Object? deviceId = const $CopyWithPlaceholder(),
    Object? pushTokenId = const $CopyWithPlaceholder(),
    Object? deviceName = const $CopyWithPlaceholder(),
    Object? endpointKind = const $CopyWithPlaceholder(),
    Object? eligibleForNotifications = const $CopyWithPlaceholder(),
    Object? pushRegistered = const $CopyWithPlaceholder(),
    Object? appVersion = const $CopyWithPlaceholder(),
    Object? lastSeenAt = const $CopyWithPlaceholder(),
  }) {
    return NotificationEndpoint(
      deviceId: deviceId == const $CopyWithPlaceholder()
          ? _value.deviceId
          // ignore: cast_nullable_to_non_nullable
          : deviceId as String?,
      pushTokenId: pushTokenId == const $CopyWithPlaceholder()
          ? _value.pushTokenId
          // ignore: cast_nullable_to_non_nullable
          : pushTokenId as String?,
      deviceName: deviceName == const $CopyWithPlaceholder()
          ? _value.deviceName
          // ignore: cast_nullable_to_non_nullable
          : deviceName as String?,
      endpointKind: endpointKind == const $CopyWithPlaceholder()
          ? _value.endpointKind
          // ignore: cast_nullable_to_non_nullable
          : endpointKind as NotificationEndpointKind,
      eligibleForNotifications:
          eligibleForNotifications == const $CopyWithPlaceholder()
          ? _value.eligibleForNotifications
          // ignore: cast_nullable_to_non_nullable
          : eligibleForNotifications as bool,
      pushRegistered: pushRegistered == const $CopyWithPlaceholder()
          ? _value.pushRegistered
          // ignore: cast_nullable_to_non_nullable
          : pushRegistered as bool,
      appVersion: appVersion == const $CopyWithPlaceholder()
          ? _value.appVersion
          // ignore: cast_nullable_to_non_nullable
          : appVersion as String?,
      lastSeenAt: lastSeenAt == const $CopyWithPlaceholder()
          ? _value.lastSeenAt
          // ignore: cast_nullable_to_non_nullable
          : lastSeenAt as DateTime?,
    );
  }
}

extension $NotificationEndpointCopyWith on NotificationEndpoint {
  /// Returns a callable class that can be used as follows: `instanceOfNotificationEndpoint.copyWith(...)` or like so:`instanceOfNotificationEndpoint.copyWith.fieldName(...)`.
  // ignore: library_private_types_in_public_api
  _$NotificationEndpointCWProxy get copyWith =>
      _$NotificationEndpointCWProxyImpl(this);
}

// **************************************************************************
// JsonSerializableGenerator
// **************************************************************************

NotificationEndpoint _$NotificationEndpointFromJson(
  Map<String, dynamic> json,
) => $checkedCreate(
  'NotificationEndpoint',
  json,
  ($checkedConvert) {
    $checkKeys(
      json,
      requiredKeys: const [
        'endpoint_kind',
        'eligible_for_notifications',
        'push_registered',
      ],
    );
    final val = NotificationEndpoint(
      deviceId: $checkedConvert('device_id', (v) => v as String?),
      pushTokenId: $checkedConvert('push_token_id', (v) => v as String?),
      deviceName: $checkedConvert('device_name', (v) => v as String?),
      endpointKind: $checkedConvert(
        'endpoint_kind',
        (v) => $enumDecode(_$NotificationEndpointKindEnumMap, v),
      ),
      eligibleForNotifications: $checkedConvert(
        'eligible_for_notifications',
        (v) => v as bool,
      ),
      pushRegistered: $checkedConvert('push_registered', (v) => v as bool),
      appVersion: $checkedConvert('app_version', (v) => v as String?),
      lastSeenAt: $checkedConvert(
        'last_seen_at',
        (v) => v == null ? null : DateTime.parse(v as String),
      ),
    );
    return val;
  },
  fieldKeyMap: const {
    'deviceId': 'device_id',
    'pushTokenId': 'push_token_id',
    'deviceName': 'device_name',
    'endpointKind': 'endpoint_kind',
    'eligibleForNotifications': 'eligible_for_notifications',
    'pushRegistered': 'push_registered',
    'appVersion': 'app_version',
    'lastSeenAt': 'last_seen_at',
  },
);

Map<String, dynamic> _$NotificationEndpointToJson(
  NotificationEndpoint instance,
) => <String, dynamic>{
  'device_id': ?instance.deviceId,
  'push_token_id': ?instance.pushTokenId,
  'device_name': ?instance.deviceName,
  'endpoint_kind': _$NotificationEndpointKindEnumMap[instance.endpointKind]!,
  'eligible_for_notifications': instance.eligibleForNotifications,
  'push_registered': instance.pushRegistered,
  'app_version': ?instance.appVersion,
  'last_seen_at': ?instance.lastSeenAt?.toIso8601String(),
};

const _$NotificationEndpointKindEnumMap = {
  NotificationEndpointKind.NotificationEndpointKindIos: 'ios',
  NotificationEndpointKind.NotificationEndpointKindMacos: 'macos',
  NotificationEndpointKind.NotificationEndpointKindWindows: 'windows',
  NotificationEndpointKind.NotificationEndpointKindAndroid: 'android',
  NotificationEndpointKind.NotificationEndpointKindWeb: 'web',
  NotificationEndpointKind.NotificationEndpointKindCompanion: 'companion',
};
