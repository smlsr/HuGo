// GENERATED CODE - DO NOT MODIFY BY HAND

part of 'send_notification_request.dart';

// **************************************************************************
// CopyWithGenerator
// **************************************************************************

abstract class _$SendNotificationRequestCWProxy {
  SendNotificationRequest scope(NotificationScope scope);

  SendNotificationRequest userId(String? userId);

  SendNotificationRequest deviceId(String? deviceId);

  SendNotificationRequest title(String title);

  SendNotificationRequest body(String body);

  SendNotificationRequest iconUrl(String? iconUrl);

  SendNotificationRequest imageUrl(String? imageUrl);

  SendNotificationRequest actionUrl(String? actionUrl);

  SendNotificationRequest priority(NotificationPriority? priority);

  SendNotificationRequest category(String? category);

  SendNotificationRequest metadata(Map<String, Object?>? metadata);

  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `SendNotificationRequest(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// SendNotificationRequest(...).copyWith(id: 12, name: "My name")
  /// ````
  SendNotificationRequest call({
    NotificationScope scope,
    String? userId,
    String? deviceId,
    String title,
    String body,
    String? iconUrl,
    String? imageUrl,
    String? actionUrl,
    NotificationPriority? priority,
    String? category,
    Map<String, Object?>? metadata,
  });
}

/// Proxy class for `copyWith` functionality. This is a callable class and can be used as follows: `instanceOfSendNotificationRequest.copyWith(...)`. Additionally contains functions for specific fields e.g. `instanceOfSendNotificationRequest.copyWith.fieldName(...)`
class _$SendNotificationRequestCWProxyImpl
    implements _$SendNotificationRequestCWProxy {
  const _$SendNotificationRequestCWProxyImpl(this._value);

  final SendNotificationRequest _value;

  @override
  SendNotificationRequest scope(NotificationScope scope) => this(scope: scope);

  @override
  SendNotificationRequest userId(String? userId) => this(userId: userId);

  @override
  SendNotificationRequest deviceId(String? deviceId) =>
      this(deviceId: deviceId);

  @override
  SendNotificationRequest title(String title) => this(title: title);

  @override
  SendNotificationRequest body(String body) => this(body: body);

  @override
  SendNotificationRequest iconUrl(String? iconUrl) => this(iconUrl: iconUrl);

  @override
  SendNotificationRequest imageUrl(String? imageUrl) =>
      this(imageUrl: imageUrl);

  @override
  SendNotificationRequest actionUrl(String? actionUrl) =>
      this(actionUrl: actionUrl);

  @override
  SendNotificationRequest priority(NotificationPriority? priority) =>
      this(priority: priority);

  @override
  SendNotificationRequest category(String? category) =>
      this(category: category);

  @override
  SendNotificationRequest metadata(Map<String, Object?>? metadata) =>
      this(metadata: metadata);

  @override
  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `SendNotificationRequest(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// SendNotificationRequest(...).copyWith(id: 12, name: "My name")
  /// ````
  SendNotificationRequest call({
    Object? scope = const $CopyWithPlaceholder(),
    Object? userId = const $CopyWithPlaceholder(),
    Object? deviceId = const $CopyWithPlaceholder(),
    Object? title = const $CopyWithPlaceholder(),
    Object? body = const $CopyWithPlaceholder(),
    Object? iconUrl = const $CopyWithPlaceholder(),
    Object? imageUrl = const $CopyWithPlaceholder(),
    Object? actionUrl = const $CopyWithPlaceholder(),
    Object? priority = const $CopyWithPlaceholder(),
    Object? category = const $CopyWithPlaceholder(),
    Object? metadata = const $CopyWithPlaceholder(),
  }) {
    return SendNotificationRequest(
      scope: scope == const $CopyWithPlaceholder()
          ? _value.scope
          // ignore: cast_nullable_to_non_nullable
          : scope as NotificationScope,
      userId: userId == const $CopyWithPlaceholder()
          ? _value.userId
          // ignore: cast_nullable_to_non_nullable
          : userId as String?,
      deviceId: deviceId == const $CopyWithPlaceholder()
          ? _value.deviceId
          // ignore: cast_nullable_to_non_nullable
          : deviceId as String?,
      title: title == const $CopyWithPlaceholder()
          ? _value.title
          // ignore: cast_nullable_to_non_nullable
          : title as String,
      body: body == const $CopyWithPlaceholder()
          ? _value.body
          // ignore: cast_nullable_to_non_nullable
          : body as String,
      iconUrl: iconUrl == const $CopyWithPlaceholder()
          ? _value.iconUrl
          // ignore: cast_nullable_to_non_nullable
          : iconUrl as String?,
      imageUrl: imageUrl == const $CopyWithPlaceholder()
          ? _value.imageUrl
          // ignore: cast_nullable_to_non_nullable
          : imageUrl as String?,
      actionUrl: actionUrl == const $CopyWithPlaceholder()
          ? _value.actionUrl
          // ignore: cast_nullable_to_non_nullable
          : actionUrl as String?,
      priority: priority == const $CopyWithPlaceholder()
          ? _value.priority
          // ignore: cast_nullable_to_non_nullable
          : priority as NotificationPriority?,
      category: category == const $CopyWithPlaceholder()
          ? _value.category
          // ignore: cast_nullable_to_non_nullable
          : category as String?,
      metadata: metadata == const $CopyWithPlaceholder()
          ? _value.metadata
          // ignore: cast_nullable_to_non_nullable
          : metadata as Map<String, Object?>?,
    );
  }
}

extension $SendNotificationRequestCopyWith on SendNotificationRequest {
  /// Returns a callable class that can be used as follows: `instanceOfSendNotificationRequest.copyWith(...)` or like so:`instanceOfSendNotificationRequest.copyWith.fieldName(...)`.
  // ignore: library_private_types_in_public_api
  _$SendNotificationRequestCWProxy get copyWith =>
      _$SendNotificationRequestCWProxyImpl(this);
}

// **************************************************************************
// JsonSerializableGenerator
// **************************************************************************

SendNotificationRequest _$SendNotificationRequestFromJson(
  Map<String, dynamic> json,
) => $checkedCreate(
  'SendNotificationRequest',
  json,
  ($checkedConvert) {
    $checkKeys(json, requiredKeys: const ['scope', 'title', 'body']);
    final val = SendNotificationRequest(
      scope: $checkedConvert(
        'scope',
        (v) => $enumDecode(_$NotificationScopeEnumMap, v),
      ),
      userId: $checkedConvert('user_id', (v) => v as String?),
      deviceId: $checkedConvert('device_id', (v) => v as String?),
      title: $checkedConvert('title', (v) => v as String),
      body: $checkedConvert('body', (v) => v as String),
      iconUrl: $checkedConvert('icon_url', (v) => v as String?),
      imageUrl: $checkedConvert('image_url', (v) => v as String?),
      actionUrl: $checkedConvert('action_url', (v) => v as String?),
      priority: $checkedConvert(
        'priority',
        (v) => $enumDecodeNullable(_$NotificationPriorityEnumMap, v),
      ),
      category: $checkedConvert('category', (v) => v as String?),
      metadata: $checkedConvert('metadata', (v) => v as Map<String, dynamic>?),
    );
    return val;
  },
  fieldKeyMap: const {
    'userId': 'user_id',
    'deviceId': 'device_id',
    'iconUrl': 'icon_url',
    'imageUrl': 'image_url',
    'actionUrl': 'action_url',
  },
);

Map<String, dynamic> _$SendNotificationRequestToJson(
  SendNotificationRequest instance,
) => <String, dynamic>{
  'scope': _$NotificationScopeEnumMap[instance.scope]!,
  'user_id': ?instance.userId,
  'device_id': ?instance.deviceId,
  'title': instance.title,
  'body': instance.body,
  'icon_url': ?instance.iconUrl,
  'image_url': ?instance.imageUrl,
  'action_url': ?instance.actionUrl,
  'priority': ?_$NotificationPriorityEnumMap[instance.priority],
  'category': ?instance.category,
  'metadata': ?instance.metadata,
};

const _$NotificationScopeEnumMap = {
  NotificationScope.NotificationScopeAccount: 'account',
  NotificationScope.NotificationScopeDevice: 'device',
};

const _$NotificationPriorityEnumMap = {
  NotificationPriority.NotificationPriorityLow: 'low',
  NotificationPriority.NotificationPriorityNormal: 'normal',
  NotificationPriority.NotificationPriorityHigh: 'high',
  NotificationPriority.NotificationPriorityUrgent: 'urgent',
};
