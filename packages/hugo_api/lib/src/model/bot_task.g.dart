// GENERATED CODE - DO NOT MODIFY BY HAND

part of 'bot_task.dart';

// **************************************************************************
// CopyWithGenerator
// **************************************************************************

abstract class _$BotTaskCWProxy {
  BotTask botId(String botId);

  BotTask taskSlug(String taskSlug);

  BotTask taskName(String? taskName);

  BotTask address(String address);

  BotTask kind(BotTaskKind kind);

  BotTask routineId(String? routineId);

  BotTask assignmentId(String? assignmentId);

  BotTask latestRunId(String? latestRunId);

  BotTask status(String? status);

  BotTask updatedAt(DateTime? updatedAt);

  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `BotTask(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// BotTask(...).copyWith(id: 12, name: "My name")
  /// ````
  BotTask call({
    String botId,
    String taskSlug,
    String? taskName,
    String address,
    BotTaskKind kind,
    String? routineId,
    String? assignmentId,
    String? latestRunId,
    String? status,
    DateTime? updatedAt,
  });
}

/// Proxy class for `copyWith` functionality. This is a callable class and can be used as follows: `instanceOfBotTask.copyWith(...)`. Additionally contains functions for specific fields e.g. `instanceOfBotTask.copyWith.fieldName(...)`
class _$BotTaskCWProxyImpl implements _$BotTaskCWProxy {
  const _$BotTaskCWProxyImpl(this._value);

  final BotTask _value;

  @override
  BotTask botId(String botId) => this(botId: botId);

  @override
  BotTask taskSlug(String taskSlug) => this(taskSlug: taskSlug);

  @override
  BotTask taskName(String? taskName) => this(taskName: taskName);

  @override
  BotTask address(String address) => this(address: address);

  @override
  BotTask kind(BotTaskKind kind) => this(kind: kind);

  @override
  BotTask routineId(String? routineId) => this(routineId: routineId);

  @override
  BotTask assignmentId(String? assignmentId) =>
      this(assignmentId: assignmentId);

  @override
  BotTask latestRunId(String? latestRunId) => this(latestRunId: latestRunId);

  @override
  BotTask status(String? status) => this(status: status);

  @override
  BotTask updatedAt(DateTime? updatedAt) => this(updatedAt: updatedAt);

  @override
  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `BotTask(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// BotTask(...).copyWith(id: 12, name: "My name")
  /// ````
  BotTask call({
    Object? botId = const $CopyWithPlaceholder(),
    Object? taskSlug = const $CopyWithPlaceholder(),
    Object? taskName = const $CopyWithPlaceholder(),
    Object? address = const $CopyWithPlaceholder(),
    Object? kind = const $CopyWithPlaceholder(),
    Object? routineId = const $CopyWithPlaceholder(),
    Object? assignmentId = const $CopyWithPlaceholder(),
    Object? latestRunId = const $CopyWithPlaceholder(),
    Object? status = const $CopyWithPlaceholder(),
    Object? updatedAt = const $CopyWithPlaceholder(),
  }) {
    return BotTask(
      botId: botId == const $CopyWithPlaceholder()
          ? _value.botId
          // ignore: cast_nullable_to_non_nullable
          : botId as String,
      taskSlug: taskSlug == const $CopyWithPlaceholder()
          ? _value.taskSlug
          // ignore: cast_nullable_to_non_nullable
          : taskSlug as String,
      taskName: taskName == const $CopyWithPlaceholder()
          ? _value.taskName
          // ignore: cast_nullable_to_non_nullable
          : taskName as String?,
      address: address == const $CopyWithPlaceholder()
          ? _value.address
          // ignore: cast_nullable_to_non_nullable
          : address as String,
      kind: kind == const $CopyWithPlaceholder()
          ? _value.kind
          // ignore: cast_nullable_to_non_nullable
          : kind as BotTaskKind,
      routineId: routineId == const $CopyWithPlaceholder()
          ? _value.routineId
          // ignore: cast_nullable_to_non_nullable
          : routineId as String?,
      assignmentId: assignmentId == const $CopyWithPlaceholder()
          ? _value.assignmentId
          // ignore: cast_nullable_to_non_nullable
          : assignmentId as String?,
      latestRunId: latestRunId == const $CopyWithPlaceholder()
          ? _value.latestRunId
          // ignore: cast_nullable_to_non_nullable
          : latestRunId as String?,
      status: status == const $CopyWithPlaceholder()
          ? _value.status
          // ignore: cast_nullable_to_non_nullable
          : status as String?,
      updatedAt: updatedAt == const $CopyWithPlaceholder()
          ? _value.updatedAt
          // ignore: cast_nullable_to_non_nullable
          : updatedAt as DateTime?,
    );
  }
}

extension $BotTaskCopyWith on BotTask {
  /// Returns a callable class that can be used as follows: `instanceOfBotTask.copyWith(...)` or like so:`instanceOfBotTask.copyWith.fieldName(...)`.
  // ignore: library_private_types_in_public_api
  _$BotTaskCWProxy get copyWith => _$BotTaskCWProxyImpl(this);
}

// **************************************************************************
// JsonSerializableGenerator
// **************************************************************************

BotTask _$BotTaskFromJson(Map<String, dynamic> json) => $checkedCreate(
  'BotTask',
  json,
  ($checkedConvert) {
    $checkKeys(
      json,
      requiredKeys: const ['bot_id', 'task_slug', 'address', 'kind'],
    );
    final val = BotTask(
      botId: $checkedConvert('bot_id', (v) => v as String),
      taskSlug: $checkedConvert('task_slug', (v) => v as String),
      taskName: $checkedConvert('task_name', (v) => v as String?),
      address: $checkedConvert('address', (v) => v as String),
      kind: $checkedConvert(
        'kind',
        (v) => $enumDecode(_$BotTaskKindEnumMap, v),
      ),
      routineId: $checkedConvert('routine_id', (v) => v as String?),
      assignmentId: $checkedConvert('assignment_id', (v) => v as String?),
      latestRunId: $checkedConvert('latest_run_id', (v) => v as String?),
      status: $checkedConvert('status', (v) => v as String?),
      updatedAt: $checkedConvert(
        'updated_at',
        (v) => v == null ? null : DateTime.parse(v as String),
      ),
    );
    return val;
  },
  fieldKeyMap: const {
    'botId': 'bot_id',
    'taskSlug': 'task_slug',
    'taskName': 'task_name',
    'routineId': 'routine_id',
    'assignmentId': 'assignment_id',
    'latestRunId': 'latest_run_id',
    'updatedAt': 'updated_at',
  },
);

Map<String, dynamic> _$BotTaskToJson(BotTask instance) => <String, dynamic>{
  'bot_id': instance.botId,
  'task_slug': instance.taskSlug,
  'task_name': ?instance.taskName,
  'address': instance.address,
  'kind': _$BotTaskKindEnumMap[instance.kind]!,
  'routine_id': ?instance.routineId,
  'assignment_id': ?instance.assignmentId,
  'latest_run_id': ?instance.latestRunId,
  'status': ?instance.status,
  'updated_at': ?instance.updatedAt?.toIso8601String(),
};

const _$BotTaskKindEnumMap = {
  BotTaskKind.run: 'run',
  BotTaskKind.routine: 'routine',
  BotTaskKind.assignment: 'assignment',
};
