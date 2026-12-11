// GENERATED CODE - DO NOT MODIFY BY HAND

part of 'teach_session.dart';

// **************************************************************************
// CopyWithGenerator
// **************************************************************************

abstract class _$TeachSessionCWProxy {
  TeachSession id(String? id);

  TeachSession botId(String? botId);

  TeachSession goal(String? goal);

  TeachSession status(String? status);

  TeachSession eventsRef(String? eventsRef);

  TeachSession skillId(String? skillId);

  TeachSession startedAt(DateTime? startedAt);

  TeachSession stoppedAt(DateTime? stoppedAt);

  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `TeachSession(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// TeachSession(...).copyWith(id: 12, name: "My name")
  /// ````
  TeachSession call({
    String? id,
    String? botId,
    String? goal,
    String? status,
    String? eventsRef,
    String? skillId,
    DateTime? startedAt,
    DateTime? stoppedAt,
  });
}

/// Proxy class for `copyWith` functionality. This is a callable class and can be used as follows: `instanceOfTeachSession.copyWith(...)`. Additionally contains functions for specific fields e.g. `instanceOfTeachSession.copyWith.fieldName(...)`
class _$TeachSessionCWProxyImpl implements _$TeachSessionCWProxy {
  const _$TeachSessionCWProxyImpl(this._value);

  final TeachSession _value;

  @override
  TeachSession id(String? id) => this(id: id);

  @override
  TeachSession botId(String? botId) => this(botId: botId);

  @override
  TeachSession goal(String? goal) => this(goal: goal);

  @override
  TeachSession status(String? status) => this(status: status);

  @override
  TeachSession eventsRef(String? eventsRef) => this(eventsRef: eventsRef);

  @override
  TeachSession skillId(String? skillId) => this(skillId: skillId);

  @override
  TeachSession startedAt(DateTime? startedAt) => this(startedAt: startedAt);

  @override
  TeachSession stoppedAt(DateTime? stoppedAt) => this(stoppedAt: stoppedAt);

  @override
  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `TeachSession(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// TeachSession(...).copyWith(id: 12, name: "My name")
  /// ````
  TeachSession call({
    Object? id = const $CopyWithPlaceholder(),
    Object? botId = const $CopyWithPlaceholder(),
    Object? goal = const $CopyWithPlaceholder(),
    Object? status = const $CopyWithPlaceholder(),
    Object? eventsRef = const $CopyWithPlaceholder(),
    Object? skillId = const $CopyWithPlaceholder(),
    Object? startedAt = const $CopyWithPlaceholder(),
    Object? stoppedAt = const $CopyWithPlaceholder(),
  }) {
    return TeachSession(
      id: id == const $CopyWithPlaceholder()
          ? _value.id
          // ignore: cast_nullable_to_non_nullable
          : id as String?,
      botId: botId == const $CopyWithPlaceholder()
          ? _value.botId
          // ignore: cast_nullable_to_non_nullable
          : botId as String?,
      goal: goal == const $CopyWithPlaceholder()
          ? _value.goal
          // ignore: cast_nullable_to_non_nullable
          : goal as String?,
      status: status == const $CopyWithPlaceholder()
          ? _value.status
          // ignore: cast_nullable_to_non_nullable
          : status as String?,
      eventsRef: eventsRef == const $CopyWithPlaceholder()
          ? _value.eventsRef
          // ignore: cast_nullable_to_non_nullable
          : eventsRef as String?,
      skillId: skillId == const $CopyWithPlaceholder()
          ? _value.skillId
          // ignore: cast_nullable_to_non_nullable
          : skillId as String?,
      startedAt: startedAt == const $CopyWithPlaceholder()
          ? _value.startedAt
          // ignore: cast_nullable_to_non_nullable
          : startedAt as DateTime?,
      stoppedAt: stoppedAt == const $CopyWithPlaceholder()
          ? _value.stoppedAt
          // ignore: cast_nullable_to_non_nullable
          : stoppedAt as DateTime?,
    );
  }
}

extension $TeachSessionCopyWith on TeachSession {
  /// Returns a callable class that can be used as follows: `instanceOfTeachSession.copyWith(...)` or like so:`instanceOfTeachSession.copyWith.fieldName(...)`.
  // ignore: library_private_types_in_public_api
  _$TeachSessionCWProxy get copyWith => _$TeachSessionCWProxyImpl(this);
}

// **************************************************************************
// JsonSerializableGenerator
// **************************************************************************

TeachSession _$TeachSessionFromJson(Map<String, dynamic> json) =>
    $checkedCreate(
      'TeachSession',
      json,
      ($checkedConvert) {
        final val = TeachSession(
          id: $checkedConvert('id', (v) => v as String?),
          botId: $checkedConvert('bot_id', (v) => v as String?),
          goal: $checkedConvert('goal', (v) => v as String?),
          status: $checkedConvert('status', (v) => v as String?),
          eventsRef: $checkedConvert('events_ref', (v) => v as String?),
          skillId: $checkedConvert('skill_id', (v) => v as String?),
          startedAt: $checkedConvert(
            'started_at',
            (v) => v == null ? null : DateTime.parse(v as String),
          ),
          stoppedAt: $checkedConvert(
            'stopped_at',
            (v) => v == null ? null : DateTime.parse(v as String),
          ),
        );
        return val;
      },
      fieldKeyMap: const {
        'botId': 'bot_id',
        'eventsRef': 'events_ref',
        'skillId': 'skill_id',
        'startedAt': 'started_at',
        'stoppedAt': 'stopped_at',
      },
    );

Map<String, dynamic> _$TeachSessionToJson(TeachSession instance) =>
    <String, dynamic>{
      'id': ?instance.id,
      'bot_id': ?instance.botId,
      'goal': ?instance.goal,
      'status': ?instance.status,
      'events_ref': ?instance.eventsRef,
      'skill_id': ?instance.skillId,
      'started_at': ?instance.startedAt?.toIso8601String(),
      'stopped_at': ?instance.stoppedAt?.toIso8601String(),
    };
