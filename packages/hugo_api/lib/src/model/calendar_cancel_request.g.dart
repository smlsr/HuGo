// GENERATED CODE - DO NOT MODIFY BY HAND

part of 'calendar_cancel_request.dart';

// **************************************************************************
// CopyWithGenerator
// **************************************************************************

abstract class _$CalendarCancelRequestCWProxy {
  CalendarCancelRequest reason(String? reason);

  CalendarCancelRequest expectedVersion(int? expectedVersion);

  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `CalendarCancelRequest(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// CalendarCancelRequest(...).copyWith(id: 12, name: "My name")
  /// ````
  CalendarCancelRequest call({String? reason, int? expectedVersion});
}

/// Proxy class for `copyWith` functionality. This is a callable class and can be used as follows: `instanceOfCalendarCancelRequest.copyWith(...)`. Additionally contains functions for specific fields e.g. `instanceOfCalendarCancelRequest.copyWith.fieldName(...)`
class _$CalendarCancelRequestCWProxyImpl
    implements _$CalendarCancelRequestCWProxy {
  const _$CalendarCancelRequestCWProxyImpl(this._value);

  final CalendarCancelRequest _value;

  @override
  CalendarCancelRequest reason(String? reason) => this(reason: reason);

  @override
  CalendarCancelRequest expectedVersion(int? expectedVersion) =>
      this(expectedVersion: expectedVersion);

  @override
  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `CalendarCancelRequest(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// CalendarCancelRequest(...).copyWith(id: 12, name: "My name")
  /// ````
  CalendarCancelRequest call({
    Object? reason = const $CopyWithPlaceholder(),
    Object? expectedVersion = const $CopyWithPlaceholder(),
  }) {
    return CalendarCancelRequest(
      reason: reason == const $CopyWithPlaceholder()
          ? _value.reason
          // ignore: cast_nullable_to_non_nullable
          : reason as String?,
      expectedVersion: expectedVersion == const $CopyWithPlaceholder()
          ? _value.expectedVersion
          // ignore: cast_nullable_to_non_nullable
          : expectedVersion as int?,
    );
  }
}

extension $CalendarCancelRequestCopyWith on CalendarCancelRequest {
  /// Returns a callable class that can be used as follows: `instanceOfCalendarCancelRequest.copyWith(...)` or like so:`instanceOfCalendarCancelRequest.copyWith.fieldName(...)`.
  // ignore: library_private_types_in_public_api
  _$CalendarCancelRequestCWProxy get copyWith =>
      _$CalendarCancelRequestCWProxyImpl(this);
}

// **************************************************************************
// JsonSerializableGenerator
// **************************************************************************

CalendarCancelRequest _$CalendarCancelRequestFromJson(
  Map<String, dynamic> json,
) => $checkedCreate(
  'CalendarCancelRequest',
  json,
  ($checkedConvert) {
    final val = CalendarCancelRequest(
      reason: $checkedConvert('reason', (v) => v as String?),
      expectedVersion: $checkedConvert(
        'expected_version',
        (v) => (v as num?)?.toInt(),
      ),
    );
    return val;
  },
  fieldKeyMap: const {'expectedVersion': 'expected_version'},
);

Map<String, dynamic> _$CalendarCancelRequestToJson(
  CalendarCancelRequest instance,
) => <String, dynamic>{
  'reason': ?instance.reason,
  'expected_version': ?instance.expectedVersion,
};
