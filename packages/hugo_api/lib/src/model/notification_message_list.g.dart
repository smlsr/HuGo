// GENERATED CODE - DO NOT MODIFY BY HAND

part of 'notification_message_list.dart';

// **************************************************************************
// CopyWithGenerator
// **************************************************************************

abstract class _$NotificationMessageListCWProxy {
  NotificationMessageList items(List<NotificationMessage> items);

  NotificationMessageList nextCursor(String? nextCursor);

  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `NotificationMessageList(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// NotificationMessageList(...).copyWith(id: 12, name: "My name")
  /// ````
  NotificationMessageList call({
    List<NotificationMessage> items,
    String? nextCursor,
  });
}

/// Proxy class for `copyWith` functionality. This is a callable class and can be used as follows: `instanceOfNotificationMessageList.copyWith(...)`. Additionally contains functions for specific fields e.g. `instanceOfNotificationMessageList.copyWith.fieldName(...)`
class _$NotificationMessageListCWProxyImpl
    implements _$NotificationMessageListCWProxy {
  const _$NotificationMessageListCWProxyImpl(this._value);

  final NotificationMessageList _value;

  @override
  NotificationMessageList items(List<NotificationMessage> items) =>
      this(items: items);

  @override
  NotificationMessageList nextCursor(String? nextCursor) =>
      this(nextCursor: nextCursor);

  @override
  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `NotificationMessageList(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// NotificationMessageList(...).copyWith(id: 12, name: "My name")
  /// ````
  NotificationMessageList call({
    Object? items = const $CopyWithPlaceholder(),
    Object? nextCursor = const $CopyWithPlaceholder(),
  }) {
    return NotificationMessageList(
      items: items == const $CopyWithPlaceholder()
          ? _value.items
          // ignore: cast_nullable_to_non_nullable
          : items as List<NotificationMessage>,
      nextCursor: nextCursor == const $CopyWithPlaceholder()
          ? _value.nextCursor
          // ignore: cast_nullable_to_non_nullable
          : nextCursor as String?,
    );
  }
}

extension $NotificationMessageListCopyWith on NotificationMessageList {
  /// Returns a callable class that can be used as follows: `instanceOfNotificationMessageList.copyWith(...)` or like so:`instanceOfNotificationMessageList.copyWith.fieldName(...)`.
  // ignore: library_private_types_in_public_api
  _$NotificationMessageListCWProxy get copyWith =>
      _$NotificationMessageListCWProxyImpl(this);
}

// **************************************************************************
// JsonSerializableGenerator
// **************************************************************************

NotificationMessageList _$NotificationMessageListFromJson(
  Map<String, dynamic> json,
) => $checkedCreate('NotificationMessageList', json, ($checkedConvert) {
  $checkKeys(json, requiredKeys: const ['items']);
  final val = NotificationMessageList(
    items: $checkedConvert(
      'items',
      (v) => (v as List<dynamic>)
          .map((e) => NotificationMessage.fromJson(e as Map<String, dynamic>))
          .toList(),
    ),
    nextCursor: $checkedConvert('next_cursor', (v) => v as String?),
  );
  return val;
}, fieldKeyMap: const {'nextCursor': 'next_cursor'});

Map<String, dynamic> _$NotificationMessageListToJson(
  NotificationMessageList instance,
) => <String, dynamic>{
  'items': instance.items.map((e) => e.toJson()).toList(),
  'next_cursor': ?instance.nextCursor,
};
