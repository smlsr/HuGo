// GENERATED CODE - DO NOT MODIFY BY HAND

part of 'calendar_event_create_request.dart';

// **************************************************************************
// CopyWithGenerator
// **************************************************************************

abstract class _$CalendarEventCreateRequestCWProxy {
  CalendarEventCreateRequest kind(CalendarEventKind kind);

  CalendarEventCreateRequest title(String title);

  CalendarEventCreateRequest notes(String? notes);

  CalendarEventCreateRequest botId(String? botId);

  CalendarEventCreateRequest startsAt(DateTime startsAt);

  CalendarEventCreateRequest endsAt(DateTime? endsAt);

  CalendarEventCreateRequest allDay(bool? allDay);

  CalendarEventCreateRequest timezone(String? timezone);

  CalendarEventCreateRequest rrule(String? rrule);

  CalendarEventCreateRequest wake(bool? wake);

  CalendarEventCreateRequest remindBeforeMinutes(
    List<int>? remindBeforeMinutes,
  );

  CalendarEventCreateRequest attendees(List<String>? attendees);

  CalendarEventCreateRequest linkedConversationId(String? linkedConversationId);

  CalendarEventCreateRequest linkedAssignmentId(String? linkedAssignmentId);

  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `CalendarEventCreateRequest(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// CalendarEventCreateRequest(...).copyWith(id: 12, name: "My name")
  /// ````
  CalendarEventCreateRequest call({
    CalendarEventKind kind,
    String title,
    String? notes,
    String? botId,
    DateTime startsAt,
    DateTime? endsAt,
    bool? allDay,
    String? timezone,
    String? rrule,
    bool? wake,
    List<int>? remindBeforeMinutes,
    List<String>? attendees,
    String? linkedConversationId,
    String? linkedAssignmentId,
  });
}

/// Proxy class for `copyWith` functionality. This is a callable class and can be used as follows: `instanceOfCalendarEventCreateRequest.copyWith(...)`. Additionally contains functions for specific fields e.g. `instanceOfCalendarEventCreateRequest.copyWith.fieldName(...)`
class _$CalendarEventCreateRequestCWProxyImpl
    implements _$CalendarEventCreateRequestCWProxy {
  const _$CalendarEventCreateRequestCWProxyImpl(this._value);

  final CalendarEventCreateRequest _value;

  @override
  CalendarEventCreateRequest kind(CalendarEventKind kind) => this(kind: kind);

  @override
  CalendarEventCreateRequest title(String title) => this(title: title);

  @override
  CalendarEventCreateRequest notes(String? notes) => this(notes: notes);

  @override
  CalendarEventCreateRequest botId(String? botId) => this(botId: botId);

  @override
  CalendarEventCreateRequest startsAt(DateTime startsAt) =>
      this(startsAt: startsAt);

  @override
  CalendarEventCreateRequest endsAt(DateTime? endsAt) => this(endsAt: endsAt);

  @override
  CalendarEventCreateRequest allDay(bool? allDay) => this(allDay: allDay);

  @override
  CalendarEventCreateRequest timezone(String? timezone) =>
      this(timezone: timezone);

  @override
  CalendarEventCreateRequest rrule(String? rrule) => this(rrule: rrule);

  @override
  CalendarEventCreateRequest wake(bool? wake) => this(wake: wake);

  @override
  CalendarEventCreateRequest remindBeforeMinutes(
    List<int>? remindBeforeMinutes,
  ) => this(remindBeforeMinutes: remindBeforeMinutes);

  @override
  CalendarEventCreateRequest attendees(List<String>? attendees) =>
      this(attendees: attendees);

  @override
  CalendarEventCreateRequest linkedConversationId(
    String? linkedConversationId,
  ) => this(linkedConversationId: linkedConversationId);

  @override
  CalendarEventCreateRequest linkedAssignmentId(String? linkedAssignmentId) =>
      this(linkedAssignmentId: linkedAssignmentId);

  @override
  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `CalendarEventCreateRequest(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// CalendarEventCreateRequest(...).copyWith(id: 12, name: "My name")
  /// ````
  CalendarEventCreateRequest call({
    Object? kind = const $CopyWithPlaceholder(),
    Object? title = const $CopyWithPlaceholder(),
    Object? notes = const $CopyWithPlaceholder(),
    Object? botId = const $CopyWithPlaceholder(),
    Object? startsAt = const $CopyWithPlaceholder(),
    Object? endsAt = const $CopyWithPlaceholder(),
    Object? allDay = const $CopyWithPlaceholder(),
    Object? timezone = const $CopyWithPlaceholder(),
    Object? rrule = const $CopyWithPlaceholder(),
    Object? wake = const $CopyWithPlaceholder(),
    Object? remindBeforeMinutes = const $CopyWithPlaceholder(),
    Object? attendees = const $CopyWithPlaceholder(),
    Object? linkedConversationId = const $CopyWithPlaceholder(),
    Object? linkedAssignmentId = const $CopyWithPlaceholder(),
  }) {
    return CalendarEventCreateRequest(
      kind: kind == const $CopyWithPlaceholder()
          ? _value.kind
          // ignore: cast_nullable_to_non_nullable
          : kind as CalendarEventKind,
      title: title == const $CopyWithPlaceholder()
          ? _value.title
          // ignore: cast_nullable_to_non_nullable
          : title as String,
      notes: notes == const $CopyWithPlaceholder()
          ? _value.notes
          // ignore: cast_nullable_to_non_nullable
          : notes as String?,
      botId: botId == const $CopyWithPlaceholder()
          ? _value.botId
          // ignore: cast_nullable_to_non_nullable
          : botId as String?,
      startsAt: startsAt == const $CopyWithPlaceholder()
          ? _value.startsAt
          // ignore: cast_nullable_to_non_nullable
          : startsAt as DateTime,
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
      linkedConversationId: linkedConversationId == const $CopyWithPlaceholder()
          ? _value.linkedConversationId
          // ignore: cast_nullable_to_non_nullable
          : linkedConversationId as String?,
      linkedAssignmentId: linkedAssignmentId == const $CopyWithPlaceholder()
          ? _value.linkedAssignmentId
          // ignore: cast_nullable_to_non_nullable
          : linkedAssignmentId as String?,
    );
  }
}

extension $CalendarEventCreateRequestCopyWith on CalendarEventCreateRequest {
  /// Returns a callable class that can be used as follows: `instanceOfCalendarEventCreateRequest.copyWith(...)` or like so:`instanceOfCalendarEventCreateRequest.copyWith.fieldName(...)`.
  // ignore: library_private_types_in_public_api
  _$CalendarEventCreateRequestCWProxy get copyWith =>
      _$CalendarEventCreateRequestCWProxyImpl(this);
}

// **************************************************************************
// JsonSerializableGenerator
// **************************************************************************

CalendarEventCreateRequest _$CalendarEventCreateRequestFromJson(
  Map<String, dynamic> json,
) => $checkedCreate(
  'CalendarEventCreateRequest',
  json,
  ($checkedConvert) {
    $checkKeys(json, requiredKeys: const ['kind', 'title', 'starts_at']);
    final val = CalendarEventCreateRequest(
      kind: $checkedConvert(
        'kind',
        (v) => $enumDecode(_$CalendarEventKindEnumMap, v),
      ),
      title: $checkedConvert('title', (v) => v as String),
      notes: $checkedConvert('notes', (v) => v as String?),
      botId: $checkedConvert('bot_id', (v) => v as String?),
      startsAt: $checkedConvert(
        'starts_at',
        (v) => DateTime.parse(v as String),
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
      linkedConversationId: $checkedConvert(
        'linked_conversation_id',
        (v) => v as String?,
      ),
      linkedAssignmentId: $checkedConvert(
        'linked_assignment_id',
        (v) => v as String?,
      ),
    );
    return val;
  },
  fieldKeyMap: const {
    'botId': 'bot_id',
    'startsAt': 'starts_at',
    'endsAt': 'ends_at',
    'allDay': 'all_day',
    'remindBeforeMinutes': 'remind_before_minutes',
    'linkedConversationId': 'linked_conversation_id',
    'linkedAssignmentId': 'linked_assignment_id',
  },
);

Map<String, dynamic> _$CalendarEventCreateRequestToJson(
  CalendarEventCreateRequest instance,
) => <String, dynamic>{
  'kind': _$CalendarEventKindEnumMap[instance.kind]!,
  'title': instance.title,
  'notes': ?instance.notes,
  'bot_id': ?instance.botId,
  'starts_at': instance.startsAt.toIso8601String(),
  'ends_at': ?instance.endsAt?.toIso8601String(),
  'all_day': ?instance.allDay,
  'timezone': ?instance.timezone,
  'rrule': ?instance.rrule,
  'wake': ?instance.wake,
  'remind_before_minutes': ?instance.remindBeforeMinutes,
  'attendees': ?instance.attendees,
  'linked_conversation_id': ?instance.linkedConversationId,
  'linked_assignment_id': ?instance.linkedAssignmentId,
};

const _$CalendarEventKindEnumMap = {
  CalendarEventKind.event: 'event',
  CalendarEventKind.milestone: 'milestone',
  CalendarEventKind.deadline: 'deadline',
  CalendarEventKind.reminder: 'reminder',
  CalendarEventKind.block: 'block',
  CalendarEventKind.routineFire: 'routine_fire',
  CalendarEventKind.checkBack: 'check_back',
  CalendarEventKind.assignmentDeadline: 'assignment_deadline',
};
