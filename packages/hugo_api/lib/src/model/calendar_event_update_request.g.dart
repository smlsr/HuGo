// GENERATED CODE - DO NOT MODIFY BY HAND

part of 'calendar_event_update_request.dart';

// **************************************************************************
// CopyWithGenerator
// **************************************************************************

abstract class _$CalendarEventUpdateRequestCWProxy {
  CalendarEventUpdateRequest title(String? title);

  CalendarEventUpdateRequest notes(String? notes);

  CalendarEventUpdateRequest startsAt(DateTime? startsAt);

  CalendarEventUpdateRequest endsAt(DateTime? endsAt);

  CalendarEventUpdateRequest allDay(bool? allDay);

  CalendarEventUpdateRequest timezone(String? timezone);

  CalendarEventUpdateRequest rrule(String? rrule);

  CalendarEventUpdateRequest wake(bool? wake);

  CalendarEventUpdateRequest remindBeforeMinutes(
    List<int>? remindBeforeMinutes,
  );

  CalendarEventUpdateRequest attendees(List<String>? attendees);

  CalendarEventUpdateRequest status(CalendarEventStatus? status);

  CalendarEventUpdateRequest expectedVersion(int? expectedVersion);

  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `CalendarEventUpdateRequest(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// CalendarEventUpdateRequest(...).copyWith(id: 12, name: "My name")
  /// ````
  CalendarEventUpdateRequest call({
    String? title,
    String? notes,
    DateTime? startsAt,
    DateTime? endsAt,
    bool? allDay,
    String? timezone,
    String? rrule,
    bool? wake,
    List<int>? remindBeforeMinutes,
    List<String>? attendees,
    CalendarEventStatus? status,
    int? expectedVersion,
  });
}

/// Proxy class for `copyWith` functionality. This is a callable class and can be used as follows: `instanceOfCalendarEventUpdateRequest.copyWith(...)`. Additionally contains functions for specific fields e.g. `instanceOfCalendarEventUpdateRequest.copyWith.fieldName(...)`
class _$CalendarEventUpdateRequestCWProxyImpl
    implements _$CalendarEventUpdateRequestCWProxy {
  const _$CalendarEventUpdateRequestCWProxyImpl(this._value);

  final CalendarEventUpdateRequest _value;

  @override
  CalendarEventUpdateRequest title(String? title) => this(title: title);

  @override
  CalendarEventUpdateRequest notes(String? notes) => this(notes: notes);

  @override
  CalendarEventUpdateRequest startsAt(DateTime? startsAt) =>
      this(startsAt: startsAt);

  @override
  CalendarEventUpdateRequest endsAt(DateTime? endsAt) => this(endsAt: endsAt);

  @override
  CalendarEventUpdateRequest allDay(bool? allDay) => this(allDay: allDay);

  @override
  CalendarEventUpdateRequest timezone(String? timezone) =>
      this(timezone: timezone);

  @override
  CalendarEventUpdateRequest rrule(String? rrule) => this(rrule: rrule);

  @override
  CalendarEventUpdateRequest wake(bool? wake) => this(wake: wake);

  @override
  CalendarEventUpdateRequest remindBeforeMinutes(
    List<int>? remindBeforeMinutes,
  ) => this(remindBeforeMinutes: remindBeforeMinutes);

  @override
  CalendarEventUpdateRequest attendees(List<String>? attendees) =>
      this(attendees: attendees);

  @override
  CalendarEventUpdateRequest status(CalendarEventStatus? status) =>
      this(status: status);

  @override
  CalendarEventUpdateRequest expectedVersion(int? expectedVersion) =>
      this(expectedVersion: expectedVersion);

  @override
  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `CalendarEventUpdateRequest(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// CalendarEventUpdateRequest(...).copyWith(id: 12, name: "My name")
  /// ````
  CalendarEventUpdateRequest call({
    Object? title = const $CopyWithPlaceholder(),
    Object? notes = const $CopyWithPlaceholder(),
    Object? startsAt = const $CopyWithPlaceholder(),
    Object? endsAt = const $CopyWithPlaceholder(),
    Object? allDay = const $CopyWithPlaceholder(),
    Object? timezone = const $CopyWithPlaceholder(),
    Object? rrule = const $CopyWithPlaceholder(),
    Object? wake = const $CopyWithPlaceholder(),
    Object? remindBeforeMinutes = const $CopyWithPlaceholder(),
    Object? attendees = const $CopyWithPlaceholder(),
    Object? status = const $CopyWithPlaceholder(),
    Object? expectedVersion = const $CopyWithPlaceholder(),
  }) {
    return CalendarEventUpdateRequest(
      title: title == const $CopyWithPlaceholder()
          ? _value.title
          // ignore: cast_nullable_to_non_nullable
          : title as String?,
      notes: notes == const $CopyWithPlaceholder()
          ? _value.notes
          // ignore: cast_nullable_to_non_nullable
          : notes as String?,
      startsAt: startsAt == const $CopyWithPlaceholder()
          ? _value.startsAt
          // ignore: cast_nullable_to_non_nullable
          : startsAt as DateTime?,
      endsAt: endsAt == const $CopyWithPlaceholder()
          ? _value.endsAt
          // ignore: cast_nullable_to_non_nullable
          : endsAt as DateTime?,
      allDay: allDay == const $CopyWithPlaceholder()
          ? _value.allDay
          // ignore: cast_nullable_to_non_nullable
          : allDay as bool?,
      timezone: timezone == const $CopyWithPlaceholder()
          ? _value.timezone
          // ignore: cast_nullable_to_non_nullable
          : timezone as String?,
      rrule: rrule == const $CopyWithPlaceholder()
          ? _value.rrule
          // ignore: cast_nullable_to_non_nullable
          : rrule as String?,
      wake: wake == const $CopyWithPlaceholder()
          ? _value.wake
          // ignore: cast_nullable_to_non_nullable
          : wake as bool?,
      remindBeforeMinutes: remindBeforeMinutes == const $CopyWithPlaceholder()
          ? _value.remindBeforeMinutes
          // ignore: cast_nullable_to_non_nullable
          : remindBeforeMinutes as List<int>?,
      attendees: attendees == const $CopyWithPlaceholder()
          ? _value.attendees
          // ignore: cast_nullable_to_non_nullable
          : attendees as List<String>?,
      status: status == const $CopyWithPlaceholder()
          ? _value.status
          // ignore: cast_nullable_to_non_nullable
          : status as CalendarEventStatus?,
      expectedVersion: expectedVersion == const $CopyWithPlaceholder()
          ? _value.expectedVersion
          // ignore: cast_nullable_to_non_nullable
          : expectedVersion as int?,
    );
  }
}

extension $CalendarEventUpdateRequestCopyWith on CalendarEventUpdateRequest {
  /// Returns a callable class that can be used as follows: `instanceOfCalendarEventUpdateRequest.copyWith(...)` or like so:`instanceOfCalendarEventUpdateRequest.copyWith.fieldName(...)`.
  // ignore: library_private_types_in_public_api
  _$CalendarEventUpdateRequestCWProxy get copyWith =>
      _$CalendarEventUpdateRequestCWProxyImpl(this);
}

// **************************************************************************
// JsonSerializableGenerator
// **************************************************************************

CalendarEventUpdateRequest _$CalendarEventUpdateRequestFromJson(
  Map<String, dynamic> json,
) => $checkedCreate(
  'CalendarEventUpdateRequest',
  json,
  ($checkedConvert) {
    final val = CalendarEventUpdateRequest(
      title: $checkedConvert('title', (v) => v as String?),
      notes: $checkedConvert('notes', (v) => v as String?),
      startsAt: $checkedConvert(
        'starts_at',
        (v) => v == null ? null : DateTime.parse(v as String),
      ),
      endsAt: $checkedConvert(
        'ends_at',
        (v) => v == null ? null : DateTime.parse(v as String),
      ),
      allDay: $checkedConvert('all_day', (v) => v as bool?),
      timezone: $checkedConvert('timezone', (v) => v as String?),
      rrule: $checkedConvert('rrule', (v) => v as String?),
      wake: $checkedConvert('wake', (v) => v as bool?),
      remindBeforeMinutes: $checkedConvert(
        'remind_before_minutes',
        (v) => (v as List<dynamic>?)?.map((e) => (e as num).toInt()).toList(),
      ),
      attendees: $checkedConvert(
        'attendees',
        (v) => (v as List<dynamic>?)?.map((e) => e as String).toList(),
      ),
      status: $checkedConvert(
        'status',
        (v) => $enumDecodeNullable(_$CalendarEventStatusEnumMap, v),
      ),
      expectedVersion: $checkedConvert(
        'expected_version',
        (v) => (v as num?)?.toInt(),
      ),
    );
    return val;
  },
  fieldKeyMap: const {
    'startsAt': 'starts_at',
    'endsAt': 'ends_at',
    'allDay': 'all_day',
    'remindBeforeMinutes': 'remind_before_minutes',
    'expectedVersion': 'expected_version',
  },
);

Map<String, dynamic> _$CalendarEventUpdateRequestToJson(
  CalendarEventUpdateRequest instance,
) => <String, dynamic>{
  'title': ?instance.title,
  'notes': ?instance.notes,
  'starts_at': ?instance.startsAt?.toIso8601String(),
  'ends_at': ?instance.endsAt?.toIso8601String(),
  'all_day': ?instance.allDay,
  'timezone': ?instance.timezone,
  'rrule': ?instance.rrule,
  'wake': ?instance.wake,
  'remind_before_minutes': ?instance.remindBeforeMinutes,
  'attendees': ?instance.attendees,
  'status': ?_$CalendarEventStatusEnumMap[instance.status],
  'expected_version': ?instance.expectedVersion,
};

const _$CalendarEventStatusEnumMap = {
  CalendarEventStatus.scheduled: 'scheduled',
  CalendarEventStatus.done: 'done',
  CalendarEventStatus.cancelled: 'cancelled',
};
