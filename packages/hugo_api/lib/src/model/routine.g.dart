// GENERATED CODE - DO NOT MODIFY BY HAND

part of 'routine.dart';

// **************************************************************************
// CopyWithGenerator
// **************************************************************************

abstract class _$RoutineCWProxy {
  Routine id(String? id);

  Routine botId(String? botId);

  Routine name(String? name);

  Routine instruction(String? instruction);

  Routine model(Object? model);

  Routine enabled(bool? enabled);

  Routine rememberItems(bool? rememberItems);

  Routine retry(String? retry);

  Routine version(int? version);

  Routine workflowMode(RoutineWorkflowModeEnum? workflowMode);

  Routine briefingTemplate(String? briefingTemplate);

  Routine triggers(List<RoutineTrigger>? triggers);

  Routine steps(List<RoutineStep>? steps);

  Routine queued(bool? queued);

  Routine commandSeq(int? commandSeq);

  Routine fireId(String? fireId);

  Routine routineId(String? routineId);

  Routine triggerId(String? triggerId);

  Routine scheduledAt(DateTime? scheduledAt);

  Routine status(String? status);

  Routine runId(String? runId);

  Routine deviceId(String? deviceId);

  Routine createdAt(DateTime? createdAt);

  Routine briefingUrl(String? briefingUrl);

  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `Routine(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// Routine(...).copyWith(id: 12, name: "My name")
  /// ````
  Routine call({
    String? id,
    String? botId,
    String? name,
    String? instruction,
    Object? model,
    bool? enabled,
    bool? rememberItems,
    String? retry,
    int? version,
    RoutineWorkflowModeEnum? workflowMode,
    String? briefingTemplate,
    List<RoutineTrigger>? triggers,
    List<RoutineStep>? steps,
    bool? queued,
    int? commandSeq,
    String? fireId,
    String? routineId,
    String? triggerId,
    DateTime? scheduledAt,
    String? status,
    String? runId,
    String? deviceId,
    DateTime? createdAt,
    String? briefingUrl,
  });
}

/// Proxy class for `copyWith` functionality. This is a callable class and can be used as follows: `instanceOfRoutine.copyWith(...)`. Additionally contains functions for specific fields e.g. `instanceOfRoutine.copyWith.fieldName(...)`
class _$RoutineCWProxyImpl implements _$RoutineCWProxy {
  const _$RoutineCWProxyImpl(this._value);

  final Routine _value;

  @override
  Routine id(String? id) => this(id: id);

  @override
  Routine botId(String? botId) => this(botId: botId);

  @override
  Routine name(String? name) => this(name: name);

  @override
  Routine instruction(String? instruction) => this(instruction: instruction);

  @override
  Routine model(Object? model) => this(model: model);

  @override
  Routine enabled(bool? enabled) => this(enabled: enabled);

  @override
  Routine rememberItems(bool? rememberItems) =>
      this(rememberItems: rememberItems);

  @override
  Routine retry(String? retry) => this(retry: retry);

  @override
  Routine version(int? version) => this(version: version);

  @override
  Routine workflowMode(RoutineWorkflowModeEnum? workflowMode) =>
      this(workflowMode: workflowMode);

  @override
  Routine briefingTemplate(String? briefingTemplate) =>
      this(briefingTemplate: briefingTemplate);

  @override
  Routine triggers(List<RoutineTrigger>? triggers) => this(triggers: triggers);

  @override
  Routine steps(List<RoutineStep>? steps) => this(steps: steps);

  @override
  Routine queued(bool? queued) => this(queued: queued);

  @override
  Routine commandSeq(int? commandSeq) => this(commandSeq: commandSeq);

  @override
  Routine fireId(String? fireId) => this(fireId: fireId);

  @override
  Routine routineId(String? routineId) => this(routineId: routineId);

  @override
  Routine triggerId(String? triggerId) => this(triggerId: triggerId);

  @override
  Routine scheduledAt(DateTime? scheduledAt) => this(scheduledAt: scheduledAt);

  @override
  Routine status(String? status) => this(status: status);

  @override
  Routine runId(String? runId) => this(runId: runId);

  @override
  Routine deviceId(String? deviceId) => this(deviceId: deviceId);

  @override
  Routine createdAt(DateTime? createdAt) => this(createdAt: createdAt);

  @override
  Routine briefingUrl(String? briefingUrl) => this(briefingUrl: briefingUrl);

  @override
  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `Routine(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// Routine(...).copyWith(id: 12, name: "My name")
  /// ````
  Routine call({
    Object? id = const $CopyWithPlaceholder(),
    Object? botId = const $CopyWithPlaceholder(),
    Object? name = const $CopyWithPlaceholder(),
    Object? instruction = const $CopyWithPlaceholder(),
    Object? model = const $CopyWithPlaceholder(),
    Object? enabled = const $CopyWithPlaceholder(),
    Object? rememberItems = const $CopyWithPlaceholder(),
    Object? retry = const $CopyWithPlaceholder(),
    Object? version = const $CopyWithPlaceholder(),
    Object? workflowMode = const $CopyWithPlaceholder(),
    Object? briefingTemplate = const $CopyWithPlaceholder(),
    Object? triggers = const $CopyWithPlaceholder(),
    Object? steps = const $CopyWithPlaceholder(),
    Object? queued = const $CopyWithPlaceholder(),
    Object? commandSeq = const $CopyWithPlaceholder(),
    Object? fireId = const $CopyWithPlaceholder(),
    Object? routineId = const $CopyWithPlaceholder(),
    Object? triggerId = const $CopyWithPlaceholder(),
    Object? scheduledAt = const $CopyWithPlaceholder(),
    Object? status = const $CopyWithPlaceholder(),
    Object? runId = const $CopyWithPlaceholder(),
    Object? deviceId = const $CopyWithPlaceholder(),
    Object? createdAt = const $CopyWithPlaceholder(),
    Object? briefingUrl = const $CopyWithPlaceholder(),
  }) {
    return Routine(
      id: id == const $CopyWithPlaceholder()
          ? _value.id
          // ignore: cast_nullable_to_non_nullable
          : id as String?,
      botId: botId == const $CopyWithPlaceholder()
          ? _value.botId
          // ignore: cast_nullable_to_non_nullable
          : botId as String?,
      name: name == const $CopyWithPlaceholder()
          ? _value.name
          // ignore: cast_nullable_to_non_nullable
          : name as String?,
      instruction: instruction == const $CopyWithPlaceholder()
          ? _value.instruction
          // ignore: cast_nullable_to_non_nullable
          : instruction as String?,
      model: model == const $CopyWithPlaceholder()
          ? _value.model
          // ignore: cast_nullable_to_non_nullable
          : model as Object?,
      enabled: enabled == const $CopyWithPlaceholder()
          ? _value.enabled
          // ignore: cast_nullable_to_non_nullable
          : enabled as bool?,
      rememberItems: rememberItems == const $CopyWithPlaceholder()
          ? _value.rememberItems
          // ignore: cast_nullable_to_non_nullable
          : rememberItems as bool?,
      retry: retry == const $CopyWithPlaceholder()
          ? _value.retry
          // ignore: cast_nullable_to_non_nullable
          : retry as String?,
      version: version == const $CopyWithPlaceholder()
          ? _value.version
          // ignore: cast_nullable_to_non_nullable
          : version as int?,
      workflowMode: workflowMode == const $CopyWithPlaceholder()
          ? _value.workflowMode
          // ignore: cast_nullable_to_non_nullable
          : workflowMode as RoutineWorkflowModeEnum?,
      briefingTemplate: briefingTemplate == const $CopyWithPlaceholder()
          ? _value.briefingTemplate
          // ignore: cast_nullable_to_non_nullable
          : briefingTemplate as String?,
      triggers: triggers == const $CopyWithPlaceholder()
          ? _value.triggers
          // ignore: cast_nullable_to_non_nullable
          : triggers as List<RoutineTrigger>?,
      steps: steps == const $CopyWithPlaceholder()
          ? _value.steps
          // ignore: cast_nullable_to_non_nullable
          : steps as List<RoutineStep>?,
      queued: queued == const $CopyWithPlaceholder()
          ? _value.queued
          // ignore: cast_nullable_to_non_nullable
          : queued as bool?,
      commandSeq: commandSeq == const $CopyWithPlaceholder()
          ? _value.commandSeq
          // ignore: cast_nullable_to_non_nullable
          : commandSeq as int?,
      fireId: fireId == const $CopyWithPlaceholder()
          ? _value.fireId
          // ignore: cast_nullable_to_non_nullable
          : fireId as String?,
      routineId: routineId == const $CopyWithPlaceholder()
          ? _value.routineId
          // ignore: cast_nullable_to_non_nullable
          : routineId as String?,
      triggerId: triggerId == const $CopyWithPlaceholder()
          ? _value.triggerId
          // ignore: cast_nullable_to_non_nullable
          : triggerId as String?,
      scheduledAt: scheduledAt == const $CopyWithPlaceholder()
          ? _value.scheduledAt
          // ignore: cast_nullable_to_non_nullable
          : scheduledAt as DateTime?,
      status: status == const $CopyWithPlaceholder()
          ? _value.status
          // ignore: cast_nullable_to_non_nullable
          : status as String?,
      runId: runId == const $CopyWithPlaceholder()
          ? _value.runId
          // ignore: cast_nullable_to_non_nullable
          : runId as String?,
      deviceId: deviceId == const $CopyWithPlaceholder()
          ? _value.deviceId
          // ignore: cast_nullable_to_non_nullable
          : deviceId as String?,
      createdAt: createdAt == const $CopyWithPlaceholder()
          ? _value.createdAt
          // ignore: cast_nullable_to_non_nullable
          : createdAt as DateTime?,
      briefingUrl: briefingUrl == const $CopyWithPlaceholder()
          ? _value.briefingUrl
          // ignore: cast_nullable_to_non_nullable
          : briefingUrl as String?,
    );
  }
}

extension $RoutineCopyWith on Routine {
  /// Returns a callable class that can be used as follows: `instanceOfRoutine.copyWith(...)` or like so:`instanceOfRoutine.copyWith.fieldName(...)`.
  // ignore: library_private_types_in_public_api
  _$RoutineCWProxy get copyWith => _$RoutineCWProxyImpl(this);
}

// **************************************************************************
// JsonSerializableGenerator
// **************************************************************************

Routine _$RoutineFromJson(Map<String, dynamic> json) => $checkedCreate(
  'Routine',
  json,
  ($checkedConvert) {
    final val = Routine(
      id: $checkedConvert('id', (v) => v as String?),
      botId: $checkedConvert('bot_id', (v) => v as String?),
      name: $checkedConvert('name', (v) => v as String?),
      instruction: $checkedConvert('instruction', (v) => v as String?),
      model: $checkedConvert('model', (v) => v),
      enabled: $checkedConvert('enabled', (v) => v as bool?),
      rememberItems: $checkedConvert('remember_items', (v) => v as bool?),
      retry: $checkedConvert('retry', (v) => v as String?),
      version: $checkedConvert('version', (v) => (v as num?)?.toInt()),
      workflowMode: $checkedConvert(
        'workflow_mode',
        (v) => $enumDecodeNullable(_$RoutineWorkflowModeEnumEnumMap, v),
      ),
      briefingTemplate: $checkedConvert(
        'briefing_template',
        (v) => v as String?,
      ),
      triggers: $checkedConvert(
        'triggers',
        (v) => (v as List<dynamic>?)
            ?.map((e) => RoutineTrigger.fromJson(e as Map<String, dynamic>))
            .toList(),
      ),
      steps: $checkedConvert(
        'steps',
        (v) => (v as List<dynamic>?)
            ?.map((e) => RoutineStep.fromJson(e as Map<String, dynamic>))
            .toList(),
      ),
      queued: $checkedConvert('queued', (v) => v as bool?),
      commandSeq: $checkedConvert('command_seq', (v) => (v as num?)?.toInt()),
      fireId: $checkedConvert('fire_id', (v) => v as String?),
      routineId: $checkedConvert('routine_id', (v) => v as String?),
      triggerId: $checkedConvert('trigger_id', (v) => v as String?),
      scheduledAt: $checkedConvert(
        'scheduled_at',
        (v) => v == null ? null : DateTime.parse(v as String),
      ),
      status: $checkedConvert('status', (v) => v as String?),
      runId: $checkedConvert('run_id', (v) => v as String?),
      deviceId: $checkedConvert('device_id', (v) => v as String?),
      createdAt: $checkedConvert(
        'created_at',
        (v) => v == null ? null : DateTime.parse(v as String),
      ),
      briefingUrl: $checkedConvert('briefing_url', (v) => v as String?),
    );
    return val;
  },
  fieldKeyMap: const {
    'botId': 'bot_id',
    'rememberItems': 'remember_items',
    'workflowMode': 'workflow_mode',
    'briefingTemplate': 'briefing_template',
    'commandSeq': 'command_seq',
    'fireId': 'fire_id',
    'routineId': 'routine_id',
    'triggerId': 'trigger_id',
    'scheduledAt': 'scheduled_at',
    'runId': 'run_id',
    'deviceId': 'device_id',
    'createdAt': 'created_at',
    'briefingUrl': 'briefing_url',
  },
);

Map<String, dynamic> _$RoutineToJson(Routine instance) => <String, dynamic>{
  'id': ?instance.id,
  'bot_id': ?instance.botId,
  'name': ?instance.name,
  'instruction': ?instance.instruction,
  'model': ?instance.model,
  'enabled': ?instance.enabled,
  'remember_items': ?instance.rememberItems,
  'retry': ?instance.retry,
  'version': ?instance.version,
  'workflow_mode': ?_$RoutineWorkflowModeEnumEnumMap[instance.workflowMode],
  'briefing_template': ?instance.briefingTemplate,
  'triggers': ?instance.triggers?.map((e) => e.toJson()).toList(),
  'steps': ?instance.steps?.map((e) => e.toJson()).toList(),
  'queued': ?instance.queued,
  'command_seq': ?instance.commandSeq,
  'fire_id': ?instance.fireId,
  'routine_id': ?instance.routineId,
  'trigger_id': ?instance.triggerId,
  'scheduled_at': ?instance.scheduledAt?.toIso8601String(),
  'status': ?instance.status,
  'run_id': ?instance.runId,
  'device_id': ?instance.deviceId,
  'created_at': ?instance.createdAt?.toIso8601String(),
  'briefing_url': ?instance.briefingUrl,
};

const _$RoutineWorkflowModeEnumEnumMap = {
  RoutineWorkflowModeEnum.single: 'single',
  RoutineWorkflowModeEnum.dag: 'dag',
};
