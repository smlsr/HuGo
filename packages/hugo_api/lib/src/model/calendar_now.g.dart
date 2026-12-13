// GENERATED CODE - DO NOT MODIFY BY HAND

part of 'calendar_now.dart';

// **************************************************************************
// CopyWithGenerator
// **************************************************************************

abstract class _$CalendarNowCWProxy {
  CalendarNow now(DateTime now);

  CalendarNow timezone(String timezone);

  CalendarNow timezoneSource(CalendarNowTimezoneSourceEnum? timezoneSource);

  CalendarNow utcOffset(String utcOffset);

  CalendarNow localDate(DateTime localDate);

  CalendarNow localTime(String? localTime);

  CalendarNow dayOfWeek(String dayOfWeek);

  CalendarNow isoWeek(int? isoWeek);

  CalendarNow isBusinessDay(bool? isBusinessDay);

  CalendarNow nextBusinessDay(DateTime? nextBusinessDay);

  CalendarNow windowStart(DateTime? windowStart);

  CalendarNow windowEnd(DateTime? windowEnd);

  CalendarNow upcoming(List<CalendarEvent>? upcoming);

  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `CalendarNow(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// CalendarNow(...).copyWith(id: 12, name: "My name")
  /// ````
  CalendarNow call({
    DateTime now,
    String timezone,
    CalendarNowTimezoneSourceEnum? timezoneSource,
    String utcOffset,
    DateTime localDate,
    String? localTime,
    String dayOfWeek,
    int? isoWeek,
    bool? isBusinessDay,
    DateTime? nextBusinessDay,
    DateTime? windowStart,
    DateTime? windowEnd,
    List<CalendarEvent>? upcoming,
  });
}

/// Proxy class for `copyWith` functionality. This is a callable class and can be used as follows: `instanceOfCalendarNow.copyWith(...)`. Additionally contains functions for specific fields e.g. `instanceOfCalendarNow.copyWith.fieldName(...)`
class _$CalendarNowCWProxyImpl implements _$CalendarNowCWProxy {
  const _$CalendarNowCWProxyImpl(this._value);

  final CalendarNow _value;

  @override
  CalendarNow now(DateTime now) => this(now: now);

  @override
  CalendarNow timezone(String timezone) => this(timezone: timezone);

  @override
  CalendarNow timezoneSource(CalendarNowTimezoneSourceEnum? timezoneSource) =>
      this(timezoneSource: timezoneSource);

  @override
  CalendarNow utcOffset(String utcOffset) => this(utcOffset: utcOffset);

  @override
  CalendarNow localDate(DateTime localDate) => this(localDate: localDate);

  @override
  CalendarNow localTime(String? localTime) => this(localTime: localTime);

  @override
  CalendarNow dayOfWeek(String dayOfWeek) => this(dayOfWeek: dayOfWeek);

  @override
  CalendarNow isoWeek(int? isoWeek) => this(isoWeek: isoWeek);

  @override
  CalendarNow isBusinessDay(bool? isBusinessDay) =>
      this(isBusinessDay: isBusinessDay);

  @override
  CalendarNow nextBusinessDay(DateTime? nextBusinessDay) =>
      this(nextBusinessDay: nextBusinessDay);

  @override
  CalendarNow windowStart(DateTime? windowStart) =>
      this(windowStart: windowStart);

  @override
  CalendarNow windowEnd(DateTime? windowEnd) => this(windowEnd: windowEnd);

  @override
  CalendarNow upcoming(List<CalendarEvent>? upcoming) =>
      this(upcoming: upcoming);

  @override
  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `CalendarNow(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// CalendarNow(...).copyWith(id: 12, name: "My name")
  /// ````
  CalendarNow call({
    Object? now = const $CopyWithPlaceholder(),
    Object? timezone = const $CopyWithPlaceholder(),
    Object? timezoneSource = const $CopyWithPlaceholder(),
    Object? utcOffset = const $CopyWithPlaceholder(),
    Object? localDate = const $CopyWithPlaceholder(),
    Object? localTime = const $CopyWithPlaceholder(),
    Object? dayOfWeek = const $CopyWithPlaceholder(),
    Object? isoWeek = const $CopyWithPlaceholder(),
    Object? isBusinessDay = const $CopyWithPlaceholder(),
    Object? nextBusinessDay = const $CopyWithPlaceholder(),
    Object? windowStart = const $CopyWithPlaceholder(),
    Object? windowEnd = const $CopyWithPlaceholder(),
    Object? upcoming = const $CopyWithPlaceholder(),
  }) {
    return CalendarNow(
      now: now == const $CopyWithPlaceholder()
          ? _value.now
          // ignore: cast_nullable_to_non_nullable
          : now as DateTime,
      timezone: timezone == const $CopyWithPlaceholder()
          ? _value.timezone
          // ignore: cast_nullable_to_non_nullable
          : timezone as String,
      timezoneSource: timezoneSource == const $CopyWithPlaceholder()
          ? _value.timezoneSource
          // ignore: cast_nullable_to_non_nullable
          : timezoneSource as CalendarNowTimezoneSourceEnum?,
      utcOffset: utcOffset == const $CopyWithPlaceholder()
          ? _value.utcOffset
          // ignore: cast_nullable_to_non_nullable
          : utcOffset as String,
      localDate: localDate == const $CopyWithPlaceholder()
          ? _value.localDate
          // ignore: cast_nullable_to_non_nullable
          : localDate as DateTime,
      localTime: localTime == const $CopyWithPlaceholder()
          ? _value.localTime
          // ignore: cast_nullable_to_non_nullable
          : localTime as String?,
      dayOfWeek: dayOfWeek == const $CopyWithPlaceholder()
          ? _value.dayOfWeek
          // ignore: cast_nullable_to_non_nullable
          : dayOfWeek as String,
      isoWeek: isoWeek == const $CopyWithPlaceholder()
          ? _value.isoWeek
          // ignore: cast_nullable_to_non_nullable
          : isoWeek as int?,
      isBusinessDay: isBusinessDay == const $CopyWithPlaceholder()
          ? _value.isBusinessDay
          // ignore: cast_nullable_to_non_nullable
          : isBusinessDay as bool?,
      nextBusinessDay: nextBusinessDay == const $CopyWithPlaceholder()
          ? _value.nextBusinessDay
          // ignore: cast_nullable_to_non_nullable
          : nextBusinessDay as DateTime?,
      windowStart: windowStart == const $CopyWithPlaceholder()
          ? _value.windowStart
          // ignore: cast_nullable_to_non_nullable
          : windowStart as DateTime?,
      windowEnd: windowEnd == const $CopyWithPlaceholder()
          ? _value.windowEnd
          // ignore: cast_nullable_to_non_nullable
          : windowEnd as DateTime?,
      upcoming: upcoming == const $CopyWithPlaceholder()
          ? _value.upcoming
          // ignore: cast_nullable_to_non_nullable
          : upcoming as List<CalendarEvent>?,
    );
  }
}

extension $CalendarNowCopyWith on CalendarNow {
  /// Returns a callable class that can be used as follows: `instanceOfCalendarNow.copyWith(...)` or like so:`instanceOfCalendarNow.copyWith.fieldName(...)`.
  // ignore: library_private_types_in_public_api
  _$CalendarNowCWProxy get copyWith => _$CalendarNowCWProxyImpl(this);
}

// **************************************************************************
// JsonSerializableGenerator
// **************************************************************************

CalendarNow _$CalendarNowFromJson(Map<String, dynamic> json) => $checkedCreate(
  'CalendarNow',
  json,
  ($checkedConvert) {
    $checkKeys(
      json,
      requiredKeys: const [
        'now',
        'timezone',
        'utc_offset',
        'local_date',
        'day_of_week',
      ],
    );
    final val = CalendarNow(
      now: $checkedConvert('now', (v) => DateTime.parse(v as String)),
      timezone: $checkedConvert('timezone', (v) => v as String),
      timezoneSource: $checkedConvert(
        'timezone_source',
        (v) => $enumDecodeNullable(_$CalendarNowTimezoneSourceEnumEnumMap, v),
      ),
      utcOffset: $checkedConvert('utc_offset', (v) => v as String),
      localDate: $checkedConvert(
        'local_date',
        (v) => DateTime.parse(v as String),
      ),
      localTime: $checkedConvert('local_time', (v) => v as String?),
      dayOfWeek: $checkedConvert('day_of_week', (v) => v as String),
      isoWeek: $checkedConvert('iso_week', (v) => (v as num?)?.toInt()),
      isBusinessDay: $checkedConvert('is_business_day', (v) => v as bool?),
      nextBusinessDay: $checkedConvert(
        'next_business_day',
        (v) => v == null ? null : DateTime.parse(v as String),
      ),
      windowStart: $checkedConvert(
        'window_start',
        (v) => v == null ? null : DateTime.parse(v as String),
      ),
      windowEnd: $checkedConvert(
        'window_end',
        (v) => v == null ? null : DateTime.parse(v as String),
      ),
      upcoming: $checkedConvert(
        'upcoming',
        (v) => (v as List<dynamic>?)
            ?.map((e) => CalendarEvent.fromJson(e as Map<String, dynamic>))
            .toList(),
      ),
    );
    return val;
  },
  fieldKeyMap: const {
    'timezoneSource': 'timezone_source',
    'utcOffset': 'utc_offset',
    'localDate': 'local_date',
    'localTime': 'local_time',
    'dayOfWeek': 'day_of_week',
    'isoWeek': 'iso_week',
    'isBusinessDay': 'is_business_day',
    'nextBusinessDay': 'next_business_day',
    'windowStart': 'window_start',
    'windowEnd': 'window_end',
  },
);

Map<String, dynamic> _$CalendarNowToJson(CalendarNow instance) =>
    <String, dynamic>{
      'now': instance.now.toIso8601String(),
      'timezone': instance.timezone,
      'timezone_source':
          ?_$CalendarNowTimezoneSourceEnumEnumMap[instance.timezoneSource],
      'utc_offset': instance.utcOffset,
      'local_date': instance.localDate.toIso8601String(),
      'local_time': ?instance.localTime,
      'day_of_week': instance.dayOfWeek,
      'iso_week': ?instance.isoWeek,
      'is_business_day': ?instance.isBusinessDay,
      'next_business_day': ?instance.nextBusinessDay?.toIso8601String(),
      'window_start': ?instance.windowStart?.toIso8601String(),
      'window_end': ?instance.windowEnd?.toIso8601String(),
      'upcoming': ?instance.upcoming?.map((e) => e.toJson()).toList(),
    };

const _$CalendarNowTimezoneSourceEnumEnumMap = {
  CalendarNowTimezoneSourceEnum.override: 'override',
  CalendarNowTimezoneSourceEnum.task: 'task',
  CalendarNowTimezoneSourceEnum.bot: 'bot',
  CalendarNowTimezoneSourceEnum.userProfile: 'user_profile',
  CalendarNowTimezoneSourceEnum.account: 'account',
  CalendarNowTimezoneSourceEnum.default_: 'default',
};
