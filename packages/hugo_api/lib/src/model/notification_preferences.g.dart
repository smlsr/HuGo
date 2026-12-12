// GENERATED CODE - DO NOT MODIFY BY HAND

part of 'notification_preferences.dart';

// **************************************************************************
// CopyWithGenerator
// **************************************************************************

abstract class _$NotificationPreferencesCWProxy {
  NotificationPreferences reauthAlerts(bool? reauthAlerts);

  NotificationPreferences approvalAlerts(bool? approvalAlerts);

  NotificationPreferences systemAlerts(bool? systemAlerts);

  NotificationPreferences quietHoursStart(String? quietHoursStart);

  NotificationPreferences quietHoursEnd(String? quietHoursEnd);

  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `NotificationPreferences(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// NotificationPreferences(...).copyWith(id: 12, name: "My name")
  /// ````
  NotificationPreferences call({
    bool? reauthAlerts,
    bool? approvalAlerts,
    bool? systemAlerts,
    String? quietHoursStart,
    String? quietHoursEnd,
  });
}

/// Proxy class for `copyWith` functionality. This is a callable class and can be used as follows: `instanceOfNotificationPreferences.copyWith(...)`. Additionally contains functions for specific fields e.g. `instanceOfNotificationPreferences.copyWith.fieldName(...)`
class _$NotificationPreferencesCWProxyImpl
    implements _$NotificationPreferencesCWProxy {
  const _$NotificationPreferencesCWProxyImpl(this._value);

  final NotificationPreferences _value;

  @override
  NotificationPreferences reauthAlerts(bool? reauthAlerts) =>
      this(reauthAlerts: reauthAlerts);

  @override
  NotificationPreferences approvalAlerts(bool? approvalAlerts) =>
      this(approvalAlerts: approvalAlerts);

  @override
  NotificationPreferences systemAlerts(bool? systemAlerts) =>
      this(systemAlerts: systemAlerts);

  @override
  NotificationPreferences quietHoursStart(String? quietHoursStart) =>
      this(quietHoursStart: quietHoursStart);

  @override
  NotificationPreferences quietHoursEnd(String? quietHoursEnd) =>
      this(quietHoursEnd: quietHoursEnd);

  @override
  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `NotificationPreferences(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// NotificationPreferences(...).copyWith(id: 12, name: "My name")
  /// ````
  NotificationPreferences call({
    Object? reauthAlerts = const $CopyWithPlaceholder(),
    Object? approvalAlerts = const $CopyWithPlaceholder(),
    Object? systemAlerts = const $CopyWithPlaceholder(),
    Object? quietHoursStart = const $CopyWithPlaceholder(),
    Object? quietHoursEnd = const $CopyWithPlaceholder(),
  }) {
    return NotificationPreferences(
      reauthAlerts: reauthAlerts == const $CopyWithPlaceholder()
          ? _value.reauthAlerts
          // ignore: cast_nullable_to_non_nullable
          : reauthAlerts as bool?,
      approvalAlerts: approvalAlerts == const $CopyWithPlaceholder()
          ? _value.approvalAlerts
          // ignore: cast_nullable_to_non_nullable
          : approvalAlerts as bool?,
      systemAlerts: systemAlerts == const $CopyWithPlaceholder()
          ? _value.systemAlerts
          // ignore: cast_nullable_to_non_nullable
          : systemAlerts as bool?,
      quietHoursStart: quietHoursStart == const $CopyWithPlaceholder()
          ? _value.quietHoursStart
          // ignore: cast_nullable_to_non_nullable
          : quietHoursStart as String?,
      quietHoursEnd: quietHoursEnd == const $CopyWithPlaceholder()
          ? _value.quietHoursEnd
          // ignore: cast_nullable_to_non_nullable
          : quietHoursEnd as String?,
    );
  }
}

extension $NotificationPreferencesCopyWith on NotificationPreferences {
  /// Returns a callable class that can be used as follows: `instanceOfNotificationPreferences.copyWith(...)` or like so:`instanceOfNotificationPreferences.copyWith.fieldName(...)`.
  // ignore: library_private_types_in_public_api
  _$NotificationPreferencesCWProxy get copyWith =>
      _$NotificationPreferencesCWProxyImpl(this);
}

// **************************************************************************
// JsonSerializableGenerator
// **************************************************************************

NotificationPreferences _$NotificationPreferencesFromJson(
  Map<String, dynamic> json,
) => $checkedCreate(
  'NotificationPreferences',
  json,
  ($checkedConvert) {
    final val = NotificationPreferences(
      reauthAlerts: $checkedConvert('reauth_alerts', (v) => v as bool?),
      approvalAlerts: $checkedConvert('approval_alerts', (v) => v as bool?),
      systemAlerts: $checkedConvert('system_alerts', (v) => v as bool?),
      quietHoursStart: $checkedConvert(
        'quiet_hours_start',
        (v) => v as String?,
      ),
      quietHoursEnd: $checkedConvert('quiet_hours_end', (v) => v as String?),
    );
    return val;
  },
  fieldKeyMap: const {
    'reauthAlerts': 'reauth_alerts',
    'approvalAlerts': 'approval_alerts',
    'systemAlerts': 'system_alerts',
    'quietHoursStart': 'quiet_hours_start',
    'quietHoursEnd': 'quiet_hours_end',
  },
);

Map<String, dynamic> _$NotificationPreferencesToJson(
  NotificationPreferences instance,
) => <String, dynamic>{
  'reauth_alerts': ?instance.reauthAlerts,
  'approval_alerts': ?instance.approvalAlerts,
  'system_alerts': ?instance.systemAlerts,
  'quiet_hours_start': ?instance.quietHoursStart,
  'quiet_hours_end': ?instance.quietHoursEnd,
};
