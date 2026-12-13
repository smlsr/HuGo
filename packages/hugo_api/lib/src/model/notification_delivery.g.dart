// GENERATED CODE - DO NOT MODIFY BY HAND

part of 'notification_delivery.dart';

// **************************************************************************
// CopyWithGenerator
// **************************************************************************

abstract class _$NotificationDeliveryCWProxy {
  NotificationDelivery id(String id);

  NotificationDelivery deviceId(String? deviceId);

  NotificationDelivery pushTokenId(String? pushTokenId);

  NotificationDelivery endpointKind(NotificationEndpointKind endpointKind);

  NotificationDelivery status(NotificationDeliveryStatus status);

  NotificationDelivery errorCode(String? errorCode);

  NotificationDelivery deliveredAt(DateTime? deliveredAt);

  NotificationDelivery readAt(DateTime? readAt);

  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `NotificationDelivery(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// NotificationDelivery(...).copyWith(id: 12, name: "My name")
  /// ````
  NotificationDelivery call({
    String id,
    String? deviceId,
    String? pushTokenId,
    NotificationEndpointKind endpointKind,
    NotificationDeliveryStatus status,
    String? errorCode,
    DateTime? deliveredAt,
    DateTime? readAt,
  });
}

/// Proxy class for `copyWith` functionality. This is a callable class and can be used as follows: `instanceOfNotificationDelivery.copyWith(...)`. Additionally contains functions for specific fields e.g. `instanceOfNotificationDelivery.copyWith.fieldName(...)`
class _$NotificationDeliveryCWProxyImpl
    implements _$NotificationDeliveryCWProxy {
  const _$NotificationDeliveryCWProxyImpl(this._value);

  final NotificationDelivery _value;

  @override
  NotificationDelivery id(String id) => this(id: id);

  @override
  NotificationDelivery deviceId(String? deviceId) => this(deviceId: deviceId);

  @override
  NotificationDelivery pushTokenId(String? pushTokenId) =>
      this(pushTokenId: pushTokenId);

  @override
  NotificationDelivery endpointKind(NotificationEndpointKind endpointKind) =>
      this(endpointKind: endpointKind);

  @override
  NotificationDelivery status(NotificationDeliveryStatus status) =>
      this(status: status);

  @override
  NotificationDelivery errorCode(String? errorCode) =>
      this(errorCode: errorCode);

  @override
  NotificationDelivery deliveredAt(DateTime? deliveredAt) =>
      this(deliveredAt: deliveredAt);

  @override
  NotificationDelivery readAt(DateTime? readAt) => this(readAt: readAt);

  @override
  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `NotificationDelivery(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// NotificationDelivery(...).copyWith(id: 12, name: "My name")
  /// ````
  NotificationDelivery call({
    Object? id = const $CopyWithPlaceholder(),
    Object? deviceId = const $CopyWithPlaceholder(),
    Object? pushTokenId = const $CopyWithPlaceholder(),
    Object? endpointKind = const $CopyWithPlaceholder(),
    Object? status = const $CopyWithPlaceholder(),
    Object? errorCode = const $CopyWithPlaceholder(),
    Object? deliveredAt = const $CopyWithPlaceholder(),
    Object? readAt = const $CopyWithPlaceholder(),
  }) {
    return NotificationDelivery(
      id: id == const $CopyWithPlaceholder()
          ? _value.id
          // ignore: cast_nullable_to_non_nullable
          : id as String,
      deviceId: deviceId == const $CopyWithPlaceholder()
          ? _value.deviceId
          // ignore: cast_nullable_to_non_nullable
          : deviceId as String?,
      pushTokenId: pushTokenId == const $CopyWithPlaceholder()
          ? _value.pushTokenId
          // ignore: cast_nullable_to_non_nullable
          : pushTokenId as String?,
      endpointKind: endpointKind == const $CopyWithPlaceholder()
          ? _value.endpointKind
          // ignore: cast_nullable_to_non_nullable
          : endpointKind as NotificationEndpointKind,
      status: status == const $CopyWithPlaceholder()
          ? _value.status
          // ignore: cast_nullable_to_non_nullable
          : status as NotificationDeliveryStatus,
      errorCode: errorCode == const $CopyWithPlaceholder()
          ? _value.errorCode
          // ignore: cast_nullable_to_non_nullable
          : errorCode as String?,
      deliveredAt: deliveredAt == const $CopyWithPlaceholder()
          ? _value.deliveredAt
          // ignore: cast_nullable_to_non_nullable
          : deliveredAt as DateTime?,
      readAt: readAt == const $CopyWithPlaceholder()
          ? _value.readAt
          // ignore: cast_nullable_to_non_nullable
          : readAt as DateTime?,
    );
  }
}

extension $NotificationDeliveryCopyWith on NotificationDelivery {
  /// Returns a callable class that can be used as follows: `instanceOfNotificationDelivery.copyWith(...)` or like so:`instanceOfNotificationDelivery.copyWith.fieldName(...)`.
  // ignore: library_private_types_in_public_api
  _$NotificationDeliveryCWProxy get copyWith =>
      _$NotificationDeliveryCWProxyImpl(this);
}

// **************************************************************************
// JsonSerializableGenerator
// **************************************************************************

NotificationDelivery _$NotificationDeliveryFromJson(
  Map<String, dynamic> json,
) => $checkedCreate(
  'NotificationDelivery',
  json,
  ($checkedConvert) {
    $checkKeys(json, requiredKeys: const ['id', 'endpoint_kind', 'status']);
    final val = NotificationDelivery(
      id: $checkedConvert('id', (v) => v as String),
      deviceId: $checkedConvert('device_id', (v) => v as String?),
      pushTokenId: $checkedConvert('push_token_id', (v) => v as String?),
      endpointKind: $checkedConvert(
        'endpoint_kind',
        (v) => $enumDecode(_$NotificationEndpointKindEnumMap, v),
      ),
      status: $checkedConvert(
        'status',
        (v) => $enumDecode(_$NotificationDeliveryStatusEnumMap, v),
      ),
      errorCode: $checkedConvert('error_code', (v) => v as String?),
      deliveredAt: $checkedConvert(
        'delivered_at',
        (v) => v == null ? null : DateTime.parse(v as String),
      ),
      readAt: $checkedConvert(
        'read_at',
        (v) => v == null ? null : DateTime.parse(v as String),
      ),
    );
    return val;
  },
  fieldKeyMap: const {
    'deviceId': 'device_id',
    'pushTokenId': 'push_token_id',
    'endpointKind': 'endpoint_kind',
    'errorCode': 'error_code',
    'deliveredAt': 'delivered_at',
    'readAt': 'read_at',
  },
);

Map<String, dynamic> _$NotificationDeliveryToJson(
  NotificationDelivery instance,
) => <String, dynamic>{
  'id': instance.id,
  'device_id': ?instance.deviceId,
  'push_token_id': ?instance.pushTokenId,
  'endpoint_kind': _$NotificationEndpointKindEnumMap[instance.endpointKind]!,
  'status': _$NotificationDeliveryStatusEnumMap[instance.status]!,
  'error_code': ?instance.errorCode,
  'delivered_at': ?instance.deliveredAt?.toIso8601String(),
  'read_at': ?instance.readAt?.toIso8601String(),
};

const _$NotificationEndpointKindEnumMap = {
  NotificationEndpointKind.NotificationEndpointKindIos: 'ios',
  NotificationEndpointKind.NotificationEndpointKindMacos: 'macos',
  NotificationEndpointKind.NotificationEndpointKindWindows: 'windows',
  NotificationEndpointKind.NotificationEndpointKindAndroid: 'android',
  NotificationEndpointKind.NotificationEndpointKindWeb: 'web',
  NotificationEndpointKind.NotificationEndpointKindCompanion: 'companion',
};

const _$NotificationDeliveryStatusEnumMap = {
  NotificationDeliveryStatus.NotificationDeliveryStatusQueued: 'queued',
  NotificationDeliveryStatus.NotificationDeliveryStatusSent: 'sent',
  NotificationDeliveryStatus.NotificationDeliveryStatusDelivered: 'delivered',
  NotificationDeliveryStatus.NotificationDeliveryStatusFailed: 'failed',
  NotificationDeliveryStatus.NotificationDeliveryStatusSkippedCompanion:
      'skipped_companion',
  NotificationDeliveryStatus.NotificationDeliveryStatusRead: 'read',
};
