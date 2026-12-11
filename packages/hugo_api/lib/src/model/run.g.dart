// GENERATED CODE - DO NOT MODIFY BY HAND

part of 'run.dart';

// **************************************************************************
// CopyWithGenerator
// **************************************************************************

abstract class _$RunCWProxy {
  Run id(String? id);

  Run botId(String? botId);

  Run conversationId(String? conversationId);

  Run origin(String? origin);

  Run parentRun(String? parentRun);

  Run status(String? status);

  Run fence(int? fence);

  Run usage(Object? usage);

  Run startedAt(DateTime? startedAt);

  Run endedAt(DateTime? endedAt);

  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `Run(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// Run(...).copyWith(id: 12, name: "My name")
  /// ````
  Run call({
    String? id,
    String? botId,
    String? conversationId,
    String? origin,
    String? parentRun,
    String? status,
    int? fence,
    Object? usage,
    DateTime? startedAt,
    DateTime? endedAt,
  });
}

/// Proxy class for `copyWith` functionality. This is a callable class and can be used as follows: `instanceOfRun.copyWith(...)`. Additionally contains functions for specific fields e.g. `instanceOfRun.copyWith.fieldName(...)`
class _$RunCWProxyImpl implements _$RunCWProxy {
  const _$RunCWProxyImpl(this._value);

  final Run _value;

  @override
  Run id(String? id) => this(id: id);

  @override
  Run botId(String? botId) => this(botId: botId);

  @override
  Run conversationId(String? conversationId) =>
      this(conversationId: conversationId);

  @override
  Run origin(String? origin) => this(origin: origin);

  @override
  Run parentRun(String? parentRun) => this(parentRun: parentRun);

  @override
  Run status(String? status) => this(status: status);

  @override
  Run fence(int? fence) => this(fence: fence);

  @override
  Run usage(Object? usage) => this(usage: usage);

  @override
  Run startedAt(DateTime? startedAt) => this(startedAt: startedAt);

  @override
  Run endedAt(DateTime? endedAt) => this(endedAt: endedAt);

  @override
  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `Run(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// Run(...).copyWith(id: 12, name: "My name")
  /// ````
  Run call({
    Object? id = const $CopyWithPlaceholder(),
    Object? botId = const $CopyWithPlaceholder(),
    Object? conversationId = const $CopyWithPlaceholder(),
    Object? origin = const $CopyWithPlaceholder(),
    Object? parentRun = const $CopyWithPlaceholder(),
    Object? status = const $CopyWithPlaceholder(),
    Object? fence = const $CopyWithPlaceholder(),
    Object? usage = const $CopyWithPlaceholder(),
    Object? startedAt = const $CopyWithPlaceholder(),
    Object? endedAt = const $CopyWithPlaceholder(),
  }) {
    return Run(
      id: id == const $CopyWithPlaceholder()
          ? _value.id
          // ignore: cast_nullable_to_non_nullable
          : id as String?,
      botId: botId == const $CopyWithPlaceholder()
          ? _value.botId
          // ignore: cast_nullable_to_non_nullable
          : botId as String?,
      conversationId: conversationId == const $CopyWithPlaceholder()
          ? _value.conversationId
          // ignore: cast_nullable_to_non_nullable
          : conversationId as String?,
      origin: origin == const $CopyWithPlaceholder()
          ? _value.origin
          // ignore: cast_nullable_to_non_nullable
          : origin as String?,
      parentRun: parentRun == const $CopyWithPlaceholder()
          ? _value.parentRun
          // ignore: cast_nullable_to_non_nullable
          : parentRun as String?,
      status: status == const $CopyWithPlaceholder()
          ? _value.status
          // ignore: cast_nullable_to_non_nullable
          : status as String?,
      fence: fence == const $CopyWithPlaceholder()
          ? _value.fence
          // ignore: cast_nullable_to_non_nullable
          : fence as int?,
      usage: usage == const $CopyWithPlaceholder()
          ? _value.usage
          // ignore: cast_nullable_to_non_nullable
          : usage as Object?,
      startedAt: startedAt == const $CopyWithPlaceholder()
          ? _value.startedAt
          // ignore: cast_nullable_to_non_nullable
          : startedAt as DateTime?,
      endedAt: endedAt == const $CopyWithPlaceholder()
          ? _value.endedAt
          // ignore: cast_nullable_to_non_nullable
          : endedAt as DateTime?,
    );
  }
}

extension $RunCopyWith on Run {
  /// Returns a callable class that can be used as follows: `instanceOfRun.copyWith(...)` or like so:`instanceOfRun.copyWith.fieldName(...)`.
  // ignore: library_private_types_in_public_api
  _$RunCWProxy get copyWith => _$RunCWProxyImpl(this);
}

// **************************************************************************
// JsonSerializableGenerator
// **************************************************************************

Run _$RunFromJson(Map<String, dynamic> json) => $checkedCreate(
  'Run',
  json,
  ($checkedConvert) {
    final val = Run(
      id: $checkedConvert('id', (v) => v as String?),
      botId: $checkedConvert('bot_id', (v) => v as String?),
      conversationId: $checkedConvert('conversation_id', (v) => v as String?),
      origin: $checkedConvert('origin', (v) => v as String?),
      parentRun: $checkedConvert('parent_run', (v) => v as String?),
      status: $checkedConvert('status', (v) => v as String?),
      fence: $checkedConvert('fence', (v) => (v as num?)?.toInt()),
      usage: $checkedConvert('usage', (v) => v),
      startedAt: $checkedConvert(
        'started_at',
        (v) => v == null ? null : DateTime.parse(v as String),
      ),
      endedAt: $checkedConvert(
        'ended_at',
        (v) => v == null ? null : DateTime.parse(v as String),
      ),
    );
    return val;
  },
  fieldKeyMap: const {
    'botId': 'bot_id',
    'conversationId': 'conversation_id',
    'parentRun': 'parent_run',
    'startedAt': 'started_at',
    'endedAt': 'ended_at',
  },
);

Map<String, dynamic> _$RunToJson(Run instance) => <String, dynamic>{
  'id': ?instance.id,
  'bot_id': ?instance.botId,
  'conversation_id': ?instance.conversationId,
  'origin': ?instance.origin,
  'parent_run': ?instance.parentRun,
  'status': ?instance.status,
  'fence': ?instance.fence,
  'usage': ?instance.usage,
  'started_at': ?instance.startedAt?.toIso8601String(),
  'ended_at': ?instance.endedAt?.toIso8601String(),
};
