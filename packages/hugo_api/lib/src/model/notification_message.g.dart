// GENERATED CODE - DO NOT MODIFY BY HAND

part of 'notification_message.dart';

// **************************************************************************
// CopyWithGenerator
// **************************************************************************

abstract class _$NotificationMessageCWProxy {
  NotificationMessage id(String id);

  NotificationMessage scope(NotificationScope scope);

  NotificationMessage userId(String? userId);

  NotificationMessage deviceId(String? deviceId);

  NotificationMessage title(String title);

  NotificationMessage body(String body);

  NotificationMessage iconUrl(String? iconUrl);

  NotificationMessage imageUrl(String? imageUrl);

  NotificationMessage actionUrl(String? actionUrl);

  NotificationMessage priority(NotificationPriority priority);

  NotificationMessage category(String? category);

  NotificationMessage metadata(Map<String, Object?>? metadata);

  NotificationMessage deliveredCount(int deliveredCount);

  NotificationMessage failedCount(int failedCount);

  NotificationMessage skippedCompanionCount(int skippedCompanionCount);

  NotificationMessage deliveries(List<NotificationDelivery>? deliveries);

  NotificationMessage readAt(DateTime? readAt);

  NotificationMessage createdAt(DateTime createdAt);

  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `NotificationMessage(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// NotificationMessage(...).copyWith(id: 12, name: "My name")
  /// ````
  NotificationMessage call({
    String id,
    NotificationScope scope,
    String? userId,
    String? deviceId,
    String title,
    String body,
    String? iconUrl,
    String? imageUrl,
    String? actionUrl,
    NotificationPriority priority,
    String? category,
    Map<String, Object?>? metadata,
    int deliveredCount,
    int failedCount,
    int skippedCompanionCount,
    List<NotificationDelivery>? deliveries,
    DateTime? readAt,
    DateTime createdAt,
  });
}

/// Proxy class for `copyWith` functionality. This is a callable class and can be used as follows: `instanceOfNotificationMessage.copyWith(...)`. Additionally contains functions for specific fields e.g. `instanceOfNotificationMessage.copyWith.fieldName(...)`
class _$NotificationMessageCWProxyImpl implements _$NotificationMessageCWProxy {
  const _$NotificationMessageCWProxyImpl(this._value);

  final NotificationMessage _value;

  @override
  NotificationMessage id(String id) => this(id: id);

  @override
  NotificationMessage scope(NotificationScope scope) => this(scope: scope);

  @override
  NotificationMessage userId(String? userId) => this(userId: userId);

  @override
  NotificationMessage deviceId(String? deviceId) => this(deviceId: deviceId);

  @override
  NotificationMessage title(String title) => this(title: title);

  @override
  NotificationMessage body(String body) => this(body: body);

  @override
  NotificationMessage iconUrl(String? iconUrl) => this(iconUrl: iconUrl);

  @override
  NotificationMessage imageUrl(String? imageUrl) => this(imageUrl: imageUrl);

  @override
  NotificationMessage actionUrl(String? actionUrl) =>
      this(actionUrl: actionUrl);

  @override
  NotificationMessage priority(NotificationPriority priority) =>
      this(priority: priority);

  @override
  NotificationMessage category(String? category) => this(category: category);

  @override
  NotificationMessage metadata(Map<String, Object?>? metadata) =>
      this(metadata: metadata);

  @override
  NotificationMessage deliveredCount(int deliveredCount) =>
      this(deliveredCount: deliveredCount);

  @override
  NotificationMessage failedCount(int failedCount) =>
      this(failedCount: failedCount);

  @override
  NotificationMessage skippedCompanionCount(int skippedCompanionCount) =>
      this(skippedCompanionCount: skippedCompanionCount);

  @override
  NotificationMessage deliveries(List<NotificationDelivery>? deliveries) =>
      this(deliveries: deliveries);

  @override
  NotificationMessage readAt(DateTime? readAt) => this(readAt: readAt);

  @override
  NotificationMessage createdAt(DateTime createdAt) =>
      this(createdAt: createdAt);

  @override
  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `NotificationMessage(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// NotificationMessage(...).copyWith(id: 12, name: "My name")
  /// ````
  NotificationMessage call({
    Object? id = const $CopyWithPlaceholder(),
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
    Object? deliveredCount = const $CopyWithPlaceholder(),
    Object? failedCount = const $CopyWithPlaceholder(),
    Object? skippedCompanionCount = const $CopyWithPlaceholder(),
    Object? deliveries = const $CopyWithPlaceholder(),
    Object? readAt = const $CopyWithPlaceholder(),
    Object? createdAt = const $CopyWithPlaceholder(),
  }) {
    return NotificationMessage(
      id: id == const $CopyWithPlaceholder()
          ? _value.id
          // ignore: cast_nullable_to_non_nullable
          : id as String,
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
          : priority as NotificationPriority,
      category: category == const $CopyWithPlaceholder()
          ? _value.category
          // ignore: cast_nullable_to_non_nullable
          : category as String?,
      metadata: metadata == const $CopyWithPlaceholder()
          ? _value.metadata
          // ignore: cast_nullable_to_non_nullable
          : metadata as Map<String, Object?>?,
      deliveredCount: deliveredCount == const $CopyWithPlaceholder()
          ? _value.deliveredCount
          // ignore: cast_nullable_to_non_nullable
          : deliveredCount as int,
      failedCount: failedCount == const $CopyWithPlaceholder()
          ? _value.failedCount
          // ignore: cast_nullable_to_non_nullable
          : failedCount as int,
      skippedCompanionCount:
          skippedCompanionCount == const $CopyWithPlaceholder()
          ? _value.skippedCompanionCount
          // ignore: cast_nullable_to_non_nullable
          : skippedCompanionCount as int,
      deliveries: deliveries == const $CopyWithPlaceholder()
          ? _value.deliveries
          // ignore: cast_nullable_to_non_nullable
          : deliveries as List<NotificationDelivery>?,
      readAt: readAt == const $CopyWithPlaceholder()
          ? _value.readAt
          // ignore: cast_nullable_to_non_nullable
          : readAt as DateTime?,
      createdAt: createdAt == const $CopyWithPlaceholder()
          ? _value.createdAt
          // ignore: cast_nullable_to_non_nullable
          : createdAt as DateTime,
    );
  }
}

extension $NotificationMessageCopyWith on NotificationMessage {
  /// Returns a callable class that can be used as follows: `instanceOfNotificationMessage.copyWith(...)` or like so:`instanceOfNotificationMessage.copyWith.fieldName(...)`.
  // ignore: library_private_types_in_public_api
  _$NotificationMessageCWProxy get copyWith =>
      _$NotificationMessageCWProxyImpl(this);
}

// **************************************************************************
// JsonSerializableGenerator
// **************************************************************************

NotificationMessage _$NotificationMessageFromJson(
  Map<String, dynamic> json,
) => $checkedCreate(
  'NotificationMessage',
  json,
  ($checkedConvert) {
    $checkKeys(
      json,
      requiredKeys: const [
        'id',
        'scope',
        'title',
        'body',
        'priority',
        'delivered_count',
        'failed_count',
        'skipped_companion_count',
        'created_at',
      ],
    );
    final val = NotificationMessage(
      id: $checkedConvert('id', (v) => v as String),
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
        (v) => $enumDecode(_$NotificationPriorityEnumMap, v),
      ),
      category: $checkedConvert('category', (v) => v as String?),
      metadata: $checkedConvert('metadata', (v) => v as Map<String, dynamic>?),
      deliveredCount: $checkedConvert(
        'delivered_count',
        (v) => (v as num).toInt(),
      ),
      failedCount: $checkedConvert('failed_count', (v) => (v as num).toInt()),
      skippedCompanionCount: $checkedConvert(
        'skipped_companion_count',
        (v) => (v as num).toInt(),
      ),
      deliveries: $checkedConvert(
        'deliveries',
        (v) => (v as List<dynamic>?)
            ?.map(
              (e) => NotificationDelivery.fromJson(e as Map<String, dynamic>),
            )
            .toList(),
      ),
      readAt: $checkedConvert(
        'read_at',
        (v) => v == null ? null : DateTime.parse(v as String),
      ),
      createdAt: $checkedConvert(
        'created_at',
        (v) => DateTime.parse(v as String),
      ),
    );
    return val;
  },
  fieldKeyMap: const {
    'userId': 'user_id',
    'deviceId': 'device_id',
    'iconUrl': 'icon_url',
    'imageUrl': 'image_url',
    'actionUrl': 'action_url',
    'deliveredCount': 'delivered_count',
    'failedCount': 'failed_count',
    'skippedCompanionCount': 'skipped_companion_count',
    'readAt': 'read_at',
    'createdAt': 'created_at',
  },
);

Map<String, dynamic> _$NotificationMessageToJson(
  NotificationMessage instance,
) => <String, dynamic>{
  'id': instance.id,
  'scope': _$NotificationScopeEnumMap[instance.scope]!,
  'user_id': ?instance.userId,
  'device_id': ?instance.deviceId,
  'title': instance.title,
  'body': instance.body,
  'icon_url': ?instance.iconUrl,
  'image_url': ?instance.imageUrl,
  'action_url': ?instance.actionUrl,
  'priority': _$NotificationPriorityEnumMap[instance.priority]!,
  'category': ?instance.category,
  'metadata': ?instance.metadata,
  'delivered_count': instance.deliveredCount,
  'failed_count': instance.failedCount,
  'skipped_companion_count': instance.skippedCompanionCount,
  'deliveries': ?instance.deliveries?.map((e) => e.toJson()).toList(),
  'read_at': ?instance.readAt?.toIso8601String(),
  'created_at': instance.createdAt.toIso8601String(),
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
