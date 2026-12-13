// GENERATED CODE - DO NOT MODIFY BY HAND

part of 'notification_endpoint_list.dart';

// **************************************************************************
// CopyWithGenerator
// **************************************************************************

abstract class _$NotificationEndpointListCWProxy {
  NotificationEndpointList items(List<NotificationEndpoint> items);

  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `NotificationEndpointList(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// NotificationEndpointList(...).copyWith(id: 12, name: "My name")
  /// ````
  NotificationEndpointList call({List<NotificationEndpoint> items});
}

/// Proxy class for `copyWith` functionality. This is a callable class and can be used as follows: `instanceOfNotificationEndpointList.copyWith(...)`. Additionally contains functions for specific fields e.g. `instanceOfNotificationEndpointList.copyWith.fieldName(...)`
class _$NotificationEndpointListCWProxyImpl
    implements _$NotificationEndpointListCWProxy {
  const _$NotificationEndpointListCWProxyImpl(this._value);

  final NotificationEndpointList _value;

  @override
  NotificationEndpointList items(List<NotificationEndpoint> items) =>
      this(items: items);

  @override
  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `NotificationEndpointList(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// NotificationEndpointList(...).copyWith(id: 12, name: "My name")
  /// ````
  NotificationEndpointList call({
    Object? items = const $CopyWithPlaceholder(),
  }) {
    return NotificationEndpointList(
      items: items == const $CopyWithPlaceholder()
          ? _value.items
          // ignore: cast_nullable_to_non_nullable
          : items as List<NotificationEndpoint>,
    );
  }
}

extension $NotificationEndpointListCopyWith on NotificationEndpointList {
  /// Returns a callable class that can be used as follows: `instanceOfNotificationEndpointList.copyWith(...)` or like so:`instanceOfNotificationEndpointList.copyWith.fieldName(...)`.
  // ignore: library_private_types_in_public_api
  _$NotificationEndpointListCWProxy get copyWith =>
      _$NotificationEndpointListCWProxyImpl(this);
}

// **************************************************************************
// JsonSerializableGenerator
// **************************************************************************

NotificationEndpointList _$NotificationEndpointListFromJson(
  Map<String, dynamic> json,
) => $checkedCreate('NotificationEndpointList', json, ($checkedConvert) {
  $checkKeys(json, requiredKeys: const ['items']);
  final val = NotificationEndpointList(
    items: $checkedConvert(
      'items',
      (v) => (v as List<dynamic>)
          .map((e) => NotificationEndpoint.fromJson(e as Map<String, dynamic>))
          .toList(),
    ),
  );
  return val;
});

Map<String, dynamic> _$NotificationEndpointListToJson(
  NotificationEndpointList instance,
) => <String, dynamic>{'items': instance.items.map((e) => e.toJson()).toList()};
